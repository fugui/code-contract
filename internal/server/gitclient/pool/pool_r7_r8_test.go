package pool

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"code-contract/internal/server/gitclient/normalize"

	"code-contract/models"
)

func TestPoolR7R8_FourFixClasses_RootCauseQuarantine_AndWorkspaceExport(t *testing.T) {
	ctx := context.Background()

	t.Run("fix_a_fix_b_variant_swap_and_root_cause_quarantine", func(t *testing.T) {
		tmpRoot := t.TempDir()
		incDir := filepath.Join(tmpRoot, "include")
		if err := os.MkdirAll(filepath.Join(incDir, "sw", "pg"), 0755); err != nil {
			t.Fatal(err)
		}
		// R4 Channel B target harvested via missing symbol sw.basic.HarvestedMeta!
		if err := os.WriteFile(filepath.Join(incDir, "sw", "pg", "HarvestedMeta.proto"), []byte(`syntax = "proto2";
package sw.basic;
message HarvestedMeta { optional string trace_id = 1; }
`), 0644); err != nil {
			t.Fatal(err)
		}

		cfg := normalize.DefaultGovernanceConfig()
		cfg.Global.SharedBaseSources = []normalize.SharedBaseSourceSpec{{PathHint: incDir, Priority: 1}}
		idx, err := BuildSharedBaseMemoryIndex(ctx, cfg.Global.SharedBaseSources, tmpRoot, &cfg)
		if err != nil {
			t.Fatal(err)
		}

		inputs := []PoolFileInput{
			// 1. Service proto:
			//    - wrong import "wrong/dir/TargetHelper.proto" -> fix(a) rewrites to "app/TargetHelper.proto"
			//    - missing import for same-dir sibling SiblingReq -> fix(b) adds "app/SiblingTypes.proto" (with line_map shift)
			//    - missing import for sw.basic.HarvestedMeta -> fix(b) harvests via R4 Channel B -> adds "sw/HarvestedMeta.proto"
			//    - missing symbol ConflictExtra from shared/ConflictMsg.proto -> variant_swap flips loser->winner!
			{
				ProtoFileID:        1,
				GitRepoID:          10,
				RepoName:           "app-svc",
				SubsystemSlug:      "app",
				BundleID:           100,
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/AppService.proto",
				CleanRelPath:       "app/AppService.proto",
				LogicalPath:        "app/AppService.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				Content: `syntax = "proto2";
package app.v1;
import "wrong/dir/TargetHelper.proto";
import "shared/ConflictMsg.proto";
service AppService {
  rpc DoWork(SiblingReq) returns (app.helper.HelperRsp);
  rpc Audit(ConflictExtra) returns (sw.basic.HarvestedMeta);
}
`,
				PackageName: "app.v1",
				Imports: []string{
					"wrong/dir/TargetHelper.proto",
					"shared/ConflictMsg.proto",
				},
				Symbols: []normalize.ParsedProtoSymbol{
					{Kind: "SERVICE", FullName: "app.v1.AppService"},
				},
			},
			{
				ProtoFileID:        2,
				GitRepoID:          10,
				RepoName:           "app-svc",
				SubsystemSlug:      "app",
				BundleID:           100,
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/TargetHelper.proto",
				CleanRelPath:       "app/TargetHelper.proto",
				LogicalPath:        "app/TargetHelper.proto",
				HasExplicitMapping: true,
				Content: `syntax = "proto2";
package app.helper;
message HelperRsp { optional string val = 1; }
`,
				PackageName: "app.helper",
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "app.helper.HelperRsp"}},
			},
			// 同目录兄弟文件定义 SiblingReq，同时另一个更远目录也定义了同名消息以验证同目录优先！
			{
				ProtoFileID:        3,
				GitRepoID:          10,
				RepoName:           "app-svc",
				SubsystemSlug:      "app",
				BundleID:           100,
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/SiblingTypes.proto",
				CleanRelPath:       "app/SiblingTypes.proto",
				LogicalPath:        "app/SiblingTypes.proto",
				HasExplicitMapping: true,
				Content: `syntax = "proto2";
package app.v1;
message SiblingReq { optional string req_id = 1; }
`,
				PackageName: "app.v1",
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "app.v1.SiblingReq"}},
			},
			{
				ProtoFileID:        4,
				GitRepoID:          99,
				RepoName:           "other-repo",
				SubsystemSlug:      "other",
				BundleID:           990,
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/FarSibling.proto",
				CleanRelPath:       "other/FarSibling.proto",
				LogicalPath:        "other/FarSibling.proto",
				HasExplicitMapping: true,
				Content: `syntax = "proto2";
package other.v1;
message SiblingReq { optional string wrong_far = 1; }
`,
				PackageName: "other.v1",
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "other.v1.SiblingReq"}},
			},
			// Variant swap candidates at shared/ConflictMsg.proto:
			// a_winner wins initial R3 alphabetically/base_lib, lacks ConflictExtra; z_loser defines ConflictExtra!
			{
				ProtoFileID:        5,
				GitRepoID:          20,
				RepoName:           "a-shared-old",
				SubsystemSlug:      "shared",
				BundleID:           200,
				Category:           models.ProtoCategoryBaseLib,
				RepoFilePath:       "shared/pg/ConflictMsg.proto",
				CleanRelPath:       "shared/ConflictMsg.proto",
				LogicalPath:        "shared/ConflictMsg.proto",
				HasExplicitMapping: true,
				Content: `syntax = "proto2";
package app.v1;
message BaseOnly { optional string x = 1; }
`,
				PackageName: "app.v1",
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "app.v1.BaseOnly"}},
			},
			{
				ProtoFileID:        6,
				GitRepoID:          21,
				RepoName:           "z-shared-new",
				SubsystemSlug:      "shared",
				BundleID:           201,
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "shared/pg/ConflictMsg.proto",
				CleanRelPath:       "shared/ConflictMsg.proto",
				LogicalPath:        "shared/ConflictMsg.proto",
				HasExplicitMapping: true,
				Content: `syntax = "proto2";
package app.v1;
message BaseOnly { optional string x = 1; }
message ConflictExtra { optional string extra = 2; }
`,
				PackageName: "app.v1",
				Symbols: []normalize.ParsedProtoSymbol{
					{Kind: "MESSAGE", FullName: "app.v1.BaseOnly"},
					{Kind: "MESSAGE", FullName: "app.v1.ConflictExtra"},
				},
			},
			// R8 根因 vs 受害者：BrokenRoot.proto 含语法损坏，VictimCaller.proto 仅引用 UnknownBrokenType
			{
				ProtoFileID:        7,
				GitRepoID:          30,
				RepoName:           "broken-svc",
				SubsystemSlug:      "broken",
				BundleID:           300,
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/BrokenRoot.proto",
				CleanRelPath:       "broken/BrokenRoot.proto",
				LogicalPath:        "broken/BrokenRoot.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				Content: `syntax = "proto2";
package broken.v1;
service BrokenRootSvc {
  rpc Call(UnknownReqType) returns (BrokenInvalidField);
}
message BadMsg { invalid_keyword_without_type = ; }
`,
				PackageName: "broken.v1",
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "broken.v1.BrokenRootSvc"}},
			},
		}

		out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        10,
			EnableR8Quarantine: true,
			MaxR8Rounds:        150,
			GovernanceConfig:   &cfg,
			BaseIndex:          idx,
		})
		if err != nil {
			t.Fatalf("ReconcilePoolInMemory failed: %v", err)
		}
		if out.Report.Stats.CompileErrorCount != 0 {
			t.Fatalf("expected 0 remaining compile errors after R7+R8, got %d (report=%+v)", out.Report.Stats.CompileErrorCount, out.Report)
		}

		var gotFixA, gotFixB_Sibling, gotFixB_Harvest, gotVariantSwap bool
		for _, af := range out.Report.AutoFixes {
			switch {
			case af.FixKind == "fix(a)" && af.OldImport == "wrong/dir/TargetHelper.proto" && af.NewImport == "app/TargetHelper.proto":
				gotFixA = true
			case af.FixKind == "fix(b)" && af.NewImport == "app/SiblingTypes.proto":
				gotFixB_Sibling = true
			case af.FixKind == "fix(b)" && af.NewImport == "sw/HarvestedMeta.proto":
				gotFixB_Harvest = true
			case af.FixKind == "variant_swap" && af.FilePath == "shared/ConflictMsg.proto" && af.NewImport == "z-shared-new":
				gotVariantSwap = true
			}
		}
		if !gotFixA || !gotFixB_Sibling || !gotFixB_Harvest || !gotVariantSwap {
			t.Fatalf("expected fix(a), fix(b) sibling + harvest, variant_swap; got auto_fixes=%+v", out.Report.AutoFixes)
		}

		if len(out.Report.Quarantined) != 1 || out.Report.Quarantined[0].LogicalPath != "broken/BrokenRoot.proto" || !out.Report.Quarantined[0].IsRootCause {
			t.Fatalf("expected BrokenRoot.proto quarantined as root cause, got %+v", out.Report.Quarantined)
		}

		// Verify AppService line_map shifted when imports were inserted
		for _, f := range out.Files {
			if f.LogicalPath == "app/AppService.proto" {
				if len(f.LineMap) == 0 {
					t.Fatalf("expected LineMap updated on fix(b) insertion")
				}
			}
		}

		// Export workspace/ and verify clean-report.json + clean protocompile compilation from disk!
		protosDir := filepath.Join(tmpRoot, "protos")
		ver, linkPath, err := exportReconciledWorkspace(protosDir, 42, out)
		if err != nil {
			t.Fatalf("exportReconciledWorkspace failed: %v", err)
		}
		if ver == "" || linkPath == "" {
			t.Fatalf("expected non-empty version and linkPath")
		}
		repBytes, err := os.ReadFile(filepath.Join(linkPath, ".clean-report.json"))
		if err != nil {
			t.Fatalf("expected .clean-report.json in workspace: %v", err)
		}
		var diskReport PoolReconcileReport
		if err := json.Unmarshal(repBytes, &diskReport); err != nil || diskReport.Stats.CompileErrorCount != 0 {
			t.Fatalf("unexpected .clean-report.json: err=%v stats=%+v", err, diskReport.Stats)
		}

		// Load all exported .proto files from disk and compile cleanly with protocompile
		diskFiles := make(map[string][]byte)
		if err := filepath.WalkDir(linkPath, func(p string, d fs.DirEntry, wErr error) error {
			if wErr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".proto") {
				return wErr
			}
			rel, _ := filepath.Rel(linkPath, p)
			b, rErr := os.ReadFile(p)
			if rErr != nil {
				return rErr
			}
			diskFiles[filepath.ToSlash(rel)] = b
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		errs, _ := CompileClosureWithProtocompile(ctx, diskFiles)
		if len(errs) != 0 {
			t.Fatalf("expected 0 protocompile errors on exported workspace/, got %+v", errs)
		}
	})

	t.Run("fix_c_only_joint_progress_and_oscillation_guard", func(t *testing.T) {
		// AppOnlyFixC ALREADY imports shared/LegacyTypes.proto (bad dependency missing NeededPayload),
		// while shared/V2Types.proto defines NeededPayload! Only fix(c) can heal this -> must NOT fall into R8!
		inputs := []PoolFileInput{
			{
				ProtoFileID:        101,
				GitRepoID:          1,
				RepoName:           "app-c",
				SubsystemSlug:      "app",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/CallerC.proto",
				CleanRelPath:       "app/CallerC.proto",
				LogicalPath:        "app/CallerC.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				Content: `syntax = "proto2";
package app.c;
import "shared/Types.proto";
service CallerCSvc {
  rpc Call(shared.c.NeededPayload) returns (shared.c.NeededPayload);
}
`,
				PackageName: "app.c",
				Imports:     []string{"shared/Types.proto"},
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "app.c.CallerCSvc"}},
			},
			{
				ProtoFileID:        102,
				GitRepoID:          2,
				RepoName:           "legacy-types",
				SubsystemSlug:      "shared",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/Types.proto",
				CleanRelPath:       "shared/Types.proto",
				LogicalPath:        "shared/Types.proto",
				HasExplicitMapping: true,
				Content: `syntax = "proto2";
package shared.c;
message OtherPayload { optional string id = 1; }
`,
				PackageName: "shared.c",
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "shared.c.OtherPayload"}},
			},
			{
				ProtoFileID:        103,
				GitRepoID:          3,
				RepoName:           "v2-types",
				SubsystemSlug:      "v2",
				Category:           models.ProtoCategoryBaseLib,
				RepoFilePath:       "shared/pg/Types.proto",
				CleanRelPath:       "v2/shared/Types.proto",
				LogicalPath:        "v2/shared/Types.proto",
				HasExplicitMapping: true,
				Content: `syntax = "proto2";
package shared.c;
message NeededPayload { optional string id = 1; }
`,
				PackageName: "shared.c",
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "shared.c.NeededPayload"}},
			},
		}

		// Notice resolveMissingSymbolTarget might also fix via fix(b) if fix(b) adds v2/shared/Types.proto.
		// To isolate fix(c) ONLY: make LegacyTypes.proto define OtherPayload + NeededConflict, or ensure fix(c) handles replacing stale import.
		// Wait: if we disable fix(b) or test direct swap when NeededPayload exists ONLY in same-basename v2/shared/Types.proto while CallerC imports shared/Types.proto,
		// BOTH fix(b) and fix(c) wouldn't run together if fix(b) wasn't colliding!
		// What causes fix(b) to skip and ONLY fix(c) to succeed? SYMBOL COLLISION with OtherPayload!
		inputs[1].Content = `syntax = "proto2";
package shared.c;
message DuplicateBase { optional string d = 1; }
`
		inputs[1].Symbols = []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "shared.c.DuplicateBase"}}
		inputs[2].Content = `syntax = "proto2";
package shared.c;
message DuplicateBase { optional string d = 1; }
message NeededPayload { optional string id = 1; }
`
		inputs[2].Symbols = []normalize.ParsedProtoSymbol{
			{Kind: "MESSAGE", FullName: "shared.c.DuplicateBase"},
			{Kind: "MESSAGE", FullName: "shared.c.NeededPayload"},
		}
		// Because DuplicateBase is in both shared/Types.proto AND v2/shared/Types.proto:
		// - fix(b) ADDING v2/shared/Types.proto alongside shared/Types.proto is blocked by hasDirectImportSymbolCollision!
		// - ONLY fix(c) SWAPPING shared/Types.proto -> v2/shared/Types.proto avoids the DuplicateBase collision AND resolves NeededPayload!

		out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        5,
			EnableR8Quarantine: true,
			MaxR8Rounds:        10,
		})
		if err != nil {
			t.Fatal(err)
		}
		if out.Report.Stats.CompileErrorCount != 0 {
			t.Fatalf("expected fix(c) ONLY to achieve 0 compile errors, got errs=%d autoFixes=%+v quarantined=%+v",
				out.Report.Stats.CompileErrorCount, out.Report.AutoFixes, out.Report.Quarantined)
		}
		var sawFixC bool
		for _, af := range out.Report.AutoFixes {
			if af.FixKind == "fix(c)" && af.OldImport == "shared/Types.proto" && af.NewImport == "v2/shared/Types.proto" {
				sawFixC = true
			}
		}
		if !sawFixC {
			t.Fatalf("expected fix(c) swap entry, got %+v", out.Report.AutoFixes)
		}
		if len(out.Report.Quarantined) != 0 {
			t.Fatalf("expected 0 quarantined when fix(c) heals cleanly, got %+v", out.Report.Quarantined)
		}
	})

	t.Run("r8_root_cause_priority_duplicate_symbol_over_victim", func(t *testing.T) {
		inputs := []PoolFileInput{
			// 根因文件 DupDefA.proto 与 DupDefB.proto 符号冲突 (already defined)，VictimService.proto 仅引用 DupMsg 且附加引用 MissingType
			{
				ProtoFileID:        201,
				GitRepoID:          1,
				RepoName:           "victim-svc",
				SubsystemSlug:      "app",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/VictimSvc.proto",
				CleanRelPath:       "app/VictimSvc.proto",
				LogicalPath:        "app/VictimSvc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				Content: `syntax = "proto2";
package app.r8;
import "app/DupDefA.proto";
service VictimSvc {
  rpc Call(app.r8.BadRefOnly) returns (app.r8.DupMsg);
}
`,
				PackageName: "app.r8",
				Imports:     []string{"app/DupDefA.proto"},
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "app.r8.VictimSvc"}},
			},
			{
				ProtoFileID:        202,
				GitRepoID:          2,
				RepoName:           "dup-a",
				SubsystemSlug:      "app",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/DupDefA.proto",
				CleanRelPath:       "app/DupDefA.proto",
				LogicalPath:        "app/DupDefA.proto",
				HasExplicitMapping: true,
				Content: `syntax = "proto2";
package app.r8;
message DupMsg { optional string a = 1; }
message BrokenSyntax { bad_token = ; }
`,
				PackageName: "app.r8",
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "app.r8.DupMsg"}},
			},
		}

		// 关闭 R7，直接验证 R8 根因权重排序：DupDefA (语法/符号根因) 必须先于 VictimSvc 被选中并隔离！
		out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    false,
			EnableR8Quarantine: true,
			MaxR8Rounds:        10,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Report.Quarantined) == 0 {
			t.Fatalf("expected at least 1 quarantined entry")
		}
		// VictimSvc 虽是受害者且还报错 BadRefOnly，但 DupDefA 含语法根因，应优先被标记 is_root_cause=true 隔离！
		var sawRootCause bool
		for _, q := range out.Report.Quarantined {
			if q.LogicalPath == "app/DupDefA.proto" && q.IsRootCause {
				sawRootCause = true
			}
		}
		if !sawRootCause {
			t.Fatalf("expected app/DupDefA.proto prioritized as root cause in R8, got %+v", out.Report.Quarantined)
		}
	})
}

func TestPoolReconcile_BenchmarkFixture_AndOptionalCorpus(t *testing.T) {
	ctx := context.Background()

	t.Run("multi_subsystem_deterministic_benchmark", func(t *testing.T) {
		tmpRoot := t.TempDir()
		incDir := filepath.Join(tmpRoot, "shared_inc")
		if err := os.MkdirAll(filepath.Join(incDir, "il", "pg"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(incDir, "il", "pg", "ilfmp.proto"), []byte(`syntax = "proto2";
package il.ilfmp;
message HeaderMeta { optional string session_id = 1; }
`), 0644); err != nil {
			t.Fatal(err)
		}

		govDoc := normalize.ProductionUServicePresetConfig()
		govDoc.Global.SharedBaseSources = []normalize.SharedBaseSourceSpec{{PathHint: incDir, Priority: 1}}
		idx, err := BuildSharedBaseMemoryIndex(ctx, govDoc.Global.SharedBaseSources, tmpRoot, &govDoc)
		if err != nil {
			t.Fatal(err)
		}

		// Run Stage B normalizer v2 on raw uService input first
		norm := &normalize.RuleBasedNormalizer{Config: &govDoc}
		rawSvc := `/* uService comment package fake; */
package fake.svc;
import "ilfmp.proto";
message ReqItem {
    optional string order_id = 1;
    optional il.ilfmp.HeaderMeta meta = 2;
}
uService BenchTradeService {
    interface SubmitOrder(ReqItem) oneway;
}
`
		repo := models.GitRepo{
			ID:            10,
			Name:          "LT-bench-trade",
			SubsystemSlug: "trade",
			SyncEnabled:   true,
		}
		normOut, err := norm.Normalize(ctx, normalize.NormalizeInput{
			Repo:  repo,
			Files: map[string][]byte{"trade/pg/BenchTrade.proto": []byte(rawSvc)},
		})
		if err != nil {
			t.Fatal(err)
		}
		normRes := normOut.Files["trade/pg/BenchTrade.proto"]
		if !normRes.IsUServiceSource || normRes.CleanRelPath != "trade/BenchTrade.proto" {
			t.Fatalf("unexpected Stage B v2 result: %+v", normRes)
		}
		gate := normalize.ParseProtoSyntaxOnly(normRes.CleanRelPath, normRes.CleanContent)
		if !gate.Passed {
			t.Fatalf("expected converted uService proto to parse cleanly, got %s\n%s", gate.ErrorSummary, string(normRes.CleanContent))
		}

		// Notice BenchTrade uses package il.ilfmp.HeaderMeta or import "ilfmp.proto" -> replace with reference to HeaderMeta
		_ = idx
		benchInputs := []PoolFileInput{
			{
				ProtoFileID:      1,
				GitRepoID:        10,
				RepoName:         repo.Name,
				SubsystemSlug:    repo.SubsystemSlug,
				Category:         models.ProtoCategoryBusiness,
				RepoFilePath:     "trade/pg/BenchTrade.proto",
				CleanRelPath:     normRes.CleanRelPath,
				LogicalPath:      normRes.CleanRelPath,
				IsUServiceSource: true,
				Content:          string(normRes.CleanContent),
				PackageName:      gate.PackageName,
				Imports:          gate.Imports,
				Symbols:          gate.Symbols,
			},
		}

		opts := PoolReconcileOptions{
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        10,
			EnableR8Quarantine: true,
			MaxR8Rounds:        150,
			GovernanceConfig:   &govDoc,
			BaseIndex:          idx,
		}
		out1, err := ReconcilePoolInMemory(ctx, benchInputs, opts)
		if err != nil {
			t.Fatal(err)
		}
		out2, err := ReconcilePoolInMemory(ctx, benchInputs, opts)
		if err != nil {
			t.Fatal(err)
		}
		if out1.Report.Stats.CompileErrorCount != 0 || out1.Report.Stats.PostStripCollisionCount != 0 {
			t.Fatalf("expected 0 errors & 0 post-strip collisions in benchmark, got %+v", out1.Report)
		}
		b1, _ := json.Marshal(out1.Report)
		b2, _ := json.Marshal(out2.Report)
		if string(b1) != string(b2) {
			t.Fatalf("benchmark run not deterministic")
		}
	})

	t.Run("optional_external_corpus_regression", func(t *testing.T) {
		corpusDir := strings.TrimSpace(os.Getenv("ADR28_CORPUS_DIR"))
		if corpusDir == "" {
			t.Skip("ADR28_CORPUS_DIR 未设置，跳过现网快照离线回归")
		}
		if _, err := os.Stat(corpusDir); err != nil {
			t.Skipf("ADR28_CORPUS_DIR %q 不可访问，跳过: %v", corpusDir, err)
		}
	})
}

func TestPoolR7R8_QuarantineRevival_TransitiveAndGuards(t *testing.T) {
	ctx := context.Background()

	t.Run("delayed_dependency_revival", func(t *testing.T) {
		run1Inputs := []PoolFileInput{
			{
				ProtoFileID:        1,
				GitRepoID:          10,
				RepoName:           "LTComm-ltdd",
				SubsystemSlug:      "ltcomm",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "ltdd/pg/GtWaferAlignmentMsg.proto",
				CleanRelPath:       "ltcomm/ltdd/GtWaferAlignmentMsg.proto",
				LogicalPath:        "ltcomm/ltdd/GtWaferAlignmentMsg.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PipelineStatus:     models.ProtoPipelineNormalized,
				Content: `syntax = "proto2";
package ltcomm.ltdd;
import "sw/CommonType.proto";
service WaferAlignSvc {
  rpc Align(sw.common.CommonHeader) returns (sw.common.CommonHeader);
}
`,
				PackageName: "ltcomm.ltdd",
				Imports:     []string{"sw/CommonType.proto"},
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "ltcomm.ltdd.WaferAlignSvc"}},
			},
		}

		out1, err := ReconcilePoolInMemory(ctx, run1Inputs, PoolReconcileOptions{
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        5,
			EnableR8Quarantine: true,
			MaxR8Rounds:        10,
		})
		if err != nil {
			t.Fatalf("run1 ReconcilePoolInMemory failed: %v", err)
		}
		if len(out1.Files) != 1 || out1.Files[0].PipelineStatus != models.ProtoPipelineQuarantined {
			t.Fatalf("expected GtWaferAlignmentMsg quarantined in run1, got %+v", out1.Files)
		}
		if out1.Files[0].QuarantineStage != models.ProtoQuarantineStageReconcileR8 {
			t.Fatalf("expected QuarantineStage=%s, got %q", models.ProtoQuarantineStageReconcileR8, out1.Files[0].QuarantineStage)
		}

		// Run 2: feed Run 1's quarantined state back in, plus newly arrived sw/CommonType.proto
		st1 := out1.Files[0]
		run2Inputs := []PoolFileInput{
			{
				ProtoFileID:        st1.ProtoFileID,
				GitRepoID:          st1.GitRepoID,
				RepoName:           st1.RepoName,
				SubsystemSlug:      st1.SubsystemSlug,
				Category:           st1.Category,
				RepoFilePath:       st1.RepoFilePath,
				CleanRelPath:       st1.CleanRelPath,
				LogicalPath:        st1.LogicalPath,
				HasExplicitMapping: st1.HasExplicitMapping,
				IsUServiceSource:   st1.IsUServiceSource,
				Content:            st1.Content,
				PackageName:        st1.PackageName,
				Imports:            st1.Imports,
				Symbols:            st1.Symbols,
				PipelineStatus:     st1.PipelineStatus,
				QuarantineStage:    st1.QuarantineStage,
				StatusReason:       st1.StatusReason,
			},
			{
				ProtoFileID:        2,
				GitRepoID:          20,
				RepoName:           "SW-swp",
				SubsystemSlug:      "sw",
				Category:           models.ProtoCategoryBaseLib,
				RepoFilePath:       "platform/ltcommon/pg/CommonType.proto",
				CleanRelPath:       "sw/CommonType.proto",
				LogicalPath:        "sw/CommonType.proto",
				HasExplicitMapping: true,
				PipelineStatus:     models.ProtoPipelineNormalized,
				Content: `syntax = "proto2";
package sw.common;
message CommonHeader { optional string trace_id = 1; }
`,
				PackageName: "sw.common",
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.common.CommonHeader"}},
			},
		}

		out2, err := ReconcilePoolInMemory(ctx, run2Inputs, PoolReconcileOptions{
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        5,
			EnableR8Quarantine: true,
			MaxR8Rounds:        10,
		})
		if err != nil {
			t.Fatalf("run2 ReconcilePoolInMemory failed: %v", err)
		}
		if out2.Report.Stats.CompileErrorCount != 0 || out2.Report.Stats.RevivedCount != 1 {
			t.Fatalf("expected 0 errors & 1 revived in run2, got stats=%+v revived=%+v", out2.Report.Stats, out2.Report.Revived)
		}
		for _, f := range out2.Files {
			if f.LogicalPath == "ltcomm/ltdd/GtWaferAlignmentMsg.proto" {
				if f.PipelineStatus != models.ProtoPipelineNormalized || f.StatusReason != "" || f.QuarantineStage != models.ProtoQuarantineStageNone {
					t.Fatalf("expected clean revival, got status=%s stage=%q reason=%q", f.PipelineStatus, f.QuarantineStage, f.StatusReason)
				}
			}
		}
	})

	t.Run("multi_hop_transitive_revival", func(t *testing.T) {
		inputs := []PoolFileInput{
			{
				ProtoFileID:        11,
				GitRepoID:          1,
				RepoName:           "svc-repo",
				SubsystemSlug:      "svc",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/Svc.proto",
				CleanRelPath:       "svc/Svc.proto",
				LogicalPath:        "svc/Svc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PipelineStatus:     models.ProtoPipelineNormalized,
				Content: `syntax = "proto2";
package svc.v1;
import "mid/A.proto";
service MultiHopSvc {
  rpc Ping(mid.MsgA) returns (mid.MsgA);
}
`,
				PackageName: "svc.v1",
				Imports:     []string{"mid/A.proto"},
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "svc.v1.MultiHopSvc"}},
			},
			{
				ProtoFileID:        12,
				GitRepoID:          2,
				RepoName:           "mid-repo",
				SubsystemSlug:      "mid",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/A.proto",
				CleanRelPath:       "mid/A.proto",
				LogicalPath:        "mid/A.proto",
				HasExplicitMapping: true,
				PipelineStatus:     models.ProtoPipelineQuarantined,
				QuarantineStage:    models.ProtoQuarantineStageReconcileR8,
				StatusReason:       "file does not exist: mid/B.proto",
				Content: `syntax = "proto2";
package mid;
import "mid/B.proto";
message MsgA { optional MsgB b = 1; }
`,
				PackageName: "mid",
				Imports:     []string{"mid/B.proto"},
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "mid.MsgA"}},
			},
			{
				ProtoFileID:        13,
				GitRepoID:          2,
				RepoName:           "mid-repo",
				SubsystemSlug:      "mid",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/B.proto",
				CleanRelPath:       "mid/B.proto",
				LogicalPath:        "mid/B.proto",
				HasExplicitMapping: true,
				PipelineStatus:     models.ProtoPipelineQuarantined,
				QuarantineStage:    models.ProtoQuarantineStageReconcileR8,
				StatusReason:       "file does not exist: sw/Common.proto",
				Content: `syntax = "proto2";
package mid;
import "sw/Common.proto";
message MsgB { optional sw.Leaf l = 1; }
`,
				PackageName: "mid",
				Imports:     []string{"sw/Common.proto"},
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "mid.MsgB"}},
			},
			{
				ProtoFileID:        14,
				GitRepoID:          3,
				RepoName:           "sw-repo",
				SubsystemSlug:      "sw",
				Category:           models.ProtoCategoryBaseLib,
				RepoFilePath:       "pg/Common.proto",
				CleanRelPath:       "sw/Common.proto",
				LogicalPath:        "sw/Common.proto",
				HasExplicitMapping: true,
				PipelineStatus:     models.ProtoPipelineNormalized,
				Content: `syntax = "proto2";
package sw;
message Leaf { optional string id = 1; }
`,
				PackageName: "sw",
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "sw.Leaf"}},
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
			t.Fatal(err)
		}
		if out.Report.Stats.CompileErrorCount != 0 || out.Report.Stats.RevivedCount != 2 || out.Report.Stats.QuarantinedCount != 0 {
			t.Fatalf("expected 2 transitive revivals and 0 errors/quarantines, got stats=%+v", out.Report.Stats)
		}
	})

	t.Run("stage_ab_quarantine_never_revived", func(t *testing.T) {
		inputs := []PoolFileInput{
			{
				ProtoFileID:        21,
				GitRepoID:          1,
				RepoName:           "app",
				SubsystemSlug:      "app",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/OkSvc.proto",
				CleanRelPath:       "app/OkSvc.proto",
				LogicalPath:        "app/OkSvc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PipelineStatus:     models.ProtoPipelineNormalized,
				Content: `syntax = "proto2";
package app;
message Ok { optional string id = 1; }
service OkSvc { rpc Ping(Ok) returns (Ok); }
`,
				PackageName: "app",
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "app.OkSvc"}},
			},
			{
				ProtoFileID:        22,
				GitRepoID:          2,
				RepoName:           "bad-lfs",
				SubsystemSlug:      "bad",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/Lfs.proto",
				CleanRelPath:       "bad/Lfs.proto",
				LogicalPath:        "bad/Lfs.proto",
				HasExplicitMapping: true,
				PipelineStatus:     models.ProtoPipelineQuarantined,
				QuarantineStage:    models.ProtoQuarantineStageCollect,
				StatusReason:       "LFS_POINTER",
				Content:            "",
			},
			{
				ProtoFileID:        23,
				GitRepoID:          2,
				RepoName:           "bad-parse",
				SubsystemSlug:      "bad",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/Parse.proto",
				CleanRelPath:       "bad/Parse.proto",
				LogicalPath:        "bad/Parse.proto",
				HasExplicitMapping: true,
				PipelineStatus:     models.ProtoPipelineQuarantined,
				QuarantineStage:    models.ProtoQuarantineStageNormalize,
				StatusReason:       "PARSE_FAILED: syntax error",
				Content:            "syntax = \"proto2\"; message Broken { = ; }",
			},
			{
				ProtoFileID:        24,
				GitRepoID:          2,
				RepoName:           "bad-manual",
				SubsystemSlug:      "bad",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/Manual.proto",
				CleanRelPath:       "bad/Manual.proto",
				LogicalPath:        "bad/Manual.proto",
				HasExplicitMapping: true,
				PipelineStatus:     models.ProtoPipelineQuarantined,
				QuarantineStage:    "",
				StatusReason:       "FILE_QUARANTINED: quarantined_files",
				Content:            "syntax = \"proto2\"; package bad; message M { optional string x = 1; }",
			},
			{
				ProtoFileID:        25,
				GitRepoID:          2,
				RepoName:           "bad-out-of-closure",
				SubsystemSlug:      "bad",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/OutBroken.proto",
				CleanRelPath:       "bad/OutBroken.proto",
				LogicalPath:        "bad/OutBroken.proto",
				HasExplicitMapping: true,
				PipelineStatus:     models.ProtoPipelineQuarantined,
				QuarantineStage:    models.ProtoQuarantineStageReconcileR8,
				StatusReason:       "L3:1 unknown type MissingX",
				Content: `syntax = "proto2";
package bad;
message OutBroken { optional MissingX x = 1; }
`,
				PackageName: "bad",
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
			t.Fatal(err)
		}
		if out.Report.Stats.RevivedCount != 0 {
			t.Fatalf("expected 0 revivals (Stage A/B and broken out-of-closure must stay quarantined), got %+v", out.Report.Revived)
		}
		for _, f := range out.Files {
			if f.RepoFilePath != "pg/OkSvc.proto" && f.PipelineStatus != models.ProtoPipelineQuarantined {
				t.Fatalf("expected %s to stay QUARANTINED, got %s", f.RepoFilePath, f.PipelineStatus)
			}
		}
	})

	t.Run("r8_budget_exhausted_no_revival_leak", func(t *testing.T) {
		inputs := make([]PoolFileInput, 0, 3)
		for i := 1; i <= 3; i++ {
			inputs = append(inputs, PoolFileInput{
				ProtoFileID:        uint64(30 + i),
				GitRepoID:          uint64(30 + i),
				RepoName:           fmt.Sprintf("leak-guard-%d", i),
				SubsystemSlug:      "lg",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       fmt.Sprintf("pg/BrokenType%d.proto", i),
				CleanRelPath:       fmt.Sprintf("lg/BrokenType%d.proto", i),
				LogicalPath:        fmt.Sprintf("lg/BrokenType%d.proto", i),
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PipelineStatus:     models.ProtoPipelineQuarantined,
				QuarantineStage:    models.ProtoQuarantineStageReconcileR8,
				StatusReason:       "unknown type MissingType",
				Content: fmt.Sprintf(`syntax = "proto2";
package lg.v%d;
service BrokenSvc%d {
  rpc Call(MissingType%d) returns (MissingType%d);
}
`, i, i, i, i),
				PackageName: fmt.Sprintf("lg.v%d", i),
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: fmt.Sprintf("lg.v%d.BrokenSvc%d", i, i)}},
			})
		}

		out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    false,
			EnableR8Quarantine: true,
			MaxR8Rounds:        1,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !out.Report.Stats.R8BudgetExhausted {
			t.Fatalf("expected R8BudgetExhausted=true when MaxR8Rounds=1 for 3 independent errors, got %+v", out.Report.Stats)
		}
		if out.Report.Stats.RevivedCount != 0 {
			t.Fatalf("expected 0 revivals on budget exhaustion leak guard, got %+v", out.Report.Revived)
		}
		for _, f := range out.Files {
			if f.PipelineStatus != models.ProtoPipelineQuarantined {
				t.Fatalf("expected %s rolled back to QUARANTINED when budget exhausted, got %s", f.LogicalPath, f.PipelineStatus)
			}
		}
	})

	t.Run("file_does_not_exist_scoring_and_batch_wave", func(t *testing.T) {
		// 1. Verify selectR8QuarantineTarget assigns score 20 (> 15 default) for "file does not exist"
		stMissing := &PoolFileState{PoolFileInput: PoolFileInput{LogicalPath: "a/MissingImp.proto"}}
		stDefault := &PoolFileState{PoolFileInput: PoolFileInput{LogicalPath: "b/OtherErr.proto"}}
		active := map[string]*PoolFileState{
			stMissing.LogicalPath: stMissing,
			stDefault.LogicalPath: stDefault,
		}
		errsByFile := map[string][]poolCompileError{
			stMissing.LogicalPath: {{File: stMissing.LogicalPath, Line: 2, Col: 8, Msg: "file does not exist: sw/Missing.proto"}},
			stDefault.LogicalPath: {{File: stDefault.LogicalPath, Line: 3, Col: 1, Msg: "some generic failure"}},
		}
		allErrs := []poolCompileError{errsByFile[stMissing.LogicalPath][0], errsByFile[stDefault.LogicalPath][0]}
		victim, _, _, _ := selectR8QuarantineTarget(active, allErrs, errsByFile)
		if victim != stMissing {
			t.Fatalf("expected MissingImp.proto (score 20) chosen over OtherErr.proto (score 15), got %+v", victim)
		}

		// 2. Verify 20 files all importing missing file converge in <= 2 R8 rounds via batch wave
		inputs := make([]PoolFileInput, 0, 20)
		for i := 1; i <= 20; i++ {
			lp := fmt.Sprintf("wave/Svc%02d.proto", i)
			inputs = append(inputs, PoolFileInput{
				ProtoFileID:        uint64(100 + i),
				GitRepoID:          uint64(100 + i),
				RepoName:           fmt.Sprintf("wave-%02d", i),
				SubsystemSlug:      "wave",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       fmt.Sprintf("pg/Svc%02d.proto", i),
				CleanRelPath:       lp,
				LogicalPath:        lp,
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PipelineStatus:     models.ProtoPipelineNormalized,
				Content: fmt.Sprintf(`syntax = "proto2";
package wave.v%d;
import "uc/service/ChamberCommonMsg.proto";
service Svc%02d {
  rpc Call(uc.ChamberReq) returns (uc.ChamberReq);
}
`, i, i),
				PackageName: fmt.Sprintf("wave.v%d", i),
				Imports:     []string{"uc/service/ChamberCommonMsg.proto"},
				Symbols:     []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: fmt.Sprintf("wave.v%d.Svc%02d", i, i)}},
			})
		}

		out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        3,
			EnableR8Quarantine: true,
			MaxR8Rounds:        10,
		})
		if err != nil {
			t.Fatal(err)
		}
		if out.Report.Stats.CompileErrorCount != 0 || out.Report.Stats.QuarantinedCount != 20 {
			t.Fatalf("expected all 20 missing-import files quarantined with 0 remaining errors, got stats=%+v", out.Report.Stats)
		}
		if out.Report.Stats.R8Rounds > 2 {
			t.Fatalf("expected batch missing-import wave to converge in <= 2 R8 rounds, got %d", out.Report.Stats.R8Rounds)
		}
	})
}

func TestPoolReconcile_R8_CascadeVictimStructuredReasonAndBatchWave(t *testing.T) {
	ctx := context.Background()
	// 1 missing root + 20 multi-hop downstream victims (hop1 -> root, hop2..20 -> hop1)
	inputs := make([]PoolFileInput, 0, 21)
	inputs = append(inputs, PoolFileInput{
		ProtoFileID:        1,
		GitRepoID:          1,
		RepoName:           "root-miss",
		SubsystemSlug:      "app",
		Category:           models.ProtoCategoryBusiness,
		RepoFilePath:       "pg/RootCaller.proto",
		CleanRelPath:       "app/RootCaller.proto",
		LogicalPath:        "app/RootCaller.proto",
		HasExplicitMapping: true,
		IsUServiceSource:   true,
		PackageName:        "app.root",
		Imports:            []string{"external/MissingForever.proto"},
		Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "app.root.RootMsg"}, {Kind: "SERVICE", FullName: "app.root.RootSvc"}},
		Content: `syntax = "proto2";
package app.root;
import "external/MissingForever.proto";
message RootMsg { optional string id = 1; optional external.Placeholder meta = 2; }
service RootSvc { rpc Ping(RootMsg) returns (RootMsg); }
`,
	})

	for i := 1; i <= 20; i++ {
		depLP := "app/RootCaller.proto"
		depType := "app.root.RootMsg"
		if i > 1 {
			depLP = fmt.Sprintf("app/Hop%02d.proto", i-1)
			depType = fmt.Sprintf("app.hop%02d.HopMsg%02d", i-1, i-1)
		}
		lp := fmt.Sprintf("app/Hop%02d.proto", i)
		inputs = append(inputs, PoolFileInput{
			ProtoFileID:        uint64(i + 1),
			GitRepoID:          uint64(i + 1),
			RepoName:           fmt.Sprintf("hop-%02d", i),
			SubsystemSlug:      "app",
			Category:           models.ProtoCategoryBusiness,
			RepoFilePath:       fmt.Sprintf("pg/Hop%02d.proto", i),
			CleanRelPath:       lp,
			LogicalPath:        lp,
			HasExplicitMapping: true,
			IsUServiceSource:   true,
			PackageName:        fmt.Sprintf("app.hop%02d", i),
			Imports:            []string{depLP},
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: fmt.Sprintf("app.hop%02d.HopMsg%02d", i, i)}},
			Content: fmt.Sprintf(`syntax = "proto2";
package app.hop%02d;
import "%s";
message HopMsg%02d { optional %s d = 1; }
`, i, depLP, i, depType),
		})
	}

	out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
		ClosureOnly:        true,
		StripPGSegment:     true,
		EnableR7AutoFix:    true,
		MaxR7Rounds:        3,
		EnableR8Quarantine: true,
		MaxR8Rounds:        10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.Report.Stats.CompileErrorCount != 0 || out.Report.Stats.QuarantinedCount != 21 {
		t.Fatalf("expected all 21 files quarantined with 0 remaining errors, got stats=%+v", out.Report.Stats)
	}
	if out.Report.Stats.R8Rounds > 2 {
		t.Fatalf("expected multi-hop cascade wave to finish in <= 2 rounds, got %d", out.Report.Stats.R8Rounds)
	}

	rootCount := 0
	victimCount := 0
	for _, q := range out.Report.Quarantined {
		if q.LogicalPath == "app/RootCaller.proto" {
			rootCount++
			if !q.IsRootCause || !strings.HasPrefix(q.Reason, "genuinely-missing") {
				t.Fatalf("expected RootCaller to be IsRootCause=true genuinely-missing, got %+v", q)
			}
		} else {
			victimCount++
			if q.IsRootCause || !strings.HasPrefix(q.Reason, "cascade-victim (dep: app/RootCaller.proto, root_reason: genuinely-missing") {
				t.Fatalf("expected %s to be IsRootCause=false tracing back to app/RootCaller.proto, got %+v", q.LogicalPath, q)
			}
		}
	}
	if rootCount != 1 || victimCount != 20 {
		t.Fatalf("expected 1 root and 20 victims, got root=%d victim=%d", rootCount, victimCount)
	}

	// Supply missing root dependency -> all 21 files must revive cleanly!
	reviveInputs := make([]PoolFileInput, 0, len(out.Files)+1)
	for _, st := range out.Files {
		reviveInputs = append(reviveInputs, st.PoolFileInput)
	}
	reviveInputs = append(reviveInputs, PoolFileInput{
		ProtoFileID:        999,
		GitRepoID:          999,
		RepoName:           "ext-provider",
		SubsystemSlug:      "external",
		Category:           models.ProtoCategoryBaseLib,
		RepoFilePath:       "pg/MissingForever.proto",
		CleanRelPath:       "external/MissingForever.proto",
		LogicalPath:        "external/MissingForever.proto",
		HasExplicitMapping: true,
		PackageName:        "external",
		Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "external.Placeholder"}},
		Content:            "syntax = \"proto2\";\npackage external;\nmessage Placeholder { optional int32 v = 1; }\n",
	})
	out2, err := ReconcilePoolInMemory(ctx, reviveInputs, PoolReconcileOptions{
		ClosureOnly:        true,
		StripPGSegment:     true,
		EnableR7AutoFix:    true,
		MaxR7Rounds:        3,
		EnableR8Quarantine: true,
		MaxR8Rounds:        10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out2.Report.Stats.CompileErrorCount != 0 || out2.Report.Stats.QuarantinedCount != 0 || out2.Report.Stats.RevivedCount != 21 {
		t.Fatalf("expected all 21 files revived once dependency supplied, got stats=%+v", out2.Report.Stats)
	}
}

func TestPoolReconcile_R7_GhostEmptyProtoFallback(t *testing.T) {
	ctx := context.Background()
	inputs := []PoolFileInput{
		{
			ProtoFileID:        1,
			GitRepoID:          1,
			RepoName:           "comf-hpmc",
			SubsystemSlug:      "comf-hpmc",
			Category:           models.ProtoCategoryBusiness,
			RepoFilePath:       "hpmc/src/cp/include/pg/LegacySvc.proto",
			CleanRelPath:       "comf-hpmc/hpmc/src/cp/include/LegacySvc.proto",
			LogicalPath:        "comf-hpmc/hpmc/src/cp/include/LegacySvc.proto",
			HasExplicitMapping: true,
			IsUServiceSource:   true,
			PipelineStatus:     models.ProtoPipelineQuarantined,
			QuarantineStage:    models.ProtoQuarantineStageReconcileR8,
			StatusReason:       "file does not exist: comf-hpmc/hpmc/src/cp/include/empty.proto",
			PackageName:        "comf.hpmc",
			Imports:            []string{"comf-hpmc/hpmc/src/cp/include/empty.proto"},
			Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "comf.hpmc.LegacySvc"}},
			Content: `syntax = "proto2";
package comf.hpmc;
import "comf-hpmc/hpmc/src/cp/include/empty.proto";
message PingReq { optional string id = 1; }
service LegacySvc {
  rpc Ping(PingReq) returns (google.protobuf.Empty);
}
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
		t.Fatal(err)
	}
	if out.Report.Stats.CompileErrorCount != 0 || out.Report.Stats.QuarantinedCount != 0 || out.Report.Stats.RevivedCount != 1 {
		t.Fatalf("expected ghost empty.proto healed by R7 fix(a) and revived, got stats=%+v quarantined=%+v", out.Report.Stats, out.Report.Quarantined)
	}
	if !strings.Contains(out.Files[0].Content, `import "google/protobuf/empty.proto";`) {
		t.Fatalf("expected import rewritten to google/protobuf/empty.proto, got:\n%s", out.Files[0].Content)
	}
}

func TestPoolR7R8_ShadowCopyAuthorityGuards_AndGlobalSymbolCollision(t *testing.T) {
	ctx := context.Background()

	t.Run("fix_a_prefers_canonical_over_active_shadow_copy", func(t *testing.T) {
		inputs := []PoolFileInput{
			{
				ProtoFileID:        1,
				GitRepoID:          1,
				RepoName:           "app-svc",
				SubsystemSlug:      "app",
				BundleID:           10,
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/AppSvc.proto",
				CleanRelPath:       "app/AppSvc.proto",
				LogicalPath:        "app/AppSvc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "app.v1",
				Imports:            []string{"wrong/dir/BasicTypeMsg.proto"},
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "app.v1.AppSvc"}},
				Content: `syntax = "proto2";
package app.v1;
import "wrong/dir/BasicTypeMsg.proto";
service AppSvc {
  rpc Ping(VoidType) returns (VoidType);
}
`,
			},
			// Shadow copy already pulled into closure by another test file (activeByLP=true!)
			{
				ProtoFileID:        2,
				GitRepoID:          2,
				RepoName:           "SWI-simulator",
				SubsystemSlug:      "testbench",
				BundleID:           20,
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "lt_include/sw/pg/BasicTypeMsg.proto",
				CleanRelPath:       "testbench/lt_include/sw/BasicTypeMsg.proto",
				LogicalPath:        "testbench/lt_include/sw/BasicTypeMsg.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "",
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "VoidType"}},
				Content: `syntax = "proto2";
message VoidType { optional int32 shadow = 1; }
`,
			},
			// Canonical copy in SW/SWP/swp (alphabetically after "app" or if shadow was active)
			{
				ProtoFileID:        3,
				GitRepoID:          3,
				RepoName:           "SW-SWP-swp",
				SubsystemSlug:      "sw",
				BundleID:           30,
				Category:           models.ProtoCategoryBaseLib,
				RepoFilePath:       "sw/pg/BasicTypeMsg.proto",
				CleanRelPath:       "sw/BasicTypeMsg.proto",
				LogicalPath:        "sw/BasicTypeMsg.proto",
				HasExplicitMapping: true,
				PackageName:        "",
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "VoidType"}},
				Content: `syntax = "proto2";
message VoidType { optional int32 dummy = 1; }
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
			t.Fatal(err)
		}
		if out.Report.Stats.CompileErrorCount != 0 {
			t.Fatalf("expected 0 compile errors, got %d (quarantined=%+v)", out.Report.Stats.CompileErrorCount, out.Report.Quarantined)
		}
		for _, f := range out.Files {
			if f.ProtoFileID == 1 && !strings.Contains(f.Content, `import "sw/BasicTypeMsg.proto";`) {
				t.Fatalf("expected fix(a) to pick canonical sw/BasicTypeMsg.proto, got:\n%s", f.Content)
			}
			if f.ProtoFileID == 2 && f.PipelineStatus != models.ProtoPipelineQuarantined {
				t.Fatalf("expected shadow copy quarantined, got status=%s", f.PipelineStatus)
			}
		}
	})

	t.Run("fix_a_hard_guard_refuses_binding_formal_file_to_only_shadow_copy", func(t *testing.T) {
		inputs := []PoolFileInput{
			{
				ProtoFileID:        11,
				GitRepoID:          11,
				RepoName:           "biz-svc",
				SubsystemSlug:      "biz",
				BundleID:           110,
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/BizSvc.proto",
				CleanRelPath:       "biz/BizSvc.proto",
				LogicalPath:        "biz/BizSvc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "biz.v1",
				Imports:            []string{"sw/BasicTypeMsg.proto"},
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "biz.v1.BizSvc"}},
				Content: `syntax = "proto2";
package biz.v1;
import "sw/BasicTypeMsg.proto";
service BizSvc {
  rpc Call(VoidType) returns (VoidType);
}
`,
			},
			// Canonical sw/BasicTypeMsg.proto is temporarily absent; ONLY shadow copy exists in pool!
			{
				ProtoFileID:        12,
				GitRepoID:          12,
				RepoName:           "devbench-hpmc-simulator",
				SubsystemSlug:      "testbench",
				BundleID:           120,
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "lt_include/sw/pg/BasicTypeMsg.proto",
				CleanRelPath:       "testbench/lt_include/sw/BasicTypeMsg.proto",
				LogicalPath:        "testbench/lt_include/sw/BasicTypeMsg.proto",
				HasExplicitMapping: true,
				PackageName:        "",
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "VoidType"}},
				Content: `syntax = "proto2";
message VoidType { optional int32 shadow = 1; }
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
			t.Fatal(err)
		}
		for _, af := range out.Report.AutoFixes {
			if strings.Contains(af.NewImport, "testbench/") || strings.Contains(af.NewImport, "devbench") {
				t.Fatalf("hard guard violated: formal file must NEVER rewrite import to shadow copy %+v", af)
			}
		}
		for _, f := range out.Files {
			if f.ProtoFileID == 11 {
				if strings.Contains(f.Content, "testbench/lt_include/sw/BasicTypeMsg.proto") {
					t.Fatalf("formal file content must remain clean (not rewritten to shadow copy):\n%s", f.Content)
				}
				if f.PipelineStatus != models.ProtoPipelineQuarantined || !strings.Contains(f.StatusReason, "genuinely-missing") {
					t.Fatalf("expected BizSvc quarantined as genuinely-missing instead of polluted, got status=%s reason=%q", f.PipelineStatus, f.StatusReason)
				}
			}
		}
	})

	t.Run("r8_select_quarantine_target_always_spares_canonical_over_shadow", func(t *testing.T) {
		canon := &PoolFileState{
			PoolFileInput: PoolFileInput{
				ProtoFileID:   100,
				GitRepoID:     100,
				RepoName:      "SW-SWP-swp",
				SubsystemSlug: "sw",
				Category:      models.ProtoCategoryBaseLib,
				LogicalPath:   "sw/OptionsExtensions.proto",
				Symbols: []normalize.ParsedProtoSymbol{
					{Kind: "EXTENSION", FullName: "range"},
					{Kind: "EXTENSION", FullName: "displayName"},
				},
			},
		}
		shadow := &PoolFileState{
			PoolFileInput: PoolFileInput{
				ProtoFileID:   101,
				GitRepoID:     101,
				RepoName:      "SWI-simulator",
				SubsystemSlug: "testbench",
				Category:      models.ProtoCategoryBusiness,
				LogicalPath:   "testbench/lt_include/sw/OptionsExtensions.proto",
				Symbols: []normalize.ParsedProtoSymbol{
					{Kind: "EXTENSION", FullName: "range"},
				},
			},
		}
		dep1 := &PoolFileState{PoolFileInput: PoolFileInput{LogicalPath: "app/Svc1.proto", Imports: []string{"sw/OptionsExtensions.proto"}}}
		dep2 := &PoolFileState{PoolFileInput: PoolFileInput{LogicalPath: "app/Svc2.proto", Imports: []string{"sw/OptionsExtensions.proto"}}}
		active := map[string]*PoolFileState{
			canon.LogicalPath:  canon,
			shadow.LogicalPath: shadow,
			dep1.LogicalPath:   dep1,
			dep2.LogicalPath:   dep2,
		}
		// Even when protocompile reports the error directly on canon (giving canon +100 and shadow +80)
		// AND canon's path is alphabetically before shadow ('s' < 't'), R8 MUST quarantine shadow!
		errMsg := `symbol "range" already defined at testbench/lt_include/sw/OptionsExtensions.proto:7:22`
		errsByFile := map[string][]poolCompileError{
			canon.LogicalPath: {{File: canon.LogicalPath, Line: 7, Col: 22, Msg: errMsg}},
		}
		victim, isRoot, _, _ := selectR8QuarantineTarget(active, errsByFile[canon.LogicalPath], errsByFile)
		if victim != shadow || !isRoot {
			t.Fatalf("expected shadow copy quarantined as root cause, got victim=%+v isRoot=%v", victim, isRoot)
		}
	})

	t.Run("revival_and_cold_start_shadow_symbol_collision_quarantines_shadow", func(t *testing.T) {
		// Case A: Canonical file revives from historical R8 quarantine while shadow copy (with fewer symbols + reverse import) is in pool.
		// Case B: 446-style formal service depends on canonical; shadow copy has ~95% same no-package symbols and imports canonical.
		canonSrc := `syntax = "proto2";
import "google/protobuf/descriptor.proto";
extend google.protobuf.FieldOptions {
  optional string range = 50001;
  optional string displayName = 50002;
}
`
		shadowSrc := `syntax = "proto2";
import "google/protobuf/descriptor.proto";
import "sw/OptionsExtensions.proto";
extend google.protobuf.FieldOptions {
  optional string range = 50001;
}
`
		svcSrc := `syntax = "proto2";
package app.opt;
import "sw/OptionsExtensions.proto";
message OptReq { optional int32 x = 1 [(range) = "1..10"]; }
service OptSvc { rpc Check(OptReq) returns (OptReq); }
`
		inputs := []PoolFileInput{
			{
				ProtoFileID:        201,
				GitRepoID:          1,
				RepoName:           "app-opt",
				SubsystemSlug:      "app",
				BundleID:           10,
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "pg/OptSvc.proto",
				CleanRelPath:       "app/OptSvc.proto",
				LogicalPath:        "app/OptSvc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PipelineStatus:     models.ProtoPipelineNormalized,
				PackageName:        "app.opt",
				Imports:            []string{"sw/OptionsExtensions.proto"},
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "app.opt.OptReq"}, {Kind: "SERVICE", FullName: "app.opt.OptSvc"}},
				Content:            svcSrc,
			},
			{
				ProtoFileID:        202,
				GitRepoID:          2,
				RepoName:           "SW-SWP-swp",
				SubsystemSlug:      "sw",
				BundleID:           20,
				Category:           models.ProtoCategoryBaseLib,
				RepoFilePath:       "sw/pg/OptionsExtensions.proto",
				CleanRelPath:       "sw/OptionsExtensions.proto",
				LogicalPath:        "sw/OptionsExtensions.proto",
				HasExplicitMapping: true,
				PipelineStatus:     models.ProtoPipelineQuarantined,
				QuarantineStage:    models.ProtoQuarantineStageReconcileR8,
				StatusReason:       "previous transient error",
				PackageName:        "",
				Imports:            []string{"google/protobuf/descriptor.proto"},
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "EXTENSION", FullName: "range"}, {Kind: "EXTENSION", FullName: "displayName"}},
				Content:            canonSrc,
			},
			{
				ProtoFileID:        203,
				GitRepoID:          3,
				RepoName:           "SWI-XY-simulator",
				SubsystemSlug:      "testbench",
				BundleID:           30,
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "lt_include/sw/pg/OptionsExtensions.proto",
				CleanRelPath:       "testbench/lt_include/sw/OptionsExtensions.proto",
				LogicalPath:        "testbench/lt_include/sw/OptionsExtensions.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true, // even if marked as closure root, shadow must yield to canonical!
				PipelineStatus:     models.ProtoPipelineNormalized,
				PackageName:        "",
				Imports:            []string{"google/protobuf/descriptor.proto", "sw/OptionsExtensions.proto"},
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "EXTENSION", FullName: "range"}},
				Content:            shadowSrc,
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
			t.Fatal(err)
		}
		if out.Report.Stats.CompileErrorCount != 0 || out.Report.Stats.RevivedCount != 1 {
			t.Fatalf("expected 0 errors & canonical revived, got stats=%+v quarantined=%+v", out.Report.Stats, out.Report.Quarantined)
		}
		byID := make(map[uint64]*PoolFileState)
		for _, f := range out.Files {
			byID[f.ProtoFileID] = f
		}
		if byID[201].PipelineStatus != models.ProtoPipelineNormalized {
			t.Fatalf("expected formal service OptSvc normalized, got %s (%s)", byID[201].PipelineStatus, byID[201].StatusReason)
		}
		if byID[202].PipelineStatus != models.ProtoPipelineNormalized {
			t.Fatalf("expected canonical sw/OptionsExtensions.proto revived & normalized, got %s (%s)", byID[202].PipelineStatus, byID[202].StatusReason)
		}
		if byID[203].PipelineStatus != models.ProtoPipelineQuarantined {
			t.Fatalf("expected shadow copy quarantined, got %s", byID[203].PipelineStatus)
		}
	})
}

