package handlers_test

import (
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	commonAudit "code-common/backend/audit"
	commonModels "code-common/backend/models"
	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/hub"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/crosrpc"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"gorm.io/gorm"
)

func setupProtoDocRouterAndDB(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	if os.Getenv("TEST_DB_DSN") == "" {
		t.Skip("TEST_DB_DSN 未配置，跳过数据库隔离测试")
	}
	gin.SetMode(gin.TestMode)

	db := testutil.SetupContractDB(t)
	if err := db.AutoMigrate(&commonModels.SysAuditLog{}); err != nil {
		t.Fatalf("迁移审计表失败: %v", err)
	}

	_ = commonAudit.Close(context.Background())
	commonAudit.Init(db, commonAudit.InitOptions{
		BatchSize:   1,
		FlushPeriod: 20 * time.Millisecond,
	})
	t.Cleanup(func() {
		_ = commonAudit.Close(context.Background())
	})

	config.AppConfig = config.Config{
		Auth: config.AuthSection{
			JWTSecret: "test-jwt-secret-very-secure-key-123456",
		},
		AgentHub: config.AgentHubSection{
			DevAllowLoopback:     true,
			HeartbeatIntervalSec: 2,
		},
	}

	mgr := hub.NewManager(db, &config.AppConfig)
	handlers.ResetGlobalHubManager(mgr)
	decReg, _ := decoder.NewRegistry(db)
	handlers.ResetGlobalDecoderRegistry(decReg)
	assembler, _, _ := handlers.InitRecorderAndDiff(db, decReg)
	t.Cleanup(func() {
		if assembler != nil {
			assembler.Close()
		}
	})

	r := gin.New()
	r.Use(gin.Recovery())
	handlers.RegisterAPIRoutes(r)
	return r, db
}

func buildHandlerTestReqPacket(service, op string, payload []byte) []byte {
	sessionHead := make([]byte, crosrpc.ReqHeadMinLen)
	binary.BigEndian.PutUint16(sessionHead[0:2], 1)
	binary.BigEndian.PutUint16(sessionHead[2:4], crosrpc.ReqHeadMinLen)
	copy(sessionHead[8:72], []byte(service))
	copy(sessionHead[72:136], []byte(op))
	sessionHead[136] = crosrpc.ReqTypeSync

	comm := crosrpc.CommHead{
		TransportProto: crosrpc.TransportTCP,
		SNO:            202614,
		Length:         uint32(crosrpc.ReqHeadMinLen + len(payload)),
		HeadLen:        crosrpc.ReqHeadMinLen,
		MsgType:        crosrpc.MsgTypeReq,
		IsPacked:       1,
	}
	copy(comm.Magic[:], []byte(crosrpc.MagicPrefix))

	pkt := make([]byte, 0, crosrpc.CommHeadLen+len(sessionHead)+len(payload))
	pkt = append(pkt, comm.Marshal()...)
	pkt = append(pkt, sessionHead...)
	pkt = append(pkt, payload...)
	return pkt
}

func buildHandlerTestRspPacket(service, op string, payload []byte) []byte {
	rspHeadLen := 156
	sessionHead := make([]byte, rspHeadLen)
	binary.BigEndian.PutUint16(sessionHead[0:2], 1)
	binary.BigEndian.PutUint16(sessionHead[2:4], uint16(rspHeadLen))
	copy(sessionHead[24:88], []byte(service))
	copy(sessionHead[88:152], []byte(op))

	comm := crosrpc.CommHead{
		TransportProto: crosrpc.TransportTCP,
		SNO:            202614,
		Length:         uint32(rspHeadLen + len(payload)),
		HeadLen:        uint16(rspHeadLen),
		MsgType:        crosrpc.MsgTypeRsp,
		IsPacked:       1,
	}
	copy(comm.Magic[:], []byte(crosrpc.MagicPrefix))

	pkt := make([]byte, 0, crosrpc.CommHeadLen+len(sessionHead)+len(payload))
	pkt = append(pkt, comm.Marshal()...)
	pkt = append(pkt, sessionHead...)
	pkt = append(pkt, payload...)
	return pkt
}

