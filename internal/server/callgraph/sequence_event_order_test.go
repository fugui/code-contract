package callgraph

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"code-contract/models"
)

func TestMergeEventStepsIntoSequence(t *testing.T) {
	base := int64(1_700_000_000_000_000_000)

	makeRPC := func(id string) SequenceStepDTO {
		return SequenceStepDTO{
			StepKind: "RPC",
			Record:   RpcRecordSummary{ID: id, Operation: "op_" + id},
		}
	}
	makeEvent := func(id string, ns int64, offsetUs int64) SequenceStepDTO {
		return SequenceStepDTO{
			StepKind: "CONTRACT_EVENT",
			Record:   RpcRecordSummary{ID: "event:" + id, Operation: "MSC_PARA_EVENT"},
			Event:    &CallChainEventNodeDTO{ID: id, OccurredAtNs: ns},
			OffsetUs: offsetUs,
		}
	}

	// 场景 1：事件晚于全部 RPC 时排在末尾并连续重编 StepIndex
	t.Run("event_after_all_rpcs", func(t *testing.T) {
		rpcs := []SequenceStepDTO{makeRPC("1"), makeRPC("2")}
		rpcNs := []int64{base + 1_000_000, base + 5_000_000}
		evs := []SequenceStepDTO{
			makeEvent("e2", base+20_000_000, 19_000),
			makeEvent("e1", base+10_000_000, 9_000),
		}
		got := mergeEventStepsIntoSequence(rpcs, rpcNs, evs)
		wantIDs := []string{"1", "2", "event:e1", "event:e2"}
		if len(got) != len(wantIDs) {
			t.Fatalf("len=%d, want %d", len(got), len(wantIDs))
		}
		for i, want := range wantIDs {
			if got[i].Record.ID != want {
				t.Errorf("idx %d: got ID %s, want %s", i, got[i].Record.ID, want)
			}
			if got[i].StepIndex != i+1 {
				t.Errorf("idx %d: got StepIndex %d, want %d", i, got[i].StepIndex, i+1)
			}
		}
	})

	// 场景 2：多条事件早于根调用时插在最前并保留发生时间序
	t.Run("events_before_root", func(t *testing.T) {
		rpcs := []SequenceStepDTO{makeRPC("1"), makeRPC("2")}
		rpcNs := []int64{base + 10_000_000, base + 20_000_000}
		evs := []SequenceStepDTO{
			makeEvent("e_late_early", base+5_000_000, 0),
			makeEvent("e_earliest", base+1_000_000, 0),
		}
		got := mergeEventStepsIntoSequence(rpcs, rpcNs, evs)
		wantIDs := []string{"event:e_earliest", "event:e_late_early", "1", "2"}
		if len(got) != len(wantIDs) {
			t.Fatalf("len=%d, want %d", len(got), len(wantIDs))
		}
		for i, want := range wantIDs {
			if got[i].Record.ID != want || got[i].StepIndex != i+1 {
				t.Errorf("idx %d: got (%s, S%d), want (%s, S%d)", i, got[i].Record.ID, got[i].StepIndex, want, i+1)
			}
		}
	})

	// 场景 3：并发子树时钟交叉时 RPC 严格保持 DFS 因果序不变，事件按时间插入
	t.Run("concurrent_subtree_preserves_dfs_order", func(t *testing.T) {
		// DFS 序：Root -> B -> D -> C；实际时间戳 C (3ms) 早于 D (8ms)
		rpcs := []SequenceStepDTO{makeRPC("root"), makeRPC("B"), makeRPC("D"), makeRPC("C")}
		rpcNs := []int64{base, base + 2_000_000, base + 8_000_000, base + 3_000_000}
		evs := []SequenceStepDTO{
			makeEvent("e_mid", base+5_000_000, 5_000),
		}
		got := mergeEventStepsIntoSequence(rpcs, rpcNs, evs)
		var rpcOrder []string
		for _, s := range got {
			if s.StepKind == "RPC" {
				rpcOrder = append(rpcOrder, s.Record.ID)
			}
		}
		wantRPC := []string{"root", "B", "D", "C"}
		if strings.Join(rpcOrder, ",") != strings.Join(wantRPC, ",") {
			t.Fatalf("RPC order mutated: got %v, want %v", rpcOrder, wantRPC)
		}
		// 最后一个 <= 5ms 的 RPC 是 C (index 3)，事件应紧跟 C 之后
		if got[len(got)-1].Record.ID != "event:e_mid" {
			t.Fatalf("expected event:e_mid after C, got sequence: %+v", got)
		}
	})
}

