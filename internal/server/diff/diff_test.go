package diff

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"testing"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/internal/server/decoder"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func setupIsolatedDiffDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB 失败: %v", err)
	}
	return db
}

// TestValidateReplayProcessCompatibility 验证跨 Agent 同构重放兼容性校验与 Anti-IDOR 越权拦截 (F-12.1, SC-07)
func TestValidateReplayProcessCompatibility(t *testing.T) {
	db := setupIsolatedDiffDB(t)

	// 1. 架构元素与标准进程蓝图
	pgrp := models.ArchProcessGroup{Code: "PGRP_REP", Name: "重放组"}
	db.Create(&pgrp)
	archOrder := models.ArchProcess{GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_ORDER", Name: "订单标准进程", DefaultListenPort: 18001}
	archStock := models.ArchProcess{GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_STOCK", Name: "库存标准进程", DefaultListenPort: 18002}
	db.Create(&archOrder)
	db.Create(&archStock)

	prod := models.PlatformArchElement{Identifier: "PROD_M4", NameCn: "重放产品", NameEn: "PROD_M4", Type: models.ArchElemTypeProduct}
	db.Create(&prod)
	sub := models.PlatformArchElement{Identifier: "SUB_M4", NameCn: "重放子系统", NameEn: "SUB_M4", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	db.Create(&sub)
	grp := models.PlatformArchElement{Identifier: "GRP_M4", NameCn: "重放功能组", NameEn: "GRP_M4", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	db.Create(&grp)

	modOrder := models.PlatformArchElement{Identifier: "MOD_ORDER", NameCn: "订单模块", NameEn: "MOD_ORDER", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	modStock := models.PlatformArchElement{Identifier: "MOD_STOCK", NameCn: "库存模块", NameEn: "MOD_STOCK", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	db.Create(&modOrder)
	db.Create(&modStock)
	_, _ = models.EnsureArchProfile(db, 0, modOrder, 1)
	_, _ = models.EnsureArchProfile(db, 0, modStock, 1)
	db.Create(&models.ModuleProcessBinding{ProductID: 0, ModuleElementID: modOrder.ID, ArchProcessID: archOrder.ID, BindingSource: models.BindingSourceManual})
	db.Create(&models.ModuleProcessBinding{ProductID: 0, ModuleElementID: modStock.ID, ArchProcessID: archStock.ID, BindingSource: models.BindingSourceManual})

	archProcModules := map[uint64][]uint64{
		archOrder.ID: {uint64(modOrder.ID)},
		archStock.ID: {uint64(modStock.ID)},
	}

	// 提供接口
	provideMap := map[string]uint64{
		"dophi.order.OrderService:CreateOrder": uint64(modOrder.ID),
		"dophi.stock.StockService:DeductStock": uint64(modStock.ID),
	}

	// 2. 模拟用户 A 与用户 B 的 Agent 与进程
	userA := uint(100)
	userB := uint(200)

	agtPrivA := models.Agent{Name: "agt-priv-a", Endpoint: "http://127.0.0.1:19801", Scope: models.ScopePrivate, OwnerID: &userA, Status: models.AgentStatusOnline, CreatedBy: userA}
	agtPrivB := models.Agent{Name: "agt-priv-b", Endpoint: "http://127.0.0.1:19802", Scope: models.ScopePrivate, OwnerID: &userB, Status: models.AgentStatusOnline, CreatedBy: userB}
	agtShared := models.Agent{Name: "agt-shared", Endpoint: "http://127.0.0.1:19803", Scope: models.ScopeShared, Status: models.AgentStatusOnline, CreatedBy: 1}
	db.Create(&agtPrivA)
	db.Create(&agtPrivB)
	db.Create(&agtShared)

	// 进程定义
	// procSrc: 挂载 archOrder
	procSrc := models.Process{AgentID: agtShared.ID, Agent: &agtShared, ArchProcessID: archOrder.ID, EffectiveListenPort: 18001, CreatedBy: 1}
	// procStockOnlyB: 用户 B 的 Agent 上的异构进程，仅挂载 archStock
	procStockOnlyB := models.Process{AgentID: agtPrivB.ID, Agent: &agtPrivB, ArchProcessID: archStock.ID, EffectiveListenPort: 18002, CreatedBy: userB}
	// procOrderB: 用户 B 的 Agent 上的同构进程，挂载 archOrder
	procOrderB := models.Process{AgentID: agtPrivB.ID, Agent: &agtPrivB, ArchProcessID: archOrder.ID, EffectiveListenPort: 18003, CreatedBy: userB}
	// procOrderShared: 公共 Agent 上的同构进程，挂载 archOrder
	procOrderShared := models.Process{AgentID: agtShared.ID, Agent: &agtShared, ArchProcessID: archOrder.ID, EffectiveListenPort: 18004, CreatedBy: 1}

	db.Create(&procSrc)
	db.Create(&procStockOnlyB)
	db.Create(&procOrderB)
	db.Create(&procOrderShared)

	sourceSnap := &models.ProcessSnapshotItem{
		ProcessID:     procSrc.ID,
		ArchProcessID: archOrder.ID,
		Code:          "ARCH_ORDER",
		Name:          "订单标准进程",
		ListenPort:    18001,
	}
	snapsBytes, _ := json.Marshal([]models.ProcessSnapshotItem{*sourceSnap})

	// 会话素材
	sessPrivA := models.RecordingSession{
		SessionNo:        "REC_PRIV_A",
		Name:             "用户 A 私有录制素材",
		Scope:            models.ScopePrivate,
		OwnerID:          userA,
		Status:           models.SessionStatusCompleted,
		ProcessSnapshots: datatypes.JSON(snapsBytes),
		CreatedBy:        userA,
	}
	sessShared := models.RecordingSession{
		SessionNo:        "REC_SHARED",
		Name:             "公共共享录制素材",
		Scope:            models.ScopeShared,
		OwnerID:          1,
		Status:           models.SessionStatusCompleted,
		ProcessSnapshots: datatypes.JSON(snapsBytes),
		CreatedBy:        1,
	}
	db.Create(&sessPrivA)
	db.Create(&sessShared)

	// 选定RPC 记录（调用 OrderService:CreateOrder，由 modOrder 提供）
	selectedRecords := []models.RpcRecord{
		{
			SessionID:   sessShared.ID,
			ServiceName: "dophi.order.OrderService",
			Operation:   "CreateOrder",
		},
	}

	// 1. 用户 B 尝试选用用户 A 的 PRIVATE 录制素材 -> 403 Forbidden
	err := ValidateReplayProcessCompatibility(
		userB, false, &sessPrivA, selectedRecords, sourceSnap, &procOrderB, &agtPrivB, archProcModules, provideMap,
	)
	if !errors.Is(err, ErrForbiddenPrivateSession) {
		t.Errorf("预期拦截私有会话返回 ErrForbiddenPrivateSession，实际: %v", err)
	}

	// 1.2 用户 B 尝试投递至用户 A 的 PRIVATE Agent -> 403 Forbidden
	err = ValidateReplayProcessCompatibility(
		userB, false, &sessShared, selectedRecords, sourceSnap, &procOrderB, &agtPrivA, archProcModules, provideMap,
	)
	if !errors.Is(err, ErrForbiddenPrivateAgent) {
		t.Errorf("预期拦截私有 Agent 返回 ErrForbiddenPrivateAgent，实际: %v", err)
	}

	// 2. 用户 B 选用公共 SHARED 素材投递至本人 PRIVATE Agent 上仅承载 Mod_Stock 的异构进程 -> 400 Bad Request
	err = ValidateReplayProcessCompatibility(
		userB, false, &sessShared, selectedRecords, sourceSnap, &procStockOnlyB, &agtPrivB, archProcModules, provideMap,
	)
	if !errors.Is(err, ErrIncompatibleReplayTargetModule) {
		t.Errorf("预期异构目标进程拦截返回 ErrIncompatibleReplayTargetModule，实际: %v", err)
	}

	// 3. 投递至本人 PRIVATE Agent 上承载 Mod_Order 的同构进程 -> 校验通过 (nil)
	err = ValidateReplayProcessCompatibility(
		userB, false, &sessShared, selectedRecords, sourceSnap, &procOrderB, &agtPrivB, archProcModules, provideMap,
	)
	if err != nil {
		t.Errorf("预期投递至同构私有进程成功，实际失败: %v", err)
	}

	// 3.2 投递至空闲公共 SHARED Agent 上承载 Mod_Order 的同构进程 -> 校验通过 (nil)
	err = ValidateReplayProcessCompatibility(
		userB, false, &sessShared, selectedRecords, sourceSnap, &procOrderShared, &agtShared, archProcModules, provideMap,
	)
	if err != nil {
		t.Errorf("预期投递至同构公共进程成功，实际失败: %v", err)
	}
}

// TestValidateReplayProcessCompatibility_AfterProcessUnmount 验证源进程卸载后依然可通过 ProcessSnapshots 快照解耦同构重放 (F-12.2)
func TestValidateReplayProcessCompatibility_AfterProcessUnmount(t *testing.T) {
	db := setupIsolatedDiffDB(t)

	// 1. 构造架构进程蓝图与模块
	pgrp := models.ArchProcessGroup{Code: "PGRP_UNM", Name: "解耦测试组"}
	db.Create(&pgrp)
	archOrder := models.ArchProcess{GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_ORDER_UNM", Name: "订单解耦进程", DefaultListenPort: 18001}
	db.Create(&archOrder)

	prod := models.PlatformArchElement{Identifier: "PROD_UNM", NameCn: "解耦产品", NameEn: "PROD_UNM", Type: models.ArchElemTypeProduct}
	db.Create(&prod)
	sub := models.PlatformArchElement{Identifier: "SUB_UNM", NameCn: "解耦子系统", NameEn: "SUB_UNM", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	db.Create(&sub)
	grp := models.PlatformArchElement{Identifier: "GRP_UNM", NameCn: "解耦功能组", NameEn: "GRP_UNM", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	db.Create(&grp)
	modOrder := models.PlatformArchElement{Identifier: "MOD_ORDER_UNM", NameCn: "订单模块", NameEn: "MOD_ORDER_UNM", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	db.Create(&modOrder)
	_, _ = models.EnsureArchProfile(db, 0, modOrder, 1)
	db.Create(&models.ModuleProcessBinding{ProductID: 0, ModuleElementID: modOrder.ID, ArchProcessID: archOrder.ID, BindingSource: models.BindingSourceManual})

	archProcModules := map[uint64][]uint64{
		archOrder.ID: {uint64(modOrder.ID)},
	}
	provideMap := map[string]uint64{
		"dophi.order.OrderService:CreateOrder": uint64(modOrder.ID),
	}

	agtShared := models.Agent{Name: "agt-unm-shared", Endpoint: "http://127.0.0.1:19811", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	agtUAT := models.Agent{Name: "agt-unm-uat", Endpoint: "http://127.0.0.1:19812", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	db.Create(&agtShared)
	db.Create(&agtUAT)

	// 源进程挂载在 agtShared 上
	procSrc := models.Process{AgentID: agtShared.ID, ArchProcessID: archOrder.ID, EffectiveListenPort: 18001}
	db.Create(&procSrc)

	// 目标进程挂载在 agtUAT 上
	procTgt := models.Process{AgentID: agtUAT.ID, ArchProcessID: archOrder.ID, EffectiveListenPort: 18001}
	db.Create(&procTgt)

	// 固化 Session 及其 ProcessSnapshots
	snapItem := models.ProcessSnapshotItem{
		ProcessID:     procSrc.ID,
		ArchProcessID: archOrder.ID,
		Code:          archOrder.Code,
		Name:          archOrder.Name,
		ListenPort:    18001,
	}
	snapBytes, _ := json.Marshal([]models.ProcessSnapshotItem{snapItem})
	sess := models.RecordingSession{
		SessionNo:        "REC_UNM_TEST",
		Name:             "解耦测试会话",
		Scope:            models.ScopeShared,
		Status:           models.SessionStatusCompleted,
		ProcessSnapshots: datatypes.JSON(snapBytes),
	}
	db.Create(&sess)

	// 模拟卸载源进程: 从数据库物理删除 procSrc
	if err := db.Delete(&procSrc).Error; err != nil {
		t.Fatalf("卸载源进程失败: %v", err)
	}

	// 确认 procSrc 已不存在于 DB 中
	var checkProc models.Process
	if err := db.First(&checkProc, procSrc.ID).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("源进程期望已被删除")
	}

	// 选定RPC 记录
	selectedRecords := []models.RpcRecord{
		{
			SessionID:   sess.ID,
			ServiceName: "dophi.order.OrderService",
			Operation:   "CreateOrder",
		},
	}

	// 从 session.ProcessSnapshots 反序列化出 sourceSnap
	var restoredSnaps []models.ProcessSnapshotItem
	_ = json.Unmarshal(sess.ProcessSnapshots, &restoredSnaps)
	if len(restoredSnaps) == 0 {
		t.Fatalf("反序列化 ProcessSnapshots 失败")
	}
	restoredSourceSnap := &restoredSnaps[0]

	// 即使源进程已被卸载，基于快照与蓝图的同构校验依然 100% 通过！
	err := ValidateReplayProcessCompatibility(
		1, true, &sess, selectedRecords, restoredSourceSnap, &procTgt, &agtUAT, archProcModules, provideMap,
	)
	if err != nil {
		t.Fatalf("源进程卸载后同构重放兼容性校验应该成功，但报错: %v", err)
	}
}

// buildRspPacketWithAllTiming 构造包含时间戳与状态码的完整应答帧
func buildRspPacketWithAllTiming(
	sno uint64,
	statusCode uint32,
	traceBuff [16]byte,
	clientSendTime uint64,
	serverRecvTime uint64,
	serverSendTime uint64,
	serverEnqueue uint64,
	payload []byte,
) []byte {
	// 构造 V04 200B 应答头
	rawRsp := make([]byte, 200)
	binary.BigEndian.PutUint16(rawRsp[0:2], 4)
	binary.BigEndian.PutUint16(rawRsp[2:4], 200)
	binary.BigEndian.PutUint32(rawRsp[4:8], statusCode)
	copy(rawRsp[8:24], traceBuff[:])
	binary.BigEndian.PutUint64(rawRsp[32:40], clientSendTime)
	copy(rawRsp[56:120], []byte("dophi.order.OrderService"))
	copy(rawRsp[120:184], []byte("GetOrder"))
	binary.BigEndian.PutUint64(rawRsp[184:192], uint64(statusCode))
	binary.BigEndian.PutUint16(rawRsp[192:194], 1) // rspMsgNo

	// 12B TimeStamp 扩展头 (4B comm + 8B data)
	extTime := make([]byte, 12)
	binary.BigEndian.PutUint16(extTime[0:2], 8)
	extTime[2] = crosrpc.ExtTypeTimeStamp
	binary.BigEndian.PutUint64(extTime[4:12], serverEnqueue)

	totalHeadLen := uint16(200 + len(extTime))
	comm := crosrpc.CommHead{
		TransportProto: crosrpc.TransportTCP,
		SNO:            sno,
		Length:         uint32(int(totalHeadLen) + len(payload)),
		HeadLen:        totalHeadLen,
		MsgType:        crosrpc.MsgTypeRsp,
		IsPacked:       1,
	}
	copy(comm.Magic[:], []byte(crosrpc.MagicPrefix))

	var pkt []byte
	pkt = append(pkt, comm.Marshal()...)
	pkt = append(pkt, rawRsp...)
	pkt = append(pkt, extTime...)
	pkt = append(pkt, payload...)
	return pkt
}

// TestLayer1HeaderDiffAndTimestampExemption 验证第一层协议头断言与固定时间戳豁免短路 (F-14.1, F-14.3, SC-08)
func TestLayer1HeaderDiffAndTimestampExemption(t *testing.T) {
	payload := []byte("identical_response_payload_bytes_12345")

	var trace1, trace2 [16]byte
	copy(trace1[:], []byte("trace_baseline01"))
	copy(trace2[:], []byte("trace_actual_002"))

	// 1. 基线 vs 实际应答：仅时间戳、ullSNO 与 traceBuff 不同，Payload 完全一致
	baselinePkt := buildRspPacketWithAllTiming(
		1001, 0, trace1, 1700000001, 1700000005, 1700000010, 1700000003, payload,
	)
	actualPkt := buildRspPacketWithAllTiming(
		9999, 0, trace2, 1700000099, 1700000105, 1700000120, 1700000102, payload,
	)

	diffResult, payloadIdentical, err := DiffLayer1Header(baselinePkt, actualPkt)
	if err != nil {
		t.Fatalf("DiffLayer1Header 失败: %v", err)
	}
	if diffResult.Status != models.ReplayResultPass {
		t.Errorf("预期固定豁免字段被忽略短路为 PASS，实际: %s, 原因: %s", diffResult.Status, diffResult.FailureReason)
	}
	if !payloadIdentical {
		t.Errorf("预期 payload 完全相等返回 payloadIdentical=true")
	}

	// 2. 实际应答 uiStatusCode 由 0 突变为 5001 -> 第一层直接裁决为 FAILED
	failActualPkt := buildRspPacketWithAllTiming(
		1001, 5001, trace1, 1700000001, 1700000005, 1700000010, 1700000003, payload,
	)
	diffResultFail, _, err := DiffLayer1Header(baselinePkt, failActualPkt)
	if err != nil {
		t.Fatalf("DiffLayer1Header 失败: %v", err)
	}
	if diffResultFail.Status != models.ReplayResultFailed {
		t.Errorf("预期状态码不一致直接裁决为 FAILED，实际: %s", diffResultFail.Status)
	}
	if !diffResultFail.StatusCodeDiff {
		t.Errorf("预期指出状态码差异 StatusCodeDiff=true")
	}
}

// buildSemanticDiffProtoSchema 动态生成包含 map, repeated, 嵌套 message 的描述集
func buildSemanticDiffProtoSchema(t *testing.T) (*decoder.CompiledOperation, protoreflect.MessageDescriptor) {
	t.Helper()

	// 嵌套 Header Message
	headerFields := []*descriptorpb.FieldDescriptorProto{
		{
			Name:   proto.String("nonce"),
			Number: proto.Int32(1),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
		},
	}

	// 嵌套 Pricing Message
	pricingFields := []*descriptorpb.FieldDescriptorProto{
		{
			Name:   proto.String("discount_cents"),
			Number: proto.Int32(1),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum(),
		},
	}

	// 主响应 Message
	// MapEntry for tags: map<string, int32>
	mapEntryFields := []*descriptorpb.FieldDescriptorProto{
		{
			Name:   proto.String("key"),
			Number: proto.Int32(1),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
		},
		{
			Name:   proto.String("value"),
			Number: proto.Int32(2),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(),
		},
	}

	rspFields := []*descriptorpb.FieldDescriptorProto{
		{
			Name:     proto.String("header"),
			Number:   proto.Int32(1),
			Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
			TypeName: proto.String(".dophi.test.Header"),
		},
		{
			Name:     proto.String("pricing"),
			Number:   proto.Int32(2),
			Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
			TypeName: proto.String(".dophi.test.Pricing"),
		},
		{
			Name:     proto.String("tags"),
			Number:   proto.Int32(3),
			Label:    descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(),
			Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
			TypeName: proto.String(".dophi.test.OrderRsp.TagsEntry"),
		},
		{
			Name:   proto.String("items"),
			Number: proto.Int32(4),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
		},
	}

	fileProto := &descriptorpb.FileDescriptorProto{
		Syntax:  proto.String("proto3"),
		Name:    proto.String("dophi/test/test.proto"),
		Package: proto.String("dophi.test"),
		MessageType: []*descriptorpb.DescriptorProto{
			{Name: proto.String("Header"), Field: headerFields},
			{Name: proto.String("Pricing"), Field: pricingFields},
			{
				Name:  proto.String("OrderRsp"),
				Field: rspFields,
				NestedType: []*descriptorpb.DescriptorProto{
					{
						Name:    proto.String("TagsEntry"),
						Field:   mapEntryFields,
						Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
					},
				},
			},
		},
	}

	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{fileProto},
	}
	files, err := protodesc.NewFiles(fds)
	if err != nil {
		t.Fatalf("protodesc.NewFiles 失败: %v", err)
	}
	descObj, err := files.FindDescriptorByName("dophi.test.OrderRsp")
	if err != nil {
		t.Fatalf("FindDescriptorByName 失败: %v", err)
	}
	rspDesc := descObj.(protoreflect.MessageDescriptor)

	compiledOp := &decoder.CompiledOperation{
		SchemaID:      1,
		SchemaVersion: 1,
		RspDesc:       rspDesc,
	}

	return compiledOp, rspDesc
}

// TestLayer2ProtoSemanticDiffMapRepeatedAndIgnore 验证第二层 Protobuf 语义树 Diff (F-14.2, F-14.4, F-14.5, SC-08)
func TestLayer2ProtoSemanticDiffMapRepeatedAndIgnore(t *testing.T) {
	op, desc := buildSemanticDiffProtoSchema(t)

	// 1. discount_cents 由 6500 突变为 6600
	msgExp1 := dynamicpb.NewMessage(desc)
	pricingFd := desc.Fields().ByName("pricing")
	pricingExp := dynamicpb.NewMessage(pricingFd.Message())
	pricingExp.Set(pricingFd.Message().Fields().ByName("discount_cents"), protoreflect.ValueOfInt64(6500))
	msgExp1.Set(pricingFd, protoreflect.ValueOfMessage(pricingExp))

	msgAct1 := dynamicpb.NewMessage(desc)
	pricingAct := dynamicpb.NewMessage(pricingFd.Message())
	pricingAct.Set(pricingFd.Message().Fields().ByName("discount_cents"), protoreflect.ValueOfInt64(6600))
	msgAct1.Set(pricingFd, protoreflect.ValueOfMessage(pricingAct))

	bExp1, _ := proto.Marshal(msgExp1)
	bAct1, _ := proto.Marshal(msgAct1)

	diffs1, err := DiffLayer2ProtoSemantic(bExp1, bAct1, op, nil)
	if err != nil {
		t.Fatalf("DiffLayer2ProtoSemantic 失败: %v", err)
	}
	if len(diffs1) != 1 {
		t.Fatalf("预期 1 处差异，实际得到: %d (%+v)", len(diffs1), diffs1)
	}
	if diffs1[0].FieldPath != "pricing.discount_cents" || diffs1[0].Expected != "6500" || diffs1[0].Actual != "6600" {
		t.Errorf("差异明细不匹配: %+v", diffs1[0])
	}

	// 2. map<string, int32> 序列化无序比对 (键值一致，即便字节顺序不同也裁决为 PASS)
	msgExp2 := dynamicpb.NewMessage(desc)
	tagsFd := desc.Fields().ByName("tags")
	mapExp := msgExp2.Mutable(tagsFd).Map()
	mapExp.Set(protoreflect.ValueOfString("tagA").MapKey(), protoreflect.ValueOfInt32(10))
	mapExp.Set(protoreflect.ValueOfString("tagB").MapKey(), protoreflect.ValueOfInt32(20))

	msgAct2 := dynamicpb.NewMessage(desc)
	mapAct := msgAct2.Mutable(tagsFd).Map()
	mapAct.Set(protoreflect.ValueOfString("tagB").MapKey(), protoreflect.ValueOfInt32(20))
	mapAct.Set(protoreflect.ValueOfString("tagA").MapKey(), protoreflect.ValueOfInt32(10))

	bExp2, _ := proto.Marshal(msgExp2)
	bAct2, _ := proto.Marshal(msgAct2)

	diffs2, err := DiffLayer2ProtoSemantic(bExp2, bAct2, op, nil)
	if err != nil {
		t.Fatalf("Map 比对失败: %v", err)
	}
	if len(diffs2) != 0 {
		t.Errorf("预期 Map 无序比对通过 (0 差异)，实际得到: %+v", diffs2)
	}

	// 3. repeated 列表元素顺序对调 -> repeated 保序比对裁决为 FAILED
	msgExp3 := dynamicpb.NewMessage(desc)
	itemsFd := desc.Fields().ByName("items")
	listExp := msgExp3.Mutable(itemsFd).List()
	listExp.Append(protoreflect.ValueOfString("sku_apple"))
	listExp.Append(protoreflect.ValueOfString("sku_banana"))

	msgAct3 := dynamicpb.NewMessage(desc)
	listAct := msgAct3.Mutable(itemsFd).List()
	listAct.Append(protoreflect.ValueOfString("sku_banana"))
	listAct.Append(protoreflect.ValueOfString("sku_apple"))

	bExp3, _ := proto.Marshal(msgExp3)
	bAct3, _ := proto.Marshal(msgAct3)

	diffs3, err := DiffLayer2ProtoSemantic(bExp3, bAct3, op, nil)
	if err != nil {
		t.Fatalf("List 比对失败: %v", err)
	}
	if len(diffs3) == 0 {
		t.Errorf("预期 repeated 保序比对检测出顺序差异，实际未检测到差异")
	}

	// 4. 差异字段 header.nonce 命中 extra_ignore_paths 规则 -> 忽略后裁决为 PASS
	msgExp4 := dynamicpb.NewMessage(desc)
	hdrFd := desc.Fields().ByName("header")
	hdrExp := dynamicpb.NewMessage(hdrFd.Message())
	hdrExp.Set(hdrFd.Message().Fields().ByName("nonce"), protoreflect.ValueOfString("nonce_111"))
	msgExp4.Set(hdrFd, protoreflect.ValueOfMessage(hdrExp))

	msgAct4 := dynamicpb.NewMessage(desc)
	hdrAct := dynamicpb.NewMessage(hdrFd.Message())
	hdrAct.Set(hdrFd.Message().Fields().ByName("nonce"), protoreflect.ValueOfString("nonce_222"))
	msgAct4.Set(hdrFd, protoreflect.ValueOfMessage(hdrAct))

	bExp4, _ := proto.Marshal(msgExp4)
	bAct4, _ := proto.Marshal(msgAct4)

	diffs4, err := DiffLayer2ProtoSemantic(bExp4, bAct4, op, []string{"header.nonce"})
	if err != nil {
		t.Fatalf("忽略规则比对失败: %v", err)
	}
	if len(diffs4) != 0 {
		t.Errorf("预期命中忽略规则 header.nonce 返回 0 差异，实际: %+v", diffs4)
	}

	// 5. 实际应答包含 .pb 未定义的未知 Tag 字段 -> 检出 <unknown_fields> 裁决为 FAILED
	msgAct5 := dynamicpb.NewMessage(desc)
	bAct5, _ := proto.Marshal(msgAct5)
	// 追加未知 tag 15 (varint = 999): tag 15 << 3 | 0 = 120 (0x78)
	bAct5WithUnknown := append(bAct5, 0x78, 0xe7, 0x07)

	diffs5, err := DiffLayer2ProtoSemantic(bExp4, bAct5WithUnknown, op, []string{"header.nonce"})
	if err != nil {
		t.Fatalf("未知字段比对失败: %v", err)
	}
	hasUnknownDiff := false
	for _, d := range diffs5 {
		if d.FieldPath == "<unknown_fields>" {
			hasUnknownDiff = true
			break
		}
	}
	if !hasUnknownDiff {
		t.Errorf("预期检出 <unknown_fields> 差异，实际未检出: %+v", diffs5)
	}
}

// TestTripleLayerDiffIgnoreInheritance 验证三级忽略规则继承与通配合并生效 (M7-P4, F-03.3)
// 继承公式: Final = ReplayTask.ExtraIgnorePaths ∪ Operation.DiffIgnorePaths ∪ ModuleService.DiffIgnorePaths
func TestTripleLayerDiffIgnoreInheritance(t *testing.T) {
	op, desc := buildSemanticDiffProtoSchema(t)

	// 构造差异数据:
	// 1. header.nonce 差异 (Service 级 header.* 覆盖)
	// 2. pricing.discount_cents 差异 (Operation 级 pricing.discount_cents 覆盖)
	// 3. items 差异 (Task 级 items[*] 覆盖)
	// 4. tags 差异 (未被忽略，应被检出)

	msgExp := dynamicpb.NewMessage(desc)
	hdrFd := desc.Fields().ByName("header")
	hdrExp := dynamicpb.NewMessage(hdrFd.Message())
	hdrExp.Set(hdrFd.Message().Fields().ByName("nonce"), protoreflect.ValueOfString("nonce_111"))
	msgExp.Set(hdrFd, protoreflect.ValueOfMessage(hdrExp))

	pricingFd := desc.Fields().ByName("pricing")
	pricingExp := dynamicpb.NewMessage(pricingFd.Message())
	pricingExp.Set(pricingFd.Message().Fields().ByName("discount_cents"), protoreflect.ValueOfInt64(1000))
	msgExp.Set(pricingFd, protoreflect.ValueOfMessage(pricingExp))

	itemsFd := desc.Fields().ByName("items")
	listExp := msgExp.Mutable(itemsFd).List()
	listExp.Append(protoreflect.ValueOfString("item_A"))

	tagsFd := desc.Fields().ByName("tags")
	mapExp := msgExp.Mutable(tagsFd).Map()
	mapExp.Set(protoreflect.ValueOfString("env").MapKey(), protoreflect.ValueOfInt32(1))

	// Actual 消息
	msgAct := dynamicpb.NewMessage(desc)
	hdrAct := dynamicpb.NewMessage(hdrFd.Message())
	hdrAct.Set(hdrFd.Message().Fields().ByName("nonce"), protoreflect.ValueOfString("nonce_222"))
	msgAct.Set(hdrFd, protoreflect.ValueOfMessage(hdrAct))

	pricingAct := dynamicpb.NewMessage(pricingFd.Message())
	pricingAct.Set(pricingFd.Message().Fields().ByName("discount_cents"), protoreflect.ValueOfInt64(2000))
	msgAct.Set(pricingFd, protoreflect.ValueOfMessage(pricingAct))

	listAct := msgAct.Mutable(itemsFd).List()
	listAct.Append(protoreflect.ValueOfString("item_B"))

	mapAct := msgAct.Mutable(tagsFd).Map()
	mapAct.Set(protoreflect.ValueOfString("env").MapKey(), protoreflect.ValueOfInt32(2)) // 未忽略差异

	bExp, _ := proto.Marshal(msgExp)
	bAct, _ := proto.Marshal(msgAct)

	// 配置三级忽略:
	// Level 3: ServiceIgnorePaths (header.*)
	// Level 2: DiffIgnorePaths (pricing.discount_cents)
	// Level 1: extraIgnorePaths (items[*])
	op.ServiceIgnorePaths = []string{"header.*"}
	op.DiffIgnorePaths = []string{"pricing.discount_cents"}
	extraIgnores := []string{"items[*]"}

	diffs, err := DiffLayer2ProtoSemantic(bExp, bAct, op, extraIgnores)
	if err != nil {
		t.Fatalf("DiffLayer2ProtoSemantic 失败: %v", err)
	}

	// 预期: 仅 tags 产生 1 处差异，其余 3 处差异分别被三级忽略规则过滤
	if len(diffs) != 1 {
		t.Fatalf("预期三级继承过滤后仅保留 1 处差异 (tags[env])，实际得到 %d: %+v", len(diffs), diffs)
	}
	if diffs[0].FieldPath != "tags[env]" {
		t.Errorf("差异路径预期为 tags[env]，实际为: %s", diffs[0].FieldPath)
	}

	// 若 Task 级未配置 items[*]，则 items 也将作为差异被检出
	diffsWithoutExtra, _ := DiffLayer2ProtoSemantic(bExp, bAct, op, nil)
	if len(diffsWithoutExtra) != 2 {
		t.Fatalf("预期缺少 Task 级忽略时得到 2 处差异，实际得到 %d: %+v", len(diffsWithoutExtra), diffsWithoutExtra)
	}
}

func TestValidateReplayProcessCompatibility_MultiImplIngress(t *testing.T) {
	db := setupIsolatedDiffDB(t)

	// 架构蓝图
	pgrp := models.ArchProcessGroup{Code: "PGRP_MULTI", Name: "多实现重放组"}
	db.Create(&pgrp)
	archB := models.ArchProcess{GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_B", Name: "实现进程B", DefaultListenPort: 18011}
	archC := models.ArchProcess{GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_C", Name: "实现进程C", DefaultListenPort: 18012}
	db.Create(&archB)
	db.Create(&archC)

	prod := models.PlatformArchElement{Identifier: "PROD_MULTI", NameCn: "多实现产品", NameEn: "PROD_MULTI", Type: models.ArchElemTypeProduct}
	db.Create(&prod)
	sub := models.PlatformArchElement{Identifier: "SUB_MULTI", NameCn: "多实现子系统", NameEn: "SUB_MULTI", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	db.Create(&sub)
	grp := models.PlatformArchElement{Identifier: "GRP_MULTI", NameCn: "功能组", NameEn: "GRP_MULTI", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	db.Create(&grp)

	modB := models.PlatformArchElement{Identifier: "MOD_IMPL_B", NameCn: "模块B", NameEn: "MOD_IMPL_B", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	modC := models.PlatformArchElement{Identifier: "MOD_IMPL_C", NameCn: "模块C", NameEn: "MOD_IMPL_C", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	db.Create(&modB)
	db.Create(&modC)
	_, _ = models.EnsureArchProfile(db, 0, modB, 1)
	_, _ = models.EnsureArchProfile(db, 0, modC, 1)
	db.Create(&models.ModuleProcessBinding{ProductID: 0, ModuleElementID: modB.ID, ArchProcessID: archB.ID, BindingSource: models.BindingSourceManual})
	db.Create(&models.ModuleProcessBinding{ProductID: 0, ModuleElementID: modC.ID, ArchProcessID: archC.ID, BindingSource: models.BindingSourceManual})

	modBID := uint64(modB.ID)
	archProcModules := map[uint64][]uint64{
		archB.ID: {modBID},
		archC.ID: {uint64(modC.ID)},
	}

	agt := models.Agent{Name: "agt-test", Endpoint: "http://127.0.0.1:18090", Scope: models.ScopeShared, Status: models.AgentStatusOnline, CreatedBy: 1}
	db.Create(&agt)

	procB := models.Process{AgentID: agt.ID, Agent: &agt, ArchProcessID: archB.ID, EffectiveListenPort: 18011, CreatedBy: 1}
	procC := models.Process{AgentID: agt.ID, Agent: &agt, ArchProcessID: archC.ID, EffectiveListenPort: 18012, CreatedBy: 1}
	db.Create(&procB)
	db.Create(&procC)

	// 源会话：在进程 B 上录制
	sourceSnap := &models.ProcessSnapshotItem{
		ProcessID:     procB.ID,
		ArchProcessID: archB.ID,
		Code:          "ARCH_B",
		Name:          "实现进程B",
		ModuleIDs:     []uint64{modBID},
		ListenPort:    18011,
	}
	snapsBytes, _ := json.Marshal([]models.ProcessSnapshotItem{*sourceSnap})
	session := models.RecordingSession{
		SessionNo:          "REC_MULTI_B",
		Name:               "进程B多实现会话",
		Scope:              models.ScopeShared,
		OwnerID:            1,
		Status:             models.SessionStatusCompleted,
		TargetProcessIDs:   datatypes.JSON([]byte("[]")),
		LeasedAgentIDs:     datatypes.JSON([]byte("[]")),
		ProcessSnapshots:   datatypes.JSON(snapsBytes),
		EndpointSnapshots:  datatypes.JSON([]byte("[]")),
		ProcessDiagnostics: datatypes.JSON([]byte("[]")),
		CreatedBy:          1,
	}
	db.Create(&session)

	// 选定报文：多实现契约，已结算 DstModuleID = modB.ID
	selectedRecords := []models.RpcRecord{
		{
			ServiceName: "cros.trade.PayService",
			Operation:   "Pay",
			DstModuleID: &modBID,
		},
	}

	// 场景 1: 重放到同样承载模块 B 的进程 (原地或同构进程 procB) -> 兼容 (PASS)
	err := ValidateReplayProcessCompatibility(1, false, &session, selectedRecords, sourceSnap, &procB, &agt, archProcModules, nil)
	if err != nil {
		t.Fatalf("重放到自身同构进程应成功, got: %v", err)
	}

	// 场景 2: 重放到承载了不同实现模块 (modC) 的进程 procC -> 必须报错阻止 (400 Incompatible)
	// 且不能误认为 "同样实现了 PayService" 就放行！
	err = ValidateReplayProcessCompatibility(1, false, &session, selectedRecords, sourceSnap, &procC, &agt, archProcModules, nil)
	if err == nil {
		t.Fatalf("重放到不同实现进程 procC 必须失败，但返回了 nil")
	}
	if !errors.Is(err, ErrIncompatibleReplayTargetModule) {
		t.Fatalf("期望错误为 ErrIncompatibleReplayTargetModule, got: %v", err)
	}
}

func TestDiffEngine_CrossTransportMeshExpectedVsTCPActual_Pass(t *testing.T) {
	payload := []byte("cross_transport_json_or_pb_payload_content")

	var traceExp, traceAct [16]byte
	copy(traceExp[:], []byte("trace_mesh_00001"))
	copy(traceAct[:], []byte("trace_tcp_000002"))

	// Expected response: recorded on dophi_mesh (TransportMesh = 4)
	expectedPkt := buildRspPacketWithAllTiming(
		1001, 0, traceExp, 1700000001, 1700000005, 1700000010, 1700000003, payload,
	)
	expectedPkt[7] = crosrpc.TransportMesh // 4

	// Actual response: replayed over TCP (TransportTCP = 1)
	actualPkt := buildRspPacketWithAllTiming(
		9999, 0, traceAct, 1700000099, 1700000105, 1700000120, 1700000102, payload,
	)
	actualPkt[7] = crosrpc.TransportTCP // 1

	diffResult, payloadIdentical, err := DiffLayer1Header(expectedPkt, actualPkt)
	if err != nil {
		t.Fatalf("DiffLayer1Header failed: %v", err)
	}
	if diffResult.Status != models.ReplayResultPass {
		t.Errorf("expected cross-transport diff to PASS, got %s: %s", diffResult.Status, diffResult.FailureReason)
	}
	if !payloadIdentical {
		t.Errorf("expected payloadIdentical == true for matching payload bytes")
	}
}

func TestCollectReplayTargetServices_ExpandsDispatchAndCompatPIDSuffixFallback(t *testing.T) {
	db := setupIsolatedDiffDB(t)

	prod := models.PlatformArchElement{Identifier: "PROD_DIFF_EXP", NameCn: "重放展开产品", NameEn: "PROD_DIFF_EXP", Type: models.ArchElemTypeProduct}
	_ = db.Create(&prod).Error
	sub := models.PlatformArchElement{Identifier: "SUB_DIFF_EXP", NameCn: "重放展开子系统", NameEn: "SUB_DIFF_EXP", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	_ = db.Create(&sub).Error
	fg := models.PlatformArchElement{Identifier: "FG_DIFF_EXP", NameCn: "功能组", NameEn: "FG_DIFF_EXP", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	_ = db.Create(&fg).Error
	pgrp := models.ArchProcessGroup{Code: "PGRP_DIFF_EXP", Name: "进程组"}
	_ = db.Create(&pgrp).Error
	apOrder := models.ArchProcess{GroupID: models.Uint64Ptr(pgrp.ID), Code: "ap-order-diff", Name: "订单进程"}
	_ = db.Create(&apOrder).Error

	modLib := models.PlatformArchElement{Identifier: "MOD_LIB_DIFF", NameCn: "契约库", NameEn: "MOD_LIB_DIFF", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	modOrder := models.PlatformArchElement{Identifier: "MOD_ORDER_DIFF", NameCn: "订单模块", NameEn: "MOD_ORDER_DIFF", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	modWechat := models.PlatformArchElement{Identifier: "MOD_WECHAT_DIFF", NameCn: "微信模块", NameEn: "MOD_WECHAT_DIFF", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	modAlipay := models.PlatformArchElement{Identifier: "MOD_ALIPAY_DIFF", NameCn: "支付宝模块", NameEn: "MOD_ALIPAY_DIFF", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	_ = db.Create(&modLib).Error
	_ = db.Create(&modOrder).Error
	_ = db.Create(&modWechat).Error
	_ = db.Create(&modAlipay).Error
	if profLib, err := models.EnsureArchProfile(db, 0, modLib, 1); err == nil {
		_ = db.Model(profLib).Update("module_kind", models.ModuleKindContractLib).Error
	}
	for _, m := range []models.PlatformArchElement{modOrder, modWechat, modAlipay} {
		_, _ = models.EnsureArchProfile(db, 0, m, 1)
	}
	_ = db.Create(&models.ModuleProcessBinding{ProductID: 0, ModuleElementID: modOrder.ID, ArchProcessID: apOrder.ID, BindingSource: models.BindingSourceManual}).Error

	contract := models.ServiceContract{ProductID: 0, ServiceName: "demo.payment.PaymentService", DefinerElementID: modLib.ID, ProvideMode: models.ContractProvideModeMultiImpl}
	_ = db.Create(&contract).Error
	_ = db.Create(&models.ModuleService{ProductID: 0, ModuleElementID: models.UintPtr(modWechat.ID), ContractID: &contract.ID, ServiceName: "PaymentService-WeChat", ProtoServiceName: "demo.payment.PaymentService", ImplKey: "WeChat", IsCustomServiceName: true}).Error
	_ = db.Create(&models.ModuleService{ProductID: 0, ModuleElementID: models.UintPtr(modAlipay.ID), ContractID: &contract.ID, ServiceName: "PaymentService-Alipay", ProtoServiceName: "demo.payment.PaymentService", ImplKey: "Alipay", IsCustomServiceName: true}).Error
	_ = db.Create(&models.ModuleDependency{ProductID: 0, ConsumerElementID: modOrder.ID, ContractID: &contract.ID}).Error

	// 1. 验证 collectReplayTargetServices 展开 DISPATCH 契约的全部运行期实例名 (G-07)
	targets := collectReplayTargetServices(db, agentproto.CSGStrategyPubStub, apOrder.ID, nil, nil, nil, nil)
	targetSet := make(map[string]bool, len(targets))
	for _, ts := range targets {
		targetSet[ts] = true
	}
	if !targetSet["demo.payment.PaymentService"] || !targetSet["PaymentService-WeChat"] || !targetSet["PaymentService-Alipay"] {
		t.Fatalf("expected DISPATCH contract and all runtime instances in targets, got %v", targets)
	}

	// 2. 验证 ValidateReplayProcessCompatibility 支持 PID 后缀剥离回退 (G-17)
	session := &models.RecordingSession{Scope: models.ScopeShared, OwnerID: 1}
	sourceSnap := &models.ProcessSnapshotItem{ProcessID: 10, ArchProcessID: 100}
	targetProc := &models.Process{ID: 20, ArchProcessID: 200, EffectiveListenPort: 19001}
	targetAgent := &models.Agent{Scope: models.ScopeShared}
	archProcModules := map[uint64][]uint64{200: {uint64(modWechat.ID)}}
	provideMap := map[string]uint64{"PaymentService-0": uint64(modWechat.ID)}
	selected := []models.RpcRecord{{ServiceName: "PaymentService-0-52341", Operation: "Pay"}}

	if err := ValidateReplayProcessCompatibility(1, false, session, selected, sourceSnap, targetProc, targetAgent, archProcModules, provideMap); err != nil {
		t.Fatalf("expected PID-stripped compatibility match to pass, got: %v", err)
	}
}
