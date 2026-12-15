package gitclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	depttree "code-common/backend/depttree"
	"code-common/backend/gitsync"
	"code-contract/config"
	"code-contract/models"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

var (
	// ErrSharedWriteDisabled 表示服务端关闭了 storage.shared_write_enabled，禁止触发 FETCH_MISSING 网络拉取。
	ErrSharedWriteDisabled = errors.New("服务端未开启 storage.shared_write_enabled，禁止执行缺失缓存网络拉取，请使用「仅同步已有缓存」")
)

// SyncJobErrorItem 记录批处理同步任务中单仓失败原因。
type SyncJobErrorItem struct {
	GitRepoID uint64 `json:"git_repo_id"`
	RepoName  string `json:"repo_name"`
	Error     string `json:"error"`
}

// ResolveProductProtosDir 返回指定产品隔离根目录；productID == 0 时兼容返回全局 ProtosDir。
func ResolveProductProtosDir(cfg *config.Config, productID uint) string {
	if cfg == nil {
		cfg = &config.AppConfig
	}
	if productID > 0 {
		return cfg.Storage.GetProductProtosDir(productID)
	}
	return cfg.Storage.GetProtosDir()
}

func applyGitRepoProductFilter(q *gorm.DB, alias string, productID uint) *gorm.DB {
	col := "product_id"
	if alias != "" {
		col = alias + ".product_id"
	}
	if productID == 0 {
		return q.Where("(" + col + " IS NULL OR " + col + " = 0)")
	}
	return q.Where(col+" = ?", productID)
}

func applyGitRepoProductFilterWithBase(q *gorm.DB, alias string, productID uint) *gorm.DB {
	col := "product_id"
	platCol := "platform_repo_id"
	if alias != "" {
		col = alias + ".product_id"
		platCol = alias + ".platform_repo_id"
	}
	if productID == 0 {
		return q.Where("("+col+" IS NULL OR "+col+" = 0 OR "+platCol+" = ?)", SystemSharedBasePlatformRepoID)
	}
	return q.Where("("+col+" = ? OR "+platCol+" = ?)", productID, SystemSharedBasePlatformRepoID)
}

// SyncJobProgressEvent 为 SSE 推送的 proto_sync_job.progress 事件载荷。
type SyncJobProgressEvent struct {
	ProductID             uint               `json:"product_id"`
	JobID                 uint64             `json:"job_id"`
	Scope                 string             `json:"scope"`
	CachePolicy           string             `json:"cache_policy"`
	Status                string             `json:"status"`
	TotalRepos            int                `json:"total_repos"`
	ProcessedRepos        int                `json:"processed_repos"`
	HasProtoCount         int                `json:"has_proto_count"`
	NoProtoCount          int                `json:"no_proto_count"`
	NoCacheCount          int                `json:"no_cache_count"`
	FailedCount           int                `json:"failed_count"`
	SkippedUnchangedCount int                `json:"skipped_unchanged_count"`
	ErrorSummary          []SyncJobErrorItem `json:"error_summary,omitempty"`
	StartedAt             time.Time          `json:"started_at"`
	FinishedAt            *time.Time         `json:"finished_at,omitempty"`
}

// SyncJobBroadcaster 推送批处理同步进度到 SSEBroker。
type SyncJobBroadcaster func(evt SyncJobProgressEvent)

// SyncAllRequest 描述全量/局部双按钮异步同步请求。
type SyncAllRequest struct {
	ProductID      uint     `json:"product_id"`
	Scope          string   `json:"scope"`        // ALL | DEPARTMENT | SERVICE_GROUP | FAILED_ONLY | SELECTED
	CachePolicy    string   `json:"cache_policy"` // CACHE_ONLY | FETCH_MISSING
	DepartmentID   uint64   `json:"department_id"`
	ServiceGroup   string   `json:"service_group"`
	RepoIDs        []uint64 `json:"repo_ids"`
	ForceRecompile bool     `json:"force_recompile"`
	SkipCompile    *bool    `json:"skip_compile"` // ADR-29: 默认 true，仅执行 Stage A+B 采集清洗
	OperatorID     uint     `json:"-"`
	TriggeredBy    string   `json:"-"`
	WaitSync       bool     `json:"sync"` // 仅测试或显式等待完成时设为 true
	AlreadyLocked  bool     `json:"-"`    // 由 RunFullProtoPipeline 透传，避免重复加锁
}

