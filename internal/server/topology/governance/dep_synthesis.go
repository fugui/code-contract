package governance

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/internal/server/topology/graph"
	"code-contract/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	RecommendSourceSingleModule = "SINGLE_MODULE"
	RecommendSourceStage2Rpc    = "STAGE2_RPC"

	DecisionApprove   = "APPROVE"
	DecisionIgnore    = "IGNORE"
	DecisionViolation = "VIOLATION"
)

var (
	ErrDecideInvalidInput               = errors.New("依赖裁决参数不合法（decision 须为 APPROVE / IGNORE / VIOLATION）")
	ErrDecideConsumerModuleRequired     = errors.New("消费方进程承载多个业务模块，批准时必须指定 consumer_module_id")
	ErrDecideConsumerModuleNotInProcess = errors.New("指定的 consumer_module_id 不属于该消费方标准架构进程")
)

// CandidateConsumerModuleDTO 消费方进程承载的候选业务模块
type CandidateConsumerModuleDTO struct {
	ModuleID   uint64 `json:"module_id"`
	ModuleCode string `json:"module_code"`
	ModuleName string `json:"module_name"`
}

// DepSuggestionDTO 逻辑依赖反向合成建议
type DepSuggestionDTO struct {
	ConsumerArchProcessID       uint64                       `json:"consumer_arch_process_id"`
	ConsumerArchProcessCode     string                       `json:"consumer_arch_process_code"`
	ConsumerArchProcessName     string                       `json:"consumer_arch_process_name"`
	ServiceID                   uint64                       `json:"service_id"`
	ServiceName                 string                       `json:"service_name"`
	ProviderModuleID            uint64                       `json:"provider_module_id"`
	ProviderModuleName          string                       `json:"provider_module_name"`
	CandidateConsumerModules    []CandidateConsumerModuleDTO `json:"candidate_consumer_modules"`
	RecommendedConsumerModuleID *uint64                      `json:"recommended_consumer_module_id,omitempty"`
	RecommendationSource        string                       `json:"recommendation_source"`
	ContractID                  *uint64                      `json:"contract_id,omitempty"`
	ContractServiceName         string                       `json:"contract_service_name,omitempty"`
}

// DecideInput 依赖反向审批裁决入参
type DecideInput struct {
	ConsumerArchProcessID uint64 `json:"consumer_arch_process_id"`
	ServiceID             uint64 `json:"service_id"`
	Decision              string `json:"decision"`
	DecisionScope         string `json:"decision_scope,omitempty"`
	ConsumerModuleID      uint64 `json:"consumer_module_id,omitempty"`
	Rationale             string `json:"rationale,omitempty"`
}

// DecideResult 依赖裁决结果
type DecideResult struct {
	Decision           string  `json:"decision"`
	ModuleDependencyID *uint64 `json:"module_dependency_id,omitempty"`
}

