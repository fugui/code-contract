package normalize

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"code-contract/config"
	"code-contract/models"

	"gorm.io/datatypes"
)

const (
	// GovernanceSchemaVersion 为 ADR-27 辅助 .json 治理配置的 Schema 标识。
	GovernanceSchemaVersion = "proto-governance/v1"

	NormRuleEncodingAndEOL   = "NORM-001"
	NormRuleSyntaxHeaderFix  = "NORM-002"
	NormRulePackageNormalize = "NORM-003"
	NormRuleDirectiveStrip   = "NORM-004"
	NormRuleImportRewrite    = "NORM-005"
	NormRuleUServiceConvert  = "NORM-006"
	NormRulePGSegmentFlatten = "NORM-007"
)

var (
	// ErrExportTargetConflict 表示多个有效仓库映射到相同的 (effective_subsystem, effective_repo_dir) 导出目录。
	ErrExportTargetConflict = errors.New("目标导出目录存在全局冲突")
	// ErrIntraRepoPathConflict 表示单仓内多份源文件经裁剪重写后碰撞为同一逻辑/导出路径。
	ErrIntraRepoPathConflict = errors.New("仓内路径裁剪或重写后存在目标路径碰撞")
	// ErrGovernanceValidation 表示治理配置或正则表达式校验不通过。
	ErrGovernanceValidation = errors.New("契约治理配置校验失败")
)

var validBuiltinRuleIDs = map[string]struct{}{
	NormRuleEncodingAndEOL:   {},
	NormRuleSyntaxHeaderFix:  {},
	NormRulePackageNormalize: {},
	NormRuleDirectiveStrip:   {},
	NormRuleImportRewrite:    {},
	NormRuleUServiceConvert:  {},
	NormRulePGSegmentFlatten: {},
}

