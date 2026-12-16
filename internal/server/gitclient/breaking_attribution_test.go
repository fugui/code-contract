package gitclient

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"code-common/backend/gitsync"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func runGitFixtureCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func setupAttrGitRepoAndDB(t *testing.T, repoSuffix string) (*gorm.DB, uint, models.ProductVersion, string, string, *models.GitRepo, *models.GitProtoBundle) {
	t.Helper()
	if os.Getenv("TEST_DB_DSN") == "" {
		t.Skip("TEST_DB_DSN 未配置，跳过数据库隔离测试")
	}

	db := testutil.SetupContractDB(t)
	tree, verPool := testutil.SeedDefaultPool(t, db, "ATTR_"+repoSuffix)
	pid := tree.Product.ID

	codesDir := t.TempDir()
	repoURL := "https://git.internal.corp/arch/" + repoSuffix + ".git"
	localPath, err := gitsync.ResolveRepoLocalPath(codesDir, repoURL)
	if err != nil {
		t.Fatalf("ResolveRepoLocalPath: %v", err)
	}
	if err := os.MkdirAll(localPath, 0o755); err != nil {
		t.Fatalf("mkdir localPath: %v", err)
	}

	runGitFixtureCmd(t, localPath, "init", "-b", "main")
	runGitFixtureCmd(t, localPath, "config", "user.email", "ci@example.com")
	runGitFixtureCmd(t, localPath, "config", "user.name", "CI Bot")

	var repo *models.GitRepo
	var bundle *models.GitProtoBundle
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		repo = &models.GitRepo{
			ProductID:      &pid,
			Name:           repoSuffix,
			Provider:       models.GitProviderGitLab,
			RepoURL:        repoURL,
			DefaultBranch:  "main",
			AuthType:       models.GitAuthNone,
			SyncMode:       models.GitSyncWebhook,
			PlatformRepoID: 1001,
			SourceMode:     models.GitSourceModePlatformShared,
		}
		if err := tx.Create(repo).Error; err != nil {
			t.Fatalf("create repo: %v", err)
		}
		bundle = &models.GitProtoBundle{
			ProductID:        pid,
			GitRepoID:        repo.ID,
			BundleName:       "order-bundle",
			TargetSchemaName: "order_schema",
			Category:         models.ProtoCategoryBusiness,
			SubdirPath:       "proto",
		}
		if err := tx.Create(bundle).Error; err != nil {
			t.Fatalf("create bundle: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool setup failed: %v", err)
	}
	return db, pid, verPool, codesDir, localPath, repo, bundle
}

func commitRepoFile(t *testing.T, localPath, relPath, content, message string) string {
	t.Helper()
	abs := filepath.Join(localPath, relPath)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("mkdir file parent: %v", err)
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	runGitFixtureCmd(t, localPath, "add", relPath)
	runGitFixtureCmd(t, localPath, "commit", "-m", message)
	return runGitFixtureCmd(t, localPath, "rev-parse", "HEAD")
}

