package topology

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	"code-contract/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	RecKindProcessModule = "PROCESS_MODULE"
	RecKindServiceClaim  = "SERVICE_CLAIM"
)

var (
	ErrInvalidRecommendationKind  = errors.New("非法的推荐确认类型 kind，仅允许 PROCESS_MODULE 或 SERVICE_CLAIM")
	ErrEmptyRecommendationConfirm = errors.New("请至少选择一项推荐建议进行确认")
)

// BindingRecommendationQuery 三通道智能推荐绑定查询参数 (ADR-36 §5.2)
type BindingRecommendationQuery struct {
	ProductID       uint
	UserID          uint
	OnlyMine        bool
	ArchProcessID   uint64
	ModuleElementID uint
}

// ProcessModuleRecommendationDTO 「物理进程 <-> 逻辑模块」绑定推荐条目
type ProcessModuleRecommendationDTO struct {
	RecKey          string `json:"rec_key"`
	Kind            string `json:"kind"` // PROCESS_MODULE
	ArchProcessID   uint64 `json:"arch_process_id"`
	ArchProcessCode string `json:"arch_process_code"`
	ArchProcessName string `json:"arch_process_name"`
	ModuleElementID uint   `json:"module_element_id"`
	ModuleCode      string `json:"module_code"`
	ModuleName      string `json:"module_name"`
	SubsystemID     *uint  `json:"subsystem_id,omitempty"`
	SubsystemName   string `json:"subsystem_name,omitempty"`
	BindingSource   string `json:"binding_source"`
	Confidence      string `json:"confidence"`
	ArtifactHint    string `json:"artifact_hint"`
	Evidence        string `json:"evidence"`
	IsMine          bool   `json:"is_mine"`
}

// ServiceClaimRecommendationDTO 「未认领服务 <-> 逻辑模块」认领推荐条目
type ServiceClaimRecommendationDTO struct {
	RecKey           string   `json:"rec_key"`
	Kind             string   `json:"kind"` // SERVICE_CLAIM
	ServiceID        uint64   `json:"service_id"`
	ServiceName      string   `json:"service_name"`
	ProtoServiceName string   `json:"proto_service_name,omitempty"`
	ModuleElementID  uint     `json:"module_element_id"`
	ModuleCode       string   `json:"module_code"`
	ModuleName       string   `json:"module_name"`
	SubsystemID      *uint    `json:"subsystem_id,omitempty"`
	SubsystemName    string   `json:"subsystem_name,omitempty"`
	ArchProcessIDs   []uint64 `json:"arch_process_ids,omitempty"`
	BindingSource    string   `json:"binding_source"`
	Confidence       string   `json:"confidence"`
	ArtifactHint     string   `json:"artifact_hint"`
	Evidence         string   `json:"evidence"`
	IsMine           bool     `json:"is_mine"`
}

// BindingRecommendationsResponseDTO 三通道智能推荐绑定响应（纯只读推导，绝不静默落库）
type BindingRecommendationsResponseDTO struct {
	ProcessModuleRecs   []ProcessModuleRecommendationDTO `json:"process_module_recs"`
	ServiceClaimRecs    []ServiceClaimRecommendationDTO  `json:"service_claim_recs"`
	TotalCount          int                              `json:"total_count"`
	HighConfidenceCount int                              `json:"high_confidence_count"`
	IgnoredCount        int                              `json:"ignored_count"`
}

// ConfirmRecommendationItem 批量确认单条推荐入参
type ConfirmRecommendationItem struct {
	Kind            string `json:"kind"` // PROCESS_MODULE | SERVICE_CLAIM
	ModuleElementID uint   `json:"module_element_id"`
	ArchProcessID   uint64 `json:"arch_process_id,omitempty"`
	ServiceID       uint64 `json:"service_id,omitempty"`
	ImplKey         string `json:"impl_key,omitempty"`
	AutoBindProcess *bool  `json:"auto_bind_process,omitempty"`
	BindingSource   string `json:"binding_source,omitempty"`
	Confidence      string `json:"confidence,omitempty"`
	ArtifactHint    string `json:"artifact_hint,omitempty"`
}

// ConfirmRecommendationsResult 批量确认统计结果
type ConfirmRecommendationsResult struct {
	ConfirmedBindingCount int     `json:"confirmed_binding_count"`
	ConfirmedClaimCount   int     `json:"confirmed_claim_count"`
	SkippedCount          int     `json:"skipped_count"`
	AttributionJobID      *uint64 `json:"attribution_job_id,omitempty"`
}

func ignoredBindingRecsSettingKey(productID uint) string {
	return fmt.Sprintf("product.%d.ignored_binding_recs", productID)
}

