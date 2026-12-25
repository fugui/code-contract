package ebpf

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"code-contract/pkg/replay"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/link"
	"github.com/cilium/ebpf/ringbuf"
)

// CapabilityChecker 权限探测器接口 (便于单测注入 Mock)
type CapabilityChecker interface {
	CheckCapabilities() (hasCaps bool, missing []string, detail string)
}

// LinuxCapabilityChecker 默认只读解析 /proc/self/status CapEff 位图
type LinuxCapabilityChecker struct{}

// NewLinuxCapabilityChecker 创建默认 Linux 能力探测器
func NewLinuxCapabilityChecker() *LinuxCapabilityChecker {
	return &LinuxCapabilityChecker{}
}

// Linux capability 常量
const (
	CapNetAdmin  = 12
	CapSysPtrace = 19
	CapPerfmon   = 38
	CapBPF       = 39
)

func (c *LinuxCapabilityChecker) CheckCapabilities() (bool, []string, string) {
	// 若是 root 用户 (EUID == 0)，通常具备所有 Capabilities
	if os.Geteuid() == 0 {
		return true, nil, "EUID=0 (Full root privileges)"
	}

	f, err := os.Open("/proc/self/status")
	if err != nil {
		return false, []string{"CAP_BPF", "CAP_NET_ADMIN"}, fmt.Sprintf("无法读取 /proc/self/status: %v", err)
	}
	defer f.Close()

	var capEffStr string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "CapEff:") {
			capEffStr = strings.TrimSpace(strings.TrimPrefix(line, "CapEff:"))
			break
		}
	}

	if capEffStr == "" {
		return false, []string{"CAP_BPF", "CAP_NET_ADMIN"}, "未在 /proc/self/status 中找到 CapEff"
	}

	capEff, err := strconv.ParseUint(capEffStr, 16, 64)
	if err != nil {
		return false, []string{"CAP_BPF", "CAP_NET_ADMIN"}, fmt.Sprintf("解析 CapEff 失败: %v", err)
	}

	var missing []string
	if capEff&(1<<CapNetAdmin) == 0 {
		missing = append(missing, "CAP_NET_ADMIN")
	}
	if capEff&(1<<CapSysPtrace) == 0 {
		missing = append(missing, "CAP_SYS_PTRACE")
	}
	if capEff&(1<<CapPerfmon) == 0 {
		missing = append(missing, "CAP_PERFMON")
	}
	if capEff&(1<<CapBPF) == 0 {
		missing = append(missing, "CAP_BPF")
	}

	if len(missing) > 0 {
		return false, missing, fmt.Sprintf("缺少必须的特权集合: %s (CapEff: 0x%x)", strings.Join(missing, ", "), capEff)
	}

	return true, nil, fmt.Sprintf("特权完整 (CapEff: 0x%x)", capEff)
}

const tracefsProbeRelPath = "events/syscalls/sys_enter_recvfrom/id"

var defaultTracefsFallbackRoots = []string{
	"/sys/kernel/tracing",
	"/sys/kernel/debug/tracing",
}

// ProbeTracefsReadable 使用 os.Open 真实打开 tracefs 事件 id 文件来判定当前进程是否具备读权限。
// 优先解析 mountInfoPath 中 fstype == "tracefs" 且 root == "/" 的挂载点，再按序尝试 fallbackRoots。
func ProbeTracefsReadable(mountInfoPath string, fallbackRoots []string) (bool, string) {
	var candidates []string
	seen := make(map[string]struct{})
	addCandidate := func(root string) {
		root = strings.TrimSpace(root)
		if root == "" {
			return
		}
		if _, ok := seen[root]; ok {
			return
		}
		seen[root] = struct{}{}
		candidates = append(candidates, root)
	}

	if mountInfoPath != "" {
		if data, err := os.ReadFile(mountInfoPath); err == nil {
			scanner := bufio.NewScanner(strings.NewReader(string(data)))
			for scanner.Scan() {
				fields := strings.Fields(scanner.Text())
				sep := -1
				for i, f := range fields {
					if f == "-" {
						sep = i
						break
					}
				}
				if sep < 5 || sep+1 >= len(fields) {
					continue
				}
				root := fields[3]
				mountPoint := fields[4]
				fsType := fields[sep+1]
				if fsType == "tracefs" && root == "/" {
					addCandidate(mountPoint)
				}
			}
		}
	}

	for _, r := range fallbackRoots {
		addCandidate(r)
	}

	var lastErr error
	for _, root := range candidates {
		probePath := filepath.Join(root, tracefsProbeRelPath)
		f, err := os.Open(probePath)
		if err == nil {
			_ = f.Close()
			return true, fmt.Sprintf("tracefs 可读 (%s)", probePath)
		}
		lastErr = err
	}

	return false, fmt.Sprintf("tracefs 不可读（TCP 入站 syscall tracepoint 需要 root、CAP_DAC_READ_SEARCH 或放开 tracefs 读权限；最后错误: %v）", lastErr)
}

// CheckTracefsReadable 探测当前宿主机的 tracefs 是否对本进程可读（TCP 入站 syscall tracepoint 所需）。
func CheckTracefsReadable() (bool, string) {
	return ProbeTracefsReadable("/proc/self/mountinfo", defaultTracefsFallbackRoots)
}

// LifecycleEventSink 进程生命周期或连接变更事件回调
type LifecycleEventSink func(eventType uint8, eventData []byte)

// ManagerConfig eBPF 管理器启动配置
type ManagerConfig struct {
	AgentPID           uint32
	CgroupPath         string
	ProcRoot           string
	RootPath           string
	MaxCaptureBytes    int
	MaxFramerBudget    int
	Verbose            bool
	CapabilityChecker  CapabilityChecker
	TracefsProbe       func() (bool, string)
	FrameSink          FrameSinkFunc
	LifecycleEventSink LifecycleEventSink
	PIDsChangedSink    func(sessionID uint64, processID uint64, pids []uint32)
}

// MonitoredProc 内部维护的目标进程状态
type MonitoredProc struct {
	Spec                 agentproto.ProcessMonitorSpec
	CurrentPID           uint32
	CurrentPIDs          []uint32
	EffectiveRootPath    string
	DiagStatus           string
	ObservedListenIP     string
	ObservedListenPort   uint16
	ObservedPorts        []uint16
	LastReportedDriftSig string
	PendingSync          bool
	EstablishedConns     int
	NeedReconnect        bool
	CommKey              *cros_probeTargetCommKey
}

func driftSignature(status string, needReconnect bool, obsPort uint16, candPorts []uint16) string {
	var b strings.Builder
	b.WriteString(status)
	b.WriteByte(':')
	if needReconnect {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte(':')
	b.WriteString(strconv.FormatUint(uint64(obsPort), 10))
	b.WriteByte(':')
	for i, p := range candPorts {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatUint(uint64(p), 10))
	}
	return b.String()
}

func makeTargetCommKey(comm string, uid uint32) cros_probeTargetCommKey {
	var key cros_probeTargetCommKey
	key.Uid = uid
	n := len(comm)
	if n > 15 {
		n = 15
	}
	for i := 0; i < n; i++ {
		key.Comm[i] = int8(comm[i])
	}
	return key
}

func commKeyString(k cros_probeTargetCommKey) string {
	b := make([]byte, 0, len(k.Comm))
	for _, c := range k.Comm {
		if c == 0 {
			break
		}
		b = append(b, byte(c))
	}
	return fmt.Sprintf("%s#%d", string(b), k.Uid)
}

func (m *Manager) detectPortDriftLocked(spec agentproto.ProcessMonitorSpec, effectiveRoot string) (pids []uint32, observedIP string, observedPort uint16, candidatePorts []uint16, drifted bool) {
	if m == nil || m.scanner == nil || spec.ListenPort == 0 || strings.TrimSpace(spec.CmdPattern) == "" {
		return nil, "", 0, nil, false
	}
	matchedPIDs, err := m.scanner.FindAllPIDsByCmdInRoot(spec.CmdPattern, effectiveRoot)
	if err != nil || len(matchedPIDs) == 0 {
		return nil, "", 0, nil, false
	}
	proxyPort := uint16(0)
	if m.egressProxy != nil {
		proxyPort = m.egressProxy.ProxyPort()
	}

	portIPs := make(map[uint16][]string)
	var driftPIDs []uint32
	for _, pid := range matchedPIDs {
		socks, sErr := m.scanner.ScanProcessListenSockets(pid)
		if sErr != nil || len(socks) == 0 {
			continue
		}
		pidHasCandidate := false
		for _, sock := range socks {
			if sock.Port == 0 || sock.Port == spec.ListenPort {
				continue
			}
			// 排除 CSG 控制面端口 (31800..31900) 与代理/Mock 内部端口
			if sock.Port >= 31800 && sock.Port <= 31900 {
				continue
			}
			if (proxyPort > 0 && sock.Port == proxyPort) || (m.mockPort > 0 && sock.Port == m.mockPort) {
				continue
			}
			pidHasCandidate = true
			portIPs[sock.Port] = append(portIPs[sock.Port], sock.IP)
		}
		if pidHasCandidate {
			driftPIDs = append(driftPIDs, pid)
		}
	}
	if len(portIPs) == 0 {
		return nil, "", 0, nil, false
	}

	candidatePorts = make([]uint16, 0, len(portIPs))
	for p := range portIPs {
		candidatePorts = append(candidatePorts, p)
	}
	sort.Slice(candidatePorts, func(i, j int) bool { return candidatePorts[i] < candidatePorts[j] })

	if len(candidatePorts) == 1 {
		observedPort = candidatePorts[0]
		ips := portIPs[observedPort]
		for _, ip := range ips {
			if !isWildcardIP(ip) {
				observedIP = ip
				break
			}
		}
		if observedIP == "" && len(ips) > 0 {
			observedIP = ips[0]
		}
	}
	return driftPIDs, observedIP, observedPort, candidatePorts, true
}

func formatPortDriftMessage(cmdPattern string, driftPIDs []uint32, obsPort uint16, candPorts []uint16, expectedPort uint16) string {
	if obsPort > 0 {
		return fmt.Sprintf("检测到端口漂移 (PORT_DRIFT): 特征进程 [%s] (PID=%v) 实际监听端口 %d ≠ 配置端口 %d", cmdPattern, driftPIDs, obsPort, expectedPort)
	}
	return fmt.Sprintf("检测到端口漂移 (PORT_DRIFT): 特征进程 [%s] (PID=%v) 发现多个候选监听端口 %v ≠ 配置端口 %d，请人工确认", cmdPattern, driftPIDs, candPorts, expectedPort)
}

func (p *MonitoredProc) effectivePIDs() []uint32 {
	if len(p.CurrentPIDs) > 0 {
		return p.CurrentPIDs
	}
	if p.CurrentPID > 0 {
		return []uint32{p.CurrentPID}
	}
	return nil
}

func (m *Manager) resolveTargetPIDsLocked(spec agentproto.ProcessMonitorSpec) (uint32, []uint32, string, error) {
	effectiveRoot := NormalizePathPrefix(spec.RootPath)
	if len(spec.TargetPIDs) > 0 {
		seen := make(map[uint32]struct{}, len(spec.TargetPIDs))
		live := make([]uint32, 0, len(spec.TargetPIDs))
		for _, pid := range spec.TargetPIDs {
			if pid == 0 {
				continue
			}
			if _, ok := seen[pid]; ok {
				continue
			}
			seen[pid] = struct{}{}
			if m.scanner.PIDMatchesRootPath(pid, effectiveRoot) {
				live = append(live, pid)
			}
		}
		if len(live) > 0 {
			if effectiveRoot == "" {
				effectiveRoot = m.scanner.InferLaunchPathForPIDs(live)
			}
			return live[0], live, effectiveRoot, nil
		}
	}
	pids, err := m.scanner.FindAllPIDsByPortAndCmdInRoot(spec.ListenPort, spec.CmdPattern, spec.IsPureMesh(), effectiveRoot)
	if err != nil || len(pids) == 0 {
		return 0, nil, effectiveRoot, err
	}
	return pids[0], pids, effectiveRoot, nil
}

