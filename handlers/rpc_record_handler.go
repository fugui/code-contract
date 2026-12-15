package handlers

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	commonAuth "code-common/backend/auth"
	"code-contract/internal/server/callgraph"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/noise"
	"code-contract/internal/server/recorder"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"code-contract/pkg/agentproto"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// RpcRecordListQuery RPC 记录检索查询参数
type RpcRecordListQuery struct {
	SessionID       uint64 `form:"session_id"`
	Scope           string `form:"scope"`
	SubsystemID     uint64 `form:"subsystem_id"`
	ModuleID        uint64 `form:"module_id"`
	ProcessID       uint64 `form:"process_id"`
	Direction       string `form:"direction"`
	ExchangeType    string `form:"exchange_type"`
	ServiceName     string `form:"service_name"`
	Operation       string `form:"operation"`
	SNO             uint64 `form:"sno"`
	TraceID         string `form:"trace_id"`
	Keyword         string `form:"keyword"`
	SortDir         string `form:"sort_dir"`
	IsReplayable    *bool  `form:"is_replayable"`
	HasError        *bool  `form:"has_error"`
	HideNoise       *bool  `form:"hide_noise"`
	ExcludeServices string `form:"exclude_services"`
	Page            int    `form:"page"`
	PageSize        int    `form:"page_size"`
}

func resolveRpcNoiseConfig(
	ctx context.Context,
	db *gorm.DB,
	productID uint,
	hideNoisePtr *bool,
	excludeCSV string,
) (bool, *agentproto.NoiseMatcher, []string) {
	hideNoise := true
	if hideNoisePtr != nil {
		hideNoise = *hideNoisePtr
	}
	combined := make([]string, 0)
	if cfg, err := noise.LoadEffectiveNoiseConfigForProduct(ctx, db, productID); err == nil && cfg != nil {
		combined = append(combined, cfg.EffectiveRules...)
	}
	if strings.TrimSpace(excludeCSV) != "" {
		combined = append(combined, agentproto.ParseNoiseRulesText(excludeCSV)...)
	}
	effectiveRules := agentproto.NormalizeNoiseRules(combined)
	return hideNoise, agentproto.NewNoiseMatcher(effectiveRules), effectiveRules
}

