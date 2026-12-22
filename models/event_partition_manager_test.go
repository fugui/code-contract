package models

import (
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

func TestSCActionResultAvailableMsg_LayoutAndOffsets(t *testing.T) {
	// 16B 严格布局: errorCode:8B @0 (LE), actionId:4B @8 (LE int32), isCancelled:4B @12 (LE int32)
	buf := make([]byte, 16)
	binary.LittleEndian.PutUint64(buf[0:8], 0x1122334455667788)
	binary.LittleEndian.PutUint32(buf[8:12], uint32(1000113))
	binary.LittleEndian.PutUint32(buf[12:16], 1)

	errCode, actionID, isCancelled, err := ParseSCActionResultAvailableMsg(buf)
	if err != nil {
		t.Fatalf("ParseSCActionResultAvailableMsg failed: %v", err)
	}
	if errCode != 0x1122334455667788 {
		t.Fatalf("errorCode = 0x%x, want 0x1122334455667788", errCode)
	}
	if actionID != 1000113 {
		t.Fatalf("actionID = %d, want 1000113", actionID)
	}
	if isCancelled != 1 {
		t.Fatalf("isCancelled = %d, want 1", isCancelled)
	}

	// 有符号负数边界测试
	negBuf := make([]byte, 16)
	negID := int32(-42)
	binary.LittleEndian.PutUint32(negBuf[8:12], uint32(negID))
	_, gotNeg, _, err := ParseSCActionResultAvailableMsg(negBuf)
	if err != nil {
		t.Fatalf("ParseSCActionResultAvailableMsg negative failed: %v", err)
	}
	if gotNeg != -42 {
		t.Fatalf("negative actionID = %d, want -42", gotNeg)
	}

	// 长度异常边界
	for _, badLen := range []int{0, 15, 17} {
		if _, _, _, err := ParseSCActionResultAvailableMsg(make([]byte, badLen)); err == nil {
			t.Fatalf("expected error for len=%d", badLen)
		}
	}

	// BuildEventCorrelation 按 offset=8 提取 actionId
	corr, payloadMap, err := BuildEventCorrelation(buf, DefaultActionResultCorrelationField, DefaultActionResultCorrelationOffset, DefaultActionResultSchema)
	if err != nil {
		t.Fatalf("BuildEventCorrelation failed: %v", err)
	}
	if corr["actionId"] != int32(1000113) {
		t.Fatalf("correlation actionId = %#v, want int32(1000113)", corr["actionId"])
	}
	if payloadMap["isCancelled"] != int32(1) {
		t.Fatalf("payloadMap isCancelled = %#v, want int32(1)", payloadMap["isCancelled"])
	}
}

func TestDefaultContractEventBindingTemplates_CoversBothMSCAndESC(t *testing.T) {
	templates := DefaultContractEventBindingTemplates()
	if len(templates) < 2 {
		t.Fatalf("expected >= 2 default bindings (MSC_PARA_EVENT & ESC_PARA_EVENT), got %d", len(templates))
	}
	seen := map[string]bool{}
	for _, b := range templates {
		seen[b.Topic] = true
		off, ok := b.CorrelationOffsetValue()
		if b.CorrelationField != "actionId" || !ok || off != 8 {
			t.Fatalf("binding %s invalid correlation config: field=%s offset=%v", b.Topic, b.CorrelationField, b.CorrelationOffset)
		}
		if b.PayloadSchema != "SCActionResultAvailableMsg" || b.EntryOperation != "" || !b.Stateful {
			t.Fatalf("binding %s unexpected schema/entry: %+v", b.Topic, b)
		}
	}
	if !seen[DefaultTopicMSCParaEvent] || !seen[DefaultTopicESCParaEvent] {
		t.Fatalf("must include both MSC_PARA_EVENT and ESC_PARA_EVENT, got %+v", seen)
	}
}

func TestEventPartitionDDL_Invariants_GINOnlyOnJSONB(t *testing.T) {
	pm := &EventPartitionManager{}
	parentDDL := pm.EventParentTableDDL()
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS contract_event_records",
		"PRIMARY KEY (id, occurred_at)",
		"PARTITION BY RANGE (occurred_at)",
		"CHECK (side IN ('PUB','DELIVER'))",
		"ALTER TABLE contract_event_records ADD COLUMN IF NOT EXISTS uid INTEGER NOT NULL DEFAULT 0;",
		"ALTER TABLE contract_event_records ADD COLUMN IF NOT EXISTS publisher_arch_process_id BIGINT NOT NULL DEFAULT 0;",
		"ALTER TABLE contract_event_records ADD COLUMN IF NOT EXISTS binding_ids JSONB NOT NULL DEFAULT '[]';",
		"ALTER TABLE contract_event_records ADD COLUMN IF NOT EXISTS process_id BIGINT NOT NULL DEFAULT 0;",
		"USING GIN (correlation jsonb_path_ops)",
		"USING GIN (payload_json jsonb_path_ops)",
		"(session_id, topic, occurred_at)",
	} {
		if !strings.Contains(parentDDL, want) {
			t.Fatalf("parent DDL missing %q:\n%s", want, parentDDL)
		}
	}
	// 硬约束：绝不在 bytea 列建 GIN 索引
	lowerParent := strings.ToLower(parentDDL)
	if strings.Contains(lowerParent, "gin (payload_bytes") {
		t.Fatalf("forbidden GIN index on bytea column payload_bytes in parent DDL")
	}

	day := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	partName, partDDL := pm.EventDailyPartitionDDL(day)
	if partName != "contract_event_records_y2026m12d17" {
		t.Fatalf("partName = %q, want contract_event_records_y2026m12d17", partName)
	}
	if !strings.Contains(partDDL, "PARTITION OF contract_event_records") {
		t.Fatalf("partition DDL missing PARTITION OF contract_event_records:\n%s", partDDL)
	}
	// S5 硬约束：子分区 DDL 不得手写重复 GIN 索引（母表已定义 partitioned GIN，PG 自动继承 1 份）
	if strings.Contains(strings.ToLower(partDDL), "using gin") {
		t.Fatalf("duplicate GIN index DDL in daily partition DDL (parent partitioned index already propagates one):\n%s", partDDL)
	}
}

