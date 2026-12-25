package recorder

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/datatypes"
)

func TestADR46_EnvelopeStatusAndTruncatedGuards(t *testing.T) {
	// 构造 16B 数据且偏移 8 恰好为 int32(7)，验证剥壳失败 (DECODE_FAILED) 绝不产出 actionId=7 或进入契约层
	rawWithAction7 := make([]byte, 16)
	binary.LittleEndian.PutUint32(rawWithAction7[8:12], 7)

	binding := &models.ContractEventBinding{
		ID:                101,
		Topic:             models.DefaultTopicMSCParaEvent,
		CorrelationField:  "actionId",
		CorrelationOffset: models.IntPtr(8),
		PayloadSchema:     models.DefaultActionResultSchema,
		Status:            models.EventBindingStatusEnabled,
		Enabled:           true,
		Stateful:          true,
	}

	// 1. DECODE_FAILED 帧禁止进入契约层
	if _, err := BuildContractEventRecord(1, 10, agentproto.ContractEventFrame{
		Topic:            models.DefaultTopicMSCParaEvent,
		Side:             models.EventSidePub,
		EnvelopeStatus:   agentproto.EnvelopeStatusDecodeFailed,
		PayloadBytes:     rawWithAction7,
		RawDataWithTrace: rawWithAction7,
		CapturedAtNs:     time.Now().UnixNano(),
	}, binding); err == nil {
		t.Fatal("DECODE_FAILED frame must be rejected by BuildContractEventRecord")
	}

	// 2. 截断帧禁止进入契约层
	if _, err := BuildContractEventRecord(1, 10, agentproto.ContractEventFrame{
		Topic:          models.DefaultTopicMSCParaEvent,
		Side:           models.EventSidePub,
		EnvelopeStatus: agentproto.EnvelopeStatusOK,
		PayloadBytes:   rawWithAction7,
		Truncated:      true,
		CapturedAtNs:   time.Now().UnixNano(),
	}, binding); err == nil {
		t.Fatal("truncated frame must be rejected by BuildContractEventRecord")
	}

	// 3. 观测层记录：DECODE_FAILED 保留原始字节仅用于 Hex 诊断，清空 trace/span，且 CanTrustDecode() == false
	obsFail, err := BuildPubsubObservationRecord(1, 2, 10, 20, 30, 40, agentproto.PubsubObservationFrame{
		Topic:            models.DefaultTopicMSCParaEvent,
		Side:             models.EventSideDeliver,
		EnvelopeStatus:   agentproto.EnvelopeStatusDecodeFailed,
		RawDataWithTrace: rawWithAction7,
		OrigLen:          16,
		TraceID:          99999,
		SpanID:           88888,
		FatherSpanID:     77777,
		CapturedAtNs:     time.Now().UnixNano(),
	})
	if err != nil {
		t.Fatalf("BuildPubsubObservationRecord(DECODE_FAILED) err = %v", err)
	}
	if obsFail.EnvelopeStatus != models.EnvelopeStatusDecodeFailed {
		t.Fatalf("got status %q, want DECODE_FAILED", obsFail.EnvelopeStatus)
	}
	if obsFail.CanTrustDecode() {
		t.Fatal("DECODE_FAILED observation must NOT allow trusted decode")
	}
	if obsFail.TraceID != "" || obsFail.SpanID != "" || obsFail.FatherSpanID != "" {
		t.Fatalf("DECODE_FAILED observation must clear trace/span fields, got trace=%q span=%q", obsFail.TraceID, obsFail.SpanID)
	}
	if len(obsFail.PayloadBytes) != 16 {
		t.Fatalf("expected raw wire bytes preserved for owner hex, got len=%d", len(obsFail.PayloadBytes))
	}

	// 4. EMPTY_RAW 与 DECODE_FAILED 严格区分
	obsEmpty, err := BuildPubsubObservationRecord(1, 2, 10, 20, 30, 40, agentproto.PubsubObservationFrame{
		Topic:          "HEARTBEAT_PING",
		Side:           models.EventSidePub,
		EnvelopeStatus: agentproto.EnvelopeStatusEmptyRaw,
		TraceID:        12345,
		SpanID:         67890,
		CapturedAtNs:   time.Now().UnixNano(),
	})
	if err != nil {
		t.Fatalf("BuildPubsubObservationRecord(EMPTY_RAW) err = %v", err)
	}
	if obsEmpty.EnvelopeStatus != models.EnvelopeStatusEmptyRaw || len(obsEmpty.PayloadBytes) != 0 {
		t.Fatalf("EMPTY_RAW mismatch: status=%q len=%d", obsEmpty.EnvelopeStatus, len(obsEmpty.PayloadBytes))
	}
	if obsEmpty.TraceID != "12345" || obsEmpty.SpanID != "67890" {
		t.Fatalf("EMPTY_RAW should preserve valid trace/span, got trace=%q span=%q", obsEmpty.TraceID, obsEmpty.SpanID)
	}

	// 5. Truncated 观测记录 CanTrustDecode() == false
	obsTrunc, err := BuildPubsubObservationRecord(1, 2, 10, 20, 30, 40, agentproto.PubsubObservationFrame{
		Topic:          "ProcessInfo",
		Side:           models.EventSideDeliver,
		EnvelopeStatus: agentproto.EnvelopeStatusOK,
		PayloadBytes:   make([]byte, 4096),
		OrigLen:        10513,
		Truncated:      true,
		CapturedAtNs:   time.Now().UnixNano(),
	})
	if err != nil {
		t.Fatalf("BuildPubsubObservationRecord(truncated) err = %v", err)
	}
	if obsTrunc.CanTrustDecode() {
		t.Fatal("truncated observation must NOT allow trusted decode")
	}
}

