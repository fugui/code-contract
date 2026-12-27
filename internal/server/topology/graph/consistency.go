package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type VerificationStatus string

const (
	StatusVerified         VerificationStatus = "VERIFIED"
	StatusOutboundVerified VerificationStatus = "OUTBOUND_VERIFIED"
	StatusViolation        VerificationStatus = "VIOLATION"
	StatusUncovered        VerificationStatus = "UNCOVERED"
	StatusNotMonitored     VerificationStatus = "NOT_MONITORED"
	StatusNotObservable    VerificationStatus = "NOT_OBSERVABLE"
	StatusUnattributed     VerificationStatus = "UNATTRIBUTED"
	StatusImplUnresolved   VerificationStatus = "IMPL_UNRESOLVED"
)

// ConsistencyEdgeResult 单条边一致性验证结果
type ConsistencyEdgeResult struct {
	Status              VerificationStatus `json:"status"`
	Category            VerificationStatus `json:"category"`
	SrcModuleID         *uint64            `json:"src_module_id,omitempty"`
	SourceModuleName    string             `json:"source_module_name,omitempty"`
	SrcProcessID        *uint64            `json:"src_process_id,omitempty"`
	CandidateModuleIDs  []uint64           `json:"candidate_module_ids,omitempty"`
	DstModuleID         *uint64            `json:"dst_module_id,omitempty"` // nil 表示未登记外部接口
	TargetModuleName    string             `json:"target_module_name,omitempty"`
	ContractID          *uint64            `json:"contract_id,omitempty"`
	ContractServiceName string             `json:"contract_service_name,omitempty"`
	ImplKey             string             `json:"impl_key,omitempty"`
	ServiceName         string             `json:"service_name"`
	Operation           string             `json:"operation"`
	ObservedCallCount   int64              `json:"observed_call_count"`
	CallCount           int64              `json:"call_count"`
	AttributionMode     string             `json:"attribution_mode,omitempty"`
	SampleRpcRecordID   *uint64            `json:"sample_rpc_record_id,omitempty"`
	Detail              string             `json:"detail,omitempty"`
}

// ConsistencyReportDTO 一致性验证报告响应 DTO
type ConsistencyReportDTO struct {
	SessionID             uint64                  `json:"session_id"`
	StaticModelVersion    time.Time               `json:"static_model_version"` // 静态架构版本快照时刻
	VerifiedCount         int                     `json:"verified_count"`
	OutboundVerifiedCount int                     `json:"outbound_verified_count"`
	ViolationCount        int                     `json:"violation_count"`
	UncoveredCount        int                     `json:"uncovered_count"`
	NotMonitoredCount     int                     `json:"not_monitored_count"`
	NotObservableCount    int                     `json:"not_observable_count"`
	UnattributedCount     int                     `json:"unattributed_count"`
	ImplUnresolvedCount   int                     `json:"impl_unresolved_count"`
	Stats                 map[string]int          `json:"stats"`
	Edges                 []ConsistencyEdgeResult `json:"edges"`
}

