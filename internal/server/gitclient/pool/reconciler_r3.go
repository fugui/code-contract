package pool

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"sort"
	"strings"

	"code-contract/internal/server/gitclient/gitrepo"
	"code-contract/internal/server/gitclient/normalize"
	"code-contract/models"
)

func fallbackNonEmptyPath(candidates ...string) string {
	for _, c := range candidates {
		cleaned := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(c), "\\", "/"), "/")
		if cleaned != "" && cleaned != "." {
			return cleaned
		}
	}
	return ""
}

func truncateBundleFilePath(p string, maxLen int) string {
	if maxLen <= 0 || len(p) <= maxLen {
		return p
	}
	base := path.Base(p)
	if len(base)+4 < maxLen {
		prefixMax := maxLen - len(base) - 1
		if prefixMax > 0 {
			return strings.TrimRight(p[:prefixMax], "/") + "/" + base
		}
	}
	return p[:maxLen]
}

func pickUniqueBundleFallbackPath(st *PoolFileState, collidingLP string, used map[string]bool, stripPG bool) string {
	const maxFilePathLen = 512
	rawClean := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(st.RepoFilePath), "\\", "/"), "/")
	normRepo := ""
	if rawClean != "" {
		normRepo = normalize.NormalizeLogicalPath(rawClean, stripPG)
	}
	candidates := []string{
		st.OriginalFilePath,
		st.CleanRelPath,
		normRepo,
		rawClean,
	}
	for _, cand := range candidates {
		c := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(cand), "\\", "/"), "/")
		if c == "" || c == "." || c == collidingLP {
			continue
		}
		c = truncateBundleFilePath(c, maxFilePathLen)
		if !used[c] {
			return c
		}
	}

	dir := path.Dir(rawClean)
	if dir == "." || dir == "" {
		dir = path.Dir(collidingLP)
	}
	base := path.Base(rawClean)
	if base == "" || base == "." {
		base = path.Base(collidingLP)
	}
	idTag := st.ProtoFileID
	for seq := 0; ; seq++ {
		var suffix string
		if seq == 0 {
			suffix = fmt.Sprintf("__dup_%d_%s", idTag, base)
		} else {
			suffix = fmt.Sprintf("__dup_%d_%d_%s", idTag, seq, base)
		}
		cand := suffix
		if dir != "" && dir != "." {
			cand = path.Join(dir, suffix)
		}
		cand = truncateBundleFilePath(cand, maxFilePathLen)
		if !used[cand] {
			return cand
		}
	}
}

func selectIntraBundleWinner(
	lp string,
	grp []*PoolFileState,
	physDirVotes map[string]int,
	repoFileCounts map[uint64]int,
) *PoolFileState {
	impDir := path.Dir(lp)
	if impDir == "." {
		impDir = ""
	}
	var primary []*PoolFileState
	var normalized []*PoolFileState
	for _, st := range grp {
		if st.PipelineStatus != models.ProtoPipelineQuarantined {
			normalized = append(normalized, st)
			if !st.IsExternalCopy {
				primary = append(primary, st)
			}
		}
	}
	if len(primary) == 1 {
		return primary[0]
	}
	if len(primary) > 1 {
		return selectR3Winner(impDir, primary, nil, physDirVotes, repoFileCounts)
	}
	if len(normalized) == 1 {
		return normalized[0]
	}
	if len(normalized) > 1 {
		return selectR3Winner(impDir, normalized, nil, physDirVotes, repoFileCounts)
	}
	// 全员均已处于 QUARANTINED：优先保留原始占据该路径的记录，其次按最小 ProtoFileID / RepoFilePath 确定性择一
	sorted := append([]*PoolFileState(nil), grp...)
	sort.Slice(sorted, func(i, j int) bool {
		iOrig := sorted[i].OriginalFilePath == lp
		jOrig := sorted[j].OriginalFilePath == lp
		if iOrig != jOrig {
			return iOrig
		}
		if sorted[i].ProtoFileID != sorted[j].ProtoFileID {
			return sorted[i].ProtoFileID < sorted[j].ProtoFileID
		}
		return sorted[i].RepoFilePath < sorted[j].RepoFilePath
	})
	return sorted[0]
}

