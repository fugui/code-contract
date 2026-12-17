package gitclient

import (
	"context"
	"errors"
	"testing"

	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"
)

func TestVersionManifest(t *testing.T) {
	db := testutil.SetupContractDB(t)
	a, err := models.SeedTestProductTree(db, "MANIFEST", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := a.Product.ID
	var repos []models.Repository
	for i, node := range []*models.PlatformArchElement{&a.Module, &a.Group, &a.Subsystem} {
		_, remote, old, _ := newRefFixture(t)
		if i == 0 {
			runGitFixtureCmd(t, remote, "branch", "target", old)
		}
		if i == 2 {
			remote = createBareGitRepoWithCommits(t, "main", []map[string]string{{"README": "empty"}})
			runGitFixtureCmd(t, remote, "tag", "release", "main")
		}
		p := models.Repository{Name: []string{"first", "second", "third"}[i], URL: remote, IsActive: true, Branch: "target"}
		if err := db.Create(&p).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(node).Update("repo_id", p.ID).Error; err != nil {
			t.Fatal(err)
		}
		repos = append(repos, p)
	}
	v, err := models.ResolveProductVersion(db, pid, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	v.TargetBranch = "target"
	v.FallbackBranches = []string{"develop", "main"}
	if err := db.Save(&v).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.VersionRepoOverride{ProductID: pid, VersionID: v.ID, PlatformRepoID: uint64(repos[2].ID), Enabled: true, RefType: "TAG", BranchOrTag: "release"}).Error; err != nil {
		t.Fatal(err)
	}
	st := config.StorageSection{CodesDir: t.TempDir(), PrivateRefFetchEnabled: true}
	ctx := context.Background()
	preview, err := PreviewVersion(ctx, db, st, pid, v.ID, "FETCH_MISSING", nil)
	if err != nil || preview.BlockingCount != 0 || preview.TotalRepos != 3 || len(preview.InputFingerprint) != 64 {
		t.Fatalf("预览 %+v %v", preview, err)
	}
	for i, want := range []string{"TARGET", "FALLBACK", "OVERRIDE"} {
		if preview.Items[i].Source != want {
			t.Fatal(preview)
		}
	}
	req := SyncAllRequest{ProductID: pid, VersionID: v.ID, CachePolicy: "FETCH_MISSING", InputFingerprint: preview.InputFingerprint, WaitSync: true}
	job, err := RunVersionCollection(ctx, db, st, req)
	if err != nil || job.NoProtoCount != 1 || job.HasProtoCount != 2 || job.Status != "COMPLETED" || job.InputFingerprint != preview.InputFingerprint {
		t.Fatalf("采集 %+v %v", job, err)
	}
	runGitFixtureCmd(t, repos[0].URL, "update-ref", "refs/heads/target", "main")
	if _, err := RunVersionCollection(ctx, db, st, req); !errors.Is(err, ErrInputChanged) {
		t.Fatalf("预览过期 %v", err)
	}
	req.CachePolicy = "CACHE_ONLY"
	req.InputFingerprint = ""
	job, err = RunVersionCollection(ctx, db, st, req)
	if err != nil || job.NoCacheCount != 1 || job.Status != models.SyncJobStatusPartialFailed {
		t.Fatalf("预期部分无缓存跳过并标记 PARTIAL_FAILED %+v %v", job, err)
	}
}
func TestCollectionCompleteness(t *testing.T) {
	valid := models.ProtoSyncJob{Status: "COMPLETED", TotalRepos: 3, ProcessedRepos: 3, HasProtoCount: 1, NoProtoCount: 2}
	if err := checkCollectionComplete(&valid); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*models.ProtoSyncJob){func(j *models.ProtoSyncJob) { j.Status = "PARTIAL_FAILED" }, func(j *models.ProtoSyncJob) { j.NoCacheCount = 1 }, func(j *models.ProtoSyncJob) { j.FailedCount = 1 }, func(j *models.ProtoSyncJob) { j.ProcessedRepos-- }, func(j *models.ProtoSyncJob) { j.HasProtoCount-- }} {
		j := valid
		mutate(&j)
		if checkCollectionComplete(&j) == nil {
			t.Fatal(j)
		}
	}
}

