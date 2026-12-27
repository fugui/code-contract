package governance

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"sort"
	"strings"
	"time"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

var (
	// ErrProtoFileNotFound 表示目标 Proto 文件不存在或不属于当前产品域。
	ErrProtoFileNotFound = errors.New("Proto 文件不存在或不属于当前产品")
	// ErrInvalidOwnershipInput 表示人工指定归属参数不合法。
	ErrInvalidOwnershipInput = errors.New("请提供有效的目标模块 owner_element_id 或设置 reset_auto=true")
)

// ReconcileOwnershipOptions 控制 ProtoFile 归属物化重算范围。
type ReconcileOwnershipOptions struct {
	ProductID  uint
	GitRepoIDs []uint64
}

// ReconcileOwnershipResult 汇总归属物化重算计数与耗时。
type ReconcileOwnershipResult struct {
	ProductID      uint           `json:"product_id"`
	ProcessedCount int            `json:"processed_count"`
	UpdatedCount   int            `json:"updated_count"`
	StatusCounts   map[string]int `json:"status_counts"`
	DurationMs     int64          `json:"duration_ms"`
}

// OverrideOwnershipInput 描述人工裁决或重置 ProtoFile 归属的入参。
type OverrideOwnershipInput struct {
	ProtoFileID    uint64
	ProductID      uint
	OwnerElementID *uint
	ResetAuto      bool
	Rationale      string
	OperatorID     uint
}

// ProtoOwnershipGapsQuery 控制归属覆盖与缺口报表查询条件。
type ProtoOwnershipGapsQuery struct {
	ProductID   uint
	SubsystemID uint
	GapReason   string
}

// ProtoOwnershipGapFileDTO 描述存在归属缺口或歧义的单条 Proto 文件摘要。
type ProtoOwnershipGapFileDTO struct {
	ProtoFileID      uint64                       `json:"proto_file_id"`
	FilePath         string                       `json:"file_path"`
	RepoFilePath     string                       `json:"repo_file_path"`
	OwnerMatchStatus string                       `json:"owner_match_status"`
	OwnerGapReason   string                       `json:"owner_gap_reason"`
	Candidates       []models.ProtoOwnerCandidate `json:"candidates,omitempty"`
}

// ProtoOwnershipGapRepoDTO 按仓库聚合的归属缺口清单。
type ProtoOwnershipGapRepoDTO struct {
	GitRepoID          uint64                     `json:"git_repo_id"`
	PlatformRepoID     uint64                     `json:"platform_repo_id"`
	RepoName           string                     `json:"repo_name"`
	SubsystemElementID *uint                      `json:"subsystem_element_id,omitempty"`
	SubsystemCode      string                     `json:"subsystem_code"`
	SubsystemName      string                     `json:"subsystem_name"`
	TotalFiles         int                        `json:"total_files"`
	MatchedExactFiles  int                        `json:"matched_exact_files"`
	GapFileCount       int                        `json:"gap_file_count"`
	PrimaryGapReason   string                     `json:"primary_gap_reason"`
	StatusCounts       map[string]int             `json:"status_counts"`
	SampleFiles        []ProtoOwnershipGapFileDTO `json:"sample_files,omitempty"`
}

// ProtoOwnershipGapSubsystemDTO 按子系统聚合的归属覆盖统计。
type ProtoOwnershipGapSubsystemDTO struct {
	SubsystemElementID *uint                      `json:"subsystem_element_id,omitempty"`
	SubsystemCode      string                     `json:"subsystem_code"`
	SubsystemName      string                     `json:"subsystem_name"`
	TotalFiles         int                        `json:"total_files"`
	MatchedExactFiles  int                        `json:"matched_exact_files"`
	GapFileCount       int                        `json:"gap_file_count"`
	CoverageRatio      float64                    `json:"coverage_ratio"`
	Repos              []ProtoOwnershipGapRepoDTO `json:"repos"`
}

