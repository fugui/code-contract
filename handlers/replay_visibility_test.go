package handlers_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/crosrpc"

	"gorm.io/datatypes"
)

func TestReplayVisibility_CIGateReadOnlyForNonAdmin_CancelRediff403(t *testing.T) {
	db := testutil.SetupContractDB(t)

	r, _ := setupGoldenSuiteTestServer(t, db)
	userAlice, aliceToken := createTestUser(t, db, "alice_m47_vis", "developer")
	userBob, _ := createTestUser(t, db, "bob_m47_vis", "developer")
	_, adminToken := createTestUser(t, db, "admin_m47_vis", config.AdminRole)

	tree, _ := testutil.SeedDefaultPool(t, db, "M47_VIS")
	pid := tree.Product.ID
	_ = testutil.PublishDefaultVersion(t, db, pid, "")
	if _, _, _, err := compileTestProtoSchemaForProduct(t, db, pid, "m47_vis_order", models.ProtoCategoryBusiness, "v1", map[string]string{
		"order.proto": `syntax = "proto3"; package dophi.order.v1; message Req {} message Rsp {} service OrderService { rpc CreateOrder (Req) returns (Rsp); }`,
	}, true, false, ""); err != nil {
		t.Fatalf("compileTestProtoSchemaForProduct failed: %v", err)
	}

	grp := models.ArchProcessGroup{ProductID: pid, Code: "GRP_M47_VIS", Name: "M47 可见性进程组"}
	if err := db.Create(&grp).Error; err != nil {
		t.Fatalf("创建进程组失败: %v", err)
	}
	archA := models.ArchProcess{ProductID: pid, GroupID: models.Uint64Ptr(grp.ID), Code: "PROC_M47_A", Name: "进程 A", DefaultListenPort: 19101}
	archB := models.ArchProcess{ProductID: pid, GroupID: models.Uint64Ptr(grp.ID), Code: "PROC_M47_B", Name: "进程 B", DefaultListenPort: 19102}
	if err := db.Create(&archA).Error; err != nil {
		t.Fatalf("创建进程 A 失败: %v", err)
	}
	if err := db.Create(&archB).Error; err != nil {
		t.Fatalf("创建进程 B 失败: %v", err)
	}

	agent := models.Agent{
		ProductID: pid,
		Name:      "Agent-M47-Shared",
		Endpoint:  "http://127.0.0.1:19190",
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOnline,
		LeaseType: models.AgentLeaseNone,
	}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("创建 Agent 失败: %v", err)
	}

	gs := models.GoldenSuite{
		ProductID:     pid,
		Code:          "GS_M47_VIS",
		Name:          "M47 黄金套件",
		ArchProcessID: archA.ID,
		Status:        models.GoldenSuiteStatusActive,
		ItemCount:     1,
	}
	if err := db.Create(&gs).Error; err != nil {
		t.Fatalf("创建 GoldenSuite 失败: %v", err)
	}
	reqPkt := buildTestCrosReqFrame(1, crosrpc.ReqTypeSync, "dophi.order.v1.OrderService", "CreateOrder", nil)
	rspPkt := buildTestCrosRspFrame(1, crosrpc.MsgTypeRsp, 1, 0, "dophi.order.v1.OrderService", "CreateOrder", nil)
	gsItem := models.GoldenSuiteItem{
		SuiteID:      gs.ID,
		OrderNo:      1,
		Name:         "CreateOrderCase",
		ServiceName:  "dophi.order.v1.OrderService",
		Operation:    "CreateOrder",
		RawReqPacket: reqPkt,
		RawRspPacket: rspPkt,
	}
	if err := db.Create(&gsItem).Error; err != nil {
		t.Fatalf("创建 GoldenSuiteItem 失败: %v", err)
	}

	ciTask := models.ReplayTask{
		ProductID:         pid,
		TaskNo:            "REP_M47_CI_01",
		Name:              "CI 门禁回归流水",
		TriggerSource:     models.TriggerSourceCIGate,
		OwnerID:           0, // CI Token 触发无个人 Owner
		ArchProcessID:     archA.ID,
		AgentID:           agent.ID,
		GoldenSuiteID:     &gs.ID,
		SelectedRecordIDs: datatypes.JSON(`[]`),
		ExtraIgnorePaths:  datatypes.JSON(`[]`),
		LifecycleState:    "COMPLETED",
		ResultStatus:      models.ReplayResultFailed,
		ViolationCount:    2,
		TotalRequests:     1,
		PassedRequests:    0,
		CreatedBy:         0,
	}
	if err := db.Create(&ciTask).Error; err != nil {
		t.Fatalf("创建 CI_GATE 任务失败: %v", err)
	}
	ciItem := models.ReplayItem{
		TaskID:          ciTask.ID,
		SeqNo:           1,
		SuiteItemID:     &gsItem.ID,
		ServiceName:     "dophi.order.v1.OrderService",
		Operation:       "CreateOrder",
		RawActualPacket: rspPkt,
		ResultStatus:    models.ReplayResultFailed,
		FailedLayer:     2,
		ErrorMessage:    "字段突变",
	}
	if err := db.Create(&ciItem).Error; err != nil {
		t.Fatalf("创建 CI_GATE 条目失败: %v", err)
	}

	bobPrivateTask := models.ReplayTask{
		ProductID:         pid,
		TaskNo:            "REP_M47_BOB_01",
		Name:              "Bob 手动调试重放",
		TriggerSource:     models.TriggerSourceManual,
		OwnerID:           userBob.ID,
		ArchProcessID:     archB.ID,
		AgentID:           agent.ID,
		SelectedRecordIDs: datatypes.JSON(`[]`),
		ExtraIgnorePaths:  datatypes.JSON(`[]`),
		LifecycleState:    "COMPLETED",
		ResultStatus:      models.ReplayResultPass,
		TotalRequests:     1,
		PassedRequests:    1,
		CreatedBy:         userBob.ID,
	}
	if err := db.Create(&bobPrivateTask).Error; err != nil {
		t.Fatalf("创建 Bob 手动任务失败: %v", err)
	}

	aliceOwnTask := models.ReplayTask{
		ProductID:         pid,
		TaskNo:            "REP_M47_ALICE_01",
		Name:              "Alice 自己的回归",
		TriggerSource:     models.TriggerSourceManual,
		OwnerID:           userAlice.ID,
		ArchProcessID:     archB.ID,
		AgentID:           agent.ID,
		SelectedRecordIDs: datatypes.JSON(`[]`),
		ExtraIgnorePaths:  datatypes.JSON(`[]`),
		LifecycleState:    "COMPLETED",
		ResultStatus:      models.ReplayResultPass,
		TotalRequests:     1,
		PassedRequests:    1,
		CreatedBy:         userAlice.ID,
	}
	if err := db.Create(&aliceOwnTask).Error; err != nil {
		t.Fatalf("创建 Alice 手动任务失败: %v", err)
	}

	// 1. 普通用户 Alice 列表可见自己的任务 + 他人/CI Token 的 CI_GATE 任务，且不可见 Bob 的手动任务
	{
		req := httptest.NewRequest(http.MethodGet, "/api/replay-tasks", nil)
		req.Header.Set("Authorization", "Bearer "+aliceToken)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("期望 200，实际 %d: %s", w.Code, w.Body.String())
		}
		var body struct {
			Items []models.ReplayTask `json:"items"`
			Total int64               `json:"total"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("解析列表响应失败: %v", err)
		}
		if body.Total != 2 {
			t.Fatalf("普通用户期望看到 2 条任务 (本人+CI_GATE)，实际 %d: %+v", body.Total, body.Items)
		}
	}

	// 2. trigger_source=CI_GATE & arch_process_id 精准过滤
	{
		url := fmt.Sprintf("/api/replay-tasks?trigger_source=ci_gate&arch_process_id=%d", archA.ID)
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Authorization", "Bearer "+aliceToken)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("期望 200，实际 %d: %s", w.Code, w.Body.String())
		}
		var body struct {
			Items []models.ReplayTask `json:"items"`
			Total int64               `json:"total"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("解析响应失败: %v", err)
		}
		if body.Total != 1 || len(body.Items) != 1 || body.Items[0].ID != ciTask.ID {
			t.Fatalf("期望精确过滤出 CI_GATE 任务 %d，实际 %+v", ciTask.ID, body.Items)
		}
		if body.Items[0].ViolationCount != 2 {
			t.Errorf("期望 ViolationCount=2，实际 %d", body.Items[0].ViolationCount)
		}
	}

	// 3. 非法 trigger_source 枚举返 400
	{
		req := httptest.NewRequest(http.MethodGet, "/api/replay-tasks?trigger_source=INVALID_SRC", nil)
		req.Header.Set("Authorization", "Bearer "+aliceToken)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("非法 trigger_source 期望 400，实际 %d: %s", w.Code, w.Body.String())
		}
	}

	// 4. 普通用户 Alice 只读查看 CI_GATE 任务详情、明细列表、单条明细均返回 200；查看 Bob 私有任务返 403
	for _, path := range []string{
		fmt.Sprintf("/api/replay-tasks/%d", ciTask.ID),
		fmt.Sprintf("/api/replay-tasks/%d/items", ciTask.ID),
		fmt.Sprintf("/api/replay-tasks/%d/items/%d", ciTask.ID, ciItem.ID),
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+aliceToken)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s 对普通用户期望 200，实际 %d: %s", path, w.Code, w.Body.String())
		}
	}

	{
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/replay-tasks/%d", bobPrivateTask.ID), nil)
		req.Header.Set("Authorization", "Bearer "+aliceToken)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("查看他人 MANUAL 任务期望 403，实际 %d", w.Code)
		}
	}

	// 5. 普通用户 Alice 对 CI_GATE 任务调用 /cancel 与 /rediff 严格返回 403，管理员可操作
	for _, tc := range []struct {
		url  string
		body []byte
	}{
		{url: fmt.Sprintf("/api/replay-tasks/%d/cancel", ciTask.ID), body: nil},
		{url: fmt.Sprintf("/api/replay-tasks/%d/rediff", ciTask.ID), body: []byte(`{"extra_ignore_paths":["ts"]}`)},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.url, bytes.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+aliceToken)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("非管理员 POST %s 期望 403，实际 %d: %s", tc.url, w.Code, w.Body.String())
		}
	}

	// 管理员对 CI_GATE 任务调用 /rediff 允许通过
	{
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/replay-tasks/%d/rediff", ciTask.ID), bytes.NewReader([]byte(`{"extra_ignore_paths":["ts"]}`)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+adminToken)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("管理员 rediff CI_GATE 任务期望 200，实际 %d: %s", w.Code, w.Body.String())
		}
	}
}
