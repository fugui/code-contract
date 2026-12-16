package remediation

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/internal/testutil"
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
	// 1. uService DSL：整文件静默跳过（无 L1、无 NORM-006、无 NORM-007、无 L3_SYNTAX_PRECHECK_FAILED）
	uSvcRaw := "\xEF\xBB\xBFpackage foo;\nuService DemoSvc {\n  interface Ping(Req) return (Rsp);\n}\n"
	evUSvc := EvaluateFileWave1(102, "pg/demo.proto", []byte(uSvcRaw), true, "", parseRepoNormalizeFilter(nil))
	if len(evUSvc.Items) != 0 || len(evUSvc.ManualFindings) != 0 {
		t.Fatalf("uService 文件应静默跳过，实得 items=%+v manual=%+v", evUSvc.Items, evUSvc.ManualFindings)
	}
	// 若 uService 文件在流水线发生真实 R8 编译隔离，仅保留 R8_QUARANTINE，且内容为简体中文
	evUSvcQ := EvaluateFileWave1(102, "pg/demo_q.proto", []byte(uSvcRaw), true, "genuinely-missing", parseRepoNormalizeFilter(nil))
	if len(evUSvcQ.Items) != 0 || len(evUSvcQ.ManualFindings) != 1 || evUSvcQ.ManualFindings[0].RuleID != "R8_QUARANTINE" {
		t.Fatalf("带 R8 隔离的 uService 文件仅应保留 R8_QUARANTINE，实得 items=%+v manual=%+v", evUSvcQ.Items, evUSvcQ.ManualFindings)
	}
	if strings.Contains(evUSvcQ.ManualFindings[0].Message, "genuinely-missing") || !strings.Contains(evUSvcQ.ManualFindings[0].Message, "依赖文件缺失") || evUSvcQ.ManualFindings[0].Suggestion == "" {
		t.Fatalf("R8_QUARANTINE 应输出简体中文描述与处置建议，实得: %+v", evUSvcQ.ManualFindings[0])
	}

	// 2. 含 #include / DOPHI 宏文件：整文件静默跳过（无 L1、无 NORM-004、无 L3_SYNTAX_PRECHECK_FAILED）
	macroRaw := "\xEF\xBB\xBFsyntax = \"proto2\";\r\n#include \"foo.h\"\r\nDOPHI_DECLARE_MESSAGE(LegacyMsg);\r\n"
	evMacro := EvaluateFileWave1(103, "pg/macro.proto", []byte(macroRaw), false, "", parseRepoNormalizeFilter(nil))
	if len(evMacro.Items) != 0 || len(evMacro.ManualFindings) != 0 {
		t.Fatalf("含预处理指令/DOPHI 宏文件应静默跳过，实得 items=%+v manual=%+v", evMacro.Items, evMacro.ManualFindings)
	}

	// 3. 位于 pg/ 目录下标准 proto：不产生 NORM-007_PG_FLATTEN，L1 卫生正常生效
	pgNormalRaw := "\xEF\xBB\xBFsyntax = \"proto2\";\npackage trade.pg;\nmessage Ok { optional int32 id = 1; }\n"
	evPG := EvaluateFileWave1(104, "pg/normal.proto", []byte(pgNormalRaw), false, "", parseRepoNormalizeFilter(nil))
	if len(evPG.Items) != 1 || evPG.Items[0].RuleID != RuleIDStripUTF8BOM {
		t.Fatalf("pg/ 下标准 proto 应正常产出 L1，实得 %+v", evPG.Items)
	}
	if len(evPG.ManualFindings) != 0 {
		t.Fatalf("pg/ 下标准 proto 不得产生 NORM-007_PG_FLATTEN，实得 %+v", evPG.ManualFindings)
	}

	// 4. 非宏普通 proto 含非法/冲突 package 与 R8 隔离，且有无法自动修复的语法错误：
	//    严禁被 REM-L1-007 改写，撤销 L1 并产出 NORM-003_INVALID_PACKAGE / NORM-003_PACKAGE_CONFLICT / R8_QUARANTINE / L3_SYNTAX_PRECHECK_FAILED
	badPkgRaw := "\xEF\xBB\xBFsyntax = \"proto2\";\npackage a-b/c;\npackage other.pkg;\nmessage M { optional int32 x = 1; }\n"
	evPkg := EvaluateFileWave1(105, "bad.proto", []byte(badPkgRaw), false, "shadow-symbol-collision", parseRepoNormalizeFilter(nil))
	if len(evPkg.Items) != 0 {
		t.Fatalf("含非法/冲突 package 且语法预检失败时不得产出 L1 自动修正，实得 %+v", evPkg.Items)
	}
	var gotInvalidPkg, gotConflict, gotR8, gotSyntaxErr bool
	for _, mf := range evPkg.ManualFindings {
		switch mf.RuleID {
		case "NORM-003_INVALID_PACKAGE":
			gotInvalidPkg = true
			if strings.Contains(mf.Message, "C++ namespace") || mf.Suggestion == "" {
				t.Fatalf("NORM-003_INVALID_PACKAGE 应使用简体中文与明确建议: %+v", mf)
			}
		case "NORM-003_PACKAGE_CONFLICT":
			gotConflict = true
			if mf.Suggestion == "" {
				t.Fatalf("NORM-003_PACKAGE_CONFLICT 应包含处置建议: %+v", mf)
			}
		case "R8_QUARANTINE":
			gotR8 = true
			if strings.Contains(mf.Message, "shadow-symbol-collision") || !strings.Contains(mf.Message, "影子副本符号冲突") || mf.Suggestion == "" {
				t.Fatalf("R8_QUARANTINE 应使用简体中文描述与建议: %+v", mf)
			}
		case "L3_SYNTAX_PRECHECK_FAILED":
			gotSyntaxErr = true
			if strings.Contains(mf.Message, "syntax error") || !strings.Contains(mf.Message, "第") || mf.Suggestion == "" {
				t.Fatalf("L3_SYNTAX_PRECHECK_FAILED 应输出简体中文语法错误与建议: %+v", mf)
			}
		case "NORM-004_DIRECTIVE_MACRO", "NORM-006_USERVICE_DSL", "NORM-007_PG_FLATTEN":
			t.Fatalf("已取消/静默规则不应出现在 manual_findings: %+v", mf)
		}
	}
	if !gotInvalidPkg || !gotConflict || !gotR8 || !gotSyntaxErr {
		t.Fatalf("manual_findings 覆盖不全: invalidPkg=%v conflict=%v r8=%v syntaxErr=%v (%+v)",
			gotInvalidPkg, gotConflict, gotR8, gotSyntaxErr, evPkg.ManualFindings)
	}
}

