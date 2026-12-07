package remediation

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/models"

	"gorm.io/datatypes"
)

func TestProtoSpecBridge_Wave1ManualFindings_Exemptions_AndAutoVerify(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB 失败: %v", err)
	}
	tree, err := models.SeedTestProductTree(db, "SPEC_PROD", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree 失败: %v", err)
	}
	pid := tree.Product.ID
	subID := tree.Subsystem.ID

	// 为 FIELD_CAMEL_CASE 写入 hsi/ 路径级规则豁免，验证规则级豁免在整改单桥接中同样生效
	if err := db.Model(&models.CheckRule{}).
		Where("rule_code = ?", "FIELD_CAMEL_CASE").
		Update("exemption_rule", datatypes.JSON([]byte(`{"exclude_paths":["hsi/"]}`))).Error; err != nil {
		t.Fatalf("更新 FIELD_CAMEL_CASE 豁免配置失败: %v", err)
	}

	tmpDir := t.TempDir()
	cfg := config.AppConfig
	cfg.Storage.ProtosDir = tmpDir
	protosDir := resolveProductProtosDir(&cfg, pid)

	// Repo 1: 混合 L1 卫生问题 + P0/P1 内部规范问题 + HSI 豁免 + uService 跳过
	repo1 := models.GitRepo{
		ProductID:          &pid,
		SubsystemElementID: &subID,
		PlatformRepoID:     4001,
		SubsystemSlug:      "motion-sub",
		Name:               "motion-svc",
		RepoURL:            "https://git.example.internal/po/motion-svc.git",
		DefaultBranch:      "main",
		LastSyncCommit:     "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		SyncEnabled:        true,
	}
	if err := db.Create(&repo1).Error; err != nil {
		t.Fatalf("创建 repo1 失败: %v", err)
	}
	bundle1 := models.GitProtoBundle{
		ProductID:        pid,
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
		// 含 BOM + CRLF + 违规包名(.v1) + 两个 snake_case 字段 + 缺失注释 + 文件名不合规
		"bad_order.proto": {
			content:   "\xEF\xBB\xBFsyntax = \"proto3\";\r\npackage po.motion.v1;\r\nmessage OrderInfo {\r\n  int64 order_id = 1;\r\n  int64 user_id = 2;\r\n}\r\n",
			writeDisk: true,
		},
		// 无 L1 卫生问题，但违反 *Msg.proto 禁定义 Service 与 Req 后缀消息
		"DataMsg.proto": {
			content:   "syntax = \"proto3\";\npackage po.motion.data;\n// 查询请求\nmessage QueryReq {\n  int64 axisId = 1;\n}\n// 数据服务\nservice DataService {\n  // 查\n  rpc Query(QueryReq) returns (QueryReq);\n}\n",
			writeDisk: true,
		},
		// HSI 目录豁免 FIELD_CAMEL_CASE
		"hsi/RegMsg.proto": {
			content:   "syntax = \"proto3\";\npackage po.motion.hsi;\n// 寄存器\nmessage RegInfo {\n  int32 REG_ADDR = 1;\n}\n",
			writeDisk: true,
		},
		// uService DSL 应仅产出 NORM-006_USERVICE_DSL，不送入静态规范 AST 桥接
		"LegacyUsvc.proto": {
			content:   "package po.motion.legacy;\nDOPHI_DECLARE_MESSAGE(LegacyMsg);\n",
			uService:  true,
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

	// Repo 2: 零 L1 卫生问题，仅存在内部规范问题，验证同样能生成 Wave 1 整改单
	repo2 := models.GitRepo{
		ProductID:          &pid,
		SubsystemElementID: &subID,
		PlatformRepoID:     4002,
		SubsystemSlug:      "motion-sub",
		Name:               "spec-only-svc",
		RepoURL:            "https://git.example.internal/po/spec-only-svc.git",
		DefaultBranch:      "main",
		LastSyncCommit:     "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		SyncEnabled:        true,
	}
	if err := db.Create(&repo2).Error; err != nil {
		t.Fatalf("创建 repo2 失败: %v", err)
	}
	bundle2 := models.GitProtoBundle{
		ProductID:        pid,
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
	_ = os.WriteFile(disk2, []byte("syntax = \"proto3\";\npackage single;\n// 消息\nmessage Foo {\n  int32 bad_field = 1;\n}\n"), 0644)

	genRes, err := GeneratePlans(context.Background(), db, GenerateRequest{
		ProductID:   pid,
		Wave:        models.RemediationWave1,
		GeneratedBy: "admin",
		Config:      &cfg,
	})
	if err != nil {
		t.Fatalf("GeneratePlans 失败: %v", err)
	}
	if len(genRes.Plans) != 2 {
		t.Fatalf("预期生成 2 份 Wave 1 整改单（含仅规范待办仓），实得 %d", len(genRes.Plans))
	}

	var plan1, plan2 models.RemediationPlan
	for _, p := range genRes.Plans {
		if p.GitRepoID == repo1.ID {
			plan1 = p
		} else if p.GitRepoID == repo2.ID {
			plan2 = p
		}
	}
	if plan2.ID == 0 || plan2.L1Count != 0 || plan2.ManualOnlyCount == 0 {
		t.Fatalf("仅规范问题仓库应生成 0 L1 + >0 ManualOnly 整改单: %+v", plan2)
	}

	_, dto1, err := BuildPlanV1FromDB(context.Background(), db, pid, plan1.PlanID)
	if err != nil {
		t.Fatalf("BuildPlanV1FromDB 失败: %v", err)
	}

	var (
		camelFinding *ManualFindingDTO
		pkgFinding   *ManualFindingDTO
		ddSvcFinding *ManualFindingDTO
		ddReqFinding *ManualFindingDTO
		fileFinding  *ManualFindingDTO
		sawHSICamel  bool
	)
	for i := range dto1.ManualFindings {
		mf := &dto1.ManualFindings[i]
		switch {
		case mf.RuleID == "SPEC-FIELD_CAMEL_CASE" && mf.FilePath == "bad_order.proto":
			camelFinding = mf
		case mf.RuleID == "SPEC-FIELD_CAMEL_CASE" && mf.FilePath == "hsi/RegMsg.proto":
			sawHSICamel = true
		case mf.RuleID == "SPEC-PKG_NAMING" && mf.FilePath == "bad_order.proto":
			pkgFinding = mf
		case mf.RuleID == "SPEC-DD_FILE_NO_SERVICE" && mf.FilePath == "DataMsg.proto":
			ddSvcFinding = mf
		case mf.RuleID == "SPEC-DD_FILE_NO_REQ_RPL" && mf.FilePath == "DataMsg.proto":
			ddReqFinding = mf
		case mf.RuleID == "SPEC-FILE_NAMING" && mf.FilePath == "bad_order.proto":
			fileFinding = mf
		}
	}
	if sawHSICamel {
		t.Fatalf("hsi/ 路径下的 FIELD_CAMEL_CASE 应被规则豁免排除")
	}
	if camelFinding == nil || camelFinding.OccurrenceCount != 2 || len(camelFinding.Samples) != 2 {
		t.Fatalf("bad_order.proto 应聚合 2 处 SPEC-FIELD_CAMEL_CASE 及 2 条 samples，实际=%+v", camelFinding)
	}
	if camelFinding.RiskLevel != models.RemediationRiskL2BuildImpact || camelFinding.Source != ManualFindingSourceProtoSpec || camelFinding.Line <= 0 || camelFinding.ImpactNote == "" {
		t.Fatalf("SPEC-FIELD_CAMEL_CASE 元数据不完整: %+v", camelFinding)
	}
	if pkgFinding == nil || pkgFinding.RiskLevel != models.RemediationRiskL3ManualOnly {
		t.Fatalf("SPEC-PKG_NAMING 应归类 L3_MANUAL_ONLY: %+v", pkgFinding)
	}
	if ddSvcFinding == nil || ddReqFinding == nil || fileFinding == nil {
		t.Fatalf("P1 规则待办缺失: ddSvc=%v ddReq=%v file=%v", ddSvcFinding, ddReqFinding, fileFinding)
	}

	// 验证 Markdown 导出包含行号、符号路径、影响提示与明细样例
	md := ExportPlanMarkdown(*dto1)
	if !strings.Contains(md, "bad_order.proto:") || !strings.Contains(md, "影响提示") || !strings.Contains(md, "orderId") {
		t.Fatalf("Markdown 导出缺少期望明细: %s", md)
	}

	// 批准并冻结 plan1 的 L1 项，模拟主干合入修复了 bad_order.proto 的规范问题但保留 DataMsg.proto 未改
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
		"bad_order.proto":  []byte("syntax = \"proto3\";\npackage po.motion.core;\n// 订单信息\nmessage OrderInfo {\n  int64 orderId = 1;\n  int64 userId = 2;\n}\n"),
		"DataMsg.proto":    []byte(fileContents["DataMsg.proto"].content),
		"hsi/RegMsg.proto": []byte(fileContents["hsi/RegMsg.proto"].content),
		"LegacyUsvc.proto": []byte(fileContents["LegacyUsvc.proto"].content),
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
	var camelVerified, pkgVerified, ddSvcStillUnverified bool
	for _, mf := range verifiedManual {
		if mf.RuleID == "SPEC-FIELD_CAMEL_CASE" && mf.FilePath == "bad_order.proto" && mf.VerifyStatus == models.RemediationVerifyVerified {
			camelVerified = true
		}
		if mf.RuleID == "SPEC-PKG_NAMING" && mf.FilePath == "bad_order.proto" && mf.VerifyStatus == models.RemediationVerifyVerified {
			pkgVerified = true
		}
		if mf.RuleID == "SPEC-DD_FILE_NO_SERVICE" && mf.FilePath == "DataMsg.proto" && mf.VerifyStatus != models.RemediationVerifyVerified {
			ddSvcStillUnverified = true
		}
	}
	if !camelVerified || !pkgVerified || !ddSvcStillUnverified {
		t.Fatalf("自动核销状态异常: camel=%v pkg=%v ddSvcUnverified=%v findings=%+v",
			camelVerified, pkgVerified, ddSvcStillUnverified, verifiedManual)
	}

	// 验证仓库级 disabled_rules 可屏蔽 SPEC-FILE_NAMING
	if err := db.Model(&models.GitRepo{}).Where("id = ?", repo1.ID).
		Update("repo_normalize_config_json", datatypes.JSON([]byte(`{"disabled_rules":["SPEC-FILE_NAMING"]}`))).Error; err != nil {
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
		if mf.RuleID == "SPEC-FILE_NAMING" {
			t.Fatalf("已配置 disabled_rules 屏蔽 SPEC-FILE_NAMING，不应再产出: %+v", mf)
		}
	}
}
