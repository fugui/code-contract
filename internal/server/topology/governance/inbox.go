package governance

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/internal/server/topology/graph"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/gorm"
)

const (
	InboxKindUnclaimed             = "UNCLAIMED"
	InboxKindMultiHost             = "MULTI_HOST"
	InboxKindPlacementDrift        = "PLACEMENT_DRIFT"
	InboxKindDepSuggestion         = "DEP_SUGGESTION"
	InboxKindMultiInstanceContract = "MULTI_INSTANCE_CONTRACT"
)

// InboxQuery 架构收件箱过滤与分页参数
type InboxQuery struct {
	ProductID     uint
	UserID        uint
	OnlyMine      bool
	Kind          string
	ArchProcessID uint64
	Search        string
	Page          int
	PageSize      int
}

// InboxCountsDTO 收件箱各类待治理计数摘要
type InboxCountsDTO struct {
	UnclaimedCount        int `json:"unclaimed_count"`
	MultiHostCount        int `json:"multi_host_count"`
	PlacementDriftCount   int `json:"placement_drift_count"`
	DepSuggestionCount    int `json:"dep_suggestion_count"`
	MultiInstanceCount    int `json:"multi_instance_count"`
	DetachedCount         int `json:"detached_count,omitempty"`
	RecommendationCount   int `json:"recommendation_count,omitempty"`
	AutoClaimedCount      int `json:"auto_claimed_count,omitempty"`
	AutoBoundProcessCount int `json:"auto_bound_process_count,omitempty"`
	TotalPending          int `json:"total_pending"`
}

// InboxPlacementDTO 收件箱展示的单条权威环境物理放置详情
type InboxPlacementDTO struct {
	PlacementID       uint64   `json:"placement_id"`
	ArchProcessID     uint64   `json:"arch_process_id"`
	ProcessID         uint64   `json:"process_id"`
	AgentID           uint64   `json:"agent_id"`
	ArchProcessCode   string   `json:"arch_process_code"`
	ArchProcessName   string   `json:"arch_process_name"`
	AgentName         string   `json:"agent_name"`
	Endpoints         []string `json:"endpoints"`
	ObservedTransport string   `json:"observed_transport"`
	InstanceCount     int      `json:"instance_count"`
}

// InboxServiceItemDTO 收件箱进程分组下的待处理服务条目
type InboxServiceItemDTO struct {
	ServiceID               uint64              `json:"service_id"`
	ServiceName             string              `json:"service_name"`
	BaseServiceName         string              `json:"base_service_name"`
	InstanceName            string              `json:"instance_name"`
	IsDefaultInstance       bool                `json:"is_default_instance"`
	ProtoServiceName        string              `json:"proto_service_name"`
	ProtoSuggestedName      string              `json:"proto_suggested_name"`
	Kind                    string              `json:"kind"`
	ModuleID                *uint64             `json:"module_id,omitempty"`
	ModuleName              string              `json:"module_name,omitempty"`
	Placements              []InboxPlacementDTO `json:"placements"`
	CandidateArchProcessIDs []uint64            `json:"candidate_arch_process_ids"`
	BoundArchProcessIDs     []uint64            `json:"bound_arch_process_ids,omitempty"`
	MissingArchProcessIDs   []uint64            `json:"missing_arch_process_ids,omitempty"`
}

// ContractInstanceItemDTO 同 .pb 契约多实例聚合卡片下的运行期实例明细
type ContractInstanceItemDTO struct {
	ServiceID         uint64              `json:"service_id"`
	ServiceName       string              `json:"service_name"`
	BaseServiceName   string              `json:"base_service_name"`
	InstanceName      string              `json:"instance_name"`
	IsDefaultInstance bool                `json:"is_default_instance"`
	Claimed           bool                `json:"claimed"`
	ModuleID          *uint64             `json:"module_id,omitempty"`
	ModuleName        string              `json:"module_name,omitempty"`
	ContractID        *uint64             `json:"contract_id,omitempty"`
	ImplKey           string              `json:"impl_key,omitempty"`
	SuggestedImplKey  string              `json:"suggested_impl_key,omitempty"`
	Placements        []InboxPlacementDTO `json:"placements"`
	ArchProcessIDs    []uint64            `json:"arch_process_ids"`
}

