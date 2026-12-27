package pool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"code-contract/internal/server/gitclient/gitrepo"
	"code-contract/internal/server/gitclient/normalize"
	"time"

	commonModels "code-common/backend/models"
	"code-contract/internal/server/decoder"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/gorm"
)

func testSHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestPoolReconcile_R2Vote_R1R3R4Closure_AndDeterminism(t *testing.T) {
	ctx := context.Background()
	tmpRoot := t.TempDir()
	incDir := filepath.Join(tmpRoot, "include")
	if err := os.MkdirAll(filepath.Join(incDir, "sw", "pg"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(incDir, "sw", "pg", "BasicTypeMsg.proto"), []byte(`syntax = "proto2";
package sw.basic;
message VoidType { optional int32 ok = 1; }
`), 0644); err != nil {
		t.Fatal(err)
	}

	cfg := normalize.DefaultGovernanceConfig()
	cfg.Global.SharedBaseSources = []normalize.SharedBaseSourceSpec{{PathHint: incDir, Priority: 1}}
	idx, err := BuildSharedBaseMemoryIndex(ctx, cfg.Global.SharedBaseSources, tmpRoot, &cfg)
	if err != nil {
		t.Fatalf("BuildSharedBaseMemoryIndex failed: %v", err)
	}

	// Construct multi-repo pool testing:
	// 1. Non-heuristic directory (mconst/pg/MConstMsg.proto) voted to ws/mconst/MConstMsg.proto via unique import!
	// 2. Bare filename import "LocalHelper.proto" inside track/ths/pg/TrackService.proto -> track/ths/LocalHelper.proto!
	// 3. R3 7-level disambiguation on shared/DupMsg.proto with different symbols -> winner + is_external_copy + symbol_diff!
	// 4. Non-closure *TC.proto file retained in pool with InServiceClosure = false!
	baseInputs := []PoolFileInput{
		{
			ProtoFileID:      1,
			GitRepoID:        10,
			RepoName:         "LT-track-svc",
			SubsystemSlug:    "track",
			BundleID:         100,
			Category:         models.ProtoCategoryBusiness,
			RepoFilePath:     "ths/pg/TrackService.proto",
			IsUServiceSource: true,
			Content: `syntax = "proto2";
package track.ths;
import "LocalHelper.proto";
import "ws/mconst/MConstMsg.proto";
import "shared/DupMsg.proto";
import "sw/BasicTypeMsg.proto";
service TrackService {
  rpc Query(LocalHelper) returns (sw.basic.VoidType);
}
`,
			PackageName: "track.ths",
			Imports: []string{
				"LocalHelper.proto",
				"ws/mconst/MConstMsg.proto",
				"shared/DupMsg.proto",
				"sw/BasicTypeMsg.proto",
			},
			Symbols: []normalize.ParsedProtoSymbol{
				{Kind: "SERVICE", FullName: "track.ths.TrackService"},
			},
		},
		{
			ProtoFileID:   2,
			GitRepoID:     10,
			RepoName:      "LT-track-svc",
			SubsystemSlug: "track",
			BundleID:      100,
			Category:      models.ProtoCategoryBusiness,
			RepoFilePath:  "ths/pg/LocalHelper.proto",
			Content: `syntax = "proto2";
package track.ths;
message LocalHelper { optional string id = 1; }
`,
			PackageName: "track.ths",
			Symbols: []normalize.ParsedProtoSymbol{
				{Kind: "MESSAGE", FullName: "track.ths.LocalHelper"},
			},
		},
		{
			ProtoFileID:   3,
			GitRepoID:     20,
			RepoName:      "ws-mconst",
			SubsystemSlug: "ws",
			BundleID:      200,
			Category:      models.ProtoCategoryBusiness,
			RepoFilePath:  "mconst/pg/MConstMsg.proto",
			Content: `syntax = "proto2";
package ws.mconst;
message MConstVal { optional int32 code = 1; }
`,
			PackageName: "ws.mconst",
			Symbols: []normalize.ParsedProtoSymbol{
				{Kind: "MESSAGE", FullName: "ws.mconst.MConstVal"},
			},
		},
		// Non-closure test case proto
		{
			ProtoFileID:   4,
			GitRepoID:     10,
			RepoName:      "LT-track-svc",
			SubsystemSlug: "track",
			BundleID:      100,
			Category:      models.ProtoCategoryBusiness,
			RepoFilePath:  "ths/pg/TrackTC.proto",
			Content: `syntax = "proto2";
package track.tc;
message TrackTC { optional string tc = 1; }
`,
			PackageName: "track.tc",
			Symbols: []normalize.ParsedProtoSymbol{
				{Kind: "MESSAGE", FullName: "track.tc.TrackTC"},
			},
		},
		// Conflict candidates for shared/DupMsg.proto (different content & unique symbols!)
		{
			ProtoFileID:   5,
			GitRepoID:     30,
			RepoName:      "shared-core",
			SubsystemSlug: "shared",
			BundleID:      300,
			Category:      models.ProtoCategoryBaseLib,
			RepoFilePath:  "shared/pg/DupMsg.proto",
			Content: `syntax = "proto2";
package shared.dup;
message DupPayload { optional string a = 1; }
message WinnerExtra { optional string w = 2; }
`,
			PackageName: "shared.dup",
			Symbols: []normalize.ParsedProtoSymbol{
				{Kind: "MESSAGE", FullName: "shared.dup.DupPayload"},
				{Kind: "MESSAGE", FullName: "shared.dup.WinnerExtra"},
			},
		},
		{
			ProtoFileID:   6,
			GitRepoID:     40,
			RepoName:      "legacy-dup",
			SubsystemSlug: "shared",
			BundleID:      400,
			Category:      models.ProtoCategoryBusiness,
			RepoFilePath:  "shared/pg/DupMsg.proto",
			Content: `syntax = "proto2";
package shared.dup;
message DupPayload { optional string a = 1; }
message LegacyExtra { optional string l = 2; }
`,
			PackageName: "shared.dup",
			Symbols: []normalize.ParsedProtoSymbol{
				{Kind: "MESSAGE", FullName: "shared.dup.DupPayload"},
				{Kind: "MESSAGE", FullName: "shared.dup.LegacyExtra"},
			},
		},
	}

	opts := PoolReconcileOptions{
		StripPGSegment:     true,
		ClosureOnly:        true,
		EnableR7AutoFix:    false,
		EnableR8Quarantine: false,
		GovernanceConfig:   &cfg,
		BaseIndex:          idx,
	}

	out1, err := ReconcilePoolInMemory(ctx, baseInputs, opts)
	if err != nil {
		t.Fatalf("ReconcilePoolInMemory failed: %v", err)
	}

	// Verify R2 vote mapped mconst/pg/MConstMsg.proto -> ws/mconst/MConstMsg.proto!
	byKey := make(map[string]*PoolFileState)
	for _, f := range out1.Files {
		byKey[f.RepoName+":"+f.RepoFilePath] = f
	}
	if got := byKey["ws-mconst:mconst/pg/MConstMsg.proto"].LogicalPath; got != "ws/mconst/MConstMsg.proto" {
		t.Fatalf("expected R2 vote logical path ws/mconst/MConstMsg.proto, got %q", got)
	}

	// Verify bare filename import expansion in TrackService.proto
	trackSvc := byKey["LT-track-svc:ths/pg/TrackService.proto"]
	if !strings.Contains(trackSvc.Content, `import "track/ths/LocalHelper.proto";`) &&
		!strings.Contains(trackSvc.Content, `import "ths/LocalHelper.proto";`) {
		t.Fatalf("expected bare import LocalHelper.proto to be expanded, got:\n%s", trackSvc.Content)
	}
	if out1.Report.Stats.BareImportExpandedCount != 1 {
		t.Fatalf("expected BareImportExpandedCount == 1, got %d", out1.Report.Stats.BareImportExpandedCount)
	}

	// Verify closure: TrackService, LocalHelper, MConstMsg, winner DupMsg, BasicTypeMsg in closure; TrackTC NOT in closure!
	if !byKey["LT-track-svc:ths/pg/TrackService.proto"].InServiceClosure ||
		!byKey["LT-track-svc:ths/pg/LocalHelper.proto"].InServiceClosure ||
		!byKey["ws-mconst:mconst/pg/MConstMsg.proto"].InServiceClosure {
		t.Fatalf("expected TrackService, LocalHelper, MConstMsg in service closure")
	}
	if byKey["LT-track-svc:ths/pg/TrackTC.proto"].InServiceClosure {
		t.Fatalf("expected non-closure TrackTC.proto to have InServiceClosure=false")
	}

	// Verify R4 harvested BasicTypeMsg.proto into closure as BASE_LIB
	var harvestedFound bool
	for _, f := range out1.Files {
		if f.LogicalPath == "sw/BasicTypeMsg.proto" {
			harvestedFound = true
			if !f.IsHarvestedBase || f.Category != models.ProtoCategoryBaseLib || !f.InServiceClosure {
				t.Fatalf("expected BasicTypeMsg harvested as BASE_LIB in closure, got %+v", f)
			}
		}
	}
	if !harvestedFound {
		t.Fatalf("expected BasicTypeMsg.proto harvested via R4")
	}

	// Verify R3 conflict disambiguation (BASE_LIB shared-core wins over legacy-dup) & symbol_diff
	if byKey["shared-core:shared/pg/DupMsg.proto"].IsExternalCopy {
		t.Fatalf("expected BASE_LIB winner not to be IsExternalCopy")
	}
	if !byKey["legacy-dup:shared/pg/DupMsg.proto"].IsExternalCopy {
		t.Fatalf("expected losing duplicate to be marked IsExternalCopy=true")
	}
	if len(out1.Report.Conflicts) != 1 {
		t.Fatalf("expected 1 conflict entry, got %+v", out1.Report.Conflicts)
	}
	cEntry := out1.Report.Conflicts[0]
	if cEntry.ContentIdentical {
		t.Fatalf("expected ContentIdentical=false for differing DupMsg.proto copies")
	}
	if len(cEntry.SymbolDiff) == 0 {
		t.Fatalf("expected populated SymbolDiff in conflict report, got empty")
	}

	// Verify zero new post-strip collisions
	if out1.Report.Stats.PostStripCollisionCount != 0 {
		t.Fatalf("expected 0 post-strip collisions, got %+v", out1.Report.PostStripCollisions)
	}

	// Determinism check: reverse input slice and run 5 times -> byte-for-byte identical report JSON!
	baseJSON, _ := json.Marshal(out1.Report)
	reversed := make([]PoolFileInput, len(baseInputs))
	for i := range baseInputs {
		reversed[i] = baseInputs[len(baseInputs)-1-i]
	}
	for round := 0; round < 5; round++ {
		outN, err := ReconcilePoolInMemory(ctx, reversed, opts)
		if err != nil {
			t.Fatalf("round %d ReconcilePoolInMemory failed: %v", round, err)
		}
		nJSON, _ := json.Marshal(outN.Report)
		if string(nJSON) != string(baseJSON) {
			t.Fatalf("non-deterministic report on round %d:\nwant: %s\ngot:  %s", round, string(baseJSON), string(nJSON))
		}
	}
}

func TestRunPoolReconcile_DBPersistenceAndPreserveSystemBaseRepo(t *testing.T) {
	rootDB, _ := setupGitClientTestDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, rootDB, "PR_SYS")
	pid := tree.Product.ID
	ctx := context.Background()
	tmpRoot := t.TempDir()
	incDir := filepath.Join(tmpRoot, "include")
	if err := os.MkdirAll(filepath.Join(incDir, "sw", "pg"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(incDir, "sw", "pg", "BasicTypeMsg.proto"), []byte(`syntax = "proto2";
package sw.basic;
message VoidType { optional int32 ok = 1; }
`), 0644); err != nil {
		t.Fatal(err)
	}

	govDoc := normalize.DefaultGovernanceConfig()
	govDoc.Global.SharedBaseSources = []normalize.SharedBaseSourceSpec{{PathHint: incDir, Priority: 1}}

	if err := models.WithPool(rootDB, pid, verPool.ID, func(db *gorm.DB) error {
		repo := models.GitRepo{
			ProductID:      &pid,
			Name:           "LT-db-svc",
			PlatformRepoID: 101,
			SourceMode:     models.GitSourceModePlatformShared,
			SyncStrategy:   models.GitSyncStrategyLocalCacheOnly,
			Provider:       models.GitProviderGitLab,
			RepoURL:        "http://mock/lt-db-svc.git",
			DefaultBranch:  "main",
			SubsystemSlug:  "track",
			SyncEnabled:    true,
		}
		if err := db.Create(&repo).Error; err != nil {
			t.Fatalf("create repo failed: %v", err)
		}
		testutil.BindGovernanceRepo(t, db, repo, tree.Module.ID)
		bundle := models.GitProtoBundle{
			ProductID:        pid,
			GitRepoID:        repo.ID,
			BundleName:       "track-svc",
			Category:         models.ProtoCategoryBusiness,
			TargetSchemaName: "track_svc",
			SubdirPath:       "ths/pg",
			AutoCompile:      true,
		}
		if err := db.Create(&bundle).Error; err != nil {
			t.Fatalf("create bundle failed: %v", err)
		}

		svcContent := `syntax = "proto2";
package track.ths;
import "sw/BasicTypeMsg.proto";
service TrackService {
  rpc Ping(sw.basic.VoidType) returns (sw.basic.VoidType);
}
`
		pfSvc := models.ProtoFile{
			GitRepoID:         repo.ID,
			BundleID:          bundle.ID,
			TargetSchemaName:  bundle.TargetSchemaName,
			Category:          models.ProtoCategoryBusiness,
			FilePath:          "track/ths/TrackService.proto",
			RepoFilePath:      "ths/pg/TrackService.proto",
			CleanRelPath:      "track/ths/TrackService.proto",
			PackageName:       "track.ths",
			NormalizerVersion: normalize.RuleNormalizerBaseVersion,
			PipelineStatus:    models.ProtoPipelineNormalized,
			IsUServiceSource:  true,
			ImportsJSON:       []byte(`["sw/BasicTypeMsg.proto"]`),
			SymbolsJSON:       []byte(`[{"kind":"SERVICE","full_name":"track.ths.TrackService"}]`),
			ContentSHA256:     testSHA256Hex(svcContent),
			LineCount:         6,
			LatestVersionNum:  1,
			LatestCommitSHA:   "c1",
		}
		if err := db.Create(&pfSvc).Error; err != nil {
			t.Fatalf("create pfSvc failed: %v", err)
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
			LineCount:      6,
			CommittedAt:    time.Now().UTC(),
		}
		if err := db.Create(&verSvc).Error; err != nil {
			t.Fatalf("create verSvc failed: %v", err)
		}
		if err := db.Model(&pfSvc).Update("latest_version_id", verSvc.ID).Error; err != nil {
			t.Fatal(err)
		}

		pfTC := models.ProtoFile{
			GitRepoID:         repo.ID,
			BundleID:          bundle.ID,
			TargetSchemaName:  bundle.TargetSchemaName,
			Category:          models.ProtoCategoryBusiness,
			FilePath:          "track/ths/TrackTC.proto",
			RepoFilePath:      "ths/pg/TrackTC.proto",
			CleanRelPath:      "track/ths/TrackTC.proto",
			PackageName:       "track.tc",
			NormalizerVersion: normalize.RuleNormalizerBaseVersion,
			PipelineStatus:    models.ProtoPipelineNormalized,
			ContentSHA256:     testSHA256Hex("message TrackTC{}"),
			LineCount:         1,
			LatestVersionNum:  1,
			LatestCommitSHA:   "c1",
		}
		if err := db.Create(&pfTC).Error; err != nil {
			t.Fatalf("create pfTC failed: %v", err)
		}

		baseIdx, err := BuildSharedBaseMemoryIndex(ctx, govDoc.Global.SharedBaseSources, tmpRoot, &govDoc)
		if err != nil {
			t.Fatalf("BuildSharedBaseMemoryIndex failed: %v", err)
		}
		run, report, err := RunPoolReconcile(ctx, db, PoolReconcileOptions{
			ProductID:        pid,
			TriggeredBy:      "test-admin",
			ClosureOnly:      true,
			StripPGSegment:   true,
			CodesDir:         tmpRoot,
			ProtosDir:        filepath.Join(tmpRoot, "protos"),
			GovernanceConfig: &govDoc,
			BaseIndex:        baseIdx,
		})
		if err != nil {
			t.Fatalf("RunPoolReconcile failed: %v", err)
		}
		if run == nil || run.ID == 0 || run.Status != models.PoolReconcileStatusCompleted {
			t.Fatalf("expected COMPLETED run, got %+v", run)
		}
		if report.Stats.HarvestedBaseCount != 1 || report.Stats.ClosureFileCount != 2 {
			t.Fatalf("unexpected stats: %+v", report.Stats)
		}

		// Verify DB row flags updated
		var gotSvc, gotTC, gotHarvest models.ProtoFile
		if err := db.First(&gotSvc, pfSvc.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.First(&gotTC, pfTC.ID).Error; err != nil {
			t.Fatal(err)
		}
		if !gotSvc.InServiceClosure || gotTC.InServiceClosure {
			t.Fatalf("unexpected closure flags: svc=%v tc=%v", gotSvc.InServiceClosure, gotTC.InServiceClosure)
		}
		if err := db.Where("file_path = ? AND is_harvested_base = true", "sw/BasicTypeMsg.proto").First(&gotHarvest).Error; err != nil {
			t.Fatalf("expected harvested base persisted in DB: %v", err)
		}
		if gotHarvest.LatestVersionID == nil || !gotHarvest.InServiceClosure || gotHarvest.Category != models.ProtoCategoryBaseLib {
			t.Fatalf("unexpected harvested base DB record: %+v", gotHarvest)
		}

		// Verify system shared base repo survives AlignPlatformRepositories when omitted from repositories table!
		dep := commonModels.Department{Name: "测试部门"}
		if err := db.Create(&dep).Error; err != nil {
			t.Fatal(err)
		}
		owner := commonModels.User{Username: "pool_owner", Name: "pool_owner", Email: "pool_owner@example.com", Password: "hashed_password"}
		if err := db.Create(&owner).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&commonModels.Repository{}).Where("id = ?", repo.PlatformRepoID).Updates(map[string]any{
			"department_id": dep.ID,
			"owner_id":      owner.ID,
		}).Error; err != nil {
			t.Fatal(err)
		}
		_, _, _, err = gitrepo.AlignPlatformRepositories(ctx, db)
		if err != nil {
			t.Fatalf("AlignPlatformRepositories failed: %v", err)
		}
		var sysRepo models.GitRepo
		if err := db.Where("platform_repo_id = ?", SystemSharedBasePlatformRepoID).First(&sysRepo).Error; err != nil {
			t.Fatalf("expected system shared base repo to exist: %v", err)
		}
		if !sysRepo.SyncEnabled {
			t.Fatalf("expected system shared base repo SyncEnabled=true even after AlignPlatformRepositories")
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool: %v", err)
	}
}

func TestRunPoolReconcile_R8QuarantineAndRevivalDBPersistence(t *testing.T) {
	rootDB, _ := setupGitClientTestDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, rootDB, "PR_R8")
	pid := tree.Product.ID
	ctx := context.Background()
	tmpRoot := t.TempDir()

	govDoc := normalize.DefaultGovernanceConfig()

	if err := models.WithPool(rootDB, pid, verPool.ID, func(db *gorm.DB) error {
		repo1 := models.GitRepo{
			ProductID:      &pid,
			Name:           "LTComm-ltdd",
			PlatformRepoID: 201,
			SourceMode:     models.GitSourceModePlatformShared,
			SyncStrategy:   models.GitSyncStrategyLocalCacheOnly,
			Provider:       models.GitProviderGitLab,
			RepoURL:        "http://mock/ltdd.git",
			DefaultBranch:  "main",
			SubsystemSlug:  "ltcomm",
			SyncEnabled:    true,
		}
		if err := db.Create(&repo1).Error; err != nil {
			t.Fatal(err)
		}
		testutil.BindGovernanceRepo(t, db, repo1, tree.Subsystem.ID)
		bundle1 := models.GitProtoBundle{
			ProductID:        pid,
			GitRepoID:        repo1.ID,
			BundleName:       "ltdd",
			Category:         models.ProtoCategoryBusiness,
			TargetSchemaName: "ltdd",
			SubdirPath:       "ltdd/pg",
			AutoCompile:      true,
		}
		if err := db.Create(&bundle1).Error; err != nil {
			t.Fatal(err)
		}

		alignSrc := `syntax = "proto2";
package ltcomm.ltdd;
import "sw/CommonType.proto";
service WaferAlignSvc {
  rpc Align(sw.common.CommonHeader) returns (sw.common.CommonHeader);
}
`
		pfAlign := models.ProtoFile{
			GitRepoID:         repo1.ID,
			BundleID:          bundle1.ID,
			TargetSchemaName:  bundle1.TargetSchemaName,
			Category:          models.ProtoCategoryBusiness,
			FilePath:          "ltcomm/ltdd/GtWaferAlignmentMsg.proto",
			RepoFilePath:      "ltdd/pg/GtWaferAlignmentMsg.proto",
			CleanRelPath:      "ltcomm/ltdd/GtWaferAlignmentMsg.proto",
			PackageName:       "ltcomm.ltdd",
			NormalizerVersion: normalize.RuleNormalizerBaseVersion,
			PipelineStatus:    models.ProtoPipelineNormalized,
			IsUServiceSource:  true,
			ImportsJSON:       []byte(`["sw/CommonType.proto"]`),
			SymbolsJSON:       []byte(`[{"kind":"SERVICE","full_name":"ltcomm.ltdd.WaferAlignSvc"}]`),
			ContentSHA256:     testSHA256Hex(alignSrc),
			LineCount:         6,
			LatestVersionNum:  1,
			LatestCommitSHA:   "c1",
		}
		if err := db.Create(&pfAlign).Error; err != nil {
			t.Fatal(err)
		}
		verAlign := models.ProtoFileVersion{
			ProtoFileID:    pfAlign.ID,
			Version:        1,
			VersionTag:     "v1",
			SourceType:     models.ProtoSourceGitSync,
			CommitSHA:      "c1",
			ContentText:    alignSrc,
			RawContentText: alignSrc,
			ContentSHA256:  pfAlign.ContentSHA256,
			LineCount:      6,
			CommittedAt:    time.Now().UTC(),
		}
		if err := db.Create(&verAlign).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&pfAlign).Update("latest_version_id", verAlign.ID).Error; err != nil {
			t.Fatal(err)
		}

		// Run 1: sw/CommonType.proto missing -> GtWaferAlignmentMsg quarantined with RECONCILE_R8
		_, rep1, err := RunPoolReconcile(ctx, db, PoolReconcileOptions{
			ProductID:          pid,
			TriggeredBy:        "test-admin",
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        5,
			EnableR8Quarantine: true,
			MaxR8Rounds:        10,
			CodesDir:           tmpRoot,
			ProtosDir:          filepath.Join(tmpRoot, "protos"),
			GovernanceConfig:   &govDoc,
		})
		if err != nil {
			t.Fatalf("run1 RunPoolReconcile failed: %v", err)
		}
		if rep1.Stats.QuarantinedCount != 1 {
			t.Fatalf("expected 1 quarantined in run1, got %+v", rep1.Stats)
		}
		var afterRun1 models.ProtoFile
		if err := db.First(&afterRun1, pfAlign.ID).Error; err != nil {
			t.Fatal(err)
		}
		if afterRun1.PipelineStatus != models.ProtoPipelineQuarantined || afterRun1.QuarantineStage != models.ProtoQuarantineStageReconcileR8 {
			t.Fatalf("expected DB status=QUARANTINED stage=RECONCILE_R8, got status=%s stage=%q", afterRun1.PipelineStatus, afterRun1.QuarantineStage)
		}

		// Run 2: sw/CommonType.proto arrives -> GtWaferAlignmentMsg revives & clears DB reason/stage
		repo2 := models.GitRepo{
			ProductID:      &pid,
			Name:           "SW-swp",
			PlatformRepoID: 202,
			SourceMode:     models.GitSourceModePlatformShared,
			SyncStrategy:   models.GitSyncStrategyLocalCacheOnly,
			Provider:       models.GitProviderGitLab,
			RepoURL:        "http://mock/swp.git",
			DefaultBranch:  "main",
			SubsystemSlug:  "sw",
			SyncEnabled:    true,
		}
		if err := db.Create(&repo2).Error; err != nil {
			t.Fatal(err)
		}
		testutil.BindGovernanceRepo(t, db, repo2, tree.Module.ID)
		bundle2 := models.GitProtoBundle{
			ProductID:        pid,
			GitRepoID:        repo2.ID,
			BundleName:       "swp",
			Category:         models.ProtoCategoryBaseLib,
			TargetSchemaName: "swp",
			SubdirPath:       "platform/ltcommon/pg",
			AutoCompile:      true,
		}
		if err := db.Create(&bundle2).Error; err != nil {
			t.Fatal(err)
		}
		commonSrc := `syntax = "proto2";
package sw.common;
message CommonHeader { optional string trace_id = 1; }
`
		pfCommon := models.ProtoFile{
			GitRepoID:         repo2.ID,
			BundleID:          bundle2.ID,
			TargetSchemaName:  bundle2.TargetSchemaName,
			Category:          models.ProtoCategoryBaseLib,
			FilePath:          "sw/CommonType.proto",
			RepoFilePath:      "platform/ltcommon/pg/CommonType.proto",
			CleanRelPath:      "sw/CommonType.proto",
			PackageName:       "sw.common",
			NormalizerVersion: normalize.RuleNormalizerBaseVersion,
			PipelineStatus:    models.ProtoPipelineNormalized,
			ImportsJSON:       []byte(`[]`),
			SymbolsJSON:       []byte(`[{"kind":"MESSAGE","full_name":"sw.common.CommonHeader"}]`),
			ContentSHA256:     testSHA256Hex(commonSrc),
			LineCount:         3,
			LatestVersionNum:  1,
			LatestCommitSHA:   "c2",
		}
		if err := db.Create(&pfCommon).Error; err != nil {
			t.Fatal(err)
		}
		verCommon := models.ProtoFileVersion{
			ProtoFileID:    pfCommon.ID,
			Version:        1,
			VersionTag:     "v1",
			SourceType:     models.ProtoSourceGitSync,
			CommitSHA:      "c2",
			ContentText:    commonSrc,
			RawContentText: commonSrc,
			ContentSHA256:  pfCommon.ContentSHA256,
			LineCount:      3,
			CommittedAt:    time.Now().UTC(),
		}
		if err := db.Create(&verCommon).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&pfCommon).Update("latest_version_id", verCommon.ID).Error; err != nil {
			t.Fatal(err)
		}

		_, rep2, err := RunPoolReconcile(ctx, db, PoolReconcileOptions{
			ProductID:          pid,
			TriggeredBy:        "test-admin",
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        5,
			EnableR8Quarantine: true,
			MaxR8Rounds:        10,
			CodesDir:           tmpRoot,
			ProtosDir:          filepath.Join(tmpRoot, "protos"),
			GovernanceConfig:   &govDoc,
		})
		if err != nil {
			t.Fatalf("run2 RunPoolReconcile failed: %v", err)
		}
		if rep2.Stats.QuarantinedCount != 0 || rep2.Stats.RevivedCount != 1 || rep2.Stats.CompileErrorCount != 0 {
			t.Fatalf("expected 1 revived and 0 quarantined/errors in run2, got %+v", rep2.Stats)
		}
		var afterRun2 models.ProtoFile
		if err := db.First(&afterRun2, pfAlign.ID).Error; err != nil {
			t.Fatal(err)
		}
		if afterRun2.PipelineStatus != models.ProtoPipelineNormalized ||
			afterRun2.QuarantineStage != models.ProtoQuarantineStageNone ||
			afterRun2.StatusReason != "" ||
			!afterRun2.InServiceClosure {
			t.Fatalf("expected DB row revived cleanly, got %+v", afterRun2)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool: %v", err)
	}
}

func TestPoolReconcile_IntraBundleCollapse_InMemoryAndIdempotent(t *testing.T) {
	ctx := context.Background()
	// 复现同 Bundle 两物理目录 (intpg/m2 与 intpg/m3) 因外部扁平 import "mc/icc/..." 投票坍缩到同一 LogicalPath
	inputs := []PoolFileInput{
		{
			ProtoFileID:   1935,
			GitRepoID:     307,
			RepoName:      "MC-mc",
			SubsystemSlug: "mc",
			BundleID:      560,
			Category:      models.ProtoCategoryBusiness,
			RepoFilePath:  "icc/icc/pg/intpg/m2/ICCLifeCycleMsg.proto",
			CleanRelPath:  "icc/icc/intpg/m2/ICCLifeCycleMsg.proto",
			LogicalPath:   "icc/icc/intpg/m2/ICCLifeCycleMsg.proto",
			PackageName:   "mc.icc",
			Content: `syntax = "proto2";
package mc.icc;
message ICCLifeCycleReq { optional int32 state = 1; }
`,
			Symbols: []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "mc.icc.ICCLifeCycleReq"}},
		},
		{
			ProtoFileID:   1936,
			GitRepoID:     307,
			RepoName:      "MC-mc",
			SubsystemSlug: "mc",
			BundleID:      560,
			Category:      models.ProtoCategoryBusiness,
			RepoFilePath:  "icc/icc/pg/intpg/m2/M2AnchorMsg.proto",
			CleanRelPath:  "icc/icc/intpg/m2/M2AnchorMsg.proto",
			LogicalPath:   "icc/icc/intpg/m2/M2AnchorMsg.proto",
			PackageName:   "mc.icc",
			Content: `syntax = "proto2";
package mc.icc;
message M2Anchor { optional string id = 1; }
`,
			Symbols: []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "mc.icc.M2Anchor"}},
		},
		{
			ProtoFileID:   1953,
			GitRepoID:     307,
			RepoName:      "MC-mc",
			SubsystemSlug: "mc",
			BundleID:      560,
			Category:      models.ProtoCategoryBusiness,
			RepoFilePath:  "icc/icc/pg/intpg/m3/ICCLifeCycleMsg.proto",
			CleanRelPath:  "icc/icc/intpg/m3/ICCLifeCycleMsg.proto",
			LogicalPath:   "icc/icc/intpg/m3/ICCLifeCycleMsg.proto",
			PackageName:   "mc.icc",
			Content: `syntax = "proto2";
package mc.icc;
message ICCLifeCycleReq { optional int32 state = 1; optional string v3 = 2; }
`,
			Symbols: []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "mc.icc.ICCLifeCycleReq"}},
		},
		{
			ProtoFileID:   1954,
			GitRepoID:     307,
			RepoName:      "MC-mc",
			SubsystemSlug: "mc",
			BundleID:      560,
			Category:      models.ProtoCategoryBusiness,
			RepoFilePath:  "icc/icc/pg/intpg/m3/M3AnchorMsg.proto",
			CleanRelPath:  "icc/icc/intpg/m3/M3AnchorMsg.proto",
			LogicalPath:   "icc/icc/intpg/m3/M3AnchorMsg.proto",
			PackageName:   "mc.icc",
			Content: `syntax = "proto2";
package mc.icc;
message M3Anchor { optional string id = 1; }
`,
			Symbols: []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "mc.icc.M3Anchor"}},
		},
		{
			ProtoFileID:      2001,
			GitRepoID:        401,
			RepoName:         "MC-consumer",
			SubsystemSlug:    "mc",
			BundleID:         701,
			Category:         models.ProtoCategoryBusiness,
			RepoFilePath:     "svc/pg/MCConsumerService.proto",
			CleanRelPath:     "svc/MCConsumerService.proto",
			LogicalPath:      "mc/svc/MCConsumerService.proto",
			IsUServiceSource: true,
			PackageName:      "mc.svc",
			Imports: []string{
				"mc/icc/M2AnchorMsg.proto",
				"mc/icc/M3AnchorMsg.proto",
				"mc/icc/ICCLifeCycleMsg.proto",
			},
			Content: `syntax = "proto2";
package mc.svc;
import "mc/icc/M2AnchorMsg.proto";
import "mc/icc/M3AnchorMsg.proto";
import "mc/icc/ICCLifeCycleMsg.proto";
service MCConsumerService {
  rpc Sync(mc.icc.ICCLifeCycleReq) returns (mc.icc.M2Anchor);
}
`,
			Symbols: []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "mc.svc.MCConsumerService"}},
		},
	}

	out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
		ClosureOnly:        true,
		StripPGSegment:     true,
		EnableR7AutoFix:    true,
		MaxR7Rounds:        5,
		EnableR8Quarantine: true,
		MaxR8Rounds:        10,
	})
	if err != nil {
		t.Fatalf("ReconcilePoolInMemory failed: %v", err)
	}

	byID := make(map[uint64]*PoolFileState, len(out.Files))
	seenPerBundle := make(map[uint64]map[string]uint64)
	for _, st := range out.Files {
		byID[st.ProtoFileID] = st
		if seenPerBundle[st.BundleID] == nil {
			seenPerBundle[st.BundleID] = make(map[string]uint64)
		}
		if prevID, dup := seenPerBundle[st.BundleID][st.LogicalPath]; dup {
			t.Fatalf("duplicate (bundle_id=%d, logical_path=%q) for file %d and %d", st.BundleID, st.LogicalPath, prevID, st.ProtoFileID)
		}
		seenPerBundle[st.BundleID][st.LogicalPath] = st.ProtoFileID
	}

	winner := byID[1935]
	loser := byID[1953]
	if winner.LogicalPath != "mc/icc/ICCLifeCycleMsg.proto" || winner.PipelineStatus != models.ProtoPipelineNormalized {
		t.Fatalf("expected 1935 to win mc/icc/ICCLifeCycleMsg.proto as NORMALIZED, got lp=%q status=%s", winner.LogicalPath, winner.PipelineStatus)
	}
	if loser.LogicalPath == "mc/icc/ICCLifeCycleMsg.proto" {
		t.Fatalf("expected 1953 to keep distinguishable LogicalPath, got %q", loser.LogicalPath)
	}
	if loser.PipelineStatus != models.ProtoPipelineQuarantined || loser.QuarantineStage != models.ProtoQuarantineStageReconcileR8 {
		t.Fatalf("expected 1953 QUARANTINED at RECONCILE_R8, got status=%s stage=%q", loser.PipelineStatus, loser.QuarantineStage)
	}
	if !strings.HasPrefix(loser.StatusReason, "INTRA_BUNDLE_PATH_CONFLICT:") {
		t.Fatalf("expected INTRA_BUNDLE_PATH_CONFLICT status_reason, got %q", loser.StatusReason)
	}
	if len(out.Report.Conflicts) == 0 || len(out.Report.Quarantined) == 0 {
		t.Fatalf("expected non-empty Conflicts and Quarantined in report, got conflicts=%d quarantined=%d", len(out.Report.Conflicts), len(out.Report.Quarantined))
	}
}