// ProtoOwnershipGapsSummaryDTO 汇总产品级 9 态分布与缺口关键指标。
type ProtoOwnershipGapsSummaryDTO struct {
	TotalFiles              int            `json:"total_files"`
	MatchedExactFiles       int            `json:"matched_exact_files"`
	MatchedRepoRootFiles    int            `json:"matched_repo_root_files"`
	SubsystemFallbackFiles  int            `json:"subsystem_fallback_files"`
	AmbiguousFiles          int            `json:"ambiguous_files"`
	ExemptSharedBaseFiles   int            `json:"exempt_shared_base_files"`
	ExternalCopyFiles       int            `json:"external_copy_files"`
	UnmatchedNoRepoModFiles int            `json:"unmatched_no_repo_module_files"`
	UnmatchedNoSubdirFiles  int            `json:"unmatched_no_subdir_files"`
	PendingFiles            int            `json:"pending_files"`
	TotalGapFiles           int            `json:"total_gap_files"`
	ModuleCoverageRatio     float64        `json:"module_coverage_ratio"`
	EffectiveCoverageRatio  float64        `json:"effective_coverage_ratio"`
	StatusCounts            map[string]int `json:"status_counts"`
}

// ProtoOwnershipGapsResponseDTO 返回归属覆盖率看板与按子系统→仓库聚合的缺口清单。
type ProtoOwnershipGapsResponseDTO struct {
	ProductID  uint                            `json:"product_id"`
	Summary    ProtoOwnershipGapsSummaryDTO    `json:"summary"`
	Subsystems []ProtoOwnershipGapSubsystemDTO `json:"subsystems"`
	Ambiguous  []ProtoOwnershipGapFileDTO      `json:"ambiguous_files"`
}

// DuplicateSupplyQuery 控制未豁免多仓重复供给查询过滤。
type DuplicateSupplyQuery struct {
	ProductID        uint
	ContentIdentical *bool
	IncludeResolved  bool
}

// DuplicateSupplyCandidateDTO 描述同一逻辑路径下的单个供给仓库候选文件。
type DuplicateSupplyCandidateDTO struct {
	ProtoFileID    uint64   `json:"proto_file_id"`
	GitRepoID      uint64   `json:"git_repo_id"`
	PlatformRepoID uint64   `json:"platform_repo_id"`
	RepoName       string   `json:"repo_name"`
	BundleID       uint64   `json:"bundle_id"`
	SubsystemID    *uint    `json:"subsystem_element_id,omitempty"`
	SubsystemName  string   `json:"subsystem_name,omitempty"`
	RepoFilePath   string   `json:"repo_file_path"`
	CleanRelPath   string   `json:"clean_rel_path"`
	ContentSHA256  string   `json:"content_sha256"`
	IsWinner       bool     `json:"is_winner"`
	UniqueSymbols  []string `json:"unique_symbols,omitempty"`
}

// DuplicateSupplyItemDTO 描述一条未豁免跨仓重复供给侦测条目（D9）。
type DuplicateSupplyItemDTO struct {
	LogicalPath       string                        `json:"logical_path"`
	RepoCount         int                           `json:"repo_count"`
	FileCopies        int                           `json:"file_copies"`
	ContentIdentical  bool                          `json:"content_identical"`
	HasManualOwner    bool                          `json:"has_manual_owner"`
	RecommendedAction string                        `json:"recommended_action"` // EXEMPT_OR_REMEDIATE | REMEDIATE
	SymbolDiff        map[string][]string           `json:"symbol_diff,omitempty"`
	Candidates        []DuplicateSupplyCandidateDTO `json:"candidates"`
}

// DuplicateSuppliesResponseDTO 返回未豁免跨仓重复供给清单。
type DuplicateSuppliesResponseDTO struct {
	ProductID uint                     `json:"product_id"`
	Total     int                      `json:"total"`
	Items     []DuplicateSupplyItemDTO `json:"items"`
}

