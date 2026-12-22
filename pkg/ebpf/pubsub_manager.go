package ebpf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/link"
	"github.com/cilium/ebpf/ringbuf"
	"github.com/cilium/ebpf/rlimit"
)

const (
	// PubsubTopicMaxLen matches PUBSUB_TOPIC_MAX_LEN in pubsub_probe.c.
	PubsubTopicMaxLen = 64
	// PubsubMaxPayloadBytes matches PUBSUB_MAX_PAYLOAD in pubsub_probe.c (MUST remain power of 2).
	PubsubMaxPayloadBytes = 4096
	// PubsubMaxExternHeadLen matches PUBSUB_MAX_EXT_HEAD_LEN in pubsub_probe.c.
	PubsubMaxExternHeadLen = 256
	// PubsubUprobeEventHeaderLen is the fixed header size before Data[4096].
	PubsubUprobeEventHeaderLen = 112
	// PubsubUprobeEventTrailerLen is the fixed trailer size after Data[4096] (topic_id + sample_rate + ext_head_len + suppressed_count).
	PubsubUprobeEventTrailerLen = 24
	// PubsubUprobeEventFullLen is the complete sizeof(pubsub_uprobe_event).
	PubsubUprobeEventFullLen = PubsubUprobeEventHeaderLen + PubsubMaxPayloadBytes + PubsubUprobeEventTrailerLen

	// Side values matching pubsub_probe.c.
	PubsubSidePub     uint8 = 0
	PubsubSideDeliver uint8 = 1

	// Channel values matching pubsub_probe.c.
	PubsubChannelContract    uint8 = 0
	PubsubChannelObservation uint8 = 1

	// PID-level authorization mode bitmask matching pubsub_probe.c.
	PubsubModeContractPub uint32 = 1 << 0
	PubsubModeBlindPub    uint32 = 1 << 1
	PubsubModeBlindSub    uint32 = 1 << 2

	// Policy map values matching pubsub_probe.c.
	PubsubPolicyNone              uint8 = 0
	PubsubPolicyContractExempt    uint8 = 1
	PubsubPolicyUserPromoted      uint8 = 2
	PubsubPolicyDefaultDownsample uint8 = 3

	// P-2 runtime ABI error codes matching pubsub_probe.c.
	PubsubABIOK            uint8 = 0
	PubsubABIErrNullArg    uint8 = 1
	PubsubABIErrTopicLen   uint8 = 2
	PubsubABIErrTopicRead  uint8 = 3
	PubsubABIErrPpucNull   uint8 = 4
	PubsubABIErrMsgPtrNull uint8 = 5
	PubsubABIErrExtHead    uint8 = 6

	// Default sliding-window rate limit (ADR-46 D2.2): 100 hits / 5s / proc -> 1/10.
	DefaultPubsubRateWindowSec        = 5
	DefaultPubsubRateThreshold5s      = uint32(100)
	DefaultPubsubRateThreshold1s      = uint32(25)
	DefaultPubsubRateSampleEveryN     = uint32(10)
	DefaultAnonUprobePMUTypeSysfsPath = "/sys/bus/event_source/devices/uprobe/type"
)

var (
	// ErrAnonUprobePMUUnavailable indicates kernel anonymous perf_event uprobe PMU is unavailable.
	// We strictly refuse attachment instead of letting cilium/ebpf v0.22.0 silently fall back to global tracefs.
	ErrAnonUprobePMUUnavailable = errors.New("ebpf: anonymous uprobe PMU unavailable (refusing global tracefs fallback)")
	// ErrMemlockRemoveFailed indicates rlimit.RemoveMemlock() failed and must be surfaced as degraded diagnostic.
	ErrMemlockRemoveFailed = errors.New("ebpf: rlimit.RemoveMemlock failed")
)

// PubsubHookKind identifies a specific uprobe hook attached to a PID.
type PubsubHookKind string

const (
	PubsubHookProduceOneWay    PubsubHookKind = "PUBSUB_ProduceDataOneWay"
	PubsubHookSubscribePassive PubsubHookKind = "pubsubSubscribePassiveProc"
)

// PubsubLinkKey uniquely identifies a per-(pid, hook) uprobe link (ADR-46 D1.3).
type PubsubLinkKey struct {
	PID  uint32
	Hook PubsubHookKind
}

// PubsubUprobeEvent represents a decoded event from pubsub_ringbuf or pubsub_obs_ringbuf.
type PubsubUprobeEvent struct {
	SessionID       uint64
	ProcessID       uint64
	TimestampNs     uint64
	PID             uint32
	TID             uint32
	UID             uint32
	OrigLen         uint32
	DataLen         uint32
	Truncated       bool
	Side            uint8 // 0=PUB, 1=DELIVER
	Channel         uint8 // 0=CONTRACT, 1=OBSERVATION
	ABIErr          uint8 // 0=OK, non-zero=P-2 runtime ABI diagnostic
	Topic           string
	TopicID         uint64
	SampleRate      uint32
	ExtHeadLen      uint32
	SuppressedCount uint64
	Data            []byte
}

