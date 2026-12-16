package protosandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"code-common/backend/gitsync"
	"code-contract/config"
	"code-contract/internal/server/gitclient"
	"code-contract/models"

	"gorm.io/gorm"
)

// UpOptions 控制沙箱初始化与一键联动流程。
type UpOptions struct {
	ScaleCount     int
	RunSync        bool
	ActivateGroupA bool
	SeedBindings   bool
}

// UpResult 汇总沙箱初始化与同步激活输出。
type UpResult struct {
	ReposInitialized int                            `json:"repos_initialized"`
	SharedBaseDir    string                         `json:"shared_base_dir"`
	SeedSummary      *SeedSummary                   `json:"seed_summary,omitempty"`
	SyncJob          *models.ProtoSyncJob           `json:"sync_job,omitempty"`
	ReconcileRun     *models.ProtoPoolReconcileRun  `json:"reconcile_run,omitempty"`
	ReconcileReport  *gitclient.PoolReconcileReport `json:"reconcile_report,omitempty"`
	ActivatedSchemas []string                       `json:"activated_schemas,omitempty"`
	Warnings         []string                       `json:"warnings,omitempty"`
}

// SandboxStatus 描述沙箱当前运行状态。
type SandboxStatus struct {
	TotalRepos        int            `json:"total_repos"`
	LocalCachesReady  int            `json:"local_caches_ready"`
	ProtoStatusCounts map[string]int `json:"proto_status_counts"`
	CompiledSchemas   int            `json:"compiled_schemas"`
	ActiveSchemas     int            `json:"active_schemas"`
	DocSymbols        int64          `json:"doc_symbols"`
	MRCheckRuns       int64          `json:"mr_check_runs"`
}

// Up 一键生成本地 Git 缓存、播种平台数据，并按需执行同步、全池协调与 Group A 描述集激活。
func Up(ctx context.Context, db *gorm.DB, cfg *config.Config, opts UpOptions) (*UpResult, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if cfg == nil {
		cfg = &config.AppConfig
	}
	if ctx == nil {
		ctx = context.Background()
	}

	codesDir := cfg.Storage.GetCodesDir()
	baseDir, err := WriteSharedBaseDir(codesDir)
	if err != nil {
		return nil, err
	}

	fixtures := StandardFixtures()
	if opts.ScaleCount > 0 {
		fixtures = append(fixtures, BuildScaleFixtures(opts.ScaleCount)...)
	}

	for _, fx := range fixtures {
		if _, _, gErr := InitSandboxGitRepo(codesDir, fx); gErr != nil {
			return nil, fmt.Errorf("初始化本地沙箱仓库 %s 失败: %w", fx.Name, gErr)
		}
	}

	seedSum, err := SeedSandboxDB(ctx, db, fixtures, SeedOptions{
		IncludeScaleRepos: opts.ScaleCount > 0,
		SeedBindings:      opts.SeedBindings,
	})
	if err != nil {
		return nil, err
	}

	res := &UpResult{
		ReposInitialized: len(fixtures),
		SharedBaseDir:    baseDir,
		SeedSummary:      seedSum,
		Warnings:         append([]string(nil), seedSum.Warnings...),
	}

	if opts.RunSync || opts.ActivateGroupA {
		job, reconRun, reconReport, syncErr := syncSandboxBaseline(ctx, db, cfg, opts.ActivateGroupA)
		if syncErr != nil {
			return nil, fmt.Errorf("运行沙箱版本流水线失败: %w", syncErr)
		}
		res.SyncJob = job
		res.ReconcileRun = reconRun
		res.ReconcileReport = reconReport
		if opts.ActivateGroupA {
			res.ActivatedSchemas, err = activeGroupASchemas(ctx, db, job)
			if err != nil {
				return nil, err
			}
		}
	}

	return res, nil
}

// Down 彻底卸载所有沙箱记录与本地沙箱缓存。
func Down(ctx context.Context, db *gorm.DB, cfg *config.Config) (*CleanSummary, error) {
	if cfg == nil {
		cfg = &config.AppConfig
	}
	return CleanSandboxDB(ctx, db, cfg.Storage.GetCodesDir(), cfg.Storage.GetProtosDir())
}

// Reset 先清理后重建沙箱。
func Reset(ctx context.Context, db *gorm.DB, cfg *config.Config, opts UpOptions) (*UpResult, error) {
	if _, err := Down(ctx, db, cfg); err != nil {
		return nil, err
	}
	return Up(ctx, db, cfg, opts)
}

// sandboxRepos 只查询沙箱产品的默认版本，其他产品或版本可使用完全相同的仓名。
func sandboxRepos(ctx context.Context, db *gorm.DB) *gorm.DB {
	product := db.Model(&models.PlatformArchElement{}).Select("id").Where("identifier = ? AND type = ?", "SANDBOX_DEMO", models.ArchElemTypeProduct)
	v := db.Model(&models.ProductVersion{}).Select("id").Where("product_id IN (?) AND is_default", product)
	return db.WithContext(ctx).Where("version_id IN (?) AND repo_url LIKE ?", v, SandboxURLPrefix+"%")
}

