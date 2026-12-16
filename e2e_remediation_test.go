package contract_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	commonAuth "code-common/backend/auth"
	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/dashboard"
	"code-contract/internal/server/gitclient"
	"code-contract/internal/server/remediation"
	"code-contract/internal/testutil"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestE2E_SC38_ProtoSourceRemediation_PlanApproveApplyVerify(t *testing.T) {
	db := testutil.SetupContractDB(t)

	origDB := models.DB
	origCfg := config.AppConfig
	t.Cleanup(func() {
		models.DB = origDB
		config.AppConfig = origCfg
	})
	models.DB = db

	tmpProtos := t.TempDir()
	config.AppConfig = config.Config{
		Auth: config.AuthSection{
			JWTSecret: "sc38-e2e-jwt-secret-key-0123456789",
		},
		Storage: config.StorageSection{
			ProtosDir: tmpProtos,
		},
	}

	// 1. 准备用户与双产品架构树 + UNASSIGNED 孤立仓库
	adminRoles, _ := json.Marshal([]string{config.AdminRole})
	devRoles, _ := json.Marshal([]string{"developer"})
	adminUser := models.User{Username: "sc38_admin", Name: "管理员", Email: "sc38_admin@example.com", IsActive: true, Roles: datatypes.JSON(adminRoles)}
	ownerA := models.User{Username: "sc38_owner_a", Name: "产品A负责人", Email: "sc38_owner_a@example.com", IsActive: true, Roles: datatypes.JSON(devRoles)}
	ownerB := models.User{Username: "sc38_owner_b", Name: "产品B负责人", Email: "sc38_owner_b@example.com", IsActive: true, Roles: datatypes.JSON(devRoles)}
	outsider := models.User{Username: "sc38_outsider", Name: "局外人", Email: "sc38_out@example.com", IsActive: true, Roles: datatypes.JSON(devRoles)}
	for _, u := range []*models.User{&adminUser, &ownerA, &ownerB, &outsider} {
		if err := db.Create(u).Error; err != nil {
			t.Fatalf("创建测试用户失败: %v", err)
		}
	}

	genJWT := func(u models.User, isAdmin bool) string {
		roles := []string{"developer"}
		if isAdmin {
			roles = []string{config.AdminRole}
		}
		tok, err := commonAuth.GenerateToken(u.ID, u.Username, u.Email, u.Name, isAdmin, roles, config.AppConfig.Auth.JWTSecret, time.Hour)
		if err != nil {
			t.Fatalf("GenerateToken 失败: %v", err)
		}
		return tok
	}
	adminJWT := genJWT(adminUser, true)
	ownerAJWT := genJWT(ownerA, false)
	outsiderJWT := genJWT(outsider, false)

	ownerAID, ownerBID := ownerA.ID, ownerB.ID
	treeA, err := models.SeedTestProductTree(db, "SC38_A", &ownerAID)
	if err != nil {
		t.Fatalf("SeedTestProductTree A 失败: %v", err)
	}
	// 清空 subA 的 owner_id 验证按模块负责人授权
	db.Model(&models.PlatformArchElement{}).Where("id = ?", treeA.Subsystem.ID).Update("owner_id", nil)

	treeB, err := models.SeedTestProductTree(db, "SC38_B", &ownerBID)
	if err != nil {
		t.Fatalf("SeedTestProductTree B 失败: %v", err)
	}
	pidA, subA := treeA.Product.ID, treeA.Subsystem.ID
	pidB, subB := treeB.Product.ID, treeB.Subsystem.ID
	verA := testutil.EnsureDefaultVersion(t, db, pidA)
	verB := testutil.EnsureDefaultVersion(t, db, pidB)

	repoA := models.GitRepo{
		VersionID: verA.ID, ProductID: &pidA, SubsystemElementID: &subA, PlatformRepoID: 5001,
		SubsystemSlug: "sub-a", Name: "order-svc", RepoURL: "https://git.example.internal/a/order-svc.git",
		DefaultBranch: "main", LastSyncCommit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SyncEnabled: true,
	}
	repoUnassigned := models.GitRepo{
		VersionID: verA.ID, ProductID: &pidA, SubsystemElementID: nil, PlatformRepoID: 5002,
		SubsystemSlug: "_unassigned", Name: "unassigned-svc", RepoURL: "https://git.example.internal/a/unassigned-svc.git",
		DefaultBranch: "main", LastSyncCommit: "cccccccccccccccccccccccccccccccccccccccc", SyncEnabled: true,
	}
	repoB := models.GitRepo{
		VersionID: verB.ID, ProductID: &pidB, SubsystemElementID: &subB, PlatformRepoID: 5003,
		SubsystemSlug: "sub-b", Name: "pay-svc", RepoURL: "https://git.example.internal/b/pay-svc.git",
		DefaultBranch: "main", LastSyncCommit: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", SyncEnabled: true,
	}
	if err := db.Create(&repoA).Error; err != nil {
		t.Fatalf("创建 repoA 失败: %v", err)
	}
	if err := db.Create(&repoUnassigned).Error; err != nil {
		t.Fatalf("创建 repoUnassigned 失败: %v", err)
	}
	if err := db.Create(&repoB).Error; err != nil {
		t.Fatalf("创建 repoB 失败: %v", err)
	}

	testutil.BindGovernanceRepo(t, db, repoA, treeA.Module.ID)
	testutil.BindGovernanceRepo(t, db, repoB, treeB.Module.ID)
	bA := models.GitProtoBundle{VersionID: verA.ID, ProductID: pidA, GitRepoID: repoA.ID, BundleName: "default", TargetSchemaName: "order-svc"}
	bU := models.GitProtoBundle{VersionID: verA.ID, ProductID: pidA, GitRepoID: repoUnassigned.ID, BundleName: "default", TargetSchemaName: "unassigned-svc"}
	bB := models.GitProtoBundle{VersionID: verB.ID, ProductID: pidB, GitRepoID: repoB.ID, BundleName: "default", TargetSchemaName: "pay-svc"}
	if err := db.Create(&bA).Error; err != nil {
		t.Fatalf("创建 bA 失败: %v", err)
	}
	if err := db.Create(&bU).Error; err != nil {
		t.Fatalf("创建 bU 失败: %v", err)
	}
	if err := db.Create(&bB).Error; err != nil {
		t.Fatalf("创建 bB 失败: %v", err)
	}

	db.Create(&models.ProtoFile{GitRepoID: repoA.ID, BundleID: bA.ID, TargetSchemaName: "order-svc", FilePath: "OrderMsg.proto", RepoFilePath: "OrderMsg.proto"})
	db.Create(&models.ProtoFile{GitRepoID: repoUnassigned.ID, BundleID: bU.ID, TargetSchemaName: "unassigned-svc", FilePath: "UnassignedMsg.proto", RepoFilePath: "UnassignedMsg.proto"})
	db.Create(&models.ProtoFile{GitRepoID: repoB.ID, BundleID: bB.ID, TargetSchemaName: "pay-svc", FilePath: "PayMsg.proto", RepoFilePath: "PayMsg.proto"})

	// OrderMsg.proto 同时触发 REM-L1-001 (BOM) + REM-L1-002 (CRLF) + REM-L1-003 (缺失 syntax)
	origOrderBytes := []byte("\xEF\xBB\xBFpackage po.order.core;\r\n// 订单消息\r\nmessage Order { optional int32 id = 1; }\r\n")
	writeRaw := func(pid, vid uint, sub, repoName, rel string, data []byte) {
		p := filepath.Join(config.AppConfig.Storage.GetVersionProtosDir(pid, vid), "raw", sub, repoName, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatalf("创建目录失败 %s: %v", filepath.Dir(p), err)
		}
		if err := os.WriteFile(p, data, 0644); err != nil {
			t.Fatalf("写入文件失败 %s: %v", p, err)
		}
	}
	writeRaw(pidA, verA.ID, "sub-a", "order-svc", "OrderMsg.proto", origOrderBytes)
	writeRaw(pidA, verA.ID, "_unassigned", "unassigned-svc", "UnassignedMsg.proto", origOrderBytes)
	writeRaw(pidB, verB.ID, "sub-b", "pay-svc", "PayMsg.proto", []byte("package po.pay.core;\r\n// 支付消息\r\nmessage Pay { optional int32 id = 1; }\r\n"))

	gin.SetMode(gin.TestMode)
	r := gin.New()
	handlers.RegisterAPIRoutes(r)

	doReq := func(method, path, jwtTok, remTok string, pid uint, body any) *httptest.ResponseRecorder {
		var rd *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rd = bytes.NewReader(raw)
		} else {
			rd = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rd)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if jwtTok != "" {
			req.Header.Set("Authorization", "Bearer "+jwtTok)
		}
		if remTok != "" {
			req.Header.Set("X-Remediation-Token", remTok)
		}
		if pid > 0 {
			req.Header.Set("X-Product-Id", fmt.Sprintf("%d", pid))
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 2. 轮换产品 A 专用 X-Remediation-Token 并生成计划（跳过 UNASSIGNED，生成 REMEDIATION_PLAN_GENERATED 通知）
	wRot := doReq(http.MethodPost, "/api/admin/remediation-token/rotate", adminJWT, "", pidA, map[string]any{})
	if wRot.Code != http.StatusOK {
		t.Fatalf("轮换 Token 失败: %d %s", wRot.Code, wRot.Body.String())
	}
	var rotResp struct {
		RemediationToken string `json:"remediation_token"`
	}
	_ = json.Unmarshal(wRot.Body.Bytes(), &rotResp)

	wGenA := doReq(http.MethodPost, "/api/remediation/plans/generate", adminJWT, "", pidA, map[string]any{"wave": "WAVE_1"})
	if wGenA.Code != http.StatusOK {
		t.Fatalf("生成产品 A 计划失败: %d %s", wGenA.Code, wGenA.Body.String())
	}
	var genAResp remediation.GenerateResult
	_ = json.Unmarshal(wGenA.Body.Bytes(), &genAResp)
	if len(genAResp.Plans) != 1 || len(genAResp.SkippedUnassignedRepoIDs) != 0 || genAResp.TotalCandidateRepos != 1 {
		t.Fatalf("产品 A 生成结果或跳过未归属仓异常: %+v", genAResp)
	}
	planA := genAResp.Plans[0]

	wGenB := doReq(http.MethodPost, "/api/remediation/plans/generate", adminJWT, "", pidB, map[string]any{"wave": "WAVE_1"})
	if wGenB.Code != http.StatusOK {
		t.Fatalf("生成产品 B 计划失败: %d %s", wGenB.Code, wGenB.Body.String())
	}
	var genBResp remediation.GenerateResult
	_ = json.Unmarshal(wGenB.Body.Bytes(), &genBResp)
	planB := genBResp.Plans[0]

	// 验证站内通知 REMEDIATION_PLAN_GENERATED 精准投递至 ownerA（含 product_id 与深链）
	var genNotif models.Notification
	if err := db.Where("product_id = ? AND recipient_user_id = ? AND category = ?",
		pidA, ownerA.ID, models.NotifCategoryRemediationGen).First(&genNotif).Error; err != nil {
		t.Fatalf("预期生成 REMEDIATION_PLAN_GENERATED 通知: %v", err)
	}
	expectedLink := fmt.Sprintf("/proto-remediation?plan_id=%s&product_id=%d", planA.PlanID, pidA)
	if genNotif.LinkURL != expectedLink {
		t.Fatalf("通知深链不符: got=%s want=%s", genNotif.LinkURL, expectedLink)
	}

	// 3. 局外人审阅被拒 403；模块负责人 ownerA 部分批准 (001+003) 并拒绝+豁免 (002)，冻结确认单
	wDet := doReq(http.MethodGet, "/api/remediation/plans/"+planA.PlanID, ownerAJWT, "", pidA, nil)
	if wDet.Code != http.StatusOK {
		t.Fatalf("ownerA 拉取计划详情失败: %d %s", wDet.Code, wDet.Body.String())
	}
	var det remediation.RemediationPlanV1
	_ = json.Unmarshal(wDet.Body.Bytes(), &det)

	var decInputs []remediation.DecisionInput
	for _, it := range det.Items {
		if it.RuleID == remediation.RuleIDNormalizeEOLLF {
			decInputs = append(decInputs, remediation.DecisionInput{
				ItemID:        it.ItemID,
				Decision:      models.RemediationDecisionRejected,
				RejectReason:  "保留仓库现有换行符策略",
				AddRepoExempt: true,
				ExemptScope:   "RULE",
			})
		} else {
			decInputs = append(decInputs, remediation.DecisionInput{
				ItemID:   it.ItemID,
				Decision: models.RemediationDecisionApproved,
			})
		}
	}

	wOutDec := doReq(http.MethodPost, "/api/remediation/plans/"+planA.PlanID+"/decisions", outsiderJWT, "", pidA, map[string]any{"decisions": decInputs})
	if wOutDec.Code != http.StatusForbidden {
		t.Fatalf("局外人审阅应返 403，实得 %d", wOutDec.Code)
	}

	wOwnDec := doReq(http.MethodPost, "/api/remediation/plans/"+planA.PlanID+"/decisions", ownerAJWT, "", pidA, map[string]any{"decisions": decInputs})
	if wOwnDec.Code != http.StatusOK {
		t.Fatalf("ownerA 提交审批结论失败: %d %s", wOwnDec.Code, wOwnDec.Body.String())
	}
	wConfirm := doReq(http.MethodPost, "/api/remediation/plans/"+planA.PlanID+"/confirm", ownerAJWT, "", pidA, nil)
	if wConfirm.Code != http.StatusOK {
		t.Fatalf("ownerA 冻结计划失败: %d %s", wConfirm.Code, wConfirm.Body.String())
	}
	var frozenSnap remediation.RemediationPlanV1
	_ = json.Unmarshal(wConfirm.Body.Bytes(), &frozenSnap)
	if frozenSnap.Status != models.RemediationStatusPartiallyApproved || frozenSnap.ChecksumSHA256 == "" || len(frozenSnap.FileTargets) != 1 {
		t.Fatalf("冻结快照状态或字段异常: %+v", frozenSnap)
	}

	// 4. Token 跨产品隔离 + 独立本地回放验证 expected_final_blob_sha + 幂等回执上报
	wCross := doReq(http.MethodGet, "/api/remediation/plans/"+planB.PlanID, "", rotResp.RemediationToken, pidB, nil)
	if wCross.Code != http.StatusNotFound {
		t.Fatalf("跨产品访问 planB 应返 404，实得 %d", wCross.Code)
	}
	wTokPull := doReq(http.MethodGet, "/api/remediation/plans/"+planA.PlanID, "", rotResp.RemediationToken, pidB, nil)
	if wTokPull.Code != http.StatusOK {
		t.Fatalf("Token 忽略伪造 X-Product-Id 拉取产品 A 确认单应成功，实得 %d %s", wTokPull.Code, wTokPull.Body.String())
	}
	var execPlan remediation.RemediationPlanV1
	_ = json.Unmarshal(wTokPull.Body.Bytes(), &execPlan)

	patchedBytes := append([]byte(nil), origOrderBytes...)
	var itemResults []remediation.ExecutionItemResult
	for _, it := range execPlan.Items {
		if it.Decision != models.RemediationDecisionApproved {
			continue
		}
		nextBytes, aErr := remediation.ApplyPlanItemPatch(patchedBytes, it)
		if aErr != nil {
			t.Fatalf("本地回放应用补丁 %s 失败: %v", it.RuleID, aErr)
		}
		patchedBytes = nextBytes
		itemResults = append(itemResults, remediation.ExecutionItemResult{
			ItemID:   it.ItemID,
			FilePath: it.FilePath,
			Status:   models.RemediationVerifyApplied,
		})
	}
	actualFinalSHA := remediation.ComputeGitBlobSHA(patchedBytes)
	if actualFinalSHA != execPlan.FileTargets[0].ExpectedFinalBlobSHA {
		t.Fatalf("本地应用补丁后 SHA 不一致: got=%s want=%s", actualFinalSHA, execPlan.FileTargets[0].ExpectedFinalBlobSHA)
	}

	execReport := remediation.ExecutionReportV1{
		SchemaVersion:      remediation.ExecutionSchemaVersion,
		ExecutionID:        "exec_sc38_001",
		PlanID:             execPlan.PlanID,
		PlanVersion:        execPlan.PlanVersion,
		Executor:           remediation.ExecutorMeta{Name: "autofix-bot", Version: "1.2.0"},
		StartedAt:          time.Now().UTC(),
		FinishedAt:         time.Now().UTC(),
		Status:             models.RemediationExecMRCreated,
		HeadCommitSHAAtRun: repoA.LastSyncCommit,
		GitBranch:          "chore/proto-remediation-" + execPlan.PlanID,
		MRURL:              "https://git.example.internal/a/order-svc/-/merge_requests/99",
		Summary:            remediation.ExecutionSummary{Applied: len(itemResults)},
		ItemResults:        itemResults,
	}
	wExec1 := doReq(http.MethodPost, "/api/remediation/plans/"+planA.PlanID+"/executions", "", rotResp.RemediationToken, 0, execReport)
	wExec2 := doReq(http.MethodPost, "/api/remediation/plans/"+planA.PlanID+"/executions", "", rotResp.RemediationToken, 0, execReport)
	if wExec1.Code != http.StatusOK || wExec2.Code != http.StatusOK || !strings.Contains(wExec2.Body.String(), `"idempotent":true`) {
		t.Fatalf("ExecutionReport 上报或幂等行为异常: w1=%d w2=%d body=%s", wExec1.Code, wExec2.Code, wExec2.Body.String())
	}

	// 5. 模拟 MR 合入后新 Commit 同步复检 -> 自动核销 VERIFIED + 发送核销通知 + 大盘收敛率 100% 且 40+30+30 不变
	mergeCommit := "dddddddddddddddddddddddddddddddddddddddd"
	verRes, err := remediation.VerifyPlansForRepo(context.Background(), db, pidA, repoA.ID, mergeCommit, map[string][]byte{
		"OrderMsg.proto": patchedBytes,
	})
	if err != nil || len(verRes.VerifiedPlans) != 1 || verRes.VerifiedPlans[0].PlanID != planA.PlanID {
		t.Fatalf("同步复检未能自动核销 planA: res=%+v err=%v", verRes, err)
	}
	if err := remediation.NotifyPlanVerified(context.Background(), db, nil, verRes.VerifiedPlans[0]); err != nil {
		t.Fatalf("NotifyPlanVerified 失败: %v", err)
	}

	var verNotif models.Notification
	if err := db.Where("product_id = ? AND recipient_user_id = ? AND category = ?",
		pidA, ownerA.ID, models.NotifCategoryRemediationVerified).First(&verNotif).Error; err != nil {
		t.Fatalf("预期生成 REMEDIATION_PLAN_VERIFIED 通知: %v", err)
	}

	ovA, err := dashboard.GetOverviewForProduct(context.Background(), db, pidA, nil)
	if err != nil {
		t.Fatalf("GetOverviewForProduct 失败: %v", err)
	}
	rcA := ovA.StaticCompliance.RemediationConvergence
	if rcA == nil || rcA.VerifiedPlanCount != 1 || rcA.ConvergenceRate != 100.0 {
		t.Fatalf("预期大盘整改收敛率 100.0 且核销 1 仓，实得: %+v", rcA)
	}
	if ovA.HealthScore.Total != ovA.HealthScore.ArchSubScore+ovA.HealthScore.AssetSubScore+ovA.HealthScore.RegressionSubScore {
		t.Fatalf("主健康分 40+30+30 公式被篡改: %+v", ovA.HealthScore)
	}

	// 6. 将仓库源码同步更新为已修复版本后再次 force_refresh 生成计划 -> 被豁免的 CRLF (002) 不再重复生成建议
	writeRaw(pidA, verA.ID, "sub-a", "order-svc", "OrderMsg.proto", patchedBytes)
	db.Model(&models.GitRepo{}).Where("id = ?", repoA.ID).Update("last_sync_commit", mergeCommit)
	var reGen *remediation.GenerateResult
	err = models.WithPool(db, pidA, verA.ID, func(tx *gorm.DB) error {
		var genErr error
		reGen, genErr = remediation.GeneratePlans(context.Background(), tx, remediation.GenerateRequest{
			ProductID:    pidA,
			Wave:         models.RemediationWave1,
			GitRepoIDs:   []uint64{repoA.ID},
			ForceRefresh: true,
			Config:       &config.AppConfig,
		})
		return genErr
	})
	if err != nil {
		t.Fatalf("重生成计划失败: %v", err)
	}
	if len(reGen.Plans) != 0 {
		t.Fatalf("已核销且已豁免 CRLF 后重扫描不应再生成冗余整改计划，实得 %d 份", len(reGen.Plans))
	}
	if reGen.TotalCandidateRepos != 1 || reGen.SkippedCleanCount != 1 || reGen.CreatedCount != 0 {
		t.Fatalf("重扫描合标仓分项统计异常: %+v", reGen)
	}
}

func TestE2E_GeneratePlans_AfterAlignPlatformRepositories(t *testing.T) {
	db := testutil.SetupContractDB(t)

	origDB := models.DB
	origCfg := config.AppConfig
	t.Cleanup(func() {
		models.DB = origDB
		config.AppConfig = origCfg
	})
	models.DB = db

	tmpProtos := t.TempDir()
	config.AppConfig = config.Config{
		Auth: config.AuthSection{
			JWTSecret: "align-gen-e2e-jwt-secret-key-0123456",
		},
		Storage: config.StorageSection{
			ProtosDir: tmpProtos,
		},
	}

	tree, err := models.SeedTestProductTree(db, "ALIGN_E2E", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree 失败: %v", err)
	}
	pid := tree.Product.ID
	subID := tree.Subsystem.ID
	ver := testutil.EnsureDefaultVersion(t, db, pid)

	// 1. 往平台 repositories 插入 4 个活跃仓：
	//    - repo1: 绑定子系统，含 L1 违规 proto
	//    - repo2: 绑定子系统，proto 已合标
	//    - repo3: 绑定子系统，无 proto 文件
	//    - repo4: 未绑定子系统 (subsystem_id IS NULL)
	plat1 := models.Repository{Name: "e2e-dirty-repo", URL: "http://git.example.com/a/dirty.git", Branch: "main", ServiceGroup: "sub", SubsystemID: &subID, IsActive: true}
	plat2 := models.Repository{Name: "e2e-clean-repo", URL: "http://git.example.com/a/clean.git", Branch: "main", ServiceGroup: "sub", SubsystemID: &subID, IsActive: true}
	plat3 := models.Repository{Name: "e2e-noproto-repo", URL: "http://git.example.com/a/noproto.git", Branch: "main", ServiceGroup: "sub", SubsystemID: &subID, IsActive: true}
	plat4 := models.Repository{Name: "e2e-unassigned-repo", URL: "http://git.example.com/a/unassigned.git", Branch: "main", ServiceGroup: "sub", SubsystemID: nil, IsActive: true}
	for _, p := range []*models.Repository{&plat1, &plat2, &plat3, &plat4} {
		if err := db.Create(p).Error; err != nil {
			t.Fatalf("创建平台仓 %s 失败: %v", p.Name, err)
		}
	}

	for nodeID, repoID := range map[uint]uint{tree.Subsystem.ID: plat1.ID, tree.Group.ID: plat2.ID, tree.Module.ID: plat3.ID} {
		if err := db.Model(&models.PlatformArchElement{}).Where("id = ?", nodeID).Update("repo_id", repoID).Error; err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	created, _, _, err := gitclient.AlignPlatformRepositories(ctx, db)
	if err != nil {
		t.Fatalf("AlignPlatformRepositories 失败: %v", err)
	}
	if created != 3 {
		t.Fatalf("预期只对齐树上 3 仓，实得 %d", created)
	}

	var grDirty, grClean models.GitRepo
	if err := db.Where("platform_repo_id = ?", plat1.ID).First(&grDirty).Error; err != nil {
		t.Fatalf("查询 grDirty 失败: %v", err)
	}
	if err := db.Where("platform_repo_id = ?", plat2.ID).First(&grClean).Error; err != nil {
		t.Fatalf("查询 grClean 失败: %v", err)
	}
	if grDirty.SubsystemElementID == nil || *grDirty.SubsystemElementID != subID {
		t.Fatalf("AlignPlatformRepositories 未写入 subsystem_element_id: %v", grDirty.SubsystemElementID)
	}

	db.Model(&models.GitRepo{}).Where("id = ?", grDirty.ID).Update("last_sync_commit", "1111111111111111111111111111111111111111")
	db.Model(&models.GitRepo{}).Where("id = ?", grClean.ID).Update("last_sync_commit", "2222222222222222222222222222222222222222")

	bDirty := models.GitProtoBundle{VersionID: ver.ID, ProductID: pid, GitRepoID: grDirty.ID, BundleName: "default", TargetSchemaName: "e2e-dirty-repo"}
	bClean := models.GitProtoBundle{VersionID: ver.ID, ProductID: pid, GitRepoID: grClean.ID, BundleName: "default", TargetSchemaName: "e2e-clean-repo"}
	if err := db.Create(&bDirty).Error; err != nil {
		t.Fatalf("创建 bDirty 失败: %v", err)
	}
	if err := db.Create(&bClean).Error; err != nil {
		t.Fatalf("创建 bClean 失败: %v", err)
	}

	pfDirty := models.ProtoFile{
		GitRepoID: grDirty.ID, BundleID: bDirty.ID, TargetSchemaName: "e2e-dirty-repo",
		FilePath: "DirtyMsg.proto", RepoFilePath: "DirtyMsg.proto",
	}
	pfClean := models.ProtoFile{
		GitRepoID: grClean.ID, BundleID: bClean.ID, TargetSchemaName: "e2e-clean-repo",
		FilePath: "CleanMsg.proto", RepoFilePath: "CleanMsg.proto",
	}
	if err := db.Create(&pfDirty).Error; err != nil {
		t.Fatalf("创建 pfDirty 失败: %v", err)
	}
	if err := db.Create(&pfClean).Error; err != nil {
		t.Fatalf("创建 pfClean 失败: %v", err)
	}

	nowUTC := time.Now().UTC()
	vDirty := models.ProtoFileVersion{
		ProtoFileID:    pfDirty.ID,
		Version:        1,
		ContentSHA256:  "hash_dirty",
		ContentText:    "syntax = \"proto2\";\npackage po.e2e.dirty;\n// 脏消息\nmessage M { optional int32 id = 1; }\n",
		RawContentText: "\xEF\xBB\xBFpackage po.e2e.dirty;\r\n// 脏消息\r\nmessage M { optional int32 id = 1; }\r\n",
		CommittedAt:    nowUTC,
	}
	vClean := models.ProtoFileVersion{
		ProtoFileID:    pfClean.ID,
		Version:        1,
		ContentSHA256:  "hash_clean",
		ContentText:    "syntax = \"proto2\";\npackage po.e2e.clean;\n// 合标消息\nmessage C { optional int32 id = 1; }\n",
		RawContentText: "syntax = \"proto2\";\npackage po.e2e.clean;\n// 合标消息\nmessage C { optional int32 id = 1; }\n",
		CommittedAt:    nowUTC,
	}
	if err := db.Create(&vDirty).Error; err != nil {
		t.Fatalf("创建 vDirty 失败: %v", err)
	}
	if err := db.Create(&vClean).Error; err != nil {
		t.Fatalf("创建 vClean 失败: %v", err)
	}
	db.Model(&pfDirty).Update("latest_version_id", vDirty.ID)
	db.Model(&pfClean).Update("latest_version_id", vClean.ID)

	// 2. 首次生成：应产出 1 份计划（dirty）、无 proto 跳过 1 个（noproto）、合标跳过 1 个（clean），未归属 0 个（plat4 product_id IS NULL）
	res1, err := remediation.GeneratePlans(ctx, db, remediation.GenerateRequest{
		ProductID:   pid,
		Wave:        models.RemediationWave1,
		GeneratedBy: "admin",
		Config:      &config.AppConfig,
	})
	if err != nil {
		t.Fatalf("首次 GeneratePlans 失败: %v", err)
	}
	if res1.TotalCandidateRepos != 3 || res1.CreatedCount != 1 || res1.ReusedCount != 0 ||
		res1.SkippedNoProtoCount != 1 || res1.SkippedCleanCount != 1 || len(res1.SkippedUnassignedRepoIDs) != 0 || len(res1.Plans) != 1 {
		t.Fatalf("首次 GeneratePlans 分类统计不符合预期: %+v", res1)
	}

	// 3. 二次非强制刷新：应复用 1 份、新生成 0 份
	res2, err := remediation.GeneratePlans(ctx, db, remediation.GenerateRequest{
		ProductID:    pid,
		Wave:         models.RemediationWave1,
		ForceRefresh: false,
		GeneratedBy:  "admin",
		Config:       &config.AppConfig,
	})
	if err != nil {
		t.Fatalf("二次 GeneratePlans 失败: %v", err)
	}
	if res2.TotalCandidateRepos != 3 || res2.CreatedCount != 0 || res2.ReusedCount != 1 ||
		res2.SkippedNoProtoCount != 1 || res2.SkippedCleanCount != 1 || len(res2.Plans) != 1 {
		t.Fatalf("二次 GeneratePlans 复用统计不符合预期: %+v", res2)
	}
}
