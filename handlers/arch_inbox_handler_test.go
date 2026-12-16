package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/gitclient"
	"code-contract/internal/server/topology"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestSC22_DiscoveryInbox_1ProcNModules_DepSynthesis_Backfill_AndMRImpact(t *testing.T) {
	if os.Getenv("TEST_DB_DSN") == "" {
		t.Skip("TEST_DB_DSN 未配置，跳过隔离集成测试")
	}
	t.Setenv("CONTRACT_CRYPTO_KEY", "m32-sc22-crypto-key-32bytes-test")

	r, db := setupRouterAndDB(t)
	_ = db.Model(&models.ModuleSetting{}).Where("setting_key = ?", "outbound_trusted_cidrs").
		Update("setting_val", "127.0.0.1/32").Error

	admin := createTestUserInDB(t, db, "sc22_admin", config.AdminRole)
	modOwner := createTestUserInDB(t, db, "sc22_owner", "developer")
	otherUser := createTestUserInDB(t, db, "sc22_other", "developer")

	adminTok := generateTestJWT(t, admin)
	ownerTok := generateTestJWT(t, modOwner)
	otherTok := generateTestJWT(t, otherUser)

	// 1. 构造架构：1 个核心进程 ap1 未来将承载 2 个模块 mod1/mod2；ap2 承载消费方模块 modCons；ap3 承载多宿主另一方
	prod := models.PlatformArchElement{Identifier: "SC22_PROD", NameCn: "SC22产品", NameEn: "SC22_PROD", Type: models.ArchElemTypeProduct}
	_ = db.Create(&prod).Error
	sub := models.PlatformArchElement{Identifier: "SC22_SUB", NameCn: "SC22子系统", NameEn: "SC22_SUB", Type: models.ArchElemTypeSubsystem, ParentID: &prod.ID}
	_ = db.Create(&sub).Error
	fg := models.PlatformArchElement{Identifier: "SC22_FG", NameCn: "SC22功能组", NameEn: "SC22_FG", Type: models.ArchElemTypeGroup, ParentID: &sub.ID}
	_ = db.Create(&fg).Error
	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_SC22", Name: "SC22进程组"}
	_ = db.Create(&pgrp).Error

	ap1 := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ap-sc22-core", Name: "核心复合进程", Lifecycle: models.ArchProcLifecycleConfirmed}
	ap2 := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ap-sc22-edge", Name: "边缘网关进程", Lifecycle: models.ArchProcLifecycleConfirmed}
	apPriv := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "prv-sc22", Name: "私有实验进程", Lifecycle: models.ArchProcLifecycleProvisional}
	_ = db.Create(&ap1).Error
	_ = db.Create(&ap2).Error
	_ = db.Create(&apPriv).Error

	mod1 := models.PlatformArchElement{Identifier: "SC22_M1", NameCn: "订单模块", NameEn: "SC22_M1", Type: models.ArchElemTypeModule, ParentID: &fg.ID, OwnerID: &modOwner.ID}
	mod2 := models.PlatformArchElement{Identifier: "SC22_M2", NameCn: "支付模块", NameEn: "SC22_M2", Type: models.ArchElemTypeModule, ParentID: &fg.ID, OwnerID: &modOwner.ID}
	modCons := models.PlatformArchElement{Identifier: "SC22_CONS", NameCn: "网关模块", NameEn: "SC22_CONS", Type: models.ArchElemTypeModule, ParentID: &fg.ID, OwnerID: &modOwner.ID}
	libMod := models.PlatformArchElement{Identifier: "SC22_LIB", NameCn: "共享接口库", NameEn: "SC22_LIB", Type: models.ArchElemTypeModule, ParentID: &fg.ID}
	_ = db.Create(&mod1).Error
	_ = db.Create(&mod2).Error
	_ = db.Create(&modCons).Error
	_ = db.Create(&libMod).Error
	_ = db.Create(&models.ArchProfile{ProductID: prod.ID, ArchElementID: mod1.ID, ElementType: models.ArchElemTypeModule, LayerLevel: 2, ModuleKind: models.ModuleKindBusiness, Status: models.ArchProfileStatusActive, CachedIdentifier: mod1.Identifier, CachedName: mod1.NameCn}).Error
	_ = db.Create(&models.ArchProfile{ProductID: prod.ID, ArchElementID: mod2.ID, ElementType: models.ArchElemTypeModule, LayerLevel: 2, ModuleKind: models.ModuleKindBusiness, Status: models.ArchProfileStatusActive, CachedIdentifier: mod2.Identifier, CachedName: mod2.NameCn}).Error
	_ = db.Create(&models.ArchProfile{ProductID: prod.ID, ArchElementID: modCons.ID, ElementType: models.ArchElemTypeModule, LayerLevel: 5, ModuleKind: models.ModuleKindBusiness, Status: models.ArchProfileStatusActive, CachedIdentifier: modCons.Identifier, CachedName: modCons.NameCn}).Error
	_ = db.Create(&models.ArchProfile{ProductID: prod.ID, ArchElementID: libMod.ID, ElementType: models.ArchElemTypeModule, LayerLevel: 0, ModuleKind: models.ModuleKindContractLib, Status: models.ArchProfileStatusActive, CachedIdentifier: libMod.Identifier, CachedName: libMod.NameCn}).Error
	_ = db.Create(&models.ModuleProcessBinding{ProductID: prod.ID, ModuleElementID: modCons.ID, ArchProcessID: ap2.ID, BindingSource: models.BindingSourceManual, Confidence: models.BindingConfidenceHigh}).Error

	sharedAgent := models.Agent{ProductID: prod.ID, Name: "sc22-shared", Endpoint: "http://10.70.1.1:19001", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	privAgent := models.Agent{ProductID: prod.ID, Name: "sc22-private", Endpoint: "http://10.70.9.1:19001", Scope: models.ScopePrivate, OwnerID: &otherUser.ID, Status: models.AgentStatusOnline}
	_ = db.Create(&sharedAgent).Error
	_ = db.Create(&privAgent).Error

	mkProc := func(agID, apID uint64, port int) models.Process {
		p := models.Process{
			AgentID: agID, ArchProcessID: apID, EffectiveListenPort: port,
			ExtraDownstreams: datatypes.JSON("[]"), EnrollSource: models.EnrollSourceDiscovery,
			ProbeDesiredState: models.ProbeDesiredStateDisarmed, ProbeStatus: models.ProbeStatusDisarmed,
		}
		_ = db.Create(&p).Error
		return p
	}
	p1 := mkProc(sharedAgent.ID, ap1.ID, 33001)
	p2 := mkProc(sharedAgent.ID, ap2.ID, 33002)
	pPriv := mkProc(privAgent.ID, apPriv.ID, 33009)

	// 2. 创建未认领服务：svc1/svc2 同属 ap1（验证 1 进程 : N 模块），svcMulti 横跨 ap1+ap2（验证 MULTI_HOST 拆分），svcPriv 仅私有环境
	svc1 := models.ModuleService{ProductID: prod.ID, ServiceName: "sc22.v1.OrderSvc", ProtoServiceName: "sc22.v1.OrderSvc", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	svc2 := models.ModuleService{ProductID: prod.ID, ServiceName: "sc22.v1.PaySvc", ProtoServiceName: "sc22.v1.PaySvc", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	svcMulti := models.ModuleService{ProductID: prod.ID, ServiceName: "sc22.v1.NotifySvc", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	svcPriv := models.ModuleService{ProductID: prod.ID, ServiceName: "sc22.v1.PrivateOnlySvc", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	_ = db.Create(&svc1).Error
	_ = db.Create(&svc2).Error
	_ = db.Create(&svcMulti).Error
	_ = db.Create(&svcPriv).Error

	now := time.Now().UTC()
	mkPl := func(svcID, procID uint64) {
		_ = db.Create(&models.ServicePlacement{
			ModuleServiceID: svcID, ProcessID: procID, RawServiceName: "raw",
			Endpoints: datatypes.JSON(`["tcp://10.70.1.1:33001"]`), ObservedTransport: models.ObservedTransportTCP,
			InstanceCount: 1, Status: models.PlacementStatusActive, FirstSeenAt: now, LastSeenAt: now,
		}).Error
	}
	mkPl(svc1.ID, p1.ID)
	mkPl(svc2.ID, p1.ID)
	mkPl(svcMulti.ID, p1.ID)
	mkPl(svcMulti.ID, p2.ID)
	mkPl(svcPriv.ID, pPriv.ID)

	// ap2 订阅 svc1；priv 订阅 svc1
	_ = db.Create(&models.ProcessDependency{
		ConsumerProcessID: p2.ID, ServiceName: svc1.ServiceName, ServiceID: &svc1.ID,
		ProviderKind: models.ProviderKindLocalEnrolled, Source: models.ProcDepSourceCSGSub,
		Status: models.PlacementStatusActive, FirstSeenAt: now, LastSeenAt: now,
	}).Error
	_ = db.Create(&models.ProcessDependency{
		ConsumerProcessID: pPriv.ID, ServiceName: svc1.ServiceName, ServiceID: &svc1.ID,
		ProviderKind: models.ProviderKindLocalEnrolled, Source: models.ProcDepSourceCSGSub,
		Status: models.PlacementStatusActive, FirstSeenAt: now, LastSeenAt: now,
	}).Error

	// 历史录制调用（用于验证认领后 REATTRIBUTE 归因回补）
	sess := models.RecordingSession{
		ProductID: prod.ID,
		SessionNo: "SC22_S1", Name: "SC22历史录制", Scope: models.ScopeShared, OwnerID: admin.ID,
		Status: models.SessionStatusCompleted, LeasedAgentIDs: datatypes.JSON("[]"), TargetProcessIDs: datatypes.JSON("[]"),
	}
	_ = db.Create(&sess).Error
	_ = db.Create(&models.RpcRecord{
		ProductID: prod.ID,
		CreatedAt: now, SessionID: sess.ID, SeqNo: 1, AgentID: sharedAgent.ID, ProcessID: p2.ID,
		CapturedPID: 101, ConnKey: "c1", Direction: models.RpcDirEgress, ExchangeType: models.ExchangeUnary,
		SrcAddr: "10.70.1.1:40001", DstAddr: "10.70.1.1:33001", ReqCapturedAtNs: now.UnixNano(),
		TransportProto: 1, SNO: 1, ServiceName: svc1.ServiceName, Operation: "Create", IsReplayable: true,
	}).Error

	prodHeader := fmt.Sprintf("%d", prod.ID)
	postJSON := func(path, token string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Product-Id", prodHeader)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// Step A: GET /api/arch/inbox 仅返回 SHARED 权威环境分组，不含 PrivateOnlySvc
	reqInbox := httptest.NewRequest(http.MethodGet, "/api/arch/inbox", nil)
	reqInbox.Header.Set("Authorization", "Bearer "+otherTok)
	reqInbox.Header.Set("X-Product-Id", prodHeader)
	wInbox := httptest.NewRecorder()
	r.ServeHTTP(wInbox, reqInbox)
	if wInbox.Code != http.StatusOK {
		t.Fatalf("GET /api/arch/inbox 期望 200，实际 %d body=%s", wInbox.Code, wInbox.Body.String())
	}
	if strings.Contains(wInbox.Body.String(), "PrivateOnlySvc") {
		t.Fatalf("收件箱不得泄露 PRIVATE 服务: %s", wInbox.Body.String())
	}
	var inboxDTO topology.ArchInboxResponseDTO
	_ = json.Unmarshal(wInbox.Body.Bytes(), &inboxDTO)
	if inboxDTO.Summary.UnclaimedCount != 2 || inboxDTO.Summary.MultiHostCount != 1 {
		t.Fatalf("收件箱计数不符: %+v", inboxDTO.Summary)
	}

	// Step B: 1 进程 : N 模块认领（普通用户 403 -> 模块负责人 200 -> 违反 I4 422）
	if w := postJSON("/api/arch/services/claim", otherTok, map[string]any{
		"items": []map[string]any{{"service_id": svc1.ID, "module_id": mod1.ID}},
	}); w.Code != http.StatusForbidden {
		t.Fatalf("非负责人认领期望 403，实际 %d body=%s", w.Code, w.Body.String())
	}
	if w := postJSON("/api/arch/services/claim", ownerTok, map[string]any{
		"items": []map[string]any{{"service_id": svc1.ID, "module_id": modCons.ID}},
	}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("违反 I4 认领期望 422，实际 %d body=%s", w.Code, w.Body.String())
	}

	wClaim := postJSON("/api/arch/services/claim", ownerTok, map[string]any{
		"items": []map[string]any{
			{"service_id": svc1.ID, "module_id": mod1.ID},
			{"service_id": svc2.ID, "module_id": mod2.ID},
		},
	})
	if wClaim.Code != http.StatusOK {
		t.Fatalf("模块负责人批量认领 1进程:2模块 期望 200，实际 %d body=%s", wClaim.Code, wClaim.Body.String())
	}
	var claimResp topology.ClaimResult
	_ = json.Unmarshal(wClaim.Body.Bytes(), &claimResp)
	if claimResp.ClaimedCount != 2 || claimResp.AttributionJobID == nil {
		t.Fatalf("认领响应不符: %+v", claimResp)
	}

	// Step C: 执行归因回补 Worker 并查询 GET /api/attribution-jobs/:id 验证历史 RPC 记录回补完成
	worker := topology.NewAttributionJobWorker(db, nil, handlers.GetGlobalSSEBroker(), topology.AttributionWorkerOptions{BatchInterval: time.Millisecond})
	if err := worker.RunJob(context.Background(), *claimResp.AttributionJobID); err != nil {
		t.Fatalf("RunJob 失败: %v", err)
	}
	reqJob := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/attribution-jobs/%d", *claimResp.AttributionJobID), nil)
	reqJob.Header.Set("Authorization", "Bearer "+ownerTok)
	reqJob.Header.Set("X-Product-Id", prodHeader)
	wJob := httptest.NewRecorder()
	r.ServeHTTP(wJob, reqJob)
	if wJob.Code != http.StatusOK {
		t.Fatalf("GET attribution-job 期望 200，实际 %d", wJob.Code)
	}
	var rec models.RpcRecord
	_ = db.Where("session_id = ? AND seq_no = 1", sess.ID).First(&rec).Error
	if rec.SrcModuleID == nil || *rec.SrcModuleID != uint64(modCons.ID) || rec.DstModuleID == nil || *rec.DstModuleID != uint64(mod1.ID) {
		t.Fatalf("历史 RPC 记录应被回补 src=modCons dst=mod1，实际: %+v", rec)
	}

	// Step D: 多宿主拆分（普通用户 403，管理员 200）
	splitBody := map[string]any{
		"source_service_id": svcMulti.ID,
		"definer_module_id": libMod.ID,
		"implementations": []map[string]any{
			{"arch_process_id": ap1.ID, "module_id": mod1.ID, "impl_key": "core"},
			{"arch_process_id": ap2.ID, "module_id": modCons.ID, "impl_key": "edge"},
		},
	}
	if w := postJSON("/api/arch/services/split-multi-impl", ownerTok, splitBody); w.Code != http.StatusForbidden {
		t.Fatalf("非管理员拆分多宿主期望 403，实际 %d", w.Code)
	}
	if w := postJSON("/api/arch/services/split-multi-impl", adminTok, splitBody); w.Code != http.StatusOK {
		t.Fatalf("管理员拆分多宿主期望 200，实际 %d body=%s", w.Code, w.Body.String())
	}

	// Step E: 依赖反向审批（批准 ap2 -> svc1）+ Unclaim 被引用拦截 409 DEPENDENCY_REFERENCED
	if w := postJSON("/api/arch/dependency-suggestions/decide", adminTok, map[string]any{
		"consumer_arch_process_id": ap2.ID,
		"service_id":               svc1.ID,
		"decision":                 "APPROVE",
		"consumer_module_id":       modCons.ID,
	}); w.Code != http.StatusOK {
		t.Fatalf("依赖批准期望 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	wUnclaim := postJSON("/api/arch/services/unclaim", ownerTok, map[string]any{"service_id": svc1.ID})
	if wUnclaim.Code != http.StatusConflict || !strings.Contains(wUnclaim.Body.String(), "DEPENDENCY_REFERENCED") {
		t.Fatalf("Unclaim I6 期望 409 DEPENDENCY_REFERENCED，实际 %d body=%s", wUnclaim.Code, wUnclaim.Body.String())
	}
	// 取消认领 svc2（无依赖引用）-> 200 UNCLAIMED
	wUnclaim2 := postJSON("/api/arch/services/unclaim", ownerTok, map[string]any{"service_id": svc2.ID})
	if wUnclaim2.Code != http.StatusOK || !strings.Contains(wUnclaim2.Body.String(), "UNCLAIMED") {
		t.Fatalf("Unclaim svc2 期望 200 UNCLAIMED，实际 %d body=%s", wUnclaim2.Code, wUnclaim2.Body.String())
	}

	// Step F: MR 门禁影响面仅统计 SHARED（1 环境 1 发布进程 1 消费进程），排除 PRIVATE
	var (
		mu      sync.Mutex
		mrNotes []string
	)
	mockGit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/notes") {
			raw, _ := io.ReadAll(r.Body)
			var payload struct {
				Body string `json:"body"`
			}
			_ = json.Unmarshal(raw, &payload)
			mu.Lock()
			mrNotes = append(mrNotes, payload.Body)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id": 1001}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer mockGit.Close()

	ver := testutil.PublishDefaultVersion(t, db, prod.ID, "")
	repo := models.GitRepo{
		ProductID: models.UintPtr(prod.ID),
		VersionID: ver.ID,
		Name:      "sc22-repo", Provider: models.GitProviderGitLab,
		RepoURL: mockGit.URL + "/sc22/repo.git", APIBaseURL: mockGit.URL + "/api/v4",
		DefaultBranch: "main", AuthType: models.GitAuthToken, SyncMode: models.GitSyncWebhook,
		PlatformRepoID: 1, SourceMode: models.GitSourceModePlatformShared,
	}
	_ = repo.SetCredentials("tok")
	_ = db.Create(&repo).Error
	bundle := models.GitProtoBundle{
		ProductID: prod.ID,
		VersionID: ver.ID,
		GitRepoID: repo.ID, BundleName: "sc22", TargetSchemaName: "sc22-schema",
		Category: models.ProtoCategoryBusiness, SubdirPath: "proto", IncludeDirsJSON: datatypes.JSON(`["."]`),
	}
	_ = db.Create(&bundle).Error

	v1 := `syntax = "proto3"; package sc22.v1;
service OrderSvc { rpc Create (Req) returns (Rsp); }
message Req { int64 id = 1; }
message Rsp { bool ok = 1; }`
	v2 := `syntax = "proto3"; package sc22.v1;
service OrderSvc { rpc Create (Req) returns (Rsp); }
message Req { string id = 1; }
message Rsp { bool ok = 1; }`
	if err := models.WithPool(db, prod.ID, ver.ID, func(tx *gorm.DB) error {
		scopedReg, rErr := decoder.NewRegistry(tx)
		if rErr != nil {
			return rErr
		}
		sc, _, _, cErr := scopedReg.CompileAndSaveSchema(context.Background(), decoder.CompileProtoBundleInput{
			ProductID: prod.ID,
			Name:      bundle.TargetSchemaName, Category: bundle.Category, VersionTag: "v1",
			Files: map[string]string{"order.proto": v1}, ProtoIncludeDirs: []string{"."}, AutoActivate: true,
		})
		if cErr != nil {
			return fmt.Errorf("CompileAndSaveSchema: %w", cErr)
		}
		if uErr := tx.Model(&bundle).Update("last_schema_id", sc.ID).Error; uErr != nil {
			return uErr
		}
		runner := gitclient.NewMRGateRunner(tx, scopedReg, nil)
		_, mErr := runner.CreateAndExecuteBundleRun(context.Background(), gitclient.MRExecuteInput{
			Repo: &repo, Bundle: &bundle, MRIID: 22, EventPhase: models.MREventPhaseGate,
			MRTitle: "sc22 break", SourceBranch: "feat", TargetBranch: "main", HeadCommitSHA: "sc22sha",
			PatchFiles: []gitclient.MRPatchFile{{ChangeType: gitclient.MRChangeModified, NewPath: "proto/order.proto", Content: v2}},
		})
		if mErr != nil {
			return fmt.Errorf("MRGateRunner: %w", mErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(mrNotes) != 1 || !strings.Contains(mrNotes[0], "该服务当前在 1 个环境由 1 个物理进程发布、被 1 个消费方进程订阅") {
		t.Fatalf("SC-22 MR 影响面应排除 PRIVATE 为 1/1/1，实际: %v", mrNotes)
	}
}

func TestClaimMultiInstanceAndDispatchHTTP_ADR34(t *testing.T) {
	if os.Getenv("TEST_DB_DSN") == "" {
		t.Skip("TEST_DB_DSN 未配置，跳过隔离集成测试")
	}

	r, db := setupRouterAndDB(t)
	admin := createTestUserInDB(t, db, "adr34_admin", config.AdminRole)
	normal := createTestUserInDB(t, db, "adr34_dev", "developer")
	adminTok := generateTestJWT(t, admin)
	normalTok := generateTestJWT(t, normal)

	prod := models.PlatformArchElement{Identifier: "ADR34_PROD", NameCn: "ADR34产品", NameEn: "ADR34_PROD", Type: models.ArchElemTypeProduct}
	_ = db.Create(&prod).Error
	sub := models.PlatformArchElement{Identifier: "ADR34_SUB", NameCn: "ADR34子系统", NameEn: "ADR34_SUB", Type: models.ArchElemTypeSubsystem, ParentID: &prod.ID}
	_ = db.Create(&sub).Error
	fg := models.PlatformArchElement{Identifier: "ADR34_FG", NameCn: "ADR34分组", NameEn: "ADR34_FG", Type: models.ArchElemTypeGroup, ParentID: &sub.ID}
	_ = db.Create(&fg).Error
	pg := models.ArchProcessGroup{ProductID: prod.ID, Code: "ADR34_PG", Name: "ADR34进程组"}
	_ = db.Create(&pg).Error
	ap1 := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pg.ID), Code: "ap-adr34-1", Name: "进程1", Lifecycle: models.ArchProcLifecycleConfirmed}
	ap2 := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pg.ID), Code: "ap-adr34-2", Name: "进程2", Lifecycle: models.ArchProcLifecycleConfirmed}
	apCons := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pg.ID), Code: "ap-adr34-cons", Name: "消费进程", Lifecycle: models.ArchProcLifecycleConfirmed}
	_ = db.Create(&ap1).Error
	_ = db.Create(&ap2).Error
	_ = db.Create(&apCons).Error

	libMod := models.PlatformArchElement{Identifier: "adr34-lib", NameCn: "ADR34契约库", NameEn: "adr34-lib", Type: models.ArchElemTypeModule, ParentID: &fg.ID}
	mod1 := models.PlatformArchElement{Identifier: "adr34-m1", NameCn: "实现模块1", NameEn: "adr34-m1", Type: models.ArchElemTypeModule, ParentID: &fg.ID}
	mod2 := models.PlatformArchElement{Identifier: "adr34-m2", NameCn: "实现模块2", NameEn: "adr34-m2", Type: models.ArchElemTypeModule, ParentID: &fg.ID}
	modCons := models.PlatformArchElement{Identifier: "adr34-cons", NameCn: "消费模块", NameEn: "adr34-cons", Type: models.ArchElemTypeModule, ParentID: &fg.ID}
	_ = db.Create(&libMod).Error
	_ = db.Create(&mod1).Error
	_ = db.Create(&mod2).Error
	_ = db.Create(&modCons).Error
	_ = db.Create(&models.ArchProfile{ProductID: prod.ID, ArchElementID: libMod.ID, ElementType: models.ArchElemTypeModule, ModuleKind: models.ModuleKindContractLib, Status: models.ArchProfileStatusActive, CachedIdentifier: libMod.Identifier, CachedName: libMod.NameCn}).Error
	_ = db.Create(&models.ModuleProcessBinding{ProductID: prod.ID, ModuleElementID: mod1.ID, ArchProcessID: ap1.ID, BindingSource: models.BindingSourceManual, Confidence: models.BindingConfidenceHigh}).Error
	_ = db.Create(&models.ModuleProcessBinding{ProductID: prod.ID, ModuleElementID: mod2.ID, ArchProcessID: ap2.ID, BindingSource: models.BindingSourceManual, Confidence: models.BindingConfidenceHigh}).Error
	_ = db.Create(&models.ModuleProcessBinding{ProductID: prod.ID, ModuleElementID: modCons.ID, ArchProcessID: apCons.ID, BindingSource: models.BindingSourceManual, Confidence: models.BindingConfidenceHigh}).Error

	agt := models.Agent{ProductID: prod.ID, Name: "agt-adr34", Endpoint: "http://127.0.0.1:19191", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	_ = db.Create(&agt).Error
	proc1 := models.Process{AgentID: agt.ID, ArchProcessID: ap1.ID, EffectiveListenPort: 19101}
	proc2 := models.Process{AgentID: agt.ID, ArchProcessID: ap2.ID, EffectiveListenPort: 19102}
	procCons := models.Process{AgentID: agt.ID, ArchProcessID: apCons.ID, EffectiveListenPort: 19103}
	_ = db.Create(&proc1).Error
	_ = db.Create(&proc2).Error
	_ = db.Create(&procCons).Error

	svc1 := models.ModuleService{ProductID: prod.ID, ServiceName: "adr34.v1.PaySvc-WeChat", ProtoServiceName: "adr34.v1.PaySvc", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	svc2 := models.ModuleService{ProductID: prod.ID, ServiceName: "adr34.v1.PaySvc-Alipay", ProtoServiceName: "adr34.v1.PaySvc", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	if err := db.Create(&svc1).Error; err != nil {
		t.Fatalf("create svc1: %v", err)
	}
	if err := db.Create(&svc2).Error; err != nil {
		t.Fatalf("create svc2: %v", err)
	}
	_ = db.Create(&models.ServicePlacement{AgentID: agt.ID, ProcessID: proc1.ID, ArchProcessID: ap1.ID, ModuleServiceID: svc1.ID, Status: models.PlacementStatusActive}).Error
	_ = db.Create(&models.ServicePlacement{AgentID: agt.ID, ProcessID: proc2.ID, ArchProcessID: ap2.ID, ModuleServiceID: svc2.ID, Status: models.PlacementStatusActive}).Error
	_ = db.Create(&models.ProcessDependency{AgentID: agt.ID, ConsumerProcessID: procCons.ID, ConsumerArchProcessID: apCons.ID, ServiceName: svc1.ServiceName, ServiceID: &svc1.ID, Status: models.PlacementStatusActive}).Error

	prodHeader := fmt.Sprintf("%d", prod.ID)
	postJSON := func(path, tok string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("X-Product-Id", prodHeader)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 1. 查询收件箱应存在 1 张 MULTI_INSTANCE_CONTRACT 聚合卡片
	reqInbox := httptest.NewRequest(http.MethodGet, "/api/arch/inbox?kind=MULTI_INSTANCE_CONTRACT", nil)
	reqInbox.Header.Set("Authorization", "Bearer "+adminTok)
	reqInbox.Header.Set("X-Product-Id", prodHeader)
	wInbox := httptest.NewRecorder()
	r.ServeHTTP(wInbox, reqInbox)
	if wInbox.Code != http.StatusOK || !strings.Contains(wInbox.Body.String(), "adr34.v1.PaySvc") {
		t.Fatalf("收件箱应包含聚合卡片: code=%d body=%s", wInbox.Code, wInbox.Body.String())
	}

	// 2. 非管理员返回 403
	if w := postJSON("/api/arch/services/claim-multi-instance", normalTok, map[string]any{
		"proto_service_name": "adr34.v1.PaySvc",
		"definer_module_id":  libMod.ID,
		"items":              []map[string]any{{"service_id": svc1.ID, "module_id": mod1.ID, "impl_key": "wechat"}},
	}); w.Code != http.StatusForbidden {
		t.Fatalf("非管理员期望 403，实际 %d", w.Code)
	}

	// 3. I4 放置错配返回 422 CLAIM_PLACEMENT_MISMATCH
	if w := postJSON("/api/arch/services/claim-multi-instance", adminTok, map[string]any{
		"proto_service_name": "adr34.v1.PaySvc",
		"definer_module_id":  libMod.ID,
		"items":              []map[string]any{{"service_id": svc1.ID, "module_id": mod2.ID, "impl_key": "wechat"}},
	}); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "CLAIM_PLACEMENT_MISMATCH") {
		t.Fatalf("I4 错配期望 422 CLAIM_PLACEMENT_MISMATCH，实际 %d body=%s", w.Code, w.Body.String())
	}

	// 4. 合法批量归并认领 -> 200
	wOK := postJSON("/api/arch/services/claim-multi-instance", adminTok, map[string]any{
		"proto_service_name":             "adr34.v1.PaySvc",
		"definer_module_id":              libMod.ID,
		"convert_dependents_to_dispatch": true,
		"items": []map[string]any{
			{"service_id": svc1.ID, "module_id": mod1.ID, "impl_key": "wechat"},
			{"service_id": svc2.ID, "module_id": mod2.ID, "impl_key": "alipay"},
		},
	})
	if wOK.Code != http.StatusOK {
		t.Fatalf("claim-multi-instance 期望 200，实际 %d body=%s", wOK.Code, wOK.Body.String())
	}

	// 5. 对已归并契约上的建议执行 DISPATCH 裁决 -> 200
	wDec := postJSON("/api/arch/dependency-suggestions/decide", adminTok, map[string]any{
		"consumer_arch_process_id": apCons.ID,
		"service_id":               svc1.ID,
		"decision":                 "APPROVE",
		"decision_scope":           "DISPATCH",
		"consumer_module_id":       modCons.ID,
	})
	if wDec.Code != http.StatusOK || !strings.Contains(wDec.Body.String(), "APPROVED") {
		t.Fatalf("DISPATCH 裁决期望 200，实际 %d body=%s", wDec.Code, wDec.Body.String())
	}
	var cnt int64
	db.Model(&models.ModuleDependency{}).Where("consumer_element_id = ? AND contract_id IS NOT NULL", modCons.ID).Count(&cnt)
	if cnt != 1 {
		t.Fatalf("消费模块应建立 1 条 DISPATCH 依赖，实际 %d", cnt)
	}
}
