package pool

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"code-contract/internal/server/gitclient/normalize"
	"code-contract/models"
)

func formatCompileErrorReason(e poolCompileError) string {
	if e.Line > 0 {
		return fmt.Sprintf("L%d:%d %s", e.Line, e.Col, e.Msg)
	}
	return e.Msg
}

func quarantineStateR8(victim *PoolFileState, reason string, errCnt int, isRootCause bool, report *PoolReconcileReport) {
	if victim == nil || victim.PipelineStatus == models.ProtoPipelineQuarantined {
		return
	}
	victim.PipelineStatus = models.ProtoPipelineQuarantined
	victim.QuarantineStage = models.ProtoQuarantineStageReconcileR8
	victim.InServiceClosure = false
	if victim.ManualOwnerBundleID > 0 && victim.BundleID == victim.ManualOwnerBundleID {
		reason = "人工仲裁文件编译失败，请复核仲裁: " + reason
	}
	victim.StatusReason = reason
	if errCnt <= 0 {
		errCnt = 1
	}
	if report != nil {
		report.Quarantined = append(report.Quarantined, PoolQuarantinedEntry{
			ProtoFileID:  victim.ProtoFileID,
			LogicalPath:  victim.LogicalPath,
			RepoName:     victim.RepoName,
			RepoFilePath: victim.RepoFilePath,
			Reason:       reason,
			ErrorCount:   errCnt,
			IsRootCause:  isRootCause,
		})
	}
}

func findDirectMissingImportLPs(activeByLP map[string]*PoolFileState, errsByFile map[string][]poolCompileError) []string {
	var out []string
	for _, lp := range sortedActiveLogicalPaths(activeByLP) {
		st := activeByLP[lp]
		if len(collectMissingImportsForState(st, errsByFile[lp], activeByLP)) > 0 {
			out = append(out, lp)
		}
	}
	return out
}

func buildQuarantineLookup(states []*PoolFileState, stripPG bool) map[string]*PoolFileState {
	out := make(map[string]*PoolFileState)
	for _, st := range states {
		if st == nil || st.PipelineStatus != models.ProtoPipelineQuarantined {
			continue
		}
		if st.LogicalPath != "" {
			if _, exists := out[st.LogicalPath]; !exists {
				out[st.LogicalPath] = st
			}
		}
		if st.OriginalFilePath != "" {
			normOrig := normalize.NormalizeLogicalPath(st.OriginalFilePath, stripPG)
			if normOrig != "" {
				if _, exists := out[normOrig]; !exists {
					out[normOrig] = st
				}
			}
		}
		if st.CleanRelPath != "" {
			normClean := normalize.NormalizeLogicalPath(st.CleanRelPath, stripPG)
			if normClean != "" {
				if _, exists := out[normClean]; !exists {
					out[normClean] = st
				}
			}
		}
	}
	return out
}

func traceMissingImportCause(missingImp string, quarantinedByLP map[string]*PoolFileState) (isCascade bool, rootDep string, rootReason string) {
	if missingImp == "" || len(quarantinedByLP) == 0 {
		return false, missingImp, ""
	}
	curLP := missingImp
	curQ := quarantinedByLP[curLP]
	if curQ == nil {
		return false, missingImp, ""
	}
	visited := map[string]bool{curLP: true}
	for {
		reason := strings.TrimSpace(curQ.StatusReason)
		if m := reCascadeVictimReason.FindStringSubmatch(reason); len(m) == 3 {
			nextDep := strings.TrimSpace(m[1])
			nextRootReason := strings.TrimSpace(m[2])
			if nextDep != "" && !visited[nextDep] {
				if nextQ := quarantinedByLP[nextDep]; nextQ != nil {
					visited[nextDep] = true
					curLP = nextDep
					curQ = nextQ
					continue
				}
			}
			return true, nextDep, nextRootReason
		}
		if reason == "" {
			reason = curQ.QuarantineStage
		}
		return true, curLP, reason
	}
}

