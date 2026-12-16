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
	"gorm.io/gorm/clause"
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
	VersionID        uint     `json:"version_id"`
	InputFingerprint string   `json:"input_fingerprint"`
	ProductID        uint     `json:"product_id"`
	Scope            string   `json:"scope"`        // ALL | DEPARTMENT | SERVICE_GROUP | FAILED_ONLY | SELECTED
	CachePolicy      string   `json:"cache_policy"` // CACHE_ONLY | FETCH_MISSING
	DepartmentID     uint64   `json:"department_id"`
	ServiceGroup     string   `json:"service_group"`
	RepoIDs          []uint64 `json:"repo_ids"`
	ForceRecompile   bool     `json:"force_recompile"`
	SkipCompile      *bool    `json:"skip_compile"` // ADR-29: 默认 true，仅执行 Stage A+B 采集清洗
	OperatorID       uint     `json:"-"`
	TriggeredBy      string   `json:"-"`
	WaitSync         bool     `json:"sync"` // 仅测试或显式等待完成时设为 true
	AlreadyLocked    bool     `json:"-"`    // 由 RunFullProtoPipeline 透传，避免重复加锁
}

type SubsystemOption struct {
	ID         uint   `json:"id"`
	Identifier string `json:"identifier"`
}

// SyncSummaryDTO 汇总平台活跃仓、6 态数量与最近同步任务。
type SyncSummaryDTO struct {
	VersionID              uint                 `json:"version_id"`
	PrivateRefFetchEnabled bool                 `json:"private_ref_fetch_enabled"`
	ProductID              uint                 `json:"product_id"`
	PlatformActiveTotal    int64                `json:"platform_active_total"`
	AlignedTotal           int64                `json:"aligned_total"`
	PendingCount           int64                `json:"pending_count"`
	HasProtoCount          int64                `json:"has_proto_count"`
	NoProtoCount           int64                `json:"no_proto_count"`
	NoLocalCacheCount      int64                `json:"no_local_cache_count"`
	ExcludedCount          int64                `json:"excluded_count"`
	SyncFailedCount        int64                `json:"sync_failed_count"`
	SharedWriteEnabled     bool                 `json:"shared_write_enabled"`
	Subsystems             []SubsystemOption    `json:"subsystems"`
	ServiceGroups          []string             `json:"service_groups"`
	LatestJob              *models.ProtoSyncJob `json:"latest_job,omitempty"`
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

// AlignPlatformRepositories 供定时任务遍历所有产品。手动入口只对齐可信产品。
func AlignPlatformRepositories(ctx context.Context, db *gorm.DB) (created, updated, deactivated int, err error) {
	if db == nil {
		return 0, 0, 0, errors.New("db 不能为空")
	}
	var products []uint
	if err = db.WithContext(ctx).Model(&models.PlatformArchElement{}).Where("type = ?", models.ArchElemTypeProduct).Order("id").Pluck("id", &products).Error; err != nil {
		return
	}
	for _, productID := range products {
		c, u, d, e := AlignProductRepositories(ctx, db, productID)
		if e != nil {
			return created, updated, deactivated, e
		}
		created += c
		updated += u
		deactivated += d
	}
	return
}

// LoadCollectionScope 在树的活跃仓范围内应用 R0，不改动人工同步开关。
func LoadCollectionScope(ctx context.Context, db *gorm.DB, productID uint) (models.ProductRepositories, error) {
	snap, err := LoadActiveGovernanceConfigForProduct(ctx, db, productID)
	if err != nil {
		return nil, err
	}
	repos, err := models.LoadProductRepositories(db.WithContext(ctx), productID)
	if err != nil {
		return nil, err
	}
	if vid := models.PoolID(db); vid != 0 {
		var excluded []uint64
		if err := db.WithContext(ctx).Model(&models.VersionRepoOverride{}).Where("product_id=? AND version_id=? AND NOT enabled", productID, vid).Pluck("platform_repo_id", &excluded).Error; err != nil {
			return nil, err
		}
		for _, id := range excluded {
			delete(repos, id)
		}
	}
	for id, r := range repos {
		if ShouldExcludeRepoByR0(r.ServiceGroup, r.Name, snap.Doc.Global) {
			delete(repos, id)
		}
	}
	return repos, nil
}

// filterPoolRepos 只修改本次输入副本。保留被排除仓的路径，避免 R4 再扫描其工作树。
func filterPoolRepos(ctx context.Context, db *gorm.DB, productID uint, repos []models.GitRepo) error {
	if productID == 0 {
		return nil
	}
	scope, err := LoadCollectionScope(ctx, db, productID)
	if err != nil {
		return err
	}
	for i, r := range repos {
		if _, ok := scope[r.PlatformRepoID]; !ok && r.PlatformRepoID != SystemSharedBasePlatformRepoID {
			repos[i].SyncEnabled = false
		}
	}
	return nil
}

// AlignProductRepositories 按产品和平台仓 ID 对齐。完整读取后才可停用差集。
func AlignProductRepositories(ctx context.Context, db *gorm.DB, productID uint) (created, updated, deactivated int, err error) {
	if productID == 0 {
		return 0, 0, 0, gorm.ErrRecordNotFound
	}
	if models.PoolID(db) == 0 {
		v, e := models.ResolveProductVersion(db.WithContext(ctx), productID, 0, true)
		if e != nil {
			return 0, 0, 0, e
		}
		err = models.WithPool(db.WithContext(ctx), productID, v.ID, func(tx *gorm.DB) error {
			var innerErr error
			created, updated, deactivated, innerErr = AlignProductRepositories(ctx, tx, productID)
			return innerErr
		})
		return created, updated, deactivated, err
	}
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		domain, key := int32(0x41524131), int32(productID)
		if vid := models.PoolID(db); vid != 0 {
			domain, key = 0x41524132, int32(vid)
		}
		if e := tx.Exec("SELECT pg_advisory_xact_lock(?, ?)", domain, key).Error; e != nil {
			return e
		}
		scope, e := models.LoadProductRepositories(tx, productID)
		if e != nil {
			return e
		}
		var rows []models.GitRepo
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("product_id = ? AND platform_repo_id <> ?", productID, SystemSharedBasePlatformRepoID).Order("id").Find(&rows).Error; e != nil {
			return e
		}
		existing := make(map[uint64]models.GitRepo, len(rows))
		names := make(map[string]bool, len(rows))
		for _, r := range rows {
			names[r.Name] = true
			existing[r.PlatformRepoID] = r
			if _, ok := scope[r.PlatformRepoID]; ok {
				continue
			}
			if !r.SyncEnabled && r.ProtoStatus == models.GitRepoProtoStatusExcluded && r.SubsystemElementID == nil && r.LastCollectedCommit == "" {
				continue
			}
			if e := tx.Model(&r).Updates(map[string]any{
				"sync_enabled": false, "resume_on_rebind": r.SyncEnabled || r.ResumeOnRebind,
				"proto_status": models.GitRepoProtoStatusExcluded, "subsystem_element_id": nil,
				"last_collected_commit": "",
			}).Error; e != nil {
				return e
			}
			deactivated++
		}
		for _, id := range scope.IDs(0) {
			p := scope[id]
			url := strings.TrimSpace(p.URL)
			if url == "" {
				url = strings.TrimSpace(p.HTTPURL)
			}
			branch := gitsync.ResolveBranchDefault(p.Branch)
			sub := p.UniqueSubsystem()
			slug := NormalizeSlug(p.ServiceGroup, nil, "sub:"+p.ServiceGroup, true)
			if sub == nil {
				slug = fmt.Sprintf("shared-repo-%d", id)
			} else if p.ServiceGroup == "" {
				slug = NormalizeSlug(p.Bindings[0].SubsystemCode, nil, fmt.Sprintf("sub:%d", *sub), true)
			}
			r, ok := existing[id]
			if !ok {
				name := strings.TrimSpace(p.Name)
				if name == "" {
					name = fmt.Sprintf("repo-%d", id)
				}
				if names[name] {
					name = fmt.Sprintf("%s-%d", name, id)
				}
				for n := 1; names[name]; n++ {
					name = fmt.Sprintf("plat-repo-%d-%d", id, n)
				}
				names[name] = true
				r = models.GitRepo{ProductID: &productID, SubsystemElementID: sub, PlatformRepoID: id,
					Name: name, RepoURL: url, DefaultBranch: branch, SubsystemSlug: slug,
					SyncEnabled: true, SourceMode: models.GitSourceModePlatformShared,
					SyncStrategy: models.GitSyncStrategyLocalCacheOnly, ProtoStatus: models.GitRepoProtoStatusPending}
				if e := tx.Create(&r).Error; e != nil {
					return e
				}
				created++
				continue
			}
			changes := make(map[string]any)
			if models.PoolID(db) == 0 && (r.RepoURL != url || r.DefaultBranch != branch) {
				changes["last_sync_commit"] = ""
				changes["resolved_branch"] = ""
			}
			if r.RepoURL != url {
				changes["repo_url"] = url
			}
			if r.DefaultBranch != branch {
				changes["default_branch"] = branch
			}
			if r.SubsystemSlug != slug {
				changes["subsystem_slug"] = slug
			}
			if !equalUintPtr(r.SubsystemElementID, sub) {
				changes["subsystem_element_id"] = sub
			}
			if r.ResumeOnRebind {
				changes["sync_enabled"] = true
				changes["resume_on_rebind"] = false
			}
			if len(changes) == 0 {
				continue
			}
			changes["last_collected_commit"] = ""
			if r.SyncEnabled || r.ResumeOnRebind {
				changes["proto_status"] = models.GitRepoProtoStatusPending
			}
			if e := tx.Model(&r).Updates(changes).Error; e != nil {
				return e
			}
			updated++
		}
		return nil
	})
	if err != nil {
		return 0, 0, 0, err
	}
	return
}

