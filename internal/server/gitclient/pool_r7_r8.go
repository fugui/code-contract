package gitclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"

	"code-contract/models"

	"github.com/bufbuild/protocompile"
	"github.com/bufbuild/protocompile/ast"
	"github.com/bufbuild/protocompile/parser"
	"github.com/bufbuild/protocompile/reporter"
)

func init() {
	poolR7R8Hook = runR7R8Stage
	workspaceExportHook = exportReconciledWorkspace
}

type poolCompileError struct {
	File string
	Line int
	Col  int
	Msg  string
}

var (
	reMissingImportPatterns = []*regexp.Regexp{
		regexp.MustCompile(`import\s+"([^"]+)"\s+not found`),
		regexp.MustCompile(`could not resolve import\s+"([^"]+)"`),
		regexp.MustCompile(`open\s+([^\s:]+):\s+(?:file does not exist|no such file)`),
		regexp.MustCompile(`file does not exist:\s+([^\s;"]+)`),
	}
	reUnknownTypePatterns = []*regexp.Regexp{
		regexp.MustCompile(`unknown\s+(?:request\s+|response\s+|extendee\s+)?type\s+"?([A-Za-z_][A-Za-z0-9_.]*)"?`),
		regexp.MustCompile(`unknown\s+extension\s+"?([A-Za-z_][A-Za-z0-9_.]*)"?`),
		regexp.MustCompile(`(?:type|symbol)\s+"?([A-Za-z_][A-Za-z0-9_.]*)"?\s+is not defined`),
		regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_.]*)\s+is not defined`),
	}
	reAlreadyDefinedSymbol = regexp.MustCompile(`(?:symbol|type|extension|enum value)\s+"?([A-Za-z_][A-Za-z0-9_.]*)"?\s+(?:already defined|is already defined)`)
	reImportPathLine       = regexp.MustCompile(`^\s*import\s+(?:(?:public|weak)\s+)?"([^"]+)"\s*;`)
	reCascadeVictimReason  = regexp.MustCompile(`^cascade-victim\s*\(dep:\s*([^,]+),\s*root_reason:\s*(.+)\)$`)
)

// CompileClosureWithProtocompile 使用纯 Go bufbuild/protocompile 对活动逻辑文件映射执行批量编译并返回确定性错误列表。
func CompileClosureWithProtocompile(ctx context.Context, files map[string][]byte) ([]poolCompileError, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(files) == 0 {
		return nil, nil
	}

	targetPaths := make([]string, 0, len(files))
	for p := range files {
		targetPaths = append(targetPaths, p)
	}
	sort.Strings(targetPaths)

	var (
		mu   sync.Mutex
		errs []poolCompileError
	)

	rep := reporter.NewReporter(func(err reporter.ErrorWithPos) error {
		pos := err.GetPosition()
		msg := strings.TrimSpace(err.Error())
		if unwrapped := err.Unwrap(); unwrapped != nil {
			msg = strings.TrimSpace(unwrapped.Error())
		}
		mu.Lock()
		errs = append(errs, poolCompileError{
			File: strings.TrimPrefix(path.Clean(strings.ReplaceAll(pos.Filename, "\\", "/")), "/"),
			Line: pos.Line,
			Col:  pos.Col,
			Msg:  msg,
		})
		mu.Unlock()
		return nil
	}, nil)

	resolver := protocompile.WithStandardImports(&protocompile.SourceResolver{
		Accessor: func(filename string) (io.ReadCloser, error) {
			cleaned := strings.TrimPrefix(path.Clean(strings.ReplaceAll(filename, "\\", "/")), "/")
			b, ok := files[cleaned]
			if !ok {
				return nil, fmt.Errorf("file does not exist: %s", cleaned)
			}
			return io.NopCloser(strings.NewReader(string(b))), nil
		},
	})

	compiler := protocompile.Compiler{
		Resolver:       resolver,
		Reporter:       rep,
		MaxParallelism: 1,
	}

	_, compileErr := compiler.Compile(ctx, targetPaths...)

	mu.Lock()
	defer mu.Unlock()
	if compileErr != nil && len(errs) == 0 {
		errs = append(errs, poolCompileError{
			Msg: compileErr.Error(),
		})
	}

	sort.Slice(errs, func(i, j int) bool {
		if errs[i].File != errs[j].File {
			return errs[i].File < errs[j].File
		}
		if errs[i].Line != errs[j].Line {
			return errs[i].Line < errs[j].Line
		}
		if errs[i].Col != errs[j].Col {
			return errs[i].Col < errs[j].Col
		}
		return errs[i].Msg < errs[j].Msg
	})
	return errs, nil
}

