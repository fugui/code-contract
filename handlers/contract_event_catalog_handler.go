package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func init() {
	// 注入 M46-B 版本化 PROTOBUF + 声明式 C_STRUCT 观测解码器 (ADR-46 D7.2)
	observationPayloadDecoderHook = decodeObservationWithCatalogAndSnapshot
}

// EventCatalogManifestItemDTO 对应 ADR-46 附录 B.1 EventCatalogItem
type EventCatalogManifestItemDTO struct {
	Topic            string               `json:"topic,omitempty"`
	IsDynamic        bool                 `json:"is_dynamic,omitempty"`
	TopicPattern     string               `json:"topic_pattern,omitempty"`
	PayloadFormat    string               `json:"payload_format"`
	PayloadType      string               `json:"payload_type,omitempty"`
	ProtoFile        string               `json:"proto_file,omitempty"`
	StructSize       int                  `json:"struct_size,omitempty"`
	StructLayout     []models.StructField `json:"struct_layout,omitempty"`
	Publishers       []string             `json:"publishers,omitempty"`
	Subscribers      []string             `json:"subscribers,omitempty"`
	Stateful         bool                 `json:"stateful,omitempty"`
	CorrelationField string               `json:"correlation_field,omitempty"`
	Description      string               `json:"description,omitempty"`
	SourceRefs       []string             `json:"source_refs,omitempty"`
}

// EventCatalogManifestDTO 对应 ADR-46 附录 B.1 EventCatalogManifest v1.0
type EventCatalogManifestDTO struct {
	SchemaVersion         string                        `json:"schema_version"`
	ProductCode           string                        `json:"product_code,omitempty"`
	GeneratedAt           string                        `json:"generated_at,omitempty"`
	ManifestSHA256        string                        `json:"manifest_sha256,omitempty"`
	DescriptorFingerprint string                        `json:"descriptor_fingerprint,omitempty"`
	SourceRepos           []string                      `json:"source_repos,omitempty"`
	Events                []EventCatalogManifestItemDTO `json:"events"`
}

// EventCatalogImportItemReport 单条事件目录预演/导入诊断明细
type EventCatalogImportItemReport struct {
	Index         int                             `json:"index"`
	Topic         string                          `json:"topic,omitempty"`
	IsDynamic     bool                            `json:"is_dynamic"`
	TopicPattern  string                          `json:"topic_pattern,omitempty"`
	PayloadFormat string                          `json:"payload_format"`
	PayloadType   string                          `json:"payload_type,omitempty"`
	ProtoFile     string                          `json:"proto_file,omitempty"`
	Valid         bool                            `json:"valid"`
	Authorized    bool                            `json:"authorized"`
	MatchStatus   string                          `json:"match_status,omitempty"` // MATCHED | AMBIGUOUS | NOT_FOUND | N/A
	Candidates    []decoder.EventMessageCandidate `json:"candidates,omitempty"`
	Action        string                          `json:"action"` // CREATE | UPDATE | UNCHANGED | SKIPPED | ERROR | FORBIDDEN
	CatalogID     *uint64                         `json:"catalog_id,omitempty"`
	CatalogSHA256 string                          `json:"catalog_sha256,omitempty"`
	Errors        []string                        `json:"errors,omitempty"`
	Warnings      []string                        `json:"warnings,omitempty"`
}

// EventCatalogImportSummary 批量导入汇总
type EventCatalogImportSummary struct {
	Total     int `json:"total"`
	Matched   int `json:"matched"`
	Ambiguous int `json:"ambiguous"`
	NotFound  int `json:"not_found"`
	Valid     int `json:"valid"`
	Invalid   int `json:"invalid"`
	Forbidden int `json:"forbidden"`
	Created   int `json:"created"`
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
	Skipped   int `json:"skipped"`
}

