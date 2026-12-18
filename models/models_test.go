package models

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"code-common/backend/testdb"
	"code-contract/config"
	"gorm.io/datatypes"
)

type tabler interface {
	TableName() string
}

func TestAll14ModelsTablePrefixAndMigration(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)

	if err := SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB 失败: %v", err)
	}

	modelsList := []tabler{
		ArchProfile{},
		ArchProcessGroup{},
		ArchProcess{},
		ModuleProcessBinding{},
		ModuleService{},
		ModuleDependency{},
		Agent{},
		Process{},
		ProtoSchema{},
		ProtoOperation{},
		RecordingSession{},
		RpcRecord{},
		ReplayTask{},
		ReplayItem{},
		GoldenSuite{},
		GoldenSuiteItem{},
		TopologyLayout{},
		ModuleSetting{},
	}

	if len(modelsList) != 18 {
		t.Fatalf("模型清单数量期望为 18 (17 张核心业务模型 + ModuleSetting)，实际为: %d", len(modelsList))
	}

	for _, m := range modelsList {
		tableName := m.TableName()
		typeName := reflect.TypeOf(m).Name()

		if !strings.HasPrefix(tableName, config.TablePrefix) {
			t.Fatalf("模型 [%s] 的表名 [%s] 未以模块专属前缀 %q 开头", typeName, tableName, config.TablePrefix)
		}

		if !db.Migrator().HasTable(tableName) {
			t.Fatalf("数据库中未能检测到已迁移的表 [%s] (模型 %s)", tableName, typeName)
		}
	}

	// 确认旧模板脚手架表 contract_items 不存在
	if db.Migrator().HasTable("contract_items") {
		t.Fatalf("检测到旧脚手架模板表 contract_items 仍残留存在！")
	}
}

func TestU64NumericMaxUint64RoundTrip(t *testing.T) {
	db := setupContractModelTestDB(t)

	now := time.Now().UTC()
	pm := &PartitionManager{}
	if _, err := pm.EnsureDailyPartition(db, now); err != nil {
		t.Fatalf("EnsureDailyPartition 失败: %v", err)
	}

	maxU64 := uint64(math.MaxUint64) // 18446744073709551615

	record := RpcRecord{
		CreatedAt:        now,
		SessionID:        1001,
		SeqNo:            1,
		AgentID:          2001,
		ProcessID:        3001,
		CapturedPID:      1234,
		ConnKey:          "192.168.56.18:8091-192.168.56.19:9092",
		Direction:        RpcDirIngress,
		ExchangeType:     ExchangeUnary,
		SrcAddr:          "192.168.56.18:8091",
		DstAddr:          "192.168.56.19:9092",
		ReqCapturedAtNs:  now.UnixNano(),
		TransportProto:   1,
		SNO:              U64Numeric(maxU64),
		StatusCode:       U64Numeric(maxU64),
		ServiceName:      "pkg-Service",
		Operation:        "OpMaxUint64",
		HeadersJSON:      datatypes.JSON([]byte(`{}`)),
		PayloadJSON:      datatypes.JSON([]byte(`{"test":"max_u64"}`)),
		ReqPayloadSHA256: "abc",
		DecodeStatus:     "SUCCESS",
	}

	if err := db.Create(&record).Error; err != nil {
		t.Fatalf("插入包含 MaxUint64 的 RpcRecord 失败: %v", err)
	}

	var fetched RpcRecord
	if err := db.Where("id = ? AND created_at = ?", record.ID, now).First(&fetched).Error; err != nil {
		t.Fatalf("查询已插入的 RpcRecord 失败: %v", err)
	}

	if fetched.SNO.Uint64() != maxU64 {
		t.Fatalf("SNO 回读不一致: 期望 %d, 实际得到 %d", maxU64, fetched.SNO.Uint64())
	}
	if fetched.StatusCode.Uint64() != maxU64 {
		t.Fatalf("StatusCode 回读不一致: 期望 %d, 实际得到 %d", maxU64, fetched.StatusCode.Uint64())
	}

	// 验证 JSON 序列化无精度丢失为字符串
	jsonBytes, err := json.Marshal(fetched)
	if err != nil {
		t.Fatalf("JSON 序列化失败: %v", err)
	}

	var parsedMap map[string]interface{}
	if err := json.Unmarshal(jsonBytes, &parsedMap); err != nil {
		t.Fatalf("反序列化 JSON 验证结构失败: %v", err)
	}

	expectedStr := "18446744073709551615"
	if parsedMap["sno"] != expectedStr {
		t.Fatalf("JSON sno 字段精度丢失: 期望 %q, 实际得到 %v", expectedStr, parsedMap["sno"])
	}
	if parsedMap["status_code"] != expectedStr {
		t.Fatalf("JSON status_code 字段精度丢失: 期望 %q, 实际得到 %v", expectedStr, parsedMap["status_code"])
	}
}

