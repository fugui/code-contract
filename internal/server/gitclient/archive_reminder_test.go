package gitclient

import (
	"context"
	"encoding/json"
	"strings"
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

func TestArchiveMigration_30DayReminderDedup(t *testing.T) {
	rootDB, _ := setupGitClientTestDB(t)
	ctx := context.Background()
	tree, verPool := testutil.SeedDefaultPool(t, rootDB, "PUB_ARCH")
	pid := tree.Product.ID

	admin := commonModels.User{Username: "arch_admin", Name: "arch_admin", Email: "arch@test.local", Password: "hashed_password", Roles: []byte(`["` + config.AdminRole + `"]`), IsActive: true}
	rootDB.Create(&admin)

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
		oldTime := time.Now().UTC().Add(-31 * 24 * time.Hour)
		_ = db.Model(&uncovSchema).Update("created_at", oldTime).Error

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
}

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
	err := db.Where("platform_repo_id = ?", platformRepoID).First(&repo).Error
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
		ProtoFileID:    pf.ID,
		Version:        1,
		VersionTag:     "v1",
		SourceType:     models.ProtoSourceGitSync,
		CommitSHA:      "c1",
		ContentText:    content,
		RawContentText: content,
		ContentSHA256:  pf.ContentSHA256,
		LineCount:      pf.LineCount,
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
