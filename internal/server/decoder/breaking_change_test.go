package decoder

import (
	"context"
	"testing"

	"code-contract/internal/testutil"
	"code-contract/models"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/gorm"
)

// Helper to construct a FileDescriptorProto
func makeFile(name, pkg string, messages []*descriptorpb.DescriptorProto, enums []*descriptorpb.EnumDescriptorProto, services []*descriptorpb.ServiceDescriptorProto) *descriptorpb.FileDescriptorProto {
	return &descriptorpb.FileDescriptorProto{
		Syntax:      proto.String("proto3"),
		Name:        proto.String(name),
		Package:     proto.String(pkg),
		MessageType: messages,
		EnumType:    enums,
		Service:     services,
	}
}

// TestDetectBreakingChanges_ServiceMethodRemoved_AndSignatureChanged 验证服务/方法删除与签名篡改阻断 (M16 / ADR-14)
func TestDetectBreakingChanges_ServiceMethodRemoved_AndSignatureChanged(t *testing.T) {
	oldFile := makeFile("trade/v1/order.proto", "trade.v1",
		[]*descriptorpb.DescriptorProto{
			{Name: proto.String("CreateOrderReq")},
			{Name: proto.String("CreateOrderRsp")},
			{Name: proto.String("QueryOrderReq")},
			{Name: proto.String("QueryOrderRsp")},
			{Name: proto.String("NewReq")},
		},
		nil,
		[]*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("OrderService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:            proto.String("CreateOrder"),
						InputType:       proto.String(".trade.v1.CreateOrderReq"),
						OutputType:      proto.String(".trade.v1.CreateOrderRsp"),
						ClientStreaming: proto.Bool(false),
						ServerStreaming: proto.Bool(false),
					},
					{
						Name:            proto.String("QueryOrder"),
						InputType:       proto.String(".trade.v1.QueryOrderReq"),
						OutputType:      proto.String(".trade.v1.QueryOrderRsp"),
						ClientStreaming: proto.Bool(false),
						ServerStreaming: proto.Bool(false),
					},
				},
			},
			{
				Name: proto.String("AuditService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String("AuditLog"),
						InputType:  proto.String(".trade.v1.CreateOrderReq"),
						OutputType: proto.String(".trade.v1.CreateOrderRsp"),
					},
				},
			},
		},
	)

	// 1. 删除服务 AuditService 与 方法 QueryOrder
	newFileRemoved := makeFile("trade/v1/order.proto", "trade.v1",
		[]*descriptorpb.DescriptorProto{
			{Name: proto.String("CreateOrderReq")},
			{Name: proto.String("CreateOrderRsp")},
		},
		nil,
		[]*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("OrderService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:            proto.String("CreateOrder"),
						InputType:       proto.String(".trade.v1.CreateOrderReq"),
						OutputType:      proto.String(".trade.v1.CreateOrderRsp"),
						ClientStreaming: proto.Bool(false),
						ServerStreaming: proto.Bool(false),
					},
				},
			},
		},
	)

	violations := DetectBreakingChanges([]*descriptorpb.FileDescriptorProto{oldFile}, []*descriptorpb.FileDescriptorProto{newFileRemoved})
	if len(violations) != 2 {
		t.Fatalf("期望检出 2 项删除违规，实测检出 %d 项: %+v", len(violations), violations)
	}

	foundMethodRemoved := false
	foundServiceRemoved := false
	for _, v := range violations {
		if v.Rule == RuleServiceOrMethodRemoved && v.Symbol == "trade.v1.OrderService.QueryOrder" {
			foundMethodRemoved = true
		}
		if v.Rule == RuleServiceOrMethodRemoved && v.Symbol == "trade.v1.AuditService" {
			foundServiceRemoved = true
		}
	}
	if !foundMethodRemoved {
		t.Errorf("未检出方法删除违规 trade.v1.OrderService.QueryOrder")
	}
	if !foundServiceRemoved {
		t.Errorf("未检出服务删除违规 trade.v1.AuditService")
	}

	// 2. 变更 RPC 方法入参/出参签名及 streaming 模式
	newFileSignatureChanged := makeFile("trade/v1/order.proto", "trade.v1",
		[]*descriptorpb.DescriptorProto{
			{Name: proto.String("CreateOrderReq")},
			{Name: proto.String("CreateOrderRsp")},
			{Name: proto.String("QueryOrderReq")},
			{Name: proto.String("QueryOrderRsp")},
			{Name: proto.String("NewReq")},
		},
		nil,
		[]*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("OrderService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:            proto.String("CreateOrder"),
						InputType:       proto.String(".trade.v1.NewReq"), // 入参变更为 NewReq
						OutputType:      proto.String(".trade.v1.CreateOrderRsp"),
						ClientStreaming: proto.Bool(true), // 客户端流式变更
						ServerStreaming: proto.Bool(false),
					},
					{
						Name:            proto.String("QueryOrder"),
						InputType:       proto.String(".trade.v1.QueryOrderReq"),
						OutputType:      proto.String(".trade.v1.CreateOrderRsp"), // 出参变更为 CreateOrderRsp
						ClientStreaming: proto.Bool(false),
						ServerStreaming: proto.Bool(true), // 服务端流式变更
					},
				},
			},
			{
				Name: proto.String("AuditService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String("AuditLog"),
						InputType:  proto.String(".trade.v1.CreateOrderReq"),
						OutputType: proto.String(".trade.v1.CreateOrderRsp"),
					},
				},
			},
		},
	)

	sigViolations := DetectBreakingChanges([]*descriptorpb.FileDescriptorProto{oldFile}, []*descriptorpb.FileDescriptorProto{newFileSignatureChanged})
	if len(sigViolations) != 4 {
		t.Fatalf("期望检出 4 项签名与流式变更违规，实测检出 %d 项: %+v", len(sigViolations), sigViolations)
	}
	for _, v := range sigViolations {
		if v.Rule != RuleMethodSignatureChanged {
			t.Errorf("期望违规规则为 METHOD_SIGNATURE_CHANGED，实测为 %s", v.Rule)
		}
		if v.ServiceName != "trade.v1.OrderService" {
			t.Errorf("期望关联 ServiceName 为 trade.v1.OrderService，实测为 %s", v.ServiceName)
		}
	}
}

