package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"code-contract/config"
	"code-contract/internal/server/gitclient"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func handlePipelineLockOrStaleError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	var lockErr *gitclient.PipelineLockError
	if errors.As(err, &lockErr) || errors.Is(err, gitclient.ErrPipelineLocked) {
		holder := (*gitclient.PipelineLockHolder)(nil)
		if lockErr != nil {
			holder = lockErr.Holder
		} else {
			holder = gitclient.GetActivePipelineLockHolder()
		}
		c.JSON(http.StatusConflict, gin.H{
			"code":        "PIPELINE_LOCKED",
			"err_code":    "PIPELINE_LOCKED",
			"error":       err.Error(),
			"lock_holder": holder,
		})
		return true
	}
	if errors.Is(err, gitclient.ErrReconcileStale) {
		c.JSON(http.StatusConflict, gin.H{
			"code":     "RECONCILE_STALE",
			"err_code": "RECONCILE_STALE",
			"error":    err.Error(),
		})
		return true
	}
	return false
}

// GetProtoPipelineOverviewHandler GET /api/proto-pipeline/overview
func GetProtoPipelineOverviewHandler(c *gin.Context) {
	overview, err := gitclient.BuildPipelineOverviewForProduct(c.Request.Context(), poolDB(c), &config.AppConfig, GetProductID(c))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询四阶段流水线概览失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, overview)
}

// GetProtoPipelineRunHandler GET /api/proto-pipeline/runs/:runId
func GetProtoPipelineRunHandler(c *gin.Context) {
	runID, err := strconv.ParseUint(c.Param("runId"), 10, 64)
	if err != nil || runID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的流水线运行 ID"})
		return
	}
	productID := GetProductID(c)
	var run models.ProtoPipelineRun
	if err := applyProductScope(poolDB(c).WithContext(c.Request.Context()), productID).First(&run, runID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到指定的流水线运行记录"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	resp := gin.H{
		"pipeline_run": run,
		"lock_holder":  gitclient.GetActivePipelineLockHolder(productID, poolVersion(c).ID),
	}
	if run.SyncJobID != nil && *run.SyncJobID > 0 {
		var sj models.ProtoSyncJob
		if err := poolDB(c).WithContext(c.Request.Context()).First(&sj, *run.SyncJobID).Error; err == nil {
			resp["sync_job"] = sj
		}
	}
	if run.ReconcileRunID != nil && *run.ReconcileRunID > 0 {
		var rr models.ProtoPoolReconcileRun
		if err := poolDB(c).WithContext(c.Request.Context()).First(&rr, *run.ReconcileRunID).Error; err == nil {
			resp["reconcile_run"] = rr
		}
	}
	if run.PublishRunID != nil && *run.PublishRunID > 0 {
		var pr models.ProtoPublishRun
		if err := poolDB(c).WithContext(c.Request.Context()).First(&pr, *run.PublishRunID).Error; err == nil {
			resp["publish_run"] = pr
			if len(pr.DetailsJSON) > 0 {
				var details gitclient.PublishRunDetails
				if json.Unmarshal(pr.DetailsJSON, &details) == nil {
					resp["publish_details"] = details
				}
			}
		}
	}
	c.JSON(http.StatusOK, resp)
}

func respondWithPublishRun(c *gin.Context, run *models.ProtoPublishRun) {
	var details gitclient.PublishRunDetails
	if len(run.DetailsJSON) > 0 {
		_ = json.Unmarshal(run.DetailsJSON, &details)
	}
	c.JSON(http.StatusOK, gin.H{
		"run":     run,
		"details": details,
	})
}

// GetLatestProtoPublishRunHandler GET /api/proto-pipeline/publish-runs/latest
func GetLatestProtoPublishRunHandler(c *gin.Context) {
	var run models.ProtoPublishRun
	if err := applyProductScope(poolDB(c).WithContext(c.Request.Context()), GetProductID(c)).Order("id DESC").First(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusOK, gin.H{"run": nil, "details": nil})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	respondWithPublishRun(c, &run)
}

// GetProtoPublishRunHandler GET /api/proto-pipeline/publish-runs/:runId
func GetProtoPublishRunHandler(c *gin.Context) {
	runID, err := strconv.ParseUint(c.Param("runId"), 10, 64)
	if err != nil || runID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的发布批次 ID"})
		return
	}
	var run models.ProtoPublishRun
	if err := applyProductScope(poolDB(c).WithContext(c.Request.Context()), GetProductID(c)).First(&run, runID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": gitclient.ErrPublishRunNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	respondWithPublishRun(c, &run)
}

// ListArchivedExternalSchemasHandler GET /api/proto-pipeline/archived-external-schemas
func ListArchivedExternalSchemasHandler(c *gin.Context) {
	items, err := gitclient.ListArchivedExternalSchemasForProduct(c.Request.Context(), poolDB(c), GetProductID(c))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询历史归档外部来源 Schema 失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}
