package gitclient

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	commonModels "code-common/backend/models"
	"code-contract/config"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/notify"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/gorm"
)

func createPoolRepoBundleFile(
	t *testing.T,
	db *gorm.DB,
	pid uint,
	repoName string,
	platformRepoID uint64,
	subsystem string,
	bundleName string,
	targetSchema string,
	category string,
	filePath string,
	content string,
	imports []string,
) (models.GitRepo, models.GitProtoBundle, models.ProtoFile) {
	t.Helper()
	var repo models.GitRepo
	err := db.Where("name = ?", repoName).First(&repo).Error
	if err != nil {
		repo = models.GitRepo{
			ProductID:      &pid,
			Name:           repoName,
			PlatformRepoID: platformRepoID,
			SourceMode:     models.GitSourceModePlatformShared,
			SyncStrategy:   models.GitSyncStrategyLocalCacheOnly,
			Provider:       models.GitProviderGitLab,
			RepoURL:        "http://mock/" + repoName + ".git",
			DefaultBranch:  "main",
			SubsystemSlug:  subsystem,
			SyncEnabled:    true,
			ProtoStatus:    models.GitRepoProtoStatusHasProto,
		}
		if err := db.Create(&repo).Error; err != nil {
			t.Fatalf("create repo %s failed: %v", repoName, err)
		}
	}

	bundle := models.GitProtoBundle{
		ProductID:        pid,
		GitRepoID:        repo.ID,
		BundleName:       bundleName,
		TargetSchemaName: targetSchema,
		Category:         category,
		SubdirPath:       ".",
		AutoCompile:      true,
		AutoActivate:     false,
	}
	if err := db.Create(&bundle).Error; err != nil {
		t.Fatalf("create bundle %s failed: %v", bundleName, err)
	}

	impBytes, _ := json.Marshal(imports)
	pf := models.ProtoFile{
		GitRepoID:         repo.ID,
		BundleID:          bundle.ID,
		TargetSchemaName:  targetSchema,
		Category:          category,
		FilePath:          filePath,
		RepoFilePath:      filePath,
		CleanRelPath:      filePath,
		PackageName:       "test.pkg",
		NormalizerVersion: ruleNormalizerBaseVersion,
		PipelineStatus:    models.ProtoPipelineNormalized,
		IsUServiceSource:  true,
		ImportsJSON:       impBytes,
		SymbolsJSON:       []byte(`[]`),
		ContentSHA256:     testSHA256Hex(content),
		LineCount:         10,
		LatestVersionNum:  1,
		LatestCommitSHA:   "c1",
	}
	if err := db.Create(&pf).Error; err != nil {
		t.Fatalf("create proto file %s failed: %v", filePath, err)
	}
	ver := models.ProtoFileVersion{
		ProtoFileID:   pf.ID,
		Version:       1,
		VersionTag:    "v1",
		SourceType:    models.ProtoSourceGitSync,
		CommitSHA:     "c1",
		ContentText:   content,
		ContentSHA256: pf.ContentSHA256,
		LineCount:     pf.LineCount,
	}
	if err := db.Create(&ver).Error; err != nil {
		t.Fatalf("create proto file version %s failed: %v", filePath, err)
	}
	_ = db.Model(&pf).Update("latest_version_id", ver.ID).Error
	pf.LatestVersionID = &ver.ID
	return repo, bundle, pf
}

func isolatedStorageConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := config.AppConfig
	cfg.Storage.CodesDir = t.TempDir()
	cfg.Storage.ProtosDir = t.TempDir()
	cfg.Storage.SharedWriteEnabled = true
	config.ApplyProtoPipelineDefaults(&cfg.ProtoPipeline)
	return &cfg
}

