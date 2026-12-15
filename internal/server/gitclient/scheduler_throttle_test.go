package gitclient

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	commonModels "code-common/backend/models"
	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"
)

func TestScheduler_ThrottleOnlyWhenFetchingRemote(t *testing.T) {
	db, reg := setupGitClientTestDB(t)
	ctx := context.Background()

	oldCfg := config.AppConfig
	codesDir := filepath.Join(t.TempDir(), "codes")
	protosDir := filepath.Join(t.TempDir(), "protos")
	config.AppConfig.Storage.CodesDir = codesDir
	config.AppConfig.Storage.ProtosDir = protosDir
	config.AppConfig.Storage.SharedWriteEnabled = false
	defer func() {
		config.AppConfig = oldCfg
	}()

	owner := commonModels.User{Username: "throttle_owner", Name: "throttle_owner", Email: "throttle@example.com", Password: "hashed_password"}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatalf("create user failed: %v", err)
	}

	makeRepo := func(name, url, strategy string) models.GitRepo {
		plat := commonModels.Repository{
			Name:     name,
			URL:      url,
			HTTPURL:  url,
			OwnerID:  owner.ID,
			Branch:   "main",
			IsActive: true,
		}
		if err := db.Create(&plat).Error; err != nil {
			t.Fatalf("create platform repo failed: %v", err)
		}
		pid := testutil.BindPlatformRepos(t, db, plat)
		repo := models.GitRepo{ProductID: &pid,
			PlatformRepoID: uint64(plat.ID),
			Name:           name,
			RepoURL:        url,
			DefaultBranch:  "main",
			SyncStrategy:   strategy,
		}
		if err := db.Create(&repo).Error; err != nil {
			t.Fatalf("create git repo failed: %v", err)
		}
		return repo
	}

	// 1. CACHE_ONLY（以及 SharedWriteEnabled=false）不应触发按 host 限速排队
	sched := NewSyncScheduler(db, reg, nil, &config.AppConfig)
	sched.hostMinGap = 150 * time.Millisecond

	r1 := makeRepo("cache-only-1", "http://127.0.0.1:1/org/repo1.git", models.GitSyncStrategyLocalCacheOnly)
	r2 := makeRepo("cache-only-2", "http://127.0.0.1:1/org/repo2.git", models.GitSyncStrategyLocalCacheOnly)

	start := time.Now()
	if _, err := sched.TriggerRepoSync(ctx, r1.ID, PipelineOptions{CachePolicy: models.SyncCachePolicyCacheOnly}); err != nil {
		t.Logf("cache-only r1 returned expected non-fatal error: %v", err)
	}
	if _, err := sched.TriggerRepoSync(ctx, r2.ID, PipelineOptions{CachePolicy: models.SyncCachePolicyCacheOnly}); err != nil {
		t.Logf("cache-only r2 returned expected non-fatal error: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= 120*time.Millisecond {
		t.Fatalf("CACHE_ONLY 不应触发 hostMinGap 排队，耗时过长: %v", elapsed)
	}

	sched.hostMu.Lock()
	cacheOnlyHits := len(sched.hostLastHit)
	sched.hostMu.Unlock()
	if cacheOnlyHits != 0 {
		t.Fatalf("CACHE_ONLY 模式下 hostLastHit 应为空，实际=%d", cacheOnlyHits)
	}

	// 2. FETCH_MISSING + SharedWriteEnabled=true 时仍须正常按 host 限速
	config.AppConfig.Storage.SharedWriteEnabled = true
	r3 := makeRepo("fetch-1", "http://127.0.0.1:1/org/repo3.git", models.GitSyncStrategyFetchAndRead)
	r4 := makeRepo("fetch-2", "http://127.0.0.1:1/org/repo4.git", models.GitSyncStrategyFetchAndRead)

	startFetch := time.Now()
	if _, err := sched.TriggerRepoSync(ctx, r3.ID, PipelineOptions{CachePolicy: models.SyncCachePolicyFetchMissing, SharedWriteEnabled: true}); err == nil {
		t.Fatalf("expected unreachable remote fetch r3 to fail")
	}
	if _, err := sched.TriggerRepoSync(ctx, r4.ID, PipelineOptions{CachePolicy: models.SyncCachePolicyFetchMissing, SharedWriteEnabled: true}); err == nil {
		t.Fatalf("expected unreachable remote fetch r4 to fail")
	}
	if elapsed := time.Since(startFetch); elapsed < 120*time.Millisecond {
		t.Fatalf("FETCH_MISSING + SharedWriteEnabled=true 应触发按 host 限速（>=150ms），实际耗时: %v", elapsed)
	}

	sched.hostMu.Lock()
	_, hitRecorded := sched.hostLastHit["127.0.0.1:1"]
	sched.hostMu.Unlock()
	if !hitRecorded {
		t.Fatalf("FETCH_MISSING 模式下应记录 127.0.0.1:1 的限速时间戳")
	}
}
