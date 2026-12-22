package decoder

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"testing"

	"code-contract/models"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"gorm.io/datatypes"
)

func protodescNewFilesForTest(sorted []*descriptorpb.FileDescriptorProto) (*protoregistry.Files, error) {
	return protodesc.NewFiles(&descriptorpb.FileDescriptorSet{File: sorted})
}

func protoreflectValueOfInt32(v int32) protoreflect.Value   { return protoreflect.ValueOfInt32(v) }
func protoreflectValueOfString(v string) protoreflect.Value { return protoreflect.ValueOfString(v) }

func makeTestFDS(files ...*descriptorpb.FileDescriptorProto) []byte {
	fds := &descriptorpb.FileDescriptorSet{File: files}
	b, err := proto.Marshal(fds)
	if err != nil {
		panic(err)
	}
	return b
}

func makeSimpleProtoFile(name, pkg string, msgNames ...string) *descriptorpb.FileDescriptorProto {
	fp := &descriptorpb.FileDescriptorProto{
		Name:        proto.String(name),
		Syntax:      proto.String("proto3"),
		MessageType: make([]*descriptorpb.DescriptorProto, 0, len(msgNames)),
	}
	if pkg != "" {
		fp.Package = proto.String(pkg)
	}
	for _, mn := range msgNames {
		fp.MessageType = append(fp.MessageType, &descriptorpb.DescriptorProto{
			Name: proto.String(mn),
			Field: []*descriptorpb.FieldDescriptorProto{
				{
					Name:     proto.String("code"),
					Number:   proto.Int32(1),
					Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
					Type:     descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(),
					JsonName: proto.String("code"),
				},
				{
					Name:     proto.String("status"),
					Number:   proto.Int32(2),
					Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
					Type:     descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					JsonName: proto.String("status"),
				},
			},
		})
	}
	return fp
}

