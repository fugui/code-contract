package diff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"code-contract/models"
	"code-contract/pkg/agentproto"
)

func TestRefreshRestartedTargetPID(t *testing.T) {
	const ep = "10.0.0.88:19101"
	const exited = `{"code":"EVENT_TARGET_PID_EXITED","pid":5001}`
	good := agentproto.DiscoveredProcess{PID: 6002, ListenPort: 19101, Cmdline: "/opt/a/wal_service --env=a", CSGEndpoint: ep}
	other, empty, wrongEP, wrongPort, wrongCmd, wrongRoot, reused := good, good, good, good, good, good, good
	other.PID++
	empty.CSGEndpoint = ""
	wrongEP.CSGEndpoint = "10.0.0.89:19101"
	wrongPort.ListenPort++
	wrongCmd.Cmdline = "/opt/a/other"
	wrongRoot.Cmdline = "/opt/b/wal_service --env=a"
	reused.PID = 5001
	for _, tc := range []struct {
		name     string
		code     int
		body     string
		items    []agentproto.DiscoveredProcess
		discover bool
		allow    bool
	}{
		{"原进程仍存活", 200, `{"resolved_pid":5001,"resolved_uid":1001,"inject_ready":true}`, nil, false, true},
		{"暂时不可用", 503, exited, []agentproto.DiscoveredProcess{good}, false, false},
		{"损坏的退出响应", 422, exited + "{", []agentproto.DiscoveredProcess{good}, false, false},
		{"不可读", 422, "不可读取身份", []agentproto.DiscoveredProcess{good}, false, false},
		{"退出信号错误", 422, `{"code":"EVENT_TARGET_PID_EXITED","pid":5002}`, []agentproto.DiscoveredProcess{good}, false, false},
		{"身份回显错误", 200, `{"resolved_pid":6002,"resolved_uid":1001,"inject_ready":true}`, []agentproto.DiscoveredProcess{good}, false, false},
		{"空端点", 422, exited, []agentproto.DiscoveredProcess{empty}, true, false},
		{"其他端点", 422, exited, []agentproto.DiscoveredProcess{wrongEP}, true, false},
		{"端口不符", 422, exited, []agentproto.DiscoveredProcess{wrongPort}, true, false},
		{"命令不符", 422, exited, []agentproto.DiscoveredProcess{wrongCmd}, true, false},
		{"路径不符", 422, exited, []agentproto.DiscoveredProcess{wrongRoot}, true, false},
		{"旧PID复用", 422, exited, []agentproto.DiscoveredProcess{reused}, true, false},
		{"候选歧义", 422, exited, []agentproto.DiscoveredProcess{good, other}, true, false},
		{"唯一匹配", 422, exited, []agentproto.DiscoveredProcess{good, wrongEP, wrongCmd, good}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(agentproto.HeaderClaimCode) != "claim" {
					t.Error("未校验认领码")
				}
				switch r.URL.Path {
				case "/agent/v1/event-channel/status":
					switch r.URL.Query().Get("pid") {
					case "5001":
						w.WriteHeader(tc.code)
						fmt.Fprint(w, tc.body)
					case "6002":
						fmt.Fprint(w, `{"resolved_pid":6002,"resolved_uid":1001,"inject_ready":true}`)
					default:
						t.Error("自检了不确定的进程")
					}
				case "/agent/v1/processes/discover":
					calls.Add(1)
					if r.URL.Query().Get("csg_addr") != ep {
						t.Error("发现请求缺少端点")
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"items": tc.items})
				default:
					t.Errorf("意外请求 %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			uid, owner := uint32(1001), uint(7)
			a := models.Agent{ID: 1, OwnerID: &owner, Endpoint: srv.URL, ClaimCode: "claim", Scope: models.ScopePrivate}
			p := models.Process{AgentID: a.ID, Agent: &a, CSGEndpoint: ep, OverrideCmdPattern: "re:wal_service .*--env=a$", EffectiveListenPort: 19101, ObservedExePath: "/opt/a", ResolvedPID: 5001, ResolvedUID: &uid, ProbeStatus: models.ProbeStatusArmed}
			s := NewReplayScheduler(nil, nil)
			meta, err := s.authorizeEvents(context.Background(), &p, owner, false, []agentproto.EventInjectionPlan{{Topic: "t"}}, nil, nil)
			wantCalls := int32(0)
			if tc.discover {
				wantCalls = 1
			}
			if calls.Load() != wantCalls || p.ResolvedPID != 5001 {
				t.Fatalf("预检发现 %d 次，原 PID=%d", calls.Load(), p.ResolvedPID)
			}
			if !tc.allow {
				if err == nil || !strings.Contains(err.Error(), ErrCodeEventInjectionAgentNotReady) {
					t.Fatalf("身份不明时未阻断 %v", err)
				}
				return
			}
			wantPID := p.ResolvedPID
			if tc.discover {
				wantPID = good.PID
			}
			if err != nil || meta.TargetPID != wantPID {
				t.Fatalf("授权=%+v err=%v 发现=%d 原 PID=%d", meta, err, calls.Load(), p.ResolvedPID)
			}
		})
	}
}
