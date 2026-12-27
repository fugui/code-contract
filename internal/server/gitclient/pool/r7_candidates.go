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

func sortedActiveLogicalPaths(m map[string]*PoolFileState) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func groupHasManualOwner(grp []*PoolFileState) bool {
	for _, st := range grp {
		if st != nil && st.ManualOwnerBundleID > 0 && st.BundleID == st.ManualOwnerBundleID {
			return true
		}
	}
	return false
}

func variantCandidateKey(st *PoolFileState) string {
	return fmt.Sprintf("%d:%s", st.GitRepoID, st.RepoFilePath)
}

func collectMissingImportsForState(st *PoolFileState, fileErrs []poolCompileError, activeByLP map[string]*PoolFileState) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(imp string) {
		imp = strings.TrimSpace(imp)
		if imp == "" || normalize.IsWellKnownProtoImport(imp) {
			return
		}
		if _, ok := activeByLP[imp]; ok {
			return
		}
		if _, exists := seen[imp]; !exists {
			seen[imp] = struct{}{}
			out = append(out, imp)
		}
	}
	for _, imp := range st.Imports {
		add(imp)
	}
	for _, e := range fileErrs {
		for _, re := range reMissingImportPatterns {
			if m := re.FindStringSubmatch(e.Msg); len(m) >= 2 {
				add(m[1])
			}
		}
	}
	sort.Strings(out)
	return out
}

func extractMissingSymbols(fileErrs []poolCompileError) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(sym string) {
		sym = strings.TrimPrefix(strings.TrimSpace(sym), ".")
		if sym == "" || strings.HasSuffix(sym, ".proto") {
			return
		}
		if _, exists := seen[sym]; !exists {
			seen[sym] = struct{}{}
			out = append(out, sym)
		}
	}
	for _, e := range fileErrs {
		for _, re := range reUnknownTypePatterns {
			if m := re.FindStringSubmatch(e.Msg); len(m) >= 2 {
				add(m[1])
			}
		}
	}
	sort.Strings(out)
	return out
}

// isUnqualifiedSymbolPackageVisible 判断未限定短名符号在 callerPkg 下是否按 Protobuf 包作用域可见（无包、同包或祖先包）。
func isUnqualifiedSymbolPackageVisible(callerPkg, candPkg string) bool {
	callerPkg = strings.TrimPrefix(strings.TrimSpace(callerPkg), ".")
	candPkg = strings.TrimPrefix(strings.TrimSpace(candPkg), ".")
	if candPkg == "" || candPkg == callerPkg {
		return true
	}
	return callerPkg != "" && strings.HasPrefix(callerPkg, candPkg+".")
}

func stateDefinesSymbol(st *PoolFileState, symName string, callerPkg string) bool {
	if st == nil {
		return false
	}
	target := strings.TrimPrefix(strings.TrimSpace(symName), ".")
	if target == "" {
		return false
	}
	qualifiedCaller := ""
	if callerPkg != "" && !strings.Contains(target, ".") {
		qualifiedCaller = callerPkg + "." + target
	}
	candPkg := strings.TrimPrefix(strings.TrimSpace(st.PackageName), ".")
	for _, s := range st.Symbols {
		fn := strings.TrimPrefix(s.FullName, ".")
		if fn == target || (qualifiedCaller != "" && fn == qualifiedCaller) {
			return true
		}
		if !strings.Contains(target, ".") {
			if strings.HasSuffix(fn, "."+target) && st.PackageName == callerPkg {
				return true
			}
			if candPkg != "" && isUnqualifiedSymbolPackageVisible(callerPkg, candPkg) && fn == candPkg+"."+target {
				return true
			}
		}
		if strings.Contains(target, ".") && strings.HasSuffix(fn, "."+target) {
			return true
		}
	}
	return false
}

func stateAlreadyImports(st *PoolFileState, targetLP string) bool {
	for _, imp := range st.Imports {
		if imp == targetLP {
			return true
		}
	}
	return false
}

