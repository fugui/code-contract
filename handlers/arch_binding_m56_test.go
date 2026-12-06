package handlers_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestArchBindingRecommendationsHTTP_ThreeChannels_OnlyMine_Confirm_And_Ignore(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB failed: %v", err)
	}
	r, _ := setupGoldenSuiteTestServer(t, db)

	adminUser, adminToken := createTestUser(t, db, "m56_rec_admin", config.AdminRole)
	ownerUser, ownerToken := createTestUser(t, db, "m56_rec_owner", "developer")
	_, strangerToken := createTestUser(t, db, "m56_rec_stranger", "developer")

	prod := models.PlatformArchElement{Identifier: "M56_HTTP_PA", NameCn: "M56产品A", NameEn: "M56_HTTP_PA", Type: models.ArchElemTypeProduct, OwnerID: &adminUser.ID}
	prodOther := models.PlatformArchElement{Identifier: "M56_HTTP_PB", NameCn: "M56产品B", NameEn: "M56_HTTP_PB", Type: models.ArchElemTypeProduct, OwnerID: &adminUser.ID}
	_ = db.Create(&prod).Error
	_ = db.Create(&prodOther).Error

	subMine := models.PlatformArchElement{Identifier: "M56_SUB_MINE", NameCn: "负责子系统", NameEn: "M56_SUB_MINE", Type: models.ArchElemTypeSubsystem, ParentID: &prod.ID, OwnerID: &ownerUser.ID}
	subOther := models.PlatformArchElement{Identifier: "M56_SUB_OTHER", NameCn: "他人子系统", NameEn: "M56_SUB_OTHER", Type: models.ArchElemTypeSubsystem, ParentID: &prod.ID}
	_ = db.Create(&subMine).Error
	_ = db.Create(&subOther).Error

	modMine := models.PlatformArchElement{
		Identifier: "MOD_HTTP_MINE", NameCn: "支付模块", NameEn: "MOD_HTTP_MINE",
		Type: models.ArchElemTypeModule, ParentID: &subMine.ID, Artifacts: "libpay_so.so;pay-svr",
	}
	modOther := models.PlatformArchElement{
		Identifier: "MOD_HTTP_OTHER", NameCn: "物流模块", NameEn: "MOD_HTTP_OTHER",
		Type: models.ArchElemTypeModule, ParentID: &subOther.ID, Artifacts: "ship-svr",
	}
	_ = db.Create(&modMine).Error
	_ = db.Create(&modOther).Error

	apPay := models.ArchProcess{ProductID: prod.ID, Code: "pay-svr", Name: "PaySvr", Lifecycle: models.ArchProcLifecycleConfirmed}
	apShip := models.ArchProcess{ProductID: prod.ID, Code: "ship-svr", Name: "ShipSvr", Lifecycle: models.ArchProcLifecycleConfirmed}
	_ = db.Create(&apPay).Error
	_ = db.Create(&apShip).Error

	ag := models.Agent{ProductID: prod.ID, Name: "m56-http-ag", Endpoint: "10.95.0.1:8090", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	_ = db.Create(&ag).Error
	pPay := models.Process{
		AgentID: ag.ID, ArchProcessID: apPay.ID, EffectiveListenPort: 27001,
		ObservedExePath: "/opt/bin/pay-svr", ObservedLoadedLibs: datatypes.JSON(`["libpay_so.so"]`), ExtraDownstreams: datatypes.JSON("[]"),
	}
	_ = db.Create(&pPay).Error
	svcPay := models.ModuleService{ProductID: prod.ID, ModuleElementID: nil, ServiceName: "m56.v1.PayCharge", Source: models.ServiceSourceCSGDiscovered}
	_ = db.Create(&svcPay).Error
	_ = db.Create(&models.ServicePlacement{ModuleServiceID: svcPay.ID, ProcessID: pPay.ID, Status: models.PlacementStatusActive}).Error

	// 1. GET /api/arch/binding-recommendations?only_mine=true 只返回当前负责人名下建议且零落库
	wAll := doProdReq(r, http.MethodGet, "/api/arch/binding-recommendations", ownerToken, prod.ID, nil)
	if wAll.Code != http.StatusOK {
		t.Fatalf("GET binding-recommendations 期望 200，实际 %d: %s", wAll.Code, wAll.Body.String())
	}
	var allResp topology.BindingRecommendationsResponseDTO
	_ = json.Unmarshal(wAll.Body.Bytes(), &allResp)
	if len(allResp.ProcessModuleRecs) != 2 {
		t.Fatalf("全量推荐期望 2 条，实际: %+v", allResp.ProcessModuleRecs)
	}

	wMine := doProdReq(r, http.MethodGet, "/api/arch/binding-recommendations?only_mine=true", ownerToken, prod.ID, nil)
	if wMine.Code != http.StatusOK {
		t.Fatalf("GET binding-recommendations?only_mine=true 期望 200，实际 %d: %s", wMine.Code, wMine.Body.String())
	}
	var mineResp topology.BindingRecommendationsResponseDTO
	_ = json.Unmarshal(wMine.Body.Bytes(), &mineResp)
	if len(mineResp.ProcessModuleRecs) != 1 || mineResp.ProcessModuleRecs[0].ModuleElementID != modMine.ID ||
		mineResp.ProcessModuleRecs[0].BindingSource != models.BindingSourceSoMapMatch {
		t.Fatalf("only_mine 期望仅返回 modMine (SO_MAP_MATCH HIGH)，实际: %+v", mineResp.ProcessModuleRecs)
	}

	// 2. GET /api/arch/inbox?only_mine=true 透出推荐摘要
	wInbox := doProdReq(r, http.MethodGet, "/api/arch/inbox?only_mine=true", ownerToken, prod.ID, nil)
	if wInbox.Code != http.StatusOK {
		t.Fatalf("GET /api/arch/inbox?only_mine=true 期望 200，实际 %d: %s", wInbox.Code, wInbox.Body.String())
	}
	var inboxResp topology.ArchInboxResponseDTO
	_ = json.Unmarshal(wInbox.Body.Bytes(), &inboxResp)
	if inboxResp.BindingRecommendations == nil || len(inboxResp.BindingRecommendations.ProcessModuleRecs) != 1 {
		t.Fatalf("inbox binding_recommendations 不符预期: %+v", inboxResp.BindingRecommendations)
	}

	// 3. 无关用户调用 confirm -> 403；跨产品调用 confirm -> 404
	confirmPayload := map[string]any{
		"items": []map[string]any{
			{
				"kind":              topology.RecKindProcessModule,
				"module_element_id": modMine.ID,
				"arch_process_id":   apPay.ID,
				"binding_source":    models.BindingSourceSoMapMatch,
				"confidence":        models.BindingConfidenceHigh,
				"artifact_hint":     "libpay_so.so",
			},
			{
				"kind":              topology.RecKindServiceClaim,
				"module_element_id": modMine.ID,
				"service_id":        svcPay.ID,
			},
		},
	}
	if w403 := doProdReq(r, http.MethodPost, "/api/arch/binding-recommendations/confirm", strangerToken, prod.ID, confirmPayload); w403.Code != http.StatusForbidden {
		t.Fatalf("非负责人 confirm 期望 403，实际 %d: %s", w403.Code, w403.Body.String())
	}
	if w404 := doProdReq(r, http.MethodPost, "/api/arch/binding-recommendations/confirm", adminToken, prodOther.ID, confirmPayload); w404.Code != http.StatusNotFound {
		t.Fatalf("跨产品 confirm 期望 404，实际 %d: %s", w404.Code, w404.Body.String())
	}

	// 4. 负责人 confirm 成功，写入 N:M 绑定 + 认领服务
	wConfirm := doProdReq(r, http.MethodPost, "/api/arch/binding-recommendations/confirm", ownerToken, prod.ID, confirmPayload)
	if wConfirm.Code != http.StatusOK {
		t.Fatalf("负责人 confirm 期望 200，实际 %d: %s", wConfirm.Code, wConfirm.Body.String())
	}
	var cRes topology.ConfirmRecommendationsResult
	_ = json.Unmarshal(wConfirm.Body.Bytes(), &cRes)
	if cRes.ConfirmedBindingCount != 1 || cRes.ConfirmedClaimCount != 1 {
		t.Fatalf("confirm 计数异常: %+v", cRes)
	}

	// 5. POST /api/arch/binding-recommendations/ignore 忽略他人条目
	ignoreKey := allResp.ProcessModuleRecs[1].RecKey
	if allResp.ProcessModuleRecs[1].ModuleElementID != modOther.ID {
		ignoreKey = allResp.ProcessModuleRecs[0].RecKey
	}
	wIgn := doProdReq(r, http.MethodPost, "/api/arch/binding-recommendations/ignore", ownerToken, prod.ID, map[string]any{
		"keys": []string{ignoreKey},
	})
	if wIgn.Code != http.StatusOK {
		t.Fatalf("ignore 期望 200，实际 %d: %s", wIgn.Code, wIgn.Body.String())
	}
	wAfter := doProdReq(r, http.MethodGet, "/api/arch/binding-recommendations", ownerToken, prod.ID, nil)
	var afterResp topology.BindingRecommendationsResponseDTO
	_ = json.Unmarshal(wAfter.Body.Bytes(), &afterResp)
	if afterResp.TotalCount != 0 || afterResp.IgnoredCount != 1 {
		t.Fatalf("confirm+ignore 后期望 total=0, ignored=1，实际: %+v", afterResp)
	}
}