// SynthesizeDependencySuggestions 基于权威 SHARED 环境非 RETIRED ProcessDependency 反向合成逻辑依赖建议
func SynthesizeDependencySuggestions(ctx context.Context, db *gorm.DB, productID ...uint) ([]DepSuggestionDTO, error) {
	pid := uint(0)
	if len(productID) > 0 {
		pid = productID[0]
	}
	var procDeps []models.ProcessDependency
	pdQ := db.WithContext(ctx).
		Preload("Agent").
		Preload("ConsumerArchProcess").
		Preload("Service.Contract").
		Joins("JOIN contract_agents a ON a.id = contract_process_dependencies.agent_id").
		Where("contract_process_dependencies.status <> ? AND contract_process_dependencies.service_id IS NOT NULL", models.PlacementStatusRetired)
	if pid > 0 {
		pdQ = pdQ.Where("a.product_id = ?", pid)
	}
	if err := pdQ.
		Order("contract_process_dependencies.consumer_arch_process_id ASC, contract_process_dependencies.service_id ASC").
		Find(&procDeps).Error; err != nil {
		return nil, err
	}

	// 加载平台架构树、Profile 与模块-进程绑定关系
	snap, err := archsnap.LoadProductArchSnapshot(db.WithContext(ctx), pid)
	if err != nil {
		return nil, err
	}
	modsByAP := make(map[uint64][]*models.ArchElementSummary)
	for apID, bindings := range snap.BindingsByProcID {
		for _, b := range bindings {
			if snap.ModuleKind(b.ModuleElementID) != models.ModuleKindBusiness {
				continue
			}
			if summary := snap.ModuleSummary(b.ModuleElementID); summary != nil {
				modsByAP[apID] = append(modsByAP[apID], summary)
			}
		}
		sort.Slice(modsByAP[apID], func(i, j int) bool { return modsByAP[apID][i].ID < modsByAP[apID][j].ID })
	}

	// 加载已有逻辑依赖与已有裁决用于去重过滤
	var existingDeps []models.ModuleDependency
	depQ := db.WithContext(ctx)
	if pid > 0 {
		depQ = depQ.Where("product_id = ?", pid)
	}
	if err := depQ.Find(&existingDeps).Error; err != nil {
		return nil, err
	}
	depByModSvc := make(map[[2]uint64]bool, len(existingDeps))
	depByModContract := make(map[[2]uint64]bool)
	for _, d := range existingDeps {
		consumerID := uint64(d.ConsumerElementID)
		if d.ServiceID != nil {
			depByModSvc[[2]uint64{consumerID, *d.ServiceID}] = true
		}
		if d.ContractID != nil {
			depByModContract[[2]uint64{consumerID, *d.ContractID}] = true
		}
	}

	var decisions []models.DependencyDecision
	decQ := db.WithContext(ctx)
	if pid > 0 {
		decQ = decQ.Where("product_id = ?", pid)
	}
	if err := decQ.Find(&decisions).Error; err != nil {
		return nil, err
	}
	decidedByModSvc := make(map[[2]uint64]bool, len(decisions))
	for _, dd := range decisions {
		decidedByModSvc[[2]uint64{uint64(dd.ConsumerElementID), dd.ServiceID}] = true
	}

	type edgeKey struct {
		consumerAPID uint64
		serviceID    uint64
	}
	seenEdges := make(map[edgeKey]bool)
	out := make([]DepSuggestionDTO, 0)

	for _, pd := range procDeps {
		if pd.Agent == nil || pd.Agent.Scope != models.ScopeShared {
			continue
		}
		if pd.ConsumerArchProcess == nil || pd.ConsumerArchProcess.Lifecycle != models.ArchProcLifecycleConfirmed {
			continue
		}
		if pd.Service == nil || !pd.Service.IsClaimed() {
			continue
		}

		k := edgeKey{consumerAPID: pd.ConsumerArchProcessID, serviceID: pd.Service.ID}
		if seenEdges[k] {
			continue
		}
		seenEdges[k] = true

		apMods := modsByAP[pd.ConsumerArchProcessID]
		if len(apMods) == 0 {
			continue
		}

		provModID := pd.Service.ModuleIDVal()
		candidates := make([]CandidateConsumerModuleDTO, 0, len(apMods))
		candIDs := make([]uint64, 0, len(apMods))
		for _, m := range apMods {
			modID := uint64(m.ID)
			if modID == provModID {
				continue
			}
			keyPair := [2]uint64{modID, pd.Service.ID}
			if depByModSvc[keyPair] || decidedByModSvc[keyPair] {
				continue
			}
			if pd.Service.ContractID != nil && depByModContract[[2]uint64{modID, *pd.Service.ContractID}] {
				continue
			}
			candidates = append(candidates, CandidateConsumerModuleDTO{
				ModuleID:   modID,
				ModuleCode: m.Code,
				ModuleName: m.Name,
			})
			candIDs = append(candIDs, modID)
		}
		if len(candidates) == 0 {
			continue
		}

		provModName := ""
		if pd.Service.ModuleElementID != nil {
			if ps := snap.ModuleSummary(*pd.Service.ModuleElementID); ps != nil {
				provModName = ps.Name
			}
		}

		sug := DepSuggestionDTO{
			ConsumerArchProcessID:    pd.ConsumerArchProcessID,
			ConsumerArchProcessCode:  pd.ConsumerArchProcess.Code,
			ConsumerArchProcessName:  pd.ConsumerArchProcess.Name,
			ServiceID:                pd.Service.ID,
			ServiceName:              pd.Service.ServiceName,
			ProviderModuleID:         provModID,
			ProviderModuleName:       provModName,
			CandidateConsumerModules: candidates,
			ContractID:               pd.Service.ContractID,
		}
		if pd.Service.Contract != nil {
			sug.ContractServiceName = pd.Service.Contract.ServiceName
		}

		if len(apMods) == 1 {
			idCopy := candidates[0].ModuleID
			sug.RecommendedConsumerModuleID = &idCopy
			sug.RecommendationSource = RecommendSourceSingleModule
		} else {
			if recID := findStage2RpcRecommendedModule(ctx, db, pd.Service, candIDs); recID != nil {
				sug.RecommendedConsumerModuleID = recID
				sug.RecommendationSource = RecommendSourceStage2Rpc
			}
		}

		out = append(out, sug)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].ConsumerArchProcessID != out[j].ConsumerArchProcessID {
			return out[i].ConsumerArchProcessID < out[j].ConsumerArchProcessID
		}
		return out[i].ServiceID < out[j].ServiceID
	})
	return out, nil
}

