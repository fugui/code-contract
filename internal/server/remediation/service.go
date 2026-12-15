package remediation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"code-contract/config"
	"code-contract/models"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// DecisionInput 单条审批动作及可选豁免沉淀选项。
type DecisionInput struct {
	ItemID        string `json:"item_id"`
	Decision      string `json:"decision"`
	RejectReason  string `json:"reject_reason,omitempty"`
	AddRepoExempt bool   `json:"add_repo_exempt,omitempty"`
	ExemptScope   string `json:"exempt_scope,omitempty"` // FILE | RULE（默认 FILE）
}

// UpdateDecisions 批量或逐条更新计划条目审批结论；若 add_repo_exempt=true 则持久化回写至 RepoNormalizeConfig。
// adminOnly 为 true 时表示调用方仅具备平台管理员权限而非业务仓负责人，禁止代批 L2 构建风险项。
func UpdateDecisions(
	ctx context.Context,
	db *gorm.DB,
	productID uint,
	planID string,
	operator string,
	adminOnly bool,
	inputs []DecisionInput,
) (*models.RemediationPlan, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if len(inputs) == 0 {
		return nil, errors.New("decisions 不能为空")
	}

	var plan models.RemediationPlan
	if err := db.WithContext(ctx).Where("plan_id = ? AND product_id = ?", planID, productID).First(&plan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrPlanNotFound
		}
		return nil, err
	}
	if plan.Status != models.RemediationStatusDraft && plan.Status != models.RemediationStatusInReview {
		return nil, ErrPlanFrozen
	}

	var items []models.RemediationItem
	if err := db.WithContext(ctx).Where("plan_record_id = ?", plan.ID).Order("apply_order ASC, id ASC").Find(&items).Error; err != nil {
		return nil, err
	}
	itemByID := make(map[string]*models.RemediationItem, len(items))
	for i := range items {
		itemByID[items[i].ItemID] = &items[i]
	}

	now := time.Now().UTC()
	exemptFilesToAdd := make([]string, 0)
	exemptRulesToAdd := make([]string, 0)

	for _, in := range inputs {
		it, ok := itemByID[strings.TrimSpace(in.ItemID)]
		if !ok {
			return nil, fmt.Errorf("条目 %q 不存在", in.ItemID)
		}
		dec := strings.ToUpper(strings.TrimSpace(in.Decision))
		switch dec {
		case models.RemediationDecisionApproved, models.RemediationDecisionRejected, models.RemediationDecisionDeferred, models.RemediationDecisionPending:
		default:
			return nil, ErrInvalidDecision
		}
		if dec == models.RemediationDecisionApproved && adminOnly && it.RiskLevel == models.RemediationRiskL2BuildImpact {
			// ADR-35 §3.2 禁止管理员越权代批 L2 构建风险项（需业务 Owner 审批）
			return nil, ErrAdminCannotApproveL2
		}
		reason := strings.TrimSpace(in.RejectReason)
		if dec == models.RemediationDecisionRejected && reason == "" {
			return nil, ErrRejectReasonEmpty
		}
		it.Decision = dec
		it.DecisionBy = operator
		it.DecisionAt = &now
		if dec == models.RemediationDecisionRejected {
			it.RejectReason = reason
		} else {
			it.RejectReason = ""
		}

		if dec == models.RemediationDecisionRejected && in.AddRepoExempt {
			scope := strings.ToUpper(strings.TrimSpace(in.ExemptScope))
			if scope == "RULE" {
				exemptRulesToAdd = append(exemptRulesToAdd, it.RuleID)
			} else {
				exemptFilesToAdd = append(exemptFilesToAdd, it.FilePath)
			}
		}
	}

	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := ValidatePlanScope(ctx, tx, plan, false); err != nil {
			return err
		}
		for i := range items {
			if err := tx.Model(&models.RemediationItem{}).
				Where("id = ?", items[i].ID).
				Updates(map[string]any{
					"decision":      items[i].Decision,
					"decision_by":   items[i].DecisionBy,
					"decision_at":   items[i].DecisionAt,
					"reject_reason": items[i].RejectReason,
				}).Error; err != nil {
				return err
			}
		}

		approvedCnt, rejectedCnt, deferredCnt := 0, 0, 0
		for _, it := range items {
			switch it.Decision {
			case models.RemediationDecisionApproved:
				if it.AutoFixable {
					approvedCnt++
				}
			case models.RemediationDecisionRejected:
				rejectedCnt++
			case models.RemediationDecisionDeferred:
				deferredCnt++
			}
		}
		nextStatus := models.RemediationStatusInReview
		if approvedCnt == 0 && rejectedCnt == 0 && deferredCnt == 0 {
			nextStatus = models.RemediationStatusDraft
		}

		if err := tx.Model(&models.RemediationPlan{}).
			Where("id = ?", plan.ID).
			Updates(map[string]any{
				"status":                  nextStatus,
				"approved_auto_fix_count": approvedCnt,
				"rejected_count":          rejectedCnt,
				"deferred_count":          deferredCnt,
			}).Error; err != nil {
			return err
		}
		plan.Status = nextStatus
		plan.ApprovedAutoFixCount = approvedCnt
		plan.RejectedCount = rejectedCnt
		plan.DeferredCount = deferredCnt

		if len(exemptFilesToAdd) > 0 || len(exemptRulesToAdd) > 0 {
			if aErr := appendRepoExemptions(tx, plan.GitRepoID, exemptFilesToAdd, exemptRulesToAdd); aErr != nil {
				return aErr
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &plan, nil
}

func appendRepoExemptions(tx *gorm.DB, gitRepoID uint64, files []string, rules []string) error {
	var repo models.GitRepo
	if err := tx.First(&repo, gitRepoID).Error; err != nil {
		return err
	}
	cfg := map[string]any{}
	if len(repo.RepoNormalizeConfigJSON) > 0 {
		_ = json.Unmarshal(repo.RepoNormalizeConfigJSON, &cfg)
	}
	mergeUnique := func(key string, additions []string) {
		if len(additions) == 0 {
			return
		}
		seen := make(map[string]struct{})
		var existing []string
		if raw, ok := cfg[key]; ok {
			if arr, ok := raw.([]any); ok {
				for _, item := range arr {
					if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
						seen[s] = struct{}{}
						existing = append(existing, s)
					}
				}
			}
		}
		for _, add := range additions {
			t := strings.TrimSpace(add)
			if t == "" {
				continue
			}
			if _, ok := seen[t]; !ok {
				seen[t] = struct{}{}
				existing = append(existing, t)
			}
		}
		cfg[key] = existing
	}

	mergeUnique("exempt_files", files)
	mergeUnique("disabled_rules", rules)
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return tx.Model(&models.GitRepo{}).
		Where("id = ?", gitRepoID).
		Update("repo_normalize_config_json", datatypes.JSON(encoded)).Error
}