func pickBestActiveOrSubsystemCandidate(caller *PoolFileState, cands []*PoolFileState, activeByLP map[string]*PoolFileState) *PoolFileState {
	sorted := append([]*PoolFileState(nil), cands...)
	sort.Slice(sorted, func(i, j int) bool {
		ti, tj := fileAuthorityTier(sorted[i]), fileAuthorityTier(sorted[j])
		if ti != tj {
			return ti < tj
		}
		si := strings.EqualFold(sorted[i].SubsystemSlug, caller.SubsystemSlug)
		sj := strings.EqualFold(sorted[j].SubsystemSlug, caller.SubsystemSlug)
		if si != sj {
			return si
		}
		_, ai := activeByLP[sorted[i].LogicalPath]
		_, aj := activeByLP[sorted[j].LogicalPath]
		if ai != aj {
			return ai
		}
		if len(sorted[i].LogicalPath) != len(sorted[j].LogicalPath) {
			return len(sorted[i].LogicalPath) < len(sorted[j].LogicalPath)
		}
		return sorted[i].LogicalPath < sorted[j].LogicalPath
	})
	return sorted[0]
}

func resolveMissingSymbolTarget(
	caller *PoolFileState,
	missSym string,
	activeByLP map[string]*PoolFileState,
	poolByLP map[string][]*PoolFileState,
	symToStates map[string][]*PoolFileState,
	baseIndex *SharedBaseMemoryIndex,
	alreadyHarvested map[string]bool,
) (*PoolFileState, []SharedBaseSourceCandidate) {
	callerDir := path.Dir(caller.LogicalPath)
	if callerDir == "." {
		callerDir = ""
	}

	// 1. 同目录兄弟文件优先（无论是否同 pkg，均先核对同目录是否存在精确/短名符号）
	var dirSiblings []*PoolFileState
	for _, grp := range poolByLP {
		for _, cand := range grp {
			if cand == caller || cand.IsExternalCopy || cand.PipelineStatus == models.ProtoPipelineQuarantined || !isAllowedAutoFixTarget(caller, cand) {
				continue
			}
			cDir := path.Dir(cand.LogicalPath)
			if cDir == "." {
				cDir = ""
			}
			if cDir == callerDir && stateDefinesSymbol(cand, missSym, caller.PackageName) {
				dirSiblings = append(dirSiblings, cand)
			}
		}
	}
	if len(dirSiblings) == 1 {
		return dirSiblings[0], nil
	}
	if len(dirSiblings) > 1 {
		return pickBestActiveOrSubsystemCandidate(caller, dirSiblings, activeByLP), nil
	}

	// 2. 全池符号倒排索引匹配（完整名或逐级祖先包限定名优先于裸短名，并校验包作用域可见性）
	lookupKeys := []string{missSym}
	if caller.PackageName != "" && !strings.Contains(missSym, ".") {
		parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(caller.PackageName), "."), ".")
		var pkgKeys []string
		for i := len(parts); i >= 1; i-- {
			if prefix := strings.Join(parts[:i], "."); prefix != "" {
				pkgKeys = append(pkgKeys, prefix+"."+missSym)
			}
		}
		lookupKeys = append(pkgKeys, lookupKeys...)
	}
	for _, key := range lookupKeys {
		cands := symToStates[key]
		var valid []*PoolFileState
		for _, c := range cands {
			if c != caller && !c.IsExternalCopy && c.PipelineStatus != models.ProtoPipelineQuarantined &&
				isAllowedAutoFixTarget(caller, c) && stateDefinesSymbol(c, missSym, caller.PackageName) {
				valid = append(valid, c)
			}
		}
		if len(valid) == 1 {
			return valid[0], nil
		}
		if len(valid) > 1 {
			// 若多个候选全部同属一个 LogicalPath（只取 active 或首项），否则选最匹配者
			return pickBestActiveOrSubsystemCandidate(caller, valid, activeByLP), nil
		}
	}

	// 3. R4 通道 B：按符号名在共享基座索引中唯一收割
	if baseIndex != nil {
		for _, key := range lookupKeys {
			primary, harvested := baseIndex.HarvestOnDemandBySymbol(key, alreadyHarvested)
			if primary != nil && len(harvested) > 0 {
				return nil, harvested
			}
		}
	}
	return nil, nil
}

// hasDirectImportSymbolCollision 检测引入 candidate 是否与 caller 自身或其他直接依赖存在顶层非包符号重定义碰撞。
func hasDirectImportSymbolCollision(
	caller *PoolFileState,
	replacingImp string,
	candidate *PoolFileState,
	activeByLP map[string]*PoolFileState,
	poolByLP map[string][]*PoolFileState,
) bool {
	return hasDirectImportSymbolCollisionScoped(caller, replacingImp, candidate, activeByLP, poolByLP, false, true)
}

