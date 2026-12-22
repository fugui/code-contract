package transport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/dophi_pubsub"
	"code-contract/pkg/ebpf"
)

// ErrObservationBufferFull is returned by an observation FrameSink when the bounded low-priority buffer drops a frame.
var ErrObservationBufferFull = errors.New("transport: observation buffer full")

// DefaultObservationNoisePatterns defines ADR-46 D2.2 default dual-side (PUB+SUB) heartbeat/device/event-hub rules.
var DefaultObservationNoisePatterns = []string{
	"AllProcessInfo",
	"ProcessInfo",
	"SWP_EH_EVENT",
	"GV*",
	"TC*",
	"OCP*",
}

// DefaultKernelDownsampleExactTopics are exact topic names pre-seeded into the kernel policy map as DEFAULT_DOWNSAMPLE.
var DefaultKernelDownsampleExactTopics = []string{
	"AllProcessInfo",
	"ProcessInfo",
	"SWP_EH_EVENT",
}

const defaultP2ABIErrThreshold = 3

// DataWithTraceDecoded aliases the canonical SWP DataWithTrace decoded structure.
type DataWithTraceDecoded = dophi_pubsub.DataWithTraceDecoded

// DecodeDataWithTrace decodes serialized SWP DataWithTrace protobuf bytes via the canonical pure Go implementation.
func DecodeDataWithTrace(wire []byte) (DataWithTraceDecoded, error) {
	return dophi_pubsub.DecodeDataWithTrace(wire)
}

// PubsubCaptureConfig configures PubsubCaptureController.
type PubsubCaptureConfig struct {
	ProcRoot          string
	RootPath          string
	EbpfMgr           *ebpf.Manager
	AttachHook        func(pid uint32, topics []string) (io.Closer, error)
	AttachHookEx      func(pid uint32, hook ebpf.PubsubHookKind, topics []string) (io.Closer, error)
	ProbeCheckHook    func() (bool, string)
	P2ABIErrThreshold int
}

// PubsubSessionOptions configures a unified contract + blind observation capture session (ADR-46 D1/D2).
type PubsubSessionOptions struct {
	ContractTargets    []agentproto.EventTarget
	BlindObservation   bool
	ObservationTargets []agentproto.ObservationTarget
	PromotedTopics     []string
	NoisePatterns      []string
	RateConfig         ebpf.PubsubRateConfig
	ContractSink       FrameSink
	ObservationSink    FrameSink
}

// PubsubSessionStartReport summarizes per-PID hook attachment and P-2 degradation status.
type PubsubSessionStartReport struct {
	DegradedP2 map[uint32]string
}

type obsStatKey struct {
	pid   uint32
	topic string
	side  string
}

type obsStatCounters struct {
	preSampleHits    uint64
	activeSuppressed uint64
	agentBufferDrops uint64
	emittedCount     uint64
	prefixSeen       uint64
	prefixSuppressed uint64
}

// PubsubCaptureController manages P-1 (PUBSUB_ProduceDataOneWay) + P-2 (pubsubSubscribePassiveProc)
// uprobe capture, 0x09 contract emission, and 0x0A blind observation emission.
type PubsubCaptureController struct {
	mu                sync.Mutex
	cfg               PubsubCaptureConfig
	mgr               *ebpf.PubsubManager
	hookLinks         map[ebpf.PubsubLinkKey]io.Closer
	whitelist         map[uint32]agentproto.EventTarget
	obsTargets        map[uint32]agentproto.ObservationTarget
	blindEnabled      bool
	promotedTopics    map[string]bool
	noisePatterns     []string
	sampleEveryN      uint32
	sessionID         uint64
	sink              FrameSink
	obsSink           FrameSink
	probeReady        bool
	probeDetail       string
	degradedFlag      bool
	p2ABIErrThreshold int
	p2ABIErrCount     map[uint32]int
	p2Degraded        map[uint32]string
	p2Verified        map[uint32]bool
	obsStats          map[obsStatKey]*obsStatCounters
	sourceSeq         atomic.Uint64
}

