package server

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/ebpf"
	"code-contract/pkg/transport"
)

// 角色必须匹配独立的启动参数，避免控制器名互为子串时误挂。
func (s *AgentServer) selectPublisher(t agentproto.EventTarget) (uint32, string) {
	if t.ProcessID == 0 || t.ArchProcessID == 0 || t.ExpectedUID == nil || strings.TrimSpace(t.Endpoint) == "" || len(t.Topics) == 0 || t.CmdPattern == "" && t.RootPath == "" {
		return 0, "发布者身份或白名单缺失"
	}
	for _, topic := range t.Topics {
		ids := t.BindingIDs[topic]
		if topic == "" || len(topic) > 63 || strings.ContainsRune(topic, 0) || len(ids) == 0 || slices.Contains(ids, 0) {
			return 0, "topic 或绑定无效"
		}
	}
	if len(t.PIDs) > 1 && t.PublisherArg == "" {
		return 0, "多个 PID 缺少控制器角色参数"
	}
	root := s.cfg.ProcRoot
	if root == "" {
		root = "/proc"
	}
	var match uint32
	for _, pid := range t.PIDs {
		if pid == 0 || !s.procScanner.PIDMatchesCmdAndRoot(pid, t.CmdPattern, t.RootPath) {
			continue
		}
		uid, _, err := s.resolvePIDUIDFn()(pid)
		if err != nil || uid != *t.ExpectedUID {
			continue
		}
		if t.PublisherArg != "" {
			cmd, err := os.ReadFile(filepath.Join(root, strconv.FormatUint(uint64(pid), 10), "cmdline"))
			if err != nil || !slices.Contains(strings.Split(string(cmd), "\x00"), t.PublisherArg) {
				continue
			}
		}
		if match != 0 {
			return 0, "控制器角色不唯一"
		}
		match = pid
	}
	if match == 0 {
		return 0, "未找到匹配的 PID、UID 和控制器角色"
	}
	if s.pubsubCtrl == nil {
		return 0, "事件探针不可用"
	}
	if ok, _ := s.pubsubCtrl.PrecheckSymbols([]uint32{match}); !ok {
		return 0, "发布符号预检失败"
	}
	return match, ""
}

// selectObservationPIDs validates explicitly authorized blind-observation targets (ADR-46 D1).
// Never widens scope to unselected processes or auto_publisher_heal processes.
func (s *AgentServer) selectObservationPIDs(t agentproto.ObservationTarget) ([]uint32, string) {
	if t.ProcessID == 0 || t.ArchProcessID == 0 || (!t.AllowPub && !t.AllowSub) {
		return nil, "盲录观测目标缺少身份或采集方向"
	}
	if t.CmdPattern == "" && t.RootPath == "" {
		return nil, "盲录观测目标缺少进程匹配约束"
	}
	var matched []uint32
	for _, pid := range t.PIDs {
		if pid == 0 || !s.procScanner.PIDMatchesCmdAndRoot(pid, t.CmdPattern, t.RootPath) {
			continue
		}
		if t.ExpectedUID != nil {
			uid, _, err := s.resolvePIDUIDFn()(pid)
			if err != nil || uid != *t.ExpectedUID {
				continue
			}
		}
		if !slices.Contains(matched, pid) {
			matched = append(matched, pid)
		}
	}
	if len(matched) == 0 {
		return nil, "未找到匹配的盲录观测目标 PID/UID"
	}
	if s.pubsubCtrl == nil {
		return nil, "事件探针不可用"
	}
	if ok, _ := s.pubsubCtrl.PrecheckSymbols(matched); !ok {
		return nil, "Pub/Sub 观测符号预检失败"
	}
	return matched, ""
}

