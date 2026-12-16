package handlers_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/hub"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func seedPlatformProductTree(t *testing.T, db *gorm.DB, code, name string) (models.PlatformArchElement, models.PlatformArchElement, models.PlatformArchElement) {
	t.Helper()
	prod := models.PlatformArchElement{
		Identifier: code,
		NameCn:     name,
		NameEn:     code,
		Type:       models.ArchElemTypeProduct,
	}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create platform product %s failed: %v", code, err)
	}
	sub := models.PlatformArchElement{
		Identifier: code + "-sub",
		NameCn:     name + "-子系统",
		NameEn:     code + "-sub",
		Type:       models.ArchElemTypeSubsystem,
		ParentID:   &prod.ID,
	}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("create platform subsystem %s failed: %v", code, err)
	}
	mod := models.PlatformArchElement{
		Identifier: code + "-mod",
		NameCn:     name + "-模块",
		NameEn:     code + "-mod",
		Type:       models.ArchElemTypeModule,
		ParentID:   &sub.ID,
	}
	if err := db.Create(&mod).Error; err != nil {
		t.Fatalf("create platform module %s failed: %v", code, err)
	}
	return prod, sub, mod
}

func doProdReq(r http.Handler, method, path, token string, productID uint, body any) *httptest.ResponseRecorder {
	var bodyReader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		bodyReader = bytes.NewReader(raw)
	} else {
		bodyReader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, bodyReader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if productID > 0 {
		req.Header.Set("X-Product-Id", fmt.Sprintf("%d", productID))
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// TestProductContextMiddleware_And_GetArchProducts 验证 GET /api/arch/products 与 ProductContextMiddleware 全分支。
func TestProductContextMiddleware_And_GetArchProducts(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	_, adminToken := createTestUser(t, db, "prod_ctx_admin", config.AdminRole)

	origAuto := config.AppConfig.Arch.AutoSelectSingleProduct
	t.Cleanup(func() { config.AppConfig.Arch.AutoSelectSingleProduct = origAuto })

	// 1. 0 产品 + auto_select=true -> 兼容模式放行 (200)
	trueVal := true
	config.AppConfig.Arch.AutoSelectSingleProduct = &trueVal
	w0 := doProdReq(r, http.MethodGet, "/api/arch/subsystems", adminToken, 0, nil)
	if w0.Code != http.StatusOK {
		t.Fatalf("0 products + auto_select=true expected 200, got %d: %s", w0.Code, w0.Body.String())
	}

	// 2. 1 产品 + auto_select=true -> 自动选中唯一产品
	prodA, _, modA := seedPlatformProductTree(t, db, "prod-alpha", "Alpha产品")
	if err := db.Create(&models.Agent{ProductID: prodA.ID, Name: "alpha-agent", Scope: models.ScopeShared, Endpoint: "http://10.1.0.1:9090", Status: models.AgentStatusOnline}).Error; err != nil {
		t.Fatalf("create alpha agent failed: %v", err)
	}
	w1 := doProdReq(r, http.MethodGet, "/api/agents", adminToken, 0, nil)
	if w1.Code != http.StatusOK {
		t.Fatalf("1 product + auto_select=true expected 200, got %d: %s", w1.Code, w1.Body.String())
	}
	if !strings.Contains(w1.Body.String(), "alpha-agent") {
		t.Fatalf("expected auto-selected prodA agent in response, got %s", w1.Body.String())
	}

	// 3. 1 产品 + auto_select=false -> 400 PRODUCT_CONTEXT_REQUIRED
	falseVal := false
	config.AppConfig.Arch.AutoSelectSingleProduct = &falseVal
	w1Strict := doProdReq(r, http.MethodGet, "/api/agents", adminToken, 0, nil)
	if w1Strict.Code != http.StatusBadRequest || !strings.Contains(w1Strict.Body.String(), handlers.ErrCodeProductContextRequired) {
		t.Fatalf("1 product + auto_select=false expected 400 PRODUCT_CONTEXT_REQUIRED, got %d: %s", w1Strict.Code, w1Strict.Body.String())
	}
	config.AppConfig.Arch.AutoSelectSingleProduct = &trueVal

	// 4. 多产品 -> 缺省返 400 PRODUCT_CONTEXT_REQUIRED；GET /api/arch/products 豁免且返回汇总统计
	prodB, _, _ := seedPlatformProductTree(t, db, "prod-beta", "Beta产品")
	if err := db.Create(&models.Agent{ProductID: prodB.ID, Name: "beta-agent", Scope: models.ScopeShared, Endpoint: "http://10.2.0.1:9090", Status: models.AgentStatusOnline}).Error; err != nil {
		t.Fatalf("create beta agent failed: %v", err)
	}

	wMultiNoCtx := doProdReq(r, http.MethodGet, "/api/agents", adminToken, 0, nil)
	if wMultiNoCtx.Code != http.StatusBadRequest || !strings.Contains(wMultiNoCtx.Body.String(), handlers.ErrCodeProductContextRequired) {
		t.Fatalf("multi-product without header expected 400 PRODUCT_CONTEXT_REQUIRED, got %d: %s", wMultiNoCtx.Code, wMultiNoCtx.Body.String())
	}

	wProducts := doProdReq(r, http.MethodGet, "/api/arch/products", adminToken, 0, nil)
	if wProducts.Code != http.StatusOK {
		t.Fatalf("GET /api/arch/products expected 200, got %d: %s", wProducts.Code, wProducts.Body.String())
	}
	var prodResp struct {
		Items                   []handlers.ArchProductItem `json:"items"`
		Total                   int                        `json:"total"`
		AutoSelectSingleProduct bool                       `json:"auto_select_single_product"`
	}
	if err := json.Unmarshal(wProducts.Body.Bytes(), &prodResp); err != nil {
		t.Fatalf("unmarshal products failed: %v", err)
	}
	if prodResp.Total != 2 || !prodResp.AutoSelectSingleProduct {
		t.Fatalf("expected 2 products with auto_select=true, got %+v", prodResp)
	}
	for _, it := range prodResp.Items {
		if it.SubsystemCount != 1 || it.ModuleCount != 1 || it.AgentCount != 1 {
			t.Fatalf("unexpected counts for product %s: %+v", it.Identifier, it)
		}
	}

	// 5. X-Product-Id 优先级高于 ?product_id=
	reqPrio := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/agents?product_id=%d", prodB.ID), nil)
	reqPrio.Header.Set("Authorization", "Bearer "+adminToken)
	reqPrio.Header.Set("X-Product-Id", fmt.Sprintf("%d", prodA.ID))
	wPrio := httptest.NewRecorder()
	r.ServeHTTP(wPrio, reqPrio)
	if wPrio.Code != http.StatusOK || !strings.Contains(wPrio.Body.String(), "alpha-agent") || strings.Contains(wPrio.Body.String(), "beta-agent") {
		t.Fatalf("expected X-Product-Id to override ?product_id=, got %d: %s", wPrio.Code, wPrio.Body.String())
	}

	// 6. 非法 product_id -> 400 INVALID_PRODUCT_ID；不存在或非 PRODUCT 节点 -> 404 PRODUCT_NOT_FOUND
	reqInvalid := httptest.NewRequest(http.MethodGet, "/api/agents", nil)
	reqInvalid.Header.Set("Authorization", "Bearer "+adminToken)
	reqInvalid.Header.Set("X-Product-Id", "abc")
	wInvalid := httptest.NewRecorder()
	r.ServeHTTP(wInvalid, reqInvalid)
	if wInvalid.Code != http.StatusBadRequest || !strings.Contains(wInvalid.Body.String(), handlers.ErrCodeInvalidProductID) {
		t.Fatalf("invalid header expected 400 INVALID_PRODUCT_ID, got %d: %s", wInvalid.Code, wInvalid.Body.String())
	}

	wNotFound := doProdReq(r, http.MethodGet, "/api/agents", adminToken, 999999, nil)
	if wNotFound.Code != http.StatusNotFound || !strings.Contains(wNotFound.Body.String(), handlers.ErrCodeProductNotFound) {
		t.Fatalf("unknown product expected 404 PRODUCT_NOT_FOUND, got %d: %s", wNotFound.Code, wNotFound.Body.String())
	}

	wNonProd := doProdReq(r, http.MethodGet, "/api/agents", adminToken, modA.ID, nil)
	if wNonProd.Code != http.StatusNotFound || !strings.Contains(wNonProd.Body.String(), handlers.ErrCodeProductNotFound) {
		t.Fatalf("module element ID used as product_id expected 404 PRODUCT_NOT_FOUND, got %d: %s", wNonProd.Code, wNonProd.Body.String())
	}
}

// TestCrossProduct_SameNameCreation_And_AntiIDOR 验证跨产品同名创建无冲突 + 全域跨产品防 IDOR 熔断。
func TestCrossProduct_SameNameCreation_And_AntiIDOR(t *testing.T) {
	r, db := setupProtoDocRouterAndDB(t)
	adminUser, adminToken := createTestUser(t, db, "idor_admin", config.AdminRole)

	prodA, subA, modA := seedPlatformProductTree(t, db, "iso-a", "隔离产品A")
	prodB, subB, _ := seedPlatformProductTree(t, db, "iso-b", "隔离产品B")

	// 1. 跨产品 ArchProfile 扩展配置 + 同名 ArchProcessGroup & ArchProcess 创建互不冲突
	wProfA := doProdReq(r, http.MethodPut, fmt.Sprintf("/api/arch/profiles/%d", subA.ID), adminToken, prodA.ID, map[string]any{"layer_level": 10})
	if wProfA.Code != http.StatusOK {
		t.Fatalf("upsert arch profile A failed: %d %s", wProfA.Code, wProfA.Body.String())
	}
	wProfB := doProdReq(r, http.MethodPut, fmt.Sprintf("/api/arch/profiles/%d", subB.ID), adminToken, prodB.ID, map[string]any{"layer_level": 10})
	if wProfB.Code != http.StatusOK {
		t.Fatalf("upsert arch profile B failed: %d %s", wProfB.Code, wProfB.Body.String())
	}

	wGrpA := doProdReq(r, http.MethodPost, "/api/arch/process-groups", adminToken, prodA.ID, map[string]any{"code": "GRP_PAY", "name": "支付进程组"})
	if wGrpA.Code != http.StatusCreated {
		t.Fatalf("create arch process group A failed: %d %s", wGrpA.Code, wGrpA.Body.String())
	}
	wGrpB := doProdReq(r, http.MethodPost, "/api/arch/process-groups", adminToken, prodB.ID, map[string]any{"code": "GRP_PAY", "name": "支付进程组"})
	if wGrpB.Code != http.StatusCreated {
		t.Fatalf("create same-code arch process group B failed: %d %s", wGrpB.Code, wGrpB.Body.String())
	}
	var grpA, grpB models.ArchProcessGroup
	_ = json.Unmarshal(wGrpA.Body.Bytes(), &grpA)
	_ = json.Unmarshal(wGrpB.Body.Bytes(), &grpB)

	wApA := doProdReq(r, http.MethodPost, "/api/arch/processes", adminToken, prodA.ID, map[string]any{
		"group_id": grpA.ID, "code": "PROC_ORDER", "name": "订单进程", "default_listen_port": 8081, "default_cmd_pattern": "order_svr",
	})
	if wApA.Code != http.StatusCreated {
		t.Fatalf("create arch process A failed: %d %s", wApA.Code, wApA.Body.String())
	}
	wApB := doProdReq(r, http.MethodPost, "/api/arch/processes", adminToken, prodB.ID, map[string]any{
		"group_id": grpB.ID, "code": "PROC_ORDER", "name": "订单进程", "default_listen_port": 8081, "default_cmd_pattern": "order_svr",
	})
	if wApB.Code != http.StatusCreated {
		t.Fatalf("create same-code arch process B failed: %d %s", wApB.Code, wApB.Body.String())
	}
	var apA models.ArchProcess
	_ = json.Unmarshal(wApA.Body.Bytes(), &apA)

	// 2. 预置 Product A 的各域实体，在 Product B 上下文访问全部返 404
	agentA := models.Agent{ProductID: prodA.ID, Name: "shared-agent", Scope: models.ScopeShared, Endpoint: "http://10.10.0.1:9090", Status: models.AgentStatusOnline}
	if err := db.Create(&agentA).Error; err != nil {
		t.Fatalf("create agentA failed: %v", err)
	}
	// 同名 Agent 在 Product B 可共存（不同 Endpoint）
	agentB := models.Agent{ProductID: prodB.ID, Name: "shared-agent", Scope: models.ScopeShared, Endpoint: "http://10.10.0.2:9090", Status: models.AgentStatusOnline}
	if err := db.Create(&agentB).Error; err != nil {
		t.Fatalf("create same-name agentB failed: %v", err)
	}
	procA := models.Process{AgentID: agentA.ID, ArchProcessID: apA.ID, EffectiveListenPort: 8081, ProbeStatus: models.ProbeStatusArmed}
	if err := db.Create(&procA).Error; err != nil {
		t.Fatalf("create procA failed: %v", err)
	}
	sessA := models.RecordingSession{ProductID: prodA.ID, SessionNo: "REC-A-1", Name: "rec-a", Scope: models.ScopeShared, Status: models.SessionStatusCompleted, OwnerID: adminUser.ID}
	if err := db.Create(&sessA).Error; err != nil {
		t.Fatalf("create sessA failed: %v", err)
	}
	suiteA := models.GoldenSuite{ProductID: prodA.ID, Code: "GS_SAME", Name: "套件A", ArchProcessID: apA.ID, Status: models.GoldenSuiteStatusActive}
	if err := db.Create(&suiteA).Error; err != nil {
		t.Fatalf("create suiteA failed: %v", err)
	}
	procAID := procA.ID
	taskA := models.ReplayTask{ProductID: prodA.ID, TaskNo: "RPL-A-1", Name: "replay-a", ArchProcessID: apA.ID, TargetProcessID: &procAID, OwnerID: adminUser.ID, LifecycleState: "COMPLETED", ResultStatus: models.ReplayResultPass}
	if err := db.Create(&taskA).Error; err != nil {
		t.Fatalf("create taskA failed: %v", err)
	}
	verA := testutil.EnsureDefaultVersion(t, db, prodA.ID)
	bceA := models.BreakingChangeEvent{ProductID: prodA.ID, VersionID: verA.ID, Source: "MANUAL", SchemaName: "order.pb", ToSchemaID: 1, ToVersion: 2, Status: models.BreakingAuditStatusOpen, BreakingRulesJSON: datatypes.JSON(`[]`), AffectedDependentsJSON: datatypes.JSON(`[]`)}
	if err := db.Create(&bceA).Error; err != nil {
		t.Fatalf("create bceA failed: %v", err)
	}
	repA := models.CheckReport{ProductID: prodA.ID, VersionID: verA.ID, TriggerSource: models.TriggerSourceManual, Status: "PASSED"}
	if err := db.Create(&repA).Error; err != nil {
		t.Fatalf("create repA failed: %v", err)
	}
	notifA := models.Notification{ProductID: prodA.ID, RecipientUserID: adminUser.ID, Category: "MR_GATE", Severity: "INFO", Title: "A通知", BodyMarkdown: "body"}
	if err := db.Create(&notifA).Error; err != nil {
		t.Fatalf("create notifA failed: %v", err)
	}
	cgrA := models.CIGateRun{ProductID: prodA.ID, VersionID: verA.ID, GateRunNo: "CGR-A-1", ArchProcessID: apA.ID, EnvAgentID: agentA.ID, AgentScope: models.ScopeShared, GateStatus: models.CIGateStatusPassed, StartedAt: time.Now()}
	if err := db.Create(&cgrA).Error; err != nil {
		t.Fatalf("create cgrA failed: %v", err)
	}

	// 先验证本产品可读，避免已关闭的录制数据库也返回 404，掩盖跨产品检查缺陷。
	if w := doProdReq(r, http.MethodGet, fmt.Sprintf("/api/recording-sessions/%d", sessA.ID), adminToken, prodA.ID, nil); w.Code != http.StatusOK {
		t.Fatalf("产品 A 应能查看本产品录制 %d %s", w.Code, w.Body.String())
	}
	idorCases := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"GetAgent", http.MethodGet, fmt.Sprintf("/api/agents/%d", agentA.ID), nil},
		{"GetProcess", http.MethodGet, fmt.Sprintf("/api/processes/%d", procA.ID), nil},
		{"GetArchProcess", http.MethodGet, fmt.Sprintf("/api/arch/processes/%d", apA.ID), nil},
		{"UpsertArchProfile", http.MethodPut, fmt.Sprintf("/api/arch/profiles/%d", subA.ID), map[string]any{"layer_level": 20}},
		{"GetModule", http.MethodGet, fmt.Sprintf("/api/arch/modules/%d", modA.ID), nil},
		{"GetRecordingSession", http.MethodGet, fmt.Sprintf("/api/recording-sessions/%d", sessA.ID), nil},
		{"GetGoldenSuite", http.MethodGet, fmt.Sprintf("/api/golden-suites/%d", suiteA.ID), nil},
		{"GetReplayTask", http.MethodGet, fmt.Sprintf("/api/replay-tasks/%d", taskA.ID), nil},
		{"GetBreakingEvent", http.MethodGet, fmt.Sprintf("/api/breaking-change-events/%d", bceA.ID), nil},
		{"GetCheckReport", http.MethodGet, fmt.Sprintf("/api/check-reports/%d", repA.ID), nil},
		{"MarkNotificationRead", http.MethodPost, fmt.Sprintf("/api/notifications/%d/read", notifA.ID), nil},
		{"GetCIGateRun", http.MethodGet, fmt.Sprintf("/api/ci-gate-runs/%d", cgrA.ID), nil},
	}

	for _, tc := range idorCases {
		w := doProdReq(r, tc.method, tc.path, adminToken, prodB.ID, tc.body)
		if w.Code != http.StatusNotFound {
			t.Errorf("Anti-IDOR [%s] in prodB targeting prodA resource expected 404, got %d: %s", tc.name, w.Code, w.Body.String())
		}
	}

	// 列表视图在 prodB 下不得泄露 prodA 的通知/门禁/破坏性事件
	wNotifB := doProdReq(r, http.MethodGet, "/api/notifications", adminToken, prodB.ID, nil)
	if wNotifB.Code != http.StatusOK || strings.Contains(wNotifB.Body.String(), "A通知") {
		t.Fatalf("prodB notifications leaked prodA item: %d %s", wNotifB.Code, wNotifB.Body.String())
	}
	wCgrB := doProdReq(r, http.MethodGet, "/api/ci-gate-runs", adminToken, prodB.ID, nil)
	if wCgrB.Code != http.StatusOK || strings.Contains(wCgrB.Body.String(), "CGR-A-1") {
		t.Fatalf("prodB ci-gate-runs leaked prodA item: %d %s", wCgrB.Code, wCgrB.Body.String())
	}
}

