package gitclient

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	contractModels "code-contract/models"

	"gorm.io/datatypes"
)

func TestResolveStageCIntraBundlePathCollisions_Unit(t *testing.T) {
	bundles := []contractModels.GitProtoBundle{
		{ID: 12, BundleName: "shared-base-lib"},
	}

	// 场景 A：两个在 Stage B 均因 INTRA_REPO_PATH_CONFLICT 隔离的文件，Stage C 算出相同 LogicalPath
	q1 := &stageProcessedFile{
		CollectedFile:   CollectedFile{RepoFilePath: "sw/BasicTypeMsg.proto"},
		MappedRelPath:   "sw/BasicTypeMsg.proto",
		BundleID:        12,
		LogicalPath:     "BasicTypeMsg.proto",
		PipelineStatus:  contractModels.ProtoPipelineQuarantined,
		QuarantineStage: contractModels.ProtoQuarantineStageNormalize,
		StatusReason:    "INTRA_REPO_PATH_CONFLICT: 裁剪重写后路径 sw/BasicTypeMsg.proto 存在多源文件碰撞",
	}
	q2 := &stageProcessedFile{
		CollectedFile:   CollectedFile{RepoFilePath: "sw/pg/BasicTypeMsg.proto"},
		MappedRelPath:   "sw/BasicTypeMsg.proto",
		BundleID:        12,
		LogicalPath:     "BasicTypeMsg.proto",
		PipelineStatus:  contractModels.ProtoPipelineQuarantined,
		QuarantineStage: contractModels.ProtoQuarantineStageNormalize,
		StatusReason:    "INTRA_REPO_PATH_CONFLICT: 裁剪重写后路径 sw/BasicTypeMsg.proto 存在多源文件碰撞",
	}
	// 场景 B：两个正常文件因不同 pg 子目录坍缩到同一 LogicalPath
	n1 := &stageProcessedFile{
		CollectedFile:  CollectedFile{RepoFilePath: "a/pg/Common.proto"},
		MappedRelPath:  "a/pg/Common.proto",
		BundleID:       12,
		LogicalPath:    "Common.proto",
		PipelineStatus: contractModels.ProtoPipelineNormalized,
	}
	n2 := &stageProcessedFile{
		CollectedFile:  CollectedFile{RepoFilePath: "sub/b/pg/Common.proto"},
		MappedRelPath:  "sub/b/pg/Common.proto",
		BundleID:       12,
		LogicalPath:    "Common.proto",
		PipelineStatus: contractModels.ProtoPipelineNormalized,
	}

	bundleFiles := map[uint64][]*stageProcessedFile{
		12: {q2, q1, n2, n1},
	}
	resolveStageCIntraBundlePathCollisions(bundles, bundleFiles, map[string]contractModels.ProtoFile{}, true)

	if q1.LogicalPath == q2.LogicalPath {
		t.Fatalf("expected distinct logical paths for intra-repo colliding files, both got %q", q1.LogicalPath)
	}
	if !strings.HasPrefix(q1.StatusReason, "INTRA_REPO_PATH_CONFLICT:") || !strings.HasPrefix(q2.StatusReason, "INTRA_REPO_PATH_CONFLICT:") {
		t.Fatalf("expected original INTRA_REPO_PATH_CONFLICT reasons preserved, got q1=%q q2=%q", q1.StatusReason, q2.StatusReason)
	}
	if q1.QuarantineStage != contractModels.ProtoQuarantineStageNormalize || q2.QuarantineStage != contractModels.ProtoQuarantineStageNormalize {
		t.Fatalf("expected NORMALIZE stage preserved, got q1=%q q2=%q", q1.QuarantineStage, q2.QuarantineStage)
	}

	if n1.PipelineStatus != contractModels.ProtoPipelineNormalized || n1.LogicalPath != "Common.proto" {
		t.Fatalf("expected shallower n1 to win Common.proto as NORMALIZED, got status=%s lp=%q", n1.PipelineStatus, n1.LogicalPath)
	}
	if n2.PipelineStatus != contractModels.ProtoPipelineQuarantined || n2.QuarantineStage != contractModels.ProtoQuarantineStageNormalize {
		t.Fatalf("expected loser n2 quarantined at NORMALIZE, got status=%s stage=%s", n2.PipelineStatus, n2.QuarantineStage)
	}
	if !strings.HasPrefix(n2.StatusReason, "INTRA_BUNDLE_PATH_CONFLICT:") {
		t.Fatalf("expected INTRA_BUNDLE_PATH_CONFLICT reason on loser n2, got %q", n2.StatusReason)
	}
	if n2.LogicalPath == "" || n2.LogicalPath == n1.LogicalPath {
		t.Fatalf("expected distinct fallback path for loser n2, got %q", n2.LogicalPath)
	}
}

