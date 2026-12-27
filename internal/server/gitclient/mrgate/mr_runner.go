package mrgate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"code-contract/internal/server/decoder"
	"code-contract/internal/server/gitclient/gitrepo"
	"code-contract/internal/server/gitclient/normalize"
	"code-contract/internal/server/hub"
	"code-contract/internal/server/linter"
	"code-contract/internal/server/notify"
	"code-contract/models"

	"google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

var (
	// ErrMRCheckRunNotFound 未找到指定的 MRCheckRun
	ErrMRCheckRunNotFound = errors.New("未找到指定的 MR 质量门禁检查记录")
	// ErrMROverrideForbiddenCompileFailed 严禁豁免存在语法或编译错误的 MR
	ErrMROverrideForbiddenCompileFailed = errors.New("当前 MR 存在 Protobuf 语法或链接编译错误，严禁强制豁免 (Approve with Override)")
	// ErrMROverrideInvalidState 仅 FAILED 状态的 MR 检查允许执行 Override
	ErrMROverrideInvalidState = errors.New("仅处于 FAILED 阻断状态的 MR 门禁流水允许执行 Override 豁免")
)

// MRExecuteInput 单 Bundle 的 MR 门禁检查或合入入参
type MRExecuteInput struct {
	Repo           *models.GitRepo
	Bundle         *models.GitProtoBundle
	MRIID          int
	EventPhase     string // MR_GATE | MAIN_MERGE
	MRTitle        string
	MRURL          string
	SourceBranch   string
	TargetBranch   string
	HeadCommitSHA  string
	TargetHeadSHA  string
	AuthorUsername string
	AuthorEmail    string
	PatchFiles     []MRPatchFile
}

// MRGateRunner Git MR 四合一质量门禁、原位评论回调、Override 与合入自动入池执行器
type MRGateRunner struct {
	db          *gorm.DB
	reg         *decoder.Registry
	broadcaster hub.EventBroadcaster
	notifier    *notify.Dispatcher
}

// NewMRGateRunner 创建 MR 质量门禁执行器
func NewMRGateRunner(db *gorm.DB, reg *decoder.Registry, broadcaster hub.EventBroadcaster) *MRGateRunner {
	if broadcaster == nil {
		broadcaster = hub.GetGlobalSSEBroker()
	}
	return &MRGateRunner{
		db:          db,
		reg:         reg,
		broadcaster: broadcaster,
		notifier:    notify.NewDispatcher(db, broadcaster),
	}
}

type overlayProtoSourceProvider struct {
	virtualTree map[string]string
	category    string
	fallback    decoder.ProtoSourceProvider
}

func (p *overlayProtoSourceProvider) ResolveProtoSource(ctx context.Context, cleanPath string) (*decoder.ProtoSourceEntry, error) {
	if p != nil && p.virtualTree != nil {
		if content, ok := p.virtualTree[cleanPath]; ok {
			return &decoder.ProtoSourceEntry{
				Category: p.category,
				Content:  []byte(content),
			}, nil
		}
	}
	if p != nil && p.fallback != nil {
		return p.fallback.ResolveProtoSource(ctx, cleanPath)
	}
	return nil, nil
}

func (r *MRGateRunner) broadcastMREvent(productID uint, eventType string, data any) {
	if r == nil || r.broadcaster == nil {
		return
	}
	if vid := models.PoolID(r.db); vid != 0 {
		evt := hub.UserSSEEvent{Event: eventType, ProductID: productID, VersionID: vid, Data: data}
		switch b := r.broadcaster.(type) {
		case interface{ BroadcastEvent(hub.UserSSEEvent) }:
			b.BroadcastEvent(evt)
		case *hub.SSEBroker:
			b.Dispatch(evt)
		}
		return
	}
	if pb, ok := r.broadcaster.(hub.ProductEventBroadcaster); ok {
		pb.BroadcastForProduct(productID, eventType, data)
		return
	}
	r.broadcaster.Broadcast(eventType, data)
}

func resolveMRProductID(repo *models.GitRepo, bundle *models.GitProtoBundle, run *models.MRCheckRun) uint {
	if run != nil && run.ProductID > 0 {
		return run.ProductID
	}
	if repo != nil && repo.ProductID != nil && *repo.ProductID > 0 {
		return *repo.ProductID
	}
	if bundle != nil && bundle.ProductID > 0 {
		return bundle.ProductID
	}
	return 0
}

