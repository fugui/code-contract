package pool

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"sort"
	"strings"

	"code-contract/internal/server/gitclient/normalize"
	"code-contract/models"
)

func normalizeImportList(imps []string, stripPG bool) []string {
	if len(imps) == 0 {
		return nil
	}
	out := make([]string, 0, len(imps))
	for _, imp := range imps {
		trimmed := strings.TrimSpace(imp)
		if trimmed == "" {
			continue
		}
		if !strings.Contains(trimmed, "/") || normalize.IsWellKnownProtoImport(trimmed) {
			out = append(out, trimmed)
		} else {
			out = append(out, normalize.NormalizeLogicalPath(trimmed, stripPG))
		}
	}
	return out
}

func commentOutImportInSource(content, targetImp, reasonTag string, stripPG bool) (string, bool) {
	targetNorm := normalize.NormalizeLogicalPath(targetImp, stripPG)
	lines := strings.Split(content, "\n")
	changed := false
	inBlk := false
	for i, ln := range lines {
		code, nextBlk := normalize.StripLineCommentsAndTrackBlock(ln, inBlk)
		inBlk = nextBlk
		if strings.TrimSpace(code) == "" {
			continue
		}
		if m := normalize.ImportStmtRegex.FindStringSubmatch(ln); len(m) == 4 {
			origImp := strings.TrimSpace(m[2])
			if origImp == targetImp || (targetNorm != "" && normalize.NormalizeLogicalPath(origImp, stripPG) == targetNorm) {
				if reasonTag != "" {
					lines[i] = fmt.Sprintf("// %s // %s", ln, reasonTag)
				} else {
					lines[i] = "// " + ln
				}
				changed = true
			}
		}
	}
	if !changed {
		return content, false
	}
	return strings.Join(lines, "\n"), true
}

func stripSelfImportsInPool(states []*PoolFileState, report *PoolReconcileReport, stripPG bool) {
	validByLP := make(map[string][]*PoolFileState, len(states))
	validPrimaryByBase := make(map[string]map[string]struct{}, len(states))
	for _, st := range states {
		if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" || st.LogicalPath == "" {
			continue
		}
		validByLP[st.LogicalPath] = append(validByLP[st.LogicalPath], st)
		if !st.IsExternalCopy {
			b := path.Base(st.LogicalPath)
			if validPrimaryByBase[b] == nil {
				validPrimaryByBase[b] = make(map[string]struct{})
			}
			validPrimaryByBase[b][st.LogicalPath] = struct{}{}
		}
	}

	hasOtherLPForBase := func(base, selfLP string) bool {
		for lp := range validPrimaryByBase[base] {
			if lp != selfLP {
				return true
			}
		}
		return false
	}
	hasOtherFileAtLP := func(lp string, self *PoolFileState) bool {
		for _, c := range validByLP[lp] {
			if c != self && c.LogicalPath != self.LogicalPath {
				return true
			}
		}
		return false
	}

	for _, st := range states {
		if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" || st.LogicalPath == "" {
			continue
		}
		selfBase := path.Base(st.LogicalPath)
		var selfImps []string
		for _, imp := range st.Imports {
			if imp == "" || normalize.IsWellKnownProtoImport(imp) {
				continue
			}
			normImp := normalize.NormalizeLogicalPath(imp, stripPG)
			isExactSelf := normImp == st.LogicalPath
			isPseudoSelf := !isExactSelf &&
				path.Base(normImp) == selfBase &&
				!hasOtherFileAtLP(normImp, st) &&
				!hasOtherLPForBase(selfBase, st.LogicalPath)
			if isExactSelf || isPseudoSelf {
				selfImps = append(selfImps, imp)
			}
		}
		if len(selfImps) == 0 {
			continue
		}
		edited := false
		for _, sImp := range selfImps {
			if nc, ok := commentOutImportInSource(st.Content, sImp, "auto-removed self-import", stripPG); ok {
				st.Content = nc
				edited = true
				if report != nil {
					report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
						FilePath:  st.LogicalPath,
						RepoName:  st.RepoName,
						FixKind:   "self_import_strip",
						OldImport: sImp,
						NewImport: "",
						RepoID:    st.GitRepoID,
						BundleID:  st.BundleID,
					})
				}
			}
		}
		if edited {
			refreshPoolStateAfterEdit(st)
			st.Imports = normalizeImportList(st.Imports, stripPG)
		}
	}
}

func computeProtoContentFingerprints(content string, imports []string, stripPG bool, aliasRedirect map[string]string) (strictSHA, bodySHA, importBasesKey string, hasDecl bool) {
	lines := strings.Split(content, "\n")
	strictLines := make([]string, 0, len(lines))
	bodyLines := make([]string, 0, len(lines))
	inBlk := false
	for _, ln := range lines {
		code, nextBlk := normalize.StripLineCommentsAndTrackBlock(ln, inBlk)
		inBlk = nextBlk
		trimmed := strings.TrimSpace(code)
		if trimmed == "" {
			continue
		}
		strictLines = append(strictLines, trimmed)
		if normalize.ImportStmtRegex.MatchString(trimmed) {
			continue
		}
		bodyLines = append(bodyLines, trimmed)
		if strings.HasPrefix(trimmed, "message ") ||
			strings.HasPrefix(trimmed, "message\t") ||
			strings.HasPrefix(trimmed, "enum ") ||
			strings.HasPrefix(trimmed, "enum\t") ||
			strings.HasPrefix(trimmed, "service ") ||
			strings.HasPrefix(trimmed, "service\t") ||
			strings.HasPrefix(trimmed, "extend ") ||
			strings.HasPrefix(trimmed, "extend\t") {
			hasDecl = true
		}
	}

	sSum := sha256.Sum256([]byte(strings.Join(strictLines, "\n")))
	bSum := sha256.Sum256([]byte(strings.Join(bodyLines, "\n")))
	strictSHA = hex.EncodeToString(sSum[:])
	bodySHA = hex.EncodeToString(bSum[:])

	baseKeys := make([]string, 0, len(imports))
	for _, imp := range imports {
		t := strings.TrimSpace(imp)
		if t == "" {
			continue
		}
		if normalize.IsWellKnownProtoImport(t) {
			baseKeys = append(baseKeys, "wkt:"+normalize.NormalizeLogicalPath(t, false))
			continue
		}
		norm := normalize.NormalizeLogicalPath(t, stripPG)
		if len(aliasRedirect) > 0 {
			if target, ok := aliasRedirect[norm]; ok && target != "" {
				norm = target
			}
		}
		baseKeys = append(baseKeys, path.Base(norm))
	}
	sort.Strings(baseKeys)
	importBasesKey = strings.Join(baseKeys, "|")
	return strictSHA, bodySHA, importBasesKey, hasDecl
}

