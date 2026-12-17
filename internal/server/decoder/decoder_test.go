package decoder

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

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

func setupIsolatedDecoderDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testutil.SetupContractDB(t)
	return db
}

// buildTestOrderDescriptorBytes 构造合法的 FileDescriptorSet 二进制字节流
func buildTestOrderDescriptorBytes(t *testing.T, pkgName, svcName, methodName string, extraField bool) []byte {
	t.Helper()

	reqFields := []*descriptorpb.FieldDescriptorProto{
		{
			Name:   proto.String("order_id"),
			Number: proto.Int32(1),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_UINT64.Enum(),
		},
		{
			Name:   proto.String("buyer_name"),
			Number: proto.Int32(2),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
		},
	}
	if extraField {
		reqFields = append(reqFields, &descriptorpb.FieldDescriptorProto{
			Name:   proto.String("coupon_code"),
			Number: proto.Int32(3),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
		})
	}

	reqTypeName := "." + svcName + "Req"
	rspTypeName := "." + svcName + "Rsp"
	if pkgName != "" {
		reqTypeName = "." + pkgName + "." + svcName + "Req"
		rspTypeName = "." + pkgName + "." + svcName + "Rsp"
	}

	fileProto := &descriptorpb.FileDescriptorProto{
		Syntax:  proto.String("proto3"),
		Name:    proto.String("dophi/order/v1/trade.proto"),
		Package: proto.String(pkgName),
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name:  proto.String(svcName + "Req"),
				Field: reqFields,
			},
			{
				Name: proto.String(svcName + "Rsp"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("accepted"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum(),
					},
				},
			},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String(svcName),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String(methodName),
						InputType:  proto.String(reqTypeName),
						OutputType: proto.String(rspTypeName),
					},
				},
			},
		},
	}

	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{fileProto},
	}
	raw, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("序列化测试 FileDescriptorSet 失败: %v", err)
	}
	return raw
}

// buildTestCrosReqFrame 构造完整的 24B 公共头 + 256B V05 请求会话头 + Payload 的 CROS RPC 请求帧
func buildTestCrosReqFrame(sno uint64, serviceName, operation string, payload []byte) []byte {
	const reqHeadLen = 256
	reqHead := make([]byte, reqHeadLen)
	binary.BigEndian.PutUint16(reqHead[0:2], 5) // V05
	binary.BigEndian.PutUint16(reqHead[2:4], reqHeadLen)
	copy(reqHead[8:72], []byte(serviceName))
	copy(reqHead[72:136], []byte(operation))
	reqHead[136] = crosrpc.ReqTypeSync

	var comm crosrpc.CommHead
	copy(comm.Magic[:], []byte(crosrpc.MagicPrefix))
	comm.TransportProto = crosrpc.TransportTCP
	comm.SNO = sno
	comm.HeadLen = reqHeadLen
	comm.Length = uint32(reqHeadLen + len(payload))
	comm.MsgType = crosrpc.MsgTypeReq
	comm.IsPacked = 1

	frame := make([]byte, 0, crosrpc.CommHeadLen+reqHeadLen+len(payload))
	frame = append(frame, comm.Marshal()...)
	frame = append(frame, reqHead...)
	frame = append(frame, payload...)
	return frame
}

func TestProtoSchemaUploadAndDashServiceName(t *testing.T) {
	db := setupIsolatedDecoderDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, db, "DEC_UPLOAD")
	pid := tree.Product.ID

	// 1. 上传合法 .pb: package = "dophi.order.v1", service = "TradeService", method = "CreateOrder"
	validPB := buildTestOrderDescriptorBytes(t, "dophi.order.v1", "TradeService", "CreateOrder", false)
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			t.Fatalf("NewRegistry 失败: %v", err)
		}
		schema, ops, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "order_trade",
			VersionTag:   "v1.0.0",
			FileName:     "../../unsafe/path/order_trade.pb",
			Description:  "订单交易核心 IDL",
			RawBytes:     validPB,
			AutoActivate: false,
			OperatorID:   1,
		})
		if err != nil {
			t.Fatalf("上传合法 .pb 失败: %v", err)
		}
		if schema.Version != 1 || schema.FileName != "order_trade.pb" {
			t.Fatalf("版本号或净化文件名不符合预期: version=%d file_name=%q", schema.Version, schema.FileName)
		}
		if len(ops) != 1 {
			t.Fatalf("期望提取 1 条操作映射，实际为 %d", len(ops))
		}
		if ops[0].ServiceName != "dophi.order.v1.TradeService" || ops[0].Operation != "CreateOrder" {
			t.Fatalf("A-07 服务名映射错误: service_name=%q operation=%q, 期望 dophi.order.v1.TradeService / CreateOrder",
				ops[0].ServiceName, ops[0].Operation)
		}

		// 2. 上传 > 16MB 文件 -> ErrDescriptorTooLarge (400)
		oversizeBytes := bytes.Repeat([]byte{0x0a}, MaxDescriptorFileSize+1)
		if _, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID: pid,
			Name:      "oversize_pb",
			FileName:  "huge.pb",
			RawBytes:  oversizeBytes,
		}); !errors.Is(err, ErrDescriptorTooLarge) {
			t.Fatalf("上传超 16MB 文件期望返回 ErrDescriptorTooLarge，实际为: %v", err)
		}

		// 3. 上传损坏字节流 -> ErrInvalidDescriptorProto (400)
		if _, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID: pid,
			Name:      "corrupted_pb",
			FileName:  "bad.pb",
			RawBytes:  []byte{0xff, 0x00, 0x13, 0x37, 0xde, 0xad, 0xbe, 0xef},
		}); !errors.Is(err, ErrInvalidDescriptorProto) {
			t.Fatalf("上传损坏 .pb 期望返回 ErrInvalidDescriptorProto，实际为: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool 失败: %v", err)
	}
}

