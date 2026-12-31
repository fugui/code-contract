package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"code-contract/internal/agent/csg"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"code-contract/pkg/ebpf"
	"code-contract/pkg/replay"
	"code-contract/pkg/transport"

	"github.com/gorilla/websocket"
)

// AgentServerConfig Agent 服务器启动参数
type AgentServerConfig struct {
	ListenAddr            string
	AllowIPs              []string
	MaxSessionBufferBytes int64
	GracePeriod           time.Duration
	ClaimCode             string
	ClaimCodeFile         string
	AgentVersion          string
	ProcRoot              string
	RootPath              string
	Verbose               bool
	LogFunc               func(format string, args ...interface{})
	CapabilityChecker     ebpf.CapabilityChecker
	CSGAddrs              []string
	CSGMonitorAddr        string
}

// AgentServer code-contract-agent HTTP REST + WebSocket 二进制数据面服务端
type AgentServer struct {
	mu                             sync.Mutex
	cfg                            AgentServerConfig
	allowPrefixes                  []netip.Prefix
	claimCode                      string
	bootID                         string
	startedAt                      time.Time
	buffer                         *BoundedSessionBuffer
	obsBuffer                      *BoundedSessionBuffer
	wsWakeCh                       chan struct{}
	stopDrainTimeout               time.Duration
	ebpfMgr                        *ebpf.Manager
	drtDriver                      *transport.DRTUprobeDriver
	replayExec                     *replay.ReplayExecutor
	procScanner                    *ebpf.ProcScanner
	activeLeaseType                string
	activeRefID                    uint64
	activeSessionExpectsTCPIngress bool
	lastContactAt                  time.Time
	wsActive                       int32
	wsSentFrames                   atomic.Int64
	httpServer                     *http.Server
	listener                       net.Listener
	watchdogStop                   chan struct{}
	upgrader                       websocket.Upgrader
	armedRevision                  uint64
	armedDigest                    string
	armedProcesses                 []agentproto.ProcessMonitorSpec
	latestDiags                    []agentproto.ProcessDiagStatus
	activeCSGSim                   *csg.SimController
	activeDone                     chan struct{}
	transportRegistry              *transport.Registry
	pubsubCtrl                     *transport.PubsubCaptureController
	syncMonitorsFn                 func(sessionID uint64, specs []agentproto.ProcessMonitorSpec) ([]agentproto.ProcessDiagStatus, error)
	eventInjectFactory             func(uid uint32, netnsPath string) eventChannelClient
	pidUIDLookup                   func(pid uint32) (uint32, string, error)
	activeEventCli                 eventChannelClient
	activeAllowedTopics            map[string]bool
	activeEventPID                 uint32
	activeEventUID                 uint32
	cachedMQPorts                  map[uint32]uint16
	eventInjectReady               bool
	eventCheckDetail               string
	eventCheckAt                   time.Time
	noiseFilterMu                  sync.RWMutex
	noiseFilter                    *sessionNoiseFilter
}

// NewAgentServer 构造 Agent 服务端实例
func NewAgentServer(cfg AgentServerConfig) (*AgentServer, error) {
	if cfg.AgentVersion == "" {
		cfg.AgentVersion = "1.0.0"
	}
	if cfg.GracePeriod <= 0 {
		cfg.GracePeriod = 5 * time.Minute
	}
	if cfg.MaxSessionBufferBytes <= 0 {
		cfg.MaxSessionBufferBytes = DefaultMaxSessionBufferBytes
	}

	// 1. 仅在显式配置时启用认领码校验；默认留空以信任白名单主控 IP
	claimCode := strings.TrimSpace(cfg.ClaimCode)

	// 若显式配置了认领码及输出路径，写入受保护文件
	if claimCode != "" && cfg.ClaimCodeFile != "" {
		_ = os.MkdirAll(filepath.Dir(cfg.ClaimCodeFile), 0755)
		_ = os.WriteFile(cfg.ClaimCodeFile, []byte(claimCode), 0600)
	}

	// 2. 生成实例重启 BootID
	bootRandom := make([]byte, 16)
	_, _ = rand.Read(bootRandom)
	bootID := hex.EncodeToString(bootRandom)

	// 3. 解析 IP 白名单
	var prefixes []netip.Prefix
	for _, ipStr := range cfg.AllowIPs {
		ipStr = strings.TrimSpace(ipStr)
		if ipStr == "" {
			continue
		}
		if !strings.Contains(ipStr, "/") {
			// 单 IP
			addr, err := netip.ParseAddr(ipStr)
			if err == nil {
				if addr.Is4() {
					prefixes = append(prefixes, netip.PrefixFrom(addr, 32))
				} else {
					prefixes = append(prefixes, netip.PrefixFrom(addr, 128))
				}
			}
		} else {
			// CIDR 网段
			pfx, err := netip.ParsePrefix(ipStr)
			if err == nil {
				prefixes = append(prefixes, pfx)
			}
		}
	}

	buf := NewBoundedSessionBuffer(cfg.MaxSessionBufferBytes)
	obsBuf := NewBoundedSessionBuffer(DefaultMaxObservationBufferBytes)
	wakeCh := make(chan struct{}, 1)
	signalWake := func() {
		select {
		case wakeCh <- struct{}{}:
		default:
		}
	}
	buf.SetOnWake(signalWake)
	obsBuf.SetOnWake(signalWake)
	cfg.RootPath = ebpf.NormalizePathPrefix(cfg.RootPath)

	s := &AgentServer{
		cfg:              cfg,
		allowPrefixes:    prefixes,
		claimCode:        claimCode,
		bootID:           bootID,
		startedAt:        time.Now(),
		buffer:           buf,
		obsBuffer:        obsBuf,
		wsWakeCh:         wakeCh,
		stopDrainTimeout: 2 * time.Second,
		procScanner:      ebpf.NewProcScannerWithRootPath(cfg.ProcRoot, cfg.RootPath),
		replayExec:       replay.NewReplayExecutor(),
		lastContactAt:    time.Now(),
		watchdogStop:     make(chan struct{}),
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool {
				return true
			},
		},
	}

	// 创建 eBPF 管理器
	ebpfConfig := ebpf.ManagerConfig{
		ProcRoot:          cfg.ProcRoot,
		RootPath:          cfg.RootPath,
		MaxFramerBudget:   int(cfg.MaxSessionBufferBytes),
		Verbose:           cfg.Verbose,
		CapabilityChecker: cfg.CapabilityChecker,
		FrameSink: func(env []byte) {
			s.pushIncomingEnvelope(env)
		},
		LifecycleEventSink: func(eventType uint8, eventData []byte) {
			// 封装为 WebSocket 信封帧直接入缓冲
			env := agentproto.EnvelopeHeader{
				Magic:        agentproto.EnvelopeMagic,
				ProtoVer:     agentproto.EnvelopeProtoVer,
				EventType:    eventType,
				CapturedAtNs: time.Now().UnixNano(),
			}
			s.buffer.Push(agentproto.MarshalEnvelope(env, eventData))
		},
		PIDsChangedSink: func(sessionID uint64, processID uint64, pids []uint32) {
			if sessionID > 0 && s.drtDriver != nil {
				_ = s.drtDriver.SyncProcessPIDs(sessionID, processID, pids)
			}
		},
	}
	s.ebpfMgr = ebpf.NewManager(ebpfConfig)

	s.transportRegistry = transport.NewRegistry()
	_ = s.transportRegistry.Register(transport.NewTCPDriver(s.ebpfMgr))
	s.drtDriver = transport.NewDRTUprobeDriver(s.ebpfMgr, transport.DRTUprobeConfig{
		ProcRoot:      s.cfg.ProcRoot,
		PayloadOffset: 0,
		Verbose:       s.cfg.Verbose,
	})
	_ = s.transportRegistry.Register(s.drtDriver)
	s.pubsubCtrl = transport.NewPubsubCaptureController(transport.PubsubCaptureConfig{
		ProcRoot: s.cfg.ProcRoot,
		RootPath: s.cfg.RootPath,
		EbpfMgr:  s.ebpfMgr,
	})

	return s, nil
}

// TransportRegistry 获取传输驱动注册表
func (s *AgentServer) TransportRegistry() *transport.Registry {
	return s.transportRegistry
}