func TestPoolR7R8_DirectedClosureIsolation_SharedBaseAndSameClosureConflict(t *testing.T) {
	ctx := context.Background()
	boolPtr := func(v bool) *bool { return &v }

	baseInputs := func() []PoolFileInput {
		return []PoolFileInput{
			{
				ProtoFileID:        1,
				GitRepoID:          1,
				RepoName:           "sw-base",
				SubsystemSlug:      "sw",
				Category:           models.ProtoCategoryBaseLib,
				RepoFilePath:       "sw/pg/BasicTypeMsg.proto",
				CleanRelPath:       "sw/BasicTypeMsg.proto",
				LogicalPath:        "sw/BasicTypeMsg.proto",
				HasExplicitMapping: true,
				PackageName:        "",
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "VoidType"}},
				Content: `syntax = "proto2";
message VoidType { optional int32 v = 1; }
`,
			},
			{
				ProtoFileID:        2,
				GitRepoID:          2,
				RepoName:           "engvp-repo",
				SubsystemSlug:      "en",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "en/engvp/pg/ENGVPServiceMsgCom.proto",
				CleanRelPath:       "en/engvp/ENGVPServiceMsgCom.proto",
				LogicalPath:        "en/engvp/ENGVPServiceMsgCom.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "",
				Imports:            []string{"sw/BasicTypeMsg.proto"},
				Symbols: []normalize.ParsedProtoSymbol{
					{Kind: "ENUM", FullName: "EngvpMode"},
					{Kind: "SERVICE", FullName: "EngvpSvc"},
				},
				Content: `syntax = "proto2";
import "sw/BasicTypeMsg.proto";
enum EngvpMode { AUTO = 0; MANUAL = 1; }
message EngvpReq { optional EngvpMode m = 1; optional VoidType v = 2; }
service EngvpSvc { rpc Do(EngvpReq) returns (VoidType); }
`,
			},
			{
				ProtoFileID:        3,
				GitRepoID:          3,
				RepoName:           "smc-repo",
				SubsystemSlug:      "mc",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "mc/acm/pg/SMCMsg.proto",
				CleanRelPath:       "mc/acm/SMCMsg.proto",
				LogicalPath:        "mc/acm/SMCMsg.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "",
				Imports:            []string{"sw/BasicTypeMsg.proto"},
				Symbols: []normalize.ParsedProtoSymbol{
					{Kind: "ENUM", FullName: "SmcMode"},
					{Kind: "SERVICE", FullName: "SmcSvc"},
				},
				Content: `syntax = "proto2";
import "sw/BasicTypeMsg.proto";
enum SmcMode { AUTO = 0; MANUAL = 1; }
message SmcReq { optional SmcMode m = 1; optional VoidType v = 2; }
service SmcSvc { rpc Run(SmcReq) returns (VoidType); }
`,
			},
		}
	}

	t.Run("directed_closure_isolates_unrelated_no_pkg_enums_even_sharing_base", func(t *testing.T) {
		out, err := ReconcilePoolInMemory(ctx, baseInputs(), PoolReconcileOptions{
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
		if out.Report.Stats.CompileErrorCount != 0 || out.Report.Stats.QuarantinedCount != 0 {
			t.Fatalf("expected 0 errors and 0 quarantined under directed closure compile, got stats=%+v quarantined=%+v", out.Report.Stats, out.Report.Quarantined)
		}
	})

	t.Run("per_closure_compile_false_reproduces_global_enum_collision", func(t *testing.T) {
		out, err := ReconcilePoolInMemory(ctx, baseInputs(), PoolReconcileOptions{
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        5,
			EnableR8Quarantine: true,
			MaxR8Rounds:        10,
			PerClosureCompile:  boolPtr(false),
		})
		if err != nil {
			t.Fatal(err)
		}
		if out.Report.Stats.QuarantinedCount == 0 {
			t.Fatalf("expected global collision quarantine when PerClosureCompile=false, got stats=%+v", out.Report.Stats)
		}
	})

	t.Run("same_directed_closure_true_enum_collision_still_quarantined", func(t *testing.T) {
		inputs := []PoolFileInput{
			{
				ProtoFileID:        10,
				GitRepoID:          10,
				RepoName:           "app",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "app/pg/Svc.proto",
				CleanRelPath:       "app/Svc.proto",
				LogicalPath:        "app/Svc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "app.v1",
				Imports:            []string{"app/DefA.proto", "app/DefB.proto"},
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "app.v1.Svc"}},
				Content: `syntax = "proto2";
package app.v1;
import "app/DefA.proto";
import "app/DefB.proto";
service Svc { rpc Call(MsgA) returns (MsgB); }
`,
			},
			{
				ProtoFileID:        11,
				GitRepoID:          10,
				RepoName:           "app",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "app/pg/DefA.proto",
				CleanRelPath:       "app/DefA.proto",
				LogicalPath:        "app/DefA.proto",
				HasExplicitMapping: true,
				PackageName:        "",
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "MsgA"}, {Kind: "ENUM", FullName: "ModeA"}},
				Content: `syntax = "proto2";
enum ModeA { AUTO = 0; }
message MsgA { optional ModeA m = 1; }
`,
			},
			{
				ProtoFileID:        12,
				GitRepoID:          10,
				RepoName:           "app",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "app/pg/DefB.proto",
				CleanRelPath:       "app/DefB.proto",
				LogicalPath:        "app/DefB.proto",
				HasExplicitMapping: true,
				PackageName:        "",
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "MsgB"}, {Kind: "ENUM", FullName: "ModeB"}},
				Content: `syntax = "proto2";
enum ModeB { AUTO = 0; }
message MsgB { optional ModeB m = 1; }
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
		if out.Report.Stats.QuarantinedCount == 0 {
			t.Fatalf("expected same-closure enum collision still quarantined, got stats=%+v", out.Report.Stats)
		}
	})
}

func TestPoolR7R8_UnresolvedAliasReasonAndScopedCollision(t *testing.T) {
	ctx := context.Background()
	boolPtr := func(v bool) *bool { return &v }

	t.Run("unresolved_alias_reason_distinguished_from_genuinely_missing", func(t *testing.T) {
		st := &PoolFileState{
			PoolFileInput: PoolFileInput{
				ProtoFileID:   1,
				SubsystemSlug: "app",
				LogicalPath:   "app/Caller.proto",
				Imports:       []string{"x/Foo.proto"},
			},
		}
		active := map[string]*PoolFileState{st.LogicalPath: st}
		poolByBase := map[string][]*PoolFileState{
			"Foo.proto": {
				{PoolFileInput: PoolFileInput{ProtoFileID: 2, SubsystemSlug: "a", LogicalPath: "a/Foo.proto", PipelineStatus: models.ProtoPipelineNormalized}},
				{PoolFileInput: PoolFileInput{ProtoFileID: 3, SubsystemSlug: "b", LogicalPath: "b/Foo.proto", PipelineStatus: models.ProtoPipelineNormalized}},
			},
		}
		_, reason, isRoot := summarizeQuarantineReasonForState(st, nil, active, nil, poolByBase)
		if !isRoot || !strings.HasPrefix(reason, "unresolved-alias (import: x/Foo.proto, candidates: a/Foo.proto, b/Foo.proto)") {
			t.Fatalf("expected unresolved-alias reason, got isRoot=%v reason=%q", isRoot, reason)
		}

		// Shadow-only candidate must still report genuinely-missing
		shadowOnlyPool := map[string][]*PoolFileState{
			"Foo.proto": {
				{PoolFileInput: PoolFileInput{ProtoFileID: 4, SubsystemSlug: "testbench", RepoName: "devbench-sim", LogicalPath: "testbench/Foo.proto", PipelineStatus: models.ProtoPipelineNormalized}},
			},
		}
		_, shadowReason, _ := summarizeQuarantineReasonForState(st, nil, active, nil, shadowOnlyPool)
		if !strings.HasPrefix(shadowReason, "genuinely-missing") {
			t.Fatalf("expected genuinely-missing when only shadow candidate exists, got %q", shadowReason)
		}
	})

	t.Run("scoped_collision_guard_unlocks_cross_closure_no_pkg_fix_a", func(t *testing.T) {
		inputs := []PoolFileInput{
			{
				ProtoFileID:        1,
				GitRepoID:          1,
				RepoName:           "mms-svc",
				SubsystemSlug:      "intpg",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "intpg/pg/MMSService.proto",
				CleanRelPath:       "intpg/MMSService.proto",
				LogicalPath:        "intpg/MMSService.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "",
				Imports:            []string{"mc/mms/MMSServiceMsg.proto"},
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "MMSService"}},
				Content: `syntax = "proto2";
