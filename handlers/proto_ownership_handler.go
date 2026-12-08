package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	commonAudit "code-common/backend/audit"
	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/gitclient"
	"code-contract/internal/server/remediation"
	"code-contract/internal/server/topology"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type reconcileProtoOwnershipReq struct {
	GitRepoIDs []uint64 `json:"git_repo_ids"`
}

type overrideProtoOwnershipReq struct {
	OwnerElementID *uint  `json:"owner_element_id"`
	ResetAuto      bool   `json:"reset_auto"`
	Rationale      string `json:"rationale"`
}

type exemptDuplicateSuppliesReq struct {
	GlobPattern  string   `json:"glob_pattern"`
	LogicalPaths []string `json:"logical_paths"`
}

type remediateDuplicateSuppliesReq struct {
	LogicalPaths     []string `json:"logical_paths"`
	TargetGitRepoIDs []uint64 `json:"target_git_repo_ids"`
}

// ReconcileProtoOwnershipHandler POST /api/proto-ownership/reconcile (AdminOnly + ProductCtx)
func ReconcileProtoOwnershipHandler(c *gin.Context) {
	var req reconcileProtoOwnershipReq
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
			return
		}
	}
	productID := GetProductID(c)
	res, err := topology.ReconcileProtoFileOwnership(c.Request.Context(), models.DB, topology.ReconcileOwnershipOptions{
		ProductID:  productID,
		GitRepoIDs: req.GitRepoIDs,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "归属物化重算失败: " + err.Error()})
		return
	}
	commonAudit.SetAuditContext(
		c, "proto_ownership", "reconcile_ownership", commonModels.AuditLevelP2,
		fmt.Sprintf("产品 #%d 执行 Proto 归属物化重算（处理 %d 份文件）", productID, res.ProcessedCount),
		"proto_ownership", fmt.Sprintf("product:%d", productID), "ProtoOwnershipReconcile",
		nil, res,
	)
	c.JSON(http.StatusOK, res)
}

