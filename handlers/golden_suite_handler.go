package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/callgraph"
	"code-contract/internal/server/diff"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"code-contract/pkg/agentproto"

	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GoldenSuiteDTO 带有最近一次回归状态摘要的套件传输对象
type GoldenSuiteDTO struct {
	CanManageActiveItems bool `json:"can_manage_active_items"`
	models.GoldenSuite
	DraftItemCount   int        `json:"draft_item_count"`
	LastReplayStatus *string    `json:"last_replay_status,omitempty"`
	LastReplayAt     *time.Time `json:"last_replay_at,omitempty"`
}

// ListGoldenSuites GET /api/golden-suites
func ListGoldenSuites(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "25"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 25
	}

	productID := GetProductID(c)
	db := applyProductScope(models.DB.WithContext(c.Request.Context()).Model(&models.GoldenSuite{}), productID)

	var filterArch uint64
	if archPIDStr := c.Query("arch_process_id"); archPIDStr != "" {
		if archPID, err := strconv.ParseUint(archPIDStr, 10, 64); err == nil && archPID > 0 {
			filterArch = archPID
			db = db.Where("arch_process_id = ?", archPID)
		}
	}

	if status := c.Query("status"); status != "" {
		db = db.Where("status = ?", status)
	}

	if serviceName := strings.TrimSpace(c.Query("service_name")); serviceName != "" {
		expanded, expErr := topology.ExpandProtoToRuntimeServiceNamesForProduct(c.Request.Context(), models.DB, productID, serviceName)
		if expErr == nil && len(expanded) > 0 {
			db = db.Where(
				"EXISTS (SELECT 1 FROM contract_golden_suite_items i WHERE i.suite_id = contract_golden_suites.id AND i.item_status = ? AND i.service_name IN ?)",
				models.GoldenItemStatusActive, expanded,
			)
		} else {
			db = db.Where(
				"EXISTS (SELECT 1 FROM contract_golden_suite_items i WHERE i.suite_id = contract_golden_suites.id AND i.item_status = ? AND i.service_name = ?)",
				models.GoldenItemStatusActive, serviceName,
			)
		}
	}

	if search := strings.TrimSpace(c.Query("search")); search != "" {
		pattern := "%" + search + "%"
		db = db.Where("code ILIKE ? OR name ILIKE ? OR description ILIKE ?", pattern, pattern, pattern)
	}

	var total int64
	if err := db.Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "统计黄金套件数量失败: " + err.Error()})
		return
	}

	var suites []models.GoldenSuite
	if err := db.Preload("ArchProcess").
		Order("id DESC").
		Offset((page - 1) * pageSize).
		Limit(pageSize).
		Find(&suites).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询黄金套件列表失败: " + err.Error()})
		return
	}

	// 相同架构进程只计算一次基线权限。
	permissions := map[uint64]bool{}
	canManage := func(arch uint64) bool {
		if arch == 0 {
			return false
		}
		if _, ok := permissions[arch]; !ok {
			permissions[arch] = canManageGoldenSuiteActiveItems(c.Request.Context(), models.DB, arch, commonAuth.GetUserContext(c))
		}
		return permissions[arch]
	}
	dtos := make([]GoldenSuiteDTO, 0, len(suites))
	if len(suites) > 0 {
		suiteIDs := make([]uint64, len(suites))
		var managedIDs []uint64
		for i, s := range suites {
			suiteIDs[i] = s.ID
			if canManage(s.ArchProcessID) {
				managedIDs = append(managedIDs, s.ID)
			}
		}

		type TaskSummary struct {
			GoldenSuiteID uint64
			ResultStatus  string
			CreatedAt     time.Time
		}
		var recentTasks []TaskSummary
		models.DB.WithContext(c.Request.Context()).
			Raw(`SELECT DISTINCT ON (golden_suite_id) golden_suite_id, result_status, created_at 
			     FROM contract_replay_tasks 
			     WHERE product_id = ? AND golden_suite_id IN ? AND trigger_source <> 'SINGLE_DEBUG'
			     ORDER BY golden_suite_id, id DESC`, productID, suiteIDs).
			Scan(&recentTasks)

		taskMap := make(map[uint64]TaskSummary)
		for _, t := range recentTasks {
			taskMap[t.GoldenSuiteID] = t
		}

		type DraftCountRow struct {
			SuiteID uint64
			Cnt     int
		}
		var callerID uint
		if caller := commonAuth.GetUserContext(c); caller != nil {
			callerID = caller.UserID
		}
		var draftRows []DraftCountRow
		models.DB.WithContext(c.Request.Context()).
			Table("contract_golden_suite_items").
			Select("suite_id, COUNT(*) AS cnt").
			Where("suite_id IN ? AND item_status = ?", suiteIDs, models.GoldenItemStatusDraft).
			Where("suite_id IN ? OR (created_by=? AND created_by<>0)", managedIDs, callerID).
			Group("suite_id").
			Scan(&draftRows)
		draftCountMap := make(map[uint64]int, len(draftRows))
		for _, dr := range draftRows {
			draftCountMap[dr.SuiteID] = dr.Cnt
		}

		for _, s := range suites {
			dto := GoldenSuiteDTO{
				CanManageActiveItems: canManage(s.ArchProcessID),
				GoldenSuite:          s,
				DraftItemCount:       draftCountMap[s.ID],
			}
			if t, ok := taskMap[s.ID]; ok {
				status := t.ResultStatus
				createdAt := t.CreatedAt
				dto.LastReplayStatus = &status
				dto.LastReplayAt = &createdAt
			}
			dtos = append(dtos, dto)
		}
	}

	totalPages := int((total + int64(pageSize) - 1) / int64(pageSize))
	c.JSON(http.StatusOK, gin.H{
		"items": dtos, "can_manage_active_items": canManage(filterArch),
		"total":       total,
		"page":        page,
		"page_size":   pageSize,
		"total_pages": totalPages,
	})
}

