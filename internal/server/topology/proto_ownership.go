package topology

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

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
	snapByProduct := make(map[uint]*ProductArchSnapshot, len(productSet))
	cfgByProduct := make(map[uint]models.OwnershipAttributionConfig, len(productSet))
	modsByProductAndRepo := make(map[uint]map[uint][]models.PlatformArchElement)

	loadProductContext := func(pid uint) (*ProductArchSnapshot, models.OwnershipAttributionConfig, map[uint][]models.PlatformArchElement, error) {
		if snap, ok := snapByProduct[pid]; ok {
			return snap, cfgByProduct[pid], modsByProductAndRepo[pid], nil
		}
		snap, err := LoadProductArchSnapshot(db.WithContext(ctx), pid)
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
	snap *ProductArchSnapshot,
	cfg models.OwnershipAttributionConfig,
	modsByRepo map[uint][]models.PlatformArchElement,
) computedOwnership {
	emptyCands := datatypes.JSON([]byte("[]"))

	repoRelPath := posixCleanRelPath(firstNonEmptyString(pf.RepoFilePath, pf.CleanRelPath, pf.FilePath))
	cleanPath := posixCleanRelPath(firstNonEmptyString(pf.CleanRelPath, pf.FilePath))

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

func resolveSubsystemIDForModule(mod models.PlatformArchElement, snap *ProductArchSnapshot, fallback *uint) *uint {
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
			return nil, ErrElementNotFound
		}
		return nil, err
	}
	if el.Type != models.ArchElemTypeModule {
		return nil, ErrElementTypeInvalid
	}
	elProdID, elSubID, err := models.ResolveElementProductAndSubsystemID(db.WithContext(ctx), el.ID)
	if err != nil {
		return nil, ErrElementNotFound
	}
	if in.ProductID > 0 && elProdID != in.ProductID {
		return nil, ErrElementNotFound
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

// BuildProtoOwnershipGaps 按「子系统 → 仓库」聚合当前产品的归属覆盖率与缺口清单。
func BuildProtoOwnershipGaps(ctx context.Context, db *gorm.DB, q ProtoOwnershipGapsQuery) (*ProtoOwnershipGapsResponseDTO, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	snap, err := LoadProductArchSnapshot(db.WithContext(ctx), q.ProductID)
	if err != nil {
		return nil, err
	}

	var repos []models.GitRepo
	repoQ := db.WithContext(ctx).Where("sync_enabled = true")
	if q.ProductID > 0 {
		repoQ = repoQ.Where("product_id = ?", q.ProductID)
	}
	if err := repoQ.Order("id ASC").Find(&repos).Error; err != nil {
		return nil, err
	}

	resp := &ProtoOwnershipGapsResponseDTO{
		ProductID:  q.ProductID,
		Summary:    ProtoOwnershipGapsSummaryDTO{StatusCounts: newEmptyOwnershipStatusCounts()},
		Subsystems: make([]ProtoOwnershipGapSubsystemDTO, 0),
		Ambiguous:  make([]ProtoOwnershipGapFileDTO, 0),
	}
	if len(repos) == 0 {
		return resp, nil
	}

	repoByID := make(map[uint64]models.GitRepo, len(repos))
	repoIDs := make([]uint64, 0, len(repos))
	for _, r := range repos {
		repoByID[r.ID] = r
		repoIDs = append(repoIDs, r.ID)
	}

	var pfiles []models.ProtoFile
	if err := db.WithContext(ctx).
		Where("is_deleted = false AND git_repo_id IN ?", repoIDs).
		Order("git_repo_id ASC, repo_file_path ASC, file_path ASC, id ASC").
		Find(&pfiles).Error; err != nil {
		return nil, err
	}

	gapFilter := strings.ToUpper(strings.TrimSpace(q.GapReason))
	type repoAgg struct {
		dto        ProtoOwnershipGapRepoDTO
		gapReasons map[string]int
	}
	repoAggs := make(map[uint64]*repoAgg)

	for _, pf := range pfiles {
		repo := repoByID[pf.GitRepoID]
		effSubID := pf.OwnerSubsystemElementID
		if effSubID == nil && repo.SubsystemElementID != nil && *repo.SubsystemElementID > 0 {
			sid := *repo.SubsystemElementID
			effSubID = &sid
		}
		if q.SubsystemID > 0 && (effSubID == nil || *effSubID != q.SubsystemID) {
			continue
		}

		st := pf.OwnerMatchStatus
		if st == "" {
			st = models.OwnerMatchStatusPending
		}
		resp.Summary.TotalFiles++
		resp.Summary.StatusCounts[st]++
		switch st {
		case models.OwnerMatchStatusMatchedExact:
			resp.Summary.MatchedExactFiles++
		case models.OwnerMatchStatusMatchedRepoRoot:
			resp.Summary.MatchedRepoRootFiles++
		case models.OwnerMatchStatusMatchedSubsystemFallback:
			resp.Summary.SubsystemFallbackFiles++
		case models.OwnerMatchStatusAmbiguous:
			resp.Summary.AmbiguousFiles++
		case models.OwnerMatchStatusExemptSharedBase:
			resp.Summary.ExemptSharedBaseFiles++
		case models.OwnerMatchStatusExternalCopy:
			resp.Summary.ExternalCopyFiles++
		case models.OwnerMatchStatusUnmatchedNoRepoModule:
			resp.Summary.UnmatchedNoRepoModFiles++
		case models.OwnerMatchStatusUnmatchedNoSubdir:
			resp.Summary.UnmatchedNoSubdirFiles++
		case models.OwnerMatchStatusPending:
			resp.Summary.PendingFiles++
		}

		var cands []models.ProtoOwnerCandidate
		if len(pf.OwnerCandidatesJSON) > 0 {
			_ = json.Unmarshal(pf.OwnerCandidatesJSON, &cands)
		}
		if st == models.OwnerMatchStatusAmbiguous && (gapFilter == "" || gapFilter == "AMBIGUOUS") {
			resp.Ambiguous = append(resp.Ambiguous, ProtoOwnershipGapFileDTO{
				ProtoFileID:      pf.ID,
				FilePath:         pf.FilePath,
				RepoFilePath:     pf.RepoFilePath,
				OwnerMatchStatus: st,
				OwnerGapReason:   pf.OwnerGapReason,
				Candidates:       cands,
			})
		}

		isGap := pf.OwnerGapReason != "" || st == models.OwnerMatchStatusAmbiguous
		if gapFilter != "" {
			if gapFilter == "AMBIGUOUS" {
				isGap = st == models.OwnerMatchStatusAmbiguous
			} else {
				isGap = pf.OwnerGapReason == gapFilter
			}
		}

		ra, ok := repoAggs[repo.ID]
		if !ok {
			subCode := "UNBOUND_SUBSYSTEM"
			subName := "未绑定子系统"
			if effSubID != nil {
				if el, exists := snap.ElementsByID[*effSubID]; exists {
					subCode = el.Identifier
					subName = el.DisplayName()
				}
			}
			ra = &repoAgg{
				dto: ProtoOwnershipGapRepoDTO{
					GitRepoID:          repo.ID,
					PlatformRepoID:     repo.PlatformRepoID,
					RepoName:           repo.Name,
					SubsystemElementID: effSubID,
					SubsystemCode:      subCode,
					SubsystemName:      subName,
					StatusCounts:       newEmptyOwnershipStatusCounts(),
				},
				gapReasons: make(map[string]int),
			}
			repoAggs[repo.ID] = ra
		}
		ra.dto.TotalFiles++
		ra.dto.StatusCounts[st]++
		if st == models.OwnerMatchStatusMatchedExact || st == models.OwnerMatchStatusMatchedRepoRoot {
			ra.dto.MatchedExactFiles++
		}
		if isGap {
			ra.dto.GapFileCount++
			resp.Summary.TotalGapFiles++
			rKey := pf.OwnerGapReason
			if rKey == "" && st == models.OwnerMatchStatusAmbiguous {
				rKey = "AMBIGUOUS"
			}
			if rKey != "" {
				ra.gapReasons[rKey]++
			}
			if len(ra.dto.SampleFiles) < 20 {
				ra.dto.SampleFiles = append(ra.dto.SampleFiles, ProtoOwnershipGapFileDTO{
					ProtoFileID:      pf.ID,
					FilePath:         pf.FilePath,
					RepoFilePath:     pf.RepoFilePath,
					OwnerMatchStatus: st,
					OwnerGapReason:   pf.OwnerGapReason,
					Candidates:       cands,
				})
			}
		}
	}

	nonExemptDenom := resp.Summary.TotalFiles - resp.Summary.ExemptSharedBaseFiles - resp.Summary.ExternalCopyFiles
	if nonExemptDenom > 0 {
		resp.Summary.ModuleCoverageRatio = float64(resp.Summary.MatchedExactFiles+resp.Summary.MatchedRepoRootFiles) / float64(nonExemptDenom)
		resp.Summary.EffectiveCoverageRatio = float64(resp.Summary.MatchedExactFiles+resp.Summary.MatchedRepoRootFiles+resp.Summary.SubsystemFallbackFiles) / float64(nonExemptDenom)
	}

	subBuckets := make(map[string]*ProtoOwnershipGapSubsystemDTO)
	for _, ra := range repoAggs {
		if gapFilter != "" && ra.dto.GapFileCount == 0 {
			continue
		}
		// 确定仓库主导缺口原因（同票时优先输出需回流 code-bench 补数的 NO_REPO_MODULE / NO_SUBDIR）
		bestReason := ""
		bestCnt := 0
		for reason, cnt := range ra.gapReasons {
			if cnt > bestCnt || (cnt == bestCnt && (bestReason == "AMBIGUOUS" || (reason != "AMBIGUOUS" && reason < bestReason))) {
				bestReason = reason
				bestCnt = cnt
			}
		}
		ra.dto.PrimaryGapReason = bestReason

		subKey := "0"
		if ra.dto.SubsystemElementID != nil {
			subKey = fmt.Sprintf("%d", *ra.dto.SubsystemElementID)
		}
		sb, ok := subBuckets[subKey]
		if !ok {
			sb = &ProtoOwnershipGapSubsystemDTO{
				SubsystemElementID: ra.dto.SubsystemElementID,
				SubsystemCode:      ra.dto.SubsystemCode,
				SubsystemName:      ra.dto.SubsystemName,
				Repos:              make([]ProtoOwnershipGapRepoDTO, 0),
			}
			subBuckets[subKey] = sb
		}
		sb.TotalFiles += ra.dto.TotalFiles
		sb.MatchedExactFiles += ra.dto.MatchedExactFiles
		sb.GapFileCount += ra.dto.GapFileCount
		sb.Repos = append(sb.Repos, ra.dto)
	}

	for _, sb := range subBuckets {
		if sb.TotalFiles > 0 {
			sb.CoverageRatio = float64(sb.MatchedExactFiles) / float64(sb.TotalFiles)
		}
		sort.Slice(sb.Repos, func(i, j int) bool {
			if sb.Repos[i].GapFileCount != sb.Repos[j].GapFileCount {
				return sb.Repos[i].GapFileCount > sb.Repos[j].GapFileCount
			}
			return sb.Repos[i].RepoName < sb.Repos[j].RepoName
		})
		resp.Subsystems = append(resp.Subsystems, *sb)
	}
	sort.Slice(resp.Subsystems, func(i, j int) bool {
		if resp.Subsystems[i].GapFileCount != resp.Subsystems[j].GapFileCount {
			return resp.Subsystems[i].GapFileCount > resp.Subsystems[j].GapFileCount
		}
		return resp.Subsystems[i].SubsystemCode < resp.Subsystems[j].SubsystemCode
	})

	return resp, nil
}

// FormatProtoOwnershipGapsCSV 将归属缺口按「子系统 → 仓库」序列化为 CSV 工单附件供 code-bench 补数。
func FormatProtoOwnershipGapsCSV(resp *ProtoOwnershipGapsResponseDTO) ([]byte, error) {
	var buf bytes.Buffer
	// 写入 UTF-8 BOM 方便 Excel 直接打开中文不乱码
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(&buf)
	if err := w.Write([]string{
		"subsystem_code", "subsystem_name", "platform_repo_id", "repo_name",
		"primary_gap_reason", "total_files", "matched_exact_files", "gap_file_count", "sample_paths",
	}); err != nil {
		return nil, err
	}
	if resp != nil {
		for _, sub := range resp.Subsystems {
			for _, repo := range sub.Repos {
				samples := make([]string, 0, len(repo.SampleFiles))
				for _, sf := range repo.SampleFiles {
					p := sf.RepoFilePath
					if p == "" {
						p = sf.FilePath
					}
					samples = append(samples, p)
					if len(samples) >= 5 {
						break
					}
				}
				if err := w.Write([]string{
					sub.SubsystemCode,
					sub.SubsystemName,
					fmt.Sprintf("%d", repo.PlatformRepoID),
					repo.RepoName,
					repo.PrimaryGapReason,
					fmt.Sprintf("%d", repo.TotalFiles),
					fmt.Sprintf("%d", repo.MatchedExactFiles),
					fmt.Sprintf("%d", repo.GapFileCount),
					strings.Join(samples, "; "),
				}); err != nil {
					return nil, err
				}
			}
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ListDuplicateSupplies 查询当前产品下未豁免且未人工裁决的跨仓重复供给路径清单 (ADR-38 D9 / SQL-3)。
func ListDuplicateSupplies(ctx context.Context, db *gorm.DB, q DuplicateSupplyQuery) (*DuplicateSuppliesResponseDTO, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	snap, err := LoadProductArchSnapshot(db.WithContext(ctx), q.ProductID)
	if err != nil {
		return nil, err
	}
	cfg := LoadProductOwnershipConfig(ctx, db, q.ProductID)

	var repos []models.GitRepo
	repoQ := db.WithContext(ctx).Where("sync_enabled = true")
	if q.ProductID > 0 {
		repoQ = repoQ.Where("product_id = ?", q.ProductID)
	}
	if err := repoQ.Order("id ASC").Find(&repos).Error; err != nil {
		return nil, err
	}

	resp := &DuplicateSuppliesResponseDTO{
		ProductID: q.ProductID,
		Items:     make([]DuplicateSupplyItemDTO, 0),
	}
	if len(repos) == 0 {
		return resp, nil
	}

	repoByID := make(map[uint64]models.GitRepo, len(repos))
	repoIDs := make([]uint64, 0, len(repos))
	for _, r := range repos {
		repoByID[r.ID] = r
		repoIDs = append(repoIDs, r.ID)
	}

	var owners []models.ProtoImportOwner
	if err := db.WithContext(ctx).
		Where("product_id = ? AND source = ?", q.ProductID, models.ImportOwnerSourceManual).
		Find(&owners).Error; err != nil {
		return nil, err
	}
	manualPaths := make(map[string]bool, len(owners))
	for _, o := range owners {
		if lp := posixCleanRelPath(o.LogicalPath); lp != "" {
			manualPaths[lp] = true
		}
	}

	var pfiles []models.ProtoFile
	if err := db.WithContext(ctx).
		Where("is_deleted = false AND git_repo_id IN ?", repoIDs).
		Order("id ASC").
		Find(&pfiles).Error; err != nil {
		return nil, err
	}

	groups := make(map[string][]models.ProtoFile)
	for _, pf := range pfiles {
		if pf.OwnerMatchStatus == models.OwnerMatchStatusExemptSharedBase {
			continue
		}
		repoRel := posixCleanRelPath(firstNonEmptyString(pf.RepoFilePath, pf.CleanRelPath, pf.FilePath))
		lp := posixCleanRelPath(firstNonEmptyString(pf.CleanRelPath, pf.FilePath))
		if lp == "" {
			continue
		}
		if matchesAnyGlob(cfg.ExemptGlobs, repoRel, lp) {
			continue
		}
		groups[lp] = append(groups[lp], pf)
	}

	paths := make([]string, 0, len(groups))
	for lp := range groups {
		paths = append(paths, lp)
	}
	sort.Strings(paths)

	for _, lp := range paths {
		grp := groups[lp]
		distinctRepos := make(map[uint64]bool)
		distinctSHAs := make(map[string]bool)
		for _, pf := range grp {
			distinctRepos[pf.GitRepoID] = true
			if pf.ContentSHA256 != "" {
				distinctSHAs[pf.ContentSHA256] = true
			}
		}
		if len(distinctRepos) <= 1 {
			continue
		}
		hasManual := manualPaths[lp]
		if hasManual && !q.IncludeResolved {
			continue
		}
		identical := len(distinctSHAs) <= 1
		if q.ContentIdentical != nil && identical != *q.ContentIdentical {
			continue
		}

		// 计算各候选的符号集合与差异
		symSets := make([]map[string]bool, len(grp))
		commonSyms := make(map[string]int)
		for i, pf := range grp {
			var syms []string
			if len(pf.SymbolsJSON) > 0 {
				_ = json.Unmarshal(pf.SymbolsJSON, &syms)
			}
			set := make(map[string]bool, len(syms))
			for _, s := range syms {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					set[trimmed] = true
				}
			}
			symSets[i] = set
			for s := range set {
				commonSyms[s]++
			}
		}

		symbolDiff := make(map[string][]string)
		cands := make([]DuplicateSupplyCandidateDTO, 0, len(grp))
		for i, pf := range grp {
			repo := repoByID[pf.GitRepoID]
			var uniq []string
			for s := range symSets[i] {
				if commonSyms[s] < len(grp) {
					uniq = append(uniq, s)
				}
			}
			sort.Strings(uniq)
			if len(uniq) > 0 {
				symbolDiff[repo.Name] = uniq
			}
			subName := ""
			if repo.SubsystemElementID != nil {
				if subEl, ok := snap.ElementsByID[*repo.SubsystemElementID]; ok {
					subName = subEl.DisplayName()
				}
			}
			cands = append(cands, DuplicateSupplyCandidateDTO{
				ProtoFileID:    pf.ID,
				GitRepoID:      repo.ID,
				PlatformRepoID: repo.PlatformRepoID,
				RepoName:       repo.Name,
				BundleID:       pf.BundleID,
				SubsystemID:    repo.SubsystemElementID,
				SubsystemName:  subName,
				RepoFilePath:   pf.RepoFilePath,
				CleanRelPath:   pf.CleanRelPath,
				ContentSHA256:  pf.ContentSHA256,
				IsWinner:       !pf.IsExternalCopy,
				UniqueSymbols:  uniq,
			})
		}

		recAction := "REMEDIATE"
		if identical {
			recAction = "EXEMPT_OR_REMEDIATE"
		}
		item := DuplicateSupplyItemDTO{
			LogicalPath:       lp,
			RepoCount:         len(distinctRepos),
			FileCopies:        len(grp),
			ContentIdentical:  identical,
			HasManualOwner:    hasManual,
			RecommendedAction: recAction,
			Candidates:        cands,
		}
		if len(symbolDiff) > 0 {
			item.SymbolDiff = symbolDiff
		}
		resp.Items = append(resp.Items, item)
	}

	sort.Slice(resp.Items, func(i, j int) bool {
		if resp.Items[i].ContentIdentical != resp.Items[j].ContentIdentical {
			return !resp.Items[i].ContentIdentical // 分叉冲突优先展示
		}
		if resp.Items[i].RepoCount != resp.Items[j].RepoCount {
			return resp.Items[i].RepoCount > resp.Items[j].RepoCount
		}
		return resp.Items[i].LogicalPath < resp.Items[j].LogicalPath
	})
	resp.Total = len(resp.Items)
	return resp, nil
}

// ownershipFingerprintCache 供 ArchElementSyncReconciler 增量检测 (repo_id, subdirectory) 与 GitRepo.SubsystemElementID 变更。
type ownershipFingerprintCache struct {
	mu   sync.Mutex
	byID map[uint]string
}

var globalOwnershipFPCache = &ownershipFingerprintCache{
	byID: make(map[uint]string),
}

func computeOwnershipTriggerFingerprint(ctx context.Context, db *gorm.DB, productID uint) (string, bool, error) {
	var modRows []models.PlatformArchElement
	if productID > 0 {
		loaded, err := models.LoadProductArchElements(db.WithContext(ctx), productID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return "", false, err
		}
		for _, el := range loaded {
			if el.Type == models.ArchElemTypeModule {
				modRows = append(modRows, el)
			}
		}
	} else {
		if err := db.WithContext(ctx).
			Select("id, repo_id, subdirectory").
			Where("type = ?", models.ArchElemTypeModule).
			Order("id ASC").
			Find(&modRows).Error; err != nil {
			return "", false, err
		}
	}

	var repos []models.GitRepo
	rq := db.WithContext(ctx).Select("id, product_id, subsystem_element_id").Order("id ASC")
	if productID > 0 {
		rq = rq.Where("product_id = ?", productID)
	}
	if err := rq.Find(&repos).Error; err != nil {
		return "", false, err
	}

	var pendingCount int64
	pq := db.WithContext(ctx).
		Table("contract_proto_files AS pf").
		Joins("JOIN contract_git_repos AS r ON r.id = pf.git_repo_id").
		Where("pf.is_deleted = false AND pf.owner_match_status = ?", models.OwnerMatchStatusPending)
	if productID > 0 {
		pq = pq.Where("r.product_id = ?", productID)
	}
	_ = pq.Count(&pendingCount).Error

	var b strings.Builder
	for _, m := range modRows {
		rid := uint(0)
		if m.RepoID != nil {
			rid = *m.RepoID
		}
		fmt.Fprintf(&b, "m:%d:%d:%s|", m.ID, rid, posixCleanRelPath(m.Subdirectory))
	}
	for _, r := range repos {
		sid := uint(0)
		if r.SubsystemElementID != nil {
			sid = *r.SubsystemElementID
		}
		fmt.Fprintf(&b, "r:%d:%d|", r.ID, sid)
	}
	return b.String(), pendingCount > 0, nil
}

// IsRepoRootModule 统一路径清理后判断是否可作为整仓回退。
func IsRepoRootModule(m models.PlatformArchElement) bool {
	return posixCleanRelPath(m.Subdirectory) == ""
}

// MatchRepoModulePaths 按 ADR-38 段边界取最长匹配，保留同长度候选供调用方消歧。
func MatchRepoModulePaths(repoRelPath string, candidates []models.PlatformArchElement) []models.PlatformArchElement {
	repoRelPath = posixCleanRelPath(repoRelPath)
	bestLen := 0
	var bestMods []models.PlatformArchElement
	for _, mod := range candidates {
		subDir := posixCleanRelPath(mod.Subdirectory)
		if subDir == "" {
			continue
		}
		if repoRelPath == subDir || strings.HasPrefix(repoRelPath, subDir+"/") {
			if len(subDir) > bestLen {
				bestLen = len(subDir)
				bestMods = []models.PlatformArchElement{mod}
			} else if len(subDir) == bestLen {
				bestMods = append(bestMods, mod)
			}
		}
	}

	return bestMods
}
