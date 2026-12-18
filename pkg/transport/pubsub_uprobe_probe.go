package transport

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/dophi_pubsub"
	"code-contract/pkg/ebpf"
)

// DataWithTraceDecoded aliases the canonical SWP DataWithTrace decoded structure.
type DataWithTraceDecoded = dophi_pubsub.DataWithTraceDecoded

// DecodeDataWithTrace decodes serialized SWP DataWithTrace protobuf bytes via the canonical pure Go implementation.
func DecodeDataWithTrace(wire []byte) (DataWithTraceDecoded, error) {
	return dophi_pubsub.DecodeDataWithTrace(wire)
}

// PubsubCaptureConfig configures PubsubCaptureController.
type PubsubCaptureConfig struct {
	ProcRoot       string
	RootPath       string
	EbpfMgr        *ebpf.Manager
	AttachHook     func(pid uint32, topics []string) (io.Closer, error)
	ProbeCheckHook func() (bool, string)
}

// PubsubCaptureController manages PUBSUB_ProduceDataOneWay uprobe capture and 0x09 envelope emission.
type PubsubCaptureController struct {
	mu           sync.Mutex
	cfg          PubsubCaptureConfig
	mgr          *ebpf.PubsubManager
	hookLinks    map[uint32]io.Closer
	whitelist    map[uint32]agentproto.EventTarget
	sessionID    uint64
	sink         FrameSink
	probeReady   bool
	probeDetail  string
	degradedFlag bool
}

