package mutation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"code-contract/internal/server/callgraph"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/diff"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"code-contract/pkg/agentproto"

	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GoldenSuiteDTO 带有最近一次回归状态摘要的套件传输对象。
type GoldenSuiteDTO struct {
	CanManageActiveItems bool `json:"can_manage_active_items"`
	models.GoldenSuite
	DraftItemCount   int        `json:"draft_item_count"`
	LastReplayStatus *string    `json:"last_replay_status,omitempty"`
	LastReplayAt     *time.Time `json:"last_replay_at,omitempty"`
}

// NewGoldenSuiteDTO 新建套件元数据。
type NewGoldenSuiteDTO struct {
	Code             string   `json:"code" binding:"required"`
	Name             string   `json:"name" binding:"required"`
	ArchProcessID    uint64   `json:"arch_process_id" binding:"required"`
	Version          string   `json:"version"`
	ExtraIgnorePaths []string `json:"extra_ignore_paths"`
	Description      string   `json:"description"`
}

// CurateGoldenSuiteInput 沉淀黄金用例输入参数。
type CurateGoldenSuiteInput struct {
	ItemStatus string `json:"item_status"`
	diff.StatefulException
	SuiteID             *uint64                         `json:"suite_id"`
	NewSuite            *NewGoldenSuiteDTO              `json:"new_suite"`
	SessionID           uint64                          `json:"session_id" binding:"required"`
	RecordIDs           []uint64                        `json:"record_ids" binding:"required"`
	MaskRulesJSON       []models.MaskRule               `json:"mask_rules_json"`
	EventInjectionPlans []agentproto.EventInjectionPlan `json:"event_injection_plans,omitempty"`
}

// CurateGoldenSuiteResult 沉淀黄金用例结果。
type CurateGoldenSuiteResult struct {
	Suite      models.GoldenSuite
	AddedItems int
	DraftCount int
	ItemStatus string
	Skipped    map[uint64]bool
}

// ListGoldenSuitesInput 分页查询黄金套件输入。
type ListGoldenSuitesInput struct {
	ProductID     uint
	Page          int
	PageSize      int
	ArchProcessID uint64
	Status        string
	ServiceName   string
	Search        string
	Actor         Actor
}

// ListGoldenSuitesResult 分页查询黄金套件结果。
type ListGoldenSuitesResult struct {
	Items                []GoldenSuiteDTO
	CanManageActiveItems bool
	Total                int64
	Page                 int
	PageSize             int
	TotalPages           int
}

// GetGoldenSuiteResult 单个黄金套件详情结果。
type GetGoldenSuiteResult struct {
	Suite          GoldenSuiteDTO
	Items          []models.GoldenSuiteItemSummary
	DraftItemCount int
}

// UpdateGoldenSuiteInput 更新黄金套件元数据输入。
type UpdateGoldenSuiteInput struct {
	ProductID        uint
	SuiteID          uint64
	Name             string
	Version          string
	Status           string
	ExtraIgnorePaths []string
	Description      string
	Actor            Actor
}

// UpdateGoldenSuiteItemInput 更新单条黄金用例输入。
type UpdateGoldenSuiteItemInput struct {
	ProductID     uint
	SuiteID       uint64
	ItemID        uint64
	Name          string
	OrderNo       *int
	MaskRulesJSON []models.MaskRule
	Actor         Actor
}

