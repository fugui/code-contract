package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/dophi_pubsub"
	"code-contract/pkg/ebpf"
)

type eventChannelClient interface {
	SelfCheck(ctx context.Context, uid uint32, netnsPath string) (string, error)
	PublishOneWay(ctx context.Context, topic string, rawPayload []byte, recordedTraceID uint64) (dophi_pubsub.PublishResult, error)
	Close() error
}

// EventInjectHTTPReq Agent 内部受控事件注入请求（严禁通用任意发布）
type EventInjectHTTPReq struct {
	TaskID            uint64                        `json:"task_id"`
	TargetPID         uint32                        `json:"target_pid"`
	ExpectedTenantUID *uint32                       `json:"expected_tenant_uid,omitempty"`
	AllowedTopics     []string                      `json:"allowed_topics,omitempty"`
	Plan              agentproto.EventInjectionPlan `json:"plan"`
}

func defaultEventInjectFactory(uid uint32, netnsPath string) eventChannelClient {
	return dophi_pubsub.NewClient(dophi_pubsub.Config{
		UID:       uid,
		NetnsPath: netnsPath,
		Timeout:   3 * time.Second,
	})
}

// LookupPIDUIDAndNetns reads real/effective UID from /proc/<pid>/status and netns path.
func LookupPIDUIDAndNetns(procRoot string, pid uint32) (uint32, string, error) {
	if pid == 0 {
		return 0, "", fmt.Errorf("invalid pid 0")
	}
	if procRoot == "" {
		procRoot = "/proc"
	}
	statusPath := filepath.Join(procRoot, strconv.FormatUint(uint64(pid), 10), "status")
	f, err := os.Open(statusPath)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()

	var uid uint32
	found := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "Uid:") {
			fields := strings.Fields(strings.TrimPrefix(line, "Uid:"))
			if len(fields) >= 2 {
				val, pErr := strconv.ParseUint(fields[1], 10, 32)
				if pErr == nil {
					uid = uint32(val)
					found = true
					break
				}
			}
		}
	}
	if !found {
		return 0, "", fmt.Errorf("Uid not found in %s", statusPath)
	}
	netnsPath := filepath.Join(procRoot, strconv.FormatUint(uint64(pid), 10), "ns", "net")
	return uid, netnsPath, nil
}

// MQPortForUID computes the tenant DophiServer MQ TCP port (32500 + userId).
func MQPortForUID(uid uint32) uint16 {
	userID := uid
	if uid >= 1000 {
		userID = uid - 1000
	}
	return uint16(dophi_pubsub.MQPortBase) + uint16(userID)
}

func (s *AgentServer) handleEventChannelStatus(w http.ResponseWriter, r *http.Request) {
	if clientClaim := r.Header.Get(agentproto.HeaderClaimCode); s.claimCode != "" && clientClaim != s.claimCode {
		http.Error(w, "Forbidden: Invalid ClaimCode", http.StatusForbidden)
		return
	}

	probeReady := false
	probeDetail := ""
	var pubsubStats ebpf.PubsubStats
	if s.pubsubCtrl != nil {
		probeReady, probeDetail = s.pubsubCtrl.ProbeReady()
		pubsubStats = s.pubsubCtrl.Stats()
	}

	var checkUID uint32
	if uidStr := strings.TrimSpace(r.URL.Query().Get("uid")); uidStr != "" {
		if parsed, err := strconv.ParseUint(uidStr, 10, 32); err == nil {
			checkUID = uint32(parsed)
		}
	} else if pidStr := strings.TrimSpace(r.URL.Query().Get("pid")); pidStr != "" {
		if parsed, err := strconv.ParseUint(pidStr, 10, 32); err == nil && parsed > 0 {
			lookupFn := s.resolvePIDUIDFn()
			if uid, _, lErr := lookupFn(uint32(parsed)); lErr == nil {
				checkUID = uid
			}
		}
	}
	if checkUID == 0 {
		checkUID = s.resolveDefaultEventCheckUID()
	}

	injectReady, selfDetail, checkedAt := s.refreshEventInjectReadiness(r.Context(), checkUID, "")

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"supported":         true,
		"probe_ready":       probeReady,
		"probe_detail":      probeDetail,
		"inject_ready":      injectReady,
		"self_check_detail": selfDetail,
		"mount_points":      []string{agentproto.PubsubMountPointProduceOneWay},
		"resolved_uid":      checkUID,
		"pubsub_stats":      pubsubStats,
		"checked_at":        checkedAt,
	})
}