// NewPubsubCaptureController creates a PubsubCaptureController with zero uprobe mounts.
func NewPubsubCaptureController(cfg PubsubCaptureConfig) *PubsubCaptureController {
	if cfg.ProcRoot == "" {
		cfg.ProcRoot = "/proc"
	}
	c := &PubsubCaptureController{
		cfg:       cfg,
		mgr:       ebpf.NewPubsubManager(),
		whitelist: make(map[uint32]agentproto.EventTarget),
	}
	c.probeReady, c.probeDetail = c.evaluateReadinessLocked()
	return c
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
	return true, "PUBSUB_ProduceDataOneWay uprobe ready"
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

// PrecheckSymbols performs a read-only symbol precheck on target PIDs during ARMED phase
// (zero uprobe mounts; updates probe_ready / probe_detail if symbols are missing).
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

	var nonZeroPIDs []uint32
	for _, pid := range pids {
		if pid > 0 {
			nonZeroPIDs = append(nonZeroPIDs, pid)
		}
	}
	if len(nonZeroPIDs) == 0 {
		c.degradedFlag = false
		c.probeReady = true
		c.probeDetail = "PUBSUB_ProduceDataOneWay uprobe ready"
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
		c.degradedFlag = false
		c.probeReady = true
		c.probeDetail = fmt.Sprintf("PUBSUB_ProduceDataOneWay symbol ready (%s+0x%x)", soPath, offset)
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

// StartCapture 仅用于一个发布者的直接采集。
func (c *PubsubCaptureController) StartCapture(ctx context.Context, sessionID uint64, processIDs []uint64, pids []uint32, topics []string, sink FrameSink) error {
	if len(processIDs) != 1 || len(pids) != 1 {
		return fmt.Errorf("多个发布者需要独立 topic 列表")
	}
	return c.StartTargets(ctx, sessionID, []agentproto.EventTarget{{ProcessID: processIDs[0], PIDs: pids, Topics: topics}}, sink)
}

// StartTargets 收到的目标已逐个完成身份检查，每个 PID 只挂载一次。
func (c *PubsubCaptureController) StartTargets(ctx context.Context, sessionID uint64, selection []agentproto.EventTarget, sink FrameSink) error {
	if err := c.StopCapture(ctx); err != nil {
		return err
	}
	c.mu.Lock()
	c.sessionID = sessionID
	c.sink = sink
	fail := func(err error) error {
		c.degradedFlag = true
		c.probeReady = false
		c.probeDetail = err.Error()
		c.stopLocked()
		c.mu.Unlock()
		return err
	}
	var targets []ebpf.PubsubAttachTarget
	for _, t := range selection {
		if len(t.PIDs) != 1 || t.PIDs[0] == 0 || t.ProcessID == 0 || len(t.Topics) == 0 {
			return fail(fmt.Errorf("发布目标缺失身份或白名单"))
		}
		pid := t.PIDs[0]
		if _, ok := c.whitelist[pid]; ok {
			return fail(fmt.Errorf("重复 PID %d", pid))
		}
		c.whitelist[pid] = t
		if c.cfg.AttachHook != nil {
			link, err := c.cfg.AttachHook(pid, t.Topics)
			if err != nil {
				return fail(err)
			}
			if link != nil {
				if c.hookLinks == nil {
					c.hookLinks = map[uint32]io.Closer{}
				}
				c.hookLinks[pid] = link
			}
			continue
		}
		path, err := FindPubsubLibraryPath(c.cfg.ProcRoot, pid)
		if err != nil {
			return fail(err)
		}
		offset, err := ResolvePubsubSymbolOffset(path)
		if err != nil {
			return fail(err)
		}
		targets = append(targets, ebpf.PubsubAttachTarget{ProcessID: t.ProcessID, SessionID: sessionID, PID: pid, SoPath: path, Offset: offset, Topics: t.Topics})
	}
	c.mu.Unlock()
	if len(selection) == 0 {
		return nil
	}
	if len(targets) > 0 {
		if err := c.mgr.StartCapture(targets, c.HandleRawEvent); err != nil {
			c.mu.Lock()
			return fail(err)
		}
	}
	c.mu.Lock()
	c.degradedFlag = false
	c.probeReady = true
	c.probeDetail = "PUBSUB_ProduceDataOneWay uprobe active"
	c.mu.Unlock()
	return nil
}

// HandleRawEvent filters, decodes DataWithTrace, and emits EventContractEvent (0x09) to the sink.
func (c *PubsubCaptureController) HandleRawEvent(evt ebpf.PubsubUprobeEvent) {
	c.mu.Lock()
	target, ok := c.whitelist[evt.PID]
	allowed := ok && c.sessionID == evt.SessionID && evt.ProcessID == target.ProcessID && slices.Contains(target.Topics, evt.Topic) && (target.ExpectedUID == nil || *target.ExpectedUID == evt.UID)
	sink := c.sink
	procRoot := c.cfg.ProcRoot
	rootPath := c.cfg.RootPath
	c.mu.Unlock()

	if !allowed || sink == nil {
		return
	}

	var payloadBytes []byte
	var traceID, spanID, fatherSpanID uint64
	if decoded, err := DecodeDataWithTrace(evt.Data); err == nil && len(decoded.RawData) > 0 {
		payloadBytes = decoded.RawData
		traceID = decoded.TraceID
		spanID = decoded.SpanID
		fatherSpanID = decoded.FatherSpanID
	} else {
		payloadBytes = evt.Data
	}

	procName := readProcComm(procRoot, evt.PID)
	// evt.TimestampNs originates from bpf_ktime_get_ns() (monotonic boot uptime), NOT Unix epoch.
	// Stamp wall-clock Unix epoch nanoseconds in userspace so contract_event_records.occurred_at
	// never lands in 1970 partitions and gets purged by RetentionCleaner.
	capturedAtNs := time.Now().UnixNano()
	frame := agentproto.ContractEventFrame{
		Topic: evt.Topic, BindingIDs: target.BindingIDs[evt.Topic],
		Side:             "PUB",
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
	_ = sink.PushFrame(hdr, body)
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

// RemoveTarget 按会话及进程撤下发布者，丢弃该目标剩余在途帧。
func (c *PubsubCaptureController) RemoveTarget(session, process uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if session != c.sessionID {
		return
	}
	for pid, target := range c.whitelist {
		if target.ProcessID != process {
			continue
		}
		delete(c.whitelist, pid)
		if lk := c.hookLinks[pid]; lk != nil {
			_ = lk.Close()
			delete(c.hookLinks, pid)
		}
		c.mgr.RemovePID(pid)
	}
}

// StopCapture idempotently detaches pubsub uprobes.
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
}