func createBreakingEventFixture(
	t *testing.T,
	db *gorm.DB,
	pid uint,
	verPool models.ProductVersion,
	repo *models.GitRepo,
	bundle *models.GitProtoBundle,
	fromSHA string,
	toSHA string,
	toMRIID *int,
) *models.BreakingChangeEvent {
	t.Helper()
	var repoIDPtr *uint64
	if repo != nil {
		id := repo.ID
		repoIDPtr = &id
	}
	var bundleIDPtr *uint64
	var bundleName string
	if bundle != nil {
		id := bundle.ID
		bundleIDPtr = &id
		bundleName = bundle.BundleName
	}

	var ev *models.BreakingChangeEvent
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		var cnt int64
		_ = tx.Model(&models.ProtoSchema{}).Count(&cnt).Error
		seq := int(cnt) + 1
		s1Name := fmt.Sprintf("order_schema_from_%d", seq)
		s2Name := fmt.Sprintf("order_schema_to_%d", seq)

		s1 := models.ProtoSchema{
			ProductID:       pid,
			Name:            s1Name,
			Version:         1,
			Category:        models.ProtoCategoryBusiness,
			GitRepoID:       repoIDPtr,
			SourceBundleID:  bundleIDPtr,
			SourceCommitSHA: fromSHA,
			FileName:        fmt.Sprintf("order_from_%d.pb", seq),
			FileSHA256:      fmt.Sprintf("%s_from_%d", fromSHA, seq),
			FileSize:        2,
			DescriptorBytes: []byte{0x0a, 0x00},
		}
		if err := tx.Create(&s1).Error; err != nil {
			t.Fatalf("create s1: %v", err)
		}
		s2 := models.ProtoSchema{
			ProductID:       pid,
			Name:            s2Name,
			Version:         1,
			Category:        models.ProtoCategoryBusiness,
			GitRepoID:       repoIDPtr,
			SourceBundleID:  bundleIDPtr,
			SourceCommitSHA: toSHA,
			SourceMRIID:     toMRIID,
			IsActive:        true,
			FileName:        fmt.Sprintf("order_to_%d.pb", seq),
			FileSHA256:      fmt.Sprintf("%s_to_%d", toSHA, seq),
			FileSize:        2,
			DescriptorBytes: []byte{0x0a, 0x00},
		}
		if err := tx.Create(&s2).Error; err != nil {
			t.Fatalf("create s2: %v", err)
		}
		ev = &models.BreakingChangeEvent{
			ProductID:              pid,
			Source:                 models.BreakingSourcePipelinePublish,
			GitRepoID:              repoIDPtr,
			BundleID:               bundleIDPtr,
			BundleName:             bundleName,
			SchemaName:             "order_schema",
			FromSchemaID:           &s1.ID,
			FromVersion:            1,
			ToSchemaID:             s2.ID,
			ToVersion:              2,
			BreakingCount:          1,
			BreakingRulesJSON:      datatypes.JSON(`[{"rule":"FIELD_REMOVED","proto_file":"order.proto","symbol":"Order.id","message":"removed"}]`),
			AffectedDependentsJSON: datatypes.JSON(`[]`),
			Status:                 models.BreakingAuditStatusOpen,
			FromCommitSHA:          fromSHA,
			ToCommitSHA:            toSHA,
			AttributionStatus:      models.BreakingAttrUnattributed,
		}
		if err := tx.Create(ev).Error; err != nil {
			t.Fatalf("create breaking event: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithPool createBreakingEventFixture failed: %v", err)
	}
	return ev
}

