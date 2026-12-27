package topology

import (
	"code-contract/internal/server/topology/archsnap"
	"code-contract/internal/server/topology/catalog"
	"code-contract/internal/server/topology/governance"
	"code-contract/models"
	"context"
	"gorm.io/gorm"
)

type (
	ArchElementSyncReconciler         = governance.ArchElementSyncReconciler
	ArchInboxResponseDTO              = governance.ArchInboxResponseDTO
	ArchReconcileSummary              = governance.ArchReconcileSummary
	AttachExclusiveToContractInput    = governance.AttachExclusiveToContractInput
	AutoClaimResult                   = governance.AutoClaimResult
	AutoConvergeBindingsResult        = governance.AutoConvergeBindingsResult
	AutoSynthesizeDepsResult          = governance.AutoSynthesizeDepsResult
	BatchCreateBindingsResult         = governance.BatchCreateBindingsResult
	BindingDTO                        = governance.BindingDTO
	BindingQuery                      = governance.BindingQuery
	BindingRecommendationQuery        = governance.BindingRecommendationQuery
	BindingRecommendationsResponseDTO = governance.BindingRecommendationsResponseDTO
	CandidateConsumerModuleDTO        = governance.CandidateConsumerModuleDTO
	ClaimItem                         = governance.ClaimItem
	ClaimMultiInstanceInput           = governance.ClaimMultiInstanceInput
	ClaimMultiInstanceItem            = governance.ClaimMultiInstanceItem
	ClaimMultiInstanceResult          = governance.ClaimMultiInstanceResult
	ClaimPlacementMismatchError       = governance.ClaimPlacementMismatchError
	ClaimResult                       = governance.ClaimResult
	CleanupModuleResult               = governance.CleanupModuleResult
	ConfirmRecommendationItem         = governance.ConfirmRecommendationItem
	ConfirmRecommendationsResult      = governance.ConfirmRecommendationsResult
	ContractDispatchConsumerDTO       = governance.ContractDispatchConsumerDTO
	ContractImplementationDTO         = governance.ContractImplementationDTO
	ContractInstanceGroupDTO          = governance.ContractInstanceGroupDTO
	ContractInstanceItemDTO           = governance.ContractInstanceItemDTO
	ConvertExclusiveContractInput     = governance.ConvertExclusiveContractInput
	CreateBindingInput                = governance.CreateBindingInput
	CreateBindingResult               = governance.CreateBindingResult
	DecideInput                       = governance.DecideInput
	DecideResult                      = governance.DecideResult
	DepSuggestionDTO                  = governance.DepSuggestionDTO
	DependencyReferencedError         = governance.DependencyReferencedError
	DetachedProfileNotifier           = governance.DetachedProfileNotifier
	DuplicateSuppliesResponseDTO      = governance.DuplicateSuppliesResponseDTO
	DuplicateSupplyCandidateDTO       = governance.DuplicateSupplyCandidateDTO
	DuplicateSupplyItemDTO            = governance.DuplicateSupplyItemDTO
	DuplicateSupplyQuery              = governance.DuplicateSupplyQuery
	InboxCountsDTO                    = governance.InboxCountsDTO
	InboxPlacementDTO                 = governance.InboxPlacementDTO
	InboxProcessGroupDTO              = governance.InboxProcessGroupDTO
	InboxQuery                        = governance.InboxQuery
	InboxServiceItemDTO               = governance.InboxServiceItemDTO
	OverrideOwnershipInput            = governance.OverrideOwnershipInput
	ProcessModuleRecommendationDTO    = governance.ProcessModuleRecommendationDTO
	ProtoOwnershipGapFileDTO          = governance.ProtoOwnershipGapFileDTO
	ProtoOwnershipGapRepoDTO          = governance.ProtoOwnershipGapRepoDTO
	ProtoOwnershipGapSubsystemDTO     = governance.ProtoOwnershipGapSubsystemDTO
	ProtoOwnershipGapsQuery           = governance.ProtoOwnershipGapsQuery
	ProtoOwnershipGapsResponseDTO     = governance.ProtoOwnershipGapsResponseDTO
	ProtoOwnershipGapsSummaryDTO      = governance.ProtoOwnershipGapsSummaryDTO
	ReconcileOwnershipOptions         = governance.ReconcileOwnershipOptions
	ReconcileOwnershipResult          = governance.ReconcileOwnershipResult
	ReferencingModuleDTO              = governance.ReferencingModuleDTO
	ServiceClaimRecommendationDTO     = governance.ServiceClaimRecommendationDTO
	ServiceContractDetailDTO          = governance.ServiceContractDetailDTO
	ServiceContractFilter             = governance.ServiceContractFilter
	ServiceContractInput              = governance.ServiceContractInput
	ServiceContractListItemDTO        = governance.ServiceContractListItemDTO
	SplitImplInput                    = governance.SplitImplInput
	SplitMultiImplInput               = governance.SplitMultiImplInput
	SplitMultiImplResult              = governance.SplitMultiImplResult
	UnclaimResult                     = governance.UnclaimResult
	UpdateServiceContractInput        = governance.UpdateServiceContractInput
)

