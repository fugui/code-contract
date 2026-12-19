package main

import (
	"os"
	"path/filepath"
	"testing"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"

	"gorm.io/datatypes"
)

func TestValidateResetTarget_LocalAndRemoteGuard(t *testing.T) {
	tests := []struct {
		name     string
		dsn      string
		force    bool
		wantHost string
		wantErr  bool
	}{
		{
			name:     "libpq 127.0.0.1 允许",
			dsn:      "host=127.0.0.1 port=5432 user=postgres dbname=code_shield sslmode=disable",
			wantHost: "127.0.0.1",
		},
		{
			name:     "libpq localhost 与单引号值允许",
			dsn:      "host='localhost' port=5432 dbname='code_shield'",
			wantHost: "localhost",
		},
		{
			name:     "URL ipv6 ::1 允许",
			dsn:      "postgres://postgres:secret@[::1]:5432/code_shield?sslmode=disable",
			wantHost: "::1",
		},
		{
			name:     "URL query unix socket 允许",
			dsn:      "postgresql://postgres@/code_shield?host=/var/run/postgresql",
			wantHost: "/var/run/postgresql",
		},
		{
			name:    "远程内网 IP 默认拦截",
			dsn:     "host=192.168.56.18 port=5432 dbname=code_shield",
			wantErr: true,
		},
		{
			name:    "远程域名默认拦截",
			dsn:     "postgres://postgres:secret@prod-pg.internal:5432/code_shield",
			wantErr: true,
		},
		{
			name:    "多主机混含远程地址默认拦截",
			dsn:     "host=127.0.0.1,10.0.0.12 port=5432 dbname=code_shield",
			wantErr: true,
		},
		{
			name:    "空 host 默认拦截",
			dsn:     "dbname=code_shield sslmode=disable",
			wantErr: true,
		},
		{
			name:     "force 模式放行远程地址",
			dsn:      "host=192.168.56.18 port=5432 dbname=code_shield",
			force:    true,
			wantHost: "192.168.56.18",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			host, _, _, err := validateResetTarget(tc.dsn, tc.force)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("期望被安全熔断拦截，实际放行 (host=%q)", host)
				}
				return
			}
			if err != nil {
				t.Fatalf("期望放行，实际报错: %v", err)
			}
			if host != tc.wantHost {
				t.Fatalf("host=%q，期望 %q", host, tc.wantHost)
			}
		})
	}
}

