package remediation

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"code-contract/internal/server/topology"
	"code-contract/models"

	"gorm.io/gorm"
)

var ErrPlanStale = errors.New("整改计划对应的分支、提交或文件归属已变化，请重新生成")

type OwnershipGap struct {
	GitRepoID uint64 `json:"git_repo_id"`
	FilePath  string `json:"file_path"`
	Reason    string `json:"reason"`
}

type responsibilityGroup struct {
	elementID     uint
	subsystemID   uint
	subsystemCode string
	files         []models.ProtoFile
	fingerprint   string
}

func repoFilePath(f models.ProtoFile) string {
	if f.RepoFilePath != "" {
		return normalizeRepoRelPath(f.RepoFilePath)
	}
	return normalizeRepoRelPath(f.FilePath)
}

func planRef(r models.GitRepo) (string, string) {
	branch := strings.TrimSpace(r.ResolvedBranch)
	if branch == "" {
		branch = strings.TrimSpace(r.DefaultBranch)
	}
	commit := strings.TrimSpace(r.LastSyncCommit)
	if commit == "" {
		commit = strings.TrimSpace(r.LastCollectedCommit)
	}
	return branch, commit
}

// 同名 Tag 与分支不可互换。既核对当前规则，也核对生效源码，直到新分支正式发布。
func dispatchBlock(db *gorm.DB, r models.GitRepo) (string, error) {
	if r.VersionID == 0 {
		return "", nil
	}
	var pin models.VersionRepoOverride
	if err := db.Where("product_id=? AND version_id=? AND platform_repo_id=?", r.ProductID, r.VersionID, r.PlatformRepoID).Limit(1).Find(&pin).Error; err != nil {
		return "", err
	}
	if r.ResolvedRefType == models.RefTag || pin.RefType == models.RefTag {
		return "固定 Tag 仅供诊断，无法派发分支整改", nil
	}
	if pin.ID != 0 && (!pin.Enabled || pin.BranchOrTag != r.ResolvedBranch) {
		return "单仓覆写已变更，请重新发布后生成整改", nil
	}
	return "", nil
}

// groupRepoFiles 只解析整改责任，不写入服务认领或文件归属。
func groupRepoFiles(db *gorm.DB, repo models.GitRepo, platform models.ProductRepository, allowRoot bool) ([]responsibilityGroup, []OwnershipGap, error) {
	var files []models.ProtoFile
	if err := db.Where("git_repo_id = ? AND NOT is_deleted", repo.ID).Order("repo_file_path,file_path,id").Find(&files).Error; err != nil {
		return nil, nil, err
	}
	reason, err := dispatchBlock(db, repo)
	if err != nil {
		return nil, nil, err
	}
	if reason != "" {
		gaps := make([]OwnershipGap, 0, len(files))
		for _, f := range files {
			gaps = append(gaps, OwnershipGap{GitRepoID: repo.ID, FilePath: repoFilePath(f), Reason: reason})
		}
		return nil, gaps, nil
	}
	return groupFiles(files, repo, platform, allowRoot)
}

