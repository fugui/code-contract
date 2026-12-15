package gitclient

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestBuildPipelineOverview_NormalizeStaleDetection(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()

	defCfg := DefaultGovernanceConfig()
	snap, _, _, err := SaveGovernanceConfig(ctx, db, defCfg, "test-admin")
	if err != nil {
		t.Fatalf("SaveGovernanceConfig failed: %v", err)
	}

	repoActive := models.GitRepo{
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
	bundleActive := models.GitProtoBundle{
		GitRepoID:        repoActive.ID,
		BundleName:       "trade-svc",
		TargetSchemaName: "trade-svc",
		Category:         models.ProtoCategoryBusiness,
		SubdirPath:       ".",
	}
	if err := db.Create(&bundleActive).Error; err != nil {
		t.Fatal(err)
	}

	sysRepo, sysBundle, err := EnsureSystemSharedBaseRepoAndBundle(ctx, db, 0)
	if err != nil {
		t.Fatalf("EnsureSystemSharedBaseRepoAndBundle failed: %v", err)
	}

	repoDisabled := models.GitRepo{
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

	fp, err := ComputePoolInputFingerprint(ctx, db)
	if err != nil {
		t.Fatalf("ComputePoolInputFingerprint failed: %v", err)
	}
	now := time.Now().UTC()
	reconcileRun := models.ProtoPoolReconcileRun{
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

	// 1. 全池活跃仓与系统基座仓版本一致（即使存在禁用仓旧版本），不应误报 NormalizeStale
	ov1, err := BuildPipelineOverview(ctx, db, &config.AppConfig)
	if err != nil {
		t.Fatalf("BuildPipelineOverview #1 failed: %v", err)
	}
	if ov1.NormalizeStale {
		t.Fatalf("expected NormalizeStale=false when versions match, got reasons=%v", ov1.NormalizeStaleReasons)
	}

	// 2. 全局规则配置变更后：重洗前 NormalizeStale=true & ReconcileStale=true；
	// 仅重洗文件版本（未重跑阶段 ③）后，NormalizeStale 应恢复 false 而 ReconcileStale 保持 true
	updatedDoc := snap.Doc
	updatedDoc.Global.DefaultSyntax = "proto3"
	snap2, _, _, err := SaveGovernanceConfig(ctx, db, updatedDoc, "test-admin")
	if err != nil {
		t.Fatalf("SaveGovernanceConfig #2 failed: %v", err)
	}

	ov2, err := BuildPipelineOverview(ctx, db, &config.AppConfig)
	if err != nil {
		t.Fatalf("BuildPipelineOverview #2 failed: %v", err)
	}
	if !ov2.NormalizeStale || !ov2.ReconcileStale {
		t.Fatalf("expected both NormalizeStale=true and ReconcileStale=true after config change, got norm=%v rec=%v", ov2.NormalizeStale, ov2.ReconcileStale)
	}

	newActiveVer := ExpectedRepoNormalizerVersion(repoActive, &snap2.Doc)
	newSysVer := ExpectedRepoNormalizerVersion(*sysRepo, &snap2.Doc)
	if err := db.Model(&pfActive).Update("normalizer_version", newActiveVer).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&pfSys).Update("normalizer_version", newSysVer).Error; err != nil {
		t.Fatal(err)
	}

	ov3, err := BuildPipelineOverview(ctx, db, &config.AppConfig)
	if err != nil {
		t.Fatalf("BuildPipelineOverview #3 failed: %v", err)
	}
	if ov3.NormalizeStale {
		t.Fatalf("expected NormalizeStale=false after re-normalizing files even before stage 3 reconcile, got reasons=%v", ov3.NormalizeStaleReasons)
	}
	if !ov3.ReconcileStale {
		t.Fatalf("expected ReconcileStale=true before running stage 3 reconcile")
	}

	// 3. 修改单仓治理字段（如 ExportTargetSubsystem / StripPrefixesJSON）后应触发 NormalizeStale=true；
	// 按单仓新期望版本更新文件后应恢复 NormalizeStale=false
	repoActive.ExportTargetSubsystem = "trade-relocated"
	repoActive.StripPrefixesJSON = datatypes.JSON([]byte(`["pg/"]`))
	if err := db.Model(&repoActive).Updates(map[string]any{
		"export_target_subsystem": repoActive.ExportTargetSubsystem,
		"strip_prefixes_json":     repoActive.StripPrefixesJSON,
	}).Error; err != nil {
		t.Fatal(err)
	}
	ov4, err := BuildPipelineOverview(ctx, db, &config.AppConfig)
	if err != nil {
		t.Fatalf("BuildPipelineOverview #4 failed: %v", err)
	}
	if !ov4.NormalizeStale {
		t.Fatalf("expected NormalizeStale=true after repo governance change")
	}
	relocatedVer := ExpectedRepoNormalizerVersion(repoActive, &snap2.Doc)
	if err := db.Model(&pfActive).Update("normalizer_version", relocatedVer).Error; err != nil {
		t.Fatal(err)
	}
	ov5, err := BuildPipelineOverview(ctx, db, &config.AppConfig)
	if err != nil {
		t.Fatalf("BuildPipelineOverview #5 failed: %v", err)
	}
	if ov5.NormalizeStale {
		t.Fatalf("expected NormalizeStale=false after updating repo file version, got reasons=%v", ov5.NormalizeStaleReasons)
	}

	// 4. 活跃仓存在未清洗文件（COLLECTED）时，应触发 NormalizeStale=true
	pfCollected := models.ProtoFile{
		GitRepoID:         repoActive.ID,
		BundleID:          bundleActive.ID,
		TargetSchemaName:  bundleActive.TargetSchemaName,
		Category:          models.ProtoCategoryBusiness,
		FilePath:          "trade/pending.proto",
		RepoFilePath:      "pg/trade/pending.proto",
		CleanRelPath:      "trade/pending.proto",
		NormalizerVersion: "",
		PipelineStatus:    models.ProtoPipelineCollected,
		ImportsJSON:       []byte(`[]`),
		SymbolsJSON:       []byte(`[]`),
		ContentSHA256:     testSHA256Hex("pending"),
		LatestVersionNum:  1,
		LatestCommitSHA:   "c2",
	}
	if err := db.Create(&pfCollected).Error; err != nil {
		t.Fatal(err)
	}
	ov6, err := BuildPipelineOverview(ctx, db, &config.AppConfig)
	if err != nil {
		t.Fatalf("BuildPipelineOverview #6 failed: %v", err)
	}
	if !ov6.NormalizeStale {
		t.Fatalf("expected NormalizeStale=true when COLLECTED files exist")
	}
	joined := strings.Join(ov6.NormalizeStaleReasons, ";")
	if !strings.Contains(joined, "已采集待清洗文件") {
		t.Fatalf("expected pending collected reason, got %v", ov6.NormalizeStaleReasons)
	}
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

	govDoc := DefaultGovernanceConfig()
	govDoc.Global.SharedBaseSources = []SharedBaseSourceSpec{{PathHint: "include", Priority: 1}}
	snap, _, _, err := SaveGovernanceConfig(ctx, db, govDoc, "test-admin")
	if err != nil {
		t.Fatalf("SaveGovernanceConfig failed: %v", err)
	}

	repo := models.GitRepo{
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
	bundle := models.GitProtoBundle{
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

	_, report, err := RunPoolReconcile(ctx, db, PoolReconcileOptions{
		TriggeredBy:    "test-admin",
		ClosureOnly:    true,
		StripPGSegment: true,
		CodesDir:       tmpRoot,
		ProtosDir:      filepath.Join(tmpRoot, "protos"),
	})
	if err != nil {
		t.Fatalf("RunPoolReconcile failed: %v", err)
	}
	if report.Stats.HarvestedBaseCount != 1 {
		t.Fatalf("expected 1 harvested base file, got %+v", report.Stats)
	}

	var sysRepo models.GitRepo
	if err := db.Where("platform_repo_id = ?", SystemSharedBasePlatformRepoID).First(&sysRepo).Error; err != nil {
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

	ov, err := BuildPipelineOverview(ctx, db, &config.AppConfig)
	if err != nil {
		t.Fatalf("BuildPipelineOverview failed: %v", err)
	}
	if ov.NormalizeStale {
		t.Fatalf("expected NormalizeStale=false after RunPoolReconcile harvesting base file, got reasons=%v", ov.NormalizeStaleReasons)
	}
	if ov.Stage3.LiveR8QuarantinedCount != 0 || ov.Stage3.R8QuarantinedCount != report.Stats.R8QuarantinedCount || ov.Stage3.StageBQuarantinedCount != report.Stats.StageBQuarantinedCount {
		t.Fatalf("unexpected Stage3 quarantine breakdown: %+v (report=%+v)", ov.Stage3, report.Stats)
	}
}
