package models

import (
	"fmt"
	"regexp"
	"time"

	"gorm.io/gorm"
)

// DailyPartitionManager 提供按日范围物理分区的通用生命周期管理（母表建表、单日/范围预建分区、按保留期 DROP 清理）。
type DailyPartitionManager struct {
	TableName            string
	Label                string
	ParentDDL            string
	ExtraPartitionDDL    func(partitionTable string) string
	DefaultRetentionDays int
	nameRegex            *regexp.Regexp
}

func newDailyPartitionManager(spec DailyPartitionManager) *DailyPartitionManager {
	spec.nameRegex = regexp.MustCompile(`^` + regexp.QuoteMeta(spec.TableName) + `_y(\d{4})m(\d{2})d(\d{2})$`)
	return &spec
}

// EnsureParentTable 幂等创建物理分区母表及自增序列。
func (m *DailyPartitionManager) EnsureParentTable(db *gorm.DB) error {
	return db.Exec(m.ParentDDL).Error
}

// FormatPartitionName 计算按日分区表名（UTC）。
func (m *DailyPartitionManager) FormatPartitionName(date time.Time) string {
	d := date.UTC()
	return fmt.Sprintf("%s_y%04dm%02dd%02d", m.TableName, d.Year(), d.Month(), d.Day())
}

// DailyPartitionDDL 生成单日物理子分区 DDL。
func (m *DailyPartitionManager) DailyPartitionDDL(date time.Time) (string, string) {
	d := date.UTC()
	from := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 1)

	tableName := m.FormatPartitionName(from)
	fromStr := from.Format("2006-01-02 15:04:05+00")
	toStr := to.Format("2006-01-02 15:04:05+00")

	extra := ""
	if m.ExtraPartitionDDL != nil {
		extra = m.ExtraPartitionDDL(tableName)
	}
	ddl := fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS %s PARTITION OF %s
FOR VALUES FROM ('%s') TO ('%s');
%s`, tableName, m.TableName, fromStr, toStr, extra)
	return tableName, ddl
}

// EnsureDailyPartition 幂等预建单日物理子分区。
func (m *DailyPartitionManager) EnsureDailyPartition(db *gorm.DB, date time.Time) (string, error) {
	tableName, ddl := m.DailyPartitionDDL(date)
	if err := db.Exec(ddl).Error; err != nil {
		return "", fmt.Errorf("创建%s子分区表 [%s] 失败: %w", m.Label, tableName, err)
	}
	return tableName, nil
}

// EnsurePartitionsRange 批量预建时间范围内的按日子分区。
func (m *DailyPartitionManager) EnsurePartitionsRange(db *gorm.DB, from, to time.Time) ([]string, error) {
	var created []string
	curr := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC)
	end := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, time.UTC)

	for !curr.After(end) {
		name, err := m.EnsureDailyPartition(db, curr)
		if err != nil {
			return created, err
		}
		created = append(created, name)
		curr = curr.AddDate(0, 0, 1)
	}
	return created, nil
}

// PurgeExpiredPartitions 通过 DROP TABLE 物理清理超过保留期 (retentionDays) 的历史子分区。
func (m *DailyPartitionManager) PurgeExpiredPartitions(db *gorm.DB, retentionDays int, now time.Time) ([]string, error) {
	if retentionDays <= 0 && m.DefaultRetentionDays > 0 {
		retentionDays = m.DefaultRetentionDays
	}
	cutoffDate := now.UTC().AddDate(0, 0, -retentionDays)
	cutoffDay := time.Date(cutoffDate.Year(), cutoffDate.Month(), cutoffDate.Day(), 0, 0, 0, 0, time.UTC)

	var partitionNames []string
	if err := db.Raw(`
SELECT c.relname
FROM pg_inherits i
JOIN pg_class c ON c.oid = i.inhrelid
JOIN pg_class p ON p.oid = i.inhparent
WHERE p.relname = ?;
`, m.TableName).Scan(&partitionNames).Error; err != nil {
		return nil, fmt.Errorf("查询%s分区子表列表失败: %w", m.Label, err)
	}

	var dropped []string
	for _, name := range partitionNames {
		matches := m.nameRegex.FindStringSubmatch(name)
		if len(matches) != 4 {
			continue
		}
		var year, month, day int
		_, _ = fmt.Sscanf(matches[1], "%d", &year)
		_, _ = fmt.Sscanf(matches[2], "%d", &month)
		_, _ = fmt.Sscanf(matches[3], "%d", &day)
		partDay := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)

		if partDay.Before(cutoffDay) {
			if err := db.Exec(fmt.Sprintf("DROP TABLE IF EXISTS %s;", name)).Error; err != nil {
				return dropped, fmt.Errorf("DROP %s分区表 [%s] 失败: %w", m.Label, name, err)
			}
			dropped = append(dropped, name)
		}
	}
	return dropped, nil
}

var (
	rpcPartitionMgr = newDailyPartitionManager(DailyPartitionManager{
		TableName: "contract_rpc_records",
		Label:     "",
		ParentDDL: `
