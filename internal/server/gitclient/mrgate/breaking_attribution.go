package mrgate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"code-common/backend/gitsync"
	"code-contract/internal/server/gitclient/gitrepo"
	"code-contract/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

var (
	reGitLabMRRef   = regexp.MustCompile(`(?i)See\s+merge\s+request\s+[^\s!]+!(\d+)`)
	reGitHubPRMerge = regexp.MustCompile(`(?i)Merge\s+pull\s+request\s+#(\d+)`)
	reTrailingPRNum = regexp.MustCompile(`\(#(\d+)\)`)
)

// BreakingAttributor 异步分析上线破坏性变更事件的 Git 提交区间并关联 MR 门禁流水（ADR-32）。
type BreakingAttributor struct {
	db                 *gorm.DB
	codesDir           string
	sharedWriteEnabled bool
}

// NewBreakingAttributor 构造破坏性变更 MR 溯源器。
func NewBreakingAttributor(db *gorm.DB, codesDir string, sharedWriteEnabled bool) *BreakingAttributor {
	return &BreakingAttributor{
		db:                 db,
		codesDir:           strings.TrimSpace(codesDir),
		sharedWriteEnabled: sharedWriteEnabled,
	}
}

type parsedGitCommit struct {
	SHA     string
	Parents []string
	Body    string
}

type attrUpdatePayload struct {
	FromCommitSHA   string
	ToCommitSHA     string
	Status          string
	Summary         string
	PrimaryMRRunID  *uint64
	PrimaryMRIID    *int
	RelatedMRRunIDs []uint64
}