type astCacheStore struct {
	mu    sync.Mutex
	nodes map[string]*ast.FileNode
}

func newASTCacheStore() *astCacheStore {
	return &astCacheStore{nodes: make(map[string]*ast.FileNode)}
}

type cachedASTResolver struct {
	files     map[string][]byte
	shaByPath map[string]string
	cache     *astCacheStore
}

func (r *cachedASTResolver) FindFileByPath(filename string) (protocompile.SearchResult, error) {
	cleaned := strings.TrimPrefix(path.Clean(strings.ReplaceAll(filename, "\\", "/")), "/")
	b, ok := r.files[cleaned]
	if !ok {
		return protocompile.SearchResult{}, fmt.Errorf("file does not exist: %s", cleaned)
	}
	if r.cache != nil {
		sha := r.shaByPath[cleaned]
		if sha == "" {
			sum := sha256.Sum256(b)
			sha = hex.EncodeToString(sum[:])
		}
		key := cleaned + "\x00" + sha
		r.cache.mu.Lock()
		cachedNode, hit := r.cache.nodes[key]
		r.cache.mu.Unlock()
		if hit && cachedNode != nil {
			return protocompile.SearchResult{AST: cachedNode}, nil
		}
		silentHandler := reporter.NewHandler(reporter.NewReporter(func(reporter.ErrorWithPos) error { return nil }, nil))
		if node, parseErr := parser.Parse(cleaned, bytes.NewReader(b), silentHandler); parseErr == nil && node != nil {
			r.cache.mu.Lock()
			r.cache.nodes[key] = node
			r.cache.mu.Unlock()
			return protocompile.SearchResult{AST: node}, nil
		}
	}
	return protocompile.SearchResult{Source: bytes.NewReader(b)}, nil
}

func compileFilesWithASTCache(
	ctx context.Context,
	files map[string][]byte,
	shaByPath map[string]string,
	cache *astCacheStore,
) ([]poolCompileError, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(files) == 0 {
		return nil, nil
	}

	targetPaths := make([]string, 0, len(files))
	for p := range files {
		targetPaths = append(targetPaths, p)
	}
	sort.Strings(targetPaths)

	var (
		mu   sync.Mutex
		errs []poolCompileError
	)

	rep := reporter.NewReporter(func(err reporter.ErrorWithPos) error {
		pos := err.GetPosition()
		msg := strings.TrimSpace(err.Error())
		if unwrapped := err.Unwrap(); unwrapped != nil {
			msg = strings.TrimSpace(unwrapped.Error())
		}
		mu.Lock()
		errs = append(errs, poolCompileError{
			File: strings.TrimPrefix(path.Clean(strings.ReplaceAll(pos.Filename, "\\", "/")), "/"),
			Line: pos.Line,
			Col:  pos.Col,
			Msg:  msg,
		})
		mu.Unlock()
		return nil
	}, nil)

	resolver := protocompile.WithStandardImports(&cachedASTResolver{
		files:     files,
		shaByPath: shaByPath,
		cache:     cache,
	})

	compiler := protocompile.Compiler{
		Resolver:       resolver,
		Reporter:       rep,
		MaxParallelism: 1,
	}

	_, compileErr := compiler.Compile(ctx, targetPaths...)

	mu.Lock()
	defer mu.Unlock()
	if compileErr != nil && len(errs) == 0 {
		errs = append(errs, poolCompileError{
			Msg: compileErr.Error(),
		})
	}

	sortCompileErrors(errs)
	return errs, nil
}

