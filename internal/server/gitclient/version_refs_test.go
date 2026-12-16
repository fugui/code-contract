package gitclient

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"code-common/backend/gitsync"
	"code-contract/models"
)

func newRefFixture(t *testing.T) (ReferenceRequest, string, string, string) {
	t.Helper()
	remote := createBareGitRepoWithCommits(t, "main", []map[string]string{
		{"pg/api.proto": `syntax="proto3"; message Old {}`},
		{"pg/api.proto": `syntax="proto3"; message Latest {}`},
	})
	git := func(args ...string) string { return runGitFixtureCmd(t, remote, args...) }
	latest := git("rev-parse", "main")
	old := git("rev-parse", "main^")
	git("branch", "same", latest)
	git("branch", "develop", old)
	git("tag", "same", old)
	git("-c", "user.name=Tests", "-c", "user.email=tests@example.org", "tag", "-a", "release", "-m", "release", latest)
	git("tag", "invalid", "main:pg/api.proto")
	req := ReferenceRequest{CodesDir: t.TempDir(), URL: remote, Policy: "FETCH_MISSING", AllowFetch: true, Target: "master", Fallbacks: []string{"develop", "main"}}
	return req, remote, old, latest
}

func TestVersionRefs_ExactRemoteAndPinnedObjects(t *testing.T) {
	ctx := context.Background()
	req, remote, old, latest := newRefFixture(t)
	local, err := gitsync.ResolveRepoLocalPath(req.CodesDir, remote)
	if err != nil {
		t.Fatal(err)
	}
	req.Preview = true
	hit, err := ResolveRepoReference(ctx, req)
	if err != nil || hit.Commit != old || hit.Source != "FALLBACK" || hit.Name != "develop" || len(hit.Attempts) != 2 {
		t.Fatalf("禁止隐式 master 改 main %+v %v", hit, err)
	}
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Fatal("预览不得创建缓存")
	}
	req.Preview = false
	hit, err = ResolveRepoReference(ctx, req)
	if err != nil || hit.Commit != old || hit.CommitTime == nil {
		t.Fatalf("拉取失败 %+v %v", hit, err)
	}
	git := func(args ...string) string { return runGitFixtureCmd(t, local, args...) }
	if got := git("for-each-ref", "--format=%(refname)"); got != "refs/contract/heads/develop" {
		t.Fatalf("只允许私有引用 %s", got)
	}
	git("update-ref", "refs/remotes/origin/develop", old)
	if err := os.WriteFile(filepath.Join(local, "keep"), []byte("dirty"), 0644); err != nil {
		t.Fatal(err)
	}
	git("add", "keep")
	index := git("ls-files", "--stage")
	runGitFixtureCmd(t, remote, "update-ref", "refs/heads/develop", latest)
	updated, err := ResolveRepoReference(ctx, req)
	if err != nil || updated.Commit != latest {
		t.Fatalf("有缓存仍要读取远端 %+v %v", updated, err)
	}
	if got := git("rev-parse", "refs/remotes/origin/develop"); got != old || git("ls-files", "--stage") != index {
		t.Fatal("平台引用或索引被改写")
	}
	if data, err := os.ReadFile(filepath.Join(local, "keep")); err != nil || string(data) != "dirty" {
		t.Fatal("工作树被改写")
	}
	repo := models.GitRepo{Name: "demo", RepoURL: remote}
	res, err := CollectRepoStageA(ctx, &repo, hit.Name, CollectConfig{CodesDir: req.CodesDir, PinnedCommit: hit.Commit, CachePolicy: "CACHE_ONLY"})
	if err != nil || len(res.Files) != 1 || string(res.Files[0].Content) != `syntax="proto3"; message Old {}` {
		t.Fatalf("引用推进后仍应读取旧 SHA %+v %v", res, err)
	}
	req.Policy = "CACHE_ONLY"
	if _, err := ResolveRepoReference(ctx, req); !errors.Is(err, ErrLocalCacheMissing) {
		t.Fatalf("本地缺目标不能自动回退 %v", err)
	}
	req.Target = "develop"
	if _, err := ResolveRepoReference(ctx, req); !errors.Is(err, ErrRefConflict) {
		t.Fatalf("缓存冲突必须阻断 %v", err)
	}
	req.Policy = "FETCH_MISSING"
	runGitFixtureCmd(t, remote, "branch", "master", old)
	if hit, err := ResolveRepoReference(ctx, reqWithTarget(req, "master")); err != nil || hit.Source != "TARGET" || hit.Commit != old {
		t.Fatal(hit, err)
	}
	runGitFixtureCmd(t, remote, "branch", "-D", "master")
	if hit, err := ResolveRepoReference(ctx, reqWithTarget(req, "master")); err != nil || hit.Source != "FALLBACK" || hit.Commit != latest {
		t.Fatal(hit, err)
	}
}

func reqWithTarget(req ReferenceRequest, target string) ReferenceRequest {
	req.Target = target
	return req
}

