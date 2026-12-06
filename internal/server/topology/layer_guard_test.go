package topology

import (
	"errors"
	"testing"

	"code-contract/models"
)

func intPtr(v int) *int {
	return &v
}

func TestLayerLevelGuard_PointerReset_DispatchBackcheck_AndCycles409(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	prod := seedTestProduct(t, db, "LAYER_PROD")
	subInvalid := seedTestSubsystem(t, db, prod.ID, "SUB_INVALID", "非法层测试子系统", nil, nil)

	// 1. layer_level 非法取值 (< 0 或 > 99) 拒绝更新 ArchProfile
	if _, err := UpsertArchProfile(db, prod.ID, subInvalid.ID, UpsertArchProfileInput{
		LayerLevel: intPtr(-1),
	}); !errors.Is(err, ErrInvalidLayerLevel) {
		t.Fatalf("负数 layer_level 应返回 ErrInvalidLayerLevel，实测 %v", err)
	}
	if _, err := UpsertArchProfile(db, prod.ID, subInvalid.ID, UpsertArchProfileInput{
		LayerLevel: intPtr(100),
	}); !errors.Is(err, ErrInvalidLayerLevel) {
		t.Fatalf("超过 99 的 layer_level 应返回 ErrInvalidLayerLevel，实测 %v", err)
	}

	// 2. 创建子系统 subL2 (L2) 与 subL0 (L0 无约束)、功能组与模块
	subL2 := seedTestSubsystem(t, db, prod.ID, "SUB_L2", "二层子系统", nil, intPtr(2))
	subL0 := seedTestSubsystem(t, db, prod.ID, "SUB_L0", "豁免子系统", nil, nil)

	grpL2 := seedTestGroup(t, db, subL2.ID, "GRP_L2", "二层组", nil)
	grpL0 := seedTestGroup(t, db, subL0.ID, "GRP_L0", "豁免组", nil)

	// modInherit 未设置 layer_level (0)，继承自 subL2 -> effective = 2
	modInherit := seedTestModule(t, db, prod.ID, grpL2.ID, "MOD_INHERIT_L2", "继承L2模块")
	// modL3 显式设置 layer_level = 3 -> effective = 3
	modL3 := seedTestModule(t, db, prod.ID, grpL2.ID, "MOD_HIGH_L3", "高层L3模块", testModuleOpts{LayerLevel: intPtr(3)})
	// modL1 显式覆写为 layer_level = 1（低于其所属 subL2！）-> effective = 1
	modL1 := seedTestModule(t, db, prod.ID, grpL2.ID, "MOD_LOW_L1", "底层L1模块", testModuleOpts{LayerLevel: intPtr(1)})

	// 验证 *int 指针更新语义：nil 保留原值，&0 显式重置为 0
	updatedKeep, err := UpsertArchProfile(db, prod.ID, modL3.ID, UpsertArchProfileInput{
		LayerLevel: nil, // 不传应保留 3
	})
	if err != nil {
		t.Fatalf("UpsertArchProfile nil layer_level failed: %v", err)
	}
	if updatedKeep.LayerLevel != 3 {
		t.Fatalf("LayerLevel=nil 应保留原值 3，实测 %d", updatedKeep.LayerLevel)
	}

	updatedReset, err := UpsertArchProfile(db, prod.ID, modL3.ID, UpsertArchProfileInput{
		LayerLevel: intPtr(0), // 显式 0 应重置为 0
	})
	if err != nil {
		t.Fatalf("UpsertArchProfile &0 failed: %v", err)
	}
	if updatedReset.LayerLevel != 0 {
		t.Fatalf("LayerLevel=&0 应重置为 0，实测 %d", updatedReset.LayerLevel)
	}
	// 恢复 modL3 为 3 以便后续测试
	if _, err := UpsertArchProfile(db, prod.ID, modL3.ID, UpsertArchProfileInput{
		LayerLevel: intPtr(3),
	}); err != nil {
		t.Fatalf("restore modL3 failed: %v", err)
	}

	// 子系统 *int 指针保留验证
	subKeep, err := UpsertArchProfile(db, prod.ID, subL2.ID, UpsertArchProfileInput{})
	if err != nil || subKeep.LayerLevel != 2 {
		t.Fatalf("UpsertArchProfile(subL2) nil 应保留 2，实测 err=%v layer=%d", err, subKeep.LayerLevel)
	}

	// 3. DEPEND 分层守卫：modInherit(eff=2) 试图依赖 modL3(eff=3) -> ERR_LAYER_VIOLATION
	svcL3, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modL3.ID),
		ServiceName: "l3.v1.HighService",
	})
	if err != nil {
		t.Fatalf("CreateModuleService L3 failed: %v", err)
	}
	svcL1, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modL1.ID),
		ServiceName: "l1.v1.LowService",
	})
	if err != nil {
		t.Fatalf("CreateModuleService L1 failed: %v", err)
	}

	_, err = CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(modInherit.ID),
		ServiceID:        &svcL3.ID,
	})
	var layerErr *LayerViolationError
	if !errors.As(err, &layerErr) || layerErr.Code != ErrCodeLayerViolation {
		t.Fatalf("低层(L2)依赖高层(L3) 应返回 ERR_LAYER_VIOLATION，实测: %v", err)
	}

	// 反向合规依赖：modL3(L3) -> modInherit(L2) 允许；modInherit(L2) -> modL1(L1) 允许
	svcInherit, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modInherit.ID),
		ServiceName: "l2.v1.MidService",
	})
	if err != nil {
		t.Fatalf("CreateModuleService inherit failed: %v", err)
	}
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(modL3.ID),
		ServiceID:        &svcInherit.ID,
	}); err != nil {
		t.Fatalf("合法向下依赖 (L3 -> L2) 不应被拦截: %v", err)
	}
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(modInherit.ID),
		ServiceID:        &svcL1.ID,
	}); err != nil {
		t.Fatalf("合法向下依赖 (L2 -> L1) 不应被拦截: %v", err)
	}

	// 若把 modL1 试图上调为 L3，应因既有消费方 modInherit(eff=2) < 3 而返回 ERR_LAYER_VIOLATION 并回滚！
	if _, err := UpsertArchProfile(db, prod.ID, modL1.ID, UpsertArchProfileInput{
		LayerLevel: intPtr(3),
	}); !errors.As(err, &layerErr) || layerErr.Code != ErrCodeLayerViolation {
		t.Fatalf("调高被依赖方层级导致上游不满足 >= 关系应返回 ERR_LAYER_VIOLATION，实测: %v", err)
	}

	// 4. 即使处于 layer_level = 0 豁免层级，内部有向环 (A -> B -> C -> A) 也必须被 ERR_CYCLIC_DEPENDENCY 拦截！
	modA := seedTestModule(t, db, prod.ID, grpL0.ID, "MOD_CYC_A", "环A")
	modB := seedTestModule(t, db, prod.ID, grpL0.ID, "MOD_CYC_B", "环B")
	modC := seedTestModule(t, db, prod.ID, grpL0.ID, "MOD_CYC_C", "环C")

	svcA, _ := CreateModuleService(db, ModuleServiceInput{ModuleID: uint64(modA.ID), ServiceName: "cyc.v1.SvcA"})
	svcB, _ := CreateModuleService(db, ModuleServiceInput{ModuleID: uint64(modB.ID), ServiceName: "cyc.v1.SvcB"})
	svcC, _ := CreateModuleService(db, ModuleServiceInput{ModuleID: uint64(modC.ID), ServiceName: "cyc.v1.SvcC"})

	if _, err := CreateModuleDependency(db, ModuleDependencyInput{ConsumerModuleID: uint64(modA.ID), ServiceID: &svcB.ID}); err != nil {
		t.Fatalf("A->B failed: %v", err)
	}
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{ConsumerModuleID: uint64(modB.ID), ServiceID: &svcC.ID}); err != nil {
		t.Fatalf("B->C failed: %v", err)
	}
	_, err = CreateModuleDependency(db, ModuleDependencyInput{ConsumerModuleID: uint64(modC.ID), ServiceID: &svcA.ID})
	var cycErr *CyclicDependencyError
	if !errors.As(err, &cycErr) || cycErr.Code != ErrCodeCyclicDependency {
		t.Fatalf("L0 豁免态闭环 C->A 仍必须拦截并返回 ERR_CYCLIC_DEPENDENCY，实测: %v", err)
	}
	if len(cycErr.CyclePath) < 4 {
		t.Fatalf("CyclePath 应包含完整闭合路径，实测: %v", cycErr.CyclePath)
	}

	// 外部依赖免受分层和环检测限制
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(modInherit.ID),
		IsExternal:       true,
		ExternalSystem:   "ALIPAY",
		ExternalService:  "alipay.trade.pay",
	}); err != nil {
		t.Fatalf("外部依赖不应受分层和防环限制: %v", err)
	}

	// 5. BuildTopologyGraphForProduct 在 logical 和 physical 视图中均输出 layer_level / effective_layer_level
	for _, view := range []string{"LOGICAL", "PHYSICAL"} {
		graph, err := BuildTopologyGraphForProduct(db, prod.ID, view, 0)
		if err != nil {
			t.Fatalf("BuildTopologyGraphForProduct(%s) failed: %v", view, err)
		}
		foundSub := false
		foundInherit := false
		for _, n := range graph.Nodes {
			if n.Type == NodeTypeSubsystem && n.EntityID == uint64(subL2.ID) {
				foundSub = true
				if n.Meta["layer_level"] != 2 || n.Meta["effective_layer_level"] != 2 {
					t.Fatalf("%s 视图 SUBSYSTEM meta layer 异常: %+v", view, n.Meta)
				}
			}
			if n.Type == NodeTypeModule && n.EntityID == uint64(modInherit.ID) {
				foundInherit = true
				if n.Meta["layer_level"] != 0 || n.Meta["effective_layer_level"] != 2 {
					t.Fatalf("%s 视图 MODULE 继承 effective_layer_level 异常: %+v", view, n.Meta)
				}
			}
		}
		if view == "LOGICAL" && !foundSub {
			t.Fatalf("LOGICAL 视图未找到 subL2 节点")
		}
		if !foundInherit {
			t.Fatalf("%s 视图未找到 modInherit 节点", view)
		}
	}
}