func sortCompileErrors(errs []poolCompileError) {
	sort.Slice(errs, func(i, j int) bool {
		if errs[i].File != errs[j].File {
			return errs[i].File < errs[j].File
		}
		if errs[i].Line != errs[j].Line {
			return errs[i].Line < errs[j].Line
		}
		if errs[i].Col != errs[j].Col {
			return errs[i].Col < errs[j].Col
		}
		return errs[i].Msg < errs[j].Msg
	})
}

func dedupAndSortCompileErrors(errs []poolCompileError) []poolCompileError {
	if len(errs) == 0 {
		return nil
	}
	sortCompileErrors(errs)
	out := make([]poolCompileError, 0, len(errs))
	for i, e := range errs {
		if i > 0 && e == errs[i-1] {
			continue
		}
		out = append(out, e)
	}
	return out
}

// computeDirectedClosures 沿精确匹配的 active 有向 import 边拆分服务根闭包，
// 消除无 import 关系的无包文件间枚举/符号假冲突，且避免无向并查集因共享基础库退化为全池合并。
func computeDirectedClosures(activeByLP map[string]*PoolFileState, stripPG bool) [][]string {
	if len(activeByLP) == 0 {
		return nil
	}
	keys := sortedActiveLogicalPaths(activeByLP)
	adj := make(map[string][]string, len(keys))
	inDegree := make(map[string]int, len(keys))
	for _, lp := range keys {
		inDegree[lp] = 0
	}
	for _, lp := range keys {
		st := activeByLP[lp]
		if st == nil {
			continue
		}
		seenEdge := make(map[string]struct{}, len(st.Imports))
		var edges []string
		for _, imp := range st.Imports {
			if imp == "" || IsWellKnownProtoImport(imp) {
				continue
			}
			normImp := NormalizeLogicalPath(imp, stripPG)
			if normImp == "" || normImp == lp || activeByLP[normImp] == nil {
				continue
			}
			if _, ok := seenEdge[normImp]; !ok {
				seenEdge[normImp] = struct{}{}
				edges = append(edges, normImp)
				inDegree[normImp]++
			}
		}
		sort.Strings(edges)
		adj[lp] = edges
	}

	covered := make(map[string]bool, len(keys))
	seenSig := make(map[string]struct{})
	var closures [][]string

	bfsFrom := func(root string) {
		q := []string{root}
		visited := map[string]bool{root: true}
		var comp []string
		for len(q) > 0 {
			cur := q[0]
			q = q[1:]
			covered[cur] = true
			comp = append(comp, cur)
			for _, nxt := range adj[cur] {
				if !visited[nxt] {
					visited[nxt] = true
					q = append(q, nxt)
				}
			}
		}
		sort.Strings(comp)
		sig := strings.Join(comp, "\x00")
		if _, dup := seenSig[sig]; !dup {
			seenSig[sig] = struct{}{}
			closures = append(closures, comp)
		}
	}

	for _, lp := range keys {
		if inDegree[lp] == 0 {
			bfsFrom(lp)
		}
	}
	// 兜底覆盖纯环连通子图
	for _, lp := range keys {
		if !covered[lp] {
			bfsFrom(lp)
		}
	}
	return closures
}

