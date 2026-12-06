package models

import (
	"errors"
	"strings"
	"time"

	"code-contract/config"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ArchProfile 状态与断链原因常量 (ADR-36 §3.3, §6.1)
const (
	ArchProfileStatusActive   = "ACTIVE"
	ArchProfileStatusDetached = "DETACHED"

	DetachedReasonElementDeleted = "ELEMENT_DELETED"
	DetachedReasonTypeChanged    = "TYPE_CHANGED"
	DetachedReasonProductMoved   = "PRODUCT_MOVED"
)

// ModuleProcessBinding 绑定来源与置信度常量 (ADR-36 §3.3, §5.2)
const (
	BindingSourceManual        = "MANUAL"
	BindingSourceArtifactMatch = "ARTIFACT_MATCH"
	BindingSourceSoMapMatch    = "SO_MAP_MATCH"
	BindingSourceProtoInferred = "PROTO_INFERRED"
	BindingSourceClaimAuto     = "CLAIM_AUTO"

	BindingConfidenceHigh   = "HIGH"
	BindingConfidenceMedium = "MEDIUM"
	BindingConfidenceLow    = "LOW"
)

// ArchProfile 平台逻辑元素契约治理扩展表 (contract_arch_profiles, 按需懒创建, ADR-36 §3.3)。
// 软引用 architecture_elements.id（严禁跨库物理外键），保存 layer_level / module_kind 及断链快照。
type ArchProfile struct {
	ID               uint64    `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID        uint      `gorm:"not null;default:0;index:idx_contract_arch_prof_product" json:"product_id"`
	ArchElementID    uint      `gorm:"not null;uniqueIndex:uk_contract_arch_prof_elem" json:"arch_element_id"`
	ElementType      string    `gorm:"size:16;not null;default:'module'" json:"element_type"`  // subsystem | module
	LayerLevel       int       `gorm:"not null;default:0" json:"layer_level"`                  // 0..99
	ModuleKind       string    `gorm:"size:16;not null;default:'BUSINESS'" json:"module_kind"` // BUSINESS | CONTRACT_LIB
	Status           string    `gorm:"size:16;not null;default:'ACTIVE'" json:"status"`        // ACTIVE | DETACHED
	DetachedReason   string    `gorm:"size:255;not null;default:''" json:"detached_reason"`
	CachedIdentifier string    `gorm:"size:128;not null;default:''" json:"cached_identifier"`
	CachedName       string    `gorm:"size:128;not null;default:''" json:"cached_name"`
	CachedParentID   *uint     `json:"cached_parent_id,omitempty"`
	CreatedBy        uint      `gorm:"not null;default:0" json:"created_by"`
	UpdatedBy        uint      `gorm:"not null;default:0" json:"updated_by"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (ArchProfile) TableName() string { return config.TablePrefix + "arch_profiles" }

// ModuleProcessBinding 逻辑模块 ↔ 标准物理进程 N:M 绑定表 (contract_module_process_bindings, ADR-36 §3.3)。
type ModuleProcessBinding struct {
	ID              uint64       `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID       uint         `gorm:"not null;default:0;index:idx_contract_mod_proc_bind_product" json:"product_id"`
	ModuleElementID uint         `gorm:"not null;uniqueIndex:uk_contract_mod_proc_bind,priority:1;index:idx_contract_mod_proc_bind_mod" json:"module_element_id"`
	ArchProcessID   uint64       `gorm:"not null;uniqueIndex:uk_contract_mod_proc_bind,priority:2;index:idx_contract_mod_proc_bind_proc" json:"arch_process_id"`
	ArchProcess     *ArchProcess `gorm:"foreignKey:ArchProcessID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"arch_process,omitempty"`
	BindingSource   string       `gorm:"size:24;not null;default:'MANUAL'" json:"binding_source"`
	Confidence      string       `gorm:"size:16;not null;default:'HIGH'" json:"confidence"`
	ArtifactHint    string       `gorm:"size:255;not null;default:''" json:"artifact_hint"`
	CreatedBy       uint         `gorm:"not null;default:0" json:"created_by"`
	CreatedAt       time.Time    `json:"created_at"`
	UpdatedAt       time.Time    `json:"updated_at"`
}

func (ModuleProcessBinding) TableName() string {
	return config.TablePrefix + "module_process_bindings"
}

// ArchElementSummary 供 DTO 透出平台逻辑模块/子系统只读摘要（无 GORM 跨库外键）。
type ArchElementSummary struct {
	ID            uint   `json:"id"`
	Code          string `json:"code"`
	Identifier    string `json:"identifier"`
	Name          string `json:"name"`
	SubsystemID   uint   `json:"subsystem_id,omitempty"`
	SubsystemName string `json:"subsystem_name,omitempty"`
	LayerLevel    int    `json:"layer_level"`
	ModuleKind    string `json:"module_kind,omitempty"`
	Status        string `json:"status,omitempty"`
	OwnerID       *uint  `json:"owner_id,omitempty"`
}

// UintPtr 构造 uint 指针辅助函数。
func UintPtr(v uint) *uint {
	return &v
}

// EnsureArchProfile 幂等懒创建或刷新平台逻辑元素的 contract_arch_profiles 快照。
func EnsureArchProfile(tx *gorm.DB, productID uint, elem PlatformArchElement, operatorID uint) (*ArchProfile, error) {
	if tx == nil || elem.ID == 0 {
		return nil, errors.New("invalid arch element for profile")
	}
	elemType := strings.ToLower(strings.TrimSpace(elem.Type))
	if elemType != ArchElemTypeSubsystem && elemType != ArchElemTypeModule {
		return nil, errors.New("arch profile only supports subsystem or module")
	}

	now := time.Now()
	row := ArchProfile{
		ProductID:        productID,
		ArchElementID:    elem.ID,
		ElementType:      elemType,
		LayerLevel:       0,
		ModuleKind:       ModuleKindBusiness,
		Status:           ArchProfileStatusActive,
		DetachedReason:   "",
		CachedIdentifier: strings.TrimSpace(elem.Identifier),
		CachedName:       elem.DisplayName(),
		CachedParentID:   elem.ParentID,
		CreatedBy:        operatorID,
		UpdatedBy:        operatorID,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "arch_element_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"product_id":        productID,
			"element_type":      elemType,
			"status":            ArchProfileStatusActive,
			"detached_reason":   "",
			"cached_identifier": row.CachedIdentifier,
			"cached_name":       row.CachedName,
			"cached_parent_id":  row.CachedParentID,
			"updated_at":        now,
		}),
	}).Create(&row).Error; err != nil {
		return nil, err
	}
	var loaded ArchProfile
	if err := tx.Where("arch_element_id = ?", elem.ID).First(&loaded).Error; err != nil {
		return nil, err
	}
	return &loaded, nil
}