// ListRpcRecords 标准分页检索RPC 记录 (GET /api/rpc-records)
func ListRpcRecords(c *gin.Context) {
	db := models.DB
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}

	var query RpcRecordListQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的查询参数: " + err.Error()})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	productID := GetProductID(c)
	// 1. 公私域权限守卫检查
	if query.SessionID > 0 {
		var session models.RecordingSession
		if err := applyProductScope(db.WithContext(c.Request.Context()), productID).Select("id", "scope", "owner_id").Where("id = ?", query.SessionID).First(&session).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "录制批次不存在"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询录制批次失败: " + err.Error()})
			return
		}
		if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin {
			c.JSON(http.StatusForbidden, gin.H{"error": "无权访问该私有录制批次的RPC 记录"})
			return
		}
	}

	tx := applyProductScope(db.WithContext(c.Request.Context()).Model(&models.RpcRecord{}), productID).Omit("raw_req_packet", "raw_rsp_packet")

	if query.SessionID > 0 {
		tx = tx.Where("session_id = ?", query.SessionID)
	} else if !isAdmin {
		// 未指定 session_id 时，非管理员只能查看公开或本人的批次记录
		tx = tx.Where("session_id IN (?)",
			applyProductScope(db.Model(&models.RecordingSession{}), productID).Select("id").Where("scope = ? OR owner_id = ?", models.ScopeShared, userID),
		)
	}

	if query.SubsystemID > 0 {
		tx = tx.Where("subsystem_id = ?", query.SubsystemID)
	}
	if query.ModuleID > 0 {
		tx = tx.Where("(src_module_id = ? OR dst_module_id = ?)", query.ModuleID, query.ModuleID)
	}
	if query.ProcessID > 0 {
		tx = tx.Where("process_id = ?", query.ProcessID)
	}
	if query.Direction != "" {
		tx = tx.Where("direction = ?", query.Direction)
	}
	if query.ExchangeType != "" {
		tx = tx.Where("exchange_type = ?", query.ExchangeType)
	}
	if svc := strings.TrimSpace(query.ServiceName); svc != "" {
		expanded, expErr := topology.ExpandProtoToRuntimeServiceNamesForProduct(c.Request.Context(), db, productID, svc)
		if expErr == nil && len(expanded) > 0 {
			tx = tx.Where("(service_name ILIKE ? OR service_name IN ?)", "%"+svc+"%", expanded)
		} else {
			tx = tx.Where("service_name ILIKE ?", "%"+svc+"%")
		}
	}
	if op := strings.TrimSpace(query.Operation); op != "" {
		tx = tx.Where("operation ILIKE ?", "%"+op+"%")
	}
	if query.SNO > 0 {
		tx = tx.Where("sno = ?", query.SNO)
	}
	if tid := strings.TrimSpace(query.TraceID); tid != "" {
		tx = tx.Where("trace_id ILIKE ?", "%"+tid+"%")
	}
	if query.IsReplayable != nil {
		tx = tx.Where("is_replayable = ?", *query.IsReplayable)
	}
	if kwRaw := strings.TrimSpace(query.Keyword); kwRaw != "" {
		kw := "%" + kwRaw + "%"
		tx = tx.Where("(service_name ILIKE ? OR operation ILIKE ? OR trace_id ILIKE ? OR payload_json::text ILIKE ?)", kw, kw, kw, kw)
	}
	if query.HasError != nil {
		if *query.HasError {
			tx = tx.Where("(status_code <> 0 OR exchange_type = ? OR (headers_json->'meta'->>'biz_error')::boolean = true)", models.ExchangeReqOnly)
		} else {
			tx = tx.Where("(status_code = 0 AND exchange_type <> ? AND ((headers_json->'meta'->>'biz_error') IS DISTINCT FROM 'true'))", models.ExchangeReqOnly)
		}
	}

	hideNoise, noiseMatcher, effectiveRules := resolveRpcNoiseConfig(c.Request.Context(), db, productID, query.HideNoise, query.ExcludeServices)
	var hiddenNoiseCount int64
	if hideNoise {
		noiseParts := make([]string, 0, 2)
		noiseArgs := make([]interface{}, 0, 8)
		if !noiseMatcher.Empty() {
			if noiseClause, clauseArgs := noise.BuildNoiseSQLFilter(effectiveRules); noiseClause != "" {
				noiseParts = append(noiseParts, noiseClause)
				noiseArgs = append(noiseArgs, clauseArgs...)
			}
		}
		if !strings.EqualFold(strings.TrimSpace(query.ExchangeType), models.ExchangeMng) {
			noiseParts = append(noiseParts, "exchange_type = ?")
			noiseArgs = append(noiseArgs, models.ExchangeMng)
		}
		if len(noiseParts) > 0 {
			combinedClause := "(" + strings.Join(noiseParts, " OR ") + ")"
			hideCond := "(" + combinedClause + " AND status_code = 0 AND exchange_type <> ? AND ((headers_json->'meta'->>'biz_error') IS DISTINCT FROM 'true'))"
			hideArgs := append(append([]interface{}{}, noiseArgs...), models.ExchangeReqOnly)
			if cntErr := tx.Session(&gorm.Session{}).Where(hideCond, hideArgs...).Count(&hiddenNoiseCount).Error; cntErr == nil && hiddenNoiseCount > 0 {
				tx = tx.Where("NOT "+hideCond, hideArgs...)
			}
		}
	}

	var total int64
	if err := tx.Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "统计 RPC 记录总数失败: " + err.Error()})
		return
	}

	page := query.Page
	if page <= 0 {
		page = 1
	}
	pageSize := query.PageSize
	if pageSize <= 0 {
		pageSize = 25
	}

	sortDir := strings.ToLower(strings.TrimSpace(query.SortDir))
	if sortDir != "desc" {
		sortDir = "asc"
	}
	orderClause := "req_captured_at_ns ASC, seq_no ASC, id ASC"
	if sortDir == "desc" {
		orderClause = "req_captured_at_ns DESC, seq_no DESC, id DESC"
	}

	items := make([]models.RpcRecord, 0)
	if err := tx.Order(orderClause).Offset((page - 1) * pageSize).Limit(pageSize).Find(&items).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询 RPC 记录列表失败: " + err.Error()})
		return
	}

	var session *models.RecordingSession
	if query.SessionID > 0 {
		var s models.RecordingSession
		if err := applyProductScope(db.WithContext(c.Request.Context()), productID).Where("id = ?", query.SessionID).First(&s).Error; err == nil {
			session = &s
		}
	}
	hydratedItems := callgraph.HydrateRecords(db, session, items)
	hasMatcher := !noiseMatcher.Empty()
	for i := range hydratedItems {
		hydratedItems[i].IsNoise = strings.EqualFold(hydratedItems[i].ExchangeType, models.ExchangeMng) ||
			(hasMatcher && noiseMatcher.Match(hydratedItems[i].ServiceName, hydratedItems[i].Operation))
	}

	c.JSON(http.StatusOK, gin.H{
		"items":                 hydratedItems,
		"total":                 total,
		"page":                  page,
		"page_size":             pageSize,
		"hidden_noise_count":    hiddenNoiseCount,
		"effective_noise_rules": effectiveRules,
	})
}

