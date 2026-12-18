package ebpf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/link"
	"github.com/cilium/ebpf/ringbuf"
)

const (
	// PubsubTopicMaxLen matches PUBSUB_TOPIC_MAX_LEN in pubsub_probe.c.
	PubsubTopicMaxLen = 64
	// PubsubMaxPayloadBytes matches PUBSUB_MAX_PAYLOAD in pubsub_probe.c.
	PubsubMaxPayloadBytes = 4096
	// PubsubUprobeEventHeaderLen is the fixed header size before Data[4096].
	PubsubUprobeEventHeaderLen = 112
)

// PubsubUprobeEvent represents a decoded event from pubsub_ringbuf.
type PubsubUprobeEvent struct {
	SessionID   uint64
	ProcessID   uint64
	TimestampNs uint64
	PID         uint32
	TID         uint32
	UID         uint32
	OrigLen     uint32
	DataLen     uint32
	Truncated   bool
	Topic       string
	Data        []byte
}

// LoadPubsubProbeSpec loads the embedded pubsub_probe eBPF CollectionSpec without kernel attach.
func LoadPubsubProbeSpec() (*ebpf.CollectionSpec, error) {
	return loadPubsub_probe()
}

// ParsePubsubUprobeEvent decodes a raw pubsub_ringbuf sample into PubsubUprobeEvent.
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
	return PubsubUprobeEvent{
		SessionID:   binary.LittleEndian.Uint64(raw[0:8]),
		ProcessID:   binary.LittleEndian.Uint64(raw[8:16]),
		TimestampNs: binary.LittleEndian.Uint64(raw[16:24]),
		PID:         binary.LittleEndian.Uint32(raw[24:28]),
		TID:         binary.LittleEndian.Uint32(raw[28:32]),
		UID:         binary.LittleEndian.Uint32(raw[32:36]),
		OrigLen:     binary.LittleEndian.Uint32(raw[36:40]),
		DataLen:     dataLen,
		Truncated:   raw[44] != 0,
		Topic:       string(topicSlice),
		Data:        payload,
	}, nil
}

// PubsubStats aggregates per-CPU counters from pubsub_stats_map.
type PubsubStats struct {
	Captured uint64 `json:"captured"`
	Filtered uint64 `json:"filtered"`
	Dropped  uint64 `json:"dropped"`
	ReadErr  uint64 `json:"read_err"`
}

// PubsubManager manages the standalone pubsub_probe eBPF lifecycle.
// Strictly adheres to ARMED=0 uprobe mounts and CAPTURING-only attachment + idempotent cleanup.
type PubsubManager struct {
	mu        sync.Mutex
	objs      *pubsub_probeObjects
	links     map[uint32]io.Closer
	rbReader  *ringbuf.Reader
	stopCh    chan struct{}
	stopped   bool
	lastStats PubsubStats
}

// NewPubsubManager creates an unattached PubsubManager (zero uprobe mounts).
func NewPubsubManager() *PubsubManager {
	return &PubsubManager{}
}

// ActiveLinkCount returns the number of currently attached uprobe links.
func (m *PubsubManager) ActiveLinkCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.links)
}

// PubsubAttachTarget describes a target PID + shared library path + file offset to attach.
type PubsubAttachTarget struct {
	SessionID uint64
	ProcessID uint64
	PID       uint32
	SoPath    string
	Offset    uint64
	Topics    []string
}

