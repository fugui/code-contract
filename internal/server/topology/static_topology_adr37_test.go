package topology

import (
	"errors"
	"strings"
	"testing"

	"code-contract/models"
)

func TestCreateProcessAndCompileDownstreams_MultiTenantCSGIsolation_ADR37(t *testing.T) {
	db := setupIsolatedTopologyDB(t)
	prod := seedTestProduct(t, db, "PROD_M62")
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_M62", "多租户核心域", nil, nil)
	grp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PG_M62", Name: "多租户组"}
	if err := db.Create(&grp).Error; err != nil {
		t.Fatalf("create ArchProcessGroup: %v", err)
	}

	apCaller := models.ArchProcess{ProductID: prod.ID, GroupID: &grp.ID, Code: "GatewayProc", Name: "网关进程", DefaultListenPort: 10010, DefaultCmdPattern: "GatewayProc"}
	apProvider := models.ArchProcess{ProductID: prod.ID, GroupID: &grp.ID, Code: "BizProc", Name: "业务进程", DefaultListenPort: 10053, DefaultCmdPattern: "BizProc"}
	if err := db.Create(&apCaller).Error; err != nil {
		t.Fatalf("create apCaller: %v", err)
	}
	if err := db.Create(&apProvider).Error; err != nil {
		t.Fatalf("create apProvider: %v", err)
	}

	modCaller := seedTestModule(t, db, prod.ID, sub.ID, "MOD_GW", "网关模块", testModuleOpts{ArchProcessID: &apCaller.ID})
	modProv := seedTestModule(t, db, prod.ID, sub.ID, "MOD_BIZ", "业务模块", testModuleOpts{ArchProcessID: &apProvider.ID})

	svc, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modProv.ID),
		ServiceName: "biz.v1.OrderSvc",
		OperatorID:  1,
	})
	if err != nil {
		t.Fatalf("CreateModuleService failed: %v", err)
	}
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(modCaller.ID),
		ServiceID:        &svc.ID,
		OperatorID:       1,
	}); err != nil {
		t.Fatalf("CreateModuleDependency failed: %v", err)
	}

	agent := models.Agent{
		ProductID: prod.ID, Name: "host-a", Endpoint: "http://198.51.100.10:9091",
		Scope: models.ScopeShared, Status: models.AgentStatusOnline,
	}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("create agent: %v", err)
	}

	epRoot := "198.51.100.10:31800"
	epTenantA := "198.51.100.10:31806"

	// 同机双租户挂载同一 ArchProcess 并验证跨租户复用 10053 不冲突
	pRootProv, err := CreateProcess(db, ProcessInput{
		AgentID:       agent.ID,
		CSGEndpoint:   epRoot,
		ArchProcessID: apProvider.ID,
		ListenPort:    10053,
		ListenIP:      "198.51.100.10",
		OperatorID:    1,
	})
	if err != nil {
		t.Fatalf("CreateProcess root provider failed: %v", err)
	}
	pTenantAProv, err := CreateProcess(db, ProcessInput{
		AgentID:       agent.ID,
		CSGEndpoint:   epTenantA,
		ArchProcessID: apProvider.ID,
		ListenPort:    17278,
		ListenIP:      "198.51.100.22",
		OperatorID:    1,
	})
	if err != nil {
		t.Fatalf("CreateProcess tenantA provider failed: %v", err)
	}
	// tenantA 调用方端口也复用 root 某端口不冲突
	pTenantACaller, err := CreateProcess(db, ProcessInput{
		AgentID:       agent.ID,
		CSGEndpoint:   epTenantA,
		ArchProcessID: apCaller.ID,
		ListenPort:    17100,
		ListenIP:      "198.51.100.22",
		OperatorID:    1,
	})
	if err != nil {
		t.Fatalf("CreateProcess tenantA caller failed: %v", err)
	}

	// 同环境同 ArchProcess 重复挂载被拦截
	if _, dupErr := CreateProcess(db, ProcessInput{
		AgentID:       agent.ID,
		CSGEndpoint:   epTenantA,
		ArchProcessID: apProvider.ID,
		ListenPort:    17279,
		OperatorID:    1,
	}); !errors.Is(dupErr, ErrDuplicateProcessName) {
		t.Fatalf("expected ErrDuplicateProcessName inside same csg_endpoint, got %v", dupErr)
	}

	// 同环境端口冲突被拦截
	if _, portErr := CreateProcess(db, ProcessInput{
		AgentID:       agent.ID,
		CSGEndpoint:   epRoot,
		ArchProcessID: apCaller.ID,
		ListenPort:    10053,
		OperatorID:    1,
	}); !errors.Is(portErr, ErrDuplicateProcessPort) {
		t.Fatalf("expected ErrDuplicateProcessPort inside same csg_endpoint, got %v", portErr)
	}

	// CompileProcessDownstreams 严格按 csg_endpoint 隔离：tenantA caller 只能看到 17278，绝不串线 root 10053
	eps, err := CompileProcessDownstreams(db, pTenantACaller.ID, nil, nil)
	if err != nil {
		t.Fatalf("CompileProcessDownstreams failed: %v", err)
	}
	hasTenantAPort := false
	for _, ep := range eps {
		if int(ep.Port) == pRootProv.EffectiveListenPort {
			t.Fatalf("cross-tenant leak: tenantA downstream included root port %d (%+v)", pRootProv.EffectiveListenPort, eps)
		}
		if int(ep.Port) == pTenantAProv.EffectiveListenPort && (ep.IP == "198.51.100.22" || ep.IP == "127.0.0.1") {
			hasTenantAPort = true
		}
	}
	if !hasTenantAPort {
		t.Fatalf("expected tenantA provider downstream 198.51.100.22:%d, got %+v", pTenantAProv.EffectiveListenPort, eps)
	}
	for _, ep := range eps {
		if strings.TrimSpace(ep.IP) == "" {
			t.Fatalf("unexpected empty IP in downstreams: %+v", eps)
		}
	}
}
