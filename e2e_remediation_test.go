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
	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/dashboard"
	"code-contract/internal/server/remediation"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
)

func TestE2E_SC38_ProtoSourceRemediation_PlanApproveApplyVerify(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB 失败: %v", err)
	}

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
	// 清空 subA 的 owner_id 专门检验沿产品祖先链继承责任人
	db.Model(&models.PlatformArchElement{}).Where("id = ?", treeA.Subsystem.ID).Update("owner_id", nil)

	treeB, err := models.SeedTestProductTree(db, "SC38_B", &ownerBID)
	if err != nil {
		t.Fatalf("SeedTestProductTree B 失败: %v", err)
	}
	pidA, subA := treeA.Product.ID, treeA.Subsystem.ID
	pidB, subB := treeB.Product.ID, treeB.Subsystem.ID

	repoA := models.GitRepo{
		ProductID: &pidA, SubsystemElementID: &subA, PlatformRepoID: 5001,
		SubsystemSlug: "sub-a", Name: "order-svc", RepoURL: "https://git.example.internal/a/order-svc.git",
		DefaultBranch: "main", LastSyncCommit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SyncEnabled: true,
	}
	repoUnassigned := models.GitRepo{
		ProductID: &pidA, SubsystemElementID: nil, PlatformRepoID: 5002,
		SubsystemSlug: "_unassigned", Name: "unassigned-svc", RepoURL: "https://git.example.internal/a/unassigned-svc.git",
		DefaultBranch: "main", LastSyncCommit: "cccccccccccccccccccccccccccccccccccccccc", SyncEnabled: true,
	}
	repoB := models.GitRepo{
		ProductID: &pidB, SubsystemElementID: &subB, PlatformRepoID: 5003,
		SubsystemSlug: "sub-b", Name: "pay-svc", RepoURL: "https://git.example.internal/b/pay-svc.git",
		DefaultBranch: "main", LastSyncCommit: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", SyncEnabled: true,
	}
	db.Create(&repoA)
	db.Create(&repoUnassigned)
	db.Create(&repoB)

	bA := models.GitProtoBundle{ProductID: pidA, GitRepoID: repoA.ID, BundleName: "default", TargetSchemaName: "order-svc"}
	bU := models.GitProtoBundle{ProductID: pidA, GitRepoID: repoUnassigned.ID, BundleName: "default", TargetSchemaName: "unassigned-svc"}
	bB := models.GitProtoBundle{ProductID: pidB, GitRepoID: repoB.ID, BundleName: "default", TargetSchemaName: "pay-svc"}
	db.Create(&bA)
	db.Create(&bU)
	db.Create(&bB)

	db.Create(&models.ProtoFile{GitRepoID: repoA.ID, BundleID: bA.ID, TargetSchemaName: "order-svc", FilePath: "order.proto", RepoFilePath: "order.proto"})
	db.Create(&models.ProtoFile{GitRepoID: repoUnassigned.ID, BundleID: bU.ID, TargetSchemaName: "unassigned-svc", FilePath: "u.proto", RepoFilePath: "u.proto"})
	db.Create(&models.ProtoFile{GitRepoID: repoB.ID, BundleID: bB.ID, TargetSchemaName: "pay-svc", FilePath: "pay.proto", RepoFilePath: "pay.proto"})

	// order.proto 同时触发 REM-L1-001 (BOM) + REM-L1-002 (CRLF) + REM-L1-003 (缺失 syntax)
	origOrderBytes := []byte("\xEF\xBB\xBFpackage order.v1;\r\nmessage Order { optional int32 id = 1; }\r\n")
	writeRaw := func(pid uint, sub, repoName, rel string, data []byte) {
		p := filepath.Join(config.AppConfig.Storage.GetProductProtosDir(pid), "raw", sub, repoName, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0755)
		_ = os.WriteFile(p, data, 0644)
	}
	writeRaw(pidA, "sub-a", "order-svc", "order.proto", origOrderBytes)
	writeRaw(pidA, "_unassigned", "unassigned-svc", "u.proto", origOrderBytes)
	writeRaw(pidB, "sub-b", "pay-svc", "pay.proto", []byte("package pay.v1;\r\nmessage Pay { optional int32 id = 1; }\r\n"))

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
	if len(genAResp.Plans) != 1 || len(genAResp.SkippedUnassignedRepoIDs) != 1 || genAResp.SkippedUnassignedRepoIDs[0] != repoUnassigned.ID {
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

	// 3. 局外人审阅被拒 403；祖先链负责人 ownerA 部分批准 (001+003) 并拒绝+豁免 (002)，冻结确认单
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
		"order.proto": patchedBytes,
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
	writeRaw(pidA, "sub-a", "order-svc", "order.proto", patchedBytes)
	db.Model(&models.GitRepo{}).Where("id = ?", repoA.ID).Update("last_sync_commit", mergeCommit)
	reGen, err := remediation.GeneratePlans(context.Background(), db, remediation.GenerateRequest{
		ProductID:    pidA,
		Wave:         models.RemediationWave1,
		GitRepoIDs:   []uint64{repoA.ID},
		ForceRefresh: true,
		Config:       &config.AppConfig,
	})
	if err != nil {
		t.Fatalf("重生成计划失败: %v", err)
	}
	if len(reGen.Plans) != 0 {
		t.Fatalf("已核销且已豁免 CRLF 后重扫描不应再生成冗余整改计划，实得 %d 份", len(reGen.Plans))
	}
}
