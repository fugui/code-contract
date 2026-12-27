package gitclient

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/gorm"
)

func TestVersionPipelineLock(t *testing.T) {
	db := testutil.SetupContractDB(t)
	ctx := context.Background()
	holder := PipelineLockHolder{ProductID: 7, VersionID: 10, JobType: "SYNC_ALL"}
	a, err := TryAcquirePipelineLock(ctx, db, holder)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Release()
	holder.VersionID = 11
	b, err := TryAcquirePipelineLock(ctx, db, holder)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	SetActivePipelineLockJobID(5, 7, 11)
	if _, err := TryAcquirePipelineLock(ctx, db, holder); !errors.Is(err, ErrPipelineLocked) {
		t.Fatal(err)
	} else {
		var lockErr *PipelineLockError
		if !errors.As(err, &lockErr) || lockErr.Holder == nil || lockErr.Holder.JobID != 5 {
			t.Fatalf("PipelineLockError holder mismatch: %+v", lockErr)
		}
	}
	if GetActivePipelineLockHolder(7, 11).JobID != 5 || GetActivePipelineLockHolder(7, 10).JobID != 0 {
		t.Fatal("任务进度串池")
	}
	root := t.TempDir()
	st := config.StorageSection{ProtosDir: root}
	if got := st.GetVersionProtosDir(7, 10); got != filepath.Join(root, "products", "7", "versions", "10") {
		t.Fatal(got)
	}
}

func TestEnqueueGlobalMRMergeVersion_CoalescesByVersionID(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sched := NewSyncScheduler(nil, nil, nil, &config.AppConfig)
	sched.queueMu.Lock()
	sched.root = ctx
	sched.queueMu.Unlock()
	InitGlobalMRMergeScheduler(sched, time.Hour)
	defer InitGlobalMRMergeScheduler(nil, 0)

	target := VersionTarget{ProductID: 1, VersionID: 42, PlatformRepoID: 100, RepoID: 7}
	if !EnqueueGlobalMRMergeVersion(target) || !EnqueueGlobalMRMergeVersion(target) || !EnqueueGlobalMRMergeVersion(target) {
		t.Fatalf("expected EnqueueGlobalMRMergeVersion to return true")
	}
	if got := sched.PendingVersions(); got != 1 {
		t.Fatalf("expected coalesced pending versions = 1, got %d", got)
	}
	if EnqueueGlobalMRMergeVersion(VersionTarget{ProductID: 1, VersionID: 0}) {
		t.Fatalf("expected zero VersionID target to be rejected")
	}
}

func TestVersionGovernanceAlignment(t *testing.T) {
	db := testutil.SetupContractDB(t)
	ctx := context.Background()
	a, err := models.SeedTestProductTree(db, "VERSION_REPO", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := a.Product.ID
	testutil.BindGovernanceRepo(t, db, models.GitRepo{Name: "api", PlatformRepoID: 441, RepoURL: "https://example.org/api.git", DefaultBranch: "main"}, a.Module.ID)
	base, err := models.ResolveProductVersion(db, pid, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	dev := models.ProductVersion{ProductID: pid, VersionCode: "DEV", Name: "开发", TargetBranch: "dev"}
	if err := db.Create(&dev).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.VersionRepoOverride{ProductID: pid, VersionID: dev.ID, PlatformRepoID: 441, Enabled: false}).Error; err != nil {
		t.Fatal(err)
	}
	for _, v := range []models.ProductVersion{base, dev} {
		err = models.WithPool(db, pid, v.ID, func(tx *gorm.DB) error {
			if created, _, _, err := AlignProductRepositories(ctx, tx, pid); err != nil || created != 1 {
				t.Errorf("对齐 %d %v", created, err)
				return err
			}
			repo, bundle, err := EnsureSystemSharedBaseRepoAndBundle(ctx, tx, pid)
			if err != nil {
				return err
			}
			if repo.VersionID != v.ID || bundle.VersionID != v.ID {
				t.Error("共享基座串池")
			}
			snap, _, _, err := SaveGovernanceConfigForProduct(ctx, tx, pid, DefaultGovernanceConfig(), v.VersionCode)
			if err != nil {
				return err
			}
			if snap.Doc.Revision != 1 {
				t.Error("修订号串池")
			}
			scope, err := LoadCollectionScope(ctx, tx, pid)
			if err != nil {
				return err
			}
			if _, ok := scope[441]; ok != (v.ID == base.ID) {
				t.Errorf("覆写未生效 %+v", scope)
			}
			summary, err := GetSyncSummaryForProduct(ctx, tx, false, pid)
			if err != nil {
				return err
			}
			if summary.AlignedTotal != 1 || summary.VersionID != v.ID || v.ID == dev.ID && summary.ExcludedCount != 1 {
				t.Errorf("统计范围错误 %+v", summary)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