// resolveIntraBundleLogicalPathCollisions 对同 Bundle 内同逻辑路径多文件冲突执行仲裁、隔离与唯一路径回退，
// 确保所有同 Bundle 行在写入 contract_proto_files 前严格满足 uk_contract_pfile_bundle_path。
func resolveIntraBundleLogicalPathCollisions(
	states []*PoolFileState,
	report *PoolReconcileReport,
	physDirVotes map[string]int,
	repoFileCounts map[uint64]int,
	stripPG bool,
) {
	if len(states) == 0 || report == nil {
		return
	}

	byBundle := make(map[uint64][]*PoolFileState)
	for _, st := range states {
		if st == nil || st.BundleID == 0 {
			continue
		}
		byBundle[st.BundleID] = append(byBundle[st.BundleID], st)
	}
	if len(byBundle) == 0 {
		return
	}

	bundleIDs := make([]uint64, 0, len(byBundle))
	for bid := range byBundle {
		bundleIDs = append(bundleIDs, bid)
	}
	sort.Slice(bundleIDs, func(i, j int) bool { return bundleIDs[i] < bundleIDs[j] })

	conflictIdxByLP := make(map[string]int, len(report.Conflicts))
	for idx, c := range report.Conflicts {
		if _, exists := conflictIdxByLP[c.LogicalPath]; !exists {
			conflictIdxByLP[c.LogicalPath] = idx
		}
	}

	collisionQuarantined := make(map[*PoolFileState]bool)

	for _, bid := range bundleIDs {
		bStates := byBundle[bid]
		if len(bStates) <= 1 {
			continue
		}

		usedPaths := make(map[string]bool, len(bStates))
		byLP := make(map[string][]*PoolFileState, len(bStates))
		for _, st := range bStates {
			if st.LogicalPath != "" {
				usedPaths[st.LogicalPath] = true
			}
			byLP[st.LogicalPath] = append(byLP[st.LogicalPath], st)
		}

		lpKeys := make([]string, 0, len(byLP))
		for lp, grp := range byLP {
			if len(grp) > 1 {
				lpKeys = append(lpKeys, lp)
			}
		}
		sort.Strings(lpKeys)

		for _, lp := range lpKeys {
			grp := byLP[lp]
			sort.Slice(grp, func(i, j int) bool {
				if grp[i].RepoFilePath != grp[j].RepoFilePath {
					return grp[i].RepoFilePath < grp[j].RepoFilePath
				}
				return grp[i].ProtoFileID < grp[j].ProtoFileID
			})

			winner := selectIntraBundleWinner(lp, grp, physDirVotes, repoFileCounts)
			hasNonAliasConflict := false
			for _, c := range grp {
				if c != winner && c.AliasOf == "" {
					hasNonAliasConflict = true
					break
				}
			}
			if hasNonAliasConflict {
				if _, hasConflict := conflictIdxByLP[lp]; !hasConflict {
					entry := buildPoolConflictEntry(lp, grp, winner)
					entry.Reason = "INTRA_BUNDLE_PATH_CONFLICT"
					conflictIdxByLP[lp] = len(report.Conflicts)
					report.Conflicts = append(report.Conflicts, entry)
				}
			}

			for _, c := range grp {
				if c == winner {
					continue
				}
				fallback := pickUniqueBundleFallbackPath(c, lp, usedPaths, stripPG)
				usedPaths[fallback] = true
				c.LogicalPath = fallback
				c.InServiceClosure = false
				c.IsExternalCopy = true

				if c.AliasOf == "" && c.PipelineStatus != models.ProtoPipelineQuarantined {
					c.PipelineStatus = models.ProtoPipelineQuarantined
					c.QuarantineStage = models.ProtoQuarantineStageReconcileR8
					c.StatusReason = fmt.Sprintf(
						"INTRA_BUNDLE_PATH_CONFLICT: 同 Bundle 逻辑路径 %s 与 %s 冲突，已保留可区分坐标 %s",
						lp, winner.RepoFilePath, fallback,
					)
					report.Quarantined = append(report.Quarantined, PoolQuarantinedEntry{
						ProtoFileID:  c.ProtoFileID,
						LogicalPath:  fallback,
						RepoName:     c.RepoName,
						RepoFilePath: c.RepoFilePath,
						Reason:       c.StatusReason,
						ErrorCount:   1,
						IsRootCause:  true,
					})
					collisionQuarantined[c] = true
				}
			}
		}
	}

	if len(collisionQuarantined) > 0 && len(report.Revived) > 0 {
		revivedFiltered := make([]PoolRevivedEntry, 0, len(report.Revived))
		for _, r := range report.Revived {
			matched := false
			for st := range collisionQuarantined {
				if st.RepoName == r.RepoName && st.RepoFilePath == r.RepoFilePath {
					matched = true
					break
				}
			}
			if !matched {
				revivedFiltered = append(revivedFiltered, r)
			}
		}
		report.Revived = revivedFiltered
	}

	sort.Slice(report.Conflicts, func(i, j int) bool {
		return report.Conflicts[i].LogicalPath < report.Conflicts[j].LogicalPath
	})
	sort.Slice(report.Quarantined, func(i, j int) bool {
		if report.Quarantined[i].LogicalPath != report.Quarantined[j].LogicalPath {
			return report.Quarantined[i].LogicalPath < report.Quarantined[j].LogicalPath
		}
		if report.Quarantined[i].RepoName != report.Quarantined[j].RepoName {
			return report.Quarantined[i].RepoName < report.Quarantined[j].RepoName
		}
		return report.Quarantined[i].RepoFilePath < report.Quarantined[j].RepoFilePath
	})
}

