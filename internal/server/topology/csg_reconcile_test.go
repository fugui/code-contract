package topology_test

import (
	"os"
	"testing"

	"code-contract/internal/server/topology"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/datatypes"
)

func TestReconcileLiveCSGWithSSOT_ThreeStates(t *testing.T) {
	if os.Getenv("TEST_DB_DSN") == "" {
		t.Skip("TEST_DB_DSN 未配置，跳过隔离数据库测试")
	}

	db := testutil.SetupContractDB(t)

	prod := models.PlatformArchElement{Identifier: "CSG_PROD", NameCn: "CSG产品", NameEn: "CSG_PROD", Type: models.ArchElemTypeProduct}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create product failed: %v", err)
	}

	agent := models.Agent{
		ProductID: prod.ID,
		Name:      "csg-test-agent",
		Endpoint:  "http://127.0.0.1:9991",
		Status:    models.AgentStatusOnline,
		Scope:     models.ScopeShared,
	}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("create agent failed: %v", err)
	}

	subsys := models.PlatformArchElement{Identifier: "CORE", NameCn: "Core", NameEn: "CORE", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	if err := db.Create(&subsys).Error; err != nil {
		t.Fatalf("create subsystem failed: %v", err)
	}
	group := models.PlatformArchElement{Identifier: "G1", NameCn: "G1", NameEn: "G1", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(subsys.ID)}
	if err := db.Create(&group).Error; err != nil {
		t.Fatalf("create group failed: %v", err)
	}
	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_CSG", Name: "CSG进程组"}
	if err := db.Create(&pgrp).Error; err != nil {
		t.Fatalf("create process group failed: %v", err)
	}

	apOrder := models.ArchProcess{
		ProductID:         prod.ID,
		GroupID:           models.Uint64Ptr(pgrp.ID),
		Code:              "order_svr",
		Name:              "OrderSvr",
		DefaultListenPort: 20001,
		DefaultCmdPattern: "order_svr",
	}
	apGhost := models.ArchProcess{
		ProductID:         prod.ID,
		GroupID:           models.Uint64Ptr(pgrp.ID),
		Code:              "ghost_svr",
		Name:              "GhostSvr",
		DefaultListenPort: 20002,
		DefaultCmdPattern: "ghost_svr",
	}
	if err := db.Create(&apOrder).Error; err != nil {
		t.Fatalf("create apOrder failed: %v", err)
	}
	if err := db.Create(&apGhost).Error; err != nil {
		t.Fatalf("create apGhost failed: %v", err)
	}

	if err := db.Create(&models.Process{
		AgentID:             agent.ID,
		ArchProcessID:       apOrder.ID,
		EffectiveListenPort: 20001,
		ExtraDownstreams:    datatypes.JSON("[]"),
	}).Error; err != nil {
		t.Fatalf("create proc order failed: %v", err)
	}
	if err := db.Create(&models.Process{
		AgentID:             agent.ID,
		ArchProcessID:       apGhost.ID,
		EffectiveListenPort: 20002,
		ExtraDownstreams:    datatypes.JSON("[]"),
	}).Error; err != nil {
		t.Fatalf("create proc ghost failed: %v", err)
	}

	modOrder := models.PlatformArchElement{Identifier: "M_ORDER", NameCn: "OrderMod", NameEn: "OrderMod", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(group.ID)}
	modGhost := models.PlatformArchElement{Identifier: "M_GHOST", NameCn: "GhostMod", NameEn: "GhostMod", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(group.ID)}
	if err := db.Create(&modOrder).Error; err != nil {
		t.Fatalf("create modOrder failed: %v", err)
	}
	if err := db.Create(&modGhost).Error; err != nil {
		t.Fatalf("create modGhost failed: %v", err)
	}
	if _, err := models.EnsureArchProfile(db, prod.ID, modOrder, 0); err != nil {
		t.Fatalf("EnsureArchProfile modOrder failed: %v", err)
	}
	if _, err := models.EnsureArchProfile(db, prod.ID, modGhost, 0); err != nil {
		t.Fatalf("EnsureArchProfile modGhost failed: %v", err)
	}

	if err := db.Create(&models.ModuleProcessBinding{ProductID: prod.ID, ModuleElementID: modOrder.ID, ArchProcessID: apOrder.ID, BindingSource: models.BindingSourceManual}).Error; err != nil {
		t.Fatalf("bind modOrder failed: %v", err)
	}
	if err := db.Create(&models.ModuleProcessBinding{ProductID: prod.ID, ModuleElementID: modGhost.ID, ArchProcessID: apGhost.ID, BindingSource: models.BindingSourceManual}).Error; err != nil {
		t.Fatalf("bind modGhost failed: %v", err)
	}

	svcOrder := models.ModuleService{
		ProductID:        prod.ID,
		ModuleElementID:  models.UintPtr(modOrder.ID),
		ServiceName:      "OrderService-0",
		ProtoServiceName: "order.v1.OrderService",
		DiffIgnorePaths:  datatypes.JSON("[]"),
	}
	svcGhost := models.ModuleService{
		ProductID:       prod.ID,
		ModuleElementID: models.UintPtr(modGhost.ID),
		ServiceName:     "GhostService-GhostService",
		DiffIgnorePaths: datatypes.JSON("[]"),
	}
	if err := db.Create(&svcOrder).Error; err != nil {
		t.Fatalf("create svcOrder failed: %v", err)
	}
	if err := db.Create(&svcGhost).Error; err != nil {
		t.Fatalf("create svcGhost failed: %v", err)
	}

	if err := db.Create(&models.ModuleDependency{
		ProductID:         prod.ID,
		ConsumerElementID: modGhost.ID,
		ServiceID:         &svcOrder.ID,
	}).Error; err != nil {
		t.Fatalf("create declared dep failed: %v", err)
	}

	liveReport := &agentproto.CSGTopologyReport{
		DiscoveryMode: "CROSTCP_RPCMON",
		Services: []agentproto.CSGServiceInfo{
			{
				ServiceName: "OrderService-0-12001",
				Addr:        "tcp://ipv4:127.0.0.1:20001",
				Transport:   "TCP",
				HostIP:      "127.0.0.1",
				Port:        20001,
				ServerPID:   12001,
				ServerProc:  "order_svr",
				IsLocal:     true,
			},
			{
				ServiceName: "PayService-PayService",
				Addr:        "tcp://ipv4:127.0.0.1:20003",
				Transport:   "TCP",
				HostIP:      "127.0.0.1",
				Port:        20003,
				ServerPID:   12003,
				ServerProc:  "pay_svr",
				IsLocal:     true,
			},
			{
				ServiceName: "RemoteLDCSvc-RemoteLDCSvc",
				Addr:        "tcp://ipv4:10.1.126.150:20099",
				Transport:   "TCP",
				HostIP:      "10.1.126.150",
				Port:        20099,
				ServerPID:   90099,
				ServerProc:  "remote_ldc_svr",
				IsLocal:     false,
				IsRemoteLDC: true,
			},
		},
		Subscriptions: []agentproto.CSGSubscription{
			{
				ClientPID:   12099,
				ClientProc:  "gateway_cli",
				ClientAddr:  "127.0.0.1",
				ServiceName: "OrderService-0",
				IsLocal:     true,
			},
		},
	}

	reconciled, err := topology.ReconcileLiveCSGWithSSOT(db, agent.ID, liveReport)
	if err != nil {
		t.Fatalf("ReconcileLiveCSGWithSSOT failed: %v", err)
	}

	if reconciled.Summary.LiveServiceCount != 2 || reconciled.Summary.MatchedCount != 1 || reconciled.Summary.UndeclaredCount != 1 || reconciled.Summary.MissingInLiveCount != 1 || reconciled.Summary.LiveSubCount != 1 {
		t.Fatalf("unexpected service summary counts: %+v", reconciled.Summary)
	}

	statesBySvc := make(map[string]topology.ReconciledCSGService)
	for _, s := range reconciled.Services {
		statesBySvc[s.ServiceName] = s
	}
	if item, ok := statesBySvc["OrderService-0-12001"]; !ok || item.State != topology.CSGReconcileMatched || item.SSOTServiceID == nil || *item.SSOTServiceID != svcOrder.ID || item.SSOTProtoSvc != "order.v1.OrderService" || item.SSOTModuleName != "OrderMod" {
		t.Fatalf("expected OrderService MATCHED with proto/module meta, got %+v", item)
	}
	if item, ok := statesBySvc["PayService-PayService"]; !ok || item.State != topology.CSGReconcileUndeclared || item.SSOTServiceID != nil {
		t.Fatalf("expected PayService UNDECLARED_IN_SSOT, got %+v", item)
	}
	if item, ok := statesBySvc["GhostService-GhostService"]; !ok || item.State != topology.CSGReconcileMissingInLive || item.SSOTServiceID == nil || *item.SSOTServiceID != svcGhost.ID || item.SSOTModuleName != "GhostMod" || item.ExpectedPort != 20002 {
		t.Fatalf("expected GhostService MISSING_IN_LIVE with module/expected_port, got %+v", item)
	}

	if len(reconciled.Subscriptions) != 2 {
		t.Fatalf("expected 2 reconciled subscriptions (1 UNDECLARED + 1 MISSING_IN_LIVE), got %+v", reconciled.Subscriptions)
	}
}

