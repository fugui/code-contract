package models_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestADR46_PubsubObservationPartitionLifecycleAndCascade(t *testing.T) {
	db := testutil.SetupContractDB(t)
	pm := &models.PubsubObservationPartitionManager{}

	ddl := pm.ObservationParentTableDDL()
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS contract_pubsub_observation_records",
		"PARTITION BY RANGE (occurred_at)",
		"CHECK (side IN ('PUB','DELIVER'))",
		"CHECK (envelope_status IN ('OK','EMPTY_RAW','DECODE_FAILED'))",
		"uk_contract_por_source_seq",
	} {
		if !strings.Contains(ddl, want) {
			t.Fatalf("observation parent DDL missing %q", want)
		}
	}

	now := time.Now().UTC().Truncate(time.Second)
	oldDay := now.AddDate(0, 0, -10)
	if _, err := pm.EnsureDailyPartition(db, now); err != nil {
		t.Fatalf("EnsureDailyPartition today failed: %v", err)
	}
	oldPart, err := pm.EnsureDailyPartition(db, oldDay)
	if err != nil {
		t.Fatalf("EnsureDailyPartition old failed: %v", err)
	}

	// 同 span 连发 2 条相同 PUB 与 4 条相同 DELIVER 必须凭 source_seq 全部独立保留
	for seq := uint64(1); seq <= 6; seq++ {
		side := models.EventSidePub
		if seq > 2 {
			side = models.EventSideDeliver
		}
		rec := models.PubsubObservationRecord{
			OccurredAt:     now,
			ProductID:      1,
			VersionID:      10,
			AgentID:        100,
			SessionID:      5001,
			SourceSeq:      seq,
			ProcessID:      200,
			ArchProcessID:  300,
			Side:           side,
			Topic:          "AllProcessInfo",
			EnvelopeStatus: models.EnvelopeStatusOK,
			PayloadBytes:   []byte("same-bytes"),
			PayloadSHA256:  "same-sha",
			OrigLen:        10,
			TraceID:        "trace-1",
			SpanID:         "span-1",
			SampleRate:     1,
		}
		if err := db.Create(&rec).Error; err != nil {
			t.Fatalf("insert observation seq=%d failed: %v", seq, err)
		}
	}
	var cnt int64
	if err := db.Model(&models.PubsubObservationRecord{}).Where("session_id = ?", 5001).Count(&cnt).Error; err != nil {
		t.Fatal(err)
	}
	if cnt != 6 {
		t.Fatalf("expected 6 distinct observation rows, got %d", cnt)
	}

	// DeleteBySessionID 级联清理
	deleted, err := pm.DeleteBySessionID(db, 5001)
	if err != nil || deleted != 6 {
		t.Fatalf("DeleteBySessionID = (%d, %v), want (6, nil)", deleted, err)
	}

	// 7 天分区自动 DROP
	dropped, err := pm.PurgeExpiredPartitions(db, models.DefaultObservationRetentionDays, now)
	if err != nil {
		t.Fatalf("PurgeExpiredPartitions failed: %v", err)
	}
	foundOld := false
	for _, d := range dropped {
		if d == oldPart {
			foundOld = true
			break
		}
	}
	if !foundOld {
		t.Fatalf("expected expired 10-day partition %s to be dropped, got %v", oldPart, dropped)
	}

	// CanTrustDecode 门禁
	if !(models.PubsubObservationRecord{EnvelopeStatus: models.EnvelopeStatusOK, Truncated: false}).CanTrustDecode() {
		t.Fatal("OK + non-truncated should be trusted")
	}
	if (models.PubsubObservationRecord{EnvelopeStatus: models.EnvelopeStatusOK, Truncated: true}).CanTrustDecode() {
		t.Fatal("truncated record must NOT be trusted for decode")
	}
	if (models.PubsubObservationRecord{EnvelopeStatus: models.EnvelopeStatusDecodeFailed, Truncated: false}).CanTrustDecode() {
		t.Fatal("DECODE_FAILED must NOT be trusted for decode")
	}
	if (models.PubsubObservationRecord{EnvelopeStatus: models.EnvelopeStatusEmptyRaw, Truncated: false}).CanTrustDecode() {
		t.Fatal("EMPTY_RAW must NOT be trusted for business decode")
	}
}