// LoadPubsubProbeSpec loads the embedded pubsub_probe eBPF CollectionSpec without kernel attach.
func LoadPubsubProbeSpec() (*ebpf.CollectionSpec, error) {
	return loadPubsub_probe()
}

// CheckAnonUprobePMUAvailable verifies that the kernel exposes the anonymous uprobe PMU sysfs entry.
// cilium/ebpf v0.22.0 silently falls back to global tracefs uprobe_events when this entry is missing;
// calling this gate before every attach guarantees zero tracefs writes (ADR-46 D6).
func CheckAnonUprobePMUAvailable() error {
	return checkAnonUprobePMUAt(DefaultAnonUprobePMUTypeSysfsPath)
}

func checkAnonUprobePMUAt(sysfsPath string) error {
	raw, err := os.ReadFile(sysfsPath)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAnonUprobePMUUnavailable, err)
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || v == 0 {
		return fmt.Errorf("%w: invalid PMU type %q", ErrAnonUprobePMUUnavailable, strings.TrimSpace(string(raw)))
	}
	return nil
}

// SimulateKernelStripAndTruncate mirrors the exact kernel P-2 strip-then-truncate logic (ADR-46 D1.5):
// validate usExternHeadLen <= uiMsgLen && usExternHeadLen <= 256, strip extern head FIRST,
// then evaluate truncation and copy at most PUBSUB_MAX_PAYLOAD (4096B) of net DataWithTrace.
func SimulateKernelStripAndTruncate(rawMsg []byte, extHeadLen uint16) (stripped []byte, origLen uint32, truncated bool, err error) {
	uiMsgLen := uint32(len(rawMsg))
	if uint32(extHeadLen) > uiMsgLen || extHeadLen > PubsubMaxExternHeadLen {
		return nil, 0, false, fmt.Errorf("ebpf: invalid extern head len %d for msg len %d", extHeadLen, uiMsgLen)
	}
	net := rawMsg[extHeadLen:]
	origLen = uint32(len(net))
	copyLen := origLen
	if copyLen > PubsubMaxPayloadBytes {
		copyLen = PubsubMaxPayloadBytes
		truncated = true
	}
	out := make([]byte, int(copyLen))
	copy(out, net[:copyLen])
	return out, origLen, truncated, nil
}

// ParsePubsubUprobeEvent decodes a raw ringbuf sample into PubsubUprobeEvent.
// Supports both legacy 112+dataLen buffers and full 4232-byte ADR-46 buffers with trailer metadata.
func ParsePubsubUprobeEvent(raw []byte) (PubsubUprobeEvent, error) {
	if len(raw) < PubsubUprobeEventHeaderLen {
		return PubsubUprobeEvent{}, fmt.Errorf("ebpf: pubsub event buffer too short (%d < %d)", len(raw), PubsubUprobeEventHeaderLen)
	}
	dataLen := binary.LittleEndian.Uint32(raw[40:44])
	if dataLen > PubsubMaxPayloadBytes {
		dataLen = PubsubMaxPayloadBytes
	}
	if len(raw) < PubsubUprobeEventHeaderLen+int(dataLen) {
		return PubsubUprobeEvent{}, fmt.Errorf("ebpf: pubsub event payload truncated (%d < %d)", len(raw), PubsubUprobeEventHeaderLen+int(dataLen))
	}
	topicSlice := raw[48:112]
	if nul := bytes.IndexByte(topicSlice, 0); nul >= 0 {
		topicSlice = topicSlice[:nul]
	}
	payload := make([]byte, int(dataLen))
	copy(payload, raw[PubsubUprobeEventHeaderLen:PubsubUprobeEventHeaderLen+int(dataLen)])
	evt := PubsubUprobeEvent{
		SessionID:   binary.LittleEndian.Uint64(raw[0:8]),
		ProcessID:   binary.LittleEndian.Uint64(raw[8:16]),
		TimestampNs: binary.LittleEndian.Uint64(raw[16:24]),
		PID:         binary.LittleEndian.Uint32(raw[24:28]),
		TID:         binary.LittleEndian.Uint32(raw[28:32]),
		UID:         binary.LittleEndian.Uint32(raw[32:36]),
		OrigLen:     binary.LittleEndian.Uint32(raw[36:40]),
		DataLen:     dataLen,
		Truncated:   raw[44] != 0,
		Side:        raw[45],
		Channel:     raw[46],
		ABIErr:      raw[47],
		Topic:       string(topicSlice),
		SampleRate:  1,
		Data:        payload,
	}
	trailerOff := PubsubUprobeEventHeaderLen + PubsubMaxPayloadBytes
	if len(raw) >= trailerOff+PubsubUprobeEventTrailerLen {
		evt.TopicID = binary.LittleEndian.Uint64(raw[trailerOff : trailerOff+8])
		sr := binary.LittleEndian.Uint32(raw[trailerOff+8 : trailerOff+12])
		if sr > 0 {
			evt.SampleRate = sr
		}
		evt.ExtHeadLen = binary.LittleEndian.Uint32(raw[trailerOff+12 : trailerOff+16])
		evt.SuppressedCount = binary.LittleEndian.Uint64(raw[trailerOff+16 : trailerOff+24])
	}
	return evt, nil
}

