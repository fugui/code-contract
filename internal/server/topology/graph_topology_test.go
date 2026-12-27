package topology

import (
	"encoding/json"
	"fmt"
	"testing"

	"code-contract/models"
	"gorm.io/datatypes"
)

func TestBuildTopologyGraph_Logical(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	prod := seedTestProduct(t, db, "GRAPH_LOG_PROD")

	// 1. 构造 2 个子系统
	sub1 := seedTestSubsystem(t, db, prod.ID, "SUB_TRADE", "交易子系统", nil, nil)
	sub2 := seedTestSubsystem(t, db, prod.ID, "SUB_RISK", "风控子系统", nil, nil)

	// 2. 构造 3 层自嵌套功能组: G1(L1) -> G2(L2) -> G3(L3)
	g1 := seedTestGroup(t, db, sub1.ID, "G1", "一级交易组", nil)
	g2 := seedTestGroup(t, db, g1.ID, "G2", "二级清算组", nil)
	g3 := seedTestGroup(t, db, g2.ID, "G3", "三级对账组", nil)
	gSub2 := seedTestGroup(t, db, sub2.ID, "GRISK", "风控规则组", nil)

	// 3. 构造 4 个功能模块
	m1 := seedTestModule(t, db, prod.ID, g1.ID, "MOD_ORDER", "订单模块")
	m2 := seedTestModule(t, db, prod.ID, g3.ID, "MOD_RECONCILE", "对账模块")
	m3 := seedTestModule(t, db, prod.ID, gSub2.ID, "MOD_RULE", "风控规则引擎")
	m4 := seedTestModule(t, db, prod.ID, gSub2.ID, "MOD_AUDIT", "审计归档模块")

	// 4. 提供服务
	sReconcile, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(m2.ID),
		ServiceName: "reconcile.v1.ReconcileService",
	})
	if err != nil {
		t.Fatalf("创建 sReconcile 失败: %v", err)
	}

	sRule, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(m3.ID),
		ServiceName: "risk.v1.RuleEngineService",
	})
	if err != nil {
		t.Fatalf("创建 sRule 失败: %v", err)
	}

	// 5. 依赖边
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(m1.ID),
		ServiceID:        &sRule.ID,
		IsExternal:       false,
	}); err != nil {
		t.Fatalf("创建跨子系统依赖失败: %v", err)
	}
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(m1.ID),
		ServiceID:        &sReconcile.ID,
		IsExternal:       false,
	}); err != nil {
		t.Fatalf("创建同子系统跨组依赖失败: %v", err)
	}
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(m1.ID),
		IsExternal:       true,
		ExternalSystem:   "WeChatPay",
		ExternalService:  "UnifiedOrder",
	}); err != nil {
		t.Fatalf("创建外部依赖失败: %v", err)
	}

	_ = m4

	graph, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewLogical)
	if err != nil {
		t.Fatalf("BuildTopologyGraphForProduct 失败: %v", err)
	}

	// 断言 1: 顶层节点 depth == 0 直接为 SUBSYSTEM 与 EXTERNAL_CONTAINER
	depth0Nodes := make([]GraphNode, 0)
	for _, n := range graph.Nodes {
		if n.Depth == 0 {
			depth0Nodes = append(depth0Nodes, n)
		}
	}
	if len(depth0Nodes) != 3 {
		t.Fatalf("期望顶层 depth=0 节点数为 3 (2个子系统+1个外部容器)，实际为 %d", len(depth0Nodes))
	}
	for _, n := range depth0Nodes {
		if n.Type != NodeTypeSubsystem && n.Type != NodeTypeExternalContainer {
			t.Fatalf("顶层 depth=0 出现非预期类型 %s, ID=%s", n.Type, n.ID)
		}
		if n.ParentID != "" || len(n.Ancestors) != 0 {
			t.Fatalf("顶层节点 parent_id 或 ancestors 必须为空: %+v", n)
		}
	}

	// 断言 2: parent_id 与 ancestors 严格精确
	nodeMap := make(map[string]GraphNode)
	for _, n := range graph.Nodes {
		nodeMap[n.ID] = n
	}

	g3Node, ok := nodeMap[fmt.Sprintf("grp_%d", g3.ID)]
	if !ok {
		t.Fatalf("找不到 G3 节点")
	}
	expectedG3Parent := fmt.Sprintf("grp_%d", g2.ID)
	if g3Node.ParentID != expectedG3Parent {
		t.Fatalf("G3 parentID 错误: 期望 %s, 实际 %s", expectedG3Parent, g3Node.ParentID)
	}
	expectedG3Ancestors := []string{
		fmt.Sprintf("sub_%d", sub1.ID),
		fmt.Sprintf("grp_%d", g1.ID),
		fmt.Sprintf("grp_%d", g2.ID),
	}
	if len(g3Node.Ancestors) != len(expectedG3Ancestors) {
		t.Fatalf("G3 ancestors 长度错误: 期望 %v, 实际 %v", expectedG3Ancestors, g3Node.Ancestors)
	}
	for i, anc := range expectedG3Ancestors {
		if g3Node.Ancestors[i] != anc {
			t.Fatalf("G3 ancestor[%d] 错误: 期望 %s, 实际 %s", i, anc, g3Node.Ancestors[i])
		}
	}

	m2Node, ok := nodeMap[fmt.Sprintf("mod_%d", m2.ID)]
	if !ok {
		t.Fatalf("找不到 M2 节点")
	}
	expectedM2Parent := fmt.Sprintf("grp_%d", g3.ID)
	if m2Node.ParentID != expectedM2Parent {
		t.Fatalf("M2 parentID 错误: 期望 %s, 实际 %s", expectedM2Parent, m2Node.ParentID)
	}

	// 断言 3: edges 完整聚合 services[]，零 AGENT 节点
	for _, n := range graph.Nodes {
		if n.Type == "AGENT" {
			t.Fatalf("逻辑图中严禁出现 AGENT 节点: %+v", n)
		}
	}

	if len(graph.Edges) != 3 {
		t.Fatalf("期望 3 条依赖边，实际 %d 条", len(graph.Edges))
	}
	for _, e := range graph.Edges {
		if len(e.Services) == 0 {
			t.Fatalf("边 %s 的 services 列表不能为空", e.ID)
		}
	}
}