// CreateOrGetCheckRun 按 uk_contract_mr_dedup 幂等创建或复用 MRCheckRun 记录
// 返回 (run, alreadyExisted, err)
func (r *MRGateRunner) CreateOrGetCheckRun(ctx context.Context, in MRExecuteInput) (*models.MRCheckRun, bool, error) {
	if r == nil || r.db == nil {
		return nil, false, errors.New("MRGateRunner 未初始化")
	}
	if in.Repo == nil || in.Repo.ID == 0 {
		return nil, false, gitrepo.ErrGitRepoNotFound
	}
	phase := strings.ToUpper(strings.TrimSpace(in.EventPhase))
	if phase != models.MREventPhaseMainMerge {
		phase = models.MREventPhaseGate
	}
	headSHA := strings.TrimSpace(in.HeadCommitSHA)
	if headSHA == "" {
		headSHA = "HEAD"
	}
	targetSHA := strings.TrimSpace(in.TargetHeadSHA)

	var bundleIDPtr *uint64
	var bundleIDOrZero uint64
	if in.Bundle != nil && in.Bundle.ID > 0 {
		bID := in.Bundle.ID
		bundleIDPtr = &bID
		bundleIDOrZero = bID
	}

	var existing models.MRCheckRun
	var baseline string
	vid := models.PoolID(r.db)
	if vid != 0 {
		if in.Repo.VersionID != vid {
			return nil, false, models.ErrVersionConflict
		}
		if err := r.db.WithContext(ctx).Model(&models.ProductVersion{}).Where("id=?", vid).Select("active_fingerprint").Take(&baseline).Error; err != nil {
			return nil, false, err
		}
	}
	lookup := func(out *models.MRCheckRun) error {
		q := r.db.WithContext(ctx).Where("git_repo_id=? AND COALESCE(bundle_id,0)=? AND event_phase=? AND head_commit_sha=? AND target_head_sha=?", in.Repo.ID, bundleIDOrZero, phase, headSHA, targetSHA)
		if vid != 0 {
			q = q.Where("mr_iid=? AND target_branch=? AND baseline_fingerprint=?", in.MRIID, in.TargetBranch, baseline)
		}
		return q.First(out).Error
	}
	findErr := lookup(&existing)
	if findErr != nil && !errors.Is(findErr, gorm.ErrRecordNotFound) {
		return nil, false, findErr
	}
	if findErr == nil && existing.ID > 0 {
		return &existing, true, nil
	}

	// 查找同 (git_repo_id, mr_iid, COALESCE(bundle_id, 0)) 最近一次已创建的 remote_comment_id 以实现原位更新
	var prevCommentRun models.MRCheckRun
	var inheritedCommentID string
	if err := r.db.WithContext(ctx).
		Select("id", "remote_comment_id").
		Where("git_repo_id = ? AND mr_iid = ? AND COALESCE(bundle_id, 0) = ? AND remote_comment_id <> ''",
			in.Repo.ID, in.MRIID, bundleIDOrZero).
		Order("id DESC").
		Limit(1).
		Find(&prevCommentRun).Error; err == nil && prevCommentRun.RemoteCommentID != "" {
		inheritedCommentID = prevCommentRun.RemoteCommentID
	}

	srcBranch := strings.TrimSpace(in.SourceBranch)
	if srcBranch == "" {
		srcBranch = "mr-source"
	}
	tgtBranch := strings.TrimSpace(in.TargetBranch)
	if tgtBranch == "" {
		tgtBranch = in.Repo.DefaultBranch
		if tgtBranch == "" {
			tgtBranch = "main"
		}
	}

	pid := resolveMRProductID(in.Repo, in.Bundle, nil)
	run := &models.MRCheckRun{
		BaselineFingerprint:   baseline,
		ProductID:             pid,
		GitRepoID:             in.Repo.ID,
		BundleID:              bundleIDPtr,
		MRIID:                 in.MRIID,
		EventPhase:            phase,
		MRTitle:               strings.TrimSpace(in.MRTitle),
		MRURL:                 strings.TrimSpace(in.MRURL),
		SourceBranch:          srcBranch,
		TargetBranch:          tgtBranch,
		HeadCommitSHA:         headSHA,
		TargetHeadSHA:         targetSHA,
		AuthorUsername:        strings.TrimSpace(in.AuthorUsername),
		AuthorEmail:           strings.TrimSpace(in.AuthorEmail),
		Status:                models.MRCheckStatusPending,
		ChangedProtoFilesJSON: datatypes.JSON([]byte(`[]`)),
		BreakingDetailsJSON:   datatypes.JSON([]byte(`[]`)),
		AffectedModulesJSON:   datatypes.JSON([]byte(`[]`)),
		RemoteCommentID:       inheritedCommentID,
		AttemptCount:          1,
	}

	if createErr := r.db.WithContext(ctx).Create(run).Error; createErr != nil {
		// 并发竞态下若已被另一个 worker 插入，重新查询返回既有记录
		var raced models.MRCheckRun
		if qErr := lookup(&raced); qErr == nil && raced.ID > 0 {
			return &raced, true, nil
		}
		return nil, false, createErr
	}
	return run, false, nil
}

