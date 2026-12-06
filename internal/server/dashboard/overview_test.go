package dashboard

import (
	"context"
	"testing"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestGetOverview_ShortNameClaimRatioAndSubsystemNoDoubleCount_G13(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB failed: %v", err)
	}

	prod := models.PlatformArchElement{Identifier: "PROD_OV_G13", NameCn: "支付大盘产品", NameEn: "PROD_OV_G13", Type: models.ArchElemTypeProduct}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create prod: %v", err)
	}
	sub := models.PlatformArchElement{Identifier: "SUB_OV_G13", NameCn: "支付大盘子系统", NameEn: "SUB_OV_G13", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("create sub: %v", err)
	}
	fg := models.PlatformArchElement{Identifier: "FG_OV_G13", NameCn: "功能组", NameEn: "FG_OV_G13", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	if err := db.Create(&fg).Error; err != nil {
		t.Fatalf("create fg: %v", err)
	}

	modLib := models.PlatformArchElement{Identifier: "MOD_LIB_OV", NameCn: "契约库", NameEn: "MOD_LIB_OV", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	modOrder := models.PlatformArchElement{Identifier: "MOD_ORD_OV", NameCn: "订单模块", NameEn: "MOD_ORD_OV", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	modPayA := models.PlatformArchElement{Identifier: "MOD_PAYA_OV", NameCn: "支付A模块", NameEn: "MOD_PAYA_OV", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	modPayB := models.PlatformArchElement{Identifier: "MOD_PAYB_OV", NameCn: "支付B模块", NameEn: "MOD_PAYB_OV", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	_ = db.Create(&modLib).Error
	_ = db.Create(&modOrder).Error
	_ = db.Create(&modPayA).Error
	_ = db.Create(&modPayB).Error
	if prof, err := models.EnsureArchProfile(db, prod.ID, modLib, 1); err == nil {
		_ = db.Model(prof).Update("module_kind", models.ModuleKindContractLib).Error
	}
	_, _ = models.EnsureArchProfile(db, prod.ID, modOrder, 1)
	_, _ = models.EnsureArchProfile(db, prod.ID, modPayA, 1)
	_, _ = models.EnsureArchProfile(db, prod.ID, modPayB, 1)

	schema := models.ProtoSchema{
		ProductID:       prod.ID,
		Name:            "ov_g13_pb",
		Version:         1,
		Category:        models.ProtoCategoryBusiness,
		FileName:        "ov.pb",
		FileSize:        64,
		DescriptorBytes: []byte{0x0a, 0x00},
		IsActive:        true,
	}
	_ = db.Create(&schema).Error
	_ = db.Create(&models.ProtoOperation{ProductID: prod.ID, SchemaID: schema.ID, ServiceName: "demo.order.OrderService", ProtoPackage: "demo.order", ProtoService: "OrderService", Operation: "Create", IsActive: true}).Error
	_ = db.Create(&models.ProtoOperation{ProductID: prod.ID, SchemaID: schema.ID, ServiceName: "demo.payment.PaymentService", ProtoPackage: "demo.payment", ProtoService: "PaymentService", Operation: "Pay", IsActive: true}).Error

	contract := models.ServiceContract{ProductID: prod.ID, ServiceName: "demo.payment.PaymentService", DefinerElementID: modLib.ID, ProvideMode: models.ContractProvideModeMultiImpl}
	_ = db.Create(&contract).Error

	// 独占短名通过 ProtoServiceName 映射 demo.order.OrderService
	_ = db.Create(&models.ModuleService{
		ProductID:        prod.ID,
		ModuleElementID:  models.UintPtr(modOrder.ID),
		ServiceName:      "OrderService-OrderService",
		ProtoServiceName: "demo.order.OrderService",
		DiffIgnorePaths:  datatypes.JSON("[]"),
	}).Error
	// 多实现短名通过 Contract + ProtoServiceName 映射 demo.payment.PaymentService
	_ = db.Create(&models.ModuleService{
		ProductID:           prod.ID,
		ModuleElementID:     models.UintPtr(modPayA.ID),
		ContractID:          &contract.ID,
		ServiceName:         "PaymentService-Alipay",
		ProtoServiceName:    "demo.payment.PaymentService",
		ImplKey:             "Alipay",
		IsCustomServiceName: true,
		DiffIgnorePaths:     datatypes.JSON("[]"),
	}).Error
	_ = db.Create(&models.ModuleService{
		ProductID:           prod.ID,
		ModuleElementID:     models.UintPtr(modPayB.ID),
		ContractID:          &contract.ID,
		ServiceName:         "PaymentService-WeChat",
		ProtoServiceName:    "demo.payment.PaymentService",
		ImplKey:             "WeChat",
		IsCustomServiceName: true,
		DiffIgnorePaths:     datatypes.JSON("[]"),
	}).Error

	// 1. 全局视角：2 个 .pb 均应视为已认领（100% 认领率、AssetSubScore == 30、OrphanServices == 0）
	globalOV, err := GetOverviewForProduct(context.Background(), db, prod.ID, nil)
	if err != nil {
		t.Fatalf("GetOverview(global) failed: %v", err)
	}
	if globalOV.ContractAssets.TotalActiveServices != 2 ||
		globalOV.ContractAssets.ClaimedServices != 2 ||
		globalOV.ContractAssets.OrphanServices != 0 ||
		globalOV.ContractAssets.ClaimedRatio != 1.0 ||
		globalOV.HealthScore.AssetSubScore != 30 {
		t.Fatalf("global overview assets mismatch: assets=%+v score=%+v", globalOV.ContractAssets, globalOV.HealthScore)
	}

	// 2. 子系统视角：OrderService 与 PaymentService 按规范服务名去重后计数应为 2（严禁双计为 3）
	subID := uint64(sub.ID)
	subOV, err := GetOverviewForProduct(context.Background(), db, prod.ID, &subID)
	if err != nil {
		t.Fatalf("GetOverview(subsystem) failed: %v", err)
	}
	if subOV.ContractAssets.ClaimedServices != 2 {
		t.Fatalf("subsystem ClaimedServices expected 2 (deduped by canonical proto/contract name), got %d", subOV.ContractAssets.ClaimedServices)
	}
}
