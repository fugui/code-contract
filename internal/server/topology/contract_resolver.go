package topology

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/gorm"
)

// ExclusiveServiceInfo 独占服务元信息
type ExclusiveServiceInfo struct {
	ServiceID     uint64  `json:"service_id"`
	ModuleID      uint64  `json:"module_id"`
	ArchProcessID *uint64 `json:"arch_process_id"`
}

// ContractImplInfo 多实现契约的单模块实现元信息
type ContractImplInfo struct {
	ServiceID           uint64   `json:"service_id"`
	ContractID          uint64   `json:"contract_id"`
	ModuleID            uint64   `json:"module_id"`
	ArchProcessID       *uint64  `json:"arch_process_id"`
	ArchProcessIDs      []uint64 `json:"arch_process_ids,omitempty"`
	ImplKey             string   `json:"impl_key"`
	ServiceName         string   `json:"service_name"`
	IsCustomServiceName bool     `json:"is_custom_service_name"`
}

func (c ContractImplInfo) hasArchProcess(pid uint64) bool {
	if pid == 0 {
		return false
	}
	for _, id := range c.ArchProcessIDs {
		if id == pid {
			return true
		}
	}
	return c.ArchProcessID != nil && *c.ArchProcessID == pid
}

// MultiImplContractInfo 多实现契约元信息
type MultiImplContractInfo struct {
	ContractID      uint64             `json:"contract_id"`
	ServiceName     string             `json:"service_name"`
	DefinerModuleID uint64             `json:"definer_module_id"`
	Implementations []ContractImplInfo `json:"implementations"`
}

// ContractResolver 契约与目标模块多级解析器
type ContractResolver struct {
	exclusiveMap         map[string]ExclusiveServiceInfo    // serviceName -> ExclusiveServiceInfo
	aliasedImplMap       map[string]ContractImplInfo        // publishedCustomServiceName -> ContractImplInfo (ADR-16 v2.0 Tier 1b)
	contracts            map[string]MultiImplContractInfo   // contractServiceName -> MultiImplContractInfo
	contractsByShortName map[string][]MultiImplContractInfo // shortServiceName -> MultiImplContractInfo 列表
	contractsByID        map[uint64]MultiImplContractInfo   // contractID -> MultiImplContractInfo
}

// LoadContractResolver 从数据库加载全部独占服务与多实现契约映射（默认 product_id=0）
func LoadContractResolver(ctx context.Context, db *gorm.DB) (*ContractResolver, error) {
	return LoadContractResolverForProduct(ctx, db, 0)
}

