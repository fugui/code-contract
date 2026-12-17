package gitclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path"
	"sort"
	"strings"
	"time"

	"code-contract/config"
	"code-contract/internal/server/topology"
	"code-contract/models"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// PoolFileInput 为 Stage C+ 全池协调的内存输入文件单元。
type PoolFileInput struct {
	ProtoFileID         uint64
	GitRepoID           uint64
	RepoName            string
	SubsystemSlug       string
	BundleID            uint64
	Category            string // BASE_LIB | BUSINESS | GATEWAY
	RepoFilePath        string
	CleanRelPath        string
	OriginalFilePath    string
	LogicalPath         string
	HasExplicitMapping  bool
	Content             string
	StageBContent       string
	RawContent          string
	ContentSHA256       string
	RawBlobSHA          string
	PackageName         string
	Imports             []string
	Symbols             []ParsedProtoSymbol
	LineMap             map[int]int
	IsUServiceSource    bool
	IsHarvestedBase     bool
	PipelineStatus      string
	QuarantineStage     string
	StatusReason        string
	ManualOwnerBundleID uint64
}

// PoolFileState 为 Stage C+ 处理过程中的可变文件状态（最终写回 DB 与 workspace/）。
type PoolFileState struct {
	PoolFileInput
	PhysDirKey          string
	AliasOf             string
	IsExternalCopy      bool
	InServiceClosure    bool
	ForcedVariantWinner bool
	WasR8Quarantined    bool
	PrevStatusReason    string
	AutoFixCount        int
	Diagnostics         []NormalizeDiagnostic
}

// PoolReconcileOptions 控制 Stage C+ 全池协调运行参数。
type PoolReconcileOptions struct {
	ProductID                   uint
	ClosureOnly                 bool
	EnableR7AutoFix             bool
	MaxR7Rounds                 int
	EnableR8Quarantine          bool
	MaxR8Rounds                 int
	EnableUniqueBasenameRewrite *bool
	PerClosureCompile           *bool
	EnableUnusedImportStrip     *bool
	StripPGSegment              bool
	GovernanceConfig            *GovernanceConfigDoc
	ManualOwners                map[string]uint64
	BaseIndex                   *SharedBaseMemoryIndex
	PassiveHarvester            *PassiveRepoHarvester
	CodesDir                    string
	ProtosDir                   string
	TriggeredBy                 string
	AlreadyLocked               bool
	ProgressFn                  func(PoolReconcileProgressEvent)
}

func (o PoolReconcileOptions) effectivePerClosureCompile() bool {
	if o.PerClosureCompile != nil {
		return *o.PerClosureCompile
	}
	if o.GovernanceConfig != nil && o.GovernanceConfig.Global.PoolReconcile != nil {
		return o.GovernanceConfig.Global.PoolReconcile.EffectivePerClosureCompile()
	}
	return true
}

func (o PoolReconcileOptions) effectiveEnableUnusedImportStrip() bool {
	if o.EnableUnusedImportStrip != nil {
		return *o.EnableUnusedImportStrip
	}
	if o.GovernanceConfig != nil && o.GovernanceConfig.Global.PoolReconcile != nil {
		return o.GovernanceConfig.Global.PoolReconcile.EffectiveEnableUnusedImportStrip()
	}
	return true
}

// PoolReconcileProgressEvent 为 SSE 推送的 proto_pool_reconcile.progress 事件载荷。
type PoolReconcileProgressEvent struct {
	RunID         uint64 `json:"run_id"`
	Stage         string `json:"stage"`
	Status        string `json:"status"`
	Message       string `json:"message"`
	ServiceCount  int    `json:"service_count"`
	ClosureCount  int    `json:"closure_count"`
	AutoFixCount  int    `json:"auto_fix_count"`
	ConflictCount int    `json:"conflict_count"`
	Quarantined   int    `json:"quarantined_count"`
}

// PoolConflictCandidate 描述全池同一逻辑路径下单个竞争候选文件的哈希与独有符号。
type PoolConflictCandidate struct {
	ProtoFileID   uint64   `json:"proto_file_id"`
	GitRepoID     uint64   `json:"git_repo_id"`
	RepoName      string   `json:"repo_name"`
	BundleID      uint64   `json:"bundle_id"`
	SubsystemSlug string   `json:"subsystem_slug"`
	RepoFilePath  string   `json:"repo_file_path"`
	CleanRelPath  string   `json:"clean_rel_path"`
	ContentSHA256 string   `json:"content_sha256"`
	UniqueSymbols []string `json:"unique_symbols,omitempty"`
	IsWinner      bool     `json:"is_winner"`
}

// PoolConflictEntry 描述全池 R3 消歧后的冲突组及内容/符号差异报告。
type PoolConflictEntry struct {
	LogicalPath      string                  `json:"logical_path"`
	Reason           string                  `json:"reason"`
	WinnerRepoName   string                  `json:"winner_repo_name"`
	WinnerGitRepoID  uint64                  `json:"winner_git_repo_id,omitempty"`
	WinnerBundleID   uint64                  `json:"winner_bundle_id,omitempty"`
	WinnerFileID     uint64                  `json:"winner_file_id"`
	HasManualOwner   bool                    `json:"has_manual_owner,omitempty"`
	ContentIdentical bool                    `json:"content_identical"`
	SymbolDiff       map[string][]string     `json:"symbol_diff,omitempty"`
	Candidates       []PoolConflictCandidate `json:"candidates"`
}

// PoolHarvestedEntry 描述 R4 收割入池的共享基座文件条目。
type PoolHarvestedEntry struct {
	LogicalPath    string `json:"logical_path"`
	SourceAbsPath  string `json:"source_abs_path"`
	SourcePriority int    `json:"source_priority"`
	TriggeredBy    string `json:"triggered_by"` // CHANNEL_A | IMPORT | SYMBOL
}

// PoolAutoFixEntry 描述 R7 编译自愈回路产生的单条源码修正记录。
type PoolAutoFixEntry struct {
	FilePath  string `json:"file_path"`
	RepoName  string `json:"repo_name"`
	FixKind   string `json:"fix_kind"` // fix(a) | fix(b) | fix(c) | variant_swap
	OldImport string `json:"old_import,omitempty"`
	NewImport string `json:"new_import"`
	Symbol    string `json:"symbol,omitempty"`
	Round     int    `json:"round"`
	RepoID    uint64 `json:"repo_id,omitempty"`
	BundleID  uint64 `json:"bundle_id,omitempty"`
}

// PoolQuarantinedEntry 描述 R8 根因优先固损隔离的文件条目。
type PoolQuarantinedEntry struct {
	ProtoFileID  uint64 `json:"proto_file_id,omitempty"`
	LogicalPath  string `json:"logical_path"`
	RepoName     string `json:"repo_name"`
	RepoFilePath string `json:"repo_file_path"`
	Reason       string `json:"reason"`
	ReasonZH     string `json:"reason_zh,omitempty"`
	ErrorCount   int    `json:"error_count"`
	IsRootCause  bool   `json:"is_root_cause"`
}

// PoolRevivedEntry 描述从历史 R8 隔离状态恢复为 NORMALIZED 的文件条目。
type PoolRevivedEntry struct {
	LogicalPath    string `json:"logical_path"`
	RepoName       string `json:"repo_name"`
	RepoFilePath   string `json:"repo_file_path"`
	PreviousReason string `json:"previous_reason,omitempty"`
}

// PoolAliasEntry 描述 R3.5 内容别名层自动合并的等价文件组与重写统计。
type PoolAliasEntry struct {
	CanonicalPath    string   `json:"canonical_path"`
	CanonicalRepo    string   `json:"canonical_repo"`
	AliasPaths       []string `json:"alias_paths"`
	AliasMemberCount int      `json:"alias_member_count"`
	MatchTier        string   `json:"match_tier"` // EXACT_CONTENT | BODY_AND_IMPORTS
	RewrittenCount   int      `json:"rewritten_count"`
}

// PoolReconcileStats 汇总 Stage C+ 全池协调的核心指标。
type PoolReconcileStats struct {
	TotalFiles               int  `json:"total_files"`
	ServiceCount             int  `json:"service_count"`
	ClosureFileCount         int  `json:"closure_file_count"`
	HarvestedBaseCount       int  `json:"harvested_base_count"`
	LogicalPathCount         int  `json:"logical_path_count"`
	ConflictCount            int  `json:"conflict_count"`
	AutoFixCount             int  `json:"auto_fix_count"`
	QuarantinedCount         int  `json:"quarantined_count"`
	R8QuarantinedCount       int  `json:"r8_quarantined_count"`
	StageBQuarantinedCount   int  `json:"stage_b_quarantined_count"`
	RevivedCount             int  `json:"revived_count"`
	BareImportExpandedCount  int  `json:"bare_import_expanded_count"`
	PostStripCollisionCount  int  `json:"post_strip_collision_count"`
	ContentAliasCount        int  `json:"content_alias_count,omitempty"`
	ContentAliasRewriteCount int  `json:"content_alias_rewrite_count,omitempty"`
	R7Rounds                 int  `json:"r7_rounds"`
	R8Rounds                 int  `json:"r8_rounds"`
	CompileErrorCount        int  `json:"compile_error_count"`
	R8BudgetExhausted        bool `json:"r8_budget_exhausted,omitempty"`
}

// PoolReconcileReport 为持久化至 DB 及写入 workspace/.clean-report.json 的全池结构化报告。
type PoolReconcileReport struct {
	LogicalMap          map[string]string      `json:"logical_map"`
	Conflicts           []PoolConflictEntry    `json:"conflicts"`
	Aliases             []PoolAliasEntry       `json:"aliases,omitempty"`
	AutoFixes           []PoolAutoFixEntry     `json:"auto_fixes"`
	Quarantined         []PoolQuarantinedEntry `json:"quarantined"`
	Revived             []PoolRevivedEntry     `json:"revived,omitempty"`
	Harvested           []PoolHarvestedEntry   `json:"harvested"`
	PostStripCollisions []PoolStripCollision   `json:"post_strip_collisions,omitempty"`
	Stats               PoolReconcileStats     `json:"stats"`
}

// PoolReconcileOutput 为内存态全池协调完整输出。
type PoolReconcileOutput struct {
	ProductID uint
	Files     []*PoolFileState
	Report    PoolReconcileReport
}

// poolR7R8Hook 允许 M42 注入纯 Go protocompile R7/R8 执行器（M41 阶段为 nil）。
var poolR7R8Hook func(ctx context.Context, states *[]*PoolFileState, report *PoolReconcileReport, opts PoolReconcileOptions) error

