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
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"gorm.io/datatypes"
)

// TestSC40_RecordedRpcMutationToDraftPromotionEndToEnd 端到端贯通 SC-40（ADR-39 Phase 1~3 全链路）
func TestSC40_RecordedRpcMutationToDraftPromotionEndToEnd(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	reg, _ := handlers.GetDecoderRegistry()

	ownerUser, ownerToken := createTestUser(t, db, "sc40_owner", "developer")
	otherUser, otherToken := createTestUser(t, db, "sc40_other", "developer")
	adminUser, adminToken := createTestUser(t, db, "sc40_admin", config.AdminRole)
	_ = otherUser
	_ = adminUser

	// 1. 构建产品-子系统-模块-架构进程拓扑
	prod := models.PlatformArchElement{Identifier: "PROD_SC40", NameCn: "SC40产品", NameEn: "PROD_SC40", Type: models.ArchElemTypeProduct}
	db.Create(&prod)
	sub := models.PlatformArchElement{Identifier: "SUB_SC40", NameCn: "子系统", NameEn: "SUB_SC40", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	db.Create(&sub)
	grp := models.PlatformArchElement{Identifier: "GRP_SC40", NameCn: "功能组", NameEn: "GRP_SC40", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	db.Create(&grp)
	mod := models.PlatformArchElement{Identifier: "MOD_SC40", NameCn: "交易模块", NameEn: "MOD_SC40", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID), OwnerID: models.UintPtr(ownerUser.ID)}
	db.Create(&mod)
	_, _ = models.EnsureArchProfile(db, prod.ID, mod, ownerUser.ID)

	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_SC40", Name: "进程组"}
	db.Create(&pgrp)
	ap := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "PROC_SC40", Name: "交易进程", DefaultListenPort: 19401}
	db.Create(&ap)
	db.Create(&models.ModuleProcessBinding{ProductID: prod.ID, ModuleElementID: mod.ID, ArchProcessID: ap.ID, BindingSource: models.BindingSourceManual})
	db.Create(&models.ModuleService{
		ProductID:        prod.ID,
		ModuleElementID:  models.UintPtr(mod.ID),
		ServiceName:      "dophi.trade.TradeService",
		ProtoServiceName: "dophi.trade.TradeService",
	})

	op := setupMutationSchemaForProduct(t, db, reg, prod.ID)
	reqMsg := dynamicpb.NewMessage(op.ReqDesc)
	reqMsg.Set(op.ReqDesc.Fields().ByName("trade_id"), protoreflect.ValueOfString("SC40-SEED"))
	reqMsg.Set(op.ReqDesc.Fields().ByName("quantity"), protoreflect.ValueOfUint32(10))
	reqMsg.Set(op.ReqDesc.Fields().ByName("currency"), protoreflect.ValueOfEnum(1))
	seedReqPl, _ := proto.MarshalOptions{Deterministic: true}.Marshal(reqMsg)

	rspMsg := dynamicpb.NewMessage(op.RspDesc)
	rspMsg.Set(op.RspDesc.Fields().ByName("trade_id"), protoreflect.ValueOfString("SC40-MUT"))
	rspMsg.Set(op.RspDesc.Fields().ByName("total_amount"), protoreflect.ValueOfInt64(9900))
	mutRspPl, _ := proto.MarshalOptions{Deterministic: true}.Marshal(rspMsg)

	seedRawReq := buildADR39HandlerReqFrame(t, "dophi.trade.TradeService", "PlaceOrder", seedReqPl, crosrpc.ReqTypeSync, 100)
	seedRawRsp := buildADR39HandlerRspFrame(t, mutRspPl, 0, 100)
	mutRawRsp := buildADR39HandlerRspFrame(t, mutRspPl, 4001, 100)

	// 2. Mock Agent 支持 mutate-debug、套件回归、批量草稿试跑
	var lastDispatched []uint64
	var mu sync.Mutex
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/agent/v1/replays/execute":
			var execReq agentproto.ExecuteReplayReq
			_ = json.NewDecoder(req.Body).Decode(&execReq)
			mu.Lock()
			lastDispatched = nil
			for _, it := range execReq.IngressItems {
				lastDispatched = append(lastDispatched, it.RecordID)
			}
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ARMED"})
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/result"):
			mu.Lock()
			ids := append([]uint64{}, lastDispatched...)
			mu.Unlock()
			var items []agentproto.ReplayItemDetail
			for _, id := range ids {
				items = append(items, agentproto.ReplayItemDetail{
					RecordID:     id,
					Status:       models.ReplayResultPass,
					LatencyUs:    120,
					ActualRspHex: hex.EncodeToString(mutRawRsp),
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

	agent := models.Agent{ProductID: prod.ID, Name: "AGENT_SC40", Endpoint: agentSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline, CreatedBy: ownerUser.ID}
	db.Create(&agent)
	proc := models.Process{AgentID: agent.ID, ArchProcessID: ap.ID, Name: "sc40-proc", EffectiveListenPort: 19401, ProbeDesiredState: models.ProbeDesiredStateArmed, ProbeStatus: models.ProbeStatusReady, CreatedBy: ownerUser.ID}
	db.Create(&proc)

	sess := models.RecordingSession{
		ProductID: prod.ID, SessionNo: "SESS_SC40", Name: "SC40录包", Scope: models.ScopeShared, OwnerID: ownerUser.ID,
		Status: models.SessionStatusCompleted, TargetProcessIDs: datatypes.JSON([]byte("[]")), LeasedAgentIDs: datatypes.JSON([]byte("[]")), ProcessSnapshots: datatypes.JSON([]byte("[]")),
	}
	db.Create(&sess)

	rec := models.RpcRecord{
		ProductID: prod.ID, SessionID: sess.ID, ProcessID: proc.ID, SNO: 100,
		ServiceName: "dophi.trade.TradeService", Operation: "PlaceOrder", Direction: models.RpcDirIngress,
		ExchangeType: models.ExchangeUnary, IsReplayable: true, IsTruncated: false,
		RawReqPacket: append([]byte{}, seedRawReq...), RawRspPacket: append([]byte{}, seedRawRsp...), ReqCapturedAtNs: 1000,
	}
	db.Create(&rec)

	// Step A: 入口 A 上下文 + Preview (先非法后合法)
	wCtxA := doAuthedJSONReq(r, http.MethodGet, fmt.Sprintf("/api/rpc-records/%d/mutation-context", rec.ID), ownerToken, prod.ID, nil)
	if wCtxA.Code != http.StatusOK {
		t.Fatalf("Entry A context failed: %d %s", wCtxA.Code, wCtxA.Body.String())
	}

	wBadPrev := doAuthedJSONReq(r, http.MethodPost, "/api/mutation-workbench/preview", ownerToken, prod.ID, map[string]any{
		"source_type": "RECORD",
		"source_id":   rec.ID,
		"req_payload_json": map[string]any{
			"trade_id":      "BAD",
			"unknown_field": 123,
		},
	})
	if wBadPrev.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected preview unknown field to return 422, got %d %s", wBadPrev.Code, wBadPrev.Body.String())
	}

	wPrev := doAuthedJSONReq(r, http.MethodPost, "/api/mutation-workbench/preview", ownerToken, prod.ID, map[string]any{
		"source_type": "RECORD",
		"source_id":   rec.ID,
		"req_payload_json": map[string]any{
			"trade_id": "SC40-MUT",
			"quantity": 99,
			"currency": "CURRENCY_CNY",
		},
	})
	if wPrev.Code != http.StatusOK {
		t.Fatalf("preview valid failed: %d %s", wPrev.Code, wPrev.Body.String())
	}

	// Step B: 未试跑保存 BASELINE_DIFF ACTIVE 被拒 (422) -> mutate-debug PASS -> 非负责人 403 -> 负责人保存 201
	wNoTrial := doAuthedJSONReq(r, http.MethodPost, "/api/golden-suites/mutate", ownerToken, prod.ID, map[string]any{
		"new_suite":   map[string]any{"code": "SC40_SUITE", "name": "SC40套件", "arch_process_id": ap.ID},
		"source_type": "RECORD", "source_id": rec.ID, "name": "sc40-base-mut",
		"item_status": "ACTIVE", "verification_mode": "BASELINE_DIFF",
		"req_payload_json": map[string]any{"trade_id": "SC40-MUT", "quantity": 99, "currency": "CURRENCY_CNY"},
	})
	if wNoTrial.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected save ACTIVE BASELINE_DIFF without trial -> 422, got %d", wNoTrial.Code)
	}

	wDbg := doAuthedJSONReq(r, http.MethodPost, "/api/replay-tasks/mutate-debug", ownerToken, prod.ID, map[string]any{
		"source_type": "RECORD", "source_id": rec.ID, "target_process_id": proc.ID, "csg_strategy": "PASSTHROUGH",
		"req_payload_json": map[string]any{"trade_id": "SC40-MUT", "quantity": 99, "currency": "CURRENCY_CNY"},
	})
	if wDbg.Code != http.StatusCreated {
		t.Fatalf("mutate-debug failed: %d %s", wDbg.Code, wDbg.Body.String())
	}
	var dbgResp struct {
		Task models.ReplayTask `json:"task"`
	}
	_ = json.Unmarshal(wDbg.Body.Bytes(), &dbgResp)

	var dbgItem models.ReplayItem
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var cur models.ReplayTask
		db.First(&cur, dbgResp.Task.ID)
		if cur.LifecycleState == "COMPLETED" {
			db.Where("task_id = ?", cur.ID).First(&dbgItem)
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if dbgItem.ResultStatus != models.ReplayResultPass {
		t.Fatalf("expected mutate-debug PASS, got %+v", dbgItem)
	}

	// 非负责人保存 ACTIVE 返 403
	wOtherSave := doAuthedJSONReq(r, http.MethodPost, "/api/golden-suites/mutate", otherToken, prod.ID, map[string]any{
		"new_suite":   map[string]any{"code": "SC40_SUITE", "name": "SC40套件", "arch_process_id": ap.ID},
		"source_type": "RECORD", "source_id": rec.ID, "name": "sc40-base-mut",
		"item_status": "ACTIVE", "verification_mode": "BASELINE_DIFF",
		"adopted_replay_item_id": dbgItem.ID,
		"req_payload_json":       map[string]any{"trade_id": "SC40-MUT", "quantity": 99, "currency": "CURRENCY_CNY"},
	})
	if wOtherSave.Code != http.StatusForbidden {
		t.Fatalf("expected non-owner ACTIVE save -> 403, got %d %s", wOtherSave.Code, wOtherSave.Body.String())
	}

	wOwnerSave := doAuthedJSONReq(r, http.MethodPost, "/api/golden-suites/mutate", ownerToken, prod.ID, map[string]any{
		"new_suite":   map[string]any{"code": "SC40_SUITE", "name": "SC40套件", "arch_process_id": ap.ID},
		"source_type": "RECORD", "source_id": rec.ID, "name": "sc40-base-mut",
		"item_status": "ACTIVE", "verification_mode": "BASELINE_DIFF",
		"adopted_replay_item_id": dbgItem.ID,
		"req_payload_json":       map[string]any{"trade_id": "SC40-MUT", "quantity": 99, "currency": "CURRENCY_CNY"},
	})
	if wOwnerSave.Code != http.StatusCreated {
		t.Fatalf("owner save failed: %d %s", wOwnerSave.Code, wOwnerSave.Body.String())
	}
	var savedBaseResp struct {
		Suite models.GoldenSuite            `json:"suite"`
		Item  models.GoldenSuiteItemSummary `json:"item"`
	}
	_ = json.Unmarshal(wOwnerSave.Body.Bytes(), &savedBaseResp)

	// 验证原 RpcRecord 观测账本字节丝毫不改
	var reloadedRec models.RpcRecord
	db.First(&reloadedRec, rec.ID)
	if hex.EncodeToString(reloadedRec.RawReqPacket) != hex.EncodeToString(seedRawReq) {
		t.Fatalf("original RpcRecord RawReqPacket mutated!")
	}

	// Step C: 入口 B 保存 ASSERTION_ONLY + Synthesized Mock -> RediffTask 断言重算
	wAssertSave := doAuthedJSONReq(r, http.MethodPost, "/api/golden-suites/mutate", ownerToken, prod.ID, map[string]any{
		"suite_id":    savedBaseResp.Suite.ID,
		"source_type": "SUITE_ITEM", "source_id": savedBaseResp.Item.ID,
		"name": "sc40-assertion-item", "item_status": "ACTIVE",
		"verification_mode": "ASSERTION_ONLY",
		"assertion_rules_json": []map[string]any{
			{"target": "STATUS_CODE", "operator": "EQ", "expected": 4001},
			{"target": "RSP_FIELD", "path": "trade_id", "operator": "CONTAINS", "expected": "SC40"},
		},
		"scoped_mock_mutations": []map[string]any{{
			"action": "ADD", "service_name": "dophi.trade.TradeService", "operation": "PlaceOrder",
			"dst_tag": "synth-down", "status_code": 0,
			"req_payload_json": map[string]any{"trade_id": "SC40-MUT"},
			"rsp_payload_json": map[string]any{"trade_id": "SC40-MUT", "total_amount": 9900},
		}},
		"strict_mock_match": true,
		"req_payload_json":  map[string]any{"trade_id": "SC40-MUT", "quantity": 0, "currency": "CURRENCY_USD"},
	})
	if wAssertSave.Code != http.StatusCreated {
		t.Fatalf("ASSERTION_ONLY + ADD mock save failed: %d %s", wAssertSave.Code, wAssertSave.Body.String())
	}

	sched := handlers.GetGlobalReplayScheduler()
	suiteTask, err := sched.ExecuteGoldenSuiteSyncWithOptions(
		context.Background(), savedBaseResp.Suite.ID, agent.ID, models.TriggerSourceManual, adminUser.ID, true, 5000, 5,
		diff.GoldenSuiteExecOptions{ProductID: prod.ID},
	)
	if err != nil || suiteTask.ResultStatus != models.ReplayResultPass || suiteTask.TotalRequests != 2 {
		t.Fatalf("expected 2 ACTIVE items suite regression PASS, err=%v task=%+v", err, suiteTask)
	}

	wRediff := doAuthedJSONReq(r, http.MethodPost, fmt.Sprintf("/api/replay-tasks/%d/rediff", suiteTask.ID), adminToken, prod.ID, map[string]any{
		"extra_ignore_paths": []string{"rsp.total_amount"},
	})
	if wRediff.Code != http.StatusOK {
		t.Fatalf("RediffTask failed: %d %s", wRediff.Code, wRediff.Body.String())
	}

	// Step D: generate-drafts -> DRAFT 隔离验证 -> execute-drafts (SINGLE_DEBUG) -> batch-status 转正
	wGen := doAuthedJSONReq(r, http.MethodPost, fmt.Sprintf("/api/golden-suites/%d/items/%d/generate-drafts", savedBaseResp.Suite.ID, savedBaseResp.Item.ID), ownerToken, prod.ID, map[string]any{"max_drafts": 6})
	if wGen.Code != http.StatusCreated {
		t.Fatalf("generate-drafts failed: %d %s", wGen.Code, wGen.Body.String())
	}
	var genResp struct {
		CreatedCount int                             `json:"created_count"`
		Items        []models.GoldenSuiteItemSummary `json:"items"`
	}
	_ = json.Unmarshal(wGen.Body.Bytes(), &genResp)
	if genResp.CreatedCount == 0 {
		t.Fatalf("expected generated drafts > 0")
	}

	ov, err := dashboard.GetOverviewForProduct(context.Background(), db, prod.ID, nil)
	if err != nil || ov.RegressionDefense.GoldenCoveredServices != 1 {
		t.Fatalf("dashboard overview polluted or errored: %v %+v", err, ov)
	}

	var draftIDs []uint64
	for _, d := range genResp.Items {
		draftIDs = append(draftIDs, d.ID)
	}
	wExecDrafts := doAuthedJSONReq(r, http.MethodPost, fmt.Sprintf("/api/golden-suites/%d/execute-drafts", savedBaseResp.Suite.ID), ownerToken, prod.ID, map[string]any{
		"env_agent_id": agent.ID, "item_ids": draftIDs[:1], "csg_strategy": "PASSTHROUGH",
	})
	if wExecDrafts.Code != http.StatusCreated {
		t.Fatalf("execute-drafts failed: %d %s", wExecDrafts.Code, wExecDrafts.Body.String())
	}
	var execDraftResp struct {
		Task models.ReplayTask `json:"task"`
	}
	_ = json.Unmarshal(wExecDrafts.Body.Bytes(), &execDraftResp)
	if execDraftResp.Task.TriggerSource != models.TriggerSourceSingleDebug {
		t.Fatalf("expected forced SINGLE_DEBUG, got %s", execDraftResp.Task.TriggerSource)
	}

	deadline2 := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline2) {
		var cur models.ReplayTask
		db.First(&cur, execDraftResp.Task.ID)
		if cur.LifecycleState == "COMPLETED" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	wPromo := doAuthedJSONReq(r, http.MethodPatch, fmt.Sprintf("/api/golden-suites/%d/items/batch-status", savedBaseResp.Suite.ID), ownerToken, prod.ID, map[string]any{
		"item_ids": draftIDs[:1], "target_status": "ACTIVE", "adopt_replay_task_id": execDraftResp.Task.ID,
	})
	if wPromo.Code != http.StatusOK {
		t.Fatalf("SC40 draft promotion failed: %d %s", wPromo.Code, wPromo.Body.String())
	}
	var promoResp struct {
		ItemCount      int `json:"item_count"`
		DraftItemCount int `json:"draft_item_count"`
	}
	_ = json.Unmarshal(wPromo.Body.Bytes(), &promoResp)
	if promoResp.ItemCount != 3 || promoResp.DraftItemCount != genResp.CreatedCount-1 {
		t.Fatalf("SC40 unexpected counts after promotion: %+v", promoResp)
	}
}
