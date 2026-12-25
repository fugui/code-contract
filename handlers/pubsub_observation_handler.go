package handlers

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/callgraph"
	"code-contract/internal/server/recorder"
	"code-contract/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// PubsubObservationListItemDTO 列表投影（严格省略 payload_bytes / Hex / 解码 JSON，ADR-46 O-1）
type PubsubObservationListItemDTO struct {
	ID              uint64 `json:"id"`
	OccurredAt      string `json:"occurred_at"`
	ProductID       uint   `json:"product_id"`
	VersionID       uint   `json:"version_id"`
	AgentID         uint64 `json:"agent_id"`
	SessionID       uint64 `json:"session_id"`
	SourceSeq       uint64 `json:"source_seq"`
	ProcessID       uint64 `json:"process_id"`
	ArchProcessID   uint64 `json:"arch_process_id"`
	Side            string `json:"side"`
	Topic           string `json:"topic"`
	TopicID         uint64 `json:"topic_id"`
	PID             uint32 `json:"pid"`
	UID             uint32 `json:"uid"`
	ProcessName     string `json:"process_name"`
	EnvelopeStatus  string `json:"envelope_status"`
	PayloadSHA256   string `json:"payload_sha256"`
	OrigLen         uint32 `json:"orig_len"`
	Truncated       bool   `json:"truncated"`
	TraceID         string `json:"trace_id"`
	SpanID          string `json:"span_id"`
	FatherSpanID    string `json:"father_span_id"`
	SampleRate      uint32 `json:"sample_rate"`
	SuppressedCount uint64 `json:"suppressed_count"`
}

// PubsubObservationDetailDTO 单条观测详情（仅会话 Owner 或管理员可读，含 Hex 与版本化解码结果，ADR-46 O-1 / D7）
type PubsubObservationDetailDTO struct {
	PubsubObservationListItemDTO
	PayloadHex     string          `json:"payload_hex"`
	PayloadLen     int             `json:"payload_len"`
	CanTrustDecode bool            `json:"can_trust_decode"`
	DecodeStatus   string          `json:"decode_status"` // OK | TRUNCATED | DECODE_FAILED | EMPTY_RAW | RAW_BYTES | NO_CATALOG | SNAPSHOT_ERROR | DECODE_ERROR
	DecodeError    string          `json:"decode_error,omitempty"`
	DecodedJSON    json.RawMessage `json:"decoded_json,omitempty"`
	CatalogID      *uint64         `json:"catalog_id,omitempty"`
	PayloadFormat  string          `json:"payload_format,omitempty"`
	PayloadType    string          `json:"payload_type,omitempty"`
}

type observationDecodeResult struct {
	DecodeStatus  string
	DecodeError   string
	DecodedJSON   json.RawMessage
	CatalogID     *uint64
	PayloadFormat string
	PayloadType   string
}

// observationPayloadDecoderHook 允许 Stage 4 注入版本化 PROTOBUF / C_STRUCT 解码器
var observationPayloadDecoderHook func(ctx context.Context, db *gorm.DB, session *models.RecordingSession, rec *models.PubsubObservationRecord) observationDecodeResult

func toObservationListItemDTO(r models.PubsubObservationRecord) PubsubObservationListItemDTO {
	return PubsubObservationListItemDTO{
		ID:              r.ID,
		OccurredAt:      r.OccurredAt.UTC().Format("2006-01-02T15:04:05.999999999Z07:00"),
		ProductID:       r.ProductID,
		VersionID:       r.VersionID,
		AgentID:         r.AgentID,
		SessionID:       r.SessionID,
		SourceSeq:       r.SourceSeq,
		ProcessID:       r.ProcessID,
		ArchProcessID:   r.ArchProcessID,
		Side:            r.Side,
		Topic:           r.Topic,
		TopicID:         r.TopicID,
		PID:             r.PID,
		UID:             r.UID,
		ProcessName:     r.ProcessName,
		EnvelopeStatus:  r.EnvelopeStatus,
		PayloadSHA256:   r.PayloadSHA256,
		OrigLen:         r.OrigLen,
		Truncated:       r.Truncated,
		TraceID:         r.TraceID,
		SpanID:          r.SpanID,
		FatherSpanID:    r.FatherSpanID,
		SampleRate:      r.SampleRate,
		SuppressedCount: r.SuppressedCount,
	}
}