func isTestOrVendorPath(lp string) bool {
	for _, seg := range strings.Split(strings.ToLower(strings.Trim(strings.ReplaceAll(lp, "\\", "/"), "/")), "/") {
		switch seg {
		case "testbench", "devbench", "simulator", "simulators", "test", "testdata", "tests", "mock", "mocks", "vendor", "third_party", "lt_include":
			return true
		}
		if strings.HasPrefix(seg, "devbench-") || strings.HasSuffix(seg, "-simulator") || strings.HasSuffix(seg, "_simulator") {
			return true
		}
	}
	return false
}

// isShadowOrTestState 判断文件是否来自测试/仿真/vendor 影子路径或仿真仓库（除非已被人工显式裁决为权威源）。
func isShadowOrTestState(st *PoolFileState) bool {
	if st == nil {
		return false
	}
	if st.ManualOwnerBundleID > 0 && st.BundleID == st.ManualOwnerBundleID {
		return false
	}
	if isTestOrVendorPath(st.LogicalPath) || isTestOrVendorPath(st.RepoFilePath) {
		return true
	}
	if !st.IsHarvestedBase && st.Category != models.ProtoCategoryBaseLib {
		repoL := strings.ToLower(strings.TrimSpace(st.RepoName))
		subL := strings.ToLower(strings.TrimSpace(st.SubsystemSlug))
		for _, kw := range []string{"testbench", "devbench", "simulator"} {
			if strings.Contains(repoL, kw) || strings.Contains(subL, kw) {
				return true
			}
		}
	}
	return false
}

// fileAuthorityTier 返回统一来源权威度分层（值越小越权威）：
// 0=MANUAL 人工仲裁，1=正式 BASE_LIB/共享基座，2=正式业务仓，3=测试/仿真/vendor 影子副本。
func fileAuthorityTier(st *PoolFileState) int {
	if st == nil {
		return 3
	}
	if st.ManualOwnerBundleID > 0 && st.BundleID == st.ManualOwnerBundleID {
		return 0
	}
	if (st.Category == models.ProtoCategoryBaseLib || st.IsHarvestedBase) && !isShadowOrTestState(st) {
		return 1
	}
	if !isShadowOrTestState(st) {
		return 2
	}
	return 3
}

// isAllowedAutoFixTarget 为 R7 自动改写提供硬护栏：严禁将正式业务文件改写指向测试/仿真影子副本。
func isAllowedAutoFixTarget(caller, cand *PoolFileState) bool {
	if caller == nil || cand == nil || caller == cand {
		return false
	}
	if !isShadowOrTestState(caller) && isShadowOrTestState(cand) {
		return false
	}
	return true
}

