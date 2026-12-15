package handlers_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/gorm"
)

func TestPoolHTTP_IsolationAndRetiredAPIs(t *testing.T) {
	r, db := setupProtoDocRouterAndDB(t)
	admin := generateTestJWT(t, createTestUserInDB(t, db, "scope-admin", config.AdminRole))
	viewer := generateTestJWT(t, createTestUserInDB(t, db, "scope-viewer", "viewer"))
	a, err := models.SeedTestProductTree(db, "SCOPES", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := a.Product.ID
	testutil.BindGovernanceRepo(t, db, models.GitRepo{Name: "api", PlatformRepoID: 888, RepoURL: "https://example.org/api.git", DefaultBranch: "main"}, a.Module.ID)
	if err := models.UpgradeContractPools(db, func(*gorm.DB, models.ProductVersion) error { return nil }); err != nil {
		t.Fatal(err)
	}
	base, err := models.ResolveProductVersion(db, pid, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	dev := models.ProductVersion{ProductID: pid, VersionCode: "DEV", Name: "开发", TargetBranch: "dev"}
	if err := db.Create(&dev).Error; err != nil {
		t.Fatal(err)
	}
	var schema, file, job, reportID uint64
	for _, v := range []models.ProductVersion{base, dev} {
		save := func(row any) {
			t.Helper()
			if err := db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
		ident := "only-" + v.VersionCode
		g := models.GitRepo{ProductID: &pid, VersionID: v.ID, Name: "api", PlatformRepoID: 888, LastSyncCommit: ident, ResolvedBranch: v.TargetBranch, RepoURL: "https://example.org/api.git"}
		save(&g)
		b := models.GitProtoBundle{ProductID: pid, VersionID: v.ID, GitRepoID: g.ID, BundleName: "default", TargetSchemaName: "api"}
		save(&b)
		s := models.ProtoSchema{ProductID: pid, VersionID: v.ID, Version: 1, IsActive: true, Name: "api", FileSize: 2, FileName: "api.pb", DescriptorBytes: buildTestBaseLibDescriptorBytes(t, true), Description: ident}
		save(&s)
		save(&models.ProtoOperation{VersionID: v.ID, ProductID: pid, SchemaID: s.ID, ServiceName: "Hello", Operation: "Say", ReqMessageFullName: ident, IsActive: true})
		f := models.ProtoFile{GitRepoID: g.ID, BundleID: b.ID, TargetSchemaName: "api", FilePath: "api.proto", RepoFilePath: "api.proto", LatestVersionNum: 3}
		save(&f)
		fv := models.ProtoFileVersion{ProtoFileID: f.ID, Version: 3, ContentText: ident, RawContentText: ident, CommittedAt: time.Now()}
		save(&fv)
		if err := db.Model(&f).Update("latest_version_id", fv.ID).Error; err != nil {
			t.Fatal(err)
		}
		j := models.ProtoSyncJob{ProductID: pid, VersionID: v.ID, Status: "COMPLETED", TriggeredBy: ident, StartedAt: time.Now()}
		save(&j)
		report := models.CheckReport{ProductID: pid, SchemaID: &s.ID, Status: "PASSED"}
		if err := models.WithPool(db, pid, v.ID, func(tx *gorm.DB) error { return tx.Create(&report).Error }); err != nil {
			t.Fatal(err)
		}
		reportID = report.ID
		schema, file, job = s.ID, f.ID, j.ID
	}
	call := func(method, path, token string, body any, want int) string {
		t.Helper()
		w := doProdReq(r, method, "/api/"+path, token, pid, body)
		if w.Code != want {
			t.Fatalf("%s %s 得到 %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	defaultParam := fmt.Sprintf("?version_id=%d", base.ID)
	devParam := fmt.Sprintf("?version_id=%d", dev.ID)
	for _, endpoint := range []string{"git-repos", "proto-schemas", "proto-operations", "git-repos/sync-summary"} {
		for _, param := range []string{"", devParam, defaultParam} {
			body := call("GET", endpoint+param, viewer, nil, 200)
			want, omit := "only-DEFAULT", "only-DEV"
			if param == devParam {
				want, omit = omit, want
			}
			if !strings.Contains(body, want) || strings.Contains(body, omit) {
				t.Fatalf("池范围错误 %s %s %s", endpoint, param, body)
			}
		}
	}
	reportPath := fmt.Sprintf("check-reports/%d", reportID)
	call("GET", reportPath+defaultParam, viewer, nil, 404)
	call("GET", reportPath, viewer, nil, 200)
	call("POST", "check-reports/scan"+defaultParam, viewer, map[string]any{"schema_id": schema}, 404)
	call("POST", "check-reports/scan"+defaultParam, viewer, map[string]any{"proto_file_ids": []uint64{file}}, 404)
	call("GET", "git-repos?version_id=0", viewer, nil, 400)
	call("GET", "proto-files?version_id=9999", viewer, nil, 404)
	call("GET", "proto-files?version_id=1&version_id=2", viewer, nil, 400)
	content := fmt.Sprintf("proto-files/%d/content", file)
	for _, suffix := range []string{"", devParam, "?version=3"} {
		if got := call("GET", content+suffix, viewer, nil, 200); !strings.Contains(got, "only-DEV") {
			t.Fatal(got)
		}
	}
	call("GET", content+defaultParam, viewer, nil, 404)
	call("GET", content+"?version=prev", viewer, nil, 410)
	call("GET", content+"?version=2", viewer, nil, 410)
	call("GET", fmt.Sprintf("proto-files/%d/diff?from_version=prev", file), viewer, nil, 410)
	detail := fmt.Sprintf("git-repos/sync-jobs/%d", job)
	call("GET", detail+defaultParam, viewer, nil, 404)
	call("GET", detail, viewer, nil, 200)
	id := fmt.Sprintf("proto-schemas/%d", schema)
	call("POST", id+"/activate", viewer, nil, 403)
	for _, path := range []string{id + "/activate", id + "/deactivate", "proto-schemas/batch-activate"} {
		call("POST", path, admin, nil, 410)
	}
	call("DELETE", id, admin, nil, 410)
	call("PATCH", id+defaultParam, admin, map[string]any{"description": "wrong"}, 404)
	call("PATCH", id, admin, map[string]any{"description": "changed"}, 200)
	call("GET", "proto-files?version_id=-1", viewer, nil, 400)
	call("POST", "git-repos/sync-all", admin, map[string]any{"version_id": nil}, 400)
	call("POST", "catalog/correlate"+devParam, viewer, nil, 409)
	call("GET", "git-repos/sync-summary"+devParam+"&align=true", viewer, nil, 200)
	if err := db.Model(&models.GitRepo{}).Where("version_id=?", dev.ID).Update("default_branch", "other").Error; err != nil {
		t.Fatal(err)
	}
	if got := call("GET", "git-repos/sync-summary"+devParam+"&align=true", viewer, nil, 200); !strings.Contains(got, fmt.Sprintf("\"version_id\":%d", dev.ID)) {
		t.Fatal(got)
	}
	if got := call("GET", "git-repos"+devParam, viewer, nil, 200); !strings.Contains(got, "only-DEV") {
		t.Fatal("台账对齐清除了生效提交")
	}
	call("POST", "git-repos/sync-all"+defaultParam, admin, map[string]any{"version_id": dev.ID}, 404)
}

func TestPoolHTTP_VersionStages(t *testing.T) {
	r, db := setupProtoDocRouterAndDB(t)
	admin := generateTestJWT(t, createTestUserInDB(t, db, "run-admin", config.AdminRole))
	a, err := models.SeedTestProductTree(db, "POOLS", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := a.Product.ID
	if err = models.UpgradeContractPools(db, func(*gorm.DB, models.ProductVersion) error { return nil }); err != nil {
		t.Fatal(err)
	}
	dev := models.ProductVersion{ProductID: pid, VersionCode: "DEV", Name: "开发", TargetBranch: "dev"}
	if err = db.Create(&dev).Error; err != nil {
		t.Fatal(err)
	}
	old := config.AppConfig.Storage
	config.AppConfig.Storage = config.StorageSection{Root: t.TempDir()}
	t.Cleanup(func() { config.AppConfig.Storage = old })
	post := func(path string, params map[string]any, code int) {
		t.Helper()
		w := doProdReq(r, "POST", "/api/"+path, admin, pid, params)
		if w.Code != code {
			t.Fatalf("%s status=%d want=%d %s", path, w.Code, code, w.Body.String())
		}
	}
	params := map[string]any{"version_id": dev.ID, "sync": true}
	post("proto-pipeline/publish", params, 409)
	post("git-repos/sync-all", params, 202)
	var j models.ProtoSyncJob
	if err = db.Where("version_id=?", dev.ID).First(&j).Error; err != nil {
		t.Fatal(err)
	}
	post("proto-governance/reconcile-pool", map[string]any{"sync_job_id": j.ID, "sync": true}, 200)
	var rec models.ProtoPoolReconcileRun
	if err = db.Where("version_id=?", dev.ID).First(&rec).Error; err != nil {
		t.Fatal(err)
	}
	post("proto-pipeline/publish", map[string]any{"pool_reconcile_run_id": rec.ID, "publish_mode": "PREVIEW"}, 200)
	var pub models.ProtoPublishRun
	if err = db.Where("version_id=? AND status='PREVIEW_READY'", dev.ID).First(&pub).Error; err != nil {
		t.Fatal(err)
	}
	post(fmt.Sprintf("proto-pipeline/publish-runs/%d/confirm", pub.ID), nil, 200)
	v, err := models.ResolveProductVersion(db, pid, dev.ID, false)
	if err != nil || v.PublishedAt == nil {
		t.Fatal(v, err)
	}
	post("proto-pipeline/run", params, 200)
	overview := doProdReq(r, "GET", fmt.Sprintf("/api/proto-pipeline/overview?version_id=%d", dev.ID), admin, pid, nil)
	if overview.Code != 200 || !strings.Contains(overview.Body.String(), `"private_ref_fetch_enabled":false`) || !strings.Contains(overview.Body.String(), `"active_fingerprint":"`+v.ActiveFingerprint+`"`) {
		t.Fatal("概览缺少生效指纹或联网开关", overview.Code, overview.Body.String())
	}
	def, err := models.ResolveProductVersion(db, pid, 0, false)
	if err != nil || def.PublishedAt != nil {
		t.Fatal(def, err)
	}
}
