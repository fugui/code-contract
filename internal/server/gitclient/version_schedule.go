package gitclient

import (
	"context"
	"errors"
	"log"
	"slices"
	"sync"
	"time"

	"code-contract/internal/server/gitclient/mrgate"
	"code-contract/internal/server/versions"
	"code-contract/models"
	"gorm.io/gorm"
)

var (
	globalMRMergeMu       sync.RWMutex
	globalMRMergeSched    *SyncScheduler
	globalMRMergeDebounce = 300 * time.Second
)

// InitGlobalMRMergeScheduler 绑定统一的版本流水线调度器，供 MR 合入事件通过 EnqueueVersion 入队，消除新旧双轨调度。
func InitGlobalMRMergeScheduler(sched *SyncScheduler, debounce time.Duration) {
	if debounce <= 0 {
		debounce = 300 * time.Second
	}
	globalMRMergeMu.Lock()
	globalMRMergeSched = sched
	globalMRMergeDebounce = debounce
	globalMRMergeMu.Unlock()
	if sched == nil {
		mrgate.SetMRMergeVersionEnqueuer(nil)
	} else {
		mrgate.SetMRMergeVersionEnqueuer(func(productID, versionID uint, platformRepoID, repoID uint64) bool {
			return EnqueueGlobalMRMergeVersion(VersionTarget{
				ProductID:      productID,
				VersionID:      versionID,
				PlatformRepoID: platformRepoID,
				RepoID:         repoID,
			})
		})
	}
}

// EnqueueGlobalMRMergeVersion 将 MR 合入目标池统一投递至 SyncScheduler.EnqueueVersion（按 VersionID 去重去抖）。
func EnqueueGlobalMRMergeVersion(target VersionTarget) bool {
	if target.ProductID == 0 || target.VersionID == 0 {
		return false
	}
	globalMRMergeMu.RLock()
	sched := globalMRMergeSched
	delay := globalMRMergeDebounce
	globalMRMergeMu.RUnlock()
	if sched == nil {
		return false
	}
	sched.EnqueueVersion(target, models.PipelineTriggerMRMerge, delay)
	return true
}

type VersionTarget struct {
	ProductID      uint   `json:"product_id"`
	VersionID      uint   `json:"version_id"`
	PlatformRepoID uint64 `json:"platform_repo_id,omitempty"`
	RepoID         uint64 `json:"git_repo_id,omitempty"`
}