func TestADR46_EventCatalogConditionalUniqueIndexesAndValidation(t *testing.T) {
	db := testutil.SetupContractDB(t)

	// 两条不同 is_dynamic=true 模板同时省略 topic 不撞空串唯一键，且连续两次导入可正确幂等去重更新
	dyn1 := models.ContractEventCatalog{
		ProductID:     7,
		VersionID:     1,
		IsDynamic:     true,
		TopicPattern:  "UNIT_STATUS_{unitId}",
		PayloadFormat: models.EventPayloadFormatProtobuf,
		PayloadType:   "UnitStatusMsg",
		Description:   "v1",
	}
	dyn2 := models.ContractEventCatalog{
		ProductID:     7,
		VersionID:     1,
		IsDynamic:     true,
		TopicPattern:  "DEVICE_DATA_{devId}",
		PayloadFormat: models.EventPayloadFormatRawBytes,
		Description:   "dev-v1",
	}
	if err := models.UpsertEventCatalog(db, &dyn1); err != nil {
		t.Fatalf("upsert dyn1 failed: %v", err)
	}
	if err := models.UpsertEventCatalog(db, &dyn2); err != nil {
		t.Fatalf("upsert dyn2 failed: %v", err)
	}

	// 再次导入 dyn1（更新描述与类型）应原地更新而非报错或重复
	dyn1Updated := dyn1
	dyn1Updated.ID = 0
	dyn1Updated.Description = "v2"
	if err := models.UpsertEventCatalog(db, &dyn1Updated); err != nil {
		t.Fatalf("re-upsert dyn1 failed: %v", err)
	}
	var dynRows []models.ContractEventCatalog
	if err := db.Where("product_id = ? AND version_id = ? AND is_dynamic = true", 7, 1).Order("topic_pattern ASC").Find(&dynRows).Error; err != nil {
		t.Fatal(err)
	}
	if len(dynRows) != 2 {
		t.Fatalf("expected 2 deduplicated dynamic catalog rows, got %d", len(dynRows))
	}
	if dynRows[1].TopicPattern != "UNIT_STATUS_{unitId}" || dynRows[1].Description != "v2" {
		t.Fatalf("expected updated dyn1 description=v2, got %+v", dynRows[1])
	}

	// 精确 topic 幂等去重
	exact := models.ContractEventCatalog{
		ProductID:            7,
		VersionID:            1,
		Topic:                "MSC_PARA_EVENT",
		PayloadFormat:        models.EventPayloadFormatCStruct,
		PayloadType:          "SCActionResultAvailableMsg",
		StructSize:           16,
		StructLayout:         datatypes.JSON(`[{"name":"errorCode","type":"uint64_le","offset":0},{"name":"actionId","type":"int32_le","offset":8,"is_correlation":true},{"name":"isCancelled","type":"int32_le","offset":12}]`),
		StatefulHint:         true,
		CorrelationFieldHint: "actionId",
	}
	if err := models.UpsertEventCatalog(db, &exact); err != nil {
		t.Fatalf("upsert exact failed: %v", err)
	}
	if exact.CatalogSHA256 == "" {
		t.Fatal("expected non-empty CatalogSHA256")
	}

	// 校验非法条目被拒：topic > 63B、互斥违反、C_STRUCT 越界、缺失 struct_size
	badCases := []models.ContractEventCatalog{
		{Topic: strings.Repeat("A", 64), PayloadFormat: models.EventPayloadFormatRawBytes},
		{Topic: "A", IsDynamic: true, TopicPattern: "A_{id}", PayloadFormat: models.EventPayloadFormatRawBytes},
		{Topic: "A", IsDynamic: false, TopicPattern: "A_{id}", PayloadFormat: models.EventPayloadFormatRawBytes},
		{Topic: "B", PayloadFormat: models.EventPayloadFormatCStruct, PayloadType: "Bad", StructSize: 0, StructLayout: datatypes.JSON(`[{"name":"x","type":"int32_le","offset":0}]`)},
		{Topic: "B", PayloadFormat: models.EventPayloadFormatCStruct, PayloadType: "Overflow", StructSize: 8, StructLayout: datatypes.JSON(`[{"name":"x","type":"int32_le","offset":6}]`)},
		{Topic: "B", PayloadFormat: models.EventPayloadFormatCStruct, PayloadType: "NoCorrFlag", StructSize: 8, StructLayout: datatypes.JSON(`[{"name":"actionId","type":"int32_le","offset":0}]`), CorrelationFieldHint: "actionId"},
	}
	for i := range badCases {
		if err := models.ValidateEventCatalogEntry(&badCases[i]); err == nil {
			t.Fatalf("badCases[%d] expected validation error, got nil", i)
		}
	}

	// 数据库 CHECK 约束直接拦住绕过应用层写入的互斥违规
	rawBad := db.Exec(`INSERT INTO contract_event_catalogs (product_id, version_id, topic, is_dynamic, topic_pattern, payload_format) VALUES (7, 1, 'X', true, 'X_{id}', 'RAW_BYTES')`)
	if rawBad.Error == nil {
		t.Fatal("expected DB CHECK constraint chk_contract_ec_topic_xor to reject mixed topic + topic_pattern")
	}

	// 规范 manifest_sha256：键序不同、带/不带自身 manifest_sha256 计算结果一致，数组顺序变化结果不同
	m1 := []byte(`{"schema_version":"1.0","events":[{"topic":"B"},{"topic":"A"}],"manifest_sha256":"ignored"}`)
	m2 := []byte(`{ "events" : [ { "topic": "B" }, { "topic": "A" } ], "schema_version": "1.0" }`)
	m3 := []byte(`{"schema_version":"1.0","events":[{"topic":"A"},{"topic":"B"}]}`)
	h1, err := models.ComputeCanonicalManifestSHA256(m1)
	if err != nil {
		t.Fatal(err)
	}
	h2, err := models.ComputeCanonicalManifestSHA256(m2)
	if err != nil {
		t.Fatal(err)
	}
	h3, err := models.ComputeCanonicalManifestSHA256(m3)
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 {
		t.Fatalf("canonical manifest sha256 mismatch for equivalent objects: %s vs %s", h1, h2)
	}
	if h1 == h3 {
		t.Fatalf("canonical manifest sha256 must preserve array order")
	}
}

