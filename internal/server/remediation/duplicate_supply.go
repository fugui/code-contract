package remediation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"code-contract/internal/server/topology"
	"code-contract/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// RuleIDDuplicateSupply 表示 ADR-38 D9 未豁免跨仓重复供给治理条目规则编码。
const RuleIDDuplicateSupply = "REM-DUP-001"

// DuplicateSupplyRemediationRequest 控制由 D9 重复供给侦测生成/关联源码整改计划的入参。
type DuplicateSupplyRemediationRequest struct {
	ProductID        uint
	LogicalPaths     []string
	TargetGitRepoIDs []uint64
	GeneratedBy      string
}

type duplicateSupplyTarget struct {
	LogicalPath      string
	RepoFilePath     string
	WinnerRepoName   string
	ContentIdentical bool
	FileBlobSHA      string
}

// GenerateDuplicateSupplyRemediationPlans 将未豁免多仓重复供给（分叉/冗余拷贝）转入 ADR-35 源码整改计划。
func GenerateDuplicateSupplyRemediationPlans(ctx context.Context, db *gorm.DB, req DuplicateSupplyRemediationRequest) (*GenerateResult, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if req.ProductID == 0 {
		return nil, errors.New("product_id 不能为空")
	}

	pathFilter := make(map[string]bool)
	for _, lp := range req.LogicalPaths {
		if trimmed := strings.TrimSpace(lp); trimmed != "" {
			pathFilter[trimmed] = true
		}
	}
	if len(pathFilter) == 0 {
		return nil, errors.New("logical_paths 不能为空")
	}

	targetRepoFilter := make(map[uint64]bool, len(req.TargetGitRepoIDs))
	for _, rid := range req.TargetGitRepoIDs {
		if rid > 0 {
			targetRepoFilter[rid] = true
		}
	}

	var prod models.PlatformArchElement
	if err := db.WithContext(ctx).Where("id = ? AND type = ?", req.ProductID, models.ArchElemTypeProduct).First(&prod).Error; err != nil {
		return nil, fmt.Errorf("产品不存在: %w", err)
	}

	dupResp, err := topology.ListDuplicateSupplies(ctx, db, topology.DuplicateSupplyQuery{
		ProductID:       req.ProductID,
		IncludeResolved: false,
	})
	if err != nil {
		return nil, err
	}

	targetsByRepo := make(map[uint64][]duplicateSupplyTarget)
	for _, item := range dupResp.Items {
		if !pathFilter[item.LogicalPath] {
			continue
		}
		winnerName := ""
		for _, c := range item.Candidates {
			if c.IsWinner {
				winnerName = c.RepoName
				break
			}
		}
		var picked []topology.DuplicateSupplyCandidateDTO
		for _, c := range item.Candidates {
			if len(targetRepoFilter) > 0 {
				if targetRepoFilter[c.GitRepoID] {
					picked = append(picked, c)
				}
			} else if !c.IsWinner {
				picked = append(picked, c)
			}
		}
		if len(picked) == 0 && len(targetRepoFilter) == 0 {
			picked = append(picked, item.Candidates...)
		}
		for _, c := range picked {
			fp := strings.TrimSpace(c.RepoFilePath)
			if fp == "" {
				fp = item.LogicalPath
			}
			targetsByRepo[c.GitRepoID] = append(targetsByRepo[c.GitRepoID], duplicateSupplyTarget{
				LogicalPath:      item.LogicalPath,
				RepoFilePath:     fp,
				WinnerRepoName:   winnerName,
				ContentIdentical: item.ContentIdentical,
				FileBlobSHA:      c.ContentSHA256,
			})
		}
	}

	result := &GenerateResult{
		Plans: make([]models.RemediationPlan, 0),
	}
	if len(targetsByRepo) == 0 {
		return result, nil
	}

	elems, err := models.LoadProductArchElements(db.WithContext(ctx), req.ProductID)
	if err != nil {
		return nil, err
	}
	subMap := make(map[uint]models.PlatformArchElement)
	for _, el := range elems {
		if el.Type == models.ArchElemTypeSubsystem {
			subMap[el.ID] = el
		}
	}

	repoIDs := make([]uint64, 0, len(targetsByRepo))
	for rid := range targetsByRepo {
		repoIDs = append(repoIDs, rid)
	}
	sort.Slice(repoIDs, func(i, j int) bool { return repoIDs[i] < repoIDs[j] })

	var repos []models.GitRepo
	if err := db.WithContext(ctx).Where("id IN ?", repoIDs).Order("id ASC").Find(&repos).Error; err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	for _, repo := range repos {
		result.TotalCandidateRepos++
		if repo.ProductID == nil || *repo.ProductID != req.ProductID || repo.SubsystemElementID == nil || *repo.SubsystemElementID == 0 {
			result.SkippedUnassignedRepoIDs = append(result.SkippedUnassignedRepoIDs, repo.ID)
			continue
		}

		subCode := repo.SubsystemSlug
		if subEl, ok := subMap[*repo.SubsystemElementID]; ok && strings.TrimSpace(subEl.Identifier) != "" {
			subCode = subEl.Identifier
		}
		targets := targetsByRepo[repo.ID]
		sort.Slice(targets, func(i, j int) bool { return targets[i].LogicalPath < targets[j].LogicalPath })

		var existingActive models.RemediationPlan
		findErr := db.WithContext(ctx).
			Where("product_id = ? AND git_repo_id = ? AND wave = ? AND status IN ?",
				req.ProductID, repo.ID, models.RemediationWave1,
				[]string{models.RemediationStatusDraft, models.RemediationStatusInReview}).
			Order("plan_version DESC").
			First(&existingActive).Error
		if findErr == nil {
			added := 0
			err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				for idx, tgt := range targets {
					itemID := buildDupSupplyItemID(repo.ID, tgt.LogicalPath)
					var cnt int64
					if err := tx.Model(&models.RemediationItem{}).
						Where("plan_id = ? AND item_id = ?", existingActive.PlanID, itemID).
						Count(&cnt).Error; err != nil {
						return err
					}
					if cnt > 0 {
						continue
					}
					rec := buildDuplicateSupplyItem(existingActive.ID, existingActive.PlanID, itemID, idx+1, tgt)
					if err := tx.Create(&rec).Error; err != nil {
						return err
					}
					added++
				}
				if added > 0 {
					return tx.Model(&models.RemediationPlan{}).Where("id = ?", existingActive.ID).Updates(map[string]any{
						"total_items":       existingActive.TotalItems + added,
						"l3_count":          existingActive.L3Count + added,
						"manual_only_count": existingActive.ManualOnlyCount + added,
					}).Error
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			_ = db.WithContext(ctx).First(&existingActive, existingActive.ID).Error
			result.ReusedCount++
			result.Plans = append(result.Plans, existingActive)
			continue
		}

		var maxVer int
		_ = db.WithContext(ctx).Model(&models.RemediationPlan{}).
			Where("product_id = ? AND git_repo_id = ? AND wave = ?", req.ProductID, repo.ID, models.RemediationWave1).
			Select("COALESCE(MAX(plan_version), 0)").
			Scan(&maxVer).Error

		baseCommit := strings.TrimSpace(repo.LastSyncCommit)
		if baseCommit == "" {
			baseCommit = strings.TrimSpace(repo.LastCollectedCommit)
		}
		targetBranch := strings.TrimSpace(repo.ResolvedBranch)
		if targetBranch == "" {
			targetBranch = strings.TrimSpace(repo.DefaultBranch)
		}
		if targetBranch == "" {
			targetBranch = "main"
		}

		policy := PlanPolicy{
			BranchPrefix:          DefaultBranchPrefix,
			DriftAbortRatio:       DefaultDriftAbortRatio,
			RequireSyntaxCheck:    true,
			CommitMessageTemplate: DefaultCommitMsgTemplate,
		}
		policyBytes, _ := json.Marshal(policy)
		subID := *repo.SubsystemElementID

		planRec := models.RemediationPlan{
			ProductID:          req.ProductID,
			ProductCode:        prod.Identifier,
			SubsystemElementID: &subID,
			SubsystemCode:      subCode,
			PlanID:             newPlanID(),
			GitRepoID:          repo.ID,
			PlatformRepoID:     repo.PlatformRepoID,
			RepoName:           repo.Name,
			RepoGitURL:         repo.RepoURL,
			TargetBranch:       targetBranch,
			PlanVersion:        maxVer + 1,
			Wave:               models.RemediationWave1,
			Status:             models.RemediationStatusDraft,
			BaseCommitSHA:      baseCommit,
			TotalItems:         len(targets),
			L3Count:            len(targets),
			ManualOnlyCount:    len(targets),
			GeneratedBy:        strings.TrimSpace(req.GeneratedBy),
			GeneratedAt:        now,
			ExpiresAt:          now.Add(DefaultPlanExpiryDays * 24 * time.Hour),
			PolicyJSON:         datatypes.JSON(policyBytes),
			FileTargetsJSON:    datatypes.JSON("[]"),
			ManualFindingsJSON: datatypes.JSON("[]"),
			PlanSnapshotJSON:   datatypes.JSON("{}"),
		}

		if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if cErr := tx.Create(&planRec).Error; cErr != nil {
				return cErr
			}
			dbItems := make([]models.RemediationItem, 0, len(targets))
			for idx, tgt := range targets {
				itemID := buildDupSupplyItemID(repo.ID, tgt.LogicalPath)
				dbItems = append(dbItems, buildDuplicateSupplyItem(planRec.ID, planRec.PlanID, itemID, idx+1, tgt))
			}
			return tx.Create(&dbItems).Error
		}); err != nil {
			return nil, err
		}
		result.CreatedCount++
		result.Plans = append(result.Plans, planRec)
	}

	return result, nil
}