// SyncSummaryDTO 汇总平台活跃仓、6 态数量与最近同步任务。
type SyncSummaryDTO struct {
	ProductID           uint                 `json:"product_id"`
	PlatformActiveTotal int64                `json:"platform_active_total"`
	AlignedTotal        int64                `json:"aligned_total"`
	PendingCount        int64                `json:"pending_count"`
	HasProtoCount       int64                `json:"has_proto_count"`
	NoProtoCount        int64                `json:"no_proto_count"`
	NoLocalCacheCount   int64                `json:"no_local_cache_count"`
	ExcludedCount       int64                `json:"excluded_count"`
	SyncFailedCount     int64                `json:"sync_failed_count"`
	SharedWriteEnabled  bool                 `json:"shared_write_enabled"`
	ServiceGroups       []string             `json:"service_groups"`
	LatestJob           *models.ProtoSyncJob `json:"latest_job,omitempty"`
}

type archElemLite struct {
	ID       uint
	Type     string
	ParentID *uint
}

func loadArchElementOwnershipMap(ctx context.Context, db *gorm.DB) (map[uint]archElemLite, error) {
	var rows []archElemLite
	if err := db.WithContext(ctx).
		Table("architecture_elements").
		Select("id, type, parent_id").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	elemByID := make(map[uint]archElemLite, len(rows))
	for _, r := range rows {
		elemByID[r.ID] = r
	}
	return elemByID, nil
}

// resolvePlatformRepoOwnership 根据平台仓的 subsystem_id 在内存中校验其为 subsystem 节点并沿父链解析所属 product_id，
// 保证 product_id 与 subsystem_element_id 原子一致，不出现半游离状态。
func resolvePlatformRepoOwnership(elemByID map[uint]archElemLite, subsystemID *uint) (productID *uint, subElemID *uint) {
	if subsystemID == nil || *subsystemID == 0 {
		return nil, nil
	}
	sub, ok := elemByID[*subsystemID]
	if !ok || sub.Type != models.ArchElemTypeSubsystem {
		return nil, nil
	}
	visited := make(map[uint]struct{}, 16)
	visited[sub.ID] = struct{}{}
	curParent := sub.ParentID
	for depth := 0; depth < 32 && curParent != nil && *curParent > 0; depth++ {
		if _, seen := visited[*curParent]; seen {
			return nil, nil
		}
		visited[*curParent] = struct{}{}
		cur, exists := elemByID[*curParent]
		if !exists {
			return nil, nil
		}
		if cur.Type == models.ArchElemTypeProduct {
			pid := cur.ID
			sid := sub.ID
			return &pid, &sid
		}
		curParent = cur.ParentID
	}
	return nil, nil
}

func equalUintPtr(a, b *uint) bool {
	if a == nil || *a == 0 {
		return b == nil || *b == 0
	}
	if b == nil || *b == 0 {
		return false
	}
	return *a == *b
}

