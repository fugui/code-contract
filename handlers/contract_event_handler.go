package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	commonAuth "code-common/backend/auth"
	"code-contract/internal/server/callgraph"
	"code-contract/internal/server/recorder"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"github.com/gin-gonic/gin"
)

func loadAuthorizedRecordingSession(c *gin.Context, sessionID uint64) (*models.RecordingSession, bool) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return nil, false
	}
	productID := GetProductID(c)
	var session models.RecordingSession
	q := models.DB.WithContext(c.Request.Context()).Where("id = ?", sessionID)
	if productID > 0 {
		q = q.Where("product_id = ?", productID)
	}
	if err := q.First(&session).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "录制批次不存在"})
		return nil, false
	}
	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}
	if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权访问私有录制批次的契约事件"})
		return nil, false
	}
	return &session, true
}

// ListRecordingSessionContractEvents 查询录制批次捕获的契约事件 (GET /api/recording-sessions/:id/contract-events)
func ListRecordingSessionContractEvents(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	sessionID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || sessionID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的录制批次 ID"})
		return
	}
	session, ok := loadAuthorizedRecordingSession(c, sessionID)
	if !ok {
		return
	}

	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "50"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 50
	}

	q := models.DB.WithContext(c.Request.Context()).Model(&models.ContractEventRecord{}).
		Where("session_id = ? AND product_id = ?", session.ID, session.ProductID)
	if topic := strings.TrimSpace(c.Query("topic")); topic != "" {
		q = q.Where("topic = ?", topic)
	}
	if side := strings.ToUpper(strings.TrimSpace(c.Query("side"))); side != "" {
		q = q.Where("side = ?", side)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "统计契约事件失败: " + err.Error()})
		return
	}

	items := make([]models.ContractEventRecord, 0)
	if err := q.Order("occurred_at ASC, id ASC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&items).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询契约事件失败: " + err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// ReconcileRecordingSessionContractEvents 对比录制期 PUB 契约事件与同窗口 SCQueueActionRep.actionids (GET /api/recording-sessions/:id/contract-events/reconcile)
func ReconcileRecordingSessionContractEvents(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	sessionID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || sessionID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的录制批次 ID"})
		return
	}
	session, ok := loadAuthorizedRecordingSession(c, sessionID)
	if !ok {
		return
	}

	topic := strings.TrimSpace(c.Query("topic"))
	summary, err := recorder.ReconcileSessionEvents(c.Request.Context(), models.DB, session.ID, topic)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "契约事件对账失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, summary)
}

// GetContractEventAnatomy 查询单条契约事件的报文解剖与关联 RPC (GET /api/contract-events/:id/anatomy)
func GetContractEventAnatomy(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	eventID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || eventID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的契约事件 ID"})
		return
	}

	productID := GetProductID(c)
	q := models.DB.WithContext(c.Request.Context()).Where("id = ?", eventID)
	if productID > 0 {
		q = q.Where("product_id = ?", productID)
	}
	if sessStr := strings.TrimSpace(c.Query("session_id")); sessStr != "" {
		if sid, sErr := strconv.ParseUint(sessStr, 10, 64); sErr == nil && sid > 0 {
			q = q.Where("session_id = ?", sid)
		}
	}

	var rec models.ContractEventRecord
	if err := q.First(&rec).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "契约事件记录不存在"})
		return
	}

	if _, ok := loadAuthorizedRecordingSession(c, rec.SessionID); !ok {
		return
	}

	var binding *models.ContractEventBinding
	if models.DB.Migrator().HasTable(&models.ContractEventBinding{}) {
		var b models.ContractEventBinding
		if rec.BindingID != nil && *rec.BindingID > 0 {
			if err := models.DB.WithContext(c.Request.Context()).Where("id = ?", *rec.BindingID).First(&b).Error; err == nil {
				binding = &b
			}
		}
		if binding == nil {
			bq := models.DB.WithContext(c.Request.Context()).Where("topic = ?", rec.Topic)
			if rec.ProductID > 0 {
				bq = bq.Where("product_id = ?", rec.ProductID)
			}
			if err := bq.Order("enabled DESC, id ASC").First(&b).Error; err == nil {
				binding = &b
			}
		}
	}
	if binding == nil {
		for _, tmpl := range models.DefaultContractEventBindingTemplates() {
			if tmpl.Topic == rec.Topic {
				copyTmpl := tmpl
				binding = &copyTmpl
				break
			}
		}
	}

	relatedRpcs := findRelatedRpcsForEvent(c, &rec, binding)
	dto := recorder.BuildContractEventAnatomy(&rec, binding, relatedRpcs)
	c.JSON(http.StatusOK, dto)
}

