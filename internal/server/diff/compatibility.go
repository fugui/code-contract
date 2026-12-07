package diff

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"code-contract/models"
	"code-contract/pkg/agentproto"
)

var (
	ErrForbiddenPrivateSession        = errors.New("403 Forbidden: 无权使用他人的私有录制素材")
	ErrForbiddenPrivateAgent          = errors.New("403 Forbidden: 无权在他人私有 Agent 上执行重放")
	ErrSourceProcessSnapshotNotFound  = errors.New("400 Bad Request: 录制会话中未找到源进程快照")
	ErrClientOnlyReplayTarget         = errors.New("400 Bad Request: 目标进程为纯客户端无监听端口，无法接收调用注入")
	ErrIncompatibleReplayTargetModule = errors.New("400 Bad Request: 目标进程未承载请求所需的全部功能模块")
)

// ValidateReplayProcessCompatibility 校验录制源进程选定报文能否安全重放到目标挂载进程 targetProc (F-12.1, SC-07, ADR-09)
func ValidateReplayProcessCompatibility(
	callerID uint,
	isAdmin bool,
	session *models.RecordingSession,
	selectedRecords []models.RpcRecord,
	sourceSnap *models.ProcessSnapshotItem, // 优先从 session.ProcessSnapshots 提取
	targetProc *models.Process,
	targetAgent *models.Agent,
	archProcModules map[uint64][]uint64, // key: ArchProcessID -> []ModuleID
	provideMap map[string]uint64, // key: "serviceName" 或 "serviceName:operation" -> DstModuleID
) error {
	return ValidateReplayProcessCompatibilityWithStrategy(
		callerID, isAdmin, session, selectedRecords, sourceSnap, targetProc, targetAgent, archProcModules, provideMap, agentproto.CSGStrategyPassthrough,
	)
}

// ValidateReplayProcessCompatibilityWithStrategy 在兼容校验中感知 CSG 重放策略（CLIENT_INJECT 依赖 CSG Sub 动态寻址，放行静态 ListenPort=0 以由 Agent 返回精确 422 诊断）
func ValidateReplayProcessCompatibilityWithStrategy(
	callerID uint,
	isAdmin bool,
	session *models.RecordingSession,
	selectedRecords []models.RpcRecord,
	sourceSnap *models.ProcessSnapshotItem, // 优先从 session.ProcessSnapshots 提取
	targetProc *models.Process,
	targetAgent *models.Agent,
	archProcModules map[uint64][]uint64, // key: ArchProcessID -> []ModuleID
	provideMap map[string]uint64, // key: "serviceName" 或 "serviceName:operation" -> DstModuleID
	strategy agentproto.CSGReplayStrategy,
) error {
	return ValidateReplayProcessCompatibilityWithOptions(
		callerID, isAdmin, session, selectedRecords, sourceSnap, targetProc, targetAgent, archProcModules, provideMap, strategy, false,
	)
}

