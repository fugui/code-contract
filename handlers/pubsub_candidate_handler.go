package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/recorder"
	"code-contract/models"
	"github.com/gin-gonic/gin"
)

// PubsubCandidateDTO 观测聚合 ∪ 静态事件目录候选视图项 (ADR-46 D3)
type PubsubCandidateDTO struct {
	Key                   string   `json:"key"`
	Source                string   `json:"source"` // OBSERVATION | STATIC_CATALOG | BOTH
	Topic                 string   `json:"topic"`
	IsDynamic             bool     `json:"is_dynamic"`
	TopicPattern          string   `json:"topic_pattern,omitempty"`
	Side                  string   `json:"side,omitempty"` // PUB | DELIVER | "" (static-only)
	ArchProcessID         uint64   `json:"arch_process_id"`
	ArchProcessName       string   `json:"arch_process_name,omitempty"`
	SampleCount           int64    `json:"sample_count"`
	SessionCount          int64    `json:"session_count"`
	FirstSeenAt           string   `json:"first_seen_at,omitempty"`
	LastSeenAt            string   `json:"last_seen_at,omitempty"`
	MaxOrigLen            uint32   `json:"max_orig_len"`
	TruncatedCount        int64    `json:"truncated_count"`
	TruncatedRatio        float64  `json:"truncated_ratio"`
	TotalSuppressed       int64    `json:"total_suppressed"`
	SampledOnlyEstimate   bool     `json:"sampled_only_estimate"`
	LengthStatNote        string   `json:"length_stat_note"` // 显式标注「基于留样统计」(ADR-46 D2/D3)
	RateCategory          string   `json:"rate_category"`    // BOUND_CONTRACT | NORMAL_BUSINESS | HIGH_FREQ_NOISE
	PromotedForNextRecord bool     `json:"promoted_for_next_record"`
	CatalogID             *uint64  `json:"catalog_id,omitempty"`
	PayloadFormat         string   `json:"payload_format,omitempty"`
	PayloadType           string   `json:"payload_type,omitempty"`
	DecodeEnabled         bool     `json:"decode_enabled"`
	StatefulHint          bool     `json:"stateful_hint"`
	CorrelationFieldHint  string   `json:"correlation_field_hint,omitempty"`
	Description           string   `json:"description,omitempty"`
	BindingStatus         string   `json:"binding_status"` // ENABLED | DRAFT | DISABLED | NONE
	BindingID             *uint64  `json:"binding_id,omitempty"`
	InjectEnabled         bool     `json:"inject_enabled"`
	PublishersHint        []string `json:"publishers_hint,omitempty"`
	SubscribersHint       []string `json:"subscribers_hint,omitempty"`
}

func isDefaultNoiseObservationTopic(topic string) bool {
	t := strings.TrimSpace(topic)
	switch t {
	case "AllProcessInfo", "ProcessInfo", "SWP_EH_EVENT":
		return true
	}
	return strings.HasPrefix(t, "GV") || strings.HasPrefix(t, "TC") || strings.HasPrefix(t, "OCP")
}