// LoadProductOwnershipConfig 直接从 contract_proto_governance_configs 读取指定产品的 ownership_attribution 配置。
func LoadProductOwnershipConfig(ctx context.Context, db *gorm.DB, productID uint) models.OwnershipAttributionConfig {
	def := models.DefaultOwnershipAttributionConfig()
	if db == nil {
		return def
	}
	var rec models.ProtoGovernanceConfig
	err := db.WithContext(ctx).
		Where("product_id = ? AND is_active = true", productID).
		Order("revision DESC, id DESC").
		Limit(1).
		Find(&rec).Error
	if err != nil || rec.ID == 0 || len(rec.ConfigJSON) == 0 {
		return def
	}
	var wrapper struct {
		Global struct {
			OwnershipAttribution *models.OwnershipAttributionConfig `json:"ownership_attribution"`
		} `json:"global"`
	}
	if err := json.Unmarshal(rec.ConfigJSON, &wrapper); err != nil || wrapper.Global.OwnershipAttribution == nil {
		return def
	}
	cfg := *wrapper.Global.OwnershipAttribution
	if cfg.ExemptGlobs == nil {
		cfg.ExemptGlobs = append([]string(nil), def.ExemptGlobs...)
	}
	if cfg.AllowRepoRootFallback == nil {
		cfg.AllowRepoRootFallback = def.AllowRepoRootFallback
	}
	if cfg.AutoClaimOnEnroll == nil {
		cfg.AutoClaimOnEnroll = def.AutoClaimOnEnroll
	}
	if cfg.AutoBindProcessHighConf == nil {
		cfg.AutoBindProcessHighConf = def.AutoBindProcessHighConf
	}
	if cfg.AutoSynthesizeSingleModuleDep == nil {
		cfg.AutoSynthesizeSingleModuleDep = def.AutoSynthesizeSingleModuleDep
	}
	return cfg
}

// MatchGlobPattern 支持 POSIX '/' 段与 '**' 跨段通配符的路径匹配器。
func MatchGlobPattern(pattern, relPath string) bool {
	pClean := posixCleanRelPath(pattern)
	rClean := posixCleanRelPath(relPath)
	if pClean == "" || rClean == "" {
		return false
	}
	pSegs := strings.Split(pClean, "/")
	rSegs := strings.Split(rClean, "/")

	memo := make(map[[2]int]bool, len(pSegs)*len(rSegs))
	var match func(pi, ri int) bool
	match = func(pi, ri int) bool {
		key := [2]int{pi, ri}
		if v, ok := memo[key]; ok {
			return v
		}
		var res bool
		switch {
		case pi == len(pSegs) && ri == len(rSegs):
			res = true
		case pi == len(pSegs):
			res = false
		case pSegs[pi] == "**":
			if match(pi+1, ri) {
				res = true
			} else if ri < len(rSegs) && match(pi, ri+1) {
				res = true
			}
		case ri == len(rSegs):
			res = false
		default:
			matched, err := path.Match(pSegs[pi], rSegs[ri])
			res = err == nil && matched && match(pi+1, ri+1)
		}
		memo[key] = res
		return res
	}
	return match(0, 0)
}

func matchesAnyGlob(globs []string, candidates ...string) bool {
	for _, g := range globs {
		if strings.TrimSpace(g) == "" {
			continue
		}
		for _, c := range candidates {
			if strings.TrimSpace(c) == "" {
				continue
			}
			if MatchGlobPattern(g, c) {
				return true
			}
		}
	}
	return false
}

