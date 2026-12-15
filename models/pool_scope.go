package models

import (
	"errors"
	"fmt"

	"gorm.io/gorm"
)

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

// 只有完成停写切换的库才安装视图。字段变更与视图刷新放在同一个事务。
func suspendPoolViews(tx *gorm.DB) (bool, error) {
	var installed bool
	if err := tx.Raw("SELECT to_regclass('contract_pool.contract_git_repos') IS NOT NULL").Scan(&installed).Error; err != nil || !installed {
		return false, err
	}
	views := poolViews()
	for i := len(views) - 1; i >= 0; i-- {
		if err := tx.Exec("DROP VIEW IF EXISTS contract_pool.contract_" + views[i].name).Error; err != nil {
			return false, err
		}
	}
	return true, nil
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
