package handlers_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/noise"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/datatypes"
)

func TestNoiseRulesEndpoints_AndRpcRecordFiltering(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	normalUser, userToken := createTestUser(t, db, "noise_user", "member")
	_, adminToken := createTestUser(t, db, "noise_admin", config.AdminRole)

	// 1. 普通用户禁止追加全局噪音规则 (403)
	appendBody, _ := json.Marshal(map[string]string{"rule": "*LogService*"})
	reqForbid := httptest.NewRequest(http.MethodPost, "/api/admin/noise-rules/append", bytes.NewReader(appendBody))
	reqForbid.Header.Set("Authorization", "Bearer "+userToken)
	reqForbid.Header.Set("Content-Type", "application/json")
	wForbid := httptest.NewRecorder()
	r.ServeHTTP(wForbid, reqForbid)
	if wForbid.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin append, got %d", wForbid.Code)
	}

	// 2. 管理员追加全局规则成功 (200)
	reqAppend := httptest.NewRequest(http.MethodPost, "/api/admin/noise-rules/append", bytes.NewReader(appendBody))
	reqAppend.Header.Set("Authorization", "Bearer "+adminToken)
	reqAppend.Header.Set("Content-Type", "application/json")
	wAppend := httptest.NewRecorder()
	r.ServeHTTP(wAppend, reqAppend)
	if wAppend.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin append, got %d body=%s", wAppend.Code, wAppend.Body.String())
	}

	// 3. 普通用户可读合并配置 (GET /api/noise-rules)
	reqGet := httptest.NewRequest(http.MethodGet, "/api/noise-rules", nil)
	reqGet.Header.Set("Authorization", "Bearer "+userToken)
	wGet := httptest.NewRecorder()
	r.ServeHTTP(wGet, reqGet)
	if wGet.Code != http.StatusOK {
		t.Fatalf("expected 200 for GET /api/noise-rules, got %d", wGet.Code)
	}
	var cfg noise.EffectiveNoiseConfigDTO
	if err := json.Unmarshal(wGet.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("decode config failed: %v", err)
	}
	if len(cfg.EffectiveRules) != 1 || cfg.EffectiveRules[0] != "*LogService*" {
		t.Fatalf("unexpected effective rules: %v", cfg.EffectiveRules)
	}

	// 4. 构造测试会话和RPC 记录（含噪音 + 异常破格噪音 + 业务）
	sess := models.RecordingSession{
		SessionNo:          "REC_NOISE_TEST",
		Name:               "Noise Filter Test",
		Scope:              models.ScopePrivate,
		OwnerID:            normalUser.ID,
		Status:             models.SessionStatusCompleted,
		LeasedAgentIDs:     datatypes.JSON("[]"),
		TargetProcessIDs:   datatypes.JSON("[]"),
		ProcessSnapshots:   datatypes.JSON("[]"),
		EndpointSnapshots:  datatypes.JSON("[]"),
		CSGSnapshots:       datatypes.JSON("[]"),
		ProcessDiagnostics: datatypes.JSON("[]"),
		NoiseExcludeRules:  datatypes.JSON("[]"),
	}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatalf("create session failed: %v", err)
	}

	tBase := int64(1700000000000000000)
	lat := int64(1000)
	recs := []models.RpcRecord{
		{
			SessionID: sess.ID, SeqNo: 1, AgentID: 1, ProcessID: 1, ConnKey: "c1",
			Direction: "INGRESS", ExchangeType: "UNARY", SrcAddr: "1.1.1.1:100", DstAddr: "1.1.1.2:8080",
			ReqCapturedAtNs: tBase, LatencyUs: &lat, ServiceName: "biz.OrderSvc", Operation: "Create",
			TraceID: "tr1", SpanID: "sp1", FatherSpanID: "", StatusCode: models.U64Numeric(0), CreatedAt: time.Now(),
		},
		{
			SessionID: sess.ID, SeqNo: 2, AgentID: 1, ProcessID: 1, ConnKey: "c1",
			Direction: "EGRESS", ExchangeType: "ONEWAY", SrcAddr: "1.1.1.2:4001", DstAddr: "1.1.1.3:9000",
			ReqCapturedAtNs: tBase + 100, LatencyUs: &lat, ServiceName: "infra.LogService", Operation: "Write",
			TraceID: "tr1", SpanID: "sp2", FatherSpanID: "sp1", StatusCode: models.U64Numeric(0), CreatedAt: time.Now(),
		},
		{
			SessionID: sess.ID, SeqNo: 3, AgentID: 1, ProcessID: 1, ConnKey: "c2",
			Direction: "EGRESS", ExchangeType: "ONEWAY", SrcAddr: "1.1.1.2:4002", DstAddr: "1.1.1.4:9001",
			ReqCapturedAtNs: tBase + 20_000_000, LatencyUs: &lat, ServiceName: "infra.LogService", Operation: "Write",
			TraceID: "tr2", SpanID: "sp3", FatherSpanID: "", StatusCode: models.U64Numeric(0), CreatedAt: time.Now(),
		},
		{
			SessionID: sess.ID, SeqNo: 4, AgentID: 1, ProcessID: 1, ConnKey: "c3",
			Direction: "EGRESS", ExchangeType: "UNARY", SrcAddr: "1.1.1.2:4003", DstAddr: "1.1.1.4:9001",
			ReqCapturedAtNs: tBase + 40_000_000, LatencyUs: &lat, ServiceName: "infra.LogService", Operation: "FlushErr",
			TraceID: "tr3", SpanID: "sp4", FatherSpanID: "", StatusCode: models.U64Numeric(500), CreatedAt: time.Now(),
		},
		{
			SessionID: sess.ID, SeqNo: 5, AgentID: 1, ProcessID: 1, ConnKey: "c4",
			Direction: "INGRESS", ExchangeType: models.ExchangeMng, SrcAddr: "1.1.1.1:101", DstAddr: "1.1.1.2:8080",
			ReqCapturedAtNs: tBase + 50_000_000, StatusCode: models.U64Numeric(0),
			HeadersJSON: datatypes.JSON(`{"meta":{"mng_type_name":"CROS_AUTHORIZE_CONN","mng_proc_name":"WALST","mng_rsp_result":false}}`),
			CreatedAt:   time.Now(),
		},
	}
	for i := range recs {
		if err := db.Create(&recs[i]).Error; err != nil {
			t.Fatalf("create rpc record failed: %v", err)
		}
	}

	// 5. 默认 hide_noise=true：调用树隐藏纯噪音根(sp3)、折叠子树(sp2)、破格展示错误噪音(sp4)
	reqTx := httptest.NewRequest(http.MethodGet, "/api/recording-sessions/"+strconv.FormatUint(sess.ID, 10)+"/call-chains", nil)
	reqTx.Header.Set("Authorization", "Bearer "+userToken)
	wTx := httptest.NewRecorder()
	r.ServeHTTP(wTx, reqTx)
	if wTx.Code != http.StatusOK {
		t.Fatalf("transactions failed: %d body=%s", wTx.Code, wTx.Body.String())
	}
	var txResp struct {
		Total                 int `json:"total"`
		HiddenNoiseRootCount  int `json:"hidden_noise_root_count"`
		FoldedNoiseChildCount int `json:"folded_noise_child_count"`
		HiddenNoiseCount      int `json:"hidden_noise_count"`
	}
	if err := json.Unmarshal(wTx.Body.Bytes(), &txResp); err != nil {
		t.Fatalf("decode transactions failed: %v", err)
	}
	if txResp.Total != 2 || txResp.HiddenNoiseRootCount != 2 || txResp.FoldedNoiseChildCount != 1 || txResp.HiddenNoiseCount != 3 {
		t.Fatalf("unexpected transaction noise stats: %+v", txResp)
	}

	// 6. 平铺列表默认隐藏非异常噪音与正常 MNG (total=2: OrderSvc + LogService error)，并报告 hidden_noise_count=3
	reqFlat := httptest.NewRequest(http.MethodGet, "/api/rpc-records?session_id="+strconv.FormatUint(sess.ID, 10), nil)
	reqFlat.Header.Set("Authorization", "Bearer "+userToken)
	wFlat := httptest.NewRecorder()
	r.ServeHTTP(wFlat, reqFlat)
	if wFlat.Code != http.StatusOK {
		t.Fatalf("list rpc records failed: %d body=%s", wFlat.Code, wFlat.Body.String())
	}
	var flatResp struct {
		Total            int `json:"total"`
		HiddenNoiseCount int `json:"hidden_noise_count"`
	}
	if err := json.Unmarshal(wFlat.Body.Bytes(), &flatResp); err != nil {
		t.Fatalf("decode flat failed: %v", err)
	}
	if flatResp.Total != 2 || flatResp.HiddenNoiseCount != 3 {
		t.Fatalf("expected flat total=2 hidden_noise_count=3, got %+v", flatResp)
	}

	// 7. 显式筛 exchange_type=MNG 时放行 MNG 记录
	reqFlatMng := httptest.NewRequest(http.MethodGet, "/api/rpc-records?session_id="+strconv.FormatUint(sess.ID, 10)+"&exchange_type=MNG", nil)
	reqFlatMng.Header.Set("Authorization", "Bearer "+userToken)
	wFlatMng := httptest.NewRecorder()
	r.ServeHTTP(wFlatMng, reqFlatMng)
	var flatMngResp struct {
		Total int `json:"total"`
	}
	_ = json.Unmarshal(wFlatMng.Body.Bytes(), &flatMngResp)
	if flatMngResp.Total != 1 {
		t.Fatalf("expected flat total=1 when filtering exchange_type=MNG, got %d", flatMngResp.Total)
	}

	// 8. 关闭 hide_noise=false 时全部 5 条可见
	reqFlatAll := httptest.NewRequest(http.MethodGet, "/api/rpc-records?session_id="+strconv.FormatUint(sess.ID, 10)+"&hide_noise=false", nil)
	reqFlatAll.Header.Set("Authorization", "Bearer "+userToken)
	wFlatAll := httptest.NewRecorder()
	r.ServeHTTP(wFlatAll, reqFlatAll)
	var flatAllResp struct {
		Total int `json:"total"`
	}
	_ = json.Unmarshal(wFlatAll.Body.Bytes(), &flatAllResp)
	if flatAllResp.Total != 5 {
		t.Fatalf("expected flat total=5 when hide_noise=false, got %d", flatAllResp.Total)
	}
}