// AlignPlatformRepositories 以 code-bench 公共 repositories 表为唯一真值源，零勾选自动对齐 contract_git_repos。
func AlignPlatformRepositories(ctx context.Context, db *gorm.DB) (created int, updated int, deactivated int, err error) {
	if db == nil {
		return 0, 0, 0, errors.New("db 不能为空")
	}

	var plats []models.Repository
	if err := db.WithContext(ctx).Order("id ASC").Find(&plats).Error; err != nil {
		return 0, 0, 0, err
	}

	elemByID, err := loadArchElementOwnershipMap(ctx, db)
	if err != nil {
		return 0, 0, 0, err
	}

	var existingRepos []models.GitRepo
	if err := db.WithContext(ctx).Order("id ASC").Find(&existingRepos).Error; err != nil {
		return 0, 0, 0, err
	}

	byPlatID := make(map[uint64]models.GitRepo, len(existingRepos))
	usedNames := make(map[string]struct{}, len(existingRepos))
	for _, gr := range existingRepos {
		byPlatID[gr.PlatformRepoID] = gr
		usedNames[gr.Name] = struct{}{}
	}

	platByID := make(map[uint64]models.Repository, len(plats))
	for _, p := range plats {
		pid := uint64(p.ID)
		platByID[pid] = p

		effectiveURL := strings.TrimSpace(p.URL)
		if effectiveURL == "" {
			effectiveURL = strings.TrimSpace(p.HTTPURL)
		}
		branch := gitsync.ResolveBranchDefault(p.Branch)
		subSlug := NormalizeSlug(p.ServiceGroup, nil, "sub:"+p.ServiceGroup, true)

		resolvedProductID, resolvedSubsystemID := resolvePlatformRepoOwnership(elemByID, p.SubsystemID)

		existing, exists := byPlatID[pid]
		if !exists {
			if !p.IsActive {
				continue
			}
			repoName := strings.TrimSpace(p.Name)
			if repoName == "" {
				repoName = fmt.Sprintf("repo-%d", pid)
			}
			if _, taken := usedNames[repoName]; taken {
				repoName = fmt.Sprintf("%s-%d", repoName, pid)
			}
			if _, taken := usedNames[repoName]; taken {
				repoName = fmt.Sprintf("plat-repo-%d", pid)
			}
			usedNames[repoName] = struct{}{}

			newRepo := models.GitRepo{
				ProductID:          resolvedProductID,
				SubsystemElementID: resolvedSubsystemID,
				PlatformRepoID:     pid,
				SourceMode:         models.GitSourceModePlatformShared,
				SyncStrategy:       models.GitSyncStrategyLocalCacheOnly,
				ProtoStatus:        models.GitRepoProtoStatusPending,
				SyncEnabled:        true,
				SubsystemSlug:      subSlug,
				Name:               repoName,
				Provider:           models.GitProviderGitLab,
				RepoURL:            effectiveURL,
				DefaultBranch:      branch,
				AuthType:           models.GitAuthNone,
				SyncMode:           models.GitSyncPoll,
				PollIntervalSec:    1800,
				AutoCompile:        true,
				AutoActivate:       false,
				LintOnSync:         true,
				LastSyncStatus:     models.GitSyncStatusIdle,
			}
			if cErr := db.WithContext(ctx).Create(&newRepo).Error; cErr != nil {
				return created, updated, deactivated, cErr
			}
			created++
			continue
		}

		if !p.IsActive {
			if existing.SyncEnabled || existing.ProtoStatus != models.GitRepoProtoStatusExcluded {
				if uErr := db.WithContext(ctx).Model(&existing).Updates(map[string]any{
					"sync_enabled": false,
					"proto_status": models.GitRepoProtoStatusExcluded,
				}).Error; uErr != nil {
					return created, updated, deactivated, uErr
				}
				deactivated++
			}
			continue
		}

		updates := make(map[string]any)
		if existing.SourceMode != models.GitSourceModePlatformShared {
			updates["source_mode"] = models.GitSourceModePlatformShared
		}
		if effectiveURL != "" && existing.RepoURL != effectiveURL {
			updates["repo_url"] = effectiveURL
		}
		if branch != "" && existing.DefaultBranch != branch {
			updates["default_branch"] = branch
		}
		if subSlug != "" && existing.SubsystemSlug != subSlug {
			updates["subsystem_slug"] = subSlug
		}
		if !equalUintPtr(existing.ProductID, resolvedProductID) {
			updates["product_id"] = resolvedProductID
		}
		if !equalUintPtr(existing.SubsystemElementID, resolvedSubsystemID) {
			updates["subsystem_element_id"] = resolvedSubsystemID
		}
		if len(updates) > 0 {
			if uErr := db.WithContext(ctx).Model(&existing).Updates(updates).Error; uErr != nil {
				return created, updated, deactivated, uErr
			}
			updated++
		}
	}

	// 若平台表中记录已被物理移除，则自动停用对应契约仓（豁免 R4 系统共享基座虚拟仓）
	for _, gr := range existingRepos {
		if gr.PlatformRepoID == SystemSharedBasePlatformRepoID {
			continue
		}
		if _, ok := platByID[gr.PlatformRepoID]; !ok {
			if gr.SyncEnabled || gr.ProtoStatus != models.GitRepoProtoStatusExcluded {
				_ = db.WithContext(ctx).Model(&gr).Updates(map[string]any{
					"sync_enabled": false,
					"proto_status": models.GitRepoProtoStatusExcluded,
				}).Error
				deactivated++
			}
		}
	}

	return created, updated, deactivated, nil
}

