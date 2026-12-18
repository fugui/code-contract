package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"code-contract/config"
	"code-contract/internal/server/topology"
	"code-contract/internal/testutil"
	"code-contract/models"
)

// TestArchSSOT_ElementsTree_MixedHierarchy_And_LazyDetachedReconcile 验证 ADR-36 M54:
//  1. GET /api/arch/elements/tree 同时支持 subsystem -> group -> module 与 subsystem -> module 直挂；
//  2. 当平台共享表 architecture_elements 中节点被删除后，GET /api/arch/elements/tree 触发惰性对账，
//     将对应 contract_arch_profiles 置为 DETACHED、通过 detached_profiles 返回并写入 ARCH_ELEMENT_DETACHED 站内通知。
func TestArchSSOT_ElementsTree_MixedHierarchy_And_LazyDetachedReconcile(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	adminUser, adminToken := createTestUser(t, db, "m54_tree_admin", config.AdminRole)

	prod := models.PlatformArchElement{
		Identifier: "M54_PROD",
		NameCn:     "M54产品",
		NameEn:     "M54_PROD",
		Type:       models.ArchElemTypeProduct,
		OwnerID:    &adminUser.ID,
	}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create prod failed: %v", err)
	}
	sub := models.PlatformArchElement{
		Identifier: "M54_SUB",
		NameCn:     "核心子系统",
		NameEn:     "M54_SUB",
		Type:       models.ArchElemTypeSubsystem,
		ParentID:   &prod.ID,
		OwnerID:    &adminUser.ID,
	}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("create sub failed: %v", err)
	}
	grp := models.PlatformArchElement{
		Identifier: "M54_GRP",
		NameCn:     "交易功能组",
		NameEn:     "M54_GRP",
		Type:       models.ArchElemTypeGroup,
		ParentID:   &sub.ID,
	}
	if err := db.Create(&grp).Error; err != nil {
		t.Fatalf("create grp failed: %v", err)
	}
	groupedMod := models.PlatformArchElement{
		Identifier: "M54_MOD_GROUPED",
		NameCn:     "分组内模块",
		NameEn:     "M54_MOD_GROUPED",
		Type:       models.ArchElemTypeModule,
		ParentID:   &grp.ID,
	}
	directMod := models.PlatformArchElement{
		Identifier: "M54_MOD_DIRECT",
		NameCn:     "子系统直挂模块",
		NameEn:     "M54_MOD_DIRECT",
		Type:       models.ArchElemTypeModule,
		ParentID:   &sub.ID,
	}
	doomedMod := models.PlatformArchElement{
		Identifier: "M54_MOD_DOOMED",
		NameCn:     "待删除模块",
		NameEn:     "M54_MOD_DOOMED",
		Type:       models.ArchElemTypeModule,
		ParentID:   &sub.ID,
	}
	for _, el := range []*models.PlatformArchElement{&groupedMod, &directMod, &doomedMod} {
		if err := db.Create(el).Error; err != nil {
			t.Fatalf("create module %s failed: %v", el.Identifier, err)
		}
	}

	// 为待删除模块创建 ArchProfile（通过 PUT /api/arch/profiles/:elementId）
	wInitProf := doProdReq(r, http.MethodPut, fmt.Sprintf("/api/arch/profiles/%d", doomedMod.ID), adminToken, prod.ID, map[string]any{
		"layer_level": 15,
	})
	if wInitProf.Code != http.StatusOK {
		t.Fatalf("PUT profile for doomedMod failed: %d %s", wInitProf.Code, wInitProf.Body.String())
	}

	// 1. 查询树：同时包含 subsystem -> group -> module 与 subsystem -> module 直挂
	wTree := doProdReq(r, http.MethodGet, "/api/arch/elements/tree", adminToken, prod.ID, nil)
	if wTree.Code != http.StatusOK {
		t.Fatalf("GET /api/arch/elements/tree failed: %d %s", wTree.Code, wTree.Body.String())
	}
	var treeResp topology.ProductElementsTreeResp
	if err := json.Unmarshal(wTree.Body.Bytes(), &treeResp); err != nil {
		t.Fatalf("unmarshal tree failed: %v", err)
	}
	if treeResp.ProductID != prod.ID || treeResp.SubsystemCount != 1 || treeResp.ModuleCount != 3 || len(treeResp.Items) != 1 {
		t.Fatalf("unexpected tree counts: %+v", treeResp)
	}
	if len(treeResp.DetachedProfiles) != 0 {
		t.Fatalf("expected 0 detached profiles initially, got %+v", treeResp.DetachedProfiles)
	}

	subNode := treeResp.Items[0]
	var sawGrouped, sawDirect bool
	for _, ch := range subNode.Children {
		if ch.Type == models.ArchElemTypeGroup && ch.ID == grp.ID {
			for _, gch := range ch.Children {
				if gch.Type == models.ArchElemTypeModule && gch.ID == groupedMod.ID {
					sawGrouped = true
				}
			}
		}
		if ch.Type == models.ArchElemTypeModule && ch.ID == directMod.ID {
			sawDirect = true
		}
	}
	if !sawGrouped || !sawDirect {
		t.Fatalf("expected both grouped (%v) and direct (%v) modules under subsystem, got %s", sawGrouped, sawDirect, wTree.Body.String())
	}

	// 2. 模拟 code-bench 删除 doomedMod 节点后再次访问 GET /api/arch/elements/tree -> 惰性对账为 DETACHED + 触发通知
	if err := db.Delete(&models.PlatformArchElement{}, doomedMod.ID).Error; err != nil {
		t.Fatalf("delete doomedMod failed: %v", err)
	}

	wTree2 := doProdReq(r, http.MethodGet, "/api/arch/elements/tree", adminToken, prod.ID, nil)
	if wTree2.Code != http.StatusOK {
		t.Fatalf("GET /api/arch/elements/tree after delete failed: %d %s", wTree2.Code, wTree2.Body.String())
	}
	var treeResp2 topology.ProductElementsTreeResp
	if err := json.Unmarshal(wTree2.Body.Bytes(), &treeResp2); err != nil {
		t.Fatalf("unmarshal tree2 failed: %v", err)
	}
	if treeResp2.ModuleCount != 2 || len(treeResp2.DetachedProfiles) != 1 {
		t.Fatalf("expected ModuleCount=2 and 1 detached profile, got modules=%d detached=%+v", treeResp2.ModuleCount, treeResp2.DetachedProfiles)
	}
	dp := treeResp2.DetachedProfiles[0]
	if dp.ArchElementID != doomedMod.ID || dp.DetachedReason != models.DetachedReasonElementDeleted || dp.CachedIdentifier != doomedMod.Identifier {
		t.Fatalf("unexpected detached profile DTO: %+v", dp)
	}

	// 验证数据库 contract_arch_profiles 状态已落库为 DETACHED
	var dbProf models.ArchProfile
	if err := db.Where("arch_element_id = ?", doomedMod.ID).First(&dbProf).Error; err != nil {
		t.Fatalf("load detached ArchProfile failed: %v", err)
	}
	if dbProf.Status != models.ArchProfileStatusDetached || dbProf.DetachedReason != models.DetachedReasonElementDeleted {
		t.Fatalf("expected DB ArchProfile DETACHED/ELEMENT_DELETED, got %+v", dbProf)
	}

	// 验证已触发 ARCH_ELEMENT_DETACHED 站内通知
	var notif models.Notification
	if err := db.Where("product_id = ? AND category = ?", prod.ID, models.NotifCategoryArchDetached).First(&notif).Error; err != nil {
		t.Fatalf("expected ARCH_ELEMENT_DETACHED notification created for product %d, err=%v", prod.ID, err)
	}
	if notif.SourceID != dbProf.ID || !strings.Contains(notif.Title, "DETACHED") {
		t.Fatalf("unexpected ARCH_ELEMENT_DETACHED notification: %+v", notif)
	}
}