func (s *AgentServer) handleEventChannelInject(w http.ResponseWriter, r *http.Request) {
	if clientClaim := r.Header.Get(agentproto.HeaderClaimCode); s.claimCode != "" && clientClaim != s.claimCode {
		http.Error(w, "Forbidden: Invalid ClaimCode", http.StatusForbidden)
		return
	}

	var req EventInjectHTTPReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON payload", http.StatusBadRequest)
		return
	}

	// 1. 排他 REPLAY 租约校验 (409)
	s.mu.Lock()
	leaseType := s.activeLeaseType
	leaseRef := s.activeRefID
	s.mu.Unlock()
	if leaseType != "REPLAY" || req.TaskID == 0 || leaseRef != req.TaskID {
		http.Error(w, "Conflict: active REPLAY lease mismatch or missing", http.StatusConflict)
		return
	}

	// 2. 禁止通用任意发布：必须完整携带快照、前置 item、受控白名单 topic (422)
	topic := strings.TrimSpace(req.Plan.Topic)
	if topic == "" || len(req.Plan.PayloadSnapshot) == 0 || req.Plan.PreconditionItemID == 0 {
		http.Error(w, "Unprocessable Entity: EventInjectionPlan missing topic/payload_snapshot/precondition_item_id", http.StatusUnprocessableEntity)
		return
	}
	if !s.isTopicAllowedForActiveReplay(topic, req.AllowedTopics) {
		http.Error(w, "Unprocessable Entity: topic not in allowed contract event whitelist", http.StatusUnprocessableEntity)
		return
	}

	// 3. 单 uid 租户隔离校验 (403)
	uid, netnsPath, err := s.resolvePIDUIDFn()(req.TargetPID)
	if err != nil {
		http.Error(w, fmt.Sprintf("Unprocessable Entity: resolve target pid %d uid failed: %v", req.TargetPID, err), http.StatusUnprocessableEntity)
		return
	}
	if req.ExpectedTenantUID == nil || *req.ExpectedTenantUID != uid {
		http.Error(w, fmt.Sprintf("Forbidden: missing or mismatched expected_tenant_uid (actual=%d)", uid), http.StatusForbidden)
		return
	}

	replayTraceID, targetUID, err := s.injectContractEventForTask(r.Context(), uid, netnsPath, req.Plan, req.Plan.PayloadSnapshot)
	if err != nil {
		http.Error(w, fmt.Sprintf("event injection failed: %v", err), http.StatusBadGateway)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"injected":        true,
		"topic":           topic,
		"replay_trace_id": replayTraceID,
		"target_uid":      targetUID,
	})
}

func (s *AgentServer) resolvePIDUIDFn() func(pid uint32) (uint32, string, error) {
	if s.pidUIDLookup != nil {
		return s.pidUIDLookup
	}
	return func(pid uint32) (uint32, string, error) {
		return LookupPIDUIDAndNetns(s.cfg.ProcRoot, pid)
	}
}

func (s *AgentServer) newEventChannelClient(uid uint32, netnsPath string) eventChannelClient {
	if s.eventInjectFactory != nil {
		return s.eventInjectFactory(uid, netnsPath)
	}
	return defaultEventInjectFactory(uid, netnsPath)
}