func selectContentAliasCanonical(
	grp []*PoolFileState,
	inDegree map[string]int,
	physDirVotes map[string]int,
	repoFileCounts map[uint64]int,
) *PoolFileState {
	if len(grp) == 0 {
		return nil
	}
	sorted := append([]*PoolFileState(nil), grp...)

	sort.Slice(sorted, func(i, j int) bool {
		ti, tj := fileAuthorityTier(sorted[i]), fileAuthorityTier(sorted[j])
		if ti != tj {
			return ti < tj
		}
		di, dj := inDegree[sorted[i].LogicalPath], inDegree[sorted[j].LogicalPath]
		if di != dj {
			return di > dj
		}
		// 自由目录与大仓自洽权重
		vi, vj := physDirVotes[sorted[i].PhysDirKey], physDirVotes[sorted[j].PhysDirKey]
		if (vi > 0) != (vj > 0) {
			return vi > 0
		}
		if len(sorted[i].LogicalPath) != len(sorted[j].LogicalPath) {
			return len(sorted[i].LogicalPath) < len(sorted[j].LogicalPath)
		}
		ri, rj := repoFileCounts[sorted[i].GitRepoID], repoFileCounts[sorted[j].GitRepoID]
		if ri != rj {
			return ri > rj
		}
		if sorted[i].LogicalPath != sorted[j].LogicalPath {
			return sorted[i].LogicalPath < sorted[j].LogicalPath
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

// reconcileContentAliases 执行 R3.5 内容别名层：
// 1) 剥离自指 import；2) 两级安全等价分组（完整规范内容 -> 仅 import 坐标差异且含声明+同 basename 依赖）；
// 3) 权威选主并保留别名原 LogicalPath 标记 AliasOf+IsExternalCopy=true；4) 在源码层真实重写消费者 import，消除级联缺文件与互指伪环。
func reconcileContentAliases(
	states []*PoolFileState,
	report *PoolReconcileReport,
	physDirVotes map[string]int,
	repoFileCounts map[uint64]int,
	stripPG bool,
) {
	if len(states) == 0 {
		return
	}

	stripSelfImportsInPool(states, report, stripPG)

	inDegree := make(map[string]int, len(states))
	for _, st := range states {
		if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined {
			continue
		}
		for _, imp := range st.Imports {
			if imp == "" || normalize.IsWellKnownProtoImport(imp) {
				continue
			}
			inDegree[normalize.NormalizeLogicalPath(imp, stripPG)]++
		}
	}

	type aliasGroupMeta struct {
		winner    *PoolFileState
		matchTier string
		members   []*PoolFileState
	}
	groupByCanonical := make(map[*PoolFileState]*aliasGroupMeta)

	markGroup := func(grp []*PoolFileState, tier string) {
		winner := selectContentAliasCanonical(grp, inDegree, physDirVotes, repoFileCounts)
		if winner == nil || winner.LogicalPath == "" {
			return
		}
		for _, m := range grp {
			if m == winner {
				continue
			}
			// 跨仓同逻辑路径等价副本保留给 R3 展示 content_identical=true；
			// 仅折叠跨坐标等价副本（LogicalPath 不同）及同 Bundle 内同路径等价副本（防止 23505 / 误隔离）
			if m.LogicalPath == winner.LogicalPath && (m.BundleID == 0 || m.BundleID != winner.BundleID) {
				continue
			}
			// 若不同路径副本自身已由人工显式指认归属，则尊重人工仲裁，不静默折叠
			if m.LogicalPath != winner.LogicalPath && m.ManualOwnerBundleID > 0 && m.BundleID == m.ManualOwnerBundleID {
				continue
			}
			m.AliasOf = winner.LogicalPath
			m.IsExternalCopy = true
			m.InServiceClosure = false
			meta := groupByCanonical[winner]
			if meta == nil {
				meta = &aliasGroupMeta{
					winner:    winner,
					matchTier: tier,
				}
				groupByCanonical[winner] = meta
			}
			meta.members = append(meta.members, m)
		}
	}

	// Tier 1: 完整去注释规范内容一致
	strictGroups := make(map[string][]*PoolFileState)
	for _, st := range states {
		if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.LogicalPath == "" || strings.TrimSpace(st.Content) == "" {
			continue
		}
		strictSHA, _, _, hasDecl := computeProtoContentFingerprints(st.Content, st.Imports, stripPG, nil)
		if len(st.Symbols) == 0 && !hasDecl {
			continue
		}
		strictGroups[strictSHA] = append(strictGroups[strictSHA], st)
	}
	strictKeys := make([]string, 0, len(strictGroups))
	for k, grp := range strictGroups {
		if len(grp) >= 2 {
			strictKeys = append(strictKeys, k)
		}
	}
	sort.Strings(strictKeys)
	for _, k := range strictKeys {
		markGroup(strictGroups[k], "EXACT_CONTENT")
	}

	// 构建第一阶段安全路径映射（用于 Tier 2 最多 2 轮不动点识别）
	buildSafeAliasMap := func() map[string]string {
		byLP := make(map[string][]*PoolFileState, len(states))
		for _, st := range states {
			if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.LogicalPath == "" {
				continue
			}
			byLP[st.LogicalPath] = append(byLP[st.LogicalPath], st)
		}
		rawMap := make(map[string]string)
		for lp, grp := range byLP {
			target := ""
			allSame := true
			for _, st := range grp {
				if st.AliasOf == "" || st.AliasOf == lp {
					allSame = false
					break
				}
				if target == "" {
					target = st.AliasOf
				} else if st.AliasOf != target {
					allSame = false
					break
				}
			}
			if allSame && target != "" {
				rawMap[lp] = target
			}
		}
		// 传递压缩（带环防护）
		resolved := make(map[string]string, len(rawMap))
		for lp, t := range rawMap {
			seen := map[string]bool{lp: true}
			cur := t
			for {
				if seen[cur] {
					break
				}
				seen[cur] = true
				next, ok := rawMap[cur]
				if !ok || next == "" {
					break
				}
				cur = next
			}
			if cur != "" && cur != lp {
				resolved[lp] = cur
			}
		}
		return resolved
	}

	// Tier 2: 剥离 import 后的正文一致 + 含声明符号 + import basename 多重集一致（最多 2 轮）
	for round := 0; round < 2; round++ {
		aliasRedirect := buildSafeAliasMap()
		bodyGroups := make(map[string][]*PoolFileState)
		for _, st := range states {
			if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" || st.LogicalPath == "" || strings.TrimSpace(st.Content) == "" {
				continue
			}
			_, bodySHA, impKey, hasDecl := computeProtoContentFingerprints(st.Content, st.Imports, stripPG, aliasRedirect)
			if len(st.Symbols) == 0 && !hasDecl {
				continue
			}
			composite := bodySHA + "::" + impKey
			bodyGroups[composite] = append(bodyGroups[composite], st)
		}
		bodyKeys := make([]string, 0, len(bodyGroups))
		for k, grp := range bodyGroups {
			if len(grp) >= 2 {
				bodyKeys = append(bodyKeys, k)
			}
		}
		sort.Strings(bodyKeys)
		if len(bodyKeys) == 0 {
			break
		}
		before := len(groupByCanonical)
		for _, k := range bodyKeys {
			markGroup(bodyGroups[k], "BODY_AND_IMPORTS")
		}
		if len(groupByCanonical) == before {
			break
		}
	}

	aliasMap := buildSafeAliasMap()
	rewriteCountByCanonical := make(map[string]int)

	if len(aliasMap) > 0 {
		sortedStates := append([]*PoolFileState(nil), states...)
		sortPoolStates(sortedStates)
		for _, st := range sortedStates {
			if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" || st.LogicalPath == "" {
				continue
			}
			// 快速检查是否命中任何 alias 或自指
			lines := strings.Split(st.Content, "\n")
			presentTargets := make(map[string]bool)
			inBlk := false
			for _, ln := range lines {
				code, nextBlk := normalize.StripLineCommentsAndTrackBlock(ln, inBlk)
				inBlk = nextBlk
				if strings.TrimSpace(code) == "" {
					continue
				}
				if m := normalize.ImportStmtRegex.FindStringSubmatch(ln); len(m) == 4 {
					norm := normalize.NormalizeLogicalPath(m[2], stripPG)
					if norm != "" && aliasMap[norm] == "" && norm != st.LogicalPath {
						presentTargets[norm] = true
					}
				}
			}

			edited := false
			inBlk = false
			for i, ln := range lines {
				code, nextBlk := normalize.StripLineCommentsAndTrackBlock(ln, inBlk)
				inBlk = nextBlk
				if strings.TrimSpace(code) == "" {
					continue
				}
				m := normalize.ImportStmtRegex.FindStringSubmatch(ln)
				if len(m) != 4 {
					continue
				}
				origImp := strings.TrimSpace(m[2])
				if origImp == "" || normalize.IsWellKnownProtoImport(origImp) {
					continue
				}
				normImp := normalize.NormalizeLogicalPath(origImp, stripPG)
				if normImp == st.LogicalPath {
					lines[i] = fmt.Sprintf("// %s // auto-removed self-import", ln)
					edited = true
					if report != nil {
						report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
							FilePath:  st.LogicalPath,
							RepoName:  st.RepoName,
							FixKind:   "self_import_strip",
							OldImport: normImp,
							RepoID:    st.GitRepoID,
							BundleID:  st.BundleID,
						})
					}
					continue
				}
				canonicalTarget, isAlias := aliasMap[normImp]
				if !isAlias || canonicalTarget == "" {
					continue
				}
				if canonicalTarget == st.LogicalPath {
					lines[i] = fmt.Sprintf("// %s // auto-removed self-import via content_alias", ln)
					edited = true
					rewriteCountByCanonical[canonicalTarget]++
					if report != nil {
						report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
							FilePath:  st.LogicalPath,
							RepoName:  st.RepoName,
							FixKind:   "content_alias",
							OldImport: normImp,
							NewImport: "",
							RepoID:    st.GitRepoID,
							BundleID:  st.BundleID,
						})
					}
					continue
				}
				if presentTargets[canonicalTarget] {
					lines[i] = fmt.Sprintf("// %s // auto-dedup content_alias -> %s", ln, canonicalTarget)
					edited = true
					rewriteCountByCanonical[canonicalTarget]++
					if report != nil {
						report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
							FilePath:  st.LogicalPath,
							RepoName:  st.RepoName,
							FixKind:   "content_alias",
							OldImport: normImp,
							NewImport: canonicalTarget,
							RepoID:    st.GitRepoID,
							BundleID:  st.BundleID,
						})
					}
					continue
				}
				lines[i] = fmt.Sprintf(`%s"%s"%s`, m[1], canonicalTarget, m[3])
				presentTargets[canonicalTarget] = true
				edited = true
				rewriteCountByCanonical[canonicalTarget]++
				if report != nil {
					report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
						FilePath:  st.LogicalPath,
						RepoName:  st.RepoName,
						FixKind:   "content_alias",
						OldImport: normImp,
						NewImport: canonicalTarget,
						RepoID:    st.GitRepoID,
						BundleID:  st.BundleID,
					})
				}
			}

			if edited {
				st.Content = strings.Join(lines, "\n")
				refreshPoolStateAfterEdit(st)
				st.Imports = normalizeImportList(st.Imports, stripPG)
			}
		}
	}

	if report != nil {
		aliases := make([]PoolAliasEntry, 0, len(groupByCanonical))
		for winner, meta := range groupByCanonical {
			pathSet := make(map[string]struct{}, len(meta.members))
			for _, m := range meta.members {
				if m.LogicalPath != "" && m.LogicalPath != winner.LogicalPath {
					pathSet[m.LogicalPath] = struct{}{}
				}
			}
			aliasPaths := make([]string, 0, len(pathSet))
			for ap := range pathSet {
				aliasPaths = append(aliasPaths, ap)
			}
			sort.Strings(aliasPaths)
			aliases = append(aliases, PoolAliasEntry{
				CanonicalPath:    winner.LogicalPath,
				CanonicalRepo:    winner.RepoName,
				AliasPaths:       aliasPaths,
				AliasMemberCount: len(meta.members),
				MatchTier:        meta.matchTier,
				RewrittenCount:   rewriteCountByCanonical[winner.LogicalPath],
			})
		}
		sort.Slice(aliases, func(i, j int) bool {
			if aliases[i].CanonicalPath != aliases[j].CanonicalPath {
				return aliases[i].CanonicalPath < aliases[j].CanonicalPath
			}
			return aliases[i].CanonicalRepo < aliases[j].CanonicalRepo
		})
		report.Aliases = aliases
	}

	stripSelfImportsInPool(states, report, stripPG)
}

