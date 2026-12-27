package pool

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

	"code-contract/internal/server/gitclient/normalize"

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
			if imp == "" || normalize.IsWellKnownProtoImport(imp) {
				continue
			}
			normImp := normalize.NormalizeLogicalPath(imp, stripPG)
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
			if imp == "" || normalize.IsWellKnownProtoImport(imp) {
				continue
			}
			norm := normalize.NormalizeLogicalPath(imp, stripPG)
			if dep := activeByLP[norm]; dep != nil && !seen[dep.LogicalPath] {
				seen[dep.LogicalPath] = true
				q = append(q, dep)
			}
		}
	}
	return files, shas
}

func isPublicImportInSource(content, targetImp string, stripPG bool) bool {
	targetNorm := normalize.NormalizeLogicalPath(targetImp, stripPG)
	inBlk := false
	for _, ln := range strings.Split(content, "\n") {
		code, nextBlk := normalize.StripLineCommentsAndTrackBlock(ln, inBlk)
		inBlk = nextBlk
		if strings.TrimSpace(code) == "" {
			continue
		}
		if m := normalize.ImportStmtRegex.FindStringSubmatch(ln); len(m) == 4 {
			origImp := strings.TrimSpace(m[2])
			if origImp == targetImp || (targetNorm != "" && normalize.NormalizeLogicalPath(origImp, stripPG) == targetNorm) {
				if strings.Contains(strings.ToLower(m[1]), "public") {
					return true
				}
			}
		}
	}
	return false
}