func defaultDecodeObservationPayload(rec *models.PubsubObservationRecord) observationDecodeResult {
	if rec == nil {
		return observationDecodeResult{DecodeStatus: "DECODE_ERROR", DecodeError: "观测记录为空"}
	}
	if rec.Truncated {
		return observationDecodeResult{
			DecodeStatus: "TRUNCATED",
			DecodeError:  "观测载荷已截断，禁止执行可信业务解码或关联键提取",
		}
	}
	switch rec.EnvelopeStatus {
	case models.EnvelopeStatusDecodeFailed:
		return observationDecodeResult{
			DecodeStatus: "DECODE_FAILED",
			DecodeError:  "DataWithTrace 剥壳失败 (DECODE_FAILED)，仅展示原始十六进制供排查",
		}
	case models.EnvelopeStatusEmptyRaw:
		return observationDecodeResult{
			DecodeStatus:  "EMPTY_RAW",
			PayloadFormat: models.EventPayloadFormatRawBytes,
		}
	default:
		return observationDecodeResult{
			DecodeStatus:  "RAW_BYTES",
			PayloadFormat: models.EventPayloadFormatRawBytes,
		}
	}
}

// ListRecordingSessionPubsubObservations 查询录制批次内的 Pub/Sub 盲录观测元数据列表
// GET /api/recording-sessions/:id/pubsub-observations
// 严格遵守 O-1：
//   - 跨产品隔离
//   - PRIVATE 会话仅 Owner/Admin 可见，他人返 403
//   - SHARED 会话允许可见成员查询列表与统计，但 SQL 与 JSON 均省略 payload_bytes
func ListRecordingSessionPubsubObservations(c *gin.Context) {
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

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}
	canViewPayload := isAdmin || (userID > 0 && session.OwnerID == userID)

	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "25"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 25
	}

	q := models.DB.WithContext(c.Request.Context()).
		Model(&models.PubsubObservationRecord{}).
		Omit("payload_bytes").
		Where("session_id = ? AND product_id = ?", session.ID, session.ProductID)

	if topic := strings.TrimSpace(c.Query("topic")); topic != "" {
		q = q.Where("topic = ?", topic)
	}
	if search := strings.TrimSpace(c.Query("search")); search != "" {
		q = q.Where("topic ILIKE ? OR process_name ILIKE ?", "%"+search+"%", "%"+search+"%")
	}
	if side := strings.ToUpper(strings.TrimSpace(c.Query("side"))); side != "" {
		q = q.Where("side = ?", side)
	}
	if envStatus := strings.ToUpper(strings.TrimSpace(c.Query("envelope_status"))); envStatus != "" {
		q = q.Where("envelope_status = ?", envStatus)
	}
	if truncRaw := strings.TrimSpace(c.Query("truncated")); truncRaw != "" {
		if val, pErr := strconv.ParseBool(truncRaw); pErr == nil {
			q = q.Where("truncated = ?", val)
		}
	}
	if pidRaw := strings.TrimSpace(c.Query("pid")); pidRaw != "" {
		if pidVal, pErr := strconv.ParseUint(pidRaw, 10, 32); pErr == nil && pidVal > 0 {
			q = q.Where("pid = ?", uint32(pidVal))
		}
	}
	if procRaw := strings.TrimSpace(c.Query("process_id")); procRaw != "" {
		if procID, pErr := strconv.ParseUint(procRaw, 10, 64); pErr == nil && procID > 0 {
			q = q.Where("process_id = ?", procID)
		}
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "统计观测记录失败: " + err.Error()})
		return
	}

	var rows []models.PubsubObservationRecord
	if err := q.Order("occurred_at ASC, source_seq ASC, id ASC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询观测记录失败: " + err.Error()})
		return
	}

	items := make([]PubsubObservationListItemDTO, 0, len(rows))
	for _, r := range rows {
		items = append(items, toObservationListItemDTO(r))
	}

	var suppressionSummary []models.ObservationSuppressionEntry
	if len(session.ObservationSuppressionSummary) > 0 {
		_ = json.Unmarshal(session.ObservationSuppressionSummary, &suppressionSummary)
	}
	if suppressionSummary == nil {
		suppressionSummary = []models.ObservationSuppressionEntry{}
	}
	var statsSummary models.ObservationStatsTotals
	if len(session.ObservationStatsSummary) > 0 {
		_ = json.Unmarshal(session.ObservationStatsSummary, &statsSummary)
	}

	c.JSON(http.StatusOK, gin.H{
		"items":                     items,
		"total":                     total,
		"page":                      page,
		"page_size":                 pageSize,
		"can_view_payload":          canViewPayload,
		"blind_observation_enabled": session.BlindObservationEnabled,
		"suppression_summary":       suppressionSummary,
		"stats_summary":             statsSummary,
	})
}

