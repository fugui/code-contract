package models

import (
	"fmt"
	"regexp"
	"time"

	"gorm.io/gorm"
)

var eventPartitionNameRegex = regexp.MustCompile(`^contract_event_records_y(\d{4})m(\d{2})d(\d{2})$`)

// EventPartitionManager 负责 contract_event_records 物理分区母表与按日分区的自动生命周期管理 (ADR-42 D3)
type EventPartitionManager struct{}

// EventParentTableDDL 返回 contract_event_records 物理分区母表与索引 DDL（GIN 仅建在 jsonb 列）
func (pm *EventPartitionManager) EventParentTableDDL() string {
	return `
CREATE SEQUENCE IF NOT EXISTS contract_event_records_id_seq;

CREATE TABLE IF NOT EXISTS contract_event_records (
    id BIGINT NOT NULL DEFAULT nextval('contract_event_records_id_seq'),
    occurred_at TIMESTAMPTZ NOT NULL,
    product_id BIGINT NOT NULL DEFAULT 0,
    session_id BIGINT NOT NULL,
    topic VARCHAR(64) NOT NULL,
    side VARCHAR(16) NOT NULL CHECK (side IN ('PUB','DELIVER')),
    payload_bytes BYTEA NOT NULL,
    payload_sha256 VARCHAR(64) NOT NULL,
    payload_json JSONB NOT NULL DEFAULT '{}',
    trace_id VARCHAR(32) NOT NULL DEFAULT '',
    span_id VARCHAR(32) NOT NULL DEFAULT '',
    father_span_id VARCHAR(32) NOT NULL DEFAULT '',
    correlation JSONB NOT NULL DEFAULT '{}',
    pid INTEGER NOT NULL DEFAULT 0,
    uid INTEGER NOT NULL DEFAULT 0,
    process_name VARCHAR(128) NOT NULL DEFAULT '',
    tenant_root VARCHAR(256) NOT NULL DEFAULT '',
    binding_id BIGINT,
    source_seq BIGINT NOT NULL DEFAULT 0,
    publisher_arch_process_id BIGINT NOT NULL DEFAULT 0,
    subscriber_arch_process_id BIGINT NOT NULL DEFAULT 0,
    binding_ids JSONB NOT NULL DEFAULT '[]',
    process_id BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (id, occurred_at)
) PARTITION BY RANGE (occurred_at);

ALTER TABLE contract_event_records ADD COLUMN IF NOT EXISTS uid INTEGER NOT NULL DEFAULT 0;
ALTER TABLE contract_event_records ADD COLUMN IF NOT EXISTS source_seq BIGINT NOT NULL DEFAULT 0;
ALTER TABLE contract_event_records ADD COLUMN IF NOT EXISTS publisher_arch_process_id BIGINT NOT NULL DEFAULT 0;
ALTER TABLE contract_event_records ADD COLUMN IF NOT EXISTS subscriber_arch_process_id BIGINT NOT NULL DEFAULT 0;
ALTER TABLE contract_event_records ADD COLUMN IF NOT EXISTS binding_ids JSONB NOT NULL DEFAULT '[]';
ALTER TABLE contract_event_records ADD COLUMN IF NOT EXISTS process_id BIGINT NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_contract_er_session_topic_ts ON contract_event_records (session_id, topic, occurred_at);
CREATE INDEX IF NOT EXISTS idx_contract_er_product_session ON contract_event_records (product_id, session_id);
CREATE INDEX IF NOT EXISTS idx_contract_er_correlation_gin ON contract_event_records USING GIN (correlation jsonb_path_ops);
CREATE INDEX IF NOT EXISTS idx_contract_er_payload_gin ON contract_event_records USING GIN (payload_json jsonb_path_ops);
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_indexes
        WHERE indexname = 'uk_contract_er_dedup'
          AND (indexdef NOT LIKE '%side%' OR indexdef NOT LIKE '%process_id%' OR indexdef NOT LIKE '%source_seq%')
    ) THEN
        DROP INDEX IF EXISTS uk_contract_er_dedup;
    END IF;
END $$;
CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_er_dedup ON contract_event_records (session_id, side, process_id, topic, trace_id, payload_sha256, occurred_at, source_seq);
`
}