func TestVersionRefs_TagsAndFailureBoundaries(t *testing.T) {
	req, remote, old, latest := newRefFixture(t)
	ctx := context.Background()
	for _, tc := range []struct{ kind, name, want string }{{"BRANCH", "same", latest}, {"TAG", "same", old}, {"TAG", "release", latest}} {
		req.Pin = &models.VersionRepoOverride{Enabled: true, RefType: tc.kind, BranchOrTag: tc.name}
		for _, mode := range []string{"preview", "fetch", "offline"} {
			req.Policy = "FETCH_MISSING"
			req.Preview = mode == "preview"
			if mode == "offline" {
				req.Policy = "CACHE_ONLY"
			}
			hit, err := ResolveRepoReference(ctx, req)
			if err != nil || hit.Commit != tc.want || hit.Source != "OVERRIDE" || hit.Kind != tc.kind || len(hit.Attempts) != 1 {
				t.Fatalf("精确读取 %s %+v %v", mode, hit, err)
			}
		}
	}
	req.Policy = "FETCH_MISSING"
	req.Pin.BranchOrTag = "invalid"
	if _, err := ResolveRepoReference(ctx, req); !errors.Is(err, ErrNotCommit) {
		t.Fatalf("Tag 指向 blob 必须拒绝 %v", err)
	}
	req.Pin.BranchOrTag = "absent"
	if hit, err := ResolveRepoReference(ctx, req); !errors.Is(err, ErrRefMissing) || len(hit.Attempts) != 1 {
		t.Fatal(hit, err)
	}
	req.Pin = nil
	req.AllowFetch = false
	if _, err := ResolveRepoReference(ctx, req); !errors.Is(err, ErrFetchDisabled) {
		t.Fatal(err)
	}
	req.AllowFetch = true
	req.URL = remote + "-missing"
	if r, err := ResolveRepoReference(ctx, req); err == nil || errors.Is(err, ErrRefMissing) || len(r.Attempts) > 1 {
		t.Fatal("远端错误禁止回退", r, err)
	}
	req.URL = remote
	cancelled, cancel := context.WithTimeout(ctx, -time.Second)
	defer cancel()
	if _, err := ResolveRepoReference(cancelled, req); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestVersionRefs_RejectUnsafeCacheAndAuthFailure(t *testing.T) {
	req, remote, _, _ := newRefFixture(t)
	ctx := context.Background()
	req.Target = "main"
	req.Fallbacks = []string{"develop"}
	if _, err := ResolveRepoReference(ctx, req); err != nil {
		t.Fatal(err)
	}
	local, err := gitsync.ResolveRepoLocalPath(req.CodesDir, remote)
	if err != nil {
		t.Fatal(err)
	}
	req.Policy = "CACHE_ONLY"
	for _, bad := range []struct{ key, value string }{{"remote.origin.promisor", "true"}, {"remote.origin.url", ""}} {
		runGitFixtureCmd(t, local, "config", bad.key, bad.value)
		if _, err := ResolveRepoReference(ctx, req); !errors.Is(err, ErrRepoCorrupt) {
			t.Fatalf("缓存不能安全读取 %+v %v", bad, err)
		}
		runGitFixtureCmd(t, local, "config", "--unset", bad.key)
	}
	runGitFixtureCmd(t, local, "config", "remote.origin.url", remote)
	if err := os.WriteFile(filepath.Join(local, ".git", "refs", "contract", "heads", "main"), []byte("0000000000000000000000000000000000000001\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if hit, err := ResolveRepoReference(ctx, req); !errors.Is(err, ErrRepoCorrupt) || len(hit.Attempts) != 1 {
		t.Fatal(hit, err)
	}
	req.Policy = "FETCH_MISSING"
	req.CodesDir = t.TempDir()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\necho 'fatal: Authentication failed' >&2\nexit 128\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if hit, err := ResolveRepoReference(ctx, req); !errors.Is(err, ErrRepoAccess) || len(hit.Attempts) != 1 {
		t.Fatal(hit, err)
	}
}

func TestVersionRefs_EmptyTargetUsesFallbacksOrErrors(t *testing.T) {
	req, _, _, latest := newRefFixture(t)
	ctx := context.Background()
	req.Target = ""
	req.Fallbacks = []string{"master", "main"}
	hit, err := ResolveRepoReference(ctx, req)
	if err != nil || hit.Commit != latest || hit.Name != "main" || hit.Source != "FALLBACK" || len(hit.Attempts) != 2 || hit.Reason == "" {
		t.Fatalf("空目标分支应按回退链解析 main: %+v %v", hit, err)
	}
	req.Fallbacks = nil
	if _, err := ResolveRepoReference(ctx, req); !errors.Is(err, ErrNoTargetBranch) {
		t.Fatalf("无目标分支且无回退链应返回 ErrNoTargetBranch: %v", err)
	}
}
