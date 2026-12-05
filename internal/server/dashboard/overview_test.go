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

	sub := models.Subsystem{Code: "SUB_OV_G13", Name: "支付大盘子系统"}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("create sub: %v", err)
	}
	fg := models.FunctionalGroup{SubsystemID: sub.ID, Code: "FG_OV_G13", Name: "功能组", Level: 1, Path: "/1/"}
	_ = db.Create(&fg).Error

	modLib := models.Module{SubsystemID: sub.ID, GroupID: fg.ID, Code: "MOD_LIB_OV", Name: "契约库", ModuleKind: models.ModuleKindContractLib}
	modOrder := models.Module{SubsystemID: sub.ID, GroupID: fg.ID, Code: "MOD_ORD_OV", Name: "订单模块"}
	modPayA := models.Module{SubsystemID: sub.ID, GroupID: fg.ID, Code: "MOD_PAYA_OV", Name: "支付A模块"}
	modPayB := models.Module{SubsystemID: sub.ID, GroupID: fg.ID, Code: "MOD_PAYB_OV", Name: "支付B模块"}
	_ = db.Create(&modLib).Error
	_ = db.Create(&modOrder).Error
	_ = db.Create(&modPayA).Error
	_ = db.Create(&modPayB).Error

	schema := models.ProtoSchema{
		Name:            "ov_g13_pb",
		Version:         1,
		Category:        models.ProtoCategoryBusiness,
		FileName:        "ov.pb",
		FileSize:        64,
		DescriptorBytes: []byte{0x0a, 0x00},
		IsActive:        true,
	}
	_ = db.Create(&schema).Error
	_ = db.Create(&models.ProtoOperation{SchemaID: schema.ID, ServiceName: "demo.order.OrderService", ProtoPackage: "demo.order", ProtoService: "OrderService", Operation: "Create", IsActive: true}).Error
	_ = db.Create(&models.ProtoOperation{SchemaID: schema.ID, ServiceName: "demo.payment.PaymentService", ProtoPackage: "demo.payment", ProtoService: "PaymentService", Operation: "Pay", IsActive: true}).Error

	contract := models.ServiceContract{ServiceName: "demo.payment.PaymentService", DefinerModuleID: modLib.ID, ProvideMode: models.ContractProvideModeMultiImpl}
	_ = db.Create(&contract).Error

	// 独占短名通过 ProtoServiceName 映射 demo.order.OrderService
	_ = db.Create(&models.ModuleService{
		ModuleID:         models.Uint64Ptr(modOrder.ID),
		ServiceName:      "OrderService-OrderService",
		ProtoServiceName: "demo.order.OrderService",
		DiffIgnorePaths:  datatypes.JSON("[]"),
	}).Error
	// 多实现短名通过 Contract + ProtoServiceName 映射 demo.payment.PaymentService
	_ = db.Create(&models.ModuleService{
		ModuleID:            models.Uint64Ptr(modPayA.ID),
		ContractID:          &contract.ID,
		ServiceName:         "PaymentService-Alipay",
		ProtoServiceName:    "demo.payment.PaymentService",
		ImplKey:             "Alipay",
		IsCustomServiceName: true,
		DiffIgnorePaths:     datatypes.JSON("[]"),
	}).Error
	_ = db.Create(&models.ModuleService{
		ModuleID:            models.Uint64Ptr(modPayB.ID),
		ContractID:          &contract.ID,
		ServiceName:         "PaymentService-WeChat",
		ProtoServiceName:    "demo.payment.PaymentService",
		ImplKey:             "WeChat",
		IsCustomServiceName: true,
		DiffIgnorePaths:     datatypes.JSON("[]"),
	}).Error

	// 1. 全局视角：2 个 .pb 均应视为已认领（100% 认领率、AssetSubScore == 30、OrphanServices == 0）
	globalOV, err := GetOverview(context.Background(), db, nil)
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
	subID := sub.ID
	subOV, err := GetOverview(context.Background(), db, &subID)
	if err != nil {
		t.Fatalf("GetOverview(subsystem) failed: %v", err)
	}
	if subOV.ContractAssets.ClaimedServices != 2 {
		t.Fatalf("subsystem ClaimedServices expected 2 (deduped by canonical proto/contract name), got %d", subOV.ContractAssets.ClaimedServices)
	}
}
