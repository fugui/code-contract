package agentproto

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	// ProtocolVersion 主控与 Agent 协议版本号
	ProtocolVersion = "1.0"

	// EnvelopeMagic WebSocket 二进制流 2 字节魔术字 (0x4354 = "CT")
	EnvelopeMagic = uint16(0x4354)

	// EnvelopeProtoVer 当前信封版本号 (1)
	EnvelopeProtoVer = uint8(1)

	// EnvelopeHeaderLen 56 字节定长网络大端信封头
	EnvelopeHeaderLen = 56

	// Flags 位掩码
	FlagIsTruncated = uint8(0x01) // bit0: 超过单帧阈值发生物理截断
	FlagRefKind     = uint8(0x02) // bit1: 关联资产类型 (0 = RECORDING_SESSION, 1 = REPLAY_TASK)
	FlagHasGap      = uint8(0x04) // bit2: 内核丢包导致字节断流

	// Direction 调用方向
	DirectionIngress = uint8(1)
	DirectionEgress  = uint8(2)

	// EventType WebSocket 事件类型
	EventCaptureFrame      = uint8(0x01) // 采集到的单条完整或截断 CROS RPC 原始帧
	EventProcessLifecycle  = uint8(0x02) // 目标进程生命周期事件
	EventSessionStats      = uint8(0x03) // 周期会话统计指标
	EventReplayItemDone    = uint8(0x04) // 单条重放请求完成
	EventReplayCompleted   = uint8(0x05) // 重放任务汇总完成
	EventConnClosed        = uint8(0x06) // 监控连接关闭
	EventSessionDrained    = uint8(0x07) // 会话积压已完全排空终结信号
	EventCSGObservation    = uint8(0x08) // EgressProxy dlink 旁路观测到的 CSG SUB_ACK/PUB/NOTIFY 事件
	EventContractEvent     = uint8(0x09) // Pub/Sub 契约事件采集帧 (ADR-42)
	EventPubsubObservation = uint8(0x0A) // Pub/Sub 盲录观测采集帧 (ADR-46)
	EventConnPeerInfo      = uint8(0x0B) // 同机 TCP 入站连接对端进程元信息（纯用户态 /proc + EgressProxy 反查兜底）

	// RefKind 资产类型
	RefKindRecordingSession = uint8(0)
	RefKindReplayTask       = uint8(1)

	// 主从握手与双向租约对账 HTTP Header 名称
	HeaderClaimCode         = "X-Claim-Code"
	HeaderExpectedLeaseType = "X-Expected-Lease-Type"
	HeaderExpectedLeaseRef  = "X-Expected-Lease-Ref"

	// 传输驱动能力位图 (ADR-22 v2.0)
	CapDiscover = uint32(1 << 0) // 1: 发现/进程定位
	CapCapture  = uint32(1 << 1) // 2: 调用采集
	CapInject   = uint32(1 << 2) // 4: RPC 报文注入
	CapStub     = uint32(1 << 3) // 8: 仿真桩发布
)

// TransportDriverCapability Agent 传输驱动元信息与宿主机实时就绪声明 (ADR-22 v2.0)
type TransportDriverCapability struct {
	Name          string   `json:"name"`           // "builtin-tcp" | "builtin-drt-uprobe"
	Version       string   `json:"version"`        // "1.0.0"
	Transports    []string `json:"transports"`     // ["tcp"] | ["dophi_mesh", "mesh"]
	TransportCode uint8    `json:"transport_code"` // 1 (TCP) | 4 (MESH)
	Capabilities  uint32   `json:"capabilities"`   // 位图: 1=Discover | 2=Capture | 4=Inject | 8=Stub
	Available     bool     `json:"available"`      // 宿主机是否满足运行条件（如探测到 libdopra.so 与 CAP_BPF）
	Detail        string   `json:"detail,omitempty"`
}

// DiscoveredProcess 宿主机探查到的候选 IPv4 TCP LISTEN 业务进程
type DiscoveredProcess struct {
	PID          uint32   `json:"pid"`
	ListenIP     string   `json:"listen_ip,omitempty"`
	ListenPort   uint16   `json:"listen_port"`
	Cmdline      string   `json:"cmdline"`
	ExeName      string   `json:"exe_name"`
	ExePath      string   `json:"exe_path,omitempty"`
	WorkDir      string   `json:"work_dir,omitempty"`
	ServiceNames []string `json:"service_names,omitempty"`
	IsPureClient bool     `json:"is_pure_client,omitempty"`
	Transports   []string `json:"transports,omitempty"`
	LoadedLibs   []string `json:"loaded_libs,omitempty"`
	CSGEndpoint  string   `json:"csg_endpoint,omitempty"`
}