// ReconcilePoolInMemory 执行 ADR-28 Stage C+ 全池协调：
// R2 统一坐标系投票 & 裸文件名展开 -> 全池剥离碰撞检测 -> R1/R3/R4 协同迭代闭包与消歧 -> (可选 M42) R7/R8。
func ReconcilePoolInMemory(ctx context.Context, inputs []PoolFileInput, opts PoolReconcileOptions) (*PoolReconcileOutput, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	stripPG := opts.StripPGSegment
	if opts.GovernanceConfig != nil {
		stripPG = opts.GovernanceConfig.Global.EffectiveStripPGSegment()
	}

	// 1. 确定性排序输入并构建状态集
	sortedInputs := append([]PoolFileInput(nil), inputs...)
	sort.Slice(sortedInputs, func(i, j int) bool {
		if sortedInputs[i].GitRepoID != sortedInputs[j].GitRepoID {
			return sortedInputs[i].GitRepoID < sortedInputs[j].GitRepoID
		}
		if sortedInputs[i].RepoName != sortedInputs[j].RepoName {
			return sortedInputs[i].RepoName < sortedInputs[j].RepoName
		}
		if sortedInputs[i].RepoFilePath != sortedInputs[j].RepoFilePath {
			return sortedInputs[i].RepoFilePath < sortedInputs[j].RepoFilePath
		}
		return sortedInputs[i].ProtoFileID < sortedInputs[j].ProtoFileID
	})

	states := make([]*PoolFileState, 0, len(sortedInputs))
	repoFileCounts := make(map[uint64]int)
	for _, in := range sortedInputs {
		if in.PipelineStatus == "" {
			in.PipelineStatus = models.ProtoPipelineNormalized
		}
		if in.ContentSHA256 == "" && in.Content != "" {
			sum := sha256.Sum256([]byte(in.Content))
			in.ContentSHA256 = hex.EncodeToString(sum[:])
		}
		// 统一坐标系归一化文件内非 WKT 非裸 import
		normImps := make([]string, 0, len(in.Imports))
		for _, imp := range in.Imports {
			trimmed := strings.TrimSpace(imp)
			if trimmed == "" {
				continue
			}
			if !strings.Contains(trimmed, "/") || IsWellKnownProtoImport(trimmed) {
				normImps = append(normImps, trimmed)
			} else {
				normImps = append(normImps, NormalizeLogicalPath(trimmed, stripPG))
			}
		}
		in.Imports = normImps

		rawDir := path.Dir(strings.TrimLeft(strings.ReplaceAll(in.RepoFilePath, "\\", "/"), "/"))
		physKey := fmt.Sprintf("%d::%s", in.GitRepoID, rawDir)
		if in.OriginalFilePath == "" {
			in.OriginalFilePath = in.LogicalPath
		}
		st := &PoolFileState{
			PoolFileInput: in,
			PhysDirKey:    physKey,
		}
		states = append(states, st)
		repoFileCounts[in.GitRepoID]++
	}

	// 2. R2 全池投票逻辑路径推导（在统一去 /pg 坐标系运算）
	byBasename := make(map[string][]*PoolFileState)
	for _, st := range states {
		if st.PipelineStatus == models.ProtoPipelineQuarantined {
			continue
		}
		base := path.Base(st.RepoFilePath)
		byBasename[base] = append(byBasename[base], st)
	}

	// dirVotes[physDirKey][candidatePrefix] = count
	dirVotes := make(map[string]map[string]int)
	for _, st := range states {
		if st.PipelineStatus == models.ProtoPipelineQuarantined {
			continue
		}
		for _, imp := range st.Imports {
			if IsWellKnownProtoImport(imp) || !strings.Contains(imp, "/") {
				continue
			}
			normImp := NormalizeLogicalPath(imp, stripPG)
			base := path.Base(normImp)
			cands := byBasename[base]
			// 仅当 basename 在全池仅命中唯一物理目录时投票
			physSet := make(map[string]struct{})
			var targetDirKey string
			for _, c := range cands {
				physSet[c.PhysDirKey] = struct{}{}
				targetDirKey = c.PhysDirKey
			}
			if len(physSet) == 1 && targetDirKey != "" {
				impDir := path.Dir(normImp)
				if impDir == "." {
					impDir = ""
				}
				if dirVotes[targetDirKey] == nil {
					dirVotes[targetDirKey] = make(map[string]int)
				}
				dirVotes[targetDirKey][impDir]++
			}
		}
	}

	// 计算每个物理目录的权威逻辑前缀：
	// 显式 strip_prefixes/path_rewrites > 最高票 (平票字典序首项) > 归一化启发式 <subsys_lower>/<comp_lower>
	physDirLogicalPrefix := make(map[string]string)
	physDirVoteTotal := make(map[string]int)
	for _, st := range states {
		if _, done := physDirLogicalPrefix[st.PhysDirKey]; done {
			continue
		}
		if st.HasExplicitMapping && st.CleanRelPath != "" {
			d := path.Dir(NormalizeLogicalPath(st.CleanRelPath, stripPG))
			if d == "." {
				d = ""
			}
			physDirLogicalPrefix[st.PhysDirKey] = d
			continue
		}
		votes := dirVotes[st.PhysDirKey]
		if len(votes) > 0 {
			bestPfx := ""
			bestCnt := -1
			pfxKeys := make([]string, 0, len(votes))
			total := 0
			for p, cnt := range votes {
				pfxKeys = append(pfxKeys, p)
				total += cnt
			}
			sort.Strings(pfxKeys) // 平票时按字典序确定性取首项
			for _, p := range pfxKeys {
				cnt := votes[p]
				if cnt > bestCnt {
					bestCnt = cnt
					bestPfx = p
				}
			}
			physDirLogicalPrefix[st.PhysDirKey] = bestPfx
			physDirVoteTotal[st.PhysDirKey] = total
			continue
		}
		// 启发式兜底：<subsys_lower>/<comp_lower>（或已含子系统前缀的归一化目录）
		physDirLogicalPrefix[st.PhysDirKey] = deriveNormalizedHeuristicDir(st.SubsystemSlug, st.RepoFilePath, st.LogicalPath, stripPG)
	}

	// 应用推导后的 LogicalPath 到全池文件（跳过不可复活的已隔离文件，避免污染其既有路径）
	canReevaluateR8 := poolR7R8Hook != nil && (opts.EnableR7AutoFix || opts.EnableR8Quarantine)
	for _, st := range states {
		if st.PipelineStatus == models.ProtoPipelineQuarantined && (!canReevaluateR8 || !isRevivableR8Quarantine(st)) {
			if st.LogicalPath == "" {
				st.LogicalPath = fallbackNonEmptyPath(st.OriginalFilePath, st.CleanRelPath, NormalizeLogicalPath(st.RepoFilePath, stripPG), st.RepoFilePath)
			}
			continue
		}
		if st.IsHarvestedBase && st.LogicalPath != "" {
			st.LogicalPath = NormalizeLogicalPath(st.LogicalPath, stripPG)
			continue
		}
		pfx := physDirLogicalPrefix[st.PhysDirKey]
		base := path.Base(st.RepoFilePath)
		if pfx == "" || pfx == "." {
			st.LogicalPath = NormalizeLogicalPath(base, stripPG)
		} else {
			st.LogicalPath = NormalizeLogicalPath(path.Join(pfx, base), stripPG)
		}
		if opts.ManualOwners != nil {
			st.ManualOwnerBundleID = opts.ManualOwners[st.LogicalPath]
		}
	}

	// 2.5 R8 历史隔离文件不动点依赖预筛复活（严禁复活 Stage A/B 静态隔离文件）
	if canReevaluateR8 {
		var revivableR8 []*PoolFileState
		eligible := make(map[*PoolFileState]bool, len(states))
		for _, st := range states {
			if st.PipelineStatus != models.ProtoPipelineQuarantined {
				eligible[st] = true
			} else if isRevivableR8Quarantine(st) {
				revivableR8 = append(revivableR8, st)
				eligible[st] = true
			}
		}
		if len(revivableR8) > 0 {
			effectiveImpsByState := make(map[*PoolFileState][]string, len(revivableR8))
			for _, st := range revivableR8 {
				logicalDir := path.Dir(st.LogicalPath)
				if logicalDir == "." {
					logicalDir = ""
				}
				eff := make([]string, 0, len(st.Imports))
				for _, imp := range st.Imports {
					trimmed := strings.TrimSpace(imp)
					if trimmed == "" || IsWellKnownProtoImport(trimmed) {
						continue
					}
					if _, isBareWKT := ResolveWellKnownBareProtoImport(trimmed); isBareWKT {
						continue
					}
					var norm string
					if !strings.Contains(trimmed, "/") && logicalDir != "" {
						norm = path.Join(logicalDir, trimmed)
					} else {
						norm = NormalizeLogicalPath(trimmed, stripPG)
					}
					if norm != "" && norm != st.LogicalPath {
						eff = append(eff, norm)
					}
				}
				effectiveImpsByState[st] = eff
			}

			step25MissingByState := make(map[*PoolFileState]string)
			passiveCheckCache := make(map[string]bool)
			for {
				availByLP := make(map[string][]*PoolFileState, len(eligible))
				availByBase := make(map[string][]*PoolFileState, len(eligible))
				for _, st := range states {
					if !eligible[st] || st.LogicalPath == "" {
						continue
					}
					availByLP[st.LogicalPath] = append(availByLP[st.LogicalPath], st)
					availByBase[path.Base(st.LogicalPath)] = append(availByBase[path.Base(st.LogicalPath)], st)
				}

				changed := false
				for _, st := range revivableR8 {
					if !eligible[st] {
						continue
					}
					missingImp := ""
					for _, imp := range effectiveImpsByState[st] {
						if hasOtherEligibleCand(availByLP[imp], st) || hasOtherEligibleCand(availByBase[path.Base(imp)], st) {
							continue
						}
						if opts.BaseIndex != nil && baseIndexHasImport(opts.BaseIndex, imp) {
							continue
						}
						if opts.EnableR7AutoFix {
							if _, isGhostWKT := ResolveWellKnownBareProtoImport(path.Base(imp)); isGhostWKT {
								continue
							}
						}
						if opts.PassiveHarvester != nil {
							ok, cached := passiveCheckCache[imp]
							if !cached {
								ok = len(opts.PassiveHarvester.HarvestOnDemandByImport(ctx, imp, nil)) > 0
								passiveCheckCache[imp] = ok
							}
							if ok {
								continue
							}
						}
						missingImp = imp
						break
					}
					if missingImp != "" {
						eligible[st] = false
						st.PipelineStatus = models.ProtoPipelineQuarantined
						st.QuarantineStage = models.ProtoQuarantineStageReconcileR8
						step25MissingByState[st] = missingImp
						st.StatusReason = fmt.Sprintf("genuinely-missing (file does not exist in any repo): %s", missingImp)
						if st.OriginalFilePath != "" {
							st.LogicalPath = st.OriginalFilePath
						}
						changed = true
					}
				}
				if !changed {
					break
				}
			}

			if len(step25MissingByState) > 0 {
				qLookup := buildQuarantineLookup(states, stripPG)
				for st, missingImp := range step25MissingByState {
					if isCascade, rootDep, rootReason := traceMissingImportCause(missingImp, qLookup); isCascade {
						st.StatusReason = fmt.Sprintf("cascade-victim (dep: %s, root_reason: %s)", rootDep, rootReason)
					} else {
						st.StatusReason = fmt.Sprintf("genuinely-missing (file does not exist in any repo): %s", missingImp)
					}
				}
			}

			for _, st := range revivableR8 {
				if !eligible[st] {
					continue
				}
				st.WasR8Quarantined = true
				st.PrevStatusReason = st.StatusReason
				st.PipelineStatus = models.ProtoPipelineNormalized
				st.QuarantineStage = models.ProtoQuarantineStageNone
				st.StatusReason = ""
			}
		}
	}

	// 3. 存在性感知的裸文件名 import 展开（同目录存在 > 标准 WKT > 全池唯一 basename > 同目录兜底）
	existingLPForBare := make(map[string]bool, len(states))
	existingByBaseForBare := make(map[string][]string, len(states))
	baseSeenForBare := make(map[string]map[string]bool)
	for _, st := range states {
		if st.PipelineStatus == models.ProtoPipelineQuarantined || st.LogicalPath == "" {
			continue
		}
		existingLPForBare[st.LogicalPath] = true
		b := path.Base(st.LogicalPath)
		if baseSeenForBare[b] == nil {
			baseSeenForBare[b] = make(map[string]bool)
		}
		if !baseSeenForBare[b][st.LogicalPath] {
			baseSeenForBare[b][st.LogicalPath] = true
			existingByBaseForBare[b] = append(existingByBaseForBare[b], st.LogicalPath)
		}
	}
	for b := range existingByBaseForBare {
		sort.Strings(existingByBaseForBare[b])
	}

	bareExpandedCount := 0
	for _, st := range states {
		if st.PipelineStatus == models.ProtoPipelineQuarantined {
			continue
		}
		logicalDir := path.Dir(st.LogicalPath)
		if logicalDir == "." {
			logicalDir = ""
		}
		rewrote := false
		newImports := make([]string, 0, len(st.Imports))
		for _, imp := range st.Imports {
			if imp != "" && !strings.Contains(imp, "/") && !IsWellKnownProtoImport(imp) {
				expanded := ""
				if logicalDir != "" {
					sameDir := path.Join(logicalDir, imp)
					if existingLPForBare[sameDir] || (opts.BaseIndex != nil && len(opts.BaseIndex.ByNormPath[sameDir]) > 0) {
						expanded = sameDir
					}
				}
				if expanded == "" {
					if wkt, ok := ResolveWellKnownBareProtoImport(imp); ok {
						expanded = wkt
					}
				}
				if expanded == "" {
					if cands := existingByBaseForBare[imp]; len(cands) == 1 && cands[0] != st.LogicalPath {
						expanded = cands[0]
					} else if opts.BaseIndex != nil && len(cands) == 0 {
						var baseNorms []string
						seenBN := make(map[string]bool)
						for _, bi := range opts.BaseIndex.ByBasename[imp] {
							np := opts.BaseIndex.Candidates[bi].NormPath
							if np != "" && !seenBN[np] {
								seenBN[np] = true
								baseNorms = append(baseNorms, np)
							}
						}
						if len(baseNorms) == 1 && baseNorms[0] != st.LogicalPath {
							expanded = baseNorms[0]
						}
					}
				}
				if expanded == "" && logicalDir != "" {
					expanded = path.Join(logicalDir, imp)
				}
				if expanded != "" && expanded != imp {
					if newContent, changed := rewriteBareImportInSource(st.Content, imp, expanded); changed {
						st.Content = newContent
						rewrote = true
					}
					newImports = append(newImports, expanded)
					bareExpandedCount++
					continue
				}
			}
			newImports = append(newImports, imp)
		}
		if rewrote {
			st.Imports = newImports
			sum := sha256.Sum256([]byte(st.Content))
			st.ContentSHA256 = hex.EncodeToString(sum[:])
			gate := ParseProtoSyntaxOnly(st.LogicalPath, []byte(st.Content))
			if gate.Passed {
				st.Imports = normalizeImportList(gate.Imports, stripPG)
				st.Symbols = gate.Symbols
			}
		}
	}

	// 4. R4 通道 A：先将显式声明的共享基座（免疫 R0）并入全池
	harvestedEntries := make([]PoolHarvestedEntry, 0)
	existingPoolPaths := make(map[string]bool, len(states))
	for _, st := range states {
		existingPoolPaths[st.LogicalPath] = true
	}
	if opts.BaseIndex != nil {
		chanABases := opts.BaseIndex.CollectChannelABases(ctx, existingPoolPaths)
		for _, cand := range chanABases {
			if existingPoolPaths[cand.NormPath] {
				continue
			}
			existingPoolPaths[cand.NormPath] = true
			st := stateFromHarvestedCandidate(cand, stripPG)
			states = append(states, st)
			harvestedEntries = append(harvestedEntries, PoolHarvestedEntry{
				LogicalPath:    cand.NormPath,
				SourceAbsPath:  cand.AbsPath,
				SourcePriority: cand.Priority,
				TriggeredBy:    "CHANNEL_A",
			})
		}
	}

	// 5. 全池剥离碰撞检测（业务仓 + R4 基座）
	stripCandidates := make([]PoolPathCandidate, 0, len(states))
	for _, st := range states {
		if st.PipelineStatus == models.ProtoPipelineQuarantined {
			continue
		}
		prePath := NormalizeLogicalPath(st.RepoFilePath, false)
		if st.HasExplicitMapping && st.CleanRelPath != "" {
			prePath = NormalizeLogicalPath(st.CleanRelPath, false)
		}
		stripCandidates = append(stripCandidates, PoolPathCandidate{
			RepoID:        st.GitRepoID,
			RepoName:      st.RepoName,
			PreStripPath:  prePath,
			PostStripPath: st.LogicalPath,
		})
	}
	var stripCols []PoolStripCollision
	if stripPG {
		stripCols = CheckPoolStripPGCollisions(stripCandidates)
	}

	// 初始化协调报告，供 R3.5 内容别名层与 R1/R3/R4 闭包共用
	report := PoolReconcileReport{
		LogicalMap:          make(map[string]string, len(states)),
		Conflicts:           []PoolConflictEntry{},
		Aliases:             []PoolAliasEntry{},
		AutoFixes:           []PoolAutoFixEntry{},
		Quarantined:         []PoolQuarantinedEntry{},
		Harvested:           harvestedEntries,
		PostStripCollisions: stripCols,
	}

	// 5.5 通用自指清理 + 内容别名层 R3.5（同内容跨坐标自动合并 & 消费者源码 import 真实重写）
	reconcileContentAliases(states, &report, physDirVoteTotal, repoFileCounts, stripPG)

	// 6. R1 / R3 / R4 协同迭代闭包 BFS
	rebuildPoolLookups := func() (map[string][]*PoolFileState, map[string][]*PoolFileState) {
		byLP := make(map[string][]*PoolFileState, len(states))
		byBase := make(map[string][]*PoolFileState, len(states))
		for _, st := range states {
			if st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" {
				continue
			}
			byLP[st.LogicalPath] = append(byLP[st.LogicalPath], st)
			base := path.Base(st.LogicalPath)
			byBase[base] = append(byBase[base], st)
		}
		for lp := range byLP {
			cands := byLP[lp]
			sort.Slice(cands, func(i, j int) bool {
				if cands[i].GitRepoID != cands[j].GitRepoID {
					return cands[i].GitRepoID < cands[j].GitRepoID
				}
				return cands[i].RepoFilePath < cands[j].RepoFilePath
			})
		}
		for b := range byBase {
			cands := byBase[b]
			sort.Slice(cands, func(i, j int) bool {
				if cands[i].LogicalPath != cands[j].LogicalPath {
					return cands[i].LogicalPath < cands[j].LogicalPath
				}
				return cands[i].GitRepoID < cands[j].GitRepoID
			})
		}
		return byLP, byBase
	}

	byLogicalPath, byBaseAll := rebuildPoolLookups()
	alreadyHarvestedNorm := make(map[string]bool, len(states))
	for _, st := range states {
		if st.IsHarvestedBase {
			alreadyHarvestedNorm[st.LogicalPath] = true
		}
	}

	var queue []*PoolFileState
	inQueueOrSeen := make(map[*PoolFileState]bool)
	for _, st := range states {
		if st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" {
			continue
		}
		if st.IsUServiceSource {
			st.InServiceClosure = true
			queue = append(queue, st)
			inQueueOrSeen[st] = true
		}
	}
	sortPoolStates(queue)

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		sortedImps := append([]string(nil), cur.Imports...)
		sort.Strings(sortedImps)
		for _, imp := range sortedImps {
			if IsWellKnownProtoImport(imp) {
				continue
			}
			normImp := NormalizeLogicalPath(imp, stripPG)
			impDir := path.Dir(normImp)
			if impDir == "." {
				impDir = ""
			}

			cands := byLogicalPath[normImp]
			var chosen *PoolFileState
			switch len(cands) {
			case 1:
				chosen = cands[0]
			case 0:
				// 尝试 R4 通道 B 按需收割
				if opts.BaseIndex != nil {
					harvested := opts.BaseIndex.HarvestOnDemandByImport(normImp, alreadyHarvestedNorm)
					if len(harvested) > 0 {
						for _, h := range harvested {
							if _, exists := byLogicalPath[h.NormPath]; !exists {
								alreadyHarvestedNorm[h.NormPath] = true
								hst := stateFromHarvestedCandidate(h, stripPG)
								hst.InServiceClosure = true
								states = append(states, hst)
								report.Harvested = append(report.Harvested, PoolHarvestedEntry{
									LogicalPath:    h.NormPath,
									SourceAbsPath:  h.AbsPath,
									SourcePriority: h.Priority,
									TriggeredBy:    "IMPORT",
								})
								if !inQueueOrSeen[hst] {
									inQueueOrSeen[hst] = true
									queue = append(queue, hst)
								}
							}
						}
						byLogicalPath, byBaseAll = rebuildPoolLookups()
						if after := byLogicalPath[normImp]; len(after) > 0 {
							chosen = after[0]
						}
					}
				}
				// 否则按 basename 兜底匹配，多候选必须经过 R3 消歧择一，严禁全量拉入闭包
				if chosen == nil {
					baseCands := byBaseAll[path.Base(normImp)]
					if len(baseCands) == 1 {
						chosen = baseCands[0]
					} else if len(baseCands) > 1 {
						chosen = selectR3Winner(impDir, baseCands, cur, physDirVoteTotal, repoFileCounts)
					}
				}
			default:
				// 多候选精确命中：立即走 R3 多级确定性消歧择一
				chosen = selectR3Winner(impDir, cands, cur, physDirVoteTotal, repoFileCounts)
			}

			if chosen != nil {
				chosen.InServiceClosure = true
				if !inQueueOrSeen[chosen] {
					inQueueOrSeen[chosen] = true
					queue = append(queue, chosen)
					sortPoolStates(queue)
				}
			}
		}
	}

	// 如果 closure_only = false，则全部正常非别名文件视为编译目标
	if !opts.ClosureOnly {
		for _, st := range states {
			if st.PipelineStatus != models.ProtoPipelineQuarantined && st.AliasOf == "" {
				st.InServiceClosure = true
			}
		}
	}

	// 对全池所有同逻辑路径多候选组执行 R3 权威仲裁 + 标记 is_external_copy + 生成含哈希与 symbol_diff 冲突报告
	recomputeConflictsAndExternalCopies := func() {
		for _, st := range states {
			if st.AliasOf != "" {
				st.IsExternalCopy = true
				st.InServiceClosure = false
			}
		}
		byLP, _ := rebuildPoolLookups()
		lpKeys := make([]string, 0, len(byLP))
		for lp, grp := range byLP {
			if len(grp) > 1 {
				lpKeys = append(lpKeys, lp)
			} else if len(grp) == 1 {
				grp[0].IsExternalCopy = false
			}
		}
		sort.Strings(lpKeys)
		report.Conflicts = make([]PoolConflictEntry, 0, len(lpKeys))
		for _, lp := range lpKeys {
			grp := byLP[lp]
			impDir := path.Dir(lp)
			if impDir == "." {
				impDir = ""
			}
			winner := selectR3Winner(impDir, grp, nil, physDirVoteTotal, repoFileCounts)
			for _, c := range grp {
				c.IsExternalCopy = c != winner
			}
			report.Conflicts = append(report.Conflicts, buildPoolConflictEntry(lp, grp, winner))
		}
	}
	recomputeConflictsAndExternalCopies()

	enableUniqueBase := true
	if opts.EnableUniqueBasenameRewrite != nil {
		enableUniqueBase = *opts.EnableUniqueBasenameRewrite
	} else if opts.GovernanceConfig != nil && opts.GovernanceConfig.Global.PoolReconcile != nil && opts.GovernanceConfig.Global.PoolReconcile.EnableUniqueBasenameRewrite != nil {
		enableUniqueBase = *opts.GovernanceConfig.Global.PoolReconcile.EnableUniqueBasenameRewrite
	}

	// 6.2 全池显式治理配置 Import 重写（global.import_rewrites 优先于 R7 启发式猜测）
	reconcilePoolSafeImportCoordinates(states, &report, opts.GovernanceConfig, false, stripPG)

	// 6.5 编译前顶层符号碰撞预仲裁（防止跨路径无 package 影子副本或复活文件引爆全局符号冲突）
	if opts.EnableR8Quarantine {
		reconcileGlobalSymbolCollisions(states, &report, opts.ClosureOnly, stripPG, opts.effectivePerClosureCompile())
	}

	// 7. 预留 M42 R7/R8 编译自愈与根因隔离扩展钩子
	if poolR7R8Hook != nil && (opts.EnableR7AutoFix || opts.EnableR8Quarantine) {
		if err := poolR7R8Hook(ctx, &states, &report, opts); err != nil {
			return nil, err
		}
		recomputeConflictsAndExternalCopies()
		reconcileTwinQuarantineConsistency(states, &report)
	}

	// 7.2 全池（含闭包外）受治理唯一 Basename 坐标对齐（不抢占 R7 闭包内 fix(a)，补齐闭包外与后收割基座坐标）
	if enableUniqueBase || (opts.GovernanceConfig != nil && len(opts.GovernanceConfig.Global.ImportRewrites) > 0) {
		reconcilePoolSafeImportCoordinates(states, &report, opts.GovernanceConfig, enableUniqueBase, stripPG)
	}

	// 7.5 同 Bundle 内唯一路径收口（对齐 uk_contract_pfile_bundle_path，防止同 Bundle 多目录坍缩导致 23505）
	resolveIntraBundleLogicalPathCollisions(states, &report, physDirVoteTotal, repoFileCounts, stripPG)

	// 8. 汇总 LogicalMap 与 Stats
	recomputeReportSummaryStats(states, &report, bareExpandedCount)

	return &PoolReconcileOutput{
		ProductID: opts.ProductID,
		Files:     states,
		Report:    report,
	}, nil
}