// ClaimCode 获取当前认领码
func (s *AgentServer) ClaimCode() string {
	return s.claimCode
}

// BootID 获取当前实例 BootID
func (s *AgentServer) BootID() string {
	return s.bootID
}

// Buffer 获取会话缓冲
func (s *AgentServer) Buffer() *BoundedSessionBuffer {
	return s.buffer
}

// EbpfManager 获取 eBPF 管理器
func (s *AgentServer) EbpfManager() *ebpf.Manager {
	return s.ebpfMgr
}

// ActiveLease 获取当前持有的租约
func (s *AgentServer) ActiveLease() (leaseType string, refID uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeLeaseType, s.activeRefID
}

// SetGracePeriod 用于测试动态修改看门狗超时时间
func (s *AgentServer) SetGracePeriod(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.GracePeriod = d
}

// Start 启动 HTTP + WebSocket 监听服务
func (s *AgentServer) Start() error {
	addr := s.cfg.ListenAddr
	if addr == "" {
		addr = "127.0.0.1:0"
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败: %w", addr, err)
	}
	s.listener = ln

	mux := http.NewServeMux()
	s.registerRoutes(mux)

	// 注入 IP 白名单拦截
	handler := s.ipAllowlistMiddleware(mux)

	s.httpServer = &http.Server{
		Handler:      handler,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 30 * time.Second,
	}

	// 启动失联自洁看门狗
	go s.watchdogLoop()

	go func() {
		_ = s.httpServer.Serve(ln)
	}()

	return nil
}

// Addr 返回实际监听的地址
func (s *AgentServer) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener != nil {
		return s.listener.Addr()
	}
	return nil
}

// Shutdown 优雅关闭服务
func (s *AgentServer) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	select {
	case <-s.watchdogStop:
	default:
		close(s.watchdogStop)
	}
	s.mu.Unlock()

	s.PurgeAll()
	if s.transportRegistry != nil {
		_ = s.transportRegistry.CloseAll()
	}
	s.buffer.Close()
	if s.obsBuffer != nil {
		s.obsBuffer.Close()
	}

	if s.httpServer != nil {
		return s.httpServer.Shutdown(ctx)
	}
	return nil
}

// PurgeAll 清空所有监控、取消重放、卸载 CSG 仿真桩并释放本地排他租约（重置传输驱动保持可复用，并清空 armedDigest 以便主控心跳自动重布防）
func (s *AgentServer) PurgeAll() {
	s.mu.Lock()
	sim := s.purgeAllLocked()
	s.mu.Unlock()

	s.finishPurgeCleanup(sim)
}

// PurgeIfMatch 仅当当前活跃租约与期望 (expectedType, expectedRef) 一致时才执行原子清理（Fencing Purge）。
// 在同一把 s.mu 锁内完成校验与状态复位，消除与并发 handleSyncMonitors 的 TOCTOU 窗口。
func (s *AgentServer) PurgeIfMatch(expectedType string, expectedRef uint64) (purged bool, skippedReason string) {
	s.mu.Lock()
	if s.activeLeaseType == "" {
		s.mu.Unlock()
		return false, "idle"
	}
	if (expectedType != "" && s.activeLeaseType != expectedType) || (expectedRef > 0 && s.activeRefID != expectedRef) {
		s.mu.Unlock()
		return false, "lease_mismatch"
	}
	sim := s.purgeAllLocked()
	s.mu.Unlock()

	s.finishPurgeCleanup(sim)
	return true, ""
}

func (s *AgentServer) purgeAllLocked() *csg.SimController {
	if s.ebpfMgr != nil {
		s.ebpfMgr.PurgeAllMonitors()
	}
	if s.transportRegistry != nil {
		_ = s.transportRegistry.ResetAll()
	}
	if s.pubsubCtrl != nil {
		_ = s.pubsubCtrl.Purge()
	}
	if s.replayExec != nil && s.activeRefID > 0 {
		s.replayExec.Cancel(s.activeRefID)
	}
	sim := s.activeCSGSim
	s.activeCSGSim = nil
	s.activeLeaseType = ""
	s.activeRefID = 0
	s.activeSessionExpectsTCPIngress = false
	s.activeDone = nil
	s.armedRevision = 0
	s.armedDigest = ""
	s.armedProcesses = nil
	s.latestDiags = nil
	s.buffer.Reset()
	if s.obsBuffer != nil {
		s.obsBuffer.ResetAll()
	}
	return sim
}

func (s *AgentServer) finishPurgeCleanup(sim *csg.SimController) {
	s.setNoiseFilter(nil)
	s.closeActiveEventClient()
	s.finishCSGSim(sim, 0)
}

// releaseStaleLease 平滑释放本地残留租约并停止采集/重放，保留常驻 ARMED 待命态与传输驱动就绪状态
func (s *AgentServer) releaseStaleLease() {
	s.mu.Lock()
	leaseType := s.activeLeaseType
	refID := s.activeRefID
	sim := s.activeCSGSim
	s.activeLeaseType = ""
	s.activeRefID = 0
	s.activeSessionExpectsTCPIngress = false
	s.activeCSGSim = nil
	s.activeDone = nil
	s.mu.Unlock()

	switch leaseType {
	case "RECORDING":
		if s.ebpfMgr != nil {
			s.ebpfMgr.StopCapture()
		}
		if s.transportRegistry != nil {
			_ = s.transportRegistry.StopCapture(context.Background(), refID)
		}
		if s.pubsubCtrl != nil {
			_ = s.pubsubCtrl.StopCapture(context.Background())
		}
	case "REPLAY":
		if s.replayExec != nil && refID > 0 {
			s.replayExec.Cancel(refID)
		}
		if s.ebpfMgr != nil {
			s.ebpfMgr.ResetPassthrough()
		}
		s.closeActiveEventClient()
		s.finishCSGSim(sim, refID)
	}
}

// IP 白名单中间件 (严格忽略可被伪造的 X-Forwarded-For，仅取 TCP RemoteAddr)
func (s *AgentServer) ipAllowlistMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(s.allowPrefixes) > 0 {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			addr, err := netip.ParseAddr(host)
			if err != nil {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}

			allowed := false
			for _, pfx := range s.allowPrefixes {
				if pfx.Contains(addr) {
					allowed = true
					break
				}
			}

			if !allowed {
				http.Error(w, "Forbidden: IP not in allowlist", http.StatusForbidden)
				return
			}
		}

		s.touchContact()
		next.ServeHTTP(w, r)
	})
}

func (s *AgentServer) touchContact() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastContactAt = time.Now()
}

func (s *AgentServer) watchdogLoop() {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-s.watchdogStop:
			return
		case <-ticker.C:
			s.mu.Lock()
			hasLease := s.activeLeaseType != ""
			isDisconnected := atomic.LoadInt32(&s.wsActive) == 0
			timeoutExceeded := time.Since(s.lastContactAt) > s.cfg.GracePeriod
			s.mu.Unlock()

			if hasLease && isDisconnected && timeoutExceeded {
				s.PurgeAll()
			}
		}
	}
}

func (s *AgentServer) verifyClaimCode(r *http.Request) bool {
	if s.claimCode == "" {
		return true
	}
	clientClaim := r.Header.Get(agentproto.HeaderClaimCode)
	return subtle.ConstantTimeCompare([]byte(clientClaim), []byte(s.claimCode)) == 1
}