// PubsubStats aggregates per-CPU counters from pubsub_stats_map.
type PubsubStats struct {
	Captured      uint64 `json:"captured"`
	Filtered      uint64 `json:"filtered"`
	Dropped       uint64 `json:"dropped"`
	ReadErr       uint64 `json:"read_err"`
	ObsPreHits    uint64 `json:"obs_pre_hits"`
	ObsSuppressed uint64 `json:"obs_suppressed"`
	ObsDropped    uint64 `json:"obs_dropped"`
	ObsCaptured   uint64 `json:"obs_captured"`
	P2ABIErr      uint64 `json:"p2_abi_err"`
}

// PubsubRateEntry captures per-(pid, side, topic) kernel counters from pubsub_rate_map (ADR-46 D2.2),
// ensuring trailing suppressed hits before StopCapture are reconciled into per-topic summaries.
type PubsubRateEntry struct {
	PID             uint32
	Side            uint8
	Topic           string
	TotalHits       uint64
	TotalSuppressed uint64
}

// PubsubRateConfig configures kernel sliding-window downsampling (ADR-46 D2.2).
type PubsubRateConfig struct {
	WindowSec    int
	Threshold    uint32
	SampleEveryN uint32
}

// Normalize returns a valid PubsubRateConfig applying ADR-46 D2.2 defaults (100/5s or 25/1s, 1/10).
func (c PubsubRateConfig) Normalize() PubsubRateConfig {
	out := c
	if out.WindowSec <= 0 {
		out.WindowSec = DefaultPubsubRateWindowSec
	}
	if out.Threshold == 0 {
		if out.WindowSec == 1 {
			out.Threshold = DefaultPubsubRateThreshold1s
		} else {
			out.Threshold = DefaultPubsubRateThreshold5s
		}
	}
	if out.SampleEveryN == 0 {
		out.SampleEveryN = DefaultPubsubRateSampleEveryN
	}
	return out
}

// PubsubAttachTarget describes a target PID + shared library path + P-1/P-2 file offsets + policy rules.
type PubsubAttachTarget struct {
	SessionID               uint64
	ProcessID               uint64
	PID                     uint32
	SoPath                  string
	Offset                  uint64   // P-1 (PUBSUB_ProduceDataOneWay) ELF file offset
	SubOffset               uint64   // P-2 (pubsubSubscribePassiveProc) ELF file offset
	ModeFlags               uint32   // bitmask of PubsubMode*
	Topics                  []string // Contract whitelisted PUB topics (value = 1 CONTRACT_EXEMPT)
	PromotedTopics          []string // Observation promoted topics (value = 2 USER_PROMOTED)
	DefaultDownsampleTopics []string // Default heartbeat/hub topics (value = 3 DEFAULT_DOWNSAMPLE)
}

// PubsubCaptureOptions controls attachment behavior & rate-limit settings.
type PubsubCaptureOptions struct {
	RateConfig PubsubRateConfig
	// AllowP2Degrade keeps P-1 active if P-2 attach fails (recording per-PID degradation).
	// When false, failure on the second hook rolls back all hooks for the capture session.
	AllowP2Degrade bool
}

// PubsubAttachReport describes per-PID hook attachment outcomes and degradations.
type PubsubAttachReport struct {
	AttachedLinks map[PubsubLinkKey]bool
	DegradedP2    map[uint32]string
}

// PubsubAttachFunc is an injectable hook attacher for unit tests and kernel attachment.
type PubsubAttachFunc func(soPath string, offset uint64, pid uint32, hook PubsubHookKind) (io.Closer, error)