// GetGoldenSuite GET /api/golden-suites/:id
func GetGoldenSuite(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}

	var suite models.GoldenSuite
	if err := applyProductScope(models.DB.WithContext(c.Request.Context()).Preload("ArchProcess"), GetProductID(c)).First(&suite, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "黄金契约套件不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询黄金套件失败: " + err.Error()})
		return
	}

	caller := commonAuth.GetUserContext(c)
	canManage := canManageGoldenSuiteActiveItems(c.Request.Context(), models.DB, suite.ArchProcessID, caller)
	query := models.DB.WithContext(c.Request.Context()).Where("suite_id=?", id)
	if !canManage {
		var callerID uint
		if caller != nil {
			callerID = caller.UserID
		}
		query = query.Where("item_status<>? OR (created_by=? AND created_by<>0)", models.GoldenItemStatusDraft, callerID)
	}
	var items []models.GoldenSuiteItem
	if err := query.Order("order_no ASC").
		Find(&items).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询套件用例明细失败: " + err.Error()})
		return
	}

	summaries := make([]models.GoldenSuiteItemSummary, 0, len(items))
	draftCount := 0
	for _, it := range items {
		summaries = append(summaries, it.ToSummary())
		if it.ItemStatus == models.GoldenItemStatusDraft {
			draftCount++
		}
	}

	suiteDTO := GoldenSuiteDTO{
		CanManageActiveItems: canManage,
		GoldenSuite:          suite,
		DraftItemCount:       draftCount,
	}
	c.JSON(http.StatusOK, gin.H{
		"suite":            suiteDTO,
		"items":            summaries,
		"draft_item_count": draftCount,
	})
}

// CurateGoldenSuiteReq 沉淀用例请求体
type CurateGoldenSuiteReq struct {
	ItemStatus string `json:"item_status"`
	diff.StatefulException
	SuiteID             *uint64                         `json:"suite_id"`
	NewSuite            *NewGoldenSuiteDTO              `json:"new_suite"`
	SessionID           uint64                          `json:"session_id" binding:"required"`
	RecordIDs           []uint64                        `json:"record_ids" binding:"required"`
	MaskRulesJSON       []models.MaskRule               `json:"mask_rules_json"`
	EventInjectionPlans []agentproto.EventInjectionPlan `json:"event_injection_plans,omitempty"`
}