// BuiltinRuleMeta 描述内置 Stage B 清理规则元数据。
type BuiltinRuleMeta struct {
	ID             string `json:"id"`
	Code           string `json:"code"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	DefaultEnabled bool   `json:"default_enabled"`
}

// BuiltinGovernanceRules 返回所有预置内置规则元数据。
func BuiltinGovernanceRules() []BuiltinRuleMeta {
	return []BuiltinRuleMeta{
		{
			ID:             NormRuleEncodingAndEOL,
			Code:           "encoding_and_eol",
			Name:           "编码与换行符统一",
			Description:    "剥离 UTF-8 BOM 头并将 CRLF/CR 统一规范为 LF",
			DefaultEnabled: true,
		},
		{
			ID:             NormRuleDirectiveStrip,
			Code:           "nonstandard_directive_strip",
			Name:           "非标指令剥离",
			Description:    "清理 C/C++ 预处理指令（如 #include/#ifdef/#pragma）及自定义历史宏指令并保留注释",
			DefaultEnabled: true,
		},
		{
			ID:             NormRuleUServiceConvert,
			Code:           "uservice_to_proto_service",
			Name:           "uService DSL 转换",
			Description:    "注释感知状态机转换 uService/interface 为标准 proto service/rpc，提升块内 import 并注入隐式依赖",
			DefaultEnabled: true,
		},
		{
			ID:             NormRulePackageNormalize,
			Code:           "package_normalize",
			Name:           "Package 标识符规范化",
			Description:    "修正 package 声明中的连字符、斜杠或非法空白字符，并对重复 package 声明去重",
			DefaultEnabled: true,
		},
		{
			ID:             NormRuleImportRewrite,
			Code:           "import_path_rewrite",
			Name:           "Import 路径重写",
			Description:    "兼容单引号与缺失分号的 import 声明，规范化反斜杠与前导 ./ 并应用重写映射",
			DefaultEnabled: true,
		},
		{
			ID:             NormRulePGSegmentFlatten,
			Code:           "pg_segment_flatten",
			Name:           "clean 去 /pg 目录扁平化",
			Description:    "在统一坐标系中剥离独立 /pg 目录段（保护 extpg/intpg/pg.proto），使 clean/ 与 workspace/ 对齐",
			DefaultEnabled: true,
		},
		{
			ID:             NormRuleSyntaxHeaderFix,
			Code:           "syntax_header_fix",
			Name:           "Syntax 声明补齐",
			Description:    "为缺失 syntax = \"proto2\"/\"proto3\" 的存量文件按 auto/proto2/proto3 补齐语法头并维护 line_map",
			DefaultEnabled: true,
		},
	}
}

// SharedBaseSourceSpec 描述 R4 共享基座采集通道 A 的目录或仓库源声明。
type SharedBaseSourceSpec struct {
	PathHint string `json:"path_hint"`
	Priority int    `json:"priority,omitempty"`
}

// PoolReconcileConfig 控制 Stage C+ 全池协调与 R7/R8 编译自愈开关及轮数上限。
type PoolReconcileConfig struct {
	ClosureOnly                 *bool `json:"closure_only,omitempty"`
	EnableR7AutoFix             *bool `json:"enable_r7_auto_fix,omitempty"`
	MaxR7Rounds                 int   `json:"max_r7_rounds,omitempty"`
	EnableR8Quarantine          *bool `json:"enable_r8_quarantine,omitempty"`
	MaxR8Rounds                 int   `json:"max_r8_rounds,omitempty"`
	BlockOnUnresolvedConflict   *bool `json:"block_on_unresolved_conflict,omitempty"`
	EnableUniqueBasenameRewrite *bool `json:"enable_unique_basename_rewrite,omitempty"`
	PerClosureCompile           *bool `json:"per_closure_compile,omitempty"`
	EnableUnusedImportStrip     *bool `json:"enable_unused_import_strip,omitempty"`
}

// EffectivePerClosureCompile 返回是否按有向根闭包分片编译（默认 true，消除互不相关无包文件的全局符号假冲突）。
func (p PoolReconcileConfig) EffectivePerClosureCompile() bool {
	if p.PerClosureCompile == nil {
		return true
	}
	return *p.PerClosureCompile
}

// EffectiveEnableUnusedImportStrip 返回 R7 是否允许试探剥离未引用任何类型的缺失 import（默认 true）。
func (p PoolReconcileConfig) EffectiveEnableUnusedImportStrip() bool {
	if p.EnableUnusedImportStrip == nil {
		return true
	}
	return *p.EnableUnusedImportStrip
}

// EffectiveEnableUniqueBasenameRewrite 返回是否在 Stage ③ 对全池（含闭包外）缺失 import 启用受治理唯一 basename 坐标重写（默认 true）。
func (p PoolReconcileConfig) EffectiveEnableUniqueBasenameRewrite() bool {
	if p.EnableUniqueBasenameRewrite == nil {
		return true
	}
	return *p.EnableUniqueBasenameRewrite
}

// EffectiveBlockOnUnresolvedConflict 返回存在未人工裁决的内容不等价冲突时是否阻塞对应 Bundle 发布（默认 false）。
func (p PoolReconcileConfig) EffectiveBlockOnUnresolvedConflict() bool {
	if p.BlockOnUnresolvedConflict == nil {
		return false
	}
	return *p.BlockOnUnresolvedConflict
}

// EffectiveClosureOnly 返回是否仅导出与编译服务依赖闭包（默认 true）。
func (p PoolReconcileConfig) EffectiveClosureOnly() bool {
	if p.ClosureOnly == nil {
		return true
	}
	return *p.ClosureOnly
}

// EffectiveEnableR7 返回是否启用 R7 protocompile 反馈自愈（默认 true）。
func (p PoolReconcileConfig) EffectiveEnableR7() bool {
	if p.EnableR7AutoFix == nil {
		return true
	}
	return *p.EnableR7AutoFix
}

// EffectiveMaxR7Rounds 返回 R7 最大迭代轮数（默认 12）。
func (p PoolReconcileConfig) EffectiveMaxR7Rounds() int {
	if p.MaxR7Rounds <= 0 {
		return 12
	}
	return p.MaxR7Rounds
}

// EffectiveEnableR8 返回是否启用 R8 根因优先固损隔离（默认 true）。
func (p PoolReconcileConfig) EffectiveEnableR8() bool {
	if p.EnableR8Quarantine == nil {
		return true
	}
	return *p.EnableR8Quarantine
}

// EffectiveMaxR8Rounds 返回 R8 最大隔离轮数（默认 150）。
func (p PoolReconcileConfig) EffectiveMaxR8Rounds() int {
	if p.MaxR8Rounds <= 0 {
		return 150
	}
	return p.MaxR8Rounds
}

// PoolPathCandidate 描述全池去 /pg 碰撞检测的单条路径记录。
type PoolPathCandidate struct {
	RepoID        uint64 `json:"repo_id"`
	RepoName      string `json:"repo_name"`
	PreStripPath  string `json:"pre_strip_path"`
	PostStripPath string `json:"post_strip_path"`
}

// PoolStripCollision 描述去 /pg 剥离动作本身新增的跨仓路径碰撞。
type PoolStripCollision struct {
	PostStripPath string   `json:"post_strip_path"`
	PreStripPaths []string `json:"pre_strip_paths"`
	RepoIDs       []uint64 `json:"repo_ids"`
	RepoNames     []string `json:"repo_names"`
}

// RegexRewriteRule 描述单条正则表达式清洗规则。
type RegexRewriteRule struct {
	ID          string `json:"id"`
	Pattern     string `json:"pattern"`
	Replacement string `json:"replacement"`
	Multiline   bool   `json:"multiline,omitempty"`
}

// GlobalGovernanceSection 为 proto-governance/v1 的全局规则段。
type GlobalGovernanceSection struct {
	CollectGlobs          []string                           `json:"collect_globs,omitempty"`
	ExcludeSubsystems     []string                           `json:"exclude_subsystems,omitempty"`
	ExcludeRepoPatterns   []string                           `json:"exclude_repo_patterns,omitempty"`
	ExcludeGlobs          []string                           `json:"exclude_globs,omitempty"`
	EnabledRules          []string                           `json:"enabled_rules,omitempty"`
	DefaultSyntax         string                             `json:"default_syntax,omitempty"` // auto | proto2 | proto3
	StripPGSegment        *bool                              `json:"strip_pg_segment,omitempty"`
	ImplicitSymbolImports map[string]string                  `json:"implicit_symbol_imports,omitempty"`
	SharedBaseSources     []SharedBaseSourceSpec             `json:"shared_base_sources,omitempty"`
	PoolReconcile         *PoolReconcileConfig               `json:"pool_reconcile,omitempty"`
	OwnershipAttribution  *models.OwnershipAttributionConfig `json:"ownership_attribution,omitempty"`
	ImportRewrites        map[string]string                  `json:"import_rewrites,omitempty"`
	RegexRewrites         []RegexRewriteRule                 `json:"regex_rewrites,omitempty"`
}

// EffectiveOwnershipAttribution 返回带默认值的 ADR-38 归属物化与自动化治理配置。
func (g GlobalGovernanceSection) EffectiveOwnershipAttribution() models.OwnershipAttributionConfig {
	def := models.DefaultOwnershipAttributionConfig()
	if g.OwnershipAttribution == nil {
		return def
	}
	out := *g.OwnershipAttribution
	if out.ExemptGlobs == nil {
		out.ExemptGlobs = append([]string(nil), def.ExemptGlobs...)
	}
	if out.AllowRepoRootFallback == nil {
		out.AllowRepoRootFallback = def.AllowRepoRootFallback
	}
	if out.AutoClaimOnEnroll == nil {
		out.AutoClaimOnEnroll = def.AutoClaimOnEnroll
	}
	if out.AutoBindProcessHighConf == nil {
		out.AutoBindProcessHighConf = def.AutoBindProcessHighConf
	}
	if out.AutoSynthesizeSingleModuleDep == nil {
		out.AutoSynthesizeSingleModuleDep = def.AutoSynthesizeSingleModuleDep
	}
	return out
}

// EffectiveStripPGSegment 返回全池逻辑坐标系及 clean/ 默认是否去除独立 /pg 目录段（默认 true）。
func (g GlobalGovernanceSection) EffectiveStripPGSegment() bool {
	if g.StripPGSegment == nil {
		return true
	}
	return *g.StripPGSegment
}

// EffectivePoolReconcile 返回带默认值的全池协调配置。
func (g GlobalGovernanceSection) EffectivePoolReconcile() PoolReconcileConfig {
	if g.PoolReconcile == nil {
		return PoolReconcileConfig{}
	}
	return *g.PoolReconcile
}

// RepoNormalizeConfig 描述单仓级别的 Stage B 清洗规则与文件豁免/隔离清单（持久化在 contract_git_repos.repo_normalize_config_json）。
type RepoNormalizeConfig struct {
	DisableStripPGSegment bool               `json:"disable_strip_pg_segment,omitempty"`
	DisabledRules         []string           `json:"disabled_rules,omitempty"`
	RegexRewrites         []RegexRewriteRule `json:"regex_rewrites,omitempty"`
	ImportRewrites        map[string]string  `json:"import_rewrites,omitempty"`
	ExemptFiles           []string           `json:"exempt_files,omitempty"`
	QuarantinedFiles      []string           `json:"quarantined_files,omitempty"`
}

// RepoGovernanceSpec 描述单个仓库在辅助 .json 中的完整导出目录与清洗配置。
type RepoGovernanceSpec struct {
	PlatformRepoID        uint64             `json:"platform_repo_id,omitempty"`
	SyncEnabled           *bool              `json:"sync_enabled,omitempty"`
	SyncStrategy          string             `json:"sync_strategy,omitempty"`
	ExportTargetSubsystem string             `json:"export_target_subsystem,omitempty"`
	ExportTargetRepoDir   string             `json:"export_target_repo_dir,omitempty"`
	DisableStripPGSegment bool               `json:"disable_strip_pg_segment,omitempty"`
	StripPrefixes         []string           `json:"strip_prefixes,omitempty"`
	PathRewrites          map[string]string  `json:"path_rewrites,omitempty"`
	CollectGlobs          []string           `json:"collect_globs,omitempty"`
	ExcludeGlobs          []string           `json:"exclude_globs,omitempty"`
	ExtraExcludeGlobs     []string           `json:"extra_exclude_globs,omitempty"`
	DisabledRules         []string           `json:"disabled_rules,omitempty"`
	RegexRewrites         []RegexRewriteRule `json:"regex_rewrites,omitempty"`
	ImportRewrites        map[string]string  `json:"import_rewrites,omitempty"`
	ExemptFiles           []string           `json:"exempt_files,omitempty"`
	QuarantinedFiles      []string           `json:"quarantined_files,omitempty"`
}

// GovernanceConfigDoc 为 proto-governance/v1 完整双向互通配置文档。
type GovernanceConfigDoc struct {
	SchemaVersion string                        `json:"schema_version"`
	Revision      int                           `json:"revision"`
	Global        GlobalGovernanceSection       `json:"global"`
	Repos         map[string]RepoGovernanceSpec `json:"repos,omitempty"`
}

// GovernanceConfigSnapshot 为带持久化摘要的生效配置视图。
type GovernanceConfigSnapshot struct {
	Doc          GovernanceConfigDoc `json:"doc"`
	ConfigSHA256 string              `json:"config_sha256"`
	UpdatedBy    string              `json:"updated_by,omitempty"`
}

// ExportTargetCollision 描述两个仓库在 clean/ 目录树下的导出目录碰撞。
type ExportTargetCollision struct {
	TargetSubsystem string   `json:"target_subsystem"`
	TargetRepoDir   string   `json:"target_repo_dir"`
	RepoIDs         []uint64 `json:"repo_ids"`
	RepoNames       []string `json:"repo_names"`
}

// IntraRepoPathCollision 描述单仓内路径裁剪重写引发的路径碰撞。
type IntraRepoPathCollision struct {
	MappedPath  string   `json:"mapped_path"`
	SourcePaths []string `json:"source_paths"`
}

// DefaultGovernanceConfig 返回内置默认 proto-governance/v1 配置文档（ADR-28 默认开启 uService 转换与去 /pg 扁平化）。
func DefaultGovernanceConfig() GovernanceConfigDoc {
	stripPG := true
	closureOnly := true
	enableR7 := true
	enableR8 := true
	enableUniqueBase := true
	perClosure := true
	unusedStrip := true
	return GovernanceConfigDoc{
		SchemaVersion: GovernanceSchemaVersion,
		Revision:      0,
		Global: GlobalGovernanceSection{
			CollectGlobs: config.EffectiveCollectGlobs(),
			ExcludeGlobs: config.EffectiveExcludeGlobs(),
			EnabledRules: []string{
				NormRuleEncodingAndEOL,
				NormRuleDirectiveStrip,
				NormRuleUServiceConvert,
				NormRulePackageNormalize,
				NormRuleImportRewrite,
				NormRulePGSegmentFlatten,
				NormRuleSyntaxHeaderFix,
			},
			DefaultSyntax:  "auto",
			StripPGSegment: &stripPG,
			ImplicitSymbolImports: map[string]string{
				"google.protobuf.Empty": "google/protobuf/empty.proto",
				"VoidType":              "sw/pg/BasicTypeMsg.proto",
			},
			SharedBaseSources: []SharedBaseSourceSpec{},
			PoolReconcile: &PoolReconcileConfig{
				ClosureOnly:                 &closureOnly,
				EnableR7AutoFix:             &enableR7,
				MaxR7Rounds:                 12,
				EnableR8Quarantine:          &enableR8,
				MaxR8Rounds:                 150,
				EnableUniqueBasenameRewrite: &enableUniqueBase,
				PerClosureCompile:           &perClosure,
				EnableUnusedImportStrip:     &unusedStrip,
			},
			OwnershipAttribution: func() *models.OwnershipAttributionConfig {
				def := models.DefaultOwnershipAttributionConfig()
				return &def
			}(),
			ImportRewrites: map[string]string{},
			RegexRewrites:  []RegexRewriteRule{},
		},
		Repos: map[string]RepoGovernanceSpec{},
	}
}

// ProductionUServicePresetConfig 返回现网 uService + R0 分层排除 + 共享基座 + 去 /pg 扁平化推荐治理预设 (ADR-28 §3.1)。
func ProductionUServicePresetConfig() GovernanceConfigDoc {
	doc := DefaultGovernanceConfig()
	doc.Global.DefaultSyntax = "proto2"
	doc.Global.ExcludeSubsystems = []string{"3M"}
	doc.Global.ExcludeRepoPatterns = []string{}
	doc.Global.ExcludeGlobs = []string{
		"**/test/**", "**/testdata/**", "**/testbench/**", "**/lt_include/**", "**/mock/**", "**/examples/**", "**/third_party/**", "**/vendor/**",
		"**/alpha/**", "**/beta/**", "**/m1/**", "**/m2/**", "**/m3/**",
		"**/m1_alpha/**", "**/m1_beta1/**", "**/fconst/**",
	}
	doc.Global.SharedBaseSources = []SharedBaseSourceSpec{
		{PathHint: "devbench-hpmc-simulator/include", Priority: 1},
		{PathHint: "ltcommon/pg", Priority: 2},
	}
	return doc
}

// ParseRepoNormalizeConfig 安全反序列化单仓 repo_normalize_config_json。
func ParseRepoNormalizeConfig(raw datatypes.JSON) RepoNormalizeConfig {
	var out RepoNormalizeConfig
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	if out.ImportRewrites == nil {
		out.ImportRewrites = map[string]string{}
	}
	return out
}

func validateRelRewriteToken(token string, allowEmpty bool) error {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("%w: 路径规则不能为空", ErrGovernanceValidation)
	}
	if strings.ContainsRune(trimmed, 0) || strings.Contains(trimmed, "\\") {
		return fmt.Errorf("%w: 路径规则 %q 包含非法反斜杠或空字节", ErrGovernanceValidation, token)
	}
	if strings.HasPrefix(trimmed, "/") {
		return fmt.Errorf("%w: 禁止使用绝对路径前缀 %q", ErrGovernanceValidation, token)
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == ".." {
			return fmt.Errorf("%w: 禁止路径穿越片段 %q", ErrGovernanceValidation, token)
		}
	}
	return nil
}

func validateExportSegment(seg string, label string) error {
	trimmed := strings.TrimSpace(seg)
	if trimmed == "" {
		return nil
	}
	if strings.ContainsRune(trimmed, 0) || strings.Contains(trimmed, "/") || strings.Contains(trimmed, "\\") {
		return fmt.Errorf("%w: %s %q 不能包含路径分隔符", ErrGovernanceValidation, label, seg)
	}
	if trimmed == "." || trimmed == ".." || trimmed == ".versions" || trimmed == ".tmp" {
		return fmt.Errorf("%w: %s %q 为保留目录名", ErrGovernanceValidation, label, seg)
	}
	return nil
}

func validateRegexRules(rules []RegexRewriteRule) error {
	for i, r := range rules {
		if strings.TrimSpace(r.Pattern) == "" {
			return fmt.Errorf("%w: regex_rewrites[%d] pattern 不能为空", ErrGovernanceValidation, i)
		}
		if _, err := regexp.Compile(r.Pattern); err != nil {
			return fmt.Errorf("%w: regex_rewrites[%d] (%s) 正则表达式非法: %v", ErrGovernanceValidation, i, r.ID, err)
		}
	}
	return nil
}

// ValidateGovernanceConfig 严格校验 proto-governance/v1 文档 Schema、路径安全与正则合法性。
func ValidateGovernanceConfig(doc *GovernanceConfigDoc) error {
	if doc == nil {
		return fmt.Errorf("%w: 配置文档不能为空", ErrGovernanceValidation)
	}
	if strings.TrimSpace(doc.SchemaVersion) != GovernanceSchemaVersion {
		return fmt.Errorf("%w: schema_version 必须为 %s", ErrGovernanceValidation, GovernanceSchemaVersion)
	}
	syn := strings.TrimSpace(doc.Global.DefaultSyntax)
	if syn == "" {
		doc.Global.DefaultSyntax = "auto"
	} else if syn != "auto" && syn != "proto2" && syn != "proto3" {
		return fmt.Errorf("%w: global.default_syntax 仅支持 auto、proto2 或 proto3", ErrGovernanceValidation)
	}

	for sym, imp := range doc.Global.ImplicitSymbolImports {
		if strings.TrimSpace(sym) == "" {
			return fmt.Errorf("%w: implicit_symbol_imports symbol key 不能为空", ErrGovernanceValidation)
		}
		if err := validateRelRewriteToken(imp, false); err != nil {
			return err
		}
	}
	for _, sb := range doc.Global.SharedBaseSources {
		if err := validateRelRewriteToken(sb.PathHint, false); err != nil {
			return err
		}
	}
	for _, pat := range doc.Global.ExcludeRepoPatterns {
		if strings.TrimSpace(pat) == "" {
			return fmt.Errorf("%w: exclude_repo_patterns 项不能为空", ErrGovernanceValidation)
		}
		if _, err := regexp.Compile(pat); err != nil {
			return fmt.Errorf("%w: exclude_repo_patterns %q 正则非法: %v", ErrGovernanceValidation, pat, err)
		}
	}
	if doc.Global.PoolReconcile != nil {
		if doc.Global.PoolReconcile.MaxR7Rounds < 0 || doc.Global.PoolReconcile.MaxR7Rounds > 100 {
			return fmt.Errorf("%w: pool_reconcile.max_r7_rounds 范围须在 [0, 100]", ErrGovernanceValidation)
		}
		if doc.Global.PoolReconcile.MaxR8Rounds < 0 || doc.Global.PoolReconcile.MaxR8Rounds > 1000 {
			return fmt.Errorf("%w: pool_reconcile.max_r8_rounds 范围须在 [0, 1000]", ErrGovernanceValidation)
		}
	}
	if doc.Global.OwnershipAttribution != nil {
		for _, g := range doc.Global.OwnershipAttribution.ExemptGlobs {
			if err := validateRelRewriteToken(g, false); err != nil {
				return fmt.Errorf("%w: ownership_attribution.exempt_globs 非法路径模式 %q", ErrGovernanceValidation, g)
			}
		}
	}

	for _, id := range doc.Global.EnabledRules {
		if _, ok := validBuiltinRuleIDs[strings.TrimSpace(id)]; !ok {
			return fmt.Errorf("%w: 未知内置规则 ID %q", ErrGovernanceValidation, id)
		}
	}
	if err := validateRegexRules(doc.Global.RegexRewrites); err != nil {
		return err
	}
	for from, to := range doc.Global.ImportRewrites {
		if err := validateRelRewriteToken(from, false); err != nil {
			return err
		}
		if err := validateRelRewriteToken(to, false); err != nil {
			return err
		}
	}

	for key, spec := range doc.Repos {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("%w: repos map key 不能为空", ErrGovernanceValidation)
		}
		if spec.SyncStrategy != "" && spec.SyncStrategy != models.GitSyncStrategyLocalCacheOnly && spec.SyncStrategy != models.GitSyncStrategyFetchAndRead {
			return fmt.Errorf("%w: repos[%s].sync_strategy 非法: %q", ErrGovernanceValidation, key, spec.SyncStrategy)
		}
		if err := validateExportSegment(spec.ExportTargetSubsystem, "export_target_subsystem"); err != nil {
			return err
		}
		if err := validateExportSegment(spec.ExportTargetRepoDir, "export_target_repo_dir"); err != nil {
			return err
		}
		for _, pfx := range spec.StripPrefixes {
			if err := validateRelRewriteToken(pfx, false); err != nil {
				return err
			}
		}
		for from, to := range spec.PathRewrites {
			if err := validateRelRewriteToken(from, false); err != nil {
				return err
			}
			if err := validateRelRewriteToken(to, true); err != nil {
				return err
			}
		}
		for _, rid := range spec.DisabledRules {
			if _, ok := validBuiltinRuleIDs[strings.TrimSpace(rid)]; !ok {
				return fmt.Errorf("%w: repos[%s].disabled_rules 包含未知规则 ID %q", ErrGovernanceValidation, key, rid)
			}
		}
		if err := validateRegexRules(spec.RegexRewrites); err != nil {
			return err
		}
		for from, to := range spec.ImportRewrites {
			if err := validateRelRewriteToken(from, false); err != nil {
				return err
			}
			if err := validateRelRewriteToken(to, false); err != nil {
				return err
			}
		}
		for _, f := range spec.ExemptFiles {
			if err := validateRelRewriteToken(f, false); err != nil {
				return err
			}
		}
		for _, f := range spec.QuarantinedFiles {
			if err := validateRelRewriteToken(f, false); err != nil {
				return err
			}
		}
	}
	return nil
}

// MarshalGovernanceConfigCanonical 生成确定性 JSON 字节及 SHA-256 摘要，保证增量缓存键稳定。
func MarshalGovernanceConfigCanonical(doc GovernanceConfigDoc) ([]byte, string, error) {
	if doc.SchemaVersion == "" {
		doc.SchemaVersion = GovernanceSchemaVersion
	}
	if doc.Global.DefaultSyntax == "" {
		doc.Global.DefaultSyntax = "auto"
	}
	if doc.Global.StripPGSegment == nil {
		stripPG := true
		doc.Global.StripPGSegment = &stripPG
	}
	if doc.Global.ImportRewrites == nil {
		doc.Global.ImportRewrites = map[string]string{}
	}
	if doc.Repos == nil {
		doc.Repos = map[string]RepoGovernanceSpec{}
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:]), nil
}
