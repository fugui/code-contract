package models

import (
	"fmt"
	"log"
	"time"

	commonAuth "code-common/backend/auth"
	"code-common/backend/gormdb"
	"code-contract/config"

	"gorm.io/gorm"
)

// DB 模块全局 GORM 数据库连接句柄
var DB *gorm.DB

// BusinessTableNames 返回全部业务数据表名（按外键依赖拓扑倒序排列，排除 ModuleSetting 等全局配置表），
// 供 cmd/resetdb 与 scripts/seed-large-topology 等清表工具共用，作为单一真实源。
func BusinessTableNames() []string {
	return []string{
		InfraMockFixture{}.TableName(),
		ContractEventBinding{}.TableName(),
		ContractEventCatalog{}.TableName(),
		AgentEventPolicy{}.TableName(),
		PubsubObservationRecord{}.TableName(),
		ContractEventRecord{}.TableName(),
		ProductRemediationToken{}.TableName(),
		RemediationExecution{}.TableName(),
		RemediationItem{}.TableName(),
		RemediationPlan{}.TableName(),
		ProductCIToken{}.TableName(),
		ModuleProcessBinding{}.TableName(),
		ArchProfile{}.TableName(),
		AttributionJob{}.TableName(),
		DependencyDecision{}.TableName(),
		ProcessDependency{}.TableName(),
		ServicePlacement{}.TableName(),
		DiscoverySnapshot{}.TableName(),
		Notification{}.TableName(),
		BreakingChangeEvent{}.TableName(),
		MRCheckRun{}.TableName(),
		CheckViolation{}.TableName(),
		CheckReport{}.TableName(),
		VocabularyTerm{}.TableName(),
		CheckRule{}.TableName(),
		ProtoDocSymbol{}.TableName(),
		ProtoPipelineRun{}.TableName(),
		ProtoPublishRun{}.TableName(),
		ProtoPoolReconcileRun{}.TableName(),
		ProtoGovernanceConfig{}.TableName(),
		ProtoSyncJob{}.TableName(),
		ProtoImportOwner{}.TableName(),
		ProtoFileVersion{}.TableName(),
		ProtoFile{}.TableName(),
		GitProtoBundle{}.TableName(),
		GitRepo{}.TableName(),
		CIGateRun{}.TableName(),
		GoldenSuiteItem{}.TableName(),
		GoldenSuite{}.TableName(),
		TopologyLayout{}.TableName(),
		RpcRecord{}.TableName(),
		RecordingSession{}.TableName(),
		ReplayItem{}.TableName(),
		ReplayTask{}.TableName(),
		Process{}.TableName(),
		ModuleDependency{}.TableName(),
		ModuleService{}.TableName(),
		ServiceContract{}.TableName(),
		ArchProcess{}.TableName(),
		ArchProcessGroup{}.TableName(),
		ProtoOperation{}.TableName(),
		ProtoSchema{}.TableName(),
		Agent{}.TableName(),
		ContractCandidate{}.TableName(),
		VersionRepoOverride{}.TableName(),
		ProductVersion{}.TableName(),
	}
}

// OwnModels 返回 code-contract 自有业务模型（严禁在生产启动时迁移 Department/User/Repository/SysAuditLog/PlatformArchElement 等共享表）。
func OwnModels() []interface{} {
	return []interface{}{
		&ModuleSetting{},
		&ProductVersion{},
		&VersionRepoOverride{},
		&ContractCandidate{},
		&ArchProfile{},
		&ArchProcessGroup{},
		&ArchProcess{},
		&ModuleProcessBinding{},
		&ServiceContract{},
		&ModuleService{},
		&ModuleDependency{},
		&Agent{},
		&Process{},
		&GitRepo{},
		&GitProtoBundle{},
		&ProtoFile{},
		&ProtoFileVersion{},
		&ProtoImportOwner{},
		&ProtoSyncJob{},
		&ProtoGovernanceConfig{},
		&ProtoPoolReconcileRun{},
		&ProtoPublishRun{},
		&ProtoPipelineRun{},
		&BreakingChangeEvent{},
		&ProtoSchema{},
		&ProtoOperation{},
		&RecordingSession{},
		&ReplayTask{},
		&ReplayItem{},
		&GoldenSuite{},
		&GoldenSuiteItem{},
		&CIGateRun{},
		&TopologyLayout{},
		&ProtoDocSymbol{},
		&CheckRule{},
		&VocabularyTerm{},
		&CheckReport{},
		&CheckViolation{},
		&MRCheckRun{},
		&Notification{},
		&DiscoverySnapshot{},
		&ServicePlacement{},
		&ProcessDependency{},
		&DependencyDecision{},
		&AttributionJob{},
		&ProductCIToken{},
		&RemediationPlan{},
		&ProductRemediationToken{},
		&RemediationItem{},
		&RemediationExecution{},
		&InfraMockFixture{},
		&ContractEventCatalog{},
		&ContractEventBinding{},
		&AgentEventPolicy{},
	}
}

// SharedModels 返回平台共享模型（仅用于单测隔离库及独立 seed 工具，严禁用于生产启动 AutoMigrate）。
func SharedModels() []interface{} {
	return []interface{}{
		&Department{},
		&User{},
		&Repository{},
		&SysAuditLog{},
		&PlatformArchElement{},
	}
}