// CreateAndExecuteBundleRun 幂等创建并同步执行单 Bundle 的四合一门禁检查（或合入自动编译）
func (r *MRGateRunner) CreateAndExecuteBundleRun(ctx context.Context, in MRExecuteInput) (*models.MRCheckRun, error) {
	run, existed, err := r.CreateOrGetCheckRun(ctx, in)
	if err != nil {
		return nil, err
	}
	if existed && (run.Status == models.MRCheckStatusPassed || run.Status == models.MRCheckStatusWarn ||
		run.Status == models.MRCheckStatusFailed || run.Status == models.MRCheckStatusOverridden) {
		return run, nil
	}
	return r.ExecuteCheckRun(ctx, run.ID, in.PatchFiles, false)
}

func (r *MRGateRunner) checkBaseline(ctx context.Context, run *models.MRCheckRun) error {
	if run.VersionID == 0 {
		return nil
	}
	if models.PoolID(r.db) != run.VersionID {
		return models.ErrVersionConflict
	}
	var n int64
	if err := r.db.WithContext(ctx).Model(&models.ProductVersion{}).Where("id=? AND product_id=? AND status=? AND active_fingerprint=?", run.VersionID, run.ProductID, models.VersionActive, run.BaselineFingerprint).Count(&n).Error; err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("MR 契约基线已切换，请重新触发检查: %w", models.ErrVersionConflict)
	}
	return nil
}