// findStage2RpcRecommendedModule 从权威 SHARED 会话最近 Stage 2 EGRESS 归因调用中统计候选源模块频次最高者
func findStage2RpcRecommendedModule(ctx context.Context, db *gorm.DB, svc *models.ModuleService, candIDs []uint64) *uint64 {
	if svc == nil || len(candIDs) == 0 {
		return nil
	}
	nameSet := map[string]struct{}{strings.TrimSpace(svc.ServiceName): {}}
	if norm := archsnap.StripCSGPIDSuffix(svc.ServiceName); norm != "" {
		nameSet[norm] = struct{}{}
	}
	if strings.TrimSpace(svc.ProtoServiceName) != "" {
		nameSet[strings.TrimSpace(svc.ProtoServiceName)] = struct{}{}
	}
	svcNames := make([]string, 0, len(nameSet))
	for n := range nameSet {
		if n != "" {
			svcNames = append(svcNames, n)
		}
	}
	if len(svcNames) == 0 {
		return nil
	}

	type hitRow struct {
		SrcModuleID uint64
		HitCount    int64
	}
	var hits []hitRow
	err := db.WithContext(ctx).
		Table("contract_rpc_records tr").
		Select("tr.src_module_id AS src_module_id, COUNT(*) AS hit_count").
		Joins("JOIN contract_recording_sessions rs ON rs.id = tr.session_id").
		Where("rs.scope = ? AND tr.direction = ? AND tr.service_name IN ? AND tr.src_module_id IN ?",
			models.ScopeShared, models.RpcDirEgress, svcNames, candIDs).
		Group("tr.src_module_id").
		Order("hit_count DESC, tr.src_module_id ASC").
		Limit(1).
		Scan(&hits).Error
	if err != nil || len(hits) == 0 || hits[0].SrcModuleID == 0 {
		return nil
	}
	res := hits[0].SrcModuleID
	return &res
}