// AttributeEvent 执行单条 BreakingChangeEvent 的七态 MR 归因计算并幂等写回数据库。
func (a *BreakingAttributor) AttributeEvent(ctx context.Context, eventID uint64) error {
	if a == nil || a.db == nil || eventID == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var ev models.BreakingChangeEvent
	if err := a.db.WithContext(ctx).First(&ev, eventID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}

	fromSHA := strings.TrimSpace(ev.FromCommitSHA)
	toSHA := strings.TrimSpace(ev.ToCommitSHA)
	var toSchema models.ProtoSchema
	hasToSchema := false
	if ev.ToSchemaID > 0 {
		if err := a.db.WithContext(ctx).First(&toSchema, ev.ToSchemaID).Error; err == nil {
			hasToSchema = true
			if toSHA == "" {
				toSHA = strings.TrimSpace(toSchema.SourceCommitSHA)
			}
			if ev.GitRepoID == nil && toSchema.GitRepoID != nil {
				ev.GitRepoID = toSchema.GitRepoID
			}
			if ev.BundleID == nil && toSchema.SourceBundleID != nil {
				ev.BundleID = toSchema.SourceBundleID
			}
		}
	}
	if fromSHA == "" && ev.FromSchemaID != nil && *ev.FromSchemaID > 0 {
		var fromSchema models.ProtoSchema
		if err := a.db.WithContext(ctx).Select("source_commit_sha").First(&fromSchema, *ev.FromSchemaID).Error; err == nil {
			fromSHA = strings.TrimSpace(fromSchema.SourceCommitSHA)
		}
	}

	saveAttr := func(p attrUpdatePayload) error {
		related := p.RelatedMRRunIDs
		if related == nil {
			related = []uint64{}
		}
		relatedJSON, _ := json.Marshal(related)
		now := time.Now().UTC()
		updates := map[string]interface{}{
			"from_commit_sha":     p.FromCommitSHA,
			"to_commit_sha":       p.ToCommitSHA,
			"attribution_status":  p.Status,
			"attribution_summary": p.Summary,
			"attributed_at":       &now,
			"primary_mr_run_id":   p.PrimaryMRRunID,
			"primary_mr_iid":      p.PrimaryMRIID,
			"related_mr_run_ids":  datatypes.JSON(relatedJSON),
		}
		return a.db.WithContext(ctx).Model(&models.BreakingChangeEvent{}).Where("id = ?", ev.ID).Updates(updates).Error
	}

	if ev.GitRepoID == nil || *ev.GitRepoID == 0 || toSHA == "" {
		return saveAttr(attrUpdatePayload{
			FromCommitSHA: fromSHA,
			ToCommitSHA:   toSHA,
			Status:        models.BreakingAttrUnattributed,
			Summary:       "缺少关联 Git 仓库或目标 Commit SHA（非 Git 来源或基线缺失）",
		})
	}

	var repo models.GitRepo
	if err := a.db.WithContext(ctx).First(&repo, *ev.GitRepoID).Error; err != nil {
		return saveAttr(attrUpdatePayload{
			FromCommitSHA: fromSHA,
			ToCommitSHA:   toSHA,
			Status:        models.BreakingAttrUnattributed,
			Summary:       fmt.Sprintf("关联 Git 仓库 #%d 不存在，无法执行仓库归因", *ev.GitRepoID),
		})
	}

	codesDir := a.codesDir
	localPath, _, err := gitrepo.ResolveEffectiveRepoLocalPath(&repo, codesDir, a.sharedWriteEnabled)
	if err != nil {
		return saveAttr(attrUpdatePayload{
			FromCommitSHA: fromSHA,
			ToCommitSHA:   toSHA,
			Status:        models.BreakingAttrUnattributed,
			Summary:       "解析共享 Git 缓存路径失败: " + err.Error(),
		})
	}
	if st, statErr := os.Stat(filepath.Join(localPath, ".git")); statErr != nil || !st.IsDir() {
		return saveAttr(attrUpdatePayload{
			FromCommitSHA: fromSHA,
			ToCommitSHA:   toSHA,
			Status:        models.BreakingAttrUnattributed,
			Summary:       "宿主机共享 Git 缓存尚未初始化，请同步仓库后重算归因",
		})
	}

	pathspecs := a.buildBundlePathspecs(ctx, ev.BundleID)
	gitOutcome, gitErr := a.inspectGitHistory(ctx, localPath, fromSHA, toSHA, pathspecs)
	if gitErr != nil {
		return saveAttr(attrUpdatePayload{
			FromCommitSHA: fromSHA,
			ToCommitSHA:   toSHA,
			Status:        models.BreakingAttrUnattributed,
			Summary:       "读取共享 Git 缓存提交历史失败: " + gitErr.Error(),
		})
	}

	if gitOutcome.PreStatus != "" {
		return saveAttr(attrUpdatePayload{
			FromCommitSHA: fromSHA,
			ToCommitSHA:   toSHA,
			Status:        gitOutcome.PreStatus,
			Summary:       gitOutcome.PreSummary,
		})
	}

	if len(gitOutcome.Commits) == 0 {
		return saveAttr(attrUpdatePayload{
			FromCommitSHA: fromSHA,
			ToCommitSHA:   toSHA,
			Status:        models.BreakingAttrPipelineOrDepChange,
			Summary:       "提交区间未触及当前契约包 .proto 文件，判定为流水线清洗规则/导入仲裁或上游依赖变更引发",
		})
	}

	// 将区间内提交映射至 MR IID，并取每个 IID 最新 MR_GATE 运行结论
	payload := a.resolveCommitsToMR(ctx, repo.ID, ev.BundleID, fromSHA, toSHA, &toSchema, hasToSchema, localPath, gitOutcome.Commits)
	return saveAttr(payload)
}

type gitInspectionResult struct {
	PreStatus  string
	PreSummary string
	Commits    []parsedGitCommit
}

