package noise

import (
	"context"
	"strings"
	"testing"
	"time"

	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func setupNoiseTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testutil.SetupContractDB(t)
	return db
}

func TestLoadAndAppendNoiseConfig_DualSource(t *testing.T) {
	db := setupNoiseTestDB(t)
	ctx := context.Background()

	// 1. 默认初始态：全局规则和台账标记均为空
	cfg, err := LoadEffectiveNoiseConfigForProduct(ctx, db, 0)
	if err != nil {
		t.Fatalf("LoadEffectiveNoiseConfig failed: %v", err)
	}
	if len(cfg.EffectiveRules) != 0 {
		t.Fatalf("expected empty default effective rules, got %v", cfg.EffectiveRules)
	}
	if len(cfg.PresetTemplates) < 3 {
		t.Fatalf("expected preset templates, got %d", len(cfg.PresetTemplates))
	}

	// 2. 创建一条标记为噪音的 ModuleService（带 ProtoServiceName 别名）
	prod := models.PlatformArchElement{Identifier: "PROD_INFRA", NameCn: "基础设施产品", NameEn: "PROD_INFRA", Type: models.ArchElemTypeProduct}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create product failed: %v", err)
	}
	sub := models.PlatformArchElement{Identifier: "INFRA", NameCn: "基础设施", NameEn: "INFRA", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("create subsystem failed: %v", err)
	}
	fg := models.PlatformArchElement{Identifier: "LOG_GRP", NameCn: "日志组", NameEn: "LOG_GRP", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	if err := db.Create(&fg).Error; err != nil {
		t.Fatalf("create functional group failed: %v", err)
	}
	mod := models.PlatformArchElement{Identifier: "LOG_MOD", NameCn: "日志模块", NameEn: "LOG_MOD", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	if err := db.Create(&mod).Error; err != nil {
		t.Fatalf("create module failed: %v", err)
	}
	_, _ = models.EnsureArchProfile(db, 0, mod, 1)
	svc := models.ModuleService{
		ProductID:        0,
		ModuleElementID:  models.UintPtr(mod.ID),
		ServiceName:      "CLS_Log-1",
		ProtoServiceName: "dophi.v1.LogService",
		IsNoiseService:   true,
		DiffIgnorePaths:  datatypes.JSON("[]"),
	}
	if err := db.Create(&svc).Error; err != nil {
		t.Fatalf("create module service failed: %v", err)
	}

	// 3. 追加全局规则并验证大小写去重
	cfg, err = AppendGlobalNoiseRule(ctx, db, "*MonitorService*", "admin")
	if err != nil {
		t.Fatalf("AppendGlobalNoiseRule failed: %v", err)
	}
	cfg, err = AppendGlobalNoiseRule(ctx, db, "*monitorservice*", "admin")
	if err != nil {
		t.Fatalf("AppendGlobalNoiseRule duplicate failed: %v", err)
	}
	if len(cfg.GlobalRules) != 1 || cfg.GlobalRules[0] != "*MonitorService*" {
		t.Fatalf("unexpected GlobalRules: %v", cfg.GlobalRules)
	}
	if len(cfg.MarkedServices) != 1 || cfg.MarkedServices[0].ModuleName != "日志模块" {
		t.Fatalf("unexpected MarkedServices: %+v", cfg.MarkedServices)
	}
	if len(cfg.EffectiveRules) != 3 {
		t.Fatalf("expected 3 merged effective rules, got %v", cfg.EffectiveRules)
	}
}

func TestBuildNoiseSQLFilter_EscapesWildcards(t *testing.T) {
	clause, args := BuildNoiseSQLFilter([]string{"DH_Log*", "MonitorSvc:Ping"})
	if clause == "" {
		t.Fatalf("expected non-empty SQL clause")
	}
	if len(args) != 6 {
		t.Fatalf("expected 6 args, got %d (%v)", len(args), args)
	}
	if !strings.Contains(clause, `ESCAPE '\'`) {
		t.Fatalf("expected ESCAPE clause, got %s", clause)
	}
	if args[0] != `DH\_Log%` {
		t.Fatalf("expected escaped underscore and wildcard, got %v", args[0])
	}
}

func TestBuildNoiseSQLFilter_MatchesNoiseMatcherParity(t *testing.T) {
	db := setupNoiseTestDB(t)

	now := time.Now().UTC()
	pm := &models.PartitionManager{}
	if _, err := pm.EnsureDailyPartition(db, now); err != nil {
		t.Fatalf("EnsureDailyPartition failed: %v", err)
	}

	rules := []string{"LogService", "AuditService:Ping"}
	matcher := agentproto.NewNoiseMatcher(rules)

	samples := []struct {
		svc string
		op  string
	}{
		{"LogService", "WriteLog"},
		{"LogService-Local", "WriteLog"},
		{"LogService-0-52341", "WriteLog"},
		{"MyLogService-Local", "WriteLog"},
		{"demo.log.LogService-Local", "WriteLog"},
		{"AuditService-Local", "Ping"},
		{"AuditService-Local", "Query"},
		{"OrderService-OrderService", "CreateOrder"},
	}

	for i, s := range samples {
		rec := models.RpcRecord{
			CreatedAt:       now,
			SessionID:       1,
			SeqNo:           int64(i + 1),
			AgentID:         1,
			ProcessID:       1,
			CapturedPID:     100,
			ConnKey:         "c1",
			Direction:       models.RpcDirIngress,
			ExchangeType:    models.ExchangeUnary,
			SrcAddr:         "127.0.0.1:1000",
			DstAddr:         "127.0.0.1:2000",
			ReqCapturedAtNs: now.UnixNano() + int64(i+1),
			ServiceName:     s.svc,
			Operation:       s.op,
		}
		if err := db.Create(&rec).Error; err != nil {
			t.Fatalf("create RpcRecord %v: %v", s, err)
		}
	}

	clause, args := BuildNoiseSQLFilter(rules)
	if clause == "" {
		t.Fatalf("expected non-empty SQL clause")
	}

	var matched []models.RpcRecord
	if err := db.Where(clause, args...).Order("seq_no ASC").Find(&matched).Error; err != nil {
		t.Fatalf("query with BuildNoiseSQLFilter failed: %v", err)
	}

	gotMatched := make(map[string]bool, len(matched))
	for _, r := range matched {
		gotMatched[r.ServiceName+":"+r.Operation] = true
	}

	for _, s := range samples {
		key := s.svc + ":" + s.op
		want := matcher.Match(s.svc, s.op)
		if gotMatched[key] != want {
			t.Errorf("parity mismatch for %s: SQL=%v, NoiseMatcher=%v", key, gotMatched[key], want)
		}
	}
}

func TestDetectNoiseRuleDependencyConflicts(t *testing.T) {
	db := setupNoiseTestDB(t)
	ctx := context.Background()

	prod := models.PlatformArchElement{Identifier: "PROD_DEP", NameCn: "依赖测试产品", NameEn: "PROD_DEP", Type: models.ArchElemTypeProduct}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create prod: %v", err)
	}
	sub := models.PlatformArchElement{Identifier: "SUB_DEP", NameCn: "子系统", NameEn: "SUB_DEP", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	_ = db.Create(&sub).Error
	fg := models.PlatformArchElement{Identifier: "FG_DEP", NameCn: "组", NameEn: "FG_DEP", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	_ = db.Create(&fg).Error
	modA := models.PlatformArchElement{Identifier: "MOD_A", NameCn: "调用方", NameEn: "MOD_A", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	modB := models.PlatformArchElement{Identifier: "MOD_B", NameCn: "提供方", NameEn: "MOD_B", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	_ = db.Create(&modA).Error
	_ = db.Create(&modB).Error

	svc := models.ModuleService{
		ProductID:        prod.ID,
		ModuleElementID:  models.UintPtr(modB.ID),
		ServiceName:      "SyncControlService-SCMA_MAIN_M",
		ProtoServiceName: "dophi.sc.SyncControlService",
		DiffIgnorePaths:  datatypes.JSON("[]"),
	}
	if err := db.Create(&svc).Error; err != nil {
		t.Fatalf("create svc: %v", err)
	}
	dep := models.ModuleDependency{
		ProductID:         prod.ID,
		ConsumerElementID: modA.ID,
		ServiceID:         &svc.ID,
		ProviderElementID: &modB.ID,
	}
	if err := db.Create(&dep).Error; err != nil {
		t.Fatalf("create dep: %v", err)
	}

	conflicts, err := DetectNoiseRuleDependencyConflicts(ctx, db, prod.ID, []string{"*LogService*", "*SyncControlService*"})
	if err != nil {
		t.Fatalf("DetectNoiseRuleDependencyConflicts failed: %v", err)
	}
	if len(conflicts) != 1 || conflicts[0].ServiceName != "SyncControlService-SCMA_MAIN_M" || conflicts[0].ConsumerCount != 1 {
		t.Fatalf("unexpected conflicts: %+v", conflicts)
	}

	none, err := DetectNoiseRuleDependencyConflicts(ctx, db, prod.ID, []string{"*LogService*"})
	if err != nil || len(none) != 0 {
		t.Fatalf("expected 0 conflicts for *LogService*, got %+v err=%v", none, err)
	}
}
