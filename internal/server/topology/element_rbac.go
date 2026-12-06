package topology

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"code-contract/models"
	"gorm.io/gorm"
)

var (
	ErrElementNotFound     = errors.New("平台逻辑架构元素不存在或不属于当前产品")
	ErrElementDetached     = errors.New("平台逻辑架构元素已失效 (DETACHED)，请先迁移重绑")
	ErrElementTypeInvalid  = errors.New("平台逻辑架构元素类型不匹配")
	ErrContractLibHasProcs = errors.New("该模块已绑定物理进程，请先解绑后再切换为 CONTRACT_LIB")
	ErrElementAccessDenied = errors.New("无权操作该逻辑模块（需模块/子系统/产品负责人或管理员权限）")
)

// ProductArchSnapshot 某产品域下的只读逻辑架构 + ArchProfile + N:M 进程绑定内存快照。
type ProductArchSnapshot struct {
	ProductID        uint
	Elements         []models.PlatformArchElement
	ElementsByID     map[uint]models.PlatformArchElement
	ProfilesByElemID map[uint]models.ArchProfile
	BindingsByModID  map[uint][]models.ModuleProcessBinding
	BindingsByProcID map[uint64][]models.ModuleProcessBinding
}

// LoadProductArchSnapshot 批量加载指定产品的 PlatformArchElement、ArchProfile 与 ModuleProcessBinding。
func LoadProductArchSnapshot(db *gorm.DB, productID uint) (*ProductArchSnapshot, error) {
	snap := &ProductArchSnapshot{
		ProductID:        productID,
		ElementsByID:     make(map[uint]models.PlatformArchElement),
		ProfilesByElemID: make(map[uint]models.ArchProfile),
		BindingsByModID:  make(map[uint][]models.ModuleProcessBinding),
		BindingsByProcID: make(map[uint64][]models.ModuleProcessBinding),
	}
	if db == nil {
		return snap, nil
	}

	var elems []models.PlatformArchElement
	if productID > 0 {
		loaded, err := models.LoadProductArchElements(db, productID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		elems = loaded
	} else {
		if err := db.Order("id ASC").Find(&elems).Error; err != nil {
			return nil, err
		}
	}
	snap.Elements = elems
	for _, el := range elems {
		snap.ElementsByID[el.ID] = el
	}

	var profiles []models.ArchProfile
	pq := db.Model(&models.ArchProfile{})
	if productID > 0 {
		pq = pq.Where("product_id = ?", productID)
	}
	if err := pq.Order("id ASC").Find(&profiles).Error; err != nil {
		return nil, err
	}
	for _, p := range profiles {
		snap.ProfilesByElemID[p.ArchElementID] = p
	}

	var bindings []models.ModuleProcessBinding
	bq := db.Model(&models.ModuleProcessBinding{})
	if productID > 0 {
		bq = bq.Where("product_id = ?", productID)
	}
	if err := bq.Order("id ASC").Find(&bindings).Error; err != nil {
		return nil, err
	}
	for _, b := range bindings {
		snap.BindingsByModID[b.ModuleElementID] = append(snap.BindingsByModID[b.ModuleElementID], b)
		snap.BindingsByProcID[b.ArchProcessID] = append(snap.BindingsByProcID[b.ArchProcessID], b)
	}

	return snap, nil
}

// SubsystemOf 沿 parent_id 向上解析所属 subsystem（兼容 module 直挂 subsystem 无 group 场景）。
func (s *ProductArchSnapshot) SubsystemOf(elemID uint) *models.PlatformArchElement {
	if s == nil || elemID == 0 {
		return nil
	}
	cur, ok := s.ElementsByID[elemID]
	if !ok {
		return nil
	}
	visited := make(map[uint]struct{}, 16)
	for depth := 0; depth < 32; depth++ {
		if cur.Type == models.ArchElemTypeSubsystem {
			cp := cur
			return &cp
		}
		if cur.ParentID == nil || *cur.ParentID == 0 {
			return nil
		}
		if _, seen := visited[cur.ID]; seen {
			return nil
		}
		visited[cur.ID] = struct{}{}
		parent, exists := s.ElementsByID[*cur.ParentID]
		if !exists {
			return nil
		}
		cur = parent
	}
	return nil
}

// EffectiveLayer 返回模块或子系统的生效分层等级（模块层 > 0 覆盖子系统层，否则继承子系统层）。
func (s *ProductArchSnapshot) EffectiveLayer(elemID uint) int {
	if s == nil || elemID == 0 {
		return 0
	}
	if prof, ok := s.ProfilesByElemID[elemID]; ok && prof.LayerLevel > 0 {
		return prof.LayerLevel
	}
	if sub := s.SubsystemOf(elemID); sub != nil && sub.ID != elemID {
		if subProf, ok := s.ProfilesByElemID[sub.ID]; ok && subProf.LayerLevel > 0 {
			return subProf.LayerLevel
		}
	}
	return 0
}

// ModuleKind 返回模块的契约治理类型（默认 BUSINESS）。
func (s *ProductArchSnapshot) ModuleKind(elemID uint) string {
	if s != nil {
		if prof, ok := s.ProfilesByElemID[elemID]; ok && strings.TrimSpace(prof.ModuleKind) != "" {
			return prof.ModuleKind
		}
	}
	return models.ModuleKindBusiness
}

// ProfileStatus 返回节点状态（ACTIVE 或 DETACHED）。
func (s *ProductArchSnapshot) ProfileStatus(elemID uint) string {
	if s == nil {
		return models.ArchProfileStatusDetached
	}
	if prof, ok := s.ProfilesByElemID[elemID]; ok && prof.Status == models.ArchProfileStatusDetached {
		return models.ArchProfileStatusDetached
	}
	if _, exists := s.ElementsByID[elemID]; !exists {
		return models.ArchProfileStatusDetached
	}
	return models.ArchProfileStatusActive
}

// BoundArchProcessIDs 返回模块绑定的标准物理进程 ID 列表（有序去重）。
func (s *ProductArchSnapshot) BoundArchProcessIDs(moduleElemID uint) []uint64 {
	if s == nil {
		return nil
	}
	rows := s.BindingsByModID[moduleElemID]
	if len(rows) == 0 {
		return nil
	}
	seen := make(map[uint64]struct{}, len(rows))
	out := make([]uint64, 0, len(rows))
	for _, r := range rows {
		if r.ArchProcessID > 0 {
			if _, ok := seen[r.ArchProcessID]; !ok {
				seen[r.ArchProcessID] = struct{}{}
				out = append(out, r.ArchProcessID)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// PrimaryArchProcessID 返回模块的主物理进程 ID（多绑时返回最小 ID，无绑定返回 nil）。
func (s *ProductArchSnapshot) PrimaryArchProcessID(moduleElemID uint) *uint64 {
	ids := s.BoundArchProcessIDs(moduleElemID)
	if len(ids) == 0 {
		return nil
	}
	v := ids[0]
	return &v
}

// BoundModuleIDs 返回标准物理进程绑定的逻辑模块元素 ID 列表（有序去重）。
func (s *ProductArchSnapshot) BoundModuleIDs(archProcID uint64) []uint {
	if s == nil {
		return nil
	}
	rows := s.BindingsByProcID[archProcID]
	if len(rows) == 0 {
		return nil
	}
	seen := make(map[uint]struct{}, len(rows))
	out := make([]uint, 0, len(rows))
	for _, r := range rows {
		if r.ModuleElementID > 0 {
			if _, ok := seen[r.ModuleElementID]; !ok {
				seen[r.ModuleElementID] = struct{}{}
				out = append(out, r.ModuleElementID)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// ModuleSummary 构建模块只读摘要，若平台节点缺失/已移除则自动回退 ArchProfile 快照并追加 "(已移除)"。
func (s *ProductArchSnapshot) ModuleSummary(elemID uint) *models.ArchElementSummary {
	if s == nil || elemID == 0 {
		return nil
	}
	if el, ok := s.ElementsByID[elemID]; ok {
		sum := &models.ArchElementSummary{
			ID:         el.ID,
			Code:       el.Identifier,
			Identifier: el.Identifier,
			Name:       el.DisplayName(),
			LayerLevel: s.EffectiveLayer(el.ID),
			ModuleKind: s.ModuleKind(el.ID),
			Status:     s.ProfileStatus(el.ID),
			OwnerID:    el.OwnerID,
		}
		if sub := s.SubsystemOf(el.ID); sub != nil {
			sum.SubsystemID = sub.ID
			sum.SubsystemName = sub.DisplayName()
		}
		return sum
	}
	if prof, ok := s.ProfilesByElemID[elemID]; ok {
		name := strings.TrimSpace(prof.CachedName)
		if name == "" {
			name = strings.TrimSpace(prof.CachedIdentifier)
		}
		if name == "" {
			name = "未知模块"
		}
		if !strings.HasSuffix(name, "(已移除)") {
			name += " (已移除)"
		}
		return &models.ArchElementSummary{
			ID:         prof.ArchElementID,
			Code:       prof.CachedIdentifier,
			Identifier: prof.CachedIdentifier,
			Name:       name,
			LayerLevel: prof.LayerLevel,
			ModuleKind: prof.ModuleKind,
			Status:     models.ArchProfileStatusDetached,
		}
	}
	return nil
}

// EffectiveOwnerID 沿祖先链返回首个非空的 owner_id。
func (s *ProductArchSnapshot) EffectiveOwnerID(elemID uint) *uint {
	if s == nil || elemID == 0 {
		return nil
	}
	cur, ok := s.ElementsByID[elemID]
	if !ok {
		return nil
	}
	visited := make(map[uint]struct{}, 16)
	for depth := 0; depth < 32; depth++ {
		if cur.OwnerID != nil && *cur.OwnerID > 0 {
			v := *cur.OwnerID
			return &v
		}
		if cur.ParentID == nil || *cur.ParentID == 0 {
			return nil
		}
		if _, seen := visited[cur.ID]; seen {
			return nil
		}
		visited[cur.ID] = struct{}{}
		next, exists := s.ElementsByID[*cur.ParentID]
		if !exists {
			return nil
		}
		cur = next
	}
	return nil
}

// IsUserElementStakeholder 沿 architecture_elements 祖先链判定用户是否为该元素或其祖先的 owner_id，
// 可选同时检查节点自身的 related_developers。
func IsUserElementStakeholder(db *gorm.DB, elemID uint, userID uint, includeDevelopers bool) bool {
	if db == nil || elemID == 0 || userID == 0 {
		return false
	}
	curID := elemID
	visited := make(map[uint]struct{}, 16)
	for depth := 0; depth < 32; depth++ {
		if _, seen := visited[curID]; seen {
			return false
		}
		visited[curID] = struct{}{}
		var el models.PlatformArchElement
		if err := db.Select("id, type, parent_id, owner_id, related_developers").First(&el, curID).Error; err != nil {
			return false
		}
		if el.OwnerID != nil && *el.OwnerID == userID {
			return true
		}
		if depth == 0 && includeDevelopers && hasRelatedDeveloper(el.RelatedDevelopers, userID) {
			return true
		}
		if el.ParentID == nil || *el.ParentID == 0 {
			return false
		}
		curID = *el.ParentID
	}
	return false
}

// IsUserStakeholderInSnapshot 在内存快照中判定用户是否为元素祖先链 owner 或 related_developer。
func (s *ProductArchSnapshot) IsUserStakeholderInSnapshot(elemID uint, userID uint, includeDevelopers bool) bool {
	if s == nil || elemID == 0 || userID == 0 {
		return false
	}
	cur, ok := s.ElementsByID[elemID]
	if !ok {
		return false
	}
	visited := make(map[uint]struct{}, 16)
	for depth := 0; depth < 32; depth++ {
		if cur.OwnerID != nil && *cur.OwnerID == userID {
			return true
		}
		if depth == 0 && includeDevelopers && hasRelatedDeveloper(cur.RelatedDevelopers, userID) {
			return true
		}
		if cur.ParentID == nil || *cur.ParentID == 0 {
			return false
		}
		if _, seen := visited[cur.ID]; seen {
			return false
		}
		visited[cur.ID] = struct{}{}
		next, exists := s.ElementsByID[*cur.ParentID]
		if !exists {
			return false
		}
		cur = next
	}
	return false
}

// ParseRelatedDeveloperIDs 从 related_developers JSON 抽取用户 ID 列表（兼容 []uint 与 [{id/user_id}]）。
func ParseRelatedDeveloperIDs(raw []byte) []uint {
	if len(raw) == 0 {
		return nil
	}
	var ids []uint
	if err := json.Unmarshal(raw, &ids); err == nil {
		return ids
	}
	var objs []struct {
		ID     uint `json:"id"`
		UserID uint `json:"user_id"`
	}
	if err := json.Unmarshal(raw, &objs); err == nil {
		out := make([]uint, 0, len(objs))
		for _, o := range objs {
			if o.UserID > 0 {
				out = append(out, o.UserID)
			} else if o.ID > 0 {
				out = append(out, o.ID)
			}
		}
		return out
	}
	return nil
}

func hasRelatedDeveloper(raw []byte, userID uint) bool {
	for _, id := range ParseRelatedDeveloperIDs(raw) {
		if id == userID {
			return true
		}
	}
	return false
}

// ResolveAndValidateModuleElement 校验目标元素在当前产品中存在、类型为 module 且未 DETACHED。
func ResolveAndValidateModuleElement(db *gorm.DB, productID uint, moduleElemID uint) (*models.PlatformArchElement, *models.ArchProfile, error) {
	if db == nil || moduleElemID == 0 {
		return nil, nil, ErrModuleNotFound
	}
	var elem models.PlatformArchElement
	if err := db.First(&elem, moduleElemID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrModuleNotFound
		}
		return nil, nil, err
	}
	if elem.Type != models.ArchElemTypeModule {
		return nil, nil, ErrElementTypeInvalid
	}
	resolvedPID, err := models.ResolveElementProductID(db, elem.ID)
	if err == nil && productID > 0 && resolvedPID != productID {
		return nil, nil, ErrModuleNotFound
	}
	var prof models.ArchProfile
	if pErr := db.Where("arch_element_id = ?", elem.ID).First(&prof).Error; pErr == nil {
		if prof.Status == models.ArchProfileStatusDetached {
			return &elem, &prof, ErrElementDetached
		}
		return &elem, &prof, nil
	}
	return &elem, nil, nil
}