func TestVersionManifest_DefaultVersionUsesRepoBranchAndFallbacks(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, err := models.SeedTestProductTree(db, "DEFCHAIN", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := tree.Product.ID
	makeRepo := func(name, repoBranch string, extraBranches ...string) models.Repository {
		t.Helper()
		remote := createBareGitRepoWithCommits(t, "main", []map[string]string{{"pg/api.proto": `syntax="proto3"; message M {}`}})
		for _, b := range extraBranches {
			runGitFixtureCmd(t, remote, "branch", b, "main")
		}
		p := models.Repository{Name: name, URL: remote, IsActive: true, Branch: repoBranch}
		if err := db.Create(&p).Error; err != nil {
			t.Fatal(err)
		}
		node := models.PlatformArchElement{
			Identifier: name, NameCn: name, NameEn: name, Type: models.ArchElemTypeModule,
			ParentID: &tree.Group.ID, RepoID: &p.ID,
		}
		if err := db.Create(&node).Error; err != nil {
			t.Fatal(err)
		}
		return p
	}
	rDevelop := makeRepo("svc-develop", "develop", "develop")
	rMaster := makeRepo("svc-master-fb", "release", "master")
	rMain := makeRepo("svc-main-fb", "release")
	rEmpty := makeRepo("svc-empty-branch", "")
	rTag := makeRepo("svc-tag-pin", "develop")
	runGitFixtureCmd(t, rTag.URL, "tag", "v1.0.0", "main")

	def, err := models.ResolveProductVersion(db, pid, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if def.TargetBranch != "" || len(def.FallbackBranches) != 0 {
		t.Fatalf("默认版本策略不符合预期: %+v", def)
	}
	if err := db.Create(&models.VersionRepoOverride{ProductID: pid, VersionID: def.ID, PlatformRepoID: uint64(rTag.ID), Enabled: true, RefType: "TAG", BranchOrTag: "v1.0.0"}).Error; err != nil {
		t.Fatal(err)
	}
	st := config.StorageSection{CodesDir: t.TempDir(), PrivateRefFetchEnabled: true}
	preview, err := PreviewVersion(context.Background(), db, st, pid, def.ID, "FETCH_MISSING", nil)
	if err != nil || preview.BlockingCount != 0 || preview.TotalRepos != 5 {
		t.Fatalf("默认版本预览失败: %+v %v", preview, err)
	}
	byID := map[uint64]VersionInput{}
	for _, item := range preview.Items {
		byID[item.PlatformRepoID] = item
	}
	check := func(id uint64, wantSource, wantName string) {
		t.Helper()
		got := byID[id]
		if got.Source != wantSource || got.Name != wantName {
			t.Fatalf("仓 #%d 预期 (%s, %s) 得到 (%s, %s, attempts=%v, reason=%s)", id, wantSource, wantName, got.Source, got.Name, got.Attempts, got.Reason)
		}
	}
	check(uint64(rDevelop.ID), "TARGET", "develop")
	check(uint64(rMaster.ID), "FALLBACK", "master")
	check(uint64(rMain.ID), "FALLBACK", "main")
	check(uint64(rEmpty.ID), "FALLBACK", "main")
	check(uint64(rTag.ID), "OVERRIDE", "v1.0.0")
}

func TestVersionManifest_CustomVersionFallsBackToRepoBranchMasterMain(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, err := models.SeedTestProductTree(db, "CUSTOMCHAIN", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := tree.Product.ID
	makeRepo := func(name, repoBranch string, extraBranches ...string) models.Repository {
		t.Helper()
		remote := createBareGitRepoWithCommits(t, "main", []map[string]string{{"pg/api.proto": `syntax="proto3"; message M {}`}})
		for _, b := range extraBranches {
			runGitFixtureCmd(t, remote, "branch", b, "main")
		}
		p := models.Repository{Name: name, URL: remote, IsActive: true, Branch: repoBranch}
		if err := db.Create(&p).Error; err != nil {
			t.Fatal(err)
		}
		node := models.PlatformArchElement{
			Identifier: name, NameCn: name, NameEn: name, Type: models.ArchElemTypeModule,
			ParentID: &tree.Group.ID, RepoID: &p.ID,
		}
		if err := db.Create(&node).Error; err != nil {
			t.Fatal(err)
		}
		return p
	}
	rTarget := makeRepo("svc-target", "develop", "feature/x")
	rUserFB := makeRepo("svc-user-fb", "develop", "release/2")
	rRepoDef := makeRepo("svc-repo-def", "develop", "develop")
	rMaster := makeRepo("svc-master-fb", "develop", "master")
	rMain := makeRepo("svc-main-fb", "develop")
	rTag := makeRepo("svc-tag-pin", "develop")
	runGitFixtureCmd(t, rTag.URL, "tag", "v2.0.0", "main")

	dev := models.ProductVersion{
		ProductID:        pid,
		VersionCode:      "DEV",
		Name:             "开发版",
		Status:           models.VersionActive,
		TargetBranch:     "feature/x",
		FallbackBranches: []string{"release/2"},
	}
	if err := db.Create(&dev).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.VersionRepoOverride{ProductID: pid, VersionID: dev.ID, PlatformRepoID: uint64(rTag.ID), Enabled: true, RefType: "TAG", BranchOrTag: "v2.0.0"}).Error; err != nil {
		t.Fatal(err)
	}
	st := config.StorageSection{CodesDir: t.TempDir(), PrivateRefFetchEnabled: true}
	preview, err := PreviewVersion(context.Background(), db, st, pid, dev.ID, "FETCH_MISSING", nil)
	if err != nil || preview.BlockingCount != 0 || preview.TotalRepos != 6 {
		t.Fatalf("自定义版本预览失败: %+v %v", preview, err)
	}
	byID := map[uint64]VersionInput{}
	for _, item := range preview.Items {
		byID[item.PlatformRepoID] = item
	}
	check := func(id uint64, wantSource, wantName string) {
		t.Helper()
		got := byID[id]
		if got.Source != wantSource || got.Name != wantName {
			t.Fatalf("仓 #%d 预期 (%s, %s) 得到 (%s, %s, attempts=%v, reason=%s)", id, wantSource, wantName, got.Source, got.Name, got.Attempts, got.Reason)
		}
	}
	check(uint64(rTarget.ID), "TARGET", "feature/x")
	check(uint64(rUserFB.ID), "FALLBACK", "release/2")
	check(uint64(rRepoDef.ID), "FALLBACK", "develop")
	check(uint64(rMaster.ID), "FALLBACK", "master")
	check(uint64(rMain.ID), "FALLBACK", "main")
	check(uint64(rTag.ID), "OVERRIDE", "v2.0.0")
}