// parsePortFromAddr 从 "<ip>:<port>" 或 "tcp://ipv4:<ip>:<port>" / "dophi_mesh://..." 中提取端口号
func parsePortFromAddr(raw string) uint16 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0
	}
	trimmed = strings.TrimPrefix(trimmed, "tcp://ipv4:")
	trimmed = strings.TrimPrefix(trimmed, "dophi_mesh://ipv4:")
	trimmed = strings.TrimPrefix(trimmed, "tcp://")
	trimmed = strings.TrimPrefix(trimmed, "dophi_mesh://")
	idx := strings.LastIndex(trimmed, ":")
	if idx < 0 || idx == len(trimmed)-1 {
		return 0
	}
	p, err := strconv.Atoi(trimmed[idx+1:])
	if err != nil || p <= 0 || p > 65535 {
		return 0
	}
	return uint16(p)
}

type acceptedConnKey struct {
	pid uint32
	fd  int32
}

type acceptedConnEntry struct {
	inode   string
	srcIP   net.IP
	srcPort uint16
	dstIP   net.IP
	dstPort uint16
}

// Manager eBPF 探针装载、规则热更新与生命周期自洁中枢
type Manager struct {
	mu                 sync.Mutex
	cfg                ManagerConfig
	capChecker         CapabilityChecker
	attachTracepointFn func(group, name string, prog *ebpf.Program) (io.Closer, error)
	scanner            *ProcScanner
	ingressReader      *GapAwareIngressReader
	egressProxy        *EgressProxy
	objs               *cros_probeObjects
	links              []link.Link
	rwLinks            []io.Closer
	ringbufReader      *ringbuf.Reader
	attached           bool
	watcherStop        chan struct{}
	sessionID          uint64
	acceptedConnsMu    sync.Mutex
	acceptedConns      map[acceptedConnKey]*acceptedConnEntry

	monitoredProcs      map[uint64]*MonitoredProc // processID -> MonitoredProc
	statBypassed        int64
	statDrops           int64
	statRedirected      int64
	connSeqGen          uint32
	mockPort            uint16
	connect4Attached    bool
	sockopsAttached     bool
	replayMode          bool
	effectiveCgroupPath string
	cgroupFSType        string
	kernelRelease       string
	natRetryDelays      []time.Duration
	replayMQExemptPorts map[uint16]bool
}

var defaultNatRetryDelays = []time.Duration{
	200 * time.Microsecond,
	500 * time.Microsecond,
	1 * time.Millisecond,
}

func parseCgroupV2Mount(mountsContent string, configured string) (string, string) {
	type mountEntry struct {
		mountPoint string
		fsType     string
	}
	var entries []mountEntry
	scanner := bufio.NewScanner(strings.NewReader(mountsContent))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 {
			continue
		}
		entries = append(entries, mountEntry{
			mountPoint: fields[1],
			fsType:     fields[2],
		})
	}

	if configured != "" {
		cleanCfg := strings.TrimRight(configured, "/")
		if cleanCfg == "" {
			cleanCfg = "/"
		}
		bestLen := -1
		bestFS := "unknown"
		for _, e := range entries {
			mp := strings.TrimRight(e.mountPoint, "/")
			if mp == "" {
				mp = "/"
			}
			matched := false
			if cleanCfg == mp {
				matched = true
			} else if mp == "/" {
				matched = strings.HasPrefix(cleanCfg, "/")
			} else if strings.HasPrefix(cleanCfg, mp+"/") {
				matched = true
			}
			if matched && len(mp) > bestLen {
				bestLen = len(mp)
				bestFS = e.fsType
			}
		}
		return configured, bestFS
	}

	firstCgroup2 := ""
	rootFS := ""
	for _, e := range entries {
		if e.mountPoint == "/sys/fs/cgroup" {
			if e.fsType == "cgroup2" {
				return "/sys/fs/cgroup", "cgroup2"
			}
			if rootFS == "" {
				rootFS = e.fsType
			}
		}
		if e.fsType == "cgroup2" && firstCgroup2 == "" {
			firstCgroup2 = e.mountPoint
		}
	}
	if firstCgroup2 != "" {
		return firstCgroup2, "cgroup2"
	}
	if rootFS != "" {
		return "/sys/fs/cgroup", rootFS
	}
	return "/sys/fs/cgroup", "unknown"
}

func resolveCgroupV2Path(configured string) (string, string) {
	data, err := os.ReadFile("/proc/mounts")
	if err != nil {
		if configured != "" {
			return configured, "unknown"
		}
		return "/sys/fs/cgroup", "unknown"
	}
	return parseCgroupV2Mount(string(data), configured)
}

// DetectCgroupV2Info 探测宿主机 cgroup v2 挂载路径及文件系统类型
func DetectCgroupV2Info() (string, string) {
	return resolveCgroupV2Path("")
}

func detectKernelRelease() string {
	data, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return "unknown"
	}
	rel := strings.TrimSpace(string(data))
	if rel == "" {
		return "unknown"
	}
	return rel
}

func natLookupCandidateIPs(clientIP net.IP) []net.IP {
	loopback := net.IPv4(127, 0, 0, 1)
	if ip4 := clientIP.To4(); ip4 != nil {
		cp := make(net.IP, net.IPv4len)
		copy(cp, ip4)
		if ip4.Equal(loopback) {
			return []net.IP{cp}
		}
		return []net.IP{cp, loopback}
	}
	return []net.IP{loopback}
}

func lookupNatWithRetry(
	clientIP net.IP,
	clientPort uint16,
	delays []time.Duration,
	tryOnce func(ip net.IP, port uint16) (uint64, uint32, net.IP, uint16, bool),
) (uint64, uint32, net.IP, uint16, bool) {
	if tryOnce == nil {
		return 0, 0, nil, 0, false
	}
	candidates := natLookupCandidateIPs(clientIP)
	tryCandidates := func() (uint64, uint32, net.IP, uint16, bool) {
		for _, ip := range candidates {
			processID, pid, origIP, origPort, ok := tryOnce(ip, clientPort)
			if ok && origPort != 0 {
				return processID, pid, origIP, origPort, true
			}
		}
		return 0, 0, nil, 0, false
	}
	if processID, pid, origIP, origPort, ok := tryCandidates(); ok {
		return processID, pid, origIP, origPort, true
	}
	for _, d := range delays {
		if d > 0 {
			time.Sleep(d)
		}
		if processID, pid, origIP, origPort, ok := tryCandidates(); ok {
			return processID, pid, origIP, origPort, true
		}
	}
	return 0, 0, nil, 0, false
}

// NewManager 实例化 eBPF 管理器
func NewManager(cfg ManagerConfig) *Manager {
	if cfg.AgentPID == 0 {
		cfg.AgentPID = uint32(os.Getpid())
	}
	effectiveCgroup, cgroupFS := resolveCgroupV2Path(cfg.CgroupPath)
	cfg.CgroupPath = effectiveCgroup
	kernelRel := detectKernelRelease()
	if cfg.MaxCaptureBytes <= 0 {
		cfg.MaxCaptureBytes = crosrpc.DefaultMaxCaptureBytes
	}
	capChecker := cfg.CapabilityChecker
	if capChecker == nil {
		capChecker = &LinuxCapabilityChecker{}
	}

	pool := NewGlobalFramerBudgetPool(cfg.MaxFramerBudget)
	reader := NewGapAwareIngressReader(pool, cfg.MaxCaptureBytes)

	return &Manager{
		cfg:                 cfg,
		capChecker:          capChecker,
		scanner:             NewProcScannerWithRootPath(cfg.ProcRoot, cfg.RootPath),
		ingressReader:       reader,
		monitoredProcs:      make(map[uint64]*MonitoredProc),
		acceptedConns:       make(map[acceptedConnKey]*acceptedConnEntry),
		effectiveCgroupPath: effectiveCgroup,
		cgroupFSType:        cgroupFS,
		kernelRelease:       kernelRel,
	}
}

// CheckPrivileges 检查宿主机 eBPF 所需特权
func (m *Manager) CheckPrivileges() (bool, []string, string) {
	return m.capChecker.CheckCapabilities()
}

// CheckCapabilities 检查宿主机 eBPF 所需特权 (等同于 CheckPrivileges)
func (m *Manager) CheckCapabilities() (bool, []string, string) {
	return m.CheckPrivileges()
}

// CheckTCPIngressCapabilities 分层检查 TCP 入站采集所需能力：基础 4-cap + tracefs 可读性。
// 不修改 CheckCapabilities() 语义，确保纯 Mesh、Pub/Sub 匿名 uprobe 与 ArmStandby 不受 tracefs 权限影响。
func (m *Manager) CheckTCPIngressCapabilities() (bool, string) {
	if m == nil || m.capChecker == nil {
		return false, "capability checker not initialized"
	}
	hasCaps, missing, detail := m.capChecker.CheckCapabilities()
	if !hasCaps {
		return false, fmt.Sprintf("缺少基础 eBPF 特权: %s (%s)", strings.Join(missing, ", "), detail)
	}
	if m.cfg.TracefsProbe != nil {
		return m.cfg.TracefsProbe()
	}
	if _, isLinux := m.capChecker.(*LinuxCapabilityChecker); isLinux {
		return CheckTracefsReadable()
	}
	return true, detail
}

// ActiveRWLinkCount 返回当前已挂载的 TCP 读写 tracepoint link 数量
func (m *Manager) ActiveRWLinkCount() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.rwLinks)
}

// IsAttached 返回内核探针当前是否处于挂载状态
func (m *Manager) IsAttached() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.attached
}

func (m *Manager) resetAcceptedConns() {
	m.acceptedConnsMu.Lock()
	m.acceptedConns = make(map[acceptedConnKey]*acceptedConnEntry)
	m.acceptedConnsMu.Unlock()
}

func (m *Manager) resolveAndEmitLocalPeerInfo(
	sessionID uint64,
	processID uint64,
	targetServerPID uint32,
	srcIP net.IP,
	srcPort uint16,
	dstIP net.IP,
	dstPort uint16,
	connSeq uint32,
) {
	if m.cfg.FrameSink == nil || m.scanner == nil || srcPort == 0 || srcIP == nil || dstIP == nil {
		return
	}
	srcV4 := srcIP.To4()
	dstV4 := dstIP.To4()
	if srcV4 == nil || dstV4 == nil {
		return
	}
	if !m.scanner.IsLocalHostIP(srcV4.String()) {
		return
	}

	selfPID := m.cfg.AgentPID
	if selfPID == 0 {
		selfPID = uint32(os.Getpid())
	}

	var peerPID uint32
	var viaProxy bool
	if m.egressProxy != nil {
		if _, origPID, ok := m.egressProxy.LookupUpstreamOrigin(srcV4.String(), srcPort, dstV4.String(), dstPort); ok && origPID > 0 {
			peerPID = origPID
			viaProxy = true
		}
	}
	if peerPID == 0 {
		foundPID, _, err := m.scanner.FindPeerProcessForTuple(dstV4.String(), dstPort, srcV4.String(), srcPort, targetServerPID)
		if err != nil || foundPID == 0 || foundPID == selfPID {
			return
		}
		peerPID = foundPID
	}

	procName := strings.TrimSpace(m.scanner.ReadProcessName(peerPID))
	if procName == "" {
		return
	}

	payload, err := json.Marshal(agentproto.ConnPeerInfoPayload{
		PeerPID:      peerPID,
		PeerProcName: procName,
		ViaProxy:     viaProxy,
	})
	if err != nil {
		return
	}

	env := agentproto.EnvelopeHeader{
		Magic:           agentproto.EnvelopeMagic,
		ProtoVer:        agentproto.EnvelopeProtoVer,
		EventType:       agentproto.EventConnPeerInfo,
		SessionOrTaskID: sessionID,
		ProcessID:       processID,
		CapturedPID:     targetServerPID,
		Direction:       agentproto.DirectionIngress,
		TransportProto:  crosrpc.TransportTCP,
		CapturedAtNs:    time.Now().UnixNano(),
		SrcPort:         srcPort,
		DstPort:         dstPort,
		ConnSeq:         connSeq,
	}
	env.SetSrcIP(srcV4)
	env.SetDstIP(dstV4)
	m.cfg.FrameSink(agentproto.MarshalEnvelope(env, payload))
}