// hasDirectImportSymbolCollisionScoped 在全池或 caller 所属有向闭包内检测引入 candidate 的顶层符号重定义碰撞。
// 当 candidate 无 package 声明（全局作用域）且 perClosureCompile=true 时，仅检查与 caller 共处同一编译闭包的文件，
// 避免互不相关的服务闭包相互误拦截（如 intpg/MMSServiceMsg.proto vs intpg/MMSMsgA.proto）。
func hasDirectImportSymbolCollisionScoped(
	caller *PoolFileState,
	replacingImp string,
	candidate *PoolFileState,
	activeByLP map[string]*PoolFileState,
	poolByLP map[string][]*PoolFileState,
	perClosureCompile bool,
	stripPG bool,
) bool {
	if candidate == nil || len(candidate.Symbols) == 0 {
		return false
	}
	existingSyms := make(map[string]struct{})
	for _, s := range caller.Symbols {
		if s.FullName != "" {
			existingSyms[s.FullName] = struct{}{}
		}
	}
	for _, imp := range caller.Imports {
		if imp == "" || imp == replacingImp || imp == candidate.LogicalPath {
			continue
		}
		dep := activeByLP[imp]
		if dep == nil {
			if cands := poolByLP[imp]; len(cands) > 0 {
				dep = cands[0]
			}
		}
		if dep == nil {
			continue
		}
		for _, s := range dep.Symbols {
			if s.FullName != "" {
				existingSyms[s.FullName] = struct{}{}
			}
		}
	}
	if strings.TrimSpace(candidate.PackageName) == "" {
		if !perClosureCompile {
			for lp, other := range activeByLP {
				if other == nil || lp == candidate.LogicalPath || lp == replacingImp {
					continue
				}
				for _, s := range other.Symbols {
					if s.FullName != "" {
						existingSyms[s.FullName] = struct{}{}
					}
				}
			}
		} else {
			// 仅收集与 caller 共处同一有向闭包的 active 节点：caller 的祖先 + 祖先/candidate 的传递依赖
			revAdj := make(map[string][]string)
			for lp, st := range activeByLP {
				if st == nil {
					continue
				}
				for _, imp := range st.Imports {
					if imp == "" || normalize.IsWellKnownProtoImport(imp) {
						continue
					}
					if st == caller && imp == replacingImp {
						continue
					}
					norm := normalize.NormalizeLogicalPath(imp, stripPG)
					if norm != "" && norm != lp && activeByLP[norm] != nil {
						revAdj[norm] = append(revAdj[norm], lp)
					}
				}
			}
			ancestors := map[string]bool{caller.LogicalPath: true}
			aq := []string{caller.LogicalPath}
			for len(aq) > 0 {
				cur := aq[0]
				aq = aq[1:]
				for _, parent := range revAdj[cur] {
					if !ancestors[parent] {
						ancestors[parent] = true
						aq = append(aq, parent)
					}
				}
			}
			scope := make(map[string]bool)
			var fq []*PoolFileState
			for lp := range ancestors {
				scope[lp] = true
				if st := activeByLP[lp]; st != nil {
					fq = append(fq, st)
				}
			}
			fq = append(fq, candidate)
			for len(fq) > 0 {
				cur := fq[0]
				fq = fq[1:]
				for _, imp := range cur.Imports {
					if imp == "" || normalize.IsWellKnownProtoImport(imp) {
						continue
					}
					if cur == caller && imp == replacingImp {
						continue
					}
					norm := normalize.NormalizeLogicalPath(imp, stripPG)
					if norm == "" || norm == candidate.LogicalPath || scope[norm] {
						continue
					}
					if dep := activeByLP[norm]; dep != nil {
						scope[norm] = true
						fq = append(fq, dep)
					}
				}
			}
			for lp := range scope {
				if lp == candidate.LogicalPath || lp == replacingImp {
					continue
				}
				if other := activeByLP[lp]; other != nil {
					for _, s := range other.Symbols {
						if s.FullName != "" {
							existingSyms[s.FullName] = struct{}{}
						}
					}
				}
			}
		}
	}
	for _, s := range candidate.Symbols {
		if s.FullName == "" {
			continue
		}
		if _, collision := existingSyms[s.FullName]; collision {
			return true
		}
	}
	return false
}

