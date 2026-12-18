package diff

import (
	"testing"

	"code-contract/internal/server/decoder"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"google.golang.org/protobuf/proto"
	pb "google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/gorm"
)

// 实际编译契约、组帧、解析结果并核对第 501 条 Mock。字段 1 是干扰项，不能用作消费凭证。
func TestWALCoverageUsesPublishedFieldAndScopedMocks(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, _ := testutil.SeedDefaultPool(t, db, "WALCOVERAGE")
	product := tree.Product.ID
	ver := testutil.PublishDefaultVersion(t, db, product, "fp-wal")
	file := &pb.FileDescriptorProto{Name: proto.String("sc.proto"), Syntax: proto.String("proto3"), Package: proto.String("dophi.sc")}
	field := func(name string, n int32, label pb.FieldDescriptorProto_Label) *pb.FieldDescriptorProto {
		return &pb.FieldDescriptorProto{Name: proto.String(name), Number: proto.Int32(n), Type: pb.FieldDescriptorProto_TYPE_INT32.Enum(), Label: label.Enum()}
	}
	file.MessageType = []*pb.DescriptorProto{
		{Name: proto.String("Query"), Field: []*pb.FieldDescriptorProto{field("mode", 1, pb.FieldDescriptorProto_LABEL_OPTIONAL), field("action_id", 5, pb.FieldDescriptorProto_LABEL_OPTIONAL)}},
		{Name: proto.String("Reply"), Field: []*pb.FieldDescriptorProto{field("action_ids", 1, pb.FieldDescriptorProto_LABEL_REPEATED)}},
	}
	service := &pb.ServiceDescriptorProto{Name: proto.String("SC")}
	for _, name := range []string{"SCQueueActionA", "SCGetActionResultA"} {
		service.Method = append(service.Method, &pb.MethodDescriptorProto{Name: proto.String(name), InputType: proto.String(".dophi.sc.Query"), OutputType: proto.String(".dophi.sc.Reply")})
	}
	file.Service = []*pb.ServiceDescriptorProto{service}
	raw, err := proto.Marshal(&pb.FileDescriptorSet{File: []*pb.FileDescriptorProto{file}})
	if err != nil {
		t.Fatal(err)
	}
	err = models.WithPool(db, product, ver.ID, func(tx *gorm.DB) error {
		dec, err := decoder.NewRegistry(tx)
		if err != nil {
			return err
		}
		_, _, _, err = dec.UploadSchema(decoder.UploadSchemaInput{ProductID: product, Name: "sc", FileName: "sc.pb", RawBytes: raw, AutoActivate: true, SourceType: "GIT_SYNC"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	dec, err := decoder.NewRegistry(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := dec.ReloadProduct(product); err != nil {
		t.Fatal(err)
	}
	mock := func(op string, id byte) agentproto.MockRuleDownstream {
		req, rsp, err := crosrpc.BuildSynthesizedMockPairFrames("dophi.sc.SC", op, []byte{8, 99, 40, id}, []byte{10, 2, 17, 22}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return agentproto.MockRuleDownstream{ReqPacket: req, RspPackets: [][]byte{rsp}}
	}
	scoped := map[uint64][]agentproto.MockRuleDownstream{10: {mock("SCQueueActionA", 0)}, 20: make([]agentproto.MockRuleDownstream, 499)}
	scoped[20] = append(scoped[20], mock("SCGetActionResultA", 17), mock("SCGetActionResultA", 22))
	b := models.DefaultContractEventBindingTemplates()[0]
	b.ID = 7
	records := []models.RpcRecord{{ID: 10, Operation: "WALRequestPeriodicScanA"}, {ID: 20, Operation: b.EntryOperation}}
	var plans []agentproto.EventInjectionPlan
	for _, id := range []int32{17, 22} {
		plans = append(plans, agentproto.EventInjectionPlan{TargetRecordID: 20, PreconditionItemID: 10, PayloadSnapshot: buildTestEventPayload16(id), Topic: b.Topic, SourceBindingIDs: []uint64{7}})
	}
	bindings := []models.ContractEventBinding{b}
	validated, err := ValidateEventInjectionPlans(EventInjectionValidationInput{Records: records, Plans: plans, AllowedBindings: bindings, MockActionIDs: ExtractMockActionIDsByPrecondition(dec, product, scoped)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = CheckReplayCoverage(dec, product, 1, records, bindings, validated, scoped, false); err != nil || validated[0].ConsumerFieldNum != 5 {
		t.Fatalf("应使用契约字段 5 并接受完整证据，得到 %v %v", validated, err)
	}
	if _, err = CheckReplayCoverage(dec, product, 1, records, bindings, validated[:1], scoped, true); err == nil {
		t.Fatal("不完整的计划不能通过例外放行")
	}
	scoped[20] = scoped[20][:500]
	if _, err = CheckReplayCoverage(dec, product, 1, records, bindings, validated, scoped, false); err == nil {
		t.Fatal("缺少目标作用域的结果查询")
	}
}