// MatchVersionRefs 只匹配引用策略，引用是否存在交给执行时的解析器判定。
// 新分支和被删除的分支同样需要唤醒使用该优先级列表的池。
func MatchVersionRefs(ctx context.Context, db *gorm.DB, pid uint, platform uint64, kind, name string, gate bool) ([]VersionTarget, error) {
	if pid == 0 || platform == 0 || platform == SystemSharedBasePlatformRepoID || !versions.ValidRef(name) || (kind != models.RefTag && kind != models.RefBranch) {
		return nil, models.ErrInvalidVersion
	}
	db = db.WithContext(ctx)
	tree, err := models.LoadProductRepositories(db, pid)
	if err != nil {
		return nil, err
	}
	platformRepo, ok := tree[platform]
	if !ok {
		return []VersionTarget{}, nil
	}
	var active []models.ProductVersion
	if err := db.Omit("current_manifest_json").Where("product_id=? AND status=?", pid, models.VersionActive).Order("product_id,id").Find(&active).Error; err != nil {
		return nil, err
	}
	var pins []models.VersionRepoOverride
	if err := db.Where("product_id=? AND platform_repo_id=?", pid, platform).Find(&pins).Error; err != nil {
		return nil, err
	}
	byID := map[uint]models.VersionRepoOverride{}
	for _, o := range pins {
		byID[o.VersionID] = o
	}
	found := []VersionTarget{}
	for _, v := range active {
		target, fallbacks := v.ResolveBranchChain(platformRepo.Branch)
		if pin, ok := byID[v.ID]; ok {
			if !pin.Enabled || pin.RefType != kind || pin.BranchOrTag != name {
				continue
			}
		} else if kind != models.RefBranch || (target != name && !slices.Contains(fallbacks, name)) {
			continue
		}
		err := models.WithPool(db, v.ProductID, v.ID, func(tx *gorm.DB) error {
			scope, err := LoadCollectionScope(ctx, tx, v.ProductID)
			if err != nil {
				return err
			}
			if _, ok := scope[platform]; !ok {
				return nil
			}
			var r models.GitRepo
			if err := tx.Where("product_id=? AND platform_repo_id=?", v.ProductID, platform).Limit(1).Find(&r).Error; err != nil {
				return err
			}
			if r.ID != 0 && !r.SyncEnabled && !r.ResumeOnRebind {
				return nil
			}
			// 推送需要重算全部回退项，MR 只对目标、固定分支或当前生效的回退分支检查。
			if _, pinned := byID[v.ID]; gate && !pinned && name != target && (r.ResolvedBranch != name || r.ResolvedRefType == models.RefTag) {
				return nil
			}
			found = append(found, VersionTarget{ProductID: v.ProductID, VersionID: v.ID, PlatformRepoID: platform, RepoID: r.ID})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return found, nil
}

func (s *SyncScheduler) SetVersionProgress(f func(uint, uint) func(VersionRunResult)) {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	s.progress = f
}

func (s *SyncScheduler) RunVersionTarget(ctx context.Context, t VersionTarget, source string) error {
	if t.ProductID == 0 || t.VersionID == 0 {
		return models.ErrInvalidVersion
	}
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-ctx.Done():
		return ctx.Err()
	}
	policy := models.SyncCachePolicyCacheOnly
	if s.cfg.Storage.PrivateRefFetchEnabled {
		policy = models.SyncCachePolicyFetchMissing
	}
	trigger := models.PipelineTriggerSchedule
	if source == models.PipelineTriggerMRMerge {
		trigger = source
	}
	req := VersionRunRequest{SyncAllRequest: SyncAllRequest{ProductID: t.ProductID, VersionID: t.VersionID, CachePolicy: policy, TriggeredBy: source}, Action: "RUN", TriggerSource: trigger, PublishMode: s.cfg.ProtoPipeline.EffectivePublishMode(), automatic: true}
	s.queueMu.Lock()
	progress := s.progress
	s.queueMu.Unlock()
	if progress != nil {
		req.Progress = progress(t.ProductID, t.VersionID)
	}
	_, err := ExecuteVersionPipeline(ctx, s.db, s.cfg.Storage, req)
	return err
}

func (s *SyncScheduler) pollVersions(ctx context.Context) {
	var active []VersionTarget
	if err := s.db.WithContext(ctx).Model(&models.ProductVersion{}).Select("id AS version_id,product_id").Where("status=?", models.VersionActive).Order("product_id,id").Scan(&active).Error; err != nil {
		log.Printf("定时同步读取活跃版本失败 %v", err)
		return
	}
	for _, target := range active {
		if ctx.Err() != nil {
			return
		}
		if err := s.RunVersionTarget(ctx, target, models.PipelineTriggerSchedule); err != nil {
			if retryVersion(err) {
				s.EnqueueVersion(target, models.PipelineTriggerSchedule, time.Second)
			} else {
				log.Printf("定时同步版本 #%d 失败 %v", target.VersionID, err)
			}
		}
	}
}

func retryVersion(err error) bool {
	return errors.Is(err, ErrPipelineLocked) || errors.Is(err, ErrInputChanged)
}

// 一次流水线重新解析全池，按池合并同仓和不同仓的通知。执行中只记录还需再读一次。
type versionWork struct {
	source string
	again  bool
}

func (s *SyncScheduler) PendingVersions() int {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	return len(s.pending)
}

func (s *SyncScheduler) EnqueueVersion(t VersionTarget, source string, delay time.Duration) {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	if w := s.pending[t.VersionID]; w != nil {
		w.again = true
		w.source = source
		return
	}
	w := &versionWork{source: source}
	s.pending[t.VersionID] = w
	root := s.root
	go func() {
		for {
			timer := time.NewTimer(delay)
			select {
			case <-root.Done():
				timer.Stop()
				s.queueMu.Lock()
				delete(s.pending, t.VersionID)
				s.queueMu.Unlock()
				return
			case <-timer.C:
			}
			s.queueMu.Lock()
			w.again = false
			current := w.source
			s.queueMu.Unlock()
			ctx, cancel := context.WithTimeout(root, 15*time.Minute)
			err := s.RunVersionTarget(ctx, t, current)
			cancel()
			if err != nil && !retryVersion(err) {
				log.Printf("版本 #%d 自动同步失败 %v", t.VersionID, err)
			}
			s.queueMu.Lock()
			if !w.again && !retryVersion(err) {
				delete(s.pending, t.VersionID)
				s.queueMu.Unlock()
				return
			}
			s.queueMu.Unlock()
			delay = time.Second
		}
	}()
}
