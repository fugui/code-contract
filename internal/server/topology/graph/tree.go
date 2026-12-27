package graph

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// MaxGroupTreeDepth 功能组最大自嵌套层级深度
	MaxGroupTreeDepth = 8
)

var (
	ErrNotImplemented          = errors.New("topology: not implemented")
	ErrSubsystemNotFound       = errors.New("子系统不存在")
	ErrGroupNotFound           = errors.New("功能组不存在")
	ErrParentGroupNotFound     = errors.New("目标父功能组不存在")
	ErrInvalidCodeFormat       = errors.New("架构元素编码格式不合法（须为 2~64 位大写字母、数字、下划线或中划线）")
	ErrInvalidName             = errors.New("架构元素名称不能为空且长度不得超过 128 个字符")
	ErrDuplicateCode           = errors.New("架构元素编码已存在")
	ErrModuleNotEmpty          = errors.New("功能模块仍存在已声明接口契约或进程承载关联，禁止删除")
	ErrInvalidBaseProcessScope = errors.New("公共基线进程仅允许绑定 SHARED 公共 Agent 下的业务进程")
)

// ArchElementTreeNode GET /api/arch/elements/tree 返回的只读平台四级树节点（兼容 module 直挂 subsystem）。
type ArchElementTreeNode struct {
	ID                uint                   `json:"id"`
	Identifier        string                 `json:"identifier"`
	Code              string                 `json:"code"`
	Name              string                 `json:"name"`
	NameCn            string                 `json:"name_cn"`
	NameEn            string                 `json:"name_en"`
	Type              string                 `json:"type"` // subsystem | group | module
	ParentID          *uint                  `json:"parent_id,omitempty"`
	SubsystemID       uint                   `json:"subsystem_id,omitempty"`
	OwnerID           *uint                  `json:"owner_id,omitempty"`
	OwnerName         string                 `json:"owner_name,omitempty"`
	RepoID            *uint                  `json:"repo_id,omitempty"`
	Subdirectory      string                 `json:"subdirectory,omitempty"`
	Artifacts         string                 `json:"artifacts,omitempty"`
	FDCode            string                 `json:"fd_code,omitempty"`
	RelatedDevelopers []uint                 `json:"related_developers,omitempty"`
	Description       string                 `json:"description,omitempty"`
	LayerLevel        int                    `json:"layer_level"`
	EffectiveLayer    int                    `json:"effective_layer"`
	ModuleKind        string                 `json:"module_kind,omitempty"`
	Status            string                 `json:"status"`
	BoundProcessCount int                    `json:"bound_process_count"`
	ServiceCount      int                    `json:"service_count"`
	RecommendationCnt int                    `json:"recommendation_count"`
	Children          []*ArchElementTreeNode `json:"children"`
}

// DetachedArchProfileDTO 已断链的平台元素治理扩展摘要。
type DetachedArchProfileDTO struct {
	ID               uint64 `json:"id"`
	ArchElementID    uint   `json:"arch_element_id"`
	ElementType      string `json:"element_type"`
	CachedIdentifier string `json:"cached_identifier"`
	CachedName       string `json:"cached_name"`
	CachedParentID   *uint  `json:"cached_parent_id,omitempty"`
	DetachedReason   string `json:"detached_reason"`
	LayerLevel       int    `json:"layer_level"`
	ModuleKind       string `json:"module_kind"`
	BoundProcessCnt  int    `json:"bound_process_count"`
	ServiceCount     int    `json:"service_count"`
}

// ProductElementsTreeResp GET /api/arch/elements/tree 响应体。
type ProductElementsTreeResp struct {
	ProductID        uint                     `json:"product_id"`
	Items            []*ArchElementTreeNode   `json:"items"`
	DetachedProfiles []DetachedArchProfileDTO `json:"detached_profiles"`
	SubsystemCount   int                      `json:"subsystem_count"`
	ModuleCount      int                      `json:"module_count"`
}