func buildDupSupplyItemID(repoID uint64, logicalPath string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%s", repoID, logicalPath)))
	return "dup_" + hex.EncodeToString(sum[:8])
}

func buildDuplicateSupplyItem(planRecordID uint64, planID, itemID string, order int, tgt duplicateSupplyTarget) models.RemediationItem {
	kindLabel := "内容分叉重复供给"
	if tgt.ContentIdentical {
		kindLabel = "等价冗余拷贝"
	}
	reason := fmt.Sprintf("[ADR-38 D9] %s：逻辑路径 %s 与权威仓 %s 冲突，建议清理当前仓冗余副本并改为引用权威基座或公共接口库。",
		kindLabel, tgt.LogicalPath, tgt.WinnerRepoName)
	ruleOpBytes, _ := json.Marshal(map[string]any{
		"kind":              "DUPLICATE_SUPPLY_CLEANUP",
		"logical_path":      tgt.LogicalPath,
		"winner_repo":       tgt.WinnerRepoName,
		"content_identical": tgt.ContentIdentical,
	})
	return models.RemediationItem{
		PlanRecordID: planRecordID,
		PlanID:       planID,
		ItemID:       itemID,
		RuleID:       RuleIDDuplicateSupply,
		RiskLevel:    models.RemediationRiskL3ManualOnly,
		AutoFixable:  false,
		FilePath:     tgt.RepoFilePath,
		FileBlobSHA:  tgt.FileBlobSHA,
		ApplyOrder:   order,
		LineStart:    1,
		LineEnd:      1,
		Reason:       reason,
		PatchFormat:  models.RemediationPatchRuleOp,
		RuleOpJSON:   datatypes.JSON(ruleOpBytes),
		Decision:     models.RemediationDecisionPending,
		VerifyStatus: models.RemediationVerifyUnverified,
	}
}