func buildOutgoingClosureFilesForState(
	st *PoolFileState,
	activeByLP map[string]*PoolFileState,
	stripPG bool,
) (map[string][]byte, map[string]string) {
	files := make(map[string][]byte)
	shas := make(map[string]string)
	if st == nil || st.LogicalPath == "" {
		return files, shas
	}
	q := []*PoolFileState{st}
	seen := map[string]bool{st.LogicalPath: true}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		files[cur.LogicalPath] = []byte(cur.Content)
		shas[cur.LogicalPath] = cur.ContentSHA256
		for _, imp := range cur.Imports {
			if imp == "" || IsWellKnownProtoImport(imp) {
				continue
			}
			norm := NormalizeLogicalPath(imp, stripPG)
			if dep := activeByLP[norm]; dep != nil && !seen[dep.LogicalPath] {
				seen[dep.LogicalPath] = true
				q = append(q, dep)
			}
		}
	}
	return files, shas
}

func isPublicImportInSource(content, targetImp string, stripPG bool) bool {
	targetNorm := NormalizeLogicalPath(targetImp, stripPG)
	inBlk := false
	for _, ln := range strings.Split(content, "\n") {
		code, nextBlk := stripLineCommentsAndTrackBlock(ln, inBlk)
		inBlk = nextBlk
		if strings.TrimSpace(code) == "" {
			continue
		}
		if m := importStmtRegex.FindStringSubmatch(ln); len(m) == 4 {
			origImp := strings.TrimSpace(m[2])
			if origImp == targetImp || (targetNorm != "" && NormalizeLogicalPath(origImp, stripPG) == targetNorm) {
				if strings.Contains(strings.ToLower(m[1]), "public") {
					return true
				}
			}
		}
	}
	return false
}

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
				if imp == "" || IsWellKnownProtoImport(imp) {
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
					if NormalizeLogicalPath(badImp, opts.StripPGSegment) == st.LogicalPath {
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
					wkt, isWKT := ResolveWellKnownBareProtoImport(base)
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
								st.Diagnostics = append(st.Diagnostics, NormalizeDiagnostic{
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
								if after := poolByLP[NormalizeLogicalPath(badImp, opts.StripPGSegment)]; len(after) > 0 && isAllowedAutoFixTarget(st, after[0]) {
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
						normBad := NormalizeLogicalPath(badImp, opts.StripPGSegment)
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
								st.Diagnostics = append(st.Diagnostics, NormalizeDiagnostic{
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
										normOther := NormalizeLogicalPath(otherImp, opts.StripPGSegment)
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
									st.Diagnostics = append(st.Diagnostics, NormalizeDiagnostic{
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
						st.Diagnostics = append(st.Diagnostics, NormalizeDiagnostic{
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
						st.Diagnostics = append(st.Diagnostics, NormalizeDiagnostic{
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
						if ParseProtoSyntaxOnly(alt.LogicalPath, []byte(alt.Content)).Passed {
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
					if imp == "" || IsWellKnownProtoImport(imp) {
						continue
					}
					normImp := NormalizeLogicalPath(imp, opts.StripPGSegment)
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
			normOrig := NormalizeLogicalPath(st.OriginalFilePath, stripPG)
			if normOrig != "" {
				if _, exists := out[normOrig]; !exists {
					out[normOrig] = st
				}
			}
		}
		if st.CleanRelPath != "" {
			normClean := NormalizeLogicalPath(st.CleanRelPath, stripPG)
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
				if imp == "" || IsWellKnownProtoImport(imp) {
					continue
				}
				normImp := NormalizeLogicalPath(imp, stripPG)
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
		if imp == "" || IsWellKnownProtoImport(imp) {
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
					if imp == "" || IsWellKnownProtoImport(imp) {
						continue
					}
					if st == caller && imp == replacingImp {
						continue
					}
					norm := NormalizeLogicalPath(imp, stripPG)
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
					if imp == "" || IsWellKnownProtoImport(imp) {
						continue
					}
					if cur == caller && imp == replacingImp {
						continue
					}
					norm := NormalizeLogicalPath(imp, stripPG)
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
		if imp == "" || IsWellKnownProtoImport(imp) {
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
	gate := ParseProtoSyntaxOnly(st.LogicalPath, []byte(st.Content))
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
			if imp == "" || IsWellKnownProtoImport(imp) {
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