func TestBreakingAttribution_SquashMerge_And_MergeCommit(t *testing.T) {
	db, pid, verPool, codesDir, localPath, repo, bundle := setupAttrGitRepoAndDB(t, "order-squash-merge")
	baseSHA := commitRepoFile(t, localPath, "proto/order.proto", "syntax = \"proto3\";\nmessage Order { string id = 1; }\n", "chore: init proto")

	// Case 1: Squash Merge — 特性分支 SHA F1 不在主干祖先链中，主干 Squash 提交 S1 携带 GitLab MR 引用 !42
	runGitFixtureCmd(t, localPath, "checkout", "-b", "feat/squash-42", baseSHA)
	featSHA := commitRepoFile(t, localPath, "proto/order.proto", "syntax = \"proto3\";\nmessage Order { int64 id = 1; }\n", "feat: break id type")
	mr42 := models.MRCheckRun{
		ProductID:     pid,
		GitRepoID:     repo.ID,
		BundleID:      &bundle.ID,
		MRIID:         42,
		MRTitle:       "feat: squash breaking change",
		SourceBranch:  "feat/squash-42",
		TargetBranch:  "main",
		HeadCommitSHA: featSHA,
		TargetHeadSHA: baseSHA,
		EventPhase:    models.MREventPhaseGate,
		Status:        models.MRCheckStatusOverridden,
	}
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		return tx.Create(&mr42).Error
	}); err != nil {
		t.Fatalf("create mr42: %v", err)
	}

	runGitFixtureCmd(t, localPath, "checkout", "main")
	squashSHA := commitRepoFile(
		t,
		localPath,
		"proto/order.proto",
		"syntax = \"proto3\";\nmessage Order { int64 id = 1; }\n",
		"feat: squash breaking change\n\nSee merge request arch/order-squash-merge!42",
	)
	evSquash := createBreakingEventFixture(t, db, pid, verPool, repo, bundle, baseSHA, squashSHA, nil)

	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		attr := NewBreakingAttributor(tx, codesDir, false)
		return attr.AttributeEvent(context.Background(), evSquash.ID)
	}); err != nil {
		t.Fatalf("AttributeEvent squash failed: %v", err)
	}
	var updatedSquash models.BreakingChangeEvent
	if err := db.First(&updatedSquash, evSquash.ID).Error; err != nil {
		t.Fatalf("reload squash event: %v", err)
	}
	if updatedSquash.AttributionStatus != models.BreakingAttrMROverridden {
		t.Fatalf("Squash Merge 期望归因 MR_OVERRIDDEN，实际 %s (summary=%s)", updatedSquash.AttributionStatus, updatedSquash.AttributionSummary)
	}
	if updatedSquash.PrimaryMRRunID == nil || *updatedSquash.PrimaryMRRunID != mr42.ID {
		t.Fatalf("期望 PrimaryMRRunID=%d，实际 %v", mr42.ID, updatedSquash.PrimaryMRRunID)
	}
	if updatedSquash.PrimaryMRIID == nil || *updatedSquash.PrimaryMRIID != 42 {
		t.Fatalf("期望 PrimaryMRIID=42，实际 %v", updatedSquash.PrimaryMRIID)
	}
	if updatedSquash.AttributedAt == nil {
		t.Fatalf("期望 AttributedAt 已填充")
	}

	// Case 2: Merge Commit 工作流 — 分支连续提交 F1 -> F2，仅 F2 为 MR_GATE.head_commit_sha，--no-ff 合并为 M
	runGitFixtureCmd(t, localPath, "checkout", "-b", "feat/merge-43", squashSHA)
	_ = commitRepoFile(t, localPath, "proto/order.proto", "syntax = \"proto3\";\nmessage Order { int64 uid = 1; }\n", "wip: step 1")
	f2SHA := commitRepoFile(t, localPath, "proto/order.proto", "syntax = \"proto3\";\nmessage Order { int64 order_uid = 1; }\n", "feat: step 2")
	mr43 := models.MRCheckRun{
		ProductID:     pid,
		GitRepoID:     repo.ID,
		BundleID:      &bundle.ID,
		MRIID:         43,
		MRTitle:       "feat: no-ff merge breaking change",
		SourceBranch:  "feat/merge-43",
		TargetBranch:  "main",
		HeadCommitSHA: f2SHA,
		TargetHeadSHA: squashSHA,
		EventPhase:    models.MREventPhaseGate,
		Status:        models.MRCheckStatusOverridden,
	}
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		return tx.Create(&mr43).Error
	}); err != nil {
		t.Fatalf("create mr43: %v", err)
	}
	runGitFixtureCmd(t, localPath, "checkout", "main")
	runGitFixtureCmd(t, localPath, "merge", "--no-ff", "-m", "Merge branch feat/merge-43 into main", "feat/merge-43")
	mergeSHA := runGitFixtureCmd(t, localPath, "rev-parse", "HEAD")

	evMerge := createBreakingEventFixture(t, db, pid, verPool, repo, bundle, squashSHA, mergeSHA, nil)
	if err := models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
		attr := NewBreakingAttributor(tx, codesDir, false)
		return attr.AttributeEvent(context.Background(), evMerge.ID)
	}); err != nil {
		t.Fatalf("AttributeEvent merge failed: %v", err)
	}
	var updatedMerge models.BreakingChangeEvent
	if err := db.First(&updatedMerge, evMerge.ID).Error; err != nil {
		t.Fatalf("reload merge event: %v", err)
	}
	if updatedMerge.AttributionStatus != models.BreakingAttrMROverridden {
		t.Fatalf("Merge Commit 期望 MR_OVERRIDDEN（不能因 F1 误报 DIRECT_PUSH），实际 %s (summary=%s)", updatedMerge.AttributionStatus, updatedMerge.AttributionSummary)
	}
	if updatedMerge.PrimaryMRRunID == nil || *updatedMerge.PrimaryMRRunID != mr43.ID {
		t.Fatalf("期望 PrimaryMRRunID=%d，实际 %v", mr43.ID, updatedMerge.PrimaryMRRunID)
	}
}

