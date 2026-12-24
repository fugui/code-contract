package topology

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/gorm"
)

func setupIsolatedTopologyDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testutil.SetupContractDB(t)
	return db
}

type testModuleOpts struct {
	OwnerID       *uint
	LayerLevel    *int
	ModuleKind    string
	ArchProcessID *uint64
}

func seedTestProduct(t *testing.T, db *gorm.DB, code string, ownerID ...*uint) models.PlatformArchElement {
	t.Helper()
	var oid *uint
	if len(ownerID) > 0 {
		oid = ownerID[0]
	}
	ident := strings.ToUpper(strings.TrimSpace(code))
	prod := models.PlatformArchElement{
		Identifier: ident,
		NameCn:     ident + " 产品",
		NameEn:     ident,
		Type:       models.ArchElemTypeProduct,
		OwnerID:    oid,
	}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("创建测试产品 %s 失败: %v", ident, err)
	}
	return prod
}

func seedTestSubsystem(t *testing.T, db *gorm.DB, productID uint, code, name string, ownerID *uint, layerLevel *int) models.PlatformArchElement {
	t.Helper()
	ident := strings.ToUpper(strings.TrimSpace(code))
	sub := models.PlatformArchElement{
		Identifier: ident,
		NameCn:     name,
		NameEn:     ident,
		Type:       models.ArchElemTypeSubsystem,
		ParentID:   models.UintPtr(productID),
		OwnerID:    ownerID,
	}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("创建测试子系统 %s 失败: %v", ident, err)
	}
	if layerLevel != nil {
		if _, err := UpsertArchProfile(db, productID, sub.ID, UpsertArchProfileInput{LayerLevel: layerLevel}); err != nil {
			t.Fatalf("设置子系统 %s ArchProfile 失败: %v", ident, err)
		}
	}
	return sub
}

func seedTestGroup(t *testing.T, db *gorm.DB, parentID uint, code, name string, ownerID *uint) models.PlatformArchElement {
	t.Helper()
	ident := strings.ToUpper(strings.TrimSpace(code))
	grp := models.PlatformArchElement{
		Identifier: ident,
		NameCn:     name,
		NameEn:     ident,
		Type:       models.ArchElemTypeGroup,
		ParentID:   models.UintPtr(parentID),
		OwnerID:    ownerID,
	}
	if err := db.Create(&grp).Error; err != nil {
		t.Fatalf("创建测试功能组 %s 失败: %v", ident, err)
	}
	return grp
}

func seedTestBinding(t *testing.T, db *gorm.DB, productID, modElemID uint, archProcID uint64) models.ModuleProcessBinding {
	t.Helper()
	b := models.ModuleProcessBinding{
		ProductID:       productID,
		ModuleElementID: modElemID,
		ArchProcessID:   archProcID,
		BindingSource:   models.BindingSourceManual,
		Confidence:      models.BindingConfidenceHigh,
	}
	if err := db.Create(&b).Error; err != nil {
		t.Fatalf("创建 ModuleProcessBinding(mod=%d, proc=%d) 失败: %v", modElemID, archProcID, err)
	}
	return b
}

func seedTestModule(t *testing.T, db *gorm.DB, productID, parentID uint, code, name string, opts ...testModuleOpts) models.PlatformArchElement {
	t.Helper()
	var opt testModuleOpts
	if len(opts) > 0 {
		opt = opts[0]
	}
	ident := strings.ToUpper(strings.TrimSpace(code))
	mod := models.PlatformArchElement{
		Identifier: ident,
		NameCn:     name,
		NameEn:     ident,
		Type:       models.ArchElemTypeModule,
		ParentID:   models.UintPtr(parentID),
		OwnerID:    opt.OwnerID,
	}
	if err := db.Create(&mod).Error; err != nil {
		t.Fatalf("创建测试模块 %s 失败: %v", ident, err)
	}
	if opt.LayerLevel != nil || opt.ModuleKind != "" {
		in := UpsertArchProfileInput{LayerLevel: opt.LayerLevel}
		if opt.ModuleKind != "" {
			k := opt.ModuleKind
			in.ModuleKind = &k
		}
		if _, err := UpsertArchProfile(db, productID, mod.ID, in); err != nil {
			t.Fatalf("设置模块 %s ArchProfile 失败: %v", ident, err)
		}
	}
	if opt.ArchProcessID != nil {
		seedTestBinding(t, db, productID, mod.ID, *opt.ArchProcessID)
	}
	return mod
}

