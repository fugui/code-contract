package topology

import (
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/topology/archsnap"
	"code-contract/internal/server/topology/graph"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"context"
	"gorm.io/gorm"
)

type (
	ArchElementTreeNode            = graph.ArchElementTreeNode
	AttributionJobDTO              = graph.AttributionJobDTO
	AttributionJobEventDTO         = graph.AttributionJobEventDTO
	AttributionJobWorker           = graph.AttributionJobWorker
	AttributionWorkerOptions       = graph.AttributionWorkerOptions
	AvailableServiceDTO            = graph.AvailableServiceDTO
	ConsistencyEdgeResult          = graph.ConsistencyEdgeResult
	ConsistencyReportDTO           = graph.ConsistencyReportDTO
	ContractImplInfo               = graph.ContractImplInfo
	ContractResolver               = graph.ContractResolver
	DetachedArchProfileDTO         = graph.DetachedArchProfileDTO
	EdgeServiceItem                = graph.EdgeServiceItem
	EventBroadcaster               = graph.EventBroadcaster
	ExclusiveServiceInfo           = graph.ExclusiveServiceInfo
	GraphEdge                      = graph.GraphEdge
	GraphNode                      = graph.GraphNode
	GraphNodeType                  = graph.GraphNodeType
	ModuleDependencyInput          = graph.ModuleDependencyInput
	ModuleServiceInput             = graph.ModuleServiceInput
	MultiImplContractInfo          = graph.MultiImplContractInfo
	ObservedViolationDTO           = graph.ObservedViolationDTO
	ProcessInput                   = graph.ProcessInput
	ProductElementsTreeResp        = graph.ProductElementsTreeResp
	ProvideConflictError           = graph.ProvideConflictError
	PubSubTopologyEdgeDTO          = graph.PubSubTopologyEdgeDTO
	PubSubTopologyEdgesResponseDTO = graph.PubSubTopologyEdgesResponseDTO
	SchemaImportEdgeDTO            = graph.SchemaImportEdgeDTO
	SchemaImportSummaryDTO         = graph.SchemaImportSummaryDTO
	SchemaImportsResponseDTO       = graph.SchemaImportsResponseDTO
	StaticTopologyDTO              = graph.StaticTopologyDTO
	StaticTopologyEdge             = graph.StaticTopologyEdge
	StaticTopologyNode             = graph.StaticTopologyNode
	TopologyGraphDTO               = graph.TopologyGraphDTO
	TopologyGraphOptions           = graph.TopologyGraphOptions
	UpdateModuleServiceInput       = graph.UpdateModuleServiceInput
	UpsertArchProfileInput         = graph.UpsertArchProfileInput
	VerificationStatus             = graph.VerificationStatus
)