func TestPartialUniqueIndexesAndFKConstraints(t *testing.T) {
	db := setupContractModelTestDB(t)

	// 准备平台逻辑架构树基线数据 (ADR-36)
	tree, err := SeedTestProductTree(db, "PARTIAL_IDX", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree 失败: %v", err)
	}
	mod1 := tree.Module
	grpID := tree.Group.ID
	mod2 := PlatformArchElement{
		Identifier: "MOD_TEST_2",
		NameCn:     "测试模块2",
		NameEn:     "MOD_TEST_2",
		Type:       ArchElemTypeModule,
		ParentID:   &grpID,
	}
	if err := db.Create(&mod2).Error; err != nil {
		t.Fatalf("创建 Module2 失败: %v", err)
	}

	// 1. 验证 ModuleService PROVIDE 相同 Service 产品域内唯一性拦截，以及 ModuleDependency 内部/外部依赖与唯一约束
	prov1 := ModuleService{
		ProductID:       tree.Product.ID,
		ModuleElementID: UintPtr(mod1.ID),
		ServiceName:     "pkg.order.OrderService",
	}
	if err := db.Create(&prov1).Error; err != nil {
		t.Fatalf("Module1 声明 PROVIDE Service 失败: %v", err)
	}

	prov2 := ModuleService{
		ProductID:       tree.Product.ID,
		ModuleElementID: UintPtr(mod2.ID),
		ServiceName:     "pkg.order.OrderService",
	}
	// 期望被 uk_contract_mod_svc_name_excl 唯一索引拦截
	errProv2 := db.Create(&prov2).Error
	if errProv2 == nil {
		t.Fatalf("期望不同模块声明相同 PROVIDE Service 被 uk_contract_mod_svc_name_excl 拦截，但成功插入了！")
	}

	depInternal := ModuleDependency{
		ProductID:         tree.Product.ID,
		ConsumerElementID: mod2.ID,
		ServiceID:         &prov1.ID,
		ProviderElementID: UintPtr(mod1.ID),
	}
	if err := db.Create(&depInternal).Error; err != nil {
		t.Fatalf("Module2 声明依赖 Module1 的 Service 失败: %v", err)
	}

	// 尝试重复依赖相同 service 期望拦截
	depInternalDup := ModuleDependency{
		ProductID:         tree.Product.ID,
		ConsumerElementID: mod2.ID,
		ServiceID:         &prov1.ID,
		ProviderElementID: UintPtr(mod1.ID),
	}
	if err := db.Create(&depInternalDup).Error; err == nil {
		t.Fatalf("期望重复依赖相同 Service 被 uk_contract_dep_tuple 拦截，但成功插入了！")
	}

	// 验证外部系统依赖支持
	depExternal := ModuleDependency{
		ProductID:         tree.Product.ID,
		ConsumerElementID: mod1.ID,
		IsExternal:        true,
		ExternalSystem:    "WeChatPay",
		ExternalService:   "UnifiedOrder",
	}
	if err := db.Create(&depExternal).Error; err != nil {
		t.Fatalf("Module1 声明依赖外部三方系统失败: %v", err)
	}

	// 2. 验证不同 ProtoSchema 激活相同 (ServiceName, Operation) 被 uk_contract_active_proto_op 拦截
	verPool, err := ResolveProductVersion(db, tree.Product.ID, 0, true)
	if err != nil {
		t.Fatalf("ResolveProductVersion 失败: %v", err)
	}
	schema1 := ProtoSchema{
		ProductID:       tree.Product.ID,
		VersionID:       verPool.ID,
		Name:            "order_proto_v1",
		Version:         1,
		FileName:        "order.pb",
		FileSHA256:      "sha256_v1",
		FileSize:        1024,
		DescriptorBytes: []byte("mock-descriptor"),
		IsActive:        true,
	}
	if err := db.Create(&schema1).Error; err != nil {
		t.Fatalf("创建 Schema1 失败: %v", err)
	}

	op1 := ProtoOperation{
		ProductID:          tree.Product.ID,
		VersionID:          verPool.ID,
		SchemaID:           schema1.ID,
		ProtoFile:          "order.proto",
		ProtoPackage:       "order.v1",
		ProtoService:       "OrderService",
		ServiceName:        "order.v1.OrderService",
		Operation:          "SubmitOrder",
		ReqMessageFullName: "order.v1.SubmitReq",
		RspMessageFullName: "order.v1.SubmitRsp",
		IsActive:           true,
	}
	if err := db.Create(&op1).Error; err != nil {
		t.Fatalf("创建 Operation1 失败: %v", err)
	}

	schema2 := ProtoSchema{
		ProductID:       tree.Product.ID,
		VersionID:       verPool.ID,
		Name:            "order_proto_v2",
		Version:         1,
		FileName:        "order2.pb",
		FileSHA256:      "sha256_v2",
		FileSize:        1024,
		DescriptorBytes: []byte("mock-descriptor-2"),
		IsActive:        true,
	}
	if err := db.Create(&schema2).Error; err != nil {
		t.Fatalf("创建 Schema2 失败: %v", err)
	}

	op2 := ProtoOperation{
		ProductID:          tree.Product.ID,
		VersionID:          verPool.ID,
		SchemaID:           schema2.ID,
		ProtoFile:          "order2.proto",
		ProtoPackage:       "order.v2",
		ProtoService:       "OrderService",
		ServiceName:        "order.v1.OrderService", // 相同 ServiceName
		Operation:          "SubmitOrder",           // 相同 Operation
		ReqMessageFullName: "order.v2.SubmitReq",
		RspMessageFullName: "order.v2.SubmitRsp",
		IsActive:           true, // 同时激活
	}
	errOp2 := db.Create(&op2).Error
	if errOp2 == nil {
		t.Fatalf("期望两个生效 Schema 激活相同接口被 uk_contract_active_proto_op 拦截，但成功插入了！")
	}

	// 3. 验证删除仍被引用的 ModuleService 被 ON DELETE RESTRICT 拦截
	if err := db.Delete(&prov1).Error; err == nil {
		t.Fatalf("期望删除仍被 ModuleDependency 引用的 ModuleService 被 ON DELETE RESTRICT 拦截，但成功删除了！")
	}
}