func TestArchHierarchyReadOnlyTreeAndProfileGovernance(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	prod := seedTestProduct(t, db, "TRADE_PROD")
	sub1 := seedTestSubsystem(t, db, prod.ID, "TRADE_SYS", "交易核心子系统", nil, intPtr(2))
	g1 := seedTestGroup(t, db, sub1.ID, "G1", "一级订单组", nil)
	g2 := seedTestGroup(t, db, g1.ID, "G2", "二级支付组", nil)
	g3 := seedTestGroup(t, db, g2.ID, "G3", "三级清分功能组", nil)
	modNested := seedTestModule(t, db, prod.ID, g3.ID, "MOD_SETTLE", "清分结算模块")
	modDirect := seedTestModule(t, db, prod.ID, sub1.ID, "MOD_DIRECT", "直挂子系统模块")

	tree, err := BuildProductElementsTree(db, prod.ID, "")
	if err != nil {
		t.Fatalf("BuildProductElementsTree 失败: %v", err)
	}
	if tree.SubsystemCount != 1 || tree.ModuleCount != 2 || len(tree.Items) != 1 {
		t.Fatalf("树统计异常: sub=%d mod=%d items=%d", tree.SubsystemCount, tree.ModuleCount, len(tree.Items))
	}
	subNode := tree.Items[0]
	if subNode.ID != sub1.ID || subNode.EffectiveLayer != 2 || len(subNode.Children) != 2 {
		t.Fatalf("子系统节点属性或子节点数异常: %+v", subNode)
	}

	// 验证嵌套模块与直挂模块均继承子系统层 L2
	var foundNested, foundDirect bool
	var walk func(nodes []*ArchElementTreeNode)
	walk = func(nodes []*ArchElementTreeNode) {
		for _, n := range nodes {
			if n.ID == modNested.ID {
				foundNested = true
				if n.EffectiveLayer != 2 || n.SubsystemID != sub1.ID {
					t.Fatalf("嵌套模块有效层或子系统归属异常: %+v", n)
				}
			}
			if n.ID == modDirect.ID {
				foundDirect = true
				if n.EffectiveLayer != 2 || n.SubsystemID != sub1.ID {
					t.Fatalf("直挂模块有效层或子系统归属异常: %+v", n)
				}
			}
			walk(n.Children)
		}
	}
	walk(tree.Items)
	if !foundNested || !foundDirect {
		t.Fatalf("期望在树中同时找到嵌套模块(%v)和直挂模块(%v)", foundNested, foundDirect)
	}

	// 验证关键字搜索保留命中节点及其祖先链路
	filtered, err := BuildProductElementsTree(db, prod.ID, "清分")
	if err != nil {
		t.Fatalf("BuildProductElementsTree search 失败: %v", err)
	}
	if len(filtered.Items) != 1 || len(filtered.Items[0].Children) != 1 {
		t.Fatalf("关键字搜索应仅保留命中分支: %+v", filtered.Items)
	}
}

func TestCleanupModuleContractRefsAndProcessDelete(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	prod := seedTestProduct(t, db, "DEL_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "DEL_SUB", "删除守卫测试子系统", nil, nil)
	parentGrp := seedTestGroup(t, db, sub.ID, "PARENT_GRP", "父功能组", nil)
	childGrp := seedTestGroup(t, db, parentGrp.ID, "CHILD_GRP", "子功能组", nil)
	mod := seedTestModule(t, db, prod.ID, childGrp.ID, "DEL_MOD", "删除守卫测试模块")

	svc, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(mod.ID),
		ServiceName: "dophi.del.v1.DelService",
	})
	if err != nil {
		t.Fatalf("CreateModuleService 失败: %v", err)
	}

	agent := models.Agent{
		ProductID: prod.ID,
		Name:      "del-test-agent",
		Endpoint:  "192.168.56.101:9091",
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOnline,
	}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("创建测试 Agent 失败: %v", err)
	}
	proc, err := CreateProcess(db, ProcessInput{
		AgentID:    agent.ID,
		Name:       "del-proc",
		ListenPort: 19001,
		CmdPattern: "del-proc-bin",
		ModuleIDs:  []uint64{uint64(mod.ID)},
	})
	if err != nil {
		t.Fatalf("CreateProcess 失败: %v", err)
	}

	// 清理模块在 code-contract 侧的契约关联（删除无放置纯手工服务 + N:M 进程绑定，不修改 architecture_elements）
	var cleanRes *CleanupModuleResult
	if err := db.Transaction(func(tx *gorm.DB) error {
		var cErr error
		cleanRes, cErr = CleanupModuleContractRefsTx(tx, prod.ID, mod.ID)
		return cErr
	}); err != nil {
		t.Fatalf("CleanupModuleContractRefsTx 失败: %v", err)
	}
	if cleanRes.DeletedServices != 1 || cleanRes.DeletedBindings != 1 {
		t.Fatalf("清理汇总异常: %+v", cleanRes)
	}
	var svcCheck models.ModuleService
	if err := db.First(&svcCheck, svc.ID).Error; err == nil {
		t.Fatalf("无放置手工服务应已被删除")
	}
	if _, err := DeleteProcess(db, proc.ID); err != nil {
		t.Fatalf("DeleteProcess 失败: %v", err)
	}
}