// ExecuteCheckRun 执行指定 MRCheckRun 的四合一流水线：
// (1) 基线+补丁虚拟树合并 -> (2) 纯 Go protocompile 语法与导入链接编译 ->
// (3) Linter 静态规则 + 词库 + 3s LLM + AST 结构体重复探测 ->
// (4) F-26 破坏性变更检测 + BASE_LIB 反向 import 穿透影响面分析 ->
// (5) Git MR 原位评论更新与 Commit Status 回写 -> (6) 通知与 MAIN_MERGE 自动入池
func (r *MRGateRunner) ExecuteCheckRun(ctx context.Context, runID uint64, patchFiles []MRPatchFile, isRerun bool) (*models.MRCheckRun, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("MRGateRunner 未初始化")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var run models.MRCheckRun
	if err := r.db.WithContext(ctx).First(&run, runID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrMRCheckRunNotFound
		}
		return nil, err
	}

	var repo models.GitRepo
	if err := r.db.WithContext(ctx).First(&repo, run.GitRepoID).Error; err != nil {
		return nil, gitrepo.ErrGitRepoNotFound
	}

	if err := r.checkBaseline(ctx, &run); err != nil {
		return nil, err
	}
	pid := resolveMRProductID(&repo, nil, &run)
	var bundle models.GitProtoBundle
	if run.BundleID != nil && *run.BundleID > 0 {
		if err := r.db.WithContext(ctx).First(&bundle, *run.BundleID).Error; err != nil {
			return nil, gitrepo.ErrGitBundleNotFound
		}
	} else {
		var firstBundle models.GitProtoBundle
		if err := r.db.WithContext(ctx).Where("git_repo_id = ?", repo.ID).Order("id ASC").First(&firstBundle).Error; err == nil {
			bundle = firstBundle
		} else {
			bundle = models.GitProtoBundle{
				ProductID:        pid,
				GitRepoID:        repo.ID,
				BundleName:       "default",
				TargetSchemaName: repo.Name,
				Category:         models.ProtoCategoryBusiness,
				SubdirPath:       ".",
			}
		}
	}
	pid = resolveMRProductID(&repo, &bundle, &run)

	startedAt := time.Now().UTC()
	attempt := run.AttemptCount
	if isRerun {
		attempt++
	}
	runUpdates := map[string]any{
		"status":          models.MRCheckStatusRunning,
		"started_at":      &startedAt,
		"attempt_count":   attempt,
		"overridden_by":   nil,
		"override_reason": "",
		"overridden_at":   nil,
	}
	if err := r.db.WithContext(ctx).Model(&run).Updates(runUpdates).Error; err != nil {
		return nil, err
	}
	run.Status = models.MRCheckStatusRunning
	run.StartedAt = &startedAt
	run.AttemptCount = attempt
	run.OverriddenBy = nil
	run.OverrideReason = ""
	run.OverriddenAt = nil

	r.broadcastMREvent(pid, "mr_gate.updated", run)

	// 若未直接内联 PatchFiles（如重跑或仅含元数据的 Webhook），尝试通过 REST API 拉取远端分支或恢复已存变更清单
	effectivePatches := patchFiles
	if len(effectivePatches) == 0 {
		effectivePatches = r.fetchFallbackPatchFiles(ctx, &repo, &bundle, &run)
	} else {
		effectivePatches = r.enrichMissingPatchContents(ctx, &repo, &run, effectivePatches)
	}

	// Step 1: 合并 DB 目标分支活跃基线 + MR 变更补丁生成完整内存虚拟树
	if run.VersionID != 0 {
		if len(effectivePatches) == 0 {
			return r.failRunWithCompileError(ctx, &run, &repo, &bundle, startedAt, nil, "未取得 MR 提交内容，无法检查")
		}
		for _, p := range effectivePatches {
			if !strings.EqualFold(p.ChangeType, MRChangeDeleted) && strings.HasSuffix(p.effectiveNewPath(), ".proto") && strings.TrimSpace(p.Content) == "" {
				return r.failRunWithCompileError(ctx, &run, &repo, &bundle, startedAt, nil, "MR 变更缺少 Proto 正文")
			}
		}
	}
	virtualTree, changedFiles, vtErr := BuildMRVirtualTree(r.db, &bundle, effectivePatches)
	if vtErr != nil {
		return r.failRunWithCompileError(ctx, &run, &repo, &bundle, startedAt, nil, vtErr.Error())
	}
	if len(changedFiles) == 0 && len(run.ChangedProtoFilesJSON) > 2 {
		var savedChanged []string
		if json.Unmarshal(run.ChangedProtoFilesJSON, &savedChanged) == nil {
			changedFiles = savedChanged
		}
	}

	// Step 1.5 (ADR-26 / ADR-27): 加载激活治理配置并使用 normalize.RuleBasedNormalizer 执行清洗 + 语法门禁（失败标记 normalize_failed=true，严禁 Override）
	snap, err := normalize.LoadActiveGovernanceConfigForProduct(ctx, r.db, pid)
	if err != nil {
		return r.failRunWithNormalizeError(ctx, &run, &repo, &bundle, startedAt, changedFiles, "NORMALIZE_FAILED: 加载产品治理配置失败: "+err.Error())
	}
	mrNorm := normalize.NewRuleBasedNormalizer(&snap.Doc)
	mrAuxJSON := normalize.BuildEffectiveRepoAuxJSON(repo, &snap.Doc)
	normReport, normErr := NormalizeAndValidateMRTree(ctx, &repo, &bundle, virtualTree, changedFiles, mrNorm, mrAuxJSON)
	if normErr != nil {
		return r.failRunWithNormalizeError(ctx, &run, &repo, &bundle, startedAt, changedFiles, "NORMALIZE_FAILED: "+normErr.Error())
	}
	if normReport != nil && normReport.NormalizedTree != nil {
		virtualTree = normReport.NormalizedTree
	}

	// Step 2: 纯 Go protocompile 语法与跨包导入链接编译
	var compiled *decoder.CompileProtoOutput
	compilePassed := true
	compileErrorText := ""

	dbSourceProvider := decoder.NewDBProtoSourceProviderForProduct(r.db, pid)
	overlayProvider := &overlayProtoSourceProvider{
		virtualTree: virtualTree,
		category:    bundle.Category,
		fallback:    dbSourceProvider,
	}

	if len(virtualTree) > 0 {
		compOut, compErr := decoder.CompileProtoBundle(ctx, nil, decoder.CompileProtoBundleInput{
			ProductID:        pid,
			Name:             bundle.TargetSchemaName,
			Category:         bundle.Category,
			VersionTag:       gitrepo.ShortCommitTag(run.HeadCommitSHA),
			Files:            virtualTree,
			ProtoIncludeDirs: bundle.IncludeDirs(),
			EntryPoints:      bundle.EntryFiles(),
			SourceProvider:   overlayProvider,
		})
		if compErr != nil {
			compilePassed = false
			compileErrorText = compErr.Error()
		} else {
			compiled = compOut
		}
	}

	// Step 3: 静态检查 + 标准词库 + 3s 熔断 LLM + 三护栏 AST 结构体重复探测 (Jaccard >= 0.85)
	var checkReport *models.CheckReport
	var lintErrCnt, lintWarnCnt, dupGroupCnt int
	if len(virtualTree) > 0 {
		paths := make([]string, 0, len(virtualTree))
		for p := range virtualTree {
			paths = append(paths, p)
		}
		sort.Strings(paths)

		var scID uint64
		if bundle.LastSchemaID != nil {
			scID = *bundle.LastSchemaID
		}
		lintSources := make([]linter.SourceInput, 0, len(paths))
		for _, p := range paths {
			lintSources = append(lintSources, linter.SourceInput{
				ProtoFile: p,
				Content:   virtualTree[p],
				Category:  bundle.Category,
				SchemaID:  scID,
			})
		}

		repoIDCopy := repo.ID
		var bundleIDPtr *uint64
		if bundle.ID > 0 {
			bID := bundle.ID
			bundleIDPtr = &bID
		}
		report, scanErr := linter.RunAndPersistScan(ctx, linter.ScanRequest{
			DB:                r.db,
			ProductID:         pid,
			TriggerSource:     models.CheckTriggerMRGate,
			GitRepoID:         &repoIDCopy,
			BundleID:          bundleIDPtr,
			SchemaID:          bundle.LastSchemaID,
			Sources:           lintSources,
			IncludeDuplicates: true,
			IncludeLLM:        true,
		})
		if run.VersionID != 0 && (scanErr != nil || report == nil) {
			return nil, fmt.Errorf("门禁扫描失败: %w", scanErr)
		}
		if scanErr == nil && report != nil {
			checkReport = report
			lintErrCnt = report.ErrorCount
			lintWarnCnt = report.WarningCount
			dupGroupCnt = report.DuplicateGroupCount
			if updErr := r.db.WithContext(ctx).Model(report).Update("mr_check_run_id", run.ID).Error; updErr != nil {
				log.Printf("[mr-gate] 绑定 CheckReport #%d 至 MRCheckRun #%d 失败: %v", report.ID, run.ID, updErr)
			}
		}
	}

	// Step 4: F-26 破坏性变更检测与 BASE_LIB 反向 import 穿透影响面分析 + ADR-18/M32 权威 SHARED 现网影响面
	var breakingViolations []decoder.BreakingRuleViolation
	var affectedDependents []decoder.AffectedDependent
	var liveImpacts []MRLiveImpactItem
	if compilePassed && (compiled != nil || run.VersionID != 0 && len(changedFiles) > 0) {
		oldOwnFiles := r.loadBaselineDescriptorFiles(ctx, &bundle)
		if len(oldOwnFiles) > 0 {
			var newOwnFiles []*descriptorpb.FileDescriptorProto
			if compiled != nil {
				newOwnFiles = extractOwnDescriptorFiles(compiled.DescriptorBytes, compiled.OwnProtoFiles)
			}
			breakingViolations = decoder.DetectBreakingChanges(oldOwnFiles, newOwnFiles)
		}
		if len(breakingViolations) > 0 {
			affectedDependents = decoder.FindAffectedDependentsForProduct(r.db, pid, breakingViolations)
			if len(affectedDependents) == 0 && bundle.Category == models.ProtoCategoryBaseLib {
				affectedDependents = r.resolveBaseLibDependentsFromProtoFiles(ctx, pid, changedFiles)
			}
			liveImpacts = r.QueryAuthoritativeLiveImpactForProduct(ctx, pid, breakingViolations)
		} else if bundle.Category == models.ProtoCategoryBaseLib && len(changedFiles) > 0 {
			affectedDependents = r.resolveBaseLibDependentsFromProtoFiles(ctx, pid, changedFiles)
		}
	}

	// Step 5: 综合裁决 Status
	finalStatus := models.MRCheckStatusPassed
	switch {
	case !compilePassed || lintErrCnt > 0 || len(breakingViolations) > 0:
		finalStatus = models.MRCheckStatusFailed
	case lintWarnCnt > 0 || dupGroupCnt > 0:
		finalStatus = models.MRCheckStatusWarn
	default:
		finalStatus = models.MRCheckStatusPassed
	}

	changedBytes, _ := json.Marshal(nonNilStrings(changedFiles))
	breakingBytes, _ := json.Marshal(nonNilBreaking(breakingViolations))
	affectedBytes, _ := json.Marshal(nonNilAffected(affectedDependents))

	completedAt := time.Now().UTC()
	durationMs := int(completedAt.Sub(startedAt).Milliseconds())
	if durationMs < 0 {
		durationMs = 0
	}

	var reportIDPtr *uint64
	if checkReport != nil && checkReport.ID > 0 {
		rID := checkReport.ID
		reportIDPtr = &rID
	}

	// Step 6: 远端 Git MR 原位评论 Upsert (remote_comment_id) + Commit Status 回写
	commentBody := buildMRBotCommentMarkdown(&run, &bundle, finalStatus, compilePassed, compileErrorText,
		lintErrCnt, lintWarnCnt, dupGroupCnt, breakingViolations, affectedDependents, liveImpacts, checkReport)
	remoteCommentID := r.upsertRemoteMRComment(ctx, &repo, run.MRIID, run.RemoteCommentID, commentBody)
	if remoteCommentID == "" {
		remoteCommentID = run.RemoteCommentID
	}
	r.postRemoteCommitStatus(ctx, &repo, &bundle, run.HeadCommitSHA, finalStatus)

	// Step 7: 持久化 MRCheckRun 结果
	finalUpdates := map[string]any{
		"status":                 finalStatus,
		"normalize_failed":       false,
		"compile_passed":         compilePassed,
		"lint_error_count":       lintErrCnt,
		"lint_warning_count":     lintWarnCnt,
		"duplicate_group_count":  dupGroupCnt,
		"breaking_change_count":  len(breakingViolations),
		"affected_modules_count": len(affectedDependents),
		"changed_proto_files":    datatypes.JSON(changedBytes),
		"compile_error_text":     compileErrorText,
		"breaking_details":       datatypes.JSON(breakingBytes),
		"affected_modules":       datatypes.JSON(affectedBytes),
		"check_report_id":        reportIDPtr,
		"remote_comment_id":      remoteCommentID,
		"duration_ms":            durationMs,
		"completed_at":           &completedAt,
	}
	if err := r.db.WithContext(ctx).Model(&run).Updates(finalUpdates).Error; err != nil {
		return nil, err
	}

	if err := r.db.WithContext(ctx).Preload("GitRepo").Preload("Bundle").Preload("CheckReport").First(&run, run.ID).Error; err != nil {
		log.Printf("[mr-gate] 重新加载 MRCheckRun #%d 失败: %v", run.ID, err)
	}

	// Step 8: 若处于 MAIN_MERGE 合入主干阶段且编译通过，自动同步源文件并编译生成 GIT_MR_AUTO ProtoSchema
	var publishedSchema *models.ProtoSchema
	if run.VersionID == 0 && run.EventPhase == models.MREventPhaseMainMerge && compilePassed && bundle.ID > 0 && len(virtualTree) > 0 {
		publishedSchema = r.syncAndPublishMergedBundle(ctx, &repo, &bundle, &run, virtualTree)
	}

	// Step 9: 广播 SSE 与触发精准通知/邮件
	r.broadcastMREvent(pid, "mr_gate.updated", run)
	r.broadcastMREvent(pid, "mr_gate.completed", run)
	r.dispatchMRNotifications(ctx, &repo, &bundle, &run, breakingViolations, affectedDependents, publishedSchema)

	return &run, nil
}