func groupFiles(files []models.ProtoFile, repo models.GitRepo, platform models.ProductRepository, allowRoot bool) ([]responsibilityGroup, []OwnershipGap, error) {
	var modules []models.PlatformArchElement
	byID := make(map[uint]models.RepoBinding)
	for _, b := range platform.Bindings {
		byID[b.ID] = b
		if b.Type == models.ArchElemTypeModule {
			modules = append(modules, models.PlatformArchElement{ID: b.ID, Subdirectory: b.Subdirectory})
		}
	}
	branch, commit := planRef(repo)
	byOwner := make(map[uint]*responsibilityGroup)
	var gaps []OwnershipGap
	for _, f := range files {
		path := repoFilePath(f)
		if branch == "" || commit == "" {
			gaps = append(gaps, OwnershipGap{repo.ID, path, "缺少分支或采集提交，请重新同步"})
			continue
		}
		var owner, sub uint
		var code string
		if f.OwnerManualOverride && f.OwnerElementID != nil && byID[*f.OwnerElementID].Type == models.ArchElemTypeModule {
			owner = *f.OwnerElementID
		} else {
			matches := topology.MatchRepoModulePaths(path, modules)
			if len(matches) == 0 && allowRoot && len(modules) == 1 && topology.IsRepoRootModule(modules[0]) {
				matches = modules
			}
			if len(matches) == 1 {
				owner = matches[0].ID
			} else if len(matches) > 1 {
				first := byID[matches[0].ID]
				sub, code = first.SubsystemID, first.SubsystemCode
				for _, m := range matches[1:] {
					if byID[m.ID].SubsystemID != sub {
						sub = 0
						break
					}
				}
			} else if only := platform.UniqueSubsystem(); only != nil {
				sub, code = *only, platform.Bindings[0].SubsystemCode
			}
		}
		if owner != 0 {
			sub, code = byID[owner].SubsystemID, byID[owner].SubsystemCode
		} else {
			owner = sub
		}
		if sub == 0 {
			gaps = append(gaps, OwnershipGap{repo.ID, path, "无法唯一确定责任模块或子系统"})
			continue
		}
		if byOwner[owner] == nil {
			byOwner[owner] = &responsibilityGroup{elementID: owner, subsystemID: sub, subsystemCode: code}
		}
		byOwner[owner].files = append(byOwner[owner].files, f)
	}
	groups := make([]responsibilityGroup, 0, len(byOwner))
	for _, g := range byOwner {
		h := sha256.New()
		fmt.Fprintf(h, "%d:%d:%q:%q:%q:%q:%q\n", g.elementID, g.subsystemID, repo.RepoURL, repo.DefaultBranch, platform.Branch, platform.URL, platform.HTTPURL)
		for _, f := range g.files {
			fmt.Fprintf(h, "%q:%t\n", repoFilePath(f), f.OwnerManualOverride)
		}
		g.fingerprint = fmt.Sprintf("%x", h.Sum(nil))
		groups = append(groups, *g)
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].elementID < groups[j].elementID })
	return groups, gaps, nil
}

func (g responsibilityGroup) plans(db *gorm.DB, repo models.GitRepo, wave string) *gorm.DB {
	return db.Model(&models.RemediationPlan{}).Where("product_id = ? AND git_repo_id = ? AND wave = ? AND responsibility_element_id = ?", *repo.ProductID, repo.ID, wave, g.elementID)
}

func (g responsibilityGroup) draft(db *gorm.DB, repo models.GitRepo, wave string) (models.RemediationPlan, error) {
	branch, commit := planRef(repo)
	var plan models.RemediationPlan
	err := g.plans(db, repo, wave).Where("status IN ? AND target_branch = ? AND base_commit_sha = ? AND responsibility_fingerprint = ? AND expires_at > ?", []string{models.RemediationStatusDraft, models.RemediationStatusInReview}, branch, commit, g.fingerprint, time.Now()).Order("plan_version DESC").Limit(1).Find(&plan).Error
	return plan, err
}

func (g responsibilityGroup) create(tx *gorm.DB, repo models.GitRepo, plan *models.RemediationPlan) error {
	if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", int64(repo.ID)).Error; err != nil {
		return err
	}
	if err := g.plans(tx, repo, plan.Wave).Select("COALESCE(MAX(plan_version),0)+1").Scan(&plan.PlanVersion).Error; err != nil {
		return err
	}
	if err := g.plans(tx, repo, plan.Wave).Where("status IN ?", []string{models.RemediationStatusDraft, models.RemediationStatusInReview}).Update("status", models.RemediationStatusSuperseded).Error; err != nil {
		return err
	}
	reason, err := dispatchBlock(tx, repo)
	if err != nil {
		return err
	}
	if reason != "" {
		return ErrPlanStale
	}
	plan.VersionID = repo.VersionID
	plan.ResponsibilityElementID = g.elementID
	plan.ResponsibilityFingerprint = g.fingerprint
	plan.SubsystemElementID = &g.subsystemID
	plan.SubsystemCode = g.subsystemCode
	plan.TargetBranch, plan.BaseCommitSHA = planRef(repo)
	return tx.Create(plan).Error
}

