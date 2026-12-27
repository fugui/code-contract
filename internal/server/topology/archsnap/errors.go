package archsnap

import (
	"errors"
	"regexp"
)

// Operator 描述架构治理操作者身份（供归因任务、认领、绑定、删除等子域共用）。
type Operator struct {
	UserID  uint
	IsAdmin bool
}

var (
	// ErrModuleServiceNotFound 模块供给服务契约不存在
	ErrModuleServiceNotFound = errors.New("模块供给服务契约不存在")

	// 多实现服务契约相关共享哨兵错误 (ADR-16)
	ErrServiceContractNotFound             = errors.New("多实现服务契约不存在")
	ErrInvalidContractServiceName          = errors.New("服务契约名称不合法（须为 1~63 位，且符合 {package}.{serviceName} 规范）")
	ErrDefinerNotContractLib               = errors.New("契约定义方必须为接口契约库模块 (CONTRACT_LIB)")
	ErrServiceNameOccupiedByExclusive      = errors.New("该服务已被存量独占服务占用，请使用一键转换或先解绑该服务")
	ErrServiceNameOccupiedByContract       = errors.New("该服务已被多实现契约占用，请作为该契约的实现进行声明")
	ErrInvalidImplKey                      = errors.New("实现标识 (impl_key) 不合法（须为 1~64 位字母、数字、点、下划线或短横线）")
	ErrDuplicateImplKey                    = errors.New("同一契约下已存在相同的实现标识 (impl_key)")
	ErrModuleAlreadyImplementsContract     = errors.New("同一模块对同一契约仅允许登记一条实现")
	ErrContractHasImplementations          = errors.New("该契约仍存在关联的实现模块，禁止删除")
	ErrContractHasDependencies             = errors.New("该契约仍存在关联的分发依赖，禁止删除")
	ErrContractLibNoProcess                = errors.New("接口契约库模块 (CONTRACT_LIB) 禁止绑定架构进程")
	ErrContractLibNoProvide                = errors.New("接口契约库模块禁止声明直接提供服务 (PROVIDE)")
	ErrContractLibNoDepend                 = errors.New("接口契约库模块禁止声明服务依赖 (DEPEND)")
	ErrContractLibCannotSwitchToBusiness   = errors.New("该接口库模块已定义多实现契约，禁止变更为业务模块")
	ErrContractLibHasContractsCannotDelete = errors.New("该接口库模块仍存在已登记的服务契约，禁止删除")
	ErrNotExclusiveService                 = errors.New("该服务不是独占服务，无法转换为多实现契约")
	ErrDuplicateContractDependency         = errors.New("已存在对该契约的分发依赖或具体实现依赖")
)

var (
	ContractServiceNameRegex = regexp.MustCompile(`^[A-Za-z0-9._-]{1,63}$`)
	ImplKeyRegex             = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	NonCodeCharsPattern      = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)
)