func TestBreakingAttribution_PipelineDep_Rollback_Priorities_And_FaultTolerance(t *testing.T) {
	db, pid, verPool, codesDir, localPath, repo, bundle := setupAttrGitRepoAndDB(t, "order-all-states")
	c1 := commitRepoFile(t, localPath, "proto/order.proto", "syntax = \"proto3\";\nmessage Order { string id = 1; }\n", "chore: c1")
	c2NonProto := commitRepoFile(t, localPath, "README.md", "# docs only\n", "docs: update readme")
	runAttr := func(evID uint64) error {
		return models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error {
			return NewBreakingAttributor(tx, codesDir, false).AttributeEvent(context.Background(), evID)
		})
	}

	// 1. PIPELINE_OR_DEP_CHANGE (同 SHA)
	evSame := createBreakingEventFixture(t, db, pid, verPool, repo, bundle, c1, c1, nil)
	if err := runAttr(evSame.ID); err != nil {
		t.Fatalf("same sha attr error: %v", err)
	}
	var gotSame models.BreakingChangeEvent
	_ = db.First(&gotSame, evSame.ID).Error
	if gotSame.AttributionStatus != models.BreakingAttrPipelineOrDepChange {
		t.Fatalf("同 SHA 期望 PIPELINE_OR_DEP_CHANGE，实际 %s", gotSame.AttributionStatus)
	}

	// 2. PIPELINE_OR_DEP_CHANGE (区间提交未触及 Bundle proto 路径)
	evNonProto := createBreakingEventFixture(t, db, pid, verPool, repo, bundle, c1, c2NonProto, nil)
	if err := runAttr(evNonProto.ID); err != nil {
		t.Fatalf("non-proto attr error: %v", err)
	}
	var gotNonProto models.BreakingChangeEvent
	_ = db.First(&gotNonProto, evNonProto.ID).Error
	if gotNonProto.AttributionStatus != models.BreakingAttrPipelineOrDepChange {
		t.Fatalf("未触及 proto 路径期望 PIPELINE_OR_DEP_CHANGE，实际 %s", gotNonProto.AttributionStatus)
	}

	// 3. MANUAL_ROLLBACK (to_sha 为 from_sha 严格祖先)
	c3Proto := commitRepoFile(t, localPath, "proto/order.proto", "syntax = \"proto3\";\nmessage Order { int64 id = 1; }\n", "feat: c3")
	evRollback := createBreakingEventFixture(t, db, pid, verPool, repo, bundle, c3Proto, c1, nil)
	if err := runAttr(evRollback.ID); err != nil {
		t.Fatalf("rollback attr error: %v", err)
	}
	var gotRollback models.BreakingChangeEvent
	_ = db.First(&gotRollback, evRollback.ID).Error
	if gotRollback.AttributionStatus != models.BreakingAttrManualRollback {
		t.Fatalf("历史回滚期望 MANUAL_ROLLBACK，实际 %s", gotRollback.AttributionStatus)
	}

	// 4. MR_PASSED_UNDETECTED (区间内 MR 均为 PASSED)
	c4Passed := commitRepoFile(t, localPath, "proto/order.proto", "syntax = \"proto3\";\nmessage Order { int64 id = 2; }\n", "feat: c4\n\nSee merge request arch/order-all-states!51")
	mr51 := models.MRCheckRun{
		ProductID:     pid,
		GitRepoID:     repo.ID,
		BundleID:      &bundle.ID,
		MRIID:         51,
		SourceBranch:  "feat/51",
		TargetBranch:  "main",
		HeadCommitSHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		TargetHeadSHA: c3Proto,
		EventPhase:    models.MREventPhaseGate,
		Status:        models.MRCheckStatusPassed,
	}
	_ = models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error { return tx.Create(&mr51).Error })
	evPassed := createBreakingEventFixture(t, db, pid, verPool, repo, bundle, c3Proto, c4Passed, nil)
	_ = runAttr(evPassed.ID)
	var gotPassed models.BreakingChangeEvent
	_ = db.First(&gotPassed, evPassed.ID).Error
	if gotPassed.AttributionStatus != models.BreakingAttrMRPassedUndetected {
		t.Fatalf("全 PASSED MR 期望 MR_PASSED_UNDETECTED，实际 %s", gotPassed.AttributionStatus)
	}

	// 5. DIRECT_PUSH_SUSPECTED + MR_FAILED_MERGED 多 MR 优先级: MR_FAILED_MERGED > DIRECT_PUSH_SUSPECTED > MR_OVERRIDDEN
	c5Overridden := commitRepoFile(t, localPath, "proto/order.proto", "syntax = \"proto3\";\nmessage Order { string v = 2; }\n", "feat: c5\n\nSee merge request arch/order-all-states!52")
	mr52 := models.MRCheckRun{
		ProductID:     pid,
		GitRepoID:     repo.ID,
		BundleID:      &bundle.ID,
		MRIID:         52,
		SourceBranch:  "feat/52",
		TargetBranch:  "main",
		HeadCommitSHA: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		TargetHeadSHA: c4Passed,
		EventPhase:    models.MREventPhaseGate,
		Status:        models.MRCheckStatusOverridden,
	}
	_ = models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error { return tx.Create(&mr52).Error })
	c6Direct := commitRepoFile(t, localPath, "proto/order.proto", "syntax = \"proto3\";\nmessage Order { string v = 3; }\n", "hotfix: direct push without MR")
	evDirect := createBreakingEventFixture(t, db, pid, verPool, repo, bundle, c4Passed, c6Direct, nil)
	_ = runAttr(evDirect.ID)
	var gotDirect models.BreakingChangeEvent
	_ = db.First(&gotDirect, evDirect.ID).Error
	if gotDirect.AttributionStatus != models.BreakingAttrDirectPushSuspected {
		t.Fatalf("含未覆盖提交期望 DIRECT_PUSH_SUSPECTED > MR_OVERRIDDEN，实际 %s", gotDirect.AttributionStatus)
	}

	// 追加 FAILED MR (!53) 后再对区间 c4Passed..c7Failed 归因，应优先判 MR_FAILED_MERGED
	c7Failed := commitRepoFile(t, localPath, "proto/order.proto", "syntax = \"proto3\";\nmessage Order { bytes v = 3; }\n", "feat: c7\n\nSee merge request arch/order-all-states!53")
	mr53 := models.MRCheckRun{
		ProductID:     pid,
		GitRepoID:     repo.ID,
		BundleID:      &bundle.ID,
		MRIID:         53,
		SourceBranch:  "feat/53",
		TargetBranch:  "main",
		HeadCommitSHA: "cccccccccccccccccccccccccccccccccccccccc",
		TargetHeadSHA: c6Direct,
		EventPhase:    models.MREventPhaseGate,
		Status:        models.MRCheckStatusFailed,
	}
	_ = models.WithPool(db, pid, verPool.ID, func(tx *gorm.DB) error { return tx.Create(&mr53).Error })
	_ = c5Overridden
	evFailed := createBreakingEventFixture(t, db, pid, verPool, repo, bundle, c4Passed, c7Failed, nil)
	_ = runAttr(evFailed.ID)
	var gotFailed models.BreakingChangeEvent
	_ = db.First(&gotFailed, evFailed.ID).Error
	if gotFailed.AttributionStatus != models.BreakingAttrMRFailedMerged {
		t.Fatalf("含 FAILED MR 期望 MR_FAILED_MERGED 最高优先级，实际 %s", gotFailed.AttributionStatus)
	}
	if gotFailed.PrimaryMRRunID == nil || *gotFailed.PrimaryMRRunID != mr53.ID {
		t.Fatalf("期望 PrimaryMRRunID=%d，实际 %v", mr53.ID, gotFailed.PrimaryMRRunID)
	}
	if !strings.Contains(string(gotFailed.RelatedMRRunIDsJSON), ",") {
		t.Fatalf("批量区间期望 RelatedMRRunIDsJSON 包含多个 MR Run ID，实际 %s", string(gotFailed.RelatedMRRunIDsJSON))
	}

	// 6. UNATTRIBUTED 缓存缺失容错
	evNoRepo := createBreakingEventFixture(t, db, pid, verPool, nil, nil, "", "", nil)
	if err := runAttr(evNoRepo.ID); err != nil {
		t.Fatalf("无仓库元数据不应报错: %v", err)
	}
	var gotNoRepo models.BreakingChangeEvent
	_ = db.First(&gotNoRepo, evNoRepo.ID).Error
	if gotNoRepo.AttributionStatus != models.BreakingAttrUnattributed || gotNoRepo.AttributedAt == nil || gotNoRepo.AttributionSummary == "" {
		t.Fatalf("无仓库元数据期望落 UNATTRIBUTED 且 AttributedAt/Summary 非空，实际 %+v", gotNoRepo)
	}
}