// ApplyAdminOverride 执行管理员强制豁免 (Approve with Override)
// 严禁豁免 compile_passed == false 的语法/链接错误！
func (r *MRGateRunner) ApplyAdminOverride(
	ctx context.Context,
	runID uint64,
	operatorID uint,
	operatorName string,
	reason string,
) (*models.MRCheckRun, models.MRCheckRun, error) {
	if r == nil || r.db == nil {
		return nil, models.MRCheckRun{}, errors.New("MRGateRunner 未初始化")
	}
	var run models.MRCheckRun
	if err := r.db.WithContext(ctx).First(&run, runID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, models.MRCheckRun{}, ErrMRCheckRunNotFound
		}
		return nil, models.MRCheckRun{}, err
	}
	beforeSnapshot := run
	if err := r.checkBaseline(ctx, &run); err != nil {
		return nil, beforeSnapshot, err
	}

	// 核心红线：normalize.Normalizer 语法清洗失败 (normalize_failed == true) 或编译链接失败 (compile_passed == false) 绝不允许豁免！
	if run.NormalizeFailed || !run.CompilePassed {
		return nil, beforeSnapshot, ErrMROverrideForbiddenCompileFailed
	}
	if run.Status != models.MRCheckStatusFailed {
		return nil, beforeSnapshot, ErrMROverrideInvalidState
	}

	var repo models.GitRepo
	if err := r.db.WithContext(ctx).First(&repo, run.GitRepoID).Error; err != nil {
		return nil, beforeSnapshot, gitrepo.ErrGitRepoNotFound
	}
	var bundle models.GitProtoBundle
	if run.BundleID != nil && *run.BundleID > 0 {
		if err := r.db.WithContext(ctx).First(&bundle, *run.BundleID).Error; err != nil {
			log.Printf("[mr-gate] 读取关联 Bundle #%d 失败: %v", *run.BundleID, err)
		}
	}

	now := time.Now().UTC()
	cleanReason := strings.TrimSpace(reason)
	updates := map[string]any{
		"status":          models.MRCheckStatusOverridden,
		"overridden_by":   &operatorID,
		"override_reason": cleanReason,
		"overridden_at":   &now,
	}
	if err := r.db.WithContext(ctx).Model(&run).Updates(updates).Error; err != nil {
		return nil, beforeSnapshot, err
	}
	run.Status = models.MRCheckStatusOverridden
	run.OverriddenBy = &operatorID
	run.OverrideReason = cleanReason
	run.OverriddenAt = &now

	// 更新远端 Git 评论（追加 Override 豁免横幅）并将 Commit Status 翻转为 success
	overrideComment := fmt.Sprintf("### ⚠️ [CodeContract Protobuf 门禁] 已由管理员强制豁免 (OVERRIDDEN)\n\n"+
		"- **MR**: `!%d` (%s)\n"+
		"- **Commit**: `%s`\n"+
		"- **豁免操作人**: `%s` (ID: %d)\n"+
		"- **豁免原因**: %s\n"+
		"- **豁免时间**: %s\n",
		run.MRIID, run.MRTitle, shortSHA(run.HeadCommitSHA), operatorName, operatorID, cleanReason, now.Format(time.RFC3339))
	remoteCommentID := r.upsertRemoteMRComment(ctx, &repo, run.MRIID, run.RemoteCommentID, overrideComment)
	if remoteCommentID != "" && remoteCommentID != run.RemoteCommentID {
		if err := r.db.WithContext(ctx).Model(&run).Update("remote_comment_id", remoteCommentID).Error; err != nil {
			log.Printf("[mr-gate] 更新 remote_comment_id 失败: %v", err)
		}
		run.RemoteCommentID = remoteCommentID
	}
	r.postRemoteCommitStatus(ctx, &repo, &bundle, run.HeadCommitSHA, models.MRCheckStatusOverridden)

	if err := r.db.WithContext(ctx).Preload("GitRepo").Preload("Bundle").Preload("CheckReport").First(&run, run.ID).Error; err != nil {
		log.Printf("[mr-gate] 重新加载 MRCheckRun #%d 失败: %v", run.ID, err)
	}

	r.broadcastMREvent(run.ProductID, "mr_gate.updated", run)

	// 通知受影响模块负责人与 MR 作者：门禁已被管理员豁免放行
	if r.notifier != nil {
		var affected []decoder.AffectedDependent
		if err := json.Unmarshal(run.AffectedModulesJSON, &affected); err != nil {
			affected = nil
		}
		modIDs := make([]uint64, 0, len(affected))
		for _, a := range affected {
			if a.ModuleID > 0 {
				modIDs = append(modIDs, a.ModuleID)
			}
		}
		rcpts := notify.ResolveRecipientUserIDsForModules(r.db, modIDs, run.AuthorUsername, run.AuthorEmail, true)
		var toEmails []string
		if strings.Contains(run.AuthorEmail, "@") {
			toEmails = append(toEmails, run.AuthorEmail)
		}
		if _, err := r.notifier.DispatchSync(ctx, notify.DispatchInput{
			ProductID:        run.ProductID,
			RecipientUserIDs: rcpts,
			ToEmails:         toEmails,
			Category:         models.NotifCategoryMRGatePassed,
			Severity:         models.NotifSeverityWarning,
			Title:            fmt.Sprintf("[MR !%d] 契约门禁已由管理员 %s 强制豁免放行", run.MRIID, operatorName),
			BodyMarkdown:     overrideComment,
			LinkURL:          fmt.Sprintf("/proto-governance?gov_tab=mr-gates&runId=%d", run.ID),
			SourceType:       models.NotifSourceMRCheckRun,
			SourceID:         run.ID,
			Metadata: map[string]any{
				"mr_iid":          run.MRIID,
				"overridden_by":   operatorName,
				"override_reason": cleanReason,
			},
		}); err != nil {
			log.Printf("[mr-gate] 发送 Override 通知失败: %v", err)
		}
	}

	return &run, beforeSnapshot, nil
}