// ValidateReplayProcessCompatibilityWithOptions 支持基于运行时 CSG/显式拨号目标放行静态 ListenPort=0 进程交由 Agent D1 解析
func ValidateReplayProcessCompatibilityWithOptions(
	callerID uint,
	isAdmin bool,
	session *models.RecordingSession,
	selectedRecords []models.RpcRecord,
	sourceSnap *models.ProcessSnapshotItem,
	targetProc *models.Process,
	targetAgent *models.Agent,
	archProcModules map[uint64][]uint64,
	provideMap map[string]uint64,
	strategy agentproto.CSGReplayStrategy,
	allowDynamicDialTarget bool,
) error {
	if session == nil || targetProc == nil || targetAgent == nil {
		return errors.New("400 Bad Request: 缺少必要参数")
	}

	// 1. 录制素材与目标 Agent 的公私域归属防越权校验 (Anti-IDOR)
	if session.Scope == models.ScopePrivate && session.OwnerID != callerID && !isAdmin {
		return ErrForbiddenPrivateSession
	}
	if targetAgent.Scope == models.ScopePrivate && (targetAgent.OwnerID == nil || *targetAgent.OwnerID != callerID) && !isAdmin {
		return ErrForbiddenPrivateAgent
	}

	// 2. 如果 sourceSnap 为 nil，尝试从 session.ProcessSnapshots 解析
	if sourceSnap == nil && len(session.ProcessSnapshots) > 0 {
		var snapshots []models.ProcessSnapshotItem
		if err := json.Unmarshal(session.ProcessSnapshots, &snapshots); err == nil && len(snapshots) > 0 {
			sourceSnap = &snapshots[0]
		}
	}
	if sourceSnap == nil {
		return ErrSourceProcessSnapshotNotFound
	}

	// 3. 目标挂载进程必须具备有效监听端口 (> 0，纯客户端进程无法接收重放注入；CLIENT_INJECT 或显式环境/目标地址交由 Agent D1 动态寻址)
	if strategy != agentproto.CSGStrategyClientInject &&
		!(allowDynamicDialTarget && targetProc.ObservedRole != "CLIENT") &&
		targetProc.EffectiveListenPort <= 0 {
		return ErrClientOnlyReplayTarget
	}

	// 4. 原地同挂载实例 或 挂载同一标准架构进程蓝图 (ArchProcessID 相等) 天然 100% 同构兼容！
	if (sourceSnap.ProcessID > 0 && sourceSnap.ProcessID == targetProc.ID) ||
		(sourceSnap.ArchProcessID > 0 && targetProc.ArchProcessID > 0 && sourceSnap.ArchProcessID == targetProc.ArchProcessID) {
		return nil
	}

	// 5. 跨架构进程重构演进场景：校验目标进程是否完整承载选定请求命中的全部公共架构模块
	targetModSet := make(map[uint64]struct{})
	if targetProc.ArchProcessID > 0 && archProcModules != nil {
		for _, mid := range archProcModules[targetProc.ArchProcessID] {
			targetModSet[mid] = struct{}{}
		}
	}

	requiredMods := make(map[uint64]struct{})
	hasUnregisteredIface := false

	for _, rec := range selectedRecords {
		if rec.DstModuleID != nil && *rec.DstModuleID > 0 {
			requiredMods[*rec.DstModuleID] = struct{}{}
			continue
		}
		svc := strings.TrimSpace(rec.ServiceName)
		normSvc := agentproto.StripRuntimePIDSuffix(svc)
		opName := strings.TrimSpace(rec.Operation)
		keyOp := svc + ":" + opName
		normKeyOp := normSvc + ":" + opName
		if dstModID, ok := provideMap[svc]; ok {
			requiredMods[dstModID] = struct{}{}
		} else if dstModID, ok := provideMap[keyOp]; ok {
			requiredMods[dstModID] = struct{}{}
		} else if normSvc != "" && normSvc != svc {
			if dstModID, ok := provideMap[normSvc]; ok {
				requiredMods[dstModID] = struct{}{}
			} else if dstModID, ok := provideMap[normKeyOp]; ok {
				requiredMods[dstModID] = struct{}{}
			} else {
				hasUnregisteredIface = true
			}
		} else {
			hasUnregisteredIface = true
		}
	}

	if hasUnregisteredIface || len(requiredMods) == 0 {
		sourceMods := make(map[uint64]struct{})
		for _, mid := range sourceSnap.ModuleIDs {
			sourceMods[mid] = struct{}{}
		}
		if len(sourceMods) == 0 && archProcModules != nil && sourceSnap.ArchProcessID > 0 {
			for _, mid := range archProcModules[sourceSnap.ArchProcessID] {
				sourceMods[mid] = struct{}{}
			}
		}
		if len(sourceMods) == 0 {
			return ErrIncompatibleReplayTargetModule
		}
		for sm := range sourceMods {
			if _, ok := targetModSet[sm]; !ok {
				return fmt.Errorf("%w: 缺失源进程公共模块 ID=%d", ErrIncompatibleReplayTargetModule, sm)
			}
		}
		return nil
	}

	for rm := range requiredMods {
		if _, ok := targetModSet[rm]; !ok {
			return fmt.Errorf("%w: 目标进程缺少公共模块 ID=%d", ErrIncompatibleReplayTargetModule, rm)
		}
	}
	return nil
}
