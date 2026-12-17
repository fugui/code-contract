package transport

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
	hookLinks    []io.Closer
	whitelist    map[string]bool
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
		whitelist: make(map[string]bool),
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

// StartCapture mounts PUBSUB_ProduceDataOneWay only for CAPTURING target PIDs and topic whitelist.
func (c *PubsubCaptureController) StartCapture(
	_ context.Context,
	sessionID uint64,
	processIDs []uint64,
	pids []uint32,
	topics []string,
	sink FrameSink,
) error {
	c.mu.Lock()
	c.stopLocked()
	c.sink = sink
	c.whitelist = make(map[string]bool, len(topics))
	cleanTopics := make([]string, 0, len(topics))
	for _, t := range topics {
		trimmed := strings.TrimSpace(t)
		if trimmed != "" && !c.whitelist[trimmed] {
			c.whitelist[trimmed] = true
			cleanTopics = append(cleanTopics, trimmed)
		}
	}
	if len(cleanTopics) == 0 || len(pids) == 0 {
		c.mu.Unlock()
		return nil
	}

	if c.cfg.AttachHook != nil {
		for _, pid := range pids {
			if pid == 0 {
				continue
			}
			lk, err := c.cfg.AttachHook(pid, cleanTopics)
			if err != nil {
				c.degradedFlag = true
				c.probeReady = false
				c.probeDetail = fmt.Sprintf("PUBSUB_ProduceDataOneWay attach degraded: %v", err)
				c.stopLocked()
				c.mu.Unlock()
				return err
			}
			if lk != nil {
				c.hookLinks = append(c.hookLinks, lk)
			}
		}
		c.degradedFlag = false
		c.probeReady = true
		c.probeDetail = "PUBSUB_ProduceDataOneWay uprobe active"
		c.mu.Unlock()
		return nil
	}

	var targets []ebpf.PubsubAttachTarget
	var lastErr error
	for i, pid := range pids {
		if pid == 0 {
			continue
		}
		procID := uint64(0)
		if i < len(processIDs) {
			procID = processIDs[i]
		} else if len(processIDs) == 1 {
			procID = processIDs[0]
		}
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
		targets = append(targets, ebpf.PubsubAttachTarget{
			SessionID: sessionID,
			ProcessID: procID,
			PID:       pid,
			SoPath:    soPath,
			Offset:    offset,
		})
	}
	if len(targets) == 0 {
		if lastErr != nil {
			c.degradedFlag = true
			c.probeReady = false
			c.probeDetail = fmt.Sprintf("PUBSUB_ProduceDataOneWay symbol/library unavailable: %v", lastErr)
		}
		c.mu.Unlock()
		return lastErr
	}
	c.mu.Unlock()

	if err := c.mgr.StartCapture(targets, cleanTopics, c.HandleRawEvent); err != nil {
		c.mu.Lock()
		c.degradedFlag = true
		c.probeReady = false
		c.probeDetail = fmt.Sprintf("PUBSUB_ProduceDataOneWay attach failed: %v", err)
		c.mu.Unlock()
		return err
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
	allowed := len(c.whitelist) == 0 || c.whitelist[evt.Topic]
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
		Topic:            evt.Topic,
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
	c.whitelist = make(map[string]bool)
}
