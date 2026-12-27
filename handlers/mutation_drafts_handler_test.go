package handlers_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/dashboard"
	"code-contract/internal/server/diff"
	"code-contract/internal/server/topology"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"gorm.io/datatypes"
)

func TestDraftIsolation_SixCheckpoints_ZeroPollution(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	reg, _ := handlers.GetDecoderRegistry()

	adminUser, adminToken := createTestUser(t, db, "draft_iso_admin", config.AdminRole)

	prod := models.PlatformArchElement{Identifier: "PROD_DRAFT_ISO", NameCn: "草稿隔离产品", NameEn: "PROD_DRAFT_ISO", Type: models.ArchElemTypeProduct}
	db.Create(&prod)
	sub := models.PlatformArchElement{Identifier: "SUB_DRAFT_ISO", NameCn: "子系统", NameEn: "SUB_DRAFT_ISO", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	db.Create(&sub)
	grp := models.PlatformArchElement{Identifier: "GRP_DRAFT_ISO", NameCn: "功能组", NameEn: "GRP_DRAFT_ISO", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	db.Create(&grp)
	mod := models.PlatformArchElement{Identifier: "MOD_DRAFT_ISO", NameCn: "交易模块", NameEn: "MOD_DRAFT_ISO", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID), OwnerID: models.UintPtr(adminUser.ID)}
	db.Create(&mod)
	_, _ = models.EnsureArchProfile(db, prod.ID, mod, adminUser.ID)

	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_DRAFT_ISO", Name: "进程组"}
	db.Create(&pgrp)
	ap := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "PROC_DRAFT_ISO", Name: "标准交易进程", DefaultListenPort: 19201}
	db.Create(&ap)
	db.Create(&models.ModuleProcessBinding{
		ProductID:       prod.ID,
		ModuleElementID: mod.ID,
		ArchProcessID:   ap.ID,
		BindingSource:   models.BindingSourceManual,
	})
	db.Create(&models.ModuleService{
		ProductID:        prod.ID,
		ModuleElementID:  models.UintPtr(mod.ID),
		ServiceName:      "dophi.trade.TradeService",
		ProtoServiceName: "dophi.trade.TradeService",
	})
	db.Create(&models.ModuleService{
		ProductID:        prod.ID,
		ModuleElementID:  models.UintPtr(mod.ID),
		ServiceName:      "dophi.draftonly.DraftOnlyService",
		ProtoServiceName: "dophi.draftonly.DraftOnlyService",
	})

	op := setupMutationSchemaForProduct(t, db, reg, prod.ID)
	reqMsg := dynamicpb.NewMessage(op.ReqDesc)
	reqMsg.Set(op.ReqDesc.Fields().ByName("trade_id"), protoreflect.ValueOfString("ISO-1"))
	reqMsg.Set(op.ReqDesc.Fields().ByName("quantity"), protoreflect.ValueOfUint32(10))
	reqBytes, _ := proto.MarshalOptions{Deterministic: true}.Marshal(reqMsg)

	rspMsg := dynamicpb.NewMessage(op.RspDesc)
	rspMsg.Set(op.RspDesc.Fields().ByName("trade_id"), protoreflect.ValueOfString("ISO-1"))
	rspMsg.Set(op.RspDesc.Fields().ByName("total_amount"), protoreflect.ValueOfInt64(100))
	rspBytes, _ := proto.MarshalOptions{Deterministic: true}.Marshal(rspMsg)

	activeReqFrame := buildADR39HandlerReqFrame(t, "dophi.trade.TradeService", "PlaceOrder", reqBytes, crosrpc.ReqTypeSync, 10)
	activeRspFrame := buildADR39HandlerRspFrame(t, rspBytes, 0, 10)
	draftReqFrame := buildADR39HandlerReqFrame(t, "dophi.draftonly.DraftOnlyService", "DraftOp", reqBytes, crosrpc.ReqTypeSync, 11)

	var dispatchedItemIDs []uint64
	var mu sync.Mutex
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.URL.Path == "/agent/v1/replays/execute" && req.Method == http.MethodPost:
			var execReq agentproto.ExecuteReplayReq
			_ = json.NewDecoder(req.Body).Decode(&execReq)
			mu.Lock()
			for _, it := range execReq.IngressItems {
				dispatchedItemIDs = append(dispatchedItemIDs, it.RecordID)
			}
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ARMED"})
		case strings.HasSuffix(req.URL.Path, "/result") && req.Method == http.MethodGet:
			mu.Lock()
			idsCopy := append([]uint64{}, dispatchedItemIDs...)
			mu.Unlock()
			var items []agentproto.ReplayItemDetail
			for _, id := range idsCopy {
				items = append(items, agentproto.ReplayItemDetail{
					RecordID:     id,
					Status:       models.ReplayResultPass,
					LatencyUs:    50,
					ActualRspHex: hex.EncodeToString(activeRspFrame),
				})
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{
				Status:        models.ReplayResultPass,
				TotalRequests: len(idsCopy),
				Items:         items,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer agentSrv.Close()

	agent := models.Agent{
		ProductID: prod.ID,
		Name:      "AGENT_DRAFT_ISO",
		Endpoint:  agentSrv.URL,
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOnline,
		CreatedBy: adminUser.ID,
	}
	db.Create(&agent)
	db.Create(&models.Process{
		AgentID:             agent.ID,
		ArchProcessID:       ap.ID,
		Name:                "trade-proc",
		EffectiveListenPort: 19201,
		ProbeDesiredState:   models.ProbeDesiredStateArmed,
		ProbeStatus:         models.ProbeStatusReady,
		CreatedBy:           adminUser.ID,
	})

	// 套件 1: 1 条 ACTIVE + 1 条 DRAFT (独立服务名用于检验覆盖率隔离)
	suite1 := models.GoldenSuite{
		ProductID:     prod.ID,
		Code:          "SUITE_MIXED_ISO",
		Name:          "混合状态套件",
		ArchProcessID: ap.ID,
		Version:       "v1.0.0",
		Status:        models.GoldenSuiteStatusActive,
		ItemCount:     1,
	}
	db.Create(&suite1)

	activeItem := models.GoldenSuiteItem{
		SuiteID:          suite1.ID,
		OrderNo:          1,
		Name:             "active-case",
		OriginType:       models.GoldenItemOriginRecorded,
		ItemStatus:       models.GoldenItemStatusActive,
		VerificationMode: models.VerificationModeBaselineDiff,
		ServiceName:      "dophi.trade.TradeService",
		Operation:        "PlaceOrder",
		RawReqPacket:     activeReqFrame,
		RawRspPacket:     activeRspFrame,
		BaselineStatus:   0,
		RspSegCount:      1,
	}
	db.Create(&activeItem)

	draftItem := models.GoldenSuiteItem{
		SuiteID:          suite1.ID,
		OrderNo:          2,
		Name:             "draft-case",
		OriginType:       models.GoldenItemOriginMutated,
		ItemStatus:       models.GoldenItemStatusDraft,
		ParentItemID:     &activeItem.ID,
		VerificationMode: models.VerificationModeBaselineDiff,
		ServiceName:      "dophi.draftonly.DraftOnlyService",
		Operation:        "DraftOp",
		RawReqPacket:     draftReqFrame,
		RawRspPacket:     []byte{},
		RspSegCount:      1,
	}
	db.Create(&draftItem)

	// 1 & 2. ExecuteGoldenSuiteWithOptions + ExecuteGoldenSuiteSyncWithOptions 仅调度 ACTIVE 条目
	sched := handlers.GetGlobalReplayScheduler()
	syncTask, err := sched.ExecuteGoldenSuiteSyncWithOptions(
		context.Background(), suite1.ID, agent.ID, models.TriggerSourceCIGate, adminUser.ID, true, 5000, 5,
		diff.GoldenSuiteExecOptions{ProductID: prod.ID},
	)
	if err != nil {
		t.Fatalf("ExecuteGoldenSuiteSyncWithOptions failed: %v", err)
	}
	if syncTask.TotalRequests != 1 {
		t.Fatalf("Checkpoint 2: expected sync suite TotalRequests=1 (ACTIVE only), got %d", syncTask.TotalRequests)
	}
	mu.Lock()
	if len(dispatchedItemIDs) != 1 || dispatchedItemIDs[0] != activeItem.ID {
		mu.Unlock()
		t.Fatalf("Checkpoint 2: expected only ACTIVE item %d dispatched, got %v", activeItem.ID, dispatchedItemIDs)
	}
	dispatchedItemIDs = nil
	mu.Unlock()

	asyncTask, err := sched.ExecuteGoldenSuiteWithOptions(
		context.Background(), suite1.ID, agent.ID, models.TriggerSourceManual, adminUser.ID, true, 5000,
		diff.GoldenSuiteExecOptions{ProductID: prod.ID},
	)
	if err != nil {
		t.Fatalf("ExecuteGoldenSuiteWithOptions failed: %v", err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		var cur models.ReplayTask
		db.First(&cur, asyncTask.ID)
		if cur.LifecycleState == "COMPLETED" || cur.LifecycleState == "FAILED" {
			asyncTask = &cur
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if asyncTask.TotalRequests != 1 {
		t.Fatalf("Checkpoint 1: expected async suite TotalRequests=1 (ACTIVE only), got %d", asyncTask.TotalRequests)
	}

	// 4. dashboard/overview.go 仅计 ACTIVE 覆盖服务 (GoldenCoveredServices == 1)
	ov, err := dashboard.GetOverviewForProduct(context.Background(), db, prod.ID, nil)
	if err != nil {
		t.Fatalf("GetOverviewForProduct failed: %v", err)
	}
	if ov.RegressionDefense.GoldenCoveredServices != 1 {
		t.Fatalf("Checkpoint 4: expected GoldenCoveredServices=1 (DRAFT excluded), got %d", ov.RegressionDefense.GoldenCoveredServices)
	}

	// 5. topology/catalog.go 仅聚合 ACTIVE (DraftOnlyService 不能有 GoldenItemCount > 0)
	catResp, err := topology.ListUnifiedCatalogServices(context.Background(), db, topology.CatalogServicesQuery{
		ProductID: prod.ID,
		Page:      1,
		PageSize:  50,
	}, adminUser.ID, true)
	if err != nil {
		t.Fatalf("ListUnifiedCatalogServices failed: %v", err)
	}
	for _, item := range catResp.Items {
		if item.ServiceName == "dophi.draftonly.DraftOnlyService" && item.GoldenItemCount > 0 {
			t.Fatalf("Checkpoint 5: expected DraftOnlyService excluded from catalog golden coverage, got count=%d", item.GoldenItemCount)
		}
	}

	// 6. golden_suite_handler: service_name 过滤、draft_item_count、Delete DRAFT 不减 ItemCount
	wFilter := doAuthedJSONReq(r, http.MethodGet, "/api/golden-suites?service_name=dophi.draftonly.DraftOnlyService", adminToken, prod.ID, nil)
	if wFilter.Code != http.StatusOK {
		t.Fatalf("ListGoldenSuites failed: %d %s", wFilter.Code, wFilter.Body.String())
	}
	var listFilterResp struct {
		Total int64 `json:"total"`
	}
	_ = json.Unmarshal(wFilter.Body.Bytes(), &listFilterResp)
	if listFilterResp.Total != 0 {
		t.Fatalf("Checkpoint 6: expected service_name filter on DRAFT-only service to return 0 suites, got %d", listFilterResp.Total)
	}

	wList := doAuthedJSONReq(r, http.MethodGet, "/api/golden-suites", adminToken, prod.ID, nil)
	var listResp struct {
		Items []struct {
			ID             uint64 `json:"id"`
			ItemCount      int    `json:"item_count"`
			DraftItemCount int    `json:"draft_item_count"`
		} `json:"items"`
	}
	_ = json.Unmarshal(wList.Body.Bytes(), &listResp)
	if len(listResp.Items) != 1 || listResp.Items[0].ItemCount != 1 || listResp.Items[0].DraftItemCount != 1 {
		t.Fatalf("Checkpoint 6: expected item_count=1 & draft_item_count=1, got %+v", listResp.Items)
	}

	wGet := doAuthedJSONReq(r, http.MethodGet, fmt.Sprintf("/api/golden-suites/%d", suite1.ID), adminToken, prod.ID, nil)
	var getResp struct {
		Suite struct {
			DraftItemCount int `json:"draft_item_count"`
		} `json:"suite"`
		DraftItemCount int `json:"draft_item_count"`
	}
	_ = json.Unmarshal(wGet.Body.Bytes(), &getResp)
	if getResp.DraftItemCount != 1 || getResp.Suite.DraftItemCount != 1 {
		t.Fatalf("Checkpoint 6: GetGoldenSuite expected draft_item_count=1, got %+v (%s)", getResp, wGet.Body.String())
	}

	// 删除 DRAFT 用例，ItemCount 仍保持 1
	wDelDraft := doAuthedJSONReq(r, http.MethodDelete, fmt.Sprintf("/api/golden-suites/%d/items/%d", suite1.ID, draftItem.ID), adminToken, prod.ID, nil)
	if wDelDraft.Code != http.StatusOK {
		t.Fatalf("delete draft item failed: %d %s", wDelDraft.Code, wDelDraft.Body.String())
	}
	var reloadedSuite models.GoldenSuite
	db.First(&reloadedSuite, suite1.ID)
	if reloadedSuite.ItemCount != 1 {
		t.Fatalf("Checkpoint 6: expected ItemCount=1 after deleting DRAFT item, got %d", reloadedSuite.ItemCount)
	}

	// 3. EvaluateGate 对纯 DRAFT 套件必须返回 400 (SUITE_EMPTY)
	wRot := doAuthedJSONReq(r, http.MethodPost, "/api/admin/ci-token/rotate", adminToken, prod.ID, map[string]string{"description": "draft iso gate test"})
	if wRot.Code != http.StatusOK {
		t.Fatalf("rotate ci token failed: %d %s", wRot.Code, wRot.Body.String())
	}
	var rotResp struct {
		CIToken string `json:"ci_token"`
	}
	_ = json.Unmarshal(wRot.Body.Bytes(), &rotResp)

	draftOnlySuite := models.GoldenSuite{
		ProductID:     prod.ID,
		Code:          "SUITE_ONLY_DRAFTS",
		Name:          "纯草稿套件",
		ArchProcessID: ap.ID,
		Version:       "v1.0.0",
		Status:        models.GoldenSuiteStatusActive,
		ItemCount:     0,
	}
	db.Create(&draftOnlySuite)
	db.Create(&models.GoldenSuiteItem{
		SuiteID:          draftOnlySuite.ID,
		OrderNo:          1,
		Name:             "only-draft",
		OriginType:       models.GoldenItemOriginMutated,
		ItemStatus:       models.GoldenItemStatusDraft,
		VerificationMode: models.VerificationModeBaselineDiff,
		ServiceName:      "dophi.trade.TradeService",
		Operation:        "PlaceOrder",
		RawReqPacket:     activeReqFrame,
		RawRspPacket:     []byte{},
		RspSegCount:      1,
	})
	gateReqBody, _ := json.Marshal(handlers.GateEvaluateReq{
		GoldenSuiteID:       &draftOnlySuite.ID,
		TargetArchProcessID: ap.ID,
		EnvAgentID:          agent.ID,
	})
	gateReq := httptest.NewRequest(http.MethodPost, "/api/gates/evaluate", strings.NewReader(string(gateReqBody)))
	gateReq.Header.Set("X-Contract-CI-Token", rotResp.CIToken)
	gateReq.Header.Set("Content-Type", "application/json")
	wGate := httptest.NewRecorder()
	r.ServeHTTP(wGate, gateReq)
	if wGate.Code != http.StatusBadRequest || !strings.Contains(wGate.Body.String(), "SUITE_EMPTY") {
		t.Fatalf("Checkpoint 3: expected EvaluateGate on DRAFT-only suite to return 400 Bad Request, got %d body=%s", wGate.Code, wGate.Body.String())
	}

	var explicit models.CIGateRun
	if db.Last(&explicit).Error != nil || explicit.RejectCode != "SUITE_EMPTY" {
		t.Fatal("空套件拒绝原因未记录")
	}
	checkDefault := func(id uint64) {
		t.Helper()
		mu.Lock()
		dispatchedItemIDs = nil
		mu.Unlock()
		w := doAuthedJSONReq(r, "POST", "/api/gates/evaluate", adminToken, prod.ID, map[string]any{"target_arch_process_id": ap.ID, "env_agent_id": agent.ID})
		if id == 0 {
			if w.Code != 404 || !strings.Contains(w.Body.String(), "SUITE_NOT_FOUND") {
				t.Fatalf("无候选 %d %s", w.Code, w.Body.String())
			}
			return
		}
		var run models.CIGateRun
		if db.Last(&run).Error != nil || run.GoldenSuiteID == nil || *run.GoldenSuiteID != id || w.Code != 200 {
			t.Fatalf("应选择 #%d 得到 %d %s", id, w.Code, w.Body.String())
		}
	}
	checkDefault(suite1.ID)
	member, token := createTestUser(t, db, "member_draft", "user")
	dev, devToken := createTestUser(t, db, "dev_draft", "user")
	if err := db.Model(&mod).Update("related_developers", datatypes.JSON(fmt.Sprintf("[%d]", dev.ID))).Error; err != nil {
		t.Fatal(err)
	}
	var proc models.Process
	if err := db.Where("agent_id=?", agent.ID).First(&proc).Error; err != nil {
		t.Fatal(err)
	}
	ses := models.RecordingSession{ProductID: prod.ID, OwnerID: member.ID, Scope: "SHARED", Status: "COMPLETED", Name: "共享", SessionNo: "fresh"}
	if err := db.Create(&ses).Error; err != nil {
		t.Fatal(err)
	}
	rec := models.RpcRecord{ProductID: prod.ID, SessionID: ses.ID, CreatedAt: time.Now(), AgentID: agent.ID, ProcessID: proc.ID, SeqNo: 1, Direction: "INGRESS", ServiceName: activeItem.ServiceName, Operation: activeItem.Operation, IsReplayable: true, RawReqPacket: activeReqFrame, RawRspPacket: activeRspFrame}
	if err := db.Create(&rec).Error; err != nil {
		t.Fatal(err)
	}
	call := func(who, method, path string, body any, code int) string {
		t.Helper()
		w := doAuthedJSONReq(r, method, "/api/golden-suites"+path, who, prod.ID, body)
		if w.Code != code {
			t.Fatalf("%s %s 期望 %d 得到 %d %s", method, path, code, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	spoof := doAuthedJSONReq(r, "POST", "/api/replay-tasks", token, prod.ID, map[string]any{"name": "来源校验", "session_id": ses.ID, "source_process_id": proc.ID, "target_process_id": proc.ID, "selected_record_ids": []uint64{rec.ID}, "trigger_source": "ci_gate"})
	if spoof.Code != http.StatusForbidden || !strings.Contains(spoof.Body.String(), "TRIGGER_SOURCE_FORBIDDEN") {
		t.Fatalf("自报 CI 应拒绝 403 TRIGGER_SOURCE_FORBIDDEN，得到 %d %s", spoof.Code, spoof.Body.String())
	}
	curate := map[string]any{"session_id": ses.ID, "record_ids": []uint64{rec.ID}, "new_suite": map[string]any{"code": "B", "name": "个人用例", "arch_process_id": ap.ID}, "item_status": "ACTIVE"}
	call(token, "POST", "/curate", curate, 403)
	curate["item_status"] = "BAD"
	call(token, "POST", "/curate", curate, 400)
	delete(curate, "item_status")
	if !strings.Contains(call(token, "POST", "/curate", curate, 201), `"item_status":"DRAFT"`) {
		t.Fatal("未默认保存个人草稿")
	}
	var b models.GoldenSuite
	if db.Where("code=?", "B").First(&b).Error != nil || b.ItemCount != 0 {
		t.Fatal("草稿干扰生效计数")
	}
	checkDefault(suite1.ID)
	base := fmt.Sprintf("/%d", b.ID)
	delete(curate, "new_suite")
	curate["suite_id"] = b.ID
	call(token, "POST", "/curate", curate, 201)
	var items []models.GoldenSuiteItem
	if db.Where("suite_id=?", b.ID).Order("id").Find(&items).Error != nil || len(items) != 2 {
		t.Fatal("追加失败")
	}
	_, visitor := createTestUser(t, db, "draft_visitor", "user")
	for _, check := range []struct {
		user  string
		count int
	}{{visitor, 0}, {token, 2}, {devToken, 2}} {
		detail := call(check.user, "GET", base, nil, 200)
		var parsed struct {
			Count int                             `json:"draft_item_count"`
			Items []models.GoldenSuiteItemSummary `json:"items"`
		}
		if json.Unmarshal([]byte(detail), &parsed) != nil || parsed.Count != check.count || len(parsed.Items) != check.count {
			t.Fatalf("草稿可见性错误，期望 %d 条 %s", check.count, detail)
		}
		var list struct {
			Items []struct {
				ID    uint64 `json:"id"`
				Count int    `json:"draft_item_count"`
			} `json:"items"`
		}
		if err := json.Unmarshal([]byte(call(check.user, "GET", "", nil, 200)), &list); err != nil || len(list.Items) == 0 || list.Items[0].ID != b.ID || list.Items[0].Count != check.count {
			t.Fatalf("草稿计数不符 %v %+v", err, list)
		}
	}
	entry := fmt.Sprintf("%s/items/%d", base, items[0].ID)
	call(visitor, "DELETE", entry, nil, 403)
	rename := map[string]any{"name": "编辑"}
	call(token, "PUT", entry, rename, 200)
	debug := map[string]any{"env_agent_id": agent.ID, "item_ids": []uint64{items[0].ID}}
	call(devToken, "POST", base+"/execute-drafts", debug, 403)
	mu.Lock()
	dispatchedItemIDs = nil
	mu.Unlock()
	call(token, "POST", base+"/execute-drafts", debug, 201)
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var a models.Agent
		if db.First(&a, agent.ID).Error == nil && a.LeaseType == "" {
			break
		}
	}
	var trial models.ReplayTask
	if db.Where("golden_suite_id=?", b.ID).Last(&trial).Error != nil || trial.TriggerSource != "SINGLE_DEBUG" || trial.ResultStatus != "PASS" {
		t.Fatalf("草稿试跑 %s %s", trial.TriggerSource, trial.ResultStatus)
	}
	checkDefault(suite1.ID)
	call(token, "DELETE", fmt.Sprintf("%s/items/%d", base, items[1].ID), nil, 200)
	checkDefault(suite1.ID)
	batch := func(who, status string, code int, ids ...uint64) {
		t.Helper()
		call(who, "PATCH", base+"/items/batch-status", map[string]any{"item_ids": ids, "target_status": status}, code)
	}
	batch(token, "ACTIVE", 403, items[0].ID)
	batch(devToken, "ACTIVE", 400, items[0].ID, activeItem.ID)
	batch(devToken, "ACTIVE", 200, items[0].ID)
	checkDefault(b.ID)
	call(token, "PUT", entry, rename, 403)
	call(token, "DELETE", entry, nil, 403)
	batch(token, "DRAFT", 403, items[0].ID)
	batch(token, "DISABLED", 403, items[0].ID)
	call(devToken, "PUT", entry, rename, 200)
	batch(devToken, "DRAFT", 200, items[0].ID)
	checkDefault(suite1.ID)
	curate["item_status"] = "ACTIVE"
	call(devToken, "POST", "/curate", curate, 201)
	checkDefault(b.ID)
	var last models.GoldenSuiteItem
	if err := db.Where("suite_id=?", b.ID).Last(&last).Error; err != nil {
		t.Fatal(err)
	}
	call(devToken, "DELETE", fmt.Sprintf("%s/items/%d", base, last.ID), nil, 200)
	checkDefault(suite1.ID)
	if err := db.Model(&activeItem).Update("item_status", "DISABLED").Error; err != nil {
		t.Fatal(err)
	}
	checkDefault(0)
}

func TestMutationDraftsAPI_Generate_ExecuteSingleDebug_AndBatchStatusRBAC(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	reg, _ := handlers.GetDecoderRegistry()

	ownerUser, ownerToken := createTestUser(t, db, "draft_api_owner", "developer")
	otherUser, otherToken := createTestUser(t, db, "draft_api_other", "developer")
	_ = otherUser

	prod := models.PlatformArchElement{Identifier: "PROD_DRAFT_API", NameCn: "草稿 API 产品", NameEn: "PROD_DRAFT_API", Type: models.ArchElemTypeProduct}
	db.Create(&prod)
	sub := models.PlatformArchElement{Identifier: "SUB_DRAFT_API", NameCn: "子系统", NameEn: "SUB_DRAFT_API", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	db.Create(&sub)
	grp := models.PlatformArchElement{Identifier: "GRP_DRAFT_API", NameCn: "功能组", NameEn: "GRP_DRAFT_API", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	db.Create(&grp)
	mod := models.PlatformArchElement{Identifier: "MOD_DRAFT_API", NameCn: "归属模块", NameEn: "MOD_DRAFT_API", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID), OwnerID: models.UintPtr(ownerUser.ID)}
	db.Create(&mod)
	_, _ = models.EnsureArchProfile(db, prod.ID, mod, ownerUser.ID)

	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_DRAFT_API", Name: "进程组"}
	db.Create(&pgrp)
	ap := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "PROC_DRAFT_API", Name: "标准进程", DefaultListenPort: 19202}
	db.Create(&ap)
	db.Create(&models.ModuleProcessBinding{
		ProductID:       prod.ID,
		ModuleElementID: mod.ID,
		ArchProcessID:   ap.ID,
		BindingSource:   models.BindingSourceManual,
	})

	op := setupMutationSchemaForProduct(t, db, reg, prod.ID)
	reqMsg := dynamicpb.NewMessage(op.ReqDesc)
	reqMsg.Set(op.ReqDesc.Fields().ByName("trade_id"), protoreflect.ValueOfString("SEED-100"))
	reqMsg.Set(op.ReqDesc.Fields().ByName("quantity"), protoreflect.ValueOfUint32(5))
	reqMsg.Set(op.ReqDesc.Fields().ByName("currency"), protoreflect.ValueOfEnum(1)) // CURRENCY_CNY
	reqBytes, _ := proto.MarshalOptions{Deterministic: true}.Marshal(reqMsg)

	rspMsg := dynamicpb.NewMessage(op.RspDesc)
	rspMsg.Set(op.RspDesc.Fields().ByName("trade_id"), protoreflect.ValueOfString("SEED-100"))
	rspMsg.Set(op.RspDesc.Fields().ByName("total_amount"), protoreflect.ValueOfInt64(500))
	rspBytes, _ := proto.MarshalOptions{Deterministic: true}.Marshal(rspMsg)

	seedReqFrame := buildADR39HandlerReqFrame(t, "dophi.trade.TradeService", "PlaceOrder", reqBytes, crosrpc.ReqTypeSync, 1)
	seedRspFrame := buildADR39HandlerRspFrame(t, rspBytes, 0, 1)
	draftRspFrame := buildADR39HandlerRspFrame(t, rspBytes, 4002, 2)

	var execIDs []uint64
	var mu sync.Mutex
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.URL.Path == "/agent/v1/replays/execute" && req.Method == http.MethodPost:
			var execReq agentproto.ExecuteReplayReq
			_ = json.NewDecoder(req.Body).Decode(&execReq)
			mu.Lock()
			execIDs = nil
			for _, it := range execReq.IngressItems {
				execIDs = append(execIDs, it.RecordID)
			}
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ARMED"})
		case strings.HasSuffix(req.URL.Path, "/result") && req.Method == http.MethodGet:
			mu.Lock()
			ids := append([]uint64{}, execIDs...)
			mu.Unlock()
			var items []agentproto.ReplayItemDetail
			for _, id := range ids {
				items = append(items, agentproto.ReplayItemDetail{
					RecordID:     id,
					Status:       models.ReplayResultPass,
					LatencyUs:    33,
					ActualRspHex: hex.EncodeToString(draftRspFrame),
				})
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{
				Status:        models.ReplayResultPass,
				TotalRequests: len(ids),
				Items:         items,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer agentSrv.Close()

	agent := models.Agent{
		ProductID: prod.ID,
		Name:      "AGENT_DRAFT_API",
		Endpoint:  agentSrv.URL,
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOnline,
		CreatedBy: ownerUser.ID,
	}
	db.Create(&agent)
	db.Create(&models.Process{
		AgentID:             agent.ID,
		ArchProcessID:       ap.ID,
		Name:                "draft-proc",
		EffectiveListenPort: 19202,
		ProbeDesiredState:   models.ProbeDesiredStateArmed,
		ProbeStatus:         models.ProbeStatusReady,
		CreatedBy:           ownerUser.ID,
	})

	suite := models.GoldenSuite{
		ProductID:     prod.ID,
		Code:          "SUITE_DRAFT_API",
		Name:          "边界裂变套件",
		ArchProcessID: ap.ID,
		Version:       "v1.0.0",
		Status:        models.GoldenSuiteStatusActive,
		ItemCount:     1,
	}
	db.Create(&suite)
	seedItem := models.GoldenSuiteItem{
		SuiteID:          suite.ID,
		OrderNo:          1,
		Name:             "seed-cny",
		OriginType:       models.GoldenItemOriginRecorded,
		ItemStatus:       models.GoldenItemStatusActive,
		VerificationMode: models.VerificationModeBaselineDiff,
		ServiceName:      "dophi.trade.TradeService",
		Operation:        "PlaceOrder",
		RawReqPacket:     seedReqFrame,
		RawRspPacket:     seedRspFrame,
		BaselineStatus:   0,
		RspSegCount:      1,
		MaskRulesJSON:    datatypes.JSON(`[]`),
	}
	db.Create(&seedItem)

	// 1. POST /api/golden-suites/:id/items/:itemId/generate-drafts
	wGen := doAuthedJSONReq(
		r,
		http.MethodPost,
		fmt.Sprintf("/api/golden-suites/%d/items/%d/generate-drafts", suite.ID, seedItem.ID),
		ownerToken,
		prod.ID,
		map[string]any{"max_drafts": 10},
	)
	if wGen.Code != http.StatusCreated {
		t.Fatalf("generate-drafts failed: %d %s", wGen.Code, wGen.Body.String())
	}
	var genResp struct {
		CreatedCount int                             `json:"created_count"`
		Items        []models.GoldenSuiteItemSummary `json:"items"`
	}
	_ = json.Unmarshal(wGen.Body.Bytes(), &genResp)
	if genResp.CreatedCount < 3 || len(genResp.Items) < 3 {
		t.Fatalf("expected >= 3 boundary/enum drafts (trade_id empty, quantity 0, uncovered enums), got %d (%s)", genResp.CreatedCount, wGen.Body.String())
	}
	var refreshedSuite models.GoldenSuite
	db.First(&refreshedSuite, suite.ID)
	if refreshedSuite.ItemCount != 1 {
		t.Fatalf("generate-drafts must NOT increment suite.ItemCount, got %d", refreshedSuite.ItemCount)
	}

	var draftIDs []uint64
	for _, it := range genResp.Items {
		if it.ItemStatus != models.GoldenItemStatusDraft || it.OriginType != models.GoldenItemOriginMutated {
			t.Fatalf("expected DRAFT + MUTATED, got %+v", it)
		}
		draftIDs = append(draftIDs, it.ID)
	}

	// 2. POST /api/golden-suites/:id/execute-drafts (forced TriggerSource = SINGLE_DEBUG)
	wExec := doAuthedJSONReq(
		r,
		http.MethodPost,
		fmt.Sprintf("/api/golden-suites/%d/execute-drafts", suite.ID),
		ownerToken,
		prod.ID,
		map[string]any{
			"env_agent_id": agent.ID,
			"item_ids":     draftIDs[:2],
			"csg_strategy": "PASSTHROUGH",
			"timeout_ms":   5000,
		},
	)
	if wExec.Code != http.StatusCreated {
		t.Fatalf("execute-drafts failed: %d %s", wExec.Code, wExec.Body.String())
	}
	var execResp struct {
		Task      models.ReplayTask `json:"task"`
		ItemCount int               `json:"item_count"`
	}
	_ = json.Unmarshal(wExec.Body.Bytes(), &execResp)
	if execResp.Task.TriggerSource != models.TriggerSourceSingleDebug {
		t.Fatalf("expected forced TriggerSource=SINGLE_DEBUG, got %s", execResp.Task.TriggerSource)
	}

	// 轮询完成
	deadline := time.Now().Add(5 * time.Second)
	var finishedTask models.ReplayTask
	for time.Now().Before(deadline) {
		db.First(&finishedTask, execResp.Task.ID)
		if finishedTask.LifecycleState == "COMPLETED" || finishedTask.LifecycleState == "FAILED" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if finishedTask.LifecycleState != "COMPLETED" || finishedTask.PassedRequests != 2 {
		t.Fatalf("expected execute-drafts task COMPLETED with 2 PASSED items, got state=%s status=%s passed=%d err=%s",
			finishedTask.LifecycleState, finishedTask.ResultStatus, finishedTask.PassedRequests, finishedTask.ErrorMessage)
	}

	// 3a. PATCH batch-status -> 非负责人转正返 403 Forbidden
	wForbidden := doAuthedJSONReq(
		r,
		http.MethodPatch,
		fmt.Sprintf("/api/golden-suites/%d/items/batch-status", suite.ID),
		otherToken,
		prod.ID,
		map[string]any{
			"item_ids":             draftIDs[:2],
			"target_status":        "ACTIVE",
			"adopt_replay_task_id": finishedTask.ID,
		},
	)
	if wForbidden.Code != http.StatusForbidden {
		t.Fatalf("expected non-owner batch-status -> ACTIVE to return 403, got %d %s", wForbidden.Code, wForbidden.Body.String())
	}

	// 3b. 缺基线且未传 adopt_replay_task_id 转正返 422
	wMissingBaseline := doAuthedJSONReq(
		r,
		http.MethodPatch,
		fmt.Sprintf("/api/golden-suites/%d/items/batch-status", suite.ID),
		ownerToken,
		prod.ID,
		map[string]any{
			"item_ids":      draftIDs[:1],
			"target_status": "ACTIVE",
		},
	)
	if wMissingBaseline.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected batch-status without baseline to return 422, got %d %s", wMissingBaseline.Code, wMissingBaseline.Body.String())
	}

	// 3c. 负责人携带 adopt_replay_task_id 转正 2 条草稿 -> ACTIVE & ItemCount=3
	wPromote := doAuthedJSONReq(
		r,
		http.MethodPatch,
		fmt.Sprintf("/api/golden-suites/%d/items/batch-status", suite.ID),
		ownerToken,
		prod.ID,
		map[string]any{
			"item_ids":             draftIDs[:2],
			"target_status":        "ACTIVE",
			"adopt_replay_task_id": finishedTask.ID,
		},
	)
	if wPromote.Code != http.StatusOK {
		t.Fatalf("expected owner promote batch-status to return 200, got %d %s", wPromote.Code, wPromote.Body.String())
	}
	var promoResp struct {
		UpdatedCount   int `json:"updated_count"`
		ItemCount      int `json:"item_count"`
		DraftItemCount int `json:"draft_item_count"`
	}
	_ = json.Unmarshal(wPromote.Body.Bytes(), &promoResp)
	if promoResp.UpdatedCount != 2 || promoResp.ItemCount != 3 || promoResp.DraftItemCount != genResp.CreatedCount-2 {
		t.Fatalf("unexpected promote counts: %+v", promoResp)
	}
	var promotedItem models.GoldenSuiteItem
	db.First(&promotedItem, draftIDs[0])
	if promotedItem.ItemStatus != models.GoldenItemStatusActive || len(promotedItem.RawRspPacket) == 0 || uint64(promotedItem.BaselineStatus) != 4002 {
		t.Fatalf("expected promoted item ACTIVE with adopted baseline 4002, got status=%s len=%d baseline=%d",
			promotedItem.ItemStatus, len(promotedItem.RawRspPacket), promotedItem.BaselineStatus)
	}
}