func (m *Manager) processIngressChunk(chunk IngressChunk) {
	if chunk.SrcPort == 0 && chunk.ConnSeq > 0 && m.scanner != nil {
		key := acceptedConnKey{pid: chunk.PID, fd: int32(chunk.ConnSeq)}
		m.acceptedConnsMu.Lock()
		cached := m.acceptedConns[key]
		m.acceptedConnsMu.Unlock()

		var resolved *acceptedConnEntry
		var emitNew bool
		if cached == nil || (chunk.Direction == 1 && chunk.StreamOff == 0) {
			if sock, ok := m.scanner.ScanProcessSocketByFD(chunk.PID, int32(chunk.ConnSeq)); ok && sock.RemPort > 0 {
				remV4 := net.ParseIP(sock.RemIP).To4()
				localV4 := net.ParseIP(sock.LocalIP).To4()
				if remV4 != nil && localV4 != nil {
					isNew := cached == nil || cached.inode != sock.Inode || cached.srcPort != sock.RemPort || !cached.srcIP.Equal(remV4)
					entry := &acceptedConnEntry{
						inode:   sock.Inode,
						srcIP:   append(net.IP(nil), remV4...),
						srcPort: sock.RemPort,
						dstIP:   append(net.IP(nil), localV4...),
						dstPort: sock.LocalPort,
					}
					m.acceptedConnsMu.Lock()
					m.acceptedConns[key] = entry
					m.acceptedConnsMu.Unlock()
					resolved = entry
					emitNew = isNew
				}
			} else if chunk.Direction == 1 && chunk.StreamOff == 0 && cached != nil {
				m.acceptedConnsMu.Lock()
				delete(m.acceptedConns, key)
				m.acceptedConnsMu.Unlock()
			} else {
				resolved = cached
			}
		} else {
			resolved = cached
		}

		if resolved != nil {
			if emitNew {
				m.resolveAndEmitLocalPeerInfo(
					chunk.SessionID,
					chunk.ProcessID,
					chunk.PID,
					resolved.srcIP,
					resolved.srcPort,
					resolved.dstIP,
					resolved.dstPort,
					chunk.ConnSeq,
				)
			}
			chunk.SrcIP = resolved.srcIP
			chunk.SrcPort = resolved.srcPort
			chunk.DstIP = resolved.dstIP
			chunk.DstPort = resolved.dstPort
		}
	}

	res, _ := m.ingressReader.FeedChunk(chunk)
	if res.HasGap && m.cfg.Verbose {
		log.Printf("[eBPF][Ingress] 检测到流断层 (Gap): pid=%d connSeq=%d dir=%d streamOff=%d", chunk.PID, chunk.ConnSeq, chunk.Direction, chunk.StreamOff)
	}
	if m.cfg.FrameSink != nil {
		for _, env := range res.Frames {
			m.cfg.FrameSink(env)
		}
	}
}

// StartIngressReaderLoop 启动 RingBuf 消费循环
func (m *Manager) startRingbufConsumer(rb *ringbuf.Reader) {
	go func() {
		for {
			record, err := rb.Read()
			if err != nil {
				if errors.Is(err, ringbuf.ErrClosed) {
					return
				}
				continue
			}

			// 解析 ing_data_event (52B 定长头 + dataLen 载荷)
			if len(record.RawSample) < 52 {
				continue
			}
			b := record.RawSample

			sessionID := binary.LittleEndian.Uint64(b[0:8])
			processID := binary.LittleEndian.Uint64(b[8:16])
			pid := binary.LittleEndian.Uint32(b[16:20])
			direction := b[20]
			srcIP := net.IPv4(b[24], b[25], b[26], b[27])
			dstIP := net.IPv4(b[28], b[29], b[30], b[31])
			srcPort := binary.BigEndian.Uint16(b[32:34])
			dstPort := binary.BigEndian.Uint16(b[34:36])
			connSeq := binary.LittleEndian.Uint32(b[36:40])
			streamOff := binary.LittleEndian.Uint64(b[40:48])
			dataLen := binary.LittleEndian.Uint32(b[48:52])

			if len(b) < 52+int(dataLen) {
				continue
			}
			data := b[52 : 52+dataLen]

			m.processIngressChunk(IngressChunk{
				SessionID: sessionID,
				ProcessID: processID,
				PID:       pid,
				Direction: direction,
				SrcIP:     srcIP,
				DstIP:     dstIP,
				SrcPort:   srcPort,
				DstPort:   dstPort,
				ConnSeq:   connSeq,
				StreamOff: streamOff,
				Data:      data,
			})
		}
	}()
}

// SyncMonitors 声明式下发并同步监控规格
func (m *Manager) SyncMonitors(sessionID uint64, specs []agentproto.ProcessMonitorSpec) ([]agentproto.ProcessDiagStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	hasCaps, missing, detail := m.capChecker.CheckCapabilities()
	if !hasCaps {
		var diags []agentproto.ProcessDiagStatus
		for _, sp := range specs {
			diags = append(diags, agentproto.ProcessDiagStatus{
				ProcessID: sp.ProcessID,
				Status:    "CAP_DENIED",
				Message:   fmt.Sprintf("缺少特权: %s (%s)", strings.Join(missing, ", "), detail),
			})
		}
		return diags, errors.New("缺少必要的 eBPF 特权")
	}

	m.sessionID = sessionID
	m.resetAcceptedConns()

	// 1. 若尚未挂载探针，执行内核探针挂载
	if !m.attached {
		if err := m.attachLocked(); err != nil {
			return nil, fmt.Errorf("挂载 eBPF 探针失败: %w", err)
		}
	}

	// 录制阶段：仅存在非纯 Mesh 进程时动态按需挂载 TCP 读写 Tracepoints；纯 Mesh 走 DRT uprobe 无需全局 TCP syscall 挂载
	needTCPTracepoints := false
	for _, sp := range specs {
		if !sp.IsPureMesh() {
			needTCPTracepoints = true
			break
		}
	}
	if needTCPTracepoints {
		if err := m.attachCaptureTracepointsLocked(); err != nil {
			m.sessionID = 0
			var diags []agentproto.ProcessDiagStatus
			for _, sp := range specs {
				if !sp.IsPureMesh() {
					diags = append(diags, agentproto.ProcessDiagStatus{
						ProcessID: sp.ProcessID,
						Status:    "INGRESS_UNAVAILABLE",
						Message:   fmt.Sprintf("TCP 入站 tracepoint 挂载失败，无法采集入站流量: %v", err),
					})
				}
			}
			return diags, fmt.Errorf("TCP 入站 tracepoint 挂载失败: %w", err)
		}
	} else {
		m.detachCaptureTracepointsLocked()
	}
	if m.egressProxy != nil {
		m.egressProxy.StartCapture(sessionID)
	}

	// 2. 逐一诊断并登记目标进程
	var diags []agentproto.ProcessDiagStatus
	activeProcMap := make(map[uint64]*MonitoredProc)

	proxyPort := uint16(0)
	if m.egressProxy != nil {
		proxyPort = m.egressProxy.ProxyPort()
	}
	hooksUnavailable := m.objs != nil && (!m.connect4Attached || !m.sockopsAttached)

	for _, spec := range specs {
		pid, pids, effectiveRoot, err := m.resolveTargetPIDsLocked(spec)
		status := "MONITORING"
		msg := ""
		estConns := 0
		needRec := false
		diagPID := pid
		diagPIDs := pids
		var obsListenIP string
		var obsListenPort uint16
		var obsPorts []uint16

		if err != nil || pid == 0 {
			if err == nil && pid == 0 {
				if driftPIDs, dIP, dPort, dPorts, drifted := m.detectPortDriftLocked(spec, effectiveRoot); drifted {
					status = "PORT_DRIFT"
					diagPID = driftPIDs[0]
					diagPIDs = driftPIDs
					obsListenIP = dIP
					obsListenPort = dPort
					obsPorts = dPorts
					msg = formatPortDriftMessage(spec.CmdPattern, driftPIDs, dPort, dPorts, spec.ListenPort)
				}
			}
			if status != "PORT_DRIFT" {
				status = "NOT_FOUND"
				if spec.ListenPort == 0 {
					msg = fmt.Sprintf("未在特征 [%s] 下检测到运行中的客户端进程", spec.CmdPattern)
				} else {
					msg = fmt.Sprintf("未在端口 %d 检测到符合特征的业务进程", spec.ListenPort)
				}
			}
		} else {
			if spec.IsPureMesh() {
				msg = "dophi_mesh 共享内存环进程就绪（按需 uprobe 旁路采集，无需 TCP 重连）"
			} else {
				csgPort := parsePortFromAddr(spec.CSGAddr)
				var samplePeers []string
				seenPeers := make(map[string]struct{})
				for _, targetPID := range pids {
					c, rec, peers, diagErr := m.scanner.DiagnoseEstablishedConnsDetail(targetPID, spec.Downstreams, spec.ListenPort, proxyPort, csgPort)
					if diagErr != nil {
						log.Printf("[eBPF] 诊断存量连接 (pid=%d) 警告: %v", targetPID, diagErr)
					}
					estConns += c
					if rec {
						needRec = true
					}
					for _, peer := range peers {
						if len(samplePeers) >= 3 {
							break
						}
						if _, ok := seenPeers[peer]; !ok {
							seenPeers[peer] = struct{}{}
							samplePeers = append(samplePeers, peer)
						}
					}
				}
				if hooksUnavailable {
					status = "ERROR"
					needRec = false
					msg = fmt.Sprintf("eBPF 出站劫持钩子未就绪 (connect4=%v, sock_ops=%v, cgroup=%s, fstype=%s, kernel=%s)，重启进程无法接管出站连接，请检查宿主机 cgroup v2 挂载与权限",
						m.connect4Attached, m.sockopsAttached, m.effectiveCgroupPath, m.cgroupFSType, m.kernelRelease)
				} else if needRec {
					if len(samplePeers) > 0 {
						msg = fmt.Sprintf("检测到 %d 条存量已建立长连接 [%s]，需重启业务进程生效 (A-01)", estConns, strings.Join(samplePeers, ", "))
					} else {
						msg = fmt.Sprintf("检测到 %d 条存量已建立长连接，需重启业务进程生效 (A-01)", estConns)
					}
				}
			}

			// 更新 BPF Map（覆盖全部多实例 PID）
			if m.objs != nil {
				tp := cros_probeTargetProc{
					SessionId:  sessionID,
					ProcessId:  spec.ProcessID,
					ListenPort: spec.ListenPort,
					Mode:       0, // RECORDING
				}
				for _, targetPID := range pids {
					if err := m.objs.TargetPidsMap.Put(targetPID, tp); err != nil {
						log.Printf("[eBPF] TargetPidsMap.Put (pid=%d) 失败: %v", targetPID, err)
					}

					// 存量入站 FD 预热：将 local_port == spec.ListenPort 的已建立入站 Socket 批量写入 ing_conn_map (F-08, ADR-11)
					if spec.ListenPort > 0 {
						inboundSocks, sErr := m.scanner.ScanProcessEstablishedSockets(targetPID)
						if sErr == nil {
							for _, isock := range inboundSocks {
								if isock.LocalPort == spec.ListenPort {
									pfd := cros_probePidFd{
										Pid: targetPID,
										Fd:  isock.FD,
									}
									conn := cros_probeConnTuple{
										SrcIp:   ipv4ToBPFBe32(net.ParseIP(isock.RemIP)),
										DstIp:   ipv4ToBPFBe32(net.ParseIP(isock.LocalIP)),
										SrcPort: htons(isock.RemPort),
										DstPort: htons(isock.LocalPort),
										ConnSeq: atomic.AddUint32(&m.connSeqGen, 1),
									}
									if pErr := m.objs.IngConnMap.Put(pfd, conn); pErr != nil {
										log.Printf("[eBPF] 预热入站连接 (pid=%d, fd=%d) 警告: %v", targetPID, isock.FD, pErr)
									} else {
										m.resolveAndEmitLocalPeerInfo(
											sessionID,
											spec.ProcessID,
											targetPID,
											net.ParseIP(isock.RemIP),
											isock.RemPort,
											net.ParseIP(isock.LocalIP),
											isock.LocalPort,
											conn.ConnSeq,
										)
									}
								}
							}
						}
					}
				}

				// 更新出站重定向参考规则 (downstream_rules_map)
				for _, ds := range spec.Downstreams {
					ipParsed := net.ParseIP(ds.IP)
					if ipParsed == nil {
						ipParsed = net.IPv4(127, 0, 0, 1)
					}
					key := cros_probeDsKey{
						ProcessId: spec.ProcessID,
						DstIp:     ipv4ToBPFBe32(ipParsed),
						DstPort:   htons(ds.Port),
					}
					target := cros_probeDsTarget{
						RedirectPort: htons(proxyPort),
						IsReplay:     0,
					}
					if err := m.objs.DownstreamRulesMap.Put(key, target); err != nil {
						log.Printf("[eBPF] DownstreamRulesMap.Put 失败: %v", err)
					}
				}
			}
		}

		var resolvedUIDPtr *uint32
		if diagPID > 0 && m.scanner != nil {
			if _, uid, hasUID := m.scanner.ReadProcessCommAndUID(diagPID); hasUID {
				uidCopy := uid
				resolvedUIDPtr = &uidCopy
			}
		}

		diag := agentproto.ProcessDiagStatus{
			ProcessID:          spec.ProcessID,
			Status:             status,
			ResolvedPID:        diagPID,
			ResolvedPIDs:       diagPIDs,
			ResolvedUID:        resolvedUIDPtr,
			ObservedListenIP:   obsListenIP,
			ObservedListenPort: obsListenPort,
			ObservedPorts:      obsPorts,
			EstablishedConns:   estConns,
			NeedReconnect:      needRec,
			Message:            msg,
		}
		diags = append(diags, diag)

		activeProcMap[spec.ProcessID] = &MonitoredProc{
			Spec:                 spec,
			CurrentPID:           pid,
			CurrentPIDs:          pids,
			EffectiveRootPath:    effectiveRoot,
			DiagStatus:           status,
			ObservedListenIP:     obsListenIP,
			ObservedListenPort:   obsListenPort,
			ObservedPorts:        obsPorts,
			LastReportedDriftSig: driftSignature(status, needRec, obsListenPort, obsPorts),
			PendingSync:          false,
			EstablishedConns:     estConns,
			NeedReconnect:        needRec,
		}
	}

	m.monitoredProcs = activeProcMap
	m.replayMode = false
	m.syncTargetCommsMapLocked(sessionID, 0)
	return diags, nil
}