// NewGoldenSuiteDTO 新建套件元数据
type NewGoldenSuiteDTO struct {
	Code             string   `json:"code" binding:"required"`
	Name             string   `json:"name" binding:"required"`
	ArchProcessID    uint64   `json:"arch_process_id" binding:"required"`
	Version          string   `json:"version"`
	ExtraIgnorePaths []string `json:"extra_ignore_paths"`
	Description      string   `json:"description"`
}

// CurateGoldenSuite POST /api/golden-suites/curate
func CurateGoldenSuite(c *gin.Context) {
	var req CurateGoldenSuiteReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数校验失败: " + err.Error()})
		return
	}

	if len(req.RecordIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "record_ids 不能为空"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	productID := GetProductID(c)
	// 1. 校验源 RecordingSession 与 Anti-IDOR
	var session models.RecordingSession
	if err := applyProductScope(models.DB.WithContext(c.Request.Context()), productID).First(&session, req.SessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "录制批次不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询录制批次失败: " + err.Error()})
		return
	}
	if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权访问他人私有录制批次 (Anti-IDOR)"})
		return
	}

	// 2. 加载选定RPC 记录并校验
	var records []models.RpcRecord
	if err := models.DB.WithContext(c.Request.Context()).
		Where("product_id = ? AND id IN ? AND session_id = ?", productID, req.RecordIDs, req.SessionID).
		Order(models.ReplayCaptureOrder).Find(&records).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询选定RPC 记录失败: " + err.Error()})
		return
	}
	if len(records) != len(req.RecordIDs) {
		c.JSON(http.StatusNotFound, gin.H{"error": "部分选定记录不存在或不属于该录制批次"})
		return
	}

	// 提取全部参与的 ProcessID 并校验同属单一标准架构进程
	procIDMap := make(map[uint64]bool)
	for _, r := range records {
		if r.Direction != models.RpcDirIngress {
			c.JSON(http.StatusBadRequest, gin.H{"error": "仅支持将 INGRESS 入站事务沉淀为黄金契约用例"})
			return
		}
		if !r.IsReplayable || len(r.RawReqPacket) == 0 || r.IsTruncated {
			c.JSON(http.StatusBadRequest, gin.H{"error": "选定记录包含不可重放或已被截断的报文"})
			return
		}
		procIDMap[r.ProcessID] = true
	}

	procIDs := make([]uint64, 0, len(procIDMap))
	for pid := range procIDMap {
		procIDs = append(procIDs, pid)
	}

	var procs []models.Process
	if err := applyProcessProductScope(models.DB.WithContext(c.Request.Context()), productID).Where("id IN ?", procIDs).Find(&procs).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询进程信息失败: " + err.Error()})
		return
	}

	var targetArchProcID uint64
	for i, p := range procs {
		if i == 0 {
			targetArchProcID = p.ArchProcessID
		} else if p.ArchProcessID != targetArchProcID {
			c.JSON(http.StatusBadRequest, gin.H{"error": "选定RPC 记录属于不同的架构进程，单套件仅允许同属单一标准架构进程"})
			return
		}
	}

	// 3. 确定目标 GoldenSuite (写入既有套件或新建套件)
	var suite models.GoldenSuite
	if req.SuiteID != nil && *req.SuiteID > 0 {
		if err := applyProductScope(models.DB.WithContext(c.Request.Context()), productID).First(&suite, *req.SuiteID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "目标黄金契约套件不存在"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询黄金套件失败: " + err.Error()})
			return
		}
		if targetArchProcID > 0 && suite.ArchProcessID != targetArchProcID {
			c.JSON(http.StatusBadRequest, gin.H{"error": "选定RPC 记录所属架构进程与目标套件架构进程不一致"})
			return
		}
	} else if req.NewSuite != nil {
		if req.NewSuite.ArchProcessID == 0 {
			req.NewSuite.ArchProcessID = targetArchProcID
		}
		if targetArchProcID > 0 && req.NewSuite.ArchProcessID != targetArchProcID {
			c.JSON(http.StatusBadRequest, gin.H{"error": "选定RPC 记录所属架构进程与新建套件声明架构进程不一致"})
			return
		}
		if req.NewSuite.ArchProcessID > 0 {
			var ap models.ArchProcess
			if err := applyProductScope(models.DB.WithContext(c.Request.Context()), productID).First(&ap, req.NewSuite.ArchProcessID).Error; err != nil {
				c.JSON(http.StatusNotFound, gin.H{"error": "指定的架构进程不存在或不属于当前产品"})
				return
			}
		}

		// 检查同产品下 Code 唯一性
		var existingCount int64
		applyProductScope(models.DB.WithContext(c.Request.Context()).Model(&models.GoldenSuite{}), productID).
			Where("code = ?", req.NewSuite.Code).Count(&existingCount)
		if existingCount > 0 {
			c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("套件编码 [%s] 已被占用", req.NewSuite.Code)})
			return
		}

		version := req.NewSuite.Version
		if version == "" {
			version = "v1.0.0"
		}
		ignoreBytes, _ := json.Marshal(req.NewSuite.ExtraIgnorePaths)
		if len(ignoreBytes) == 0 {
			ignoreBytes = []byte("[]")
		}

		suite = models.GoldenSuite{
			ProductID:        productID,
			Code:             req.NewSuite.Code,
			Name:             req.NewSuite.Name,
			ArchProcessID:    req.NewSuite.ArchProcessID,
			Version:          version,
			Status:           models.GoldenSuiteStatusActive,
			ExtraIgnorePaths: datatypes.JSON(ignoreBytes),
			Description:      req.NewSuite.Description,
			CreatedBy:        userID,
			CreatedAt:        time.Now(),
			UpdatedAt:        time.Now(),
		}
	} else {
		c.JSON(http.StatusBadRequest, gin.H{"error": "必须提供 suite_id 或 new_suite 参数"})
		return
	}
	canManage := canManageGoldenSuiteActiveItems(c.Request.Context(), models.DB, suite.ArchProcessID, uc)
	itemStatus, ok := newGoldenItemStatus(c, req.ItemStatus, canManage, false)
	if !ok {
		return
	}
	if err := req.StatefulException.Validate(canManage, false); err != nil {
		eventReject(c, err)
		return
	}
	egressRecords, loadErr := diff.LoadReplayEgress(models.DB.WithContext(c.Request.Context()), productID, req.SessionID, records, req.EventInjectionPlans)
	if loadErr != nil {
		eventReject(c, loadErr)
		return
	}
	var srcSession models.RecordingSession
	itemCSGSnapshots := datatypes.JSON([]byte("[]"))
	if err := applyProductScope(models.DB.WithContext(c.Request.Context()), productID).
		Select("id, csg_snapshots").
		First(&srcSession, req.SessionID).Error; err == nil && len(srcSession.CSGSnapshots) > 0 {
		copied := make([]byte, len(srcSession.CSGSnapshots))
		copy(copied, srcSession.CSGSnapshots)
		itemCSGSnapshots = datatypes.JSON(copied)
	}

	// 5. 在套件行锁事务内分配连续 order_no 并创建 GoldenSuiteItem 快照 (ADR-39 D1.3)
	maskBytes, _ := json.Marshal(req.MaskRulesJSON)
	if len(maskBytes) == 0 {
		maskBytes = []byte("[]")
	}

	hydratedEventPlans, hErr := diff.HydrateEventInjectionPlans(c.Request.Context(), models.DB, productID, req.SessionID, req.EventInjectionPlans)
	if hErr != nil {
		var evErr *diff.EventInjectionValidationError
		if errors.As(hErr, &evErr) {
			c.JSON(evErr.HTTPStatus, evErr)
			return
		}
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": hErr.Error()})
		return
	}
	scoped := map[uint64][]agentproto.MockRuleDownstream{}
	for _, r := range records {
		scoped[r.ID] = callgraph.BuildScopedMockRules(callgraph.ScopeEgress(r, egressRecords))
	}
	snap, sErr := session.AgentContract(records[0].AgentID)
	if sErr != nil {
		eventReject(c, sErr)
		return
	}
	matched, skipped, vErr := validateSavedEvents(models.DB.WithContext(c.Request.Context()), productID, snap.VersionID, suite.ArchProcessID, records, scoped, hydratedEventPlans, req.ItemIDs)
	if vErr != nil {
		eventReject(c, vErr)
		return
	}
	eventPlansByRecord := map[uint64][]agentproto.EventInjectionPlan{}
	for _, p := range matched {
		if skipped[p.PreconditionItemID] {
			eventReject(c, &diff.EventInjectionValidationError{HTTPStatus: 422, Code: diff.ErrCodeEventInjectionPlanInvalid, Message: fmt.Sprintf("前置 #%d 为草稿", p.PreconditionItemID)})
			return
		}
		eventPlansByRecord[p.TargetRecordID] = append(eventPlansByRecord[p.TargetRecordID], p)
	}

	sessID := req.SessionID
	var newItems []models.GoldenSuiteItem
	txErr := models.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if suite.ID == 0 {
			if err := tx.Create(&suite).Error; err != nil {
				return err
			}
		}
		var lockedSuite models.GoldenSuite
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&lockedSuite, suite.ID).Error; err != nil {
			return err
		}

		var maxOrder int
		if err := tx.Model(&models.GoldenSuiteItem{}).
			Where("suite_id = ?", suite.ID).
			Select("COALESCE(MAX(order_no), 0)").Scan(&maxOrder).Error; err != nil {
			return err
		}

		for _, rec := range records {
			maxOrder++
			recID := rec.ID

			// 匹配针对此请求的下游 EGRESS 调用闭包
			matchedEgress := callgraph.ScopeEgress(rec, egressRecords)
			scopedMocks := scoped[rec.ID]
			scopedMocksJSON, _ := json.Marshal(scopedMocks)

			var egressEndpoints []agentproto.DownstreamEndpoint
			seenEP := make(map[string]bool)
			for _, eg := range matchedEgress {
				if eg.DstAddr != "" {
					host, portStr, err := net.SplitHostPort(strings.TrimSpace(eg.DstAddr))
					if err == nil {
						if port, pErr := strconv.Atoi(portStr); pErr == nil && port > 0 && port <= 65535 {
							key := fmt.Sprintf("%s:%d", host, port)
							if !seenEP[key] {
								seenEP[key] = true
								egressEndpoints = append(egressEndpoints, agentproto.DownstreamEndpoint{
									IP:   host,
									Port: uint16(port),
								})
							}
						}
					}
				}
			}
			egressEndpointsJSON, _ := json.Marshal(egressEndpoints)
			eventSnapBytes := []byte("[]")
			item := models.GoldenSuiteItem{
				SuiteID:                 suite.ID,
				OrderNo:                 maxOrder,
				Name:                    fmt.Sprintf("%s.%s#%d", rec.ServiceName, rec.Operation, rec.SeqNo),
				SourceSessionID:         &sessID,
				SourceRecordID:          &recID,
				ServiceName:             rec.ServiceName,
				Operation:               rec.Operation,
				BaselineStatus:          rec.StatusCode,
				RspSegCount:             rec.RspSegCount,
				RawReqPacket:            rec.RawReqPacket,
				RawRspPacket:            rec.RawRspPacket,
				ScopedMocks:             datatypes.JSON(scopedMocksJSON),
				EgressEndpoints:         datatypes.JSON(egressEndpointsJSON),
				CSGSnapshots:            itemCSGSnapshots,
				MaskRulesJSON:           datatypes.JSON(maskBytes),
				EventInjectionSnapshots: datatypes.JSON(eventSnapBytes),
				OriginType:              models.GoldenItemOriginRecorded,
				ItemStatus:              itemStatus,
				CreatedBy:               userID,
				CreatedAt:               time.Now(),
				UpdatedAt:               time.Now(),
			}
			if skipped[rec.ID] {
				item.ItemStatus = models.GoldenItemStatusDraft
			}
			if item.RspSegCount <= 0 {
				item.RspSegCount = 1
			}
			newItems = append(newItems, item)
		}

		if err := tx.Create(&newItems).Error; err != nil {
			return err
		}

		// 只在本批创建的条目中解析前置。重复固化也不会串到另一个批次。
		itemIDs := map[uint64]uint64{}
		for _, it := range newItems {
			itemIDs[*it.SourceRecordID] = it.ID
		}
		for _, it := range newItems {
			plans := eventPlansByRecord[*it.SourceRecordID]
			if len(plans) == 0 {
				continue
			}
			for i := range plans {
				p := &plans[i]
				p.PreconditionItemID = itemIDs[p.PreconditionItemID]
				if p.PreconditionItemID == 0 {
					return fmt.Errorf("前置不属于本次固化批次")
				}
				p.TargetRecordID = it.ID
				p.ReferenceType = "SUITE_ITEM"
			}
			data, err := json.Marshal(plans)
			if err != nil {
				return err
			}
			if err := tx.Model(&models.GoldenSuiteItem{}).Where("id = ?", it.ID).Update("event_injection_snapshots", datatypes.JSON(data)).Error; err != nil {
				return err
			}
		}
		var activeCount int64
		if err := tx.Model(&models.GoldenSuiteItem{}).
			Where("suite_id = ? AND item_status = ?", suite.ID, models.GoldenItemStatusActive).
			Count(&activeCount).Error; err != nil {
			return err
		}
		if err := tx.Model(&suite).Update("item_count", int(activeCount)).Error; err != nil {
			return err
		}
		suite.ItemCount = int(activeCount)
		return nil
	})
	if txErr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "持久化自包含黄金用例失败: " + txErr.Error()})
		return
	}

	draftCount := 0
	for _, it := range newItems {
		if it.ItemStatus == models.GoldenItemStatusDraft {
			draftCount++
		}
	}
	if draftCount == len(newItems) {
		itemStatus = models.GoldenItemStatusDraft
	}
	recordAudit(c, "curate", commonModels.AuditLevelP2,
		fmt.Sprintf("沉淀黄金契约用例: suite=%s, count=%d, drafts=%v, reason=%q", suite.Code, len(newItems), skipped, req.Reason),
		"golden_suite", suite.ID, suite.Name, nil, gin.H{"suite": suite, "draft_count": draftCount, "item_status": itemStatus})

	c.JSON(http.StatusCreated, gin.H{
		"suite":       suite,
		"added_items": len(newItems), "draft_count": draftCount, "item_status": itemStatus,
	})
}

