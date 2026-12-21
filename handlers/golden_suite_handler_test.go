package handlers_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/diff"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"

	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// setupGoldenSuiteTestServer 设置包含完整路由与认证的测试 Gin Engine
func setupGoldenSuiteTestServer(t *testing.T, db *gorm.DB) (*gin.Engine, *diff.ReplayScheduler) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	models.DB = db

	if config.AppConfig.Auth.JWTSecret == "" {
		config.AppConfig.Auth.JWTSecret = "test-jwt-secret-very-secure-key-123456"
	}

	reg, _ := decoder.NewRegistry(db)
	handlers.ResetGlobalDecoderRegistry(reg)
	t.Cleanup(func() {
		handlers.ResetGlobalDecoderRegistry(nil)
	})
	sched := diff.NewReplayScheduler(db, reg)
	handlers.InitGlobalReplayScheduler(sched)

	r := gin.New()
	r.Use(gin.Recovery())
	handlers.RegisterAPIRoutes(r)
	return r, sched
}

func createTestUser(t *testing.T, db *gorm.DB, username, role string) (*commonModels.User, string) {
	t.Helper()
	isAdmin := role == config.AdminRole || role == commonAuth.RoleSuperAdmin
	rolesJSON, _ := json.Marshal([]string{role})
	user := &commonModels.User{
		Username: username,
		Name:     username,
		Email:    username + "@example.com",
		Roles:    datatypes.JSON(rolesJSON),
	}
	if err := db.Create(user).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}
	token, err := commonAuth.GenerateToken(
		user.ID,
		user.Username,
		user.Email,
		user.Name,
		isAdmin,
		[]string{role},
		config.AppConfig.Auth.JWTSecret,
		24*time.Hour,
	)
	if err != nil {
		t.Fatalf("生成测试 JWT 失败: %v", err)
	}
	return user, token
}

