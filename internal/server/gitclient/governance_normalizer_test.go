package gitclient

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"code-contract/internal/testutil"
	"code-contract/models"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestRuleBasedNormalizer_All5Rules_Overrides_LineMap_AndIdempotency(t *testing.T) {
	ctx := context.Background()
	defCfg := DefaultGovernanceConfig()
	defCfg.Global.ImportRewrites = map[string]string{
		"legacy/common_types.proto": "common/v1/types.proto",
	}
	defCfg.Global.RegexRewrites = []RegexRewriteRule{
		{
			ID:          "strip-custom-opt",
			Pattern:     `^\s*option\s+\(dophi_legacy\)\s*=.*;\s*$`,
			Replacement: "",
		},
	}

	repo := models.GitRepo{
		ID:             101,
		Name:           "legacy-order-repo",
		PlatformRepoID: 1001,
		SourceMode:     models.GitSourceModePlatformShared,
		RepoNormalizeConfigJSON: datatypes.JSON([]byte(`{
			"regex_rewrites": [
				{"id": "fix-deprecated-opt", "pattern": "\\[deprecated_dophi=true\\]", "replacement": "[deprecated = true]"}
			],
			"import_rewrites": {
				"order_local.proto": "order/v1/local.proto"
			},
			"exempt_files": ["pg/exempt/raw_legacy.proto"],
			"quarantined_files": ["pg/broken/quarantine_me.proto"]
		}`)),
	}

	norm := NewRuleBasedNormalizer(&defCfg)
	if norm.Version() != "rule-normalizer/v2" {
		t.Fatalf("unexpected normalizer version: %s", norm.Version())
	}

	rawProto := "\xEF\xBB\xBF#include \"dophi_macros.h\"\r\n" +
		"DOPHI_DECLARE_MESSAGE(CreateOrderReq)\r\n" +
		"// 保留业务注释\r\n" +
		"package acme-order/v1;\r\n" +
		"import \"legacy\\common_types.proto\";\r\n" +
		"import \"./order_local.proto\";\r\n" +
		"option (dophi_legacy) = \"ignore\";\r\n" +
		"message CreateOrderReq {\r\n" +
		"  string id = 1 [deprecated_dophi=true];\r\n" +
		"}\r\n"

	auxA := BuildEffectiveRepoAuxJSON(repo, &defCfg)
	out, err := norm.Normalize(ctx, NormalizeInput{
		Repo: repo,
		Files: map[string][]byte{
			"pg/order/create.proto":         []byte(rawProto),
			"pg/exempt/raw_legacy.proto":    []byte("syntax = \"proto3\";\r\npackage raw.v1;\r\nmessage Raw { string x = 1; }\r\n"),
			"pg/broken/quarantine_me.proto": []byte("syntax = \"proto3\";\npackage bad.v1;\nmessage B { string x = 1; }\n"),
		},
		AuxConfigJSON: auxA,
	})
	if err != nil {
		t.Fatalf("Normalize failed: %v", err)
	}

	fClean := out.Files["pg/order/create.proto"]
	cleanStr := string(fClean.CleanContent)
	if strings.HasPrefix(cleanStr, "\xEF\xBB\xBF") || strings.Contains(cleanStr, "\r") {
		t.Fatalf("NORM-001 failed: BOM or CR still present: %q", cleanStr)
	}
	if !strings.Contains(cleanStr, `syntax = "proto3";`) {
		t.Fatalf("NORM-002 failed: missing syntax header: %s", cleanStr)
	}
	if !strings.Contains(cleanStr, `package acme_order.v1;`) {
		t.Fatalf("NORM-003 failed: package not normalized: %s", cleanStr)
	}
	if strings.Contains(cleanStr, "#include") || strings.Contains(cleanStr, "DOPHI_DECLARE_MESSAGE") || strings.Contains(cleanStr, "dophi_legacy") {
		t.Fatalf("NORM-004/regex failed: nonstandard directive leaked: %s", cleanStr)
	}
	if !strings.Contains(cleanStr, "// 保留业务注释") {
		t.Fatalf("comment must be preserved: %s", cleanStr)
	}
	if !strings.Contains(cleanStr, `import "common/v1/types.proto";`) || !strings.Contains(cleanStr, `import "order/v1/local.proto";`) {
		t.Fatalf("NORM-005 failed: imports not rewritten: %s", cleanStr)
	}
	if !strings.Contains(cleanStr, "[deprecated = true]") {
		t.Fatalf("Layer 2 repo regex_rewrite not applied: %s", cleanStr)
	}
	if fClean.LinePreserving || len(fClean.LineMap) == 0 {
		t.Fatalf("expected non-line-preserving output with populated LineMap, got preserving=%v map=%v", fClean.LinePreserving, fClean.LineMap)
	}
	// Verify syntax-only parse succeeds after normalization!
	gate := ParseProtoSyntaxOnly("pg/order/create.proto", fClean.CleanContent)
	if !gate.Passed {
		t.Fatalf("expected ParseProtoSyntaxOnly to pass after normalization, got: %s\nclean:\n%s", gate.ErrorSummary, cleanStr)
	}

	// Idempotency check
	out2, err2 := norm.Normalize(ctx, NormalizeInput{
		Repo:          repo,
		Files:         map[string][]byte{"pg/order/create.proto": fClean.CleanContent},
		AuxConfigJSON: auxA,
	})
	if err2 != nil {
		t.Fatalf("2nd Normalize failed: %v", err2)
	}
	if string(out2.Files["pg/order/create.proto"].CleanContent) != cleanStr {
		t.Fatalf("Normalizer not idempotent:\nfirst:\n%s\nsecond:\n%s", cleanStr, string(out2.Files["pg/order/create.proto"].CleanContent))
	}

	// Exempt file stays untouched (keeps \r\n)
	exRes := out.Files["pg/exempt/raw_legacy.proto"]
	if !strings.Contains(string(exRes.CleanContent), "\r\n") {
		t.Fatalf("exempt file must stay untouched")
	}

	// Quarantined file emits ERROR diagnostic FILE_QUARANTINED
	qRes := out.Files["pg/broken/quarantine_me.proto"]
	foundQ := false
	for _, d := range qRes.Diagnostics {
		if d.Severity == "ERROR" && d.RuleID == "FILE_QUARANTINED" {
			foundQ = true
		}
	}
	if !foundQ {
		t.Fatalf("expected FILE_QUARANTINED ERROR diagnostic, got %+v", qRes.Diagnostics)
	}

	// EffectiveNormalizerVersion must change when config changes
	defCfg2 := defCfg
	defCfg2.Global.DefaultSyntax = "proto2"
	ver1 := EffectiveNormalizerVersion(norm, BuildEffectiveRepoAuxJSON(repo, &defCfg))
	ver2 := EffectiveNormalizerVersion(norm, BuildEffectiveRepoAuxJSON(repo, &defCfg2))
	if ver1 == ver2 || !strings.HasPrefix(ver1, "rule-normalizer/v2+") {
		t.Fatalf("expected distinct version keys prefixed with rule-normalizer/v2+, got %s vs %s", ver1, ver2)
	}
}

