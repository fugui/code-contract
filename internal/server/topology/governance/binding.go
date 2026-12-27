package governance

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrBindingNotFound            = errors.New("模块与标准架构进程绑定关系不存在")
	ErrBindingForbidden           = errors.New("无权管理该功能模块的物理进程绑定（需模块/子系统/产品负责人或管理员权限）")
	ErrBindingCrossProduct        = errors.New("模块与目标标准架构进程不属于同一产品，禁止跨产品绑定")
	ErrBindingArchProcessNotFound = errors.New("目标标准架构进程不存在")
	ErrInvalidBindingSource       = errors.New("非法的绑定来源 binding_source")
	ErrInvalidBindingConfidence   = errors.New("非法的绑定置信度 confidence")
)

// BindingQuery N:M 绑定列表过滤参数 (ADR-36 §4 & §6.3)
type BindingQuery struct {
	ProductID       uint
	ModuleElementID *uint
	ArchProcessID   *uint64
	BindingSource   string
}

// BindingDTO Module <-> ArchProcess 绑定传输对象（含模块、子系统与标准进程摘要）
type BindingDTO struct {
	ID                   uint64    `json:"id"`
	ProductID            uint      `json:"product_id"`
	ModuleElementID      uint      `json:"module_element_id"`
	ArchProcessID        uint64    `json:"arch_process_id"`
	BindingSource        string    `json:"binding_source"`
	Confidence           string    `json:"confidence"`
	ArtifactHint         string    `json:"artifact_hint"`
	CreatedBy            uint      `json:"created_by"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
	ModuleCode           string    `json:"module_code"`
	ModuleName           string    `json:"module_name"`
	SubsystemID          *uint     `json:"subsystem_id,omitempty"`
	SubsystemName        string    `json:"subsystem_name,omitempty"`
	ArchProcessCode      string    `json:"arch_process_code"`
	ArchProcessName      string    `json:"arch_process_name"`
	ArchProcessLifecycle string    `json:"arch_process_lifecycle"`
}

// CreateBindingInput 创建单条 N:M 绑定入参
type CreateBindingInput struct {
	ProductID       uint
	ModuleElementID uint
	ArchProcessID   uint64
	BindingSource   string
	Confidence      string
	ArtifactHint    string
	Operator        archsnap.Operator
}

// CreateBindingResult 单条绑定创建结果（created=false 表示已存在幂等命中）
type CreateBindingResult struct {
	Binding BindingDTO `json:"binding"`
	Created bool       `json:"created"`
}

// BatchCreateBindingsResult 批量绑定结果
type BatchCreateBindingsResult struct {
	CreatedCount int          `json:"created_count"`
	SkippedCount int          `json:"skipped_count"`
	Items        []BindingDTO `json:"items"`
}

func normalizeBindingSource(raw string) (string, error) {
	v := strings.ToUpper(strings.TrimSpace(raw))
	if v == "" {
		return models.BindingSourceManual, nil
	}
	switch v {
	case models.BindingSourceManual,
		models.BindingSourceClaimAuto,
		models.BindingSourceArtifactMatch,
		models.BindingSourceSoMapMatch,
		models.BindingSourceProtoInferred:
		return v, nil
	default:
		return "", ErrInvalidBindingSource
	}
}

func normalizeBindingConfidence(raw, source string) (string, error) {
	v := strings.ToUpper(strings.TrimSpace(raw))
	if v == "" {
		if source == models.BindingSourceManual || source == models.BindingSourceClaimAuto {
			return models.BindingConfidenceHigh, nil
		}
		return "", nil
	}
	switch v {
	case models.BindingConfidenceHigh,
		models.BindingConfidenceMedium,
		models.BindingConfidenceLow:
		return v, nil
	default:
		return "", ErrInvalidBindingConfidence
	}
}

func buildBindingDTO(b models.ModuleProcessBinding, snap *archsnap.ProductArchSnapshot, apMap map[uint64]models.ArchProcess) BindingDTO {
	dto := BindingDTO{
		ID:              b.ID,
		ProductID:       b.ProductID,
		ModuleElementID: b.ModuleElementID,
		ArchProcessID:   b.ArchProcessID,
		BindingSource:   b.BindingSource,
		Confidence:      b.Confidence,
		ArtifactHint:    b.ArtifactHint,
		CreatedBy:       b.CreatedBy,
		CreatedAt:       b.CreatedAt,
		UpdatedAt:       b.UpdatedAt,
	}
	if snap != nil {
		if sum := snap.ModuleSummary(b.ModuleElementID); sum != nil {
			dto.ModuleCode = sum.Code
			dto.ModuleName = sum.Name
			if sum.SubsystemID > 0 {
				sid := sum.SubsystemID
				dto.SubsystemID = &sid
			}
			dto.SubsystemName = sum.SubsystemName
		} else if prof, ok := snap.ProfilesByElemID[b.ModuleElementID]; ok {
			dto.ModuleCode = prof.CachedIdentifier
			if prof.CachedName != "" {
				dto.ModuleName = prof.CachedName + " (已移除)"
			} else {
				dto.ModuleName = fmt.Sprintf("module#%d (已移除)", b.ModuleElementID)
			}
		}
	}
	if ap, ok := apMap[b.ArchProcessID]; ok {
		dto.ArchProcessCode = ap.Code
		dto.ArchProcessName = ap.Name
		dto.ArchProcessLifecycle = ap.Lifecycle
	}
	return dto
}

func hydrateBindings(db *gorm.DB, productID uint, rows []models.ModuleProcessBinding) ([]BindingDTO, error) {
	items := make([]BindingDTO, 0, len(rows))
	if len(rows) == 0 {
		return items, nil
	}
	snap, err := archsnap.LoadProductArchSnapshot(db, productID)
	if err != nil {
		return nil, err
	}
	procIDs := make([]uint64, 0, len(rows))
	seenProc := make(map[uint64]bool, len(rows))
	for _, r := range rows {
		if !seenProc[r.ArchProcessID] {
			seenProc[r.ArchProcessID] = true
			procIDs = append(procIDs, r.ArchProcessID)
		}
	}
	var aps []models.ArchProcess
	if len(procIDs) > 0 {
		if err := db.Where("id IN ?", procIDs).Find(&aps).Error; err != nil {
			return nil, err
		}
	}
	apMap := make(map[uint64]models.ArchProcess, len(aps))
	for _, ap := range aps {
		apMap[ap.ID] = ap
	}
	for _, r := range rows {
		items = append(items, buildBindingDTO(r, snap, apMap))
	}
	return items, nil
}

// ListModuleProcessBindings 查询指定产品下的模块与标准架构进程 N:M 绑定列表。
func ListModuleProcessBindings(db *gorm.DB, query BindingQuery) ([]BindingDTO, error) {
	q := db.Model(&models.ModuleProcessBinding{}).Where("product_id = ?", query.ProductID)
	if query.ModuleElementID != nil && *query.ModuleElementID > 0 {
		q = q.Where("module_element_id = ?", *query.ModuleElementID)
	}
	if query.ArchProcessID != nil && *query.ArchProcessID > 0 {
		q = q.Where("arch_process_id = ?", *query.ArchProcessID)
	}
	if src := strings.TrimSpace(query.BindingSource); src != "" {
		normSrc, err := normalizeBindingSource(src)
		if err != nil {
			return nil, err
		}
		q = q.Where("binding_source = ?", normSrc)
	}
	var rows []models.ModuleProcessBinding
	if err := q.Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return hydrateBindings(db, query.ProductID, rows)
}

func createModuleProcessBindingTx(tx *gorm.DB, in CreateBindingInput) (*CreateBindingResult, error) {
	src, err := normalizeBindingSource(in.BindingSource)
	if err != nil {
		return nil, err
	}
	conf, err := normalizeBindingConfidence(in.Confidence, src)
	if err != nil {
		return nil, err
	}

	elem, prof, err := archsnap.ResolveAndValidateModuleElement(tx, in.ProductID, in.ModuleElementID)
	if err != nil {
		return nil, err
	}
	if prof != nil && prof.ModuleKind == models.ModuleKindContractLib {
		return nil, archsnap.ErrContractLibNoProcess
	}
	if !canOperateModuleElement(tx, in.Operator, elem.ID) {
		return nil, ErrBindingForbidden
	}

	var ap models.ArchProcess
	if err := tx.First(&ap, in.ArchProcessID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrBindingArchProcessNotFound
		}
		return nil, err
	}
	if ap.ProductID != in.ProductID {
		return nil, ErrBindingCrossProduct
	}

	var existing models.ModuleProcessBinding
	if err := tx.Where("module_element_id = ? AND arch_process_id = ?", elem.ID, ap.ID).First(&existing).Error; err == nil {
		dtos, hErr := hydrateBindings(tx, in.ProductID, []models.ModuleProcessBinding{existing})
		if hErr != nil {
			return nil, hErr
		}
		return &CreateBindingResult{Binding: dtos[0], Created: false}, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	if err := archsnap.AssertContractImplProcessDisjoint(tx, uint64(elem.ID), nil, &ap.ID); err != nil {
		return nil, err
	}

	if _, err := models.EnsureArchProfile(tx, in.ProductID, *elem, in.Operator.UserID); err != nil {
		return nil, err
	}

	row := models.ModuleProcessBinding{
		ProductID:       in.ProductID,
		ModuleElementID: elem.ID,
		ArchProcessID:   ap.ID,
		BindingSource:   src,
		Confidence:      conf,
		ArtifactHint:    strings.TrimSpace(in.ArtifactHint),
		CreatedBy:       in.Operator.UserID,
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "module_element_id"}, {Name: "arch_process_id"}},
		DoNothing: true,
	}).Create(&row).Error; err != nil {
		return nil, err
	}

	created := row.ID > 0
	if err := tx.Where("module_element_id = ? AND arch_process_id = ?", elem.ID, ap.ID).First(&existing).Error; err != nil {
		return nil, err
	}
	dtos, err := hydrateBindings(tx, in.ProductID, []models.ModuleProcessBinding{existing})
	if err != nil {
		return nil, err
	}
	return &CreateBindingResult{Binding: dtos[0], Created: created}, nil
}

// CreateModuleProcessBinding 新增模块与标准架构进程 N:M 绑定（校验同产品、ACTIVE、非 CONTRACT_LIB、A-09 及负责人权限）。
func CreateModuleProcessBinding(db *gorm.DB, in CreateBindingInput) (*CreateBindingResult, error) {
	var res *CreateBindingResult
	err := db.Transaction(func(tx *gorm.DB) error {
		var txErr error
		res, txErr = createModuleProcessBindingTx(tx, in)
		return txErr
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// BatchCreateModuleProcessBindings 在单个数据库事务内批量幂等创建 N:M 绑定（同批次重复对计为跳过）。
func BatchCreateModuleProcessBindings(db *gorm.DB, productID uint, op archsnap.Operator, items []CreateBindingInput) (*BatchCreateBindingsResult, error) {
	result := &BatchCreateBindingsResult{
		Items: make([]BindingDTO, 0, len(items)),
	}
	if len(items) == 0 {
		return result, nil
	}

	type pairKey struct {
		modID  uint
		procID uint64
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		seen := make(map[pairKey]bool, len(items))
		for _, item := range items {
			item.ProductID = productID
			item.Operator = op
			res, txErr := createModuleProcessBindingTx(tx, item)
			if txErr != nil {
				return txErr
			}
			pk := pairKey{modID: item.ModuleElementID, procID: item.ArchProcessID}
			if seen[pk] || !res.Created {
				result.SkippedCount++
			} else {
				result.CreatedCount++
			}
			if !seen[pk] {
				seen[pk] = true
				result.Items = append(result.Items, res.Binding)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// DeleteModuleProcessBinding 删除指定的模块与标准架构进程 N:M 绑定（校验同产品归属与模块负责人/管理员权限）。
func DeleteModuleProcessBinding(db *gorm.DB, productID uint, bindingID uint64, op archsnap.Operator) (*BindingDTO, error) {
	var row models.ModuleProcessBinding
	if err := db.First(&row, bindingID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrBindingNotFound
		}
		return nil, err
	}
	if row.ProductID != productID {
		return nil, ErrBindingNotFound
	}
	if !canOperateModuleElement(db, op, row.ModuleElementID) {
		return nil, ErrBindingForbidden
	}

	dtos, err := hydrateBindings(db, productID, []models.ModuleProcessBinding{row})
	if err != nil {
		return nil, err
	}

	if err := db.Delete(&models.ModuleProcessBinding{}, row.ID).Error; err != nil {
		return nil, err
	}
	ignoreKey := fmt.Sprintf("proc:%d:mod:%d", row.ArchProcessID, row.ModuleElementID)
	if _, igErr := IgnoreBindingRecommendations(db, productID, []string{ignoreKey}, op.UserID); igErr != nil {
		return nil, igErr
	}
	return &dtos[0], nil
}
