package diff

import (
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"strings"
	"testing"
)

func TestStatefulCoverage(t *testing.T) {
	b := models.DefaultContractEventBindingTemplates()[0]
	b.EntryOperation = "WALGetResultPeriodicScanA"
	r := models.RpcRecord{ID: 8, Operation: b.EntryOperation}
	p := agentproto.EventInjectionPlan{Topic: b.Topic, TargetRecordID: 8, PreconditionItemID: 4, PayloadSnapshot: buildTestEventPayload16(17)}
	q := p
	q.PayloadSnapshot = buildTestEventPayload16(22)
	for _, tt := range []struct {
		name  string
		plans []agentproto.EventInjectionPlan
		ok    bool
	}{
		{"全部", []agentproto.EventInjectionPlan{p, q}, true}, {"缺一", []agentproto.EventInjectionPlan{p}, false}, {"重复", []agentproto.EventInjectionPlan{p, p}, false}, {"重复多发", []agentproto.EventInjectionPlan{p, p, q}, false}, {"缺全部", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := checkEventCoverage(r, []models.ContractEventBinding{b}, tt.plans, []int32{17, 22}); (err == nil) != tt.ok {
				t.Errorf("错误的门禁结果: %v", err)
			}
		})
	}
	if checkEventCoverage(r, []models.ContractEventBinding{b}, []agentproto.EventInjectionPlan{p}, nil) == nil {
		t.Fatal("无结果查询不可放行")
	}
}
func TestBlindPermission(t *testing.T) {
	e := StatefulException{Allow: true, Reason: "验证超时", ItemIDs: []uint64{8}}
	if e.Validate(true, true) == nil || e.Validate(false, false) == nil || e.Validate(true, false) != nil {
		t.Fatal("CI、未授权、手工例外混淆")
	}
	e.Reason = "  "
	if e.Validate(true, false) == nil {
		t.Fatal("空白理由")
	}
}
func TestGoldenRepeatedBatches(t *testing.T) {
	r1, r2 := uint64(11), uint64(12)
	items := []models.GoldenSuiteItem{
		{ID: 11, SourceRecordID: &r1}, {ID: 12, SourceRecordID: &r2, EventInjectionSnapshots: []byte(`[{"precondition_item_id":11,"target_record_id":12,"reference_type":"SUITE_ITEM"}]`)},
		{ID: 13, SourceRecordID: &r1}, {ID: 14, SourceRecordID: &r2, EventInjectionSnapshots: []byte(`[{"precondition_item_id":13,"target_record_id":14,"reference_type":"SUITE_ITEM"}]`)},
	}
	_, plans := BuildGoldenSuiteEventPlans(items)
	if len(plans) != 2 || plans[0].PreconditionItemID != 11 || plans[1].PreconditionItemID != 13 {
		t.Fatalf("固化批次互相覆盖: %+v", plans)
	}
}

func TestStatefulExceptionOnlyCoversNamedMissingItems(t *testing.T) {
	b := models.DefaultContractEventBindingTemplates()[0]
	b.EntryOperation = "WALGetResultPeriodicScanA"
	records := []models.RpcRecord{{ID: 8, Operation: b.EntryOperation}, {ID: 9, Operation: b.EntryOperation}}
	for _, ids := range [][]uint64{nil, {0}, {8, 8}} {
		if (StatefulException{Allow: true, Reason: "超时", ItemIDs: ids}).Validate(true, false) == nil {
			t.Fatalf("无效例外 %v", ids)
		}
	}
	for _, ids := range [][]uint64{{8}, {8, 9, 10}, {8, 9}} {
		skipped, err := CheckReplayCoverage(nil, 1, 1, records, []models.ContractEventBinding{b}, nil, nil, ids)
		if len(ids) == 2 {
			if err != nil || !skipped[8] || !skipped[9] {
				t.Fatalf("逐条例外 %v %v", skipped, err)
			}
		} else if err == nil {
			t.Fatalf("范围越界 %v", ids)
		}
	}
}

