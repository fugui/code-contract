package gitclient

import (
	"context"

	"code-contract/internal/server/gitclient/normalize"
	"code-contract/models"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// normalize 子包类型与函数门面，保持对外兼容并允许调用方按子域直接导入 internal/server/gitclient/normalize。
type (
	NormalizeInput               = normalize.NormalizeInput
	NormalizeDiagnostic          = normalize.NormalizeDiagnostic
	NormalizedFileResult         = normalize.NormalizedFileResult
	NormalizeOutput              = normalize.NormalizeOutput
	Normalizer                   = normalize.Normalizer
	PassthroughNormalizer        = normalize.PassthroughNormalizer
	ParsedProtoSymbol            = normalize.ParsedProtoSymbol
	SyntaxGateResult             = normalize.SyntaxGateResult
	RuleBasedNormalizer          = normalize.RuleBasedNormalizer
	BuiltinRuleMeta              = normalize.BuiltinRuleMeta
	SharedBaseSourceSpec         = normalize.SharedBaseSourceSpec
	PoolReconcileConfig          = normalize.PoolReconcileConfig
	PoolPathCandidate            = normalize.PoolPathCandidate
	PoolStripCollision           = normalize.PoolStripCollision
	RegexRewriteRule             = normalize.RegexRewriteRule
	GlobalGovernanceSection      = normalize.GlobalGovernanceSection
	RepoNormalizeConfig          = normalize.RepoNormalizeConfig
	RepoGovernanceSpec           = normalize.RepoGovernanceSpec
	GovernanceConfigDoc          = normalize.GovernanceConfigDoc
	GovernanceConfigSnapshot     = normalize.GovernanceConfigSnapshot
	ExportTargetCollision        = normalize.ExportTargetCollision
	IntraRepoPathCollision       = normalize.IntraRepoPathCollision
	RepoGovernanceDryRunResult   = normalize.RepoGovernanceDryRunResult
	GlobalGovernanceDryRunResult = normalize.GlobalGovernanceDryRunResult
)

const (
	GovernanceSchemaVersion   = normalize.GovernanceSchemaVersion
	NormRuleEncodingAndEOL    = normalize.NormRuleEncodingAndEOL
	NormRuleSyntaxHeaderFix   = normalize.NormRuleSyntaxHeaderFix
	NormRulePackageNormalize  = normalize.NormRulePackageNormalize
	NormRuleDirectiveStrip    = normalize.NormRuleDirectiveStrip
	NormRuleImportRewrite     = normalize.NormRuleImportRewrite
	NormRuleUServiceConvert   = normalize.NormRuleUServiceConvert
	NormRulePGSegmentFlatten  = normalize.NormRulePGSegmentFlatten
	ruleNormalizerBaseVersion = normalize.RuleNormalizerBaseVersion
)

var (
	ErrGovernanceValidation  = normalize.ErrGovernanceValidation
	ErrExportTargetConflict  = normalize.ErrExportTargetConflict
	ErrIntraRepoPathConflict = normalize.ErrIntraRepoPathConflict
	importStmtRegex          = normalize.ImportStmtRegex
)

func NewPassthroughNormalizer() *PassthroughNormalizer { return normalize.NewPassthroughNormalizer() }
func EffectiveNormalizerVersion(n Normalizer, auxJSON []byte) string {
	return normalize.EffectiveNormalizerVersion(n, auxJSON)
}
func ParseProtoSyntaxOnly(filename string, content []byte) SyntaxGateResult {
	return normalize.ParseProtoSyntaxOnly(filename, content)
}
func NewRuleBasedNormalizer(cfg *GovernanceConfigDoc) *RuleBasedNormalizer {
	return normalize.NewRuleBasedNormalizer(cfg)
}
func BuiltinGovernanceRules() []BuiltinRuleMeta    { return normalize.BuiltinGovernanceRules() }
func DefaultGovernanceConfig() GovernanceConfigDoc { return normalize.DefaultGovernanceConfig() }
func ProductionUServicePresetConfig() GovernanceConfigDoc {
	return normalize.ProductionUServicePresetConfig()
}
func ParseRepoNormalizeConfig(raw datatypes.JSON) RepoNormalizeConfig {
	return normalize.ParseRepoNormalizeConfig(raw)
}
func ValidateGovernanceConfig(doc *GovernanceConfigDoc) error {
	return normalize.ValidateGovernanceConfig(doc)
}
func MarshalGovernanceConfigCanonical(doc GovernanceConfigDoc) ([]byte, string, error) {
	return normalize.MarshalGovernanceConfigCanonical(doc)
}
func ResolveEffectiveExportTarget(repo models.GitRepo, override *RepoGovernanceSpec) (string, string) {
	return normalize.ResolveEffectiveExportTarget(repo, override)
}
func CheckGlobalExportTargetCollisions(ctx context.Context, db *gorm.DB, proposed map[uint64]*RepoGovernanceSpec, productID ...uint) ([]ExportTargetCollision, error) {
	return normalize.CheckGlobalExportTargetCollisions(ctx, db, proposed, productID...)
}
func IsWellKnownProtoImport(relPath string) bool { return normalize.IsWellKnownProtoImport(relPath) }
func ResolveWellKnownBareProtoImport(relPath string) (string, bool) {
	return normalize.ResolveWellKnownBareProtoImport(relPath)
}
func StripPGPathSegment(relPath string) string { return normalize.StripPGPathSegment(relPath) }
func NormalizeLogicalPath(relPath string, stripPG bool) string {
	return normalize.NormalizeLogicalPath(relPath, stripPG)
}
func ShouldExcludeRepoByR0(subsystem, repoName string, global GlobalGovernanceSection) bool {
	return normalize.ShouldExcludeRepoByR0(subsystem, repoName, global)
}
func CheckPoolStripPGCollisions(candidates []PoolPathCandidate) []PoolStripCollision {
	return normalize.CheckPoolStripPGCollisions(candidates)
}
func ApplyIntraRepoPathMapping(repoRelPath string, stripPrefixes []string, pathRewrites map[string]string) (string, error) {
	return normalize.ApplyIntraRepoPathMapping(repoRelPath, stripPrefixes, pathRewrites)
}
func ApplyIntraRepoPathMappingWithPG(repoRelPath string, stripPrefixes []string, pathRewrites map[string]string, stripPG bool) (string, error) {
	return normalize.ApplyIntraRepoPathMappingWithPG(repoRelPath, stripPrefixes, pathRewrites, stripPG)
}
func MapAndValidateIntraRepoPaths(repoRelPaths []string, stripPrefixes []string, pathRewrites map[string]string) (map[string]string, []IntraRepoPathCollision, error) {
	return normalize.MapAndValidateIntraRepoPaths(repoRelPaths, stripPrefixes, pathRewrites)
}
func MapAndValidateIntraRepoPathsWithPG(repoRelPaths []string, stripPrefixes []string, pathRewrites map[string]string, stripPG bool) (map[string]string, []IntraRepoPathCollision, error) {
	return normalize.MapAndValidateIntraRepoPathsWithPG(repoRelPaths, stripPrefixes, pathRewrites, stripPG)
}
func MergeRepoGovernanceSpecFromModel(repo models.GitRepo) (RepoGovernanceSpec, bool) {
	return normalize.MergeRepoGovernanceSpecFromModel(repo)
}
func BuildEffectiveRepoAuxJSON(repo models.GitRepo, globalCfg *GovernanceConfigDoc) []byte {
	return normalize.BuildEffectiveRepoAuxJSON(repo, globalCfg)
}
func ExpectedRepoNormalizerVersion(repo models.GitRepo, globalCfg *GovernanceConfigDoc) string {
	return normalize.ExpectedRepoNormalizerVersion(repo, globalCfg)
}
func LoadActiveGovernanceConfig(ctx context.Context, db *gorm.DB) (*GovernanceConfigSnapshot, error) {
	return normalize.LoadActiveGovernanceConfig(ctx, db)
}
func LoadActiveGovernanceConfigForProduct(ctx context.Context, db *gorm.DB, productID uint) (*GovernanceConfigSnapshot, error) {
	return normalize.LoadActiveGovernanceConfigForProduct(ctx, db, productID)
}
func SaveGovernanceConfigForProduct(ctx context.Context, db *gorm.DB, productID uint, doc GovernanceConfigDoc, updatedBy string) (*GovernanceConfigSnapshot, []models.GitRepo, []ExportTargetCollision, error) {
	return normalize.SaveGovernanceConfigForProduct(ctx, db, productID, doc, updatedBy)
}
func DryRunRepoGovernance(ctx context.Context, db *gorm.DB, repo models.GitRepo, repoOverride *RepoGovernanceSpec, globalCfg *GovernanceConfigDoc) (*RepoGovernanceDryRunResult, error) {
	return normalize.DryRunRepoGovernance(ctx, db, repo, repoOverride, globalCfg)
}
func stripLineCommentsAndTrackBlock(line string, inBlock bool) (string, bool) {
	return normalize.StripLineCommentsAndTrackBlock(line, inBlock)
}

func LoadCollectionScope(ctx context.Context, db *gorm.DB, productID uint) (models.ProductRepositories, error) {
	return normalize.LoadCollectionScope(ctx, db, productID)
}

func filterPoolRepos(ctx context.Context, db *gorm.DB, productID uint, repos []models.GitRepo) error {
	return normalize.FilterPoolRepos(ctx, db, productID, repos)
}