// ConnPeerInfoPayload 同机 TCP 入站连接对端进程元信息载荷（EventConnPeerInfo）
type ConnPeerInfoPayload struct {
	PeerPID      uint32 `json:"peer_pid,omitempty"`
	PeerProcName string `json:"peer_proc_name"`
	ViaProxy     bool   `json:"via_proxy,omitempty"`
}

var (
	ErrInvalidEnvelopeMagic   = errors.New("agentproto: invalid envelope magic")
	ErrEnvelopeBufferTooShort = errors.New("agentproto: envelope buffer too short")
	ErrPayloadLengthMismatch  = errors.New("agentproto: payload length mismatch")
)

// HandshakeResp 握手与心跳双向对账数据载荷
type HandshakeResp struct {
	AgentVersion      string                      `json:"agent_version"`     // Agent 构建版本号
	ProtocolVersion   string                      `json:"protocol_version"`  // 主协议版本，如 "1.0"
	BootID            string                      `json:"boot_id"`           // Agent 实例重启 UUID
	StartedAt         time.Time                   `json:"started_at"`        // 启动时刻
	KernelVersion     string                      `json:"kernel_version"`    // 宿主机内核版本
	HasEbpfCap        bool                        `json:"has_ebpf_cap"`      // 是否具备完整 eBPF 运行权限
	CapDetail         string                      `json:"cap_detail"`        // 权限详情说明
	ActiveLeaseType   string                      `json:"active_lease_type"` // 当前内存持有的租约类型: "" | "RECORDING" | "REPLAY"
	ActiveRefID       uint64                      `json:"active_ref_id"`     // 当前持有的 SessionID 或 TaskID
	UptimeSec         uint64                      `json:"uptime_sec"`        // 运行秒数
	ArmedProcessCount int                         `json:"armed_process_count"`
	ArmedDigest       string                      `json:"armed_digest"`
	RootPath          string                      `json:"root_path,omitempty"`
	CSGEndpoints      []CSGEndpointInfo           `json:"csg_endpoints,omitempty"`
	TransportDrivers  []TransportDriverCapability `json:"transport_drivers,omitempty"`
	HasProcessDrift   bool                        `json:"has_process_drift,omitempty"`
	DriftedProcessIDs []uint64                    `json:"drifted_process_ids,omitempty"`
	ContractEvent     *ContractEventCapability    `json:"contract_event,omitempty"`
}

// ArmStandbyReq 管控端向 Agent 预下发待命规格请求
type ArmStandbyReq struct {
	Revision  uint64               `json:"revision"`
	Processes []ProcessMonitorSpec `json:"processes"`
}

// ArmStandbyResp Agent 待命预挂载与状态响应
type ArmStandbyResp struct {
	Revision    uint64              `json:"revision"`
	ArmedDigest string              `json:"armed_digest"`
	Diagnostics []ProcessDiagStatus `json:"diagnostics"`
}

// ComputeArmedDigest 确定性计算进程预挂载规格哈希 (按 ProcessID 升序排序，拼装关键字段计算 SHA-256)
func ComputeArmedDigest(processes []ProcessMonitorSpec) string {
	if len(processes) == 0 {
		return ""
	}
	sorted := make([]ProcessMonitorSpec, len(processes))
	copy(sorted, processes)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].ProcessID < sorted[j].ProcessID
	})

	var sb strings.Builder
	for i, p := range sorted {
		if i > 0 {
			sb.WriteString(";")
		}
		sb.WriteString(fmt.Sprintf("%d:%d:%s", p.ProcessID, p.ListenPort, p.CmdPattern))
		if rootPath := strings.TrimSpace(p.RootPath); rootPath != "" {
			sb.WriteString(":root=" + rootPath)
		}
		if len(p.Downstreams) > 0 {
			dsList := make([]DownstreamEndpoint, len(p.Downstreams))
			copy(dsList, p.Downstreams)
			sort.Slice(dsList, func(a, b int) bool {
				if dsList[a].IP == dsList[b].IP {
					if dsList[a].Port == dsList[b].Port {
						return dsList[a].DstTag < dsList[b].DstTag
					}
					return dsList[a].Port < dsList[b].Port
				}
				return dsList[a].IP < dsList[b].IP
			})
			sb.WriteString(":[")
			for di, ds := range dsList {
				if di > 0 {
					sb.WriteString(",")
				}
				sb.WriteString(fmt.Sprintf("%s:%d:%s", ds.IP, ds.Port, ds.DstTag))
			}
			sb.WriteString("]")
		}
	}
	sum := sha256.Sum256([]byte(sb.String()))
	return hex.EncodeToString(sum[:])
}