func TestProtoSchemaActivateConflictAndHistoryImmutability(t *testing.T) {
	db := setupIsolatedDecoderDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, db, "DEC_CONF")
	pid := tree.Product.ID

	// 1. 在默认池上传并激活 order.pb v1，以及验证跨描述集接口冲突
	pbV1 := buildTestOrderDescriptorBytes(t, "dophi.order.v1", "TradeService", "CreateOrder", false)
	var orderV1, dupV1 *models.ProtoSchema
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			t.Fatalf("NewRegistry 失败: %v", err)
		}
		var opsErr error
		orderV1, _, _, opsErr = txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "order.pb",
			FileName:     "order.pb",
			RawBytes:     pbV1,
			AutoActivate: true,
		})
		if opsErr != nil {
			t.Fatalf("上传并自动激活 order.pb v1 失败: %v", opsErr)
		}
		if !orderV1.IsActive || orderV1.Version != 1 {
			t.Fatalf("期望 order.pb v1 处于激活态，实际 is_active=%v version=%d", orderV1.IsActive, orderV1.Version)
		}

		// 上传另一名称 trade_dup.pb v1（含相同接口）并尝试激活 -> 409 Conflict + 冲突明细
		dupV1, _, _, opsErr = txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "trade_dup.pb",
			FileName:     "trade_dup.pb",
			SourceType:   models.ProtoSourceGitSync,
			RawBytes:     pbV1,
			AutoActivate: false,
		})
		if opsErr != nil {
			t.Fatalf("上传未激活的 trade_dup.pb 失败: %v", opsErr)
		}
		_, _, _, err = txReg.ActivateSchemaVersion(dupV1.ID)
		if !errors.Is(err, ErrSchemaOperationConflict) {
			t.Fatalf("跨描述集激活冲突接口期望返回 ErrSchemaOperationConflict，实际为: %v", err)
		}
		var conflictErr *SchemaConflictError
		if !errors.As(err, &conflictErr) || len(conflictErr.Conflicts) != 1 {
			t.Fatalf("期望返回 1 条冲突明细，实际为: %+v", err)
		}
		if conflictErr.Conflicts[0].ConflictSchemaName != "order.pb" || conflictErr.Conflicts[0].ServiceName != "dophi.order.v1.TradeService" {
			t.Fatalf("冲突明细内容不准确: %+v", conflictErr.Conflicts[0])
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool v1 失败: %v", err)
	}

	// 模拟已落盘一条历史 RpcRecord，快照记录 schema_id=orderV1.ID, schema_version=1
	now := time.Now().UTC()
	v1Int := orderV1.Version
	histRec := models.RpcRecord{
		CreatedAt:       now,
		ProductID:       pid,
		SessionID:       501,
		SeqNo:           1,
		AgentID:         1,
		ProcessID:       1,
		CapturedPID:     2001,
		ConnKey:         "127.0.0.1:50000-127.0.0.1:9001",
		Direction:       models.RpcDirIngress,
		ExchangeType:    models.ExchangeUnary,
		SrcAddr:         "127.0.0.1:50000",
		DstAddr:         "127.0.0.1:9001",
		ReqCapturedAtNs: now.UnixNano(),
		SNO:             models.U64Numeric(10001),
		ServiceName:     "dophi.order.v1.TradeService",
		Operation:       "CreateOrder",
		HeadersJSON:     datatypes.JSON([]byte(`{}`)),
		SchemaID:        &orderV1.ID,
		SchemaVersion:   &v1Int,
		DecodeStatus:    DecodeStatusDecodedJSON,
		PayloadJSON:     datatypes.JSON([]byte(`{"req":{"buyer_name":"Alice"}}`)),
	}
	if err := db.Create(&histRec).Error; err != nil {
		t.Fatalf("写入历史 RpcRecord 失败: %v", err)
	}

	// 2. 在第二契约版本池上传同名 order.pb 并激活 -> 跨版本池隔离且历史 RpcRecord.SchemaVersion 保持 1 不变
	verPool2 := models.ProductVersion{
		ProductID:        pid,
		VersionCode:      "V2",
		Name:             "V2",
		Status:           models.VersionActive,
		TargetBranch:     "v2",
		FallbackBranches: []string{},
	}
	if err := db.Create(&verPool2).Error; err != nil {
		t.Fatalf("创建第二契约版本失败: %v", err)
	}
	pbV2 := buildTestOrderDescriptorBytes(t, "dophi.order.v1", "TradeService", "CreateOrder", true)
	if err := models.WithPool(db, pid, verPool2.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			return err
		}
		orderV2, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "order.pb",
			FileName:     "order_v2.pb",
			SourceType:   models.ProtoSourceGitSync,
			RawBytes:     pbV2,
			AutoActivate: true,
		})
		if err != nil {
			t.Fatalf("在 V2 版本池上传并激活 order.pb 失败: %v", err)
		}
		if !orderV2.IsActive {
			t.Fatalf("期望 V2 版本池中 order.pb 处于激活态")
		}
		if _, err := txReg.DeleteSchemaVersion(orderV2.ID); !errors.Is(err, ErrDeleteActiveSchema) {
			t.Fatalf("删除生效版本期望返回 ErrDeleteActiveSchema，实际为: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool v2 失败: %v", err)
	}

	var verifyHist models.RpcRecord
	if err := db.Where("id = ? AND created_at = ?", histRec.ID, now).First(&verifyHist).Error; err != nil {
		t.Fatalf("查询历史 RpcRecord 失败: %v", err)
	}
	if verifyHist.SchemaVersion == nil || *verifyHist.SchemaVersion != 1 {
		t.Fatalf("切换生效版本后历史记录 SchemaVersion 被篡改: 期望 1，实际为 %v", verifyHist.SchemaVersion)
	}

	// 3. 删除非生效草稿 trade_dup.pb -> 成功
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			return err
		}
		if _, err := txReg.DeleteSchemaVersion(dupV1.ID); err != nil {
			t.Fatalf("删除非生效草稿期望成功，实际报错: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool delete draft 失败: %v", err)
	}
}

func TestDynamicPBDecodeAndFallbackHex(t *testing.T) {
	db := setupIsolatedDecoderDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, db, "DEC_DYN")
	pid := tree.Product.ID
	reg, err := NewRegistry(db)
	if err != nil {
		t.Fatalf("NewRegistry 失败: %v", err)
	}

	pbBytes := buildTestOrderDescriptorBytes(t, "dophi.order.v1", "TradeService", "CreateOrder", false)
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			return err
		}
		if _, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "order_runtime.pb",
			FileName:     "order_runtime.pb",
			RawBytes:     pbBytes,
			AutoActivate: true,
		}); err != nil {
			t.Fatalf("上传并激活描述集失败: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool 失败: %v", err)
	}
	if err := reg.ReloadProduct(pid); err != nil {
		t.Fatalf("ReloadProduct 失败: %v", err)
	}

	// 构造含 uint64 = MaxUint64 (18446744073709551615) 的真实 Protobuf 二进制载荷
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(pbBytes, &fds); err != nil {
		t.Fatalf("Unmarshal fds 失败: %v", err)
	}
	files, err := protodesc.NewFiles(&fds)
	if err != nil {
		t.Fatalf("NewFiles 失败: %v", err)
	}
	desc, err := files.FindDescriptorByName("dophi.order.v1.TradeServiceReq")
	if err != nil {
		t.Fatalf("查找 TradeServiceReq 描述符失败: %v", err)
	}
	msgDesc := desc.(protoreflect.MessageDescriptor)
	dynMsg := dynamicpb.NewMessage(msgDesc)
	dynMsg.Set(msgDesc.Fields().ByName("order_id"), protoreflect.ValueOfUint64(math.MaxUint64))
	dynMsg.Set(msgDesc.Fields().ByName("buyer_name"), protoreflect.ValueOfString("张三"))
	payloadBytes, err := proto.Marshal(dynMsg)
	if err != nil {
		t.Fatalf("序列化动态测试请求失败: %v", err)
	}

	// 1. 输入匹配生效 .pb 且含 uint64 大整数的 CROS RPC 请求帧 (SC-04)
	matchedFrame := buildTestCrosReqFrame(0x000000010009A2B3, "dophi.order.v1.TradeService", "CreateOrder", payloadBytes)
	decoded, err := reg.DecodeCrosFrameForProduct(pid, matchedFrame, false)
	if err != nil {
		t.Fatalf("DecodeCrosFrame 失败: %v", err)
	}
	if decoded.Decode.DecodeStatus != DecodeStatusDecodedJSON {
		t.Fatalf("期望 DecodeStatus == %q，实际为 %q", DecodeStatusDecodedJSON, decoded.Decode.DecodeStatus)
	}

	var parsedJSON map[string]any
	if err := json.Unmarshal(decoded.Decode.JSONBytes, &parsedJSON); err != nil {
		t.Fatalf("解析输出 JSON 失败: %v (raw=%s)", err, string(decoded.Decode.JSONBytes))
	}
	if parsedJSON["order_id"] != "18446744073709551615" {
		t.Fatalf("uint64 大整数未编码为无损十进制字符串: 期望 \"18446744073709551615\"，实际为 %T (%v)",
			parsedJSON["order_id"], parsedJSON["order_id"])
	}
	if parsedJSON["buyer_name"] != "张三" {
		t.Fatalf("buyer_name 解码错误: %v", parsedJSON["buyer_name"])
	}

	// 2. 输入未注册接口的 CROS RPC 帧 -> NO_SCHEMA_RAW_HEX，保留完整协议头且不报错
	unregisteredFrame := buildTestCrosReqFrame(998877, "dophi.unknown.v1.GhostSvc", "Ping", []byte{0xde, 0xad, 0xbe, 0xef})
	fallback, err := reg.DecodeCrosFrameForProduct(pid, unregisteredFrame, false)
	if err != nil {
		t.Fatalf("未注册接口降级解码不应报错，实际报错: %v", err)
	}
	if fallback.Decode.DecodeStatus != DecodeStatusNoSchemaRawHex {
		t.Fatalf("期望降级状态为 %q，实际为 %q", DecodeStatusNoSchemaRawHex, fallback.Decode.DecodeStatus)
	}
	if fallback.CommHead.SNO != 998877 || fallback.ServiceName != "dophi.unknown.v1.GhostSvc" || fallback.Operation != "Ping" {
		t.Fatalf("降级后协议头丢失: sno=%d svc=%q op=%q", fallback.CommHead.SNO, fallback.ServiceName, fallback.Operation)
	}
	if fallback.Decode.RawHex != "deadbeef" {
		t.Fatalf("期望 RawHex == \"deadbeef\"，实际为 %q", fallback.Decode.RawHex)
	}
}