func TestRunPoolReconcile_IntraBundle23505_IdempotencyAndAutoRevival(t *testing.T) {
	rootDB, _ := setupGitClientTestDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, rootDB, "PR_23505")
	pid := tree.Product.ID
	ctx := context.Background()
	tmpRoot := t.TempDir()
	govDoc := normalize.DefaultGovernanceConfig()

	if err := models.WithPool(rootDB, pid, verPool.ID, func(db *gorm.DB) error {
		repoMC := models.GitRepo{
			ProductID:      &pid,
			Name:           "MC-mc",
			PlatformRepoID: 307,
			SourceMode:     models.GitSourceModePlatformShared,
			SyncStrategy:   models.GitSyncStrategyLocalCacheOnly,
			Provider:       models.GitProviderGitLab,
			RepoURL:        "http://mock/mc.git",
			DefaultBranch:  "main",
			SubsystemSlug:  "mc",
			SyncEnabled:    true,
		}
		repoConsumer := models.GitRepo{
			ProductID:      &pid,
			Name:           "MC-consumer",
			PlatformRepoID: 401,
			SourceMode:     models.GitSourceModePlatformShared,
			SyncStrategy:   models.GitSyncStrategyLocalCacheOnly,
			Provider:       models.GitProviderGitLab,
			RepoURL:        "http://mock/mc-consumer.git",
			DefaultBranch:  "main",
			SubsystemSlug:  "mc",
			SyncEnabled:    true,
		}
		if err := db.Create(&repoMC).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&repoConsumer).Error; err != nil {
			t.Fatal(err)
		}
		testutil.BindGovernanceRepo(t, db, repoMC, tree.Subsystem.ID)
		testutil.BindGovernanceRepo(t, db, repoConsumer, tree.Module.ID)

		bundleMC := models.GitProtoBundle{
			ProductID:        pid,
			GitRepoID:        repoMC.ID,
			BundleName:       "icc-icc-pg",
			Category:         models.ProtoCategoryBusiness,
			TargetSchemaName: "icc_icc_pg",
			SubdirPath:       "icc/icc/pg",
			AutoCompile:      true,
		}
		bundleConsumer := models.GitProtoBundle{
			ProductID:        pid,
			GitRepoID:        repoConsumer.ID,
			BundleName:       "mc-consumer",
			Category:         models.ProtoCategoryBusiness,
			TargetSchemaName: "mc_consumer",
			SubdirPath:       "svc/pg",
			AutoCompile:      true,
		}
		if err := db.Create(&bundleMC).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&bundleConsumer).Error; err != nil {
			t.Fatal(err)
		}

		insertProto := func(repo models.GitRepo, bundle models.GitProtoBundle, filePath, repoPath, cleanRel, pkg string, isSvc bool, impsJSON, symsJSON, src string) models.ProtoFile {
			pf := models.ProtoFile{
				GitRepoID:         repo.ID,
				BundleID:          bundle.ID,
				TargetSchemaName:  bundle.TargetSchemaName,
				Category:          models.ProtoCategoryBusiness,
				FilePath:          filePath,
				RepoFilePath:      repoPath,
				CleanRelPath:      cleanRel,
				PackageName:       pkg,
				NormalizerVersion: normalize.RuleNormalizerBaseVersion,
				PipelineStatus:    models.ProtoPipelineNormalized,
				IsUServiceSource:  isSvc,
				ImportsJSON:       []byte(impsJSON),
				SymbolsJSON:       []byte(symsJSON),
				ContentSHA256:     testSHA256Hex(src),
				LineCount:         strings.Count(src, "\n") + 1,
				LatestVersionNum:  1,
				LatestCommitSHA:   "c1",
			}
			if err := db.Create(&pf).Error; err != nil {
				t.Fatal(err)
			}
			ver := models.ProtoFileVersion{
				ProtoFileID:    pf.ID,
				Version:        1,
				VersionTag:     "v1",
				SourceType:     models.ProtoSourceGitSync,
				CommitSHA:      "c1",
				ContentText:    src,
				RawContentText: src,
				ContentSHA256:  pf.ContentSHA256,
				LineCount:      pf.LineCount,
				CommittedAt:    time.Now().UTC(),
			}
			if err := db.Create(&ver).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&pf).Update("latest_version_id", ver.ID).Error; err != nil {
				t.Fatal(err)
			}
			return pf
		}

		pfM2 := insertProto(
			repoMC, bundleMC,
			"icc/icc/intpg/m2/ICCLifeCycleMsg.proto",
			"icc/icc/pg/intpg/m2/ICCLifeCycleMsg.proto",
			"icc/icc/intpg/m2/ICCLifeCycleMsg.proto",
			"mc.icc", false, `[]`,
			`[{"kind":"MESSAGE","full_name":"mc.icc.ICCLifeCycleReq"}]`,
			"syntax = \"proto2\";\npackage mc.icc;\nmessage ICCLifeCycleReq { optional int32 state = 1; }\n",
		)
		insertProto(
			repoMC, bundleMC,
			"icc/icc/intpg/m2/M2AnchorMsg.proto",
			"icc/icc/pg/intpg/m2/M2AnchorMsg.proto",
			"icc/icc/intpg/m2/M2AnchorMsg.proto",
			"mc.icc", false, `[]`,
			`[{"kind":"MESSAGE","full_name":"mc.icc.M2Anchor"}]`,
			"syntax = \"proto2\";\npackage mc.icc;\nmessage M2Anchor { optional string id = 1; }\n",
		)
		pfM3 := insertProto(
			repoMC, bundleMC,
			"icc/icc/intpg/m3/ICCLifeCycleMsg.proto",
			"icc/icc/pg/intpg/m3/ICCLifeCycleMsg.proto",
			"icc/icc/intpg/m3/ICCLifeCycleMsg.proto",
			"mc.icc", false, `[]`,
			`[{"kind":"MESSAGE","full_name":"mc.icc.ICCLifeCycleReq"}]`,
			"syntax = \"proto2\";\npackage mc.icc;\nmessage ICCLifeCycleReq { optional int32 state = 1; optional string v3 = 2; }\n",
		)
		insertProto(
			repoMC, bundleMC,
			"icc/icc/intpg/m3/M3AnchorMsg.proto",
			"icc/icc/pg/intpg/m3/M3AnchorMsg.proto",
			"icc/icc/intpg/m3/M3AnchorMsg.proto",
			"mc.icc", false, `[]`,
			`[{"kind":"MESSAGE","full_name":"mc.icc.M3Anchor"}]`,
			"syntax = \"proto2\";\npackage mc.icc;\nmessage M3Anchor { optional string id = 1; }\n",
		)
		insertProto(
			repoConsumer, bundleConsumer,
			"mc/svc/MCConsumerService.proto",
			"svc/pg/MCConsumerService.proto",
			"svc/MCConsumerService.proto",
			"mc.svc", true,
			`["mc/icc/M2AnchorMsg.proto","mc/icc/M3AnchorMsg.proto","mc/icc/ICCLifeCycleMsg.proto"]`,
			`[{"kind":"SERVICE","full_name":"mc.svc.MCConsumerService"}]`,
			"syntax = \"proto2\";\npackage mc.svc;\nimport \"mc/icc/M2AnchorMsg.proto\";\nimport \"mc/icc/M3AnchorMsg.proto\";\nimport \"mc/icc/ICCLifeCycleMsg.proto\";\nservice MCConsumerService { rpc Sync(mc.icc.ICCLifeCycleReq) returns (mc.icc.M2Anchor); }\n",
		)

		opts := PoolReconcileOptions{
			ProductID:          pid,
			TriggeredBy:        "test-admin",
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        5,
			EnableR8Quarantine: true,
			MaxR8Rounds:        10,
			CodesDir:           tmpRoot,
			ProtosDir:          filepath.Join(tmpRoot, "protos"),
			GovernanceConfig:   &govDoc,
		}

		// Run 1: 不得触发 23505，Run COMPLETED，m2 与 m3 保留可区分路径，m3 被隔离
		run1, rep1, err := RunPoolReconcile(ctx, db, opts)
		if err != nil {
			t.Fatalf("run1 RunPoolReconcile failed: %v", err)
		}
		if run1.Status != models.PoolReconcileStatusCompleted {
			t.Fatalf("expected run1 COMPLETED, got %s (%s)", run1.Status, run1.ErrorMessage)
		}
		if rep1.Stats.QuarantinedCount != 1 || rep1.Stats.CompileErrorCount != 0 {
			t.Fatalf("expected 1 quarantined and 0 compile errors, got %+v", rep1.Stats)
		}

		var dbM2, dbM3 models.ProtoFile
		if err := db.First(&dbM2, pfM2.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.First(&dbM3, pfM3.ID).Error; err != nil {
			t.Fatal(err)
		}
		if dbM2.FilePath != "mc/icc/ICCLifeCycleMsg.proto" || dbM2.PipelineStatus != models.ProtoPipelineNormalized {
			t.Fatalf("expected m2 NORMALIZED at mc/icc/ICCLifeCycleMsg.proto, got path=%q status=%s", dbM2.FilePath, dbM2.PipelineStatus)
		}
		if dbM3.FilePath == dbM2.FilePath || dbM3.PipelineStatus != models.ProtoPipelineQuarantined || dbM3.QuarantineStage != models.ProtoQuarantineStageReconcileR8 {
			t.Fatalf("expected m3 QUARANTINED with distinct path, got path=%q status=%s stage=%q", dbM3.FilePath, dbM3.PipelineStatus, dbM3.QuarantineStage)
		}

		// Run 2: 幂等连跑（不应出现既复活又隔离的 Revived 噪声）
		run2, rep2, err := RunPoolReconcile(ctx, db, opts)
		if err != nil {
			t.Fatalf("run2 RunPoolReconcile failed: %v", err)
		}
		if run2.Status != models.PoolReconcileStatusCompleted {
			t.Fatalf("expected run2 COMPLETED, got %s", run2.Status)
		}
		if rep2.Stats.RevivedCount != 0 || rep2.Stats.QuarantinedCount != 1 {
			t.Fatalf("expected idempotent run2 with RevivedCount=0 QuarantinedCount=1, got %+v", rep2.Stats)
		}

		// Run 3: 软删冲突源 m2 后重跑，m3 自动复活并接管 mc/icc/ICCLifeCycleMsg.proto
		if err := db.Model(&models.ProtoFile{}).Where("id = ?", pfM2.ID).Update("is_deleted", true).Error; err != nil {
			t.Fatal(err)
		}
		run3, rep3, err := RunPoolReconcile(ctx, db, opts)
		if err != nil {
			t.Fatalf("run3 RunPoolReconcile failed: %v", err)
		}
		if run3.Status != models.PoolReconcileStatusCompleted {
			t.Fatalf("expected run3 COMPLETED, got %s", run3.Status)
		}
		if rep3.Stats.RevivedCount != 1 || rep3.Stats.QuarantinedCount != 0 {
			t.Fatalf("expected m3 auto-revived in run3, got %+v", rep3.Stats)
		}
		var dbM3After models.ProtoFile
		if err := db.First(&dbM3After, pfM3.ID).Error; err != nil {
			t.Fatal(err)
		}
		if dbM3After.PipelineStatus != models.ProtoPipelineNormalized ||
			dbM3After.QuarantineStage != models.ProtoQuarantineStageNone ||
			dbM3After.FilePath != "mc/icc/ICCLifeCycleMsg.proto" {
			t.Fatalf("expected m3 revived cleanly at mc/icc/ICCLifeCycleMsg.proto, got %+v", dbM3After)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool: %v", err)
	}
}

