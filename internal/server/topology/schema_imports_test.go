package topology

import (
	"context"
	"testing"

	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestSchemaImportsAPI_CrossModuleOnly_ZeroPollutionToModuleDeps(t *testing.T) {
	db := testutil.SetupContractDB(t)
	ctx := context.Background()

	prod := models.PlatformArchElement{Identifier: "M66_SI_PROD", NameCn: "模型引用产品", NameEn: "M66_SI_PROD", Type: models.ArchElemTypeProduct}
	mustCreate(t, db, &prod)
	sub1 := seedTestSubsystem(t, db, prod.ID, "SI_SUB1", "子系统1", nil, nil)
	sub2 := seedTestSubsystem(t, db, prod.ID, "SI_SUB2", "子系统2", nil, nil)

	modA := models.PlatformArchElement{Identifier: "SI_MOD_A", NameCn: "订单模块", NameEn: "SI_MOD_A", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub1.ID)}
	modB := models.PlatformArchElement{Identifier: "SI_MOD_B", NameCn: "账务模块", NameEn: "SI_MOD_B", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub2.ID)}
	modLib := models.PlatformArchElement{Identifier: "SI_MOD_LIB", NameCn: "基础模型库", NameEn: "SI_MOD_LIB", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub1.ID)}
	mustCreate(t, db, &modA)
	mustCreate(t, db, &modB)
	mustCreate(t, db, &modLib)
	mustCreate(t, db, &models.ArchProfile{
		ProductID: prod.ID, ArchElementID: modLib.ID, ElementType: models.ArchElemTypeModule,
		ModuleKind: models.ModuleKindContractLib, Status: models.ArchProfileStatusActive,
	})

	verPool := testutil.EnsureDefaultVersion(t, db, prod.ID)
	gr := models.GitRepo{ProductID: &prod.ID, VersionID: verPool.ID, PlatformRepoID: 9601, Name: "si-repo", SubsystemElementID: models.UintPtr(sub1.ID)}
	mustCreate(t, db, &gr)
	bdBiz := models.GitProtoBundle{ProductID: prod.ID, VersionID: verPool.ID, GitRepoID: gr.ID, BundleName: "biz", TargetSchemaName: "si-biz", Category: models.ProtoCategoryBusiness}
	bdBase := models.GitProtoBundle{ProductID: prod.ID, VersionID: verPool.ID, GitRepoID: gr.ID, BundleName: "base", TargetSchemaName: "si-base", Category: models.ProtoCategoryBaseLib}
	mustCreate(t, db, &bdBiz)
	mustCreate(t, db, &bdBase)

	// 目标文件：modB 的 types.proto、modA 的内部自引 self.proto、modLib 的 common.proto，以及外部副本 copy.proto（应被忽略）
	files := []models.ProtoFile{
		{
			GitRepoID: gr.ID, BundleID: bdBiz.ID, TargetSchemaName: bdBiz.TargetSchemaName,
			FilePath: "services/a/order.proto", CleanRelPath: "services/a/order.proto",
			ImportsJSON:             datatypes.JSON(`["services/b/types.proto","services/a/self.proto","base/common.proto","services/copy/ignored.proto"]`),
			OwnerElementID:          models.UintPtr(modA.ID),
			OwnerSubsystemElementID: models.UintPtr(sub1.ID),
			OwnerMatchStatus:        models.OwnerMatchStatusMatchedExact,
		},
		{
			GitRepoID: gr.ID, BundleID: bdBiz.ID, TargetSchemaName: bdBiz.TargetSchemaName,
			FilePath: "services/a/self.proto", CleanRelPath: "services/a/self.proto",
			OwnerElementID:          models.UintPtr(modA.ID),
			OwnerSubsystemElementID: models.UintPtr(sub1.ID),
			OwnerMatchStatus:        models.OwnerMatchStatusMatchedExact,
		},
		{
			GitRepoID: gr.ID, BundleID: bdBiz.ID, TargetSchemaName: bdBiz.TargetSchemaName,
			FilePath: "services/b/types.proto", CleanRelPath: "services/b/types.proto",
			OwnerElementID:          models.UintPtr(modB.ID),
			OwnerSubsystemElementID: models.UintPtr(sub2.ID),
			OwnerMatchStatus:        models.OwnerMatchStatusMatchedExact,
		},
		{
			GitRepoID: gr.ID, BundleID: bdBase.ID, TargetSchemaName: bdBase.TargetSchemaName,
			FilePath: "base/common.proto", CleanRelPath: "base/common.proto",
			OwnerElementID:          models.UintPtr(modLib.ID),
			OwnerSubsystemElementID: models.UintPtr(sub1.ID),
			OwnerMatchStatus:        models.OwnerMatchStatusMatchedExact,
		},
		{
			GitRepoID: gr.ID, BundleID: bdBiz.ID, TargetSchemaName: bdBiz.TargetSchemaName,
			FilePath: "services/copy/ignored.proto", CleanRelPath: "services/copy/ignored.proto",
			IsExternalCopy:          true,
			OwnerElementID:          models.UintPtr(modB.ID),
			OwnerSubsystemElementID: models.UintPtr(sub2.ID),
			OwnerMatchStatus:        models.OwnerMatchStatusMatchedExact,
		},
	}
	for i := range files {
		mustCreate(t, db, &files[i])
	}

	// 1. 默认 include_base_lib=false：仅输出 modA -> modB，排除同模块自引、BASE_LIB/CONTRACT_LIB 与外部副本
	respDefault, err := BuildSchemaImportGraph(ctx, db, prod.ID, 0, false)
	if err != nil {
		t.Fatalf("BuildSchemaImportGraph default failed: %v", err)
	}
	if respDefault.Summary.EdgeCount != 1 || len(respDefault.Edges) != 1 {
		t.Fatalf("expected 1 cross-module edge (modA->modB), got %+v", respDefault)
	}
	edge := respDefault.Edges[0]
	if edge.SourceModuleID != modA.ID || edge.TargetModuleID != modB.ID || edge.FileCount != 1 {
		t.Fatalf("unexpected schema import edge: %+v", edge)
	}
	if len(edge.ImportPaths) != 1 || edge.ImportPaths[0] != "services/b/types.proto" {
		t.Fatalf("unexpected import paths: %+v", edge.ImportPaths)
	}

	// 2. include_base_lib=true：同时包含 modA -> modLib
	respWithBase, err := BuildSchemaImportGraph(ctx, db, prod.ID, 0, true)
	if err != nil {
		t.Fatalf("BuildSchemaImportGraph include_base_lib=true failed: %v", err)
	}
	if respWithBase.Summary.EdgeCount != 2 || len(respWithBase.Edges) != 2 {
		t.Fatalf("expected 2 edges with include_base_lib=true, got %+v", respWithBase)
	}

	// 3. subsystem_id 过滤
	respSub2, err := BuildSchemaImportGraph(ctx, db, prod.ID, sub2.ID, true)
	if err != nil || respSub2.Summary.EdgeCount != 1 || respSub2.Edges[0].TargetModuleID != modB.ID {
		t.Fatalf("expected subsystem filter sub2 to keep only modA->modB edge, got %+v err=%v", respSub2, err)
	}

	// 4. 严禁写入 contract_module_dependencies
	var depCnt int64
	db.Model(&models.ModuleDependency{}).Where("product_id = ?", prod.ID).Count(&depCnt)
	if depCnt != 0 {
		t.Fatalf("SCHEMA_IMPORT must NEVER pollute contract_module_dependencies, got %d", depCnt)
	}
}
