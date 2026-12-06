package remediation

import (
	"context"
	"fmt"
	"sort"

	"code-contract/internal/server/hub"
	"code-contract/internal/server/notify"
	"code-contract/models"

	"gorm.io/gorm"
)

// ResolvePlanOwnerRecipientIDs 沿仓库关联的 subsystem_element_id 与 platform_repo_id 架构树祖先链
// 收集责任人 user_id（含模块、功能组、子系统及产品负责人），并回退共享 repositories.owner_id。
func ResolvePlanOwnerRecipientIDs(ctx context.Context, db *gorm.DB, plan models.RemediationPlan) []uint {
	if db == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	seen := make(map[uint]struct{})
	addOwner := func(uid *uint) {
		if uid != nil && *uid > 0 {
			seen[*uid] = struct{}{}
		}
	}

	walkAncestors := func(startElemID uint) {
		curID := startElemID
		visited := make(map[uint]struct{}, 16)
		for depth := 0; depth < 32 && curID > 0; depth++ {
			if _, ok := visited[curID]; ok {
				break
			}
			visited[curID] = struct{}{}

			var el models.PlatformArchElement
			if err := db.WithContext(ctx).
				Select("id, parent_id, owner_id").
				First(&el, curID).Error; err != nil {
				break
			}
			addOwner(el.OwnerID)
			if el.ParentID == nil || *el.ParentID == 0 {
				break
			}
			curID = *el.ParentID
		}
	}

	if plan.SubsystemElementID != nil && *plan.SubsystemElementID > 0 {
		walkAncestors(*plan.SubsystemElementID)
	}

	if plan.PlatformRepoID > 0 {
		var boundElems []models.PlatformArchElement
		if err := db.WithContext(ctx).
			Select("id, owner_id, parent_id").
			Where("repo_id = ?", plan.PlatformRepoID).
			Find(&boundElems).Error; err == nil {
			for _, el := range boundElems {
				walkAncestors(el.ID)
			}
		}

		var repo models.Repository
		if err := db.WithContext(ctx).
			Select("id, owner_id, subsystem_id").
			First(&repo, plan.PlatformRepoID).Error; err == nil {
			if repo.OwnerID > 0 {
				seen[repo.OwnerID] = struct{}{}
			}
			if repo.SubsystemID != nil && *repo.SubsystemID > 0 {
				walkAncestors(*repo.SubsystemID)
			}
		}
	}

	if len(seen) == 0 {
		return nil
	}
	out := make([]uint, 0, len(seen))
	for uid := range seen {
		out = append(out, uid)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func buildPlanDeepLink(plan models.RemediationPlan) string {
	return fmt.Sprintf("/proto-remediation?plan_id=%s&product_id=%d", plan.PlanID, plan.ProductID)
}

// NotifyPlanGenerated 在整改计划新生成且含待处理整改项时向仓库/子系统/产品祖先链负责人发送站内通知。
func NotifyPlanGenerated(
	ctx context.Context,
	db *gorm.DB,
	broadcaster hub.EventBroadcaster,
	plan models.RemediationPlan,
) error {
	if db == nil || (plan.TotalItems == 0 && plan.ManualOnlyCount == 0) {
		return nil
	}
	recipients := ResolvePlanOwnerRecipientIDs(ctx, db, plan)
	if len(recipients) == 0 {
		return nil
	}
	dispatcher := notify.NewDispatcher(db, broadcaster)
	_, err := dispatcher.DispatchSync(ctx, notify.DispatchInput{
		ProductID:        plan.ProductID,
		RecipientUserIDs: recipients,
		Category:         models.NotifCategoryRemediationGen,
		Severity:         models.NotifSeverityInfo,
		Title:            fmt.Sprintf("源码整改建议待审阅：%s (%s)", plan.RepoName, plan.Wave),
		BodyMarkdown: fmt.Sprintf(
			"仓库 **%s** (`%s`) 生成第 `v%d` 版源码整改计划：含可自动修复建议 **%d** 条，人工待办 **%d** 条。请前往工作台审阅并冻结执行单。",
			plan.RepoName, plan.SubsystemCode, plan.PlanVersion, plan.L1Count, plan.ManualOnlyCount,
		),
		LinkURL:        buildPlanDeepLink(plan),
		SourceType:     models.NotifSourceRemediationPlan,
		SourceID:       plan.ID,
		IdempotencyKey: fmt.Sprintf("rem_gen:%s:v%d", plan.PlanID, plan.PlanVersion),
		Metadata: map[string]any{
			"plan_id":      plan.PlanID,
			"plan_version": plan.PlanVersion,
			"git_repo_id":  plan.GitRepoID,
			"wave":         plan.Wave,
		},
	})
	return err
}

// NotifyPlanVerified 在整改计划全部批准项达标核销为 VERIFIED 时向负责人推送站内通知。
func NotifyPlanVerified(
	ctx context.Context,
	db *gorm.DB,
	broadcaster hub.EventBroadcaster,
	plan models.RemediationPlan,
) error {
	if db == nil {
		return nil
	}
	recipients := ResolvePlanOwnerRecipientIDs(ctx, db, plan)
	if len(recipients) == 0 {
		return nil
	}
	dispatcher := notify.NewDispatcher(db, broadcaster)
	_, err := dispatcher.DispatchSync(ctx, notify.DispatchInput{
		ProductID:        plan.ProductID,
		RecipientUserIDs: recipients,
		Category:         models.NotifCategoryRemediationVerified,
		Severity:         models.NotifSeverityInfo,
		Title:            fmt.Sprintf("源码整改计划已全部核销：%s", plan.RepoName),
		BodyMarkdown: fmt.Sprintf(
			"仓库 **%s** 的整改确认单 `%s` 已通过最新源码复检，全部 **%d** 条已批准条目已自动核销（`VERIFIED`）。",
			plan.RepoName, plan.PlanID, plan.VerifiedCount,
		),
		LinkURL:        buildPlanDeepLink(plan),
		SourceType:     models.NotifSourceRemediationPlan,
		SourceID:       plan.ID,
		IdempotencyKey: fmt.Sprintf("rem_ver:%s", plan.PlanID),
		Metadata: map[string]any{
			"plan_id":        plan.PlanID,
			"verified_count": plan.VerifiedCount,
			"git_repo_id":    plan.GitRepoID,
		},
	})
	return err
}