func TestADR46_EventMessageIndex_NormalAndAmbiguousAndCrossSourceSameFile(t *testing.T) {
	f1 := makeSimpleProtoFile("wa/wal/wac_status.proto", "wa.wal", "WACStatusChangedMsg", "StatusMsg")
	f2 := makeSimpleProtoFile("sc/ctrl/sc_status.proto", "sc.ctrl", "StatusMsg")
	fDupA := makeSimpleProtoFile("common/shared_event.proto", "dup.pkg", "SharedNotice")
	fDupB := makeSimpleProtoFile("common/shared_event.proto", "dup.pkg", "SharedNotice")

	schemas := []models.ProtoSchema{
		{
			ID:              1,
			Name:            "wal-schema",
			Version:         1,
			ProtoFiles:      datatypes.JSON(`["wa/wal/wac_status.proto","common/shared_event.proto"]`),
			DescriptorBytes: makeTestFDS(f1, fDupA),
		},
		{
			ID:              2,
			Name:            "sc-schema",
			Version:         1,
			ProtoFiles:      datatypes.JSON(`["sc/ctrl/sc_status.proto","common/shared_event.proto"]`),
			DescriptorBytes: makeTestFDS(f2, fDupB),
		},
	}

	filesMap := collectOwnFilesMapFromSchemas(schemas)
	sorted, _, err := topologicalSortFiles(filesMap)
	if err != nil {
		t.Fatalf("topologicalSortFiles: %v", err)
	}
	unified, err := protodescNewFilesForTest(sorted)
	if err != nil {
		t.Fatalf("protodesc.NewFiles: %v", err)
	}

	idx := buildEventMessageIndex(schemas, filesMap, unified, false)
	compiled := &CompiledRegistry{
		Files:                  unified,
		EventMessagesByKey:     idx.byKey,
		EventMessagesByFull:    idx.byFull,
		EventMessagesByFile:    idx.byFile,
		ShortMessages:          idx.shortMessages,
		AmbiguousShortMessages: idx.ambiguousShortMessages,
		EventPoolDegraded:      false,
	}
	reg := NewRegistryWithCompiled(1, compiled)

	// 1. 全名匹配 (正常无冲突)
	res := reg.LookupEventMessageDescriptor(1, "wa.wal.WACStatusChangedMsg", "")
	if res.Status != EventLookupMatched || res.Entry == nil {
		t.Fatalf("full name lookup failed: %+v", res)
	}

	// 2. 唯一短名匹配
	resShort := reg.LookupEventMessageDescriptor(1, "WACStatusChangedMsg", "")
	if resShort.Status != EventLookupMatched || resShort.Entry.MessageFullName != "wa.wal.WACStatusChangedMsg" {
		t.Fatalf("unique short name lookup failed: %+v", resShort)
	}

	// 3. 构造真实 Protobuf 二进制载荷并通过 DecodeEventPayload 解码
	dyn := dynamicpb.NewMessage(res.Entry.Desc)
	dyn.Set(res.Entry.Desc.Fields().ByName("code"), protoreflectValueOfInt32(42))
	dyn.Set(res.Entry.Desc.Fields().ByName("status"), protoreflectValueOfString("READY"))
	rawPB, err := proto.Marshal(dyn)
	if err != nil {
		t.Fatalf("marshal dynamicpb: %v", err)
	}
	dec := reg.DecodeEventPayload(1, "wa.wal.WACStatusChangedMsg", "wa/wal/wac_status.proto", rawPB)
	if dec.Status != "OK" {
		t.Fatalf("DecodeEventPayload failed: %+v", dec)
	}
	var decodedMap map[string]any
	if err := json.Unmarshal(dec.JSONBytes, &decodedMap); err != nil {
		t.Fatalf("unmarshal decoded JSON: %v", err)
	}
	if decodedMap["code"] != float64(42) || decodedMap["status"] != "READY" {
		t.Fatalf("decoded JSON mismatch: %+v", decodedMap)
	}

	// 4. 多包同名短名 -> AMBIGUOUS 并列出全部候选 (full_name, proto_file)
	resAmb := reg.LookupEventMessageDescriptor(1, "StatusMsg", "")
	if resAmb.Status != EventLookupAmbiguous || len(resAmb.Candidates) != 2 {
		t.Fatalf("expected AMBIGUOUS with 2 candidates for StatusMsg, got %+v", resAmb)
	}
	// 补充 proto_file 即可消歧
	resDisamb := reg.LookupEventMessageDescriptor(1, "StatusMsg", "sc/ctrl/sc_status.proto")
	if resDisamb.Status != EventLookupMatched || resDisamb.Entry.MessageFullName != "sc.ctrl.StatusMsg" {
		t.Fatalf("expected proto_file disambiguation to match sc.ctrl.StatusMsg, got %+v", resDisamb)
	}

	// 5. 跨来源同名文件 common/shared_event.proto -> 即使带 proto_file 仍报 AMBIGUOUS 并列出两来源候选
	resCrossFile := reg.LookupEventMessageDescriptor(1, "dup.pkg.SharedNotice", "common/shared_event.proto")
	if resCrossFile.Status != EventLookupAmbiguous || len(resCrossFile.Candidates) != 2 {
		t.Fatalf("expected AMBIGUOUS for cross-source duplicate proto_file, got %+v", resCrossFile)
	}

	// 6. 不存在消息 -> NOT_FOUND
	if nf := reg.LookupEventMessageDescriptor(1, "wa.wal.NoSuchMsg", ""); nf.Status != EventLookupNotFound {
		t.Fatalf("expected NOT_FOUND, got %+v", nf)
	}
}