func TestSC14_LivingProtoDocsGoldenSamplesAndMarkdownExport(t *testing.T) {
	if os.Getenv("TEST_DB_DSN") == "" {
		t.Skip("TEST_DB_DSN 未配置，跳过数据库隔离测试")
	}

	r, db := setupProtoDocRouterAndDB(t)
	adminUser := createTestUserInDB(t, db, "admin_sc14", config.AdminRole)
	normalUser := createTestUserInDB(t, db, "viewer_sc14", "user")
	_ = generateTestJWT(t, adminUser)
	viewerToken := generateTestJWT(t, normalUser)

	// 1. 验证未登录访客访问文档中心与只读源码接口均返回 401
	for _, path := range []string{
		"/api/proto-docs/tree",
		"/api/proto-docs/services/demo.billing.v1.BillingService",
		"/api/proto-docs/export?service_name=demo.billing.v1.BillingService",
		"/api/proto-schemas/1/sources",
		"/api/proto-files",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		resp := httptest.NewRecorder()
		r.ServeHTTP(resp, req)
		if resp.Code != http.StatusUnauthorized {
			t.Fatalf("未认证访问 %s 应返回 401，实际 %d", path, resp.Code)
		}
	}

	// 2. 预置产品默认池与 ADR-16 契约定义方 + 多实现模块 + 下游消费方 (ADR-36: PlatformArchElement + ArchProfile + ModuleProcessBinding)
	sc14Tree, _ := testutil.SeedDefaultPool(t, db, "SC14")
	sc14PID := sc14Tree.Product.ID
	sc14PIDHeader := strconv.FormatUint(uint64(sc14PID), 10)
	sub := models.PlatformArchElement{Identifier: "SUB_FIN", NameCn: "计费结算子系统", NameEn: "SUB_FIN", Type: models.ArchElemTypeSubsystem, ParentID: &sc14PID}
	db.Create(&sub)
	grp := models.PlatformArchElement{Identifier: "GRP_FIN", NameCn: "账单组", NameEn: "GRP_FIN", Type: models.ArchElemTypeGroup, ParentID: &sub.ID}
	db.Create(&grp)
	pg := models.ArchProcessGroup{ProductID: sc14PID, Code: "PG_FIN", Name: "计费进程组", CreatedBy: adminUser.ID}
	db.Create(&pg)
	procA := models.ArchProcess{ProductID: sc14PID, GroupID: models.Uint64Ptr(pg.ID), Code: "billing-core-a", Name: "计费实例 A", CreatedBy: adminUser.ID}
	procB := models.ArchProcess{ProductID: sc14PID, GroupID: models.Uint64Ptr(pg.ID), Code: "billing-core-b", Name: "计费实例 B", CreatedBy: adminUser.ID}
	procCons := models.ArchProcess{ProductID: sc14PID, GroupID: models.Uint64Ptr(pg.ID), Code: "order-gateway", Name: "订单网关", CreatedBy: adminUser.ID}
	db.Create(&procA)
	db.Create(&procB)
	db.Create(&procCons)

	modContract := models.PlatformArchElement{
		Identifier: "LIB_BILLING_CONTRACT",
		NameCn:     "计费公共契约库",
		NameEn:     "LIB_BILLING_CONTRACT",
		Type:       models.ArchElemTypeModule,
		ParentID:   &grp.ID,
	}
	modImplA := models.PlatformArchElement{
		Identifier: "MOD_BILLING_DOMESTIC",
		NameCn:     "国内计费实现模块",
		NameEn:     "MOD_BILLING_DOMESTIC",
		Type:       models.ArchElemTypeModule,
		ParentID:   &grp.ID,
		OwnerID:    &adminUser.ID,
	}
	modImplB := models.PlatformArchElement{
		Identifier: "MOD_BILLING_INTL",
		NameCn:     "国际计费实现模块",
		NameEn:     "MOD_BILLING_INTL",
		Type:       models.ArchElemTypeModule,
		ParentID:   &grp.ID,
		OwnerID:    &normalUser.ID,
	}
	modCons := models.PlatformArchElement{
		Identifier: "MOD_ORDER_GW",
		NameCn:     "订单调用网关",
		NameEn:     "MOD_ORDER_GW",
		Type:       models.ArchElemTypeModule,
		ParentID:   &grp.ID,
	}
	db.Create(&modContract)
	db.Create(&modImplA)
	db.Create(&modImplB)
	db.Create(&modCons)
	db.Create(&models.ArchProfile{
		ProductID:        sc14PID,
		ArchElementID:    modContract.ID,
		ElementType:      models.ArchElemTypeModule,
		ModuleKind:       models.ModuleKindContractLib,
		Status:           models.ArchProfileStatusActive,
		CachedIdentifier: modContract.Identifier,
		CachedName:       modContract.NameCn,
		CachedParentID:   modContract.ParentID,
		CreatedBy:        adminUser.ID,
		UpdatedBy:        adminUser.ID,
	})
	db.Create(&models.ModuleProcessBinding{ProductID: sc14PID, ModuleElementID: modImplA.ID, ArchProcessID: procA.ID, BindingSource: models.BindingSourceManual, CreatedBy: adminUser.ID})
	db.Create(&models.ModuleProcessBinding{ProductID: sc14PID, ModuleElementID: modImplB.ID, ArchProcessID: procB.ID, BindingSource: models.BindingSourceManual, CreatedBy: adminUser.ID})
	db.Create(&models.ModuleProcessBinding{ProductID: sc14PID, ModuleElementID: modCons.ID, ArchProcessID: procCons.ID, BindingSource: models.BindingSourceManual, CreatedBy: adminUser.ID})

	contract := models.ServiceContract{
		ProductID:        sc14PID,
		ServiceName:      "demo.billing.v1.BillingService",
		DefinerElementID: modContract.ID,
		ProvideMode:      models.ContractProvideModeMultiImpl,
		ImplKeyLabel:     "地域分区",
		CreatedBy:        adminUser.ID,
	}
	db.Create(&contract)
	db.Create(&models.ModuleService{
		ProductID:       sc14PID,
		ModuleElementID: models.UintPtr(modImplA.ID),
		ContractID:      &contract.ID,
		ServiceName:     "demo.billing.v1.BillingService",
		ImplKey:         "cn-east",
		CreatedBy:       adminUser.ID,
	})
	db.Create(&models.ModuleService{
		ProductID:       sc14PID,
		ModuleElementID: models.UintPtr(modImplB.ID),
		ContractID:      &contract.ID,
		ServiceName:     "demo.billing.v1.BillingService",
		ImplKey:         "us-west",
		CreatedBy:       adminUser.ID,
	})
	db.Create(&models.ModuleDependency{
		ProductID:         sc14PID,
		ConsumerElementID: modCons.ID,
		ContractID:        &contract.ID,
		CreatedBy:         adminUser.ID,
	})

	// 3. 在线编译 .proto 并自动激活，断言返回非零 doc_symbol_count
	billingProto := `syntax = "proto3";
package demo.billing.v1;

// 账单币种枚举
enum Currency {
  CURRENCY_UNSPECIFIED = 0; // 未指定
  CURRENCY_CNY = 1; // 人民币
  CURRENCY_USD = 2; // 美元
}

message ChargeReq {
  int64 account_id = 1; // 资金账户 ID
  Currency currency = 2; // 结算币种
  int64 amount_cents = 3; // 扣费金额（分）
}

message ChargeRsp {
  string tx_id = 1; // 交易流水号
  int64 balance_after = 2; // 扣费后余额
}

// 统一实时计费服务
// @owner team-fin
// @error_code INSUFFICIENT_FUNDS 402 账户可用余额不足
service BillingService {
  // 执行实时扣费记账
  // @error_code DUPLICATE_TX 409 - 幂等流水号冲突
  rpc Charge(ChargeReq) returns (ChargeRsp);
}
`
	// 3. 通过 Git 来源注册表编译并激活真实 Proto（ADR-29 已废止在线 compile HTTP 入口）
	compiledSchema, _, docCount, cErr := compileTestProtoSchemaForProduct(t, db, sc14PID, "billing-service-pb", models.ProtoCategoryBusiness, "", map[string]string{
		"billing/v1/billing.proto": billingProto,
	}, true, false, "")
	if cErr != nil {
		t.Fatalf("compileTestProtoSchema 失败: %v", cErr)
	}
	if docCount <= 0 {
		t.Fatalf("预期自动生成并回传 doc_symbol_count > 0，实际=%d", docCount)
	}

	// 4. 构造 ACTIVE 黄金测试集样本
	var savedSchema models.ProtoSchema
	if err := db.First(&savedSchema, compiledSchema.ID).Error; err != nil {
		t.Fatalf("读取已存 Schema 失败: %v", err)
	}
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(savedSchema.DescriptorBytes, &fds); err != nil {
		t.Fatalf("Unmarshal fds 失败: %v", err)
	}
	files, _ := protodesc.NewFiles(&fds)
	reqDescAny, _ := files.FindDescriptorByName("demo.billing.v1.ChargeReq")
	rspDescAny, _ := files.FindDescriptorByName("demo.billing.v1.ChargeRsp")
	reqDesc := reqDescAny.(protoreflect.MessageDescriptor)
	rspDesc := rspDescAny.(protoreflect.MessageDescriptor)

	dynReq := dynamicpb.NewMessage(reqDesc)
	dynReq.Set(reqDesc.Fields().ByName("account_id"), protoreflect.ValueOfInt64(88001234))
	dynReq.Set(reqDesc.Fields().ByName("currency"), protoreflect.ValueOfEnum(1))
	dynReq.Set(reqDesc.Fields().ByName("amount_cents"), protoreflect.ValueOfInt64(5000))
	rawReqPayload, _ := proto.Marshal(dynReq)

	dynRsp := dynamicpb.NewMessage(rspDesc)
	dynRsp.Set(rspDesc.Fields().ByName("tx_id"), protoreflect.ValueOfString("TX-GOLDEN-991"))
	dynRsp.Set(rspDesc.Fields().ByName("balance_after"), protoreflect.ValueOfInt64(95000))
	rawRspPayload, _ := proto.Marshal(dynRsp)

	gSuite := models.GoldenSuite{
		ProductID:     sc14PID,
		Code:          "GS-BILLING-PROD",
		Name:          "计费黄金基准集",
		ArchProcessID: procA.ID,
		Status:        models.GoldenSuiteStatusActive,
	}
	db.Create(&gSuite)
	db.Create(&models.GoldenSuiteItem{
		SuiteID:      gSuite.ID,
		OrderNo:      1,
		Name:         "人民币标准扣费",
		ServiceName:  "demo.billing.v1.BillingService",
		Operation:    "Charge",
		RawReqPacket: buildHandlerTestReqPacket("demo.billing.v1.BillingService", "Charge", rawReqPayload),
		RawRspPacket: buildHandlerTestRspPacket("demo.billing.v1.BillingService", "Charge", rawRspPayload),
	})

	// 5. GET /api/proto-docs/tree 验证中文搜索及 SQL 注入参数化安全
	tReq := httptest.NewRequest(http.MethodGet, "/api/proto-docs/tree?search=%E8%AE%A1%E8%B4%B9", nil)
	tReq.Header.Set("Authorization", "Bearer "+viewerToken)
	tReq.Header.Set("X-Product-Id", sc14PIDHeader)
	tResp := httptest.NewRecorder()
	r.ServeHTTP(tResp, tReq)
	if tResp.Code != http.StatusOK {
		t.Fatalf("GET /api/proto-docs/tree 失败 (%d): %s", tResp.Code, tResp.Body.String())
	}
	var treeOut struct {
		Items         []json.RawMessage `json:"items"`
		TotalServices int               `json:"total_services"`
		TotalMethods  int               `json:"total_methods"`
	}
	if err := json.Unmarshal(tResp.Body.Bytes(), &treeOut); err != nil {
		t.Fatalf("解析 tree 失败: %v", err)
	}
	if treeOut.TotalServices != 1 || treeOut.TotalMethods != 1 || !strings.Contains(tResp.Body.String(), "计费结算子系统") {
		t.Fatalf("导航树聚合异常: %s", tResp.Body.String())
	}

	// SQL 注入尝试不得触发 500 或破坏库表
	sqliReq := httptest.NewRequest(http.MethodGet, "/api/proto-docs/tree?search=';DROP+TABLE+contract_proto_doc_symbols;--", nil)
	sqliReq.Header.Set("Authorization", "Bearer "+viewerToken)
	sqliResp := httptest.NewRecorder()
	r.ServeHTTP(sqliResp, sqliReq)
	if sqliResp.Code != http.StatusOK {
		t.Fatalf("SQLi 测试请求应安全返回 200 空树，实际 %d", sqliResp.Code)
	}

	// 6. GET /api/proto-docs/services/:serviceName 验证详情 + Enum 字典 + 黄金样本 + ADR-16 血缘
	dReq := httptest.NewRequest(http.MethodGet, "/api/proto-docs/services/demo.billing.v1.BillingService", nil)
	dReq.Header.Set("Authorization", "Bearer "+viewerToken)
	dReq.Header.Set("X-Product-Id", sc14PIDHeader)
	dResp := httptest.NewRecorder()
	r.ServeHTTP(dResp, dReq)
	if dResp.Code != http.StatusOK {
		t.Fatalf("GET service doc 失败 (%d): %s", dResp.Code, dResp.Body.String())
	}
	detailStr := dResp.Body.String()
	for _, want := range []string{
		"team-fin",
		"INSUFFICIENT_FUNDS",
		"DUPLICATE_TX",
		"CURRENCY_CNY",
		"人民币",
		"TX-GOLDEN-991",
		"LIB_BILLING_CONTRACT",
		"cn-east",
		"us-west",
		"MOD_ORDER_GW",
	} {
		if !strings.Contains(detailStr, want) {
			t.Errorf("服务文档详情缺少期望字段 %q: %s", want, detailStr)
		}
	}

	// 不存在的服务返回 404
	nfReq := httptest.NewRequest(http.MethodGet, "/api/proto-docs/services/demo.missing.Service", nil)
	nfReq.Header.Set("Authorization", "Bearer "+viewerToken)
	nfResp := httptest.NewRecorder()
	r.ServeHTTP(nfResp, nfReq)
	if nfResp.Code != http.StatusNotFound {
		t.Errorf("查询不存在服务应返回 404，实际 %d", nfResp.Code)
	}

	// 7. GET /api/proto-docs/export 验证离线 Markdown 导出及安全响应头
	eReq := httptest.NewRequest(http.MethodGet, "/api/proto-docs/export?service_name=demo.billing.v1.BillingService&format=markdown", nil)
	eReq.Header.Set("Authorization", "Bearer "+viewerToken)
	eReq.Header.Set("X-Product-Id", sc14PIDHeader)
	eResp := httptest.NewRecorder()
	r.ServeHTTP(eResp, eReq)
	if eResp.Code != http.StatusOK {
		t.Fatalf("GET /api/proto-docs/export 失败 (%d): %s", eResp.Code, eResp.Body.String())
	}
	if ct := eResp.Header().Get("Content-Type"); !strings.Contains(ct, "text/markdown") {
		t.Errorf("预期 Content-Type 包含 text/markdown，实际 %q", ct)
	}
	if cd := eResp.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment;") || !strings.Contains(cd, ".md") {
		t.Errorf("预期 Content-Disposition=attachment 且包含 .md，实际 %q", cd)
	}
	if nosniff := eResp.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Errorf("预期 X-Content-Type-Options=nosniff，实际 %q", nosniff)
	}
	if cc := eResp.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Errorf("预期 Cache-Control=no-store，实际 %q", cc)
	}
	if !strings.Contains(eResp.Body.String(), "TX-GOLDEN-991") || !strings.Contains(eResp.Body.String(), "人民币") {
		t.Errorf("Markdown 导出正文缺少黄金样本或 Enum 中文说明")
	}

	// 缺失 scope 返回 400
	badExpReq := httptest.NewRequest(http.MethodGet, "/api/proto-docs/export", nil)
	badExpReq.Header.Set("Authorization", "Bearer "+viewerToken)
	badExpResp := httptest.NewRecorder()
	r.ServeHTTP(badExpResp, badExpReq)
	if badExpResp.Code != http.StatusBadRequest {
		t.Errorf("缺失 export 范围参数应返回 400，实际 %d", badExpResp.Code)
	}
}