func TestReconcileLiveCSGWithSSOT_MeshServiceZeroTCPListenPort(t *testing.T) {
	if os.Getenv("TEST_DB_DSN") == "" {
		t.Skip("TEST_DB_DSN 未配置，跳过隔离数据库测试")
	}

	db := testutil.SetupContractDB(t)

	prod := models.PlatformArchElement{Identifier: "MESH_PROD", NameCn: "Mesh产品", NameEn: "MESH_PROD", Type: models.ArchElemTypeProduct}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create product failed: %v", err)
	}
	agent := models.Agent{
		ProductID: prod.ID,
		Name:      "csg-mesh-agent",
		Endpoint:  "http://127.0.0.1:9992",
		Status:    models.AgentStatusOnline,
		Scope:     models.ScopeShared,
	}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("create agent failed: %v", err)
	}
	subsys := models.PlatformArchElement{Identifier: "MESH_SUB", NameCn: "MeshSub", NameEn: "MESH_SUB", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	if err := db.Create(&subsys).Error; err != nil {
		t.Fatalf("create subsystem failed: %v", err)
	}
	modMesh := models.PlatformArchElement{Identifier: "MOD_MESH", NameCn: "MeshMod", NameEn: "MOD_MESH", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(subsys.ID)}
	modTCP := models.PlatformArchElement{Identifier: "MOD_TCP", NameCn: "TcpMod", NameEn: "MOD_TCP", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(subsys.ID)}
	if err := db.Create(&modMesh).Error; err != nil {
		t.Fatalf("create modMesh failed: %v", err)
	}
	if err := db.Create(&modTCP).Error; err != nil {
		t.Fatalf("create modTCP failed: %v", err)
	}
	_, _ = models.EnsureArchProfile(db, prod.ID, modMesh, 0)
	_, _ = models.EnsureArchProfile(db, prod.ID, modTCP, 0)

	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_MESH", Name: "Mesh进程组"}
	if err := db.Create(&pgrp).Error; err != nil {
		t.Fatalf("create pgrp failed: %v", err)
	}
	apMesh := models.ArchProcess{
		ProductID:         prod.ID,
		GroupID:           models.Uint64Ptr(pgrp.ID),
		Code:              "mesh_only_svr",
		Name:              "MeshOnlySvr",
		DefaultListenPort: 0,
		DefaultCmdPattern: "mesh_only_svr",
	}
	apTCP := models.ArchProcess{
		ProductID:         prod.ID,
		GroupID:           models.Uint64Ptr(pgrp.ID),
		Code:              "tcp_svr",
		Name:              "TcpSvr",
		DefaultListenPort: 18080,
		DefaultCmdPattern: "tcp_svr",
	}
	if err := db.Create(&apMesh).Error; err != nil {
		t.Fatalf("create apMesh failed: %v", err)
	}
	if err := db.Create(&apTCP).Error; err != nil {
		t.Fatalf("create apTCP failed: %v", err)
	}
	if err := db.Create(&models.Process{
		AgentID:             agent.ID,
		ArchProcessID:       apMesh.ID,
		EffectiveListenPort: 0,
		ExtraDownstreams:    datatypes.JSON("[]"),
	}).Error; err != nil {
		t.Fatalf("create mountMesh failed: %v", err)
	}
	if err := db.Create(&models.Process{
		AgentID:             agent.ID,
		ArchProcessID:       apTCP.ID,
		EffectiveListenPort: 18080,
		ExtraDownstreams:    datatypes.JSON("[]"),
	}).Error; err != nil {
		t.Fatalf("create mountTCP failed: %v", err)
	}

	if err := db.Create(&models.ModuleProcessBinding{ProductID: prod.ID, ModuleElementID: modMesh.ID, ArchProcessID: apMesh.ID, BindingSource: models.BindingSourceManual}).Error; err != nil {
		t.Fatalf("bind modMesh failed: %v", err)
	}
	if err := db.Create(&models.ModuleProcessBinding{ProductID: prod.ID, ModuleElementID: modTCP.ID, ArchProcessID: apTCP.ID, BindingSource: models.BindingSourceManual}).Error; err != nil {
		t.Fatalf("bind modTCP failed: %v", err)
	}

	svcMesh := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(modMesh.ID), ServiceName: "MeshOnlySvc-MeshOnlySvc", DiffIgnorePaths: datatypes.JSON("[]")}
	svcTCP := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(modTCP.ID), ServiceName: "TcpSvc-TcpSvc", DiffIgnorePaths: datatypes.JSON("[]")}
	if err := db.Create(&svcMesh).Error; err != nil {
		t.Fatalf("create svcMesh failed: %v", err)
	}
	if err := db.Create(&svcTCP).Error; err != nil {
		t.Fatalf("create svcTCP failed: %v", err)
	}

	reconciled, err := topology.ReconcileLiveCSGWithSSOT(db, agent.ID, &agentproto.CSGTopologyReport{
		DiscoveryMode: "CROSMESH_RPCMON",
		Services: []agentproto.CSGServiceInfo{
			{
				ServiceName: "MeshOnlySvc-MeshOnlySvc",
				Addr:        "dophi_mesh://ipv4:10.29.92.80:16000",
				Transport:   "MESH",
				HostIP:      "10.29.92.80",
				Port:        16000,
				ServerPID:   7701,
				ServerProc:  "mesh_only_svr",
				IsLocal:     true,
			},
			{
				ServiceName: "TcpSvc-TcpSvc",
				Addr:        "tcp://ipv4:10.29.92.80:18080",
				Transport:   "TCP",
				HostIP:      "10.29.92.80",
				Port:        18080,
				ServerPID:   7702,
				ServerProc:  "tcp_svr",
				IsLocal:     true,
			},
		},
	})
	if err != nil {
		t.Fatalf("ReconcileLiveCSGWithSSOT failed: %v", err)
	}
	if reconciled.Summary.MatchedCount != 2 || reconciled.Summary.UndeclaredCount != 0 || reconciled.Summary.MissingInLiveCount != 0 {
		t.Fatalf("expected 2 MATCHED services (MESH + TCP), got summary=%+v", reconciled.Summary)
	}

	var mountMesh models.Process
	if err := db.Where("agent_id = ? AND arch_process_id = ?", agent.ID, apMesh.ID).First(&mountMesh).Error; err != nil {
		t.Fatalf("find mountMesh failed: %v", err)
	}
	if apMesh.DefaultListenPort != 0 || mountMesh.EffectiveListenPort != 0 {
		t.Fatalf("expected MESH listen port 0, got ap=%d mount=%d", apMesh.DefaultListenPort, mountMesh.EffectiveListenPort)
	}
	if apTCP.DefaultListenPort != 18080 {
		t.Fatalf("expected TCP ArchProcess DefaultListenPort=18080, got %d", apTCP.DefaultListenPort)
	}
}