// DownstreamEndpoint 描述目标进程允许访问并需被透明拦截的下游 CROS RPC 地址
type DownstreamEndpoint struct {
	IP     string `json:"ip"`                // IPv4 点分十进制地址，如 "192.168.56.19" 或 "127.0.0.1"
	Port   uint16 `json:"port"`              // 下游监听端口，1..65535
	DstTag string `json:"dst_tag,omitempty"` // 目标进程编码/标识（用于重放多实现隔离，如 "b_proc"）
}

// ProcessMonitorSpec 单进程监控元信息（零 .pb Schema 依赖）
type ProcessMonitorSpec struct {
	ProcessID   uint64               `json:"process_id"`            // 主控 contract_processes.id
	ListenIP    string               `json:"listen_ip,omitempty"`   // 登记绑定/通告 IP（G-5，不参与 ArmedDigest）
	ListenPort  uint16               `json:"listen_port"`           // 唯一监听端口 (A-02)
	CmdPattern  string               `json:"cmd_pattern"`           // /proc/<pid>/cmdline 匹配表达式
	RootPath    string               `json:"root_path,omitempty"`   // 进程级启动路径 / 环境 ROOT 前缀约束
	TargetPIDs  []uint32             `json:"target_pids,omitempty"` // M31 多实例目标 PID 集合（为空时退化为单 PID 解析）
	Transports  []string             `json:"transports,omitempty"`  // 观测到的传输制式（如 ["MESH"] / ["TCP"] / ["TCP","MESH"]）
	Downstreams []DownstreamEndpoint `json:"downstreams"`           // 下游端点清单
	CSGAddr     string               `json:"csg_addr,omitempty"`    // 可选 CSG 控制面端点 (<ip>:<port>)
	EventTopics []string             `json:"event_topics,omitempty"`
}

// IsPureMeshTransports 判断观测到的传输制式集合是否仅为 dophi_mesh（不含 TCP / MIXED）
func IsPureMeshTransports(transports []string) bool {
	hasMesh := false
	for _, t := range transports {
		switch strings.ToUpper(strings.TrimSpace(t)) {
		case "":
			continue
		case "TCP", "MIXED":
			return false
		case "MESH", "DOPHI_MESH":
			hasMesh = true
		default:
			return false
		}
	}
	return hasMesh
}

// IsPureMesh 判断当前进程监控规格是否为纯 dophi_mesh 共享内存环进程
func (s ProcessMonitorSpec) IsPureMesh() bool {
	return IsPureMeshTransports(s.Transports)
}

// ProcessDiagStatus 下发监控后的实时定位与存量长连接诊断结果
type ProcessDiagStatus struct {
	EventTarget        *EventTarget `json:"event_target,omitempty"`
	ProcessID          uint64       `json:"process_id"`
	Status             string       `json:"status"`                         // "MONITORING" | "NOT_FOUND" | "PORT_DRIFT" | "CAP_DENIED" | "INGRESS_UNAVAILABLE" | "ERROR"
	ResolvedPID        uint32       `json:"resolved_pid"`                   // 实时定位到的主 OS PID
	ResolvedPIDs       []uint32     `json:"resolved_pids,omitempty"`        // M31 实际定位/挂载的 OS PID 列表
	ResolvedUID        *uint32      `json:"resolved_uid,omitempty"`         // 运行期观测到的目标进程 Linux UID (ADR-42 E1)
	ObservedListenIP   string       `json:"observed_listen_ip,omitempty"`   // 端口漂移或监听观测到的实际 IP
	ObservedListenPort uint16       `json:"observed_listen_port,omitempty"` // 端口漂移时唯一观测到的实际监听端口（多端口歧义时为 0）
	ObservedPorts      []uint16     `json:"observed_ports,omitempty"`       // 端口漂移时观测到的全部候选监听端口（升序去重）
	EstablishedConns   int          `json:"established_conns"`              // 指向已登记下游的存量 TCP_ESTABLISHED 连接数
	NeedReconnect      bool         `json:"need_reconnect"`                 // EstablishedConns > 0 时为 true
	Message            string       `json:"message"`
}

