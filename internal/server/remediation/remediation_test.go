package remediation

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestRulesL1_AllSevenRulesAndGuardrails(t *testing.T) {
	// 1. 组合触发 L1 全部 7 条规则的真实 proto 文件（BOM + CRLF + 缺 syntax + 单引号无分号 + 反斜杠 + 重复 import + 重复 package）
	raw := "\xEF\xBB\xBF" +
		"// header comment\r\n" +
		"package trade.order.v1;\r\n" +
		"package trade.order.v1;\r\n" +
		"import 'common\\base.proto'\r\n" +
		"import \"common/base.proto\";\r\n" +
		"import public \"common/base.proto\";\r\n" +
		"import \"./sub/item.proto\";\r\n" +
		"message Order {\r\n" +
		"  required int64 id = 1;\r\n" +
		"}\r\n"

	ev := EvaluateFileWave1(101, "order/v1/order.proto", []byte(raw), false, "", parseRepoNormalizeFilter(nil))
	if len(ev.Items) != 7 {
		t.Fatalf("预期触发全部 7 条 L1 规则，实际 %d 条: %+v", len(ev.Items), ev.Items)
	}

	gotRules := make(map[string]ChangeItemDTO, 7)
	for _, it := range ev.Items {
		gotRules[it.RuleID] = it
		if !it.AutoFixable || it.RiskLevel != models.RemediationRiskL1Hygiene {
			t.Fatalf("L1 条目属性异常: %+v", it)
		}
	}

	// 硬护栏校验：
	// - REM-L1-003 只能补 syntax = "proto2"; 严禁写 proto3
	if !strings.Contains(gotRules[RuleIDAddSyntaxProto2].UnifiedDiff, `+syntax = "proto2";`) ||
		strings.Contains(gotRules[RuleIDAddSyntaxProto2].UnifiedDiff, "proto3") {
		t.Fatalf("REM-L1-003 违背 proto2 硬护栏: %s", gotRules[RuleIDAddSyntaxProto2].UnifiedDiff)
	}
	// - REM-L1-004 仅改引号与补分号，绝不修改反斜杠路径本身
	if !strings.Contains(gotRules[RuleIDNormalizeImportStmt].UnifiedDiff, `+import "common\base.proto";`) {
		t.Fatalf("REM-L1-004 不得篡改引号内反斜杠路径: %s", gotRules[RuleIDNormalizeImportStmt].UnifiedDiff)
	}
	// - REM-L1-005 保留 ./ 前导，仅改 \ -> /
	if !strings.Contains(gotRules[RuleIDNormalizeImportSlash].UnifiedDiff, `+import "common/base.proto";`) {
		t.Fatalf("REM-L1-005 应将反斜杠转为 /: %s", gotRules[RuleIDNormalizeImportSlash].UnifiedDiff)
	}
	finalStr := string(ev.FinalBytes)
	if !strings.Contains(finalStr, `import "./sub/item.proto";`) {
		t.Fatalf("REM-L1-005 硬护栏被破坏：前导 ./ 不得被删除，实得:\n%s", finalStr)
	}
	// - REM-L1-006 应保留 import public，仅删除重复的普通 import
	if strings.Count(finalStr, `"common/base.proto"`) != 2 || !strings.Contains(finalStr, `import public "common/base.proto";`) {
		t.Fatalf("REM-L1-006 应区分 import public 与普通 import，实得:\n%s", finalStr)
	}
	// - REM-L1-007 保留首行 package，删除第二行完全相同的 package
	if strings.Count(finalStr, `package trade.order.v1;`) != 1 {
		t.Fatalf("REM-L1-007 应保留唯一 package，实得:\n%s", finalStr)
	}

	// 2. 独立脚本回放一致性：按 apply_order 逐条应用，结果必须与 FinalBytes 逐字节相等
	cur := []byte(raw)
	for _, it := range ev.Items {
		next, err := ApplyPlanItemPatch(cur, it)
		if err != nil {
			t.Fatalf("ApplyPlanItemPatch(%s) 失败: %v", it.RuleID, err)
		}
		cur = next
	}
	if !bytes.Equal(cur, ev.FinalBytes) {
		t.Fatalf("顺序回放与 FinalBytes 不一致:\ngot:\n%q\nwant:\n%q", string(cur), string(ev.FinalBytes))
	}
}