// reconcilePoolSafeImportCoordinates 对全池 NORMALIZED 文件（含闭包外）执行安全的缺失 import 坐标对齐：
// 1) 优先匹配 global.import_rewrites 显式映射（最多 3 跳防环）；
// 2) 若启用 enableUniqueBasename，则在全池去重规范文件中按唯一 basename（或唯一 BASE_LIB）安全重写；
// 3) 多业务仓歧义绝不静默择一，且通过顶层符号碰撞护栏与行内去重保障安全，全部留痕至 report.AutoFixes。
func reconcilePoolSafeImportCoordinates(
	states []*PoolFileState,
	report *PoolReconcileReport,
	govDoc *normalize.GovernanceConfigDoc,
	enableUniqueBasename bool,
	stripPG bool,
) {
	if len(states) == 0 {
		return
	}

	validByLP := make(map[string]*PoolFileState, len(states))
	poolByLP := make(map[string][]*PoolFileState, len(states))
	rawByBase := make(map[string][]*PoolFileState, len(states))
	seenLPByBase := make(map[string]map[string]bool)

	sortedProviders := append([]*PoolFileState(nil), states...)
	sortPoolStates(sortedProviders)
	for _, st := range sortedProviders {
		if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" || st.LogicalPath == "" {
			continue
		}
		poolByLP[st.LogicalPath] = append(poolByLP[st.LogicalPath], st)
		if st.IsExternalCopy {
			continue
		}
		if _, exists := validByLP[st.LogicalPath]; !exists {
			validByLP[st.LogicalPath] = st
		}
		b := path.Base(st.LogicalPath)
		if seenLPByBase[b] == nil {
			seenLPByBase[b] = make(map[string]bool)
		}
		if !seenLPByBase[b][st.LogicalPath] {
			seenLPByBase[b][st.LogicalPath] = true
			rawByBase[b] = append(rawByBase[b], st)
		}
	}

	validByBase := rawByBase
	perClosureCompile := true
	if govDoc != nil && govDoc.Global.PoolReconcile != nil {
		perClosureCompile = govDoc.Global.PoolReconcile.EffectivePerClosureCompile()
	}

	explicitMap := make(map[string]string)
	if govDoc != nil && len(govDoc.Global.ImportRewrites) > 0 {
		for rawK, rawV := range govDoc.Global.ImportRewrites {
			k := strings.TrimSpace(rawK)
			v := strings.TrimSpace(rawV)
			if k == "" || v == "" || strings.Contains(k, "+import:") {
				continue
			}
			explicitMap[k] = v
			if nk := normalize.NormalizeLogicalPath(k, stripPG); nk != "" {
				if _, exists := explicitMap[nk]; !exists {
					explicitMap[nk] = v
				}
			}
		}
	}

	resolveExplicitRewrite := func(rawImp, normImp string) string {
		if len(explicitMap) == 0 {
			return ""
		}
		cur, ok := explicitMap[rawImp]
		if !ok {
			cur, ok = explicitMap[normImp]
		}
		if !ok || strings.TrimSpace(cur) == "" {
			return ""
		}
		seen := map[string]bool{rawImp: true, normImp: true}
		for hop := 0; hop < 3; hop++ {
			normCur := normalize.NormalizeLogicalPath(cur, stripPG)
			if seen[cur] || (normCur != "" && seen[normCur]) {
				return ""
			}
			seen[cur] = true
			if normCur != "" {
				seen[normCur] = true
			}
			next, hasNext := explicitMap[cur]
			if !hasNext && normCur != "" {
				next, hasNext = explicitMap[normCur]
			}
			if !hasNext || strings.TrimSpace(next) == "" {
				if normCur != "" {
					return normCur
				}
				return strings.TrimSpace(cur)
			}
			cur = strings.TrimSpace(next)
		}
		normFinal := normalize.NormalizeLogicalPath(cur, stripPG)
		if normFinal != "" {
			return normFinal
		}
		return strings.TrimSpace(cur)
	}

	sortedStates := append([]*PoolFileState(nil), states...)
	sortPoolStates(sortedStates)

	for _, st := range sortedStates {
		if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" || st.LogicalPath == "" || strings.TrimSpace(st.Content) == "" {
			continue
		}

		lines := strings.Split(st.Content, "\n")
		presentTargets := make(map[string]bool)
		inBlk := false
		for _, ln := range lines {
			code, nextBlk := normalize.StripLineCommentsAndTrackBlock(ln, inBlk)
			inBlk = nextBlk
			if strings.TrimSpace(code) == "" {
				continue
			}
			if m := normalize.ImportStmtRegex.FindStringSubmatch(ln); len(m) == 4 {
				norm := normalize.NormalizeLogicalPath(m[2], stripPG)
				if norm != "" && validByLP[norm] != nil && norm != st.LogicalPath {
					presentTargets[norm] = true
				}
			}
		}

		edited := false
		inBlk = false
		for i, ln := range lines {
			code, nextBlk := normalize.StripLineCommentsAndTrackBlock(ln, inBlk)
			inBlk = nextBlk
			if strings.TrimSpace(code) == "" {
				continue
			}
			m := normalize.ImportStmtRegex.FindStringSubmatch(ln)
			if len(m) != 4 {
				continue
			}
			origImp := strings.TrimSpace(m[2])
			if origImp == "" || normalize.IsWellKnownProtoImport(origImp) {
				continue
			}
			normImp := normalize.NormalizeLogicalPath(origImp, stripPG)
			if normImp == "" || normImp == st.LogicalPath || validByLP[normImp] != nil {
				continue
			}

			var target *PoolFileState
			fixKind := ""

			// A. 显式治理配置映射优先 (global.import_rewrites)
			if mapped := resolveExplicitRewrite(origImp, normImp); mapped != "" {
				if cand := validByLP[mapped]; cand != nil && cand != st && cand.LogicalPath != st.LogicalPath {
					target = cand
					fixKind = "import_rewrite"
				}
			}

			// B. 唯一 basename 回退（严格遵守 isAllowedAutoFixTarget，仅当明确无歧义或存在唯一 BASE_LIB 提供方时采用）
			if target == nil && enableUniqueBasename {
				baseName := path.Base(normImp)
				var cands []*PoolFileState
				for _, c := range validByBase[baseName] {
					if c != st && c.LogicalPath != st.LogicalPath && isAllowedAutoFixTarget(st, c) {
						cands = append(cands, c)
					}
				}
				if len(cands) > 1 {
					var nonShadowCands []*PoolFileState
					for _, c := range cands {
						if !isShadowOrTestState(c) {
							nonShadowCands = append(nonShadowCands, c)
						}
					}
					if len(nonShadowCands) > 0 {
						cands = nonShadowCands
					}
				}
				if len(cands) == 1 {
					target = cands[0]
					fixKind = "unique_basename"
				} else if len(cands) > 1 {
					var baseCands []*PoolFileState
					for _, c := range cands {
						if c.Category == models.ProtoCategoryBaseLib || c.IsHarvestedBase {
							baseCands = append(baseCands, c)
						}
					}
					if len(baseCands) == 1 {
						target = baseCands[0]
						fixKind = "unique_basename"
					}
				}
			}

			if target == nil || target == st || target.LogicalPath == st.LogicalPath {
				continue
			}

			// C. 顶层非包符号碰撞护栏
			if hasDirectImportSymbolCollisionScoped(st, normImp, target, validByLP, poolByLP, perClosureCompile, stripPG) {
				continue
			}

			// D. 源码副本真实重写 & 审计留痕
			if presentTargets[target.LogicalPath] {
				lines[i] = fmt.Sprintf("// %s // auto-dedup %s -> %s", ln, fixKind, target.LogicalPath)
			} else {
				lines[i] = fmt.Sprintf(`%s"%s"%s`, m[1], target.LogicalPath, m[3])
				presentTargets[target.LogicalPath] = true
			}
			edited = true

			if report != nil {
				report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
					FilePath:  st.LogicalPath,
					RepoName:  st.RepoName,
					FixKind:   fixKind,
					OldImport: normImp,
					NewImport: target.LogicalPath,
					RepoID:    st.GitRepoID,
					BundleID:  st.BundleID,
				})
			}
			st.Diagnostics = append(st.Diagnostics, normalize.NormalizeDiagnostic{
				RepoFilePath: st.RepoFilePath,
				RuleID:       "AUTO_FIX_IMPORT_REWRITE",
				Severity:     "INFO",
				Line:         i + 1,
				Message:      fmt.Sprintf("Stage3 %s: %s -> %s", fixKind, normImp, target.LogicalPath),
			})
		}

		if edited {
			st.Content = strings.Join(lines, "\n")
			refreshPoolStateAfterEdit(st)
			st.Imports = normalizeImportList(st.Imports, stripPG)
		}
	}
}