// NewPubsubCaptureController creates a PubsubCaptureController with zero uprobe mounts.
func NewPubsubCaptureController(cfg PubsubCaptureConfig) *PubsubCaptureController {
	if cfg.ProcRoot == "" {
		cfg.ProcRoot = "/proc"
	}
	thresh := cfg.P2ABIErrThreshold
	if thresh <= 0 {
		thresh = defaultP2ABIErrThreshold
	}
	c := &PubsubCaptureController{
		cfg:               cfg,
		mgr:               ebpf.NewPubsubManager(),
		whitelist:         make(map[uint32]agentproto.EventTarget),
		obsTargets:        make(map[uint32]agentproto.ObservationTarget),
		promotedTopics:    make(map[string]bool),
		p2ABIErrThreshold: thresh,
		p2ABIErrCount:     make(map[uint32]int),
		p2Degraded:        make(map[uint32]string),
		p2Verified:        make(map[uint32]bool),
		obsStats:          make(map[obsStatKey]*obsStatCounters),
		sampleEveryN:      ebpf.DefaultPubsubRateSampleEveryN,
	}
	c.probeReady, c.probeDetail = c.evaluateReadinessLocked()
	return c
}

// Manager exposes the underlying PubsubManager for diagnostics and test hooks.
func (c *PubsubCaptureController) Manager() *ebpf.PubsubManager {
	return c.mgr
}

func (c *PubsubCaptureController) evaluateReadinessLocked() (bool, string) {
	if c.degradedFlag {
		return false, c.probeDetail
	}
	if c.cfg.ProbeCheckHook != nil {
		return c.cfg.ProbeCheckHook()
	}
	if c.cfg.EbpfMgr != nil {
		hasCaps, missing, detail := c.cfg.EbpfMgr.CheckCapabilities()
		if !hasCaps {
			return false, fmt.Sprintf("缺少 eBPF 特权 (%v): %s", missing, detail)
		}
	}
	if _, err := ebpf.LoadPubsubProbeSpec(); err != nil {
		return false, fmt.Sprintf("加载 pubsub_probe 失败: %v", err)
	}
	return true, "PUBSUB_ProduceDataOneWay + pubsubSubscribePassiveProc uprobe ready"
}

// ProbeReady reports whether pubsub uprobe capture is ready or degraded.
func (c *PubsubCaptureController) ProbeReady() (bool, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.degradedFlag {
		return false, c.probeDetail
	}
	return c.evaluateReadinessLocked()
}

// SupportedMountPoints dynamically declares available mount points for HandshakeResp (ADR-46 D5).
func (c *PubsubCaptureController) SupportedMountPoints() []string {
	return []string{
		agentproto.PubsubMountPointProduceOneWay,
		agentproto.PubsubMountPointSubscribePassive,
	}
}

// P2DegradedPIDs returns a snapshot of PIDs whose P-2 hook was degraded while preserving P-1.
func (c *PubsubCaptureController) P2DegradedPIDs() map[uint32]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[uint32]string, len(c.p2Degraded))
	for k, v := range c.p2Degraded {
		out[k] = v
	}
	return out
}

// PrecheckSymbols performs a read-only symbol precheck on target PIDs during ARMED phase
// (zero uprobe mounts; checks architecture/lib/symbol/anon-PMU only, never inspects runtime ucTopicNameLen).
func (c *PubsubCaptureController) PrecheckSymbols(pids []uint32) (bool, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfg.ProbeCheckHook != nil {
		ready, detail := c.cfg.ProbeCheckHook()
		c.degradedFlag = !ready
		c.probeReady = ready
		c.probeDetail = detail
		return ready, detail
	}
	if c.cfg.EbpfMgr != nil {
		hasCaps, missing, detail := c.cfg.EbpfMgr.CheckCapabilities()
		if !hasCaps {
			c.degradedFlag = true
			c.probeReady = false
			c.probeDetail = fmt.Sprintf("缺少 eBPF 特权 (%v): %s", missing, detail)
			return false, c.probeDetail
		}
	}
	if _, err := ebpf.LoadPubsubProbeSpec(); err != nil {
		c.degradedFlag = true
		c.probeReady = false
		c.probeDetail = fmt.Sprintf("加载 pubsub_probe 失败: %v", err)
		return false, c.probeDetail
	}
	if err := c.mgr.CheckAnonPMU(); err != nil {
		c.degradedFlag = true
		c.probeReady = false
		c.probeDetail = err.Error()
		return false, c.probeDetail
	}

	var nonZeroPIDs []uint32
	for _, pid := range pids {
		if pid > 0 {
			nonZeroPIDs = append(nonZeroPIDs, pid)
		}
	}
	if len(nonZeroPIDs) == 0 {
		c.degradedFlag = false
		c.probeReady = true
		c.probeDetail = "PUBSUB_ProduceDataOneWay + pubsubSubscribePassiveProc uprobe ready"
		return true, c.probeDetail
	}

	var lastErr error
	for _, pid := range nonZeroPIDs {
		soPath, err := FindPubsubLibraryPath(c.cfg.ProcRoot, pid)
		if err != nil {
			lastErr = err
			continue
		}
		offset, err := ResolvePubsubSymbolOffset(soPath)
		if err != nil {
			lastErr = err
			continue
		}
		subOffset, subErr := ResolvePubsubSubscribePassiveOffset(soPath)
		c.degradedFlag = false
		c.probeReady = true
		if subErr == nil {
			c.probeDetail = fmt.Sprintf("P-1(%s+0x%x) + P-2(+0x%x) symbols ready", soPath, offset, subOffset)
		} else {
			c.probeDetail = fmt.Sprintf("P-1(%s+0x%x) ready; P-2 degraded (%v)", soPath, offset, subErr)
		}
		return true, c.probeDetail
	}

	c.degradedFlag = true
	c.probeReady = false
	c.probeDetail = fmt.Sprintf("PUBSUB_ProduceDataOneWay precheck failed: %v", lastErr)
	return false, c.probeDetail
}