func TestModuleServiceProvideGlobalUnique(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	prod := seedTestProduct(t, db, "ORDER_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "ORDER_SYS", "订单子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "ORD_GRP", "订单组", nil)

	modA := seedTestModule(t, db, prod.ID, grp.ID, "MOD_A", "订单交易模块A")
	modB := seedTestModule(t, db, prod.ID, grp.ID, "MOD_B", "网关聚合模块B")
	modC := seedTestModule(t, db, prod.ID, grp.ID, "MOD_C", "结算对账模块C")

	// 校验非法服务名（含空格或非法特殊字符）拦截为 400 ErrInvalidServiceNameFormat
	if _, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modA.ID),
		ServiceName: "invalid service with spaces!",
	}); !errors.Is(err, ErrInvalidServiceNameFormat) {
		t.Fatalf("非法字符的服务名期望返回 ErrInvalidServiceNameFormat，实际为: %v", err)
	}

	// 1. 模块 A 声明 PROVIDE dophi.order.v1.TradeService
	svcA, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modA.ID),
		ServiceName: "dophi.order.v1.TradeService",
	})
	if err != nil {
		t.Fatalf("模块 A 声明 PROVIDE 失败: %v", err)
	}

	// 2. 模块 B 与模块 C 声明依赖模块 A 的服务 -> 均成功
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(modB.ID),
		ServiceID:        &svcA.ID,
	}); err != nil {
		t.Fatalf("模块 B 声明依赖模块 A 失败: %v", err)
	}
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(modC.ID),
		ServiceID:        &svcA.ID,
	}); err != nil {
		t.Fatalf("模块 C 声明依赖模块 A 失败: %v", err)
	}

	// 3. 模块 B 尝试声明相同 PROVIDE -> 409 Conflict 并指出已被模块 A 占用
	_, err = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modB.ID),
		ServiceName: "dophi.order.v1.TradeService",
	})
	if !errors.Is(err, ErrDuplicateModuleService) {
		t.Fatalf("重复 PROVIDE 期望返回 ErrDuplicateModuleService，实际为: %v", err)
	}
	var conflictErr *ProvideConflictError
	if !errors.As(err, &conflictErr) {
		t.Fatalf("期望错误类型为 *ProvideConflictError，实际为: %T (%v)", err, err)
	}
	if conflictErr.HolderModuleID != uint64(modA.ID) || conflictErr.HolderModuleCode != "MOD_A" || !strings.Contains(conflictErr.Error(), "MOD_A") {
		t.Fatalf("冲突详情未准确指出占用方模块 A: %+v", conflictErr)
	}
}

func TestModuleDependenciesAndExternalSystem(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	prod := seedTestProduct(t, db, "EXT_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "EXT_SYS", "外部测试子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "EXT_GRP", "功能组", nil)
	mod1 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_1", "模块1")
	mod2 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_2", "模块2")

	svc1, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(mod1.ID),
		ServiceName: "dophi.pay.v1.PayService",
	})
	if err != nil {
		t.Fatalf("CreateModuleService 1 失败: %v", err)
	}

	// 1. 自依赖校验拦截 (模块不能依赖自身)
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(mod1.ID),
		ServiceID:        &svc1.ID,
	}); !errors.Is(err, ErrSelfDependency) {
		t.Fatalf("自循环依赖期望返回 ErrSelfDependency，实际为: %v", err)
	}

	// 2. 正常内部依赖
	dep, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(mod2.ID),
		ServiceID:        &svc1.ID,
		Description:      "调用结算服务",
	})
	if err != nil {
		t.Fatalf("内部依赖创建失败: %v", err)
	}

	// 2.1 查询下游依赖清单验证 (ProviderModule 摘要携带 SubsystemID/SubsystemName)
	deps, err := ListModuleDependencies(db, uint64(mod2.ID))
	if err != nil {
		t.Fatalf("ListModuleDependencies 失败: %v", err)
	}
	if len(deps) != 1 {
		t.Fatalf("预期 1 条依赖，实际: %d", len(deps))
	}
	if deps[0].ProviderModule == nil || deps[0].ProviderModule.ID != mod1.ID {
		t.Fatalf("预期 ProviderModule 正确填充，实际: %+v", deps[0].ProviderModule)
	}
	if deps[0].ProviderModule.SubsystemID != sub.ID {
		t.Fatalf("预期 ProviderModule.SubsystemID=%d，实际: %+v", sub.ID, deps[0].ProviderModule)
	}

	// 2.2 验证供给方查询时下游依赖详情丰富性
	svcs, err := ListModuleServices(db, uint64(mod1.ID))
	if err != nil {
		t.Fatalf("ListModuleServices 失败: %v", err)
	}
	if len(svcs) != 1 || svcs[0].DownstreamCount != 1 {
		t.Fatalf("预期 1 个供给服务且 downstream_count=1，实际: %+v", svcs)
	}
	if len(svcs[0].DownstreamModules) != 1 || len(svcs[0].DownstreamConsumers) != 1 {
		t.Fatalf("预期 downstream_modules 和 downstream_consumers 长度为 1，实际: %+v", svcs[0])
	}
	if svcs[0].DownstreamConsumers[0].ModuleID != uint64(mod2.ID) || svcs[0].DownstreamConsumers[0].ModuleName != mod2.DisplayName() {
		t.Fatalf("预期下游消费者包含 mod2，实际: %+v", svcs[0].DownstreamConsumers[0])
	}

	// 3. 重复依赖拦截
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(mod2.ID),
		ServiceID:        &svc1.ID,
	}); !errors.Is(err, ErrDuplicateDependency) {
		t.Fatalf("重复依赖期望返回 ErrDuplicateDependency，实际为: %v", err)
	}

	// 4. 删除被依赖的 Service 应当被拦截 (ErrServiceHasDependencies)
	if _, err := DeleteModuleService(db, svc1.ID); !errors.Is(err, ErrServiceHasDependencies) {
		t.Fatalf("删除正被依赖的 Service 期望返回 ErrServiceHasDependencies，实际为: %v", err)
	}

	// 5. 解除依赖后再删除 Service -> 成功
	if _, err := DeleteModuleDependency(db, dep.ID); err != nil {
		t.Fatalf("DeleteModuleDependency 失败: %v", err)
	}
	if _, err := DeleteModuleService(db, svc1.ID); err != nil {
		t.Fatalf("解除依赖后删除 Service 失败: %v", err)
	}

	// 6. 外部第三方系统依赖支持
	extDep, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(mod1.ID),
		IsExternal:       true,
		ExternalSystem:   "WeChatPay",
		ExternalService:  "UnifiedOrderService",
		Description:      "微信统一下单",
	})
	if err != nil {
		t.Fatalf("外部服务依赖创建失败: %v", err)
	}
	if !extDep.IsExternal || extDep.ExternalSystem != "WeChatPay" {
		t.Fatalf("外部依赖入库属性不符: %+v", extDep)
	}
}