func TestCompilerPipeline_IntraRepoPathConflict_RunAndReNormalize_No23505(t *testing.T) {
	db, reg := setupGitClientTestDB(t)
	ctx := context.Background()
	codesDir := filepath.Join(t.TempDir(), "codes")
	protosDir := filepath.Join(t.TempDir(), "protos")

	bareDir := createBareGitRepoWithCommits(t, "main", []map[string]string{
		{
			"sw/BasicTypeMsg.proto":    "syntax = \"proto3\";\npackage sw.base;\nmessage BasicTypeA { string id = 1; }\n",
			"sw/pg/BasicTypeMsg.proto": "syntax = \"proto3\";\npackage sw.base;\nmessage BasicTypeB { string id = 1; }\n",
		},
	})

	repo := contractModels.GitRepo{
		Name:             "intra-repo-collision-repo",
		Provider:         contractModels.GitProviderGeneric,
		RepoURL:          bareDir,
		DefaultBranch:    "main",
		AuthType:         contractModels.GitAuthNone,
		PlatformRepoID:   101,
		SourceMode:       contractModels.GitSourceModePlatformShared,
		SyncStrategy:     contractModels.GitSyncStrategyFetchAndRead,
		CollectGlobsJSON: datatypes.JSON([]byte(`["**/*.proto"]`)),
	}
	if err := db.Create(&repo).Error; err != nil {
		t.Fatalf("create repo: %v", err)
	}
	bundle := contractModels.GitProtoBundle{
		GitRepoID:        repo.ID,
		BundleName:       "shared-base-lib",
		TargetSchemaName: "shared-base-lib",
		Category:         contractModels.ProtoCategoryBaseLib,
		SubdirPath:       ".",
		IncludeDirsJSON:  datatypes.JSON([]byte(`["."]`)),
		FileGlobsJSON:    datatypes.JSON([]byte(`["**/*.proto"]`)),
		AutoCompile:      true,
	}
	if err := db.Create(&bundle).Error; err != nil {
		t.Fatalf("create bundle: %v", err)
	}

	if _, err := RunFourStagePipeline(ctx, db, reg, nil, repo.ID, PipelineOptions{
		Branch:             "main",
		CodesDir:           codesDir,
		ProtosDir:          protosDir,
		SharedWriteEnabled: true,
		SkipCompile:        true,
	}); err != nil {
		t.Fatalf("RunFourStagePipeline failed (expected no 23505): %v", err)
	}

	for round := 1; round <= 2; round++ {
		if _, err := ReNormalizeRepo(ctx, db, reg, nil, repo.ID, PipelineOptions{
			CodesDir:           codesDir,
			ProtosDir:          protosDir,
			SkipCompile:        true,
			TriggerBlastRadius: false,
		}); err != nil {
			t.Fatalf("ReNormalizeRepo round %d failed (expected no 23505): %v", round, err)
		}
	}

	var rows []contractModels.ProtoFile
	if err := db.Where("git_repo_id = ? AND is_deleted = false", repo.ID).Order("repo_file_path ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query proto files: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 active rows, got %d", len(rows))
	}
	if rows[0].FilePath == rows[1].FilePath {
		t.Fatalf("expected distinct file_path values, both got %q", rows[0].FilePath)
	}
	for _, r := range rows {
		if r.PipelineStatus != contractModels.ProtoPipelineQuarantined || r.QuarantineStage != contractModels.ProtoQuarantineStageNormalize {
			t.Fatalf("expected QUARANTINED at NORMALIZE for %s, got status=%s stage=%s", r.RepoFilePath, r.PipelineStatus, r.QuarantineStage)
		}
		if !strings.HasPrefix(r.StatusReason, "INTRA_REPO_PATH_CONFLICT:") {
			t.Fatalf("expected INTRA_REPO_PATH_CONFLICT reason for %s, got %q", r.RepoFilePath, r.StatusReason)
		}
	}
}