func TestBuildTopologyGraph_Physical_ZeroAgents_EnvOverlayAndFallbackDownstreams(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	prod := seedTestProduct(t, db, "PHYS_PROD")

	pgrpCore := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_CORE", Name: "交易核心组", SortOrder: 1}
	pgrpGW := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_GW", Name: "接入网关组", SortOrder: 2}
	if err := db.Create(&pgrpCore).Error; err != nil {
		t.Fatalf("创建核心组失败: %v", err)
	}
	if err := db.Create(&pgrpGW).Error; err != nil {
		t.Fatalf("创建网关组失败: %v", err)
	}

	extraDownstreams, _ := json.Marshal([]string{"10.0.0.8:3306"})
	p1 := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrpCore.ID), Code: "PROC_ORDER", Name: "order-process", DefaultListenPort: 9001, DefaultCmdPattern: "./order-server"}
	p2 := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrpGW.ID), Code: "PROC_GW", Name: "gateway-process", DefaultListenPort: 8080, DefaultCmdPattern: "./gateway", DefaultExtraDownstreams: datatypes.JSON(extraDownstreams)}
	p3 := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrpCore.ID), Code: "PROC_STOCK", Name: "stock-process", DefaultListenPort: 9003, DefaultCmdPattern: "./stock-server"}
	db.Create(&p1)
	db.Create(&p2)
	db.Create(&p3)

	sub := seedTestSubsystem(t, db, prod.ID, "SUB_DEMO", "演示系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "GRP_DEMO", "演示组", nil)

	m1 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_P1", "订单服务", testModuleOpts{ArchProcessID: &p1.ID})
	m2 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_P2", "网关服务", testModuleOpts{ArchProcessID: &p2.ID})
	m3 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_P3", "库存服务", testModuleOpts{ArchProcessID: &p3.ID})
	mIso := seedTestModule(t, db, prod.ID, grp.ID, "MOD_ISO", "未部署孤立服务")

	svcStock, _ := CreateModuleService(db, ModuleServiceInput{ModuleID: uint64(m3.ID), ServiceName: "stock-service"})
	_, _ = CreateModuleDependency(db, ModuleDependencyInput{ConsumerModuleID: uint64(m1.ID), ServiceID: &svcStock.ID})

	// === 测试 1: 0 台 Agent 时 PHYSICAL 拓扑完整出图 ===
	graphZero, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewPhysical)
	if err != nil {
		t.Fatalf("0 台 Agent 时 BuildTopologyGraph 失败: %v", err)
	}
	zeroNodeMap := make(map[string]GraphNode)
	for _, n := range graphZero.Nodes {
		zeroNodeMap[n.ID] = n
	}

	p1Zero, ok := zeroNodeMap[fmt.Sprintf("proc_%d", p1.ID)]
	if !ok {
		t.Fatalf("0 台 Agent 时缺失 p1 进程节点")
	}
	if ep, ok := p1Zero.Meta["endpoint"].(string); !ok || ep != ":9001" {
		t.Fatalf("0 台 Agent 期望输出纯架构蓝图端点 :9001，实际为 %v", p1Zero.Meta["endpoint"])
	}
	if cnt, ok := p1Zero.Meta["mounted_shared_env_count"].(int); !ok || cnt != 0 {
		t.Fatalf("0 台 Agent 期望 mounted_shared_env_count 为 0，实际为 %v", p1Zero.Meta["mounted_shared_env_count"])
	}
	if isM, ok := p1Zero.Meta["is_mounted"].(bool); !ok || isM {
		t.Fatalf("0 台 Agent 期望 is_mounted 为 false")
	}

	isoNode, ok := zeroNodeMap[fmt.Sprintf("mod_%d", mIso.ID)]
	if !ok || isoNode.ParentID != "undeployed_container" {
		t.Fatalf("孤立模块期望归入 undeployed_container")
	}

	// === 测试 2: 创建 SIT 和 UAT 两台 SHARED Agent 并 1:1 挂载 ===
	agentSIT := models.Agent{ProductID: prod.ID, Name: "agent-sit", Endpoint: "http://192.168.56.20:8090", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	agentUAT := models.Agent{ProductID: prod.ID, Name: "agent-uat", Endpoint: "http://192.168.56.30:8090", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	db.Create(&agentSIT)
	db.Create(&agentUAT)

	procSIT1 := models.Process{AgentID: agentSIT.ID, ArchProcessID: p1.ID, EffectiveListenPort: 9001, ProbeStatus: models.ProbeStatusReady}
	procSIT2 := models.Process{AgentID: agentSIT.ID, ArchProcessID: p2.ID, EffectiveListenPort: 8080, AdvertiseIP: "10.0.0.1", ProbeStatus: models.ProbeStatusReady}
	procSIT3 := models.Process{AgentID: agentSIT.ID, ArchProcessID: p3.ID, EffectiveListenPort: 9003, ProbeStatus: models.ProbeStatusReady}
	db.Create(&procSIT1)
	db.Create(&procSIT2)
	db.Create(&procSIT3)

	ovPort := 19001
	procUAT1 := models.Process{AgentID: agentUAT.ID, ArchProcessID: p1.ID, OverrideListenPort: &ovPort, EffectiveListenPort: 19001, ProbeStatus: models.ProbeStatusReady}
	procUAT3 := models.Process{AgentID: agentUAT.ID, ArchProcessID: p3.ID, EffectiveListenPort: 9003, ProbeStatus: models.ProbeStatusReady}
	db.Create(&procUAT1)
	db.Create(&procUAT3)

	graphShared, _ := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewPhysical)
	for _, n := range graphShared.Nodes {
		if n.ID == fmt.Sprintf("proc_%d", p1.ID) {
			if cnt := n.Meta["mounted_shared_env_count"].(int); cnt != 2 {
				t.Fatalf("期望 P1 mounted_shared_env_count 为 2，实际为 %d", cnt)
			}
		}
	}

	graphOverlaySIT, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewPhysical, agentSIT.ID)
	if err != nil {
		t.Fatalf("叠加 SIT 环境拓扑构建失败: %v", err)
	}
	sitNodeMap := make(map[string]GraphNode)
	for _, n := range graphOverlaySIT.Nodes {
		sitNodeMap[n.ID] = n
	}
	p1SIT := sitNodeMap[fmt.Sprintf("proc_%d", p1.ID)]
	if p1SIT.Meta["endpoint"] != "192.168.56.20:9001" || p1SIT.Meta["is_mounted"] != true {
		t.Fatalf("SIT 叠加期望端点为 192.168.56.20:9001 且已挂载，实际为 %v", p1SIT.Meta)
	}
	p2SIT := sitNodeMap[fmt.Sprintf("proc_%d", p2.ID)]
	if p2SIT.Meta["endpoint"] != "10.0.0.1:8080" {
		t.Fatalf("SIT 叠加 P2 显式 IP 期望端点为 10.0.0.1:8080，实际为 %v", p2SIT.Meta["endpoint"])
	}

	// === 测试 3: 创建 PRIVATE Agent 并绑定 FallbackAgentID = agentSIT.ID ===
	agentPriv := models.Agent{
		ProductID:       prod.ID,
		Name:            "agent-priv-alice",
		Endpoint:        "http://192.168.56.99:8090",
		Scope:           models.ScopePrivate,
		FallbackAgentID: &agentSIT.ID,
		Status:          models.AgentStatusOnline,
	}
	db.Create(&agentPriv)

	procPriv1 := models.Process{AgentID: agentPriv.ID, ArchProcessID: p1.ID, EffectiveListenPort: 9001, ProbeStatus: models.ProbeStatusReady}
	db.Create(&procPriv1)

	downstreams, err := CompileProcessDownstreams(db, procPriv1.ID, nil, nil)
	if err != nil {
		t.Fatalf("CompileProcessDownstreams 失败: %v", err)
	}

	foundSITStock := false
	foundUATStock := false
	for _, ds := range downstreams {
		if ds.IP == "192.168.56.20" && ds.Port == 9003 {
			foundSITStock = true
		}
		if ds.IP == "192.168.56.30" {
			foundUATStock = true
		}
	}
	if !foundSITStock {
		t.Fatalf("期望从 FallbackAgentID(SIT) 获得 192.168.56.20:9003，但未找到: %+v", downstreams)
	}
	if foundUATStock {
		t.Fatalf("严禁混入非绑定环境 UAT 的端点！实际包含: %+v", downstreams)
	}
	_ = m2
}

