package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/callgraph"
	"code-contract/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ContractEventBindingUpsertReq 契约事件绑定创建/更新请求 (ADR-42 D4 / ADR-46 D7)
type ContractEventBindingUpsertReq struct {
	VersionID             uint    `json:"version_id"`
	Topic                 string  `json:"topic"`
	CorrelationField      string  `json:"correlation_field"`
	CorrelationOffset     *int    `json:"correlation_offset"`
	PayloadSchema         string  `json:"payload_schema"`
	DependencyGroup       string  `json:"dependency_group"`
	ControllerRole        string  `json:"controller_role"`
	ControllerServiceName string  `json:"controller_service_name"`
	PublisherArg          string  `json:"publisher_arg"`
	PublisherProcessID    *uint64 `json:"publisher_process_id"`
	SubscriberProcessID   *uint64 `json:"subscriber_process_id"`
	EntryServiceName      string  `json:"entry_service_name"`
	EntryOperation        string  `json:"entry_operation"`
	Status                string  `json:"status"`
	Stateful              *bool   `json:"stateful"`
	Enabled               *bool   `json:"enabled"`
	InjectEnabled         *bool   `json:"inject_enabled"`
	CatalogID             *uint64 `json:"catalog_id"`
	Description           string  `json:"description"`
}

// ValidateContractEventBindingInput 校验契约事件绑定参数、偏移边界与四态门禁 (ADR-42 D4 / ADR-46 D7)
func ValidateContractEventBindingInput(req *ContractEventBindingUpsertReq) error {
	if req == nil {
		return errors.New("请求体不能为空")
	}
	for _, v := range []*string{&req.DependencyGroup, &req.ControllerRole, &req.ControllerServiceName} {
		*v = strings.TrimSpace(*v)
		if len(*v) > 128 || strings.ContainsAny(*v, "\x00\r\n") {
			return errors.New("依赖组、控制器角色和结果服务名均不得超过 128 字节或包含控制字符")
		}
	}
	if req.DependencyGroup != "" && (req.ControllerRole == "" || req.ControllerServiceName == "" || req.PublisherProcessID == nil || *req.PublisherProcessID == 0) {
		return errors.New("依赖组须指定发布进程、控制器角色和结果服务名")
	}
	req.PublisherArg = strings.TrimSpace(req.PublisherArg)
	if len(req.PublisherArg) > 160 || strings.ContainsAny(req.PublisherArg, "\x00\r\n") {
		return errors.New("控制器参数必须是一项完整的启动参数")
	}
	req.Topic = strings.TrimSpace(req.Topic)
	if req.Topic == "" || len(req.Topic) >= 64 || strings.ContainsRune(req.Topic, 0) {
		return errors.New("topic 不能为空且长度不超过 63 字节")
	}
	req.Status = strings.ToUpper(strings.TrimSpace(req.Status))
	if req.Status != "" && req.Status != models.EventBindingStatusDraft && req.Status != models.EventBindingStatusEnabled && req.Status != models.EventBindingStatusDisabled {
		return errors.New("status 仅支持 DRAFT / ENABLED / DISABLED")
	}
	req.PayloadSchema = strings.TrimSpace(req.PayloadSchema)
	if req.Status == models.EventBindingStatusDraft && req.PayloadSchema == "" {
		req.PayloadSchema = models.EventPayloadFormatRawBytes
	}
	if req.PayloadSchema == "" || len(req.PayloadSchema) > 128 {
		return errors.New("payload_schema 不能为空且长度不超过 128 字符")
	}
	req.CorrelationField = strings.TrimSpace(req.CorrelationField)
	if req.CorrelationOffset != nil {
		if *req.CorrelationOffset < 0 {
			return errors.New("correlation_offset 不能为负数")
		}
		if req.PayloadSchema == models.DefaultActionResultSchema && *req.CorrelationOffset+4 > models.DefaultActionResultPayloadLen {
			return errors.New("SCActionResultAvailableMsg 固定 16B，4B 小端 int32 correlation_offset 必须 <= 12")
		}
	}
	req.EntryServiceName = strings.TrimSpace(req.EntryServiceName)
	normalizedOps, _, err := models.NormalizeEntryOperations(req.EntryOperation)
	if err != nil {
		return err
	}
	req.EntryOperation = normalizedOps
	return nil
}