func TestRpcRecordsRangePartitionAndDropPurge(t *testing.T) {
	db := setupContractModelTestDB(t)

	pm := &PartitionManager{}
	now := time.Now().UTC()

	// 1. 预建未来 7 天分区与 35 天前过期分区
	futureDate := now.AddDate(0, 0, 7)
	futureTable, err := pm.EnsureDailyPartition(db, futureDate)
	if err != nil {
		t.Fatalf("预建未来分区失败: %v", err)
	}

	oldDate := now.AddDate(0, 0, -35)
	oldTable, err := pm.EnsureDailyPartition(db, oldDate)
	if err != nil {
		t.Fatalf("预建过期分区失败: %v", err)
	}

	// 2. 检查 pg_inherits 确认已挂接为子分区
	var count int64
	checkInheritsSQL := `
SELECT COUNT(*)
FROM pg_inherits i
JOIN pg_class c ON c.oid = i.inhrelid
JOIN pg_class p ON p.oid = i.inhparent
WHERE p.relname = 'contract_rpc_records' AND c.relname = ?;
`
	if err := db.Raw(checkInheritsSQL, oldTable).Scan(&count).Error; err != nil {
		t.Fatalf("查询 pg_inherits 失败: %v", err)
	}
	if count != 1 {
		t.Fatalf("未能确认过期子分区 [%s] 挂接至母表", oldTable)
	}

	// 3. 往过期分区写入 10 条记录，往未来分区写入 10 条记录
	for i := 0; i < 10; i++ {
		recOld := RpcRecord{
			CreatedAt:    oldDate.Add(time.Duration(i) * time.Minute),
			SessionID:    99,
			SeqNo:        int64(i + 1),
			AgentID:      1,
			ProcessID:    1,
			CapturedPID:  1000,
			ConnKey:      "1.1.1.1:1-2.2.2.2:2",
			Direction:    RpcDirIngress,
			ExchangeType: ExchangeUnary,
			SrcAddr:      "1.1.1.1:1",
			DstAddr:      "2.2.2.2:2",
			HeadersJSON:  datatypes.JSON([]byte(`{}`)),
			PayloadJSON:  datatypes.JSON([]byte(`{}`)),
			DecodeStatus: "SUCCESS",
		}
		if err := db.Create(&recOld).Error; err != nil {
			t.Fatalf("写入过期分区数据失败: %v", err)
		}

		recFuture := RpcRecord{
			CreatedAt:    futureDate.Add(time.Duration(i) * time.Minute),
			SessionID:    100,
			SeqNo:        int64(i + 1),
			AgentID:      1,
			ProcessID:    1,
			CapturedPID:  1000,
			ConnKey:      "1.1.1.1:1-2.2.2.2:2",
			Direction:    RpcDirIngress,
			ExchangeType: ExchangeUnary,
			SrcAddr:      "1.1.1.1:1",
			DstAddr:      "2.2.2.2:2",
			HeadersJSON:  datatypes.JSON([]byte(`{}`)),
			PayloadJSON:  datatypes.JSON([]byte(`{}`)),
			DecodeStatus: "SUCCESS",
		}
		if err := db.Create(&recFuture).Error; err != nil {
			t.Fatalf("写入未来分区数据失败: %v", err)
		}
	}

	// 4. 执行 30 天 TTL 清理
	dropped, err := pm.PurgeExpiredPartitions(db, 30, now)
	if err != nil {
		t.Fatalf("PurgeExpiredPartitions 失败: %v", err)
	}

	// 确认 35 天前分区被 DROP
	foundOld := false
	for _, name := range dropped {
		if name == oldTable {
			foundOld = true
			break
		}
	}
	if !foundOld {
		t.Fatalf("期望 DROP TABLE 包含过期分区 [%s]，实际删除列表: %v", oldTable, dropped)
	}

	// 确认旧表已被物理删除
	if db.Migrator().HasTable(oldTable) {
		t.Fatalf("过期分区表 [%s] 应当已被物理销毁，但仍存在", oldTable)
	}

	// 确认未来分区完好无损，且 10 条数据依然可查
	if !db.Migrator().HasTable(futureTable) {
		t.Fatalf("未来分区表 [%s] 被误删！", futureTable)
	}
	var futureCount int64
	if err := db.Model(&RpcRecord{}).Where("session_id = ?", 100).Count(&futureCount).Error; err != nil {
		t.Fatalf("查询未来分区记录失败: %v", err)
	}
	if futureCount != 10 {
		t.Fatalf("未来分区记录数期望为 10，实际为 %d", futureCount)
	}
}