// buildTestBaseLibDescriptorBytes 构造 0 Service 纯公共消息包 common-base.pb (引用 google/protobuf/timestamp.proto)
func buildTestBaseLibDescriptorBytes(t *testing.T, withMoney bool) []byte {
	t.Helper()

	baseHeaderFields := []*descriptorpb.FieldDescriptorProto{
		{
			Name:   proto.String("trace_id"),
			Number: proto.Int32(1),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
		},
		{
			Name:     proto.String("timestamp"),
			Number:   proto.Int32(2),
			Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
			TypeName: proto.String(".google.protobuf.Timestamp"),
		},
	}

	messages := []*descriptorpb.DescriptorProto{
		{
			Name:  proto.String("BaseHeader"),
			Field: baseHeaderFields,
		},
	}

	if withMoney {
		moneyFields := []*descriptorpb.FieldDescriptorProto{
			{
				Name:   proto.String("currency"),
				Number: proto.Int32(1),
				Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
			},
			{
				Name:   proto.String("amount"),
				Number: proto.Int32(2),
				Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:   descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum(),
			},
		}
		messages = append(messages, &descriptorpb.DescriptorProto{
			Name:  proto.String("Money"),
			Field: moneyFields,
		})
	}

	fileProto := &descriptorpb.FileDescriptorProto{
		Syntax:      proto.String("proto3"),
		Name:        proto.String("common/base.proto"),
		Package:     proto.String("common"),
		Dependency:  []string{"google/protobuf/timestamp.proto"},
		MessageType: messages,
		Service:     []*descriptorpb.ServiceDescriptorProto{}, // 0 Service
	}

	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{fileProto},
	}
	raw, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("序列化 common-base.pb 失败: %v", err)
	}
	return raw
}

// buildTestOrderWithBaseDescriptorBytes 构造不带 --include_imports 的拆包 order.pb (外部依赖 common/base.proto)
func buildTestOrderWithBaseDescriptorBytes(t *testing.T, includeCancel bool) []byte {
	t.Helper()

	reqFields := []*descriptorpb.FieldDescriptorProto{
		{
			Name:     proto.String("header"),
			Number:   proto.Int32(1),
			Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
			TypeName: proto.String(".common.BaseHeader"),
		},
		{
			Name:     proto.String("total_fee"),
			Number:   proto.Int32(2),
			Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
			TypeName: proto.String(".common.Money"),
		},
		{
			Name:   proto.String("order_id"),
			Number: proto.Int32(3),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
		},
	}

	rspFields := []*descriptorpb.FieldDescriptorProto{
		{
			Name:     proto.String("header"),
			Number:   proto.Int32(1),
			Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
			TypeName: proto.String(".common.BaseHeader"),
		},
		{
			Name:   proto.String("success"),
			Number: proto.Int32(2),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum(),
		},
	}

	messages := []*descriptorpb.DescriptorProto{
		{
			Name:  proto.String("CreateOrderReq"),
			Field: reqFields,
		},
		{
			Name:  proto.String("CreateOrderRsp"),
			Field: rspFields,
		},
	}

	methods := []*descriptorpb.MethodDescriptorProto{
		{
			Name:       proto.String("CreateOrder"),
			InputType:  proto.String(".order.CreateOrderReq"),
			OutputType: proto.String(".order.CreateOrderRsp"),
		},
	}

	if includeCancel {
		messages = append(messages, &descriptorpb.DescriptorProto{
			Name: proto.String("CancelOrderReq"),
			Field: []*descriptorpb.FieldDescriptorProto{
				{
					Name:   proto.String("order_id"),
					Number: proto.Int32(1),
					Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
					Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
				},
			},
		}, &descriptorpb.DescriptorProto{
			Name: proto.String("CancelOrderRsp"),
			Field: []*descriptorpb.FieldDescriptorProto{
				{
					Name:   proto.String("cancelled"),
					Number: proto.Int32(1),
					Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
					Type:   descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum(),
				},
			},
		})

		methods = append(methods, &descriptorpb.MethodDescriptorProto{
			Name:       proto.String("CancelOrder"),
			InputType:  proto.String(".order.CancelOrderReq"),
			OutputType: proto.String(".order.CancelOrderRsp"),
		})
	}

	fileProto := &descriptorpb.FileDescriptorProto{
		Syntax:      proto.String("proto3"),
		Name:        proto.String("order/order.proto"),
		Package:     proto.String("order"),
		Dependency:  []string{"common/base.proto"},
		MessageType: messages,
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name:   proto.String("OrderService"),
				Method: methods,
			},
		},
	}

	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{fileProto},
	}
	raw, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("序列化 order.pb 失败: %v", err)
	}
	return raw
}

// buildTestPaymentWithBundledBaseDescriptorBytes 构造带 --include_imports 的 payment.pb (内嵌 common/base.proto 且 base.proto 含 HealthService)
func buildTestPaymentWithBundledBaseDescriptorBytes(t *testing.T) []byte {
	t.Helper()

	baseFile := &descriptorpb.FileDescriptorProto{
		Syntax:     proto.String("proto3"),
		Name:       proto.String("common/base.proto"),
		Package:    proto.String("common"),
		Dependency: []string{"google/protobuf/timestamp.proto"},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("BaseHeader"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("trace_id"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
					{
						Name:     proto.String("timestamp"),
						Number:   proto.Int32(2),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".google.protobuf.Timestamp"),
					},
				},
			},
			{
				Name: proto.String("Money"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("currency"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
					{
						Name:   proto.String("amount"),
						Number: proto.Int32(2),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum(),
					},
				},
			},
			{
				Name: proto.String("HealthCheckReq"),
			},
			{
				Name: proto.String("HealthCheckRsp"),
			},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("HealthService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String("CheckHealth"),
						InputType:  proto.String(".common.HealthCheckReq"),
						OutputType: proto.String(".common.HealthCheckRsp"),
					},
				},
			},
		},
	}

	paymentFile := &descriptorpb.FileDescriptorProto{
		Syntax:     proto.String("proto3"),
		Name:       proto.String("payment/payment.proto"),
		Package:    proto.String("payment"),
		Dependency: []string{"common/base.proto"},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("PayReq"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto.String("amount"),
						Number:   proto.Int32(1),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".common.Money"),
					},
				},
			},
			{
				Name: proto.String("PayRsp"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto.String("header"),
						Number:   proto.Int32(1),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".common.BaseHeader"),
					},
				},
			},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("PaymentService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String("Pay"),
						InputType:  proto.String(".payment.PayReq"),
						OutputType: proto.String(".payment.PayRsp"),
					},
				},
			},
		},
	}

	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{baseFile, paymentFile},
	}
	raw, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("序列化 payment.pb 失败: %v", err)
	}
	return raw
}