func compareSymbolCollisionWinner(a, b *PoolFileState, inDegree map[string]int) bool {
	ta, tb := fileAuthorityTier(a), fileAuthorityTier(b)
	if ta != tb {
		return ta < tb
	}
	da, db := inDegree[a.LogicalPath], inDegree[b.LogicalPath]
	if da != db {
		return da > db
	}
	if len(a.Symbols) != len(b.Symbols) {
		return len(a.Symbols) > len(b.Symbols)
	}
	if a.WasR8Quarantined != b.WasR8Quarantined {
		return !a.WasR8Quarantined
	}
	if len(a.LogicalPath) != len(b.LogicalPath) {
		return len(a.LogicalPath) < len(b.LogicalPath)
	}
	if a.LogicalPath != b.LogicalPath {
		return a.LogicalPath < b.LogicalPath
	}
	return a.ProtoFileID < b.ProtoFileID
}

func isSymbolSuperset(winner, loser *PoolFileState) bool {
	if winner == nil || loser == nil || len(loser.Symbols) == 0 {
		return false
	}
	winSyms := make(map[string]struct{}, len(winner.Symbols))
	for _, s := range winner.Symbols {
		fn := strings.TrimPrefix(strings.TrimSpace(s.FullName), ".")
		if fn != "" {
			winSyms[fn] = struct{}{}
		}
	}
	hasAny := false
	for _, s := range loser.Symbols {
		fn := strings.TrimPrefix(strings.TrimSpace(s.FullName), ".")
		if fn == "" {
			continue
		}
		hasAny = true
		if _, ok := winSyms[fn]; !ok {
			return false
		}
	}
	return hasAny
}