func TestSchemeAExportRelocation_IntraRepoPathMapping_AndCollisions(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()
	tree, verPool := testutil.SeedDefaultPool(t, db, "GOV_NORM")
	pid := tree.Product.ID

	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		stripJSON, _ := json.Marshal([]string{"pg/server/"})
		repoA := models.GitRepo{
			ProductID:             &pid,
			Name:                  "repo-a",
			Provider:              models.GitProviderGeneric,
			RepoURL:               "http://mock/repo-a.git",
			DefaultBranch:         "main",
			AuthType:              models.GitAuthNone,
			PlatformRepoID:        201,
			SourceMode:            models.GitSourceModePlatformShared,
			SyncStrategy:          models.GitSyncStrategyFetchAndRead,
			SubsystemSlug:         "legacy-sub",
			ExportTargetSubsystem: "trade",
			ExportTargetRepoDir:   "order-service",
			StripPrefixesJSON:     datatypes.JSON(stripJSON),
			SyncEnabled:           true,
		}
		repoB := models.GitRepo{
			ProductID:      &pid,
			Name:           "repo-b",
			Provider:       models.GitProviderGeneric,
			RepoURL:        "http://mock/repo-b.git",
			DefaultBranch:  "main",
			AuthType:       models.GitAuthNone,
			PlatformRepoID: 202,
			SourceMode:     models.GitSourceModePlatformShared,
			SyncStrategy:   models.GitSyncStrategyFetchAndRead,
			SubsystemSlug:  "fin-sub",
			SyncEnabled:    true,
		}
		if err := tx.Create(&repoA).Error; err != nil {
			t.Fatalf("create repoA: %v", err)
		}
		if err := tx.Create(&repoB).Error; err != nil {
			t.Fatalf("create repoB: %v", err)
		}
		testutil.BindGovernanceRepo(t, tx, repoA, tree.Subsystem.ID)
		testutil.BindGovernanceRepo(t, tx, repoB, tree.Module.ID)

		// Global 409 collision check if repoB also tries to export to trade/order-service
		cols, cErr := CheckGlobalExportTargetCollisions(ctx, tx, map[uint64]*RepoGovernanceSpec{
			repoB.ID: {
				ExportTargetSubsystem: "trade",
				ExportTargetRepoDir:   "order-service",
			},
		}, pid)
		if !errors.Is(cErr, ErrExportTargetConflict) || len(cols) != 1 {
			t.Fatalf("expected ErrExportTargetConflict with 1 collision, got err=%v cols=%+v", cErr, cols)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool: %v", err)
	}

	// Intra-repo collision check when two files map onto same target
	_, iCols, iErr := MapAndValidateIntraRepoPaths(
		[]string{"pg/a/common.proto", "pg/b/common.proto"},
		[]string{"pg/a/", "pg/b/"},
		nil,
	)
	if !errors.Is(iErr, ErrIntraRepoPathConflict) || len(iCols) != 1 || iCols[0].MappedPath != "common.proto" {
		t.Fatalf("expected ErrIntraRepoPathConflict on common.proto, got err=%v cols=%+v", iErr, iCols)
	}
}