func TestCrossSchemaClosure_DeduplicateBundledBase_ZeroServiceBaseLib_AndOwnFileOpsOnly(t *testing.T) {
	db := setupIsolatedDecoderDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, db, "DEC_CLOS")
	pid := tree.Product.ID

	baseBytes := buildTestBaseLibDescriptorBytes(t, true)
	orderBytes := buildTestOrderWithBaseDescriptorBytes(t, false)
	payBytes := buildTestPaymentWithBundledBaseDescriptorBytes(t)

	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			t.Fatalf("NewRegistry 失败: %v", err)
		}

		// 1. common-base.pb (0 Service, Category = BASE_LIB, 引用 google/protobuf/timestamp.proto 但未手动上传 WKT)
		baseSchema, baseOps, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "common-base",
			Category:     models.ProtoCategoryBaseLib,
			VersionTag:   "v1.0.0",
			FileName:     "common-base.pb",
			RawBytes:     baseBytes,
			AutoActivate: true,
		})
		if err != nil {
			t.Fatalf("上传并激活 common-base.pb 失败: %v", err)
		}
		if baseSchema.OperationCount != 0 || len(baseOps) != 0 {
			t.Fatalf("BASE_LIB 期望 OperationCount == 0, 实际为 %d", baseSchema.OperationCount)
		}
		if !baseSchema.IsActive {
			t.Fatalf("common-base 期望处于激活态")
		}

		// 2. order.pb 不带 --include_imports 拆包编译 (外部依赖 common/base.proto)
		orderSchema, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "order-biz",
			Category:     models.ProtoCategoryBusiness,
			VersionTag:   "v1.0.0",
			FileName:     "order.pb",
			RawBytes:     orderBytes,
			AutoActivate: true,
		})
		if err != nil {
			t.Fatalf("上传并激活 order.pb 失败: %v", err)
		}
		if !orderSchema.IsActive {
			t.Fatalf("order.pb 期望处于激活态")
		}
		var orderProtoFiles []string
		_ = json.Unmarshal(orderSchema.ProtoFiles, &orderProtoFiles)
		if len(orderProtoFiles) != 1 || orderProtoFiles[0] != "order/order.proto" {
			t.Fatalf("order.pb OwnProtoFiles 期望 [order/order.proto], 实际: %v", orderProtoFiles)
		}
		var orderExtImports []string
		_ = json.Unmarshal(orderSchema.ExternalImports, &orderExtImports)
		if len(orderExtImports) != 1 || orderExtImports[0] != "common/base.proto" {
			t.Fatalf("order.pb ExternalImports 期望包含 [common/base.proto], 实际: %v", orderExtImports)
		}

		// 3. payment.pb 带 --include_imports 打包了 common/base.proto (且 base.proto 含 HealthService)
		paySchema, payOps, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "payment-biz",
			Category:     models.ProtoCategoryBusiness,
			VersionTag:   "v1.0.0",
			FileName:     "payment.pb",
			RawBytes:     payBytes,
			AutoActivate: true,
		})
		if err != nil {
			t.Fatalf("上传并激活带 bundled base 的 payment.pb 失败 (可能去重冲突或 file already registered): %v", err)
		}
		if !paySchema.IsActive {
			t.Fatalf("payment.pb 期望处于激活态")
		}
		// 验证仅提取自有 Service (PaymentService)，不重复提取 base.proto 的 HealthService
		if len(payOps) != 1 || payOps[0].ServiceName != "payment.PaymentService" || payOps[0].Operation != "Pay" {
			t.Fatalf("payment.pb 提取的操作不符合预期，期望仅提取 1 个 payment.PaymentService:Pay，实际为 %d 条: %+v", len(payOps), payOps)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool 失败: %v", err)
	}
}

// buildTestTradeBaseDescriptorBytes 构造 trade/base.proto 基础依赖库
func buildTestTradeBaseDescriptorBytes(t *testing.T, withMoney bool) []byte {
	t.Helper()
	messages := []*descriptorpb.DescriptorProto{
		{
			Name: proto.String("TradeHeader"),
			Field: []*descriptorpb.FieldDescriptorProto{
				{
					Name:   proto.String("trace_id"),
					Number: proto.Int32(1),
					Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
					Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
				},
			},
		},
	}
	if withMoney {
		messages = append(messages, &descriptorpb.DescriptorProto{
			Name: proto.String("TradeMoney"),
			Field: []*descriptorpb.FieldDescriptorProto{
				{
					Name:   proto.String("amount"),
					Number: proto.Int32(1),
					Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
					Type:   descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum(),
				},
			},
		})
	}
	fileProto := &descriptorpb.FileDescriptorProto{
		Syntax:      proto.String("proto3"),
		Name:        proto.String("trade/base.proto"),
		Package:     proto.String("trade.base"),
		MessageType: messages,
	}
	fds := &descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{fileProto}}
	raw, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("序列化 trade/base.proto 失败: %v", err)
	}
	return raw
}

// buildTestTradeBizDescriptorBytes 构造依赖 trade/base.proto 的 trade/biz.proto
func buildTestTradeBizDescriptorBytes(t *testing.T) []byte {
	t.Helper()
	fileProto := &descriptorpb.FileDescriptorProto{
		Syntax:     proto.String("proto3"),
		Name:       proto.String("trade/biz.proto"),
		Package:    proto.String("trade.biz"),
		Dependency: []string{"trade/base.proto"},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("TradePayReq"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto.String("money"),
						Number:   proto.Int32(1),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".trade.base.TradeMoney"),
					},
				},
			},
			{
				Name: proto.String("TradePayRsp"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto.String("header"),
						Number:   proto.Int32(1),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".trade.base.TradeHeader"),
					},
				},
			},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("TradePayService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String("Pay"),
						InputType:  proto.String(".trade.biz.TradePayReq"),
						OutputType: proto.String(".trade.biz.TradePayRsp"),
					},
				},
			},
		},
	}
	fds := &descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{fileProto}}
	raw, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("序列化 trade/biz.proto 失败: %v", err)
	}
	return raw
}

func TestUploadNewVersion_InheritsDiffIgnorePaths_AndDraftBorrowsInactiveBaseLib(t *testing.T) {
	db := setupIsolatedDecoderDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, db, "DEC_DRAFT")
	pid := tree.Product.ID

	baseBytes := buildTestBaseLibDescriptorBytes(t, true)
	orderV1Bytes := buildTestOrderWithBaseDescriptorBytes(t, false)
	tradeBaseBytes := buildTestTradeBaseDescriptorBytes(t, true)
	tradeBizBytes := buildTestTradeBizDescriptorBytes(t)

	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			t.Fatalf("NewRegistry 失败: %v", err)
		}

		// 先激活 BASE_LIB
		_, _, _, err = txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "common-base",
			Category:     models.ProtoCategoryBaseLib,
			RawBytes:     baseBytes,
			AutoActivate: true,
		})
		if err != nil {
			t.Fatalf("上传 BASE_LIB 失败: %v", err)
		}

		// 1. 上传 order-service (含 CreateOrder) 并配置 diff_ignore_paths = ["header.timestamp", "trace_id"]
		orderV1, opsV1, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "order-service",
			Category:     models.ProtoCategoryBusiness,
			RawBytes:     orderV1Bytes,
			AutoActivate: true,
		})
		if err != nil {
			t.Fatalf("上传 order-service 失败: %v", err)
		}
		if len(opsV1) != 1 || orderV1.Version != 1 {
			t.Fatalf("order-service 方法数或版本号不符: ops=%d version=%d", len(opsV1), orderV1.Version)
		}

		_, updatedOp, err := txReg.UpdateOperationIgnorePaths(opsV1[0].ID, []string{"header.timestamp", "trace_id"})
		if err != nil {
			t.Fatalf("更新忽略路径失败: %v", err)
		}
		var ignores []string
		_ = json.Unmarshal(updatedOp.DiffIgnorePaths, &ignores)
		if len(ignores) != 2 || ignores[0] != "header.timestamp" || ignores[1] != "trace_id" {
			t.Fatalf("操作忽略路径未落库: %v", ignores)
		}

		// 2. 先以 auto_activate=false 上传未激活草稿 trade-base (BASE_LIB)，再以 auto_activate=false 上传依赖它的 trade-biz
		tradeBaseDraft, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "trade-base",
			Category:     models.ProtoCategoryBaseLib,
			SourceType:   models.ProtoSourceGitSync,
			RawBytes:     tradeBaseBytes,
			AutoActivate: false,
		})
		if err != nil {
			t.Fatalf("上传草稿 trade-base 失败: %v", err)
		}
		if tradeBaseDraft.IsActive {
			t.Fatalf("trade-base 期望为未激活草稿")
		}

		tradeBizDraft, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "trade-biz",
			Category:     models.ProtoCategoryBusiness,
			SourceType:   models.ProtoSourceGitSync,
			RawBytes:     tradeBizBytes,
			AutoActivate: false,
		})
		if err != nil {
			t.Fatalf("借用未激活 BASE_LIB 上传草稿 trade-biz 失败: %v", err)
		}
		if tradeBizDraft.IsActive {
			t.Fatalf("trade-biz 期望为未激活草稿")
		}

		// 单独激活 trade-biz (其前置 trade-base 尚未激活) -> CompileTrialPool 拦截返 409 broken_dependents
		_, _, _, err = txReg.ActivateSchemaVersion(tradeBizDraft.ID)
		if err == nil {
			t.Fatalf("单独激活缺失前置基础库的 trade-biz 期望被拦截，但成功了！")
		}
		var brokenErr *SchemaBrokenDependentsError
		if !errors.As(err, &brokenErr) {
			t.Fatalf("期望返回 SchemaBrokenDependentsError，实际为: %T (%v)", err, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool 失败: %v", err)
	}
}