// SyncExistingRepoOwnershipFromPlatform 轻量同步已对齐契约仓的 product_id 与 subsystem_element_id 归属，
// 绝不新建或停用任何仓，用于生成整改计划前消除与平台绑定之间的时序割裂。
func SyncExistingRepoOwnershipFromPlatform(ctx context.Context, db *gorm.DB) (int, error) {
	if db == nil {
		return 0, errors.New("db 不能为空")
	}
	if !db.Migrator().HasTable("repositories") || !db.Migrator().HasTable("architecture_elements") {
		return 0, nil
	}

	type platSubRow struct {
		ID          uint64
		SubsystemID *uint
	}
	var platRows []platSubRow
	if err := db.WithContext(ctx).
		Table("repositories").
		Select("id, subsystem_id").
		Where("is_active = true").
		Find(&platRows).Error; err != nil {
		return 0, err
	}
	if len(platRows) == 0 {
		return 0, nil
	}
	platSubByID := make(map[uint64]*uint, len(platRows))
	for _, pr := range platRows {
		platSubByID[pr.ID] = pr.SubsystemID
	}

	elemByID, err := loadArchElementOwnershipMap(ctx, db)
	if err != nil {
		return 0, err
	}

	var repos []models.GitRepo
	if err := db.WithContext(ctx).
		Select("id, platform_repo_id, product_id, subsystem_element_id").
		Where("sync_enabled = true").
		Find(&repos).Error; err != nil {
		return 0, err
	}

	updated := 0
	for _, gr := range repos {
		subID, ok := platSubByID[gr.PlatformRepoID]
		if !ok {
			continue
		}
		resolvedProductID, resolvedSubsystemID := resolvePlatformRepoOwnership(elemByID, subID)
		updates := make(map[string]any)
		if !equalUintPtr(gr.ProductID, resolvedProductID) {
			updates["product_id"] = resolvedProductID
		}
		if !equalUintPtr(gr.SubsystemElementID, resolvedSubsystemID) {
			updates["subsystem_element_id"] = resolvedSubsystemID
		}
		if len(updates) == 0 {
			continue
		}
		if uErr := db.WithContext(ctx).Model(&models.GitRepo{}).Where("id = ?", gr.ID).Updates(updates).Error; uErr != nil {
			log.Printf("[SyncExistingRepoOwnershipFromPlatform] 更新 GitRepo #%d 归属失败: %v", gr.ID, uErr)
			continue
		}
		updated++
	}
	return updated, nil
}

