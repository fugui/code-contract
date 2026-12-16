package handlers_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"
)

func TestProtoLedgerPoolSummaryAndServices_ShortNameViaProtoServiceName_G14(t *testing.T) {
	r, db := setupRouterAndDB(t)
	adminUser := createTestUserInDB(t, db, "admin_proto_g14", config.AdminRole)
	adminToken := generateTestJWT(t, adminUser)
	tree, ver := testutil.SeedDefaultPool(t, db, "PROTO_G14")

	// 1. 激活包含 3 个 .pb 服务的 Schema
	schema := models.ProtoSchema{
		ProductID:       tree.Product.ID,
		VersionID:       ver.ID,
		Name:            "g14_ledger_schema",
		Version:         1,
		Category:        models.ProtoCategoryBusiness,
		FileName:        "g14.pb",
		FileSHA256:      "sha_g14",
		FileSize:        256,
		DescriptorBytes: []byte{0x08, 0x01},
		IsActive:        true,
	}
	if err := db.Create(&schema).Error; err != nil {
		t.Fatalf("create schema: %v", err)
	}
	ops := []models.ProtoOperation{
		{ProductID: tree.Product.ID, VersionID: ver.ID, SchemaID: schema.ID, ProtoFile: "acc.proto", ProtoPackage: "demo.account", ProtoService: "AccountService", ServiceName: "demo.account.AccountService", Operation: "GetAccount", IsActive: true},
		{ProductID: tree.Product.ID, VersionID: ver.ID, SchemaID: schema.ID, ProtoFile: "pay.proto", ProtoPackage: "demo.payment", ProtoService: "PaymentService", ServiceName: "demo.payment.PaymentService", Operation: "Pay", IsActive: true},
		{ProductID: tree.Product.ID, VersionID: ver.ID, SchemaID: schema.ID, ProtoFile: "ord.proto", ProtoPackage: "demo.order", ProtoService: "OrderService", ServiceName: "demo.order.OrderService", Operation: "Create", IsActive: true},
	}
	for i := range ops {
		if err := db.Create(&ops[i]).Error; err != nil {
			t.Fatalf("create op: %v", err)
		}
	}

	sub := models.PlatformArchElement{Identifier: "SUB_G14", NameCn: "G14子系统", NameEn: "SUB_G14", Type: models.ArchElemTypeSubsystem, ParentID: &tree.Product.ID}
	_ = db.Create(&sub).Error
	grp := models.PlatformArchElement{Identifier: "GRP_G14", NameCn: "G14组", NameEn: "GRP_G14", Type: models.ArchElemTypeGroup, ParentID: &sub.ID}
	_ = db.Create(&grp).Error
	modAcc := models.PlatformArchElement{Identifier: "MOD_ACC_G14", NameCn: "账户模块", NameEn: "MOD_ACC_G14", Type: models.ArchElemTypeModule, ParentID: &grp.ID}
	_ = db.Create(&modAcc).Error

	// AccountService-LocalAccountService 已认领 (module_element_id != nil) 且映射到 demo.account.AccountService
	_ = db.Create(&models.ModuleService{
		ProductID:        tree.Product.ID,
		ModuleElementID:  models.UintPtr(modAcc.ID),
		ServiceName:      "AccountService-LocalAccountService",
		ProtoServiceName: "demo.account.AccountService",
	}).Error
	// PaymentService-WeChat 仅物理发现未认领 (module_element_id == nil)，绝不能计入已认领！
	_ = db.Create(&models.ModuleService{
		ProductID:        tree.Product.ID,
		ModuleElementID:  nil,
		ServiceName:      "PaymentService-WeChat",
		ProtoServiceName: "demo.payment.PaymentService",
	}).Error

	// 2. 验证 GET /api/proto-schemas 池统计与单 Schema 认领率 (1/3)
	reqSchemas, _ := http.NewRequest("GET", "/api/proto-schemas", nil)
	reqSchemas.Header.Set("Authorization", "Bearer "+adminToken)
	wSchemas := httptest.NewRecorder()
	r.ServeHTTP(wSchemas, reqSchemas)
	if wSchemas.Code != http.StatusOK {
		t.Fatalf("GET /api/proto-schemas status=%d body=%s", wSchemas.Code, wSchemas.Body.String())
	}
	var schemasResp struct {
		PoolSummary struct {
			ActiveServiceCount  int     `json:"active_service_count"`
			ClaimedServiceCount int     `json:"claimed_service_count"`
			OrphanServiceCount  int     `json:"orphan_service_count"`
			ClaimedRatio        float64 `json:"claimed_ratio"`
		} `json:"pool_summary"`
		Items []struct {
			Name                string  `json:"name"`
			ClaimedServiceCount int     `json:"claimed_service_count"`
			ClaimedRatio        float64 `json:"claimed_ratio"`
		} `json:"items"`
	}
	if err := json.Unmarshal(wSchemas.Body.Bytes(), &schemasResp); err != nil {
		t.Fatalf("unmarshal schemasResp: %v", err)
	}
	if schemasResp.PoolSummary.ActiveServiceCount != 3 ||
		schemasResp.PoolSummary.ClaimedServiceCount != 1 ||
		schemasResp.PoolSummary.OrphanServiceCount != 2 {
		t.Fatalf("PoolSummary mismatch: %+v", schemasResp.PoolSummary)
	}
	if len(schemasResp.Items) != 1 || schemasResp.Items[0].ClaimedServiceCount != 1 {
		t.Fatalf("Schema item ClaimedServiceCount expected 1, got %+v", schemasResp.Items)
	}

	// 3. 验证 GET /api/proto-services?claimed_status=CLAIMED 仅返回 demo.account.AccountService 且 is_claimed=true
	reqClaimed, _ := http.NewRequest("GET", "/api/proto-services?claimed_status=CLAIMED", nil)
	reqClaimed.Header.Set("Authorization", "Bearer "+adminToken)
	wClaimed := httptest.NewRecorder()
	r.ServeHTTP(wClaimed, reqClaimed)
	if wClaimed.Code != http.StatusOK {
		t.Fatalf("GET /api/proto-services CLAIMED status=%d", wClaimed.Code)
	}
	var claimedResp struct {
		Total int `json:"total"`
		Items []struct {
			ServiceName     string `json:"service_name"`
			IsClaimed       bool   `json:"is_claimed"`
			ClaimedByModule *struct {
				ModuleName string `json:"module_name"`
			} `json:"claimed_by_module"`
		} `json:"items"`
	}
	if err := json.Unmarshal(wClaimed.Body.Bytes(), &claimedResp); err != nil {
		t.Fatalf("unmarshal claimedResp: %v", err)
	}
	if claimedResp.Total != 1 || len(claimedResp.Items) != 1 || claimedResp.Items[0].ServiceName != "demo.account.AccountService" || !claimedResp.Items[0].IsClaimed || claimedResp.Items[0].ClaimedByModule == nil || claimedResp.Items[0].ClaimedByModule.ModuleName != "账户模块" {
		t.Fatalf("CLAIMED filter/hydration mismatch: %+v", claimedResp)
	}

	// 4. 验证 GET /api/proto-services?claimed_status=UNCLAIMED 返回 PaymentService(module_id=nil) 与 OrderService 共 2 条
	reqUnclaimed, _ := http.NewRequest("GET", "/api/proto-services?claimed_status=UNCLAIMED", nil)
	reqUnclaimed.Header.Set("Authorization", "Bearer "+adminToken)
	wUnclaimed := httptest.NewRecorder()
	r.ServeHTTP(wUnclaimed, reqUnclaimed)
	if wUnclaimed.Code != http.StatusOK {
		t.Fatalf("GET /api/proto-services UNCLAIMED status=%d", wUnclaimed.Code)
	}
	var unclaimedResp struct {
		Total int `json:"total"`
		Items []struct {
			ServiceName string `json:"service_name"`
			IsClaimed   bool   `json:"is_claimed"`
		} `json:"items"`
	}
	if err := json.Unmarshal(wUnclaimed.Body.Bytes(), &unclaimedResp); err != nil {
		t.Fatalf("unmarshal unclaimedResp: %v", err)
	}
	if unclaimedResp.Total != 2 || len(unclaimedResp.Items) != 2 {
		t.Fatalf("UNCLAIMED filter expected 2 (including module_id=nil service), got %+v", unclaimedResp)
	}
	for _, it := range unclaimedResp.Items {
		if it.IsClaimed {
			t.Fatalf("UNCLAIMED item %s must have is_claimed=false", it.ServiceName)
		}
	}
}