func TestRuleNormalizer_DedupDuplicateImportsAndPreserveLineMap(t *testing.T) {
	ctx := context.Background()
	cfg := DefaultGovernanceConfig()
	norm := NewRuleBasedNormalizer(&cfg)
	repo := models.GitRepo{ID: 109, Name: "dup-imp-repo", PlatformRepoID: 1090, SourceMode: models.GitSourceModePlatformShared}

	raw := `syntax = "proto2";
package dcsap;
import "sw/pg/BasicTypeMsg.proto";
import "sw/BasicTypeMsg.proto";
import "sw/BasicTypeMsg.proto";
message PingReq {
  optional int32 id = 1;
}
`
	out, err := norm.Normalize(ctx, NormalizeInput{
		Repo: repo,
		Files: map[string][]byte{
			"pg/DCSAPServiceT.proto": []byte(raw),
		},
		AuxConfigJSON: BuildEffectiveRepoAuxJSON(repo, &cfg),
	})
	if err != nil {
		t.Fatalf("Normalize failed: %v", err)
	}
	res := out.Files["pg/DCSAPServiceT.proto"]
	clean := string(res.CleanContent)
	gate := ParseProtoSyntaxOnly(res.CleanRelPath, res.CleanContent)
	if !gate.Passed {
		t.Fatalf("expected ParseProtoSyntaxOnly to pass after duplicate import dedup, got %s\nclean:\n%s", gate.ErrorSummary, clean)
	}
	if len(gate.Imports) != 1 || gate.Imports[0] != "sw/BasicTypeMsg.proto" {
		t.Fatalf("expected 1 deduplicated import [sw/BasicTypeMsg.proto], got %v\nclean:\n%s", gate.Imports, clean)
	}
	if strings.Count(clean, "// dedup") != 2 {
		t.Fatalf("expected 2 commented duplicate import lines with // dedup, got:\n%s", clean)
	}
	if !res.LinePreserving {
		t.Fatalf("expected LinePreserving=true after commenting duplicate imports in-place, got false (lineMap=%v)", res.LineMap)
	}
}

func TestGovernanceConfig_OwnershipAttributionValidation(t *testing.T) {
	cfg := DefaultGovernanceConfig()
	eff := cfg.Global.EffectiveOwnershipAttribution()
	if len(eff.ExemptGlobs) != 4 {
		t.Fatalf("expected 4 default exempt_globs, got %v", eff.ExemptGlobs)
	}
	if !eff.EffectiveAllowRepoRootFallback() || !eff.EffectiveAutoClaimOnEnroll() || !eff.EffectiveAutoBindProcessHighConf() || eff.EffectiveAutoSynthesizeSingleModuleDep() {
		t.Fatalf("unexpected default ownership_attribution flags: %+v", eff)
	}

	if err := ValidateGovernanceConfig(&cfg); err != nil {
		t.Fatalf("expected DefaultGovernanceConfig to validate, got %v", err)
	}

	for _, badGlob := range []string{"/extpg/**", "../secret/**", `foo\bar/**`, ""} {
		bad := DefaultGovernanceConfig()
		bad.Global.OwnershipAttribution = &models.OwnershipAttributionConfig{
			ExemptGlobs: []string{badGlob},
		}
		if err := ValidateGovernanceConfig(&bad); err == nil {
			t.Fatalf("expected ValidateGovernanceConfig to reject unsafe exempt_glob %q", badGlob)
		}
	}
}