// TestDetectBreakingChanges_TagMutation_TypeIncompatible_AndMapOneof 验证 Tag 篡改、标量类型不兼容、Map与Oneof变异
func TestDetectBreakingChanges_TagMutation_TypeIncompatible_AndMapOneof(t *testing.T) {
	oldFile := makeFile("trade/v1/order.proto", "trade.v1",
		[]*descriptorpb.DescriptorProto{
			{
				Name: proto.String("AccountReq"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("user_id"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum(),
					},
					{
						Name:   proto.String("username"),
						Number: proto.Int32(2),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
					{
						Name:       proto.String("phone"),
						Number:     proto.Int32(3),
						Label:      descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:       descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
						OneofIndex: proto.Int32(0),
					},
					{
						Name:       proto.String("email"),
						Number:     proto.Int32(4),
						Label:      descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:       descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
						OneofIndex: proto.Int32(0),
					},
					{
						Name:     proto.String("attributes"),
						Number:   proto.Int32(5),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".trade.v1.AccountReq.AttributesEntry"),
					},
				},
				OneofDecl: []*descriptorpb.OneofDescriptorProto{
					{Name: proto.String("contact")},
				},
				NestedType: []*descriptorpb.DescriptorProto{
					{
						Name: proto.String("AttributesEntry"),
						Options: &descriptorpb.MessageOptions{
							MapEntry: proto.Bool(true),
						},
						Field: []*descriptorpb.FieldDescriptorProto{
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
								Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
							},
						},
					},
				},
			},
		},
		nil,
		[]*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("AccountService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String("GetAccount"),
						InputType:  proto.String(".trade.v1.AccountReq"),
						OutputType: proto.String(".trade.v1.AccountReq"),
					},
				},
			},
		},
	)

	// 1. Tag 变异测试：user_id Tag 1 -> 10，username 复用了 Tag 1
	newFileTagMutation := makeFile("trade/v1/order.proto", "trade.v1",
		[]*descriptorpb.DescriptorProto{
			{
				Name: proto.String("AccountReq"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("user_id"),
						Number: proto.Int32(10), // Tag 改变
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum(),
					},
					{
						Name:   proto.String("username"),
						Number: proto.Int32(1), // 复用原 Tag 1
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
					{
						Name:       proto.String("phone"),
						Number:     proto.Int32(3),
						Label:      descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:       descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
						OneofIndex: proto.Int32(0),
					},
					{
						Name:       proto.String("email"),
						Number:     proto.Int32(4),
						Label:      descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:       descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
						OneofIndex: proto.Int32(0),
					},
					{
						Name:     proto.String("attributes"),
						Number:   proto.Int32(5),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".trade.v1.AccountReq.AttributesEntry"),
					},
				},
				OneofDecl: []*descriptorpb.OneofDescriptorProto{
					{Name: proto.String("contact")},
				},
				NestedType: []*descriptorpb.DescriptorProto{
					{
						Name: proto.String("AttributesEntry"),
						Options: &descriptorpb.MessageOptions{
							MapEntry: proto.Bool(true),
						},
						Field: []*descriptorpb.FieldDescriptorProto{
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
								Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
							},
						},
					},
				},
			},
		},
		nil,
		[]*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("AccountService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String("GetAccount"),
						InputType:  proto.String(".trade.v1.AccountReq"),
						OutputType: proto.String(".trade.v1.AccountReq"),
					},
				},
			},
		},
	)

	tagViolations := DetectBreakingChanges([]*descriptorpb.FileDescriptorProto{oldFile}, []*descriptorpb.FileDescriptorProto{newFileTagMutation})
	hasTagMutation := false
	for _, v := range tagViolations {
		if v.Rule == RuleTagMutation {
			hasTagMutation = true
			if v.ServiceName != "trade.v1.AccountService" {
				t.Errorf("Tag 变异应通过血缘推导归属至 trade.v1.AccountService，实测为 %s", v.ServiceName)
			}
		}
	}
	if !hasTagMutation {
		t.Fatalf("未能检出 TAG_MUTATION 违规: %+v", tagViolations)
	}

	// 2. 类型变异测试：
	// - username: string -> int32 (标量类型变更)
	// - phone: 从 oneof 中移出 (oneof 拆并)
	// - email: 单值变更为 repeated (基数标签变更)
	// - attributes map: value 类型从 string 变更为 int64 (map value 类型变更)
	newFileTypeIncompatible := makeFile("trade/v1/order.proto", "trade.v1",
		[]*descriptorpb.DescriptorProto{
			{
				Name: proto.String("AccountReq"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("user_id"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum(),
					},
					{
						Name:   proto.String("username"),
						Number: proto.Int32(2),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(), // string -> int32
					},
					{
						Name:   proto.String("phone"),
						Number: proto.Int32(3),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
						// 移出 oneof
					},
					{
						Name:   proto.String("email"),
						Number: proto.Int32(4),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), // optional -> repeated
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
					{
						Name:     proto.String("attributes"),
						Number:   proto.Int32(5),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".trade.v1.AccountReq.AttributesEntry"),
					},
				},
				NestedType: []*descriptorpb.DescriptorProto{
					{
						Name: proto.String("AttributesEntry"),
						Options: &descriptorpb.MessageOptions{
							MapEntry: proto.Bool(true),
						},
						Field: []*descriptorpb.FieldDescriptorProto{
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
								Type:   descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum(), // string -> int64
							},
						},
					},
				},
			},
		},
		nil,
		nil,
	)

	typeViolations := DetectBreakingChanges([]*descriptorpb.FileDescriptorProto{oldFile}, []*descriptorpb.FileDescriptorProto{newFileTypeIncompatible})
	incompatibleCount := 0
	for _, v := range typeViolations {
		if v.Rule == RuleTypeIncompatible {
			incompatibleCount++
		}
	}
	if incompatibleCount < 4 {
		t.Fatalf("期望检出至少 4 项 TYPE_INCOMPATIBLE 违规，实测检出 %d 项: %+v", incompatibleCount, typeViolations)
	}
}