func loadIgnoredBindingRecKeys(db *gorm.DB, productID uint) map[string]bool {
	out := make(map[string]bool)
	if db == nil {
		return out
	}
	var setting models.ModuleSetting
	if err := db.Where("setting_key = ?", ignoredBindingRecsSettingKey(productID)).First(&setting).Error; err != nil {
		return out
	}
	var keys []string
	if err := json.Unmarshal([]byte(setting.SettingVal), &keys); err == nil {
		for _, k := range keys {
			if trimmed := strings.TrimSpace(k); trimmed != "" {
				out[trimmed] = true
			}
		}
	}
	return out
}

// ParseElementArtifacts 拆分并规范化 architecture_elements.artifacts 字段（剥离 :SCH,LCH 等构建后缀）。
func ParseElementArtifacts(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ';' || r == ',' || r == '\n' || r == '\r'
	})
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		if colonIdx := strings.IndexByte(trimmed, ':'); colonIdx > 0 {
			suffix := strings.TrimSpace(trimmed[colonIdx+1:])
			if !strings.ContainsAny(suffix, "/\\") {
				trimmed = strings.TrimSpace(trimmed[:colonIdx])
			}
		}
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	return out
}

// NormalizeArtifactToken 归一化构建产物或动态库路径为可比对短名标记，并识别是否为 .so 动态库。
func NormalizeArtifactToken(raw string) (canonical string, isSharedLib bool) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if cleaned == "" {
		return "", false
	}
	base := strings.ToLower(path.Base(cleaned))
	if base == "" || base == "." || base == "/" {
		return "", false
	}
	if strings.HasSuffix(base, ".so") || strings.Contains(base, ".so.") {
		isSharedLib = true
		if idx := strings.Index(base, ".so"); idx >= 0 {
			base = base[:idx]
		}
	} else {
		base = strings.TrimSuffix(base, ".exe")
		base = strings.TrimSuffix(base, ".bin")
	}
	base = strings.ReplaceAll(base, "-", "_")
	base = strings.Trim(base, "_")
	return base, isSharedLib
}

func artifactLibAliases(raw string) (fullCanon string, noLibCanon string, isSharedLib bool) {
	canon, isSo := NormalizeArtifactToken(raw)
	if canon == "" {
		return "", "", isSo
	}
	noLib := canon
	if strings.HasPrefix(noLib, "lib") && len(noLib) > 3 {
		noLib = strings.TrimLeft(strings.TrimPrefix(noLib, "lib"), "_")
	}
	return canon, noLib, isSo
}

func recommendationPriority(source, confidence string) int {
	base := 0
	switch confidence {
	case models.BindingConfidenceHigh:
		base = 10
	case models.BindingConfidenceMedium:
		base = 4
	default:
		base = 1
	}
	switch source {
	case models.BindingSourceSoMapMatch:
		return base + 3
	case models.BindingSourceArtifactMatch:
		return base + 2
	case models.BindingSourceProtoInferred:
		return base + 1
	default:
		return base
	}
}

func confidenceRank(conf string) int {
	switch conf {
	case models.BindingConfidenceHigh:
		return 3
	case models.BindingConfidenceMedium:
		return 2
	case models.BindingConfidenceLow:
		return 1
	default:
		return 0
	}
}

func posixCleanRelPath(raw string) string {
	return models.CleanProtoRelPath(raw)
}

