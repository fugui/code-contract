package mrgate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"code-contract/internal/server/decoder"
	"code-contract/internal/server/gitclient/gitrepo"
	"code-contract/internal/server/notify"
	"code-contract/internal/server/security"
	"code-contract/models"
)

func (r *MRGateRunner) dispatchMRNotifications(
	ctx context.Context,
	repo *models.GitRepo,
	bundle *models.GitProtoBundle,
	run *models.MRCheckRun,
	breaking []decoder.BreakingRuleViolation,
	affected []decoder.AffectedDependent,
	publishedSchema *models.ProtoSchema,
) {
	if r == nil || r.notifier == nil || run == nil {
		return
	}

	modIDs := make([]uint64, 0, len(affected))
	for _, a := range affected {
		if a.ModuleID > 0 {
			modIDs = append(modIDs, a.ModuleID)
		}
	}
	rcptUserIDs := notify.ResolveRecipientUserIDsForModules(r.db, modIDs, run.AuthorUsername, run.AuthorEmail, true)
	var toEmails []string
	if strings.Contains(run.AuthorEmail, "@") {
		toEmails = append(toEmails, run.AuthorEmail)
	}

	linkURL := fmt.Sprintf("/proto-governance?gov_tab=mr-gates&runId=%d", run.ID)
	meta := map[string]any{
		"run_id":        run.ID,
		"git_repo_id":   repo.ID,
		"repo_name":     repo.Name,
		"bundle_name":   bundle.BundleName,
		"mr_iid":        run.MRIID,
		"event_phase":   run.EventPhase,
		"status":        run.Status,
		"source_branch": run.SourceBranch,
		"target_branch": run.TargetBranch,
	}

	if run.EventPhase == models.MREventPhaseMainMerge && publishedSchema != nil {
		title := fmt.Sprintf("[契约发布] MR !%d 合入已生成 %s v%d (%s)", run.MRIID, publishedSchema.Name, publishedSchema.Version, publishedSchema.VersionTag)
		body := fmt.Sprintf("Git 仓库 **%s** 的 Merge Request `!%d` (%s) 已合入 `%s`，自动编译入池契约 **%s v%d**（激活状态：`%v`）。",
			repo.Name, run.MRIID, run.MRTitle, run.TargetBranch, publishedSchema.Name, publishedSchema.Version, publishedSchema.IsActive)
		if _, err := r.notifier.DispatchSync(ctx, notify.DispatchInput{
			ProductID:        run.ProductID,
			RecipientUserIDs: rcptUserIDs,
			ToEmails:         toEmails,
			Category:         models.NotifCategorySchemaPublished,
			Severity:         models.NotifSeverityInfo,
			Title:            title,
			BodyMarkdown:     body,
			LinkURL:          linkURL,
			SourceType:       models.NotifSourceProtoSchema,
			SourceID:         publishedSchema.ID,
			Metadata:         meta,
		}); err != nil {
			log.Printf("[mr-gate] 发送 SchemaPublished 通知失败: %v", err)
		}
		return
	}

	// 根据门禁结果确定通知分类与级别
	var category, severity, title string
	switch {
	case len(breaking) > 0:
		category = models.NotifCategoryBreakingAlert
		severity = models.NotifSeverityCritical
		title = fmt.Sprintf("[MR !%d 阻断] %s 检测到 %d 项破坏性契约变更（波及 %d 个下游模块）",
			run.MRIID, bundle.TargetSchemaName, len(breaking), len(affected))
	case bundle.Category == models.ProtoCategoryBaseLib && len(affected) > 0 && run.Status != models.MRCheckStatusPassed:
		category = models.NotifCategoryBaseLibImpact
		severity = models.NotifSeverityWarning
		title = fmt.Sprintf("[公共库波及预警] MR !%d 变更 BASE_LIB %s 波及 %d 个下游模块",
			run.MRIID, bundle.TargetSchemaName, len(affected))
	case run.Status == models.MRCheckStatusFailed:
		category = models.NotifCategoryMRGateBlocked
		severity = models.NotifSeverityCritical
		title = fmt.Sprintf("[MR !%d 阻断] %s 契约四合一门禁未通过 (编译:%v / 错误:%d)",
			run.MRIID, bundle.TargetSchemaName, run.CompilePassed, run.LintErrorCount)
	case run.DuplicateGroupCount > 0:
		category = models.NotifCategoryDuplicateWarn
		severity = models.NotifSeverityWarning
		title = fmt.Sprintf("[MR !%d 告警] %s 检出 %d 组高相似重复结构体",
			run.MRIID, bundle.TargetSchemaName, run.DuplicateGroupCount)
	default:
		category = models.NotifCategoryMRGatePassed
		severity = models.NotifSeverityInfo
		title = fmt.Sprintf("[MR !%d 通过] %s 契约质量门禁检查通过", run.MRIID, bundle.TargetSchemaName)
	}

	bodyMD := fmt.Sprintf("仓库 **%s** (`%s -> %s`) MR `!%d` **%s** 门禁结果：**%s**\n\n"+
		"- 编译通过：`%v`\n- 静态错误：`%d` 项 / 警告：`%d` 项\n- 重复结构体簇：`%d` 组\n- 破坏性变更：`%d` 项（受影响下游模块：`%d` 个）",
		repo.Name, run.SourceBranch, run.TargetBranch, run.MRIID, run.MRTitle, run.Status,
		run.CompilePassed, run.LintErrorCount, run.LintWarningCount, run.DuplicateGroupCount,
		len(breaking), len(affected))
	if !run.CompilePassed && run.CompileErrorText != "" {
		bodyMD += "\n- 编译诊断：`" + run.CompileErrorText + "`"
	}

	if _, err := r.notifier.DispatchSync(ctx, notify.DispatchInput{
		ProductID:        run.ProductID,
		RecipientUserIDs: rcptUserIDs,
		ToEmails:         toEmails,
		Category:         category,
		Severity:         severity,
		Title:            title,
		BodyMarkdown:     bodyMD,
		LinkURL:          linkURL,
		SourceType:       models.NotifSourceMRCheckRun,
		SourceID:         run.ID,
		Metadata:         meta,
	}); err != nil {
		log.Printf("[mr-gate] 发送 MR 门禁通知失败: %v", err)
	}
}