func TestCompileTrialPool_BatchActivate_DeactivateReverseDep_AndUnifiedRuntimeDecode(t *testing.T) {
	db := setupIsolatedDecoderDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, db, "DEC_TRIAL")
	pid := tree.Product.ID
	reg, err := NewRegistry(db)
	if err != nil {
		t.Fatalf("NewRegistry 失败: %v", err)
	}

	tradeBaseBytes := buildTestTradeBaseDescriptorBytes(t, true)
	tradeBizBytes := buildTestTradeBizDescriptorBytes(t)
	brokenBaseBytes := buildTestTradeBaseDescriptorBytes(t, false) // withMoney = false

	var tradeBaseV1, tradeBizV1 *models.ProtoSchema
	var payOp models.ProtoOperation
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			return err
		}

		// 上传未激活 trade-base 与 trade-biz
		tradeBaseV1, _, _, err = txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "trade-base",
			Category:     models.ProtoCategoryBaseLib,
			SourceType:   models.ProtoSourceGitSync,
			RawBytes:     tradeBaseBytes,
			AutoActivate: false,
		})
		if err != nil {
			t.Fatalf("上传 trade-base 失败: %v", err)
		}

		tradeBizV1, _, _, err = txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "trade-biz",
			Category:     models.ProtoCategoryBusiness,
			SourceType:   models.ProtoSourceGitSync,
			RawBytes:     tradeBizBytes,
			AutoActivate: false,
		})
		if err != nil {
			t.Fatalf("上传 trade-biz 失败: %v", err)
		}

		// 1. BatchActivate([trade-base, trade-biz]) 单个数据库事务原子激活两包
		activated, count, err := txReg.BatchActivate([]uint64{tradeBaseV1.ID, tradeBizV1.ID})
		if err != nil {
			t.Fatalf("批量原子激活失败: %v", err)
		}
		if len(activated) != 2 || count < 1 {
			t.Fatalf("批量激活返回数量不符: %d, ops=%d", len(activated), count)
		}

		// 2. 尝试 Deactivate(trade-base) -> 被 CompileTrialPool 拦截返 broken_dependents
		_, _, err = txReg.DeactivateSchemaVersion(tradeBaseV1.ID)
		if err == nil {
			t.Fatalf("停用被依赖的基础库 trade-base 期望被 CompileTrialPool 拦截，但成功执行了！")
		}
		var deactBroken *SchemaBrokenDependentsError
		if !errors.As(err, &deactBroken) {
			t.Fatalf("停用期望返回 SchemaBrokenDependentsError，实际: %v", err)
		}

		// 3. 试编译删除了 Money 的破坏性版本 trade-base -> 由 CompileTrialPool 反向依赖保护拦截
		brokenBaseSchema := *tradeBaseV1
		brokenBaseSchema.Version = 2
		brokenBaseSchema.DescriptorBytes = brokenBaseBytes
		err = txReg.CompileTrialPool([]models.ProtoSchema{brokenBaseSchema, *tradeBizV1}, map[uint64][]models.ProtoOperation{})
		if err == nil {
			t.Fatalf("反向依赖被破坏期望被 CompileTrialPool 拦截，但成功执行了！")
		}
		var actBroken *SchemaBrokenDependentsError
		if !errors.As(err, &actBroken) {
			t.Fatalf("试编译期望返回 SchemaBrokenDependentsError，实际: %v", err)
		}

		if err := tx.Where("service_name = ? AND operation = ?", "trade.biz.TradePayService", "Pay").First(&payOp).Error; err != nil {
			t.Fatalf("查询 trade.biz.TradePayService:Pay 失败: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool 失败: %v", err)
	}

	if err := reg.ReloadProduct(pid); err != nil {
		t.Fatalf("ReloadProduct 失败: %v", err)
	}

	// 验证运行时联合动态解码
	compiled := reg.CurrentForProduct(pid)
	if compiled == nil || compiled.Files == nil {
		t.Fatalf("CompiledRegistry.Files 未成功构建")
	}

	payReqDesc, err := compiled.Files.FindDescriptorByName("trade.biz.TradePayReq")
	if err != nil || payReqDesc == nil {
		t.Fatalf("未能在联合类型池中找到 trade.biz.TradePayReq: %v", err)
	}
	payMsgDesc := payReqDesc.(protoreflect.MessageDescriptor)
	payMsg := dynamicpb.NewMessage(payMsgDesc)

	// 设置嵌套消息 TradeMoney
	moneyFd := payMsgDesc.Fields().ByName("money")
	moneyMsg := dynamicpb.NewMessage(moneyFd.Message())
	moneyMsg.Set(moneyFd.Message().Fields().ByName("amount"), protoreflect.ValueOfInt64(9900))
	payMsg.Set(moneyFd, protoreflect.ValueOfMessage(moneyMsg))

	payPayload, err := proto.Marshal(payMsg)
	if err != nil {
		t.Fatalf("序列化测试 Pay 报文失败: %v", err)
	}

	decodeRes := reg.DecodePayloadToJSONForProduct(pid, "trade.biz.TradePayService", "Pay", crosrpc.MsgTypeReq, payPayload)
	if decodeRes.DecodeStatus != DecodeStatusDecodedJSON {
		t.Fatalf("DecodeStatus 期望 DECODED_JSON，实际为: %s", decodeRes.DecodeStatus)
	}
	var jsonMap map[string]any
	_ = json.Unmarshal(decodeRes.JSONBytes, &jsonMap)
	if jsonMap["money"] == nil {
		t.Fatalf("嵌套 money 字段解码缺失: %s", string(decodeRes.JSONBytes))
	}

	// 4. 使用 GetOperationSchemaTree 提取字段字典树 -> 成功展开
	treeActive, err := reg.GetOperationSchemaTree(payOp.ID)
	if err != nil {
		t.Fatalf("提取激活态方法字段字典树失败: %v", err)
	}
	if treeActive.ReqMessage == nil || len(treeActive.ReqMessage.Fields) == 0 {
		t.Fatalf("激活态字段字典树 ReqMessage 为空")
	}
}