// InitDB 连接 PostgreSQL 数据库并执行自有表结构迁移与种子数据初始化
func InitDB() error {
	db, err := OpenDatabase()
	if err != nil {
		return fmt.Errorf("连接数据库失败: %w", err)
	}
	DB = db
	return setupWithDB(db, false, true)
}

// SetupWithDB 使用外部注入的 *gorm.DB 完成全量表迁移与默认种子初始化（仅供单元测试与种子脚本复用）
func SetupWithDB(db *gorm.DB) error {
	DB = db
	return setupWithDB(db, true, true)
}

// SetupAfterReset 在清空业务数据的事务内恢复自有表和内置数据，不迁移或写入平台共享表。
func SetupAfterReset(db *gorm.DB) error {
	return setupWithDB(db, false, false)
}

func setupWithDB(db *gorm.DB, migrateShared, seedAdmin bool) error {
	if !migrateShared {
		// 只迁移自有模型，避免 GORM 沿关联字段创建平台共享表。
		db = db.Session(&gorm.Session{})
		db.IgnoreRelationshipsWhenMigrating = true
	}

	// 0. ADR-36 §8.1: 幂等清理已废止的历史旧表
	if err := db.Exec(`DROP TABLE IF EXISTS contract_modules, contract_functional_groups, contract_subsystems, contract_mig_backups CASCADE;`).Error; err != nil {
		return fmt.Errorf("清理已废止历史表失败: %w", err)
	}

	// 0.1 ADR-26 (r4): AutoMigrate 收口 platform_repo_id NOT NULL 前先归并存量手工仓并归档孤儿记录
	if err := PreMigrateADR26R4Orphans(db); err != nil {
		return fmt.Errorf("预迁移存量 Git 仓库失败: %w", err)
	}

	// 1. 自动迁移表结构（生产环境仅迁移自有 contract_* 表，共享表由 code-bench 唯一归口管理）
	modelsToMigrate := OwnModels()
	if migrateShared {
		modelsToMigrate = append(SharedModels(), modelsToMigrate...)
	}
	if err := migratePoolSchema(db, modelsToMigrate); err != nil {
		return fmt.Errorf("迁移数据表及契约池索引失败: %w", err)
	}

	// 2. 初始化 contract_rpc_records 与 contract_event_records 物理分区母表与近期按日分区
	pm := &PartitionManager{}
	if err := pm.EnsureParentTable(db); err != nil {
		return fmt.Errorf("初始化 RPC 记录分区母表失败: %w", err)
	}
	now := time.Now()
	if _, err := pm.EnsurePartitionsRange(db, now.AddDate(0, 0, -1), now.AddDate(0, 0, 7)); err != nil {
		return fmt.Errorf("预建日常 RPC 记录分区子表失败: %w", err)
	}
	epm := &EventPartitionManager{}
	if err := epm.EnsureParentTable(db); err != nil {
		return fmt.Errorf("初始化契约事件分区母表失败: %w", err)
	}
	if _, err := epm.EnsurePartitionsRange(db, now.AddDate(0, 0, -1), now.AddDate(0, 0, 7)); err != nil {
		return fmt.Errorf("预建日常契约事件分区子表失败: %w", err)
	}
	opm := &PubsubObservationPartitionManager{}
	if err := opm.EnsureParentTable(db); err != nil {
		return fmt.Errorf("初始化 Pub/Sub 观测分区母表失败: %w", err)
	}
	if _, err := opm.EnsurePartitionsRange(db, now.AddDate(0, 0, -1), now.AddDate(0, 0, 7)); err != nil {
		return fmt.Errorf("预建日常 Pub/Sub 观测分区子表失败: %w", err)
	}

	// 3. 显式幂等创建关键业务部分唯一索引与检查约束
	procConstraintSQL := `
DO $$
BEGIN
    -- arch_processes 默认端口检查约束
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_arch_proc_port') THEN
        ALTER TABLE contract_arch_processes ADD CONSTRAINT chk_contract_arch_proc_port CHECK (default_listen_port >= 0 AND default_listen_port <= 65535);
    END IF;

    -- processes 物化有效端口检查约束
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_proc_eff_port') THEN
        ALTER TABLE contract_processes ADD CONSTRAINT chk_contract_proc_eff_port CHECK (effective_listen_port >= 0 AND effective_listen_port <= 65535);
    END IF;

    -- processes 覆盖端口检查约束
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_proc_override_port') THEN
        ALTER TABLE contract_processes ADD CONSTRAINT chk_contract_proc_override_port CHECK (override_listen_port IS NULL OR (override_listen_port >= 0 AND override_listen_port <= 65535));
    END IF;

    -- processes 预挂期望状态检查约束
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_proc_desired') THEN
        ALTER TABLE contract_processes ADD CONSTRAINT chk_contract_proc_desired CHECK (probe_desired_state IN ('ARMED','DISARMED'));
    END IF;
END $$;`
	if err := db.Exec(procConstraintSQL).Error; err != nil {
		return fmt.Errorf("更新进程端口检查约束失败: %w", err)
	}

	protoConstraintSQL := `
DO $$
BEGIN
    -- contract_proto_schemas 大小检查约束 (16MB = 16777216 字节)
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_proto_size') THEN
        ALTER TABLE contract_proto_schemas ADD CONSTRAINT chk_contract_proto_size CHECK (file_size > 0 AND file_size <= 16777216);
    END IF;

    -- contract_proto_schemas 分类检查约束
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_proto_category') THEN
        ALTER TABLE contract_proto_schemas ADD CONSTRAINT chk_contract_proto_category CHECK (category IN ('BASE_LIB', 'BUSINESS', 'GATEWAY'));
    END IF;

    -- contract_proto_schemas 资产来源类型检查约束 (M22 ADR-18 / M43 ADR-29)
    ALTER TABLE contract_proto_schemas DROP CONSTRAINT IF EXISTS chk_contract_proto_source_type;
    ALTER TABLE contract_proto_schemas ADD CONSTRAINT chk_contract_proto_source_type CHECK (source_type IN ('UPLOAD_PB', 'ONLINE_COMPILE', 'GIT_SYNC', 'GIT_MR_AUTO', 'GIT_PIPELINE'));

    -- contract_golden_suites 状态检查约束 (F-25, ADR-14)
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_golden_suite_status') THEN
        ALTER TABLE contract_golden_suites ADD CONSTRAINT chk_contract_golden_suite_status CHECK (status IN ('ACTIVE', 'ARCHIVED'));
    END IF;

    -- contract_topology_layouts 公私域、视图与归属组合检查约束 (F-04.3, ADR-15)
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_topo_layout_scope') THEN
        ALTER TABLE contract_topology_layouts ADD CONSTRAINT chk_contract_topo_layout_scope CHECK (scope IN ('SHARED','PRIVATE'));
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_topo_layout_view') THEN
        ALTER TABLE contract_topology_layouts ADD CONSTRAINT chk_contract_topo_layout_view CHECK (view IN ('LOGICAL','PHYSICAL'));
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_topo_layout_owner') THEN
        ALTER TABLE contract_topology_layouts ADD CONSTRAINT chk_contract_topo_layout_owner
            CHECK ((scope = 'SHARED' AND owner_id IS NULL AND focus_scope = 'GLOBAL' AND is_default = false)
                OR (scope = 'PRIVATE' AND owner_id IS NOT NULL));
    END IF;

    -- contract_proto_doc_symbols 符号类型检查约束 (F-18, M23)
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_pdoc_kind') THEN
        ALTER TABLE contract_proto_doc_symbols ADD CONSTRAINT chk_contract_pdoc_kind
            CHECK (symbol_kind IN ('SERVICE','METHOD','MESSAGE','ENUM'));
    END IF;
END $$;`
	if err := db.Exec(protoConstraintSQL).Error; err != nil {
		return fmt.Errorf("更新描述集检查约束失败: %w", err)
	}

	contractConstraintSQL := `
DO $$
BEGIN
    -- 1. contract_service_contracts 提供模式检查约束 (ADR-16 §3.2)
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_svc_contract_mode') THEN
        ALTER TABLE contract_service_contracts ADD CONSTRAINT chk_contract_svc_contract_mode CHECK (provide_mode IN ('MULTI_IMPL'));
    END IF;

    -- 2. contract_module_services 契约实现与自定义运行期服务名约束 (ADR-16 v2.0)
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_mod_svc_contract_impl') THEN
        ALTER TABLE contract_module_services ADD CONSTRAINT chk_contract_mod_svc_contract_impl CHECK ((contract_id IS NULL AND impl_key = '') OR (contract_id IS NOT NULL AND impl_key <> ''));
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_mod_svc_custom_name') THEN
        ALTER TABLE contract_module_services ADD CONSTRAINT chk_contract_mod_svc_custom_name CHECK (contract_id IS NOT NULL OR is_custom_service_name = false);
    END IF;

    -- 3. contract_module_dependencies 内部实现/分发契约/外部三选一检查约束 (ADR-16 §3.5)
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_dep_target_xor') THEN
        ALTER TABLE contract_module_dependencies ADD CONSTRAINT chk_contract_dep_target_xor CHECK (num_nonnulls(service_id, contract_id) + (CASE WHEN is_external THEN 1 ELSE 0 END) = 1);
    END IF;

    -- 4. 数据一致性校准：依据与关联契约服务名是否一致修正 is_custom_service_name 标记
    UPDATE contract_module_services ms
    SET is_custom_service_name = (ms.service_name <> sc.service_name)
    FROM contract_service_contracts sc
    WHERE ms.contract_id = sc.id
      AND ms.is_custom_service_name IS DISTINCT FROM (ms.service_name <> sc.service_name);
END $$;`
	if err := db.Exec(contractConstraintSQL).Error; err != nil {
		return fmt.Errorf("更新多实现服务契约检查约束失败: %w", err)
	}

	partialIndexes := []string{
		`DO $$
DECLARE
    idx_name text;
BEGIN
    FOREACH idx_name IN ARRAY ARRAY[
        'uk_contract_proto_active_name',
        'uk_contract_active_proto_op',
        'uk_contract_golden_suite_code',
        'uk_contract_topo_layout_shared',
        'uk_contract_topo_layout_private_name',
        'uk_contract_topo_layout_private_default',
        'uk_contract_mod_svc_name_excl',
        'uk_contract_subsystems_code',
        'uk_contract_agents_name',
        'uk_contract_arch_pgrp_code',
        'uk_contract_arch_pgrp_name',
        'uk_contract_arch_proc_code',
        'uk_contract_svc_contract_name',
        'uk_contract_git_bundle_target',
        'uk_contract_import_owner_path',
        'uk_contract_proto_name_ver',
        'idx_contract_arch_proc_fp',
        'idx_contract_mod_svc_unclaimed'
    ] LOOP
        IF EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = idx_name AND indexdef NOT LIKE '%product_id%') THEN
            EXECUTE format('DROP INDEX IF EXISTS %I', idx_name);
        END IF;
    END LOOP;
END $$;`,

		`CREATE INDEX IF NOT EXISTS idx_contract_proto_schemas_cat_active ON contract_proto_schemas (product_id, category, is_active);`,
		`DO $$
DECLARE
    proc_idx text;
BEGIN
    FOREACH proc_idx IN ARRAY ARRAY[
        'uk_contract_proc_agent_port',
        'uk_contract_proc_agent_arch'
    ] LOOP
        IF EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = proc_idx AND indexdef NOT LIKE '%csg_endpoint%') THEN
            EXECUTE format('DROP INDEX IF EXISTS %I', proc_idx);
        END IF;
    END LOOP;
END $$;`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_proc_agent_port ON contract_processes (agent_id, csg_endpoint, effective_listen_port) WHERE effective_listen_port > 0;`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_proc_agent_arch ON contract_processes (agent_id, csg_endpoint, arch_process_id);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_golden_suite_code ON contract_golden_suites (product_id, code);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_golden_item_order ON contract_golden_suite_items (suite_id, order_no);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_replay_task_seq ON contract_replay_items (task_id, seq_no);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_topo_layout_shared ON contract_topology_layouts (product_id, view) WHERE scope = 'SHARED';`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_topo_layout_private_name ON contract_topology_layouts (product_id, owner_id, view, name) WHERE scope = 'PRIVATE';`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_topo_layout_private_default ON contract_topology_layouts (product_id, owner_id, view, focus_scope) WHERE scope = 'PRIVATE' AND is_default;`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_mod_svc_name_excl ON contract_module_services (product_id, service_name) WHERE contract_id IS NULL OR is_custom_service_name = true;`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_mod_svc_contract_impl ON contract_module_services (contract_id, impl_key) WHERE contract_id IS NOT NULL;`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_mod_svc_contract_mod ON contract_module_services (contract_id, module_element_id) WHERE contract_id IS NOT NULL;`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_dep_consumer_contract ON contract_module_dependencies (consumer_element_id, contract_id) WHERE contract_id IS NOT NULL;`,
		`DROP INDEX IF EXISTS uk_contract_eb_ver_topic_op;`,
		`DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_name = 'contract_event_bindings'
          AND column_name = 'entry_operation'
          AND character_maximum_length IS NOT NULL
          AND character_maximum_length < 512
    ) THEN
        ALTER TABLE contract_event_bindings ALTER COLUMN entry_operation TYPE varchar(512);
    END IF;
END $$;`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_event_scope ON contract_event_bindings (product_id, version_id, topic, entry_service_name, entry_operation, COALESCE(publisher_process_id,0), COALESCE(subscriber_process_id,0));`,
		`CREATE INDEX IF NOT EXISTS idx_contract_pdoc_schema_kind ON contract_proto_doc_symbols (schema_id, symbol_kind);`,
		`DROP INDEX IF EXISTS idx_contract_pdoc_fts;`,
		`DROP INDEX IF EXISTS idx_contract_pdoc_fields_gin;`,
		`DROP INDEX IF EXISTS idx_contract_pdoc_err_gin;`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_pfile_bundle_path ON contract_proto_files (bundle_id, file_path) WHERE is_deleted = false;`,
		`CREATE INDEX IF NOT EXISTS idx_contract_pfile_active_cat_path ON contract_proto_files (file_path, category) WHERE is_deleted = false;`,
		`DO $$
BEGIN
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_git_repo_provider') THEN
		ALTER TABLE contract_git_repos ADD CONSTRAINT chk_contract_git_repo_provider CHECK (provider IN ('GITLAB','GITHUB','GITEA','GENERIC'));
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_git_repo_auth_type') THEN
		ALTER TABLE contract_git_repos ADD CONSTRAINT chk_contract_git_repo_auth_type CHECK (auth_type IN ('NONE','TOKEN','SSH_KEY'));
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_git_repo_sync_mode') THEN
		ALTER TABLE contract_git_repos ADD CONSTRAINT chk_contract_git_repo_sync_mode CHECK (sync_mode IN ('WEBHOOK','POLL','MANUAL'));
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_git_bundle_category') THEN
		ALTER TABLE contract_git_proto_bundles ADD CONSTRAINT chk_contract_git_bundle_category CHECK (category IN ('BASE_LIB','BUSINESS','GATEWAY'));
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_git_bundle_mr_publish') THEN
		ALTER TABLE contract_git_proto_bundles ADD CONSTRAINT chk_contract_git_bundle_mr_publish CHECK (mr_auto_publish IN ('DISABLED','DRAFT_ONLY','AUTO_ACTIVATE'));
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_replay_csg_strategy') THEN
		ALTER TABLE contract_replay_tasks ADD CONSTRAINT chk_contract_replay_csg_strategy CHECK (csg_strategy IN ('PASSTHROUGH','CLIENT_INJECT','PUB_STUB','MOCK_SERVER'));
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_git_bundles_repo') THEN
		ALTER TABLE contract_git_proto_bundles ADD CONSTRAINT fk_contract_git_bundles_repo FOREIGN KEY (git_repo_id) REFERENCES contract_git_repos(id) ON DELETE CASCADE;
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_proto_files_repo') THEN
		ALTER TABLE contract_proto_files ADD CONSTRAINT fk_contract_proto_files_repo FOREIGN KEY (git_repo_id) REFERENCES contract_git_repos(id) ON DELETE CASCADE;
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_proto_files_bundle') THEN
		ALTER TABLE contract_proto_files ADD CONSTRAINT fk_contract_proto_files_bundle FOREIGN KEY (bundle_id) REFERENCES contract_git_proto_bundles(id) ON DELETE CASCADE;
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_proto_file_versions_file') THEN
		ALTER TABLE contract_proto_file_versions ADD CONSTRAINT fk_contract_proto_file_versions_file FOREIGN KEY (proto_file_id) REFERENCES contract_proto_files(id) ON DELETE CASCADE;
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_proto_files_latest_ver') THEN
		ALTER TABLE contract_proto_files ADD CONSTRAINT fk_contract_proto_files_latest_ver FOREIGN KEY (latest_version_id) REFERENCES contract_proto_file_versions(id) ON DELETE SET NULL;
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_proto_schemas_git_repo') THEN
		ALTER TABLE contract_proto_schemas ADD CONSTRAINT fk_contract_proto_schemas_git_repo FOREIGN KEY (git_repo_id) REFERENCES contract_git_repos(id) ON DELETE SET NULL;
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_proto_schemas_source_bundle') THEN
		ALTER TABLE contract_proto_schemas ADD CONSTRAINT fk_contract_proto_schemas_source_bundle FOREIGN KEY (source_bundle_id) REFERENCES contract_git_proto_bundles(id) ON DELETE SET NULL;
	END IF;
END $$;`,
	}
	for _, idxSQL := range partialIndexes {
		if err := db.Exec(idxSQL).Error; err != nil {
			return fmt.Errorf("创建部分唯一索引失败: %w", err)
		}
	}

	// 描述集 proto_file_count 与 service_count 幂等统计校准
	backfillSQL := `
UPDATE contract_proto_schemas 
SET proto_file_count = jsonb_array_length(proto_files) 
WHERE proto_file_count = 0 
  AND proto_files IS NOT NULL 
  AND jsonb_typeof(proto_files) = 'array' 
  AND jsonb_array_length(proto_files) > 0;

UPDATE contract_proto_schemas 
SET service_count = sub.cnt
FROM (
    SELECT schema_id, COUNT(DISTINCT service_name) AS cnt
    FROM contract_proto_operations
    GROUP BY schema_id
) sub
WHERE contract_proto_schemas.id = sub.schema_id 
  AND contract_proto_schemas.service_count = 0;
`
	if err := db.Exec(backfillSQL).Error; err != nil {
		return fmt.Errorf("回填描述集统计计数失败: %w", err)
	}

	// 幂等补齐复合索引 idx_contract_rr_session_req_ns (ADR-12, M13)
	if err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_contract_rr_session_req_ns ON contract_rpc_records (session_id, req_captured_at_ns, id)`).Error; err != nil {
		log.Printf("[models] 提示: 创建复合索引 idx_contract_rr_session_req_ns: %v", err)
	}

	// 回填文档符号 search_text 并尝试安装 pg_trgm 三元组 GIN 索引（缺扩展权限时自动降级跳过）
	pdocSearchSQL := `
UPDATE contract_proto_doc_symbols
SET search_text = LOWER(concat_ws(' ', full_name, short_name, summary, leading_comments, trailing_comments, owner_tag, deprecation_reason, error_codes_json::text, fields_meta_json::text))
WHERE search_text = '';

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'pg_trgm') THEN
        CREATE EXTENSION IF NOT EXISTS pg_trgm;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'pg_trgm') THEN
        CREATE INDEX IF NOT EXISTS idx_contract_pdoc_search_trgm
            ON contract_proto_doc_symbols USING gin (search_text gin_trgm_ops);
    END IF;