import "mc/mms/MMSServiceMsg.proto";
service MMSService { rpc Init(IsQuickInitReq) returns (IsQuickInitReq); }
`,
			},
			{
				ProtoFileID:        2,
				GitRepoID:          2,
				RepoName:           "mms-msg",
				SubsystemSlug:      "intpg",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "intpg/pg/MMSServiceMsg.proto",
				CleanRelPath:       "intpg/MMSServiceMsg.proto",
				LogicalPath:        "intpg/MMSServiceMsg.proto",
				HasExplicitMapping: true,
				PackageName:        "",
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "IsQuickInitReq"}},
				Content: `syntax = "proto2";
message IsQuickInitReq { optional int32 id = 1; }
`,
			},
			// Unrelated no-package closure also defines IsQuickInitReq -> must NOT block MMSService -> intpg/MMSServiceMsg.proto!
			{
				ProtoFileID:        3,
				GitRepoID:          3,
				RepoName:           "mms-dump-a",
				SubsystemSlug:      "intpg",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "intpg/pg/MMSMsgA.proto",
				CleanRelPath:       "intpg/MMSMsgA.proto",
				LogicalPath:        "intpg/MMSMsgA.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "",
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "IsQuickInitReq"}, {Kind: "SERVICE", FullName: "DumpSvc"}},
				Content: `syntax = "proto2";
