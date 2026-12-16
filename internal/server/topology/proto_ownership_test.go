package topology

import (
	"context"
	"strings"
	"testing"

	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestMatchGlobPattern_ADR38(t *testing.T) {
	cases := []struct {
		pattern string
		path    string
		want    bool
	}{
		{"**/extpg/**", "a/b/extpg/common.proto", true},
		{"**/extpg/**", "extpg/common.proto", true},
		{"**/extpg/**", "a/b/myextpg/common.proto", false},
		{"**/include/**", "services/order/include/base.proto", true},
		{"services/*/pg/*.proto", "services/order/pg/a.proto", true},
		{"services/*/pg/*.proto", "services/order/sub/pg/a.proto", false},
		{"legacy/old_v?.proto", "legacy/old_v1.proto", true},
		{"legacy/old_v?.proto", "legacy/old_v12.proto", false},
	}
	for _, tc := range cases {
		if got := MatchGlobPattern(tc.pattern, tc.path); got != tc.want {
			t.Errorf("MatchGlobPattern(%q, %q) = %v, want %v", tc.pattern, tc.path, got, tc.want)
		}
	}
}

func TestReconcileProtoFileOwnership_NineStates_AntiSwallow_ManualLock_AndIdempotency(t *testing.T) {
	db := testutil.SetupContractDB(t)
	ctx := context.Background()

	prod := models.PlatformArchElement{Identifier: "ADR38_PROD", NameCn: "ADR38产品", NameEn: "ADR38_PROD", Type: models.ArchElemTypeProduct}
	mustCreate(t, db, &prod)
	sub1 := seedTestSubsystem(t, db, prod.ID, "SUB_ORDER", "订单子系统", nil, nil)
	sub2 := seedTestSubsystem(t, db, prod.ID, "SUB_PAY", "支付子系统", nil, nil)

	// 仓库平台 ID
	repoMonoID := uint(7101)
	repoRootSingleID := uint(7102)
	repoSubOnlyID := uint(7103)
	repoNoSubID := uint(7104)

	// 1. Monorepo (repoMonoID) 挂有：带子目录模块 + 1 个空 subdirectory 模块（必须禁止吞噬） + 2 个同子目录歧义模块 + 1 个 CONTRACT_LIB 模块
	modOrder := models.PlatformArchElement{
		Identifier: "MOD_ORDER", NameCn: "订单模块", NameEn: "MOD_ORDER",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub1.ID),
		RepoID: &repoMonoID, Subdirectory: "services/order",
	}
	modEmptyInMono := models.PlatformArchElement{
		Identifier: "MOD_MONO_EMPTY", NameCn: "空目录占位", NameEn: "MOD_MONO_EMPTY",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub1.ID),
		RepoID: &repoMonoID, Subdirectory: "",
	}
	modAmbA := models.PlatformArchElement{
		Identifier: "MOD_AMB_A", NameCn: "歧义模块A", NameEn: "MOD_AMB_A",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub1.ID),
		RepoID: &repoMonoID, Subdirectory: "services/shared_biz",
	}
	modAmbB := models.PlatformArchElement{
		Identifier: "MOD_AMB_B", NameCn: "歧义模块B", NameEn: "MOD_AMB_B",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub1.ID),
		RepoID: &repoMonoID, Subdirectory: "services/shared_biz",
	}
	modContractLib := models.PlatformArchElement{
		Identifier: "MOD_CONTRACT_LIB", NameCn: "接口契约库", NameEn: "MOD_CONTRACT_LIB",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub1.ID),
		RepoID: &repoMonoID, Subdirectory: "contracts/api",
	}
	// 2. 单模块仓 (repoRootSingleID) 仅 1 个空 subdirectory 模块
	modSingleRoot := models.PlatformArchElement{
		Identifier: "MOD_SINGLE_ROOT", NameCn: "单模块根仓", NameEn: "MOD_SINGLE_ROOT",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub2.ID),
		RepoID: &repoRootSingleID, Subdirectory: "",
	}
	mustCreate(t, db, &modOrder)
	mustCreate(t, db, &modEmptyInMono)
	mustCreate(t, db, &modAmbA)
	mustCreate(t, db, &modAmbB)
	mustCreate(t, db, &modContractLib)
	mustCreate(t, db, &modSingleRoot)

	// 标定 CONTRACT_LIB 属性
	mustCreate(t, db, &models.ArchProfile{
		ProductID:     prod.ID,
		ArchElementID: modContractLib.ID,
		ElementType:   models.ArchElemTypeModule,
		ModuleKind:    models.ModuleKindContractLib,
		Status:        models.ArchProfileStatusActive,
	})

	sub1IDCopy := sub1.ID
	sub2IDCopy := sub2.ID
	pidCopy := prod.ID
	verPool := testutil.EnsureDefaultVersion(t, db, pidCopy)

	repoMono := models.GitRepo{
		ProductID: &pidCopy, VersionID: verPool.ID, SubsystemElementID: &sub1IDCopy,
		Name: "mono-repo", Provider: models.GitProviderGitLab,
		RepoURL: "https://git.example.com/mono.git", PlatformRepoID: uint64(repoMonoID),
		SourceMode: models.GitSourceModePlatformShared, SyncEnabled: true,
	}
	repoRootSingle := models.GitRepo{
		ProductID: &pidCopy, VersionID: verPool.ID, SubsystemElementID: &sub2IDCopy,
		Name: "single-root-repo", Provider: models.GitProviderGitLab,
		RepoURL: "https://git.example.com/single-root.git", PlatformRepoID: uint64(repoRootSingleID),
		SourceMode: models.GitSourceModePlatformShared, SyncEnabled: true,
	}
	repoSubOnly := models.GitRepo{
		ProductID: &pidCopy, VersionID: verPool.ID, SubsystemElementID: &sub2IDCopy,
		Name: "sub-only-repo", Provider: models.GitProviderGitLab,
		RepoURL: "https://git.example.com/sub-only.git", PlatformRepoID: uint64(repoSubOnlyID),
		SourceMode: models.GitSourceModePlatformShared, SyncEnabled: true,
	}
	repoNoSub := models.GitRepo{
		ProductID: &pidCopy, VersionID: verPool.ID, SubsystemElementID: nil,
		Name: "no-sub-repo", Provider: models.GitProviderGitLab,
		RepoURL: "https://git.example.com/no-sub.git", PlatformRepoID: uint64(repoNoSubID),
		SourceMode: models.GitSourceModePlatformShared, SyncEnabled: true,
	}
	mustCreate(t, db, &repoMono)
	mustCreate(t, db, &repoRootSingle)
	mustCreate(t, db, &repoSubOnly)
	mustCreate(t, db, &repoNoSub)

	mkBundle := func(r models.GitRepo, target string) models.GitProtoBundle {
		b := models.GitProtoBundle{
			ProductID: prod.ID, VersionID: verPool.ID, GitRepoID: r.ID,
			BundleName: "default", TargetSchemaName: target,
		}
		mustCreate(t, db, &b)
		return b
	}
	bMono := mkBundle(repoMono, "mono-bundle")
	bRoot := mkBundle(repoRootSingle, "root-bundle")
	bSubOnly := mkBundle(repoSubOnly, "sub-only-bundle")
	bNoSub := mkBundle(repoNoSub, "no-sub-bundle")

	mkFile := func(r models.GitRepo, b models.GitProtoBundle, fp, repoFP, sha string, extCopy bool, manual bool, manualMod *uint) models.ProtoFile {
		pf := models.ProtoFile{
			GitRepoID: r.ID, BundleID: b.ID, TargetSchemaName: b.TargetSchemaName,
			FilePath: fp, RepoFilePath: repoFP, CleanRelPath: fp, ContentSHA256: sha,
			IsExternalCopy: extCopy, OwnerManualOverride: manual, OwnerElementID: manualMod,
			SymbolsJSON: datatypes.JSON([]byte(`["pkg.Svc"]`)),
		}
		mustCreate(t, db, &pf)
		return pf
	}

	// 覆盖各类状态
	pfExact := mkFile(repoMono, bMono, "order/v1/order.proto", "services/order/pg/v1/order.proto", "sha-exact", false, false, nil)
	pfContractLib := mkFile(repoMono, bMono, "contracts/api/pay.proto", "contracts/api/pg/pay.proto", "sha-clib", false, false, nil)
	pfAmb := mkFile(repoMono, bMono, "shared_biz/v1/amb.proto", "services/shared_biz/amb.proto", "sha-amb", false, false, nil)
	// Monorepo 中不命中任何非空 subdir 的文件（存在空 subdir 模块也不许吞噬！）
	pfMonoNoSubdir := mkFile(repoMono, bMono, "misc/unmapped.proto", "misc/unmapped.proto", "sha-misc", false, false, nil)
	// extpg 即使 is_external_copy=true 也必须先命中 EXEMPT_SHARED_BASE
	pfExemptEvenCopy := mkFile(repoMono, bMono, "common/extpg/base.proto", "services/order/extpg/base.proto", "sha-extpg", true, false, nil)
	// 未豁免的外部副本 -> EXTERNAL_COPY + 重复供给侦测
	pfWinnerShared := mkFile(repoMono, bMono, "dup/shared_api.proto", "services/order/dup/shared_api.proto", "sha-dup-1", false, false, nil)
	pfLoserCopy := mkFile(repoSubOnly, bSubOnly, "dup/shared_api.proto", "proto/dup/shared_api.proto", "sha-dup-2", true, false, nil)
	// 单模块仓根兜底 -> MATCHED_REPO_ROOT
	pfRepoRoot := mkFile(repoRootSingle, bRoot, "root/svc.proto", "proto/svc.proto", "sha-root", false, false, nil)
	// 无模块但有子系统 -> MATCHED_SUBSYSTEM_FALLBACK (NO_REPO_MODULE)
	pfSubFallback := mkFile(repoSubOnly, bSubOnly, "subonly/a.proto", "proto/subonly/a.proto", "sha-subfb", false, false, nil)
	// 无模块无子系统 -> UNMATCHED_NO_REPO_MODULE
	pfNoRepoMod := mkFile(repoNoSub, bNoSub, "nosub/b.proto", "proto/nosub/b.proto", "sha-nosub", false, false, nil)
	// 人工锁定免疫覆盖
	manualModID := modOrder.ID
	pfManual := models.ProtoFile{
		GitRepoID: repoNoSub.ID, BundleID: bNoSub.ID, TargetSchemaName: bNoSub.TargetSchemaName,
		FilePath: "manual/locked.proto", RepoFilePath: "manual/locked.proto", CleanRelPath: "manual/locked.proto", ContentSHA256: "sha-manual",
		OwnerManualOverride: true, OwnerElementID: &manualModID, OwnerMatchStatus: models.OwnerMatchStatusMatchedExact,
		SymbolsJSON: datatypes.JSON([]byte(`["pkg.Svc"]`)),
	}
	mustCreate(t, db, &pfManual)

	res, err := ReconcileProtoFileOwnership(ctx, db, ReconcileOwnershipOptions{ProductID: prod.ID})
	if err != nil {
		t.Fatalf("ReconcileProtoFileOwnership failed: %v", err)
	}
	if res.StatusCounts[models.OwnerMatchStatusPending] != 0 {
		t.Fatalf("expected 0 PENDING after reconcile, got %d", res.StatusCounts[models.OwnerMatchStatusPending])
	}

	reload := func(id uint64) models.ProtoFile {
		var f models.ProtoFile
		if err := db.First(&f, id).Error; err != nil {
			t.Fatalf("reload %d: %v", id, err)
		}
		return f
	}

	if got := reload(pfExact.ID); got.OwnerMatchStatus != models.OwnerMatchStatusMatchedExact || got.OwnerElementID == nil || *got.OwnerElementID != modOrder.ID || got.OwnerSubsystemElementID == nil || *got.OwnerSubsystemElementID != sub1.ID {
		t.Fatalf("pfExact mismatch: %+v", got)
	}
	if got := reload(pfContractLib.ID); got.OwnerMatchStatus != models.OwnerMatchStatusMatchedExact || got.OwnerElementID == nil || *got.OwnerElementID != modContractLib.ID {
		t.Fatalf("CONTRACT_LIB must be allowed in design-time ownership: %+v", got)
	}
	if got := reload(pfAmb.ID); got.OwnerMatchStatus != models.OwnerMatchStatusAmbiguous || got.OwnerElementID != nil || !strings.Contains(string(got.OwnerCandidatesJSON), "MOD_AMB_A") || !strings.Contains(string(got.OwnerCandidatesJSON), "MOD_AMB_B") {
		t.Fatalf("pfAmb mismatch: %+v, candidates=%s", got, string(got.OwnerCandidatesJSON))
	}
	if got := reload(pfMonoNoSubdir.ID); got.OwnerMatchStatus != models.OwnerMatchStatusMatchedSubsystemFallback || got.OwnerElementID != nil || got.OwnerGapReason != models.OwnerGapReasonNoSubdir || got.OwnerSubsystemElementID == nil || *got.OwnerSubsystemElementID != sub1.ID {
		t.Fatalf("Monorepo empty-subdir anti-swallow failed: %+v", got)
	}
	if got := reload(pfExemptEvenCopy.ID); got.OwnerMatchStatus != models.OwnerMatchStatusExemptSharedBase || got.OwnerElementID != nil || got.OwnerSubsystemElementID != nil {
		t.Fatalf("EXEMPT_SHARED_BASE must precede EXTERNAL_COPY: %+v", got)
	}
	if got := reload(pfWinnerShared.ID); got.OwnerMatchStatus != models.OwnerMatchStatusMatchedExact {
		t.Fatalf("pfWinnerShared mismatch: %+v", got)
	}
	if got := reload(pfLoserCopy.ID); got.OwnerMatchStatus != models.OwnerMatchStatusExternalCopy || got.OwnerElementID != nil || got.OwnerSubsystemElementID == nil || *got.OwnerSubsystemElementID != sub2.ID {
		t.Fatalf("pfLoserCopy mismatch: %+v", got)
	}
	if got := reload(pfRepoRoot.ID); got.OwnerMatchStatus != models.OwnerMatchStatusMatchedRepoRoot || got.OwnerElementID == nil || *got.OwnerElementID != modSingleRoot.ID {
		t.Fatalf("pfRepoRoot mismatch: %+v", got)
	}
	if got := reload(pfSubFallback.ID); got.OwnerMatchStatus != models.OwnerMatchStatusMatchedSubsystemFallback || got.OwnerElementID != nil || got.OwnerGapReason != models.OwnerGapReasonNoRepoModule || got.OwnerSubsystemElementID == nil || *got.OwnerSubsystemElementID != sub2.ID {
		t.Fatalf("pfSubFallback mismatch: %+v", got)
	}
	if got := reload(pfNoRepoMod.ID); got.OwnerMatchStatus != models.OwnerMatchStatusUnmatchedNoRepoModule || got.OwnerElementID != nil || got.OwnerGapReason != models.OwnerGapReasonNoRepoModule {
		t.Fatalf("pfNoRepoMod mismatch: %+v", got)
	}
	if got := reload(pfManual.ID); !got.OwnerManualOverride || got.OwnerElementID == nil || *got.OwnerElementID != modOrder.ID {
		t.Fatalf("owner_manual_override=true must never be overwritten: %+v", got)
	}

	// 验证 UNMATCHED_NO_SUBDIR（将 repoMono 的子系统清空且允许存在带子目录模块）
	if err := db.Model(&models.GitRepo{}).Where("id = ?", repoMono.ID).Update("subsystem_element_id", nil).Error; err != nil {
		t.Fatalf("clear subsystem failed: %v", err)
	}
	if _, err := ReconcileProtoFileOwnership(ctx, db, ReconcileOwnershipOptions{ProductID: prod.ID}); err != nil {
		t.Fatalf("re-reconcile failed: %v", err)
	}
	if got := reload(pfMonoNoSubdir.ID); got.OwnerMatchStatus != models.OwnerMatchStatusUnmatchedNoSubdir || got.OwnerGapReason != models.OwnerGapReasonNoSubdir {
		t.Fatalf("expected UNMATCHED_NO_SUBDIR when subsystem is nil, got %+v", got)
	}
	// 恢复 sub1 以便后续测试
	_ = db.Model(&models.GitRepo{}).Where("id = ?", repoMono.ID).Update("subsystem_element_id", sub1.ID).Error
	_, _ = ReconcileProtoFileOwnership(ctx, db, ReconcileOwnershipOptions{ProductID: prod.ID})

	// 人工裁决 AMBIGUOUS 与 reset_auto
	modAmbAID := modAmbA.ID
	if _, err := OverrideProtoFileOwnership(ctx, db, OverrideOwnershipInput{
		ProtoFileID: pfAmb.ID, ProductID: prod.ID, OwnerElementID: &modAmbAID, OperatorID: 1,
	}); err != nil {
		t.Fatalf("OverrideProtoFileOwnership failed: %v", err)
	}
	if got := reload(pfAmb.ID); !got.OwnerManualOverride || got.OwnerMatchStatus != models.OwnerMatchStatusMatchedExact || got.OwnerElementID == nil || *got.OwnerElementID != modAmbA.ID {
		t.Fatalf("override failed: %+v", got)
	}
	if _, err := OverrideProtoFileOwnership(ctx, db, OverrideOwnershipInput{
		ProtoFileID: pfAmb.ID, ProductID: prod.ID, ResetAuto: true, OperatorID: 1,
	}); err != nil {
		t.Fatalf("OverrideProtoFileOwnership reset_auto failed: %v", err)
	}
	if got := reload(pfAmb.ID); got.OwnerManualOverride || got.OwnerMatchStatus != models.OwnerMatchStatusAmbiguous {
		t.Fatalf("expected reset_auto to restore AMBIGUOUS, got %+v", got)
	}

	// 缺口报表与 CSV
	gapsResp, err := BuildProtoOwnershipGaps(ctx, db, ProtoOwnershipGapsQuery{ProductID: prod.ID})
	if err != nil {
		t.Fatalf("BuildProtoOwnershipGaps failed: %v", err)
	}
	if gapsResp.Summary.TotalGapFiles < 3 || gapsResp.Summary.AmbiguousFiles != 1 {
		t.Fatalf("unexpected gaps summary: %+v", gapsResp.Summary)
	}
	csvBytes, err := FormatProtoOwnershipGapsCSV(gapsResp)
	if err != nil || !strings.Contains(string(csvBytes), "NO_REPO_MODULE") || !strings.Contains(string(csvBytes), "NO_SUBDIR") {
		t.Fatalf("unexpected CSV output (err=%v):\n%s", err, string(csvBytes))
	}

	// 重复供给侦测（区分内容分叉，且过滤 EXEMPT_SHARED_BASE）
	dupResp, err := ListDuplicateSupplies(ctx, db, DuplicateSupplyQuery{ProductID: prod.ID})
	if err != nil {
		t.Fatalf("ListDuplicateSupplies failed: %v", err)
	}
	if dupResp.Total != 1 || dupResp.Items[0].LogicalPath != "dup/shared_api.proto" || dupResp.Items[0].ContentIdentical {
		t.Fatalf("unexpected duplicate supplies: %+v", dupResp)
	}

	// 验证 ArchElementSyncReconciler 检测到 subdirectory 变更自动触发归属重算
	reconciler := NewArchElementSyncReconciler(db, nil)
	if _, err := reconciler.ReconcileProduct(ctx, prod.ID); err != nil {
		t.Fatalf("first ReconcileProduct failed: %v", err)
	}
	// 将 modOrder.Subdirectory 改为覆盖 misc/
	if err := db.Model(&models.PlatformArchElement{}).Where("id = ?", modEmptyInMono.ID).Update("subdirectory", "misc").Error; err != nil {
		t.Fatalf("update subdirectory failed: %v", err)
	}
	if _, err := reconciler.ReconcileProduct(ctx, prod.ID); err != nil {
		t.Fatalf("second ReconcileProduct failed: %v", err)
	}
	if got := reload(pfMonoNoSubdir.ID); got.OwnerMatchStatus != models.OwnerMatchStatusMatchedExact || got.OwnerElementID == nil || *got.OwnerElementID != modEmptyInMono.ID {
		t.Fatalf("expected ArchElementSyncReconciler to trigger ownership recompute on subdir change, got %+v", got)
	}
}
