package gitclient

import (
	"context"
	"errors"
	"testing"

	"code-contract/models"
)

func TestPipelineLock_PerProductIsolation(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()

	lock1, err := TryAcquirePipelineLock(ctx, db, PipelineLockHolder{
		ProductID: 101,
		JobType:   "PIPELINE_RUN",
		JobID:     1,
		Holder:    "alice",
	})
	if err != nil {
		t.Fatalf("product 101 acquire lock failed: %v", err)
	}
	defer lock1.Release()

	// 不同产品的流水线锁互不阻塞
	lock2, err := TryAcquirePipelineLock(ctx, db, PipelineLockHolder{
		ProductID: 202,
		JobType:   "PIPELINE_RUN",
		JobID:     2,
		Holder:    "bob",
	})
	if err != nil {
		t.Fatalf("product 202 acquire lock should succeed concurrently, got: %v", err)
	}
	defer lock2.Release()

	// 同产品重复抢锁返回 ErrPipelineLocked
	_, errDup := TryAcquirePipelineLock(ctx, db, PipelineLockHolder{
		ProductID: 101,
		JobType:   "RECONCILE",
		Holder:    "charlie",
	})
	if !errors.Is(errDup, ErrPipelineLocked) {
		t.Fatalf("expected ErrPipelineLocked for duplicate lock on product 101, got: %v", errDup)
	}
}

func TestAlignPlatformRepositories_ResolvesProductAndUnassigned(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()

	treeA, err := models.SeedTestProductTree(db, "PROD_ALIGN_A", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree failed: %v", err)
	}
	subID := treeA.Subsystem.ID

	repoWithSub := models.Repository{
		Name:         "svc-with-sub",
		URL:          "http://git.example.com/org/svc-with-sub.git",
		Branch:       "main",
		ServiceGroup: "sub-a",
		SubsystemID:  &subID,
		IsActive:     true,
	}
	if err := db.Create(&repoWithSub).Error; err != nil {
		t.Fatalf("create repoWithSub failed: %v", err)
	}

	repoUnassigned := models.Repository{
		Name:         "svc-unassigned",
		URL:          "http://git.example.com/org/svc-unassigned.git",
		Branch:       "main",
		ServiceGroup: "legacy",
		SubsystemID:  nil,
		IsActive:     true,
	}
	if err := db.Create(&repoUnassigned).Error; err != nil {
		t.Fatalf("create repoUnassigned failed: %v", err)
	}

	created, _, _, err := AlignPlatformRepositories(ctx, db)
	if err != nil {
		t.Fatalf("AlignPlatformRepositories failed: %v", err)
	}
	if created != 2 {
		t.Fatalf("expected 2 created repos, got %d", created)
	}

	var grAssigned models.GitRepo
	if err := db.Where("platform_repo_id = ?", repoWithSub.ID).First(&grAssigned).Error; err != nil {
		t.Fatalf("query assigned GitRepo failed: %v", err)
	}
	if grAssigned.ProductID == nil || *grAssigned.ProductID != treeA.Product.ID {
		t.Fatalf("expected ProductID=%d, got %v", treeA.Product.ID, grAssigned.ProductID)
	}

	var grUnassigned models.GitRepo
	if err := db.Where("platform_repo_id = ?", repoUnassigned.ID).First(&grUnassigned).Error; err != nil {
		t.Fatalf("query unassigned GitRepo failed: %v", err)
	}
	if grUnassigned.ProductID != nil {
		t.Fatalf("expected nil ProductID for unassigned repo, got %d", *grUnassigned.ProductID)
	}
}

func TestPoolReconcile_AndFingerprint_PerProductIsolation(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	cfg := isolatedStorageConfig(t)
	ctx := context.Background()

	createForProduct := func(pid uint, name string, platID uint64, filePath string) {
		_, b, pf := createPoolRepoBundleFile(t, db, name, platID, "sub", name+"-bundle", name+"-schema", models.ProtoCategoryBusiness, filePath, "syntax = \"proto2\";\npackage demo;\nmessage M { optional int32 id = 1; }\n", nil)
		_ = db.Model(&models.GitRepo{}).Where("id = ?", pf.GitRepoID).Update("product_id", pid).Error
		_ = db.Model(&models.GitProtoBundle{}).Where("id = ?", b.ID).Update("product_id", pid).Error
	}

	const sharedLogicalPath = "shared/common/SamePath.proto"
	createForProduct(11, "repo-p11", 9101, sharedLogicalPath)
	createForProduct(12, "repo-p12", 9102, sharedLogicalPath)

	fp11, err := ComputePoolInputFingerprint(ctx, db, 11)
	if err != nil {
		t.Fatalf("ComputePoolInputFingerprint(11) failed: %v", err)
	}
	fp12, err := ComputePoolInputFingerprint(ctx, db, 12)
	if err != nil {
		t.Fatalf("ComputePoolInputFingerprint(12) failed: %v", err)
	}
	if fp11 == "" || fp12 == "" || fp11 == fp12 {
		t.Fatalf("expected distinct non-empty fingerprints for product 11 (%s) and 12 (%s)", fp11, fp12)
	}

	run11, rep11, err := RunPoolReconcile(ctx, db, PoolReconcileOptions{
		ProductID:   11,
		CodesDir:    cfg.Storage.CodesDir,
		ProtosDir:   ResolveProductProtosDir(cfg, 11),
		TriggeredBy: "admin",
	})
	if err != nil {
		t.Fatalf("RunPoolReconcile(11) failed: %v", err)
	}
	if run11.ProductID != 11 || rep11.Stats.TotalFiles != 1 {
		t.Fatalf("expected product 11 reconcile total_files=1 (isolated from product 12), got product=%d stats=%+v", run11.ProductID, rep11.Stats)
	}

	run12, rep12, err := RunPoolReconcile(ctx, db, PoolReconcileOptions{
		ProductID:   12,
		CodesDir:    cfg.Storage.CodesDir,
		ProtosDir:   ResolveProductProtosDir(cfg, 12),
		TriggeredBy: "admin",
	})
	if err != nil {
		t.Fatalf("RunPoolReconcile(12) failed: %v", err)
	}
	if run12.ProductID != 12 || rep12.Stats.TotalFiles != 1 {
		t.Fatalf("expected product 12 reconcile total_files=1, got product=%d stats=%+v", run12.ProductID, rep12.Stats)
	}
}