func (r *MRGateRunner) upsertRemoteMRComment(
	ctx context.Context,
	repo *models.GitRepo,
	mrIID int,
	existingCommentID string,
	markdownBody string,
) string {
	if repo == nil || mrIID <= 0 || strings.TrimSpace(markdownBody) == "" {
		return existingCommentID
	}
	coords, err := gitrepo.ParseRESTRepoCoords(repo)
	if err != nil {
		return existingCommentID
	}
	dialer, err := security.NewSafeDialer(gitrepo.LoadOutboundTrustedCIDRs(r.db))
	if err != nil {
		return existingCommentID
	}
	creds, err := repo.DecryptCredentials()
	if err != nil {
		return existingCommentID
	}
	client := gitrepo.NewGuardedHTTPClient(dialer, 8*time.Second)
	defer client.CloseIdleConnections()

	payloadBytes, _ := json.Marshal(map[string]string{"body": markdownBody})

	// 1. 若已有 remote_comment_id，优先执行 PUT / PATCH 原位更新评论（严禁无脑新建造成刷屏）
	if strings.TrimSpace(existingCommentID) != "" {
		var updateURL, method string
		switch repo.Provider {
		case models.GitProviderGitLab:
			method = http.MethodPut
			updateURL = fmt.Sprintf("%s/projects/%s/merge_requests/%d/notes/%s",
				coords.APIBase, url.PathEscape(coords.OwnerRepo), mrIID, url.PathEscape(existingCommentID))
		case models.GitProviderGitHub, models.GitProviderGitea:
			method = http.MethodPatch
			updateURL = fmt.Sprintf("%s/repos/%s/issues/comments/%s",
				coords.APIBase, coords.OwnerRepo, url.PathEscape(existingCommentID))
		}
		if updateURL != "" {
			if status, _, uErr := doSafeWriteRESTRequest(ctx, client, dialer, repo.Provider, creds, method, updateURL, payloadBytes); uErr == nil && status >= 200 && status < 300 {
				return existingCommentID
			}
		}
	}

	// 2. 首次评论（或远端评论已被手工删除返回 404 时）执行 POST 新建并记录返回的 comment ID
	var createURL string
	switch repo.Provider {
	case models.GitProviderGitLab:
		createURL = fmt.Sprintf("%s/projects/%s/merge_requests/%d/notes",
			coords.APIBase, url.PathEscape(coords.OwnerRepo), mrIID)
	case models.GitProviderGitHub, models.GitProviderGitea:
		createURL = fmt.Sprintf("%s/repos/%s/issues/%d/comments",
			coords.APIBase, coords.OwnerRepo, mrIID)
	default:
		return existingCommentID
	}

	status, respBody, err := doSafeWriteRESTRequest(ctx, client, dialer, repo.Provider, creds, http.MethodPost, createURL, payloadBytes)
	if err != nil || status < 200 || status >= 300 {
		return existingCommentID
	}
	var createdNote struct {
		ID any `json:"id"`
	}
	if err := json.Unmarshal(respBody, &createdNote); err == nil && createdNote.ID != nil {
		switch v := createdNote.ID.(type) {
		case float64:
			return strconv.FormatInt(int64(v), 10)
		case string:
			return strings.TrimSpace(v)
		default:
			return fmt.Sprintf("%v", v)
		}
	}
	return existingCommentID
}

