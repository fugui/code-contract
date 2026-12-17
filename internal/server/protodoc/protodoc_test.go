package protodoc_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"code-contract/internal/server/decoder"
	"code-contract/internal/server/protodoc"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/crosrpc"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func setupIsolatedProtoDocDB(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("TEST_DB_DSN") == "" {
		t.Skip("TEST_DB_DSN 未配置，跳过数据库隔离测试")
	}
	db := testutil.SetupContractDB(t)
	return db
}

func compileTestProtoSchema(t *testing.T, name string, files map[string]string) (*models.ProtoSchema, *decoder.CompileProtoOutput) {
	t.Helper()
	out, err := decoder.CompileProtoBundle(context.Background(), nil, decoder.CompileProtoBundleInput{
		Name:     name,
		Category: models.ProtoCategoryBusiness,
		Files:    files,
	})
	if err != nil {
		t.Fatalf("CompileProtoBundle 失败: %v", err)
	}
	filesJSON, err := json.Marshal(out.OwnProtoFiles)
	if err != nil {
		t.Fatalf("Marshal OwnProtoFiles 失败: %v", err)
	}
	schema := &models.ProtoSchema{
		ID:              101,
		Name:            name,
		Version:         1,
		Category:        models.ProtoCategoryBusiness,
		SourceType:      models.ProtoSourceOnlineCompile,
		FileName:        name + ".pb",
		FileSHA256:      "abc123",
		FileSize:        len(out.DescriptorBytes),
		DescriptorBytes: out.DescriptorBytes,
		IsActive:        true,
		ProtoFileCount:  len(out.OwnProtoFiles),
		ServiceCount:    1,
		OperationCount:  len(out.Operations),
		ProtoFiles:      datatypes.JSON(filesJSON),
	}
	return schema, out
}

func buildTestCrosReqPacket(service, op string, payload []byte) []byte {
	sessionHead := make([]byte, crosrpc.ReqHeadMinLen)
	binary.BigEndian.PutUint16(sessionHead[0:2], 1)
	binary.BigEndian.PutUint16(sessionHead[2:4], crosrpc.ReqHeadMinLen)
	copy(sessionHead[8:72], []byte(service))
	copy(sessionHead[72:136], []byte(op))
	sessionHead[136] = crosrpc.ReqTypeSync

	comm := crosrpc.CommHead{
		TransportProto: crosrpc.TransportTCP,
		SNO:            202601,
		Length:         uint32(crosrpc.ReqHeadMinLen + len(payload)),
		HeadLen:        crosrpc.ReqHeadMinLen,
		MsgType:        crosrpc.MsgTypeReq,
		IsPacked:       1,
	}
	copy(comm.Magic[:], []byte(crosrpc.MagicPrefix))

	out := make([]byte, 0, crosrpc.CommHeadLen+len(sessionHead)+len(payload))
	out = append(out, comm.Marshal()...)
	out = append(out, sessionHead...)
	out = append(out, payload...)
	return out
}

func buildTestCrosRspPacket(service, op string, payload []byte) []byte {
	rspHeadLen := 156
	sessionHead := make([]byte, rspHeadLen)
	binary.BigEndian.PutUint16(sessionHead[0:2], 1)
	binary.BigEndian.PutUint16(sessionHead[2:4], uint16(rspHeadLen))
	copy(sessionHead[24:88], []byte(service))
	copy(sessionHead[88:152], []byte(op))

	comm := crosrpc.CommHead{
		TransportProto: crosrpc.TransportTCP,
		SNO:            202601,
		Length:         uint32(rspHeadLen + len(payload)),
		HeadLen:        uint16(rspHeadLen),
		MsgType:        crosrpc.MsgTypeRsp,
		IsPacked:       1,
	}
	copy(comm.Magic[:], []byte(crosrpc.MagicPrefix))

	out := make([]byte, 0, crosrpc.CommHeadLen+len(sessionHead)+len(payload))
	out = append(out, comm.Marshal()...)
	out = append(out, sessionHead...)
	out = append(out, payload...)
	return out
}

func findProtoLine(src, substr string) int {
	for idx, line := range strings.Split(src, "\n") {
		if strings.Contains(line, substr) {
			return idx + 1
		}
	}
	return 0
}

func TestExtractDocs_ServiceMethodEnumTagsAndSourceLineAnchors(t *testing.T) {
	orderProto := `syntax = "proto3";
package demo.order.v1;

// 订单流转状态枚举字典
enum OrderStatus {
  ORDER_STATUS_UNSPECIFIED = 0; // 未指定默认状态
  ORDER_STATUS_PAID = 1; // 已支付待发货
  // @deprecated 请改用 ORDER_STATUS_PAID
  ORDER_STATUS_LEGACY = 2 [deprecated = true];
}

message OrderItem {
  int64 sku_id = 1; // 商品 SKU 编号
  int32 quantity = 2;
}

// 创建订单请求
message CreateOrderReq {
  int64 order_id = 1; // 全局订单唯一 ID
  OrderStatus status = 2;
  repeated OrderItem items = 3;
  map<string, string> ext_attrs = 4; // 扩展透传属性
  oneof discount_choice {
    // 优惠券编码
    string coupon_code = 5;
    int64 point_amount = 6;
  }
}

message CreateOrderRsp {
  int32 code = 1;
  OrderStatus final_status = 2;
}

// 订单交易核心服务
// 负责下单创建与库存预占流转
// @owner team-order
// @deprecated 老版创建入口，请逐步迁移至 OrderServiceV2
// @error_code ORDER_NOT_FOUND 404 订单不存在
// @error_code ERR_QUOTA 429 - 超出单日创建配额
service OrderService {
  // 创建标准交易订单
  // @owner alice.order
  // @error_code INVALID_SKU 400 无效的商品 SKU
  rpc CreateOrder(CreateOrderReq) returns (CreateOrderRsp);
}
`
	schema, _ := compileTestProtoSchema(t, "order-doc-suite", map[string]string{
		"order.proto": orderProto,
	})

	symbols, hasSourceInfo, err := protodoc.ExtractSymbols(schema)
	if err != nil {
		t.Fatalf("ExtractSymbols 失败: %v", err)
	}
	if !hasSourceInfo {
		t.Fatalf("预期存在 SourceCodeInfo，实际 hasSourceInfo=false")
	}

	byKindFull := make(map[string]models.ProtoDocSymbol)
	for _, s := range symbols {
		byKindFull[s.SymbolKind+":"+s.FullName] = s
	}

	svcSym, ok := byKindFull[models.DocSymbolService+":demo.order.v1.OrderService"]
	if !ok {
		t.Fatalf("未提取到 Service 符号: %+v", symbols)
	}
	if !strings.Contains(svcSym.LeadingComments, "订单交易核心服务") {
		t.Errorf("Service LeadingComments 未包含中文说明: %q", svcSym.LeadingComments)
	}
	if svcSym.OwnerTag != "team-order" {
		t.Errorf("预期 Service OwnerTag=team-order, 实际=%q", svcSym.OwnerTag)
	}
	if !svcSym.IsDeprecated || !strings.Contains(svcSym.DeprecationReason, "OrderServiceV2") {
		t.Errorf("预期 Service IsDeprecated=true 且保留原因，实际 is_dep=%v reason=%q", svcSym.IsDeprecated, svcSym.DeprecationReason)
	}
	wantSvcLine := findProtoLine(orderProto, "service OrderService")
	if svcSym.StartLine != wantSvcLine {
		t.Errorf("预期 Service StartLine=%d, 实际=%d", wantSvcLine, svcSym.StartLine)
	}

	var svcErrs []protodoc.ErrorCodeDoc
	if err := json.Unmarshal(svcSym.ErrorCodesJSON, &svcErrs); err != nil || len(svcErrs) != 2 {
		t.Fatalf("预期解析到 2 条 Service @error_code，实际 len=%d err=%v raw=%s", len(svcErrs), err, string(svcSym.ErrorCodesJSON))
	}
	if svcErrs[0].Code != "ORDER_NOT_FOUND" || svcErrs[0].HttpOrCrosCode != "404" || svcErrs[0].Description != "订单不存在" {
		t.Errorf("首条 error_code 解析不符: %+v", svcErrs[0])
	}
	if svcErrs[1].Code != "ERR_QUOTA" || svcErrs[1].HttpOrCrosCode != "429" || svcErrs[1].Description != "超出单日创建配额" {
		t.Errorf("次条 error_code（带 - 分隔符）解析不符: %+v", svcErrs[1])
	}

	methodSym, ok := byKindFull[models.DocSymbolMethod+":demo.order.v1.OrderService.CreateOrder"]
	if !ok {
		t.Fatalf("未提取到 Method 符号")
	}
	wantMethodLine := findProtoLine(orderProto, "rpc CreateOrder")
	if methodSym.StartLine != wantMethodLine {
		t.Errorf("预期 Method StartLine=%d, 实际=%d", wantMethodLine, methodSym.StartLine)
	}
	if methodSym.OwnerTag != "alice.order" {
		t.Errorf("预期 Method OwnerTag=alice.order, 实际=%q", methodSym.OwnerTag)
	}

	enumSym, ok := byKindFull[models.DocSymbolEnum+":demo.order.v1.OrderStatus"]
	if !ok {
		t.Fatalf("未提取到 Enum 符号")
	}
	var enumMeta []protodoc.EnumValueDoc
	if err := json.Unmarshal(enumSym.FieldsMetaJSON, &enumMeta); err != nil || len(enumMeta) != 3 {
		t.Fatalf("预期 Enum 提取 3 个枚举值，实际 len=%d err=%v", len(enumMeta), err)
	}
	if enumMeta[1].Comment != "已支付待发货" {
		t.Errorf("预期 EnumValue 尾行注释='已支付待发货', 实际=%q", enumMeta[1].Comment)
	}
	if !enumMeta[2].IsDeprecated {
		t.Errorf("预期 ORDER_STATUS_LEGACY IsDeprecated=true")
	}

	reqMsgSym, ok := byKindFull[models.DocSymbolMessage+":demo.order.v1.CreateOrderReq"]
	if !ok {
		t.Fatalf("未提取到 Message 符号 CreateOrderReq")
	}
	var msgMeta protodoc.MessageDocMeta
	if err := json.Unmarshal(reqMsgSym.FieldsMetaJSON, &msgMeta); err != nil {
		t.Fatalf("解析 CreateOrderReq FieldsMetaJSON 失败: %v", err)
	}
	foundOrderID := false
	foundMap := false
	foundOneof := false
	for _, f := range msgMeta.Fields {
		if f.Name == "order_id" && f.Comment == "全局订单唯一 ID" && f.StartLine == findProtoLine(orderProto, "int64 order_id = 1") {
			foundOrderID = true
		}
		if f.Name == "ext_attrs" && f.IsMap && f.MapKeyType == "string" && f.MapValueType == "string" {
			foundMap = true
		}
		if f.Name == "coupon_code" && f.OneofGroup == "discount_choice" && strings.Contains(f.Comment, "优惠券编码") {
			foundOneof = true
		}
	}
	if !foundOrderID || !foundMap || !foundOneof {
		t.Errorf("字段解析未完整命中 order_id=%v map=%v oneof=%v fields=%+v", foundOrderID, foundMap, foundOneof, msgMeta.Fields)
	}

	// 验证手工剥离 SourceCodeInfo (.pb 无源码信息场景) 平滑降级
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(schema.DescriptorBytes, &fds); err != nil {
		t.Fatalf("Unmarshal fds 失败: %v", err)
	}
	for _, f := range fds.File {
		f.SourceCodeInfo = nil
	}
	strippedBytes, _ := proto.Marshal(&fds)
	strippedSchema := *schema
	strippedSchema.DescriptorBytes = strippedBytes

	strippedSyms, strippedHasInfo, err := protodoc.ExtractSymbols(&strippedSchema)
	if err != nil {
		t.Fatalf("无 SourceCodeInfo 降级提取失败: %v", err)
	}
	if strippedHasInfo {
		t.Errorf("无 SourceCodeInfo 时预期 hasSourceInfo=false")
	}
	if len(strippedSyms) != len(symbols) {
		t.Errorf("降级提取符号总数不匹配: want=%d got=%d", len(symbols), len(strippedSyms))
	}
}