func TestCleanRebuild15Tables_MultiSharedEnvAndPortPartialUnique(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)

	// 1. 执行 SetupWithDB，验证核心业务表（含事件绑定、注入授权和按日分区事件表）与 BusinessTableNames() 清单完整创建
	if err := SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB 失败: %v", err)
	}

	bizTables := BusinessTableNames()
	if len(bizTables) != 54 {
		t.Fatalf("BusinessTableNames() 期望返回 54 张业务表，实际为 %d", len(bizTables))
	}
	for _, tbl := range bizTables {
		if tbl == (ModuleSetting{}).TableName() {
			t.Fatalf("BusinessTableNames() 不应包含配置表 %s", tbl)
		}
		if !db.Migrator().HasTable(tbl) {
			t.Fatalf("业务表 [%s] 未成功创建", tbl)
		}
	}

	coreTables := []string{
		"contract_arch_profiles",
		"contract_module_process_bindings",
		"contract_product_ci_tokens",
		"contract_arch_process_groups",
		"contract_arch_processes",
		"contract_module_services",
		"contract_module_dependencies",
		"contract_agents",
		"contract_processes",
		"contract_proto_schemas",
		"contract_proto_operations",
		"contract_recording_sessions",
		"contract_rpc_records",
		"contract_replay_tasks",
		"contract_replay_items",
	}
	for _, tbl := range coreTables {
		if !db.Migrator().HasTable(tbl) {
			t.Fatalf("核心表 [%s] 未成功创建", tbl)
		}
	}

	// 验证 ModuleSetting 默认预挂策略已初始化
	var sShared, sPrivate ModuleSetting
	if err := db.Where("setting_key = ?", "default_probe_desired_state_shared").First(&sShared).Error; err != nil || sShared.SettingVal != "ARMED" {
		t.Fatalf("默认预挂策略 default_probe_desired_state_shared 未初始化为 ARMED: %v, val: %s", err, sShared.SettingVal)
	}
	if err := db.Where("setting_key = ?", "default_probe_desired_state_private").First(&sPrivate).Error; err != nil || sPrivate.SettingVal != "ARMED" {
		t.Fatalf("默认预挂策略 default_probe_desired_state_private 未初始化为 ARMED: %v, val: %s", err, sPrivate.SettingVal)
	}
	var sRetention, sPinLimit ModuleSetting
	if err := db.Where("setting_key = ?", "discovery.snapshot_retention_count").First(&sRetention).Error; err != nil || sRetention.SettingVal != "50" {
		t.Fatalf("discovery.snapshot_retention_count 未初始化为 50: %v, val: %s", err, sRetention.SettingVal)
	}
	if err := db.Where("setting_key = ?", "discovery.snapshot_pin_limit").First(&sPinLimit).Error; err != nil || sPinLimit.SettingVal != "20" {
		t.Fatalf("discovery.snapshot_pin_limit 未初始化为 20: %v, val: %s", err, sPinLimit.SettingVal)
	}

	// 3. 创建标准架构进程组与标准业务进程 P1(:18080), P2(:0), P3(:0)
	grp := ArchProcessGroup{
		Code: "GRP_CORE",
		Name: "核心服务组",
	}
	if err := db.Create(&grp).Error; err != nil {
		t.Fatalf("创建 ArchProcessGroup 失败: %v", err)
	}

	p1 := ArchProcess{
		GroupID:           Uint64Ptr(grp.ID),
		Code:              "order-srv",
		Name:              "订单服务",
		DefaultListenPort: 18080,
	}
	p2 := ArchProcess{
		GroupID:           Uint64Ptr(grp.ID),
		Code:              "client-a",
		Name:              "纯客户端A",
		DefaultListenPort: 0,
		DefaultCmdPattern: "./bin/client-a",
	}
	p3 := ArchProcess{
		GroupID:           Uint64Ptr(grp.ID),
		Code:              "client-b",
		Name:              "纯客户端B",
		DefaultListenPort: 0,
		DefaultCmdPattern: "./bin/client-b",
	}
	if err := db.Create(&p1).Error; err != nil {
		t.Fatalf("创建 P1 失败: %v", err)
	}
	if err := db.Create(&p2).Error; err != nil {
		t.Fatalf("创建 P2 失败: %v", err)
	}
	if err := db.Create(&p3).Error; err != nil {
		t.Fatalf("创建 P3 失败: %v", err)
	}

	// 4. 创建两套公共测试环境 Agent-SIT 与 Agent-UAT
	agentSIT := Agent{
		Name:     "Agent-SIT",
		Endpoint: "192.168.1.101:8090",
		Scope:    ScopeShared,
		Status:   "ONLINE",
	}
	agentUAT := Agent{
		Name:     "Agent-UAT",
		Endpoint: "192.168.1.102:8090",
		Scope:    ScopeShared,
		Status:   "ONLINE",
	}
	if err := db.Create(&agentSIT).Error; err != nil {
		t.Fatalf("创建 Agent-SIT 失败: %v", err)
	}
	if err := db.Create(&agentUAT).Error; err != nil {
		t.Fatalf("创建 Agent-UAT 失败: %v", err)
	}

	// 5. 验证多套 SHARED 环境各自 1:1 挂载同一 ArchProcess P1 全部成功
	mountSIT1 := Process{
		AgentID:             agentSIT.ID,
		ArchProcessID:       p1.ID,
		EffectiveListenPort: 18080,
		ProbeDesiredState:   "ARMED",
	}
	if err := db.Create(&mountSIT1).Error; err != nil {
		t.Fatalf("Agent-SIT 挂载 P1 失败: %v", err)
	}

	mountUAT1 := Process{
		AgentID:             agentUAT.ID,
		ArchProcessID:       p1.ID,
		EffectiveListenPort: 18080,
		ProbeDesiredState:   "ARMED",
	}
	if err := db.Create(&mountUAT1).Error; err != nil {
		t.Fatalf("Agent-UAT 挂载 P1 失败（多套公共环境 1:1 挂载冲突）: %v", err)
	}

	// 6. 同一 Agent-SIT 重复挂载 P1 触发 uk_contract_proc_agent_arch 唯一约束拦截
	mountSIT1Dup := Process{
		AgentID:             agentSIT.ID,
		ArchProcessID:       p1.ID,
		EffectiveListenPort: 18080,
		ProbeDesiredState:   "ARMED",
	}
	if err := db.Create(&mountSIT1Dup).Error; err == nil {
		t.Fatalf("同一 Agent 重复挂载同一 ArchProcess 期望被 uk_contract_proc_agent_arch 拦截，但成功插入了！")
	}

	// 7. 同一 Agent 同时挂载 P2(port=0) 与 P3(port=0) 成功通过（允许多个纯客户端进程并存）
	mountSIT2 := Process{
		AgentID:             agentSIT.ID,
		ArchProcessID:       p2.ID,
		EffectiveListenPort: 0,
		ProbeDesiredState:   "ARMED",
	}
	if err := db.Create(&mountSIT2).Error; err != nil {
		t.Fatalf("Agent-SIT 挂载纯客户端 P2 失败: %v", err)
	}

	mountSIT3 := Process{
		AgentID:             agentSIT.ID,
		ArchProcessID:       p3.ID,
		EffectiveListenPort: 0,
		ProbeDesiredState:   "ARMED",
	}
	if err := db.Create(&mountSIT3).Error; err != nil {
		t.Fatalf("Agent-SIT 挂载纯客户端 P3 失败: %v", err)
	}

	// 8. 将 P2 的有效端口修改为 18080 与同机 P1 冲突，触发 uk_contract_proc_agent_port 部分唯一索引拦截
	errConflict := db.Model(&mountSIT2).Update("effective_listen_port", 18080).Error
	if errConflict == nil {
		t.Fatalf("同一 Agent 端口冲突修改期望被 uk_contract_proc_agent_port 拦截，但成功执行了！")
	}
}