// decodeObservationWithCatalogAndSnapshot 基于会话快照 ForVersion 与事件目录解码观测载荷 (ADR-46 D7.2)
func decodeObservationWithCatalogAndSnapshot(
	ctx context.Context,
	db *gorm.DB,
	session *models.RecordingSession,
	rec *models.PubsubObservationRecord,
) observationDecodeResult {
	if rec == nil || !rec.CanTrustDecode() {
		return defaultDecodeObservationPayload(rec)
	}
	if db == nil || session == nil {
		return observationDecodeResult{DecodeStatus: "DECODE_ERROR", DecodeError: "解码上下文未就绪"}
	}

	// 1. 解析会话中该 Agent 锁定的版本快照；绝不静默改用当前默认版本 (ADR-46 D7.2)
	snap, err := session.AgentContract(rec.AgentID)
	if err != nil || snap.VersionID == 0 || strings.TrimSpace(snap.Fingerprint) == "" {
		// 兼容仅有 version_id 且目录为 C_STRUCT / RAW_BYTES 的场景，但 PROTOBUF 必须要求完整快照
		snap.VersionID = rec.VersionID
	}

	// 2. 查找匹配该产品版本的精确事件目录项
	var cat models.ContractEventCatalog
	foundCat := false
	if snap.VersionID > 0 {
		if err := db.WithContext(ctx).
			Where("product_id = ? AND version_id = ? AND is_dynamic = false AND topic = ?", rec.ProductID, snap.VersionID, rec.Topic).
			First(&cat).Error; err == nil {
			foundCat = true
		}
	}
	if !foundCat {
		if err := db.WithContext(ctx).
			Where("product_id = ? AND version_id = 0 AND is_dynamic = false AND topic = ?", rec.ProductID, rec.Topic).
			First(&cat).Error; err == nil {
			foundCat = true
		}
	}
	if !foundCat {
		return observationDecodeResult{
			DecodeStatus:  "NO_CATALOG",
			PayloadFormat: models.EventPayloadFormatRawBytes,
		}
	}

	catID := cat.ID
	if !cat.DecodeEnabled || cat.PayloadFormat == models.EventPayloadFormatRawBytes {
		return observationDecodeResult{
			DecodeStatus:  "RAW_BYTES",
			CatalogID:     &catID,
			PayloadFormat: cat.PayloadFormat,
			PayloadType:   cat.PayloadType,
		}
	}

	// 3. 声明式 C_STRUCT 运行期越界校验与解码
	if cat.PayloadFormat == models.EventPayloadFormatCStruct {
		var layout []models.StructField
		if err := json.Unmarshal(cat.StructLayout, &layout); err != nil {
			return observationDecodeResult{
				DecodeStatus:  "DECODE_ERROR",
				DecodeError:   "解析目录 struct_layout 失败: " + err.Error(),
				CatalogID:     &catID,
				PayloadFormat: cat.PayloadFormat,
				PayloadType:   cat.PayloadType,
			}
		}
		_, jsonBytes, err := decoder.DecodeCStructPayload(cat.StructSize, layout, rec.PayloadBytes)
		if err != nil {
			return observationDecodeResult{
				DecodeStatus:  "DECODE_ERROR",
				DecodeError:   err.Error(),
				CatalogID:     &catID,
				PayloadFormat: cat.PayloadFormat,
				PayloadType:   cat.PayloadType,
			}
		}
		return observationDecodeResult{
			DecodeStatus:  "OK",
			DecodedJSON:   jsonBytes,
			CatalogID:     &catID,
			PayloadFormat: cat.PayloadFormat,
			PayloadType:   cat.PayloadType,
		}
	}

	// 4. PROTOBUF 版本化快照恢复（必须校验 ContractSnapshot.VersionID + Fingerprint 一致，否则报错回退 Hex）
	exactSnap, snapErr := session.AgentContract(rec.AgentID)
	if snapErr != nil || exactSnap.VersionID == 0 || strings.TrimSpace(exactSnap.Fingerprint) == "" {
		return observationDecodeResult{
			DecodeStatus:  "SNAPSHOT_ERROR",
			DecodeError:   "录制会话缺少该 Agent 的版本描述集快照，已回退 Hex（禁止静默改用当前默认版本）",
			CatalogID:     &catID,
			PayloadFormat: cat.PayloadFormat,
			PayloadType:   cat.PayloadType,
		}
	}

	reg, loadErr := decoder.LoadVersion(db, rec.ProductID, exactSnap.VersionID)
	if loadErr != nil || reg == nil {
		return observationDecodeResult{
			DecodeStatus:  "SNAPSHOT_ERROR",
			DecodeError:   fmt.Sprintf("无法恢复录制会话版本 ID:%d 的 Protobuf 描述集快照，已回退 Hex: %v", exactSnap.VersionID, loadErr),
			CatalogID:     &catID,
			PayloadFormat: cat.PayloadFormat,
			PayloadType:   cat.PayloadType,
		}
	}
	if actualSnap := reg.Snapshot(rec.ProductID); actualSnap != exactSnap {
		return observationDecodeResult{
			DecodeStatus: "SNAPSHOT_ERROR",
			DecodeError: fmt.Sprintf(
				"录制会话版本 ID:%d 的描述集快照指纹已变更 (会话=%s, 当前=%s)，已回退 Hex（禁止静默使用当前默认版本）",
				exactSnap.VersionID, exactSnap.Fingerprint, actualSnap.Fingerprint,
			),
			CatalogID:     &catID,
			PayloadFormat: cat.PayloadFormat,
			PayloadType:   cat.PayloadType,
		}
	}

	decRes := reg.DecodeEventPayload(rec.ProductID, cat.PayloadType, cat.ProtoFile, rec.PayloadBytes)
	if decRes.Status != "OK" {
		return observationDecodeResult{
			DecodeStatus:  "DECODE_ERROR",
			DecodeError:   decRes.Error,
			CatalogID:     &catID,
			PayloadFormat: cat.PayloadFormat,
			PayloadType:   cat.PayloadType,
		}
	}
	return observationDecodeResult{
		DecodeStatus:  "OK",
		DecodedJSON:   decRes.JSONBytes,
		CatalogID:     &catID,
		PayloadFormat: cat.PayloadFormat,
		PayloadType:   cat.PayloadType,
	}
}

