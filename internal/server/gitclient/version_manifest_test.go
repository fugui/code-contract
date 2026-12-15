package gitclient

import (
	"context"
	"errors"
	"testing"

	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/gorm"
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
	if err := models.UpgradeContractPools(db, func(*gorm.DB, models.ProductVersion) error { return nil }); err != nil {
		t.Fatal(err)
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
	if err == nil || job.NoCacheCount != 1 || job.Status == "COMPLETED" {
		t.Fatalf("不能离线回退 %+v %v", job, err)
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
