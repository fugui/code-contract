package models_test

import (
	"strings"
	"testing"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/models"

	"gorm.io/datatypes"
)

func TestModels_BuiltinRulesAndVocabSeedIdempotent(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("首次 SetupWithDB 失败: %v", err)
	}

	// 验证四张表均符合 contract_ 表前缀规范
	tables := []string{
		(models.CheckRule{}).TableName(),
		(models.VocabularyTerm{}).TableName(),
		(models.CheckReport{}).TableName(),
		(models.CheckViolation{}).TableName(),
	}
	for _, tbl := range tables {
		if !strings.HasPrefix(tbl, config.TablePrefix) {
			t.Fatalf("表 %q 未遵循 %s 前缀隔离规范", tbl, config.TablePrefix)
		}
	}

	// 验证内置规则已幂等写入，且 COMMENT_REQUIRED 默认 severity 为 WARNING，PKG_NAMING 与 FIELD_CAMEL_CASE 就绪
	var pkgRule models.CheckRule
	if err := db.Where("rule_code = ?", "PKG_NAMING").First(&pkgRule).Error; err != nil {
		t.Fatalf("未找到内置规则 PKG_NAMING: %v", err)
	}
	if !pkgRule.IsBuiltin || !pkgRule.IsEnabled || pkgRule.CheckMode != models.RuleModeStructure {
		t.Fatalf("PKG_NAMING 应当为启用的 STRUCTURE 内置规则: %+v", pkgRule)
	}

	var camelRule models.CheckRule
	if err := db.Where("rule_code = ?", "FIELD_CAMEL_CASE").First(&camelRule).Error; err != nil {
		t.Fatalf("未找到内置规则 FIELD_CAMEL_CASE: %v", err)
	}
	if !camelRule.IsBuiltin || !camelRule.IsEnabled || camelRule.Severity != models.RuleSeverityError {
		t.Fatalf("FIELD_CAMEL_CASE 应当为启用的 ERROR 规则: %+v", camelRule)
	}

	var fileRule models.CheckRule
	if err := db.Where("rule_code = ?", "FILE_NAMING").First(&fileRule).Error; err != nil {
		t.Fatalf("未找到内置规则 FILE_NAMING: %v", err)
	}
	if fileRule.TargetScope != models.RuleScopeFile {
		t.Fatalf("FILE_NAMING target_scope 期望 FILE，实际 %q", fileRule.TargetScope)
	}

	var commentRule models.CheckRule
	if err := db.Where("rule_code = ?", "COMMENT_REQUIRED").First(&commentRule).Error; err != nil {
		t.Fatalf("未找到内置规则 COMMENT_REQUIRED: %v", err)
	}
	if commentRule.Severity != models.RuleSeverityWarning || commentRule.TargetScope != "ALL" {
		t.Fatalf("COMMENT_REQUIRED 默认 severity=WARNING 且 target_scope=ALL，实际 severity=%q scope=%q", commentRule.Severity, commentRule.TargetScope)
	}

	var ruleCountBefore int64
	if err := db.Model(&models.CheckRule{}).Count(&ruleCountBefore).Error; err != nil {
		t.Fatalf("统计规则失败: %v", err)
	}
	if ruleCountBefore < 16 {
		t.Fatalf("内置规则数量不足，期望 >= 16，实际 %d", ruleCountBefore)
	}

	var vocabCountBefore int64
	if err := db.Model(&models.VocabularyTerm{}).Where("source = ?", models.VocabSourceBuiltinSeed).Count(&vocabCountBefore).Error; err != nil {
		t.Fatalf("统计 BUILTIN_SEED 词条失败: %v", err)
	}
	if vocabCountBefore < 15 {
		t.Fatalf("BUILTIN_SEED 词条不足，期望 >= 15，实际 %d", vocabCountBefore)
	}
	var legacyCnt int64
	db.Model(&models.VocabularyTerm{}).Where("source = ? AND term IN ?", models.VocabSourceBuiltinSeed, []string{"amt", "qty", "ccy", "rsp", "sts"}).Count(&legacyCnt)
	if legacyCnt != 0 {
		t.Fatalf("不应再存在旧金融/冲突 BUILTIN_SEED 词根，实际残留 %d 条", legacyCnt)
	}

	// 人为将 COMMENT_REQUIRED 修改为 ERROR，再次执行幂等初始化应保留用户自定义修改（ON CONFLICT DO NOTHING）
	if err := db.Model(&models.CheckRule{}).Where("rule_code = ?", "COMMENT_REQUIRED").Update("severity", models.RuleSeverityError).Error; err != nil {
		t.Fatalf("修改 COMMENT_REQUIRED severity 失败: %v", err)
	}
	if err := models.EnsureBuiltinCheckRules(db); err != nil {
		t.Fatalf("二次执行 EnsureBuiltinCheckRules 失败: %v", err)
	}
	if err := models.EnsureBuiltinVocabularyTerms(db); err != nil {
		t.Fatalf("二次执行 EnsureBuiltinVocabularyTerms 失败: %v", err)
	}
	// 再次完整 SetupWithDB 应保持幂等
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("二次 SetupWithDB 失败: %v", err)
	}

	var ruleCountAfter int64
	if err := db.Model(&models.CheckRule{}).Count(&ruleCountAfter).Error; err != nil {
		t.Fatalf("二次统计规则失败: %v", err)
	}
	if ruleCountAfter != ruleCountBefore {
		t.Fatalf("重复种子初始化产生了重复规则: before=%d after=%d", ruleCountBefore, ruleCountAfter)
	}

	var commentRuleAfter models.CheckRule
	if err := db.Where("rule_code = ?", "COMMENT_REQUIRED").First(&commentRuleAfter).Error; err != nil {
		t.Fatalf("二次查询 COMMENT_REQUIRED 失败: %v", err)
	}
	if commentRuleAfter.Severity != models.RuleSeverityError {
		t.Fatalf("ON CONFLICT DO NOTHING 应保留用户修改后的 severity=ERROR，实际 %q", commentRuleAfter.Severity)
	}

	var vocabCountAfter int64
	if err := db.Model(&models.VocabularyTerm{}).Where("source = ?", models.VocabSourceBuiltinSeed).Count(&vocabCountAfter).Error; err != nil {
		t.Fatalf("二次统计 BUILTIN_SEED 词条失败: %v", err)
	}
	if vocabCountAfter != vocabCountBefore {
		t.Fatalf("重复种子初始化产生了重复词条: before=%d after=%d", vocabCountBefore, vocabCountAfter)
	}

	// 验证严禁写入未定义来源 (如已废弃的 PROTOHUB_IMPORT)
	invalidTerm := models.VocabularyTerm{
		Term:          "bad_legacy_root",
		DescriptionEn: "Invalid Source Test",
		DescriptionZh: "非法来源测试",
		Aliases:       datatypes.JSON([]byte(`[]`)),
		SimilarTerms:  datatypes.JSON([]byte(`[]`)),
		Domain:        "GENERAL",
		Source:        "PROTOHUB_IMPORT",
		IsApproved:    false,
	}
	if err := db.Create(&invalidTerm).Error; err == nil {
		t.Fatalf("数据库 CHECK 约束应当拦截非法词库来源 PROTOHUB_IMPORT，但插入竟成功")
	}
}