func TestPopulateEventWindowMeta(t *testing.T) {
	rootStart := int64(1_700_000_000_000_000_000)
	rootEnd := rootStart + int64(10*time.Second)

	t.Run("in_window", func(t *testing.T) {
		var dto CallChainEventNodeDTO
		populateEventWindowMeta(&dto, rootStart+int64(2*time.Second), rootStart, rootEnd, "CORRELATION_MATCH")
		if dto.WindowStatus != EventWindowInWindow {
			t.Fatalf("got status %s, want %s", dto.WindowStatus, EventWindowInWindow)
		}
		if dto.RelativeOffsetUs == nil || *dto.RelativeOffsetUs != 2_000_000 {
			t.Fatalf("got RelativeOffsetUs=%v, want 2000000", dto.RelativeOffsetUs)
		}
		if dto.WindowWarning != "" {
			t.Fatalf("unexpected warning: %s", dto.WindowWarning)
		}
	})

	t.Run("before_root_with_warning", func(t *testing.T) {
		var dto CallChainEventNodeDTO
		populateEventWindowMeta(&dto, rootStart-int64(6*time.Minute), rootStart, rootEnd, "CORRELATION_MATCH")
		if dto.WindowStatus != EventWindowBeforeRoot {
			t.Fatalf("got status %s, want %s", dto.WindowStatus, EventWindowBeforeRoot)
		}
		if dto.RelativeOffsetUs == nil || *dto.RelativeOffsetUs != -360_000_000 {
			t.Fatalf("got RelativeOffsetUs=%v, want -360000000", dto.RelativeOffsetUs)
		}
		if dto.WindowDeltaUs == nil || *dto.WindowDeltaUs != 360_000_000 {
			t.Fatalf("got WindowDeltaUs=%v, want 360000000", dto.WindowDeltaUs)
		}
		if dto.WindowWarning == "" {
			t.Fatalf("expected warning for event before soft window")
		}
	})

	t.Run("after_chain_soft_warning", func(t *testing.T) {
		var dto CallChainEventNodeDTO
		populateEventWindowMeta(&dto, rootEnd+int64(12*time.Minute), rootStart, rootEnd, "CORRELATION_MATCH")
		if dto.WindowStatus != EventWindowAfterChain {
			t.Fatalf("got status %s, want %s", dto.WindowStatus, EventWindowAfterChain)
		}
		if dto.WindowDeltaUs == nil || *dto.WindowDeltaUs != 720_000_000 {
			t.Fatalf("got WindowDeltaUs=%v, want 720000000", dto.WindowDeltaUs)
		}
		if dto.WindowWarning == "" {
			t.Fatalf("expected warning for event after soft window")
		}
	})

	t.Run("after_chain_within_soft_window_no_warning", func(t *testing.T) {
		var dto CallChainEventNodeDTO
		populateEventWindowMeta(&dto, rootEnd+int64(2*time.Minute), rootStart, rootEnd, "CORRELATION_MATCH")
		if dto.WindowStatus != EventWindowAfterChain {
			t.Fatalf("got status %s, want %s", dto.WindowStatus, EventWindowAfterChain)
		}
		if dto.WindowWarning != "" {
			t.Fatalf("unexpected warning within soft window: %s", dto.WindowWarning)
		}
	})
}