func (a *BreakingAttributor) inspectGitHistory(
	ctx context.Context,
	localPath string,
	fromSHA string,
	toSHA string,
	pathspecs []string,
) (*gitInspectionResult, error) {
	codesRoot := a.codesDir
	if codesRoot == "" {
		codesRoot = filepath.Dir(filepath.Dir(localPath))
	}
	lock, err := gitsync.AcquireRepoLock(ctx, codesRoot, localPath, gitsync.LockShared)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = lock.Release()
	}()

	if !gitCommitExists(ctx, localPath, toSHA) {
		return &gitInspectionResult{
			PreStatus:  models.BreakingAttrUnattributed,
			PreSummary: fmt.Sprintf("目标提交 %s 不在共享 Git 缓存中（可能历史被改写或缓存陈旧）", shortSHA(toSHA)),
		}, nil
	}

	if fromSHA != "" && strings.EqualFold(fromSHA, toSHA) {
		return &gitInspectionResult{
			PreStatus:  models.BreakingAttrPipelineOrDepChange,
			PreSummary: fmt.Sprintf("基线与目标 Commit SHA 一致 (%s)，仓内源码未变更，判定为清洗规则/导入仲裁或上游依赖变更引发", shortSHA(toSHA)),
		}, nil
	}

	if fromSHA != "" {
		if !gitCommitExists(ctx, localPath, fromSHA) {
			return &gitInspectionResult{
				PreStatus:  models.BreakingAttrUnattributed,
				PreSummary: fmt.Sprintf("基线提交 %s 不在共享 Git 缓存中（可能历史被改写或缓存陈旧）", shortSHA(fromSHA)),
			}, nil
		}
		if gitIsAncestor(ctx, localPath, toSHA, fromSHA) {
			return &gitInspectionResult{
				PreStatus:  models.BreakingAttrManualRollback,
				PreSummary: fmt.Sprintf("目标提交 %s 为当前基线 %s 的祖先版本，判定为人工激活历史版本回滚", shortSHA(toSHA), shortSHA(fromSHA)),
			}, nil
		}
	}

	commits, err := gitLogFirstParentCommits(ctx, localPath, fromSHA, toSHA, pathspecs)
	if err != nil {
		return nil, err
	}
	return &gitInspectionResult{Commits: commits}, nil
}

func (a *BreakingAttributor) buildBundlePathspecs(ctx context.Context, bundleID *uint64) []string {
	seen := make(map[string]struct{})
	specs := make([]string, 0)
	addSpec := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		specs = append(specs, s)
	}

	if bundleID != nil && *bundleID > 0 {
		var repoPaths []string
		if err := a.db.WithContext(ctx).Model(&models.ProtoFile{}).
			Where("bundle_id = ?", *bundleID).
			Pluck("repo_file_path", &repoPaths).Error; err == nil {
			for _, p := range repoPaths {
				cleaned := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(p)), "./")
				if cleaned != "" && cleaned != "." {
					addSpec(":(literal)" + cleaned)
				}
			}
		}

		var bundle models.GitProtoBundle
		if err := a.db.WithContext(ctx).Select("subdir_path").First(&bundle, *bundleID).Error; err == nil {
			sub := strings.Trim(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(bundle.SubdirPath)), "./"), "/")
			if sub == "" || sub == "." {
				addSpec(":(glob)*.proto")
				addSpec(":(glob)**/*.proto")
			} else {
				addSpec(fmt.Sprintf(":(glob)%s/*.proto", sub))
				addSpec(fmt.Sprintf(":(glob)%s/**/*.proto", sub))
			}
		}
	}

	if len(specs) == 0 {
		addSpec(":(glob)*.proto")
		addSpec(":(glob)**/*.proto")
	}
	sort.Strings(specs)
	return specs
}