CREATE SEQUENCE IF NOT EXISTS contract_rpc_records_id_seq;

CREATE TABLE IF NOT EXISTS contract_rpc_records (
    id BIGINT NOT NULL DEFAULT nextval('contract_rpc_records_id_seq'),
    created_at TIMESTAMPTZ NOT NULL,
    product_id BIGINT NOT NULL DEFAULT 0,
    session_id BIGINT NOT NULL,
    seq_no BIGINT NOT NULL,
    agent_id BIGINT NOT NULL,
    process_id BIGINT NOT NULL,
    captured_pid INTEGER NOT NULL,
    conn_key VARCHAR(128) NOT NULL,
    direction VARCHAR(16) NOT NULL,
    exchange_type VARCHAR(24) NOT NULL DEFAULT 'UNARY',
    src_addr VARCHAR(64) NOT NULL,
    dst_addr VARCHAR(64) NOT NULL,
    req_captured_at_ns BIGINT NOT NULL,
    rsp_captured_at_ns BIGINT,
    latency_us BIGINT,
    transport_proto SMALLINT NOT NULL DEFAULT 1,
    sno NUMERIC(20,0) NOT NULL,
    req_type SMALLINT NOT NULL DEFAULT 0,
    rsp_seg_count INTEGER NOT NULL DEFAULT 0,
    is_packed SMALLINT NOT NULL DEFAULT 1,
    service_name VARCHAR(128) NOT NULL DEFAULT '',
    operation VARCHAR(128) NOT NULL DEFAULT '',
    status_code NUMERIC(20,0) NOT NULL DEFAULT 0,
    trace_id VARCHAR(32) NOT NULL DEFAULT '',
    span_id VARCHAR(32) NOT NULL DEFAULT '',
    father_span_id VARCHAR(32) NOT NULL DEFAULT '',
    subsystem_id BIGINT,
    src_arch_process_id BIGINT,
    dst_arch_process_id BIGINT,
    src_module_id BIGINT,
    src_attribution_mode VARCHAR(32) NOT NULL DEFAULT '',
    src_candidate_module_ids JSONB,
    dst_module_id BIGINT,
    dst_contract_id BIGINT,
    headers_json JSONB NOT NULL DEFAULT '{}',
    schema_id BIGINT,
    schema_version INTEGER,
    decode_status VARCHAR(32) NOT NULL DEFAULT '',
    payload_json JSONB NOT NULL DEFAULT '{}',
    req_payload_sha256 VARCHAR(64) NOT NULL DEFAULT '',
    raw_req_packet BYTEA,
    raw_rsp_packet BYTEA,
    is_truncated BOOLEAN NOT NULL DEFAULT FALSE,
    is_replayable BOOLEAN NOT NULL DEFAULT TRUE,
    PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);