func ensureADR36ArchProfileConstraints(db *gorm.DB) error {
	sql := `
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_arch_prof_type') THEN
        ALTER TABLE contract_arch_profiles
            ADD CONSTRAINT chk_contract_arch_prof_type
            CHECK (element_type IN ('subsystem','module'));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_arch_prof_layer') THEN
        ALTER TABLE contract_arch_profiles
            ADD CONSTRAINT chk_contract_arch_prof_layer
            CHECK (layer_level >= 0 AND layer_level <= 99);
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_arch_prof_kind') THEN
        ALTER TABLE contract_arch_profiles
            ADD CONSTRAINT chk_contract_arch_prof_kind
            CHECK (module_kind IN ('BUSINESS','CONTRACT_LIB'));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_arch_prof_status') THEN
        ALTER TABLE contract_arch_profiles
            ADD CONSTRAINT chk_contract_arch_prof_status
            CHECK (status IN ('ACTIVE','DETACHED'));
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_mod_proc_bind_src') THEN
        ALTER TABLE contract_module_process_bindings
            ADD CONSTRAINT chk_contract_mod_proc_bind_src
            CHECK (binding_source IN ('MANUAL','ARTIFACT_MATCH','SO_MAP_MATCH','PROTO_INFERRED','CLAIM_AUTO'));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_mod_proc_bind_conf') THEN
        ALTER TABLE contract_module_process_bindings
            ADD CONSTRAINT chk_contract_mod_proc_bind_conf
            CHECK (confidence IN ('HIGH','MEDIUM','LOW'));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_mod_proc_bind_arch') THEN
        ALTER TABLE contract_module_process_bindings
            ADD CONSTRAINT fk_contract_mod_proc_bind_arch
            FOREIGN KEY (arch_process_id) REFERENCES contract_arch_processes(id)
            ON UPDATE CASCADE ON DELETE CASCADE;
    END IF;
    ALTER TABLE contract_arch_processes ALTER COLUMN group_id DROP NOT NULL;
END $$;`
	return db.Exec(sql).Error
}