// PubsubManager manages the standalone pubsub_probe eBPF lifecycle.
// Strictly adheres to ARMED=0 uprobe mounts, per-(pid, hook) tracking, zero tracefs fallback,
// rlimit.RemoveMemlock diagnostic mapping, and five-exit idempotent cleanup.
type PubsubManager struct {
	mu            sync.Mutex
	objs          *pubsub_probeObjects
	links         map[PubsubLinkKey]io.Closer
	pidProcs      map[uint32]pubsub_probePubsubTargetProc
	rbReader      *ringbuf.Reader
	obsRbReader   *ringbuf.Reader
	stopCh        chan struct{}
	wg            sync.WaitGroup
	stopped       bool
	lastStats     PubsubStats
	lastRateStats []PubsubRateEntry
	degradedDiag  string
	checkAnonPMU  func() error
	removeMemlock func() error
	attachFn      PubsubAttachFunc
}

// NewPubsubManager creates an unattached PubsubManager (zero uprobe mounts).
func NewPubsubManager() *PubsubManager {
	return &PubsubManager{
		checkAnonPMU:  CheckAnonUprobePMUAvailable,
		removeMemlock: rlimit.RemoveMemlock,
	}
}

// SetTestHooks overrides PMU check, rlimit removal, and uprobe attachment for deterministic unit testing.
func (m *PubsubManager) SetTestHooks(
	checkAnonPMU func() error,
	removeMemlock func() error,
	attachFn PubsubAttachFunc,
) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if checkAnonPMU != nil {
		m.checkAnonPMU = checkAnonPMU
	}
	if removeMemlock != nil {
		m.removeMemlock = removeMemlock
	}
	m.attachFn = attachFn
}

// DegradedDiagnostic returns the latest load/memlock/PMU degradation message if any.
func (m *PubsubManager) DegradedDiagnostic() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.degradedDiag
}

// CheckAnonPMU checks anonymous perf_event uprobe PMU availability without attaching any probe.
func (m *PubsubManager) CheckAnonPMU() error {
	m.mu.Lock()
	fn := m.checkAnonPMU
	m.mu.Unlock()
	if fn == nil {
		fn = CheckAnonUprobePMUAvailable
	}
	return fn()
}

// SetTestRateStats injects synthetic kernel pubsub_rate_map entries for deterministic unit testing.
func (m *PubsubManager) SetTestRateStats(entries []PubsubRateEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastRateStats = append([]PubsubRateEntry(nil), entries...)
}

// RateStats returns current (or last snapshotted) per-(pid, side, topic) counters from pubsub_rate_map.
func (m *PubsubManager) RateStats() []PubsubRateEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snapshotStatsLocked()
	return append([]PubsubRateEntry(nil), m.lastRateStats...)
}

// ActiveLinkCount returns the number of currently attached uprobe links.
func (m *PubsubManager) ActiveLinkCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.links)
}

// HasLink reports whether a specific (pid, hook) link is currently attached.
func (m *PubsubManager) HasLink(pid uint32, hook PubsubHookKind) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.links[PubsubLinkKey{PID: pid, Hook: hook}]
	return ok
}

// StartCapture preserves backward compatibility for single-callback contract-only capture.
func (m *PubsubManager) StartCapture(
	targets []PubsubAttachTarget,
	onEvent func(PubsubUprobeEvent),
) error {
	_, err := m.StartCaptureWithOptions(targets, PubsubCaptureOptions{}, onEvent, onEvent)
	return err
}