message IsQuickInitReq { optional int32 id = 1; }
service DumpSvc { rpc Ping(IsQuickInitReq) returns (IsQuickInitReq); }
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
		if out.Report.Stats.CompileErrorCount != 0 || out.Report.Stats.QuarantinedCount != 0 {
			t.Fatalf("expected 0 errors and 0 quarantined with scoped collision guard, got stats=%+v quarantined=%+v", out.Report.Stats, out.Report.Quarantined)
		}
		var sawFixA bool
		for _, af := range out.Report.AutoFixes {
			if af.FixKind == "fix(a)" && af.OldImport == "mc/mms/MMSServiceMsg.proto" && af.NewImport == "intpg/MMSServiceMsg.proto" {
				sawFixA = true
			}
		}
		if !sawFixA {
			t.Fatalf("expected fix(a) rewrite for MMSServiceMsg.proto, got %+v", out.Report.AutoFixes)
		}
	})
}

func TestPoolR7R8_UnusedMissingImportStrip_AndVariantSwapGuard(t *testing.T) {
	ctx := context.Background()
	boolPtr := func(v bool) *bool { return &v }

	t.Run("strips_unused_missing_import_only_preserves_used_and_public", func(t *testing.T) {
		inputs := []PoolFileInput{
			// Unused missing import -> stripped cleanly
			{
				ProtoFileID:        1,
				GitRepoID:          1,
				RepoName:           "unused-repo",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "app/pg/UnusedImpSvc.proto",
				CleanRelPath:       "app/UnusedImpSvc.proto",
				LogicalPath:        "app/UnusedImpSvc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "app.u",
				Imports:            []string{"lsfacility/lscmsf/ConstConfigMsg.proto"},
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "app.u.UnusedImpSvc"}},
				Content: `syntax = "proto2";
package app.u;
import "lsfacility/lscmsf/ConstConfigMsg.proto";
message LocalReq { optional int32 a = 1; }
service UnusedImpSvc { rpc Ping(LocalReq) returns (LocalReq); }
`,
			},
			// Used missing import -> MUST NOT be stripped
			{
				ProtoFileID:        2,
				GitRepoID:          2,
				RepoName:           "used-repo",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "app/pg/UsedImpSvc.proto",
				CleanRelPath:       "app/UsedImpSvc.proto",
				LogicalPath:        "app/UsedImpSvc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "app.used",
				Imports:            []string{"lsfacility/lscmsf/ConstConfigMsg.proto"},
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "app.used.UsedImpSvc"}},
				Content: `syntax = "proto2";
package app.used;
import "lsfacility/lscmsf/ConstConfigMsg.proto";
message NeedReq { optional ConstCfg cfg = 1; }
service UsedImpSvc { rpc Ping(NeedReq) returns (NeedReq); }
`,
			},
			// import public missing -> MUST NOT be stripped
			{
				ProtoFileID:        3,
				GitRepoID:          3,
				RepoName:           "pub-repo",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "app/pg/PubImpSvc.proto",
				CleanRelPath:       "app/PubImpSvc.proto",
				LogicalPath:        "app/PubImpSvc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "app.pub",
				Imports:            []string{"lsfacility/lscmsf/ConstConfigMsg.proto"},
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "app.pub.PubImpSvc"}},
				Content: `syntax = "proto2";
package app.pub;
import public "lsfacility/lscmsf/ConstConfigMsg.proto";
message PubReq { optional int32 a = 1; }
service PubImpSvc { rpc Ping(PubReq) returns (PubReq); }
`,
			},
		}

		out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
			ClosureOnly:             true,
			StripPGSegment:          true,
			EnableR7AutoFix:         true,
			MaxR7Rounds:             5,
			EnableR8Quarantine:      true,
			MaxR8Rounds:             10,
			EnableUnusedImportStrip: boolPtr(true),
		})
		if err != nil {
			t.Fatal(err)
		}
		byID := make(map[uint64]*PoolFileState, len(out.Files))
		for _, f := range out.Files {
			byID[f.ProtoFileID] = f
		}
		if byID[1].PipelineStatus != models.ProtoPipelineNormalized {
			t.Fatalf("expected UnusedImpSvc normalized after unused_import_strip, got %s (%s)", byID[1].PipelineStatus, byID[1].StatusReason)
		}
		if byID[2].PipelineStatus != models.ProtoPipelineQuarantined {
			t.Fatalf("expected UsedImpSvc quarantined (must not strip used import), got %s", byID[2].PipelineStatus)
		}
		if byID[3].PipelineStatus != models.ProtoPipelineQuarantined {
			t.Fatalf("expected PubImpSvc quarantined (must not strip import public), got %s", byID[3].PipelineStatus)
		}
	})

	t.Run("variant_swap_refuses_broken_candidate", func(t *testing.T) {
		inputs := []PoolFileInput{
			{
				ProtoFileID:        10,
				GitRepoID:          1,
				RepoName:           "a-winner",
				Category:           models.ProtoCategoryBaseLib,
				RepoFilePath:       "app/pg/Shared.proto",
				CleanRelPath:       "app/Shared.proto",
				LogicalPath:        "app/Shared.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "app.v1",
				Imports:            []string{"missing/Dep.proto"},
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "app.v1.Svc"}},
				Content: `syntax = "proto2";
package app.v1;
import "missing/Dep.proto";
message Req { optional MissingT x = 1; }
service Svc { rpc Call(Req) returns (Req); }
`,
			},
			{
				ProtoFileID:        11,
				GitRepoID:          2,
				RepoName:           "z-broken-alt",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "app/pg/Shared.proto",
				CleanRelPath:       "app/Shared.proto",
				LogicalPath:        "app/Shared.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "app.v1",
				Content: `syntax = "proto2";
package app.v1;
message Broken { invalid_field = ; }
`,
			},
		}

		out, err := ReconcilePoolInMemory(ctx, inputs, PoolReconcileOptions{
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        3,
			EnableR8Quarantine: true,
			MaxR8Rounds:        5,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, af := range out.Report.AutoFixes {
			if af.FixKind == "variant_swap" && af.NewImport == "z-broken-alt" {
				t.Fatalf("variant_swap must refuse syntax-broken candidate z-broken-alt, got %+v", af)
			}
		}
	})
}