func TestProtoSchemaConstraints_16MBSize_CategoryEnum_AndBackfillCounts(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := SetupWithDB(db); err != nil {
		t.Fatalf("初次 SetupWithDB 失败: %v", err)
	}

	// 插入未回填计数的描述集记录，验证二次幂等 SetupWithDB 可准确回填统计字段且 16MB/分类约束生效
	tree, verPool := seedModelDefaultPool(t, db, "PROTO_CONSTRAINTS")
	legacySchema := ProtoSchema{
		ProductID:       tree.Product.ID,
		VersionID:       verPool.ID,
		Name:            "legacy_proto_schema",
		Version:         1,
		FileName:        "legacy.pb",
		FileSHA256:      "sha_legacy_test",
		FileSize:        1024,
		DescriptorBytes: []byte{0x08, 0x01},
		ProtoFiles:      datatypes.JSON(`["common/base.proto", "common/header.proto"]`),
		ProtoFileCount:  0,
		ServiceCount:    0,
		Category:        "BUSINESS",
	}
	if err := db.Create(&legacySchema).Error; err != nil {
		t.Fatalf("插入存量描述集记录失败: %v", err)
	}

	opLegacy := ProtoOperation{
		ProductID:          tree.Product.ID,
		VersionID:          verPool.ID,
		SchemaID:           legacySchema.ID,
		ProtoFile:          "common/header.proto",
		ProtoPackage:       "common",
		ProtoService:       "HeaderService",
		ServiceName:        "common.HeaderService",
		Operation:          "GetHeader",
		ReqMessageFullName: "common.HeaderReq",
		RspMessageFullName: "common.HeaderRsp",
	}
	if err := db.Create(&opLegacy).Error; err != nil {
		t.Fatalf("插入存量服务方法失败: %v", err)
	}

	// 执行升级迁移 SetupWithDB
	if err := SetupWithDB(db); err != nil {
		t.Fatalf("升级执行 SetupWithDB 失败: %v", err)
	}

	// 1. 验证存量行 proto_file_count 与 service_count 被幂等准确回填
	var updatedLegacy ProtoSchema
	if err := db.First(&updatedLegacy, legacySchema.ID).Error; err != nil {
		t.Fatalf("查询更新后存量描述集失败: %v", err)
	}
	if updatedLegacy.ProtoFileCount != 2 {
		t.Fatalf("存量 proto_file_count 回填期望为 2，实际为: %d", updatedLegacy.ProtoFileCount)
	}
	if updatedLegacy.ServiceCount != 1 {
		t.Fatalf("存量 service_count 回填期望为 1，实际为: %d", updatedLegacy.ServiceCount)
	}

	// 2. 验证 8MB (8,388,608 bytes) BASE_LIB 描述集成功落库（旧 4MB 约束已成功升级为 16MB）
	schema8MB := ProtoSchema{
		ProductID:       tree.Product.ID,
		VersionID:       verPool.ID,
		Name:            "base_lib_8mb",
		Version:         1,
		FileName:        "base_lib_8mb.pb",
		FileSHA256:      "sha_8mb_test",
		FileSize:        8 * 1024 * 1024,
		DescriptorBytes: []byte{0x08, 0x02},
		Category:        ProtoCategoryBaseLib,
		ProtoFiles:      datatypes.JSON(`["base.proto"]`),
		ProtoFileCount:  1,
		ServiceCount:    0,
	}
	if err := db.Create(&schema8MB).Error; err != nil {
		t.Fatalf("插入 8MB BASE_LIB 描述集失败（旧 4MB 约束未能自动升级）: %v", err)
	}

	// 3. 验证 > 16MB (16,777,217 bytes) 触发 chk_contract_proto_size 拦截
	schemaTooLarge := ProtoSchema{
		ProductID:       tree.Product.ID,
		VersionID:       verPool.ID,
		Name:            "too_large_pb",
		Version:         1,
		FileName:        "large.pb",
		FileSHA256:      "sha_large_test",
		FileSize:        16777217,
		DescriptorBytes: []byte{0x08, 0x03},
		Category:        ProtoCategoryBusiness,
	}
	if err := db.Create(&schemaTooLarge).Error; err == nil {
		t.Fatalf("插入 > 16MB 记录期望被 chk_contract_proto_size 拦截，但成功插入了！")
	}

	// 4. 验证非法 category = 'UNKNOWN' 触发 chk_contract_proto_category 拦截
	schemaBadCategory := ProtoSchema{
		ProductID:       tree.Product.ID,
		VersionID:       verPool.ID,
		Name:            "bad_category_pb",
		Version:         1,
		FileName:        "bad.pb",
		FileSHA256:      "sha_bad_test",
		FileSize:        1024,
		DescriptorBytes: []byte{0x08, 0x04},
		Category:        "UNKNOWN",
	}
	if err := db.Create(&schemaBadCategory).Error; err == nil {
		t.Fatalf("插入非法 category='UNKNOWN' 期望被 chk_contract_proto_category 拦截，但成功插入了！")
	}
}

func TestMultiTenantProcessMountsAndCrossTenantPortReuse_ADR37(t *testing.T) {
	db := setupContractModelTestDB(t)

	var user User
	if err := db.First(&user).Error; err != nil {
		t.Fatalf("find seed user: %v", err)
	}
	agent := Agent{Name: "host-a-multi", Endpoint: "http://198.51.100.10:9091", Scope: ScopeShared, Status: AgentStatusOnline}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("create agent: %v", err)
	}
	grp := ArchProcessGroup{Code: "PGRP_ADR37", Name: "业务进程组"}
	if err := db.Create(&grp).Error; err != nil {
		t.Fatalf("create group: %v", err)
	}
	apBiz := ArchProcess{GroupID: &grp.ID, Code: "BizProc", Name: "业务核心进程", DefaultListenPort: 10053, DefaultCmdPattern: "BizProc"}
	apSide := ArchProcess{GroupID: &grp.ID, Code: "SideProc", Name: "辅助进程", DefaultListenPort: 10054, DefaultCmdPattern: "SideProc"}
	if err := db.Create(&apBiz).Error; err != nil {
		t.Fatalf("create apBiz: %v", err)
	}
	if err := db.Create(&apSide).Error; err != nil {
		t.Fatalf("create apSide: %v", err)
	}

	// 1. 同 Agent 不同 csg_endpoint 允许并存挂载同一 ArchProcess，且允许跨环境复用同一端口池 (K4)
	pRoot := Process{
		AgentID:             agent.ID,
		CSGEndpoint:         "198.51.100.10:31800",
		ArchProcessID:       apBiz.ID,
		EffectiveListenPort: 10053,
		ListenIP:            "198.51.100.10",
		ProbeDesiredState:   ProbeDesiredStateArmed,
	}
	if err := db.Create(&pRoot).Error; err != nil {
		t.Fatalf("挂载 31800 BizProc 失败: %v", err)
	}
	pTenantA := Process{
		AgentID:             agent.ID,
		CSGEndpoint:         "198.51.100.10:31806",
		ArchProcessID:       apBiz.ID,
		EffectiveListenPort: 10053, // 故意与 31800 复用同端口 10053 验证 K4 不误拦截
		ListenIP:            "198.51.100.10",
		ProbeDesiredState:   ProbeDesiredStateArmed,
	}
	if err := db.Create(&pTenantA).Error; err != nil {
		t.Fatalf("同机跨租户 31806 挂载同 ArchProcess+复用端口失败: %v", err)
	}
	if pTenantA.EffectiveListenIP() != "198.51.100.10" {
		t.Fatalf("EffectiveListenIP mismatch: %q", pTenantA.EffectiveListenIP())
	}
	// 验证通配 0.0.0.0 回落 AdvertiseIP
	wildcard := Process{ListenIP: "0.0.0.0", AdvertiseIP: "198.51.100.99"}
	if wildcard.EffectiveListenIP() != "198.51.100.99" {
		t.Fatalf("wildcard EffectiveListenIP should fallback to AdvertiseIP, got %q", wildcard.EffectiveListenIP())
	}

	// 2. 同 Agent 同 csg_endpoint 重复挂载相同 ArchProcess 被 uk_contract_proc_agent_arch 拦截
	pDupArch := Process{
		AgentID:             agent.ID,
		CSGEndpoint:         "198.51.100.10:31806",
		ArchProcessID:       apBiz.ID,
		EffectiveListenPort: 17278,
		ProbeDesiredState:   ProbeDesiredStateArmed,
	}
	if err := db.Create(&pDupArch).Error; err == nil {
		t.Fatalf("同环境同 ArchProcess 重复挂载期望被拦截")
	}

	// 3. 同 Agent 同 csg_endpoint 非零端口冲突被 uk_contract_proc_agent_port 拦截
	pDupPort := Process{
		AgentID:             agent.ID,
		CSGEndpoint:         "198.51.100.10:31806",
		ArchProcessID:       apSide.ID,
		EffectiveListenPort: 10053,
		ProbeDesiredState:   ProbeDesiredStateArmed,
	}
	if err := db.Create(&pDupPort).Error; err == nil {
		t.Fatalf("同环境非零端口冲突期望被 uk_contract_proc_agent_port 拦截")
	}

	// 4. ReplayTask D5 提升列持久化与索引查询验证
	tgtID := pTenantA.ID
	task := ReplayTask{
		TaskNo:              "REP_ADR37_P1_1",
		Name:                "多租户提升列测试",
		TriggerSource:       TriggerSourceGoldenSuite,
		OwnerID:             user.ID,
		ArchProcessID:       apBiz.ID,
		TargetProcessID:     &tgtID,
		AgentID:             agent.ID,
		CSGStrategy:         "PASSTHROUGH",
		ResolvedCSGEndpoint: "198.51.100.10:31806",
		ResolveSource:       "CSG_SUB",
		ResolvedDialAddr:    "198.51.100.10:17278",
		ResolvedTransport:   "TCP",
		ResolvedPID:         20301,
		RegisteredDialAddr:  "198.51.100.10:10053",
		DialTargetAdapted:   true,
	}
	if err := db.Create(&task).Error; err != nil {
		t.Fatalf("create ReplayTask with D5 columns failed: %v", err)
	}
	var queried ReplayTask
	if err := db.Where("resolved_csg_endpoint = ? AND resolve_source = ?", "198.51.100.10:31806", "CSG_SUB").First(&queried).Error; err != nil {
		t.Fatalf("query by promoted D5 columns failed: %v", err)
	}
	if !queried.DialTargetAdapted || queried.ResolvedPID != 20301 || queried.ResolvedDialAddr != "198.51.100.10:17278" {
		t.Fatalf("unexpected queried ReplayTask D5 fields: %+v", queried)
	}
}