CREATE INDEX IF NOT EXISTS idx_contract_rr_payload_gin ON contract_rpc_records USING GIN (payload_json jsonb_path_ops);
CREATE INDEX IF NOT EXISTS idx_contract_rr_session_seq ON contract_rpc_records (session_id, seq_no);
CREATE INDEX IF NOT EXISTS idx_contract_rr_session_svc ON contract_rpc_records (session_id, service_name, operation);
CREATE INDEX IF NOT EXISTS idx_contract_rr_conn_sno ON contract_rpc_records (conn_key, sno);
CREATE INDEX IF NOT EXISTS idx_contract_rr_session_req_ns ON contract_rpc_records (session_id, req_captured_at_ns, id);
ALTER TABLE contract_rpc_records ADD COLUMN IF NOT EXISTS product_id BIGINT NOT NULL DEFAULT 0;
ALTER TABLE contract_rpc_records ADD COLUMN IF NOT EXISTS dst_contract_id BIGINT;
ALTER TABLE contract_rpc_records ADD COLUMN IF NOT EXISTS src_arch_process_id BIGINT;
ALTER TABLE contract_rpc_records ADD COLUMN IF NOT EXISTS dst_arch_process_id BIGINT;
CREATE INDEX IF NOT EXISTS idx_contract_rr_product_session ON contract_rpc_records (product_id, session_id);
CREATE INDEX IF NOT EXISTS idx_contract_rr_dst_contract ON contract_rpc_records (dst_contract_id) WHERE dst_contract_id IS NOT NULL;
`,
		ExtraPartitionDDL: func(tableName string) string {
			return fmt.Sprintf("\nCREATE INDEX IF NOT EXISTS idx_%s_payload_gin ON %s USING GIN (payload_json jsonb_path_ops);\n", tableName, tableName)
		},
	})

	eventPartitionMgr = newDailyPartitionManager(DailyPartitionManager{
		TableName: "contract_event_records",
		Label:     "契约事件",
		ParentDDL: `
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
`,
	})

	pubsubObservationPartitionMgr = newDailyPartitionManager(DailyPartitionManager{
		TableName:            "contract_pubsub_observation_records",
		Label:                "Pub/Sub 观测",
		DefaultRetentionDays: DefaultObservationRetentionDays,
		ParentDDL: `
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
`,
	})
)

// PartitionManager 负责 contract_rpc_records 物理分区母表与按日分区的自动生命周期管理。
type PartitionManager struct{}

var partitionNameRegex = rpcPartitionMgr.nameRegex

func (pm *PartitionManager) EnsureParentTable(db *gorm.DB) error {
	return rpcPartitionMgr.EnsureParentTable(db)
}

func (pm *PartitionManager) FormatPartitionName(date time.Time) string {
	return rpcPartitionMgr.FormatPartitionName(date)
}

func (pm *PartitionManager) EnsureDailyPartition(db *gorm.DB, date time.Time) (string, error) {
	return rpcPartitionMgr.EnsureDailyPartition(db, date)
}

func (pm *PartitionManager) EnsurePartitionsRange(db *gorm.DB, from, to time.Time) ([]string, error) {
	return rpcPartitionMgr.EnsurePartitionsRange(db, from, to)
}

func (pm *PartitionManager) PurgeExpiredPartitions(db *gorm.DB, retentionDays int, now time.Time) ([]string, error) {
	return rpcPartitionMgr.PurgeExpiredPartitions(db, retentionDays, now)
}

// EnsureArchProcessPartitionIndexes 幂等在母表建立 ON ONLY 索引并逐分区并发挂接物理进程归因索引 (M30b, ADR-24 §4.6)。
func (pm *PartitionManager) EnsureArchProcessPartitionIndexes(db *gorm.DB) error {
	parentDDL := `
CREATE INDEX IF NOT EXISTS idx_contract_rr_src_arch_proc ON ONLY contract_rpc_records (src_arch_process_id);
CREATE INDEX IF NOT EXISTS idx_contract_rr_dst_arch_proc ON ONLY contract_rpc_records (dst_arch_process_id);
`
	if err := db.Exec(parentDDL).Error; err != nil {
		return fmt.Errorf("创建母表物理进程归因索引失败: %w", err)
	}

	var partitionNames []string
	if err := db.Raw(`
SELECT c.relname
FROM pg_inherits i
JOIN pg_class c ON c.oid = i.inhrelid
JOIN pg_class p ON p.oid = i.inhparent
WHERE p.relname = 'contract_rpc_records'
ORDER BY c.relname ASC
`).Scan(&partitionNames).Error; err != nil {
		return fmt.Errorf("查询 RPC 记录分区子表失败: %w", err)
	}

	type archColIdx struct {
		parentIdx string
		col       string
		suffix    string
	}
	specs := []archColIdx{
		{parentIdx: "idx_contract_rr_src_arch_proc", col: "src_arch_process_id", suffix: "src_arch_proc"},
		{parentIdx: "idx_contract_rr_dst_arch_proc", col: "dst_arch_process_id", suffix: "dst_arch_proc"},
	}

	for _, partName := range partitionNames {
		if !rpcPartitionMgr.nameRegex.MatchString(partName) {
			continue
		}
		for _, sp := range specs {
			partIdxName := fmt.Sprintf("idx_%s_%s", partName, sp.suffix)
			var attached int64
			if err := db.Raw(`