// ConfirmPlan 校验审批状态、按已批准子集重算各文件 expected_final_blob_sha 并冻结生成不可变 RemediationPlan v1。
func ConfirmPlan(
	ctx context.Context,
	db *gorm.DB,
	cfg *config.Config,
	productID uint,
	planID string,
	operator string,
	operatorID uint,
) (*models.RemediationPlan, *RemediationPlanV1, error) {
	if db == nil {
		return nil, nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var plan models.RemediationPlan
	if err := db.WithContext(ctx).Where("plan_id = ? AND product_id = ?", planID, productID).First(&plan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrPlanNotFound
		}
		return nil, nil, err
	}
	if plan.Status != models.RemediationStatusDraft && plan.Status != models.RemediationStatusInReview {
		return nil, nil, ErrPlanFrozen
	}

	if err := ValidatePlanScope(ctx, db, plan, false); err != nil {
		return nil, nil, err
	}
	var items []models.RemediationItem
	if err := db.WithContext(ctx).Where("plan_record_id = ?", plan.ID).Order("file_path ASC, apply_order ASC, id ASC").Find(&items).Error; err != nil {
		return nil, nil, err
	}

	approvedCount, rejectedCount, deferredCount := 0, 0, 0
	for _, it := range items {
		switch it.Decision {
		case models.RemediationDecisionApproved:
			if it.AutoFixable {
				approvedCount++
			}
		case models.RemediationDecisionRejected:
			rejectedCount++
		case models.RemediationDecisionDeferred:
			deferredCount++
		}
	}
	if approvedCount == 0 {
		return nil, nil, ErrPlanNoApprovedItems
	}

	var repo models.GitRepo
	if err := db.WithContext(ctx).First(&repo, plan.GitRepoID).Error; err != nil {
		return nil, nil, err
	}
	protosDir := resolveProductProtosDir(cfg, productID, models.PoolID(db))
	rawFiles, _, err := LoadRepoRawProtoFiles(ctx, db, protosDir, repo, nil)
	if err != nil {
		return nil, nil, err
	}

	updatedItems, fileTargets, err := RecomputeApprovedItemsAndTargets(rawFiles, items)
	if err != nil {
		return nil, nil, err
	}

	frozenStatus := models.RemediationStatusApproved
	if approvedCount < len(items) {
		frozenStatus = models.RemediationStatusPartiallyApproved
	}

	now := time.Now().UTC()
	expiresAt := now.Add(DefaultPlanExpiryDays * 24 * time.Hour)

	plan.Status = frozenStatus
	plan.ConfirmedBy = operator
	plan.ConfirmedByUserID = operatorID
	plan.ConfirmedAt = &now
	plan.ExpiresAt = expiresAt
	plan.ApprovedAutoFixCount = approvedCount
	plan.RejectedCount = rejectedCount
	plan.DeferredCount = deferredCount

	snapshot := buildPlanV1Payload(plan, updatedItems, fileTargets)
	snapshot.ChecksumSHA256 = computePlanChecksum(snapshot)
	plan.ChecksumSHA256 = snapshot.ChecksumSHA256

	ftBytes, _ := json.Marshal(fileTargets)
	if len(fileTargets) == 0 {
		ftBytes = []byte("[]")
	}
	snapBytes, _ := json.Marshal(snapshot)

	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, it := range updatedItems {
			if uErr := tx.Model(&models.RemediationItem{}).
				Where("id = ?", it.ID).
				Updates(map[string]any{
					"patch_format": it.PatchFormat,
					"unified_diff": it.UnifiedDiff,
					"rule_op_json": it.RuleOpJSON,
					"line_start":   it.LineStart,
					"line_end":     it.LineEnd,
				}).Error; uErr != nil {
				return uErr
			}
		}
		return tx.Model(&models.RemediationPlan{}).
			Where("id = ?", plan.ID).
			Updates(map[string]any{
				"status":                  plan.Status,
				"confirmed_by":            plan.ConfirmedBy,
				"confirmed_by_user_id":    plan.ConfirmedByUserID,
				"confirmed_at":            plan.ConfirmedAt,
				"expires_at":              plan.ExpiresAt,
				"approved_auto_fix_count": plan.ApprovedAutoFixCount,
				"rejected_count":          plan.RejectedCount,
				"deferred_count":          plan.DeferredCount,
				"checksum_sha256":         plan.ChecksumSHA256,
				"file_targets_json":       datatypes.JSON(ftBytes),
				"plan_snapshot_json":      datatypes.JSON(snapBytes),
			}).Error
	})
	if err != nil {
		return nil, nil, err
	}
	plan.FileTargetsJSON = datatypes.JSON(ftBytes)
	plan.PlanSnapshotJSON = datatypes.JSON(snapBytes)
	return &plan, &snapshot, nil
}