// LoadContractResolverForProduct 按 product_id 加载独占服务与多实现契约映射。
func LoadContractResolverForProduct(ctx context.Context, db *gorm.DB, productID uint) (*ContractResolver, error) {
	resolver := &ContractResolver{
		exclusiveMap:         make(map[string]ExclusiveServiceInfo),
		aliasedImplMap:       make(map[string]ContractImplInfo),
		contracts:            make(map[string]MultiImplContractInfo),
		contractsByShortName: make(map[string][]MultiImplContractInfo),
		contractsByID:        make(map[uint64]MultiImplContractInfo),
	}

	// 1. 加载当前产品所有契约
	var contractList []models.ServiceContract
	cQ := db.WithContext(ctx)
	if productID > 0 {
		cQ = cQ.Where("product_id = ?", productID)
	}
	if err := cQ.Find(&contractList).Error; err != nil {
		return nil, fmt.Errorf("load service contracts failed: %w", err)
	}
	for _, c := range contractList {
		if c.ProvideMode == models.ContractProvideModeMultiImpl {
			cKey := strings.TrimSpace(c.ServiceName)
			info := MultiImplContractInfo{
				ContractID:      c.ID,
				ServiceName:     cKey,
				DefinerModuleID: uint64(c.DefinerElementID),
				Implementations: make([]ContractImplInfo, 0),
			}
			resolver.contracts[cKey] = info
			resolver.contractsByID[c.ID] = info
		}
	}

	// 2. 加载当前产品模块-进程 N:M 绑定关系与服务列表
	var bindings []models.ModuleProcessBinding
	bQ := db.WithContext(ctx)
	if productID > 0 {
		bQ = bQ.Where("product_id = ?", productID)
	}
	if err := bQ.Order("id ASC").Find(&bindings).Error; err != nil {
		return nil, fmt.Errorf("load module process bindings failed: %w", err)
	}
	modProcIDs := make(map[uint][]uint64)
	for _, b := range bindings {
		modProcIDs[b.ModuleElementID] = append(modProcIDs[b.ModuleElementID], b.ArchProcessID)
	}

	var services []models.ModuleService
	sQ := db.WithContext(ctx)
	if productID > 0 {
		sQ = sQ.Where("product_id = ?", productID)
	}
	if err := sQ.Find(&services).Error; err != nil {
		return nil, fmt.Errorf("load module services failed: %w", err)
	}

	exclusiveByProto := make(map[string][]ExclusiveServiceInfo)
	for _, svc := range services {
		if svc.ModuleElementID == nil || *svc.ModuleElementID == 0 {
			continue
		}
		modElemID := *svc.ModuleElementID
		modID := uint64(modElemID)
		svcName := strings.TrimSpace(svc.ServiceName)
		procIDs := modProcIDs[modElemID]
		var archProcID *uint64
		if len(procIDs) > 0 {
			first := procIDs[0]
			archProcID = &first
		}

		if svc.ContractID == nil {
			// 独占服务
			info := ExclusiveServiceInfo{
				ServiceID:     svc.ID,
				ModuleID:      modID,
				ArchProcessID: archProcID,
			}
			resolver.exclusiveMap[svcName] = info
			if protoName := strings.TrimSpace(svc.ProtoServiceName); protoName != "" && protoName != svcName {
				exclusiveByProto[protoName] = append(exclusiveByProto[protoName], info)
			}
		} else {
			// 多实现契约下的服务实现（严禁将 ProtoServiceName 写入 aliasedImplMap 以防互相覆盖）
			cID := *svc.ContractID
			cInfo, ok := resolver.contractsByID[cID]
			isCustom := svc.IsCustomServiceName || (ok && svcName != "" && svcName != cInfo.ServiceName)
			impl := ContractImplInfo{
				ServiceID:           svc.ID,
				ContractID:          cID,
				ModuleID:            modID,
				ArchProcessID:       archProcID,
				ArchProcessIDs:      procIDs,
				ImplKey:             svc.ImplKey,
				ServiceName:         svcName,
				IsCustomServiceName: isCustom,
			}
			if ok {
				cInfo.Implementations = append(cInfo.Implementations, impl)
				resolver.contractsByID[cID] = cInfo
				resolver.contracts[cInfo.ServiceName] = cInfo
			}
			if isCustom && svcName != "" {
				resolver.aliasedImplMap[svcName] = impl
			}
		}
	}

	// 仅当某 ProtoServiceName 在全库唯一对应 1 条独占服务且未归属多实现契约时，才注册独占回退键
	for protoName, infos := range exclusiveByProto {
		if len(infos) != 1 {
			continue
		}
		if _, exists := resolver.exclusiveMap[protoName]; exists {
			continue
		}
		if _, isContract := resolver.contracts[protoName]; isContract {
			continue
		}
		resolver.exclusiveMap[protoName] = infos[0]
	}

	// 构建多实现契约短名回退索引（确保新上线短名实例可归属至唯一对应契约 IMPL_UNRESOLVED）
	for _, cInfo := range resolver.contracts {
		shortName := agentproto.ParseRuntimeServiceName(cInfo.ServiceName).ShortServiceName
		if shortName != "" {
			resolver.contractsByShortName[shortName] = append(resolver.contractsByShortName[shortName], cInfo)
		}
	}

	return resolver, nil
}

