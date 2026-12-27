package pool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"sort"
	"strings"

	"code-contract/internal/server/gitclient/normalize"
	"code-contract/models"
)

// ReconcilePoolInMemory 执行 ADR-28 Stage C+ 全池协调：
// R2 统一坐标系投票 & 裸文件名展开 -> 全池剥离碰撞检测 -> R1/R3/R4 协同迭代闭包与消歧 -> (可选 M42) R7/R8。
func ReconcilePoolInMemory(ctx context.Context, inputs []PoolFileInput, opts PoolReconcileOptions) (*PoolReconcileOutput, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	stripPG := opts.StripPGSegment
	if opts.GovernanceConfig != nil {
		stripPG = opts.GovernanceConfig.Global.EffectiveStripPGSegment()
	}

	// 1. 确定性排序输入并构建状态集
	sortedInputs := append([]PoolFileInput(nil), inputs...)
	sort.Slice(sortedInputs, func(i, j int) bool {
		if sortedInputs[i].GitRepoID != sortedInputs[j].GitRepoID {
			return sortedInputs[i].GitRepoID < sortedInputs[j].GitRepoID
		}
		if sortedInputs[i].RepoName != sortedInputs[j].RepoName {
			return sortedInputs[i].RepoName < sortedInputs[j].RepoName
		}
		if sortedInputs[i].RepoFilePath != sortedInputs[j].RepoFilePath {
			return sortedInputs[i].RepoFilePath < sortedInputs[j].RepoFilePath
		}
		return sortedInputs[i].ProtoFileID < sortedInputs[j].ProtoFileID
	})

	states := make([]*PoolFileState, 0, len(sortedInputs))
	repoFileCounts := make(map[uint64]int)
	for _, in := range sortedInputs {
		if in.PipelineStatus == "" {
			in.PipelineStatus = models.ProtoPipelineNormalized
		}
		if in.ContentSHA256 == "" && in.Content != "" {
			sum := sha256.Sum256([]byte(in.Content))
			in.ContentSHA256 = hex.EncodeToString(sum[:])
		}
		// 统一坐标系归一化文件内非 WKT 非裸 import
		normImps := make([]string, 0, len(in.Imports))
		for _, imp := range in.Imports {
			trimmed := strings.TrimSpace(imp)
			if trimmed == "" {
				continue
			}
			if !strings.Contains(trimmed, "/") || normalize.IsWellKnownProtoImport(trimmed) {
				normImps = append(normImps, trimmed)
			} else {
				normImps = append(normImps, normalize.NormalizeLogicalPath(trimmed, stripPG))
			}
		}
		in.Imports = normImps

		rawDir := path.Dir(strings.TrimLeft(strings.ReplaceAll(in.RepoFilePath, "\\", "/"), "/"))
		physKey := fmt.Sprintf("%d::%s", in.GitRepoID, rawDir)
		if in.OriginalFilePath == "" {
			in.OriginalFilePath = in.LogicalPath
		}
		st := &PoolFileState{
			PoolFileInput: in,
			PhysDirKey:    physKey,
		}
		states = append(states, st)
		repoFileCounts[in.GitRepoID]++
	}

	// 2. R2 全池投票逻辑路径推导（在统一去 /pg 坐标系运算）
	byBasename := make(map[string][]*PoolFileState)
	for _, st := range states {
		if st.PipelineStatus == models.ProtoPipelineQuarantined {
			continue
		}
		base := path.Base(st.RepoFilePath)
		byBasename[base] = append(byBasename[base], st)
	}

	// dirVotes[physDirKey][candidatePrefix] = count
	dirVotes := make(map[string]map[string]int)
	for _, st := range states {
		if st.PipelineStatus == models.ProtoPipelineQuarantined {
			continue
		}
		for _, imp := range st.Imports {
			if normalize.IsWellKnownProtoImport(imp) || !strings.Contains(imp, "/") {
				continue
			}
			normImp := normalize.NormalizeLogicalPath(imp, stripPG)
			base := path.Base(normImp)
			cands := byBasename[base]
			// 仅当 basename 在全池仅命中唯一物理目录时投票
			physSet := make(map[string]struct{})
			var targetDirKey string
			for _, c := range cands {
				physSet[c.PhysDirKey] = struct{}{}
				targetDirKey = c.PhysDirKey
			}
			if len(physSet) == 1 && targetDirKey != "" {
				impDir := path.Dir(normImp)
				if impDir == "." {
					impDir = ""
				}
				if dirVotes[targetDirKey] == nil {
					dirVotes[targetDirKey] = make(map[string]int)
				}
				dirVotes[targetDirKey][impDir]++
			}
		}
	}

	// 计算每个物理目录的权威逻辑前缀：
	// 显式 strip_prefixes/path_rewrites > 最高票 (平票字典序首项) > 归一化启发式 <subsys_lower>/<comp_lower>
	physDirLogicalPrefix := make(map[string]string)
	physDirVoteTotal := make(map[string]int)
	for _, st := range states {
		if _, done := physDirLogicalPrefix[st.PhysDirKey]; done {
			continue
		}
		if st.HasExplicitMapping && st.CleanRelPath != "" {
			d := path.Dir(normalize.NormalizeLogicalPath(st.CleanRelPath, stripPG))
			if d == "." {
				d = ""
			}
			physDirLogicalPrefix[st.PhysDirKey] = d
			continue
		}
		votes := dirVotes[st.PhysDirKey]
		if len(votes) > 0 {
			bestPfx := ""
			bestCnt := -1
			pfxKeys := make([]string, 0, len(votes))
			total := 0
			for p, cnt := range votes {
				pfxKeys = append(pfxKeys, p)
				total += cnt
			}
			sort.Strings(pfxKeys) // 平票时按字典序确定性取首项
			for _, p := range pfxKeys {
				cnt := votes[p]
				if cnt > bestCnt {
					bestCnt = cnt
					bestPfx = p
				}
			}
			physDirLogicalPrefix[st.PhysDirKey] = bestPfx
			physDirVoteTotal[st.PhysDirKey] = total
			continue
		}
		// 启发式兜底：<subsys_lower>/<comp_lower>（或已含子系统前缀的归一化目录）
		physDirLogicalPrefix[st.PhysDirKey] = deriveNormalizedHeuristicDir(st.SubsystemSlug, st.RepoFilePath, st.LogicalPath, stripPG)
	}

	// 应用推导后的 LogicalPath 到全池文件（跳过不可复活的已隔离文件，避免污染其既有路径）
	canReevaluateR8 := poolR7R8Hook != nil && (opts.EnableR7AutoFix || opts.EnableR8Quarantine)
	for _, st := range states {
		if st.PipelineStatus == models.ProtoPipelineQuarantined && (!canReevaluateR8 || !isRevivableR8Quarantine(st)) {
			if st.LogicalPath == "" {
				st.LogicalPath = fallbackNonEmptyPath(st.OriginalFilePath, st.CleanRelPath, normalize.NormalizeLogicalPath(st.RepoFilePath, stripPG), st.RepoFilePath)
			}
			continue
		}
		if st.IsHarvestedBase && st.LogicalPath != "" {
			st.LogicalPath = normalize.NormalizeLogicalPath(st.LogicalPath, stripPG)
			continue
		}
		pfx := physDirLogicalPrefix[st.PhysDirKey]
		base := path.Base(st.RepoFilePath)
		if pfx == "" || pfx == "." {
			st.LogicalPath = normalize.NormalizeLogicalPath(base, stripPG)
		} else {
			st.LogicalPath = normalize.NormalizeLogicalPath(path.Join(pfx, base), stripPG)
		}
		if opts.ManualOwners != nil {
			st.ManualOwnerBundleID = opts.ManualOwners[st.LogicalPath]
		}
	}

	// 2.5 R8 历史隔离文件不动点依赖预筛复活（严禁复活 Stage A/B 静态隔离文件）
	if canReevaluateR8 {
		var revivableR8 []*PoolFileState
		eligible := make(map[*PoolFileState]bool, len(states))
		for _, st := range states {
			if st.PipelineStatus != models.ProtoPipelineQuarantined {
				eligible[st] = true
			} else if isRevivableR8Quarantine(st) {
				revivableR8 = append(revivableR8, st)
				eligible[st] = true
			}
		}
		if len(revivableR8) > 0 {
			effectiveImpsByState := make(map[*PoolFileState][]string, len(revivableR8))
			for _, st := range revivableR8 {
				logicalDir := path.Dir(st.LogicalPath)
				if logicalDir == "." {
					logicalDir = ""
				}
				eff := make([]string, 0, len(st.Imports))
				for _, imp := range st.Imports {
					trimmed := strings.TrimSpace(imp)
					if trimmed == "" || normalize.IsWellKnownProtoImport(trimmed) {
						continue
					}
					if _, isBareWKT := normalize.ResolveWellKnownBareProtoImport(trimmed); isBareWKT {
						continue
					}
					var norm string
					if !strings.Contains(trimmed, "/") && logicalDir != "" {
						norm = path.Join(logicalDir, trimmed)
					} else {
						norm = normalize.NormalizeLogicalPath(trimmed, stripPG)
					}
					if norm != "" && norm != st.LogicalPath {
						eff = append(eff, norm)
					}
				}
				effectiveImpsByState[st] = eff
			}

			step25MissingByState := make(map[*PoolFileState]string)
			passiveCheckCache := make(map[string]bool)
			for {
				availByLP := make(map[string][]*PoolFileState, len(eligible))
				availByBase := make(map[string][]*PoolFileState, len(eligible))
				for _, st := range states {
					if !eligible[st] || st.LogicalPath == "" {
						continue
					}
					availByLP[st.LogicalPath] = append(availByLP[st.LogicalPath], st)
					availByBase[path.Base(st.LogicalPath)] = append(availByBase[path.Base(st.LogicalPath)], st)
				}

				changed := false
				for _, st := range revivableR8 {
					if !eligible[st] {
						continue
					}
					missingImp := ""
					for _, imp := range effectiveImpsByState[st] {
						if hasOtherEligibleCand(availByLP[imp], st) || hasOtherEligibleCand(availByBase[path.Base(imp)], st) {
							continue
						}
						if opts.BaseIndex != nil && baseIndexHasImport(opts.BaseIndex, imp) {
							continue
						}
						if opts.EnableR7AutoFix {
							if _, isGhostWKT := normalize.ResolveWellKnownBareProtoImport(path.Base(imp)); isGhostWKT {
								continue
							}
						}
						if opts.PassiveHarvester != nil {
							ok, cached := passiveCheckCache[imp]
							if !cached {
								ok = len(opts.PassiveHarvester.HarvestOnDemandByImport(ctx, imp, nil)) > 0
								passiveCheckCache[imp] = ok
							}
							if ok {
								continue
							}
						}
						missingImp = imp
						break
					}
					if missingImp != "" {
						eligible[st] = false
						st.PipelineStatus = models.ProtoPipelineQuarantined
						st.QuarantineStage = models.ProtoQuarantineStageReconcileR8
						step25MissingByState[st] = missingImp
						st.StatusReason = fmt.Sprintf("genuinely-missing (file does not exist in any repo): %s", missingImp)
						if st.OriginalFilePath != "" {
							st.LogicalPath = st.OriginalFilePath
						}
						changed = true
					}
				}
				if !changed {
					break
				}
			}

			if len(step25MissingByState) > 0 {
				qLookup := buildQuarantineLookup(states, stripPG)
				for st, missingImp := range step25MissingByState {
					if isCascade, rootDep, rootReason := traceMissingImportCause(missingImp, qLookup); isCascade {
						st.StatusReason = fmt.Sprintf("cascade-victim (dep: %s, root_reason: %s)", rootDep, rootReason)
					} else {
						st.StatusReason = fmt.Sprintf("genuinely-missing (file does not exist in any repo): %s", missingImp)
					}
				}
			}

			for _, st := range revivableR8 {
				if !eligible[st] {
					continue
				}
				st.WasR8Quarantined = true
				st.PrevStatusReason = st.StatusReason
				st.PipelineStatus = models.ProtoPipelineNormalized
				st.QuarantineStage = models.ProtoQuarantineStageNone
				st.StatusReason = ""
			}
		}
	}

	// 3. 存在性感知的裸文件名 import 展开（同目录存在 > 标准 WKT > 全池唯一 basename > 同目录兜底）
	existingLPForBare := make(map[string]bool, len(states))
	existingByBaseForBare := make(map[string][]string, len(states))
	baseSeenForBare := make(map[string]map[string]bool)
	for _, st := range states {
		if st.PipelineStatus == models.ProtoPipelineQuarantined || st.LogicalPath == "" {
			continue
		}
		existingLPForBare[st.LogicalPath] = true
		b := path.Base(st.LogicalPath)
		if baseSeenForBare[b] == nil {
			baseSeenForBare[b] = make(map[string]bool)
		}
		if !baseSeenForBare[b][st.LogicalPath] {
			baseSeenForBare[b][st.LogicalPath] = true
			existingByBaseForBare[b] = append(existingByBaseForBare[b], st.LogicalPath)
		}
	}
	for b := range existingByBaseForBare {
		sort.Strings(existingByBaseForBare[b])
	}

	bareExpandedCount := 0
	for _, st := range states {
		if st.PipelineStatus == models.ProtoPipelineQuarantined {
			continue
		}
		logicalDir := path.Dir(st.LogicalPath)
		if logicalDir == "." {
			logicalDir = ""
		}
		rewrote := false
		newImports := make([]string, 0, len(st.Imports))
		for _, imp := range st.Imports {
			if imp != "" && !strings.Contains(imp, "/") && !normalize.IsWellKnownProtoImport(imp) {
				expanded := ""
				if logicalDir != "" {
					sameDir := path.Join(logicalDir, imp)
					if existingLPForBare[sameDir] || (opts.BaseIndex != nil && len(opts.BaseIndex.ByNormPath[sameDir]) > 0) {
						expanded = sameDir
					}
				}
				if expanded == "" {
					if wkt, ok := normalize.ResolveWellKnownBareProtoImport(imp); ok {
						expanded = wkt
					}
				}
				if expanded == "" {
					if cands := existingByBaseForBare[imp]; len(cands) == 1 && cands[0] != st.LogicalPath {
						expanded = cands[0]
					} else if opts.BaseIndex != nil && len(cands) == 0 {
						var baseNorms []string
						seenBN := make(map[string]bool)
						for _, bi := range opts.BaseIndex.ByBasename[imp] {
							np := opts.BaseIndex.Candidates[bi].NormPath
							if np != "" && !seenBN[np] {
								seenBN[np] = true
								baseNorms = append(baseNorms, np)
							}
						}
						if len(baseNorms) == 1 && baseNorms[0] != st.LogicalPath {
							expanded = baseNorms[0]
						}
					}
				}
				if expanded == "" && logicalDir != "" {
					expanded = path.Join(logicalDir, imp)
				}
				if expanded != "" && expanded != imp {
					if newContent, changed := rewriteBareImportInSource(st.Content, imp, expanded); changed {
						st.Content = newContent
						rewrote = true
					}
					newImports = append(newImports, expanded)
					bareExpandedCount++
					continue
				}
			}
			newImports = append(newImports, imp)
		}
		if rewrote {
			st.Imports = newImports
			sum := sha256.Sum256([]byte(st.Content))
			st.ContentSHA256 = hex.EncodeToString(sum[:])
			gate := normalize.ParseProtoSyntaxOnly(st.LogicalPath, []byte(st.Content))
			if gate.Passed {
				st.Imports = normalizeImportList(gate.Imports, stripPG)
				st.Symbols = gate.Symbols
			}
		}
	}

	// 4. R4 通道 A：先将显式声明的共享基座（免疫 R0）并入全池
	harvestedEntries := make([]PoolHarvestedEntry, 0)
	existingPoolPaths := make(map[string]bool, len(states))
	for _, st := range states {
		existingPoolPaths[st.LogicalPath] = true
	}
	if opts.BaseIndex != nil {
		chanABases := opts.BaseIndex.CollectChannelABases(ctx, existingPoolPaths)
		for _, cand := range chanABases {
			if existingPoolPaths[cand.NormPath] {
				continue
			}
			existingPoolPaths[cand.NormPath] = true
			st := stateFromHarvestedCandidate(cand, stripPG)
			states = append(states, st)
			harvestedEntries = append(harvestedEntries, PoolHarvestedEntry{
				LogicalPath:    cand.NormPath,
				SourceAbsPath:  cand.AbsPath,
				SourcePriority: cand.Priority,
				TriggeredBy:    "CHANNEL_A",
			})
		}
	}

	// 5. 全池剥离碰撞检测（业务仓 + R4 基座）
	stripCandidates := make([]normalize.PoolPathCandidate, 0, len(states))
	for _, st := range states {
		if st.PipelineStatus == models.ProtoPipelineQuarantined {
			continue
		}
		prePath := normalize.NormalizeLogicalPath(st.RepoFilePath, false)
		if st.HasExplicitMapping && st.CleanRelPath != "" {
			prePath = normalize.NormalizeLogicalPath(st.CleanRelPath, false)
		}
		stripCandidates = append(stripCandidates, normalize.PoolPathCandidate{
			RepoID:        st.GitRepoID,
			RepoName:      st.RepoName,
			PreStripPath:  prePath,
			PostStripPath: st.LogicalPath,
		})
	}
	var stripCols []normalize.PoolStripCollision
	if stripPG {
		stripCols = normalize.CheckPoolStripPGCollisions(stripCandidates)
	}

	// 初始化协调报告，供 R3.5 内容别名层与 R1/R3/R4 闭包共用
	report := PoolReconcileReport{
		LogicalMap:          make(map[string]string, len(states)),
		Conflicts:           []PoolConflictEntry{},
		Aliases:             []PoolAliasEntry{},
		AutoFixes:           []PoolAutoFixEntry{},
		Quarantined:         []PoolQuarantinedEntry{},
		Harvested:           harvestedEntries,
		PostStripCollisions: stripCols,
	}

	// 5.5 通用自指清理 + 内容别名层 R3.5（同内容跨坐标自动合并 & 消费者源码 import 真实重写）
	reconcileContentAliases(states, &report, physDirVoteTotal, repoFileCounts, stripPG)

	// 6. R1 / R3 / R4 协同迭代闭包 BFS
	rebuildPoolLookups := func() (map[string][]*PoolFileState, map[string][]*PoolFileState) {
		byLP := make(map[string][]*PoolFileState, len(states))
		byBase := make(map[string][]*PoolFileState, len(states))
		for _, st := range states {
			if st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" {
				continue
			}
			byLP[st.LogicalPath] = append(byLP[st.LogicalPath], st)
			base := path.Base(st.LogicalPath)
			byBase[base] = append(byBase[base], st)
		}
		for lp := range byLP {
			cands := byLP[lp]
			sort.Slice(cands, func(i, j int) bool {
				if cands[i].GitRepoID != cands[j].GitRepoID {
					return cands[i].GitRepoID < cands[j].GitRepoID
				}
				return cands[i].RepoFilePath < cands[j].RepoFilePath
			})
		}
		for b := range byBase {
			cands := byBase[b]
			sort.Slice(cands, func(i, j int) bool {
				if cands[i].LogicalPath != cands[j].LogicalPath {
					return cands[i].LogicalPath < cands[j].LogicalPath
				}
				return cands[i].GitRepoID < cands[j].GitRepoID
			})
		}
		return byLP, byBase
	}

	byLogicalPath, byBaseAll := rebuildPoolLookups()
	alreadyHarvestedNorm := make(map[string]bool, len(states))
	for _, st := range states {
		if st.IsHarvestedBase {
			alreadyHarvestedNorm[st.LogicalPath] = true
		}
	}

	var queue []*PoolFileState
	inQueueOrSeen := make(map[*PoolFileState]bool)
	for _, st := range states {
		if st.PipelineStatus == models.ProtoPipelineQuarantined || st.AliasOf != "" {
			continue
		}
		if st.IsUServiceSource {
			st.InServiceClosure = true
			queue = append(queue, st)
			inQueueOrSeen[st] = true
		}
	}
	sortPoolStates(queue)

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		sortedImps := append([]string(nil), cur.Imports...)
		sort.Strings(sortedImps)
		for _, imp := range sortedImps {
			if normalize.IsWellKnownProtoImport(imp) {
				continue
			}
			normImp := normalize.NormalizeLogicalPath(imp, stripPG)
			impDir := path.Dir(normImp)
			if impDir == "." {
				impDir = ""
			}

			cands := byLogicalPath[normImp]
			var chosen *PoolFileState
			switch len(cands) {
			case 1:
				chosen = cands[0]
			case 0:
				// 尝试 R4 通道 B 按需收割
				if opts.BaseIndex != nil {
					harvested := opts.BaseIndex.HarvestOnDemandByImport(normImp, alreadyHarvestedNorm)
					if len(harvested) > 0 {
						for _, h := range harvested {
							if _, exists := byLogicalPath[h.NormPath]; !exists {
								alreadyHarvestedNorm[h.NormPath] = true
								hst := stateFromHarvestedCandidate(h, stripPG)
								hst.InServiceClosure = true
								states = append(states, hst)
								report.Harvested = append(report.Harvested, PoolHarvestedEntry{
									LogicalPath:    h.NormPath,
									SourceAbsPath:  h.AbsPath,
									SourcePriority: h.Priority,
									TriggeredBy:    "IMPORT",
								})
								if !inQueueOrSeen[hst] {
									inQueueOrSeen[hst] = true
									queue = append(queue, hst)
								}
							}
						}
						byLogicalPath, byBaseAll = rebuildPoolLookups()
						if after := byLogicalPath[normImp]; len(after) > 0 {
							chosen = after[0]
						}
					}
				}
				// 否则按 basename 兜底匹配，多候选必须经过 R3 消歧择一，严禁全量拉入闭包
				if chosen == nil {
					baseCands := byBaseAll[path.Base(normImp)]
					if len(baseCands) == 1 {
						chosen = baseCands[0]
					} else if len(baseCands) > 1 {
						chosen = selectR3Winner(impDir, baseCands, cur, physDirVoteTotal, repoFileCounts)
					}
				}
			default:
				// 多候选精确命中：立即走 R3 多级确定性消歧择一
				chosen = selectR3Winner(impDir, cands, cur, physDirVoteTotal, repoFileCounts)
			}

			if chosen != nil {
				chosen.InServiceClosure = true
				if !inQueueOrSeen[chosen] {
					inQueueOrSeen[chosen] = true
					queue = append(queue, chosen)
					sortPoolStates(queue)
				}
			}
		}
	}

	// 如果 closure_only = false，则全部正常非别名文件视为编译目标
	if !opts.ClosureOnly {
		for _, st := range states {
			if st.PipelineStatus != models.ProtoPipelineQuarantined && st.AliasOf == "" {
				st.InServiceClosure = true
			}
		}
	}

	// 对全池所有同逻辑路径多候选组执行 R3 权威仲裁 + 标记 is_external_copy + 生成含哈希与 symbol_diff 冲突报告
	recomputeConflictsAndExternalCopies := func() {
		for _, st := range states {
			if st.AliasOf != "" {
				st.IsExternalCopy = true
				st.InServiceClosure = false
			}
		}
		byLP, _ := rebuildPoolLookups()
		lpKeys := make([]string, 0, len(byLP))
		for lp, grp := range byLP {
			if len(grp) > 1 {
				lpKeys = append(lpKeys, lp)
			} else if len(grp) == 1 {
				grp[0].IsExternalCopy = false
			}
		}
		sort.Strings(lpKeys)
		report.Conflicts = make([]PoolConflictEntry, 0, len(lpKeys))
		for _, lp := range lpKeys {
			grp := byLP[lp]
			impDir := path.Dir(lp)
			if impDir == "." {
				impDir = ""
			}
			winner := selectR3Winner(impDir, grp, nil, physDirVoteTotal, repoFileCounts)
			for _, c := range grp {
				c.IsExternalCopy = c != winner
			}
			report.Conflicts = append(report.Conflicts, buildPoolConflictEntry(lp, grp, winner))
		}
	}
	recomputeConflictsAndExternalCopies()

	enableUniqueBase := true
	if opts.EnableUniqueBasenameRewrite != nil {
		enableUniqueBase = *opts.EnableUniqueBasenameRewrite
	} else if opts.GovernanceConfig != nil && opts.GovernanceConfig.Global.PoolReconcile != nil && opts.GovernanceConfig.Global.PoolReconcile.EnableUniqueBasenameRewrite != nil {
		enableUniqueBase = *opts.GovernanceConfig.Global.PoolReconcile.EnableUniqueBasenameRewrite
	}

	// 6.2 全池显式治理配置 Import 重写（global.import_rewrites 优先于 R7 启发式猜测）
	reconcilePoolSafeImportCoordinates(states, &report, opts.GovernanceConfig, false, stripPG)

	// 6.5 编译前顶层符号碰撞预仲裁（防止跨路径无 package 影子副本或复活文件引爆全局符号冲突）
	if opts.EnableR8Quarantine {
		reconcileGlobalSymbolCollisions(states, &report, opts.ClosureOnly, stripPG, opts.effectivePerClosureCompile())
	}

	// 7. 预留 M42 R7/R8 编译自愈与根因隔离扩展钩子
	if poolR7R8Hook != nil && (opts.EnableR7AutoFix || opts.EnableR8Quarantine) {
		if err := poolR7R8Hook(ctx, &states, &report, opts); err != nil {
			return nil, err
		}
		recomputeConflictsAndExternalCopies()
		reconcileTwinQuarantineConsistency(states, &report)
	}

	// 7.2 全池（含闭包外）受治理唯一 Basename 坐标对齐（不抢占 R7 闭包内 fix(a)，补齐闭包外与后收割基座坐标）
	if enableUniqueBase || (opts.GovernanceConfig != nil && len(opts.GovernanceConfig.Global.ImportRewrites) > 0) {
		reconcilePoolSafeImportCoordinates(states, &report, opts.GovernanceConfig, enableUniqueBase, stripPG)
	}

	// 7.5 同 Bundle 内唯一路径收口（对齐 uk_contract_pfile_bundle_path，防止同 Bundle 多目录坍缩导致 23505）
	resolveIntraBundleLogicalPathCollisions(states, &report, physDirVoteTotal, repoFileCounts, stripPG)

	// 8. 汇总 LogicalMap 与 Stats
	recomputeReportSummaryStats(states, &report, bareExpandedCount)

	return &PoolReconcileOutput{
		ProductID: opts.ProductID,
		Files:     states,
		Report:    report,
	}, nil
}
