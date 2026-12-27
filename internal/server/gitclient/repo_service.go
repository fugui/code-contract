package gitclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"code-contract/config"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/protodoc"
	"code-contract/models"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// RepoServiceError 表示 GitRepo/Bundle 服务层携带 HTTP 状态码及可选业务码的错误。
type RepoServiceError struct {
	Status  int
	Code    string
	Message string
}

func (e *RepoServiceError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func newRepoServiceError(status int, msg string) *RepoServiceError {
	return &RepoServiceError{Status: status, Message: msg}
}

// GitProtoBundleDTO Monorepo Bundle 标准化响应模型（已将 JSONB 数组字段直接解码为字符串切片）。
type GitProtoBundleDTO struct {
	ID               uint64     `json:"id"`
	GitRepoID        uint64     `json:"git_repo_id"`
	BundleName       string     `json:"bundle_name"`
	TargetSchemaName string     `json:"target_schema_name"`
	Category         string     `json:"category"`
	SubdirPath       string     `json:"subdir_path"`
	IncludeDirs      []string   `json:"include_dirs"`
	EntryFiles       []string   `json:"entry_files"`
	FileGlobs        []string   `json:"file_globs"`
	ExcludeGlobs     []string   `json:"exclude_globs"`
	AutoCompile      bool       `json:"auto_compile"`
	AutoActivate     bool       `json:"auto_activate"`
	MRAutoPublish    string     `json:"mr_auto_publish"`
	LintOnSync       bool       `json:"lint_on_sync"`
	LastSyncCommit   string     `json:"last_sync_commit"`
	LastSyncAt       *time.Time `json:"last_sync_at,omitempty"`
	LastSchemaID     *uint64    `json:"last_schema_id,omitempty"`
	Description      string     `json:"description"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// GitRepoResponseDTO 严格脱敏后的 GitRepo 接口输出模型（融合只读 code-bench 平台元数据与契约治理字段）。
type GitRepoResponseDTO struct {
	VersionID             uint                `json:"version_id"`
	ResolvedRefType       string              `json:"resolved_ref_type"`
	ID                    uint64              `json:"id"`
	PlatformRepoID        uint64              `json:"platform_repo_id"`
	SourceMode            string              `json:"source_mode"`
	SyncStrategy          string              `json:"sync_strategy"`
	ProtoStatus           string              `json:"proto_status"`
	SyncEnabled           bool                `json:"sync_enabled"`
	SubsystemSlug         string              `json:"subsystem_slug"`
	ExportTargetSubsystem string              `json:"export_target_subsystem"`
	ExportTargetRepoDir   string              `json:"export_target_repo_dir"`
	EffectiveExportDir    string              `json:"effective_export_dir"`
	HasExportOverride     bool                `json:"has_export_override"`
	StripPrefixes         []string            `json:"strip_prefixes,omitempty"`
	PathRewrites          map[string]string   `json:"path_rewrites,omitempty"`
	RepoNormalizeConfig   datatypes.JSON      `json:"repo_normalize_config,omitempty"`
	ServiceGroup          string              `json:"service_group"`
	DepartmentID          uint                `json:"department_id"`
	DepartmentName        string              `json:"department_name"`
	DeptPath              string              `json:"dept_path,omitempty"`
	OwnerID               uint                `json:"owner_id"`
	OwnerName             string              `json:"owner_name"`
	IsPlatformActive      bool                `json:"is_platform_active"`
	ResolvedBranch        string              `json:"resolved_branch"`
	LastFetchedAt         *time.Time          `json:"last_fetched_at,omitempty"`
	RefCommitTime         *time.Time          `json:"ref_commit_time,omitempty"`
	LastCollectedCommit   string              `json:"last_collected_commit"`
	IsStale               bool                `json:"is_stale"`
	WhitelistCount        int                 `json:"whitelist_count"`
	NormalizedCount       int                 `json:"normalized_count"`
	QuarantinedCount      int                 `json:"quarantined_count"`
	ExternalCopyCount     int                 `json:"external_copy_count"`
	Name                  string              `json:"name"`
	Provider              string              `json:"provider"`
	RepoURL               string              `json:"repo_url"`
	APIBaseURL            string              `json:"api_base_url"`
	DefaultBranch         string              `json:"default_branch"`
	AuthType              string              `json:"auth_type"`
	HasCredentials        bool                `json:"has_credentials"`
	CredentialHint        string              `json:"credential_hint"`
	HasWebhookSecret      bool                `json:"has_webhook_secret"`
	SyncMode              string              `json:"sync_mode"`
	PollIntervalSec       int                 `json:"poll_interval_sec"`
	AutoCompile           bool                `json:"auto_compile"`
	AutoActivate          bool                `json:"auto_activate"`
	LintOnSync            bool                `json:"lint_on_sync"`
	LastSyncAt            *time.Time          `json:"last_sync_at,omitempty"`
	LastSyncCommit        string              `json:"last_sync_commit"`
	LastSyncStatus        string              `json:"last_sync_status"`
	LastSyncError         string              `json:"last_sync_error"`
	Description           string              `json:"description"`
	CreatedBy             uint                `json:"created_by"`
	CreatedAt             time.Time           `json:"created_at"`
	UpdatedAt             time.Time           `json:"updated_at"`
	Bundles               []GitProtoBundleDTO `json:"bundles"`
}

// BundleUpsertInput 新增或更新 Monorepo Bundle 的入参。
type BundleUpsertInput struct {
	BundleName       string   `json:"bundle_name"`
	Name             string   `json:"name"`
	TargetSchemaName string   `json:"target_schema_name"`
	Category         string   `json:"category"`
	TargetCategory   string   `json:"target_category"`
	SubdirPath       string   `json:"subdir_path"`
	ProtoRootDir     string   `json:"proto_root_dir"`
	IncludeDirs      []string `json:"include_dirs"`
	ProtoIncludeDirs []string `json:"proto_include_dirs"`
	EntryFiles       []string `json:"entry_files"`
	FileGlobs        []string `json:"file_globs"`
	ExcludeGlobs     []string `json:"exclude_globs"`
	AutoCompile      *bool    `json:"auto_compile"`
	AutoCompileAlias *bool    `json:"auto_compile_on_merge"`
	AutoActivate     *bool    `json:"auto_activate"`
	AutoActAlias     *bool    `json:"auto_activate_on_merge"`
	MRAutoPublish    string   `json:"mr_auto_publish"`
	LintOnSync       *bool    `json:"lint_on_sync"`
	Description      string   `json:"description"`
}

// GitRepoUpdateInput 更新 contract 侧仓库契约配置的入参。
type GitRepoUpdateInput struct {
	SyncEnabled        *bool   `json:"sync_enabled"`
	SyncStrategy       *string `json:"sync_strategy"`
	SyncMode           *string `json:"sync_mode"`
	PollIntervalSec    *int    `json:"poll_interval_sec"`
	AutoCompile        *bool   `json:"auto_compile"`
	AutoActivate       *bool   `json:"auto_activate"`
	LintOnSync         *bool   `json:"lint_on_sync"`
	Description        *string `json:"description"`
	Name               *string `json:"name"`
	RepoURL            *string `json:"repo_url"`
	DefaultBranch      *string `json:"default_branch"`
	CredentialPlain    *string `json:"credential_plain"`
	WebhookSecretPlain *string `json:"webhook_secret_plain"`
}

// ListGitReposInput 分页查询已对齐 Git 仓库列表的入参。
type ListGitReposInput struct {
	ProductID      uint
	PoolVersionID  uint
	Page           int
	PageSize       int
	SubsystemID    uint
	Provider       string
	LastSyncStatus string
	ProtoStatus    string
	SyncEnabled    *bool
	HasQuarantined *bool
	ServiceGroup   string
	Search         string
}

// ListGitReposResult 分页查询 Git 仓库列表结果。
type ListGitReposResult struct {
	Items      []GitRepoResponseDTO `json:"items"`
	Total      int64                `json:"total"`
	Page       int                  `json:"page"`
	PageSize   int                  `json:"page_size"`
	TotalPages int                  `json:"total_pages"`
}

// GitRepoConsistencyResult 远端源码一致性只读对账响应。
type GitRepoConsistencyResult struct {
	RepoID          uint64                `json:"repo_id"`
	RepoName        string                `json:"repo_name"`
	BundleID        *uint64               `json:"bundle_id"`
	Branch          string                `json:"branch"`
	CommitSHA       string                `json:"commit_sha"`
	HeadCommitSHA   string                `json:"head_commit_sha"`
	InSync          bool                  `json:"in_sync"`
	RemoteOnlyFiles []string              `json:"remote_only_files"`
	DBOnlyFiles     []string              `json:"db_only_files"`
	ModifiedFiles   []string              `json:"modified_files"`
	Summary         ConsistencySummary    `json:"summary"`
	Items           []ConsistencyFileItem `json:"items"`
	CheckedAt       string                `json:"checked_at"`
}

func applyGitRepoScope(db *gorm.DB, productID uint) *gorm.DB {
	if productID == 0 {
		return db.Where("product_id IS NULL OR product_id = 0")
	}
	return db.Where("product_id = ?", productID)
}

func isRepoUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate key") || strings.Contains(msg, "unique constraint") || strings.Contains(msg, "23505")
}

// ToGitProtoBundleDTO 将 GitProtoBundle 模型转换为前端 DTO。
func ToGitProtoBundleDTO(b models.GitProtoBundle) GitProtoBundleDTO {
	return GitProtoBundleDTO{
		ID:               b.ID,
		GitRepoID:        b.GitRepoID,
		BundleName:       b.BundleName,
		TargetSchemaName: b.TargetSchemaName,
		Category:         b.Category,
		SubdirPath:       b.SubdirPath,
		IncludeDirs:      b.IncludeDirs(),
		EntryFiles:       b.EntryFiles(),
		FileGlobs:        b.FileGlobs(),
		ExcludeGlobs:     b.ExcludeGlobs(),
		AutoCompile:      b.AutoCompile,
		AutoActivate:     b.AutoActivate,
		MRAutoPublish:    b.MRAutoPublish,
		LintOnSync:       b.LintOnSync,
		LastSyncCommit:   b.LastSyncCommit,
		LastSyncAt:       b.LastSyncAt,
		LastSchemaID:     b.LastSchemaID,
		Description:      b.Description,
		CreatedAt:        b.CreatedAt,
		UpdatedAt:        b.UpdatedAt,
	}
}

// ComputeRepoIsStale 判断仓库最近同步/拉取是否超出配置的过期阈值。
func ComputeRepoIsStale(repo models.GitRepo) bool {
	threshold := 6 * time.Hour
	if parsed, err := time.ParseDuration(strings.TrimSpace(config.AppConfig.ProtoCollect.StaleThreshold)); err == nil && parsed > 0 {
		threshold = parsed
	}
	if repo.LastSyncAt != nil && !repo.LastSyncAt.IsZero() {
		return time.Since(*repo.LastSyncAt) > threshold
	}
	if repo.LastFetchedAt != nil && !repo.LastFetchedAt.IsZero() {
		return time.Since(*repo.LastFetchedAt) > threshold
	}
	return false
}

// ToGitRepoResponseDTO 将 GitRepo 与其 Bundles 组装为严格脱敏后的输出模型。
func ToGitRepoResponseDTO(repo models.GitRepo, bundles []models.GitProtoBundle) GitRepoResponseDTO {
	redacted := repo.ToRedactedDTO()
	bundleDTOs := make([]GitProtoBundleDTO, 0, len(bundles))
	for _, b := range bundles {
		bundleDTOs = append(bundleDTOs, ToGitProtoBundleDTO(b))
	}
	subSlug := strings.TrimSpace(repo.SubsystemSlug)
	if subSlug == "" {
		subSlug = UnassignedSubsystemSlug
	}
	effSub := strings.TrimSpace(repo.ExportTargetSubsystem)
	if effSub == "" {
		effSub = subSlug
	}
	effRepoDir := strings.TrimSpace(repo.ExportTargetRepoDir)
	if effRepoDir == "" {
		effRepoDir = NormalizeSlug(repo.Name, nil, fmt.Sprintf("repo:%d", repo.ID), false)
	}
	hasOverride := strings.TrimSpace(repo.ExportTargetSubsystem) != "" ||
		strings.TrimSpace(repo.ExportTargetRepoDir) != "" ||
		len(redacted.StripPrefixes) > 0 ||
		len(redacted.PathRewrites) > 0

	return GitRepoResponseDTO{
		VersionID:             repo.VersionID,
		ResolvedRefType:       repo.ResolvedRefType,
		ID:                    redacted.ID,
		PlatformRepoID:        redacted.PlatformRepoID,
		SourceMode:            redacted.SourceMode,
		SyncStrategy:          redacted.SyncStrategy,
		ProtoStatus:           redacted.ProtoStatus,
		SyncEnabled:           redacted.SyncEnabled,
		SubsystemSlug:         subSlug,
		ExportTargetSubsystem: repo.ExportTargetSubsystem,
		ExportTargetRepoDir:   repo.ExportTargetRepoDir,
		EffectiveExportDir:    "clean/" + effSub + "/" + effRepoDir,
		HasExportOverride:     hasOverride,
		StripPrefixes:         redacted.StripPrefixes,
		PathRewrites:          redacted.PathRewrites,
		RepoNormalizeConfig:   repo.RepoNormalizeConfigJSON,
		IsPlatformActive:      true,
		ResolvedBranch:        repo.ResolvedBranch,
		LastFetchedAt:         repo.LastFetchedAt,
		RefCommitTime:         repo.RefCommitTime,
		LastCollectedCommit:   repo.LastCollectedCommit,
		IsStale:               ComputeRepoIsStale(repo),
		Name:                  redacted.Name,
		Provider:              redacted.Provider,
		RepoURL:               redacted.RepoURL,
		APIBaseURL:            redacted.APIBaseURL,
		DefaultBranch:         redacted.DefaultBranch,
		AuthType:              redacted.AuthType,
		HasCredentials:        redacted.HasCredentials,
		CredentialHint:        redacted.CredentialHint,
		HasWebhookSecret:      redacted.HasWebhookSecret,
		SyncMode:              redacted.SyncMode,
		PollIntervalSec:       redacted.PollIntervalSec,
		AutoCompile:           redacted.AutoCompile,
		AutoActivate:          redacted.AutoActivate,
		LintOnSync:            redacted.LintOnSync,
		LastSyncAt:            redacted.LastSyncAt,
		LastSyncCommit:        redacted.LastSyncCommit,
		LastSyncStatus:        redacted.LastSyncStatus,
		LastSyncError:         redacted.LastSyncError,
		Description:           redacted.Description,
		CreatedBy:             redacted.CreatedBy,
		CreatedAt:             redacted.CreatedAt,
		UpdatedAt:             redacted.UpdatedAt,
		Bundles:               bundleDTOs,
	}
}

// LoadRepoWithBundles 按产品域加载单个 GitRepo 及旗下所有 Bundles。
func LoadRepoWithBundles(db *gorm.DB, productID uint, repoID uint64) (*models.GitRepo, []models.GitProtoBundle, error) {
	var repo models.GitRepo
	if err := applyGitRepoScope(db, productID).First(&repo, repoID).Error; err != nil {
		return nil, nil, err
	}
	var bundles []models.GitProtoBundle
	if err := db.Where("git_repo_id = ?", repo.ID).Order("id ASC").Find(&bundles).Error; err != nil {
		return nil, nil, err
	}
	return &repo, bundles, nil
}

func normalizeGitSyncMode(raw string) (string, error) {
	v := strings.ToUpper(strings.TrimSpace(raw))
	if v == "" {
		return models.GitSyncManual, nil
	}
	switch v {
	case models.GitSyncWebhook, models.GitSyncPoll, models.GitSyncManual:
		return v, nil
	default:
		return "", fmt.Errorf("非法的 sync_mode 值 %q，允许 WEBHOOK/POLL/MANUAL", raw)
	}
}

func normalizeBundleCategory(raw string) (string, error) {
	v := strings.ToUpper(strings.TrimSpace(raw))
	if v == "" {
		return models.ProtoCategoryBusiness, nil
	}
	switch v {
	case models.ProtoCategoryBaseLib, models.ProtoCategoryBusiness, models.ProtoCategoryGateway:
		return v, nil
	default:
		return "", fmt.Errorf("非法的 Bundle category 值 %q，允许 BASE_LIB/BUSINESS/GATEWAY", raw)
	}
}

func normalizeMRAutoPublish(raw string) (string, error) {
	v := strings.ToUpper(strings.TrimSpace(raw))
	if v == "" {
		return models.MRAutoPublishDisabled, nil
	}
	switch v {
	case models.MRAutoPublishDisabled, models.MRAutoPublishDraftOnly, models.MRAutoPublishAutoActivate:
		return v, nil
	default:
		return "", fmt.Errorf("非法的 mr_auto_publish 值 %q，允许 DISABLED/DRAFT_ONLY/AUTO_ACTIVATE", raw)
	}
}

func sanitizeRelativePathSlice(paths []string, allowGlob bool, fallback []string) (datatypes.JSON, error) {
	cleaned := make([]string, 0, len(paths))
	for _, p := range paths {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		if allowGlob {
			if strings.ContainsAny(trimmed, "\x00\\") || strings.HasPrefix(trimmed, "/") {
				return nil, fmt.Errorf("%w: 非法匹配模式 (%q)", decoder.ErrPathTraversalDenied, trimmed)
			}
			for _, seg := range strings.Split(trimmed, "/") {
				if seg == ".." {
					return nil, fmt.Errorf("%w: 匹配模式禁止 '..' (%q)", decoder.ErrPathTraversalDenied, trimmed)
				}
			}
			cleaned = append(cleaned, trimmed)
			continue
		}
		safe, err := SanitizeSubdirPath(trimmed)
		if err != nil {
			return nil, err
		}
		cleaned = append(cleaned, safe)
	}
	if len(cleaned) == 0 && len(fallback) > 0 {
		cleaned = fallback
	}
	raw, err := json.Marshal(cleaned)
	if err != nil {
		return nil, err
	}
	return datatypes.JSON(raw), nil
}

func buildBundleModelFromInput(repo *models.GitRepo, p BundleUpsertInput) (*models.GitProtoBundle, error) {
	targetSchema := strings.TrimSpace(p.TargetSchemaName)
	if targetSchema == "" {
		return nil, errors.New("Bundle 必须指定 target_schema_name")
	}
	bName := strings.TrimSpace(p.BundleName)
	if bName == "" {
		bName = strings.TrimSpace(p.Name)
	}
	if bName == "" {
		bName = targetSchema
	}

	rawCat := strings.TrimSpace(p.Category)
	if rawCat == "" {
		rawCat = strings.TrimSpace(p.TargetCategory)
	}
	cat, err := normalizeBundleCategory(rawCat)
	if err != nil {
		return nil, err
	}

	rawSubdir := strings.TrimSpace(p.SubdirPath)
	if rawSubdir == "" {
		rawSubdir = strings.TrimSpace(p.ProtoRootDir)
	}
	subdir, err := SanitizeSubdirPath(rawSubdir)
	if err != nil {
		return nil, err
	}

	rawInc := p.IncludeDirs
	if len(rawInc) == 0 {
		rawInc = p.ProtoIncludeDirs
	}
	incJSON, err := sanitizeRelativePathSlice(rawInc, false, []string{"."})
	if err != nil {
		return nil, err
	}
	entryJSON, err := sanitizeRelativePathSlice(p.EntryFiles, false, []string{})
	if err != nil {
		return nil, err
	}
	fileGlobsJSON, err := sanitizeRelativePathSlice(p.FileGlobs, true, []string{"*.proto"})
	if err != nil {
		return nil, err
	}
	excludeGlobsJSON, err := sanitizeRelativePathSlice(p.ExcludeGlobs, true, []string{})
	if err != nil {
		return nil, err
	}

	mrPub, err := normalizeMRAutoPublish(p.MRAutoPublish)
	if err != nil {
		return nil, err
	}

	autoCompile := repo.AutoCompile
	if p.AutoCompile != nil {
		autoCompile = *p.AutoCompile
	} else if p.AutoCompileAlias != nil {
		autoCompile = *p.AutoCompileAlias
	}

	autoActivate := repo.AutoActivate
	if p.AutoActivate != nil {
		autoActivate = *p.AutoActivate
	} else if p.AutoActAlias != nil {
		autoActivate = *p.AutoActAlias
	}

	lintOnSync := repo.LintOnSync
	if p.LintOnSync != nil {
		lintOnSync = *p.LintOnSync
	}

	var prodID uint
	if repo.ProductID != nil {
		prodID = *repo.ProductID
	}

	return &models.GitProtoBundle{
		ProductID:        prodID,
		GitRepoID:        repo.ID,
		BundleName:       bName,
		TargetSchemaName: targetSchema,
		Category:         cat,
		SubdirPath:       subdir,
		IncludeDirsJSON:  incJSON,
		EntryFilesJSON:   entryJSON,
		FileGlobsJSON:    fileGlobsJSON,
		ExcludeGlobsJSON: excludeGlobsJSON,
		AutoCompile:      autoCompile,
		AutoActivate:     autoActivate,
		MRAutoPublish:    mrPub,
		LintOnSync:       lintOnSync,
		Description:      strings.TrimSpace(p.Description),
	}, nil
}

// ListGitRepos 分页查询已对齐的平台共享 Git 仓库并富化 Bundles、平台元数据与文件统计。
func ListGitRepos(ctx context.Context, db *gorm.DB, in ListGitReposInput) (*ListGitReposResult, error) {
	scope, err := models.LoadProductRepositories(db.WithContext(ctx), in.ProductID)
	if err != nil {
		return nil, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}
	q := applyGitRepoScope(db.Model(&models.GitRepo{}), in.ProductID).
		Where("contract_git_repos.platform_repo_id IN ?", scope.IDs(in.SubsystemID))

	var eligible models.ProductRepositories
	if in.PoolVersionID != 0 {
		eligible, err = LoadCollectionScope(ctx, db, in.ProductID)
		if err != nil {
			return nil, err
		}
	}
	if in.Provider != "" {
		q = q.Where("contract_git_repos.provider = ?", strings.ToUpper(in.Provider))
	}
	if in.LastSyncStatus != "" {
		q = q.Where("contract_git_repos.last_sync_status = ?", strings.ToUpper(in.LastSyncStatus))
	}
	if in.ProtoStatus != "" {
		if eligible != nil {
			q = q.Where("CASE WHEN sync_enabled AND platform_repo_id IN ? THEN proto_status ELSE 'EXCLUDED' END = ?", eligible.IDs(0), strings.ToUpper(in.ProtoStatus))
		} else {
			q = q.Where("contract_git_repos.proto_status = ?", strings.ToUpper(in.ProtoStatus))
		}
	}
	if in.SyncEnabled != nil {
		q = q.Where("contract_git_repos.sync_enabled = ?", *in.SyncEnabled)
	}
	if in.HasQuarantined != nil {
		if *in.HasQuarantined {
			q = q.Where(
				"EXISTS (SELECT 1 FROM contract_proto_files pf WHERE pf.git_repo_id = contract_git_repos.id AND pf.is_deleted = false AND pf.pipeline_status = ?)",
				models.ProtoPipelineQuarantined,
			)
		} else {
			q = q.Where(
				"NOT EXISTS (SELECT 1 FROM contract_proto_files pf WHERE pf.git_repo_id = contract_git_repos.id AND pf.is_deleted = false AND pf.pipeline_status = ?)",
				models.ProtoPipelineQuarantined,
			)
		}
	}
	if in.ServiceGroup != "" {
		if in.ServiceGroup == UnassignedSubsystemSlug {
			q = q.Where("EXISTS (SELECT 1 FROM repositories r WHERE r.id = contract_git_repos.platform_repo_id AND (r.service_group = '' OR r.service_group IS NULL))")
		} else {
			q = q.Where("EXISTS (SELECT 1 FROM repositories r WHERE r.id = contract_git_repos.platform_repo_id AND (r.service_group = ? OR contract_git_repos.subsystem_slug = ? OR contract_git_repos.export_target_subsystem = ?))", in.ServiceGroup, in.ServiceGroup, in.ServiceGroup)
		}
	}
	if in.Search != "" {
		like := "%" + in.Search + "%"
		q = q.Where("contract_git_repos.name ILIKE ? OR contract_git_repos.repo_url ILIKE ? OR contract_git_repos.description ILIKE ? OR contract_git_repos.export_target_subsystem ILIKE ? OR contract_git_repos.export_target_repo_dir ILIKE ?",
			like, like, like, like, like)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}

	var repos []models.GitRepo
	offset := (in.Page - 1) * in.PageSize
	if err := q.Order("contract_git_repos.id DESC").Offset(offset).Limit(in.PageSize).Find(&repos).Error; err != nil {
		return nil, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}

	bundlesByRepo := make(map[uint64][]models.GitProtoBundle, len(repos))
	platByID := make(map[uint64]models.Repository, len(repos))
	type repoFileStat struct {
		WhitelistCount    int
		NormalizedCount   int
		QuarantinedCount  int
		ExternalCopyCount int
	}
	statsByRepo := make(map[uint64]*repoFileStat, len(repos))
	if len(repos) > 0 {
		repoIDs := make([]uint64, 0, len(repos))
		platIDs := make([]uint, 0, len(repos))
		for _, r := range repos {
			repoIDs = append(repoIDs, r.ID)
			if r.PlatformRepoID > 0 {
				platIDs = append(platIDs, uint(r.PlatformRepoID))
			}
		}
		if len(platIDs) > 0 {
			var plats []models.Repository
			if err := db.Preload("Department").Preload("Owner").Where("id IN ?", platIDs).Find(&plats).Error; err == nil {
				for _, p := range plats {
					platByID[uint64(p.ID)] = p
				}
			}
		}
		var allBundles []models.GitProtoBundle
		if err := db.Where("git_repo_id IN ?", repoIDs).Order("id ASC").Find(&allBundles).Error; err != nil {
			return nil, newRepoServiceError(http.StatusInternalServerError, err.Error())
		}
		for _, b := range allBundles {
			bundlesByRepo[b.GitRepoID] = append(bundlesByRepo[b.GitRepoID], b)
		}
		var fileRows []struct {
			GitRepoID      uint64
			PipelineStatus string
			IsExternalCopy bool
		}
		if err := db.Table("contract_proto_files").
			Select("git_repo_id, pipeline_status, is_external_copy").
			Where("git_repo_id IN ? AND is_deleted = false", repoIDs).
			Scan(&fileRows).Error; err == nil {
			for _, fr := range fileRows {
				st := statsByRepo[fr.GitRepoID]
				if st == nil {
					st = &repoFileStat{}
					statsByRepo[fr.GitRepoID] = st
				}
				st.WhitelistCount++
				switch fr.PipelineStatus {
				case models.ProtoPipelineNormalized:
					st.NormalizedCount++
				case models.ProtoPipelineQuarantined:
					st.QuarantinedCount++
				}
				if fr.IsExternalCopy {
					st.ExternalCopyCount++
				}
			}
		}
	}

	items := make([]GitRepoResponseDTO, 0, len(repos))
	for _, repo := range repos {
		dto := ToGitRepoResponseDTO(repo, bundlesByRepo[repo.ID])
		if _, ok := eligible[repo.PlatformRepoID]; eligible != nil && (!ok || !repo.SyncEnabled) {
			dto.ProtoStatus = models.GitRepoProtoStatusExcluded
		}
		if p, ok := platByID[repo.PlatformRepoID]; ok {
			dto.ServiceGroup = p.ServiceGroup
			if p.DepartmentID != nil {
				dto.DepartmentID = *p.DepartmentID
			}
			if p.Department != nil {
				dto.DepartmentName = p.Department.Name
				if p.Department.DeptPath != "" {
					dto.DeptPath = p.Department.DeptPath
				} else {
					dto.DeptPath = p.Department.Name
				}
			}
			dto.OwnerID = p.OwnerID
			dto.OwnerName = p.Owner.Username
			dto.IsPlatformActive = p.IsActive
			effURL := strings.TrimSpace(p.URL)
			if effURL == "" {
				effURL = strings.TrimSpace(p.HTTPURL)
			}
			if effURL != "" {
				dto.RepoURL = effURL
			}
			if strings.TrimSpace(p.Branch) != "" {
				dto.DefaultBranch = p.Branch
			}
		}
		if st := statsByRepo[repo.ID]; st != nil {
			dto.WhitelistCount = st.WhitelistCount
			dto.NormalizedCount = st.NormalizedCount
			dto.QuarantinedCount = st.QuarantinedCount
			dto.ExternalCopyCount = st.ExternalCopyCount
		}
		items = append(items, dto)
	}

	totalPages := int((total + int64(in.PageSize) - 1) / int64(in.PageSize))
	if totalPages == 0 {
		totalPages = 1
	}
	return &ListGitReposResult{
		Items:      items,
		Total:      total,
		Page:       in.Page,
		PageSize:   in.PageSize,
		TotalPages: totalPages,
	}, nil
}

// UpdateGitRepo 更新 contract 侧仓库契约配置（禁止修改平台真值字段）。
func UpdateGitRepo(db *gorm.DB, productID, poolVersionID uint, repoID uint64, req GitRepoUpdateInput) (GitRepoResponseDTO, GitRepoResponseDTO, error) {
	repo, bundles, err := LoadRepoWithBundles(db, productID, repoID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return GitRepoResponseDTO{}, GitRepoResponseDTO{}, newRepoServiceError(http.StatusNotFound, ErrGitRepoNotFound.Error())
		}
		return GitRepoResponseDTO{}, GitRepoResponseDTO{}, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}
	beforeDTO := ToGitRepoResponseDTO(*repo, bundles)

	if (req.RepoURL != nil && strings.TrimSpace(*req.RepoURL) != "" && strings.TrimSpace(*req.RepoURL) != repo.RepoURL) ||
		(req.Name != nil && strings.TrimSpace(*req.Name) != "" && strings.TrimSpace(*req.Name) != repo.Name) ||
		(req.DefaultBranch != nil && strings.TrimSpace(*req.DefaultBranch) != "" && strings.TrimSpace(*req.DefaultBranch) != repo.DefaultBranch) ||
		(req.CredentialPlain != nil && strings.TrimSpace(*req.CredentialPlain) != "") ||
		(req.WebhookSecretPlain != nil && strings.TrimSpace(*req.WebhookSecretPlain) != "") {
		return beforeDTO, beforeDTO, newRepoServiceError(http.StatusBadRequest, "code-bench repositories 为唯一真值源，禁止在契约平台修改仓库名称、URL、分支或维护独立 Git 凭据")
	}

	if req.SyncStrategy != nil {
		st := strings.ToUpper(strings.TrimSpace(*req.SyncStrategy))
		if st != models.GitSyncStrategyLocalCacheOnly && st != models.GitSyncStrategyFetchAndRead {
			return beforeDTO, beforeDTO, newRepoServiceError(http.StatusBadRequest, "非法的 sync_strategy，允许 LOCAL_CACHE_ONLY / FETCH_AND_READ")
		}
		repo.SyncStrategy = st
	}
	if req.SyncEnabled != nil {
		repo.ResumeOnRebind = false
		repo.SyncEnabled = *req.SyncEnabled
		if !repo.SyncEnabled {
			repo.ProtoStatus = models.GitRepoProtoStatusExcluded
		} else if repo.ProtoStatus == models.GitRepoProtoStatusExcluded {
			repo.ProtoStatus = models.GitRepoProtoStatusPending
		}
	}
	if req.SyncMode != nil {
		s, sErr := normalizeGitSyncMode(*req.SyncMode)
		if sErr != nil {
			return beforeDTO, beforeDTO, newRepoServiceError(http.StatusBadRequest, sErr.Error())
		}
		repo.SyncMode = s
	}
	if req.PollIntervalSec != nil && *req.PollIntervalSec > 0 {
		repo.PollIntervalSec = *req.PollIntervalSec
	}
	if req.AutoCompile != nil {
		repo.AutoCompile = *req.AutoCompile
	}
	if req.AutoActivate != nil {
		repo.AutoActivate = *req.AutoActivate
	}
	if req.LintOnSync != nil {
		repo.LintOnSync = *req.LintOnSync
	}
	if req.Description != nil {
		repo.Description = strings.TrimSpace(*req.Description)
	}

	if err := db.Save(repo).Error; err != nil {
		return beforeDTO, beforeDTO, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}
	protodoc.InvalidateDocCacheForProduct(db, productID)

	if poolVersionID == 0 && !repo.SyncEnabled {
		NewProtoTreeManager(ResolveProductProtosDir(&config.AppConfig, productID)).RemoveRepoTree(TreeKindClean, repo.ID)
	}

	afterDTO := ToGitRepoResponseDTO(*repo, bundles)
	return beforeDTO, afterDTO, nil
}

// CreateGitRepoBundle 新增 Monorepo Bundle 单元。
func CreateGitRepoBundle(db *gorm.DB, productID uint, repoID uint64, req BundleUpsertInput) (*GitProtoBundleDTO, error) {
	var repo models.GitRepo
	if err := applyGitRepoScope(db, productID).First(&repo, repoID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newRepoServiceError(http.StatusNotFound, ErrGitRepoNotFound.Error())
		}
		return nil, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}

	bundle, bErr := buildBundleModelFromInput(&repo, req)
	if bErr != nil {
		return nil, newRepoServiceError(http.StatusBadRequest, bErr.Error())
	}
	if bundle.ProductID == 0 {
		bundle.ProductID = productID
	}

	var dupName int64
	if err := db.Model(&models.GitProtoBundle{}).
		Where("git_repo_id = ? AND bundle_name = ?", repo.ID, bundle.BundleName).
		Count(&dupName).Error; err != nil {
		return nil, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}
	if dupName > 0 {
		return nil, newRepoServiceError(http.StatusConflict, fmt.Sprintf("同一仓库下 bundle_name %q 已存在", bundle.BundleName))
	}

	var dupTarget int64
	if err := db.Model(&models.GitProtoBundle{}).
		Where("product_id = ? AND target_schema_name = ?", bundle.ProductID, bundle.TargetSchemaName).
		Count(&dupTarget).Error; err != nil {
		return nil, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}
	if dupTarget > 0 {
		return nil, newRepoServiceError(http.StatusConflict, fmt.Sprintf("target_schema_name %q 已被其他 Bundle 占用", bundle.TargetSchemaName))
	}

	if err := db.Create(bundle).Error; err != nil {
		if isRepoUniqueConstraintErr(err) {
			return nil, newRepoServiceError(http.StatusConflict, "bundle_name 或 target_schema_name 唯一键冲突")
		}
		return nil, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}

	dto := ToGitProtoBundleDTO(*bundle)
	return &dto, nil
}

// UpdateGitRepoBundle 更新指定 Monorepo Bundle 配置。
func UpdateGitRepoBundle(db *gorm.DB, productID uint, repoID, bundleID uint64, req BundleUpsertInput) (GitProtoBundleDTO, GitProtoBundleDTO, error) {
	var repo models.GitRepo
	if err := applyGitRepoScope(db, productID).First(&repo, repoID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return GitProtoBundleDTO{}, GitProtoBundleDTO{}, newRepoServiceError(http.StatusNotFound, ErrGitRepoNotFound.Error())
		}
		return GitProtoBundleDTO{}, GitProtoBundleDTO{}, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}

	var existing models.GitProtoBundle
	if err := db.Where("id = ? AND git_repo_id = ?", bundleID, repoID).First(&existing).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return GitProtoBundleDTO{}, GitProtoBundleDTO{}, newRepoServiceError(http.StatusNotFound, ErrGitBundleNotFound.Error())
		}
		return GitProtoBundleDTO{}, GitProtoBundleDTO{}, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}
	beforeDTO := ToGitProtoBundleDTO(existing)

	if strings.TrimSpace(req.TargetSchemaName) == "" {
		req.TargetSchemaName = existing.TargetSchemaName
	}
	if strings.TrimSpace(req.BundleName) == "" && strings.TrimSpace(req.Name) == "" {
		req.BundleName = existing.BundleName
	}
	if strings.TrimSpace(req.SubdirPath) == "" && strings.TrimSpace(req.ProtoRootDir) == "" {
		req.SubdirPath = existing.SubdirPath
	}

	built, bErr := buildBundleModelFromInput(&repo, req)
	if bErr != nil {
		return beforeDTO, beforeDTO, newRepoServiceError(http.StatusBadRequest, bErr.Error())
	}

	var dupName int64
	if err := db.Model(&models.GitProtoBundle{}).
		Where("git_repo_id = ? AND bundle_name = ? AND id <> ?", repo.ID, built.BundleName, existing.ID).
		Count(&dupName).Error; err != nil {
		return beforeDTO, beforeDTO, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}
	if dupName > 0 {
		return beforeDTO, beforeDTO, newRepoServiceError(http.StatusConflict, fmt.Sprintf("同一仓库下 bundle_name %q 已存在", built.BundleName))
	}
	var dupTarget int64
	if err := db.Model(&models.GitProtoBundle{}).
		Where("product_id = ? AND target_schema_name = ? AND id <> ?", productID, built.TargetSchemaName, existing.ID).
		Count(&dupTarget).Error; err != nil {
		return beforeDTO, beforeDTO, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}
	if dupTarget > 0 {
		return beforeDTO, beforeDTO, newRepoServiceError(http.StatusConflict, fmt.Sprintf("target_schema_name %q 已被其他 Bundle 占用", built.TargetSchemaName))
	}

	existing.AutoDiscovered = false
	existing.BundleName = built.BundleName
	existing.TargetSchemaName = built.TargetSchemaName
	existing.Category = built.Category
	existing.SubdirPath = built.SubdirPath
	existing.IncludeDirsJSON = built.IncludeDirsJSON
	existing.EntryFilesJSON = built.EntryFilesJSON
	existing.FileGlobsJSON = built.FileGlobsJSON
	existing.ExcludeGlobsJSON = built.ExcludeGlobsJSON
	existing.AutoCompile = built.AutoCompile
	existing.AutoActivate = built.AutoActivate
	existing.MRAutoPublish = built.MRAutoPublish
	existing.LintOnSync = built.LintOnSync
	existing.Description = built.Description

	if err := db.Save(&existing).Error; err != nil {
		if isRepoUniqueConstraintErr(err) {
			return beforeDTO, beforeDTO, newRepoServiceError(http.StatusConflict, "bundle_name 或 target_schema_name 唯一键冲突")
		}
		return beforeDTO, beforeDTO, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}
	protodoc.InvalidateDocCacheForProduct(db, productID)

	return beforeDTO, ToGitProtoBundleDTO(existing), nil
}

// DeleteGitRepoBundle 删除单个 Bundle 及其旗下只读 ProtoFile（保留历史 ProtoSchema 并置空 source_bundle_id）。
func DeleteGitRepoBundle(db *gorm.DB, productID, poolVersionID uint, repoID, bundleID uint64) (GitProtoBundleDTO, error) {
	var repoCheck models.GitRepo
	if findErr := applyGitRepoScope(db, productID).Select("id").First(&repoCheck, repoID).Error; findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			return GitProtoBundleDTO{}, newRepoServiceError(http.StatusNotFound, ErrGitRepoNotFound.Error())
		}
		return GitProtoBundleDTO{}, newRepoServiceError(http.StatusInternalServerError, findErr.Error())
	}

	var existing models.GitProtoBundle
	if err := db.Where("id = ? AND git_repo_id = ?", bundleID, repoID).First(&existing).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return GitProtoBundleDTO{}, newRepoServiceError(http.StatusNotFound, ErrGitBundleNotFound.Error())
		}
		return GitProtoBundleDTO{}, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}

	if poolVersionID != 0 {
		var count int64
		if err := db.Model(&models.ProtoFile{}).Where("bundle_id=?", existing.ID).Count(&count).Error; err != nil {
			return GitProtoBundleDTO{}, err
		}
		if count > 0 || existing.LastSchemaID != nil {
			return GitProtoBundleDTO{}, &RepoServiceError{
				Status:  http.StatusConflict,
				Code:    "BUNDLE_IN_USE",
				Message: "该 Bundle 仍有生效契约，请先排除相应输入并完成发布",
			}
		}
	}

	beforeDTO := ToGitProtoBundleDTO(existing)
	if txErr := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.ProtoSchema{}).
			Where("source_bundle_id = ?", existing.ID).
			Update("source_bundle_id", nil).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.ProtoFile{}).
			Where("bundle_id = ?", existing.ID).
			Update("latest_version_id", nil).Error; err != nil {
			return err
		}
		if err := tx.Where("proto_file_id IN (SELECT id FROM contract_proto_files WHERE bundle_id = ?)", existing.ID).
			Delete(&models.ProtoFileVersion{}).Error; err != nil {
			return err
		}
		if err := tx.Where("bundle_id = ?", existing.ID).Delete(&models.ProtoFile{}).Error; err != nil {
			return err
		}
		return tx.Delete(&models.GitProtoBundle{}, existing.ID).Error
	}); txErr != nil {
		return beforeDTO, newRepoServiceError(http.StatusInternalServerError, txErr.Error())
	}
	protodoc.InvalidateDocCacheForProduct(db, productID)
	return beforeDTO, nil
}

// GetGitRepoConsistency 只读对账远端分支源码与数据库 contract_proto_files 快照差异。
func GetGitRepoConsistency(ctx context.Context, db *gorm.DB, productID uint, repoID uint64, bundleID *uint64, branch string) (*GitRepoConsistencyResult, error) {
	var repoCheck models.GitRepo
	if findErr := applyGitRepoScope(db, productID).Select("id").First(&repoCheck, repoID).Error; findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			return nil, newRepoServiceError(http.StatusNotFound, ErrGitRepoNotFound.Error())
		}
		return nil, newRepoServiceError(http.StatusInternalServerError, findErr.Error())
	}

	syncSvc := NewSyncService(db, nil, nil)
	report, err := syncSvc.ComputeConsistency(ctx, repoID, bundleID, branch)
	if err != nil {
		switch {
		case errors.Is(err, ErrGitRepoNotFound), errors.Is(err, ErrGitBundleNotFound):
			return nil, newRepoServiceError(http.StatusNotFound, err.Error())
		case errors.Is(err, decoder.ErrPathTraversalDenied), strings.Contains(err.Error(), "SSRF"):
			return nil, newRepoServiceError(http.StatusBadRequest, err.Error())
		default:
			return nil, newRepoServiceError(http.StatusServiceUnavailable, "远端一致性只读对账失败: "+err.Error())
		}
	}

	remoteOnlyFiles := make([]string, 0)
	dbOnlyFiles := make([]string, 0)
	modifiedFiles := make([]string, 0)
	for _, item := range report.Items {
		label := item.FilePath
		if bundleID == nil && item.BundleName != "" {
			label = item.BundleName + ":" + item.FilePath
		}
		switch item.Status {
		case ConsistencyRemoteOnly:
			remoteOnlyFiles = append(remoteOnlyFiles, label)
		case ConsistencyDBOnly:
			dbOnlyFiles = append(dbOnlyFiles, label)
		case ConsistencyModified:
			modifiedFiles = append(modifiedFiles, label)
		}
	}

	return &GitRepoConsistencyResult{
		RepoID:          report.RepoID,
		RepoName:        report.RepoName,
		BundleID:        bundleID,
		Branch:          report.Branch,
		CommitSHA:       report.CommitSHA,
		HeadCommitSHA:   report.CommitSHA,
		InSync:          len(remoteOnlyFiles) == 0 && len(dbOnlyFiles) == 0 && len(modifiedFiles) == 0,
		RemoteOnlyFiles: remoteOnlyFiles,
		DBOnlyFiles:     dbOnlyFiles,
		ModifiedFiles:   modifiedFiles,
		Summary:         report.Summary,
		Items:           report.Items,
		CheckedAt:       time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// ListGitRepoBranches 经 SafeDialer 拉取远端 Git 仓库分支列表。
func ListGitRepoBranches(ctx context.Context, db *gorm.DB, productID uint, repoID uint64) (string, []string, error) {
	var repo models.GitRepo
	if err := applyGitRepoScope(db, productID).First(&repo, repoID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", nil, newRepoServiceError(http.StatusNotFound, ErrGitRepoNotFound.Error())
		}
		return "", nil, newRepoServiceError(http.StatusInternalServerError, err.Error())
	}

	syncSvc := NewSyncService(db, nil, nil)
	branches, err := syncSvc.ListBranches(ctx, repoID)
	if err != nil {
		if errors.Is(err, ErrGitRepoNotFound) {
			return "", nil, newRepoServiceError(http.StatusNotFound, err.Error())
		}
		if strings.Contains(err.Error(), "SSRF") {
			return "", nil, newRepoServiceError(http.StatusBadRequest, err.Error())
		}
		return "", nil, newRepoServiceError(http.StatusServiceUnavailable, "拉取远端分支列表失败: "+err.Error())
	}
	return repo.DefaultBranch, branches, nil
}