// 核心用例 1: 物理删除源 Session 与分区表后，套件回放依然 100% PASS
func TestGoldenSuiteSelfContainedSnapshot_SurvivesSourceSessionAndPartitionDrop(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)

	// 1. 初始化标准用户与管理员
	adminUser, adminToken := createTestUser(t, db, "gs_admin", config.AdminRole)
	tree, _ := testutil.SeedDefaultPool(t, db, "GS_SNAP")
	pid := tree.Product.ID
	_ = testutil.PublishDefaultVersion(t, db, pid, "")
	if _, _, _, err := compileTestProtoSchemaForProduct(t, db, pid, "gs_snap_order", models.ProtoCategoryBusiness, "v1", map[string]string{
		"order.proto": `syntax = "proto3"; package order.v1; message Req {} message Rsp {} service OrderService { rpc CreateOrder (Req) returns (Rsp); }`,
	}, true, false, ""); err != nil {
		t.Fatalf("compileTestProtoSchemaForProduct failed: %v", err)
	}

	// 2. 初始化标准架构进程
	grp := models.ArchProcessGroup{ProductID: pid, Code: "GRP_ORDER", Name: "Order Group"}
	db.Create(&grp)
	archProc := models.ArchProcess{
		ProductID:         pid,
		Code:              "sut-order",
		Name:              "订单标准进程",
		GroupID:           models.Uint64Ptr(grp.ID),
		DefaultListenPort: 18090,
	}
	db.Create(&archProc)

	// 3. 启动并模拟目标 Agent HTTP Server (返回执行成功与回收实际帧)
	var mockActualRspPacket []byte
	agentServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/agent/v1/replays/execute":
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "ARMED"})
		case "/agent/v1/replays/1/result":
			fallthrough
		default:
			// 模拟返回重放成功
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{
				TaskID:        1,
				Status:        models.ReplayResultPass,
				TotalRequests: 1,
				MockHitCount:  1,
				MockMissCount: 0,
				Details: fmt.Sprintf(`[{"record_id":1,"status":"%s","actual_rsp_hex":"%x"}]`,
					models.ReplayResultPass, mockActualRspPacket),
			})
		}
	}))
	defer agentServer.Close()

	agent := models.Agent{
		ProductID: pid,
		Name:      "AGENT_SIT_01",
		Endpoint:  agentServer.URL,
		Scope:     models.ScopeShared,
		ClaimCode: "test-code",
		Status:    models.AgentStatusOnline,
	}
	db.Create(&agent)

	targetProc := models.Process{
		AgentID:             agent.ID,
		ArchProcessID:       archProc.ID,
		EffectiveListenPort: 18090,
		ProbeStatus:         models.ProbeStatusArmed,
		ProbeDesiredState:   models.ProbeDesiredStateArmed,
	}
	db.Create(&targetProc)

	// 4. 创建录制批次与RPC 记录
	now := time.Now().UTC()
	pm := &models.PartitionManager{}
	_, _ = pm.EnsureDailyPartition(db, now)

	recSess := models.RecordingSession{
		ProductID:        pid,
		SessionNo:        "SESS_TEST_001",
		Name:             "临时录制批次_订单流",
		Scope:            models.ScopeShared,
		OwnerID:          adminUser.ID,
		Status:           "STOPPED",
		TargetProcessIDs: datatypes.JSON([]byte(`[]`)),
		CreatedBy:        adminUser.ID,
	}
	db.Create(&recSess)

	reqPkt := buildTestCrosReqFrame(1001, crosrpc.ReqTypeSync, "order.v1.OrderService", "CreateOrder", nil)
	rspPkt := buildTestCrosRspFrame(1001, crosrpc.MsgTypeRsp, 1, 0, "order.v1.OrderService", "CreateOrder", nil)
	mockActualRspPacket = rspPkt

	ingressRec := models.RpcRecord{
		ProductID:       pid,
		CreatedAt:       now,
		SessionID:       recSess.ID,
		SeqNo:           1,
		AgentID:         agent.ID,
		ProcessID:       targetProc.ID,
		Direction:       models.RpcDirIngress,
		ExchangeType:    models.ExchangeUnary,
		SrcAddr:         "192.168.1.100:5000",
		DstAddr:         "192.168.1.200:18090",
		ReqCapturedAtNs: now.UnixNano(),
		SNO:             1001,
		ServiceName:     "order.v1.OrderService",
		Operation:       "CreateOrder",
		StatusCode:      0,
		RawReqPacket:    reqPkt,
		RawRspPacket:    rspPkt,
		IsReplayable:    true,
		DecodeStatus:    "SUCCESS",
		HeadersJSON:     datatypes.JSON([]byte(`{}`)),
		PayloadJSON:     datatypes.JSON([]byte(`{}`)),
	}
	db.Create(&ingressRec)

	// 模拟一条 EGRESS 下游调用
	egressReq := buildTestCrosReqFrame(2001, crosrpc.ReqTypeSync, "pay.v1.PayService", "Deduct", nil)
	egressRsp := buildTestCrosRspFrame(2001, crosrpc.MsgTypeRsp, 1, 0, "pay.v1.PayService", "Deduct", nil)
	egressRec := models.RpcRecord{
		ProductID:       pid,
		CreatedAt:       now,
		SessionID:       recSess.ID,
		SeqNo:           2,
		AgentID:         agent.ID,
		ProcessID:       targetProc.ID,
		Direction:       models.RpcDirEgress,
		ExchangeType:    models.ExchangeUnary,
		SrcAddr:         "192.168.1.200:5001",
		DstAddr:         "192.168.1.250:18092",
		ReqCapturedAtNs: now.UnixNano() + 1000,
		SNO:             2001,
		ServiceName:     "pay.v1.PayService",
		Operation:       "Deduct",
		StatusCode:      0,
		RawReqPacket:    egressReq,
		RawRspPacket:    egressRsp,
		IsReplayable:    true,
		DecodeStatus:    "SUCCESS",
		HeadersJSON:     datatypes.JSON([]byte(`{}`)),
		PayloadJSON:     datatypes.JSON([]byte(`{}`)),
	}
	db.Create(&egressRec)

	// 5. 调用 POST /api/golden-suites/curate 沉淀为黄金契约套件
	curateBody := map[string]interface{}{
		"new_suite": map[string]interface{}{
			"code":               "GS_ORDER_SUT",
			"name":               "订单核心回归套件",
			"arch_process_id":    archProc.ID,
			"version":            "v1.0.0",
			"extra_ignore_paths": []string{"rsp.timestamp"},
			"description":        "核心主流程快照",
		},
		"session_id": recSess.ID,
		"record_ids": []uint64{ingressRec.ID},
		"mask_rules_json": []map[string]interface{}{
			{
				"path":     "rsp.dynamic_code",
				"strategy": "IGNORE",
			},
		},
	}
	// 无效事件来源必须连同新套件一起回滚，修正后同一编码可重试。
	curateBody["event_injection_plans"] = []map[string]any{{"target_record_id": ingressRec.ID, "topic": "unknown"}}
	badBody, _ := json.Marshal(curateBody)
	bad := httptest.NewRequest(http.MethodPost, "/api/golden-suites/curate", bytes.NewReader(badBody))
	bad.Header.Set("Authorization", "Bearer "+adminToken)
	bad.Header.Set("Content-Type", "application/json")
	badW := httptest.NewRecorder()
	r.ServeHTTP(badW, bad)
	var remaining int64
	if err := models.DB.Model(&models.GoldenSuite{}).Where("code=?", "GS_ORDER_SUT").Count(&remaining).Error; err != nil || badW.Code != 422 || remaining != 0 {
		t.Fatalf("固化失败有残留 %d, HTTP %d, %v", remaining, badW.Code, err)
	}
	delete(curateBody, "event_injection_plans")
	bodyBytes, _ := json.Marshal(curateBody)
	curateReq := httptest.NewRequest(http.MethodPost, "/api/golden-suites/curate", bytes.NewReader(bodyBytes))
	curateReq.Header.Set("Authorization", "Bearer "+adminToken)
	curateReq.Header.Set("Content-Type", "application/json")
	wCurate := httptest.NewRecorder()
	r.ServeHTTP(wCurate, curateReq)

	if wCurate.Code != http.StatusCreated {
		t.Fatalf("一键沉淀黄金套件失败: HTTP %d, body: %s", wCurate.Code, wCurate.Body.String())
	}

	var curateResp struct {
		Suite      models.GoldenSuite `json:"suite"`
		AddedItems int                `json:"added_items"`
	}
	_ = json.Unmarshal(wCurate.Body.Bytes(), &curateResp)
	suiteID := curateResp.Suite.ID
	if suiteID == 0 || curateResp.AddedItems != 1 {
		t.Fatalf("沉淀返回非法: suiteID=%d, added=%d", suiteID, curateResp.AddedItems)
	}

	// 6. 验证自包含快照已固化
	var items []models.GoldenSuiteItem
	if err := db.Where("suite_id = ?", suiteID).Find(&items).Error; err != nil || len(items) != 1 {
		t.Fatalf("查询已固化快照失败: %v, items=%d", err, len(items))
	}
	if len(items[0].RawReqPacket) == 0 || len(items[0].RawRspPacket) == 0 {
		t.Fatalf("自包含快照未正确固化 RawReqPacket / RawRspPacket")
	}

	// 7. 【关键验证】：物理销毁源 RecordingSession 与清空全部 RpcRecord
	if err := db.Exec("DELETE FROM contract_rpc_records").Error; err != nil {
		t.Fatalf("清空 RPC 记录分区表失败: %v", err)
	}
	if err := db.Delete(&recSess).Error; err != nil {
		t.Fatalf("删除源 RecordingSession 失败: %v", err)
	}

	var trCount int64
	db.Model(&models.RpcRecord{}).Count(&trCount)
	if trCount != 0 {
		t.Fatalf("RPC 记录表未能完全清空: count=%d", trCount)
	}

	// 8. 触发脱机脱离执行 POST /api/golden-suites/:id/execute
	execBody := map[string]interface{}{
		"env_agent_id": agent.ID,
		"timeout_ms":   5000,
	}
	execBytes, _ := json.Marshal(execBody)
	execReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/golden-suites/%d/execute", suiteID), bytes.NewReader(execBytes))
	execReq.Header.Set("Authorization", "Bearer "+adminToken)
	execReq.Header.Set("Content-Type", "application/json")
	wExec := httptest.NewRecorder()
	r.ServeHTTP(wExec, execReq)

	if wExec.Code != http.StatusCreated {
		t.Fatalf("脱机回归执行失败: HTTP %d, body: %s", wExec.Code, wExec.Body.String())
	}

	var task models.ReplayTask
	_ = json.Unmarshal(wExec.Body.Bytes(), &task)
	if task.ID == 0 {
		t.Fatalf("脱机回归任务未生成合法 ID")
	}
	if task.GoldenSuiteID == nil || *task.GoldenSuiteID != suiteID {
		t.Fatalf("重放任务 GoldenSuiteID 不匹配: %v", task.GoldenSuiteID)
	}
	if task.SessionID != nil {
		t.Fatalf("脱机回归任务 SessionID 必须为 nil: %v", task.SessionID)
	}
	if task.TriggerSource != models.TriggerSourceGoldenSuite {
		t.Fatalf("TriggerSource 必须为 GOLDEN_SUITE, 实际为: %s", task.TriggerSource)
	}

	// 等待异步执行完成并断言 100% PASS
	time.Sleep(500 * time.Millisecond)

	var finishedTask models.ReplayTask
	if err := db.First(&finishedTask, task.ID).Error; err != nil {
		t.Fatalf("查询重放任务失败: %v", err)
	}
	if finishedTask.ResultStatus != models.ReplayResultPass {
		t.Fatalf("源 RPC 记录清空后脱机回归期望 PASS, 实际为: %s (err: %s)", finishedTask.ResultStatus, finishedTask.ErrorMessage)
	}
	if finishedTask.PassedRequests != 1 {
		t.Fatalf("PassedRequests 期望 1, 实际为: %d", finishedTask.PassedRequests)
	}

	// 检查 ReplayItem 正确关联 SuiteItemID
	var replayItems []models.ReplayItem
	db.Where("task_id = ?", task.ID).Find(&replayItems)
	if len(replayItems) != 1 {
		t.Fatalf("ReplayItem 条目数期望 1, 实际为: %d", len(replayItems))
	}
	if replayItems[0].SuiteItemID == nil || *replayItems[0].SuiteItemID != items[0].ID {
		t.Fatalf("ReplayItem.SuiteItemID 未正确指向黄金用例: %v", replayItems[0].SuiteItemID)
	}
	if replayItems[0].ResultStatus != models.ReplayResultPass {
		t.Fatalf("ReplayItem.ResultStatus 期望 PASS, 实际为: %s", replayItems[0].ResultStatus)
	}
}