func syncQuarantinedEntryPaths(states []*PoolFileState, report *PoolReconcileReport) {
	if report == nil || len(report.Quarantined) == 0 || len(states) == 0 {
		return
	}
	byID := make(map[uint64]*PoolFileState, len(states))
	type repoFileKey struct {
		RepoName     string
		RepoFilePath string
	}
	byRepoFile := make(map[repoFileKey]*PoolFileState, len(states))
	for _, st := range states {
		if st == nil {
			continue
		}
		if st.ProtoFileID > 0 {
			byID[st.ProtoFileID] = st
		}
		if st.RepoName != "" || st.RepoFilePath != "" {
			byRepoFile[repoFileKey{RepoName: st.RepoName, RepoFilePath: st.RepoFilePath}] = st
		}
	}
	for i := range report.Quarantined {
		e := &report.Quarantined[i]
		var st *PoolFileState
		if e.ProtoFileID > 0 {
			st = byID[e.ProtoFileID]
		}
		if st == nil {
			st = byRepoFile[repoFileKey{RepoName: e.RepoName, RepoFilePath: e.RepoFilePath}]
		}
		if st != nil {
			if st.LogicalPath != "" {
				e.LogicalPath = st.LogicalPath
			}
			if e.ProtoFileID == 0 && st.ProtoFileID > 0 {
				e.ProtoFileID = st.ProtoFileID
			}
		}
	}
}

func recomputeReportSummaryStats(states []*PoolFileState, report *PoolReconcileReport, bareExpandedCount int) {
	if report == nil {
		return
	}
	if report.LogicalMap == nil {
		report.LogicalMap = make(map[string]string, len(states))
	} else {
		clear(report.LogicalMap)
	}

	syncQuarantinedEntryPaths(states, report)
	PopulateQuarantinedReasonsZH(report)

	serviceCnt := 0
	closureCnt := 0
	harvestedCnt := 0
	quarantinedCnt := 0
	r8QuarantinedCnt := 0
	stageBQuarantinedCnt := 0
	logicalSet := make(map[string]struct{}, len(states))

	sortPoolStates(states)
	for _, st := range states {
		report.LogicalMap[st.RepoName+":"+st.RepoFilePath] = st.LogicalPath
		if st.IsUServiceSource {
			serviceCnt++
		}
		if st.IsHarvestedBase {
			harvestedCnt++
		}
		if st.PipelineStatus == models.ProtoPipelineQuarantined {
			quarantinedCnt++
			if st.QuarantineStage == models.ProtoQuarantineStageReconcileR8 {
				r8QuarantinedCnt++
			} else {
				stageBQuarantinedCnt++
			}
			continue
		}
		if !st.IsExternalCopy {
			logicalSet[st.LogicalPath] = struct{}{}
		}
		if st.InServiceClosure && !st.IsExternalCopy {
			closureCnt++
		}
	}

	aliasRewriteCnt := 0
	for _, al := range report.Aliases {
		aliasRewriteCnt += al.RewrittenCount
	}

	report.Stats = PoolReconcileStats{
		TotalFiles:               len(states),
		ServiceCount:             serviceCnt,
		ClosureFileCount:         closureCnt,
		HarvestedBaseCount:       harvestedCnt,
		LogicalPathCount:         len(logicalSet),
		ConflictCount:            len(report.Conflicts),
		AutoFixCount:             len(report.AutoFixes),
		QuarantinedCount:         quarantinedCnt,
		R8QuarantinedCount:       r8QuarantinedCnt,
		StageBQuarantinedCount:   stageBQuarantinedCnt,
		RevivedCount:             len(report.Revived),
		BareImportExpandedCount:  bareExpandedCount,
		PostStripCollisionCount:  len(report.PostStripCollisions),
		ContentAliasCount:        len(report.Aliases),
		ContentAliasRewriteCount: aliasRewriteCnt,
		R7Rounds:                 report.Stats.R7Rounds,
		R8Rounds:                 report.Stats.R8Rounds,
		CompileErrorCount:        report.Stats.CompileErrorCount,
		R8BudgetExhausted:        report.Stats.R8BudgetExhausted,
	}
}

