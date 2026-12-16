package handlers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	commonAudit "code-common/backend/audit"
	commonModels "code-common/backend/models"
	"code-contract/config"
	"code-contract/models"
)

func TestProductVersionsAPI(t *testing.T) {
	r, db := setupProtoDocRouterAndDB(t)
	admin := generateTestJWT(t, createTestUserInDB(t, db, "pool-admin", config.AdminRole))
	viewer := generateTestJWT(t, createTestUserInDB(t, db, "pool-viewer", "viewer"))
	other := createTestUserInDB(t, db, "pool-private", "viewer")
	a, err := models.SeedTestProductTree(db, "POOL_A", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := models.SeedTestProductTree(db, "POOL_B", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := a.Product.ID
	save := func(row any) {
		t.Helper()
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	agent := models.Agent{Name: "team", Endpoint: "team:9001", ProductID: pid}
	save(&agent)
	save(&models.Agent{Name: "hidden", Endpoint: "hidden:9002", ProductID: pid, Scope: models.ScopePrivate, OwnerID: &other.ID})
	repo := models.Repository{Name: "shared", URL: "https://example.org/a.git", Branch: "main", IsActive: true}
	save(&repo)
	if err := db.Model(&a.Module).Update("repo_id", repo.ID).Error; err != nil {
		t.Fatal(err)
	}
	const path = "/api/product-versions"
	call := func(method, suffix, token string, pid uint, payload any, status int) string {
		t.Helper()
		w := doProdReq(r, method, path+suffix, token, pid, payload)
		if w.Code != status {
			t.Fatalf("%s %s 预期 %d 得到 %d %s", method, suffix, status, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	body := map[string]any{"version_code": "DEV", "name": "开发", "target_branch": "feature/dev", "fallback_branches": []string{"main", "stable"}}
	call("POST", "", viewer, pid, body, 403)
	var list struct {
		Items  []models.ProductVersion
		Agents []models.Agent `json:"unbound_agents"`
	}
	if err := json.Unmarshal([]byte(call("GET", "", viewer, pid, nil, 200)), &list); err != nil || len(list.Items) != 1 || !list.Items[0].IsDefault || len(list.Agents) != 1 || list.Agents[0].Name != "team" {
		t.Fatalf("初始版本/可见范围 %+v %v", list, err)
	}
	original := list.Items[0]
	if original.TargetBranch != "" || strings.Join(original.FallbackBranches, ",") != "master,main" {
		t.Fatalf("默认版本初始策略不符 %+v", original)
	}
	for _, branch := range []string{"../x", "feat a", "x.lock", "refs/heads/dev", "-bad", "x//y", "foo@{1}", "main"} {
		call("POST", "", admin, pid, map[string]any{"version_code": "BAD", "name": "错误", "target_branch": branch, "fallback_branches": []string{"main"}}, 400)
	}
	call("PATCH", fmt.Sprintf("/%d", original.ID), admin, pid, map[string]any{"target_branch": "", "fallback_branches": []string{"master", "main"}}, 200)
	create := func(body any) models.ProductVersion {
		t.Helper()
		var v models.ProductVersion
		if err := json.Unmarshal([]byte(call("POST", "", admin, pid, body, 201)), &v); err != nil || v.ID == 0 {
			t.Fatalf("新建 %+v %v", v, err)
		}
		return v
	}
	dev := create(body)
	if strings.Join(dev.FallbackBranches, ",") != "main,stable" || dev.PublishedAt != nil {
		t.Fatal(dev)
	}
	call("POST", "", admin, pid, body, 409)
	pathID := func(id uint) string { return fmt.Sprintf("/%d", id) }
	call("PATCH", pathID(dev.ID), admin, b.Product.ID, map[string]any{"name": "跨域"}, 404)
	call("PATCH", pathID(original.ID), admin, pid, map[string]any{"is_default": false}, 409)
	call("PATCH", pathID(original.ID), admin, pid, map[string]any{"status": "ARCHIVED"}, 409)
	call("PATCH", pathID(dev.ID), viewer, pid, map[string]any{"is_default": true}, 403)
	save(&models.VersionRepoOverride{VersionID: dev.ID, ProductID: pid, PlatformRepoID: uint64(repo.ID), Enabled: true, RefType: "TAG", BranchOrTag: "v1"})
	save(&models.ProtoGovernanceConfig{ProductID: pid, VersionID: dev.ID, ConfigJSON: []byte(`{"global":{"strip_pg_segment":true}}`), ConfigSHA256: "abc"})
	save(&models.GitRepo{ProductID: &pid, VersionID: dev.ID, Name: repo.Name, PlatformRepoID: uint64(repo.ID), LastSyncCommit: "dev", ExportTargetRepoDir: "custom"})
	if err := db.Model(&dev).Update("active_fingerprint", "live").Error; err != nil {
		t.Fatal(err)
	}
	copyFromDefault := create(map[string]any{"version_code": "DEF_COPY", "name": "继承默认", "copy_from_version_id": original.ID})
	if copyFromDefault.TargetBranch != "" || strings.Join(copyFromDefault.FallbackBranches, ",") != "master,main" {
		t.Fatalf("复制默认版本应保留空目标分支与回退链 %+v", copyFromDefault)
	}
	copyBody := map[string]any{"version_code": "QA", "name": "验收", "copy_from_version_id": dev.ID}
	call("POST", "", admin, b.Product.ID, copyBody, 404)
	if err := db.Model(&a.Module).Update("repo_id", nil).Error; err != nil {
		t.Fatal(err)
	}
	call("POST", "", admin, pid, copyBody, 409)
	if err := db.Model(&a.Module).Update("repo_id", repo.ID).Error; err != nil {
		t.Fatal(err)
	}
	qa := create(copyBody)
	if qa.TargetBranch != dev.TargetBranch || len(qa.FallbackBranches) != 2 || qa.ActiveFingerprint != "" || qa.IsDefault {
		t.Fatal(qa)
	}
	var gr models.GitRepo
	if err := db.Where("version_id=?", qa.ID).First(&gr).Error; err != nil || gr.ExportTargetRepoDir != "custom" || gr.LastSyncCommit != "" {
		t.Fatalf("只复制配置 %+v %v", gr, err)
	}
	for _, model := range []any{&models.VersionRepoOverride{}, &models.ProtoGovernanceConfig{}} {
		var count int64
		if err := db.Model(model).Where("version_id=?", qa.ID).Count(&count).Error; err != nil || count != 1 {
			t.Fatalf("复制 %T %d %v", model, count, err)
		}
	}
	var wg sync.WaitGroup
	for _, id := range []uint{dev.ID, qa.ID, original.ID, dev.ID} {
		wg.Go(func() {
			w := doProdReq(r, "PATCH", path+pathID(id), admin, pid, map[string]any{"is_default": true})
			if w.Code != 200 {
				t.Errorf("并发切换 %d %s", w.Code, w.Body.String())
			}
		})
	}
	wg.Wait()
	var n int64
	if err := db.Model(&models.ProductVersion{}).Where("product_id=? AND is_default AND status='ACTIVE'", pid).Count(&n).Error; err != nil || n != 1 {
		t.Fatal(n, err)
	}
	call("PATCH", pathID(qa.ID), admin, pid, map[string]any{"is_default": true}, 200)
	if v, err := models.ResolveProductVersion(db, pid, 0, true); err != nil || v.ID != qa.ID {
		t.Fatal(v, err)
	}
	archive := map[string]any{"status": "ARCHIVED"}
	if err := db.Model(&agent).Update("bound_version_id", dev.ID).Error; err != nil {
		t.Fatal(err)
	}
	call("PATCH", pathID(dev.ID), admin, pid, archive, 409)
	if err := db.Model(&agent).Update("bound_version_id", nil).Error; err != nil {
		t.Fatal(err)
	}
	job := models.ProtoSyncJob{ProductID: pid, VersionID: dev.ID, Status: "RUNNING", Scope: "ALL", CachePolicy: "CACHE_ONLY"}
	save(&job)
	call("PATCH", pathID(dev.ID), admin, pid, archive, 409)
	if err := db.Delete(&job).Error; err != nil {
		t.Fatal(err)
	}
	call("PATCH", pathID(dev.ID), admin, pid, archive, 200)
	if _, err := models.ResolveProductVersion(db, pid, dev.ID, true); err == nil {
		t.Fatal("归档池不可写")
	}
	if _, err := models.ResolveProductVersion(db, pid, dev.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := commonAudit.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	var logs []commonModels.SysAuditLog
	if err := db.Where("action LIKE 'contract_version:%'").Find(&logs).Error; err != nil || len(logs) < 4 {
		t.Fatalf("缺少版本字段审计 %d %v", len(logs), err)
	}
	raw, err := json.Marshal(logs)
	if err != nil || !strings.Contains(string(raw), "is_default") {
		t.Fatal("未记录默认值字段差异")
	}
}

func TestVersionOverridesAndPreview(t *testing.T) {
	r, db := setupProtoDocRouterAndDB(t)
	admin := generateTestJWT(t, createTestUserInDB(t, db, "override-admin", config.AdminRole))
	viewer := generateTestJWT(t, createTestUserInDB(t, db, "override-viewer", "viewer"))
	a, err := models.SeedTestProductTree(db, "PREVIEW", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := models.SeedTestProductTree(db, "OTHER", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := a.Product.ID
	repo := models.Repository{Name: "bound", URL: "https://example.org/bound.git", IsActive: true}
	if err := db.Create(&repo).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&a.Module).Update("repo_id", repo.ID).Error; err != nil {
		t.Fatal(err)
	}
	v, err := models.ResolveProductVersion(db, pid, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	storage := config.AppConfig.Storage
	t.Cleanup(func() { config.AppConfig.Storage = storage })
	config.AppConfig.Storage = config.StorageSection{CodesDir: t.TempDir(), SharedWriteEnabled: true}
	path := fmt.Sprintf("/api/product-versions/%d/", v.ID)
	check := func(method, action, token string, product uint, body any, want int) string {
		t.Helper()
		w := doProdReq(r, method, path+action, token, product, body)
		if w.Code != want {
			t.Fatalf("%s %s 得到 %d %s", method, action, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	type item = map[string]any
	pin := item{"platform_repo_id": repo.ID, "ref_type": "TAG", "enabled": true, "branch_or_tag": "release"}
	batch := func(xs ...item) item { return item{"items": xs} }
	check("PUT", "overrides", viewer, pid, batch(pin), 403)
	check("PUT", "overrides", admin, b.Product.ID, batch(pin), 404)
	check("PUT", "overrides", admin, pid, batch(pin, pin), 400)
	check("PUT", "overrides", admin, pid, batch(item{"platform_repo_id": repo.ID, "inherit": true, "enabled": false}), 400)
	check("PUT", "overrides", admin, pid, batch(pin, item{"platform_repo_id": repo.ID + 1, "enabled": false}), 404)
	check("PUT", "overrides", admin, pid, batch(item{"platform_repo_id": repo.ID, "enabled": true, "ref_type": "TAG", "branch_or_tag": "x..x"}), 400)
	for _, token := range []string{admin, viewer} {
		check("POST", "preview", token, pid, item{"cache_policy": "FETCH_MISSING"}, 403)
	}
	preview := batch(pin)
	preview["cache_policy"] = "CACHE_ONLY"
	got := check("POST", "preview", viewer, pid, preview, 200)
	for _, want := range []string{"NO_LOCAL_CACHE", "OVERRIDE", "release", `"blocking_count":1`} {
		if !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
	if got := check("GET", "overrides", viewer, pid, nil, 200); !strings.Contains(got, `"items":[]`) {
		t.Fatal(got)
	}
	var n int64
	if err := db.Model(&models.GitRepo{}).Where("product_id=?", pid).Count(&n).Error; err != nil || n != 0 {
		t.Fatal("预览不应对齐仓", n, err)
	}
	check("PUT", "overrides", admin, pid, batch(pin), 200)
	if got := check("GET", "overrides", viewer, pid, nil, 200); !strings.Contains(got, "release") {
		t.Fatal(got)
	}
	check("PUT", "overrides", admin, pid, batch(item{"platform_repo_id": repo.ID, "enabled": false}), 200)
	if got := check("POST", "preview", viewer, pid, item{"cache_policy": "CACHE_ONLY"}, 200); !strings.Contains(got, "EXCLUDED") || !strings.Contains(got, `"blocking_count":0`) {
		t.Fatal(got)
	}
	check("PUT", "overrides", admin, pid, batch(item{"platform_repo_id": repo.ID, "inherit": true}), 200)
	if got := check("GET", "overrides", viewer, pid, nil, 200); !strings.Contains(got, `"items":[]`) {
		t.Fatal(got)
	}
	if err := commonAudit.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	var logs []commonModels.SysAuditLog
	if err := db.Where("action=?", "contract_version:overrides").Find(&logs).Error; err != nil || len(logs) != 3 {
		t.Fatalf("只有三次成功的变更应落审计 %v %d", err, len(logs))
	}
	raw, err := json.Marshal(logs)
	if err != nil || !strings.Contains(string(raw), "release") {
		t.Fatalf("缺少引用变更值 %v", err)
	}
}