// checkOverlappingEventBinding 校验同一生效范围与 Topic 下是否存在重复或入口方法重叠的绑定。
func checkOverlappingEventBinding(db *gorm.DB, productID, versionID uint, excludeID uint64, req *ContractEventBindingUpsertReq) error {
	if db == nil || req == nil {
		return nil
	}
	var pubID, subID uint64
	if req.PublisherProcessID != nil {
		pubID = *req.PublisherProcessID
	}
	if req.SubscriberProcessID != nil {
		subID = *req.SubscriberProcessID
	}
	q := db.Where(
		"product_id = ? AND version_id = ? AND topic = ? AND entry_service_name = ? AND COALESCE(publisher_process_id, 0) = ? AND COALESCE(subscriber_process_id, 0) = ?",
		productID, versionID, req.Topic, req.EntryServiceName, pubID, subID,
	)
	if excludeID > 0 {
		q = q.Where("id <> ?", excludeID)
	}
	var peers []models.ContractEventBinding
	if err := q.Find(&peers).Error; err != nil {
		return err
	}
	newOps := models.ParseEntryOperations(req.EntryOperation)
	for _, peer := range peers {
		peerOps := peer.EntryOperations()
		if len(newOps) == 0 && len(peerOps) == 0 {
			return errors.New("同一生效范围与 Topic 下已存在未指定入口方法的重复绑定")
		}
		for _, op := range newOps {
			if slices.Contains(peerOps, op) {
				return fmt.Errorf("同一生效范围与 Topic 下已存在重叠的入口方法: %s", op)
			}
		}
	}
	return nil
}

// AuthorizeContractEventBindingMutation 校验契约事件绑定变更权限（仅管理员或关联发布/订阅模块负责人）
func AuthorizeContractEventBindingMutation(
	uc *commonAuth.UserContext,
	binding *models.ContractEventBinding,
	isStakeholder func(archProcID uint64, userID uint) bool,
) error {
	if isCurrentUserAdmin(uc) {
		return nil
	}
	if uc == nil || uc.UserID == 0 || binding == nil || isStakeholder == nil {
		return errors.New("仅模块/子系统负责人或管理员可变更契约事件绑定")
	}
	if binding.PublisherProcessID != nil && *binding.PublisherProcessID > 0 && isStakeholder(*binding.PublisherProcessID, uc.UserID) {
		return nil
	}
	if binding.SubscriberProcessID != nil && *binding.SubscriberProcessID > 0 && isStakeholder(*binding.SubscriberProcessID, uc.UserID) {
		return nil
	}
	return errors.New("仅模块/子系统负责人或管理员可变更契约事件绑定")
}

// ListContractEventBindings 查询契约事件绑定列表 (GET /api/contract-event-bindings)
func ListContractEventBindings(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	productID := GetProductID(c)
	q := applyProductScope(models.DB.WithContext(c.Request.Context()).Model(&models.ContractEventBinding{}), productID)

	if topic := strings.TrimSpace(c.Query("topic")); topic != "" {
		q = q.Where("topic = ?", topic)
	}
	if status := strings.ToUpper(strings.TrimSpace(c.Query("status"))); status != "" {
		q = q.Where("status = ?", status)
	}
	if enabledRaw := strings.TrimSpace(c.Query("enabled")); enabledRaw != "" {
		if val, err := strconv.ParseBool(enabledRaw); err == nil {
			q = q.Where("enabled = ?", val)
		}
	}
	if injectRaw := strings.TrimSpace(c.Query("inject_enabled")); injectRaw != "" {
		if val, err := strconv.ParseBool(injectRaw); err == nil {
			q = q.Where("inject_enabled = ?", val)
		}
	}
	if statefulRaw := strings.TrimSpace(c.Query("stateful")); statefulRaw != "" {
		if val, err := strconv.ParseBool(statefulRaw); err == nil {
			q = q.Where("stateful = ?", val)
		}
	}
	if procRaw := strings.TrimSpace(c.Query("arch_process_id")); procRaw != "" {
		if procID, err := strconv.ParseUint(procRaw, 10, 64); err == nil && procID > 0 {
			q = q.Where("publisher_process_id = ? OR subscriber_process_id = ?", procID, procID)
		}
	}

	items := make([]models.ContractEventBinding, 0)
	if err := q.Order("id ASC").Find(&items).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询契约事件绑定失败: " + err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"items":             items,
		"default_templates": models.DefaultContractEventBindingTemplates(),
	})
}

