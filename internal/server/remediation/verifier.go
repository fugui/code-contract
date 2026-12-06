package remediation

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"code-contract/models"

	"gorm.io/gorm"
)

// VerifyRepoResult 描述单次 Git 同步后自动复检核销结果。
type VerifyRepoResult struct {
	VerifiedPlans     []models.RemediationPlan `json:"verified_plans"`
	ExpiredPlanIDs    []string                 `json:"expired_plan_ids"`
	VerifiedItemCount int                      `json:"verified_item_count"`
}

func normalizeRepoRelPath(p string) string {
	return strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(p)), "/")
}

// VerifyPlansForRepo 在业务仓同步最新代码后，自动清理过期计划并复检已冻结计划中已批准的 L1 整改项，
// 若全部已批准条目不再触发且语法有效，自动推进对应条目与计划至 VERIFIED。
func VerifyPlansForRepo(
	ctx context.Context,
	db *gorm.DB,
	productID uint,
	gitRepoID uint64,
	headCommitSHA string,
	rawFiles map[string][]byte,
) (*VerifyRepoResult, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if gitRepoID == 0 {
		return &VerifyRepoResult{}, nil
	}

	now := time.Now().UTC()
	headSHA := strings.TrimSpace(headCommitSHA)
	out := &VerifyRepoResult{
		VerifiedPlans:  make([]models.RemediationPlan, 0),
		ExpiredPlanIDs: make([]string, 0),
	}

	// 1. 先标记已过期的未完结计划为 EXPIRED（严格按 product_id + git_repo_id 隔离）
	var overduePlans []models.RemediationPlan
	if err := db.WithContext(ctx).
		Where("product_id = ? AND git_repo_id = ? AND status IN ? AND expires_at < ?",
			productID, gitRepoID,
			[]string{
				models.RemediationStatusDraft,
				models.RemediationStatusInReview,
				models.RemediationStatusApproved,
				models.RemediationStatusPartiallyApproved,
			}, now).
		Find(&overduePlans).Error; err != nil {
		return nil, err
	}
	if len(overduePlans) > 0 {
		overdueIDs := make([]uint64, 0, len(overduePlans))
		for _, p := range overduePlans {
			overdueIDs = append(overdueIDs, p.ID)
			out.ExpiredPlanIDs = append(out.ExpiredPlanIDs, p.PlanID)
		}
		if err := db.WithContext(ctx).
			Model(&models.RemediationPlan{}).
			Where("id IN ?", overdueIDs).
			Update("status", models.RemediationStatusExpired).Error; err != nil {
			return nil, err
		}
	}

	// 2. 查询当前仓库所有已冻结（APPROVED / PARTIALLY_APPROVED）且未过期的整改计划
	var frozenPlans []models.RemediationPlan
	if err := db.WithContext(ctx).
		Where("product_id = ? AND git_repo_id = ? AND status IN ?",
			productID, gitRepoID,
			[]string{models.RemediationStatusApproved, models.RemediationStatusPartiallyApproved}).
		Order("plan_version ASC, id ASC").
		Find(&frozenPlans).Error; err != nil {
		return nil, err
	}
	if len(frozenPlans) == 0 {
		return out, nil
	}

	var repo models.GitRepo
	if err := db.WithContext(ctx).Where("id = ?", gitRepoID).First(&repo).Error; err != nil {
		return nil, err
	}
	if headSHA == "" {
		headSHA = strings.TrimSpace(repo.LastSyncCommit)
	}
	filter := parseRepoNormalizeFilter(repo.RepoNormalizeConfigJSON)

	// 加载当前文件 uService 标记映射与规范化路径表
	normalizedRaw := make(map[string][]byte, len(rawFiles))
	for k, v := range rawFiles {
		normKey := normalizeRepoRelPath(k)
		if normKey != "" {
			normalizedRaw[normKey] = v
		}
	}
	uServiceByPath := make(map[string]bool)
	var pfMeta []models.ProtoFile
	if err := db.WithContext(ctx).
		Select("repo_file_path, file_path, is_uservice_source").
		Where("git_repo_id = ? AND is_deleted = false", gitRepoID).
		Find(&pfMeta).Error; err == nil {
		for _, pf := range pfMeta {
			rp := normalizeRepoRelPath(pf.RepoFilePath)
			if rp == "" {
				rp = normalizeRepoRelPath(pf.FilePath)
			}
			if rp != "" && pf.IsUServiceSource {
				uServiceByPath[rp] = true
			}
		}
	}

	// 缓存每个文件在当前 HEAD 下的复检结果
	type fileEvalCacheEntry struct {
		missing     bool
		syntaxOK    bool
		triggeredID map[string]bool
	}
	evalCache := make(map[string]fileEvalCacheEntry)

	evalFile := func(fp string) fileEvalCacheEntry {
		normFP := normalizeRepoRelPath(fp)
		if cached, ok := evalCache[normFP]; ok {
			return cached
		}
		content, exists := normalizedRaw[normFP]
		if !exists {
			entry := fileEvalCacheEntry{missing: true, syntaxOK: true, triggeredID: map[string]bool{}}
			evalCache[normFP] = entry
			return entry
		}
		syntaxOK, _ := CheckProtoSyntaxSingleFile(normFP, content)
		ev := EvaluateFileWave1(gitRepoID, normFP, content, uServiceByPath[normFP], "", filter)
		triggered := make(map[string]bool, len(ev.Items))
		for _, it := range ev.Items {
			triggered[it.RuleID] = true
		}
		entry := fileEvalCacheEntry{
			missing:     false,
			syntaxOK:    syntaxOK,
			triggeredID: triggered,
		}
		evalCache[normFP] = entry
		return entry
	}

	// 3. 逐个计划对已批准自动修复项执行核销判定
	for i := range frozenPlans {
		plan := frozenPlans[i]
		var items []models.RemediationItem
		if err := db.WithContext(ctx).
			Where("plan_record_id = ?", plan.ID).
			Order("apply_order ASC, id ASC").
			Find(&items).Error; err != nil {
			return nil, err
		}

		var newlyVerifiedItemIDs []uint64
		totalVerifiedCount := 0
		approvedAutoCount := 0
		approvedVerifiedCount := 0

		for _, it := range items {
			if it.VerifyStatus == models.RemediationVerifyVerified {
				totalVerifiedCount++
				if it.Decision == models.RemediationDecisionApproved && it.AutoFixable {
					approvedAutoCount++
					approvedVerifiedCount++
				}
				continue
			}

			if it.Decision != models.RemediationDecisionApproved || !it.AutoFixable {
				continue
			}

			approvedAutoCount++
			ev := evalFile(it.FilePath)
			if ev.missing || (ev.syntaxOK && !ev.triggeredID[it.RuleID]) {
				newlyVerifiedItemIDs = append(newlyVerifiedItemIDs, it.ID)
				totalVerifiedCount++
				approvedVerifiedCount++
			}
		}

		allApprovedVerified := approvedAutoCount > 0 && approvedVerifiedCount == approvedAutoCount
		if len(newlyVerifiedItemIDs) == 0 && !allApprovedVerified && totalVerifiedCount == plan.VerifiedCount {
			continue
		}

		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if len(newlyVerifiedItemIDs) > 0 {
				if err := tx.Model(&models.RemediationItem{}).
					Where("id IN ?", newlyVerifiedItemIDs).
					Updates(map[string]any{
						"verify_status":       models.RemediationVerifyVerified,
						"verified_at":         now,
						"verified_commit_sha": headSHA,
					}).Error; err != nil {
					return err
				}
			}

			planUpdates := map[string]any{
				"verified_count": totalVerifiedCount,
			}
			if allApprovedVerified {
				planUpdates["status"] = models.RemediationStatusVerified
				plan.Status = models.RemediationStatusVerified
			}
			plan.VerifiedCount = totalVerifiedCount
			if err := tx.Model(&models.RemediationPlan{}).
				Where("id = ?", plan.ID).
				Updates(planUpdates).Error; err != nil {
				return err
			}
			return nil
		})
		if err != nil {
			return nil, err
		}

		out.VerifiedItemCount += len(newlyVerifiedItemIDs)
		if allApprovedVerified {
			out.VerifiedPlans = append(out.VerifiedPlans, plan)
		}
	}

	return out, nil
}
