package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestArchBindingHTTP_NM_RBAC_IDOR_A09_And_DeprecatedRoute(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB failed: %v", err)
	}
	r, _ := setupGoldenSuiteTestServer(t, db)

	adminUser, adminToken := createTestUser(t, db, "m55_http_admin", config.AdminRole)
	subOwner, subOwnerToken := createTestUser(t, db, "m55_http_sub_owner", "developer")
	_, strangerToken := createTestUser(t, db, "m55_http_stranger", "developer")

	prodA := models.PlatformArchElement{Identifier: "M55_HTTP_PA", NameCn: "M55产品A", NameEn: "M55_HTTP_PA", Type: models.ArchElemTypeProduct, OwnerID: &adminUser.ID}
	prodB := models.PlatformArchElement{Identifier: "M55_HTTP_PB", NameCn: "M55产品B", NameEn: "M55_HTTP_PB", Type: models.ArchElemTypeProduct, OwnerID: &adminUser.ID}
	if err := db.Create(&prodA).Error; err != nil {
		t.Fatalf("create prodA: %v", err)
	}
	if err := db.Create(&prodB).Error; err != nil {
		t.Fatalf("create prodB: %v", err)
	}

	subA := models.PlatformArchElement{Identifier: "M55_HTTP_SUB", NameCn: "子系统A", NameEn: "M55_HTTP_SUB", Type: models.ArchElemTypeSubsystem, ParentID: &prodA.ID, OwnerID: &subOwner.ID}
	_ = db.Create(&subA).Error
	modCommon := models.PlatformArchElement{Identifier: "MOD_COMMON", NameCn: "公共模块", NameEn: "MOD_COMMON", Type: models.ArchElemTypeModule, ParentID: &subA.ID}
	modLib := models.PlatformArchElement{Identifier: "MOD_LIB", NameCn: "契约库", NameEn: "MOD_LIB", Type: models.ArchElemTypeModule, ParentID: &subA.ID}
	modImpl1 := models.PlatformArchElement{Identifier: "MOD_I1", NameCn: "实现1", NameEn: "MOD_I1", Type: models.ArchElemTypeModule, ParentID: &subA.ID}
	modImpl2 := models.PlatformArchElement{Identifier: "MOD_I2", NameCn: "实现2", NameEn: "MOD_I2", Type: models.ArchElemTypeModule, ParentID: &subA.ID}
	_ = db.Create(&modCommon).Error
	_ = db.Create(&modLib).Error
	_ = db.Create(&modImpl1).Error
	_ = db.Create(&modImpl2).Error
	_ = db.Create(&models.ArchProfile{
		ProductID: prodA.ID, ArchElementID: modLib.ID, ElementType: models.ArchElemTypeModule,
		ModuleKind: models.ModuleKindContractLib, Status: models.ArchProfileStatusActive,
		CachedIdentifier: modLib.Identifier, CachedName: modLib.NameCn,
	}).Error

	ap1 := models.ArchProcess{ProductID: prodA.ID, Code: "m55-http-ap1", Name: "进程1", Lifecycle: models.ArchProcLifecycleConfirmed}
	ap2 := models.ArchProcess{ProductID: prodA.ID, Code: "m55-http-ap2", Name: "进程2", Lifecycle: models.ArchProcLifecycleConfirmed}
	ap3 := models.ArchProcess{ProductID: prodA.ID, Code: "m55-http-ap3", Name: "进程3", Lifecycle: models.ArchProcLifecycleConfirmed}
	apOther := models.ArchProcess{ProductID: prodB.ID, Code: "m55-http-ap-other", Name: "跨产品进程", Lifecycle: models.ArchProcLifecycleConfirmed}
	_ = db.Create(&ap1).Error
	_ = db.Create(&ap2).Error
	_ = db.Create(&ap3).Error
	_ = db.Create(&apOther).Error

	// 1. 旧单进程绑定路由 POST /api/arch/modules/:id/process-binding 必须返回 404
	wDead := doProdReq(r, http.MethodPost, fmt.Sprintf("/api/arch/modules/%d/process-binding", modCommon.ID), adminToken, prodA.ID, map[string]any{
		"arch_process_id": ap1.ID,
	})
	if wDead.Code != http.StatusNotFound {
		t.Fatalf("废弃路由 POST /api/arch/modules/:id/process-binding 期望 404，实际 %d: %s", wDead.Code, wDead.Body.String())
	}

	// 2. 非负责人 -> 403；CONTRACT_LIB -> 400；跨产品进程 -> 403
	if w := doProdReq(r, http.MethodPost, "/api/arch/bindings", strangerToken, prodA.ID, map[string]any{
		"module_element_id": modCommon.ID, "arch_process_id": ap1.ID,
	}); w.Code != http.StatusForbidden {
		t.Fatalf("非负责人绑定期望 403，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := doProdReq(r, http.MethodPost, "/api/arch/bindings", adminToken, prodA.ID, map[string]any{
		"module_element_id": modLib.ID, "arch_process_id": ap1.ID,
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("CONTRACT_LIB 绑定期望 400，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := doProdReq(r, http.MethodPost, "/api/arch/bindings", adminToken, prodA.ID, map[string]any{
		"module_element_id": modCommon.ID, "arch_process_id": apOther.ID,
	}); w.Code != http.StatusForbidden {
		t.Fatalf("跨产品绑定期望 403，实际 %d: %s", w.Code, w.Body.String())
	}

	// 3. 祖先子系统负责人新增绑定 -> 201；幂等重试 -> 200
	wCreate := doProdReq(r, http.MethodPost, "/api/arch/bindings", subOwnerToken, prodA.ID, map[string]any{
		"module_element_id": modCommon.ID, "arch_process_id": ap1.ID,
	})
	if wCreate.Code != http.StatusCreated {
		t.Fatalf("首次创建 N:M 绑定期望 201，实际 %d: %s", wCreate.Code, wCreate.Body.String())
	}
	var createResp topology.CreateBindingResult
	_ = json.Unmarshal(wCreate.Body.Bytes(), &createResp)
	if !createResp.Created || createResp.Binding.ArchProcessID != ap1.ID {
		t.Fatalf("创建响应异常: %+v", createResp)
	}

	wDup := doProdReq(r, http.MethodPost, "/api/arch/bindings", subOwnerToken, prodA.ID, map[string]any{
		"module_element_id": modCommon.ID, "arch_process_id": ap1.ID,
	})
	if wDup.Code != http.StatusOK {
		t.Fatalf("重复绑定幂等期望 200，实际 %d: %s", wDup.Code, wDup.Body.String())
	}

	// 4. POST /api/arch/bindings/batch + GET /api/arch/bindings
	wBatch := doProdReq(r, http.MethodPost, "/api/arch/bindings/batch", subOwnerToken, prodA.ID, map[string]any{
		"items": []map[string]any{
			{"module_element_id": modCommon.ID, "arch_process_id": ap1.ID},
			{"module_element_id": modCommon.ID, "arch_process_id": ap2.ID, "binding_source": models.BindingSourceArtifactMatch, "confidence": models.BindingConfidenceHigh},
			{"module_element_id": modCommon.ID, "arch_process_id": ap3.ID},
		},
	})
	if wBatch.Code != http.StatusOK {
		t.Fatalf("批量绑定期望 200，实际 %d: %s", wBatch.Code, wBatch.Body.String())
	}
	var batchResp topology.BatchCreateBindingsResult
	_ = json.Unmarshal(wBatch.Body.Bytes(), &batchResp)
	if batchResp.CreatedCount != 2 || batchResp.SkippedCount != 1 {
		t.Fatalf("批量统计期望 created=2, skipped=1，实际 %+v", batchResp)
	}

	wList := doProdReq(r, http.MethodGet, fmt.Sprintf("/api/arch/bindings?module_element_id=%d", modCommon.ID), strangerToken, prodA.ID, nil)
	if wList.Code != http.StatusOK {
		t.Fatalf("查询绑定列表期望 200，实际 %d: %s", wList.Code, wList.Body.String())
	}
	var listResp struct {
		Items []topology.BindingDTO `json:"items"`
	}
	_ = json.Unmarshal(wList.Body.Bytes(), &listResp)
	if len(listResp.Items) != 3 {
		t.Fatalf("期望 modCommon 有 3 条绑定，实际 %d", len(listResp.Items))
	}

	// 5. ADR-16 A-09 同进程冲突 -> 409 Conflict
	sc := models.ServiceContract{ProductID: prodA.ID, ServiceName: "m55.http.Conflict", DefinerElementID: modLib.ID, ProvideMode: models.ContractProvideModeMultiImpl}
	_ = db.Create(&sc).Error
	_ = db.Create(&models.ModuleService{ProductID: prodA.ID, ModuleElementID: models.UintPtr(modImpl1.ID), ContractID: &sc.ID, ImplKey: "i1", ServiceName: "m55.http.Conflict", Source: models.ServiceSourceManual}).Error
	_ = db.Create(&models.ModuleService{ProductID: prodA.ID, ModuleElementID: models.UintPtr(modImpl2.ID), ContractID: &sc.ID, ImplKey: "i2", ServiceName: "m55.http.Conflict", Source: models.ServiceSourceManual}).Error
	_ = db.Create(&models.ModuleProcessBinding{ProductID: prodA.ID, ModuleElementID: modImpl1.ID, ArchProcessID: ap1.ID, BindingSource: models.BindingSourceManual}).Error

	if wConf := doProdReq(r, http.MethodPost, "/api/arch/bindings", adminToken, prodA.ID, map[string]any{
		"module_element_id": modImpl2.ID, "arch_process_id": ap1.ID,
	}); wConf.Code != http.StatusConflict {
		t.Fatalf("违反 A-09 互斥期望 409，实际 %d: %s", wConf.Code, wConf.Body.String())
	}

	// 6. DELETE /api/arch/bindings/:id 跨产品 IDOR -> 404；非负责人 -> 403；负责人 -> 200
	if w := doProdReq(r, http.MethodDelete, fmt.Sprintf("/api/arch/bindings/%d", createResp.Binding.ID), adminToken, prodB.ID, nil); w.Code != http.StatusNotFound {
		t.Fatalf("跨产品删除绑定期望 404，实际 %d", w.Code)
	}
	if w := doProdReq(r, http.MethodDelete, fmt.Sprintf("/api/arch/bindings/%d", createResp.Binding.ID), strangerToken, prodA.ID, nil); w.Code != http.StatusForbidden {
		t.Fatalf("非负责人删除绑定期望 403，实际 %d", w.Code)
	}
	if w := doProdReq(r, http.MethodDelete, fmt.Sprintf("/api/arch/bindings/%d", createResp.Binding.ID), subOwnerToken, prodA.ID, nil); w.Code != http.StatusOK {
		t.Fatalf("负责人删除绑定期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
}

func TestClaimServicesHTTP_AutoBindProcess_And_TopologyGroupMode(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB failed: %v", err)
	}
	r, _ := setupGoldenSuiteTestServer(t, db)
	_, adminToken := createTestUser(t, db, "m55_topo_admin", config.AdminRole)

	prod := models.PlatformArchElement{Identifier: "M55_CLAIM_PROD", NameCn: "M55认领拓扑产品", NameEn: "M55_CLAIM_PROD", Type: models.ArchElemTypeProduct}
	_ = db.Create(&prod).Error
	sub := models.PlatformArchElement{Identifier: "M55_CLAIM_SUB", NameCn: "支付子系统", NameEn: "M55_CLAIM_SUB", Type: models.ArchElemTypeSubsystem, ParentID: &prod.ID}
	_ = db.Create(&sub).Error
	mod := models.PlatformArchElement{Identifier: "M55_CLAIM_MOD", NameCn: "公共风控", NameEn: "M55_CLAIM_MOD", Type: models.ArchElemTypeModule, ParentID: &sub.ID}
	_ = db.Create(&mod).Error

	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "M55_PG", Name: "显式进程组"}
	_ = db.Create(&pgrp).Error
	ap1 := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "claim-ap1", Name: "PayNode1", Lifecycle: models.ArchProcLifecycleConfirmed}
	ap2 := models.ArchProcess{ProductID: prod.ID, GroupID: nil, Code: "claim-ap2", Name: "PayNode2", Lifecycle: models.ArchProcLifecycleConfirmed}
	_ = db.Create(&ap1).Error
	_ = db.Create(&ap2).Error

	ag := models.Agent{ProductID: prod.ID, Name: "m55-claim-ag", Endpoint: "10.80.0.1:8090", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	_ = db.Create(&ag).Error
	p1 := models.Process{AgentID: ag.ID, ArchProcessID: ap1.ID, EffectiveListenPort: 24001, ExtraDownstreams: datatypes.JSON("[]"), EnrollSource: models.EnrollSourceDiscovery}
	p2 := models.Process{AgentID: ag.ID, ArchProcessID: ap2.ID, EffectiveListenPort: 24002, ExtraDownstreams: datatypes.JSON("[]"), EnrollSource: models.EnrollSourceDiscovery}
	_ = db.Create(&p1).Error
	_ = db.Create(&p2).Error

	svc := models.ModuleService{ProductID: prod.ID, ModuleElementID: nil, ServiceName: "m55.http.RiskEval", Source: models.ServiceSourceCSGDiscovered}
	_ = db.Create(&svc).Error
	_ = db.Create(&models.ServicePlacement{ModuleServiceID: svc.ID, ProcessID: p1.ID, Status: models.PlacementStatusActive}).Error
	_ = db.Create(&models.ServicePlacement{ModuleServiceID: svc.ID, ProcessID: p2.ID, Status: models.PlacementStatusActive}).Error

	// 1. auto_bind_process=false -> 422 CLAIM_PLACEMENT_MISMATCH
	w422 := doProdReq(r, http.MethodPost, "/api/arch/services/claim", adminToken, prod.ID, map[string]any{
		"auto_bind_process": false,
		"items":             []map[string]any{{"service_id": svc.ID, "module_id": mod.ID}},
	})
	if w422.Code != http.StatusUnprocessableEntity {
		t.Fatalf("auto_bind_process=false 期望 422，实际 %d: %s", w422.Code, w422.Body.String())
	}
	var mismatch topology.ClaimPlacementMismatchError
	_ = json.Unmarshal(w422.Body.Bytes(), &mismatch)
	if len(mismatch.MissingArchProcessIDs) != 2 {
		t.Fatalf("期望 2 个 missing_arch_process_ids，实际 %+v", mismatch)
	}

	// 2. auto_bind_process=true -> 200 且自动写入 2 条绑定
	w200 := doProdReq(r, http.MethodPost, "/api/arch/services/claim", adminToken, prod.ID, map[string]any{
		"auto_bind_process": true,
		"items":             []map[string]any{{"service_id": svc.ID, "module_id": mod.ID}},
	})
	if w200.Code != http.StatusOK {
		t.Fatalf("auto_bind_process=true 期望 200，实际 %d: %s", w200.Code, w200.Body.String())
	}

	// 3. GET /api/arch/topology/graph?view=PHYSICAL (默认 SUBSYSTEM / PROCESS_GROUP / INVALID)
	wTopoSub := doProdReq(r, http.MethodGet, "/api/arch/topology/graph?view=PHYSICAL", adminToken, prod.ID, nil)
	if wTopoSub.Code != http.StatusOK {
		t.Fatalf("GET topology SUBSYSTEM 期望 200，实际 %d: %s", wTopoSub.Code, wTopoSub.Body.String())
	}
	var dtoSub topology.TopologyGraphDTO
	_ = json.Unmarshal(wTopoSub.Body.Bytes(), &dtoSub)
	if dtoSub.GroupMode != topology.TopologyPhysicalGroupModeSubsystem {
		t.Fatalf("默认 group_mode 期望 SUBSYSTEM，实际 %q", dtoSub.GroupMode)
	}
	var sawSubContainer bool
	for _, n := range dtoSub.Nodes {
		if n.ID == fmt.Sprintf("pgrp_sub_%d", sub.ID) {
			sawSubContainer = true
		}
	}
	if !sawSubContainer {
		t.Fatalf("物理默认 SUBSYSTEM 模式应生成容器 pgrp_sub_%d", sub.ID)
	}

	wTopoPG := doProdReq(r, http.MethodGet, "/api/arch/topology/graph?view=PHYSICAL&group_mode=PROCESS_GROUP", adminToken, prod.ID, nil)
	if wTopoPG.Code != http.StatusOK {
		t.Fatalf("GET topology PROCESS_GROUP 期望 200，实际 %d: %s", wTopoPG.Code, wTopoPG.Body.String())
	}
	var dtoPG topology.TopologyGraphDTO
	_ = json.Unmarshal(wTopoPG.Body.Bytes(), &dtoPG)
	if dtoPG.GroupMode != topology.TopologyPhysicalGroupModeProcessGroup {
		t.Fatalf("显式 group_mode 期望 PROCESS_GROUP，实际 %q", dtoPG.GroupMode)
	}
	var ap2Parent string
	for _, n := range dtoPG.Nodes {
		if n.ID == fmt.Sprintf("proc_%d", ap2.ID) {
			ap2Parent = n.ParentID
		}
	}
	if ap2Parent != "pgrp_ungrouped" {
		t.Fatalf("ap2 GroupID=nil 在 PROCESS_GROUP 模式期望归入 pgrp_ungrouped，实际 %s", ap2Parent)
	}

	if wBad := doProdReq(r, http.MethodGet, "/api/arch/topology/graph?view=PHYSICAL&group_mode=INVALID", adminToken, prod.ID, nil); wBad.Code != http.StatusBadRequest {
		t.Fatalf("非法 group_mode 期望 400，实际 %d", wBad.Code)
	}
}