// StartCaptureWithOptions loads pubsub_probe (calling rlimit.RemoveMemlock and checking anon PMU),
// populates PID mode bits & (pid, side, topic) policies, attaches P-1/P-2 multi-hooks with rollback/degradation,
// and consumes both contract (pubsub_ringbuf) and observation (pubsub_obs_ringbuf) rings.
func (m *PubsubManager) StartCaptureWithOptions(
	targets []PubsubAttachTarget,
	opts PubsubCaptureOptions,
	onContractEvent func(PubsubUprobeEvent),
	onObsEvent func(PubsubUprobeEvent),
) (PubsubAttachReport, error) {
	m.mu.Lock()
	m.cleanupLocked()
	m.lastStats = PubsubStats{}
	m.lastRateStats = nil
	report := PubsubAttachReport{
		AttachedLinks: make(map[PubsubLinkKey]bool),
		DegradedP2:    make(map[uint32]string),
	}
	if len(targets) == 0 {
		m.mu.Unlock()
		return report, nil
	}

	// 1. Validate targets & build policy entries BEFORE touching kernel state
	normalizedTargets, policyEntries, err := buildPubsubPolicyEntries(targets)
	if err != nil {
		m.mu.Unlock()
		return report, err
	}

	// 2. Enforce zero-tracefs gate BEFORE any uprobe attach (ADR-46 D6)
	pmuCheck := m.checkAnonPMU
	if pmuCheck == nil {
		pmuCheck = CheckAnonUprobePMUAvailable
	}
	if err := pmuCheck(); err != nil {
		m.degradedDiag = err.Error()
		m.mu.Unlock()
		return report, err
	}

	// 3. Call rlimit.RemoveMemlock() and map failure to explicit degraded diagnostic (ADR-46 D6)
	memlockFn := m.removeMemlock
	if memlockFn == nil {
		memlockFn = rlimit.RemoveMemlock
	}
	if err := memlockFn(); err != nil {
		wrapped := fmt.Errorf("%w: %v", ErrMemlockRemoveFailed, err)
		m.degradedDiag = wrapped.Error()
		m.mu.Unlock()
		return report, wrapped
	}

	// Test-hook fast path (no kernel BPF object load required when custom attachFn is injected)
	if m.attachFn != nil {
		links := make(map[PubsubLinkKey]io.Closer)
		pidProcs := make(map[uint32]pubsub_probePubsubTargetProc)
		rollback := func() {
			for _, lk := range links {
				if lk != nil {
					_ = lk.Close()
				}
			}
		}
		for _, t := range normalizedTargets {
			if t.PID == 0 {
				continue
			}
			procVal := pubsub_probePubsubTargetProc{
				SessionId: t.SessionID,
				ProcessId: t.ProcessID,
				ModeFlags: t.ModeFlags,
			}
			needP1 := (t.ModeFlags&(PubsubModeContractPub|PubsubModeBlindPub)) != 0 && t.Offset > 0
			needP2 := (t.ModeFlags&PubsubModeBlindSub) != 0 && t.SubOffset > 0
			p1Attached := false
			if needP1 {
				lk, err := m.attachFn(t.SoPath, t.Offset, t.PID, PubsubHookProduceOneWay)
				if err != nil {
					rollback()
					m.degradedDiag = err.Error()
					m.mu.Unlock()
					return report, fmt.Errorf("attach P-1 on pid %d failed: %w", t.PID, err)
				}
				key := PubsubLinkKey{PID: t.PID, Hook: PubsubHookProduceOneWay}
				links[key] = lk
				report.AttachedLinks[key] = true
				p1Attached = true
			}
			if needP2 {
				lk, err := m.attachFn(t.SoPath, t.SubOffset, t.PID, PubsubHookSubscribePassive)
				if err != nil {
					if opts.AllowP2Degrade && p1Attached {
						procVal.ModeFlags &^= PubsubModeBlindSub
						report.DegradedP2[t.PID] = err.Error()
					} else {
						rollback()
						m.degradedDiag = err.Error()
						m.mu.Unlock()
						return report, fmt.Errorf("attach P-2 on pid %d failed: %w", t.PID, err)
					}
				} else {
					key := PubsubLinkKey{PID: t.PID, Hook: PubsubHookSubscribePassive}
					links[key] = lk
					report.AttachedLinks[key] = true
				}
			}
			pidProcs[t.PID] = procVal
		}
		m.links = links
		m.pidProcs = pidProcs
		m.degradedDiag = ""
		m.mu.Unlock()
		return report, nil
	}

	spec, err := loadPubsub_probe()
	if err != nil {
		m.degradedDiag = err.Error()
		m.mu.Unlock()
		return report, fmt.Errorf("load pubsub_probe spec failed: %w", err)
	}
	if len(policyEntries) > int(spec.Maps["pubsub_topic_whitelist_map"].MaxEntries) || len(normalizedTargets) > int(spec.Maps["pubsub_target_pids_map"].MaxEntries) {
		m.mu.Unlock()
		return report, fmt.Errorf("发布者或 (PID, side, topic) 策略超出容量: %d/%d", len(normalizedTargets), len(policyEntries))
	}
	if err := prefillKprobeKernelVersion(spec); err != nil {
		m.degradedDiag = err.Error()
		m.mu.Unlock()
		return report, fmt.Errorf("预填 pubsub_probe 内核版本失败: %w", err)
	}
	objs := &pubsub_probeObjects{}
	if err := spec.LoadAndAssign(objs, nil); err != nil {
		m.degradedDiag = fmt.Sprintf("BPF 加载失败: %v", err)
		m.mu.Unlock()
		return report, fmt.Errorf("loadPubsub_probeObjects failed: %w", err)
	}

	// Write sliding-window rate configuration
	rc := opts.RateConfig.Normalize()
	rateCfg := pubsub_probePubsubRateConfig{
		WindowNs:     uint64(rc.WindowSec) * 1_000_000_000,
		Threshold:    rc.Threshold,
		SampleEveryN: rc.SampleEveryN,
	}
	if err := objs.PubsubConfigMap.Put(uint32(0), rateCfg); err != nil {
		_ = objs.Close()
		m.mu.Unlock()
		return report, fmt.Errorf("write pubsub_config_map failed: %w", err)
	}

	for key, val := range policyEntries {
		if err := objs.PubsubTopicWhitelistMap.Put(key, val); err != nil {
			_ = objs.Close()
			m.mu.Unlock()
			return report, fmt.Errorf("写入 (PID, side, topic) 策略表失败: %w", err)
		}
	}

	links := make(map[PubsubLinkKey]io.Closer)
	pidProcs := make(map[uint32]pubsub_probePubsubTargetProc)
	rollbackKernel := func() {
		for _, lk := range links {
			if lk != nil {
				_ = lk.Close()
			}
		}
		_ = objs.Close()
	}

	for _, t := range normalizedTargets {
		if t.PID == 0 {
			continue
		}
		procVal := pubsub_probePubsubTargetProc{
			SessionId: t.SessionID,
			ProcessId: t.ProcessID,
			ModeFlags: t.ModeFlags,
		}
		needP1 := (t.ModeFlags&(PubsubModeContractPub|PubsubModeBlindPub)) != 0 && t.SoPath != "" && t.Offset > 0
		needP2 := (t.ModeFlags&PubsubModeBlindSub) != 0 && t.SoPath != "" && t.SubOffset > 0

		var ex *link.Executable
		if needP1 || needP2 {
			ex, err = link.OpenExecutable(t.SoPath)
			if err != nil {
				rollbackKernel()
				m.degradedDiag = err.Error()
				m.mu.Unlock()
				return report, fmt.Errorf("open executable %s failed: %w", t.SoPath, err)
			}
		}

		p1Attached := false
		if needP1 {
			lk, err := ex.Uprobe("", objs.PubsubProduceOneway, &link.UprobeOptions{
				Address: t.Offset,
				PID:     int(t.PID),
			})
			if err != nil {
				rollbackKernel()
				m.degradedDiag = err.Error()
				m.mu.Unlock()
				return report, fmt.Errorf("attach P-1 uprobe on pid %d (%s+0x%x) failed: %w", t.PID, t.SoPath, t.Offset, err)
			}
			key := PubsubLinkKey{PID: t.PID, Hook: PubsubHookProduceOneWay}
			links[key] = lk
			report.AttachedLinks[key] = true
			p1Attached = true
		}

		if needP2 {
			lk, err := ex.Uprobe("", objs.PubsubSubscribePassive, &link.UprobeOptions{
				Address: t.SubOffset,
				PID:     int(t.PID),
			})
			if err != nil {
				if opts.AllowP2Degrade && p1Attached {
					procVal.ModeFlags &^= PubsubModeBlindSub
					report.DegradedP2[t.PID] = err.Error()
				} else {
					rollbackKernel()
					m.degradedDiag = err.Error()
					m.mu.Unlock()
					return report, fmt.Errorf("attach P-2 uprobe on pid %d (%s+0x%x) failed: %w", t.PID, t.SoPath, t.SubOffset, err)
				}
			} else {
				key := PubsubLinkKey{PID: t.PID, Hook: PubsubHookSubscribePassive}
				links[key] = lk
				report.AttachedLinks[key] = true
			}
		} else if (t.ModeFlags & PubsubModeBlindSub) != 0 {
			// BlindSub requested but SubOffset unavailable -> explicitly degrade P-2 while keeping P-1
			procVal.ModeFlags &^= PubsubModeBlindSub
			report.DegradedP2[t.PID] = "P-2 pubsubSubscribePassiveProc symbol offset unavailable"
		}

		if err := objs.PubsubTargetPidsMap.Put(t.PID, procVal); err != nil {
			rollbackKernel()
			m.mu.Unlock()
			return report, fmt.Errorf("update pubsub_target_pids_map for pid %d failed: %w", t.PID, err)
		}
		pidProcs[t.PID] = procVal
	}

	rd, err := ringbuf.NewReader(objs.PubsubRingbuf)
	if err != nil {
		rollbackKernel()
		m.mu.Unlock()
		return report, fmt.Errorf("open pubsub_ringbuf reader failed: %w", err)
	}
	obsRd, err := ringbuf.NewReader(objs.PubsubObsRingbuf)
	if err != nil {
		_ = rd.Close()
		rollbackKernel()
		m.mu.Unlock()
		return report, fmt.Errorf("open pubsub_obs_ringbuf reader failed: %w", err)
	}

	stopCh := make(chan struct{})
	m.objs = objs
	m.links = links
	m.pidProcs = pidProcs
	m.rbReader = rd
	m.obsRbReader = obsRd
	m.stopCh = stopCh
	m.stopped = false
	m.degradedDiag = ""

	obsHandler := onObsEvent
	if obsHandler == nil {
		obsHandler = onContractEvent
	}
	m.wg.Add(2)
	go m.consumeLoop(rd, stopCh, onContractEvent)
	go m.consumeLoop(obsRd, stopCh, obsHandler)
	m.mu.Unlock()
	return report, nil
}