// BuildPlanV1FromDB 从数据库拼装当前计划对应的 RemediationPlanV1 视图（冻结计划直接返回冻结快照保证 100% 一致）。
func BuildPlanV1FromDB(ctx context.Context, db *gorm.DB, productID uint, planID string) (*models.RemediationPlan, *RemediationPlanV1, error) {
	var plan models.RemediationPlan
	if err := db.WithContext(ctx).Where("plan_id = ? AND product_id = ?", planID, productID).First(&plan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrPlanNotFound
		}
		return nil, nil, err
	}

	if (plan.Status == models.RemediationStatusApproved ||
		plan.Status == models.RemediationStatusPartiallyApproved ||
		plan.Status == models.RemediationStatusVerified ||
		plan.Status == models.RemediationStatusExpired) && len(plan.PlanSnapshotJSON) > 2 {
		var snap RemediationPlanV1
		if err := json.Unmarshal(plan.PlanSnapshotJSON, &snap); err == nil && snap.PlanID == plan.PlanID {
			snap.Status = plan.Status
			return &plan, &snap, nil
		}
	}

	var items []models.RemediationItem
	if err := db.WithContext(ctx).Where("plan_record_id = ?", plan.ID).Order("file_path ASC, apply_order ASC, id ASC").Find(&items).Error; err != nil {
		return nil, nil, err
	}
	var targets []FileTarget
	if len(plan.FileTargetsJSON) > 0 {
		_ = json.Unmarshal(plan.FileTargetsJSON, &targets)
	}
	if targets == nil {
		targets = []FileTarget{}
	}
	dto := buildPlanV1Payload(plan, items, targets)
	return &plan, &dto, nil
}