// resolveCatalogStakeholderAuth 逐条校验当前用户是否有权写入/更新某事件目录项 (ADR-46 D7.3)：
// 仅 contract_admin 或目标 topic 关联模块/子系统负责人可操作；覆盖既有目录项时也须具备既有归属权限，防止跨模块静默覆盖。
func resolveCatalogStakeholderAuth(
	ctx context.Context,
	db *gorm.DB,
	uc *commonAuth.UserContext,
	productID uint,
	topic string,
	publishers []string,
	subscribers []string,
	existing *models.ContractEventCatalog,
) bool {
	if isCurrentUserAdmin(uc) {
		return true
	}
	if uc == nil || uc.UserID == 0 || db == nil {
		return false
	}

	checkHints := func(topicName string, hints []string) (hasTarget bool, authorized bool) {
		procIDs := make(map[uint64]bool)

		// 1. 通过既有绑定关联的发布/订阅架构进程定位模块
		if topicName != "" {
			var bindings []models.ContractEventBinding
			_ = db.WithContext(ctx).
				Where("product_id = ? AND topic = ?", productID, topicName).
				Find(&bindings).Error
			for _, b := range bindings {
				if b.PublisherProcessID != nil && *b.PublisherProcessID > 0 {
					procIDs[*b.PublisherProcessID] = true
				}
				if b.SubscriberProcessID != nil && *b.SubscriberProcessID > 0 {
					procIDs[*b.SubscriberProcessID] = true
				}
			}
		}

		// 2. 通过 publishers / subscribers 线索匹配架构进程 (code/name) 或逻辑模块 (identifier/name)
		cleanHints := make([]string, 0, len(hints))
		for _, h := range hints {
			t := strings.TrimSpace(h)
			if t != "" {
				cleanHints = append(cleanHints, t)
			}
		}
		if len(cleanHints) > 0 {
			var procs []models.ArchProcess
			_ = db.WithContext(ctx).
				Where("product_id = ? AND (LOWER(code) IN ? OR LOWER(name) IN ?)",
					productID, lowerSlice(cleanHints), lowerSlice(cleanHints)).
				Find(&procs).Error
			for _, p := range procs {
				procIDs[p.ID] = true
			}

			var elems []models.PlatformArchElement
			_ = db.WithContext(ctx).
				Where("type IN ('module','subsystem','group') AND (LOWER(identifier) IN ? OR LOWER(name_cn) IN ? OR LOWER(name_en) IN ?)",
					lowerSlice(cleanHints), lowerSlice(cleanHints), lowerSlice(cleanHints)).
				Find(&elems).Error
			for _, el := range elems {
				if pid, err := models.ResolveElementProductID(db.WithContext(ctx), el.ID); err != nil || pid != productID {
					continue
				}
				hasTarget = true
				if topology.IsUserElementStakeholder(db.WithContext(ctx), el.ID, uc.UserID, true) {
					authorized = true
				}
			}
		}

		for pid := range procIDs {
			hasTarget = true
			if canManageGoldenSuiteActiveItems(ctx, db, pid, uc) {
				authorized = true
			}
		}
		return hasTarget, authorized
	}

	// 若覆盖既有目录项，先核验调用者对既有条目的模块归属权限（防跨模块静默覆盖）
	if existing != nil {
		var oldPubs, oldSubs []string
		_ = json.Unmarshal(existing.PublishersHint, &oldPubs)
		_ = json.Unmarshal(existing.SubscribersHint, &oldSubs)
		hasOld, authOld := checkHints(existing.Topic, append(oldPubs, oldSubs...))
		if !hasOld || !authOld {
			return false
		}
	}

	hasNew, authNew := checkHints(topic, append(append([]string(nil), publishers...), subscribers...))
	return hasNew && authNew
}

func lowerSlice(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, strings.ToLower(strings.TrimSpace(s)))
	}
	return out
}

// EventCatalogListItemDTO 事件目录列表条目（附带当前版本关联绑定的聚合状态）
type EventCatalogListItemDTO struct {
	models.ContractEventCatalog
	BindingCount       int    `json:"binding_count"`
	BindingStatus      string `json:"binding_status"`
	InjectEnabled      bool   `json:"inject_enabled"`
	HasDefinitionDrift bool   `json:"has_definition_drift"`
}

// EventCatalogSummaryDTO 当前产品版本的全量事件目录分类汇总
type EventCatalogSummaryDTO struct {
	Total      int `json:"total"`
	Protobuf   int `json:"protobuf"`
	CStruct    int `json:"c_struct"`
	RawBytes   int `json:"raw_bytes"`
	Dynamic    int `json:"dynamic"`
	Stateful   int `json:"stateful"`
	Bound      int `json:"bound"`
	DraftBound int `json:"draft_bound"`
}

type topicBindingAgg struct {
	count         int
	status        string
	injectEnabled bool
	enabledSHAs   []string
}

func bindingStatusPriority(status string) int {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case models.EventBindingStatusEnabled:
		return 3
	case models.EventBindingStatusDraft:
		return 2
	case models.EventBindingStatusDisabled:
		return 1
	default:
		return 0
	}
}

func effectiveBindingStatus(b models.ContractEventBinding) string {
	st := strings.ToUpper(strings.TrimSpace(b.Status))
	if st == models.EventBindingStatusEnabled || st == models.EventBindingStatusDraft || st == models.EventBindingStatusDisabled {
		return st
	}
	if b.Enabled {
		return models.EventBindingStatusEnabled
	}
	return models.EventBindingStatusDisabled
}