func (m *PubsubManager) consumeLoop(rd *ringbuf.Reader, stopCh <-chan struct{}, onEvent func(PubsubUprobeEvent)) {
	defer m.wg.Done()
	for {
		rec, err := rd.Read()
		if err != nil {
			if errors.Is(err, ringbuf.ErrClosed) {
				return
			}
			select {
			case <-stopCh:
				return
			default:
				continue
			}
		}
		evt, pErr := ParsePubsubUprobeEvent(rec.RawSample)
		if pErr != nil {
			continue
		}
		if onEvent != nil {
			onEvent(evt)
		}
	}
}

// DegradeP2ForPID detaches only P-2 (pubsubSubscribePassiveProc) for the given PID and clears
// PubsubModeBlindSub while preserving P-1 (PUBSUB_ProduceDataOneWay) (ADR-46 D1.2).
func (m *PubsubManager) DegradeP2ForPID(pid uint32) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := PubsubLinkKey{PID: pid, Hook: PubsubHookSubscribePassive}
	lk, exists := m.links[key]
	if exists {
		if lk != nil {
			_ = lk.Close()
		}
		delete(m.links, key)
	}
	if proc, ok := m.pidProcs[pid]; ok {
		proc.ModeFlags &^= PubsubModeBlindSub
		m.pidProcs[pid] = proc
		if m.objs != nil && m.objs.PubsubTargetPidsMap != nil {
			_ = m.objs.PubsubTargetPidsMap.Put(pid, proc)
		}
		return true
	}
	return exists
}