func TestBuildDefaultAndGoldenJSON_CycleAndDepth12Guard(t *testing.T) {
	cycleProto := `syntax = "proto3";
package demo.tree.v1;

enum Color {
  COLOR_UNSPECIFIED = 0;
  COLOR_BLUE = 1;
}

message TreeNode {
  int64 node_id = 1;
  uint64 version = 2;
  string title = 3;
  Color color = 4;
  repeated TreeNode children = 5;
  TreeNode parent = 6;
}

message D1 { int64 v = 1; D2 next = 2; }
message D2 { D3 next = 1; }
message D3 { D4 next = 1; }
message D4 { D5 next = 1; }
message D5 { D6 next = 1; }
message D6 { D7 next = 1; }
message D7 { D8 next = 1; }
message D8 { D9 next = 1; }
message D9 { D10 next = 1; }
message D10 { D11 next = 1; }
message D11 { D12 next = 1; }
message D12 { D13 next = 1; }
message D13 { D14 next = 1; }
message D14 { D15 next = 1; }
message D15 { string leaf = 1; }

message WalkReq {
  TreeNode root = 1;
  D1 deep = 2;
}

message WalkRsp {
  int64 matched_count = 1;
  string summary = 2;
}

service TreeService {
  rpc Walk(WalkReq) returns (WalkRsp);
}
`
	schema, _ := compileTestProtoSchema(t, "tree-cycle-suite", map[string]string{
		"tree.proto": cycleProto,
	})

	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(schema.DescriptorBytes, &fds); err != nil {
		t.Fatalf("Unmarshal fds 失败: %v", err)
	}
	files, err := protodesc.NewFiles(&fds)
	if err != nil {
		t.Fatalf("protodesc.NewFiles 失败: %v", err)
	}
	walkReqDesc, err := files.FindDescriptorByName("demo.tree.v1.WalkReq")
	if err != nil {
		t.Fatalf("未找到 WalkReq 描述符: %v", err)
	}
	reqMsgDesc, ok := walkReqDesc.(protoreflect.MessageDescriptor)
	if !ok {
		t.Fatalf("WalkReq 不是 MessageDescriptor")
	}

	defJSON, err := protodoc.BuildDefaultMessageJSON(reqMsgDesc)
	if err != nil {
		t.Fatalf("BuildDefaultMessageJSON 失败: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(defJSON, &parsed); err != nil {
		t.Fatalf("默认 JSON 非法: %v raw=%s", err, string(defJSON))
	}
	rootObj, ok := parsed["root"].(map[string]any)
	if !ok {
		t.Fatalf("缺少 root 字段: %+v", parsed)
	}
	// int64/uint64 依 Protobuf JSON 规范输出 string
	if _, isStr := rootObj["node_id"].(string); !isStr {
		t.Errorf("预期 int64 node_id 输出 string，实际 %T (%v)", rootObj["node_id"], rootObj["node_id"])
	}
	if _, isStr := rootObj["version"].(string); !isStr {
		t.Errorf("预期 uint64 version 输出 string，实际 %T (%v)", rootObj["version"], rootObj["version"])
	}
	if colorVal, _ := rootObj["color"].(string); colorVal != "COLOR_UNSPECIFIED" {
		t.Errorf("预期枚举 color 默认输出 COLOR_UNSPECIFIED，实际 %v", rootObj["color"])
	}

	// 验证 14 层嵌套被截断 (deep.next... 不应包含 leaf)
	if strings.Contains(string(defJSON), `"leaf"`) {
		t.Errorf("预期 depth > 12 时截断 D1..D15 链条，但输出仍包含 leaf: %s", string(defJSON))
	}

	// 若未配置 Postgres，已完成核心纯 AST 循环测试
	if os.Getenv("TEST_DB_DSN") == "" {
		return
	}

	db := setupIsolatedProtoDocDB(t)
	_, verPool := testutil.SeedDefaultPool(t, db, "PDOC_TREE")
	schema.ID = 0
	schema.ProductID = verPool.ProductID
	schema.VersionID = verPool.ID
	if err := db.Create(schema).Error; err != nil {
		t.Fatalf("插入 ProtoSchema 失败: %v", err)
	}
	if _, err := protodoc.RebuildForSchema(db, schema); err != nil {
		t.Fatalf("RebuildForSchema 失败: %v", err)
	}

	// 构造真实 protobuf 请求与应答二进制负载
	dynReq := dynamicpb.NewMessage(reqMsgDesc)
	dynReq.Set(reqMsgDesc.Fields().ByName("root"), func() protoreflect.Value {
		treeDesc := reqMsgDesc.Fields().ByName("root").Message()
		node := dynamicpb.NewMessage(treeDesc)
		node.Set(treeDesc.Fields().ByName("node_id"), protoreflect.ValueOfInt64(9007199254740991))
		node.Set(treeDesc.Fields().ByName("title"), protoreflect.ValueOfString("根节点-黄金样本"))
		node.Set(treeDesc.Fields().ByName("color"), protoreflect.ValueOfEnum(1))
		return protoreflect.ValueOfMessage(node)
	}())
	rawReqPayload, _ := proto.Marshal(dynReq)

	walkRspDesc, _ := files.FindDescriptorByName("demo.tree.v1.WalkRsp")
	rspMsgDesc := walkRspDesc.(protoreflect.MessageDescriptor)
	dynRsp := dynamicpb.NewMessage(rspMsgDesc)
	dynRsp.Set(rspMsgDesc.Fields().ByName("matched_count"), protoreflect.ValueOfInt64(42))
	dynRsp.Set(rspMsgDesc.Fields().ByName("summary"), protoreflect.ValueOfString("黄金样本命中"))
	rawRspPayload, _ := proto.Marshal(dynRsp)

	pg := models.ArchProcessGroup{ProductID: verPool.ProductID, Code: "PG_DOC_TEST", Name: "文档测试进程组"}
	if err := db.Create(&pg).Error; err != nil {
		t.Fatalf("创建 ArchProcessGroup 失败: %v", err)
	}
	archProc := models.ArchProcess{ProductID: verPool.ProductID, GroupID: models.Uint64Ptr(pg.ID), Code: "sut-doc-proc", Name: "文档测试进程"}
	if err := db.Create(&archProc).Error; err != nil {
		t.Fatalf("创建 ArchProcess 失败: %v", err)
	}

	activeSuite := models.GoldenSuite{
		ProductID:     verPool.ProductID,
		Code:          "GOLDEN-ACTIVE-01",
		Name:          "现网核心黄金集",
		ArchProcessID: archProc.ID,
		Status:        models.GoldenSuiteStatusActive,
	}
	archivedSuite := models.GoldenSuite{
		ProductID:     verPool.ProductID,
		Code:          "GOLDEN-ARCHIVED-02",
		Name:          "已归档基线集",
		ArchProcessID: archProc.ID,
		Status:        models.GoldenSuiteStatusArchived,
	}
	if err := db.Create(&activeSuite).Error; err != nil {
		t.Fatalf("创建 ACTIVE GoldenSuite 失败: %v", err)
	}
	if err := db.Create(&archivedSuite).Error; err != nil {
		t.Fatalf("创建 ARCHIVED GoldenSuite 失败: %v", err)
	}

	reqPkt := buildTestCrosReqPacket("demo.tree.v1.TreeService", "Walk", rawReqPayload)
	rspPkt := buildTestCrosRspPacket("demo.tree.v1.TreeService", "Walk", rawRspPayload)
	if err := db.Create(&models.GoldenSuiteItem{
		SuiteID:      activeSuite.ID,
		OrderNo:      1,
		Name:         "活跃回归基准",
		ServiceName:  "demo.tree.v1.TreeService",
		Operation:    "Walk",
		RawReqPacket: reqPkt,
		RawRspPacket: rspPkt,
	}).Error; err != nil {
		t.Fatalf("创建 ACTIVE GoldenSuiteItem 失败: %v", err)
	}
	if err := db.Create(&models.GoldenSuiteItem{
		SuiteID:      archivedSuite.ID,
		OrderNo:      1,
		Name:         "已归档不应展示",
		ServiceName:  "demo.tree.v1.TreeService",
		Operation:    "Walk",
		RawReqPacket: reqPkt,
		RawRspPacket: rspPkt,
	}).Error; err != nil {
		t.Fatalf("创建 ARCHIVED GoldenSuiteItem 失败: %v", err)
	}

	detail, err := protodoc.GetServiceDocDetailForProduct(db, verPool.ProductID, "demo.tree.v1.TreeService", &schema.ID)
	if err != nil {
		t.Fatalf("GetServiceDocDetail 失败: %v", err)
	}
	if len(detail.Methods) != 1 {
		t.Fatalf("预期 1 个方法，实际 %d", len(detail.Methods))
	}
	gs := detail.Methods[0].GoldenSamples
	if len(gs) != 1 || gs[0].SuiteCode != "GOLDEN-ACTIVE-01" {
		t.Fatalf("预期仅关联 ACTIVE 黄金样本，实际 %+v", gs)
	}
	if gs[0].DecodeStatus != "DECODED_JSON" {
		t.Errorf("预期黄金样本 DecodeStatus=DECODED_JSON，实际 %q", gs[0].DecodeStatus)
	}
	if !strings.Contains(string(gs[0].ReqJSON), "根节点-黄金样本") || !strings.Contains(string(gs[0].RspJSON), "黄金样本命中") {
		t.Errorf("解码后的黄金 JSON 内容缺失: req=%s rsp=%s", string(gs[0].ReqJSON), string(gs[0].RspJSON))
	}
}

func TestServiceDocGoldenCoverage_O1QueriesAndZeroBytea(t *testing.T) {
	db := setupIsolatedProtoDocDB(t)
	_, verPool := testutil.SeedDefaultPool(t, db, "PDOC_COV")

	// 构造含 2 个方法的服务（Walk 已覆盖，List 未覆盖）
	treeProto := `syntax = "proto3";
package demo.cov.v1;
message Req { string id = 1; }
message Rsp { string ok = 1; }
service CovService {
  rpc Walk (Req) returns (Rsp);
  rpc List (Req) returns (Rsp);
}`
	schema, _ := compileTestProtoSchema(t, "cov-proto", map[string]string{
		"cov/v1/cov.proto": treeProto,
	})
	schema.ID = 0
	schema.ProductID = verPool.ProductID
	schema.VersionID = verPool.ID
	if err := db.Create(schema).Error; err != nil {
		t.Fatalf("create schema: %v", err)
	}

	grp := models.ArchProcessGroup{ProductID: verPool.ProductID, Code: "GRP_COV", Name: "Cov 组"}
	_ = db.Create(&grp).Error
	ap := models.ArchProcess{ProductID: verPool.ProductID, GroupID: models.Uint64Ptr(grp.ID), Code: "PROC_COV", Name: "Cov 进程", DefaultListenPort: 19301}
	_ = db.Create(&ap).Error
	agt := models.Agent{ProductID: verPool.ProductID, Name: "Agt-Cov", Endpoint: "http://127.0.0.1:19302", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	_ = db.Create(&agt).Error

	activeSuite := models.GoldenSuite{ProductID: verPool.ProductID, Code: "GS-COV-ACTIVE", Name: "生效套件", ArchProcessID: ap.ID, Status: models.GoldenSuiteStatusActive, ItemCount: 1}
	archivedSuite := models.GoldenSuite{ProductID: verPool.ProductID, Code: "GS-COV-ARCH", Name: "归档套件", ArchProcessID: ap.ID, Status: models.GoldenSuiteStatusArchived, ItemCount: 1}
	_ = db.Create(&activeSuite).Error
	_ = db.Create(&archivedSuite).Error

	_ = db.Create(&models.GoldenSuiteItem{SuiteID: activeSuite.ID, OrderNo: 1, ServiceName: "demo.cov.v1.CovService", Operation: "Walk", RawReqPacket: []byte{1}, RawRspPacket: []byte{2}}).Error
	_ = db.Create(&models.GoldenSuiteItem{SuiteID: archivedSuite.ID, OrderNo: 1, ServiceName: "demo.cov.v1.CovService", Operation: "List", RawReqPacket: []byte{1}, RawRspPacket: []byte{2}}).Error

	// 权威终态任务 (GOLDEN_SUITE) + 在途任务 (result_status='') + SINGLE_DEBUG 噪音
	authTask := models.ReplayTask{ProductID: verPool.ProductID, TaskNo: "T_COV_1", Name: "权威回归", TriggerSource: models.TriggerSourceGoldenSuite, ArchProcessID: ap.ID, AgentID: agt.ID, LifecycleState: "COMPLETED", ResultStatus: models.ReplayResultPass}
	_ = db.Create(&authTask).Error
	_ = db.Create(&models.ReplayItem{TaskID: authTask.ID, SeqNo: 1, ServiceName: "demo.cov.v1.CovService", Operation: "Walk", ResultStatus: models.ReplayResultPass}).Error

	debugTask := models.ReplayTask{ProductID: verPool.ProductID, TaskNo: "T_COV_DBG", Name: "单包噪音", TriggerSource: models.TriggerSourceSingleDebug, ArchProcessID: ap.ID, AgentID: agt.ID, LifecycleState: "COMPLETED", ResultStatus: models.ReplayResultFailed}
	_ = db.Create(&debugTask).Error
	_ = db.Create(&models.ReplayItem{TaskID: debugTask.ID, SeqNo: 1, ServiceName: "demo.cov.v1.CovService", Operation: "List", ResultStatus: models.ReplayResultFailed}).Error

	// 注册 GORM 查询回调验证 AggregateServiceGoldenCoverage SQL <= 2 条且零 bytea 列投影
	var sqlCount int
	var byteaHit bool
	cbName := "test_protodoc_cov_counter"
	_ = db.Callback().Query().After("gorm:query").Register(cbName, func(tx *gorm.DB) {
		sqlCount++
		sqlLower := strings.ToLower(tx.Statement.SQL.String())
		if strings.Contains(sqlLower, "raw_req_packet") || strings.Contains(sqlLower, "raw_rsp_packet") || strings.Contains(sqlLower, "raw_actual_packet") {
			byteaHit = true
		}
	})
	defer func() {
		_ = db.Callback().Query().Remove(cbName)
	}()

	cov, methodStatus, err := protodoc.AggregateServiceGoldenCoverageForProduct(db, verPool.ProductID, "demo.cov.v1.CovService", 2)
	if err != nil {
		t.Fatalf("AggregateServiceGoldenCoverage failed: %v", err)
	}
	if sqlCount > 2 {
		t.Fatalf("覆盖率聚合 SQL 次数必须为常数 <= 2，实际 %d", sqlCount)
	}
	if byteaHit {
		t.Fatalf("覆盖率聚合严禁投影 raw_*_packet bytea 列")
	}
	if cov.CoveredMethodCount != 1 || cov.TotalMethodCount != 2 || cov.ActiveSuiteCount != 1 {
		t.Fatalf("期望 1/2 方法覆盖且 1 个 ACTIVE 套件，实际 %+v", cov)
	}
	if cov.LatestRegressionStatus != models.ReplayResultPass {
		t.Fatalf("期望服务最近权威回归态为 PASS，实际 %q", cov.LatestRegressionStatus)
	}
	if methodStatus["Walk"] != models.ReplayResultPass || methodStatus["List"] != "" {
		t.Fatalf("期望 Walk=PASS, List='' (排除 SINGLE_DEBUG)，实际 %+v", methodStatus)
	}

	detail, err := protodoc.GetServiceDocDetailForProduct(db, verPool.ProductID, "demo.cov.v1.CovService", &schema.ID)
	if err != nil {
		t.Fatalf("GetServiceDocDetail failed: %v", err)
	}
	if detail.GoldenCoverage == nil || detail.GoldenCoverage.CoveredMethodCount != 1 {
		t.Fatalf("GetServiceDocDetail 未投射 GoldenCoverage: %+v", detail.GoldenCoverage)
	}
}

func TestExportProtoDocsMarkdown_HeadersAndSections(t *testing.T) {
	db := setupIsolatedProtoDocDB(t)
	_, verPool := testutil.SeedDefaultPool(t, db, "PDOC_EXP")

	payProto := `syntax = "proto3";
package demo.pay.v1;

enum PayChannel {
  PAY_CHANNEL_UNSPECIFIED = 0; // 未定义渠道
  PAY_CHANNEL_WECHAT = 1; // 微信支付
}

message PayReq {
  int64 pay_id = 1; // 支付流水号
  PayChannel channel = 2; // 渠道选择
}

message PayRsp {
  bool accepted = 1;
}

// 支付统一网关服务
// @owner team-pay
// @error_code PAY_TIMEOUT 504 渠道网关超时
service PaymentService {
  // 发起收单支付
  // @error_code PAY_BAL_LOW 402 账户余额不足
  rpc SubmitPay(PayReq) returns (PayRsp);
}
`
	schema, _ := compileTestProtoSchema(t, "pay-doc-suite", map[string]string{
		"pay.proto": payProto,
	})
	schema.ID = 0
	schema.ProductID = verPool.ProductID
	schema.VersionID = verPool.ID
	if err := db.Create(schema).Error; err != nil {
		t.Fatalf("创建 ProtoSchema 失败: %v", err)
	}
	if _, err := protodoc.RebuildForSchema(db, schema); err != nil {
		t.Fatalf("RebuildForSchema 失败: %v", err)
	}

	filename, md, err := protodoc.ExportMarkdown(db, protodoc.ExportMarkdownRequest{
		ProductID:   verPool.ProductID,
		ServiceName: "demo.pay.v1.PaymentService",
		SchemaID:    &schema.ID,
		Format:      "markdown",
	})
	if err != nil {
		t.Fatalf("ExportMarkdown 失败: %v", err)
	}
	if !strings.HasSuffix(filename, ".md") || strings.ContainsAny(filename, "/\\") {
		t.Errorf("导出文件名不合法: %q", filename)
	}
	for _, want := range []string{
		"demo.pay.v1.PaymentService",
		"SubmitPay",
		"team-pay",
		"PAY_TIMEOUT",
		"PAY_BAL_LOW",
		"PayChannel",
		"PAY_CHANNEL_WECHAT",
		"微信支付",
		"```json",
		"pay_id",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown 导出缺少期望章节/字段 %q", want)
		}
	}
	if strings.Contains(md, "RawReqPacket") || strings.Contains(md, "RawRspPacket") {
		t.Errorf("Markdown 导出不应泄露原始二进制字段名/字节流")
	}
}

func TestResolveRepoSubsystemSlug_FallbackRules(t *testing.T) {
	cases := []struct {
		name string
		repo models.GitRepo
		want string
	}{
		{
			name: "优先取 ExportTargetSubsystem",
			repo: models.GitRepo{
				ExportTargetSubsystem: " trade ",
				SubsystemSlug:         "legacy-trade",
			},
			want: "trade",
		},
		{
			name: "ExportTargetSubsystem 为空时回退 SubsystemSlug",
			repo: models.GitRepo{
				ExportTargetSubsystem: "   ",
				SubsystemSlug:         " sandbox-common ",
			},
			want: "sandbox-common",
		},
		{
			name: "忽略 _unassigned 占位符",
			repo: models.GitRepo{
				ExportTargetSubsystem: "",
				SubsystemSlug:         "_unassigned",
			},
			want: "",
		},
		{
			name: "两者皆空返回空串",
			repo: models.GitRepo{},
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := protodoc.ResolveRepoSubsystemSlugForTest(tc.repo)
			if got != tc.want {
				t.Fatalf("ResolveRepoSubsystemSlugForTest(%+v) = %q, want %q", tc.repo, got, tc.want)
			}
		})
	}
}

