package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"code-contract/internal/server/topology"
	"code-contract/models"
	"code-contract/pkg/agentproto"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// ViolatedProcessStat 违规标准架构进程统计
type ViolatedProcessStat struct {
	ArchProcessID   uint64 `json:"arch_process_id"`
	ArchProcessCode string `json:"arch_process_code"`
	ArchProcessName string `json:"arch_process_name"`
	ViolationCount  int    `json:"violation_count"`
	SubsystemID     uint64 `json:"subsystem_id,omitempty"`
	SubsystemName   string `json:"subsystem_name,omitempty"`
}

// OrphanServiceSummary 未认领孤儿服务契约摘要
type OrphanServiceSummary struct {
	ServiceName    string `json:"service_name"`
	SchemaID       uint64 `json:"schema_id"`
	SchemaName     string `json:"schema_name"`
	OperationCount int    `json:"operation_count"`
}

// HealthScoreDTO 三维封顶健康指数
type HealthScoreDTO struct {
	Total              int      `json:"total"`
	Grade              string   `json:"grade"` // EXCELLENT | GOOD | SUBHEALTH | CRITICAL
	ArchSubScore       int      `json:"arch_sub_score"`
	AssetSubScore      int      `json:"asset_sub_score"`
	RegressionSubScore int      `json:"regression_sub_score"`
	ActionHints        []string `json:"action_hints"`
}

// DriftRadarDTO 架构漂移雷达
type DriftRadarDTO struct {
	VerifiedEdges        int                   `json:"verified_edges"`
	ActiveViolationEdges int                   `json:"active_violation_edges"`
	TopViolatedProcesses []ViolatedProcessStat `json:"top_violated_processes"`
}

// ContractAssetsDTO 契约资产认领看板
type ContractAssetsDTO struct {
	TotalActiveServices            int                    `json:"total_active_services"`
	ClaimedServices                int                    `json:"claimed_services"`
	OrphanServices                 int                    `json:"orphan_services"`
	ClaimedRatio                   float64                `json:"claimed_ratio"`
	DesignModuleOwnedServices      int                    `json:"design_module_owned_services"`
	DesignSubsystemCoveredServices int                    `json:"design_subsystem_covered_services"`
	DesignCoverageRatio            float64                `json:"design_coverage_ratio"`
	TopOrphanServices              []OrphanServiceSummary `json:"top_orphan_services"`
	MultiImplContractCount         int                    `json:"multi_impl_contract_count"`
	MultiImplServiceCount          int                    `json:"multi_impl_service_count"`
}

// RegressionDefenseDTO 防劣化回归防线
type RegressionDefenseDTO struct {
	GateEvaluations30d         int     `json:"gate_evaluations_30d"`
	BlockedCount30d            int     `json:"blocked_count_30d"`
	PassRate30d                float64 `json:"pass_rate_30d"`
	UnhealthySuiteProcesses7d  int     `json:"unhealthy_suite_processes_7d"`
	HasEvaluations30d          bool    `json:"has_evaluations_30d"`
	ActiveGoldenSuiteCount     int     `json:"active_golden_suite_count"`
	GoldenCoveredServices      int     `json:"golden_covered_services"`
	GoldenServiceCoverageRatio float64 `json:"golden_service_coverage_ratio"`
}

// RemediationConvergenceDTO ADR-35 Phase 3 存量源码整改收敛率聚合指标（独立归口 StaticComplianceDTO，严禁改动 40+30+30 HealthScore）
type RemediationConvergenceDTO struct {
	TotalReposWithPlans  int     `json:"total_repos_with_plans"`
	PendingReviewCount   int     `json:"pending_review_count"`    // DRAFT + IN_REVIEW
	ReadyOrInProgress    int     `json:"ready_or_in_progress"`    // APPROVED + PARTIALLY_APPROVED
	VerifiedPlanCount    int     `json:"verified_plan_count"`     // VERIFIED
	TotalAutoFixItems    int     `json:"total_auto_fix_items"`    // 有效自动修复建议总条数（优先取 ApprovedAutoFixCount，未审批取 L1Count）
	VerifiedAutoFixItems int     `json:"verified_auto_fix_items"` // 已核销条数
	ConvergenceRate      float64 `json:"convergence_rate"`        // 0.0 ~ 100.0（零整改项时为 100.0）
}

// StaticComplianceDTO F-24 静态合规与 MR 门禁独立聚合卡片 DTO（保持 40+30+30 HealthScore 绝对不变）
type StaticComplianceDTO struct {
	ComplianceScore        float64                    `json:"compliance_score"`        // 0.0 ~ 100.0
	CommentCoverageRate    float64                    `json:"comment_coverage_rate"`   // 0.0 ~ 100.0
	NamingPassRate         float64                    `json:"naming_pass_rate"`        // 0.0 ~ 100.0
	DuplicateGroupCount    int                        `json:"duplicate_group_count"`   // AST 结构体重复簇数
	PendingVocabTerms      int                        `json:"pending_vocab_terms"`     // 待审批 LLM/手工词条数
	RecentMRBlockedCount   int                        `json:"recent_mr_blocked_count"` // 近 7 天 MR 门禁阻断次数
	TotalProtoFiles        int                        `json:"total_proto_files"`       // 纳入统计的活跃 .proto 文件数
	RemediationConvergence *RemediationConvergenceDTO `json:"remediation_convergence,omitempty"`
}