func (s *AgentServer) resolveDefaultEventCheckUID() uint32 {
	s.mu.Lock()
	diags := append([]agentproto.ProcessDiagStatus(nil), s.latestDiags...)
	s.mu.Unlock()
	for _, d := range diags {
		if d.ResolvedUID != nil && *d.ResolvedUID > 0 {
			return *d.ResolvedUID
		}
		if d.ResolvedPID > 0 {
			if uid, _, err := s.resolvePIDUIDFn()(d.ResolvedPID); err == nil && uid > 0 {
				return uid
			}
		}
	}
	return uint32(os.Getuid())
}

func (s *AgentServer) refreshEventInjectReadiness(ctx context.Context, uid uint32, netnsPath string) (bool, string, time.Time) {
	if uid == 0 {
		uid = s.resolveDefaultEventCheckUID()
	}
	cli := s.newEventChannelClient(uid, netnsPath)
	detail, err := cli.SelfCheck(ctx, uid, netnsPath)
	_ = cli.Close()
	now := time.Now().UTC()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.eventCheckAt = now
	if err != nil {
		s.eventInjectReady = false
		s.eventCheckDetail = err.Error()
	} else {
		s.eventInjectReady = true
		s.eventCheckDetail = detail
	}
	return s.eventInjectReady, s.eventCheckDetail, s.eventCheckAt
}

func (s *AgentServer) currentEventInjectState() (bool, string) {
	s.mu.Lock()
	checked := !s.eventCheckAt.IsZero()
	ready := s.eventInjectReady
	detail := s.eventCheckDetail
	s.mu.Unlock()
	if !checked {
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		defer cancel()
		r, d, _ := s.refreshEventInjectReadiness(ctx, s.resolveDefaultEventCheckUID(), "")
		return r, d
	}
	return ready, detail
}

func (s *AgentServer) injectContractEventForTask(
	ctx context.Context,
	uid uint32,
	netnsPath string,
	plan agentproto.EventInjectionPlan,
	payload []byte,
) (uint64, uint32, error) {
	topic := strings.TrimSpace(plan.Topic)
	if !s.isTopicAllowedForActiveReplay(topic, nil) {
		return 0, uid, fmt.Errorf("forbidden: contract event topic %q not in allowed whitelist", topic)
	}

	s.mu.Lock()
	cli := s.activeEventCli
	if cli == nil {
		cli = s.newEventChannelClient(uid, netnsPath)
		s.activeEventCli = cli
	}
	s.mu.Unlock()

	res, err := cli.PublishOneWay(ctx, topic, payload, plan.RecordedTraceID)
	if err != nil {
		return 0, uid, err
	}
	return res.ReplayTraceID, uid, nil
}

func (s *AgentServer) closeActiveEventClient() {
	s.mu.Lock()
	cli := s.activeEventCli
	s.activeEventCli = nil
	s.activeAllowedTopics = nil
	exec := s.replayExec
	s.mu.Unlock()
	if exec != nil {
		exec.SetEventInjector(nil)
	}
	if cli != nil {
		_ = cli.Close()
	}
	if s.ebpfMgr != nil {
		s.ebpfMgr.ClearReplayMQExemptPorts()
	}
}

func (s *AgentServer) isTopicAllowedForActiveReplay(topic string, reqNarrowing []string) bool {
	topic = strings.TrimSpace(topic)
	if topic == "" {
		return false
	}
	s.mu.Lock()
	activeAllowed := s.activeAllowedTopics
	s.mu.Unlock()

	if len(activeAllowed) > 0 {
		if !activeAllowed[topic] {
			return false
		}
	} else if !isDefaultEventTopicWhitelisted(topic) {
		return false
	}

	// 调用方携带的 AllowedTopics 仅允许进一步收敛，绝不允许扩大白名单
	if len(reqNarrowing) > 0 {
		for _, t := range reqNarrowing {
			if strings.TrimSpace(t) == topic {
				return true
			}
		}
		return false
	}
	return true
}

func isDefaultEventTopicWhitelisted(topic string) bool {
	return topic == "MSC_PARA_EVENT" || topic == "ESC_PARA_EVENT" || strings.HasPrefix(topic, "CCTR_PROBE_")
}