// ListGoldenSuites 分页检索黄金套件并聚合最近重放摘要与可见草稿计数。
func ListGoldenSuites(ctx context.Context, db *gorm.DB, in ListGoldenSuitesInput) (*ListGoldenSuitesResult, error) {
	page := in.Page
	pageSize := in.PageSize
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 25
	}

	q := applyProductScope(db.WithContext(ctx).Model(&models.GoldenSuite{}), in.ProductID)
	if in.ArchProcessID > 0 {
		q = q.Where("arch_process_id = ?", in.ArchProcessID)
	}
	if in.Status != "" {
		q = q.Where("status = ?", in.Status)
	}
	if svc := strings.TrimSpace(in.ServiceName); svc != "" {
		expanded, expErr := topology.ExpandProtoToRuntimeServiceNamesForProduct(ctx, db, in.ProductID, svc)
		if expErr == nil && len(expanded) > 0 {
			q = q.Where(
				"EXISTS (SELECT 1 FROM contract_golden_suite_items i WHERE i.suite_id = contract_golden_suites.id AND i.item_status = ? AND i.service_name IN ?)",
				models.GoldenItemStatusActive, expanded,
			)
		} else {
			q = q.Where(
				"EXISTS (SELECT 1 FROM contract_golden_suite_items i WHERE i.suite_id = contract_golden_suites.id AND i.item_status = ? AND i.service_name = ?)",
				models.GoldenItemStatusActive, svc,
			)
		}
	}
	if search := strings.TrimSpace(in.Search); search != "" {
		pattern := "%" + search + "%"
		q = q.Where("code ILIKE ? OR name ILIKE ? OR description ILIKE ?", pattern, pattern, pattern)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, NewHTTPServiceError(http.StatusInternalServerError, "统计黄金套件数量失败: "+err.Error())
	}

	var suites []models.GoldenSuite
	if err := q.Preload("ArchProcess").
		Order("id DESC").
		Offset((page - 1) * pageSize).
		Limit(pageSize).
		Find(&suites).Error; err != nil {
		return nil, NewHTTPServiceError(http.StatusInternalServerError, "查询黄金套件列表失败: "+err.Error())
	}

	permissions := map[uint64]bool{}
	canManage := func(arch uint64) bool {
		if arch == 0 {
			return false
		}
		if _, ok := permissions[arch]; !ok {
			permissions[arch] = CanManageGoldenSuiteActiveItems(ctx, db, arch, in.Actor)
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

		type taskSummary struct {
			GoldenSuiteID uint64
			ResultStatus  string
			CreatedAt     time.Time
		}
		var recentTasks []taskSummary
		db.WithContext(ctx).
			Raw(`SELECT DISTINCT ON (golden_suite_id) golden_suite_id, result_status, created_at 
			     FROM contract_replay_tasks 
			     WHERE product_id = ? AND golden_suite_id IN ? AND trigger_source <> 'SINGLE_DEBUG'
			     ORDER BY golden_suite_id, id DESC`, in.ProductID, suiteIDs).
			Scan(&recentTasks)

		taskMap := make(map[uint64]taskSummary, len(recentTasks))
		for _, t := range recentTasks {
			taskMap[t.GoldenSuiteID] = t
		}

		type draftCountRow struct {
			SuiteID uint64
			Cnt     int
		}
		var draftRows []draftCountRow
		db.WithContext(ctx).
			Table("contract_golden_suite_items").
			Select("suite_id, COUNT(*) AS cnt").
			Where("suite_id IN ? AND item_status = ?", suiteIDs, models.GoldenItemStatusDraft).
			Where("suite_id IN ? OR (created_by=? AND created_by<>0)", managedIDs, in.Actor.UserID).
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

	return &ListGoldenSuitesResult{
		Items:                dtos,
		CanManageActiveItems: canManage(in.ArchProcessID),
		Total:                total,
		Page:                 page,
		PageSize:             pageSize,
		TotalPages:           int((total + int64(pageSize) - 1) / int64(pageSize)),
	}, nil
}

// GetGoldenSuite 查询单个黄金套件详情及调用者可见的用例摘要。
func GetGoldenSuite(ctx context.Context, db *gorm.DB, productID uint, suiteID uint64, actor Actor) (*GetGoldenSuiteResult, error) {
	var suite models.GoldenSuite
	if err := applyProductScope(db.WithContext(ctx).Preload("ArchProcess"), productID).First(&suite, suiteID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NewHTTPServiceError(http.StatusNotFound, "黄金契约套件不存在")
		}
		return nil, NewHTTPServiceError(http.StatusInternalServerError, "查询黄金套件失败: "+err.Error())
	}

	canManage := CanManageGoldenSuiteActiveItems(ctx, db, suite.ArchProcessID, actor)
	query := db.WithContext(ctx).Where("suite_id=?", suiteID)
	if !canManage {
		query = query.Where("item_status<>? OR (created_by=? AND created_by<>0)", models.GoldenItemStatusDraft, actor.UserID)
	}
	var items []models.GoldenSuiteItem
	if err := query.Order("order_no ASC").Find(&items).Error; err != nil {
		return nil, NewHTTPServiceError(http.StatusInternalServerError, "查询套件用例明细失败: "+err.Error())
	}

	summaries := make([]models.GoldenSuiteItemSummary, 0, len(items))
	draftCount := 0
	for _, it := range items {
		summaries = append(summaries, it.ToSummary())
		if it.ItemStatus == models.GoldenItemStatusDraft {
			draftCount++
		}
	}

	return &GetGoldenSuiteResult{
		Suite: GoldenSuiteDTO{
			CanManageActiveItems: canManage,
			GoldenSuite:          suite,
			DraftItemCount:       draftCount,
		},
		Items:          summaries,
		DraftItemCount: draftCount,
	}, nil
}