func TestADR46_AuthorizationMatrix_BuildObservationTargets(t *testing.T) {
	uid := uint32(1000)
	pubArchID := uint64(50)
	subArchID := uint64(60)

	capWithBlind, _ := json.Marshal(agentproto.ContractEventCapability{
		Supported:        true,
		TargetFilter:     true,
		BlindObservation: true,
	})
	capLegacy, _ := json.Marshal(agentproto.ContractEventCapability{
		Supported:        true,
		TargetFilter:     true,
		BlindObservation: false,
	})

	agentModern := &models.Agent{ID: 1, EventChannelCapability: datatypes.JSON(capWithBlind)}
	agentLegacy := &models.Agent{ID: 2, EventChannelCapability: datatypes.JSON(capLegacy)}

	subProc := models.Process{
		ID:                11,
		AgentID:           1,
		ArchProcessID:     subArchID,
		Name:              "wal",
		CSGEndpoint:       "10.0.0.1:9000",
		ResolvedUID:       &uid,
		ResolvedPID:       2001,
		ProbeDesiredState: "ARMED",
	}
	pubProc := models.Process{
		ID:                12,
		AgentID:           1,
		ArchProcessID:     pubArchID,
		Name:              "sc",
		CSGEndpoint:       "10.0.0.1:9000",
		ResolvedUID:       &uid,
		ResolvedPID:       2002,
		ProbeDesiredState: "ARMED",
	}
	binding := models.ContractEventBinding{
		ID:                  1,
		Topic:               models.DefaultTopicMSCParaEvent,
		PublisherProcessID:  &pubArchID,
		SubscriberProcessID: &subArchID,
		Status:              models.EventBindingStatusEnabled,
		Enabled:             true,
		Stateful:            true,
	}

	// 场景 1: 明选 wal，sc 由 auto_publisher_heal 自动补挂
	evTargets, _ := eventTargets(agentModern, []models.Process{subProc}, []models.Process{subProc, pubProc}, []models.ContractEventBinding{binding}, nil)
	if len(evTargets) != 1 || evTargets[0].ProcessID != pubProc.ID || evTargets[0].Source != "auto_publisher_heal" {
		t.Fatalf("expected auto_publisher_heal for sc, got %+v", evTargets)
	}
	obsTargets, obsDiags := buildObservationTargets(agentModern, []models.Process{subProc}, true)
	if len(obsDiags) != 0 {
		t.Fatalf("unexpected obs diags: %+v", obsDiags)
	}
	if len(obsTargets) != 1 || obsTargets[0].ProcessID != subProc.ID {
		t.Fatalf("only explicitly selected process (wal) may enter ObservationTargets, got %+v", obsTargets)
	}
	if !obsTargets[0].AllowPub || !obsTargets[0].AllowSub {
		t.Fatalf("selected process with blind=true must allow PUB+SUB, got %+v", obsTargets[0])
	}

	// 场景 2: blindEnabled=false -> 不构造任何观测目标
	if offTargets, _ := buildObservationTargets(agentModern, []models.Process{subProc}, false); len(offTargets) != 0 {
		t.Fatalf("blind=false must return empty ObservationTargets, got %+v", offTargets)
	}

	// 场景 3: 旧版 Agent 未协商 blind_observation -> 降级诊断且不构造观测目标
	subLegacy := subProc
	subLegacy.AgentID = agentLegacy.ID
	legTargets, legDiags := buildObservationTargets(agentLegacy, []models.Process{subLegacy}, true)
	if len(legTargets) != 0 || len(legDiags) == 0 || legDiags[0].Status != "OBS_DEGRADED" {
		t.Fatalf("legacy agent must degrade cleanly with OBS_DEGRADED, targets=%+v diags=%+v", legTargets, legDiags)
	}
}

