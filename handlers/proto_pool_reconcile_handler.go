package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	commonModels "code-common/backend/models"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/gitclient"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func buildPoolRunPayload(run *models.ProtoPoolReconcileRun) gin.H {
	if run == nil {
		return gin.H{"run": nil, "report": nil}
	}
	var report gitclient.PoolReconcileReport
	if len(run.ReportJSON) > 0 {
		_ = json.Unmarshal(run.ReportJSON, &report)
		gitclient.PopulateQuarantinedReasonsZH(&report)
	}
	return gin.H{
		"run":    run,
		"report": report,
	}
}

// GetLatestPoolReconcileRunHandler GET /api/proto-governance/reconcile-runs/latest
func GetLatestPoolReconcileRunHandler(c *gin.Context) {
	var run models.ProtoPoolReconcileRun
	err := applyProductScope(poolDB(c).WithContext(c.Request.Context()), GetProductID(c)).Order("id DESC").Limit(1).Find(&run).Error
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if run.ID == 0 {
		c.JSON(http.StatusOK, gin.H{"run": nil, "report": nil})
		return
	}
	c.JSON(http.StatusOK, buildPoolRunPayload(&run))
}

// GetPoolReconcileRunHandler GET /api/proto-governance/reconcile-runs/:id
func GetPoolReconcileRunHandler(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的运行记录 ID"})
		return
	}
	var run models.ProtoPoolReconcileRun
	if err := applyProductScope(poolDB(c).WithContext(c.Request.Context()), GetProductID(c)).First(&run, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "协调运行记录不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, buildPoolRunPayload(&run))
}

type promoteAutoFixItem struct {
	FilePath  string `json:"file_path"`
	FixKind   string `json:"fix_kind"`
	OldImport string `json:"old_import,omitempty"`
	NewImport string `json:"new_import"`
	RepoID    uint64 `json:"repo_id,omitempty"`
	BundleID  uint64 `json:"bundle_id,omitempty"`
}

type promoteAutoFixesRequest struct {
	RunID uint64               `json:"run_id,omitempty"`
	Fixes []promoteAutoFixItem `json:"fixes"`
}

// PromotePoolAutoFixesHandler POST /api/proto-governance/auto-fixes/promote
func PromotePoolAutoFixesHandler(c *gin.Context) {
	var req promoteAutoFixesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}
	if len(req.Fixes) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "fixes 不能为空"})
		return
	}

	productID := GetProductID(c)
	if req.RunID > 0 {
		var runCheck models.ProtoPoolReconcileRun
		if rErr := applyProductScope(poolDB(c).WithContext(c.Request.Context()), productID).Select("id").First(&runCheck, req.RunID).Error; rErr != nil {
			if errors.Is(rErr, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "协调运行记录不存在"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": rErr.Error()})
			return
		}
	}

	_, opName := currentOperatorName(c)
	snap, err := gitclient.LoadActiveGovernanceConfigForProduct(c.Request.Context(), poolDB(c), productID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	doc := snap.Doc
	if doc.Global.ImportRewrites == nil {
		doc.Global.ImportRewrites = make(map[string]string)
	}

	promotedRewrites := 0
	promotedOwners := 0
	needSaveDoc := false

	for _, fx := range req.Fixes {
		kind := strings.ToLower(strings.TrimSpace(fx.FixKind))
		if kind == "variant_swap" {
			if fx.BundleID == 0 || strings.TrimSpace(fx.FilePath) == "" {
				continue
			}
			cleanedPath, sErr := decoder.SanitizeProtoRelPath(fx.FilePath, true)
			if sErr != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": sErr.Error()})
				return
			}
			repoID := fx.RepoID
			if repoID == 0 {
				var bundle models.GitProtoBundle
				if bErr := applyProductScope(poolDB(c).WithContext(c.Request.Context()), productID).Select("id, git_repo_id").First(&bundle, fx.BundleID).Error; bErr == nil {
					repoID = bundle.GitRepoID
				}
			} else {
				var bundleCheck models.GitProtoBundle
				if bErr := applyProductScope(poolDB(c).WithContext(c.Request.Context()), productID).Select("id").First(&bundleCheck, fx.BundleID).Error; bErr != nil {
					c.JSON(http.StatusNotFound, gin.H{"error": "目标 Bundle 不属于当前产品或不存在"})
					return
				}
			}
			if _, rErr := gitclient.ResolveProtoConflict(c.Request.Context(), poolDB(c), opName, gitclient.ResolveConflictInput{
				Kind:           "IMPORT",
				LogicalPath:    cleanedPath,
				OwnerGitRepoID: repoID,
				OwnerBundleID:  fx.BundleID,
			}); rErr != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": rErr.Error()})
				return
			}
			promotedOwners++
			continue
		}

		// fix(a) / fix(b) / fix(c) -> 固化为 global.import_rewrites 持久治理规则
		newImp := strings.TrimSpace(fx.NewImport)
		if newImp == "" {
			continue
		}
		ruleKey := strings.TrimSpace(fx.OldImport)
		if ruleKey == "" {
			// fix(b) 无旧 import 时以 "<file_path>+import" 作为确定性附加规则键
			fp := strings.TrimSpace(fx.FilePath)
			if fp == "" {
				continue
			}
			ruleKey = fp + "+import:" + newImp
		}
		if doc.Global.ImportRewrites[ruleKey] != newImp {
			doc.Global.ImportRewrites[ruleKey] = newImp
			promotedRewrites++
			needSaveDoc = true
		}
	}

	rev := doc.Revision
	if needSaveDoc {
		newSnap, _, cols, sErr := gitclient.SaveGovernanceConfigForProduct(c.Request.Context(), poolDB(c), productID, doc, opName)
		if sErr != nil {
			if errors.Is(sErr, gitclient.ErrExportTargetConflict) {
				c.JSON(http.StatusConflict, gin.H{
					"err_code":   "EXPORT_TARGET_CONFLICT",
					"error":      sErr.Error(),
					"collisions": cols,
				})
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"error": sErr.Error()})
			return
		}
		if newSnap != nil {
			rev = newSnap.Doc.Revision
		}
	}

	recordAudit(c, "contract_git:promote_auto_fixes", commonModels.AuditLevelP1,
		fmt.Sprintf("管理员 [%s] 固化 R7 修复规则：import_rewrites +%d, manual_owners +%d",
			opName, promotedRewrites, promotedOwners),
		"proto_governance", req.RunID, fmt.Sprintf("rev-%d", rev), snap.Doc.Global.ImportRewrites, doc.Global.ImportRewrites)

	c.JSON(http.StatusOK, gin.H{
		"promoted_import_rewrites": promotedRewrites,
		"promoted_manual_owners":   promotedOwners,
		"governance_revision":      rev,
	})
}