// CurateGoldenSuite 将录制会话中的入站 RPC 记录沉淀为自包含黄金契约用例。
func CurateGoldenSuite(ctx context.Context, db *gorm.DB, dec *decoder.Registry, productID uint, actor Actor, req CurateGoldenSuiteInput) (*CurateGoldenSuiteResult, error) {
	if len(req.RecordIDs) == 0 {
		return nil, NewHTTPServiceError(http.StatusBadRequest, "record_ids 不能为空")
	}

	var session models.RecordingSession
	if err := applyProductScope(db.WithContext(ctx), productID).First(&session, req.SessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NewHTTPServiceError(http.StatusNotFound, "录制批次不存在")
		}
		return nil, NewHTTPServiceError(http.StatusInternalServerError, "查询录制批次失败: "+err.Error())
	}
	if session.Scope == models.ScopePrivate && session.OwnerID != actor.UserID && !actor.IsAdmin {
		return nil, NewHTTPServiceError(http.StatusForbidden, "无权访问他人私有录制批次 (Anti-IDOR)")
	}

	var records []models.RpcRecord
	if err := db.WithContext(ctx).
		Where("product_id = ? AND id IN ? AND session_id = ?", productID, req.RecordIDs, req.SessionID).
		Order(models.ReplayCaptureOrder).Find(&records).Error; err != nil {
		return nil, NewHTTPServiceError(http.StatusInternalServerError, "查询选定RPC 记录失败: "+err.Error())
	}
	if len(records) != len(req.RecordIDs) {
		return nil, NewHTTPServiceError(http.StatusNotFound, "部分选定记录不存在或不属于该录制批次")
	}

	procIDMap := make(map[uint64]bool)
	for _, r := range records {
		if r.Direction != models.RpcDirIngress {
			return nil, NewHTTPServiceError(http.StatusBadRequest, "仅支持将 INGRESS 入站调用沉淀为黄金契约用例")
		}
		if !r.IsReplayable || len(r.RawReqPacket) == 0 || r.IsTruncated {
			return nil, NewHTTPServiceError(http.StatusBadRequest, "选定记录包含不可重放或已被截断的报文")
		}
		procIDMap[r.ProcessID] = true
	}

	procIDs := make([]uint64, 0, len(procIDMap))
	for pid := range procIDMap {
		procIDs = append(procIDs, pid)
	}
	var procs []models.Process
	if err := applyProcessProductScope(db.WithContext(ctx), productID).Where("id IN ?", procIDs).Find(&procs).Error; err != nil {
		return nil, NewHTTPServiceError(http.StatusInternalServerError, "查询进程信息失败: "+err.Error())
	}

	var targetArchProcID uint64
	for i, p := range procs {
		if i == 0 {
			targetArchProcID = p.ArchProcessID
		} else if p.ArchProcessID != targetArchProcID {
			return nil, NewHTTPServiceError(http.StatusBadRequest, "选定RPC 记录属于不同的架构进程，单套件仅允许同属单一标准架构进程")
		}
	}

	var suite models.GoldenSuite
	if req.SuiteID != nil && *req.SuiteID > 0 {
		if err := applyProductScope(db.WithContext(ctx), productID).First(&suite, *req.SuiteID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, NewHTTPServiceError(http.StatusNotFound, "目标黄金契约套件不存在")
			}
			return nil, NewHTTPServiceError(http.StatusInternalServerError, "查询黄金套件失败: "+err.Error())
		}
		if targetArchProcID > 0 && suite.ArchProcessID != targetArchProcID {
			return nil, NewHTTPServiceError(http.StatusBadRequest, "选定RPC 记录所属架构进程与目标套件架构进程不一致")
		}
	} else if req.NewSuite != nil {
		if req.NewSuite.ArchProcessID == 0 {
			req.NewSuite.ArchProcessID = targetArchProcID
		}
		if targetArchProcID > 0 && req.NewSuite.ArchProcessID != targetArchProcID {
			return nil, NewHTTPServiceError(http.StatusBadRequest, "选定RPC 记录所属架构进程与新建套件声明架构进程不一致")
		}
		if req.NewSuite.ArchProcessID > 0 {
			var ap models.ArchProcess
			if err := applyProductScope(db.WithContext(ctx), productID).First(&ap, req.NewSuite.ArchProcessID).Error; err != nil {
				return nil, NewHTTPServiceError(http.StatusNotFound, "指定的架构进程不存在或不属于当前产品")
			}
		}

		var existingCount int64
		applyProductScope(db.WithContext(ctx).Model(&models.GoldenSuite{}), productID).
			Where("code = ?", req.NewSuite.Code).Count(&existingCount)
		if existingCount > 0 {
			return nil, NewHTTPServiceError(http.StatusConflict, fmt.Sprintf("套件编码 [%s] 已被占用", req.NewSuite.Code))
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
			CreatedBy:        actor.UserID,
			CreatedAt:        time.Now(),
			UpdatedAt:        time.Now(),
		}
	} else {
		return nil, NewHTTPServiceError(http.StatusBadRequest, "必须提供 suite_id 或 new_suite 参数")
	}

	canManage := CanManageGoldenSuiteActiveItems(ctx, db, suite.ArchProcessID, actor)
	itemStatus, stErr := ResolveNewGoldenItemStatus(req.ItemStatus, canManage, false)
	if stErr != nil {
		return nil, stErr
	}
	if err := req.StatefulException.Validate(canManage, false); err != nil {
		return nil, err
	}
	egressRecords, loadErr := diff.LoadReplayEgress(db.WithContext(ctx), productID, req.SessionID, records, req.EventInjectionPlans)
	if loadErr != nil {
		return nil, loadErr
	}

	var srcSession models.RecordingSession
	itemCSGSnapshots := datatypes.JSON([]byte("[]"))
	if err := applyProductScope(db.WithContext(ctx), productID).
		Select("id, csg_snapshots").
		First(&srcSession, req.SessionID).Error; err == nil && len(srcSession.CSGSnapshots) > 0 {
		copied := make([]byte, len(srcSession.CSGSnapshots))
		copy(copied, srcSession.CSGSnapshots)
		itemCSGSnapshots = datatypes.JSON(copied)
	}

	maskBytes, _ := json.Marshal(req.MaskRulesJSON)
	if len(maskBytes) == 0 {
		maskBytes = []byte("[]")
	}

	hydratedEventPlans, hErr := diff.HydrateEventInjectionPlans(ctx, db, productID, req.SessionID, req.EventInjectionPlans)
	if hErr != nil {
		var evErr *diff.EventInjectionValidationError
		if errors.As(hErr, &evErr) {
			return nil, evErr
		}
		return nil, NewHTTPServiceError(http.StatusUnprocessableEntity, hErr.Error())
	}
	scoped := map[uint64][]agentproto.MockRuleDownstream{}
	for _, r := range records {
		scoped[r.ID] = callgraph.BuildScopedMockRules(callgraph.ScopeEgress(r, egressRecords))
	}
	snap, sErr := session.AgentContract(records[0].AgentID)
	if sErr != nil {
		return nil, sErr
	}
	matched, skipped, vErr := ValidateSavedEvents(db.WithContext(ctx), dec, productID, snap.VersionID, suite.ArchProcessID, records, scoped, hydratedEventPlans, req.ItemIDs)
	if vErr != nil {
		return nil, vErr
	}
	eventPlansByRecord := map[uint64][]agentproto.EventInjectionPlan{}
	for _, p := range matched {
		if skipped[p.PreconditionItemID] {
			return nil, &diff.EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       diff.ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("前置 #%d 为草稿", p.PreconditionItemID),
			}
		}
		eventPlansByRecord[p.TargetRecordID] = append(eventPlansByRecord[p.TargetRecordID], p)
	}

	sessID := req.SessionID
	var newItems []models.GoldenSuiteItem
	txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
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

			matchedEgress := callgraph.ScopeEgress(rec, egressRecords)
			scopedMocks := scoped[rec.ID]
			scopedMocksJSON, _ := json.Marshal(scopedMocks)
			egressEndpoints := ExtractDownstreamEPs(matchedEgress)
			egressEndpointsJSON, _ := json.Marshal(egressEndpoints)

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
				EventInjectionSnapshots: datatypes.JSON([]byte("[]")),
				OriginType:              models.GoldenItemOriginRecorded,
				ItemStatus:              itemStatus,
				CreatedBy:               actor.UserID,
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
		return nil, NewHTTPServiceError(http.StatusInternalServerError, "持久化自包含黄金用例失败: "+txErr.Error())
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
	return &CurateGoldenSuiteResult{
		Suite:      suite,
		AddedItems: len(newItems),
		DraftCount: draftCount,
		ItemStatus: itemStatus,
		Skipped:    skipped,
	}, nil
}