// ListPubsubObservationCandidates 跨会话观测聚合候选 ∪ 静态目录视图 (GET /api/pubsub-observations/candidates)
// 严格遵守 ADR-46 O-1 & D3：
//   - 先按当前用户有权访问的会话集合过滤再聚合，防止从 topic 名、时间窗口与频次推知他人 PRIVATE 录制
//   - 最大载荷长度与截断比例显式标注「基于留样统计」
func ListPubsubObservationCandidates(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	ctx := c.Request.Context()
	productID := GetProductID(c)
	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	vid, verErr := requestVersion(c)
	if verErr != nil {
		versionError(c, verErr)
		return
	}
	ver, err := models.ResolveProductVersion(models.DB.WithContext(ctx), productID, vid, false)
	if err != nil {
		versionError(c, err)
		return
	}

	// Step 1: 先按当前用户权限过滤可见会话 ID 集合 (ADR-46 O-1)
	sessQ := models.DB.WithContext(ctx).Model(&models.RecordingSession{}).Where("product_id = ?", productID)
	if !isAdmin {
		sessQ = sessQ.Where("scope = ? OR owner_id = ?", models.ScopeShared, userID)
	}
	var requestedSessionID uint64
	if sRaw := strings.TrimSpace(c.Query("session_id")); sRaw != "" {
		parsed, pErr := strconv.ParseUint(sRaw, 10, 64)
		if pErr != nil || parsed == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 session_id"})
			return
		}
		requestedSessionID = parsed
		// 验证调用者确实有权访问该指定会话
		var sess models.RecordingSession
		if err := models.DB.WithContext(ctx).Where("id = ? AND product_id = ?", requestedSessionID, productID).First(&sess).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "录制批次不存在"})
			return
		}
		if sess.Scope == models.ScopePrivate && sess.OwnerID != userID && !isAdmin {
			c.JSON(http.StatusForbidden, gin.H{"error": "无权访问该私有录制批次的观测候选"})
			return
		}
		sessQ = sessQ.Where("id = ?", requestedSessionID)
	}

	var visibleSessionIDs []uint64
	if err := sessQ.Pluck("id", &visibleSessionIDs).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询可见录制批次失败: " + err.Error()})
		return
	}

	// 解析可选过滤条件
	var filterArchIDs []uint64
	if raw := strings.TrimSpace(c.Query("arch_process_ids")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if id, pErr := strconv.ParseUint(strings.TrimSpace(part), 10, 64); pErr == nil && id > 0 {
				filterArchIDs = append(filterArchIDs, id)
			}
		}
	}
	if raw := strings.TrimSpace(c.Query("arch_process_id")); raw != "" {
		if id, pErr := strconv.ParseUint(raw, 10, 64); pErr == nil && id > 0 {
			filterArchIDs = append(filterArchIDs, id)
		}
	}
	filterSide := strings.ToUpper(strings.TrimSpace(c.Query("side")))
	filterSearch := strings.ToLower(strings.TrimSpace(c.Query("search")))

	// 加载架构进程名称与编码字典
	archNames := make(map[uint64]string)
	archCodes := make(map[uint64]string)
	var archProcs []models.ArchProcess
	_ = models.DB.WithContext(ctx).Select("id", "name", "code").Where("product_id = ?", productID).Find(&archProcs).Error
	for _, ap := range archProcs {
		archCodes[ap.ID] = strings.TrimSpace(ap.Code)
		if strings.TrimSpace(ap.Name) != "" {
			archNames[ap.ID] = ap.Name
		} else {
			archNames[ap.ID] = ap.Code
		}
	}

	// 加载产品「下次全量」主题集合
	promotedSet := make(map[string]bool)
	for _, t := range recorder.LoadProductPromotedTopics(ctx, models.DB, productID) {
		promotedSet[t] = true
	}

	// 加载当前产品版本下全部绑定（含 DRAFT / ENABLED / DISABLED）用于状态标注
	var allBindings []models.ContractEventBinding
	_ = models.DB.WithContext(ctx).
		Where("product_id = ? AND version_id IN (0, ?)", productID, ver.ID).
		Order("version_id DESC, id ASC").
		Find(&allBindings).Error
	bindingByTopic := make(map[string]*models.ContractEventBinding)
	for i := range allBindings {
		b := &allBindings[i]
		prev := bindingByTopic[b.Topic]
		if prev == nil {
			bindingByTopic[b.Topic] = b
			continue
		}
		// 优先级：ENABLED > DRAFT > DISABLED
		rank := func(st string) int {
			switch st {
			case models.EventBindingStatusEnabled:
				return 3
			case models.EventBindingStatusDraft:
				return 2
			default:
				return 1
			}
		}
		if rank(b.EffectiveStatus()) > rank(prev.EffectiveStatus()) {
			bindingByTopic[b.Topic] = b
		}
	}

	// 加载当前产品版本的静态事件目录
	var catalogs []models.ContractEventCatalog
	_ = models.DB.WithContext(ctx).
		Where("product_id = ? AND version_id = ?", productID, ver.ID).
		Order("is_dynamic ASC, topic ASC, topic_pattern ASC").
		Find(&catalogs).Error
	catalogByExact := make(map[string]*models.ContractEventCatalog)
	for i := range catalogs {
		if !catalogs[i].IsDynamic {
			catalogByExact[catalogs[i].Topic] = &catalogs[i]
		}
	}

	// Step 2: 仅在 visibleSessionIDs 内执行观测聚合
	type obsAggRow struct {
		ArchProcessID   uint64    `gorm:"column:arch_process_id"`
		Topic           string    `gorm:"column:topic"`
		Side            string    `gorm:"column:side"`
		SampleCount     int64     `gorm:"column:sample_count"`
		SessionCount    int64     `gorm:"column:session_count"`
		FirstSeenAt     time.Time `gorm:"column:first_seen_at"`
		LastSeenAt      time.Time `gorm:"column:last_seen_at"`
		MaxOrigLen      uint32    `gorm:"column:max_orig_len"`
		TruncatedCount  int64     `gorm:"column:truncated_count"`
		TotalSuppressed int64     `gorm:"column:total_suppressed"`
		MaxSampleRate   uint32    `gorm:"column:max_sample_rate"`
	}
	var aggRows []obsAggRow
	if len(visibleSessionIDs) > 0 {
		obsQ := models.DB.WithContext(ctx).
			Model(&models.PubsubObservationRecord{}).
			Select(`arch_process_id, topic, side,
				COUNT(*) AS sample_count,
				COUNT(DISTINCT session_id) AS session_count,
				MIN(occurred_at) AS first_seen_at,
				MAX(occurred_at) AS last_seen_at,
				COALESCE(MAX(orig_len), 0) AS max_orig_len,
				SUM(CASE WHEN truncated THEN 1 ELSE 0 END) AS truncated_count,
				COALESCE(SUM(suppressed_count), 0) AS total_suppressed,
				COALESCE(MAX(sample_rate), 1) AS max_sample_rate`).
			Where("product_id = ? AND session_id IN ?", productID, visibleSessionIDs)
		if len(filterArchIDs) > 0 {
			obsQ = obsQ.Where("arch_process_id IN ?", filterArchIDs)
		}
		if filterSide != "" {
			obsQ = obsQ.Where("side = ?", filterSide)
		}
		if err := obsQ.Group("arch_process_id, topic, side").Scan(&aggRows).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "聚合观测候选失败: " + err.Error()})
			return
		}
	}

	candidates := make([]PubsubCandidateDTO, 0, len(aggRows)+len(catalogs))
	observedExactTopics := make(map[string]bool)

	enrichCatalog := func(dst *PubsubCandidateDTO, cat *models.ContractEventCatalog) {
		if cat == nil {
			return
		}
		cid := cat.ID
		dst.CatalogID = &cid
		dst.PayloadFormat = cat.PayloadFormat
		dst.PayloadType = cat.PayloadType
		dst.DecodeEnabled = cat.DecodeEnabled
		dst.StatefulHint = cat.StatefulHint
		dst.CorrelationFieldHint = cat.CorrelationFieldHint
		dst.Description = cat.Description
		_ = json.Unmarshal(cat.PublishersHint, &dst.PublishersHint)
		_ = json.Unmarshal(cat.SubscribersHint, &dst.SubscribersHint)
	}

	enrichBinding := func(dst *PubsubCandidateDTO, topic string) {
		dst.BindingStatus = "NONE"
		if b, ok := bindingByTopic[topic]; ok && b != nil {
			dst.BindingStatus = b.EffectiveStatus()
			bid := b.ID
			dst.BindingID = &bid
			dst.InjectEnabled = b.InjectEnabled
		}
	}

	for _, row := range aggRows {
		if filterSearch != "" && !strings.Contains(strings.ToLower(row.Topic), filterSearch) &&
			!strings.Contains(strings.ToLower(archNames[row.ArchProcessID]), filterSearch) {
			continue
		}
		observedExactTopics[row.Topic] = true
		truncRatio := 0.0
		if row.SampleCount > 0 {
			truncRatio = float64(row.TruncatedCount) / float64(row.SampleCount)
		}
		item := PubsubCandidateDTO{
			Key:                   fmt.Sprintf("obs:%d:%s:%s", row.ArchProcessID, row.Topic, row.Side),
			Source:                "OBSERVATION",
			Topic:                 row.Topic,
			Side:                  row.Side,
			ArchProcessID:         row.ArchProcessID,
			ArchProcessName:       archNames[row.ArchProcessID],
			SampleCount:           row.SampleCount,
			SessionCount:          row.SessionCount,
			FirstSeenAt:           row.FirstSeenAt.UTC().Format(time.RFC3339),
			LastSeenAt:            row.LastSeenAt.UTC().Format(time.RFC3339),
			MaxOrigLen:            row.MaxOrigLen,
			TruncatedCount:        row.TruncatedCount,
			TruncatedRatio:        truncRatio,
			TotalSuppressed:       row.TotalSuppressed,
			SampledOnlyEstimate:   row.TotalSuppressed > 0 || row.MaxSampleRate > 1,
			LengthStatNote:        "基于留样统计",
			PromotedForNextRecord: promotedSet[row.Topic],
		}
		if cat, ok := catalogByExact[row.Topic]; ok {
			item.Source = "BOTH"
			enrichCatalog(&item, cat)
		}
		enrichBinding(&item, row.Topic)
		switch {
		case item.BindingStatus == models.EventBindingStatusEnabled:
			item.RateCategory = "BOUND_CONTRACT"
		case isDefaultNoiseObservationTopic(row.Topic) || row.TotalSuppressed > 0:
			item.RateCategory = "HIGH_FREQ_NOISE"
		default:
			item.RateCategory = "NORMAL_BUSINESS"
		}
		candidates = append(candidates, item)
	}

	// Step 3: 并入静态事件目录（按 arch_process_ids / side 线索过滤匹配后并入观测 ∪ 静态清单）
	includeStatic := true
	if raw := strings.TrimSpace(c.Query("include_static")); raw != "" {
		includeStatic, _ = strconv.ParseBool(raw)
	}
	filterArchTokenSet := make(map[string]bool)
	for _, id := range filterArchIDs {
		if n := strings.ToLower(strings.TrimSpace(archNames[id])); n != "" {
			filterArchTokenSet[n] = true
		}
		if code := strings.ToLower(strings.TrimSpace(archCodes[id])); code != "" {
			filterArchTokenSet[code] = true
		}
	}
	hintsMatchFilter := func(cat *models.ContractEventCatalog) bool {
		if len(filterArchIDs) == 0 && filterSide == "" {
			return true
		}
		var pubs, subs []string
		_ = json.Unmarshal(cat.PublishersHint, &pubs)
		_ = json.Unmarshal(cat.SubscribersHint, &subs)
		var pool []string
		switch filterSide {
		case models.EventSidePub:
			pool = pubs
		case models.EventSideDeliver:
			pool = subs
		default:
			pool = append(pubs, subs...)
		}
		if len(filterArchIDs) == 0 {
			return len(pool) > 0
		}
		for _, h := range pool {
			if filterArchTokenSet[strings.ToLower(strings.TrimSpace(h))] {
				return true
			}
		}
		return false
	}
	if includeStatic && requestedSessionID == 0 {
		for i := range catalogs {
			cat := &catalogs[i]
			if !cat.IsDynamic && observedExactTopics[cat.Topic] {
				continue
			}
			if !hintsMatchFilter(cat) {
				continue
			}
			displayName := cat.Topic
			if cat.IsDynamic {
				displayName = cat.TopicPattern
			}
			if filterSearch != "" &&
				!strings.Contains(strings.ToLower(displayName), filterSearch) &&
				!strings.Contains(strings.ToLower(cat.PayloadType), filterSearch) &&
				!strings.Contains(strings.ToLower(cat.Description), filterSearch) {
				continue
			}
			item := PubsubCandidateDTO{
				Key:                   fmt.Sprintf("cat:%d", cat.ID),
				Source:                "STATIC_CATALOG",
				Topic:                 cat.Topic,
				IsDynamic:             cat.IsDynamic,
				TopicPattern:          cat.TopicPattern,
				LengthStatNote:        "基于留样统计",
				PromotedForNextRecord: !cat.IsDynamic && promotedSet[cat.Topic],
			}
			enrichCatalog(&item, cat)
			if !cat.IsDynamic {
				enrichBinding(&item, cat.Topic)
			} else {
				item.BindingStatus = "NONE"
			}
			switch {
			case item.BindingStatus == models.EventBindingStatusEnabled:
				item.RateCategory = "BOUND_CONTRACT"
			case !cat.IsDynamic && isDefaultNoiseObservationTopic(cat.Topic):
				item.RateCategory = "HIGH_FREQ_NOISE"
			default:
				item.RateCategory = "NORMAL_BUSINESS"
			}
			candidates = append(candidates, item)
		}
	}

	// 排序：已绑定/正常业务优先，高频疑似心跳靠后，同类按留样数降序
	catOrder := func(rc string) int {
		switch rc {
		case "NORMAL_BUSINESS":
			return 0
		case "BOUND_CONTRACT":
			return 1
		default:
			return 2
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].RateCategory != candidates[j].RateCategory {
			return catOrder(candidates[i].RateCategory) < catOrder(candidates[j].RateCategory)
		}
		if candidates[i].SampleCount != candidates[j].SampleCount {
			return candidates[i].SampleCount > candidates[j].SampleCount
		}
		return candidates[i].Topic+candidates[i].TopicPattern < candidates[j].Topic+candidates[j].TopicPattern
	})

	c.JSON(http.StatusOK, gin.H{
		"items":                 candidates,
		"total":                 len(candidates),
		"version_id":            ver.ID,
		"visible_session_count": len(visibleSessionIDs),
		"length_stat_note":      "最大载荷长度与截断比例均基于留样统计",
	})
}

