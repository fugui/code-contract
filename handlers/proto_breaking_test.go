package handlers_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/decoder"
	"code-contract/internal/testutil"
	"code-contract/models"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/datatypes"
)

// buildAccountV1DescriptorBytes 构造 account v1 描述集 (AccountService.GetAccount)
func buildAccountV1DescriptorBytes(t *testing.T) []byte {
	t.Helper()
	file := &descriptorpb.FileDescriptorProto{
		Syntax:  proto.String("proto3"),
		Name:    proto.String("account/v1/account.proto"),
		Package: proto.String("account.v1"),
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("AccountReq"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("user_id"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum(),
					},
					{
						Name:   proto.String("user_name"),
						Number: proto.Int32(2),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
				},
			},
			{
				Name: proto.String("AccountRsp"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("success"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum(),
					},
				},
			},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("AccountService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String("GetAccount"),
						InputType:  proto.String(".account.v1.AccountReq"),
						OutputType: proto.String(".account.v1.AccountRsp"),
					},
				},
			},
		},
	}
	fds := &descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{file}}
	data, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("marshal account v1 fds failed: %v", err)
	}
	return data
}

// buildAccountV2BreakingDescriptorBytes 构造包含破坏性变更 (TagMutation) 的 account v2 描述集
func buildAccountV2BreakingDescriptorBytes(t *testing.T) []byte {
	t.Helper()
	file := &descriptorpb.FileDescriptorProto{
		Syntax:  proto.String("proto3"),
		Name:    proto.String("account/v1/account.proto"),
		Package: proto.String("account.v1"),
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("AccountReq"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("user_id"),
						Number: proto.Int32(2), // Tag 从 1 改为 2 (TAG_MUTATION)
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum(),
					},
					{
						Name:   proto.String("user_name"),
						Number: proto.Int32(3),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
				},
			},
			{
				Name: proto.String("AccountRsp"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("success"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum(),
					},
				},
			},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("AccountService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String("GetAccount"),
						InputType:  proto.String(".account.v1.AccountReq"),
						OutputType: proto.String(".account.v1.AccountRsp"),
					},
				},
			},
		},
	}
	fds := &descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{file}}
	data, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("marshal account v2 fds failed: %v", err)
	}
	return data
}