// UpdateGoldenSuite 更新黄金套件元数据。
func UpdateGoldenSuite(ctx context.Context, db *gorm.DB, in UpdateGoldenSuiteInput) (models.GoldenSuite, models.GoldenSuite, error) {
	var suite models.GoldenSuite
	if err := applyProductScope(db.WithContext(ctx), in.ProductID).First(&suite, in.SuiteID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return suite, suite, NewHTTPServiceError(http.StatusNotFound, "黄金契约套件不存在")
		}
		return suite, suite, NewHTTPServiceError(http.StatusInternalServerError, "查询黄金套件失败: "+err.Error())
	}

	if in.Status != models.GoldenSuiteStatusActive && in.Status != models.GoldenSuiteStatusArchived {
		return suite, suite, NewHTTPServiceError(http.StatusBadRequest, "status 必须为 ACTIVE 或 ARCHIVED")
	}

	ignoreBytes, _ := json.Marshal(in.ExtraIgnorePaths)
	if len(ignoreBytes) == 0 {
		ignoreBytes = []byte("[]")
	}

	before := suite
	suite.Name = in.Name
	if in.Version != "" {
		suite.Version = in.Version
	}
	suite.Status = in.Status
	suite.ExtraIgnorePaths = datatypes.JSON(ignoreBytes)
	suite.Description = in.Description
	suite.UpdatedAt = time.Now()
	if in.Actor.UserID != 0 {
		suite.UpdatedBy = in.Actor.UserID
	}

	if err := db.WithContext(ctx).Save(&suite).Error; err != nil {
		return before, suite, NewHTTPServiceError(http.StatusInternalServerError, "更新黄金套件失败: "+err.Error())
	}
	return before, suite, nil
}