func TestRulesL1_Guardrails_UService_InvalidPkg_Preprocessor_AndSyntaxPrecheck(t *testing.T) {
	// 1. uService DSL：禁止触发 REM-L1-003 且在 protocompile/parser 失败后不产生 auto_fixable 项，全部入 manual_findings
	uSvcRaw := "\xEF\xBB\xBFpackage foo;\nuService DemoSvc {\n  interface Ping(Req) return (Rsp);\n}\n"
	evUSvc := EvaluateFileWave1(102, "pg/demo.proto", []byte(uSvcRaw), true, "", parseRepoNormalizeFilter(nil))
	if len(evUSvc.Items) != 0 {
		t.Fatalf("uService 文件不得输出 auto_fixable 条目，实际 %d 条", len(evUSvc.Items))
	}
	if len(evUSvc.ManualFindings) < 2 {
		t.Fatalf("uService 位于 /pg/ 应产出 L3 uService、L2 /pg/ 及语法预检失败待办，实得 %+v", evUSvc.ManualFindings)
	}
	hasUSvc, hasPG := false, false
	for _, mf := range evUSvc.ManualFindings {
		if mf.RuleID == "NORM-006_USERVICE_DSL" && mf.RiskLevel == models.RemediationRiskL3ManualOnly {
			hasUSvc = true
		}
		if mf.RuleID == "NORM-007_PG_FLATTEN" && mf.RiskLevel == models.RemediationRiskL2BuildImpact {
			hasPG = true
		}
	}
	if !hasUSvc || !hasPG {
		t.Fatalf("缺少预期的 manual_findings: %+v", evUSvc.ManualFindings)
	}

	// 2. 冲突/非法 package 严禁被 REM-L1-007 改写或删除；预处理指令入 manual_findings
	badPkgRaw := "syntax = \"proto2\";\n#include \"foo.h\"\npackage a-b/c;\npackage other.pkg;\nmessage M { optional int32 x = 1; }\n"
	evPkg := EvaluateFileWave1(103, "bad.proto", []byte(badPkgRaw), false, "shadow-symbol-collision", parseRepoNormalizeFilter(nil))
	if len(evPkg.Items) != 0 {
		t.Fatalf("含宏指令及非法/冲突 package 不得产出 L1 自动修正，实得 %+v", evPkg.Items)
	}
	var gotMacro, gotInvalidPkg, gotConflict, gotR8 bool
	for _, mf := range evPkg.ManualFindings {
		switch mf.RuleID {
		case "NORM-004_DIRECTIVE_MACRO":
			gotMacro = true
		case "NORM-003_INVALID_PACKAGE":
			gotInvalidPkg = true
		case "NORM-003_PACKAGE_CONFLICT":
			gotConflict = true
		case "R8_QUARANTINE":
			gotR8 = true
		}
	}
	if !gotMacro || !gotInvalidPkg || !gotConflict || !gotR8 {
		t.Fatalf("manual_findings 覆盖不全: macro=%v invalidPkg=%v conflict=%v r8=%v (%+v)",
			gotMacro, gotInvalidPkg, gotConflict, gotR8, evPkg.ManualFindings)
	}
}

