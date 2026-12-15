package gitclient

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"code-contract/config"
	"code-contract/internal/server/decoder"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/gorm"
)

func versionFixture(t *testing.T) (*gorm.DB, config.StorageSection, VersionRunRequest, string) {
	t.Helper()
	db := testutil.SetupContractDB(t)
	a, err := models.SeedTestProductTree(db, "PUBLISH", nil)
	if err != nil {
		t.Fatal(err)
	}
	const api = `syntax="proto3"; package example;
message Req { string query=1; }
message Rsp {}
service Echo { rpc Search(Req) returns(Rsp); }`
	remote := createBareGitRepoWithCommits(t, "main", []map[string]string{
		{"README": "empty"}, {"pg/api.proto": api}, {"pg/api.proto": `syntax="proto3"; import "missing.proto"; message Bad { Missing data=1; }`},
		{"pg/api.proto": strings.Replace(api, "query=1;", "query=1; int32 limit=2;", 1)}, {"pg/api.proto": "syntax=;"}})
	p := models.Repository{Name: "api", URL: remote, IsActive: true, Branch: "target"}
	if err = db.Create(&p).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&a.Module).Update("repo_id", p.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err = models.UpgradeContractPools(db, func(*gorm.DB, models.ProductVersion) error { return nil }); err != nil {
		t.Fatal(err)
	}
	v, err := models.ResolveProductVersion(db, a.Product.ID, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&v).Update("target_branch", "target").Error; err != nil {
		t.Fatal(err)
	}
	st := config.StorageSection{Root: t.TempDir(), PrivateRefFetchEnabled: true}
	req := VersionRunRequest{SyncAllRequest: SyncAllRequest{ProductID: a.Product.ID, VersionID: v.ID, CachePolicy: "FETCH_MISSING", TriggeredBy: "tester"}, Action: "RUN"}
	return db, st, req, remote
}

func TestVersionPublish(t *testing.T) {
	db, st, req, remote := versionFixture(t)
	run := func(head string) (*VersionRunResult, error) {
		t.Helper()
		runGitFixtureCmd(t, remote, "update-ref", "refs/heads/target", head)
		return ExecuteVersionPipeline(context.Background(), db, st, req)
	}
	check := func(table any, want int64) {
		t.Helper()
		var n int64
		if err := db.Model(table).Count(&n).Error; err != nil || n != want {
			t.Fatalf("%T count=%d want=%d err=%v", table, n, want, err)
		}
	}
	for _, head := range []string{"main", "main~2"} {
		if _, err := run(head); err == nil {
			t.Fatal("首发失败仍通过", head)
		}
		v, err := models.ResolveProductVersion(db, req.ProductID, req.VersionID, false)
		if err != nil || v.PublishedAt != nil {
			t.Fatal(v, err)
		}
		check(&models.ProtoSchema{}, 0)
		check(&models.ProtoFile{}, 0)
	}
	res, err := run("main~3")
	if err != nil || res.Publish.Status != "COMPLETED" {
		t.Fatal(res, err)
	}
	var f models.ProtoFile
	var op models.ProtoOperation
	if err = db.First(&f).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.First(&op).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&op).Update("diff_ignore_paths", `["query"]`).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = run("main~2"); err == nil {
		t.Fatal("缺少依赖仍通过")
	}
	if err = db.Exec("CREATE FUNCTION fail_switch() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'rollback switch'; END $$; CREATE TRIGGER fail_switch BEFORE INSERT ON contract_proto_operations FOR EACH ROW EXECUTE FUNCTION fail_switch()").Error; err != nil {
		t.Fatal(err)
	}
	if _, err = run("main~1"); err == nil || !strings.Contains(err.Error(), "rollback switch") {
		t.Fatal("预期事务回滚", err)
	}
	if err = db.Exec("DROP TRIGGER fail_switch ON contract_proto_operations").Error; err != nil {
		t.Fatal(err)
	}
	for i, head := range []string{"main~3", "main~1", "main~1"} {
		res, err = run(head)
		if err != nil {
			t.Fatal(res, err)
		}
		var file models.ProtoFile
		var current models.ProtoOperation
		if err = db.First(&file, f.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err = db.First(&current).Error; err != nil {
			t.Fatal(err)
		}
		if file.LatestVersionNum != 1+min(i, 1) || (current.SchemaID == op.SchemaID) != (i == 0) || string(current.DiffIgnorePaths) != `["query"]` {
			t.Fatal(file, current)
		}
		check(&models.ProtoFileVersion{}, 1)
		check(&models.ProtoSchema{}, 1)
		check(&models.ContractCandidate{}, 0)
	}
	dir := st.GetVersionProtosDir(req.ProductID, req.VersionID)
	if err = os.Remove(filepath.Join(dir, ".fingerprint")); err != nil {
		t.Fatal(err)
	}
	// 模拟数据库已经完成发布、进程尚未收尾时中断。
	if err = db.Model(res.Pipeline).Update("status", "RUNNING").Error; err != nil {
		t.Fatal(err)
	}
	if err = RecoverVersionPools(context.Background(), db, st); err != nil {
		t.Fatal(err)
	}
	if err = db.First(res.Pipeline, res.Pipeline.ID).Error; err != nil || res.Pipeline.Status != "COMPLETED" {
		t.Fatal("已提交任务须按发布结果恢复", err, res.Pipeline.Status)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".fingerprint"))
	if err != nil || strings.TrimSpace(string(data)) != res.Publish.InputFingerprint {
		t.Fatal(string(data), err)
	}
	res, err = run("main~4")
	if err != nil || res.Publish.BreakingBlockedCount == 0 {
		t.Fatal(res, err)
	}
	check(&models.ProtoOperation{}, 1)
	req.Action = "APPROVE"
	req.PublishRunID = res.Publish.ID
	res, err = run("main~4")
	if err != nil || res.Publish.Status != "COMPLETED" {
		t.Fatal(res, err)
	}
	for _, table := range []any{&models.ProtoFile{}, &models.ProtoFileVersion{}, &models.ProtoSchema{}, &models.ProtoOperation{}, &models.ProtoDocSymbol{}, &models.ContractCandidate{}} {
		check(table, 0)
	}
}

