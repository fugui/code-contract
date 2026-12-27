package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	commonModels "code-common/backend/models"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"github.com/gin-gonic/gin"
)

type createArchBindingReq struct {
	ModuleElementID FlexUint64 `json:"module_element_id"`
	ArchProcessID   FlexUint64 `json:"arch_process_id"`
	BindingSource   string     `json:"binding_source"`
	Confidence      string     `json:"confidence"`
	ArtifactHint    string     `json:"artifact_hint"`
}

type batchCreateArchBindingsReq struct {
	Items []createArchBindingReq `json:"items"`
}

func writeBindingError(c *gin.Context, err error) {
	var mismatch *topology.ClaimPlacementMismatchError
	switch {
	case errors.As(err, &mismatch):
		c.JSON(http.StatusUnprocessableEntity, mismatch)
	case errors.Is(err, topology.ErrBindingForbidden),
		errors.Is(err, topology.ErrBindingCrossProduct),
		errors.Is(err, topology.ErrClaimForbidden):
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
	case errors.Is(err, topology.ErrBindingNotFound),
		errors.Is(err, topology.ErrBindingArchProcessNotFound),
		errors.Is(err, topology.ErrModuleNotFound),
		errors.Is(err, topology.ErrElementNotFound),
		errors.Is(err, topology.ErrModuleServiceNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	case errors.Is(err, topology.ErrContractImplProcessConflict),
		errors.Is(err, topology.ErrClaimAlreadyClaimed):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	case errors.Is(err, topology.ErrContractLibNoProcess),
		errors.Is(err, topology.ErrContractLibNoProvide),
		errors.Is(err, topology.ErrElementTypeInvalid),
		errors.Is(err, topology.ErrElementDetached),
		errors.Is(err, topology.ErrInvalidBindingSource),
		errors.Is(err, topology.ErrInvalidBindingConfidence),
		errors.Is(err, topology.ErrInvalidRecommendationKind),
		errors.Is(err, topology.ErrEmptyRecommendationConfirm):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
	}
}

// ListArchBindings GET /api/arch/bindings
func ListArchBindings(c *gin.Context) {
	productID := GetProductID(c)
	query := topology.BindingQuery{
		ProductID:     productID,
		BindingSource: c.Query("binding_source"),
	}
	if modStr := c.Query("module_element_id"); modStr != "" {
		v, err := strconv.ParseUint(modStr, 10, 64)
		if err != nil || v == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 module_element_id"})
			return
		}
		mv := uint(v)
		query.ModuleElementID = &mv
	}
	if procStr := c.Query("arch_process_id"); procStr != "" {
		v, err := strconv.ParseUint(procStr, 10, 64)
		if err != nil || v == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 arch_process_id"})
			return
		}
		query.ArchProcessID = &v
	}

	items, err := topology.ListModuleProcessBindings(models.DB, query)
	if err != nil {
		writeBindingError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// CreateArchBinding POST /api/arch/bindings (ElementOwnerOrAdmin + ProductCtx)
func CreateArchBinding(c *gin.Context) {
	var req createArchBindingReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}
	if req.ModuleElementID.Uint64() == 0 || req.ArchProcessID.Uint64() == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "module_element_id 与 arch_process_id 必须为正整数"})
		return
	}

	productID := GetProductID(c)
	op, _ := currentTopologyOperator(c)
	res, err := topology.CreateModuleProcessBinding(models.DB, topology.CreateBindingInput{
		ProductID:       productID,
		ModuleElementID: uint(req.ModuleElementID.Uint64()),
		ArchProcessID:   req.ArchProcessID.Uint64(),
		BindingSource:   req.BindingSource,
		Confidence:      req.Confidence,
		ArtifactHint:    req.ArtifactHint,
		Operator:        op,
	})
	if err != nil {
		writeBindingError(c, err)
		return
	}

	if res.Created {
		recordAudit(c, "create", commonModels.AuditLevelP2,
			fmt.Sprintf("新增模块 [%s] 与标准进程 [%s] N:M 物理绑定", res.Binding.ModuleName, res.Binding.ArchProcessName),
			"module_process_binding", res.Binding.ID, res.Binding.ModuleCode, nil, res.Binding)
		c.JSON(http.StatusCreated, res)
		return
	}
	c.JSON(http.StatusOK, res)
}

// BatchCreateArchBindings POST /api/arch/bindings/batch (ElementOwnerOrAdmin + ProductCtx)
func BatchCreateArchBindings(c *gin.Context) {
	var req batchCreateArchBindingsReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	productID := GetProductID(c)
	op, _ := currentTopologyOperator(c)
	inputs := make([]topology.CreateBindingInput, 0, len(req.Items))
	for _, it := range req.Items {
		if it.ModuleElementID.Uint64() == 0 || it.ArchProcessID.Uint64() == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "批量绑定项的 module_element_id 与 arch_process_id 必须为正整数"})
			return
		}
		inputs = append(inputs, topology.CreateBindingInput{
			ProductID:       productID,
			ModuleElementID: uint(it.ModuleElementID.Uint64()),
			ArchProcessID:   it.ArchProcessID.Uint64(),
			BindingSource:   it.BindingSource,
			Confidence:      it.Confidence,
			ArtifactHint:    it.ArtifactHint,
			Operator:        op,
		})
	}

	res, err := topology.BatchCreateModuleProcessBindings(models.DB, productID, op, inputs)
	if err != nil {
		writeBindingError(c, err)
		return
	}

	if res.CreatedCount > 0 {
		recordAudit(c, "create", commonModels.AuditLevelP2,
			fmt.Sprintf("批量新增 %d 条模块与标准进程 N:M 物理绑定（跳过 %d 条）", res.CreatedCount, res.SkippedCount),
			"module_process_binding", 0, "batch", nil, res)
	}
	c.JSON(http.StatusOK, res)
}