// ReconcileProtoFileOwnership 按 ADR-38 四步算法为指定产品（或仓库子集）幂等计算并物化 ProtoFile 归属。
func ReconcileProtoFileOwnership(ctx context.Context, db *gorm.DB, opts ReconcileOwnershipOptions) (*ReconcileOwnershipResult, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	startedAt := time.Now()

	statusCounts := newEmptyOwnershipStatusCounts()
	res := &ReconcileOwnershipResult{
		ProductID:    opts.ProductID,
		StatusCounts: statusCounts,
	}

	// 1. 加载目标产品下的 GitRepo 集合
	var repos []models.GitRepo
	repoQ := db.WithContext(ctx).Model(&models.GitRepo{})
	if len(opts.GitRepoIDs) > 0 {
		repoQ = repoQ.Where("id IN ?", opts.GitRepoIDs)
	} else if opts.ProductID > 0 {
		repoQ = repoQ.Where("product_id = ?", opts.ProductID)
	}
	if err := repoQ.Order("id ASC").Find(&repos).Error; err != nil {
		return nil, err
	}
	if len(repos) == 0 {
		res.DurationMs = time.Since(startedAt).Milliseconds()
		return res, nil
	}

	repoByID := make(map[uint64]models.GitRepo, len(repos))
	repoIDs := make([]uint64, 0, len(repos))
	productSet := make(map[uint]struct{})
	if opts.ProductID > 0 {
		productSet[opts.ProductID] = struct{}{}
	}
	for _, r := range repos {
		repoByID[r.ID] = r
		repoIDs = append(repoIDs, r.ID)
		if r.ProductID != nil && *r.ProductID > 0 {
			productSet[*r.ProductID] = struct{}{}
		}
	}

	// 2. 按产品预加载架构快照与治理配置
	snapByProduct := make(map[uint]*archsnap.ProductArchSnapshot, len(productSet))
	cfgByProduct := make(map[uint]models.OwnershipAttributionConfig, len(productSet))
	modsByProductAndRepo := make(map[uint]map[uint][]models.PlatformArchElement)

	loadProductContext := func(pid uint) (*archsnap.ProductArchSnapshot, models.OwnershipAttributionConfig, map[uint][]models.PlatformArchElement, error) {
		if snap, ok := snapByProduct[pid]; ok {
			return snap, cfgByProduct[pid], modsByProductAndRepo[pid], nil
		}
		snap, err := archsnap.LoadProductArchSnapshot(db.WithContext(ctx), pid)
		if err != nil {
			return nil, models.OwnershipAttributionConfig{}, nil, err
		}
		cfg := LoadProductOwnershipConfig(ctx, db, pid)
		byRepo := make(map[uint][]models.PlatformArchElement)
		for _, el := range snap.Elements {
			if el.Type != models.ArchElemTypeModule || el.RepoID == nil || *el.RepoID == 0 {
				continue
			}
			if snap.ProfileStatus(el.ID) == models.ArchProfileStatusDetached {
				continue
			}
			byRepo[*el.RepoID] = append(byRepo[*el.RepoID], el)
		}
		for rid := range byRepo {
			sort.Slice(byRepo[rid], func(i, j int) bool { return byRepo[rid][i].ID < byRepo[rid][j].ID })
		}
		snapByProduct[pid] = snap
		cfgByProduct[pid] = cfg
		modsByProductAndRepo[pid] = byRepo
		return snap, cfg, byRepo, nil
	}
	for pid := range productSet {
		if _, _, _, err := loadProductContext(pid); err != nil {
			return nil, err
		}
	}
	if _, _, _, err := loadProductContext(opts.ProductID); err != nil {
		return nil, err
	}

	// 3. 查询待处理（is_deleted = false）的 ProtoFile
	var pfiles []models.ProtoFile
	if err := db.WithContext(ctx).
		Where("is_deleted = false AND git_repo_id IN ?", repoIDs).
		Order("id ASC").
		Find(&pfiles).Error; err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	for _, pf := range pfiles {
		res.ProcessedCount++
		if pf.OwnerManualOverride {
			st := pf.OwnerMatchStatus
			if st == "" {
				st = models.OwnerMatchStatusMatchedExact
			}
			statusCounts[st]++
			continue
		}

		repo := repoByID[pf.GitRepoID]
		pid := opts.ProductID
		if repo.ProductID != nil && *repo.ProductID > 0 {
			pid = *repo.ProductID
		}
		snap, cfg, modsByRepo, err := loadProductContext(pid)
		if err != nil {
			return nil, err
		}

		computed := computeProtoFileOwnership(pf, repo, snap, cfg, modsByRepo)
		statusCounts[computed.status]++

		if !protoFileOwnershipChanged(pf, computed) && pf.OwnerResolvedAt != nil {
			continue
		}

		updates := map[string]any{
			"owner_element_id":           computed.ownerElementID,
			"owner_subsystem_element_id": computed.ownerSubsystemElementID,
			"owner_match_status":         computed.status,
			"owner_gap_reason":           computed.gapReason,
			"owner_matched_subdir":       computed.matchedSubdir,
			"owner_candidates_json":      computed.candidatesJSON,
			"owner_resolved_at":          now,
		}
		if err := db.WithContext(ctx).Model(&models.ProtoFile{}).Where("id = ?", pf.ID).Updates(updates).Error; err != nil {
			return nil, err
		}
		res.UpdatedCount++
	}

	res.DurationMs = time.Since(startedAt).Milliseconds()
	return res, nil
}