// UpdateGoldenSuite PUT /api/golden-suites/:id (AdminOnly)
func UpdateGoldenSuite(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}

	var suite models.GoldenSuite
	if err := applyProductScope(models.DB.WithContext(c.Request.Context()), GetProductID(c)).First(&suite, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "黄金契约套件不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询黄金套件失败: " + err.Error()})
		return
	}

	var req struct {
		Name             string   `json:"name" binding:"required"`
		Version          string   `json:"version"`
		Status           string   `json:"status" binding:"required"`
		ExtraIgnorePaths []string `json:"extra_ignore_paths"`
		Description      string   `json:"description"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数校验失败: " + err.Error()})
		return
	}

	if req.Status != models.GoldenSuiteStatusActive && req.Status != models.GoldenSuiteStatusArchived {
		c.JSON(http.StatusBadRequest, gin.H{"error": "status 必须为 ACTIVE 或 ARCHIVED"})
		return
	}

	ignoreBytes, _ := json.Marshal(req.ExtraIgnorePaths)
	if len(ignoreBytes) == 0 {
		ignoreBytes = []byte("[]")
	}

	before := suite
	suite.Name = req.Name
	if req.Version != "" {
		suite.Version = req.Version
	}
	suite.Status = req.Status
	suite.ExtraIgnorePaths = datatypes.JSON(ignoreBytes)
	suite.Description = req.Description
	suite.UpdatedAt = time.Now()

	uc := commonAuth.GetUserContext(c)
	if uc != nil {
		suite.UpdatedBy = uc.UserID
	}

	if err := models.DB.WithContext(c.Request.Context()).Save(&suite).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新黄金套件失败: " + err.Error()})
		return
	}

	recordAudit(c, "update", commonModels.AuditLevelP2,
		fmt.Sprintf("更新黄金契约套件 [%s]", suite.Code),
		"golden_suite", suite.ID, suite.Name, before, suite)

	c.JSON(http.StatusOK, suite)
}

// UpdateGoldenSuiteItem PUT /api/golden-suites/:id/items/:itemId 本人草稿或基线维护者
func UpdateGoldenSuiteItem(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}
	itemId, err := strconv.ParseUint(c.Param("itemId"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的用例 ID"})
		return
	}
	if _, findErr := findGoldenSuiteInProduct(models.DB.WithContext(c.Request.Context()), GetProductID(c), id); findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "黄金契约套件不存在"})
		return
	}

	var item models.GoldenSuiteItem
	if err := models.DB.WithContext(c.Request.Context()).
		Where("suite_id = ? AND id = ?", id, itemId).First(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "黄金用例不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询用例失败: " + err.Error()})
		return
	}

	var req struct {
		Name          string            `json:"name"`
		OrderNo       *int              `json:"order_no"`
		MaskRulesJSON []models.MaskRule `json:"mask_rules_json"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数校验失败: " + err.Error()})
		return
	}

	before := item
	if req.Name != "" {
		item.Name = req.Name
	}
	if req.OrderNo != nil && *req.OrderNo > 0 && *req.OrderNo != item.OrderNo {
		// 校验序号冲突
		var conflictCount int64
		models.DB.WithContext(c.Request.Context()).Model(&models.GoldenSuiteItem{}).
			Where("suite_id = ? AND order_no = ? AND id != ?", id, *req.OrderNo, itemId).
			Count(&conflictCount)
		if conflictCount > 0 {
			c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("执行序号 %d 已被占用", *req.OrderNo)})
			return
		}
		item.OrderNo = *req.OrderNo
	}
	if req.MaskRulesJSON != nil {
		maskBytes, _ := json.Marshal(req.MaskRulesJSON)
		item.MaskRulesJSON = datatypes.JSON(maskBytes)
	}
	item.UpdatedAt = time.Now()

	if err := changeGoldenItem(models.DB.WithContext(c.Request.Context()), commonAuth.GetUserContext(c), &item, false); err != nil {
		eventReject(c, err)
		return
	}
	recordAudit(c, "update_item", commonModels.AuditLevelP2,
		fmt.Sprintf("更新黄金用例 [%s] (ID: %d)", item.Name, item.ID),
		"golden_suite_item", item.ID, item.Name, before, item)

	c.JSON(http.StatusOK, item.ToSummary())
}