EXCEPTION WHEN insufficient_privilege OR undefined_file OR feature_not_supported THEN
    NULL;
END $$;`
	if err := db.Exec(pdocSearchSQL).Error; err != nil {
		log.Printf("[models] 提示: 初始化文档检索索引未完成: %v", err)
	}

	// 4. 显式创建外键约束（由于工作区基础库默认配置 DisableForeignKeyConstraintWhenMigrating，此处补充自有表内部权威外键；严禁向 architecture_elements 建跨库物理外键）
	fkSQL := `
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_dep_service') THEN
        ALTER TABLE contract_module_dependencies
        ADD CONSTRAINT fk_contract_dep_service
        FOREIGN KEY (service_id) REFERENCES contract_module_services(id)
        ON UPDATE CASCADE ON DELETE RESTRICT;
    END IF;
    IF EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'fk_contract_arch_proc_group' AND confdeltype <> 'n'
    ) THEN
        ALTER TABLE contract_arch_processes DROP CONSTRAINT fk_contract_arch_proc_group;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_arch_proc_group') THEN
        ALTER TABLE contract_arch_processes
        ADD CONSTRAINT fk_contract_arch_proc_group
        FOREIGN KEY (group_id) REFERENCES contract_arch_process_groups(id)
        ON UPDATE CASCADE ON DELETE SET NULL;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_proc_agent') THEN
        ALTER TABLE contract_processes
        ADD CONSTRAINT fk_contract_proc_agent
        FOREIGN KEY (agent_id) REFERENCES contract_agents(id)
        ON UPDATE CASCADE ON DELETE RESTRICT;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_proc_arch') THEN
        ALTER TABLE contract_processes
        ADD CONSTRAINT fk_contract_proc_arch
        FOREIGN KEY (arch_process_id) REFERENCES contract_arch_processes(id)
        ON UPDATE CASCADE ON DELETE RESTRICT;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_agents_fallback') THEN
        ALTER TABLE contract_agents
        ADD CONSTRAINT fk_contract_agents_fallback
        FOREIGN KEY (fallback_agent_id) REFERENCES contract_agents(id)
        ON UPDATE CASCADE ON DELETE SET NULL;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_proto_op_schema') THEN
        ALTER TABLE contract_proto_operations
        ADD CONSTRAINT fk_contract_proto_op_schema
        FOREIGN KEY (schema_id) REFERENCES contract_proto_schemas(id)
        ON UPDATE CASCADE ON DELETE CASCADE;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_pdoc_schema') THEN
        ALTER TABLE contract_proto_doc_symbols
        ADD CONSTRAINT fk_contract_pdoc_schema
        FOREIGN KEY (schema_id) REFERENCES contract_proto_schemas(id)
        ON UPDATE CASCADE ON DELETE CASCADE;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_replay_task_session') THEN
        ALTER TABLE contract_replay_tasks
        ADD CONSTRAINT fk_contract_replay_task_session
        FOREIGN KEY (session_id) REFERENCES contract_recording_sessions(id)
        ON UPDATE CASCADE ON DELETE SET NULL;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_golden_suites_arch_proc') THEN
        ALTER TABLE contract_golden_suites
        ADD CONSTRAINT fk_contract_golden_suites_arch_proc
        FOREIGN KEY (arch_process_id) REFERENCES contract_arch_processes(id)
        ON UPDATE CASCADE ON DELETE RESTRICT;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_golden_suite_items_suite') THEN
        ALTER TABLE contract_golden_suite_items
        ADD CONSTRAINT fk_contract_golden_suite_items_suite
        FOREIGN KEY (suite_id) REFERENCES contract_golden_suites(id)
        ON UPDATE CASCADE ON DELETE CASCADE;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_replay_task_suite') THEN
        ALTER TABLE contract_replay_tasks
        ADD CONSTRAINT fk_contract_replay_task_suite
        FOREIGN KEY (golden_suite_id) REFERENCES contract_golden_suites(id)
        ON UPDATE CASCADE ON DELETE SET NULL;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_replay_item_suite_item') THEN
        ALTER TABLE contract_replay_items
        ADD CONSTRAINT fk_contract_replay_item_suite_item
        FOREIGN KEY (suite_item_id) REFERENCES contract_golden_suite_items(id)
        ON UPDATE CASCADE ON DELETE SET NULL;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_replay_task_arch_proc') THEN
        ALTER TABLE contract_replay_tasks
        ADD CONSTRAINT fk_contract_replay_task_arch_proc
        FOREIGN KEY (arch_process_id) REFERENCES contract_arch_processes(id)
        ON UPDATE CASCADE ON DELETE RESTRICT;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_replay_task_src_proc') THEN
        ALTER TABLE contract_replay_tasks
        ADD CONSTRAINT fk_contract_replay_task_src_proc
        FOREIGN KEY (source_process_id) REFERENCES contract_processes(id)
        ON UPDATE CASCADE ON DELETE SET NULL;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_replay_task_tgt_proc') THEN
        ALTER TABLE contract_replay_tasks
        ADD CONSTRAINT fk_contract_replay_task_tgt_proc
        FOREIGN KEY (target_process_id) REFERENCES contract_processes(id)
        ON UPDATE CASCADE ON DELETE SET NULL;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_replay_task_item') THEN
        ALTER TABLE contract_replay_items
        ADD CONSTRAINT fk_contract_replay_task_item
        FOREIGN KEY (task_id) REFERENCES contract_replay_tasks(id)
        ON UPDATE CASCADE ON DELETE CASCADE;
    END IF;