func propagateR8CascadeVictims(
	activeByLP map[string]*PoolFileState,
	quarantinedByLP map[string]*PoolFileState,
	report *PoolReconcileReport,
	stripPG bool,
) int {
	quarantinedCnt := 0
	for {
		changed := false
		for _, lp := range sortedActiveLogicalPaths(activeByLP) {
			st := activeByLP[lp]
			if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined {
				continue
			}
			sortedImps := append([]string(nil), st.Imports...)
			sort.Strings(sortedImps)
			for _, imp := range sortedImps {
				if imp == "" || normalize.IsWellKnownProtoImport(imp) {
					continue
				}
				normImp := normalize.NormalizeLogicalPath(imp, stripPG)
				if activeByLP[normImp] != nil {
					continue
				}
				if quarantinedByLP[normImp] == nil {
					continue
				}
				_, rootDep, rootReason := traceMissingImportCause(normImp, quarantinedByLP)
				reason := fmt.Sprintf("cascade-victim (dep: %s, root_reason: %s)", rootDep, rootReason)
				quarantineStateR8(st, reason, 1, false, report)
				delete(activeByLP, lp)
				quarantinedByLP[lp] = st
				quarantinedCnt++
				changed = true
				break
			}
		}
		if !changed {
			break
		}
	}
	return quarantinedCnt
}

func summarizeQuarantineReasonForState(
	st *PoolFileState,
	fileErrs []poolCompileError,
	activeByLP map[string]*PoolFileState,
	quarantinedByLP map[string]*PoolFileState,
	poolByBase map[string][]*PoolFileState,
) (errCnt int, reason string, isRootCause bool) {
	errCnt = len(fileErrs)
	for _, e := range fileErrs {
		lower := strings.ToLower(e.Msg)
		if strings.Contains(lower, "already defined") ||
			strings.Contains(lower, "duplicate") ||
			strings.Contains(lower, "multiple package") ||
			strings.Contains(lower, "syntax error") ||
			strings.Contains(lower, "unexpected") ||
			strings.Contains(lower, "invalid") ||
			strings.Contains(lower, "parse failed") {
			return errCnt, formatCompileErrorReason(e), true
		}
	}

	missing := collectMissingImportsForState(st, fileErrs, activeByLP)
	if len(missing) > 0 {
		if errCnt == 0 {
			errCnt = len(missing)
		}
		for _, m := range missing {
			if isCascade, rootDep, rootReason := traceMissingImportCause(m, quarantinedByLP); isCascade {
				return errCnt, fmt.Sprintf("cascade-victim (dep: %s, root_reason: %s)", rootDep, rootReason), false
			}
		}
		if len(poolByBase) > 0 {
			var aliasCands []string
			seenCand := make(map[string]struct{})
			for _, c := range poolByBase[path.Base(missing[0])] {
				if c == nil || c == st || c.IsExternalCopy || c.PipelineStatus == models.ProtoPipelineQuarantined {
					continue
				}
				if !isAllowedAutoFixTarget(st, c) {
					continue
				}
				if _, ok := seenCand[c.LogicalPath]; !ok {
					seenCand[c.LogicalPath] = struct{}{}
					aliasCands = append(aliasCands, c.LogicalPath)
				}
			}
			sort.Strings(aliasCands)
			if len(aliasCands) > 0 {
				shown := aliasCands
				if len(shown) > 3 {
					shown = append(append([]string(nil), aliasCands[:3]...), fmt.Sprintf("...(+%d)", len(aliasCands)-3))
				}
				return errCnt, fmt.Sprintf("unresolved-alias (import: %s, candidates: %s)", missing[0], strings.Join(shown, ", ")), true
			}
		}
		return errCnt, fmt.Sprintf("genuinely-missing (file does not exist in any repo): %s", missing[0]), true
	}

	if len(fileErrs) > 0 {
		return errCnt, formatCompileErrorReason(fileErrs[0]), false
	}
	return 1, "编译失败", false
}