func TestBuildTopologyGraph_StructureVersion_IgnoresEdgesMetaAndEnv(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	prod := seedTestProduct(t, db, "SV_PROD")
	sub1 := seedTestSubsystem(t, db, prod.ID, "SUB_SV1", "子系统1", nil, nil)
	grp1 := seedTestGroup(t, db, sub1.ID, "GRP_SV1", "组1", nil)
	grp2 := seedTestGroup(t, db, sub1.ID, "GRP_SV2", "组2", nil)

	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_SV", Name: "物理组1", SortOrder: 1}
	if err := db.Create(&pgrp).Error; err != nil {
		t.Fatalf("创建 pgrp 失败: %v", err)
	}
	ap1 := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "PROC_SV1", Name: "proc-sv1", DefaultListenPort: 9101}
	if err := db.Create(&ap1).Error; err != nil {
		t.Fatalf("创建 ap1 失败: %v", err)
	}

	m1 := seedTestModule(t, db, prod.ID, grp1.ID, "MOD_SV1", "模块1", testModuleOpts{ArchProcessID: &ap1.ID})
	m2 := seedTestModule(t, db, prod.ID, grp1.ID, "MOD_SV2", "模块2", testModuleOpts{ArchProcessID: &ap1.ID})

	gBaseLog, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewLogical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph Logical 失败: %v", err)
	}
	if gBaseLog.StructureVersion == "" {
		t.Fatalf("期望 StructureVersion 非空")
	}

	// 1. 新增内部依赖边 + 修改模块名称/描述 -> structure_version 不变，model_version 改变
	svc2, err := CreateModuleService(db, ModuleServiceInput{ModuleID: uint64(m2.ID), ServiceName: "sv.v1.Svc2"})
	if err != nil {
		t.Fatalf("创建 svc2 失败: %v", err)
	}
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{ConsumerModuleID: uint64(m1.ID), ServiceID: &svc2.ID}); err != nil {
		t.Fatalf("创建依赖失败: %v", err)
	}
	if err := db.Model(&models.PlatformArchElement{}).Where("id = ?", m1.ID).Updates(map[string]any{
		"name_cn":     "模块1-改名后",
		"description": "新的描述信息",
	}).Error; err != nil {
		t.Fatalf("更新模块名称描述失败: %v", err)
	}

	gAfterEdgeMeta, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewLogical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph Logical 失败: %v", err)
	}
	if gAfterEdgeMeta.StructureVersion != gBaseLog.StructureVersion {
		t.Fatalf("新增内部边或改名/描述不应改变 structure_version: before=%s, after=%s", gBaseLog.StructureVersion, gAfterEdgeMeta.StructureVersion)
	}
	if gAfterEdgeMeta.ModelVersion == gBaseLog.ModelVersion {
		t.Fatalf("新增内部边或改名/描述应改变 model_version: before=%s, after=%s", gBaseLog.ModelVersion, gAfterEdgeMeta.ModelVersion)
	}

	// 2. PHYSICAL 叠加不同 env_agent_id -> structure_version 不变，model_version 改变
	gPhysBase, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewPhysical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph Physical 失败: %v", err)
	}
	agentEnv := models.Agent{ProductID: prod.ID, Name: "agent-sv-env", Endpoint: "http://192.168.56.55:8090", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	if err := db.Create(&agentEnv).Error; err != nil {
		t.Fatalf("创建 agentEnv 失败: %v", err)
	}
	procInst := models.Process{AgentID: agentEnv.ID, ArchProcessID: ap1.ID, EffectiveListenPort: 19101, AdvertiseIP: "10.9.9.9", ProbeStatus: models.ProbeStatusReady}
	if err := db.Create(&procInst).Error; err != nil {
		t.Fatalf("创建 procInst 失败: %v", err)
	}
	gPhysEnv, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewPhysical, agentEnv.ID)
	if err != nil {
		t.Fatalf("BuildTopologyGraph Physical env 失败: %v", err)
	}
	if gPhysEnv.StructureVersion != gPhysBase.StructureVersion {
		t.Fatalf("PHYSICAL 叠加 env_agent_id 不应改变 structure_version: base=%s, env=%s", gPhysBase.StructureVersion, gPhysEnv.StructureVersion)
	}
	if gPhysEnv.ModelVersion == gPhysBase.ModelVersion {
		t.Fatalf("PHYSICAL 叠加 env_agent_id 应改变 model_version: base=%s, env=%s", gPhysBase.ModelVersion, gPhysEnv.ModelVersion)
	}

	// 3. 移动模块 m2 至 grp2 -> structure_version 改变
	if err := db.Model(&models.PlatformArchElement{}).Where("id = ?", m2.ID).Update("parent_id", grp2.ID).Error; err != nil {
		t.Fatalf("移动模块失败: %v", err)
	}
	gAfterMove, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewLogical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph AfterMove 失败: %v", err)
	}
	if gAfterMove.StructureVersion == gBaseLog.StructureVersion {
		t.Fatalf("移动模块改变 parent_id 后 structure_version 必须改变")
	}

	// 4. 新增模块 m3 -> structure_version 改变
	m3 := seedTestModule(t, db, prod.ID, grp2.ID, "MOD_SV3", "模块3")
	gAfterAdd, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewLogical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph AfterAdd 失败: %v", err)
	}
	if gAfterAdd.StructureVersion == gAfterMove.StructureVersion {
		t.Fatalf("新增模块后 structure_version 必须改变")
	}

	// 5. 删除模块 m3 -> structure_version 恢复为 gAfterMove.StructureVersion
	if err := db.Delete(&models.PlatformArchElement{}, m3.ID).Error; err != nil {
		t.Fatalf("删除 m3 失败: %v", err)
	}
	gAfterDel, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewLogical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph AfterDel 失败: %v", err)
	}
	if gAfterDel.StructureVersion != gAfterMove.StructureVersion {
		t.Fatalf("删除新增模块后 structure_version 应恢复: got=%s, want=%s", gAfterDel.StructureVersion, gAfterMove.StructureVersion)
	}
}