func TestADR46_ObservationIngestorBackpressureAndSixLayerMerge(t *testing.T) {
	db := testutil.SetupContractDB(t)
	ing := NewObservationIngestor(db, 4) // 小有界队列便于触发背压
	defer ing.Close()
	ing.SetTestWriteDelay(35 * time.Millisecond)

	now := time.Now().UTC()
	var enqueued, dropped uint64
	for seq := uint64(1); seq <= 80; seq++ {
		rec := &models.PubsubObservationRecord{
			OccurredAt:     now,
			ProductID:      1,
			VersionID:      1,
			AgentID:        10,
			SessionID:      501,
			SourceSeq:      seq,
			ProcessID:      20,
			ArchProcessID:  30,
			Side:           models.EventSideDeliver,
			Topic:          "SWP_EH_EVENT",
			PID:            4001,
			UID:            1000,
			ProcessName:    "wal",
			EnvelopeStatus: models.EnvelopeStatusOK,
			PayloadBytes:   []byte("payload"),
			PayloadSHA256:  "abc",
			OrigLen:        7,
			SampleRate:     1,
		}
		if ing.EnqueueRecord(rec) {
			enqueued++
		} else {
			dropped++
		}
	}
	if dropped == 0 {
		t.Fatal("expected bounded async queue to drop overflow records under slow DB pressure")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srvStats := ing.FlushSession(ctx, 501)

	var dbCount int64
	if err := db.Model(&models.PubsubObservationRecord{}).Where("session_id = ?", 501).Count(&dbCount).Error; err != nil {
		t.Fatalf("count persisted observations: %v", err)
	}
	if uint64(dbCount) != enqueued {
		t.Fatalf("persisted count=%d != enqueued=%d", dbCount, enqueued)
	}

	// 验证六层对账合并
	agentEntries := []agentproto.ObservationSuppressionEntry{{
		AgentID:            10,
		PID:                4001,
		Topic:              "SWP_EH_EVENT",
		Side:               models.EventSideDeliver,
		PreSampleHits:      200,
		ActiveSuppressed:   100,
		KernelRingbufDrops: 12,
		AgentBufferDrops:   8,
		DrainTimeoutDrops:  0,
	}}
	agentTotals := []agentproto.ObservationStatsTotals{{
		PreSampleHits:      200,
		ActiveSuppressed:   100,
		KernelRingbufDrops: 12,
		AgentBufferDrops:   8,
	}}
	merged, totals := MergeObservationSuppressionStats(agentEntries, agentTotals, srvStats)
	if len(merged) != 1 {
		t.Fatalf("expected 1 merged stat row, got %d", len(merged))
	}
	if totals.PreSampleHits != 200 || totals.ActiveSuppressed != 100 || totals.KernelRingbufDrops != 12 ||
		totals.AgentBufferDrops != 8 || totals.ServerQueueDrops != dropped || totals.PersistedCount != enqueued {
		t.Fatalf("six-layer totals mismatch: %+v (want serverDrops=%d persisted=%d)", totals, dropped, enqueued)
	}
	if !merged[0].SampledOnlyEstimate {
		t.Fatal("expected SampledOnlyEstimate=true when ActiveSuppressed > 0")
	}
}

func TestADR46_OrchestratorServerGuard_CascadeDeleteAndRetention(t *testing.T) {
	db := testutil.SetupContractDB(t)
	orch := NewOrchestrator(db, nil)
	defer orch.obsIngestor.Close()

	// 创建开启盲录的会话：仅明选 process 101，未选 process 102（模拟 auto_publisher_heal 或已移除进程）
	sess := models.RecordingSession{
		ProductID:               7,
		SessionNo:               "REC-ADR46-GUARD",
		Name:                    "盲录授权核验会话",
		Scope:                   models.ScopePrivate,
		OwnerID:                 1,
		Status:                  models.SessionStatusCompleted,
		LeasedAgentIDs:          datatypes.JSON(`[5]`),
		TargetProcessIDs:        datatypes.JSON(`[101]`),
		ProcessSnapshots:        datatypes.JSON(`[{"process_id":101,"arch_process_id":88,"name":"wal"}]`),
		ContractSnapshots:       datatypes.JSON(`{"5":{"version_id":12}}`),
		BlindObservationEnabled: true,
	}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}

	makePayload := func(topic string, seq uint64, pid uint32) []byte {
		b, _ := json.Marshal(agentproto.PubsubObservationFrame{
			Topic:          topic,
			Side:           models.EventSideDeliver,
			PID:            pid,
			UID:            1000,
			ProcessName:    "wal",
			SourceSeq:      seq,
			EnvelopeStatus: agentproto.EnvelopeStatusOK,
			PayloadBytes:   []byte("hello"),
			OrigLen:        5,
			CapturedAtNs:   time.Now().UnixNano(),
		})
		return b
	}

	// 1. 合法进程 101 + 合法 Agent 5 -> 应落库
	orch.handlePubsubObservationPayload(context.Background(), sess.ID, 5, agentproto.EnvelopeHeader{
		SessionOrTaskID: sess.ID,
		ProcessID:       101,
		CapturedPID:     3001,
	}, makePayload("WAC_STATUS_TOPIC_CHANGED", 1, 3001))

	// 2. 非明选进程 102（例如仅 auto_publisher_heal）-> 服务端必须丢弃
	orch.handlePubsubObservationPayload(context.Background(), sess.ID, 5, agentproto.EnvelopeHeader{
		SessionOrTaskID: sess.ID,
		ProcessID:       102,
		CapturedPID:     3002,
	}, makePayload("SECRET_OTHER_TOPIC", 2, 3002))

	// 3. Agent ID 不匹配 -> 服务端必须丢弃
	orch.handlePubsubObservationPayload(context.Background(), sess.ID, 999, agentproto.EnvelopeHeader{
		SessionOrTaskID: sess.ID,
		ProcessID:       101,
		CapturedPID:     3001,
	}, makePayload("WRONG_AGENT_TOPIC", 3, 3001))

	flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	orch.obsIngestor.FlushSession(flushCtx, sess.ID)

	var recs []models.PubsubObservationRecord
	if err := db.Where("session_id = ?", sess.ID).Find(&recs).Error; err != nil {
		t.Fatalf("query observations: %v", err)
	}
	if len(recs) != 1 || recs[0].Topic != "WAC_STATUS_TOPIC_CHANGED" || recs[0].ArchProcessID != 88 || recs[0].VersionID != 12 {
		t.Fatalf("unexpected persisted observations: %+v", recs)
	}

	// 4. DeleteSession 级联删除观测记录
	if err := orch.DeleteSession(context.Background(), sess.ID, 1, false, 7); err != nil {
		t.Fatalf("DeleteSession failed: %v", err)
	}
	var afterCnt int64
	if err := db.Model(&models.PubsubObservationRecord{}).Where("session_id = ?", sess.ID).Count(&afterCnt).Error; err != nil {
		t.Fatalf("count after delete: %v", err)
	}
	if afterCnt != 0 {
		t.Fatalf("expected DeleteSession to cascade delete observations, remaining=%d", afterCnt)
	}

	// 5. RetentionCleaner 独立 7 天 DROP 观测分区（保留 30 天内的契约事件分区）
	opm := &models.PubsubObservationPartitionManager{}
	epm := &models.EventPartitionManager{}
	tenDaysAgo := time.Now().UTC().AddDate(0, 0, -10)
	obsPart, err := opm.EnsureDailyPartition(db, tenDaysAgo)
	if err != nil {
		t.Fatalf("ensure obs partition: %v", err)
	}
	evPart, err := epm.EnsureDailyPartition(db, tenDaysAgo)
	if err != nil {
		t.Fatalf("ensure event partition: %v", err)
	}

	cleaner := NewRetentionCleaner(db)
	if _, err := cleaner.CleanExpired(context.Background(), 30); err != nil {
		t.Fatalf("CleanExpired: %v", err)
	}
	if db.Migrator().HasTable(obsPart) {
		t.Fatalf("10-day-old observation partition %s should have been dropped under 7-day retention", obsPart)
	}
	if !db.Migrator().HasTable(evPart) {
		t.Fatalf("10-day-old contract event partition %s should still exist under 30-day retention", evPart)
	}
}