func TestBuildDocTree_GitRepoSubsystemFallbackAndOrdering(t *testing.T) {
	db := setupIsolatedProtoDocDB(t)

	prod := models.PlatformArchElement{Identifier: "PROD_CORE", NameCn: "核心交易产品", NameEn: "PROD_CORE", Type: models.ArchElemTypeProduct}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("创建 Product 失败: %v", err)
	}
	sub := models.PlatformArchElement{Identifier: "SUB_CORE", NameCn: "核心交易子系统", NameEn: "SUB_CORE", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("创建 Subsystem 失败: %v", err)
	}
	fg := models.PlatformArchElement{Identifier: "FG_CORE", NameCn: "交易组", NameEn: "FG_CORE", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	if err := db.Create(&fg).Error; err != nil {
		t.Fatalf("创建 FunctionalGroup 失败: %v", err)
	}
	mod := models.PlatformArchElement{Identifier: "MOD_ORDER", NameCn: "订单模块", NameEn: "MOD_ORDER", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	if err := db.Create(&mod).Error; err != nil {
		t.Fatalf("创建 Module 失败: %v", err)
	}
	_, _ = models.EnsureArchProfile(db, prod.ID, mod, 1)
	if err := db.Create(&models.ModuleService{
		ProductID:       prod.ID,
		ModuleElementID: models.UintPtr(mod.ID),
		ServiceName:     "demo.order.v1.OrderCoreService",
	}).Error; err != nil {
		t.Fatalf("创建 ModuleService 失败: %v", err)
	}

	verPool := testutil.EnsureDefaultVersion(t, db, prod.ID)
	repoWithSlug := models.GitRepo{
		ProductID:             &prod.ID,
		VersionID:             verPool.ID,
		PlatformRepoID:        9001,
		Name:                  "sandbox-account-svc",
		RepoURL:               "https://git.example.com/sandbox/account.git",
		SubsystemSlug:         "sandbox-account",
		ExportTargetSubsystem: "sandbox-domain",
	}
	repoUnassigned := models.GitRepo{
		ProductID:      &prod.ID,
		VersionID:      verPool.ID,
		PlatformRepoID: 9002,
		Name:           "sandbox-misc-svc",
		RepoURL:        "https://git.example.com/sandbox/misc.git",
		SubsystemSlug:  "_unassigned",
	}
	if err := db.Create(&repoWithSlug).Error; err != nil {
		t.Fatalf("创建 repoWithSlug 失败: %v", err)
	}
	if err := db.Create(&repoUnassigned).Error; err != nil {
		t.Fatalf("创建 repoUnassigned 失败: %v", err)
	}

	makeSchema := func(name, pkg, svc string, gitRepoID *uint64) *models.ProtoSchema {
		src := "syntax = \"proto3\";\npackage " + pkg + ";\nmessage Req { string id = 1; }\nmessage Rsp { bool ok = 1; }\nservice " + svc + " { rpc Ping(Req) returns (Rsp); }\n"
		sc, _ := compileTestProtoSchema(t, name, map[string]string{svc + ".proto": src})
		sc.ID = 0
		sc.ProductID = prod.ID
		sc.VersionID = verPool.ID
		sc.GitRepoID = gitRepoID
		if err := db.Create(sc).Error; err != nil {
			t.Fatalf("创建 Schema %s 失败: %v", name, err)
		}
		if _, err := protodoc.RebuildForSchema(db, sc); err != nil {
			t.Fatalf("RebuildForSchema %s 失败: %v", name, err)
		}
		return sc
	}

	makeSchema("order-core-pb", "demo.order.v1", "OrderCoreService", &repoWithSlug.ID)
	makeSchema("account-pb", "demo.account.v1", "AccountService", &repoWithSlug.ID)
	makeSchema("misc-pb", "demo.misc.v1", "MiscService", &repoUnassigned.ID)

	tree, err := protodoc.BuildDocTree(db, protodoc.DocTreeQuery{ProductID: prod.ID, IncludeDeprecated: true})
	if err != nil {
		t.Fatalf("BuildDocTree 失败: %v", err)
	}
	if len(tree.Items) != 3 {
		t.Fatalf("预期 3 个子系统分组，实际 %d: %+v", len(tree.Items), tree.Items)
	}
	if tree.Items[0].Label != "核心交易子系统" || !strings.HasPrefix(tree.Items[0].NodeKey, "sub:") || strings.HasPrefix(tree.Items[0].NodeKey, "sub:slug:") || tree.Items[0].SubsystemID == nil {
		t.Errorf("第 1 组应为已认领架构子系统，实际=%+v", tree.Items[0])
	}
	if tree.Items[1].Label != "sandbox-domain" || tree.Items[1].NodeKey != "sub:slug:sandbox-domain" || tree.Items[1].SubsystemID != nil {
		t.Errorf("第 2 组应为 GitRepo clean 子系统回退组 sandbox-domain，实际=%+v", tree.Items[1])
	}
	if tree.Items[2].Label != "未认领公共与基础契约" || tree.Items[2].NodeKey != "sub:0" {
		t.Errorf("第 3 组应为未认领兜底组，实际=%+v", tree.Items[2])
	}

	searchTree, err := protodoc.BuildDocTree(db, protodoc.DocTreeQuery{
		ProductID:         prod.ID,
		IncludeDeprecated: true,
		Search:            "sandbox-domain",
	})
	if err != nil {
		t.Fatalf("BuildDocTree search 失败: %v", err)
	}
	if len(searchTree.Items) != 1 || searchTree.Items[0].Label != "sandbox-domain" {
		t.Fatalf("按仓库子系统名搜索应命中 sandbox-domain，实际=%+v", searchTree.Items)
	}
}

func TestBuildDocTree_ExcludeMethodsConsistency(t *testing.T) {
	db := setupIsolatedProtoDocDB(t)
	_, verPool := testutil.SeedDefaultPool(t, db, "PDOC_EXCL")

	src := `syntax = "proto3";
package demo.perf.v1;

message PingReq { string msg = 1; }
message PingRsp { string reply = 1; }

service PerfService {
  rpc Ping(PingReq) returns (PingRsp);
  rpc LegacyPing(PingReq) returns (PingRsp) {
    option deprecated = true;
  }
}
`
	sc, _ := compileTestProtoSchema(t, "perf-suite", map[string]string{"perf.proto": src})
	sc.ID = 0
	sc.ProductID = verPool.ProductID
	sc.VersionID = verPool.ID
	if err := db.Create(sc).Error; err != nil {
		t.Fatalf("创建 Schema 失败: %v", err)
	}
	if _, err := protodoc.RebuildForSchema(db, sc); err != nil {
		t.Fatalf("RebuildForSchema 失败: %v", err)
	}

	for _, incDep := range []bool{true, false} {
		fullTree, err := protodoc.BuildDocTree(db, protodoc.DocTreeQuery{
			ProductID:         verPool.ProductID,
			IncludeDeprecated: incDep,
			ExcludeMethods:    false,
		})
		if err != nil {
			t.Fatalf("BuildDocTree(ExcludeMethods=false, incDep=%v) 失败: %v", incDep, err)
		}
		liteTree, err := protodoc.BuildDocTree(db, protodoc.DocTreeQuery{
			ProductID:         verPool.ProductID,
			IncludeDeprecated: incDep,
			ExcludeMethods:    true,
		})
		if err != nil {
			t.Fatalf("BuildDocTree(ExcludeMethods=true, incDep=%v) 失败: %v", incDep, err)
		}

		if liteTree.TotalServices != fullTree.TotalServices ||
			liteTree.TotalMethods != fullTree.TotalMethods ||
			liteTree.DeprecatedCount != fullTree.DeprecatedCount {
			t.Fatalf("incDep=%v 聚合计数不一致: lite=%+v, full=%+v", incDep, liteTree, fullTree)
		}
		svcNode := liteTree.Items[0].Children[0].Children[0].Children[0]
		if svcNode.NodeType != "SERVICE" || len(svcNode.Children) != 0 {
			t.Fatalf("ExcludeMethods=true 时 SERVICE 节点不应包含 METHOD 子节点: %+v", svcNode)
		}
		fullSvcNode := fullTree.Items[0].Children[0].Children[0].Children[0]
		if svcNode.MethodCount != fullSvcNode.MethodCount || svcNode.DeprecatedCount != fullSvcNode.DeprecatedCount {
			t.Fatalf("incDep=%v SERVICE 节点计数不一致: lite=%+v, full=%+v", incDep, svcNode, fullSvcNode)
		}
	}
}

func TestDocTreeCache_HitInvalidationAndDBIsolation(t *testing.T) {
	db1 := setupIsolatedProtoDocDB(t)
	db2 := setupIsolatedProtoDocDB(t)
	_, ver1 := testutil.SeedDefaultPool(t, db1, "PDOC_CACHE1")

	src1 := `syntax = "proto3";
package demo.cache.v1;
message Req { string id = 1; }
message Rsp { bool ok = 1; }
service CacheAlphaService { rpc Get(Req) returns (Rsp); }
`
	sc1, _ := compileTestProtoSchema(t, "cache-alpha", map[string]string{"alpha.proto": src1})
	sc1.ID = 0
	sc1.ProductID = ver1.ProductID
	sc1.VersionID = ver1.ID
	if err := db1.Create(sc1).Error; err != nil {
		t.Fatalf("创建 sc1 失败: %v", err)
	}
	if _, err := protodoc.RebuildForSchema(db1, sc1); err != nil {
		t.Fatalf("RebuildForSchema sc1 失败: %v", err)
	}

	q := protodoc.DocTreeQuery{ProductID: ver1.ProductID, IncludeDeprecated: true, ExcludeMethods: true}
	entry1, err := protodoc.GetCachedDocTree(db1, q)
	if err != nil {
		t.Fatalf("首次 GetCachedDocTree 失败: %v", err)
	}
	entry2, err := protodoc.GetCachedDocTree(db1, q)
	if err != nil {
		t.Fatalf("二次 GetCachedDocTree 失败: %v", err)
	}
	if entry1 != entry2 || entry1.ETag == "" {
		t.Fatalf("预期缓存命中返回同一快照指针与非空 ETag")
	}

	// 另一个隔离库应返回独立空树，不得串用 db1 缓存
	otherEntry, err := protodoc.GetCachedDocTree(db2, q)
	if err != nil {
		t.Fatalf("db2 GetCachedDocTree 失败: %v", err)
	}
	if otherEntry.Response.TotalServices != 0 || otherEntry.ETag == entry1.ETag {
		t.Fatalf("隔离库缓存发生串扰: other=%+v", otherEntry.Response)
	}

	// 修改 db1 数据并重建符号，应自动失效并刷新 ETag
	src1Updated := `syntax = "proto3";
package demo.cache.v1;
message Req { string id = 1; }
message Rsp { bool ok = 1; }
service CacheAlphaService {
  rpc Get(Req) returns (Rsp);
  rpc List(Req) returns (Rsp);
}
`
	scUpdated, _ := compileTestProtoSchema(t, "cache-alpha", map[string]string{"alpha.proto": src1Updated})
	sc1.DescriptorBytes = scUpdated.DescriptorBytes
	sc1.FileSHA256 = scUpdated.FileSHA256
	if err := db1.Save(sc1).Error; err != nil {
		t.Fatalf("更新 sc1 失败: %v", err)
	}
	if _, err := protodoc.RebuildForSchema(db1, sc1); err != nil {
		t.Fatalf("重建 sc1 符号失败: %v", err)
	}

	entry3, err := protodoc.GetCachedDocTree(db1, q)
	if err != nil {
		t.Fatalf("重建后 GetCachedDocTree 失败: %v", err)
	}
	if entry3.ETag == entry1.ETag || entry3.Response.TotalMethods != 2 {
		t.Fatalf("预期 RebuildForSchema 后缓存失效并刷新: oldETag=%s newETag=%s methods=%d", entry1.ETag, entry3.ETag, entry3.Response.TotalMethods)
	}
}

func TestLoadExtraActiveFiles_CacheReuseAndRefresh(t *testing.T) {
	db := setupIsolatedProtoDocDB(t)
	_, verPool := testutil.SeedDefaultPool(t, db, "PDOC_EXTRA")

	srcA := `syntax = "proto3";
package demo.pool.v1;
message PoolReq { string k = 1; }
message PoolRsp { string v = 1; }
service PoolService { rpc Call(PoolReq) returns (PoolRsp); }
`
	scA, _ := compileTestProtoSchema(t, "pool-base", map[string]string{"pool.proto": srcA})
	scA.ID = 0
	scA.ProductID = verPool.ProductID
	scA.VersionID = verPool.ID
	if err := db.Create(scA).Error; err != nil {
		t.Fatalf("创建 scA 失败: %v", err)
	}

	files1 := protodoc.LoadExtraActiveFilesForProduct(db, verPool.ProductID, 0)
	files2 := protodoc.LoadExtraActiveFilesForProduct(db, verPool.ProductID, 0)
	if len(files1) != 1 || len(files2) != 1 || files1[0] != files2[0] {
		t.Fatalf("预期 LoadExtraActiveFiles 复用缓存中的 *protoregistry.Files 指针: len1=%d len2=%d", len(files1), len(files2))
	}

	// 更新 FileSHA256 后应自动刷新解析池
	scB, _ := compileTestProtoSchema(t, "pool-base", map[string]string{"pool.proto": srcA + "\n// updated\n"})
	if err := db.Model(scA).Updates(map[string]interface{}{
		"descriptor_bytes": scB.DescriptorBytes,
		"file_sha256":      "new-sha256-value",
	}).Error; err != nil {
		t.Fatalf("更新 scA 失败: %v", err)
	}

	files3 := protodoc.LoadExtraActiveFilesForProduct(db, verPool.ProductID, 0)
	if len(files3) != 1 || files3[0] == files1[0] {
		t.Fatalf("预期 Schema 版本变化后 LoadExtraActiveFiles 刷新 *protoregistry.Files 实例")
	}
}

func TestProtoDoc_ShortNameClaim_SubsystemAndLineage_G09(t *testing.T) {
	db := setupIsolatedProtoDocDB(t)
	prodTree, verPool := testutil.SeedDefaultPool(t, db, "PROD_ACC_DOC")
	prod, sub, fg, mod := prodTree.Product, prodTree.Subsystem, prodTree.Group, prodTree.Module

	src := `syntax = "proto3";
package demo.account;
message GetReq { uint64 id = 1; }
message GetRsp { string name = 1; }
service AccountService { rpc GetAccount(GetReq) returns (GetRsp); }
`
	sc, out := compileTestProtoSchema(t, "acc-doc-g09", map[string]string{"account.proto": src})
	sc.ID = 0
	sc.ProductID = prod.ID
	sc.VersionID = verPool.ID
	if err := db.Create(sc).Error; err != nil {
		t.Fatalf("create schema: %v", err)
	}
	for i := range out.Operations {
		op := out.Operations[i]
		op.ProductID = prod.ID
		op.VersionID = verPool.ID
		op.SchemaID = sc.ID
		_ = db.Create(&op).Error
	}
	if _, err := protodoc.RebuildForSchema(db, sc); err != nil {
		t.Fatalf("RebuildForSchema: %v", err)
	}
	_ = fg
	_, _ = models.EnsureArchProfile(db, prod.ID, mod, 1)

	// 以短名运行期实例认领，通过 ProtoServiceName 映射 demo.account.AccountService
	_ = db.Create(&models.ModuleService{
		ProductID:        prod.ID,
		ModuleElementID:  models.UintPtr(mod.ID),
		ServiceName:      "AccountService-LocalAccountService",
		ProtoServiceName: "demo.account.AccountService",
	}).Error

	tree, err := protodoc.BuildDocTree(db, protodoc.DocTreeQuery{ProductID: prod.ID})
	if err != nil {
		t.Fatalf("BuildDocTree: %v", err)
	}
	foundSub := false
	for _, node := range tree.Items {
		if node.NodeType == "SUBSYSTEM" && node.Label == sub.NameCn {
			foundSub = true
		}
	}
	if !foundSub {
		t.Fatalf("expected subsystem %q in doc tree via proto_service_name, got %+v", sub.NameCn, tree.Items)
	}

	lineage := protodoc.ResolveServiceLineageForProduct(db, prod.ID, "demo.account.AccountService")
	if lineage.ClaimStatus != "SINGLE_IMPL" || len(lineage.Implementations) != 1 {
		t.Fatalf("expected SINGLE_IMPL with 1 implementation, got %+v", lineage)
	}
	if lineage.Implementations[0].InstanceName != "LocalAccountService" || lineage.Implementations[0].ServiceName != "AccountService-LocalAccountService" {
		t.Fatalf("expected InstanceName=LocalAccountService, got %+v", lineage.Implementations[0])
	}
}

func TestProtoDoc_ThreeTierOwnershipFallback_ADR38(t *testing.T) {
	db := testutil.SetupContractDB(t)
	prod := models.PlatformArchElement{Identifier: "DOC_ADR38_PROD", NameCn: "文档产品", NameEn: "DOC_ADR38_PROD", Type: models.ArchElemTypeProduct}
	_ = db.Create(&prod).Error
	sub := models.PlatformArchElement{Identifier: "DOC_ADR38_SUB", NameCn: "设计期子系统", NameEn: "DOC_ADR38_SUB", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	_ = db.Create(&sub).Error
	mod := models.PlatformArchElement{Identifier: "DOC_ADR38_MOD", NameCn: "设计期模块", NameEn: "DOC_ADR38_MOD", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID)}
	_ = db.Create(&mod).Error

	pid := prod.ID
	verPool := testutil.EnsureDefaultVersion(t, db, pid)
	subID := sub.ID
	modID := mod.ID
	repo := models.GitRepo{ProductID: &pid, VersionID: verPool.ID, SubsystemElementID: &subID, Name: "doc-repo", Provider: models.GitProviderGitLab, RepoURL: "https://git.example.com/doc.git", PlatformRepoID: 6201, SourceMode: models.GitSourceModePlatformShared, SyncEnabled: true}
	_ = db.Create(&repo).Error
	bundle := models.GitProtoBundle{ProductID: pid, VersionID: verPool.ID, GitRepoID: repo.ID, BundleName: "b1", TargetSchemaName: "doc-s1"}
	_ = db.Create(&bundle).Error

	_ = db.Create(&models.ProtoFile{
		GitRepoID: repo.ID, BundleID: bundle.ID, TargetSchemaName: bundle.TargetSchemaName,
		FilePath: "mod/svc.proto", RepoFilePath: "services/mod/svc.proto",
		OwnerElementID: &modID, OwnerSubsystemElementID: &subID, OwnerMatchStatus: models.OwnerMatchStatusMatchedExact,
	}).Error
	_ = db.Create(&models.ProtoFile{
		GitRepoID: repo.ID, BundleID: bundle.ID, TargetSchemaName: bundle.TargetSchemaName,
		FilePath: "fb/fb.proto", RepoFilePath: "legacy/fb.proto",
		OwnerElementID: nil, OwnerSubsystemElementID: &subID, OwnerMatchStatus: models.OwnerMatchStatusMatchedSubsystemFallback,
		OwnerGapReason: models.OwnerGapReasonNoSubdir,
	}).Error

	sc := models.ProtoSchema{ProductID: pid, VersionID: verPool.ID, Name: "doc-s1", Version: 1, GitRepoID: &repo.ID, SourceBundleID: &bundle.ID, SourceType: models.ProtoSourceGitPipeline, FileName: "doc.pb", FileSize: 64, DescriptorBytes: []byte{1}, IsActive: true}
	_ = db.Create(&sc).Error
	_ = db.Create(&models.ProtoDocSymbol{VersionID: verPool.ID, SchemaID: sc.ID, SymbolKind: models.DocSymbolService, FullName: "mod.v1.ModSvc", ShortName: "ModSvc", PackageName: "mod.v1", ProtoFile: "mod/svc.proto", StartLine: 1}).Error
	_ = db.Create(&models.ProtoDocSymbol{VersionID: verPool.ID, SchemaID: sc.ID, SymbolKind: models.DocSymbolMethod, FullName: "mod.v1.ModSvc.Do", ShortName: "Do", PackageName: "mod.v1", ProtoFile: "mod/svc.proto", StartLine: 2}).Error
	_ = db.Create(&models.ProtoDocSymbol{VersionID: verPool.ID, SchemaID: sc.ID, SymbolKind: models.DocSymbolService, FullName: "fb.v1.FallbackSvc", ShortName: "FallbackSvc", PackageName: "fb.v1", ProtoFile: "fb/fb.proto", StartLine: 1}).Error
	_ = db.Create(&models.ProtoDocSymbol{VersionID: verPool.ID, SchemaID: sc.ID, SymbolKind: models.DocSymbolMethod, FullName: "fb.v1.FallbackSvc.Ping", ShortName: "Ping", PackageName: "fb.v1", ProtoFile: "fb/fb.proto", StartLine: 2}).Error

	tree, err := protodoc.BuildDocTree(db, protodoc.DocTreeQuery{ProductID: pid})
	if err != nil {
		t.Fatalf("BuildDocTree failed: %v", err)
	}
	if len(tree.Items) != 1 || tree.Items[0].Label != "设计期子系统" {
		t.Fatalf("expected both services under subsystem '设计期子系统', got %+v", tree.Items)
	}
	// 校验服务节点携带 OwnerSource / OwnerGapReason
	var foundMod, foundFB bool
	var walk func(nodes []protodoc.ProtoDocTreeNodeDTO)
	walk = func(nodes []protodoc.ProtoDocTreeNodeDTO) {
		for _, n := range nodes {
			if n.NodeType == "SERVICE" {
				if n.ServiceName == "mod.v1.ModSvc" && n.OwnerSource == "DESIGN_MODULE" && n.OwnerModuleID != nil && *n.OwnerModuleID == uint64(mod.ID) {
					foundMod = true
				}
				if n.ServiceName == "fb.v1.FallbackSvc" && n.OwnerSource == "SUBSYSTEM_FALLBACK" && n.OwnerModuleID == nil && n.OwnerGapReason == models.OwnerGapReasonNoSubdir {
					foundFB = true
				}
			}
			walk(n.Children)
		}
	}
	walk(tree.Items)
	if !foundMod || !foundFB {
		t.Fatalf("expected DESIGN_MODULE and SUBSYSTEM_FALLBACK service metadata, foundMod=%v foundFB=%v tree=%+v", foundMod, foundFB, tree.Items)
	}
}

func TestProtodoc_SearchText_BeforeCreateAndQuery(t *testing.T) {
	db := setupIsolatedProtoDocDB(t)
	_, verPool := testutil.SeedDefaultPool(t, db, "PDOC_SEARCH")

	protoSrc := `syntax = "proto3";
package demo.search.v1;

message WalletReq {
  string wallet_account_no = 1; // 钱包账户号
}
message WalletRsp {
  int32 balance_fen = 1;
}

// 钱包查询服务
// @owner team-wallet
// @error_code WALLET_FROZEN 403 账户已被风控冻结
service WalletService {
  // 查询余额方法
  rpc QueryBalance (WalletReq) returns (WalletRsp);
}`
	schema, _ := compileTestProtoSchema(t, "wallet-proto", map[string]string{
		"wallet/v1/wallet.proto": protoSrc,
	})
	schema.ID = 0
	schema.ProductID = verPool.ProductID
	schema.VersionID = verPool.ID
	if err := db.Create(schema).Error; err != nil {
		t.Fatalf("create schema: %v", err)
	}

	if cnt, err := protodoc.RebuildForSchema(db, schema); err != nil || cnt == 0 {
		t.Fatalf("RebuildForSchema failed: cnt=%d err=%v", cnt, err)
	}

	// 验证 ExtractSymbols 已填充小写 search_text，能够命中服务注释、方法、@error_code 与消息字段
	for _, kw := range []string{"walletservice", "querybalance", "wallet_frozen", "wallet_account_no", "team-wallet"} {
		tree, err := protodoc.BuildDocTree(db, protodoc.DocTreeQuery{
			ProductID:         verPool.ProductID,
			IncludeDeprecated: true,
			Search:            kw,
		})
		if err != nil {
			t.Fatalf("BuildDocTree search %q failed: %v", kw, err)
		}
		if tree.TotalServices != 1 {
			t.Fatalf("search %q expected 1 matched service, got %d (%+v)", kw, tree.TotalServices, tree.Items)
		}
	}

	// 验证直接 db.Create(&ProtoDocSymbol{...})（未经过 ExtractSymbols）也能通过 BeforeCreate 兜底生成 search_text
	manualSchema := models.ProtoSchema{
		ProductID:       verPool.ProductID,
		VersionID:       verPool.ID,
		Name:            "manual-search",
		Version:         1,
		IsActive:        true,
		FileSize:        10,
		FileName:        "manual.pb",
		DescriptorBytes: schema.DescriptorBytes,
	}
	if err := db.Create(&manualSchema).Error; err != nil {
		t.Fatalf("create manualSchema: %v", err)
	}
	if err := db.Create(&models.ProtoDocSymbol{
		VersionID:       verPool.ID,
		SchemaID:        manualSchema.ID,
		SymbolKind:      models.DocSymbolService,
		FullName:        "demo.manual.v1.LedgerService",
		ShortName:       "LedgerService",
		PackageName:     "demo.manual.v1",
		ProtoFile:       "manual.proto",
		Summary:         "DirectInsertAuditToken",
		ErrorCodesJSON:  datatypes.JSON(`[{"code":"ERR_LEDGER_LOCK"}]`),
		FieldsMetaJSON:  datatypes.JSON(`{}`),
		LeadingComments: "ManualBeforeCreateMarker",
	}).Error; err != nil {
		t.Fatalf("create manual symbol: %v", err)
	}
	tree, err := protodoc.BuildDocTree(db, protodoc.DocTreeQuery{
		ProductID:         verPool.ProductID,
		IncludeDeprecated: true,
		Search:            "err_ledger_lock",
	})
	if err != nil {
		t.Fatalf("BuildDocTree manual search failed: %v", err)
	}
	if tree.TotalServices != 1 {
		t.Fatalf("expected manual symbol search hit 1 service, got %d", tree.TotalServices)
	}
}

func TestProtodoc_MatchGoldenSamplesForService_BatchMatchesPerOp(t *testing.T) {
	db := setupIsolatedProtoDocDB(t)
	_, verPool := testutil.SeedDefaultPool(t, db, "PDOC_GS_BATCH")

	grp := models.ArchProcessGroup{ProductID: verPool.ProductID, Code: "GRP_GSB", Name: "GSB 组"}
	_ = db.Create(&grp).Error
	ap := models.ArchProcess{ProductID: verPool.ProductID, GroupID: models.Uint64Ptr(grp.ID), Code: "PROC_GSB", Name: "GSB 进程", DefaultListenPort: 19401}
	_ = db.Create(&ap).Error

	suiteOld := models.GoldenSuite{ProductID: verPool.ProductID, Code: "GS-OLD", Name: "旧套件", ArchProcessID: ap.ID, Status: models.GoldenSuiteStatusActive}
	suiteNew := models.GoldenSuite{ProductID: verPool.ProductID, Code: "GS-NEW", Name: "新套件", ArchProcessID: ap.ID, Status: models.GoldenSuiteStatusActive}
	suiteArch := models.GoldenSuite{ProductID: verPool.ProductID, Code: "GS-ARCH", Name: "归档套件", ArchProcessID: ap.ID, Status: models.GoldenSuiteStatusArchived}
	_ = db.Create(&suiteOld).Error
	_ = db.Create(&suiteNew).Error
	_ = db.Create(&suiteArch).Error

	// 为 OpA 插入 7 条样本（跨新旧两套 ACTIVE 套件）+ 1 条归档套件噪音；为 OpB 插入 2 条样本
	for i := 1; i <= 4; i++ {
		_ = db.Create(&models.GoldenSuiteItem{
			SuiteID: suiteOld.ID, OrderNo: i, Name: "old",
			ServiceName: "demo.batch.Svc", Operation: "OpA",
			RawReqPacket: []byte{1}, RawRspPacket: []byte{2},
		}).Error
	}
	for i := 1; i <= 3; i++ {
		_ = db.Create(&models.GoldenSuiteItem{
			SuiteID: suiteNew.ID, OrderNo: i, Name: "new",
			ServiceName: "demo.batch.Svc", Operation: "OpA",
			RawReqPacket: []byte{1}, RawRspPacket: []byte{2},
		}).Error
	}
	_ = db.Create(&models.GoldenSuiteItem{
		SuiteID: suiteArch.ID, OrderNo: 1, Name: "arch",
		ServiceName: "demo.batch.Svc", Operation: "OpA",
		RawReqPacket: []byte{1}, RawRspPacket: []byte{2},
	}).Error
	for i := 1; i <= 2; i++ {
		if err := db.Create(&models.GoldenSuiteItem{
			SuiteID: suiteNew.ID, OrderNo: 10 + i, Name: "opb",
			ServiceName: "demo.batch.Svc", Operation: "OpB",
			RawReqPacket: []byte{1}, RawRspPacket: []byte{2},
		}).Error; err != nil {
			t.Fatalf("create OpB item %d: %v", i, err)
		}
	}

	descsByOp := map[string][2]protoreflect.MessageDescriptor{
		"OpA": {nil, nil},
		"OpB": {nil, nil},
	}
	batchMap, err := protodoc.MatchGoldenSamplesForService(db, verPool.ProductID, "demo.batch.Svc", descsByOp)
	if err != nil {
		t.Fatalf("MatchGoldenSamplesForService failed: %v", err)
	}
	for _, op := range []string{"OpA", "OpB"} {
		single := protodoc.MatchGoldenSamplesForProduct(db, verPool.ProductID, "demo.batch.Svc", op, nil, nil)
		got := batchMap[op]
		if len(got) != len(single) {
			t.Fatalf("%s 样本数量不一致: batch=%d single=%d", op, len(got), len(single))
		}
		for i := range single {
			if got[i].ItemID != single[i].ItemID || got[i].SuiteID != single[i].SuiteID {
				t.Fatalf("%s[%d] 顺序或条目不一致: batch=%+v single=%+v", op, i, got[i], single[i])
			}
		}
	}
	if len(batchMap["OpA"]) != 5 || len(batchMap["OpB"]) != 2 {
		t.Fatalf("期望 OpA=5 条且 OpB=2 条，实际 OpA=%d OpB=%d", len(batchMap["OpA"]), len(batchMap["OpB"]))
	}
}

func TestProtodoc_ContextCanceled_FastFail(t *testing.T) {
	db := setupIsolatedProtoDocDB(t)
	_, verPool := testutil.SeedDefaultPool(t, db, "PDOC_CANCEL")

	protoSrc := `syntax = "proto3";
package demo.cancel.v1;
message Req { string id = 1; }
message Rsp { string ok = 1; }
service CancelService { rpc Ping (Req) returns (Rsp); }`
	schema, _ := compileTestProtoSchema(t, "cancel-proto", map[string]string{
		"cancel/v1/cancel.proto": protoSrc,
	})
	schema.ID = 0
	schema.ProductID = verPool.ProductID
	schema.VersionID = verPool.ID
	if err := db.Create(schema).Error; err != nil {
		t.Fatalf("create schema: %v", err)
	}
	if _, err := protodoc.RebuildForSchema(db, schema); err != nil {
		t.Fatalf("RebuildForSchema: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	canceledDB := db.WithContext(ctx)

	var sqlCount int
	cbName := "test_protodoc_cancel_sql_guard"
	_ = db.Callback().Query().Before("gorm:query").Register(cbName, func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Context != nil && tx.Statement.Context.Err() != nil {
			sqlCount++
		}
	})
	defer func() {
		_ = db.Callback().Query().Remove(cbName)
	}()

	if _, err := protodoc.BuildDocTree(canceledDB, protodoc.DocTreeQuery{ProductID: verPool.ProductID}); err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("BuildDocTree 期望返回 context canceled, got %v", err)
	}
	if _, err := protodoc.GetServiceDocDetailForProduct(canceledDB, verPool.ProductID, "demo.cancel.v1.CancelService", &schema.ID); err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("GetServiceDocDetailForProduct 期望返回 context canceled, got %v", err)
	}
	if _, _, err := protodoc.ExportMarkdown(canceledDB, protodoc.ExportMarkdownRequest{ProductID: verPool.ProductID, SchemaID: &schema.ID}); err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("ExportMarkdown 期望返回 context canceled, got %v", err)
	}
	if sqlCount != 0 {
		t.Fatalf("已取消 ctx 不应继续发起任何查询，实际发起 %d 次", sqlCount)
	}
}