func TestBuildTopologyGraph_ModuleOwnerIDInMeta_LogicalAndPhysical(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	ownerID := uint(42)
	user := models.User{
		ID:       ownerID,
		Username: "owner42",
		Name:     "负责人42",
	}
	_ = db.Create(&user).Error

	prod := seedTestProduct(t, db, "OWN_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_OWN", "归属子系统", &ownerID, nil)
	grp := seedTestGroup(t, db, sub.ID, "GRP_OWN", "归属功能组", nil)
	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_OWN", Name: "物理归属组", SortOrder: 1}
	_ = db.Create(&pgrp).Error
	ap := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "PROC_OWN", Name: "proc-own", DefaultListenPort: 9201}
	_ = db.Create(&ap).Error

	modWithOwner := seedTestModule(t, db, prod.ID, grp.ID, "MOD_WITH_OWNER", "有负责人模块", testModuleOpts{
		OwnerID:       &ownerID,
		ArchProcessID: &ap.ID,
	})
	modNoOwnerUndeployed := seedTestModule(t, db, prod.ID, grp.ID, "MOD_NO_OWNER", "无负责人模块")

	for _, view := range []string{TopologyViewLogical, TopologyViewPhysical} {
		g, err := BuildTopologyGraphForProduct(db, prod.ID, view)
		if err != nil {
			t.Fatalf("BuildTopologyGraphForProduct(%s) 失败: %v", view, err)
		}
		nodeMap := make(map[string]GraphNode)
		for _, n := range g.Nodes {
			nodeMap[n.ID] = n
		}

		nWith, ok := nodeMap[fmt.Sprintf("mod_%d", modWithOwner.ID)]
		if !ok {
			t.Fatalf("[%s] 未找到有负责人模块节点", view)
		}
		gotOwner, hasOwner := nWith.Meta["owner_id"]
		if !hasOwner || gotOwner != ownerID {
			t.Fatalf("[%s] 有负责人模块 meta.owner_id 期望为 %v，实际为 %v (has=%v)", view, ownerID, gotOwner, hasOwner)
		}

		nWithout, ok := nodeMap[fmt.Sprintf("mod_%d", modNoOwnerUndeployed.ID)]
		if !ok {
			t.Fatalf("[%s] 未找到无负责人模块节点", view)
		}
		if val, exists := nWithout.Meta["owner_id"]; exists && val != nil {
			t.Fatalf("[%s] 未设置负责人时 meta.owner_id 应省略，实际为 %v", view, val)
		}
	}
}