// ResolveDestinationFull 综合解析目标模块与契约 (三级分流降级)
// Tier 1: 独占服务 (PROVIDE) -> 确定性 dstModuleID, dstContractID = nil
// Tier 1b: 多实现契约自定义唯一运行期服务名 (如 DH_SyncService) -> 确定性 dstModuleID + dstContractID
// Tier 2: 多实现契约共享名 (MULTI_IMPL, is_custom_service_name=false) -> dstContractID = contract.ID
//
//	Fallback 2a: INGRESS 调用若 targetArchProcID 属于某共享名实现模块 -> dstModuleID = impl.ModuleID
//	Fallback 2b: dstAddr 匹配会话 endpoint_snapshots -> 穿透对应 ArchProcessID -> dstModuleID
//	Fallback 2c: dstAddr 匹配宿主机环境进程表 envProcesses (IP:Port -> ArchProcessID) -> dstModuleID
//	Fallback 2d: 对端进程映射 sessionPeerProc 匹配实现所属 ArchProcessID -> dstModuleID
//	Fallback 2e: 无法裁决 -> dstModuleID = nil, dstContractID = contract.ID (严禁盲配 FM A 或任意实现)
//
// Tier 3: 未知契约/未登记服务 -> nil, nil
func (r *ContractResolver) ResolveDestinationFull(
	serviceName string,
	direction string,
	targetArchProcID uint64,
	dstAddr string,
	snapshots []models.EndpointSnapshotItem,
	envProcesses map[string]uint64,
	sessionPeerProc map[string]uint64,
) (dstModuleID *uint64, dstContractID *uint64) {
	key := strings.TrimSpace(serviceName)
	if key == "" {
		return nil, nil
	}

	// 1. Tier 1: 独占服务 (支持精确名及去 PID 后缀名回退)
	if excl, ok := r.exclusiveMap[key]; ok {
		mID := excl.ModuleID
		return &mID, nil
	}
	normKey := StripCSGPIDSuffix(key)
	if normKey != key {
		if excl, ok := r.exclusiveMap[normKey]; ok {
			mID := excl.ModuleID
			return &mID, nil
		}
	}

	// 1b. Tier 1b: 多实现契约的自定义唯一运行期服务名 (如 DH_SyncService)
	if aliased, ok := r.aliasedImplMap[key]; ok {
		mID := aliased.ModuleID
		cID := aliased.ContractID
		return &mID, &cID
	}
	if normKey != key {
		if aliased, ok := r.aliasedImplMap[normKey]; ok {
			mID := aliased.ModuleID
			cID := aliased.ContractID
			return &mID, &cID
		}
	}

	// 2. Tier 2: 多实现契约共享服务名与短名契约回退（仅匹配未重命名共享契约名或落入 IMPL_UNRESOLVED）
	contract, ok := r.contracts[key]
	if !ok && normKey != key {
		contract, ok = r.contracts[normKey]
	}
	if !ok {
		parsed := agentproto.ParseRuntimeServiceName(normKey)
		if parsed.BaseServiceName != "" {
			if c, exists := r.contracts[parsed.BaseServiceName]; exists {
				contract = c
				ok = true
			} else if !parsed.IsFullProtoFormat {
				if list := r.contractsByShortName[parsed.BaseServiceName]; len(list) == 1 {
					contract = list[0]
					ok = true
				}
			}
		}
	}
	if !ok {
		return nil, nil
	}

	cID := contract.ContractID
	dstContractID = &cID

	sharedImpls := make([]ContractImplInfo, 0, len(contract.Implementations))
	for _, impl := range contract.Implementations {
		if !impl.IsCustomServiceName {
			sharedImpls = append(sharedImpls, impl)
		}
	}

	// 2a. INGRESS 或 Stage 1 已解析对端接收进程 DstArchProcessID 时按 ArchProcessID 精准消歧
	if targetArchProcID > 0 && (direction == models.RpcDirIngress || direction == models.RpcDirEgress) {
		for _, impl := range sharedImpls {
			if impl.hasArchProcess(targetArchProcID) {
				mID := impl.ModuleID
				return &mID, dstContractID
			}
		}
	}

	cleanDst := strings.TrimSpace(dstAddr)
	dstHost, dstPort := parseHostAndPort(cleanDst)

	// 2b. 匹配会话级 endpoint_snapshots 快照
	if len(snapshots) > 0 && cleanDst != "" {
		for _, snap := range snapshots {
			if matchSnapshot(snap, cleanDst, dstHost, dstPort) {
				if snap.ArchProcessID > 0 {
					for _, impl := range sharedImpls {
						if impl.hasArchProcess(snap.ArchProcessID) {
							mID := impl.ModuleID
							return &mID, dstContractID
						}
					}
				}
				for _, snapModID := range snap.ModuleIDs {
					for _, impl := range sharedImpls {
						if impl.ModuleID == snapModID {
							mID := impl.ModuleID
							return &mID, dstContractID
						}
					}
				}
			}
		}
	}

	// 2c. 匹配宿主机环境进程表 envProcesses (IP:Port -> ArchProcessID)
	if len(envProcesses) > 0 && cleanDst != "" {
		if archPID, ok := envProcesses[cleanDst]; ok && archPID > 0 {
			for _, impl := range sharedImpls {
				if impl.hasArchProcess(archPID) {
					mID := impl.ModuleID
					return &mID, dstContractID
				}
			}
		}
		// 尝试仅按 port 匹配 (若针对 127.0.0.1 或本机)
		if dstPort > 0 {
			for ep, archPID := range envProcesses {
				_, epPort := parseHostAndPort(ep)
				if epPort == dstPort && archPID > 0 {
					for _, impl := range sharedImpls {
						if impl.hasArchProcess(archPID) {
							mID := impl.ModuleID
							return &mID, dstContractID
						}
					}
				}
			}
		}
	}

	// 2d. 匹配对端进程映射 sessionPeerProc
	if len(sessionPeerProc) > 0 {
		for _, archPID := range sessionPeerProc {
			if archPID > 0 {
				for _, impl := range sharedImpls {
					if impl.hasArchProcess(archPID) {
						mID := impl.ModuleID
						return &mID, dstContractID
					}
				}
			}
		}
	}

	// 2e. 无法判定具体实现 -> 仅返回契约 ID，保留 dstModuleID = nil
	return nil, dstContractID
}

