package gitclient

import (
	"context"
	"errors"
	"os/exec"
	"testing"

	"code-common/backend/gitsync"
	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/gorm"
)

func TestPipelineLock_PerProductIsolation(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()

	lock1, err := TryAcquirePipelineLock(ctx, db, PipelineLockHolder{
		ProductID: 101,
		VersionID: 1,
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
		VersionID: 1,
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
		VersionID: 1,
		JobType:   "RECONCILE",
		Holder:    "charlie",
	})
	if !errors.Is(errDup, ErrPipelineLocked) {
		t.Fatalf("expected ErrPipelineLocked for duplicate lock on product 101, got: %v", errDup)
	}
}

func TestAlignPlatformRepositories_SharedTreeBindings(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()
	a, err := models.SeedTestProductTree(db, "TREE_A", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := models.SeedTestProductTree(db, "TREE_B", nil)
	if err != nil {
		t.Fatal(err)
	}
	empty, err := models.SeedTestProductTree(db, "EMPTY", nil)
	if err != nil {
		t.Fatal(err)
	}
	shared := models.Repository{SubsystemID: &b.Subsystem.ID, Name: "shared", URL: "https://example.org/shared.git", IsActive: true, ServiceGroup: "common"}
	legacy := models.Repository{Name: "legacy", URL: "https://example.org/legacy.git", IsActive: true, SubsystemID: &a.Subsystem.ID}
	disabled := models.Repository{Name: "off", URL: "https://example.org/off.git", IsActive: true}
	for _, p := range []*models.Repository{&shared, &legacy, &disabled} {
		if err := db.Create(p).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Model(&disabled).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&b.Module).Update("repo_id", disabled.ID).Error; err != nil {
		t.Fatal(err)
	}
	other := models.PlatformArchElement{Type: models.ArchElemTypeSubsystem, Identifier: "OTHER_A", ParentID: &a.Product.ID, RepoID: &shared.ID}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	for _, node := range []*models.PlatformArchElement{&a.Module, &a.Subsystem, &b.Group} {
		if err := db.Model(node).Update("repo_id", shared.ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range []struct {
		pid  uint
		want int64
	}{{a.Product.ID, 1}, {b.Product.ID, 1}, {empty.Product.ID, 0}} {
		sum, err := GetSyncSummaryForProduct(ctx, db, false, item.pid)
		if err == nil && item.pid == a.Product.ID && (len(sum.Subsystems) != 2 || sum.Subsystems[0].ID != a.Subsystem.ID || sum.Subsystems[1].Identifier != other.Identifier) {
			t.Errorf("子系统筛选项未按绑定去重 %+v", sum.Subsystems)
		}
		if err != nil || sum.PlatformActiveTotal != item.want || sum.AlignedTotal != 0 {
			t.Errorf("首次对齐前的树上活跃数错误，产品 %d %+v %v", item.pid, sum, err)
		}
	}
	created, _, _, err := AlignPlatformRepositories(ctx, db)
	if err != nil || created != 2 {
		t.Fatalf("同一仓应分别在 A B 建档一次，实际 %d %v", created, err)
	}
	load := func(pid uint) models.GitRepo {
		t.Helper()
		var rows []models.GitRepo
		if err := db.Where("product_id = ?", pid).Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].PlatformRepoID != uint64(shared.ID) {
			t.Fatalf("产品 %d 选仓错误 %+v %v", pid, rows, err)
		}
		return rows[0]
	}
	ra, rb := load(a.Product.ID), load(b.Product.ID)
	if ra.SubsystemElementID != nil || rb.SubsystemElementID == nil || *rb.SubsystemElementID != b.Subsystem.ID || ra.ID == rb.ID || ra.Name != rb.Name {
		t.Fatalf("跨产品记录或仓级子系统错误 %+v %+v", ra, rb)
	}
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("重复启动时不应重建全局唯一索引 %v", err)
	}
	if load(a.Product.ID).SubsystemElementID != nil {
		t.Error("重启不得用其他产品的旧子系统字段覆盖多挂载归属")
	}
	if err := db.Model(&ra).Updates(map[string]any{"sync_enabled": false, "last_collected_commit": "stale"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&models.PlatformArchElement{}).Where("id IN ?", []uint{a.Subsystem.ID, a.Module.ID, other.ID}).Update("repo_id", nil).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := SyncExistingRepoOwnershipFromPlatform(ctx, db, a.Product.ID); err != nil {
		t.Fatal(err)
	}
	if row := load(a.Product.ID); row.SyncEnabled || row.ProtoStatus != models.GitRepoProtoStatusExcluded {
		t.Fatalf("解绑后必须停用 A %v", row)
	}
	if row := load(b.Product.ID); !row.SyncEnabled || row.ID != rb.ID {
		t.Fatal("解绑 A 不得改变 B")
	}
	if err := db.Model(&a.Module).Update("repo_id", shared.ID).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := AlignPlatformRepositories(ctx, db); err != nil {
		t.Fatal(err)
	}
	if row := load(a.Product.ID); row.ID != ra.ID || row.SyncEnabled || row.LastCollectedCommit != "" || row.SubsystemElementID == nil || *row.SubsystemElementID != a.Subsystem.ID {
		t.Fatalf("重挂应复用 ID、保留人工禁用并失效输入 %+v", row)
	}
	for _, active := range []bool{false, true} {
		if err := db.Model(&shared).Update("is_active", active).Error; err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := AlignPlatformRepositories(ctx, db); err != nil {
			t.Fatal(err)
		}
		if load(a.Product.ID).SyncEnabled || load(b.Product.ID).SyncEnabled != active {
			t.Fatal("平台启停不能覆盖人工选择")
		}
	}
	if err := db.Migrator().DropTable(&models.PlatformArchElement{}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := AlignPlatformRepositories(ctx, db); err == nil || !load(b.Product.ID).SyncEnabled {
		t.Fatal("读树失败必须中止，不能当成解绑")
	}
}

func TestProductSync_DeduplicatesTreeAndRejectsDetachedRetry(t *testing.T) {
	db, reg := setupGitClientTestDB(t)
	a, err := models.SeedTestProductTree(db, "SYNC_TREE", nil)
	if err != nil {
		t.Fatal(err)
	}
	repo := models.Repository{Name: "tree", URL: "https://example.org/tree.git", IsActive: true, Branch: "main"}
	if err := db.Create(&repo).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&models.PlatformArchElement{}).Where("id IN ?", []uint{a.Group.ID, a.Module.ID}).Updates(map[string]any{"repo_id": repo.ID, "subdirectory": "src/order"}).Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	cfg := config.AppConfig
	cfg.Storage.CodesDir = t.TempDir()
	cfg.Storage.ProtosDir = t.TempDir()
	source := createBareGitRepoWithCommits(t, "main", []map[string]string{{"pg/root.proto": `syntax = "proto3"; message Root {}`}})
	dir, err := gitsync.ResolveRepoLocalPath(cfg.Storage.CodesDir, repo.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := gitsync.FetchBranchToRef(ctx, cfg.Storage.CodesDir, dir, source, "main", "refs/contract/heads"); err != nil {
		t.Fatal(err)
	}
	if out, rErr := exec.Command("git", "-C", dir, "remote", "set-url", "origin", repo.URL).CombinedOutput(); rErr != nil {
		t.Fatalf("set origin url failed: %v (%s)", rErr, string(out))
	}
	ver := testutil.EnsureDefaultVersion(t, db, a.Product.ID)
	sched := NewSyncScheduler(db, reg, nil, &cfg)
	job, err := RunVersionCollection(ctx, db, cfg.Storage, SyncAllRequest{ProductID: a.Product.ID, CachePolicy: models.SyncCachePolicyCacheOnly, WaitSync: true})
	if err != nil || job.TotalRepos != 1 || job.HasProtoCount != 1 {
		t.Fatalf("只采一次且应包含顶层 pg %+v %v", job, err)
	}
	var gr models.GitRepo
	if err := db.Where("product_id = ? AND version_id = ?", a.Product.ID, ver.ID).First(&gr).Error; err != nil {
		t.Fatal(err)
	}
	gov := models.ProtoGovernanceConfig{ProductID: a.Product.ID, VersionID: ver.ID, Revision: 1, IsActive: true, ConfigJSON: []byte(`{"global":{"exclude_repo_patterns":["^tree$"]}}`)}
	if err := db.Create(&gov).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := sched.TriggerRepoSync(ctx, gr.ID, PipelineOptions{ProductID: a.Product.ID, CachePolicy: models.SyncCachePolicyCacheOnly}); !errors.Is(err, models.ErrVersionConflict) {
		t.Errorf("已退役单仓同步接口应返回 ErrVersionConflict %v", err)
	}
	job, err = RunVersionCollection(ctx, db, cfg.Storage, SyncAllRequest{ProductID: a.Product.ID, CachePolicy: models.SyncCachePolicyCacheOnly, WaitSync: true})
	if err != nil || job.TotalRepos != 0 {
		t.Errorf("治理排除后任务应为空 %+v %v", job, err)
	}
	if err := db.First(&gr, gr.ID).Error; err != nil || !gr.SyncEnabled {
		t.Errorf("临时治理排除不能覆盖人工开关 %v", err)
	}
	if err := db.Delete(&gov).Error; err != nil {
		t.Fatal(err)
	}

	if err := db.Model(&models.PlatformArchElement{}).Where("repo_id = ?", repo.ID).Update("repo_id", nil).Error; err != nil {
		t.Fatal(err)
	}
	if err := models.WithPool(db, a.Product.ID, ver.ID, func(tx *gorm.DB) error {
		_, report, err := RunPoolReconcile(ctx, tx, PoolReconcileOptions{ProductID: a.Product.ID, CodesDir: cfg.Storage.CodesDir, ProtosDir: cfg.Storage.GetVersionProtosDir(a.Product.ID, ver.ID)})
		if err != nil || report.Stats.TotalFiles != 0 {
			t.Errorf("解绑仓不得参与下一次收敛 %+v %v", report, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := sched.TriggerRepoSync(ctx, gr.ID, PipelineOptions{ProductID: a.Product.ID, CachePolicy: models.SyncCachePolicyCacheOnly}); !errors.Is(err, models.ErrVersionConflict) {
		t.Fatalf("已退役单仓同步接口应返回 ErrVersionConflict %v", err)
	}
	job, err = RunVersionCollection(ctx, db, cfg.Storage, SyncAllRequest{ProductID: a.Product.ID, CachePolicy: models.SyncCachePolicyCacheOnly, WaitSync: true})
	if err != nil || job.TotalRepos != 0 {
		t.Fatalf("空树应为零仓 %+v %v", job, err)
	}
}

func TestPoolReconcile_AndFingerprint_PerProductIsolation(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	cfg := isolatedStorageConfig(t)
	ctx := context.Background()

	createForProduct := func(pid uint, name string, platID uint64, filePath string) models.ProductVersion {
		product := models.PlatformArchElement{ID: pid, Type: "product", Identifier: name}
		sub := models.PlatformArchElement{ID: pid + 100, ParentID: &pid, Type: "subsystem", Identifier: name + "-sub"}
		if err := db.Create(&product).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&sub).Error; err != nil {
			t.Fatal(err)
		}
		ver := testutil.EnsureDefaultVersion(t, db, pid)
		if err := models.WithPool(db, pid, ver.ID, func(tx *gorm.DB) error {
			gr, _, _ := createPoolRepoBundleFile(t, tx, pid, name, platID, "sub", name+"-bundle", name+"-schema", models.ProtoCategoryBusiness, filePath, "syntax = \"proto2\";\npackage demo;\nmessage M { optional int32 id = 1; }\n", nil)
			testutil.BindGovernanceRepo(t, tx, gr, sub.ID)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return ver
	}

	const sharedLogicalPath = "shared/common/SamePath.proto"
	ver11 := createForProduct(11, "repo-p11", 9101, sharedLogicalPath)
	ver12 := createForProduct(12, "repo-p12", 9102, sharedLogicalPath)

	var fp11, fp12 string
	if err := models.WithPool(db, 11, ver11.ID, func(tx *gorm.DB) error {
		var fErr error
		fp11, fErr = ComputePoolInputFingerprint(ctx, tx, 11)
		return fErr
	}); err != nil {
		t.Fatalf("ComputePoolInputFingerprint(11) failed: %v", err)
	}
	if err := models.WithPool(db, 12, ver12.ID, func(tx *gorm.DB) error {
		var fErr error
		fp12, fErr = ComputePoolInputFingerprint(ctx, tx, 12)
		return fErr
	}); err != nil {
		t.Fatalf("ComputePoolInputFingerprint(12) failed: %v", err)
	}
	if fp11 == "" || fp12 == "" || fp11 == fp12 {
		t.Fatalf("expected distinct non-empty fingerprints for product 11 (%s) and 12 (%s)", fp11, fp12)
	}

	if err := models.WithPool(db, 11, ver11.ID, func(tx *gorm.DB) error {
		run11, rep11, err := RunPoolReconcile(ctx, tx, PoolReconcileOptions{
			ProductID:   11,
			CodesDir:    cfg.Storage.CodesDir,
			ProtosDir:   cfg.Storage.GetVersionProtosDir(11, ver11.ID),
			TriggeredBy: "admin",
		})
		if err != nil {
			t.Fatalf("RunPoolReconcile(11) failed: %v", err)
		}
		if run11.ProductID != 11 || rep11.Stats.TotalFiles != 1 {
			t.Fatalf("expected product 11 reconcile total_files=1 (isolated from product 12), got product=%d stats=%+v", run11.ProductID, rep11.Stats)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if err := models.WithPool(db, 12, ver12.ID, func(tx *gorm.DB) error {
		run12, rep12, err := RunPoolReconcile(ctx, tx, PoolReconcileOptions{
			ProductID:   12,
			CodesDir:    cfg.Storage.CodesDir,
			ProtosDir:   cfg.Storage.GetVersionProtosDir(12, ver12.ID),
			TriggeredBy: "admin",
		})
		if err != nil {
			t.Fatalf("RunPoolReconcile(12) failed: %v", err)
		}
		if run12.ProductID != 12 || rep12.Stats.TotalFiles != 1 {
			t.Fatalf("expected product 12 reconcile total_files=1, got product=%d stats=%+v", run12.ProductID, rep12.Stats)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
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
	verA := testutil.EnsureDefaultVersion(t, db, a.Product.ID)
	verB := testutil.EnsureDefaultVersion(t, db, b.Product.ID)
	vers := map[uint]uint{a.Product.ID: verA.ID, b.Product.ID: verB.ID}
	for _, tree := range []models.TestProductTreeFixtures{a, b} {
		name := tree.Product.Identifier
		repo := models.Repository{Name: name, URL: "https://example.org/" + name + ".git", IsActive: true, ServiceGroup: name}
		if err := db.Create(&repo).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&tree.Module).Update("repo_id", repo.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&models.GitRepo{VersionID: vers[tree.Product.ID], ProductID: &tree.Product.ID, PlatformRepoID: uint64(repo.ID), Name: name, RepoURL: repo.URL}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&models.GitRepo{VersionID: verA.ID, ProductID: &a.Product.ID, PlatformRepoID: SystemSharedBasePlatformRepoID, Name: "R4"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := models.WithPool(db, a.Product.ID, verA.ID, func(tx *gorm.DB) error {
		sum, err := GetSyncSummaryForProduct(ctx, tx, false, a.Product.ID)
		if err != nil {
			t.Fatal(err)
		}
		if sum.PlatformActiveTotal != 1 || sum.AlignedTotal != 1 || sum.PendingCount != 1 || len(sum.ServiceGroups) != 1 || sum.ServiceGroups[0] != a.Product.Identifier {
			t.Fatalf("统计必须仅包含当前产品的活跃平台仓，实际 %+v", sum)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
