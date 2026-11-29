package handlers

import (
	"testing"
	"time"
)

func TestSSEBroker_RpcRecordEventNames(t *testing.T) {
	broker := &SSEBroker{}
	subID, ch := broker.Subscribe()
	defer broker.Unsubscribe(subID)

	broker.BroadcastPreview(101, 202, "INGRESS", 303, "demo.order.OrderService", "CreateOrder", 1700000000)
	select {
	case evt := <-ch:
		if evt.Event != "rpc_record.preview" {
			t.Fatalf("BroadcastPreview event = %q, want rpc_record.preview", evt.Event)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for rpc_record.preview event")
	}

	broker.BroadcastPersisted(101, 404, 303, "UNARY", 1200, 0, "DECODED")
	select {
	case evt := <-ch:
		if evt.Event != "rpc_record.persisted" {
			t.Fatalf("BroadcastPersisted event = %q, want rpc_record.persisted", evt.Event)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for rpc_record.persisted event")
	}
}
