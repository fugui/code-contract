package handlers_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"
)

func TestProtoOwnershipAPI_RBAC_GapsCSV_ManualOverride_AndDuplicateSupplyDualExit(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)

	admin, adminToken := createTestUser(t, db, "own_admin", config.AdminRole)
	ownerUser, ownerToken := createTestUser(t, db, "own_mod_owner", "developer")
	otherUser, otherToken := createTestUser(t, db, "own_other_user", "developer")
	_ = admin

	prod := models.PlatformArchElement{
		Identifier: "OWN_API_PROD", NameCn: "归属API产品", NameEn: "OWN_API_PROD",
		Type: models.ArchElemTypeProduct,
	}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create prod: %v", err)
	}
	sub := models.PlatformArchElement{
		Identifier: "OWN_API_SUB", NameCn: "归属API子系统", NameEn: "OWN_API_SUB",
		Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID),
		OwnerID: &ownerUser.ID,
	}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("create sub: %v", err)
	}

	repo1PlatID := uint(9101)
	repo2PlatID := uint(9102)
	modA := models.PlatformArchElement{
		Identifier: "MOD_OWN_A", NameCn: "模块A", NameEn: "MOD_OWN_A",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		OwnerID: &ownerUser.ID, RepoID: &repo1PlatID, Subdirectory: "services/shared",
	}
	modB := models.PlatformArchElement{
		Identifier: "MOD_OWN_B", NameCn: "模块B", NameEn: "MOD_OWN_B",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		RepoID: &repo1PlatID, Subdirectory: "services/shared",
	}
	modC := models.PlatformArchElement{
		Identifier: "MOD_OWN_C", NameCn: "模块C", NameEn: "MOD_OWN_C",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		RepoID: &repo1PlatID, Subdirectory: "services/biz",
	}
	if err := db.Create(&modA).Error; err != nil {
		t.Fatalf("create modA: %v", err)
	}
	if err := db.Create(&modB).Error; err != nil {
		t.Fatalf("create modB: %v", err)
	}
	if err := db.Create(&modC).Error; err != nil {
		t.Fatalf("create modC: %v", err)
	}

	pidCopy := prod.ID
	subIDCopy := sub.ID
	ver := testutil.EnsureDefaultVersion(t, db, prod.ID)
	gr1 := models.GitRepo{
		ProductID: &pidCopy, VersionID: ver.ID, SubsystemElementID: &subIDCopy,
		Name: "own-repo-1", LastSyncCommit: strings.Repeat("1", 40), Provider: models.GitProviderGitLab,
		RepoURL: "https://git.example.com/own1.git", PlatformRepoID: uint64(repo1PlatID),
		SourceMode: models.GitSourceModePlatformShared, SyncEnabled: true,
	}
	gr2 := models.GitRepo{
		ProductID: &pidCopy, VersionID: ver.ID, SubsystemElementID: &subIDCopy,
		Name: "own-repo-2", LastSyncCommit: strings.Repeat("2", 40), Provider: models.GitProviderGitLab,
		RepoURL: "https://git.example.com/own2.git", PlatformRepoID: uint64(repo2PlatID),
		SourceMode: models.GitSourceModePlatformShared, SyncEnabled: true,
	}
	testutil.BindGovernanceRepo(t, db, gr1, 0)
	testutil.BindGovernanceRepo(t, db, gr2, sub.ID)
	if err := db.Create(&gr1).Error; err != nil {
		t.Fatalf("create gr1: %v", err)
	}
	if err := db.Create(&gr2).Error; err != nil {
		t.Fatalf("create gr2: %v", err)
	}
	b1 := models.GitProtoBundle{ProductID: prod.ID, VersionID: ver.ID, GitRepoID: gr1.ID, BundleName: "b1", TargetSchemaName: "own-b1"}
	b2 := models.GitProtoBundle{ProductID: prod.ID, VersionID: ver.ID, GitRepoID: gr2.ID, BundleName: "b2", TargetSchemaName: "own-b2"}
	if err := db.Create(&b1).Error; err != nil {
		t.Fatalf("create b1: %v", err)
	}
	if err := db.Create(&b2).Error; err != nil {
		t.Fatalf("create b2: %v", err)
	}

	// 文件 1: AMBIGUOUS；文件 2 & 3: 跨仓重复供给（等价 vs 分叉）；文件 4: 子系统回退 (NO_REPO_MODULE)
	pfAmb := models.ProtoFile{
		GitRepoID: gr1.ID, BundleID: b1.ID, TargetSchemaName: b1.TargetSchemaName,
		FilePath: "shared/amb.proto", RepoFilePath: "services/shared/amb.proto", CleanRelPath: "shared/amb.proto", ContentSHA256: "sha-amb",
	}
	pfDupWin := models.ProtoFile{
		GitRepoID: gr1.ID, BundleID: b1.ID, TargetSchemaName: b1.TargetSchemaName,
		FilePath: "common_base/base.proto", RepoFilePath: "services/biz/common_base/base.proto", CleanRelPath: "common_base/base.proto", ContentSHA256: "sha-eq",
	}
	pfDupLose := models.ProtoFile{
		GitRepoID: gr2.ID, BundleID: b2.ID, TargetSchemaName: b2.TargetSchemaName,
		FilePath: "common_base/base.proto", RepoFilePath: "proto/common_base/base.proto", CleanRelPath: "common_base/base.proto", ContentSHA256: "sha-eq",
		IsExternalCopy: true,
	}
	pfDiverge1 := models.ProtoFile{
		GitRepoID: gr1.ID, BundleID: b1.ID, TargetSchemaName: b1.TargetSchemaName,
		FilePath: "biz/copy.proto", RepoFilePath: "services/biz/copy.proto", CleanRelPath: "biz/copy.proto", ContentSHA256: "sha-div-1",
	}
	pfDiverge2 := models.ProtoFile{
		GitRepoID: gr2.ID, BundleID: b2.ID, TargetSchemaName: b2.TargetSchemaName,
		FilePath: "biz/copy.proto", RepoFilePath: "proto/biz/copy.proto", CleanRelPath: "biz/copy.proto", ContentSHA256: "sha-div-2",
		IsExternalCopy: true,
	}
	for _, pf := range []*models.ProtoFile{&pfAmb, &pfDupWin, &pfDupLose, &pfDiverge1, &pfDiverge2} {
		if err := db.Create(pf).Error; err != nil {
			t.Fatalf("create pf: %v", err)
		}
	}

	doReq := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("X-Product-Id", fmt.Sprintf("%d", prod.ID))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 1. 管理员触发归属重算；普通用户返 403
	if w := doReq(http.MethodPost, "/api/proto-ownership/reconcile", otherToken, map[string]any{}); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin reconcile, got %d (%s)", w.Code, w.Body.String())
	}
	if w := doReq(http.MethodPost, "/api/proto-ownership/reconcile", adminToken, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin reconcile, got %d (%s)", w.Code, w.Body.String())
	} else if !strings.Contains(w.Body.String(), `"AMBIGUOUS":1`) {
		t.Fatalf("expected AMBIGUOUS:1 in reconcile status_counts, got %s", w.Body.String())
	}

	// 2. 缺口报表 JSON + CSV 导出校验安全响应头
	if w := doReq(http.MethodGet, "/api/proto-ownership/gaps", ownerToken, nil); w.Code != http.StatusOK {
		t.Fatalf("expected 200 for gaps JSON, got %d (%s)", w.Code, w.Body.String())
	}
	wCSV := doReq(http.MethodGet, "/api/proto-ownership/gaps?format=csv", ownerToken, nil)
	if wCSV.Code != http.StatusOK {
		t.Fatalf("expected 200 for gaps CSV, got %d (%s)", wCSV.Code, wCSV.Body.String())
	}
	if !strings.Contains(wCSV.Header().Get("Content-Disposition"), "attachment") || wCSV.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing attachment/nosniff headers on CSV export: %+v", wCSV.Header())
	}

	// 3. PUT /api/proto-files/:id/ownership RBAC：非负责人 403，负责人 200 置 manual_override=true
	overridePath := fmt.Sprintf("/api/proto-files/%d/ownership", pfAmb.ID)
	if w := doReq(http.MethodPut, overridePath, otherToken, map[string]any{"owner_element_id": modA.ID}); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-owner override, got %d (%s)", w.Code, w.Body.String())
	}
	if w := doReq(http.MethodPut, overridePath, ownerToken, map[string]any{"owner_element_id": modA.ID}); w.Code != http.StatusOK {
		t.Fatalf("expected 200 for module owner override, got %d (%s)", w.Code, w.Body.String())
	}
	var updatedAmb models.ProtoFile
	_ = db.First(&updatedAmb, pfAmb.ID).Error
	if !updatedAmb.OwnerManualOverride || updatedAmb.OwnerElementID == nil || *updatedAmb.OwnerElementID != modA.ID {
		t.Fatalf("expected manual override persisted, got %+v", updatedAmb)
	}
	_ = otherUser

	// 4. 重复供给侦测 + 双出口闭环（豁免 & 转 ADR-35 整改）
	wDup := doReq(http.MethodGet, "/api/proto-ownership/duplicate-supplies", ownerToken, nil)
	if wDup.Code != http.StatusOK {
		t.Fatalf("expected 200 for duplicate-supplies, got %d (%s)", wDup.Code, wDup.Body.String())
	}
	if !strings.Contains(wDup.Body.String(), "common_base/base.proto") || !strings.Contains(wDup.Body.String(), "biz/copy.proto") {
		t.Fatalf("expected both duplicate supplies in response, got %s", wDup.Body.String())
	}

	// 4a. 普通用户加豁免返 403；管理员追加 **/common_base/** 并重算
	if w := doReq(http.MethodPost, "/api/proto-ownership/duplicate-supplies/exempt", ownerToken, map[string]any{
		"glob_pattern": "**/common_base/**",
	}); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin exempt, got %d", w.Code)
	}
	if w := doReq(http.MethodPost, "/api/proto-ownership/duplicate-supplies/exempt", adminToken, map[string]any{
		"glob_pattern": "**/common_base/**",
	}); w.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin exempt, got %d (%s)", w.Code, w.Body.String())
	}
	var gotDupLose models.ProtoFile
	_ = db.First(&gotDupLose, pfDupLose.ID).Error
	if gotDupLose.OwnerMatchStatus != models.OwnerMatchStatusExemptSharedBase {
		t.Fatalf("expected pfDupLose status EXEMPT_SHARED_BASE after exempt, got %s", gotDupLose.OwnerMatchStatus)
	}

	otherSub := models.PlatformArchElement{Identifier: "OTHER_SUB", Type: "subsystem", ParentID: &prod.ID}
	if err := db.Create(&otherSub).Error; err != nil {
		t.Fatal(err)
	}
	ownerMod := models.PlatformArchElement{Identifier: "OTHER_MOD", Type: "module", ParentID: &otherSub.ID, RepoID: &repo2PlatID, Subdirectory: "proto/biz"}
	if err := db.Create(&ownerMod).Error; err != nil {
		t.Fatal(err)
	}
	if w := doReq(http.MethodPut, overridePath, adminToken, map[string]any{"owner_element_id": ownerMod.ID}); w.Code != http.StatusBadRequest {
		t.Errorf("不能人工裁决给另一仓模块，实际返回 %d", w.Code)
	}
	// 4b. 管理员将分叉重复供给 biz/copy.proto 转入 ADR-35 源码整改计划
	wRem := doReq(http.MethodPost, "/api/proto-ownership/duplicate-supplies/remediate", adminToken, map[string]any{
		"logical_paths": []string{"biz/copy.proto"},
	})
	if wRem.Code != http.StatusOK {
		t.Fatalf("expected 200 for duplicate-supplies/remediate, got %d (%s)", wRem.Code, wRem.Body.String())
	}
	var remItemCount int64
	_ = db.Model(&models.RemediationItem{}).Where("rule_id = ?", "REM-DUP-001").Count(&remItemCount).Error
	if remItemCount == 0 {
		t.Fatalf("expected at least 1 REM-DUP-001 RemediationItem created")
	}
	for i := 0; i < 2; i++ {
		got := doReq(http.MethodPost, "/api/proto-ownership/duplicate-supplies/remediate", adminToken, map[string]any{"logical_paths": []string{"biz/copy.proto"}, "target_git_repo_ids": []uint64{gr2.ID}})
		if got.Code != http.StatusOK {
			t.Fatal(got.Body.String())
		}
		var plans []models.RemediationPlan
		if err := db.Where("git_repo_id = ?", gr2.ID).Find(&plans).Error; err != nil || len(plans) != 1 || plans[0].ResponsibilityElementID != ownerMod.ID || plans[0].TotalItems != 1 {
			t.Fatalf("重复供给需按文件责任分派并幂等复用 %+v %v", plans, err)
		}
	}
}
