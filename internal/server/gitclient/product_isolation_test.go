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
	if grAssigned.SubsystemElementID == nil || *grAssigned.SubsystemElementID != treeA.Subsystem.ID {
		t.Fatalf("expected SubsystemElementID=%d, got %v", treeA.Subsystem.ID, grAssigned.SubsystemElementID)
	}

	var grUnassigned models.GitRepo
	if err := db.Where("platform_repo_id = ?", repoUnassigned.ID).First(&grUnassigned).Error; err != nil {
		t.Fatalf("query unassigned GitRepo failed: %v", err)
	}
	if grUnassigned.ProductID != nil {
		t.Fatalf("expected nil ProductID for unassigned repo, got %d", *grUnassigned.ProductID)
	}
	if grUnassigned.SubsystemElementID != nil {
		t.Fatalf("expected nil SubsystemElementID for unassigned repo, got %d", *grUnassigned.SubsystemElementID)
	}
}

func TestAlignPlatformRepositories_UpdatesAndClearsSubsystemElementID(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()

	treeA, err := models.SeedTestProductTree(db, "PROD_UPD_A", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree A failed: %v", err)
	}
	treeB, err := models.SeedTestProductTree(db, "PROD_UPD_B", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree B failed: %v", err)
	}

	subAID := treeA.Subsystem.ID
	initSubID := subAID
	platRepo := models.Repository{
		Name:         "svc-mutable",
		URL:          "http://git.example.com/org/svc-mutable.git",
		Branch:       "main",
		ServiceGroup: "sub-a",
		SubsystemID:  &initSubID,
		IsActive:     true,
	}
	if err := db.Create(&platRepo).Error; err != nil {
		t.Fatalf("create platRepo failed: %v", err)
	}

	if _, _, _, err := AlignPlatformRepositories(ctx, db); err != nil {
		t.Fatalf("initial AlignPlatformRepositories failed: %v", err)
	}

	// 1. 切换至子系统 B
	subBID := treeB.Subsystem.ID
	if err := db.Model(&models.Repository{}).Where("id = ?", platRepo.ID).Update("subsystem_id", subBID).Error; err != nil {
		t.Fatalf("update subsystem_id to B failed: %v", err)
	}
	if _, updated, _, err := AlignPlatformRepositories(ctx, db); err != nil || updated != 1 {
		t.Fatalf("AlignPlatformRepositories switch B failed: updated=%d err=%v", updated, err)
	}
	var gr models.GitRepo
	if err := db.Where("platform_repo_id = ?", platRepo.ID).First(&gr).Error; err != nil {
		t.Fatalf("query GitRepo failed: %v", err)
	}
	if gr.ProductID == nil || *gr.ProductID != treeB.Product.ID || gr.SubsystemElementID == nil || *gr.SubsystemElementID != subBID {
		t.Fatalf("expected switch to productB=%d subB=%d, got product=%v sub=%v", treeB.Product.ID, subBID, gr.ProductID, gr.SubsystemElementID)
	}

	// 2. 指向非 subsystem 类型节点（如 Group）时，两列均应清空，防止半游离状态
	grpAID := treeA.Group.ID
	if err := db.Model(&models.Repository{}).Where("id = ?", platRepo.ID).Update("subsystem_id", grpAID).Error; err != nil {
		t.Fatalf("update subsystem_id to group failed: %v", err)
	}
	if _, updated, _, err := AlignPlatformRepositories(ctx, db); err != nil || updated != 1 {
		t.Fatalf("AlignPlatformRepositories non-subsystem failed: updated=%d err=%v", updated, err)
	}
	if err := db.Where("platform_repo_id = ?", platRepo.ID).First(&gr).Error; err != nil {
		t.Fatalf("query GitRepo failed: %v", err)
	}
	if gr.ProductID != nil || gr.SubsystemElementID != nil {
		t.Fatalf("expected nil ProductID and SubsystemElementID for non-subsystem element, got product=%v sub=%v", gr.ProductID, gr.SubsystemElementID)
	}

	// 3. 重新绑定回子系统 A 后再清空为 NULL
	if err := db.Model(&models.Repository{}).Where("id = ?", platRepo.ID).Update("subsystem_id", subAID).Error; err != nil {
		t.Fatalf("restore subsystem_id to A failed: %v", err)
	}
	if _, updated, _, err := AlignPlatformRepositories(ctx, db); err != nil || updated != 1 {
		t.Fatalf("AlignPlatformRepositories restore A failed: updated=%d err=%v", updated, err)
	}
	if err := db.Model(&models.Repository{}).Where("id = ?", platRepo.ID).Update("subsystem_id", nil).Error; err != nil {
		t.Fatalf("clear subsystem_id failed: %v", err)
	}
	if _, updated, _, err := AlignPlatformRepositories(ctx, db); err != nil || updated != 1 {
		t.Fatalf("AlignPlatformRepositories clear failed: updated=%d err=%v", updated, err)
	}
	if err := db.Where("platform_repo_id = ?", platRepo.ID).First(&gr).Error; err != nil {
		t.Fatalf("query GitRepo failed: %v", err)
	}
	if gr.ProductID != nil || gr.SubsystemElementID != nil {
		t.Fatalf("expected nil ProductID and SubsystemElementID after clear, got product=%v sub=%v", gr.ProductID, gr.SubsystemElementID)
	}
}