// Stats returns aggregated pubsub_stats_map counters from PubsubManager.
func (c *PubsubCaptureController) Stats() ebpf.PubsubStats {
	if c == nil || c.mgr == nil {
		return ebpf.PubsubStats{}
	}
	return c.mgr.Stats()
}

// ActiveLinkCount returns the number of currently attached uprobe links (must be 0 during ARMED).
func (c *PubsubCaptureController) ActiveLinkCount() int {
	c.mu.Lock()
	hookCnt := len(c.hookLinks)
	c.mu.Unlock()
	return hookCnt + c.mgr.ActiveLinkCount()
}

// StartCapture 仅用于一个发布者的直接采集（向后兼容）。
func (c *PubsubCaptureController) StartCapture(ctx context.Context, sessionID uint64, processIDs []uint64, pids []uint32, topics []string, sink FrameSink) error {
	if len(processIDs) != 1 || len(pids) != 1 {
		return fmt.Errorf("多个发布者需要独立 topic 列表")
	}
	return c.StartTargets(ctx, sessionID, []agentproto.EventTarget{{ProcessID: processIDs[0], PIDs: pids, Topics: topics}}, sink)
}

// StartTargets 收到的目标已逐个完成身份检查，每个 PID 只挂载一次（仅契约模式，向后兼容）。
func (c *PubsubCaptureController) StartTargets(ctx context.Context, sessionID uint64, selection []agentproto.EventTarget, sink FrameSink) error {
	_, err := c.StartSession(ctx, sessionID, PubsubSessionOptions{
		ContractTargets:  selection,
		BlindObservation: false,
		ContractSink:     sink,
	})
	return err
}

