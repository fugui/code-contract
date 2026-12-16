package decoder

import (
	"os"
	"reflect"
	"testing"

	"code-contract/internal/testutil"
	"code-contract/models"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func buildNamedTestDescriptorBytes(t *testing.T, protoFile, pkgName, svcName, methodName string) []byte {
	t.Helper()
	raw := buildTestOrderDescriptorBytes(t, pkgName, svcName, methodName, false)
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(raw, &fds); err != nil {
		t.Fatalf("unmarshal descriptor: %v", err)
	}
	fds.File[0].Name = proto.String(protoFile)
	out, err := proto.Marshal(&fds)
	if err != nil {
		t.Fatalf("marshal descriptor: %v", err)
	}
	return out
}

func TestDecoderRegistry_64BServiceAliasesAndPidSuffixNormalization(t *testing.T) {
	if os.Getenv("TEST_DB_DSN") == "" {
		t.Skip("TEST_DB_DSN 未配置，跳过隔离数据库测试")
	}

	db := setupIsolatedDecoderDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, db, "DEC_ALIAS")
	pid := tree.Product.ID
	mod := tree.Module

	reg, err := NewRegistry(db)
	if err != nil {
		t.Fatalf("NewRegistry init failed: %v", err)
	}

	// 1. 上传并激活 4 个无歧义/有歧义测试 Schema（各自独立 .proto 文件名）
	orderPB := buildNamedTestDescriptorBytes(t, "order/v1/order.proto", "order.v1", "OrderService", "CreateOrder")
	accountPB := buildNamedTestDescriptorBytes(t, "demo/account/account.proto", "demo.account", "AccountService", "GetAccount")
	payV1PB := buildNamedTestDescriptorBytes(t, "v1/payment.proto", "v1", "PaymentService", "Pay")
	payV2PB := buildNamedTestDescriptorBytes(t, "v2/payment.proto", "v2", "PaymentService", "Pay")
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		txReg, err := NewRegistry(tx)
		if err != nil {
			return err
		}
		if _, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "order_v1_schema",
			VersionTag:   "v1.0.0",
			FileName:     "order.pb",
			RawBytes:     orderPB,
			AutoActivate: true,
			OperatorID:   1,
		}); err != nil {
			t.Fatalf("UploadSchema order failed: %v", err)
		}

		if _, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "account_schema",
			VersionTag:   "v1.0.0",
			FileName:     "account.pb",
			RawBytes:     accountPB,
			AutoActivate: true,
			OperatorID:   1,
		}); err != nil {
			t.Fatalf("UploadSchema account failed: %v", err)
		}

		if _, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "pay_v1_schema",
			VersionTag:   "v1.0.0",
			FileName:     "pay_v1.pb",
			RawBytes:     payV1PB,
			AutoActivate: true,
			OperatorID:   1,
		}); err != nil {
			t.Fatalf("UploadSchema pay v1 failed: %v", err)
		}

		if _, _, _, err := txReg.UploadSchema(UploadSchemaInput{
			ProductID:    pid,
			Name:         "pay_v2_schema",
			VersionTag:   "v2.0.0",
			FileName:     "pay_v2.pb",
			RawBytes:     payV2PB,
			AutoActivate: true,
			OperatorID:   1,
		}); err != nil {
			t.Fatalf("UploadSchema pay v2 failed: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool upload schemas failed: %v", err)
	}
	if err := reg.ReloadProduct(pid); err != nil {
		t.Fatalf("reg.ReloadProduct failed: %v", err)
	}

	// 2. 零建模直录场景（无任何 ModuleService 落库）：
	// 2a. 无 package 短名唯一命中：OrderService-OrderService -> order.v1.OrderService
	opOrderZero := reg.LookupOperationForProduct(pid, "OrderService-OrderService", "CreateOrder")
	if opOrderZero == nil || opOrderZero.ServiceName != "OrderService-OrderService" || opOrderZero.Operation != "CreateOrder" {
		t.Fatalf("expected zero-config short-name decode for OrderService-OrderService, got: %+v", opOrderZero)
	}

	// 2b. 无 package 定制短名：AccountService-LocalAccountService -> demo.account.AccountService
	opAccZero := reg.LookupOperationForProduct(pid, "AccountService-LocalAccountService", "GetAccount")
	if opAccZero == nil || opAccZero.ServiceName != "AccountService-LocalAccountService" {
		t.Fatalf("expected zero-config short-name decode for AccountService-LocalAccountService, got: %+v", opAccZero)
	}

	// 2c. 带 package 全限定前缀：demo.account.AccountService-LocalAccountService -> demo.account.AccountService
	opAccFull := reg.LookupOperationForProduct(pid, "demo.account.AccountService-LocalAccountService", "GetAccount")
	if opAccFull == nil || opAccFull.ServiceName != "demo.account.AccountService-LocalAccountService" {
		t.Fatalf("expected zero-config full-proto prefix decode, got: %+v", opAccFull)
	}

	// 2d. PID 后缀剥离零配置：OrderService-0-12345 -> OrderService-0 -> order.v1.OrderService
	opOrderPIDZero := reg.LookupOperationForProduct(pid, "OrderService-0-12345", "CreateOrder")
	if opOrderPIDZero == nil || opOrderPIDZero.ServiceName != "OrderService-0-12345" {
		t.Fatalf("expected zero-config PID-stripped short-name decode, got: %+v", opOrderPIDZero)
	}

	// 2e. 多包同名短名歧义隔离：v1.PaymentService 与 v2.PaymentService 并存时，零配置严禁误解
	if opAmb := reg.LookupOperationForProduct(pid, "PaymentService-WeChat", "Pay"); opAmb != nil {
		t.Fatalf("ambiguous short-name PaymentService-WeChat must return nil without explicit DB alias, got: %+v", opAmb)
	}

	// 3. 验证四级 ServiceIgnorePaths 继承与多包同名冲突人工消歧
	// 契约级默认忽略规则（挂在 .pb 全限定名上）
	msContractIgnore := models.ModuleService{
		ProductID:       pid,
		ModuleElementID: models.UintPtr(mod.ID),
		ServiceName:     "demo.account.AccountService",
		DiffIgnorePaths: datatypes.JSON(`["$.contract_ts"]`),
	}
	// 实例级专属忽略规则覆盖
	msInstanceIgnore := models.ModuleService{
		ProductID:        pid,
		ModuleElementID:  models.UintPtr(mod.ID),
		ServiceName:      "AccountService-Custom",
		ProtoServiceName: "demo.account.AccountService",
		DiffIgnorePaths:  datatypes.JSON(`["$.custom_ts"]`),
	}
	// PID 后缀实例专属忽略规则
	msPid := models.ModuleService{
		ProductID:        pid,
		ModuleElementID:  models.UintPtr(mod.ID),
		ServiceName:      "OrderService-0",
		ProtoServiceName: "order.v1.OrderService",
		DiffIgnorePaths:  datatypes.JSON(`["$.server_ts"]`),
	}
	// 多包同名冲突经人工确认为 v2.PaymentService
	msPayResolved := models.ModuleService{
		ProductID:        pid,
		ModuleElementID:  models.UintPtr(mod.ID),
		ServiceName:      "PaymentService-WeChat",
		ProtoServiceName: "v2.PaymentService",
		DiffIgnorePaths:  datatypes.JSON(`["$.pay_nonce"]`),
	}
	for _, m := range []*models.ModuleService{&msContractIgnore, &msInstanceIgnore, &msPid, &msPayResolved} {
		if err := db.Create(m).Error; err != nil {
			t.Fatalf("create ModuleService %s failed: %v", m.ServiceName, err)
		}
	}

	if err := reg.ReloadProduct(pid); err != nil {
		t.Fatalf("reg.ReloadProduct failed: %v", err)
	}

	// 实例级规则优先于契约级
	opCustom := reg.LookupOperationForProduct(pid, "AccountService-Custom", "GetAccount")
	if opCustom == nil || !reflect.DeepEqual(opCustom.ServiceIgnorePaths, []string{"$.custom_ts"}) {
		t.Fatalf("expected instance-level ignore paths [$.custom_ts], got: %+v", opCustom)
	}

	// 未单配规则的新实例自动继承契约级 .pb 全限定名规则
	opInherited := reg.LookupOperationForProduct(pid, "AccountService-LocalAccountService", "GetAccount")
	if opInherited == nil || !reflect.DeepEqual(opInherited.ServiceIgnorePaths, []string{"$.contract_ts"}) {
		t.Fatalf("expected inherited contract-level ignore paths [$.contract_ts], got: %+v", opInherited)
	}

	// PID 归一化后的 DB 显式别名与专属忽略规则
	opPid := reg.LookupOperationForProduct(pid, "OrderService-0-12345", "CreateOrder")
	if opPid == nil || opPid.ServiceName != "OrderService-0-12345" || !reflect.DeepEqual(opPid.ServiceIgnorePaths, []string{"$.server_ts"}) {
		t.Fatalf("expected PID-normalized DB alias ignore paths [$.server_ts], got: %+v", opPid)
	}

	// 多包冲突消歧后精准路由至 v2.PaymentService
	opPay := reg.LookupOperationForProduct(pid, "PaymentService-WeChat", "Pay")
	if opPay == nil || opPay.SchemaName != "pay_v2_schema" || !reflect.DeepEqual(opPay.ServiceIgnorePaths, []string{"$.pay_nonce"}) {
		t.Fatalf("expected resolved v2.PaymentService for PaymentService-WeChat, got: %+v", opPay)
	}
}