// PlanScope 是一次请求内的责任快照。只在当前产品的当前请求内复用。
type PlanScope struct {
	HeadSHA      string
	branch       string
	productID    uint
	versionID    uint
	platformID   uint64
	fingerprints map[uint]string
}

func (s PlanScope) Matches(p models.RemediationPlan, verify bool) bool {
	return s.versionID == p.VersionID && s.productID == p.ProductID && s.platformID == p.PlatformRepoID && s.branch == p.TargetBranch &&
		(verify || s.HeadSHA == p.BaseCommitSHA) && p.ResponsibilityElementID != 0 && p.ResponsibilityFingerprint != "" &&
		s.fingerprints[p.ResponsibilityElementID] == p.ResponsibilityFingerprint
}

func LoadPlanScopes(ctx context.Context, db *gorm.DB, productID uint, plans []models.RemediationPlan) (map[uint64]PlanScope, error) {
	out := make(map[uint64]PlanScope)
	if len(plans) == 0 {
		return out, nil
	}
	db = db.WithContext(ctx)
	scope, err := models.LoadProductRepositories(db, productID)
	if err != nil {
		return nil, err
	}
	ids := make([]uint64, 0, len(plans))
	seen := make(map[uint64]bool)
	for _, plan := range plans {
		if !seen[plan.GitRepoID] && plan.ProductID == productID {
			ids = append(ids, plan.GitRepoID)
			seen[plan.GitRepoID] = true
		}
	}
	var repos []models.GitRepo
	if err := db.Where("product_id = ? AND id IN ? AND sync_enabled", productID, ids).Find(&repos).Error; err != nil {
		return nil, err
	}
	var files []models.ProtoFile
	if err := db.Select("git_repo_id,repo_file_path,file_path,owner_manual_override,owner_element_id").Where("git_repo_id IN ? AND NOT is_deleted", ids).Order("repo_file_path,file_path,id").Find(&files).Error; err != nil {
		return nil, err
	}
	byRepo := make(map[uint64][]models.ProtoFile)
	for _, file := range files {
		byRepo[file.GitRepoID] = append(byRepo[file.GitRepoID], file)
	}
	cfg := topology.LoadProductOwnershipConfig(ctx, db, productID)
	for _, r := range repos {
		p, ok := scope[r.PlatformRepoID]
		if !ok {
			continue
		}
		if reason, err := dispatchBlock(db, r); err != nil {
			return nil, err
		} else if reason != "" {
			continue
		}
		groups, _, err := groupFiles(byRepo[r.ID], r, p, cfg.EffectiveAllowRepoRootFallback())
		if err != nil {
			return nil, err
		}
		branch, commit := planRef(r)
		s := PlanScope{HeadSHA: commit, branch: branch, productID: productID, versionID: r.VersionID, platformID: r.PlatformRepoID, fingerprints: map[uint]string{}}
		for _, g := range groups {
			s.fingerprints[g.elementID] = g.fingerprint
		}
		out[r.ID] = s
	}
	return out, nil
}

// ValidatePlanScope 审批和派发须精确匹配基线。合入后的核销允许提交前进，仍须核对分支和责任。
func ValidatePlanScope(ctx context.Context, db *gorm.DB, plan models.RemediationPlan, verify bool) error {
	scopes, err := LoadPlanScopes(ctx, db, plan.ProductID, []models.RemediationPlan{plan})
	if err != nil {
		return err
	}
	if !scopes[plan.GitRepoID].Matches(plan, verify) {
		return ErrPlanStale
	}
	return nil
}
