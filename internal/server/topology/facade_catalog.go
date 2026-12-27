package topology

import (
	"code-contract/internal/server/topology/catalog"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"context"
	"gorm.io/gorm"
)

type (
	CSGReconcileState          = catalog.CSGReconcileState
	CSGReconcileSummary        = catalog.CSGReconcileSummary
	CSGTopologyReconcileResp   = catalog.CSGTopologyReconcileResp
	CatalogCorrelateResult     = catalog.CatalogCorrelateResult
	CatalogGoldenCoverage      = catalog.CatalogGoldenCoverage
	catalogGoldenCoverage      = catalog.CatalogGoldenCoverage
	CatalogServicesQuery       = catalog.CatalogServicesQuery
	CatalogServicesResponseDTO = catalog.CatalogServicesResponseDTO
	ClaimableProtoServiceDTO   = catalog.ClaimableProtoServiceDTO
	ClaimedModuleDTO           = catalog.ClaimedModuleDTO
	FiveStateRadarDTO          = catalog.FiveStateRadarDTO
	ProtoMatchIndex            = catalog.ProtoMatchIndex
	ProtoMatchResult           = catalog.ProtoMatchResult
	ProtoMatchSupplyHint       = catalog.ProtoMatchSupplyHint
	ProtoServiceOwnershipMeta  = catalog.ProtoServiceOwnershipMeta
	ReconciledCSGService       = catalog.ReconciledCSGService
	ReconciledCSGSubscription  = catalog.ReconciledCSGSubscription
	UnifiedServiceCatalogDTO   = catalog.UnifiedServiceCatalogDTO
)

const (
	CSGReconcileMatched                  = catalog.CSGReconcileMatched
	CSGReconcileMissingInLive            = catalog.CSGReconcileMissingInLive
	CSGReconcileUndeclared               = catalog.CSGReconcileUndeclared
	DisambiguationSourceSupplyHintModule = catalog.DisambiguationSourceSupplyHintModule
	DisambiguationSourceSupplyHintRepo   = catalog.DisambiguationSourceSupplyHintRepo
	RadarStateHealthy                    = catalog.RadarStateHealthy
	RadarStatePhantomProto               = catalog.RadarStatePhantomProto
	RadarStatePlacementDrift             = catalog.RadarStatePlacementDrift
	RadarStateShadowLive                 = catalog.RadarStateShadowLive
	RadarStateUnclaimedOrphan            = catalog.RadarStateUnclaimedOrphan
	RadarStateVanishedClaimed            = catalog.RadarStateVanishedClaimed
)

var (
	ErrCatalogForbidden   = catalog.ErrCatalogForbidden
	ErrInvalidGroupTarget = catalog.ErrInvalidGroupTarget
)

func BuildProductProtoMatchIndexWithOwnership(ctx context.Context, db *gorm.DB, productID uint, activeOps []models.ProtoOperation) (*catalog.ProtoMatchIndex, map[string]catalog.ProtoServiceOwnershipMeta, error) {
	return catalog.BuildProductProtoMatchIndexWithOwnership(ctx, db, productID, activeOps)
}

func BuildProtoMatchIndex(activeOps []models.ProtoOperation) *catalog.ProtoMatchIndex {
	return catalog.BuildProtoMatchIndex(activeOps)
}

func aggregateCatalogGoldenCoverage(ctx context.Context, db *gorm.DB, productID uint) (map[string]*catalogGoldenCoverage, error) {
	return catalog.AggregateCatalogGoldenCoverage(ctx, db, productID)
}

func lookupCatalogServiceCoverage(covMap map[string]*catalogGoldenCoverage, protoServiceName, serviceName string) (*catalogGoldenCoverage, bool) {
	return catalog.LookupCatalogServiceCoverage(covMap, protoServiceName, serviceName)
}

func BuildProtoMatchIndexWithOwnership(activeOps []models.ProtoOperation, ownershipByService map[string]catalog.ProtoServiceOwnershipMeta) *catalog.ProtoMatchIndex {
	return catalog.BuildProtoMatchIndexWithOwnership(activeOps, ownershipByService)
}

func ComputeFiveStateRadarForProduct(ctx context.Context, db *gorm.DB, productID uint) (*catalog.FiveStateRadarDTO, error) {
	return catalog.ComputeFiveStateRadarForProduct(ctx, db, productID)
}

func ConfirmCatalogServiceProtoForProduct(ctx context.Context, db *gorm.DB, productID uint, serviceID uint64, protoServiceName string, userID uint, isAdmin bool) (*models.ModuleService, string, error) {
	return catalog.ConfirmCatalogServiceProtoForProduct(ctx, db, productID, serviceID, protoServiceName, userID, isAdmin)
}

func ExpandProtoToRuntimeServiceNamesForProduct(ctx context.Context, db *gorm.DB, productID uint, rawName string) ([]string, error) {
	return catalog.ExpandProtoToRuntimeServiceNamesForProduct(ctx, db, productID, rawName)
}

func ListClaimableProtoServices(db *gorm.DB, productID ...uint) ([]catalog.ClaimableProtoServiceDTO, error) {
	return catalog.ListClaimableProtoServices(db, productID...)
}

func ListUnifiedCatalogServices(ctx context.Context, db *gorm.DB, q catalog.CatalogServicesQuery, userID uint, isAdmin bool) (*catalog.CatalogServicesResponseDTO, error) {
	return catalog.ListUnifiedCatalogServices(ctx, db, q, userID, isAdmin)
}

func LookupProtoFileForOp(pfLookup map[string]models.ProtoFile, gitRepoID uint64, protoFile string) (models.ProtoFile, bool) {
	return catalog.LookupProtoFileForOp(pfLookup, gitRepoID, protoFile)
}

func ReconcileLiveCSGWithSSOT(db *gorm.DB, agentID uint64, live *agentproto.CSGTopologyReport) (*catalog.CSGTopologyReconcileResp, error) {
	return catalog.ReconcileLiveCSGWithSSOT(db, agentID, live)
}