const (
	DecisionApprove                = governance.DecisionApprove
	DecisionIgnore                 = governance.DecisionIgnore
	DecisionViolation              = governance.DecisionViolation
	InboxKindDepSuggestion         = governance.InboxKindDepSuggestion
	InboxKindMultiHost             = governance.InboxKindMultiHost
	InboxKindMultiInstanceContract = governance.InboxKindMultiInstanceContract
	InboxKindPlacementDrift        = governance.InboxKindPlacementDrift
	InboxKindUnclaimed             = governance.InboxKindUnclaimed
	RecKindProcessModule           = governance.RecKindProcessModule
	RecKindServiceClaim            = governance.RecKindServiceClaim
	RecommendSourceSingleModule    = governance.RecommendSourceSingleModule
	RecommendSourceStage2Rpc       = governance.RecommendSourceStage2Rpc
	UnclaimActionDeleted           = governance.UnclaimActionDeleted
	UnclaimActionMerged            = governance.UnclaimActionMerged
	UnclaimActionUnclaimed         = governance.UnclaimActionUnclaimed
)

var (
	ErrArchProcessNotFound              = governance.ErrArchProcessNotFound
	ErrBindingArchProcessNotFound       = governance.ErrBindingArchProcessNotFound
	ErrBindingCrossProduct              = governance.ErrBindingCrossProduct
	ErrBindingForbidden                 = governance.ErrBindingForbidden
	ErrBindingNotFound                  = governance.ErrBindingNotFound
	ErrClaimAlreadyClaimed              = governance.ErrClaimAlreadyClaimed
	ErrClaimEmptyItems                  = governance.ErrClaimEmptyItems
	ErrClaimForbidden                   = governance.ErrClaimForbidden
	ErrDecideConsumerModuleNotInProcess = governance.ErrDecideConsumerModuleNotInProcess
	ErrDecideConsumerModuleRequired     = governance.ErrDecideConsumerModuleRequired
	ErrDecideInvalidInput               = governance.ErrDecideInvalidInput
	ErrEmptyRecommendationConfirm       = governance.ErrEmptyRecommendationConfirm
	ErrInvalidBindingConfidence         = governance.ErrInvalidBindingConfidence
	ErrInvalidBindingSource             = governance.ErrInvalidBindingSource
	ErrInvalidOwnershipInput            = governance.ErrInvalidOwnershipInput
	ErrInvalidRecommendationKind        = governance.ErrInvalidRecommendationKind
	ErrProtoFileNotFound                = governance.ErrProtoFileNotFound
	ErrSplitInvalidInput                = governance.ErrSplitInvalidInput
	ErrUnclaimNotClaimed                = governance.ErrUnclaimNotClaimed
)

func AttachExclusiveToMultiImplContract(db *gorm.DB, in governance.AttachExclusiveToContractInput) (*models.ServiceContract, *models.ModuleService, int64, error) {
	return governance.AttachExclusiveToMultiImplContract(db, in)
}

func AutoConvergeHighConfProcessBindings(ctx context.Context, db *gorm.DB, productID uint, operatorID uint) (*governance.AutoConvergeBindingsResult, error) {
	return governance.AutoConvergeHighConfProcessBindings(ctx, db, productID, operatorID)
}

