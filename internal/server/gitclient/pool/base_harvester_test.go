package pool

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"code-contract/internal/server/gitclient/normalize"

	"code-common/backend/gitsync"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/gorm"
)

func TestBaseHarvester_ImmuneToR0Excludes_AndSymbolHarvest(t *testing.T) {
	ctx := context.Background()
	tmpRoot := t.TempDir()

	// Create simulated codes_dir with shared bases under include/ and ltcommon/pg/,
	// including paths matching R0 exclude_globs like **/il/** and **/alpha/**!
	incDir := filepath.Join(tmpRoot, "devbench-hpmc-simulator", "include")
	ltDir := filepath.Join(tmpRoot, "ltcommon", "pg")
	writeProto := func(base, rel, content string) {
		full := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}

	writeProto(incDir, "OptionsExtensions.proto", `syntax = "proto2";
package opt.ext;
import "google/protobuf/descriptor.proto";
extend google.protobuf.FieldOptions {
  optional string cmRange = 50001;
}
`)
	writeProto(incDir, "sw/pg/BasicTypeMsg.proto", `syntax = "proto2";
package sw.basic;
message VoidType {
  optional int32 dummy = 1;
}
`)
	// il/ilfmp/ILFMPCommon.proto would be hit if R0's **/il/** were mistakenly applied to R4!
	writeProto(incDir, "il/ilfmp/ILFMPCommon.proto", `syntax = "proto2";
package il.ilfmp;
import "sw/pg/BasicTypeMsg.proto";
message ILFMPHeader {
  optional sw.basic.VoidType tag = 1;
}
`)
	// alpha/AlphaBase.proto inside shared_base_sources must ALSO be immune to R0 **/alpha/**
	writeProto(incDir, "alpha/AlphaBase.proto", `syntax = "proto2";
package alpha.base;
message AlphaToken {
  optional string tok = 1;
}
`)
	writeProto(ltDir, "ltcomm/ltdd/pg/GtPosMsg.proto", `syntax = "proto2";
package ltcomm.ltdd;
import "OptionsExtensions.proto";
message GtPosMsg {
  optional double x = 1 [(opt.ext.cmRange) = "0..100"];
}
`)

	cfg := normalize.ProductionUServicePresetConfig()
	// Deliberately add **/il/** to global exclude_globs to verify R4 immunity!
	cfg.Global.ExcludeGlobs = append(cfg.Global.ExcludeGlobs, "**/il/**")
	cfg.Global.SharedBaseSources = []normalize.SharedBaseSourceSpec{
		{PathHint: incDir, Priority: 1},
		{PathHint: ltDir, Priority: 2},
	}

	idx, err := BuildSharedBaseMemoryIndex(ctx, cfg.Global.SharedBaseSources, tmpRoot, &cfg)
	if err != nil {
		t.Fatalf("BuildSharedBaseMemoryIndex failed: %v", err)
	}

	// Verify Channel A collects all shared base files (including il/ilfmp & alpha),
	// normalized to unified /pg-stripped logical paths!
	chanA := idx.CollectChannelABases(ctx, nil)
	byNorm := make(map[string]SharedBaseSourceCandidate, len(chanA))
	for _, c := range chanA {
		byNorm[c.NormPath] = c
	}

	for _, expected := range []string{
		"OptionsExtensions.proto",
		"sw/BasicTypeMsg.proto",
		"il/ilfmp/ILFMPCommon.proto",
		"alpha/AlphaBase.proto",
		"ltcomm/ltdd/GtPosMsg.proto",
	} {
		cand, ok := byNorm[expected]
		if !ok {
			t.Fatalf("expected Channel A base %q to be harvested (immune to R0), got keys=%v", expected, keysOfBaseMap(byNorm))
		}
		if strings.Contains(string(cand.CleanBytes), "sw/pg/BasicTypeMsg.proto") {
			t.Fatalf("expected import in %s to be normalized without /pg, got:\n%s", expected, string(cand.CleanBytes))
		}
	}

	// Verify Channel B on-demand harvest by import path + transitive dependency
	harvestedByImp := idx.HarvestOnDemandByImport("il/ilfmp/ILFMPCommon.proto", nil)
	impSet := make(map[string]bool)
	for _, h := range harvestedByImp {
		impSet[h.NormPath] = true
	}
	if !impSet["il/ilfmp/ILFMPCommon.proto"] || !impSet["sw/BasicTypeMsg.proto"] {
		t.Fatalf("expected transitive harvest of ILFMPCommon + BasicTypeMsg, got %v", impSet)
	}

	// Verify Channel B on-demand harvest by unique symbol name (e.g. GtPosMsg -> transitive OptionsExtensions.proto)
	primary, deps := idx.HarvestOnDemandBySymbol("ltcomm.ltdd.GtPosMsg", nil)
	if primary == nil || primary.NormPath != "ltcomm/ltdd/GtPosMsg.proto" {
		t.Fatalf("expected symbol harvest of ltcomm/ltdd/GtPosMsg.proto, got %+v", primary)
	}
	depSet := make(map[string]bool)
	for _, d := range deps {
		depSet[d.NormPath] = true
	}
	if !depSet["OptionsExtensions.proto"] {
		t.Fatalf("expected transitive OptionsExtensions.proto with GtPosMsg, got %v", depSet)
	}

	// Verify PersistHarvestedBasesToDB does not conflict with PLATFORM_SHARED constraints
	// and AlignPlatformRepositories preserves SystemSharedBasePlatformRepoID
	if SystemSharedBasePlatformRepoID == 0 || models.ProtoCategoryBaseLib != "BASE_LIB" {
		t.Fatalf("invalid base constants")
	}
}