func TestRunPoolReconcile_IntraBundleSwapAndChainRename_NoFalseQuarantine(t *testing.T) {
	rootDB, _ := setupGitClientTestDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, rootDB, "PR_SWAP")
	pid := tree.Product.ID
	ctx := context.Background()

	if err := models.WithPool(rootDB, pid, verPool.ID, func(db *gorm.DB) error {
		repo := models.GitRepo{
			ProductID:      &pid,
			Name:           "Swap-repo",
			PlatformRepoID: 501,
			SourceMode:     models.GitSourceModePlatformShared,
			SyncStrategy:   models.GitSyncStrategyLocalCacheOnly,
			Provider:       models.GitProviderGitLab,
			RepoURL:        "http://mock/swap.git",
			DefaultBranch:  "main",
			SubsystemSlug:  "swap",
			SyncEnabled:    true,
		}
		if err := db.Create(&repo).Error; err != nil {
			t.Fatal(err)
		}
		bundle := models.GitProtoBundle{
			ProductID:        pid,
			GitRepoID:        repo.ID,
			BundleName:       "swap-bundle",
			Category:         models.ProtoCategoryBusiness,
			TargetSchemaName: "swap_bundle",
			SubdirPath:       "pg",
			AutoCompile:      true,
		}
		if err := db.Create(&bundle).Error; err != nil {
			t.Fatal(err)
		}

		makeRow := func(fp, rp string) models.ProtoFile {
			src := "syntax = \"proto2\";\npackage swap;\nmessage M { optional int32 v = 1; }\n"
			pf := models.ProtoFile{
				GitRepoID:         repo.ID,
				BundleID:          bundle.ID,
				TargetSchemaName:  bundle.TargetSchemaName,
				Category:          models.ProtoCategoryBusiness,
				FilePath:          fp,
				RepoFilePath:      rp,
				CleanRelPath:      fp,
				PackageName:       "swap",
				NormalizerVersion: normalize.RuleNormalizerBaseVersion,
				PipelineStatus:    models.ProtoPipelineNormalized,
				ContentSHA256:     testSHA256Hex(src),
				LineCount:         3,
				LatestVersionNum:  1,
				LatestCommitSHA:   "c1",
			}
			if err := db.Create(&pf).Error; err != nil {
				t.Fatal(err)
			}
			return pf
		}

		// 构造链式 + 互换重命名场景：
		// A: a/X.proto -> b/X.proto
		// B: b/X.proto -> c/X.proto
		// C: c/Y.proto -> d/Y.proto, D: d/Y.proto -> c/Y.proto
		rowA := makeRow("a/X.proto", "dir1/pg/X.proto")
		rowB := makeRow("b/X.proto", "dir2/pg/X.proto")
		rowC := makeRow("c/Y.proto", "dir3/pg/Y.proto")
		rowD := makeRow("d/Y.proto", "dir4/pg/Y.proto")

		out := &PoolReconcileOutput{
			Files: []*PoolFileState{
				{
					PoolFileInput: PoolFileInput{
						ProtoFileID:      rowA.ID,
						GitRepoID:        repo.ID,
						RepoName:         repo.Name,
						BundleID:         bundle.ID,
						RepoFilePath:     rowA.RepoFilePath,
						CleanRelPath:     "b/X.proto",
						OriginalFilePath: rowA.FilePath,
						LogicalPath:      "b/X.proto",
						PipelineStatus:   models.ProtoPipelineNormalized,
					},
				},
				{
					PoolFileInput: PoolFileInput{
						ProtoFileID:      rowB.ID,
						GitRepoID:        repo.ID,
						RepoName:         repo.Name,
						BundleID:         bundle.ID,
						RepoFilePath:     rowB.RepoFilePath,
						CleanRelPath:     "c/X.proto",
						OriginalFilePath: rowB.FilePath,
						LogicalPath:      "c/X.proto",
						PipelineStatus:   models.ProtoPipelineNormalized,
					},
				},
				{
					PoolFileInput: PoolFileInput{
						ProtoFileID:      rowC.ID,
						GitRepoID:        repo.ID,
						RepoName:         repo.Name,
						BundleID:         bundle.ID,
						RepoFilePath:     rowC.RepoFilePath,
						CleanRelPath:     "d/Y.proto",
						OriginalFilePath: rowC.FilePath,
						LogicalPath:      "d/Y.proto",
						PipelineStatus:   models.ProtoPipelineNormalized,
					},
				},
				{
					PoolFileInput: PoolFileInput{
						ProtoFileID:      rowD.ID,
						GitRepoID:        repo.ID,
						RepoName:         repo.Name,
						BundleID:         bundle.ID,
						RepoFilePath:     rowD.RepoFilePath,
						CleanRelPath:     "c/Y.proto",
						OriginalFilePath: rowD.FilePath,
						LogicalPath:      "c/Y.proto",
						PipelineStatus:   models.ProtoPipelineNormalized,
					},
				},
			},
			Report: PoolReconcileReport{LogicalMap: map[string]string{}},
		}

		if err := persistPoolReconcileOutput(ctx, db, out, nil); err != nil {
			t.Fatalf("persistPoolReconcileOutput failed on swap/chain rename: %v", err)
		}

		expected := map[uint64]string{
			rowA.ID: "b/X.proto",
			rowB.ID: "c/X.proto",
			rowC.ID: "d/Y.proto",
			rowD.ID: "c/Y.proto",
		}
		for id, wantPath := range expected {
			var got models.ProtoFile
			if err := db.First(&got, id).Error; err != nil {
				t.Fatal(err)
			}
			if got.FilePath != wantPath || got.PipelineStatus != models.ProtoPipelineNormalized {
				t.Fatalf("row %d: expected path=%q status=NORMALIZED, got path=%q status=%s reason=%q",
					id, wantPath, got.FilePath, got.PipelineStatus, got.StatusReason)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool: %v", err)
	}
}

func TestRunPoolReconcile_IntraBundleCollisionWithStageBQuarantined(t *testing.T) {
	rootDB, _ := setupGitClientTestDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, rootDB, "PR_SB")
	pid := tree.Product.ID
	ctx := context.Background()
	tmpRoot := t.TempDir()
	govDoc := normalize.DefaultGovernanceConfig()

	if err := models.WithPool(rootDB, pid, verPool.ID, func(db *gorm.DB) error {
		repo := models.GitRepo{
			ProductID:      &pid,
			Name:           "MC-stageb",
			PlatformRepoID: 601,
			SourceMode:     models.GitSourceModePlatformShared,
			SyncStrategy:   models.GitSyncStrategyLocalCacheOnly,
			Provider:       models.GitProviderGitLab,
			RepoURL:        "http://mock/mc-stageb.git",
			DefaultBranch:  "main",
			SubsystemSlug:  "mc",
			SyncEnabled:    true,
		}
		if err := db.Create(&repo).Error; err != nil {
			t.Fatal(err)
		}
		testutil.BindGovernanceRepo(t, db, repo, tree.Module.ID)
		bundle := models.GitProtoBundle{
			ProductID:        pid,
			GitRepoID:        repo.ID,
			BundleName:       "icc-pg",
			Category:         models.ProtoCategoryBusiness,
			TargetSchemaName: "icc_pg",
			SubdirPath:       "icc/pg",
			AutoCompile:      true,
		}
		if err := db.Create(&bundle).Error; err != nil {
			t.Fatal(err)
		}

		goodSrc := "syntax = \"proto2\";\npackage mc.icc;\nmessage GoodMsg { optional int32 id = 1; }\n"
		pfGood := models.ProtoFile{
			GitRepoID:         repo.ID,
			BundleID:          bundle.ID,
			TargetSchemaName:  bundle.TargetSchemaName,
			Category:          models.ProtoCategoryBusiness,
			FilePath:          "icc/v2/SharedMsg.proto",
			RepoFilePath:      "icc/pg/v2/SharedMsg.proto",
			CleanRelPath:      "icc/v2/SharedMsg.proto",
			PackageName:       "mc.icc",
			NormalizerVersion: normalize.RuleNormalizerBaseVersion,
			PipelineStatus:    models.ProtoPipelineNormalized,
			ContentSHA256:     testSHA256Hex(goodSrc),
			LineCount:         3,
			LatestVersionNum:  1,
			LatestCommitSHA:   "c1",
		}
		if err := db.Create(&pfGood).Error; err != nil {
			t.Fatal(err)
		}
		verGood := models.ProtoFileVersion{
			ProtoFileID:    pfGood.ID,
			Version:        1,
			VersionTag:     "v1",
			SourceType:     models.ProtoSourceGitSync,
			CommitSHA:      "c1",
			ContentText:    goodSrc,
			RawContentText: goodSrc,
			ContentSHA256:  pfGood.ContentSHA256,
			LineCount:      3,
			CommittedAt:    time.Now().UTC(),
		}
		if err := db.Create(&verGood).Error; err != nil {
			t.Fatal(err)
		}
		_ = db.Model(&pfGood).Update("latest_version_id", verGood.ID).Error

		anchorSrc := "syntax = \"proto2\";\npackage mc.icc;\nmessage V2Anchor { optional int32 id = 1; }\n"
		pfAnchor := models.ProtoFile{
			GitRepoID:         repo.ID,
			BundleID:          bundle.ID,
			TargetSchemaName:  bundle.TargetSchemaName,
			Category:          models.ProtoCategoryBusiness,
			FilePath:          "icc/v2/V2AnchorMsg.proto",
			RepoFilePath:      "icc/pg/v2/V2AnchorMsg.proto",
			CleanRelPath:      "icc/v2/V2AnchorMsg.proto",
			PackageName:       "mc.icc",
			NormalizerVersion: normalize.RuleNormalizerBaseVersion,
			PipelineStatus:    models.ProtoPipelineNormalized,
			ContentSHA256:     testSHA256Hex(anchorSrc),
			LineCount:         3,
			LatestVersionNum:  1,
			LatestCommitSHA:   "c1",
		}
		if err := db.Create(&pfAnchor).Error; err != nil {
			t.Fatal(err)
		}
		verAnchor := models.ProtoFileVersion{
			ProtoFileID:    pfAnchor.ID,
			Version:        1,
			VersionTag:     "v1",
			SourceType:     models.ProtoSourceGitSync,
			CommitSHA:      "c1",
			ContentText:    anchorSrc,
			RawContentText: anchorSrc,
			ContentSHA256:  pfAnchor.ContentSHA256,
			LineCount:      3,
			CommittedAt:    time.Now().UTC(),
		}
		if err := db.Create(&verAnchor).Error; err != nil {
			t.Fatal(err)
		}
		_ = db.Model(&pfAnchor).Update("latest_version_id", verAnchor.ID).Error

		svcSrc := "syntax = \"proto2\";\npackage mc.svc;\nimport \"mc/icc/V2AnchorMsg.proto\";\nimport \"mc/icc/SharedMsg.proto\";\nservice StageBSvc { rpc Ping(mc.icc.GoodMsg) returns (mc.icc.V2Anchor); }\n"
		pfSvc := models.ProtoFile{
			GitRepoID:         repo.ID,
			BundleID:          bundle.ID,
			TargetSchemaName:  bundle.TargetSchemaName,
			Category:          models.ProtoCategoryBusiness,
			FilePath:          "mc/svc/StageBSvc.proto",
			RepoFilePath:      "svc/pg/StageBSvc.proto",
			CleanRelPath:      "mc/svc/StageBSvc.proto",
			PackageName:       "mc.svc",
			NormalizerVersion: normalize.RuleNormalizerBaseVersion,
			PipelineStatus:    models.ProtoPipelineNormalized,
			IsUServiceSource:  true,
			ImportsJSON:       []byte(`["mc/icc/V2AnchorMsg.proto","mc/icc/SharedMsg.proto"]`),
			SymbolsJSON:       []byte(`[{"kind":"SERVICE","full_name":"mc.svc.StageBSvc"}]`),
			ContentSHA256:     testSHA256Hex(svcSrc),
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
			ContentText:    svcSrc,
			RawContentText: svcSrc,
			ContentSHA256:  pfSvc.ContentSHA256,
			LineCount:      5,
			CommittedAt:    time.Now().UTC(),
		}
		if err := db.Create(&verSvc).Error; err != nil {
			t.Fatal(err)
		}
		_ = db.Model(&pfSvc).Update("latest_version_id", verSvc.ID).Error

		badSrc := "syntax = \"proto2\"; message Broken {\n"
		pfBad := models.ProtoFile{
			GitRepoID:         repo.ID,
			BundleID:          bundle.ID,
			TargetSchemaName:  bundle.TargetSchemaName,
			Category:          models.ProtoCategoryBusiness,
			FilePath:          "mc/icc/SharedMsg.proto",
			RepoFilePath:      "icc/pg/v1/SharedMsg.proto",
			CleanRelPath:      "icc/v1/SharedMsg.proto",
			NormalizerVersion: normalize.RuleNormalizerBaseVersion,
			PipelineStatus:    models.ProtoPipelineQuarantined,
			QuarantineStage:   models.ProtoQuarantineStageNormalize,
			StatusReason:      "PARSE_FAILED: unexpected EOF",
			ContentSHA256:     testSHA256Hex(badSrc),
			LineCount:         1,
			LatestVersionNum:  1,
			LatestCommitSHA:   "c1",
		}
		if err := db.Create(&pfBad).Error; err != nil {
			t.Fatal(err)
		}

		run, _, err := RunPoolReconcile(ctx, db, PoolReconcileOptions{
			ProductID:          pid,
			TriggeredBy:        "test-admin",
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        5,
			EnableR8Quarantine: true,
			MaxR8Rounds:        10,
			CodesDir:           tmpRoot,
			ProtosDir:          filepath.Join(tmpRoot, "protos"),
			GovernanceConfig:   &govDoc,
		})
		if err != nil {
			t.Fatalf("RunPoolReconcile failed: %v", err)
		}
		if run.Status != models.PoolReconcileStatusCompleted {
			t.Fatalf("expected COMPLETED, got %s (%s)", run.Status, run.ErrorMessage)
		}

		var gotGood, gotBad models.ProtoFile
		_ = db.First(&gotGood, pfGood.ID).Error
		_ = db.First(&gotBad, pfBad.ID).Error
		if gotGood.PipelineStatus != models.ProtoPipelineNormalized || gotGood.FilePath != "mc/icc/SharedMsg.proto" {
			t.Fatalf("expected good file NORMALIZED at mc/icc/SharedMsg.proto, got %+v", gotGood)
		}
		if gotBad.QuarantineStage != models.ProtoQuarantineStageNormalize || gotBad.StatusReason != "PARSE_FAILED: unexpected EOF" {
			t.Fatalf("expected bad file to preserve NORMALIZE stage & PARSE_FAILED reason, got stage=%q reason=%q", gotBad.QuarantineStage, gotBad.StatusReason)
		}
		if gotBad.FilePath == gotGood.FilePath {
			t.Fatalf("expected distinct paths for good and bad files, both got %q", gotBad.FilePath)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool: %v", err)
	}
}

func TestPoolReconcile_ContentAlias_CrossCoordAndNoConflict(t *testing.T) {
	ctx := context.Background()
	optContent := `syntax = "proto2";
package sw.opt;
import "google/protobuf/descriptor.proto";
extend google.protobuf.FieldOptions {
  optional string cmRange = 50001;
}
`
	consumerContent := `syntax = "proto2";
package app.svc;
import "testbench/lt_include/sw/OptionsExtensions.proto";
message AppReq {
  optional string x = 1 [(sw.opt.cmRange) = "1..10"];
}
service AppOptSvc {
  rpc Call(AppReq) returns (AppReq);
}
`
	inputs := []PoolFileInput{
		{
			ProtoFileID:        1,
			GitRepoID:          10,
			RepoName:           "sw-core",
			SubsystemSlug:      "sw",
			BundleID:           100,
			Category:           models.ProtoCategoryBaseLib,
			RepoFilePath:       "sw/pg/OptionsExtensions.proto",
			CleanRelPath:       "sw/OptionsExtensions.proto",
			LogicalPath:        "sw/OptionsExtensions.proto",
			HasExplicitMapping: true,
			PackageName:        "sw.opt",
			Imports:            []string{"google/protobuf/descriptor.proto"},
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "EXTENSION", FullName: "sw.opt.cmRange"}},
			Content:            optContent,
		},
		{
			ProtoFileID:        2,
			GitRepoID:          20,
			RepoName:           "tb-repo",
			SubsystemSlug:      "testbench",
			BundleID:           200,
			Category:           models.ProtoCategoryBusiness,
			RepoFilePath:       "lt_include/sw/pg/OptionsExtensions.proto",
			CleanRelPath:       "testbench/lt_include/sw/OptionsExtensions.proto",
			LogicalPath:        "testbench/lt_include/sw/OptionsExtensions.proto",
			HasExplicitMapping: true,
			PackageName:        "sw.opt",
			Imports:            []string{"google/protobuf/descriptor.proto"},
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "EXTENSION", FullName: "sw.opt.cmRange"}},
			Content:            optContent,
		},
		{
			ProtoFileID:        3,
			GitRepoID:          30,
			RepoName:           "app-svc",
			SubsystemSlug:      "app",
			BundleID:           300,
			Category:           models.ProtoCategoryBusiness,
			RepoFilePath:       "pg/AppOptSvc.proto",
			CleanRelPath:       "app/AppOptSvc.proto",
			LogicalPath:        "app/AppOptSvc.proto",
			HasExplicitMapping: true,
			IsUServiceSource:   true,
			PackageName:        "app.svc",
			Imports:            []string{"testbench/lt_include/sw/OptionsExtensions.proto"},
			Symbols: []normalize.ParsedProtoSymbol{
				{Kind: "MESSAGE", FullName: "app.svc.AppReq"},
				{Kind: "SERVICE", FullName: "app.svc.AppOptSvc"},
			},
			Content: consumerContent,
		},
	}

	out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
		ClosureOnly:        true,
		StripPGSegment:     true,
		EnableR7AutoFix:    true,
		MaxR7Rounds:        5,
		EnableR8Quarantine: true,
		MaxR8Rounds:        10,
	})
	if err != nil {
		t.Fatalf("ReconcilePoolInMemory failed: %v", err)
	}
	if out.Report.Stats.CompileErrorCount != 0 || out.Report.Stats.QuarantinedCount != 0 {
		t.Fatalf("expected 0 compile errors and 0 quarantined, got stats=%+v quarantined=%+v", out.Report.Stats, out.Report.Quarantined)
	}
	if len(out.Report.Conflicts) != 0 {
		t.Fatalf("expected 0 conflicts for identical content copies, got %+v", out.Report.Conflicts)
	}
	if len(out.Report.Aliases) != 1 {
		t.Fatalf("expected 1 alias group, got %+v", out.Report.Aliases)
	}
	al := out.Report.Aliases[0]
	if al.CanonicalPath != "sw/OptionsExtensions.proto" || al.RewrittenCount != 1 {
		t.Fatalf("unexpected alias entry: %+v", al)
	}

	byID := make(map[uint64]*PoolFileState)
	for _, f := range out.Files {
		byID[f.ProtoFileID] = f
	}
	if byID[2].AliasOf != "sw/OptionsExtensions.proto" || !byID[2].IsExternalCopy || byID[2].LogicalPath != "testbench/lt_include/sw/OptionsExtensions.proto" {
		t.Fatalf("expected alias file 2 to keep own LogicalPath, AliasOf=sw/OptionsExtensions.proto, IsExternalCopy=true; got %+v", byID[2])
	}
	if !strings.Contains(byID[3].Content, `import "sw/OptionsExtensions.proto";`) {
		t.Fatalf("expected consumer source import rewritten to canonical path, got:\n%s", byID[3].Content)
	}

	// Verify workspace export compiles cleanly
	protosDir := t.TempDir()
	_, linkPath, err := exportReconciledWorkspace(protosDir, 1001, out)
	if err != nil {
		t.Fatalf("exportReconciledWorkspace failed: %v", err)
	}
	diskFiles := make(map[string][]byte)
	_ = filepath.WalkDir(linkPath, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".proto") {
			return wErr
		}
		rel, _ := filepath.Rel(linkPath, p)
		b, _ := os.ReadFile(p)
		diskFiles[filepath.ToSlash(rel)] = b
		return nil
	})
	if errs, _ := CompileClosureWithProtocompile(ctx, diskFiles); len(errs) != 0 {
		t.Fatalf("expected 0 compile errors on exported workspace, got %+v", errs)
	}
}