func TestProtoFileOwnershipSchemaAndConstraints_ADR38(t *testing.T) {
	db := setupContractModelTestDB(t)

	if got := len(OwnModels()); got != 53 {
		t.Fatalf("expected 53 OwnModels, got %d", got)
	}

	tree, verPool := seedModelDefaultPool(t, db, "OWNERSHIP_ADR38")
	pid := tree.Product.ID
	repo := GitRepo{
		ProductID:      &pid,
		VersionID:      verPool.ID,
		Name:           "ownership-schema-repo",
		Provider:       GitProviderGitLab,
		RepoURL:        "https://git.example.com/team/ownership-schema-repo.git",
		PlatformRepoID: 8801,
		SourceMode:     GitSourceModePlatformShared,
	}
	if err := db.Create(&repo).Error; err != nil {
		t.Fatalf("create GitRepo failed: %v", err)
	}
	bundle := GitProtoBundle{
		ProductID:        pid,
		VersionID:        verPool.ID,
		GitRepoID:        repo.ID,
		BundleName:       "default",
		TargetSchemaName: "ownership-schema-bundle",
	}
	if err := db.Create(&bundle).Error; err != nil {
		t.Fatalf("create GitProtoBundle failed: %v", err)
	}

	modID := uint(123)
	subID := uint(45)
	now := time.Now().UTC().Truncate(time.Millisecond)
	pf := ProtoFile{
		GitRepoID:               repo.ID,
		BundleID:                bundle.ID,
		TargetSchemaName:        bundle.TargetSchemaName,
		FilePath:                "order/v1/order.proto",
		RepoFilePath:            "services/order/pg/v1/order.proto",
		OwnerElementID:          &modID,
		OwnerSubsystemElementID: &subID,
		OwnerMatchStatus:        OwnerMatchStatusMatchedExact,
		OwnerGapReason:          OwnerGapReasonNone,
		OwnerMatchedSubdir:      "services/order",
		OwnerCandidatesJSON:     datatypes.JSON([]byte(`[]`)),
		OwnerManualOverride:     true,
		OwnerResolvedAt:         &now,
	}
	if err := db.Create(&pf).Error; err != nil {
		t.Fatalf("create ProtoFile with ADR-38 columns failed: %v", err)
	}

	var got ProtoFile
	if err := db.First(&got, pf.ID).Error; err != nil {
		t.Fatalf("reload ProtoFile failed: %v", err)
	}
	if got.OwnerElementID == nil || *got.OwnerElementID != modID || got.OwnerSubsystemElementID == nil || *got.OwnerSubsystemElementID != subID {
		t.Fatalf("unexpected owner ids: %+v", got)
	}
	if got.OwnerMatchStatus != OwnerMatchStatusMatchedExact || got.OwnerMatchedSubdir != "services/order" || !got.OwnerManualOverride || got.OwnerResolvedAt == nil {
		t.Fatalf("unexpected owner metadata: %+v", got)
	}

	// 验证默认状态为 PENDING
	pfDefault := ProtoFile{
		GitRepoID:        repo.ID,
		BundleID:         bundle.ID,
		TargetSchemaName: bundle.TargetSchemaName,
		FilePath:         "order/v1/default.proto",
	}
	if err := db.Create(&pfDefault).Error; err != nil {
		t.Fatalf("create default ProtoFile failed: %v", err)
	}
	if pfDefault.OwnerMatchStatus != OwnerMatchStatusPending {
		t.Fatalf("expected default owner_match_status PENDING, got %q", pfDefault.OwnerMatchStatus)
	}

	// 验证 CHECK 约束拦截非法 owner_match_status 与 owner_gap_reason
	if err := db.Exec(`UPDATE contract_proto_files SET owner_match_status = 'INVALID_STATE' WHERE id = ?`, pfDefault.ID).Error; err == nil {
		t.Fatalf("expected chk_contract_pfile_owner_status to reject INVALID_STATE")
	}
	if err := db.Exec(`UPDATE contract_proto_files SET owner_gap_reason = 'BAD_REASON' WHERE id = ?`, pfDefault.ID).Error; err == nil {
		t.Fatalf("expected chk_contract_pfile_owner_gap_reason to reject BAD_REASON")
	}

	// 验证 3 个索引存在
	for _, idxName := range []string{"idx_contract_pfile_owner", "idx_contract_pfile_sub_owner", "idx_contract_pfile_owner_status"} {
		var cnt int64
		if err := db.Raw(`SELECT COUNT(*) FROM pg_indexes WHERE tablename = 'contract_proto_files' AND indexname = ?`, idxName).Scan(&cnt).Error; err != nil || cnt == 0 {
			t.Fatalf("expected index %s on contract_proto_files (cnt=%d, err=%v)", idxName, cnt, err)
		}
	}
}

