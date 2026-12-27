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
				recvName := ""
				if len(fn.Recv.List) > 0 {
					recvType := fn.Recv.List[0].Type
					if star, ok := recvType.(*ast.StarExpr); ok {
						recvType = star.X
					}
					if id, ok := recvType.(*ast.Ident); ok {
						recvName = id.Name
						tableReceivers[recvName] = true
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
				if recvName == "PlatformArchElement" {
					if lit, isLit := retExpr.(*ast.BasicLit); isLit && strings.Trim(lit.Value, `"`) == "architecture_elements" {
						continue
					}
					t.Fatalf("%s PlatformArchElement.TableName() must return \"architecture_elements\"", path)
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
			case *Department, *User, *Repository, *SysAuditLog, *PlatformArchElement:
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
		eventTable := (ContractEventRecord{}).TableName()
		if _, ok := bizSet[eventTable]; !ok {
			t.Fatalf("BusinessTableNames must include partitioned table %q", eventTable)
		}
		obsTable := (PubsubObservationRecord{}).TableName()
		if _, ok := bizSet[obsTable]; !ok {
			t.Fatalf("BusinessTableNames must include partitioned table %q", obsTable)
		}
		for name := range bizSet {
			if name == rpcTable || name == eventTable || name == obsTable {
				continue
			}
			if _, ok := ownSet[name]; !ok {
				t.Fatalf("BusinessTableNames table %q missing from OwnModels()", name)
			}
		}
	})

	t.Run("OwnModels_ExactADR41TableCount_NoDeprecatedTables", func(t *testing.T) {
		own := OwnModels()
		biz := BusinessTableNames()
		// 54 OwnModels (含 ModuleSetting, InfraMockFixture, ContractEventCatalog, ContractEventBinding, AgentEventPolicy) + 3 分区表 (contract_rpc_records, contract_event_records, contract_pubsub_observation_records) = 57 张自有表 (ADR-46 D5)
		if len(own) != 54 {
			t.Fatalf("expected 54 OwnModels (total 57 tables with partitioned tables), got %d", len(own))
		}
		if len(biz) != 56 {
			t.Fatalf("expected 56 BusinessTableNames (excluding ModuleSetting), got %d", len(biz))
		}
		deprecated := map[string]bool{
			config.TablePrefix + "subsystems":        true,
			config.TablePrefix + "functional_groups": true,
			config.TablePrefix + "modules":           true,
			config.TablePrefix + "mig_backups":       true,
		}
		for _, m := range own {
			name := m.(tabler).TableName()
			if deprecated[name] {
				t.Fatalf("deprecated table %q must not appear in OwnModels()", name)
			}
		}
		for _, name := range biz {
			if deprecated[name] {
				t.Fatalf("deprecated table %q must not appear in BusinessTableNames()", name)
			}
		}
		requiredNew := map[string]bool{
			(ArchProfile{}).TableName():             false,
			(ModuleProcessBinding{}).TableName():    false,
			(ProductCIToken{}).TableName():          false,
			(RemediationPlan{}).TableName():         false,
			(ProductRemediationToken{}).TableName(): false,
			(RemediationItem{}).TableName():         false,
			(RemediationExecution{}).TableName():    false,
		}
		for _, name := range biz {
			if _, ok := requiredNew[name]; ok {
				requiredNew[name] = true
			}
		}
		for name, found := range requiredNew {
			if !found {
				t.Fatalf("required ADR-36 table %q missing from BusinessTableNames()", name)
			}
		}
	})

	t.Run("CClassModels_HaveProductIDField", func(t *testing.T) {
		cClassModels := []interface{}{
			Agent{}, ArchProfile{}, ModuleProcessBinding{}, ArchProcessGroup{}, ArchProcess{}, ServiceContract{}, ModuleService{},
			ModuleDependency{}, DependencyDecision{}, TopologyLayout{}, GitRepo{}, GitProtoBundle{},
			ProtoImportOwner{}, ProtoSyncJob{}, ProtoGovernanceConfig{}, ProtoPoolReconcileRun{},
			ProtoPublishRun{}, ProtoPipelineRun{}, ProtoSchema{}, ProtoOperation{},
			BreakingChangeEvent{}, RecordingSession{}, RpcRecord{}, ReplayTask{},
			GoldenSuite{}, CIGateRun{}, CheckReport{}, MRCheckRun{},
			Notification{}, AttributionJob{}, ProductCIToken{},
			RemediationPlan{}, ProductRemediationToken{}, InfraMockFixture{},
			ContractEventCatalog{}, ContractEventBinding{}, ContractEventRecord{}, PubsubObservationRecord{}, AgentEventPolicy{},
		}
		for _, m := range cClassModels {
			typ := reflect.TypeOf(m)
			f, ok := typ.FieldByName("ProductID")
			if !ok {
				t.Fatalf("C-class model %s is missing ProductID field (ADR-36 §3.5)", typ.Name())
			}
			if f.Type.Kind() != reflect.Uint && (f.Type.Kind() != reflect.Ptr || f.Type.Elem().Kind() != reflect.Uint) {
				t.Fatalf("C-class model %s.ProductID must be uint or *uint, got %s", typ.Name(), f.Type.String())
			}
		}
	})

	t.Run("NoInternalServerImports", func(t *testing.T) {
		files, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatalf("glob *.go failed: %v", err)
		}
		fset := token.NewFileSet()
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("parse imports %s failed: %v", path, err)
			}
			for _, imp := range file.Imports {
				importPath := strings.Trim(imp.Path.Value, `"`)
				if strings.HasPrefix(importPath, "code-contract/internal/server") {
					t.Fatalf("%s: models package must not reverse-import %s", path, importPath)
				}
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