func (s *AgentServer) withClaimCode(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.verifyClaimCode(r) {
			log.Printf("[Agent] [HTTP 403] 认领码不匹配 (Method: %s, Path: %s, RemoteAddr: %s)", r.Method, r.URL.Path, r.RemoteAddr)
			http.Error(w, "Forbidden: Invalid ClaimCode", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func (s *AgentServer) registerRoutes(mux *http.ServeMux) {
	// 1. 握手与心跳双向对账
	mux.HandleFunc("GET /agent/v1/handshake", s.withClaimCode(s.handleHandshake))
	mux.HandleFunc("GET /agent/v1/health", s.withClaimCode(s.handleHandshake))

	// 2. 候选进程与 CSG 拓扑探查
	mux.HandleFunc("GET /agent/v1/processes/discover", s.withClaimCode(s.handleDiscoverProcesses))
	mux.HandleFunc("GET /agent/v1/csg/topology", s.withClaimCode(s.handleCSGTopology))

	// 3. 待命预挂载与状态同步
	mux.HandleFunc("POST /agent/v1/monitors/arm", s.withClaimCode(s.handleArmStandby))
	mux.HandleFunc("POST /agent/v1/monitors/sync", s.withClaimCode(s.handleSyncMonitors))
	mux.HandleFunc("PUT /agent/v1/monitors/sync", s.withClaimCode(s.handleSyncMonitors))

	// 4. 单独移除进程监控
	mux.HandleFunc("DELETE /agent/v1/monitors/{sessionId}/processes/{processId}", s.withClaimCode(s.handleRemoveProcessMonitor))

	// 5. 停止录制会话
	mux.HandleFunc("POST /agent/v1/monitors/{sessionId}/stop", s.withClaimCode(s.handleStopMonitor))

	// 6. 执行离线重放
	mux.HandleFunc("POST /agent/v1/replays/execute", s.withClaimCode(s.handleExecuteReplay))

	// 7. 查询重放结果
	mux.HandleFunc("GET /agent/v1/replays/{taskId}/result", s.withClaimCode(s.handleGetReplayResult))

	// 8. 取消重放
	mux.HandleFunc("POST /agent/v1/replays/{taskId}/cancel", s.withClaimCode(s.handleCancelReplay))

	// 9. 强制清理与复位
	mux.HandleFunc("POST /agent/v1/purge", s.withClaimCode(s.handlePurge))

	// 9.1 契约事件通道状态自检与受控注入 (ADR-42)
	mux.HandleFunc("GET /agent/v1/event-channel/status", s.withClaimCode(s.handleEventChannelStatus))
	mux.HandleFunc("POST /agent/v1/event-channel/inject", s.withClaimCode(s.handleEventChannelInject))

	// 10. WebSocket 二进制流
	mux.HandleFunc("GET /agent/v1/stream", s.withClaimCode(s.handleStream))
}

func (s *AgentServer) handleHandshake(w http.ResponseWriter, r *http.Request) {
	// 检查主控期望租约
	expectedType := r.Header.Get(agentproto.HeaderExpectedLeaseType)
	expectedRefStr := r.Header.Get(agentproto.HeaderExpectedLeaseRef)
	var expectedRef uint64
	if expectedRefStr != "" {
		expectedRef, _ = strconv.ParseUint(expectedRefStr, 10, 64)
	}

	s.mu.Lock()
	// 租约双向对账：
	// 1. 主控已无租约而 Agent 仍持有残留租约 -> 平滑释放残留任务，保留 ARMED 待命态
	// 2. 停录/重放刚结束的竞态窗口：主控仍期望租约但 Agent 已空闲 -> 绝不触发 PurgeAll，等待主控释放 DB 租约
	// 3. 双方均持有租约但不一致 -> 平滑释放 Agent 本地脏租约
	if (expectedType == "" || expectedType == "NONE") && s.activeLeaseType != "" {
		s.logf("[Agent] [Handshake] 租约对账发现残留任务，执行平滑释放 (保留 ARMED 待命): expected=(%q,%d) actual=(%s,%d)", expectedType, expectedRef, s.activeLeaseType, s.activeRefID)
		s.mu.Unlock()
		s.releaseStaleLease()
		s.mu.Lock()
	} else if expectedType != "" && expectedType != "NONE" && s.activeLeaseType == "" {
		if s.cfg.Verbose {
			s.logf("[Agent] [Handshake] 主控期望租约 (%s,%d)，本机已空闲，等待主控同步释放 (保留 ARMED 状态)", expectedType, expectedRef)
		}
	} else if expectedType != "" && expectedType != "NONE" && (expectedType != s.activeLeaseType || expectedRef != s.activeRefID) {
		s.logf("[Agent] [Handshake] 租约失调触发平滑释放 (保留 ARMED 待命): expected=(%q,%d) actual=(%s,%d)", expectedType, expectedRef, s.activeLeaseType, s.activeRefID)
		s.mu.Unlock()
		s.releaseStaleLease()
		s.mu.Lock()
	}

	hasCaps, _, capDetail := s.ebpfMgr.CheckPrivileges()
	uptime := uint64(time.Since(s.startedAt).Seconds())

	armedDigest := s.armedDigest
	armedCount := len(s.armedProcesses)
	activeLeaseType := s.activeLeaseType
	activeRefID := s.activeRefID
	s.mu.Unlock()

	var driftedIDs []uint64
	if s.ebpfMgr != nil {
		driftedIDs = s.ebpfMgr.PendingDriftProcessIDs()
	}

	csgEps := s.locateCSGEndpoints()

	var transDrivers []agentproto.TransportDriverCapability
	if s.transportRegistry != nil {
		transDrivers = s.transportRegistry.Capabilities()
	}
	var contractEventCap *agentproto.ContractEventCapability
	if s.pubsubCtrl != nil {
		probeReady, probeDetail := s.pubsubCtrl.ProbeReady()
		injectReady, injectDetail := s.currentEventInjectState()
		detail := probeDetail
		if injectDetail != "" {
			detail = probeDetail + "; " + injectDetail
		}
		contractEventCap = &agentproto.ContractEventCapability{
			TargetFilter:     true,
			Supported:        true,
			ProbeReady:       probeReady,
			InjectReady:      injectReady,
			BlindObservation: true,
			MountPoints:      s.pubsubCtrl.SupportedMountPoints(),
			Detail:           detail,
		}
	}

	resp := agentproto.HandshakeResp{
		AgentVersion:      s.cfg.AgentVersion,
		ProtocolVersion:   agentproto.ProtocolVersion,
		BootID:            s.bootID,
		StartedAt:         s.startedAt,
		KernelVersion:     "Linux",
		HasEbpfCap:        hasCaps,
		CapDetail:         capDetail,
		ActiveLeaseType:   activeLeaseType,
		ActiveRefID:       activeRefID,
		UptimeSec:         uptime,
		ArmedProcessCount: armedCount,
		ArmedDigest:       armedDigest,
		RootPath:          s.cfg.RootPath,
		CSGEndpoints:      csgEps,
		TransportDrivers:  transDrivers,
		HasProcessDrift:   len(driftedIDs) > 0,
		DriftedProcessIDs: driftedIDs,
		ContractEvent:     contractEventCap,
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *AgentServer) handleDiscoverProcesses(w http.ResponseWriter, r *http.Request) {
	procs, err := s.procScanner.ScanListenProcesses()
	if err != nil {
		http.Error(w, fmt.Sprintf("扫描进程失败: %v", err), http.StatusInternalServerError)
		return
	}
	if procs == nil {
		procs = []agentproto.DiscoveredProcess{}
	}
	l1Count := len(procs)

	explicitCSG := r.URL.Query().Get("csg_addr")
	_, fused, fuseErr := s.discoverCSGAndFuse(r.Context(), explicitCSG, procs, true)
	if fuseErr == nil && len(fused) > 0 {
		procs = fused
	}
	if s.cfg.Verbose {
		s.logf("[Agent][Discover] L1扫描TCP进程=%d, CSG端点=%q, 融合后总进程=%d, err=%v", l1Count, s.resolveEffectiveCSGAddr(explicitCSG), len(procs), fuseErr)
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"items": procs,
	})
}

func (s *AgentServer) enrichSpecsWithCSGAddr(specs []agentproto.ProcessMonitorSpec) []agentproto.ProcessMonitorSpec {
	if len(specs) == 0 {
		return specs
	}
	needDefault := false
	for _, sp := range specs {
		if strings.TrimSpace(sp.CSGAddr) == "" {
			needDefault = true
			break
		}
	}
	if !needDefault {
		return specs
	}
	defaultCSG := s.resolveEffectiveCSGAddr("")
	if defaultCSG == "" {
		return specs
	}
	out := make([]agentproto.ProcessMonitorSpec, len(specs))
	copy(out, specs)
	for i := range out {
		if strings.TrimSpace(out[i].CSGAddr) == "" {
			out[i].CSGAddr = defaultCSG
		}
	}
	return out
}

func (s *AgentServer) handleSyncMonitors(w http.ResponseWriter, r *http.Request) {
	var req agentproto.SyncMonitorReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		log.Printf("[Agent] [HTTP 400] 录制/重放监控下发 JSON 解析失败: %v", err)
		http.Error(w, "Invalid JSON payload", http.StatusBadRequest)
		return
	}

	log.Printf("[Agent] [HTTP] 收到录制/重放监控下发请求: SessionID=%d, 进程数=%d, 源头排除规则数=%d (RemoteAddr: %s)", req.SessionID, len(req.Processes), len(req.ExcludeRules), r.RemoteAddr)

	s.mu.Lock()
	// SingleTenantGuard: 租约互斥检查
	if s.activeLeaseType != "" && (s.activeLeaseType != "RECORDING" || s.activeRefID != req.SessionID) {
		s.mu.Unlock()
		log.Printf("[Agent] [HTTP 409] 租约冲突: 当前已被 %s (RefID=%d) 占用，拒绝 SessionID=%d", s.activeLeaseType, s.activeRefID, req.SessionID)
		http.Error(w, "Conflict: Agent leased by other task", http.StatusConflict)
		return
	}
	acquiredNewLease := s.activeLeaseType == ""
	s.activeLeaseType = "RECORDING"
	s.activeRefID = req.SessionID
	s.mu.Unlock()

	s.setNoiseFilter(req.ExcludeRules)

	enrichedSpecs := s.enrichSpecsWithCSGAddr(req.Processes)
	syncFn := s.ebpfMgr.SyncMonitors
	if s.syncMonitorsFn != nil {
		syncFn = s.syncMonitorsFn
	}
	diags, err := syncFn(req.SessionID, enrichedSpecs)
	if err != nil {
		if acquiredNewLease {
			s.mu.Lock()
			if s.activeLeaseType == "RECORDING" && s.activeRefID == req.SessionID {
				s.activeLeaseType = ""
				s.activeRefID = 0
				s.activeSessionExpectsTCPIngress = false
			}
			s.mu.Unlock()
			s.setNoiseFilter(nil)
		}
		log.Printf("[Agent] [❌ 下发监控失败 (HTTP 503)]: %v (SessionID=%d)", err, req.SessionID)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error":       fmt.Sprintf("下发监控失败: %v", err),
			"diagnostics": diags,
		})
		return
	}

	expectsTCPIngress := false
	for _, p := range enrichedSpecs {
		if !p.IsPureMesh() && p.ListenPort > 0 {
			expectsTCPIngress = true
			break
		}
	}
	s.mu.Lock()
	if s.activeLeaseType == "RECORDING" && s.activeRefID == req.SessionID {
		s.activeSessionExpectsTCPIngress = expectsTCPIngress
	}
	s.mu.Unlock()

	if s.transportRegistry != nil {
		pidMap := make(map[uint64]uint32)
		pidsMap := make(map[uint64][]uint32)
		for _, d := range diags {
			pidMap[d.ProcessID] = d.ResolvedPID
			if len(d.ResolvedPIDs) > 0 {
				pidsMap[d.ProcessID] = d.ResolvedPIDs
			}
		}
		var targetProcs []transport.TargetProcess
		for _, p := range req.Processes {
			pids := pidsMap[p.ProcessID]
			if len(pids) == 0 && len(p.TargetPIDs) > 0 {
				pids = p.TargetPIDs
			}
			mainPID := pidMap[p.ProcessID]
			if mainPID == 0 && len(pids) > 0 {
				mainPID = pids[0]
			}
			targetProcs = append(targetProcs, transport.TargetProcess{
				ProcessID:   p.ProcessID,
				PID:         mainPID,
				PIDs:        pids,
				ListenPort:  p.ListenPort,
				CmdPattern:  p.CmdPattern,
				Downstreams: p.Downstreams,
			})
		}
		sink := transport.FrameSinkFunc(func(h agentproto.EnvelopeHeader, payload []byte) error {
			s.pushIncomingPayload(h, payload)
			return nil
		})
		if capErr := s.transportRegistry.StartCapture(r.Context(), transport.CaptureSpec{
			SessionOrTaskID: req.SessionID,
			RefKind:         agentproto.RefKindRecordingSession,
			Processes:       targetProcs,
			Sink:            sink,
		}); capErr != nil {
			s.logf("[Agent] [⚠️ transportRegistry.StartCapture 警告]: SessionID=%d, err=%v", req.SessionID, capErr)
		}
	}

	diags = append(diags, s.startEventTargets(r.Context(), req)...)
	s.logDiagDetails("SyncMonitors", diags, req.Processes)
	s.logf("[Agent] [✓ 监控下发成功]: SessionID=%d, 诊断进程数=%d", req.SessionID, len(diags))

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"diagnostics": diags,
	})
}