func fallbackNonEmptyPath(candidates ...string) string {
	for _, c := range candidates {
		cleaned := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(c), "\\", "/"), "/")
		if cleaned != "" && cleaned != "." {
			return cleaned
		}
	}
	return ""
}

func truncateBundleFilePath(p string, maxLen int) string {
	if maxLen <= 0 || len(p) <= maxLen {
		return p
	}
	base := path.Base(p)
	if len(base)+4 < maxLen {
		prefixMax := maxLen - len(base) - 1
		if prefixMax > 0 {
			return strings.TrimRight(p[:prefixMax], "/") + "/" + base
		}
	}
	return p[:maxLen]
}

func pickUniqueBundleFallbackPath(st *PoolFileState, collidingLP string, used map[string]bool, stripPG bool) string {
	const maxFilePathLen = 512
	rawClean := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(st.RepoFilePath), "\\", "/"), "/")
	normRepo := ""
	if rawClean != "" {
		normRepo = NormalizeLogicalPath(rawClean, stripPG)
	}
	candidates := []string{
		st.OriginalFilePath,
		st.CleanRelPath,
		normRepo,
		rawClean,
	}
	for _, cand := range candidates {
		c := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(cand), "\\", "/"), "/")
		if c == "" || c == "." || c == collidingLP {
			continue
		}
		c = truncateBundleFilePath(c, maxFilePathLen)
		if !used[c] {
			return c
		}
	}

	dir := path.Dir(rawClean)
	if dir == "." || dir == "" {
		dir = path.Dir(collidingLP)
	}
	base := path.Base(rawClean)
	if base == "" || base == "." {
		base = path.Base(collidingLP)
	}
	idTag := st.ProtoFileID
	for seq := 0; ; seq++ {
		var suffix string
		if seq == 0 {
			suffix = fmt.Sprintf("__dup_%d_%s", idTag, base)
		} else {
			suffix = fmt.Sprintf("__dup_%d_%d_%s", idTag, seq, base)
		}
		cand := suffix
		if dir != "" && dir != "." {
			cand = path.Join(dir, suffix)
		}
		cand = truncateBundleFilePath(cand, maxFilePathLen)
		if !used[cand] {
			return cand
		}
	}
}

func selectIntraBundleWinner(
	lp string,
	grp []*PoolFileState,
	physDirVotes map[string]int,
	repoFileCounts map[uint64]int,
) *PoolFileState {
	impDir := path.Dir(lp)
	if impDir == "." {
		impDir = ""
	}
	var primary []*PoolFileState
	var normalized []*PoolFileState
	for _, st := range grp {
		if st.PipelineStatus != models.ProtoPipelineQuarantined {
			normalized = append(normalized, st)
			if !st.IsExternalCopy {
				primary = append(primary, st)
			}
		}
	}
	if len(primary) == 1 {
		return primary[0]
	}
	if len(primary) > 1 {
		return selectR3Winner(impDir, primary, nil, physDirVotes, repoFileCounts)
	}
	if len(normalized) == 1 {
		return normalized[0]
	}
	if len(normalized) > 1 {
		return selectR3Winner(impDir, normalized, nil, physDirVotes, repoFileCounts)
	}
	// 全员均已处于 QUARANTINED：优先保留原始占据该路径的记录，其次按最小 ProtoFileID / RepoFilePath 确定性择一
	sorted := append([]*PoolFileState(nil), grp...)
	sort.Slice(sorted, func(i, j int) bool {
		iOrig := sorted[i].OriginalFilePath == lp
		jOrig := sorted[j].OriginalFilePath == lp
		if iOrig != jOrig {
			return iOrig
		}
		if sorted[i].ProtoFileID != sorted[j].ProtoFileID {
			return sorted[i].ProtoFileID < sorted[j].ProtoFileID
		}
		return sorted[i].RepoFilePath < sorted[j].RepoFilePath
	})
	return sorted[0]
}

// resolveIntraBundleLogicalPathCollisions 对同 Bundle 内同逻辑路径多文件冲突执行仲裁、隔离与唯一路径回退，
// 确保所有同 Bundle 行在写入 contract_proto_files 前严格满足 uk_contract_pfile_bundle_path。
func resolveIntraBundleLogicalPathCollisions(
	states []*PoolFileState,
	report *PoolReconcileReport,
	physDirVotes map[string]int,
	repoFileCounts map[uint64]int,
	stripPG bool,
) {
	if len(states) == 0 || report == nil {
		return
	}

	byBundle := make(map[uint64][]*PoolFileState)
	for _, st := range states {
		if st == nil || st.BundleID == 0 {
			continue
		}
		byBundle[st.BundleID] = append(byBundle[st.BundleID], st)
	}
	if len(byBundle) == 0 {
		return
	}

	bundleIDs := make([]uint64, 0, len(byBundle))
	for bid := range byBundle {
		bundleIDs = append(bundleIDs, bid)
	}
	sort.Slice(bundleIDs, func(i, j int) bool { return bundleIDs[i] < bundleIDs[j] })

	conflictIdxByLP := make(map[string]int, len(report.Conflicts))
	for idx, c := range report.Conflicts {
		if _, exists := conflictIdxByLP[c.LogicalPath]; !exists {
			conflictIdxByLP[c.LogicalPath] = idx
		}
	}

	collisionQuarantined := make(map[*PoolFileState]bool)

	for _, bid := range bundleIDs {
		bStates := byBundle[bid]
		if len(bStates) <= 1 {
			continue
		}

		usedPaths := make(map[string]bool, len(bStates))
		byLP := make(map[string][]*PoolFileState, len(bStates))
		for _, st := range bStates {
			if st.LogicalPath != "" {
				usedPaths[st.LogicalPath] = true
			}
			byLP[st.LogicalPath] = append(byLP[st.LogicalPath], st)
		}

		lpKeys := make([]string, 0, len(byLP))
		for lp, grp := range byLP {
			if len(grp) > 1 {
				lpKeys = append(lpKeys, lp)
			}
		}
		sort.Strings(lpKeys)

		for _, lp := range lpKeys {
			grp := byLP[lp]
			sort.Slice(grp, func(i, j int) bool {
				if grp[i].RepoFilePath != grp[j].RepoFilePath {
					return grp[i].RepoFilePath < grp[j].RepoFilePath
				}
				return grp[i].ProtoFileID < grp[j].ProtoFileID
			})

			winner := selectIntraBundleWinner(lp, grp, physDirVotes, repoFileCounts)
			hasNonAliasConflict := false
			for _, c := range grp {
				if c != winner && c.AliasOf == "" {
					hasNonAliasConflict = true
					break
				}
			}
			if hasNonAliasConflict {
				if _, hasConflict := conflictIdxByLP[lp]; !hasConflict {
					entry := buildPoolConflictEntry(lp, grp, winner)
					entry.Reason = "INTRA_BUNDLE_PATH_CONFLICT"
					conflictIdxByLP[lp] = len(report.Conflicts)
					report.Conflicts = append(report.Conflicts, entry)
				}
			}

			for _, c := range grp {
				if c == winner {
					continue
				}
				fallback := pickUniqueBundleFallbackPath(c, lp, usedPaths, stripPG)
				usedPaths[fallback] = true
				c.LogicalPath = fallback
				c.InServiceClosure = false
				c.IsExternalCopy = true

				if c.AliasOf == "" && c.PipelineStatus != models.ProtoPipelineQuarantined {
					c.PipelineStatus = models.ProtoPipelineQuarantined
					c.QuarantineStage = models.ProtoQuarantineStageReconcileR8
					c.StatusReason = fmt.Sprintf(
						"INTRA_BUNDLE_PATH_CONFLICT: 同 Bundle 逻辑路径 %s 与 %s 冲突，已保留可区分坐标 %s",
						lp, winner.RepoFilePath, fallback,
					)
					report.Quarantined = append(report.Quarantined, PoolQuarantinedEntry{
						ProtoFileID:  c.ProtoFileID,
						LogicalPath:  fallback,
						RepoName:     c.RepoName,
						RepoFilePath: c.RepoFilePath,
						Reason:       c.StatusReason,
						ErrorCount:   1,
						IsRootCause:  true,
					})
					collisionQuarantined[c] = true
				}
			}
		}
	}

	if len(collisionQuarantined) > 0 && len(report.Revived) > 0 {
		revivedFiltered := make([]PoolRevivedEntry, 0, len(report.Revived))
		for _, r := range report.Revived {
			matched := false
			for st := range collisionQuarantined {
				if st.RepoName == r.RepoName && st.RepoFilePath == r.RepoFilePath {
					matched = true
					break
				}
			}
			if !matched {
				revivedFiltered = append(revivedFiltered, r)
			}
		}
		report.Revived = revivedFiltered
	}

	sort.Slice(report.Conflicts, func(i, j int) bool {
		return report.Conflicts[i].LogicalPath < report.Conflicts[j].LogicalPath
	})
	sort.Slice(report.Quarantined, func(i, j int) bool {
		if report.Quarantined[i].LogicalPath != report.Quarantined[j].LogicalPath {
			return report.Quarantined[i].LogicalPath < report.Quarantined[j].LogicalPath
		}
		if report.Quarantined[i].RepoName != report.Quarantined[j].RepoName {
			return report.Quarantined[i].RepoName < report.Quarantined[j].RepoName
		}
		return report.Quarantined[i].RepoFilePath < report.Quarantined[j].RepoFilePath
	})
}

func syncQuarantinedEntryPaths(states []*PoolFileState, report *PoolReconcileReport) {
	if report == nil || len(report.Quarantined) == 0 || len(states) == 0 {
		return
	}
	byID := make(map[uint64]*PoolFileState, len(states))
	type repoFileKey struct {
		RepoName     string
		RepoFilePath string
	}
	byRepoFile := make(map[repoFileKey]*PoolFileState, len(states))
	for _, st := range states {
		if st == nil {
			continue
		}
		if st.ProtoFileID > 0 {
			byID[st.ProtoFileID] = st
		}
		if st.RepoName != "" || st.RepoFilePath != "" {
			byRepoFile[repoFileKey{RepoName: st.RepoName, RepoFilePath: st.RepoFilePath}] = st
		}
	}
	for i := range report.Quarantined {
		e := &report.Quarantined[i]
		var st *PoolFileState
		if e.ProtoFileID > 0 {
			st = byID[e.ProtoFileID]
		}
		if st == nil {
			st = byRepoFile[repoFileKey{RepoName: e.RepoName, RepoFilePath: e.RepoFilePath}]
		}
		if st != nil {
			if st.LogicalPath != "" {
				e.LogicalPath = st.LogicalPath
			}
			if e.ProtoFileID == 0 && st.ProtoFileID > 0 {
				e.ProtoFileID = st.ProtoFileID
			}
		}
	}
}

func recomputeReportSummaryStats(states []*PoolFileState, report *PoolReconcileReport, bareExpandedCount int) {
	if report == nil {
		return
	}
	if report.LogicalMap == nil {
		report.LogicalMap = make(map[string]string, len(states))
	} else {
		clear(report.LogicalMap)
	}

	syncQuarantinedEntryPaths(states, report)
	PopulateQuarantinedReasonsZH(report)

	serviceCnt := 0
	closureCnt := 0
	harvestedCnt := 0
	quarantinedCnt := 0
	r8QuarantinedCnt := 0
	stageBQuarantinedCnt := 0
	logicalSet := make(map[string]struct{}, len(states))

	sortPoolStates(states)
	for _, st := range states {
		report.LogicalMap[st.RepoName+":"+st.RepoFilePath] = st.LogicalPath
		if st.IsUServiceSource {
			serviceCnt++
		}
		if st.IsHarvestedBase {
			harvestedCnt++
		}
		if st.PipelineStatus == models.ProtoPipelineQuarantined {
			quarantinedCnt++
			if st.QuarantineStage == models.ProtoQuarantineStageReconcileR8 {
				r8QuarantinedCnt++
			} else {
				stageBQuarantinedCnt++
			}
			continue
		}
		if !st.IsExternalCopy {
			logicalSet[st.LogicalPath] = struct{}{}
		}
		if st.InServiceClosure && !st.IsExternalCopy {
			closureCnt++
		}
	}

	aliasRewriteCnt := 0
	for _, al := range report.Aliases {
		aliasRewriteCnt += al.RewrittenCount
	}

	report.Stats = PoolReconcileStats{
		TotalFiles:               len(states),
		ServiceCount:             serviceCnt,
		ClosureFileCount:         closureCnt,
		HarvestedBaseCount:       harvestedCnt,
		LogicalPathCount:         len(logicalSet),
		ConflictCount:            len(report.Conflicts),
		AutoFixCount:             len(report.AutoFixes),
		QuarantinedCount:         quarantinedCnt,
		R8QuarantinedCount:       r8QuarantinedCnt,
		StageBQuarantinedCount:   stageBQuarantinedCnt,
		RevivedCount:             len(report.Revived),
		BareImportExpandedCount:  bareExpandedCount,
		PostStripCollisionCount:  len(report.PostStripCollisions),
		ContentAliasCount:        len(report.Aliases),
		ContentAliasRewriteCount: aliasRewriteCnt,
		R7Rounds:                 report.Stats.R7Rounds,
		R8Rounds:                 report.Stats.R8Rounds,
		CompileErrorCount:        report.Stats.CompileErrorCount,
		R8BudgetExhausted:        report.Stats.R8BudgetExhausted,
	}
}

func isRevivableR8Quarantine(st *PoolFileState) bool {
	if st == nil || st.PipelineStatus != models.ProtoPipelineQuarantined {
		return false
	}
	if st.QuarantineStage != "" {
		return st.QuarantineStage == models.ProtoQuarantineStageReconcileR8
	}
	if strings.TrimSpace(st.Content) == "" {
		return false
	}
	upperReason := strings.ToUpper(strings.TrimSpace(st.StatusReason))
	if strings.HasPrefix(upperReason, "LFS_POINTER") ||
		strings.HasPrefix(upperReason, "PARSE_FAILED:") ||
		strings.HasPrefix(upperReason, "FILE_QUARANTINED:") ||
		strings.HasPrefix(upperReason, "INTRA_REPO_PATH_CONFLICT:") ||
		strings.Contains(st.StatusReason, "超过上限") {
		return false
	}
	return ParseProtoSyntaxOnly(st.LogicalPath, []byte(st.Content)).Passed
}

func hasOtherEligibleCand(cands []*PoolFileState, self *PoolFileState) bool {
	for _, c := range cands {
		if c != nil && c != self {
			return true
		}
	}
	return false
}

func baseIndexHasImport(idx *SharedBaseMemoryIndex, imp string) bool {
	if idx == nil || imp == "" {
		return false
	}
	if len(idx.ByNormPath[imp]) > 0 {
		return true
	}
	return len(idx.ByBasename[path.Base(imp)]) > 0
}

// selectR3Winner 严格按 ADR-28 §2.4.3 7 级确定性顺序裁决多候选权威文件。
func selectR3Winner(
	importDir string,
	candidates []*PoolFileState,
	consumer *PoolFileState,
	physDirVotes map[string]int,
	repoFileCounts map[uint64]int,
) *PoolFileState {
	if len(candidates) == 0 {
		return nil
	}
	sorted := append([]*PoolFileState(nil), candidates...)
	consumerLineage := ""
	consumerSubsys := ""
	if consumer != nil {
		consumerSubsys = strings.ToLower(strings.TrimSpace(consumer.SubsystemSlug))
		consumerLineage = extractRepoLineage(consumer.RepoName)
	}

	score := func(c *PoolFileState) (tier int, repoCount int) {
		// 0. MANUAL 人工仲裁（最高优先级，R7 Variant Swap 不可覆盖）
		if c.ManualOwnerBundleID > 0 && c.BundleID == c.ManualOwnerBundleID {
			return 0, repoFileCounts[c.GitRepoID]
		}
		// 1. R7 Variant Swap 临时赢家覆盖
		if c.ForcedVariantWinner {
			return 1, repoFileCounts[c.GitRepoID]
		}
		// 测试/仿真/vendor 影子路径统一降至最低优先级（仅高于兜底序）
		if isShadowOrTestState(c) {
			return 8, repoFileCounts[c.GitRepoID]
		}
		// 2. BASE_LIB
		if c.Category == models.ProtoCategoryBaseLib {
			return 2, repoFileCounts[c.GitRepoID]
		}
		// 3. 目录逻辑前缀恰好等于 importDir
		candDir := path.Dir(c.LogicalPath)
		if candDir == "." {
			candDir = ""
		}
		if importDir != "" && candDir == importDir {
			return 3, repoFileCounts[c.GitRepoID]
		}
		// 4. 自由目录认领（尚无投票前缀的目录）
		if physDirVotes[c.PhysDirKey] == 0 {
			return 4, repoFileCounts[c.GitRepoID]
		}
		// 5. 同顶层子系统优先
		if consumerSubsys != "" && strings.EqualFold(strings.TrimSpace(c.SubsystemSlug), consumerSubsys) {
			return 5, repoFileCounts[c.GitRepoID]
		}
		// 6. 同仓库谱系优先（如 LT-）
		if consumerLineage != "" && extractRepoLineage(c.RepoName) == consumerLineage {
			return 6, repoFileCounts[c.GitRepoID]
		}
		// 7. 大仓自洽 + 字典序
		return 7, repoFileCounts[c.GitRepoID]
	}

	sort.Slice(sorted, func(i, j int) bool {
		ti, ri := score(sorted[i])
		tj, rj := score(sorted[j])
		if ti != tj {
			return ti < tj
		}
		if ri != rj {
			return ri > rj
		}
		if sorted[i].RepoName != sorted[j].RepoName {
			return sorted[i].RepoName < sorted[j].RepoName
		}
		if sorted[i].RepoFilePath != sorted[j].RepoFilePath {
			return sorted[i].RepoFilePath < sorted[j].RepoFilePath
		}
		return sorted[i].ProtoFileID < sorted[j].ProtoFileID
	})
	return sorted[0]
}