func TestADR46_SyncAgentMonitors_FillsInheritedCmdPatternForBlindObservation(t *testing.T) {
	db := testutil.SetupContractDB(t)

	var received agentproto.SyncMonitorReq
	mockAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/v1/monitors/sync" {
			_ = json.NewDecoder(r.Body).Decode(&received)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"diagnostics":[]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer mockAgent.Close()

	uid := uint32(1001)
	arch := models.ArchProcess{ProductID: 19, Code: "wal_inherit", Name: "WALInherit", DefaultCmdPattern: "/opt/bin/wal_server"}
	if err := db.Create(&arch).Error; err != nil {
		t.Fatalf("create arch process: %v", err)
	}
	capBytes, _ := json.Marshal(agentproto.ContractEventCapability{Supported: true, TargetFilter: true, BlindObservation: true})
	agt := models.Agent{
		ProductID:              19,
		Name:                   "quick-record-agt",
		Endpoint:               mockAgent.URL,
		Scope:                  models.ScopeShared,
		Status:                 models.AgentStatusOnline,
		EventChannelCapability: datatypes.JSON(capBytes),
	}
	if err := db.Create(&agt).Error; err != nil {
		t.Fatalf("create agent: %v", err)
	}
	// Process has empty CmdPattern & RootPath — MUST inherit from ArchProcess via FillFromArchProcess!
	proc := models.Process{
		AgentID:       agt.ID,
		ArchProcessID: arch.ID,
		Name:          "wal-proc",
		ResolvedPID:   7788,
		ResolvedUID:   &uid,
	}
	if err := db.Create(&proc).Error; err != nil {
		t.Fatalf("create process: %v", err)
	}
	snaps, _ := json.Marshal(map[uint64]models.ContractSnapshot{agt.ID: {VersionID: 1, Fingerprint: "fp1"}})
	sess := models.RecordingSession{
		ProductID:               19,
		SessionNo:               "REC_INHERIT_CMD",
		Name:                    "quick-record-inherit-test",
		Scope:                   models.ScopeShared,
		Status:                  models.SessionStatusRecording,
		BlindObservationEnabled: true,
		ContractSnapshots:       datatypes.JSON(snaps),
	}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}

	orch := NewOrchestrator(db, nil)
	defer orch.obsIngestor.Close()

	_, err := orch.SyncAgentMonitors(context.Background(), &agt, agentproto.SyncMonitorReq{
		SessionID:        sess.ID,
		BlindObservation: true,
		Processes:        []agentproto.ProcessMonitorSpec{{ProcessID: proc.ID}},
	})
	if err != nil {
		t.Fatalf("SyncAgentMonitors failed: %v", err)
	}
	if !received.BlindObservation || len(received.ObservationTargets) != 1 {
		t.Fatalf("expected 1 observation target with BlindObservation=true, got %+v", received)
	}
	if received.ObservationTargets[0].CmdPattern != "/opt/bin/wal_server" {
		t.Fatalf("expected inherited CmdPattern=/opt/bin/wal_server, got %q", received.ObservationTargets[0].CmdPattern)
	}
}

