package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"code-contract/config"
)

func walkNonTestGoFiles(t *testing.T, root string, fn func(path string, fset *token.FileSet, file *ast.File, raw string)) {
	t.Helper()
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		src, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		parsed, parseErr := parser.ParseFile(fset, path, src, 0)
		if parseErr != nil {
			return parseErr
		}
		fn(path, fset, parsed, string(src))
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s failed: %v", root, err)
	}
}

// T-M13-10: 数据面 Agent 物理防腐红线依赖核验
// 断言 cmd/agent, pkg/crosrpc, pkg/agentproto, pkg/ebpf, pkg/replay 零 gorm、零 pgx、零 dynamicpb、零 internal/server 依赖
func TestAgentDependencies_NoGormNoDynamicPBNoServer(t *testing.T) {
	t.Run("CSGMock_NoEBPF", func(t *testing.T) {
		c := exec.Command("go", "list", "-deps", "./pkg/csgmock")
		c.Dir = "../.."
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("go list ./pkg/csgmock failed: %v\n%s", err, string(out))
		}
		if strings.Contains(string(out), "code-contract/pkg/ebpf") {
			t.Fatalf("FORBIDDEN dependency detected in pkg/csgmock: code-contract/pkg/ebpf")
		}
	})

	t.Run("RPCMon_NoProtobufRegistry", func(t *testing.T) {
		c := exec.Command("go", "list", "-deps", "./pkg/rpcmon")
		c.Dir = "../.."
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("go list ./pkg/rpcmon failed: %v\n%s", err, string(out))
		}
		if strings.Contains(string(out), "google.golang.org/protobuf") {
			t.Fatalf("FORBIDDEN dependency detected in pkg/rpcmon: google.golang.org/protobuf")
		}
	})

	t.Run("CSGDlink_PureStdlib", func(t *testing.T) {
		c := exec.Command("go", "list", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "-deps", "./pkg/csgdlink")
		c.Dir = "../.."
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("go list ./pkg/csgdlink failed: %v\n%s", err, string(out))
		}
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			line = strings.TrimSpace(line)
			if line != "" && line != "code-contract/pkg/csgdlink" {
				t.Fatalf("FORBIDDEN non-stdlib dependency in pkg/csgdlink: %q", line)
			}
		}
	})

	t.Run("DophiPubsub_PureStdlibAndCSGDlink_NoTopicDelete", func(t *testing.T) {
		c := exec.Command("go", "list", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "-deps", "./pkg/dophi_pubsub")
		c.Dir = "../.."
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("go list ./pkg/dophi_pubsub failed: %v\n%s", err, string(out))
		}
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			line = strings.TrimSpace(line)
			if line != "" && line != "code-contract/pkg/dophi_pubsub" && line != "code-contract/pkg/csgdlink" {
				t.Fatalf("FORBIDDEN non-stdlib dependency in pkg/dophi_pubsub: %q", line)
			}
		}
		walkNonTestGoFiles(t, "../../pkg/dophi_pubsub", func(path string, _ *token.FileSet, file *ast.File, raw string) {
			ast.Inspect(file, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					lower := strings.ToLower(id.Name)
					if strings.Contains(lower, "topicdel") || strings.Contains(lower, "deletetopic") || strings.Contains(lower, "unpubtopic") {
						t.Fatalf("FORBIDDEN topic-delete identifier %s in %s", id.Name, path)
					}
				}
				return true
			})
		})
	})

	t.Run("Transport_NoCGO", func(t *testing.T) {
		c := exec.Command("go", "list", "-f", "{{.CgoFiles}}", "./pkg/transport")
		c.Dir = "../.."
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("go list ./pkg/transport failed: %v\n%s", err, string(out))
		}
		if trimmed := strings.TrimSpace(string(out)); trimmed != "[]" && trimmed != "" {
			t.Fatalf("FORBIDDEN CGO detected in pkg/transport: %s", trimmed)
		}
	})

	t.Run("Agent_AllPackages_NoCGO_NoPlugin_NoSQL", func(t *testing.T) {
		c := exec.Command("go", "list", "-f", "{{.ImportPath}} CgoFiles={{.CgoFiles}}", "./cmd/agent", "./internal/agent/...", "./pkg/...")
		c.Dir = "../.."
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("go list CGO check failed: %v\n%s", err, string(out))
		}
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			if !strings.HasSuffix(line, "CgoFiles=[]") {
				t.Fatalf("FORBIDDEN CGO file in agent package: %s", line)
			}
		}

		depsCmd := exec.Command("go", "list", "-deps", "./cmd/agent", "./internal/agent/...", "./pkg/...")
		depsCmd.Dir = "../.."
		depsOut, err := depsCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go list -deps agent packages failed: %v\n%s", err, string(depsOut))
		}
		for _, line := range strings.Split(strings.TrimSpace(string(depsOut)), "\n") {
			pkg := strings.TrimSpace(line)
			if pkg == "database/sql" || pkg == "plugin" {
				t.Fatalf("FORBIDDEN stdlib dependency %q in agent packages", pkg)
			}
		}
	})

	t.Run("Agent_NoForbiddenSubprocessExec", func(t *testing.T) {
		dirs := []string{
			"../../cmd/agent",
			"../../internal/agent",
			"../../pkg/transport",
			"../../pkg/rpcmon",
			"../../pkg/csgdlink",
			"../../pkg/dophi_pubsub",
			"../../pkg/csgmock",
			"../../pkg/crosrpc",
			"../../pkg/replay",
		}
		for _, dir := range dirs {
			walkNonTestGoFiles(t, dir, func(path string, fset *token.FileSet, file *ast.File, raw string) {
				for _, imp := range file.Imports {
					if strings.Trim(imp.Path.Value, `"`) == "os/exec" {
						t.Fatalf("FORBIDDEN os/exec import in agent/data-plane file %s", path)
					}
				}
				ast.Inspect(file, func(n ast.Node) bool {
					lit, ok := n.(*ast.BasicLit)
					if ok && lit.Kind == token.STRING {
						val := strings.Trim(lit.Value, `"`)
						if val == "readelf" || val == "nm" {
							t.Fatalf("FORBIDDEN external ELF tool reference %q in %s", val, path)
						}
					}
					return true
				})
			})
		}
	})

	t.Run("Server_NoEBPF_NoReplay", func(t *testing.T) {
		c := exec.Command("go", "list", "-deps", "./cmd/server", "./handlers", "./internal/server/...")
		c.Dir = "../.."
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("go list -deps server packages failed: %v\n%s", err, string(out))
		}
		forbiddenServerDeps := []string{
			"code-contract/pkg/ebpf",
			"github.com/cilium/ebpf",
			"code-contract/pkg/transport",
			"code-contract/pkg/replay",
			"code-contract/internal/agent",
			"code-contract/cmd/agent",
		}
		for _, line := range strings.Split(string(out), "\n") {
			pkg := strings.TrimSpace(line)
			for _, bad := range forbiddenServerDeps {
				if pkg == bad || strings.HasPrefix(pkg, bad+"/") {
					t.Fatalf("FORBIDDEN server dependency %q (matched %q)", pkg, bad)
				}
			}
		}
	})

	t.Run("RealCSG_NeverSendsBindAddrCommands", func(t *testing.T) {
		targets := []string{
			"../../pkg/csgdlink/client.go",
			"../../pkg/csgdlink/observer.go",
			"../../pkg/csgdlink/instance.go",
		}
		fset := token.NewFileSet()
		for _, path := range targets {
			parsed, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s failed: %v", path, err)
			}
			ast.Inspect(parsed, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					if id.Name == "SubTypeGetBindAddr" || id.Name == "SubTypeFreeBindAddr" {
						t.Fatalf("FORBIDDEN bind-addr command %s referenced in %s", id.Name, path)
					}
				}
				return true
			})
		}
		walkNonTestGoFiles(t, "../../internal/agent", func(path string, _ *token.FileSet, file *ast.File, _ string) {
			ast.Inspect(file, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					if id.Name == "SubTypeGetBindAddr" || id.Name == "SubTypeFreeBindAddr" {
						t.Fatalf("FORBIDDEN bind-addr command %s referenced in %s", id.Name, path)
					}
				}
				return true
			})
		})
	})

	t.Run("ModuleContract_CrossConfigAlignment", func(t *testing.T) {
		if config.ModuleKey != "contract" {
			t.Fatalf("config.ModuleKey = %q, want contract", config.ModuleKey)
		}
		if config.ServiceName != "Code-Contract" {
			t.Fatalf("config.ServiceName = %q, want Code-Contract", config.ServiceName)
		}
		if config.AdminRole != "contract_admin" {
			t.Fatalf("config.AdminRole = %q, want contract_admin", config.AdminRole)
		}
		if config.TablePrefix != "contract_" {
			t.Fatalf("config.TablePrefix = %q, want contract_", config.TablePrefix)
		}
		if config.DefaultPort != ":8091" {
			t.Fatalf("config.DefaultPort = %q, want :8091", config.DefaultPort)
		}

		makefileBytes, err := os.ReadFile("../../Makefile")
		if err != nil {
			t.Fatalf("read Makefile failed: %v", err)
		}
		makefile := string(makefileBytes)
		if !regexp.MustCompile(`(?m)^BINARY\s*:=\s*code-contract-server\s*$`).MatchString(makefile) {
			t.Fatalf("Makefile must define BINARY := code-contract-server")
		}
		if !regexp.MustCompile(`(?m)^AGENT_BINARY\s*:=\s*code-contract-agent\s*$`).MatchString(makefile) {
			t.Fatalf("Makefile must define AGENT_BINARY := code-contract-agent")
		}

		viteBytes, err := os.ReadFile("../../frontend/vite.config.ts")
		if err != nil {
			t.Fatalf("read frontend/vite.config.ts failed: %v", err)
		}
		vite := string(viteBytes)
		for _, want := range []string{
			"name: 'contract'",
			"'./App': './src/App.tsx'",
			"'./menu': './src/menu.ts'",
			"'/contract/'",
			"port: 5181",
		} {
			if !strings.Contains(vite, want) {
				t.Fatalf("frontend/vite.config.ts missing required contract %q", want)
			}
		}

		npmrcBytes, err := os.ReadFile("../../frontend/.npmrc")
		if err != nil {
			t.Fatalf("read frontend/.npmrc failed: %v", err)
		}
		if !strings.Contains(string(npmrcBytes), "package-lock=false") {
			t.Fatalf("frontend/.npmrc must contain package-lock=false")
		}
		if _, err := os.Stat("../../frontend/package-lock.json"); !os.IsNotExist(err) {
			t.Fatalf("frontend/package-lock.json must not exist")
		}

		indexCSSBytes, err := os.ReadFile("../../frontend/src/index.css")
		if err != nil {
			t.Fatalf("read frontend/src/index.css failed: %v", err)
		}
		firstNonEmpty := ""
		for _, line := range strings.Split(string(indexCSSBytes), "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				firstNonEmpty = trimmed
				break
			}
		}
		if firstNonEmpty != "@import '@code/common/src/styles/theme.css';" {
			t.Fatalf("frontend/src/index.css first non-empty line = %q, want @import '@code/common/src/styles/theme.css';", firstNonEmpty)
		}
	})

	cmd := exec.Command("go", "list", "-deps", "./cmd/agent", "./pkg/crosrpc", "./pkg/agentproto", "./pkg/ebpf", "./pkg/replay", "./pkg/csgdlink", "./pkg/dophi_pubsub", "./pkg/rpcmon", "./pkg/csgmock", "./pkg/transport")
	cmd.Dir = "../.." // code-contract root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps failed: %v, out: %s", err, string(out))
	}

	forbiddenKeywords := []string{
		"gorm.io",
		"pgx",
		"dynamicpb",
		"protoregistry",
		"code-contract/internal/server",
		"code-contract/models",
		"github.com/go-git/go-git",
		"github.com/go-git/go-billy",
		"github.com/bufbuild/protocompile",
		"sqlite",
	}

	lines := strings.Split(string(out), "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		for _, kw := range forbiddenKeywords {
			if strings.Contains(trimmed, kw) {
				t.Errorf("Agent component forbidden dependency detected: %s (matched rule: %s)", trimmed, kw)
			}
		}
	}
}