func (s *AgentServer) handleArmStandby(w http.ResponseWriter, r *http.Request) {
	var req agentproto.ArmStandbyReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		log.Printf("[Agent] [HTTP 400] 待命预挂载 JSON 解析失败: %v", err)
		http.Error(w, "Invalid JSON payload: "+err.Error(), http.StatusBadRequest)
		return
	}

	log.Printf("[Agent] [HTTP] 收到待命预挂载请求: Revision=%d, 进程数=%d (RemoteAddr: %s)", req.Revision, len(req.Processes), r.RemoteAddr)

	enrichedSpecs := s.enrichSpecsWithCSGAddr(req.Processes)
	diags, err := s.ebpfMgr.ArmStandby(enrichedSpecs)
	if err != nil {
		log.Printf("[Agent] [❌ 待命预挂载被拒绝 (HTTP 503)]: %v (进程数=%d)", err, len(req.Processes))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error":       err.Error(),
			"diagnostics": diags,
		})
		return
	}

	digest := agentproto.ComputeArmedDigest(req.Processes)

	s.mu.Lock()
	s.armedRevision = req.Revision
	s.armedDigest = digest
	s.armedProcesses = req.Processes
	s.latestDiags = diags
	s.mu.Unlock()

	if s.pubsubCtrl != nil {
		var resolvedPIDs []uint32
		for _, d := range diags {
			if len(d.ResolvedPIDs) > 0 {
				resolvedPIDs = append(resolvedPIDs, d.ResolvedPIDs...)
			} else if d.ResolvedPID > 0 {
				resolvedPIDs = append(resolvedPIDs, d.ResolvedPID)
			}
		}
		if len(resolvedPIDs) > 0 {
			s.pubsubCtrl.PrecheckSymbols(resolvedPIDs)
		}
	}
	if checkUID := s.resolveDefaultEventCheckUID(); checkUID > 0 {
		chkCtx, chkCancel := context.WithTimeout(r.Context(), 500*time.Millisecond)
		_, _, _ = s.refreshEventInjectReadiness(chkCtx, checkUID, "")
		chkCancel()
	}

	s.logDiagDetails("ArmStandby", diags, req.Processes)
	log.Printf("[Agent] [✓ 待命预挂载生效 (ARMED)]: Revision=%d, 摘要=%s, 就绪进程数=%d", req.Revision, digest, len(diags))

	resp := agentproto.ArmStandbyResp{
		Revision:    req.Revision,
		ArmedDigest: digest,
		Diagnostics: diags,
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *AgentServer) handleRemoveProcessMonitor(w http.ResponseWriter, r *http.Request) {
	procID, err := strconv.ParseUint(r.PathValue("processId"), 10, 64)
	sid, sidErr := strconv.ParseUint(r.PathValue("sessionId"), 10, 64)
	if err != nil || sidErr != nil || procID == 0 || sid == 0 {
		http.Error(w, "无效的录制或进程", 400)
		return
	}
	s.mu.Lock()
	valid := s.activeLeaseType == "RECORDING" && s.activeRefID == sid
	s.mu.Unlock()
	if !valid || s.ebpfMgr == nil {
		http.Error(w, "录制租约已变化", 409)
		return
	}
	rem, err := s.ebpfMgr.RemoveProcessMonitor(sid, procID)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	if s.transportRegistry != nil {
		if err := s.transportRegistry.RemoveTarget(sid, procID); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
	}
	if s.pubsubCtrl != nil {
		s.pubsubCtrl.RemoveTarget(sid, procID)
	}
	// 整批租约由停止录制统一释放，避免其他传输驱动尚在采集时提前解锁。
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"removed":             true,
		"remaining_processes": rem,
	})
}