func (a *BreakingAttributor) resolveCommitsToMR(
	ctx context.Context,
	repoID uint64,
	bundleID *uint64,
	fromSHA string,
	toSHA string,
	toSchema *models.ProtoSchema,
	hasToSchema bool,
	localPath string,
	commits []parsedGitCommit,
) attrUpdatePayload {
	commitSHAs := make([]string, 0, len(commits))
	for _, c := range commits {
		commitSHAs = append(commitSHAs, c.SHA)
	}

	// 批量查询 MAIN_MERGE 与 head_commit_sha 直连 MR_GATE 记录
	var mainMergeRuns []models.MRCheckRun
	_ = a.db.WithContext(ctx).
		Where("git_repo_id = ? AND event_phase = ? AND head_commit_sha IN ?", repoID, models.MREventPhaseMainMerge, commitSHAs).
		Order("id DESC").
		Find(&mainMergeRuns).Error
	mainMergeBySHA := make(map[string][]int)
	for _, r := range mainMergeRuns {
		if r.MRIID > 0 {
			mainMergeBySHA[strings.ToLower(r.HeadCommitSHA)] = append(mainMergeBySHA[strings.ToLower(r.HeadCommitSHA)], r.MRIID)
		}
	}

	var directGateRuns []models.MRCheckRun
	_ = a.db.WithContext(ctx).
		Where("git_repo_id = ? AND event_phase = ? AND head_commit_sha IN ?", repoID, models.MREventPhaseGate, commitSHAs).
		Order("id DESC").
		Find(&directGateRuns).Error
	directGateBySHA := make(map[string][]int)
	for _, r := range directGateRuns {
		if r.MRIID > 0 {
			directGateBySHA[strings.ToLower(r.HeadCommitSHA)] = append(directGateBySHA[strings.ToLower(r.HeadCommitSHA)], r.MRIID)
		}
	}

	// 若区间含 Merge Commit，收集其非首父分支历史 SHA 并批量查 MR_GATE
	mergeSideCommitsByMerge := make(map[string][]string)
	allSideSHAs := make([]string, 0)
	sideSeen := make(map[string]struct{})
	hasMergeCommit := false
	for _, c := range commits {
		if len(c.Parents) >= 2 {
			hasMergeCommit = true
			break
		}
	}
	if hasMergeCommit {
		codesRoot := a.codesDir
		if codesRoot == "" {
			codesRoot = filepath.Dir(filepath.Dir(localPath))
		}
		if lock, lockErr := gitsync.AcquireRepoLock(ctx, codesRoot, localPath, gitsync.LockShared); lockErr == nil {
			for _, c := range commits {
				if len(c.Parents) < 2 {
					continue
				}
				var branchSHAs []string
				p0 := c.Parents[0]
				for _, pSide := range c.Parents[1:] {
					revs, revErr := gitRevListRange(ctx, localPath, p0, pSide)
					if revErr == nil {
						branchSHAs = append(branchSHAs, revs...)
					}
				}
				mergeSideCommitsByMerge[c.SHA] = branchSHAs
				for _, s := range branchSHAs {
					sl := strings.ToLower(s)
					if _, ok := sideSeen[sl]; !ok {
						sideSeen[sl] = struct{}{}
						allSideSHAs = append(allSideSHAs, s)
					}
				}
			}
			_ = lock.Release()
		}
	}
	sideGateBySHA := make(map[string][]int)
	if len(allSideSHAs) > 0 {
		var sideGateRuns []models.MRCheckRun
		_ = a.db.WithContext(ctx).
			Where("git_repo_id = ? AND event_phase = ? AND head_commit_sha IN ?", repoID, models.MREventPhaseGate, allSideSHAs).
			Order("id DESC").
			Find(&sideGateRuns).Error
		for _, r := range sideGateRuns {
			if r.MRIID > 0 {
				sl := strings.ToLower(r.HeadCommitSHA)
				sideGateBySHA[sl] = append(sideGateBySHA[sl], r.MRIID)
			}
		}
	}

	allIIDSet := make(map[int]struct{})
	commitIIDs := make(map[string][]int, len(commits))
	uncoveredSHAs := make([]string, 0)

	for _, c := range commits {
		iidSet := make(map[int]struct{})
		// ① target.SourceMRIID 精确命中
		if hasToSchema && strings.EqualFold(c.SHA, toSHA) && toSchema.SourceMRIID != nil && *toSchema.SourceMRIID > 0 {
			iidSet[*toSchema.SourceMRIID] = struct{}{}
		}
		// ② MAIN_MERGE 记录命中
		for _, iid := range mainMergeBySHA[strings.ToLower(c.SHA)] {
			iidSet[iid] = struct{}{}
		}
		// ③ 提交信息中的 MR/PR 引用（兼容 Squash Merge）
		for _, iid := range extractMRIIDsFromMessage(c.Body) {
			iidSet[iid] = struct{}{}
		}
		// ④ Merge Commit 非首父分支链或直连 MR_GATE 命中
		for _, iid := range directGateBySHA[strings.ToLower(c.SHA)] {
			iidSet[iid] = struct{}{}
		}
		for _, sideSHA := range mergeSideCommitsByMerge[c.SHA] {
			for _, iid := range sideGateBySHA[strings.ToLower(sideSHA)] {
				iidSet[iid] = struct{}{}
			}
		}

		if len(iidSet) == 0 {
			uncoveredSHAs = append(uncoveredSHAs, shortSHA(c.SHA))
			continue
		}
		iids := make([]int, 0, len(iidSet))
		for iid := range iidSet {
			iids = append(iids, iid)
			allIIDSet[iid] = struct{}{}
		}
		sort.Ints(iids)
		commitIIDs[c.SHA] = iids
	}

	if len(allIIDSet) == 0 {
		return attrUpdatePayload{
			FromCommitSHA: fromSHA,
			ToCommitSHA:   toSHA,
			Status:        models.BreakingAttrDirectPushSuspected,
			Summary:       fmt.Sprintf("触及契约的提交 [%s] 未关联任何 MR 门禁记录，疑似绕过 MR 直推主干或未接入 MR Webhook", strings.Join(uncoveredSHAs, ", ")),
		}
	}

	allIIDs := make([]int, 0, len(allIIDSet))
	for iid := range allIIDSet {
		allIIDs = append(allIIDs, iid)
	}
	sort.Ints(allIIDs)

	// 查询各 IID 的最新 MR_GATE 运行记录（优先匹配同 Bundle，若无则退回全仓同 IID）
	var gateRuns []models.MRCheckRun
	_ = a.db.WithContext(ctx).
		Where("git_repo_id = ? AND event_phase = ? AND mr_iid IN ?", repoID, models.MREventPhaseGate, allIIDs).
		Order("id DESC").
		Find(&gateRuns).Error

	latestGateByIID := make(map[int]models.MRCheckRun)
	for _, run := range gateRuns {
		if existing, ok := latestGateByIID[run.MRIID]; !ok {
			latestGateByIID[run.MRIID] = run
		} else if bundleID != nil && *bundleID > 0 {
			if (existing.BundleID == nil || *existing.BundleID != *bundleID) && run.BundleID != nil && *run.BundleID == *bundleID {
				latestGateByIID[run.MRIID] = run
			}
		}
	}

	// 检查是否存在有 IID 但完全没有 MR_GATE 记录的提交（按未覆盖计）
	for _, c := range commits {
		iids := commitIIDs[c.SHA]
		if len(iids) == 0 {
			continue
		}
		hasGateForCommit := false
		for _, iid := range iids {
			if _, ok := latestGateByIID[iid]; ok {
				hasGateForCommit = true
				break
			}
		}
		if !hasGateForCommit {
			uncoveredSHAs = append(uncoveredSHAs, shortSHA(c.SHA))
		}
	}

	relatedRunIDs := make([]uint64, 0, len(latestGateByIID))
	var failedRun, overriddenRun, passedRun, pendingRun *models.MRCheckRun
	for _, iid := range allIIDs {
		run, ok := latestGateByIID[iid]
		if !ok {
			continue
		}
		relatedRunIDs = append(relatedRunIDs, run.ID)
		runCopy := run
		switch run.Status {
		case models.MRCheckStatusFailed:
			if failedRun == nil {
				failedRun = &runCopy
			}
		case models.MRCheckStatusOverridden:
			if overriddenRun == nil {
				overriddenRun = &runCopy
			}
		case models.MRCheckStatusPassed, models.MRCheckStatusWarn:
			if passedRun == nil {
				passedRun = &runCopy
			}
		default:
			if pendingRun == nil {
				pendingRun = &runCopy
			}
		}
	}

	// 优先级裁决：MR_FAILED_MERGED > DIRECT_PUSH_SUSPECTED > MR_OVERRIDDEN > MR_PASSED_UNDETECTED
	if failedRun != nil {
		iidCopy := failedRun.MRIID
		runIDCopy := failedRun.ID
		return attrUpdatePayload{
			FromCommitSHA:   fromSHA,
			ToCommitSHA:     toSHA,
			Status:          models.BreakingAttrMRFailedMerged,
			Summary:         fmt.Sprintf("命中未豁免失败的 MR !%d (CheckRun #%d)，门禁拦截状态下仍强合主干", failedRun.MRIID, failedRun.ID),
			PrimaryMRRunID:  &runIDCopy,
			PrimaryMRIID:    &iidCopy,
			RelatedMRRunIDs: relatedRunIDs,
		}
	}
	if len(uncoveredSHAs) > 0 {
		return attrUpdatePayload{
			FromCommitSHA:   fromSHA,
			ToCommitSHA:     toSHA,
			Status:          models.BreakingAttrDirectPushSuspected,
			Summary:         fmt.Sprintf("区间内存在未被 MR_GATE 门禁覆盖的提交 [%s]，疑似绕过 MR 直推主干或缺失门禁流水", strings.Join(uncoveredSHAs, ", ")),
			RelatedMRRunIDs: relatedRunIDs,
		}
	}
	if overriddenRun != nil {
		iidCopy := overriddenRun.MRIID
		runIDCopy := overriddenRun.ID
		return attrUpdatePayload{
			FromCommitSHA:   fromSHA,
			ToCommitSHA:     toSHA,
			Status:          models.BreakingAttrMROverridden,
			Summary:         fmt.Sprintf("经管理员豁免合入 MR !%d (CheckRun #%d)，审批备注: %s", overriddenRun.MRIID, overriddenRun.ID, strings.TrimSpace(overriddenRun.OverrideReason)),
			PrimaryMRRunID:  &runIDCopy,
			PrimaryMRIID:    &iidCopy,
			RelatedMRRunIDs: relatedRunIDs,
		}
	}
	if passedRun != nil {
		iidCopy := passedRun.MRIID
		runIDCopy := passedRun.ID
		return attrUpdatePayload{
			FromCommitSHA:   fromSHA,
			ToCommitSHA:     toSHA,
			Status:          models.BreakingAttrMRPassedUndetected,
			Summary:         fmt.Sprintf("关联 MR !%d (CheckRun #%d) 静态预检均通过但上线仍检出破坏性变更，存在基线漂移或多 MR 叠加漏检", passedRun.MRIID, passedRun.ID),
			PrimaryMRRunID:  &runIDCopy,
			PrimaryMRIID:    &iidCopy,
			RelatedMRRunIDs: relatedRunIDs,
		}
	}
	if pendingRun != nil {
		iidCopy := pendingRun.MRIID
		runIDCopy := pendingRun.ID
		return attrUpdatePayload{
			FromCommitSHA:   fromSHA,
			ToCommitSHA:     toSHA,
			Status:          models.BreakingAttrUnattributed,
			Summary:         fmt.Sprintf("关联 MR !%d (CheckRun #%d) 门禁状态为 %s，暂无法得出最终门禁归因", pendingRun.MRIID, pendingRun.ID, pendingRun.Status),
			PrimaryMRRunID:  &runIDCopy,
			PrimaryMRIID:    &iidCopy,
			RelatedMRRunIDs: relatedRunIDs,
		}
	}

	return attrUpdatePayload{
		FromCommitSHA:   fromSHA,
		ToCommitSHA:     toSHA,
		Status:          models.BreakingAttrUnattributed,
		Summary:         "未能匹配有效的 MR 门禁流水",
		RelatedMRRunIDs: relatedRunIDs,
	}
}