// EventChannelSummaryDTO PUB/SUB 契约事件通道治理摘要（独立卡片展示，严禁改动 40+30+30 HealthScore）
type EventChannelSummaryDTO struct {
	TotalBindings        int `json:"total_bindings"`
	EnabledBindings      int `json:"enabled_bindings"`
	StatefulBindings     int `json:"stateful_bindings"`
	CapturedEvents7d     int `json:"captured_events_7d"`
	AttributedEvents7d   int `json:"attributed_events_7d"`
	UnattributedEvents7d int `json:"unattributed_events_7d"`
	InjectReadyAgents    int `json:"inject_ready_agents"`
	ProbeReadyAgents     int `json:"probe_ready_agents"`
	ActiveGrants         int `json:"active_grants"`
}

// DashboardOverviewDTO 全景治理大盘响应 DTO
type DashboardOverviewDTO struct {
	HealthScore       HealthScoreDTO              `json:"health_score"`
	DriftRadar        DriftRadarDTO               `json:"drift_radar"`
	ContractAssets    ContractAssetsDTO           `json:"contract_assets"`
	RegressionDefense RegressionDefenseDTO        `json:"regression_defense"`
	StaticCompliance  StaticComplianceDTO         `json:"static_compliance"`
	FiveStateRadar    *topology.FiveStateRadarDTO `json:"five_state_radar,omitempty"`
	EventChannel      *EventChannelSummaryDTO     `json:"event_channel,omitempty"`
}

type hintItem struct {
	hint      string
	lostScore int
}

// GetOverview 计算并返回全景治理大盘聚合数据（默认 product_id=0 兼容旧调用）
func GetOverview(ctx context.Context, db *gorm.DB, subsystemID *uint64) (*DashboardOverviewDTO, error) {
	return GetOverviewForProduct(ctx, db, 0, subsystemID)
}