func TestMarkProcessDiagnosticsRemoved(t *testing.T) {
	input := []agentproto.ProcessDiagStatus{
		{ProcessID: 10, Status: "OBS_MOUNTED", Message: "盲录观测探针已挂载（P-1/P-2）"},
		{ProcessID: 10, Status: "MONITORING", NeedReconnect: true, Message: "存量长连接"},
		{ProcessID: 10, Status: "EVENT_MOUNTED", Message: "发布探针已挂载"},
		{ProcessID: 20, Status: "OBS_MOUNTED", Message: "盲录观测探针已挂载（P-1/P-2）"},
		{ProcessID: 20, Status: "MONITORING", NeedReconnect: true, Message: "存量长连接"},
	}
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatalf("marshal input: %v", err)
	}
	updated := markProcessDiagnosticsRemoved(datatypes.JSON(raw), 10)
	var got []agentproto.ProcessDiagStatus
	if err := json.Unmarshal(updated, &got); err != nil {
		t.Fatalf("unmarshal updated: %v", err)
	}
	if len(got) != 5 {
		t.Fatalf("expected 5 diagnostics, got %d", len(got))
	}
	if got[0].Status != "OBS_REMOVED" || got[0].Message != "已从录制会话热移除，盲录观测探针已卸载" {
		t.Fatalf("expected OBS_REMOVED for target process, got %+v", got[0])
	}
	if got[1].Status != "REMOVED" || got[1].NeedReconnect || got[1].Message != "已从录制会话热移除" {
		t.Fatalf("expected REMOVED with NeedReconnect=false, got %+v", got[1])
	}
	if got[2].Status != "EVENT_MOUNTED" || got[2].Message != "发布探针已挂载" {
		t.Fatalf("EVENT_MOUNTED receipt must be preserved, got %+v", got[2])
	}
	if got[3].Status != "OBS_MOUNTED" || got[4].Status != "MONITORING" || !got[4].NeedReconnect {
		t.Fatalf("other process diagnostics must remain unchanged, got %+v %+v", got[3], got[4])
	}

	// Empty and invalid JSON should be returned as-is without panic.
	if empty := markProcessDiagnosticsRemoved(nil, 10); len(empty) != 0 {
		t.Fatalf("expected empty JSON preserved, got %q", string(empty))
	}
	bad := datatypes.JSON([]byte("{invalid"))
	if gotBad := markProcessDiagnosticsRemoved(bad, 10); string(gotBad) != string(bad) {
		t.Fatalf("expected invalid JSON preserved, got %q", string(gotBad))
	}
}