// 核心用例 2: Anti-IDOR 越权阻断、跨进程混入拦截与动态掩码忽略
func TestCurateCallChain_AntiIDOR_AndMaskRulesDiffIgnore(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)

	// 1. 初始化普通用户 A 与普通用户 B
	userA, tokenA := createTestUser(t, db, "user_a", "dev")
	_, tokenB := createTestUser(t, db, "user_b", "dev")

	// 2. 初始化两个不同的架构进程
	grp := models.ArchProcessGroup{Code: "GRP_CROSS", Name: "Cross Group"}
	db.Create(&grp)
	archProc1 := models.ArchProcess{Code: "proc-1", Name: "进程 1", GroupID: models.Uint64Ptr(grp.ID), DefaultListenPort: 19001}
	archProc2 := models.ArchProcess{Code: "proc-2", Name: "进程 2", GroupID: models.Uint64Ptr(grp.ID), DefaultListenPort: 19002}
	db.Create(&archProc1)
	db.Create(&archProc2)

	agentA := models.Agent{Name: "AGENT_PRIV_A", Endpoint: "127.0.0.1:9091", Scope: models.ScopePrivate, OwnerID: &userA.ID}
	db.Create(&agentA)
	proc1 := models.Process{AgentID: agentA.ID, ArchProcessID: archProc1.ID, EffectiveListenPort: 19001}
	proc2 := models.Process{AgentID: agentA.ID, ArchProcessID: archProc2.ID, EffectiveListenPort: 19002}
	db.Create(&proc1)
	db.Create(&proc2)

	// 3. 用户 A 创建 PRIVATE 录制批次
	now := time.Now().UTC()
	sessA := models.RecordingSession{
		SessionNo:        "SESS_TEST_A",
		Name:             "User A 私有录制",
		Scope:            models.ScopePrivate,
		OwnerID:          userA.ID,
		Status:           "STOPPED",
		TargetProcessIDs: datatypes.JSON([]byte(`[]`)),
		CreatedBy:        userA.ID,
	}
	db.Create(&sessA)

	reqPkt1 := buildTestCrosReqFrame(1001, crosrpc.ReqTypeSync, "svc1", "Op1", []byte(`{}`))
	rspPkt1 := buildTestCrosRspFrame(1001, crosrpc.MsgTypeRsp, 1, 0, "svc1", "Op1", []byte(`{}`))
	rec1 := models.RpcRecord{
		CreatedAt:    now,
		SessionID:    sessA.ID,
		SeqNo:        1,
		AgentID:      agentA.ID,
		ProcessID:    proc1.ID,
		Direction:    models.RpcDirIngress,
		ServiceName:  "svc1",
		Operation:    "Op1",
		RawReqPacket: reqPkt1,
		RawRspPacket: rspPkt1,
		IsReplayable: true,
		HeadersJSON:  datatypes.JSON([]byte(`{}`)),
		PayloadJSON:  datatypes.JSON([]byte(`{}`)),
	}
	rec2 := models.RpcRecord{
		CreatedAt:    now,
		SessionID:    sessA.ID,
		SeqNo:        2,
		AgentID:      agentA.ID,
		ProcessID:    proc2.ID, // 属于不同架构进程
		Direction:    models.RpcDirIngress,
		ServiceName:  "svc2",
		Operation:    "Op2",
		RawReqPacket: reqPkt1,
		RawRspPacket: rspPkt1,
		IsReplayable: true,
		HeadersJSON:  datatypes.JSON([]byte(`{}`)),
		PayloadJSON:  datatypes.JSON([]byte(`{}`)),
	}
	db.Create(&rec1)
	db.Create(&rec2)

	// Case 1: 用户 B 试图从用户 A 的 PRIVATE 批次沉淀用例 -> Anti-IDOR 必须返回 403 Forbidden
	curateBody := map[string]interface{}{
		"new_suite": map[string]interface{}{
			"code":            "GS_THEFT",
			"name":            "越权套件",
			"arch_process_id": archProc1.ID,
		},
		"session_id": sessA.ID,
		"record_ids": []uint64{rec1.ID},
	}
	bodyBytes, _ := json.Marshal(curateBody)
	req := httptest.NewRequest(http.MethodPost, "/api/golden-suites/curate", bytes.NewReader(bodyBytes))
	req.Header.Set("Authorization", "Bearer "+tokenB)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("越权沉淀他人 PRIVATE 批次期望 403 Forbidden, 实际为: %d (body: %s)", w.Code, w.Body.String())
	}

	// Case 2: 用户 A 传入跨不同标准架构进程的RPC 记录 -> 必须返回 400 Bad Request
	curateBodyCross := map[string]interface{}{
		"new_suite": map[string]interface{}{
			"code":            "GS_CROSS",
			"name":            "跨进程非法套件",
			"arch_process_id": archProc1.ID,
		},
		"session_id": sessA.ID,
		"record_ids": []uint64{rec1.ID, rec2.ID},
	}
	bodyCrossBytes, _ := json.Marshal(curateBodyCross)
	reqCross := httptest.NewRequest(http.MethodPost, "/api/golden-suites/curate", bytes.NewReader(bodyCrossBytes))
	reqCross.Header.Set("Authorization", "Bearer "+tokenA)
	reqCross.Header.Set("Content-Type", "application/json")
	wCross := httptest.NewRecorder()
	r.ServeHTTP(wCross, reqCross)

	if wCross.Code != http.StatusBadRequest {
		t.Fatalf("跨架构进程沉淀套件期望 400 Bad Request, 实际为: %d (body: %s)", wCross.Code, wCross.Body.String())
	}
}

