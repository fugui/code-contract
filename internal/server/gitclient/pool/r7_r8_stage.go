package pool

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"

	"code-contract/internal/server/gitclient/normalize"
	"code-contract/models"
)

// runR7R8Stage 执行纯 Go protocompile R7 四类联合自愈与 R8 根因优先固损隔离。
func runR7R8Stage(ctx context.Context, statesPtr *[]*PoolFileState, report *PoolReconcileReport, opts PoolReconcileOptions) error {
	if statesPtr == nil || report == nil {
		return nil
	}
	states := *statesPtr
	defer func() {
		*statesPtr = states
	}()

	maxR7 := opts.MaxR7Rounds
	if maxR7 <= 0 {
		maxR7 = 10
	}
	maxR8 := opts.MaxR8Rounds
	if maxR8 <= 0 {
		maxR8 = 150
	}

	alreadyHarvested := make(map[string]bool, len(states))
	for _, st := range states {
		if st.IsHarvestedBase {
			alreadyHarvested[st.LogicalPath] = true
		}
	}

	// fix(c) 防震荡已试导入集合：file_logical_path -> tried_import_paths
	triedSwapTargets := make(map[string]map[string]struct{})
	// fix(a) 防重复尝试集合
	triedFixARewrites := make(map[string]map[string]struct{})
	// unused_import_strip 防重复试探集合
	triedUnusedStrip := make(map[string]map[string]struct{})
	// variant swap 防重复切换：logical_path -> tried Candidate Key
	triedVariants := make(map[string]map[string]struct{})

	perClosureCompile := opts.effectivePerClosureCompile()
	unusedStripEnabled := opts.effectiveEnableUnusedImportStrip()
	astCache := newASTCacheStore()

	buildActiveAndIndexes := func() (
		activeByLP map[string]*PoolFileState,
		poolByLP map[string][]*PoolFileState,
		poolByBase map[string][]*PoolFileState,
		symToStates map[string][]*PoolFileState,
	) {
		activeByLP = make(map[string]*PoolFileState)
		poolByLP = make(map[string][]*PoolFileState)
		poolByBase = make(map[string][]*PoolFileState)
		symToStates = make(map[string][]*PoolFileState)

		sortPoolStates(states)
		for _, st := range states {
			if st.PipelineStatus == models.ProtoPipelineQuarantined {
				continue
			}
			poolByLP[st.LogicalPath] = append(poolByLP[st.LogicalPath], st)
			poolByBase[path.Base(st.LogicalPath)] = append(poolByBase[path.Base(st.LogicalPath)], st)

			if st.InServiceClosure && !st.IsExternalCopy {
				activeByLP[st.LogicalPath] = st
			}
		}

		// 构建全池确定性符号倒排索引（全名 pkg.Type 与末段短名 Type）
		for _, st := range states {
			if st.PipelineStatus == models.ProtoPipelineQuarantined || st.IsExternalCopy {
				continue
			}
			addSym := func(k string) {
				k = strings.TrimPrefix(strings.TrimSpace(k), ".")
				if k == "" {
					return
				}
				for _, prev := range symToStates[k] {
					if prev == st {
						return
					}
				}
				symToStates[k] = append(symToStates[k], st)
			}
			for _, sym := range st.Symbols {
				addSym(sym.FullName)
				if dot := strings.LastIndexByte(sym.FullName, '.'); dot >= 0 && dot+1 < len(sym.FullName) {
					addSym(sym.FullName[dot+1:])
				}
			}
		}
		for sym := range symToStates {
			sortPoolStates(symToStates[sym])
		}
		return activeByLP, poolByLP, poolByBase, symToStates
	}

	compileCurrentActive := func(activeByLP map[string]*PoolFileState) ([]poolCompileError, map[string][]poolCompileError) {
		if !perClosureCompile {
			fileBytes := make(map[string][]byte, len(activeByLP))
			for lp, st := range activeByLP {
				fileBytes[lp] = []byte(st.Content)
			}
			errs, _ := CompileClosureWithProtocompile(ctx, fileBytes)
			byFile := make(map[string][]poolCompileError)
			for _, e := range errs {
				if e.File != "" {
					byFile[e.File] = append(byFile[e.File], e)
				}
			}
			return errs, byFile
		}

		closures := computeDirectedClosures(activeByLP, opts.StripPGSegment)
		var allErrs []poolCompileError
		for _, comp := range closures {
			fileBytes := make(map[string][]byte, len(comp))
			shaByPath := make(map[string]string, len(comp))
			for _, lp := range comp {
				if st := activeByLP[lp]; st != nil {
					fileBytes[lp] = []byte(st.Content)
					shaByPath[lp] = st.ContentSHA256
				}
			}
			cErrs, _ := compileFilesWithASTCache(ctx, fileBytes, shaByPath, astCache)
			allErrs = append(allErrs, cErrs...)
		}
		allErrs = dedupAndSortCompileErrors(allErrs)
		byFile := make(map[string][]poolCompileError)
		for _, e := range allErrs {
			if e.File != "" {
				byFile[e.File] = append(byFile[e.File], e)
			}
		}
		return allErrs, byFile
	}

	pullTransitiveIntoClosure := func(start *PoolFileState, poolByLP map[string][]*PoolFileState, poolByBase map[string][]*PoolFileState) {
		if start == nil {
			return
		}
		q := []*PoolFileState{start}
		seen := map[*PoolFileState]bool{start: true}
		for len(q) > 0 {
			cur := q[0]
			q = q[1:]
			cur.InServiceClosure = true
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
					seen[next] = true
					q = append(q, next)
				}
			}
		}
	}

	var (
		lastErrors []poolCompileError
		errsByFile map[string][]poolCompileError
	)

	// R7 编译自愈回路（四类联合判定进展）
	if opts.EnableR7AutoFix {
		for round := 1; round <= maxR7; round++ {
			activeByLP, poolByLP, poolByBase, symToStates := buildActiveAndIndexes()
			lastErrors, errsByFile = compileCurrentActive(activeByLP)
			if len(lastErrors) == 0 {
				break
			}
			report.Stats.R7Rounds = round

			madeProgress := false
			editedInRound := make(map[string]bool, len(activeByLP))
			activeKeys := sortedActiveLogicalPaths(activeByLP)

			// ---- Class 1: fix(a) 错误 import 路径重写（带顶层非包符号碰撞护栏） ----
			for _, lp := range activeKeys {
				st := activeByLP[lp]
				missingImps := collectMissingImportsForState(st, errsByFile[lp], activeByLP)
				for _, badImp := range missingImps {
					if triedFixARewrites[lp] == nil {
						triedFixARewrites[lp] = make(map[string]struct{})
					}
					if _, seen := triedFixARewrites[lp][badImp]; seen {
						continue
					}

					// 防自指护栏：若缺失路径归一化后恰好指向当前文件自身，注释清理之
					if normalize.NormalizeLogicalPath(badImp, opts.StripPGSegment) == st.LogicalPath {
						triedFixARewrites[lp][badImp] = struct{}{}
						if newContent, ok := commentOutImportInSource(st.Content, badImp, "auto-removed self-import", opts.StripPGSegment); ok {
							st.Content = newContent
							refreshPoolStateAfterEdit(st)
							st.Imports = normalizeImportList(st.Imports, opts.StripPGSegment)
							activeByLP, poolByLP, poolByBase, symToStates = buildActiveAndIndexes()
							report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
								FilePath:  st.LogicalPath,
								RepoName:  st.RepoName,
								FixKind:   "self_import_strip",
								OldImport: badImp,
								Round:     round,
								RepoID:    st.GitRepoID,
								BundleID:  st.BundleID,
							})
							editedInRound[lp] = true
							madeProgress = true
						}
						continue
					}

					var cand *PoolFileState
					base := path.Base(badImp)
					var matching []*PoolFileState
					for _, c := range poolByBase[base] {
						if c != st && !c.IsExternalCopy && c.PipelineStatus != models.ProtoPipelineQuarantined && isAllowedAutoFixTarget(st, c) {
							matching = append(matching, c)
						}
					}
					wkt, isWKT := normalize.ResolveWellKnownBareProtoImport(base)
					if isWKT && wkt != badImp {
						stDir := path.Dir(st.LogicalPath)
						hasGoogleProtoRef := strings.Contains(st.Content, "google.protobuf.")
						var localMatching []*PoolFileState
						for _, c := range matching {
							if path.Dir(c.LogicalPath) == stDir ||
								(st.PackageName != "" && c.PackageName == st.PackageName) ||
								(!hasGoogleProtoRef && st.SubsystemSlug != "" && strings.EqualFold(c.SubsystemSlug, st.SubsystemSlug)) {
								localMatching = append(localMatching, c)
							}
						}
						if len(localMatching) == 1 {
							cand = localMatching[0]
						} else if len(localMatching) > 1 {
							cand = pickBestActiveOrSubsystemCandidate(st, localMatching, activeByLP)
						} else {
							// 被错误展开的标准 WKT 路径（如 po/moe/.../empty.proto）在无同目录/同包/同子系统业务候选时直接还原为 google/protobuf/<name>
							triedFixARewrites[lp][badImp] = struct{}{}
							if newContent, replaced := replaceImportPathInSource(st.Content, badImp, wkt); replaced {
								st.Content = newContent
								refreshPoolStateAfterEdit(st)
								st.Imports = normalizeImportList(st.Imports, opts.StripPGSegment)
								activeByLP, poolByLP, poolByBase, symToStates = buildActiveAndIndexes()
								report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
									FilePath:  st.LogicalPath,
									RepoName:  st.RepoName,
									FixKind:   "fix(a)",
									OldImport: badImp,
									NewImport: wkt,
									Round:     round,
									RepoID:    st.GitRepoID,
									BundleID:  st.BundleID,
								})
								st.Diagnostics = append(st.Diagnostics, normalize.NormalizeDiagnostic{
									RepoFilePath: st.RepoFilePath,
									RuleID:       "AUTO_FIX_IMPORT_REWRITE",
									Severity:     "INFO",
									Line:         1,
									Message:      fmt.Sprintf("R7 fix(a): %s -> %s", badImp, wkt),
								})
								editedInRound[lp] = true
								madeProgress = true
							}
							continue
						}
					} else if len(matching) == 1 {
						cand = matching[0]
					} else if len(matching) > 1 {
						// 优先来源权威度、同子系统、已有 active
						cand = pickBestActiveOrSubsystemCandidate(st, matching, activeByLP)
					} else {
						// 尝试 R4 通道 B 按 import 收割
						if opts.BaseIndex != nil {
							harvested := opts.BaseIndex.HarvestOnDemandByImport(badImp, alreadyHarvested)
							for _, h := range harvested {
								if _, exists := poolByLP[h.NormPath]; !exists {
									alreadyHarvested[h.NormPath] = true
									hst := stateFromHarvestedCandidate(h, opts.StripPGSegment)
									hst.InServiceClosure = true
									states = append(states, hst)
									report.Harvested = append(report.Harvested, PoolHarvestedEntry{
										LogicalPath:    h.NormPath,
										SourceAbsPath:  h.AbsPath,
										SourcePriority: h.Priority,
										TriggeredBy:    "IMPORT",
									})
								}
							}
							activeByLP, poolByLP, poolByBase, symToStates = buildActiveAndIndexes()
							var allowedAfter []*PoolFileState
							for _, c := range poolByBase[base] {
								if isAllowedAutoFixTarget(st, c) && !c.IsExternalCopy && c.PipelineStatus != models.ProtoPipelineQuarantined {
									allowedAfter = append(allowedAfter, c)
								}
							}
							if len(allowedAfter) > 0 {
								cand = pickBestActiveOrSubsystemCandidate(st, allowedAfter, activeByLP)
							}
						}
						// 仍未命中时，尝试轻量被动收割（受 R0 排除约束）
						if cand == nil && opts.PassiveHarvester != nil {
							passive := opts.PassiveHarvester.HarvestOnDemandByImport(ctx, badImp, alreadyHarvested)
							for _, h := range passive {
								if _, exists := poolByLP[h.NormPath]; !exists {
									alreadyHarvested[h.NormPath] = true
									hst := stateFromHarvestedCandidate(h, opts.StripPGSegment)
									hst.InServiceClosure = true
									states = append(states, hst)
									report.Harvested = append(report.Harvested, PoolHarvestedEntry{
										LogicalPath:    h.NormPath,
										SourceAbsPath:  h.AbsPath,
										SourcePriority: h.Priority,
										TriggeredBy:    "PASSIVE_HARVEST",
									})
								}
							}
							if len(passive) > 0 {
								activeByLP, poolByLP, poolByBase, symToStates = buildActiveAndIndexes()
								if after := poolByLP[normalize.NormalizeLogicalPath(badImp, opts.StripPGSegment)]; len(after) > 0 && isAllowedAutoFixTarget(st, after[0]) {
									cand = after[0]
								} else {
									var allowedAfter []*PoolFileState
									for _, c := range poolByBase[base] {
										if isAllowedAutoFixTarget(st, c) && !c.IsExternalCopy && c.PipelineStatus != models.ProtoPipelineQuarantined {
											allowedAfter = append(allowedAfter, c)
										}
									}
									if len(allowedAfter) > 0 {
										cand = pickBestActiveOrSubsystemCandidate(st, allowedAfter, activeByLP)
									}
								}
								if cand != nil && cand.LogicalPath == badImp {
									pullTransitiveIntoClosure(cand, poolByLP, poolByBase)
									activeByLP, poolByLP, poolByBase, symToStates = buildActiveAndIndexes()
									editedInRound[lp] = true
									madeProgress = true
								}
							}
						}
					}

					if cand == nil && path.Base(badImp) == path.Base(st.LogicalPath) {
						hasOther := false
						normBad := normalize.NormalizeLogicalPath(badImp, opts.StripPGSegment)
						for _, c := range poolByLP[normBad] {
							if c != st && c.LogicalPath != st.LogicalPath {
								hasOther = true
								break
							}
						}
						if !hasOther {
							for _, c := range poolByBase[path.Base(badImp)] {
								if c != st && !c.IsExternalCopy && c.PipelineStatus != models.ProtoPipelineQuarantined && c.LogicalPath != st.LogicalPath {
									hasOther = true
									break
								}
							}
						}
						if !hasOther {
							triedFixARewrites[lp][badImp] = struct{}{}
							if newContent, ok := commentOutImportInSource(st.Content, badImp, "auto-removed self-import", opts.StripPGSegment); ok {
								st.Content = newContent
								refreshPoolStateAfterEdit(st)
								st.Imports = normalizeImportList(st.Imports, opts.StripPGSegment)
								activeByLP, poolByLP, poolByBase, symToStates = buildActiveAndIndexes()
								report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
									FilePath:  st.LogicalPath,
									RepoName:  st.RepoName,
									FixKind:   "self_import_strip",
									OldImport: badImp,
									Round:     round,
									RepoID:    st.GitRepoID,
									BundleID:  st.BundleID,
								})
								editedInRound[lp] = true
								madeProgress = true
							}
							continue
						}
					}

					rewrote := false
					if cand != nil && isAllowedAutoFixTarget(st, cand) && cand.LogicalPath != badImp && cand.LogicalPath != st.LogicalPath {
						triedFixARewrites[lp][badImp] = struct{}{}
						// 顶层非包符号碰撞护栏
						if !hasDirectImportSymbolCollisionScoped(st, badImp, cand, activeByLP, poolByLP, perClosureCompile, opts.StripPGSegment) {
							if newContent, ok := replaceImportPathInSource(st.Content, badImp, cand.LogicalPath); ok {
								st.Content = newContent
								refreshPoolStateAfterEdit(st)
								pullTransitiveIntoClosure(cand, poolByLP, poolByBase)
								activeByLP, poolByLP, poolByBase, symToStates = buildActiveAndIndexes()

								report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
									FilePath:  st.LogicalPath,
									RepoName:  st.RepoName,
									FixKind:   "fix(a)",
									OldImport: badImp,
									NewImport: cand.LogicalPath,
									Round:     round,
									RepoID:    st.GitRepoID,
									BundleID:  st.BundleID,
								})
								st.Diagnostics = append(st.Diagnostics, normalize.NormalizeDiagnostic{
									RepoFilePath: st.RepoFilePath,
									RuleID:       "AUTO_FIX_IMPORT_REWRITE",
									Severity:     "INFO",
									Line:         1,
									Message:      fmt.Sprintf("R7 fix(a): %s -> %s", badImp, cand.LogicalPath),
								})
								editedInRound[lp] = true
								madeProgress = true
								rewrote = true
							}
						}
					}

					// 未使用缺失 import 安全剥离：仅当注释该缺失 import 后单闭包编译实现 0 错误（无任何新增 unknown type）时生效
					if !rewrote && unusedStripEnabled && !(cand != nil && cand.LogicalPath == badImp) && !isPublicImportInSource(st.Content, badImp, opts.StripPGSegment) {
						if triedUnusedStrip[lp] == nil {
							triedUnusedStrip[lp] = make(map[string]struct{})
						}
						if _, strippedBefore := triedUnusedStrip[lp][badImp]; !strippedBefore {
							triedUnusedStrip[lp][badImp] = struct{}{}
							if trialContent, ok := commentOutImportInSource(st.Content, badImp, "auto-removed unused missing import", opts.StripPGSegment); ok {
								trialFiles, trialSHAs := buildOutgoingClosureFilesForState(st, activeByLP, opts.StripPGSegment)
								trialFiles[st.LogicalPath] = []byte(trialContent)
								trialSHAs[st.LogicalPath] = ""
								if len(missingImps) > 1 {
									for _, otherImp := range missingImps {
										if otherImp == "" || otherImp == badImp {
											continue
										}
										normOther := normalize.NormalizeLogicalPath(otherImp, opts.StripPGSegment)
										if activeByLP[otherImp] == nil && activeByLP[normOther] == nil {
											if _, exists := trialFiles[otherImp]; !exists {
												trialFiles[otherImp] = []byte("syntax = \"proto2\";\n")
											}
											if normOther != "" && normOther != otherImp {
												if _, exists := trialFiles[normOther]; !exists {
													trialFiles[normOther] = []byte("syntax = \"proto2\";\n")
												}
											}
										}
									}
								}
								trialErrs, _ := compileFilesWithASTCache(ctx, trialFiles, trialSHAs, astCache)
								selfTrialErrs := 0
								for _, te := range trialErrs {
									if te.File == st.LogicalPath || te.File == "" {
										selfTrialErrs++
									}
								}
								if selfTrialErrs == 0 {
									st.Content = trialContent
									refreshPoolStateAfterEdit(st)
									st.Imports = normalizeImportList(st.Imports, opts.StripPGSegment)
									activeByLP, poolByLP, poolByBase, symToStates = buildActiveAndIndexes()
									report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
										FilePath:  st.LogicalPath,
										RepoName:  st.RepoName,
										FixKind:   "unused_import_strip",
										OldImport: badImp,
										Round:     round,
										RepoID:    st.GitRepoID,
										BundleID:  st.BundleID,
									})
									st.Diagnostics = append(st.Diagnostics, normalize.NormalizeDiagnostic{
										RepoFilePath: st.RepoFilePath,
										RuleID:       "AUTO_FIX_UNUSED_IMPORT_STRIP",
										Severity:     "INFO",
										Line:         1,
										Message:      fmt.Sprintf("R7 unused_import_strip: 注释未引用缺失依赖 %s", badImp),
									})
									editedInRound[lp] = true
									madeProgress = true
								}
							}
						}
					}
				}
			}

			// ---- Class 2: fix(b) 缺失符号补 import（同目录兄弟优先 + 全池索引 + R4 通道 B 符号收割） ----
			for _, lp := range activeKeys {
				st := activeByLP[lp]
				missingSyms := extractMissingSymbols(errsByFile[lp])
				for _, missSym := range missingSyms {
					target, newlyHarvested := resolveMissingSymbolTarget(st, missSym, activeByLP, poolByLP, symToStates, opts.BaseIndex, alreadyHarvested)
					if len(newlyHarvested) > 0 {
						for _, h := range newlyHarvested {
							if _, exists := poolByLP[h.NormPath]; !exists {
								alreadyHarvested[h.NormPath] = true
								hst := stateFromHarvestedCandidate(h, opts.StripPGSegment)
								hst.InServiceClosure = true
								states = append(states, hst)
								report.Harvested = append(report.Harvested, PoolHarvestedEntry{
									LogicalPath:    h.NormPath,
									SourceAbsPath:  h.AbsPath,
									SourcePriority: h.Priority,
									TriggeredBy:    "SYMBOL",
								})
								if target == nil && isAllowedAutoFixTarget(st, hst) && stateDefinesSymbol(hst, missSym, st.PackageName) {
									target = hst
								}
							}
						}
						activeByLP, poolByLP, poolByBase, symToStates = buildActiveAndIndexes()
					}
					if target == nil || target == st || stateAlreadyImports(st, target.LogicalPath) {
						continue
					}
					if hasDirectImportSymbolCollisionScoped(st, "", target, activeByLP, poolByLP, perClosureCompile, opts.StripPGSegment) {
						continue
					}

					if newContent, newLM, ok := insertImportAndShiftLineMap(st.Content, st.LineMap, target.LogicalPath); ok {
						st.Content = newContent
						st.LineMap = newLM
						refreshPoolStateAfterEdit(st)
						pullTransitiveIntoClosure(target, poolByLP, poolByBase)
						activeByLP, poolByLP, poolByBase, symToStates = buildActiveAndIndexes()

						report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
							FilePath:  st.LogicalPath,
							RepoName:  st.RepoName,
							FixKind:   "fix(b)",
							NewImport: target.LogicalPath,
							Symbol:    missSym,
							Round:     round,
							RepoID:    st.GitRepoID,
							BundleID:  st.BundleID,
						})
						st.Diagnostics = append(st.Diagnostics, normalize.NormalizeDiagnostic{
							RepoFilePath: st.RepoFilePath,
							RuleID:       "AUTO_FIX_ADD_IMPORT",
							Severity:     "INFO",
							Line:         1,
							Message:      fmt.Sprintf("R7 fix(b): 为符号 %s 补录 import %q", missSym, target.LogicalPath),
						})
						editedInRound[lp] = true
						madeProgress = true
						break // 每轮每文件稳定推进一个缺失符号后进入下文件/下轮验证
					}
				}
			}

			// ---- Class 3: fix(c) 坏依赖替代切换（带防震荡已试集合） ----
			for _, lp := range activeKeys {
				if editedInRound[lp] {
					continue
				}
				st := activeByLP[lp]
				missingSyms := extractMissingSymbols(errsByFile[lp])
				if len(missingSyms) == 0 {
					continue
				}
				if triedSwapTargets[lp] == nil {
					triedSwapTargets[lp] = make(map[string]struct{})
				}
				swapped := false
				for _, missSym := range missingSyms {
					altTarget, _ := resolveMissingSymbolTarget(st, missSym, activeByLP, poolByLP, symToStates, nil, nil)
					if altTarget == nil || altTarget == st {
						continue
					}
					if _, alreadyTried := triedSwapTargets[lp][altTarget.LogicalPath]; alreadyTried {
						continue
					}
					if stateAlreadyImports(st, altTarget.LogicalPath) {
						continue
					}
					// 找到当前已引入却未提供 missSym 的关联旧依赖（优先同 package/同名 basename 或任一已引入未提供该符号者）
					badImp := findBadImportToSwap(st, missSym, altTarget, activeByLP, poolByLP)
					if badImp == "" || badImp == altTarget.LogicalPath {
						continue
					}
					triedSwapTargets[lp][badImp] = struct{}{}
					triedSwapTargets[lp][altTarget.LogicalPath] = struct{}{}

					if newContent, ok := replaceImportPathInSource(st.Content, badImp, altTarget.LogicalPath); ok {
						st.Content = newContent
						refreshPoolStateAfterEdit(st)
						if opts.ClosureOnly {
							recomputeClosureFromSeeds(states, poolByLP, poolByBase)
						}
						pullTransitiveIntoClosure(altTarget, poolByLP, poolByBase)
						activeByLP, poolByLP, poolByBase, symToStates = buildActiveAndIndexes()

						report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
							FilePath:  st.LogicalPath,
							RepoName:  st.RepoName,
							FixKind:   "fix(c)",
							OldImport: badImp,
							NewImport: altTarget.LogicalPath,
							Symbol:    missSym,
							Round:     round,
							RepoID:    st.GitRepoID,
							BundleID:  st.BundleID,
						})
						st.Diagnostics = append(st.Diagnostics, normalize.NormalizeDiagnostic{
							RepoFilePath: st.RepoFilePath,
							RuleID:       "AUTO_FIX_SWAP_BAD_DEP",
							Severity:     "INFO",
							Line:         1,
							Message:      fmt.Sprintf("R7 fix(c): 将坏依赖 %s 切换为 %s (缺失符号 %s)", badImp, altTarget.LogicalPath, missSym),
						})
						madeProgress = true
						swapped = true
						break
					}
				}
				if swapped {
					continue
				}
			}

			// ---- Class 4: variant_swap 同路径冲突候选回退替换 ----
			for _, lp := range activeKeys {
				st := activeByLP[lp]
				fileErrs := errsByFile[lp]
				if len(fileErrs) == 0 {
					continue
				}
				// 检查 st 自己是否是多候选赢家，或其引入的某多候选赢家缺少所需符号
				// 1) st 自身存在多候选且自身编译错误
				grpSelf := poolByLP[lp]
				if len(grpSelf) > 1 && !groupHasManualOwner(grpSelf) {
					if triedVariants[lp] == nil {
						triedVariants[lp] = make(map[string]struct{})
					}
					triedVariants[lp][variantCandidateKey(st)] = struct{}{}
					for _, alt := range grpSelf {
						if alt == st || alt.PipelineStatus == models.ProtoPipelineQuarantined {
							continue
						}
						if _, tried := triedVariants[lp][variantCandidateKey(alt)]; tried {
							continue
						}
						if normalize.ParseProtoSyntaxOnly(alt.LogicalPath, []byte(alt.Content)).Passed {
							trialActive := make(map[string]*PoolFileState, len(activeByLP))
							for k, v := range activeByLP {
								trialActive[k] = v
							}
							trialActive[lp] = alt
							altFiles, altSHAs := buildOutgoingClosureFilesForState(alt, trialActive, opts.StripPGSegment)
							altErrs, _ := compileFilesWithASTCache(ctx, altFiles, altSHAs, astCache)
							selfAltErrs := 0
							for _, e := range altErrs {
								if e.File == alt.LogicalPath || e.File == "" {
									selfAltErrs++
								}
							}
							if selfAltErrs < len(fileErrs) {
								triedVariants[lp][variantCandidateKey(alt)] = struct{}{}
								prevRepo := st.RepoName
								st.ForcedVariantWinner = false
								st.IsExternalCopy = true
								alt.ForcedVariantWinner = true
								alt.IsExternalCopy = false
								alt.InServiceClosure = st.InServiceClosure
								report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
									FilePath:  lp,
									RepoName:  alt.RepoName,
									FixKind:   "variant_swap",
									OldImport: prevRepo,
									NewImport: alt.RepoName,
									Round:     round,
									RepoID:    alt.GitRepoID,
									BundleID:  alt.BundleID,
								})
								madeProgress = true
								break
							}
						}
					}
				}
				if madeProgress {
					break
				}
				// 2) 下游 fileErrs 缺失某符号，检查当前引入的某冲突赢家的落选兄弟是否拥有该符号
				missSyms := extractMissingSymbols(fileErrs)
				for _, missSym := range missSyms {
					var swappedAny bool
					for _, imp := range st.Imports {
						grp := poolByLP[imp]
						if len(grp) <= 1 || groupHasManualOwner(grp) {
							continue
						}
						curWinner := activeByLP[imp]
						if curWinner == nil {
							continue
						}
						if stateDefinesSymbol(curWinner, missSym, st.PackageName) {
							continue
						}
						if triedVariants[imp] == nil {
							triedVariants[imp] = make(map[string]struct{})
						}
						triedVariants[imp][variantCandidateKey(curWinner)] = struct{}{}
						for _, alt := range grp {
							if alt == curWinner || alt.PipelineStatus == models.ProtoPipelineQuarantined {
								continue
							}
							if _, tried := triedVariants[imp][variantCandidateKey(alt)]; tried {
								continue
							}
							if stateDefinesSymbol(alt, missSym, st.PackageName) {
								triedVariants[imp][variantCandidateKey(alt)] = struct{}{}
								prevRepo := curWinner.RepoName
								curWinner.ForcedVariantWinner = false
								curWinner.IsExternalCopy = true
								alt.ForcedVariantWinner = true
								alt.IsExternalCopy = false
								alt.InServiceClosure = true
								pullTransitiveIntoClosure(alt, poolByLP, poolByBase)
								report.AutoFixes = append(report.AutoFixes, PoolAutoFixEntry{
									FilePath:  imp,
									RepoName:  alt.RepoName,
									FixKind:   "variant_swap",
									OldImport: prevRepo,
									NewImport: alt.RepoName,
									Symbol:    missSym,
									Round:     round,
									RepoID:    alt.GitRepoID,
									BundleID:  alt.BundleID,
								})
								madeProgress = true
								swappedAny = true
								break
							}
						}
						if swappedAny {
							break
						}
					}
					if swappedAny {
						break
					}
				}
			}

			if !madeProgress {
				break
			}
		}
	}

	// 在进 R8 前刷新一次编译结果
	activeByLP, _, poolByBase, _ := buildActiveAndIndexes()
	lastErrors, errsByFile = compileCurrentActive(activeByLP)

	// R8 根因优先固损隔离（确定性缺失直接依赖按波次批量隔离 + 传递受害子树同轮收口）
	if opts.EnableR8Quarantine && len(lastErrors) > 0 {
		for round := 1; round <= maxR8; round++ {
			if len(lastErrors) == 0 {
				break
			}
			report.Stats.R8Rounds = round
			quarantinedByLP := buildQuarantineLookup(states, opts.StripPGSegment)

			directMissingLPs := findDirectMissingImportLPs(activeByLP, errsByFile)
			if len(directMissingLPs) > 0 {
				for _, lp := range directMissingLPs {
					victim := activeByLP[lp]
					if victim == nil {
						continue
					}
					errCnt, reason, isRootCause := summarizeQuarantineReasonForState(victim, errsByFile[lp], activeByLP, quarantinedByLP, poolByBase)
					quarantineStateR8(victim, reason, errCnt, isRootCause, report)
					delete(activeByLP, lp)
					quarantinedByLP[lp] = victim
				}
			} else {
				victim, isRootCause, errCnt, reason := selectR8QuarantineTarget(activeByLP, lastErrors, errsByFile)
				if victim == nil {
					break
				}
				quarantineStateR8(victim, reason, errCnt, isRootCause, report)
				delete(activeByLP, victim.LogicalPath)
				quarantinedByLP[victim.LogicalPath] = victim
			}

			// 同轮传递波次收口：凡依赖刚隔离路径的下游文件立即批量标为 cascade-victim (IsRootCause=false)
			propagateR8CascadeVictims(activeByLP, quarantinedByLP, report, opts.StripPGSegment)

			activeByLP, _, poolByBase, _ = buildActiveAndIndexes()
			lastErrors, errsByFile = compileCurrentActive(activeByLP)
		}
		if len(lastErrors) > 0 && report.Stats.R8Rounds >= maxR8 {
			report.Stats.R8BudgetExhausted = true
		}
	}

	// 事务性复活护栏 A：若仍有未收敛错误（如 R8 轮次打满），绝不让失败或受影响的历史复活文件泄漏回 NORMALIZED
	rolledBackAny := false
	if len(lastErrors) > 0 {
		quarantinedByLP := buildQuarantineLookup(states, opts.StripPGSegment)
		for _, st := range states {
			if !st.WasR8Quarantined || st.PipelineStatus != models.ProtoPipelineNormalized {
				continue
			}
			if fErrs := errsByFile[st.LogicalPath]; len(fErrs) > 0 {
				errCnt, reason, isRootCause := summarizeQuarantineReasonForState(st, fErrs, activeByLP, quarantinedByLP, poolByBase)
				quarantineStateR8(st, reason, errCnt, isRootCause, report)
				rolledBackAny = true
			} else if report.Stats.R8BudgetExhausted && st.InServiceClosure && !st.IsExternalCopy {
				quarantineStateR8(st, "R8 达到轮次上限，保守回退历史隔离态待复核", 1, false, report)
				rolledBackAny = true
			}
		}
	}
	if rolledBackAny {
		activeByLP, _, poolByBase, _ = buildActiveAndIndexes()
		lastErrors, errsByFile = compileCurrentActive(activeByLP)
	}

	// 事务性复活护栏 B：校验闭包外试探复活文件的独立传递闭包编译健康度，防止带病复活污染全池
	var outOfClosureRevivals []*PoolFileState
	for _, st := range states {
		if st.WasR8Quarantined && st.PipelineStatus == models.ProtoPipelineNormalized && !st.InServiceClosure && !st.IsExternalCopy {
			outOfClosureRevivals = append(outOfClosureRevivals, st)
		}
	}
	if len(outOfClosureRevivals) > 0 {
		normByLP := make(map[string]*PoolFileState, len(states))
		for _, st := range states {
			if st.PipelineStatus == models.ProtoPipelineNormalized && !st.IsExternalCopy && st.LogicalPath != "" {
				normByLP[st.LogicalPath] = st
			}
		}
		verifyFiles := make(map[string][]byte)
		closures := make(map[*PoolFileState]map[string]struct{}, len(outOfClosureRevivals))
		for _, root := range outOfClosureRevivals {
			cls := make(map[string]struct{})
			q := []*PoolFileState{root}
			seen := map[*PoolFileState]bool{root: true}
			for len(q) > 0 {
				cur := q[0]
				q = q[1:]
				if cur.LogicalPath == "" {
					continue
				}
				cls[cur.LogicalPath] = struct{}{}
				verifyFiles[cur.LogicalPath] = []byte(cur.Content)
				for _, imp := range cur.Imports {
					if imp == "" || normalize.IsWellKnownProtoImport(imp) {
						continue
					}
					normImp := normalize.NormalizeLogicalPath(imp, opts.StripPGSegment)
					if dep := normByLP[normImp]; dep != nil && !seen[dep] {
						seen[dep] = true
						q = append(q, dep)
					}
				}
			}
			closures[root] = cls
		}
		if perClosureCompile {
			for _, root := range outOfClosureRevivals {
				cls := closures[root]
				rootFiles := make(map[string][]byte, len(cls))
				rootSHAs := make(map[string]string, len(cls))
				for lp := range cls {
					if st := normByLP[lp]; st != nil {
						rootFiles[lp] = []byte(st.Content)
						rootSHAs[lp] = st.ContentSHA256
					}
				}
				rErrs, _ := compileFilesWithASTCache(ctx, rootFiles, rootSHAs, astCache)
				if len(rErrs) > 0 {
					var rootErrs []poolCompileError
					for _, e := range rErrs {
						if e.File == root.LogicalPath {
							rootErrs = append(rootErrs, e)
						}
					}
					if len(rootErrs) == 0 {
						rootErrs = rErrs
					}
					quarantineStateR8(root, formatCompileErrorReason(rootErrs[0]), len(rootErrs), true, report)
				}
			}
		} else {
			vErrs, _ := CompileClosureWithProtocompile(ctx, verifyFiles)
			vErrsByFile := make(map[string][]poolCompileError)
			for _, e := range vErrs {
				if e.File != "" {
					vErrsByFile[e.File] = append(vErrsByFile[e.File], e)
				}
			}
			for _, root := range outOfClosureRevivals {
				var rootErrs []poolCompileError
				if fe := vErrsByFile[root.LogicalPath]; len(fe) > 0 {
					rootErrs = fe
				} else {
					for lp := range closures[root] {
						if fe := vErrsByFile[lp]; len(fe) > 0 {
							rootErrs = fe
							break
						}
					}
				}
				if len(rootErrs) > 0 {
					quarantineStateR8(root, formatCompileErrorReason(rootErrs[0]), len(rootErrs), true, report)
				}
			}
		}
	}

	// 记录最终正式复活的条目，并彻底清理历史隔离原因
	for _, st := range states {
		if st.WasR8Quarantined && st.PipelineStatus == models.ProtoPipelineNormalized {
			st.StatusReason = ""
			st.QuarantineStage = models.ProtoQuarantineStageNone
			report.Revived = append(report.Revived, PoolRevivedEntry{
				LogicalPath:    st.LogicalPath,
				RepoName:       st.RepoName,
				RepoFilePath:   st.RepoFilePath,
				PreviousReason: st.PrevStatusReason,
			})
		}
	}
	sort.Slice(report.Revived, func(i, j int) bool {
		if report.Revived[i].LogicalPath != report.Revived[j].LogicalPath {
			return report.Revived[i].LogicalPath < report.Revived[j].LogicalPath
		}
		if report.Revived[i].RepoName != report.Revived[j].RepoName {
			return report.Revived[i].RepoName < report.Revived[j].RepoName
		}
		return report.Revived[i].RepoFilePath < report.Revived[j].RepoFilePath
	})

	report.Stats.CompileErrorCount = len(lastErrors)
	sort.Slice(report.Quarantined, func(i, j int) bool {
		if report.Quarantined[i].LogicalPath != report.Quarantined[j].LogicalPath {
			return report.Quarantined[i].LogicalPath < report.Quarantined[j].LogicalPath
		}
		return report.Quarantined[i].RepoName < report.Quarantined[j].RepoName
	})
	return nil
}