// TestArchSSOT_UpsertArchProfile_RBAC_Validation_LayerGuard_And_CrossProduct 验证 PUT /api/arch/profiles/:elementId 全分支：
// 1) 非管理员返回 403；
// 2) 管理员正常更新 layer_level / module_kind 返回 200；
// 3) 非法切换 CONTRACT_LIB（已绑进程）或破坏层级约束返回 409；
// 4) 跨产品元素返回 404。
func TestArchSSOT_UpsertArchProfile_RBAC_Validation_LayerGuard_And_CrossProduct(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	adminUser, adminToken := createTestUser(t, db, "m54_prof_admin", config.AdminRole)
	_, devToken := createTestUser(t, db, "m54_prof_dev", "developer")

	prodA, subA, modA := seedPlatformProductTree(t, db, "m54-a", "M54产品A")
	prodB, subB, _ := seedPlatformProductTree(t, db, "m54-b", "M54产品B")

	// 在 prodA 下追加两个模块用于测试 CONTRACT_LIB 与分层守卫
	modLib := models.PlatformArchElement{
		Identifier: "m54-a-lib",
		NameCn:     "M54契约库",
		NameEn:     "m54-a-lib",
		Type:       models.ArchElemTypeModule,
		ParentID:   &subA.ID,
	}
	modProvider := models.PlatformArchElement{
		Identifier: "m54-a-prov",
		NameCn:     "M54底层模块",
		NameEn:     "m54-a-prov",
		Type:       models.ArchElemTypeModule,
		ParentID:   &subA.ID,
	}
	for _, el := range []*models.PlatformArchElement{&modLib, &modProvider} {
		if err := db.Create(el).Error; err != nil {
			t.Fatalf("create module %s failed: %v", el.Identifier, err)
		}
	}

	// 1. 非管理员调用 PUT /api/arch/profiles/:elementId 必返 403
	w403 := doProdReq(r, http.MethodPut, fmt.Sprintf("/api/arch/profiles/%d", modA.ID), devToken, prodA.ID, map[string]any{
		"layer_level": 20,
	})
	if w403.Code != http.StatusForbidden {
		t.Fatalf("non-admin PUT /api/arch/profiles expected 403, got %d: %s", w403.Code, w403.Body.String())
	}

	// 2. 管理员更新 layer_level 与 module_kind -> 200
	wSubOK := doProdReq(r, http.MethodPut, fmt.Sprintf("/api/arch/profiles/%d", subA.ID), adminToken, prodA.ID, map[string]any{
		"layer_level": 20,
	})
	if wSubOK.Code != http.StatusOK {
		t.Fatalf("admin PUT subsystem layer_level expected 200, got %d: %s", wSubOK.Code, wSubOK.Body.String())
	}
	var subProf models.ArchProfile
	_ = json.Unmarshal(wSubOK.Body.Bytes(), &subProf)
	if subProf.LayerLevel != 20 || subProf.ElementType != models.ArchElemTypeSubsystem {
		t.Fatalf("unexpected subProf: %+v", subProf)
	}

	wLibOK := doProdReq(r, http.MethodPut, fmt.Sprintf("/api/arch/profiles/%d", modLib.ID), adminToken, prodA.ID, map[string]any{
		"module_kind": models.ModuleKindContractLib,
	})
	if wLibOK.Code != http.StatusOK {
		t.Fatalf("admin PUT module_kind=CONTRACT_LIB expected 200, got %d: %s", wLibOK.Code, wLibOK.Body.String())
	}
	var libProf models.ArchProfile
	_ = json.Unmarshal(wLibOK.Body.Bytes(), &libProf)
	if libProf.ModuleKind != models.ModuleKindContractLib {
		t.Fatalf("expected CONTRACT_LIB, got %+v", libProf)
	}

	// 3. 已绑定物理进程的业务模块禁止切换为 CONTRACT_LIB -> 409
	pgrp := models.ArchProcessGroup{ProductID: prodA.ID, Code: "M54_PG", Name: "M54进程组", CreatedBy: adminUser.ID}
	if err := db.Create(&pgrp).Error; err != nil {
		t.Fatalf("create pgrp failed: %v", err)
	}
	ap := models.ArchProcess{ProductID: prodA.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "m54-proc", Name: "M54进程", CreatedBy: adminUser.ID}
	if err := db.Create(&ap).Error; err != nil {
		t.Fatalf("create ap failed: %v", err)
	}
	if err := db.Create(&models.ModuleProcessBinding{
		ProductID:       prodA.ID,
		ModuleElementID: modA.ID,
		ArchProcessID:   ap.ID,
		BindingSource:   models.BindingSourceManual,
		CreatedBy:       adminUser.ID,
	}).Error; err != nil {
		t.Fatalf("create binding failed: %v", err)
	}

	wBadKind := doProdReq(r, http.MethodPut, fmt.Sprintf("/api/arch/profiles/%d", modA.ID), adminToken, prodA.ID, map[string]any{
		"module_kind": models.ModuleKindContractLib,
	})
	if wBadKind.Code != http.StatusConflict {
		t.Fatalf("switching bound module to CONTRACT_LIB expected 409, got %d: %s", wBadKind.Code, wBadKind.Body.String())
	}

	// 4. 分层守卫冲突：modA (layer=30) 依赖 modProvider (layer=10)，随后将 modProvider 上调至 layer=40 -> 409 ERR_LAYER_VIOLATION
	if w := doProdReq(r, http.MethodPut, fmt.Sprintf("/api/arch/profiles/%d", modA.ID), adminToken, prodA.ID, map[string]any{"layer_level": 30}); w.Code != http.StatusOK {
		t.Fatalf("set modA layer=30 failed: %d %s", w.Code, w.Body.String())
	}
	if w := doProdReq(r, http.MethodPut, fmt.Sprintf("/api/arch/profiles/%d", modProvider.ID), adminToken, prodA.ID, map[string]any{"layer_level": 10}); w.Code != http.StatusOK {
		t.Fatalf("set modProvider layer=10 failed: %d %s", w.Code, w.Body.String())
	}
	svc := models.ModuleService{
		ProductID:       prodA.ID,
		ModuleElementID: models.UintPtr(modProvider.ID),
		ServiceName:     "m54.v1.LowService",
		CreatedBy:       adminUser.ID,
	}
	if err := db.Create(&svc).Error; err != nil {
		t.Fatalf("create svc failed: %v", err)
	}
	dep := models.ModuleDependency{
		ProductID:         prodA.ID,
		ConsumerElementID: modA.ID,
		ServiceID:         &svc.ID,
		ProviderElementID: models.UintPtr(modProvider.ID),
		CreatedBy:         adminUser.ID,
	}
	if err := db.Create(&dep).Error; err != nil {
		t.Fatalf("create dep failed: %v", err)
	}

	wLayerConflict := doProdReq(r, http.MethodPut, fmt.Sprintf("/api/arch/profiles/%d", modProvider.ID), adminToken, prodA.ID, map[string]any{
		"layer_level": 40,
	})
	if wLayerConflict.Code != http.StatusConflict || !strings.Contains(wLayerConflict.Body.String(), "ERR_LAYER_VIOLATION") {
		t.Fatalf("layer inversion expected 409 ERR_LAYER_VIOLATION, got %d: %s", wLayerConflict.Code, wLayerConflict.Body.String())
	}

	// 5. 跨产品元素返回 404（在 prodA 上下文访问 prodB 的 subB）
	_ = prodB
	wCross := doProdReq(r, http.MethodPut, fmt.Sprintf("/api/arch/profiles/%d", subB.ID), adminToken, prodA.ID, map[string]any{
		"layer_level": 10,
	})
	if wCross.Code != http.StatusNotFound {
		t.Fatalf("cross-product PUT /api/arch/profiles expected 404, got %d: %s", wCross.Code, wCross.Body.String())
	}
}