func TestProtoSourcesAndVirtualFilesAdapter_ReadOnlyNoLocksAndDiff(t *testing.T) {
	if os.Getenv("TEST_DB_DSN") == "" {
		t.Skip("TEST_DB_DSN 未配置，跳过数据库隔离测试")
	}

	r, db := setupProtoDocRouterAndDB(t)
	adminUser := createTestUserInDB(t, db, "admin_sources", config.AdminRole)
	adminToken := generateTestJWT(t, adminUser)

	compileVersion := func(vNote, methodExtra string) uint64 {
		src := fmt.Sprintf(`syntax = "proto3";
package demo.user.v1;

// 用户查询请求
message GetUserReq {
  int64 user_id = 1;
}

message GetUserRsp {
  string nickname = 1;
%s
}

// 用户资料服务 (%s)
service UserProfileService {
  // 查询用户基本信息
  rpc GetUser(GetUserReq) returns (GetUserRsp);
}
`, methodExtra, vNote)

		sc, _, _, cErr := compileTestProtoSchema(t, db, "user-profile-pb", models.ProtoCategoryBusiness, vNote, map[string]string{
			"user_profile.proto": src,
		}, true, false, "")
		if cErr != nil {
			t.Fatalf("编译版本 %s 失败: %v", vNote, cErr)
		}
		return sc.ID
	}

	sID := compileVersion("v1.0.0", "  string avatar_url = 2; // 头像地址")

	// 1. 测试 M23 过渡只读源码适配器 GET /api/proto-schemas/:id/sources
	sReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/proto-schemas/%d/sources", sID), nil)
	sReq.Header.Set("Authorization", "Bearer "+adminToken)
	sResp := httptest.NewRecorder()
	r.ServeHTTP(sResp, sReq)
	if sResp.Code != http.StatusOK {
		t.Fatalf("GET /sources 失败 (%d): %s", sResp.Code, sResp.Body.String())
	}
	if strings.Contains(sResp.Body.String(), `"locked"`) || strings.Contains(sResp.Body.String(), `"locked_by"`) {
		t.Fatalf("违反 Git-Only 无锁红线：/sources 响应中出现了 locked 字段: %s", sResp.Body.String())
	}
	if !strings.Contains(sResp.Body.String(), "UserProfileService") || !strings.Contains(sResp.Body.String(), `"symbol_anchors"`) {
		t.Errorf("/sources 未返回期望源码重构内容与行号锚点: %s", sResp.Body.String())
	}

	// 2. 测试过渡虚拟只读文件契约 /api/proto-files*
	listReq := httptest.NewRequest(http.MethodGet, "/api/proto-files?target_schema_name=user-profile-pb", nil)
	listReq.Header.Set("Authorization", "Bearer "+adminToken)
	listResp := httptest.NewRecorder()
	r.ServeHTTP(listResp, listReq)
	if listResp.Code != http.StatusOK {
		t.Fatalf("GET /api/proto-files 失败 (%d): %s", listResp.Code, listResp.Body.String())
	}
	if strings.Contains(listResp.Body.String(), `"locked"`) || strings.Contains(listResp.Body.String(), `"locked_by"`) {
		t.Fatalf("违反 Git-Only 无锁红线：/api/proto-files 出现了 locked 字段")
	}
	var listOut struct {
		Items []struct {
			ID       uint64 `json:"id"`
			FilePath string `json:"file_path"`
		} `json:"items"`
	}
	_ = json.Unmarshal(listResp.Body.Bytes(), &listOut)
	if len(listOut.Items) == 0 {
		t.Fatalf("预期返回至少 1 个虚拟只读 ProtoFile: %s", listResp.Body.String())
	}
	fileID := listOut.Items[0].ID

	cReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/proto-files/%d/content", fileID), nil)
	cReq.Header.Set("Authorization", "Bearer "+adminToken)
	cResp := httptest.NewRecorder()
	r.ServeHTTP(cResp, cReq)
	if cResp.Code != http.StatusOK || !strings.Contains(cResp.Body.String(), "avatar_url") {
		t.Fatalf("GET /api/proto-files/:id/content 异常 (%d): %s", cResp.Code, cResp.Body.String())
	}

	vReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/proto-files/%d/versions", fileID), nil)
	vReq.Header.Set("Authorization", "Bearer "+adminToken)
	vResp := httptest.NewRecorder()
	r.ServeHTTP(vResp, vReq)
	if vResp.Code != http.StatusOK {
		t.Fatalf("GET /versions 失败 (%d): %s", vResp.Code, vResp.Body.String())
	}

	diffReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/proto-files/%d/diff?from_version=prev&to_version=latest", fileID), nil)
	diffReq.Header.Set("Authorization", "Bearer "+adminToken)
	diffResp := httptest.NewRecorder()
	r.ServeHTTP(diffResp, diffReq)
	if diffResp.Code != http.StatusGone || !strings.Contains(diffResp.Body.String(), "CONTRACT_HISTORY_REMOVED") {
		t.Fatalf("已退役的 GET /diff 期望返回 410 CONTRACT_HISTORY_REMOVED，实测 (%d): %s", diffResp.Code, diffResp.Body.String())
	}
}