// BuildBindingRecommendations 基于三通道（构建产物、运行期 .so、Proto 源码路径）只读推导推荐绑定清单，严禁静默写库。
func BuildBindingRecommendations(ctx context.Context, db *gorm.DB, query BindingRecommendationQuery) (*BindingRecommendationsResponseDTO, error) {
	if db == nil {
		return &BindingRecommendationsResponseDTO{
			ProcessModuleRecs: []ProcessModuleRecommendationDTO{},
			ServiceClaimRecs:  []ServiceClaimRecommendationDTO{},
		}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	snap, err := LoadProductArchSnapshot(db.WithContext(ctx), query.ProductID)
	if err != nil {
		return nil, err
	}

	ignoredKeys := loadIgnoredBindingRecKeys(db.WithContext(ctx), query.ProductID)

	// 1. 收集当前产品活跃、非 CONTRACT_LIB 的业务模块及构建产物/仓子目录索引
	type modArtifactEntry struct {
		mod      models.PlatformArchElement
		rawArt   string
		canon    string
		noLib    string
		isShared bool
	}
	bizMods := make(map[uint]models.PlatformArchElement)
	modsByExactCanon := make(map[string]map[uint]modArtifactEntry)
	allArtifactEntries := make([]modArtifactEntry, 0)
	modsByRepoID := make(map[uint][]models.PlatformArchElement)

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
		if el.RepoID != nil && *el.RepoID > 0 {
			modsByRepoID[*el.RepoID] = append(modsByRepoID[*el.RepoID], el)
		}
		for _, rawArt := range ParseElementArtifacts(el.Artifacts) {
			canon, noLib, isSo := artifactLibAliases(rawArt)
			if canon == "" {
				continue
			}
			ent := modArtifactEntry{
				mod:      el,
				rawArt:   rawArt,
				canon:    canon,
				noLib:    noLib,
				isShared: isSo,
			}
			allArtifactEntries = append(allArtifactEntries, ent)
			if modsByExactCanon[canon] == nil {
				modsByExactCanon[canon] = make(map[uint]modArtifactEntry)
			}
			modsByExactCanon[canon][el.ID] = ent
		}
	}

	// 2. 加载当前产品 CONFIRMED 标准进程及各环境 Agent 挂载物理进程元数据（ObservedExePath / ObservedLoadedLibs）
	var archProcs []models.ArchProcess
	apQ := db.WithContext(ctx).Where("lifecycle = ?", models.ArchProcLifecycleConfirmed)
	if query.ProductID > 0 {
		apQ = apQ.Where("product_id = ?", query.ProductID)
	}
	if err := apQ.Order("id ASC").Find(&archProcs).Error; err != nil {
		return nil, err
	}
	apByID := make(map[uint64]models.ArchProcess, len(archProcs))
	for _, ap := range archProcs {
		apByID[ap.ID] = ap
	}

	var mountedProcs []models.Process
	if len(archProcs) > 0 {
		apIDs := make([]uint64, 0, len(archProcs))
		for _, ap := range archProcs {
			apIDs = append(apIDs, ap.ID)
		}
		if err := db.WithContext(ctx).
			Joins("JOIN contract_agents a ON a.id = contract_processes.agent_id").
			Where("contract_processes.arch_process_id IN ?", apIDs).
			Order("contract_processes.id ASC").
			Find(&mountedProcs).Error; err != nil {
			return nil, err
		}
	}

	exeTokensByAP := make(map[uint64][]string)
	loadedLibsByAP := make(map[uint64][]string)
	seenTokenByAP := make(map[uint64]map[string]bool)
	seenLibByAP := make(map[uint64]map[string]bool)

	addAPExeToken := func(apID uint64, raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		if seenTokenByAP[apID] == nil {
			seenTokenByAP[apID] = make(map[string]bool)
		}
		if !seenTokenByAP[apID][trimmed] {
			seenTokenByAP[apID][trimmed] = true
			exeTokensByAP[apID] = append(exeTokensByAP[apID], trimmed)
		}
	}

	for _, ap := range archProcs {
		if ap.Code != "" {
			addAPExeToken(ap.ID, ap.Code)
		}
		if fields := strings.Fields(ap.DefaultCmdPattern); len(fields) > 0 {
			addAPExeToken(ap.ID, path.Base(strings.ReplaceAll(fields[0], "\\", "/")))
		}
	}

	for _, mp := range mountedProcs {
		if mp.ObservedExePath != "" {
			addAPExeToken(mp.ArchProcessID, path.Base(strings.ReplaceAll(mp.ObservedExePath, "\\", "/")))
		}
		if len(mp.ObservedLoadedLibs) > 0 {
			var libs []string
			if json.Unmarshal(mp.ObservedLoadedLibs, &libs) == nil {
				if seenLibByAP[mp.ArchProcessID] == nil {
					seenLibByAP[mp.ArchProcessID] = make(map[string]bool)
				}
				for _, lib := range libs {
					trimmed := strings.TrimSpace(lib)
					if trimmed != "" && !seenLibByAP[mp.ArchProcessID][trimmed] {
						seenLibByAP[mp.ArchProcessID][trimmed] = true
						loadedLibsByAP[mp.ArchProcessID] = append(loadedLibsByAP[mp.ArchProcessID], trimmed)
					}
				}
			}
		}
	}

	alreadyBound := make(map[string]bool)
	for modID, binds := range snap.BindingsByModID {
		for _, b := range binds {
			alreadyBound[fmt.Sprintf("%d:%d", b.ArchProcessID, modID)] = true
		}
	}

	procRecMap := make(map[string]ProcessModuleRecommendationDTO)
	upsertProcRec := func(cand ProcessModuleRecommendationDTO) {
		key := fmt.Sprintf("proc:%d:mod:%d", cand.ArchProcessID, cand.ModuleElementID)
		cand.RecKey = key
		cand.Kind = RecKindProcessModule
		if alreadyBound[fmt.Sprintf("%d:%d", cand.ArchProcessID, cand.ModuleElementID)] {
			return
		}
		if existing, ok := procRecMap[key]; ok {
			if recommendationPriority(cand.BindingSource, cand.Confidence) <= recommendationPriority(existing.BindingSource, existing.Confidence) {
				return
			}
		}
		procRecMap[key] = cand
	}

	buildProcRec := func(ap models.ArchProcess, mod models.PlatformArchElement, source, conf, hint, evidence string) ProcessModuleRecommendationDTO {
		var subID *uint
		var subName string
		if sum := snap.ModuleSummary(mod.ID); sum != nil {
			if sum.SubsystemID > 0 {
				sid := sum.SubsystemID
				subID = &sid
			}
			subName = sum.SubsystemName
		}
		return ProcessModuleRecommendationDTO{
			Kind:            RecKindProcessModule,
			ArchProcessID:   ap.ID,
			ArchProcessCode: ap.Code,
			ArchProcessName: ap.Name,
			ModuleElementID: mod.ID,
			ModuleCode:      mod.Identifier,
			ModuleName:      mod.DisplayName(),
			SubsystemID:     subID,
			SubsystemName:   subName,
			BindingSource:   source,
			Confidence:      conf,
			ArtifactHint:    hint,
			Evidence:        evidence,
			IsMine:          snap.IsUserStakeholderInSnapshot(mod.ID, query.UserID, true),
		}
	}

	// 通道 1：ARTIFACT_MATCH（构建产物可执行名 vs 进程 ExePath basename / ArchProcess.Code / DefaultCmdPattern）
	for _, ap := range archProcs {
		tokens := exeTokensByAP[ap.ID]
		for _, tok := range tokens {
			tokCanon, _ := NormalizeArtifactToken(tok)
			if tokCanon == "" {
				continue
			}
			exactMatches := modsByExactCanon[tokCanon]
			if len(exactMatches) > 0 {
				conf := models.BindingConfidenceHigh
				if len(exactMatches) > 1 {
					conf = models.BindingConfidenceMedium
				}
				for _, ent := range exactMatches {
					evidence := fmt.Sprintf("通道 1 (ARTIFACT_MATCH): 进程特征 %q 与模块构建产物 %q 精确匹配", tok, ent.rawArt)
					if conf == models.BindingConfidenceMedium {
						evidence += fmt.Sprintf("（同产物命中 %d 个候选模块）", len(exactMatches))
					}
					upsertProcRec(buildProcRec(ap, ent.mod, models.BindingSourceArtifactMatch, conf, ent.rawArt, evidence))
				}
				continue
			}
			// 前缀/模糊匹配（>= 4 字符防止过短噪声误报）
			if len(tokCanon) >= 4 {
				for _, ent := range allArtifactEntries {
					if ent.isShared || len(ent.canon) < 4 {
						continue
					}
					if strings.HasPrefix(tokCanon, ent.canon) || strings.HasPrefix(ent.canon, tokCanon) {
						evidence := fmt.Sprintf("通道 1 (ARTIFACT_MATCH): 进程特征 %q 与模块产物 %q 前缀模糊匹配", tok, ent.rawArt)
						upsertProcRec(buildProcRec(ap, ent.mod, models.BindingSourceArtifactMatch, models.BindingConfidenceMedium, ent.rawArt, evidence))
					}
				}
			}
		}
	}

	// 通道 2：SO_MAP_MATCH（Agent /proc/<pid>/maps 非系统 .so vs 模块 artifacts）
	for _, ap := range archProcs {
		libs := loadedLibsByAP[ap.ID]
		for _, lib := range libs {
			libCanon, libNoLib, _ := artifactLibAliases(lib)
			if libCanon == "" {
				continue
			}
			for _, ent := range allArtifactEntries {
				matched := false
				if ent.canon == libCanon || (libNoLib != "" && ent.noLib == libNoLib && (ent.isShared || strings.HasPrefix(strings.ToLower(lib), "lib"))) {
					matched = true
				}
				if !matched {
					continue
				}
				evidence := fmt.Sprintf("通道 2 (SO_MAP_MATCH): 进程运行期加载动态库 %q 精确命中模块产物 %q", lib, ent.rawArt)
				upsertProcRec(buildProcRec(ap, ent.mod, models.BindingSourceSoMapMatch, models.BindingConfidenceHigh, lib, evidence))
			}
		}
	}

	// 通道 3：PROTO_INFERRED（ADR-38 M64：直读已物化的 ProtoFile.owner_element_id，严禁现场扫表重算，严禁消费 MATCHED_SUBSYSTEM_FALLBACK 与外部副本）
	serviceClaimRecs := make([]ServiceClaimRecommendationDTO, 0)
	var activeOps []models.ProtoOperation
	opQ := db.WithContext(ctx).Where("is_active = ?", true)
	if query.ProductID > 0 {
		opQ = opQ.Where("product_id = ?", query.ProductID)
	}
	if err := opQ.Order("id ASC").Find(&activeOps).Error; err == nil && len(activeOps) > 0 {
		protoMatchIdx := BuildProtoMatchIndex(activeOps)

		opByService := make(map[string]models.ProtoOperation)
		schemaIDs := make([]uint64, 0)
		seenSchema := make(map[uint64]bool)
		for _, op := range activeOps {
			sn := strings.TrimSpace(op.ServiceName)
			if sn != "" {
				if _, exists := opByService[sn]; !exists {
					opByService[sn] = op
				}
			}
			if op.SchemaID > 0 && !seenSchema[op.SchemaID] {
				seenSchema[op.SchemaID] = true
				schemaIDs = append(schemaIDs, op.SchemaID)
			}
		}

		schemaRepoByID := make(map[uint64]uint64)
		gitRepoIDs := make([]uint64, 0)
		if len(schemaIDs) > 0 {
			var schemas []models.ProtoSchema
			if db.WithContext(ctx).Select("id, git_repo_id").Where("id IN ?", schemaIDs).Find(&schemas).Error == nil {
				seenGitRepo := make(map[uint64]bool)
				for _, sc := range schemas {
					if sc.GitRepoID != nil && *sc.GitRepoID > 0 {
						schemaRepoByID[sc.ID] = *sc.GitRepoID
						if !seenGitRepo[*sc.GitRepoID] {
							seenGitRepo[*sc.GitRepoID] = true
							gitRepoIDs = append(gitRepoIDs, *sc.GitRepoID)
						}
					}
				}
			}
		}

		var pfLookup map[string]models.ProtoFile
		if len(gitRepoIDs) > 0 {
			var protoFiles []models.ProtoFile
			if db.WithContext(ctx).
				Where("git_repo_id IN ? AND is_deleted = false AND is_external_copy = false AND owner_element_id IS NOT NULL AND owner_match_status IN ?",
					gitRepoIDs, []string{models.OwnerMatchStatusMatchedExact, models.OwnerMatchStatusMatchedRepoRoot}).
				Find(&protoFiles).Error == nil {
				pfLookup = models.BuildProtoFileLookupMap(protoFiles)
			}
		}

		var unclaimedSvcs []models.ModuleService
		usQ := db.WithContext(ctx).Where("module_element_id IS NULL")
		if query.ProductID > 0 {
			usQ = usQ.Where("product_id = ?", query.ProductID)
		}
		if err := usQ.Order("id ASC").Find(&unclaimedSvcs).Error; err == nil && len(unclaimedSvcs) > 0 && len(pfLookup) > 0 {
			svcIDs := make([]uint64, 0, len(unclaimedSvcs))
			for _, s := range unclaimedSvcs {
				svcIDs = append(svcIDs, s.ID)
			}
			activeAPsBySvc := make(map[uint64][]uint64)
			var pls []models.ServicePlacement
			if db.WithContext(ctx).
				Joins("JOIN contract_agents a ON a.id = contract_service_placements.agent_id").
				Joins("JOIN contract_arch_processes ap ON ap.id = contract_service_placements.arch_process_id").
				Where("contract_service_placements.module_service_id IN ? AND contract_service_placements.status = ? AND a.scope = ? AND ap.lifecycle = ?",
					svcIDs, models.PlacementStatusActive, models.ScopeShared, models.ArchProcLifecycleConfirmed).
				Find(&pls).Error == nil {
				seenSvcAP := make(map[uint64]map[uint64]bool)
				for _, pl := range pls {
					if seenSvcAP[pl.ModuleServiceID] == nil {
						seenSvcAP[pl.ModuleServiceID] = make(map[uint64]bool)
					}
					if !seenSvcAP[pl.ModuleServiceID][pl.ArchProcessID] {
						seenSvcAP[pl.ModuleServiceID][pl.ArchProcessID] = true
						activeAPsBySvc[pl.ModuleServiceID] = append(activeAPsBySvc[pl.ModuleServiceID], pl.ArchProcessID)
					}
				}
				for sid := range activeAPsBySvc {
					sort.Slice(activeAPsBySvc[sid], func(i, j int) bool { return activeAPsBySvc[sid][i] < activeAPsBySvc[sid][j] })
				}
			}

			for _, svc := range unclaimedSvcs {
				matchedProtoName := strings.TrimSpace(svc.ProtoServiceName)
				matchConf := models.ProtoMatchConfExact
				if matchedProtoName == "" {
					mRes := protoMatchIdx.Match(svc.ServiceName, nil)
					matchedProtoName = firstNonEmptyString(mRes.MatchedName, mRes.SuggestedName)
					matchConf = mRes.Confidence
				}
				if matchedProtoName == "" {
					continue
				}
				op, ok := opByService[matchedProtoName]
				if !ok {
					continue
				}
				gitRepoID := schemaRepoByID[op.SchemaID]
				if gitRepoID == 0 {
					continue
				}
				pf, ok := lookupProtoFileForOp(pfLookup, gitRepoID, op.ProtoFile)
				if !ok || pf.OwnerElementID == nil || *pf.OwnerElementID == 0 {
					continue
				}
				if pf.OwnerMatchStatus != models.OwnerMatchStatusMatchedExact && pf.OwnerMatchStatus != models.OwnerMatchStatusMatchedRepoRoot {
					continue
				}
				chosenMod, modExists := snap.ElementsByID[*pf.OwnerElementID]
				if !modExists || chosenMod.Type != models.ArchElemTypeModule {
					continue
				}
				if snap.ProfileStatus(chosenMod.ID) == models.ArchProfileStatusDetached || snap.ModuleKind(chosenMod.ID) != models.ModuleKindBusiness {
					continue
				}

				recConf := models.BindingConfidenceMedium
				if pf.OwnerMatchStatus == models.OwnerMatchStatusMatchedExact && matchConf == models.ProtoMatchConfExact {
					recConf = models.BindingConfidenceHigh
				}
				repoRelPath := posixCleanRelPath(firstNonEmptyString(pf.RepoFilePath, pf.CleanRelPath, pf.FilePath))
				var subID *uint
				var subName string
				if sum := snap.ModuleSummary(chosenMod.ID); sum != nil {
					if sum.SubsystemID > 0 {
						sid := sum.SubsystemID
						subID = &sid
					}
					subName = sum.SubsystemName
				}
				hostAPIDs := activeAPsBySvc[svc.ID]
				recKey := fmt.Sprintf("svc:%d:mod:%d", svc.ID, chosenMod.ID)
				evidence := fmt.Sprintf("通道 3 (PROTO_INFERRED): 服务 %s 撮合至契约 %s (%s)，物化归属命中模块 %s (status=%s, subdir=%q)",
					svc.ServiceName, matchedProtoName, repoRelPath, chosenMod.Identifier, pf.OwnerMatchStatus, pf.OwnerMatchedSubdir)

				serviceClaimRecs = append(serviceClaimRecs, ServiceClaimRecommendationDTO{
					RecKey:           recKey,
					Kind:             RecKindServiceClaim,
					ServiceID:        svc.ID,
					ServiceName:      svc.ServiceName,
					ProtoServiceName: matchedProtoName,
					ModuleElementID:  chosenMod.ID,
					ModuleCode:       chosenMod.Identifier,
					ModuleName:       chosenMod.DisplayName(),
					SubsystemID:      subID,
					SubsystemName:    subName,
					ArchProcessIDs:   hostAPIDs,
					BindingSource:    models.BindingSourceProtoInferred,
					Confidence:       recConf,
					ArtifactHint:     repoRelPath,
					Evidence:         evidence,
					IsMine:           snap.IsUserStakeholderInSnapshot(chosenMod.ID, query.UserID, true),
				})

				// 通道 3 反向补充：对应未绑定的活跃宿主进程同时推荐与模块绑定
				for _, apID := range hostAPIDs {
					if ap, ok := apByID[apID]; ok {
						revEvidence := fmt.Sprintf("通道 3 (PROTO_INFERRED 反向补充): 宿主进程 %s 发布服务 %s，对应 Proto 路径 %s 归属模块 %s",
							ap.Code, svc.ServiceName, repoRelPath, chosenMod.Identifier)
						upsertProcRec(buildProcRec(ap, chosenMod, models.BindingSourceProtoInferred, recConf, repoRelPath, revEvidence))
					}
				}
			}
		}
	}

	// 4. 过滤已忽略项、only_mine 与指定进程/模块查询，并规范化排序
	ignoredCount := 0
	highCount := 0

	filteredProcRecs := make([]ProcessModuleRecommendationDTO, 0, len(procRecMap))
	for _, rec := range procRecMap {
		if query.ArchProcessID > 0 && rec.ArchProcessID != query.ArchProcessID {
			continue
		}
		if query.ModuleElementID > 0 && rec.ModuleElementID != query.ModuleElementID {
			continue
		}
		if query.OnlyMine && !rec.IsMine {
			continue
		}
		if ignoredKeys[rec.RecKey] {
			ignoredCount++
			continue
		}
		if rec.Confidence == models.BindingConfidenceHigh {
			highCount++
		}
		filteredProcRecs = append(filteredProcRecs, rec)
	}
	sort.Slice(filteredProcRecs, func(i, j int) bool {
		ci, cj := confidenceRank(filteredProcRecs[i].Confidence), confidenceRank(filteredProcRecs[j].Confidence)
		if ci != cj {
			return ci > cj
		}
		return filteredProcRecs[i].RecKey < filteredProcRecs[j].RecKey
	})

	filteredClaimRecs := make([]ServiceClaimRecommendationDTO, 0, len(serviceClaimRecs))
	for _, rec := range serviceClaimRecs {
		if query.ModuleElementID > 0 && rec.ModuleElementID != query.ModuleElementID {
			continue
		}
		if query.ArchProcessID > 0 && !containsUint64(rec.ArchProcessIDs, query.ArchProcessID) {
			continue
		}
		if query.OnlyMine && !rec.IsMine {
			continue
		}
		if ignoredKeys[rec.RecKey] {
			ignoredCount++
			continue
		}
		if rec.Confidence == models.BindingConfidenceHigh {
			highCount++
		}
		filteredClaimRecs = append(filteredClaimRecs, rec)
	}
	sort.Slice(filteredClaimRecs, func(i, j int) bool {
		ci, cj := confidenceRank(filteredClaimRecs[i].Confidence), confidenceRank(filteredClaimRecs[j].Confidence)
		if ci != cj {
			return ci > cj
		}
		return filteredClaimRecs[i].RecKey < filteredClaimRecs[j].RecKey
	})

	return &BindingRecommendationsResponseDTO{
		ProcessModuleRecs:   filteredProcRecs,
		ServiceClaimRecs:    filteredClaimRecs,
		TotalCount:          len(filteredProcRecs) + len(filteredClaimRecs),
		HighConfidenceCount: highCount,
		IgnoredCount:        ignoredCount,
	}, nil
}