// SyncMonitorReq 下发声明式监控进程规格
type SyncMonitorReq struct {
	EventTargets              []EventTarget        `json:"event_targets"`
	BlindObservation          bool                 `json:"blind_observation,omitempty"`
	ObservationTargets        []ObservationTarget  `json:"observation_targets,omitempty"`
	ObservationPromotedTopics []string             `json:"observation_promoted_topics,omitempty"`
	ObservationRateWindowSec  int                  `json:"observation_rate_window_sec,omitempty"`
	ObservationRateThreshold  uint32               `json:"observation_rate_threshold,omitempty"`
	ObservationSampleRate     uint32               `json:"observation_sample_rate,omitempty"`
	ObservationNoiseRules     []string             `json:"observation_noise_rules,omitempty"`
	SessionID                 uint64               `json:"session_id"`
	MaxFrameBytes             int                  `json:"max_frame_bytes"`
	MaxBufferBytes            int                  `json:"max_buffer_bytes"`
	Processes                 []ProcessMonitorSpec `json:"processes"`
	ExcludeRules              []string             `json:"exclude_rules,omitempty"`
	EventTopics               []string             `json:"event_topics,omitempty"`
	EventTargetPIDs           []uint32             `json:"event_target_pids,omitempty"`
}

// FilteredNoiseEntry 录制期源头丢弃的噪音服务聚合摘要（零 .pb 依赖）
type FilteredNoiseEntry struct {
	Direction   string `json:"direction"` // "INGRESS" | "EGRESS"
	ServiceName string `json:"service_name"`
	Operation   string `json:"operation"`
	ReqType     string `json:"req_type,omitempty"` // "SYNC" | "ONEWAY" | "UNKNOWN"
	Count       int64  `json:"count"`
}

// StopMonitorResp 停止会话累计统计
type StopMonitorResp struct {
	CapturedFrames                int64                         `json:"captured_frames"`
	DroppedFrames                 int64                         `json:"dropped_frames"`
	BypassedSelfCount             int64                         `json:"bypassed_self_count"`
	FilteredNoiseFrames           int64                         `json:"filtered_noise_frames,omitempty"`
	FilteredNoiseSummary          []FilteredNoiseEntry          `json:"filtered_noise_summary,omitempty"`
	ObservationSuppressionSummary []ObservationSuppressionEntry `json:"observation_suppression_summary,omitempty"`
	ObservationStatsSummary       *ObservationStatsTotals       `json:"observation_stats_summary,omitempty"`
}

// ReplayIngressItem 带原始 RecordID 的入站重放请求项
type ReplayIngressItem struct {
	RecordID        uint64 `json:"record_id"`
	RawReq          []byte `json:"raw_req"`
	StrictMockMatch bool   `json:"strict_mock_match,omitempty"`
}

// MockRuleDownstream 下游出站 Mock 成对规则（同时携带出站请求帧与应答帧列表，彻底消除下游 Mock 仅带应答帧导致的精确匹配失效与并发参数错配）
type MockRuleDownstream struct {
	DstTag          string   `json:"dst_tag,omitempty"` // 目标进程编码/标识隔离标签 (如 "b_proc")
	ReqPacket       []byte   `json:"req_packet"`
	RspPackets      [][]byte `json:"rsp_packets"`
	Reusable        bool     `json:"reusable,omitempty"`          // 允许同一规则在多次重试/多条调用中被重复消费
	IsInfraFallback bool     `json:"is_infra_fallback,omitempty"` // 归入基础设施公共兜底层级 (INFRA_FALLBACK_HIT)
}

// ExecuteReplayReq 下发重放执行规格
type ExecuteReplayReq struct {
	TaskID              uint64                          `json:"task_id"`
	ProcessSpec         ProcessMonitorSpec              `json:"process_spec"`
	TimeoutMs           int                             `json:"timeout_ms"`
	TriggerSource       string                          `json:"trigger_source,omitempty"`
	CSGStrategy         CSGReplayStrategy               `json:"csg_strategy,omitempty"`
	CSGAddr             string                          `json:"csg_addr,omitempty"`
	ExplicitDialAddr    string                          `json:"explicit_dial_addr,omitempty"`
	StrictDialTarget    bool                            `json:"strict_dial_target,omitempty"`
	FallbackHostIP      string                          `json:"fallback_host_ip,omitempty"`
	CSGSnapshots        []CSGSnapshotRecord             `json:"csg_snapshots,omitempty"`
	TargetServices      []string                        `json:"target_services,omitempty"`
	BindAddrBegin       uint16                          `json:"bind_addr_begin,omitempty"`
	BindAddrEnd         uint16                          `json:"bind_addr_end,omitempty"`
	BindAddrIP          string                          `json:"bind_addr_ip,omitempty"`
	BindAckFormat       string                          `json:"bind_ack_format,omitempty"`
	IngressItems        []ReplayIngressItem             `json:"ingress_items,omitempty"`
	ScopedEgressMocks   map[uint64][]MockRuleDownstream `json:"scoped_egress_mocks,omitempty"`
	GlobalFallbackMocks []MockRuleDownstream            `json:"global_fallback_mocks,omitempty"`
	IngressRequests     [][]byte                        `json:"ingress_requests,omitempty"` // 纯二进制流切片传输，零 .pb (向后兼容)
	EgressMocks         [][]byte                        `json:"egress_mocks,omitempty"`     // 向后兼容
	MngMocks            [][]byte                        `json:"mng_mocks,omitempty"`
	EventInjectionPlans []EventInjectionPlan            `json:"event_injection_plans,omitempty"`
	AllowedTopics       []string                        `json:"allowed_topics,omitempty"`
	MQExemptPorts       []uint16                        `json:"mq_exempt_ports,omitempty"`
	ExpectedTargetPID   uint32                          `json:"expected_target_pid,omitempty"`
	ExpectedTenantUID   *uint32                         `json:"expected_tenant_uid,omitempty"`
}