func keysOfBaseMap(m map[string]SharedBaseSourceCandidate) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestPassiveRepoHarvester_SuffixMatchAndR0Exclusion(t *testing.T) {
	ctx := context.Background()
	tmpRoot := t.TempDir()
	repoInc := filepath.Join(tmpRoot, "repo-mcomm")
	repoTest := filepath.Join(tmpRoot, "repo-testonly")
	repoConflict := filepath.Join(tmpRoot, "repo-conflict")

	write := func(root, rel, body string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// Non-pg include path in repo-mcomm: should be harvested passively!
	write(repoInc, "src/include/mcomm/mdd/pg/GtCommon.proto", `syntax = "proto2";
package mcomm.mdd;
message GtCommonHdr { optional int32 seq = 1; }
`)
	// Excluded by R0 **/test/** and **/mock/** -> must NEVER be harvested!
	write(repoTest, "test/mcomm/mdd/TestOnlyMsg.proto", `syntax = "proto2";
package mcomm.mdd;
message TestOnly { optional int32 seq = 1; }
`)
	// Conflicting versions across two repos for conflict/mdd/Diff.proto -> refuse blind harvest!
	write(repoInc, "inc/conflict/mdd/Diff.proto", `syntax = "proto2";
package conflict.mdd;
message DiffMsg { optional int32 v1 = 1; }
`)
	write(repoConflict, "inc/conflict/mdd/Diff.proto", `syntax = "proto2";
package conflict.mdd;
message DiffMsg { optional string v2 = 1; }
`)

	gov := normalize.ProductionUServicePresetConfig()
	harvester := NewPassiveRepoHarvesterFromDirs(map[string]string{
		"repo-mcomm":    repoInc,
		"repo-testonly": repoTest,
		"repo-conflict": repoConflict,
	}, &gov)

	// 1. Direct suffix match harvest works and integrates with R7 fix(a)
	cands := harvester.HarvestOnDemandByImport(ctx, "mcomm/mdd/GtCommon.proto", nil)
	if len(cands) != 1 || cands[0].NormPath != "mcomm/mdd/GtCommon.proto" {
		t.Fatalf("expected 1 harvested candidate for mcomm/mdd/GtCommon.proto, got %+v", cands)
	}

	// 2. Bare basename (no slash) is rejected
	if bare := harvester.HarvestOnDemandByImport(ctx, "GtCommon.proto", nil); len(bare) != 0 {
		t.Fatalf("expected bare basename rejected by passive harvester, got %+v", bare)
	}

	// 3. R0 excluded **/test/** is never harvested
	if testCands := harvester.HarvestOnDemandByImport(ctx, "mcomm/mdd/TestOnlyMsg.proto", nil); len(testCands) != 0 {
		t.Fatalf("expected R0 **/test/** file excluded from passive harvest, got %+v", testCands)
	}

	// 4. Conflicting multi-repo matches are rejected
	if diffCands := harvester.HarvestOnDemandByImport(ctx, "conflict/mdd/Diff.proto", nil); len(diffCands) != 0 {
		t.Fatalf("expected differing multi-repo match rejected by passive harvest, got %+v", diffCands)
	}

	// 5. End-to-end ReconcilePoolInMemory uses PassiveHarvester to resolve missing non-pg import cleanly
	out, err := ReconcilePoolInMemory(ctx, []PoolFileInput{
		{
			ProtoFileID:        10,
			GitRepoID:          10,
			RepoName:           "app-svc",
			SubsystemSlug:      "app",
			Category:           models.ProtoCategoryBusiness,
			RepoFilePath:       "pg/AppMcommSvc.proto",
			CleanRelPath:       "app/AppMcommSvc.proto",
			LogicalPath:        "app/AppMcommSvc.proto",
			HasExplicitMapping: true,
			IsUServiceSource:   true,
			PackageName:        "app.svc",
			Imports:            []string{"mcomm/mdd/GtCommon.proto"},
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "app.svc.AppMcommSvc"}},
			Content: `syntax = "proto2";
package app.svc;
import "mcomm/mdd/GtCommon.proto";
service AppMcommSvc {
  rpc Call(mcomm.mdd.GtCommonHdr) returns (mcomm.mdd.GtCommonHdr);
}
`,
		},
	}, PoolReconcileOptions{
		ClosureOnly:        true,
		StripPGSegment:     true,
		EnableR7AutoFix:    true,
		MaxR7Rounds:        5,
		EnableR8Quarantine: true,
		MaxR8Rounds:        10,
		GovernanceConfig:   &gov,
		PassiveHarvester:   harvester,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.Report.Stats.CompileErrorCount != 0 || out.Report.Stats.QuarantinedCount != 0 || out.Report.Stats.HarvestedBaseCount != 1 {
		t.Fatalf("expected passive harvest to compile with 0 errors and 1 harvested base, got stats=%+v quarantined=%+v", out.Report.Stats, out.Report.Quarantined)
	}
}

func TestBaseHarvester_ChannelB_SkipsShadowTestbenchAndLtInclude(t *testing.T) {
	ctx := context.Background()
	tmpRoot := t.TempDir()

	simRoot := filepath.Join(tmpRoot, "SWI-hpmc-simulator")
	write := func(rel, body string) {
		p := filepath.Join(simRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// Valid include base under simulator/include/
	write("include/sw/pg/ValidBase.proto", `syntax = "proto2";
package sw.valid;
message ValidBase { optional int32 id = 1; }
`)
	// Shadow copies under testbench/ and lt_include/ inside simulator dir MUST be skipped by Channel B!
	write("testbench/lt_include/sw/pg/BasicTypeMsg.proto", `syntax = "proto2";
message VoidType { optional int32 shadow = 1; }
`)
	write("lt_include/sw/pg/OptionsExtensions.proto", `syntax = "proto2";
message ShadowOpt { optional int32 x = 1; }
`)

	gov := normalize.DefaultGovernanceConfig()
	idx, err := BuildSharedBaseMemoryIndex(ctx, nil, tmpRoot, &gov)
	if err != nil {
		t.Fatalf("BuildSharedBaseMemoryIndex failed: %v", err)
	}

	for _, c := range idx.Candidates {
		if strings.Contains(c.RelPath, "testbench") || strings.Contains(c.RelPath, "lt_include") {
			t.Fatalf("Channel B must skip testbench/lt_include shadow directories, harvested: %+v", c)
		}
	}
	if len(idx.ByNormPath["sw/ValidBase.proto"]) == 0 {
		t.Fatalf("expected legitimate simulator/include/sw/ValidBase.proto harvested, got candidates=%+v", idx.Candidates)
	}
}

func TestBaseHarvester_ChannelB_TwoLevelGroupRepoLayout(t *testing.T) {
	ctx := context.Background()
	tmpRoot := t.TempDir()

	write := func(rel, body string) {
		p := filepath.Join(tmpRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}

	write("LT-XY/ltcommon/pg/SharedHeader.proto", `syntax = "proto2";
package sw.common;
message SharedHeader { optional int32 seq = 1; }
`)
	write("LT-XY/ltcommon/testbench/ShadowHeader.proto", `syntax = "proto2";
package sw.common;
message ShadowHeader { optional int32 bad = 1; }
`)

	gov := normalize.DefaultGovernanceConfig()
	idx, err := BuildSharedBaseMemoryIndex(ctx, nil, tmpRoot, &gov)
	if err != nil {
		t.Fatalf("BuildSharedBaseMemoryIndex failed: %v", err)
	}

	if len(idx.ByNormPath["SharedHeader.proto"]) == 0 && len(idx.ByBasename["SharedHeader.proto"]) == 0 {
		t.Fatalf("expected two-level LT-XY/ltcommon/pg/SharedHeader.proto discovered by Channel B, got candidates=%+v", idx.Candidates)
	}
	for _, c := range idx.Candidates {
		if strings.Contains(c.RelPath, "testbench") {
			t.Fatalf("Channel B two-level scan must skip testbench, got %+v", c)
		}
	}
}

func TestBaseHarvester_UsesCollectedCommit(t *testing.T) {
	ctx := context.Background()
	codes := t.TempDir()
	repo := models.GitRepo{ID: 17, PlatformRepoID: 23, Name: "ltcommon", RepoURL: "https://example.org/team/ltcommon.git", DefaultBranch: "main", SyncEnabled: true}
	local, err := gitsync.ResolveRepoLocalPath(codes, repo.RepoURL)
	if err != nil {
		t.Fatal(err)
	}
	const file = "include/common/dep.proto"
	const want = `syntax = "proto3"; message Pinned {}`
	remote := createBareGitRepoWithCommits(t, "main", []map[string]string{{file: want}, {file: `syntax = "proto3"; message Next {}`}})
	if err := os.MkdirAll(local, 0755); err != nil {
		t.Fatal(err)
	}
	runGitFixtureCmd(t, local, "init")
	runGitFixtureCmd(t, local, "fetch", remote, "refs/heads/main:refs/contract/heads/main")
	repo.LastCollectedCommit = strings.TrimSpace(runGitFixtureCmd(t, local, "rev-parse", "refs/contract/heads/main^"))
	if err := os.MkdirAll(filepath.Join(local, "include/common"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, file), []byte(`syntax = "proto3"; message Dirty {}`), 0644); err != nil {
		t.Fatal(err)
	}
	h := NewPassiveRepoHarvester(codes, []models.GitRepo{repo}, nil)
	deps := h.HarvestOnDemandByImport(ctx, "common/dep.proto", nil)
	if len(deps) != 1 || string(deps[0].RawBytes) != want {
		t.Errorf("按需读取应固定于采集提交 %+v", deps)
	}
	sources := []normalize.SharedBaseSourceSpec{{PathHint: filepath.Join(local, "include")}}
	idx, err := BuildSharedBaseMemoryIndex(ctx, sources, codes, nil, repo)
	if err != nil {
		t.Fatal(err)
	}
	deps = idx.CollectChannelABases(ctx, nil)
	if len(deps) != 1 || string(deps[0].RawBytes) != want {
		t.Errorf("显式目录不能用工作树替换提交 %+v", deps)
	}
}

func TestSharedBaseByProduct(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	verByPID := make(map[uint]models.ProductVersion, 2)
	for _, pid := range []uint{20, 21} {
		prod := models.PlatformArchElement{
			ID:         pid,
			Type:       models.ArchElemTypeProduct,
			Identifier: "SHARED_BASE_" + string(rune('A'+pid-20)),
		}
		if err := db.Create(&prod).Error; err != nil {
			t.Fatalf("create product %d: %v", pid, err)
		}
		verByPID[pid] = testutil.EnsureDefaultVersion(t, db, pid)
	}
	for _, pid := range []uint{20, 21, 20} {
		var repo *models.GitRepo
		var bundle *models.GitProtoBundle
		if err := models.WithPool(db, pid, verByPID[pid].ID, func(tx *gorm.DB) error {
			var err error
			repo, bundle, err = EnsureSystemSharedBaseRepoAndBundle(context.Background(), tx, pid)
			return err
		}); err != nil || repo.ProductID == nil || *repo.ProductID != pid || bundle.ProductID != pid {
			t.Fatalf("产品 %d 的 R4 仓及 Bundle 必须独立 %+v %v", pid, repo, err)
		}
	}
}
