package topology

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	commonAudit "code-common/backend/audit"
	commonModels "code-common/backend/models"
	"code-contract/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AutoClaimResult 汇总 M65 携带 SupplyHint 的四级撮合与高置信同步自动认领统计。
type AutoClaimResult struct {
	ExactMatched       int  `json:"exact_matched"`
	SuggestedCount     int  `json:"suggested_count"`
	DisambiguatedCount int  `json:"disambiguated_count"`
	AutoClaimedCount   int  `json:"auto_claimed_count"`
	Reloaded           bool `json:"reloaded"`
}

// BuildProcessSupplyHints 按 ADR-38 D4 为指定标准进程集合构造高置信供给线索（Module / Repo IDs）。
// 严格仅采信：① 已确认 ModuleProcessBinding；② 精确 SO_MAP_MATCH；③ 唯一模块精确 ARTIFACT_MATCH；
// 严禁 4 字符模糊前缀，严禁纳入 CONTRACT_LIB。
func BuildProcessSupplyHints(
	ctx context.Context,
	db *gorm.DB,
	productID uint,
	archProcessIDs []uint64,
) (map[uint64]ProtoMatchSupplyHint, error) {
	hints := make(map[uint64]ProtoMatchSupplyHint)
	if db == nil || len(archProcessIDs) == 0 {
		return hints, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	snap, err := LoadProductArchSnapshot(db.WithContext(ctx), productID)
	if err != nil {
		return nil, err
	}

	type artModEntry struct {
		mod      models.PlatformArchElement
		canon    string
		noLib    string
		isShared bool
	}
	bizMods := make(map[uint]models.PlatformArchElement)
	modsByExactCanon := make(map[string]map[uint]artModEntry)
	allArtEntries := make([]artModEntry, 0)

	for _, el := range snap.Elements {
		if el.Type != models.ArchElemTypeModule {
			continue
		}
		if snap.ProfileStatus(el.ID) != models.ArchProfileStatusActive {
			continue
		}
		if snap.ModuleKind(el.ID) == models.ModuleKindContractLib {
			continue
		}
		bizMods[el.ID] = el
		for _, rawArt := range ParseElementArtifacts(el.Artifacts) {
			canon, noLib, isSo := artifactLibAliases(rawArt)
			if canon == "" {
				continue
			}
			ent := artModEntry{mod: el, canon: canon, noLib: noLib, isShared: isSo}
			allArtEntries = append(allArtEntries, ent)
			if modsByExactCanon[canon] == nil {
				modsByExactCanon[canon] = make(map[uint]artModEntry)
			}
			modsByExactCanon[canon][el.ID] = ent
		}
	}

	// 去重排序目标 ArchProcessIDs
	uniqAPIDs := make([]uint64, 0, len(archProcessIDs))
	seenAP := make(map[uint64]bool, len(archProcessIDs))
	for _, id := range archProcessIDs {
		if id > 0 && !seenAP[id] {
			seenAP[id] = true
			uniqAPIDs = append(uniqAPIDs, id)
		}
	}
	if len(uniqAPIDs) == 0 {
		return hints, nil
	}

	var archProcs []models.ArchProcess
	if err := db.WithContext(ctx).Where("id IN ?", uniqAPIDs).Find(&archProcs).Error; err != nil {
		return nil, err
	}
	var procs []models.Process
	if err := db.WithContext(ctx).Where("arch_process_id IN ?", uniqAPIDs).Order("id ASC").Find(&procs).Error; err != nil {
		return nil, err
	}

	exeTokensByAP := make(map[uint64][]string)
	seenTokByAP := make(map[uint64]map[string]bool)
	addExeTok := func(apID uint64, raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		if seenTokByAP[apID] == nil {
			seenTokByAP[apID] = make(map[string]bool)
		}
		if !seenTokByAP[apID][trimmed] {
			seenTokByAP[apID][trimmed] = true
			exeTokensByAP[apID] = append(exeTokensByAP[apID], trimmed)
		}
	}

	for _, ap := range archProcs {
		if ap.Code != "" {
			addExeTok(ap.ID, ap.Code)
		}
		if fields := strings.Fields(ap.DefaultCmdPattern); len(fields) > 0 {
			addExeTok(ap.ID, path.Base(strings.ReplaceAll(fields[0], "\\", "/")))
		}
	}

	libsByAP := make(map[uint64][]string)
	seenLibByAP := make(map[uint64]map[string]bool)
	for _, p := range procs {
		if p.ObservedExePath != "" {
			addExeTok(p.ArchProcessID, path.Base(strings.ReplaceAll(p.ObservedExePath, "\\", "/")))
		}
		if len(p.ObservedLoadedLibs) > 0 {
			var libs []string
			if json.Unmarshal(p.ObservedLoadedLibs, &libs) == nil {
				if seenLibByAP[p.ArchProcessID] == nil {
					seenLibByAP[p.ArchProcessID] = make(map[string]bool)
				}
				for _, lib := range libs {
					trimmed := strings.TrimSpace(lib)
					if trimmed != "" && !seenLibByAP[p.ArchProcessID][trimmed] {
						seenLibByAP[p.ArchProcessID][trimmed] = true
						libsByAP[p.ArchProcessID] = append(libsByAP[p.ArchProcessID], trimmed)
					}
				}
			}
		}
	}

	// 预建 archProcess -> confirmed BUSINESS module IDs
	boundModsByAP := make(map[uint64][]uint)
	for modID, binds := range snap.BindingsByModID {
		if _, isBiz := bizMods[modID]; !isBiz {
			continue
		}
		for _, b := range binds {
			if seenAP[b.ArchProcessID] {
				boundModsByAP[b.ArchProcessID] = append(boundModsByAP[b.ArchProcessID], modID)
			}
		}
	}

	for _, apID := range uniqAPIDs {
		modSet := make(map[uint]bool)

		// 来源 1：已确认 ModuleProcessBinding
		for _, modID := range boundModsByAP[apID] {
			modSet[modID] = true
		}

		// 来源 2：精确 SO_MAP_MATCH
		for _, lib := range libsByAP[apID] {
			libCanon, libNoLib, _ := artifactLibAliases(lib)
			if libCanon == "" {
				continue
			}
			for _, ent := range allArtEntries {
				if ent.canon == libCanon || (libNoLib != "" && ent.noLib == libNoLib && (ent.isShared || strings.HasPrefix(strings.ToLower(lib), "lib"))) {
					modSet[ent.mod.ID] = true
				}
			}
		}

		// 来源 3：唯一精确 ARTIFACT_MATCH（绝不采信 4 字符模糊前缀或跨多模块同名产物）
		for _, tok := range exeTokensByAP[apID] {
			tokCanon, _ := NormalizeArtifactToken(tok)
			if tokCanon == "" {
				continue
			}
			exact := modsByExactCanon[tokCanon]
			if len(exact) == 1 {
				for modID := range exact {
					modSet[modID] = true
				}
			}
		}

		if len(modSet) == 0 {
			continue
		}
		repoSet := make(map[uint]bool)
		modIDs := make([]uint, 0, len(modSet))
		for mid := range modSet {
			modIDs = append(modIDs, mid)
			if el, ok := bizMods[mid]; ok && el.RepoID != nil && *el.RepoID > 0 {
				repoSet[*el.RepoID] = true
			}
		}
		sort.Slice(modIDs, func(i, j int) bool { return modIDs[i] < modIDs[j] })

		repoIDs := make([]uint, 0, len(repoSet))
		for rid := range repoSet {
			repoIDs = append(repoIDs, rid)
		}
		sort.Slice(repoIDs, func(i, j int) bool { return repoIDs[i] < repoIDs[j] })

		hints[apID] = ProtoMatchSupplyHint{
			ConfidentModuleIDs: modIDs,
			ConfidentRepoIDs:   repoIDs,
		}
	}

	return hints, nil
}

// CorrelateAndAutoClaimServicesForProduct 使用 SupplyHint 执行 Tier 1c 消歧撮合，
// 并在满足 ADR-38 全部安全护栏时同步高置信自动认领（含单宿主自动补绑与 P2 审计）。
func CorrelateAndAutoClaimServicesForProduct(
	ctx context.Context,
	db *gorm.DB,
	productID uint,
	serviceIDs []uint64,
	operatorID uint,
) (*AutoClaimResult, error) {
	return correlateServicesCore(ctx, db, productID, serviceIDs, true, operatorID)
}

func mergeSupplyHintsForAPs(apIDs []uint64, hintsByAP map[uint64]ProtoMatchSupplyHint) *ProtoMatchSupplyHint {
	if len(apIDs) == 0 || len(hintsByAP) == 0 {
		return nil
	}
	modSet := make(map[uint]bool)
	repoSet := make(map[uint]bool)
	for _, apID := range apIDs {
		h, ok := hintsByAP[apID]
		if !ok {
			continue
		}
		for _, mid := range h.ConfidentModuleIDs {
			if mid > 0 {
				modSet[mid] = true
			}
		}
		for _, rid := range h.ConfidentRepoIDs {
			if rid > 0 {
				repoSet[rid] = true
			}
		}
	}
	if len(modSet) == 0 && len(repoSet) == 0 {
		return nil
	}
	out := &ProtoMatchSupplyHint{
		ConfidentModuleIDs: make([]uint, 0, len(modSet)),
		ConfidentRepoIDs:   make([]uint, 0, len(repoSet)),
	}
	for mid := range modSet {
		out.ConfidentModuleIDs = append(out.ConfidentModuleIDs, mid)
	}
	for rid := range repoSet {
		out.ConfidentRepoIDs = append(out.ConfidentRepoIDs, rid)
	}
	sort.Slice(out.ConfidentModuleIDs, func(i, j int) bool { return out.ConfidentModuleIDs[i] < out.ConfidentModuleIDs[j] })
	sort.Slice(out.ConfidentRepoIDs, func(i, j int) bool { return out.ConfidentRepoIDs[i] < out.ConfidentRepoIDs[j] })
	return out
}

func correlateServicesCore(
	ctx context.Context,
	db *gorm.DB,
	productID uint,
	serviceIDs []uint64,
	autoClaim bool,
	operatorID uint,
) (*AutoClaimResult, error) {
	if db == nil {
		return nil, fmt.Errorf("catalog: nil db")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var activeOps []models.ProtoOperation
	if err := db.WithContext(ctx).Where("product_id = ? AND is_active = true", productID).Find(&activeOps).Error; err != nil {
		return nil, err
	}
	if len(activeOps) == 0 {
		return &AutoClaimResult{}, nil
	}

	matchIdx, ownershipBySvc, err := BuildProductProtoMatchIndexWithOwnership(ctx, db, productID, activeOps)
	if err != nil {
		return nil, err
	}

	var svcs []models.ModuleService
	q := db.WithContext(ctx).Where("product_id = ?", productID).Order("id ASC")
	if len(serviceIDs) > 0 {
		q = q.Where("id IN ?", serviceIDs)
	}
	if err := q.Find(&svcs).Error; err != nil {
		return nil, err
	}
	if len(svcs) == 0 {
		return &AutoClaimResult{}, nil
	}

	svcIDList := make([]uint64, 0, len(svcs))
	for _, s := range svcs {
		svcIDList = append(svcIDList, s.ID)
	}

	// 批量查询活跃放置以提取每个服务的宿主 ArchProcessIDs（含权威环境 SHARED+CONFIRMED 过滤集合）
	type plcAPRow struct {
		ModuleServiceID uint64
		ArchProcessID   uint64
		Scope           string
		Lifecycle       string
	}
	var plcRows []plcAPRow
	if err := db.WithContext(ctx).
		Table("contract_service_placements AS sp").
		Select("sp.module_service_id, sp.arch_process_id, a.scope, ap.lifecycle").
		Joins("JOIN contract_agents AS a ON a.id = sp.agent_id").
		Joins("JOIN contract_arch_processes AS ap ON ap.id = sp.arch_process_id").
		Where("sp.module_service_id IN ? AND sp.status = ?", svcIDList, models.PlacementStatusActive).
		Scan(&plcRows).Error; err != nil {
		return nil, err
	}

	allAPsBySvc := make(map[uint64][]uint64)
	authAPsBySvc := make(map[uint64][]uint64)
	allHostAPSet := make(map[uint64]bool)
	seenSvcAllAP := make(map[uint64]map[uint64]bool)
	seenSvcAuthAP := make(map[uint64]map[uint64]bool)

	for _, row := range plcRows {
		if row.ArchProcessID == 0 {
			continue
		}
		allHostAPSet[row.ArchProcessID] = true
		if seenSvcAllAP[row.ModuleServiceID] == nil {
			seenSvcAllAP[row.ModuleServiceID] = make(map[uint64]bool)
		}
		if !seenSvcAllAP[row.ModuleServiceID][row.ArchProcessID] {
			seenSvcAllAP[row.ModuleServiceID][row.ArchProcessID] = true
			allAPsBySvc[row.ModuleServiceID] = append(allAPsBySvc[row.ModuleServiceID], row.ArchProcessID)
		}
		if row.Scope == models.ScopeShared && row.Lifecycle == models.ArchProcLifecycleConfirmed {
			if seenSvcAuthAP[row.ModuleServiceID] == nil {
				seenSvcAuthAP[row.ModuleServiceID] = make(map[uint64]bool)
			}
			if !seenSvcAuthAP[row.ModuleServiceID][row.ArchProcessID] {
				seenSvcAuthAP[row.ModuleServiceID][row.ArchProcessID] = true
				authAPsBySvc[row.ModuleServiceID] = append(authAPsBySvc[row.ModuleServiceID], row.ArchProcessID)
			}
		}
	}

	allHostAPIDs := make([]uint64, 0, len(allHostAPSet))
	for id := range allHostAPSet {
		allHostAPIDs = append(allHostAPIDs, id)
	}
	hintsByAP, err := BuildProcessSupplyHints(ctx, db, productID, allHostAPIDs)
	if err != nil {
		return nil, err
	}

	// 预加载当前产品录制 RPC 记录中观测到的方法集合
	type recOpRow struct {
		ServiceName string
		Operation   string
	}
	var recOps []recOpRow
	_ = db.WithContext(ctx).
		Model(&models.RpcRecord{}).
		Select("DISTINCT service_name, operation").
		Where("product_id = ? AND service_name <> '' AND operation <> ''", productID).
		Scan(&recOps).Error
	recordedOpsBySvc := make(map[string]map[string]bool)
	for _, r := range recOps {
		for _, k := range []string{r.ServiceName, StripCSGPIDSuffix(r.ServiceName)} {
			if k == "" {
				continue
			}
			if recordedOpsBySvc[k] == nil {
				recordedOpsBySvc[k] = make(map[string]bool)
			}
			recordedOpsBySvc[k][r.Operation] = true
		}
	}

	res := &AutoClaimResult{}
	for i := range svcs {
		ms := &svcs[i]
		if strings.TrimSpace(ms.ProtoServiceName) != "" {
			continue
		}
		norm := StripCSGPIDSuffix(ms.ServiceName)
		recSet := recordedOpsBySvc[ms.ServiceName]
		if len(recSet) == 0 {
			recSet = recordedOpsBySvc[norm]
		}
		hint := mergeSupplyHintsForAPs(allAPsBySvc[ms.ID], hintsByAP)
		match := matchIdx.MatchWithHint(ms.ServiceName, recSet, hint)
		switch {
		case match.Confidence == models.ProtoMatchConfExact && match.MatchedName != "":
			if err := db.WithContext(ctx).Model(&models.ModuleService{}).Where("id = ?", ms.ID).Updates(map[string]interface{}{
				"proto_service_name":     match.MatchedName,
				"proto_suggested_name":   "",
				"proto_match_confidence": models.ProtoMatchConfExact,
			}).Error; err != nil {
				return nil, err
			}
			ms.ProtoServiceName = match.MatchedName
			ms.ProtoSuggestedName = ""
			ms.ProtoMatchConfidence = models.ProtoMatchConfExact
			res.ExactMatched++
			if match.DisambiguationSource != "" {
				res.DisambiguatedCount++
			}
			res.Reloaded = true
		case match.SuggestedName != "":
			if err := db.WithContext(ctx).Model(&models.ModuleService{}).Where("id = ?", ms.ID).Updates(map[string]interface{}{
				"proto_suggested_name":   match.SuggestedName,
				"proto_match_confidence": match.Confidence,
			}).Error; err != nil {
				return nil, err
			}
			ms.ProtoSuggestedName = match.SuggestedName
			ms.ProtoMatchConfidence = match.Confidence
			res.SuggestedCount++
		}
	}

	if !autoClaim {
		return res, nil
	}

	ownCfg := LoadProductOwnershipConfig(ctx, db, productID)
	if !ownCfg.EffectiveAutoClaimOnEnroll() {
		return res, nil
	}

	snap, err := LoadProductArchSnapshot(db.WithContext(ctx), productID)
	if err != nil {
		return nil, err
	}
	var contracts []models.ServiceContract
	if err := db.WithContext(ctx).Where("product_id = ?", productID).Find(&contracts).Error; err != nil {
		return nil, err
	}
	contractNameSet := make(map[string]bool, len(contracts))
	for _, c := range contracts {
		if cn := strings.TrimSpace(c.ServiceName); cn != "" {
			contractNameSet[cn] = true
		}
	}
	ignoredKeys := loadIgnoredBindingRecKeys(db.WithContext(ctx), productID)

	type autoClaimAuditItem struct {
		serviceID   uint64
		serviceName string
		protoName   string
		modID       uint
		modCode     string
	}
	var auditItems []autoClaimAuditItem

	for i := range svcs {
		ms := svcs[i]
		// 守卫 1 & 2：仅对未认领、未被人工锁定、非契约实现、且 EXACT 命中权威 .pb 服务实施自动认领
		if ms.IsClaimed() || ms.ClaimLocked || ms.ContractID != nil {
			continue
		}
		protoName := strings.TrimSpace(ms.ProtoServiceName)
		if protoName == "" || ms.ProtoMatchConfidence != models.ProtoMatchConfExact {
			continue
		}
		if contractNameSet[ms.ServiceName] || contractNameSet[protoName] {
			continue
		}

		// 守卫 3：必须命中物化归属 MATCHED_EXACT（严禁 MATCHED_SUBSYSTEM_FALLBACK / MATCHED_REPO_ROOT / AMBIGUOUS / EXTERNAL_COPY）
		meta, ok := ownershipBySvc[protoName]
		if !ok || meta.OwnerMatchStatus != models.OwnerMatchStatusMatchedExact || meta.OwnerElementID == nil || *meta.OwnerElementID == 0 {
			continue
		}
		targetModID := *meta.OwnerElementID

		// 守卫 4：目标模块必须是活跃的 BUSINESS 模块（严禁 CONTRACT_LIB）
		modElem, elemExists := snap.ElementsByID[targetModID]
		if !elemExists || modElem.Type != models.ArchElemTypeModule {
			continue
		}
		if snap.ProfileStatus(targetModID) != models.ArchProfileStatusActive || snap.ModuleKind(targetModID) == models.ModuleKindContractLib {
			continue
		}

		// 守卫 5：权威环境单一宿主进程检查（O-3 多宿主拦截，O-1 私有环境不污染共享 L2）
		authAPs := authAPsBySvc[ms.ID]
		if len(authAPs) != 1 {
			continue
		}
		hostAPID := authAPs[0]

		var claimedOK bool
		txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var lockedSvc models.ModuleService
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&lockedSvc, ms.ID).Error; err != nil {
				return err
			}
			if lockedSvc.IsClaimed() || lockedSvc.ClaimLocked || lockedSvc.ContractID != nil {
				return nil
			}
			boundAPs, err := queryBoundProcessIDsTx(tx, targetModID)
			if err != nil {
				return err
			}
			if !containsUint64(boundAPs, hostAPID) {
				if len(boundAPs) > 0 {
					// 模块已绑定其他进程而本次宿主未在绑定集合中 -> 存在宿主差集/漂移，交由人工审阅
					return nil
				}
				if ignoredKeys[fmt.Sprintf("proc:%d:mod:%d", hostAPID, targetModID)] {
					return nil
				}
				pCopy := hostAPID
				if err := AssertContractImplProcessDisjoint(tx, uint64(targetModID), nil, &pCopy); err != nil {
					return nil
				}
				if err := ensureAutoBindingTx(tx, productID, targetModID, pCopy, operatorID); err != nil {
					return err
				}
			}

			now := time.Now().UTC()
			if err := tx.Model(&models.ModuleService{}).Where("id = ?", lockedSvc.ID).Updates(map[string]interface{}{
				"module_element_id": targetModID,
				"auto_claimed":      true,
				"claimed_at":        &now,
				"claimed_by":        operatorID,
			}).Error; err != nil {
				return err
			}
			claimedOK = true
			return nil
		})
		if txErr != nil {
			return nil, txErr
		}
		if claimedOK {
			res.AutoClaimedCount++
			auditItems = append(auditItems, autoClaimAuditItem{
				serviceID:   ms.ID,
				serviceName: ms.ServiceName,
				protoName:   protoName,
				modID:       targetModID,
				modCode:     modElem.Identifier,
			})
		}
	}

	for _, item := range auditItems {
		afterBytes, _ := json.Marshal(map[string]any{
			"module_element_id": item.modID,
			"module_code":       item.modCode,
			"proto_service":     item.protoName,
			"auto_claimed":      true,
		})
		commonAudit.Push(&commonModels.SysAuditLog{
			Module:     "proto_ownership",
			Action:     "auto_claim_service",
			Level:      commonModels.AuditLevelP2,
			Username:   fmt.Sprintf("user:%d", operatorID),
			Summary:    fmt.Sprintf("ADR-38 高置信自动认领服务 [%s] (%s) -> 模块 %s", item.serviceName, item.protoName, item.modCode),
			TargetType: "module_service",
			TargetID:   fmt.Sprintf("%d", item.serviceID),
			TargetName: item.serviceName,
			AfterData:  string(afterBytes),
		})
	}

	return res, nil
}