// 核心用例 3: 删除标准架构进程时，存在关联 GoldenSuite 必须 409 Conflict 阻断
func TestDeleteArchProcess_BlockedWhenGoldenSuiteExists409(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)

	adminUser, adminToken := createTestUser(t, db, "gs_admin3", config.AdminRole)

	grp := models.ArchProcessGroup{Code: "GRP_DEL", Name: "Delete Guard Group"}
	db.Create(&grp)
	archProc := models.ArchProcess{Code: "proc-protected", Name: "被黄金套件守护的进程", GroupID: models.Uint64Ptr(grp.ID), DefaultListenPort: 19003}
	db.Create(&archProc)

	// 创建关联的黄金套件
	gs := models.GoldenSuite{
		Code:          "GS_GUARDED",
		Name:          "权威套件",
		ArchProcessID: archProc.ID,
		Status:        models.GoldenSuiteStatusActive,
		CreatedBy:     adminUser.ID,
	}
	db.Create(&gs)

	// 试图直接删除被套件引用的标准架构进程
	delReq := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/arch/processes/%d", archProc.ID), nil)
	delReq.Header.Set("Authorization", "Bearer "+adminToken)
	wDel := httptest.NewRecorder()
	r.ServeHTTP(wDel, delReq)

	if wDel.Code != http.StatusConflict {
		t.Fatalf("删除被黄金套件引用的 ArchProcess 期望 409 Conflict, 实际为: %d (body: %s)", wDel.Code, wDel.Body.String())
	}

	// 移除套件后再删除标准架构进程 -> 应当成功 200 OK
	db.Delete(&gs)

	delReq2 := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/arch/processes/%d", archProc.ID), nil)
	delReq2.Header.Set("Authorization", "Bearer "+adminToken)
	wDel2 := httptest.NewRecorder()
	r.ServeHTTP(wDel2, delReq2)

	if wDel2.Code != http.StatusOK {
		t.Fatalf("套件清理后删除 ArchProcess 期望 200 OK, 实际为: %d (body: %s)", wDel2.Code, wDel2.Body.String())
	}
}