func TestProcessModuleBindingPublicVsPrivate(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	alice := models.User{
		Username: "alice",
		Email:    "alice@example.com",
		Name:     "Alice",
		Password: "hashed-password",
		IsActive: true,
	}
	if err := db.Create(&alice).Error; err != nil {
		t.Fatalf("创建用户 Alice 失败: %v", err)
	}

	prod := seedTestProduct(t, db, "PAY_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "PAY_SYS", "支付子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "PAY_GRP", "支付组", nil)
	mod1 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_1", "核心支付模块1")
	mod2 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_2", "辅助风控模块2")

	sharedAgent1 := models.Agent{ProductID: prod.ID, Name: "shared-agent-1", Endpoint: "192.168.56.21:9091", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	sharedAgent2 := models.Agent{ProductID: prod.ID, Name: "shared-agent-2", Endpoint: "192.168.56.22:9091", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	privAgent := models.Agent{ProductID: prod.ID, Name: "alice-priv-agent", Endpoint: "192.168.56.99:9091", Scope: models.ScopePrivate, OwnerID: &alice.ID, Status: models.AgentStatusOnline}
	if err := db.Create(&sharedAgent1).Error; err != nil {
		t.Fatalf("创建 sharedAgent1 失败: %v", err)
	}
	if err := db.Create(&sharedAgent2).Error; err != nil {
		t.Fatalf("创建 sharedAgent2 失败: %v", err)
	}
	if err := db.Create(&privAgent).Error; err != nil {
		t.Fatalf("创建 privAgent 失败: %v", err)
	}

	// 1. 在 SHARED Agent 下创建 Proc_A 绑定 Mod_1
	procA, err := CreateProcess(db, ProcessInput{
		AgentID:    sharedAgent1.ID,
		Name:       "Proc_A",
		ListenPort: 9101,
		CmdPattern: "./bin/proc_a",
		ModuleIDs:  []uint64{uint64(mod1.ID)},
	})
	if err != nil {
		t.Fatalf("创建 SHARED Proc_A 失败: %v", err)
	}

	// 同一 Agent 下再建同端口进程 -> 409
	if _, err := CreateProcess(db, ProcessInput{
		AgentID:    sharedAgent1.ID,
		Name:       "Proc_DupPort",
		ListenPort: 9101,
		CmdPattern: "./bin/proc_dup",
		ModuleIDs:  []uint64{uint64(mod2.ID)},
	}); !errors.Is(err, ErrDuplicateProcessPort) {
		t.Fatalf("同 Agent 端口重复期望返回 ErrDuplicateProcessPort，实际为: %v", err)
	}

	// 检查全局 ModuleProcessBinding 指向 Proc_A.ArchProcessID
	var binds []models.ModuleProcessBinding
	if err := db.Where("module_element_id = ?", mod1.ID).Find(&binds).Error; err != nil {
		t.Fatalf("查询 Mod_1 绑定失败: %v", err)
	}
	if len(binds) != 1 || binds[0].ArchProcessID != procA.ArchProcessID {
		t.Fatalf("期望 Mod_1 绑定 ArchProcessID == %d，实际为 %+v", procA.ArchProcessID, binds)
	}

	// 2. 另一套公共环境 sharedAgent2 同样 1:1 挂载 Proc_A -> 允许并存
	procA2, err := CreateProcess(db, ProcessInput{
		AgentID:       sharedAgent2.ID,
		ArchProcessID: procA.ArchProcessID,
		Name:          "Proc_A",
		ListenPort:    9101,
	})
	if err != nil {
		t.Fatalf("多 SHARED 环境 1:1 挂载 Proc_A 应该成功，但报错: %v", err)
	}
	if procA2.ArchProcessID != procA.ArchProcessID {
		t.Fatalf("期望两套环境指向同一架构进程蓝图")
	}

	// 3. 普通用户 Alice 在本人 PRIVATE Agent 下同样挂载同一架构进程 -> 成功且不污染全局绑定
	privProcA, err := CreateProcess(db, ProcessInput{
		AgentID:       privAgent.ID,
		ArchProcessID: procA.ArchProcessID,
		Name:          "PrivProc_A",
		ListenPort:    19101,
		CmdPattern:    "./bin/local_proc_a",
		OperatorID:    alice.ID,
	})
	if err != nil {
		t.Fatalf("创建 PRIVATE PrivProc_A 失败: %v", err)
	}

	var bindsAfter []models.ModuleProcessBinding
	if err := db.Where("module_element_id = ?", mod1.ID).Find(&bindsAfter).Error; err != nil {
		t.Fatalf("重新查询 Mod_1 绑定失败: %v", err)
	}
	if len(bindsAfter) != 1 || bindsAfter[0].ArchProcessID != procA.ArchProcessID {
		t.Fatalf("全局 Mod_1 绑定被污染: 期望保持 %d，实际变为 %+v", procA.ArchProcessID, bindsAfter)
	}

	// 同一 PRIVATE Agent 内重复挂载同一架构进程 -> 触发单机 1:1 唯一约束
	if _, err := CreateProcess(db, ProcessInput{
		AgentID:       privAgent.ID,
		ArchProcessID: procA.ArchProcessID,
		Name:          "PrivProc_B",
		ListenPort:    19102,
	}); err == nil {
		t.Fatalf("同一 Agent 下重复挂载同一架构进程期望报错，实际成功")
	}
	_ = privProcA
}

func TestBuildStaticTopologyLogicalAndPhysical(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	bob := models.User{
		Username: "bob",
		Email:    "bob@example.com",
		Name:     "Bob",
		Password: "hashed-password",
		IsActive: true,
	}
	if err := db.Create(&bob).Error; err != nil {
		t.Fatalf("创建用户 Bob 失败: %v", err)
	}

	prod := seedTestProduct(t, db, "TOPO_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "TOPO_SYS", "拓扑测试子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "TOPO_GRP", "拓扑组", nil)

	mod1 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_1", "入口模块1")
	mod2 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_2", "同进程风控模块2")
	mod3 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_3", "跨进程库存模块3")

	svc2, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID: uint64(mod2.ID), ServiceName: "dophi.risk.RiskSvc",
	})
	if err != nil {
		t.Fatalf("Mod_2 PROVIDE 失败: %v", err)
	}
	svc3, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID: uint64(mod3.ID), ServiceName: "dophi.stock.StockSvc",
	})
	if err != nil {
		t.Fatalf("Mod_3 PROVIDE 失败: %v", err)
	}
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(mod1.ID), ServiceID: &svc2.ID,
	}); err != nil {
		t.Fatalf("Mod_1 DEPEND Mod_2 失败: %v", err)
	}
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(mod1.ID), ServiceID: &svc3.ID,
	}); err != nil {
		t.Fatalf("Mod_1 DEPEND Mod_3 失败: %v", err)
	}
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(mod3.ID), IsExternal: true,
		ExternalSystem: "BankGateway", ExternalService: "ext.bank-UnknownSvc",
	}); err != nil {
		t.Fatalf("Mod_3 DEPEND UnknownSvc 失败: %v", err)
	}

	sharedAgent := models.Agent{ProductID: prod.ID, Name: "topo-shared-agent", Endpoint: "192.168.56.31:9091", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	privAgent := models.Agent{ProductID: prod.ID, Name: "topo-bob-priv-agent", Endpoint: "192.168.56.88:9091", Scope: models.ScopePrivate, OwnerID: &bob.ID, Status: models.AgentStatusOnline}
	if err := db.Create(&sharedAgent).Error; err != nil {
		t.Fatalf("创建 sharedAgent 失败: %v", err)
	}
	if err := db.Create(&privAgent).Error; err != nil {
		t.Fatalf("创建 privAgent 失败: %v", err)
	}

	proc1, err := CreateProcess(db, ProcessInput{
		AgentID:          sharedAgent.ID,
		Name:             "SharedProc_1",
		ListenPort:       9201,
		CmdPattern:       "./bin/proc1",
		ModuleIDs:        []uint64{uint64(mod1.ID), uint64(mod2.ID)},
		ExtraDownstreams: []string{"10.10.0.5:8800"},
	})
	if err != nil {
		t.Fatalf("创建 SharedProc_1 失败: %v", err)
	}
	proc2, err := CreateProcess(db, ProcessInput{
		AgentID:    sharedAgent.ID,
		Name:       "SharedProc_2",
		ListenPort: 9202,
		CmdPattern: "./bin/proc2",
		ModuleIDs:  []uint64{uint64(mod3.ID)},
	})
	if err != nil {
		t.Fatalf("创建 SharedProc_2 失败: %v", err)
	}

	// 在 Bob 私有 Agent 下创建私有进程，验证不会混入公共基线拓扑
	privProc, err := CreateProcess(db, ProcessInput{
		AgentID:    privAgent.ID,
		Name:       "BobPrivProc",
		ListenPort: 19201,
		CmdPattern: "./bin/bob_proc",
		ModuleIDs:  []uint64{uint64(mod1.ID), uint64(mod3.ID)},
	})
	if err != nil {
		t.Fatalf("创建 BobPrivProc 失败: %v", err)
	}

	// 1. 校验非法视角参数
	if _, err := BuildStaticTopology(db, "INVALID_VIEW", nil, prod.ID); !errors.Is(err, ErrInvalidTopologyView) {
		t.Fatalf("非法视角参数期望返回 ErrInvalidTopologyView，实际为: %v", err)
	}

	// 2. 校验 LOGICAL 逻辑拓扑
	logical, err := BuildStaticTopology(db, TopologyViewLogical, models.Uint64Ptr(uint64(sub.ID)), prod.ID)
	if err != nil {
		t.Fatalf("BuildStaticTopology LOGICAL 失败: %v", err)
	}
	if len(logical.Edges) != 3 {
		t.Fatalf("LOGICAL 拓扑期望 3 条边，实际为 %d: %+v", len(logical.Edges), logical.Edges)
	}

	edgeKinds := make(map[string]StaticTopologyEdge)
	for _, e := range logical.Edges {
		edgeKinds[e.Kind] = e
	}
	intra, ok := edgeKinds[EdgeKindIntraProcess]
	if !ok || intra.SrcModuleID != uint64(mod1.ID) || intra.DstModuleID == nil || *intra.DstModuleID != uint64(mod2.ID) {
		t.Fatalf("INTRA_PROCESS 边推导错误: %+v", intra)
	}
	cross, ok := edgeKinds[EdgeKindCrossProcess]
	if !ok || cross.SrcModuleID != uint64(mod1.ID) || cross.DstModuleID == nil || *cross.DstModuleID != uint64(mod3.ID) {
		t.Fatalf("CROSS_PROCESS 边推导错误: %+v", cross)
	}
	ext, ok := edgeKinds[EdgeKindExternalUnregistered]
	if !ok || ext.SrcModuleID != uint64(mod3.ID) || ext.TargetNodeID != VirtualExternalNodeID || ext.DstModuleID != nil {
		t.Fatalf("EXTERNAL_UNREGISTERED 边推导错误: %+v", ext)
	}

	// 3. 校验 PHYSICAL 物理拓扑：仅含 SHARED Agent 与 SHARED 进程，严禁混入私有 Agent/进程
	physical, err := BuildStaticTopology(db, TopologyViewPhysical, nil, prod.ID)
	if err != nil {
		t.Fatalf("BuildStaticTopology PHYSICAL 失败: %v", err)
	}
	hasSharedAgent := false
	hasExternalNode := false
	for _, n := range physical.Nodes {
		if n.NodeType == "AGENT" && n.EntityID == privAgent.ID {
			t.Fatalf("私有 Agent [%d] 严禁混入公共 PHYSICAL 静态拓扑节点！", privAgent.ID)
		}
		if n.NodeType == "PROCESS" && n.EntityID == privProc.ID {
			t.Fatalf("私有进程 [%d] 严禁混入公共 PHYSICAL 静态拓扑节点！", privProc.ID)
		}
		if n.NodeType == "AGENT" && n.EntityID == sharedAgent.ID {
			hasSharedAgent = true
		}
		if n.ID == VirtualExternalNodeID {
			hasExternalNode = true
		}
	}
	if !hasSharedAgent || !hasExternalNode {
		t.Fatalf("PHYSICAL 拓扑缺少 SHARED Agent 节点 (%v) 或外部虚拟占位节点 (%v)", hasSharedAgent, hasExternalNode)
	}

	// 4. 校验 CompileProcessDownstreams 自动推导下游端点（含同机 127.0.0.1 回环别名与 ExtraDownstreams）
	downstreams, err := CompileProcessDownstreams(db, proc1.ID, []uint64{proc1.ID, proc2.ID}, nil)
	if err != nil {
		t.Fatalf("CompileProcessDownstreams 失败: %v", err)
	}
	dsMap := make(map[string]bool)
	for _, ep := range downstreams {
		dsMap[fmt.Sprintf("%s:%d", ep.IP, ep.Port)] = true
	}
	for _, expectedEP := range []string{"192.168.56.31:9202", "127.0.0.1:9202", "10.10.0.5:8800"} {
		if !dsMap[expectedEP] {
			t.Fatalf("CompileProcessDownstreams 缺失期望下游端点 %s，实际列表: %+v", expectedEP, downstreams)
		}
	}
	if dsMap["192.168.56.31:9201"] || dsMap["127.0.0.1:9201"] {
		t.Fatalf("CompileProcessDownstreams 不应包含进程自身监听端口: %+v", downstreams)
	}
}