func TestCompiledRegistry_CustomServiceNameAliasAndPerImplIgnores(t *testing.T) {
	db := setupIsolatedDecoderDB(t)
	reg, err := NewRegistry(db)
	if err != nil {
		t.Fatalf("NewRegistry 失败: %v", err)
	}

	// 搭建 CONTRACT_LIB 契约 trade.biz.TradePayService 以及自定义运行期服务名 DH_TradePayService
	prod := models.PlatformArchElement{Identifier: "PROD_DEC_ALIAS", NameCn: "解码别名产品", NameEn: "PROD_DEC_ALIAS", Type: models.ArchElemTypeProduct}
	db.Create(&prod)
	pid := prod.ID
	verPool := testutil.EnsureDefaultVersion(t, db, pid)
	sub := models.PlatformArchElement{Identifier: "SUB_DEC_ALIAS", NameCn: "解码别名子系统", NameEn: "SUB_DEC_ALIAS", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	db.Create(&sub)
	grp := models.PlatformArchElement{Identifier: "GRP_DEC_ALIAS", NameCn: "解码别名组", NameEn: "GRP_DEC_ALIAS", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	db.Create(&grp)
	libMod := models.PlatformArchElement{Identifier: "LIB_DEC", NameCn: "接口库", NameEn: "LIB_DEC", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	bizModDH := models.PlatformArchElement{Identifier: "BIZ_DH", NameCn: "DH实现", NameEn: "BIZ_DH", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	bizModKH := models.PlatformArchElement{Identifier: "BIZ_KH", NameCn: "KH实现", NameEn: "BIZ_KH", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	db.Create(&libMod)
	db.Create(&bizModDH)
	db.Create(&bizModKH)
	if profLib, err := models.EnsureArchProfile(db, pid, libMod, 1); err == nil {
		_ = db.Model(profLib).Update("module_kind", models.ModuleKindContractLib).Error
	}
	_, _ = models.EnsureArchProfile(db, pid, bizModDH, 1)
	_, _ = models.EnsureArchProfile(db, pid, bizModKH, 1)

	tradeBaseBytes := buildTestTradeBaseDescriptorBytes(t, true)
	tradeBizBytes := buildTestTradeBizDescriptorBytes(t)
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			return err
		}
		tradeBaseV1, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "trade-base-alias",
			Category:     models.ProtoCategoryBaseLib,
			SourceType:   models.ProtoSourceGitSync,
			RawBytes:     tradeBaseBytes,
			AutoActivate: false,
		})
		if err != nil {
			t.Fatalf("上传 trade-base-alias 失败: %v", err)
		}

		tradeBizV1, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "trade-biz-alias",
			Category:     models.ProtoCategoryBusiness,
			SourceType:   models.ProtoSourceGitSync,
			RawBytes:     tradeBizBytes,
			AutoActivate: false,
		})
		if err != nil {
			t.Fatalf("上传 trade-biz-alias 失败: %v", err)
		}

		if _, _, err := txReg.BatchActivate([]uint64{tradeBaseV1.ID, tradeBizV1.ID}); err != nil {
			t.Fatalf("激活测试描述集失败: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool 失败: %v", err)
	}

	contract := models.ServiceContract{
		ProductID:        pid,
		ServiceName:      "trade.biz.TradePayService",
		DefinerElementID: libMod.ID,
		ProvideMode:      models.ContractProvideModeMultiImpl,
	}
	db.Create(&contract)

	dhIgnores, _ := json.Marshal([]string{"trace_id"})
	db.Create(&models.ModuleService{
		ProductID:           pid,
		ModuleElementID:     models.UintPtr(bizModDH.ID),
		ContractID:          &contract.ID,
		ServiceName:         "DH_TradePayService",
		ImplKey:             "DH",
		IsCustomServiceName: true,
		DiffIgnorePaths:     dhIgnores,
	})
	db.Create(&models.ModuleService{
		ProductID:           pid,
		ModuleElementID:     models.UintPtr(bizModKH.ID),
		ContractID:          &contract.ID,
		ServiceName:         "KH_TradePayService",
		ImplKey:             "KH",
		IsCustomServiceName: true,
		DiffIgnorePaths:     []byte("[]"),
	})

	if err := reg.ReloadProduct(pid); err != nil {
		t.Fatalf("ReloadProduct 失败: %v", err)
	}

	compiled := reg.CurrentForProduct(pid)
	payReqDesc, err := compiled.Files.FindDescriptorByName("trade.biz.TradePayReq")
	if err != nil {
		t.Fatalf("未找到 TradePayReq 描述符: %v", err)
	}
	payMsgDesc := payReqDesc.(protoreflect.MessageDescriptor)
	payMsg := dynamicpb.NewMessage(payMsgDesc)
	moneyFd := payMsgDesc.Fields().ByName("money")
	moneyMsg := dynamicpb.NewMessage(moneyFd.Message())
	moneyMsg.Set(moneyFd.Message().Fields().ByName("amount"), protoreflect.ValueOfInt64(4200))
	payMsg.Set(moneyFd, protoreflect.ValueOfMessage(moneyMsg))
	payPayload, _ := proto.Marshal(payMsg)

	// 1. 使用自定义运行期服务名 DH_TradePayService 解码同一 LIB .pb
	resDH := reg.DecodePayloadToJSONForProduct(pid, "DH_TradePayService", "Pay", crosrpc.MsgTypeReq, payPayload)
	if resDH.DecodeStatus != DecodeStatusDecodedJSON {
		t.Fatalf("期望 DH_TradePayService 解码成功 DECODED_JSON, got %s", resDH.DecodeStatus)
	}
	var jsonMap map[string]any
	_ = json.Unmarshal(resDH.JSONBytes, &jsonMap)
	if jsonMap["money"] == nil {
		t.Fatalf("DH_TradePayService 解码结果缺少 money 字段: %s", string(resDH.JSONBytes))
	}

	// 2. 验证每个实现拥有隔离的 DiffIgnorePaths
	opDH := reg.LookupOperationForProduct(pid, "DH_TradePayService", "Pay")
	opKH := reg.LookupOperationForProduct(pid, "KH_TradePayService", "Pay")
	if opDH == nil || opKH == nil {
		t.Fatalf("LookupOperationForProduct 别名查询失败")
	}
	if opDH.ServiceName != "DH_TradePayService" || len(opDH.ServiceIgnorePaths) != 1 || opDH.ServiceIgnorePaths[0] != "trace_id" {
		t.Fatalf("DH ServiceIgnorePaths 绑定不准确: %+v", opDH)
	}
	if opKH.ServiceName != "KH_TradePayService" || len(opKH.ServiceIgnorePaths) != 0 {
		t.Fatalf("KH 不应串用 DH 的 ServiceIgnorePaths: %+v", opKH)
	}
}

func TestArchivedSource_ActivateRejected_DeactivateAllowed(t *testing.T) {
	db := setupIsolatedDecoderDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, db, "DEC_ARCH")
	pid := tree.Product.ID

	pbBytes := buildTestOrderDescriptorBytes(t, "dophi.order.v1", "ArchiveSvc", "Run", false)
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			t.Fatalf("NewRegistry 失败: %v", err)
		}

		// Active legacy UPLOAD_PB can be deactivated
		archActive, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "legacy-upload-active",
			FileName:     "legacy.pb",
			SourceType:   models.ProtoSourceUploadPB,
			RawBytes:     pbBytes,
			AutoActivate: true,
		})
		if err != nil {
			t.Fatalf("写入历史生效 UPLOAD_PB 失败: %v", err)
		}

		// Inactive UPLOAD_PB & ONLINE_COMPILE cannot be activated / batch-activated
		archUpload, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "legacy-upload-draft",
			FileName:     "legacy_draft.pb",
			SourceType:   models.ProtoSourceUploadPB,
			RawBytes:     pbBytes,
			AutoActivate: false,
		})
		if err != nil {
			t.Fatalf("写入未激活 UPLOAD_PB 失败: %v", err)
		}
		archCompile, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "legacy-online-compile",
			FileName:     "compile.pb",
			SourceType:   models.ProtoSourceOnlineCompile,
			RawBytes:     pbBytes,
			AutoActivate: false,
		})
		if err != nil {
			t.Fatalf("写入未激活 ONLINE_COMPILE 失败: %v", err)
		}

		if _, _, _, err := txReg.ActivateSchemaVersion(archUpload.ID); !errors.Is(err, ErrSchemaSourceArchived) {
			t.Fatalf("ActivateSchemaVersion(UPLOAD_PB) 期望返回 ErrSchemaSourceArchived, got %v", err)
		}
		if _, _, _, err := txReg.ActivateSchemaVersion(archCompile.ID); !errors.Is(err, ErrSchemaSourceArchived) {
			t.Fatalf("ActivateSchemaVersion(ONLINE_COMPILE) 期望返回 ErrSchemaSourceArchived, got %v", err)
		}
		if _, _, err := txReg.BatchActivate([]uint64{archUpload.ID}); !errors.Is(err, ErrSchemaSourceArchived) {
			t.Fatalf("BatchActivate(UPLOAD_PB) 期望返回 ErrSchemaSourceArchived, got %v", err)
		}

		if _, _, err := txReg.DeactivateSchemaVersion(archActive.ID); err != nil {
			t.Fatalf("DeactivateSchemaVersion(active UPLOAD_PB) 应允许停用清理, got %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool 失败: %v", err)
	}
}