func TestGeneratorConfirmAndPartialReplayChecksumDeterminism(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB 失败: %v", err)
	}
	tree, err := models.SeedTestProductTree(db, "GEN_PROD", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree 失败: %v", err)
	}
	pid := tree.Product.ID
	subID := tree.Subsystem.ID

	tmpDir := t.TempDir()
	cfg := config.AppConfig
	cfg.Storage.ProtosDir = tmpDir
	protosDir := resolveProductProtosDir(&cfg, pid)

	// 在分产品 raw 目录写入真实磁盘文件
	rawContent := "\xEF\xBB\xBFpackage trade.v1;\r\nimport 'common/base.proto'\r\nmessage Req { optional int32 id = 1; }\r\n"
	diskPath := filepath.Join(protosDir, "raw", "trade-sub", "order-svc", "order.proto")
	if err := os.MkdirAll(filepath.Dir(diskPath), 0755); err != nil {
		t.Fatalf("MkdirAll 失败: %v", err)
	}
	if err := os.WriteFile(diskPath, []byte(rawContent), 0644); err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}

	// 已归属仓
	repoAssigned := models.GitRepo{
		ProductID:          &pid,
		SubsystemElementID: &subID,
		PlatformRepoID:     2001,
		SubsystemSlug:      "trade-sub",
		Name:               "order-svc",
		RepoURL:            "https://git.example.internal/trade/order-svc.git",
		DefaultBranch:      "main",
		LastSyncCommit:     "1111111111111111111111111111111111111111",
		SyncEnabled:        true,
	}
	if err := db.Create(&repoAssigned).Error; err != nil {
		t.Fatalf("创建 repoAssigned 失败: %v", err)
	}
	bundle := models.GitProtoBundle{
		ProductID:        pid,
		GitRepoID:        repoAssigned.ID,
		BundleName:       "default",
		TargetSchemaName: "order-svc",
	}
	if err := db.Create(&bundle).Error; err != nil {
		t.Fatalf("创建 bundle 失败: %v", err)
	}
	pf := models.ProtoFile{
		GitRepoID:        repoAssigned.ID,
		BundleID:         bundle.ID,
		TargetSchemaName: "order-svc",
		FilePath:         "order.proto",
		RepoFilePath:     "order.proto",
	}
	if err := db.Create(&pf).Error; err != nil {
		t.Fatalf("创建 ProtoFile 失败: %v", err)
	}

	// UNASSIGNED 隔离仓（SubsystemElementID == nil）
	repoUnassigned := models.GitRepo{
		ProductID:      &pid,
		PlatformRepoID: 2002,
		Name:           "unassigned-svc",
		RepoURL:        "https://git.example.internal/trade/unassigned.git",
		DefaultBranch:  "main",
		SyncEnabled:    true,
	}
	if err := db.Create(&repoUnassigned).Error; err != nil {
		t.Fatalf("创建 repoUnassigned 失败: %v", err)
	}

	genRes, err := GeneratePlans(context.Background(), db, GenerateRequest{
		ProductID:   pid,
		Wave:        models.RemediationWave1,
		GeneratedBy: "admin",
		Config:      &cfg,
	})
	if err != nil {
		t.Fatalf("GeneratePlans 失败: %v", err)
	}
	if len(genRes.Plans) != 1 || len(genRes.SkippedUnassignedRepoIDs) != 1 || genRes.SkippedUnassignedRepoIDs[0] != repoUnassigned.ID {
		t.Fatalf("UNASSIGNED 过滤或计划生成异常: plans=%d skipped=%v", len(genRes.Plans), genRes.SkippedUnassignedRepoIDs)
	}
	if genRes.TotalCandidateRepos != 2 || genRes.CreatedCount != 1 || genRes.ReusedCount != 0 || genRes.SkippedNoProtoCount != 0 || genRes.SkippedCleanCount != 0 {
		t.Fatalf("GenerateResult 分项统计异常: %+v", genRes)
	}
	plan := genRes.Plans[0]

	var items []models.RemediationItem
	db.Where("plan_record_id = ?", plan.ID).Order("apply_order ASC").Find(&items)
	if len(items) != 4 {
		t.Fatalf("预期 4 条 L1 建议 (BOM/EOL/syntax/import)，实得 %d", len(items))
	}

	// 场景测试：部分批准 —— 故意拒绝 REM-L1-002 (CRLF) 与 REM-L1-003 (syntax)，只批准 REM-L1-001 (BOM) 与 REM-L1-004 (import 单引号+分号)
	// 同时勾选对 REM-L1-003 写入规则永久豁免
	var decInputs []DecisionInput
	for _, it := range items {
		switch it.RuleID {
		case RuleIDStripUTF8BOM, RuleIDNormalizeImportStmt:
			decInputs = append(decInputs, DecisionInput{ItemID: it.ItemID, Decision: models.RemediationDecisionApproved})
		case RuleIDNormalizeEOLLF:
			decInputs = append(decInputs, DecisionInput{ItemID: it.ItemID, Decision: models.RemediationDecisionRejected, RejectReason: "暂保留 CRLF"})
		case RuleIDAddSyntaxProto2:
			decInputs = append(decInputs, DecisionInput{ItemID: it.ItemID, Decision: models.RemediationDecisionRejected, RejectReason: "豁免 syntax 规则", AddRepoExempt: true, ExemptScope: "RULE"})
		}
	}
	if _, err := UpdateDecisions(context.Background(), db, pid, plan.PlanID, "owner1", false, decInputs); err != nil {
		t.Fatalf("UpdateDecisions 失败: %v", err)
	}

	confirmedPlan, snapshot, err := ConfirmPlan(context.Background(), db, &cfg, pid, plan.PlanID, "owner1", 10)
	if err != nil {
		t.Fatalf("ConfirmPlan 失败: %v", err)
	}
	if confirmedPlan.Status != models.RemediationStatusPartiallyApproved {
		t.Fatalf("预期 PARTIALLY_APPROVED，实得 %s", confirmedPlan.Status)
	}
	if len(snapshot.FileTargets) != 1 {
		t.Fatalf("预期 1 个 FileTarget，实得 %d", len(snapshot.FileTargets))
	}

	// 独立脚本严格按 snapshot 中的 items 应用，检验即使在保留 CRLF 且未插入 syntax 的情况下，strict diff 仍能 100% 精准命中 expected_final_blob_sha
	cur := []byte(rawContent)
	for _, dto := range snapshot.Items {
		if dto.Decision != models.RemediationDecisionApproved || !dto.AutoFixable {
			continue
		}
		next, pErr := ApplyPlanItemPatch(cur, dto)
		if pErr != nil {
			t.Fatalf("部分批准场景下 ApplyPlanItemPatch(%s) 失败: %v", dto.RuleID, pErr)
		}
		cur = next
	}
	actualFinalSHA := ComputeGitBlobSHA(cur)
	if actualFinalSHA != snapshot.FileTargets[0].ExpectedFinalBlobSHA {
		t.Fatalf("部分批准期望终态 SHA 不一致: got=%s want=%s\ncontent=%q",
			actualFinalSHA, snapshot.FileTargets[0].ExpectedFinalBlobSHA, string(cur))
	}

	// 冻结后严禁再次修改决策
	if _, err := UpdateDecisions(context.Background(), db, pid, plan.PlanID, "owner1", false, []DecisionInput{
		{ItemID: items[0].ItemID, Decision: models.RemediationDecisionDeferred},
	}); err != ErrPlanFrozen {
		t.Fatalf("预期 ErrPlanFrozen，实得 %v", err)
	}

	// 验证管理员不可越权代批 L2（构造一条 L2 测试项）
	draft2 := models.RemediationPlan{
		ProductID: pid, PlanID: "remp_l2_guard", GitRepoID: repoAssigned.ID, PlatformRepoID: repoAssigned.PlatformRepoID,
		PlanVersion: 99, Wave: models.RemediationWave2, Status: models.RemediationStatusDraft,
		GeneratedAt: time.Now().UTC(), ExpiresAt: time.Now().UTC().Add(24 * time.Hour),
		PolicyJSON: datatypes.JSON(`{}`), FileTargetsJSON: datatypes.JSON(`[]`), ManualFindingsJSON: datatypes.JSON(`[]`), PlanSnapshotJSON: datatypes.JSON(`{}`),
	}
	db.Create(&draft2)
	l2Item := models.RemediationItem{
		PlanRecordID: draft2.ID, PlanID: draft2.PlanID, ItemID: "remi_l2_1", RuleID: "REM-L2-TEST",
		RiskLevel: models.RemediationRiskL2BuildImpact, AutoFixable: true, FilePath: "a.proto",
		FileBlobSHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", ApplyOrder: 10, PatchFormat: models.RemediationPatchRuleOp,
		RuleOpJSON: datatypes.JSON(`{}`), Decision: models.RemediationDecisionPending, VerifyStatus: models.RemediationVerifyUnverified,
	}
	db.Create(&l2Item)
	if _, err := UpdateDecisions(context.Background(), db, pid, draft2.PlanID, "admin", true, []DecisionInput{
		{ItemID: l2Item.ItemID, Decision: models.RemediationDecisionApproved},
	}); err != ErrAdminCannotApproveL2 {
		t.Fatalf("预期 ErrAdminCannotApproveL2，实得 %v", err)
	}

	// 验证豁免沉淀后重生成：REM-L1-003 不再出现
	regenRes, err := GeneratePlans(context.Background(), db, GenerateRequest{
		ProductID:    pid,
		Wave:         models.RemediationWave1,
		ForceRefresh: true,
		GeneratedBy:  "admin",
		Config:       &cfg,
	})
	if err != nil {
		t.Fatalf("重新生成失败: %v", err)
	}
	if len(regenRes.Plans) != 1 {
		t.Fatalf("预期重生成 1 份计划，实得 %d", len(regenRes.Plans))
	}
	if regenRes.TotalCandidateRepos != 2 || regenRes.CreatedCount != 1 || regenRes.ReusedCount != 0 || regenRes.SkippedNoProtoCount != 0 || regenRes.SkippedCleanCount != 0 {
		t.Fatalf("重生成 GenerateResult 分项统计异常: %+v", regenRes)
	}
	var regenItems []models.RemediationItem
	db.Where("plan_record_id = ?", regenRes.Plans[0].ID).Find(&regenItems)
	for _, it := range regenItems {
		if it.RuleID == RuleIDAddSyntaxProto2 {
			t.Fatalf("已沉淀至 disabled_rules 的 %s 不应再出现在新计划中", RuleIDAddSyntaxProto2)
		}
	}
}