func buildPoolConflictEntry(logicalPath string, grp []*PoolFileState, winner *PoolFileState) PoolConflictEntry {
	hashes := make(map[string]struct{}, len(grp))
	candSymSets := make([]map[string]struct{}, len(grp))
	allSyms := make(map[string]int)

	for i, c := range grp {
		if c.ContentSHA256 != "" {
			hashes[c.ContentSHA256] = struct{}{}
		} else {
			sum := sha256.Sum256([]byte(c.Content))
			hashes[hex.EncodeToString(sum[:])] = struct{}{}
		}
		set := make(map[string]struct{}, len(c.Symbols))
		for _, s := range c.Symbols {
			if s.FullName == "" {
				continue
			}
			if _, seen := set[s.FullName]; !seen {
				set[s.FullName] = struct{}{}
				allSyms[s.FullName]++
			}
		}
		candSymSets[i] = set
	}

	symbolDiff := make(map[string][]string)
	candsOut := make([]PoolConflictCandidate, 0, len(grp))
	for i, c := range grp {
		var unique []string
		for sym := range candSymSets[i] {
			if allSyms[sym] < len(grp) {
				unique = append(unique, sym)
			}
		}
		sort.Strings(unique)
		key := fmt.Sprintf("%s:%s", c.RepoName, c.RepoFilePath)
		if len(unique) > 0 {
			symbolDiff[key] = unique
		}
		cleanRel := c.CleanRelPath
		if cleanRel == "" {
			cleanRel = c.LogicalPath
		}
		candsOut = append(candsOut, PoolConflictCandidate{
			ProtoFileID:   c.ProtoFileID,
			GitRepoID:     c.GitRepoID,
			RepoName:      c.RepoName,
			BundleID:      c.BundleID,
			SubsystemSlug: c.SubsystemSlug,
			RepoFilePath:  c.RepoFilePath,
			CleanRelPath:  cleanRel,
			ContentSHA256: c.ContentSHA256,
			UniqueSymbols: unique,
			IsWinner:      c == winner,
		})
	}

	reason := "R3_AUTO_DISAMBIGUATED"
	hasManual := false
	if winner != nil {
		if winner.ManualOwnerBundleID > 0 && winner.BundleID == winner.ManualOwnerBundleID {
			reason = "MANUAL_OWNER"
			hasManual = true
		} else if winner.Category == models.ProtoCategoryBaseLib {
			reason = "BASE_LIB_PRIORITY"
		}
	}
	var winnerRepo string
	var winnerRepoID, winnerBundleID, winnerID uint64
	if winner != nil {
		winnerRepo = winner.RepoName
		winnerRepoID = winner.GitRepoID
		winnerBundleID = winner.BundleID
		winnerID = winner.ProtoFileID
	}

	return PoolConflictEntry{
		LogicalPath:      logicalPath,
		Reason:           reason,
		WinnerRepoName:   winnerRepo,
		WinnerGitRepoID:  winnerRepoID,
		WinnerBundleID:   winnerBundleID,
		WinnerFileID:     winnerID,
		HasManualOwner:   hasManual,
		ContentIdentical: len(hashes) <= 1,
		SymbolDiff:       symbolDiff,
		Candidates:       candsOut,
	}
}

func deriveNormalizedHeuristicDir(subsys, repoFilePath, existingLogical string, stripPG bool) string {
	subLower := strings.ToLower(strings.TrimSpace(subsys))
	if subLower == UnassignedSubsystemSlug {
		subLower = ""
	}
	normRepoDir := path.Dir(NormalizeLogicalPath(repoFilePath, stripPG))
	if normRepoDir == "." {
		normRepoDir = ""
	}
	if existingLogical != "" {
		existingDir := path.Dir(NormalizeLogicalPath(existingLogical, stripPG))
		if existingDir == "." {
			existingDir = ""
		}
		if existingDir != "" {
			return existingDir
		}
	}
	if normRepoDir == "" {
		return ""
	}
	if subLower != "" && (normRepoDir == subLower || strings.HasPrefix(normRepoDir, subLower+"/")) {
		return normRepoDir
	}
	if subLower != "" {
		// 提取组件首段或保留归一化目录并前置子系统
		return path.Join(subLower, normRepoDir)
	}
	return normRepoDir
}

func extractRepoLineage(repoName string) string {
	trimmed := strings.TrimSpace(repoName)
	if idx := strings.IndexByte(trimmed, '-'); idx > 0 {
		return strings.ToUpper(trimmed[:idx])
	}
	return ""
}

func rewriteBareImportInSource(content, bareImp, expandedImp string) (string, bool) {
	lines := strings.Split(content, "\n")
	alreadyHasExpanded := false
	inBlk := false
	for _, l := range lines {
		code, nextBlk := stripLineCommentsAndTrackBlock(l, inBlk)
		inBlk = nextBlk
		if strings.TrimSpace(code) == "" {
			continue
		}
		if m := importStmtRegex.FindStringSubmatch(l); len(m) == 4 && m[2] == expandedImp {
			alreadyHasExpanded = true
			break
		}
	}

	changed := false
	inBlk = false
	for i, l := range lines {
		code, nextBlk := stripLineCommentsAndTrackBlock(l, inBlk)
		inBlk = nextBlk
		if strings.TrimSpace(code) == "" {
			continue
		}
		if m := importStmtRegex.FindStringSubmatch(l); len(m) == 4 && m[2] == bareImp {
			if alreadyHasExpanded {
				lines[i] = "// " + l + " // dedup"
			} else {
				lines[i] = fmt.Sprintf(`%s"%s"%s`, m[1], expandedImp, m[3])
				alreadyHasExpanded = true
			}
			changed = true
		}
	}
	if !changed {
		return content, false
	}
	return strings.Join(lines, "\n"), true
}

func stateFromHarvestedCandidate(cand SharedBaseSourceCandidate, stripPG bool) *PoolFileState {
	normImps := make([]string, 0, len(cand.Imports))
	for _, imp := range cand.Imports {
		if IsWellKnownProtoImport(imp) || !strings.Contains(imp, "/") {
			normImps = append(normImps, imp)
		} else {
			normImps = append(normImps, NormalizeLogicalPath(imp, stripPG))
		}
	}
	return &PoolFileState{
		PoolFileInput: PoolFileInput{
			GitRepoID:        SystemSharedBasePlatformRepoID,
			RepoName:         SystemSharedBaseRepoName,
			SubsystemSlug:    "shared-base",
			Category:         models.ProtoCategoryBaseLib,
			RepoFilePath:     cand.RelPath,
			CleanRelPath:     cand.NormPath,
			LogicalPath:      cand.NormPath,
			Content:          string(cand.CleanBytes),
			RawContent:       string(cand.RawBytes),
			ContentSHA256:    cand.CleanSHA256,
			RawBlobSHA:       cand.RawBlobSHA,
			PackageName:      cand.PackageName,
			Imports:          normImps,
			Symbols:          cand.Symbols,
			LineMap:          cand.LineMap,
			IsUServiceSource: cand.IsUServiceSource,
			IsHarvestedBase:  true,
			PipelineStatus:   models.ProtoPipelineNormalized,
		},
		PhysDirKey: fmt.Sprintf("%d::%s", SystemSharedBasePlatformRepoID, path.Dir(cand.RelPath)),
	}
}

func sortPoolStates(list []*PoolFileState) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].LogicalPath != list[j].LogicalPath {
			return list[i].LogicalPath < list[j].LogicalPath
		}
		if list[i].GitRepoID != list[j].GitRepoID {
			return list[i].GitRepoID < list[j].GitRepoID
		}
		return list[i].RepoFilePath < list[j].RepoFilePath
	})
}

