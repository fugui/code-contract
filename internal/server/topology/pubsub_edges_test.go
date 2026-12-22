package topology

import (
	"context"
	"testing"
	"time"

	"code-contract/internal/testutil"
	"code-contract/models"
)

func TestBuildPubSubTopologyEdges_ProcessAndModuleMapping(t *testing.T) {
	db := testutil.SetupContractDB(t)
	ctx := context.Background()

	prod := models.PlatformArchElement{Identifier: "PROD_PS_TOPO", NameCn: "PubSub拓扑", NameEn: "PROD_PS_TOPO", Type: models.ArchElemTypeProduct}
	mustCreate(t, db, &prod)
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_PS", "主子系统", nil, nil)
	modPub := models.PlatformArchElement{Identifier: "MOD_PS_PUB", NameCn: "SC模块", NameEn: "MOD_PS_PUB", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID)}
	modSub := models.PlatformArchElement{Identifier: "MOD_PS_SUB", NameCn: "WAL模块", NameEn: "MOD_PS_SUB", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID)}
	mustCreate(t, db, &modPub)
	mustCreate(t, db, &modSub)

	apPub := models.ArchProcess{ProductID: prod.ID, Code: "SC_PROC", Name: "SC进程"}
	apSub := models.ArchProcess{ProductID: prod.ID, Code: "WAL_PROC", Name: "WAL进程"}
	mustCreate(t, db, &apPub)
	mustCreate(t, db, &apSub)

	mustCreate(t, db, &models.ModuleProcessBinding{ProductID: prod.ID, ModuleElementID: modPub.ID, ArchProcessID: apPub.ID})
	mustCreate(t, db, &models.ModuleProcessBinding{ProductID: prod.ID, ModuleElementID: modSub.ID, ArchProcessID: apSub.ID})

	binding := models.ContractEventBinding{
		ProductID:           prod.ID,
		Topic:               models.DefaultTopicMSCParaEvent,
		CorrelationField:    "actionId",
		CorrelationOffset:   models.IntPtr(8),
		PayloadSchema:       models.DefaultActionResultSchema,
		PublisherProcessID:  &apPub.ID,
		SubscriberProcessID: &apSub.ID,
		EntryOperation:      "WALGetResultPeriodicScanA",
		Stateful:            true,
		Enabled:             true,
	}
	mustCreate(t, db, &binding)

	mustCreate(t, db, &models.ContractEventRecord{
		OccurredAt:    time.Now().UTC(),
		ProductID:     prod.ID,
		SessionID:     1,
		Topic:         models.DefaultTopicMSCParaEvent,
		Side:          models.EventSidePub,
		PayloadBytes:  make([]byte, 16),
		PayloadSHA256: "sha-topo-1",
		BindingID:     &binding.ID,
	})

	resp, err := BuildPubSubTopologyEdges(ctx, db, prod.ID)
	if err != nil {
		t.Fatalf("BuildPubSubTopologyEdges failed: %v", err)
	}
	if len(resp.Edges) != 1 {
		t.Fatalf("expected 1 pubsub edge, got %d", len(resp.Edges))
	}
	edge := resp.Edges[0]
	if edge.PublisherProcessID != apPub.ID || edge.SubscriberProcessID != apSub.ID {
		t.Fatalf("unexpected process endpoints: %+v", edge)
	}
	if len(edge.PublisherModuleIDs) != 1 || edge.PublisherModuleIDs[0] != modPub.ID {
		t.Fatalf("unexpected publisher module IDs: %+v", edge.PublisherModuleIDs)
	}
	if len(edge.SubscriberModuleIDs) != 1 || edge.SubscriberModuleIDs[0] != modSub.ID {
		t.Fatalf("unexpected subscriber module IDs: %+v", edge.SubscriberModuleIDs)
	}
	if edge.ObservedEventCount != 1 {
		t.Fatalf("expected observed_event_count=1, got %d", edge.ObservedEventCount)
	}
}