const (
	AttributionProcessLevel               = graph.AttributionProcessLevel
	AttributionSingleModuleProc           = graph.AttributionSingleModuleProc
	AttributionTraceSpan                  = graph.AttributionTraceSpan
	AttributionUniqueDepend               = graph.AttributionUniqueDepend
	EdgeKindCrossProcess                  = graph.EdgeKindCrossProcess
	EdgeKindExternalUnregistered          = graph.EdgeKindExternalUnregistered
	EdgeKindHybridProcess                 = graph.EdgeKindHybridProcess
	EdgeKindIntraProcess                  = graph.EdgeKindIntraProcess
	EdgeKindRealization                   = graph.EdgeKindRealization
	MaxGroupTreeDepth                     = graph.MaxGroupTreeDepth
	NodeTypeExternalContainer             = graph.NodeTypeExternalContainer
	NodeTypeExternalEndpoint              = graph.NodeTypeExternalEndpoint
	NodeTypeExternalSystem                = graph.NodeTypeExternalSystem
	NodeTypeFunctionalGroup               = graph.NodeTypeFunctionalGroup
	NodeTypeModule                        = graph.NodeTypeModule
	NodeTypeOfflineProvider               = graph.NodeTypeOfflineProvider
	NodeTypeProcess                       = graph.NodeTypeProcess
	NodeTypeProcessGroup                  = graph.NodeTypeProcessGroup
	NodeTypeRemoteLDC                     = graph.NodeTypeRemoteLDC
	NodeTypeSubsystem                     = graph.NodeTypeSubsystem
	NodeTypeUndeployedContainer           = graph.NodeTypeUndeployedContainer
	NodeTypeUnregisteredInterface         = graph.NodeTypeUnregisteredInterface
	PeerAttributionModeAmbiguous          = graph.PeerAttributionModeAmbiguous
	PeerAttributionModeResolved           = graph.PeerAttributionModeResolved
	StatusImplUnresolved                  = graph.StatusImplUnresolved
	StatusNotMonitored                    = graph.StatusNotMonitored
	StatusNotObservable                   = graph.StatusNotObservable
	StatusOutboundVerified                = graph.StatusOutboundVerified
	StatusUnattributed                    = graph.StatusUnattributed
	StatusUncovered                       = graph.StatusUncovered
	StatusVerified                        = graph.StatusVerified
	StatusViolation                       = graph.StatusViolation
	TopologyPhysicalGroupModeProcessGroup = graph.TopologyPhysicalGroupModeProcessGroup
	TopologyPhysicalGroupModeSubsystem    = graph.TopologyPhysicalGroupModeSubsystem
	TopologyViewLogical                   = graph.TopologyViewLogical
	TopologyViewPhysical                  = graph.TopologyViewPhysical
	VirtualExternalNodeID                 = graph.VirtualExternalNodeID
)

var (
	ErrAgentHasActiveLease       = graph.ErrAgentHasActiveLease
	ErrAgentNotFound             = graph.ErrAgentNotFound
	ErrAttributionJobForbidden   = graph.ErrAttributionJobForbidden
	ErrAttributionJobNotFound    = graph.ErrAttributionJobNotFound
	ErrAttributionJobTerminal    = graph.ErrAttributionJobTerminal
	ErrDuplicateCode             = graph.ErrDuplicateCode
	ErrDuplicateDependency       = graph.ErrDuplicateDependency
	ErrDuplicateModuleBinding    = graph.ErrDuplicateModuleBinding
	ErrDuplicateModuleService    = graph.ErrDuplicateModuleService
	ErrDuplicateProcessName      = graph.ErrDuplicateProcessName
	ErrDuplicateProcessPort      = graph.ErrDuplicateProcessPort
	ErrEmptyProcessModules       = graph.ErrEmptyProcessModules
	ErrGroupNotFound             = graph.ErrGroupNotFound
	ErrInvalidBaseProcessScope   = graph.ErrInvalidBaseProcessScope
	ErrInvalidCodeFormat         = graph.ErrInvalidCodeFormat
	ErrInvalidExternalDependency = graph.ErrInvalidExternalDependency
	ErrInvalidExtraDownstream    = graph.ErrInvalidExtraDownstream
	ErrInvalidListenPort         = graph.ErrInvalidListenPort
	ErrInvalidName               = graph.ErrInvalidName
	ErrInvalidProcessName        = graph.ErrInvalidProcessName
	ErrInvalidServiceNameFormat  = graph.ErrInvalidServiceNameFormat
	ErrInvalidTopologyGroupMode  = graph.ErrInvalidTopologyGroupMode
	ErrInvalidTopologyView       = graph.ErrInvalidTopologyView
	ErrModuleDependencyNotFound  = graph.ErrModuleDependencyNotFound
	ErrModuleNotEmpty            = graph.ErrModuleNotEmpty
	ErrNotImplemented            = graph.ErrNotImplemented
	ErrParentGroupNotFound       = graph.ErrParentGroupNotFound
	ErrProcessNotFound           = graph.ErrProcessNotFound
	ErrProcessReferencedByReplay = graph.ErrProcessReferencedByReplay
	ErrSelfDependency            = graph.ErrSelfDependency
	ErrServiceHasDependencies    = graph.ErrServiceHasDependencies
	ErrSubsystemNotFound         = graph.ErrSubsystemNotFound
)