func isRevivableR8Quarantine(st *PoolFileState) bool {
	if st == nil || st.PipelineStatus != models.ProtoPipelineQuarantined {
		return false
	}
	if st.QuarantineStage != "" {
		return st.QuarantineStage == models.ProtoQuarantineStageReconcileR8
	}
	if strings.TrimSpace(st.Content) == "" {
		return false
	}
	upperReason := strings.ToUpper(strings.TrimSpace(st.StatusReason))
	if strings.HasPrefix(upperReason, "LFS_POINTER") ||
		strings.HasPrefix(upperReason, "PARSE_FAILED:") ||
		strings.HasPrefix(upperReason, "FILE_QUARANTINED:") ||
		strings.HasPrefix(upperReason, "INTRA_REPO_PATH_CONFLICT:") ||
		strings.Contains(st.StatusReason, "超过上限") {
		return false
	}
	return normalize.ParseProtoSyntaxOnly(st.LogicalPath, []byte(st.Content)).Passed
}

func hasOtherEligibleCand(cands []*PoolFileState, self *PoolFileState) bool {
	for _, c := range cands {
		if c != nil && c != self {
			return true
		}
	}
	return false
}

func baseIndexHasImport(idx *SharedBaseMemoryIndex, imp string) bool {
	if idx == nil || imp == "" {
		return false
	}
	if len(idx.ByNormPath[imp]) > 0 {
		return true
	}
	return len(idx.ByBasename[path.Base(imp)]) > 0
}

// selectR3Winner 严格按 ADR-28 §2.4.3 7 级确定性顺序裁决多候选权威文件。
func selectR3Winner(
	importDir string,
	candidates []*PoolFileState,
	consumer *PoolFileState,
	physDirVotes map[string]int,
	repoFileCounts map[uint64]int,
) *PoolFileState {
	if len(candidates) == 0 {
		return nil
	}
	sorted := append([]*PoolFileState(nil), candidates...)
	consumerLineage := ""
	consumerSubsys := ""
	if consumer != nil {
		consumerSubsys = strings.ToLower(strings.TrimSpace(consumer.SubsystemSlug))
		consumerLineage = extractRepoLineage(consumer.RepoName)
	}

	score := func(c *PoolFileState) (tier int, repoCount int) {
		// 0. MANUAL 人工仲裁（最高优先级，R7 Variant Swap 不可覆盖）
		if c.ManualOwnerBundleID > 0 && c.BundleID == c.ManualOwnerBundleID {
			return 0, repoFileCounts[c.GitRepoID]
		}
		// 1. R7 Variant Swap 临时赢家覆盖
		if c.ForcedVariantWinner {
			return 1, repoFileCounts[c.GitRepoID]
		}
		// 测试/仿真/vendor 影子路径统一降至最低优先级（仅高于兜底序）
		if isShadowOrTestState(c) {
			return 8, repoFileCounts[c.GitRepoID]
		}
		// 2. BASE_LIB
		if c.Category == models.ProtoCategoryBaseLib {
			return 2, repoFileCounts[c.GitRepoID]
		}
		// 3. 目录逻辑前缀恰好等于 importDir
		candDir := path.Dir(c.LogicalPath)
		if candDir == "." {
			candDir = ""
		}
		if importDir != "" && candDir == importDir {
			return 3, repoFileCounts[c.GitRepoID]
		}
		// 4. 自由目录认领（尚无投票前缀的目录）
		if physDirVotes[c.PhysDirKey] == 0 {
			return 4, repoFileCounts[c.GitRepoID]
		}
		// 5. 同顶层子系统优先
		if consumerSubsys != "" && strings.EqualFold(strings.TrimSpace(c.SubsystemSlug), consumerSubsys) {
			return 5, repoFileCounts[c.GitRepoID]
		}
		// 6. 同仓库谱系优先（如 LT-）
		if consumerLineage != "" && extractRepoLineage(c.RepoName) == consumerLineage {
			return 6, repoFileCounts[c.GitRepoID]
		}
		// 7. 大仓自洽 + 字典序
		return 7, repoFileCounts[c.GitRepoID]
	}

	sort.Slice(sorted, func(i, j int) bool {
		ti, ri := score(sorted[i])
		tj, rj := score(sorted[j])
		if ti != tj {
			return ti < tj
		}
		if ri != rj {
			return ri > rj
		}
		if sorted[i].RepoName != sorted[j].RepoName {
			return sorted[i].RepoName < sorted[j].RepoName
		}
		if sorted[i].RepoFilePath != sorted[j].RepoFilePath {
			return sorted[i].RepoFilePath < sorted[j].RepoFilePath
		}
		return sorted[i].ProtoFileID < sorted[j].ProtoFileID
	})
	return sorted[0]
}