func (s *AgentServer) handleStopMonitor(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	oldRefID := s.activeRefID
	requested, parseErr := strconv.ParseUint(r.PathValue("sessionId"), 10, 64)
	if parseErr != nil || requested == 0 || (s.activeLeaseType != "" && (s.activeLeaseType != "RECORDING" || oldRefID != requested)) {
		s.mu.Unlock()
		http.Error(w, "录制租约已变化", 409)
		return
	}
	if oldRefID == 0 {
		if sidStr := r.PathValue("sessionId"); sidStr != "" {
			oldRefID, _ = strconv.ParseUint(sidStr, 10, 64)
		}
	}
	log.Printf("[Agent] [HTTP] 收到停录请求: ActiveSessionID=%d (RemoteAddr: %s)", oldRefID, r.RemoteAddr)
	expectsTCPIngress := s.activeSessionExpectsTCPIngress
	s.activeSessionExpectsTCPIngress = false
	s.mu.Unlock()

	hadActiveTCPTracepoints := s.ebpfMgr != nil && s.ebpfMgr.ActiveRWLinkCount() > 0

	// 1. 先平滑停止探针生产并排空在途内核 RingBuf 数据，期间暂保留租约防止并发心跳误判 (ADR-46 D2.3)
	if s.ebpfMgr != nil {
		s.ebpfMgr.StopCapture()
	}
	if s.transportRegistry != nil {
		_ = s.transportRegistry.StopCapture(r.Context(), oldRefID)
	}
	if s.pubsubCtrl != nil {
		_ = s.pubsubCtrl.StopCapture(r.Context())
	}

	// 2. 排空核心/契约队列与低优观测队列（超时则统计超时丢弃），严禁 0x07 抢先截断观测尾部
	var drainTimeoutDrops uint64
	drainTimeout := s.stopDrainTimeout
	if drainTimeout <= 0 {
		drainTimeout = 2 * time.Second
	}
	if atomic.LoadInt32(&s.wsActive) == 1 {
		deadline := time.Now().Add(drainTimeout)
		for time.Now().Before(deadline) {
			if atomic.LoadInt32(&s.wsActive) == 0 {
				break
			}
			if s.buffer.Len() == 0 && (s.obsBuffer == nil || s.obsBuffer.Len() == 0) {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	if s.obsBuffer != nil && s.obsBuffer.Len() > 0 {
		leftover := s.obsBuffer.Drain()
		drainTimeoutDrops = uint64(len(leftover))
	}

	// 3. 双队列排空后，释放本地租约并最后投递 0x07 EVENT_SESSION_DRAINED 终结哨兵帧
	s.mu.Lock()
	if s.activeLeaseType == "RECORDING" && (s.activeRefID == oldRefID || oldRefID == 0) {
		s.activeLeaseType = ""
		s.activeRefID = 0
	}
	drainedEnv := agentproto.EnvelopeHeader{
		Magic:           agentproto.EnvelopeMagic,
		ProtoVer:        agentproto.EnvelopeProtoVer,
		EventType:       agentproto.EventSessionDrained,
		SessionOrTaskID: oldRefID,
		CapturedAtNs:    time.Now().UnixNano(),
	}
	s.buffer.Push(agentproto.MarshalEnvelope(drainedEnv, nil))
	s.mu.Unlock()

	_, dropped, total := s.buffer.Stats()
	var obsBufDropped int64
	if s.obsBuffer != nil {
		_, obsBufDropped, _ = s.obsBuffer.Stats()
	}
	filteredNoise := s.currentFilteredNoiseFrames()
	filteredSummary := s.currentFilteredNoiseSummary()
	s.setNoiseFilter(nil)
	var bypassed int64
	if s.ebpfMgr != nil {
		bypassed, _, _ = s.ebpfMgr.GetStats()
	}
	finalSnap := s.captureStatsSnapshot()
	var pubsubStats ebpf.PubsubStats
	var obsSuppression []agentproto.ObservationSuppressionEntry
	var obsStatsTotals *agentproto.ObservationStatsTotals
	if s.pubsubCtrl != nil {
		pubsubStats = s.pubsubCtrl.Stats()
		entries, totals := s.pubsubCtrl.SuppressionSummary(uint64(obsBufDropped), drainTimeoutDrops)
		obsSuppression = entries
		if len(entries) > 0 || totals.PreSampleHits > 0 || totals.KernelRingbufDrops > 0 || totals.AgentBufferDrops > 0 || totals.DrainTimeoutDrops > 0 {
			obsStatsTotals = &totals
		}
	}
	s.logf("[Agent] [✓ 停录完成]: SessionID=%d, 捕获总帧数=%d, 丢帧=%d, 过滤噪音帧=%d, TCP-In=%d, TCP-Out=%d(dlink=%d), Mesh=%d(写=%d,读=%d,截断=%d,丢弃=%d), Pubsub=(cap=%d,flt=%d,drop=%d,err=%d,obs_hits=%d,obs_sup=%d,obs_kdrop=%d,obs_bdrop=%d,obs_tdrop=%d), WS已发=%d, 恢复 ARMED 待命状态",
		oldRefID, total, dropped, filteredNoise, finalSnap.ingress.CapturedFrames, finalSnap.egress.CapturedFrames, finalSnap.egress.DlinkEvents,
		finalSnap.drt.ValidFrames, finalSnap.drt.WriteEvents, finalSnap.drt.ReadEvents, finalSnap.drt.TruncatedFrames, finalSnap.drt.DroppedEvents,
		pubsubStats.Captured, pubsubStats.Filtered, pubsubStats.Dropped, pubsubStats.ReadErr,
		pubsubStats.ObsPreHits, pubsubStats.ObsSuppressed, pubsubStats.ObsDropped, obsBufDropped, drainTimeoutDrops, finalSnap.wsSent)
	if expectsTCPIngress && finalSnap.ingress.CapturedFrames == 0 && !hadActiveTCPTracepoints {
		s.logf("[Agent] [⚠️ 入站零采集告警]: SessionID=%d 包含监听端口>0的 TCP 进程，但停录前未检测到活跃 TCP tracepoint 且 TCP-In=0", oldRefID)
	}

	resp := agentproto.StopMonitorResp{
		CapturedFrames:                total,
		DroppedFrames:                 dropped,
		BypassedSelfCount:             bypassed,
		FilteredNoiseFrames:           filteredNoise,
		FilteredNoiseSummary:          filteredSummary,
		ObservationSuppressionSummary: obsSuppression,
		ObservationStatsSummary:       obsStatsTotals,
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *AgentServer) handleExecuteReplay(w http.ResponseWriter, r *http.Request) {
	var req agentproto.ExecuteReplayReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON payload", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	if s.activeLeaseType != "" && (s.activeLeaseType != "REPLAY" || s.activeRefID != req.TaskID) {
		s.mu.Unlock()
		http.Error(w, "Conflict: Agent leased by other task", http.StatusConflict)
		return
	}
	s.mu.Unlock()

	// 0. 统一通过 D1 四级管线与 CSG 仿真筹备解析拨号目标 (覆盖 PASSTHROUGH / CLIENT_INJECT / PUB_STUB / MOCK_SERVER)
	simCtrl, simOut, effectivePort, resolvedIP, resolvedPID, tenantRoot, handled := s.prepareReplayCSG(r.Context(), w, &req)
	if handled {
		return
	}

	effectiveRoot := ebpf.NormalizePathPrefix(req.ProcessSpec.RootPath)
	if effectiveRoot == "" {
		effectiveRoot = tenantRoot
	}
	isMockDynamicPort := simOut != nil && simOut.MockCSGServer != nil

	// 1. 拦截检查 (D4 #1)：核验目标 PID 存活、租户根归属及实际监听 socket 一致性，拦截 NEED_RECONNECT / WAITING_PROC
	var pid uint32
	if resolvedPID > 0 && s.procScanner.PIDMatchesRootPath(resolvedPID, effectiveRoot) {
		if !req.ProcessSpec.IsPureMesh() && effectivePort > 0 && !isMockDynamicPort {
			if _, matched, readable := s.procScanner.PIDListensOn(resolvedPID, resolvedIP, effectivePort); !readable || matched {
				pid = resolvedPID
			}
		} else {
			pid = resolvedPID
		}
	}
	if pid == 0 {
		for _, cand := range req.ProcessSpec.TargetPIDs {
			if cand > 0 && s.procScanner.PIDMatchesRootPath(cand, effectiveRoot) {
				if !req.ProcessSpec.IsPureMesh() && effectivePort > 0 && !isMockDynamicPort {
					if _, matched, readable := s.procScanner.PIDListensOn(cand, resolvedIP, effectivePort); readable && !matched {
						continue
					}
				}
				pid = cand
				break
			}
		}
	}
	if pid == 0 {
		if pids, findErr := s.procScanner.FindAllPIDsByPortAndCmdInRoot(effectivePort, req.ProcessSpec.CmdPattern, req.ProcessSpec.IsPureMesh(), effectiveRoot); findErr == nil && len(pids) > 0 {
			pid = pids[0]
		}
	}
	if pid == 0 {
		var rep *agentproto.CSGSandboxReport
		if simCtrl != nil {
			rep = simCtrl.Report()
		}
		s.finishCSGSim(simCtrl, 0)
		s.replayExec.CloseMockListener()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error":              "目标进程未运行或未在目标地址监听，禁止盲目发起回放",
			"status":             "WAITING_PROC",
			"diag_message":       fmt.Sprintf("未在端口 %d 检测到符合特征 [%s] 的进程", effectivePort, req.ProcessSpec.CmdPattern),
			"csg_sandbox_report": rep,
		})
		return
	}

	// 1.5 防呆守卫 (D5-2 / ADR-31 + D4 / ADR-37):
	// 当本次重放需要 eBPF 拦截出站依赖时，除校验 ProcessID 已 ArmStandby 外，
	// 必须校验 D1 解析出的实际 OS PID 已纳入 eBPF target_pids_map 托管集合，严防跨租户/漂移后 MOCK_MISS 外泄真实下游。
	hasEgressMocks := len(req.ScopedEgressMocks) > 0 || len(req.GlobalFallbackMocks) > 0 || len(req.EgressMocks) > 0
	requiresEBPFIntercept := req.CSGStrategy != agentproto.CSGStrategyPubStub &&
		(hasEgressMocks || (s.ebpfMgr != nil && s.ebpfMgr.HasCapabilities()))
	if requiresEBPFIntercept {
		if s.ebpfMgr == nil || s.ebpfMgr.EgressProxy() == nil || !s.ebpfMgr.IsProcessArmed(req.ProcessSpec.ProcessID) || !s.ebpfMgr.IsPIDArmed(req.ProcessSpec.ProcessID, pid) {
			var rep *agentproto.CSGSandboxReport
			if simCtrl != nil {
				rep = simCtrl.Report()
			}
			s.finishCSGSim(simCtrl, 0)
			s.replayExec.CloseMockListener()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			diagMsg := fmt.Sprintf("请先在「Agent 与进程」对进程 #%d 执行 Arm 待命预挂，并重启目标业务进程使出站连接经 EgressProxy 接管", req.ProcessSpec.ProcessID)
			if s.ebpfMgr != nil && s.ebpfMgr.IsProcessArmed(req.ProcessSpec.ProcessID) && !s.ebpfMgr.IsPIDArmed(req.ProcessSpec.ProcessID, pid) {
				diagMsg = fmt.Sprintf("目标进程 #%d 的实际解析 PID=%d 未纳入当前 eBPF target_pids_map 托管集合，请先重新同步/Arm 待命后再执行重放（禁止跨租户或漂移绕过出站拦截）", req.ProcessSpec.ProcessID, pid)
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"error":              "目标进程尚未完成 eBPF 预挂载或解析 PID 未受控 (PROCESS_NOT_ARMED)，禁止静默绕过出站拦截发起回放",
				"code":               agentproto.ErrCodeProcessNotArmed,
				"status":             "PROCESS_NOT_ARMED",
				"diag_message":       diagMsg,
				"csg_sandbox_report": rep,
			})
			return
		}
	}

	var proxyPort uint16
	if s.ebpfMgr != nil && s.ebpfMgr.EgressProxy() != nil {
		proxyPort = s.ebpfMgr.EgressProxy().ProxyPort()
	}
	csgAddr := s.resolveEffectiveCSGAddr(req.CSGAddr)
	if csgAddr == "" {
		csgAddr = s.resolveEffectiveCSGAddr(req.ProcessSpec.CSGAddr)
	}
	var csgPort uint16
	if _, p, ok := csg.ParseCSGAddr(csgAddr); ok {
		csgPort = p
	}
	var estConns int
	var needRec bool
	if !req.ProcessSpec.IsPureMesh() || len(req.ProcessSpec.Downstreams) > 0 {
		estConns, needRec, _ = s.procScanner.DiagnoseEstablishedConns(pid, req.ProcessSpec.Downstreams, effectivePort, proxyPort, csgPort)
	}
	if needRec {
		s.finishCSGSim(simCtrl, 0)
		s.replayExec.CloseMockListener()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error":        fmt.Sprintf("检测到 %d 条存量长连接未重启，禁止盲目发起回放 (A-01)", estConns),
			"status":       "NEED_RECONNECT",
			"diag_message": fmt.Sprintf("存量连接数 %d > 0，需重启业务进程生效", estConns),
		})
		return
	}

	var mqExemptPorts []uint16
	mqExemptPorts = append(mqExemptPorts, req.MQExemptPorts...)
	var resolvedUID uint32
	var resolvedNetns string
	var hasUID bool
	if pid > 0 {
		if u, ns, uErr := s.resolvePIDUIDFn()(pid); uErr == nil {
			resolvedUID = u
			resolvedNetns = ns
			hasUID = true
			if req.ExpectedTenantUID != nil && *req.ExpectedTenantUID != u {
				s.finishCSGSim(simCtrl, 0)
				s.replayExec.CloseMockListener()
				http.Error(w, fmt.Sprintf("Forbidden: cross-uid replay blocked (expected_tenant_uid=%d, actual=%d)", *req.ExpectedTenantUID, u), http.StatusForbidden)
				return
			}
		}
	}
	// E1 fail-closed: 含契约事件注入计划时，目标 PID UID 必须可解析且与服务端下发 ExpectedTenantUID 严格一致
	if len(req.EventInjectionPlans) > 0 {
		if !hasUID || req.ExpectedTargetPID != 0 && req.ExpectedTargetPID != pid {
			s.finishCSGSim(simCtrl, 0)
			s.replayExec.CloseMockListener()
			http.Error(w, fmt.Sprintf("Unprocessable Entity: target pid %d uid unavailable for event injection", pid), http.StatusUnprocessableEntity)
			return
		}
		if req.ExpectedTenantUID == nil || *req.ExpectedTenantUID != resolvedUID {
			s.finishCSGSim(simCtrl, 0)
			s.replayExec.CloseMockListener()
			http.Error(w, "Forbidden: missing or mismatched expected_tenant_uid for event injection", http.StatusForbidden)
			return
		}
	}

	s.mu.Lock()
	if s.activeLeaseType != "" && (s.activeLeaseType != "REPLAY" || s.activeRefID != req.TaskID) {
		s.mu.Unlock()
		s.finishCSGSim(simCtrl, 0)
		s.replayExec.CloseMockListener()
		http.Error(w, "Conflict: Agent leased by other task", http.StatusConflict)
		return
	}
	doneCh := make(chan struct{})
	s.activeLeaseType = "REPLAY"
	s.activeRefID = req.TaskID
	s.activeCSGSim = simCtrl
	s.activeDone = doneCh
	if len(req.EventInjectionPlans) > 0 && len(req.AllowedTopics) > 0 {
		s.activeEventPID, s.activeEventUID = pid, resolvedUID
		allowed := make(map[string]bool, len(req.AllowedTopics))
		for _, t := range req.AllowedTopics {
			trimmed := strings.TrimSpace(t)
			if trimmed != "" {
				for _, plan := range req.EventInjectionPlans {
					if plan.Topic == trimmed {
						allowed[trimmed] = true
						break
					}
				}
			}
		}
		s.activeAllowedTopics = allowed
	} else {
		s.activeAllowedTopics = nil
	}
	s.mu.Unlock()

	// K1: 仅在成功抢占 REPLAY 排他租约后配置 MQ 豁免端口与事件注入器，避免 409 冲突破坏在途任务
	if hasUID {
		if realPort, ok := s.resolveTenantMQPort(r.Context(), resolvedUID, resolvedNetns); ok {
			mqExemptPorts = append(mqExemptPorts, realPort)
		} else {
			mqExemptPorts = append(mqExemptPorts, MQPortForUID(resolvedUID))
		}
	}
	if s.ebpfMgr != nil && len(mqExemptPorts) > 0 {
		if mErr := s.ebpfMgr.SetReplayMQExemptPorts(mqExemptPorts); mErr != nil {
			s.mu.Lock()
			if s.activeLeaseType == "REPLAY" && s.activeRefID == req.TaskID {
				s.activeLeaseType = ""
				s.activeRefID = 0
				s.activeCSGSim = nil
				s.activeDone = nil
				s.activeAllowedTopics = nil
			}
			s.mu.Unlock()
			s.closeActiveEventClient()
			s.finishCSGSim(simCtrl, 0)
			s.replayExec.CloseMockListener()
			http.Error(w, fmt.Sprintf("Service Unavailable: set MQ exempt ports failed: %v", mErr), http.StatusServiceUnavailable)
			return
		}
	}
	if len(req.EventInjectionPlans) > 0 && s.replayExec != nil {
		s.replayExec.SetEventInjector(func(injCtx context.Context, plan agentproto.EventInjectionPlan, payload []byte, attempt int) (uint64, uint32, error) {
			actual, ns, err := s.resolvePIDUIDFn()(pid)
			if err != nil || actual != resolvedUID {
				return 0, actual, fmt.Errorf("目标 PID 或 UID 已改变，拒绝注入")
			}
			return s.injectContractEventForTask(injCtx, resolvedUID, ns, plan, payload)
		})
	} else if s.replayExec != nil {
		s.replayExec.SetEventInjector(nil)
	}

	if simOut != nil && simOut.TargetDialAddr != "" {
		s.replayExec.SetTargetDialOverride(simOut.TargetDialAddr)
	} else {
		s.replayExec.SetTargetDialOverride("")
	}
	if simOut != nil && simOut.MockCSGServer != nil {
		s.replayExec.SetTargetDialResolver(simCtrl.ResolveTargetDialAddr)
	} else {
		s.replayExec.SetTargetDialResolver(nil)
	}
	if simOut != nil && simOut.MockCSGServer != nil && s.ebpfMgr != nil && s.ebpfMgr.EgressProxy() != nil {
		csgIPStr, csgPortU16, hasCSGAddr := csg.ParseCSGAddr(csgAddr)
		mockCSG := simOut.MockCSGServer
		s.ebpfMgr.EgressProxy().SetCSGHandler(
			func(origIP net.IP, origPort uint16) bool {
				if origPort >= csg.DefaultCSGPortMin && origPort <= csg.DefaultCSGPortMax {
					return true
				}
				return hasCSGAddr && origIP != nil && origIP.String() == csgIPStr && origPort == csgPortU16
			},
			func(conn net.Conn) {
				mockCSG.ServeConn(conn)
			},
		)
	}

	// 2. 将 EgressProxy 切换为 REPLAY_MOCK 模式并注入 Mock 数据 (ADR-12, M13)
	matcher := replay.NewScopedMockMatcher()
	for _, mng := range req.MngMocks {
		if len(mng) > 22 {
			matcher.AddMngMock(mng[22], mng)
		}
	}
	for recID, rules := range req.ScopedEgressMocks {
		for _, rule := range rules {
			_ = matcher.RegisterScopedDownstreamRule(recID, rule)
		}
	}
	for _, ingItem := range req.IngressItems {
		matcher.SetRecordStrictMatch(ingItem.RecordID, ingItem.StrictMockMatch)
	}
	for _, rule := range req.GlobalFallbackMocks {
		_ = matcher.RegisterGlobalFallbackRule(rule)
	}
	for _, egMock := range req.EgressMocks {
		if len(egMock) >= 24 {
			parsed, err := crosrpc.ParsePacket(egMock)
			if err == nil {
				svc, op := "", ""
				if parsed.Req != nil {
					svc = parsed.Req.ServiceName
					op = parsed.Req.Operation
				} else if parsed.Rsp != nil {
					svc = parsed.Rsp.ServiceName
					op = parsed.Rsp.Operation
				}
				if svc != "" {
					payload := egMock[parsed.PayloadOffset:]
					matcher.AddGlobalFallback(svc, op, payload, [][]byte{egMock})
				}
			}
		}
	}
	if s.ebpfMgr != nil {
		mockEndpoints := append([]agentproto.DownstreamEndpoint(nil), req.ProcessSpec.Downstreams...)
		for _, snap := range req.CSGSnapshots {
			if snap.HostIP != "" && snap.Port > 0 {
				mockEndpoints = append(mockEndpoints, agentproto.DownstreamEndpoint{
					IP:   snap.HostIP,
					Port: snap.Port,
				})
			}
		}
		if s.replayExec != nil && s.replayExec.MockPort() > 0 {
			mockEndpoints = append(mockEndpoints, agentproto.DownstreamEndpoint{
				IP:   "127.0.0.1",
				Port: s.replayExec.MockPort(),
			})
		}
		s.ebpfMgr.SetReplayMock(req.TaskID, matcher, mockEndpoints)
	}

	// 异步执行重放 (与 EgressProxy 共享同一 matcher 实例，退出时幂等卸载 CSG 桩并释放 REPLAY 租约)
	itemCount := len(req.IngressItems)
	if itemCount == 0 {
		itemCount = len(req.IngressRequests)
	}
	go func() {
		startAt := time.Now()
		log.Printf("[Agent][Replay] start task_id=%d strategy=%s items=%d timeout_ms=%d", req.TaskID, req.CSGStrategy, itemCount, req.TimeoutMs)
		defer func() {
			s.closeActiveEventClient()
			s.finishCSGSim(simCtrl, req.TaskID)
			s.mu.Lock()
			if s.activeLeaseType == "REPLAY" && s.activeRefID == req.TaskID {
				s.activeLeaseType = ""
				s.activeRefID = 0
				s.activeCSGSim = nil
				s.activeDone = nil
			}
			s.mu.Unlock()
			close(doneCh)
		}()
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[Agent][Replay] panic task_id=%d elapsed_ms=%d err=%v\n%s",
					req.TaskID, time.Since(startAt).Milliseconds(), rec, string(debug.Stack()))
				s.replayExec.SaveErrorResult(req.TaskID, fmt.Sprintf("replay executor panic: %v", rec))
			}
		}()
		res, execErr := s.replayExec.ExecuteWithMatcher(context.Background(), req, matcher)
		if execErr != nil && res == nil {
			log.Printf("[Agent][Replay] failed task_id=%d elapsed_ms=%d err=%v", req.TaskID, time.Since(startAt).Milliseconds(), execErr)
			s.replayExec.SaveErrorResult(req.TaskID, execErr.Error())
			return
		}
		if res != nil {
			log.Printf("[Agent][Replay] done task_id=%d status=%s elapsed_ms=%d mock_hit=%d mock_miss=%d",
				req.TaskID, res.Status, time.Since(startAt).Milliseconds(), res.MockHitCount, res.MockMissCount)
		}
	}()

	var initialReport *agentproto.CSGSandboxReport
	if simCtrl != nil {
		initialReport = simCtrl.Report()
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status": "ARMED",
		"diagnostics": agentproto.ProcessDiagStatus{
			ProcessID:        req.ProcessSpec.ProcessID,
			Status:           "MONITORING",
			ResolvedPID:      pid,
			EstablishedConns: estConns,
			NeedReconnect:    needRec,
		},
		"csg_sandbox_report": initialReport,
	})
}