func TestPoolReconcile_ContentAlias_MutualImportCycleEliminated(t *testing.T) {
	ctx := context.Background()
	contentA := `syntax = "proto2";
package sw.basic;
import "testbench/lt_include/sw/BasicTypeMsg.proto";
message VoidType { optional int32 id = 1; }
`
	contentB := `syntax = "proto2";
package sw.basic;
import "sw/BasicTypeMsg.proto";
message VoidType { optional int32 id = 1; }
`
	svcContent := `syntax = "proto2";
package app.v1;
import "testbench/lt_include/sw/BasicTypeMsg.proto";
service BasicConsumerSvc {
  rpc Ping(sw.basic.VoidType) returns (sw.basic.VoidType);
}
`
	inputs := []PoolFileInput{
		{
			ProtoFileID:        11,
			GitRepoID:          24,
			RepoName:           "sw-repo",
			SubsystemSlug:      "sw",
			BundleID:           240,
			Category:           models.ProtoCategoryBaseLib,
			RepoFilePath:       "sw/pg/BasicTypeMsg.proto",
			CleanRelPath:       "sw/BasicTypeMsg.proto",
			LogicalPath:        "sw/BasicTypeMsg.proto",
			HasExplicitMapping: true,
			PackageName:        "sw.basic",
			Imports:            []string{"testbench/lt_include/sw/BasicTypeMsg.proto"},
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.basic.VoidType"}},
			Content:            contentA,
		},
		{
			ProtoFileID:        12,
			GitRepoID:          344,
			RepoName:           "tb-repo",
			SubsystemSlug:      "testbench",
			BundleID:           3440,
			Category:           models.ProtoCategoryBusiness,
			RepoFilePath:       "lt_include/sw/pg/BasicTypeMsg.proto",
			CleanRelPath:       "testbench/lt_include/sw/BasicTypeMsg.proto",
			LogicalPath:        "testbench/lt_include/sw/BasicTypeMsg.proto",
			HasExplicitMapping: true,
			PackageName:        "sw.basic",
			Imports:            []string{"sw/BasicTypeMsg.proto"},
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.basic.VoidType"}},
			Content:            contentB,
		},
		{
			ProtoFileID:        13,
			GitRepoID:          30,
			RepoName:           "app-svc",
			SubsystemSlug:      "app",
			BundleID:           300,
			Category:           models.ProtoCategoryBusiness,
			RepoFilePath:       "pg/BasicConsumerSvc.proto",
			CleanRelPath:       "app/BasicConsumerSvc.proto",
			LogicalPath:        "app/BasicConsumerSvc.proto",
			HasExplicitMapping: true,
			IsUServiceSource:   true,
			PackageName:        "app.v1",
			Imports:            []string{"testbench/lt_include/sw/BasicTypeMsg.proto"},
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "app.v1.BasicConsumerSvc"}},
			Content:            svcContent,
		},
	}

	out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
		ClosureOnly:        true,
		StripPGSegment:     true,
		EnableR7AutoFix:    true,
		MaxR7Rounds:        5,
		EnableR8Quarantine: true,
		MaxR8Rounds:        10,
	})
	if err != nil {
		t.Fatalf("ReconcilePoolInMemory failed: %v", err)
	}
	if out.Report.Stats.CompileErrorCount != 0 || out.Report.Stats.QuarantinedCount != 0 {
		t.Fatalf("expected mutual import cycle resolved with 0 errors and 0 quarantined, got stats=%+v quarantined=%+v", out.Report.Stats, out.Report.Quarantined)
	}
	for _, f := range out.Files {
		if f.ProtoFileID == 11 {
			if len(f.Imports) != 0 {
				t.Fatalf("expected canonical BasicTypeMsg to have self-import stripped, got imports=%v content:\n%s", f.Imports, f.Content)
			}
			if !strings.Contains(f.Content, "// import") {
				t.Fatalf("expected self-import line commented out to preserve line_map, got:\n%s", f.Content)
			}
		}
	}
}

