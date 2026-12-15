package models

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"
)

type ActiveSchemaCheck struct {
	ID                   uint64
	ProductID            uint
	FileSHA256           string
	Services, Operations int64
}
type BranchCheck struct {
	ProductID      uint
	PlatformRepoID uint64
	Branch         string
}
type PoolPreflight struct {
	Active                                                                                  []ActiveSchemaCheck
	Branches                                                                                []BranchCheck
	Unassigned, InactiveSchemas, ObsoleteContents, PendingApprovals, DuplicateKeys, Running int64
	ImportOwners                                                                            []ProtoImportOwner
	Missing, Detached                                                                       []uint64
}

var poolTables = []string{"git_repos", "git_proto_bundles", "proto_governance_configs", "proto_import_owners", "proto_schemas", "proto_operations", "proto_sync_jobs", "proto_pool_reconcile_runs", "proto_publish_runs", "proto_pipeline_runs", "remediation_plans", "check_reports", "breaking_change_events", "mr_check_runs", "ci_gate_runs", "pool_candidates"}
var jobTables = []string{"proto_sync_jobs", "proto_pool_reconcile_runs", "proto_publish_runs", "proto_pipeline_runs", "mr_check_runs", "ci_gate_runs"}

// InspectContractPools 只读预检，分支、导入归属与生效摘要可随升级备份核对。
func InspectContractPools(db *gorm.DB) (PoolPreflight, error) {
	var p PoolPreflight
	for _, q := range []struct {
		dest *int64
		sql  string
	}{
		{&p.Unassigned, "SELECT count(*) FROM contract_git_repos WHERE COALESCE(product_id,0)=0"},
		{&p.InactiveSchemas, "SELECT count(*) FROM contract_proto_schemas WHERE NOT is_active"},
		{&p.PendingApprovals, "SELECT count(*) FROM contract_git_proto_bundles WHERE pending_breaking_schema_id IS NOT NULL"},
		{&p.ObsoleteContents, "SELECT count(*)-count(distinct proto_file_id) FROM contract_proto_file_versions"},
		{&p.DuplicateKeys, "SELECT count(*) FROM (SELECT 1 FROM contract_git_repos r GROUP BY product_id,to_jsonb(r)->>'version_id',platform_repo_id HAVING count(*)>1 UNION ALL SELECT 1 FROM contract_proto_schemas s WHERE is_active GROUP BY product_id,to_jsonb(s)->>'version_id',name HAVING count(*)>1) d"},
	} {
		if err := db.Raw(q.sql).Scan(q.dest).Error; err != nil {
			return p, err
		}
	}
	running, err := CountPoolJobs(db, 0, 0)
	if err != nil {
		return p, err
	}
	var inFlight int64
	if err := db.Raw(`SELECT (SELECT count(*) FROM contract_recording_sessions WHERE status IN ('PENDING','RECORDING','STOPPING'))
 + (SELECT count(*) FROM contract_replay_tasks WHERE lifecycle_state NOT IN ('FAILED','CANCELLED','COMPLETED'))`).Scan(&inFlight).Error; err != nil {
		return p, err
	}
	p.Running = running + inFlight
	if err := db.Raw(`SELECT s.id,s.product_id,s.file_sha256,count(distinct o.service_name) services,count(o.id) operations
 FROM contract_proto_schemas s LEFT JOIN contract_proto_operations o ON o.schema_id=s.id AND o.is_active
 WHERE s.is_active GROUP BY s.id ORDER BY s.id`).Scan(&p.Active).Error; err != nil {
		return p, err
	}
	if err := db.Order("id").Find(&p.ImportOwners).Error; err != nil {
		return p, err
	}
	var ids []uint
	if err := db.Model(&PlatformArchElement{}).Where("type='product'").Order("id").Pluck("id", &ids).Error; err != nil {
		return p, err
	}
	for _, id := range ids {
		scope, err := LoadProductRepositories(db, id)
		if err != nil {
			return p, err
		}
		var repos []GitRepo
		if err := db.Where("product_id=? AND platform_repo_id<>?", id, SystemSharedBasePlatformRepoID).Order("id").Find(&repos).Error; err != nil {
			return p, err
		}
		seen := map[uint64]bool{}
		for _, r := range repos {
			p.Branches = append(p.Branches, BranchCheck{id, r.PlatformRepoID, actualBranch(r)})
			seen[r.PlatformRepoID] = true
			if _, ok := scope[r.PlatformRepoID]; !ok {
				p.Detached = append(p.Detached, r.ID)
			}
		}
		for _, rid := range scope.IDs(0) {
			if !seen[rid] {
				p.Missing = append(p.Missing, rid)
			}
		}
	}
	return p, nil
}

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