func TestResetLocalData_TruncatesBusinessPreservesSettingsAndRestoresBuiltins(t *testing.T) {
	db := testutil.SetupContractDB(t)

	// 1. 准备待保留的 5 张平台共享表（users / departments / repositories / architecture_elements / sys_audit_logs）、
	// 自定义 ModuleSetting，以及各类待清空业务数据与本地 protos/codes 目录
	dept := models.Department{Name: "KEEP_DEPT"}
	if err := db.Create(&dept).Error; err != nil {
		t.Fatalf("创建部门失败: %v", err)
	}
	user := models.User{
		Username:     "tester_keep",
		Email:        "tester_keep@code-contract.local",
		DepartmentID: &dept.ID,
	}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("创建测试用户失败: %v", err)
	}

	prodTree, err := models.SeedTestProductTree(db, "KEEP_PROD", &user.ID)
	if err != nil {
		t.Fatalf("创建产品架构树失败: %v", err)
	}
	repo := models.Repository{
		DepartmentID: &dept.ID,
		SubsystemID:  &prodTree.Subsystem.ID,
		Name:         "keep-platform-repo",
		URL:          "https://git.local/keep-repo.git",
		OwnerID:      user.ID,
		Branch:       "main",
		IsActive:     true,
	}
	if err := db.Create(&repo).Error; err != nil {
		t.Fatalf("创建平台仓库失败: %v", err)
	}

	customSetting := models.ModuleSetting{
		SettingKey:  "custom_keep_key",
		SettingVal:  "keep_me",
		Description: "验证默认保留 contract_settings",
		UpdatedBy:   "tester",
	}
	if err := db.Create(&customSetting).Error; err != nil {
		t.Fatalf("创建自定义配置失败: %v", err)
	}

	agent := models.Agent{
		ProductID: prodTree.Product.ID,
		Name:      "old-demo-agent",
		Endpoint:  "http://127.0.0.1:9091",
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOnline,
	}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("创建 Agent 失败: %v", err)
	}

	pgrp := models.ArchProcessGroup{
		ProductID: prodTree.Product.ID,
		Code:      "TEMP_PGRP",
		Name:      "临时进程组",
	}
	if err := db.Create(&pgrp).Error; err != nil {
		t.Fatalf("创建进程组失败: %v", err)
	}

	ap := models.ArchProcess{
		ProductID:               prodTree.Product.ID,
		GroupID:                 models.Uint64Ptr(pgrp.ID),
		Code:                    "TEMP_AP",
		Name:                    "临时架构进程",
		DefaultListenPort:       19001,
		DefaultExtraDownstreams: datatypes.JSON([]byte("[]")),
	}
	if err := db.Create(&ap).Error; err != nil {
		t.Fatalf("创建架构进程失败: %v", err)
	}

	binding := models.ModuleProcessBinding{
		ProductID:       prodTree.Product.ID,
		ModuleElementID: prodTree.Module.ID,
		ArchProcessID:   ap.ID,
		BindingSource:   models.BindingSourceManual,
	}
	if err := db.Create(&binding).Error; err != nil {
		t.Fatalf("创建绑定失败: %v", err)
	}

	svc := models.ModuleService{
		ProductID:       prodTree.Product.ID,
		ModuleElementID: models.UintPtr(prodTree.Module.ID),
		ServiceName:     "demo.temp.TempService",
		DiffIgnorePaths: datatypes.JSON([]byte("[]")),
	}
	if err := db.Create(&svc).Error; err != nil {
		t.Fatalf("创建服务契约失败: %v", err)
	}

	proc := models.Process{
		AgentID:             agent.ID,
		ArchProcessID:       ap.ID,
		EffectiveListenPort: 19001,
		ExtraDownstreams:    datatypes.JSON([]byte("[]")),
		ProbeDesiredState:   models.ProbeDesiredStateArmed,
		ProbeStatus:         models.ProbeStatusDisarmed,
	}
	if err := db.Create(&proc).Error; err != nil {
		t.Fatalf("创建挂载进程失败: %v", err)
	}

	manualTerm := models.VocabularyTerm{
		Term:          "temp_manual_term",
		DescriptionZh: "临时手工词根（应被清空）",
		Source:        models.VocabSourceManual,
		IsApproved:    true,
	}
	if err := db.Create(&manualTerm).Error; err != nil {
		t.Fatalf("创建手工词根失败: %v", err)
	}

	notif := models.Notification{
		ProductID:       prodTree.Product.ID,
		RecipientUserID: user.ID,
		Category:        models.NotifCategoryMRGateBlocked,
		Title:           "临时通知",
		BodyMarkdown:    "临时通知内容",
		MetadataJSON:    datatypes.JSON([]byte("{}")),
	}
	if err := db.Create(&notif).Error; err != nil {
		t.Fatalf("创建通知失败: %v", err)
	}

	// 准备临时 protos 与 codes 目录验证仅清理 protos 而保留 codes
	tmpBase := t.TempDir()
	protosDir := filepath.Join(tmpBase, "protos")
	codesDir := filepath.Join(tmpBase, "codes")
	_ = os.MkdirAll(filepath.Join(protosDir, "raw", "1"), 0755)
	_ = os.WriteFile(filepath.Join(protosDir, "raw", "1", "a.proto"), []byte("syntax=\"proto3\";"), 0644)
	_ = os.MkdirAll(filepath.Join(codesDir, "repo-keep"), 0755)
	_ = os.WriteFile(filepath.Join(codesDir, "repo-keep", "README.md"), []byte("keep"), 0644)

	// 2. 连续执行两次验证清库 + 恢复内置基线的幂等性
	var lastRes *ResetResult
	for run := 1; run <= 2; run++ {
		res, err := resetLocalData(db, ResetOptions{ResetSettings: false, ProtosDir: protosDir})
		if err != nil {
			t.Fatalf("第 %d 次 resetLocalData 失败: %v", run, err)
		}
		lastRes = res
	}
	if !lastRes.ProtosDirCleaned {
		t.Fatalf("期望 ProtosDirCleaned=true")
	}
	if entries, err := os.ReadDir(protosDir); err != nil || len(entries) != 0 {
		t.Fatalf("期望 protosDir 已清空，实际 entries=%d err=%v", len(entries), err)
	}
	if _, err := os.Stat(filepath.Join(codesDir, "repo-keep", "README.md")); err != nil {
		t.Fatalf("平台代码仓缓存目录 codesDir 不应被删除: %v", err)
	}

	if lastRes.TruncatedTables != len(models.BusinessTableNames()) {
		t.Fatalf("TruncatedTables=%d，期望 %d", lastRes.TruncatedTables, len(models.BusinessTableNames()))
	}
	if lastRes.SettingsReset {
		t.Fatalf("默认模式不应重置 contract_settings")
	}
	if lastRes.RestoredCheckRules == 0 || lastRes.RestoredVocabTerms == 0 {
		t.Fatalf("内置静态检查规则或基础词根未恢复: rules=%d, vocab=%d", lastRes.RestoredCheckRules, lastRes.RestoredVocabTerms)
	}

	// 3. 断言除内置规则与内置词根表外，其余全部业务表均已归零（不预置任何 Agent/子系统）
	builtinTables := map[string]struct{}{
		(models.CheckRule{}).TableName():      {},
		(models.VocabularyTerm{}).TableName(): {},
	}
	for _, tbl := range models.BusinessTableNames() {
		var cnt int64
		if err := db.Table(tbl).Count(&cnt).Error; err != nil {
			t.Fatalf("统计表 %s 失败: %v", tbl, err)
		}
		if _, isBuiltin := builtinTables[tbl]; isBuiltin {
			if cnt == 0 {
				t.Fatalf("内置基线表 %s 未恢复数据", tbl)
			}
			continue
		}
		if cnt != 0 {
			t.Fatalf("业务表 %s 期望已清空 (0 行)，实际仍有 %d 行", tbl, cnt)
		}
	}

	// 4. 断言手工词根已清除、仅保留 BUILTIN_SEED 词根与内置规则
	var manualCnt int64
	if err := db.Model(&models.VocabularyTerm{}).Where("source <> ?", models.VocabSourceBuiltinSeed).Count(&manualCnt).Error; err != nil {
		t.Fatalf("统计非内置词根失败: %v", err)
	}
	if manualCnt != 0 {
		t.Fatalf("期望手工/LLM 词根全部被清除，实际残留 %d 条", manualCnt)
	}

	var nonBuiltinRuleCnt int64
	if err := db.Model(&models.CheckRule{}).Where("is_builtin = ?", false).Count(&nonBuiltinRuleCnt).Error; err != nil {
		t.Fatalf("统计非内置规则失败: %v", err)
	}
	if nonBuiltinRuleCnt != 0 {
		t.Fatalf("期望自定义规则全部被清除，实际残留 %d 条", nonBuiltinRuleCnt)
	}

	// 5. 断言 5 张平台共享表与自定义 contract_settings 全部保留未动
	var keptUser models.User
	if err := db.Where("username = ?", "tester_keep").First(&keptUser).Error; err != nil {
		t.Fatalf("共享表 users 记录被误删: %v", err)
	}
	var keptDept models.Department
	if err := db.Where("name = ?", "KEEP_DEPT").First(&keptDept).Error; err != nil {
		t.Fatalf("共享表 departments 记录被误删: %v", err)
	}
	var keptRepo models.Repository
	if err := db.Where("name = ?", "keep-platform-repo").First(&keptRepo).Error; err != nil {
		t.Fatalf("共享表 repositories 记录被误删: %v", err)
	}
	var keptElemCnt int64
	if err := db.Model(&models.PlatformArchElement{}).Where("id IN ?", []uint{prodTree.Product.ID, prodTree.Subsystem.ID, prodTree.Module.ID}).Count(&keptElemCnt).Error; err != nil || keptElemCnt != 3 {
		t.Fatalf("共享表 architecture_elements 记录被误删: cnt=%d err=%v", keptElemCnt, err)
	}
	var keptSetting models.ModuleSetting
	if err := db.Where("setting_key = ?", "custom_keep_key").First(&keptSetting).Error; err != nil {
		t.Fatalf("配置表 contract_settings 记录被误删: %v", err)
	}
	if keptSetting.SettingVal != "keep_me" {
		t.Fatalf("配置值被篡改: got %q", keptSetting.SettingVal)
	}

	// 6. 断言自增主键序列已重置 (RESTART IDENTITY)
	newAgent := models.Agent{
		Name:     "fresh-discovered-agent",
		Endpoint: "http://127.0.0.1:9091",
		Scope:    models.ScopeShared,
		Status:   models.AgentStatusOnline,
	}
	if err := db.Create(&newAgent).Error; err != nil {
		t.Fatalf("重建 Agent 验证自增序列失败: %v", err)
	}
	if newAgent.ID != 1 {
		t.Fatalf("Agent ID=%d，期望 RESTART IDENTITY 重置为 1", newAgent.ID)
	}
}

