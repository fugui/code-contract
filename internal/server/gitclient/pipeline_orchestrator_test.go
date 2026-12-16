package gitclient

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/gorm"
)

func TestBuildPipelineOverview_NormalizeStaleDetection(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()
	tree, verPool := testutil.SeedDefaultPool(t, db, "PO_OV")
	pid := tree.Product.ID
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		return testBuildPipelineOverviewNormalizeStaleDetection(t, ctx, tx, tree, verPool)
	}); err != nil {
		t.Fatalf("WithPool: %v", err)
	}
}

func testBuildPipelineOverviewNormalizeStaleDetection(t *testing.T, ctx context.Context, db *gorm.DB, tree models.TestProductTreeFixtures, verPool models.ProductVersion) error {
	pid := tree.Product.ID
	defCfg := DefaultGovernanceConfig()
	snap, _, _, err := SaveGovernanceConfigForProduct(ctx, db, pid, defCfg, "test-admin")
	if err != nil {
		t.Fatalf("SaveGovernanceConfigForProduct failed: %v", err)
	}

	repoActive := models.GitRepo{
		ProductID:      &pid,
		Name:           "active-svc-repo",
		PlatformRepoID: 9101,
		SourceMode:     models.GitSourceModePlatformShared,
		SyncStrategy:   models.GitSyncStrategyLocalCacheOnly,
		Provider:       models.GitProviderGitLab,
		RepoURL:        "http://mock/active-svc.git",
		DefaultBranch:  "main",
		SubsystemSlug:  "trade",
		SyncEnabled:    true,
		ProtoStatus:    models.GitRepoProtoStatusHasProto,
	}
	if err := db.Create(&repoActive).Error; err != nil {
		t.Fatal(err)
	}
	testutil.BindGovernanceRepo(t, db, repoActive, tree.Module.ID)
	bundleActive := models.GitProtoBundle{
		ProductID:        pid,
		GitRepoID:        repoActive.ID,
		BundleName:       "trade-svc",
		TargetSchemaName: "trade-svc",
		Category:         models.ProtoCategoryBusiness,
		SubdirPath:       ".",
	}
	if err := db.Create(&bundleActive).Error; err != nil {
		t.Fatal(err)
	}

	sysRepo, sysBundle, err := EnsureSystemSharedBaseRepoAndBundle(ctx, db, pid)
	if err != nil {
		t.Fatalf("EnsureSystemSharedBaseRepoAndBundle failed: %v", err)
	}

	repoDisabled := models.GitRepo{
		ProductID:      &pid,
		Name:           "excluded-legacy-repo",
		PlatformRepoID: 9102,
		SourceMode:     models.GitSourceModePlatformShared,
		SyncStrategy:   models.GitSyncStrategyLocalCacheOnly,
		Provider:       models.GitProviderGitLab,
		RepoURL:        "http://mock/excluded.git",
		DefaultBranch:  "main",
		SubsystemSlug:  "legacy",
		SyncEnabled:    false,
		ProtoStatus:    models.GitRepoProtoStatusExcluded,
	}
	if err := db.Create(&repoDisabled).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&repoDisabled).Update("sync_enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	bundleDisabled := models.GitProtoBundle{
		ProductID:        pid,
		GitRepoID:        repoDisabled.ID,
		BundleName:       "legacy",
		TargetSchemaName: "legacy",
		Category:         models.ProtoCategoryBusiness,
		SubdirPath:       ".",
	}
	if err := db.Create(&bundleDisabled).Error; err != nil {
		t.Fatal(err)
	}

	activeExpVer := ExpectedRepoNormalizerVersion(repoActive, &snap.Doc)
	sysExpVer := ExpectedRepoNormalizerVersion(*sysRepo, &snap.Doc)

	pfActive := models.ProtoFile{
		GitRepoID:         repoActive.ID,
		BundleID:          bundleActive.ID,
		TargetSchemaName:  bundleActive.TargetSchemaName,
		Category:          models.ProtoCategoryBusiness,
		FilePath:          "trade/order.proto",
		RepoFilePath:      "pg/trade/order.proto",
		CleanRelPath:      "trade/order.proto",
		NormalizerVersion: activeExpVer,
		PipelineStatus:    models.ProtoPipelineNormalized,
		ImportsJSON:       []byte(`[]`),
		SymbolsJSON:       []byte(`[]`),
		ContentSHA256:     testSHA256Hex("order"),
		LatestVersionNum:  1,
		LatestCommitSHA:   "c1",
	}
	if err := db.Create(&pfActive).Error; err != nil {
		t.Fatal(err)
	}
	pfSys := models.ProtoFile{
		GitRepoID:         sysRepo.ID,
		BundleID:          sysBundle.ID,
		TargetSchemaName:  sysBundle.TargetSchemaName,
		Category:          models.ProtoCategoryBaseLib,
		FilePath:          "sw/common.proto",
		RepoFilePath:      "sw/common.proto",
		CleanRelPath:      "sw/common.proto",
		NormalizerVersion: sysExpVer,
		PipelineStatus:    models.ProtoPipelineNormalized,
		IsHarvestedBase:   true,
		ImportsJSON:       []byte(`[]`),
		SymbolsJSON:       []byte(`[]`),
		ContentSHA256:     testSHA256Hex("common"),
		LatestVersionNum:  1,
		LatestCommitSHA:   "r4-harvest",
	}
	if err := db.Create(&pfSys).Error; err != nil {
		t.Fatal(err)
	}
	// 禁用仓残留旧版本号，不应触发阶段 ② 漂移
	pfDisabled := models.ProtoFile{
		GitRepoID:         repoDisabled.ID,
		BundleID:          bundleDisabled.ID,
		TargetSchemaName:  bundleDisabled.TargetSchemaName,
		Category:          models.ProtoCategoryBusiness,
		FilePath:          "legacy/old.proto",
		RepoFilePath:      "legacy/old.proto",
		CleanRelPath:      "legacy/old.proto",
		NormalizerVersion: "passthrough-0",
		PipelineStatus:    models.ProtoPipelineNormalized,
		ImportsJSON:       []byte(`[]`),
		SymbolsJSON:       []byte(`[]`),
		ContentSHA256:     testSHA256Hex("old"),
		LatestVersionNum:  1,
		LatestCommitSHA:   "c1",
	}
	if err := db.Create(&pfDisabled).Error; err != nil {
		t.Fatal(err)
	}

	fp, err := ComputePoolInputFingerprint(ctx, db, pid)
	if err != nil {
		t.Fatalf("ComputePoolInputFingerprint failed: %v", err)
	}
	now := time.Now().UTC()
	reconcileRun := models.ProtoPoolReconcileRun{
		ProductID:        pid,
		Status:           models.PoolReconcileStatusCompleted,
		TriggeredBy:      "test-admin",
		ConfigRevision:   snap.Doc.Revision,
		ConfigSHA256:     snap.ConfigSHA256,
		InputFingerprint: fp,
		StartedAt:        now,
		FinishedAt:       &now,
	}
	if err := db.Create(&reconcileRun).Error; err != nil {
		t.Fatal(err)
	}

	// 1. 无待审候选时，NormalizeStale / ReconcileStale / PublishStale 均为 false
	ov1, err := BuildPipelineOverviewForProduct(ctx, db, &config.AppConfig, pid)
	if err != nil {
		t.Fatalf("BuildPipelineOverview #1 failed: %v", err)
	}
	if ov1.NormalizeStale || ov1.ReconcileStale || ov1.PublishStale {
		t.Fatalf("expected all stale flags false without active candidate, got norm=%v rec=%v pub=%v", ov1.NormalizeStale, ov1.ReconcileStale, ov1.PublishStale)
	}

	// 2. 存在未收敛的 ContractCandidate -> ReconcileStale=true；完成收敛绑定 -> PublishStale=true
	cand := models.ContractCandidate{
		VersionID:        verPool.ID,
		ProductID:        pid,
		Baseline:         verPool.ActiveFingerprint,
		InputFingerprint: fp,
		ConfigRevision:   verPool.ConfigRevision,
		SyncJobID:        1,
		Data:             []byte("{}"),
		ExpiresAt:        now.Add(time.Hour),
	}
	if err := db.Create(&cand).Error; err != nil {
		t.Fatal(err)
	}
	ov2, err := BuildPipelineOverviewForProduct(ctx, db, &config.AppConfig, pid)
	if err != nil {
		t.Fatalf("BuildPipelineOverview #2 failed: %v", err)
	}
	if ov2.NormalizeStale || !ov2.ReconcileStale {
		t.Fatalf("expected NormalizeStale=false and ReconcileStale=true for pending candidate, got norm=%v rec=%v", ov2.NormalizeStale, ov2.ReconcileStale)
	}

	if err := db.Model(&cand).Update("reconcile_run_id", reconcileRun.ID).Error; err != nil {
		t.Fatal(err)
	}
	ov3, err := BuildPipelineOverviewForProduct(ctx, db, &config.AppConfig, pid)
	if err != nil {
		t.Fatalf("BuildPipelineOverview #3 failed: %v", err)
	}
	if ov3.NormalizeStale || ov3.ReconcileStale || !ov3.PublishStale {
		t.Fatalf("expected PublishStale=true after reconcile, got norm=%v rec=%v pub=%v", ov3.NormalizeStale, ov3.ReconcileStale, ov3.PublishStale)
	}

	// 3. 规则配置版本变更（ProductVersion.ConfigRevision 递增）后，旧候选触发 NormalizeStale=true
	if err := db.Model(&models.ProductVersion{}).Where("id = ?", verPool.ID).Update("config_revision", verPool.ConfigRevision+1).Error; err != nil {
		t.Fatal(err)
	}
	ov4, err := BuildPipelineOverviewForProduct(ctx, db, &config.AppConfig, pid)
	if err != nil {
		t.Fatalf("BuildPipelineOverview #4 failed: %v", err)
	}
	if !ov4.NormalizeStale {
		t.Fatalf("expected NormalizeStale=true after ProductVersion.ConfigRevision bumped, reasons=%v", ov4.NormalizeStaleReasons)
	}
	_ = strings.TrimSpace("")
	return nil
}