func TestPoolR7_PackageVisibilityAndWKTPriorityHardening(t *testing.T) {
	ctx := context.Background()

	t.Run("fix_b_rejects_cross_package_unqualified_symbol_and_allows_same_or_ancestor_pkg", func(t *testing.T) {
		inputs := []PoolFileInput{
			{
				ProtoFileID:        1,
				GitRepoID:          1,
				RepoName:           "pomipdc",
				SubsystemSlug:      "pomipdc",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "po/moe/include/MOESvc.proto",
				CleanRelPath:       "po/moe/include/MOESvc.proto",
				LogicalPath:        "po/moe/include/MOESvc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "MOE",
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "MOE.MOESvc"}},
				Content: `syntax = "proto2";
package MOE;
message Req { optional int32 id = 1; }
service MOESvc {
  rpc Init(Req) returns (Empty);
}
`,
			},
			{
				ProtoFileID:        2,
				GitRepoID:          2,
				RepoName:           "comf-hpmc",
				SubsystemSlug:      "comf-hpmc",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "hpmc/src/script/proto2doc-linux/empty.proto",
				CleanRelPath:       "comf-hpmc/hpmc/src/script/proto2doc-linux/empty.proto",
				LogicalPath:        "comf-hpmc/hpmc/src/script/proto2doc-linux/empty.proto",
				HasExplicitMapping: true,
				PackageName:        "hpmc",
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "hpmc.Empty"}},
				Content: `syntax = "proto2";
package hpmc;
message Empty {}
`,
			},
			{
				ProtoFileID:        3,
				GitRepoID:          2,
				RepoName:           "comf-hpmc",
				SubsystemSlug:      "comf-hpmc",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "hpmc/src/HpmcSvc.proto",
				CleanRelPath:       "comf-hpmc/hpmc/src/HpmcSvc.proto",
				LogicalPath:        "comf-hpmc/hpmc/src/HpmcSvc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "hpmc",
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "hpmc.HpmcSvc"}},
				Content: `syntax = "proto2";
package hpmc;
message HpmcReq { optional int32 id = 1; }
service HpmcSvc {
  rpc Ping(HpmcReq) returns (Empty);
}
`,
			},
			{
				ProtoFileID:        4,
				GitRepoID:          3,
				RepoName:           "demo-app",
				SubsystemSlug:      "demo",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "demo/sub/ChildSvc.proto",
				CleanRelPath:       "demo/sub/ChildSvc.proto",
				LogicalPath:        "demo/sub/ChildSvc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "a.b",
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "a.b.ChildSvc"}},
				Content: `syntax = "proto2";
package a.b;
message ChildReq { optional int32 id = 1; }
service ChildSvc {
  rpc Get(ChildReq) returns (SharedMsg);
}
`,
			},
			{
				ProtoFileID:        5,
				GitRepoID:          3,
				RepoName:           "demo-app",
				SubsystemSlug:      "demo",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "demo/root/SharedMsg.proto",
				CleanRelPath:       "demo/root/SharedMsg.proto",
				LogicalPath:        "demo/root/SharedMsg.proto",
				HasExplicitMapping: true,
				PackageName:        "a",
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "a.SharedMsg"}},
				Content: `syntax = "proto2";
package a;
message SharedMsg { optional int32 code = 1; }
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
			t.Fatal(err)
		}
		byID := make(map[uint64]*PoolFileState, len(out.Files))
		for _, f := range out.Files {
			byID[f.ProtoFileID] = f
		}
		if byID[1].PipelineStatus != models.ProtoPipelineQuarantined {
			t.Fatalf("expected MOESvc quarantined (cannot resolve MOE.Empty from hpmc.Empty), got %s", byID[1].PipelineStatus)
		}
		if strings.Contains(byID[1].Content, "comf-hpmc") {
			t.Fatalf("fix(b) must NOT inject cross-package comf-hpmc/.../empty.proto into package MOE, got:\n%s", byID[1].Content)
		}
		if byID[3].PipelineStatus != models.ProtoPipelineNormalized {
			t.Fatalf("expected HpmcSvc normalized via same-package fix(b), got %s (%s)", byID[3].PipelineStatus, byID[3].StatusReason)
		}
		if byID[4].PipelineStatus != models.ProtoPipelineNormalized {
			t.Fatalf("expected ChildSvc (package a.b) normalized via ancestor package a.SharedMsg, got %s (%s)", byID[4].PipelineStatus, byID[4].StatusReason)
		}
	})

	t.Run("fix_a_prefers_wkt_over_cross_subsystem_pool_file_and_dedups", func(t *testing.T) {
		inputs := []PoolFileInput{
			{
				ProtoFileID:        10,
				GitRepoID:          1,
				RepoName:           "pomipdc",
				SubsystemSlug:      "pomipdc",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "po/moe/include/MOEGhostSvc.proto",
				CleanRelPath:       "po/moe/include/MOEGhostSvc.proto",
				LogicalPath:        "po/moe/include/MOEGhostSvc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "MOE",
				Imports:            []string{"po/moe/include/empty.proto", "google/protobuf/empty.proto"},
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "MOE.MOEGhostSvc"}},
				Content: `syntax = "proto2";