func TestLocalizeManualFindingsZH_LegacyEnglishRecords(t *testing.T) {
	orig := []ManualFindingDTO{
		{
			FindingID: "manf_1",
			RuleID:    "R8_QUARANTINE",
			RiskLevel: models.RemediationRiskL3ManualOnly,
			FilePath:  "pg/a.proto",
			Message:   "cascade-victim (dep: app/Root.proto, root_reason: genuinely-missing (file does not exist in any repo): sw/Missing.proto)",
		},
		{
			FindingID: "manf_2",
			RuleID:    "R8_QUARANTINE",
			RiskLevel: models.RemediationRiskL3ManualOnly,
			FilePath:  "pg/b.proto",
			Message:   "PARSE_FAILED: L3:10 syntax error: unexpected ';', expecting '}'",
		},
		{
			FindingID: "manf_3",
			RuleID:    "L3_SYNTAX_PRECHECK_FAILED",
			RiskLevel: models.RemediationRiskL3ManualOnly,
			FilePath:  "pg/c.proto",
			Message:   "文件包含无法通过自动卫生修复解决的语法或非标扩展错误（L10:1 syntax error: unexpected EOF），已转为人工处理",
		},
		{
			FindingID: "manf_4",
			RuleID:    "NORM-003_INVALID_PACKAGE",
			RiskLevel: models.RemediationRiskL2BuildImpact,
			FilePath:  "pg/d.proto",
			Message:   "package 标识符含非法字符（如 - 或 /），修改会影响 C++ namespace 与协议全名，请业务评估重构（Wave 3）",
		},
	}

	got := LocalizeManualFindingsZH(orig)
	if len(got) != len(orig) {
		t.Fatalf("返回切片长度异常: %d", len(got))
	}
	// 不得原地篡改输入切片
	if !strings.Contains(orig[0].Message, "cascade-victim") {
		t.Fatalf("LocalizeManualFindingsZH 不应原地修改原切片")
	}
	if !strings.Contains(got[0].Message, "受上游依赖连带隔离") || !strings.Contains(got[0].Message, "依赖文件缺失") || got[0].Suggestion == "" {
		t.Fatalf("历史 cascade-victim 翻译失败: %+v", got[0])
	}
	if !strings.Contains(got[1].Message, "语法解析失败：第 3 行第 10 列：语法错误") || got[1].Suggestion == "" {
		t.Fatalf("历史 PARSE_FAILED 翻译失败: %+v", got[1])
	}
	if !strings.Contains(got[2].Message, "单文件语法预检未通过（第 10 行第 1 列：语法错误：文件意外结束（EOF））") || got[2].Suggestion == "" {
		t.Fatalf("历史 L3_SYNTAX_PRECHECK_FAILED 翻译失败: %+v", got[2])
	}
	if strings.Contains(got[3].Message, "C++ namespace") || strings.Contains(got[3].Message, "Wave 3") || got[3].Suggestion == "" {
		t.Fatalf("历史 NORM-003_INVALID_PACKAGE 规范化失败: %+v", got[3])
	}
}