func (s *AgentServer) handleGetReplayResult(w http.ResponseWriter, r *http.Request) {
	taskIDStr := r.PathValue("taskId")
	taskID, err := strconv.ParseUint(taskIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid taskId", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	var waitCh chan struct{}
	if s.activeLeaseType == "REPLAY" && s.activeRefID == taskID {
		waitCh = s.activeDone
	}
	s.mu.Unlock()
	if waitCh != nil {
		select {
		case <-waitCh:
		case <-r.Context().Done():
			http.Error(w, "Request cancelled", http.StatusRequestTimeout)
			return
		case <-time.After(150 * time.Millisecond):
			http.Error(w, "Task finalizing", http.StatusNotFound)
			return
		}
	}

	res, ok := s.replayExec.GetResult(taskID)
	if !ok {
		http.Error(w, "Task not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

func (s *AgentServer) handleCancelReplay(w http.ResponseWriter, r *http.Request) {
	taskIDStr := r.PathValue("taskId")
	taskID, _ := strconv.ParseUint(taskIDStr, 10, 64)

	s.replayExec.Cancel(taskID)
	s.mu.Lock()
	var sim *csg.SimController
	if s.activeRefID == taskID {
		s.activeLeaseType = ""
		s.activeRefID = 0
		sim = s.activeCSGSim
		s.activeCSGSim = nil
	}
	s.mu.Unlock()
	s.finishCSGSim(sim, taskID)
	s.closeActiveEventClient()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"cancelled": true,
	})
}

func (s *AgentServer) handlePurge(w http.ResponseWriter, r *http.Request) {
	targetType := strings.TrimSpace(r.Header.Get(agentproto.HeaderExpectedLeaseType))
	targetRefStr := strings.TrimSpace(r.Header.Get(agentproto.HeaderExpectedLeaseRef))

	w.Header().Set("Content-Type", "application/json")
	// 未携带期望租约头时保持兼容：执行无条件手动清理与复位
	if targetType == "" && targetRefStr == "" {
		log.Printf("[Agent] [HTTP] 收到强制清理与复位请求 (Purge, RemoteAddr: %s)", r.RemoteAddr)
		s.PurgeAll()
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"purged": true,
		})
		return
	}

	var targetRef uint64
	if targetRefStr != "" {
		parsed, err := strconv.ParseUint(targetRefStr, 10, 64)
		if err != nil {
			http.Error(w, "Invalid X-Expected-Lease-Ref header", http.StatusBadRequest)
			return
		}
		targetRef = parsed
	}

	purged, reason := s.PurgeIfMatch(targetType, targetRef)
	if !purged && reason == "lease_mismatch" {
		log.Printf("[Agent] [HTTP] 忽略过期 Fencing Purge 请求: target=(%s,%d) RemoteAddr=%s", targetType, targetRef, r.RemoteAddr)
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"purged":  false,
			"skipped": true,
			"reason":  reason,
		})
		return
	}
	if !purged {
		log.Printf("[Agent] [HTTP] 跳过 Fencing Purge 请求 (reason=%s): target=(%s,%d) RemoteAddr=%s", reason, targetType, targetRef, r.RemoteAddr)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"purged":  false,
			"skipped": true,
			"reason":  reason,
		})
		return
	}

	log.Printf("[Agent] [HTTP] Fencing Purge 已命中并完成清理: target=(%s,%d) RemoteAddr=%s", targetType, targetRef, r.RemoteAddr)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"purged": true,
	})
}

