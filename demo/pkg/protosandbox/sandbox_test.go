package protosandbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"code-contract/config"
	"code-contract/internal/server/gitclient"
	"code-contract/internal/testutil"
	"code-contract/models"
)

func buildTestGovernanceDoc(codesDir string) gitclient.GovernanceConfigDoc {
	doc := gitclient.DefaultGovernanceConfig()
	doc.Global.SharedBaseSources = []gitclient.SharedBaseSourceSpec{
		{PathHint: filepath.Join(codesDir, filepath.FromSlash(SandboxSharedBaseRel)), Priority: 1},
	}
	doc.Global.ExcludeSubsystems = []string{"SBX-3M"}
	doc.Global.ExcludeGlobs = append(doc.Global.ExcludeGlobs,
		"**/alpha/**", "**/beta/**", "**/m1/**", "**/m2/**", "**/m3/**",
	)
	doc.Repos["sandbox-inventory-svc"] = gitclient.RepoGovernanceSpec{
		StripPrefixes: []string{"server/pg/proto/"},
	}
	return doc
}

func TestSandboxFixturesGenerateAndCollectStageA(t *testing.T) {
	ctx := context.Background()
	codesDir := filepath.Join(t.TempDir(), "codes")

	baseDir, err := WriteSharedBaseDir(codesDir)
	if err != nil {
		t.Fatalf("WriteSharedBaseDir failed: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(baseDir, "ltcommon", "pg", "OptionsExtensions.proto")); statErr != nil {
		t.Fatalf("missing OptionsExtensions.proto in %s: %v", baseDir, statErr)
	}

	fixtures := StandardFixtures()
	if len(fixtures) != 14 {
		t.Fatalf("expected 14 standard fixtures, got %d", len(fixtures))
	}

	doc := buildTestGovernanceDoc(codesDir)
	collectedCounts := make(map[string]int)

	for i, fx := range fixtures {
		localPath, sha, initErr := InitSandboxGitRepo(codesDir, fx)
		if initErr != nil {
			t.Fatalf("InitSandboxGitRepo(%s) failed: %v", fx.Name, initErr)
		}
		if fx.SkipLocalCache {
			if localPath != "" || sha != "" {
				t.Fatalf("expected SkipLocalCache repo %s to return empty path/sha", fx.Name)
			}
		} else if sha == "" {
			t.Fatalf("expected non-empty commit SHA for %s", fx.Name)
		}

		repo := models.GitRepo{
			ID:             uint64(i + 1),
			PlatformRepoID: uint64(i + 1),
			Name:           fx.Name,
			RepoURL:        fx.RepoURL(),
			DefaultBranch:  fx.Branch,
			SourceMode:     models.GitSourceModePlatformShared,
			SyncStrategy:   models.GitSyncStrategyLocalCacheOnly,
			SubsystemSlug:  gitclient.NormalizeSlug(fx.ServiceGroup, nil, "sub:"+fx.ServiceGroup, true),
		}

		res, cErr := gitclient.CollectRepoStageA(ctx, &repo, "main", gitclient.CollectConfig{
			CodesDir:           codesDir,
			SharedWriteEnabled: false,
			CachePolicy:        models.SyncCachePolicyCacheOnly,
			CollectGlobs:       doc.Global.CollectGlobs,
			ExcludeGlobs:       doc.Global.ExcludeGlobs,
		})
		if fx.Name == "sandbox-missing-cache" {
			if cErr == nil || !strings.Contains(cErr.Error(), gitclient.ErrLocalCacheMissing.Error()) {
				t.Fatalf("expected ErrLocalCacheMissing for %s, got %v", fx.Name, cErr)
			}
			continue
		}
		if cErr != nil {
			t.Fatalf("CollectRepoStageA(%s) failed: %v", fx.Name, cErr)
		}
		collectedCounts[fx.Name] = len(res.Files)
	}

	if collectedCounts["sandbox-no-proto-app"] != 0 {
		t.Fatalf("expected 0 files for sandbox-no-proto-app (uppercase PG/ ignored), got %d", collectedCounts["sandbox-no-proto-app"])
	}
	if collectedCounts["sandbox-inventory-svc"] != 1 {
		t.Fatalf("expected 1 file for sandbox-inventory-svc (*/pg/**/*.proto), got %d", collectedCounts["sandbox-inventory-svc"])
	}
	if collectedCounts["sandbox-fab-optics"] != 5 {
		t.Fatalf("expected 5 files for sandbox-fab-optics (alpha & m1 excluded by R0), got %d", collectedCounts["sandbox-fab-optics"])
	}
	if collectedCounts["sandbox-fab-motion"] != 3 {
		t.Fatalf("expected 3 files for sandbox-fab-motion, got %d", collectedCounts["sandbox-fab-motion"])
	}
}

func TestSandboxStageBV2AndPoolReconcile(t *testing.T) {
	ctx := context.Background()
	codesDir := filepath.Join(t.TempDir(), "codes")

	if _, err := WriteSharedBaseDir(codesDir); err != nil {
		t.Fatalf("WriteSharedBaseDir failed: %v", err)
	}
	fixtures := StandardFixtures()
	doc := buildTestGovernanceDoc(codesDir)
	norm := gitclient.NewRuleBasedNormalizer(&doc)

	baseIdx, err := gitclient.BuildSharedBaseMemoryIndex(ctx, doc.Global.SharedBaseSources, codesDir, &doc)
	if err != nil {
		t.Fatalf("BuildSharedBaseMemoryIndex failed: %v", err)
	}

	var poolInputs []gitclient.PoolFileInput
	var nextFileID uint64 = 1

	for i, fx := range fixtures {
		if fx.SkipLocalCache {
			continue
		}
		if _, _, initErr := InitSandboxGitRepo(codesDir, fx); initErr != nil {
			t.Fatalf("InitSandboxGitRepo(%s) failed: %v", fx.Name, initErr)
		}
		if gitclient.ShouldExcludeRepoByR0(fx.ServiceGroup, fx.Name, doc.Global) {
			continue
		}

		subSlug := gitclient.NormalizeSlug(fx.ServiceGroup, nil, "sub:"+fx.ServiceGroup, true)
		repo := models.GitRepo{
			ID:             uint64(i + 1),
			PlatformRepoID: uint64(i + 1),
			Name:           fx.Name,
			RepoURL:        fx.RepoURL(),
			DefaultBranch:  fx.Branch,
			SourceMode:     models.GitSourceModePlatformShared,
			SyncStrategy:   models.GitSyncStrategyLocalCacheOnly,
			SubsystemSlug:  subSlug,
		}
		if len(fx.StripPrefixes) > 0 {
			repo.StripPrefixesJSON = []byte(`["server/pg/proto/"]`)
		}

		res, cErr := gitclient.CollectRepoStageA(ctx, &repo, "main", gitclient.CollectConfig{
			CodesDir:           codesDir,
			SharedWriteEnabled: false,
			CachePolicy:        models.SyncCachePolicyCacheOnly,
			CollectGlobs:       doc.Global.CollectGlobs,
			ExcludeGlobs:       doc.Global.ExcludeGlobs,
		})
		if cErr != nil || len(res.Files) == 0 {
			continue
		}

		rawFiles := make(map[string][]byte, len(res.Files))
		for _, cf := range res.Files {
			rawFiles[cf.RepoFilePath] = cf.Content
		}
		aux := gitclient.BuildEffectiveRepoAuxJSON(repo, &doc)
		normOut, nErr := norm.Normalize(ctx, gitclient.NormalizeInput{
			Repo:          repo,
			Files:         rawFiles,
			AuxConfigJSON: aux,
		})
		if nErr != nil {
			t.Fatalf("Normalize(%s) failed: %v", fx.Name, nErr)
		}

		cat := models.ProtoCategoryBusiness
		if fx.Name == "sandbox-common-base" {
			cat = models.ProtoCategoryBaseLib
		}

		for _, cf := range res.Files {
			nf := normOut.Files[cf.RepoFilePath]
			gate := gitclient.ParseProtoSyntaxOnly(nf.CleanRelPath, nf.CleanContent)
			status := models.ProtoPipelineNormalized
			reason := ""
			if !gate.Passed {
				status = models.ProtoPipelineQuarantined
				reason = gate.ErrorSummary
			}
			sum := sha256.Sum256(nf.CleanContent)
			poolInputs = append(poolInputs, gitclient.PoolFileInput{
				ProtoFileID:        nextFileID,
				GitRepoID:          repo.ID,
				RepoName:           repo.Name,
				SubsystemSlug:      subSlug,
				BundleID:           repo.ID * 10,
				Category:           cat,
				RepoFilePath:       cf.RepoFilePath,
				CleanRelPath:       nf.CleanRelPath,
				LogicalPath:        nf.CleanRelPath,
				HasExplicitMapping: len(fx.StripPrefixes) > 0,
				Content:            string(nf.CleanContent),
				RawContent:         string(cf.Content),
				ContentSHA256:      hex.EncodeToString(sum[:]),
				RawBlobSHA:         cf.RawBlobSHA,
				PackageName:        gate.PackageName,
				Imports:            gate.Imports,
				Symbols:            gate.Symbols,
				LineMap:            nf.LineMap,
				IsUServiceSource:   nf.IsUServiceSource,
				PipelineStatus:     status,
				StatusReason:       reason,
			})
			nextFileID++
		}
	}

	out, err := gitclient.ReconcilePoolInMemory(ctx, poolInputs, gitclient.PoolReconcileOptions{
		ClosureOnly:        true,
		EnableR7AutoFix:    true,
		MaxR7Rounds:        12,
		EnableR8Quarantine: true,
		MaxR8Rounds:        150,
		StripPGSegment:     true,
		GovernanceConfig:   &doc,
		BaseIndex:          baseIdx,
		CodesDir:           codesDir,
	})
	if err != nil {
		t.Fatalf("ReconcilePoolInMemory failed: %v", err)
	}

	byRepoAndRaw := make(map[string]*gitclient.PoolFileState, len(out.Files))
	for _, st := range out.Files {
		byRepoAndRaw[st.RepoName+"::"+st.RepoFilePath] = st
	}

	// 1. StageMotionImpl.proto (无 Service 后缀): 必须被识别为 uService 并转换、注入 VoidType 依赖、展开裸 import
	motionImpl := byRepoAndRaw["sandbox-fab-motion::motion/pg/StageMotionImpl.proto"]
	if motionImpl == nil || !motionImpl.IsUServiceSource {
		t.Fatalf("expected StageMotionImpl.proto to be detected as uService source")
	}
	if !strings.Contains(motionImpl.Content, `syntax = "proto2";`) ||
		!strings.Contains(motionImpl.Content, "service StageMotionService") ||
		!strings.Contains(motionImpl.Content, `import "sw/BasicTypeMsg.proto";`) ||
		!strings.Contains(motionImpl.Content, `import "motion/StageMotionMsg.proto";`) {
		t.Fatalf("unexpected converted StageMotionImpl.proto content:\n%s", motionImpl.Content)
	}

	// 2. StageMotionTC.proto 应保留在池中，但不在服务依赖闭包内
	motionTC := byRepoAndRaw["sandbox-fab-motion::motion/pg/StageMotionTC.proto"]
	if motionTC == nil || motionTC.InServiceClosure {
		t.Fatalf("expected StageMotionTC.proto to have InServiceClosure=false, got %+v", motionTC)
	}

	// 3. 去 /pg 边界保护: extpg/OpticsCoeff.proto 与 pg.proto 不得误剥离
	if st := byRepoAndRaw["sandbox-fab-optics::pg/extpg/OpticsCoeff.proto"]; st == nil || st.CleanRelPath != "extpg/OpticsCoeff.proto" {
		t.Fatalf("expected extpg/OpticsCoeff.proto preserved, got %+v", st)
	}
	if st := byRepoAndRaw["sandbox-fab-optics::pg/pg.proto"]; st == nil || st.CleanRelPath != "pg.proto" {
		t.Fatalf("expected pg.proto preserved, got %+v", st)
	}

	// 4. CorruptSyntax.proto 应在 Stage B 语法门禁落入 QUARANTINED
	corrupt := byRepoAndRaw["sandbox-fab-broken::pg/broken/CorruptSyntax.proto"]
	if corrupt == nil || corrupt.PipelineStatus != models.ProtoPipelineQuarantined {
		t.Fatalf("expected CorruptSyntax.proto QUARANTINED, got %+v", corrupt)
	}

	// 5. R4 应从共享基座目录收割 OptionsExtensions.proto 与 BasicTypeMsg.proto
	harvested := make(map[string]bool)
	for _, h := range out.Report.Harvested {
		harvested[h.LogicalPath] = true
	}
	if !harvested["ltcommon/OptionsExtensions.proto"] || !harvested["sw/BasicTypeMsg.proto"] {
		t.Fatalf("expected R4 harvested OptionsExtensions.proto & BasicTypeMsg.proto, got %+v", out.Report.Harvested)
	}

	// 6. R3 应同时产出不等价冲突 (symbol_diff 非空) 与等价冲突 (content_identical=true)
	var foundDivergent, foundIdentical bool
	for _, c := range out.Report.Conflicts {
		if strings.HasSuffix(c.LogicalPath, "SharedDiagMsg.proto") {
			foundDivergent = true
			if c.ContentIdentical || len(c.SymbolDiff) == 0 {
				t.Fatalf("expected SharedDiagMsg.proto divergent conflict with symbol_diff, got %+v", c)
			}
		}
		if strings.HasSuffix(c.LogicalPath, "IdenticalUtilMsg.proto") {
			foundIdentical = true
			if !c.ContentIdentical {
				t.Fatalf("expected IdenticalUtilMsg.proto content_identical=true, got %+v", c)
			}
		}
	}
	if !foundDivergent || !foundIdentical {
		t.Fatalf("expected both SharedDiagMsg.proto and IdenticalUtilMsg.proto conflicts, got %+v", out.Report.Conflicts)
	}
}

func TestSandboxMutatorAndRollback(t *testing.T) {
	codesDir := filepath.Join(t.TempDir(), "codes")
	var noProtoFx RepoFixture
	for _, fx := range StandardFixtures() {
		if fx.Name == "sandbox-no-proto-app" {
			noProtoFx = fx
			break
		}
	}
	localPath, v1SHA, err := InitSandboxGitRepo(codesDir, noProtoFx)
	if err != nil {
		t.Fatalf("InitSandboxGitRepo failed: %v", err)
	}

	v2SHA, err := CommitAndAdvanceOrigin(localPath, "main", map[string][]byte{
		"pg/notify_service.proto": []byte("syntax = \"proto3\";\npackage tools.notify;\nmessage Ping { string id = 1; }\n"),
	}, "feat: add pg proto")
	if err != nil {
		t.Fatalf("CommitAndAdvanceOrigin failed: %v", err)
	}
	if v2SHA == "" || v2SHA == v1SHA {
		t.Fatalf("expected commit SHA to advance (%s -> %s)", v1SHA, v2SHA)
	}

	rolledSHA, err := RollbackRepoToTag(localPath, "main", SandboxTagV1)
	if err != nil {
		t.Fatalf("RollbackRepoToTag failed: %v", err)
	}
	if rolledSHA != v1SHA {
		t.Fatalf("expected rollback SHA %s, got %s", v1SHA, rolledSHA)
	}
	if _, statErr := os.Stat(filepath.Join(localPath, "pg", "notify_service.proto")); !os.IsNotExist(statErr) {
		t.Fatalf("expected added pg/notify_service.proto removed after rollback")
	}
}

func TestBuildScaleFixturesDistribution(t *testing.T) {
	items := BuildScaleFixtures(100)
	if len(items) != 100 {
		t.Fatalf("expected 100 scale fixtures, got %d", len(items))
	}
	_ = config.AppConfig
}

func TestSeedSandboxDB_ProductIsolation_Artifacts_And_OptionalBindings(t *testing.T) {
	if os.Getenv("TEST_DB_DSN") == "" {
		t.Skip("TEST_DB_DSN 未配置，跳过沙箱数据库集成测试")
	}
	db := testutil.SetupContractDB(t)

	// 另造独立产品与同名前缀子系统 CODE_SANDBOX/SBX_TRADE，验证不会互相碰撞且 CleanSandboxDB 绝不误删
	otherProd := models.PlatformArchElement{Identifier: "KEEP_OTHER_PROD", NameCn: "保留产品", NameEn: "KEEP_OTHER_PROD", Type: models.ArchElemTypeProduct}
	if err := db.Create(&otherProd).Error; err != nil {
		t.Fatalf("create otherProd failed: %v", err)
	}
	codeSandboxProd := models.PlatformArchElement{Identifier: "CODE_SANDBOX", NameCn: "现网仿真靶场", NameEn: "CODE_SANDBOX", Type: models.ArchElemTypeProduct}
	if err := db.Create(&codeSandboxProd).Error; err != nil {
		t.Fatalf("create CODE_SANDBOX failed: %v", err)
	}
	codeSandboxTrade := models.PlatformArchElement{Identifier: "SBX_TRADE", NameCn: "交易结算子系统", NameEn: "SBX_TRADE", Type: models.ArchElemTypeSubsystem, ParentID: &codeSandboxProd.ID}
	if err := db.Create(&codeSandboxTrade).Error; err != nil {
		t.Fatalf("create CODE_SANDBOX/SBX_TRADE failed: %v", err)
	}

	fixtures := StandardFixtures()
	// 1. 默认 SeedBindings=false：创建 SANDBOX_DEMO（含直挂模块、N:M 公共模块、artifacts 与多部门/多负责人），物理进程与绑定留白
	sum1, err := SeedSandboxDB(context.Background(), db, fixtures, SeedOptions{})
	if err != nil {
		t.Fatalf("SeedSandboxDB(default) failed: %v", err)
	}
	if sum1.SubsystemsUpserted != 6 || sum1.ModulesUpserted < 15 {
		t.Fatalf("unexpected SeedSummary: %+v", sum1)
	}

	// 验证 sandbox-account-svc 与 sandbox-payment-alipay 已分配真实部门/负责人且绑定模块
	for _, tc := range []struct {
		repoName string
		deptName string
		username string
	}{
		{"sandbox-common-base", "仿真研发中心", "zhangmingyuan"},
		{"sandbox-account-svc", "账户资产研发组", "guchangan"},
		{"sandbox-payment-alipay", "支付渠道研发组", "songqinghuan"},
		{"sandbox-fab-optics", "精密装备软件部", "linzhiyuan"},
	} {
		var r models.Repository
		if err := db.Where("name = ?", tc.repoName).First(&r).Error; err != nil {
			t.Fatalf("missing repo %s: %v", tc.repoName, err)
		}
		var d models.Department
		if err := db.First(&d, *r.DepartmentID).Error; err != nil || d.Name != tc.deptName {
			t.Fatalf("repo %s dept mismatch: want=%s got=%+v err=%v", tc.repoName, tc.deptName, d, err)
		}
		var u models.User
		if err := db.First(&u, r.OwnerID).Error; err != nil || u.Username != tc.username {
			t.Fatalf("repo %s owner mismatch: want=%s got=%+v err=%v", tc.repoName, tc.username, u, err)
		}
		var modCnt int64
		db.Model(&models.PlatformArchElement{}).Where("repo_id = ?", r.ID).Count(&modCnt)
		if modCnt == 0 {
			t.Fatalf("repo %s should bind at least 1 arch module", tc.repoName)
		}
	}

	var sbxProd models.PlatformArchElement
	if err := db.Where("type = ? AND identifier = ?", models.ArchElemTypeProduct, "SANDBOX_DEMO").First(&sbxProd).Error; err != nil {
		t.Fatalf("SANDBOX_DEMO product missing: %v", err)
	}
	var directMod, commonAuthMod models.PlatformArchElement
	if err := db.Where("identifier = ?", "SBX_GATEWAY_DIRECT").First(&directMod).Error; err != nil {
		t.Fatalf("SBX_GATEWAY_DIRECT missing: %v", err)
	}
	var parentElem models.PlatformArchElement
	_ = db.First(&parentElem, *directMod.ParentID).Error
	if parentElem.Type != models.ArchElemTypeSubsystem {
		t.Fatalf("SBX_GATEWAY_DIRECT 期望直挂 subsystem，实际父节点: %s", parentElem.Type)
	}
	if err := db.Where("identifier = ?", "SBX_COMMON_AUTH").First(&commonAuthMod).Error; err != nil || commonAuthMod.Artifacts == "" {
		t.Fatalf("SBX_COMMON_AUTH 或其 artifacts 缺失: %+v err=%v", commonAuthMod, err)
	}
	var alignedOrderRepo models.GitRepo
	if err := db.Where("name = ?", "sandbox-order-gateway").First(&alignedOrderRepo).Error; err != nil || alignedOrderRepo.ProductID == nil || *alignedOrderRepo.ProductID != sbxProd.ID {
		t.Fatalf("sandbox-order-gateway 应自动对齐到 SANDBOX_DEMO(%d)，实际: %+v err=%v", sbxProd.ID, alignedOrderRepo, err)
	}
	var procCnt, bindCnt int64
	db.Model(&models.ArchProcess{}).Where("product_id = ?", sbxProd.ID).Count(&procCnt)
	db.Model(&models.ModuleProcessBinding{}).Where("product_id = ?", sbxProd.ID).Count(&bindCnt)
	if procCnt != 0 || bindCnt != 0 {
		t.Fatalf("默认 SeedBindings=false 时物理侧应留白，实际 procs=%d bindings=%d", procCnt, bindCnt)
	}

	// 2. SeedBindings=true：生成进程蓝图与 SBX_COMMON_AUTH 3 进程 N:M 绑定
	if _, err := SeedSandboxDB(context.Background(), db, fixtures, SeedOptions{SeedBindings: true}); err != nil {
		t.Fatalf("SeedSandboxDB(SeedBindings=true) failed: %v", err)
	}
	var commonBindCnt int64
	db.Model(&models.ModuleProcessBinding{}).Where("product_id = ? AND module_element_id = ?", sbxProd.ID, commonAuthMod.ID).Count(&commonBindCnt)
	if commonBindCnt != 3 {
		t.Fatalf("SeedBindings=true 期望 SBX_COMMON_AUTH 绑定 3 个进程，实际 %d", commonBindCnt)
	}

	// 3. CleanSandboxDB 精准清理 SANDBOX_DEMO 且保留 KEEP_OTHER_PROD 与 CODE_SANDBOX/SBX_TRADE
	if _, err := CleanSandboxDB(context.Background(), db, t.TempDir(), ""); err != nil {
		t.Fatalf("CleanSandboxDB failed: %v", err)
	}
	var keepCnt, sbxCnt, codeSbxProdCnt, codeSbxTradeCnt int64
	db.Model(&models.PlatformArchElement{}).Where("identifier = ?", "KEEP_OTHER_PROD").Count(&keepCnt)
	db.Model(&models.PlatformArchElement{}).Where("identifier = ?", "SANDBOX_DEMO").Count(&sbxCnt)
	db.Model(&models.PlatformArchElement{}).Where("identifier = ?", "CODE_SANDBOX").Count(&codeSbxProdCnt)
	db.Model(&models.PlatformArchElement{}).Where("id = ?", codeSandboxTrade.ID).Count(&codeSbxTradeCnt)
	if keepCnt != 1 || sbxCnt != 0 || codeSbxProdCnt != 1 || codeSbxTradeCnt != 1 {
		t.Fatalf("CleanSandboxDB 产品隔离异常: keep=%d sbx=%d code_sbx=%d code_sbx_trade=%d", keepCnt, sbxCnt, codeSbxProdCnt, codeSbxTradeCnt)
	}
}

// 验证真实的沙箱初始化可以在严格版本约束下发布，并可安全清理。
func TestSandboxVersionPipeline(t *testing.T) {
	db := testutil.SetupContractDB(t)
	cfg := &config.Config{Storage: config.StorageSection{Root: t.TempDir()}}
	// 其他产品可以使用同名治理仓，不能被沙箱查询、变更或清理。
	tree, v := testutil.SeedDefaultPool(t, db, "OTHER")
	other := models.GitRepo{ProductID: &tree.Product.ID, VersionID: v.ID, Name: "sandbox-order-gateway", PlatformRepoID: 99999}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	up, err := Up(t.Context(), db, cfg, UpOptions{RunSync: true, ActivateGroupA: true})
	if err != nil {
		t.Fatal(err)
	}
	if up.SyncJob == nil || up.SyncJob.VersionID == 0 || up.ReconcileRun == nil || up.ReconcileRun.VersionID != up.SyncJob.VersionID || len(up.ActivatedSchemas) == 0 {
		t.Fatalf("沙箱未发布 %v %+v", up.Warnings, up.SyncJob)
	}
	// 自动采集的共享依赖是虚拟仓，不计入沙箱 Git 缓存。
	var count int64
	if err := db.Model(&models.GitRepo{}).Where("version_id=? AND name LIKE ?", up.SyncJob.VersionID, "sandbox-%").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	status, err := Status(t.Context(), db, cfg)
	if err != nil || int64(status.TotalRepos) != count || status.ActiveSchemas < len(up.ActivatedSchemas) {
		t.Errorf("沙箱状态与发布结果不符 %+v %v, 预期仓库数 %d", status, err, count)
	}
	run, err := Mutate(t.Context(), db, cfg, "breaking", false)
	if err != nil || run.MRCheckRunID == 0 {
		t.Errorf("沙箱 MR 检查失败 %v %+v", err, run)
	} else {
		var mr models.MRCheckRun
		if err := db.First(&mr, run.MRCheckRunID).Error; err != nil || mr.VersionID != up.SyncJob.VersionID {
			t.Errorf("MR 和沙箱发布版本不一致 %d %v", mr.VersionID, err)
		}
	}
	if _, err := Down(t.Context(), db, cfg); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&other, other.ID).Error; err != nil {
		t.Errorf("其他产品的同名治理仓被误删 %v", err)
	}
	if _, err := os.Stat(cfg.Storage.GetVersionProtosDir(up.SyncJob.ProductID, up.SyncJob.VersionID)); !os.IsNotExist(err) {
		t.Fatalf("沙箱版本目录未清理 %v", err)
	}
}

func TestSandboxSyncWithoutActivation(t *testing.T) {
	db := testutil.SetupContractDB(t)
	cfg := &config.Config{Storage: config.StorageSection{Root: t.TempDir()}}
	up, err := Up(t.Context(), db, cfg, UpOptions{RunSync: true})
	if err != nil || up.SyncJob == nil || up.ReconcileRun == nil {
		t.Fatalf("未完成同步与协调 %+v %v", up, err)
	}
	var n int64
	if err := db.Model(&models.ProtoSchema{}).Where("version_id=? AND is_active", up.SyncJob.VersionID).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("未启用激活时意外发布 %d 个描述集 %v", n, err)
	}
}
