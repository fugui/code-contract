package handlers_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/gorm"
)

func TestVersionComparisonAndGate(t *testing.T) {
	r, db := setupProtoDocRouterAndDB(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	viewer := generateTestJWT(t, createTestUserInDB(t, db, "gate-read", "viewer"))
	a, err := models.SeedTestProductTree(db, "GATEA", nil)
	must(err)
	b, err := models.SeedTestProductTree(db, "GATEB", nil)
	must(err)
	pid := a.Product.ID
	must(models.UpgradeContractPools(db, func(*gorm.DB, models.ProductVersion) error { return nil }))
	base, err := models.ResolveProductVersion(db, pid, 0, true)
	must(err)
	other, err := models.ResolveProductVersion(db, b.Product.ID, 0, true)
	must(err)
	dev := models.ProductVersion{ProductID: pid, VersionCode: "DEV", Name: "开发", TargetBranch: "dev"}
	must(db.Create(&dev).Error)
	now := time.Now()
	must(db.Model(&base).Updates(map[string]any{"active_fingerprint": "main1", "published_at": now}).Error)
	const svc = "order.OrderService"
	seed := func(id uint, changed bool, service, method string) {
		raw := buildTestProtoDescriptor(t)
		if changed {
			var fds descriptorpb.FileDescriptorSet
			must(proto.Unmarshal(raw, &fds))
			fds.File[0].MessageType[0].Field[0].Name = proto.String("new_id")
			raw, err = proto.Marshal(&fds)
			must(err)
		}
		s := models.ProtoSchema{ProductID: pid, VersionID: id, Name: "order", FileName: "order.pb", Version: 1, IsActive: true, DescriptorBytes: raw, FileSize: len(raw)}
		must(db.Create(&s).Error)
		add := func(name, op string) {
			must(db.Create(&models.ProtoOperation{ProductID: pid, VersionID: id, SchemaID: s.ID, ServiceName: name, Operation: op, ProtoFile: "order_service.proto", ReqMessageFullName: "order.CreateOrderReq", RspMessageFullName: "order.CreateOrderRsp", IsActive: true}).Error)
		}
		add(svc, "Create")
		add(service, method)
	}
	seed(base.ID, false, "order.Old", "Drop")
	read := func(path string, status int) string {
		t.Helper()
		w := doProdReq(r, "GET", "/api/"+path, viewer, pid, nil)
		if w.Code != status {
			t.Errorf("%s 预期 %d 得到 %d %s", path, status, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	compare := func(left, right uint, status int) string {
		t.Helper()
		return read(fmt.Sprintf("product-versions/diff?left_version_id=%d&right_version_id=%d", left, right), status)
	}
	{
		read("product-versions/diff", 400)
		compare(0, dev.ID, 400)
		compare(base.ID, base.ID, 400)
		compare(base.ID, other.ID, 404)
		compare(base.ID, dev.ID, 409)
	}
	must(db.Model(&dev).Updates(map[string]any{"active_fingerprint": "dev1", "published_at": now}).Error)
	{
		body := compare(dev.ID, base.ID, 200)
		if strings.Count(body, "ADDED") != 4 || !strings.Contains(body, "main1") {
			t.Error(body)
		}
	}
	seed(dev.ID, true, "order.New", "Add")
	{
		body := compare(base.ID, dev.ID, 200)
		for _, kind := range []string{"ADDED", "REMOVED", "MODIFIED"} {
			if strings.Count(body, kind) != 2 {
				t.Error(body)
			}
		}
		for _, s := range []string{"order.Old", "order.New", "Create", "dev1", "main1"} {
			if !strings.Contains(body, s) {
				t.Error(body)
			}
		}
	}
	const token = "ci-gate-product-a"
	must(db.Create(&models.ProductCIToken{ProductID: pid, TokenSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(token)))}).Error)
	g := models.ArchProcessGroup{ProductID: pid, Name: "gate", Code: "gate"}
	must(db.Create(&g).Error)
	ap := models.ArchProcess{ProductID: pid, GroupID: &g.ID, Name: "gate", Code: "gate", DefaultListenPort: 9507}
	must(db.Create(&ap).Error)
	rsp := buildTestCrosRspFrame(1, crosrpc.MsgTypeRsp, 1, 0, svc, "Create", []byte{8, 1})
	var item models.GoldenSuiteItem
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == "POST" {
			if err := db.Model(&models.ProductVersion{}).Where("id=?", dev.ID).Update("active_fingerprint", "dev2").Error; err != nil {
				t.Error(err)
			}
			w.Write([]byte(`{"status":"ARMED"}`))
			return
		}
		json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{Status: "PASS", Items: []agentproto.ReplayItemDetail{{RecordID: item.ID, SeqNo: 1, Status: "PASS", ActualRspHex: hex.EncodeToString(rsp)}}})
	}))
	defer server.Close()
	agent := models.Agent{ProductID: pid, Name: "shared", Scope: models.ScopeShared, Status: models.AgentStatusOnline, BoundVersionID: &dev.ID, Endpoint: server.URL}
	must(db.Create(&agent).Error)
	must(db.Create(&models.Process{AgentID: agent.ID, ArchProcessID: ap.ID, EffectiveListenPort: 9507, ProbeStatus: models.ProbeStatusReady}).Error)
	suite := models.GoldenSuite{ProductID: pid, Name: "order", Code: "order", ArchProcessID: ap.ID, Status: models.GoldenSuiteStatusActive}
	must(db.Create(&suite).Error)
	item = models.GoldenSuiteItem{SuiteID: suite.ID, Name: "Create", ServiceName: svc, Operation: "Create", RawReqPacket: buildTestCrosReqFrame(1, crosrpc.ReqTypeSync, svc, "Create", nil), RawRspPacket: rsp}
	must(db.Create(&item).Error)
	gate := func(vid any, status int) string {
		t.Helper()
		data := map[string]any{"target_arch_process_id": ap.ID, "env_agent_id": agent.ID}
		if vid != nil {
			data["version_id"] = vid
		}
		raw, err := json.Marshal(data)
		must(err)
		req := httptest.NewRequest("POST", "/api/gates/evaluate", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Contract-CI-Token", token)
		req.Header.Set("X-Product-Id", fmt.Sprint(b.Product.ID))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("CI 版本 %v 预期 %d 得到 %d %s", vid, status, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	gate(0, 400)
	gate(other.ID, 404)
	gate(nil, 409)
	body := gate(dev.ID, 200)
	if !strings.Contains(body, `"decoder_fingerprint":"dev1"`) || !strings.Contains(body, `"gate_status":"PASSED"`) {
		t.Error(body)
	}
	var run models.CIGateRun
	must(db.Where("version_id=? AND product_id=?", dev.ID, pid).First(&run).Error)
	if run.ReplayTaskID == nil || run.GateStatus != "PASSED" {
		t.Fatal(run)
	}
	if s := read("ci-gate-runs", 200); strings.Contains(s, run.GateRunNo) || !strings.Contains(s, "VERSION_CONFLICT") {
		t.Fatal(s)
	}
	path := fmt.Sprintf("ci-gate-runs/%d", run.ID)
	if s := read(path, 200); !strings.Contains(s, "dev1") {
		t.Fatal(s)
	}
	read(path+fmt.Sprintf("?version_id=%d", base.ID), 404)
	if s := read(fmt.Sprintf("ci-gate-runs?version_id=%d", dev.ID), 200); !strings.Contains(s, run.GateRunNo) {
		t.Fatal(s)
	}
	// 终态写入失败时不发出通过报告，也不得留下阻止版本归档的运行中任务。
	must(db.Exec("ALTER TABLE contract_ci_gate_runs ADD CONSTRAINT simulate_failure CHECK(gate_status <> 'PASSED') NOT VALID").Error)
	if s := gate(dev.ID, 500); strings.Contains(s, "PASSED") {
		t.Fatal(s)
	}
	var open int64
	must(db.Model(&models.CIGateRun{}).Where("gate_status='RUNNING'").Count(&open).Error)
	if open != 0 {
		t.Error("写入失败留下孤立的运行中任务")
	}
	must(db.Model(&item).Update("operation", "Missing").Error)
	if s := gate(dev.ID, 409); !strings.Contains(s, "REPLAY_CONTRACT_INCOMPATIBLE") {
		t.Fatal(s)
	}
	owner := createTestUserInDB(t, db, "private-gate", "viewer")
	must(db.Model(&agent).Updates(map[string]any{"scope": models.ScopePrivate, "owner_id": owner.ID}).Error)
	ap.ID = 999999
	gate(dev.ID, 404)
	var denied models.CIGateRun
	must(db.Order("id desc").First(&denied).Error)
	read(fmt.Sprintf("ci-gate-runs/%d", denied.ID), 403)
}