func (s *AgentServer) handleStream(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("[Agent] [HTTP] WebSocket 协议升级失败: %v", err)
		return
	}
	defer conn.Close()

	s.logf("[Agent] [HTTP] 管控端已建立采集帧数据流 WebSocket 传输信道 (RemoteAddr: %s)", r.RemoteAddr)

	atomic.StoreInt32(&s.wsActive, 1)
	defer atomic.StoreInt32(&s.wsActive, 0)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var connSent int64
	var closeReason error
	defer func() {
		s.logf("[Agent] [HTTP] WebSocket 采集帧信道已断开 (RemoteAddr: %s, 本次推送=%d帧, 原因=%v)", r.RemoteAddr, connSent, closeReason)
	}()

	// 异步读取客户端消息 (维持握手探活)
	go func() {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				cancel()
				return
			}
			s.touchContact()
		}
	}()

	for {
		// Priority drain: core RPC + 0x09 contract + 0x07 drained ALWAYS preempt 0x0A observation frames
		item, ok := s.buffer.TryPop()
		if !ok && s.obsBuffer != nil {
			item, ok = s.obsBuffer.TryPop()
		}
		if !ok {
			if s.buffer.IsClosed() {
				return
			}
			select {
			case <-ctx.Done():
				closeReason = ctx.Err()
				return
			case <-s.wsWakeCh:
				continue
			}
		}

		if err := conn.WriteMessage(websocket.BinaryMessage, item); err != nil {
			closeReason = err
			return
		}
		connSent++
		s.wsSentFrames.Add(1)
	}
}

