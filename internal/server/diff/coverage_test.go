package diff

import (
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"testing"
)

func TestStatefulCoverage(t *testing.T) {
	b := models.DefaultContractEventBindingTemplates()[0]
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