// BuildProductElementsTree 实时组装当前产品 code-bench 四级逻辑树，兼容 module 直挂 subsystem，
// 并叠加 contract_arch_profiles、已绑进程数、已认领服务数与 DETACHED 孤儿清单。
func BuildProductElementsTree(db *gorm.DB, productID uint, search string) (*ProductElementsTreeResp, error) {
	resp := &ProductElementsTreeResp{
		ProductID:        productID,
		Items:            make([]*ArchElementTreeNode, 0),
		DetachedProfiles: make([]DetachedArchProfileDTO, 0),
	}
	if db == nil {
		return resp, nil
	}

	snap, err := archsnap.LoadProductArchSnapshot(db, productID)
	if err != nil {
		return nil, err
	}

	// 批量查负责人展示名
	ownerIDSet := make(map[uint]struct{})
	for _, el := range snap.Elements {
		if el.OwnerID != nil && *el.OwnerID > 0 {
			ownerIDSet[*el.OwnerID] = struct{}{}
		}
	}
	ownerNames := make(map[uint]string, len(ownerIDSet))
	if len(ownerIDSet) > 0 {
		ids := make([]uint, 0, len(ownerIDSet))
		for id := range ownerIDSet {
			ids = append(ids, id)
		}
		var users []models.User
		if uErr := db.Select("id, name, username").Where("id IN ?", ids).Find(&users).Error; uErr == nil {
			for _, u := range users {
				if strings.TrimSpace(u.Name) != "" {
					ownerNames[u.ID] = u.Name
				} else {
					ownerNames[u.ID] = u.Username
				}
			}
		}
	}

	// 统计模块已认领服务数
	type modSvcCountRow struct {
		ModuleElementID uint
		Cnt             int
	}
	svcCountByMod := make(map[uint]int)
	var svcRows []modSvcCountRow
	sq := db.Model(&models.ModuleService{}).
		Select("module_element_id, COUNT(*) AS cnt").
		Where("module_element_id IS NOT NULL")
	if productID > 0 {
		sq = sq.Where("product_id = ?", productID)
	}
	if err := sq.Group("module_element_id").Scan(&svcRows).Error; err == nil {
		for _, r := range svcRows {
			svcCountByMod[r.ModuleElementID] = r.Cnt
		}
	}

	nodeMap := make(map[uint]*ArchElementTreeNode, len(snap.Elements))
	for _, el := range snap.Elements {
		if el.Type == models.ArchElemTypeProduct {
			continue
		}
		prof, hasProf := snap.ProfilesByElemID[el.ID]
		ownLayer := 0
		modKind := ""
		status := models.ArchProfileStatusActive
		if hasProf {
			ownLayer = prof.LayerLevel
			if prof.Status != "" {
				status = prof.Status
			}
		}
		if el.Type == models.ArchElemTypeModule {
			modKind = snap.ModuleKind(el.ID)
			resp.ModuleCount++
		} else if el.Type == models.ArchElemTypeSubsystem {
			resp.SubsystemCount++
		}
		subID := uint(0)
		if sub := snap.SubsystemOf(el.ID); sub != nil {
			subID = sub.ID
		}
		ownerName := ""
		if el.OwnerID != nil {
			ownerName = ownerNames[*el.OwnerID]
		}
		nodeMap[el.ID] = &ArchElementTreeNode{
			ID:                el.ID,
			Identifier:        el.Identifier,
			Code:              el.Identifier,
			Name:              el.DisplayName(),
			NameCn:            el.NameCn,
			NameEn:            el.NameEn,
			Type:              el.Type,
			ParentID:          el.ParentID,
			SubsystemID:       subID,
			OwnerID:           el.OwnerID,
			OwnerName:         ownerName,
			RepoID:            el.RepoID,
			Subdirectory:      el.Subdirectory,
			Artifacts:         el.Artifacts,
			FDCode:            el.FDCode,
			RelatedDevelopers: archsnap.ParseRelatedDeveloperIDs(el.RelatedDevelopers),
			Description:       el.Description,
			LayerLevel:        ownLayer,
			EffectiveLayer:    snap.EffectiveLayer(el.ID),
			ModuleKind:        modKind,
			Status:            status,
			BoundProcessCount: len(snap.BoundArchProcessIDs(el.ID)),
			ServiceCount:      svcCountByMod[el.ID],
			Children:          make([]*ArchElementTreeNode, 0),
		}
	}

	roots := make([]*ArchElementTreeNode, 0)
	for _, el := range snap.Elements {
		if el.Type == models.ArchElemTypeProduct {
			continue
		}
		node := nodeMap[el.ID]
		if el.Type == models.ArchElemTypeSubsystem || el.ParentID == nil {
			roots = append(roots, node)
			continue
		}
		if parentNode, ok := nodeMap[*el.ParentID]; ok {
			parentNode.Children = append(parentNode.Children, node)
		} else {
			roots = append(roots, node)
		}
	}

	// 按关键字过滤树（保留命中节点及其祖先链路）
	kw := strings.ToLower(strings.TrimSpace(search))
	if kw != "" {
		var filterNode func(n *ArchElementTreeNode) *ArchElementTreeNode
		filterNode = func(n *ArchElementTreeNode) *ArchElementTreeNode {
			matchedSelf := strings.Contains(strings.ToLower(n.Identifier), kw) ||
				strings.Contains(strings.ToLower(n.Name), kw) ||
				strings.Contains(strings.ToLower(n.NameEn), kw) ||
				strings.Contains(strings.ToLower(n.Artifacts), kw)
			keptChildren := make([]*ArchElementTreeNode, 0)
			for _, ch := range n.Children {
				if fc := filterNode(ch); fc != nil {
					keptChildren = append(keptChildren, fc)
				}
			}
			if matchedSelf || len(keptChildren) > 0 {
				cp := *n
				if matchedSelf {
					cp.Children = n.Children
				} else {
					cp.Children = keptChildren
				}
				return &cp
			}
			return nil
		}
		filtered := make([]*ArchElementTreeNode, 0, len(roots))
		for _, r := range roots {
			if fr := filterNode(r); fr != nil {
				filtered = append(filtered, fr)
			}
		}
		roots = filtered
	}

	resp.Items = roots

	// 收集 DETACHED 孤儿 Profile 清单
	detached := make([]DetachedArchProfileDTO, 0)
	for _, p := range snap.ProfilesByElemID {
		_, stillInProduct := snap.ElementsByID[p.ArchElementID]
		if p.Status == models.ArchProfileStatusDetached || !stillInProduct {
			reason := p.DetachedReason
			if reason == "" && !stillInProduct {
				reason = models.DetachedReasonElementDeleted
			}
			detached = append(detached, DetachedArchProfileDTO{
				ID:               p.ID,
				ArchElementID:    p.ArchElementID,
				ElementType:      p.ElementType,
				CachedIdentifier: p.CachedIdentifier,
				CachedName:       p.CachedName,
				CachedParentID:   p.CachedParentID,
				DetachedReason:   reason,
				LayerLevel:       p.LayerLevel,
				ModuleKind:       p.ModuleKind,
				BoundProcessCnt:  len(snap.BoundArchProcessIDs(p.ArchElementID)),
				ServiceCount:     svcCountByMod[p.ArchElementID],
			})
		}
	}
	sort.Slice(detached, func(i, j int) bool { return detached[i].ArchElementID < detached[j].ArchElementID })
	resp.DetachedProfiles = detached

	return resp, nil
}