func findRelatedRpcsForEvent(c *gin.Context, rec *models.ContractEventRecord, binding *models.ContractEventBinding) []recorder.RelatedEventRpcDTO {
	if models.DB == nil || rec == nil || !models.DB.Migrator().HasTable(&models.RpcRecord{}) {
		return []recorder.RelatedEventRpcDTO{}
	}
	var corrValStr string
	if len(rec.Correlation) > 0 {
		var corrMap map[string]any
		if err := json.Unmarshal(rec.Correlation, &corrMap); err == nil {
			field := models.DefaultActionResultCorrelationField
			if binding != nil && strings.TrimSpace(binding.CorrelationField) != "" {
				field = strings.TrimSpace(binding.CorrelationField)
			}
			if v, ok := corrMap[field]; ok && v != nil {
				corrValStr = strings.TrimSpace(jsonScalarString(v))
			} else {
				for _, v := range corrMap {
					if v != nil {
						corrValStr = strings.TrimSpace(jsonScalarString(v))
						if corrValStr != "" {
							break
						}
					}
				}
			}
		}
	}

	var candidates []models.RpcRecord
	rq := models.DB.WithContext(c.Request.Context()).
		Omit("raw_req_packet", "raw_rsp_packet").
		Where("session_id = ?", rec.SessionID)
	if rec.ProductID > 0 {
		rq = rq.Where("product_id = ?", rec.ProductID)
	}
	_ = rq.Order("req_captured_at_ns ASC, seq_no ASC, id ASC").Limit(200).Find(&candidates).Error

	entryOp := ""
	if binding != nil {
		entryOp = strings.TrimSpace(binding.EntryOperation)
	}

	out := make([]recorder.RelatedEventRpcDTO, 0)
	seen := make(map[uint64]bool)
	for _, r := range candidates {
		relation := ""
		if rec.TraceID != "" && rec.TraceID != "0" && r.TraceID == rec.TraceID {
			relation = "TRACE_MATCH"
		} else if corrValStr != "" && corrValStr != "0" && len(r.PayloadJSON) > 0 {
			var payload struct {
				Req json.RawMessage `json:"req"`
				Rsp json.RawMessage `json:"rsp"`
			}
			if json.Unmarshal(r.PayloadJSON, &payload) == nil {
				if strings.Contains(string(payload.Rsp), corrValStr) {
					relation = "CORRELATION_PRODUCER"
				} else if strings.Contains(string(payload.Req), corrValStr) {
					relation = "CORRELATION_CONSUMER"
				}
			}
		}
		if relation == "" && entryOp != "" && strings.EqualFold(r.Operation, entryOp) {
			relation = "ENTRY_OPERATION"
		}
		if relation == "" || seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		out = append(out, recorder.RelatedEventRpcDTO{
			RecordID:    strconv.FormatUint(r.ID, 10),
			SeqNo:       r.SeqNo,
			Direction:   r.Direction,
			ServiceName: r.ServiceName,
			Operation:   r.Operation,
			Relation:    relation,
		})
		if len(out) >= 20 {
			break
		}
	}
	return out
}

func jsonScalarString(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case float64:
		return strconv.FormatInt(int64(val), 10)
	case int64:
		return strconv.FormatInt(val, 10)
	case int:
		return strconv.Itoa(val)
	default:
		b, _ := json.Marshal(val)
		return string(b)
	}
}

// SuggestSessionEventInjectionPlans 自动分析并推荐重放任务需携带的契约事件注入计划 (GET /api/recording-sessions/:id/event-injection-plans/suggest)
func SuggestSessionEventInjectionPlans(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	sessionID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || sessionID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的录制批次 ID"})
		return
	}
	session, ok := loadAuthorizedRecordingSession(c, sessionID)
	if !ok {
		return
	}

	var selectedRecordIDs []uint64
	if raw := strings.TrimSpace(c.Query("record_ids")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if id, pErr := strconv.ParseUint(strings.TrimSpace(part), 10, 64); pErr == nil && id > 0 {
				selectedRecordIDs = append(selectedRecordIDs, id)
			}
		}
	}

	plans, events, warnings, err := callgraph.SuggestEventInjectionPlans(models.DB.WithContext(c.Request.Context()), session.ProductID, session.ID, selectedRecordIDs)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "分析契约事件注入计划失败: " + err.Error()})
		return
	}
	if plans == nil {
		plans = []agentproto.EventInjectionPlan{}
	}
	if events == nil {
		events = []callgraph.ReplayClosureEventItemDTO{}
	}
	if warnings == nil {
		warnings = []string{}
	}
	c.JSON(http.StatusOK, gin.H{
		"plans":    plans,
		"events":   events,
		"warnings": warnings,
	})
}