func rewriteConsumersFromLoserToWinner(
	states []*PoolFileState,
	winner, loser *PoolFileState,
	report *PoolReconcileReport,
	stripPG bool,
) {
	if winner == nil || loser == nil || winner.LogicalPath == "" || loser.LogicalPath == "" || winner.LogicalPath == loser.LogicalPath {
		return
	}
	sorted := append([]*PoolFileState(nil), states...)
	sortPoolStates(sorted)
	for _, consumer := range sorted {
		if consumer == nil || consumer == winner || consumer == loser ||
			consumer.PipelineStatus == models.ProtoPipelineQuarantined ||
			consumer.AliasOf != "" ||
			strings.TrimSpace(consumer.Content) == "" {
			continue
		}
		if !isAllowedAutoFixTarget(consumer, winner) {
			continue
		}
		lines := strings.Split(consumer.Content, "\n")
		hasWinner := false
		inBlk := false
		for _, ln := range lines {
			code, nextBlk := normalize.StripLineCommentsAndTrackBlock(ln, inBlk)
			inBlk = nextBlk
			if strings.TrimSpace(code) == "" {
				continue
			}
			if m := normalize.ImportStmtRegex.FindStringSubmatch(ln); len(m) == 4 {
				if normalize.NormalizeLogicalPath(m[2], stripPG) == winner.LogicalPath {
					hasWinner = true
					break
				}
			}
		}

		edited := false
		inBlk = false
		for i, ln := range lines {
			code, nextBlk := normalize.StripLineCommentsAndTrackBlock(ln, inBlk)
			inBlk = nextBlk
			if strings.TrimSpace(code) == "" {
				continue
			}
			m := normalize.ImportStmtRegex.FindStringSubmatch(ln)
			if len(m) != 4 {
				continue
			}
			normImp := normalize.NormalizeLogicalPath(m[2], stripPG)
			if normImp != loser.LogicalPath {
				continue
			}
			if hasWinner {
				lines[i] = fmt.Sprintf("// %s // auto-dedup symbol_collision_alias -> %s", ln, winner.LogicalPath)
			} else {
				lines[i] = fmt.Sprintf(`%s"%s"%s`, m[1], winner.LogicalPath, m[3])
				hasWinner = true
			}
			edited = true
			if report != nil {
				report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
					FilePath:  consumer.LogicalPath,
					RepoName:  consumer.RepoName,
					FixKind:   "symbol_collision_alias",
					OldImport: loser.LogicalPath,
					NewImport: winner.LogicalPath,
					RepoID:    consumer.GitRepoID,
					BundleID:  consumer.BundleID,
				})
			}
			consumer.Diagnostics = append(consumer.Diagnostics, normalize.NormalizeDiagnostic{
				RepoFilePath: consumer.RepoFilePath,
				RuleID:       "AUTO_FIX_IMPORT_REWRITE",
				Severity:     "INFO",
				Line:         i + 1,
				Message:      fmt.Sprintf("Stage6.5 symbol_collision_alias: %s -> %s", loser.LogicalPath, winner.LogicalPath),
			})
		}
		if edited {
			consumer.Content = strings.Join(lines, "\n")
			refreshPoolStateAfterEdit(consumer)
			consumer.Imports = normalizeImportList(consumer.Imports, stripPG)
		}
	}
}