func buildPlanV1Payload(plan models.RemediationPlan, items []models.RemediationItem, fileTargets []FileTarget) RemediationPlanV1 {
	var policy PlanPolicy
	_ = json.Unmarshal(plan.PolicyJSON, &policy)
	if policy.BranchPrefix == "" {
		policy.BranchPrefix = DefaultBranchPrefix
	}
	if policy.DriftAbortRatio <= 0 {
		policy.DriftAbortRatio = DefaultDriftAbortRatio
	}

	var manualFindings []ManualFindingDTO
	_ = json.Unmarshal(plan.ManualFindingsJSON, &manualFindings)
	manualFindings = LocalizeManualFindingsZH(manualFindings)

	var subID uint
	if plan.SubsystemElementID != nil {
		subID = *plan.SubsystemElementID
	}

	dtoItems := make([]ChangeItemDTO, 0, len(items))
	for _, it := range items {
		var ro *RuleOp
		if it.PatchFormat == models.RemediationPatchRuleOp && len(it.RuleOpJSON) > 2 {
			var parsed RuleOp
			if err := json.Unmarshal(it.RuleOpJSON, &parsed); err == nil && parsed.Op != "" {
				ro = &parsed
			}
		}
		dtoItems = append(dtoItems, ChangeItemDTO{
			ItemID:       it.ItemID,
			RuleID:       it.RuleID,
			RiskLevel:    it.RiskLevel,
			AutoFixable:  it.AutoFixable,
			FilePath:     it.FilePath,
			FileBlobSHA:  it.FileBlobSHA,
			ApplyOrder:   it.ApplyOrder,
			LineRange:    &LineRange{Start: it.LineStart, End: it.LineEnd},
			Reason:       it.Reason,
			PatchFormat:  it.PatchFormat,
			UnifiedDiff:  it.UnifiedDiff,
			RuleOp:       ro,
			Decision:     it.Decision,
			DecisionBy:   it.DecisionBy,
			DecisionAt:   it.DecisionAt,
			RejectReason: it.RejectReason,
			VerifyStatus: it.VerifyStatus,
		})
	}

	if fileTargets == nil {
		fileTargets = []FileTarget{}
	}

	return RemediationPlanV1{
		SchemaVersion:  PlanSchemaVersion,
		ProductID:      plan.ProductID,
		PlanID:         plan.PlanID,
		PlanVersion:    plan.PlanVersion,
		Wave:           plan.Wave,
		Status:         plan.Status,
		ChecksumSHA256: plan.ChecksumSHA256,
		GeneratedAt:    plan.GeneratedAt,
		ConfirmedAt:    plan.ConfirmedAt,
		ConfirmedBy:    plan.ConfirmedBy,
		ExpiresAt:      plan.ExpiresAt,
		Repo: PlanRepoMeta{
			PlatformRepoID:     plan.PlatformRepoID,
			Name:               plan.RepoName,
			ProductID:          plan.ProductID,
			ProductCode:        plan.ProductCode,
			SubsystemElementID: subID, ResponsibilityElementID: plan.ResponsibilityElementID,
			SubsystemCode: plan.SubsystemCode,
			GitURL:        plan.RepoGitURL,
			TargetBranch:  plan.TargetBranch,
			BaseCommitSHA: plan.BaseCommitSHA,
		},
		Policy: policy,
		Summary: PlanSummary{
			TotalItems:           len(items),
			ApprovedAutoFixCount: plan.ApprovedAutoFixCount,
			RejectedCount:        plan.RejectedCount,
			ManualOnlyCount:      plan.ManualOnlyCount,
		},
		FileTargets:    fileTargets,
		Items:          dtoItems,
		ManualFindings: manualFindings,
	}
}