func TestGeneratorConfirmAndPartialReplayChecksumDeterminism(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, err := models.SeedTestProductTree(db, "GEN_PROD", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree 失败: %v", err)
	}
	pid := tree.Product.ID
	verPool := testutil.EnsureDefaultVersion(t, db, pid)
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
		VersionID:          verPool.ID,
		SubsystemElementID: &subID,
		PlatformRepoID:     2001,
		SubsystemSlug:      "trade-sub",
		Name:               "order-svc",
		RepoURL:            "https://git.example.internal/trade/order-svc.git",
		DefaultBranch:      "main",
		LastSyncCommit:     "1111111111111111111111111111111111111111",
		SyncEnabled:        true,
	}
	testutil.BindGovernanceRepo(t, db, repoAssigned, tree.Subsystem.ID)
	if err := db.Create(&repoAssigned).Error; err != nil {
		t.Fatalf("创建 repoAssigned 失败: %v", err)
	}
	bundle := models.GitProtoBundle{
		ProductID:        pid,
		VersionID:        verPool.ID,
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
		VersionID:      verPool.ID,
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
	if len(genRes.Plans) != 1 || len(genRes.SkippedUnassignedRepoIDs) != 0 {
		t.Fatalf("UNASSIGNED 过滤或计划生成异常: plans=%d skipped=%v", len(genRes.Plans), genRes.SkippedUnassignedRepoIDs)
	}
	if genRes.TotalCandidateRepos != 1 || genRes.CreatedCount != 1 || genRes.ReusedCount != 0 || genRes.SkippedNoProtoCount != 0 || genRes.SkippedCleanCount != 0 {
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
		ProductID: pid, VersionID: confirmedPlan.VersionID, PlanID: "remp_l2_guard", GitRepoID: repoAssigned.ID, PlatformRepoID: repoAssigned.PlatformRepoID,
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
	if regenRes.TotalCandidateRepos != 1 || regenRes.CreatedCount != 1 || regenRes.ReusedCount != 0 || regenRes.SkippedNoProtoCount != 0 || regenRes.SkippedCleanCount != 0 {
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

func TestFixedTagOnlyDiagnostics(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, err := models.SeedTestProductTree(db, "FIXED_TAG", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := tree.Product.ID
	repo := models.GitRepo{ProductID: &pid, PlatformRepoID: 711, Name: "tagged", DefaultBranch: "main", LastSyncCommit: "old"}
	testutil.BindGovernanceRepo(t, db, repo, tree.Subsystem.ID)
	v, err := models.ResolveProductVersion(db, pid, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	repo.VersionID = v.ID
	if err := db.Create(&repo).Error; err != nil {
		t.Fatal(err)
	}
	bundle := models.GitProtoBundle{ProductID: pid, VersionID: v.ID, GitRepoID: repo.ID, BundleName: "default", TargetSchemaName: "tagged"}
	if err := db.Create(&bundle).Error; err != nil {
		t.Fatal(err)
	}
	file := models.ProtoFile{GitRepoID: repo.ID, BundleID: bundle.ID, FilePath: "x.proto", RepoFilePath: "x.proto"}
	if err := db.Create(&file).Error; err != nil {
		t.Fatal(err)
	}
	scope, err := models.LoadProductRepositories(db, pid)
	if err != nil {
		t.Fatal(err)
	}
	groups, _, err := groupRepoFiles(db, repo, scope[711], true)
	if err != nil || len(groups) != 1 {
		t.Fatal(groups, err)
	}
	plan := models.RemediationPlan{ProductID: pid, VersionID: v.ID, GitRepoID: repo.ID, PlatformRepoID: 711, TargetBranch: "main", BaseCommitSHA: "old", ResponsibilityElementID: groups[0].elementID, ResponsibilityFingerprint: groups[0].fingerprint}
	if err := db.Create(&models.VersionRepoOverride{ProductID: pid, VersionID: v.ID, PlatformRepoID: 711, Enabled: true, RefType: "TAG", BranchOrTag: "main"}).Error; err != nil {
		t.Fatal(err)
	}
	groups, gaps, err := groupRepoFiles(db, repo, scope[711], true)
	if err != nil || len(groups) != 0 || len(gaps) != 1 || !strings.Contains(gaps[0].Reason, "Tag") {
		t.Fatal(groups, gaps, err)
	}
	if err := ValidatePlanScope(context.Background(), db, plan, false); err == nil {
		t.Fatal("改为 Tag 后不得复用分支审批")
	}
}