func TestModuleServiceAutoClaimAndLockFields_ADR38(t *testing.T) {
	db := setupContractModelTestDB(t)
	if len(OwnModels()) != 53 {
		t.Fatalf("expected OwnModels == 53, got %d", len(OwnModels()))
	}

	modID := uint(8101)
	now := time.Now().UTC()
	msDefault := ModuleService{
		ProductID:   1,
		ServiceName: "order.v1.DefaultSvc",
		Source:      ServiceSourceCSGDiscovered,
	}
	if err := db.Create(&msDefault).Error; err != nil {
		t.Fatalf("create default unclaimed ModuleService failed: %v", err)
	}
	if msDefault.AutoClaimed || msDefault.ClaimLocked {
		t.Fatalf("expected default auto_claimed=false and claim_locked=false, got %+v", msDefault)
	}

	msAuto := ModuleService{
		ProductID:       1,
		ModuleElementID: &modID,
		ServiceName:     "order.v1.AutoSvc",
		Source:          ServiceSourceCSGDiscovered,
		ClaimedAt:       &now,
		ClaimedBy:       7,
		AutoClaimed:     true,
		ClaimLocked:     false,
	}
	if err := db.Create(&msAuto).Error; err != nil {
		t.Fatalf("create auto_claimed ModuleService failed: %v", err)
	}

	var got ModuleService
	if err := db.First(&got, msAuto.ID).Error; err != nil {
		t.Fatalf("reload ModuleService failed: %v", err)
	}
	if !got.AutoClaimed || got.ClaimLocked {
		t.Fatalf("expected auto_claimed=true, claim_locked=false, got %+v", got)
	}

	if err := db.Model(&ModuleService{}).Where("id = ?", got.ID).Updates(map[string]any{
		"module_element_id": nil,
		"claimed_at":        nil,
		"claimed_by":        0,
		"source":            ServiceSourceMigrated,
		"auto_claimed":      false,
		"claim_locked":      true,
	}).Error; err != nil {
		t.Fatalf("update claim_locked failed: %v", err)
	}
	var locked ModuleService
	if err := db.First(&locked, got.ID).Error; err != nil {
		t.Fatalf("reload locked ModuleService failed: %v", err)
	}
	if locked.AutoClaimed || !locked.ClaimLocked || locked.IsClaimed() {
		t.Fatalf("expected unclaimed with claim_locked=true, got %+v", locked)
	}
}

func TestModuleDependencySourceConstraint_ADR38(t *testing.T) {
	db := setupContractModelTestDB(t)
	if len(OwnModels()) != 53 {
		t.Fatalf("expected OwnModels == 53, got %d", len(OwnModels()))
	}

	svc := ModuleService{
		ProductID:       1,
		ModuleElementID: UintPtr(9101),
		ServiceName:     "dep.v1.ProviderSvc",
		Source:          ServiceSourceManual,
	}
	if err := db.Create(&svc).Error; err != nil {
		t.Fatalf("create ModuleService failed: %v", err)
	}

	depManual := ModuleDependency{
		ProductID:         1,
		ConsumerElementID: 9102,
		ServiceID:         &svc.ID,
		ProviderElementID: UintPtr(9101),
	}
	if err := db.Create(&depManual).Error; err != nil {
		t.Fatalf("create default ModuleDependency failed: %v", err)
	}
	if depManual.DepSource != DepSourceManual {
		t.Fatalf("expected default dep_source=MANUAL, got %q", depManual.DepSource)
	}

	depAuto := ModuleDependency{
		ProductID:         1,
		ConsumerElementID: 9103,
		ServiceID:         &svc.ID,
		ProviderElementID: UintPtr(9101),
		DepSource:         DepSourceAutoCSGSynth,
	}
	if err := db.Create(&depAuto).Error; err != nil {
		t.Fatalf("create AUTO_CSG_SYNTH ModuleDependency failed: %v", err)
	}

	depRPC := ModuleDependency{
		ProductID:         1,
		ConsumerElementID: 9104,
		ServiceID:         &svc.ID,
		ProviderElementID: UintPtr(9101),
		DepSource:         DepSourceAutoRPCAttr,
	}
	if err := db.Create(&depRPC).Error; err != nil {
		t.Fatalf("create AUTO_RPC_ATTR ModuleDependency failed: %v", err)
	}

	if err := db.Exec(`UPDATE contract_module_dependencies SET dep_source = 'BAD_SRC' WHERE id = ?`, depAuto.ID).Error; err == nil {
		t.Fatalf("expected chk_contract_dep_source to reject BAD_SRC")
	}
}

