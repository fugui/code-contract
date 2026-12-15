package models

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"code-contract/config"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	VersionActive   = "ACTIVE"
	VersionArchived = "ARCHIVED"
	RefBranch       = "BRANCH"
	RefTag          = "TAG"
)

var (
	ErrPoolBusy        = errors.New("版本仍有显式绑定或运行中的任务")
	ErrVersionConflict = errors.New("版本状态冲突，产品必须保留一个活跃默认版本")
	ErrUnknownSource   = errors.New("无法确认生效契约的对应源码，请核对或重新采集")
	ErrInvalidVersion  = errors.New("版本编码、名称或引用策略无效")
)

type ProductVersion struct {
	ID                  uint           `gorm:"primaryKey" json:"id"`
	ProductID           uint           `gorm:"not null;uniqueIndex:uk_contract_version_code,priority:1" json:"product_id"`
	VersionCode         string         `gorm:"size:64;not null;uniqueIndex:uk_contract_version_code,priority:2" json:"version_code"`
	Name                string         `gorm:"size:128;not null" json:"name"`
	TargetBranch        string         `gorm:"size:255;not null" json:"target_branch"`
	FallbackBranches    []string       `gorm:"column:fallback_branches_json;serializer:json;type:jsonb;not null;default:'[]'" json:"fallback_branches"`
	IsDefault           bool           `gorm:"not null;default:false" json:"is_default"`
	Status              string         `gorm:"size:16;not null;default:'ACTIVE';check:chk_contract_product_version,product_id>0 AND status IN ('ACTIVE','ARCHIVED') AND (NOT is_default OR status='ACTIVE')" json:"status"`
	ConfigRevision      int            `gorm:"not null;default:1" json:"config_revision"`
	ActiveFingerprint   string         `gorm:"size:64;not null;default:''" json:"active_fingerprint"`
	PublishedAt         *time.Time     `json:"published_at"`
	CurrentManifestJSON datatypes.JSON `gorm:"type:jsonb" json:"current_manifest,omitempty"`
	CreatedAt           time.Time      `json:"created_at"`
	UpdatedAt           time.Time      `json:"updated_at"`
}

func (ProductVersion) TableName() string { return config.TablePrefix + "product_versions" }