// GetRpcRecordAnatomy 查询单条往返记录的四段解剖 DTO (GET /api/rpc-records/:id/anatomy)
func GetRpcRecordAnatomy(c *gin.Context) {
	db := models.DB
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}

	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的记录 ID"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	productID := GetProductID(c)
	var record models.RpcRecord
	q := applyProductScope(db.WithContext(c.Request.Context()), productID).Where("id = ?", id)
	if sIDStr := c.Query("session_id"); sIDStr != "" {
		if sID, sErr := strconv.ParseUint(sIDStr, 10, 64); sErr == nil && sID > 0 {
			q = q.Where("session_id = ?", sID)
		}
	}

	if err := q.First(&record).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "RPC 记录不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询RPC 记录失败: " + err.Error()})
		return
	}

	session, ok := readableRecording(c, db, productID, record.SessionID, userID, isAdmin)
	if !ok {
		return
	}
	dto, err := recorder.BuildPacketAnatomy(&record, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "组装四段报文解剖失败: " + err.Error()})
		return
	}

	dto.ContractSnapshot, err = session.AgentContract(record.AgentID)
	if err != nil {
		c.JSON(500, gin.H{"error": "录制版本信息损坏"})
		return
	}
	c.JSON(http.StatusOK, dto)
}

func readableRecording(c *gin.Context, db *gorm.DB, productID uint, sessionID uint64, userID uint, isAdmin bool) (*models.RecordingSession, bool) {
	var session models.RecordingSession
	err := applyProductScope(db.WithContext(c.Request.Context()), productID).Select("id", "scope", "owner_id", "contract_snapshots").Where("id=?", sessionID).First(&session).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(404, gin.H{"error": "录制批次不存在"})
		} else {
			c.JSON(500, gin.H{"error": "录制权限校验失败"})
		}
		return nil, false
	}
	if session.Scope != models.ScopeShared && session.OwnerID != userID && !isAdmin {
		c.JSON(403, gin.H{"error": "无权访问该私有录制批次"})
		return nil, false
	}
	return &session, true
}

// RedecodeRpcRecord 按需重新解码单条往返记录 (POST /api/rpc-records/:id/redecode)
func RedecodeRpcRecord(c *gin.Context) {
	db := models.DB
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}

	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的记录 ID"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	// 校验批次权限
	productID := GetProductID(c)
	var record models.RpcRecord
	if err := applyProductScope(db.WithContext(c.Request.Context()), productID).Where("id = ?", id).First(&record).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "RPC 记录不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询RPC 记录失败: " + err.Error()})
		return
	}

	session, ok := readableRecording(c, db, productID, record.SessionID, userID, isAdmin)
	if !ok {
		return
	}
	vid, err := requestVersion(c)
	if err != nil {
		versionError(c, err)
		return
	}
	db = db.WithContext(c.Request.Context())
	ready, err := models.PoolWritesReady(db)
	if err != nil {
		versionError(c, err)
		return
	}
	dec := GlobalDecoderRegistry
	warning := ""
	var target models.ContractSnapshot
	if ready {
		if vid == 0 {
			snap, e := session.AgentContract(record.AgentID)
			if e != nil {
				c.JSON(500, gin.H{"error": "录制版本信息损坏"})
				return
			}
			vid = snap.VersionID
			if vid == 0 {
				warning = "旧录制未保存版本，本次使用产品默认版本"
			}
		}
		dec, err = decoder.LoadVersion(db, productID, vid)
		if err != nil {
			versionError(c, err)
			return
		}
		target = dec.Snapshot(productID)
	} else if vid != 0 {
		versionError(c, models.ErrVersionConflict)
		return
	}
	dto, err := recorder.BuildRedecodedAnatomy(&record, dec)
	if err != nil {
		c.JSON(503, gin.H{"error": err.Error()})
		return
	}
	dto.VersionWarning = warning
	dto.ContractSnapshot = target
	c.JSON(http.StatusOK, dto)
}