func TestPoolReconcile_ContentAlias_BodyMatchWithDifferentImportCoords(t *testing.T) {
	ctx := context.Background()
	baseSrc := `syntax = "proto2";
package sw.base;
message BaseHdr { optional string trace = 1; }
`
	bodyCanon := `syntax = "proto2";
package sw.msg;
import "sw/BaseHdr.proto";
message WrapperMsg { optional sw.base.BaseHdr hdr = 1; }
`
	bodyAlias := `syntax = "proto2";
package sw.msg;
import "testbench/lt_include/sw/BaseHdr.proto";
message WrapperMsg { optional sw.base.BaseHdr hdr = 1; }
`
	// Guardrail: same body text but imports a DIFFERENT filename (OtherHdr.proto) -> must NOT merge!
	v1Types := `syntax = "proto2";
package sw.diff;
message SharedHdr { optional int32 a = 1; }
`
	v2Types := `syntax = "proto2";
package sw.diff;
message SharedHdr { optional string a = 1; }
`
	diffBodyA := `syntax = "proto2";
package sw.guard;
import "sw/v1_types.proto";
message Guarded { optional sw.diff.SharedHdr h = 1; }
`
	diffBodyB := `syntax = "proto2";
package sw.guard;
import "sw/v2_types.proto";
message Guarded { optional sw.diff.SharedHdr h = 1; }
`
	inputs := []PoolFileInput{
		{
			ProtoFileID: 1, GitRepoID: 1, RepoName: "sw", SubsystemSlug: "sw", BundleID: 10, Category: models.ProtoCategoryBaseLib,
			RepoFilePath: "sw/pg/BaseHdr.proto", CleanRelPath: "sw/BaseHdr.proto", LogicalPath: "sw/BaseHdr.proto", HasExplicitMapping: true,
			PackageName: "sw.base", Symbols: []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.base.BaseHdr"}}, Content: baseSrc,
		},
		{
			ProtoFileID: 2, GitRepoID: 2, RepoName: "tb", SubsystemSlug: "testbench", BundleID: 20, Category: models.ProtoCategoryBusiness,
			RepoFilePath: "lt_include/sw/pg/BaseHdr.proto", CleanRelPath: "testbench/lt_include/sw/BaseHdr.proto", LogicalPath: "testbench/lt_include/sw/BaseHdr.proto", HasExplicitMapping: true,
			PackageName: "sw.base", Symbols: []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.base.BaseHdr"}}, Content: baseSrc,
		},
		{
			ProtoFileID: 3, GitRepoID: 1, RepoName: "sw", SubsystemSlug: "sw", BundleID: 10, Category: models.ProtoCategoryBaseLib,
			RepoFilePath: "sw/pg/WrapperMsg.proto", CleanRelPath: "sw/WrapperMsg.proto", LogicalPath: "sw/WrapperMsg.proto", HasExplicitMapping: true,
			PackageName: "sw.msg", Imports: []string{"sw/BaseHdr.proto"}, Symbols: []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.msg.WrapperMsg"}}, Content: bodyCanon,
		},
		{
			ProtoFileID: 4, GitRepoID: 2, RepoName: "tb", SubsystemSlug: "testbench", BundleID: 20, Category: models.ProtoCategoryBusiness,
			RepoFilePath: "lt_include/sw/pg/WrapperMsg.proto", CleanRelPath: "testbench/lt_include/sw/WrapperMsg.proto", LogicalPath: "testbench/lt_include/sw/WrapperMsg.proto", HasExplicitMapping: true,
			PackageName: "sw.msg", Imports: []string{"testbench/lt_include/sw/BaseHdr.proto"}, Symbols: []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.msg.WrapperMsg"}}, Content: bodyAlias,
		},
		{
			ProtoFileID: 5, GitRepoID: 3, RepoName: "g1", SubsystemSlug: "sw", BundleID: 30, Category: models.ProtoCategoryBusiness,
			RepoFilePath: "sw/pg/v1_types.proto", CleanRelPath: "sw/v1_types.proto", LogicalPath: "sw/v1_types.proto", HasExplicitMapping: true,
			PackageName: "sw.diff", Symbols: []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.diff.SharedHdr"}}, Content: v1Types,
		},
		{
			ProtoFileID: 6, GitRepoID: 4, RepoName: "g2", SubsystemSlug: "sw", BundleID: 40, Category: models.ProtoCategoryBusiness,
			RepoFilePath: "sw/pg/v2_types.proto", CleanRelPath: "sw/v2_types.proto", LogicalPath: "sw/v2_types.proto", HasExplicitMapping: true,
			PackageName: "sw.diff", Symbols: []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.diff.SharedHdr"}}, Content: v2Types,
		},
		{
			ProtoFileID: 7, GitRepoID: 3, RepoName: "g1", SubsystemSlug: "sw", BundleID: 30, Category: models.ProtoCategoryBusiness,
			RepoFilePath: "sw/pg/GuardedA.proto", CleanRelPath: "sw/GuardedA.proto", LogicalPath: "sw/GuardedA.proto", HasExplicitMapping: true,
			PackageName: "sw.guard", Imports: []string{"sw/v1_types.proto"}, Symbols: []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.guard.Guarded"}}, Content: diffBodyA,
		},
		{
			ProtoFileID: 8, GitRepoID: 4, RepoName: "g2", SubsystemSlug: "sw", BundleID: 40, Category: models.ProtoCategoryBusiness,
			RepoFilePath: "sw/pg/GuardedB.proto", CleanRelPath: "sw/GuardedB.proto", LogicalPath: "sw/GuardedB.proto", HasExplicitMapping: true,
			PackageName: "sw.guard", Imports: []string{"sw/v2_types.proto"}, Symbols: []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.guard.Guarded"}}, Content: diffBodyB,
		},
	}

	out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
		ClosureOnly:        false,
		StripPGSegment:     true,
		EnableR7AutoFix:    false,
		EnableR8Quarantine: false,
	})
	if err != nil {
		t.Fatalf("ReconcilePoolInMemory failed: %v", err)
	}
	byID := make(map[uint64]*PoolFileState)
	for _, f := range out.Files {
		byID[f.ProtoFileID] = f
	}
	if byID[4].AliasOf != "sw/WrapperMsg.proto" {
		t.Fatalf("expected WrapperMsg alias merged via BODY_AND_IMPORTS, got AliasOf=%q", byID[4].AliasOf)
	}
	if byID[7].AliasOf != "" || byID[8].AliasOf != "" {
		t.Fatalf("guardrail failed: files importing different dependency basenames must NOT merge! got 7=%q 8=%q", byID[7].AliasOf, byID[8].AliasOf)
	}
}