// StartCapture loads pubsub_probe, registers target PIDs & topic whitelist, attaches uprobes,
// and consumes pubsub_ringbuf until StopCapture/Purge is called.
func (m *PubsubManager) StartCapture(
	targets []PubsubAttachTarget,
	onEvent func(PubsubUprobeEvent),
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.cleanupLocked()
	if len(targets) == 0 {
		return nil
	}

	spec, err := loadPubsub_probe()
	if err != nil {
		return fmt.Errorf("load pubsub_probe spec failed: %w", err)
	}
	keys, err := pubsubTopicKeys(targets)
	if err != nil {
		return err
	}
	if len(keys) > int(spec.Maps["pubsub_topic_whitelist_map"].MaxEntries) || len(targets) > int(spec.Maps["pubsub_target_pids_map"].MaxEntries) {
		return fmt.Errorf("发布者或 PID/topic 组合超出容量: %d/%d", len(targets), len(keys))
	}
	if err := prefillKprobeKernelVersion(spec); err != nil {
		return fmt.Errorf("预填 pubsub_probe 内核版本失败: %w", err)
	}
	objs := &pubsub_probeObjects{}
	if err := spec.LoadAndAssign(objs, nil); err != nil {
		return fmt.Errorf("loadPubsub_probeObjects failed: %w", err)
	}

	for _, t := range targets {
		if t.PID == 0 {
			continue
		}
		val := pubsub_probePubsubTargetProc{
			SessionId: t.SessionID,
			ProcessId: t.ProcessID,
		}
		if err := objs.PubsubTargetPidsMap.Put(t.PID, val); err != nil {
			_ = objs.Close()
			return fmt.Errorf("update pubsub_target_pids_map for pid %d failed: %w", t.PID, err)
		}
	}

	for key := range keys {
		if err := objs.PubsubTopicWhitelistMap.Put(key, uint8(1)); err != nil {
			_ = objs.Close()
			return fmt.Errorf("写入 PID/topic 白名单失败: %w", err)
		}
	}
	links := make(map[uint32]io.Closer)
	for _, t := range targets {
		if t.PID == 0 || t.SoPath == "" || t.Offset == 0 {
			continue
		}
		ex, err := link.OpenExecutable(t.SoPath)
		if err != nil {
			for _, l := range links {
				_ = l.Close()
			}
			_ = objs.Close()
			return fmt.Errorf("open executable %s failed: %w", t.SoPath, err)
		}
		lk, err := ex.Uprobe("", objs.PubsubProduceOneway, &link.UprobeOptions{
			Address: t.Offset,
			PID:     int(t.PID),
		})
		if err != nil {
			for _, l := range links {
				_ = l.Close()
			}
			_ = objs.Close()
			return fmt.Errorf("attach pubsub uprobe on pid %d (%s+0x%x) failed: %w", t.PID, t.SoPath, t.Offset, err)
		}
		links[t.PID] = lk
	}

	rd, err := ringbuf.NewReader(objs.PubsubRingbuf)
	if err != nil {
		for _, l := range links {
			_ = l.Close()
		}
		_ = objs.Close()
		return fmt.Errorf("open pubsub_ringbuf reader failed: %w", err)
	}

	stopCh := make(chan struct{})
	m.objs = objs
	m.links = links
	m.rbReader = rd
	m.stopCh = stopCh
	m.stopped = false

	go m.consumeLoop(rd, stopCh, onEvent)
	return nil
}

func (m *PubsubManager) consumeLoop(rd *ringbuf.Reader, stopCh <-chan struct{}, onEvent func(PubsubUprobeEvent)) {
	for {
		select {
		case <-stopCh:
			return
		default:
		}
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

// RemovePID 仅关闭当前发布进程的链接，其他进程继续采集。
func (m *PubsubManager) RemovePID(pid uint32) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if lk := m.links[pid]; lk != nil {
		_ = lk.Close()
		delete(m.links, pid)
		if m.objs != nil {
			_ = m.objs.PubsubTargetPidsMap.Delete(pid)
		}
	}
}

// StopCapture idempotently detaches all pubsub uprobes and closes maps/ringbuf.
func (m *PubsubManager) StopCapture() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cleanupLocked()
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
		Captured: readSum(0),
		Filtered: readSum(1),
		Dropped:  readSum(2),
		ReadErr:  readSum(3),
	}
}

func (m *PubsubManager) cleanupLocked() {
	m.snapshotStatsLocked()
	if !m.stopped && m.stopCh != nil {
		close(m.stopCh)
		m.stopped = true
	}
	for _, lk := range m.links {
		if lk != nil {
			_ = lk.Close()
		}
	}
	m.links = nil
	if m.rbReader != nil {
		_ = m.rbReader.Close()
		m.rbReader = nil
	}
	if m.objs != nil {
		_ = m.objs.Close()
		m.objs = nil
	}
}

func pubsubTopicKeys(targets []PubsubAttachTarget) (map[pubsub_probePubsubTopicKey]bool, error) {
	keys := map[pubsub_probePubsubTopicKey]bool{}
	seen := map[uint32]bool{}
	for _, t := range targets {
		if t.PID == 0 || t.ProcessID == 0 || seen[t.PID] || len(t.Topics) == 0 {
			return nil, fmt.Errorf("发布目标无效或重复 PID %d", t.PID)
		}
		seen[t.PID] = true
		for _, topic := range t.Topics {
			if len(topic) == 0 || len(topic) >= PubsubTopicMaxLen || bytes.IndexByte([]byte(topic), 0) >= 0 {
				return nil, fmt.Errorf("topic 长度或终止符非法")
			}
			key := pubsub_probePubsubTopicKey{Pid: t.PID}
			for i := 0; i < len(topic); i++ {
				key.Topic[i] = int8(topic[i])
			}
			keys[key] = true
		}
	}
	return keys, nil
}