type computedOwnership struct {
	ownerElementID          *uint
	ownerSubsystemElementID *uint
	status                  string
	gapReason               string
	matchedSubdir           string
	candidatesJSON          datatypes.JSON
}

func computeProtoFileOwnership(
	pf models.ProtoFile,
	repo models.GitRepo,
	snap *archsnap.ProductArchSnapshot,
	cfg models.OwnershipAttributionConfig,
	modsByRepo map[uint][]models.PlatformArchElement,
) computedOwnership {
	emptyCands := datatypes.JSON([]byte("[]"))

	repoRelPath := posixCleanRelPath(archsnap.FirstNonEmptyString(pf.RepoFilePath, pf.CleanRelPath, pf.FilePath))
	cleanPath := posixCleanRelPath(archsnap.FirstNonEmptyString(pf.CleanRelPath, pf.FilePath))

	// Step 1: 路径归一化与显式共享基座豁免（先于副本判定）
	if pf.IsHarvestedBase ||
		pf.Category == models.ProtoCategoryBaseLib ||
		repo.PlatformRepoID == 0 ||
		repo.PlatformRepoID == models.SystemSharedBasePlatformRepoID ||
		matchesAnyGlob(cfg.ExemptGlobs, repoRelPath, cleanPath) {
		return computedOwnership{
			status:         models.OwnerMatchStatusExemptSharedBase,
			gapReason:      models.OwnerGapReasonNone,
			candidatesJSON: emptyCands,
		}
	}

	var repoSubID *uint
	if repo.SubsystemElementID != nil && *repo.SubsystemElementID > 0 {
		sid := *repo.SubsystemElementID
		repoSubID = &sid
	}

	// Step 2: 未豁免外部副本隔离 (O-1)
	if pf.IsExternalCopy {
		return computedOwnership{
			ownerSubsystemElementID: repoSubID,
			status:                  models.OwnerMatchStatusExternalCopy,
			gapReason:               models.OwnerGapReasonNone,
			candidatesJSON:          emptyCands,
		}
	}

	// Step 3: 仓内段边界最长前缀匹配与防吞噬护栏
	candidates := modsByRepo[uint(repo.PlatformRepoID)]
	gapReason := models.OwnerGapReasonNone
	if len(candidates) == 0 {
		gapReason = models.OwnerGapReasonNoRepoModule
	} else {
		bestMods := MatchRepoModulePaths(repoRelPath, candidates)
		if len(bestMods) == 1 {
			chosen := bestMods[0]
			modID := chosen.ID
			subID := resolveSubsystemIDForModule(chosen, snap, repoSubID)
			return computedOwnership{
				ownerElementID:          &modID,
				ownerSubsystemElementID: subID,
				status:                  models.OwnerMatchStatusMatchedExact,
				gapReason:               models.OwnerGapReasonNone,
				matchedSubdir:           posixCleanRelPath(chosen.Subdirectory),
				candidatesJSON:          emptyCands,
			}
		}
		if len(bestMods) > 1 {
			cands := make([]models.ProtoOwnerCandidate, 0, len(bestMods))
			for _, m := range bestMods {
				cands = append(cands, models.ProtoOwnerCandidate{
					ModuleID:     m.ID,
					Identifier:   m.Identifier,
					Name:         m.DisplayName(),
					Subdirectory: posixCleanRelPath(m.Subdirectory),
					ModuleKind:   snap.ModuleKind(m.ID),
				})
			}
			raw, _ := json.Marshal(cands)
			return computedOwnership{
				ownerSubsystemElementID: repoSubID,
				status:                  models.OwnerMatchStatusAmbiguous,
				gapReason:               models.OwnerGapReasonNone,
				matchedSubdir:           posixCleanRelPath(bestMods[0].Subdirectory),
				candidatesJSON:          datatypes.JSON(raw),
			}
		}

		// 防 Monorepo 吞噬护栏：仅当全仓仅有 1 个模块且其 subdirectory 为空时才允许 MATCHED_REPO_ROOT
		if cfg.EffectiveAllowRepoRootFallback() && len(candidates) == 1 && IsRepoRootModule(candidates[0]) {
			chosen := candidates[0]
			modID := chosen.ID
			subID := resolveSubsystemIDForModule(chosen, snap, repoSubID)
			return computedOwnership{
				ownerElementID:          &modID,
				ownerSubsystemElementID: subID,
				status:                  models.OwnerMatchStatusMatchedRepoRoot,
				gapReason:               models.OwnerGapReasonNone,
				candidatesJSON:          emptyCands,
			}
		}

		gapReason = models.OwnerGapReasonNoSubdir
	}

	// Step 4: 子系统级只读回退归因（O-5：严禁写入 owner_element_id，正交保留 owner_gap_reason）
	if repoSubID != nil {
		return computedOwnership{
			ownerElementID:          nil,
			ownerSubsystemElementID: repoSubID,
			status:                  models.OwnerMatchStatusMatchedSubsystemFallback,
			gapReason:               gapReason,
			candidatesJSON:          emptyCands,
		}
	}

	status := models.OwnerMatchStatusUnmatchedNoSubdir
	if gapReason == models.OwnerGapReasonNoRepoModule {
		status = models.OwnerMatchStatusUnmatchedNoRepoModule
	}
	return computedOwnership{
		status:         status,
		gapReason:      gapReason,
		candidatesJSON: emptyCands,
	}
}