// UpdateGoldenSuiteItem 更新黄金用例基础元数据（名称、执行序号、脱敏规则）。
func UpdateGoldenSuiteItem(ctx context.Context, db *gorm.DB, dec *decoder.Registry, in UpdateGoldenSuiteItemInput) (models.GoldenSuiteItem, models.GoldenSuiteItem, error) {
	var item models.GoldenSuiteItem
	if _, findErr := findGoldenSuiteInProduct(db.WithContext(ctx), in.ProductID, in.SuiteID); findErr != nil {
		return item, item, NewHTTPServiceError(http.StatusNotFound, "黄金契约套件不存在")
	}
	if err := db.WithContext(ctx).Where("suite_id = ? AND id = ?", in.SuiteID, in.ItemID).First(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return item, item, NewHTTPServiceError(http.StatusNotFound, "黄金用例不存在")
		}
		return item, item, NewHTTPServiceError(http.StatusInternalServerError, "查询用例失败: "+err.Error())
	}

	before := item
	if in.Name != "" {
		item.Name = in.Name
	}
	if in.OrderNo != nil && *in.OrderNo > 0 && *in.OrderNo != item.OrderNo {
		var conflictCount int64
		db.WithContext(ctx).Model(&models.GoldenSuiteItem{}).
			Where("suite_id = ? AND order_no = ? AND id != ?", in.SuiteID, *in.OrderNo, in.ItemID).
			Count(&conflictCount)
		if conflictCount > 0 {
			return before, item, NewHTTPServiceError(http.StatusConflict, fmt.Sprintf("执行序号 %d 已被占用", *in.OrderNo))
		}
		item.OrderNo = *in.OrderNo
	}
	if in.MaskRulesJSON != nil {
		maskBytes, _ := json.Marshal(in.MaskRulesJSON)
		item.MaskRulesJSON = datatypes.JSON(maskBytes)
	}
	item.UpdatedAt = time.Now()

	if err := ChangeGoldenItem(db.WithContext(ctx), dec, in.Actor, &item, false); err != nil {
		return before, item, err
	}
	return before, item, nil
}