func TestListClaimableProtoServices(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	prod := seedTestProduct(t, db, "CLAIMABLE_PROD")

	// 1. 无已激活 Schema 时，返回空切片
	emptyItems, err := ListClaimableProtoServices(db, prod.ID)
	if err != nil {
		t.Fatalf("ListClaimableProtoServices 失败: %v", err)
	}
	if len(emptyItems) != 0 {
		t.Fatalf("期望返回 0 条，实际为 %d", len(emptyItems))
	}

	// 2. 插入测试数据：1 个已激活 Schema + 1 个未激活 Schema
	verPool := testutil.EnsureDefaultVersion(t, db, prod.ID)
	activeSchema := models.ProtoSchema{
		ProductID:       prod.ID,
		VersionID:       verPool.ID,
		Name:            "order_trade",
		Version:         1,
		FileName:        "order.pb",
		FileSHA256:      "sha256_active",
		FileSize:        1024,
		DescriptorBytes: []byte{0x08, 0x01},
		IsActive:        true,
	}
	if err := db.Create(&activeSchema).Error; err != nil {
		t.Fatalf("创建 activeSchema 失败: %v", err)
	}

	inactiveSchema := models.ProtoSchema{
		ProductID:       prod.ID,
		VersionID:       verPool.ID,
		Name:            "legacy_service",
		Version:         1,
		FileName:        "legacy.pb",
		FileSHA256:      "sha256_inactive",
		FileSize:        1024,
		DescriptorBytes: []byte{0x08, 0x02},
		IsActive:        false,
	}
	if err := db.Create(&inactiveSchema).Error; err != nil {
		t.Fatalf("创建 inactiveSchema 失败: %v", err)
	}

	ops := []models.ProtoOperation{
		{
			ProductID:          prod.ID,
			VersionID:          verPool.ID,
			SchemaID:           activeSchema.ID,
			ProtoFile:          "order.proto",
			ProtoPackage:       "dophi.order.v1",
			ProtoService:       "TradeService",
			ServiceName:        "dophi.order.v1.TradeService",
			Operation:          "CreateOrder",
			ReqMessageFullName: "dophi.order.v1.CreateOrderReq",
			RspMessageFullName: "dophi.order.v1.CreateOrderRsp",
			IsActive:           true,
		},
		{
			ProductID:          prod.ID,
			VersionID:          verPool.ID,
			SchemaID:           activeSchema.ID,
			ProtoFile:          "order.proto",
			ProtoPackage:       "dophi.order.v1",
			ProtoService:       "TradeService",
			ServiceName:        "dophi.order.v1.TradeService",
			Operation:          "CancelOrder",
			ReqMessageFullName: "dophi.order.v1.CancelOrderReq",
			RspMessageFullName: "dophi.order.v1.CancelOrderRsp",
			IsActive:           true,
		},
		{
			ProductID:          prod.ID,
			VersionID:          verPool.ID,
			SchemaID:           activeSchema.ID,
			ProtoFile:          "user.proto",
			ProtoPackage:       "dophi.user.v1",
			ProtoService:       "UserService",
			ServiceName:        "dophi.user.v1.UserService",
			Operation:          "GetUser",
			ReqMessageFullName: "dophi.user.v1.GetUserReq",
			RspMessageFullName: "dophi.user.v1.GetUserRsp",
			IsActive:           true,
		},
		{
			ProductID:          prod.ID,
			VersionID:          verPool.ID,
			SchemaID:           inactiveSchema.ID,
			ProtoFile:          "legacy.proto",
			ProtoPackage:       "dophi.legacy.v1",
			ProtoService:       "LegacyService",
			ServiceName:        "dophi.legacy.v1.LegacyService",
			Operation:          "OldMethod",
			ReqMessageFullName: "dophi.legacy.v1.OldMethodReq",
			RspMessageFullName: "dophi.legacy.v1.OldMethodRsp",
			IsActive:           false,
		},
	}
	if err := db.Create(&ops).Error; err != nil {
		t.Fatalf("创建 ProtoOperation 失败: %v", err)
	}

	// 3. 查询可认领服务列表（此时均未被认领）
	items, err := ListClaimableProtoServices(db, prod.ID)
	if err != nil {
		t.Fatalf("ListClaimableProtoServices 失败: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("期望聚合出 2 个可认领服务，实际为 %d", len(items))
	}

	tradeSvc := items[0]
	if tradeSvc.ServiceName != "dophi.order.v1.TradeService" {
		tradeSvc = items[1]
	}
	if tradeSvc.ServiceName != "dophi.order.v1.TradeService" || tradeSvc.OperationCount != 2 || len(tradeSvc.Operations) != 2 {
		t.Fatalf("TradeService 聚合信息不正确: %+v", tradeSvc)
	}
	if tradeSvc.IsClaimed || tradeSvc.ClaimedByModule != nil {
		t.Fatalf("未被认领的服务 IsClaimed 应为 false 且 ClaimedByModule 为 nil")
	}

	// 4. 创建子系统、功能组与模块，认领 dophi.order.v1.TradeService
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_ORDER", "订单子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "GRP_CORE", "核心组", nil)
	mod := seedTestModule(t, db, prod.ID, grp.ID, "MOD_ORDER_CORE", "订单核心模块")

	_, err = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(mod.ID),
		ServiceName: "dophi.order.v1.TradeService",
	})
	if err != nil {
		t.Fatalf("CreateModuleService 认领失败: %v", err)
	}

	// 5. 再次查询，验证 dophi.order.v1.TradeService 已被认领
	itemsAfter, err := ListClaimableProtoServices(db, prod.ID)
	if err != nil {
		t.Fatalf("ListClaimableProtoServices 再次查询失败: %v", err)
	}

	var foundTrade, foundUser bool
	for _, item := range itemsAfter {
		if item.ServiceName == "dophi.order.v1.TradeService" {
			foundTrade = true
			if !item.IsClaimed || item.ClaimedByModule == nil {
				t.Fatalf("TradeService 期望已被认领，实际为: %+v", item)
			}
			if item.ClaimedByModule.Code != "MOD_ORDER_CORE" || item.ClaimedByModule.Name != "订单核心模块" {
				t.Fatalf("认领模块元数据不匹配: %+v", item.ClaimedByModule)
			}
		}
		if item.ServiceName == "dophi.user.v1.UserService" {
			foundUser = true
			if item.IsClaimed || item.ClaimedByModule != nil {
				t.Fatalf("UserService 期望未被认领，实际为: %+v", item)
			}
		}
	}
	if !foundTrade || !foundUser {
		t.Fatalf("期望找到 TradeService 和 UserService，实际 foundTrade=%v, foundUser=%v", foundTrade, foundUser)
	}

	// 6. 验证短名实例通过 ProtoServiceName 映射到 dophi.user.v1.UserService 后也被识别为已认领 (G-10)
	_, err = CreateModuleService(db, ModuleServiceInput{
		ModuleID:         uint64(mod.ID),
		ServiceName:      "UserService-LocalUser",
		ProtoServiceName: "dophi.user.v1.UserService",
	})
	if err != nil {
		t.Fatalf("CreateModuleService 短名认领失败: %v", err)
	}
	itemsFinal, err := ListClaimableProtoServices(db, prod.ID)
	if err != nil {
		t.Fatalf("ListClaimableProtoServices 最终查询失败: %v", err)
	}
	for _, item := range itemsFinal {
		if item.ServiceName == "dophi.user.v1.UserService" {
			if !item.IsClaimed || item.ClaimedByModule == nil || item.ClaimedByModule.Code != "MOD_ORDER_CORE" {
				t.Fatalf("UserService 应通过 ProtoServiceName 识别为已认领，实际为: %+v", item)
			}
		}
	}
}