// ArmStandby 预挂载并进入 ARMED 待命状态 (零大流量 Tracepoint 损耗)
func (m *Manager) ArmStandby(specs []agentproto.ProcessMonitorSpec) ([]agentproto.ProcessDiagStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	hasCaps, missing, detail := m.capChecker.CheckCapabilities()
	if !hasCaps {
		var diags []agentproto.ProcessDiagStatus
		for _, sp := range specs {
			diags = append(diags, agentproto.ProcessDiagStatus{
				ProcessID: sp.ProcessID,
				Status:    "CAP_DENIED",
				Message:   fmt.Sprintf("缺少特权: %s (%s)", strings.Join(missing, ", "), detail),
			})
		}
		return diags, errors.New("缺少必要的 eBPF 特权")
	}

	if !m.attached {
		if err := m.attachLocked(); err != nil {
			return nil, fmt.Errorf("挂载 eBPF 探针失败: %w", err)
		}
	}

	// 待命状态脱落大流量 Tracepoints，并置为 PASSTHROUGH 模式
	m.detachCaptureTracepointsLocked()
	m.resetAcceptedConns()
	m.clearReplayMQExemptPortsLocked()
	if m.egressProxy != nil {
		m.egressProxy.SetMode(ModePassthrough)
	}

	var diags []agentproto.ProcessDiagStatus
	activeProcMap := make(map[uint64]*MonitoredProc)

	proxyPort := uint16(0)
	if m.egressProxy != nil {
		proxyPort = m.egressProxy.ProxyPort()
	}
	hooksUnavailable := m.objs != nil && (!m.connect4Attached || !m.sockopsAttached)

	for _, spec := range specs {
		pid, pids, effectiveRoot, err := m.resolveTargetPIDsLocked(spec)
		status := "MONITORING"
		msg := ""
		estConns := 0
		needRec := false
		diagPID := pid
		diagPIDs := pids
		var obsListenIP string
		var obsListenPort uint16
		var obsPorts []uint16

		if err != nil || pid == 0 {
			if err == nil && pid == 0 {
				if driftPIDs, dIP, dPort, dPorts, drifted := m.detectPortDriftLocked(spec, effectiveRoot); drifted {
					status = "PORT_DRIFT"
					diagPID = driftPIDs[0]
					diagPIDs = driftPIDs
					obsListenIP = dIP
					obsListenPort = dPort
					obsPorts = dPorts
					msg = formatPortDriftMessage(spec.CmdPattern, driftPIDs, dPort, dPorts, spec.ListenPort)
				}
			}
			if status != "PORT_DRIFT" {
				status = "NOT_FOUND"
				if spec.ListenPort == 0 {
					msg = fmt.Sprintf("未在特征 [%s] 下检测到运行中的客户端进程", spec.CmdPattern)
				} else {
					msg = fmt.Sprintf("未在端口 %d 检测到符合特征的业务进程", spec.ListenPort)
				}
			}
		} else {
			if spec.IsPureMesh() {
				msg = "dophi_mesh 共享内存环进程就绪（按需 uprobe 旁路采集，无需 TCP 重连）"
			} else {
				csgPort := parsePortFromAddr(spec.CSGAddr)
				var samplePeers []string
				seenPeers := make(map[string]struct{})
				for _, targetPID := range pids {
					c, rec, peers, diagErr := m.scanner.DiagnoseEstablishedConnsDetail(targetPID, spec.Downstreams, spec.ListenPort, proxyPort, csgPort)
					if diagErr != nil {
						log.Printf("[eBPF] ArmStandby 诊断存量连接 (pid=%d) 警告: %v", targetPID, diagErr)
					}
					estConns += c
					if rec {
						needRec = true
					}
					for _, peer := range peers {
						if len(samplePeers) >= 3 {
							break
						}
						if _, ok := seenPeers[peer]; !ok {
							seenPeers[peer] = struct{}{}
							samplePeers = append(samplePeers, peer)
						}
					}
				}
				if hooksUnavailable {
					status = "ERROR"
					needRec = false
					msg = fmt.Sprintf("eBPF 出站劫持钩子未就绪 (connect4=%v, sock_ops=%v, cgroup=%s, fstype=%s, kernel=%s)，重启进程无法接管出站连接，请检查宿主机 cgroup v2 挂载与权限",
						m.connect4Attached, m.sockopsAttached, m.effectiveCgroupPath, m.cgroupFSType, m.kernelRelease)
				} else if needRec {
					if len(samplePeers) > 0 {
						msg = fmt.Sprintf("检测到 %d 条存量已建立长连接 [%s]，需重启业务进程生效 (A-01)", estConns, strings.Join(samplePeers, ", "))
					} else {
						msg = fmt.Sprintf("检测到 %d 条存量已建立长连接，需重启业务进程生效 (A-01)", estConns)
					}
				}
			}

			// 预设 BPF Map
			if m.objs != nil {
				tp := cros_probeTargetProc{
					SessionId:  0,
					ProcessId:  spec.ProcessID,
					ListenPort: spec.ListenPort,
					Mode:       0,
				}
				for _, targetPID := range pids {
					if err := m.objs.TargetPidsMap.Put(targetPID, tp); err != nil {
						log.Printf("[eBPF] ArmStandby TargetPidsMap.Put (pid=%d) 失败: %v", targetPID, err)
					}
				}

				for _, ds := range spec.Downstreams {
					ipParsed := net.ParseIP(ds.IP)
					if ipParsed == nil {
						ipParsed = net.IPv4(127, 0, 0, 1)
					}
					key := cros_probeDsKey{
						ProcessId: spec.ProcessID,
						DstIp:     ipv4ToBPFBe32(ipParsed),
						DstPort:   htons(ds.Port),
					}
					target := cros_probeDsTarget{
						RedirectPort: htons(proxyPort),
						IsReplay:     0,
					}
					if err := m.objs.DownstreamRulesMap.Put(key, target); err != nil {
						log.Printf("[eBPF] ArmStandby DownstreamRulesMap.Put 失败: %v", err)
					}
				}
			}
		}

		var resolvedUIDPtr *uint32
		if diagPID > 0 && m.scanner != nil {
			if _, uid, hasUID := m.scanner.ReadProcessCommAndUID(diagPID); hasUID {
				uidCopy := uid
				resolvedUIDPtr = &uidCopy
			}
		}

		diag := agentproto.ProcessDiagStatus{
			ProcessID:          spec.ProcessID,
			Status:             status,
			ResolvedPID:        diagPID,
			ResolvedPIDs:       diagPIDs,
			ResolvedUID:        resolvedUIDPtr,
			ObservedListenIP:   obsListenIP,
			ObservedListenPort: obsListenPort,
			ObservedPorts:      obsPorts,
			EstablishedConns:   estConns,
			NeedReconnect:      needRec,
			Message:            msg,
		}
		diags = append(diags, diag)

		activeProcMap[spec.ProcessID] = &MonitoredProc{
			Spec:                 spec,
			CurrentPID:           pid,
			CurrentPIDs:          pids,
			EffectiveRootPath:    effectiveRoot,
			DiagStatus:           status,
			ObservedListenIP:     obsListenIP,
			ObservedListenPort:   obsListenPort,
			ObservedPorts:        obsPorts,
			LastReportedDriftSig: driftSignature(status, needRec, obsListenPort, obsPorts),
			PendingSync:          false,
			EstablishedConns:     estConns,
			NeedReconnect:        needRec,
		}
	}

	m.monitoredProcs = activeProcMap
	m.replayMode = false
	m.syncTargetCommsMapLocked(0, 0)
	return diags, nil
}

// StopCapture 平滑停止录制：排空在途数据并解绑大流量 Tracepoint，但保留长连接与待命状态
func (m *Manager) StopCapture() {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.egressProxy != nil {
		m.egressProxy.DrainAndSetPassthrough(200 * time.Millisecond)
	}
	m.detachCaptureTracepointsLocked()
	m.resetAcceptedConns()
	m.sessionID = 0
	m.replayMode = false
	m.clearReplayMQExemptPortsLocked()

	// 恢复 BPF Map 中目标进程模式为 MODE_RECORDING (0)
	if m.objs != nil {
		for _, proc := range m.monitoredProcs {
			for _, pid := range proc.effectivePIDs() {
				tp := cros_probeTargetProc{
					SessionId:  0,
					ProcessId:  proc.Spec.ProcessID,
					ListenPort: proc.Spec.ListenPort,
					Mode:       0, // RECORDING / PASSTHROUGH
				}
				if err := m.objs.TargetPidsMap.Put(pid, tp); err != nil {
					log.Printf("[eBPF] StopCapture TargetPidsMap.Put (pid=%d) 警告: %v", pid, err)
				}
			}
		}
		m.syncTargetCommsMapLocked(0, 0)
	}
}