func TestRecordingSession_SyncExcludeRulesAndFilteredCount(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	_, adminToken := createTestUser(t, db, "rec_noise_admin", config.AdminRole)
	tree, _ := testutil.SeedDefaultPool(t, db, "NOISE_EXCL")
	_, _ = noise.AppendGlobalNoiseRule(t.Context(), db, "*MonitorService*", "admin")

	var capturedExclude []string
	mockAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.Method == http.MethodPut && req.URL.Path == "/agent/v1/monitors/sync":
			var syncReq agentproto.SyncMonitorReq
			_ = json.NewDecoder(req.Body).Decode(&syncReq)
			capturedExclude = append([]string(nil), syncReq.ExcludeRules...)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"diagnostics": []agentproto.ProcessDiagStatus{},
			})
		case req.Method == http.MethodPost && len(req.URL.Path) > 0:
			_ = json.NewEncoder(w).Encode(agentproto.StopMonitorResp{
				CapturedFrames:      12,
				DroppedFrames:       0,
				FilteredNoiseFrames: 345,
				FilteredNoiseSummary: []agentproto.FilteredNoiseEntry{
					{Direction: "EGRESS", ServiceName: "SyncControlService-SCMA_MAIN_M", Operation: "SCQueueActionA", ReqType: "SYNC", Count: 4},
				},
			})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer mockAgent.Close()

	_, orch, _ := handlers.InitRecorderAndDiff(db, handlers.DefaultServerDeps().PeekDecoderRegistry())
	defer func() {
		if orch != nil && orch.Assembler() != nil {
			orch.Assembler().Close()
		}
	}()

	agt := models.Agent{
		ProductID: tree.Product.ID, Name: "noise-agent", Endpoint: mockAgent.URL,
		Scope: models.ScopeShared, Status: models.AgentStatusOnline, ClaimCode: "c1",
	}
	if err := db.Create(&agt).Error; err != nil {
		t.Fatalf("create agent failed: %v", err)
	}
	apGrp := models.ArchProcessGroup{ProductID: tree.Product.ID, Code: "NOISE_GRP", Name: "NoiseGrp"}
	if err := db.Create(&apGrp).Error; err != nil {
		t.Fatalf("create arch process group failed: %v", err)
	}
	ap := models.ArchProcess{
		ProductID: tree.Product.ID, GroupID: models.Uint64Ptr(apGrp.ID), Code: "noise-proc-1", Name: "noise-proc-1",
		DefaultListenPort: 9001, DefaultCmdPattern: "noise-proc-1",
	}
	if err := db.Create(&ap).Error; err != nil {
		t.Fatalf("create arch process failed: %v", err)
	}
	proc := models.Process{
		AgentID: agt.ID, ArchProcessID: ap.ID, EffectiveListenPort: 9001,
		ExtraDownstreams: datatypes.JSON("[]"),
	}
	if err := db.Create(&proc).Error; err != nil {
		t.Fatalf("create process failed: %v", err)
	}

	startPayload, _ := json.Marshal(map[string]any{
		"name":               "Rec With Noise Filter",
		"scope":              "PRIVATE",
		"target_process_ids": []uint64{proc.ID},
	})
	reqStart := httptest.NewRequest(http.MethodPost, "/api/recording-sessions", bytes.NewReader(startPayload))
	reqStart.Header.Set("Authorization", "Bearer "+adminToken)
	reqStart.Header.Set("Content-Type", "application/json")
	wStart := httptest.NewRecorder()
	r.ServeHTTP(wStart, reqStart)
	if wStart.Code != http.StatusCreated {
		t.Fatalf("start session failed: %d body=%s", wStart.Code, wStart.Body.String())
	}
	var started models.RecordingSession
	_ = json.Unmarshal(wStart.Body.Bytes(), &started)
	if !started.NoiseFilterEnabled {
		t.Fatalf("expected NoiseFilterEnabled=true by default")
	}
	if len(capturedExclude) != 1 || capturedExclude[0] != "*MonitorService*" {
		t.Fatalf("expected SyncMonitorReq.ExcludeRules=[*MonitorService*], got %v", capturedExclude)
	}

	reqStop := httptest.NewRequest(http.MethodPost, "/api/recording-sessions/"+strconv.FormatUint(started.ID, 10)+"/stop", nil)
	reqStop.Header.Set("Authorization", "Bearer "+adminToken)
	wStop := httptest.NewRecorder()
	r.ServeHTTP(wStop, reqStop)
	if wStop.Code != http.StatusOK {
		t.Fatalf("stop session failed: %d body=%s", wStop.Code, wStop.Body.String())
	}
	var stopped models.RecordingSession
	_ = json.Unmarshal(wStop.Body.Bytes(), &stopped)
	if stopped.FilteredNoiseFrames != 345 {
		t.Fatalf("expected FilteredNoiseFrames=345 persisted on stop, got %d", stopped.FilteredNoiseFrames)
	}
	var persistedSummary []agentproto.FilteredNoiseEntry
	if err := json.Unmarshal(stopped.FilteredNoiseSummary, &persistedSummary); err != nil || len(persistedSummary) != 1 || persistedSummary[0].ServiceName != "SyncControlService-SCMA_MAIN_M" {
		t.Fatalf("expected FilteredNoiseSummary persisted on stop, got %s (err=%v)", string(stopped.FilteredNoiseSummary), err)
	}
}