func (r *MRGateRunner) failRunWithCompileError(
	ctx context.Context,
	run *models.MRCheckRun,
	repo *models.GitRepo,
	bundle *models.GitProtoBundle,
	startedAt time.Time,
	changedFiles []string,
	errMsg string,
) (*models.MRCheckRun, error) {
	return r.failRunWithErrorDetails(ctx, run, repo, bundle, startedAt, changedFiles, errMsg, false)
}

func (r *MRGateRunner) failRunWithNormalizeError(
	ctx context.Context,
	run *models.MRCheckRun,
	repo *models.GitRepo,
	bundle *models.GitProtoBundle,
	startedAt time.Time,
	changedFiles []string,
	errMsg string,
) (*models.MRCheckRun, error) {
	return r.failRunWithErrorDetails(ctx, run, repo, bundle, startedAt, changedFiles, errMsg, true)
}

func (r *MRGateRunner) failRunWithErrorDetails(
	ctx context.Context,
	run *models.MRCheckRun,
	repo *models.GitRepo,
	bundle *models.GitProtoBundle,
	startedAt time.Time,
	changedFiles []string,
	errMsg string,
	normalizeFailed bool,
) (*models.MRCheckRun, error) {
	completedAt := time.Now().UTC()
	durationMs := int(completedAt.Sub(startedAt).Milliseconds())
	changedBytes, _ := json.Marshal(nonNilStrings(changedFiles))

	commentBody := buildMRBotCommentMarkdown(run, bundle, models.MRCheckStatusFailed, false, errMsg, 0, 0, 0, nil, nil, nil, nil)
	remoteCommentID := r.upsertRemoteMRComment(ctx, repo, run.MRIID, run.RemoteCommentID, commentBody)
	if remoteCommentID == "" {
		remoteCommentID = run.RemoteCommentID
	}
	r.postRemoteCommitStatus(ctx, repo, bundle, run.HeadCommitSHA, models.MRCheckStatusFailed)

	updates := map[string]any{
		"status":              models.MRCheckStatusFailed,
		"normalize_failed":    normalizeFailed,
		"compile_passed":      false,
		"compile_error_text":  errMsg,
		"changed_proto_files": datatypes.JSON(changedBytes),
		"remote_comment_id":   remoteCommentID,
		"duration_ms":         durationMs,
		"completed_at":        &completedAt,
	}
	if err := r.db.WithContext(ctx).Model(run).Updates(updates).Error; err != nil {
		return nil, err
	}
	if err := r.db.WithContext(ctx).Preload("GitRepo").Preload("Bundle").First(run, run.ID).Error; err != nil {
		log.Printf("[mr-gate] 重新加载 MRCheckRun #%d 失败: %v", run.ID, err)
	}
	r.broadcastMREvent(run.ProductID, "mr_gate.updated", *run)
	r.broadcastMREvent(run.ProductID, "mr_gate.completed", *run)
	r.dispatchMRNotifications(ctx, repo, bundle, run, nil, nil, nil)
	return run, nil
}
