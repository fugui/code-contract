package topology

import (
	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"
	"gorm.io/gorm"
)

type (
	CyclicDependencyError = archsnap.CyclicDependencyError
	LayerViolationError   = archsnap.LayerViolationError
	Operator              = archsnap.Operator
	ProductArchSnapshot   = archsnap.ProductArchSnapshot
)

const (
	ErrCodeCyclicDependency          = archsnap.ErrCodeCyclicDependency
	ErrCodeInvalidLayerLevel         = archsnap.ErrCodeInvalidLayerLevel
	ErrCodeLayerViolation            = archsnap.ErrCodeLayerViolation
	ErrCodeRealizationLayerInversion = archsnap.ErrCodeRealizationLayerInversion
	MaxLayerLevel                    = archsnap.MaxLayerLevel
	MinLayerLevel                    = archsnap.MinLayerLevel
)

var (
	ContractServiceNameRegex               = archsnap.ContractServiceNameRegex
	ErrContractHasDependencies             = archsnap.ErrContractHasDependencies
	ErrContractHasImplementations          = archsnap.ErrContractHasImplementations
	ErrContractImplProcessConflict         = archsnap.ErrContractImplProcessConflict
	ErrContractLibCannotSwitchToBusiness   = archsnap.ErrContractLibCannotSwitchToBusiness
	ErrContractLibHasContractsCannotDelete = archsnap.ErrContractLibHasContractsCannotDelete
	ErrContractLibHasProcs                 = archsnap.ErrContractLibHasProcs
	ErrContractLibNoDepend                 = archsnap.ErrContractLibNoDepend
	ErrContractLibNoProcess                = archsnap.ErrContractLibNoProcess
	ErrContractLibNoProvide                = archsnap.ErrContractLibNoProvide
	ErrDefinerNotContractLib               = archsnap.ErrDefinerNotContractLib
	ErrDuplicateContractDependency         = archsnap.ErrDuplicateContractDependency
	ErrDuplicateImplKey                    = archsnap.ErrDuplicateImplKey
	ErrElementAccessDenied                 = archsnap.ErrElementAccessDenied
	ErrElementDetached                     = archsnap.ErrElementDetached
	ErrElementNotFound                     = archsnap.ErrElementNotFound
	ErrElementTypeInvalid                  = archsnap.ErrElementTypeInvalid
	ErrInvalidContractServiceName          = archsnap.ErrInvalidContractServiceName
	ErrInvalidImplKey                      = archsnap.ErrInvalidImplKey
	ErrInvalidLayerLevel                   = archsnap.ErrInvalidLayerLevel
	ErrInvalidProtoServiceNameFormat       = archsnap.ErrInvalidProtoServiceNameFormat
	ErrModuleAlreadyImplementsContract     = archsnap.ErrModuleAlreadyImplementsContract
	ErrModuleNotFound                      = archsnap.ErrModuleNotFound
	ErrModuleServiceNotFound               = archsnap.ErrModuleServiceNotFound
	ErrNotExclusiveService                 = archsnap.ErrNotExclusiveService
	ErrServiceContractNotFound             = archsnap.ErrServiceContractNotFound
	ErrServiceNameOccupiedByContract       = archsnap.ErrServiceNameOccupiedByContract
	ErrServiceNameOccupiedByExclusive      = archsnap.ErrServiceNameOccupiedByExclusive
	ImplKeyRegex                           = archsnap.ImplKeyRegex
	NonCodeCharsPattern                    = archsnap.NonCodeCharsPattern
)

func AssertContractImplProcessDisjoint(db *gorm.DB, moduleID uint64, contractID *uint64, targetArchProcID *uint64) error {
	return archsnap.AssertContractImplProcessDisjoint(db, moduleID, contractID, targetArchProcID)
}

func ContainsUint64(slice []uint64, target uint64) bool {
	return archsnap.ContainsUint64(slice, target)
}

func EffectiveLayerLevel(subsystemLayer, moduleLayer int) int {
	return archsnap.EffectiveLayerLevel(subsystemLayer, moduleLayer)
}

func ExtractHostFromEndpoint(ep string) string {
	return archsnap.ExtractHostFromEndpoint(ep)
}

func FirstNonEmptyString(values ...string) string {
	return archsnap.FirstNonEmptyString(values...)
}

func IsUserElementStakeholder(db *gorm.DB, elemID uint, userID uint, includeDevelopers bool) bool {
	return archsnap.IsUserElementStakeholder(db, elemID, userID, includeDevelopers)
}

func LoadProductArchSnapshot(db *gorm.DB, productID uint) (*archsnap.ProductArchSnapshot, error) {
	return archsnap.LoadProductArchSnapshot(db, productID)
}

func LockServiceNamesSorted(tx *gorm.DB, names ...string) error {
	return archsnap.LockServiceNamesSorted(tx, names...)
}

func ParseRelatedDeveloperIDs(raw []byte) []uint {
	return archsnap.ParseRelatedDeveloperIDs(raw)
}

func ResolveAndValidateModuleElement(db *gorm.DB, productID uint, moduleElemID uint) (*models.PlatformArchElement, *models.ArchProfile, error) {
	return archsnap.ResolveAndValidateModuleElement(db, productID, moduleElemID)
}

func ResolveOptionalProductID(productID ...uint) uint {
	return archsnap.ResolveOptionalProductID(productID...)
}

func StripCSGPIDSuffix(name string) string {
	return archsnap.StripCSGPIDSuffix(name)
}

func ValidateAllTopologyLayerAndCycleConstraintsForProduct(tx *gorm.DB, productID uint) error {
	return archsnap.ValidateAllTopologyLayerAndCycleConstraintsForProduct(tx, productID)
}

func ValidateContractRealizationGuard(tx *gorm.DB, contractID uint64, implModuleID uint) error {
	return archsnap.ValidateContractRealizationGuard(tx, contractID, implModuleID)
}

func ValidateDependencyGuard(tx *gorm.DB, dep *models.ModuleDependency) error {
	return archsnap.ValidateDependencyGuard(tx, dep)
}

func ValidateLayerLevelPtr(level *int) error {
	return archsnap.ValidateLayerLevelPtr(level)
}

func ValidateProtoServiceName(raw string) (string, error) {
	return archsnap.ValidateProtoServiceName(raw)
}