// UpgradeContractPools 只供停写升级命令调用。独占锁、分段回填、试加载、清理与写入保护共用事务。
func UpgradeContractPools(db *gorm.DB, verify func(*gorm.DB, ProductVersion) error) error {
	if verify == nil {
		return errors.New("升级必须提供逐池试加载校验")
	}
	return db.Transaction(func(tx *gorm.DB) error {
		for _, name := range append(append([]string{}, poolTables...), "proto_files", "proto_file_versions", "proto_doc_symbols", "product_versions", "version_repo_overrides", "recording_sessions", "replay_tasks", "agents") {
			if err := tx.Exec("LOCK TABLE contract_" + name + " IN SHARE ROW EXCLUSIVE MODE NOWAIT").Error; err != nil {
				return fmt.Errorf("%w: %v", ErrPoolBusy, err)
			}
		}
		report, err := InspectContractPools(tx)
		if err != nil {
			return err
		}
		if report.Running > 0 {
			return ErrPoolBusy
		}
		if report.DuplicateKeys > 0 {
			return ErrVersionConflict
		}
		var products []uint
		if err := tx.Model(&PlatformArchElement{}).Where("type='product'").Order("id").Pluck("id", &products).Error; err != nil {
			return err
		}
		for _, pid := range products {
			if err := WithProductLock(tx, pid, func(locked *gorm.DB) error {
				v, err := initDefaultVersion(locked, pid)
				if err != nil {
					return err
				}
				if err := upgradeProduct(locked, v, verify); err != nil {
					return err
				}
				var other []ProductVersion
				if err := locked.Where("product_id=? AND id<>?", pid, v.ID).Order("id").Find(&other).Error; err != nil {
					return err
				}
				for _, pool := range other {
					if err := verifyExistingPool(locked, pool, verify); err != nil {
						return fmt.Errorf("版本 %d 校验失败: %w", pool.ID, err)
					}
				}
				return nil
			}); err != nil {
				return fmt.Errorf("产品 %d 回填失败: %w", pid, err)
			}
		}
		after, err := InspectContractPools(tx)
		if err != nil {
			return err
		}
		if !slices.Equal(report.Active, after.Active) || !slices.EqualFunc(report.ImportOwners, after.ImportOwners, func(a, b ProtoImportOwner) bool {
			return a.ID == b.ID && a.ProductID == b.ProductID && a.LogicalPath == b.LogicalPath && a.OwnerGitRepoID == b.OwnerGitRepoID && a.OwnerBundleID == b.OwnerBundleID && a.Source == b.Source
		}) {
			return fmt.Errorf("%w: 迁移前后生效描述集、服务方法数量或导入归属发生变化", ErrUnknownSource)
		}
		return protectPoolWrites(tx)
	})
}

func verifyExistingPool(tx *gorm.DB, v ProductVersion, verify func(*gorm.DB, ProductVersion) error) error {
	if err := validatePoolRelations(tx, v); err != nil {
		return err
	}
	return verify(tx, v)
}