func buildPoolConflictEntry(logicalPath string, grp []*PoolFileState, winner *PoolFileState) PoolConflictEntry {
	hashes := make(map[string]struct{}, len(grp))
	candSymSets := make([]map[string]struct{}, len(grp))
	allSyms := make(map[string]int)

	for i, c := range grp {
		if c.ContentSHA256 != "" {
			hashes[c.ContentSHA256] = struct{}{}
		} else {
			sum := sha256.Sum256([]byte(c.Content))
			hashes[hex.EncodeToString(sum[:])] = struct{}{}
		}
		set := make(map[string]struct{}, len(c.Symbols))
		for _, s := range c.Symbols {
			if s.FullName == "" {
				continue
			}
			if _, seen := set[s.FullName]; !seen {
				set[s.FullName] = struct{}{}
				allSyms[s.FullName]++
			}
		}
		candSymSets[i] = set
	}

	symbolDiff := make(map[string][]string)
	candsOut := make([]PoolConflictCandidate, 0, len(grp))
	for i, c := range grp {
		var unique []string
		for sym := range candSymSets[i] {
			if allSyms[sym] < len(grp) {
				unique = append(unique, sym)
			}
		}
		sort.Strings(unique)
		key := fmt.Sprintf("%s:%s", c.RepoName, c.RepoFilePath)
		if len(unique) > 0 {
			symbolDiff[key] = unique
		}
		cleanRel := c.CleanRelPath
		if cleanRel == "" {
			cleanRel = c.LogicalPath
		}
		candsOut = append(candsOut, PoolConflictCandidate{
			ProtoFileID:   c.ProtoFileID,
			GitRepoID:     c.GitRepoID,
			RepoName:      c.RepoName,
			BundleID:      c.BundleID,
			SubsystemSlug: c.SubsystemSlug,
			RepoFilePath:  c.RepoFilePath,
			CleanRelPath:  cleanRel,
			ContentSHA256: c.ContentSHA256,
			UniqueSymbols: unique,
			IsWinner:      c == winner,
		})
	}

	reason := "R3_AUTO_DISAMBIGUATED"
	hasManual := false
	if winner != nil {
		if winner.ManualOwnerBundleID > 0 && winner.BundleID == winner.ManualOwnerBundleID {
			reason = "MANUAL_OWNER"
			hasManual = true
		} else if winner.Category == models.ProtoCategoryBaseLib {
			reason = "BASE_LIB_PRIORITY"
		}
	}
	var winnerRepo string
	var winnerRepoID, winnerBundleID, winnerID uint64
	if winner != nil {
		winnerRepo = winner.RepoName
		winnerRepoID = winner.GitRepoID
		winnerBundleID = winner.BundleID
		winnerID = winner.ProtoFileID
	}

	return PoolConflictEntry{
		LogicalPath:      logicalPath,
		Reason:           reason,
		WinnerRepoName:   winnerRepo,
		WinnerGitRepoID:  winnerRepoID,
		WinnerBundleID:   winnerBundleID,
		WinnerFileID:     winnerID,
		HasManualOwner:   hasManual,
		ContentIdentical: len(hashes) <= 1,
		SymbolDiff:       symbolDiff,
		Candidates:       candsOut,
	}
}