// VerifySessionTopology 动态报文穿透还原实际调用并与静态契约比对 (F-05.3, SC-06)
func VerifySessionTopology(ctx context.Context, db *gorm.DB, sessionID uint64, refresh bool) (*ConsistencyReportDTO, error) {
	// 若存在尚未执行归属结算的出站报文，触发离线批量对账
	var unattrCount int64
	_ = db.WithContext(ctx).Model(&models.RpcRecord{}).
		Where("session_id = ? AND direction = ? AND (src_attribution_mode = '' OR src_attribution_mode IS NULL)", sessionID, models.RpcDirEgress).
		Count(&unattrCount).Error
	if unattrCount > 0 {
		_ = OfflineBatchAttribution(ctx, db, sessionID)
	}

	var session models.RecordingSession
	if err := db.WithContext(ctx).First(&session, sessionID).Error; err != nil {
		return nil, err
	}

	// 1. 解析目标监控进程 ID 集合
	var targetProcessIDs []uint64
	if len(session.TargetProcessIDs) > 0 {
		_ = json.Unmarshal(session.TargetProcessIDs, &targetProcessIDs)
	}
	isMonitoredProc := make(map[uint64]bool, len(targetProcessIDs))
	for _, pid := range targetProcessIDs {
		isMonitoredProc[pid] = true
	}

	// 2. 加载同产品进程承载模块映射及公共模块默认进程 (基于 ArchProcessID)
	var allProcs []models.Process
	procQ := db.WithContext(ctx).Joins("JOIN contract_agents a ON a.id = contract_processes.agent_id")
	if session.ProductID > 0 {
		procQ = procQ.Where("a.product_id = ?", session.ProductID)
	}
	if err := procQ.Find(&allProcs).Error; err != nil {
		return nil, err
	}
	snap, err := archsnap.LoadProductArchSnapshot(db.WithContext(ctx), session.ProductID)
	if err != nil {
		return nil, err
	}
	archModulesMap := make(map[uint64][]uint64, len(snap.BindingsByProcID))
	for procID, bindings := range snap.BindingsByProcID {
		for _, b := range bindings {
			archModulesMap[procID] = append(archModulesMap[procID], uint64(b.ModuleElementID))
		}
	}
	moduleNameMap := make(map[uint64]string, len(snap.Elements)+len(snap.ProfilesByElemID))
	for id := range snap.ElementsByID {
		if summary := snap.ModuleSummary(id); summary != nil {
			moduleNameMap[uint64(id)] = summary.Name
		}
	}
	for id := range snap.ProfilesByElemID {
		if _, exists := moduleNameMap[uint64(id)]; !exists {
			if summary := snap.ModuleSummary(id); summary != nil {
				moduleNameMap[uint64(id)] = summary.Name
			}
		}
	}
	moduleProcessMap := make(map[uint64]uint64)
	procModulesMap := make(map[uint64][]uint64)
	for _, p := range allProcs {
		if mods, ok := archModulesMap[p.ArchProcessID]; ok {
			procModulesMap[p.ID] = mods
			for _, mid := range mods {
				if isMonitoredProc[p.ID] {
					moduleProcessMap[mid] = p.ID
				} else if _, exists := moduleProcessMap[mid]; !exists {
					moduleProcessMap[mid] = p.ID
				}
			}
		}
	}

	// 本次纳管的模块集合与所属纳管进程
	monitoredModuleIDs := make(map[uint64]uint64) // moduleID -> processID
	for _, pid := range targetProcessIDs {
		for _, mid := range procModulesMap[pid] {
			monitoredModuleIDs[mid] = pid
		}
	}

	// 3. 加载同产品 PROVIDE 服务 (Service 级) 与多实现契约
	var provideServices []models.ModuleService
	psQ := db.WithContext(ctx)
	if session.ProductID > 0 {
		psQ = psQ.Where("product_id = ?", session.ProductID)
	}
	if err := psQ.Find(&provideServices).Error; err != nil {
		return nil, err
	}
	provideMap := make(map[string]uint64, len(provideServices))
	contractImplsMap := make(map[uint64][]models.ModuleService)
	for _, svc := range provideServices {
		key := strings.TrimSpace(svc.ServiceName)
		if svc.ModuleElementID != nil && *svc.ModuleElementID > 0 {
			provideMap[key] = uint64(*svc.ModuleElementID)
		}
		if svc.ContractID != nil && *svc.ContractID > 0 {
			contractImplsMap[*svc.ContractID] = append(contractImplsMap[*svc.ContractID], svc)
		}
	}

	var allContracts []models.ServiceContract
	scQ := db.WithContext(ctx)
	if session.ProductID > 0 {
		scQ = scQ.Where("product_id = ?", session.ProductID)
	}
	_ = scQ.Find(&allContracts).Error
	contractMap := make(map[uint64]models.ServiceContract, len(allContracts))
	for _, c := range allContracts {
		contractMap[c.ID] = c
	}

	// 4. 加载本次纳管模块声明的所有依赖 (并展开 DISPATCH 契约依赖)
	var declaredDependencies []models.ModuleDependency
	var monitoredModIDList []uint
	for mid := range monitoredModuleIDs {
		monitoredModIDList = append(monitoredModIDList, uint(mid))
	}

	if len(monitoredModIDList) > 0 {
		if err := db.WithContext(ctx).Preload("Service").Preload("Contract").
			Where("consumer_element_id IN ?", monitoredModIDList).
			Find(&declaredDependencies).Error; err != nil {
			return nil, err
		}
	}

	type expandedDep struct {
		ConsumerModuleID    uint64
		ProviderModuleID    *uint64
		ContractID          *uint64
		ContractServiceName string
		ImplKey             string
		ServiceName         string
		IsExternal          bool
	}
	var expandedDeps []expandedDep
	for _, dep := range declaredDependencies {
		consumerID := uint64(dep.ConsumerElementID)
		if dep.ContractID != nil {
			// DISPATCH 依赖：对该契约下的每一个实现模块分别生成期望依赖（匹配运行期实际服务名 impl.ServiceName）
			impls := contractImplsMap[*dep.ContractID]
			c := contractMap[*dep.ContractID]
			for _, impl := range impls {
				if impl.ModuleElementID == nil || *impl.ModuleElementID == 0 {
					continue
				}
				mID := uint64(*impl.ModuleElementID)
				cID := *dep.ContractID
				svcName := strings.TrimSpace(impl.ServiceName)
				if svcName == "" {
					svcName = c.ServiceName
				}
				expandedDeps = append(expandedDeps, expandedDep{
					ConsumerModuleID:    consumerID,
					ProviderModuleID:    &mID,
					ContractID:          &cID,
					ContractServiceName: c.ServiceName,
					ImplKey:             impl.ImplKey,
					ServiceName:         svcName,
					IsExternal:          false,
				})
			}
		} else if dep.Service != nil {
			var provPtr *uint64
			if dep.Service.ModuleElementID != nil && *dep.Service.ModuleElementID > 0 {
				mID := uint64(*dep.Service.ModuleElementID)
				provPtr = &mID
			}
			var cID *uint64
			var implKey string
			var contractSvcName string
			if dep.Service.ContractID != nil {
				cID = dep.Service.ContractID
				implKey = dep.Service.ImplKey
				if c, ok := contractMap[*dep.Service.ContractID]; ok {
					contractSvcName = c.ServiceName
				}
			}
			expandedDeps = append(expandedDeps, expandedDep{
				ConsumerModuleID:    consumerID,
				ProviderModuleID:    provPtr,
				ContractID:          cID,
				ContractServiceName: contractSvcName,
				ImplKey:             implKey,
				ServiceName:         dep.Service.ServiceName,
				IsExternal:          false,
			})
		} else if dep.IsExternal {
			expandedDeps = append(expandedDeps, expandedDep{
				ConsumerModuleID: consumerID,
				ProviderModuleID: nil,
				ContractID:       nil,
				ImplKey:          "",
				ServiceName:      dep.ExternalService,
				IsExternal:       true,
			})
		}
	}

	// 5. 查询本次 session 的出站RPC 记录 (EGRESS)
	var egressRecords []models.RpcRecord
	if err := db.WithContext(ctx).
		Where("session_id = ? AND direction = ?", sessionID, models.RpcDirEgress).
		Find(&egressRecords).Error; err != nil {
		return nil, err
	}

	// 聚合实测出站调用: key = (srcModID, dstModID, svc, op, mode)
	type callGroupKey struct {
		SrcModID uint64
		DstModID uint64
		Svc      string
		Op       string
		Mode     string
		ProcID   uint64
	}
	type callGroupVal struct {
		count    int64
		sampleID uint64
		candIDs  []uint64
	}
	observedMap := make(map[callGroupKey]*callGroupVal)

	// IMPL_UNRESOLVED 聚合: 实测命中多实现契约但未解析出具体实现模块
	type implUnresolvedGroupKey struct {
		SrcModID   uint64
		ContractID uint64
		Svc        string
		Op         string
		ProcID     uint64
	}
	unresolvedCalls := make(map[implUnresolvedGroupKey]*callGroupVal)

	// 供快速检查某个 (srcModID:dstModID:svc:op) 是否被观测到
	srcCallCount := make(map[string]int64)
	srcCallSample := make(map[string]uint64)

	for _, rec := range egressRecords {
		var srcID uint64
		if rec.SrcModuleID != nil {
			srcID = *rec.SrcModuleID
		}
		var dstID uint64
		if rec.DstModuleID != nil {
			dstID = *rec.DstModuleID
		}
		mode := rec.SrcAttributionMode
		if mode == "" {
			mode = AttributionProcessLevel
		}

		// 检出 IMPL_UNRESOLVED
		if rec.DstContractID != nil && *rec.DstContractID > 0 && dstID == 0 {
			uKey := implUnresolvedGroupKey{
				SrcModID:   srcID,
				ContractID: *rec.DstContractID,
				Svc:        strings.TrimSpace(rec.ServiceName),
				Op:         strings.TrimSpace(rec.Operation),
				ProcID:     rec.ProcessID,
			}
			uVal := unresolvedCalls[uKey]
			if uVal == nil {
				uVal = &callGroupVal{
					count:    0,
					sampleID: rec.ID,
				}
				unresolvedCalls[uKey] = uVal
			}
			uVal.count++
			continue
		}

		key := callGroupKey{
			SrcModID: srcID,
			DstModID: dstID,
			Svc:      strings.TrimSpace(rec.ServiceName),
			Op:       strings.TrimSpace(rec.Operation),
			Mode:     mode,
			ProcID:   rec.ProcessID,
		}

		val := observedMap[key]
		if val == nil {
			var candIDs []uint64
			if len(rec.SrcCandidateModuleIDs) > 0 {
				_ = json.Unmarshal(rec.SrcCandidateModuleIDs, &candIDs)
			}
			val = &callGroupVal{
				count:    0,
				sampleID: rec.ID,
				candIDs:  candIDs,
			}
			observedMap[key] = val
		}
		val.count++

		if srcID > 0 {
			ck := fmt.Sprintf("%d:%d:%s:%s", srcID, dstID, key.Svc, key.Op)
			srcCallCount[ck] += 1
			if srcCallSample[ck] == 0 {
				srcCallSample[ck] = rec.ID
			}
		}
	}

	// 6. 对纳管模块的静态依赖逐边进行评估
	edges := make([]ConsistencyEdgeResult, 0)
	matchedDeclaredCalls := make(map[string]bool)

	for _, dep := range expandedDeps {
		srcModID := dep.ConsumerModuleID
		srcProcID := monitoredModuleIDs[srcModID]
		svc := strings.TrimSpace(dep.ServiceName)
		dstModID := dep.ProviderModuleID

		var dstModIDVal uint64
		if dstModID != nil {
			dstModIDVal = *dstModID
		}

		ckPrefix := fmt.Sprintf("%d:%d:%s:", srcModID, dstModIDVal, svc)
		var obsCount int64
		var sampleID *uint64
		for ck, cnt := range srcCallCount {
			if strings.HasPrefix(ck, ckPrefix) {
				obsCount += cnt
				if sampleID == nil && srcCallSample[ck] > 0 {
					sid := srcCallSample[ck]
					sampleID = &sid
				}
				matchedDeclaredCalls[ck] = true
			}
		}

		if dstModID == nil || dep.IsExternal {
			// 未登记外部接口或无内部供给者 (外部依赖)
			status := StatusNotMonitored
			if obsCount > 0 {
				status = StatusVerified // 外部服务实测捕获出站调用，外部依赖验证合规
			}
			edge := ConsistencyEdgeResult{
				Status:              status,
				SrcModuleID:         &srcModID,
				SrcProcessID:        &srcProcID,
				DstModuleID:         nil,
				ContractID:          dep.ContractID,
				ContractServiceName: dep.ContractServiceName,
				ImplKey:             dep.ImplKey,
				ServiceName:         svc,
				Operation:           "",
				ObservedCallCount:   obsCount,
				SampleRpcRecordID:   sampleID,
			}
			edges = append(edges, edge)
			continue
		}

		dstProcID := moduleProcessMap[*dstModID]

		// 判定 ①: 进程内调用 (INTRA_PROCESS) -> NOT_OBSERVABLE
		if srcProcID > 0 && dstProcID > 0 && srcProcID == dstProcID {
			edge := ConsistencyEdgeResult{
				Status:              StatusNotObservable,
				SrcModuleID:         &srcModID,
				SrcProcessID:        &srcProcID,
				DstModuleID:         dstModID,
				ContractID:          dep.ContractID,
				ContractServiceName: dep.ContractServiceName,
				ImplKey:             dep.ImplKey,
				ServiceName:         svc,
				Operation:           "",
				ObservedCallCount:   obsCount,
				SampleRpcRecordID:   sampleID,
			}
			edges = append(edges, edge)
			continue
		}

		// 判定 ②: 目标供给模块所在物理进程已加入本次监控批次
		if isMonitoredProc[dstProcID] {
			if obsCount > 0 {
				// VERIFIED: 目标与来源均纳管且实测跨进程调用 >= 1 (双端闭环验证合规)
				edge := ConsistencyEdgeResult{
					Status:              StatusVerified,
					SrcModuleID:         &srcModID,
					SrcProcessID:        &srcProcID,
					DstModuleID:         dstModID,
					ContractID:          dep.ContractID,
					ContractServiceName: dep.ContractServiceName,
					ImplKey:             dep.ImplKey,
					ServiceName:         svc,
					Operation:           "",
					ObservedCallCount:   obsCount,
					SampleRpcRecordID:   sampleID,
					AttributionMode:     AttributionUniqueDepend,
				}
				edges = append(edges, edge)
			} else {
				// UNCOVERED: 均纳管但未捕获调用
				edge := ConsistencyEdgeResult{
					Status:              StatusUncovered,
					SrcModuleID:         &srcModID,
					SrcProcessID:        &srcProcID,
					DstModuleID:         dstModID,
					ContractID:          dep.ContractID,
					ContractServiceName: dep.ContractServiceName,
					ImplKey:             dep.ImplKey,
					ServiceName:         svc,
					Operation:           "",
					ObservedCallCount:   0,
					SampleRpcRecordID:   nil,
				}
				edges = append(edges, edge)
			}
			continue
		}

		// 判定 ③: 目标供给模块所在物理进程未加入本次监控批次 (!isMonitoredProc[dstProcID])
		if obsCount > 0 {
			// OUTBOUND_VERIFIED: 单端已出站（源端已监控且实测出站调用 >= 1，但目标供给方物理进程未纳入本次监控）
			edge := ConsistencyEdgeResult{
				Status:              StatusOutboundVerified,
				SrcModuleID:         &srcModID,
				SrcProcessID:        &srcProcID,
				DstModuleID:         dstModID,
				ContractID:          dep.ContractID,
				ContractServiceName: dep.ContractServiceName,
				ImplKey:             dep.ImplKey,
				ServiceName:         svc,
				Operation:           "",
				ObservedCallCount:   obsCount,
				SampleRpcRecordID:   sampleID,
				AttributionMode:     AttributionUniqueDepend,
			}
			edges = append(edges, edge)
		} else {
			// NOT_MONITORED: 目标供给模块所在物理进程未加入本次监控批次，且未捕获调用，不计入未覆盖分母
			edge := ConsistencyEdgeResult{
				Status:              StatusNotMonitored,
				SrcModuleID:         &srcModID,
				SrcProcessID:        &srcProcID,
				DstModuleID:         dstModID,
				ContractID:          dep.ContractID,
				ContractServiceName: dep.ContractServiceName,
				ImplKey:             dep.ImplKey,
				ServiceName:         svc,
				Operation:           "",
				ObservedCallCount:   0,
				SampleRpcRecordID:   nil,
			}
			edges = append(edges, edge)
		}
	}

	// 7. 处理实测中捕获到的未声明调用 (VIOLATION) 与多模块歧义调用 (UNATTRIBUTED)
	for groupKey, val := range observedMap {
		sampleID := val.sampleID
		var sampleIDPtr *uint64
		if sampleID > 0 {
			sampleIDPtr = &sampleID
		}

		// UNATTRIBUTED: 进程级归属，无法区分是哪个模块发出的
		if groupKey.Mode == AttributionProcessLevel || groupKey.SrcModID == 0 {
			procID := groupKey.ProcID
			var dstModPtr *uint64
			if groupKey.DstModID > 0 {
				dstID := groupKey.DstModID
				dstModPtr = &dstID
			}
			edge := ConsistencyEdgeResult{
				Status:             StatusUnattributed,
				SrcModuleID:        nil,
				SrcProcessID:       &procID,
				CandidateModuleIDs: val.candIDs,
				DstModuleID:        dstModPtr,
				ServiceName:        groupKey.Svc,
				Operation:          groupKey.Op,
				ObservedCallCount:  val.count,
				AttributionMode:    groupKey.Mode,
				SampleRpcRecordID:  sampleIDPtr,
			}
			edges = append(edges, edge)
			continue
		}

		// 已确切归属到 SrcModuleID，检查是否属于已知已匹配的声明调用
		ck := fmt.Sprintf("%d:%d:%s:%s", groupKey.SrcModID, groupKey.DstModID, groupKey.Svc, groupKey.Op)
		if matchedDeclaredCalls[ck] {
			// 已在第 6 步生成 VERIFIED / OUTBOUND_VERIFIED 边，更新实际 AttributionMode 即可
			for i := range edges {
				if edges[i].SrcModuleID != nil && *edges[i].SrcModuleID == groupKey.SrcModID &&
					edges[i].ServiceName == groupKey.Svc &&
					(edges[i].Status == StatusVerified || edges[i].Status == StatusOutboundVerified) {
					edges[i].AttributionMode = groupKey.Mode
					break
				}
			}
			continue
		}

		// 未声明该 DEPEND (或调用了未声明/未登记接口) -> VIOLATION
		srcModID := groupKey.SrcModID
		srcProcID := monitoredModuleIDs[srcModID]
		if srcProcID == 0 {
			srcProcID = groupKey.ProcID
		}
		var dstModPtr *uint64
		if groupKey.DstModID > 0 {
			dstID := groupKey.DstModID
			dstModPtr = &dstID
		}

		edge := ConsistencyEdgeResult{
			Status:            StatusViolation,
			SrcModuleID:       &srcModID,
			SrcProcessID:      &srcProcID,
			DstModuleID:       dstModPtr,
			ServiceName:       groupKey.Svc,
			Operation:         groupKey.Op,
			ObservedCallCount: val.count,
			AttributionMode:   groupKey.Mode,
			SampleRpcRecordID: sampleIDPtr,
		}
		edges = append(edges, edge)
	}

	// 7.5 处理 IMPL_UNRESOLVED (实测命中多实现服务契约，但三级降级后仍无法裁决真实提供服务的模块)
	for uKey, uVal := range unresolvedCalls {
		contract, hasContract := contractMap[uKey.ContractID]
		var definerModID *uint64
		if hasContract && contract.DefinerElementID > 0 {
			dID := uint64(contract.DefinerElementID)
			definerModID = &dID
		}
		srcModID := uKey.SrcModID
		var srcModPtr *uint64
		if srcModID > 0 {
			srcModPtr = &srcModID
		}
		procID := uKey.ProcID
		sampleID := uVal.sampleID
		var sampleIDPtr *uint64
		if sampleID > 0 {
			sampleIDPtr = &sampleID
		}
		cID := uKey.ContractID

		edge := ConsistencyEdgeResult{
			Status:            StatusImplUnresolved,
			Category:          StatusImplUnresolved,
			SrcModuleID:       srcModPtr,
			SrcProcessID:      &procID,
			DstModuleID:       definerModID,
			ContractID:        &cID,
			ServiceName:       uKey.Svc,
			Operation:         uKey.Op,
			ObservedCallCount: uVal.count,
			CallCount:         uVal.count,
			SampleRpcRecordID: sampleIDPtr,
			Detail:            "实测调用命中多实现服务契约，但三级降级后仍无法裁决真实提供服务的模块；建议将下游实现进程纳入录制批次或配置静态端点",
		}
		edges = append(edges, edge)
	}

	// 8. 丰富边信息并汇总各状态计数
	for i := range edges {
		edges[i].Category = edges[i].Status
		edges[i].CallCount = edges[i].ObservedCallCount
		if edges[i].SrcModuleID != nil {
			if name, ok := moduleNameMap[*edges[i].SrcModuleID]; ok {
				edges[i].SourceModuleName = name
			}
		}
		if edges[i].DstModuleID != nil {
			if name, ok := moduleNameMap[*edges[i].DstModuleID]; ok {
				edges[i].TargetModuleName = name
			}
		}
		if edges[i].Detail == "" {
			switch edges[i].Status {
			case StatusVerified:
				if edges[i].DstModuleID == nil {
					edges[i].Detail = "实测捕获外部服务出站调用，外部依赖验证合规"
				} else {
					edges[i].Detail = "实测跨模块调用与静态 PROVIDE/DEPEND 声明契约完全吻合"
				}
			case StatusOutboundVerified:
				edges[i].Detail = "实测已捕获源端出站调用，但目标供给方进程未纳入本次监控，待双端纳管后闭环"
			case StatusViolation:
				edges[i].Detail = "实测抓取到调用关系，但静态拓扑架构中未显式声明 DEPEND 依赖"
			case StatusUncovered:
				edges[i].Detail = "静态拓扑已声明依赖契约，但本次录制窗口内未观测到实际调用"
			case StatusNotMonitored:
				edges[i].Detail = "目标供给方进程未纳入本次会话录制监控范围"
			case StatusNotObservable:
				edges[i].Detail = "同进程内部调用或缺乏必要探针插桩"
			case StatusUnattributed:
				edges[i].Detail = "无法将源地址推导归属至具体单一业务模块"
			case StatusImplUnresolved:
				edges[i].Detail = "实测调用命中多实现服务契约，但三级降级后仍无法裁决真实提供服务的模块；建议将下游实现进程纳入录制批次或配置静态端点"
			}
		}
	}

	report := &ConsistencyReportDTO{
		SessionID:          sessionID,
		StaticModelVersion: time.Now(),
		Edges:              edges,
	}

	for _, e := range edges {
		switch e.Status {
		case StatusVerified:
			report.VerifiedCount++
		case StatusOutboundVerified:
			report.OutboundVerifiedCount++
		case StatusViolation:
			report.ViolationCount++
		case StatusUncovered:
			report.UncoveredCount++
		case StatusNotMonitored:
			report.NotMonitoredCount++
		case StatusNotObservable:
			report.NotObservableCount++
		case StatusUnattributed:
			report.UnattributedCount++
		case StatusImplUnresolved:
			report.ImplUnresolvedCount++
		}
	}

	report.Stats = map[string]int{
		string(StatusVerified):         report.VerifiedCount,
		string(StatusOutboundVerified): report.OutboundVerifiedCount,
		string(StatusViolation):        report.ViolationCount,
		string(StatusUncovered):        report.UncoveredCount,
		string(StatusNotMonitored):     report.NotMonitoredCount,
		string(StatusNotObservable):    report.NotObservableCount,
		string(StatusUnattributed):     report.UnattributedCount,
		string(StatusImplUnresolved):   report.ImplUnresolvedCount,
	}

	// 9. 更新 session 表的 TopologyVerifySummary 缓存
	summaryJSON, err := json.Marshal(report)
	if err == nil {
		_ = db.WithContext(ctx).Model(&models.RecordingSession{}).
			Where("id = ?", sessionID).
			Update("topology_verify_summary", datatypes.JSON(summaryJSON)).Error
	}

	return report, nil
}