func TestGetProtoDocsTree_GzipETag304AndMutationInvalidation(t *testing.T) {
	if os.Getenv("TEST_DB_DSN") == "" {
		t.Skip("TEST_DB_DSN 未配置，跳过数据库隔离测试")
	}

	r, db := setupProtoDocRouterAndDB(t)
	adminUser := createTestUserInDB(t, db, "admin_etag_tree", config.AdminRole)
	adminToken := generateTestJWT(t, adminUser)
	etagTree, _ := testutil.SeedDefaultPool(t, db, "ETAG_TREE")
	etagPID := etagTree.Product.ID
	etagPIDHeader := strconv.FormatUint(uint64(etagPID), 10)

	sub := models.PlatformArchElement{Identifier: "SUB_ETAG_TREE", NameCn: "缓存初始子系统", NameEn: "SUB_ETAG_TREE", Type: models.ArchElemTypeSubsystem, ParentID: &etagPID}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("创建子系统失败: %v", err)
	}
	fg := models.PlatformArchElement{Identifier: "FG_ETAG_TREE", NameCn: "缓存组", NameEn: "FG_ETAG_TREE", Type: models.ArchElemTypeGroup, ParentID: &sub.ID}
	if err := db.Create(&fg).Error; err != nil {
		t.Fatalf("创建功能组失败: %v", err)
	}
	mod := models.PlatformArchElement{Identifier: "MOD_ETAG_TREE", NameCn: "缓存模块", NameEn: "MOD_ETAG_TREE", Type: models.ArchElemTypeModule, ParentID: &fg.ID}
	if err := db.Create(&mod).Error; err != nil {
		t.Fatalf("创建模块失败: %v", err)
	}
	if err := db.Create(&models.ModuleService{
		ProductID:       etagPID,
		ModuleElementID: models.UintPtr(mod.ID),
		ServiceName:     "demo.etag.v1.EtagService",
	}).Error; err != nil {
		t.Fatalf("创建 ModuleService 失败: %v", err)
	}

	src := `syntax = "proto3";
package demo.etag.v1;
message PingReq { string id = 1; }
message PingRsp { bool ok = 1; }
service EtagService { rpc Ping(PingReq) returns (PingRsp); }
`
	if _, _, _, err := compileTestProtoSchemaForProduct(t, db, etagPID, "etag-pb", models.ProtoCategoryBusiness, "v1.0.0", map[string]string{
		"etag.proto": src,
	}, true, false, ""); err != nil {
		t.Fatalf("编译测试 Schema 失败: %v", err)
	}

	// 1. 首次请求携带 Accept-Encoding: gzip 与 include_methods=false
	req1 := httptest.NewRequest(http.MethodGet, "/api/proto-docs/tree?include_methods=false", nil)
	req1.Header.Set("Authorization", "Bearer "+adminToken)
	req1.Header.Set("Accept-Encoding", "gzip")
	req1.Header.Set("X-Product-Id", etagPIDHeader)
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req1)
	if w1.Code != http.StatusOK {
		t.Fatalf("期望 200 OK，实际 %d: %s", w1.Code, w1.Body.String())
	}
	if enc := w1.Header().Get("Content-Encoding"); enc != "gzip" {
		t.Fatalf("期望 Content-Encoding: gzip，实际 %q", enc)
	}
	etag1 := w1.Header().Get("ETag")
	if etag1 == "" {
		t.Fatalf("期望返回非空 ETag")
	}
	if cc := w1.Header().Get("Cache-Control"); cc != "private, no-cache" {
		t.Fatalf("期望 Cache-Control=private, no-cache，实际 %q", cc)
	}

	zr, err := gzip.NewReader(w1.Body)
	if err != nil {
		t.Fatalf("创建 gzip.Reader 失败: %v", err)
	}
	bodyBytes, err := io.ReadAll(zr)
	_ = zr.Close()
	if err != nil {
		t.Fatalf("读取 gzip 响应失败: %v", err)
	}
	bodyStr := string(bodyBytes)
	if strings.Contains(bodyStr, `"node_type":"METHOD"`) {
		t.Fatalf("include_methods=false 不应返回 METHOD 节点: %s", bodyStr)
	}
	if !strings.Contains(bodyStr, "缓存初始子系统") || !strings.Contains(bodyStr, `"total_services":1`) || !strings.Contains(bodyStr, `"total_methods":1`) {
		t.Fatalf("解压后树内容异常: %s", bodyStr)
	}

	// 2. 携带相同 ETag 再次请求 -> 304 Not Modified 且无 Content-Encoding: gzip
	req2 := httptest.NewRequest(http.MethodGet, "/api/proto-docs/tree?include_methods=false", nil)
	req2.Header.Set("Authorization", "Bearer "+adminToken)
	req2.Header.Set("Accept-Encoding", "gzip")
	req2.Header.Set("X-Product-Id", etagPIDHeader)
	req2.Header.Set("If-None-Match", etag1)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusNotModified {
		t.Fatalf("期望 304 Not Modified，实际 %d: %s", w2.Code, w2.Body.String())
	}
	if enc := w2.Header().Get("Content-Encoding"); enc != "" {
		t.Fatalf("304 响应不应包含 Content-Encoding，实际 %q", enc)
	}

	// 3. 平台侧子系统重命名并通过 PUT /api/arch/profiles/:elementId 触发缓存失效，旧 ETag 请求应失效并返回 200 与新 ETag
	if err := db.Model(&models.PlatformArchElement{}).Where("id = ?", sub.ID).Update("name_cn", "缓存已更新子系统").Error; err != nil {
		t.Fatalf("更新平台子系统名称失败: %v", err)
	}
	updBody := strings.NewReader(`{"layer_level":10}`)
	updReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/arch/profiles/%d", sub.ID), updBody)
	updReq.Header.Set("Authorization", "Bearer "+adminToken)
	updReq.Header.Set("Content-Type", "application/json")
	updReq.Header.Set("X-Product-Id", etagPIDHeader)
	updW := httptest.NewRecorder()
	r.ServeHTTP(updW, updReq)
	if updW.Code != http.StatusOK {
		t.Fatalf("更新子系统扩展属性失败 (%d): %s", updW.Code, updW.Body.String())
	}

	req3 := httptest.NewRequest(http.MethodGet, "/api/proto-docs/tree?include_methods=false", nil)
	req3.Header.Set("Authorization", "Bearer "+adminToken)
	req3.Header.Set("X-Product-Id", etagPIDHeader)
	req3.Header.Set("If-None-Match", etag1)
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, req3)
	if w3.Code != http.StatusOK {
		t.Fatalf("写变更后携带旧 ETag 应返回 200 OK，实际 %d", w3.Code)
	}
	if w3.Header().Get("ETag") == etag1 || !strings.Contains(w3.Body.String(), "缓存已更新子系统") {
		t.Fatalf("写变更后 ETag 与内容未刷新: newETag=%s, body=%s", w3.Header().Get("ETag"), w3.Body.String())
	}
}