// RecordExecutionResult 返回执行回执写入结果及幂等命中标识。
type RecordExecutionResult struct {
	Plan         *models.RemediationPlan      `json:"plan"`
	Execution    *models.RemediationExecution `json:"execution"`
	Idempotent   bool                         `json:"idempotent"`
	AutoVerified bool                         `json:"auto_verified"`
}

// RecordExecution 幂等接收外部脚本回传的 ExecutionReport v1 并更新明细状态（含跨产品 IDOR 防护）。
func RecordExecution(
	ctx context.Context,
	db *gorm.DB,
	productID uint,
	pathPlanID string,
	report ExecutionReportV1,
) (*RecordExecutionResult, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(report.SchemaVersion) != ExecutionSchemaVersion ||
		strings.TrimSpace(report.ExecutionID) == "" ||
		strings.TrimSpace(report.PlanID) == "" {
		return nil, ErrInvalidExecReport
	}
	if pathPlanID != "" && report.PlanID != pathPlanID {
		return nil, fmt.Errorf("%w: report.plan_id 与路径参数不一致", ErrInvalidExecReport)
	}
	switch report.Status {
	case models.RemediationExecMRCreated,
		models.RemediationExecNoOpCompliant,
		models.RemediationExecAbortedDrift,
		models.RemediationExecAbortedExpired,
		models.RemediationExecFailed:
	default:
		return nil, fmt.Errorf("%w: 非法 status=%s", ErrInvalidExecReport, report.Status)
	}

	var plan models.RemediationPlan
	if err := db.WithContext(ctx).Where("plan_id = ?", report.PlanID).First(&plan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrPlanNotFound
		}
		return nil, err
	}
	if plan.ProductID != productID {
		// 严格跨产品 IDOR 熔断
		return nil, ErrPlanNotFound
	}

	if report.PlanVersion != plan.PlanVersion {
		return nil, fmt.Errorf("%w: 计划版本不匹配", ErrInvalidExecReport)
	}
	// 按 (plan_id, execution_id) 幂等去重
	var existing models.RemediationExecution
	if err := db.WithContext(ctx).
		Where("plan_id = ? AND execution_id = ?", plan.PlanID, report.ExecutionID).
		First(&existing).Error; err == nil {
		return &RecordExecutionResult{
			Plan:       &plan,
			Execution:  &existing,
			Idempotent: true,
		}, nil
	}

	reportBytes, _ := json.Marshal(report)
	if plan.Status != models.RemediationStatusApproved && plan.Status != models.RemediationStatusPartiallyApproved {
		return nil, ErrPlanFrozen
	}
	if err := ValidatePlanScope(ctx, db, plan, false); err != nil {
		return nil, err
	}
	var items []models.RemediationItem
	if err := db.WithContext(ctx).Select("item_id,file_path").Where("plan_record_id = ?", plan.ID).Find(&items).Error; err != nil {
		return nil, err
	}
	paths := make(map[string]string, len(items))
	for _, item := range items {
		paths[item.ItemID] = item.FilePath
	}
	for _, result := range report.ItemResults {
		if path, ok := paths[result.ItemID]; !ok || path != result.FilePath {
			return nil, fmt.Errorf("%w: 回执条目或文件不属于本计划", ErrInvalidExecReport)
		}
		delete(paths, result.ItemID)
	}
	execRec := models.RemediationExecution{
		PlanRecordID:          plan.ID,
		PlanID:                plan.PlanID,
		ExecutionID:           report.ExecutionID,
		PlanVersion:           report.PlanVersion,
		ExecutorName:          strings.TrimSpace(report.Executor.Name),
		ExecutorVersion:       strings.TrimSpace(report.Executor.Version),
		ExecutorRunURL:        strings.TrimSpace(report.Executor.RunURL),
		Status:                report.Status,
		HeadCommitSHAAtRun:    strings.TrimSpace(report.HeadCommitSHAAtRun),
		GitBranch:             strings.TrimSpace(report.GitBranch),
		CommitSHA:             strings.TrimSpace(report.CommitSHA),
		MRURL:                 strings.TrimSpace(report.MRURL),
		MRID:                  strings.TrimSpace(report.MRID),
		AppliedCount:          report.Summary.Applied,
		AlreadyCompliantCount: report.Summary.AlreadyCompliant,
		SkippedDriftCount:     report.Summary.SkippedDrift,
		FailedCount:           report.Summary.Failed,
		StartedAt:             report.StartedAt,
		FinishedAt:            report.FinishedAt,
		ReportJSON:            datatypes.JSON(reportBytes),
	}

	autoVerified := false
	now := time.Now().UTC()

	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&execRec).Error; err != nil {
			return err
		}

		for _, ir := range report.ItemResults {
			vs := strings.ToUpper(strings.TrimSpace(ir.Status))
			switch vs {
			case models.RemediationVerifyApplied,
				models.RemediationVerifyAlreadyCompliant,
				models.RemediationVerifySkippedDrift,
				models.RemediationVerifySkippedNotApproved,
				models.RemediationVerifyFailedChecksumMismatch,
				models.RemediationVerifyFailedSyntaxCheck:
			default:
				continue
			}
			updates := map[string]any{"verify_status": vs}
			if vs == models.RemediationVerifyAlreadyCompliant {
				updates["verify_status"] = models.RemediationVerifyVerified
				updates["verified_commit_sha"] = report.HeadCommitSHAAtRun
				updates["verified_at"] = now
			}
			if err := tx.Model(&models.RemediationItem{}).
				Where("plan_record_id = ? AND item_id = ?", plan.ID, ir.ItemID).
				Updates(updates).Error; err != nil {
				return err
			}
		}

		planUpdates := map[string]any{
			"latest_execution_status": report.Status,
			"latest_mr_url":           execRec.MRURL,
			"latest_mr_id":            execRec.MRID,
			"latest_git_branch":       execRec.GitBranch,
		}
		var verifiedCnt int64
		if vErr := tx.Model(&models.RemediationItem{}).
			Where("plan_record_id = ? AND verify_status = ?", plan.ID, models.RemediationVerifyVerified).
			Count(&verifiedCnt).Error; vErr == nil {
			planUpdates["verified_count"] = int(verifiedCnt)
			plan.VerifiedCount = int(verifiedCnt)
		}

		if report.Status == models.RemediationExecAbortedExpired &&
			(plan.Status == models.RemediationStatusApproved || plan.Status == models.RemediationStatusPartiallyApproved) {
			planUpdates["status"] = models.RemediationStatusExpired
			plan.Status = models.RemediationStatusExpired
		} else if report.Status == models.RemediationExecNoOpCompliant &&
			(plan.Status == models.RemediationStatusApproved || plan.Status == models.RemediationStatusPartiallyApproved) {
			var pendingApproved int64
			if cErr := tx.Model(&models.RemediationItem{}).
				Where("plan_record_id = ? AND decision = ? AND auto_fixable = true AND verify_status <> ?",
					plan.ID, models.RemediationDecisionApproved, models.RemediationVerifyVerified).
				Count(&pendingApproved).Error; cErr == nil && pendingApproved == 0 {
				planUpdates["status"] = models.RemediationStatusVerified
				plan.Status = models.RemediationStatusVerified
				autoVerified = true
			}
		}

		plan.LatestExecutionStatus = execRec.Status
		plan.LatestMRURL = execRec.MRURL
		plan.LatestMRID = execRec.MRID
		plan.LatestGitBranch = execRec.GitBranch

		return tx.Model(&models.RemediationPlan{}).Where("id = ?", plan.ID).Updates(planUpdates).Error
	})
	if err != nil {
		return nil, err
	}

	return &RecordExecutionResult{
		Plan:         &plan,
		Execution:    &execRec,
		Idempotent:   false,
		AutoVerified: autoVerified,
	}, nil
}

