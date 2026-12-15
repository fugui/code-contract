package handlers

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/config"
	"code-contract/internal/server/gitclient"
	"code-contract/internal/server/remediation"
	"code-contract/internal/server/topology"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// GenerateRemediationPlansHandler POST /api/remediation/plans/generate (AdminOnly + ProductCtx)
func GenerateRemediationPlansHandler(c *gin.Context) {
	if poolDB(c) == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库连接未就绪"})
		return
	}
	var req struct {
		Wave               string   `json:"wave"`
		SubsystemElementID *uint    `json:"subsystem_element_id"`
		GitRepoIDs         []uint64 `json:"git_repo_ids"`
		ForceRefresh       bool     `json:"force_refresh"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数格式错误: " + err.Error()})
		return
	}

	productID := GetProductID(c)
	_, operator := currentOperatorName(c)

	if _, syncErr := gitclient.SyncExistingRepoOwnershipFromPlatform(c.Request.Context(), poolDB(c), productID); syncErr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": syncErr.Error()})
		return
	}

	res, err := remediation.GeneratePlans(c.Request.Context(), poolDB(c), remediation.GenerateRequest{
		ProductID:          productID,
		Wave:               req.Wave,
		SubsystemElementID: req.SubsystemElementID,
		GitRepoIDs:         req.GitRepoIDs,
		ForceRefresh:       req.ForceRefresh,
		GeneratedBy:        operator,
		Config:             &config.AppConfig,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	recordAudit(
		c,
		"remediation:generate_plans",
		commonModels.AuditLevelP2,
		fmt.Sprintf(
			"产品 #%d 生成源码整改计划 %d 份（新生成 %d 份、复用 %d 份，候选仓 %d 个，待裁决文件 %d 个、无 Proto %d 个、已合标 %d 个）",
			productID,
			len(res.Plans),
			res.CreatedCount,
			res.ReusedCount,
			res.TotalCandidateRepos,
			len(res.OwnershipGaps),
			res.SkippedNoProtoCount,
			res.SkippedCleanCount,
		),
		"remediation_plan",
		uint64(productID),
		fmt.Sprintf("product-%d", productID),
		nil,
		map[string]any{
			"product_id":             productID,
			"generated_count":        len(res.Plans),
			"total_candidate_repos":  res.TotalCandidateRepos,
			"created_count":          res.CreatedCount,
			"reused_count":           res.ReusedCount,
			"skipped_no_proto_count": res.SkippedNoProtoCount,
			"skipped_clean_count":    res.SkippedCleanCount,
			"ownership_gap_count":    len(res.OwnershipGaps),
		},
	)

	for _, p := range res.Plans {
		if p.Status == models.RemediationStatusDraft {
			_ = remediation.NotifyPlanGenerated(c.Request.Context(), poolDB(c), nil, p)
		}
	}

	c.JSON(http.StatusOK, res)
}

type remediationPlanListItemDTO struct {
	models.RemediationPlan
	CurrentHeadCommitSHA string `json:"current_head_commit_sha"`
	IsBaseCommitStale    bool   `json:"is_base_commit_stale"`
	CanApprove           bool   `json:"can_approve"`
}

// ListRemediationPlansHandler GET /api/remediation/plans (RemediationAuthGuard)
func ListRemediationPlansHandler(c *gin.Context) {
	if poolDB(c) == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库连接未就绪"})
		return
	}
	productID := GetProductID(c)
	isExecutor := isRemediationExecutorRequest(c)

	page, _ := strconv.Atoi(strings.TrimSpace(c.DefaultQuery("page", "1")))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(strings.TrimSpace(c.DefaultQuery("page_size", "25")))
	switch pageSize {
	case 15, 25, 50, 100:
	default:
		pageSize = 25
	}

	q := poolDB(c).WithContext(c.Request.Context()).Model(&models.RemediationPlan{}).Where("product_id = ?", productID)

	if wave := strings.ToUpper(strings.TrimSpace(c.Query("wave"))); wave != "" {
		q = q.Where("wave = ?", wave)
	}
	if subRaw := strings.TrimSpace(c.Query("subsystem_element_id")); subRaw != "" {
		if subID, err := strconv.ParseUint(subRaw, 10, 64); err == nil && subID > 0 {
			q = q.Where("subsystem_element_id = ?", uint(subID))
		}
	}
	if repoRaw := strings.TrimSpace(c.Query("git_repo_id")); repoRaw != "" {
		if rid, err := strconv.ParseUint(repoRaw, 10, 64); err == nil && rid > 0 {
			q = q.Where("git_repo_id = ?", rid)
		}
	}
	if keyword := strings.TrimSpace(c.Query("q")); keyword != "" {
		like := "%" + keyword + "%"
		q = q.Where("(repo_name ILIKE ? OR plan_id ILIKE ? OR subsystem_code ILIKE ?)", like, like, like)
	}

	if riskLevel := strings.ToUpper(strings.TrimSpace(c.Query("risk_level"))); riskLevel != "" {
		switch riskLevel {
		case models.RemediationRiskL1Hygiene:
			q = q.Where("l1_count > 0")
		case models.RemediationRiskL2BuildImpact:
			q = q.Where("l2_count > 0")
		case models.RemediationRiskL3ManualOnly:
			q = q.Where("l3_count > 0")
		}
	}

	rawStatus := strings.TrimSpace(c.Query("status"))
	var statuses []string
	if rawStatus != "" {
		for _, part := range strings.Split(rawStatus, ",") {
			if st := strings.ToUpper(strings.TrimSpace(part)); st != "" {
				statuses = append(statuses, st)
			}
		}
	}
	if isExecutor {
		// 自动化执行器角色仅允许拉取本产品已冻结确认单
		allowed := make([]string, 0, 2)
		if len(statuses) == 0 {
			allowed = []string{models.RemediationStatusApproved, models.RemediationStatusPartiallyApproved}
		} else {
			for _, st := range statuses {
				if st == models.RemediationStatusApproved || st == models.RemediationStatusPartiallyApproved {
					allowed = append(allowed, st)
				}
			}
			if len(allowed) == 0 {
				c.JSON(http.StatusOK, gin.H{
					"items":     []remediationPlanListItemDTO{},
					"total":     0,
					"page":      page,
					"page_size": pageSize,
				})
				return
			}
		}
		q = q.Where("status IN ?", allowed)
	} else if len(statuses) > 0 {
		q = q.Where("status IN ?", statuses)
	}

	var total int64
	if !isExecutor {
		if err := q.Count(&total).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询整改计划总数失败"})
			return
		}
		q = q.Offset((page - 1) * pageSize).Limit(pageSize)
	}
	var plans []models.RemediationPlan
	if err := q.Order("created_at DESC, id DESC").Find(&plans).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询整改计划列表失败"})
		return
	}
	scopes, err := remediation.LoadPlanScopes(c.Request.Context(), poolDB(c), productID, plans)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "校验整改计划归属失败"})
		return
	}
	var uc *commonAuth.UserContext
	var arch *topology.ProductArchSnapshot
	var isAdmin bool
	if !isExecutor {
		uc = commonAuth.GetUserContext(c)
		isAdmin = isCurrentUserAdmin(uc)
		if !isAdmin {
			arch, err = topology.LoadProductArchSnapshot(poolDB(c).WithContext(c.Request.Context()), productID)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "查询责任元素失败"})
				return
			}
		}
	}
	items := make([]remediationPlanListItemDTO, 0, min(pageSize, len(plans)))
	for _, p := range plans {
		scope := scopes[p.GitRepoID]
		headSHA := scope.HeadSHA
		stale := !scope.Matches(p, false)
		if isExecutor {
			if stale {
				continue
			}
			total++
			if total <= int64(page-1)*int64(pageSize) || len(items) >= pageSize {
				continue
			}
		}
		canApprove := false
		if !isExecutor && uc != nil && !stale {
			canApprove = isAdmin
			if !isAdmin {
				owner := arch.EffectiveOwnerID(p.ResponsibilityElementID)
				canApprove = owner != nil && *owner == uc.UserID
			}
		}
		items = append(items, remediationPlanListItemDTO{
			RemediationPlan:      p,
			CurrentHeadCommitSHA: headSHA,
			IsBaseCommitStale:    stale,
			CanApprove:           canApprove,
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// GetRemediationPlanHandler GET /api/remediation/plans/:plan_id (RemediationAuthGuard)
func GetRemediationPlanHandler(c *gin.Context) {
	if poolDB(c) == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库连接未就绪"})
		return
	}
	productID := GetProductID(c)
	planID := strings.TrimSpace(c.Param("plan_id"))
	isExecutor := isRemediationExecutorRequest(c)

	planRec, dto, err := remediation.BuildPlanV1FromDB(c.Request.Context(), poolDB(c), productID, planID)
	if err != nil {
		if errors.Is(err, remediation.ErrPlanNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取整改计划失败: " + err.Error()})
		return
	}

	if isExecutor && planRec.Status != models.RemediationStatusApproved && planRec.Status != models.RemediationStatusPartiallyApproved {
		c.JSON(http.StatusForbidden, gin.H{"error": "自动化修复凭据仅允许拉取已冻结（APPROVED / PARTIALLY_APPROVED）确认单"})
		return
	}
	scopes, err := remediation.LoadPlanScopes(c.Request.Context(), poolDB(c), productID, []models.RemediationPlan{*planRec})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "校验整改计划归属失败"})
		return
	}
	scope := scopes[planRec.GitRepoID]
	stale := !scope.Matches(*planRec, false)
	if stale && isExecutor {
		c.JSON(http.StatusConflict, gin.H{"error": remediation.ErrPlanStale.Error(), "code": "PLAN_STALE"})
		return
	}

	format := strings.ToLower(strings.TrimSpace(c.Query("format")))
	if format == "markdown" || format == "md" {
		md := remediation.ExportPlanMarkdown(*dto)
		c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", planRec.PlanID+".md"))
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Cache-Control", "no-store")
		c.Data(http.StatusOK, "text/markdown; charset=utf-8", []byte(md))
		return
	}

	// 自动化脚本拉取时返回纯净严格的 RemediationPlan v1 契约 JSON
	if isExecutor {
		c.JSON(http.StatusOK, dto)
		return
	}

	// 控制面 JWT 查询补充实时核销映射、执行回执历史、基线漂移与审批权标记（不污染冻结快照字段）
	var executions []models.RemediationExecution
	_ = poolDB(c).WithContext(c.Request.Context()).
		Where("plan_record_id = ?", planRec.ID).
		Order("created_at DESC, id DESC").
		Find(&executions).Error

	var dbItems []models.RemediationItem
	_ = poolDB(c).WithContext(c.Request.Context()).
		Select("item_id, verify_status").
		Where("plan_record_id = ?", planRec.ID).
		Find(&dbItems).Error
	verifyMap := make(map[string]string, len(dbItems))
	for _, it := range dbItems {
		verifyMap[it.ItemID] = it.VerifyStatus
	}

	headSHA := scope.HeadSHA
	uc := commonAuth.GetUserContext(c)
	canApprove := false
	if uc != nil {
		canApprove = isCurrentUserAdmin(uc) || isUserRepoRemediationOwner(poolDB(c).WithContext(c.Request.Context()), productID, *planRec, uc.UserID)
	}

	c.JSON(http.StatusOK, gin.H{
		"schema_version":            dto.SchemaVersion,
		"product_id":                dto.ProductID,
		"plan_id":                   dto.PlanID,
		"plan_version":              dto.PlanVersion,
		"responsibility_element_id": planRec.ResponsibilityElementID,
		"wave":                      dto.Wave,
		"status":                    dto.Status,
		"checksum_sha256":           dto.ChecksumSHA256,
		"generated_at":              dto.GeneratedAt,
		"confirmed_at":              dto.ConfirmedAt,
		"confirmed_by":              dto.ConfirmedBy,
		"expires_at":                dto.ExpiresAt,
		"repo":                      dto.Repo,
		"policy":                    dto.Policy,
		"summary":                   dto.Summary,
		"file_targets":              dto.FileTargets,
		"items":                     dto.Items,
		"manual_findings":           remediation.LocalizeManualFindingsZH(dto.ManualFindings),
		"executions":                executions,
		"item_verify_statuses":      verifyMap,
		"verified_count":            planRec.VerifiedCount,
		"current_head_commit_sha":   headSHA,
		"is_base_commit_stale":      stale,
		"can_approve":               canApprove && !stale,
	})
}

// UpdateRemediationDecisionsHandler POST /api/remediation/plans/:plan_id/decisions (OwnerOrAdmin + ProductCtx)
func UpdateRemediationDecisionsHandler(c *gin.Context) {
	if poolDB(c) == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库连接未就绪"})
		return
	}
	productID := GetProductID(c)
	planID := strings.TrimSpace(c.Param("plan_id"))

	var plan models.RemediationPlan
	if err := poolDB(c).WithContext(c.Request.Context()).Where("plan_id = ? AND product_id = ?", planID, productID).First(&plan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": remediation.ErrPlanNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询整改计划失败"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	if uc == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "未提供有效认证凭据"})
		return
	}
	isAdmin := isCurrentUserAdmin(uc)
	isOwner := isUserRepoRemediationOwner(poolDB(c).WithContext(c.Request.Context()), productID, plan, uc.UserID)
	if !isAdmin && !isOwner {
		c.JSON(http.StatusForbidden, gin.H{"error": "权限不足：仅计划责任元素的负责人或管理员可审阅该仓整改建议"})
		return
	}

	var req struct {
		Decisions []remediation.DecisionInput `json:"decisions" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求载荷格式错误: " + err.Error()})
		return
	}

	_, operator := currentOperatorName(c)
	adminOnly := isAdmin && !isOwner
	updated, err := remediation.UpdateDecisions(c.Request.Context(), poolDB(c), productID, planID, operator, adminOnly, req.Decisions)
	if err != nil {
		switch {
		case errors.Is(err, remediation.ErrPlanStale):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "PLAN_STALE"})
		case errors.Is(err, remediation.ErrPlanNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		case errors.Is(err, remediation.ErrPlanFrozen):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "PLAN_FROZEN"})
		case errors.Is(err, remediation.ErrAdminCannotApproveL2):
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		case errors.Is(err, remediation.ErrRejectReasonEmpty), errors.Is(err, remediation.ErrInvalidDecision):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		}
		return
	}

	recordAudit(
		c,
		"remediation:update_decisions",
		commonModels.AuditLevelP2,
		fmt.Sprintf("更新源码整改计划 [%s] 审阅结论 (%d 项)", planID, len(req.Decisions)),
		"remediation_plan",
		updated.ID,
		updated.PlanID,
		nil,
		map[string]any{
			"plan_id":                 updated.PlanID,
			"approved_auto_fix_count": updated.ApprovedAutoFixCount,
			"rejected_count":          updated.RejectedCount,
			"deferred_count":          updated.DeferredCount,
		},
	)

	c.JSON(http.StatusOK, updated)
}