func TestRealizationLayerLevelGuard_InversionConflict409(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	prod := seedTestProduct(t, db, "REALIZE_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_REALIZE", "契约实现子系统", nil, intPtr(2))
	grp := seedTestGroup(t, db, sub.ID, "GRP_REALIZE", "实现组", nil)

	// CONTRACT_LIB 位于 L3；MOD_LOW_L2 位于 L2；MOD_IMPL_L2 位于 L2；MOD_IMPL_L3 位于 L3；MOD_CONS_L2 位于 L2
	libMod := seedTestModule(t, db, prod.ID, grp.ID, "LIB_L3", "L3契约库", testModuleOpts{
		ModuleKind: models.ModuleKindContractLib,
		LayerLevel: intPtr(3),
	})
	modLowL2 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_LOW_L2", "L2低层模块", testModuleOpts{LayerLevel: intPtr(2)})
	modMidL2 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_IMPL_L2", "L2合规实现模块", testModuleOpts{LayerLevel: intPtr(2)})
	modHighL3 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_IMPL_L3", "L3高层实现模块", testModuleOpts{LayerLevel: intPtr(3)})
	modConsumerL2 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_CONS_L2", "L2分发消费模块", testModuleOpts{LayerLevel: intPtr(2)})

	// 场景 A：L3 契约库被 L2 模块 REALIZATION -> 409 ERR_REALIZATION_LAYER_INVERSION
	contractL3, err := CreateServiceContract(db, ServiceContractInput{
		ProductID:       prod.ID,
		ServiceName:     "spi.v1.PluginService",
		DefinerModuleID: uint64(libMod.ID),
		ImplKeyLabel:    "vendor",
	})
	if err != nil {
		t.Fatalf("create contractL3 failed: %v", err)
	}

	_, err = CreateModuleService(db, ModuleServiceInput{
		ModuleID:   uint64(modLowL2.ID),
		ContractID: &contractL3.ID,
		ImplKey:    "low_impl",
	})
	var layerErr *LayerViolationError
	if !errors.As(err, &layerErr) || layerErr.Code != ErrCodeRealizationLayerInversion {
		t.Fatalf("L2 模块实现 L3 契约库应返回 ERR_REALIZATION_LAYER_INVERSION，实测: %v", err)
	}
	// 确认回滚干净：modLowL2 没有残留服务
	var residualCount int64
	db.Model(&models.ModuleService{}).Where("module_element_id = ?", modLowL2.ID).Count(&residualCount)
	if residualCount != 0 {
		t.Fatalf("REALIZATION 被拦截后应原子回滚，实测残留 %d 条记录", residualCount)
	}

	// 场景 B：反向 DISPATCH 校核（先绑定 L2 契约库 + L2 实现 + L2 消费方，再尝试插入 L3 第二实现）
	libL2 := seedTestModule(t, db, prod.ID, grp.ID, "LIB_L2", "L2契约库", testModuleOpts{
		ModuleKind: models.ModuleKindContractLib,
		LayerLevel: intPtr(2),
	})
	contractL2, err := CreateServiceContract(db, ServiceContractInput{
		ProductID:       prod.ID,
		ServiceName:     "pay.v1.ChannelService",
		DefinerModuleID: uint64(libL2.ID),
		ImplKeyLabel:    "channel",
	})
	if err != nil {
		t.Fatalf("create contractL2 failed: %v", err)
	}
	if _, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:   uint64(modMidL2.ID),
		ContractID: &contractL2.ID,
		ImplKey:    "alipay",
	}); err != nil {
		t.Fatalf("L2 实现绑定 L2 契约应成功: %v", err)
	}
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(modConsumerL2.ID),
		ContractID:       &contractL2.ID,
	}); err != nil {
		t.Fatalf("L2 消费方 DISPATCH L2 契约应成功: %v", err)
	}

	// 尝试新绑定 L3 实现模块 modHighL3 到 contractL2 -> 虽然满足 impl(3) >= lib(2)，但既有消费方 modConsumerL2(2) < 3 -> 409 ERR_LAYER_VIOLATION！
	_, err = CreateModuleService(db, ModuleServiceInput{
		ModuleID:   uint64(modHighL3.ID),
		ContractID: &contractL2.ID,
		ImplKey:    "wechat_high",
	})
	if !errors.As(err, &layerErr) || layerErr.Code != ErrCodeLayerViolation {
		t.Fatalf("新实现 L3 违反既有 DISPATCH 消费方 L2 约束应返回 ERR_LAYER_VIOLATION，实测: %v", err)
	}

	// 确认回滚干净
	db.Model(&models.ModuleService{}).Where("module_element_id = ? AND contract_id = ?", modHighL3.ID, contractL2.ID).Count(&residualCount)
	if residualCount != 0 {
		t.Fatalf("DISPATCH 反向校验失败后应回滚，实测残留 %d 条记录", residualCount)
	}

	// 场景 C：独占服务归入已有契约 (Attach) 也受相同 REALIZATION / DISPATCH 守卫
	exclHigh, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modHighL3.ID),
		ServiceName: "pay.v1.LegacyChannelService",
	})
	if err != nil {
		t.Fatalf("create exclHigh failed: %v", err)
	}
	if _, _, _, err := AttachExclusiveToMultiImplContract(db, AttachExclusiveToContractInput{
		ContractID: contractL2.ID,
		ServiceID:  exclHigh.ID,
		ImplKey:    "legacy_high",
	}); !errors.As(err, &layerErr) || layerErr.Code != ErrCodeLayerViolation {
		t.Fatalf("AttachExclusiveToMultiImplContract L3 实现触发 DISPATCH 消费方 L2 越权应返回 ERR_LAYER_VIOLATION，实测: %v", err)
	}
}