// RunPoolReconcile 执行完整的 DB 级 Stage C+ 全池协调、持久化更新与运行时记录归档。
func RunPoolReconcile(ctx context.Context, db *gorm.DB, opts PoolReconcileOptions) (*models.ProtoPoolReconcileRun, *PoolReconcileReport, error) {
	if db == nil {
		return nil, nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !opts.AlreadyLocked {
		lk, lErr := TryAcquirePipelineLock(ctx, db, PipelineLockHolder{
			ProductID: opts.ProductID,
			JobType:   "RECONCILE",
			Holder:    strings.TrimSpace(opts.TriggeredBy),
		})
		if lErr != nil {
			return nil, nil, lErr
		}
		defer lk.Release()
	}
	startedAt := time.Now().UTC()

	govDoc := DefaultGovernanceConfig()
	govRev := 0
	govSHA := ""
	if opts.GovernanceConfig != nil {
		govDoc = *opts.GovernanceConfig
		_, govSHA, _ = MarshalGovernanceConfigCanonical(govDoc)
	} else if snap, err := LoadActiveGovernanceConfigForProduct(ctx, db, opts.ProductID); err == nil && snap != nil {
		govDoc = snap.Doc
		govRev = snap.Doc.Revision
		govSHA = snap.ConfigSHA256
	}
	stripPG := govDoc.Global.EffectiveStripPGSegment()
	prCfg := govDoc.Global.EffectivePoolReconcile()
	if !opts.ClosureOnly && opts.MaxR7Rounds == 0 && opts.MaxR8Rounds == 0 {
		opts.ClosureOnly = prCfg.EffectiveClosureOnly()
		opts.EnableR7AutoFix = prCfg.EffectiveEnableR7()
		opts.MaxR7Rounds = prCfg.EffectiveMaxR7Rounds()
		opts.EnableR8Quarantine = prCfg.EffectiveEnableR8()
		opts.MaxR8Rounds = prCfg.EffectiveMaxR8Rounds()
	}
	if opts.EnableUniqueBasenameRewrite == nil {
		v := prCfg.EffectiveEnableUniqueBasenameRewrite()
		opts.EnableUniqueBasenameRewrite = &v
	}
	if opts.PerClosureCompile == nil {
		v := prCfg.EffectivePerClosureCompile()
		opts.PerClosureCompile = &v
	}
	if opts.EnableUnusedImportStrip == nil {
		v := prCfg.EffectiveEnableUnusedImportStrip()
		opts.EnableUnusedImportStrip = &v
	}
	opts.StripPGSegment = stripPG
	opts.GovernanceConfig = &govDoc
	if strings.TrimSpace(opts.CodesDir) == "" {
		opts.CodesDir = config.AppConfig.Storage.GetCodesDir()
	}
	if strings.TrimSpace(opts.ProtosDir) == "" {
		opts.ProtosDir = ResolveProductProtosDir(&config.AppConfig, opts.ProductID)
	}

	run := models.ProtoPoolReconcileRun{
		ProductID:      opts.ProductID,
		Status:         models.PoolReconcileStatusRunning,
		TriggeredBy:    strings.TrimSpace(opts.TriggeredBy),
		ConfigRevision: govRev,
		ConfigSHA256:   govSHA,
		StripPGSegment: stripPG,
		ClosureOnly:    opts.ClosureOnly,
		StartedAt:      startedAt,
	}
	if err := db.WithContext(ctx).Create(&run).Error; err != nil {
		return nil, nil, err
	}
	if !opts.AlreadyLocked {
		SetActivePipelineLockJobID(run.ID, opts.ProductID)
	}

	emit := func(stage, msg string, report *PoolReconcileReport) {
		if opts.ProgressFn == nil {
			return
		}
		evt := PoolReconcileProgressEvent{
			RunID:   run.ID,
			Stage:   stage,
			Status:  run.Status,
			Message: msg,
		}
		if report != nil {
			evt.ServiceCount = report.Stats.ServiceCount
			evt.ClosureCount = report.Stats.ClosureFileCount
			evt.AutoFixCount = report.Stats.AutoFixCount
			evt.ConflictCount = report.Stats.ConflictCount
			evt.Quarantined = report.Stats.QuarantinedCount
		}
		opts.ProgressFn(evt)
	}

	emit("INDEXING", "正在构建共享基座内存索引与加载全池快照...", nil)

	// 加载当前产品启用仓库的非删除 ProtoFile 与最新源码（保留系统基座仓）
	var repos []models.GitRepo
	repoQ := applyGitRepoProductFilter(db.WithContext(ctx), "", opts.ProductID).Order("id ASC")
	if err := repoQ.Find(&repos).Error; err != nil {
		return nil, nil, failPoolRun(ctx, db, &run, startedAt, err)
	}
	if err := filterPoolRepos(ctx, db, opts.ProductID, repos); err != nil {
		return nil, nil, failPoolRun(ctx, db, &run, startedAt, err)
	}
	if opts.BaseIndex == nil {
		idx, err := BuildSharedBaseMemoryIndex(ctx, govDoc.Global.SharedBaseSources, opts.CodesDir, &govDoc, repos...)
		if err != nil {
			return nil, nil, failPoolRun(ctx, db, &run, startedAt, err)
		}
		opts.BaseIndex = idx
	}
	repoByID := make(map[uint64]models.GitRepo, len(repos))
	repoIDs := make([]uint64, 0, len(repos))
	for _, r := range repos {
		repoByID[r.ID] = r
		repoIDs = append(repoIDs, r.ID)
	}
	if opts.PassiveHarvester == nil && strings.TrimSpace(opts.CodesDir) != "" {
		opts.PassiveHarvester = NewPassiveRepoHarvester(opts.CodesDir, repos, &govDoc)
	}

	var owners []models.ProtoImportOwner
	_ = db.WithContext(ctx).Where("product_id = ? AND source = ?", opts.ProductID, models.ImportOwnerSourceManual).Find(&owners).Error
	manualOwnerByPath := make(map[string]uint64, len(owners))
	for _, o := range owners {
		manualOwnerByPath[NormalizeLogicalPath(o.LogicalPath, stripPG)] = o.OwnerBundleID
	}
	opts.ManualOwners = manualOwnerByPath

	var dbFiles []models.ProtoFile
	if len(repoIDs) > 0 {
		if err := db.WithContext(ctx).Where("is_deleted = false AND git_repo_id IN ?", repoIDs).Order("id ASC").Find(&dbFiles).Error; err != nil {
			return nil, nil, failPoolRun(ctx, db, &run, startedAt, err)
		}
	}

	verIDs := make([]uint64, 0, len(dbFiles))
	for _, f := range dbFiles {
		if f.LatestVersionID != nil && *f.LatestVersionID > 0 {
			verIDs = append(verIDs, *f.LatestVersionID)
		}
	}
	verMap := make(map[uint64]models.ProtoFileVersion, len(verIDs))
	if len(verIDs) > 0 {
		var vers []models.ProtoFileVersion
		if err := db.WithContext(ctx).Where("id IN ?", verIDs).Find(&vers).Error; err == nil {
			for _, v := range vers {
				verMap[v.ProtoFileID] = v
			}
		}
	}

	inputs := make([]PoolFileInput, 0, len(dbFiles))
	for _, f := range dbFiles {
		r, ok := repoByID[f.GitRepoID]
		if !ok || (!r.SyncEnabled && r.PlatformRepoID != SystemSharedBasePlatformRepoID) {
			continue
		}
		v := verMap[f.ID]
		var imps []string
		if len(f.ImportsJSON) > 0 {
			_ = json.Unmarshal(f.ImportsJSON, &imps)
		}
		var syms []ParsedProtoSymbol
		if len(f.SymbolsJSON) > 0 {
			_ = json.Unmarshal(f.SymbolsJSON, &syms)
		}
		var lm map[int]int
		if len(f.LineMapJSON) > 0 {
			_ = json.Unmarshal(f.LineMapJSON, &lm)
		}
		baseContent := v.StageBContentText
		stageBContent := v.StageBContentText
		pkgName := f.PackageName
		contentSHA := f.ContentSHA256
		if baseContent != "" {
			sum := sha256.Sum256([]byte(baseContent))
			contentSHA = hex.EncodeToString(sum[:])
			if gate := ParseProtoSyntaxOnly(f.FilePath, []byte(baseContent)); gate.Passed {
				pkgName = gate.PackageName
				imps = gate.Imports
				syms = gate.Symbols
			}
		} else {
			baseContent = v.ContentText
			if f.AutoFixCount == 0 && baseContent != "" {
				stageBContent = baseContent
			}
		}
		inputs = append(inputs, PoolFileInput{
			ProtoFileID:         f.ID,
			GitRepoID:           f.GitRepoID,
			RepoName:            r.Name,
			SubsystemSlug:       r.SubsystemSlug,
			BundleID:            f.BundleID,
			Category:            f.Category,
			RepoFilePath:        f.RepoFilePath,
			CleanRelPath:        f.CleanRelPath,
			OriginalFilePath:    f.FilePath,
			LogicalPath:         f.FilePath,
			HasExplicitMapping:  len(r.StripPrefixes()) > 0 || len(r.PathRewrites()) > 0,
			Content:             baseContent,
			StageBContent:       stageBContent,
			RawContent:          v.RawContentText,
			ContentSHA256:       contentSHA,
			RawBlobSHA:          f.RawBlobSHA,
			PackageName:         pkgName,
			Imports:             imps,
			Symbols:             syms,
			LineMap:             lm,
			IsUServiceSource:    f.IsUServiceSource,
			IsHarvestedBase:     f.IsHarvestedBase,
			PipelineStatus:      f.PipelineStatus,
			QuarantineStage:     f.QuarantineStage,
			StatusReason:        f.StatusReason,
			ManualOwnerBundleID: manualOwnerByPath[NormalizeLogicalPath(f.FilePath, stripPG)],
		})
	}

	emit("RECONCILING", "正在执行 Stage C+ 全池投票、闭包收敛与编译自愈...", nil)

	out, err := ReconcilePoolInMemory(ctx, inputs, opts)
	if err != nil {
		return nil, nil, failPoolRun(ctx, db, &run, startedAt, err)
	}

	// 将协调结果、R4 新收割基座及 R7 修复写回 DB
	if err := persistPoolReconcileOutputWithGov(ctx, db, out, opts.BaseIndex, opts.GovernanceConfig); err != nil {
		return nil, nil, failPoolRun(ctx, db, &run, startedAt, err)
	}

	// 原子导出 workspace/ 与 .clean-report.json（M42 扩展 TreeKindWorkspace；此处按钩子安全执行）
	workspaceVer := ""
	if workspaceExportHook != nil {
		ver, _, wErr := workspaceExportHook(opts.ProtosDir, run.ID, out)
		if wErr != nil {
			return nil, nil, failPoolRun(ctx, db, &run, startedAt, wErr)
		}
		workspaceVer = ver
	}

	// ADR-38 M64 触发器 ①：Stage C+ 全池仲裁落库后自动执行 ProtoFile 设计期归属物化重算
	if _, ownErr := topology.ReconcileProtoFileOwnership(ctx, db, topology.ReconcileOwnershipOptions{
		ProductID: opts.ProductID,
	}); ownErr != nil {
		log.Printf("[PoolReconciler] 警告: ADR-38 归属物化重算未完成: %v", ownErr)
	}

	fin := time.Now().UTC()
	reportBytes, _ := json.Marshal(out.Report)
	run.Status = models.PoolReconcileStatusCompleted
	run.TotalFiles = out.Report.Stats.TotalFiles
	run.ServiceCount = out.Report.Stats.ServiceCount
	run.ClosureFileCount = out.Report.Stats.ClosureFileCount
	run.HarvestedBaseCount = out.Report.Stats.HarvestedBaseCount
	run.LogicalPathCount = out.Report.Stats.LogicalPathCount
	run.ConflictCount = out.Report.Stats.ConflictCount
	run.AutoFixCount = out.Report.Stats.AutoFixCount
	run.QuarantinedCount = out.Report.Stats.QuarantinedCount
	run.BareImportExpandedCount = out.Report.Stats.BareImportExpandedCount
	run.PostStripCollisionCount = out.Report.Stats.PostStripCollisionCount
	run.WorkspaceVersion = workspaceVer
	if fp, fpErr := ComputePoolInputFingerprint(ctx, db, opts.ProductID); fpErr == nil {
		run.InputFingerprint = fp
	}
	run.ReportJSON = datatypes.JSON(reportBytes)
	run.DurationMs = fin.Sub(startedAt).Milliseconds()
	run.FinishedAt = &fin

	if err := db.WithContext(ctx).Save(&run).Error; err != nil {
		return nil, nil, err
	}

	completeMsg := "全池 Stage C+ 编译收敛与工作区导出完成"
	if out.Report.Stats.R8BudgetExhausted {
		completeMsg = fmt.Sprintf("全池 Stage C+ 收敛完成（警告：R8 已达 %d 轮上限，仍有 %d 个编译错误未收敛）",
			out.Report.Stats.R8Rounds, out.Report.Stats.CompileErrorCount)
	}
	emit("COMPLETED", completeMsg, &out.Report)
	return &run, &out.Report, nil
}

// workspaceExportHook 允许 M42 接入 WriteAndSwitchWorkspace 导出 workspace/ 与 .clean-report.json。
var workspaceExportHook func(protosDir string, runID uint64, out *PoolReconcileOutput) (versionName string, linkPath string, err error)

func failPoolRun(ctx context.Context, db *gorm.DB, run *models.ProtoPoolReconcileRun, startedAt time.Time, cause error) error {
	fin := time.Now().UTC()
	run.Status = models.PoolReconcileStatusFailed
	run.ErrorMessage = cause.Error()
	run.DurationMs = fin.Sub(startedAt).Milliseconds()
	run.FinishedAt = &fin
	_ = db.WithContext(ctx).Save(run).Error
	return cause
}

func persistPoolReconcileOutput(ctx context.Context, db *gorm.DB, out *PoolReconcileOutput, baseIdx *SharedBaseMemoryIndex) error {
	return persistPoolReconcileOutputWithGov(ctx, db, out, baseIdx, nil)
}

func persistPoolReconcileOutputWithGov(ctx context.Context, db *gorm.DB, out *PoolReconcileOutput, _ *SharedBaseMemoryIndex, govDoc *GovernanceConfigDoc) error {
	if out == nil {
		return nil
	}
	var sysRepo *models.GitRepo
	var sysBundle *models.GitProtoBundle
	sysNormVer := ruleNormalizerBaseVersion
	needSysRepo := false
	for _, st := range out.Files {
		if st.ProtoFileID == 0 && st.IsHarvestedBase {
			needSysRepo = true
			break
		}
	}
	if needSysRepo {
		var err error
		sysRepo, sysBundle, err = EnsureSystemSharedBaseRepoAndBundle(ctx, db, out.ProductID)
		if err != nil {
			return err
		}
		if sysRepo != nil {
			if v := ExpectedRepoNormalizerVersion(*sysRepo, govDoc); v != "" {
				sysNormVer = v
			}
		}
	}

	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()

		batchByID := make(map[uint64]*PoolFileState, len(out.Files))
		bundleSet := make(map[uint64]struct{})
		missingBundleIDs := make([]uint64, 0)
		for _, st := range out.Files {
			if st == nil {
				continue
			}
			if st.ProtoFileID > 0 {
				batchByID[st.ProtoFileID] = st
				if st.BundleID > 0 {
					bundleSet[st.BundleID] = struct{}{}
				} else {
					missingBundleIDs = append(missingBundleIDs, st.ProtoFileID)
				}
			} else if st.BundleID > 0 {
				bundleSet[st.BundleID] = struct{}{}
			}
		}
		if sysBundle != nil && sysBundle.ID > 0 {
			bundleSet[sysBundle.ID] = struct{}{}
		}
		if len(missingBundleIDs) > 0 {
			sort.Slice(missingBundleIDs, func(i, j int) bool { return missingBundleIDs[i] < missingBundleIDs[j] })
			type idBundleRow struct {
				ID       uint64
				BundleID uint64
			}
			var resolved []idBundleRow
			if err := tx.Model(&models.ProtoFile{}).
				Select("id, bundle_id").
				Where("id IN ? AND is_deleted = false", missingBundleIDs).
				Scan(&resolved).Error; err != nil {
				return err
			}
			for _, r := range resolved {
				if r.BundleID > 0 {
					bundleSet[r.BundleID] = struct{}{}
				}
			}
		}

		dbCurPathByID := make(map[uint64]string)
		dbCurBundleByID := make(map[uint64]uint64)
		finalOccupiedByBundle := make(map[uint64]map[string]bool)
		wantedTargetByBundle := make(map[uint64]map[string]uint64)

		ensureBundleMap := func(bid uint64) {
			if finalOccupiedByBundle[bid] == nil {
				finalOccupiedByBundle[bid] = make(map[string]bool)
			}
			if wantedTargetByBundle[bid] == nil {
				wantedTargetByBundle[bid] = make(map[string]uint64)
			}
		}

		if len(bundleSet) > 0 {
			bundleIDs := make([]uint64, 0, len(bundleSet))
			for bid := range bundleSet {
				bundleIDs = append(bundleIDs, bid)
			}
			sort.Slice(bundleIDs, func(i, j int) bool { return bundleIDs[i] < bundleIDs[j] })

			type existingBundlePathRow struct {
				ID       uint64
				BundleID uint64
				FilePath string
			}
			var existingRows []existingBundlePathRow
			if err := tx.Model(&models.ProtoFile{}).
				Select("id, bundle_id, file_path").
				Where("bundle_id IN ? AND is_deleted = false", bundleIDs).
				Order("id ASC").
				Scan(&existingRows).Error; err != nil {
				return err
			}
			for _, row := range existingRows {
				dbCurPathByID[row.ID] = row.FilePath
				dbCurBundleByID[row.ID] = row.BundleID
				if batchByID[row.ID] == nil {
					ensureBundleMap(row.BundleID)
					finalOccupiedByBundle[row.BundleID][row.FilePath] = true
				}
			}
		}

		// DB 兜底碰撞预检（防止未在 out.Files 中加载的存量行或同 Bundle 遗漏冲突触发 23505）
		dbAdjusted := false
		conflictLPSet := make(map[string]struct{}, len(out.Report.Conflicts))
		for _, c := range out.Report.Conflicts {
			if c.LogicalPath != "" {
				conflictLPSet[c.LogicalPath] = struct{}{}
			}
		}
		for _, st := range out.Files {
			if st == nil || st.ProtoFileID == 0 {
				continue
			}
			bid := st.BundleID
			if bid == 0 {
				bid = dbCurBundleByID[st.ProtoFileID]
			}
			if bid == 0 {
				continue
			}
			ensureBundleMap(bid)
			used := finalOccupiedByBundle[bid]
			if used[st.LogicalPath] {
				collidingLP := st.LogicalPath
				var fallback string
				if curPath := dbCurPathByID[st.ProtoFileID]; curPath != "" && !used[curPath] {
					fallback = curPath
				} else {
					fallback = pickUniqueBundleFallbackPath(st, collidingLP, used, true)
				}
				st.LogicalPath = fallback
				st.InServiceClosure = false
				if st.AliasOf != "" {
					st.IsExternalCopy = true
				} else {
					if st.PipelineStatus != models.ProtoPipelineQuarantined {
						st.PipelineStatus = models.ProtoPipelineQuarantined
						st.QuarantineStage = models.ProtoQuarantineStageReconcileR8
						st.IsExternalCopy = true
						st.StatusReason = fmt.Sprintf(
							"INTRA_BUNDLE_PATH_CONFLICT: 同 Bundle 逻辑路径 %s 与库内既有记录冲突，已保留可区分坐标 %s",
							collidingLP, fallback,
						)
						out.Report.Quarantined = append(out.Report.Quarantined, PoolQuarantinedEntry{
							ProtoFileID:  st.ProtoFileID,
							LogicalPath:  fallback,
							RepoName:     st.RepoName,
							RepoFilePath: st.RepoFilePath,
							Reason:       st.StatusReason,
							ErrorCount:   1,
							IsRootCause:  true,
						})
					}
					if _, exists := conflictLPSet[collidingLP]; !exists {
						conflictLPSet[collidingLP] = struct{}{}
						out.Report.Conflicts = append(out.Report.Conflicts, PoolConflictEntry{
							LogicalPath: collidingLP,
							Reason:      "INTRA_BUNDLE_PATH_CONFLICT",
							Candidates: []PoolConflictCandidate{
								{
									ProtoFileID:   st.ProtoFileID,
									GitRepoID:     st.GitRepoID,
									RepoName:      st.RepoName,
									BundleID:      bid,
									SubsystemSlug: st.SubsystemSlug,
									RepoFilePath:  st.RepoFilePath,
									CleanRelPath:  st.CleanRelPath,
									ContentSHA256: st.ContentSHA256,
									IsWinner:      false,
								},
							},
						})
					}
				}
				dbAdjusted = true
			}
			used[st.LogicalPath] = true
			wantedTargetByBundle[bid][st.LogicalPath] = st.ProtoFileID
		}

		// Phase 1：消除同 Bundle 交换/链式改名导致的逐行 UPDATE 瞬态 23505
		var needTempMove []*PoolFileState
		for _, st := range out.Files {
			if st == nil || st.ProtoFileID == 0 {
				continue
			}
			bid := st.BundleID
			if bid == 0 {
				bid = dbCurBundleByID[st.ProtoFileID]
			}
			curPath := dbCurPathByID[st.ProtoFileID]
			if bid == 0 || curPath == "" || curPath == st.LogicalPath {
				continue
			}
			if holder := wantedTargetByBundle[bid][curPath]; holder > 0 && holder != st.ProtoFileID {
				needTempMove = append(needTempMove, st)
			}
		}
		sort.Slice(needTempMove, func(i, j int) bool {
			return needTempMove[i].ProtoFileID < needTempMove[j].ProtoFileID
		})
		for _, st := range needTempMove {
			tmpPath := fmt.Sprintf("__reconcile_tmp__/%d", st.ProtoFileID)
			if err := tx.Model(&models.ProtoFile{}).Where("id = ?", st.ProtoFileID).Update("file_path", tmpPath).Error; err != nil {
				return err
			}
		}

		// Phase 2：写入最终逻辑路径、状态及版本内容
		for _, st := range out.Files {
			impsJSON, _ := json.Marshal(nonNilStringsSlice(st.Imports))
			symsJSON, _ := json.Marshal(st.Symbols)
			var lmJSON datatypes.JSON
			if len(st.LineMap) > 0 {
				if b, err := json.Marshal(st.LineMap); err == nil {
					lmJSON = datatypes.JSON(b)
				}
			}

			if st.ProtoFileID == 0 && st.IsHarvestedBase && sysRepo != nil && sysBundle != nil {
				// 检查系统基座仓下是否已存在该逻辑路径记录，避免重复插入违反 uk_contract_pfile_bundle_path
				var existing models.ProtoFile
				_ = tx.Where("bundle_id = ? AND file_path = ? AND is_deleted = false", sysBundle.ID, st.LogicalPath).Limit(1).Find(&existing).Error
				if existing.ID > 0 {
					st.ProtoFileID = existing.ID
					st.GitRepoID = existing.GitRepoID
					st.BundleID = existing.BundleID
				} else {
					ensureBundleMap(sysBundle.ID)
					if finalOccupiedByBundle[sysBundle.ID][st.LogicalPath] {
						collidingLP := st.LogicalPath
						fallback := pickUniqueBundleFallbackPath(st, collidingLP, finalOccupiedByBundle[sysBundle.ID], true)
						st.LogicalPath = fallback
						st.InServiceClosure = false
						st.PipelineStatus = models.ProtoPipelineQuarantined
						st.QuarantineStage = models.ProtoQuarantineStageReconcileR8
						st.IsExternalCopy = true
						st.StatusReason = fmt.Sprintf(
							"INTRA_BUNDLE_PATH_CONFLICT: 共享基座逻辑路径 %s 与同 Bundle 既有文件冲突，已保留可区分坐标 %s",
							collidingLP, fallback,
						)
						out.Report.Quarantined = append(out.Report.Quarantined, PoolQuarantinedEntry{
							ProtoFileID:  st.ProtoFileID,
							LogicalPath:  fallback,
							RepoName:     st.RepoName,
							RepoFilePath: st.RepoFilePath,
							Reason:       st.StatusReason,
							ErrorCount:   1,
							IsRootCause:  true,
						})
						dbAdjusted = true
					}
					finalOccupiedByBundle[sysBundle.ID][st.LogicalPath] = true
					pf := models.ProtoFile{
						GitRepoID:         sysRepo.ID,
						BundleID:          sysBundle.ID,
						TargetSchemaName:  sysBundle.TargetSchemaName,
						Category:          models.ProtoCategoryBaseLib,
						FilePath:          st.LogicalPath,
						RepoFilePath:      st.RepoFilePath,
						CleanRelPath:      st.CleanRelPath,
						PackageName:       st.PackageName,
						RawBlobSHA:        st.RawBlobSHA,
						NormalizerVersion: sysNormVer,
						PipelineStatus:    st.PipelineStatus,
						QuarantineStage:   st.QuarantineStage,
						StatusReason:      st.StatusReason,
						LineMapJSON:       lmJSON,
						IsExternalCopy:    st.IsExternalCopy,
						IsUServiceSource:  st.IsUServiceSource,
						InServiceClosure:  st.InServiceClosure,
						IsHarvestedBase:   true,
						AutoFixCount:      st.AutoFixCount,
						ImportsJSON:       datatypes.JSON(impsJSON),
						SymbolsJSON:       datatypes.JSON(symsJSON),
						ContentSHA256:     st.ContentSHA256,
						LineCount:         countNormalizedLines(st.Content),
						LatestVersionNum:  1,
						LatestCommitSHA:   "r4-harvest",
					}
					if err := tx.Create(&pf).Error; err != nil {
						return err
					}
					ver := models.ProtoFileVersion{
						ProtoFileID:       pf.ID,
						Version:           1,
						VersionTag:        "r4-harvest",
						SourceType:        models.ProtoSourceGitSync,
						CommitSHA:         "r4-harvest",
						CommitMessage:     "ADR-28 R4 共享基座自动收割",
						RawContentText:    st.RawContent,
						StageBContentText: st.Content,
						ContentText:       st.Content,
						ContentSHA256:     st.ContentSHA256,
						LineCount:         pf.LineCount,
						CommittedAt:       now,
					}
					if err := tx.Create(&ver).Error; err != nil {
						return err
					}
					if err := tx.Model(&pf).Update("latest_version_id", ver.ID).Error; err != nil {
						return err
					}
					st.ProtoFileID = pf.ID
					st.GitRepoID = sysRepo.ID
					st.BundleID = sysBundle.ID
					continue
				}
			}

			if st.ProtoFileID == 0 {
				continue
			}

			if st.PipelineStatus == models.ProtoPipelineNormalized {
				st.QuarantineStage = models.ProtoQuarantineStageNone
				st.StatusReason = ""
			}
			updates := map[string]any{
				"file_path":          st.LogicalPath,
				"clean_rel_path":     st.CleanRelPath,
				"pipeline_status":    st.PipelineStatus,
				"quarantine_stage":   st.QuarantineStage,
				"status_reason":      st.StatusReason,
				"is_external_copy":   st.IsExternalCopy,
				"is_uservice_source": st.IsUServiceSource,
				"in_service_closure": st.InServiceClosure,
				"is_harvested_base":  st.IsHarvestedBase,
				"auto_fix_count":     st.AutoFixCount,
				"imports_json":       datatypes.JSON(impsJSON),
				"symbols_json":       datatypes.JSON(symsJSON),
				"content_sha256":     st.ContentSHA256,
				"line_count":         countNormalizedLines(st.Content),
			}
			if len(lmJSON) > 0 {
				updates["line_map_json"] = lmJSON
			}
			if err := tx.Model(&models.ProtoFile{}).Where("id = ?", st.ProtoFileID).Updates(updates).Error; err != nil {
				return err
			}
			if st.AutoFixCount > 0 || st.Content != "" {
				var curPF models.ProtoFile
				if err := tx.Select("id, latest_version_id").First(&curPF, st.ProtoFileID).Error; err == nil && curPF.LatestVersionID != nil && *curPF.LatestVersionID > 0 {
					_ = tx.Model(&models.ProtoFileVersion{}).Where("id = ?", *curPF.LatestVersionID).Updates(map[string]any{
						"content_text":   st.Content,
						"content_sha256": st.ContentSHA256,
						"line_count":     countNormalizedLines(st.Content),
					}).Error
					if st.StageBContent != "" {
						_ = tx.Model(&models.ProtoFileVersion{}).
							Where("id = ? AND stage_b_content_text = ''", *curPF.LatestVersionID).
							Update("stage_b_content_text", st.StageBContent).Error
					}
				}
			}
		}
		if dbAdjusted {
			sort.Slice(out.Report.Conflicts, func(i, j int) bool {
				return out.Report.Conflicts[i].LogicalPath < out.Report.Conflicts[j].LogicalPath
			})
			sort.Slice(out.Report.Quarantined, func(i, j int) bool {
				if out.Report.Quarantined[i].LogicalPath != out.Report.Quarantined[j].LogicalPath {
					return out.Report.Quarantined[i].LogicalPath < out.Report.Quarantined[j].LogicalPath
				}
				if out.Report.Quarantined[i].RepoName != out.Report.Quarantined[j].RepoName {
					return out.Report.Quarantined[i].RepoName < out.Report.Quarantined[j].RepoName
				}
				return out.Report.Quarantined[i].RepoFilePath < out.Report.Quarantined[j].RepoFilePath
			})
			recomputeReportSummaryStats(out.Files, &out.Report, out.Report.Stats.BareImportExpandedCount)
		}
		return syncR3WinnersToImportOwners(ctx, tx, out)
	})
}

