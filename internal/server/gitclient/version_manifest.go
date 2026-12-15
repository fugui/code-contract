package gitclient

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"code-contract/config"
	"code-contract/internal/server/versions"
	"code-contract/models"
	"gorm.io/gorm"
)

func compilerVersions() map[string]string {
	out := map[string]string{}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "github.com/bufbuild/protocompile" || dep.Path == "google.golang.org/protobuf" {
				out[dep.Path] = dep.Version
			}
		}
	}
	return out
}

type VersionInput struct {
	PlatformRepoID uint64 `json:"platform_repo_id"`
	RepoName       string `json:"repo_name"`
	Status         string `json:"status"`
	RepoResolution
	repo    models.GitRepo
	request ReferenceRequest
}
type VersionManifest struct {
	ProductID        uint           `json:"product_id"`
	VersionID        uint           `json:"version_id"`
	ConfigRevision   int            `json:"config_revision"`
	Baseline         string         `json:"baseline"`
	CachePolicy      string         `json:"cache_policy"`
	InputFingerprint string         `json:"input_fingerprint"`
	Items            []VersionInput `json:"items"`
	TotalRepos       int            `json:"total_repos"`
	BlockingCount    int            `json:"blocking_count"`
}

func (item *VersionInput) fail(err error) {
	item.Status = models.GitRepoProtoStatusSyncFailed
	// 不将 Git 输出、认证 URL 或宿主机路径写入响应和任务。
	item.Reason = "访问远端或读取 Git 对象失败"
	for _, cause := range []error{ErrLocalCacheMissing, ErrRefMissing, ErrRefConflict, ErrNotCommit, ErrInputChanged, ErrRepoAccess, ErrRepoCorrupt, models.ErrInvalidVersion, context.DeadlineExceeded, context.Canceled, ErrMaxFilesPerRepoExceeded} {
		if errors.Is(err, cause) {
			item.Reason = cause.Error()
			break
		}
	}
	if errors.Is(err, ErrLocalCacheMissing) {
		item.Status = models.GitRepoProtoStatusNoLocalCache
	}
}

// 每个工作协程只持有单仓锁，按原顺序写回，指纹不依赖完成顺序。
func (m *VersionManifest) eachRequired(fn func(*VersionInput)) {
	workers := config.AppConfig.ProtoCollect.SyncConcurrency
	if workers <= 0 {
		workers = 4
	}
	queue := make(chan *VersionInput)
	var wg sync.WaitGroup
	for range min(workers, len(m.Items), 16) {
		wg.Go(func() {
			for item := range queue {
				fn(item)
			}
		})
	}
	for i := range m.Items {
		if m.Items[i].Status != models.GitRepoProtoStatusExcluded {
			queue <- &m.Items[i]
		}
	}
	close(queue)
	wg.Wait()
}

