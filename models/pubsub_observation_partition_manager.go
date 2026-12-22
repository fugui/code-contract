package models

import (
	"fmt"
	"regexp"
	"time"

	"gorm.io/gorm"
)

var pubsubObservationPartitionNameRegex = regexp.MustCompile(`^contract_pubsub_observation_records_y(\d{4})m(\d{2})d(\d{2})$`)

// PubsubObservationPartitionManager 负责 contract_pubsub_observation_records 物理分区母表与 7 天按日分区自动管理 (ADR-46 D5)
type PubsubObservationPartitionManager struct{}

// ObservationParentTableDDL 返回 contract_pubsub_observation_records 物理分区母表与索引 DDL
func (pm *PubsubObservationPartitionManager) ObservationParentTableDDL() string {
	return `
CREATE SEQUENCE IF NOT EXISTS contract_pubsub_observation_records_id_seq;

CREATE TABLE IF NOT EXISTS contract_pubsub_observation_records (
    id BIGINT NOT NULL DEFAULT nextval('contract_pubsub_observation_records_id_seq'),
    occurred_at TIMESTAMPTZ NOT NULL,
    product_id BIGINT NOT NULL DEFAULT 0,
    version_id BIGINT NOT NULL DEFAULT 0,
    agent_id BIGINT NOT NULL DEFAULT 0,
    session_id BIGINT NOT NULL,
    source_seq BIGINT NOT NULL DEFAULT 0,
    process_id BIGINT NOT NULL DEFAULT 0,
    arch_process_id BIGINT NOT NULL DEFAULT 0,
    side VARCHAR(16) NOT NULL CHECK (side IN ('PUB','DELIVER')),
    topic VARCHAR(64) NOT NULL,
    topic_id BIGINT NOT NULL DEFAULT 0,
    pid INTEGER NOT NULL DEFAULT 0,
    uid INTEGER NOT NULL DEFAULT 0,
    process_name VARCHAR(128) NOT NULL DEFAULT '',
    envelope_status VARCHAR(24) NOT NULL DEFAULT 'OK' CHECK (envelope_status IN ('OK','EMPTY_RAW','DECODE_FAILED')),
    payload_bytes BYTEA NOT NULL DEFAULT ''::bytea,
    payload_sha256 VARCHAR(64) NOT NULL DEFAULT '',
    orig_len INTEGER NOT NULL DEFAULT 0,
    truncated BOOLEAN NOT NULL DEFAULT FALSE,
    trace_id VARCHAR(32) NOT NULL DEFAULT '',
    span_id VARCHAR(32) NOT NULL DEFAULT '',
    father_span_id VARCHAR(32) NOT NULL DEFAULT '',
    sample_rate INTEGER NOT NULL DEFAULT 1,
    suppressed_count BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (id, occurred_at)
) PARTITION BY RANGE (occurred_at);

CREATE INDEX IF NOT EXISTS idx_contract_por_session_topic_ts ON contract_pubsub_observation_records (session_id, topic, occurred_at);
CREATE INDEX IF NOT EXISTS idx_contract_por_product_session ON contract_pubsub_observation_records (product_id, session_id);
CREATE INDEX IF NOT EXISTS idx_contract_por_prod_arch_topic_side ON contract_pubsub_observation_records (product_id, arch_process_id, topic, side);
CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_por_source_seq ON contract_pubsub_observation_records (session_id, agent_id, source_seq, occurred_at);
`
}

// EnsureParentTable 幂等创建观测记录分区母表与序列
func (pm *PubsubObservationPartitionManager) EnsureParentTable(db *gorm.DB) error {
	return db.Exec(pm.ObservationParentTableDDL()).Error
}

// FormatPartitionName 计算按日分区表名
func (pm *PubsubObservationPartitionManager) FormatPartitionName(date time.Time) string {
	d := date.UTC()
	return fmt.Sprintf("contract_pubsub_observation_records_y%04dm%02dd%02d", d.Year(), d.Month(), d.Day())
}

// ObservationDailyPartitionDDL 生成单日物理子分区 DDL
func (pm *PubsubObservationPartitionManager) ObservationDailyPartitionDDL(date time.Time) (string, string) {
	d := date.UTC()
	from := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 1)

	tableName := pm.FormatPartitionName(from)
	fromStr := from.Format("2006-01-02 15:04:05+00")
	toStr := to.Format("2006-01-02 15:04:05+00")

	ddl := fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS %s PARTITION OF contract_pubsub_observation_records
FOR VALUES FROM ('%s') TO ('%s');
`, tableName, fromStr, toStr)

	return tableName, ddl
}

// EnsureDailyPartition 幂等预建单日物理子分区
func (pm *PubsubObservationPartitionManager) EnsureDailyPartition(db *gorm.DB, date time.Time) (string, error) {
	tableName, ddl := pm.ObservationDailyPartitionDDL(date)
	if err := db.Exec(ddl).Error; err != nil {
		return "", fmt.Errorf("创建 Pub/Sub 观测子分区表 [%s] 失败: %w", tableName, err)
	}
	return tableName, nil
}

// EnsurePartitionsRange 批量预建时间范围内的按日子分区
func (pm *PubsubObservationPartitionManager) EnsurePartitionsRange(db *gorm.DB, from, to time.Time) ([]string, error) {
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

// PurgeExpiredPartitions 通过 DROP TABLE 物理清理超过保留期（默认 7 天）的观测记录子分区
func (pm *PubsubObservationPartitionManager) PurgeExpiredPartitions(db *gorm.DB, retentionDays int, now time.Time) ([]string, error) {
	if retentionDays <= 0 {
		retentionDays = DefaultObservationRetentionDays
	}
	cutoffDate := now.UTC().AddDate(0, 0, -retentionDays)
	cutoffDay := time.Date(cutoffDate.Year(), cutoffDate.Month(), cutoffDate.Day(), 0, 0, 0, 0, time.UTC)

	query := `
SELECT c.relname
FROM pg_inherits i
JOIN pg_class c ON c.oid = i.inhrelid
JOIN pg_class p ON p.oid = i.inhparent
WHERE p.relname = 'contract_pubsub_observation_records';
`
	var partitionNames []string
	if err := db.Raw(query).Scan(&partitionNames).Error; err != nil {
		return nil, fmt.Errorf("查询 Pub/Sub 观测分区子表列表失败: %w", err)
	}

	var dropped []string
	for _, name := range partitionNames {
		matches := pubsubObservationPartitionNameRegex.FindStringSubmatch(name)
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
				return dropped, fmt.Errorf("DROP Pub/Sub 观测分区表 [%s] 失败: %w", name, err)
			}
			dropped = append(dropped, name)
		}
	}

	return dropped, nil
}

// DeleteBySessionID 级联删除指定录制会话的全部观测记录（ADR-46 O-1）
func (pm *PubsubObservationPartitionManager) DeleteBySessionID(db *gorm.DB, sessionID uint64) (int64, error) {
	if db == nil || sessionID == 0 {
		return 0, nil
	}
	res := db.Where("session_id = ?", sessionID).Delete(&PubsubObservationRecord{})
	return res.RowsAffected, res.Error
}