func upgradeProduct(tx *gorm.DB, v ProductVersion, verify func(*gorm.DB, ProductVersion) error) error {
	var legacy int64
	for _, table := range poolTables {
		result := tx.Exec("UPDATE contract_"+table+" SET version_id=? WHERE product_id=? AND COALESCE(version_id,0)=0", v.ID, v.ProductID)
		if result.Error != nil {
			return result.Error
		}
		legacy += result.RowsAffected
	}
	if legacy == 0 {
		return verifyExistingPool(tx, v, verify)
	}
	if err := tx.Exec(`UPDATE contract_proto_doc_symbols d SET version_id=s.version_id FROM contract_proto_schemas s WHERE d.schema_id=s.id AND s.version_id=?`, v.ID).Error; err != nil {
		return err
	}
	if err := validatePoolRelations(tx, v); err != nil {
		return err
	}
	var active []ProtoSchema
	if err := tx.Where("version_id=? AND is_active", v.ID).Order("id").Find(&active).Error; err != nil {
		return err
	}
	approved := map[uint64]ProtoSchema{}
	for _, schema := range active {
		if fmt.Sprintf("%x", sha256.Sum256(schema.DescriptorBytes)) != schema.FileSHA256 {
			return fmt.Errorf("%w: 描述集 %d 校验和不符", ErrUnknownSource, schema.ID)
		}
		if IsAllowedGitProtoSource(schema.SourceType) {
			if schema.SourceBundleID == nil || schema.GitRepoID == nil {
				return fmt.Errorf("%w: 描述集 %d 缺少来源", ErrUnknownSource, schema.ID)
			}
			approved[*schema.SourceBundleID] = schema
		}
	}
	if err := restoreActiveSources(tx, v, approved); err != nil {
		return err
	}
	if len(active) > 0 {
		manifest := make([]ActiveSchemaCheck, 0, len(active))
		for _, schema := range active {
			var item ActiveSchemaCheck
			if err := tx.Raw(`SELECT count(distinct service_name) services,count(*) operations FROM contract_proto_operations WHERE schema_id=? AND is_active`, schema.ID).Scan(&item).Error; err != nil {
				return err
			}
			item.ID, item.ProductID, item.FileSHA256 = schema.ID, v.ProductID, schema.FileSHA256
			manifest = append(manifest, item)
		}
		raw, err := json.Marshal(manifest)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		v.ActiveFingerprint = fmt.Sprintf("%x", sha256.Sum256(raw))
		v.PublishedAt = &now
		v.CurrentManifestJSON = raw
		if err := tx.Save(&v).Error; err != nil {
			return err
		}
	}
	if err := verify(tx, v); err != nil {
		return err
	}
	if err := tx.Exec(`UPDATE contract_git_proto_bundles b SET pending_breaking_schema_id=NULL,last_schema_id=(SELECT id FROM contract_proto_schemas WHERE source_bundle_id=b.id AND is_active AND version_id=b.version_id) WHERE version_id=?`, v.ID).Error; err != nil {
		return err
	}
	return tx.Where("version_id=? AND NOT is_active", v.ID).Delete(&ProtoSchema{}).Error
}

func restoreActiveSources(tx *gorm.DB, v ProductVersion, active map[uint64]ProtoSchema) error {
	var files []ProtoFile
	if err := tx.Where("git_repo_id IN (SELECT id FROM contract_git_repos WHERE version_id=?)", v.ID).Find(&files).Error; err != nil {
		return err
	}
	found := map[uint64]bool{}
	for _, f := range files {
		s, ok := active[f.BundleID]
		var content ProtoFileVersion
		if ok {
			if *s.GitRepoID != f.GitRepoID {
				return ErrUnknownSource
			}
			// 只接受显式生效指针或同一来源提交，绝不以修订号最大者认定生效。
			q := tx.Where("proto_file_id=?", f.ID).Where("schema_id=? OR (schema_id IS NULL AND commit_sha=? AND commit_sha<>'')", s.ID, s.SourceCommitSHA)
			var candidates []ProtoFileVersion
			if err := q.Find(&candidates).Error; err != nil {
				return err
			}
			if len(candidates) != 1 {
				return fmt.Errorf("%w: 文件 %d 来源候选 %d", ErrUnknownSource, f.ID, len(candidates))
			}
			content = candidates[0]
			if fmt.Sprintf("%x", sha256.Sum256([]byte(content.ContentText))) != content.ContentSHA256 {
				return fmt.Errorf("%w: 文件 %d 校验和不符", ErrUnknownSource, f.ID)
			}
			found[s.ID] = true
		}
		if err := tx.Where("proto_file_id=? AND id<>?", f.ID, content.ID).Delete(&ProtoFileVersion{}).Error; err != nil {
			return err
		}
		if !ok {
			if err := tx.Delete(&f).Error; err != nil {
				return err
			}
			continue
		}
		if err := tx.Model(&content).Update("schema_id", s.ID).Error; err != nil {
			return err
		}
		if err := tx.Model(&f).Updates(map[string]any{"is_deleted": false, "latest_version_id": content.ID, "latest_version_num": content.Version, "latest_commit_sha": content.CommitSHA, "content_sha256": content.ContentSHA256}).Error; err != nil {
			return err
		}
	}
	for _, schema := range active {
		if !found[schema.ID] {
			return fmt.Errorf("%w: 描述集 %d 无可验证源码", ErrUnknownSource, schema.ID)
		}
	}
	return nil
}