// selectR8QuarantineTarget R8 根因优先评分选中唯一最高危害文件：
// 语法错误 / 符号重复定义 / 多包声明等根因错误权重大于下游 unknown/not defined 受害者错误；
// 面对符号重定义冲突时，综合来源权威度、下游影响面（入度）与符号完整度裁决牺牲品，严防误杀规范公共文件。
func selectR8QuarantineTarget(
	activeByLP map[string]*PoolFileState,
	allErrs []poolCompileError,
	errsByFile map[string][]poolCompileError,
) (victim *PoolFileState, isRootCause bool, errCount int, reason string) {
	type candidateScore struct {
		st           *PoolFileState
		score        int
		errCount     int
		isRootCause  bool
		hasSyntaxErr bool
		dupConflict  bool
		firstReason  string
	}

	// 建立符号 -> 定义文件（用于将 duplicate/already defined 回溯追责给上游根因定义者）
	dupSymbolFiles := make(map[string][]*PoolFileState)
	// 建立反向依赖邻接表（计算每个 active 文件的直接与传递下游依赖者数量）
	revAdj := make(map[string][]string, len(activeByLP))
	for _, st := range activeByLP {
		if st == nil {
			continue
		}
		for _, s := range st.Symbols {
			if s.FullName != "" {
				dupSymbolFiles[s.FullName] = append(dupSymbolFiles[s.FullName], st)
			}
		}
		for _, imp := range st.Imports {
			if imp != "" && imp != st.LogicalPath && activeByLP[imp] != nil {
				revAdj[imp] = append(revAdj[imp], st.LogicalPath)
			}
		}
	}

	scores := make(map[string]*candidateScore)
	ensure := func(lp string) *candidateScore {
		if sc, ok := scores[lp]; ok {
			return sc
		}
		st := activeByLP[lp]
		if st == nil {
			return nil
		}
		sc := &candidateScore{st: st}
		scores[lp] = sc
		return sc
	}

	for lp, errs := range errsByFile {
		sc := ensure(lp)
		if sc == nil {
			continue
		}
		sc.errCount += len(errs)
		for _, e := range errs {
			if sc.firstReason == "" {
				if e.Line > 0 {
					sc.firstReason = fmt.Sprintf("L%d:%d %s", e.Line, e.Col, e.Msg)
				} else {
					sc.firstReason = e.Msg
				}
			}
			lower := strings.ToLower(e.Msg)
			isDupMsg := strings.Contains(lower, "already defined") || strings.Contains(lower, "duplicate")
			isSynMsg := strings.Contains(lower, "multiple package") ||
				strings.Contains(lower, "syntax error") ||
				strings.Contains(lower, "unexpected") ||
				strings.Contains(lower, "invalid") ||
				strings.Contains(lower, "parse failed") ||
				(strings.Contains(lower, "option") && strings.Contains(lower, "unknown"))
			switch {
			case isDupMsg || isSynMsg:
				sc.score += 100
				sc.isRootCause = true
				if isSynMsg {
					sc.hasSyntaxErr = true
				}
				if isDupMsg {
					sc.dupConflict = true
				}
			case (strings.Contains(lower, "import") && (strings.Contains(lower, "not found") || strings.Contains(lower, "could not resolve"))) ||
				strings.Contains(lower, "file does not exist"):
				sc.score += 20
			case strings.Contains(lower, "unknown ") || strings.Contains(lower, "not defined"):
				// 受害者报错权重明显低于根因
				sc.score += 1
			default:
				sc.score += 15
			}
			// 若是符号重定义，提高参与冲突的所有上游文件根因权重，并标记为符号冲突参与方
			if m := reAlreadyDefinedSymbol.FindStringSubmatch(e.Msg); len(m) >= 2 {
				sc.dupConflict = true
				for _, owner := range dupSymbolFiles[strings.TrimPrefix(m[1], ".")] {
					if osc := ensure(owner.LogicalPath); osc != nil {
						osc.score += 80
						osc.isRootCause = true
						osc.dupConflict = true
						if osc.firstReason == "" {
							osc.firstReason = "符号冲突根因: " + e.Msg
						}
					}
				}
			}
		}
	}

	// 若仍有未带文件名的全局错误，兜底归入 active 中首文件
	if len(scores) == 0 && len(allErrs) > 0 {
		for _, lp := range sortedActiveLogicalPaths(activeByLP) {
			st := activeByLP[lp]
			return st, true, len(allErrs), allErrs[0].Msg
		}
	}

	dependentCount := make(map[string]int, len(scores))
	for lp := range scores {
		seen := map[string]bool{lp: true}
		q := []string{lp}
		cnt := 0
		for len(q) > 0 {
			cur := q[0]
			q = q[1:]
			for _, dep := range revAdj[cur] {
				if !seen[dep] {
					seen[dep] = true
					cnt++
					q = append(q, dep)
				}
			}
		}
		dependentCount[lp] = cnt
	}

	severityBucket := func(sc *candidateScore) int {
		if sc.hasSyntaxErr || sc.score >= 80 {
			return 3
		}
		if sc.score >= 20 {
			return 2
		}
		if sc.score >= 15 {
			return 1
		}
		return 0
	}

	var ordered []*candidateScore
	for _, sc := range scores {
		ordered = append(ordered, sc)
	}
	sort.Slice(ordered, func(i, j int) bool {
		bi, bj := severityBucket(ordered[i]), severityBucket(ordered[j])
		if bi != bj {
			return bi > bj
		}
		if ordered[i].hasSyntaxErr != ordered[j].hasSyntaxErr {
			return ordered[i].hasSyntaxErr
		}
		pureDupI := !ordered[i].hasSyntaxErr && ordered[i].dupConflict
		pureDupJ := !ordered[j].hasSyntaxErr && ordered[j].dupConflict
		if bi == 3 && pureDupI && pureDupJ {
			// 符号重定义竞争组：先隔离低权威副本，再隔离下游影响面小者与残缺副本，避免误杀规范公共文件
			ti, tj := fileAuthorityTier(ordered[i].st), fileAuthorityTier(ordered[j].st)
			if ti != tj {
				return ti > tj
			}
			di, dj := dependentCount[ordered[i].st.LogicalPath], dependentCount[ordered[j].st.LogicalPath]
			if di != dj {
				return di < dj
			}
			si, sj := len(ordered[i].st.Symbols), len(ordered[j].st.Symbols)
			if si != sj {
				return si < sj
			}
		}
		if ordered[i].score != ordered[j].score {
			return ordered[i].score > ordered[j].score
		}
		ti, tj := fileAuthorityTier(ordered[i].st), fileAuthorityTier(ordered[j].st)
		if ti != tj {
			return ti > tj
		}
		di, dj := dependentCount[ordered[i].st.LogicalPath], dependentCount[ordered[j].st.LogicalPath]
		if di != dj {
			return di < dj
		}
		if ordered[i].errCount != ordered[j].errCount {
			return ordered[i].errCount > ordered[j].errCount
		}
		return ordered[i].st.LogicalPath > ordered[j].st.LogicalPath
	})
	if len(ordered) == 0 {
		return nil, false, 0, ""
	}
	best := ordered[0]
	if best.firstReason == "" && len(allErrs) > 0 {
		best.firstReason = allErrs[0].Msg
	}
	return best.st, best.isRootCause, best.errCount, best.firstReason
}