// SyncExistingRepoOwnershipFromPlatform 与手动同步共用对齐规则，不跨产品转移记录。
func SyncExistingRepoOwnershipFromPlatform(ctx context.Context, db *gorm.DB, productID uint) (int, error) {
	c, u, d, err := AlignProductRepositories(ctx, db, productID)
	return c + u + d, err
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

	if _, _, _, alignErr := AlignProductRepositories(ctx, db, req.ProductID); alignErr != nil {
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

	allowed, err := LoadCollectionScope(ctx, db, req.ProductID)
	if err != nil {
		releaseLockOnErr()
		return nil, err
	}
	filtered := targets[:0]
	for _, r := range targets {
		if _, ok := allowed[r.PlatformRepoID]; ok {
			filtered = append(filtered, r)
		}
	}
	targets = filtered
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
					CollectionScope:       allowed,
					ProductID:             req.ProductID,
					ProtosDir:             ResolveProductProtosDir(cfg, req.ProductID),
					OperatorID:            req.OperatorID,
					CachePolicy:           policy,
					SkipIfCommitUnchanged: !req.ForceRecompile,
					ForceRecompile:        req.ForceRecompile,
					SkipCompile:           skipCompile,
					SkipConflictDetect:    skipCompile,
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

		if skipCompile && runCtx.Err() == nil && len(targets) > 0 {
			_, _ = DetectConflictsAndMarkExternalCopiesForProduct(runCtx, db, req.ProductID)
		}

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
		VersionID: models.PoolID(db), PrivateRefFetchEnabled: config.AppConfig.Storage.PrivateRefFetchEnabled,
		ProductID:          productID,
		SharedWriteEnabled: sharedWriteEnabled,
		ServiceGroups:      []string{},
		Subsystems:         []SubsystemOption{},
	}

	scope, err := models.LoadProductRepositories(db.WithContext(ctx), productID)
	if err != nil {
		return nil, err
	}
	summary.PlatformActiveTotal = int64(len(scope))
	groups := make(map[string]bool)
	subsystems := make(map[uint]bool)
	for _, r := range scope {
		for _, b := range r.Bindings {
			if b.SubsystemID != 0 && !subsystems[b.SubsystemID] {
				subsystems[b.SubsystemID] = true
				summary.Subsystems = append(summary.Subsystems, SubsystemOption{ID: b.SubsystemID, Identifier: b.SubsystemCode})
			}
		}
		if r.ServiceGroup != "" && !groups[r.ServiceGroup] {
			groups[r.ServiceGroup] = true
			summary.ServiceGroups = append(summary.ServiceGroups, r.ServiceGroup)
		}
	}
	sort.Strings(summary.ServiceGroups)
	sort.Slice(summary.Subsystems, func(i, j int) bool { return summary.Subsystems[i].ID < summary.Subsystems[j].ID })

	type statusCount struct {
		EffectiveStatus string
		Cnt             int64
	}
	var counts []statusCount
	q := db.WithContext(ctx).Model(&models.GitRepo{}).Where("product_id=? AND platform_repo_id IN ?", productID, scope.IDs(0))
	if models.PoolID(db) > 0 {
		eligible, err := LoadCollectionScope(ctx, db, productID)
		if err != nil {
			return nil, err
		}
		q = q.Select("CASE WHEN sync_enabled AND platform_repo_id IN ? THEN proto_status ELSE 'EXCLUDED' END AS effective_status, COUNT(*) AS cnt", eligible.IDs(0))
	} else {
		q = q.Select("proto_status AS effective_status, COUNT(*) AS cnt")
	}
	if err := q.Group("effective_status").Scan(&counts).Error; err != nil {
		return nil, err
	}
	for _, sc := range counts {
		summary.AlignedTotal += sc.Cnt
		switch sc.EffectiveStatus {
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

	var latest models.ProtoSyncJob
	if err := db.WithContext(ctx).Where("product_id = ?", productID).Order("id DESC").Limit(1).Find(&latest).Error; err != nil {
		return nil, err
	}
	if latest.ID > 0 {
		summary.LatestJob = &latest
	}
	return summary, nil
}