func extractMRIIDsFromMessage(msg string) []int {
	seen := make(map[int]struct{})
	var out []int
	for _, re := range []*regexp.Regexp{reGitLabMRRef, reGitHubPRMerge, reTrailingPRNum} {
		matches := re.FindAllStringSubmatch(msg, -1)
		for _, m := range matches {
			if len(m) < 2 {
				continue
			}
			if iid, err := strconv.Atoi(m[1]); err == nil && iid > 0 {
				if _, ok := seen[iid]; !ok {
					seen[iid] = struct{}{}
					out = append(out, iid)
				}
			}
		}
	}
	sort.Ints(out)
	return out
}

func gitCommitExists(ctx context.Context, localPath, sha string) bool {
	if strings.TrimSpace(sha) == "" {
		return false
	}
	_, _, err := gitsync.ExecCommandWithProcessGroup(ctx, "", "git", "-C", localPath, "cat-file", "-e", sha+"^{commit}")
	return err == nil
}

func gitIsAncestor(ctx context.Context, localPath, ancestorSHA, descendantSHA string) bool {
	if strings.TrimSpace(ancestorSHA) == "" || strings.TrimSpace(descendantSHA) == "" {
		return false
	}
	_, _, err := gitsync.ExecCommandWithProcessGroup(ctx, "", "git", "-C", localPath, "merge-base", "--is-ancestor", ancestorSHA, descendantSHA)
	return err == nil
}