// SetReplayMock 设置回放 Mock 拦截模式
func (m *Manager) SetReplayMock(taskID uint64, matcher *replay.ScopedMockMatcher, mockEndpoints []agentproto.DownstreamEndpoint) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.detachCaptureTracepointsLocked()
	if m.egressProxy != nil {
		m.egressProxy.SetMockMatcher(matcher, mockEndpoints)
		m.egressProxy.SetMode(ModeReplayMock)
	}
	m.replayMode = true

	// 更新 BPF Map 中纳管目标进程为 MODE_REPLAY (1)
	if m.objs != nil {
		for _, proc := range m.monitoredProcs {
			for _, pid := range proc.effectivePIDs() {
				tp := cros_probeTargetProc{
					SessionId:  taskID,
					ProcessId:  proc.Spec.ProcessID,
					ListenPort: proc.Spec.ListenPort,
					Mode:       1, // MODE_REPLAY
				}
				if err := m.objs.TargetPidsMap.Put(pid, tp); err != nil {
					log.Printf("[eBPF] SetReplayMock TargetPidsMap.Put (pid=%d) 警告: %v", pid, err)
				}
			}
		}
		m.syncTargetCommsMapLocked(taskID, 1)
	}
}

// ResetPassthrough 退出回放模式，清空 Mock 匹配器并恢复 BPF 与 EgressProxy 为待命透传状态
func (m *Manager) ResetPassthrough() {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.detachCaptureTracepointsLocked()
	m.resetAcceptedConns()
	if m.egressProxy != nil {
		m.egressProxy.ExitReplayMock()
	}
	m.sessionID = 0
	m.replayMode = false
	m.clearReplayMQExemptPortsLocked()

	if m.objs != nil {
		for _, proc := range m.monitoredProcs {
			for _, pid := range proc.effectivePIDs() {
				tp := cros_probeTargetProc{
					SessionId:  0,
					ProcessId:  proc.Spec.ProcessID,
					ListenPort: proc.Spec.ListenPort,
					Mode:       0,
				}
				if err := m.objs.TargetPidsMap.Put(pid, tp); err != nil {
					log.Printf("[eBPF] ResetPassthrough TargetPidsMap.Put (pid=%d) 警告: %v", pid, err)
				}
			}
		}
		m.syncTargetCommsMapLocked(0, 0)
	}
}

// EgressProxy 返回出站代理实例
func (m *Manager) EgressProxy() *EgressProxy {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.egressProxy
}

// HasCapabilities 返回当前运行进程是否具备 eBPF 挂载所需内核能力
func (m *Manager) HasCapabilities() bool {
	if m == nil || m.capChecker == nil {
		return false
	}
	ok, _, _ := m.capChecker.CheckCapabilities()
	return ok
}

// IsProcessArmed 判断指定进程是否已完成 ArmStandby 预挂载且探针处于挂载状态 (D5-2)
func (m *Manager) IsProcessArmed(processID uint64) bool {
	if m == nil || processID == 0 {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.attached {
		return false
	}
	_, ok := m.monitoredProcs[processID]
	return ok
}

// SeedArmedProcessForTest 仅用于包内/同仓库单测在无内核 CAP_BPF 环境下预设 EgressProxy 与已托管 PID 映射
func (m *Manager) SeedArmedProcessForTest(spec agentproto.ProcessMonitorSpec, pids []uint32) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.egressProxy == nil {
		proxy, err := NewEgressProxy(nil, m.cfg.FrameSink)
		if err != nil {
			return err
		}
		m.egressProxy = proxy
	}
	m.attached = true
	if m.monitoredProcs == nil {
		m.monitoredProcs = make(map[uint64]*MonitoredProc)
	}
	primary := uint32(0)
	if len(pids) > 0 {
		primary = pids[0]
	}
	m.monitoredProcs[spec.ProcessID] = &MonitoredProc{
		Spec:        spec,
		CurrentPID:  primary,
		CurrentPIDs: append([]uint32(nil), pids...),
		DiagStatus:  "MONITORING",
	}
	return nil
}

// IsPIDArmed 校验目标 OS PID 是否已实际纳入当前 eBPF target_pids_map 托管集合 (ADR-37 D4 防外泄门禁)
// 先核验 processID 下的受控 PID（或同机已挂载的受控进程集合），若内核 BPF Map 已加载则二次 Lookup target_pids_map。
func (m *Manager) IsPIDArmed(processID uint64, pid uint32) bool {
	if m == nil || pid == 0 {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.attached {
		return false
	}

	inManagedSet := false
	if proc, ok := m.monitoredProcs[processID]; ok && proc != nil {
		for _, p := range proc.effectivePIDs() {
			if p == pid {
				inManagedSet = true
				break
			}
		}
	}
	if !inManagedSet {
		for _, proc := range m.monitoredProcs {
			if proc == nil {
				continue
			}
			for _, p := range proc.effectivePIDs() {
				if p == pid {
					inManagedSet = true
					break
				}
			}
			if inManagedSet {
				break
			}
		}
	}
	if !inManagedSet {
		return false
	}
	if m.objs != nil && m.objs.TargetPidsMap != nil {
		var tp cros_probeTargetProc
		if err := m.objs.TargetPidsMap.Lookup(pid, &tp); err != nil {
			return false
		}
	}
	return true
}

// MonitoredProcs 返回当前监控进程快照
func (m *Manager) MonitoredProcs() map[uint64]*MonitoredProc {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make(map[uint64]*MonitoredProc, len(m.monitoredProcs))
	for k, v := range m.monitoredProcs {
		cp[k] = v
	}
	return cp
}

// RemoveProcessMonitor 单独移除指定进程的监控
func (m *Manager) RemoveProcessMonitor(sessionID, processID uint64) (remaining int, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.sessionID != sessionID || m.replayMode {
		return len(m.monitoredProcs), fmt.Errorf("录制租约已变化")
	}
	proc, ok := m.monitoredProcs[processID]
	if !ok {
		return len(m.monitoredProcs), nil
	}

	// 从 BPF Map 移除该进程全部 PID 实例
	if m.objs != nil {
		for _, pid := range proc.effectivePIDs() {
			if err := m.objs.TargetPidsMap.Delete(pid); err != nil {
				log.Printf("[eBPF] TargetPidsMap.Delete (pid=%d) 警告: %v", pid, err)
			}
		}
		for _, ds := range proc.Spec.Downstreams {
			ipParsed := net.ParseIP(ds.IP)
			if ipParsed == nil {
				ipParsed = net.IPv4(127, 0, 0, 1)
			}
			key := cros_probeDsKey{
				ProcessId: processID,
				DstIp:     ipv4ToBPFBe32(ipParsed),
				DstPort:   htons(ds.Port),
			}
			if err := m.objs.DownstreamRulesMap.Delete(key); err != nil {
				log.Printf("[eBPF] DownstreamRulesMap.Delete 警告: %v", err)
			}
		}
	}

	delete(m.monitoredProcs, processID)
	remaining = len(m.monitoredProcs)

	// 若已无任何监控目标，自动卸载探针
	if remaining == 0 {
		m.purgeLocked()
	} else {
		mode := uint8(0)
		if m.replayMode {
			mode = 1
		}
		m.syncTargetCommsMapLocked(m.sessionID, mode)
	}

	return remaining, nil
}

func (m *Manager) syncTargetCommsMapLocked(sessionID uint64, mode uint8) {
	if m == nil || m.objs == nil || m.objs.TargetCommsMap == nil || m.scanner == nil {
		return
	}

	procIDs := make([]uint64, 0, len(m.monitoredProcs))
	for pid := range m.monitoredProcs {
		procIDs = append(procIDs, pid)
	}
	sort.Slice(procIDs, func(i, j int) bool { return procIDs[i] < procIDs[j] })

	desired := make(map[cros_probeTargetCommKey]cros_probeTargetProc, len(procIDs))
	for _, procID := range procIDs {
		proc := m.monitoredProcs[procID]
		if proc == nil {
			continue
		}
		comm, uid, ok := m.scanner.InferCommAndUIDForSpec(proc.effectivePIDs(), proc.Spec, proc.EffectiveRootPath)
		if !ok {
			proc.CommKey = nil
			continue
		}
		ckey := makeTargetCommKey(comm, uid)
		proc.CommKey = &ckey
		tp := cros_probeTargetProc{
			SessionId:  sessionID,
			ProcessId:  proc.Spec.ProcessID,
			ListenPort: proc.Spec.ListenPort,
			Mode:       mode,
		}
		if existing, dup := desired[ckey]; dup {
			log.Printf("[eBPF] target_comms_map 键冲突 (%s): ProcessID %d 与 %d 共享相同 comm/uid，保留 ProcessID=%d",
				commKeyString(ckey), existing.ProcessId, proc.Spec.ProcessID, existing.ProcessId)
			continue
		}
		desired[ckey] = tp
	}

	var staleKeys []cros_probeTargetCommKey
	var k cros_probeTargetCommKey
	var v cros_probeTargetProc
	iter := m.objs.TargetCommsMap.Iterate()
	for iter.Next(&k, &v) {
		if _, keep := desired[k]; !keep {
			staleKeys = append(staleKeys, k)
		}
	}
	for _, sk := range staleKeys {
		if err := m.objs.TargetCommsMap.Delete(sk); err != nil {
			log.Printf("[eBPF] TargetCommsMap.Delete (%s) 警告: %v", commKeyString(sk), err)
		}
	}

	for dk, dv := range desired {
		if err := m.objs.TargetCommsMap.Put(dk, dv); err != nil {
			log.Printf("[eBPF] TargetCommsMap.Put (%s, proc=%d) 警告: %v", commKeyString(dk), dv.ProcessId, err)
		}
	}
}

func (m *Manager) cleanupStaleAutoEnrolledPIDsLocked() {
	if m == nil || m.objs == nil || m.objs.TargetPidsMap == nil || m.scanner == nil {
		return
	}
	activePIDs := make(map[uint32]bool)
	for _, proc := range m.monitoredProcs {
		if proc == nil {
			continue
		}
		for _, pid := range proc.effectivePIDs() {
			activePIDs[pid] = true
		}
	}

	var stalePIDs []uint32
	var pid uint32
	var tp cros_probeTargetProc
	iter := m.objs.TargetPidsMap.Iterate()
	for iter.Next(&pid, &tp) {
		if activePIDs[pid] {
			continue
		}
		if !m.scanner.PIDExists(pid) {
			stalePIDs = append(stalePIDs, pid)
			continue
		}
		proc, ok := m.monitoredProcs[tp.ProcessId]
		if !ok || proc == nil || !m.scanner.PIDMatchesCmdAndRoot(pid, proc.Spec.CmdPattern, proc.EffectiveRootPath) {
			stalePIDs = append(stalePIDs, pid)
		}
	}
	for _, spid := range stalePIDs {
		if err := m.objs.TargetPidsMap.Delete(spid); err != nil {
			log.Printf("[eBPF] TargetPidsMap 清理孤儿 PID=%d 警告: %v", spid, err)
		}
	}
}

// PurgeAllMonitors 彻底卸载全部探针、清空 Maps、关闭本地代理 (零内核残留)
func (m *Manager) PurgeAllMonitors() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.purgeLocked()
}