func TestVersionPreviewStale(t *testing.T) {
	db, st, req, remote := versionFixture(t)
	req.PublishMode = "PREVIEW"
	runGitFixtureCmd(t, remote, "update-ref", "refs/heads/target", "main~3")
	res, err := ExecuteVersionPipeline(t.Context(), db, st, req)
	if err != nil || res.Publish.Status != "PREVIEW_READY" {
		t.Fatal(res, err)
	}
	runGitFixtureCmd(t, remote, "update-ref", "refs/heads/target", "main~1")
	req.Action = "CONFIRM"
	req.PublishRunID = res.Publish.ID
	if _, err = ExecuteVersionPipeline(t.Context(), db, st, req); !errors.Is(err, ErrInputChanged) {
		t.Fatal("应拒绝过期预览", err)
	}
	var n int64
	if err = db.Model(&models.ProtoFile{}).Count(&n).Error; err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestVersionDecoderIsolation(t *testing.T) {
	db, st, req, remote := versionFixture(t)
	v := models.ProductVersion{ProductID: req.ProductID, VersionCode: "DEV", Name: "开发", TargetBranch: "dev"}
	if err := db.Create(&v).Error; err != nil {
		t.Fatal(err)
	}
	runGitFixtureCmd(t, remote, "update-ref", "refs/heads/target", "main~3")
	runGitFixtureCmd(t, remote, "update-ref", "refs/heads/dev", "main~1")
	reg, err := decoder.NewRegistry(db)
	if err != nil {
		t.Fatal(err)
	}
	tasks := make(chan error, 2)
	for _, vid := range []uint{v.ID, req.VersionID} {
		go func(r VersionRunRequest) {
			r.VersionID = vid
			_, err := ExecuteVersionPipeline(t.Context(), db, st, r)
			tasks <- err
		}(req)
	}
	for range 2 {
		if err := <-tasks; err != nil {
			t.Error(err)
		}
	}
	if t.Failed() {
		return
	}
	for range 2 {
		if err = reg.Reload(); err != nil {
			t.Fatal(err)
		}
		def, err := reg.ForVersion(req.ProductID, 0)
		if err != nil {
			t.Fatal(err)
		}
		other, err := reg.ForVersion(req.ProductID, v.ID)
		if err != nil {
			t.Fatal(err)
		}
		a, b := def.CurrentForProduct(req.ProductID), other.CurrentForProduct(req.ProductID)
		if a.VersionID != req.VersionID || b.VersionID != v.ID || a.Fingerprint == b.Fingerprint || len(a.Operations) != 1 || len(b.Operations) != 1 {
			t.Fatal(a, b)
		}
	}
	before, err := reg.ForVersion(req.ProductID, req.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	runGitFixtureCmd(t, remote, "update-ref", "refs/heads/target", "main~1")
	if _, err = ExecuteVersionPipeline(t.Context(), db, st, req); err != nil {
		t.Fatal(err)
	}
	after, err := reg.ForVersion(req.ProductID, req.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	if current := reg.CurrentForProduct(req.ProductID); current == nil || current.Fingerprint != after.CurrentForProduct(req.ProductID).Fingerprint {
		t.Fatal("默认解码器仍指向旧发布")
	}
	if after.CurrentForProduct(req.ProductID).Fingerprint == before.CurrentForProduct(req.ProductID).Fingerprint {
		t.Fatal("未重载")
	}
}

func TestVersionSubsetResume(t *testing.T) {
	db, st, req, remote := versionFixture(t)
	runGitFixtureCmd(t, remote, "update-ref", "refs/heads/target", "main~3")
	var node models.PlatformArchElement
	if err := db.Where("type=?", models.ArchElemTypeGroup).First(&node).Error; err != nil {
		t.Fatal(err)
	}
	other := createBareGitRepoWithCommits(t, "target", []map[string]string{{"README": "empty"}})
	repo := models.Repository{Name: "other", URL: other, IsActive: true, Branch: "target"}
	if err := db.Create(&repo).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&node).Update("repo_id", repo.ID).Error; err != nil {
		t.Fatal(err)
	}
	var ids []uint64
	if err := models.WithPool(db, req.ProductID, req.VersionID, func(tx *gorm.DB) error {
		_, _, _, err := AlignProductRepositories(t.Context(), tx, req.ProductID)
		if err != nil {
			return err
		}
		return tx.Model(&models.GitRepo{}).Order("id").Pluck("id", &ids).Error
	}); err != nil || len(ids) != 2 {
		t.Fatal(ids, err)
	}
	req.Scope = "SELECTED"
	req.Action = "COLLECT"
	req.RepoIDs = ids[:1]
	one, err := ExecuteVersionPipeline(t.Context(), db, st, req)
	if err != nil || one.Sync.TotalRepos != 1 {
		t.Fatal(one, err)
	}
	req.RepoIDs = ids[1:]
	two, err := ExecuteVersionPipeline(t.Context(), db, st, req)
	if err != nil || two.Sync.TotalRepos != 1 {
		t.Fatal(two, err)
	}
	req.Action = "RECONCILE"
	req.SyncJobID = one.Sync.ID
	if _, err = ExecuteVersionPipeline(t.Context(), db, st, req); !errors.Is(err, ErrInputChanged) {
		t.Fatal("旧任务不可续跑", err)
	}
	req.SyncJobID = two.Sync.ID
	three, err := ExecuteVersionPipeline(t.Context(), db, st, req)
	if err != nil {
		t.Fatal(err)
	}
	req.Action = "PUBLISH"
	req.ReconcileRunID = three.Reconcile.ID
	four, err := ExecuteVersionPipeline(t.Context(), db, st, req)
	if err != nil || four.Publish.PublishedCount != 1 {
		t.Fatal(four, err)
	}
}

func TestVersionRecovery(t *testing.T) {
	db, st, req, remote := versionFixture(t)
	runGitFixtureCmd(t, remote, "update-ref", "refs/heads/target", "main~3")
	req.PublishMode = models.PublishModePreview
	res, err := ExecuteVersionPipeline(t.Context(), db, st, req)
	if err != nil {
		t.Fatal(err)
	}
	var row models.ContractCandidate
	if err = db.First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&row).Update("expires_at", gorm.Expr("now()-interval '1 hour'")).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Model(res.Pipeline).Update("status", "RUNNING").Error; err != nil {
		t.Fatal(err)
	}
	lock, err := TryAcquirePipelineLock(t.Context(), db, PipelineLockHolder{ProductID: req.ProductID, VersionID: req.VersionID})
	if err != nil {
		t.Fatal(err)
	}
	if err = RecoverUpgradedPools(t.Context(), db, st); !errors.Is(err, ErrPipelineLocked) {
		t.Errorf("停写验收不得跳过忙碌池 %v", err)
	}
	err = RecoverVersionPools(t.Context(), db, st)
	lock.Release()
	if err != nil {
		t.Fatal("跳过正在发布的池", err)
	}
	if err = db.First(&row).Error; err != nil {
		t.Fatal("对账误删运行中候选", err)
	}
	if err = RecoverVersionPools(t.Context(), db, st); err != nil {
		t.Fatal(err)
	}
	if err = db.First(&row).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("残留过期候选", err)
	}
	if err = db.First(res.Pipeline, res.Pipeline.ID).Error; err != nil || res.Pipeline.Status != "FAILED" {
		t.Fatal("未关闭中断的任务", err)
	}
	if err = db.First(res.Publish, res.Publish.ID).Error; err != nil || res.Publish.Status != "REJECTED_STALE" {
		t.Fatal("未标记过期", err)
	}
}