func TestArchProcessHTTP_NullableGroupID_CreateUpdateListAndTree(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB failed: %v", err)
	}
	r, _ := setupGoldenSuiteTestServer(t, db)
	_, adminToken := createTestUser(t, db, "m55_proc_admin", config.AdminRole)

	prod := models.PlatformArchElement{Identifier: "M55_PROC_PROD", NameCn: "M55进程产品", NameEn: "M55_PROC_PROD", Type: models.ArchElemTypeProduct}
	_ = db.Create(&prod).Error
	grp := models.ArchProcessGroup{ProductID: prod.ID, Code: "M55_PROC_GRP", Name: "常规组"}
	_ = db.Create(&grp).Error

	// 1. POST /api/arch/processes 省略 group_id -> 创建无分组标准进程 (GroupID == nil)
	wCreateNull := doProdReq(r, http.MethodPost, "/api/arch/processes", adminToken, prod.ID, map[string]any{
		"code":                "m55-no-grp",
		"name":                "无分组进程",
		"default_listen_port": 25001,
	})
	if wCreateNull.Code != http.StatusCreated {
		t.Fatalf("创建无分组标准进程期望 201，实际 %d: %s", wCreateNull.Code, wCreateNull.Body.String())
	}
	var nullResp models.ArchProcess
	_ = json.Unmarshal(wCreateNull.Body.Bytes(), &nullResp)
	if nullResp.GroupID != nil || nullResp.ID == 0 {
		t.Fatalf("省略 group_id 创建期望 GroupID=nil 且 ID>0，实际: %+v", nullResp)
	}

	// 2. 带 group_id 创建后通过 PUT group_id=0 清空分组
	wCreateGrouped := doProdReq(r, http.MethodPost, "/api/arch/processes", adminToken, prod.ID, map[string]any{
		"group_id":            grp.ID,
		"code":                "m55-with-grp",
		"name":                "带组进程",
		"default_listen_port": 25002,
	})
	if wCreateGrouped.Code != http.StatusCreated {
		t.Fatalf("创建带组标准进程期望 201，实际 %d: %s", wCreateGrouped.Code, wCreateGrouped.Body.String())
	}
	var grpResp models.ArchProcess
	_ = json.Unmarshal(wCreateGrouped.Body.Bytes(), &grpResp)
	wClear := doProdReq(r, http.MethodPut, fmt.Sprintf("/api/arch/processes/%d", grpResp.ID), adminToken, prod.ID, map[string]any{
		"group_id": 0,
	})
	if wClear.Code != http.StatusOK {
		t.Fatalf("PUT 清空 group_id=0 期望 200，实际 %d: %s", wClear.Code, wClear.Body.String())
	}
	var reloaded models.ArchProcess
	_ = db.First(&reloaded, grpResp.ID).Error
	if reloaded.GroupID != nil {
		t.Fatalf("PUT group_id=0 后库内期望 GroupID=nil，实际: %v", *reloaded.GroupID)
	}

	// 3. GET /api/arch/processes?ungrouped=true 与 GET /api/arch/processes/tree 验证未分组输出
	wListUngrp := doProdReq(r, http.MethodGet, "/api/arch/processes?ungrouped=true", adminToken, prod.ID, nil)
	if wListUngrp.Code != http.StatusOK {
		t.Fatalf("查询未分组进程期望 200，实际 %d: %s", wListUngrp.Code, wListUngrp.Body.String())
	}
	var listResp struct {
		Items []models.ArchProcess `json:"items"`
	}
	_ = json.Unmarshal(wListUngrp.Body.Bytes(), &listResp)
	if len(listResp.Items) != 2 {
		t.Fatalf("期望 2 个未分组进程，实际 %d", len(listResp.Items))
	}

	wTree := doProdReq(r, http.MethodGet, "/api/arch/processes/tree", adminToken, prod.ID, nil)
	if wTree.Code != http.StatusOK {
		t.Fatalf("查询进程树期望 200，实际 %d: %s", wTree.Code, wTree.Body.String())
	}
	var treeResp struct {
		Tree               []map[string]any     `json:"tree"`
		UngroupedProcesses []models.ArchProcess `json:"ungrouped_processes"`
	}
	_ = json.Unmarshal(wTree.Body.Bytes(), &treeResp)
	if len(treeResp.UngroupedProcesses) != 2 {
		t.Fatalf("tree.ungrouped_processes 期望 2 项，实际 %d", len(treeResp.UngroupedProcesses))
	}
}