// DeleteArchBinding DELETE /api/arch/bindings/:id (ElementOwnerOrAdmin + ProductCtx)
func DeleteArchBinding(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的绑定记录 ID"})
		return
	}

	productID := GetProductID(c)
	op, _ := currentTopologyOperator(c)
	deleted, delErr := topology.DeleteModuleProcessBinding(models.DB, productID, id, op)
	if delErr != nil {
		writeBindingError(c, delErr)
		return
	}

	recordAudit(c, "delete", commonModels.AuditLevelP2,
		fmt.Sprintf("解除模块 [%s] 与标准进程 [%s] N:M 物理绑定", deleted.ModuleName, deleted.ArchProcessName),
		"module_process_binding", deleted.ID, deleted.ModuleCode, deleted, nil)
	c.JSON(http.StatusOK, gin.H{"deleted": deleted})
}

type confirmRecItemReq struct {
	Kind            string      `json:"kind"`
	ModuleElementID FlexUint64  `json:"module_element_id"`
	ArchProcessID   *FlexUint64 `json:"arch_process_id"`
	ServiceID       *FlexUint64 `json:"service_id"`
	ImplKey         string      `json:"impl_key"`
	AutoBindProcess *bool       `json:"auto_bind_process"`
	BindingSource   string      `json:"binding_source"`
	Confidence      string      `json:"confidence"`
	ArtifactHint    string      `json:"artifact_hint"`
}

type confirmRecsReq struct {
	Items []confirmRecItemReq `json:"items"`
}

type ignoreRecsReq struct {
	Keys []string `json:"keys"`
}

// GetBindingRecommendations GET /api/arch/binding-recommendations (JWT + ProductCtx)
func GetBindingRecommendations(c *gin.Context) {
	productID := GetProductID(c)
	op, _ := currentTopologyOperator(c)
	onlyMineRaw := strings.ToLower(strings.TrimSpace(c.Query("only_mine")))
	onlyMine := onlyMineRaw == "true" || onlyMineRaw == "1"

	var archProcID uint64
	if procStr := strings.TrimSpace(c.Query("arch_process_id")); procStr != "" {
		v, err := strconv.ParseUint(procStr, 10, 64)
		if err != nil || v == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 arch_process_id"})
			return
		}
		archProcID = v
	}
	var modElemID uint
	if modStr := strings.TrimSpace(c.Query("module_element_id")); modStr != "" {
		v, err := strconv.ParseUint(modStr, 10, 64)
		if err != nil || v == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 module_element_id"})
			return
		}
		modElemID = uint(v)
	}

	res, err := topology.BuildBindingRecommendations(c.Request.Context(), poolDB(c), topology.BindingRecommendationQuery{
		ProductID:       productID,
		UserID:          op.UserID,
		OnlyMine:        onlyMine,
		ArchProcessID:   archProcID,
		ModuleElementID: modElemID,
	})
	if err != nil {
		writeBindingError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// ConfirmBindingRecommendations POST /api/arch/binding-recommendations/confirm (ElementOwnerOrAdmin + ProductCtx)
func ConfirmBindingRecommendations(c *gin.Context) {
	var req confirmRecsReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}
	productID := GetProductID(c)
	op, _ := currentTopologyOperator(c)
	items := make([]topology.ConfirmRecommendationItem, 0, len(req.Items))
	for _, it := range req.Items {
		var apID, svcID uint64
		if it.ArchProcessID != nil {
			apID = it.ArchProcessID.Uint64()
		}
		if it.ServiceID != nil {
			svcID = it.ServiceID.Uint64()
		}
		items = append(items, topology.ConfirmRecommendationItem{
			Kind:            it.Kind,
			ModuleElementID: uint(it.ModuleElementID.Uint64()),
			ArchProcessID:   apID,
			ServiceID:       svcID,
			ImplKey:         it.ImplKey,
			AutoBindProcess: it.AutoBindProcess,
			BindingSource:   it.BindingSource,
			Confidence:      it.Confidence,
			ArtifactHint:    it.ArtifactHint,
		})
	}
	res, err := topology.ConfirmBindingRecommendations(c.Request.Context(), poolDB(c), productID, op, items)
	if err != nil {
		writeBindingError(c, err)
		return
	}
	if res.ConfirmedClaimCount > 0 {
		deps := depsFromContext(c)
		afterPoolCommit(c, func() {
			if reg := deps.PeekDecoderRegistry(); reg != nil {
				_ = reg.ReloadProduct(productID)
			}
			if w := deps.AttributionJobWorker(); w != nil {
				w.Notify()
			}
		})
	}
	recordAudit(c, "create", commonModels.AuditLevelP2,
		fmt.Sprintf("批量确认智能绑定推荐（绑定 %d 条，认领 %d 项，跳过 %d 条）", res.ConfirmedBindingCount, res.ConfirmedClaimCount, res.SkippedCount),
		"module_process_binding", 0, "recommendation_confirm", nil, res)
	c.JSON(http.StatusOK, res)
}

// IgnoreBindingRecommendations POST /api/arch/binding-recommendations/ignore (JWT + ProductCtx)
func IgnoreBindingRecommendations(c *gin.Context) {
	var req ignoreRecsReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}
	if len(req.Keys) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请至少提供一条待忽略推荐键 keys"})
		return
	}
	productID := GetProductID(c)
	op, _ := currentTopologyOperator(c)
	keys, err := topology.IgnoreBindingRecommendations(poolDB(c), productID, req.Keys, op.UserID)
	if err != nil {
		writeBindingError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ignored_keys": keys, "count": len(keys)})
}