// CallChainListQuery 调用树查询参数
type CallChainListQuery struct {
	ProcessID       uint64 `form:"process_id"`
	SubsystemID     uint64 `form:"subsystem_id"`
	ModuleID        uint64 `form:"module_id"`
	Direction       string `form:"direction"`
	ExchangeType    string `form:"exchange_type"`
	ServiceName     string `form:"service_name"`
	Operation       string `form:"operation"`
	SNO             uint64 `form:"sno"`
	TraceID         string `form:"trace_id"`
	EntityKey       string `form:"entity_key"`
	HasError        *bool  `form:"has_error"`
	IsReplayable    *bool  `form:"is_replayable"`
	Keyword         string `form:"keyword"`
	HideNoise       *bool  `form:"hide_noise"`
	ExcludeServices string `form:"exclude_services"`
	Page            int    `form:"page"`
	PageSize        int    `form:"page_size"`
}

// GetRecordingSessionCallChains 获取录制批次的调用树列表 (GET /api/recording-sessions/:id/call-chains)
func GetRecordingSessionCallChains(c *gin.Context) {
	db := models.DB
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}

	sessionID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || sessionID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的录制批次 ID"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	productID := GetProductID(c)
	// 1. ScopeReadGuard
	var session models.RecordingSession
	if err := applyProductScope(db.WithContext(c.Request.Context()), productID).Where("id = ?", sessionID).First(&session).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "录制批次不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询录制批次失败: " + err.Error()})
		return
	}
	if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权访问该私有录制批次的调用树"})
		return
	}

	var query CallChainListQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的查询参数: " + err.Error()})
		return
	}

	// 2. 加载该 session 的全量轻量记录
	var records []models.RpcRecord
	if err := applyProductScope(db.WithContext(c.Request.Context()).Model(&models.RpcRecord{}), productID).
		Omit("raw_req_packet", "raw_rsp_packet").
		Where("session_id = ?", sessionID).
		Order("req_captured_at_ns ASC, seq_no ASC, id ASC").
		Find(&records).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询RPC 记录失败: " + err.Error()})
		return
	}

	// 3. 构建调用树与降噪折叠
	var expandedSvcs []string
	if svc := strings.TrimSpace(query.ServiceName); svc != "" {
		if expanded, expErr := topology.ExpandProtoToRuntimeServiceNamesForProduct(c.Request.Context(), db, productID, svc); expErr == nil {
			expandedSvcs = expanded
		}
	}
	hideNoise, noiseMatcher, effectiveRules := resolveRpcNoiseConfig(c.Request.Context(), db, productID, query.HideNoise, query.ExcludeServices)
	filter := &callgraph.TreeFilterOptions{
		ProcessID:            query.ProcessID,
		SubsystemID:          query.SubsystemID,
		ModuleID:             query.ModuleID,
		Direction:            query.Direction,
		ExchangeType:         query.ExchangeType,
		ServiceName:          query.ServiceName,
		ExpandedServiceNames: expandedSvcs,
		Operation:            query.Operation,
		SNO:                  query.SNO,
		TraceID:              query.TraceID,
		EntityKey:            query.EntityKey,
		HasError:             query.HasError,
		IsReplayable:         query.IsReplayable,
		Keyword:              query.Keyword,
		HideNoise:            hideNoise,
		NoiseMatcher:         noiseMatcher,
	}

	treeRes := callgraph.BuildCallChainsWithStats(db.WithContext(c.Request.Context()), records, &session, filter)
	trees := treeRes.Groups
	chainSource := records
	if hideNoise && (!noiseMatcher.Empty() || treeRes.HiddenNoiseCount > 0) {
		chainSource = make([]models.RpcRecord, 0, len(treeRes.VisibleRecordIDs))
		for _, r := range records {
			if treeRes.VisibleRecordIDs[r.ID] {
				chainSource = append(chainSource, r)
			}
		}
	}
	entityChains := callgraph.BuildEntityChains(chainSource)
	if entityChains == nil {
		entityChains = []callgraph.EntityLifecycleChainDTO{}
	}

	// 4. 按根调用分页 (15/25/50/100, 默认 25)
	page := query.Page
	if page <= 0 {
		page = 1
	}
	pageSize := query.PageSize
	if pageSize != 15 && pageSize != 25 && pageSize != 50 && pageSize != 100 {
		pageSize = 25
	}

	total := len(trees)
	start := (page - 1) * pageSize
	end := start + pageSize
	if start > total {
		start = total
	}
	if end > total {
		end = total
	}

	pagedItems := make([]callgraph.CallChainGroupDTO, 0)
	if start < end {
		pagedItems = trees[start:end]
	}

	c.JSON(http.StatusOK, gin.H{
		"items":                    pagedItems,
		"total":                    total,
		"page":                     page,
		"page_size":                pageSize,
		"entity_chains":            entityChains,
		"hidden_noise_root_count":  treeRes.HiddenNoiseRootCount,
		"folded_noise_child_count": treeRes.FoldedNoiseChildCount,
		"hidden_noise_count":       treeRes.HiddenNoiseCount,
		"effective_noise_rules":    effectiveRules,
	})
}