func matchesEventCatalogSearch(cat models.ContractEventCatalog, lowerSearch string) bool {
	if lowerSearch == "" {
		return true
	}
	return strings.Contains(strings.ToLower(cat.Topic), lowerSearch) ||
		strings.Contains(strings.ToLower(cat.TopicPattern), lowerSearch) ||
		strings.Contains(strings.ToLower(cat.PayloadType), lowerSearch) ||
		strings.Contains(strings.ToLower(cat.Description), lowerSearch) ||
		strings.Contains(strings.ToLower(string(cat.PublishersHint)), lowerSearch) ||
		strings.Contains(strings.ToLower(string(cat.SubscribersHint)), lowerSearch)
}

func matchesEventCatalogBindingStatus(item EventCatalogListItemDTO, filter string) bool {
	switch strings.ToUpper(strings.TrimSpace(filter)) {
	case "":
		return true
	case "BOUND":
		return item.BindingCount > 0
	case "UNBOUND":
		return item.BindingCount == 0
	case "INJECT_ENABLED":
		return item.InjectEnabled
	case models.EventBindingStatusEnabled, models.EventBindingStatusDraft, models.EventBindingStatusDisabled:
		return item.BindingStatus == strings.ToUpper(strings.TrimSpace(filter))
	default:
		return false
	}
}

// ListContractEventCatalogs 查询当前产品版本的事件目录列表 (GET /api/contract-event-catalog)
func ListContractEventCatalogs(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	productID := GetProductID(c)
	vid, err := requestVersion(c)
	if err != nil {
		versionError(c, err)
		return
	}
	ver, err := models.ResolveProductVersion(models.DB.WithContext(c.Request.Context()), productID, vid, false)
	if err != nil {
		versionError(c, err)
		return
	}

	var allCatalogs []models.ContractEventCatalog
	if err := models.DB.WithContext(c.Request.Context()).
		Model(&models.ContractEventCatalog{}).
		Where("product_id = ? AND version_id = ?", productID, ver.ID).
		Order("is_dynamic ASC, topic ASC, topic_pattern ASC, id ASC").
		Find(&allCatalogs).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询事件目录失败: " + err.Error()})
		return
	}

	// 聚合当前产品版本（含全局 version_id = 0）下按 topic 归属的绑定状态
	var bindings []models.ContractEventBinding
	if err := models.DB.WithContext(c.Request.Context()).
		Where("product_id = ? AND version_id IN ?", productID, []uint{0, ver.ID}).
		Find(&bindings).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询关联事件绑定失败: " + err.Error()})
		return
	}

	aggByTopic := make(map[string]*topicBindingAgg, len(bindings))
	for _, b := range bindings {
		topic := strings.TrimSpace(b.Topic)
		if topic == "" {
			continue
		}
		agg, ok := aggByTopic[topic]
		if !ok {
			agg = &topicBindingAgg{}
			aggByTopic[topic] = agg
		}
		agg.count++
		st := effectiveBindingStatus(b)
		if bindingStatusPriority(st) > bindingStatusPriority(agg.status) {
			agg.status = st
		}
		if st == models.EventBindingStatusEnabled {
			if b.InjectEnabled {
				agg.injectEnabled = true
			}
			if sha := strings.TrimSpace(b.LockedCatalogSHA256); sha != "" {
				agg.enabledSHAs = append(agg.enabledSHAs, sha)
			}
		}
	}

	// 解析可选过滤条件
	topicFilter := strings.TrimSpace(c.Query("topic"))
	lowerSearch := strings.ToLower(strings.TrimSpace(c.Query("search")))
	fmtFilter := strings.ToUpper(strings.TrimSpace(c.Query("payload_format")))
	bindingFilter := strings.ToUpper(strings.TrimSpace(c.Query("binding_status")))
	var hasDynFilter, dynFilterVal bool
	if dynRaw := strings.TrimSpace(c.Query("is_dynamic")); dynRaw != "" {
		if val, pErr := strconv.ParseBool(dynRaw); pErr == nil {
			hasDynFilter, dynFilterVal = true, val
		}
	}
	var hasDecFilter, decFilterVal bool
	if decRaw := strings.TrimSpace(c.Query("decode_enabled")); decRaw != "" {
		if val, pErr := strconv.ParseBool(decRaw); pErr == nil {
			hasDecFilter, decFilterVal = true, val
		}
	}
	var hasStatefulFilter, statefulFilterVal bool
	if sfRaw := strings.TrimSpace(c.Query("stateful_hint")); sfRaw != "" {
		if val, pErr := strconv.ParseBool(sfRaw); pErr == nil {
			hasStatefulFilter, statefulFilterVal = true, val
		}
	}

	// 全量分类汇总（不受筛选条件影响）与过滤列表同时构建
	summary := EventCatalogSummaryDTO{}
	filtered := make([]EventCatalogListItemDTO, 0, len(allCatalogs))
	for _, cat := range allCatalogs {
		dto := EventCatalogListItemDTO{
			ContractEventCatalog: cat,
		}
		if !cat.IsDynamic {
			if agg, ok := aggByTopic[strings.TrimSpace(cat.Topic)]; ok {
				dto.BindingCount = agg.count
				dto.BindingStatus = agg.status
				dto.InjectEnabled = agg.injectEnabled
				for _, sha := range agg.enabledSHAs {
					if sha != cat.CatalogSHA256 {
						dto.HasDefinitionDrift = true
						break
					}
				}
			}
		}

		summary.Total++
		switch strings.ToUpper(strings.TrimSpace(cat.PayloadFormat)) {
		case models.EventPayloadFormatProtobuf:
			summary.Protobuf++
		case models.EventPayloadFormatCStruct:
			summary.CStruct++
		default:
			summary.RawBytes++
		}
		if cat.IsDynamic {
			summary.Dynamic++
		}
		if cat.StatefulHint {
			summary.Stateful++
		}
		if dto.BindingCount > 0 {
			summary.Bound++
			if dto.BindingStatus == models.EventBindingStatusDraft {
				summary.DraftBound++
			}
		}

		if topicFilter != "" && cat.Topic != topicFilter {
			continue
		}
		if fmtFilter != "" && strings.ToUpper(strings.TrimSpace(cat.PayloadFormat)) != fmtFilter {
			continue
		}
		if hasDynFilter && cat.IsDynamic != dynFilterVal {
			continue
		}
		if hasDecFilter && cat.DecodeEnabled != decFilterVal {
			continue
		}
		if hasStatefulFilter && cat.StatefulHint != statefulFilterVal {
			continue
		}
		if !matchesEventCatalogSearch(cat, lowerSearch) {
			continue
		}
		if !matchesEventCatalogBindingStatus(dto, bindingFilter) {
			continue
		}
		filtered = append(filtered, dto)
	}

	total := len(filtered)
	pageRaw := strings.TrimSpace(c.Query("page"))
	pageSizeRaw := strings.TrimSpace(c.Query("page_size"))
	var reqPage, reqPageSize int
	if pageRaw != "" {
		if v, pErr := strconv.Atoi(pageRaw); pErr == nil && v > 0 {
			reqPage = v
		}
	}
	if pageSizeRaw != "" {
		if v, pErr := strconv.Atoi(pageSizeRaw); pErr == nil && v > 0 {
			reqPageSize = v
		}
	}

	items := filtered
	respPage := 1
	respPageSize := total
	if reqPage > 0 || reqPageSize > 0 {
		if reqPage <= 0 {
			reqPage = 1
		}
		if reqPageSize <= 0 {
			reqPageSize = 25
		}
		if reqPageSize > 200 {
			reqPageSize = 200
		}
		respPage = reqPage
		respPageSize = reqPageSize
		start := (reqPage - 1) * reqPageSize
		if start >= total {
			items = []EventCatalogListItemDTO{}
		} else {
			end := start + reqPageSize
			if end > total {
				end = total
			}
			items = filtered[start:end]
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"items":                  items,
		"total":                  total,
		"page":                   respPage,
		"page_size":              respPageSize,
		"summary":                summary,
		"version_id":             ver.ID,
		"descriptor_fingerprint": ver.ActiveFingerprint,
	})
}