// GetOverviewForProduct 按 product_id 与可选 subsystemID 严格隔离聚合全景治理大盘指标 (零 N+1，零扫描 rpc_records bytea)
func GetOverviewForProduct(ctx context.Context, db *gorm.DB, productID uint, subsystemID *uint64) (*DashboardOverviewDTO, error) {
	overview := &DashboardOverviewDTO{
		HealthScore: HealthScoreDTO{
			Total:              100,
			Grade:              "EXCELLENT",
			ArchSubScore:       40,
			AssetSubScore:      30,
			RegressionSubScore: 30,
			ActionHints:        make([]string, 0),
		},
		DriftRadar: DriftRadarDTO{
			VerifiedEdges:        0,
			ActiveViolationEdges: 0,
			TopViolatedProcesses: make([]ViolatedProcessStat, 0),
		},
		ContractAssets: ContractAssetsDTO{
			TotalActiveServices: 0,
			ClaimedServices:     0,
			OrphanServices:      0,
			ClaimedRatio:        1.0,
			TopOrphanServices:   make([]OrphanServiceSummary, 0),
		},
		RegressionDefense: RegressionDefenseDTO{
			GateEvaluations30d:        0,
			BlockedCount30d:           0,
			PassRate30d:               1.0,
			UnhealthySuiteProcesses7d: 0,
		},
		StaticCompliance: StaticComplianceDTO{
			ComplianceScore:     100.0,
			CommentCoverageRate: 100.0,
			NamingPassRate:      100.0,
		},
	}

	// 1. 查询平台子系统、功能模块与 N:M 标准架构进程映射
	archSnap, err := topology.LoadProductArchSnapshot(db.WithContext(ctx), productID)
	if err != nil {
		return nil, fmt.Errorf("加载平台架构快照失败: %w", err)
	}
	subsystemNameMap := make(map[uint64]string)
	modSubsystemMap := make(map[uint64]uint64)
	modArchProcsMap := make(map[uint64]map[uint64]bool)
	procModulesMap := make(map[uint64][]uint64)
	subsystemModuleIDs := make(map[uint64]bool)
	targetArchProcIDMap := make(map[uint64]bool)

	for _, el := range archSnap.Elements {
		if el.Type == models.ArchElemTypeSubsystem {
			subsystemNameMap[uint64(el.ID)] = el.DisplayName()
		}
	}
	for _, el := range archSnap.Elements {
		if el.Type != models.ArchElemTypeModule {
			continue
		}
		mID := uint64(el.ID)
		var subID uint64
		if sub := archSnap.SubsystemOf(el.ID); sub != nil {
			subID = uint64(sub.ID)
		}
		modSubsystemMap[mID] = subID
		boundAPs := archSnap.BoundArchProcessIDs(el.ID)
		if len(boundAPs) > 0 {
			procSet := make(map[uint64]bool, len(boundAPs))
			for _, apID := range boundAPs {
				procSet[apID] = true
				procModulesMap[apID] = append(procModulesMap[apID], mID)
			}
			modArchProcsMap[mID] = procSet
		}
		if subsystemID != nil && *subsystemID > 0 {
			if subID == *subsystemID {
				subsystemModuleIDs[mID] = true
				for _, apID := range boundAPs {
					targetArchProcIDMap[apID] = true
				}
			}
		} else {
			subsystemModuleIDs[mID] = true
			for _, apID := range boundAPs {
				targetArchProcIDMap[apID] = true
			}
		}
	}

	var archProcesses []models.ArchProcess
	if err := db.WithContext(ctx).Where("product_id = ?", productID).Find(&archProcesses).Error; err != nil {
		return nil, fmt.Errorf("查询标准架构进程失败: %w", err)
	}
	archProcMap := make(map[uint64]models.ArchProcess, len(archProcesses))
	for _, ap := range archProcesses {
		archProcMap[ap.ID] = ap
	}

	// 2. 架构防漂移子分 S_arch 与漂移雷达计算
	// 统计防污染：仅查询当前产品 scope = 'SHARED' 且已具备核验摘要的批次
	type sessionMeta struct {
		ID                    uint64
		Scope                 string
		Status                string
		ProcessSnapshots      datatypes.JSON
		TopologyVerifySummary datatypes.JSON
		StoppedAt             *time.Time
		CreatedAt             time.Time
	}

	var sharedSessions []sessionMeta
	if err := db.WithContext(ctx).Model(&models.RecordingSession{}).
		Select("id, scope, status, process_snapshots, topology_verify_summary, stopped_at, created_at").
		Where("product_id = ? AND scope = ? AND topology_verify_summary IS NOT NULL", productID, models.ScopeShared).
		Order("stopped_at DESC NULLS LAST, created_at DESC, id DESC").
		Find(&sharedSessions).Error; err != nil {
		return nil, fmt.Errorf("查询共享核验报告批次失败: %w", err)
	}

	// 为每个标准架构进程寻找最近一次有效的核验批次
	type procEdgeViolation struct {
		srcModuleID uint64
		serviceName string
	}

	verifiedEdgeSet := make(map[string]bool)
	violationEdgeSet := make(map[string]bool)
	procViolations := make(map[uint64]map[string]bool)

	// 遍历所有目标标准进程
	for procID := range targetArchProcIDMap {
		// 寻找包含该 procID 的最新批次
		for _, sess := range sharedSessions {
			var snapshots []models.ProcessSnapshotItem
			if len(sess.ProcessSnapshots) > 0 {
				_ = json.Unmarshal(sess.ProcessSnapshots, &snapshots)
			}
			hasProc := false
			procSnapshotModuleIDs := make(map[uint64]bool)
			for _, snap := range snapshots {
				if snap.ArchProcessID == procID {
					hasProc = true
					for _, mid := range snap.ModuleIDs {
						procSnapshotModuleIDs[mid] = true
					}
				}
			}

			// 如果快照中没有，检查该进程名下的模块
			if !hasProc {
				for _, mid := range procModulesMap[procID] {
					procSnapshotModuleIDs[mid] = true
				}
			}

			// 解析核验摘要中的边
			var report topology.ConsistencyReportDTO
			if err := json.Unmarshal(sess.TopologyVerifySummary, &report); err != nil {
				continue
			}

			// 检查边是否属于该进程
			procMatchedInSession := false
			for _, edge := range report.Edges {
				edgeBelongsToProc := false
				if edge.SrcModuleID != nil {
					if procSnapshotModuleIDs[*edge.SrcModuleID] {
						edgeBelongsToProc = true
					} else if apSet, ok := modArchProcsMap[*edge.SrcModuleID]; ok && apSet[procID] {
						edgeBelongsToProc = true
					}
				}
				if edgeBelongsToProc {
					procMatchedInSession = true
					edgeKey := fmt.Sprintf("%d:%s", ptrUint64Val(edge.SrcModuleID), edge.ServiceName)
					if edge.Status == topology.StatusVerified {
						verifiedEdgeSet[edgeKey] = true
					} else if edge.Status == topology.StatusViolation {
						violationEdgeSet[edgeKey] = true
						if procViolations[procID] == nil {
							procViolations[procID] = make(map[string]bool)
						}
						procViolations[procID][edgeKey] = true
					}
				}
			}

			// 若该批次覆盖了当前进程，则此批次即为该进程最近一次有效核验，停止向后追溯历史批次
			if hasProc || procMatchedInSession {
				break
			}
		}
	}

	overview.DriftRadar.VerifiedEdges = len(verifiedEdgeSet)
	overview.DriftRadar.ActiveViolationEdges = len(violationEdgeSet)

	// S_arch = max(0, 40 - ActiveViolationEdges * 10)
	overview.HealthScore.ArchSubScore = 40 - overview.DriftRadar.ActiveViolationEdges*10
	if overview.HealthScore.ArchSubScore < 0 {
		overview.HealthScore.ArchSubScore = 0
	}

	// 组装 TOP 违规进程
	topViolated := make([]ViolatedProcessStat, 0, len(procViolations))
	for procID, vMap := range procViolations {
		vCount := len(vMap)
		if vCount == 0 {
			continue
		}
		ap := archProcMap[procID]
		stat := ViolatedProcessStat{
			ArchProcessID:   procID,
			ArchProcessCode: ap.Code,
			ArchProcessName: ap.Name,
			ViolationCount:  vCount,
		}
		// 寻找所属子系统
		for _, mid := range procModulesMap[procID] {
			if subID, ok := modSubsystemMap[mid]; ok && subID > 0 {
				stat.SubsystemID = subID
				stat.SubsystemName = subsystemNameMap[subID]
				break
			}
		}
		topViolated = append(topViolated, stat)
	}

	sort.Slice(topViolated, func(i, j int) bool {
		if topViolated[i].ViolationCount != topViolated[j].ViolationCount {
			return topViolated[i].ViolationCount > topViolated[j].ViolationCount
		}
		return topViolated[i].ArchProcessID < topViolated[j].ArchProcessID
	})

	if len(topViolated) > 5 {
		topViolated = topViolated[:5]
	}
	overview.DriftRadar.TopViolatedProcesses = topViolated

	// 3. 契约资产认领子分 S_asset 与契约看板计算
	// 查询所有激活的 ProtoSchema（排除 service_count = 0 的 BASE_LIB）
	var activeSchemas []models.ProtoSchema
	if err := db.WithContext(ctx).Where("product_id = ? AND is_active = true AND NOT (category = 'BASE_LIB' AND service_count = 0)", productID).Find(&activeSchemas).Error; err != nil {
		return nil, fmt.Errorf("查询生效描述集失败: %w", err)
	}
	activeSchemaMap := make(map[uint64]models.ProtoSchema, len(activeSchemas))
	activeSchemaIDs := make([]uint64, 0, len(activeSchemas))
	for _, s := range activeSchemas {
		activeSchemaMap[s.ID] = s
		activeSchemaIDs = append(activeSchemaIDs, s.ID)
	}

	type activeServiceInfo struct {
		serviceName    string
		schemaID       uint64
		schemaName     string
		protoFile      string
		operationCount int
	}

	activeServicesMap := make(map[string]*activeServiceInfo)
	if len(activeSchemaIDs) > 0 {
		var activeOps []models.ProtoOperation
		if err := db.WithContext(ctx).Where("product_id = ? AND is_active = true AND schema_id IN ?", productID, activeSchemaIDs).Find(&activeOps).Error; err != nil {
			return nil, fmt.Errorf("查询生效方法映射失败: %w", err)
		}
		for _, op := range activeOps {
			svc, ok := activeServicesMap[op.ServiceName]
			if !ok {
				schName := ""
				if sch, found := activeSchemaMap[op.SchemaID]; found {
					schName = sch.Name
					if schName == "" {
						schName = sch.FileName
					}
				}
				svc = &activeServiceInfo{
					serviceName:    op.ServiceName,
					schemaID:       op.SchemaID,
					schemaName:     schName,
					protoFile:      op.ProtoFile,
					operationCount: 0,
				}
				activeServicesMap[op.ServiceName] = svc
			}
			svc.operationCount++
		}
	}

	// ADR-38 M64: 批量映射设计期模块归属率与子系统托底覆盖率（不改变主 HealthScore 40+30+30 公式）
	if len(activeServicesMap) > 0 {
		repoIDSet := make(map[uint64]bool)
		schemaRepoByID := make(map[uint64]uint64, len(activeSchemas))
		for _, sc := range activeSchemas {
			if sc.GitRepoID != nil && *sc.GitRepoID > 0 {
				schemaRepoByID[sc.ID] = *sc.GitRepoID
				repoIDSet[*sc.GitRepoID] = true
			}
		}
		var pfLookup map[string]models.ProtoFile
		if len(repoIDSet) > 0 {
			rids := make([]uint64, 0, len(repoIDSet))
			for rid := range repoIDSet {
				rids = append(rids, rid)
			}
			var pfiles []models.ProtoFile
			if err := db.WithContext(ctx).Where("git_repo_id IN ? AND is_deleted = false AND is_external_copy = false", rids).Find(&pfiles).Error; err == nil {
				pfLookup = models.BuildProtoFileLookupMap(pfiles)
			}
		}
		modOwned := 0
		subCovered := 0
		for _, info := range activeServicesMap {
			gitRepoID := schemaRepoByID[info.schemaID]
			cleaned := models.CleanProtoRelPath(info.protoFile)
			if gitRepoID == 0 || cleaned == "" || len(pfLookup) == 0 {
				continue
			}
			if pf, ok := pfLookup[fmt.Sprintf("%d|%s", gitRepoID, cleaned)]; ok {
				if pf.OwnerElementID != nil && *pf.OwnerElementID > 0 {
					modOwned++
					subCovered++
				} else if pf.OwnerSubsystemElementID != nil && *pf.OwnerSubsystemElementID > 0 {
					subCovered++
				}
			}
		}
		overview.ContractAssets.DesignModuleOwnedServices = modOwned
		overview.ContractAssets.DesignSubsystemCoveredServices = subCovered
		overview.ContractAssets.DesignCoverageRatio = math.Round((float64(modOwned)/float64(len(activeServicesMap)))*10000) / 10000
	}

	// 查询已被 FM 认领的 ModuleService
	var modServices []models.ModuleService
	if err := db.WithContext(ctx).Preload("Contract").Where("product_id = ?", productID).Find(&modServices).Error; err != nil {
		return nil, fmt.Errorf("查询模块服务失败: %w", err)
	}

	claimedServicesMap := make(map[string]bool)
	subsystemClaimedCanonical := make(map[string]bool)
	for _, ms := range modServices {
		if ms.ModuleElementID == nil || *ms.ModuleElementID == 0 {
			continue
		}
		if subID, ok := modSubsystemMap[uint64(*ms.ModuleElementID)]; ok {
			if subsystemID != nil && *subsystemID > 0 {
				if subID == *subsystemID {
					canonical := strings.TrimSpace(ms.ProtoServiceName)
					if canonical == "" && ms.Contract != nil {
						canonical = strings.TrimSpace(ms.Contract.ServiceName)
					}
					if canonical == "" {
						canonical = strings.TrimSpace(ms.ServiceName)
					}
					if canonical != "" {
						subsystemClaimedCanonical[canonical] = true
					}
				}
			} else {
				if s := strings.TrimSpace(ms.ServiceName); s != "" {
					claimedServicesMap[s] = true
				}
				if p := strings.TrimSpace(ms.ProtoServiceName); p != "" {
					claimedServicesMap[p] = true
				}
				if ms.Contract != nil {
					if cs := strings.TrimSpace(ms.Contract.ServiceName); cs != "" {
						claimedServicesMap[cs] = true
					}
				}
			}
		}
	}

	if subsystemID != nil && *subsystemID > 0 {
		// 子系统视角：仅计算本子系统提供的服务（按规范服务名去重，防止 ServiceName 与 ProtoServiceName 双计）
		claimedCount := len(subsystemClaimedCanonical)
		overview.ContractAssets.TotalActiveServices = claimedCount
		overview.ContractAssets.ClaimedServices = claimedCount
		overview.ContractAssets.OrphanServices = 0
		overview.ContractAssets.ClaimedRatio = 1.0
		overview.HealthScore.AssetSubScore = 30
		overview.ContractAssets.TopOrphanServices = make([]OrphanServiceSummary, 0)
	} else {
		// 全局视角：统计全系统生效服务与认领率
		totalActive := len(activeServicesMap)
		claimedCount := 0
		orphanList := make([]OrphanServiceSummary, 0)

		for svcName, info := range activeServicesMap {
			if claimedServicesMap[svcName] {
				claimedCount++
			} else {
				orphanList = append(orphanList, OrphanServiceSummary{
					ServiceName:    svcName,
					SchemaID:       info.schemaID,
					SchemaName:     info.schemaName,
					OperationCount: info.operationCount,
				})
			}
		}

		overview.ContractAssets.TotalActiveServices = totalActive
		overview.ContractAssets.ClaimedServices = claimedCount
		overview.ContractAssets.OrphanServices = totalActive - claimedCount

		if totalActive == 0 {
			overview.ContractAssets.ClaimedRatio = 1.0
			overview.HealthScore.AssetSubScore = 30
		} else {
			ratio := float64(claimedCount) / float64(totalActive)
			overview.ContractAssets.ClaimedRatio = math.Round(ratio*10000) / 10000
			assetScore := int(math.Round(30.0 * ratio))
			if assetScore < 0 {
				assetScore = 0
			}
			if assetScore > 30 {
				assetScore = 30
			}
			overview.HealthScore.AssetSubScore = assetScore
		}

		sort.Slice(orphanList, func(i, j int) bool {
			if orphanList[i].OperationCount != orphanList[j].OperationCount {
				return orphanList[i].OperationCount > orphanList[j].OperationCount
			}
			return orphanList[i].ServiceName < orphanList[j].ServiceName
		})

		if len(orphanList) > 10 {
			orphanList = orphanList[:10]
		}
		overview.ContractAssets.TopOrphanServices = orphanList
	}

	// 统计多实现服务契约数量与实现数量 (M20)
	var contractCount int64
	_ = db.WithContext(ctx).Model(&models.ServiceContract{}).Where("product_id = ?", productID).Count(&contractCount).Error
	var multiImplCount int64
	_ = db.WithContext(ctx).Model(&models.ModuleService{}).Where("product_id = ? AND contract_id IS NOT NULL", productID).Count(&multiImplCount).Error
	overview.ContractAssets.MultiImplContractCount = int(contractCount)
	overview.ContractAssets.MultiImplServiceCount = int(multiImplCount)

	// 4. 防劣化回归子分 S_reg 与回归防线计算
	// 仅统计权威套件与 CI 门禁任务 (trigger_source IN ('GOLDEN_SUITE', 'CI_GATE'))
	now := time.Now()
	since30d := now.AddDate(0, 0, -30)
	since7d := now.AddDate(0, 0, -7)

	replayQuery := db.WithContext(ctx).Model(&models.ReplayTask{}).
		Where("product_id = ? AND trigger_source IN (?)", productID, []string{models.TriggerSourceGoldenSuite, models.TriggerSourceCIGate})

	if subsystemID != nil && *subsystemID > 0 {
		archProcIDs := make([]uint64, 0, len(targetArchProcIDMap))
		for pid := range targetArchProcIDMap {
			archProcIDs = append(archProcIDs, pid)
		}
		if len(archProcIDs) == 0 {
			archProcIDs = []uint64{0}
		}
		replayQuery = replayQuery.Where("arch_process_id IN ?", archProcIDs)
	}

	var replayTasks30d []models.ReplayTask
	if err := replayQuery.
		Where("created_at >= ?", since30d).
		Where("result_status <> ''").
		Where("lifecycle_state <> ?", "CANCELLED").
		Order("created_at DESC, id DESC").
		Find(&replayTasks30d).Error; err != nil {
		return nil, fmt.Errorf("查询近 30 天回归任务失败: %w", err)
	}

	evalCount := len(replayTasks30d)
	blockedCount := 0
	for _, t := range replayTasks30d {
		if t.ResultStatus != models.ReplayResultPass {
			blockedCount++
		}
	}

	overview.RegressionDefense.GateEvaluations30d = evalCount
	overview.RegressionDefense.BlockedCount30d = blockedCount
	overview.RegressionDefense.HasEvaluations30d = evalCount > 0
	if evalCount == 0 {
		overview.RegressionDefense.PassRate30d = 1.0
	} else {
		passRate := float64(evalCount-blockedCount) / float64(evalCount)
		overview.RegressionDefense.PassRate30d = math.Round(passRate*10000) / 10000
	}

	// 聚合生效黄金套件数与服务覆盖率（单次轻量查询，零 bytea 投影）
	type goldenDashAgg struct {
		ActiveSuites    int
		CoveredServices int
	}
	var gdAgg goldenDashAgg
	goldenSQL := db.WithContext(ctx).Table("contract_golden_suites AS s").
		Select("COUNT(DISTINCT s.id) AS active_suites, COUNT(DISTINCT NULLIF(i.service_name, '')) AS covered_services").
		Joins("LEFT JOIN contract_golden_suite_items AS i ON i.suite_id = s.id AND i.item_status = ?", models.GoldenItemStatusActive).
		Where("s.product_id = ? AND s.status = ?", productID, models.GoldenSuiteStatusActive)
	if subsystemID != nil && *subsystemID > 0 {
		archProcIDs := make([]uint64, 0, len(targetArchProcIDMap))
		for pid := range targetArchProcIDMap {
			archProcIDs = append(archProcIDs, pid)
		}
		if len(archProcIDs) == 0 {
			archProcIDs = []uint64{0}
		}
		goldenSQL = goldenSQL.Where("s.arch_process_id IN ?", archProcIDs)
	}
	if err := goldenSQL.Scan(&gdAgg).Error; err == nil {
		overview.RegressionDefense.ActiveGoldenSuiteCount = gdAgg.ActiveSuites
		overview.RegressionDefense.GoldenCoveredServices = gdAgg.CoveredServices
		if overview.ContractAssets.TotalActiveServices > 0 {
			covRatio := float64(gdAgg.CoveredServices) / float64(overview.ContractAssets.TotalActiveServices)
			if covRatio > 1.0 {
				covRatio = 1.0
			}
			overview.RegressionDefense.GoldenServiceCoverageRatio = math.Round(covRatio*10000) / 10000
		}
	}

	// 近 7 天各标准进程最新一次权威回归状态
	procLatestStatus7d := make(map[uint64]string)
	for _, t := range replayTasks30d {
		if t.CreatedAt.After(since7d) {
			if _, exists := procLatestStatus7d[t.ArchProcessID]; !exists {
				// replayTasks30d 默认不是按时间排序的，这里找最新的
				procLatestStatus7d[t.ArchProcessID] = t.ResultStatus
			}
		}
	}

	unhealthyProcs7d := 0
	for _, status := range procLatestStatus7d {
		if status != models.ReplayResultPass {
			unhealthyProcs7d++
		}
	}
	overview.RegressionDefense.UnhealthySuiteProcesses7d = unhealthyProcs7d

	regSubScore := 30 - unhealthyProcs7d*10
	if regSubScore < 0 {
		regSubScore = 0
	}
	overview.HealthScore.RegressionSubScore = regSubScore

	// 5. 总分与评级计算
	total := overview.HealthScore.ArchSubScore + overview.HealthScore.AssetSubScore + overview.HealthScore.RegressionSubScore
	if total < 0 {
		total = 0
	}
	if total > 100 {
		total = 100
	}
	overview.HealthScore.Total = total

	if total >= 90 {
		overview.HealthScore.Grade = "EXCELLENT"
	} else if total >= 75 {
		overview.HealthScore.Grade = "GOOD"
	} else if total >= 60 {
		overview.HealthScore.Grade = "SUBHEALTH"
	} else {
		overview.HealthScore.Grade = "CRITICAL"
	}

	// 6. 结构化整改建议 (按失分降序排列)
	hints := make([]hintItem, 0)
	archLoss := 40 - overview.HealthScore.ArchSubScore
	if archLoss > 0 {
		hints = append(hints, hintItem{
			lostScore: archLoss,
			hint:      fmt.Sprintf("检测到 %d 条架构漂移违规调用边，请前往【架构拓扑】或【调用录制】排查未声明依赖并补齐 DEPEND 契约", overview.DriftRadar.ActiveViolationEdges),
		})
	}

	assetLoss := 30 - overview.HealthScore.AssetSubScore
	if assetLoss > 0 {
		hints = append(hints, hintItem{
			lostScore: assetLoss,
			hint:      fmt.Sprintf("存在 %d 个生效 Proto 服务契约未被功能模块认领（孤儿契约），请前往【服务对齐与认领】核查归属", overview.ContractAssets.OrphanServices),
		})
	}

	regLoss := 30 - overview.HealthScore.RegressionSubScore
	if regLoss > 0 {
		hints = append(hints, hintItem{
			lostScore: regLoss,
			hint:      fmt.Sprintf("近 7 天有 %d 个标准架构进程的黄金套件/CI门禁回归未通过，请排查破坏性变更与回归失败项", overview.RegressionDefense.UnhealthySuiteProcesses7d),
		})
	}

	sort.Slice(hints, func(i, j int) bool {
		return hints[i].lostScore > hints[j].lostScore
	})

	actionHints := make([]string, 0, len(hints)+1)
	for _, h := range hints {
		actionHints = append(actionHints, h.hint)
	}
	if !overview.RegressionDefense.HasEvaluations30d {
		actionHints = append(actionHints, "近 30 天无黄金套件/CI 门禁权威回归评估，回归子分为未经验证的满分")
	}
	overview.HealthScore.ActionHints = actionHints

	// 7. F-24 静态合规与 MR 质量门禁指标聚合（独立卡片展示，不改动上方 40+30+30 HealthScore）
	overview.StaticCompliance = computeStaticCompliance(ctx, db, productID, subsystemID, since7d)

	// 8. M31 权威 SHARED 环境五态契约健康雷达（独立卡片展示，不改动 40+30+30 HealthScore）
	if radar, rErr := topology.ComputeFiveStateRadarForProduct(ctx, db, productID); rErr == nil {
		overview.FiveStateRadar = radar
	}

	// 9. ADR-42 PUB/SUB 契约事件通道独立摘要（零改动 40+30+30 HealthScore）
	overview.EventChannel = computeEventChannelSummary(ctx, db, productID, targetArchProcIDMap, since7d)

	return overview, nil
}