// ContractInstanceGroupDTO 按同一 .pb 契约聚合的多实例认领治理卡片
type ContractInstanceGroupDTO struct {
	ProtoServiceName     string                    `json:"proto_service_name"`
	ExistingContractID   *uint64                   `json:"existing_contract_id,omitempty"`
	ExistingDefinerModID *uint64                   `json:"existing_definer_module_id,omitempty"`
	ExistingDefinerName  string                    `json:"existing_definer_module_name,omitempty"`
	UnboundCount         int                       `json:"unbound_count"`
	BoundCount           int                       `json:"bound_count"`
	Instances            []ContractInstanceItemDTO `json:"instances"`
}

// InboxProcessGroupDTO 按 CONFIRMED 标准物理进程分组的收件箱聚合视图
type InboxProcessGroupDTO struct {
	ArchProcessID   uint64                `json:"arch_process_id"`
	ArchProcessCode string                `json:"arch_process_code"`
	ArchProcessName string                `json:"arch_process_name"`
	GroupName       string                `json:"group_name"`
	Items           []InboxServiceItemDTO `json:"items"`
}

// ArchInboxResponseDTO GET /api/arch/inbox 响应结构
type ArchInboxResponseDTO struct {
	Summary                InboxCountsDTO                     `json:"summary"`
	ProcessGroups          []InboxProcessGroupDTO             `json:"process_groups"`
	DepSuggestions         []DepSuggestionDTO                 `json:"dep_suggestions"`
	ContractInstanceGroups []ContractInstanceGroupDTO         `json:"contract_instance_groups"`
	DetachedProfiles       []graph.DetachedArchProfileDTO     `json:"detached_profiles,omitempty"`
	BindingRecommendations *BindingRecommendationsResponseDTO `json:"binding_recommendations,omitempty"`
	Total                  int                                `json:"total"`
	Page                   int                                `json:"page"`
	PageSize               int                                `json:"page_size"`
}