func PreviewVersion(ctx context.Context, db *gorm.DB, st config.StorageSection, pid, vid uint, policy string, changes []versions.OverrideChange) (*VersionManifest, error) {
	if policy != models.SyncCachePolicyCacheOnly && policy != models.SyncCachePolicyFetchMissing {
		return nil, models.ErrInvalidVersion
	}
	if policy == models.SyncCachePolicyFetchMissing && !st.PrivateRefFetchEnabled {
		return nil, ErrFetchDisabled
	}
	db = db.WithContext(ctx)
	v, err := models.ResolveProductVersion(db, pid, vid, false)
	if err != nil {
		return nil, err
	}
	vid = v.ID
	tree, err := models.LoadProductRepositories(db, pid)
	if err != nil {
		return nil, err
	}
	saved, err := versions.ListOverrides(db, pid, vid)
	if err != nil {
		return nil, err
	}
	pins, err := versions.EffectiveOverrides(tree, pid, vid, saved, changes)
	if err != nil {
		return nil, err
	}
	var rows []models.GitRepo
	if err := db.Where("product_id=? AND version_id=?", pid, vid).Find(&rows).Error; err != nil {
		return nil, err
	}
	repos := make(map[uint64]models.GitRepo)
	for _, r := range rows {
		repos[r.PlatformRepoID] = r
	}
	doc := DefaultGovernanceConfig()
	var gov models.ProtoGovernanceConfig
	if err := db.Where("product_id=? AND version_id=? AND is_active", pid, vid).Order("revision DESC,id DESC").Take(&gov).Error; err == nil {
		if err := json.Unmarshal(gov.ConfigJSON, &doc); err != nil {
			return nil, err
		}
		doc.Revision = gov.Revision
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var owners []models.ProtoImportOwner
	if err := db.Where("product_id=? AND version_id=? AND source='MANUAL'", pid, vid).Select("logical_path,owner_git_repo_id,owner_bundle_id").Order("logical_path").Find(&owners).Error; err != nil {
		return nil, err
	}
	m := &VersionManifest{ProductID: pid, VersionID: vid, ConfigRevision: v.ConfigRevision, Baseline: v.ActiveFingerprint, CachePolicy: policy, Items: []VersionInput{}}
	for _, id := range tree.IDs(0) {
		p := tree[id]
		r, ok := repos[id]
		if !ok {
			r = models.GitRepo{ProductID: &pid, VersionID: vid, Name: p.Name, PlatformRepoID: id, SyncEnabled: true}
		}
		r.RepoURL = strings.TrimSpace(p.URL)
		if r.RepoURL == "" {
			r.RepoURL = strings.TrimSpace(p.HTTPURL)
		}
		item := VersionInput{PlatformRepoID: id, RepoName: p.Name, repo: r, Status: models.GitRepoProtoStatusPending}
		item.request = ReferenceRequest{CodesDir: st.GetCodesDir(), URL: r.RepoURL, Policy: policy, AllowFetch: st.PrivateRefFetchEnabled, Preview: true, Target: v.TargetBranch, Fallbacks: v.FallbackBranches}
		if pin, ok := pins[id]; ok {
			item.request.Pin = &pin
			if !pin.Enabled {
				item.Reason = "版本已排除"
			}
		}
		if !r.SyncEnabled && !r.ResumeOnRebind {
			item.Reason = "已手动停用"
		}
		if ShouldExcludeRepoByR0(p.ServiceGroup, p.Name, doc.Global) {
			item.Reason = "治理规则已排除"
		}
		if item.Reason != "" {
			item.Status = models.GitRepoProtoStatusExcluded
		} else {
			m.TotalRepos++
		}
		m.Items = append(m.Items, item)
	}
	m.eachRequired(func(item *VersionInput) {
		hit, err := ResolveRepoReference(ctx, item.request)
		item.RepoResolution = hit
		if err != nil {
			item.fail(err)
		}
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode([]any{"contract-pool/v1", compilerVersions(), pid, vid, v.TargetBranch, v.FallbackBranches, policy, doc, owners, config.EffectiveCollectGlobs(), config.EffectiveExcludeGlobs()}); err != nil {
		return nil, err
	}
	for _, item := range m.Items {
		if item.Status != models.GitRepoProtoStatusPending && item.Status != models.GitRepoProtoStatusExcluded {
			m.BlockingCount++
		}
		r := item.repo
		p := tree[item.PlatformRepoID]
		if err := enc.Encode([]any{item.PlatformRepoID, p.Name, p.ServiceGroup, p.Bindings, r.RepoURL, r.CollectGlobs(), r.ExcludeGlobs(), ExpectedRepoNormalizerVersion(r, &doc), item.Status, item.Requested, item.Attempts, item.Kind, item.Name, item.Source, item.Commit}); err != nil {
			return nil, err
		}
	}
	m.InputFingerprint = fmt.Sprintf("%x", h.Sum(nil))
	return m, nil
}

var ErrCollectionIncomplete = errors.New("必需仓采集不完整，请处理缺失缓存或失败仓后重试")

func checkCollectionComplete(job *models.ProtoSyncJob) error {
	if job == nil || job.Status != models.SyncJobStatusCompleted || job.NoCacheCount != 0 || job.FailedCount != 0 || job.ProcessedRepos != job.TotalRepos || job.HasProtoCount+job.NoProtoCount != job.TotalRepos {
		return ErrCollectionIncomplete
	}
	return nil
}

func (item *VersionInput) collect(ctx context.Context) (*CollectResult, error) {
	req := item.request
	if req.Policy == models.SyncCachePolicyFetchMissing {
		req.Preview = false
		hit, err := ResolveRepoReference(ctx, req)
		if err != nil {
			return nil, err
		}
		if hit.Commit != item.Commit || hit.Name != item.Name || hit.Kind != item.Kind {
			return nil, ErrInputChanged
		}
		item.RepoResolution = hit
	}
	limits := config.AppConfig.ProtoCollect
	res, err := CollectRepoStageA(ctx, &item.repo, item.Name, CollectConfig{PinnedCommit: item.Commit, CodesDir: req.CodesDir, CachePolicy: models.SyncCachePolicyCacheOnly, MaxFileBytes: limits.MaxFileBytes, MaxFilesPerRepo: limits.MaxFilesPerRepo})
	if err != nil {
		return nil, err
	}
	for _, f := range res.Files {
		if f.Status == "QUARANTINED" {
			return nil, ErrRepoCorrupt
		}
	}
	return res, nil
}

// RunVersionCollection 在持久化任务前核验预览。失败时仅保存诊断，不修改生效内容。
func RunVersionCollection(ctx context.Context, db *gorm.DB, st config.StorageSection, req SyncAllRequest) (*models.ProtoSyncJob, error) {
	ready, err := models.PoolWritesReady(db)
	if err != nil {
		return nil, err
	}
	if !ready {
		return nil, models.ErrVersionConflict
	}
	if req.Scope != "" && req.Scope != models.SyncJobScopeAll {
		return nil, models.ErrInvalidVersion
	}
	v, err := models.ResolveProductVersion(db, req.ProductID, req.VersionID, true)
	if err != nil {
		return nil, err
	}
	lk, err := TryAcquirePipelineLock(ctx, db, PipelineLockHolder{ProductID: v.ProductID, VersionID: v.ID, JobType: "SYNC_ALL", Holder: req.TriggeredBy})
	if err != nil {
		return nil, err
	}
	defer lk.Release()
	if req.CachePolicy == "" {
		req.CachePolicy = models.SyncCachePolicyCacheOnly
	}
	m, err := PreviewVersion(ctx, db, st, v.ProductID, v.ID, req.CachePolicy, nil)
	if err != nil {
		return nil, err
	}
	if req.InputFingerprint != "" && req.InputFingerprint != m.InputFingerprint {
		return nil, ErrInputChanged
	}
	job := &models.ProtoSyncJob{ProductID: v.ProductID, VersionID: v.ID, Scope: models.SyncJobScopeAll, CachePolicy: req.CachePolicy, InputFingerprint: m.InputFingerprint, ConfigRevision: m.ConfigRevision, Status: models.SyncJobStatusRunning, TotalRepos: m.TotalRepos, TriggeredBy: req.TriggeredBy, StartedAt: time.Now().UTC()}
	if err := models.WithProductLock(db, v.ProductID, func(tx *gorm.DB) error {
		current, e := models.ResolveProductVersion(tx, v.ProductID, v.ID, true)
		if e != nil {
			return e
		}
		if current.ConfigRevision != m.ConfigRevision || current.ActiveFingerprint != m.Baseline {
			return ErrInputChanged
		}
		return tx.Create(job).Error
	}); err != nil {
		return nil, err
	}
	m.eachRequired(func(item *VersionInput) {
		if item.Status != models.GitRepoProtoStatusPending {
			return
		}
		result, e := item.collect(ctx)
		if e != nil {
			item.fail(e)
			return
		}
		item.Status = models.GitRepoProtoStatusHasProto
		if len(result.Files) == 0 {
			item.Status = models.GitRepoProtoStatusNoProto
		}
	})
	problems := []SyncJobErrorItem{}
	for _, item := range m.Items {
		switch item.Status {
		case models.GitRepoProtoStatusExcluded:
			continue
		case models.GitRepoProtoStatusNoProto:
			job.NoProtoCount++
		case models.GitRepoProtoStatusHasProto:
			job.HasProtoCount++
		default:
			if item.Status == models.GitRepoProtoStatusNoLocalCache {
				job.NoCacheCount++
			} else {
				job.FailedCount++
			}
			problems = append(problems, SyncJobErrorItem{GitRepoID: item.repo.ID, RepoName: item.RepoName, Error: item.Reason})
		}
		job.ProcessedRepos++
	}
	m.BlockingCount = len(problems)
	job.Status = models.SyncJobStatusCompleted
	if m.BlockingCount > 0 {
		job.Status = models.SyncJobStatusPartialFailed
		if m.BlockingCount == m.TotalRepos {
			job.Status = models.SyncJobStatusFailed
		}
	}
	now := time.Now().UTC()
	job.FinishedAt = &now
	if job.FilterJSON, err = json.Marshal(m); err != nil {
		return job, err
	}
	if job.ErrorSummaryJSON, err = json.Marshal(problems); err != nil {
		return job, err
	}
	if err := db.Save(job).Error; err != nil {
		return job, err
	}
	return job, checkCollectionComplete(job)
}