// EnsureParentTable 幂等创建契约事件分区母表与序列
func (pm *EventPartitionManager) EnsureParentTable(db *gorm.DB) error {
	return db.Exec(pm.EventParentTableDDL()).Error
}

// FormatPartitionName 计算按日分区表名
func (pm *EventPartitionManager) FormatPartitionName(date time.Time) string {
	d := date.UTC()
	return fmt.Sprintf("contract_event_records_y%04dm%02dd%02d", d.Year(), d.Month(), d.Day())
}

// EventDailyPartitionDDL 生成单日物理子分区 DDL（GIN 索引由母表 PARTITIONED INDEX 自动派生，避免重复创建双份 GIN 索引）
func (pm *EventPartitionManager) EventDailyPartitionDDL(date time.Time) (string, string) {
	d := date.UTC()
	from := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 1)

	tableName := pm.FormatPartitionName(from)
	fromStr := from.Format("2006-01-02 15:04:05+00")
	toStr := to.Format("2006-01-02 15:04:05+00")

	ddl := fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS %s PARTITION OF contract_event_records
FOR VALUES FROM ('%s') TO ('%s');
`, tableName, fromStr, toStr)

	return tableName, ddl
}

// EnsureDailyPartition 幂等预建单日物理子分区及 jsonb GIN 索引
func (pm *EventPartitionManager) EnsureDailyPartition(db *gorm.DB, date time.Time) (string, error) {
	tableName, ddl := pm.EventDailyPartitionDDL(date)
	if err := db.Exec(ddl).Error; err != nil {
		return "", fmt.Errorf("创建契约事件子分区表 [%s] 失败: %w", tableName, err)
	}
	return tableName, nil
}

// EnsurePartitionsRange 批量预建时间范围内的契约事件按日子分区
func (pm *EventPartitionManager) EnsurePartitionsRange(db *gorm.DB, from, to time.Time) ([]string, error) {
	var created []string
	curr := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC)
	end := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, time.UTC)

	for !curr.After(end) {
		name, err := pm.EnsureDailyPartition(db, curr)
		if err != nil {
			return created, err
		}
		created = append(created, name)
		curr = curr.AddDate(0, 0, 1)
	}
	return created, nil
}

// PurgeExpiredPartitions 通过 DROP TABLE 物理清理超过保留期的契约事件历史子分区
func (pm *EventPartitionManager) PurgeExpiredPartitions(db *gorm.DB, retentionDays int, now time.Time) ([]string, error) {
	cutoffDate := now.UTC().AddDate(0, 0, -retentionDays)
	cutoffDay := time.Date(cutoffDate.Year(), cutoffDate.Month(), cutoffDate.Day(), 0, 0, 0, 0, time.UTC)

	query := `
SELECT c.relname
FROM pg_inherits i
JOIN pg_class c ON c.oid = i.inhrelid
JOIN pg_class p ON p.oid = i.inhparent
WHERE p.relname = 'contract_event_records';
`
	var partitionNames []string
	if err := db.Raw(query).Scan(&partitionNames).Error; err != nil {
		return nil, fmt.Errorf("查询契约事件分区子表列表失败: %w", err)
	}

	var dropped []string
	for _, name := range partitionNames {
		matches := eventPartitionNameRegex.FindStringSubmatch(name)
		if len(matches) != 4 {
			continue
		}

		var year, month, day int
		_, _ = fmt.Sscanf(matches[1], "%d", &year)
		_, _ = fmt.Sscanf(matches[2], "%d", &month)
		_, _ = fmt.Sscanf(matches[3], "%d", &day)
		partDay := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)

		if partDay.Before(cutoffDay) {
			dropSQL := fmt.Sprintf("DROP TABLE IF EXISTS %s;", name)
			if err := db.Exec(dropSQL).Error; err != nil {
				return dropped, fmt.Errorf("DROP 契约事件分区表 [%s] 失败: %w", name, err)
			}
			dropped = append(dropped, name)
		}
	}

	return dropped, nil
}
