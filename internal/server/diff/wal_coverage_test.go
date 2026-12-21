package diff

import (
	"errors"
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
	file.Service = []*pb.ServiceDescriptorProto{service, {Name: proto.String("SC2"), Method: service.Method}}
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
	b.EntryOperation = "WALGetResultPeriodicScanA"
	records := []models.RpcRecord{{ID: 10, Operation: "WALRequestPeriodicScanA"}, {ID: 20, Operation: b.EntryOperation}}
	var plans []agentproto.EventInjectionPlan
	for _, id := range []int32{17, 22} {
		plans = append(plans, agentproto.EventInjectionPlan{TargetRecordID: 20, PreconditionItemID: 10, PayloadSnapshot: buildTestEventPayload16(id), Topic: b.Topic, SourceBindingIDs: []uint64{7}})
	}
	bindings := []models.ContractEventBinding{b}
	check := func(ps []agentproto.EventInjectionPlan, blind []uint64) error {
		mockIDs := ExtractMockActionIDsByPrecondition(dec, product, scoped)
		input := EventInjectionValidationInput{Records: records, Plans: ps, AllowedBindings: bindings, MockActionIDs: mockIDs}
		vp, err := ValidateEventInjectionPlans(input)
		if err != nil {
			return err
		}
		_, err = CheckReplayCoverage(dec, product, 1, records, bindings, vp, scoped, blind)
		return err
	}
	if err := check(plans, nil); err != nil {
		t.Fatal(err)
	}
	t.Run("有查询请求但第二条缺应答", func(t *testing.T) {
		sess := models.RecordingSession{ProductID: product, SessionNo: "REVIEW_REQ_ONLY", Name: "缺应答", Scope: models.ScopeShared, OwnerID: 1, Status: models.SessionStatusCompleted}
		if err := db.Create(&sess).Error; err != nil {
			t.Fatal(err)
		}
		pid := uint64(7)
		rec := records[1]
		rec.ProcessID = pid
		rec.TraceID = "111"
		rec.ReqCapturedAtNs = 1000
		for i, id := range []byte{17, 22} {
			m := mock("SCGetActionResultA", id)
			eg := models.RpcRecord{ProductID: product, SessionID: sess.ID, SeqNo: int64(i + 1), AgentID: 1, ProcessID: pid, ConnKey: "c", Direction: models.RpcDirEgress, ExchangeType: "UNARY", ReqCapturedAtNs: 1001 + int64(i), TraceID: "111", ServiceName: "dophi.sc.SC", Operation: "SCGetActionResultA", RawReqPacket: m.ReqPacket, RawRspPacket: m.RspPackets[0]}
			if i == 1 {
				eg.ExchangeType = "REQ_ONLY"
				eg.RawRspPacket = nil
			}
			if err := db.Create(&eg).Error; err != nil {
				t.Fatal(err)
			}
		}
		scheduler := NewReplayScheduler(db, dec)
		load := func() error {
			_, _, _, err := scheduler.buildScopedEgressMocksForSession(product, sess.ID, &pid, []models.RpcRecord{rec}, plans[:1])
			return err
		}
		for _, kind := range []string{"REQ_ONLY", "截断", "无应答"} {
			var e *EventInjectionValidationError
			if err := load(); !errors.As(err, &e) || e.Code != ErrCodeStatefulOpRequiresEventChain || len(e.MissingDependencies) != 1 || e.MissingDependencies[0].QueryRecordID == 0 {
				t.Fatalf("%s 应拒绝，得到 %v", kind, err)
			}
			if err := db.Model(&models.RpcRecord{}).Where("session_id=? AND seq_no=2", sess.ID).Updates(map[string]any{"exchange_type": "UNARY", "is_truncated": kind == "REQ_ONLY"}).Error; err != nil {
				t.Fatal(err)
			}
		}
		rec.TraceID = "222"
		if err := load(); err != nil {
			t.Fatalf("不同调用链不应阻断 %v", err)
		}
	})
	t.Run("缺少第二条计划且申请例外", func(t *testing.T) {
		if err := check(plans[:1], []uint64{20}); err == nil {
			t.Error("不完整计划被放行")
		}
	})
	t.Run("覆盖齐全但重复注入", func(t *testing.T) {
		if err := check(append(plans, plans[0]), nil); err == nil {
			t.Error("重复计划被放行")
		}
	})
	t.Run("所有查询均缺应答", func(t *testing.T) {
		old := scoped[20]
		defer func() { scoped[20] = old }()
		m := mock("SCGetActionResultA", 17)
		m.RspPackets = nil
		scoped[20] = []agentproto.MockRuleDownstream{m}
		if err := check(plans[:1], nil); err == nil {
			t.Error("无应答被放行")
		}
	})
	t.Run("结果应答帧损坏", func(t *testing.T) {
		old := scoped[20]
		defer func() { scoped[20] = old }()
		bad := mock("SCGetActionResultA", 17)
		bad.RspPackets = [][]byte{{1}}
		scoped[20] = []agentproto.MockRuleDownstream{bad}
		if err := check(plans[:1], nil); err == nil {
			t.Fatal("损坏帧不能当作结果应答")
		}
	})
	t.Run("查询未携带actionId", func(t *testing.T) {
		old := scoped[20]
		defer func() { scoped[20] = old }()
		req, rsp, _ := crosrpc.BuildSynthesizedMockPairFrames("dophi.sc.SC", "SCGetActionResultA", []byte{8, 99}, []byte{10, 2, 17, 22}, 0)
		scoped[20] = []agentproto.MockRuleDownstream{{ReqPacket: req, RspPackets: [][]byte{rsp}}}
		if err := check(plans[:1], nil); err == nil {
			t.Error("未知必需ID被放行")
		}
	})
	t.Run("显式映射原ID也在前置集合", func(t *testing.T) {
		p := plans[0]
		p.ActionIDRewriteMap = map[int32]int32{17: 22}
		validated, err := ValidateEventInjectionPlans(EventInjectionValidationInput{Records: records, Plans: []agentproto.EventInjectionPlan{p}, AllowedBindings: bindings, MockActionIDs: map[uint64][]int32{10: {17, 22}}})
		if err != nil {
			t.Fatal(err)
		}
		if validated[0].PayloadSnapshot[8] != 22 {
			t.Errorf("实际为 %d", validated[0].PayloadSnapshot[8])
		}
	})
	t.Run("互替来源须同角色且只计一次", func(t *testing.T) {
		defer func() { bindings = []models.ContractEventBinding{b} }()
		first := b
		first.DependencyGroup, first.ControllerRole, first.ControllerServiceName = "ready", "measure", "dophi.sc.SC"
		first.PublisherProcessID = models.Uint64Ptr(6)
		second := first
		second.ID, second.Topic = 8, "OTHER"
		bindings = []models.ContractEventBinding{first, second}
		alt := plans[1]
		alt.Topic, alt.SourceBindingIDs = second.Topic, []uint64{8}
		if err := check([]agentproto.EventInjectionPlan{plans[0], alt}, nil); err != nil {
			t.Fatal(err)
		}
		if err := check(append(plans, alt), nil); err == nil {
			t.Fatal("重复计数")
		}
		bindings[1].ControllerRole = "expose"
		if err := check(plans, nil); err == nil {
			t.Fatal("角色不同不可互替")
		}
	})
	t.Run("独立控制器按查询服务归属", func(t *testing.T) {
		old := scoped
		defer func() { bindings = []models.ContractEventBinding{b}; scoped = old }()
		first := b
		first.ControllerRole, first.ControllerServiceName = "measure", "dophi.sc.SC"
		second := first
		second.ID, second.Topic, second.ControllerRole, second.ControllerServiceName = 8, "OTHER", "expose", "dophi.sc.SC2"
		bindings = []models.ContractEventBinding{first, second}
		alt := plans[1]
		alt.Topic, alt.SourceBindingIDs = second.Topic, []uint64{8}
		other := func(op string, id byte) agentproto.MockRuleDownstream {
			req, rsp, err := crosrpc.BuildSynthesizedMockPairFrames("dophi.sc.SC2", op, []byte{8, 99, 40, id}, []byte{10, 1, 22}, 0)
			if err != nil {
				t.Fatal(err)
			}
			return agentproto.MockRuleDownstream{ReqPacket: req, RspPackets: [][]byte{rsp}}
		}
		scoped = map[uint64][]agentproto.MockRuleDownstream{10: {mock("SCQueueActionA", 0), other("SCQueueActionA", 0)}, 20: {mock("SCGetActionResultA", 17), other("SCGetActionResultA", 22)}}
		both := []agentproto.EventInjectionPlan{plans[0], alt}
		if err := check(both, nil); err != nil {
			t.Fatal(err)
		}
		if err := check(plans, nil); err == nil {
			t.Fatal("不允许用错误控制器补齐")
		}
		scoped[10] = scoped[10][:1]
		if err := check(both, nil); err == nil {
			t.Fatal("不允许借用其他控制器的排队应答")
		}
	})
	validated, err := ValidateEventInjectionPlans(EventInjectionValidationInput{Records: records, Plans: plans, AllowedBindings: bindings, MockActionIDs: ExtractMockActionIDsByPrecondition(dec, product, scoped)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = CheckReplayCoverage(dec, product, 1, records, bindings, validated, scoped, nil); err != nil || validated[0].ConsumerFieldNum != 5 {
		t.Fatalf("应使用契约字段 5 并接受完整证据，得到 %v %v", validated, err)
	}
	if _, err = CheckReplayCoverage(dec, product, 1, records, bindings, validated[:1], scoped, []uint64{20}); err == nil {
		t.Fatal("不完整的计划不能通过例外放行")
	}
	scoped[20] = scoped[20][:500]
	if _, err = CheckReplayCoverage(dec, product, 1, records, bindings, validated, scoped, nil); err == nil {
		t.Fatal("缺少目标作用域的结果查询")
	}
}