// BuildArchInbox 聚合权威 SHARED 环境 + CONFIRMED 进程的未认领、多宿主、放置漂移与反向依赖建议
func BuildArchInbox(ctx context.Context, db *gorm.DB, q InboxQuery) (*ArchInboxResponseDTO, error) {
	if q.Page < 1 {
		q.Page = 1
	}
	if q.PageSize <= 0 {
		q.PageSize = 25
	}

	snap, err := archsnap.LoadProductArchSnapshot(db.WithContext(ctx), q.ProductID)
	if err != nil {
		return nil, err
	}

	var allSvcs []models.ModuleService
	svcQ := db.WithContext(ctx).Preload("Contract")
	if q.ProductID > 0 {
		svcQ = svcQ.Where("product_id = ?", q.ProductID)
	}
	if err := svcQ.
		Order("id ASC").
		Find(&allSvcs).Error; err != nil {
		return nil, err
	}

	var allContracts []models.ServiceContract
	cQ := db.WithContext(ctx)
	if q.ProductID > 0 {
		cQ = cQ.Where("product_id = ?", q.ProductID)
	}
	if err := cQ.
		Order("id ASC").
		Find(&allContracts).Error; err != nil {
		return nil, err
	}
	contractByName := make(map[string]*models.ServiceContract, len(allContracts))
	for i := range allContracts {
		c := &allContracts[i]
		if key := strings.TrimSpace(c.ServiceName); key != "" {
			contractByName[key] = c
		}
	}

	// 仅查询权威 SHARED + CONFIRMED + ACTIVE 放置，绝不泄露 PRIVATE / PROVISIONAL / STALE / RETIRED
	var placements []models.ServicePlacement
	plcQ := db.WithContext(ctx).
		Preload("Agent").
		Preload("ArchProcess.Group").
		Joins("JOIN contract_agents a ON a.id = contract_service_placements.agent_id").
		Where("contract_service_placements.status = ?", models.PlacementStatusActive)
	if q.ProductID > 0 {
		plcQ = plcQ.Where("a.product_id = ?", q.ProductID)
	}
	if err := plcQ.
		Order("contract_service_placements.id ASC").
		Find(&placements).Error; err != nil {
		return nil, err
	}

	plsBySvc := make(map[uint64][]models.ServicePlacement)
	archMeta := make(map[uint64]*models.ArchProcess)
	for _, pl := range placements {
		if pl.Agent == nil || pl.Agent.Scope != models.ScopeShared {
			continue
		}
		if pl.ArchProcess == nil || pl.ArchProcess.Lifecycle != models.ArchProcLifecycleConfirmed {
			continue
		}
		plsBySvc[pl.ModuleServiceID] = append(plsBySvc[pl.ModuleServiceID], pl)
		archMeta[pl.ArchProcessID] = pl.ArchProcess
	}

	depSugs, err := SynthesizeDependencySuggestions(ctx, db, q.ProductID)
	if err != nil {
		return nil, err
	}

	var summary InboxCountsDTO
	summary.DepSuggestionCount = len(depSugs)

	kindFilter := strings.ToUpper(strings.TrimSpace(q.Kind))
	searchFilter := strings.ToLower(strings.TrimSpace(q.Search))

	groupMap := make(map[uint64]*InboxProcessGroupDTO)
	contractGroupMap := make(map[string]*ContractInstanceGroupDTO)
	ensureGroup := func(ap *models.ArchProcess) *InboxProcessGroupDTO {
		if g, ok := groupMap[ap.ID]; ok {
			return g
		}
		grpName := ""
		if ap.Group != nil {
			grpName = ap.Group.Name
		}
		g := &InboxProcessGroupDTO{
			ArchProcessID:   ap.ID,
			ArchProcessCode: ap.Code,
			ArchProcessName: ap.Name,
			GroupName:       grpName,
			Items:           make([]InboxServiceItemDTO, 0),
		}
		groupMap[ap.ID] = g
		return g
	}

	for _, svc := range allSvcs {
		svcPls := plsBySvc[svc.ID]
		parsedSvc := agentproto.ParseRuntimeServiceName(svc.ServiceName)

		// 收集唯一权威 ArchProcess IDs 与 DTO 列表
		seenAP := make(map[uint64]struct{})
		candidateAPIDs := make([]uint64, 0, len(svcPls))
		plDTOs := make([]InboxPlacementDTO, 0, len(svcPls))
		for _, pl := range svcPls {
			if _, ok := seenAP[pl.ArchProcessID]; !ok {
				seenAP[pl.ArchProcessID] = struct{}{}
				candidateAPIDs = append(candidateAPIDs, pl.ArchProcessID)
			}
			var eps []string
			if len(pl.Endpoints) > 0 {
				_ = json.Unmarshal(pl.Endpoints, &eps)
			}
			if eps == nil {
				eps = []string{}
			}
			plDTOs = append(plDTOs, InboxPlacementDTO{
				PlacementID:       pl.ID,
				ArchProcessID:     pl.ArchProcessID,
				ProcessID:         pl.ProcessID,
				AgentID:           pl.AgentID,
				ArchProcessCode:   pl.ArchProcess.Code,
				ArchProcessName:   pl.ArchProcess.Name,
				AgentName:         pl.Agent.Name,
				Endpoints:         eps,
				ObservedTransport: pl.ObservedTransport,
				InstanceCount:     pl.InstanceCount,
			})
		}
		sort.Slice(candidateAPIDs, func(i, j int) bool { return candidateAPIDs[i] < candidateAPIDs[j] })

		modName := ""
		var modIDPtr *uint64
		if svc.ModuleElementID != nil && *svc.ModuleElementID > 0 {
			mID := uint64(*svc.ModuleElementID)
			modIDPtr = &mID
			if summary := snap.ModuleSummary(*svc.ModuleElementID); summary != nil {
				modName = summary.Name
			}
		}

		// 同步收集同 .pb 契约名下的运行期实例（未绑定实例必须具有权威 SHARED+CONFIRMED+ACTIVE 放置）
		protoKey := strings.TrimSpace(svc.ProtoServiceName)
		if protoKey == "" && svc.Contract != nil {
			protoKey = strings.TrimSpace(svc.Contract.ServiceName)
		}
		if protoKey != "" && (len(svcPls) > 0 || svc.ContractID != nil) {
			cg, ok := contractGroupMap[protoKey]
			if !ok {
				cg = &ContractInstanceGroupDTO{
					ProtoServiceName: protoKey,
					Instances:        make([]ContractInstanceItemDTO, 0),
				}
				if existingContract := contractByName[protoKey]; existingContract != nil {
					cid := existingContract.ID
					did := uint64(existingContract.DefinerElementID)
					cg.ExistingContractID = &cid
					cg.ExistingDefinerModID = &did
					if summary := snap.ModuleSummary(existingContract.DefinerElementID); summary != nil {
						cg.ExistingDefinerName = summary.Name
					}
				}
				contractGroupMap[protoKey] = cg
			}
			suggestedKey := strings.TrimSpace(parsedSvc.InstanceName)
			if suggestedKey == "" {
				suggestedKey = strings.TrimSpace(parsedSvc.ShortServiceName)
			}
			if svc.ContractID == nil {
				cg.UnboundCount++
			} else {
				cg.BoundCount++
			}
			cg.Instances = append(cg.Instances, ContractInstanceItemDTO{
				ServiceID:         svc.ID,
				ServiceName:       svc.ServiceName,
				BaseServiceName:   parsedSvc.BaseServiceName,
				InstanceName:      parsedSvc.InstanceName,
				IsDefaultInstance: parsedSvc.IsDefaultInstance,
				Claimed:           svc.IsClaimed(),
				ModuleID:          modIDPtr,
				ModuleName:        modName,
				ContractID:        svc.ContractID,
				ImplKey:           svc.ImplKey,
				SuggestedImplKey:  suggestedKey,
				Placements:        plDTOs,
				ArchProcessIDs:    candidateAPIDs,
			})
		}

		if len(svcPls) == 0 {
			continue
		}

		var itemKind string
		var targetGroupAPs []uint64
		var boundAPIDs []uint64
		var missingAPIDs []uint64
		if !svc.IsClaimed() {
			if len(candidateAPIDs) == 1 {
				itemKind = InboxKindUnclaimed
				summary.UnclaimedCount++
				targetGroupAPs = candidateAPIDs
			} else {
				itemKind = InboxKindMultiHost
				summary.MultiHostCount++
				targetGroupAPs = candidateAPIDs
			}
		} else if svc.ModuleElementID != nil {
			boundAPs := snap.BoundArchProcessIDs(*svc.ModuleElementID)
			if len(boundAPs) > 0 {
				for _, apID := range candidateAPIDs {
					if !archsnap.ContainsUint64(boundAPs, apID) {
						targetGroupAPs = append(targetGroupAPs, apID)
					}
				}
				if len(targetGroupAPs) > 0 {
					itemKind = InboxKindPlacementDrift
					summary.PlacementDriftCount++
					boundAPIDs = append([]uint64(nil), boundAPs...)
					missingAPIDs = append([]uint64(nil), targetGroupAPs...)
				}
			}
		}

		if itemKind == "" {
			continue
		}
		if kindFilter != "" && kindFilter != "ALL" && kindFilter != itemKind {
			continue
		}

		item := InboxServiceItemDTO{
			ServiceID:               svc.ID,
			ServiceName:             svc.ServiceName,
			BaseServiceName:         parsedSvc.BaseServiceName,
			InstanceName:            parsedSvc.InstanceName,
			IsDefaultInstance:       parsedSvc.IsDefaultInstance,
			ProtoServiceName:        svc.ProtoServiceName,
			ProtoSuggestedName:      svc.ProtoSuggestedName,
			Kind:                    itemKind,
			ModuleID:                modIDPtr,
			ModuleName:              modName,
			Placements:              plDTOs,
			CandidateArchProcessIDs: candidateAPIDs,
			BoundArchProcessIDs:     boundAPIDs,
			MissingArchProcessIDs:   missingAPIDs,
		}

		for _, apID := range targetGroupAPs {
			if q.ArchProcessID > 0 && apID != q.ArchProcessID {
				continue
			}
			ap := archMeta[apID]
			if ap == nil {
				continue
			}
			if searchFilter != "" && !matchesInboxSearch(searchFilter, &item, ap) {
				continue
			}
			grp := ensureGroup(ap)
			grp.Items = append(grp.Items, item)
		}
	}

	qualifyingContractGroups := make([]*ContractInstanceGroupDTO, 0, len(contractGroupMap))
	for _, cg := range contractGroupMap {
		if cg.UnboundCount == 0 {
			continue
		}
		if len(cg.Instances) < 2 && cg.ExistingContractID == nil {
			continue
		}
		sort.Slice(cg.Instances, func(i, j int) bool { return cg.Instances[i].ServiceID < cg.Instances[j].ServiceID })
		qualifyingContractGroups = append(qualifyingContractGroups, cg)
	}
	sort.Slice(qualifyingContractGroups, func(i, j int) bool {
		return qualifyingContractGroups[i].ProtoServiceName < qualifyingContractGroups[j].ProtoServiceName
	})
	summary.MultiInstanceCount = len(qualifyingContractGroups)

	summary.TotalPending = summary.UnclaimedCount + summary.MultiHostCount + summary.PlacementDriftCount + summary.DepSuggestionCount + summary.MultiInstanceCount

	filteredContractGroups := make([]ContractInstanceGroupDTO, 0, len(qualifyingContractGroups))
	if kindFilter == "" || kindFilter == "ALL" || kindFilter == InboxKindMultiInstanceContract {
		for _, cg := range qualifyingContractGroups {
			if q.ArchProcessID > 0 && !contractGroupHasArchProcess(cg, q.ArchProcessID) {
				continue
			}
			if searchFilter != "" && !matchesContractGroupSearch(searchFilter, cg) {
				continue
			}
			filteredContractGroups = append(filteredContractGroups, *cg)
		}
	}

	groups := make([]InboxProcessGroupDTO, 0, len(groupMap))
	for _, g := range groupMap {
		if len(g.Items) == 0 {
			continue
		}
		sort.Slice(g.Items, func(i, j int) bool { return g.Items[i].ServiceID < g.Items[j].ServiceID })
		groups = append(groups, *g)
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].ArchProcessID < groups[j].ArchProcessID })

	// 过滤反向依赖建议
	filteredDeps := make([]DepSuggestionDTO, 0, len(depSugs))
	if kindFilter == "" || kindFilter == "ALL" || kindFilter == InboxKindDepSuggestion {
		for _, d := range depSugs {
			if q.ArchProcessID > 0 && d.ConsumerArchProcessID != q.ArchProcessID {
				continue
			}
			if searchFilter != "" && !matchesDepSearch(searchFilter, &d) {
				continue
			}
			filteredDeps = append(filteredDeps, d)
		}
	}

	recs, recErr := BuildBindingRecommendations(ctx, db, BindingRecommendationQuery{
		ProductID:     q.ProductID,
		UserID:        q.UserID,
		OnlyMine:      q.OnlyMine,
		ArchProcessID: q.ArchProcessID,
	})
	if recErr != nil {
		return nil, recErr
	}

	svcCountByMod := make(map[uint]int)
	for _, s := range allSvcs {
		if s.ModuleElementID != nil {
			svcCountByMod[*s.ModuleElementID]++
			if s.AutoClaimed {
				summary.AutoClaimedCount++
			}
		}
	}
	for _, binds := range snap.BindingsByModID {
		for _, b := range binds {
			if b.BindingSource != "" && b.BindingSource != models.BindingSourceManual {
				summary.AutoBoundProcessCount++
			}
		}
	}
	detached := make([]graph.DetachedArchProfileDTO, 0)
	for _, p := range snap.ProfilesByElemID {
		_, stillInProduct := snap.ElementsByID[p.ArchElementID]
		if p.Status == models.ArchProfileStatusDetached || !stillInProduct {
			reason := p.DetachedReason
			if reason == "" && !stillInProduct {
				reason = models.DetachedReasonElementDeleted
			}
			detached = append(detached, graph.DetachedArchProfileDTO{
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

	summary.DetachedCount = len(detached)
	summary.RecommendationCount = recs.TotalCount

	if q.OnlyMine && q.UserID > 0 {
		recClaimSvcMine := make(map[uint64]bool, len(recs.ServiceClaimRecs))
		for _, r := range recs.ServiceClaimRecs {
			if r.IsMine {
				recClaimSvcMine[r.ServiceID] = true
			}
		}
		filteredGroups := make([]InboxProcessGroupDTO, 0, len(groups))
		for _, g := range groups {
			kept := make([]InboxServiceItemDTO, 0, len(g.Items))
			for _, it := range g.Items {
				if it.ModuleID != nil {
					if snap.IsUserStakeholderInSnapshot(uint(*it.ModuleID), q.UserID, true) {
						kept = append(kept, it)
					}
				} else if recClaimSvcMine[it.ServiceID] {
					kept = append(kept, it)
				}
			}
			if len(kept) > 0 {
				g.Items = kept
				filteredGroups = append(filteredGroups, g)
			}
		}
		groups = filteredGroups

		filteredDepSugs := make([]DepSuggestionDTO, 0, len(filteredDeps))
		for _, d := range filteredDeps {
			if snap.IsUserStakeholderInSnapshot(uint(d.ProviderModuleID), q.UserID, true) {
				filteredDepSugs = append(filteredDepSugs, d)
			}
		}
		filteredDeps = filteredDepSugs
	}

	totalGroups := len(groups)
	start := (q.Page - 1) * q.PageSize
	var pagedGroups []InboxProcessGroupDTO
	if start >= totalGroups {
		pagedGroups = []InboxProcessGroupDTO{}
	} else {
		end := start + q.PageSize
		if end > totalGroups {
			end = totalGroups
		}
		pagedGroups = groups[start:end]
	}

	return &ArchInboxResponseDTO{
		Summary:                summary,
		ProcessGroups:          pagedGroups,
		DepSuggestions:         filteredDeps,
		ContractInstanceGroups: filteredContractGroups,
		DetachedProfiles:       detached,
		BindingRecommendations: recs,
		Total:                  totalGroups,
		Page:                   q.Page,
		PageSize:               q.PageSize,
	}, nil
}

func contractGroupHasArchProcess(cg *ContractInstanceGroupDTO, archProcID uint64) bool {
	for _, inst := range cg.Instances {
		for _, apID := range inst.ArchProcessIDs {
			if apID == archProcID {
				return true
			}
		}
	}
	return false
}

func matchesContractGroupSearch(needle string, cg *ContractInstanceGroupDTO) bool {
	if strings.Contains(strings.ToLower(cg.ProtoServiceName), needle) ||
		strings.Contains(strings.ToLower(cg.ExistingDefinerName), needle) {
		return true
	}
	for _, inst := range cg.Instances {
		for _, f := range []string{inst.ServiceName, inst.BaseServiceName, inst.InstanceName, inst.ModuleName, inst.ImplKey} {
			if f != "" && strings.Contains(strings.ToLower(f), needle) {
				return true
			}
		}
	}
	return false
}

func matchesInboxSearch(needle string, item *InboxServiceItemDTO, ap *models.ArchProcess) bool {
	fields := []string{
		item.ServiceName,
		item.BaseServiceName,
		item.InstanceName,
		item.ProtoServiceName,
		item.ProtoSuggestedName,
		item.ModuleName,
		ap.Code,
		ap.Name,
	}
	for _, f := range fields {
		if f != "" && strings.Contains(strings.ToLower(f), needle) {
			return true
		}
	}
	return false
}

func matchesDepSearch(needle string, d *DepSuggestionDTO) bool {
	fields := []string{
		d.ServiceName,
		d.ProviderModuleName,
		d.ConsumerArchProcessCode,
		d.ConsumerArchProcessName,
	}
	for _, f := range fields {
		if f != "" && strings.Contains(strings.ToLower(f), needle) {
			return true
		}
	}
	for _, m := range d.CandidateConsumerModules {
		if strings.Contains(strings.ToLower(m.ModuleCode), needle) || strings.Contains(strings.ToLower(m.ModuleName), needle) {
			return true
		}
	}
	return false
}