// ImportContractEventCatalog 轻量 JSON 批量预演与导入事件目录 (POST /api/contract-event-catalog/import?dry_run=true|false)
// 严格遵循 ADR-46 D7.3 与附录 B EventCatalogManifest v1.0
func ImportContractEventCatalog(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, 16<<20))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "读取导入清单失败: " + err.Error()})
		return
	}
	if len(strings.TrimSpace(string(rawBody))) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "导入清单内容不能为空"})
		return
	}

	var manifest EventCatalogManifestDTO
	if err := json.Unmarshal(rawBody, &manifest); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "解析 EventCatalogManifest JSON 失败: " + err.Error()})
		return
	}
	if strings.TrimSpace(manifest.SchemaVersion) != "1.0" {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "不支持的 schema_version，仅支持 \"1.0\""})
		return
	}
	if len(manifest.Events) == 0 {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "events 列表不能为空"})
		return
	}

	computedManifestSHA, err := models.ComputeCanonicalManifestSHA256(rawBody)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if reqSHA := strings.TrimSpace(manifest.ManifestSHA256); reqSHA != "" && !strings.EqualFold(reqSHA, computedManifestSHA) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error":           "manifest_sha256 与规范化清单内容不匹配",
			"expected_sha256": computedManifestSHA,
			"provided_sha256": reqSHA,
		})
		return
	}

	dryRun := false
	if rawDry := strings.TrimSpace(c.Query("dry_run")); rawDry != "" {
		dryRun, _ = strconv.ParseBool(rawDry)
	}
	skipErrors := false
	if rawSkip := strings.TrimSpace(c.Query("skip_errors")); rawSkip != "" {
		skipErrors, _ = strconv.ParseBool(rawSkip)
	}

	productID := GetProductID(c)
	vid, verErr := requestVersion(c)
	if verErr != nil {
		versionError(c, verErr)
		return
	}
	ver, err := models.ResolveProductVersion(models.DB.WithContext(c.Request.Context()), productID, vid, !dryRun)
	if err != nil {
		versionError(c, err)
		return
	}

	reg, err := decoder.LoadVersion(models.DB, productID, ver.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "加载目标版本 Protobuf 描述集失败: " + err.Error()})
		return
	}
	actualFingerprint := reg.Snapshot(productID).Fingerprint
	if actualFingerprint == "" {
		actualFingerprint = ver.ActiveFingerprint
	}

	// 同 (product_id, version_id, descriptor_fingerprint) 快照一致性校验 (ADR-46 D7.3 / 附录 B.1)
	providedFP := strings.TrimSpace(c.Query("descriptor_fingerprint"))
	if providedFP == "" {
		providedFP = strings.TrimSpace(manifest.DescriptorFingerprint)
	}
	if providedFP != "" && providedFP != actualFingerprint {
		c.JSON(http.StatusConflict, gin.H{
			"code":                 "DESCRIPTOR_FINGERPRINT_MISMATCH",
			"error":                "目标版本的描述集指纹已变化，请重新执行 dry_run 预演核对后再导入",
			"expected_fingerprint": providedFP,
			"current_fingerprint":  actualFingerprint,
			"version_id":           ver.ID,
			"product_id":           productID,
		})
		return
	}

	// 预加载当前版本已有目录项，供幂等判定、权限核验与重复项检测
	var existingList []models.ContractEventCatalog
	if err := models.DB.WithContext(c.Request.Context()).
		Where("product_id = ? AND version_id = ?", productID, ver.ID).
		Find(&existingList).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询现有事件目录失败: " + err.Error()})
		return
	}
	existingByExact := make(map[string]*models.ContractEventCatalog)
	existingByDyn := make(map[string]*models.ContractEventCatalog)
	for i := range existingList {
		it := &existingList[i]
		if it.IsDynamic {
			existingByDyn[it.TopicPattern] = it
		} else {
			existingByExact[it.Topic] = it
		}
	}

	uc := commonAuth.GetUserContext(c)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	type preparedItem struct {
		index   int
		catalog models.ContractEventCatalog
		report  EventCatalogImportItemReport
	}
	prepared := make([]preparedItem, 0, len(manifest.Events))
	summary := EventCatalogImportSummary{Total: len(manifest.Events)}
	seenInManifest := make(map[string]string) // key -> catalog_sha256

	for idx, raw := range manifest.Events {
		layoutJSON, _ := json.Marshal(raw.StructLayout)
		if len(raw.StructLayout) == 0 {
			layoutJSON = []byte("[]")
		}
		pubJSON, _ := json.Marshal(raw.Publishers)
		if len(raw.Publishers) == 0 {
			pubJSON = []byte("[]")
		}
		subJSON, _ := json.Marshal(raw.Subscribers)
		if len(raw.Subscribers) == 0 {
			subJSON = []byte("[]")
		}
		refJSON, _ := json.Marshal(raw.SourceRefs)
		if len(raw.SourceRefs) == 0 {
			refJSON = []byte("[]")
		}

		cat := models.ContractEventCatalog{
			ProductID:            productID,
			VersionID:            ver.ID,
			Topic:                strings.TrimSpace(raw.Topic),
			IsDynamic:            raw.IsDynamic,
			TopicPattern:         strings.TrimSpace(raw.TopicPattern),
			PayloadFormat:        strings.ToUpper(strings.TrimSpace(raw.PayloadFormat)),
			PayloadType:          strings.TrimSpace(raw.PayloadType),
			ProtoFile:            strings.TrimSpace(raw.ProtoFile),
			StructSize:           raw.StructSize,
			StructLayout:         datatypes.JSON(layoutJSON),
			DecodeEnabled:        true,
			StatefulHint:         raw.Stateful,
			CorrelationFieldHint: strings.TrimSpace(raw.CorrelationField),
			PublishersHint:       datatypes.JSON(pubJSON),
			SubscribersHint:      datatypes.JSON(subJSON),
			Description:          strings.TrimSpace(raw.Description),
			ManifestSHA256:       computedManifestSHA,
			SourceRefs:           datatypes.JSON(refJSON),
			CreatedBy:            userID,
			UpdatedBy:            userID,
		}

		rep := EventCatalogImportItemReport{
			Index:         idx,
			Topic:         cat.Topic,
			IsDynamic:     cat.IsDynamic,
			TopicPattern:  cat.TopicPattern,
			PayloadFormat: cat.PayloadFormat,
			PayloadType:   cat.PayloadType,
			ProtoFile:     cat.ProtoFile,
			Valid:         true,
			MatchStatus:   "N/A",
		}

		// 1. 基础合法性校验 (topic <= 63B, XOR, C_STRUCT 静态越界等)
		if err := models.ValidateEventCatalogEntry(&cat); err != nil {
			rep.Valid = false
			rep.Errors = append(rep.Errors, err.Error())
		}

		// 2. 查找既有条目并执行逐条模块负责人/管理员权限校验 (ADR-46 D7.3)
		var existing *models.ContractEventCatalog
		if cat.IsDynamic {
			existing = existingByDyn[cat.TopicPattern]
		} else {
			existing = existingByExact[cat.Topic]
		}
		rep.Authorized = resolveCatalogStakeholderAuth(
			c.Request.Context(), models.DB, uc, productID, cat.Topic, raw.Publishers, raw.Subscribers, existing,
		)
		if !rep.Authorized {
			rep.Errors = append(rep.Errors, "无权导入或覆盖该 topic 目录项（仅关联模块/子系统负责人或 contract_admin 可操作）")
		}

		// 3. PROTOBUF 描述集匹配预演
		if rep.Valid && cat.PayloadFormat == models.EventPayloadFormatProtobuf {
			lk := reg.LookupEventMessageDescriptor(productID, cat.PayloadType, cat.ProtoFile)
			rep.MatchStatus = lk.Status
			rep.Candidates = lk.Candidates
			switch lk.Status {
			case decoder.EventLookupMatched:
				summary.Matched++
				if lk.Warning != "" {
					rep.Warnings = append(rep.Warnings, lk.Warning)
				}
				if lk.Entry != nil {
					cat.PayloadType = lk.Entry.MessageFullName
					if cat.ProtoFile == "" {
						cat.ProtoFile = lk.Entry.ProtoFile
					}
					rep.PayloadType = cat.PayloadType
					rep.ProtoFile = cat.ProtoFile
				}
			case decoder.EventLookupAmbiguous:
				summary.Ambiguous++
				rep.Valid = false
				rep.Errors = append(rep.Errors, lk.Error)
			default:
				summary.NotFound++
				rep.Valid = false
				rep.Errors = append(rep.Errors, lk.Error)
			}
		}

		cat.CatalogSHA256 = models.ComputeCatalogSHA256(cat)
		rep.CatalogSHA256 = cat.CatalogSHA256

		// 4. 清单内部同名冲突与重复项去重检测
		dedupKey := "exact:" + cat.Topic
		if cat.IsDynamic {
			dedupKey = "dyn:" + cat.TopicPattern
		}
		isManifestDuplicate := false
		if prevSHA, dup := seenInManifest[dedupKey]; dup {
			if prevSHA != cat.CatalogSHA256 {
				rep.Valid = false
				rep.Errors = append(rep.Errors, "同一清单内存在同名但定义冲突的条目")
			} else {
				isManifestDuplicate = true
				rep.Warnings = append(rep.Warnings, "同一清单内存在完全相同的重复条目，已自动去重")
			}
		} else {
			seenInManifest[dedupKey] = cat.CatalogSHA256
		}

		// 5. 判定动作与锁定绑定提醒
		if !rep.Authorized {
			rep.Action = "FORBIDDEN"
			summary.Forbidden++
		} else if !rep.Valid {
			rep.Action = "ERROR"
			summary.Invalid++
		} else {
			summary.Valid++
			if isManifestDuplicate {
				rep.Action = "UNCHANGED"
			} else if existing == nil {
				rep.Action = "CREATE"
			} else if existing.CatalogSHA256 == cat.CatalogSHA256 &&
				existing.Description == cat.Description &&
				existing.StatefulHint == cat.StatefulHint &&
				existing.CorrelationFieldHint == cat.CorrelationFieldHint {
				rep.Action = "UNCHANGED"
				eid := existing.ID
				rep.CatalogID = &eid
			} else {
				rep.Action = "UPDATE"
				eid := existing.ID
				rep.CatalogID = &eid
				// 若存量已批准开启重放注入的绑定引用了该目录，提醒其锁定快照保持不变
				var lockedCnt int64
				_ = models.DB.WithContext(c.Request.Context()).
					Model(&models.ContractEventBinding{}).
					Where("product_id = ? AND catalog_id = ? AND inject_enabled = true AND locked_catalog_sha256 <> '' AND locked_catalog_sha256 <> ?",
						productID, existing.ID, cat.CatalogSHA256).
					Count(&lockedCnt).Error
				if lockedCnt > 0 {
					rep.Warnings = append(rep.Warnings,
						fmt.Sprintf("存在 %d 条已批准重放绑定锁定了旧版 catalog_sha256，本次导入不会篡改其锁定快照或重放开关，请复核", lockedCnt))
				}
			}
		}

		prepared = append(prepared, preparedItem{index: idx, catalog: cat, report: rep})
	}

	reports := make([]EventCatalogImportItemReport, 0, len(prepared))
	for _, p := range prepared {
		reports = append(reports, p.report)
	}

	if dryRun {
		c.JSON(http.StatusOK, gin.H{
			"dry_run":                true,
			"product_id":             productID,
			"version_id":             ver.ID,
			"descriptor_fingerprint": actualFingerprint,
			"manifest_sha256":        computedManifestSHA,
			"summary":                summary,
			"items":                  reports,
		})
		return
	}

	// 正式导入：严格拦截未授权或存在错误（未勾选 skip_errors 时原子回滚）
	if summary.Forbidden > 0 && !skipErrors {
		c.JSON(http.StatusForbidden, gin.H{
			"error":                  fmt.Sprintf("存在 %d 条目录项无模块负责人或管理员权限，导入已中止", summary.Forbidden),
			"dry_run":                false,
			"product_id":             productID,
			"version_id":             ver.ID,
			"descriptor_fingerprint": actualFingerprint,
			"manifest_sha256":        computedManifestSHA,
			"summary":                summary,
			"items":                  reports,
		})
		return
	}
	if summary.Invalid > 0 && !skipErrors {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error":                  fmt.Sprintf("存在 %d 条目录项校验或描述集匹配失败，原子事务已回滚（可先 dry_run 修正或显式 skip_errors=true）", summary.Invalid),
			"dry_run":                false,
			"product_id":             productID,
			"version_id":             ver.ID,
			"descriptor_fingerprint": actualFingerprint,
			"manifest_sha256":        computedManifestSHA,
			"summary":                summary,
			"items":                  reports,
		})
		return
	}

	// 在单一数据库事务内幂等 Upsert，严禁触碰 contract_event_bindings.inject_enabled 或 locked_catalog_sha256
	txErr := models.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		for i := range prepared {
			p := &prepared[i]
			if !p.report.Authorized || !p.report.Valid {
				p.report.Action = "SKIPPED"
				summary.Skipped++
				continue
			}
			if p.report.Action == "UNCHANGED" {
				summary.Unchanged++
				continue
			}
			wasCreate := p.report.Action == "CREATE"
			if err := models.UpsertEventCatalog(tx, &p.catalog); err != nil {
				return err
			}
			id := p.catalog.ID
			p.report.CatalogID = &id
			if wasCreate {
				summary.Created++
			} else {
				summary.Updated++
			}
		}
		return nil
	})
	if txErr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "写入事件目录失败（事务已回滚）: " + txErr.Error()})
		return
	}

	reports = reports[:0]
	for _, p := range prepared {
		reports = append(reports, p.report)
	}

	recordAudit(
		c,
		"import_event_catalog",
		commonModels.AuditLevelP2,
		fmt.Sprintf("批量导入事件目录 (version_id=%d, manifest_sha256=%s, created=%d, updated=%d, skipped=%d)",
			ver.ID, computedManifestSHA[:12], summary.Created, summary.Updated, summary.Skipped),
		"event_catalog_manifest",
		uint64(ver.ID),
		computedManifestSHA,
		nil,
		gin.H{
			"version_id":             ver.ID,
			"descriptor_fingerprint": actualFingerprint,
			"manifest_sha256":        computedManifestSHA,
			"summary":                summary,
		},
	)

	c.JSON(http.StatusOK, gin.H{
		"dry_run":                false,
		"product_id":             productID,
		"version_id":             ver.ID,
		"descriptor_fingerprint": actualFingerprint,
		"manifest_sha256":        computedManifestSHA,
		"summary":                summary,
		"items":                  reports,
	})
}