// DeleteGoldenSuiteItem 删除单条黄金用例。
func DeleteGoldenSuiteItem(ctx context.Context, db *gorm.DB, dec *decoder.Registry, productID uint, suiteID, itemID uint64, actor Actor) (models.GoldenSuiteItem, error) {
	var item models.GoldenSuiteItem
	if _, findErr := findGoldenSuiteInProduct(db.WithContext(ctx), productID, suiteID); findErr != nil {
		return item, NewHTTPServiceError(http.StatusNotFound, "黄金契约套件不存在")
	}
	if err := db.WithContext(ctx).Where("suite_id = ? AND id = ?", suiteID, itemID).First(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return item, NewHTTPServiceError(http.StatusNotFound, "黄金用例不存在")
		}
		return item, NewHTTPServiceError(http.StatusInternalServerError, "查询用例失败: "+err.Error())
	}
	if err := ChangeGoldenItem(db.WithContext(ctx), dec, actor, &item, true); err != nil {
		return item, err
	}
	return item, nil
}

// DeleteGoldenSuite 删除整个黄金契约套件（若生效且存在运行中重放任务则拒绝）。
func DeleteGoldenSuite(ctx context.Context, db *gorm.DB, productID uint, suiteID uint64) (models.GoldenSuite, error) {
	var suite models.GoldenSuite
	if err := applyProductScope(db.WithContext(ctx), productID).First(&suite, suiteID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return suite, NewHTTPServiceError(http.StatusNotFound, "黄金契约套件不存在")
		}
		return suite, NewHTTPServiceError(http.StatusInternalServerError, "查询黄金套件失败: "+err.Error())
	}

	if suite.Status == models.GoldenSuiteStatusActive {
		var runningCount int64
		db.WithContext(ctx).Model(&models.ReplayTask{}).
			Where("golden_suite_id = ? AND lifecycle_state IN ('PENDING','ARMED','INJECTING')", suiteID).
			Count(&runningCount)
		if runningCount > 0 {
			return suite, NewHTTPServiceError(http.StatusConflict, "套件当前处于生效态且存在运行中的重放任务，禁止删除")
		}
	}

	if err := db.WithContext(ctx).Delete(&suite).Error; err != nil {
		return suite, NewHTTPServiceError(http.StatusInternalServerError, "删除黄金套件失败: "+err.Error())
	}
	return suite, nil
}