// ComputePoolInputFingerprint 计算全池参与收敛与编译文件集合的确定性输入快照指纹。
func ComputePoolInputFingerprint(ctx context.Context, db *gorm.DB, productID ...uint) (string, error) {
	if db == nil {
		return "", errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pid := uint(0)
	if len(productID) > 0 {
		pid = productID[0]
	}
	type fpRow struct {
		ID             uint64
		FilePath       string
		ContentSHA256  string
		PipelineStatus string
	}
	var rows []fpRow
	q := db.WithContext(ctx).
		Table("contract_proto_files AS f").
		Select("f.id, f.file_path, f.content_sha256, f.pipeline_status").
		Joins("JOIN contract_git_repos AS r ON r.id = f.git_repo_id").
		Where("f.is_deleted = false AND (r.sync_enabled = true OR r.platform_repo_id = ?)", SystemSharedBasePlatformRepoID)
	q = applyGitRepoProductFilter(q, "r", pid)
	if pid > 0 {
		scope, err := LoadCollectionScope(ctx, db, pid)
		if err != nil {
			return "", err
		}
		q = q.Where("r.platform_repo_id IN ?", append(scope.IDs(0), SystemSharedBasePlatformRepoID))
	}
	if err := q.Order("f.id ASC").Scan(&rows).Error; err != nil {
		return "", err
	}
	h := sha256.New()
	for _, r := range rows {
		_, _ = fmt.Fprintf(h, "%d|%s|%s|%s\n", r.ID, r.FilePath, r.ContentSHA256, r.PipelineStatus)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// syncR3WinnersToImportOwners 在同一事务内将多候选 R3 胜出方以 R3_AUTO 写入 contract_proto_import_owners，
// 不覆盖 MANUAL 与 BASE_LIB，并清理本轮已不存在冲突的过期 R3_AUTO 记录。
func syncR3WinnersToImportOwners(ctx context.Context, tx *gorm.DB, out *PoolReconcileOutput) error {
	if out == nil {
		return nil
	}
	type winnerSpec struct {
		GitRepoID uint64
		BundleID  uint64
	}
	multiWinnerByLP := make(map[string]winnerSpec, len(out.Report.Conflicts))
	conflictLPs := make(map[string]struct{}, len(out.Report.Conflicts))
	for _, c := range out.Report.Conflicts {
		if c.LogicalPath != "" {
			conflictLPs[c.LogicalPath] = struct{}{}
		}
	}
	for _, st := range out.Files {
		if st.LogicalPath == "" || st.PipelineStatus == models.ProtoPipelineQuarantined || st.IsExternalCopy {
			continue
		}
		if _, isMulti := conflictLPs[st.LogicalPath]; !isMulti {
			continue
		}
		if st.GitRepoID > 0 && st.BundleID > 0 {
			multiWinnerByLP[st.LogicalPath] = winnerSpec{
				GitRepoID: st.GitRepoID,
				BundleID:  st.BundleID,
			}
		}
	}

	var existingOwners []models.ProtoImportOwner
	if err := tx.WithContext(ctx).Where("product_id = ?", out.ProductID).Find(&existingOwners).Error; err != nil {
		return err
	}
	existingByLP := make(map[string]models.ProtoImportOwner, len(existingOwners))
	for _, ow := range existingOwners {
		existingByLP[ow.LogicalPath] = ow
		if ow.Source == models.ImportOwnerSourceR3Auto {
			if _, keep := multiWinnerByLP[ow.LogicalPath]; !keep {
				if err := tx.WithContext(ctx).Delete(&models.ProtoImportOwner{}, ow.ID).Error; err != nil {
					return err
				}
			}
		}
	}

	keys := make([]string, 0, len(multiWinnerByLP))
	for lp := range multiWinnerByLP {
		keys = append(keys, lp)
	}
	sort.Strings(keys)

	for _, lp := range keys {
		w := multiWinnerByLP[lp]
		if existing, ok := existingByLP[lp]; ok {
			if existing.Source == models.ImportOwnerSourceManual || existing.Source == models.ImportOwnerSourceBaseLib {
				continue
			}
			if existing.OwnerGitRepoID != w.GitRepoID || existing.OwnerBundleID != w.BundleID || existing.Source != models.ImportOwnerSourceR3Auto {
				if err := tx.WithContext(ctx).Model(&models.ProtoImportOwner{}).Where("id = ?", existing.ID).Updates(map[string]any{
					"owner_git_repo_id": w.GitRepoID,
					"owner_bundle_id":   w.BundleID,
					"source":            models.ImportOwnerSourceR3Auto,
					"updated_by":        "pool_reconciler",
				}).Error; err != nil {
					return err
				}
			}
			continue
		}
		rec := models.ProtoImportOwner{
			ProductID:      out.ProductID,
			LogicalPath:    lp,
			OwnerGitRepoID: w.GitRepoID,
			OwnerBundleID:  w.BundleID,
			Source:         models.ImportOwnerSourceR3Auto,
			UpdatedBy:      "pool_reconciler",
		}
		if err := tx.WithContext(ctx).Create(&rec).Error; err != nil {
			return err
		}
	}
	return nil
}

func normalizeImportList(imps []string, stripPG bool) []string {
	if len(imps) == 0 {
		return nil
	}
	out := make([]string, 0, len(imps))
	for _, imp := range imps {
		trimmed := strings.TrimSpace(imp)
		if trimmed == "" {
			continue
		}
		if !strings.Contains(trimmed, "/") || IsWellKnownProtoImport(trimmed) {
			out = append(out, trimmed)
		} else {
			out = append(out, NormalizeLogicalPath(trimmed, stripPG))
		}
	}
	return out
}

func commentOutImportInSource(content, targetImp, reasonTag string, stripPG bool) (string, bool) {
	targetNorm := NormalizeLogicalPath(targetImp, stripPG)
	lines := strings.Split(content, "\n")
	changed := false
	inBlk := false
	for i, ln := range lines {
		code, nextBlk := stripLineCommentsAndTrackBlock(ln, inBlk)
		inBlk = nextBlk
		if strings.TrimSpace(code) == "" {
			continue
		}
		if m := importStmtRegex.FindStringSubmatch(ln); len(m) == 4 {
			origImp := strings.TrimSpace(m[2])
			if origImp == targetImp || (targetNorm != "" && NormalizeLogicalPath(origImp, stripPG) == targetNorm) {
				if reasonTag != "" {
					lines[i] = fmt.Sprintf("// %s // %s", ln, reasonTag)
				} else {
					lines[i] = "// " + ln
				}
				changed = true
			}
		}
	}
	if !changed {
		return content, false
	}
	return strings.Join(lines, "\n"), true
}

func stripSelfImportsInPool(states []*PoolFileState, report *PoolReconcileReport, stripPG bool) {
	validByLP := make(map[string][]*PoolFileState, len(states))
	validPrimaryByBase := make(map[string]map[string]struct{}, len(states))
	for _, st := range states {
		if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" || st.LogicalPath == "" {
			continue
		}
		validByLP[st.LogicalPath] = append(validByLP[st.LogicalPath], st)
		if !st.IsExternalCopy {
			b := path.Base(st.LogicalPath)
			if validPrimaryByBase[b] == nil {
				validPrimaryByBase[b] = make(map[string]struct{})
			}
			validPrimaryByBase[b][st.LogicalPath] = struct{}{}
		}
	}

	hasOtherLPForBase := func(base, selfLP string) bool {
		for lp := range validPrimaryByBase[base] {
			if lp != selfLP {
				return true
			}
		}
		return false
	}
	hasOtherFileAtLP := func(lp string, self *PoolFileState) bool {
		for _, c := range validByLP[lp] {
			if c != self && c.LogicalPath != self.LogicalPath {
				return true
			}
		}
		return false
	}

	for _, st := range states {
		if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" || st.LogicalPath == "" {
			continue
		}
		selfBase := path.Base(st.LogicalPath)
		var selfImps []string
		for _, imp := range st.Imports {
			if imp == "" || IsWellKnownProtoImport(imp) {
				continue
			}
			normImp := NormalizeLogicalPath(imp, stripPG)
			isExactSelf := normImp == st.LogicalPath
			isPseudoSelf := !isExactSelf &&
				path.Base(normImp) == selfBase &&
				!hasOtherFileAtLP(normImp, st) &&
				!hasOtherLPForBase(selfBase, st.LogicalPath)
			if isExactSelf || isPseudoSelf {
				selfImps = append(selfImps, imp)
			}
		}
		if len(selfImps) == 0 {
			continue
		}
		edited := false
		for _, sImp := range selfImps {
			if nc, ok := commentOutImportInSource(st.Content, sImp, "auto-removed self-import", stripPG); ok {
				st.Content = nc
				edited = true
				if report != nil {
					report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
						FilePath:  st.LogicalPath,
						RepoName:  st.RepoName,
						FixKind:   "self_import_strip",
						OldImport: sImp,
						NewImport: "",
						RepoID:    st.GitRepoID,
						BundleID:  st.BundleID,
					})
				}
			}
		}
		if edited {
			refreshPoolStateAfterEdit(st)
			st.Imports = normalizeImportList(st.Imports, stripPG)
		}
	}
}

func computeProtoContentFingerprints(content string, imports []string, stripPG bool, aliasRedirect map[string]string) (strictSHA, bodySHA, importBasesKey string, hasDecl bool) {
	lines := strings.Split(content, "\n")
	strictLines := make([]string, 0, len(lines))
	bodyLines := make([]string, 0, len(lines))
	inBlk := false
	for _, ln := range lines {
		code, nextBlk := stripLineCommentsAndTrackBlock(ln, inBlk)
		inBlk = nextBlk
		trimmed := strings.TrimSpace(code)
		if trimmed == "" {
			continue
		}
		strictLines = append(strictLines, trimmed)
		if importStmtRegex.MatchString(trimmed) {
			continue
		}
		bodyLines = append(bodyLines, trimmed)
		if strings.HasPrefix(trimmed, "message ") ||
			strings.HasPrefix(trimmed, "message\t") ||
			strings.HasPrefix(trimmed, "enum ") ||
			strings.HasPrefix(trimmed, "enum\t") ||
			strings.HasPrefix(trimmed, "service ") ||
			strings.HasPrefix(trimmed, "service\t") ||
			strings.HasPrefix(trimmed, "extend ") ||
			strings.HasPrefix(trimmed, "extend\t") {
			hasDecl = true
		}
	}

	sSum := sha256.Sum256([]byte(strings.Join(strictLines, "\n")))
	bSum := sha256.Sum256([]byte(strings.Join(bodyLines, "\n")))
	strictSHA = hex.EncodeToString(sSum[:])
	bodySHA = hex.EncodeToString(bSum[:])

	baseKeys := make([]string, 0, len(imports))
	for _, imp := range imports {
		t := strings.TrimSpace(imp)
		if t == "" {
			continue
		}
		if IsWellKnownProtoImport(t) {
			baseKeys = append(baseKeys, "wkt:"+NormalizeLogicalPath(t, false))
			continue
		}
		norm := NormalizeLogicalPath(t, stripPG)
		if len(aliasRedirect) > 0 {
			if target, ok := aliasRedirect[norm]; ok && target != "" {
				norm = target
			}
		}
		baseKeys = append(baseKeys, path.Base(norm))
	}
	sort.Strings(baseKeys)
	importBasesKey = strings.Join(baseKeys, "|")
	return strictSHA, bodySHA, importBasesKey, hasDecl
}

func isTestOrVendorPath(lp string) bool {
	for _, seg := range strings.Split(strings.ToLower(strings.Trim(strings.ReplaceAll(lp, "\\", "/"), "/")), "/") {
		switch seg {
		case "testbench", "devbench", "simulator", "simulators", "test", "testdata", "tests", "mock", "mocks", "vendor", "third_party", "lt_include":
			return true
		}
		if strings.HasPrefix(seg, "devbench-") || strings.HasSuffix(seg, "-simulator") || strings.HasSuffix(seg, "_simulator") {
			return true
		}
	}
	return false
}

// isShadowOrTestState 判断文件是否来自测试/仿真/vendor 影子路径或仿真仓库（除非已被人工显式裁决为权威源）。
func isShadowOrTestState(st *PoolFileState) bool {
	if st == nil {
		return false
	}
	if st.ManualOwnerBundleID > 0 && st.BundleID == st.ManualOwnerBundleID {
		return false
	}
	if isTestOrVendorPath(st.LogicalPath) || isTestOrVendorPath(st.RepoFilePath) {
		return true
	}
	if !st.IsHarvestedBase && st.Category != models.ProtoCategoryBaseLib {
		repoL := strings.ToLower(strings.TrimSpace(st.RepoName))
		subL := strings.ToLower(strings.TrimSpace(st.SubsystemSlug))
		for _, kw := range []string{"testbench", "devbench", "simulator"} {
			if strings.Contains(repoL, kw) || strings.Contains(subL, kw) {
				return true
			}
		}
	}
	return false
}

// fileAuthorityTier 返回统一来源权威度分层（值越小越权威）：
// 0=MANUAL 人工仲裁，1=正式 BASE_LIB/共享基座，2=正式业务仓，3=测试/仿真/vendor 影子副本。
func fileAuthorityTier(st *PoolFileState) int {
	if st == nil {
		return 3
	}
	if st.ManualOwnerBundleID > 0 && st.BundleID == st.ManualOwnerBundleID {
		return 0
	}
	if (st.Category == models.ProtoCategoryBaseLib || st.IsHarvestedBase) && !isShadowOrTestState(st) {
		return 1
	}
	if !isShadowOrTestState(st) {
		return 2
	}
	return 3
}

// isAllowedAutoFixTarget 为 R7 自动改写提供硬护栏：严禁将正式业务文件改写指向测试/仿真影子副本。
func isAllowedAutoFixTarget(caller, cand *PoolFileState) bool {
	if caller == nil || cand == nil || caller == cand {
		return false
	}
	if !isShadowOrTestState(caller) && isShadowOrTestState(cand) {
		return false
	}
	return true
}