// StartSession launches unified P-1 contract + P-1/P-2 blind observation capture enforcing the ADR-46 D1 matrix.
func (c *PubsubCaptureController) StartSession(ctx context.Context, sessionID uint64, opts PubsubSessionOptions) (PubsubSessionStartReport, error) {
	if err := c.StopCapture(ctx); err != nil {
		return PubsubSessionStartReport{}, err
	}
	report := PubsubSessionStartReport{
		DegradedP2: make(map[uint32]string),
	}

	c.mu.Lock()
	c.sessionID = sessionID
	c.sink = opts.ContractSink
	c.obsSink = opts.ObservationSink
	if c.obsSink == nil {
		c.obsSink = opts.ContractSink
	}
	c.blindEnabled = opts.BlindObservation
	c.promotedTopics = make(map[string]bool, len(opts.PromotedTopics))
	for _, topic := range opts.PromotedTopics {
		t := strings.TrimSpace(topic)
		if t != "" {
			c.promotedTopics[t] = true
		}
	}
	if len(opts.NoisePatterns) > 0 {
		c.noisePatterns = append([]string(nil), opts.NoisePatterns...)
	} else {
		c.noisePatterns = append([]string(nil), DefaultObservationNoisePatterns...)
	}
	rc := opts.RateConfig.Normalize()
	c.sampleEveryN = rc.SampleEveryN
	c.p2ABIErrCount = make(map[uint32]int)
	c.p2Degraded = make(map[uint32]string)
	c.p2Verified = make(map[uint32]bool)
	c.obsStats = make(map[obsStatKey]*obsStatCounters)
	c.sourceSeq.Store(0)

	fail := func(err error) (PubsubSessionStartReport, error) {
		c.degradedFlag = true
		c.probeReady = false
		c.probeDetail = err.Error()
		c.stopLocked()
		c.mu.Unlock()
		return report, err
	}

	type mergedPIDTarget struct {
		processID uint64
		pid       uint32
		modeFlags uint32
		topics    []string
	}
	mergedByPID := make(map[uint32]*mergedPIDTarget)
	var pidOrder []uint32

	// 1. Register contract targets (P-1 contract whitelist; auto_publisher_heal NEVER gets blind mode!)
	for _, t := range opts.ContractTargets {
		if len(t.PIDs) != 1 || t.PIDs[0] == 0 || t.ProcessID == 0 || len(t.Topics) == 0 {
			return fail(fmt.Errorf("发布目标缺失身份或白名单"))
		}
		pid := t.PIDs[0]
		if _, ok := c.whitelist[pid]; ok {
			return fail(fmt.Errorf("重复 PID %d", pid))
		}
		c.whitelist[pid] = t
		m := &mergedPIDTarget{
			processID: t.ProcessID,
			pid:       pid,
			modeFlags: ebpf.PubsubModeContractPub,
			topics:    append([]string(nil), t.Topics...),
		}
		mergedByPID[pid] = m
		pidOrder = append(pidOrder, pid)
	}

	// 2. Register blind observation targets ONLY when BlindObservation == true
	if opts.BlindObservation {
		for _, ot := range opts.ObservationTargets {
			if len(ot.PIDs) == 0 || ot.ProcessID == 0 || (!ot.AllowPub && !ot.AllowSub) {
				continue
			}
			for _, pid := range ot.PIDs {
				if pid == 0 {
					continue
				}
				if _, dup := c.obsTargets[pid]; dup {
					continue
				}
				otCopy := ot
				otCopy.PIDs = []uint32{pid}
				c.obsTargets[pid] = otCopy
				m, exists := mergedByPID[pid]
				if !exists {
					m = &mergedPIDTarget{
						processID: ot.ProcessID,
						pid:       pid,
					}
					mergedByPID[pid] = m
					pidOrder = append(pidOrder, pid)
				}
				if ot.AllowPub {
					m.modeFlags |= ebpf.PubsubModeBlindPub
				}
				if ot.AllowSub {
					m.modeFlags |= ebpf.PubsubModeBlindSub
				}
			}
		}
	}

	if len(pidOrder) == 0 {
		c.mu.Unlock()
		return report, nil
	}

	exactNoise := extractExactNoiseTopics(c.noisePatterns)
	var targets []ebpf.PubsubAttachTarget

	for _, pid := range pidOrder {
		m := mergedByPID[pid]
		needP1 := (m.modeFlags & (ebpf.PubsubModeContractPub | ebpf.PubsubModeBlindPub)) != 0
		needP2 := (m.modeFlags & ebpf.PubsubModeBlindSub) != 0

		if c.cfg.AttachHookEx != nil || c.cfg.AttachHook != nil {
			attachOne := func(hook ebpf.PubsubHookKind) (io.Closer, error) {
				if c.cfg.AttachHookEx != nil {
					return c.cfg.AttachHookEx(pid, hook, m.topics)
				}
				if hook == ebpf.PubsubHookProduceOneWay {
					return c.cfg.AttachHook(pid, m.topics)
				}
				return c.cfg.AttachHook(pid, nil)
			}
			if c.hookLinks == nil {
				c.hookLinks = make(map[ebpf.PubsubLinkKey]io.Closer)
			}
			p1OK := false
			if needP1 {
				lk, err := attachOne(ebpf.PubsubHookProduceOneWay)
				if err != nil {
					return fail(err)
				}
				if lk != nil {
					c.hookLinks[ebpf.PubsubLinkKey{PID: pid, Hook: ebpf.PubsubHookProduceOneWay}] = lk
				}
				p1OK = true
			}
			if needP2 {
				lk, err := attachOne(ebpf.PubsubHookSubscribePassive)
				if err != nil {
					if p1OK {
						c.p2Degraded[pid] = err.Error()
						report.DegradedP2[pid] = err.Error()
					} else {
						return fail(err)
					}
				} else if lk != nil {
					c.hookLinks[ebpf.PubsubLinkKey{PID: pid, Hook: ebpf.PubsubHookSubscribePassive}] = lk
				}
			}
			continue
		}

		path, err := FindPubsubLibraryPath(c.cfg.ProcRoot, pid)
		if err != nil {
			return fail(err)
		}
		var pubOffset, subOffset uint64
		if needP1 {
			pubOffset, err = ResolvePubsubSymbolOffset(path)
			if err != nil {
				return fail(err)
			}
		}
		if needP2 {
			subOffset, err = ResolvePubsubSubscribePassiveOffset(path)
			if err != nil {
				// P-2 missing symbol -> degrade P-2 while preserving P-1 (ADR-46 D1.3)
				m.modeFlags &^= ebpf.PubsubModeBlindSub
				c.p2Degraded[pid] = err.Error()
				report.DegradedP2[pid] = err.Error()
				if !needP1 {
					return fail(err)
				}
			}
		}
		targets = append(targets, ebpf.PubsubAttachTarget{
			ProcessID:               m.processID,
			SessionID:               sessionID,
			PID:                     pid,
			SoPath:                  path,
			Offset:                  pubOffset,
			SubOffset:               subOffset,
			ModeFlags:               m.modeFlags,
			Topics:                  m.topics,
			PromotedTopics:          opts.PromotedTopics,
			DefaultDownsampleTopics: exactNoise,
		})
	}
	c.mu.Unlock()

	if len(targets) > 0 {
		mgrReport, err := c.mgr.StartCaptureWithOptions(
			targets,
			ebpf.PubsubCaptureOptions{
				RateConfig:     rc,
				AllowP2Degrade: true,
			},
			c.HandleRawEvent,
			c.HandleRawEvent,
		)
		if err != nil {
			c.mu.Lock()
			return fail(err)
		}
		c.mu.Lock()
		for pid, msg := range mgrReport.DegradedP2 {
			c.p2Degraded[pid] = msg
			report.DegradedP2[pid] = msg
		}
		c.mu.Unlock()
	}

	c.mu.Lock()
	c.degradedFlag = false
	c.probeReady = true
	c.probeDetail = "PUBSUB_ProduceDataOneWay + pubsubSubscribePassiveProc uprobe active"
	c.mu.Unlock()
	return report, nil
}