func TestBuildTopologyGraph_LogicalAndPhysicalContractLib(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	prod := seedTestProduct(t, db, "GRAPH_LIB_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_GRAPH_LIB", "拓扑图接口库测试子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "GRP_GRAPH_LIB", "功能组", nil)

	// FM A: CONTRACT_LIB
	modA := seedTestModule(t, db, prod.ID, grp.ID, "MOD_LIB_A_GRAPH", "接口定义库A", testModuleOpts{
		ModuleKind: models.ModuleKindContractLib,
	})

	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_GRAPH", Name: "物理组"}
	db.Create(&pgrp)
	apB := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_B_GRAPH", Name: "实现进程B", DefaultListenPort: 19101}
	apX := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_X_GRAPH", Name: "网关进程X", DefaultListenPort: 19102}
	db.Create(&apB)
	db.Create(&apX)

	modB := seedTestModule(t, db, prod.ID, grp.ID, "MOD_IMPL_B_GRAPH", "实现模块B", testModuleOpts{ArchProcessID: &apB.ID})
	modX := seedTestModule(t, db, prod.ID, grp.ID, "MOD_CONS_X_GRAPH", "调用方X", testModuleOpts{ArchProcessID: &apX.ID})

	contract, err := CreateServiceContract(db, ServiceContractInput{
		ProductID:       prod.ID,
		ServiceName:     "cros.demo.ContractGraphService",
		DefinerModuleID: uint64(modA.ID),
	})
	if err != nil {
		t.Fatalf("创建契约失败: %v", err)
	}

	if _, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modB.ID),
		ServiceName: "cros.demo.ContractGraphService",
		ContractID:  &contract.ID,
		ImplKey:     "impl_b",
	}); err != nil {
		t.Fatalf("登记实现失败: %v", err)
	}

	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(modX.ID),
		ContractID:       &contract.ID,
	}); err != nil {
		t.Fatalf("登记契约依赖失败: %v", err)
	}

	// 1. 验证 LOGICAL 逻辑视图
	gLog, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewLogical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph(LOGICAL) 失败: %v", err)
	}

	nodeMapLog := make(map[string]GraphNode)
	for _, n := range gLog.Nodes {
		nodeMapLog[n.ID] = n
	}

	nodeA, ok := nodeMapLog[fmt.Sprintf("mod_%d", modA.ID)]
	if !ok {
		t.Fatalf("逻辑视图中未找到接口库节点 mod_%d", modA.ID)
	}
	if nodeA.Meta["module_kind"] != string(models.ModuleKindContractLib) {
		t.Errorf("接口库 meta.module_kind 期望 CONTRACT_LIB, got %v", nodeA.Meta["module_kind"])
	}
	if nodeA.Meta["contract_count"] != 1 {
		t.Errorf("接口库 meta.contract_count 期望 1, got %v", nodeA.Meta["contract_count"])
	}
	if nodeA.Meta["impl_count"] != 1 {
		t.Errorf("接口库 meta.impl_count 期望 1, got %v", nodeA.Meta["impl_count"])
	}

	foundRealization := false
	foundDispatch := false
	for _, edge := range gLog.Edges {
		if edge.Kind == EdgeKindRealization {
			if edge.SourceNodeID == fmt.Sprintf("mod_%d", modB.ID) && edge.TargetNodeID == fmt.Sprintf("mod_%d", modA.ID) {
				foundRealization = true
				if edge.ContractID == nil || *edge.ContractID != contract.ID {
					t.Errorf("REALIZATION 边应携带 contract_id=%d, got %v", contract.ID, edge.ContractID)
				}
			}
		}
		if edge.Kind == EdgeKindCrossProcess {
			if edge.SourceNodeID == fmt.Sprintf("mod_%d", modX.ID) && edge.TargetNodeID == fmt.Sprintf("mod_%d", modA.ID) {
				foundDispatch = true
				if edge.ContractID == nil || *edge.ContractID != contract.ID {
					t.Errorf("DISPATCH 边应携带 contract_id=%d, got %v", contract.ID, edge.ContractID)
				}
			}
		}
	}
	if !foundRealization {
		t.Errorf("逻辑视图中未检出 B -> A 的 REALIZATION 实现边")
	}
	if !foundDispatch {
		t.Errorf("逻辑视图中未检出 X -> A 的 DISPATCH 调用边")
	}

	// 2. 验证 PHYSICAL 物理视图
	gPhys, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewPhysical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph(PHYSICAL) 失败: %v", err)
	}

	for _, n := range gPhys.Nodes {
		if n.ID == fmt.Sprintf("mod_%d", modA.ID) {
			t.Fatalf("物理视图中严禁出现 CONTRACT_LIB 纯接口库节点 mod_%d", modA.ID)
		}
	}
}