func TestNormalizeAndValidatePromotedTopics(t *testing.T) {
	// 正常：trim、保留原始大小写、去重、跳过空串
	got, err := NormalizeAndValidatePromotedTopics([]string{
		"  AllProcessInfo ",
		"",
		"   ",
		"SWP_EH_EVENT",
		"AllProcessInfo",
		"swp_eh_event",
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	want := []string{"AllProcessInfo", "SWP_EH_EVENT", "swp_eh_event"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d]=%q, want %q", i, got[i], want[i])
		}
	}

	// 通配符拒绝
	for _, bad := range []string{"*", "SWP_*", "AllProcess?", "a*b?"} {
		if _, err := NormalizeAndValidatePromotedTopics([]string{bad}); err == nil {
			t.Fatalf("expected wildcard error for %q", bad)
		}
	}

	// 超长 (>63B) 与 NUL 拒绝
	tooLong := make([]byte, models.MaxPubsubTopicLen+1)
	for i := range tooLong {
		tooLong[i] = 'A'
	}
	if _, err := NormalizeAndValidatePromotedTopics([]string{string(tooLong)}); err == nil {
		t.Fatal("expected length error for 64B topic")
	}
	if _, err := NormalizeAndValidatePromotedTopics([]string{"ABC\x00DEF"}); err == nil {
		t.Fatal("expected NUL error for topic")
	}

	// mergeUniqueTopics 也过滤脏通配符
	merged := mergeUniqueTopics([]string{"Good", "Bad*", "Q?"}, []string{"Good", "Ok"})
	if len(merged) != 2 || merged[0] != "Good" || merged[1] != "Ok" {
		t.Fatalf("unexpected merged topics: %v", merged)
	}
}

