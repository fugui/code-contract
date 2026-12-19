package diff

import (
	"code-contract/internal/testutil"
	"code-contract/models"
	"context"
	"testing"
)

func TestEventEndpointRejectsAmbiguousTenants(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, _ := testutil.SeedDefaultPool(t, db, "ENDPOINT")
	ag := models.Agent{ProductID: tree.Product.ID, Name: "test-agt", Endpoint: "http://test-agent.invalid", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	ap := models.ArchProcess{ProductID: tree.Product.ID, Code: "WAL", Name: "WAL"}
	for _, obj := range []any{&ag, &ap} {
		if err := db.Create(obj).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i, ep := range []string{"tenant-a:9001", "tenant-b:9002"} {
		uid := uint32(1111 + i)
		p := models.Process{AgentID: ag.ID, ArchProcessID: ap.ID, CSGEndpoint: ep, ProbeStatus: models.ProbeStatusReady, ProbeDesiredState: models.ProbeDesiredStateArmed, ResolvedPID: uint32(42 + i), ResolvedUID: &uid}
		if err := db.Create(&p).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := NewReplayScheduler(db, nil)
	for _, ep := range []string{"tenant-b:9002", "tenant-c:9003", ""} {
		items := []models.GoldenSuiteItem{{EventInjectionSnapshots: []byte(`[{}]`)}}
		for _, blind := range []bool{false, true} {
			if blind {
				items = nil
			}
			_, err := findSuiteProcess(db, ag.ID, ap.ID, ep, items, blind)
			if (err == nil) != (ep == "tenant-b:9002") {
				t.Fatalf("黄金执行端点 %q 例外 %v 解析异常 %v", ep, blind, err)
			}
		}
		p, err := FindTargetProcessForEnv(db, ag.ID, ap.ID, ep)
		if err == nil {
			err = s.checkEventEndpoint(context.Background(), p, ep, true)
		}
		if ep == "tenant-b:9002" && (err != nil || p.CSGEndpoint != ep) {
			t.Fatalf("有效端点被拒 %v", err)
		}
		if ep != "tenant-b:9002" && err == nil {
			t.Errorf("请求端点 %q 命中 %q，UID=%d", ep, p.CSGEndpoint, *p.ResolvedUID)
		}
	}
}