func computeEventChannelSummary(
	ctx context.Context,
	db *gorm.DB,
	productID uint,
	targetArchProcIDMap map[uint64]bool,
	since7d time.Time,
) *EventChannelSummaryDTO {
	out := &EventChannelSummaryDTO{}
	if db == nil {
		return out
	}

	if db.Migrator().HasTable(&models.ContractEventBinding{}) {
		var bindings []models.ContractEventBinding
		bq := db.WithContext(ctx).Model(&models.ContractEventBinding{})
		if productID > 0 {
			bq = bq.Where("product_id = ?", productID)
		}
		if err := bq.Find(&bindings).Error; err == nil {
			for _, b := range bindings {
				if len(targetArchProcIDMap) > 0 {
					pubHit := b.PublisherProcessID != nil && targetArchProcIDMap[*b.PublisherProcessID]
					subHit := b.SubscriberProcessID != nil && targetArchProcIDMap[*b.SubscriberProcessID]
					if !pubHit && !subHit {
						continue
					}
				}
				out.TotalBindings++
				if b.Enabled {
					out.EnabledBindings++
				}
				if b.Stateful {
					out.StatefulBindings++
				}
			}
		}
	}

	if db.Migrator().HasTable(&models.ContractEventRecord{}) {
		type attrCountRow struct {
			HasBinding bool  `gorm:"column:has_binding"`
			Cnt        int64 `gorm:"column:cnt"`
		}
		var rows []attrCountRow
		eq := db.WithContext(ctx).Model(&models.ContractEventRecord{}).
			Select("(binding_id IS NOT NULL AND binding_id > 0) AS has_binding, COUNT(*) AS cnt").
			Where("occurred_at >= ?", since7d)
		if productID > 0 {
			eq = eq.Where("product_id = ?", productID)
		}
		if err := eq.Group("has_binding").Scan(&rows).Error; err == nil {
			for _, r := range rows {
				out.CapturedEvents7d += int(r.Cnt)
				if r.HasBinding {
					out.AttributedEvents7d += int(r.Cnt)
				} else {
					out.UnattributedEvents7d += int(r.Cnt)
				}
			}
		}
	}

	if db.Migrator().HasTable(&models.Agent{}) {
		var agents []models.Agent
		aq := db.WithContext(ctx).Select("id", "status", "event_channel_capability").Where("status = ?", "ONLINE")
		if productID > 0 {
			aq = aq.Where("product_id = ?", productID)
		}
		if err := aq.Find(&agents).Error; err == nil {
			for _, ag := range agents {
				if len(ag.EventChannelCapability) == 0 {
					continue
				}
				var capDTO agentproto.ContractEventCapability
				if json.Unmarshal(ag.EventChannelCapability, &capDTO) == nil {
					if capDTO.ProbeReady {
						out.ProbeReadyAgents++
					}
					if capDTO.InjectReady {
						out.InjectReadyAgents++
					}
				}
			}
		}
	}

	if db.Migrator().HasTable(&models.ContractEventInjectionGrant{}) {
		var grantCnt int64
		gq := db.WithContext(ctx).Model(&models.ContractEventInjectionGrant{}).
			Where("revoked_at IS NULL AND expires_at > ?", time.Now().UTC())
		if productID > 0 {
			gq = gq.Where("product_id = ?", productID)
		}
		if err := gq.Count(&grantCnt).Error; err == nil {
			out.ActiveGrants = int(grantCnt)
		}
	}

	return out
}