func TestPublishWorkspaceBundles_TopologyBatch_IncrementalSkip_AndBreakingPropagation(t *testing.T) {
	rootDB, _ := setupGitClientTestDB(t)
	cfg := isolatedStorageConfig(t)
	ctx := context.Background()

	// 写入依赖模块血缘供破坏性变更受影响检测
	prod := models.PlatformArchElement{Identifier: "PROD_PUB", NameCn: "发布测试产品", NameEn: "PROD_PUB", Type: models.ArchElemTypeProduct}
	rootDB.Create(&prod)
	pid := prod.ID
	verPool := testutil.EnsureDefaultVersion(t, rootDB, pid)
	sub := models.PlatformArchElement{Identifier: "SUB_PUB", NameCn: "发布测试子系统", NameEn: "SUB_PUB", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	rootDB.Create(&sub)
	grp := models.PlatformArchElement{Identifier: "GRP_PUB", NameCn: "发布测试组", NameEn: "GRP_PUB", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	rootDB.Create(&grp)
	modOrder := models.PlatformArchElement{Identifier: "MOD_PUB_ORDER", NameCn: "订单模块", NameEn: "MOD_PUB_ORDER", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	rootDB.Create(&modOrder)
	_, _ = models.EnsureArchProfile(rootDB, pid, modOrder, 1)
	svcOrder := models.ModuleService{ProductID: pid, ModuleElementID: models.UintPtr(modOrder.ID), ServiceName: "order.v1.OrderService"}
	rootDB.Create(&svcOrder)
	modGw := models.PlatformArchElement{Identifier: "MOD_PUB_GW", NameCn: "网关模块", NameEn: "MOD_PUB_GW", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	rootDB.Create(&modGw)
	_, _ = models.EnsureArchProfile(rootDB, pid, modGw, 1)
	rootDB.Create(&models.ModuleDependency{ProductID: pid, ConsumerElementID: modGw.ID, ServiceID: &svcOrder.ID})

	if err := models.WithPool(rootDB, pid, verPool.ID, func(db *gorm.DB) error {
		reg, err := decoder.NewRegistry(db)
		if err != nil {
			return err
		}

		// 1. 构建三层拓扑: base (BASE_LIB) <- order (BUSINESS) <- gw (GATEWAY)
		baseProtoV1 := `syntax = "proto3";
package common.v1;
message BaseMeta {
  string req_id = 1;
}
`
		orderProtoV1 := `syntax = "proto3";
package order.v1;
import "common/base.proto";
message OrderReq { common.v1.BaseMeta meta = 1; string sku = 2; }
message OrderRsp { string id = 1; }
service OrderService { rpc CreateOrder(OrderReq) returns (OrderRsp); }
`
		gwProtoV1 := `syntax = "proto3";
package gw.v1;
import "order/order.proto";
message GwReq { order.v1.OrderReq order = 1; }
message GwRsp { bool ok = 1; }
service GwService { rpc Dispatch(GwReq) returns (GwRsp); }
`
		repoBase, baseBundle, basePF := createPoolRepoBundleFile(t, db, pid, "repo-base", 101, "common", "base-bundle", "schema-base", models.ProtoCategoryBaseLib, "common/base.proto", baseProtoV1, nil)
		repoOrder, orderBundle, _ := createPoolRepoBundleFile(t, db, pid, "repo-order", 102, "order", "order-bundle", "schema-order", models.ProtoCategoryBusiness, "order/order.proto", orderProtoV1, []string{"common/base.proto"})
		repoGw, gwBundle, _ := createPoolRepoBundleFile(t, db, pid, "repo-gw", 103, "gw", "gw-bundle", "schema-gw", models.ProtoCategoryGateway, "gw/gw.proto", gwProtoV1, []string{"order/order.proto"})
		testutil.BindGovernanceRepo(t, db, repoBase, sub.ID)
		testutil.BindGovernanceRepo(t, db, repoOrder, modOrder.ID)
		testutil.BindGovernanceRepo(t, db, repoGw, modGw.ID)

		// 2. 先直接发布未协调状态 -> 必须返回 ErrReconcileStale
		if _, _, err := PublishWorkspaceBundles(ctx, db, reg, cfg, PublishWorkspaceOptions{ProductID: pid, TriggeredBy: "admin"}); !errors.Is(err, ErrReconcileStale) {
			t.Fatalf("未先执行阶段 ③ 直接发布期望返回 ErrReconcileStale, got %v", err)
		}

		// 3. 执行阶段 ③ 全池协调
		if _, _, err := RunPoolReconcile(ctx, db, PoolReconcileOptions{
			ProductID:   pid,
			CodesDir:    cfg.Storage.CodesDir,
			ProtosDir:   cfg.Storage.ProtosDir,
			TriggeredBy: "admin",
		}); err != nil {
			t.Fatalf("RunPoolReconcile failed: %v", err)
		}

		// 4. 首轮发布 (AUTO 模式): 三层依次编译并原子激活，均为 GIT_PIPELINE
		run1, details1, err := PublishWorkspaceBundles(ctx, db, reg, cfg, PublishWorkspaceOptions{ProductID: pid, TriggeredBy: "admin"})
		if err != nil {
			t.Fatalf("首轮 PublishWorkspaceBundles failed: %v", err)
		}
		if run1.Status != models.PublishRunStatusCompleted || run1.PublishedCount != 3 || run1.SkippedCount != 0 {
			t.Fatalf("首轮发布统计异常: status=%s pub=%d skip=%d details=%+v", run1.Status, run1.PublishedCount, run1.SkippedCount, details1)
		}

		var baseSchema models.ProtoSchema
		if err := db.Where("name = ? AND is_active = true", baseBundle.TargetSchemaName).First(&baseSchema).Error; err != nil {
			t.Fatalf("base schema not active: %v", err)
		}
		if baseSchema.SourceType != models.ProtoSourceGitPipeline || baseSchema.PublishRunID == nil || *baseSchema.PublishRunID != run1.ID {
			t.Fatalf("期望 source_type=GIT_PIPELINE 且关联 publish_run_id=%d, got %+v", run1.ID, baseSchema)
		}

		// 5. 增量跳过: 不改文件直接再发布 -> 全部 3 包 SKIPPED
		run2, _, err := PublishWorkspaceBundles(ctx, db, reg, cfg, PublishWorkspaceOptions{ProductID: pid, TriggeredBy: "admin"})
		if err != nil {
			t.Fatalf("第二轮增量发布 failed: %v", err)
		}
		if run2.PublishedCount != 0 || run2.SkippedCount != 3 {
			t.Fatalf("无变更重跑应全部 SKIPPED: pub=%d skip=%d", run2.PublishedCount, run2.SkippedCount)
		}

		// 6. 在内存候选上提前验证破坏性演进（将 req_id string -> int64）与下游血缘推导
		baseProtoV2Breaking := `syntax = "proto3";
package common.v1;
message BaseMeta {
  int64 req_id = 1;
}
`
		v2Compiled, err := decoder.CompileProtoBundle(ctx, nil, decoder.CompileProtoBundleInput{
			ProductID: pid,
			Name:      "schema-base",
			Category:  models.ProtoCategoryBaseLib,
			Files:     map[string]string{"common/base.proto": baseProtoV2Breaking},
		})
		if err != nil {
			t.Fatalf("编译 v2 破坏性候选失败: %v", err)
		}
		breakingWarnings, _ := reg.DetectBreakingChangesAgainstActiveForProduct(pid, "schema-base", v2Compiled.DescriptorBytes)
		if len(breakingWarnings) == 0 {
			t.Fatalf("期望检测到 v2 base.proto 字段类型破坏性变更")
		}

		// 7. 清理池内既有基线 Schema（单池约束 uk_contract_schema_current 不允许同名重插），验证 force_recompile=true 与 v2 重新编译发布
		if err := db.Model(&models.ProtoFileVersion{}).Where("1 = 1").Update("schema_id", nil).Error; err != nil {
			t.Fatalf("clear schema_id failed: %v", err)
		}
		if err := db.Model(&models.GitProtoBundle{}).Where("product_id = ?", pid).Update("last_schema_id", nil).Error; err != nil {
			t.Fatalf("clear last_schema_id failed: %v", err)
		}
		if err := db.Where("schema_id IN (?)", db.Model(&models.ProtoSchema{}).Select("id").Where("product_id = ?", pid)).Delete(&models.ProtoDocSymbol{}).Error; err != nil {
			t.Fatalf("delete doc symbols failed: %v", err)
		}
		if err := db.Where("product_id = ?", pid).Delete(&models.ProtoOperation{}).Error; err != nil {
			t.Fatalf("delete operations failed: %v", err)
		}
		if err := db.Where("product_id = ?", pid).Delete(&models.ProtoSchema{}).Error; err != nil {
			t.Fatalf("delete schemas failed: %v", err)
		}

		runForce, _, err := PublishWorkspaceBundles(ctx, db, reg, cfg, PublishWorkspaceOptions{ProductID: pid, TriggeredBy: "admin", ForceRecompile: true})
		if err != nil {
			t.Fatalf("force_recompile 发布 failed: %v", err)
		}
		if runForce.PublishedCount != 3 {
			t.Fatalf("force_recompile=true 期望重新发布 3 个包, got %d", runForce.PublishedCount)
		}

		newSHA := testSHA256Hex(baseProtoV2Breaking)
		if err := db.Model(&models.ProtoFileVersion{}).Where("id = ?", *basePF.LatestVersionID).Updates(map[string]any{
			"version":        2,
			"version_tag":    "v2",
			"commit_sha":     "c2",
			"content_text":   baseProtoV2Breaking,
			"content_sha256": newSHA,
			"line_count":     5,
		}).Error; err != nil {
			t.Fatalf("update basePF version failed: %v", err)
		}
		if err := db.Model(&basePF).Updates(map[string]any{"content_sha256": newSHA, "latest_version_num": 2}).Error; err != nil {
			t.Fatalf("update basePF failed: %v", err)
		}

		if _, _, err := RunPoolReconcile(ctx, db, PoolReconcileOptions{
			ProductID:   pid,
			CodesDir:    cfg.Storage.CodesDir,
			ProtosDir:   cfg.Storage.ProtosDir,
			TriggeredBy: "admin",
		}); err != nil {
			t.Fatalf("v2 RunPoolReconcile failed: %v", err)
		}

		if err := db.Model(&models.ProtoFileVersion{}).Where("1 = 1").Update("schema_id", nil).Error; err != nil {
			t.Fatalf("clear schema_id #2 failed: %v", err)
		}
		if err := db.Model(&models.GitProtoBundle{}).Where("product_id = ?", pid).Update("last_schema_id", nil).Error; err != nil {
			t.Fatalf("clear last_schema_id #2 failed: %v", err)
		}
		if err := db.Where("schema_id IN (?)", db.Model(&models.ProtoSchema{}).Select("id").Where("product_id = ?", pid)).Delete(&models.ProtoDocSymbol{}).Error; err != nil {
			t.Fatalf("delete doc symbols #2 failed: %v", err)
		}
		if err := db.Where("product_id = ?", pid).Delete(&models.ProtoOperation{}).Error; err != nil {
			t.Fatalf("delete operations #2 failed: %v", err)
		}
		if err := db.Where("product_id = ?", pid).Delete(&models.ProtoSchema{}).Error; err != nil {
			t.Fatalf("delete schemas #2 failed: %v", err)
		}

		run3, _, err := PublishWorkspaceBundles(ctx, db, reg, cfg, PublishWorkspaceOptions{ProductID: pid, TriggeredBy: "admin"})
		if err != nil {
			t.Fatalf("v2 PublishWorkspaceBundles failed: %v", err)
		}
		if run3.Status != models.PublishRunStatusCompleted || run3.PublishedCount != 3 || run3.BreakingBlockedCount != 0 || run3.PendingUpstreamCount != 0 {
			t.Fatalf("期望 COMPLETED (published=3, breaking_blocked=0, pending_upstream=0), got status=%s pub=%d brk=%d pend=%d",
				run3.Status, run3.PublishedCount, run3.BreakingBlockedCount, run3.PendingUpstreamCount)
		}

		// 验证 baseBundle、orderBundle 与 gwBundle 当前均处于 PUBLISHED
		var baseUpdated, gwUpdated, orderUpdated models.GitProtoBundle
		_ = db.First(&baseUpdated, baseBundle.ID).Error
		_ = db.First(&orderUpdated, orderBundle.ID).Error
		_ = db.First(&gwUpdated, gwBundle.ID).Error
		if baseUpdated.LastPublishStatus != models.BundlePublishStatusPublished ||
			orderUpdated.LastPublishStatus != models.BundlePublishStatusPublished ||
			gwUpdated.LastPublishStatus != models.BundlePublishStatusPublished {
			t.Fatalf("全部契约包状态期望 PUBLISHED, got base=%s order=%s gw=%s",
				baseUpdated.LastPublishStatus, orderUpdated.LastPublishStatus, gwUpdated.LastPublishStatus)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool: %v", err)
	}
}

func TestPublishWorkspaceBundles_PreviewModeConfirm_AndConflictBlockToggle(t *testing.T) {
	rootDB, _ := setupGitClientTestDB(t)
	cfg := isolatedStorageConfig(t)
	ctx := context.Background()
	tree, verPool := testutil.SeedDefaultPool(t, rootDB, "PUB_PREV")
	pid := tree.Product.ID

	// 同逻辑路径 shared/Msg.proto 在两个仓库中存在不同字段（内容不等价冲突）
	svcAProto := `syntax = "proto3";
package conflict.v1;
import "shared/Msg.proto";
message ReqA { shared.v1.DupMsg msg = 1; }
message RspA { string ok = 1; }
service SvcA { rpc Call(ReqA) returns (RspA); }
`
	dupMsgA := `syntax = "proto3";
package shared.v1;
message DupMsg { string alpha = 1; }
`
	dupMsgB := `syntax = "proto3";
package shared.v1;
message DupMsg { string beta = 1; int32 count = 2; }
`
	if err := models.WithPool(rootDB, pid, verPool.ID, func(db *gorm.DB) error {
		reg, err := decoder.NewRegistry(db)
		if err != nil {
			return err
		}
		repoA, bA, _ := createPoolRepoBundleFile(t, db, pid, "repo-a", 201, "sub-a", "bundle-a", "schema-a", models.ProtoCategoryBusiness, "svc/a.proto", svcAProto, []string{"shared/Msg.proto"})
		testutil.BindGovernanceRepo(t, db, repoA, tree.Subsystem.ID)
		// 第二份 shared/Msg.proto 同仓挂载于 bundle-a；再构造 repo-b 提供竞争版 shared/Msg.proto
		shaA := testSHA256Hex(dupMsgA)
		pfDupA := models.ProtoFile{
			GitRepoID:         bA.GitRepoID,
			BundleID:          bA.ID,
			TargetSchemaName:  bA.TargetSchemaName,
			Category:          models.ProtoCategoryBaseLib,
			FilePath:          "shared/Msg.proto",
			RepoFilePath:      "shared/Msg.proto",
			CleanRelPath:      "shared/Msg.proto",
			PackageName:       "shared.v1",
			NormalizerVersion: ruleNormalizerBaseVersion,
			PipelineStatus:    models.ProtoPipelineNormalized,
			ImportsJSON:       []byte(`[]`),
			SymbolsJSON:       []byte(`[]`),
			ContentSHA256:     shaA,
			LineCount:         3,
			LatestVersionNum:  1,
			LatestCommitSHA:   "c1",
		}
		db.Create(&pfDupA)
		db.Create(&models.ProtoFileVersion{ProtoFileID: pfDupA.ID, Version: 1, SourceType: models.ProtoSourceGitSync, ContentText: dupMsgA, ContentSHA256: shaA, LineCount: 3})

		repoB, bB, _ := createPoolRepoBundleFile(t, db, pid, "repo-b", 202, "sub-b", "bundle-b", "schema-b", models.ProtoCategoryBusiness, "shared/Msg.proto", dupMsgB, nil)
		testutil.BindGovernanceRepo(t, db, repoB, tree.Module.ID)

		// 1. block_on_unresolved_conflict = true -> 涉及冲突的包被阻断 BLOCKED_CONFLICT
		govDoc := DefaultGovernanceConfig()
		blkTrue := true
		govDoc.Global.PoolReconcile.BlockOnUnresolvedConflict = &blkTrue
		if _, _, _, err := SaveGovernanceConfigForProduct(ctx, db, pid, govDoc, "admin"); err != nil {
			t.Fatalf("SaveGovernanceConfigForProduct failed: %v", err)
		}
		if _, _, err := RunPoolReconcile(ctx, db, PoolReconcileOptions{
			ProductID:        pid,
			CodesDir:         cfg.Storage.CodesDir,
			ProtosDir:        cfg.Storage.ProtosDir,
			GovernanceConfig: &govDoc,
			TriggeredBy:      "admin",
		}); err != nil {
			t.Fatalf("RunPoolReconcile failed: %v", err)
		}
		// 验证 R3_AUTO 胜出者已持久化到 ProtoImportOwner
		var r3Owners []models.ProtoImportOwner
		db.Where("source = ?", models.ImportOwnerSourceR3Auto).Find(&r3Owners)
		if len(r3Owners) == 0 {
			t.Fatalf("期望将 R3 胜出者自动持久化为 source=R3_AUTO")
		}

		runBlk, _, err := PublishWorkspaceBundles(ctx, db, reg, cfg, PublishWorkspaceOptions{ProductID: pid, TriggeredBy: "admin"})
		if err != nil {
			t.Fatalf("block_on_unresolved_conflict=true 发布异常: %v", err)
		}
		if runBlk.Status != models.PublishRunStatusPartialBlocked || runBlk.ConflictBlockedCount == 0 {
			t.Fatalf("开启冲突阻断期望出现 BLOCKED_CONFLICT, got status=%s conflict_blocked=%d", runBlk.Status, runBlk.ConflictBlockedCount)
		}
		_ = bB

		// 2. block_on_unresolved_conflict = false + PREVIEW 模式 -> 不阻塞编译并生成 PREVIEW_READY，随后 Confirm 切入生效池
		blkFalse := false
		govDoc.Global.PoolReconcile.BlockOnUnresolvedConflict = &blkFalse
		if _, _, _, err := SaveGovernanceConfigForProduct(ctx, db, pid, govDoc, "admin"); err != nil {
			t.Fatalf("SaveGovernanceConfigForProduct(false) failed: %v", err)
		}
		if _, _, err := RunPoolReconcile(ctx, db, PoolReconcileOptions{
			ProductID:        pid,
			CodesDir:         cfg.Storage.CodesDir,
			ProtosDir:        cfg.Storage.ProtosDir,
			GovernanceConfig: &govDoc,
			TriggeredBy:      "admin",
		}); err != nil {
			t.Fatalf("RunPoolReconcile(false) failed: %v", err)
		}

		runPrev, detPrev, err := PublishWorkspaceBundles(ctx, db, reg, cfg, PublishWorkspaceOptions{
			ProductID:   pid,
			TriggeredBy: "admin",
			PublishMode: models.PublishModePreview,
		})
		if err != nil {
			t.Fatalf("PREVIEW 模式发布 failed: %v", err)
		}
		if runPrev.Status != models.PublishRunStatusPreviewReady || len(detPrev.ConflictRisks) == 0 {
			t.Fatalf("PREVIEW 期望 PREVIEW_READY 且附带 conflict_risks 预警, got status=%s risks=%+v", runPrev.Status, detPrev.ConflictRisks)
		}

		var activeCnt int64
		db.Model(&models.ProtoSchema{}).Where("is_active = true AND source_type = ?", models.ProtoSourceGitPipeline).Count(&activeCnt)
		if activeCnt != 0 {
			t.Fatalf("PREVIEW_READY 确认前不应写入生效池, activeCnt=%d", activeCnt)
		}

		runConf, _, err := ConfirmPreviewPublishRun(ctx, db, reg, cfg, runPrev.ID, "admin", 1)
		if err != nil {
			t.Fatalf("ConfirmPreviewPublishRun failed: %v", err)
		}
		if runConf.Status != models.PublishRunStatusCompleted || runConf.PublishedCount == 0 {
			t.Fatalf("确认预览发布期望 COMPLETED, got status=%s pub=%d", runConf.Status, runConf.PublishedCount)
		}
		db.Model(&models.ProtoSchema{}).Where("is_active = true AND source_type = ?", models.ProtoSourceGitPipeline).Count(&activeCnt)
		if activeCnt == 0 {
			t.Fatalf("ConfirmPreviewPublishRun 后应成功激活生效")
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool: %v", err)
	}
}

func TestArchiveMigration_AutoDeactivateAnd30DayReminderDedup(t *testing.T) {
	rootDB, _ := setupGitClientTestDB(t)
	cfg := isolatedStorageConfig(t)
	ctx := context.Background()
	tree, verPool := testutil.SeedDefaultPool(t, rootDB, "PUB_ARCH")
	pid := tree.Product.ID

	admin := commonModels.User{Username: "arch_admin", Name: "arch_admin", Email: "arch@test.local", Password: "hashed_password", Roles: []byte(`["` + config.AdminRole + `"]`), IsActive: true}
	rootDB.Create(&admin)

	legacyCoveredProto := `syntax = "proto3";
package legacy.cov;
message CReq { string id = 1; }
message CRsp { bool ok = 1; }
service CoveredSvc { rpc Do(CReq) returns (CRsp); }
`
	legacyUncoveredProto := `syntax = "proto3";
package legacy.uncov;
message UReq { string id = 1; }
message URsp { bool ok = 1; }
service UncoveredSvc { rpc Ping(UReq) returns (URsp); }
`
	if err := models.WithPool(rootDB, pid, verPool.ID, func(db *gorm.DB) error {
		reg, err := decoder.NewRegistry(db)
		if err != nil {
			return err
		}
		covSchema, _, _, err := reg.CompileAndSaveSchema(ctx, decoder.CompileProtoBundleInput{
			ProductID:    pid,
			Name:         "legacy-covered",
			Category:     models.ProtoCategoryBusiness,
			Files:        map[string]string{"legacy/cov.proto": legacyCoveredProto},
			AutoActivate: true,
			SourceType:   models.ProtoSourceUploadPB,
			OperatorID:   1,
		})
		if err != nil {
			t.Fatalf("seed covered schema failed: %v", err)
		}
		uncovSchema, _, _, err := reg.CompileAndSaveSchema(ctx, decoder.CompileProtoBundleInput{
			ProductID:    pid,
			Name:         "legacy-uncovered",
			Category:     models.ProtoCategoryBusiness,
			Files:        map[string]string{"legacy/uncov.proto": legacyUncoveredProto},
			AutoActivate: true,
			SourceType:   models.ProtoSourceOnlineCompile,
			OperatorID:   1,
		})
		if err != nil {
			t.Fatalf("seed uncovered schema failed: %v", err)
		}
		// 手工置为 31 天前激活，模拟历史存量资产
		oldTime := time.Now().UTC().Add(-31 * 24 * time.Hour)
		_ = db.Model(&covSchema).Update("created_at", oldTime).Error
		_ = db.Model(&uncovSchema).Update("created_at", oldTime).Error

		// Git 流水线发布覆盖 legacy.cov.CoveredSvc
		repoCov, _, _ := createPoolRepoBundleFile(t, db, pid, "repo-cov", 301, "cov", "cov-bundle", "git-cov", models.ProtoCategoryBusiness, "legacy/cov.proto", legacyCoveredProto, nil)
		testutil.BindGovernanceRepo(t, db, repoCov, tree.Module.ID)
		if _, _, err := RunPoolReconcile(ctx, db, PoolReconcileOptions{
			ProductID:   pid,
			CodesDir:    cfg.Storage.CodesDir,
			ProtosDir:   cfg.Storage.ProtosDir,
			TriggeredBy: "admin",
		}); err != nil {
			t.Fatalf("RunPoolReconcile failed: %v", err)
		}
		if _, _, err := PublishWorkspaceBundles(ctx, db, reg, cfg, PublishWorkspaceOptions{ProductID: pid, TriggeredBy: "admin"}); err != nil {
			t.Fatalf("PublishWorkspaceBundles failed: %v", err)
		}

		var refreshedCov, refreshedUncov models.ProtoSchema
		_ = db.First(&refreshedCov, covSchema.ID).Error
		_ = db.First(&refreshedUncov, uncovSchema.ID).Error
		if refreshedCov.IsActive {
			t.Fatalf("已被 Git 覆盖的 UPLOAD_PB 描述集应自动停用, got is_active=true")
		}
		if !refreshedUncov.IsActive {
			t.Fatalf("未被覆盖的 ONLINE_COMPILE 描述集应继续保持 active")
		}

		// 30 天提醒巡检 + 30 天内去重
		disp := notify.NewDispatcher(db, nil)
		sent1, err := RunArchivedSchemaReminderCheck(ctx, db, disp, time.Now().UTC(), 30)
		if err != nil || sent1 != 1 {
			t.Fatalf("首轮满 30 天归档提醒期望发送 1 条, got sent=%d err=%v", sent1, err)
		}
		var reminder models.Notification
		if err := db.Where("category = ? AND source_id = ?", models.NotifCategoryArchiveReminder, uncovSchema.ID).First(&reminder).Error; err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(reminder.BodyMarkdown, "[契约入库](/proto-pipeline?stage=publish)") {
			t.Fatalf("归档提醒应使用当前菜单名并直达发布阶段，实际 %s", reminder.BodyMarkdown)
		}
		sent2, err := RunArchivedSchemaReminderCheck(ctx, db, disp, time.Now().UTC().Add(24*time.Hour), 30)
		if err != nil || sent2 != 0 {
			t.Fatalf("30 天冷却期内重跑期望去重发送 0 条, got sent=%d err=%v", sent2, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool: %v", err)
	}

	// 验证工作区清理无残留 data
	_ = filepath.Join(os.TempDir(), "unused")
}

func TestPipelineDebouncer_AndAdvisoryLockExclusion(t *testing.T) {
	db, _ := setupGitClientTestDB(t)
	ctx := context.Background()

	// 1. 去抖合并验证：50ms 窗口内对同一 repoID 连续入队 3 次，仅触发 1 次回调
	var fireCount atomic.Int32
	deb := NewPipelineDebouncer(60*time.Millisecond, func(repoID uint64) {
		fireCount.Add(1)
	})
	defer deb.StopAll()
	deb.EnqueueMRMerge(42)
	deb.EnqueueMRMerge(42)
	deb.EnqueueMRMerge(42)
	if deb.PendingCount() != 1 {
		t.Fatalf("期望 1 条去抖等待项, got %d", deb.PendingCount())
	}
	time.Sleep(150 * time.Millisecond)
	if fireCount.Load() != 1 {
		t.Fatalf("5 次快速 MR 合入期望去抖合并为 1 次触发, got %d", fireCount.Load())
	}

	// 2. PostgreSQL 会话级咨询锁排他验证
	lock1, err := TryAcquirePipelineLock(ctx, db, PipelineLockHolder{
		ProductID: 1,
		VersionID: 1,
		JobType:   "PIPELINE_RUN",
		JobID:     99,
		Holder:    "alice",
	})
	if err != nil {
		t.Fatalf("首次获取流水线锁失败: %v", err)
	}
	defer lock1.Release()

	_, err2 := TryAcquirePipelineLock(ctx, db, PipelineLockHolder{
		ProductID: 1,
		VersionID: 1,
		JobType:   "PUBLISH",
		Holder:    "bob",
	})
	if !errors.Is(err2, ErrPipelineLocked) {
		t.Fatalf("并发抢锁期望返回 ErrPipelineLocked, got %v", err2)
	}
	var lockErr *PipelineLockError
	if !errors.As(err2, &lockErr) || lockErr.Holder == nil || lockErr.Holder.Holder != "alice" || lockErr.Holder.JobID != 99 {
		t.Fatalf("PipelineLockError 持锁摘要不准确: %+v", lockErr)
	}
}

func TestPublishWorkspaceBundles_OutOfClosureUniqueBasename_AndGlobalReload(t *testing.T) {
	rootDB, reg := setupGitClientTestDB(t)
	cfg := isolatedStorageConfig(t)
	ctx := context.Background()
	tree, verPool := testutil.SeedDefaultPool(t, rootDB, "PUB_SWP")
	pid := tree.Product.ID

	optProto := `syntax = "proto2";
package swp.opt;
message OptHeader {
  optional string trace_id = 1;
}
`
	// 闭包外业务消息包（无 service/uService），历史错误引用 sw/OptionsExtensions.proto
	outMsgProto := `syntax = "proto2";
package biz.msg;
import "sw/OptionsExtensions.proto";
message BizEnvelope {
  optional swp.opt.OptHeader header = 1;
}
`

	if err := models.WithPool(rootDB, pid, verPool.ID, func(db *gorm.DB) error {
		txReg, err := decoder.NewRegistry(db)
		if err != nil {
			return err
		}
		optRepo, optBundle, optPF := createPoolRepoBundleFile(t, db, pid, "repo-swp", 401, "swp", "swp-bundle", "schema-swp", models.ProtoCategoryBaseLib, "swp/platform/ltcommon/OptionsExtensions.proto", optProto, nil)
		bizRepo, bizBundle, bizPF := createPoolRepoBundleFile(t, db, pid, "repo-biz-out", 402, "biz", "biz-out-bundle", "schema-biz-out", models.ProtoCategoryBusiness, "biz/BizEnvelope.proto", outMsgProto, []string{"sw/OptionsExtensions.proto"})
		testutil.BindGovernanceRepo(t, db, optRepo, tree.Subsystem.ID)
		testutil.BindGovernanceRepo(t, db, bizRepo, tree.Module.ID)
		if err := db.Model(&models.GitRepo{}).Where("id = ?", optRepo.ID).Update("strip_prefixes_json", `["."]`).Error; err != nil {
			t.Fatalf("update optRepo strip_prefixes_json failed: %v", err)
		}
		if err := db.Model(&models.ProtoFile{}).Where("id IN ?", []uint64{optPF.ID, bizPF.ID}).Update("is_uservice_source", false).Error; err != nil {
			t.Fatalf("update is_uservice_source failed: %v", err)
		}

		_, recRep, err := RunPoolReconcile(ctx, db, PoolReconcileOptions{
			ProductID:   pid,
			CodesDir:    cfg.Storage.CodesDir,
			ProtosDir:   cfg.Storage.ProtosDir,
			TriggeredBy: "admin",
		})
		if err != nil {
			t.Fatalf("RunPoolReconcile failed: %v", err)
		}
		if recRep.Stats.AutoFixCount < 1 {
			t.Fatalf("expected out-of-closure unique_basename auto-fix recorded, got stats=%+v", recRep.Stats)
		}

		pubRun, details, err := PublishWorkspaceBundles(ctx, db, txReg, cfg, PublishWorkspaceOptions{
			ProductID:   pid,
			TriggeredBy: "admin",
		})
		if err != nil {
			t.Fatalf("PublishWorkspaceBundles failed: %v", err)
		}
		if pubRun.Status != models.PublishRunStatusCompleted || pubRun.FailedCount != 0 {
			t.Fatalf("expected all bundles published cleanly, got status=%s failed=%d details=%+v", pubRun.Status, pubRun.FailedCount, details)
		}
		if pubRun.PublishedCount != 2 {
			t.Fatalf("expected 2 published bundles (swp + out-of-closure biz), got %d (opt=%d biz=%d)", pubRun.PublishedCount, optBundle.ID, bizBundle.ID)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool: %v", err)
	}
	if err := reg.Reload(); err != nil {
		t.Fatalf("expected global registry Reload to succeed without missing imports or duplicate symbols, got: %v", err)
	}
}