func (m *Manager) purgeLocked() {
	if m.watcherStop != nil {
		close(m.watcherStop)
		m.watcherStop = nil
	}
	m.detachCaptureTracepointsLocked()
	m.resetAcceptedConns()
	m.clearReplayMQExemptPortsLocked()

	// 1. 关闭 RingBuf Reader
	if m.ringbufReader != nil {
		_ = m.ringbufReader.Close()
		m.ringbufReader = nil
	}

	// 2. 脱落所有 bpf_link (内核零残留)
	linkCount := len(m.links)
	for _, l := range m.links {
		_ = l.Close()
	}
	m.links = nil
	if linkCount > 0 {
		log.Printf("[eBPF] 探针卸载完成，已清理 %d 个常驻内核链接 (内核零残留)", linkCount)
	}

	// 3. 关闭 eBPF Maps & Programs
	if m.objs != nil {
		_ = m.objs.Close()
		m.objs = nil
	}

	// 4. 关闭出站代理
	if m.egressProxy != nil {
		_ = m.egressProxy.Close()
		m.egressProxy = nil
	}

	m.monitoredProcs = make(map[uint64]*MonitoredProc)
	m.attached = false
	m.connect4Attached = false
	m.sockopsAttached = false
	m.replayMode = false
	m.sessionID = 0
}

func (m *Manager) lookupNatTuple(clientIP net.IP, clientPort uint16) (uint64, uint32, net.IP, uint16, bool) {
	m.mu.Lock()
	objs := m.objs
	delays := m.natRetryDelays
	m.mu.Unlock()

	if objs == nil {
		return 0, 0, nil, 0, false
	}
	if delays == nil {
		delays = defaultNatRetryDelays
	}

	return lookupNatWithRetry(clientIP, clientPort, delays, func(ip net.IP, port uint16) (uint64, uint32, net.IP, uint16, bool) {
		addr := cros_probeClientAddr{
			Ip:   ipv4ToBPFBe32(ip),
			Port: port,
		}
		var od cros_probeOrigDst
		if err := objs.NatTupleMap.Lookup(addr, &od); err == nil {
			origIP := bpfBe32ToIPv4(od.OrigIp)
			origPort := ntohs(od.OrigPort)
			return od.ProcessId, od.Pid, origIP, origPort, true
		}
		return 0, 0, nil, 0, false
	})
}

func (m *Manager) diagnoseNatMiss(clientIP net.IP, clientPort uint16) string {
	m.mu.Lock()
	objs := m.objs
	connect4OK := m.connect4Attached
	sockopsOK := m.sockopsAttached
	cgroupPath := m.effectiveCgroupPath
	if cgroupPath == "" {
		cgroupPath = m.cfg.CgroupPath
	}
	cgroupFS := m.cgroupFSType
	kernelRel := m.kernelRelease
	targetProcs := len(m.monitoredProcs)
	m.mu.Unlock()

	if objs == nil {
		return fmt.Sprintf("diag[reason=ebpf_objs_nil connect4=%v sockops=%v cgroup=%s(%s) kernel=%s targetProcs=%d]",
			connect4OK, sockopsOK, cgroupPath, cgroupFS, kernelRel, targetProcs)
	}

	var bypassedSelf, redirected int64
	var values []uint64
	if err := objs.EbpfStatsMap.Lookup(uint32(0), &values); err == nil {
		for _, v := range values {
			bypassedSelf += int64(v)
		}
	}
	values = nil
	if err := objs.EbpfStatsMap.Lookup(uint32(2), &values); err == nil {
		for _, v := range values {
			redirected += int64(v)
		}
	}

	primaryIP := natLookupCandidateIPs(clientIP)[0]
	var odCheck cros_probeOrigDst
	lookupErrStr := "nil"
	if err := objs.NatTupleMap.Lookup(cros_probeClientAddr{
		Ip:   ipv4ToBPFBe32(primaryIP),
		Port: clientPort,
	}, &odCheck); err != nil {
		lookupErrStr = err.Error()
	}

	const maxScan = 512
	natCount := 0
	natCapped := false
	swappedClientPort := htons(clientPort)
	var samePortDiffIP []string
	var swappedPort []string
	var natSamples []string

	var natKey cros_probeClientAddr
	var natVal cros_probeOrigDst
	natIter := objs.NatTupleMap.Iterate()
	for natIter.Next(&natKey, &natVal) {
		natCount++
		kIP := bpfBe32ToIPv4(natKey.Ip)
		dIP := bpfBe32ToIPv4(natVal.OrigIp)
		dPort := ntohs(natVal.OrigPort)
		if natKey.Port == clientPort && !kIP.Equal(primaryIP) && len(samePortDiffIP) < 3 {
			samePortDiffIP = append(samePortDiffIP, fmt.Sprintf("%s:%d->pid=%d dst=%s:%d", kIP, natKey.Port, natVal.Pid, dIP, dPort))
		}
		if natKey.Port == swappedClientPort && swappedClientPort != clientPort && len(swappedPort) < 3 {
			swappedPort = append(swappedPort, fmt.Sprintf("%s:%d(be)->pid=%d dst=%s:%d", kIP, natKey.Port, natVal.Pid, dIP, dPort))
		}
		if len(natSamples) < 2 {
			natSamples = append(natSamples, fmt.Sprintf("%s:%d->pid=%d dst=%s:%d", kIP, natKey.Port, natVal.Pid, dIP, dPort))
		}
		if natCount >= maxScan {
			natCapped = true
			break
		}
	}
	natCountStr := strconv.Itoa(natCount)
	if natCapped {
		natCountStr = fmt.Sprintf("%d+", maxScan)
	}

	cookieCount := 0
	cookieCapped := false
	var cookieSamples []string
	var ck uint64
	var cv cros_probeOrigDst
	cookieIter := objs.CookieOrigDstMap.Iterate()
	for cookieIter.Next(&ck, &cv) {
		cookieCount++
		if len(cookieSamples) < 2 {
			cookieSamples = append(cookieSamples, fmt.Sprintf("pid=%d->%s:%d", cv.Pid, bpfBe32ToIPv4(cv.OrigIp), ntohs(cv.OrigPort)))
		}
		if cookieCount >= maxScan {
			cookieCapped = true
			break
		}
	}
	cookieCountStr := strconv.Itoa(cookieCount)
	if cookieCapped {
		cookieCountStr = fmt.Sprintf("%d+", maxScan)
	}

	return fmt.Sprintf(
		"diag[kernel=%s cgroup=%s(%s) connect4=%v sockops=%v targetProcs=%d redirected=%d bypassedSelf=%d lookupErr=%q natMap=%s cookieMap=%s samePortDiffIP=%q swappedPort=%q natSamples=[%s] cookieSamples=[%s]]",
		kernelRel, cgroupPath, cgroupFS, connect4OK, sockopsOK, targetProcs, redirected, bypassedSelf,
		lookupErrStr, natCountStr, cookieCountStr,
		strings.Join(samePortDiffIP, ";"), strings.Join(swappedPort, ";"),
		strings.Join(natSamples, ";"), strings.Join(cookieSamples, ";"),
	)
}

func parseLeadingUint32(s string) (uint32, bool) {
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	v, err := strconv.ParseUint(s[:end], 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(v), true
}

func parseKernelVersionCode(release string) (uint32, error) {
	trimmed := strings.TrimSpace(release)
	segments := strings.SplitN(trimmed, ".", 3)
	if len(segments) < 2 {
		return 0, fmt.Errorf("无法解析内核版本号: %q", trimmed)
	}
	major, okMajor := parseLeadingUint32(segments[0])
	minor, okMinor := parseLeadingUint32(segments[1])
	if !okMajor || !okMinor || major == 0 {
		return 0, fmt.Errorf("无法解析内核版本号: %q", trimmed)
	}
	var patch uint32
	if len(segments) >= 3 {
		if p, ok := parseLeadingUint32(segments[2]); ok {
			patch = p
		}
	}
	if patch > 255 {
		patch = 255
	}
	kv := uint32(uint8(major))<<16 | uint32(uint8(minor))<<8 | uint32(uint8(patch))
	if kv == 0 {
		return 0, fmt.Errorf("解析出无效零值内核版本号: %q", trimmed)
	}
	return kv, nil
}

// prefillKprobeKernelVersion 为 spec 中 KernelVersion 为空(0)或 magic 值
// (0xFFFFFFFE, cilium internal.MagicKernelVersion)的 Kprobe 程序预填内核版本号,
// 使 cilium/ebpf 跳过 vDSO/auxv 与 /proc/self/mem 探测。
func prefillKprobeKernelVersion(spec *ebpf.CollectionSpec) error {
	const magicKernelVersion = 0xFFFFFFFE
	need := false
	for _, p := range spec.Programs {
		if p.Type == ebpf.Kprobe && (p.KernelVersion == 0 || p.KernelVersion == magicKernelVersion) {
			need = true
			break
		}
	}
	if !need {
		return nil
	}
	data, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return fmt.Errorf("读取 /proc/sys/kernel/osrelease 失败: %w", err)
	}
	kernelVersion, err := parseKernelVersionCode(string(data))
	if err != nil {
		return err
	}
	for _, p := range spec.Programs {
		if p.Type == ebpf.Kprobe && (p.KernelVersion == 0 || p.KernelVersion == magicKernelVersion) {
			p.KernelVersion = kernelVersion
		}
	}
	return nil
}