// TestDetectBreakingChanges_RemovedField_RequiresNumericReservedRange 验证删除字段必须在 DescriptorProto.ReservedRange 数字区间内声明 (M16)
func TestDetectBreakingChanges_RemovedField_RequiresNumericReservedRange(t *testing.T) {
	oldFile := makeFile("trade/v1/order.proto", "trade.v1",
		[]*descriptorpb.DescriptorProto{
			{
				Name: proto.String("OrderHeader"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("trace_id"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
					{
						Name:   proto.String("span_id"),
						Number: proto.Int32(2),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
					{
						Name:   proto.String("client_ip"),
						Number: proto.Int32(3),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
				},
			},
		},
		[]*descriptorpb.EnumDescriptorProto{
			{
				Name: proto.String("OrderStatus"),
				Value: []*descriptorpb.EnumValueDescriptorProto{
					{Name: proto.String("ORDER_STATUS_UNSPECIFIED"), Number: proto.Int32(0)},
					{Name: proto.String("ORDER_STATUS_CREATED"), Number: proto.Int32(1)},
					{Name: proto.String("ORDER_STATUS_PAID"), Number: proto.Int32(2)},
				},
			},
		},
		nil,
	)

	// 1. 删除 span_id 且未保留数字 Tag -> 阻断
	newWithoutReserve := makeFile("trade/v1/order.proto", "trade.v1",
		[]*descriptorpb.DescriptorProto{
			{
				Name: proto.String("OrderHeader"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("trace_id"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
					{
						Name:   proto.String("client_ip"),
						Number: proto.Int32(3),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
				},
				// 仅保留了字段名字符串，未保留数字 Tag
				ReservedName: []string{"span_id"},
			},
		},
		[]*descriptorpb.EnumDescriptorProto{
			{
				Name: proto.String("OrderStatus"),
				Value: []*descriptorpb.EnumValueDescriptorProto{
					{Name: proto.String("ORDER_STATUS_UNSPECIFIED"), Number: proto.Int32(0)},
					{Name: proto.String("ORDER_STATUS_CREATED"), Number: proto.Int32(1)},
					{Name: proto.String("ORDER_STATUS_PAID"), Number: proto.Int32(2)},
				},
			},
		},
		nil,
	)

	v1 := DetectBreakingChanges([]*descriptorpb.FileDescriptorProto{oldFile}, []*descriptorpb.FileDescriptorProto{newWithoutReserve})
	foundRemovedWithoutReserve := false
	for _, v := range v1 {
		if v.Rule == RuleRemovedWithoutReserve && v.Symbol == "trade.v1.OrderHeader.span_id" {
			foundRemovedWithoutReserve = true
		}
	}
	if !foundRemovedWithoutReserve {
		t.Fatalf("仅保留 reserved string 必须被严格阻断为 REMOVED_WITHOUT_RESERVE: %+v", v1)
	}

	// 2. 删除 span_id 且声明了数字区间 [2, 3) (即 Tag 2) -> 允许通过
	newWithNumericReserve := makeFile("trade/v1/order.proto", "trade.v1",
		[]*descriptorpb.DescriptorProto{
			{
				Name: proto.String("OrderHeader"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("trace_id"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
					{
						Name:   proto.String("client_ip"),
						Number: proto.Int32(3),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
					// 新增一个合法的 optional 字段
					{
						Name:   proto.String("device_id"),
						Number: proto.Int32(4),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
				},
				ReservedRange: []*descriptorpb.DescriptorProto_ReservedRange{
					{Start: proto.Int32(2), End: proto.Int32(3)}, // [2, 3) 覆盖 Tag 2
				},
			},
		},
		[]*descriptorpb.EnumDescriptorProto{
			{
				Name: proto.String("OrderStatus"),
				Value: []*descriptorpb.EnumValueDescriptorProto{
					{Name: proto.String("ORDER_STATUS_UNSPECIFIED"), Number: proto.Int32(0)},
					{Name: proto.String("ORDER_STATUS_CREATED"), Number: proto.Int32(1)},
					{Name: proto.String("ORDER_STATUS_PAID"), Number: proto.Int32(2)},
				},
			},
		},
		nil,
	)

	v2 := DetectBreakingChanges([]*descriptorpb.FileDescriptorProto{oldFile}, []*descriptorpb.FileDescriptorProto{newWithNumericReserve})
	if len(v2) != 0 {
		t.Fatalf("合法使用数字 reserved 废弃字段且新增字段应 PASS，但检出了违规: %+v", v2)
	}

	// 3. 枚举违规测试：
	// a. ORDER_STATUS_PAID 数值从 2 变更为 10 -> ENUM_BREAKING_CHANGE
	// b. 删除 ORDER_STATUS_CREATED (1) 且未声明 EnumReservedRange [1, 1] -> ENUM_BREAKING_CHANGE
	newEnumBreaking := makeFile("trade/v1/order.proto", "trade.v1",
		[]*descriptorpb.DescriptorProto{
			{
				Name: proto.String("OrderHeader"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("trace_id"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
					{
						Name:   proto.String("span_id"),
						Number: proto.Int32(2),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
					{
						Name:   proto.String("client_ip"),
						Number: proto.Int32(3),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
				},
			},
		},
		[]*descriptorpb.EnumDescriptorProto{
			{
				Name: proto.String("OrderStatus"),
				Value: []*descriptorpb.EnumValueDescriptorProto{
					{Name: proto.String("ORDER_STATUS_UNSPECIFIED"), Number: proto.Int32(0)},
					// ORDER_STATUS_CREATED (1) 被直接删除，无 reserved
					{Name: proto.String("ORDER_STATUS_PAID"), Number: proto.Int32(10)}, // 2 变更为 10
				},
			},
		},
		nil,
	)

	v3 := DetectBreakingChanges([]*descriptorpb.FileDescriptorProto{oldFile}, []*descriptorpb.FileDescriptorProto{newEnumBreaking})
	if len(v3) != 2 {
		t.Fatalf("期望检出 2 项枚举破坏性变更违规，实测检出 %d 项: %+v", len(v3), v3)
	}
	for _, v := range v3 {
		if v.Rule != RuleEnumBreakingChange {
			t.Errorf("期望违规规则为 ENUM_BREAKING_CHANGE，实测为 %s", v.Rule)
		}
	}

	// 4. 枚举项删除且在 EnumReservedRange [1, 1] 声明保留 -> 允许通过
	newEnumReserved := makeFile("trade/v1/order.proto", "trade.v1",
		[]*descriptorpb.DescriptorProto{
			{
				Name: proto.String("OrderHeader"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("trace_id"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
					{
						Name:   proto.String("span_id"),
						Number: proto.Int32(2),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
					{
						Name:   proto.String("client_ip"),
						Number: proto.Int32(3),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
				},
			},
		},
		[]*descriptorpb.EnumDescriptorProto{
			{
				Name: proto.String("OrderStatus"),
				Value: []*descriptorpb.EnumValueDescriptorProto{
					{Name: proto.String("ORDER_STATUS_UNSPECIFIED"), Number: proto.Int32(0)},
					{Name: proto.String("ORDER_STATUS_PAID"), Number: proto.Int32(2)},
				},
				ReservedRange: []*descriptorpb.EnumDescriptorProto_EnumReservedRange{
					{Start: proto.Int32(1), End: proto.Int32(1)}, // [1, 1] 闭区间保留原数值 1
				},
			},
		},
		nil,
	)

	v4 := DetectBreakingChanges([]*descriptorpb.FileDescriptorProto{oldFile}, []*descriptorpb.FileDescriptorProto{newEnumReserved})
	if len(v4) != 0 {
		t.Fatalf("合法保留枚举数值 reserved 后应 PASS，但检出了违规: %+v", v4)
	}
}

func TestFindAffectedDependents_MultiImplContract(t *testing.T) {
	db := setupIsolatedDecoderDB(t)

	// 1. 架构元素搭建
	prod := models.PlatformArchElement{Identifier: "PROD_BREAKING", NameCn: "破坏性影响面产品", NameEn: "PROD_BREAKING", Type: models.ArchElemTypeProduct}
	db.Create(&prod)
	sub := models.PlatformArchElement{Identifier: "SUB_BREAKING", NameCn: "破坏性影响面子系统", NameEn: "SUB_BREAKING", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	db.Create(&sub)
	grp := models.PlatformArchElement{Identifier: "GRP_BREAKING", NameCn: "功能组", NameEn: "GRP_BREAKING", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	db.Create(&grp)

	// FM A: CONTRACT_LIB 定义库
	modA := models.PlatformArchElement{Identifier: "MOD_LIB_A", NameCn: "契约定义库A", NameEn: "MOD_LIB_A", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	// FM B & C: 实现模块
	modB := models.PlatformArchElement{Identifier: "MOD_IMPL_B", NameCn: "实现模块B", NameEn: "MOD_IMPL_B", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	modC := models.PlatformArchElement{Identifier: "MOD_IMPL_C", NameCn: "实现模块C", NameEn: "MOD_IMPL_C", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	// FM X: DISPATCH 消费模块
	modX := models.PlatformArchElement{Identifier: "MOD_CONS_X", NameCn: "分发调用方X", NameEn: "MOD_CONS_X", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	// FM Y: 具体实现 B 消费模块
	modY := models.PlatformArchElement{Identifier: "MOD_CONS_Y", NameCn: "直调调用方Y", NameEn: "MOD_CONS_Y", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	// FM Z: 无关模块
	modZ := models.PlatformArchElement{Identifier: "MOD_UNREL_Z", NameCn: "无关模块Z", NameEn: "MOD_UNREL_Z", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}

	db.Create(&modA)
	db.Create(&modB)
	db.Create(&modC)
	db.Create(&modX)
	db.Create(&modY)
	db.Create(&modZ)
	if profA, err := models.EnsureArchProfile(db, 0, modA, 1); err == nil {
		_ = db.Model(profA).Update("module_kind", models.ModuleKindContractLib).Error
	}
	for _, m := range []models.PlatformArchElement{modB, modC, modX, modY, modZ} {
		_, _ = models.EnsureArchProfile(db, 0, m, 1)
	}

	// 2. 契约登记
	contract := models.ServiceContract{
		ProductID:        0,
		ServiceName:      "cros.pay.PaymentGateway",
		DefinerElementID: modA.ID,
		ProvideMode:      models.ContractProvideModeMultiImpl,
		CreatedBy:        1,
	}
	db.Create(&contract)

	// 实现服务
	msB := models.ModuleService{
		ProductID:       0,
		ModuleElementID: models.UintPtr(modB.ID),
		ContractID:      &contract.ID,
		ServiceName:     "cros.pay.PaymentGateway",
		ImplKey:         "alipay",
		CreatedBy:       1,
	}
	msC := models.ModuleService{
		ProductID:       0,
		ModuleElementID: models.UintPtr(modC.ID),
		ContractID:      &contract.ID,
		ServiceName:     "cros.pay.PaymentGateway",
		ImplKey:         "wechat",
		CreatedBy:       1,
	}
	db.Create(&msB)
	db.Create(&msC)

	// 依赖定义
	// X -> contract (DISPATCH)
	depX := models.ModuleDependency{
		ProductID:         0,
		ConsumerElementID: modX.ID,
		ContractID:        &contract.ID,
		CreatedBy:         1,
	}
	// Y -> msB (具体实现)
	depY := models.ModuleDependency{
		ProductID:         0,
		ConsumerElementID: modY.ID,
		ServiceID:         &msB.ID,
		CreatedBy:         1,
	}
	db.Create(&depX)
	db.Create(&depY)

	// 3. 执行影响面反查
	violations := []BreakingRuleViolation{
		{
			Rule:        RuleServiceOrMethodRemoved,
			ServiceName: "cros.pay.PaymentGateway",
		},
	}
	affected := FindAffectedDependentsForProduct(db, 0, violations)

	// 4. 验证: 必须包含 A (定义库), B (实现), C (实现), X (DISPATCH依赖), Y (具体实现依赖)
	// 且绝不能包含 Z (无关模块)
	affectedMap := make(map[uint64]string)
	for _, a := range affected {
		affectedMap[a.ModuleID] = a.ModuleCode
	}

	if _, ok := affectedMap[uint64(modA.ID)]; !ok {
		t.Errorf("受影响模块应包含定义库 FM A (%s)", modA.Identifier)
	}
	if _, ok := affectedMap[uint64(modB.ID)]; !ok {
		t.Errorf("受影响模块应包含实现模块 FM B (%s)", modB.Identifier)
	}
	if _, ok := affectedMap[uint64(modC.ID)]; !ok {
		t.Errorf("受影响模块应包含实现模块 FM C (%s)", modC.Identifier)
	}
	if _, ok := affectedMap[uint64(modX.ID)]; !ok {
		t.Errorf("受影响模块应包含 DISPATCH 消费方 FM X (%s)", modX.Identifier)
	}
	if _, ok := affectedMap[uint64(modY.ID)]; !ok {
		t.Errorf("受影响模块应包含具体实现消费方 FM Y (%s)", modY.Identifier)
	}
	if _, ok := affectedMap[uint64(modZ.ID)]; ok {
		t.Errorf("受影响模块不应包含无关模块 FM Z (%s)", modZ.Identifier)
	}
	if len(affected) != 5 {
		t.Fatalf("预期恰好 5 个受影响模块，实际得到 %d: %+v", len(affected), affected)
	}
}

func TestFindAffectedDependents_MatchesProtoServiceName_G08(t *testing.T) {
	db := setupIsolatedDecoderDB(t)

	prod := models.PlatformArchElement{Identifier: "PROD_BRK_G08", NameCn: "G08产品", NameEn: "PROD_BRK_G08", Type: models.ArchElemTypeProduct}
	_ = db.Create(&prod).Error
	pid := prod.ID
	verPool := testutil.EnsureDefaultVersion(t, db, pid)
	sub := models.PlatformArchElement{Identifier: "SUB_BRK_G08", NameCn: "G08子系统", NameEn: "SUB_BRK_G08", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	_ = db.Create(&sub).Error
	grp := models.PlatformArchElement{Identifier: "GRP_BRK_G08", NameCn: "功能组", NameEn: "GRP_BRK_G08", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	_ = db.Create(&grp).Error

	modAccount := models.PlatformArchElement{Identifier: "MOD_ACC_G08", NameCn: "账户模块", NameEn: "MOD_ACC_G08", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	modOrder := models.PlatformArchElement{Identifier: "MOD_ORD_G08", NameCn: "订单模块", NameEn: "MOD_ORD_G08", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	_ = db.Create(&modAccount).Error
	_ = db.Create(&modOrder).Error
	_, _ = models.EnsureArchProfile(db, pid, modAccount, 1)
	_, _ = models.EnsureArchProfile(db, pid, modOrder, 1)

	// 独占服务按短名 AccountService-AccountService 登记，ProtoServiceName 指向 demo.account.AccountService
	msAcc := models.ModuleService{
		ProductID:        pid,
		ModuleElementID:  models.UintPtr(modAccount.ID),
		ServiceName:      "AccountService-AccountService",
		ProtoServiceName: "demo.account.AccountService",
		CreatedBy:        1,
	}
	_ = db.Create(&msAcc).Error
	_ = db.Create(&models.ModuleDependency{
		ProductID:         pid,
		ConsumerElementID: modOrder.ID,
		ServiceID:         &msAcc.ID,
	}).Error

	violations := []BreakingRuleViolation{{
		Rule:        RuleServiceOrMethodRemoved,
		ServiceName: "demo.account.AccountService",
	}}
	affected := FindAffectedDependentsForProduct(db, pid, violations)
	if len(affected) != 1 || affected[0].ModuleID != uint64(modOrder.ID) {
		t.Fatalf("修改 account.proto 应通过 proto_service_name 命中消费方 MOD_ORD_G08，实际: %+v", affected)
	}

	// 验证 BASE_LIB 闭包穿透也能通过 proto_service_name 命中提供方 MOD_ACC_G08
	reg, err := NewRegistry(db)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	baseProto := `syntax = "proto3"; package demo.common; message PageReq { int32 page = 1; }`
	accProto := `syntax = "proto3"; package demo.account; import "common.proto"; message AccReq { demo.common.PageReq page = 1; } message AccRsp { bool ok = 1; } service AccountService { rpc Get(AccReq) returns (AccRsp); }`
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			return err
		}
		if _, _, _, err := txReg.CompileAndSaveSchema(context.Background(), CompileProtoBundleInput{
			ProductID:    pid,
			Name:         "base_g08",
			Category:     models.ProtoCategoryBaseLib,
			Files:        map[string]string{"common.proto": baseProto},
			AutoActivate: true,
		}); err != nil {
			t.Fatalf("CompileAndSaveSchema base: %v", err)
		}
		if _, _, _, err := txReg.CompileAndSaveSchema(context.Background(), CompileProtoBundleInput{
			ProductID:    pid,
			Name:         "acc_g08",
			Category:     models.ProtoCategoryBusiness,
			Files:        map[string]string{"account.proto": accProto},
			AutoActivate: true,
		}); err != nil {
			t.Fatalf("CompileAndSaveSchema acc: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool compile schemas failed: %v", err)
	}
	if err := reg.ReloadProduct(pid); err != nil {
		t.Fatalf("ReloadProduct: %v", err)
	}
	cr := reg.CurrentForProduct(pid)
	affectedClosure := FindAffectedDependentsForProduct(db, pid, []BreakingRuleViolation{{
		Rule:      RuleTypeIncompatible,
		Symbol:    "demo.common.PageReq.page",
		ProtoFile: "common.proto",
	}}, cr.Files)
	foundMod := map[uint64]bool{}
	for _, a := range affectedClosure {
		foundMod[a.ModuleID] = true
	}
	if !foundMod[uint64(modAccount.ID)] || !foundMod[uint64(modOrder.ID)] {
		t.Fatalf("BASE_LIB 闭包应穿透 proto_service_name 命中提供方与消费方，实际: %+v", affectedClosure)
	}
}

func TestBreaking_UnclaimedDesignOwnershipFallback_ADR38(t *testing.T) {
	db := testutil.SetupContractDB(t)
	owner := models.User{Username: "brk_owner", Name: "张三", Email: "zs@example.com", Password: "x"}
	_ = db.Create(&owner).Error
	prod := models.PlatformArchElement{Identifier: "BRK_ADR38_PROD", NameCn: "破坏产品", NameEn: "BRK_ADR38_PROD", Type: models.ArchElemTypeProduct}
	_ = db.Create(&prod).Error
	sub := models.PlatformArchElement{Identifier: "BRK_ADR38_SUB", NameCn: "破坏子系统", NameEn: "BRK_ADR38_SUB", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID), OwnerID: &owner.ID}
	_ = db.Create(&sub).Error
	mod := models.PlatformArchElement{Identifier: "BRK_ADR38_MOD", NameCn: "破坏模块", NameEn: "BRK_ADR38_MOD", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID), OwnerID: &owner.ID}
	_ = db.Create(&mod).Error

	pid := prod.ID
	verPool := testutil.EnsureDefaultVersion(t, db, pid)
	subID := sub.ID
	modID := mod.ID
	var affected []AffectedDependent
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		repo := models.GitRepo{ProductID: &pid, SubsystemElementID: &subID, Name: "brk-repo", Provider: models.GitProviderGitLab, RepoURL: "https://git.example.com/brk.git", PlatformRepoID: 6301, SourceMode: models.GitSourceModePlatformShared, SyncEnabled: true}
		if err := tx.Create(&repo).Error; err != nil {
			return err
		}
		bundle := models.GitProtoBundle{ProductID: pid, GitRepoID: repo.ID, BundleName: "b1", TargetSchemaName: "brk-s1"}
		if err := tx.Create(&bundle).Error; err != nil {
			return err
		}

		if err := tx.Create(&models.ProtoFile{
			GitRepoID: repo.ID, BundleID: bundle.ID, TargetSchemaName: bundle.TargetSchemaName,
			FilePath: "unclaimed/mod.proto", RepoFilePath: "services/brk/mod.proto",
			OwnerElementID: &modID, OwnerSubsystemElementID: &subID, OwnerMatchStatus: models.OwnerMatchStatusMatchedExact,
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&models.ProtoFile{
			GitRepoID: repo.ID, BundleID: bundle.ID, TargetSchemaName: bundle.TargetSchemaName,
			FilePath: "unclaimed/subonly.proto", RepoFilePath: "legacy/subonly.proto",
			OwnerElementID: nil, OwnerSubsystemElementID: &subID, OwnerMatchStatus: models.OwnerMatchStatusMatchedSubsystemFallback,
		}).Error; err != nil {
			return err
		}

		affected = FindAffectedDependentsForProduct(tx, pid, []BreakingRuleViolation{
			{Rule: RuleMethodSignatureChanged, ProtoFile: "unclaimed/mod.proto", ServiceName: "unclaimed.v1.UnclaimedSvc", Symbol: "unclaimed.v1.UnclaimedSvc.Call"},
			{Rule: RuleTagMutation, ProtoFile: "unclaimed/subonly.proto", Symbol: "unclaimed.v1.SubOnlyReq.id"},
		})
		return nil
	}); err != nil {
		t.Fatalf("WithPool setup failed: %v", err)
	}
	foundMod := false
	foundSub := false
	for _, a := range affected {
		if a.ModuleID == uint64(mod.ID) && a.OwnerName == "张三" {
			foundMod = true
		}
		if a.ModuleID == uint64(sub.ID) && a.OwnerName == "张三" {
			foundSub = true
		}
	}
	if !foundMod || !foundSub {
		t.Fatalf("expected breaking attribution to resolve unclaimed design module & subsystem fallback, got %+v", affected)
	}
}