SELECT COUNT(*)
FROM pg_inherits i
JOIN pg_class p ON p.oid = i.inhparent
JOIN pg_class c ON c.oid = i.inhrelid
JOIN pg_index ci ON ci.indexrelid = c.oid
JOIN pg_class tbl ON tbl.oid = ci.indrelid
WHERE p.relname = ? AND tbl.relname = ? AND ci.indisvalid
`, sp.parentIdx, partName).Scan(&attached).Error; err != nil {
				return err
			}
			if attached > 0 {
				continue
			}

			var idxExists int64
			if err := db.Raw(`SELECT COUNT(*) FROM pg_indexes WHERE tablename = ? AND indexname = ?`, partName, partIdxName).Scan(&idxExists).Error; err != nil {
				return err
			}
			if idxExists == 0 {
				// 重置在事务内建表，不能用另一个连接访问尚未提交的分区。
				concurrently := "CONCURRENTLY "
				if _, inTx := db.Statement.ConnPool.(gorm.TxCommitter); inTx {
					concurrently = ""
				}
				createSQL := fmt.Sprintf("CREATE INDEX %sIF NOT EXISTS %s ON %s (%s)", concurrently, partIdxName, partName, sp.col)
				if err := db.Exec(createSQL).Error; err != nil {
					return fmt.Errorf("创建分区索引 [%s] 失败: %w", partIdxName, err)
				}
			}
			attachSQL := fmt.Sprintf("ALTER INDEX %s ATTACH PARTITION %s", sp.parentIdx, partIdxName)
			if err := db.Exec(attachSQL).Error; err != nil {
				return fmt.Errorf("挂接分区索引 [%s -> %s] 失败: %w", partIdxName, sp.parentIdx, err)
			}
		}
	}
	return nil
}

// EventPartitionManager 负责 contract_event_records 物理分区母表与按日分区的自动生命周期管理 (ADR-42 D3)。
type EventPartitionManager struct{}

func (pm *EventPartitionManager) EventParentTableDDL() string {
	return eventPartitionMgr.ParentDDL
}

func (pm *EventPartitionManager) EnsureParentTable(db *gorm.DB) error {
	return eventPartitionMgr.EnsureParentTable(db)
}

func (pm *EventPartitionManager) FormatPartitionName(date time.Time) string {
	return eventPartitionMgr.FormatPartitionName(date)
}

func (pm *EventPartitionManager) EventDailyPartitionDDL(date time.Time) (string, string) {
	return eventPartitionMgr.DailyPartitionDDL(date)
}

func (pm *EventPartitionManager) EnsureDailyPartition(db *gorm.DB, date time.Time) (string, error) {
	return eventPartitionMgr.EnsureDailyPartition(db, date)
}

func (pm *EventPartitionManager) EnsurePartitionsRange(db *gorm.DB, from, to time.Time) ([]string, error) {
	return eventPartitionMgr.EnsurePartitionsRange(db, from, to)
}

func (pm *EventPartitionManager) PurgeExpiredPartitions(db *gorm.DB, retentionDays int, now time.Time) ([]string, error) {
	return eventPartitionMgr.PurgeExpiredPartitions(db, retentionDays, now)
}

// PubsubObservationPartitionManager 负责 contract_pubsub_observation_records 物理分区母表与 7 天按日分区自动管理 (ADR-46 D5)。
type PubsubObservationPartitionManager struct{}

func (pm *PubsubObservationPartitionManager) ObservationParentTableDDL() string {
	return pubsubObservationPartitionMgr.ParentDDL
}

func (pm *PubsubObservationPartitionManager) EnsureParentTable(db *gorm.DB) error {
	return pubsubObservationPartitionMgr.EnsureParentTable(db)
}

func (pm *PubsubObservationPartitionManager) FormatPartitionName(date time.Time) string {
	return pubsubObservationPartitionMgr.FormatPartitionName(date)
}

func (pm *PubsubObservationPartitionManager) ObservationDailyPartitionDDL(date time.Time) (string, string) {
	return pubsubObservationPartitionMgr.DailyPartitionDDL(date)
}

func (pm *PubsubObservationPartitionManager) EnsureDailyPartition(db *gorm.DB, date time.Time) (string, error) {
	return pubsubObservationPartitionMgr.EnsureDailyPartition(db, date)
}

func (pm *PubsubObservationPartitionManager) EnsurePartitionsRange(db *gorm.DB, from, to time.Time) ([]string, error) {
	return pubsubObservationPartitionMgr.EnsurePartitionsRange(db, from, to)
}

func (pm *PubsubObservationPartitionManager) PurgeExpiredPartitions(db *gorm.DB, retentionDays int, now time.Time) ([]string, error) {
	return pubsubObservationPartitionMgr.PurgeExpiredPartitions(db, retentionDays, now)
}

// DeleteBySessionID 级联删除指定录制会话的全部观测记录（ADR-46 O-1）。
func (pm *PubsubObservationPartitionManager) DeleteBySessionID(db *gorm.DB, sessionID uint64) (int64, error) {
	if db == nil || sessionID == 0 {
		return 0, nil
	}
	res := db.Where("session_id = ?", sessionID).Delete(&PubsubObservationRecord{})
	return res.RowsAffected, res.Error
}