func TestPoolReconcile_ContentAlias_DifferentContentFallsBackToR3(t *testing.T) {
	ctx := context.Background()
	inputs := []PoolFileInput{
		{
			ProtoFileID: 1, GitRepoID: 1, RepoName: "repo-a", SubsystemSlug: "sw", BundleID: 10, Category: models.ProtoCategoryBaseLib,
			RepoFilePath: "sw/pg/Conf.proto", CleanRelPath: "sw/Conf.proto", LogicalPath: "sw/Conf.proto", HasExplicitMapping: true,
			PackageName: "sw.conf", Symbols: []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.conf.C"}, {Kind: "MESSAGE", FullName: "sw.conf.OnlyA"}},
			Content: "syntax = \"proto2\";\npackage sw.conf;\nmessage C { optional int32 x = 1; }\nmessage OnlyA { optional int32 a = 1; }\n",
		},
		{
			ProtoFileID: 2, GitRepoID: 2, RepoName: "repo-b", SubsystemSlug: "sw", BundleID: 20, Category: models.ProtoCategoryBusiness,
			RepoFilePath: "sw/pg/Conf.proto", CleanRelPath: "sw/Conf.proto", LogicalPath: "sw/Conf.proto", HasExplicitMapping: true,
			PackageName: "sw.conf", Symbols: []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.conf.C"}, {Kind: "MESSAGE", FullName: "sw.conf.OnlyB"}},
			Content: "syntax = \"proto2\";\npackage sw.conf;\nmessage C { optional int32 x = 1; }\nmessage OnlyB { optional int32 b = 1; }\n",
		},
	}

	out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{ClosureOnly: false, StripPGSegment: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Report.Aliases) != 0 {
		t.Fatalf("expected 0 aliases for differing content, got %+v", out.Report.Aliases)
	}
	if len(out.Report.Conflicts) != 1 || out.Report.Conflicts[0].ContentIdentical {
		t.Fatalf("expected 1 non-identical R3 conflict, got %+v", out.Report.Conflicts)
	}
}

func TestPoolReconcile_ContentAlias_SameBundleNo23505AndIdempotent(t *testing.T) {
	rootDB, _ := setupGitClientTestDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, rootDB, "PR_CA")
	pid := tree.Product.ID
	ctx := context.Background()
	tmpRoot := t.TempDir()
	govDoc := normalize.DefaultGovernanceConfig()

	if err := models.WithPool(rootDB, pid, verPool.ID, func(db *gorm.DB) error {
		reg, err := decoder.NewRegistry(db)
		if err != nil {
			return err
		}
		repo := models.GitRepo{
			ProductID: &pid,
			Name:      "multi-copy-repo", PlatformRepoID: 5501, SourceMode: models.GitSourceModePlatformShared,
			SyncStrategy: models.GitSyncStrategyLocalCacheOnly, Provider: models.GitProviderGitLab,
			RepoURL: "http://mock/multi-copy.git", DefaultBranch: "main", SubsystemSlug: "sw", SyncEnabled: true, ProtoStatus: models.GitRepoProtoStatusHasProto,
		}
		if err := db.Create(&repo).Error; err != nil {
			t.Fatal(err)
		}
		testutil.BindGovernanceRepo(t, db, repo, tree.Module.ID)
		bundle := models.GitProtoBundle{
			ProductID: pid, GitRepoID: repo.ID, BundleName: "sw-bundle", TargetSchemaName: "sw_bundle",
			Category: models.ProtoCategoryBusiness, SubdirPath: ".", AutoCompile: true,
		}
		if err := db.Create(&bundle).Error; err != nil {
			t.Fatal(err)
		}

		sharedSrc := `syntax = "proto2";
package sw.shared;
message SharedType { optional string id = 1; }
`
		svcSrc := `syntax = "proto2";
package sw.svc;
import "sw/copy_b/SharedType.proto";
service SwDemoSvc {
  rpc Ping(sw.shared.SharedType) returns (sw.shared.SharedType);
}
`
		insertPF := func(repoPath, cleanPath, content string, isSvc bool, imps []string, syms []normalize.ParsedProtoSymbol) models.ProtoFile {
			impB, _ := json.Marshal(imps)
			symB, _ := json.Marshal(syms)
			pf := models.ProtoFile{
				GitRepoID: repo.ID, BundleID: bundle.ID, TargetSchemaName: bundle.TargetSchemaName, Category: bundle.Category,
				FilePath: cleanPath, RepoFilePath: repoPath, CleanRelPath: cleanPath, PackageName: "sw",
				NormalizerVersion: normalize.RuleNormalizerBaseVersion, PipelineStatus: models.ProtoPipelineNormalized,
				IsUServiceSource: isSvc, ImportsJSON: impB, SymbolsJSON: symB, ContentSHA256: testSHA256Hex(content),
				LineCount: 4, LatestVersionNum: 1, LatestCommitSHA: "c1",
			}
			if err := db.Create(&pf).Error; err != nil {
				t.Fatal(err)
			}
			ver := models.ProtoFileVersion{
				ProtoFileID: pf.ID, Version: 1, VersionTag: "v1", SourceType: models.ProtoSourceGitSync,
				CommitSHA: "c1", RawContentText: content, ContentText: content, ContentSHA256: pf.ContentSHA256, LineCount: 4, CommittedAt: time.Now().UTC(),
			}
			if err := db.Create(&ver).Error; err != nil {
				t.Fatal(err)
			}
			_ = db.Model(&pf).Update("latest_version_id", ver.ID).Error
			return pf
		}

		pfA := insertPF("copy_a/pg/SharedType.proto", "sw/copy_a/SharedType.proto", sharedSrc, false, nil, []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.shared.SharedType"}})
		pfB := insertPF("copy_b/pg/SharedType.proto", "sw/copy_b/SharedType.proto", sharedSrc, false, nil, []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.shared.SharedType"}})
		pfSvc := insertPF("svc/pg/SwDemoSvc.proto", "sw/svc/SwDemoSvc.proto", svcSrc, true, []string{"sw/copy_b/SharedType.proto"}, []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "sw.svc.SwDemoSvc"}})

		opts := PoolReconcileOptions{
			ProductID:   pid,
			TriggeredBy: "test-admin", ClosureOnly: true, StripPGSegment: true,
			EnableR7AutoFix: true, MaxR7Rounds: 5, EnableR8Quarantine: true, MaxR8Rounds: 10,
			CodesDir: tmpRoot, ProtosDir: filepath.Join(tmpRoot, "protos"), GovernanceConfig: &govDoc,
		}
		run1, rep1, err := RunPoolReconcile(ctx, db, opts)
		if err != nil {
			t.Fatalf("RunPoolReconcile #1 failed: %v", err)
		}
		if run1.Status != models.PoolReconcileStatusCompleted || rep1.Stats.QuarantinedCount != 0 || rep1.Stats.CompileErrorCount != 0 {
			t.Fatalf("unexpected run1 result: status=%s stats=%+v", run1.Status, rep1.Stats)
		}

		// Idempotent second run
		run2, rep2, err := RunPoolReconcile(ctx, db, opts)
		if err != nil {
			t.Fatalf("RunPoolReconcile #2 failed: %v", err)
		}
		if run2.InputFingerprint != run1.InputFingerprint || rep2.Stats.QuarantinedCount != 0 || rep2.Stats.AutoFixCount != 0 {
			t.Fatalf("expected run2 idempotent (same fingerprint, 0 autofixes, 0 quarantined), got fp1=%s fp2=%s stats2=%+v",
				run1.InputFingerprint, run2.InputFingerprint, rep2.Stats)
		}

		// Verify Stage D compilation of reconciled non-external-copy bundle files succeeds cleanly!
		var dbA, dbB, dbSvc models.ProtoFile
		_ = db.First(&dbA, pfA.ID).Error
		_ = db.First(&dbB, pfB.ID).Error
		_ = db.First(&dbSvc, pfSvc.ID).Error
		if !(dbA.IsExternalCopy != dbB.IsExternalCopy) {
			t.Fatalf("expected exactly one external copy between duplicate bundle files, got A=%v B=%v", dbA.IsExternalCopy, dbB.IsExternalCopy)
		}

		compileFiles := map[string]string{}
		for _, pf := range []models.ProtoFile{dbA, dbB, dbSvc} {
			if pf.IsExternalCopy {
				continue
			}
			var ver models.ProtoFileVersion
			if err := db.Where("proto_file_id = ?", pf.ID).Order("version DESC").First(&ver).Error; err != nil {
				t.Fatalf("load version for %s: %v", pf.FilePath, err)
			}
			compileFiles[pf.FilePath] = ver.ContentText
		}
		if _, _, _, err := reg.CompileAndSaveSchema(ctx, decoder.CompileProtoBundleInput{
			ProductID:      pid,
			Name:           bundle.TargetSchemaName,
			Category:       bundle.Category,
			Files:          compileFiles,
			AutoActivate:   true,
			SourceType:     models.ProtoSourceGitSync,
			SourceProvider: decoder.NewDBProtoSourceProviderForProduct(db, pid),
		}); err != nil {
			t.Fatalf("reconciled bundle compile failed: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool: %v", err)
	}
}

func TestPoolReconcile_BareImport_WKTAndSameDirAware(t *testing.T) {
	ctx := context.Background()
	inputs := []PoolFileInput{
		{
			ProtoFileID:        1,
			GitRepoID:          10,
			RepoName:           "comf-hpmc",
			SubsystemSlug:      "comf-hpmc",
			BundleID:           100,
			Category:           models.ProtoCategoryBusiness,
			RepoFilePath:       "hpmc/src/cp/include/pg/HpmcSvc.proto",
			CleanRelPath:       "comf-hpmc/hpmc/src/cp/include/HpmcSvc.proto",
			LogicalPath:        "comf-hpmc/hpmc/src/cp/include/HpmcSvc.proto",
			HasExplicitMapping: true,
			IsUServiceSource:   true,
			PackageName:        "comf.hpmc",
			Imports:            []string{"empty.proto", "LocalMsg.proto"},
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "comf.hpmc.HpmcSvc"}},
			Content: `syntax = "proto2";
package comf.hpmc;
import "empty.proto";
import "LocalMsg.proto";
service HpmcSvc {
  rpc Call(LocalMsg) returns (google.protobuf.Empty);
}
`,
		},
		{
			ProtoFileID:        2,
			GitRepoID:          10,
			RepoName:           "comf-hpmc",
			SubsystemSlug:      "comf-hpmc",
			BundleID:           100,
			Category:           models.ProtoCategoryBusiness,
			RepoFilePath:       "hpmc/src/cp/include/pg/LocalMsg.proto",
			CleanRelPath:       "comf-hpmc/hpmc/src/cp/include/LocalMsg.proto",
			LogicalPath:        "comf-hpmc/hpmc/src/cp/include/LocalMsg.proto",
			HasExplicitMapping: true,
			PackageName:        "comf.hpmc",
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "comf.hpmc.LocalMsg"}},
			Content: `syntax = "proto2";
package comf.hpmc;
message LocalMsg { optional string id = 1; }
`,
		},
	}

	out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
		ClosureOnly:        true,
		StripPGSegment:     true,
		EnableR7AutoFix:    true,
		MaxR7Rounds:        5,
		EnableR8Quarantine: true,
		MaxR8Rounds:        10,
	})
	if err != nil {
		t.Fatalf("ReconcilePoolInMemory failed: %v", err)
	}
	if out.Report.Stats.CompileErrorCount != 0 || out.Report.Stats.QuarantinedCount != 0 {
		t.Fatalf("expected 0 errors and 0 quarantined (no ghost empty.proto!), got stats=%+v quarantined=%+v", out.Report.Stats, out.Report.Quarantined)
	}
	for _, f := range out.Files {
		if f.ProtoFileID == 1 {
			if !strings.Contains(f.Content, `import "google/protobuf/empty.proto";`) {
				t.Fatalf("expected bare empty.proto expanded to google/protobuf/empty.proto, got:\n%s", f.Content)
			}
			if !strings.Contains(f.Content, `import "comf-hpmc/hpmc/src/cp/include/LocalMsg.proto";`) {
				t.Fatalf("expected bare LocalMsg.proto expanded to same-dir logical path, got:\n%s", f.Content)
			}
		}
	}
}

