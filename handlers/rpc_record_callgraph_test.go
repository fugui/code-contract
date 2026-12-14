package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"code-contract/internal/server/callgraph"
	"code-contract/models"
	"gorm.io/datatypes"
)

// T-M13-08: 报文因果树、按根调用不割裂分页与时序泳道闭包 API 集成测试
func TestRpcRecordCallGraph_Endpoints_Integration(t *testing.T) {
	r, db := setupRouterAndDB(t)

	alice := createTestUserInDB(t, db, "alice_cg_int", "operator")
	aliceToken := generateTestJWT(t, alice)

	// 1. 创建共享录制批次
	session := models.RecordingSession{
		SessionNo:        "REC_INT_M13_001",
		Name:             "M13 报文因果树全链路测试批次",
		Scope:            models.ScopeShared,
		OwnerID:          alice.ID,
		Status:           "STOPPED",
		TargetProcessIDs: datatypes.JSON([]byte(`[10]`)),
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}
	if err := db.Create(&session).Error; err != nil {
		t.Fatalf("创建录制批次失败: %v", err)
	}

	latRoot := int64(30000)
	lat1 := int64(10000)
	lat2 := int64(8000)
	tBase := int64(1700000000000000000)
	rspT1 := tBase + latRoot*1000
	rspT2 := tBase + 2_000_000 + lat1*1000
	rspT3 := tBase + 15_000_000 + lat2*1000

	// 2. 写入三条按因果关联的往返记录
	pldRoot := []byte(`{"req":{"sku_id":"SKU_888"},"rsp":{"order_id":"ORD_1001","code":0}}`)
	hdrRoot := []byte(`{"meta":{"peer_proc_name":"api-gw","produced_entities":["order_id=ORD_1001"]}}`)
	pldLock := []byte(`{"req":{"sku_id":"SKU_888"},"rsp":{"lock_id":"LK_77","code":0}}`)
	pldRelease := []byte(`{"req":{"lock_id":"LK_77"},"rsp":{"code":0}}`)

	recRoot := models.RpcRecord{
		SessionID:       session.ID,
		SeqNo:           1,
		ProcessID:       10,
		SNO:             models.U64Numeric(1001),
		Direction:       "INGRESS",
		ServiceName:     "TradeService",
		Operation:       "CreateOrder",
		TraceID:         "trace-int-01",
		SpanID:          "span-root",
		FatherSpanID:    "",
		ConnKey:         "192.168.1.1:40001->192.168.1.2:8091",
		SrcAddr:         "192.168.1.1:40001",
		DstAddr:         "192.168.1.2:8091",
		ReqCapturedAtNs: tBase,
		RspCapturedAtNs: &rspT1,
		LatencyUs:       &latRoot,
		StatusCode:      models.U64Numeric(0),
		PayloadJSON:     datatypes.JSON(pldRoot),
		HeadersJSON:     datatypes.JSON(hdrRoot),
		IsReplayable:    true,
		CreatedAt:       time.Now(),
	}
	recChild1 := models.RpcRecord{
		SessionID:       session.ID,
		SeqNo:           2,
		ProcessID:       10,
		SNO:             models.U64Numeric(1002),
		Direction:       "EGRESS",
		ServiceName:     "StockService",
		Operation:       "LockStock",
		TraceID:         "trace-int-01",
		SpanID:          "span-lock",
		FatherSpanID:    "span-root",
		ConnKey:         "192.168.1.2:50001->192.168.1.3:8092",
		SrcAddr:         "192.168.1.2:50001",
		DstAddr:         "192.168.1.3:8092",
		ReqCapturedAtNs: tBase + 2_000_000,
		RspCapturedAtNs: &rspT2,
		LatencyUs:       &lat1,
		StatusCode:      models.U64Numeric(0),
		PayloadJSON:     datatypes.JSON(pldLock),
		RawReqPacket:    []byte("req-lock-packet"),
		RawRspPacket:    []byte("rsp-lock-packet"),
		IsReplayable:    false,
		CreatedAt:       time.Now(),
	}
	recChild2 := models.RpcRecord{
		SessionID:       session.ID,
		SeqNo:           3,
		ProcessID:       10,
		SNO:             models.U64Numeric(1003),
		Direction:       "EGRESS",
		ServiceName:     "StockService",
		Operation:       "ReleaseStock",
		TraceID:         "trace-int-01",
		SpanID:          "span-release",
		FatherSpanID:    "span-root",
		ConnKey:         "192.168.1.2:50001->192.168.1.3:8092",
		SrcAddr:         "192.168.1.2:50001",
		DstAddr:         "192.168.1.3:8092",
		ReqCapturedAtNs: tBase + 15_000_000,
		RspCapturedAtNs: &rspT3,
		LatencyUs:       &lat2,
		StatusCode:      models.U64Numeric(0),
		PayloadJSON:     datatypes.JSON(pldRelease),
		RawReqPacket:    []byte("req-release-packet"),
		RawRspPacket:    []byte("rsp-release-packet"),
		IsReplayable:    false,
		CreatedAt:       time.Now(),
	}

	if err := db.Create(&recRoot).Error; err != nil {
		t.Fatalf("插入 recRoot 失败: %v", err)
	}
	if err := db.Create(&recChild1).Error; err != nil {
		t.Fatalf("插入 recChild1 失败: %v", err)
	}
	if err := db.Create(&recChild2).Error; err != nil {
		t.Fatalf("插入 recChild2 失败: %v", err)
	}

	// -------------------------------------------------------------------------
	// 1. GET /api/rpc-records 发起序与水合验证
	// -------------------------------------------------------------------------
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("/api/rpc-records?session_id=%d&sort_dir=asc", session.ID), nil)
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/rpc-records failed: %d %s", w.Code, w.Body.String())
	}

	var listResp struct {
		Items []callgraph.RpcRecordSummary `json:"items"`
		Total int64                        `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("反序列化 RPC 记录列表响应失败: %v", err)
	}
	if listResp.Total != 3 || len(listResp.Items) != 3 {
		t.Fatalf("预期 3 条记录，实际返回 total=%d, items=%d", listResp.Total, len(listResp.Items))
	}
	// 断言严格按发起时序与 seq_no 排序
	if listResp.Items[0].SeqNo != 1 || listResp.Items[1].SeqNo != 2 || listResp.Items[2].SeqNo != 3 {
		t.Errorf("记录未按发起时序升序返回: %#v", listResp.Items)
	}
	// 断言水合字段
	if listResp.Items[0].PeerProcName != "api-gw" {
		t.Errorf("expected peer_proc_name='api-gw', got '%s'", listResp.Items[0].PeerProcName)
	}
	if listResp.Items[0].ConnIndex != 1 {
		t.Errorf("expected conn_index=1, got %d", listResp.Items[0].ConnIndex)
	}

	// -------------------------------------------------------------------------
	// 2. GET /api/recording-sessions/:id/call-chains 按根调用分页与祖先链保留
	// -------------------------------------------------------------------------
	w = httptest.NewRecorder()
	req, _ = http.NewRequest(http.MethodGet, fmt.Sprintf("/api/recording-sessions/%d/call-chains?page=1&page_size=25", session.ID), nil)
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /call-chains failed: %d %s", w.Code, w.Body.String())
	}

	var txResp struct {
		Items        []callgraph.CallChainGroupDTO       `json:"items"`
		Total        int                                 `json:"total"`
		EntityChains []callgraph.EntityLifecycleChainDTO `json:"entity_chains"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &txResp); err != nil {
		t.Fatalf("反序列化 /call-chains 失败: %v", err)
	}
	if txResp.Total != 1 || len(txResp.Items) != 1 {
		t.Fatalf("预期 1 组根调用，实际 total=%d, items=%d", txResp.Total, len(txResp.Items))
	}
	grp := txResp.Items[0]
	if grp.RootRecordID != fmt.Sprintf("%d", recRoot.ID) {
		t.Errorf("expected root record ID %d, got %s", recRoot.ID, grp.RootRecordID)
	}
	if len(grp.Root.Children) != 2 {
		t.Errorf("expected 2 child calls under root, got %d", len(grp.Root.Children))
	}

	// 过滤深层子方法 LockStock，断言保留父根行且子行 matched_filter=true
	w = httptest.NewRecorder()
	req, _ = http.NewRequest(http.MethodGet, fmt.Sprintf("/api/recording-sessions/%d/call-chains?operation=LockStock", session.ID), nil)
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /call-chains?operation=LockStock failed: %d %s", w.Code, w.Body.String())
	}
	var filterResp struct {
		Items []callgraph.CallChainGroupDTO `json:"items"`
		Total int                           `json:"total"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &filterResp)
	if filterResp.Total != 1 {
		t.Fatalf("expected 1 root group preserved on child filter, got %d", filterResp.Total)
	}
	if !filterResp.Items[0].Root.Children[0].MatchedFilter {
		t.Errorf("expected child LockStock to have matched_filter=true")
	}

	// 使用 entity_chains 中返回的 entity_key (meta 产出 order_id:ORD_1001 与 PayloadJSON 回退 lock_id:LK_77) 筛选
	var orderEntityKey, lockEntityKey string
	for _, ch := range txResp.EntityChains {
		if ch.FieldName == "order_id" && ch.EntityValue == "ORD_1001" {
			orderEntityKey = ch.EntityKey
		}
		if ch.FieldName == "lock_id" && ch.EntityValue == "LK_77" {
			lockEntityKey = ch.EntityKey
		}
	}
	if orderEntityKey == "" || lockEntityKey == "" {
		t.Fatalf("expected order_id:ORD_1001 and lock_id:LK_77 in entity_chains, got %+v", txResp.EntityChains)
	}
	for _, ek := range []string{orderEntityKey, lockEntityKey} {
		wEk := httptest.NewRecorder()
		reqEk, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("/api/recording-sessions/%d/call-chains?entity_key=%s", session.ID, ek), nil)
		reqEk.Header.Set("Authorization", "Bearer "+aliceToken)
		r.ServeHTTP(wEk, reqEk)
		if wEk.Code != http.StatusOK {
			t.Fatalf("GET /call-chains?entity_key=%s failed: %d %s", ek, wEk.Code, wEk.Body.String())
		}
		var ekResp struct {
			Total int `json:"total"`
		}
		_ = json.Unmarshal(wEk.Body.Bytes(), &ekResp)
		if ekResp.Total != 1 {
			t.Fatalf("expected total=1 for entity_key=%s, got %d", ek, ekResp.Total)
		}
	}

	// 校验 keyword=LK_77、operation=lock（子串模糊）、sno=1002 在调用树与平铺列表均命中
	for _, qs := range []string{"keyword=LK_77", "operation=lock", "sno=1002"} {
		wTree := httptest.NewRecorder()
		reqTree, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("/api/recording-sessions/%d/call-chains?%s", session.ID, qs), nil)
		reqTree.Header.Set("Authorization", "Bearer "+aliceToken)
		r.ServeHTTP(wTree, reqTree)
		if wTree.Code != http.StatusOK {
			t.Fatalf("GET /call-chains?%s failed: %d %s", qs, wTree.Code, wTree.Body.String())
		}
		var treeFilterResp struct {
			Total int `json:"total"`
		}
		_ = json.Unmarshal(wTree.Body.Bytes(), &treeFilterResp)
		if treeFilterResp.Total != 1 {
			t.Fatalf("call-chains?%s expected total=1, got %d", qs, treeFilterResp.Total)
		}

		wFlat := httptest.NewRecorder()
		reqFlat, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("/api/rpc-records?session_id=%d&%s", session.ID, qs), nil)
		reqFlat.Header.Set("Authorization", "Bearer "+aliceToken)
		r.ServeHTTP(wFlat, reqFlat)
		if wFlat.Code != http.StatusOK {
			t.Fatalf("GET /rpc-records?%s failed: %d %s", qs, wFlat.Code, wFlat.Body.String())
		}
		var flatFilterResp struct {
			Total int64 `json:"total"`
		}
		_ = json.Unmarshal(wFlat.Body.Bytes(), &flatFilterResp)
		if flatFilterResp.Total < 1 {
			t.Fatalf("rpc-records?%s expected total>=1, got %d", qs, flatFilterResp.Total)
		}
	}

	// -------------------------------------------------------------------------
	// 3. GET /api/recording-sessions/:id/call-chains/:rootRecordId/sequence 时序泳道
	// -------------------------------------------------------------------------
	w = httptest.NewRecorder()
	req, _ = http.NewRequest(http.MethodGet, fmt.Sprintf("/api/recording-sessions/%d/call-chains/%d/sequence", session.ID, recRoot.ID), nil)
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /sequence failed: %d %s", w.Code, w.Body.String())
	}
	var seqResp callgraph.CallChainSequenceDTO
	if err := json.Unmarshal(w.Body.Bytes(), &seqResp); err != nil {
		t.Fatalf("反序列化 /sequence 失败: %v", err)
	}
	if len(seqResp.Participants) < 2 {
		t.Errorf("expected >= 2 participants, got %d", len(seqResp.Participants))
	}
	if len(seqResp.Steps) != 3 {
		t.Errorf("expected 3 sequence steps, got %d", len(seqResp.Steps))
	}
	// 验证血缘边 (LockStock.rsp.lock_id -> ReleaseStock.req.lock_id)
	if len(seqResp.ParameterLineages) == 0 {
		t.Errorf("expected parameter lineage edges in sequence DTO")
	}

	// -------------------------------------------------------------------------
	// 4. GET /api/rpc-records/:id/replay-closure 重放闭包预览
	// -------------------------------------------------------------------------
	w = httptest.NewRecorder()
	req, _ = http.NewRequest(http.MethodGet, fmt.Sprintf("/api/rpc-records/%d/replay-closure", recRoot.ID), nil)
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /replay-closure failed: %d %s", w.Code, w.Body.String())
	}
	var closureResp callgraph.ReplayClosurePreviewDTO
	if err := json.Unmarshal(w.Body.Bytes(), &closureResp); err != nil {
		t.Fatalf("反序列化 /replay-closure 失败: %v", err)
	}
	if len(closureResp.ScopedEgressMocks) != 2 {
		t.Fatalf("expected 2 scoped egress mocks for root, got %d", len(closureResp.ScopedEgressMocks))
	}
	if !closureResp.ScopedEgressMocks[0].UsableAsMock {
		t.Errorf("expected LockStock mock to be usable")
	}
	if len(closureResp.RecommendedRecordIDs) != 1 || closureResp.RecommendedRecordIDs[0] != fmt.Sprintf("%d", recRoot.ID) {
		t.Errorf("expected recommended_record_ids=[%d], got %#v", recRoot.ID, closureResp.RecommendedRecordIDs)
	}
}

// T-M13-09: 公私域 Anti-IDOR 越权拦截安全测试
func TestRpcRecordCallGraph_AntiIDOR_Security(t *testing.T) {
	r, db := setupRouterAndDB(t)

	alice := createTestUserInDB(t, db, "alice_idor", "operator")
	aliceToken := generateTestJWT(t, alice)
	_ = aliceToken

	bob := createTestUserInDB(t, db, "bob_idor", "operator")
	bobToken := generateTestJWT(t, bob)

	// 1. 创建属于 Alice 的 PRIVATE 录制批次
	privSession := models.RecordingSession{
		SessionNo:        "REC_PRIV_ALICE_001",
		Name:             "Alice 私有录制批次",
		Scope:            models.ScopePrivate,
		OwnerID:          alice.ID,
		Status:           "STOPPED",
		TargetProcessIDs: datatypes.JSON([]byte(`[10]`)),
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}
	if err := db.Create(&privSession).Error; err != nil {
		t.Fatalf("创建私有批次失败: %v", err)
	}

	recPriv := models.RpcRecord{
		SessionID:       privSession.ID,
		SeqNo:           1,
		ProcessID:       10,
		Direction:       "INGRESS",
		ServiceName:     "PrivateService",
		Operation:       "PrivateOperation",
		TraceID:         "trace-priv-01",
		SpanID:          "span-priv",
		ReqCapturedAtNs: 1700000000000000000,
		StatusCode:      models.U64Numeric(0),
		IsReplayable:    true,
		CreatedAt:       time.Now(),
	}
	if err := db.Create(&recPriv).Error; err != nil {
		t.Fatalf("插入私有记录失败: %v", err)
	}

	// 2. Bob 尝试横向越权访问 Alice 的 PRIVATE 批次
	// a. GET /api/recording-sessions/:id/call-chains
	{
		w := httptest.NewRecorder()
		req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("/api/recording-sessions/%d/call-chains", privSession.ID), nil)
		req.Header.Set("Authorization", "Bearer "+bobToken)
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Errorf("Bob 越权访问私有 transactions 期望 403 Forbidden，实际返回: %d", w.Code)
		}
	}

	// b. GET /api/recording-sessions/:id/call-chains/:rootRecordId/sequence
	{
		w := httptest.NewRecorder()
		req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("/api/recording-sessions/%d/call-chains/%d/sequence", privSession.ID, recPriv.ID), nil)
		req.Header.Set("Authorization", "Bearer "+bobToken)
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Errorf("Bob 越权访问私有 sequence 期望 403 Forbidden，实际返回: %d", w.Code)
		}
	}

	// c. GET /api/rpc-records/:id/replay-closure
	{
		w := httptest.NewRecorder()
		req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("/api/rpc-records/%d/replay-closure", recPriv.ID), nil)
		req.Header.Set("Authorization", "Bearer "+bobToken)
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Errorf("Bob 越权访问私有 replay-closure 期望 403 Forbidden，实际返回: %d", w.Code)
		}
	}

	// 3. 公共批次下利用 replay_task_id 尝试跨权窥探 Alice 的私有重放任务结果
	pubSession := models.RecordingSession{
		SessionNo:        "REC_PUB_SHARED_001",
		Name:             "公开共享批次",
		Scope:            models.ScopeShared,
		OwnerID:          alice.ID,
		Status:           "STOPPED",
		TargetProcessIDs: datatypes.JSON([]byte(`[10]`)),
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}
	if err := db.Create(&pubSession).Error; err != nil {
		t.Fatalf("创建公开批次失败: %v", err)
	}
	recPub := models.RpcRecord{
		SessionID:       pubSession.ID,
		SeqNo:           1,
		ProcessID:       10,
		Direction:       "INGRESS",
		ServiceName:     "PublicService",
		Operation:       "PublicOp",
		TraceID:         "trace-pub-01",
		SpanID:          "span-pub",
		ReqCapturedAtNs: 1700000000000000000,
		StatusCode:      models.U64Numeric(0),
		IsReplayable:    true,
		CreatedAt:       time.Now(),
	}
	if err := db.Create(&recPub).Error; err != nil {
		t.Fatalf("插入公开记录失败: %v", err)
	}

	// 插入关联架构对象以满足外键约束
	grp := models.ArchProcessGroup{Code: "ORDER_GRP_SEC", Name: "Order Group Sec"}
	_ = db.Create(&grp).Error
	archProc := models.ArchProcess{GroupID: models.Uint64Ptr(grp.ID), Code: "order_proc_sec", Name: "Order Process Sec"}
	_ = db.Create(&archProc).Error

	agent := models.Agent{Name: "agent-sec", Endpoint: "http://127.0.0.1:9999", ClaimCode: "claim-1", Status: models.AgentStatusOnline}
	_ = db.Create(&agent).Error

	// Alice 创建私有重放任务
	taskAlice := models.ReplayTask{
		TaskNo:            "REP_ALICE_SEC_01",
		Name:              "Alice 私有重放任务",
		OwnerID:           alice.ID,
		SessionID:         &pubSession.ID,
		ArchProcessID:     archProc.ID,
		AgentID:           agent.ID,
		SelectedRecordIDs: datatypes.JSON([]byte(`[1]`)),
		ExtraIgnorePaths:  datatypes.JSON([]byte(`[]`)),
		LifecycleState:    "COMPLETED",
		CreatedAt:         time.Now(),
		UpdatedAt:         time.Now(),
	}
	if err := db.Create(&taskAlice).Error; err != nil {
		t.Fatalf("创建 Alice 重放任务失败: %v", err)
	}

	// Bob 访问公开批次 sequence，但附带 Alice 的私有 taskID
	{
		w := httptest.NewRecorder()
		req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("/api/recording-sessions/%d/call-chains/%d/sequence?replay_task_id=%d", pubSession.ID, recPub.ID, taskAlice.ID), nil)
		req.Header.Set("Authorization", "Bearer "+bobToken)
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Errorf("Bob 借公开批次窥探 Alice 重放任务期望 403 Forbidden，实际返回: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestRpcRecordsAndCallChains_ProtoServiceExpansion_ADR34(t *testing.T) {
	r, db := setupRouterAndDB(t)
	alice := createTestUserInDB(t, db, "alice_adr34_exp", "operator")
	aliceToken := generateTestJWT(t, alice)

	if err := db.Create(&models.ModuleService{
		ServiceName:      "OrderSvc-NodeA",
		ProtoServiceName: "demo.order.v1.OrderService",
		Source:           models.ServiceSourceCSGDiscovered,
		DiffIgnorePaths:  datatypes.JSON("[]"),
	}).Error; err != nil {
		t.Fatalf("create module service: %v", err)
	}

	session := models.RecordingSession{
		SessionNo:        "REC_ADR34_EXP_01",
		Name:             "ADR34 .pb 展开查询批次",
		Scope:            models.ScopeShared,
		OwnerID:          alice.ID,
		Status:           "STOPPED",
		TargetProcessIDs: datatypes.JSON([]byte(`[10]`)),
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}
	if err := db.Create(&session).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}

	now := time.Now().UTC()
	rec := models.RpcRecord{
		SessionID:       session.ID,
		SeqNo:           1,
		ProcessID:       10,
		Direction:       "INGRESS",
		ExchangeType:    models.ExchangeUnary,
		ServiceName:     "OrderSvc-NodeA",
		Operation:       "CreateOrder",
		TraceID:         "trace-exp-01",
		SpanID:          "span-exp-01",
		ReqCapturedAtNs: now.UnixNano(),
		StatusCode:      models.U64Numeric(0),
		IsReplayable:    true,
		CreatedAt:       now,
	}
	if err := db.Create(&rec).Error; err != nil {
		t.Fatalf("create record: %v", err)
	}

	// 1. /api/rpc-records?service_name=<.pb全限定名>
	wList := httptest.NewRecorder()
	reqList, _ := http.NewRequest(http.MethodGet, "/api/rpc-records?service_name=demo.order.v1.OrderService", nil)
	reqList.Header.Set("Authorization", "Bearer "+aliceToken)
	r.ServeHTTP(wList, reqList)
	if wList.Code != http.StatusOK {
		t.Fatalf("ListRpcRecords 期望 200，实际 %d: %s", wList.Code, wList.Body.String())
	}
	var listRes struct {
		Total int64              `json:"total"`
		Items []models.RpcRecord `json:"items"`
	}
	_ = json.Unmarshal(wList.Body.Bytes(), &listRes)
	if listRes.Total != 1 || len(listRes.Items) != 1 || listRes.Items[0].ServiceName != "OrderSvc-NodeA" {
		t.Fatalf("ListRpcRecords 按 .pb 展开期望命中 OrderSvc-NodeA，实际 %+v", listRes)
	}

	// 2. /api/recording-sessions/:id/call-chains?service_name=<.pb全限定名>
	wCG := httptest.NewRecorder()
	reqCG, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("/api/recording-sessions/%d/call-chains?service_name=demo.order.v1.OrderService", session.ID), nil)
	reqCG.Header.Set("Authorization", "Bearer "+aliceToken)
	r.ServeHTTP(wCG, reqCG)
	if wCG.Code != http.StatusOK {
		t.Fatalf("GetRecordingSessionCallChains 期望 200，实际 %d: %s", wCG.Code, wCG.Body.String())
	}
	var cgRes struct {
		Total int `json:"total"`
	}
	_ = json.Unmarshal(wCG.Body.Bytes(), &cgRes)
	if cgRes.Total != 1 {
		t.Fatalf("GetRecordingSessionCallChains 按 .pb 展开期望命中 1 条根调用，实际 %+v body=%s", cgRes, wCG.Body.String())
	}
}

func TestWorkbenchSessionFilters(t *testing.T) {
	r, db := setupRouterAndDB(t)
	a := createTestUserInDB(t, db, "workbench_a", "operator")
	b := createTestUserInDB(t, db, "workbench_b", "operator")
	if err := db.Create(&models.ModuleService{ServiceName: "Order-NodeA", ProtoServiceName: "demo.Order", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}).Error; err != nil {
		t.Fatal(err)
	}
	var ids []uint64
	for i, scope := range []string{models.ScopeShared, models.ScopePrivate, models.ScopePrivate, models.ScopeShared} {
		s := models.RecordingSession{SessionNo: fmt.Sprintf("REC_WB_%d", i), Name: "测试", Scope: scope, OwnerID: a.ID, Status: "STOPPED", TargetProcessIDs: datatypes.JSON("[10]")}
		if i == 2 {
			s.OwnerID = b.ID
		}
		if err := db.Create(&s).Error; err != nil {
			t.Fatal(err)
		}
		ids = append(ids, s.ID)
		if i == 3 {
			continue
		}
		for j := 1; j <= 2; j++ {
			rec := models.RpcRecord{SessionID: s.ID, SeqNo: int64(j), ProcessID: 10, Direction: "INGRESS", ExchangeType: models.ExchangeUnary, ServiceName: "Order-NodeA", Operation: "Submit", ReqCapturedAtNs: time.Now().UnixNano(), CreatedAt: time.Now()}
			if err := db.Create(&rec).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		q             string
		status, total int
		first         uint64
	}{
		{"service_name=demo.Order&page_size=1", 200, 2, ids[1]},
		{"service_name=Order-NodeA&page_size=1&page=2", 200, 2, ids[0]},
		{"service_name=Unknown", 200, 0, 0},
		{"service_name=Order%25", 200, 0, 0},
		{fmt.Sprintf("session_id=%d", ids[2]), 200, 0, 0},
		{fmt.Sprintf("session_id=%d", ids[3]), 200, 1, ids[3]},
		{"session_id=0", 400, 0, 0}, {"session_id=-1", 400, 0, 0}, {"session_id=abc", 400, 0, 0},
	} {
		t.Run(tc.q, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/recording-sessions?"+tc.q, nil)
			req.Header.Set("Authorization", "Bearer "+generateTestJWT(t, a))
			r.ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Fatalf("状态 %d，期望 %d", w.Code, tc.status)
			}
			if tc.status != 200 {
				return
			}
			var got struct {
				Total int
				Items []models.RecordingSession
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Total != tc.total || (tc.first == 0 && len(got.Items) != 0) || (tc.first != 0 && (len(got.Items) != 1 || got.Items[0].ID != tc.first)) {
				t.Fatalf("批次筛选错误 %d / %d", got.Total, len(got.Items))
			}
		})
	}
}