func TestModels_BuiltinSeedMigrationV0ToV1(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB 失败: %v", err)
	}

	// 模拟老版本存量库状态（rev 缺失、旧 FIELD_SNAKE_CASE 启用、管理员改过 COMMENT_REQUIRED、旧金融词根 amt + 手工词条 cust_root）
	db.Where("setting_key IN ?", []string{models.BuiltinLinterSeedRevKey, models.BuiltinVocabSeedRevKey}).Delete(&models.ModuleSetting{})
	db.Where("rule_code IN ?", []string{
		"FIELD_CAMEL_CASE", "FIELD_CASE_INSENSITIVE_UNIQUE", "ENUM_PASCAL_CASE",
		"ENUM_NO_MIN_MAX_PLACEHOLDER", "ENUM_FIRST_VALUE_ZERO", "SVC_SINGLE_PER_FILE",
		"FILE_NAMING", "DD_FILE_NO_SERVICE", "DD_FILE_NO_REQ_RPL",
	}).Delete(&models.CheckRule{})

	legacySnake := models.CheckRule{
		RuleCode:           "FIELD_SNAKE_CASE",
		Name:               "Field 小写下划线命名",
		Category:           models.RuleCategoryNaming,
		TargetScope:        models.RuleScopeField,
		Severity:           models.RuleSeverityError,
		CheckMode:          models.RuleModeRegex,
		Pattern:            `^[a-z][a-z0-9]*(_[a-z0-9]+)*$`,
		Description:        "legacy",
		SuggestionTemplate: "legacy",
		ExemptionRule:      datatypes.JSON([]byte(`{}`)),
		IsBuiltin:          true,
		IsEnabled:          true,
		UpdatedBy:          0,
	}
	if err := db.Create(&legacySnake).Error; err != nil {
		t.Fatalf("插入模拟旧规则 FIELD_SNAKE_CASE 失败: %v", err)
	}

	db.Model(&models.CheckRule{}).Where("rule_code = ?", "PKG_NAMING").Updates(map[string]any{
		"check_mode": models.RuleModeRegex,
		"pattern":    `^[a-z]+(\.[a-z0-9_]+)*$`,
		"updated_by": 0,
	})
	db.Model(&models.CheckRule{}).Where("rule_code = ?", "COMMENT_REQUIRED").Updates(map[string]any{
		"severity":       models.RuleSeverityError,
		"target_scope":   models.RuleScopeRPC,
		"exemption_rule": datatypes.JSON([]byte(`{"exclude_paths":["legacy/"]}`)),
		"updated_by":     77,
	})

	legacyAmt := models.VocabularyTerm{
		Term:          "amt",
		DescriptionEn: "Amount",
		DescriptionZh: "金额",
		Aliases:       datatypes.JSON([]byte(`["amnt"]`)),
		SimilarTerms:  datatypes.JSON([]byte(`["amount"]`)),
		Domain:        "FINANCE",
		Source:        models.VocabSourceBuiltinSeed,
		IsApproved:    true,
	}
	manualTerm := models.VocabularyTerm{
		Term:          "cust_root",
		DescriptionEn: "Custom Root",
		DescriptionZh: "团队手工词根",
		Aliases:       datatypes.JSON([]byte(`[]`)),
		SimilarTerms:  datatypes.JSON([]byte(`[]`)),
		Domain:        "GENERAL",
		Source:        models.VocabSourceManual,
		IsApproved:    true,
		CreatedBy:     77,
	}
	if err := db.Create(&legacyAmt).Error; err != nil {
		t.Fatalf("插入旧 BUILTIN_SEED amt 失败: %v", err)
	}
	if err := db.Create(&manualTerm).Error; err != nil {
		t.Fatalf("插入 MANUAL 词条失败: %v", err)
	}

	// 执行迁移
	if err := models.EnsureBuiltinCheckRules(db); err != nil {
		t.Fatalf("EnsureBuiltinCheckRules 升级失败: %v", err)
	}
	if err := models.EnsureBuiltinVocabularyTerms(db); err != nil {
		t.Fatalf("EnsureBuiltinVocabularyTerms 升级失败: %v", err)
	}

	var snakeAfter models.CheckRule
	if err := db.Where("rule_code = ?", "FIELD_SNAKE_CASE").First(&snakeAfter).Error; err != nil {
		t.Fatalf("FIELD_SNAKE_CASE 应保留供历史审计: %v", err)
	}
	if snakeAfter.IsEnabled {
		t.Fatalf("未手工修改的 FIELD_SNAKE_CASE 应自动停用")
	}

	var camelAfter models.CheckRule
	if err := db.Where("rule_code = ?", "FIELD_CAMEL_CASE").First(&camelAfter).Error; err != nil || !camelAfter.IsEnabled {
		t.Fatalf("升级后应启用 FIELD_CAMEL_CASE: err=%v rule=%+v", err, camelAfter)
	}

	var pkgAfter models.CheckRule
	if err := db.Where("rule_code = ?", "PKG_NAMING").First(&pkgAfter).Error; err != nil {
		t.Fatalf("查询 PKG_NAMING 失败: %v", err)
	}
	if pkgAfter.CheckMode != models.RuleModeStructure || !strings.Contains(pkgAfter.Pattern, `\`) {
		t.Fatalf("未手工修改的 PKG_NAMING 应被升级: %+v", pkgAfter)
	}

	var commentAfter models.CheckRule
	if err := db.Where("rule_code = ?", "COMMENT_REQUIRED").First(&commentAfter).Error; err != nil {
		t.Fatalf("查询 COMMENT_REQUIRED 失败: %v", err)
	}
	if commentAfter.Severity != models.RuleSeverityError || commentAfter.UpdatedBy != 77 || !strings.Contains(string(commentAfter.ExemptionRule), "legacy/") {
		t.Fatalf("管理员修改过的 COMMENT_REQUIRED severity/exemption_rule/updated_by 不得被覆盖: %+v", commentAfter)
	}
	if commentAfter.TargetScope != "ALL" {
		t.Fatalf("COMMENT_REQUIRED target_scope 应同步升级为 ALL，实际 %q", commentAfter.TargetScope)
	}

	var amtCount int64
	db.Model(&models.VocabularyTerm{}).Where("term = ?", "amt").Count(&amtCount)
	if amtCount != 0 {
		t.Fatalf("旧金融 BUILTIN_SEED 词根 amt 应已清除")
	}
	var manualCount int64
	db.Model(&models.VocabularyTerm{}).Where("term = ?", "cust_root").Count(&manualCount)
	if manualCount != 1 {
		t.Fatalf("MANUAL 词条 cust_root 不得被清理")
	}

	// 模拟 resetdb 仅清空规则与词库表而保留 contract_settings 版本标记后，仍可完整恢复内置种子
	db.Where("1 = 1").Delete(&models.CheckRule{})
	db.Where("1 = 1").Delete(&models.VocabularyTerm{})
	if err := models.EnsureBuiltinCheckRules(db); err != nil {
		t.Fatalf("保留 settings 后的 EnsureBuiltinCheckRules 失败: %v", err)
	}
	if err := models.EnsureBuiltinVocabularyTerms(db); err != nil {
		t.Fatalf("保留 settings 后的 EnsureBuiltinVocabularyTerms 失败: %v", err)
	}
	var restoredRules, restoredVocab int64
	db.Model(&models.CheckRule{}).Count(&restoredRules)
	db.Model(&models.VocabularyTerm{}).Count(&restoredVocab)
	if restoredRules < 16 || restoredVocab < 15 {
		t.Fatalf("保留 settings 后未能恢复完整种子: rules=%d vocab=%d", restoredRules, restoredVocab)
	}
}