// CreateContractEventBinding 创建契约事件绑定 (POST /api/contract-event-bindings)
func CreateContractEventBinding(c *gin.Context) {
	var req ContractEventBindingUpsertReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数解析失败: " + err.Error()})
		return
	}
	if err := ValidateContractEventBindingInput(&req); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
		return
	}
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}

	productID := GetProductID(c)
	vid, verErr := requestVersion(c)
	if verErr != nil {
		versionError(c, verErr)
		return
	}
	if vid != 0 && req.VersionID != 0 && vid != req.VersionID {
		versionError(c, models.ErrInvalidVersion)
		return
	}
	if vid == 0 {
		vid = req.VersionID
	}
	if vid != 0 {
		if _, err := models.ResolveProductVersion(models.DB.WithContext(c.Request.Context()), productID, vid, true); err != nil {
			versionError(c, err)
			return
		}
	}

	stateful := false
	if req.Stateful != nil {
		stateful = *req.Stateful
	}
	status := req.Status
	enabled := false
	switch status {
	case models.EventBindingStatusEnabled:
		enabled = true
	case models.EventBindingStatusDisabled, models.EventBindingStatusDraft:
		enabled = false
	default:
		if req.Enabled != nil {
			enabled = *req.Enabled
			if enabled {
				status = models.EventBindingStatusEnabled
			} else {
				status = models.EventBindingStatusDisabled
			}
		} else {
			status = models.EventBindingStatusDraft
			enabled = false
		}
	}
	injectEnabled := false
	if req.InjectEnabled != nil {
		injectEnabled = *req.InjectEnabled
	}

	uc := commonAuth.GetUserContext(c)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}
	now := time.Now()
	binding := models.ContractEventBinding{
		ProductID:             productID,
		VersionID:             vid,
		Topic:                 req.Topic,
		CorrelationField:      req.CorrelationField,
		CorrelationOffset:     req.CorrelationOffset,
		PayloadSchema:         req.PayloadSchema,
		DependencyGroup:       req.DependencyGroup,
		ControllerRole:        req.ControllerRole,
		ControllerServiceName: req.ControllerServiceName,
		PublisherArg:          req.PublisherArg,
		PublisherProcessID:    req.PublisherProcessID,
		SubscriberProcessID:   req.SubscriberProcessID,
		EntryServiceName:      req.EntryServiceName,
		EntryOperation:        req.EntryOperation,
		Status:                status,
		Stateful:              stateful,
		Enabled:               enabled,
		InjectEnabled:         injectEnabled,
		CatalogID:             req.CatalogID,
		Description:           strings.TrimSpace(req.Description),
		CreatedBy:             userID,
		UpdatedBy:             userID,
		CreatedAt:             now,
		UpdatedAt:             now,
	}
	if err := binding.ValidateInjectGuard(); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
		return
	}
	if binding.CatalogID != nil && *binding.CatalogID > 0 {
		var cat models.ContractEventCatalog
		if err := applyProductScope(models.DB.WithContext(c.Request.Context()), productID).First(&cat, *binding.CatalogID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "引用的事件目录条目不存在"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询事件目录失败: " + err.Error()})
			return
		}
		if binding.InjectEnabled {
			binding.LockedCatalogSHA256 = cat.CatalogSHA256
		}
	}

	stakeholderCheck := func(archProcID uint64, uid uint) bool {
		return canManageGoldenSuiteActiveItems(c.Request.Context(), models.DB, archProcID, &commonAuth.UserContext{UserID: uid})
	}
	if err := AuthorizeContractEventBindingMutation(uc, &binding, stakeholderCheck); err != nil {
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		return
	}

	if err := checkOverlappingEventBinding(models.DB.WithContext(c.Request.Context()), productID, binding.VersionID, 0, &req); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
		return
	}
	impact, impactErr := bindingImpact(models.DB.WithContext(c.Request.Context()), productID, binding.VersionID, binding.SubscriberProcessID)
	if impactErr != nil {
		eventReject(c, impactErr)
		return
	}
	if err := models.DB.WithContext(c.Request.Context()).Create(&binding).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建契约事件绑定失败: " + err.Error()})
		return
	}
	recordAudit(c, "create", commonModels.AuditLevelP2, "创建事件绑定", "event_binding", binding.ID, binding.Topic, nil, gin.H{"binding": binding, "affected_environments": impact})
	c.JSON(http.StatusCreated, binding)
}

