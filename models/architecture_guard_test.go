package models

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"code-contract/config"
)

func TestArchitectureGuard_TablePrefixAndModelContracts(t *testing.T) {
	t.Run("AllTableNameMethodsUseConfigPrefix", func(t *testing.T) {
		files, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatalf("glob *.go failed: %v", err)
		}
		fset := token.NewFileSet()
		foundCount := 0
		gormStructs := make(map[string]bool)
		tableReceivers := make(map[string]bool)
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s failed: %v", path, err)
			}
			file, err := parser.ParseFile(fset, path, src, 0)
			if err != nil {
				t.Fatalf("parse %s failed: %v", path, err)
			}
			for _, decl := range file.Decls {
				if gd, ok := decl.(*ast.GenDecl); ok && gd.Tok == token.TYPE {
					for _, spec := range gd.Specs {
						ts, ok := spec.(*ast.TypeSpec)
						if !ok {
							continue
						}
						st, ok := ts.Type.(*ast.StructType)
						if !ok || st.Fields == nil {
							continue
						}
						for _, field := range st.Fields.List {
							if field.Tag != nil && strings.Contains(field.Tag.Value, `gorm:"`) {
								gormStructs[ts.Name.Name] = true
								break
							}
						}
					}
					continue
				}
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv == nil || fn.Name == nil || fn.Name.Name != "TableName" || fn.Body == nil {
					continue
				}
				foundCount++
				if len(fn.Recv.List) > 0 {
					recvType := fn.Recv.List[0].Type
					if star, ok := recvType.(*ast.StarExpr); ok {
						recvType = star.X
					}
					if id, ok := recvType.(*ast.Ident); ok {
						tableReceivers[id.Name] = true
					}
				}
				var retExpr ast.Expr
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if ret, ok := n.(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
						retExpr = ret.Results[0]
						return false
					}
					return true
				})
				if retExpr == nil {
					t.Fatalf("%s TableName() must return a single expression", path)
				}
				bin, ok := retExpr.(*ast.BinaryExpr)
				if !ok || bin.Op != token.ADD {
					lit, isLit := retExpr.(*ast.BasicLit)
					if !isLit || !strings.HasPrefix(strings.Trim(lit.Value, `"`), config.TablePrefix) {
						t.Fatalf("%s TableName() must use config.TablePrefix + \"...\" or %q prefix", path, config.TablePrefix)
					}
					continue
				}
				sel, ok := bin.X.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "TablePrefix" {
					t.Fatalf("%s TableName() must prefix with config.TablePrefix", path)
				}
			}
		}
		if foundCount == 0 {
			t.Fatal("expected at least one TableName() method in models/")
		}
		for s := range gormStructs {
			if !tableReceivers[s] {
				t.Fatalf("GORM struct %s is missing TableName() string", s)
			}
		}
	})

	t.Run("OwnModels_AllPrefixed_NoDuplicates_NoSharedTables", func(t *testing.T) {
		own := OwnModels()
		if len(own) == 0 {
			t.Fatal("OwnModels returned empty")
		}
		seenTables := make(map[string]struct{}, len(own))
		hasModuleSetting := false
		for _, m := range own {
			tbl, ok := m.(tabler)
			if !ok {
				t.Fatalf("OwnModels entry %T does not implement TableName() string", m)
			}
			name := tbl.TableName()
			if !strings.HasPrefix(name, config.TablePrefix) {
				t.Fatalf("OwnModels entry %T table %q missing prefix %q", m, name, config.TablePrefix)
			}
			if _, dup := seenTables[name]; dup {
				t.Fatalf("duplicate table %q in OwnModels()", name)
			}
			seenTables[name] = struct{}{}
			if name == (ModuleSetting{}).TableName() {
				hasModuleSetting = true
			}
			switch m.(type) {
			case *Department, *User, *Repository, *SysAuditLog:
				t.Fatalf("OwnModels must not include shared model %T", m)
			}
		}
		if !hasModuleSetting {
			t.Fatal("OwnModels must include ModuleSetting")
		}
	})

	t.Run("BusinessTableNames_ReconcilesWithOwnModels", func(t *testing.T) {
		biz := BusinessTableNames()
		if len(biz) == 0 {
			t.Fatal("BusinessTableNames returned empty")
		}
		bizSet := make(map[string]struct{}, len(biz))
		for _, name := range biz {
			if !strings.HasPrefix(name, config.TablePrefix) {
				t.Fatalf("BusinessTableNames entry %q missing prefix %q", name, config.TablePrefix)
			}
			if name == (ModuleSetting{}).TableName() {
				t.Fatalf("BusinessTableNames must exclude %s", name)
			}
			if _, dup := bizSet[name]; dup {
				t.Fatalf("duplicate table %q in BusinessTableNames()", name)
			}
			bizSet[name] = struct{}{}
		}

		own := OwnModels()
		ownSet := make(map[string]struct{}, len(own))
		for _, m := range own {
			ownSet[m.(tabler).TableName()] = struct{}{}
		}
		for name := range ownSet {
			if name == (ModuleSetting{}).TableName() {
				continue
			}
			if _, ok := bizSet[name]; !ok {
				t.Fatalf("OwnModels table %q missing from BusinessTableNames()", name)
			}
		}
		rpcTable := (RpcRecord{}).TableName()
		if _, ok := bizSet[rpcTable]; !ok {
			t.Fatalf("BusinessTableNames must include partitioned table %q", rpcTable)
		}
		for name := range bizSet {
			if name == rpcTable {
				continue
			}
			if _, ok := ownSet[name]; !ok {
				t.Fatalf("BusinessTableNames table %q missing from OwnModels()", name)
			}
		}
	})

	t.Run("RpcRecord_DualModePersistenceFields", func(t *testing.T) {
		typ := reflect.TypeOf(RpcRecord{})
		requiredCols := map[string]string{
			"RawReqPacket": "column:raw_req_packet",
			"RawRspPacket": "column:raw_rsp_packet",
			"PayloadJSON":  "column:payload_json",
		}
		for fieldName, colTag := range requiredCols {
			f, ok := typ.FieldByName(fieldName)
			if !ok {
				t.Fatalf("RpcRecord missing dual-mode field %s", fieldName)
			}
			if !strings.Contains(f.Tag.Get("gorm"), colTag) {
				t.Fatalf("RpcRecord.%s gorm tag %q missing %q", fieldName, f.Tag.Get("gorm"), colTag)
			}
		}
	})
}