// HandleRawEvent filters, validates runtime P-2 ABI, decodes DataWithTrace (V-5 stripped),
// and emits either 0x09 EventContractEvent or 0x0A EventPubsubObservation to its dedicated sink.
func (c *PubsubCaptureController) HandleRawEvent(evt ebpf.PubsubUprobeEvent) {
	c.mu.Lock()
	if c.sessionID != evt.SessionID || c.sessionID == 0 {
		c.mu.Unlock()
		return
	}

	// Runtime P-2 ABI verification & automatic per-PID P-2 degradation preserving P-1 (ADR-46 D1.2)
	if evt.Side == ebpf.PubsubSideDeliver && evt.ABIErr != ebpf.PubsubABIOK {
		c.p2ABIErrCount[evt.PID]++
		cnt := c.p2ABIErrCount[evt.PID]
		thresh := c.p2ABIErrThreshold
		if cnt >= thresh {
			if _, already := c.p2Degraded[evt.PID]; !already {
				c.p2Degraded[evt.PID] = fmt.Sprintf("P-2 runtime ABI check failed %d consecutive times (code=%d), degraded to P-1 only", cnt, evt.ABIErr)
				key := ebpf.PubsubLinkKey{PID: evt.PID, Hook: ebpf.PubsubHookSubscribePassive}
				if lk := c.hookLinks[key]; lk != nil {
					_ = lk.Close()
					delete(c.hookLinks, key)
				}
				if ot, ok := c.obsTargets[evt.PID]; ok {
					ot.AllowSub = false
					c.obsTargets[evt.PID] = ot
				}
			}
			c.mu.Unlock()
			c.mgr.DegradeP2ForPID(evt.PID)
			return
		}
		c.mu.Unlock()
		return
	}
	if evt.Side == ebpf.PubsubSideDeliver && evt.ABIErr == ebpf.PubsubABIOK {
		c.p2ABIErrCount[evt.PID] = 0
		c.p2Verified[evt.PID] = true
	}

	contractTarget, hasContract := c.whitelist[evt.PID]
	obsTarget, hasObs := c.obsTargets[evt.PID]
	blindEnabled := c.blindEnabled
	contractSink := c.sink
	obsSink := c.obsSink
	procRoot := c.cfg.ProcRoot
	rootPath := c.cfg.RootPath
	isPromoted := c.promotedTopics[evt.Topic]
	noisePatterns := c.noisePatterns
	sampleN := c.sampleEveryN
	c.mu.Unlock()

	sideStr := "PUB"
	if evt.Side == ebpf.PubsubSideDeliver {
		sideStr = "DELIVER"
	}

	// Route 1: Contract PUB channel (0x09)
	contractAllowed := evt.Side == ebpf.PubsubSidePub &&
		hasContract &&
		evt.ProcessID == contractTarget.ProcessID &&
		slices.Contains(contractTarget.Topics, evt.Topic) &&
		(contractTarget.ExpectedUID == nil || *contractTarget.ExpectedUID == evt.UID)

	if contractAllowed {
		if contractSink == nil {
			return
		}
		envStatus, payloadBytes, traceID, spanID, fatherSpanID := decodeEnvelopeV5(evt.Data)
		procName := readProcComm(procRoot, evt.PID)
		capturedAtNs := time.Now().UnixNano()
		frame := agentproto.ContractEventFrame{
			Topic:            evt.Topic,
			BindingIDs:       contractTarget.BindingIDs[evt.Topic],
			SourceSeq:        c.sourceSeq.Add(1),
			Side:             "PUB",
			EnvelopeStatus:   envStatus,
			RawDataWithTrace: evt.Data,
			PayloadBytes:     payloadBytes,
			TraceID:          traceID,
			SpanID:           spanID,
			FatherSpanID:     fatherSpanID,
			PID:              evt.PID,
			TID:              evt.TID,
			ProcessName:      procName,
			TenantRoot:       rootPath,
			UID:              evt.UID,
			Truncated:        evt.Truncated,
			OrigLen:          evt.OrigLen,
			CapturedAtNs:     capturedAtNs,
		}
		envBytes, err := agentproto.EncodeContractEventEnvelope(evt.SessionID, evt.ProcessID, frame)
		if err != nil {
			return
		}
		hdr, body, err := agentproto.UnmarshalEnvelope(envBytes)
		if err != nil {
			return
		}
		_ = contractSink.PushFrame(hdr, body)
		return
	}

	// Route 2: Blind observation channel (0x0A) — strictly gated by BlindObservation + per-PID side permission
	if !blindEnabled || !hasObs {
		return
	}
	if evt.ProcessID != obsTarget.ProcessID {
		return
	}
	if obsTarget.ExpectedUID != nil && *obsTarget.ExpectedUID != evt.UID {
		return
	}
	if evt.Side == ebpf.PubsubSidePub && !obsTarget.AllowPub {
		return
	}
	if evt.Side == ebpf.PubsubSideDeliver && !obsTarget.AllowSub {
		return
	}
	if obsSink == nil {
		return
	}

	// Apply userspace prefix-rule downsampling (GV*, TC*, OCP*) on PUB & DELIVER when not promoted
	effectiveSampleRate := evt.SampleRate
	if effectiveSampleRate == 0 {
		effectiveSampleRate = 1
	}
	effectiveSuppressed := evt.SuppressedCount

	c.mu.Lock()
	skey := obsStatKey{pid: evt.PID, topic: evt.Topic, side: sideStr}
	st := c.obsStats[skey]
	if st == nil {
		st = &obsStatCounters{}
		c.obsStats[skey] = st
	}
	st.preSampleHits += 1 + evt.SuppressedCount
	st.activeSuppressed += evt.SuppressedCount

	userspaceDropped := false
	if !isPromoted && effectiveSampleRate == 1 && matchesPrefixNoisePattern(evt.Topic, noisePatterns) && sampleN > 1 {
		st.prefixSeen++
		if (st.prefixSeen % uint64(sampleN)) != 1 {
			st.activeSuppressed++
			st.prefixSuppressed++
			userspaceDropped = true
		} else {
			effectiveSampleRate = sampleN
			effectiveSuppressed += st.prefixSuppressed
			st.prefixSuppressed = 0
		}
	}
	c.mu.Unlock()

	if userspaceDropped {
		// Best-effort push down to kernel map so future hits are suppressed before ringbuf reserve
		_ = c.mgr.SetTopicPolicy(evt.PID, evt.Side, evt.Topic, ebpf.PubsubPolicyDefaultDownsample)
		return
	}

	// V-5: traceId/spanId/fatherSpanId are decoded SOLELY from stripped DataWithTrace (never extern head!)
	envStatus, payloadBytes, traceID, spanID, fatherSpanID := decodeEnvelopeV5(evt.Data)

	var shaBytes []byte
	if envStatus == agentproto.EnvelopeStatusOK && len(payloadBytes) > 0 {
		shaBytes = payloadBytes
	} else {
		shaBytes = evt.Data
	}
	sum := sha256.Sum256(shaBytes)
	procName := readProcComm(procRoot, evt.PID)
	capturedAtNs := time.Now().UnixNano()
	origLen := evt.OrigLen
	if origLen == 0 && len(evt.Data) > 0 {
		origLen = uint32(len(evt.Data))
	}

	obsFrame := agentproto.PubsubObservationFrame{
		SourceSeq:        c.sourceSeq.Add(1),
		ArchProcessID:    obsTarget.ArchProcessID,
		Side:             sideStr,
		Topic:            evt.Topic,
		TopicID:          evt.TopicID,
		PID:              evt.PID,
		TID:              evt.TID,
		UID:              evt.UID,
		ProcessName:      procName,
		EnvelopeStatus:   envStatus,
		RawDataWithTrace: evt.Data,
		PayloadBytes:     payloadBytes,
		PayloadSHA256:    hex.EncodeToString(sum[:]),
		OrigLen:          origLen,
		Truncated:        evt.Truncated,
		TraceID:          traceID,
		SpanID:           spanID,
		FatherSpanID:     fatherSpanID,
		SampleRate:       effectiveSampleRate,
		SuppressedCount:  effectiveSuppressed,
		CapturedAtNs:     capturedAtNs,
	}
	envBytes, err := agentproto.EncodePubsubObservationEnvelope(evt.SessionID, evt.ProcessID, obsFrame)
	if err != nil {
		return
	}
	hdr, body, err := agentproto.UnmarshalEnvelope(envBytes)
	if err != nil {
		return
	}
	if pushErr := obsSink.PushFrame(hdr, body); pushErr != nil {
		c.mu.Lock()
		if st := c.obsStats[skey]; st != nil {
			st.agentBufferDrops++
		}
		c.mu.Unlock()
		return
	}
	c.mu.Lock()
	if st := c.obsStats[skey]; st != nil {
		st.emittedCount++
	}
	c.mu.Unlock()
}