END $$;
`
	if err := db.Exec(fkSQL).Error; err != nil {
		return fmt.Errorf("创建外键完整性约束失败: %w", err)
	}

	// 5. 确保独立运行模式下至少存在一个默认管理员账号（生产不迁移共享 users 表时若存在则检查）
	if seedAdmin && db.Migrator().HasTable(&User{}) {
		if err := commonAuth.EnsureSeedAdmin(db, config.AdminRole); err != nil {
			log.Printf("[%s] 提示: 初始化默认管理员账号未完成: %v", config.ServiceName, err)
		}
	}

	// 6. 初始化治理参数种子数据
	if err := seedDefaultSettings(db); err != nil {
		log.Printf("[%s] 提示: 初始化模块配置参数种子未完成: %v", config.ServiceName, err)
	}

	if err := ensureLinterConstraints(db); err != nil {
		return fmt.Errorf("初始化静态检查约束失败: %w", err)
	}
	if err := ensureM26MRGateAndNotificationConstraints(db); err != nil {
		return fmt.Errorf("初始化 M26 MR 门禁与通知约束失败: %w", err)
	}
	if err := ensureBreakingChangeEventConstraints(db); err != nil {
		return fmt.Errorf("初始化破坏性变更审计约束失败: %w", err)
	}
	if err := ensureCIGateRunConstraints(db); err != nil {
		return fmt.Errorf("初始化 CI 门禁流水约束失败: %w", err)
	}
	if err := ensureM30aDiscoveryConstraints(db); err != nil {
		return fmt.Errorf("初始化 M30a 现网发现快照约束失败: %w", err)
	}
	if err := ensureM30bSchemaAndConstraints(db); err != nil {
		return fmt.Errorf("初始化 M30b 物理/逻辑双态约束失败: %w", err)
	}
	if err := ensureADR36ArchProfileConstraints(db); err != nil {
		return fmt.Errorf("初始化 ADR-36 架构扩展与 N:M 绑定约束失败: %w", err)
	}
	if err := ensureADR35RemediationConstraints(db); err != nil {
		return fmt.Errorf("初始化 ADR-35 业务仓源码整改控制面约束失败: %w", err)
	}
	if err := ensureADR26SchemaAndBackfill(db); err != nil {
		return fmt.Errorf("初始化 ADR-26 跨仓流水线约束与存量回填失败: %w", err)
	}
	if err := ensureADR38ProtoOwnershipConstraints(db); err != nil {
		return fmt.Errorf("初始化 ADR-38 Proto 归属物化约束失败: %w", err)
	}
	if err := ensureADR39CaseMutationConstraints(db); err != nil {
		return fmt.Errorf("初始化 ADR-39 用例变异与断言约束失败: %w", err)
	}
	if err := ensureADR46Constraints(db); err != nil {
		return fmt.Errorf("初始化 ADR-46 事件目录与绑定四态约束失败: %w", err)
	}
	depSourceSQL := `