func TestSyncExistingRepoOwnershipFromPlatform_BackfillsWithoutDeactivating(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()

	treeA, err := models.SeedTestProductTree(db, "PROD_SYNC_OWN", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree failed: %v", err)
	}
	subID := treeA.Subsystem.ID
	pid := treeA.Product.ID

	platRepo := models.Repository{
		Name:        "svc-backfill",
		URL:         "http://git.example.com/org/svc-backfill.git",
		Branch:      "main",
		SubsystemID: &subID,
		IsActive:    true,
	}
	if err := db.Create(&platRepo).Error; err != nil {
		t.Fatalf("create platRepo failed: %v", err)
	}

	// 模拟线上存量状态：有 product_id 但 subsystem_element_id IS NULL
	grNeedBackfill := models.GitRepo{
		ProductID:          &pid,
		SubsystemElementID: nil,
		PlatformRepoID:     uint64(platRepo.ID),
		Name:               "svc-backfill",
		RepoURL:            platRepo.URL,
		SyncEnabled:        true,
	}
	// 模拟无对应 repositories 记录的既有仓（不应被停用）
	grOrphan := models.GitRepo{
		ProductID:          &pid,
		SubsystemElementID: &subID,
		PlatformRepoID:     999999,
		Name:               "svc-orphan",
		RepoURL:            "http://git.example.com/org/svc-orphan.git",
		SyncEnabled:        true,
	}
	if err := db.Create(&grNeedBackfill).Error; err != nil {
		t.Fatalf("create grNeedBackfill failed: %v", err)
	}
	if err := db.Create(&grOrphan).Error; err != nil {
		t.Fatalf("create grOrphan failed: %v", err)
	}

	updated, err := SyncExistingRepoOwnershipFromPlatform(ctx, db)
	if err != nil {
		t.Fatalf("SyncExistingRepoOwnershipFromPlatform failed: %v", err)
	}
	if updated != 1 {
		t.Fatalf("expected 1 updated repo, got %d", updated)
	}

	var reloaded models.GitRepo
	if err := db.First(&reloaded, grNeedBackfill.ID).Error; err != nil {
		t.Fatalf("reload grNeedBackfill failed: %v", err)
	}
	if reloaded.SubsystemElementID == nil || *reloaded.SubsystemElementID != subID {
		t.Fatalf("expected SubsystemElementID=%d, got %v", subID, reloaded.SubsystemElementID)
	}

	var reloadedOrphan models.GitRepo
	if err := db.First(&reloadedOrphan, grOrphan.ID).Error; err != nil {
		t.Fatalf("reload grOrphan failed: %v", err)
	}
	if !reloadedOrphan.SyncEnabled {
		t.Fatalf("expected grOrphan SyncEnabled to remain true")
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

func TestSyncSummary_CurrentProductOnly(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()
	a, err := models.SeedTestProductTree(db, "SUMMARY_A", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := models.SeedTestProductTree(db, "SUMMARY_B", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tree := range []models.TestProductTreeFixtures{a, b} {
		name := tree.Product.Identifier
		repo := models.Repository{Name: name, URL: "https://example.org/" + name + ".git", IsActive: true, ServiceGroup: name}
		if err := db.Create(&repo).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&tree.Module).Update("repo_id", repo.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&models.GitRepo{ProductID: &tree.Product.ID, PlatformRepoID: uint64(repo.ID), Name: name, RepoURL: repo.URL}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&models.GitRepo{ProductID: &a.Product.ID, PlatformRepoID: SystemSharedBasePlatformRepoID, Name: "R4"}).Error; err != nil {
		t.Fatal(err)
	}
	sum, err := GetSyncSummaryForProduct(ctx, db, false, a.Product.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sum.PlatformActiveTotal != 1 || sum.AlignedTotal != 1 || sum.PendingCount != 1 || len(sum.ServiceGroups) != 1 || sum.ServiceGroups[0] != a.Product.Identifier {
		t.Fatalf("统计必须仅包含当前产品的活跃平台仓，实际 %+v", sum)
	}
}
