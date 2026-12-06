package models

import (
	"fmt"
	"strings"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	ArchElemTypeProduct   = "product"
	ArchElemTypeSubsystem = "subsystem"
	ArchElemTypeGroup     = "group"
	ArchElemTypeModule    = "module"
)

// PlatformArchElement 映射 code-bench 维护的平台共享表 architecture_elements（本服务只读不写，严禁入 OwnModels）。
type PlatformArchElement struct {
	ID                uint           `gorm:"primaryKey" json:"id"`
	Identifier        string         `gorm:"not null" json:"identifier"`
	NameCn            string         `gorm:"not null" json:"name_cn"`
	NameEn            string         `gorm:"not null" json:"name_en"`
	Type              string         `gorm:"not null" json:"type"` // "product" | "subsystem" | "group" | "module"
	ParentID          *uint          `json:"parent_id"`
	OwnerID           *uint          `json:"owner_id"`
	RepoID            *uint          `json:"repo_id"`
	Artifacts         string         `gorm:"type:text;default:''" json:"artifacts"`
	FDCode            string         `gorm:"column:fd_code;size:10;default:''" json:"fd_code"`
	Subdirectory      string         `gorm:"default:''" json:"subdirectory"`
	RelatedDevelopers datatypes.JSON `json:"related_developers"`
	Description       string         `gorm:"default:''" json:"description"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

// TableName 指定平台共享架构元素表名（只读共享，严禁加入 OwnModels）。
func (PlatformArchElement) TableName() string { return "architecture_elements" }

// DisplayName 返回优先中文、其次英文、兜底编码的展示名称。
func (e PlatformArchElement) DisplayName() string {
	if s := strings.TrimSpace(e.NameCn); s != "" {
		return s
	}
	if s := strings.TrimSpace(e.NameEn); s != "" {
		return s
	}
	return strings.TrimSpace(e.Identifier)
}

// ResolveElementProductID 沿 architecture_elements.parent_id 向上回溯所属 product 节点 ID（带深度环路防护）。
func ResolveElementProductID(db *gorm.DB, elementID uint) (uint, error) {
	if db == nil || elementID == 0 {
		return 0, gorm.ErrRecordNotFound
	}
	curID := elementID
	visited := make(map[uint]struct{}, 16)
	for depth := 0; depth < 32; depth++ {
		if _, seen := visited[curID]; seen {
			return 0, fmt.Errorf("architecture_elements 存在父子环路 (element_id=%d)", curID)
		}
		visited[curID] = struct{}{}

		var elem PlatformArchElement
		if err := db.Select("id, type, parent_id").First(&elem, curID).Error; err != nil {
			return 0, err
		}
		if elem.Type == ArchElemTypeProduct {
			return elem.ID, nil
		}
		if elem.ParentID == nil || *elem.ParentID == 0 {
			return 0, fmt.Errorf("架构元素 #%d (%s) 缺少上级产品节点", elem.ID, elem.Type)
		}
		curID = *elem.ParentID
	}
	return 0, fmt.Errorf("架构元素 #%d 祖先层级过深", elementID)
}

// ResolveElementProductAndSubsystemID 从任意元素向上解析其所属 product_id 与 subsystem_id。
func ResolveElementProductAndSubsystemID(db *gorm.DB, elementID uint) (productID uint, subsystemID uint, err error) {
	if db == nil || elementID == 0 {
		return 0, 0, gorm.ErrRecordNotFound
	}
	curID := elementID
	visited := make(map[uint]struct{}, 16)
	for depth := 0; depth < 32; depth++ {
		if _, seen := visited[curID]; seen {
			return 0, 0, fmt.Errorf("architecture_elements 存在父子环路 (element_id=%d)", curID)
		}
		visited[curID] = struct{}{}

		var elem PlatformArchElement
		if err := db.Select("id, type, parent_id").First(&elem, curID).Error; err != nil {
			return 0, 0, err
		}
		switch elem.Type {
		case ArchElemTypeSubsystem:
			if subsystemID == 0 {
				subsystemID = elem.ID
			}
		case ArchElemTypeProduct:
			return elem.ID, subsystemID, nil
		}
		if elem.ParentID == nil || *elem.ParentID == 0 {
			return 0, subsystemID, fmt.Errorf("架构元素 #%d (%s) 缺少上级产品节点", elem.ID, elem.Type)
		}
		curID = *elem.ParentID
	}
	return 0, subsystemID, fmt.Errorf("架构元素 #%d 祖先层级过深", elementID)
}

// LoadProductArchElements 批量加载指定产品子树下的全部 PlatformArchElement（含自身 product 节点）。
func LoadProductArchElements(db *gorm.DB, productID uint) ([]PlatformArchElement, error) {
	if db == nil || productID == 0 {
		return nil, nil
	}
	var all []PlatformArchElement
	if err := db.Order("id ASC").Find(&all).Error; err != nil {
		return nil, err
	}
	byID := make(map[uint]PlatformArchElement, len(all))
	for _, el := range all {
		byID[el.ID] = el
	}
	prod, ok := byID[productID]
	if !ok || prod.Type != ArchElemTypeProduct {
		return nil, gorm.ErrRecordNotFound
	}

	belongsToProduct := func(el PlatformArchElement) bool {
		cur := el
		for depth := 0; depth < 32; depth++ {
			if cur.ID == productID && cur.Type == ArchElemTypeProduct {
				return true
			}
			if cur.ParentID == nil || *cur.ParentID == 0 {
				return false
			}
			next, exists := byID[*cur.ParentID]
			if !exists {
				return false
			}
			cur = next
		}
		return false
	}

	out := make([]PlatformArchElement, 0)
	for _, el := range all {
		if belongsToProduct(el) {
			out = append(out, el)
		}
	}
	return out, nil
}

// TestProductTreeFixtures 供单测与 seed 工具快速构造的平台四级树夹具。
type TestProductTreeFixtures struct {
	Product   PlatformArchElement
	Subsystem PlatformArchElement
	Group     PlatformArchElement
	Module    PlatformArchElement
}

// SeedTestProductTree 在隔离测试库中幂等创建一个标准四级产品树（product -> subsystem -> group -> module）。
func SeedTestProductTree(db *gorm.DB, identifier string, ownerID *uint) (TestProductTreeFixtures, error) {
	var out TestProductTreeFixtures
	if db == nil {
		return out, fmt.Errorf("db 不能为空")
	}
	ident := strings.ToUpper(strings.TrimSpace(identifier))
	if ident == "" {
		ident = "PRODUCT_A"
	}

	var prod PlatformArchElement
	if err := db.Where("identifier = ? AND type = ?", ident, ArchElemTypeProduct).First(&prod).Error; err != nil {
		prod = PlatformArchElement{
			Identifier: ident,
			NameCn:     ident + " 产品",
			NameEn:     ident,
			Type:       ArchElemTypeProduct,
			OwnerID:    ownerID,
		}
		if err := db.Create(&prod).Error; err != nil {
			return out, err
		}
	}

	subIdent := ident + "_SUB"
	var sub PlatformArchElement
	if err := db.Where("identifier = ? AND type = ? AND parent_id = ?", subIdent, ArchElemTypeSubsystem, prod.ID).First(&sub).Error; err != nil {
		pid := prod.ID
		sub = PlatformArchElement{
			Identifier: subIdent,
			NameCn:     ident + " 子系统",
			NameEn:     subIdent,
			Type:       ArchElemTypeSubsystem,
			ParentID:   &pid,
			OwnerID:    ownerID,
		}
		if err := db.Create(&sub).Error; err != nil {
			return out, err
		}
	}

	grpIdent := ident + "_GRP"
	var grp PlatformArchElement
	if err := db.Where("identifier = ? AND type = ? AND parent_id = ?", grpIdent, ArchElemTypeGroup, sub.ID).First(&grp).Error; err != nil {
		pid := sub.ID
		grp = PlatformArchElement{
			Identifier: grpIdent,
			NameCn:     ident + " 功能组",
			NameEn:     grpIdent,
			Type:       ArchElemTypeGroup,
			ParentID:   &pid,
			OwnerID:    ownerID,
		}
		if err := db.Create(&grp).Error; err != nil {
			return out, err
		}
	}

	modIdent := ident + "_MOD"
	var mod PlatformArchElement
	if err := db.Where("identifier = ? AND type = ? AND parent_id = ?", modIdent, ArchElemTypeModule, grp.ID).First(&mod).Error; err != nil {
		pid := grp.ID
		mod = PlatformArchElement{
			Identifier: modIdent,
			NameCn:     ident + " 模块",
			NameEn:     modIdent,
			Type:       ArchElemTypeModule,
			ParentID:   &pid,
			OwnerID:    ownerID,
		}
		if err := db.Create(&mod).Error; err != nil {
			return out, err
		}
	}

	return TestProductTreeFixtures{
		Product:   prod,
		Subsystem: sub,
		Group:     grp,
		Module:    mod,
	}, nil
}
