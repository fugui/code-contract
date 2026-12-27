package pool

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"code-common/backend/testdb"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/gitclient/normalize"
	"code-contract/internal/testutil"
	"code-contract/models"

	"gorm.io/gorm"
)

func TestMain(m *testing.M) {
	os.Exit(testdb.RunMain(m))
}

func setupGitClientTestDB(t *testing.T) (*gorm.DB, *decoder.Registry) {
	t.Helper()
	db := testutil.SetupContractDB(t)
	reg, err := decoder.NewRegistry(db)
	if err != nil {
		t.Fatalf("NewRegistry failed: %v", err)
	}
	return db, reg
}

func runGitFixtureCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func createBareGitRepoWithCommits(t *testing.T, branch string, commits []map[string]string) string {
	t.Helper()
	base := t.TempDir()
	bareDir := filepath.Join(base, "remote.git")
	workDir := filepath.Join(base, "work")

	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=ContractBot",
			"GIT_AUTHOR_EMAIL=bot@example.com",
			"GIT_COMMITTER_NAME=ContractBot",
			"GIT_COMMITTER_EMAIL=bot@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	if err := os.MkdirAll(bareDir, 0755); err != nil {
		t.Fatalf("mkdir bare: %v", err)
	}
	if err := os.MkdirAll(workDir, 0755); err != nil {
		t.Fatalf("mkdir work: %v", err)
	}
	runGit(bareDir, "init", "--bare")
	runGit(workDir, "init", "-b", branch)

	prevFiles := make(map[string]struct{})
	for idx, files := range commits {
		for old := range prevFiles {
			if _, keep := files[old]; !keep {
				_ = os.Remove(filepath.Join(workDir, filepath.FromSlash(old)))
			}
		}
		prevFiles = make(map[string]struct{}, len(files))
		for rel, content := range files {
			prevFiles[rel] = struct{}{}
			abs := filepath.Join(workDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(abs), 0755); err != nil {
				t.Fatalf("mkdir file parent: %v", err)
			}
			if err := os.WriteFile(abs, []byte(content), 0644); err != nil {
				t.Fatalf("write file %s: %v", rel, err)
			}
		}
		runGit(workDir, "add", "-A")
		runGit(workDir, "commit", "--allow-empty", "-m", "commit-"+string(rune('A'+idx)))
	}
	runGit(workDir, "remote", "add", "origin", bareDir)
	runGit(workDir, "push", "-u", "origin", branch)
	return bareDir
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
		NormalizerVersion: normalize.RuleNormalizerBaseVersion,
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