// GetPubsubObservationDetail 查询单条盲录观测记录详情（含原始 Hex 与版本化解码 JSON）
// GET /api/pubsub-observations/:id
// 严格遵守 ADR-46 O-1：
//   - 跨产品隔离（产品不匹配返回 404）
//   - 即使会话为 SHARED 或由 PRIVATE 发布为 SHARED，原始载荷 / Hex / 解码 JSON 仍仅限会话 Owner 或管理员读取，越权一律返回 403
func GetPubsubObservationDetail(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	obsID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || obsID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的观测记录 ID"})
		return
	}

	productID := GetProductID(c)
	q := models.DB.WithContext(c.Request.Context()).Where("id = ?", obsID)
	if productID > 0 {
		q = q.Where("product_id = ?", productID)
	}
	if sessRaw := strings.TrimSpace(c.Query("session_id")); sessRaw != "" {
		if sid, sErr := strconv.ParseUint(sessRaw, 10, 64); sErr == nil && sid > 0 {
			q = q.Where("session_id = ?", sid)
		}
	}

	var rec models.PubsubObservationRecord
	if err := q.First(&rec).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "观测记录不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询观测记录失败: " + err.Error()})
		return
	}

	var session models.RecordingSession
	sq := models.DB.WithContext(c.Request.Context()).Where("id = ?", rec.SessionID)
	if productID > 0 {
		sq = sq.Where("product_id = ?", productID)
	}
	if err := sq.First(&session).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "观测记录所属录制批次不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询录制批次失败: " + err.Error()})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}
	// ADR-46 O-1 核心硬门禁：无论会话是 PRIVATE 还是 SHARED（含 PRIVATE -> SHARED），
	// 原始载荷 / Hex / 解码 JSON 仅限会话所有者与管理员可读，他人越权一律返 403。
	if !isAdmin && (userID == 0 || session.OwnerID != userID) {
		c.JSON(http.StatusForbidden, gin.H{
			"error": "无权查看观测记录的原始载荷、Hex 或解码详情（仅会话所有者或管理员可读，ADR-46 O-1）",
		})
		return
	}

	var decRes observationDecodeResult
	if rec.CanTrustDecode() && observationPayloadDecoderHook != nil {
		decRes = observationPayloadDecoderHook(c.Request.Context(), models.DB, &session, &rec)
	} else {
		decRes = defaultDecodeObservationPayload(&rec)
	}

	dto := PubsubObservationDetailDTO{
		PubsubObservationListItemDTO: toObservationListItemDTO(rec),
		PayloadHex:                   hex.EncodeToString(rec.PayloadBytes),
		PayloadLen:                   len(rec.PayloadBytes),
		CanTrustDecode:               rec.CanTrustDecode(),
		DecodeStatus:                 decRes.DecodeStatus,
		DecodeError:                  decRes.DecodeError,
		DecodedJSON:                  decRes.DecodedJSON,
		CatalogID:                    decRes.CatalogID,
		PayloadFormat:                decRes.PayloadFormat,
		PayloadType:                  decRes.PayloadType,
	}

	c.JSON(http.StatusOK, dto)
}

// GetObservationPromotedTopics 查询当前产品的「下次不降采样」观测主题列表 (GET /api/pubsub-observations/promoted-topics)
func GetObservationPromotedTopics(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	productID := GetProductID(c)
	topics := recorder.LoadProductPromotedTopics(c.Request.Context(), models.DB, productID)
	if topics == nil {
		topics = []string{}
	}
	c.JSON(http.StatusOK, gin.H{
		"product_id": productID,
		"topics":     topics,
	})
}

// UpdateObservationPromotedTopics 更新当前产品的「下次不降采样」观测主题列表 (PUT /api/pubsub-observations/promoted-topics)
// ADR-46 D1/D2：仅取消指定观测项的速率降采样且仅下次录制生效，不得扩大进程授权范围或赋予注入资格。
func UpdateObservationPromotedTopics(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	var req struct {
		Topics []string `json:"topics"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数解析失败: " + err.Error()})
		return
	}
	productID := GetProductID(c)
	before := recorder.LoadProductPromotedTopics(c.Request.Context(), models.DB, productID)
	saved, err := recorder.SaveProductPromotedTopics(c.Request.Context(), models.DB, productID, req.Topics)
	if err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
		return
	}
	recordAudit(
		c,
		"update_observation_promoted_topics",
		commonModels.AuditLevelP2,
		fmt.Sprintf("更新产品 ID:%d 观测「下次不降采样」主题配置 (%d 项)", productID, len(saved)),
		"pubsub_promoted_topics",
		uint64(productID),
		fmt.Sprintf("product_%d", productID),
		before,
		saved,
	)
	c.JSON(http.StatusOK, gin.H{
		"product_id": productID,
		"topics":     saved,
	})
}

// GetSessionEventCrossSideCorrelations 查询录制批次内 Pub/Sub 跨侧一对多候选关联 (GET /api/recording-sessions/:id/event-cross-side-correlations)
// 严格遵循 ADR-46 O-1 与 D4.4：仅返回元数据与候选分组（零载荷/Hex/解码 JSON），严禁强制合并原始记录。
func GetSessionEventCrossSideCorrelations(c *gin.Context) {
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
	confidence := strings.TrimSpace(c.Query("confidence"))
	report, err := callgraph.LoadSessionCrossSideCorrelations(
		models.DB.WithContext(c.Request.Context()),
		session.ProductID,
		session.ID,
		topic,
		confidence,
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "构建跨侧候选关联失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, report)
}