func (s *AgentServer) logDiagDetails(stage string, diags []agentproto.ProcessDiagStatus, specs []agentproto.ProcessMonitorSpec) {
	specByID := make(map[uint64]agentproto.ProcessMonitorSpec, len(specs))
	for _, sp := range specs {
		specByID[sp.ProcessID] = sp
	}
	for _, d := range diags {
		sp := specByID[d.ProcessID]
		if s.cfg.Verbose {
			s.logf("[Agent][%s] ProcessID=%d Status=%s PIDs=%v ListenPort=%d Cmd=%q Conns=%d NeedReconnect=%v Msg=%q",
				stage, d.ProcessID, d.Status, d.ResolvedPIDs, sp.ListenPort, sp.CmdPattern, d.EstablishedConns, d.NeedReconnect, d.Message)
		} else if d.Status == "NOT_FOUND" || d.Status == "PORT_DRIFT" || d.NeedReconnect {
			s.logf("[Agent][%s][⚠️] ProcessID=%d Status=%s ListenPort=%d NeedReconnect=%v Msg=%q",
				stage, d.ProcessID, d.Status, sp.ListenPort, d.NeedReconnect, d.Message)
		}
	}
}

func (s *AgentServer) pushIncomingEnvelope(env []byte) {
	if h, payload, err := agentproto.UnmarshalEnvelope(env); err == nil {
		if s.shouldDropNoiseFrame(h, payload) {
			return
		}
	}
	s.buffer.Push(env)
}

func (s *AgentServer) pushIncomingPayload(h agentproto.EnvelopeHeader, payload []byte) {
	if s.shouldDropNoiseFrame(h, payload) {
		return
	}
	s.buffer.Push(agentproto.MarshalEnvelope(h, payload))
}

func (s *AgentServer) setNoiseFilter(rules []string) {
	s.noiseFilterMu.Lock()
	if len(rules) == 0 {
		s.noiseFilter = nil
	} else {
		s.noiseFilter = newSessionNoiseFilter(rules)
	}
	s.noiseFilterMu.Unlock()
}

func (s *AgentServer) shouldDropNoiseFrame(h agentproto.EnvelopeHeader, payload []byte) bool {
	s.noiseFilterMu.RLock()
	nf := s.noiseFilter
	s.noiseFilterMu.RUnlock()
	if nf == nil {
		return false
	}
	return nf.ShouldDrop(h, payload)
}

func (s *AgentServer) currentFilteredNoiseFrames() int64 {
	s.noiseFilterMu.RLock()
	nf := s.noiseFilter
	s.noiseFilterMu.RUnlock()
	if nf == nil {
		return 0
	}
	return nf.FilteredCount()
}

func (s *AgentServer) currentFilteredNoiseSummary() []agentproto.FilteredNoiseEntry {
	s.noiseFilterMu.RLock()
	nf := s.noiseFilter
	s.noiseFilterMu.RUnlock()
	if nf == nil {
		return nil
	}
	return nf.Summary()
}

type statsSnapshot struct {
	ingress      ebpf.IngressStats
	egress       ebpf.EgressStats
	drt          transport.DRTUprobeStats
	rbDrops      int64
	redirected   int64
	bufUsedBytes int64
	bufDropped   int64
	bufTotal     int64
	wsSent       int64
}

func (s *AgentServer) logf(format string, args ...interface{}) {
	if s != nil && s.cfg.LogFunc != nil {
		s.cfg.LogFunc(format, args...)
		return
	}
	log.Printf(format, args...)
}

func (s *AgentServer) captureStatsSnapshot() statsSnapshot {
	var snap statsSnapshot
	if s.ebpfMgr != nil {
		snap.ingress = s.ebpfMgr.IngressStats()
		snap.egress = s.ebpfMgr.EgressStats()
		_, snap.rbDrops, snap.redirected = s.ebpfMgr.GetStats()
	}
	if s.drtDriver != nil {
		snap.drt = s.drtDriver.Stats()
	}
	if s.buffer != nil {
		snap.bufUsedBytes, snap.bufDropped, snap.bufTotal = s.buffer.Stats()
	}
	snap.wsSent = s.wsSentFrames.Load()
	return snap
}

// Ensure unused check
var _ = io.EOF