func TestStartSession_ObservationPromotedTopicsOverrideAndWildcard(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, err := models.SeedTestProductTree(db, "ADR46_PROMOTED_TEST", nil)
	if err != nil {
		t.Fatalf("seed product: %v", err)
	}
	if _, err := SaveProductPromotedTopics(context.Background(), db, tree.Product.ID, []string{"AllProcessInfo", "SWP_EH_EVENT"}); err != nil {
		t.Fatalf("save product defaults: %v", err)
	}

	var syncedReq agentproto.SyncMonitorReq
	mockAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/agent/v1/monitors/sync":
			_ = json.NewDecoder(r.Body).Decode(&syncedReq)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"diagnostics":[]}`))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer mockAgent.Close()

	agt := models.Agent{
		ProductID:              tree.Product.ID,
		Name:                   "test-agent-promoted",
		Endpoint:               mockAgent.URL,
		Scope:                  models.ScopeShared,
		Status:                 models.AgentStatusOnline,
		EventChannelCapability: datatypes.JSON(`{"blind_observation":true}`),
	}
	if err := db.Create(&agt).Error; err != nil {
		t.Fatalf("create agent: %v", err)
	}
	proc := models.Process{
		AgentID:             agt.ID,
		Name:                "wal",
		Code:                "wal",
		EffectiveListenPort: 18080,
		ResolvedPID:         1234,
		ProbeStatus:         models.ProbeStatusReady,
	}
	if err := db.Create(&proc).Error; err != nil {
		t.Fatalf("create proc: %v", err)
	}

	orch := NewOrchestrator(db, nil)
	defer func() {
		_ = db.Model(&models.Agent{}).Where("id = ?", agt.ID).Update("lease_type", "").Error
	}()

	// 1. 传入通配符必须返回 ErrInvalidObservationPromotedTopic
	_, err = orch.StartSession(context.Background(), StartSessionReq{
		ProductID:                 tree.Product.ID,
		Name:                      "bad-wildcard-sess",
		Scope:                     models.ScopeShared,
		TargetProcessIDs:          []uint64{proc.ID},
		BlindObservation:          true,
		ObservationPromotedTopics: []string{"SWP_*"},
	}, 1, true)
	if err == nil || !errors.Is(err, ErrInvalidObservationPromotedTopic) {
		t.Fatalf("expected ErrInvalidObservationPromotedTopic, got %v", err)
	}

	// 2. Override=true 允许显式移除产品默认项甚至清空
	sess, err := orch.StartSession(context.Background(), StartSessionReq{
		ProductID:                         tree.Product.ID,
		Name:                              "override-empty-sess",
		Scope:                             models.ScopeShared,
		TargetProcessIDs:                  []uint64{proc.ID},
		BlindObservation:                  true,
		ObservationPromotedTopics:         []string{},
		ObservationPromotedTopicsOverride: true,
	}, 1, true)
	if err != nil {
		t.Fatalf("StartSession with override empty failed: %v", err)
	}
	t.Cleanup(func() {
		_, _ = orch.StopSession(context.Background(), sess.ID, 1, true, "TEST_CLEANUP", tree.Product.ID)
	})
	if string(sess.ObservationPromotedTopics) != "[]" {
		t.Fatalf("expected session promoted topics [], got %s", string(sess.ObservationPromotedTopics))
	}
	if len(syncedReq.ObservationPromotedTopics) != 0 {
		t.Fatalf("expected synced promoted topics empty, got %v", syncedReq.ObservationPromotedTopics)
	}
}