func AutoSynthesizeSingleModuleDependencies(ctx context.Context, db *gorm.DB, productID uint, operatorID uint) (*governance.AutoSynthesizeDepsResult, error) {
	return governance.AutoSynthesizeSingleModuleDependencies(ctx, db, productID, operatorID)
}

func BatchCreateModuleProcessBindings(db *gorm.DB, productID uint, op archsnap.Operator, items []governance.CreateBindingInput) (*governance.BatchCreateBindingsResult, error) {
	return governance.BatchCreateModuleProcessBindings(db, productID, op, items)
}

func BuildArchInbox(ctx context.Context, db *gorm.DB, q governance.InboxQuery) (*governance.ArchInboxResponseDTO, error) {
	return governance.BuildArchInbox(ctx, db, q)
}

func BuildBindingRecommendations(ctx context.Context, db *gorm.DB, query governance.BindingRecommendationQuery) (*governance.BindingRecommendationsResponseDTO, error) {
	return governance.BuildBindingRecommendations(ctx, db, query)
}

func BuildProcessSupplyHints(ctx context.Context, db *gorm.DB, productID uint, archProcessIDs []uint64) (map[uint64]catalog.ProtoMatchSupplyHint, error) {
	return governance.BuildProcessSupplyHints(ctx, db, productID, archProcessIDs)
}

func BuildProtoOwnershipGaps(ctx context.Context, db *gorm.DB, q governance.ProtoOwnershipGapsQuery) (*governance.ProtoOwnershipGapsResponseDTO, error) {
	return governance.BuildProtoOwnershipGaps(ctx, db, q)
}

func ClaimMultiInstance(ctx context.Context, db *gorm.DB, op archsnap.Operator, in governance.ClaimMultiInstanceInput) (*governance.ClaimMultiInstanceResult, error) {
	return governance.ClaimMultiInstance(ctx, db, op, in)
}

func ClaimServices(ctx context.Context, db *gorm.DB, op archsnap.Operator, items []governance.ClaimItem) (*governance.ClaimResult, error) {
	return governance.ClaimServices(ctx, db, op, items)
}

func CleanupModuleContractRefsTx(tx *gorm.DB, productID uint, moduleElementID uint) (*governance.CleanupModuleResult, error) {
	return governance.CleanupModuleContractRefsTx(tx, productID, moduleElementID)
}

func ConfirmBindingRecommendations(ctx context.Context, db *gorm.DB, productID uint, op archsnap.Operator, items []governance.ConfirmRecommendationItem) (*governance.ConfirmRecommendationsResult, error) {
	return governance.ConfirmBindingRecommendations(ctx, db, productID, op, items)
}

func ConvertExclusiveToMultiImplContract(db *gorm.DB, in governance.ConvertExclusiveContractInput) (*models.ServiceContract, *models.ModuleService, error) {
	return governance.ConvertExclusiveToMultiImplContract(db, in)
}

func CorrelateAndAutoClaimServicesForProduct(ctx context.Context, db *gorm.DB, productID uint, serviceIDs []uint64, operatorID uint) (*governance.AutoClaimResult, error) {
	return governance.CorrelateAndAutoClaimServicesForProduct(ctx, db, productID, serviceIDs, operatorID)
}

func CorrelateCatalogServicesForProduct(ctx context.Context, db *gorm.DB, productID uint, serviceIDs []uint64) (*catalog.CatalogCorrelateResult, error) {
	return governance.CorrelateCatalogServicesForProduct(ctx, db, productID, serviceIDs)
}

func CreateModuleProcessBinding(db *gorm.DB, in governance.CreateBindingInput) (*governance.CreateBindingResult, error) {
	return governance.CreateModuleProcessBinding(db, in)
}

func CreateServiceContract(db *gorm.DB, in governance.ServiceContractInput) (*models.ServiceContract, error) {
	return governance.CreateServiceContract(db, in)
}

func DecideDependencySuggestion(ctx context.Context, db *gorm.DB, op archsnap.Operator, in governance.DecideInput) (*governance.DecideResult, error) {
	return governance.DecideDependencySuggestion(ctx, db, op, in)
}

