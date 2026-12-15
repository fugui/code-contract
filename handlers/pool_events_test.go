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
	run := &models.ProtoPipelineRun{ID: 88, ProductID: 1, VersionID: 12, Status: "RUNNING"}
	progress := poolProgress(b, 1, 12)
	progress(gitclient.VersionRunResult{Pipeline: run})
	run.Status = "COMPLETED"
	if len(a) != 1 || len(other)+len(cross)+len(generic) != 0 {
		t.Fatal("事件跨池", len(a), len(other), len(cross), len(generic))
	}
	evt := <-a
	data, err := json.Marshal(evt.Data)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Product uint   `json:"product_id"`
		Version uint   `json:"version_id"`
		Run     uint64 `json:"pipeline_run_id"`
		Status  string `json:"status"`
	}
	if err = json.Unmarshal(data, &decoded); err != nil || evt.Event != "proto_pipeline.progress" || decoded.Product != 1 || decoded.Version != 12 || decoded.Run != 88 || decoded.Status != "RUNNING" {
		t.Fatal(string(data), err)
	}
	b.BroadcastEvent(SSEEvent{ProductID: 1, Event: "agent.lease_changed"})
	if len(a) != 1 || len(other) != 1 || len(cross) != 0 || len(generic) != 1 {
		t.Fatal("普通产品事件被误过滤")
	}
}