func TestClientOnlyProcessWithZeroPort(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	agent := models.Agent{
		Name:     "client-test-agent",
		Endpoint: "192.168.56.200:9091",
		Scope:    models.ScopeShared,
		Status:   models.AgentStatusOnline,
	}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("创建测试 Agent 失败: %v", err)
	}

	// 1. 创建纯客户端进程 (ListenPort = 0)
	client1, err := CreateProcess(db, ProcessInput{
		AgentID:    agent.ID,
		Name:       "CLI_Worker_1",
		GroupName:  "客户端工具",
		ListenPort: 0,
		CmdPattern: "./bin/cli_worker",
	})
	if err != nil {
		t.Fatalf("创建纯客户端进程 client1 失败: %v", err)
	}
	if client1.EffectiveListenPort != 0 {
		t.Fatalf("期望 ListenPort 为 0，实际为 %d", client1.EffectiveListenPort)
	}

	// 2. 在同一 Agent 下创建第二个纯客户端进程 (ListenPort = 0)，应正常成功，不能触发端口唯一性冲突
	client2, err := CreateProcess(db, ProcessInput{
		AgentID:    agent.ID,
		Name:       "CLI_Worker_2",
		GroupName:  "客户端工具",
		ListenPort: 0,
		CmdPattern: "./bin/cli_worker_batch",
	})
	if err != nil {
		t.Fatalf("同一 Agent 下创建第二个纯客户端进程失败 (端口 0 产生冲突): %v", err)
	}
	if client2.ID == client1.ID {
		t.Fatalf("进程 ID 冲突")
	}

	// 3. 校验 ListenPort < 0 仍会被拦截
	_, err = CreateProcess(db, ProcessInput{
		AgentID:    agent.ID,
		Name:       "CLI_Worker_Invalid",
		ListenPort: -1,
		CmdPattern: "./bin/cli_worker_invalid",
	})
	if !errors.Is(err, ErrInvalidListenPort) {
		t.Fatalf("负数端口期望返回 ErrInvalidListenPort，实际为: %v", err)
	}

	// 4. 更新纯客户端进程为服务端口，以及更新回 0
	_, client1Updated, err := UpdateProcess(db, client1.ID, ProcessInput{
		AgentID:    agent.ID,
		Name:       "CLI_Worker_1",
		GroupName:  "客户端工具",
		ListenPort: 9801,
		CmdPattern: "./bin/cli_worker",
	})
	if err != nil {
		t.Fatalf("更新客户端进程为服务端口 9801 失败: %v", err)
	}
	if client1Updated.EffectiveListenPort != 9801 {
		t.Fatalf("期望 ListenPort 为 9801，实际为 %d", client1Updated.EffectiveListenPort)
	}

	_, client1Reverted, err := UpdateProcess(db, client1.ID, ProcessInput{
		AgentID:    agent.ID,
		Name:       "CLI_Worker_1",
		GroupName:  "客户端工具",
		ListenPort: 0,
		CmdPattern: "./bin/cli_worker",
	})
	if err != nil {
		t.Fatalf("将服务进程重新更新为纯客户端 0 端口失败: %v", err)
	}
	if client1Reverted.EffectiveListenPort != 0 {
		t.Fatalf("期望 ListenPort 为 0，实际为 %d", client1Reverted.EffectiveListenPort)
	}
}