func TestMatchSessionEventsToTrees_SameRoleNearestAndDualRole(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0).UTC()
	rspLat := int64(5000)

	makeRec := func(id uint64, op string, captured time.Time, payload string) *models.RpcRecord {
		rspNs := captured.UnixNano() + rspLat*1000
		return &models.RpcRecord{
			ID:              id,
			Operation:       op,
			Direction:       models.RpcDirIngress,
			ReqCapturedAtNs: captured.UnixNano(),
			RspCapturedAtNs: &rspNs,
			LatencyUs:       &rspLat,
			PayloadJSON:     []byte(payload),
		}
	}
	makeGroup := func(root *models.RpcRecord) CallChainGroupDTO {
		return CallChainGroupDTO{
			RootRecordID: "root",
			Root:         CallChainNodeDTO{Record: RpcRecordSummary{ID: jsonIntStr(root.ID), Operation: root.Operation}},
		}
	}

	// 场景 1：Producer + Consumer 双角色（343 产出 + 350 消费）同时保留挂接
	t.Run("dual_role_both_attached", func(t *testing.T) {
		rProd := makeRec(343, "WALRequestPeriodicScanA", t0, `{"rsp":{"actionids":[1000113]}}`)
		rCons := makeRec(350, "WALGetResultPeriodicScanA", t0.Add(2*time.Second), `{"req":{"actionId":1000113}}`)
		recByID := map[uint64]*models.RpcRecord{343: rProd, 350: rCons}
		groups := []CallChainGroupDTO{makeGroup(rProd), makeGroup(rCons)}
		corr, _ := json.Marshal(map[string]any{"actionId": 1000113})
		ev := models.ContractEventRecord{
			ID: 901, OccurredAt: t0.Add(1 * time.Second), Topic: "MSC_PARA_EVENT", Side: models.EventSidePub, Correlation: corr,
		}
		got := matchSessionEventsToTrees([]models.ContractEventRecord{ev}, nil, nil, nil, groups, recByID)
		if len(got[0]) != 1 || len(got[1]) != 1 {
			t.Fatalf("expected both producer and consumer trees attached, got prod=%d cons=%d", len(got[0]), len(got[1]))
		}
	})

	// 场景 2：同角色撞号（两条 Producer 链相隔 20 分钟），仅归属窗内的后者
	t.Run("same_role_collision_prefers_in_window", func(t *testing.T) {
		rOld := makeRec(101, "WALRequestPeriodicScanA", t0, `{"rsp":{"actionids":[1000200]}}`)
		rNew := makeRec(102, "WALRequestPeriodicScanA", t0.Add(20*time.Minute), `{"rsp":{"actionids":[1000200]}}`)
		recByID := map[uint64]*models.RpcRecord{101: rOld, 102: rNew}
		groups := []CallChainGroupDTO{makeGroup(rOld), makeGroup(rNew)}
		corr, _ := json.Marshal(map[string]any{"actionId": 1000200})
		ev := models.ContractEventRecord{
			ID: 902, OccurredAt: t0.Add(20*time.Minute + 3*time.Second), Topic: "MSC_PARA_EVENT", Side: models.EventSidePub, Correlation: corr,
		}
		got := matchSessionEventsToTrees([]models.ContractEventRecord{ev}, nil, nil, nil, groups, recByID)
		if len(got[0]) != 0 || len(got[1]) != 1 {
			t.Fatalf("expected only newer tree attached, got old=%d new=%d", len(got[0]), len(got[1]))
		}
	})

	// 场景 3：单链超宽松阈值（15 分钟后到达）不丢弃，但产生 WindowWarning
	t.Run("single_tree_over_soft_window_warns", func(t *testing.T) {
		rProd := makeRec(201, "WALRequestPeriodicScanA", t0, `{"rsp":{"actionids":[1000300]}}`)
		recByID := map[uint64]*models.RpcRecord{201: rProd}
		groups := []CallChainGroupDTO{makeGroup(rProd)}
		corr, _ := json.Marshal(map[string]any{"actionId": 1000300})
		ev := models.ContractEventRecord{
			ID: 903, OccurredAt: t0.Add(15 * time.Minute), Topic: "MSC_PARA_EVENT", Side: models.EventSidePub, Correlation: corr,
		}
		got := matchSessionEventsToTrees([]models.ContractEventRecord{ev}, nil, nil, nil, groups, recByID)
		if len(got[0]) != 1 {
			t.Fatalf("expected event retained, got %d", len(got[0]))
		}
		if got[0][0].dto.WindowStatus != EventWindowAfterChain || got[0][0].dto.WindowWarning == "" {
			t.Fatalf("expected AFTER_CHAIN with warning, got %+v", got[0][0].dto)
		}
	})

	// 场景 4：命中 TEMPORAL_BINDING 时与泳道口径统一
	t.Run("temporal_binding_unified", func(t *testing.T) {
		rEntry := makeRec(301, "WALGetResultPeriodicScanA", t0, `{}`)
		recByID := map[uint64]*models.RpcRecord{301: rEntry}
		groups := []CallChainGroupDTO{makeGroup(rEntry)}
		bindingID := uint64(1)
		bindings := []models.ContractEventBinding{
			{ID: bindingID, Topic: "MSC_PARA_EVENT", EntryOperation: "WALGetResultPeriodicScanA", Enabled: true},
		}
		ev := models.ContractEventRecord{
			ID: 904, OccurredAt: t0.Add(2 * time.Second), Topic: "MSC_PARA_EVENT", Side: models.EventSidePub, BindingID: &bindingID,
		}
		got := matchSessionEventsToTrees([]models.ContractEventRecord{ev}, bindings, nil, nil, groups, recByID)
		if len(got[0]) != 1 || got[0][0].linkReason != "TEMPORAL_BINDING" {
			t.Fatalf("expected TEMPORAL_BINDING match, got %+v", got[0])
		}
	})
}

func jsonIntStr(v uint64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