// ObservedViolationDTO 实测出站边违规明细 DTO (ADR-14, F-27)
type ObservedViolationDTO struct {
	ServiceName string `json:"service_name"`
	Operation   string `json:"operation"`
	DstAddr     string `json:"dst_addr"`
	CallCount   int    `json:"call_count"`
	MatchStatus string `json:"match_status"`
	Reason      string `json:"reason"`
}

// VerifyProcessObservedCalls 校验目标标准架构进程在重放实测期间捕获的出站调用是否合规 (ADR-14, M17, F-27)
// 比对目标 ArchProcess 所装载模块的静态 DEPEND 契约，识别所有未报备的违规出站调用并写入 ReplayTask.ViolationCount
func VerifyProcessObservedCalls(
	ctx context.Context,
	db *gorm.DB,
	archProcessID uint64,
	observedCalls []agentproto.ObservedEgressCall,
) ([]ObservedViolationDTO, error) {
	return VerifyProcessObservedCallsWithSandbox(ctx, db, archProcessID, observedCalls, nil)
}

// VerifyProcessObservedCallsWithSandbox 同时校核 eBPF 实测出站边与 CSG Mock 沙箱内的服务订阅记录 (ADR-21, F-27)
func VerifyProcessObservedCallsWithSandbox(
	ctx context.Context,
	db *gorm.DB,
	archProcessID uint64,
	observedCalls []agentproto.ObservedEgressCall,
	sandboxSubscribedSvcs []string,
) ([]ObservedViolationDTO, error) {
	if len(observedCalls) == 0 && len(sandboxSubscribedSvcs) == 0 {
		return nil, nil
	}

	// 1. 加载目标标准架构进程所属全部功能模块（通过 N:M 绑定关系）
	var bindings []models.ModuleProcessBinding
	if err := db.WithContext(ctx).Where("arch_process_id = ?", archProcessID).Find(&bindings).Error; err != nil {
		return nil, fmt.Errorf("查询架构进程所属模块失败: %w", err)
	}

	modIDs := make([]uint, 0, len(bindings))
	for _, b := range bindings {
		modIDs = append(modIDs, b.ModuleElementID)
	}

	allowedServices := make(map[string]bool)
	addAllowed := func(raw string) {
		svc := strings.TrimSpace(raw)
		if svc != "" {
			allowedServices[svc] = true
			allowedServices[archsnap.StripCSGPIDSuffix(svc)] = true
		}
	}
	if len(modIDs) > 0 {
		// 2. 加载模块所声明的静态依赖服务 (DEPEND / DISPATCH)
		var deps []models.ModuleDependency
		if err := db.WithContext(ctx).Preload("Service").Preload("Contract").Where("consumer_element_id IN ?", modIDs).Find(&deps).Error; err != nil {
			return nil, fmt.Errorf("查询模块依赖关系失败: %w", err)
		}
		contractIDs := make([]uint64, 0)
		contractIDSeen := make(map[uint64]struct{})
		for _, dep := range deps {
			if dep.Service != nil {
				addAllowed(dep.Service.ServiceName)
				addAllowed(dep.Service.ProtoServiceName)
			}
			if dep.Contract != nil {
				addAllowed(dep.Contract.ServiceName)
			}
			if dep.ContractID != nil && *dep.ContractID > 0 {
				if _, ok := contractIDSeen[*dep.ContractID]; !ok {
					contractIDSeen[*dep.ContractID] = struct{}{}
					contractIDs = append(contractIDs, *dep.ContractID)
				}
			}
			if dep.IsExternal && dep.ExternalService != "" {
				addAllowed(dep.ExternalService)
			}
		}
		if len(contractIDs) > 0 {
			var contractImpls []models.ModuleService
			if err := db.WithContext(ctx).Where("contract_id IN ?", contractIDs).Find(&contractImpls).Error; err != nil {
				return nil, fmt.Errorf("查询多实现契约服务实例失败: %w", err)
			}
			for _, impl := range contractImpls {
				addAllowed(impl.ServiceName)
				addAllowed(impl.ProtoServiceName)
			}
		}

		// 3. 同时也允许本进程所属模块自身对外供给的服务 (PROVIDE，进程内自我调用)
		var provs []models.ModuleService
		if err := db.WithContext(ctx).Where("module_element_id IN ?", modIDs).Find(&provs).Error; err != nil {
			return nil, fmt.Errorf("查询模块供给服务失败: %w", err)
		}
		for _, p := range provs {
			addAllowed(p.ServiceName)
			addAllowed(p.ProtoServiceName)
		}
	}

	// 4. 比对实测出站调用，检出未报备违规调用 (VIOLATION)
	var violations []ObservedViolationDTO
	for _, c := range observedCalls {
		svc := strings.TrimSpace(c.ServiceName)
		if svc == "" {
			continue
		}
		if !allowedServices[svc] && !allowedServices[archsnap.StripCSGPIDSuffix(svc)] {
			violations = append(violations, ObservedViolationDTO{
				ServiceName: c.ServiceName,
				Operation:   c.Operation,
				DstAddr:     c.DstAddr,
				CallCount:   c.CallCount,
				MatchStatus: c.MatchStatus,
				Reason:      fmt.Sprintf("未在标准进程装载模块的静态 DEPEND 契约中报备下游服务 [%s]", c.ServiceName),
			})
		}
	}

	// 5. 审计 CSG Mock 沙箱内捕获到的 SUB 服务订阅列表 (F-27)
	seenSub := make(map[string]struct{})
	for _, rawSub := range sandboxSubscribedSvcs {
		svc := strings.TrimSpace(rawSub)
		if svc == "" {
			continue
		}
		if _, dup := seenSub[svc]; dup {
			continue
		}
		seenSub[svc] = struct{}{}
		if !allowedServices[svc] && !allowedServices[archsnap.StripCSGPIDSuffix(svc)] {
			violations = append(violations, ObservedViolationDTO{
				ServiceName: svc,
				Operation:   "CSG_SUB",
				CallCount:   1,
				MatchStatus: "SANDBOX_SUB",
				Reason:      fmt.Sprintf("CSG Mock 沙箱检出未在静态 DEPEND 契约报备的服务订阅 [%s]", svc),
			})
		}
	}

	return violations, nil
}