func resolveSubsystemIDForModule(mod models.PlatformArchElement, snap *archsnap.ProductArchSnapshot, fallback *uint) *uint {
	if snap != nil {
		if sub := snap.SubsystemOf(mod.ID); sub != nil && sub.ID > 0 {
			sid := sub.ID
			return &sid
		}
	}
	return fallback
}

func uintPtrEqual(a, b *uint) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func protoFileOwnershipChanged(pf models.ProtoFile, c computedOwnership) bool {
	if !uintPtrEqual(pf.OwnerElementID, c.ownerElementID) {
		return true
	}
	if !uintPtrEqual(pf.OwnerSubsystemElementID, c.ownerSubsystemElementID) {
		return true
	}
	if pf.OwnerMatchStatus != c.status || pf.OwnerGapReason != c.gapReason || pf.OwnerMatchedSubdir != c.matchedSubdir {
		return true
	}
	curCands := strings.TrimSpace(string(pf.OwnerCandidatesJSON))
	if curCands == "" {
		curCands = "[]"
	}
	newCands := strings.TrimSpace(string(c.candidatesJSON))
	if newCands == "" {
		newCands = "[]"
	}
	return curCands != newCands
}

func newEmptyOwnershipStatusCounts() map[string]int {
	return map[string]int{
		models.OwnerMatchStatusPending:                  0,
		models.OwnerMatchStatusMatchedExact:             0,
		models.OwnerMatchStatusMatchedRepoRoot:          0,
		models.OwnerMatchStatusMatchedSubsystemFallback: 0,
		models.OwnerMatchStatusAmbiguous:                0,
		models.OwnerMatchStatusExemptSharedBase:         0,
		models.OwnerMatchStatusExternalCopy:             0,
		models.OwnerMatchStatusUnmatchedNoRepoModule:    0,
		models.OwnerMatchStatusUnmatchedNoSubdir:        0,
	}
}