func (r *MRGateRunner) postRemoteCommitStatus(
	ctx context.Context,
	repo *models.GitRepo,
	bundle *models.GitProtoBundle,
	commitSHA string,
	gateStatus string,
) {
	if repo == nil || strings.TrimSpace(commitSHA) == "" {
		return
	}
	coords, err := gitrepo.ParseRESTRepoCoords(repo)
	if err != nil {
		return
	}
	dialer, err := security.NewSafeDialer(gitrepo.LoadOutboundTrustedCIDRs(r.db))
	if err != nil {
		return
	}
	creds, err := repo.DecryptCredentials()
	if err != nil {
		return
	}
	client := gitrepo.NewGuardedHTTPClient(dialer, 6*time.Second)
	defer client.CloseIdleConnections()

	contextName := "code-contract/proto-mr-gate"
	if bundle != nil && bundle.BundleName != "" {
		contextName = "code-contract/proto-mr-gate/" + bundle.BundleName
	}
	if repo.VersionID != 0 {
		contextName += fmt.Sprintf("/version-%d", repo.VersionID)
	}

	var statusURL string
	var bodyMap map[string]string
	switch repo.Provider {
	case models.GitProviderGitLab:
		glState := "success"
		switch gateStatus {
		case models.MRCheckStatusFailed:
			glState = "failed"
		case models.MRCheckStatusPending, models.MRCheckStatusRunning:
			glState = "running"
		}
		statusURL = fmt.Sprintf("%s/projects/%s/statuses/%s",
			coords.APIBase, url.PathEscape(coords.OwnerRepo), url.PathEscape(commitSHA))
		bodyMap = map[string]string{
			"state":       glState,
			"name":        contextName,
			"description": fmt.Sprintf("CodeContract Proto Gate: %s", gateStatus),
		}
	case models.GitProviderGitHub, models.GitProviderGitea:
		ghState := "success"
		switch gateStatus {
		case models.MRCheckStatusFailed:
			ghState = "failure"
		case models.MRCheckStatusPending, models.MRCheckStatusRunning:
			ghState = "pending"
		}
		statusURL = fmt.Sprintf("%s/repos/%s/statuses/%s",
			coords.APIBase, coords.OwnerRepo, url.PathEscape(commitSHA))
		bodyMap = map[string]string{
			"state":       ghState,
			"context":     contextName,
			"description": fmt.Sprintf("CodeContract Proto Gate: %s", gateStatus),
		}
	default:
		return
	}

	payloadBytes, _ := json.Marshal(bodyMap)
	if _, _, err := doSafeWriteRESTRequest(ctx, client, dialer, repo.Provider, creds, http.MethodPost, statusURL, payloadBytes); err != nil {
		log.Printf("[mr-gate] 回写远端 Commit Status 失败: %v", err)
	}
}