// UpsertArchProfileInput PUT /api/arch/profiles/:elementId 入参。
type UpsertArchProfileInput struct {
	LayerLevel *int
	ModuleKind *string
	OperatorID uint
}

// UpsertArchProfile 维护子系统/模块的契约领域扩展属性（layer_level、module_kind）并刷新快照。
func UpsertArchProfile(db *gorm.DB, productID uint, elementID uint, in UpsertArchProfileInput) (*models.ArchProfile, error) {
	if db == nil || elementID == 0 {
		return nil, archsnap.ErrElementNotFound
	}
	if err := archsnap.ValidateLayerLevelPtr(in.LayerLevel); err != nil {
		return nil, err
	}

	var elem models.PlatformArchElement
	if err := db.First(&elem, elementID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, archsnap.ErrElementNotFound
		}
		return nil, err
	}
	if elem.Type != models.ArchElemTypeSubsystem && elem.Type != models.ArchElemTypeModule {
		return nil, archsnap.ErrElementTypeInvalid
	}

	resolvedPID, err := models.ResolveElementProductID(db, elem.ID)
	if err == nil && productID > 0 && resolvedPID != productID {
		return nil, archsnap.ErrElementNotFound
	}
	effectivePID := productID
	if effectivePID == 0 && resolvedPID > 0 {
		effectivePID = resolvedPID
	}

	var existing models.ArchProfile
	hasExisting := db.Where("arch_element_id = ?", elem.ID).First(&existing).Error == nil
	if hasExisting && existing.Status == models.ArchProfileStatusDetached {
		return nil, archsnap.ErrElementDetached
	}

	targetLayer := 0
	if hasExisting {
		targetLayer = existing.LayerLevel
	}
	if in.LayerLevel != nil {
		targetLayer = *in.LayerLevel
	}

	targetKind := models.ModuleKindBusiness
	if hasExisting && existing.ModuleKind != "" {
		targetKind = existing.ModuleKind
	}
	if in.ModuleKind != nil {
		k := strings.ToUpper(strings.TrimSpace(*in.ModuleKind))
		if k != models.ModuleKindBusiness && k != models.ModuleKindContractLib {
			return nil, fmt.Errorf("非法的 module_kind: %s（仅支持 BUSINESS 或 CONTRACT_LIB）", k)
		}
		if elem.Type != models.ArchElemTypeModule && k == models.ModuleKindContractLib {
			return nil, errors.New("仅 module 类型节点支持设置为 CONTRACT_LIB")
		}
		targetKind = k
	}

	var result models.ArchProfile
	txErr := db.Transaction(func(tx *gorm.DB) error {
		if elem.Type == models.ArchElemTypeModule && targetKind == models.ModuleKindContractLib {
			var bindCnt int64
			if err := tx.Model(&models.ModuleProcessBinding{}).Where("module_element_id = ?", elem.ID).Count(&bindCnt).Error; err != nil {
				return err
			}
			if bindCnt > 0 {
				return archsnap.ErrContractLibNoProcess
			}
			var svcCnt int64
			if err := tx.Model(&models.ModuleService{}).Where("module_element_id = ?", elem.ID).Count(&svcCnt).Error; err != nil {
				return err
			}
			if svcCnt > 0 {
				return archsnap.ErrContractLibNoProvide
			}
			var depCnt int64
			if err := tx.Model(&models.ModuleDependency{}).Where("consumer_element_id = ?", elem.ID).Count(&depCnt).Error; err != nil {
				return err
			}
			if depCnt > 0 {
				return archsnap.ErrContractLibNoDepend
			}
		}
		if elem.Type == models.ArchElemTypeModule && hasExisting && existing.ModuleKind == models.ModuleKindContractLib && targetKind == models.ModuleKindBusiness {
			var contractCnt int64
			if err := tx.Model(&models.ServiceContract{}).Where("definer_element_id = ?", elem.ID).Count(&contractCnt).Error; err != nil {
				return err
			}
			if contractCnt > 0 {
				return archsnap.ErrContractLibCannotSwitchToBusiness
			}
		}

		row := models.ArchProfile{
			ProductID:        effectivePID,
			ArchElementID:    elem.ID,
			ElementType:      elem.Type,
			LayerLevel:       targetLayer,
			ModuleKind:       targetKind,
			Status:           models.ArchProfileStatusActive,
			DetachedReason:   "",
			CachedIdentifier: strings.TrimSpace(elem.Identifier),
			CachedName:       elem.DisplayName(),
			CachedParentID:   elem.ParentID,
			CreatedBy:        in.OperatorID,
			UpdatedBy:        in.OperatorID,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "arch_element_id"}},
			DoUpdates: clause.Assignments(map[string]any{
				"product_id":        effectivePID,
				"element_type":      elem.Type,
				"layer_level":       targetLayer,
				"module_kind":       targetKind,
				"status":            models.ArchProfileStatusActive,
				"detached_reason":   "",
				"cached_identifier": row.CachedIdentifier,
				"cached_name":       row.CachedName,
				"cached_parent_id":  row.CachedParentID,
				"updated_by":        in.OperatorID,
			}),
		}).Create(&row).Error; err != nil {
			return err
		}

		if in.LayerLevel != nil {
			if err := archsnap.ValidateAllTopologyLayerAndCycleConstraintsForProduct(tx, effectivePID); err != nil {
				return err
			}
		}
		return tx.Where("arch_element_id = ?", elem.ID).First(&result).Error
	})
	if txErr != nil {
		return nil, txErr
	}
	return &result, nil
}