// GetProtoOwnershipGapsHandler GET /api/proto-ownership/gaps (JWT + ProductCtx)
func GetProtoOwnershipGapsHandler(c *gin.Context) {
	productID := GetProductID(c)
	var subsystemID uint
	if raw := strings.TrimSpace(c.Query("subsystem_id")); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || v == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "subsystem_id 参数无效"})
			return
		}
		subsystemID = uint(v)
	}
	gapReason := strings.ToUpper(strings.TrimSpace(c.Query("gap_reason")))
	if gapReason != "" && gapReason != models.OwnerGapReasonNoRepoModule && gapReason != models.OwnerGapReasonNoSubdir && gapReason != "AMBIGUOUS" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "gap_reason 仅支持 NO_REPO_MODULE、NO_SUBDIR 或 AMBIGUOUS"})
		return
	}

	resp, err := topology.BuildProtoOwnershipGaps(c.Request.Context(), models.DB, topology.ProtoOwnershipGapsQuery{
		ProductID:   productID,
		SubsystemID: subsystemID,
		GapReason:   gapReason,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询归属缺口失败: " + err.Error()})
		return
	}

	format := strings.ToLower(strings.TrimSpace(c.Query("format")))
	if format == "csv" {
		csvBytes, cErr := topology.FormatProtoOwnershipGapsCSV(resp)
		if cErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "导出缺口 CSV 失败: " + cErr.Error()})
			return
		}
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="proto-ownership-gaps-product-%d.csv"`, productID))
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Cache-Control", "no-store")
		c.Data(http.StatusOK, "text/csv; charset=utf-8", csvBytes)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// OverrideProtoFileOwnershipHandler PUT /api/proto-files/:id/ownership (ElementOwnerOrAdmin + ProductCtx)
func OverrideProtoFileOwnershipHandler(c *gin.Context) {
	pfID, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || pfID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Proto 文件 ID 无效"})
		return
	}
	var req overrideProtoOwnershipReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	productID := GetProductID(c)
	var beforePF models.ProtoFile
	if err := models.DB.WithContext(c.Request.Context()).Where("id = ? AND is_deleted = false", pfID).First(&beforePF).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrProtoFileNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	var repo models.GitRepo
	if err := models.DB.WithContext(c.Request.Context()).First(&repo, beforePF.GitRepoID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrProtoFileNotFound.Error()})
		return
	}
	if repo.ProductID == nil || *repo.ProductID != productID {
		c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrProtoFileNotFound.Error()})
		return
	}

	uc := commonAuth.GetUserContext(c)
	if uc == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "未登录或令牌无效"})
		return
	}
	isAdmin := isCurrentUserAdmin(uc)
	if !isAdmin {
		authorized := false
		checkIDs := make([]uint, 0, 3)
		if !req.ResetAuto && req.OwnerElementID != nil && *req.OwnerElementID > 0 {
			checkIDs = append(checkIDs, *req.OwnerElementID)
		}
		if beforePF.OwnerElementID != nil && *beforePF.OwnerElementID > 0 {
			checkIDs = append(checkIDs, *beforePF.OwnerElementID)
		}
		if beforePF.OwnerSubsystemElementID != nil && *beforePF.OwnerSubsystemElementID > 0 {
			checkIDs = append(checkIDs, *beforePF.OwnerSubsystemElementID)
		} else if repo.SubsystemElementID != nil && *repo.SubsystemElementID > 0 {
			checkIDs = append(checkIDs, *repo.SubsystemElementID)
		}
		for _, eid := range checkIDs {
			if topology.IsUserElementStakeholder(models.DB.WithContext(c.Request.Context()), eid, uc.UserID, true) {
				authorized = true
				break
			}
		}
		if !authorized {
			c.JSON(http.StatusForbidden, gin.H{"error": "无权裁决该文件归属（仅限关联模块/子系统负责人或管理员）"})
			return
		}
	}

	updated, err := topology.OverrideProtoFileOwnership(c.Request.Context(), models.DB, topology.OverrideOwnershipInput{
		ProtoFileID:    pfID,
		ProductID:      productID,
		OwnerElementID: req.OwnerElementID,
		ResetAuto:      req.ResetAuto,
		Rationale:      req.Rationale,
		OperatorID:     uc.UserID,
	})
	if err != nil {
		switch {
		case errors.Is(err, topology.ErrProtoFileNotFound), errors.Is(err, topology.ErrElementNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		case errors.Is(err, topology.ErrInvalidOwnershipInput), errors.Is(err, topology.ErrElementTypeInvalid):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return
	}

	commonAudit.SetAuditContext(
		c, "proto_ownership", "override_proto_file_ownership", commonModels.AuditLevelP1,
		fmt.Sprintf("裁决 ProtoFile #%d (%s) 归属 -> %s", updated.ID, updated.FilePath, updated.OwnerMatchStatus),
		"proto_file", fmt.Sprintf("%d", updated.ID), updated.FilePath,
		beforePF, updated,
	)
	c.JSON(http.StatusOK, updated)
}

// ListDuplicateSuppliesHandler GET /api/proto-ownership/duplicate-supplies (JWT + ProductCtx)
func ListDuplicateSuppliesHandler(c *gin.Context) {
	productID := GetProductID(c)
	var identicalPtr *bool
	if raw := strings.TrimSpace(c.Query("content_identical")); raw != "" {
		b, err := strconv.ParseBool(raw)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "content_identical 参数必须为布尔值"})
			return
		}
		identicalPtr = &b
	}
	includeResolved := strings.EqualFold(strings.TrimSpace(c.Query("include_resolved")), "true") || strings.TrimSpace(c.Query("include_resolved")) == "1"

	resp, err := topology.ListDuplicateSupplies(c.Request.Context(), models.DB, topology.DuplicateSupplyQuery{
		ProductID:        productID,
		ContentIdentical: identicalPtr,
		IncludeResolved:  includeResolved,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询重复供给失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, resp)
}

// ExemptDuplicateSuppliesHandler POST /api/proto-ownership/duplicate-supplies/exempt (AdminOnly + ProductCtx)
func ExemptDuplicateSuppliesHandler(c *gin.Context) {
	var req exemptDuplicateSuppliesReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}
	candidates := make([]string, 0, len(req.LogicalPaths)+1)
	if g := strings.TrimSpace(req.GlobPattern); g != "" {
		candidates = append(candidates, g)
	}
	for _, lp := range req.LogicalPaths {
		if t := strings.TrimSpace(lp); t != "" {
			candidates = append(candidates, t)
		}
	}
	if len(candidates) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请提供 glob_pattern 或 logical_paths"})
		return
	}

	productID := GetProductID(c)
	snap, err := gitclient.LoadActiveGovernanceConfigForProduct(c.Request.Context(), models.DB, productID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "加载治理配置失败: " + err.Error()})
		return
	}
	doc := snap.Doc
	eff := doc.Global.EffectiveOwnershipAttribution()

	existingSet := make(map[string]bool, len(eff.ExemptGlobs))
	for _, g := range eff.ExemptGlobs {
		existingSet[strings.TrimSpace(g)] = true
	}
	added := make([]string, 0, len(candidates))
	for _, g := range candidates {
		if !existingSet[g] {
			existingSet[g] = true
			eff.ExemptGlobs = append(eff.ExemptGlobs, g)
			added = append(added, g)
		}
	}
	doc.Global.OwnershipAttribution = &eff

	opName := "system"
	if uc := commonAuth.GetUserContext(c); uc != nil && uc.Username != "" {
		opName = uc.Username
	}
	if _, _, cols, sErr := gitclient.SaveGovernanceConfigForProduct(c.Request.Context(), models.DB, productID, doc, opName); sErr != nil {
		if errors.Is(sErr, gitclient.ErrExportTargetConflict) {
			c.JSON(http.StatusConflict, gin.H{"err_code": "EXPORT_TARGET_CONFLICT", "error": sErr.Error(), "collisions": cols})
			return
		}
		if errors.Is(sErr, gitclient.ErrGovernanceValidation) {
			c.JSON(http.StatusBadRequest, gin.H{"error": sErr.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": sErr.Error()})
		return
	}

	reconcileRes, rErr := topology.ReconcileProtoFileOwnership(c.Request.Context(), models.DB, topology.ReconcileOwnershipOptions{
		ProductID: productID,
	})
	if rErr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "归属重算失败: " + rErr.Error()})
		return
	}

	commonAudit.SetAuditContext(
		c, "proto_ownership", "exempt_duplicate_supply", commonModels.AuditLevelP1,
		fmt.Sprintf("产品 #%d 追加共享基座豁免规则 %v 并重算归属", productID, added),
		"proto_ownership", fmt.Sprintf("product:%d", productID), "OwnershipExemptGlobs",
		nil, gin.H{"added_globs": added, "exempt_globs": eff.ExemptGlobs},
	)
	c.JSON(http.StatusOK, gin.H{
		"added_globs":       added,
		"exempt_globs":      eff.ExemptGlobs,
		"reconcile_summary": reconcileRes,
	})
}

// RemediateDuplicateSuppliesHandler POST /api/proto-ownership/duplicate-supplies/remediate (AdminOnly + ProductCtx)
func RemediateDuplicateSuppliesHandler(c *gin.Context) {
	var req remediateDuplicateSuppliesReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}
	if len(req.LogicalPaths) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "logical_paths 不能为空"})
		return
	}

	productID := GetProductID(c)
	opName := "system"
	if uc := commonAuth.GetUserContext(c); uc != nil && uc.Username != "" {
		opName = uc.Username
	}
	res, err := remediation.GenerateDuplicateSupplyRemediationPlans(c.Request.Context(), models.DB, remediation.DuplicateSupplyRemediationRequest{
		ProductID:        productID,
		LogicalPaths:     req.LogicalPaths,
		TargetGitRepoIDs: req.TargetGitRepoIDs,
		GeneratedBy:      opName,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	planIDs := make([]string, 0, len(res.Plans))
	for _, p := range res.Plans {
		planIDs = append(planIDs, p.PlanID)
	}
	commonAudit.SetAuditContext(
		c, "proto_ownership", "remediate_duplicate_supply", commonModels.AuditLevelP1,
		fmt.Sprintf("产品 #%d 将重复供给路径 %v 转入 ADR-35 整改计划 %v", productID, req.LogicalPaths, planIDs),
		"remediation_plan", strings.Join(planIDs, ","), "DuplicateSupplyRemediation",
		nil, res,
	)
	c.JSON(http.StatusOK, res)
}