// TestPerProductCIToken_Isolation_Rotate_And_Revoke 验证分产品 CI Token 隔离、轮换、越界拒止与独立吊销。
func TestPerProductCIToken_Isolation_Rotate_And_Revoke(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	_, adminToken := createTestUser(t, db, "ci_iso_admin", config.AdminRole)

	prodA, _, _ := seedPlatformProductTree(t, db, "ci-prod-a", "CI产品A")
	prodB, _, _ := seedPlatformProductTree(t, db, "ci-prod-b", "CI产品B")

	// 分别为产品 A 与产品 B 轮换 CI Token
	wRotA := doProdReq(r, http.MethodPost, "/api/admin/ci-token/rotate", adminToken, prodA.ID, map[string]string{"description": "Prod A CI"})
	wRotB := doProdReq(r, http.MethodPost, "/api/admin/ci-token/rotate", adminToken, prodB.ID, map[string]string{"description": "Prod B CI"})
	if wRotA.Code != http.StatusOK || wRotB.Code != http.StatusOK {
		t.Fatalf("rotate tokens failed: A=%d B=%d", wRotA.Code, wRotB.Code)
	}
	var respA, respB struct {
		CIToken string `json:"ci_token"`
	}
	_ = json.Unmarshal(wRotA.Body.Bytes(), &respA)
	_ = json.Unmarshal(wRotB.Body.Bytes(), &respB)
	if respA.CIToken == "" || respB.CIToken == "" || respA.CIToken == respB.CIToken {
		t.Fatalf("expected distinct non-empty tokens for prodA and prodB")
	}

	// 仅在 Product B 下创建 ArchProcess + Agent；使用 Product A 的 CI Token 调用 /api/gates/evaluate 必须被隔离拒止 (404)
	grpB := models.ArchProcessGroup{ProductID: prodB.ID, Code: "GRP_B", Name: "B组"}
	_ = db.Create(&grpB).Error
	apB := models.ArchProcess{ProductID: prodB.ID, GroupID: models.Uint64Ptr(grpB.ID), Code: "PROC_B", Name: "B进程", DefaultListenPort: 9001}
	_ = db.Create(&apB).Error
	agentB := models.Agent{ProductID: prodB.ID, Name: "agent-b", Scope: models.ScopeShared, Endpoint: "http://10.9.0.2:9090", Status: models.AgentStatusOnline}
	_ = db.Create(&agentB).Error

	evalBody, _ := json.Marshal(map[string]any{
		"target_arch_process_id": apB.ID,
		"env_agent_id":           agentB.ID,
	})
	reqCross := httptest.NewRequest(http.MethodPost, "/api/gates/evaluate", bytes.NewReader(evalBody))
	reqCross.Header.Set("Content-Type", "application/json")
	reqCross.Header.Set("X-Contract-CI-Token", respA.CIToken)
	wCross := httptest.NewRecorder()
	r.ServeHTTP(wCross, reqCross)
	if wCross.Code != http.StatusNotFound {
		t.Fatalf("ProdA CI token targeting ProdB ArchProcess expected 404, got %d: %s", wCross.Code, wCross.Body.String())
	}

	// 吊销产品 A 的 CI Token：产品 A 失效 (401)，产品 B 仍有效（到达进程未挂载校验 400 而非 401）
	wRevA := doProdReq(r, http.MethodDelete, "/api/admin/ci-token", adminToken, prodA.ID, nil)
	if wRevA.Code != http.StatusOK {
		t.Fatalf("revoke prodA CI token failed: %d %s", wRevA.Code, wRevA.Body.String())
	}

	reqRevoked := httptest.NewRequest(http.MethodPost, "/api/gates/evaluate", bytes.NewReader(evalBody))
	reqRevoked.Header.Set("Content-Type", "application/json")
	reqRevoked.Header.Set("X-Contract-CI-Token", respA.CIToken)
	wRevoked := httptest.NewRecorder()
	r.ServeHTTP(wRevoked, reqRevoked)
	if wRevoked.Code != http.StatusUnauthorized {
		t.Fatalf("revoked prodA CI token expected 401, got %d: %s", wRevoked.Code, wRevoked.Body.String())
	}

	reqStillValid := httptest.NewRequest(http.MethodPost, "/api/gates/evaluate", bytes.NewReader(evalBody))
	reqStillValid.Header.Set("Content-Type", "application/json")
	reqStillValid.Header.Set("X-Contract-CI-Token", respB.CIToken)
	wStillValid := httptest.NewRecorder()
	r.ServeHTTP(wStillValid, reqStillValid)
	if wStillValid.Code == http.StatusUnauthorized {
		t.Fatalf("prodB CI token should remain valid after revoking prodA token, got 401: %s", wStillValid.Body.String())
	}
}

