package gitclient

import (
	"context"
	"sync"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestVersionSchedule(t *testing.T) {
	db, st, req, remote := versionFixture(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var repo models.Repository
	must(db.First(&repo).Error)
	v, err := models.ResolveProductVersion(db, req.ProductID, req.VersionID, true)
	must(err)
	must(db.Model(&v).Update("fallback_branches_json", datatypes.JSON(`["stable"]`)).Error)
	extra := models.ProductVersion{ProductID: v.ProductID, VersionCode: "TAG", Name: "固定", TargetBranch: "target"}
	must(db.Create(&extra).Error)
	pin := models.VersionRepoOverride{ProductID: v.ProductID, VersionID: extra.ID, PlatformRepoID: uint64(repo.ID), RefType: models.RefTag, BranchOrTag: "target", Enabled: true}
	must(db.Create(&pin).Error)
	match := func(kind, name string, want uint) VersionTarget {
		t.Helper()
		found, err := MatchVersionRefs(ctx, db, v.ProductID, uint64(repo.ID), kind, name, false)
		must(err)
		if want == 0 && len(found) == 0 {
			return VersionTarget{}
		}
		if len(found) != 1 || found[0].VersionID != want {
			t.Fatalf("%s %s 预期 #%d 得到 %+v", kind, name, want, found)
		}
		return found[0]
	}
	match(models.RefTag, "target", extra.ID)
	match(models.RefBranch, "missing", 0)
	match(models.RefBranch, "stable", v.ID)
	target := match(models.RefBranch, "target", v.ID)
	must(db.Model(&extra).Update("status", models.VersionArchived).Error)
	match(models.RefTag, "target", 0)
	runGitFixtureCmd(t, remote, "update-ref", "refs/heads/stable", "main~3")
	sched := NewSyncScheduler(db, nil, nil, &config.Config{Storage: st})
	check := func(branch, head string, want int64) {
		t.Helper()
		var r models.GitRepo
		must(db.Where("version_id=? AND platform_repo_id=?", v.ID, repo.ID).First(&r).Error)
		if r.ResolvedBranch != branch || r.LastCollectedCommit != runGitFixtureCmd(t, remote, "rev-parse", head) {
			t.Fatalf("未选取最新可见提交 %s %s", r.ResolvedBranch, r.LastCollectedCommit)
		}
		var n int64
		must(db.Model(&models.ProtoPipelineRun{}).Count(&n).Error)
		if n != want {
			t.Fatalf("流水数 %d 预期 %d", n, want)
		}
	}
	sched.runPollCycle(ctx)
	check("stable", "main~3", 1)
	gates, err := MatchVersionRefs(ctx, db, v.ProductID, uint64(repo.ID), models.RefBranch, "stable", true)
	if err != nil || len(gates) != 1 {
		t.Fatalf("生效回退未匹配 MR %+v %v", gates, err)
	}
	sched.runPollCycle(ctx)
	check("stable", "main~3", 1)
	runGitFixtureCmd(t, remote, "update-ref", "refs/heads/target", "main~3")
	must(sched.RunVersionTarget(ctx, target, "push"))
	check("target", "main~3", 2)
	lock, err := TryAcquirePipelineLock(ctx, db, PipelineLockHolder{ProductID: v.ProductID, VersionID: v.ID, JobType: "RUN"})
	must(err)
	for range 4 {
		sched.EnqueueVersion(target, "push", time.Millisecond)
	}
	time.Sleep(40 * time.Millisecond)
	runGitFixtureCmd(t, remote, "update-ref", "refs/heads/target", "main~1")
	lock.Release()
	deadline := time.Now().Add(10 * time.Second)
	for sched.PendingVersions() != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if sched.PendingVersions() != 0 {
		t.Fatal("繁忙池没有补跑")
	}
	check("target", "main~1", 3)
	// 晚到事件不能覆盖当前提交。删除目标分支后应重新选择回退。
	must(sched.RunVersionTarget(ctx, target, "push"))
	check("target", "main~1", 3)
	runGitFixtureCmd(t, remote, "update-ref", "refs/heads/stable", "main~1")
	runGitFixtureCmd(t, remote, "update-ref", "-d", "refs/heads/target")
	must(sched.RunVersionTarget(ctx, target, "push"))
	check("stable", "main~1", 4)
	must(db.Model(&models.GitRepo{}).Where("version_id=? AND platform_repo_id=?", v.ID, repo.ID).Update("sync_enabled", false).Error)
	match(models.RefBranch, "target", 0)
}

func TestVersionAdvanceDuringCollection(t *testing.T) {
	db, st, req, remote := versionFixture(t)
	sched := NewSyncScheduler(db, nil, nil, &config.Config{Storage: st})
	runGitFixtureCmd(t, remote, "update-ref", "refs/heads/target", "main~3")
	var once sync.Once
	sched.SetVersionProgress(func(pid, vid uint) func(VersionRunResult) {
		return func(r VersionRunResult) {
			if r.Sync != nil {
				once.Do(func() { runGitFixtureCmd(t, remote, "update-ref", "refs/heads/target", "main~1") })
			}
		}
	})
	sched.runPollCycle(context.Background())
	deadline := time.Now().Add(10 * time.Second)
	for sched.PendingVersions() > 0 && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	var repo models.GitRepo
	if err := db.Where("version_id=? AND platform_repo_id<>?", req.VersionID, SystemSharedBasePlatformRepoID).First(&repo).Error; err != nil {
		t.Fatal(err)
	}
	if repo.LastSyncCommit != runGitFixtureCmd(t, remote, "rev-parse", "main~1") {
		t.Fatalf("采集中推进没有补跑 %s", repo.LastSyncCommit)
	}
}

func TestVersionSchedule_DefaultFollowsRepoBranch(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, err := models.SeedTestProductTree(db, "SCH_DEF", nil)
	if err != nil {
		t.Fatal(err)
	}
	p := models.Repository{Name: "api", URL: "https://example.org/api.git", IsActive: true, Branch: "develop"}
	if err := db.Create(&p).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&tree.Module).Update("repo_id", p.ID).Error; err != nil {
		t.Fatal(err)
	}
	def, err := models.ResolveProductVersion(db, tree.Product.ID, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, branch := range []string{"develop", "master", "main"} {
		hits, err := MatchVersionRefs(ctx, db, tree.Product.ID, uint64(p.ID), models.RefBranch, branch, false)
		if err != nil || len(hits) != 1 || hits[0].VersionID != def.ID {
			t.Fatalf("push 分支 %s 未匹配默认版本: hits=%+v err=%v", branch, hits, err)
		}
	}
	// 仓库当前未激活回退分支时，MR 门禁只匹配仓库自身默认分支 develop。
	if hits, err := MatchVersionRefs(ctx, db, tree.Product.ID, uint64(p.ID), models.RefBranch, "develop", true); err != nil || len(hits) != 1 {
		t.Fatalf("MR 门禁应匹配平台仓默认分支: hits=%+v err=%v", hits, err)
	}
	if hits, err := MatchVersionRefs(ctx, db, tree.Product.ID, uint64(p.ID), models.RefBranch, "main", true); err != nil || len(hits) != 0 {
		t.Fatalf("未生效的回退分支不应触发 MR 门禁: hits=%+v err=%v", hits, err)
	}
	if hits, err := MatchVersionRefs(ctx, db, tree.Product.ID, uint64(p.ID), models.RefBranch, "other", false); err != nil || len(hits) != 0 {
		t.Fatalf("无关分支不应匹配: hits=%+v err=%v", hits, err)
	}

	dev := models.ProductVersion{
		ProductID:        tree.Product.ID,
		VersionCode:      "DEV",
		Name:             "开发版",
		Status:           models.VersionActive,
		TargetBranch:     "feature/x",
		FallbackBranches: []string{"release/2"},
	}
	if err := db.Create(&dev).Error; err != nil {
		t.Fatal(err)
	}
	for _, branch := range []string{"feature/x", "release/2", "develop", "master", "main"} {
		hits, err := MatchVersionRefs(ctx, db, tree.Product.ID, uint64(p.ID), models.RefBranch, branch, false)
		if err != nil {
			t.Fatal(err)
		}
		matchedDev := false
		for _, h := range hits {
			if h.VersionID == dev.ID {
				matchedDev = true
			}
		}
		if !matchedDev {
			t.Fatalf("push 分支 %s 未匹配自定义版本 DEV: hits=%+v", branch, hits)
		}
	}
	// MR 门禁在未激活回退分支时只匹配 feature/x。
	if hits, err := MatchVersionRefs(ctx, db, tree.Product.ID, uint64(p.ID), models.RefBranch, "feature/x", true); err != nil || len(hits) != 1 || hits[0].VersionID != dev.ID {
		t.Fatalf("MR 门禁应匹配自定义版本目标分支: hits=%+v err=%v", hits, err)
	}
	for _, nonTarget := range []string{"develop", "main"} {
		hits, err := MatchVersionRefs(ctx, db, tree.Product.ID, uint64(p.ID), models.RefBranch, nonTarget, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range hits {
			if h.VersionID == dev.ID {
				t.Fatalf("未生效的回退分支 %s 不应触发 DEV 的 MR 门禁: %+v", nonTarget, hits)
			}
		}
	}
}