func TestResetLocalData_ResetSettingsFlag(t *testing.T) {
	db := testutil.SetupContractDB(t)

	if err := db.Model(&models.ModuleSetting{}).
		Where("setting_key = ?", "rpc_record_retention_days").
		Update("setting_val", "999").Error; err != nil {
		t.Fatalf("篡改默认配置失败: %v", err)
	}
	if err := db.Create(&models.ModuleSetting{
		SettingKey: "temp_custom_setting",
		SettingVal: "should_disappear",
	}).Error; err != nil {
		t.Fatalf("写入临时配置失败: %v", err)
	}

	res, err := resetLocalData(db, ResetOptions{ResetSettings: true})
	if err != nil {
		t.Fatalf("resetLocalData(-reset-settings) 失败: %v", err)
	}
	if !res.SettingsReset {
		t.Fatalf("期望 SettingsReset=true")
	}

	var customCnt int64
	if err := db.Model(&models.ModuleSetting{}).Where("setting_key = ?", "temp_custom_setting").Count(&customCnt).Error; err != nil {
		t.Fatalf("查询临时配置失败: %v", err)
	}
	if customCnt != 0 {
		t.Fatalf("期望临时配置已清空，实际残留 %d 条", customCnt)
	}

	var retention models.ModuleSetting
	if err := db.Where("setting_key = ?", "rpc_record_retention_days").First(&retention).Error; err != nil {
		t.Fatalf("查询恢复后的默认配置失败: %v", err)
	}
	if retention.SettingVal != "30" {
		t.Fatalf("rpc_record_retention_days=%q，期望恢复为 \"30\"", retention.SettingVal)
	}
}