// RunSyncAllJob 对齐平台仓库并启动持久化批处理同步作业（CACHE_ONLY / FETCH_MISSING）。
func RunSyncAllJob(
	ctx context.Context,
	db *gorm.DB,
	sched *SyncScheduler,
	cfg *config.Config,
	req SyncAllRequest,
) (*models.ProtoSyncJob, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if cfg == nil {
		cfg = &config.AppConfig
	}
	if sched == nil {
		sched = NewSyncScheduler(db, nil, nil, cfg)
	}

	scope := strings.ToUpper(strings.TrimSpace(req.Scope))
	switch scope {
	case models.SyncJobScopeDepartment, models.SyncJobScopeServiceGroup, models.SyncJobScopeFailedOnly, models.SyncJobScopeSelected:
	default:
		scope = models.SyncJobScopeAll
	}

	policy := strings.ToUpper(strings.TrimSpace(req.CachePolicy))
	if policy != models.SyncCachePolicyFetchMissing {
		policy = models.SyncCachePolicyCacheOnly
	}
	if policy == models.SyncCachePolicyFetchMissing && !cfg.Storage.SharedWriteEnabled {
		return nil, ErrSharedWriteDisabled
	}

	var pipelineLock *PipelineLock
	if !req.AlreadyLocked {
		lk, lErr := TryAcquirePipelineLock(ctx, db, PipelineLockHolder{
			ProductID: req.ProductID,
			JobType:   "SYNC_ALL",
			Holder:    strings.TrimSpace(req.TriggeredBy),
		})
		if lErr != nil {
			return nil, lErr
		}
		pipelineLock = lk
	}
	releaseLockOnErr := func() {
		if pipelineLock != nil {
			pipelineLock.Release()
			pipelineLock = nil
		}
	}

	if _, _, _, alignErr := AlignPlatformRepositories(ctx, db); alignErr != nil {
		releaseLockOnErr()
		return nil, fmt.Errorf("对齐平台代码仓失败: %w", alignErr)
	}

	q := applyGitRepoProductFilter(
		db.WithContext(ctx).Model(&models.GitRepo{}).
			Joins("JOIN repositories r ON r.id = contract_git_repos.platform_repo_id").
			Where("r.is_active = true AND contract_git_repos.sync_enabled = true"),
		"contract_git_repos",
		req.ProductID,
	)

	switch scope {
	case models.SyncJobScopeDepartment:
		if req.DepartmentID > 0 {
			if subtreeIDs, err := depttree.ResolveSubtreeIDs(db, uint(req.DepartmentID)); err == nil && len(subtreeIDs) > 0 {
				q = q.Where("r.department_id IN ?", subtreeIDs)
			} else {
				q = q.Where("r.department_id = ?", req.DepartmentID)
			}
		}
	case models.SyncJobScopeServiceGroup:
		if sg := strings.TrimSpace(req.ServiceGroup); sg != "" {
			q = q.Where("r.service_group = ?", sg)
		}
	case models.SyncJobScopeFailedOnly:
		q = q.Where("(contract_git_repos.proto_status = ? OR contract_git_repos.last_sync_status = ?)",
			models.GitRepoProtoStatusSyncFailed, models.GitSyncStatusFailed)
	case models.SyncJobScopeSelected:
		if len(req.RepoIDs) > 0 {
			q = q.Where("contract_git_repos.id IN ?", req.RepoIDs)
		} else {
			q = q.Where("1 = 0")
		}
	}

	var targets []models.GitRepo
	if err := q.Order("contract_git_repos.id ASC").Find(&targets).Error; err != nil {
		releaseLockOnErr()
		return nil, err
	}

	var govDoc GovernanceConfigDoc
	if snap, gErr := LoadActiveGovernanceConfig(ctx, db); gErr == nil && snap != nil {
		govDoc = snap.Doc
	} else {
		govDoc = DefaultGovernanceConfig()
	}

	var filteredTargets []models.GitRepo
	if len(govDoc.Global.ExcludeSubsystems) > 0 || len(govDoc.Global.ExcludeRepoPatterns) > 0 {
		var plats []models.Repository
		_ = db.WithContext(ctx).Select("id, service_group").Find(&plats).Error
		platSub := make(map[uint64]string, len(plats))
		for _, p := range plats {
			platSub[uint64(p.ID)] = p.ServiceGroup
		}
		treeMgr := NewProtoTreeManager(ResolveProductProtosDir(cfg, req.ProductID))
		for _, r := range targets {
			if r.PlatformRepoID == SystemSharedBasePlatformRepoID {
				filteredTargets = append(filteredTargets, r)
				continue
			}
			sub := platSub[r.PlatformRepoID]
			if sub == "" {
				sub = r.SubsystemSlug
			}
			if ShouldExcludeRepoByR0(sub, r.Name, govDoc.Global) {
				_ = db.WithContext(ctx).Model(&r).Updates(map[string]any{
					"sync_enabled": false,
					"proto_status": models.GitRepoProtoStatusExcluded,
				}).Error
				treeMgr.RemoveRepoTree(TreeKindClean, r.ID)
				continue
			}
			filteredTargets = append(filteredTargets, r)
		}
		targets = filteredTargets
	}

	filterBytes, _ := json.Marshal(map[string]any{
		"department_id":   req.DepartmentID,
		"service_group":   strings.TrimSpace(req.ServiceGroup),
		"repo_ids":        req.RepoIDs,
		"force_recompile": req.ForceRecompile,
	})
	now := time.Now().UTC()
	job := models.ProtoSyncJob{
		ProductID:        req.ProductID,
		Scope:            scope,
		CachePolicy:      policy,
		FilterJSON:       datatypes.JSON(filterBytes),
		Status:           models.SyncJobStatusRunning,
		TotalRepos:       len(targets),
		ErrorSummaryJSON: datatypes.JSON([]byte("[]")),
		TriggeredBy:      strings.TrimSpace(req.TriggeredBy),
		StartedAt:        now,
	}
	if len(targets) == 0 {
		job.Status = models.SyncJobStatusCompleted
		job.FinishedAt = &now
	}
	if err := db.WithContext(ctx).Create(&job).Error; err != nil {
		releaseLockOnErr()
		return nil, err
	}
	if !req.AlreadyLocked {
		SetActivePipelineLockJobID(job.ID, req.ProductID)
	}

	emitProgress := func(j models.ProtoSyncJob, errItems []SyncJobErrorItem) {
		if sched.jobBroadcaster == nil {
			return
		}
		sched.jobBroadcaster(SyncJobProgressEvent{
			ProductID:             j.ProductID,
			JobID:                 j.ID,
			Scope:                 j.Scope,
			CachePolicy:           j.CachePolicy,
			Status:                j.Status,
			TotalRepos:            j.TotalRepos,
			ProcessedRepos:        j.ProcessedRepos,
			HasProtoCount:         j.HasProtoCount,
			NoProtoCount:          j.NoProtoCount,
			NoCacheCount:          j.NoCacheCount,
			FailedCount:           j.FailedCount,
			SkippedUnchangedCount: j.SkippedUnchangedCount,
			ErrorSummary:          errItems,
			StartedAt:             j.StartedAt,
			FinishedAt:            j.FinishedAt,
		})
	}

	if len(targets) == 0 {
		emitProgress(job, nil)
		releaseLockOnErr()
		return &job, nil
	}

	skipCompile := true
	if req.SkipCompile != nil {
		skipCompile = *req.SkipCompile
	}

	runJob := func(runCtx context.Context) {
		if pipelineLock != nil {
			defer pipelineLock.Release()
		}
		conc := cfg.ProtoCollect.SyncConcurrency
		if conc <= 0 {
			conc = 4
		}
		if conc > len(targets) {
			conc = len(targets)
		}

		ch := make(chan models.GitRepo, len(targets))
		for _, t := range targets {
			ch <- t
		}
		close(ch)

		var (
			mu       sync.Mutex
			wg       sync.WaitGroup
			errItems []SyncJobErrorItem
		)
		flushJob := func(final bool) {
			errBytes, _ := json.Marshal(errItems)
			updates := map[string]any{
				"processed_repos":         job.ProcessedRepos,
				"has_proto_count":         job.HasProtoCount,
				"no_proto_count":          job.NoProtoCount,
				"no_cache_count":          job.NoCacheCount,
				"failed_count":            job.FailedCount,
				"skipped_unchanged_count": job.SkippedUnchangedCount,
				"error_summary_json":      datatypes.JSON(errBytes),
			}
			if final {
				fin := time.Now().UTC()
				job.FinishedAt = &fin
				switch {
				case job.FailedCount == 0:
					job.Status = models.SyncJobStatusCompleted
				case job.FailedCount < job.TotalRepos:
					job.Status = models.SyncJobStatusPartialFailed
				default:
					job.Status = models.SyncJobStatusFailed
				}
				updates["status"] = job.Status
				updates["finished_at"] = fin
			}
			if err := db.WithContext(runCtx).Model(&models.ProtoSyncJob{}).Where("id = ?", job.ID).Updates(updates).Error; err != nil {
				log.Printf("[SyncAllJob#%d] 更新进度失败: %v", job.ID, err)
			}
			snapshot := job
			errCopy := append([]SyncJobErrorItem(nil), errItems...)
			emitProgress(snapshot, errCopy)
		}

		worker := func() {
			defer wg.Done()
			for repo := range ch {
				if runCtx.Err() != nil {
					return
				}
				res, sErr := sched.TriggerRepoSync(runCtx, repo.ID, PipelineOptions{
					ProductID:             req.ProductID,
					ProtosDir:             ResolveProductProtosDir(cfg, req.ProductID),
					OperatorID:            req.OperatorID,
					CachePolicy:           policy,
					SkipIfCommitUnchanged: !req.ForceRecompile,
					ForceRecompile:        req.ForceRecompile,
					SkipCompile:           skipCompile,
					AlreadyLocked:         true,
					CodesDir:              cfg.Storage.GetCodesDir(),
					SharedWriteEnabled:    cfg.Storage.SharedWriteEnabled,
					TriggerBlastRadius:    !skipCompile,
				})

				mu.Lock()
				job.ProcessedRepos++
				if sErr != nil {
					job.FailedCount++
					errItems = append(errItems, SyncJobErrorItem{
						GitRepoID: repo.ID,
						RepoName:  repo.Name,
						Error:     sErr.Error(),
					})
				} else if res != nil {
					if res.SkippedUnchanged {
						job.SkippedUnchangedCount++
					}
					switch res.ProtoStatus {
					case models.GitRepoProtoStatusNoLocalCache:
						job.NoCacheCount++
					case models.GitRepoProtoStatusNoProto:
						job.NoProtoCount++
					case models.GitRepoProtoStatusHasProto:
						job.HasProtoCount++
					default:
						if repo.ProtoStatus == models.GitRepoProtoStatusNoProto {
							job.NoProtoCount++
						} else if repo.ProtoStatus == models.GitRepoProtoStatusHasProto {
							job.HasProtoCount++
						}
					}
				}
				shouldFlush := job.ProcessedRepos == job.TotalRepos || job.ProcessedRepos%5 == 0
				if shouldFlush && job.ProcessedRepos < job.TotalRepos {
					flushJob(false)
				}
				mu.Unlock()
			}
		}

		wg.Add(conc)
		for i := 0; i < conc; i++ {
			go worker()
		}
		wg.Wait()

		mu.Lock()
		flushJob(true)
		mu.Unlock()
	}

	if req.WaitSync {
		runJob(ctx)
		_ = db.WithContext(ctx).First(&job, job.ID).Error
		return &job, nil
	}

	go runJob(context.Background())
	return &job, nil
}