// ConfirmBindingRecommendations 批量确认推荐建议（PROCESS_MODULE 写入绑定；SERVICE_CLAIM 执行服务认领并默认自动补绑宿主进程）。
func ConfirmBindingRecommendations(ctx context.Context, db *gorm.DB, productID uint, op Operator, items []ConfirmRecommendationItem) (*ConfirmRecommendationsResult, error) {
	if len(items) == 0 {
		return nil, ErrEmptyRecommendationConfirm
	}
	if ctx == nil {
		ctx = context.Background()
	}

	bindingInputs := make([]CreateBindingInput, 0)
	claimItems := make([]ClaimItem, 0)
	trueDefault := true

	for _, it := range items {
		kind := strings.ToUpper(strings.TrimSpace(it.Kind))
		if kind == "" {
			if it.ServiceID > 0 {
				kind = RecKindServiceClaim
			} else {
				kind = RecKindProcessModule
			}
		}
		switch kind {
		case RecKindProcessModule:
			if it.ModuleElementID == 0 || it.ArchProcessID == 0 {
				return nil, ErrInvalidRecommendationKind
			}
			bindingInputs = append(bindingInputs, CreateBindingInput{
				ProductID:       productID,
				ModuleElementID: it.ModuleElementID,
				ArchProcessID:   it.ArchProcessID,
				BindingSource:   it.BindingSource,
				Confidence:      it.Confidence,
				ArtifactHint:    it.ArtifactHint,
				Operator:        op,
			})
		case RecKindServiceClaim:
			if it.ModuleElementID == 0 || it.ServiceID == 0 {
				return nil, ErrInvalidRecommendationKind
			}
			autoBind := it.AutoBindProcess
			if autoBind == nil {
				autoBind = &trueDefault
			}
			claimItems = append(claimItems, ClaimItem{
				ServiceID:       it.ServiceID,
				ModuleID:        uint64(it.ModuleElementID),
				ImplKey:         it.ImplKey,
				AutoBindProcess: autoBind,
			})
		default:
			return nil, ErrInvalidRecommendationKind
		}
	}

	res := &ConfirmRecommendationsResult{}
	if len(bindingInputs) > 0 {
		bRes, err := BatchCreateModuleProcessBindings(db.WithContext(ctx), productID, op, bindingInputs)
		if err != nil {
			return nil, err
		}
		res.ConfirmedBindingCount = bRes.CreatedCount
		res.SkippedCount = bRes.SkippedCount
	}
	if len(claimItems) > 0 {
		// 逐项检验 Service 归属当前产品防止跨产品 Confirm
		for _, ci := range claimItems {
			var cnt int64
			if err := db.WithContext(ctx).Model(&models.ModuleService{}).
				Where("id = ? AND product_id = ?", ci.ServiceID, productID).
				Count(&cnt).Error; err != nil {
				return nil, err
			}
			if cnt == 0 {
				return nil, ErrModuleServiceNotFound
			}
		}
		cRes, err := ClaimServices(ctx, db, op, claimItems)
		if err != nil {
			return nil, err
		}
		res.ConfirmedClaimCount = cRes.ClaimedCount
		res.AttributionJobID = cRes.AttributionJobID
	}
	return res, nil
}