// TestProductIsolation_NoiseRules_Dashboard_And_SSE 验证分产品噪音规则覆写、大盘统计与 SSE 广播隔离。
func TestProductIsolation_NoiseRules_Dashboard_And_SSE(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	_, adminToken := createTestUser(t, db, "nd_iso_admin", config.AdminRole)

	prodA, _, _ := seedPlatformProductTree(t, db, "nd-a", "产品A")
	prodB, _, _ := seedPlatformProductTree(t, db, "nd-b", "产品B")

	// 1. 噪音规则隔离：在 Product A 下新增产品专属噪音规则，Product B 下不得可见
	wPutNoiseA := doProdReq(r, http.MethodPost, "/api/admin/noise-rules/append", adminToken, prodA.ID, map[string]any{
		"rule": "alpha.health.*",
	})
	if wPutNoiseA.Code != http.StatusOK {
		t.Fatalf("POST noise rules append for prodA failed: %d %s", wPutNoiseA.Code, wPutNoiseA.Body.String())
	}
	wGetNoiseA := doProdReq(r, http.MethodGet, "/api/noise-rules", adminToken, prodA.ID, nil)
	wGetNoiseB := doProdReq(r, http.MethodGet, "/api/noise-rules", adminToken, prodB.ID, nil)
	if !strings.Contains(wGetNoiseA.Body.String(), "alpha.health.*") {
		t.Fatalf("expected alpha.health.* in prodA noise rules, got %s", wGetNoiseA.Body.String())
	}
	if strings.Contains(wGetNoiseB.Body.String(), "alpha.health.*") {
		t.Fatalf("prodA noise rule leaked into prodB: %s", wGetNoiseB.Body.String())
	}

	// 1.5 Protodoc 隔离：仅在 Product A 下存在已激活 ProtoSchema + ProtoOperation，Product B 下文档树为空
	verA := testutil.EnsureDefaultVersion(t, db, prodA.ID)
	_ = testutil.EnsureDefaultVersion(t, db, prodB.ID)
	alphaSchema := models.ProtoSchema{
		ProductID:       prodA.ID,
		VersionID:       verA.ID,
		Name:            "alpha_doc_only.pb",
		Version:         1,
		FileName:        "alpha_doc_only.pb",
		FileSHA256:      "alpha_sha",
		FileSize:        8,
		DescriptorBytes: []byte{0x0a, 0x00},
		IsActive:        true,
	}
	if err := db.Create(&alphaSchema).Error; err != nil {
		t.Fatalf("create proto schema for prodA failed: %v", err)
	}
	if err := db.Create(&models.ProtoOperation{
		ProductID:          prodA.ID,
		VersionID:          verA.ID,
		SchemaID:           alphaSchema.ID,
		ProtoFile:          "alpha.proto",
		ProtoPackage:       "alpha.v1",
		ProtoService:       "AlphaOrphanSvc",
		ServiceName:        "alpha.v1.AlphaOrphanSvc",
		Operation:          "Ping",
		ReqMessageFullName: "alpha.v1.PingReq",
		RspMessageFullName: "alpha.v1.PingRsp",
		IsActive:           true,
	}).Error; err != nil {
		t.Fatalf("create proto operation for prodA failed: %v", err)
	}
	wDocA := doProdReq(r, http.MethodGet, "/api/proto-docs/tree", adminToken, prodA.ID, nil)
	wDocB := doProdReq(r, http.MethodGet, "/api/proto-docs/tree", adminToken, prodB.ID, nil)
	if wDocA.Code != http.StatusOK || wDocB.Code != http.StatusOK {
		t.Fatalf("GET /api/proto-docs/tree failed: A=%d B=%d", wDocA.Code, wDocB.Code)
	}
	if strings.Contains(wDocB.Body.String(), "alpha_doc_only") {
		t.Fatalf("prodA protodoc schema leaked into prodB: %s", wDocB.Body.String())
	}

	// 2. Dashboard 统计隔离：Product A 有 1 个未认领活跃契约服务，Product B 大盘孤儿服务数为 0
	wDashA := doProdReq(r, http.MethodGet, "/api/dashboard/overview", adminToken, prodA.ID, nil)
	wDashB := doProdReq(r, http.MethodGet, "/api/dashboard/overview", adminToken, prodB.ID, nil)
	if wDashA.Code != http.StatusOK || wDashB.Code != http.StatusOK {
		t.Fatalf("dashboard overview failed: A=%d B=%d", wDashA.Code, wDashB.Code)
	}
	var dashA, dashB struct {
		ContractAssets struct {
			OrphanServices int `json:"orphan_services"`
		} `json:"contract_assets"`
	}
	_ = json.Unmarshal(wDashA.Body.Bytes(), &dashA)
	_ = json.Unmarshal(wDashB.Body.Bytes(), &dashB)
	if dashA.ContractAssets.OrphanServices != 1 || dashB.ContractAssets.OrphanServices != 0 {
		t.Fatalf("dashboard isolation failed: prodA orphans=%d, prodB orphans=%d, bodyA=%s",
			dashA.ContractAssets.OrphanServices, dashB.ContractAssets.OrphanServices, wDashA.Body.String())
	}

	// 3. SSE Broker 按 productID 隔离广播
	broker := hub.NewSSEBroker()
	subAID, chA := broker.SubscribeForUserAndProduct(1, prodA.ID)
	defer broker.Unsubscribe(subAID)
	subBID, chB := broker.SubscribeForUserAndProduct(2, prodB.ID)
	defer broker.Unsubscribe(subBID)

	broker.BroadcastForProduct(prodA.ID, "test.product_event", map[string]any{"msg": "only-alpha"})

	select {
	case evt := <-chA:
		raw, _ := json.Marshal(evt.Data)
		if !strings.Contains(string(raw), "only-alpha") {
			t.Fatalf("subA received unexpected payload: %s", string(raw))
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("subA did not receive prodA broadcast")
	}

	select {
	case leaked := <-chB:
		t.Fatalf("subB unexpectedly received prodA event: %+v", leaked)
	case <-time.After(120 * time.Millisecond):
		// OK: no leakage
	}
}