func TestClosureIsolation_PureRegistryHelpers(t *testing.T) {
	// 构造两个无包枚举冲突但互不依赖的文件描述符
	out, err := CompileProtoBundle(context.Background(), nil, CompileProtoBundleInput{
		Name:     "helper-test",
		Category: models.ProtoCategoryBusiness,
		Files: map[string]string{
			"a/A.proto": `syntax = "proto2";
enum ModeA { AUTO = 0; }
message ReqA { optional ModeA m = 1; }
`,
			"b/B.proto": `syntax = "proto2";
enum ModeB { AUTO = 0; }
message ReqB { optional ModeB m = 1; }
`,
		},
	})
	if err != nil {
		t.Fatalf("CompileProtoBundle 失败: %v", err)
	}
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(out.DescriptorBytes, &fds); err != nil {
		t.Fatal(err)
	}
	filesMap := make(map[string]*descriptorpb.FileDescriptorProto, len(fds.File))
	for _, f := range fds.File {
		filesMap[f.GetName()] = f
	}

	whole, perFile, miss, cErr := buildClosureRegistryForFiles([]string{"a/A.proto", "b/B.proto"}, filesMap)
	if cErr != nil || len(miss) != 0 {
		t.Fatalf("buildClosureRegistryForFiles 失败: err=%v miss=%v", cErr, miss)
	}
	if whole != nil || len(perFile) != 2 {
		t.Fatalf("存在跨文件无包枚举冲突时应降级为 perFile=2, got whole=%v perFile=%d", whole, len(perFile))
	}
	if d, err := perFile["a/A.proto"].FindDescriptorByName("ReqA"); err != nil || d == nil {
		t.Fatalf("perFile[a/A.proto] 应能解析 ReqA, err=%v", err)
	}
	if d, err := perFile["b/B.proto"].FindDescriptorByName("ReqB"); err != nil || d == nil {
		t.Fatalf("perFile[b/B.proto] 应能解析 ReqB, err=%v", err)
	}
}

func TestClosureIsolation_MultiSchemaNoPackageEnums_FullLifecycle(t *testing.T) {
	db := setupIsolatedDecoderDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, db, "DEC_NOPKG")
	pid := tree.Product.ID
	reg, err := NewRegistry(db)
	if err != nil {
		t.Fatalf("NewRegistry 失败: %v", err)
	}

	var scA, scB *models.ProtoSchema
	var dbOpA, dbOpB models.ProtoOperation
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			return err
		}

		// Schema A: 无 package 枚举 AUTO=0 + 服务 SvcA
		scA, _, _, err = txReg.CompileAndSaveSchema(context.Background(), CompileProtoBundleInput{
			ProductID: pid,
			Name:      "schema-no-pkg-a",
			Category:  models.ProtoCategoryBusiness,
			Files: map[string]string{
				"a/ModeA.proto": `syntax = "proto2";
enum ModeA { AUTO = 0; MANUAL = 1; }
message ReqA { optional ModeA mode = 1; }
service SvcA { rpc DoA(ReqA) returns (ReqA); }
`,
			},
			SourceType: models.ProtoSourceGitPipeline,
			OperatorID: 1,
		})
		if err != nil {
			t.Fatalf("CompileAndSaveSchema A 失败: %v", err)
		}

		// Schema B: 无 package 枚举同样包含 AUTO=0 + 服务 SvcB
		scB, _, _, err = txReg.CompileAndSaveSchema(context.Background(), CompileProtoBundleInput{
			ProductID: pid,
			Name:      "schema-no-pkg-b",
			Category:  models.ProtoCategoryBusiness,
			Files: map[string]string{
				"b/ModeB.proto": `syntax = "proto2";
enum ModeB { AUTO = 0; MANUAL = 1; }
message ReqB { optional ModeB mode = 1; }
service SvcB { rpc DoB(ReqB) returns (ReqB); }
`,
			},
			SourceType: models.ProtoSourceGitPipeline,
			OperatorID: 1,
		})
		if err != nil {
			t.Fatalf("CompileAndSaveSchema B 失败: %v", err)
		}

		if _, _, err := txReg.BatchActivate([]uint64{scA.ID, scB.ID}, BatchActivateOptions{}); err != nil {
			t.Fatalf("BatchActivate 两个无包共享枚举 Schema 应成功, got %v", err)
		}
		_ = tx.Where("schema_id = ?", scA.ID).First(&dbOpA).Error
		_ = tx.Where("schema_id = ?", scB.ID).First(&dbOpB).Error

		// 重复 Service:Operation 仍必须被严格拦截
		dupB, _, _, err := txReg.CompileAndSaveSchema(context.Background(), CompileProtoBundleInput{
			ProductID: pid,
			Name:      "schema-dup-op",
			Category:  models.ProtoCategoryBusiness,
			Files: map[string]string{
				"dup/DupA.proto": `syntax = "proto2";
message ReqDup { optional int32 id = 1; }
service SvcA { rpc DoA(ReqDup) returns (ReqDup); }
`,
			},
			SourceType: models.ProtoSourceGitPipeline,
			OperatorID: 1,
		})
		if err != nil {
			t.Fatalf("CompileAndSaveSchema dup 失败: %v", err)
		}
		if _, _, err := txReg.BatchActivate([]uint64{dupB.ID}, BatchActivateOptions{}); err == nil {
			t.Fatalf("重复 Service:Operation 必须返回冲突错误")
		}

		// 缺失外部 import 的 Schema 在激活校验时仍必须被拦截
		brokenPB := buildTestOrderDescriptorBytes(t, "broken.v1", "BrokenSvc", "Run", false)
		var brokenFDS descriptorpb.FileDescriptorSet
		_ = proto.Unmarshal(brokenPB, &brokenFDS)
		brokenFDS.File[0].Name = proto.String("broken.proto")
		brokenFDS.File[0].Dependency = []string{"nonexistent/MissingDep.proto"}
		brokenBytes, _ := proto.Marshal(&brokenFDS)
		brokenSchema := models.ProtoSchema{
			ProductID:       pid,
			Name:            "broken-ext-schema",
			Version:         1,
			Category:        models.ProtoCategoryBusiness,
			SourceType:      models.ProtoSourceGitPipeline,
			FileName:        "broken.pb",
			FileSHA256:      "sha_broken_ext_test",
			FileSize:        len(brokenBytes),
			DescriptorBytes: brokenBytes,
			ProtoFiles:      datatypes.JSON(`["broken.proto"]`),
			ExternalImports: datatypes.JSON(`["nonexistent/MissingDep.proto"]`),
		}
		if err := tx.Create(&brokenSchema).Error; err != nil {
			t.Fatalf("写入 brokenSchema 失败: %v", err)
		}
		if err := txReg.CompileTrialPool([]models.ProtoSchema{brokenSchema}, map[uint64][]models.ProtoOperation{}); err == nil {
			t.Fatalf("缺失外部 import 时 CompileTrialPool 必须返回错误")
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool 失败: %v", err)
	}

	if err := reg.ReloadProduct(pid); err != nil {
		t.Fatalf("ReloadProduct 失败: %v", err)
	}

	opA := reg.LookupOperationForProduct(pid, "SvcA", "DoA")
	opB := reg.LookupOperationForProduct(pid, "SvcB", "DoB")
	if opA == nil || opA.ReqDesc == nil || opB == nil || opB.ReqDesc == nil {
		t.Fatalf("分闭包 Reload 后操作描述符应完整就绪: opA=%+v opB=%+v", opA, opB)
	}

	msgA := dynamicpb.NewMessage(opA.ReqDesc)
	msgA.Set(opA.ReqDesc.Fields().ByName("mode"), protoreflect.ValueOfEnum(1))
	payloadA, _ := proto.Marshal(msgA)
	decA := reg.DecodePayloadToJSONForProduct(pid, "SvcA", "DoA", crosrpc.MsgTypeReq, payloadA)
	if decA.DecodeStatus != DecodeStatusDecodedJSON || !strings.Contains(string(decA.JSONBytes), "MANUAL") {
		t.Fatalf("SvcA 解码失败: %+v", decA)
	}

	msgB := dynamicpb.NewMessage(opB.ReqDesc)
	msgB.Set(opB.ReqDesc.Fields().ByName("mode"), protoreflect.ValueOfEnum(0))
	payloadB, _ := proto.Marshal(msgB)
	decB := reg.DecodePayloadToJSONForProduct(pid, "SvcB", "DoB", crosrpc.MsgTypeReq, payloadB)
	if decB.DecodeStatus != DecodeStatusDecodedJSON || !strings.Contains(string(decB.JSONBytes), "AUTO") {
		t.Fatalf("SvcB 解码失败: %+v", decB)
	}

	treeA, err := reg.GetOperationSchemaTree(dbOpA.ID)
	if err != nil || treeA == nil || treeA.ReqMessage == nil {
		t.Fatalf("GetOperationSchemaTree A 失败: err=%v tree=%+v", err, treeA)
	}
	treeB, err := reg.GetOperationSchemaTree(dbOpB.ID)
	if err != nil || treeB == nil || treeB.ReqMessage == nil {
		t.Fatalf("GetOperationSchemaTree B 失败: err=%v tree=%+v", err, treeB)
	}
}

