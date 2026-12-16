package remediation

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"

	"gorm.io/datatypes"
)

func TestProtoSpecBridge_Wave1ManualFindings_Exemptions_AndAutoVerify(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, err := models.SeedTestProductTree(db, "SPEC_PROD", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree 失败: %v", err)
	}
	pid := tree.Product.ID
	verPool := testutil.EnsureDefaultVersion(t, db, pid)
	subID := tree.Subsystem.ID

	// 为白名单规则 FIELD_CASE_INSENSITIVE_UNIQUE 写入 hsi/ 路径级豁免，验证规则级豁免在桥接中同样生效
	if err := db.Model(&models.CheckRule{}).
		Where("rule_code = ?", "FIELD_CASE_INSENSITIVE_UNIQUE").
		Update("exemption_rule", datatypes.JSON([]byte(`{"exclude_paths":["hsi/"]}`))).Error; err != nil {
		t.Fatalf("更新 FIELD_CASE_INSENSITIVE_UNIQUE 豁免配置失败: %v", err)
	}

	tmpDir := t.TempDir()
	cfg := config.AppConfig
	cfg.Storage.ProtosDir = tmpDir
	protosDir := resolveProductProtosDir(&cfg, pid)

	// Repo 1: 混合 L1 卫生问题 + 忽略大小写重名(白名单 L2) + 非白名单风格问题(应忽略) + hsi/ 豁免 + uService/宏静默跳过
	repo1 := models.GitRepo{
		ProductID:          &pid,
		VersionID:          verPool.ID,
		SubsystemElementID: &subID,
		PlatformRepoID:     4001,
		SubsystemSlug:      "motion-sub",
		Name:               "motion-svc",
		RepoURL:            "https://git.example.internal/po/motion-svc.git",
		DefaultBranch:      "main",
		LastSyncCommit:     "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		SyncEnabled:        true,
	}
	testutil.BindGovernanceRepo(t, db, repo1, tree.Subsystem.ID)
	if err := db.Create(&repo1).Error; err != nil {
		t.Fatalf("创建 repo1 失败: %v", err)
	}
	bundle1 := models.GitProtoBundle{
		ProductID:        pid,
		VersionID:        verPool.ID,
		GitRepoID:        repo1.ID,
		BundleName:       "default",
		TargetSchemaName: "motion-svc",
	}
	if err := db.Create(&bundle1).Error; err != nil {
		t.Fatalf("创建 bundle1 失败: %v", err)
	}

	fileContents := map[string]struct {
		content   string
		uService  bool
		writeDisk bool
	}{
		// 位于 pg/ 下、含 BOM + CRLF + 非白名单违规(.v1/snake_case/缺注释) + 忽略大小写重名字段
		// 仅应产出 L1 与 SPEC-FIELD_CASE_INSENSITIVE_UNIQUE，不产出 NORM-007_PG_FLATTEN 或非白名单 SPEC-*
		"pg/bad_order.proto": {
			content:   "\xEF\xBB\xBFsyntax = \"proto3\";\r\npackage po.motion.v1;\r\nmessage OrderInfo {\r\n  int64 systemState = 1;\r\n  int64 systemstate = 2;\r\n  int64 order_id = 3;\r\n}\r\n",
			writeDisk: true,
		},
		// 含非白名单规则（*Msg.proto 定义 Service 与 Req 后缀消息、缺注释），方案 A 下不应产出待办
		"DataMsg.proto": {
			content:   "syntax = \"proto3\";\npackage po.motion.data;\nmessage QueryReq {\n  int64 axisId = 1;\n}\nservice DataService {\n  rpc Query(QueryReq) returns (QueryReq);\n}\n",
			writeDisk: true,
		},
		// HSI 目录豁免 FIELD_CASE_INSENSITIVE_UNIQUE
		"hsi/RegMsg.proto": {
			content:   "syntax = \"proto3\";\npackage po.motion.hsi;\nmessage RegInfo {\n  int32 regAddr = 1;\n  int32 regaddr = 2;\n}\n",
			writeDisk: true,
		},
		// uService DSL 应整文件静默跳过（无 L1、无 NORM-006、无 SPEC-*）
		"LegacyUsvc.proto": {
			content:   "\xEF\xBB\xBFpackage po.motion.legacy;\nuService LegacySvc {\n  interface Ping(Req) return (Rsp);\n}\n",
			uService:  true,
			writeDisk: true,
		},
		// 含预处理指令与 DOPHI 宏应整文件静默跳过（无 L1、无 NORM-004、无 SPEC-*）
		"MacroMsg.proto": {
			content:   "\xEF\xBB\xBF#include \"common.h\"\npackage po.motion.macro;\nDOPHI_DECLARE_MESSAGE(LegacyMsg);\n",
			writeDisk: true,
		},
	}

	for fp, info := range fileContents {
		pf := models.ProtoFile{
			GitRepoID:        repo1.ID,
			BundleID:         bundle1.ID,
			TargetSchemaName: "motion-svc",
			Category:         models.ProtoCategoryBusiness,
			FilePath:         fp,
			RepoFilePath:     fp,
			IsUServiceSource: info.uService,
		}
		if err := db.Create(&pf).Error; err != nil {
			t.Fatalf("创建 ProtoFile %s 失败: %v", fp, err)
		}
		diskPath := filepath.Join(protosDir, "raw", "motion-sub", "motion-svc", filepath.FromSlash(fp))
		if err := os.MkdirAll(filepath.Dir(diskPath), 0755); err != nil {
			t.Fatalf("MkdirAll 失败: %v", err)
		}
		if err := os.WriteFile(diskPath, []byte(info.content), 0644); err != nil {
			t.Fatalf("WriteFile 失败: %v", err)
		}
	}

	// Repo 2: 零 L1 卫生问题，仅存在白名单规则 SPEC-FIELD_CASE_INSENSITIVE_UNIQUE，验证仍能生成 Wave 1 整改单
	repo2 := models.GitRepo{
		ProductID:          &pid,
		VersionID:          verPool.ID,
		SubsystemElementID: &subID,
		PlatformRepoID:     4002,
		SubsystemSlug:      "motion-sub",
		Name:               "spec-only-svc",
		RepoURL:            "https://git.example.internal/po/spec-only-svc.git",
		DefaultBranch:      "main",
		LastSyncCommit:     "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		SyncEnabled:        true,
	}
	testutil.BindGovernanceRepo(t, db, repo2, tree.Group.ID)
	if err := db.Create(&repo2).Error; err != nil {
		t.Fatalf("创建 repo2 失败: %v", err)
	}
	bundle2 := models.GitProtoBundle{
		ProductID:        pid,
		VersionID:        verPool.ID,
		GitRepoID:        repo2.ID,
		BundleName:       "default",
		TargetSchemaName: "spec-only-svc",
	}
	if err := db.Create(&bundle2).Error; err != nil {
		t.Fatalf("创建 bundle2 失败: %v", err)
	}
	if err := db.Create(&models.ProtoFile{
		GitRepoID:        repo2.ID,
		BundleID:         bundle2.ID,
		TargetSchemaName: "spec-only-svc",
		Category:         models.ProtoCategoryBusiness,
		FilePath:         "SpecOnlyMsg.proto",
		RepoFilePath:     "SpecOnlyMsg.proto",
	}).Error; err != nil {
		t.Fatalf("创建 repo2 ProtoFile 失败: %v", err)
	}
	disk2 := filepath.Join(protosDir, "raw", "motion-sub", "spec-only-svc", "SpecOnlyMsg.proto")
	_ = os.MkdirAll(filepath.Dir(disk2), 0755)
	_ = os.WriteFile(disk2, []byte("syntax = \"proto3\";\npackage po.motion.spec;\n// 消息\nmessage Foo {\n  int32 dupField = 1;\n  int32 dupfield = 2;\n}\n"), 0644)

	// Repo 3: 仅有非白名单规范问题（如 snake_case / 缺注释 / 文件命名），方案 A 下应跳过生成（SkippedCleanCount++）
	repo3 := models.GitRepo{
		ProductID:          &pid,
		VersionID:          verPool.ID,
		SubsystemElementID: &subID,
		PlatformRepoID:     4003,
		SubsystemSlug:      "motion-sub",
		Name:               "noise-free-svc",
		RepoURL:            "https://git.example.internal/po/noise-free-svc.git",
		DefaultBranch:      "main",
		LastSyncCommit:     "dddddddddddddddddddddddddddddddddddddddd",
		SyncEnabled:        true,
	}
	testutil.BindGovernanceRepo(t, db, repo3, tree.Module.ID)
	if err := db.Create(&repo3).Error; err != nil {
		t.Fatalf("创建 repo3 失败: %v", err)
	}
	bundle3 := models.GitProtoBundle{
		ProductID:        pid,
		VersionID:        verPool.ID,
		GitRepoID:        repo3.ID,
		BundleName:       "default",
		TargetSchemaName: "noise-free-svc",
	}
	if err := db.Create(&bundle3).Error; err != nil {
		t.Fatalf("创建 bundle3 失败: %v", err)
	}
	if err := db.Create(&models.ProtoFile{
		GitRepoID:        repo3.ID,
		BundleID:         bundle3.ID,
		TargetSchemaName: "noise-free-svc",
		Category:         models.ProtoCategoryBusiness,
		FilePath:         "pg/noise_only.proto",
		RepoFilePath:     "pg/noise_only.proto",
	}).Error; err != nil {
		t.Fatalf("创建 repo3 ProtoFile 失败: %v", err)
	}
	disk3 := filepath.Join(protosDir, "raw", "motion-sub", "noise-free-svc", "pg", "noise_only.proto")
	_ = os.MkdirAll(filepath.Dir(disk3), 0755)
	_ = os.WriteFile(disk3, []byte("syntax = \"proto3\";\npackage legacy.v1;\nmessage bar_msg {\n  int32 snake_field = 1;\n}\n"), 0644)

	genRes, err := GeneratePlans(context.Background(), db, GenerateRequest{
		ProductID:   pid,
		Wave:        models.RemediationWave1,
		GeneratedBy: "admin",
		Config:      &cfg,
	})
	if err != nil {
		t.Fatalf("GeneratePlans 失败: %v", err)
	}
	if len(genRes.Plans) != 2 || genRes.SkippedCleanCount != 1 {
		t.Fatalf("预期生成 2 份整改单且跳过 1 个仅非白名单问题仓库，实得 plans=%d skippedClean=%d", len(genRes.Plans), genRes.SkippedCleanCount)
	}

	var plan1, plan2 models.RemediationPlan
	for _, p := range genRes.Plans {
		if p.GitRepoID == repo1.ID {
			plan1 = p
		} else if p.GitRepoID == repo2.ID {
			plan2 = p
		}
	}
	if plan2.ID == 0 || plan2.L1Count != 0 || plan2.L2Count != 1 || plan2.ManualOnlyCount != 1 {
		t.Fatalf("仅白名单硬伤仓库应生成 0 L1 + 1 L2 待办，实得: %+v", plan2)
	}

	_, dto1, err := BuildPlanV1FromDB(context.Background(), db, pid, plan1.PlanID)
	if err != nil {
		t.Fatalf("BuildPlanV1FromDB 失败: %v", err)
	}

	if len(dto1.ManualFindings) != 1 {
		t.Fatalf("方案 A 下 repo1 仅应有 1 条白名单待办（pg/bad_order.proto 重名字段），实得 %d 条: %+v", len(dto1.ManualFindings), dto1.ManualFindings)
	}
	dupFinding := dto1.ManualFindings[0]
	if dupFinding.RuleID != "SPEC-FIELD_CASE_INSENSITIVE_UNIQUE" ||
		dupFinding.FilePath != "pg/bad_order.proto" ||
		dupFinding.RiskLevel != models.RemediationRiskL2BuildImpact ||
		dupFinding.Source != ManualFindingSourceProtoSpec ||
		dupFinding.Line <= 0 ||
		dupFinding.ImpactNote == "" {
		t.Fatalf("SPEC-FIELD_CASE_INSENSITIVE_UNIQUE 待办元数据异常: %+v", dupFinding)
	}

	// 验证 Markdown 导出包含行号、符号路径与影响提示
	md := ExportPlanMarkdown(*dto1)
	if !strings.Contains(md, "pg/bad_order.proto:") || !strings.Contains(md, "影响提示") || !strings.Contains(md, "SPEC-FIELD_CASE_INSENSITIVE_UNIQUE") {
		t.Fatalf("Markdown 导出缺少期望明细: %s", md)
	}

	// 批准并冻结 plan1 的 L1 项，模拟主干合入修复了 pg/bad_order.proto 的重名字段后触发自动核销
	var decInputs []DecisionInput
	for _, it := range dto1.Items {
		decInputs = append(decInputs, DecisionInput{ItemID: it.ItemID, Decision: models.RemediationDecisionApproved})
	}
	if _, err := UpdateDecisions(context.Background(), db, pid, plan1.PlanID, "owner1", false, decInputs); err != nil {
		t.Fatalf("UpdateDecisions 失败: %v", err)
	}
	if _, _, err := ConfirmPlan(context.Background(), db, &cfg, pid, plan1.PlanID, "owner1", 10); err != nil {
		t.Fatalf("ConfirmPlan 失败: %v", err)
	}

	headRaw := map[string][]byte{
		"pg/bad_order.proto": []byte("syntax = \"proto3\";\npackage po.motion.v1;\nmessage OrderInfo {\n  int64 systemState = 1;\n  int64 nextState = 2;\n  int64 order_id = 3;\n}\n"),
		"DataMsg.proto":      []byte(fileContents["DataMsg.proto"].content),
		"hsi/RegMsg.proto":   []byte(fileContents["hsi/RegMsg.proto"].content),
		"LegacyUsvc.proto":   []byte(fileContents["LegacyUsvc.proto"].content),
		"MacroMsg.proto":     []byte(fileContents["MacroMsg.proto"].content),
	}
	if _, err := VerifyPlansForRepo(context.Background(), db, pid, repo1.ID, "cccccccccccccccccccccccccccccccccccccccc", headRaw); err != nil {
		t.Fatalf("VerifyPlansForRepo 失败: %v", err)
	}

	var reloaded models.RemediationPlan
	if err := db.Where("id = ?", plan1.ID).First(&reloaded).Error; err != nil {
		t.Fatalf("重新查询 plan1 失败: %v", err)
	}
	var verifiedManual []ManualFindingDTO
	_ = json.Unmarshal(reloaded.ManualFindingsJSON, &verifiedManual)
	if len(verifiedManual) != 1 || verifiedManual[0].VerifyStatus != models.RemediationVerifyVerified {
		t.Fatalf("合入修复重名字段后 SPEC-FIELD_CASE_INSENSITIVE_UNIQUE 应自动核销为 VERIFIED，实得: %+v", verifiedManual)
	}

	// 验证仓库级 disabled_rules 可屏蔽白名单规则 SPEC-FIELD_CASE_INSENSITIVE_UNIQUE
	if err := db.Model(&models.GitRepo{}).Where("id = ?", repo1.ID).
		Update("repo_normalize_config_json", datatypes.JSON([]byte(`{"disabled_rules":["SPEC-FIELD_CASE_INSENSITIVE_UNIQUE"]}`))).Error; err != nil {
		t.Fatalf("更新仓库豁免配置失败: %v", err)
	}
	regen, err := GeneratePlans(context.Background(), db, GenerateRequest{
		ProductID:    pid,
		GitRepoIDs:   []uint64{repo1.ID},
		Wave:         models.RemediationWave1,
		ForceRefresh: true,
		GeneratedBy:  "admin",
		Config:       &cfg,
	})
	if err != nil {
		t.Fatalf("重生成计划失败: %v", err)
	}
	var regenManual []ManualFindingDTO
	_ = json.Unmarshal(regen.Plans[0].ManualFindingsJSON, &regenManual)
	for _, mf := range regenManual {
		if mf.RuleID == "SPEC-FIELD_CASE_INSENSITIVE_UNIQUE" {
			t.Fatalf("已配置 disabled_rules 屏蔽 SPEC-FIELD_CASE_INSENSITIVE_UNIQUE，不应再产出: %+v", mf)
		}
	}
}
