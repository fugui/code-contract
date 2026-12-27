package pool

import (
	"context"

	"code-contract/internal/server/gitclient/normalize"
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
	Symbols             []normalize.ParsedProtoSymbol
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
	Diagnostics         []normalize.NormalizeDiagnostic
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
	GovernanceConfig            *normalize.GovernanceConfigDoc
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
	LogicalMap          map[string]string              `json:"logical_map"`
	Conflicts           []PoolConflictEntry            `json:"conflicts"`
	Aliases             []PoolAliasEntry               `json:"aliases,omitempty"`
	AutoFixes           []PoolAutoFixEntry             `json:"auto_fixes"`
	Quarantined         []PoolQuarantinedEntry         `json:"quarantined"`
	Revived             []PoolRevivedEntry             `json:"revived,omitempty"`
	Harvested           []PoolHarvestedEntry           `json:"harvested"`
	PostStripCollisions []normalize.PoolStripCollision `json:"post_strip_collisions,omitempty"`
	Stats               PoolReconcileStats             `json:"stats"`
}

// PoolReconcileOutput 为内存态全池协调完整输出。
type PoolReconcileOutput struct {
	ProductID uint
	Files     []*PoolFileState
	Report    PoolReconcileReport
}

// poolR7R8Hook 允许 M42 注入纯 Go protocompile R7/R8 执行器（M41 阶段为 nil）。
var poolR7R8Hook func(ctx context.Context, states *[]*PoolFileState, report *PoolReconcileReport, opts PoolReconcileOptions) error