// decodeEnvelopeV5 decodes DataWithTrace strictly distinguishing OK / EMPTY_RAW / DECODE_FAILED (ADR-46 D7.2).
// On DECODE_FAILED, PayloadBytes is strictly nil (never raw undecoded bytes!) and trace fields are 0.
func decodeEnvelopeV5(dataWithTrace []byte) (status string, payloadBytes []byte, traceID, spanID, fatherSpanID uint64) {
	decoded, err := DecodeDataWithTrace(dataWithTrace)
	if err != nil {
		return agentproto.EnvelopeStatusDecodeFailed, nil, 0, 0, 0
	}
	if len(decoded.RawData) == 0 {
		return agentproto.EnvelopeStatusEmptyRaw, nil, decoded.TraceID, decoded.SpanID, decoded.FatherSpanID
	}
	return agentproto.EnvelopeStatusOK, decoded.RawData, decoded.TraceID, decoded.SpanID, decoded.FatherSpanID
}

// SuppressionSummary returns per-(pid, topic, side) suppression counters and session totals (ADR-46 D2).
func (c *PubsubCaptureController) SuppressionSummary(agentBufferDropped, drainTimeoutDrops uint64) ([]agentproto.ObservationSuppressionEntry, agentproto.ObservationStatsTotals) {
	kStats := c.Stats()
	var kRateEntries []ebpf.PubsubRateEntry
	if c != nil && c.mgr != nil {
		kRateEntries = c.mgr.RateStats()
	}

	c.mu.Lock()
	merged := make(map[obsStatKey]*agentproto.ObservationSuppressionEntry, len(c.obsStats)+len(kRateEntries))
	for k, st := range c.obsStats {
		merged[k] = &agentproto.ObservationSuppressionEntry{
			PID:                 k.pid,
			Topic:               k.topic,
			Side:                k.side,
			PreSampleHits:       st.preSampleHits,
			ActiveSuppressed:    st.activeSuppressed,
			AgentBufferDrops:    st.agentBufferDrops,
			SampledOnlyEstimate: st.activeSuppressed > 0,
		}
	}
	c.mu.Unlock()

	// Reconcile per-(pid, side, topic) kernel pubsub_rate_map counters so trailing suppressed hits
	// before StopCapture are never lost from per-topic entries (ADR-46 D2.2).
	for _, kr := range kRateEntries {
		sideStr := "PUB"
		if kr.Side == ebpf.PubsubSideDeliver {
			sideStr = "DELIVER"
		}
		k := obsStatKey{pid: kr.PID, topic: kr.Topic, side: sideStr}
		e := merged[k]
		if e == nil {
			e = &agentproto.ObservationSuppressionEntry{
				PID:   kr.PID,
				Topic: kr.Topic,
				Side:  sideStr,
			}
			merged[k] = e
		}
		if kr.TotalHits > e.PreSampleHits {
			e.PreSampleHits = kr.TotalHits
		}
		if kr.TotalSuppressed > e.ActiveSuppressed {
			e.ActiveSuppressed = kr.TotalSuppressed
		}
		if e.ActiveSuppressed > 0 {
			e.SampledOnlyEstimate = true
		}
	}

	entries := make([]agentproto.ObservationSuppressionEntry, 0, len(merged))
	var totals agentproto.ObservationStatsTotals
	for _, e := range merged {
		entries = append(entries, *e)
		totals.PreSampleHits += e.PreSampleHits
		totals.ActiveSuppressed += e.ActiveSuppressed
		totals.AgentBufferDrops += e.AgentBufferDrops
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].PID != entries[j].PID {
			return entries[i].PID < entries[j].PID
		}
		if entries[i].Topic != entries[j].Topic {
			return entries[i].Topic < entries[j].Topic
		}
		return entries[i].Side < entries[j].Side
	})

	if kStats.ObsPreHits > totals.PreSampleHits {
		totals.PreSampleHits = kStats.ObsPreHits
	}
	if kStats.ObsSuppressed > totals.ActiveSuppressed {
		totals.ActiveSuppressed = kStats.ObsSuppressed
	}
	totals.KernelRingbufDrops = kStats.ObsDropped
	if agentBufferDropped > totals.AgentBufferDrops {
		totals.AgentBufferDrops = agentBufferDropped
	}
	totals.DrainTimeoutDrops = drainTimeoutDrops
	return entries, totals
}