// IgnoreBindingRecommendations 将推荐忽略键持久化到分产品配置 product.<id>.ignored_binding_recs。
func IgnoreBindingRecommendations(db *gorm.DB, productID uint, keys []string, operatorID uint) ([]string, error) {
	existing := loadIgnoredBindingRecKeys(db, productID)
	for _, k := range keys {
		if trimmed := strings.TrimSpace(k); trimmed != "" {
			existing[trimmed] = true
		}
	}
	allKeys := make([]string, 0, len(existing))
	for k := range existing {
		allKeys = append(allKeys, k)
	}
	sort.Strings(allKeys)

	payload, _ := json.Marshal(allKeys)
	settingKey := ignoredBindingRecsSettingKey(productID)
	row := models.ModuleSetting{
		SettingKey:  settingKey,
		SettingVal:  string(payload),
		Description: fmt.Sprintf("产品 #%d 已忽略的智能推荐绑定键清单 (ADR-36 M56)", productID),
		UpdatedBy:   fmt.Sprintf("user:%d", operatorID),
	}
	if err := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "setting_key"}},
		DoUpdates: clause.AssignmentColumns([]string{"setting_val", "description", "updated_by", "updated_at"}),
	}).Create(&row).Error; err != nil {
		return nil, err
	}
	return allKeys, nil
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// AutoConvergeBindingsResult 汇总三通道唯一 HIGH 置信进程绑定的自动收敛结果 (ADR-38 D8)。
type AutoConvergeBindingsResult struct {
	CreatedCount         int          `json:"created_count"`
	SkippedConflictCount int          `json:"skipped_conflict_count"`
	SkippedIgnoredCount  int          `json:"skipped_ignored_count"`
	CreatedBindings      []BindingDTO `json:"created_bindings,omitempty"`
}

