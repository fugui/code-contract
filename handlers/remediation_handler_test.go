package handlers_test

import (
	"bytes"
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
	"code-contract/internal/server/remediation"
	"code-contract/internal/testutil"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
)

func TestRemediationAPI_TokenIsolation_OwnerChainRBAC_AndExecutionLifecycle(t *testing.T) {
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
			JWTSecret: "remediation-handler-test-secret-012345",
		},
		Storage: config.StorageSection{
			ProtosDir: tmpProtos,
		},
	}

	// 1. 准备用户：管理员、产品 A 祖先链 Owner、产品 B Owner、无权局外人
	adminRoles, _ := json.Marshal([]string{config.AdminRole})
	devRoles, _ := json.Marshal([]string{"developer"})
	adminUser := models.User{Username: "rem_admin", Name: "管理员", Email: "rem_admin@example.com", IsActive: true, Roles: datatypes.JSON(adminRoles)}
	ownerA := models.User{Username: "owner_a", Name: "负责人A", Email: "owner_a@example.com", IsActive: true, Roles: datatypes.JSON(devRoles)}
	ownerB := models.User{Username: "owner_b", Name: "负责人B", Email: "owner_b@example.com", IsActive: true, Roles: datatypes.JSON(devRoles)}
	outsider := models.User{Username: "outsider", Name: "局外人", Email: "outsider@example.com", IsActive: true, Roles: datatypes.JSON(devRoles)}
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

	// 2. 准备双产品架构树（prodA.OwnerID = ownerA.ID -> subA 继承产品祖先链 owner_id；prodB -> subB）
	ownerAID := ownerA.ID
	ownerBID := ownerB.ID
	treeA, err := models.SeedTestProductTree(db, "PROD_A", &ownerAID)
	if err != nil {
		t.Fatalf("SeedTestProductTree A 失败: %v", err)
	}
	// 清空 subA 的直属 OwnerID，验证仅按模块责任人授权
	db.Model(&models.PlatformArchElement{}).Where("id = ?", treeA.Subsystem.ID).Update("owner_id", nil)

	treeB, err := models.SeedTestProductTree(db, "PROD_B", &ownerBID)
	if err != nil {
		t.Fatalf("SeedTestProductTree B 失败: %v", err)
	}

	pidA, subA := treeA.Product.ID, treeA.Subsystem.ID
	pidB, subB := treeB.Product.ID, treeB.Subsystem.ID
	verA := testutil.EnsureDefaultVersion(t, db, pidA)
	verB := testutil.EnsureDefaultVersion(t, db, pidB)

	repoA := models.GitRepo{
		ProductID: &pidA, VersionID: verA.ID, SubsystemElementID: &subA, PlatformRepoID: 3001,
		SubsystemSlug: "sub-a", Name: "svc-a", RepoURL: "https://git.example.internal/a/svc-a.git",
		DefaultBranch: "main", LastSyncCommit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SyncEnabled: true,
	}
	repoB := models.GitRepo{
		ProductID: &pidB, VersionID: verB.ID, SubsystemElementID: &subB, PlatformRepoID: 3002,
		SubsystemSlug: "sub-b", Name: "svc-b", RepoURL: "https://git.example.internal/b/svc-b.git",
		DefaultBranch: "main", LastSyncCommit: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", SyncEnabled: true,
	}
	if err := db.Create(&repoA).Error; err != nil {
		t.Fatalf("创建 repoA 失败: %v", err)
	}
	if err := db.Create(&repoB).Error; err != nil {
		t.Fatalf("创建 repoB 失败: %v", err)
	}
	testutil.BindGovernanceRepo(t, db, repoA, treeA.Module.ID)
	testutil.BindGovernanceRepo(t, db, repoB, treeB.Module.ID)
	bundleA := models.GitProtoBundle{ProductID: pidA, VersionID: verA.ID, GitRepoID: repoA.ID, BundleName: "default", TargetSchemaName: "svc-a"}
	bundleB := models.GitProtoBundle{ProductID: pidB, VersionID: verB.ID, GitRepoID: repoB.ID, BundleName: "default", TargetSchemaName: "svc-b"}
	db.Create(&bundleA)
	db.Create(&bundleB)
	if err := db.Create(&models.ProtoFile{GitRepoID: repoA.ID, BundleID: bundleA.ID, TargetSchemaName: "svc-a", FilePath: "a.proto", RepoFilePath: "a.proto"}).Error; err != nil {
		t.Fatalf("创建 ProtoFile A 失败: %v", err)
	}
	if err := db.Create(&models.ProtoFile{GitRepoID: repoB.ID, BundleID: bundleB.ID, TargetSchemaName: "svc-b", FilePath: "b.proto", RepoFilePath: "b.proto"}).Error; err != nil {
		t.Fatalf("创建 ProtoFile B 失败: %v", err)
	}

	rawA := "\xEF\xBB\xBFpackage a.v1;\nmessage A { optional int32 id = 1; }\n"
	rawB := "package b.v1;\r\nmessage B { optional int32 id = 1; }\r\n"
	pathA := filepath.Join(config.AppConfig.Storage.GetVersionProtosDir(pidA, verA.ID), "raw", "sub-a", "svc-a", "a.proto")
	pathB := filepath.Join(config.AppConfig.Storage.GetVersionProtosDir(pidB, verB.ID), "raw", "sub-b", "svc-b", "b.proto")
	if err := os.MkdirAll(filepath.Dir(pathA), 0755); err != nil {
		t.Fatalf("mkdir pathA: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(pathB), 0755); err != nil {
		t.Fatalf("mkdir pathB: %v", err)
	}
	if err := os.WriteFile(pathA, []byte(rawA), 0644); err != nil {
		t.Fatalf("write pathA: %v", err)
	}
	if err := os.WriteFile(pathB, []byte(rawB), 0644); err != nil {
		t.Fatalf("write pathB: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	handlers.RegisterAPIRoutes(r)

	// 2.1 未携带任何凭据访问 /api/remediation/plans 必返 401
	reqUnauth := httptest.NewRequest(http.MethodGet, "/api/remediation/plans", nil)
	wUnauth := httptest.NewRecorder()
	r.ServeHTTP(wUnauth, reqUnauth)
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("未认证访问整改列表应返 401，实得 %d", wUnauth.Code)
	}

	// 3. 测试分产品 Token 轮换与 /api/admin/settings 状态回显
	wRotA := doProdReq(r, http.MethodPost, "/api/admin/remediation-token/rotate", adminJWT, pidA, map[string]any{})
	if wRotA.Code != http.StatusOK {
		t.Fatalf("轮换产品 A Token 失败: %d %s", wRotA.Code, wRotA.Body.String())
	}
	var rotAResp struct {
		ProductID        uint   `json:"product_id"`
		RemediationToken string `json:"remediation_token"`
		TokenHint        string `json:"token_hint"`
	}
	_ = json.Unmarshal(wRotA.Body.Bytes(), &rotAResp)
	if !strings.HasPrefix(rotAResp.RemediationToken, "rem_") || rotAResp.ProductID != pidA {
		t.Fatalf("轮换产品 A Token 响应异常: %+v", rotAResp)
	}

	wSetA := doProdReq(r, http.MethodGet, "/api/admin/settings", adminJWT, pidA, nil)
	if wSetA.Code != http.StatusOK || !strings.Contains(wSetA.Body.String(), `"remediation_token_configured":true`) {
		t.Fatalf("settings 应回显 remediation_token_configured=true: %d %s", wSetA.Code, wSetA.Body.String())
	}
	wSetB := doProdReq(r, http.MethodGet, "/api/admin/settings", adminJWT, pidB, nil)
	if wSetB.Code != http.StatusOK || !strings.Contains(wSetB.Body.String(), `"remediation_token_configured":false`) {
		t.Fatalf("产品 B 未配置 Token 时应回显 false: %d %s", wSetB.Code, wSetB.Body.String())
	}

	// 4. 管理员在产品 A 与 B 生成整改计划（普通用户触发返 403）
	wForbiddenGen := doProdReq(r, http.MethodPost, "/api/remediation/plans/generate", ownerAJWT, pidA, map[string]any{})
	if wForbiddenGen.Code != http.StatusForbidden {
		t.Fatalf("普通用户生成整改计划应返 403，实得 %d", wForbiddenGen.Code)
	}
	wGenA := doProdReq(r, http.MethodPost, "/api/remediation/plans/generate", adminJWT, pidA, map[string]any{"wave": "WAVE_1"})
	if wGenA.Code != http.StatusOK {
		t.Fatalf("生成产品 A 计划失败: %d %s", wGenA.Code, wGenA.Body.String())
	}
	var genAResp struct {
		Plans []models.RemediationPlan `json:"plans"`
	}
	_ = json.Unmarshal(wGenA.Body.Bytes(), &genAResp)
	if len(genAResp.Plans) != 1 {
		t.Fatalf("预期产品 A 生成 1 份计划，实得 %d", len(genAResp.Plans))
	}
	planA := genAResp.Plans[0]

	wGenB := doProdReq(r, http.MethodPost, "/api/remediation/plans/generate", adminJWT, pidB, map[string]any{"wave": "WAVE_1"})
	if wGenB.Code != http.StatusOK {
		t.Fatalf("生成产品 B 计划失败: %d %s", wGenB.Code, wGenB.Body.String())
	}
	var genBResp struct {
		Plans []models.RemediationPlan `json:"plans"`
	}
	_ = json.Unmarshal(wGenB.Body.Bytes(), &genBResp)
	planB := genBResp.Plans[0]

	// 5. 局外人审批或冻结应返 403；模块负责人 ownerA 可批复并冻结，非确认单冻结前执行器 Token 无权拉取
	wGetPlanA := doProdReq(r, http.MethodGet, "/api/remediation/plans/"+planA.PlanID, ownerAJWT, pidA, nil)
	if wGetPlanA.Code != http.StatusOK {
		t.Fatalf("ownerA 读取计划详情失败: %d %s", wGetPlanA.Code, wGetPlanA.Body.String())
	}
	var detailA struct {
		Items      []remediation.ChangeItemDTO `json:"items"`
		CanApprove bool                        `json:"can_approve"`
	}
	_ = json.Unmarshal(wGetPlanA.Body.Bytes(), &detailA)
	if !detailA.CanApprove || len(detailA.Items) < 2 {
		t.Fatalf("预期 ownerA 具备 can_approve 且含多条建议: %+v", detailA)
	}

	var decInputs []remediation.DecisionInput
	for _, it := range detailA.Items {
		decInputs = append(decInputs, remediation.DecisionInput{
			ItemID:   it.ItemID,
			Decision: models.RemediationDecisionApproved,
		})
	}

	wOutDec := doProdReq(r, http.MethodPost, "/api/remediation/plans/"+planA.PlanID+"/decisions", outsiderJWT, pidA, map[string]any{"decisions": decInputs})
	if wOutDec.Code != http.StatusForbidden {
		t.Fatalf("局外人审批应返 403，实得 %d", wOutDec.Code)
	}

	// Token 拉取未冻结 DRAFT 应被拒 403
	reqTokDraft := httptest.NewRequest(http.MethodGet, "/api/remediation/plans/"+planA.PlanID, nil)
	reqTokDraft.Header.Set("X-Remediation-Token", rotAResp.RemediationToken)
	wTokDraft := httptest.NewRecorder()
	r.ServeHTTP(wTokDraft, reqTokDraft)
	if wTokDraft.Code != http.StatusForbidden {
		t.Fatalf("自动化脚本拉取未冻结草稿应返 403，实得 %d", wTokDraft.Code)
	}

	// ownerA 审批并冻结
	wOwnDec := doProdReq(r, http.MethodPost, "/api/remediation/plans/"+planA.PlanID+"/decisions", ownerAJWT, pidA, map[string]any{"decisions": decInputs})
	if wOwnDec.Code != http.StatusOK {
		t.Fatalf("ownerA 审批失败: %d %s", wOwnDec.Code, wOwnDec.Body.String())
	}
	wConfirm := doProdReq(r, http.MethodPost, "/api/remediation/plans/"+planA.PlanID+"/confirm", ownerAJWT, pidA, nil)
	if wConfirm.Code != http.StatusOK {
		t.Fatalf("ownerA 冻结失败: %d %s", wConfirm.Code, wConfirm.Body.String())
	}

	// 6. Token 鉴权与防跨产品 IDOR：即使恶意携带 X-Product-Id: pidB，依然定域产品 A，访问 planB 必返 404
	reqTokList := httptest.NewRequest(http.MethodGet, "/api/remediation/plans", nil)
	reqTokList.Header.Set("X-Remediation-Token", rotAResp.RemediationToken)
	reqTokList.Header.Set("X-Product-Id", fmt.Sprintf("%d", pidB))
	wTokList := httptest.NewRecorder()
	r.ServeHTTP(wTokList, reqTokList)
	if wTokList.Code != http.StatusOK || !strings.Contains(wTokList.Body.String(), planA.PlanID) || strings.Contains(wTokList.Body.String(), planB.PlanID) {
		t.Fatalf("Token 必须定域产品 A 且忽略伪造 X-Product-Id: code=%d body=%s", wTokList.Code, wTokList.Body.String())
	}

	reqTokCross := httptest.NewRequest(http.MethodGet, "/api/remediation/plans/"+planB.PlanID, nil)
	reqTokCross.Header.Set("X-Remediation-Token", rotAResp.RemediationToken)
	reqTokCross.Header.Set("X-Product-Id", fmt.Sprintf("%d", pidB))
	wTokCross := httptest.NewRecorder()
	r.ServeHTTP(wTokCross, reqTokCross)
	if wTokCross.Code != http.StatusNotFound {
		t.Fatalf("Token 跨产品读取 planB 应返 404，实得 %d", wTokCross.Code)
	}

	priorHead := repoA.LastSyncCommit
	if err := db.Model(&repoA).Update("last_sync_commit", "changed").Error; err != nil {
		t.Fatal(err)
	}
	expired := httptest.NewRecorder()
	r.ServeHTTP(expired, reqTokList.Clone(reqTokList.Context()))
	if expired.Code != http.StatusOK || !strings.Contains(expired.Body.String(), `"total":0`) {
		t.Errorf("失效计划须在执行器分页前排除 %s", expired.Body.String())
	}
	if err := db.Model(&repoA).Update("last_sync_commit", priorHead).Error; err != nil {
		t.Fatal(err)
	}
	// 7. Markdown 导出验证
	wMD := doProdReq(r, http.MethodGet, "/api/remediation/plans/"+planA.PlanID+"?format=markdown", ownerAJWT, pidA, nil)
	if wMD.Code != http.StatusOK || !strings.Contains(wMD.Body.String(), "Proto 源码整改审阅报告") {
		t.Fatalf("Markdown 导出失败: %d %s", wMD.Code, wMD.Body.String())
	}

	// 8. 回传 ExecutionReport v1：普通用户返 403，Token 回传支持幂等，且 NO_OP_COMPLIANT 自动推进 VERIFIED
	var itemResults []remediation.ExecutionItemResult
	for _, it := range detailA.Items {
		itemResults = append(itemResults, remediation.ExecutionItemResult{
			ItemID:   it.ItemID,
			FilePath: it.FilePath,
			Status:   models.RemediationVerifyAlreadyCompliant,
			Message:  "already fixed",
		})
	}
	execPayload := remediation.ExecutionReportV1{
		SchemaVersion:      remediation.ExecutionSchemaVersion,
		ExecutionID:        "exec_noop_001",
		PlanID:             planA.PlanID,
		PlanVersion:        planA.PlanVersion,
		Executor:           remediation.ExecutorMeta{Name: "autofix", Version: "1.0.0"},
		StartedAt:          time.Now().UTC(),
		FinishedAt:         time.Now().UTC(),
		Status:             models.RemediationExecNoOpCompliant,
		HeadCommitSHAAtRun: repoA.LastSyncCommit,
		Summary:            remediation.ExecutionSummary{AlreadyCompliant: len(itemResults)},
		ItemResults:        itemResults,
	}
	wExecUser := doProdReq(r, http.MethodPost, "/api/remediation/plans/"+planA.PlanID+"/executions", ownerAJWT, pidA, execPayload)
	if wExecUser.Code != http.StatusForbidden {
		t.Fatalf("普通用户不得上报 ExecutionReport，实得 %d", wExecUser.Code)
	}

	sendExec := func() *httptest.ResponseRecorder {
		raw, _ := json.Marshal(execPayload)
		req := httptest.NewRequest(http.MethodPost, "/api/remediation/plans/"+planA.PlanID+"/executions", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Remediation-Token", rotAResp.RemediationToken)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	execPayload.PlanVersion++
	if got := sendExec(); got.Code != http.StatusBadRequest {
		t.Fatalf("错误计划版本不能核销，实际 %d", got.Code)
	}
	execPayload.PlanVersion--
	originalPath := execPayload.ItemResults[0].FilePath
	execPayload.ItemResults[0].FilePath = "other-group/other.proto"
	if got := sendExec(); got.Code != http.StatusBadRequest {
		t.Fatalf("回执不能核销其他责任文件，实际 %d", got.Code)
	}
	execPayload.ItemResults[0].FilePath = originalPath
	wExec1 := sendExec()
	if wExec1.Code != http.StatusOK || !strings.Contains(wExec1.Body.String(), `"auto_verified":true`) {
		t.Fatalf("首次 ExecutionReport 上报失败或未自动核销: %d %s", wExec1.Code, wExec1.Body.String())
	}
	wExec2 := sendExec()
	if wExec2.Code != http.StatusOK || !strings.Contains(wExec2.Body.String(), `"idempotent":true`) {
		t.Fatalf("重复 execution_id 应幂等返回 idempotent=true: %d %s", wExec2.Code, wExec2.Body.String())
	}

	// 9. 吊销 Token 后无法继续访问
	wRev := doProdReq(r, http.MethodDelete, "/api/admin/remediation-token", adminJWT, pidA, nil)
	if wRev.Code != http.StatusOK {
		t.Fatalf("吊销 Token 失败: %d %s", wRev.Code, wRev.Body.String())
	}
	reqAfterRev := httptest.NewRequest(http.MethodGet, "/api/remediation/plans", nil)
	reqAfterRev.Header.Set("X-Remediation-Token", rotAResp.RemediationToken)
	wAfterRev := httptest.NewRecorder()
	r.ServeHTTP(wAfterRev, reqAfterRev)
	if wAfterRev.Code != http.StatusUnauthorized {
		t.Fatalf("吊销后 Token 访问应返 401，实得 %d", wAfterRev.Code)
	}
}

func TestRemediationAPI_SharedRepoPerFileResponsibility(t *testing.T) {
	r, db := setupProtoDocRouterAndDB(t)
	admin := createTestUserInDB(t, db, "split_admin", config.AdminRole)
	left := createTestUserInDB(t, db, "left_owner", "viewer")
	right := createTestUserInDB(t, db, "right_owner", "viewer")
	tree, err := models.SeedTestProductTree(db, "SHARED_REMEDIATION", &left.ID)
	if err != nil {
		t.Fatal(err)
	}
	pid := tree.Product.ID
	plat := models.Repository{Name: "split", URL: "https://example.org/split.git", Branch: "main", OwnerID: left.ID, IsActive: true}
	if err := db.Create(&plat).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&tree.Module).Updates(map[string]any{"repo_id": plat.ID, "subdirectory": "pg/left"}).Error; err != nil {
		t.Fatal(err)
	}
	sub := models.PlatformArchElement{Identifier: "RIGHT", Type: models.ArchElemTypeSubsystem, ParentID: &pid, OwnerID: &right.ID}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatal(err)
	}
	mod := models.PlatformArchElement{Identifier: "RIGHT_MOD", Type: models.ArchElemTypeModule, ParentID: &sub.ID, OwnerID: &right.ID, RepoID: &plat.ID, Subdirectory: "pg/right"}
	if err := db.Create(&mod).Error; err != nil {
		t.Fatal(err)
	}
	ver := testutil.EnsureDefaultVersion(t, db, pid)
	gr := models.GitRepo{ProductID: &pid, VersionID: ver.ID, PlatformRepoID: uint64(plat.ID), Name: plat.Name, RepoURL: plat.URL, DefaultBranch: "main", ResolvedBranch: "main", LastSyncCommit: strings.Repeat("a", 40)}
	if err := db.Create(&gr).Error; err != nil {
		t.Fatal(err)
	}
	bundle := models.GitProtoBundle{ProductID: pid, VersionID: ver.ID, GitRepoID: gr.ID, BundleName: "default", TargetSchemaName: "split"}
	if err := db.Create(&bundle).Error; err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"pg/left/a.proto", "pg/right/b.proto", "pg/common.proto"} {
		file := models.ProtoFile{GitRepoID: gr.ID, BundleID: bundle.ID, RepoFilePath: path, FilePath: path, TargetSchemaName: "split"}
		if err := db.Create(&file).Error; err != nil {
			t.Fatal(err)
		}
		version := models.ProtoFileVersion{ProtoFileID: file.ID, Version: 1, RawContentText: "\xEF\xBB\xBFsyntax = \"proto3\";\nmessage Msg {}\n"}
		if err := db.Create(&version).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&file).Update("latest_version_id", version.ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	type result struct {
		Plans []struct {
			Plan    string `json:"plan_id"`
			Owner   uint   `json:"responsibility_element_id"`
			Version int    `json:"plan_version"`
		} `json:"plans"`
		Gaps []struct {
			Path string `json:"file_path"`
		} `json:"ownership_gaps"`
		Total  int `json:"total_candidate_repos"`
		Reused int `json:"reused_count"`
	}
	generate := func(filter map[string]any) result {
		t.Helper()
		w := doProdReq(r, http.MethodPost, "/api/remediation/plans/generate", generateTestJWT(t, admin), pid, filter)
		var out result
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("生成计划失败 %d %s", w.Code, w.Body.String())
		}
		return out
	}
	res := generate(map[string]any{})
	if res.Total != 1 || len(res.Plans) != 2 || len(res.Gaps) != 1 || res.Gaps[0].Path != "pg/common.proto" {
		t.Fatalf("应按文件生成两组计划和一个归属缺口 %+v", res)
	}
	owners := map[uint]string{tree.Module.ID: "pg/left/a.proto", mod.ID: "pg/right/b.proto"}
	var rightPlan string
	for _, plan := range res.Plans {
		var items []models.RemediationItem
		if err := db.Where("plan_id = ?", plan.Plan).Find(&items).Error; err != nil {
			t.Fatal(err)
		}
		if len(items) != 1 || plan.Version != 1 || items[0].FilePath != owners[plan.Owner] {
			t.Fatalf("计划混入其他责任组或错误序号 %+v %+v", plan, items)
		}
		if plan.Owner == mod.ID {
			rightPlan = plan.Plan
		}
	}
	filtered := generate(map[string]any{"subsystem_element_id": sub.ID})
	if len(filtered.Plans) != 1 || filtered.Plans[0].Plan != rightPlan || filtered.Reused != 1 {
		t.Fatalf("子系统筛选错误 %+v", filtered)
	}
	confirm := func(token string, want int) {
		t.Helper()
		w := doProdReq(r, http.MethodPost, "/api/remediation/plans/"+rightPlan+"/confirm", token, pid, nil)
		if w.Code != want {
			t.Fatalf("确认应返回 %d 实际 %d %s", want, w.Code, w.Body.String())
		}
	}
	confirm(generateTestJWT(t, left), 403)
	if err := db.Model(&models.ProtoFile{}).Where("git_repo_id = ? AND repo_file_path IN ?", gr.ID, []string{"pg/right/b.proto", "pg/common.proto"}).Updates(map[string]any{"owner_manual_override": true, "owner_element_id": tree.Module.ID}).Error; err != nil {
		t.Fatal(err)
	}
	confirm(generateTestJWT(t, right), 409)
	res = generate(map[string]any{})
	if len(res.Plans) != 1 || res.Plans[0].Owner != tree.Module.ID || res.Plans[0].Version != 2 || len(res.Gaps) != 0 {
		t.Fatalf("人工裁决应重新分派，旧计划不可复用 %+v", res)
	}
	rightPlan = res.Plans[0].Plan
	if err := db.Model(&plat).Update("branch", "release").Error; err != nil {
		t.Fatal(err)
	}
	if got := doProdReq(r, http.MethodGet, "/api/remediation/plans/"+rightPlan, generateTestJWT(t, left), pid, nil); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"is_base_commit_stale":true`) {
		t.Error("平台分支刚切换时旧审批也要立即失效")
	}
	if err := db.Model(&plat).Update("branch", "main").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&gr).Update("resolved_branch", "develop").Error; err != nil {
		t.Fatal(err)
	}
	confirm(generateTestJWT(t, left), 409)
}