UPDATE contract_module_dependencies SET dep_source = 'MANUAL' WHERE dep_source IS NULL OR dep_source = '';
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_dep_source') THEN
        ALTER TABLE contract_module_dependencies ADD CONSTRAINT chk_contract_dep_source CHECK (dep_source IN ('MANUAL','AUTO_CSG_SYNTH','AUTO_RPC_ATTR'));
    END IF;
END $$;`
	if err := db.Exec(depSourceSQL).Error; err != nil {
		return fmt.Errorf("初始化 ADR-38 ModuleDependency.dep_source 约束失败: %w", err)
	}
	if err := pm.EnsureArchProcessPartitionIndexes(db); err != nil {
		return fmt.Errorf("初始化 M30b RPC 记录分区物理归因索引失败: %w", err)
	}
	if err := EnsureBuiltinCheckRules(db); err != nil {
		return fmt.Errorf("初始化内置静态检查规则失败: %w", err)
	}
	if err := EnsureBuiltinVocabularyTerms(db); err != nil {
		return fmt.Errorf("初始化基础标准词库失败: %w", err)
	}
	if err := ensureM24DefaultSettings(db); err != nil {
		log.Printf("[%s] 提示: 初始化 M24 安全/LLM 默认参数未完成: %v", config.ServiceName, err)
	}
	if err := ensureM30aDefaultSettings(db); err != nil {
		log.Printf("[%s] 提示: 初始化 M30a 现网发现默认参数未完成: %v", config.ServiceName, err)
	}
	if err := ensureM30bDefaultSettings(db); err != nil {
		log.Printf("[%s] 提示: 初始化 M30b 物理/逻辑解耦默认参数未完成: %v", config.ServiceName, err)
	}
	if err := ensureADR46DefaultSettings(db); err != nil {
		log.Printf("[%s] 提示: 初始化 ADR-46 观测保留期默认参数未完成: %v", config.ServiceName, err)
	}

	return nil
}

// EnsureDefaultSettings 幂等恢复模块运行参数与 M24/M30a/M30b/ADR-46 默认配置项
func EnsureDefaultSettings(db *gorm.DB) error {
	if err := seedDefaultSettings(db); err != nil {
		return fmt.Errorf("初始化默认运行参数失败: %w", err)
	}
	if err := ensureM24DefaultSettings(db); err != nil {
		return fmt.Errorf("初始化 M24 安全/LLM 默认参数失败: %w", err)
	}
	if err := ensureM30aDefaultSettings(db); err != nil {
		return fmt.Errorf("初始化 M30a 现网发现默认参数未完成: %w", err)
	}
	if err := ensureM30bDefaultSettings(db); err != nil {
		return fmt.Errorf("初始化 M30b 物理/逻辑解耦默认参数未完成: %w", err)
	}
	if err := ensureADR46DefaultSettings(db); err != nil {
		return fmt.Errorf("初始化 ADR-46 观测保留期默认参数未完成: %w", err)
	}
	return nil
}

func ensureADR46Constraints(db *gorm.DB) error {
	sqls := []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_ec_exact_topic ON contract_event_catalogs (product_id, version_id, topic) WHERE is_dynamic = false;`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_ec_dynamic_pattern ON contract_event_catalogs (product_id, version_id, topic_pattern) WHERE is_dynamic = true;`,
		`DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_ec_topic_xor') THEN
        ALTER TABLE contract_event_catalogs ADD CONSTRAINT chk_contract_ec_topic_xor
            CHECK ((is_dynamic = false AND topic <> '' AND topic_pattern = '') OR (is_dynamic = true AND topic_pattern <> '' AND topic = ''));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_ec_payload_format') THEN
        ALTER TABLE contract_event_catalogs ADD CONSTRAINT chk_contract_ec_payload_format
            CHECK (payload_format IN ('PROTOBUF','C_STRUCT','RAW_BYTES'));
    END IF;
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_name = 'contract_event_bindings' AND column_name = 'correlation_offset' AND is_nullable = 'NO'
    ) THEN
        ALTER TABLE contract_event_bindings ALTER COLUMN correlation_offset DROP NOT NULL;
    END IF;
    ALTER TABLE contract_event_bindings ALTER COLUMN correlation_offset DROP DEFAULT;
    UPDATE contract_event_bindings
    SET status = CASE WHEN enabled THEN 'ENABLED' ELSE 'DISABLED' END
    WHERE status = '' OR (status = 'ENABLED' AND enabled = false);
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_eb_status') THEN
        ALTER TABLE contract_event_bindings ADD CONSTRAINT chk_contract_eb_status
            CHECK (status IN ('DRAFT','ENABLED','DISABLED'));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_eb_catalog') THEN
        ALTER TABLE contract_event_bindings
        ADD CONSTRAINT fk_contract_eb_catalog
        FOREIGN KEY (catalog_id) REFERENCES contract_event_catalogs(id)
        ON UPDATE CASCADE ON DELETE SET NULL;
    END IF;
