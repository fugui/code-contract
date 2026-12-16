package models

import (
	"errors"
	"fmt"

	"gorm.io/gorm"
)

var poolTables = []string{"git_repos", "git_proto_bundles", "proto_governance_configs", "proto_import_owners", "proto_schemas", "proto_operations", "proto_sync_jobs", "proto_pool_reconcile_runs", "proto_publish_runs", "proto_pipeline_runs", "remediation_plans", "check_reports", "breaking_change_events", "mr_check_runs", "ci_gate_runs", "pool_candidates"}
var jobTables = []string{"proto_sync_jobs", "proto_pool_reconcile_runs", "proto_publish_runs", "proto_pipeline_runs", "mr_check_runs", "ci_gate_runs"}

// CountPoolJobs 统计指定产品或版本当前正在运行的流水线、门禁与同步任务数量。
func CountPoolJobs(db *gorm.DB, pid, vid uint) (int64, error) {
	var total int64
	for _, name := range jobTables {
		status := "status"
		if name == "ci_gate_runs" {
			status = "gate_status"
		}
		states := []string{"RUNNING"}
		if name == "mr_check_runs" {
			states = append(states, "PENDING")
		}
		q := db.Table("contract_"+name).Where(status+" IN ?", states)
		if pid != 0 {
			q = q.Where("product_id=?", pid)
		}
		if vid != 0 {
			q = q.Where("version_id=?", vid)
		}
		var n int64
		if err := q.Count(&n).Error; err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}

// protectPoolWrites 确保多版本契约池的唯一约束、表级检查约束、外键约束及隔离视图在建表与重启后始终就绪。
func protectPoolWrites(tx *gorm.DB) error {
	if err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_pool_platform_coalesce ON contract_git_repos (COALESCE(product_id, 0), version_id, platform_repo_id)`).Error; err != nil {
		return err
	}
	if err := tx.Exec(`DO $$ BEGIN
 IF NOT EXISTS(SELECT FROM pg_constraint WHERE conname='uk_contract_git_repo_platform') THEN
  DROP INDEX IF EXISTS uk_contract_git_repo_platform;
  ALTER TABLE contract_git_repos ADD CONSTRAINT uk_contract_git_repo_platform UNIQUE(product_id,version_id,platform_repo_id);
 END IF;
 END $$`).Error; err != nil {
		return err
	}
	for _, name := range poolTables {
		stmt := fmt.Sprintf(`ALTER TABLE contract_%[1]s DROP CONSTRAINT IF EXISTS chk_pool_%[1]s,
 ADD CONSTRAINT chk_pool_%[1]s CHECK((COALESCE(product_id,0)=0 AND COALESCE(version_id,0)=0) OR (COALESCE(product_id,0)>0 AND COALESCE(version_id,0)>0))`, name)
		if err := tx.Exec(stmt).Error; err != nil {
			return err
		}
	}
	if err := enforcePoolRelations(tx); err != nil {
		return err
	}
	return installPoolViews(tx)
}

func enforcePoolRelations(tx *gorm.DB) error {
	for _, stmt := range []string{
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_current_file ON contract_proto_file_versions(proto_file_id)",
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_current_content_ref ON contract_proto_file_versions(id,proto_file_id)",
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_repo_version_ref ON contract_git_repos(id,version_id)",
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_bundle_version_ref ON contract_git_proto_bundles(id,git_repo_id,version_id)",
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_file_bundle_ref ON contract_git_proto_bundles(id,git_repo_id)",
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_schema_version_ref ON contract_proto_schemas(id,version_id)",
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_schema_current ON contract_proto_schemas(product_id,version_id,name) WHERE version_id>0",
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_pgov_current ON contract_proto_governance_configs(product_id,version_id) WHERE is_active AND version_id>0",
	} {
		if err := tx.Exec(stmt).Error; err != nil {
			return err
		}
	}
	for _, table := range poolTables {
		// 仅在首次安装 fk_pool_* 时将无归属的历史记录 version_id 置为 NULL，避免已挂触发器的表在二次启动时触发 55006。
		if err := tx.Exec(fmt.Sprintf(`DO $$ BEGIN
   IF NOT EXISTS(SELECT FROM pg_constraint WHERE conname='fk_pool_%[1]s') THEN
    UPDATE contract_%[1]s SET version_id=NULL WHERE COALESCE(product_id,0)=0 AND version_id=0;
    ALTER TABLE contract_%[1]s ADD CONSTRAINT fk_pool_%[1]s FOREIGN KEY(product_id,version_id) REFERENCES contract_product_versions(product_id,id);
   END IF;
   END $$`, table)).Error; err != nil {
			return err
		}
	}
	return tx.Exec(`DO $$ BEGIN
   IF NOT EXISTS(SELECT FROM pg_constraint WHERE conname='fk_contract_content_pointer') THEN
 ALTER TABLE contract_proto_files ADD CONSTRAINT fk_contract_content_pointer FOREIGN KEY(latest_version_id,id) REFERENCES contract_proto_file_versions(id,proto_file_id) DEFERRABLE INITIALLY DEFERRED;
 END IF;
 IF NOT EXISTS(SELECT FROM pg_constraint WHERE conname='fk_contract_repo_bundle_pool') THEN
    ALTER TABLE contract_git_proto_bundles ADD CONSTRAINT fk_contract_repo_bundle_pool FOREIGN KEY(git_repo_id,version_id) REFERENCES contract_git_repos(id,version_id) DEFERRABLE INITIALLY DEFERRED;
    ALTER TABLE contract_proto_files ADD CONSTRAINT fk_contract_repo_file_pool FOREIGN KEY(bundle_id,git_repo_id) REFERENCES contract_git_proto_bundles(id,git_repo_id) DEFERRABLE INITIALLY DEFERRED;
    ALTER TABLE contract_proto_import_owners ADD CONSTRAINT fk_contract_owner_bundle_pool FOREIGN KEY(owner_bundle_id,owner_git_repo_id,version_id) REFERENCES contract_git_proto_bundles(id,git_repo_id,version_id) DEFERRABLE INITIALLY DEFERRED;
    ALTER TABLE contract_proto_schemas ADD CONSTRAINT fk_contract_source_bundle_pool FOREIGN KEY(source_bundle_id,git_repo_id,version_id) REFERENCES contract_git_proto_bundles(id,git_repo_id,version_id) DEFERRABLE INITIALLY DEFERRED;
    ALTER TABLE contract_proto_operations ADD CONSTRAINT fk_contract_operation_pool FOREIGN KEY(schema_id,version_id) REFERENCES contract_proto_schemas(id,version_id) DEFERRABLE INITIALLY DEFERRED;
    ALTER TABLE contract_proto_doc_symbols ADD CONSTRAINT fk_contract_doc_pool FOREIGN KEY(schema_id,version_id) REFERENCES contract_proto_schemas(id,version_id) DEFERRABLE INITIALLY DEFERRED;
    ALTER TABLE contract_remediation_plans ADD CONSTRAINT fk_contract_plan_repo_pool FOREIGN KEY(git_repo_id,version_id) REFERENCES contract_git_repos(id,version_id) DEFERRABLE INITIALLY DEFERRED;
    ALTER TABLE contract_agents ADD CONSTRAINT fk_contract_agent_pool FOREIGN KEY(product_id,bound_version_id) REFERENCES contract_product_versions(product_id,id);
   END IF;
  END $$`).Error
}

const scopeKey = "code-contract:version"

func PoolID(db *gorm.DB) uint {
	if db == nil {
		return 0
	}
	value, _ := db.Get(scopeKey)
	id, _ := value.(uint)
	return id
}

// WithPool 以版本全局主键约束所有契约表和从表，包括原生 SQL、子查询和关联加载。
// SET LOCAL 只在本次事务有效。禁止嵌套切到别的池或将事务交给异步任务。
func WithPool(db *gorm.DB, pid, vid uint, fn func(*gorm.DB) error) error {
	if pid == 0 || vid == 0 {
		return ErrInvalidVersion
	}
	if outer := PoolID(db); outer != 0 && outer != vid {
		return ErrVersionConflict
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var id uint
		if err := tx.Model(&ProductVersion{}).Where("product_id=? AND id=?", pid, vid).Pluck("id", &id).Error; err != nil {
			return err
		}
		if id == 0 {
			return gorm.ErrRecordNotFound
		}
		if PoolID(db) == 0 {
			// 任一视图缺失都必须阻断，否则 search_path 会继续命中全局表。
			var names []string
			for _, view := range poolViews() {
				names = append(names, "contract_"+view.name)
			}
			var valid bool
			if err := tx.Raw("SELECT count(*)=? AND has_schema_privilege('contract_pool','USAGE') FROM pg_views WHERE schemaname='contract_pool' AND viewname IN ?", len(names), names).Scan(&valid).Error; err != nil {
				return err
			}
			if !valid {
				return ErrVersionConflict
			}
			if err := tx.Exec(fmt.Sprintf("SET LOCAL contract.version_id = '%d'", vid)).Error; err != nil {
				return err
			}
			if err := tx.Exec("SET LOCAL search_path=pg_catalog,contract_pool,public,pg_temp").Error; err != nil {
				return err
			}
		}
		return fn(tx.Set(scopeKey, vid).Session(&gorm.Session{}))
	})
}

type poolView struct{ name, condition string }

func poolViews() []poolView {
	var views []poolView
	for _, table := range append(append([]string{}, poolTables...), "proto_doc_symbols") {
		views = append(views, poolView{table, "version_id = NULLIF(current_setting('contract.version_id',true),'')::bigint"})
	}
	return append(views,
		poolView{"proto_files", "git_repo_id IN (SELECT id FROM contract_pool.contract_git_repos) AND bundle_id IN (SELECT id FROM contract_pool.contract_git_proto_bundles)"},
		poolView{"proto_file_versions", "proto_file_id IN (SELECT id FROM contract_pool.contract_proto_files)"},
		poolView{"check_violations", "report_id IN (SELECT id FROM contract_pool.contract_check_reports)"},
		poolView{"remediation_items", "plan_record_id IN (SELECT id FROM contract_pool.contract_remediation_plans)"},
		poolView{"remediation_executions", "plan_record_id IN (SELECT id FROM contract_pool.contract_remediation_plans)"},
	)
}

func installPoolViews(db *gorm.DB) error {
	if err := db.Exec("CREATE SCHEMA IF NOT EXISTS contract_pool").Error; err != nil {
		return err
	}
	for _, view := range poolViews() {
		sql := fmt.Sprintf("CREATE OR REPLACE VIEW contract_pool.contract_%[1]s AS SELECT * FROM public.contract_%[1]s WHERE %[2]s WITH CASCADED CHECK OPTION", view.name, view.condition)
		if err := db.Exec(sql).Error; err != nil {
			return err
		}
	}
	return nil
}

// suspendPoolViews 在迁移变更表结构前暂挂 contract_pool 视图，迁移完成后由 protectPoolWrites 重新安装。
func suspendPoolViews(tx *gorm.DB) error {
	var installed bool
	if err := tx.Raw("SELECT to_regclass('contract_pool.contract_git_repos') IS NOT NULL").Scan(&installed).Error; err != nil || !installed {
		return err
	}
	views := poolViews()
	for i := len(views) - 1; i >= 0; i-- {
		if err := tx.Exec("DROP VIEW IF EXISTS contract_pool.contract_" + views[i].name).Error; err != nil {
			return err
		}
	}
	return nil
}

func inheritVersion(tx *gorm.DB, versionID *uint) error {
	if id := PoolID(tx); id != 0 {
		if *versionID != 0 && *versionID != id {
			return errors.New("拒绝写入其他版本的契约池")
		}
		*versionID = id
	}
	return nil
}

func (m *GitRepo) BeforeCreate(tx *gorm.DB) error          { return inheritVersion(tx, &m.VersionID) }
func (m *GitProtoBundle) BeforeCreate(tx *gorm.DB) error   { return inheritVersion(tx, &m.VersionID) }
func (m *ProtoImportOwner) BeforeCreate(tx *gorm.DB) error { return inheritVersion(tx, &m.VersionID) }
func (m *ProtoGovernanceConfig) BeforeCreate(tx *gorm.DB) error {
	return inheritVersion(tx, &m.VersionID)
}
func (m *ProtoSchema) BeforeCreate(tx *gorm.DB) error    { return inheritVersion(tx, &m.VersionID) }
func (m *ProtoOperation) BeforeCreate(tx *gorm.DB) error { return inheritVersion(tx, &m.VersionID) }
func (m *ProtoDocSymbol) BeforeCreate(tx *gorm.DB) error { return inheritVersion(tx, &m.VersionID) }
func (m *ProtoSyncJob) BeforeCreate(tx *gorm.DB) error   { return inheritVersion(tx, &m.VersionID) }
func (m *ProtoPoolReconcileRun) BeforeCreate(tx *gorm.DB) error {
	return inheritVersion(tx, &m.VersionID)
}
func (m *ProtoPublishRun) BeforeCreate(tx *gorm.DB) error  { return inheritVersion(tx, &m.VersionID) }
func (m *ProtoPipelineRun) BeforeCreate(tx *gorm.DB) error { return inheritVersion(tx, &m.VersionID) }
func (m *RemediationPlan) BeforeCreate(tx *gorm.DB) error  { return inheritVersion(tx, &m.VersionID) }
func (m *BreakingChangeEvent) BeforeCreate(tx *gorm.DB) error {
	return inheritVersion(tx, &m.VersionID)
}
func (m *CheckReport) BeforeCreate(tx *gorm.DB) error { return inheritVersion(tx, &m.VersionID) }
func (m *MRCheckRun) BeforeCreate(tx *gorm.DB) error  { return inheritVersion(tx, &m.VersionID) }
func (m *CIGateRun) BeforeCreate(tx *gorm.DB) error   { return inheritVersion(tx, &m.VersionID) }
