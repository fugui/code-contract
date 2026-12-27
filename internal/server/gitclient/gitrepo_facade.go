package gitclient

import (
	"context"
	"net/http"
	"time"

	"code-contract/config"
	"code-contract/internal/server/gitclient/gitrepo"
	"code-contract/internal/server/security"
	"code-contract/models"

	"gorm.io/gorm"
)

// gitrepo 子包类型与入口门面，保持对外兼容并允许调用方按子域直接导入 internal/server/gitclient/gitrepo。
type (
	PipelineLock         = gitrepo.PipelineLock
	PipelineLockHolder   = gitrepo.PipelineLockHolder
	PipelineLockError    = gitrepo.PipelineLockError
	RemoteProtoFile      = gitrepo.RemoteProtoFile
	RemoteCommitSnapshot = gitrepo.RemoteCommitSnapshot
	restRepoCoords       = gitrepo.RESTRepoCoords
)

const UnassignedSubsystemSlug = gitrepo.UnassignedSubsystemSlug

var (
	ErrPipelineLocked      = gitrepo.ErrPipelineLocked
	ErrRESTFallbackAllowed = gitrepo.ErrRESTFallbackAllowed
	ErrRefConflict         = gitrepo.ErrRefConflict
	ErrGitRepoNotFound     = gitrepo.ErrGitRepoNotFound
	ErrGitBundleNotFound   = gitrepo.ErrGitBundleNotFound
)

func TryAcquirePipelineLock(ctx context.Context, db *gorm.DB, holder PipelineLockHolder) (*PipelineLock, error) {
	return gitrepo.TryAcquirePipelineLock(ctx, db, holder)
}

func AcquirePipelineLockWithTimeout(ctx context.Context, db *gorm.DB, holder PipelineLockHolder, timeout time.Duration) (*PipelineLock, error) {
	return gitrepo.AcquirePipelineLockWithTimeout(ctx, db, holder, timeout)
}

func GetActivePipelineLockHolder(productID ...uint) *PipelineLockHolder {
	return gitrepo.GetActivePipelineLockHolder(productID...)
}

func SetActivePipelineLockJobID(jobID uint64, productID ...uint) {
	gitrepo.SetActivePipelineLockJobID(jobID, productID...)
}

func parseRESTRepoCoords(repo *models.GitRepo) (*restRepoCoords, error) {
	return gitrepo.ParseRESTRepoCoords(repo)
}

func newGuardedHTTPClient(dialer *security.SafeDialer, timeout time.Duration) *http.Client {
	return gitrepo.NewGuardedHTTPClient(dialer, timeout)
}

func fetchViaRESTAPI(ctx context.Context, dialer *security.SafeDialer, repo *models.GitRepo, branch, credPlain, lastCommit string) (*RemoteCommitSnapshot, error) {
	return gitrepo.FetchViaRESTAPI(ctx, dialer, repo, branch, credPlain, lastCommit)
}

func listBranchesViaREST(ctx context.Context, dialer *security.SafeDialer, repo *models.GitRepo, credPlain string) ([]string, error) {
	return gitrepo.ListBranchesViaREST(ctx, dialer, repo, credPlain)
}

func applyGitRepoProductFilter(q *gorm.DB, alias string, productID uint) *gorm.DB {
	return gitrepo.ApplyGitRepoProductFilter(q, alias, productID)
}

func ResolveProductProtosDir(cfg *config.Config, productID uint) string {
	return gitrepo.ResolveProductProtosDir(cfg, productID)
}

func NormalizeSlug(raw string, used map[string]string, stableKey string, isSubsystem bool) string {
	return gitrepo.NormalizeSlug(raw, used, stableKey, isSubsystem)
}

func nonNilStringsSlice(in []string) []string {
	return gitrepo.NonNilStringsSlice(in)
}

func countNormalizedLines(content string) int {
	return gitrepo.CountNormalizedLines(content)
}

func shortCommitTag(commitSHA string) string {
	return gitrepo.ShortCommitTag(commitSHA)
}

func SanitizeSubdirPath(raw string) (string, error) {
	return gitrepo.SanitizeSubdirPath(raw)
}

func upsertCurrentProtoFileVersion(tx *gorm.DB, cur *models.ProtoFile, next models.ProtoFileVersion) (models.ProtoFileVersion, int, error) {
	return gitrepo.UpsertCurrentProtoFileVersion(tx, cur, next)
}

func matchCollectGlobsStrict(globs []string, relPath string) bool {
	return gitrepo.MatchCollectGlobsStrict(globs, relPath)
}

func matchAnyDoublestar(globs []string, relPath string) bool {
	return gitrepo.MatchAnyDoublestar(globs, relPath)
}

func matchAnyProtoGlob(globs []string, relPath string) bool {
	return gitrepo.MatchAnyProtoGlob(globs, relPath)
}

func parseProtoPackageName(content string) string {
	return gitrepo.ParseProtoPackageName(content)
}

func loadOutboundTrustedCIDRs(db *gorm.DB) string {
	return gitrepo.LoadOutboundTrustedCIDRs(db)
}

func AlignPlatformRepositories(ctx context.Context, db *gorm.DB) (int, int, int, error) {
	return gitrepo.AlignPlatformRepositories(ctx, db)
}

func AlignProductRepositories(ctx context.Context, db *gorm.DB, productID uint) (int, int, int, error) {
	return gitrepo.AlignProductRepositories(ctx, db, productID)
}

func SyncExistingRepoOwnershipFromPlatform(ctx context.Context, db *gorm.DB, productID uint) (int, error) {
	return gitrepo.SyncExistingRepoOwnershipFromPlatform(ctx, db, productID)
}

func ResolveEffectiveRepoLocalPath(repo *models.GitRepo, codesDir string, sharedWriteEnabled bool) (string, string, error) {
	return gitrepo.ResolveEffectiveRepoLocalPath(repo, codesDir, sharedWriteEnabled)
}

func ResolveEffectiveRepoLocalPathWithPolicy(repo *models.GitRepo, codesDir, cachePolicy string, sharedWriteEnabled bool) (string, string, error) {
	return gitrepo.ResolveEffectiveRepoLocalPathWithPolicy(repo, codesDir, cachePolicy, sharedWriteEnabled)
}