func (m *Manager) attachLocked() error {
	// 启动出站透明代理
	proxy, err := NewEgressProxy(
		func(clientPort uint16) (uint64, uint32, net.IP, uint16, bool) {
			return m.lookupNatTuple(net.IPv4(127, 0, 0, 1), clientPort)
		},
		m.cfg.FrameSink,
	)
	if err != nil {
		return fmt.Errorf("启动 EgressProxy 失败: %w", err)
	}
	proxy.SetNatAddrLookup(m.lookupNatTuple)
	proxy.SetNatMissDiag(m.diagnoseNatMiss)
	proxy.SetVerbose(m.cfg.Verbose)
	m.egressProxy = proxy

	// 加载 BPF 对象（先取 spec 预填 Kprobe 内核版本，绕过 setcap 下 vDSO/auxv 与 /proc/self/mem 受限问题）
	spec, err := loadCros_probe()
	if err != nil {
		_ = proxy.Close()
		m.egressProxy = nil
		return fmt.Errorf("loadCros_probe spec 失败: %w", err)
	}
	if err := prefillKprobeKernelVersion(spec); err != nil {
		_ = proxy.Close()
		m.egressProxy = nil
		return fmt.Errorf("预填内核版本失败: %w", err)
	}
	objs := &cros_probeObjects{}
	if err := spec.LoadAndAssign(objs, nil); err != nil {
		_ = proxy.Close()
		m.egressProxy = nil
		return fmt.Errorf("loadCros_probeObjects 失败: %w", err)
	}
	m.objs = objs

	// 配置 agent_cfg_map
	cfg := cros_probeAgentCfg{
		AgentPid:  m.cfg.AgentPID,
		ProxyPort: htons(proxy.ProxyPort()),
		MockPort:  htons(m.mockPort),
	}
	if err := objs.AgentCfgMap.Put(uint32(0), cfg); err != nil {
		_ = proxy.Close()
		m.egressProxy = nil
		_ = objs.Close()
		m.objs = nil
		return fmt.Errorf("配置 agent_cfg_map 失败: %w", err)
	}

	// K2: 若调用者在 attachLocked 前已缓存 MQ 豁免端口，objs 加载后回填至 mq_exempt_ports_map
	if len(m.replayMQExemptPorts) > 0 && objs.MqExemptPortsMap != nil {
		for p := range m.replayMQExemptPorts {
			if p == 0 {
				continue
			}
			if err := objs.MqExemptPortsMap.Put(htons(p), uint8(1)); err != nil {
				_ = proxy.Close()
				m.egressProxy = nil
				_ = objs.Close()
				m.objs = nil
				return fmt.Errorf("回填 mq_exempt_ports_map (port=%d) 失败: %w", p, err)
			}
		}
	}

	cgroupPath := m.effectiveCgroupPath
	if cgroupPath == "" {
		cgroupPath = m.cfg.CgroupPath
	}

	// 挂载 ARMED 待命常驻钩子 (connect4, sock_ops, sched_process_exec)，零读写 tracepoint 损耗
	var links []link.Link
	cgroupLink, err := link.AttachCgroup(link.CgroupOptions{
		Path:    cgroupPath,
		Attach:  ebpf.AttachCGroupInet4Connect,
		Program: objs.CrosConnect4,
	})
	if err != nil {
		log.Printf("[eBPF] AttachCgroup connect4 警告: %v (cgroup=%s, fstype=%s)", err, cgroupPath, m.cgroupFSType)
	}

	sockopsLink, err := link.AttachCgroup(link.CgroupOptions{
		Path:    cgroupPath,
		Attach:  ebpf.AttachCGroupSockOps,
		Program: objs.CrosSockOps,
	})
	if err != nil {
		log.Printf("[eBPF] AttachCgroup sock_ops 警告: %v (cgroup=%s, fstype=%s)", err, cgroupPath, m.cgroupFSType)
	}

	// 安全回滚：严禁在 sock_ops 失败时保留 connect4，否则出站连接将被劫持但无 NAT 记录导致业务断连
	if cgroupLink != nil && sockopsLink == nil {
		_ = cgroupLink.Close()
		cgroupLink = nil
		log.Printf("[eBPF] [⚠️ 安全回滚] cros_sock_ops 挂载失败，已同步撤销 cros_connect4 防止出站 TCP 连接因 NAT 失配被中断 (Cgroup: %s, fstype: %s, kernel: %s)",
			cgroupPath, m.cgroupFSType, m.kernelRelease)
	}
	if cgroupLink != nil {
		links = append(links, cgroupLink)
	}
	if sockopsLink != nil {
		links = append(links, sockopsLink)
	}
	m.connect4Attached = cgroupLink != nil
	m.sockopsAttached = sockopsLink != nil

	// 挂载 sched_process_exec
	tpSchedExec, err := link.Tracepoint("sched", "sched_process_exec", objs.CrosSchedExec, nil)
	if err == nil {
		links = append(links, tpSchedExec)
	} else if errors.Is(err, os.ErrPermission) || strings.Contains(strings.ToLower(err.Error()), "permission denied") {
		log.Printf("[eBPF] Tracepoint sched_process_exec 警告: %v (tracefs 不可读，sched_process_exec 已退化为 2s 巡检且 TCP 入站采集不可用，请以 sudo 启动或补充 cap_dac_read_search)", err)
	} else {
		log.Printf("[eBPF] Tracepoint sched_process_exec 警告: %v", err)
	}

	m.links = links
	log.Printf("[eBPF] 探针待命状态就绪 (ARMED)，已挂载 %d/3 个常驻内核钩子 (Cgroup: %s, fstype: %s, kernel: %s):",
		len(links), cgroupPath, m.cgroupFSType, m.kernelRelease)
	if cgroupLink != nil {
		log.Printf("[eBPF]   ├── [✓] [cgroup/connect4] cros_connect4 -> 出站连接劫持与 NAT 转发 (EgressProxy 端口: %d)", proxy.ProxyPort())
	} else {
		log.Printf("[eBPF]   ├── [✗] [cgroup/connect4] cros_connect4 -> 挂载失败")
	}
	if sockopsLink != nil {
		log.Printf("[eBPF]   ├── [✓] [cgroup/sock_ops] cros_sock_ops -> TCP 握手与连接元数据跟踪 (Socket Cookie)")
	} else {
		log.Printf("[eBPF]   ├── [✗] [cgroup/sock_ops] cros_sock_ops -> 挂载失败")
	}
	if tpSchedExec != nil {
		log.Printf("[eBPF]   └── [✓] [sched:sched_process_exec] cros_sched_exec -> 进程生命周期与重启感知 (PID 动态对账)")
	} else {
		log.Printf("[eBPF]   └── [✗] [sched:sched_process_exec] cros_sched_exec -> 挂载失败")
	}

	// 启动 RingBuf Reader
	rb, err := ringbuf.NewReader(objs.IngRingbuf)
	if err == nil {
		m.ringbufReader = rb
		m.startRingbufConsumer(rb)
		log.Printf("[eBPF] 环形事件缓冲 (RingBuf) 消费协程与 2s 进程巡检协程已启动")
	}

	m.attached = true

	// 启动后台 2s 巡检协程
	watcherStop := make(chan struct{})
	m.watcherStop = watcherStop
	go m.backgroundProcessWatcher(watcherStop)

	return nil
}

type tpAttachSpec struct {
	group     string
	name      string
	prog      *ebpf.Program
	required  bool
	acceptAlt bool
}

// attachCaptureTracepointsLocked 录制阶段动态挂载大流量读写 Tracepoint。
// read/write/recvfrom/sendto (enter+exit) 与 sys_enter_close 全部为必选集；
// sys_exit_accept4 与 sys_exit_accept 至少须成功其一（兼容 arm64 无 legacy accept）。
// 任一必选条件未满足时关闭全部已挂载 link 并清空 m.rwLinks 后返回 error，防止残缺缓存与 FD 泄漏。
func (m *Manager) attachCaptureTracepointsLocked() error {
	if (m.objs == nil && m.attachTracepointFn == nil) || len(m.rwLinks) > 0 {
		return nil
	}
	var (
		pEnterRead     *ebpf.Program
		pExitRead      *ebpf.Program
		pEnterWrite    *ebpf.Program
		pExitWrite     *ebpf.Program
		pEnterRecvfrom *ebpf.Program
		pExitRecvfrom  *ebpf.Program
		pEnterSendto   *ebpf.Program
		pExitSendto    *ebpf.Program
		pExitAccept4   *ebpf.Program
		pExitAccept    *ebpf.Program
		pEnterClose    *ebpf.Program
	)
	if m.objs != nil {
		pEnterRead = m.objs.TraceSysEnterRead
		pExitRead = m.objs.TraceSysExitRead
		pEnterWrite = m.objs.TraceSysEnterWrite
		pExitWrite = m.objs.TraceSysExitWrite
		pEnterRecvfrom = m.objs.TraceSysEnterRecvfrom
		pExitRecvfrom = m.objs.TraceSysExitRecvfrom
		pEnterSendto = m.objs.TraceSysEnterSendto
		pExitSendto = m.objs.TraceSysExitSendto
		pExitAccept4 = m.objs.TraceSysExitAccept4
		pExitAccept = m.objs.TraceSysExitAccept
		pEnterClose = m.objs.TraceSysEnterClose
	}
	specs := []tpAttachSpec{
		{group: "syscalls", name: "sys_enter_read", prog: pEnterRead, required: true},
		{group: "syscalls", name: "sys_exit_read", prog: pExitRead, required: true},
		{group: "syscalls", name: "sys_enter_write", prog: pEnterWrite, required: true},
		{group: "syscalls", name: "sys_exit_write", prog: pExitWrite, required: true},
		{group: "syscalls", name: "sys_enter_recvfrom", prog: pEnterRecvfrom, required: true},
		{group: "syscalls", name: "sys_exit_recvfrom", prog: pExitRecvfrom, required: true},
		{group: "syscalls", name: "sys_enter_sendto", prog: pEnterSendto, required: true},
		{group: "syscalls", name: "sys_exit_sendto", prog: pExitSendto, required: true},
		{group: "syscalls", name: "sys_exit_accept4", prog: pExitAccept4, acceptAlt: true},
		{group: "syscalls", name: "sys_exit_accept", prog: pExitAccept, acceptAlt: true},
		{group: "syscalls", name: "sys_enter_close", prog: pEnterClose, required: true},
	}
	return m.attachTracepointSpecsLocked(specs)
}

func (m *Manager) attachTracepointSpecsLocked(specs []tpAttachSpec) error {
	if len(m.rwLinks) > 0 {
		return nil
	}
	attachFn := m.attachTracepointFn
	if attachFn == nil {
		attachFn = func(group, name string, prog *ebpf.Program) (io.Closer, error) {
			return link.Tracepoint(group, name, prog, nil)
		}
	}

	var rwLinks []io.Closer
	var reqErrs []string
	var acceptErrs []string
	acceptCount := 0
	acceptTotal := 0

	for _, sp := range specs {
		if sp.acceptAlt {
			acceptTotal++
		}
		l, err := attachFn(sp.group, sp.name, sp.prog)
		if err == nil {
			if l != nil {
				rwLinks = append(rwLinks, l)
			}
			if sp.acceptAlt {
				acceptCount++
			}
			continue
		}
		log.Printf("[eBPF] Tracepoint %s/%s 挂载失败: %v", sp.group, sp.name, err)
		if sp.required {
			reqErrs = append(reqErrs, fmt.Sprintf("%s/%s: %v", sp.group, sp.name, err))
		} else if sp.acceptAlt {
			acceptErrs = append(acceptErrs, fmt.Sprintf("%s/%s: %v", sp.group, sp.name, err))
		}
	}

	if acceptTotal > 0 && acceptCount == 0 {
		reqErrs = append(reqErrs, fmt.Sprintf("accept 组至少需挂载一个 (%s)", strings.Join(acceptErrs, "; ")))
	}

	if len(reqErrs) > 0 {
		for _, l := range rwLinks {
			_ = l.Close()
		}
		m.rwLinks = nil
		return fmt.Errorf("入站关键 tracepoint 挂载失败 (%d/%d 成功): %s", len(rwLinks), len(specs), strings.Join(reqErrs, "; "))
	}

	m.rwLinks = rwLinks
	log.Printf("[eBPF] 录制阶段动态挂载 %d 个读写 tracepoints (read/write/recvfrom/sendto/accept4/accept/close)", len(rwLinks))
	return nil
}

// detachCaptureTracepointsLocked 停录阶段立即卸载大流量读写 Tracepoint (恢复 0 CPU 损耗)
func (m *Manager) detachCaptureTracepointsLocked() {
	if len(m.rwLinks) == 0 {
		return
	}
	count := len(m.rwLinks)
	for _, l := range m.rwLinks {
		_ = l.Close()
	}
	m.rwLinks = nil
	log.Printf("[eBPF] 停录完成，已卸载 %d 个动态读写 tracepoints，恢复 ARMED 零损耗待命状态", count)
}

func (m *Manager) backgroundProcessWatcher(stopCh <-chan struct{}) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			m.checkProcessesRestart()
		}
	}
}

func samePIDSet(a, b []uint32) bool {
	if len(a) != len(b) {
		return false
	}
	setA := make(map[uint32]struct{}, len(a))
	for _, v := range a {
		setA[v] = struct{}{}
	}
	for _, v := range b {
		if _, ok := setA[v]; !ok {
			return false
		}
	}
	return true
}