func TestCheckReplayCoverage_UnboundActionResultConsumer(t *testing.T) {
	b := models.DefaultContractEventBindingTemplates()[0]
	b.ID = 1
	b.EntryOperation = "WALGetResultPeriodicScanA"
	b.SubscriberProcessID = models.Uint64Ptr(1)
	bindings := []models.ContractEventBinding{b}

	scGetReq, scGetRsp := buildMockPairForCoverageTest(t, "SCService", "SCGetActionResultA")
	zigzagRec := models.RpcRecord{ID: 1371, ServiceName: "WALService", Operation: "WALGetResultZigzagScanA"}
	plainRec := models.RpcRecord{ID: 1372, ServiceName: "WALService", Operation: "WALPingA"}

	mocks := map[uint64][]agentproto.MockRuleDownstream{
		1371: {{ReqPacket: scGetReq, RspPackets: [][]byte{scGetRsp}}},
	}

	// 1. 含 SCGetActionResultA Mock 且未命中任何绑定（但存在启用有状态 SCActionResultAvailableMsg 绑定）-> 422
	if _, err := CheckReplayCoverage(nil, 1, 1, []models.RpcRecord{zigzagRec}, bindings, nil, mocks, nil); err == nil {
		t.Fatal("未绑定的 SCGetActionResultA 消费入口必须返回 422")
	} else {
		evErr, ok := err.(*EventInjectionValidationError)
		if !ok || evErr.HTTPStatus != 422 || evErr.Code != ErrCodeStatefulOpRequiresEventChain {
			t.Fatalf("预期 422 %s，实际 %v", ErrCodeStatefulOpRequiresEventChain, err)
		}
		if got := evErr.Message; got != "入口 ID:1371 方法 WALGetResultZigzagScanA 存在 SCGetActionResultA 结果查询但未匹配任何启用的事件绑定，请将该入口方法加入事件绑定的 entry_operation，请核实绑定、前置和通知后重新录制或选择完整调用链" {
			t.Fatalf("无 seq_no 时应降级为 ID:1371，实际 %q", got)
		}
	}

	// 1b. 带 SeqNo 时应展示 #<seq> (ID:<id>)
	zigzagWithSeq := zigzagRec
	zigzagWithSeq.SeqNo = 7
	if _, err := CheckReplayCoverage(nil, 1, 1, []models.RpcRecord{zigzagWithSeq}, bindings, nil, mocks, nil); err == nil {
		t.Fatal("带 SeqNo 的未绑定入口仍须返回 422")
	} else if evErr, ok := err.(*EventInjectionValidationError); !ok || !strings.HasPrefix(evErr.Message, "入口 #7 (ID:1371)") {
		t.Fatalf("预期前缀 '入口 #7 (ID:1371)'，实际 %v", err)
	}

	// 2. 显式 blindIDs 可跳过
	skipped, err := CheckReplayCoverage(nil, 1, 1, []models.RpcRecord{zigzagRec}, bindings, nil, mocks, []uint64{1371})
	if err != nil || !skipped[1371] {
		t.Fatalf("显式例外应放行: skipped=%v err=%v", skipped, err)
	}

	// 3. 纯 RPC 入口（无 SCGetActionResultA Mock）不误报
	if _, err := CheckReplayCoverage(nil, 1, 1, []models.RpcRecord{plainRec}, bindings, nil, mocks, nil); err != nil {
		t.Fatalf("纯 RPC 入口不应误报: %v", err)
	}

	// 4. 无适用的启用有状态 SCActionResultAvailableMsg 绑定时不误报
	disabled := b
	disabled.Enabled = false
	if _, err := CheckReplayCoverage(nil, 1, 1, []models.RpcRecord{zigzagRec}, []models.ContractEventBinding{disabled}, nil, mocks, nil); err != nil {
		t.Fatalf("无启用有状态绑定时不应误报: %v", err)
	}
	otherArch := b
	otherArch.SubscriberProcessID = models.Uint64Ptr(999)
	if _, err := CheckReplayCoverage(nil, 1, 1, []models.RpcRecord{zigzagRec}, []models.ContractEventBinding{otherArch}, nil, mocks, nil); err != nil {
		t.Fatalf("其他订阅进程的绑定不应误报: %v", err)
	}
}

func buildMockPairForCoverageTest(t *testing.T, svc, op string) ([]byte, []byte) {
	t.Helper()
	req, rsp, err := crosrpc.BuildSynthesizedMockPairFrames(svc, op, []byte{8, 1}, []byte{8, 0}, 0)
	if err != nil {
		t.Fatalf("BuildSynthesizedMockPairFrames failed: %v", err)
	}
	return req, rsp
}