END $$;`,
	}
	for _, stmt := range sqls {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

func ensureADR46DefaultSettings(db *gorm.DB) error {
	var cnt int64
	if err := db.Model(&ModuleSetting{}).Where("setting_key = ?", "pubsub_observation_retention_days").Count(&cnt).Error; err != nil {
		return err
	}
	if cnt == 0 {
		return db.Create(&ModuleSetting{
			SettingKey:  "pubsub_observation_retention_days",
			SettingVal:  "7",
			Description: "Pub/Sub 盲录观测记录物理分区保留天数（独立于契约事件 30 天，默认 7 天自动 DROP）",
			UpdatedBy:   "system",
		}).Error
	}
	return nil
}

func seedDefaultSettings(db *gorm.DB) error {
	var settingCount int64
	if err := db.Model(&ModuleSetting{}).Count(&settingCount).Error; err != nil {
		return err
	}
	if settingCount == 0 {
		defaultSettings := []ModuleSetting{
			{
				SettingKey:  "rpc_record_retention_days",
				SettingVal:  "30",
				Description: "RPC 记录物理分区保留天数（超出自动执行 DROP TABLE 销毁）",
				UpdatedBy:   "system",
			},
			{
				SettingKey:  "default_max_frames",
				SettingVal:  "100000",
				Description: "录制任务默认单批次最大捕获帧数上限",
				UpdatedBy:   "system",
			},
			{
				SettingKey:  "default_max_duration_sec",
				SettingVal:  "1800",
				Description: "录制任务默认单批次最大录制时长（秒）",
				UpdatedBy:   "system",
			},
			{
				SettingKey:  "default_max_frame_bytes",
				SettingVal:  "4194304",
				Description: "单帧报文截断排空阈值（字节，默认 4MB）",
				UpdatedBy:   "system",
			},
			{
				SettingKey:  "default_probe_desired_state_shared",
				SettingVal:  "ARMED",
				Description: "公共环境 Agent 挂载进程默认预挂探针期望状态 (ARMED/DISARMED)",
				UpdatedBy:   "system",
			},
			{
				SettingKey:  "default_probe_desired_state_private",
				SettingVal:  "ARMED",
				Description: "个人环境 Agent 挂载进程默认预挂探针期望状态 (ARMED/DISARMED)",
				UpdatedBy:   "system",
			},
		}
		if err := db.Create(&defaultSettings).Error; err != nil {
			return err
		}
	}
	return nil
}

// OpenDatabase 仅连接数据库，允许本地重置先清空旧数据再初始化自有表。
func OpenDatabase() (*gorm.DB, error) {
	return gormdb.Connect(config.AppConfig.Database, gormdb.Options{ServiceName: config.ServiceName})
}

func migratePoolSchema(db *gorm.DB, modelsToMigrate []interface{}) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := suspendPoolViews(tx); err != nil {
			return err
		}
		if err := preparePoolIndexes(tx); err != nil {
			return err
		}
		if err := tx.AutoMigrate(modelsToMigrate...); err != nil {
			return err
		}
		if err := ensureProductVersionConstraints(tx); err != nil {
			return err
		}
		if err := enforcePoolRelations(tx); err != nil {
			return fmt.Errorf("安装契约池约束失败，请检查是否存在未分配版本的旧数据: %w", err)
		}
		return installPoolViews(tx)
	})
}