func TestADR46_EventMessageIndex_ConflictFallbackPath(t *testing.T) {
	// 两个无包文件定义同名顶层枚举导致全池联合编译冲突降级
	fA := makeSimpleProtoFile("a/events.proto", "", "AlphaEvent")
	fA.EnumType = []*descriptorpb.EnumDescriptorProto{{
		Name: proto.String("DupEnum"),
		Value: []*descriptorpb.EnumValueDescriptorProto{
			{Name: proto.String("DUP_ZERO"), Number: proto.Int32(0)},
		},
	}}
	fB := makeSimpleProtoFile("b/events.proto", "", "BetaEvent")
	fB.EnumType = []*descriptorpb.EnumDescriptorProto{{
		Name: proto.String("DupEnum"),
		Value: []*descriptorpb.EnumValueDescriptorProto{
			{Name: proto.String("DUP_ZERO"), Number: proto.Int32(0)},
		},
	}}

	schemas := []models.ProtoSchema{
		{ID: 10, Name: "schema-a", Version: 1, ProtoFiles: datatypes.JSON(`["a/events.proto"]`), DescriptorBytes: makeTestFDS(fA)},
		{ID: 11, Name: "schema-b", Version: 1, ProtoFiles: datatypes.JSON(`["b/events.proto"]`), DescriptorBytes: makeTestFDS(fB)},
	}
	filesMap := collectOwnFilesMapFromSchemas(schemas)
	sorted, _, err := topologicalSortFiles(filesMap)
	if err != nil {
		t.Fatalf("topologicalSortFiles: %v", err)
	}
	if _, err := protodescNewFilesForTest(sorted); err == nil {
		t.Fatal("expected protodesc.NewFiles to fail with symbol conflict to exercise degraded path")
	}

	idx := buildEventMessageIndex(schemas, filesMap, buildBestEffortFiles(sorted), true)
	compiled := &CompiledRegistry{
		EventMessagesByKey:     idx.byKey,
		EventMessagesByFull:    idx.byFull,
		EventMessagesByFile:    idx.byFile,
		ShortMessages:          idx.shortMessages,
		AmbiguousShortMessages: idx.ambiguousShortMessages,
		EventPoolDegraded:      true,
	}
	reg := NewRegistryWithCompiled(2, compiled)

	// 冲突降级下不传 proto_file -> AMBIGUOUS
	if r := reg.LookupEventMessageDescriptor(2, "BetaEvent", ""); r.Status != EventLookupAmbiguous {
		t.Fatalf("degraded pool without proto_file must return AMBIGUOUS, got %+v", r)
	}
	// 冲突降级下显式携带 proto_file -> MATCHED 并成功解码
	r := reg.LookupEventMessageDescriptor(2, "BetaEvent", "b/events.proto")
	if r.Status != EventLookupMatched || r.Entry == nil {
		t.Fatalf("degraded pool with explicit proto_file must MATCH, got %+v", r)
	}
	dyn := dynamicpb.NewMessage(r.Entry.Desc)
	dyn.Set(r.Entry.Desc.Fields().ByName("code"), protoreflectValueOfInt32(9))
	raw, _ := proto.Marshal(dyn)
	dec := reg.DecodeEventPayload(2, "BetaEvent", "b/events.proto", raw)
	if dec.Status != "OK" {
		t.Fatalf("DecodeEventPayload on degraded pool with proto_file failed: %+v", dec)
	}
}

func TestADR46_DecodeCStructPayload_AllTypesAndRuntimeBounds(t *testing.T) {
	layout := []models.StructField{
		{Name: "errorCode", Type: "uint64_le", Offset: 0},
		{Name: "actionId", Type: "int32_le", Offset: 8, IsCorrelation: true},
		{Name: "isCancelled", Type: "int32_le", Offset: 12},
		{Name: "tag", Type: "string", Offset: 16, Size: 8},
		{Name: "ratio", Type: "float32_le", Offset: 24},
		{Name: "flags", Type: "uint16_be", Offset: 28},
		{Name: "rawTail", Type: "bytes", Offset: 30, Size: 2},
	}

	raw := make([]byte, 32)
	binary.LittleEndian.PutUint64(raw[0:8], 500)
	binary.LittleEndian.PutUint32(raw[8:12], uint32(12345))
	binary.LittleEndian.PutUint32(raw[12:16], 1)
	copy(raw[16:24], []byte{'W', 'A', 'L', 0, 'X', 'Y', 'Z', 0})
	binary.LittleEndian.PutUint32(raw[24:28], math.Float32bits(1.5))
	binary.BigEndian.PutUint16(raw[28:30], 0x0A0B)
	raw[30], raw[31] = 0xDE, 0xAD

	m, _, err := DecodeCStructPayload(32, layout, raw)
	if err != nil {
		t.Fatalf("DecodeCStructPayload failed: %v", err)
	}
	if m["errorCode"] != uint64(500) || m["actionId"] != int64(12345) || m["isCancelled"] != int64(1) {
		t.Fatalf("numeric fields mismatch: %+v", m)
	}
	if m["tag"] != "WAL" {
		t.Fatalf("NUL-terminated string mismatch: got %q, want WAL", m["tag"])
	}
	if m["flags"] != uint64(0x0A0B) || m["rawTail"] != "dead" {
		t.Fatalf("be/bytes fields mismatch: %+v", m)
	}

	// 运行期越界：传入 20B 载荷小于声明 struct_size=32 -> 必须报错
	if _, _, err := DecodeCStructPayload(32, layout, raw[:20]); err == nil {
		t.Fatal("expected runtime out-of-bounds error when len(rawData) < structSize")
	}
}
