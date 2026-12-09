package decoder_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"code-contract/internal/server/decoder"
	"code-contract/models"
	"code-contract/pkg/crosrpc"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

func buildMutationCodecTestRegistry(t *testing.T) (*decoder.Registry, protoreflect.MessageDescriptor, protoreflect.MessageDescriptor) {
	t.Helper()

	currencyEnum := &descriptorpb.EnumDescriptorProto{
		Name: proto.String("Currency"),
		Value: []*descriptorpb.EnumValueDescriptorProto{
			{Name: proto.String("CURRENCY_UNSPECIFIED"), Number: proto.Int32(0)},
			{Name: proto.String("CURRENCY_USD"), Number: proto.Int32(1)},
			{Name: proto.String("CURRENCY_CNY"), Number: proto.Int32(2)},
		},
	}

	mapEntry := &descriptorpb.DescriptorProto{
		Name:    proto.String("LabelsEntry"),
		Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
		Field: []*descriptorpb.FieldDescriptorProto{
			{Name: proto.String("key"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
			{Name: proto.String("value"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(), TypeName: proto.String(".dophi.order.v1.Currency")},
		},
	}

	reqMsg := &descriptorpb.DescriptorProto{
		Name:       proto.String("CreateOrderReq"),
		NestedType: []*descriptorpb.DescriptorProto{mapEntry},
		OneofDecl: []*descriptorpb.OneofDescriptorProto{
			{Name: proto.String("payment_method")},
			{Name: proto.String("_note")},
		},
		Field: []*descriptorpb.FieldDescriptorProto{
			{Name: proto.String("user_id"), JsonName: proto.String("userId"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_UINT64.Enum()},
			{Name: proto.String("amount"), JsonName: proto.String("amount"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum()},
			{Name: proto.String("retry_count"), JsonName: proto.String("retryCount"), Number: proto.Int32(3), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_UINT32.Enum()},
			{Name: proto.String("currency"), JsonName: proto.String("currency"), Number: proto.Int32(4), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(), TypeName: proto.String(".dophi.order.v1.Currency")},
			{Name: proto.String("payload_raw"), JsonName: proto.String("payloadRaw"), Number: proto.Int32(5), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_BYTES.Enum()},
			{Name: proto.String("tags"), JsonName: proto.String("tags"), Number: proto.Int32(6), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
			{Name: proto.String("labels"), JsonName: proto.String("labels"), Number: proto.Int32(7), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".dophi.order.v1.CreateOrderReq.LabelsEntry")},
			{Name: proto.String("card_no"), JsonName: proto.String("cardNo"), Number: proto.Int32(8), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(), OneofIndex: proto.Int32(0)},
			{Name: proto.String("wallet_id"), JsonName: proto.String("walletId"), Number: proto.Int32(9), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(), OneofIndex: proto.Int32(0)},
			{Name: proto.String("note"), JsonName: proto.String("note"), Number: proto.Int32(10), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(), OneofIndex: proto.Int32(1), Proto3Optional: proto.Bool(true)},
		},
	}

	rspMsg := &descriptorpb.DescriptorProto{
		Name: proto.String("CreateOrderRsp"),
		Field: []*descriptorpb.FieldDescriptorProto{
			{Name: proto.String("err_code"), JsonName: proto.String("errCode"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum()},
			{Name: proto.String("err_msg"), JsonName: proto.String("errMsg"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
		},
	}

	fdp := &descriptorpb.FileDescriptorProto{
		Name:        proto.String("order.proto"),
		Package:     proto.String("dophi.order.v1"),
		Syntax:      proto.String("proto3"),
		EnumType:    []*descriptorpb.EnumDescriptorProto{currencyEnum},
		MessageType: []*descriptorpb.DescriptorProto{reqMsg, rspMsg},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("OrderService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String("CreateOrder"),
						InputType:  proto.String(".dophi.order.v1.CreateOrderReq"),
						OutputType: proto.String(".dophi.order.v1.CreateOrderRsp"),
					},
				},
			},
		},
	}

	// Proto2 message with REQUIRED field
	p2Msg := &descriptorpb.DescriptorProto{
		Name: proto.String("LegacyReq"),
		Field: []*descriptorpb.FieldDescriptorProto{
			{Name: proto.String("req_id"), JsonName: proto.String("reqId"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_REQUIRED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
		},
	}
	p2Fdp := &descriptorpb.FileDescriptorProto{
		Name:        proto.String("legacy.proto"),
		Package:     proto.String("dophi.legacy.v1"),
		Syntax:      proto.String("proto2"),
		MessageType: []*descriptorpb.DescriptorProto{p2Msg},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("LegacyService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String("Check"),
						InputType:  proto.String(".dophi.legacy.v1.LegacyReq"),
						OutputType: proto.String(".dophi.legacy.v1.LegacyReq"),
					},
				},
			},
		},
	}

	files, err := protodesc.NewFiles(&descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{fdp, p2Fdp}})
	if err != nil {
		t.Fatalf("NewFiles failed: %v", err)
	}

	reqRaw, err := files.FindDescriptorByName("dophi.order.v1.CreateOrderReq")
	if err != nil {
		t.Fatalf("FindDescriptorByName CreateOrderReq failed: %v", err)
	}
	rspRaw, err := files.FindDescriptorByName("dophi.order.v1.CreateOrderRsp")
	if err != nil {
		t.Fatalf("FindDescriptorByName CreateOrderRsp failed: %v", err)
	}
	legacyRaw, err := files.FindDescriptorByName("dophi.legacy.v1.LegacyReq")
	if err != nil {
		t.Fatalf("FindDescriptorByName LegacyReq failed: %v", err)
	}
	reqDesc := reqRaw.(protoreflect.MessageDescriptor)
	rspDesc := rspRaw.(protoreflect.MessageDescriptor)
	legacyDesc := legacyRaw.(protoreflect.MessageDescriptor)

	orderOp := &decoder.CompiledOperation{
		OperationID:         101,
		SchemaID:            11,
		SchemaName:          "order",
		SchemaVersion:       3,
		ProtoFile:           "order.proto",
		ServiceName:         "dophi.order.v1.OrderService",
		ContractServiceName: "dophi.order.v1.OrderService",
		Operation:           "CreateOrder",
		ReqDesc:             reqDesc,
		RspDesc:             rspDesc,
	}
	legacyOp := &decoder.CompiledOperation{
		OperationID:         102,
		SchemaID:            12,
		SchemaName:          "legacy",
		SchemaVersion:       1,
		ProtoFile:           "legacy.proto",
		ServiceName:         "dophi.legacy.v1.LegacyService",
		ContractServiceName: "dophi.legacy.v1.LegacyService",
		Operation:           "Check",
		ReqDesc:             legacyDesc,
		RspDesc:             legacyDesc,
	}

	compiled := &decoder.CompiledRegistry{
		Files: files,
		Operations: map[string]*decoder.CompiledOperation{
			"dophi.order.v1.OrderService:CreateOrder": orderOp,
			"dophi.legacy.v1.LegacyService:Check":     legacyOp,
		},
		ShortOperations: map[string]*decoder.CompiledOperation{
			"OrderService:CreateOrder": orderOp,
			"LegacyService:Check":      legacyOp,
		},
		AmbiguousShortOps: map[string]bool{},
		ServiceAliases:    map[string]string{},
		ServiceIgnores:    map[string][]string{},
	}

	reg := decoder.NewRegistryWithCompiled(0, compiled)
	return reg, reqDesc, rspDesc
}

func TestSchemaTreeMetadata_EnumOneofMap_AndStrictEncode(t *testing.T) {
	reg, reqDesc, _ := buildMutationCodecTestRegistry(t)

	// 1. Metadata in OperationSchemaTreeDTO via ADR-34 runtime name
	tree, op, err := reg.GetOperationSchemaTreeByMethodForProduct(0, "OrderService-LocalOrder", "CreateOrder")
	if err != nil || tree == nil || op == nil {
		t.Fatalf("GetOperationSchemaTreeByMethodForProduct failed: err=%v tree=%v op=%v", err, tree, op)
	}
	if tree.ReqMessage == nil || len(tree.ReqMessage.Fields) == 0 {
		t.Fatalf("expected non-empty ReqMessage fields")
	}

	byName := make(map[string]decoder.ProtoFieldNodeDTO)
	for _, f := range tree.ReqMessage.Fields {
		byName[f.Name] = f
	}
	if len(byName["currency"].EnumValues) != 3 || byName["currency"].EnumValues[2].Name != "CURRENCY_CNY" {
		t.Fatalf("expected Currency enumValues, got %+v", byName["currency"].EnumValues)
	}
	if byName["card_no"].OneofGroup != "payment_method" || byName["wallet_id"].OneofGroup != "payment_method" {
		t.Fatalf("expected payment_method oneofGroup, got card=%q wallet=%q", byName["card_no"].OneofGroup, byName["wallet_id"].OneofGroup)
	}
	if byName["note"].OneofGroup != "" || !byName["note"].IsExplicitOptional {
		t.Fatalf("proto3 optional must not set oneofGroup and must set isExplicitOptional=true, got %+v", byName["note"])
	}
	if byName["labels"].MapKeyKind != "STRING" || byName["labels"].MapValueKind != "ENUM" || len(byName["labels"].MapValueEnumValues) != 3 {
		t.Fatalf("expected map<STRING, ENUM> metadata with enum values, got %+v", byName["labels"])
	}
	if byName["amount"].ProtoSyntax != "proto3" {
		t.Fatalf("expected proto3 syntax, got %q", byName["amount"].ProtoSyntax)
	}

	// 2. Valid strict encode & roundtrip (64-bit string integer precision)
	validJSON := []byte(`{
		"user_id": "9007199254740993",
		"amount": -1,
		"retry_count": 2,
		"currency": "CURRENCY_CNY",
		"payload_raw": "aGVsbG8=",
		"tags": ["vip"],
		"labels": {"region": "CURRENCY_USD"},
		"card_no": "62220001"
	}`)
	encoded, fieldErrs, encErr := reg.EncodeJSONToProtoPayloadForProduct(0, "OrderService-LocalOrder", "CreateOrder", crosrpc.MsgTypeReq, validJSON)
	if encErr != nil || len(fieldErrs) > 0 {
		t.Fatalf("expected valid strict encode, got err=%v fieldErrs=%+v", encErr, fieldErrs)
	}

	decRes, hasUnknown := reg.DecodePayloadWithUnknownCheckForProduct(0, "dophi.order.v1.OrderService", "CreateOrder", crosrpc.MsgTypeReq, encoded)
	if decRes.DecodeStatus != decoder.DecodeStatusDecodedJSON || hasUnknown {
		t.Fatalf("expected decoded JSON without unknown fields, got status=%s hasUnknown=%v", decRes.DecodeStatus, hasUnknown)
	}
	var decodedMap map[string]any
	if err := json.Unmarshal(decRes.JSONBytes, &decodedMap); err != nil {
		t.Fatalf("unmarshal decoded JSON failed: %v", err)
	}
	if decodedMap["user_id"] != "9007199254740993" {
		t.Fatalf("expected exact 64-bit string user_id preserved, got %#v", decodedMap["user_id"])
	}

	// 3. Invalid inputs produce structured FieldValidationError
	cases := []struct {
		name     string
		svc      string
		opName   string
		payload  string
		wantPath string
		wantCode string
	}{
		{"uint32_negative", "dophi.order.v1.OrderService", "CreateOrder", `{"retry_count": -1}`, "retry_count", "OUT_OF_RANGE"},
		{"uint64_overflow", "dophi.order.v1.OrderService", "CreateOrder", `{"user_id": "18446744073709551616"}`, "user_id", "OUT_OF_RANGE"},
		{"invalid_enum", "dophi.order.v1.OrderService", "CreateOrder", `{"currency": "CURRENCY_FAKE"}`, "currency", "INVALID_ENUM"},
		{"unknown_field", "dophi.order.v1.OrderService", "CreateOrder", `{"ghost_field": 123}`, "ghost_field", "UNKNOWN_FIELD"},
		{"invalid_bytes", "dophi.order.v1.OrderService", "CreateOrder", `{"payload_raw": "!!!not-base64!!!"}`, "payload_raw", "INVALID_BYTES"},
		{"oneof_conflict", "dophi.order.v1.OrderService", "CreateOrder", `{"card_no": "111", "wallet_id": "222"}`, "card_no", "ONEOF_CONFLICT"},
		{"proto2_required_missing", "dophi.legacy.v1.LegacyService", "Check", `{}`, "req_id", "REQUIRED_MISSING"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, errs, err := reg.EncodeJSONToProtoPayloadForProduct(0, tc.svc, tc.opName, crosrpc.MsgTypeReq, []byte(tc.payload))
			if err == nil || len(errs) == 0 {
				t.Fatalf("case %s expected validation failure, got err=%v errs=%+v", tc.name, err, errs)
			}
			matched := false
			for _, fe := range errs {
				if (fe.FieldPath == tc.wantPath || strings.Contains(fe.FieldPath, tc.wantPath)) && fe.Code == tc.wantCode {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("case %s expected field_path=%s code=%s, got %+v", tc.name, tc.wantPath, tc.wantCode, errs)
			}
		})
	}

	// 4. Unknown field detection on seed wire payload
	msgWithUnknown := dynamicpb.NewMessage(reqDesc)
	msgWithUnknown.SetUnknown([]byte{0xf8, 0x07, 0x01}) // tag 127 varint 1
	rawWithUnknown, err := proto.Marshal(msgWithUnknown)
	if err != nil {
		t.Fatalf("marshal unknown failed: %v", err)
	}
	_, hasUnknown2 := reg.DecodePayloadWithUnknownCheckForProduct(0, "dophi.order.v1.OrderService", "CreateOrder", crosrpc.MsgTypeReq, rawWithUnknown)
	if !hasUnknown2 {
		t.Fatalf("expected hasUnknown == true for wire payload with unknown fields")
	}

	// 5. ComputeMutationPatches & DetectSchemaDriftedPaths
	baseJ := []byte(`{"amount": 100, "currency": "CURRENCY_USD", "tags": ["a"]}`)
	mutJ := []byte(`{"amount": -1, "currency": "CURRENCY_CNY", "tags": ["a", "b"]}`)
	patches := decoder.ComputeMutationPatches(baseJ, mutJ)
	if len(patches) < 2 {
		t.Fatalf("expected >= 2 mutation patches, got %+v", patches)
	}

	patchesWithRemoved := append(patches, models.MutationPatch{
		TargetScope: "REQ",
		FieldPath:   "removed_legacy_field",
		Action:      "SET",
	})
	drifted := decoder.DetectSchemaDriftedPaths(tree, patchesWithRemoved)
	if len(drifted) != 1 || drifted[0] != "removed_legacy_field" {
		t.Fatalf("expected drifted path [removed_legacy_field], got %+v", drifted)
	}

	// 6. 20-iteration determinism check for dynamicpb multi-field + map wire encoding
	detJSON := []byte(`{
		"user_id": "9007199254740993",
		"amount": 42,
		"retry_count": 3,
		"currency": "CURRENCY_CNY",
		"tags": ["alpha", "beta"],
		"labels": {"region": "CURRENCY_USD", "tier": "CURRENCY_CNY"},
		"card_no": "62220001"
	}`)
	firstWire, detErrs, firstErr := reg.EncodeJSONToProtoPayloadForProduct(0, "dophi.order.v1.OrderService", "CreateOrder", crosrpc.MsgTypeReq, detJSON)
	if firstErr != nil || len(detErrs) > 0 {
		t.Fatalf("deterministic encode baseline failed: err=%v errs=%+v", firstErr, detErrs)
	}
	for i := 0; i < 20; i++ {
		againWire, againErrs, againErr := reg.EncodeJSONToProtoPayloadForProduct(0, "dophi.order.v1.OrderService", "CreateOrder", crosrpc.MsgTypeReq, detJSON)
		if againErr != nil || len(againErrs) > 0 {
			t.Fatalf("iter %d encode failed: err=%v errs=%+v", i, againErr, againErrs)
		}
		if !bytes.Equal(firstWire, againWire) {
			t.Fatalf("iter %d wire bytes diverged: first=%x again=%x", i, firstWire, againWire)
		}
	}
}