func selectContentAliasCanonical(
	grp []*PoolFileState,
	inDegree map[string]int,
	physDirVotes map[string]int,
	repoFileCounts map[uint64]int,
) *PoolFileState {
	if len(grp) == 0 {
		return nil
	}
	sorted := append([]*PoolFileState(nil), grp...)

	sort.Slice(sorted, func(i, j int) bool {
		ti, tj := fileAuthorityTier(sorted[i]), fileAuthorityTier(sorted[j])
		if ti != tj {
			return ti < tj
		}
		di, dj := inDegree[sorted[i].LogicalPath], inDegree[sorted[j].LogicalPath]
		if di != dj {
			return di > dj
		}
		// 自由目录与大仓自洽权重
		vi, vj := physDirVotes[sorted[i].PhysDirKey], physDirVotes[sorted[j].PhysDirKey]
		if (vi > 0) != (vj > 0) {
			return vi > 0
		}
		if len(sorted[i].LogicalPath) != len(sorted[j].LogicalPath) {
			return len(sorted[i].LogicalPath) < len(sorted[j].LogicalPath)
		}
		ri, rj := repoFileCounts[sorted[i].GitRepoID], repoFileCounts[sorted[j].GitRepoID]
		if ri != rj {
			return ri > rj
		}
		if sorted[i].LogicalPath != sorted[j].LogicalPath {
			return sorted[i].LogicalPath < sorted[j].LogicalPath
		}
		if sorted[i].RepoName != sorted[j].RepoName {
			return sorted[i].RepoName < sorted[j].RepoName
		}
		if sorted[i].RepoFilePath != sorted[j].RepoFilePath {
			return sorted[i].RepoFilePath < sorted[j].RepoFilePath
		}
		return sorted[i].ProtoFileID < sorted[j].ProtoFileID
	})
	return sorted[0]
}

// reconcileContentAliases 执行 R3.5 内容别名层：
// 1) 剥离自指 import；2) 两级安全等价分组（完整规范内容 -> 仅 import 坐标差异且含声明+同 basename 依赖）；
// 3) 权威选主并保留别名原 LogicalPath 标记 AliasOf+IsExternalCopy=true；4) 在源码层真实重写消费者 import，消除级联缺文件与互指伪环。
func reconcileContentAliases(
	states []*PoolFileState,
	report *PoolReconcileReport,
	physDirVotes map[string]int,
	repoFileCounts map[uint64]int,
	stripPG bool,
) {
	if len(states) == 0 {
		return
	}

	stripSelfImportsInPool(states, report, stripPG)

	inDegree := make(map[string]int, len(states))
	for _, st := range states {
		if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined {
			continue
		}
		for _, imp := range st.Imports {
			if imp == "" || IsWellKnownProtoImport(imp) {
				continue
			}
			inDegree[NormalizeLogicalPath(imp, stripPG)]++
		}
	}

	type aliasGroupMeta struct {
		winner    *PoolFileState
		matchTier string
		members   []*PoolFileState
	}
	groupByCanonical := make(map[*PoolFileState]*aliasGroupMeta)

	markGroup := func(grp []*PoolFileState, tier string) {
		winner := selectContentAliasCanonical(grp, inDegree, physDirVotes, repoFileCounts)
		if winner == nil || winner.LogicalPath == "" {
			return
		}
		for _, m := range grp {
			if m == winner {
				continue
			}
			// 跨仓同逻辑路径等价副本保留给 R3 展示 content_identical=true；
			// 仅折叠跨坐标等价副本（LogicalPath 不同）及同 Bundle 内同路径等价副本（防止 23505 / 误隔离）
			if m.LogicalPath == winner.LogicalPath && (m.BundleID == 0 || m.BundleID != winner.BundleID) {
				continue
			}
			// 若不同路径副本自身已由人工显式指认归属，则尊重人工仲裁，不静默折叠
			if m.LogicalPath != winner.LogicalPath && m.ManualOwnerBundleID > 0 && m.BundleID == m.ManualOwnerBundleID {
				continue
			}
			m.AliasOf = winner.LogicalPath
			m.IsExternalCopy = true
			m.InServiceClosure = false
			meta := groupByCanonical[winner]
			if meta == nil {
				meta = &aliasGroupMeta{
					winner:    winner,
					matchTier: tier,
				}
				groupByCanonical[winner] = meta
			}
			meta.members = append(meta.members, m)
		}
	}

	// Tier 1: 完整去注释规范内容一致
	strictGroups := make(map[string][]*PoolFileState)
	for _, st := range states {
		if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.LogicalPath == "" || strings.TrimSpace(st.Content) == "" {
			continue
		}
		strictSHA, _, _, hasDecl := computeProtoContentFingerprints(st.Content, st.Imports, stripPG, nil)
		if len(st.Symbols) == 0 && !hasDecl {
			continue
		}
		strictGroups[strictSHA] = append(strictGroups[strictSHA], st)
	}
	strictKeys := make([]string, 0, len(strictGroups))
	for k, grp := range strictGroups {
		if len(grp) >= 2 {
			strictKeys = append(strictKeys, k)
		}
	}
	sort.Strings(strictKeys)
	for _, k := range strictKeys {
		markGroup(strictGroups[k], "EXACT_CONTENT")
	}

	// 构建第一阶段安全路径映射（用于 Tier 2 最多 2 轮不动点识别）
	buildSafeAliasMap := func() map[string]string {
		byLP := make(map[string][]*PoolFileState, len(states))
		for _, st := range states {
			if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.LogicalPath == "" {
				continue
			}
			byLP[st.LogicalPath] = append(byLP[st.LogicalPath], st)
		}
		rawMap := make(map[string]string)
		for lp, grp := range byLP {
			target := ""
			allSame := true
			for _, st := range grp {
				if st.AliasOf == "" || st.AliasOf == lp {
					allSame = false
					break
				}
				if target == "" {
					target = st.AliasOf
				} else if st.AliasOf != target {
					allSame = false
					break
				}
			}
			if allSame && target != "" {
				rawMap[lp] = target
			}
		}
		// 传递压缩（带环防护）
		resolved := make(map[string]string, len(rawMap))
		for lp, t := range rawMap {
			seen := map[string]bool{lp: true}
			cur := t
			for {
				if seen[cur] {
					break
				}
				seen[cur] = true
				next, ok := rawMap[cur]
				if !ok || next == "" {
					break
				}
				cur = next
			}
			if cur != "" && cur != lp {
				resolved[lp] = cur
			}
		}
		return resolved
	}

	// Tier 2: 剥离 import 后的正文一致 + 含声明符号 + import basename 多重集一致（最多 2 轮）
	for round := 0; round < 2; round++ {
		aliasRedirect := buildSafeAliasMap()
		bodyGroups := make(map[string][]*PoolFileState)
		for _, st := range states {
			if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" || st.LogicalPath == "" || strings.TrimSpace(st.Content) == "" {
				continue
			}
			_, bodySHA, impKey, hasDecl := computeProtoContentFingerprints(st.Content, st.Imports, stripPG, aliasRedirect)
			if len(st.Symbols) == 0 && !hasDecl {
				continue
			}
			composite := bodySHA + "::" + impKey
			bodyGroups[composite] = append(bodyGroups[composite], st)
		}
		bodyKeys := make([]string, 0, len(bodyGroups))
		for k, grp := range bodyGroups {
			if len(grp) >= 2 {
				bodyKeys = append(bodyKeys, k)
			}
		}
		sort.Strings(bodyKeys)
		if len(bodyKeys) == 0 {
			break
		}
		before := len(groupByCanonical)
		for _, k := range bodyKeys {
			markGroup(bodyGroups[k], "BODY_AND_IMPORTS")
		}
		if len(groupByCanonical) == before {
			break
		}
	}

	aliasMap := buildSafeAliasMap()
	rewriteCountByCanonical := make(map[string]int)

	if len(aliasMap) > 0 {
		sortedStates := append([]*PoolFileState(nil), states...)
		sortPoolStates(sortedStates)
		for _, st := range sortedStates {
			if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" || st.LogicalPath == "" {
				continue
			}
			// 快速检查是否命中任何 alias 或自指
			lines := strings.Split(st.Content, "\n")
			presentTargets := make(map[string]bool)
			inBlk := false
			for _, ln := range lines {
				code, nextBlk := stripLineCommentsAndTrackBlock(ln, inBlk)
				inBlk = nextBlk
				if strings.TrimSpace(code) == "" {
					continue
				}
				if m := importStmtRegex.FindStringSubmatch(ln); len(m) == 4 {
					norm := NormalizeLogicalPath(m[2], stripPG)
					if norm != "" && aliasMap[norm] == "" && norm != st.LogicalPath {
						presentTargets[norm] = true
					}
				}
			}

			edited := false
			inBlk = false
			for i, ln := range lines {
				code, nextBlk := stripLineCommentsAndTrackBlock(ln, inBlk)
				inBlk = nextBlk
				if strings.TrimSpace(code) == "" {
					continue
				}
				m := importStmtRegex.FindStringSubmatch(ln)
				if len(m) != 4 {
					continue
				}
				origImp := strings.TrimSpace(m[2])
				if origImp == "" || IsWellKnownProtoImport(origImp) {
					continue
				}
				normImp := NormalizeLogicalPath(origImp, stripPG)
				if normImp == st.LogicalPath {
					lines[i] = fmt.Sprintf("// %s // auto-removed self-import", ln)
					edited = true
					if report != nil {
						report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
							FilePath:  st.LogicalPath,
							RepoName:  st.RepoName,
							FixKind:   "self_import_strip",
							OldImport: normImp,
							RepoID:    st.GitRepoID,
							BundleID:  st.BundleID,
						})
					}
					continue
				}
				canonicalTarget, isAlias := aliasMap[normImp]
				if !isAlias || canonicalTarget == "" {
					continue
				}
				if canonicalTarget == st.LogicalPath {
					lines[i] = fmt.Sprintf("// %s // auto-removed self-import via content_alias", ln)
					edited = true
					rewriteCountByCanonical[canonicalTarget]++
					if report != nil {
						report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
							FilePath:  st.LogicalPath,
							RepoName:  st.RepoName,
							FixKind:   "content_alias",
							OldImport: normImp,
							NewImport: "",
							RepoID:    st.GitRepoID,
							BundleID:  st.BundleID,
						})
					}
					continue
				}
				if presentTargets[canonicalTarget] {
					lines[i] = fmt.Sprintf("// %s // auto-dedup content_alias -> %s", ln, canonicalTarget)
					edited = true
					rewriteCountByCanonical[canonicalTarget]++
					if report != nil {
						report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
							FilePath:  st.LogicalPath,
							RepoName:  st.RepoName,
							FixKind:   "content_alias",
							OldImport: normImp,
							NewImport: canonicalTarget,
							RepoID:    st.GitRepoID,
							BundleID:  st.BundleID,
						})
					}
					continue
				}
				lines[i] = fmt.Sprintf(`%s"%s"%s`, m[1], canonicalTarget, m[3])
				presentTargets[canonicalTarget] = true
				edited = true
				rewriteCountByCanonical[canonicalTarget]++
				if report != nil {
					report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
						FilePath:  st.LogicalPath,
						RepoName:  st.RepoName,
						FixKind:   "content_alias",
						OldImport: normImp,
						NewImport: canonicalTarget,
						RepoID:    st.GitRepoID,
						BundleID:  st.BundleID,
					})
				}
			}

			if edited {
				st.Content = strings.Join(lines, "\n")
				refreshPoolStateAfterEdit(st)
				st.Imports = normalizeImportList(st.Imports, stripPG)
			}
		}
	}

	if report != nil {
		aliases := make([]PoolAliasEntry, 0, len(groupByCanonical))
		for winner, meta := range groupByCanonical {
			pathSet := make(map[string]struct{}, len(meta.members))
			for _, m := range meta.members {
				if m.LogicalPath != "" && m.LogicalPath != winner.LogicalPath {
					pathSet[m.LogicalPath] = struct{}{}
				}
			}
			aliasPaths := make([]string, 0, len(pathSet))
			for ap := range pathSet {
				aliasPaths = append(aliasPaths, ap)
			}
			sort.Strings(aliasPaths)
			aliases = append(aliases, PoolAliasEntry{
				CanonicalPath:    winner.LogicalPath,
				CanonicalRepo:    winner.RepoName,
				AliasPaths:       aliasPaths,
				AliasMemberCount: len(meta.members),
				MatchTier:        meta.matchTier,
				RewrittenCount:   rewriteCountByCanonical[winner.LogicalPath],
			})
		}
		sort.Slice(aliases, func(i, j int) bool {
			if aliases[i].CanonicalPath != aliases[j].CanonicalPath {
				return aliases[i].CanonicalPath < aliases[j].CanonicalPath
			}
			return aliases[i].CanonicalRepo < aliases[j].CanonicalRepo
		})
		report.Aliases = aliases
	}

	stripSelfImportsInPool(states, report, stripPG)
}

// reconcilePoolSafeImportCoordinates 对全池 NORMALIZED 文件（含闭包外）执行安全的缺失 import 坐标对齐：
// 1) 优先匹配 global.import_rewrites 显式映射（最多 3 跳防环）；
// 2) 若启用 enableUniqueBasename，则在全池去重规范文件中按唯一 basename（或唯一 BASE_LIB）安全重写；
// 3) 多业务仓歧义绝不静默择一，且通过顶层符号碰撞护栏与行内去重保障安全，全部留痕至 report.AutoFixes。
func reconcilePoolSafeImportCoordinates(
	states []*PoolFileState,
	report *PoolReconcileReport,
	govDoc *GovernanceConfigDoc,
	enableUniqueBasename bool,
	stripPG bool,
) {
	if len(states) == 0 {
		return
	}

	validByLP := make(map[string]*PoolFileState, len(states))
	poolByLP := make(map[string][]*PoolFileState, len(states))
	rawByBase := make(map[string][]*PoolFileState, len(states))
	seenLPByBase := make(map[string]map[string]bool)

	sortedProviders := append([]*PoolFileState(nil), states...)
	sortPoolStates(sortedProviders)
	for _, st := range sortedProviders {
		if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" || st.LogicalPath == "" {
			continue
		}
		poolByLP[st.LogicalPath] = append(poolByLP[st.LogicalPath], st)
		if st.IsExternalCopy {
			continue
		}
		if _, exists := validByLP[st.LogicalPath]; !exists {
			validByLP[st.LogicalPath] = st
		}
		b := path.Base(st.LogicalPath)
		if seenLPByBase[b] == nil {
			seenLPByBase[b] = make(map[string]bool)
		}
		if !seenLPByBase[b][st.LogicalPath] {
			seenLPByBase[b][st.LogicalPath] = true
			rawByBase[b] = append(rawByBase[b], st)
		}
	}

	validByBase := rawByBase
	perClosureCompile := true
	if govDoc != nil && govDoc.Global.PoolReconcile != nil {
		perClosureCompile = govDoc.Global.PoolReconcile.EffectivePerClosureCompile()
	}

	explicitMap := make(map[string]string)
	if govDoc != nil && len(govDoc.Global.ImportRewrites) > 0 {
		for rawK, rawV := range govDoc.Global.ImportRewrites {
			k := strings.TrimSpace(rawK)
			v := strings.TrimSpace(rawV)
			if k == "" || v == "" || strings.Contains(k, "+import:") {
				continue
			}
			explicitMap[k] = v
			if nk := NormalizeLogicalPath(k, stripPG); nk != "" {
				if _, exists := explicitMap[nk]; !exists {
					explicitMap[nk] = v
				}
			}
		}
	}

	resolveExplicitRewrite := func(rawImp, normImp string) string {
		if len(explicitMap) == 0 {
			return ""
		}
		cur, ok := explicitMap[rawImp]
		if !ok {
			cur, ok = explicitMap[normImp]
		}
		if !ok || strings.TrimSpace(cur) == "" {
			return ""
		}
		seen := map[string]bool{rawImp: true, normImp: true}
		for hop := 0; hop < 3; hop++ {
			normCur := NormalizeLogicalPath(cur, stripPG)
			if seen[cur] || (normCur != "" && seen[normCur]) {
				return ""
			}
			seen[cur] = true
			if normCur != "" {
				seen[normCur] = true
			}
			next, hasNext := explicitMap[cur]
			if !hasNext && normCur != "" {
				next, hasNext = explicitMap[normCur]
			}
			if !hasNext || strings.TrimSpace(next) == "" {
				if normCur != "" {
					return normCur
				}
				return strings.TrimSpace(cur)
			}
			cur = strings.TrimSpace(next)
		}
		normFinal := NormalizeLogicalPath(cur, stripPG)
		if normFinal != "" {
			return normFinal
		}
		return strings.TrimSpace(cur)
	}

	sortedStates := append([]*PoolFileState(nil), states...)
	sortPoolStates(sortedStates)

	for _, st := range sortedStates {
		if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" || st.LogicalPath == "" || strings.TrimSpace(st.Content) == "" {
			continue
		}

		lines := strings.Split(st.Content, "\n")
		presentTargets := make(map[string]bool)
		inBlk := false
		for _, ln := range lines {
			code, nextBlk := stripLineCommentsAndTrackBlock(ln, inBlk)
			inBlk = nextBlk
			if strings.TrimSpace(code) == "" {
				continue
			}
			if m := importStmtRegex.FindStringSubmatch(ln); len(m) == 4 {
				norm := NormalizeLogicalPath(m[2], stripPG)
				if norm != "" && validByLP[norm] != nil && norm != st.LogicalPath {
					presentTargets[norm] = true
				}
			}
		}

		edited := false
		inBlk = false
		for i, ln := range lines {
			code, nextBlk := stripLineCommentsAndTrackBlock(ln, inBlk)
			inBlk = nextBlk
			if strings.TrimSpace(code) == "" {
				continue
			}
			m := importStmtRegex.FindStringSubmatch(ln)
			if len(m) != 4 {
				continue
			}
			origImp := strings.TrimSpace(m[2])
			if origImp == "" || IsWellKnownProtoImport(origImp) {
				continue
			}
			normImp := NormalizeLogicalPath(origImp, stripPG)
			if normImp == "" || normImp == st.LogicalPath || validByLP[normImp] != nil {
				continue
			}

			var target *PoolFileState
			fixKind := ""

			// A. 显式治理配置映射优先 (global.import_rewrites)
			if mapped := resolveExplicitRewrite(origImp, normImp); mapped != "" {
				if cand := validByLP[mapped]; cand != nil && cand != st && cand.LogicalPath != st.LogicalPath {
					target = cand
					fixKind = "import_rewrite"
				}
			}

			// B. 唯一 basename 回退（严格遵守 isAllowedAutoFixTarget，仅当明确无歧义或存在唯一 BASE_LIB 提供方时采用）
			if target == nil && enableUniqueBasename {
				baseName := path.Base(normImp)
				var cands []*PoolFileState
				for _, c := range validByBase[baseName] {
					if c != st && c.LogicalPath != st.LogicalPath && isAllowedAutoFixTarget(st, c) {
						cands = append(cands, c)
					}
				}
				if len(cands) > 1 {
					var nonShadowCands []*PoolFileState
					for _, c := range cands {
						if !isShadowOrTestState(c) {
							nonShadowCands = append(nonShadowCands, c)
						}
					}
					if len(nonShadowCands) > 0 {
						cands = nonShadowCands
					}
				}
				if len(cands) == 1 {
					target = cands[0]
					fixKind = "unique_basename"
				} else if len(cands) > 1 {
					var baseCands []*PoolFileState
					for _, c := range cands {
						if c.Category == models.ProtoCategoryBaseLib || c.IsHarvestedBase {
							baseCands = append(baseCands, c)
						}
					}
					if len(baseCands) == 1 {
						target = baseCands[0]
						fixKind = "unique_basename"
					}
				}
			}

			if target == nil || target == st || target.LogicalPath == st.LogicalPath {
				continue
			}

			// C. 顶层非包符号碰撞护栏
			if hasDirectImportSymbolCollisionScoped(st, normImp, target, validByLP, poolByLP, perClosureCompile, stripPG) {
				continue
			}

			// D. 源码副本真实重写 & 审计留痕
			if presentTargets[target.LogicalPath] {
				lines[i] = fmt.Sprintf("// %s // auto-dedup %s -> %s", ln, fixKind, target.LogicalPath)
			} else {
				lines[i] = fmt.Sprintf(`%s"%s"%s`, m[1], target.LogicalPath, m[3])
				presentTargets[target.LogicalPath] = true
			}
			edited = true

			if report != nil {
				report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
					FilePath:  st.LogicalPath,
					RepoName:  st.RepoName,
					FixKind:   fixKind,
					OldImport: normImp,
					NewImport: target.LogicalPath,
					RepoID:    st.GitRepoID,
					BundleID:  st.BundleID,
				})
			}
			st.Diagnostics = append(st.Diagnostics, NormalizeDiagnostic{
				RepoFilePath: st.RepoFilePath,
				RuleID:       "AUTO_FIX_IMPORT_REWRITE",
				Severity:     "INFO",
				Line:         i + 1,
				Message:      fmt.Sprintf("Stage3 %s: %s -> %s", fixKind, normImp, target.LogicalPath),
			})
		}

		if edited {
			st.Content = strings.Join(lines, "\n")
			refreshPoolStateAfterEdit(st)
			st.Imports = normalizeImportList(st.Imports, stripPG)
		}
	}
}