// DeleteGoldenSuiteItem DELETE /api/golden-suites/:id/items/:itemId 本人草稿或基线维护者
func DeleteGoldenSuiteItem(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}
	itemId, err := strconv.ParseUint(c.Param("itemId"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的用例 ID"})
		return
	}
	if _, findErr := findGoldenSuiteInProduct(models.DB.WithContext(c.Request.Context()), GetProductID(c), id); findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "黄金契约套件不存在"})
		return
	}

	var item models.GoldenSuiteItem
	if err := models.DB.WithContext(c.Request.Context()).
		Where("suite_id = ? AND id = ?", id, itemId).First(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "黄金用例不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询用例失败: " + err.Error()})
		return
	}

	if err := changeGoldenItem(models.DB.WithContext(c.Request.Context()), commonAuth.GetUserContext(c), &item, true); err != nil {
		eventReject(c, err)
		return
	}
	recordAudit(c, "delete_item", commonModels.AuditLevelP2,
		fmt.Sprintf("移除黄金用例 [%s] (ID: %d)", item.Name, item.ID),
		"golden_suite_item", item.ID, item.Name, item, nil)

	c.JSON(http.StatusOK, gin.H{"message": "黄金用例已移除"})
}

// DeleteGoldenSuite DELETE /api/golden-suites/:id (AdminOnly)
func DeleteGoldenSuite(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}

	var suite models.GoldenSuite
	if err := applyProductScope(models.DB.WithContext(c.Request.Context()), GetProductID(c)).First(&suite, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "黄金契约套件不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询黄金套件失败: " + err.Error()})
		return
	}

	// 校验处于 ACTIVE 状态时是否有运行中的回归任务
	if suite.Status == models.GoldenSuiteStatusActive {
		var runningCount int64
		models.DB.WithContext(c.Request.Context()).Model(&models.ReplayTask{}).
			Where("golden_suite_id = ? AND lifecycle_state IN ('PENDING','ARMED','INJECTING')", id).
			Count(&runningCount)
		if runningCount > 0 {
			c.JSON(http.StatusConflict, gin.H{"error": "套件当前处于生效态且存在运行中的重放任务，禁止删除"})
			return
		}
	}

	if err := models.DB.WithContext(c.Request.Context()).Delete(&suite).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除黄金套件失败: " + err.Error()})
		return
	}

	recordAudit(c, "delete", commonModels.AuditLevelP2,
		fmt.Sprintf("删除黄金契约套件 [%s] (ID: %d)", suite.Code, suite.ID),
		"golden_suite", suite.ID, suite.Name, suite, nil)

	c.JSON(http.StatusOK, gin.H{"message": "黄金契约套件已删除"})
}