func DeleteModuleProcessBinding(db *gorm.DB, productID uint, bindingID uint64, op archsnap.Operator) (*governance.BindingDTO, error) {
	return governance.DeleteModuleProcessBinding(db, productID, bindingID, op)
}

func DeleteServiceContract(db *gorm.DB, id uint64, productID ...uint) (*models.ServiceContract, error) {
	return governance.DeleteServiceContract(db, id, productID...)
}

func FormatProtoOwnershipGapsCSV(resp *governance.ProtoOwnershipGapsResponseDTO) ([]byte, error) {
	return governance.FormatProtoOwnershipGapsCSV(resp)
}

func GetServiceContract(db *gorm.DB, id uint64, productID ...uint) (*governance.ServiceContractDetailDTO, error) {
	return governance.GetServiceContract(db, id, productID...)
}

func IgnoreBindingRecommendations(db *gorm.DB, productID uint, keys []string, operatorID uint) ([]string, error) {
	return governance.IgnoreBindingRecommendations(db, productID, keys, operatorID)
}

func IsRepoRootModule(m models.PlatformArchElement) bool {
	return governance.IsRepoRootModule(m)
}

func ListDuplicateSupplies(ctx context.Context, db *gorm.DB, q governance.DuplicateSupplyQuery) (*governance.DuplicateSuppliesResponseDTO, error) {
	return governance.ListDuplicateSupplies(ctx, db, q)
}

func ListModuleProcessBindings(db *gorm.DB, query governance.BindingQuery) ([]governance.BindingDTO, error) {
	return governance.ListModuleProcessBindings(db, query)
}

func ListServiceContracts(db *gorm.DB, filter governance.ServiceContractFilter) ([]governance.ServiceContractListItemDTO, int64, error) {
	return governance.ListServiceContracts(db, filter)
}

func LoadProductOwnershipConfig(ctx context.Context, db *gorm.DB, productID uint) models.OwnershipAttributionConfig {
	return governance.LoadProductOwnershipConfig(ctx, db, productID)
}

func MatchGlobPattern(pattern, relPath string) bool {
	return governance.MatchGlobPattern(pattern, relPath)
}

func MatchRepoModulePaths(repoRelPath string, candidates []models.PlatformArchElement) []models.PlatformArchElement {
	return governance.MatchRepoModulePaths(repoRelPath, candidates)
}

func NewArchElementSyncReconciler(db *gorm.DB, notifier governance.DetachedProfileNotifier) *governance.ArchElementSyncReconciler {
	return governance.NewArchElementSyncReconciler(db, notifier)
}

func NormalizeArtifactToken(raw string) (string, bool) {
	return governance.NormalizeArtifactToken(raw)
}

func OverrideProtoFileOwnership(ctx context.Context, db *gorm.DB, in governance.OverrideOwnershipInput) (*models.ProtoFile, error) {
	return governance.OverrideProtoFileOwnership(ctx, db, in)
}

func ParseElementArtifacts(raw string) []string {
	return governance.ParseElementArtifacts(raw)
}

func ReconcileProtoFileOwnership(ctx context.Context, db *gorm.DB, opts governance.ReconcileOwnershipOptions) (*governance.ReconcileOwnershipResult, error) {
	return governance.ReconcileProtoFileOwnership(ctx, db, opts)
}

func SplitMultiImpl(ctx context.Context, db *gorm.DB, op archsnap.Operator, in governance.SplitMultiImplInput) (*governance.SplitMultiImplResult, error) {
	return governance.SplitMultiImpl(ctx, db, op, in)
}

func SynthesizeDependencySuggestions(ctx context.Context, db *gorm.DB, productID ...uint) ([]governance.DepSuggestionDTO, error) {
	return governance.SynthesizeDependencySuggestions(ctx, db, productID...)
}

func UnclaimService(ctx context.Context, db *gorm.DB, op archsnap.Operator, serviceID uint64) (*governance.UnclaimResult, error) {
	return governance.UnclaimService(ctx, db, op, serviceID)
}

func UpdateServiceContract(db *gorm.DB, id uint64, in governance.UpdateServiceContractInput, productID ...uint) (*models.ServiceContract, *models.ServiceContract, error) {
	return governance.UpdateServiceContract(db, id, in, productID...)
}