func TestRunPoolReconcile_HarvestedBaseNormalizerVersionMatchesOverview(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()
	tmpRoot := t.TempDir()
	incDir := filepath.Join(tmpRoot, "include")
	if err := os.MkdirAll(filepath.Join(incDir, "sw", "pg"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(incDir, "sw", "pg", "BaseType.proto"), []byte(`syntax = "proto2";
package sw.base;
message BaseMeta { optional string trace_id = 1; }
`), 0644); err != nil {
		t.Fatal(err)
	}

	tree, verPool := testutil.SeedDefaultPool(t, db, "PO_HARV")
	pid := tree.Product.ID

	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		return testRunPoolReconcileHarvestedBase(t, ctx, tx, tree, tmpRoot)
	}); err != nil {
		t.Fatalf("WithPool: %v", err)
	}
}

func testRunPoolReconcileHarvestedBase(t *testing.T, ctx context.Context, db *gorm.DB, tree models.TestProductTreeFixtures, tmpRoot string) error {
	pid := tree.Product.ID
	govDoc := DefaultGovernanceConfig()
	govDoc.Global.SharedBaseSources = []SharedBaseSourceSpec{{PathHint: "include", Priority: 1}}
	snap, _, _, err := SaveGovernanceConfigForProduct(ctx, db, pid, govDoc, "test-admin")
	if err != nil {
		t.Fatalf("SaveGovernanceConfigForProduct failed: %v", err)
	}

	repo := models.GitRepo{
		ProductID:      &pid,
		Name:           "svc-harvest-repo",
		PlatformRepoID: 9201,
		SourceMode:     models.GitSourceModePlatformShared,
		SyncStrategy:   models.GitSyncStrategyLocalCacheOnly,
		Provider:       models.GitProviderGitLab,
		RepoURL:        "http://mock/svc-harvest.git",
		DefaultBranch:  "main",
		SubsystemSlug:  "track",
		SyncEnabled:    true,
		ProtoStatus:    models.GitRepoProtoStatusHasProto,
	}
	if err := db.Create(&repo).Error; err != nil {
		t.Fatal(err)
	}
	testutil.BindGovernanceRepo(t, db, repo, tree.Module.ID)
	bundle := models.GitProtoBundle{
		ProductID:        pid,
		GitRepoID:        repo.ID,
		BundleName:       "track",
		Category:         models.ProtoCategoryBusiness,
		TargetSchemaName: "track",
		SubdirPath:       ".",
		AutoCompile:      true,
	}
	if err := db.Create(&bundle).Error; err != nil {
		t.Fatal(err)
	}

	svcContent := `syntax = "proto2";
package track.v1;
import "sw/BaseType.proto";
service HarvestCheckService {
  rpc Ping(sw.base.BaseMeta) returns (sw.base.BaseMeta);
}
`
	pfSvc := models.ProtoFile{
		GitRepoID:         repo.ID,
		BundleID:          bundle.ID,
		TargetSchemaName:  bundle.TargetSchemaName,
		Category:          models.ProtoCategoryBusiness,
		FilePath:          "track/HarvestCheckService.proto",
		RepoFilePath:      "pg/track/HarvestCheckService.proto",
		CleanRelPath:      "track/HarvestCheckService.proto",
		PackageName:       "track.v1",
		NormalizerVersion: ExpectedRepoNormalizerVersion(repo, &snap.Doc),
		PipelineStatus:    models.ProtoPipelineNormalized,
		IsUServiceSource:  true,
		ImportsJSON:       []byte(`["sw/BaseType.proto"]`),
		SymbolsJSON:       []byte(`[{"kind":"SERVICE","full_name":"track.v1.HarvestCheckService"}]`),
		ContentSHA256:     testSHA256Hex(svcContent),
		LineCount:         5,
		LatestVersionNum:  1,
		LatestCommitSHA:   "c1",
	}
	if err := db.Create(&pfSvc).Error; err != nil {
		t.Fatal(err)
	}
	verSvc := models.ProtoFileVersion{
		ProtoFileID:    pfSvc.ID,
		Version:        1,
		VersionTag:     "v1",
		SourceType:     models.ProtoSourceGitSync,
		CommitSHA:      "c1",
		ContentText:    svcContent,
		RawContentText: svcContent,
		ContentSHA256:  pfSvc.ContentSHA256,
		LineCount:      5,
		CommittedAt:    time.Now().UTC(),
	}
	if err := db.Create(&verSvc).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&pfSvc).Update("latest_version_id", verSvc.ID).Error; err != nil {
		t.Fatal(err)
	}

	baseIdx, err := BuildSharedBaseMemoryIndex(ctx, govDoc.Global.SharedBaseSources, tmpRoot, &govDoc)
	if err != nil {
		t.Fatalf("BuildSharedBaseMemoryIndex failed: %v", err)
	}
	_, report, err := RunPoolReconcile(ctx, db, PoolReconcileOptions{
		ProductID:      pid,
		AlreadyLocked:  true,
		TriggeredBy:    "test-admin",
		ClosureOnly:    true,
		StripPGSegment: true,
		CodesDir:       tmpRoot,
		ProtosDir:      filepath.Join(tmpRoot, "protos"),
		BaseIndex:      baseIdx,
	})
	if err != nil {
		t.Fatalf("RunPoolReconcile failed: %v", err)
	}
	if report.Stats.HarvestedBaseCount != 1 {
		t.Fatalf("expected 1 harvested base file, got %+v", report.Stats)
	}

	var sysRepo models.GitRepo
	if err := db.Where("product_id = ? AND platform_repo_id = ?", pid, SystemSharedBasePlatformRepoID).First(&sysRepo).Error; err != nil {
		t.Fatalf("load sysRepo failed: %v", err)
	}
	var gotHarvest models.ProtoFile
	if err := db.Where("file_path = ? AND is_harvested_base = true", "sw/BaseType.proto").First(&gotHarvest).Error; err != nil {
		t.Fatalf("load harvested base file failed: %v", err)
	}
	expectedSysVer := ExpectedRepoNormalizerVersion(sysRepo, &snap.Doc)
	if gotHarvest.NormalizerVersion != expectedSysVer {
		t.Fatalf("harvested base NormalizerVersion=%q, want %q", gotHarvest.NormalizerVersion, expectedSysVer)
	}

	ov, err := BuildPipelineOverviewForProduct(ctx, db, &config.AppConfig, pid)
	if err != nil {
		t.Fatalf("BuildPipelineOverview failed: %v", err)
	}
	if ov.NormalizeStale {
		t.Fatalf("expected NormalizeStale=false after RunPoolReconcile harvesting base file, got reasons=%v", ov.NormalizeStaleReasons)
	}
	if ov.Stage3.LiveR8QuarantinedCount != 0 || ov.Stage3.R8QuarantinedCount != report.Stats.R8QuarantinedCount || ov.Stage3.StageBQuarantinedCount != report.Stats.StageBQuarantinedCount {
		t.Fatalf("unexpected Stage3 quarantine breakdown: %+v (report=%+v)", ov.Stage3, report.Stats)
	}
	return nil
}