func TestBuildTopologyGraph_PhysicalV2_ZeroModulesDrawsProcessEdges_ExcludesPrivate_AndScaleGuard(t *testing.T) {
	db := setupIsolatedTopologyDB(t)
	if err := db.Model(&models.ModuleSetting{}).Where("setting_key = ?", "discovery.v2_enabled").Update("setting_val", "true").Error; err != nil {
		t.Fatalf("enable v2: %v", err)
	}

	// 0 个 Module！完全依靠物理资产构建拓扑
	aliceID := uint(21)
	sharedAgent := models.Agent{Name: "topo-shared", Endpoint: "10.20.0.1:8090", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	privAgent := models.Agent{Name: "topo-alice-priv", Endpoint: "10.20.0.2:8090", Scope: models.ScopePrivate, OwnerID: &aliceID, Status: models.AgentStatusOnline}
	_ = db.Create(&sharedAgent).Error
	_ = db.Create(&privAgent).Error

	pgrp := models.ArchProcessGroup{Code: "PGRP_CSG_AUTO", Name: "自动纳管组"}
	_ = db.Create(&pgrp).Error
	apA := models.ArchProcess{GroupID: models.Uint64Ptr(pgrp.ID), Code: "gw-proc", Name: "网关进程", Lifecycle: models.ArchProcLifecycleConfirmed}
	apB := models.ArchProcess{GroupID: models.Uint64Ptr(pgrp.ID), Code: "pay-proc", Name: "支付进程", Lifecycle: models.ArchProcLifecycleConfirmed}
	apPriv := models.ArchProcess{GroupID: models.Uint64Ptr(pgrp.ID), Code: fmt.Sprintf("prv%d-secret", privAgent.ID), Name: "私有进程", Lifecycle: models.ArchProcLifecycleProvisional, OriginAgentID: &privAgent.ID}
	_ = db.Create(&apA).Error
	_ = db.Create(&apB).Error
	_ = db.Create(&apPriv).Error

	procA := models.Process{AgentID: sharedAgent.ID, ArchProcessID: apA.ID, ExtraDownstreams: datatypes.JSON("[]"), EnrollSource: models.EnrollSourceDiscovery, ProbeDesiredState: models.ProbeDesiredStateDisarmed, ProbeStatus: models.ProbeStatusDisarmed}
	procB := models.Process{AgentID: sharedAgent.ID, ArchProcessID: apB.ID, ExtraDownstreams: datatypes.JSON("[]"), EnrollSource: models.EnrollSourceDiscovery, ProbeDesiredState: models.ProbeDesiredStateDisarmed, ProbeStatus: models.ProbeStatusDisarmed}
	procPriv := models.Process{AgentID: privAgent.ID, ArchProcessID: apPriv.ID, ExtraDownstreams: datatypes.JSON("[]"), EnrollSource: models.EnrollSourceDiscovery, ProbeDesiredState: models.ProbeDesiredStateDisarmed, ProbeStatus: models.ProbeStatusDisarmed}
	_ = db.Create(&procA).Error
	_ = db.Create(&procB).Error
	_ = db.Create(&procPriv).Error

	svcPay := models.ModuleService{ModuleElementID: nil, ServiceName: "pay.v1.Charge", Source: models.ServiceSourceCSGDiscovered}
	svcPriv := models.ModuleService{ModuleElementID: nil, ServiceName: "priv.v1.Hide", Source: models.ServiceSourceCSGDiscovered}
	_ = db.Create(&svcPay).Error
	_ = db.Create(&svcPriv).Error
	_ = db.Create(&models.ServicePlacement{ModuleServiceID: svcPay.ID, ProcessID: procB.ID, ObservedTransport: models.ObservedTransportTCP, Status: models.PlacementStatusActive}).Error
	_ = db.Create(&models.ServicePlacement{ModuleServiceID: svcPriv.ID, ProcessID: procPriv.ID, ObservedTransport: models.ObservedTransportTCP, Status: models.PlacementStatusActive}).Error

	_ = db.Create(&models.ProcessDependency{
		ConsumerProcessID: procA.ID, ServiceName: "pay.v1.Charge", ServiceID: &svcPay.ID,
		ProviderKind: models.ProviderKindLocalEnrolled, ProviderProcessID: &procB.ID, ProviderArchProcessID: &apB.ID, Status: models.PlacementStatusActive,
	}).Error
	_ = db.Create(&models.ProcessDependency{
		ConsumerProcessID: procA.ID, ServiceName: "ldc.v1.RemoteRisk",
		ProviderKind: models.ProviderKindRemoteLDC, RemoteNode: "LDC-SZ-01", Status: models.PlacementStatusActive,
	}).Error
	_ = db.Create(&models.ProcessDependency{
		ConsumerProcessID: procA.ID, ServiceName: "missing.v1.DownSvc",
		ProviderKind: models.ProviderKindOffline, Status: models.PlacementStatusActive,
	}).Error

	// 1. 全局并集 (envAgentID=0)
	gUnion, err := BuildTopologyGraphForProduct(db, 0, TopologyViewPhysical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph V2 failed: %v", err)
	}
	var hasEdgeAB, hasRemote, hasOffline bool
	for _, n := range gUnion.Nodes {
		if n.ID == fmt.Sprintf("proc_%d", apPriv.ID) {
			t.Fatalf("全局并集视图严禁泄露 PRIVATE PROVISIONAL 节点 %s", n.ID)
		}
		if n.Type == NodeTypeRemoteLDC && n.Name == "LDC-SZ-01" {
			hasRemote = true
		}
		if n.Type == NodeTypeOfflineProvider {
			hasOffline = true
		}
	}
	for _, e := range gUnion.Edges {
		if e.SourceNodeID == fmt.Sprintf("proc_%d", apA.ID) && e.TargetNodeID == fmt.Sprintf("proc_%d", apB.ID) {
			hasEdgeAB = true
		}
	}
	if !hasEdgeAB || !hasRemote || !hasOffline {
		t.Fatalf("0 模块下物理视图缺少关键边/虚拟节点: AB=%v remote=%v offline=%v", hasEdgeAB, hasRemote, hasOffline)
	}

	// 2. 指定 PRIVATE envAgentID=privAgent.ID -> 包含该私有环境的 PROVISIONAL 节点
	gPriv, err := BuildTopologyGraphForProduct(db, 0, TopologyViewPhysical, privAgent.ID)
	if err != nil {
		t.Fatalf("BuildTopologyGraph V2 priv failed: %v", err)
	}
	var sawPriv bool
	for _, n := range gPriv.Nodes {
		if n.ID == fmt.Sprintf("proc_%d", apPriv.ID) {
			sawPriv = true
		}
	}
	if !sawPriv {
		t.Fatalf("指定私有 env_agent_id=%d 应包含该环境 PROVISIONAL 节点", privAgent.ID)
	}

	// 3. 规模护栏
	bulkProcs := make([]models.ArchProcess, 0, 165)
	for i := 0; i < 165; i++ {
		bulkProcs = append(bulkProcs, models.ArchProcess{
			GroupID: models.Uint64Ptr(pgrp.ID), Code: fmt.Sprintf("scale-a-%03d", i), Name: fmt.Sprintf("规模A-%d", i), Lifecycle: models.ArchProcLifecycleConfirmed,
		})
	}
	if err := db.CreateInBatches(&bulkProcs, 100).Error; err != nil {
		t.Fatalf("bulk create 165 failed: %v", err)
	}
	gCollapse, err := BuildTopologyGraphForProduct(db, 0, TopologyViewPhysical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph collapse check failed: %v", err)
	}
	if !gCollapse.DefaultCollapsed || gCollapse.Truncated {
		t.Fatalf("期望 >150 且 <=500 时 default_collapsed=true, truncated=false，实际: collapsed=%v truncated=%v count=%d", gCollapse.DefaultCollapsed, gCollapse.Truncated, gCollapse.ProcessNodeCount)
	}

	bulk510 := make([]models.ArchProcess, 0, 360)
	for i := 0; i < 360; i++ {
		bulk510 = append(bulk510, models.ArchProcess{
			GroupID: models.Uint64Ptr(pgrp.ID), Code: fmt.Sprintf("scale-b-%03d", i), Name: fmt.Sprintf("规模B-%d", i), Lifecycle: models.ArchProcLifecycleConfirmed,
		})
	}
	if err := db.CreateInBatches(&bulk510, 100).Error; err != nil {
		t.Fatalf("bulk create 360 failed: %v", err)
	}
	gTrunc, err := BuildTopologyGraphForProduct(db, 0, TopologyViewPhysical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph truncate check failed: %v", err)
	}
	if !gTrunc.Truncated || gTrunc.TruncationReason == "" {
		t.Fatalf("超过 500 进程节点期望 truncated=true，实际: %+v", gTrunc)
	}
	actualProcNodes := 0
	for _, n := range gTrunc.Nodes {
		if n.Type == NodeTypeProcess {
			actualProcNodes++
		}
	}
	if actualProcNodes > 500 {
		t.Fatalf("截断后 PROCESS 节点数不得超过 500，实际 %d", actualProcNodes)
	}
}