func TestEventPartitionManager_DBLifecycle(t *testing.T) {
	db := setupContractModelTestDB(t)
	pm := &EventPartitionManager{}

	if err := pm.EnsureParentTable(db); err != nil {
		t.Fatalf("EnsureParentTable failed: %v", err)
	}

	// 模拟存量环境缺列，验证 EnsureParentTable 幂等补齐 binding_ids 与 process_id
	if err := db.Exec(`ALTER TABLE contract_event_records DROP COLUMN binding_ids, DROP COLUMN process_id`).Error; err != nil {
		t.Fatalf("drop legacy columns failed: %v", err)
	}
	if err := pm.EnsureParentTable(db); err != nil {
		t.Fatalf("EnsureParentTable backfill failed: %v", err)
	}
	if !db.Migrator().HasColumn(&ContractEventRecord{}, "binding_ids") {
		t.Fatalf("expected binding_ids column to be backfilled by EnsureParentTable")
	}
	if !db.Migrator().HasColumn(&ContractEventRecord{}, "process_id") {
		t.Fatalf("expected process_id column to be backfilled by EnsureParentTable")
	}

	today := time.Now().UTC()
	oldDay := today.AddDate(0, 0, -40)
	createdParts, err := pm.EnsurePartitionsRange(db, today, today.AddDate(0, 0, 1))
	if err != nil || len(createdParts) == 0 {
		t.Fatalf("EnsurePartitionsRange failed: parts=%v err=%v", createdParts, err)
	}
	// S5 实测 pg_indexes：每个日分区只能有 2 个 GIN 索引（correlation 与 payload_json 各 1 份，严禁双份）
	var ginIndexes []string
	if err := db.Raw(`
		SELECT indexname FROM pg_indexes
		WHERE tablename = ? AND indexdef ILIKE '%USING gin%'
		ORDER BY indexname
	`, createdParts[0]).Scan(&ginIndexes).Error; err != nil {
		t.Fatalf("query pg_indexes failed: %v", err)
	}
	if len(ginIndexes) != 2 {
		t.Fatalf("expected exactly 2 GIN indexes on partition %s (no duplicates), got %d: %v", createdParts[0], len(ginIndexes), ginIndexes)
	}
	oldPart, err := pm.EnsureDailyPartition(db, oldDay)
	if err != nil {
		t.Fatalf("EnsureDailyPartition old failed: %v", err)
	}

	dropped, err := pm.PurgeExpiredPartitions(db, 30, today)
	if err != nil {
		t.Fatalf("PurgeExpiredPartitions failed: %v", err)
	}
	foundDropped := false
	for _, d := range dropped {
		if d == oldPart {
			foundDropped = true
			break
		}
	}
	if !foundDropped {
		t.Fatalf("expected old partition %s to be dropped, got %v", oldPart, dropped)
	}
}