type VersionRepoOverride struct {
	ID             uint64    `gorm:"primaryKey" json:"id"`
	ProductID      uint      `gorm:"not null;index" json:"product_id"`
	VersionID      uint      `gorm:"not null;uniqueIndex:uk_contract_version_override" json:"version_id"`
	PlatformRepoID uint64    `gorm:"not null;uniqueIndex:uk_contract_version_override" json:"platform_repo_id"`
	Enabled        bool      `gorm:"not null" json:"enabled"`
	RefType        string    `gorm:"size:12;not null" json:"ref_type"`
	BranchOrTag    string    `gorm:"size:255;not null" json:"branch_or_tag"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func (VersionRepoOverride) TableName() string { return config.TablePrefix + "version_repo_overrides" }

// WithProductLock 将默认版本、归档和绑定的变更串行化，不锁平台共享表。
func WithProductLock(db *gorm.DB, pid uint, fn func(*gorm.DB) error) error {
	if pid == 0 {
		return gorm.ErrRecordNotFound
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(?, ?)", int32(0x41524131), int32(pid)).Error; err != nil {
			return err
		}
		var n int64
		if err := tx.Model(&PlatformArchElement{}).Where("id=? AND type='product'", pid).Count(&n).Error; err != nil {
			return err
		}
		if n == 0 {
			return gorm.ErrRecordNotFound
		}
		return fn(tx)
	})
}

func actualBranch(repo GitRepo) string {
	for _, branch := range []string{repo.ResolvedBranch, repo.DefaultBranch} {
		if s := strings.TrimSpace(branch); s != "" {
			return s
		}
	}
	return "main"
}

// initDefaultVersion 要求持有产品锁。以现有仓最常用的分支为目标，同票按名称排序。
func initDefaultVersion(tx *gorm.DB, pid uint) (ProductVersion, error) {
	var v ProductVersion
	if err := tx.Where("product_id=? AND is_default", pid).Take(&v).Error; err == nil || !errors.Is(err, gorm.ErrRecordNotFound) {
		return v, err
	}
	var repos []GitRepo
	if err := tx.Where("product_id=? AND COALESCE(version_id,0)=0 AND platform_repo_id<>?", pid, SystemSharedBasePlatformRepoID).Order("platform_repo_id").Find(&repos).Error; err != nil {
		return v, err
	}
	scope, err := LoadProductRepositories(tx, pid)
	if err != nil {
		return v, err
	}
	counts := map[string]int{}
	for _, repo := range repos {
		if _, ok := scope[repo.PlatformRepoID]; ok {
			counts[actualBranch(repo)]++
		}
	}
	if len(counts) == 0 {
		for _, r := range scope {
			if b := strings.TrimSpace(r.Branch); b != "" {
				counts[b]++
			}
		}
	}
	branches := make([]string, 0, len(counts))
	for name := range counts {
		branches = append(branches, name)
	}
	sort.Strings(branches)
	target := "main"
	best := 0
	for _, name := range branches {
		if counts[name] > best {
			target = name
			best = counts[name]
		}
	}
	v = ProductVersion{ProductID: pid, VersionCode: "DEFAULT", Name: "默认版本", Status: VersionActive, TargetBranch: target, FallbackBranches: []string{}, IsDefault: true}
	if err := tx.Create(&v).Error; err != nil {
		return v, err
	}
	for _, repo := range repos {
		if _, ok := scope[repo.PlatformRepoID]; !ok || actualBranch(repo) == target {
			continue
		}
		o := VersionRepoOverride{ProductID: pid, VersionID: v.ID, PlatformRepoID: repo.PlatformRepoID, Enabled: true, RefType: RefBranch, BranchOrTag: actualBranch(repo)}
		if err := tx.Create(&o).Error; err != nil {
			return v, err
		}
	}
	return v, nil
}

// ResolveProductVersion 仅在入口省略版本时解析默认，归档版本允许读取。
func ResolveProductVersion(db *gorm.DB, pid, id uint, write bool) (ProductVersion, error) {
	var v ProductVersion
	if pid == 0 {
		return v, gorm.ErrRecordNotFound
	}
	q := db.Where("product_id=?", pid)
	if id > 0 {
		q = q.Where("id=?", id)
	} else {
		q = q.Where("is_default")
	}
	err := q.Take(&v).Error
	if errors.Is(err, gorm.ErrRecordNotFound) && id == 0 {
		err = WithProductLock(db, pid, func(tx *gorm.DB) error {
			var e error
			v, e = initDefaultVersion(tx, pid)
			return e
		})
	}
	if err == nil && write && v.Status != VersionActive {
		return v, ErrVersionConflict
	}
	return v, err
}

func preparePoolIndexes(db *gorm.DB) error {
	return db.Exec(`DO $$ DECLARE idx RECORD; BEGIN
 FOR idx IN SELECT indexname FROM pg_indexes WHERE schemaname=current_schema() AND indexname IN
 ('uk_contract_git_repo_name','uk_contract_git_repo_platform','uk_contract_proto_active_name','uk_contract_active_proto_op','uk_contract_git_bundle_target','uk_contract_import_owner_path','uk_contract_proto_name_ver','uk_contract_rem_plan_ver')
 AND indexdef NOT LIKE '%version_id%' LOOP
  EXECUTE format('DROP INDEX %I',idx.indexname);
 END LOOP;
 END $$`).Error
}

func ensureProductVersionConstraints(db *gorm.DB) error {
	for _, stmt := range []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_git_repo_platform ON contract_git_repos (COALESCE(product_id, 0), version_id, platform_repo_id)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_git_repo_name ON contract_git_repos (COALESCE(product_id, 0), version_id, name)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_proto_active_name ON contract_proto_schemas (product_id,version_id, name) WHERE is_active = true;`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_active_proto_op ON contract_proto_operations (product_id,version_id, service_name, operation) WHERE is_active = true;`,
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_product_default ON contract_product_versions(product_id) WHERE is_default",
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_contract_product_version_id ON contract_product_versions(product_id,id)",
		`DO $$ BEGIN
   IF NOT EXISTS(SELECT 1 FROM pg_constraint WHERE conname='fk_contract_override_pool') THEN
   ALTER TABLE contract_version_repo_overrides ADD CONSTRAINT fk_contract_override_pool FOREIGN KEY(product_id,version_id) REFERENCES contract_product_versions(product_id,id);
   ALTER TABLE contract_version_repo_overrides ADD CONSTRAINT chk_contract_override_ref CHECK(platform_repo_id>0 AND ((NOT enabled AND ref_type='' AND branch_or_tag='') OR (enabled AND ref_type IN ('BRANCH','TAG') AND branch_or_tag<>'')));
   END IF;
  END $$`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("产品版本约束 %w", err)
		}
	}
	return nil
}

// ContractCandidate 仅保存可续跑的暂存输入，不向历史或正文接口暴露。
type ContractCandidate struct {
	VersionID        uint `gorm:"primaryKey;autoIncrement:false"`
	ProductID        uint `gorm:"not null"`
	SyncJobID        uint64
	ReconcileRunID   uint64
	PublishRunID     uint64
	Baseline         string
	InputFingerprint string
	ConfigRevision   int
	ExpiresAt        time.Time `gorm:"index;not null"`
	Data             []byte    `gorm:"type:bytea;not null" json:"-"`
}

func (ContractCandidate) TableName() string { return config.TablePrefix + "pool_candidates" }