// ExportPlanMarkdown 导出单仓可读 Markdown 审阅报告（ADR-35 §3.2 离线审阅支持）。
func ExportPlanMarkdown(plan RemediationPlanV1) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# Proto 源码整改审阅报告 — %s\n\n", plan.Repo.Name))
	sb.WriteString(fmt.Sprintf("- **Plan ID**: `%s` (v%d)\n", plan.PlanID, plan.PlanVersion))
	sb.WriteString(fmt.Sprintf("- **波次 / 状态**: `%s` / `%s`\n", plan.Wave, plan.Status))
	sb.WriteString(fmt.Sprintf("- **所属产品 / 子系统**: `%s` (`#%d`) / `%s`\n", plan.Repo.ProductCode, plan.ProductID, plan.Repo.SubsystemCode))
	sb.WriteString(fmt.Sprintf("- **目标分支 / 基线 Commit**: `%s` / `%s`\n", plan.Repo.TargetBranch, plan.Repo.BaseCommitSHA))
	sb.WriteString(fmt.Sprintf("- **统计**: 总可执行建议 `%d`，已批准 `%d`，已拒绝 `%d`，L2/L3 人工待办 `%d`\n\n",
		plan.Summary.TotalItems, plan.Summary.ApprovedAutoFixCount, plan.Summary.RejectedCount, plan.Summary.ManualOnlyCount))

	if len(plan.Items) > 0 {
		sb.WriteString("## 一、可自动修复整改建议\n\n")
		for _, it := range plan.Items {
			sb.WriteString(fmt.Sprintf("### [%s] `%s` (`%s`)\n", it.RuleID, it.FilePath, it.Decision))
			sb.WriteString(fmt.Sprintf("- **原因**: %s\n", it.Reason))
			sb.WriteString(fmt.Sprintf("- **文件 Blob SHA**: `%s` | **应用顺序**: `%d`\n", it.FileBlobSHA, it.ApplyOrder))
			if it.RejectReason != "" {
				sb.WriteString(fmt.Sprintf("- **拒绝理由**: %s\n", it.RejectReason))
			}
			if it.PatchFormat == models.RemediationPatchRuleOp && it.RuleOp != nil {
				sb.WriteString(fmt.Sprintf("- **原子操作**: `%s`\n\n", it.RuleOp.Op))
			} else if it.UnifiedDiff != "" {
				sb.WriteString("\n```diff\n")
				sb.WriteString(it.UnifiedDiff)
				if !strings.HasSuffix(it.UnifiedDiff, "\n") {
					sb.WriteByte('\n')
				}
				sb.WriteString("```\n\n")
			}
		}
	}

	localizedManual := LocalizeManualFindingsZH(plan.ManualFindings)
	if len(localizedManual) > 0 {
		sb.WriteString("## 二、L2/L3 人工待办清单（禁止自动化脚本修改）\n\n")
		for _, mf := range localizedManual {
			loc := fmt.Sprintf("`%s`", mf.FilePath)
			if mf.Line > 0 {
				loc = fmt.Sprintf("`%s:%d`", mf.FilePath, mf.Line)
			}
			badges := ""
			if mf.OccurrenceCount > 1 {
				badges += fmt.Sprintf("（共 %d 处）", mf.OccurrenceCount)
			}
			if mf.VerifyStatus == models.RemediationVerifyVerified {
				badges += " `[已核销]`"
			}
			sb.WriteString(fmt.Sprintf("- **[%s / %s]** %s%s: %s\n", mf.RiskLevel, mf.RuleID, loc, badges, mf.Message))
			if mf.SymbolPath != "" {
				sb.WriteString(fmt.Sprintf("  - **符号路径**: `%s`\n", mf.SymbolPath))
			}
			if mf.Suggestion != "" {
				sb.WriteString(fmt.Sprintf("  - **修改建议**: %s\n", mf.Suggestion))
			}
			if mf.ImpactNote != "" {
				sb.WriteString(fmt.Sprintf("  - **影响提示**: %s\n", mf.ImpactNote))
			}
			for _, smp := range mf.Samples {
				sb.WriteString(fmt.Sprintf("  - 明细 `L%d` `%s`: %s", smp.Line, smp.SymbolPath, smp.Suggestion))
				if smp.Suggestion == "" {
					sb.WriteString(smp.Message)
				}
				sb.WriteByte('\n')
			}
		}
	}
	return sb.String()
}