// UpdateContractEventBinding 更新契约事件绑定 (PUT /api/contract-event-bindings/:id)
func UpdateContractEventBinding(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的契约事件绑定 ID"})
		return
	}
	var req ContractEventBindingUpsertReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数解析失败: " + err.Error()})
		return
	}
	if err := ValidateContractEventBindingInput(&req); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
		return
	}
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}

	productID := GetProductID(c)
	var existing models.ContractEventBinding
	if err := applyProductScope(models.DB.WithContext(c.Request.Context()), productID).First(&existing, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "契约事件绑定不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询契约事件绑定失败: " + err.Error()})
		return
	}

	uc := commonAuth.GetUserContext(c)
	stakeholderCheck := func(archProcID uint64, uid uint) bool {
		return canManageGoldenSuiteActiveItems(c.Request.Context(), models.DB, archProcID, &commonAuth.UserContext{UserID: uid})
	}
	if err := AuthorizeContractEventBindingMutation(uc, &existing, stakeholderCheck); err != nil {
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		return
	}

	before := existing
	updatedCandidate := existing
	updatedCandidate.PublisherProcessID = req.PublisherProcessID
	updatedCandidate.SubscriberProcessID = req.SubscriberProcessID
	if err := AuthorizeContractEventBindingMutation(uc, &updatedCandidate, stakeholderCheck); err != nil {
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		return
	}

	existing.DependencyGroup = req.DependencyGroup
	existing.ControllerRole = req.ControllerRole
	existing.ControllerServiceName = req.ControllerServiceName
	existing.PublisherArg = req.PublisherArg
	existing.Topic = req.Topic
	existing.CorrelationField = req.CorrelationField
	existing.CorrelationOffset = req.CorrelationOffset
	existing.PayloadSchema = req.PayloadSchema
	existing.PublisherProcessID = req.PublisherProcessID
	existing.SubscriberProcessID = req.SubscriberProcessID
	existing.EntryServiceName = req.EntryServiceName
	existing.EntryOperation = req.EntryOperation
	existing.CatalogID = req.CatalogID
	if req.Stateful != nil {
		existing.Stateful = *req.Stateful
	}
	if req.Status != "" {
		existing.Status = req.Status
		existing.Enabled = req.Status == models.EventBindingStatusEnabled
	} else if req.Enabled != nil {
		existing.Enabled = *req.Enabled
		if existing.Enabled {
			existing.Status = models.EventBindingStatusEnabled
		} else {
			existing.Status = models.EventBindingStatusDisabled
		}
	}
	if req.InjectEnabled != nil {
		existing.InjectEnabled = *req.InjectEnabled
	} else if !existing.IsEffectiveEnabled() {
		existing.InjectEnabled = false
	}
	if err := existing.ValidateInjectGuard(); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
		return
	}
	if !existing.InjectEnabled || existing.CatalogID == nil || *existing.CatalogID == 0 {
		existing.LockedCatalogSHA256 = ""
	} else {
		catalogChanged := before.CatalogID == nil || *before.CatalogID != *existing.CatalogID || !before.InjectEnabled || existing.LockedCatalogSHA256 == ""
		if catalogChanged {
			var cat models.ContractEventCatalog
			if err := applyProductScope(models.DB.WithContext(c.Request.Context()), productID).First(&cat, *existing.CatalogID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					c.JSON(http.StatusNotFound, gin.H{"error": "引用的事件目录条目不存在"})
					return
				}
				c.JSON(http.StatusInternalServerError, gin.H{"error": "查询事件目录失败: " + err.Error()})
				return
			}
			existing.LockedCatalogSHA256 = cat.CatalogSHA256
		}
	}
	existing.Description = strings.TrimSpace(req.Description)
	if uc != nil {
		existing.UpdatedBy = uc.UserID
	}
	existing.UpdatedAt = time.Now()

	if err := checkOverlappingEventBinding(models.DB.WithContext(c.Request.Context()), productID, existing.VersionID, existing.ID, &req); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
		return
	}
	impact, impactErr := bindingImpact(models.DB.WithContext(c.Request.Context()), productID, existing.VersionID, existing.SubscriberProcessID)
	if impactErr != nil {
		eventReject(c, impactErr)
		return
	}
	if err := models.DB.WithContext(c.Request.Context()).Save(&existing).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新契约事件绑定失败: " + err.Error()})
		return
	}
	recordAudit(c, "update", commonModels.AuditLevelP2, "更新事件绑定", "event_binding", existing.ID, existing.Topic, before, gin.H{"binding": existing, "affected_environments": impact})
	c.JSON(http.StatusOK, existing)
}