// SetTopicPolicy updates a single (pid, side, topic) policy in the kernel map when active.
func (m *PubsubManager) SetTopicPolicy(pid uint32, side uint8, topic string, policy uint8) error {
	if pid == 0 || len(topic) == 0 || len(topic) >= PubsubTopicMaxLen || bytes.IndexByte([]byte(topic), 0) >= 0 {
		return fmt.Errorf("invalid topic policy key")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.objs == nil || m.objs.PubsubTopicWhitelistMap == nil {
		return nil
	}
	key := makePubsubTopicKey(pid, side, topic)
	return m.objs.PubsubTopicWhitelistMap.Put(key, policy)
}

// RemovePID detaches ALL hooks (both P-1 and P-2) for the target PID while preserving other PIDs.
func (m *PubsubManager) RemovePID(pid uint32) {
	m.mu.Lock()
	defer m.mu.Unlock()
	removed := false
	for key, lk := range m.links {
		if key.PID != pid {
			continue
		}
		if lk != nil {
			_ = lk.Close()
		}
		delete(m.links, key)
		removed = true
	}
	delete(m.pidProcs, pid)
	if removed && m.objs != nil && m.objs.PubsubTargetPidsMap != nil {
		_ = m.objs.PubsubTargetPidsMap.Delete(pid)
	}
}

// StopCapture idempotently detaches all pubsub uprobes (stopping kernel production first),
// closes readers, joins consumer goroutines, and releases BPF objects.
func (m *PubsubManager) StopCapture() error {
	m.mu.Lock()
	m.cleanupLocked()
	m.mu.Unlock()
	m.wg.Wait()
	return nil
}

// Purge aliases StopCapture for five-exit cleanup symmetry.
func (m *PubsubManager) Purge() error {
	return m.StopCapture()
}

// Stats returns current (or last snapshotted) pubsub_stats_map per-CPU totals.
func (m *PubsubManager) Stats() PubsubStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snapshotStatsLocked()
	return m.lastStats
}

func (m *PubsubManager) snapshotStatsLocked() {
	if m.objs == nil || m.objs.PubsubStatsMap == nil {
		return
	}
	readSum := func(idx uint32) uint64 {
		var vals []uint64
		if err := m.objs.PubsubStatsMap.Lookup(idx, &vals); err != nil {
			return 0
		}
		var sum uint64
		for _, v := range vals {
			sum += v
		}
		return sum
	}
	m.lastStats = PubsubStats{
		Captured:      readSum(0),
		Filtered:      readSum(1),
		Dropped:       readSum(2),
		ReadErr:       readSum(3),
		ObsPreHits:    readSum(4),
		ObsSuppressed: readSum(5),
		ObsDropped:    readSum(6),
		ObsCaptured:   readSum(7),
		P2ABIErr:      readSum(8),
	}
	if m.objs.PubsubRateMap != nil {
		var rateEntries []PubsubRateEntry
		var key pubsub_probePubsubTopicKey
		var val pubsub_probePubsubRateState
		it := m.objs.PubsubRateMap.Iterate()
		for it.Next(&key, &val) {
			topicBytes := make([]byte, 0, PubsubTopicMaxLen)
			for _, ch := range key.Topic {
				if ch == 0 {
					break
				}
				topicBytes = append(topicBytes, byte(ch))
			}
			if len(topicBytes) == 0 {
				continue
			}
			rateEntries = append(rateEntries, PubsubRateEntry{
				PID:             key.Pid,
				Side:            key.Side,
				Topic:           string(topicBytes),
				TotalHits:       val.TotalHits,
				TotalSuppressed: val.TotalSuppressed,
			})
		}
		m.lastRateStats = rateEntries
	}
}