func TestVersionBaseOnlyReadsSelectedCommits(t *testing.T) {
	req, remote, old, _ := newRefFixture(t)
	if _, err := ResolveRepoReference(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(req.CodesDir, "outside-include")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "leak.proto"), []byte(`syntax="proto3";message Outside{}`), 0644); err != nil {
		t.Fatal(err)
	}
	doc := DefaultGovernanceConfig()
	repo := models.GitRepo{PlatformRepoID: 121, VersionID: 8, RepoURL: remote, LastCollectedCommit: old, SyncEnabled: true}
	idx, err := BuildSharedBaseMemoryIndex(t.Context(), []SharedBaseSourceSpec{{PathHint: dir}}, req.CodesDir, &doc, repo)
	if err != nil || len(idx.HarvestOnDemandByImport("leak.proto", nil)) != 0 {
		t.Fatalf("R4 读了清单外工作树 %v", err)
	}
}

func TestVersionMultiBundle(t *testing.T) {
	db, st, req, remote := versionFixture(t)
	other := createBareGitRepoWithCommits(t, "target", []map[string]string{{"pg/use.proto": `syntax="proto3";package consumer;
import "api.proto";
service Other {rpc Use(example.Req) returns (example.Rsp);}`}})
	var group models.PlatformArchElement
	if err := db.Where("type=?", models.ArchElemTypeGroup).First(&group).Error; err != nil {
		t.Fatal(err)
	}
	p := models.Repository{Name: "user", URL: other, IsActive: true, Branch: "target"}
	if err := db.Create(&p).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&group).Update("repo_id", p.ID).Error; err != nil {
		t.Fatal(err)
	}
	runGitFixtureCmd(t, remote, "update-ref", "refs/heads/target", "main~3")
	r, err := ExecuteVersionPipeline(t.Context(), db, st, req)
	if err != nil || r.Publish.PublishedCount != 2 {
		t.Fatal(r, err)
	}
	var count int64
	if err = db.Model(&models.ProtoDocSymbol{}).Count(&count).Error; err != nil || count == 0 {
		t.Fatal(count, err)
	}
	var repo models.GitRepo
	if err = db.Where("name=?", "api").First(&repo).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&repo).Update("sync_enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = ExecuteVersionPipeline(t.Context(), db, st, req); err == nil {
		t.Fatal("错误沿用了被排除仓的依赖")
	}
	if err = db.Model(&models.ProtoOperation{}).Count(&count).Error; err != nil || count != 2 {
		t.Fatal(count, err)
	}
}