func TestProtodoc_ResolveServiceLineage_UnclaimedAndCacheInvalidation(t *testing.T) {
	db := setupIsolatedProtoDocDB(t)
	treeFix, _ := testutil.SeedDefaultPool(t, db, "PDOC_LIN")
	pid := treeFix.Product.ID

	// 1. 未认领服务短路返回 UNCLAIMED，且不查询 architecture_elements
	var archQueries int
	cbName := "test_protodoc_unclaimed_arch_guard"
	_ = db.Callback().Query().Before("gorm:query").Register(cbName, func(tx *gorm.DB) {
		if strings.Contains(strings.ToLower(tx.Statement.SQL.String()), "architecture_elements") {
			archQueries++
		}
	})
	unclaimed := protodoc.ResolveServiceLineageForProduct(db, pid, "demo.unclaimed.GhostService")
	_ = db.Callback().Query().Remove(cbName)
	if unclaimed.ClaimStatus != "UNCLAIMED" {
		t.Fatalf("期望 UNCLAIMED，实际 %+v", unclaimed)
	}
	if archQueries != 0 {
		t.Fatalf("未认领服务应短路跳过 architecture_elements 查询，实际查询 %d 次", archQueries)
	}

	// 2. 已认领服务命中缓存后，修改模块名并通过 InvalidateDocCacheForProduct 刷新生效
	if err := db.Create(&models.ModuleService{
		ProductID:        pid,
		ModuleElementID:  models.UintPtr(treeFix.Module.ID),
		ServiceName:      "ClaimedSvc-Inst",
		ProtoServiceName: "demo.claimed.Svc",
	}).Error; err != nil {
		t.Fatalf("create ModuleService: %v", err)
	}

	l1 := protodoc.ResolveServiceLineageForProduct(db, pid, "demo.claimed.Svc")
	if l1.ClaimStatus != "SINGLE_IMPL" || len(l1.Implementations) != 1 {
		t.Fatalf("期望 SINGLE_IMPL，实际 %+v", l1)
	}
	origName := l1.Implementations[0].ModuleName

	if err := db.Model(&models.PlatformArchElement{}).Where("id = ?", treeFix.Module.ID).Update("name_cn", "已重命名模块").Error; err != nil {
		t.Fatalf("update module name: %v", err)
	}
	// 未失效前应命中缓存返回旧名
	l2 := protodoc.ResolveServiceLineageForProduct(db, pid, "demo.claimed.Svc")
	if l2.Implementations[0].ModuleName != origName {
		t.Fatalf("期望命中缓存保留旧名 %q，实际 %q", origName, l2.Implementations[0].ModuleName)
	}

	// 失效缓存后立即反映新名
	protodoc.InvalidateDocCacheForProduct(db, pid)
	l3 := protodoc.ResolveServiceLineageForProduct(db, pid, "demo.claimed.Svc")
	if l3.Implementations[0].ModuleName != "已重命名模块" {
		t.Fatalf("失效缓存后期望刷新为 '已重命名模块'，实际 %q", l3.Implementations[0].ModuleName)
	}
}