func reconcileTwinQuarantineConsistency(states []*PoolFileState, report *PoolReconcileReport) {
	if len(states) == 0 {
		return
	}
	activeNormalByLP := make(map[string]*PoolFileState, len(states))
	for _, st := range states {
		if st == nil || st.PipelineStatus != models.ProtoPipelineNormalized || st.IsExternalCopy || st.AliasOf != "" || st.LogicalPath == "" {
			continue
		}
		if _, exists := activeNormalByLP[st.LogicalPath]; !exists {
			activeNormalByLP[st.LogicalPath] = st
		}
	}
	if len(activeNormalByLP) == 0 {
		return
	}
	for _, st := range states {
		if st == nil || st.PipelineStatus != models.ProtoPipelineQuarantined || st.QuarantineStage != models.ProtoQuarantineStageReconcileR8 {
			continue
		}
		win := activeNormalByLP[st.LogicalPath]
		if win == nil || win == st {
			continue
		}
		st.IsExternalCopy = true
		if strings.HasPrefix(st.StatusReason, "superseded-by-active-copy") || strings.HasPrefix(st.StatusReason, "shadow-symbol-collision") {
			continue
		}
		newReason := fmt.Sprintf("superseded-by-active-copy (active_repo: %s, prev_reason: %s)", win.RepoName, st.StatusReason)
		st.StatusReason = newReason
		if report != nil {
			for i := range report.Quarantined {
				q := &report.Quarantined[i]
				if (st.ProtoFileID > 0 && q.ProtoFileID == st.ProtoFileID) ||
					(q.LogicalPath == st.LogicalPath && q.RepoName == st.RepoName && q.RepoFilePath == st.RepoFilePath) {
					q.Reason = newReason
					q.IsRootCause = false
				}
			}
		}
	}
}