// AutoConvergeHighConfProcessBindings 对未人工忽略且跨三通道唯一 HIGH 置信的「进程 <-> 业务模块」推荐执行自动绑定收敛。
func AutoConvergeHighConfProcessBindings(
	ctx context.Context,
	db *gorm.DB,
	productID uint,
	operatorID uint,
) (*AutoConvergeBindingsResult, error) {
	out := &AutoConvergeBindingsResult{}
	if db == nil {
		return out, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	ownCfg := LoadProductOwnershipConfig(ctx, db, productID)
	if !ownCfg.EffectiveAutoBindProcessHighConf() {
		return out, nil
	}

	recResp, err := BuildBindingRecommendations(ctx, db, BindingRecommendationQuery{
		ProductID: productID,
	})
	if err != nil {
		return nil, err
	}
	out.SkippedIgnoredCount = recResp.IgnoredCount

	highByAP := make(map[uint64][]ProcessModuleRecommendationDTO)
	for _, rec := range recResp.ProcessModuleRecs {
		if rec.Confidence != models.BindingConfidenceHigh || rec.ArchProcessID == 0 || rec.ModuleElementID == 0 {
			continue
		}
		highByAP[rec.ArchProcessID] = append(highByAP[rec.ArchProcessID], rec)
	}

	apIDs := make([]uint64, 0, len(highByAP))
	for apID := range highByAP {
		apIDs = append(apIDs, apID)
	}
	sort.Slice(apIDs, func(i, j int) bool { return apIDs[i] < apIDs[j] })

	var createdRows []models.ModuleProcessBinding
	for _, apID := range apIDs {
		cands := highByAP[apID]
		distinctMods := make(map[uint]bool, len(cands))
		for _, c := range cands {
			distinctMods[c.ModuleElementID] = true
		}
		if len(distinctMods) != 1 {
			out.SkippedConflictCount++
			continue
		}
		chosen := cands[0]
		apCopy := chosen.ArchProcessID
		if err := AssertContractImplProcessDisjoint(db.WithContext(ctx), uint64(chosen.ModuleElementID), nil, &apCopy); err != nil {
			out.SkippedConflictCount++
			continue
		}

		row := models.ModuleProcessBinding{
			ProductID:       productID,
			ModuleElementID: chosen.ModuleElementID,
			ArchProcessID:   chosen.ArchProcessID,
			BindingSource:   chosen.BindingSource,
			Confidence:      models.BindingConfidenceHigh,
			ArtifactHint:    chosen.ArtifactHint,
			CreatedBy:       operatorID,
		}
		txRes := db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "module_element_id"}, {Name: "arch_process_id"}},
			DoNothing: true,
		}).Create(&row)
		if txRes.Error != nil {
			return nil, txRes.Error
		}
		if txRes.RowsAffected > 0 {
			createdRows = append(createdRows, row)
		}
	}

	out.CreatedCount = len(createdRows)
	if len(createdRows) > 0 {
		dtos, err := hydrateBindings(db.WithContext(ctx), productID, createdRows)
		if err != nil {
			return nil, err
		}
		out.CreatedBindings = dtos
	}
	return out, nil
}
