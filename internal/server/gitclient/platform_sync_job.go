package gitclient

import (
	"context"
	"errors"
	"sort"
	"time"

	"code-contract/config"
	"code-contract/models"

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