func BuildProductElementsTree(db *gorm.DB, productID uint, search string) (*graph.ProductElementsTreeResp, error) {
	return graph.BuildProductElementsTree(db, productID, search)
}

func BuildPubSubTopologyEdges(ctx context.Context, db *gorm.DB, productID uint) (*graph.PubSubTopologyEdgesResponseDTO, error) {
	return graph.BuildPubSubTopologyEdges(ctx, db, productID)
}

func BuildSchemaImportGraph(ctx context.Context, db *gorm.DB, productID uint, subsystemID uint, includeBaseLib bool) (*graph.SchemaImportsResponseDTO, error) {
	return graph.BuildSchemaImportGraph(ctx, db, productID, subsystemID, includeBaseLib)
}

func BuildStaticTopology(db *gorm.DB, view string, subsystemID *uint64, productID ...uint) (*graph.StaticTopologyDTO, error) {
	return graph.BuildStaticTopology(db, view, subsystemID, productID...)
}

func BuildTopologyGraphForProduct(db *gorm.DB, productID uint, view string, envAgentIDs ...uint64) (*graph.TopologyGraphDTO, error) {
	return graph.BuildTopologyGraphForProduct(db, productID, view, envAgentIDs...)
}

func BuildTopologyGraphForProductWithOptions(db *gorm.DB, productID uint, view string, opts graph.TopologyGraphOptions) (*graph.TopologyGraphDTO, error) {
	return graph.BuildTopologyGraphForProductWithOptions(db, productID, view, opts)
}

func CancelAttributionJob(ctx context.Context, db *gorm.DB, op archsnap.Operator, jobID uint64, productID ...uint) (*graph.AttributionJobDTO, error) {
	return graph.CancelAttributionJob(ctx, db, op, jobID, productID...)
}

func CompileProcessDownstreams(db *gorm.DB, procID uint64, batchProcessIDs []uint64, replayEgress []agentproto.DownstreamEndpoint) ([]agentproto.DownstreamEndpoint, error) {
	return graph.CompileProcessDownstreams(db, procID, batchProcessIDs, replayEgress)
}

func CompileProcessEndpointSnapshots(ctx context.Context, db *gorm.DB, agentIDs []uint64, targetProcessIDs []uint64) ([]models.EndpointSnapshotItem, error) {
	return graph.CompileProcessEndpointSnapshots(ctx, db, agentIDs, targetProcessIDs)
}

func CreateModuleDependency(db *gorm.DB, in graph.ModuleDependencyInput) (*models.ModuleDependency, error) {
	return graph.CreateModuleDependency(db, in)
}

func CreateModuleService(db *gorm.DB, in graph.ModuleServiceInput) (*models.ModuleService, error) {
	return graph.CreateModuleService(db, in)
}

func CreateProcess(db *gorm.DB, in graph.ProcessInput) (*models.Process, error) {
	return graph.CreateProcess(db, in)
}

func DeleteModuleDependency(db *gorm.DB, depID uint64) (*models.ModuleDependency, error) {
	return graph.DeleteModuleDependency(db, depID)
}

func DeleteModuleService(db *gorm.DB, serviceID uint64) (*models.ModuleService, error) {
	return graph.DeleteModuleService(db, serviceID)
}

func DeleteProcess(db *gorm.DB, procID uint64) (*models.Process, error) {
	return graph.DeleteProcess(db, procID)
}

func GetAttributionJobDTO(ctx context.Context, db *gorm.DB, jobID uint64, productID ...uint) (*graph.AttributionJobDTO, error) {
	return graph.GetAttributionJobDTO(ctx, db, jobID, productID...)
}