// 模拟本地已有未分配版本的治理仓，且部分新版表尚未创建。
func TestResetLocalData_BeforePoolConstraints(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, err := models.SeedTestProductTree(db, "RESET", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := tree.Product.ID
	for _, stmt := range []string{
		"ALTER TABLE contract_git_repos DROP CONSTRAINT chk_pool_git_repos, DROP CONSTRAINT IF EXISTS fk_pool_git_repos",
		"DROP TABLE contract_version_repo_overrides",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&models.GitRepo{ProductID: &pid, Name: "old", PlatformRepoID: 17}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := resetLocalData(db, ResetOptions{ProtosDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasTable(&models.VersionRepoOverride{}) {
		t.Fatal("未补建版本覆写表")
	}
	var n int64
	if err := db.Model(&models.GitRepo{}).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("重置后仍有旧仓库 %d, %v", n, err)
	}
	v, err := models.ResolveProductVersion(db, pid, 0, true)
	if err != nil || !v.IsDefault {
		t.Fatalf("重置后默认版本 %+v %v", v, err)
	}
	if err := db.Create(&models.GitRepo{ProductID: &pid, Name: "bad", PlatformRepoID: 18}).Error; err == nil {
		t.Fatal("重置后未启用契约池约束")
	}
	if err := db.Create(&models.GitRepo{Name: "unassigned", PlatformRepoID: 19}).Error; err == nil {
		t.Fatal("重置后仍允许无归属的记录")
	}
}

func TestResetLocalData_EmptyDatabase(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	res, err := resetLocalData(db, ResetOptions{})
	if err != nil || res.TruncatedTables != 0 || res.RestoredCheckRules == 0 || res.RestoredVocabTerms == 0 {
		t.Fatalf("空库重置 %+v %v", res, err)
	}
	for _, shared := range models.SharedModels() {
		if db.Migrator().HasTable(shared) {
			t.Fatalf("重置创建了共享表 %T", shared)
		}
	}
	if !db.Migrator().HasTable(&models.ProductVersion{}) {
		t.Fatal("缺少产品版本表")
	}
}

// 在清表后让重建失败，验证旧数据、隔离视图和产物均保留。
func TestResetLocalData_RollbackOnSchemaFailure(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, v := testutil.SeedDefaultPool(t, db, "RESET_ROLLBACK")
	repo := models.GitRepo{ProductID: &tree.Product.ID, VersionID: v.ID, Name: "preserve", PlatformRepoID: 42}
	if err := db.Create(&repo).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE VIEW reset_dependency AS SELECT id FROM contract_pool.contract_git_repos").Error; err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "keep.proto")
	if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := resetLocalData(db, ResetOptions{ProtosDir: dir}); err == nil {
		t.Fatal("外部视图依赖应阻止重建")
	}
	if err := db.First(&repo, repo.ID).Error; err != nil {
		t.Fatalf("重建失败后丢失原始记录 %v", err)
	}
	if err := db.Exec("SELECT 1 FROM reset_dependency LIMIT 1").Error; err != nil {
		t.Fatalf("重建失败后丢失原始视图 %v", err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "keep" {
		t.Fatalf("重建失败后不应清空产物 %v", err)
	}
}

func TestResetEventPoliciesWithoutMigration(t *testing.T) {
	db := testutil.SetupContractDB(t)
	for _, q := range []string{"ALTER TABLE contract_event_records DROP COLUMN publisher_arch_process_id", "CREATE TABLE contract_event_injection_grants(id bigint)", "INSERT INTO contract_event_injection_grants VALUES(1)", "INSERT INTO contract_agent_event_policies(product_id,agent_id,csg_endpoint,mode,bound_tenant_uid) VALUES(1,2,'a','MANUAL',123)"} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if _, err := resetLocalData(db, ResetOptions{ProtosDir: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
		var n int64
		if !db.Migrator().HasColumn(&models.ContractEventRecord{}, "publisher_arch_process_id") {
			t.Fatal("重置未补齐事件分区发布进程列")
		}
		if db.Migrator().HasTable("contract_event_injection_grants") || db.Table("contract_agent_event_policies").Count(&n).Error != nil || n != 0 {
			t.Fatal("重置后策略须为空，旧表须消失")
		}
	}
}

func TestStartupPreservesLegacyGrantDependencies(t *testing.T) {
	db := testutil.SetupContractDB(t)
	for _, stmt := range []string{
		"CREATE TABLE contract_event_injection_grants (id bigint PRIMARY KEY)",
		"INSERT INTO contract_event_injection_grants VALUES (42)",
		"CREATE VIEW legacy_grant_view AS SELECT id FROM contract_event_injection_grants",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := models.SetupWithDB(db); err != nil {
		t.Fatal(err)
	}
	var id int
	if err := db.Raw("SELECT id FROM legacy_grant_view").Scan(&id).Error; err != nil || id != 42 {
		t.Fatalf("普通启动破坏旧表或其依赖，id=%d err=%v", id, err)
	}
}