func doSafeWriteRESTRequest(
	ctx context.Context,
	client *http.Client,
	dialer *security.SafeDialer,
	provider string,
	creds string,
	method string,
	rawURL string,
	jsonBody []byte,
) (int, []byte, error) {
	if err := dialer.ValidateURL(ctx, rawURL); err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bytes.NewReader(jsonBody))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if strings.TrimSpace(creds) != "" {
		switch provider {
		case models.GitProviderGitLab:
			req.Header.Set("PRIVATE-TOKEN", creds)
		case models.GitProviderGitea:
			req.Header.Set("Authorization", "token "+creds)
		default:
			req.Header.Set("Authorization", "Bearer "+creds)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	return resp.StatusCode, body, err
}

func (r *MRGateRunner) fetchFallbackPatchFiles(
	ctx context.Context,
	repo *models.GitRepo,
	bundle *models.GitProtoBundle,
	run *models.MRCheckRun,
) []MRPatchFile {
	ref := run.HeadCommitSHA
	if ref == "" || ref == "HEAD" {
		ref = run.SourceBranch
	}
	snap, err := gitrepo.FetchRemoteSnapshot(ctx, r.db, repo, ref, bundle.SubdirPath, "")
	if err != nil || snap == nil {
		return nil
	}
	patches := make([]MRPatchFile, 0, len(snap.Files))
	for _, f := range snap.Files {
		patches = append(patches, MRPatchFile{
			ChangeType: MRChangeModified,
			NewPath:    f.RepoFilePath,
			Content:    string(f.Content),
		})
	}
	return patches
}

func (r *MRGateRunner) enrichMissingPatchContents(
	ctx context.Context,
	repo *models.GitRepo,
	run *models.MRCheckRun,
	patches []MRPatchFile,
) []MRPatchFile {
	needFetch := false
	for _, p := range patches {
		ct := strings.ToUpper(strings.TrimSpace(p.ChangeType))
		if ct != MRChangeDeleted && strings.TrimSpace(p.Content) == "" && strings.HasSuffix(p.effectiveNewPath(), ".proto") {
			needFetch = true
			break
		}
	}
	if !needFetch {
		return patches
	}
	ref := run.HeadCommitSHA
	if ref == "" || ref == "HEAD" {
		ref = run.SourceBranch
	}
	snap, err := gitrepo.FetchRemoteSnapshot(ctx, r.db, repo, ref, "", "")
	if err != nil || snap == nil {
		return patches
	}
	byRepoPath := make(map[string]string, len(snap.Files))
	for _, f := range snap.Files {
		byRepoPath[f.RepoFilePath] = string(f.Content)
	}
	out := make([]MRPatchFile, len(patches))
	copy(out, patches)
	for i := range out {
		if strings.ToUpper(strings.TrimSpace(out[i].ChangeType)) == MRChangeDeleted || out[i].Content != "" {
			continue
		}
		if content, ok := byRepoPath[out[i].effectiveNewPath()]; ok {
			out[i].Content = content
		}
	}
	return out
}

// MRLiveImpactItem 权威 SHARED 环境现网物理发布与订阅影响面摘要 (ADR-18 / ADR-24 M32)
type MRLiveImpactItem struct {
	ServiceName            string `json:"service_name"`
	EnvCount               int    `json:"env_count"`
	PublisherProcessCount  int    `json:"publisher_process_count"`
	SubscriberProcessCount int    `json:"subscriber_process_count"`
}

// QueryAuthoritativeLiveImpactForProduct 按产品隔离查询权威现网影响面。
func (r *MRGateRunner) QueryAuthoritativeLiveImpactForProduct(ctx context.Context, productID uint, breaking []decoder.BreakingRuleViolation) []MRLiveImpactItem {
	if r == nil || r.db == nil || len(breaking) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	pbServices := make([]string, 0, len(breaking))
	for _, b := range breaking {
		name := strings.TrimSpace(b.ServiceName)
		if name == "" {
			continue
		}
		if _, ok := seen[name]; !ok {
			seen[name] = struct{}{}
			pbServices = append(pbServices, name)
		}
	}
	if len(pbServices) == 0 {
		return nil
	}
	sort.Strings(pbServices)

	out := make([]MRLiveImpactItem, 0, len(pbServices))
	for _, pbSvc := range pbServices {
		var contractIDs []uint64
		_ = r.db.WithContext(ctx).Model(&models.ServiceContract{}).
			Where("product_id = ? AND service_name = ?", productID, pbSvc).
			Pluck("id", &contractIDs).Error

		var matchedSvcs []models.ModuleService
		svcQ := r.db.WithContext(ctx).Model(&models.ModuleService{}).Select("id, service_name").Where("product_id = ?", productID)
		if len(contractIDs) > 0 {
			svcQ = svcQ.Where("proto_service_name = ? OR service_name = ? OR contract_id IN ?", pbSvc, pbSvc, contractIDs)
		} else {
			svcQ = svcQ.Where("proto_service_name = ? OR service_name = ?", pbSvc, pbSvc)
		}
		_ = svcQ.Find(&matchedSvcs).Error

		item := MRLiveImpactItem{ServiceName: pbSvc}
		if len(matchedSvcs) > 0 {
			svcIDs := make([]uint64, 0, len(matchedSvcs))
			svcNames := make([]string, 0, len(matchedSvcs)+1)
			svcNames = append(svcNames, pbSvc)
			for _, ms := range matchedSvcs {
				svcIDs = append(svcIDs, ms.ID)
				if ms.ServiceName != "" {
					svcNames = append(svcNames, ms.ServiceName)
				}
			}

			var plAgg struct {
				EnvCount  int `gorm:"column:env_count"`
				ProcCount int `gorm:"column:proc_count"`
			}
			_ = r.db.WithContext(ctx).
				Table("contract_service_placements sp").
				Select("COUNT(DISTINCT sp.agent_id) AS env_count, COUNT(DISTINCT sp.process_id) AS proc_count").
				Joins("JOIN contract_agents a ON a.id = sp.agent_id").
				Joins("JOIN contract_arch_processes ap ON ap.id = sp.arch_process_id").
				Where("sp.module_service_id IN ? AND sp.status = ? AND a.scope = ? AND ap.lifecycle = ?",
					svcIDs, models.PlacementStatusActive, models.ScopeShared, models.ArchProcLifecycleConfirmed).
				Scan(&plAgg).Error

			var subAgg struct {
				SubCount int `gorm:"column:sub_count"`
			}
			_ = r.db.WithContext(ctx).
				Table("contract_process_dependencies pd").
				Select("COUNT(DISTINCT pd.consumer_process_id) AS sub_count").
				Joins("JOIN contract_agents a ON a.id = pd.agent_id").
				Joins("JOIN contract_arch_processes ap ON ap.id = pd.consumer_arch_process_id").
				Where("(pd.service_id IN ? OR pd.service_name IN ?) AND pd.status <> ? AND a.scope = ? AND ap.lifecycle = ?",
					svcIDs, svcNames, models.PlacementStatusRetired, models.ScopeShared, models.ArchProcLifecycleConfirmed).
				Scan(&subAgg).Error

			item.EnvCount = plAgg.EnvCount
			item.PublisherProcessCount = plAgg.ProcCount
			item.SubscriberProcessCount = subAgg.SubCount
		}
		out = append(out, item)
	}
	return out
}

func buildMRBotCommentMarkdown(
	run *models.MRCheckRun,
	bundle *models.GitProtoBundle,
	status string,
	compilePassed bool,
	compileErr string,
	lintErrors, lintWarnings, dupGroups int,
	breaking []decoder.BreakingRuleViolation,
	affected []decoder.AffectedDependent,
	liveImpacts []MRLiveImpactItem,
	report *models.CheckReport,
) string {
	var b strings.Builder
	badge := "✅ PASSED"
	switch status {
	case models.MRCheckStatusFailed:
		badge = "❌ FAILED (阻断合入)"
	case models.MRCheckStatusWarn:
		badge = "⚠️ WARN (存在静态建议)"
	case models.MRCheckStatusOverridden:
		badge = "⚠️ OVERRIDDEN (管理员豁免)"
	}

	b.WriteString(fmt.Sprintf("### 🛡️ CodeContract Protobuf 契约四合一门禁报告 — %s\n\n", badge))
	b.WriteString(fmt.Sprintf("- **目标契约 Bundle**: `%s` (`%s`, 分类: `%s`)\n", bundle.BundleName, bundle.TargetSchemaName, bundle.Category))
	b.WriteString(fmt.Sprintf("- **分支与提交**: `%s -> %s` (`%s`)\n\n", run.SourceBranch, run.TargetBranch, shortSHA(run.HeadCommitSHA)))

	compileCell := "✅ 通过"
	if !compilePassed {
		compileCell = "❌ 失败"
	}
	b.WriteString("| 检查维度 | 状态 / 计数 | 说明 |\n")
	b.WriteString("| :--- | :--- | :--- |\n")
	b.WriteString(fmt.Sprintf("| 1. `protocompile` 语法与导入链接 | %s | 纯 Go 虚拟树编译校验 |\n", compileCell))
	b.WriteString(fmt.Sprintf("| 2. 静态规范与标准词汇库 | `%d` 错误 / `%d` 警告 | 命名/注释/包规范与词根校验 |\n", lintErrors, lintWarnings))
	b.WriteString(fmt.Sprintf("| 3. AST 结构体重复探测 | `%d` 组 | Jaccard >= 0.85 三护栏去重 |\n", dupGroups))
	b.WriteString(fmt.Sprintf("| 4. `F-26` 破坏性变更与下游影响 | `%d` 项违规 / 波及 `%d` 模块 | 含 `BASE_LIB` 反向 import 穿透 |\n\n", len(breaking), len(affected)))

	if !compilePassed && compileErr != "" {
		b.WriteString("#### ❌ 编译错误诊断\n```text\n" + compileErr + "\n```\n\n")
	}
	if len(breaking) > 0 {
		b.WriteString("#### 🚨 破坏性契约变更明细\n")
		for _, v := range breaking {
			b.WriteString(fmt.Sprintf("- **[%s]** `%s` (`%s`): %s\n", v.Rule, v.Symbol, v.ProtoFile, v.Message))
		}
		b.WriteString("\n")
	}
	if len(affected) > 0 {
		b.WriteString("#### 📡 波及下游消费模块与负责人\n")
		for _, m := range affected {
			b.WriteString(fmt.Sprintf("- `%s` (%s) — 架构进程: `%s`, 负责人: **%s**\n",
				m.ModuleCode, m.ModuleName, m.ArchProcessCode, m.OwnerName))
		}
		b.WriteString("\n")
	}
	if len(liveImpacts) > 0 {
		b.WriteString("#### 🌐 现网影响面（权威 `SHARED` 环境）\n")
		for _, imp := range liveImpacts {
			b.WriteString(fmt.Sprintf("- `%s`：该服务当前在 %d 个环境由 %d 个物理进程发布、被 %d 个消费方进程订阅\n",
				imp.ServiceName, imp.EnvCount, imp.PublisherProcessCount, imp.SubscriberProcessCount))
		}
		b.WriteString("\n")
	}
	if report != nil && len(report.Violations) > 0 {
		b.WriteString("#### 🔍 静态检查与词汇建议 (Top 5)\n")
		limit := len(report.Violations)
		if limit > 5 {
			limit = 5
		}
		for i := 0; i < limit; i++ {
			v := report.Violations[i]
			b.WriteString(fmt.Sprintf("- `[%s]` `%s:%d` **%s**: %s", v.Severity, v.ProtoFile, v.FileLine, v.RuleCode, v.Message))
			if v.Suggestion != "" {
				b.WriteString(fmt.Sprintf(" *(建议: %s)*", v.Suggestion))
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}

func shortSHA(sha string) string {
	trimmed := strings.TrimSpace(sha)
	if len(trimmed) > 8 {
		return trimmed[:8]
	}
	return trimmed
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func nonNilBreaking(in []decoder.BreakingRuleViolation) []decoder.BreakingRuleViolation {
	if in == nil {
		return []decoder.BreakingRuleViolation{}
	}
	return in
}

func nonNilAffected(in []decoder.AffectedDependent) []decoder.AffectedDependent {
	if in == nil {
		return []decoder.AffectedDependent{}
	}
	return in
}