func ListAvailableServices(db *gorm.DB, excludeModuleID uint64, productID ...uint) ([]graph.AvailableServiceDTO, error) {
	return graph.ListAvailableServices(db, excludeModuleID, productID...)
}

func ListModuleDependencies(db *gorm.DB, moduleID uint64) ([]models.ModuleDependency, error) {
	return graph.ListModuleDependencies(db, moduleID)
}

func ListModuleServices(db *gorm.DB, moduleID uint64) ([]models.ModuleService, error) {
	return graph.ListModuleServices(db, moduleID)
}

func LoadContractResolverForProduct(ctx context.Context, db *gorm.DB, productID uint) (*graph.ContractResolver, error) {
	return graph.LoadContractResolverForProduct(ctx, db, productID)
}

func NewAttributionJobWorker(db *gorm.DB, dec *decoder.Registry, broadcaster graph.EventBroadcaster, opts ...graph.AttributionWorkerOptions) *graph.AttributionJobWorker {
	return graph.NewAttributionJobWorker(db, dec, broadcaster, opts...)
}

func OfflineBatchAttribution(ctx context.Context, db *gorm.DB, sessionID uint64) error {
	return graph.OfflineBatchAttribution(ctx, db, sessionID)
}

func OfflineBatchAttributionWithDecoder(ctx context.Context, db *gorm.DB, sessionID uint64, dec *decoder.Registry) error {
	return graph.OfflineBatchAttributionWithDecoder(ctx, db, sessionID, dec)
}

func ResolveDestinationModule(provideMap map[string]uint64, serviceName string) *uint64 {
	return graph.ResolveDestinationModule(provideMap, serviceName)
}

func ResolveSourceModule(processModules map[uint64][]uint64, ingressReqsBySpanID map[string]*models.RpcRecord, egressRecord *models.RpcRecord, dependMap map[uint64]map[string]bool) (*uint64, string, []uint64) {
	return graph.ResolveSourceModule(processModules, ingressReqsBySpanID, egressRecord, dependMap)
}

func UpdateModuleService(db *gorm.DB, serviceID uint64, diffIgnorePaths []string, description string) (*models.ModuleService, *models.ModuleService, error) {
	return graph.UpdateModuleService(db, serviceID, diffIgnorePaths, description)
}

func UpdateModuleServiceWithOptions(db *gorm.DB, in graph.UpdateModuleServiceInput) (*models.ModuleService, *models.ModuleService, error) {
	return graph.UpdateModuleServiceWithOptions(db, in)
}

func UpdateProcess(db *gorm.DB, procID uint64, in graph.ProcessInput) (*models.Process, *models.Process, error) {
	return graph.UpdateProcess(db, procID, in)
}

func UpsertArchProfile(db *gorm.DB, productID uint, elementID uint, in graph.UpsertArchProfileInput) (*models.ArchProfile, error) {
	return graph.UpsertArchProfile(db, productID, elementID, in)
}

func VerifyProcessObservedCalls(ctx context.Context, db *gorm.DB, archProcessID uint64, observedCalls []agentproto.ObservedEgressCall) ([]graph.ObservedViolationDTO, error) {
	return graph.VerifyProcessObservedCalls(ctx, db, archProcessID, observedCalls)
}

func VerifyProcessObservedCallsWithSandbox(ctx context.Context, db *gorm.DB, archProcessID uint64, observedCalls []agentproto.ObservedEgressCall, sandboxSubscribedSvcs []string) ([]graph.ObservedViolationDTO, error) {
	return graph.VerifyProcessObservedCallsWithSandbox(ctx, db, archProcessID, observedCalls, sandboxSubscribedSvcs)
}

func VerifySessionTopology(ctx context.Context, db *gorm.DB, sessionID uint64, refresh bool) (*graph.ConsistencyReportDTO, error) {
	return graph.VerifySessionTopology(ctx, db, sessionID, refresh)
}