// MockTraceEvent 结构化下游 Mock 命中/未命中轨迹事件 (D1 / ADR-31)
type MockTraceEvent struct {
	RecordID     uint64   `json:"record_id"`
	SeqNo        int64    `json:"seq_no"`
	SNO          string   `json:"sno"`
	ServiceName  string   `json:"service_name"`
	Operation    string   `json:"operation"`
	Tier         string   `json:"tier,omitempty"` // SCOPED_HIT | SCOPED_SEQ_HIT | GLOBAL_FALLBACK_HIT | INFRA_FALLBACK_HIT | MNG_HIT | ONEWAY_HIT | MOCK_MISS
	HitKind      string   `json:"hit_kind"`       // EXACT_HASH | ORDER_FALLBACK | INFRA_FALLBACK | MISS
	HealedFields []string `json:"healed_fields,omitempty"`
	IsMiss       bool     `json:"is_miss"`
	PeerAddr     string   `json:"peer_addr,omitempty"`
	ErrorMessage string   `json:"error_message,omitempty"`
	TimestampNs  int64    `json:"timestamp_ns,omitempty"`
}

// ReplayItemDetail 单请求结构化执行结果明细 (D1 / ADR-31)
type ReplayItemDetail struct {
	RecordID         uint64            `json:"record_id"`
	SeqNo            int64             `json:"seq_no"`
	ServiceName      string            `json:"service_name,omitempty"`
	Operation        string            `json:"operation,omitempty"`
	SNO              string            `json:"sno,omitempty"`
	Status           string            `json:"status,omitempty"` // PASS | FAILED | MOCK_MISS | TIMEOUT | ERROR
	LatencyUs        int64             `json:"latency_us"`
	ActualRspHex     string            `json:"actual_rsp_hex,omitempty"`
	ActualRspSegsHex []string          `json:"actual_rsp_segs_hex,omitempty"`
	MockTrace        []MockTraceEvent  `json:"mock_trace,omitempty"`
	EventTrace       []EventTraceEntry `json:"event_trace,omitempty"`
	ErrorMessage     string            `json:"error_message,omitempty"`
}

// ObservedEgressCall 重放期实测出站调用汇总 (ADR-14, M17)
type ObservedEgressCall struct {
	ServiceName string `json:"service_name"`
	Operation   string `json:"operation"`
	DstAddr     string `json:"dst_addr"`
	CallCount   int    `json:"call_count"`
	MatchStatus string `json:"match_status"`
}

// ReplayTaskResultResp 重放任务汇总结果
type ReplayTaskResultResp struct {
	TaskID              uint64               `json:"task_id"`
	Status              string               `json:"status"` // PASS | FAILED | MOCK_MISS | TIMEOUT | ERROR | CANCELLED
	TotalRequests       int                  `json:"total_requests"`
	PassedRequests      int                  `json:"passed_requests"`
	MockHitCount        int                  `json:"mock_hit_count"`
	MockMissCount       int                  `json:"mock_miss_count"`
	Items               []ReplayItemDetail   `json:"items,omitempty"`
	MockEvents          []MockTraceEvent     `json:"mock_events,omitempty"`
	EventTraces         []EventTraceEntry    `json:"event_traces,omitempty"`
	ObservedEgressCalls []ObservedEgressCall `json:"observed_egress_calls"`
	Details             string               `json:"details"`
	CSGSandboxReport    *CSGSandboxReport    `json:"csg_sandbox_report,omitempty"`
	ErrorCode           string               `json:"error_code,omitempty"`
}