// GetSyncSummary 汇总平台仓 6 态分布与最近一次同步任务状态（默认 product_id=0）。
func GetSyncSummary(ctx context.Context, db *gorm.DB, sharedWriteEnabled bool) (*SyncSummaryDTO, error) {
	return GetSyncSummaryForProduct(ctx, db, sharedWriteEnabled, 0)
}

// GetSyncSummaryForProduct 按 product_id 隔离汇总平台仓 6 态分布与最近一次同步任务状态。
func GetSyncSummaryForProduct(ctx context.Context, db *gorm.DB, sharedWriteEnabled bool, productID uint) (*SyncSummaryDTO, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}

	summary := &SyncSummaryDTO{
		ProductID:          productID,
		SharedWriteEnabled: sharedWriteEnabled,
		ServiceGroups:      []string{},
	}

	active := func() *gorm.DB {
		return applyGitRepoProductFilter(db.WithContext(ctx).Model(&models.GitRepo{}), "contract_git_repos", productID).
			Joins("JOIN repositories r ON r.id = contract_git_repos.platform_repo_id").
			Where("r.is_active AND r.id <> ?", SystemSharedBasePlatformRepoID)
	}
	if err := active().Count(&summary.AlignedTotal).Error; err != nil {
		return nil, err
	}
	summary.PlatformActiveTotal = summary.AlignedTotal

	type statusCount struct {
		ProtoStatus string
		Cnt         int64
	}
	var counts []statusCount
	if err := active().
		Select("proto_status, COUNT(*) AS cnt").
		Group("proto_status").
		Scan(&counts).Error; err != nil {
		return nil, err
	}
	for _, sc := range counts {
		switch sc.ProtoStatus {
		case models.GitRepoProtoStatusPending:
			summary.PendingCount += sc.Cnt
		case models.GitRepoProtoStatusHasProto:
			summary.HasProtoCount += sc.Cnt
		case models.GitRepoProtoStatusNoProto:
			summary.NoProtoCount += sc.Cnt
		case models.GitRepoProtoStatusNoLocalCache:
			summary.NoLocalCacheCount += sc.Cnt
		case models.GitRepoProtoStatusExcluded:
			summary.ExcludedCount += sc.Cnt
		case models.GitRepoProtoStatusSyncFailed:
			summary.SyncFailedCount += sc.Cnt
		}
	}

	if err := active().Where("r.service_group <> ''").Distinct("r.service_group").
		Pluck("r.service_group", &summary.ServiceGroups).Error; err != nil {
		return nil, err
	}
	sort.Strings(summary.ServiceGroups)

	var latest models.ProtoSyncJob
	if err := db.WithContext(ctx).Where("product_id = ?", productID).Order("id DESC").Limit(1).Find(&latest).Error; err != nil {
		return nil, err
	}
	if latest.ID > 0 {
		summary.LatestJob = &latest
	}
	return summary, nil
}