func exportReconciledWorkspace(protosDir string, runID uint64, out *PoolReconcileOutput) (string, string, error) {
	if out == nil {
		return "", "", nil
	}
	mgr := NewProtoTreeManager(protosDir)
	files := make(map[string][]byte)
	for _, st := range out.Files {
		if st.PipelineStatus == models.ProtoPipelineQuarantined || st.IsExternalCopy {
			continue
		}
		if !st.InServiceClosure {
			continue
		}
		if st.LogicalPath == "" {
			continue
		}
		files[st.LogicalPath] = []byte(st.Content)
	}
	return mgr.WriteAndSwitchWorkspace(runID, files, &out.Report)
}

func stateHasService(st *PoolFileState) bool {
	if st == nil {
		return false
	}
	for _, s := range st.Symbols {
		if strings.EqualFold(s.Kind, "SERVICE") {
			return true
		}
	}
	return false
}

func recomputeClosureFromSeeds(states []*PoolFileState, poolByLP map[string][]*PoolFileState, poolByBase map[string][]*PoolFileState) {
	var queue []*PoolFileState
	seen := make(map[*PoolFileState]bool, len(states))
	for _, st := range states {
		if st.PipelineStatus == models.ProtoPipelineQuarantined || st.IsExternalCopy {
			st.InServiceClosure = false
			continue
		}
		if st.IsUServiceSource || stateHasService(st) {
			st.InServiceClosure = true
			seen[st] = true
			queue = append(queue, st)
		} else {
			st.InServiceClosure = false
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, imp := range cur.Imports {
			if imp == "" || normalize.IsWellKnownProtoImport(imp) {
				continue
			}
			var next *PoolFileState
			if cands := poolByLP[imp]; len(cands) > 0 {
				for _, c := range cands {
					if !c.IsExternalCopy {
						next = c
						break
					}
				}
				if next == nil {
					next = cands[0]
				}
			} else if baseCands := poolByBase[path.Base(imp)]; len(baseCands) == 1 {
				next = baseCands[0]
			}
			if next != nil && next.PipelineStatus != models.ProtoPipelineQuarantined && !next.IsExternalCopy && !seen[next] {
				next.InServiceClosure = true
				seen[next] = true
				queue = append(queue, next)
			}
		}
	}
}
