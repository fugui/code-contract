package handlers_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	commonAudit "code-common/backend/audit"
	commonModels "code-common/backend/models"
	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/gitclient"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/gorm"
)

func testHandlerSHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestPoolReconcileAPI_RBAC_SSE_AndPromoteAutoFix(t *testing.T) {
	t.Setenv("CONTRACT_CRYPTO_KEY", "test-contract-crypto-key-m42-32bytes!")
	r, db := setupProtoDocRouterAndDB(t)

	_ = commonAudit.Close(context.Background())
	commonAudit.Init(db, commonAudit.InitOptions{
		QueueCap:    1000,
		BatchSize:   1,
		FlushPeriod: 10 * time.Millisecond,
	})
	defer func() { _ = commonAudit.Close(context.Background()) }()

	oldCfg := config.AppConfig
	tmpRoot := t.TempDir()
	config.AppConfig.Storage.CodesDir = filepath.Join(tmpRoot, "codes")
	config.AppConfig.Storage.ProtosDir = filepath.Join(tmpRoot, "protos")
	config.AppConfig.Storage.SharedWriteEnabled = true
	config.AppConfig.Storage.PrivateRefFetchEnabled = true
	defer func() {
		config.AppConfig = oldCfg
	}()

	normalUser := createTestUserInDB(t, db, "pool_api_user", "member")
	adminUser := createTestUserInDB(t, db, "pool_api_admin", config.AdminRole)
	normalJWT := generateTestJWT(t, normalUser)
	adminJWT := generateTestJWT(t, adminUser)

	svcSrc := `syntax = "proto2";
package app.api;
import "wrong/dir/HelperMsg.proto";
uService DemoApiSvc {
  interface Call(app.api.HelperMsg) return (app.api.HelperMsg);
}
`
	helperSrc := `syntax = "proto2";
package app.api;
message HelperMsg { optional string ok = 1; }
`
	altSrc := `syntax = "proto2";
package shared.alt;
message AltMsg { optional string id = 1; }
`
	bare1 := initTestBareRepoForHandler(t, map[string]string{
		"pg/DemoApiSvc.proto": svcSrc,
		"pg/HelperMsg.proto":  helperSrc,
	})
	bare2 := initTestBareRepoForHandler(t, map[string]string{
		"shared/pg/AltCommon.proto": altSrc,
	})
	plat1 := commonModels.Repository{
		Name:         "app-reconcile-api",
		URL:          bare1,
		HTTPURL:      bare1,
		OwnerID:      adminUser.ID,
		Branch:       "main",
		ServiceGroup: "app",
		IsActive:     true,
	}
	plat2 := commonModels.Repository{
		Name:         "alt-variant-repo",
		URL:          bare2,
		HTTPURL:      bare2,
		OwnerID:      adminUser.ID,
		Branch:       "main",
		ServiceGroup: "shared",
		IsActive:     true,
	}
	if err := db.Create(&plat1).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&plat2).Error; err != nil {
		t.Fatal(err)
	}

	pid := testutil.BindPlatformRepos(t, db, plat1, plat2)
	ver := testutil.EnsureDefaultVersion(t, db, pid)
	if err := models.WithPool(db, pid, ver.ID, func(tx *gorm.DB) error {
		_, _, _, err := gitclient.AlignProductRepositories(context.Background(), tx, pid)
		return err
	}); err != nil {
		t.Fatalf("AlignProductRepositories: %v", err)
	}
	pidHeader := strconv.FormatUint(uint64(pid), 10)

	var repo1, repo2 models.GitRepo
	if err := db.Where("version_id = ? AND platform_repo_id = ?", ver.ID, plat1.ID).First(&repo1).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("version_id = ? AND platform_repo_id = ?", ver.ID, plat2.ID).First(&repo2).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&repo1).Updates(map[string]any{
		"subsystem_slug":     "app",
		"path_rewrites_json": `{"pg/DemoApiSvc.proto":"app/DemoApiSvc.proto","pg/HelperMsg.proto":"app/HelperMsg.proto"}`,
		"sync_enabled":       true,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&repo2).Updates(map[string]any{
		"subsystem_slug": "shared",
		"sync_enabled":   true,
	}).Error; err != nil {
		t.Fatal(err)
	}
	bundle1 := models.GitProtoBundle{
		ProductID:        pid,
		VersionID:        ver.ID,
		GitRepoID:        repo1.ID,
		BundleName:       "app-main",
		Category:         models.ProtoCategoryBusiness,
		TargetSchemaName: "app_main",
		SubdirPath:       "pg",
		AutoCompile:      true,
	}
	if err := db.Create(&bundle1).Error; err != nil {
		t.Fatal(err)
	}
	bundle2 := models.GitProtoBundle{
		ProductID:        pid,
		VersionID:        ver.ID,
		GitRepoID:        repo2.ID,
		BundleName:       "shared-alt",
		Category:         models.ProtoCategoryBaseLib,
		TargetSchemaName: "shared_alt",
		SubdirPath:       "shared/pg",
		AutoCompile:      true,
	}
	if err := db.Create(&bundle2).Error; err != nil {
		t.Fatal(err)
	}

	// 2. Non-admin RBAC -> 403
	{
		req := httptest.NewRequest(http.MethodPost, "/api/proto-governance/reconcile-pool", strings.NewReader(`{"sync":true}`))
		req.Header.Set("Authorization", "Bearer "+normalJWT)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for non-admin reconcile-pool, got %d %s", w.Code, w.Body.String())
		}
	}
	{
		req := httptest.NewRequest(http.MethodPost, "/api/proto-governance/auto-fixes/promote", strings.NewReader(`{"fixes":[{"file_path":"a.proto","fix_kind":"fix(a)","old_import":"x","new_import":"y"}]}`))
		req.Header.Set("Authorization", "Bearer "+normalJWT)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for non-admin promote, got %d %s", w.Code, w.Body.String())
		}
	}

	// 3. Before any run exists, /reconcile-runs/latest returns {"run": null, "report": null}
	{
		req := httptest.NewRequest(http.MethodGet, "/api/proto-governance/reconcile-runs/latest", nil)
		req.Header.Set("Authorization", "Bearer "+normalJWT)
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"run":null`) {
			t.Fatalf("expected empty latest run, got %d %s", w.Code, w.Body.String())
		}
	}

	// 4. Subscribe SSE & Admin POST /sync-all -> POST /reconcile-pool -> POST /publish
	subID, sseCh := handlers.GetGlobalSSEBroker().SubscribeForPool(adminUser.ID, pid, ver.ID)
	defer handlers.GetGlobalSSEBroker().Unsubscribe(subID)

	var syncJobID uint64
	{
		req := httptest.NewRequest(http.MethodPost, "/api/git-repos/sync-all", strings.NewReader(`{"scope":"ALL","cache_policy":"FETCH_MISSING","sync":true}`))
		req.Header.Set("Authorization", "Bearer "+adminJWT)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusAccepted {
			t.Fatalf("expected 202 on sync-all, got %d %s", w.Code, w.Body.String())
		}
		var syncJob models.ProtoSyncJob
		if err := json.Unmarshal(w.Body.Bytes(), &syncJob); err != nil || syncJob.ID == 0 {
			t.Fatalf("unmarshal syncJob failed: err=%v body=%s", err, w.Body.String())
		}
		syncJobID = syncJob.ID
	}

	var runID uint64
	{
		reconcileBody := `{"sync":true,"sync_job_id":` + strconv.FormatUint(syncJobID, 10) + `,"closure_only":true,"enable_r7_auto_fix":true}`
		req := httptest.NewRequest(http.MethodPost, "/api/proto-governance/reconcile-pool", strings.NewReader(reconcileBody))
		req.Header.Set("Authorization", "Bearer "+adminJWT)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 on sync reconcile-pool, got %d %s", w.Code, w.Body.String())
		}
		var resp struct {
			Run    models.ProtoPoolReconcileRun `json:"run"`
			Report struct {
				Stats struct {
					CompileErrorCount int `json:"compile_error_count"`
					AutoFixCount      int `json:"auto_fix_count"`
					ClosureFileCount  int `json:"closure_file_count"`
				} `json:"stats"`
				AutoFixes []struct {
					FixKind   string `json:"fix_kind"`
					OldImport string `json:"old_import"`
					NewImport string `json:"new_import"`
				} `json:"auto_fixes"`
			} `json:"report"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Run.ID == 0 || resp.Report.Stats.CompileErrorCount != 0 || resp.Report.Stats.AutoFixCount < 1 {
			t.Fatalf("unexpected sync reconcile response: %+v", resp)
		}
		runID = resp.Run.ID
	}
	{
		pubBody := `{"reconcile_run_id":` + strconv.FormatUint(runID, 10) + `,"publish_mode":"AUTO"}`
		req := httptest.NewRequest(http.MethodPost, "/api/proto-pipeline/publish", strings.NewReader(pubBody))
		req.Header.Set("Authorization", "Bearer "+adminJWT)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 on publish, got %d %s", w.Code, w.Body.String())
		}
		wsFile := filepath.Join(config.AppConfig.Storage.GetVersionProtosDir(pid, ver.ID), "workspace", "app", "DemoApiSvc.proto")
		if _, err := os.Stat(wsFile); err != nil {
			t.Fatalf("expected published workspace file at %s: %v", wsFile, err)
		}
	}

	// Verify SSE received proto_pool_reconcile.progress
	sawSSE := false
	for draining := true; draining; {
		select {
		case evt := <-sseCh:
			if evt.Event == "proto_pool_reconcile.progress" {
				sawSSE = true
			}
		default:
			draining = false
		}
	}
	if !sawSSE {
		t.Fatalf("expected SSE event proto_pool_reconcile.progress")
	}

	// 5. GET /reconcile-runs/latest & /:id & 404
	{
		req := httptest.NewRequest(http.MethodGet, "/api/proto-governance/reconcile-runs/latest", nil)
		req.Header.Set("Authorization", "Bearer "+normalJWT)
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"auto_fixes"`) {
			t.Fatalf("GET /latest unexpected: %d %s", w.Code, w.Body.String())
		}

		req2 := httptest.NewRequest(http.MethodGet, "/api/proto-governance/reconcile-runs/999999", nil)
		req2.Header.Set("Authorization", "Bearer "+normalJWT)
		req2.Header.Set("X-Product-Id", pidHeader)
		w2 := httptest.NewRecorder()
		r.ServeHTTP(w2, req2)
		if w2.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for unknown run id, got %d", w2.Code)
		}
	}

	// 6. POST /api/proto-governance/auto-fixes/promote (fix(a) + variant_swap) + audit verify
	promoteBody, _ := json.Marshal(map[string]any{
		"run_id": runID,
		"fixes": []map[string]any{
			{
				"file_path":  "app/DemoApiSvc.proto",
				"fix_kind":   "fix(a)",
				"old_import": "wrong/dir/HelperMsg.proto",
				"new_import": "app/HelperMsg.proto",
			},
			{
				"file_path":  "shared/AltCommon.proto",
				"fix_kind":   "variant_swap",
				"new_import": "alt-variant-repo",
				"repo_id":    repo2.ID,
				"bundle_id":  bundle2.ID,
			},
		},
	})
	{
		req := httptest.NewRequest(http.MethodPost, "/api/proto-governance/auto-fixes/promote", bytes.NewReader(promoteBody))
		req.Header.Set("Authorization", "Bearer "+adminJWT)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 on promote auto-fixes, got %d %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `"promoted_import_rewrites":1`) || !strings.Contains(w.Body.String(), `"promoted_manual_owners":1`) {
			t.Fatalf("unexpected promote counts: %s", w.Body.String())
		}
	}

	// Verify persisted governance config & manual import owner & P1 audit log
	var owner models.ProtoImportOwner
	if err := db.Where("logical_path = ?", "shared/AltCommon.proto").First(&owner).Error; err != nil {
		t.Fatalf("expected ProtoImportOwner created by promote: %v", err)
	}
	if owner.Source != models.ImportOwnerSourceManual || owner.OwnerBundleID != bundle2.ID {
		t.Fatalf("unexpected owner record: %+v", owner)
	}

	var auditCnt int64
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_ = db.Model(&commonModels.SysAuditLog{}).Where("action = ?", "contract_git:promote_auto_fixes").Count(&auditCnt).Error
		if auditCnt >= 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if auditCnt < 1 {
		t.Fatalf("expected P1 audit log contract_git:promote_auto_fixes")
	}

	// 7. Verify GET /api/proto-files?in_service_closure=true&is_uservice_source=true filters
	{
		req := httptest.NewRequest(http.MethodGet, "/api/proto-files?in_service_closure=true&is_uservice_source=true", nil)
		req.Header.Set("Authorization", "Bearer "+normalJWT)
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "DemoApiSvc.proto") || strings.Contains(w.Body.String(), "HelperMsg.proto") {
			t.Fatalf("GET /proto-files closure+uservice filter unexpected: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestPoolReconcileAPI_RollbackAutoFixes_DryRun_PrefixFilter_AndStrategies(t *testing.T) {
	t.Setenv("CONTRACT_CRYPTO_KEY", "test-contract-crypto-key-rollback-32!")
	r, db := setupProtoDocRouterAndDB(t)

	_ = commonAudit.Close(context.Background())
	commonAudit.Init(db, commonAudit.InitOptions{
		QueueCap:    1000,
		BatchSize:   1,
		FlushPeriod: 10 * time.Millisecond,
	})
	defer func() { _ = commonAudit.Close(context.Background()) }()

	normalUser := createTestUserInDB(t, db, "rb_user", "member")
	adminUser := createTestUserInDB(t, db, "rb_admin", config.AdminRole)
	normalJWT := generateTestJWT(t, normalUser)
	adminJWT := generateTestJWT(t, adminUser)
	tree, ver := testutil.SeedDefaultPool(t, db, "POOL_RB")
	pid := tree.Product.ID
	pidHeader := strconv.FormatUint(uint64(pid), 10)

	repo := models.GitRepo{
		ProductID:      &pid,
		VersionID:      ver.ID,
		Name:           "rb-repo",
		PlatformRepoID: 9501,
		SourceMode:     models.GitSourceModePlatformShared,
		SyncStrategy:   models.GitSyncStrategyLocalCacheOnly,
		Provider:       models.GitProviderGitLab,
		RepoURL:        "http://mock/rb-repo.git",
		DefaultBranch:  "main",
		SubsystemSlug:  "app",
		ProtoStatus:    models.GitRepoProtoStatusHasProto,
		SyncEnabled:    true,
	}
	if err := db.Create(&repo).Error; err != nil {
		t.Fatal(err)
	}
	testutil.BindGovernanceRepo(t, db, repo, tree.Module.ID)
	bundle := models.GitProtoBundle{
		ProductID:        pid,
		VersionID:        ver.ID,
		GitRepoID:        repo.ID,
		BundleName:       "rb-bundle",
		Category:         models.ProtoCategoryBusiness,
		TargetSchemaName: "rb_bundle",
		SubdirPath:       "pg",
		AutoCompile:      true,
	}
	if err := db.Create(&bundle).Error; err != nil {
		t.Fatal(err)
	}

	pollutedA := "syntax = \"proto2\";\npackage app.rb;\nimport \"testbench/lt_include/sw/BasicTypeMsg.proto\";\nmessage MsgA { optional string id = 1; }\n"
	pf := models.ProtoFile{
		GitRepoID:         repo.ID,
		BundleID:          bundle.ID,
		TargetSchemaName:  bundle.TargetSchemaName,
		Category:          bundle.Category,
		FilePath:          "app/MsgA.proto",
		RepoFilePath:      "pg/MsgA.proto",
		CleanRelPath:      "app/MsgA.proto",
		PackageName:       "app.rb",
		NormalizerVersion: "rule-normalizer/v2",
		PipelineStatus:    models.ProtoPipelineNormalized,
		AutoFixCount:      1,
		ImportsJSON:       []byte(`[]`),
		SymbolsJSON:       []byte(`[]`),
		ContentSHA256:     testHandlerSHA256Hex(pollutedA),
		LineCount:         4,
		LatestVersionNum:  1,
		LatestCommitSHA:   "c1",
	}
	if err := db.Create(&pf).Error; err != nil {
		t.Fatal(err)
	}

	reportJSON, _ := json.Marshal(map[string]any{
		"auto_fixes": []map[string]any{},
	})
	run := models.ProtoPoolReconcileRun{
		ProductID:  pid,
		VersionID:  ver.ID,
		Status:     models.PoolReconcileStatusCompleted,
		ReportJSON: reportJSON,
		StartedAt:  time.Now().UTC(),
	}
	if err := db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}

	url := "/api/proto-governance/reconcile-runs/" + strconvFormatUint(run.ID) + "/rollback-auto-fixes"

	// 1. Non-admin RBAC -> 403
	{
		req := httptest.NewRequest(http.MethodPost, url, strings.NewReader(`{"dry_run":true}`))
		req.Header.Set("Authorization", "Bearer "+normalJWT)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for non-admin rollback, got %d", w.Code)
		}
	}

	// 2. 已退役的回滚接口对管理员返回 410 Gone (CONTRACT_HISTORY_REMOVED)
	{
		req := httptest.NewRequest(http.MethodPost, url, strings.NewReader(`{"dry_run":true}`))
		req.Header.Set("Authorization", "Bearer "+adminJWT)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusGone || !strings.Contains(w.Body.String(), "CONTRACT_HISTORY_REMOVED") {
			t.Fatalf("已退役的 rollback-auto-fixes 期望 410 CONTRACT_HISTORY_REMOVED，实测 %d %s", w.Code, w.Body.String())
		}
	}
}

func TestPoolReconcileRunAPI_PopulatesReasonZHForLegacyReport(t *testing.T) {
	t.Setenv("CONTRACT_CRYPTO_KEY", "test-contract-crypto-key-m42-32bytes!")
	r, db := setupProtoDocRouterAndDB(t)

	normalUser := createTestUserInDB(t, db, "legacy_zh_user", "member")
	normalJWT := generateTestJWT(t, normalUser)
	tree, ver := testutil.SeedDefaultPool(t, db, "LEGACY_ZH")
	pid := tree.Product.ID
	pidHeader := strconv.FormatUint(uint64(pid), 10)

	reportJSON, _ := json.Marshal(map[string]any{
		"quarantined": []map[string]any{
			{
				"logical_path":   "app/LegacyVictim.proto",
				"repo_name":      "app-repo",
				"repo_file_path": "pg/LegacyVictim.proto",
				"reason":         "cascade-victim (dep: sw/OptionsExtensions.proto, root_reason: genuinely-missing (file does not exist in any repo): sw/Missing.proto)",
				"error_count":    1,
				"is_root_cause":  false,
			},
		},
	})
	run := models.ProtoPoolReconcileRun{
		ProductID:  pid,
		VersionID:  ver.ID,
		Status:     models.PoolReconcileStatusCompleted,
		ReportJSON: reportJSON,
		StartedAt:  time.Now().UTC(),
	}
	if err := db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/proto-governance/reconcile-runs/latest", nil)
	req.Header.Set("Authorization", "Bearer "+normalJWT)
	req.Header.Set("X-Product-Id", pidHeader)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET latest run expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var resp struct {
		Report struct {
			Quarantined []struct {
				Reason   string `json:"reason"`
				ReasonZH string `json:"reason_zh"`
			} `json:"quarantined"`
		} `json:"report"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Report.Quarantined) != 1 {
		t.Fatalf("expected 1 quarantined entry, got %d", len(resp.Report.Quarantined))
	}
	entry := resp.Report.Quarantined[0]
	if !strings.Contains(entry.ReasonZH, "受上游依赖连带隔离：依赖 sw/OptionsExtensions.proto 已隔离") ||
		!strings.Contains(entry.ReasonZH, "依赖文件缺失：全平台所有仓库均未找到 sw/Missing.proto") {
		t.Fatalf("expected chinese reason_zh backfilled on legacy report, got %q", entry.ReasonZH)
	}
	if !strings.HasPrefix(entry.Reason, "cascade-victim") {
		t.Fatalf("expected raw reason preserved, got %q", entry.Reason)
	}
}