func validatePoolRelations(tx *gorm.DB, v ProductVersion) error {
	for _, sql := range []string{
		`SELECT count(*) FROM contract_git_proto_bundles b WHERE version_id=? AND NOT EXISTS(SELECT 1 FROM contract_git_repos r WHERE r.id=b.git_repo_id AND r.version_id=b.version_id)`,
		`SELECT count(*) FROM contract_proto_import_owners o WHERE version_id=? AND NOT EXISTS(SELECT 1 FROM contract_git_proto_bundles b WHERE b.id=o.owner_bundle_id AND b.git_repo_id=o.owner_git_repo_id AND b.version_id=o.version_id)`,
		`SELECT count(*) FROM contract_proto_operations o WHERE version_id=? AND NOT EXISTS(SELECT 1 FROM contract_proto_schemas s WHERE s.id=o.schema_id AND s.version_id=o.version_id)`,
		`SELECT count(*) FROM contract_proto_files f JOIN contract_git_repos r ON r.id=f.git_repo_id WHERE r.version_id=? AND NOT EXISTS(SELECT 1 FROM contract_git_proto_bundles b WHERE b.id=f.bundle_id AND b.git_repo_id=r.id AND b.version_id=r.version_id)`,
	} {
		var count int64
		if err := tx.Raw(sql, v.ID).Scan(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return fmt.Errorf("%w: %d 条跨池引用", ErrVersionConflict, count)
		}
	}
	return nil
}

func protectPoolWrites(tx *gorm.DB) error {
	// 旧版启动会先执行 DROP INDEX。以同名唯一约束阻止旧程序移除新唯一键，额外保留空产品的表达式索引。
	if err := tx.Exec(`DO $$ BEGIN
 IF NOT EXISTS(SELECT FROM pg_constraint WHERE conname='uk_contract_git_repo_platform') THEN
 ALTER INDEX uk_contract_git_repo_platform RENAME TO uk_contract_pool_platform_coalesce;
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

// PoolWritesReady 在离线切换提交前禁止多版本配置写入。
func PoolWritesReady(db *gorm.DB) (bool, error) {
	var ready bool
	err := db.Raw("SELECT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid=to_regclass('public.contract_git_repos') AND conname='uk_contract_git_repo_platform')").Scan(&ready).Error
	return ready, err
}

func enforcePoolRelations(tx *gorm.DB) error {
	for _, table := range poolTables {
		// 无归属的历史记录不指向正常版本，SQL NULL 可使复合外键保留这些隔离数据。
		if err := tx.Exec("UPDATE contract_" + table + " SET version_id=NULL WHERE COALESCE(product_id,0)=0 AND version_id=0").Error; err != nil {
			return err
		}
		if err := tx.Exec(fmt.Sprintf(`DO $$ BEGIN
   IF NOT EXISTS(SELECT FROM pg_constraint WHERE conname='fk_pool_%[1]s') THEN
   ALTER TABLE contract_%[1]s ADD CONSTRAINT fk_pool_%[1]s FOREIGN KEY(product_id,version_id) REFERENCES contract_product_versions(product_id,id);
   END IF;
   END $$`, table)).Error; err != nil {
			return err
		}
	}
	for _, stmt := range []string{
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_current_file ON contract_proto_file_versions(proto_file_id)",
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_current_content_ref ON contract_proto_file_versions(id,proto_file_id)",
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_repo_version_ref ON contract_git_repos(id,version_id)",
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_bundle_version_ref ON contract_git_proto_bundles(id,git_repo_id,version_id)",
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_file_bundle_ref ON contract_git_proto_bundles(id,git_repo_id)",
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_schema_version_ref ON contract_proto_schemas(id,version_id)",
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_schema_current ON contract_proto_schemas(product_id,version_id,name) WHERE version_id>0",
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_pgov_current ON contract_proto_governance_configs(product_id,version_id) WHERE is_active AND version_id>0",
		`DO $$ BEGIN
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
  END $$`,
	} {
		if err := tx.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}