func TestCreateProcessDisarmedAndClearOverrideCmdPattern(t *testing.T) {
	db := setupIsolatedTopologyDB(t)
	prod := seedTestProduct(t, db, "OVRD")
	agent := models.Agent{
		ProductID: prod.ID,
		Name:      "ovrd-agent",
		Endpoint:  "http://127.0.0.1:9099",
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOnline,
	}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("创建测试 Agent 失败: %v", err)
	}

	proc, err := CreateProcess(db, ProcessInput{
		AgentID:               agent.ID,
		Name:                  "ovrd-svc",
		ListenPort:            9811,
		CmdPattern:            "./bin/ovrd-default",
		OverrideCmdPattern:    "./bin/ovrd-custom",
		OverrideCmdPatternSet: true,
		ProbeDesiredState:     models.ProbeDesiredStateDisarmed,
	})
	if err != nil {
		t.Fatalf("CreateProcess 失败: %v", err)
	}
	if proc.ProbeStatus != models.ProbeStatusDisarmed {
		t.Fatalf("期望 DISARMED 初始状态为 DISARMED，实际为 %s", proc.ProbeStatus)
	}
	if proc.OverrideCmdPattern != "./bin/ovrd-custom" {
		t.Fatalf("期望 OverrideCmdPattern 为 ./bin/ovrd-custom，实际为 %s", proc.OverrideCmdPattern)
	}

	_, updated, err := UpdateProcess(db, proc.ID, ProcessInput{
		AgentID:               agent.ID,
		Name:                  "ovrd-svc",
		ListenPort:            9811,
		OverrideCmdPattern:    "",
		OverrideCmdPatternSet: true,
	})
	if err != nil {
		t.Fatalf("UpdateProcess 清空覆盖命令失败: %v", err)
	}
	if updated.OverrideCmdPattern != "" {
		t.Fatalf("期望清空 OverrideCmdPattern 为空串，实际为 %q", updated.OverrideCmdPattern)
	}
}