// DecideDependencySuggestion 管理员对反向逻辑依赖建议做出 APPROVE / IGNORE / VIOLATION 裁决
func DecideDependencySuggestion(ctx context.Context, db *gorm.DB, op archsnap.Operator, in DecideInput) (*DecideResult, error) {
	if !op.IsAdmin {
		return nil, ErrClaimForbidden
	}
	rawDec := strings.ToUpper(strings.TrimSpace(in.Decision))
	if rawDec == models.DepDecisionIgnored {
		rawDec = DecisionIgnore
	}
	if rawDec != DecisionApprove && rawDec != DecisionIgnore && rawDec != DecisionViolation {
		return nil, ErrDecideInvalidInput
	}
	scope := strings.ToUpper(strings.TrimSpace(in.DecisionScope))
	if scope == "" {
		scope = "INSTANCE"
	}
	if scope != "INSTANCE" && scope != "DISPATCH" {
		return nil, ErrDecideInvalidInput
	}

	var productID uint
	if in.ConsumerArchProcessID > 0 {
		var ap models.ArchProcess
		if err := db.WithContext(ctx).First(&ap, in.ConsumerArchProcessID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrArchProcessNotFound
			}
			return nil, err
		}
		productID = ap.ProductID
	} else if (rawDec == DecisionIgnore || rawDec == DecisionViolation) && in.ConsumerModuleID > 0 {
		productID = 0
	} else {
		return nil, ErrArchProcessNotFound
	}

	var svc models.ModuleService
	if err := db.WithContext(ctx).First(&svc, in.ServiceID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, archsnap.ErrModuleServiceNotFound
		}
		return nil, err
	}
	if !svc.IsClaimed() {
		return nil, archsnap.ErrModuleServiceNotFound
	}
	if productID > 0 && productID != svc.ProductID {
		return nil, ErrArchProcessNotFound
	}
	productID = svc.ProductID

	snap, err := archsnap.LoadProductArchSnapshot(db.WithContext(ctx), productID)
	if err != nil {
		return nil, err
	}
	apModIDs := make([]uint64, 0)
	apModSet := make(map[uint64]bool)
	if in.ConsumerArchProcessID > 0 {
		for _, b := range snap.BindingsByProcID[in.ConsumerArchProcessID] {
			if snap.ModuleKind(b.ModuleElementID) != models.ModuleKindBusiness {
				continue
			}
			mID := uint64(b.ModuleElementID)
			if !apModSet[mID] {
				apModSet[mID] = true
				apModIDs = append(apModIDs, mID)
			}
		}
		sort.Slice(apModIDs, func(i, j int) bool { return apModIDs[i] < apModIDs[j] })
		if len(apModIDs) == 0 {
			return nil, archsnap.ErrModuleNotFound
		}
	} else {
		el, ok := snap.ElementsByID[uint(in.ConsumerModuleID)]
		if !ok || el.Type != models.ArchElemTypeModule {
			return nil, archsnap.ErrModuleNotFound
		}
		apModSet[in.ConsumerModuleID] = true
		apModIDs = []uint64{in.ConsumerModuleID}
	}

	if rawDec == DecisionApprove {
		consumerModID := in.ConsumerModuleID
		if consumerModID == 0 {
			if len(apModIDs) == 1 {
				consumerModID = apModIDs[0]
			} else {
				return nil, ErrDecideConsumerModuleRequired
			}
		} else if !apModSet[consumerModID] {
			return nil, ErrDecideConsumerModuleNotInProcess
		}

		if consumerModID == svc.ModuleIDVal() {
			return nil, graph.ErrSelfDependency
		}

		if scope == "DISPATCH" {
			if svc.ContractID == nil || *svc.ContractID == 0 {
				return nil, ErrDecideInvalidInput
			}
			var existingDispatch models.ModuleDependency
			if findErr := db.WithContext(ctx).
				Where("consumer_element_id = ? AND contract_id = ?", uint(consumerModID), *svc.ContractID).
				First(&existingDispatch).Error; findErr == nil {
				depID := existingDispatch.ID
				return &DecideResult{Decision: "APPROVED", ModuleDependencyID: &depID}, nil
			}

			var createdDepID uint64
			err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				var implSvcIDs []uint64
				if err := tx.Model(&models.ModuleService{}).
					Where("contract_id = ?", *svc.ContractID).
					Pluck("id", &implSvcIDs).Error; err != nil {
					return err
				}
				if len(implSvcIDs) > 0 {
					if err := tx.Where("consumer_element_id = ? AND service_id IN ?", uint(consumerModID), implSvcIDs).
						Delete(&models.ModuleDependency{}).Error; err != nil {
						return err
					}
				}
				dep := &models.ModuleDependency{
					ProductID:         svc.ProductID,
					ConsumerElementID: uint(consumerModID),
					ContractID:        svc.ContractID,
					Description:       strings.TrimSpace(in.Rationale),
					CreatedBy:         op.UserID,
				}
				if err := tx.Create(dep).Error; err != nil {
					return err
				}
				if err := archsnap.ValidateDependencyGuard(tx, dep); err != nil {
					return err
				}
				createdDepID = dep.ID
				return nil
			})
			if err != nil {
				return nil, err
			}
			return &DecideResult{Decision: "APPROVED", ModuleDependencyID: &createdDepID}, nil
		}

		// 若已存在同 (consumer_element_id, service_id) 依赖，幂等返回
		var existing models.ModuleDependency
		if findErr := db.WithContext(ctx).
			Where("consumer_element_id = ? AND service_id = ?", uint(consumerModID), svc.ID).
			First(&existing).Error; findErr == nil {
			depID := existing.ID
			return &DecideResult{Decision: "APPROVED", ModuleDependencyID: &depID}, nil
		}

		var createdDepID uint64
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if svc.ContractID != nil {
				var dispatchCount int64
				if err := tx.Model(&models.ModuleDependency{}).
					Where("consumer_element_id = ? AND contract_id = ?", uint(consumerModID), *svc.ContractID).
					Count(&dispatchCount).Error; err != nil {
					return err
				}
				if dispatchCount > 0 {
					return archsnap.ErrDuplicateContractDependency
				}
			}

			provElemID := svc.ModuleElementIDVal()
			dep := &models.ModuleDependency{
				ProductID:         svc.ProductID,
				ConsumerElementID: uint(consumerModID),
				ServiceID:         &svc.ID,
				ProviderElementID: &provElemID,
				Description:       strings.TrimSpace(in.Rationale),
				CreatedBy:         op.UserID,
			}
			if err := tx.Create(dep).Error; err != nil {
				return err
			}
			if err := archsnap.ValidateDependencyGuard(tx, dep); err != nil {
				return err
			}
			createdDepID = dep.ID
			return nil
		})
		if err != nil {
			return nil, err
		}
		return &DecideResult{Decision: "APPROVED", ModuleDependencyID: &createdDepID}, nil
	}

	// IGNORE / VIOLATION 写入表 #34 contract_dependency_decisions
	dbDecision := models.DepDecisionIgnored
	if rawDec == DecisionViolation {
		dbDecision = models.DepDecisionViolation
	}

	var targetModuleIDs []uint64
	if in.ConsumerModuleID > 0 {
		if !apModSet[in.ConsumerModuleID] {
			return nil, ErrDecideConsumerModuleNotInProcess
		}
		targetModuleIDs = []uint64{in.ConsumerModuleID}
	} else {
		targetModuleIDs = append(targetModuleIDs, apModIDs...)
	}

	now := time.Now().UTC()
	cleanReason := strings.TrimSpace(in.Rationale)
	if len(cleanReason) > 512 {
		cleanReason = cleanReason[:512]
	}

	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, mID := range targetModuleIDs {
			row := models.DependencyDecision{
				ProductID:         svc.ProductID,
				ConsumerElementID: uint(mID),
				ServiceID:         svc.ID,
				Decision:          dbDecision,
				Reason:            cleanReason,
				DecidedBy:         op.UserID,
				DecidedAt:         now,
			}
			if err := tx.Clauses(clause.OnConflict{
				Columns: []clause.Column{{Name: "consumer_element_id"}, {Name: "service_id"}},
				DoUpdates: clause.AssignmentColumns([]string{
					"decision", "reason", "decided_by", "decided_at",
				}),
			}).Create(&row).Error; err != nil {
				return err
			}
			// 原地改判为 IGNORED / VIOLATION 时，清理同元组自动合成依赖边（绝不删除 MANUAL 边）
			if err := tx.Where("consumer_element_id = ? AND service_id = ? AND dep_source <> ?",
				uint(mID), svc.ID, models.DepSourceManual).
				Delete(&models.ModuleDependency{}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return &DecideResult{Decision: dbDecision}, nil
}

// AutoSynthesizeDepsResult 汇总单模块高置信 CSG 依赖自动合成统计 (ADR-38 M66)。
type AutoSynthesizeDepsResult struct {
	CreatedCount            int      `json:"created_count"`
	SkippedLockedCount      int      `json:"skipped_locked_count"`
	SkippedGuardCount       int      `json:"skipped_guard_count"`
	SkippedMultiModuleCount int      `json:"skipped_multi_module_count"`
	CreatedDepIDs           []uint64 `json:"created_dep_ids,omitempty"`
}

func isDepGuardRejectedErr(err error) bool {
	var layerErr *archsnap.LayerViolationError
	var cycErr *archsnap.CyclicDependencyError
	return errors.As(err, &layerErr) ||
		errors.As(err, &cycErr) ||
		errors.Is(err, graph.ErrSelfDependency) ||
		errors.Is(err, graph.ErrDuplicateDependency) ||
		errors.Is(err, archsnap.ErrDuplicateContractDependency)
}

// AutoSynthesizeSingleModuleDependencies 将单业务模块宿主进程的高置信 CSG ProcessDependency 自动合成为
// dep_source='AUTO_CSG_SYNTH' 的逻辑依赖，严格执行分层/环路守卫与 IGNORED/VIOLATION 决策锁定保护 (O-4)。
func AutoSynthesizeSingleModuleDependencies(
	ctx context.Context,
	db *gorm.DB,
	productID uint,
	operatorID uint,
) (*AutoSynthesizeDepsResult, error) {
	out := &AutoSynthesizeDepsResult{}
	if db == nil {
		return out, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	ownCfg := LoadProductOwnershipConfig(ctx, db, productID)
	if !ownCfg.EffectiveAutoSynthesizeSingleModuleDep() {
		return out, nil
	}

	var procDeps []models.ProcessDependency
	pdQ := db.WithContext(ctx).
		Preload("Agent").
		Preload("ConsumerArchProcess").
		Preload("Service").
		Joins("JOIN contract_agents a ON a.id = contract_process_dependencies.agent_id").
		Where("contract_process_dependencies.status <> ? AND contract_process_dependencies.service_id IS NOT NULL", models.PlacementStatusRetired)
	if productID > 0 {
		pdQ = pdQ.Where("a.product_id = ?", productID)
	}
	if err := pdQ.
		Order("contract_process_dependencies.consumer_arch_process_id ASC, contract_process_dependencies.service_id ASC").
		Find(&procDeps).Error; err != nil {
		return nil, err
	}
	if len(procDeps) == 0 {
		return out, nil
	}

	snap, err := archsnap.LoadProductArchSnapshot(db.WithContext(ctx), productID)
	if err != nil {
		return nil, err
	}
	modsByAP := make(map[uint64][]*models.ArchElementSummary)
	for apID, bindings := range snap.BindingsByProcID {
		seenMod := make(map[uint]bool, len(bindings))
		for _, b := range bindings {
			if seenMod[b.ModuleElementID] || snap.ModuleKind(b.ModuleElementID) != models.ModuleKindBusiness {
				continue
			}
			if summary := snap.ModuleSummary(b.ModuleElementID); summary != nil {
				seenMod[b.ModuleElementID] = true
				modsByAP[apID] = append(modsByAP[apID], summary)
			}
		}
		sort.Slice(modsByAP[apID], func(i, j int) bool { return modsByAP[apID][i].ID < modsByAP[apID][j].ID })
	}

	var existingDeps []models.ModuleDependency
	depQ := db.WithContext(ctx)
	if productID > 0 {
		depQ = depQ.Where("product_id = ?", productID)
	}
	if err := depQ.Find(&existingDeps).Error; err != nil {
		return nil, err
	}
	depByModSvc := make(map[[2]uint64]bool, len(existingDeps))
	depByModContract := make(map[[2]uint64]bool)
	for _, d := range existingDeps {
		cid := uint64(d.ConsumerElementID)
		if d.ServiceID != nil {
			depByModSvc[[2]uint64{cid, *d.ServiceID}] = true
		}
		if d.ContractID != nil {
			depByModContract[[2]uint64{cid, *d.ContractID}] = true
		}
	}

	var decisions []models.DependencyDecision
	decQ := db.WithContext(ctx)
	if productID > 0 {
		decQ = decQ.Where("product_id = ?", productID)
	}
	if err := decQ.Find(&decisions).Error; err != nil {
		return nil, err
	}
	lockedByModSvc := make(map[[2]uint64]bool, len(decisions))
	for _, dd := range decisions {
		if dd.Decision == models.DepDecisionIgnored || dd.Decision == models.DepDecisionViolation {
			lockedByModSvc[[2]uint64{uint64(dd.ConsumerElementID), dd.ServiceID}] = true
		}
	}

	type edgeKey struct {
		consumerAPID uint64
		serviceID    uint64
	}
	seenEdges := make(map[edgeKey]bool)

	for _, pd := range procDeps {
		if pd.Agent == nil || pd.Agent.Scope != models.ScopeShared {
			continue
		}
		if pd.ConsumerArchProcess == nil || pd.ConsumerArchProcess.Lifecycle != models.ArchProcLifecycleConfirmed {
			continue
		}
		if pd.Service == nil || !pd.Service.IsClaimed() {
			continue
		}
		ek := edgeKey{consumerAPID: pd.ConsumerArchProcessID, serviceID: pd.Service.ID}
		if seenEdges[ek] {
			continue
		}
		seenEdges[ek] = true

		apMods := modsByAP[pd.ConsumerArchProcessID]
		if len(apMods) == 0 {
			continue
		}
		if len(apMods) > 1 {
			out.SkippedMultiModuleCount++
			continue
		}

		consumerModID := apMods[0].ID
		provModID := pd.Service.ModuleElementIDVal()
		if uint64(consumerModID) == uint64(provModID) {
			continue
		}

		pair := [2]uint64{uint64(consumerModID), pd.Service.ID}
		if depByModSvc[pair] {
			continue
		}
		if pd.Service.ContractID != nil && depByModContract[[2]uint64{uint64(consumerModID), *pd.Service.ContractID}] {
			continue
		}
		if lockedByModSvc[pair] {
			out.SkippedLockedCount++
			continue
		}

		svcID := pd.Service.ID
		provIDCopy := provModID
		dep := models.ModuleDependency{
			ProductID:         pd.Service.ProductID,
			ConsumerElementID: consumerModID,
			ServiceID:         &svcID,
			ProviderElementID: &provIDCopy,
			DepSource:         models.DepSourceAutoCSGSynth,
			Description:       "ADR-38 单模块进程 CSG 订阅自动合成",
			CreatedBy:         operatorID,
		}
		txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(&dep).Error; err != nil {
				return err
			}
			return archsnap.ValidateDependencyGuard(tx, &dep)
		})
		if txErr != nil {
			if isDepGuardRejectedErr(txErr) {
				out.SkippedGuardCount++
				continue
			}
			return nil, txErr
		}

		depByModSvc[pair] = true
		out.CreatedCount++
		out.CreatedDepIDs = append(out.CreatedDepIDs, dep.ID)
	}

	return out, nil
}