package MOE;
import "google/protobuf/empty.proto";
import "po/moe/include/empty.proto";
message Req { optional int32 id = 1; }
service MOEGhostSvc {
  rpc Ping(Req) returns (google.protobuf.Empty);
}
`,
			},
			{
				ProtoFileID:        11,
				GitRepoID:          2,
				RepoName:           "comf-hpmc",
				SubsystemSlug:      "comf-hpmc",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "hpmc/src/script/proto2doc-linux/empty.proto",
				CleanRelPath:       "comf-hpmc/hpmc/src/script/proto2doc-linux/empty.proto",
				LogicalPath:        "comf-hpmc/hpmc/src/script/proto2doc-linux/empty.proto",
				HasExplicitMapping: true,
				PackageName:        "hpmc",
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "hpmc.Empty"}},
				Content: `syntax = "proto2";
package hpmc;
message Empty {}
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
			t.Fatal(err)
		}
		if out.Report.Stats.CompileErrorCount != 0 || out.Report.Stats.QuarantinedCount != 0 {
			t.Fatalf("expected 0 errors and 0 quarantined, got stats=%+v quarantined=%+v", out.Report.Stats, out.Report.Quarantined)
		}
		var svc *PoolFileState
		for _, f := range out.Files {
			if f.ProtoFileID == 10 {
				svc = f
				break
			}
		}
		if svc == nil {
			t.Fatalf("missing MOEGhostSvc")
		}
		if strings.Contains(svc.Content, "comf-hpmc") {
			t.Fatalf("fix(a) must NOT rewire ghost empty.proto to cross-subsystem comf-hpmc/.../empty.proto, got:\n%s", svc.Content)
		}
		if len(svc.Imports) != 1 || svc.Imports[0] != "google/protobuf/empty.proto" {
			t.Fatalf("expected deduplicated google/protobuf/empty.proto import, got %v\ncontent:\n%s", svc.Imports, svc.Content)
		}
	})

	t.Run("fix_a_preserves_same_subsystem_non_wkt_file_over_wkt", func(t *testing.T) {
		inputs := []PoolFileInput{
			{
				ProtoFileID:        20,
				GitRepoID:          1,
				RepoName:           "foo-repo",
				SubsystemSlug:      "foo",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "foo/svc/BizSvc.proto",
				CleanRelPath:       "foo/svc/BizSvc.proto",
				LogicalPath:        "foo/svc/BizSvc.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   true,
				PackageName:        "foo.svc",
				Imports:            []string{"foo/old/type.proto"},
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "SERVICE", FullName: "foo.svc.BizSvc"}},
				Content: `syntax = "proto2";
package foo.svc;
import "foo/old/type.proto";
message BizReq { optional foo.common.LocalType item = 1; }
service BizSvc {
  rpc Call(BizReq) returns (BizReq);
}
`,
			},
			{
				ProtoFileID:        21,
				GitRepoID:          1,
				RepoName:           "foo-repo",
				SubsystemSlug:      "foo",
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "foo/common/type.proto",
				CleanRelPath:       "foo/common/type.proto",
				LogicalPath:        "foo/common/type.proto",
				HasExplicitMapping: true,
				PackageName:        "foo.common",
				Symbols:            []normalize.ParsedProtoSymbol{{Kind: "MESSAGE", FullName: "foo.common.LocalType"}},
				Content: `syntax = "proto2";
package foo.common;
message LocalType { optional string name = 1; }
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
			t.Fatal(err)
		}
		if out.Report.Stats.CompileErrorCount != 0 || out.Report.Stats.QuarantinedCount != 0 {
			t.Fatalf("expected 0 errors and 0 quarantined, got stats=%+v quarantined=%+v", out.Report.Stats, out.Report.Quarantined)
		}
		var svc *PoolFileState
		for _, f := range out.Files {
			if f.ProtoFileID == 20 {
				svc = f
				break
			}
		}
		if svc == nil || len(svc.Imports) != 1 || svc.Imports[0] != "foo/common/type.proto" {
			t.Fatalf("expected same-subsystem type.proto preserved over WKT, got %v", svc)
		}
	})
}