// TestSC09_BreakingChangeDetection_DownstreamAlert_AndAllowBreakingRollbackAudit
// 验证 SC-09：破坏性变更阻断雷达、下游消费者血缘推导、管理员带因审计逃生舱全链路 (M16 / ADR-14)
func TestSC09_BreakingChangeDetection_DownstreamAlert_AndAllowBreakingRollbackAudit(t *testing.T) {
	if os.Getenv("TEST_DB_DSN") == "" {
		t.Skip("TEST_DB_DSN 未配置，跳过隔离集成测试")
	}

	r, db := setupRouterAndDB(t)
	adminUser := createTestUserInDB(t, db, "admin_breaking", config.AdminRole)
	adminToken := generateTestJWT(t, adminUser)

	tree, ver := testutil.SeedDefaultPool(t, db, "SC09_BREAKING")
	pid := tree.Product.ID

	// 1. 初始化下游消费者血缘架构数据 (ADR-36: PlatformArchElement + ModuleProcessBinding)：
	//    - Provider Module: "ACCOUNT_CORE"
	//    - ModuleService: "account.v1.AccountService"
	//    - ArchProcess: "sut-order"
	//    - Consumer Module: "ORDER_CORE" (Owner: adminUser)
	//    - ModuleDependency: ORDER_CORE 依赖 account.v1.AccountService
	subsys := models.PlatformArchElement{Identifier: "SUB_BIZ", NameCn: "业务子系统", NameEn: "SUB_BIZ", Type: models.ArchElemTypeSubsystem, ParentID: &pid}
	_ = db.Create(&subsys).Error
	group := models.PlatformArchElement{Identifier: "GRP_CORE", NameCn: "核心组", NameEn: "GRP_CORE", Type: models.ArchElemTypeGroup, ParentID: &subsys.ID}
	_ = db.Create(&group).Error
	procGroup := models.ArchProcessGroup{ProductID: pid, Code: "PG_APP", Name: "应用分组", CreatedBy: adminUser.ID}
	_ = db.Create(&procGroup).Error
	archProc := models.ArchProcess{ProductID: pid, GroupID: models.Uint64Ptr(procGroup.ID), Code: "sut-order", Name: "订单标准进程", CreatedBy: adminUser.ID}
	_ = db.Create(&archProc).Error

	provMod := models.PlatformArchElement{Identifier: "ACCOUNT_CORE", NameCn: "账户服务模块", NameEn: "ACCOUNT_CORE", Type: models.ArchElemTypeModule, ParentID: &group.ID}
	_ = db.Create(&provMod).Error
	consumerMod := models.PlatformArchElement{
		Identifier: "ORDER_CORE",
		NameCn:     "订单核心模块",
		NameEn:     "ORDER_CORE",
		Type:       models.ArchElemTypeModule,
		ParentID:   &group.ID,
		OwnerID:    &adminUser.ID,
	}
	_ = db.Create(&consumerMod).Error
	_ = db.Create(&models.ModuleProcessBinding{
		ProductID:       pid,
		ModuleElementID: consumerMod.ID,
		ArchProcessID:   archProc.ID,
		BindingSource:   models.BindingSourceManual,
		CreatedBy:       adminUser.ID,
	}).Error

	modSvc := models.ModuleService{
		ProductID:       pid,
		ModuleElementID: models.UintPtr(provMod.ID),
		ServiceName:     "account.v1.AccountService",
		CreatedBy:       adminUser.ID,
	}
	_ = db.Create(&modSvc).Error

	dep := models.ModuleDependency{
		ProductID:         pid,
		ConsumerElementID: consumerMod.ID,
		ServiceID:         &modSvc.ID,
		CreatedBy:         adminUser.ID,
	}
	_ = db.Create(&dep).Error

	// 2. 通过注册表写入并激活 account v1 (基线版本)
	v1Bytes := buildAccountV1DescriptorBytes(t)
	s1, _, _, err1 := uploadTestProtoBytesForProduct(t, db, pid, "account-schema", "account.pb", "BUSINESS", v1Bytes, true, false, "")
	if err1 != nil {
		t.Fatalf("导入并激活 account v1 失败: %v", err1)
	}
	v1ID := s1.ID

	// 3. 破坏性告警检测与下游消费者血缘推导（单池禁止同名多版本 ProtoSchema，通过内存候选比对检测）
	v2Bytes := buildAccountV2BreakingDescriptorBytes(t)
	reg, _ := handlers.GetDecoderRegistry()
	breakingWarnings, _ := reg.DetectBreakingChangesAgainstActiveForProduct(pid, "account-schema", v2Bytes)
	if len(breakingWarnings) == 0 {
		t.Fatalf("v2 候选描述集应检测到 breaking_warnings 提示，但为空")
	}
	dependents := decoder.FindAffectedDependentsForProduct(db, pid, breakingWarnings)
	if len(dependents) == 0 {
		t.Fatalf("推导受影响下游血缘失败: deps=%+v", dependents)
	}
	if dependents[0].ModuleCode != "ORDER_CORE" || dependents[0].ArchProcessCode != "sut-order" {
		t.Fatalf("推导下游血缘属性不符: %+v", dependents[0])
	}

	viewerUser := createTestUserInDB(t, db, "viewer_breaking", "developer")
	viewerToken := generateTestJWT(t, viewerUser)

	var req *http.Request
	var resp *httptest.ResponseRecorder

	// 4. 已退役路由 /proto-schemas/:id/activate 与 /batch-activate 严格返回 410 Gone
	req = httptest.NewRequest(http.MethodPost, "/api/proto-schemas/"+strconvFormat(v1ID)+"/activate", bytes.NewReader([]byte("{}")))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+adminToken)
	resp = httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	if resp.Code != http.StatusGone {
		t.Fatalf("退役路由 activate 期望 410 Gone，实测: code=%d, body=%s", resp.Code, resp.Body.String())
	}

	batchReq, _ := json.Marshal(map[string]interface{}{
		"schema_ids": []uint64{v1ID},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/proto-schemas/batch-activate", bytes.NewReader(batchReq))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+adminToken)
	resp = httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	if resp.Code != http.StatusGone {
		t.Fatalf("退役路由 batch-activate 期望 410 Gone，实测: code=%d, body=%s", resp.Code, resp.Body.String())
	}

	// 5. 写入破坏性变更审计事件并测试列表、详情与血缘展示
	rulesJSON, _ := json.Marshal(breakingWarnings)
	depsJSON, _ := json.Marshal(dependents)
	fromID := v1ID
	evSeed := models.BreakingChangeEvent{
		ProductID:              pid,
		VersionID:              ver.ID,
		Source:                 models.BreakingSourceManualActivate,
		SchemaName:             "account-schema",
		FromSchemaID:           &fromID,
		FromVersion:            1,
		ToSchemaID:             v1ID,
		ToVersion:              2,
		BreakingCount:          len(breakingWarnings),
		BreakingRulesJSON:      datatypes.JSON(rulesJSON),
		AffectedDependentsJSON: datatypes.JSON(depsJSON),
		Status:                 models.BreakingAuditStatusOpen,
	}
	if err := db.Create(&evSeed).Error; err != nil {
		t.Fatalf("写入破坏性变更审计事件失败: %v", err)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/breaking-change-events?status=OPEN", nil)
	req.Header.Set("Authorization", "Bearer "+viewerToken)
	resp = httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("GET /api/breaking-change-events 失败 (%d): %s", resp.Code, resp.Body.String())
	}
	var listResp struct {
		Items     []handlers.BreakingChangeEventDTO `json:"items"`
		Total     int64                             `json:"total"`
		OpenCount int64                             `json:"open_count"`
	}
	_ = json.Unmarshal(resp.Body.Bytes(), &listResp)
	if listResp.Total != 1 || listResp.OpenCount != 1 || len(listResp.Items) != 1 {
		t.Fatalf("期望 1 条 OPEN 审计事件，实测: %+v", listResp)
	}
	ev := listResp.Items[0]
	if ev.SchemaName != "account-schema" || ev.Source != models.BreakingSourceManualActivate || len(ev.AffectedDependents) == 0 {
		t.Fatalf("审计事件属性异常: %+v", ev)
	}
	if ev.AffectedDependents[0].ModuleCode != "ORDER_CORE" || ev.AffectedDependents[0].ArchProcessCode != "sut-order" {
		t.Errorf("推导下游血缘属性不符: %+v", ev.AffectedDependents[0])
	}

	// 6. 普通用户无权确认 -> 403；管理员确认 -> 200 且 open_count 归零
	req = httptest.NewRequest(http.MethodPost, "/api/breaking-change-events/"+strconvFormat(ev.ID)+"/acknowledge", bytes.NewReader([]byte(`{"note":"viewer"}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+viewerToken)
	resp = httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	if resp.Code != http.StatusForbidden {
		t.Fatalf("非管理员调用 acknowledge 必须返回 403，实测 %d: %s", resp.Code, resp.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/breaking-change-events/"+strconvFormat(ev.ID)+"/acknowledge", bytes.NewReader([]byte(`{"note":"已通知 ORDER_CORE 同步适配"}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+adminToken)
	resp = httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("管理员 acknowledge 失败 (%d): %s", resp.Code, resp.Body.String())
	}
	var acked handlers.BreakingChangeEventDTO
	_ = json.Unmarshal(resp.Body.Bytes(), &acked)
	if acked.Status != models.BreakingAuditStatusAcknowledged || acked.AcknowledgeNote != "已通知 ORDER_CORE 同步适配" {
		t.Fatalf("acknowledge 后状态或备注异常: %+v", acked)
	}

	// 7. 验证 batch-acknowledge 批量确认 OPEN 事件
	evBatch := models.BreakingChangeEvent{
		ProductID:              pid,
		VersionID:              ver.ID,
		Source:                 models.BreakingSourceBatchActivate,
		SchemaName:             "account-schema",
		FromSchemaID:           &fromID,
		FromVersion:            2,
		ToSchemaID:             v1ID,
		ToVersion:              1,
		BreakingCount:          1,
		BreakingRulesJSON:      datatypes.JSON(rulesJSON),
		AffectedDependentsJSON: datatypes.JSON(depsJSON),
		Status:                 models.BreakingAuditStatusOpen,
	}
	if err := db.Create(&evBatch).Error; err != nil {
		t.Fatalf("写入批量审计事件失败: %v", err)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/breaking-change-events?status=OPEN", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	resp = httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	_ = json.Unmarshal(resp.Body.Bytes(), &listResp)
	if listResp.OpenCount != 1 || len(listResp.Items) != 1 || listResp.Items[0].Source != models.BreakingSourceBatchActivate {
		t.Fatalf("期望 1 条 BATCH_ACTIVATE OPEN 事件, got %+v", listResp)
	}

	batchAckBody, _ := json.Marshal(map[string]any{
		"ids":  []uint64{listResp.Items[0].ID},
		"note": "批量确认回滚基线变更",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/breaking-change-events/batch-acknowledge", bytes.NewReader(batchAckBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+adminToken)
	resp = httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK || !bytes.Contains(resp.Body.Bytes(), []byte(`"acknowledged_count":1`)) {
		t.Fatalf("batch-acknowledge 失败 (%d): %s", resp.Code, resp.Body.String())
	}
}

func TestBreakingAudit_Reattribute_RBAC_AttributionFilter_AndBusinessTables(t *testing.T) {
	tables := models.BusinessTableNames()
	bceIdx, mrIdx := -1, -1
	for i, name := range tables {
		if name == (models.BreakingChangeEvent{}).TableName() {
			bceIdx = i
		}
		if name == (models.MRCheckRun{}).TableName() {
			mrIdx = i
		}
	}
	if bceIdx == -1 || mrIdx == -1 || bceIdx >= mrIdx {
		t.Fatalf("BusinessTableNames 必须包含 contract_breaking_change_events 且位于 contract_mr_check_runs 之前: bceIdx=%d mrIdx=%d", bceIdx, mrIdx)
	}

	r, db := setupRouterAndDB(t)
	admin := createTestUserInDB(t, db, "admin_reattrib", config.AdminRole)
	adminToken := generateTestJWT(t, admin)
	viewer := createTestUserInDB(t, db, "viewer_reattrib", "viewer")
	viewerToken := generateTestJWT(t, viewer)

	tree, ver := testutil.SeedDefaultPool(t, db, "REATTRIB")
	pid := tree.Product.ID

	s := models.ProtoSchema{
		ProductID:       pid,
		VersionID:       ver.ID,
		Name:            "reattrib_schema",
		Version:         1,
		Category:        models.ProtoCategoryBusiness,
		SourceCommitSHA: "1234567890abcdef1234567890abcdef12345678",
		FileName:        "reattrib.pb",
		FileSHA256:      "1234567890abcdef1234567890abcdef12345678",
		FileSize:        2,
		DescriptorBytes: []byte{0x0a, 0x00},
	}
	if err := db.Create(&s).Error; err != nil {
		t.Fatalf("create s: %v", err)
	}
	ev := models.BreakingChangeEvent{
		ProductID:              pid,
		VersionID:              ver.ID,
		Source:                 models.BreakingSourceManualActivate,
		SchemaName:             "reattrib_schema",
		ToSchemaID:             s.ID,
		ToVersion:              1,
		BreakingCount:          1,
		BreakingRulesJSON:      datatypes.JSON(`[]`),
		AffectedDependentsJSON: datatypes.JSON(`[]`),
		Status:                 models.BreakingAuditStatusOpen,
		FromCommitSHA:          "1234567890abcdef1234567890abcdef12345678",
		ToCommitSHA:            "1234567890abcdef1234567890abcdef12345678",
		AttributionStatus:      models.BreakingAttrUnattributed,
	}
	if err := db.Create(&ev).Error; err != nil {
		t.Fatalf("create ev: %v", err)
	}

	// 普通用户调用 reattribute 返回 403
	reqViewer := httptest.NewRequest(http.MethodPost, "/api/breaking-change-events/"+strconvFormat(ev.ID)+"/reattribute", nil)
	reqViewer.Header.Set("Authorization", "Bearer "+viewerToken)
	wViewer := httptest.NewRecorder()
	r.ServeHTTP(wViewer, reqViewer)
	if wViewer.Code != http.StatusForbidden {
		t.Fatalf("普通用户 reattribute 期望 403，实际 %d", wViewer.Code)
	}

	// 管理员调用 reattribute 返回 200 且置 AttributedAt
	reqAdmin := httptest.NewRequest(http.MethodPost, "/api/breaking-change-events/"+strconvFormat(ev.ID)+"/reattribute", nil)
	reqAdmin.Header.Set("Authorization", "Bearer "+adminToken)
	wAdmin := httptest.NewRecorder()
	r.ServeHTTP(wAdmin, reqAdmin)
	if wAdmin.Code != http.StatusOK {
		t.Fatalf("管理员 reattribute 期望 200，实际 %d: %s", wAdmin.Code, wAdmin.Body.String())
	}
	var updated handlers.BreakingChangeEventDTO
	_ = json.Unmarshal(wAdmin.Body.Bytes(), &updated)
	if updated.AttributedAt == nil || updated.ToCommitSHA == "" {
		t.Fatalf("期望更新 AttributedAt 与 ToCommitSHA，实际 %+v", updated)
	}

	// 按 attribution_status 过滤列表
	reqList := httptest.NewRequest(http.MethodGet, "/api/breaking-change-events?attribution_status=UNATTRIBUTED", nil)
	reqList.Header.Set("Authorization", "Bearer "+viewerToken)
	wList := httptest.NewRecorder()
	r.ServeHTTP(wList, reqList)
	if wList.Code != http.StatusOK {
		t.Fatalf("列表查询期望 200，实际 %d", wList.Code)
	}
	var listResp struct {
		Items []handlers.BreakingChangeEventDTO `json:"items"`
		Total int64                             `json:"total"`
	}
	_ = json.Unmarshal(wList.Body.Bytes(), &listResp)
	if listResp.Total != 1 || len(listResp.Items) != 1 {
		t.Fatalf("期望过滤命中 1 条 UNATTRIBUTED 事件，实际 %+v", listResp)
	}

	// 管理员批量 reattribute-batch
	reqBatch := httptest.NewRequest(http.MethodPost, "/api/breaking-change-events/reattribute-batch", bytes.NewReader([]byte(fmt.Sprintf(`{"ids":[%d]}`, ev.ID))))
	reqBatch.Header.Set("Content-Type", "application/json")
	reqBatch.Header.Set("Authorization", "Bearer "+adminToken)
	wBatch := httptest.NewRecorder()
	r.ServeHTTP(wBatch, reqBatch)
	if wBatch.Code != http.StatusOK {
		t.Fatalf("reattribute-batch 期望 200，实际 %d: %s", wBatch.Code, wBatch.Body.String())
	}
}

func strconvFormat(n uint64) string {
	return strconvFormatUint(n)
}

func strconvFormatUint(n uint64) string {
	var buf [20]byte
	i := len(buf)
	if n == 0 {
		return "0"
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + (n % 10))
		n /= 10
	}
	return string(buf[i:])
}