func TestADR39GoldenSuiteAndReplaySchemaConstraints(t *testing.T) {
	db := setupContractModelTestDB(t)
	if len(OwnModels()) != 53 {
		t.Fatalf("expected OwnModels == 53, got %d", len(OwnModels()))
	}

	ap := ArchProcess{
		ProductID:         1,
		Code:              "proc-adr39",
		Name:              "ADR39 Process",
		DefaultCmdPattern: "adr39_svc",
		DefaultListenPort: 19001,
	}
	if err := db.Create(&ap).Error; err != nil {
		t.Fatalf("create ArchProcess failed: %v", err)
	}
	suite := GoldenSuite{
		ProductID:     1,
		Code:          "GS_ADR39",
		Name:          "ADR39 Suite",
		ArchProcessID: ap.ID,
	}
	if err := db.Create(&suite).Error; err != nil {
		t.Fatalf("create GoldenSuite failed: %v", err)
	}

	parent := GoldenSuiteItem{
		SuiteID:      suite.ID,
		OrderNo:      1,
		Name:         "parent-recorded",
		ServiceName:  "order.v1.OrderService",
		Operation:    "CreateOrder",
		RawReqPacket: []byte("req-bytes"),
		RawRspPacket: []byte("rsp-bytes"),
	}
	if err := db.Create(&parent).Error; err != nil {
		t.Fatalf("create parent GoldenSuiteItem failed: %v", err)
	}
	var reloadedParent GoldenSuiteItem
	if err := db.First(&reloadedParent, parent.ID).Error; err != nil {
		t.Fatalf("reload parent failed: %v", err)
	}
	if reloadedParent.OriginType != GoldenItemOriginRecorded ||
		reloadedParent.ItemStatus != GoldenItemStatusActive ||
		reloadedParent.VerificationMode != VerificationModeBaselineDiff ||
		reloadedParent.StrictMockMatch {
		t.Fatalf("unexpected default fields on RECORDED item: %+v", reloadedParent)
	}
	summary := reloadedParent.ToSummary()
	if summary.OriginType != GoldenItemOriginRecorded || summary.ItemStatus != GoldenItemStatusActive || summary.VerificationMode != VerificationModeBaselineDiff {
		t.Fatalf("unexpected ToSummary defaults: %+v", summary)
	}

	child := GoldenSuiteItem{
		SuiteID:            suite.ID,
		OrderNo:            2,
		Name:               "child-mutated",
		OriginType:         GoldenItemOriginMutated,
		ItemStatus:         GoldenItemStatusDraft,
		ParentItemID:       &parent.ID,
		MutationPatchJSON:  datatypes.JSON(`[{"target_scope":"REQ","field_path":"amount","action":"SET","old_value":100,"new_value":-1}]`),
		VerificationMode:   VerificationModeAssertionOnly,
		AssertionRulesJSON: datatypes.JSON(`[{"target":"STATUS_CODE","operator":"EQ","expected":4001}]`),
		StrictMockMatch:    true,
		ServiceName:        "order.v1.OrderService",
		Operation:          "CreateOrder",
		RawReqPacket:       []byte("mutated-req"),
		RawRspPacket:       []byte{},
	}
	if err := db.Create(&child).Error; err != nil {
		t.Fatalf("create child mutated GoldenSuiteItem failed: %v", err)
	}
	childSummary := child.ToSummary()
	if childSummary.OriginType != GoldenItemOriginMutated ||
		childSummary.ItemStatus != GoldenItemStatusDraft ||
		childSummary.ParentItemID == nil || *childSummary.ParentItemID != parent.ID ||
		childSummary.VerificationMode != VerificationModeAssertionOnly ||
		!childSummary.StrictMockMatch {
		t.Fatalf("ToSummary did not expose ADR-39 fields properly: %+v", childSummary)
	}

	// CHECK constraints must reject invalid enum values
	if err := db.Exec(`UPDATE contract_golden_suite_items SET origin_type = 'INVALID' WHERE id = ?`, child.ID).Error; err == nil {
		t.Fatalf("expected chk_contract_golden_item_origin to reject INVALID")
	}
	if err := db.Exec(`UPDATE contract_golden_suite_items SET item_status = 'INVALID' WHERE id = ?`, child.ID).Error; err == nil {
		t.Fatalf("expected chk_contract_golden_item_status to reject INVALID")
	}
	if err := db.Exec(`UPDATE contract_golden_suite_items SET verification_mode = 'INVALID' WHERE id = ?`, child.ID).Error; err == nil {
		t.Fatalf("expected chk_contract_golden_item_verify_mode to reject INVALID")
	}

	// Deleting parent must ON DELETE SET NULL on child.parent_item_id while keeping child self-contained
	if err := db.Delete(&parent).Error; err != nil {
		t.Fatalf("delete parent item failed: %v", err)
	}
	var reloadedChild GoldenSuiteItem
	if err := db.First(&reloadedChild, child.ID).Error; err != nil {
		t.Fatalf("child item should survive parent delete, got err: %v", err)
	}
	if reloadedChild.ParentItemID != nil {
		t.Fatalf("expected child parent_item_id == nil after parent delete, got %v", *reloadedChild.ParentItemID)
	}

	// Verify ReplayItem ADR-39 columns
	agent := Agent{ProductID: 1, Name: "ag-adr39", Endpoint: "127.0.0.1:19091", Scope: ScopeShared, Status: "ONLINE"}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("create agent failed: %v", err)
	}
	task := ReplayTask{
		ProductID:     1,
		TaskNo:        "TASK_ADR39_SCHEMA",
		Name:          "schema-test",
		TriggerSource: TriggerSourceSingleDebug,
		OwnerID:       1,
		ArchProcessID: ap.ID,
		AgentID:       agent.ID,
	}
	if err := db.Create(&task).Error; err != nil {
		t.Fatalf("create ReplayTask failed: %v", err)
	}
	rItem := ReplayItem{
		TaskID:            task.ID,
		SuiteItemID:       &child.ID,
		SeqNo:             1,
		ServiceName:       child.ServiceName,
		Operation:         child.Operation,
		ResultStatus:      ReplayResultPass,
		ReqFingerprint:    "abc123",
		VerificationMode:  VerificationModeAssertionOnly,
		AssertionResults:  datatypes.JSON(`[{"rule_index":0,"target":"SCHEMA","operator":"VALID","passed":true}]`),
		MockMatchWarnings: datatypes.JSON(`[{"code":"SCOPED_SEQ_FALLBACK_ON_MUTATED","service_name":"svc","operation":"op","tier":"SCOPED_SEQ_HIT","message":"warn"}]`),
	}
	if err := db.Create(&rItem).Error; err != nil {
		t.Fatalf("create ReplayItem with ADR-39 fields failed: %v", err)
	}
	var gotRItem ReplayItem
	if err := db.First(&gotRItem, rItem.ID).Error; err != nil {
		t.Fatalf("reload ReplayItem failed: %v", err)
	}
	if gotRItem.ReqFingerprint != "abc123" || gotRItem.VerificationMode != VerificationModeAssertionOnly {
		t.Fatalf("unexpected ReplayItem ADR-39 fields: %+v", gotRItem)
	}
}
