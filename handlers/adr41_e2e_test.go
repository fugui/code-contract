package handlers_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/gitclient"
	"code-contract/internal/server/recorder"
	"code-contract/internal/server/versions"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"github.com/gorilla/websocket"
)

// TestSC46_ProductContractPools 从本地 Git 建立两个真实池，以同一批录制报文验证回归。
func TestSC46_ProductContractPools(t *testing.T) {
	r, db := setupProtoDocRouterAndDB(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	admin := createTestUserInDB(t, db, "pool-e2e", config.AdminRole)
	token := generateTestJWT(t, admin)
	tree, err := models.SeedTestProductTree(db, "SC46", nil)
	must(err)
	pid := tree.Product.ID
	const api = `syntax="proto3";
 package orders;
 message Req { string id=1; }
 message Rsp { string result=1; }
 service Order { rpc Create(Req) returns (Rsp); }
`
	remote := initTestBareRepoForHandler(t, map[string]string{"pg/api.proto": api})
	work := filepath.Join(filepath.Dir(remote), "work")
	feature := "\xef\xbb\xbf" + strings.Replace(api, "rpc Create", "rpc Edit(Req) returns (Rsp); rpc Create", 1)
	must(os.WriteFile(filepath.Join(work, "pg/api.proto"), []byte(feature), 0644))
	for _, args := range [][]string{{"commit", "-am", "dev"}, {"push", "origin", "HEAD:dev"}} {
		cmd := exec.Command("git", append([]string{"-C", work, "-c", "user.email=test@example.org", "-c", "user.name=Test"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("Git 夹具 %s %v", out, err)
		}
	}
	platform := models.Repository{Name: "orders", URL: remote, Branch: "main", IsActive: true}
	must(db.Create(&platform).Error)
	must(db.Model(&tree.Module).Update("repo_id", platform.ID).Error)
	st := config.StorageSection{Root: t.TempDir(), PrivateRefFetchEnabled: true}
	oldStorage := config.AppConfig.Storage
	t.Cleanup(func() { config.AppConfig.Storage = oldStorage })
	config.AppConfig.Storage = st
	must(versions.RunUpgrade(db, "check", io.Discard))
	must(versions.RunUpgrade(db, "rehearse", io.Discard))
	must(versions.RunUpgrade(db, "apply", io.Discard))
	must(gitclient.RecoverUpgradedPools(ctx, db, st))
	call := func(method, path string, body any, want int) []byte {
		t.Helper()
		w := doProdReq(r, method, "/api/"+path, token, pid, body)
		if w.Code != want {
			t.Fatalf("%s %s 预期 %d 得到 %d %.500s", method, path, want, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	base, err := models.ResolveProductVersion(db, pid, 0, true)
	must(err)
	var dev models.ProductVersion
	must(json.Unmarshal(call("POST", "product-versions", map[string]any{"name": "开发", "version_code": "DEV", "target_branch": "dev"}, 201), &dev))
	reg, err := decoder.NewRegistry(db)
	must(err)
	handlers.ResetGlobalDecoderRegistry(reg)
	for _, v := range []*models.ProductVersion{&base, &dev} {
		var preview gitclient.VersionManifest
		raw := call("POST", fmt.Sprintf("product-versions/%d/preview", v.ID), map[string]any{"cache_policy": "FETCH_MISSING"}, 200)
		must(json.Unmarshal(raw, &preview))
		if preview.TotalRepos != 1 || preview.InputFingerprint == "" || preview.Items[0].Name != v.TargetBranch {
			t.Fatalf("预览 %s", raw)
		}
		call("POST", "proto-pipeline/run", map[string]any{"version_id": v.ID, "cache_policy": "FETCH_MISSING", "sync": true, "input_fingerprint": preview.InputFingerprint}, 200)
		must(db.First(v, v.ID).Error)
		if v.ActiveFingerprint != preview.InputFingerprint {
			t.Fatal("预览与发布指纹不一致", v.ID)
		}
		matches := call("GET", fmt.Sprintf("proto-operations?search=Edit&version_id=%d", v.ID), nil, 200)
		if bytes.Contains(matches, []byte("Edit")) != (v == &dev) {
			t.Fatalf("搜索结果串池 %s", matches)
		}
		doc := call("GET", fmt.Sprintf("proto-docs/services/orders.Order?version_id=%d", v.ID), nil, 200)
		if bytes.Contains(doc, []byte("Edit")) != (v == &dev) {
			t.Fatalf("文档串池 %.300s", doc)
		}
	}
	data := call("GET", fmt.Sprintf("product-versions/diff?left_version_id=%d&right_version_id=%d", base.ID, dev.ID), nil, 200)
	if !bytes.Contains(data, []byte(`"operation":"Edit"`)) || bytes.Contains(data, []byte(`"operation":"Create"`)) {
		t.Fatal(string(data))
	}
	var repo models.GitRepo
	must(db.Where("version_id=? AND platform_repo_id=?", dev.ID, platform.ID).First(&repo).Error)
	var file models.ProtoFile
	must(db.Where("git_repo_id=?", repo.ID).First(&file).Error)
	call("GET", fmt.Sprintf("proto-files/%d/content?version=prev", file.ID), nil, 410)
	call("GET", fmt.Sprintf("proto-files/%d/content?version_id=%d", file.ID, base.ID), nil, 404)
	raw := call("POST", "remediation/plans/generate", map[string]any{"version_id": dev.ID, "git_repo_ids": []uint64{repo.ID}}, 200)
	var plan models.RemediationPlan
	if err := db.Where("version_id=? AND git_repo_id=?", dev.ID, repo.ID).First(&plan).Error; err != nil {
		t.Fatalf("整改未按池生成 %v %.500s", err, raw)
	}
	call("GET", fmt.Sprintf("remediation/plans/%s?version_id=%d", plan.PlanID, base.ID), nil, 404)
	call("GET", fmt.Sprintf("remediation/plans/%s?version_id=%d", plan.PlanID, dev.ID), nil, 200)

	const svc = "orders.Order"
	reqFrame := buildTestCrosReqFrame(12, crosrpc.ReqTypeSync, svc, "Edit", []byte{10, 1, 'q'})
	rsp := buildTestCrosRspFrame(12, crosrpc.MsgTypeRsp, 1, 0, svc, "Edit", []byte{10, 1, 'a'})
	var itemID atomic.Uint64
	framesReady := make(chan error, 1)
	var monitor atomic.Pointer[agentproto.SyncMonitorReq]
	stop := make(chan struct{}, 1)
	drained := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch {
		case req.URL.Path == "/agent/v1/handshake":
			enc.Encode(agentproto.HandshakeResp{AgentVersion: "1.0", HasEbpfCap: true})
		case req.URL.Path == "/agent/v1/stream":
			var upgrader websocket.Upgrader
			conn, err := upgrader.Upgrade(w, req, nil)
			if err != nil {
				framesReady <- err
				return
			}
			defer conn.Close()
			m := monitor.Load()
			if m == nil || len(m.Processes) != 1 {
				framesReady <- fmt.Errorf("未下发目标进程")
				return
			}
			header := agentproto.EnvelopeHeader{Magic: agentproto.EnvelopeMagic, ProtoVer: agentproto.EnvelopeProtoVer, EventType: agentproto.EventCaptureFrame, SessionOrTaskID: m.SessionID, ProcessID: m.Processes[0].ProcessID, CapturedPID: 11, Direction: agentproto.DirectionIngress, SrcPort: 45201, DstPort: m.Processes[0].ListenPort, ConnSeq: 1}
			for _, frame := range [][]byte{reqFrame, rsp} {
				header.CapturedAtNs = time.Now().UnixNano()
				if err = conn.WriteMessage(websocket.BinaryMessage, agentproto.MarshalEnvelope(header, frame)); err != nil {
					framesReady <- err
					return
				}
			}
			framesReady <- nil
			select {
			case <-stop:
				header.EventType = agentproto.EventSessionDrained
				drained <- conn.WriteMessage(websocket.BinaryMessage, agentproto.MarshalEnvelope(header, nil))
			case <-time.After(5 * time.Second):
				return
			}
		case monitor.Load() != nil && req.URL.Path == fmt.Sprintf("/agent/v1/monitors/%d/stop", monitor.Load().SessionID):
			stop <- struct{}{}
			enc.Encode(agentproto.StopMonitorResp{CapturedFrames: 2})
		case req.URL.Path == "/agent/v1/monitors/sync":
			var syncReq agentproto.SyncMonitorReq
			if err := json.NewDecoder(req.Body).Decode(&syncReq); err != nil {
				w.WriteHeader(400)
				return
			}
			monitor.Store(&syncReq)
			w.Write([]byte(`{"diagnostics":[]}`))
		case req.URL.Path == "/agent/v1/replays/execute":
			w.Write([]byte(`{"status":"ARMED"}`))
		case strings.HasSuffix(req.URL.Path, "/result"):
			enc.Encode(agentproto.ReplayTaskResultResp{Status: "PASS", Items: []agentproto.ReplayItemDetail{{RecordID: itemID.Load(), SeqNo: 1, Status: "PASS", ActualRspHex: hex.EncodeToString(rsp)}}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	g := models.ArchProcessGroup{ProductID: pid, Name: "Orders", Code: "orders"}
	must(db.Create(&g).Error)
	ap := models.ArchProcess{ProductID: pid, GroupID: &g.ID, Name: "Orders", Code: "orders", DefaultListenPort: 9520}
	must(db.Create(&ap).Error)
	must(db.Create(&models.ModuleProcessBinding{ProductID: pid, ModuleElementID: tree.Module.ID, ArchProcessID: ap.ID, BindingSource: models.BindingSourceManual}).Error)
	agent := models.Agent{ProductID: pid, Name: "Pool", Endpoint: server.URL, Status: models.AgentStatusOnline, Scope: models.ScopeShared, HasEbpfCap: true}
	must(db.Create(&agent).Error)
	proc := models.Process{AgentID: agent.ID, ArchProcessID: ap.ID, EffectiveListenPort: 9520, ProbeStatus: models.ProbeStatusReady, ProbeDesiredState: models.ProbeDesiredStateArmed}
	must(db.Create(&proc).Error)
	call("PUT", fmt.Sprintf("agents/%d", agent.ID), map[string]any{"bound_version_id": dev.ID}, 200)
	var session models.RecordingSession
	must(json.Unmarshal(call("POST", "recording-sessions", recorder.StartSessionReq{Name: "SC46", Scope: models.ScopeShared, TargetProcessIDs: []uint64{proc.ID}, MaxFrames: 100, MaxDurationSec: 60}, 201), &session))
	var streamErr error
	select {
	case streamErr = <-framesReady:
	case <-time.After(3 * time.Second):
		streamErr = fmt.Errorf("未收到 Agent WebSocket 采集流")
	}
	call("POST", fmt.Sprintf("recording-sessions/%d/stop", session.ID), nil, 200)
	must(streamErr)
	select {
	case err := <-drained:
		must(err)
	case <-time.After(time.Second):
		t.Fatal("未收到停录请求或未发送排空信号")
	}
	must(db.First(&session, session.ID).Error)
	var rec models.RpcRecord
	must(db.Where("session_id=?", session.ID).First(&rec).Error)
	if !bytes.Equal(rec.RawReqPacket, reqFrame) {
		t.Fatal("采集流中的请求未保存")
	}
	snap, err := session.AgentContract(agent.ID)
	must(err)
	if snap.Fingerprint != dev.ActiveFingerprint || rec.DecodeStatus != decoder.DecodeStatusDecodedJSON || !bytes.Equal(rec.RawRspPacket, rsp) {
		t.Fatalf("录制解码失败 %+v %s %s", snap, rec.DecodeStatus, rec.PayloadJSON)
	}
	call("POST", fmt.Sprintf("rpc-records/%d/redecode", rec.ID), map[string]any{"version_id": dev.ID}, 200)
	suite := models.GoldenSuite{ProductID: pid, Code: "order", Name: "Order", ArchProcessID: ap.ID, Status: models.GoldenSuiteStatusActive}
	must(db.Create(&suite).Error)
	item := models.GoldenSuiteItem{SuiteID: suite.ID, Name: "edit", ServiceName: svc, Operation: "Edit", RawReqPacket: rec.RawReqPacket, RawRspPacket: rec.RawRspPacket}
	must(db.Create(&item).Error)
	itemID.Store(item.ID)
	gate := map[string]any{"version_id": dev.ID, "env_agent_id": agent.ID, "target_arch_process_id": ap.ID, "golden_suite_id": suite.ID}
	viewer := generateTestJWT(t, createTestUserInDB(t, db, "gate-view", "viewer"))
	if w := doProdReq(r, "POST", "/api/gates/evaluate", viewer, pid, gate); w.Code != 403 {
		t.Errorf("非管理员 JWT 应拒绝，实际 %d %s", w.Code, w.Body.String())
	}
	var n int64
	must(db.Model(&models.CIGateRun{}).Count(&n).Error)
	if n != 0 {
		t.Fatal("越权请求产生门禁流水")
	}
	result := call("POST", "gates/evaluate", gate, 200)
	if !bytes.Contains(result, []byte(snap.Fingerprint)) || !bytes.Contains(result, []byte("PASSED")) {
		t.Fatal(string(result))
	}
	// 模拟进程重启，验证目录与解码器均由当前数据库重建。
	dir := st.GetVersionProtosDir(pid, dev.ID)
	must(os.Remove(dir))
	must(gitclient.RecoverUpgradedPools(ctx, db, st))
	must(gitclient.CheckVersionDir(st, dev))
	recovered, err := decoder.LoadVersion(db, pid, dev.ID)
	must(err)
	if recovered.Snapshot(pid) != snap || recovered.LookupOperationForProduct(pid, svc, "Edit") == nil {
		t.Fatal("恢复后快照或方法不一致")
	}
}
