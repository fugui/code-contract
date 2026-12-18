package server

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"code-contract/pkg/agentproto"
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

// 只接受 event_targets。裸 PID、RPC 的实际挂载集合和全局 topic 均不授予事件采集权限。
func (s *AgentServer) startEventTargets(ctx context.Context, req agentproto.SyncMonitorReq) []agentproto.ProcessDiagStatus {
	diags := make([]agentproto.ProcessDiagStatus, 0, len(req.EventTargets))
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
	var err error
	if s.pubsubCtrl != nil {
		err = s.pubsubCtrl.StartTargets(ctx, req.SessionID, selected, transport.FrameSinkFunc(func(h agentproto.EnvelopeHeader, payload []byte) error {
			s.buffer.Push(agentproto.MarshalEnvelope(h, payload))
			return nil
		}))
		if err != nil {
			s.logf("[Agent] 会话 %d 事件挂载失败 %v", req.SessionID, err)
		}
	}
	for i := range diags {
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
	return diags
}