func TestRunPoolReconcile_StageBBaselinePreservedAcrossIdempotentRuns(t *testing.T) {
	ctx := context.Background()
	rootDB, _ := setupGitClientTestDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, rootDB, "PR_IDEM")
	pid := tree.Product.ID
	tmpRoot := t.TempDir()
	protosDir := filepath.Join(tmpRoot, "protos")

	if err := models.WithPool(rootDB, pid, verPool.ID, func(db *gorm.DB) error {
		repo := models.GitRepo{
			ProductID:        &pid,
			Name:             "app-idempotent",
			PlatformRepoID:   9201,
			SourceMode:       models.GitSourceModePlatformShared,
			SyncStrategy:     models.GitSyncStrategyLocalCacheOnly,
			Provider:         models.GitProviderGitLab,
			RepoURL:          "http://mock/app-idempotent.git",
			DefaultBranch:    "main",
			SubsystemSlug:    "app",
			PathRewritesJSON: []byte(`{"pg/Svc.proto":"app/Svc.proto","pg/Helper.proto":"app/Helper.proto"}`),
			ProtoStatus:      models.GitRepoProtoStatusHasProto,
			SyncEnabled:      true,
		}
		if err := db.Create(&repo).Error; err != nil {
			t.Fatal(err)
		}
		testutil.BindGovernanceRepo(t, db, repo, tree.Module.ID)
		bundle := models.GitProtoBundle{
			ProductID:        pid,
			GitRepoID:        repo.ID,
			BundleName:       "app-main",
			Category:         models.ProtoCategoryBusiness,
			TargetSchemaName: "app_idem",
			SubdirPath:       "pg",
			AutoCompile:      true,
		}
		if err := db.Create(&bundle).Error; err != nil {
			t.Fatal(err)
		}

		// Stage B baseline has broken import "missing/Helper.proto"
		stageBSvc := `syntax = "proto2";
package app.idem;
import "missing/Helper.proto";
service IdemSvc {
  rpc Call(app.idem.HelperMsg) returns (app.idem.HelperMsg);
}
`
		helperSrc := `syntax = "proto2";
package app.idem;
message HelperMsg { optional string ok = 1; }
`
		createVerFile := func(fp, rp, pkg, content, imps, syms string, isSvc bool) (models.ProtoFile, models.ProtoFileVersion) {
			pf := models.ProtoFile{
				GitRepoID:         repo.ID,
				BundleID:          bundle.ID,
				TargetSchemaName:  bundle.TargetSchemaName,
				Category:          bundle.Category,
				FilePath:          fp,
				RepoFilePath:      rp,
				CleanRelPath:      fp,
				PackageName:       pkg,
				NormalizerVersion: "rule-normalizer/v2",
				PipelineStatus:    models.ProtoPipelineNormalized,
				IsUServiceSource:  isSvc,
				ImportsJSON:       []byte(imps),
				SymbolsJSON:       []byte(syms),
				ContentSHA256:     testSHA256Hex(content),
				LineCount:         6,
				LatestVersionNum:  1,
				LatestCommitSHA:   "c1",
			}
			if err := db.Create(&pf).Error; err != nil {
				t.Fatal(err)
			}
			ver := models.ProtoFileVersion{
				ProtoFileID:       pf.ID,
				Version:           1,
				VersionTag:        "v1",
				SourceType:        models.ProtoSourceGitSync,
				CommitSHA:         "c1",
				RawContentText:    content,
				StageBContentText: content,
				ContentText:       content,
				ContentSHA256:     pf.ContentSHA256,
				LineCount:         6,
				CommittedAt:       time.Now().UTC(),
			}
			if err := db.Create(&ver).Error; err != nil {
				t.Fatal(err)
			}
			_ = db.Model(&pf).Update("latest_version_id", ver.ID).Error
			return pf, ver
		}

		svcPF, svcVer := createVerFile("app/Svc.proto", "pg/Svc.proto", "app.idem", stageBSvc, `["missing/Helper.proto"]`, `[{"kind":"SERVICE","full_name":"app.idem.IdemSvc"}]`, true)
		_, _ = createVerFile("app/Helper.proto", "pg/Helper.proto", "app.idem", helperSrc, `[]`, `[{"kind":"MESSAGE","full_name":"app.idem.HelperMsg"}]`, false)

		opts := PoolReconcileOptions{
			ProductID:          pid,
			ClosureOnly:        true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        5,
			EnableR8Quarantine: true,
			MaxR8Rounds:        10,
			ProtosDir:          protosDir,
		}
		run1, rep1, err := RunPoolReconcile(ctx, db, opts)
		if err != nil {
			t.Fatalf("run1 failed: %v", err)
		}
		if rep1.Stats.CompileErrorCount != 0 || rep1.Stats.AutoFixCount != 1 {
			t.Fatalf("expected 1 auto_fix and 0 errors in run1, got stats=%+v", rep1.Stats)
		}

		// Verify StageBContentText was NOT overwritten by R7 fix(a), while ContentText has the reconciled path!
		var afterVer models.ProtoFileVersion
		if err := db.First(&afterVer, svcVer.ID).Error; err != nil {
			t.Fatal(err)
		}
		if afterVer.StageBContentText != stageBSvc {
			t.Fatalf("StageBContentText must stay clean Stage B baseline, got:\n%s", afterVer.StageBContentText)
		}
		if !strings.Contains(afterVer.ContentText, `import "app/Helper.proto";`) {
			t.Fatalf("expected ContentText to contain reconciled import, got:\n%s", afterVer.ContentText)
		}

		// Run 2: must re-derive the exact same output idempotently from StageBContentText!
		run2, rep2, err := RunPoolReconcile(ctx, db, opts)
		if err != nil {
			t.Fatalf("run2 failed: %v", err)
		}
		if rep2.Stats.AutoFixCount != 1 || rep2.Stats.CompileErrorCount != 0 {
			t.Fatalf("expected run2 to remain idempotent (auto_fix_count=1, errors=0), got %+v", rep2.Stats)
		}
		if run2.InputFingerprint != run1.InputFingerprint {
			t.Fatalf("expected identical InputFingerprint across idempotent runs: %s vs %s", run1.InputFingerprint, run2.InputFingerprint)
		}
		_ = svcPF
		return nil
	}); err != nil {
		t.Fatalf("WithPool: %v", err)
	}
}

func TestPoolReconciler_SafeImportCoordinates_OutOfClosureAndGuards(t *testing.T) {
	ctx := context.Background()
	cfg := normalize.DefaultGovernanceConfig()
	cfg.Global.ImportRewrites = map[string]string{
		"sw/cm/CMExtensions.proto": "swp/platform/cm/cmutl/CMExtensions.proto",
	}

	inputs := []PoolFileInput{
		{
			ProtoFileID:        1,
			GitRepoID:          10,
			RepoName:           "swp-repo",
			BundleID:           100,
			Category:           models.ProtoCategoryBaseLib,
			RepoFilePath:       "platform/ltcommon/pg/OptionsExtensions.proto",
			CleanRelPath:       "swp/platform/ltcommon/OptionsExtensions.proto",
			LogicalPath:        "swp/platform/ltcommon/OptionsExtensions.proto",
			HasExplicitMapping: true,
			PackageName:        "swp.opt",
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "swp.opt.OptExt"}},
			Content:            "syntax = \"proto2\";\npackage swp.opt;\nmessage OptExt { optional int32 v = 1; }\n",
		},
		{
			ProtoFileID:        2,
			GitRepoID:          10,
			RepoName:           "swp-repo",
			BundleID:           100,
			Category:           models.ProtoCategoryBaseLib,
			RepoFilePath:       "platform/cm/cmutl/pg/CMExtensions.proto",
			CleanRelPath:       "swp/platform/cm/cmutl/CMExtensions.proto",
			LogicalPath:        "swp/platform/cm/cmutl/CMExtensions.proto",
			HasExplicitMapping: true,
			PackageName:        "swp.cm",
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "swp.cm.CmExt"}},
			Content:            "syntax = \"proto2\";\npackage swp.cm;\nmessage CmExt { optional int32 v = 1; }\n",
		},
		{
			ProtoFileID:        3,
			GitRepoID:          11,
			RepoName:           "other-cm-repo",
			BundleID:           101,
			Category:           models.ProtoCategoryBusiness,
			RepoFilePath:       "other/pg/CMExtensions.proto",
			CleanRelPath:       "other/CMExtensions.proto",
			LogicalPath:        "other/CMExtensions.proto",
			HasExplicitMapping: true,
			PackageName:        "other.cm",
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "other.cm.CmExt"}},
			Content:            "syntax = \"proto2\";\npackage other.cm;\nmessage CmExt { optional int32 v = 1; }\n",
		},
		{
			ProtoFileID:        4,
			GitRepoID:          12,
			RepoName:           "ambig-a",
			BundleID:           102,
			Category:           models.ProtoCategoryBusiness,
			RepoFilePath:       "a/pg/AmbigTypes.proto",
			CleanRelPath:       "a/AmbigTypes.proto",
			LogicalPath:        "a/AmbigTypes.proto",
			HasExplicitMapping: true,
			PackageName:        "ambig.a",
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "ambig.a.Foo"}},
			Content:            "syntax = \"proto2\";\npackage ambig.a;\nmessage Foo { optional int32 v = 1; }\n",
		},
		{
			ProtoFileID:        5,
			GitRepoID:          13,
			RepoName:           "ambig-b",
			BundleID:           103,
			Category:           models.ProtoCategoryBusiness,
			RepoFilePath:       "b/pg/AmbigTypes.proto",
			CleanRelPath:       "b/AmbigTypes.proto",
			LogicalPath:        "b/AmbigTypes.proto",
			HasExplicitMapping: true,
			PackageName:        "ambig.b",
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "ambig.b.Foo"}},
			Content:            "syntax = \"proto2\";\npackage ambig.b;\nmessage Foo { optional int32 v = 1; }\n",
		},
		{
			// 闭包外文件（无 uService），同时命中显式重写 + 唯一 basename + 歧义 basename（不静默择一）
			ProtoFileID:        6,
			GitRepoID:          14,
			RepoName:           "biz-out",
			BundleID:           104,
			Category:           models.ProtoCategoryBusiness,
			RepoFilePath:       "biz/pg/OutOfClosureMsg.proto",
			CleanRelPath:       "biz/OutOfClosureMsg.proto",
			LogicalPath:        "biz/OutOfClosureMsg.proto",
			HasExplicitMapping: true,
			PackageName:        "biz.out",
			Imports:            []string{"sw/OptionsExtensions.proto", "sw/cm/CMExtensions.proto", "x/AmbigTypes.proto"},
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "biz.out.Req"}},
			IsUServiceSource:   false,
			Content: `syntax = "proto2";
package biz.out;
import "sw/OptionsExtensions.proto";
import "sw/cm/CMExtensions.proto";
import "x/AmbigTypes.proto";
message Req { optional int32 id = 1; }
`,
		},
	}

	out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
		ClosureOnly:      true,
		StripPGSegment:   true,
		GovernanceConfig: &cfg,
	})
	if err != nil {
		t.Fatalf("ReconcilePoolInMemory failed: %v", err)
	}

	var outFile *PoolFileState
	for _, st := range out.Files {
		if st.ProtoFileID == 6 {
			outFile = st
			break
		}
	}
	if outFile == nil {
		t.Fatal("missing ProtoFileID=6")
	}
	if outFile.InServiceClosure {
		t.Fatalf("expected ProtoFileID=6 to remain out of service closure")
	}
	if !strings.Contains(outFile.Content, `import "swp/platform/ltcommon/OptionsExtensions.proto";`) {
		t.Fatalf("expected unique_basename rewrite for OptionsExtensions.proto, got:\n%s", outFile.Content)
	}
	if !strings.Contains(outFile.Content, `import "swp/platform/cm/cmutl/CMExtensions.proto";`) {
		t.Fatalf("expected explicit import_rewrites for CMExtensions.proto, got:\n%s", outFile.Content)
	}
	if !strings.Contains(outFile.Content, `import "x/AmbigTypes.proto";`) {
		t.Fatalf("expected ambiguous AmbigTypes.proto to stay untouched, got:\n%s", outFile.Content)
	}

	// 关闭 EnableUniqueBasenameRewrite=false 时，不应重写唯一 basename，但显式 import_rewrites 仍应生效
	disabled := false
	outDisabled, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
		ClosureOnly:                 true,
		StripPGSegment:              true,
		EnableUniqueBasenameRewrite: &disabled,
		GovernanceConfig:            &cfg,
	})
	if err != nil {
		t.Fatalf("ReconcilePoolInMemory(disabled) failed: %v", err)
	}
	for _, st := range outDisabled.Files {
		if st.ProtoFileID == 6 {
			if !strings.Contains(st.Content, `import "sw/OptionsExtensions.proto";`) {
				t.Fatalf("when EnableUniqueBasenameRewrite=false, OptionsExtensions.proto must stay unchanged:\n%s", st.Content)
			}
			if !strings.Contains(st.Content, `import "swp/platform/cm/cmutl/CMExtensions.proto";`) {
				t.Fatalf("explicit import_rewrites must still apply when unique basename disabled:\n%s", st.Content)
			}
		}
	}
}