// ResolveDestination 实现 recorder.DestinationResolver 接口 (兼容单模块独占解析)
func (r *ContractResolver) ResolveDestination(serviceName, operation string) *uint64 {
	modID, _ := r.ResolveDestinationFull(serviceName, "", 0, "", nil, nil, nil)
	return modID
}

// IsMultiImplContract 检查是否为多实现契约
func (r *ContractResolver) IsMultiImplContract(serviceName string) bool {
	_, ok := r.contracts[strings.TrimSpace(serviceName)]
	return ok
}

// GetContractInfo 获取契约详情
func (r *ContractResolver) GetContractInfo(serviceName string) (*MultiImplContractInfo, bool) {
	info, ok := r.contracts[strings.TrimSpace(serviceName)]
	if !ok {
		return nil, false
	}
	return &info, true
}

func parseHostAndPort(addr string) (string, int) {
	if addr == "" {
		return "", 0
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, 0
	}
	p, _ := strconv.Atoi(portStr)
	return host, p
}

func matchSnapshot(snap models.EndpointSnapshotItem, rawAddr, host string, port int) bool {
	if port > 0 && snap.Port == port {
		if host == "" || host == "127.0.0.1" || host == "localhost" {
			return true
		}
		if snap.IP == host || snap.IP == "127.0.0.1" || snap.IP == "0.0.0.0" {
			return true
		}
	}
	snapAddr := fmt.Sprintf("%s:%d", snap.IP, snap.Port)
	return snapAddr == rawAddr
}
