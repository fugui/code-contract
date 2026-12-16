package gitclient

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"code-contract/config"
	"code-contract/internal/server/decoder"
	"code-contract/models"

	"gorm.io/gorm"
)

// SyncScheduler 提供定时增量同步、并发 Worker 池、按 Git 服务器限速、singleflight 去重与 LOCAL_CACHE_ONLY 变更检测 (ADR-26 §2.7)。
type SyncScheduler struct {
	db             *gorm.DB
	reg            *decoder.Registry
	broadcaster    EventBroadcaster
	jobBroadcaster SyncJobBroadcaster
	cfg            *config.Config

	queueMu     sync.Mutex
	pending     map[uint]*versionWork
	root        context.Context
	progress    func(uint, uint) func(VersionRunResult)
	sem         chan struct{}
	hostMu      sync.Mutex
	hostLastHit map[string]time.Time
	hostMinGap  time.Duration
}

// SetJobBroadcaster 注册批处理同步任务进度 SSE 广播器。
func (s *SyncScheduler) SetJobBroadcaster(b SyncJobBroadcaster) {
	if s == nil {
		return
	}
	s.jobBroadcaster = b
}

// NewSyncScheduler 创建同步调度器。
func NewSyncScheduler(db *gorm.DB, reg *decoder.Registry, broadcaster EventBroadcaster, cfg *config.Config) *SyncScheduler {
	if cfg == nil {
		cfg = &config.AppConfig
	}
	conc := cfg.ProtoCollect.SyncConcurrency
	if conc <= 0 {
		conc = 4
	}
	return &SyncScheduler{
		db:      db,
		pending: map[uint]*versionWork{}, root: context.Background(),
		reg:         reg,
		broadcaster: broadcaster,
		cfg:         cfg,
		sem:         make(chan struct{}, conc),
		hostLastHit: make(map[string]time.Time),
		hostMinGap:  100 * time.Millisecond,
	}
}

// TriggerRepoSync 已由按版本整池流水线取代，保留签名以拒绝旧的无版本同步调用。
func (s *SyncScheduler) TriggerRepoSync(ctx context.Context, repoID uint64, opts PipelineOptions) (*PipelineRunResult, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("SyncScheduler 未初始化")
	}
	return nil, models.ErrVersionConflict
}

// BatchTriggerSync 并发调度批量仓库同步（自动分批限流，避免与 code-shield 高峰争抢写锁）。
func (s *SyncScheduler) BatchTriggerSync(ctx context.Context, repoIDs []uint64, opts PipelineOptions) map[uint64]error {
	errs := make(map[uint64]error)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, rid := range repoIDs {
		wg.Add(1)
		go func(id uint64) {
			defer wg.Done()
			if _, err := s.TriggerRepoSync(ctx, id, opts); err != nil {
				mu.Lock()
				errs[id] = err
				mu.Unlock()
			}
		}(rid)
	}
	wg.Wait()
	return errs
}

// Start 启动定时增量调度与目录树对账后台协程。
func (s *SyncScheduler) Start(ctx context.Context) {
	if s == nil || s.db == nil {
		return
	}
	s.queueMu.Lock()
	s.root = ctx
	s.queueMu.Unlock()
	interval := parseCronIntervalFallback(s.cfg.ProtoCollect.SyncCron)
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		treeTicker := time.NewTicker(15 * time.Minute)
		defer treeTicker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.runPollCycle(ctx)
			case <-treeTicker.C:
				s.runTreeReconcileCycle(ctx)
			}
		}
	}()
}

func (s *SyncScheduler) runTreeReconcileCycle(ctx context.Context) {
	if err := RecoverVersionPools(ctx, s.db, s.cfg.Storage); err != nil {
		log.Printf("契约池目录恢复失败 %v", err)
	}
}

func (s *SyncScheduler) runPollCycle(ctx context.Context) {
	s.pollVersions(ctx)
}

func parseCronIntervalFallback(cronExpr string) time.Duration {
	// 支持常见 */N * * * * 形式，其余回退 30 分钟
	fields := strings.Fields(strings.TrimSpace(cronExpr))
	if len(fields) >= 5 && strings.HasPrefix(fields[0], "*/") {
		if mins, err := strconv.Atoi(strings.TrimPrefix(fields[0], "*/")); err == nil && mins > 0 {
			return time.Duration(mins) * time.Minute
		}
	}
	return 30 * time.Minute
}