func extractExactNoiseTopics(patterns []string) []string {
	var out []string
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" || strings.Contains(p, "*") {
			continue
		}
		out = append(out, p)
	}
	return out
}

func matchesPrefixNoisePattern(topic string, patterns []string) bool {
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.HasSuffix(p, "*") {
			prefix := strings.TrimSuffix(p, "*")
			if prefix != "" && strings.HasPrefix(topic, prefix) {
				return true
			}
		} else if topic == p {
			return true
		}
	}
	return false
}

func readProcComm(procRoot string, pid uint32) string {
	if pid == 0 {
		return ""
	}
	if procRoot == "" {
		procRoot = "/proc"
	}
	b, err := os.ReadFile(filepath.Join(procRoot, fmt.Sprintf("%d", pid), "comm"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// RemoveTarget 按会话及进程撤下发布者与盲录观测目标（同步卸载该 PID 的 P-1 与 P-2 链接），丢弃剩余在途帧。
func (c *PubsubCaptureController) RemoveTarget(session, process uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if session != c.sessionID {
		return
	}
	pidsToRemove := map[uint32]bool{}
	for pid, target := range c.whitelist {
		if target.ProcessID == process {
			delete(c.whitelist, pid)
			pidsToRemove[pid] = true
		}
	}
	for pid, target := range c.obsTargets {
		if target.ProcessID == process {
			delete(c.obsTargets, pid)
			pidsToRemove[pid] = true
		}
	}
	for pid := range pidsToRemove {
		for key, lk := range c.hookLinks {
			if key.PID != pid {
				continue
			}
			if lk != nil {
				_ = lk.Close()
			}
			delete(c.hookLinks, key)
		}
		c.mgr.RemovePID(pid)
	}
}

// StopCapture idempotently detaches pubsub uprobes (P-1 & P-2).
func (c *PubsubCaptureController) StopCapture(_ context.Context) error {
	c.mu.Lock()
	c.stopLocked()
	c.mu.Unlock()
	return c.mgr.StopCapture()
}

// Purge idempotently clears all pubsub uprobes and state.
func (c *PubsubCaptureController) Purge() error {
	c.mu.Lock()
	c.stopLocked()
	c.degradedFlag = false
	c.probeReady, c.probeDetail = c.evaluateReadinessLocked()
	c.mu.Unlock()
	return c.mgr.Purge()
}

func (c *PubsubCaptureController) stopLocked() {
	for _, lk := range c.hookLinks {
		if lk != nil {
			_ = lk.Close()
		}
	}
	c.hookLinks = nil
	c.whitelist = make(map[uint32]agentproto.EventTarget)
	c.obsTargets = make(map[uint32]agentproto.ObservationTarget)
	c.blindEnabled = false
}