// ConfirmRemediationPlanHandler POST /api/remediation/plans/:plan_id/confirm (OwnerOrAdmin + ProductCtx)
func ConfirmRemediationPlanHandler(c *gin.Context) {
	if poolDB(c) == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库连接未就绪"})
		return
	}
	productID := GetProductID(c)
	planID := strings.TrimSpace(c.Param("plan_id"))

	var plan models.RemediationPlan
	if err := poolDB(c).WithContext(c.Request.Context()).Where("plan_id = ? AND product_id = ?", planID, productID).First(&plan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": remediation.ErrPlanNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询整改计划失败"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	if uc == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "未提供有效认证凭据"})
		return
	}
	isAdmin := isCurrentUserAdmin(uc)
	isOwner := isUserRepoRemediationOwner(poolDB(c).WithContext(c.Request.Context()), productID, plan, uc.UserID)
	if !isAdmin && !isOwner {
		c.JSON(http.StatusForbidden, gin.H{"error": "权限不足：仅计划责任元素的负责人或管理员可确认冻结整改方案"})
		return
	}

	uid, operator := currentOperatorName(c)
	confirmedPlan, snapshot, err := remediation.ConfirmPlan(c.Request.Context(), poolDB(c), &config.AppConfig, productID, planID, operator, uid)
	if err != nil {
		switch {
		case errors.Is(err, remediation.ErrPlanStale):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "PLAN_STALE"})
		case errors.Is(err, remediation.ErrPlanNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		case errors.Is(err, remediation.ErrPlanFrozen):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "PLAN_FROZEN"})
		case errors.Is(err, remediation.ErrPlanNoApprovedItems):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "冻结整改方案失败: " + err.Error()})
		}
		return
	}

	recordAudit(
		c,
		"remediation:confirm_plan",
		commonModels.AuditLevelP1,
		fmt.Sprintf("确认并冻结源码整改计划 [%s]（状态 %s，批准 %d 项）", confirmedPlan.PlanID, confirmedPlan.Status, confirmedPlan.ApprovedAutoFixCount),
		"remediation_plan",
		confirmedPlan.ID,
		confirmedPlan.PlanID,
		nil,
		map[string]any{
			"plan_id":         confirmedPlan.PlanID,
			"status":          confirmedPlan.Status,
			"checksum_sha256": confirmedPlan.ChecksumSHA256,
		},
	)

	c.JSON(http.StatusOK, snapshot)
}