// TestArchSSOT_DeprecatedWriteRoutes_Return404 验证 ADR-36 已废止的逻辑架构写接口与历史占位迁移接口一律返回 404。
func TestArchSSOT_DeprecatedWriteRoutes_Return404(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	_, adminToken := createTestUser(t, db, "m54_depr_admin", config.AdminRole)
	prod, _, _ := seedPlatformProductTree(t, db, "m54-depr", "M54废弃校验")

	cases := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/arch/subsystems", map[string]any{"code": "SUB_X", "name": "X"}},
		{http.MethodPost, "/api/arch/functional-groups", map[string]any{"subsystem_id": 1, "code": "GRP_X", "name": "X"}},
		{http.MethodPost, "/api/arch/modules", map[string]any{"group_id": 1, "code": "MOD_X", "name": "X"}},
		{http.MethodPost, "/api/admin/migrations/csg-placeholder-modules", map[string]any{}},
	}
	for _, tc := range cases {
		w := doProdReq(r, tc.method, tc.path, adminToken, prod.ID, tc.body)
		if w.Code != http.StatusNotFound {
			t.Errorf("deprecated route %s %s expected 404, got %d: %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}

// TestArchSSOT_ServiceClaim_AncestorChainOwnerRBAC 验证服务认领 POST /api/arch/services/claim 沿 architecture_elements 祖先链校验 owner_id：
// - 父级子系统负责人认领下属模块服务成功 (200)；
// - 无关普通非管理员用户认领返回 403。
func TestArchSSOT_ServiceClaim_AncestorChainOwnerRBAC(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)

	subOwner, subOwnerToken := createTestUser(t, db, "m54_sub_owner", "developer")
	stranger, strangerToken := createTestUser(t, db, "m54_stranger", "developer")

	// 构造 product -> subsystem(Owner=subOwner) -> group(Owner=nil) -> module(Owner=nil)
	prod := models.PlatformArchElement{
		Identifier: "M54_RBAC_PROD",
		NameCn:     "RBAC产品",
		NameEn:     "M54_RBAC_PROD",
		Type:       models.ArchElemTypeProduct,
	}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create prod failed: %v", err)
	}
	sub := models.PlatformArchElement{
		Identifier: "M54_RBAC_SUB",
		NameCn:     "RBAC子系统",
		NameEn:     "M54_RBAC_SUB",
		Type:       models.ArchElemTypeSubsystem,
		ParentID:   &prod.ID,
		OwnerID:    &subOwner.ID,
	}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("create sub failed: %v", err)
	}
	grp := models.PlatformArchElement{
		Identifier: "M54_RBAC_GRP",
		NameCn:     "RBAC功能组",
		NameEn:     "M54_RBAC_GRP",
		Type:       models.ArchElemTypeGroup,
		ParentID:   &sub.ID,
	}
	if err := db.Create(&grp).Error; err != nil {
		t.Fatalf("create grp failed: %v", err)
	}
	mod := models.PlatformArchElement{
		Identifier: "M54_RBAC_MOD",
		NameCn:     "RBAC无主模块",
		NameEn:     "M54_RBAC_MOD",
		Type:       models.ArchElemTypeModule,
		ParentID:   &grp.ID,
		OwnerID:    nil, // 故意不设模块级 owner，验证沿祖先链继承子系统负责人权限
	}
	if err := db.Create(&mod).Error; err != nil {
		t.Fatalf("create mod failed: %v", err)
	}

	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "M54_RBAC_PG", Name: "RBAC进程组"}
	_ = db.Create(&pgrp).Error
	ap := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "m54-rbac-proc", Name: "RBAC进程"}
	_ = db.Create(&ap).Error
	_ = db.Create(&models.ModuleProcessBinding{
		ProductID:       prod.ID,
		ModuleElementID: mod.ID,
		ArchProcessID:   ap.ID,
		BindingSource:   models.BindingSourceManual,
	}).Error
	ag := models.Agent{ProductID: prod.ID, Name: "m54-rbac-agt", Endpoint: "http://127.0.0.1:19888", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	_ = db.Create(&ag).Error
	proc := models.Process{AgentID: ag.ID, ArchProcessID: ap.ID, EffectiveListenPort: 19889}
	_ = db.Create(&proc).Error

	svc := models.ModuleService{
		ProductID:       prod.ID,
		ModuleElementID: nil,
		ServiceName:     "m54.v1.ClaimableService",
		Source:          models.ServiceSourceCSGDiscovered,
	}
	if err := db.Create(&svc).Error; err != nil {
		t.Fatalf("create unclaimed service failed: %v", err)
	}
	_ = db.Create(&models.ServicePlacement{
		ModuleServiceID: svc.ID,
		ProcessID:       proc.ID,
		Status:          models.PlacementStatusActive,
	}).Error

	claimPayload := map[string]any{
		"items": []map[string]any{
			{
				"service_id": svc.ID,
				"module_id":  mod.ID,
			},
		},
	}

	// 1. 无关非管理员调用 POST /api/arch/services/claim -> 403 Forbidden
	wForbidden := doProdReq(r, http.MethodPost, "/api/arch/services/claim", strangerToken, prod.ID, claimPayload)
	if wForbidden.Code != http.StatusForbidden {
		t.Fatalf("unrelated non-admin claim expected 403, got %d: %s", wForbidden.Code, wForbidden.Body.String())
	}

	// 基线维护范围包含相关开发者，服务认领仍排除仅有开发者身份的成员。
	if err := db.Model(&mod).Update("related_developers", fmt.Sprintf("[%d]", stranger.ID)).Error; err != nil {
		t.Fatal(err)
	}
	if w := doProdReq(r, http.MethodPost, "/api/arch/services/claim", strangerToken, prod.ID, claimPayload); w.Code != 403 {
		t.Fatalf("开发者不能凭基线权限认领服务 %d %s", w.Code, w.Body.String())
	}
	// 2. 父级子系统负责人调用 POST /api/arch/services/claim -> 200 OK
	wOK := doProdReq(r, http.MethodPost, "/api/arch/services/claim", subOwnerToken, prod.ID, claimPayload)
	if wOK.Code != http.StatusOK {
		t.Fatalf("ancestor subsystem owner claim expected 200, got %d: %s", wOK.Code, wOK.Body.String())
	}
	var claimRes topology.ClaimResult
	if err := json.Unmarshal(wOK.Body.Bytes(), &claimRes); err != nil {
		t.Fatalf("unmarshal claim result failed: %v", err)
	}
	if claimRes.ClaimedCount != 1 {
		t.Fatalf("expected ClaimedCount=1, got %+v", claimRes)
	}

	var updatedSvc models.ModuleService
	if err := db.First(&updatedSvc, svc.ID).Error; err != nil {
		t.Fatalf("reload claimed service failed: %v", err)
	}
	if updatedSvc.ModuleElementID == nil || *updatedSvc.ModuleElementID != mod.ID {
		t.Fatalf("expected service claimed by module %d, got %+v", mod.ID, updatedSvc.ModuleElementID)
	}
}