// Status 查询当前沙箱仓库、缓存、编译描述集与活体文档状态。
func Status(ctx context.Context, db *gorm.DB, cfg *config.Config) (*SandboxStatus, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if cfg == nil {
		cfg = &config.AppConfig
	}
	if ctx == nil {
		ctx = context.Background()
	}

	codesDir := cfg.Storage.GetCodesDir()
	var gitRepos []models.GitRepo
	if err := sandboxRepos(ctx, db).Find(&gitRepos).Error; err != nil {
		return nil, err
	}

	st := &SandboxStatus{
		TotalRepos:        len(gitRepos),
		ProtoStatusCounts: map[string]int{},
	}
	gitRepoIDs := make([]uint64, 0, len(gitRepos))
	for _, r := range gitRepos {
		gitRepoIDs = append(gitRepoIDs, r.ID)
		st.ProtoStatusCounts[r.ProtoStatus]++
		if lp, err := gitsync.ResolveRepoLocalPath(codesDir, r.RepoURL); err == nil {
			if info, statErr := os.Stat(filepath.Join(lp, ".git")); statErr == nil && info.IsDir() {
				st.LocalCachesReady++
			}
		}
	}

	if len(gitRepoIDs) > 0 {
		var schemas []models.ProtoSchema
		_ = db.WithContext(ctx).Select("id, is_active").Where("git_repo_id IN ?", gitRepoIDs).Find(&schemas).Error
		schemaIDs := make([]uint64, 0, len(schemas))
		for _, s := range schemas {
			st.CompiledSchemas++
			if s.IsActive {
				st.ActiveSchemas++
			}
			schemaIDs = append(schemaIDs, s.ID)
		}
		if len(schemaIDs) > 0 {
			_ = db.WithContext(ctx).Model(&models.ProtoDocSymbol{}).Where("schema_id IN ?", schemaIDs).Count(&st.DocSymbols).Error
		}
		_ = db.WithContext(ctx).Model(&models.MRCheckRun{}).Where("git_repo_id IN ?", gitRepoIDs).Count(&st.MRCheckRuns).Error
	}
	return st, nil
}

func runSandboxPipeline(ctx context.Context, db *gorm.DB, cfg *config.Config, repoIDs []uint64, activate bool) (*gitclient.VersionRunResult, error) {
	var product models.PlatformArchElement
	if err := db.WithContext(ctx).Where("identifier = ? AND type = ?", "SANDBOX_DEMO", models.ArchElemTypeProduct).First(&product).Error; err != nil {
		return nil, err
	}
	req := gitclient.SyncAllRequest{ProductID: product.ID, Scope: models.SyncJobScopeAll, CachePolicy: models.SyncCachePolicyCacheOnly, TriggeredBy: "proto-sandbox"}
	if len(repoIDs) > 0 {
		req.Scope = models.SyncJobScopeSelected
		req.RepoIDs = repoIDs
	}
	mode := models.PublishModePreview
	if activate {
		mode = models.PublishModeAuto
	}
	return gitclient.ExecuteVersionPipeline(ctx, db, cfg.Storage, gitclient.VersionRunRequest{Action: "RUN", SyncAllRequest: req, PublishMode: mode})
}

func syncSelectedSandboxRepos(ctx context.Context, db *gorm.DB, cfg *config.Config, repoIDs []uint64) (*models.ProtoSyncJob, error) {
	if len(repoIDs) == 0 {
		return nil, nil
	}
	r, err := runSandboxPipeline(ctx, db, cfg, repoIDs, true)
	if r == nil {
		return nil, err
	}
	return r.Sync, err
}

func syncSandboxBaseline(ctx context.Context, db *gorm.DB, cfg *config.Config, activate bool) (*models.ProtoSyncJob, *models.ProtoPoolReconcileRun, *gitclient.PoolReconcileReport, error) {
	result, err := runSandboxPipeline(ctx, db, cfg, nil, activate)
	if result == nil {
		return nil, nil, nil, err
	}
	var report *gitclient.PoolReconcileReport
	if result.Reconcile != nil && len(result.Reconcile.ReportJSON) > 0 {
		if e := json.Unmarshal(result.Reconcile.ReportJSON, &report); e != nil {
			return result.Sync, result.Reconcile, nil, e
		}
	}
	return result.Sync, result.Reconcile, report, err
}

// 发布切换由版本流水线统一完成，只读取本次发布后已生效的 A 组契约。
func activeGroupASchemas(ctx context.Context, db *gorm.DB, job *models.ProtoSyncJob) ([]string, error) {
	if job == nil {
		return nil, errors.New("缺少沙箱同步记录")
	}
	var groupANames []string
	for _, fx := range StandardFixtures() {
		if fx.IsGroupA {
			groupANames = append(groupANames, fx.Name)
		}
	}
	var names []string
	err := models.WithPool(db.WithContext(ctx), job.ProductID, job.VersionID, func(tx *gorm.DB) error {
		repos := tx.Model(&models.GitRepo{}).Select("id").Where("name IN ?", groupANames)
		return tx.Model(&models.ProtoSchema{}).Where("is_active AND git_repo_id IN (?)", repos).Order("name").Pluck("name", &names).Error
	})
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, errors.New("沙箱版本未激活任何 Group A 描述集")
	}
	return names, nil
}
