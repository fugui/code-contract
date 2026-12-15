package handlers_test

import (
	"code-contract/config"
	"code-contract/models"
	"encoding/json"
	"fmt"
	"gorm.io/gorm"
	"strings"
	"testing"
	"time"
)

func TestAgentContractVersionAndRedecode(t *testing.T) {
	r, db := setupProtoDocRouterAndDB(t)
	admin := generateTestJWT(t, createTestUserInDB(t, db, "agent-admin", config.AdminRole))
	owner := createTestUserInDB(t, db, "agent-private", "viewer")
	token := generateTestJWT(t, owner)
	other := generateTestJWT(t, createTestUserInDB(t, db, "agent-other", "viewer"))
	a, err := models.SeedTestProductTree(db, "AGENT_A", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := models.SeedTestProductTree(db, "AGENT_B", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := a.Product.ID
	save := func(row any) {
		t.Helper()
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := models.UpgradeContractPools(db, func(*gorm.DB, models.ProductVersion) error { return nil }); err != nil {
		t.Fatal(err)
	}
	def, err := models.ResolveProductVersion(db, pid, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	cross, err := models.ResolveProductVersion(db, b.Product.ID, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	dev := models.ProductVersion{ProductID: pid, VersionCode: "DEV", Name: "开发", TargetBranch: "dev"}
	old := models.ProductVersion{ProductID: pid, VersionCode: "OLD", Name: "旧", TargetBranch: "old", Status: models.VersionArchived}
	save(&dev)
	save(&old)
	p := models.Agent{ProductID: pid, Name: "private", Endpoint: "agent:9001", Scope: models.ScopePrivate, OwnerID: &owner.ID}
	s := models.Agent{ProductID: pid, Name: "shared", Endpoint: "agent:9002"}
	save(&p)
	save(&s)
	call := func(method, path, jwt string, body any, code int) string {
		t.Helper()
		w := doProdReq(r, method, "/api/"+path, jwt, pid, body)
		if w.Code != code {
			t.Fatalf("%s %+v want %d got %d %s", path, body, code, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	bind := func(agent models.Agent, jwt string, vid any, status int) {
		t.Helper()
		call("PUT", fmt.Sprintf("agents/%d", agent.ID), jwt, map[string]any{"bound_version_id": vid}, status)
	}
	bind(s, token, dev.ID, 403)
	bind(p, other, dev.ID, 403)
	bind(p, token, cross.ID, 404)
	bind(p, token, old.ID, 409)
	bind(p, token, 0, 400)
	bind(p, token, "", 400)
	bind(s, admin, dev.ID, 200)
	bind(p, token, dev.ID, 200)
	call("PUT", fmt.Sprintf("agents/%d", p.ID), token, map[string]string{"description": "unchanged"}, 200)
	var got models.Agent
	if err := db.First(&got, p.ID).Error; err != nil || got.BoundVersionID == nil || *got.BoundVersionID != dev.ID {
		t.Fatalf("省略未保留绑定 %+v %v", got.BoundVersionID, err)
	}
	if err := db.Model(&p).Update("lease_type", models.AgentLeaseRecording).Error; err != nil {
		t.Fatal(err)
	}
	bind(p, token, nil, 409)
	if err := db.Model(&p).Update("lease_type", "").Error; err != nil {
		t.Fatal(err)
	}
	bind(p, token, nil, 200)
	got = models.Agent{}
	if err := db.First(&got, p.ID).Error; err != nil || got.BoundVersionID != nil {
		t.Fatal("null 未解除绑定", err)
	}
	session := models.RecordingSession{ProductID: pid, SessionNo: "record", Name: "history", Scope: models.ScopePrivate, OwnerID: owner.ID, Status: models.SessionStatusCompleted}
	save(&session)
	rec := models.RpcRecord{ProductID: pid, CreatedAt: time.Now(), SessionID: session.ID, AgentID: p.ID, Direction: models.RpcDirIngress, DecodeStatus: "ORIGINAL", PayloadJSON: []byte(`{"req":"keep"}`)}
	save(&rec)
	uri := fmt.Sprintf("rpc-records/%d/redecode", rec.ID)
	call("POST", uri, other, map[string]uint{"version_id": cross.ID}, 403)
	call("POST", uri, token, map[string]uint{"version_id": cross.ID}, 404)
	call("POST", uri, token, map[string]uint{"version_id": 0}, 400)
	check := func(body any, want uint, legacy bool) {
		t.Helper()
		var out struct {
			ID      uint   `json:"version_id"`
			Warning string `json:"version_warning"`
		}
		result := call("POST", uri, token, body, 200)
		if json.Unmarshal([]byte(result), &out) != nil || out.ID != want || strings.Contains(out.Warning, "默认") != legacy {
			t.Fatalf("目标版本 %d 提示 %t 结果 %s", want, legacy, result)
		}
	}
	check(nil, def.ID, true)
	check(map[string]uint{"version_id": dev.ID}, dev.ID, false)
	if err := db.Model(&session).Update("contract_snapshots", fmt.Sprintf(`{"%d":{"version_id":%d,"fingerprint":"old"}}`, p.ID, dev.ID)).Error; err != nil {
		t.Fatal(err)
	}
	check(nil, dev.ID, false)
	anatomy := fmt.Sprintf("rpc-records/%d/anatomy", rec.ID)
	call("GET", anatomy, other, nil, 403)
	saved := call("GET", anatomy, token, nil, 200)
	if !strings.Contains(saved, `"fingerprint":"old"`) || !strings.Contains(saved, `"decode_status":"ORIGINAL"`) {
		t.Fatal(saved)
	}
	bind(s, admin, nil, 200)
	if err := db.Model(&session).Update("status", models.SessionStatusRecording).Error; err != nil {
		t.Fatal(err)
	}
	call("PATCH", fmt.Sprintf("product-versions/%d", dev.ID), admin, map[string]string{"status": "ARCHIVED"}, 409)
	if err := db.Model(&session).Update("status", models.SessionStatusCompleted).Error; err != nil {
		t.Fatal(err)
	}
	call("PATCH", fmt.Sprintf("product-versions/%d", dev.ID), admin, map[string]string{"status": "ARCHIVED"}, 200)
	check(nil, dev.ID, false)
	var after models.RpcRecord
	if err := db.First(&after, rec.ID).Error; err != nil || after.DecodeStatus != "ORIGINAL" || !strings.Contains(string(after.PayloadJSON), "keep") {
		t.Error("重解码篡改原记录", err)
	}
	if err := db.Delete(&session).Error; err != nil {
		t.Fatal(err)
	}
	call("POST", uri, token, nil, 404)
	call("GET", anatomy, token, nil, 404)
}

func TestReplayVersionAPI(t *testing.T) {
	r, db := setupProtoDocRouterAndDB(t)
	admin := createTestUserInDB(t, db, "replay-admin", config.AdminRole)
	token := generateTestJWT(t, admin)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	tree, err := models.SeedTestProductTree(db, "REPLAY_VERSION", nil)
	must(err)
	pid := tree.Product.ID
	must(models.UpgradeContractPools(db, func(*gorm.DB, models.ProductVersion) error { return nil }))
	v, err := models.ResolveProductVersion(db, pid, 0, true)
	must(err)
	group := models.ArchProcessGroup{ProductID: pid, Name: "group", Code: "replay"}
	must(db.Create(&group).Error)
	arch := models.ArchProcess{GroupID: &group.ID, ProductID: pid, Name: "test", Code: "test", DefaultListenPort: 8100}
	must(db.Create(&arch).Error)
	agent := models.Agent{ProductID: pid, Name: "target", Endpoint: "http://127.0.0.1:0"}
	must(db.Create(&agent).Error)
	task := models.ReplayTask{ProductID: pid, Name: "history", TaskNo: "REDIFF", OwnerID: admin.ID, AgentID: agent.ID, ArchProcessID: arch.ID, LifecycleState: "COMPLETED", ResultStatus: "FAILED", TotalRequests: 1}
	must(db.Create(&task).Error)
	item := models.ReplayItem{TaskID: task.ID, ServiceName: "svc", Operation: "call", ResultStatus: models.ReplayResultTimeout}
	must(db.Create(&item).Error)
	call := func(vid uint, status int) models.ReplayTask {
		t.Helper()
		w := doProdReq(r, "POST", fmt.Sprintf("/api/replay-tasks/%d/rediff", task.ID), token, pid, map[string]uint{"version_id": vid})
		if w.Code != status {
			t.Fatalf("version %d expected %d got %d %s", vid, status, w.Code, w.Body.String())
		}
		var ret models.ReplayTask
		if status == 200 {
			must(json.Unmarshal(w.Body.Bytes(), &ret))
		}
		return ret
	}
	call(0, 400)
	call(999999, 404)
	call(v.ID, 409)
	must(db.Model(&v).Update("active_fingerprint", "published").Error)
	result := call(v.ID, 200)
	if result.VersionID != v.ID || result.ID == task.ID || result.ResultStatus == models.ReplayResultPass {
		t.Fatalf("丢失版本或覆盖历史 %+v", result)
	}
}