func deriveNormalizedHeuristicDir(subsys, repoFilePath, existingLogical string, stripPG bool) string {
	subLower := strings.ToLower(strings.TrimSpace(subsys))
	if subLower == gitrepo.UnassignedSubsystemSlug {
		subLower = ""
	}
	normRepoDir := path.Dir(normalize.NormalizeLogicalPath(repoFilePath, stripPG))
	if normRepoDir == "." {
		normRepoDir = ""
	}
	if existingLogical != "" {
		existingDir := path.Dir(normalize.NormalizeLogicalPath(existingLogical, stripPG))
		if existingDir == "." {
			existingDir = ""
		}
		if existingDir != "" {
			return existingDir
		}
	}
	if normRepoDir == "" {
		return ""
	}
	if subLower != "" && (normRepoDir == subLower || strings.HasPrefix(normRepoDir, subLower+"/")) {
		return normRepoDir
	}
	if subLower != "" {
		// 提取组件首段或保留归一化目录并前置子系统
		return path.Join(subLower, normRepoDir)
	}
	return normRepoDir
}

func extractRepoLineage(repoName string) string {
	trimmed := strings.TrimSpace(repoName)
	if idx := strings.IndexByte(trimmed, '-'); idx > 0 {
		return strings.ToUpper(trimmed[:idx])
	}
	return ""
}

func rewriteBareImportInSource(content, bareImp, expandedImp string) (string, bool) {
	lines := strings.Split(content, "\n")
	alreadyHasExpanded := false
	inBlk := false
	for _, l := range lines {
		code, nextBlk := normalize.StripLineCommentsAndTrackBlock(l, inBlk)
		inBlk = nextBlk
		if strings.TrimSpace(code) == "" {
			continue
		}
		if m := normalize.ImportStmtRegex.FindStringSubmatch(l); len(m) == 4 && m[2] == expandedImp {
			alreadyHasExpanded = true
			break
		}
	}

	changed := false
	inBlk = false
	for i, l := range lines {
		code, nextBlk := normalize.StripLineCommentsAndTrackBlock(l, inBlk)
		inBlk = nextBlk
		if strings.TrimSpace(code) == "" {
			continue
		}
		if m := normalize.ImportStmtRegex.FindStringSubmatch(l); len(m) == 4 && m[2] == bareImp {
			if alreadyHasExpanded {
				lines[i] = "// " + l + " // dedup"
			} else {
				lines[i] = fmt.Sprintf(`%s"%s"%s`, m[1], expandedImp, m[3])
				alreadyHasExpanded = true
			}
			changed = true
		}
	}
	if !changed {
		return content, false
	}
	return strings.Join(lines, "\n"), true
}

func stateFromHarvestedCandidate(cand SharedBaseSourceCandidate, stripPG bool) *PoolFileState {
	normImps := make([]string, 0, len(cand.Imports))
	for _, imp := range cand.Imports {
		if normalize.IsWellKnownProtoImport(imp) || !strings.Contains(imp, "/") {
			normImps = append(normImps, imp)
		} else {
			normImps = append(normImps, normalize.NormalizeLogicalPath(imp, stripPG))
		}
	}
	return &PoolFileState{
		PoolFileInput: PoolFileInput{
			GitRepoID:        SystemSharedBasePlatformRepoID,
			RepoName:         SystemSharedBaseRepoName,
			SubsystemSlug:    "shared-base",
			Category:         models.ProtoCategoryBaseLib,
			RepoFilePath:     cand.RelPath,
			CleanRelPath:     cand.NormPath,
			LogicalPath:      cand.NormPath,
			Content:          string(cand.CleanBytes),
			RawContent:       string(cand.RawBytes),
			ContentSHA256:    cand.CleanSHA256,
			RawBlobSHA:       cand.RawBlobSHA,
			PackageName:      cand.PackageName,
			Imports:          normImps,
			Symbols:          cand.Symbols,
			LineMap:          cand.LineMap,
			IsUServiceSource: cand.IsUServiceSource,
			IsHarvestedBase:  true,
			PipelineStatus:   models.ProtoPipelineNormalized,
		},
		PhysDirKey: fmt.Sprintf("%d::%s", SystemSharedBasePlatformRepoID, path.Dir(cand.RelPath)),
	}
}

func sortPoolStates(list []*PoolFileState) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].LogicalPath != list[j].LogicalPath {
			return list[i].LogicalPath < list[j].LogicalPath
		}
		if list[i].GitRepoID != list[j].GitRepoID {
			return list[i].GitRepoID < list[j].GitRepoID
		}
		return list[i].RepoFilePath < list[j].RepoFilePath
	})
}