func TestPoolReconciler_PseudoSelfImportBasicTypeMsgStripped(t *testing.T) {
	ctx := context.Background()
	inputs := []PoolFileInput{
		{
			ProtoFileID:        1,
			GitRepoID:          10,
			RepoName:           "swp-repo",
			BundleID:           100,
			Category:           models.ProtoCategoryBaseLib,
			RepoFilePath:       "platform/ltcommon/pg/BasicTypeMsg.proto",
			LogicalPath:        "swp/platform/ltcommon/BasicTypeMsg.proto",
			HasExplicitMapping: true,
			PackageName:        "sw.basic",
			Imports:            []string{"sw/BasicTypeMsg.proto"},
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.basic.VoidType"}},
			Content: `syntax = "proto2";
package sw.basic;
import "sw/BasicTypeMsg.proto";
message VoidType { optional int32 v = 1; }
`,
		},
		{
			ProtoFileID:        2,
			GitRepoID:          11,
			RepoName:           "app-repo",
			BundleID:           101,
			Category:           models.ProtoCategoryBusiness,
			RepoFilePath:       "app/pg/AppSvc.proto",
			LogicalPath:        "app/AppSvc.proto",
			HasExplicitMapping: true,
			PackageName:        "app.v1",
			Imports:            []string{"sw/BasicTypeMsg.proto"},
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "app.v1.AppSvc"}},
			IsUServiceSource:   true,
			Content: `syntax = "proto2";
package app.v1;
import "sw/BasicTypeMsg.proto";
service AppSvc { rpc Ping(sw.basic.VoidType) returns (sw.basic.VoidType); }
`,
		},
	}

	out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
		ClosureOnly:        true,
		StripPGSegment:     true,
		EnableR7AutoFix:    true,
		EnableR8Quarantine: true,
	})
	if err != nil {
		t.Fatalf("ReconcilePoolInMemory failed: %v", err)
	}
	if out.Report.Stats.CompileErrorCount != 0 || len(out.Report.Quarantined) != 0 {
		t.Fatalf("expected 0 compile errors and 0 quarantined, got stats=%+v quarantined=%+v", out.Report.Stats, out.Report.Quarantined)
	}
	var basic *PoolFileState
	for _, st := range out.Files {
		if st.ProtoFileID == 1 {
			basic = st
		}
	}
	if basic == nil || !strings.Contains(basic.Content, "auto-removed self-import") {
		t.Fatalf("expected BasicTypeMsg.proto pseudo self-import stripped, got:\n%v", basic)
	}
}

func TestPoolReconciler_QuarantineStatsSplitAndIntraBundlePathSync(t *testing.T) {
	ctx := context.Background()
	inputs := []PoolFileInput{
		{
			ProtoFileID:     1,
			GitRepoID:       10,
			RepoName:        "broken-stageb",
			BundleID:        100,
			RepoFilePath:    "pg/ParseErr.proto",
			LogicalPath:     "broken/ParseErr.proto",
			PipelineStatus:  models.ProtoPipelineQuarantined,
			QuarantineStage: models.ProtoQuarantineStageNormalize,
			StatusReason:    "PARSE_FAILED: syntax error",
			Content:         "broken syntax",
		},
		{
			ProtoFileID:        2,
			GitRepoID:          11,
			RepoName:           "app-repo",
			BundleID:           101,
			RepoFilePath:       "a/pg/Common.proto",
			CleanRelPath:       "shared/Common.proto",
			OriginalFilePath:   "shared/Common.proto",
			LogicalPath:        "shared/Common.proto",
			HasExplicitMapping: true,
			PackageName:        "shared.a",
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "shared.a.A"}},
			Content:            "syntax = \"proto2\";\npackage shared.a;\nmessage A { optional int32 a = 1; }\n",
		},
		{
			ProtoFileID:        3,
			GitRepoID:          11,
			RepoName:           "app-repo",
			BundleID:           101,
			RepoFilePath:       "b/pg/Common.proto",
			CleanRelPath:       "shared/Common.proto",
			OriginalFilePath:   "b/Common.proto",
			LogicalPath:        "shared/Common.proto",
			HasExplicitMapping: true,
			PackageName:        "shared.b",
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "shared.b.B"}},
			Content:            "syntax = \"proto2\";\npackage shared.b;\nmessage B { optional int32 b = 1; }\n",
		},
	}

	out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
		ClosureOnly:    false,
		StripPGSegment: true,
	})
	if err != nil {
		t.Fatalf("ReconcilePoolInMemory failed: %v", err)
	}
	if out.Report.Stats.StageBQuarantinedCount != 1 {
		t.Fatalf("expected StageBQuarantinedCount=1, got %+v", out.Report.Stats)
	}
	if out.Report.Stats.R8QuarantinedCount != len(out.Report.Quarantined) || out.Report.Stats.R8QuarantinedCount != 1 {
		t.Fatalf("expected R8QuarantinedCount==len(Quarantined)==1, got stats=%+v len=%d", out.Report.Stats, len(out.Report.Quarantined))
	}
	if out.Report.Stats.QuarantinedCount != out.Report.Stats.R8QuarantinedCount+out.Report.Stats.StageBQuarantinedCount {
		t.Fatalf("expected QuarantinedCount == R8 + StageB, got %+v", out.Report.Stats)
	}
	if out.Report.Quarantined[0].ProtoFileID != 3 || out.Report.Quarantined[0].LogicalPath != "b/Common.proto" {
		t.Fatalf("expected quarantined entry synced with ProtoFileID=3 and fallback path b/Common.proto, got %+v", out.Report.Quarantined[0])
	}
}

func TestPoolReconciler_Stage65SubsetRewrite_AndTwinSupersededConsistency(t *testing.T) {
	ctx := context.Background()
	boolPtr := func(v bool) *bool { return &v }

	t.Run("stage65_superset_winner_rewrites_consumer_import", func(t *testing.T) {
		inputs := []PoolFileInput{
			{
				ProtoFileID:        1,
				GitRepoID:          1,
				RepoName:           "canon-repo",
				SubsystemSlug:      "app",
				Category:           models.ProtoCategoryBaseLib,
				RepoFilePath:       "app/pg/CanonMsg.proto",
				CleanRelPath:       "app/CanonMsg.proto",
				LogicalPath:        "app/CanonMsg.proto",
				HasExplicitMapping: true,
				PackageName:        "",
				Symbols: []normalize.ParsedProtoSymbol{
					{Kind: "MESSAGE", FullName: "MsgOne"},
					{Kind: "MESSAGE", FullName: "MsgTwo"},
				},
				Content: `syntax = "proto2";
message MsgOne { optional int32 a = 1; }
message MsgTwo { optional int32 b = 2; }
`,
			},
			{
				ProtoFileID:        2,
				GitRepoID:          2,
				RepoName:           "devbench-sim",
				SubsystemSlug:      "testbench",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "testbench/pg/ShadowMsg.proto",
				CleanRelPath:       "testbench/ShadowMsg.proto",
				LogicalPath:        "testbench/ShadowMsg.proto",
				HasExplicitMapping: true,
				PackageName:        "",
				Symbols: []normalize.ParsedProtoSymbol{
					{Kind: "MESSAGE", FullName: "MsgOne"},
				},
				Content: `syntax = "proto2";
message MsgOne { optional int32 a = 1; }
`,
			},
			{
				ProtoFileID:        3,
				GitRepoID:          3,
				RepoName:           "biz-repo",
				SubsystemSlug:      "biz",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "biz/pg/BizSvc.proto",
				CleanRelPath:       "biz/BizSvc.proto",
				LogicalPath:        "biz/BizSvc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "biz.v1",
				Imports:            []string{"testbench/ShadowMsg.proto"},
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "biz.v1.BizSvc"}},
				Content: `syntax = "proto2";
package biz.v1;
import "testbench/ShadowMsg.proto";
service BizSvc { rpc Call(MsgOne) returns (MsgOne); }
`,
			},
		}

		out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        5,
			EnableR8Quarantine: true,
			MaxR8Rounds:        10,
			PerClosureCompile:  boolPtr(true),
		})
		if err != nil {
			t.Fatal(err)
		}
		if out.Report.Stats.CompileErrorCount != 0 {
			t.Fatalf("expected 0 errors after Stage 6.5 superset rewrite, got stats=%+v", out.Report.Stats)
		}
		var sawAlias bool
		for _, af := range out.Report.AutoFixes {
			if af.FixKind == "symbol_collision_alias" && af.OldImport == "testbench/ShadowMsg.proto" && af.NewImport == "app/CanonMsg.proto" {
				sawAlias = true
			}
		}
		if !sawAlias {
			t.Fatalf("expected symbol_collision_alias auto_fix, got %+v", out.Report.AutoFixes)
		}
	})

	t.Run("stage65_non_shadow_separate_closures_coexist", func(t *testing.T) {
		inputs := []PoolFileInput{
			{
				ProtoFileID:        10,
				GitRepoID:          10,
				RepoName:           "repo-a",
				SubsystemSlug:      "mod_a",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "mod_a/pg/DumpA.proto",
				CleanRelPath:       "mod_a/DumpA.proto",
				LogicalPath:        "mod_a/DumpA.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "",
				Symbols: []normalize.ParsedProtoSymbol{
					{Kind: "MESSAGE", FullName: "CommonA"},
					{Kind: "MESSAGE", FullName: "CommonB"},
					{Kind: "SERVICE", FullName: "SvcA"},
				},
				Content: `syntax = "proto2";
message CommonA { optional int32 a = 1; }
message CommonB { optional int32 b = 2; }
service SvcA { rpc Ping(CommonA) returns (CommonB); }
`,
			},
			{
				ProtoFileID:        11,
				GitRepoID:          11,
				RepoName:           "repo-b",
				SubsystemSlug:      "mod_b",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "mod_b/pg/DumpB.proto",
				CleanRelPath:       "mod_b/DumpB.proto",
				LogicalPath:        "mod_b/DumpB.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "",
				Symbols: []normalize.ParsedProtoSymbol{
					{Kind: "MESSAGE", FullName: "CommonA"},
					{Kind: "MESSAGE", FullName: "CommonB"},
					{Kind: "SERVICE", FullName: "SvcB"},
				},
				Content: `syntax = "proto2";
message CommonA { optional int32 a = 1; }
message CommonB { optional int32 b = 2; }
service SvcB { rpc Pong(CommonA) returns (CommonB); }
`,
			},
		}

		out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        5,
			EnableR8Quarantine: true,
			MaxR8Rounds:        10,
			PerClosureCompile:  boolPtr(true),
		})
		if err != nil {
			t.Fatal(err)
		}
		if out.Report.Stats.QuarantinedCount != 0 || out.Report.Stats.CompileErrorCount != 0 {
			t.Fatalf("expected non-shadow files in separate closures to coexist, got stats=%+v quarantined=%+v", out.Report.Stats, out.Report.Quarantined)
		}
	})

	t.Run("twin_quarantine_consistency_marks_superseded_without_touching_shadow", func(t *testing.T) {
		states := []*PoolFileState{
			{
				PoolFileInput: PoolFileInput{
					ProtoFileID:    1,
					RepoName:       "winner-repo",
					LogicalPath:    "app/Dup.proto",
					PipelineStatus: models.ProtoPipelineNormalized,
				},
			},
			{
				PoolFileInput: PoolFileInput{
					ProtoFileID:     2,
					RepoName:        "loser-repo",
					LogicalPath:     "app/Dup.proto",
					PipelineStatus:  models.ProtoPipelineQuarantined,
					QuarantineStage: models.ProtoQuarantineStageReconcileR8,
					StatusReason:    "genuinely-missing (file does not exist in any repo): old/Missing.proto",
				},
			},
			{
				PoolFileInput: PoolFileInput{
					ProtoFileID:     3,
					RepoName:        "shadow-repo",
					LogicalPath:     "app/Dup.proto",
					PipelineStatus:  models.ProtoPipelineQuarantined,
					QuarantineStage: models.ProtoQuarantineStageReconcileR8,
					StatusReason:    "shadow-symbol-collision (winner: app/Dup.proto, symbol: X)",
				},
			},
		}
		rep := &PoolReconcileReport{
			Quarantined: []PoolQuarantinedEntry{
				{ProtoFileID: 2, LogicalPath: "app/Dup.proto", RepoName: "loser-repo", Reason: states[1].StatusReason, IsRootCause: true},
				{ProtoFileID: 3, LogicalPath: "app/Dup.proto", RepoName: "shadow-repo", Reason: states[2].StatusReason, IsRootCause: true},
			},
		}
		reconcileTwinQuarantineConsistency(states, rep)
		if !strings.HasPrefix(states[1].StatusReason, "superseded-by-active-copy (active_repo: winner-repo") || !states[1].IsExternalCopy {
			t.Fatalf("expected superseded-by-active-copy on twin loser, got reason=%q ext=%v", states[1].StatusReason, states[1].IsExternalCopy)
		}
		if rep.Quarantined[0].IsRootCause || !strings.HasPrefix(rep.Quarantined[0].Reason, "superseded-by-active-copy") {
			t.Fatalf("expected report entry updated, got %+v", rep.Quarantined[0])
		}
		if !strings.HasPrefix(states[2].StatusReason, "shadow-symbol-collision") {
			t.Fatalf("shadow-symbol-collision reason must stay intact, got %q", states[2].StatusReason)
		}
	})
}