// TestArchSSOT_CompatListSubsystemsAndModules_LoadsSanitizedOwner 验证 compat 只读入口
// ListSubsystems / ListModules 能正确加载 owner（使用 users.roles 而非不存在的 users.role），并对敏感字段脱敏。
func TestArchSSOT_CompatListSubsystemsAndModules_LoadsSanitizedOwner(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	owner, token := createTestUser(t, db, "m54_compat_owner", config.AdminRole)

	prod := models.PlatformArchElement{
		Identifier: "M54_COMPAT_PROD",
		NameCn:     "兼容测试产品",
		NameEn:     "M54_COMPAT_PROD",
		Type:       models.ArchElemTypeProduct,
		OwnerID:    &owner.ID,
	}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create prod failed: %v", err)
	}
	sub := models.PlatformArchElement{
		Identifier: "M54_COMPAT_SUB",
		NameCn:     "兼容测试子系统",
		NameEn:     "M54_COMPAT_SUB",
		Type:       models.ArchElemTypeSubsystem,
		ParentID:   &prod.ID,
		OwnerID:    &owner.ID,
	}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("create sub failed: %v", err)
	}
	mod := models.PlatformArchElement{
		Identifier: "M54_COMPAT_MOD",
		NameCn:     "兼容测试模块",
		NameEn:     "M54_COMPAT_MOD",
		Type:       models.ArchElemTypeModule,
		ParentID:   &sub.ID,
		OwnerID:    &owner.ID,
	}
	if err := db.Create(&mod).Error; err != nil {
		t.Fatalf("create mod failed: %v", err)
	}

	assertOwnerSanitized := func(t *testing.T, ownerObj *models.User) {
		t.Helper()
		if ownerObj == nil {
			t.Fatalf("expected owner to be populated, got nil")
		}
		if ownerObj.ID != owner.ID || ownerObj.Username != owner.Username {
			t.Fatalf("unexpected owner identity: got %+v, want id=%d username=%s", ownerObj, owner.ID, owner.Username)
		}
		if ownerObj.Email != "" {
			t.Fatalf("expected owner email to be sanitized, got %q", ownerObj.Email)
		}
		if len(ownerObj.GetRoles()) == 0 {
			t.Fatalf("expected owner roles to be loaded, got %s", string(ownerObj.Roles))
		}
	}

	wSub := doProdReq(r, http.MethodGet, "/api/arch/subsystems", token, prod.ID, nil)
	if wSub.Code != http.StatusOK {
		t.Fatalf("GET /api/arch/subsystems failed: %d %s", wSub.Code, wSub.Body.String())
	}
	var subResp struct {
		Items []struct {
			ID    uint         `json:"id"`
			Owner *models.User `json:"owner"`
		} `json:"items"`
	}
	if err := json.Unmarshal(wSub.Body.Bytes(), &subResp); err != nil {
		t.Fatalf("unmarshal subsystems failed: %v", err)
	}
	if len(subResp.Items) != 1 {
		t.Fatalf("expected 1 subsystem, got %d", len(subResp.Items))
	}
	assertOwnerSanitized(t, subResp.Items[0].Owner)

	wMod := doProdReq(r, http.MethodGet, "/api/arch/modules", token, prod.ID, nil)
	if wMod.Code != http.StatusOK {
		t.Fatalf("GET /api/arch/modules failed: %d %s", wMod.Code, wMod.Body.String())
	}
	var modResp struct {
		Items []struct {
			ID    uint         `json:"id"`
			Owner *models.User `json:"owner"`
		} `json:"items"`
	}
	if err := json.Unmarshal(wMod.Body.Bytes(), &modResp); err != nil {
		t.Fatalf("unmarshal modules failed: %v", err)
	}
	if len(modResp.Items) != 1 {
		t.Fatalf("expected 1 module, got %d", len(modResp.Items))
	}
	assertOwnerSanitized(t, modResp.Items[0].Owner)
}