// ExecuteGoldenSuite POST /api/golden-suites/:id/execute
func ExecuteGoldenSuite(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}

	sched := GetGlobalReplayScheduler()
	if sched == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "重放调度器未就绪"})
		return
	}

	var req struct {
		diff.StatefulException
		EnvAgentID       uint64 `json:"env_agent_id" binding:"required"`
		TimeoutMs        int    `json:"timeout_ms"`
		CSGStrategy      string `json:"csg_strategy"`
		CSGAddr          string `json:"csg_addr"`
		ExplicitDialAddr string `json:"explicit_dial_addr"`
		StrictDialTarget *bool  `json:"strict_dial_target"`
	}
	vid, versionErr := requestVersion(c)
	if versionErr != nil {
		versionError(c, versionErr)
		return
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数校验失败: " + err.Error()})
		return
	}
	productID := GetProductID(c)
	if _, findErr := findGoldenSuiteInProduct(models.DB.WithContext(c.Request.Context()), productID, id); findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "黄金契约套件不存在"})
		return
	}
	if _, findErr := findAgentInProduct(models.DB.WithContext(c.Request.Context()), productID, req.EnvAgentID); findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "目标执行 Agent 不存在或不属于当前产品"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	task, err := sched.ExecuteGoldenSuiteWithOptions(
		c.Request.Context(),
		id,
		req.EnvAgentID,
		models.TriggerSourceGoldenSuite,
		userID,
		isAdmin,
		req.TimeoutMs,
		diff.GoldenSuiteExecOptions{
			StatefulException: req.StatefulException,
			VersionID:         vid,
			CSGStrategy:       req.CSGStrategy,
			CSGAddr:           req.CSGAddr,
			ExplicitDialAddr:  req.ExplicitDialAddr,
			StrictDialTarget:  req.StrictDialTarget,
			ProductID:         productID,
		},
	)
	if err != nil {
		var evErr *diff.EventInjectionValidationError
		if errors.As(err, &evErr) {
			c.JSON(evErr.HTTPStatus, evErr)
			return
		}
		if replayVersionError(c, err) {
			return
		}

		var csgConflict *diff.CSGConflictError
		if errors.As(err, &csgConflict) {
			payload := gin.H{"code": csgConflict.Code, "error": csgConflict.Message}
			if len(csgConflict.Candidates) > 0 {
				payload["candidates"] = csgConflict.Candidates
			}
			if csgConflict.SandboxReport != nil {
				payload["csg_sandbox_report"] = csgConflict.SandboxReport
			}
			c.JSON(http.StatusConflict, payload)
			return
		}
		var csgMesh *diff.CSGMeshUnsupportedError
		if errors.As(err, &csgMesh) {
			payload := gin.H{"code": csgMesh.Code, "error": csgMesh.Message}
			if csgMesh.SandboxReport != nil {
				payload["csg_sandbox_report"] = csgMesh.SandboxReport
			}
			c.JSON(http.StatusUnprocessableEntity, payload)
			return
		}
		var csgNotPub *diff.CSGNotPublishedError
		if errors.As(err, &csgNotPub) {
			payload := gin.H{"code": csgNotPub.Code, "error": csgNotPub.Message}
			if csgNotPub.SandboxReport != nil {
				payload["csg_sandbox_report"] = csgNotPub.SandboxReport
			}
			c.JSON(http.StatusNotFound, payload)
			return
		}
		if strings.Contains(err.Error(), "404") {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if strings.Contains(err.Error(), "403") {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		if strings.Contains(err.Error(), "409") || strings.Contains(err.Error(), "offline") || strings.Contains(err.Error(), "leased") {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if strings.Contains(err.Error(), "400") {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(c, "execute", commonModels.AuditLevelP2,
		fmt.Sprintf("执行黄金套件回归: task_id=%d, agent_id=%d", task.ID, req.EnvAgentID),
		"golden_suite", id, task.Name, nil, task)

	c.JSON(http.StatusCreated, task)
}