// ReportRemediationExecutionHandler POST /api/remediation/plans/:plan_id/executions (RemediationAuthGuard: executor or Admin)
func ReportRemediationExecutionHandler(c *gin.Context) {
	if poolDB(c) == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库连接未就绪"})
		return
	}
	isExecutor := isRemediationExecutorRequest(c)
	if !isExecutor {
		uc := commonAuth.GetUserContext(c)
		if uc == nil || !isCurrentUserAdmin(uc) {
			c.JSON(http.StatusForbidden, gin.H{"error": "权限不足：仅自动化修复凭据 (X-Remediation-Token) 或管理员可回传 ExecutionReport"})
			return
		}
	}

	productID := GetProductID(c)
	planID := strings.TrimSpace(c.Param("plan_id"))

	var report remediation.ExecutionReportV1
	if err := c.ShouldBindJSON(&report); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ExecutionReport v1 JSON 格式错误: " + err.Error()})
		return
	}

	res, err := remediation.RecordExecution(c.Request.Context(), poolDB(c), productID, planID, report)
	if err != nil {
		switch {
		case errors.Is(err, remediation.ErrPlanStale):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "PLAN_STALE"})
		case errors.Is(err, remediation.ErrPlanNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		case errors.Is(err, remediation.ErrPlanFrozen):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "PLAN_FROZEN"})
		case errors.Is(err, remediation.ErrInvalidExecReport):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "记录执行回执失败: " + err.Error()})
		}
		return
	}

	recordAudit(
		c,
		"remediation:record_execution",
		commonModels.AuditLevelP2,
		fmt.Sprintf("接收源码整改执行回执 [%s]（Plan %s，状态 %s）", res.Execution.ExecutionID, res.Plan.PlanID, res.Execution.Status),
		"remediation_plan",
		res.Plan.ID,
		res.Plan.PlanID,
		nil,
		map[string]any{
			"execution_id": res.Execution.ExecutionID,
			"status":       res.Execution.Status,
			"mr_url":       res.Execution.MRURL,
			"idempotent":   res.Idempotent,
		},
	)

	if res.AutoVerified && res.Plan != nil {
		_ = remediation.NotifyPlanVerified(c.Request.Context(), poolDB(c), nil, *res.Plan)
	}

	c.JSON(http.StatusOK, res)
}