func gitRevListRange(ctx context.Context, localPath, excludeSHA, includeSHA string) ([]string, error) {
	out, _, err := gitsync.ExecCommandWithProcessGroup(ctx, "", "git", "-C", localPath, "rev-list", excludeSHA+".."+includeSHA)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	res := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			res = append(res, ln)
		}
	}
	return res, nil
}

func gitLogFirstParentCommits(ctx context.Context, localPath, fromSHA, toSHA string, pathspecs []string) ([]parsedGitCommit, error) {
	args := []string{"-C", localPath, "log", "--first-parent", "-m", "--format=%H%x1f%P%x1f%B%x1e"}
	if fromSHA != "" {
		args = append(args, fromSHA+".."+toSHA)
	} else {
		args = append(args, "-n", "1", toSHA)
	}
	if len(pathspecs) > 0 {
		args = append(args, "--")
		args = append(args, pathspecs...)
	}

	out, _, err := gitsync.ExecCommandWithProcessGroup(ctx, "", "git", args...)
	if err != nil {
		return nil, err
	}
	rawRecords := strings.Split(string(out), "\x1e")
	seen := make(map[string]struct{})
	commits := make([]parsedGitCommit, 0, len(rawRecords))
	for _, rec := range rawRecords {
		rec = strings.TrimLeft(rec, "\r\n")
		if strings.TrimSpace(rec) == "" {
			continue
		}
		parts := strings.SplitN(rec, "\x1f", 3)
		if len(parts) < 2 {
			continue
		}
		sha := strings.TrimSpace(parts[0])
		if sha == "" {
			continue
		}
		if _, dup := seen[sha]; dup {
			continue
		}
		seen[sha] = struct{}{}
		var parents []string
		for _, p := range strings.Fields(parts[1]) {
			if p != "" {
				parents = append(parents, p)
			}
		}
		body := ""
		if len(parts) >= 3 {
			body = strings.TrimSpace(parts[2])
		}
		commits = append(commits, parsedGitCommit{
			SHA:     sha,
			Parents: parents,
			Body:    body,
		})
	}
	return commits, nil
}