func computeStaticCompliance(ctx context.Context, db *gorm.DB, productID uint, subsystemID *uint64, since7d time.Time) StaticComplianceDTO {
	out := StaticComplianceDTO{
		ComplianceScore:     100.0,
		CommentCoverageRate: 100.0,
		NamingPassRate:      100.0,
	}
	if db == nil {
		return out
	}

	// (a) 活跃 .proto 文件数（优先统计本产品 contract_proto_files，若尚未同步 Git 则回退本产品活跃 ProtoSchema 的 proto_file_count 之和）
	var activeFileCnt int64
	fileQ := db.WithContext(ctx).Table("contract_proto_files AS f").
		Joins("JOIN contract_git_repos AS r ON r.id = f.git_repo_id").
		Where("f.is_deleted = false")
	if productID == 0 {
		fileQ = fileQ.Where("(r.product_id IS NULL OR r.product_id = 0)")
	} else {
		fileQ = fileQ.Where("r.product_id = ?", productID)
	}
	if err := fileQ.Count(&activeFileCnt).Error; err == nil && activeFileCnt > 0 {
		out.TotalProtoFiles = int(activeFileCnt)
	} else {
		var sumFiles int64
		if sErr := db.WithContext(ctx).Model(&models.ProtoSchema{}).
			Where("product_id = ? AND is_active = true", productID).
			Select("COALESCE(SUM(proto_file_count), 0)").
			Scan(&sumFiles).Error; sErr == nil {
			out.TotalProtoFiles = int(sumFiles)
		}
	}

	// (b) 待审批词汇数与本产品近 7 天 MR 门禁阻断次数
	var pendingVocab int64
	if err := db.WithContext(ctx).Model(&models.VocabularyTerm{}).Where("is_approved = false").Count(&pendingVocab).Error; err == nil {
		out.PendingVocabTerms = int(pendingVocab)
	}
	var mrBlocked7d int64
	if err := db.WithContext(ctx).Model(&models.MRCheckRun{}).
		Where("product_id = ? AND status = ? AND created_at >= ?", productID, models.MRCheckStatusFailed, since7d).
		Count(&mrBlocked7d).Error; err == nil {
		out.RecentMRBlockedCount = int(mrBlocked7d)
	}

	// (c) 基于本产品 ProtoDocSymbol 与最新 CheckReport 计算注释覆盖率、命名合规率与重复结构体簇数
	var totalSymbols int64
	var commentedSymbols int64
	if err := db.WithContext(ctx).Table("contract_proto_doc_symbols AS ds").
		Joins("JOIN contract_proto_schemas AS ps ON ps.id = ds.schema_id").
		Where("ps.product_id = ?", productID).
		Count(&totalSymbols).Error; err == nil && totalSymbols > 0 {
		if cErr := db.WithContext(ctx).Table("contract_proto_doc_symbols AS ds").
			Joins("JOIN contract_proto_schemas AS ps ON ps.id = ds.schema_id").
			Where("ps.product_id = ? AND (TRIM(COALESCE(ds.summary, '')) <> '' OR TRIM(COALESCE(ds.leading_comments, '')) <> '')", productID).
			Count(&commentedSymbols).Error; cErr == nil {
			out.CommentCoverageRate = roundOneDecimal(float64(commentedSymbols) * 100.0 / float64(totalSymbols))
		}
	}

	var latestReport models.CheckReport
	if err := db.WithContext(ctx).Where("product_id = ?", productID).Order("id DESC").Limit(1).Find(&latestReport).Error; err == nil && latestReport.ID > 0 {
		out.DuplicateGroupCount = latestReport.DuplicateGroupCount

		var commentViolations int64
		var namingViolations int64
		if err := db.WithContext(ctx).Model(&models.CheckViolation{}).
			Where("report_id = ? AND rule_code LIKE 'COMMENT_%'", latestReport.ID).
			Count(&commentViolations).Error; err != nil {
			commentViolations = 0
		}
		if err := db.WithContext(ctx).Model(&models.CheckViolation{}).
			Where("report_id = ? AND (rule_code LIKE 'NAMING_%' OR rule_code LIKE 'VOCAB_%' OR rule_code LIKE 'PACKAGE_%')", latestReport.ID).
			Count(&namingViolations).Error; err != nil {
			namingViolations = 0
		}

		denom := float64(totalSymbols)
		if denom < 20 {
			denom = 20
		}
		if totalSymbols == 0 && commentViolations > 0 {
			out.CommentCoverageRate = roundOneDecimal(math.Max(0, 100.0-float64(commentViolations)*100.0/denom))
		}
		if namingViolations > 0 {
			out.NamingPassRate = roundOneDecimal(math.Max(0, 100.0-float64(namingViolations)*100.0/denom))
		}
	}

	dupScore := math.Max(0, 100.0-float64(out.DuplicateGroupCount)*10.0)
	score := 0.4*out.CommentCoverageRate + 0.4*out.NamingPassRate + 0.2*dupScore
	out.ComplianceScore = roundOneDecimal(math.Max(0, math.Min(100.0, score)))
	out.RemediationConvergence = computeRemediationConvergence(ctx, db, productID, subsystemID)
	return out
}