// UpdateContractEventCatalog 更新单条事件目录的解码开关或描述 (PATCH /api/contract-event-catalog/:id)
func UpdateContractEventCatalog(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的事件目录 ID"})
		return
	}
	var req struct {
		DecodeEnabled *bool   `json:"decode_enabled"`
		Description   *string `json:"description"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数解析失败: " + err.Error()})
		return
	}

	productID := GetProductID(c)
	var existing models.ContractEventCatalog
	if err := models.DB.WithContext(c.Request.Context()).
		Where("id = ? AND product_id = ?", id, productID).
		First(&existing).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "事件目录条目不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询事件目录失败: " + err.Error()})
		return
	}

	uc := commonAuth.GetUserContext(c)
	var pubs, subs []string
	_ = json.Unmarshal(existing.PublishersHint, &pubs)
	_ = json.Unmarshal(existing.SubscribersHint, &subs)
	if !resolveCatalogStakeholderAuth(c.Request.Context(), models.DB, uc, productID, existing.Topic, pubs, subs, &existing) {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅关联模块/子系统负责人或管理员可修改事件目录"})
		return
	}

	before := existing
	if req.DecodeEnabled != nil {
		existing.DecodeEnabled = *req.DecodeEnabled
	}
	if req.Description != nil {
		existing.Description = strings.TrimSpace(*req.Description)
	}
	if uc != nil {
		existing.UpdatedBy = uc.UserID
	}
	existing.UpdatedAt = time.Now()
	if err := models.DB.WithContext(c.Request.Context()).Save(&existing).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新事件目录失败: " + err.Error()})
		return
	}
	recordAudit(c, "update_event_catalog", commonModels.AuditLevelP2, "更新事件目录条目", "event_catalog", existing.ID, existing.Topic, before, existing)
	c.JSON(http.StatusOK, existing)
}

// DeleteContractEventCatalog 删除单条事件目录条目 (DELETE /api/contract-event-catalog/:id)
func DeleteContractEventCatalog(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的事件目录 ID"})
		return
	}
	productID := GetProductID(c)
	var existing models.ContractEventCatalog
	if err := models.DB.WithContext(c.Request.Context()).
		Where("id = ? AND product_id = ?", id, productID).
		First(&existing).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "事件目录条目不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询事件目录失败: " + err.Error()})
		return
	}
	uc := commonAuth.GetUserContext(c)
	var pubs, subs []string
	_ = json.Unmarshal(existing.PublishersHint, &pubs)
	_ = json.Unmarshal(existing.SubscribersHint, &subs)
	if !resolveCatalogStakeholderAuth(c.Request.Context(), models.DB, uc, productID, existing.Topic, pubs, subs, &existing) {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅关联模块/子系统负责人或管理员可删除事件目录"})
		return
	}
	if err := models.DB.WithContext(c.Request.Context()).Delete(&existing).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除事件目录失败: " + err.Error()})
		return
	}
	recordAudit(c, "delete_event_catalog", commonModels.AuditLevelP2, "删除事件目录条目", "event_catalog", existing.ID, existing.Topic, existing, nil)
	c.JSON(http.StatusOK, gin.H{"deleted": true, "id": existing.ID})
}
