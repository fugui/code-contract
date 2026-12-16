package models_test

import (
	"testing"
	"time"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestPlatformArchElement_ReadOnlyAndResolveProductID(t *testing.T) {
	db := testdb.SetupIsolatedDBWithInit(t, config.ServiceName, "contract_full_schema_v2", models.SetupWithDB)
	models.DB = db

	// 1. 验证 PlatformArchElement 不在 OwnModels 中，但在 SharedModels 中
	for _, m := range models.OwnModels() {
		if _, ok := m.(*models.PlatformArchElement); ok {
			t.Fatal("OwnModels 严禁包含 PlatformArchElement")
		}
	}
	foundShared := false
	for _, m := range models.SharedModels() {
		if _, ok := m.(*models.PlatformArchElement); ok {
			foundShared = true
			break
		}
	}
	if !foundShared {
		t.Fatal("SharedModels 必须包含 PlatformArchElement 以支撑单测隔离库")
	}

	// 2. 验证四级树及直挂 subsystem->module 的产品归属回溯
	treeA, err := models.SeedTestProductTree(db, "PROD_A", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree A 失败: %v", err)
	}
	subID := treeA.Subsystem.ID
	directMod := models.PlatformArchElement{
		Identifier: "PROD_A_DIRECT_MOD",
		NameCn:     "直挂模块",
		NameEn:     "Direct Module",
		Type:       models.ArchElemTypeModule,
		ParentID:   &subID,
	}
	if err := db.Create(&directMod).Error; err != nil {
		t.Fatalf("创建直挂模块失败: %v", err)
	}

	for _, id := range []uint{treeA.Product.ID, treeA.Subsystem.ID, treeA.Group.ID, treeA.Module.ID, directMod.ID} {
		pid, rErr := models.ResolveElementProductID(db, id)
		if rErr != nil {
			t.Fatalf("ResolveElementProductID(%d) 失败: %v", id, rErr)
		}
		if pid != treeA.Product.ID {
			t.Fatalf("ResolveElementProductID(%d) = %d, want %d", id, pid, treeA.Product.ID)
		}
	}

	// 3. LoadProductArchElements 仅返回所属产品树
	treeB, err := models.SeedTestProductTree(db, "PROD_B", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree B 失败: %v", err)
	}
	elemsA, err := models.LoadProductArchElements(db, treeA.Product.ID)
	if err != nil {
		t.Fatalf("LoadProductArchElements 失败: %v", err)
	}
	if len(elemsA) != 5 {
		t.Fatalf("PROD_A 子树节点数 = %d, want 5", len(elemsA))
	}
	for _, el := range elemsA {
		if el.ID == treeB.Product.ID || el.ID == treeB.Module.ID {
			t.Fatalf("LoadProductArchElements(PROD_A) 泄漏了 PROD_B 节点 #%d", el.ID)
		}
	}
}

func TestProductIsolation_MultiProductSameNamesAndUniqueIndexes(t *testing.T) {
	db := testdb.SetupIsolatedDBWithInit(t, config.ServiceName, "contract_full_schema_v2", models.SetupWithDB)
	models.DB = db

	treeA, err := models.SeedTestProductTree(db, "PROD_A", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree A 失败: %v", err)
	}
	treeB, err := models.SeedTestProductTree(db, "PROD_B", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree B 失败: %v", err)
	}
	pA, pB := treeA.Product.ID, treeB.Product.ID

	// 1. 同名 Agent（不同 Endpoint）在不同产品可并存，同产品重名拦截
	if err := db.Create(&models.Agent{ProductID: pA, Name: "shared-agent", Endpoint: "127.0.0.1:9001"}).Error; err != nil {
		t.Fatalf("创建产品 A Agent 失败: %v", err)
	}
	if err := db.Create(&models.Agent{ProductID: pB, Name: "shared-agent", Endpoint: "127.0.0.1:9002"}).Error; err != nil {
		t.Fatalf("跨产品创建同名 Agent 失败: %v", err)
	}
	if err := db.Create(&models.Agent{ProductID: pA, Name: "shared-agent", Endpoint: "127.0.0.1:9003"}).Error; err == nil {
		t.Fatal("同产品同名 Agent 应当被唯一索引拦截")
	}

	// 2. 同名 ArchProcessGroup 与 ArchProcess 在不同产品可并存
	pgA := models.ArchProcessGroup{ProductID: pA, Code: "CORE_GRP", Name: "核心进程组"}
	pgB := models.ArchProcessGroup{ProductID: pB, Code: "CORE_GRP", Name: "核心进程组"}
	if err := db.Create(&pgA).Error; err != nil {
		t.Fatalf("创建产品 A 进程组失败: %v", err)
	}
	if err := db.Create(&pgB).Error; err != nil {
		t.Fatalf("跨产品创建同名进程组失败: %v", err)
	}
	if err := db.Create(&models.ArchProcess{ProductID: pA, GroupID: models.Uint64Ptr(pgA.ID), Code: "sut-order", Name: "订单进程"}).Error; err != nil {
		t.Fatalf("创建产品 A ArchProcess 失败: %v", err)
	}
	if err := db.Create(&models.ArchProcess{ProductID: pB, GroupID: models.Uint64Ptr(pgB.ID), Code: "sut-order", Name: "订单进程"}).Error; err != nil {
		t.Fatalf("跨产品创建同名 ArchProcess 失败: %v", err)
	}

	// 3. 同名 ModuleService（独占）在不同产品可并存
	if err := db.Create(&models.ModuleService{ProductID: pA, ServiceName: "OrderService-OrderService", Source: models.ServiceSourceCSGDiscovered}).Error; err != nil {
		t.Fatalf("创建产品 A ModuleService 失败: %v", err)
	}
	if err := db.Create(&models.ModuleService{ProductID: pB, ServiceName: "OrderService-OrderService", Source: models.ServiceSourceCSGDiscovered}).Error; err != nil {
		t.Fatalf("跨产品创建同名 ModuleService 失败: %v", err)
	}
	if err := db.Create(&models.ModuleService{ProductID: pA, ServiceName: "OrderService-OrderService", Source: models.ServiceSourceCSGDiscovered}).Error; err == nil {
		t.Fatal("同产品同名独占 ModuleService 应当被唯一索引拦截")
	}

	// 4. 同名激活 ProtoSchema 与 ProtoOperation 在不同产品可并存
	verA, err := models.ResolveProductVersion(db, pA, 0, true)
	if err != nil {
		t.Fatalf("初始化产品 A 默认版本失败: %v", err)
	}
	verB, err := models.ResolveProductVersion(db, pB, 0, true)
	if err != nil {
		t.Fatalf("初始化产品 B 默认版本失败: %v", err)
	}
	scA := models.ProtoSchema{ProductID: pA, VersionID: verA.ID, Name: "order.pb", Version: 1, FileName: "order.pb", FileSHA256: "aaa", FileSize: 10, DescriptorBytes: []byte("pb"), IsActive: true}
	scB := models.ProtoSchema{ProductID: pB, VersionID: verB.ID, Name: "order.pb", Version: 1, FileName: "order.pb", FileSHA256: "bbb", FileSize: 10, DescriptorBytes: []byte("pb"), IsActive: true}
	if err := db.Create(&scA).Error; err != nil {
		t.Fatalf("创建产品 A ProtoSchema 失败: %v", err)
	}
	if err := db.Create(&scB).Error; err != nil {
		t.Fatalf("跨产品创建同名 ProtoSchema 失败: %v", err)
	}
	opA := models.ProtoOperation{ProductID: pA, VersionID: verA.ID, SchemaID: scA.ID, ProtoFile: "o.proto", ProtoPackage: "order", ProtoService: "OrderSvc", ServiceName: "order.OrderSvc", Operation: "Create", ReqMessageFullName: "order.Req", RspMessageFullName: "order.Rsp", IsActive: true}
	opB := models.ProtoOperation{ProductID: pB, VersionID: verB.ID, SchemaID: scB.ID, ProtoFile: "o.proto", ProtoPackage: "order", ProtoService: "OrderSvc", ServiceName: "order.OrderSvc", Operation: "Create", ReqMessageFullName: "order.Req", RspMessageFullName: "order.Rsp", IsActive: true}
	if err := db.Create(&opA).Error; err != nil {
		t.Fatalf("创建产品 A ProtoOperation 失败: %v", err)
	}
	if err := db.Create(&opB).Error; err != nil {
		t.Fatalf("跨产品创建同名 ProtoOperation 失败: %v", err)
	}

	// 5. 同名 TopologyLayout (SHARED) 与 GoldenSuite 与 GitRepo（含 ProductID=nil）可并存
	if err := db.Create(&models.TopologyLayout{ProductID: pA, Scope: models.ScopeShared, View: "LOGICAL", Name: "基准", FocusScope: "GLOBAL", IsDefault: false}).Error; err != nil {
		t.Fatalf("创建产品 A TopologyLayout 失败: %v", err)
	}
	if err := db.Create(&models.TopologyLayout{ProductID: pB, Scope: models.ScopeShared, View: "LOGICAL", Name: "基准", FocusScope: "GLOBAL", IsDefault: false}).Error; err != nil {
		t.Fatalf("跨产品创建同名 TopologyLayout 失败: %v", err)
	}
	if err := db.Create(&models.GitRepo{ProductID: &pA, VersionID: verA.ID, PlatformRepoID: 101, Name: "common-repo", RepoURL: "https://git.local/a/common.git"}).Error; err != nil {
		t.Fatalf("创建产品 A GitRepo 失败: %v", err)
	}
	if err := db.Create(&models.GitRepo{ProductID: &pB, VersionID: verB.ID, PlatformRepoID: 102, Name: "common-repo", RepoURL: "https://git.local/b/common.git"}).Error; err != nil {
		t.Fatalf("跨产品创建同名 GitRepo 失败: %v", err)
	}
	if err := db.Create(&models.GitRepo{ProductID: nil, PlatformRepoID: 103, Name: "unassigned-repo", RepoURL: "https://git.local/u/unassigned.git"}).Error; err != nil {
		t.Fatalf("创建 UNASSIGNED GitRepo 失败: %v", err)
	}

	// 6. ProductCIToken 单产品唯一性与哈希唯一性
	now := time.Now()
	if err := db.Create(&models.ProductCIToken{ProductID: pA, TokenSHA256: "hash_a", TokenHint: "ctk_****a", RotatedAt: &now}).Error; err != nil {
		t.Fatalf("创建产品 A ProductCIToken 失败: %v", err)
	}
	if err := db.Create(&models.ProductCIToken{ProductID: pB, TokenSHA256: "hash_b", TokenHint: "ctk_****b", RotatedAt: &now}).Error; err != nil {
		t.Fatalf("创建产品 B ProductCIToken 失败: %v", err)
	}
	if err := db.Create(&models.ProductCIToken{ProductID: pA, TokenSHA256: "hash_a2", TokenHint: "ctk_****c"}).Error; err == nil {
		t.Fatal("同一产品重复插入 ProductCIToken 应当被唯一索引拦截")
	}

	// 7. 分区表 RpcRecord 写入 ProductID 成功
	if err := db.Create(&models.RpcRecord{
		CreatedAt:   now,
		ProductID:   pA,
		SessionID:   1,
		SeqNo:       1,
		AgentID:     1,
		ProcessID:   1,
		ConnKey:     "127.0.0.1:1->127.0.0.1:2",
		Direction:   models.RpcDirIngress,
		SrcAddr:     "127.0.0.1:1",
		DstAddr:     "127.0.0.1:2",
		SNO:         models.U64Numeric(1),
		HeadersJSON: datatypes.JSON([]byte("{}")),
		PayloadJSON: datatypes.JSON([]byte("{}")),
	}).Error; err != nil {
		t.Fatalf("写入带 ProductID 的 RpcRecord 失败: %v", err)
	}

	// 8. ADR-36 ArchProfile 懒创建与 ModuleProcessBinding N:M 唯一约束 + 废止旧表清理
	prof, err := models.EnsureArchProfile(db, pA, treeA.Module, 1)
	if err != nil {
		t.Fatalf("EnsureArchProfile 失败: %v", err)
	}
	if prof.ProductID != pA || prof.ArchElementID != treeA.Module.ID || prof.Status != models.ArchProfileStatusActive {
		t.Fatalf("unexpected ArchProfile: %+v", prof)
	}
	var apA models.ArchProcess
	if err := db.Where("product_id = ? AND code = ?", pA, "sut-order").First(&apA).Error; err != nil {
		t.Fatalf("查询 apA 失败: %v", err)
	}
	b1 := models.ModuleProcessBinding{
		ProductID:       pA,
		ModuleElementID: treeA.Module.ID,
		ArchProcessID:   apA.ID,
		BindingSource:   models.BindingSourceManual,
		Confidence:      models.BindingConfidenceHigh,
	}
	if err := db.Create(&b1).Error; err != nil {
		t.Fatalf("创建 ModuleProcessBinding 失败: %v", err)
	}
	bDup := models.ModuleProcessBinding{
		ProductID:       pA,
		ModuleElementID: treeA.Module.ID,
		ArchProcessID:   apA.ID,
		BindingSource:   models.BindingSourceArtifactMatch,
		Confidence:      models.BindingConfidenceHigh,
	}
	if err := db.Create(&bDup).Error; err == nil {
		t.Fatal("重复 (module_element_id, arch_process_id) 绑定应当被唯一索引拦截")
	}
	for _, oldTbl := range []string{"contract_subsystems", "contract_functional_groups", "contract_modules", "contract_mig_backups"} {
		if db.Migrator().HasTable(oldTbl) {
			t.Fatalf("已废止历史表 %s 不应存在", oldTbl)
		}
	}
}