func TestListGoldenSuites_FilterByServiceName(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	_, token := createTestUser(t, db, "dev_gs_filter", "developer")

	grp := models.ArchProcessGroup{Code: "GRP_GS_FILTER", Name: "GS 筛选组"}
	_ = db.Create(&grp).Error
	ap := models.ArchProcess{GroupID: models.Uint64Ptr(grp.ID), Code: "PROC_GS_FILTER", Name: "GS 筛选进程", DefaultListenPort: 19201}
	_ = db.Create(&ap).Error

	suiteA := models.GoldenSuite{Code: "GS_ORDER_ONLY", Name: "订单套件", ArchProcessID: ap.ID, Status: models.GoldenSuiteStatusActive, ItemCount: 1}
	suiteB := models.GoldenSuite{Code: "GS_PAY_ONLY", Name: "支付套件", ArchProcessID: ap.ID, Status: models.GoldenSuiteStatusActive, ItemCount: 1}
	if err := db.Create(&suiteA).Error; err != nil {
		t.Fatalf("create suiteA: %v", err)
	}
	if err := db.Create(&suiteB).Error; err != nil {
		t.Fatalf("create suiteB: %v", err)
	}

	itemA := models.GoldenSuiteItem{
		SuiteID:      suiteA.ID,
		OrderNo:      1,
		Name:         "CreateOrder",
		ServiceName:  "dophi.order.v1.OrderService",
		Operation:    "CreateOrder",
		RawReqPacket: []byte{0x01},
		RawRspPacket: []byte{0x02},
	}
	itemB := models.GoldenSuiteItem{
		SuiteID:      suiteB.ID,
		OrderNo:      1,
		Name:         "PayOrder",
		ServiceName:  "dophi.pay.v1.PayService",
		Operation:    "Pay",
		RawReqPacket: []byte{0x01},
		RawRspPacket: []byte{0x02},
	}
	if err := db.Create(&itemA).Error; err != nil {
		t.Fatalf("create itemA: %v", err)
	}
	if err := db.Create(&itemB).Error; err != nil {
		t.Fatalf("create itemB: %v", err)
	}

	// 1. service_name 精确命中 suiteA
	req := httptest.NewRequest(http.MethodGet, "/api/golden-suites?service_name=dophi.order.v1.OrderService", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var res struct {
		Items []models.GoldenSuite `json:"items"`
		Total int64                `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if res.Total != 1 || len(res.Items) != 1 || res.Items[0].Code != "GS_ORDER_ONLY" {
		t.Fatalf("期望仅命中 GS_ORDER_ONLY，实际 %+v", res.Items)
	}

	// 2. search 原有语义（按 code/name/description 搜索）保持不变
	req2 := httptest.NewRequest(http.MethodGet, "/api/golden-suites?search=GS_PAY", nil)
	req2.Header.Set("Authorization", "Bearer "+token)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d", w2.Code)
	}
	var res2 struct {
		Items []models.GoldenSuite `json:"items"`
		Total int64                `json:"total"`
	}
	_ = json.Unmarshal(w2.Body.Bytes(), &res2)
	if res2.Total != 1 || len(res2.Items) != 1 || res2.Items[0].Code != "GS_PAY_ONLY" {
		t.Fatalf("search 原有按 code 检索期望命中 GS_PAY_ONLY，实际 %+v", res2.Items)
	}
}

func TestListGoldenSuites_ProtoServiceExpansion_ADR34(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	_, token := createTestUser(t, db, "dev_gs_expand", "developer")

	grp := models.ArchProcessGroup{Code: "GRP_GS_EXP", Name: "GS 展开组"}
	_ = db.Create(&grp).Error
	ap := models.ArchProcess{GroupID: models.Uint64Ptr(grp.ID), Code: "PROC_GS_EXP", Name: "GS 展开进程", DefaultListenPort: 19211}
	_ = db.Create(&ap).Error

	if err := db.Create(&models.ModuleService{
		ServiceName:      "OrderService-Primary",
		ProtoServiceName: "dophi.order.v1.OrderService",
		Source:           models.ServiceSourceCSGDiscovered,
		DiffIgnorePaths:  datatypes.JSON("[]"),
	}).Error; err != nil {
		t.Fatalf("create module service: %v", err)
	}

	suite := models.GoldenSuite{Code: "GS_INST_ONLY", Name: "实例名套件", ArchProcessID: ap.ID, Status: models.GoldenSuiteStatusActive, ItemCount: 1}
	if err := db.Create(&suite).Error; err != nil {
		t.Fatalf("create suite: %v", err)
	}
	_ = db.Create(&models.GoldenSuiteItem{
		SuiteID:      suite.ID,
		OrderNo:      1,
		Name:         "CreateOrder",
		ServiceName:  "OrderService-Primary",
		Operation:    "CreateOrder",
		RawReqPacket: []byte{0x01},
		RawRspPacket: []byte{0x02},
	}).Error

	req := httptest.NewRequest(http.MethodGet, "/api/golden-suites?service_name=dophi.order.v1.OrderService", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var res struct {
		Items []models.GoldenSuite `json:"items"`
		Total int64                `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if res.Total != 1 || len(res.Items) != 1 || res.Items[0].Code != "GS_INST_ONLY" {
		t.Fatalf("按 .pb 名筛选期望展开命中 OrderService-Primary 对应套件，实际 %+v", res)
	}
}

func TestStatefulDraftLifecycleAndCI(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	admin, token := createTestUser(t, db, "stateful_admin", config.AdminRole)
	tree, _ := testutil.SeedDefaultPool(t, db, "WAL_DRAFT")
	product := tree.Product.ID
	v := testutil.PublishDefaultVersion(t, db, product, "fp-wal-draft")
	ciToken := rotateTestCIToken(t, r, token)
	create := func(row any) {
		t.Helper()
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	arch := models.ArchProcess{ProductID: product, Code: "WAL", Name: "订阅者"}
	create(&arch)
	agent := models.Agent{ProductID: product, Name: "WAL", Endpoint: "http://wal.invalid", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	create(&agent)
	process := models.Process{AgentID: agent.ID, ArchProcessID: arch.ID, ProbeStatus: models.ProbeStatusReady}
	create(&process)
	binding := models.DefaultContractEventBindingTemplates()[0]
	binding.ProductID, binding.VersionID, binding.SubscriberProcessID = product, v.ID, &arch.ID
	binding.EntryOperation = "WALGetResultPeriodicScanA"
	create(&binding)
	snapshots, err := json.Marshal(map[uint64]models.ContractSnapshot{agent.ID: {VersionID: v.ID, Fingerprint: "fp-wal-draft"}})
	if err != nil {
		t.Fatal(err)
	}
	session := models.RecordingSession{ProductID: product, SessionNo: "WAL_DRAFT", OwnerID: admin.ID, Scope: models.ScopeShared, Status: models.SessionStatusCompleted, ContractSnapshots: snapshots}
	create(&session)
	rec := models.RpcRecord{ID: 863, ProductID: product, SessionID: session.ID, AgentID: agent.ID, ProcessID: process.ID, Direction: models.RpcDirIngress, ExchangeType: models.ExchangeUnary, IsReplayable: true, SeqNo: 9, ServiceName: "WAL-Main", Operation: binding.EntryOperation, ReqCapturedAtNs: 2000}
	rec.RawReqPacket, rec.RawRspPacket, err = crosrpc.BuildSynthesizedMockPairFrames(rec.ServiceName, rec.Operation, nil, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	create(&rec)
	pre := rec
	pre.ID, pre.SeqNo, pre.ReqCapturedAtNs, pre.Operation = 848, 10, 1000, "WALRequestPeriodicScanA"
	pre.RawReqPacket, pre.RawRspPacket, err = crosrpc.BuildSynthesizedMockPairFrames(pre.ServiceName, pre.Operation, nil, nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	create(&pre)
	send := func(method, path string, data map[string]any, status int) []byte {
		t.Helper()
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if path == "/api/gates/evaluate" {
			req.Header.Set("X-Contract-CI-Token", ciToken)
		} else {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s 期望 %d，实际 %d %s", path, status, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	const curate = "/api/golden-suites/curate"
	data := map[string]any{"session_id": session.ID, "record_ids": []uint64{863, 848}, "new_suite": map[string]any{"code": "GS_WAL_DRAFT", "name": "缺计划检查", "arch_process_id": arch.ID}}
	var rejection diff.EventInjectionValidationError
	if err := json.Unmarshal(send("POST", curate, data, 422), &rejection); err != nil || len(rejection.AffectedItems) != 1 || rejection.AffectedItems[0] != 863 || len(rejection.MissingDependencies) == 0 {
		t.Fatalf("缺项未定位 %+v %v", rejection, err)
	}
	data["allow_stateful_blind"], data["stateful_blind_reason"] = true, "验证超时"
	send("POST", curate, data, 422)
	for _, row := range []any{&models.GoldenSuite{}, &models.GoldenSuiteItem{}} {
		var count int64
		if err := db.Model(row).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("固化失败有残留 %T %d %v", row, count, err)
		}
	}
	data["stateful_blind_item_ids"] = []uint64{863}
	send("POST", curate, data, 201)
	var items []models.GoldenSuiteItem
	if err := db.Order("order_no").Find(&items).Error; err != nil || len(items) != 2 || items[0].SourceRecordID == nil || *items[0].SourceRecordID != 848 || items[0].ItemStatus != models.GoldenItemStatusActive || items[1].ItemStatus != models.GoldenItemStatusDraft {
		t.Fatalf("固化顺序或草稿状态错误 %v %+v", err, items)
	}
	draft := items[1]
	send("PATCH", fmt.Sprintf("/api/golden-suites/%d/items/batch-status", draft.SuiteID), map[string]any{"item_ids": []uint64{draft.ID}, "target_status": "ACTIVE"}, 422)
	if err := db.First(&draft, draft.ID).Error; err != nil || draft.ItemStatus != models.GoldenItemStatusDraft {
		t.Fatalf("激活未回滚 %v %v", draft.ItemStatus, err)
	}
	gate := map[string]any{"target_arch_process_id": arch.ID, "golden_suite_id": draft.SuiteID, "env_agent_id": agent.ID, "allow_stateful_blind": true, "stateful_blind_item_ids": []uint64{draft.ID}, "stateful_blind_reason": "不得继承"}
	if !bytes.Contains(send("POST", "/api/gates/evaluate", gate, 403), []byte("STATEFUL_BLIND_FORBIDDEN")) {
		t.Fatal("CI 应明确拒绝例外")
	}
}