func (m *PubsubManager) cleanupLocked() {
	m.snapshotStatsLocked()
	// 1. Detach all uprobe links FIRST so kernel stops producing new events
	for _, lk := range m.links {
		if lk != nil {
			_ = lk.Close()
		}
	}
	m.links = nil
	m.pidProcs = nil
	// 2. Signal & close both ringbuf readers
	if !m.stopped && m.stopCh != nil {
		close(m.stopCh)
		m.stopped = true
	}
	if m.rbReader != nil {
		_ = m.rbReader.Close()
		m.rbReader = nil
	}
	if m.obsRbReader != nil {
		_ = m.obsRbReader.Close()
		m.obsRbReader = nil
	}
	// 3. Release BPF objects
	if m.objs != nil {
		_ = m.objs.Close()
		m.objs = nil
	}
}

func makePubsubTopicKey(pid uint32, side uint8, topic string) pubsub_probePubsubTopicKey {
	key := pubsub_probePubsubTopicKey{Pid: pid, Side: side}
	for i := 0; i < len(topic) && i < PubsubTopicMaxLen; i++ {
		key.Topic[i] = int8(topic[i])
	}
	return key
}

func validatePubsubTopicName(topic string) error {
	if len(topic) == 0 || len(topic) >= PubsubTopicMaxLen || bytes.IndexByte([]byte(topic), 0) >= 0 {
		return fmt.Errorf("topic 长度或终止符非法")
	}
	return nil
}

func buildPubsubPolicyEntries(targets []PubsubAttachTarget) ([]PubsubAttachTarget, map[pubsub_probePubsubTopicKey]uint8, error) {
	policies := make(map[pubsub_probePubsubTopicKey]uint8)
	normalized := make([]PubsubAttachTarget, 0, len(targets))
	seen := make(map[uint32]bool, len(targets))

	for _, t := range targets {
		if t.PID == 0 || t.ProcessID == 0 || seen[t.PID] {
			return nil, nil, fmt.Errorf("发布目标无效或重复 PID %d", t.PID)
		}
		if t.ModeFlags == 0 {
			if len(t.Topics) == 0 {
				return nil, nil, fmt.Errorf("发布目标 PID %d 缺少授权模式或 topic 白名单", t.PID)
			}
			t.ModeFlags = PubsubModeContractPub
		}
		if (t.ModeFlags&PubsubModeContractPub) != 0 && (t.ModeFlags&(PubsubModeBlindPub|PubsubModeBlindSub)) == 0 && len(t.Topics) == 0 {
			return nil, nil, fmt.Errorf("仅契约模式 PID %d 缺少 topic 白名单", t.PID)
		}
		seen[t.PID] = true
		normalized = append(normalized, t)

		// Precedence: CONTRACT_EXEMPT (1) > USER_PROMOTED (2) > DEFAULT_DOWNSAMPLE (3)
		for _, topic := range t.DefaultDownsampleTopics {
			if err := validatePubsubTopicName(topic); err != nil {
				continue
			}
			for _, side := range []uint8{PubsubSidePub, PubsubSideDeliver} {
				k := makePubsubTopicKey(t.PID, side, topic)
				if _, exists := policies[k]; !exists {
					policies[k] = PubsubPolicyDefaultDownsample
				}
			}
		}
		for _, topic := range t.PromotedTopics {
			if err := validatePubsubTopicName(topic); err != nil {
				return nil, nil, err
			}
			for _, side := range []uint8{PubsubSidePub, PubsubSideDeliver} {
				k := makePubsubTopicKey(t.PID, side, topic)
				if policies[k] != PubsubPolicyContractExempt {
					policies[k] = PubsubPolicyUserPromoted
				}
			}
		}
		for _, topic := range t.Topics {
			if err := validatePubsubTopicName(topic); err != nil {
				return nil, nil, err
			}
			k := makePubsubTopicKey(t.PID, PubsubSidePub, topic)
			policies[k] = PubsubPolicyContractExempt
		}
	}
	return normalized, policies, nil
}

// pubsubTopicKeys kept for backward compatibility with existing unit tests.
func pubsubTopicKeys(targets []PubsubAttachTarget) (map[pubsub_probePubsubTopicKey]bool, error) {
	_, policies, err := buildPubsubPolicyEntries(targets)
	if err != nil {
		return nil, err
	}
	out := make(map[pubsub_probePubsubTopicKey]bool, len(policies))
	for k := range policies {
		out[k] = true
	}
	return out, nil
}
