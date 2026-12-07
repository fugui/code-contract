package gitclient

import (
	"context"
	"slices"
	"testing"

	"code-contract/config"
	contractModels "code-contract/models"
)

func TestSyncScheduler_ListReconcileProductIDs_HandlesNullProductID(t *testing.T) {
	db, reg := setupGitClientTestDB(t)

	zero := uint(0)
	p1 := uint(101)
	p2 := uint(202)

	repos := []contractModels.GitRepo{
		{
			ProductID:      nil,
			PlatformRepoID: 9001,
			SourceMode:     contractModels.GitSourceModePlatformShared,
			Name:           "repo-null-product",
			RepoURL:        "https://git.local/null/repo.git",
		},
		{
			ProductID:      &zero,
			PlatformRepoID: 9002,
			SourceMode:     contractModels.GitSourceModePlatformShared,
			Name:           "repo-zero-product",
			RepoURL:        "https://git.local/zero/repo.git",
		},
		{
			ProductID:      &p2,
			PlatformRepoID: 9003,
			SourceMode:     contractModels.GitSourceModePlatformShared,
			Name:           "repo-p2",
			RepoURL:        "https://git.local/p2/repo.git",
		},
		{
			ProductID:      &p1,
			PlatformRepoID: 9004,
			SourceMode:     contractModels.GitSourceModePlatformShared,
			Name:           "repo-p1-a",
			RepoURL:        "https://git.local/p1/repo-a.git",
		},
		{
			ProductID:      &p1,
			PlatformRepoID: 9005,
			SourceMode:     contractModels.GitSourceModePlatformShared,
			Name:           "repo-p1-b",
			RepoURL:        "https://git.local/p1/repo-b.git",
		},
	}
	for i := range repos {
		if err := db.Create(&repos[i]).Error; err != nil {
			t.Fatalf("create gitRepo[%d] failed: %v", i, err)
		}
	}

	cfg := config.AppConfig
	cfg.Storage.ProtosDir = t.TempDir()
	sched := NewSyncScheduler(db, reg, nil, &cfg)

	ctx := context.Background()
	pids, err := sched.listReconcileProductIDs(ctx)
	if err != nil {
		t.Fatalf("listReconcileProductIDs returned error: %v", err)
	}
	want := []uint{0, 101, 202}
	if !slices.Equal(pids, want) {
		t.Fatalf("listReconcileProductIDs = %v, want %v", pids, want)
	}

	sched.runTreeReconcileCycle(ctx)
}
