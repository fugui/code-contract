package models_test

import (
	"testing"
	"time"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestRemediationModels_AndGuard(t *testing.T) {
	db := testdb.SetupIsolatedDBWithInit(t, config.ServiceName, "contract_full_schema_v2", models.SetupWithDB)
	models.DB = db

	tree, err := models.SeedTestProductTree(db, "REM_PROD", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree 失败: %v", err)
	}

	subID := tree.Subsystem.ID
	pid := tree.Product.ID
	verPool, err := models.ResolveProductVersion(db, pid, 0, true)
	if err != nil {
		t.Fatalf("ResolveProductVersion 失败: %v", err)
	}
	repo := models.GitRepo{
		ProductID:          &pid,
		VersionID:          verPool.ID,
		SubsystemElementID: &subID,
		PlatformRepoID:     1001,
		Name:               "order-service",
		RepoURL:            "https://git.example.internal/trade/order-service.git",
		DefaultBranch:      "main",
	}
	if err := db.Create(&repo).Error; err != nil {
		t.Fatalf("创建 GitRepo 失败: %v", err)
	}

	now := time.Now().UTC()
	plan := models.RemediationPlan{
		ProductID:          pid,
		VersionID:          verPool.ID,
		ProductCode:        tree.Product.Identifier,
		SubsystemElementID: &subID,
		SubsystemCode:      tree.Subsystem.Identifier,
		PlanID:             "remp_test_001",
		GitRepoID:          repo.ID,
		PlatformRepoID:     repo.PlatformRepoID,
		RepoName:           repo.Name,
		RepoGitURL:         repo.RepoURL,
		TargetBranch:       "main",
		PlanVersion:        1,
		Wave:               models.RemediationWave1,
		Status:             models.RemediationStatusDraft,
		BaseCommitSHA:      "0123456789abcdef0123456789abcdef01234567",
		GeneratedBy:        "admin",
		GeneratedAt:        now,
		ExpiresAt:          now.Add(14 * 24 * time.Hour),
		PolicyJSON:         datatypes.JSON(`{"branch_prefix":"chore/proto-remediation"}`),
		FileTargetsJSON:    datatypes.JSON(`[]`),
		ManualFindingsJSON: datatypes.JSON(`[]`),
		PlanSnapshotJSON:   datatypes.JSON(`{}`),
	}
	if err := db.Create(&plan).Error; err != nil {
		t.Fatalf("创建 RemediationPlan 失败: %v", err)
	}

	// 同 (product_id, git_repo_id, wave, plan_version) 唯一约束应拦截重复创建
	dupPlan := plan
	dupPlan.ID = 0
	dupPlan.PlanID = "remp_test_dup"
	if err := db.Create(&dupPlan).Error; err == nil {
		t.Fatal("预期 uk_contract_rem_plan_ver 应拒绝同产品同仓同波次同版本号")
	}

	// 非法 status 应被 CHECK 约束拒绝
	badStatusPlan := plan
	badStatusPlan.ID = 0
	badStatusPlan.PlanID = "remp_test_bad_status"
	badStatusPlan.PlanVersion = 2
	badStatusPlan.Status = "UNKNOWN_STATUS"
	if err := db.Create(&badStatusPlan).Error; err == nil {
		t.Fatal("预期 chk_contract_rem_plan_status 应拒绝非法状态")
	}

	// 创建 Item 与 Execution
	item := models.RemediationItem{
		PlanRecordID: plan.ID,
		PlanID:       plan.PlanID,
		ItemID:       "remi_001",
		RuleID:       "REM-L1-001",
		RiskLevel:    models.RemediationRiskL1Hygiene,
		AutoFixable:  true,
		FilePath:     "pg/order.proto",
		FileBlobSHA:  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ApplyOrder:   10,
		PatchFormat:  models.RemediationPatchRuleOp,
		RuleOpJSON:   datatypes.JSON(`{"op":"STRIP_UTF8_BOM"}`),
		Decision:     models.RemediationDecisionPending,
		VerifyStatus: models.RemediationVerifyUnverified,
	}
	if err := db.Create(&item).Error; err != nil {
		t.Fatalf("创建 RemediationItem 失败: %v", err)
	}

	execRec := models.RemediationExecution{
		PlanRecordID:       plan.ID,
		PlanID:             plan.PlanID,
		ExecutionID:        "exec_001",
		PlanVersion:        1,
		ExecutorName:       "autofix-bot",
		ExecutorVersion:    "1.0.0",
		Status:             models.RemediationExecMRCreated,
		HeadCommitSHAAtRun: plan.BaseCommitSHA,
		GitBranch:          "chore/proto-remediation-wave1",
		CommitSHA:          "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		MRURL:              "https://git.example.internal/mr/1",
		MRID:               "1",
		AppliedCount:       1,
		StartedAt:          now,
		FinishedAt:         now,
		ReportJSON:         datatypes.JSON(`{"schema_version":"proto-remediation-execution/v1"}`),
	}
	if err := db.Create(&execRec).Error; err != nil {
		t.Fatalf("创建 RemediationExecution 失败: %v", err)
	}

	// 重复 execution_id 应被 uk_contract_rem_exec_idem 拒绝
	dupExec := execRec
	dupExec.ID = 0
	if err := db.Create(&dupExec).Error; err == nil {
		t.Fatal("预期 uk_contract_rem_exec_idem 应拒绝重复 execution_id")
	}

	// 分产品 Token 唯一性
	tok := models.ProductRemediationToken{
		ProductID:   pid,
		TokenSHA256: "1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef",
		TokenHint:   "rem_1234...cdef",
		RotatedBy:   1,
	}
	if err := db.Create(&tok).Error; err != nil {
		t.Fatalf("创建 ProductRemediationToken 失败: %v", err)
	}
	dupTok := tok
	dupTok.ID = 0
	dupTok.TokenSHA256 = "abcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890"
	if err := db.Create(&dupTok).Error; err == nil {
		t.Fatal("预期 uk_contract_prod_rem_tok_prod 应限制每产品仅 1 个生效 Token")
	}

	// 严禁向 architecture_elements 建物理外键
	var fkCount int64
	if err := db.Raw(`
		SELECT COUNT(*) FROM pg_constraint c
		JOIN pg_class src ON src.oid = c.conrelid
		JOIN pg_class dst ON dst.oid = c.confrelid
		WHERE c.contype = 'f'
		  AND src.relname LIKE 'contract_remediation%'
		  AND dst.relname = 'architecture_elements'
	`).Scan(&fkCount).Error; err != nil {
		t.Fatalf("查询外键约束失败: %v", err)
	}
	if fkCount != 0 {
		t.Fatalf("严禁向 architecture_elements 建跨库物理外键，实得 %d 个", fkCount)
	}

	// 级联删除 plan 应清理 items 与 executions
	if err := db.Delete(&plan).Error; err != nil {
		t.Fatalf("删除 RemediationPlan 失败: %v", err)
	}
	var remItems, remExecs int64
	db.Model(&models.RemediationItem{}).Where("plan_id = ?", plan.PlanID).Count(&remItems)
	db.Model(&models.RemediationExecution{}).Where("plan_id = ?", plan.PlanID).Count(&remExecs)
	if remItems != 0 || remExecs != 0 {
		t.Fatalf("级联删除失败: items=%d execs=%d", remItems, remExecs)
	}
}
