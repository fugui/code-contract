package gitclient

import (
	"context"

	"code-contract/internal/server/decoder"
	"code-contract/internal/server/gitclient/mrgate"
	"code-contract/internal/server/hub"
	"code-contract/models"

	"gorm.io/gorm"
)

// mrgate 子包类型与函数门面，保持对外兼容并允许调用方按子域直接导入 internal/server/gitclient/mrgate。
type (
	MRPatchFile        = mrgate.MRPatchFile
	MRNormalizeReport  = mrgate.MRNormalizeReport
	MRExecuteInput     = mrgate.MRExecuteInput
	MRGateRunner       = mrgate.MRGateRunner
	MRLiveImpactItem   = mrgate.MRLiveImpactItem
	BreakingAttributor = mrgate.BreakingAttributor
)

const (
	MRChangeAdded    = mrgate.MRChangeAdded
	MRChangeModified = mrgate.MRChangeModified
	MRChangeDeleted  = mrgate.MRChangeDeleted
	MRChangeRenamed  = mrgate.MRChangeRenamed
)

var (
	ErrMRNormalizeFailed                = mrgate.ErrMRNormalizeFailed
	ErrMRCheckRunNotFound               = mrgate.ErrMRCheckRunNotFound
	ErrMROverrideForbiddenCompileFailed = mrgate.ErrMROverrideForbiddenCompileFailed
	ErrMROverrideInvalidState           = mrgate.ErrMROverrideInvalidState
)

func MatchBundleForRepoPath(bundle *models.GitProtoBundle, rawRepoPath string) (string, bool, error) {
	return mrgate.MatchBundleForRepoPath(bundle, rawRepoPath)
}

func FilterAffectedBundles(bundles []models.GitProtoBundle, patches []MRPatchFile) ([]models.GitProtoBundle, error) {
	return mrgate.FilterAffectedBundles(bundles, patches)
}

func BuildMRVirtualTree(db *gorm.DB, bundle *models.GitProtoBundle, patchFiles []MRPatchFile) (map[string]string, []string, error) {
	return mrgate.BuildMRVirtualTree(db, bundle, patchFiles)
}

func NormalizeAndValidateMRTree(ctx context.Context, repo *models.GitRepo, bundle *models.GitProtoBundle, virtualTree map[string]string, affectedRelPaths []string, norm Normalizer, auxConfigJSON []byte) (*MRNormalizeReport, error) {
	return mrgate.NormalizeAndValidateMRTree(ctx, repo, bundle, virtualTree, affectedRelPaths, norm, auxConfigJSON)
}

func NewMRGateRunner(db *gorm.DB, reg *decoder.Registry, broadcaster hub.EventBroadcaster) *MRGateRunner {
	return mrgate.NewMRGateRunner(db, reg, broadcaster)
}

func NewBreakingAttributor(db *gorm.DB, codesDir string, sharedWriteEnabled bool) *BreakingAttributor {
	return mrgate.NewBreakingAttributor(db, codesDir, sharedWriteEnabled)
}