func TestDecoderRegistry_ProductIsolation(t *testing.T) {
	db := testutil.SetupContractDB(t)
	treeA, verA := testutil.SeedDefaultPool(t, db, "ISO_A")
	treeB, verB := testutil.SeedDefaultPool(t, db, "ISO_B")

	reg, err := NewRegistry(db)
	if err != nil {
		t.Fatalf("NewRegistry 失败: %v", err)
	}

	// 产品 A 与 产品 B 激活完全同名 service (order.v1.OrderService:GetOrder)，但请求字段 schema 异构
	pbA := buildTestOrderDescriptorBytes(t, "order.v1", "OrderService", "GetOrder", false)
	if err := models.WithPool(db, treeA.Product.ID, verA.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			return err
		}
		_, _, _, err = txReg.UploadSchema(UploadSchemaInput{
			ProductID:    treeA.Product.ID,
			Name:         "order-svc",
			Category:     models.ProtoCategoryBusiness,
			SourceType:   models.ProtoSourceGitPipeline,
			FileName:     "order-a.pb",
			RawBytes:     pbA,
			AutoActivate: true,
		})
		return err
	}); err != nil {
		t.Fatalf("产品 A 上传并激活失败: %v", err)
	}

	pbB := buildTestOrderDescriptorBytes(t, "order.v1", "OrderService", "GetOrder", true)
	if err := models.WithPool(db, treeB.Product.ID, verB.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			return err
		}
		_, _, _, err = txReg.UploadSchema(UploadSchemaInput{
			ProductID:    treeB.Product.ID,
			Name:         "order-svc",
			Category:     models.ProtoCategoryBusiness,
			SourceType:   models.ProtoSourceGitPipeline,
			FileName:     "order-b.pb",
			RawBytes:     pbB,
			AutoActivate: true,
		})
		return err
	}); err != nil {
		t.Fatalf("产品 B 上传并激活同名服务失败: %v", err)
	}
	if err := reg.ReloadProduct(treeA.Product.ID); err != nil {
		t.Fatalf("ReloadProduct A 失败: %v", err)
	}
	if err := reg.ReloadProduct(treeB.Product.ID); err != nil {
		t.Fatalf("ReloadProduct B 失败: %v", err)
	}

	opA := reg.LookupOperationForProduct(treeA.Product.ID, "order.v1.OrderService", "GetOrder")
	opB := reg.LookupOperationForProduct(treeB.Product.ID, "order.v1.OrderService", "GetOrder")
	if opA == nil || opB == nil {
		t.Fatalf("双产品同名服务均应能在本产品池命中: opA=%v opB=%v", opA, opB)
	}
	if opA.ReqDesc.Fields().ByName("coupon_code") != nil {
		t.Fatalf("产品 A 不应包含产品 B 的 coupon_code 字段")
	}
	if opB.ReqDesc.Fields().ByName("coupon_code") == nil {
		t.Fatalf("产品 B 必须包含 coupon_code 字段")
	}

	msgB := dynamicpb.NewMessage(opB.ReqDesc)
	msgB.Set(opB.ReqDesc.Fields().ByName("order_id"), protoreflect.ValueOfUint64(42))
	msgB.Set(opB.ReqDesc.Fields().ByName("buyer_name"), protoreflect.ValueOfString("alice"))
	msgB.Set(opB.ReqDesc.Fields().ByName("coupon_code"), protoreflect.ValueOfString("VIP888"))
	payloadB, _ := proto.Marshal(msgB)

	decB := reg.DecodePayloadToJSONForProduct(treeB.Product.ID, "order.v1.OrderService", "GetOrder", crosrpc.MsgTypeReq, payloadB)
	if decB.DecodeStatus != DecodeStatusDecodedJSON || !strings.Contains(string(decB.JSONBytes), "VIP888") {
		t.Fatalf("产品 B 解码失败或字段缺失: status=%s json=%s", decB.DecodeStatus, string(decB.JSONBytes))
	}
	// 产品 0（无产品池）与未激活服务不应命中产品 B 专属 Schema
	if op0 := reg.LookupOperationForProduct(0, "order.v1.OrderService", "GetOrder"); op0 != nil {
		t.Fatalf("产品 0 池不应泄露产品 A/B 的 Schema: %+v", op0)
	}
}

func TestRegistry_PerProductAdvisoryLocksAndPrecompile(t *testing.T) {
	db := setupIsolatedDecoderDB(t)
	treeA, verA := testutil.SeedDefaultPool(t, db, "LOCK_A")
	treeB, verB := testutil.SeedDefaultPool(t, db, "LOCK_B")

	pbA := buildTestOrderDescriptorBytes(t, "lock.a.v1", "OrderServiceA", "GetOrderA", false)
	pbB := buildTestOrderDescriptorBytes(t, "lock.b.v1", "OrderServiceB", "GetOrderB", true)

	// 1. AutoActivate 上传（走锁外预编译 + 锁内批量插入 + 快路径）
	var scA *models.ProtoSchema
	if err := models.WithPool(db, treeA.Product.ID, verA.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			return err
		}
		var ops []models.ProtoOperation
		scA, ops, _, err = txReg.UploadSchema(UploadSchemaInput{
			ProductID:    treeA.Product.ID,
			Name:         "lock-svc-a",
			Category:     models.ProtoCategoryBusiness,
			SourceType:   models.ProtoSourceGitPipeline,
			FileName:     "lock-a.pb",
			RawBytes:     pbA,
			AutoActivate: true,
		})
		if err != nil {
			return err
		}
		if !scA.IsActive || len(ops) != 1 || !ops[0].IsActive {
			return errors.New("AutoActivate 后 Schema 与 Operation 均应处于生效态")
		}
		return nil
	}); err != nil {
		t.Fatalf("产品 A UploadSchema 失败: %v", err)
	}

	// 2. 草稿上传 + BatchActivate + DeactivateSchemaVersion + DeleteSchemaVersion（per-product 锁）
	var draftB, activeB *models.ProtoSchema
	if err := models.WithPool(db, treeB.Product.ID, verB.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			return err
		}
		draftB, _, _, err = txReg.UploadSchema(UploadSchemaInput{
			ProductID:    treeB.Product.ID,
			Name:         "lock-svc-b",
			Category:     models.ProtoCategoryBusiness,
			SourceType:   models.ProtoSourceGitPipeline,
			FileName:     "lock-b.pb",
			RawBytes:     pbB,
			AutoActivate: false,
		})
		if err != nil {
			return err
		}
		activated, totalOps, err := txReg.BatchActivate([]uint64{draftB.ID})
		if err != nil {
			return err
		}
		if len(activated) != 1 || totalOps != 1 || !activated[0].IsActive {
			return errors.New("BatchActivate 结果不符合预期")
		}
		activeB = &activated[0]

		deactivated, deactCount, err := txReg.DeactivateSchemaVersion(activeB.ID)
		if err != nil {
			return err
		}
		if deactivated.IsActive || deactCount != 1 {
			return errors.New("DeactivateSchemaVersion 结果不符合预期")
		}

		deleted, err := txReg.DeleteSchemaVersion(activeB.ID)
		if err != nil {
			return err
		}
		if deleted.ID != activeB.ID {
			return errors.New("DeleteSchemaVersion 返回 ID 不匹配")
		}
		return nil
	}); err != nil {
		t.Fatalf("产品 B 生命周期操作失败: %v", err)
	}

	// 确认产品 A 仍保持激活态且未受产品 B 操作影响
	var checkA models.ProtoSchema
	if err := db.First(&checkA, scA.ID).Error; err != nil || !checkA.IsActive {
		t.Fatalf("产品 A 描述集应保持激活: err=%v active=%v", err, checkA.IsActive)
	}
}