// GetRecordingSessionCallChainSequence 获取单条调用链的时序泳道响应 (GET /api/recording-sessions/:id/call-chains/:rootRecordId/sequence)
func GetRecordingSessionCallChainSequence(c *gin.Context) {
	db := models.DB
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}

	sessionID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || sessionID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的录制批次 ID"})
		return
	}
	rootRecordID, err := strconv.ParseUint(c.Param("rootRecordId"), 10, 64)
	if err != nil || rootRecordID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的根记录 ID"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	productID := GetProductID(c)
	// 1. Session ScopeReadGuard
	var session models.RecordingSession
	if err := applyProductScope(db.WithContext(c.Request.Context()), productID).Where("id = ?", sessionID).First(&session).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "录制批次不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询录制批次失败: " + err.Error()})
		return
	}
	if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权访问该私有录制批次的时序泳道"})
		return
	}

	// 2. 检查可选的 replay_task_id 权限
	var replayTaskID uint64
	if rtStr := c.Query("replay_task_id"); rtStr != "" {
		parsedTaskID, err := strconv.ParseUint(rtStr, 10, 64)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的重放任务 ID"})
			return
		}
		var task models.ReplayTask
		if err := applyProductScope(db.WithContext(c.Request.Context()), productID).Where("id = ?", parsedTaskID).First(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "重放任务不存在"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询重放任务失败: " + err.Error()})
			return
		}
		if task.OwnerID != userID && !isAdmin {
			c.JSON(http.StatusForbidden, gin.H{"error": "无权查看该私有重放任务的泳道结果"})
			return
		}
		replayTaskID = parsedTaskID
	}

	var hideNoisePtr *bool
	if hnStr := strings.TrimSpace(c.Query("hide_noise")); hnStr != "" {
		if parsed, bErr := strconv.ParseBool(hnStr); bErr == nil {
			hideNoisePtr = &parsed
		}
	}
	hideNoise, noiseMatcher, _ := resolveRpcNoiseConfig(c.Request.Context(), db, productID, hideNoisePtr, c.Query("exclude_services"))

	dto, err := callgraph.BuildCallChainSequenceWithOptions(
		db.WithContext(c.Request.Context()),
		sessionID,
		rootRecordID,
		replayTaskID,
		callgraph.SequenceOptions{
			HideNoise:    hideNoise,
			NoiseMatcher: noiseMatcher,
		},
	)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, dto)
}

// GetRpcRecordReplayClosure 调用链闭包重放预览 (GET /api/rpc-records/:id/replay-closure)
func GetRpcRecordReplayClosure(c *gin.Context) {
	db := models.DB
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}

	recordID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || recordID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的RPC 记录 ID"})
		return
	}

	productID := GetProductID(c)
	var rec models.RpcRecord
	if err := applyProductScope(db.WithContext(c.Request.Context()), productID).Select("id", "session_id", "direction").Where("id = ?", recordID).First(&rec).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "RPC 记录不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询RPC 记录失败: " + err.Error()})
		return
	}

	if rec.Direction != "INGRESS" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "仅 INGRESS 入口记录支持重放闭包预览"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	// 校验 Session Scope
	var session models.RecordingSession
	if err := applyProductScope(db.WithContext(c.Request.Context()), productID).Where("id = ?", rec.SessionID).First(&session).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询录制批次失败: " + err.Error()})
		return
	}
	if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权访问该私有录制批次的重放闭包"})
		return
	}

	dto, err := callgraph.BuildReplayClosurePreview(db.WithContext(c.Request.Context()), rec.SessionID, rec.ID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, dto)
}