func TestNoiseRule_DependencyConflictGuard_409AndConfirm(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	_, adminToken := createTestUser(t, db, "noise_conf_admin", config.AdminRole)
	tree, _ := testutil.SeedDefaultPool(t, db, "NOISE_CONF")
	prod := tree.Product

	sub := models.PlatformArchElement{Identifier: "NC_SUB", NameCn: "子系统", NameEn: "NC_SUB", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	_ = db.Create(&sub).Error
	fg := models.PlatformArchElement{Identifier: "NC_FG", NameCn: "组", NameEn: "NC_FG", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	_ = db.Create(&fg).Error
	modA := models.PlatformArchElement{Identifier: "NC_MOD_A", NameCn: "消费方", NameEn: "NC_MOD_A", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	modB := models.PlatformArchElement{Identifier: "NC_MOD_B", NameCn: "提供方", NameEn: "NC_MOD_B", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	_ = db.Create(&modA).Error
	_ = db.Create(&modB).Error
	svc := models.ModuleService{
		ProductID:       prod.ID,
		ModuleElementID: models.UintPtr(modB.ID),
		ServiceName:     "SyncControlService-SCMA_MAIN_M",
		DiffIgnorePaths: datatypes.JSON("[]"),
	}
	if err := db.Create(&svc).Error; err != nil {
		t.Fatalf("create svc: %v", err)
	}
	if err := db.Create(&models.ModuleDependency{
		ProductID: prod.ID, ConsumerElementID: modA.ID, ServiceID: &svc.ID, ProviderElementID: &modB.ID,
	}).Error; err != nil {
		t.Fatalf("create dep: %v", err)
	}

	// 1. 未确认时追加冲突规则返回 409 NOISE_RULE_DEPENDENCY_CONFLICT
	body1, _ := json.Marshal(map[string]any{"rule": "SyncControlService-SCMA_MAIN_M"})
	req1 := httptest.NewRequest(http.MethodPost, "/api/admin/noise-rules/append", bytes.NewReader(body1))
	req1.Header.Set("Authorization", "Bearer "+adminToken)
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("X-Product-Id", strconv.FormatUint(uint64(prod.ID), 10))
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req1)
	if w1.Code != http.StatusConflict {
		t.Fatalf("expected 409 conflict on active static dependency rule, got %d body=%s", w1.Code, w1.Body.String())
	}
	var errResp struct {
		Code      string                             `json:"code"`
		Conflicts []noise.NoiseDependencyConflictDTO `json:"conflicts"`
	}
	_ = json.Unmarshal(w1.Body.Bytes(), &errResp)
	if errResp.Code != "NOISE_RULE_DEPENDENCY_CONFLICT" || len(errResp.Conflicts) != 1 {
		t.Fatalf("unexpected 409 body: %s", w1.Body.String())
	}

	// 2. 携带 confirm_dependency_conflict=true 时放行 200
	body2, _ := json.Marshal(map[string]any{"rule": "SyncControlService-SCMA_MAIN_M", "confirm_dependency_conflict": true})
	req2 := httptest.NewRequest(http.MethodPost, "/api/admin/noise-rules/append", bytes.NewReader(body2))
	req2.Header.Set("Authorization", "Bearer "+adminToken)
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Product-Id", strconv.FormatUint(uint64(prod.ID), 10))
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 with confirm_dependency_conflict=true, got %d body=%s", w2.Code, w2.Body.String())
	}

	// 3. PUT /api/admin/settings 写入产品噪音规则同样触发 409 并支持二次确认
	setBody1, _ := json.Marshal(map[string]any{
		"items": []map[string]string{
			{"setting_key": noise.ProductNoiseSettingKey(prod.ID), "setting_val": "*SyncControlService*"},
		},
	})
	reqSet1 := httptest.NewRequest(http.MethodPut, "/api/admin/settings", bytes.NewReader(setBody1))
	reqSet1.Header.Set("Authorization", "Bearer "+adminToken)
	reqSet1.Header.Set("Content-Type", "application/json")
	wSet1 := httptest.NewRecorder()
	r.ServeHTTP(wSet1, reqSet1)
	if wSet1.Code != http.StatusConflict {
		t.Fatalf("expected 409 from PUT /api/admin/settings without confirm, got %d body=%s", wSet1.Code, wSet1.Body.String())
	}

	setBody2, _ := json.Marshal(map[string]any{
		"confirm_dependency_conflict": true,
		"items": []map[string]string{
			{"setting_key": noise.ProductNoiseSettingKey(prod.ID), "setting_val": "*SyncControlService*"},
		},
	})
	reqSet2 := httptest.NewRequest(http.MethodPut, "/api/admin/settings", bytes.NewReader(setBody2))
	reqSet2.Header.Set("Authorization", "Bearer "+adminToken)
	reqSet2.Header.Set("Content-Type", "application/json")
	wSet2 := httptest.NewRecorder()
	r.ServeHTTP(wSet2, reqSet2)
	if wSet2.Code != http.StatusOK {
		t.Fatalf("expected 200 from PUT /api/admin/settings with confirm, got %d body=%s", wSet2.Code, wSet2.Body.String())
	}
}