func computeRemediationConvergence(ctx context.Context, db *gorm.DB, productID uint, subsystemID *uint64) *RemediationConvergenceDTO {
	out := &RemediationConvergenceDTO{
		ConvergenceRate: 100.0,
	}
	if db == nil {
		return out
	}

	q := db.WithContext(ctx).Model(&models.RemediationPlan{}).
		Where("product_id = ? AND status <> ?", productID, models.RemediationStatusSuperseded)
	if subsystemID != nil && *subsystemID > 0 {
		q = q.Where("subsystem_element_id = ?", *subsystemID)
	}
	var plans []models.RemediationPlan
	if err := q.Order("plan_version DESC, id DESC").Find(&plans).Error; err != nil || len(plans) == 0 {
		return out
	}

	// 按 git_repo_id 取每个仓库最新有效计划
	latestByRepo := make(map[uint64]models.RemediationPlan, len(plans))
	for _, p := range plans {
		if _, seen := latestByRepo[p.GitRepoID]; !seen {
			latestByRepo[p.GitRepoID] = p
		}
	}

	out.TotalReposWithPlans = len(latestByRepo)
	for _, p := range latestByRepo {
		switch p.Status {
		case models.RemediationStatusDraft, models.RemediationStatusInReview:
			out.PendingReviewCount++
		case models.RemediationStatusApproved, models.RemediationStatusPartiallyApproved:
			out.ReadyOrInProgress++
		case models.RemediationStatusVerified:
			out.VerifiedPlanCount++
		}

		targetItems := p.ApprovedAutoFixCount
		if p.Status == models.RemediationStatusDraft || p.Status == models.RemediationStatusInReview {
			targetItems = p.L1Count
		}
		out.TotalAutoFixItems += targetItems
		out.VerifiedAutoFixItems += p.VerifiedCount
	}

	if out.TotalAutoFixItems > 0 {
		ratio := float64(out.VerifiedAutoFixItems) * 100.0 / float64(out.TotalAutoFixItems)
		if ratio > 100.0 {
			ratio = 100.0
		}
		out.ConvergenceRate = roundOneDecimal(ratio)
	}
	return out
}

func roundOneDecimal(v float64) float64 {
	return math.Round(v*10) / 10
}

func ptrUint64Val(v *uint64) uint64 {
	if v == nil {
		return 0
	}
	return *v
}