func compareSymbolCollisionWinner(a, b *PoolFileState, inDegree map[string]int) bool {
	ta, tb := fileAuthorityTier(a), fileAuthorityTier(b)
	if ta != tb {
		return ta < tb
	}
	da, db := inDegree[a.LogicalPath], inDegree[b.LogicalPath]
	if da != db {
		return da > db
	}
	if len(a.Symbols) != len(b.Symbols) {
		return len(a.Symbols) > len(b.Symbols)
	}
	if a.WasR8Quarantined != b.WasR8Quarantined {
		return !a.WasR8Quarantined
	}
	if len(a.LogicalPath) != len(b.LogicalPath) {
		return len(a.LogicalPath) < len(b.LogicalPath)
	}
	if a.LogicalPath != b.LogicalPath {
		return a.LogicalPath < b.LogicalPath
	}
	return a.ProtoFileID < b.ProtoFileID
}

func isSymbolSuperset(winner, loser *PoolFileState) bool {
	if winner == nil || loser == nil || len(loser.Symbols) == 0 {
		return false
	}
	winSyms := make(map[string]struct{}, len(winner.Symbols))
	for _, s := range winner.Symbols {
		fn := strings.TrimPrefix(strings.TrimSpace(s.FullName), ".")
		if fn != "" {
			winSyms[fn] = struct{}{}
		}
	}
	hasAny := false
	for _, s := range loser.Symbols {
		fn := strings.TrimPrefix(strings.TrimSpace(s.FullName), ".")
		if fn == "" {
			continue
		}
		hasAny = true
		if _, ok := winSyms[fn]; !ok {
			return false
		}
	}
	return hasAny
}

func rewriteConsumersFromLoserToWinner(
	states []*PoolFileState,
	winner, loser *PoolFileState,
	report *PoolReconcileReport,
	stripPG bool,
) {
	if winner == nil || loser == nil || winner.LogicalPath == "" || loser.LogicalPath == "" || winner.LogicalPath == loser.LogicalPath {
		return
	}
	sorted := append([]*PoolFileState(nil), states...)
	sortPoolStates(sorted)
	for _, consumer := range sorted {
		if consumer == nil || consumer == winner || consumer == loser ||
			consumer.PipelineStatus == models.ProtoPipelineQuarantined ||
			consumer.AliasOf != "" ||
			strings.TrimSpace(consumer.Content) == "" {
			continue
		}
		if !isAllowedAutoFixTarget(consumer, winner) {
			continue
		}
		lines := strings.Split(consumer.Content, "\n")
		hasWinner := false
		inBlk := false
		for _, ln := range lines {
			code, nextBlk := stripLineCommentsAndTrackBlock(ln, inBlk)
			inBlk = nextBlk
			if strings.TrimSpace(code) == "" {
				continue
			}
			if m := importStmtRegex.FindStringSubmatch(ln); len(m) == 4 {
				if NormalizeLogicalPath(m[2], stripPG) == winner.LogicalPath {
					hasWinner = true
					break
				}
			}
		}

		edited := false
		inBlk = false
		for i, ln := range lines {
			code, nextBlk := stripLineCommentsAndTrackBlock(ln, inBlk)
			inBlk = nextBlk
			if strings.TrimSpace(code) == "" {
				continue
			}
			m := importStmtRegex.FindStringSubmatch(ln)
			if len(m) != 4 {
				continue
			}
			normImp := NormalizeLogicalPath(m[2], stripPG)
			if normImp != loser.LogicalPath {
				continue
			}
			if hasWinner {
				lines[i] = fmt.Sprintf("// %s // auto-dedup symbol_collision_alias -> %s", ln, winner.LogicalPath)
			} else {
				lines[i] = fmt.Sprintf(`%s"%s"%s`, m[1], winner.LogicalPath, m[3])
				hasWinner = true
			}
			edited = true
			if report != nil {
				report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
					FilePath:  consumer.LogicalPath,
					RepoName:  consumer.RepoName,
					FixKind:   "symbol_collision_alias",
					OldImport: loser.LogicalPath,
					NewImport: winner.LogicalPath,
					RepoID:    consumer.GitRepoID,
					BundleID:  consumer.BundleID,
				})
			}
			consumer.Diagnostics = append(consumer.Diagnostics, NormalizeDiagnostic{
				RepoFilePath: consumer.RepoFilePath,
				RuleID:       "AUTO_FIX_IMPORT_REWRITE",
				Severity:     "INFO",
				Line:         i + 1,
				Message:      fmt.Sprintf("Stage6.5 symbol_collision_alias: %s -> %s", loser.LogicalPath, winner.LogicalPath),
			})
		}
		if edited {
			consumer.Content = strings.Join(lines, "\n")
			refreshPoolStateAfterEdit(consumer)
			consumer.Imports = normalizeImportList(consumer.Imports, stripPG)
		}
	}
}

func reconcileTwinQuarantineConsistency(states []*PoolFileState, report *PoolReconcileReport) {
	if len(states) == 0 {
		return
	}
	activeNormalByLP := make(map[string]*PoolFileState, len(states))
	for _, st := range states {
		if st == nil || st.PipelineStatus != models.ProtoPipelineNormalized || st.IsExternalCopy || st.AliasOf != "" || st.LogicalPath == "" {
			continue
		}
		if _, exists := activeNormalByLP[st.LogicalPath]; !exists {
			activeNormalByLP[st.LogicalPath] = st
		}
	}
	if len(activeNormalByLP) == 0 {
		return
	}
	for _, st := range states {
		if st == nil || st.PipelineStatus != models.ProtoPipelineQuarantined || st.QuarantineStage != models.ProtoQuarantineStageReconcileR8 {
			continue
		}
		win := activeNormalByLP[st.LogicalPath]
		if win == nil || win == st {
			continue
		}
		st.IsExternalCopy = true
		if strings.HasPrefix(st.StatusReason, "superseded-by-active-copy") || strings.HasPrefix(st.StatusReason, "shadow-symbol-collision") {
			continue
		}
		newReason := fmt.Sprintf("superseded-by-active-copy (active_repo: %s, prev_reason: %s)", win.RepoName, st.StatusReason)
		st.StatusReason = newReason
		if report != nil {
			for i := range report.Quarantined {
				q := &report.Quarantined[i]
				if (st.ProtoFileID > 0 && q.ProtoFileID == st.ProtoFileID) ||
					(q.LogicalPath == st.LogicalPath && q.RepoName == st.RepoName && q.RepoFilePath == st.RepoFilePath) {
					q.Reason = newReason
					q.IsRootCause = false
				}
			}
		}
	}
}

// reconcileGlobalSymbolCollisions 在进入 protocompile 编译前执行顶层符号碰撞预仲裁：
// 1) 拦截跨路径无 package 的同源影子副本（含历史复活重新入池引发的双向碰撞）；
// 2) 优先保留高权威度（MANUAL / BASE_LIB / 正式业务仓）及高入度文件，将低权威影子副本直接隔离；
// 3) 若开启分闭包编译，互不共处同一有向服务闭包的非影子文件可安全共存；发生仲裁且 winner 覆盖 loser 符号时自动重写消费者 import。
func reconcileGlobalSymbolCollisions(
	states []*PoolFileState,
	report *PoolReconcileReport,
	closureOnly bool,
	stripPG bool,
	perClosureCompile bool,
) {
	if len(states) == 0 {
		return
	}

	inDegree := make(map[string]int, len(states))
	eligible := make([]*PoolFileState, 0, len(states))
	for _, st := range states {
		if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.IsExternalCopy || st.AliasOf != "" || st.LogicalPath == "" {
			continue
		}
		eligible = append(eligible, st)
		for _, imp := range st.Imports {
			if imp == "" || IsWellKnownProtoImport(imp) {
				continue
			}
			inDegree[NormalizeLogicalPath(imp, stripPG)]++
		}
	}
	if len(eligible) < 2 {
		return
	}
	sortPoolStates(eligible)

	// 构建有向闭包归属集合，供分闭包编译模式判定两文件是否共处同一编译闭包
	var sameDirectedClosure func(lpA, lpB string) bool
	if perClosureCompile {
		eligByLP := make(map[string]*PoolFileState, len(eligible))
		for _, st := range eligible {
			eligByLP[st.LogicalPath] = st
		}
		closures := computeDirectedClosures(eligByLP, stripPG)
		lpClosures := make(map[string][]int, len(eligible))
		for cid, comp := range closures {
			for _, lp := range comp {
				lpClosures[lp] = append(lpClosures[lp], cid)
			}
		}
		sameDirectedClosure = func(lpA, lpB string) bool {
			ca, cb := lpClosures[lpA], lpClosures[lpB]
			i, j := 0, 0
			for i < len(ca) && j < len(cb) {
				if ca[i] == cb[j] {
					return true
				}
				if ca[i] < cb[j] {
					i++
				} else {
					j++
				}
			}
			return false
		}
	}

	idxOf := make(map[*PoolFileState]int, len(eligible))
	symToIdx := make(map[string][]int)
	for i, st := range eligible {
		idxOf[st] = i
		seenSym := make(map[string]struct{}, len(st.Symbols))
		for _, s := range st.Symbols {
			fn := strings.TrimPrefix(strings.TrimSpace(s.FullName), ".")
			if fn == "" {
				continue
			}
			if _, ok := seenSym[fn]; ok {
				continue
			}
			seenSym[fn] = struct{}{}
			symToIdx[fn] = append(symToIdx[fn], i)
		}
	}

	type pairKey struct {
		i int
		j int
	}
	pairCounts := make(map[pairKey]int)
	pairSampleSym := make(map[pairKey]string)
	symKeys := make([]string, 0, len(symToIdx))
	for k, idxs := range symToIdx {
		if len(idxs) >= 2 {
			symKeys = append(symKeys, k)
		}
	}
	sort.Strings(symKeys)

	for _, sym := range symKeys {
		idxs := symToIdx[sym]
		for p := 0; p < len(idxs); p++ {
			for q := p + 1; q < len(idxs); q++ {
				a, b := eligible[idxs[p]], eligible[idxs[q]]
				if a.LogicalPath == b.LogicalPath {
					continue
				}
				pk := pairKey{i: idxs[p], j: idxs[q]}
				pairCounts[pk]++
				if pairSampleSym[pk] == "" {
					pairSampleSym[pk] = sym
				}
			}
		}
	}
	if len(pairCounts) == 0 {
		return
	}

	pairs := make([]pairKey, 0, len(pairCounts))
	for pk := range pairCounts {
		pairs = append(pairs, pk)
	}
	sort.Slice(pairs, func(m, n int) bool {
		if pairs[m].i != pairs[n].i {
			return pairs[m].i < pairs[n].i
		}
		return pairs[m].j < pairs[n].j
	})

	byLP := make(map[string][]*PoolFileState, len(eligible))
	for _, st := range eligible {
		byLP[st.LogicalPath] = append(byLP[st.LogicalPath], st)
	}

	eliminated := make(map[int]bool)
	for _, pk := range pairs {
		if eliminated[pk.i] || eliminated[pk.j] {
			continue
		}
		a, b := eligible[pk.i], eligible[pk.j]
		aManual := a.ManualOwnerBundleID > 0 && a.BundleID == a.ManualOwnerBundleID
		bManual := b.ManualOwnerBundleID > 0 && b.BundleID == b.ManualOwnerBundleID
		if aManual && bManual {
			continue
		}
		shadowDiff := isShadowOrTestState(a) != isShadowOrTestState(b)
		inSameCompileScope := !closureOnly || (a.InServiceClosure && b.InServiceClosure)
		if !inSameCompileScope && !shadowDiff {
			continue
		}
		if closureOnly && !a.InServiceClosure && !b.InServiceClosure && !a.WasR8Quarantined && !b.WasR8Quarantined {
			continue
		}
		if perClosureCompile && !isShadowOrTestState(a) && !isShadowOrTestState(b) && !a.WasR8Quarantined && !b.WasR8Quarantined && sameDirectedClosure != nil && !sameDirectedClosure(a.LogicalPath, b.LogicalPath) {
			continue
		}

		ta, tb := fileAuthorityTier(a), fileAuthorityTier(b)
		bothNoPkg := strings.TrimSpace(a.PackageName) == "" && strings.TrimSpace(b.PackageName) == ""
		minSyms := len(a.Symbols)
		if len(b.Symbols) < minSyms {
			minSyms = len(b.Symbols)
		}
		highConfidence := (ta != tb && (isShadowOrTestState(a) || isShadowOrTestState(b))) ||
			a.WasR8Quarantined || b.WasR8Quarantined ||
			(bothNoPkg && (path.Base(a.LogicalPath) == path.Base(b.LogicalPath) || (minSyms > 0 && pairCounts[pk]*2 >= minSyms)))
		if !highConfidence {
			continue
		}

		winner, loser := a, b
		loserIdx := pk.j
		if !compareSymbolCollisionWinner(a, b, inDegree) {
			winner, loser = b, a
			loserIdx = pk.i
		}
		eliminated[loserIdx] = true
		loserWasInClosure := loser.InServiceClosure

		loser.PipelineStatus = models.ProtoPipelineQuarantined
		loser.QuarantineStage = models.ProtoQuarantineStageReconcileR8
		loser.InServiceClosure = false
		loser.IsExternalCopy = true
		loser.StatusReason = fmt.Sprintf("shadow-symbol-collision (winner: %s, symbol: %s)", winner.LogicalPath, pairSampleSym[pk])
		if report != nil {
			report.Quarantined = append(report.Quarantined, PoolQuarantinedEntry{
				ProtoFileID:  loser.ProtoFileID,
				LogicalPath:  loser.LogicalPath,
				RepoName:     loser.RepoName,
				RepoFilePath: loser.RepoFilePath,
				Reason:       loser.StatusReason,
				ErrorCount:   1,
				IsRootCause:  true,
			})
		}

		if loserWasInClosure && !winner.InServiceClosure && !isShadowOrTestState(winner) {
			q := []*PoolFileState{winner}
			seen := map[*PoolFileState]bool{winner: true}
			for len(q) > 0 {
				cur := q[0]
				q = q[1:]
				cur.InServiceClosure = true
				for _, imp := range cur.Imports {
					if imp == "" || IsWellKnownProtoImport(imp) {
						continue
					}
					for _, dep := range byLP[NormalizeLogicalPath(imp, stripPG)] {
						if dep != nil && dep.PipelineStatus != models.ProtoPipelineQuarantined && !dep.IsExternalCopy && !seen[dep] {
							seen[dep] = true
							q = append(q, dep)
						}
					}
				}
			}
		}

		if isSymbolSuperset(winner, loser) {
			rewriteConsumersFromLoserToWinner(states, winner, loser, report, stripPG)
		}
	}
}