func findBadImportToSwap(
	st *PoolFileState,
	missSym string,
	altTarget *PoolFileState,
	activeByLP map[string]*PoolFileState,
	poolByLP map[string][]*PoolFileState,
) string {
	altBase := path.Base(altTarget.LogicalPath)
	// 第一优先级：同 basename 或同包，但当前并不包含 missSym 的已导入路径
	for _, imp := range st.Imports {
		if imp == "" || normalize.IsWellKnownProtoImport(imp) {
			continue
		}
		cur := activeByLP[imp]
		if cur == nil {
			if grp := poolByLP[imp]; len(grp) > 0 {
				cur = grp[0]
			}
		}
		if cur == nil {
			// 未解析路径也可直接替换
			if path.Base(imp) == altBase {
				return imp
			}
			continue
		}
		if stateDefinesSymbol(cur, missSym, st.PackageName) {
			continue
		}
		if path.Base(imp) == altBase || (altTarget.PackageName != "" && cur.PackageName == altTarget.PackageName) {
			return imp
		}
		if cur.PipelineStatus == models.ProtoPipelineQuarantined {
			return imp
		}
	}
	return ""
}

func replaceImportPathInSource(content, oldImp, newImp string) (string, bool) {
	lines := strings.Split(content, "\n")
	alreadyHasNew := false
	for _, ln := range lines {
		if m := reImportPathLine.FindStringSubmatch(ln); len(m) >= 2 && m[1] == newImp {
			alreadyHasNew = true
			break
		}
	}
	changed := false
	for i, ln := range lines {
		if m := reImportPathLine.FindStringSubmatch(ln); len(m) >= 2 && m[1] == oldImp {
			if alreadyHasNew {
				lines[i] = "// " + ln + " // dedup"
			} else {
				lines[i] = strings.Replace(ln, `"`+oldImp+`"`, `"`+newImp+`"`, 1)
				alreadyHasNew = true
			}
			changed = true
		}
	}
	if !changed {
		return content, false
	}
	return strings.Join(lines, "\n"), true
}

func insertImportAndShiftLineMap(content string, oldLM map[int]int, newImp string) (string, map[int]int, bool) {
	lines := strings.Split(content, "\n")
	insertIdx := 0
	for i, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "syntax") ||
			strings.HasPrefix(trimmed, "edition") ||
			strings.HasPrefix(trimmed, "package ") ||
			strings.HasPrefix(trimmed, "import ") {
			insertIdx = i + 1
		}
	}

	stmt := fmt.Sprintf(`import "%s";`, newImp)
	for _, ln := range lines {
		if m := reImportPathLine.FindStringSubmatch(ln); len(m) >= 2 && m[1] == newImp {
			return content, oldLM, false
		}
	}

	newLines := make([]string, 0, len(lines)+1)
	newLines = append(newLines, lines[:insertIdx]...)
	newLines = append(newLines, stmt)
	newLines = append(newLines, lines[insertIdx:]...)

	// 重算行号映射：newLineNo (1-based) -> origLineNo (1-based, 插入行置 0)
	newLM := make(map[int]int, len(newLines))
	insertedLine1Based := insertIdx + 1
	for new1 := 1; new1 <= len(newLines); new1++ {
		if new1 < insertedLine1Based {
			if len(oldLM) > 0 {
				if orig, ok := oldLM[new1]; ok {
					newLM[new1] = orig
				}
			} else {
				newLM[new1] = new1
			}
		} else if new1 == insertedLine1Based {
			newLM[new1] = 0
		} else {
			prev1 := new1 - 1
			if len(oldLM) > 0 {
				if orig, ok := oldLM[prev1]; ok {
					newLM[new1] = orig
				}
			} else {
				newLM[new1] = prev1
			}
		}
	}

	return strings.Join(newLines, "\n"), newLM, true
}

func refreshPoolStateAfterEdit(st *PoolFileState) {
	if st == nil {
		return
	}
	st.AutoFixCount++
	sum := sha256.Sum256([]byte(st.Content))
	st.ContentSHA256 = hex.EncodeToString(sum[:])
	gate := normalize.ParseProtoSyntaxOnly(st.LogicalPath, []byte(st.Content))
	if gate.Passed {
		st.PackageName = gate.PackageName
		st.Imports = gate.Imports
		st.Symbols = gate.Symbols
	} else {
		// 即使局部仍有其他缺失引用或暂解析失败，也更新 Imports 文本列表确保一致性
		var imps []string
		for _, ln := range strings.Split(st.Content, "\n") {
			if m := reImportPathLine.FindStringSubmatch(ln); len(m) >= 2 {
				imps = append(imps, m[1])
			}
		}
		if len(imps) > 0 {
			st.Imports = imps
		}
	}
}
