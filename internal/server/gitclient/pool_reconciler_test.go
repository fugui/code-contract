package gitclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	commonModels "code-common/backend/models"
	"code-contract/models"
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

	cfg := DefaultGovernanceConfig()
	cfg.Global.SharedBaseSources = []SharedBaseSourceSpec{{PathHint: incDir, Priority: 1}}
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
			Symbols: []ParsedProtoSymbol{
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
			Symbols: []ParsedProtoSymbol{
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
			Symbols: []ParsedProtoSymbol{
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
			Symbols: []ParsedProtoSymbol{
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
			Symbols: []ParsedProtoSymbol{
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
			Symbols: []ParsedProtoSymbol{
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
	db, _ := setupGitClientTestDB(t)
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

	govDoc := DefaultGovernanceConfig()
	govDoc.Global.SharedBaseSources = []SharedBaseSourceSpec{{PathHint: incDir, Priority: 1}}

	repo := models.GitRepo{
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
	bundle := models.GitProtoBundle{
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
		NormalizerVersion: ruleNormalizerBaseVersion,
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
		NormalizerVersion: ruleNormalizerBaseVersion,
		PipelineStatus:    models.ProtoPipelineNormalized,
		ContentSHA256:     testSHA256Hex("message TrackTC{}"),
		LineCount:         1,
		LatestVersionNum:  1,
		LatestCommitSHA:   "c1",
	}
	if err := db.Create(&pfTC).Error; err != nil {
		t.Fatalf("create pfTC failed: %v", err)
	}

	run, report, err := RunPoolReconcile(ctx, db, PoolReconcileOptions{
		TriggeredBy:      "test-admin",
		ClosureOnly:      true,
		StripPGSegment:   true,
		CodesDir:         tmpRoot,
		ProtosDir:        filepath.Join(tmpRoot, "protos"),
		GovernanceConfig: &govDoc,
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
	platRepo := commonModels.Repository{
		ID:           uint(repo.PlatformRepoID),
		DepartmentID: dep.ID,
		Name:         repo.Name,
		URL:          repo.RepoURL,
		HTTPURL:      repo.RepoURL,
		OwnerID:      owner.ID,
		Branch:       "main",
		ServiceGroup: repo.SubsystemSlug,
		IsActive:     true,
	}
	if err := db.Create(&platRepo).Error; err != nil {
		t.Fatal(err)
	}
	_, _, _, err = AlignPlatformRepositories(ctx, db)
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
}

func TestRunPoolReconcile_R8QuarantineAndRevivalDBPersistence(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()
	tmpRoot := t.TempDir()

	govDoc := DefaultGovernanceConfig()

	repo1 := models.GitRepo{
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
	bundle1 := models.GitProtoBundle{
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
		NormalizerVersion: ruleNormalizerBaseVersion,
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
	bundle2 := models.GitProtoBundle{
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
		NormalizerVersion: ruleNormalizerBaseVersion,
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
			Symbols: []ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "mc.icc.ICCLifeCycleReq"}},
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
			Symbols: []ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "mc.icc.M2Anchor"}},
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
			Symbols: []ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "mc.icc.ICCLifeCycleReq"}},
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
			Symbols: []ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "mc.icc.M3Anchor"}},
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
			Symbols: []ParsedProtoSymbol{{Kind: "SERVICE", FullName: "mc.svc.MCConsumerService"}},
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
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()
	tmpRoot := t.TempDir()
	govDoc := DefaultGovernanceConfig()

	repoMC := models.GitRepo{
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

	bundleMC := models.GitProtoBundle{
		GitRepoID:        repoMC.ID,
		BundleName:       "icc-icc-pg",
		Category:         models.ProtoCategoryBusiness,
		TargetSchemaName: "icc_icc_pg",
		SubdirPath:       "icc/icc/pg",
		AutoCompile:      true,
	}
	bundleConsumer := models.GitProtoBundle{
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
			NormalizerVersion: ruleNormalizerBaseVersion,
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
}

func TestRunPoolReconcile_IntraBundleSwapAndChainRename_NoFalseQuarantine(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()

	repo := models.GitRepo{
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
			NormalizerVersion: ruleNormalizerBaseVersion,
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
}

func TestRunPoolReconcile_IntraBundleCollisionWithStageBQuarantined(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()
	tmpRoot := t.TempDir()
	govDoc := DefaultGovernanceConfig()

	repo := models.GitRepo{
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
	bundle := models.GitProtoBundle{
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
		NormalizerVersion: ruleNormalizerBaseVersion,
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
		NormalizerVersion: ruleNormalizerBaseVersion,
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
		NormalizerVersion: ruleNormalizerBaseVersion,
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
		NormalizerVersion: ruleNormalizerBaseVersion,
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
}
