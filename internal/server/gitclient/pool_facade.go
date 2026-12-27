package gitclient

import (
	"context"

	"code-contract/internal/server/gitclient/pool"
	"code-contract/models"

	"gorm.io/gorm"
)

// pool 子包类型与入口门面，保持对外兼容并允许调用方按子域直接导入 internal/server/gitclient/pool。
type (
	PoolFileInput              = pool.PoolFileInput
	PoolFileState              = pool.PoolFileState
	PoolReconcileOptions       = pool.PoolReconcileOptions
	PoolReconcileProgressEvent = pool.PoolReconcileProgressEvent
	PoolConflictCandidate      = pool.PoolConflictCandidate
	PoolConflictEntry          = pool.PoolConflictEntry
	PoolHarvestedEntry         = pool.PoolHarvestedEntry
	PoolAutoFixEntry           = pool.PoolAutoFixEntry
	PoolQuarantinedEntry       = pool.PoolQuarantinedEntry
	PoolRevivedEntry           = pool.PoolRevivedEntry
	PoolAliasEntry             = pool.PoolAliasEntry
	PoolReconcileStats         = pool.PoolReconcileStats
	PoolReconcileReport        = pool.PoolReconcileReport
	PoolReconcileOutput        = pool.PoolReconcileOutput
	SharedBaseSourceCandidate  = pool.SharedBaseSourceCandidate
	SharedBaseMemoryIndex      = pool.SharedBaseMemoryIndex
	PassiveRepoHarvester       = pool.PassiveRepoHarvester
	ProtoMetaManifest          = pool.ProtoMetaManifest
	NormalizeReportEntry       = pool.NormalizeReportEntry
	NormalizeReportManifest    = pool.NormalizeReportManifest
	ProtoTreeManager           = pool.ProtoTreeManager
)

const (
	TreeKindRaw                    = pool.TreeKindRaw
	TreeKindClean                  = pool.TreeKindClean
	TreeKindWorkspace              = pool.TreeKindWorkspace
	SystemSharedBasePlatformRepoID = pool.SystemSharedBasePlatformRepoID
	SystemSharedBaseRepoName       = pool.SystemSharedBaseRepoName
	SystemSharedBaseBundleName     = pool.SystemSharedBaseBundleName
	SystemSharedBaseSchemaName     = pool.SystemSharedBaseSchemaName
)

func ReconcilePoolInMemory(ctx context.Context, inputs []PoolFileInput, opts PoolReconcileOptions) (*PoolReconcileOutput, error) {
	return pool.ReconcilePoolInMemory(ctx, inputs, opts)
}

func RunPoolReconcile(ctx context.Context, db *gorm.DB, opts PoolReconcileOptions) (*models.ProtoPoolReconcileRun, *PoolReconcileReport, error) {
	return pool.RunPoolReconcile(ctx, db, opts)
}

func ComputePoolInputFingerprint(ctx context.Context, db *gorm.DB, productID ...uint) (string, error) {
	return pool.ComputePoolInputFingerprint(ctx, db, productID...)
}

func PopulateQuarantinedReasonsZH(report *PoolReconcileReport) {
	pool.PopulateQuarantinedReasonsZH(report)
}

func BuildSharedBaseMemoryIndex(ctx context.Context, specs []SharedBaseSourceSpec, fallbackCodesDir string, govDoc *GovernanceConfigDoc, pinned ...models.GitRepo) (*SharedBaseMemoryIndex, error) {
	return pool.BuildSharedBaseMemoryIndex(ctx, specs, fallbackCodesDir, govDoc, pinned...)
}

func EnsureSystemSharedBaseRepoAndBundle(ctx context.Context, db *gorm.DB, productID uint) (*models.GitRepo, *models.GitProtoBundle, error) {
	return pool.EnsureSystemSharedBaseRepoAndBundle(ctx, db, productID)
}

func NewPassiveRepoHarvester(codesDir string, repos []models.GitRepo, govDoc *GovernanceConfigDoc) *PassiveRepoHarvester {
	return pool.NewPassiveRepoHarvester(codesDir, repos, govDoc)
}

func NewPassiveRepoHarvesterFromDirs(dirs map[string]string, govDoc *GovernanceConfigDoc) *PassiveRepoHarvester {
	return pool.NewPassiveRepoHarvesterFromDirs(dirs, govDoc)
}

func NewProtoTreeManager(protosDir string) *ProtoTreeManager {
	return pool.NewProtoTreeManager(protosDir)
}

func NewProtoTreeManagerForProduct(protosDir string, productID uint) *ProtoTreeManager {
	return pool.NewProtoTreeManagerForProduct(protosDir, productID)
}

func loadPlatformRepoMetaMap(db *gorm.DB, repos []models.GitRepo) map[uint64]models.Repository {
	return pool.LoadPlatformRepoMetaMap(db, repos)
}

func syncR3WinnersToImportOwners(ctx context.Context, tx *gorm.DB, out *PoolReconcileOutput) error {
	return pool.SyncR3WinnersToImportOwners(ctx, tx, out)
}
