package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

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
	switch {
	case errors.Is(err, topology.ErrBindingForbidden),
		errors.Is(err, topology.ErrBindingCrossProduct):
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
	case errors.Is(err, topology.ErrBindingNotFound),
		errors.Is(err, topology.ErrBindingArchProcessNotFound),
		errors.Is(err, topology.ErrModuleNotFound),
		errors.Is(err, topology.ErrElementNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	case errors.Is(err, topology.ErrContractImplProcessConflict):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	case errors.Is(err, topology.ErrContractLibNoProcess),
		errors.Is(err, topology.ErrElementTypeInvalid),
		errors.Is(err, topology.ErrElementDetached),
		errors.Is(err, topology.ErrInvalidBindingSource),
		errors.Is(err, topology.ErrInvalidBindingConfidence):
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