// reconcileGlobalSymbolCollisions 在进入 protocompile 编译前执行顶层符号碰撞预仲裁：
// 1) 拦截跨路径无 package 的同源影子副本（含历史复活重新入池引发的双向碰撞）；
// 2) 优先保留高权威度（MANUAL / BASE_LIB / 正式业务仓）及高入度文件，将低权威影子副本直接隔离；
// 3) 若开启分闭包编译，互不共处同一有向服务闭包的非影子文件可安全共存；发生仲裁且 winner 覆盖 loser 符号时自动重写消费者 import。
func reconcileGlobalSymbolCollisions(
	states []*PoolFileState,
	report *PoolReconcileReport,
	closureOnly bool,
	stripPG bool,
	perClosureCompile bool,
) {
	if len(states) == 0 {
		return
	}

	inDegree := make(map[string]int, len(states))
	eligible := make([]*PoolFileState, 0, len(states))
	for _, st := range states {
		if st == nil || st.PipelineStatus == models.ProtoPipelineQuarantined || st.IsExternalCopy || st.AliasOf != "" || st.LogicalPath == "" {
			continue
		}
		eligible = append(eligible, st)
		for _, imp := range st.Imports {
			if imp == "" || normalize.IsWellKnownProtoImport(imp) {
				continue
			}
			inDegree[normalize.NormalizeLogicalPath(imp, stripPG)]++
		}
	}
	if len(eligible) < 2 {
		return
	}
	sortPoolStates(eligible)

	// 构建有向闭包归属集合，供分闭包编译模式判定两文件是否共处同一编译闭包
	var sameDirectedClosure func(lpA, lpB string) bool
	if perClosureCompile {
		eligByLP := make(map[string]*PoolFileState, len(eligible))
		for _, st := range eligible {
			eligByLP[st.LogicalPath] = st
		}
		closures := computeDirectedClosures(eligByLP, stripPG)
		lpClosures := make(map[string][]int, len(eligible))
		for cid, comp := range closures {
			for _, lp := range comp {
				lpClosures[lp] = append(lpClosures[lp], cid)
			}
		}
		sameDirectedClosure = func(lpA, lpB string) bool {
			ca, cb := lpClosures[lpA], lpClosures[lpB]
			i, j := 0, 0
			for i < len(ca) && j < len(cb) {
				if ca[i] == cb[j] {
					return true
				}
				if ca[i] < cb[j] {
					i++
				} else {
					j++
				}
			}
			return false
		}
	}

	idxOf := make(map[*PoolFileState]int, len(eligible))
	symToIdx := make(map[string][]int)
	for i, st := range eligible {
		idxOf[st] = i
		seenSym := make(map[string]struct{}, len(st.Symbols))
		for _, s := range st.Symbols {
			fn := strings.TrimPrefix(strings.TrimSpace(s.FullName), ".")
			if fn == "" {
				continue
			}
			if _, ok := seenSym[fn]; ok {
				continue
			}
			seenSym[fn] = struct{}{}
			symToIdx[fn] = append(symToIdx[fn], i)
		}
	}

	type pairKey struct {
		i int
		j int
	}
	pairCounts := make(map[pairKey]int)
	pairSampleSym := make(map[pairKey]string)
	symKeys := make([]string, 0, len(symToIdx))
	for k, idxs := range symToIdx {
		if len(idxs) >= 2 {
			symKeys = append(symKeys, k)
		}
	}
	sort.Strings(symKeys)

	for _, sym := range symKeys {
		idxs := symToIdx[sym]
		for p := 0; p < len(idxs); p++ {
			for q := p + 1; q < len(idxs); q++ {
				a, b := eligible[idxs[p]], eligible[idxs[q]]
				if a.LogicalPath == b.LogicalPath {
					continue
				}
				pk := pairKey{i: idxs[p], j: idxs[q]}
				pairCounts[pk]++
				if pairSampleSym[pk] == "" {
					pairSampleSym[pk] = sym
				}
			}
		}
	}
	if len(pairCounts) == 0 {
		return
	}

	pairs := make([]pairKey, 0, len(pairCounts))
	for pk := range pairCounts {
		pairs = append(pairs, pk)
	}
	sort.Slice(pairs, func(m, n int) bool {
		if pairs[m].i != pairs[n].i {
			return pairs[m].i < pairs[n].i
		}
		return pairs[m].j < pairs[n].j
	})

	byLP := make(map[string][]*PoolFileState, len(eligible))
	for _, st := range eligible {
		byLP[st.LogicalPath] = append(byLP[st.LogicalPath], st)
	}

	eliminated := make(map[int]bool)
	for _, pk := range pairs {
		if eliminated[pk.i] || eliminated[pk.j] {
			continue
		}
		a, b := eligible[pk.i], eligible[pk.j]
		aManual := a.ManualOwnerBundleID > 0 && a.BundleID == a.ManualOwnerBundleID
		bManual := b.ManualOwnerBundleID > 0 && b.BundleID == b.ManualOwnerBundleID
		if aManual && bManual {
			continue
		}
		shadowDiff := isShadowOrTestState(a) != isShadowOrTestState(b)
		inSameCompileScope := !closureOnly || (a.InServiceClosure && b.InServiceClosure)
		if !inSameCompileScope && !shadowDiff {
			continue
		}
		if closureOnly && !a.InServiceClosure && !b.InServiceClosure && !a.WasR8Quarantined && !b.WasR8Quarantined {
			continue
		}
		if perClosureCompile && !isShadowOrTestState(a) && !isShadowOrTestState(b) && !a.WasR8Quarantined && !b.WasR8Quarantined && sameDirectedClosure != nil && !sameDirectedClosure(a.LogicalPath, b.LogicalPath) {
			continue
		}

		ta, tb := fileAuthorityTier(a), fileAuthorityTier(b)
		bothNoPkg := strings.TrimSpace(a.PackageName) == "" && strings.TrimSpace(b.PackageName) == ""
		minSyms := len(a.Symbols)
		if len(b.Symbols) < minSyms {
			minSyms = len(b.Symbols)
		}
		highConfidence := (ta != tb && (isShadowOrTestState(a) || isShadowOrTestState(b))) ||
			a.WasR8Quarantined || b.WasR8Quarantined ||
			(bothNoPkg && (path.Base(a.LogicalPath) == path.Base(b.LogicalPath) || (minSyms > 0 && pairCounts[pk]*2 >= minSyms)))
		if !highConfidence {
			continue
		}

		winner, loser := a, b
		loserIdx := pk.j
		if !compareSymbolCollisionWinner(a, b, inDegree) {
			winner, loser = b, a
			loserIdx = pk.i
		}
		eliminated[loserIdx] = true
		loserWasInClosure := loser.InServiceClosure

		loser.PipelineStatus = models.ProtoPipelineQuarantined
		loser.QuarantineStage = models.ProtoQuarantineStageReconcileR8
		loser.InServiceClosure = false
		loser.IsExternalCopy = true
		loser.StatusReason = fmt.Sprintf("shadow-symbol-collision (winner: %s, symbol: %s)", winner.LogicalPath, pairSampleSym[pk])
		if report != nil {
			report.Quarantined = append(report.Quarantined, PoolQuarantinedEntry{
				ProtoFileID:  loser.ProtoFileID,
				LogicalPath:  loser.LogicalPath,
				RepoName:     loser.RepoName,
				RepoFilePath: loser.RepoFilePath,
				Reason:       loser.StatusReason,
				ErrorCount:   1,
				IsRootCause:  true,
			})
		}

		if loserWasInClosure && !winner.InServiceClosure && !isShadowOrTestState(winner) {
			q := []*PoolFileState{winner}
			seen := map[*PoolFileState]bool{winner: true}
			for len(q) > 0 {
				cur := q[0]
				q = q[1:]
				cur.InServiceClosure = true
				for _, imp := range cur.Imports {
					if imp == "" || normalize.IsWellKnownProtoImport(imp) {
						continue
					}
					for _, dep := range byLP[normalize.NormalizeLogicalPath(imp, stripPG)] {
						if dep != nil && dep.PipelineStatus != models.ProtoPipelineQuarantined && !dep.IsExternalCopy && !seen[dep] {
							seen[dep] = true
							q = append(q, dep)
						}
					}
				}
			}
		}

		if isSymbolSuperset(winner, loser) {
			rewriteConsumersFromLoserToWinner(states, winner, loser, report, stripPG)
		}
	}
}