// DeleteContractEventBinding 删除契约事件绑定 (DELETE /api/contract-event-bindings/:id)
func DeleteContractEventBinding(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的契约事件绑定 ID"})
		return
	}
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}

	productID := GetProductID(c)
	var existing models.ContractEventBinding
	if err := applyProductScope(models.DB.WithContext(c.Request.Context()), productID).First(&existing, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "契约事件绑定不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询契约事件绑定失败: " + err.Error()})
		return
	}

	uc := commonAuth.GetUserContext(c)
	stakeholderCheck := func(archProcID uint64, uid uint) bool {
		return canManageGoldenSuiteActiveItems(c.Request.Context(), models.DB, archProcID, &commonAuth.UserContext{UserID: uid})
	}
	if err := AuthorizeContractEventBindingMutation(uc, &existing, stakeholderCheck); err != nil {
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		return
	}

	if err := models.DB.WithContext(c.Request.Context()).Where("id = ?", existing.ID).Delete(&models.ContractEventBinding{}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除契约事件绑定失败: " + err.Error()})
		return
	}
	recordAudit(c, "delete", commonModels.AuditLevelP2, "删除事件绑定", "event_binding", existing.ID, existing.Topic, existing, nil)
	c.JSON(http.StatusOK, gin.H{"deleted": true, "id": existing.ID})
}

// GetContractEventBindingCandidates 仅展示可核对的候选，发布进程和控制器由负责人确认。
func GetContractEventBindingCandidates(c *gin.Context) {
	if models.DB == nil {
		c.JSON(503, gin.H{"error": "数据库未就绪"})
		return
	}
	normalizedOp, ops, opErr := models.NormalizeEntryOperations(c.Query("entry_operation"))
	if opErr != nil {
		c.JSON(400, gin.H{"error": opErr.Error()})
		return
	}

	discoveredOps := []string{}
	if sessRaw := strings.TrimSpace(c.Query("session_id")); sessRaw != "" {
		sessID, err := strconv.ParseUint(sessRaw, 10, 64)
		if err != nil || sessID == 0 {
			c.JSON(400, gin.H{"error": "无效的录制批次 ID"})
			return
		}
		session, ok := loadAuthorizedRecordingSession(c, sessID)
		if !ok {
			return
		}
		entries, err := callgraph.DiscoverSessionActionResultEntryOps(models.DB.WithContext(c.Request.Context()), session.ProductID, session.ID, 0)
		if err != nil {
			c.JSON(500, gin.H{"error": "分析录制批次入口方法失败"})
			return
		}
		seen := map[string]bool{}
		for _, entry := range entries {
			if entry.Operation != "" && !seen[entry.Operation] {
				seen[entry.Operation] = true
				discoveredOps = append(discoveredOps, entry.Operation)
			}
		}
		if len(ops) == 0 && len(discoveredOps) > 0 {
			normalizedOp = strings.Join(discoveredOps, ",")
			ops = discoveredOps
		}
	}

	if len(ops) == 0 {
		if strings.TrimSpace(c.Query("session_id")) != "" {
			product := GetProductID(c)
			db := models.DB.WithContext(c.Request.Context())
			vid, err := requestVersion(c)
			if err != nil {
				versionError(c, err)
				return
			}
			version, err := models.ResolveProductVersion(db, product, vid, false)
			if err != nil {
				versionError(c, err)
				return
			}
			c.JSON(200, gin.H{
				"version_id":                  version.ID,
				"candidates":                  []models.EventServiceOwner{},
				"discovered_entry_operations": discoveredOps,
				"needs_manual_confirm":        true,
			})
			return
		}
		c.JSON(400, gin.H{"error": "请填写有效入口操作"})
		return
	}
	product := GetProductID(c)
	db := models.DB.WithContext(c.Request.Context())
	vid, err := requestVersion(c)
	if err != nil {
		versionError(c, err)
		return
	}
	version, err := models.ResolveProductVersion(db, product, vid, false)
	if err != nil {
		versionError(c, err)
		return
	}
	candidates, err := models.EventBindingCandidates(db, product, version.ID, normalizedOp)
	if err != nil {
		c.JSON(500, gin.H{"error": "查询订阅方候选失败"})
		return
	}
	c.JSON(200, gin.H{
		"version_id":                  version.ID,
		"candidates":                  candidates,
		"discovered_entry_operations": discoveredOps,
		"needs_manual_confirm":        len(candidates) != 1 || candidates[0].ProvideMode == "MULTI_IMPL",
	})
}