func TestADR46_EventBindingFourStateDecouplingAndDraftNoShadow(t *testing.T) {
	db := testutil.SetupContractDB(t)
	one := uint64(1)

	// 全局有效绑定 (version=0, ENABLED)
	globalEnabled := models.ContractEventBinding{
		ProductID:           88,
		VersionID:           0,
		Topic:               "MSC_PARA_EVENT",
		EntryOperation:      "OpA",
		SubscriberProcessID: &one,
		Status:              models.EventBindingStatusEnabled,
		Enabled:             true,
		Stateful:            true,
		CorrelationField:    "actionId",
		CorrelationOffset:   models.IntPtr(0), // 合法偏移 0
		PayloadSchema:       "CustomStruct",
	}
	if err := db.Create(&globalEnabled).Error; err != nil {
		t.Fatal(err)
	}

	// 同版本下创建 DRAFT 草稿：不得参与 EffectiveEventBindings，也不得遮蔽全局有效项！
	v5Draft := models.ContractEventBinding{
		ProductID:           88,
		VersionID:           5,
		Topic:               "MSC_PARA_EVENT",
		EntryOperation:      "OpA",
		SubscriberProcessID: &one,
		Status:              models.EventBindingStatusDraft,
		Enabled:             true, // BeforeCreate 应强制归零
		InjectEnabled:       true, // BeforeCreate 应强制归零
		Stateful:            false,
		CorrelationOffset:   nil, // 未设置偏移
		PayloadSchema:       "RAW_BYTES",
	}
	if err := db.Create(&v5Draft).Error; err != nil {
		t.Fatal(err)
	}
	if v5Draft.Enabled || v5Draft.InjectEnabled || !v5Draft.IsDraft() {
		t.Fatalf("DRAFT binding must force enabled=false & inject_enabled=false, got %+v", v5Draft)
	}

	eff, err := models.EffectiveEventBindings(db, 88, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(eff) != 1 || eff[0].ID != globalEnabled.ID {
		t.Fatalf("DRAFT must NOT participate or shadow global enabled binding: got %+v", eff)
	}

	// 区分合法偏移 0 与未设置 nil（DB 往返 + JSON）
	var loadedZero, loadedNil models.ContractEventBinding
	if err := db.First(&loadedZero, globalEnabled.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&loadedNil, v5Draft.ID).Error; err != nil {
		t.Fatal(err)
	}
	if off, ok := loadedZero.CorrelationOffsetValue(); !ok || off != 0 {
		t.Fatalf("expected offset 0 (set=true), got (%d, %v)", off, ok)
	}
	if _, ok := loadedNil.CorrelationOffsetValue(); ok {
		t.Fatalf("expected nil offset (set=false), got %v", loadedNil.CorrelationOffset)
	}
	if loadedZero.SameCorrelationOffset(loadedNil) {
		t.Fatal("offset 0 and nil must not be considered equal")
	}
	rawZero, _ := json.Marshal(loadedZero)
	rawNil, _ := json.Marshal(loadedNil)
	if !strings.Contains(string(rawZero), `"correlation_offset":0`) {
		t.Fatalf("expected JSON to preserve correlation_offset:0, got %s", string(rawZero))
	}
	if !strings.Contains(string(rawNil), `"correlation_offset":null`) {
		t.Fatalf("expected JSON to preserve correlation_offset:null, got %s", string(rawNil))
	}

	// inject_enabled × stateful 组合门禁：B 类 (stateful=false) 禁开启 inject_enabled=true
	bType := models.ContractEventBinding{
		Status:        models.EventBindingStatusEnabled,
		Enabled:       true,
		Stateful:      false,
		InjectEnabled: true,
	}
	if err := bType.ValidateInjectGuard(); err == nil {
		t.Fatal("B-type (stateful=false) must be rejected from inject_enabled=true")
	}
	aTypeMissingField := models.ContractEventBinding{
		Status:        models.EventBindingStatusEnabled,
		Enabled:       true,
		Stateful:      true,
		InjectEnabled: true,
	}
	if err := aTypeMissingField.ValidateInjectGuard(); err == nil {
		t.Fatal("A-type without correlation_field must be rejected from inject_enabled=true")
	}
	aTypeOK := models.ContractEventBinding{
		Status:            models.EventBindingStatusEnabled,
		Enabled:           true,
		Stateful:          true,
		InjectEnabled:     true,
		CorrelationField:  "actionId",
		CorrelationOffset: models.IntPtr(8),
		PayloadSchema:     models.DefaultActionResultSchema,
	}
	if err := aTypeOK.ValidateInjectGuard(); err != nil {
		t.Fatalf("valid A-type binding should pass inject guard: %v", err)
	}
}