func TestCompilerPipeline_SameBundleLogicalPathCollapse_DisableStripPG_No23505(t *testing.T) {
	db, reg := setupGitClientTestDB(t)
	ctx := context.Background()
	codesDir := filepath.Join(t.TempDir(), "codes")
	protosDir := filepath.Join(t.TempDir(), "protos")

	bareDir := createBareGitRepoWithCommits(t, "main", []map[string]string{
		{
			"a/pg/Common.proto": "syntax = \"proto3\";\npackage acme.common;\nmessage CommonA { string id = 1; }\n",
			"b/pg/Common.proto": "syntax = \"proto3\";\npackage acme.common;\nmessage CommonB { string id = 1; }\n",
		},
	})

	repo := contractModels.GitRepo{
		Name:                    "collapse-disable-strip-pg-repo",
		Provider:                contractModels.GitProviderGeneric,
		RepoURL:                 bareDir,
		DefaultBranch:           "main",
		AuthType:                contractModels.GitAuthNone,
		PlatformRepoID:          102,
		SourceMode:              contractModels.GitSourceModePlatformShared,
		SyncStrategy:            contractModels.GitSyncStrategyFetchAndRead,
		RepoNormalizeConfigJSON: datatypes.JSON([]byte(`{"disable_strip_pg_segment":true}`)),
	}
	if err := db.Create(&repo).Error; err != nil {
		t.Fatalf("create repo: %v", err)
	}
	bundle := contractModels.GitProtoBundle{
		GitRepoID:        repo.ID,
		BundleName:       "common-bundle",
		TargetSchemaName: "common-bundle",
		Category:         contractModels.ProtoCategoryBusiness,
		SubdirPath:       ".",
		IncludeDirsJSON:  datatypes.JSON([]byte(`["."]`)),
		FileGlobsJSON:    datatypes.JSON([]byte(`["**/*.proto"]`)),
		AutoCompile:      true,
	}
	if err := db.Create(&bundle).Error; err != nil {
		t.Fatalf("create bundle: %v", err)
	}

	if _, err := RunFourStagePipeline(ctx, db, reg, nil, repo.ID, PipelineOptions{
		Branch:             "main",
		CodesDir:           codesDir,
		ProtosDir:          protosDir,
		SharedWriteEnabled: true,
		SkipCompile:        true,
	}); err != nil {
		t.Fatalf("RunFourStagePipeline failed: %v", err)
	}

	var rows []contractModels.ProtoFile
	if err := db.Where("git_repo_id = ? AND is_deleted = false", repo.ID).Order("repo_file_path ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query proto files: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
	if rows[0].FilePath == rows[1].FilePath {
		t.Fatalf("expected distinct file_path values, both got %q", rows[0].FilePath)
	}

	var normCount, quarCount int
	for _, r := range rows {
		switch r.PipelineStatus {
		case contractModels.ProtoPipelineNormalized:
			normCount++
		case contractModels.ProtoPipelineQuarantined:
			quarCount++
			if !strings.HasPrefix(r.StatusReason, "INTRA_BUNDLE_PATH_CONFLICT:") {
				t.Fatalf("expected INTRA_BUNDLE_PATH_CONFLICT reason on loser %s, got %q", r.RepoFilePath, r.StatusReason)
			}
		}
	}
	if normCount != 1 || quarCount != 1 {
		t.Fatalf("expected 1 NORMALIZED winner and 1 QUARANTINED loser, got norm=%d quar=%d", normCount, quarCount)
	}
}

func TestCompilerPipeline_SwapRenameAndSoftDeleteBeforeInsert_No23505(t *testing.T) {
	db, reg := setupGitClientTestDB(t)
	ctx := context.Background()
	codesDir := filepath.Join(t.TempDir(), "codes")
	protosDir := filepath.Join(t.TempDir(), "protos")

	// 场景 3a：DB 中两行占据了重跑后将互换的 (bundle_id, file_path)，验证 Phase 1 消除瞬态 23505
	bareSwap := createBareGitRepoWithCommits(t, "main", []map[string]string{
		{
			"pg/Foo.proto":     "syntax = \"proto3\";\npackage sw.swap;\nmessage MsgA { string id = 1; }\n",
			"sub/pg/Foo.proto": "syntax = \"proto3\";\npackage sw.swap;\nmessage Broken {\n  string missing_semi = 1\n}\n",
		},
	})
	swapRepo := contractModels.GitRepo{
		Name:             "swap-rename-repo",
		Provider:         contractModels.GitProviderGeneric,
		RepoURL:          bareSwap,
		DefaultBranch:    "main",
		AuthType:         contractModels.GitAuthNone,
		PlatformRepoID:   103,
		SourceMode:       contractModels.GitSourceModePlatformShared,
		SyncStrategy:     contractModels.GitSyncStrategyFetchAndRead,
		CollectGlobsJSON: datatypes.JSON([]byte(`["**/*.proto"]`)),
	}
	if err := db.Create(&swapRepo).Error; err != nil {
		t.Fatalf("create swapRepo: %v", err)
	}
	swapBundle := contractModels.GitProtoBundle{
		GitRepoID:        swapRepo.ID,
		BundleName:       "swap-bundle",
		TargetSchemaName: "swap-bundle",
		Category:         contractModels.ProtoCategoryBaseLib,
		SubdirPath:       ".",
		IncludeDirsJSON:  datatypes.JSON([]byte(`["."]`)),
		FileGlobsJSON:    datatypes.JSON([]byte(`["**/*.proto"]`)),
	}
	if err := db.Create(&swapBundle).Error; err != nil {
		t.Fatalf("create swapBundle: %v", err)
	}
	if _, err := RunFourStagePipeline(ctx, db, reg, nil, swapRepo.ID, PipelineOptions{
		Branch:             "main",
		CodesDir:           codesDir,
		ProtosDir:          protosDir,
		SharedWriteEnabled: true,
		SkipCompile:        true,
	}); err != nil {
		t.Fatalf("initial RunFourStagePipeline failed: %v", err)
	}

	var swapFiles []contractModels.ProtoFile
	if err := db.Where("git_repo_id = ? AND is_deleted = false", swapRepo.ID).Order("repo_file_path ASC").Find(&swapFiles).Error; err != nil || len(swapFiles) != 2 {
		t.Fatalf("expected 2 swap files, got %d err=%v", len(swapFiles), err)
	}
	lp0 := swapFiles[0].FilePath // Foo.proto
	lp1 := swapFiles[1].FilePath // sub/pg/Foo.proto
	if lp0 == lp1 {
		t.Fatalf("expected distinct initial file paths, got %q", lp0)
	}
	// 故意将两行的 file_path 互换落库，再触发 ReNormalizeRepo 使它们通过 Phase 1 换回原目标路径
	if err := db.Model(&contractModels.ProtoFile{}).Where("id = ?", swapFiles[0].ID).Update("file_path", "__swap_tmp__").Error; err != nil {
		t.Fatalf("swap tmp: %v", err)
	}
	if err := db.Model(&contractModels.ProtoFile{}).Where("id = ?", swapFiles[1].ID).Update("file_path", lp0).Error; err != nil {
		t.Fatalf("swap second: %v", err)
	}
	if err := db.Model(&contractModels.ProtoFile{}).Where("id = ?", swapFiles[0].ID).Update("file_path", lp1).Error; err != nil {
		t.Fatalf("swap first: %v", err)
	}

	if _, err := ReNormalizeRepo(ctx, db, reg, nil, swapRepo.ID, PipelineOptions{
		CodesDir:    codesDir,
		ProtosDir:   protosDir,
		SkipCompile: true,
	}); err != nil {
		t.Fatalf("ReNormalizeRepo after swapped file_path failed (expected Phase 1 temp move): %v", err)
	}

	var afterSwap0, afterSwap1 contractModels.ProtoFile
	if err := db.First(&afterSwap0, swapFiles[0].ID).Error; err != nil {
		t.Fatalf("query afterSwap0: %v", err)
	}
	if err := db.First(&afterSwap1, swapFiles[1].ID).Error; err != nil {
		t.Fatalf("query afterSwap1: %v", err)
	}
	if afterSwap0.FilePath != lp0 || afterSwap1.FilePath != lp1 {
		t.Fatalf("expected swapped paths restored to (%q, %q), got (%q, %q)", lp0, lp1, afterSwap0.FilePath, afterSwap1.FilePath)
	}

	// 场景 3b：新 commit 删除 a/pg/Foo.proto 并新增 b/pg/Foo.proto（均映射到 Foo.proto），验证 Phase 0 先软删
	bareDelAdd := createBareGitRepoWithCommits(t, "main", []map[string]string{
		{
			"a/pg/Foo.proto": "syntax = \"proto3\";\npackage acme.foo;\nmessage Foo { string old_field = 1; }\n",
		},
	})
	delAddRepo := contractModels.GitRepo{
		Name:           "del-add-same-logical-repo",
		Provider:       contractModels.GitProviderGeneric,
		RepoURL:        bareDelAdd,
		DefaultBranch:  "main",
		AuthType:       contractModels.GitAuthNone,
		PlatformRepoID: 104,
		SourceMode:     contractModels.GitSourceModePlatformShared,
		SyncStrategy:   contractModels.GitSyncStrategyFetchAndRead,
	}
	if err := db.Create(&delAddRepo).Error; err != nil {
		t.Fatalf("create delAddRepo: %v", err)
	}
	delAddBundle := contractModels.GitProtoBundle{
		GitRepoID:        delAddRepo.ID,
		BundleName:       "del-add-bundle",
		TargetSchemaName: "del-add-bundle",
		Category:         contractModels.ProtoCategoryBusiness,
		SubdirPath:       ".",
		IncludeDirsJSON:  datatypes.JSON([]byte(`["."]`)),
		FileGlobsJSON:    datatypes.JSON([]byte(`["**/*.proto"]`)),
	}
	if err := db.Create(&delAddBundle).Error; err != nil {
		t.Fatalf("create delAddBundle: %v", err)
	}
	if _, err := RunFourStagePipeline(ctx, db, reg, nil, delAddRepo.ID, PipelineOptions{
		Branch:             "main",
		CodesDir:           codesDir,
		ProtosDir:          protosDir,
		SharedWriteEnabled: true,
		SkipCompile:        true,
	}); err != nil {
		t.Fatalf("delAdd initial RunFourStagePipeline failed: %v", err)
	}

	pushMoreCommitToBareRepo(t, bareDelAdd, "main", map[string]string{
		"b/pg/Foo.proto": "syntax = \"proto3\";\npackage acme.foo;\nmessage Foo { string new_field = 1; }\n",
	})
	if _, err := RunFourStagePipeline(ctx, db, reg, nil, delAddRepo.ID, PipelineOptions{
		Branch:             "main",
		CodesDir:           codesDir,
		ProtosDir:          protosDir,
		SharedWriteEnabled: true,
		SkipCompile:        true,
	}); err != nil {
		t.Fatalf("delAdd second RunFourStagePipeline failed (expected Phase 0 soft-delete before insert): %v", err)
	}

	var activeFoo []contractModels.ProtoFile
	if err := db.Where("git_repo_id = ? AND is_deleted = false", delAddRepo.ID).Find(&activeFoo).Error; err != nil {
		t.Fatalf("query active Foo: %v", err)
	}
	if len(activeFoo) != 1 || activeFoo[0].RepoFilePath != "b/pg/Foo.proto" || activeFoo[0].FilePath != "Foo.proto" {
		t.Fatalf("expected 1 active row at b/pg/Foo.proto -> Foo.proto, got %+v", activeFoo)
	}
	var deletedFoo contractModels.ProtoFile
	if err := db.Where("git_repo_id = ? AND repo_file_path = ?", delAddRepo.ID, "a/pg/Foo.proto").First(&deletedFoo).Error; err != nil || !deletedFoo.IsDeleted {
		t.Fatalf("expected a/pg/Foo.proto soft-deleted, got deleted=%v err=%v", deletedFoo.IsDeleted, err)
	}
}

func TestCompilerPipeline_IncrementalRemoveCollisionSibling_AutoRecovers(t *testing.T) {
	db, reg := setupGitClientTestDB(t)
	ctx := context.Background()
	codesDir := filepath.Join(t.TempDir(), "codes")
	protosDir := filepath.Join(t.TempDir(), "protos")

	bareDir := createBareGitRepoWithCommits(t, "main", []map[string]string{
		{
			"sw/BasicTypeMsg.proto":    "syntax = \"proto3\";\npackage sw.base;\nmessage BasicType { string id = 1; }\n",
			"sw/pg/BasicTypeMsg.proto": "syntax = \"proto3\";\npackage sw.base;\nmessage BasicTypeDup { string id = 1; }\n",
		},
	})
	repo := contractModels.GitRepo{
		Name:             "incremental-recover-collision-repo",
		Provider:         contractModels.GitProviderGeneric,
		RepoURL:          bareDir,
		DefaultBranch:    "main",
		AuthType:         contractModels.GitAuthNone,
		PlatformRepoID:   105,
		SourceMode:       contractModels.GitSourceModePlatformShared,
		SyncStrategy:     contractModels.GitSyncStrategyFetchAndRead,
		CollectGlobsJSON: datatypes.JSON([]byte(`["**/*.proto"]`)),
	}
	if err := db.Create(&repo).Error; err != nil {
		t.Fatalf("create repo: %v", err)
	}
	bundle := contractModels.GitProtoBundle{
		GitRepoID:        repo.ID,
		BundleName:       "recover-bundle",
		TargetSchemaName: "recover-bundle",
		Category:         contractModels.ProtoCategoryBaseLib,
		SubdirPath:       ".",
		IncludeDirsJSON:  datatypes.JSON([]byte(`["."]`)),
		FileGlobsJSON:    datatypes.JSON([]byte(`["**/*.proto"]`)),
	}
	if err := db.Create(&bundle).Error; err != nil {
		t.Fatalf("create bundle: %v", err)
	}

	if _, err := RunFourStagePipeline(ctx, db, reg, nil, repo.ID, PipelineOptions{
		Branch:             "main",
		CodesDir:           codesDir,
		ProtosDir:          protosDir,
		SharedWriteEnabled: true,
		SkipCompile:        true,
	}); err != nil {
		t.Fatalf("initial RunFourStagePipeline failed: %v", err)
	}

	// 移除碰撞兄弟文件 sw/pg/BasicTypeMsg.proto，仅保留 sw/BasicTypeMsg.proto，且以 ForceRenormalize=false 增量同步
	pushMoreCommitToBareRepo(t, bareDir, "main", map[string]string{
		"sw/BasicTypeMsg.proto": "syntax = \"proto3\";\npackage sw.base;\nmessage BasicType { string id = 1; }\n",
	})

	res2, err := RunFourStagePipeline(ctx, db, reg, nil, repo.ID, PipelineOptions{
		Branch:             "main",
		CodesDir:           codesDir,
		ProtosDir:          protosDir,
		SharedWriteEnabled: true,
		SkipCompile:        true,
		ForceRenormalize:   false,
	})
	if err != nil {
		t.Fatalf("incremental RunFourStagePipeline failed: %v", err)
	}
	if res2.NormalizedCount != 1 || res2.QuarantinedCount != 0 {
		t.Fatalf("expected NormalizedCount=1 QuarantinedCount=0 after sibling removal, got norm=%d quar=%d",
			res2.NormalizedCount, res2.QuarantinedCount)
	}

	var kept, removed contractModels.ProtoFile
	if err := db.Where("git_repo_id = ? AND repo_file_path = ?", repo.ID, "sw/BasicTypeMsg.proto").First(&kept).Error; err != nil {
		t.Fatalf("query kept file: %v", err)
	}
	if kept.PipelineStatus != contractModels.ProtoPipelineNormalized || kept.QuarantineStage != contractModels.ProtoQuarantineStageNone || kept.StatusReason != "" {
		t.Fatalf("expected sw/BasicTypeMsg.proto recovered to NORMALIZED, got status=%s stage=%s reason=%q",
			kept.PipelineStatus, kept.QuarantineStage, kept.StatusReason)
	}
	if err := db.Where("git_repo_id = ? AND repo_file_path = ?", repo.ID, "sw/pg/BasicTypeMsg.proto").First(&removed).Error; err != nil {
		t.Fatalf("query removed file: %v", err)
	}
	if !removed.IsDeleted {
		t.Fatalf("expected sw/pg/BasicTypeMsg.proto soft-deleted")
	}
}