func (m *Manager) checkProcessesRestart() {
	type pidChange struct {
		processID uint64
		pids      []uint32
	}

	m.mu.Lock()
	if !m.attached {
		m.mu.Unlock()
		return
	}
	sessionID := m.sessionID
	mode := uint8(0)
	if m.replayMode {
		mode = 1
	}
	proxyPort := uint16(0)
	if m.egressProxy != nil {
		proxyPort = m.egressProxy.ProxyPort()
	}
	hooksUnavailable := m.objs != nil && (!m.connect4Attached || !m.sockopsAttached)
	anyPIDChanged := false
	var eventsToEmit [][]byte
	var changesToNotify []pidChange

	for _, proc := range m.monitoredProcs {
		newPIDs, err := m.scanner.FindAllPIDsByPortAndCmdInRoot(proc.Spec.ListenPort, proc.Spec.CmdPattern, proc.Spec.IsPureMesh(), proc.EffectiveRootPath)
		if err != nil {
			continue
		}

		oldPIDs := proc.effectivePIDs()
		if len(newPIDs) == 0 && proc.Spec.ListenPort == 0 && strings.TrimSpace(proc.Spec.CmdPattern) == "" {
			for _, op := range oldPIDs {
				if m.scanner.PIDExists(op) {
					newPIDs = append(newPIDs, op)
				}
			}
		}

		pidChanged := !samePIDSet(oldPIDs, newPIDs)
		if pidChanged {
			anyPIDChanged = true
			oldSet := make(map[uint32]struct{}, len(oldPIDs))
			for _, op := range oldPIDs {
				oldSet[op] = struct{}{}
			}
			newSet := make(map[uint32]struct{}, len(newPIDs))
			for _, np := range newPIDs {
				newSet[np] = struct{}{}
			}

			if m.objs != nil {
				for op := range oldSet {
					if _, stillAlive := newSet[op]; !stillAlive {
						if err := m.objs.TargetPidsMap.Delete(op); err != nil {
							log.Printf("[eBPF] TargetPidsMap.Delete (oldPID=%d) 警告: %v", op, err)
						}
					}
				}
				tp := cros_probeTargetProc{
					SessionId:  sessionID,
					ProcessId:  proc.Spec.ProcessID,
					ListenPort: proc.Spec.ListenPort,
					Mode:       mode,
				}
				for _, np := range newPIDs {
					if _, existed := oldSet[np]; !existed {
						if err := m.objs.TargetPidsMap.Put(np, tp); err != nil {
							log.Printf("[eBPF] TargetPidsMap.Put (newPID=%d) 警告: %v", np, err)
						}
					}
				}
			}

			oldMainPID := proc.CurrentPID
			newMainPID := uint32(0)
			if len(newPIDs) > 0 {
				newMainPID = newPIDs[0]
			}
			proc.CurrentPID = newMainPID
			proc.CurrentPIDs = append([]uint32(nil), newPIDs...)

			changesToNotify = append(changesToNotify, pidChange{
				processID: proc.Spec.ProcessID,
				pids:      append([]uint32(nil), newPIDs...),
			})

			if newMainPID > 0 && newMainPID != oldMainPID {
				eventData := []byte(fmt.Sprintf(`{"process_id":%d,"old_pid":%d,"new_pid":%d,"event":"PROCESS_RESTARTED"}`, proc.Spec.ProcessID, oldMainPID, newMainPID))
				eventsToEmit = append(eventsToEmit, eventData)
			}
		}

		if len(newPIDs) == 0 {
			if proc.Spec.ListenPort > 0 && strings.TrimSpace(proc.Spec.CmdPattern) != "" {
				_, dIP, dPort, dPorts, drifted := m.detectPortDriftLocked(proc.Spec, proc.EffectiveRootPath)
				if drifted {
					sig := driftSignature("PORT_DRIFT", false, dPort, dPorts)
					proc.DiagStatus = "PORT_DRIFT"
					proc.EstablishedConns = 0
					proc.NeedReconnect = false
					proc.ObservedListenIP = dIP
					proc.ObservedListenPort = dPort
					proc.ObservedPorts = dPorts
					proc.PendingSync = (sig != proc.LastReportedDriftSig)
				} else {
					proc.DiagStatus = "NOT_FOUND"
					proc.EstablishedConns = 0
					proc.NeedReconnect = false
					proc.ObservedListenIP = ""
					proc.ObservedListenPort = 0
					proc.ObservedPorts = nil
					sig := driftSignature("NOT_FOUND", false, 0, nil)
					proc.PendingSync = (sig != proc.LastReportedDriftSig)
				}
			} else if proc.DiagStatus == "MONITORING" {
				proc.DiagStatus = "NOT_FOUND"
				proc.EstablishedConns = 0
				proc.NeedReconnect = false
				proc.ObservedListenIP = ""
				proc.ObservedListenPort = 0
				proc.ObservedPorts = nil
				sig := driftSignature("NOT_FOUND", false, 0, nil)
				proc.PendingSync = (sig != proc.LastReportedDriftSig)
			}
		} else if pidChanged || proc.NeedReconnect || proc.DiagStatus != "MONITORING" {
			if hooksUnavailable && !proc.Spec.IsPureMesh() {
				continue
			}
			estConns := 0
			needRec := false
			if !proc.Spec.IsPureMesh() {
				csgPort := parsePortFromAddr(proc.Spec.CSGAddr)
				for _, targetPID := range newPIDs {
					c, rec, diagErr := m.scanner.DiagnoseEstablishedConns(targetPID, proc.Spec.Downstreams, proc.Spec.ListenPort, proxyPort, csgPort)
					if diagErr == nil {
						estConns += c
						if rec {
							needRec = true
						}
					}
				}
			}
			proc.DiagStatus = "MONITORING"
			proc.EstablishedConns = estConns
			proc.NeedReconnect = needRec
			proc.ObservedListenIP = ""
			proc.ObservedListenPort = 0
			proc.ObservedPorts = nil
			sig := driftSignature("MONITORING", needRec, 0, nil)
			proc.PendingSync = (sig != proc.LastReportedDriftSig)
		}
	}
	if anyPIDChanged && m.objs != nil {
		m.syncTargetCommsMapLocked(sessionID, mode)
	}
	m.cleanupStaleAutoEnrolledPIDsLocked()
	m.mu.Unlock()

	if m.cfg.LifecycleEventSink != nil {
		for _, evt := range eventsToEmit {
			m.cfg.LifecycleEventSink(agentproto.EventProcessLifecycle, evt)
		}
	}
	if m.cfg.PIDsChangedSink != nil {
		for _, ch := range changesToNotify {
			m.cfg.PIDsChangedSink(sessionID, ch.processID, ch.pids)
		}
	}
}

// PendingDriftProcessIDs 返回 2s 巡检中已发生端口漂移/状态跃迁且尚未同步给主控的进程 ID 列表（升序）
func (m *Manager) PendingDriftProcessIDs() []uint64 {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []uint64
	for procID, proc := range m.monitoredProcs {
		if proc != nil && proc.PendingSync {
			ids = append(ids, procID)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// GetStats 获取内核统计指标
func (m *Manager) GetStats() (bypassedSelf, ringbufDrops, redirected int64) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.objs == nil {
		return atomic.LoadInt64(&m.statBypassed), atomic.LoadInt64(&m.statDrops), atomic.LoadInt64(&m.statRedirected)
	}

	var values []uint64
	idx0 := uint32(0)
	if err := m.objs.EbpfStatsMap.Lookup(idx0, &values); err == nil {
		for _, v := range values {
			bypassedSelf += int64(v)
		}
	}
	idx1 := uint32(1)
	if err := m.objs.EbpfStatsMap.Lookup(idx1, &values); err == nil {
		for _, v := range values {
			ringbufDrops += int64(v)
		}
	}
	idx2 := uint32(2)
	if err := m.objs.EbpfStatsMap.Lookup(idx2, &values); err == nil {
		for _, v := range values {
			redirected += int64(v)
		}
	}

	return bypassedSelf, ringbufDrops, redirected
}

// IngressReader 获取内部分帧器
func (m *Manager) IngressReader() *GapAwareIngressReader {
	return m.ingressReader
}

// IngressStats 返回入站分帧累计统计快照 (nil 安全)
func (m *Manager) IngressStats() IngressStats {
	if m == nil || m.ingressReader == nil {
		return IngressStats{}
	}
	return m.ingressReader.Stats()
}

// EgressStats 返回出站代理累计统计快照 (nil 安全)
func (m *Manager) EgressStats() EgressStats {
	if m == nil {
		return EgressStats{}
	}
	m.mu.Lock()
	proxy := m.egressProxy
	m.mu.Unlock()
	if proxy == nil {
		return EgressStats{}
	}
	return proxy.Stats()
}

// DRTUprobeProgram 返回 DRT_WriteBulk uprobe 对应的 eBPF 程序 (ADR-23)
func (m *Manager) DRTUprobeProgram() *ebpf.Program {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.objs == nil {
		return nil
	}
	return m.objs.CrosDrtWriteBulk
}

// DRTReadEnterUprobeProgram 返回 DRT_ReadNoCheckLen 入口 uprobe 对应的 eBPF 程序 (ADR-23)
func (m *Manager) DRTReadEnterUprobeProgram() *ebpf.Program {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.objs == nil {
		return nil
	}
	return m.objs.CrosDrtReadNocheckEnter
}

// DRTReadRetUprobeProgram 返回 DRT_ReadNoCheckLen 出口 uretprobe 对应的 eBPF 程序 (ADR-23)
func (m *Manager) DRTReadRetUprobeProgram() *ebpf.Program {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.objs == nil {
		return nil
	}
	return m.objs.CrosDrtReadNocheckRet
}

// DRTRingbufMap 返回 dophi_mesh 采集专用的 RingBuf BPF Map (ADR-23)
func (m *Manager) DRTRingbufMap() *ebpf.Map {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.objs == nil {
		return nil
	}
	return m.objs.DrtRingbuf
}

// EnsureAttached 确保内核探针与 BPF 对象已加载
func (m *Manager) EnsureAttached() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.attached && m.objs != nil {
		return nil
	}
	return m.attachLocked()
}

// SetReplayMQExemptPorts 设置 REPLAY_MOCK 期间放行的租户 Broker MQ 数据面端口（以 0x8003 ack 实际下发为准）
func (m *Manager) SetReplayMQExemptPorts(ports []uint16) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.clearReplayMQExemptPortsLocked()
	if len(ports) == 0 {
		return nil
	}
	if m.replayMQExemptPorts == nil {
		m.replayMQExemptPorts = make(map[uint16]bool, len(ports))
	}
	for _, p := range ports {
		if p == 0 {
			continue
		}
		m.replayMQExemptPorts[p] = true
		if m.objs != nil && m.objs.MqExemptPortsMap != nil {
			if err := m.objs.MqExemptPortsMap.Put(htons(p), uint8(1)); err != nil {
				m.clearReplayMQExemptPortsLocked()
				return fmt.Errorf("配置 mq_exempt_ports_map (port=%d) 失败: %w", p, err)
			}
		}
	}
	return nil
}

// AddReplayMQExemptPort 幂等增量追加单个 MQ 豁免端口；失败不清空已有豁免集合
func (m *Manager) AddReplayMQExemptPort(port uint16) error {
	if port == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.replayMQExemptPorts[port] {
		return nil
	}
	if m.objs != nil && m.objs.MqExemptPortsMap != nil {
		if err := m.objs.MqExemptPortsMap.Put(htons(port), uint8(1)); err != nil {
			return fmt.Errorf("增量配置 mq_exempt_ports_map (port=%d) 失败: %w", port, err)
		}
	}
	if m.replayMQExemptPorts == nil {
		m.replayMQExemptPorts = make(map[uint16]bool)
	}
	m.replayMQExemptPorts[port] = true
	return nil
}

// ClearReplayMQExemptPorts 清空租户 MQ 端口豁免
func (m *Manager) ClearReplayMQExemptPorts() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clearReplayMQExemptPortsLocked()
}

// ReplayMQExemptPorts 返回当前生效的 MQ 豁免端口列表（升序）
func (m *Manager) ReplayMQExemptPorts() []uint16 {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]uint16, 0, len(m.replayMQExemptPorts))
	for p := range m.replayMQExemptPorts {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (m *Manager) clearReplayMQExemptPortsLocked() {
	if m.objs != nil && m.objs.MqExemptPortsMap != nil {
		for p := range m.replayMQExemptPorts {
			_ = m.objs.MqExemptPortsMap.Delete(htons(p))
		}
	}
	m.replayMQExemptPorts = nil
}