// OverrideProtoFileOwnership 人工裁决 AMBIGUOUS/特例文件归属（置 owner_manual_override=true）或恢复自动计算。
func OverrideProtoFileOwnership(ctx context.Context, db *gorm.DB, in OverrideOwnershipInput) (*models.ProtoFile, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var pf models.ProtoFile
	if err := db.WithContext(ctx).Where("id = ? AND is_deleted = false", in.ProtoFileID).First(&pf).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProtoFileNotFound
		}
		return nil, err
	}

	var repo models.GitRepo
	if err := db.WithContext(ctx).First(&repo, pf.GitRepoID).Error; err != nil {
		return nil, err
	}
	if in.ProductID > 0 && (repo.ProductID == nil || *repo.ProductID != in.ProductID) {
		return nil, ErrProtoFileNotFound
	}

	if in.ResetAuto {
		if err := db.WithContext(ctx).Model(&models.ProtoFile{}).Where("id = ?", pf.ID).Updates(map[string]any{
			"owner_manual_override": false,
		}).Error; err != nil {
			return nil, err
		}
		pid := in.ProductID
		if pid == 0 && repo.ProductID != nil {
			pid = *repo.ProductID
		}
		if _, err := ReconcileProtoFileOwnership(ctx, db, ReconcileOwnershipOptions{
			ProductID:  pid,
			GitRepoIDs: []uint64{pf.GitRepoID},
		}); err != nil {
			return nil, err
		}
		if err := db.WithContext(ctx).First(&pf, pf.ID).Error; err != nil {
			return nil, err
		}
		return &pf, nil
	}

	if in.OwnerElementID == nil || *in.OwnerElementID == 0 {
		return nil, ErrInvalidOwnershipInput
	}

	var el models.PlatformArchElement
	if err := db.WithContext(ctx).First(&el, *in.OwnerElementID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, archsnap.ErrElementNotFound
		}
		return nil, err
	}
	if el.Type != models.ArchElemTypeModule {
		return nil, archsnap.ErrElementTypeInvalid
	}
	elProdID, elSubID, err := models.ResolveElementProductAndSubsystemID(db.WithContext(ctx), el.ID)
	if err != nil {
		return nil, archsnap.ErrElementNotFound
	}
	if in.ProductID > 0 && elProdID != in.ProductID {
		return nil, archsnap.ErrElementNotFound
	}
	if el.RepoID == nil || uint64(*el.RepoID) != repo.PlatformRepoID {
		return nil, ErrInvalidOwnershipInput
	}

	var subPtr *uint
	if elSubID > 0 {
		subPtr = &elSubID
	} else if repo.SubsystemElementID != nil && *repo.SubsystemElementID > 0 {
		sid := *repo.SubsystemElementID
		subPtr = &sid
	}

	now := time.Now().UTC()
	modID := el.ID
	updates := map[string]any{
		"owner_element_id":           &modID,
		"owner_subsystem_element_id": subPtr,
		"owner_match_status":         models.OwnerMatchStatusMatchedExact,
		"owner_gap_reason":           models.OwnerGapReasonNone,
		"owner_matched_subdir":       posixCleanRelPath(el.Subdirectory),
		"owner_candidates_json":      datatypes.JSON([]byte("[]")),
		"owner_manual_override":      true,
		"owner_resolved_at":          now,
	}
	if err := db.WithContext(ctx).Model(&models.ProtoFile{}).Where("id = ?", pf.ID).Updates(updates).Error; err != nil {
		return nil, err
	}
	if err := db.WithContext(ctx).First(&pf, pf.ID).Error; err != nil {
		return nil, err
	}
	return &pf, nil
}
