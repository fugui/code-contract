package handlers

import (
	"code-contract/internal/server/gitclient"
	"code-contract/internal/server/hub"
	"code-contract/models"
	"encoding/json"
	"testing"
)

func TestPipelineEventsAreScopedAndImmutable(t *testing.T) {
	b := &SSEBroker{core: hub.NewSSEBroker()}
	_, a := b.core.SubscribeForPool(7, 1, 12)
	_, other := b.core.SubscribeForPool(7, 1, 13)
	_, cross := b.core.SubscribeForPool(7, 2, 12)
	_, generic := b.core.SubscribeForUserAndProduct(7, 1)
	run := &models.ProtoPipelineRun{ID: 88, ProductID: 1, VersionID: 12, Status: "FAILED", CurrentStage: "PUBLISH", ErrorMessage: "编译失败示例"}
	rec := &models.ProtoPoolReconcileRun{ID: 15, Status: "COMPLETED", ErrorMessage: "阶段 ③ 收敛跳过异常继续"}
	pub := &models.ProtoPublishRun{ID: 21, Status: "COMPLETED", TotalBundles: 3, PublishedCount: 2, FailedCount: 1, ErrorMessage: "阶段 ④ 跳过 1 个编译失败的契约包"}
	progress := poolProgress(b, 1, 12)
	progress(gitclient.VersionRunResult{Pipeline: run, Reconcile: rec, Publish: pub})
	run.Status = "COMPLETED"
	run.ErrorMessage = "mutated"
	if len(a) != 3 || len(other)+len(cross)+len(generic) != 0 {
		t.Fatal("事件跨池", len(a), len(other), len(cross), len(generic))
	}
	events := map[string]map[string]any{}
	for range 3 {
		evt := <-a
		data, err := json.Marshal(evt.Data)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err = json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		events[evt.Event] = m
	}
	pipeEvt := events["proto_pipeline.progress"]
	if pipeEvt == nil || pipeEvt["status"] != "FAILED" || pipeEvt["error_message"] != "编译失败示例" || pipeEvt["message"] != "编译失败示例" {
		t.Fatalf("unexpected pipeline event: %+v", pipeEvt)
	}
	recEvt := events["proto_pool_reconcile.progress"]
	if recEvt == nil || recEvt["error_message"] != "阶段 ③ 收敛跳过异常继续" || recEvt["message"] != "阶段 ③ 收敛跳过异常继续" {
		t.Fatalf("unexpected reconcile event: %+v", recEvt)
	}
	pubEvt := events["proto_publish.progress"]
	if pubEvt == nil || pubEvt["error_message"] != "阶段 ④ 跳过 1 个编译失败的契约包" {
		t.Fatalf("unexpected publish event: %+v", pubEvt)
	}
	b.BroadcastEvent(SSEEvent{ProductID: 1, Event: "agent.lease_changed"})
	if len(a) != 1 || len(other) != 1 || len(cross) != 0 || len(generic) != 1 {
		t.Fatal("普通产品事件被误过滤")
	}
}