// 只接受显式下发的 event_targets（契约 P-1）与 blind_observation=true 时的 observation_targets（盲录 P-1/P-2）。
// 裸 PID、RPC 的实际挂载集合和全局 topic 均不授予事件采集权限；auto_publisher_heal 严禁获得盲录权限。
func (s *AgentServer) startEventTargets(ctx context.Context, req agentproto.SyncMonitorReq) []agentproto.ProcessDiagStatus {
	diags := make([]agentproto.ProcessDiagStatus, 0, len(req.EventTargets)+len(req.ObservationTargets))
	byPID := map[uint32]*agentproto.EventTarget{}
	for _, t := range req.EventTargets {
		pid, why := s.selectPublisher(t)
		t.CmdPattern, t.RootPath, t.PublisherArg = "", "", ""
		d := agentproto.ProcessDiagStatus{ProcessID: t.ProcessID, EventTarget: &t, Status: "EVENT_SKIPPED", Message: why}
		if pid != 0 {
			t.PIDs = []uint32{pid}
			d.ResolvedPID = pid
			d.ResolvedUID = t.ExpectedUID
			prev, exists := byPID[pid]
			if !exists {
				merged := t
				merged.Topics = nil
				merged.BindingIDs = map[string][]uint64{}
				prev = &merged
				byPID[pid] = prev
			}
			if prev == nil || prev.ProcessID != t.ProcessID || prev.ArchProcessID != t.ArchProcessID || prev.Endpoint != t.Endpoint || *prev.ExpectedUID != *t.ExpectedUID {
				byPID[pid] = nil
			} else {
				for _, topic := range t.Topics {
					if !slices.Contains(prev.Topics, topic) {
						prev.Topics = append(prev.Topics, topic)
					}
					for _, id := range t.BindingIDs[topic] {
						if !slices.Contains(prev.BindingIDs[topic], id) {
							prev.BindingIDs[topic] = append(prev.BindingIDs[topic], id)
						}
					}
				}
			}
		}
		diags = append(diags, d)
	}
	var selected []agentproto.EventTarget
	for _, target := range byPID {
		if target != nil {
			selected = append(selected, *target)
		}
	}

	// Build validated blind observation targets ONLY when req.BlindObservation is explicitly true
	var selectedObs []agentproto.ObservationTarget
	obsDiagStart := len(diags)
	if req.BlindObservation {
		for _, ot := range req.ObservationTargets {
			pids, why := s.selectObservationPIDs(ot)
			d := agentproto.ProcessDiagStatus{
				ProcessID:    ot.ProcessID,
				Status:       "OBS_SKIPPED",
				ResolvedPIDs: pids,
				ResolvedUID:  ot.ExpectedUID,
				Message:      why,
			}
			if len(pids) > 0 {
				d.ResolvedPID = pids[0]
				otCopy := ot
				otCopy.PIDs = pids
				otCopy.CmdPattern, otCopy.RootPath = "", ""
				selectedObs = append(selectedObs, otCopy)
			}
			diags = append(diags, d)
		}
	}

	s.obsBuffer.ResetAll()

	var startReport transport.PubsubSessionStartReport
	var err error
	if s.pubsubCtrl != nil && (len(selected) > 0 || (req.BlindObservation && len(selectedObs) > 0)) {
		contractSink := transport.FrameSinkFunc(func(h agentproto.EnvelopeHeader, payload []byte) error {
			s.buffer.Push(agentproto.MarshalEnvelope(h, payload))
			return nil
		})
		obsSink := transport.FrameSinkFunc(func(h agentproto.EnvelopeHeader, payload []byte) error {
			if !s.obsBuffer.Push(agentproto.MarshalEnvelope(h, payload)) {
				return transport.ErrObservationBufferFull
			}
			return nil
		})
		startReport, err = s.pubsubCtrl.StartSession(ctx, req.SessionID, transport.PubsubSessionOptions{
			ContractTargets:    selected,
			BlindObservation:   req.BlindObservation,
			ObservationTargets: selectedObs,
			PromotedTopics:     req.ObservationPromotedTopics,
			NoisePatterns:      req.ObservationNoiseRules,
			RateConfig: ebpf.PubsubRateConfig{
				WindowSec:    req.ObservationRateWindowSec,
				Threshold:    req.ObservationRateThreshold,
				SampleEveryN: req.ObservationSampleRate,
			},
			ContractSink:    contractSink,
			ObservationSink: obsSink,
		})
		if err != nil {
			s.logf("[Agent] 会话 %d 事件/盲录挂载失败 %v", req.SessionID, err)
		}
	}

	for i := 0; i < obsDiagStart; i++ {
		d := &diags[i]
		switch {
		case d.ResolvedPID == 0:
		case byPID[d.ResolvedPID] == nil:
			d.Message = "PID 对应多个发布者"
		case err != nil:
			d.Message = "事件挂载失败，已清理本批次挂载，请检查 Agent 日志"
		default:
			d.Status = "EVENT_MOUNTED"
			d.Message = "发布探针已挂载"
		}
	}

	for i := obsDiagStart; i < len(diags); i++ {
		d := &diags[i]
		switch {
		case d.ResolvedPID == 0:
		case err != nil:
			d.Message = "盲录观测挂载失败，已清理本批次挂载，请检查 Agent 日志"
		default:
			d.Status = "OBS_MOUNTED"
			if degMsg, deg := startReport.DegradedP2[d.ResolvedPID]; deg {
				d.Message = "盲录观测已挂载（仅 P-1，P-2 降级: " + degMsg + "）"
			} else {
				d.Message = "盲录观测探针已挂载（P-1/P-2）"
			}
		}
	}
	return diags
}
