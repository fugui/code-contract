package handlers

import (
	"sync"

	"code-contract/config"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/diff"
	"code-contract/internal/server/discovery"
	"code-contract/internal/server/gitclient"
	"code-contract/internal/server/hub"
	"code-contract/internal/server/recorder"
	"code-contract/internal/server/topology"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const serverDepsContextKey = "code-contract:server-deps"

// ServerDeps 集中托管控制面所有运行时依赖（替代分散在各 Handler 文件中的 8 个可变 global* 包级单例）。
type ServerDeps struct {
	mu              sync.RWMutex
	db              *gorm.DB
	cfg             *config.Config
	hubManager      *hub.Manager
	decoderRegistry *decoder.Registry
	sseBroker       *SSEBroker
	orchestrator    *recorder.Orchestrator
	replayScheduler *diff.ReplayScheduler
	attrWorker      *topology.AttributionJobWorker
	syncScheduler   *gitclient.SyncScheduler
	discoverySvc    *discovery.LiveDiscoveryService
}

// NewServerDeps 创建显式依赖容器。
func NewServerDeps(db *gorm.DB, cfg *config.Config) *ServerDeps {
	return &ServerDeps{db: db, cfg: cfg}
}

func (d *ServerDeps) resolvedDB() *gorm.DB {
	if d != nil && d.db != nil {
		return d.db
	}
	return models.DB
}

func (d *ServerDeps) resolvedCfg() *config.Config {
	if d != nil && d.cfg != nil {
		return d.cfg
	}
	return &config.AppConfig
}

func (d *ServerDeps) HubManager() *hub.Manager {
	d.mu.RLock()
	m := d.hubManager
	d.mu.RUnlock()
	if m != nil {
		return m
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.hubManager == nil {
		d.hubManager = hub.NewManager(d.resolvedDB(), d.resolvedCfg())
	}
	return d.hubManager
}

func (d *ServerDeps) SetHubManager(m *hub.Manager) {
	d.mu.Lock()
	d.hubManager = m
	d.mu.Unlock()
}

func (d *ServerDeps) DecoderRegistry() (*decoder.Registry, error) {
	d.mu.RLock()
	r := d.decoderRegistry
	d.mu.RUnlock()
	if r != nil {
		return r, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.decoderRegistry == nil {
		reg, err := decoder.NewRegistry(d.resolvedDB())
		if err != nil {
			return nil, err
		}
		d.decoderRegistry = reg
	}
	return d.decoderRegistry, nil
}

func (d *ServerDeps) PeekDecoderRegistry() *decoder.Registry {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.decoderRegistry
}

func (d *ServerDeps) SetDecoderRegistry(r *decoder.Registry) {
	d.mu.Lock()
	d.decoderRegistry = r
	d.mu.Unlock()
}

func (d *ServerDeps) InitSSEBroker(db *gorm.DB) *SSEBroker {
	d.mu.Lock()
	defer d.mu.Unlock()
	core := hub.NewSSEBroker()
	hub.SetGlobalSSEBroker(core)
	d.sseBroker = &SSEBroker{db: db, core: core}
	return d.sseBroker
}

func (d *ServerDeps) SSEBroker() *SSEBroker {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.sseBroker
}

func (d *ServerDeps) SetSSEBroker(b *SSEBroker) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sseBroker = b
	if b != nil && b.core != nil {
		hub.SetGlobalSSEBroker(b.core)
	}
}

func (d *ServerDeps) Orchestrator() *recorder.Orchestrator {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.orchestrator
}

func (d *ServerDeps) SetOrchestrator(o *recorder.Orchestrator) {
	d.mu.Lock()
	d.orchestrator = o
	d.mu.Unlock()
}

func (d *ServerDeps) ReplayScheduler() *diff.ReplayScheduler {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.replayScheduler
}

func (d *ServerDeps) SetReplayScheduler(s *diff.ReplayScheduler) {
	d.mu.Lock()
	d.replayScheduler = s
	d.mu.Unlock()
}

func (d *ServerDeps) InitAttributionJobWorker(db *gorm.DB, dec *decoder.Registry, broadcaster topology.EventBroadcaster) *topology.AttributionJobWorker {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.attrWorker = topology.NewAttributionJobWorker(db, dec, broadcaster)
	return d.attrWorker
}

func (d *ServerDeps) AttributionJobWorker() *topology.AttributionJobWorker {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.attrWorker
}

func (d *ServerDeps) SetSyncScheduler(sched *gitclient.SyncScheduler) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if sched != nil {
		d.configureScheduledProgress(sched)
	}
	d.syncScheduler = sched
}

func (d *ServerDeps) SyncScheduler() *gitclient.SyncScheduler {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.syncScheduler
}

func (d *ServerDeps) EnsureSyncScheduler(db *gorm.DB, reg *decoder.Registry, broker *SSEBroker) *gitclient.SyncScheduler {
	if sched := d.SyncScheduler(); sched != nil {
		if broker != nil {
			sched.SetJobBroadcaster(MakeSyncJobProgressBroadcaster(broker))
		}
		return sched
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.syncScheduler == nil {
		d.syncScheduler = gitclient.NewSyncScheduler(db, reg, MakeSSEEventBroadcaster(broker), d.resolvedCfg())
		d.configureScheduledProgress(d.syncScheduler)
	}
	if broker != nil {
		d.syncScheduler.SetJobBroadcaster(MakeSyncJobProgressBroadcaster(broker))
	}
	return d.syncScheduler
}

func (d *ServerDeps) DiscoveryService() *discovery.LiveDiscoveryService {
	d.mu.RLock()
	svc := d.discoverySvc
	d.mu.RUnlock()
	if svc != nil {
		return svc
	}
	hubMgr := d.HubManager()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.discoverySvc == nil {
		d.discoverySvc = discovery.NewLiveDiscoveryService(d.resolvedDB(), hubMgr)
	}
	return d.discoverySvc
}

func (d *ServerDeps) SetDiscoveryService(svc *discovery.LiveDiscoveryService) {
	d.mu.Lock()
	d.discoverySvc = svc
	d.mu.Unlock()
}

var (
	defaultServerDepsMu sync.RWMutex
	defaultServerDeps   = NewServerDeps(nil, nil)
)

// DefaultServerDeps 返回进程默认依赖容器。
func DefaultServerDeps() *ServerDeps {
	defaultServerDepsMu.RLock()
	defer defaultServerDepsMu.RUnlock()
	return defaultServerDeps
}

// SetDefaultServerDeps 替换进程默认依赖容器（供服务启动或测试隔离注入）。
func SetDefaultServerDeps(deps *ServerDeps) {
	if deps == nil {
		deps = NewServerDeps(nil, nil)
	}
	defaultServerDepsMu.Lock()
	defaultServerDeps = deps
	defaultServerDepsMu.Unlock()
}

func serverDepsMiddleware(deps *ServerDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps != nil {
			c.Set(serverDepsContextKey, deps)
		}
		c.Next()
	}
}

func depsFromContext(c *gin.Context) *ServerDeps {
	if c != nil {
		if v, ok := c.Get(serverDepsContextKey); ok {
			if d, ok := v.(*ServerDeps); ok && d != nil {
				return d
			}
		}
	}
	return DefaultServerDeps()
}

// ── 统一访问器（全部收敛至 ServerDeps 容器，无分散包级可变全局单例）──

func GetHubManager() *hub.Manager                        { return DefaultServerDeps().HubManager() }
func ResetGlobalHubManager(m *hub.Manager)               { DefaultServerDeps().SetHubManager(m) }
func GetDecoderRegistry() (*decoder.Registry, error)     { return DefaultServerDeps().DecoderRegistry() }
func ResetGlobalDecoderRegistry(r *decoder.Registry)     { DefaultServerDeps().SetDecoderRegistry(r) }
func InitGlobalSSEBroker(db *gorm.DB) *SSEBroker         { return DefaultServerDeps().InitSSEBroker(db) }
func GetGlobalSSEBroker() *SSEBroker                     { return DefaultServerDeps().SSEBroker() }
func ResetGlobalSSEBroker(b *SSEBroker)                  { DefaultServerDeps().SetSSEBroker(b) }
func InitGlobalOrchestrator(o *recorder.Orchestrator)    { DefaultServerDeps().SetOrchestrator(o) }
func GetGlobalOrchestrator() *recorder.Orchestrator      { return DefaultServerDeps().Orchestrator() }
func ResetGlobalOrchestrator(o *recorder.Orchestrator)   { DefaultServerDeps().SetOrchestrator(o) }
func InitGlobalReplayScheduler(s *diff.ReplayScheduler)  { DefaultServerDeps().SetReplayScheduler(s) }
func GetGlobalReplayScheduler() *diff.ReplayScheduler    { return DefaultServerDeps().ReplayScheduler() }
func ResetGlobalReplayScheduler(s *diff.ReplayScheduler) { DefaultServerDeps().SetReplayScheduler(s) }
func InitGlobalAttributionJobWorker(db *gorm.DB, dec *decoder.Registry, broadcaster topology.EventBroadcaster) *topology.AttributionJobWorker {
	return DefaultServerDeps().InitAttributionJobWorker(db, dec, broadcaster)
}
func GetGlobalAttributionJobWorker() *topology.AttributionJobWorker {
	return DefaultServerDeps().AttributionJobWorker()
}
func InitGlobalSyncScheduler(sched *gitclient.SyncScheduler) {
	DefaultServerDeps().SetSyncScheduler(sched)
}
func GetGlobalSyncScheduler() *gitclient.SyncScheduler { return DefaultServerDeps().SyncScheduler() }
func EnsureSyncScheduler(db *gorm.DB, reg *decoder.Registry, broker *SSEBroker) *gitclient.SyncScheduler {
	return DefaultServerDeps().EnsureSyncScheduler(db, reg, broker)
}
func GetDiscoveryService() *discovery.LiveDiscoveryService {
	return DefaultServerDeps().DiscoveryService()
}
func ResetGlobalDiscoveryService(svc *discovery.LiveDiscoveryService) {
	DefaultServerDeps().SetDiscoveryService(svc)
}