// CreateDraftBindingsFromCandidates 从观测候选项批量生成 DRAFT 绑定草稿 (POST /api/pubsub-observations/candidates/draft-bindings)
// 严格遵守 ADR-46 D3 / D4.3 / D7：
//   - 仅生成 status=DRAFT, enabled=false, inject_enabled=false 草稿（不参与 EffectiveEventBindings 且不遮蔽全局有效项）
//   - DELIVER 候选仅填充 subscriber_process_id，严禁将订阅者填作 publisher_process_id
func CreateDraftBindingsFromCandidates(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	var req struct {
		VersionID uint `json:"version_id"`
		Items     []struct {
			Topic         string  `json:"topic" binding:"required"`
			Side          string  `json:"side"`
			ArchProcessID uint64  `json:"arch_process_id"`
			CatalogID     *uint64 `json:"catalog_id"`
			Description   string  `json:"description"`
		} `json:"items" binding:"required,min=1"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数解析失败: " + err.Error()})
		return
	}

	ctx := c.Request.Context()
	productID := GetProductID(c)
	vid, verErr := requestVersion(c)
	if verErr != nil {
		versionError(c, verErr)
		return
	}
	if vid == 0 {
		vid = req.VersionID
	}
	if vid != 0 {
		if _, err := models.ResolveProductVersion(models.DB.WithContext(ctx), productID, vid, true); err != nil {
			versionError(c, err)
			return
		}
	}

	uc := commonAuth.GetUserContext(c)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	created := make([]models.ContractEventBinding, 0, len(req.Items))
	skipped := make([]gin.H, 0)

	for _, it := range req.Items {
		topic := strings.TrimSpace(it.Topic)
		if topic == "" || len(topic) > models.MaxPubsubTopicLen || strings.ContainsRune(topic, 0) {
			skipped = append(skipped, gin.H{"topic": topic, "reason": "topic 长度非法或包含 NUL"})
			continue
		}

		// 查找目录线索（优先使用请求 catalog_id，否则按 topic 匹配精确目录）
		var cat *models.ContractEventCatalog
		if it.CatalogID != nil && *it.CatalogID > 0 {
			var found models.ContractEventCatalog
			if err := models.DB.WithContext(ctx).Where("id = ? AND product_id = ?", *it.CatalogID, productID).First(&found).Error; err == nil && !found.IsDynamic {
				cat = &found
			}
		} else {
			var found models.ContractEventCatalog
			q := models.DB.WithContext(ctx).Where("product_id = ? AND is_dynamic = false AND topic = ?", productID, topic)
			if vid > 0 {
				q = q.Where("version_id = ?", vid)
			}
			if err := q.Order("version_id DESC, id ASC").First(&found).Error; err == nil {
				cat = &found
			}
		}

		side := strings.ToUpper(strings.TrimSpace(it.Side))
		var pubProcID, subProcID *uint64
		if it.ArchProcessID > 0 {
			pid := it.ArchProcessID
			switch side {
			case models.EventSideDeliver:
				// ADR-46 D4.3: DELIVER 绝不可将订阅者填作发布者！
				subProcID = &pid
			case models.EventSidePub:
				pubProcID = &pid
			}
		}

		// 检查同范围是否已有草稿或有效绑定避免重复创建
		var existingCnt int64
		var pubVal, subVal uint64
		if pubProcID != nil {
			pubVal = *pubProcID
		}
		if subProcID != nil {
			subVal = *subProcID
		}
		_ = models.DB.WithContext(ctx).
			Model(&models.ContractEventBinding{}).
			Where("product_id = ? AND version_id = ? AND topic = ? AND COALESCE(publisher_process_id, 0) = ? AND COALESCE(subscriber_process_id, 0) = ?",
				productID, vid, topic, pubVal, subVal).
			Count(&existingCnt).Error
		if existingCnt > 0 {
			skipped = append(skipped, gin.H{"topic": topic, "reason": "相同生效范围与 Topic 已存在绑定或草稿"})
			continue
		}

		payloadSchema := models.EventPayloadFormatRawBytes
		stateful := false
		corrField := ""
		var corrOffset *int
		var catalogID *uint64
		desc := strings.TrimSpace(it.Description)
		if cat != nil {
			cid := cat.ID
			catalogID = &cid
			if cat.PayloadType != "" {
				payloadSchema = cat.PayloadType
				if len(payloadSchema) > 128 {
					if dot := strings.LastIndex(payloadSchema, "."); dot >= 0 && len(payloadSchema)-dot-1 <= 128 {
						payloadSchema = payloadSchema[dot+1:]
					} else {
						payloadSchema = payloadSchema[:128]
					}
				}
			} else if cat.PayloadFormat != "" {
				payloadSchema = cat.PayloadFormat
			}
			stateful = cat.StatefulHint
			corrField = cat.CorrelationFieldHint
			if cat.PayloadFormat == models.EventPayloadFormatCStruct {
				var layout []models.StructField
				if json.Unmarshal(cat.StructLayout, &layout) == nil {
					for _, f := range layout {
						if f.IsCorrelation || (corrField != "" && f.Name == corrField) {
							corrOffset = models.IntPtr(f.Offset)
							if corrField == "" {
								corrField = f.Name
							}
							break
						}
					}
				}
			}
			if desc == "" {
				desc = cat.Description
			}
		}
		if desc == "" {
			desc = "由观测候选生成的待审核绑定草稿 (DRAFT)"
		}

		now := time.Now()
		draft := models.ContractEventBinding{
			ProductID:           productID,
			VersionID:           vid,
			Topic:               topic,
			CorrelationField:    corrField,
			CorrelationOffset:   corrOffset,
			PayloadSchema:       payloadSchema,
			PublisherProcessID:  pubProcID,
			SubscriberProcessID: subProcID,
			Status:              models.EventBindingStatusDraft,
			Stateful:            stateful,
			Enabled:             false,
			InjectEnabled:       false,
			CatalogID:           catalogID,
			Description:         desc,
			CreatedBy:           userID,
			UpdatedBy:           userID,
			CreatedAt:           now,
			UpdatedAt:           now,
		}
		if err := models.DB.WithContext(ctx).Create(&draft).Error; err != nil {
			skipped = append(skipped, gin.H{"topic": topic, "reason": err.Error()})
			continue
		}
		created = append(created, draft)
	}

	if len(created) > 0 {
		recordAudit(
			c,
			"create_draft_bindings_from_candidates",
			commonModels.AuditLevelP2,
			fmt.Sprintf("从观测候选批量生成 %d 条事件绑定草稿 (DRAFT)", len(created)),
			"event_binding_draft_batch",
			uint64(productID),
			fmt.Sprintf("product_%d", productID),
			nil,
			created,
		)
	}

	c.JSON(http.StatusCreated, gin.H{
		"created": created,
		"skipped": skipped,
	})
}
