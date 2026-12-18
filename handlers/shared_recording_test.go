package handlers_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	commonAudit "code-common/backend/audit"
	"code-contract/handlers"
	"code-contract/internal/server/recorder"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestSharedRecordingImpactAuditAndInboxFailure(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	_ = commonAudit.Close(context.Background())
	commonAudit.Init(db, commonAudit.InitOptions{BatchSize: 1, FlushPeriod: 20 * time.Millisecond})
	defer commonAudit.Close(context.Background())
	handlers.ResetGlobalOrchestrator(recorder.NewOrchestrator(db, nil))
	defer handlers.ResetGlobalOrchestrator(nil)
	owner, own := createTestUser(t, db, "starter", "user")
	other, token := createTestUser(t, db, "operator", "user")
	tree, _ := testutil.SeedDefaultPool(t, db, "SHARING")
	pid := tree.Product.ID
	var calls atomic.Int32
	var fail atomic.Bool
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method == "DELETE" && (r.URL.Path != path || r.Header.Get("X-Claim-Code") != "machine") {
			t.Errorf("错误操作 %s", r.URL.Path)
		}
		if fail.Load() {
			http.Error(w, "gone", 409)
			return
		}
		fmt.Fprint(w, `{"removed":true,"remaining_processes":1}`)
	}))
	defer srv.Close()
	add := func(x any) {
		if err := db.Create(x).Error; err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Add(-time.Minute)
	sess := models.RecordingSession{SessionNo: "share", ProductID: pid, Name: "录制支付", Status: "RECORDING", Scope: "SHARED", OwnerID: owner.ID, StartedAt: &now}
	add(&sess)
	ag := models.Agent{ProductID: pid, Name: "协作", ClaimCode: "machine", Status: models.AgentStatusOnline, Scope: "SHARED", Endpoint: srv.URL, LeaseType: "RECORDING", LeaseRefID: &sess.ID}
	add(&ag)
	proc := func(name string) uint64 {
		ap := models.ArchProcess{ProductID: pid, Name: name, Code: name}
		add(&ap)
		p := models.Process{AgentID: ag.ID, ArchProcessID: ap.ID, Name: name}
		add(&p)
		return p.ID
	}
	first, second := proc("worker"), proc("reader")
	path = fmt.Sprintf("/agent/v1/monitors/%d/processes/%d", sess.ID, first)
	sess.TargetProcessIDs = datatypes.JSON(fmt.Sprintf("[%d,%d]", first, second))
	sess.ProcessSnapshots = datatypes.JSON(fmt.Sprintf(`[{"process_id":%d,"name":"worker"},{"process_id":%d,"name":"reader"}]`, first, second))
	sess.LeasedAgentIDs = datatypes.JSON(fmt.Sprintf("[%d]", ag.ID))
	if err := db.Save(&sess).Error; err != nil {
		t.Fatal(err)
	}
	url := fmt.Sprintf("/api/recording-sessions/%d", sess.ID)
	remove := fmt.Sprintf("/processes/%d", first)
	call := func(who, method, suffix string, status int) {
		t.Helper()
		w := doAuthedJSONReq(r, method, url+suffix, who, pid, nil)
		if w.Code != status {
			t.Fatalf("%s 期望 %d 得到 %d %s", suffix, status, w.Code, w.Body.String())
		}
		if status == 409 && !strings.Contains(suffix, "?") {
			for _, s := range []string{"SHARED_RECORDING_CONFIRM_REQUIRED", "starter", "worker", "duration_seconds", "录制支付"} {
				if !strings.Contains(w.Body.String(), s) {
					t.Fatalf("缺少预览 %s", w.Body.String())
				}
			}
		}
	}
	if err := db.Model(&ag).Updates(map[string]any{"scope": "PRIVATE", "owner_id": owner.ID}).Error; err != nil {
		t.Fatal(err)
	}
	call(token, "POST", "/stop", 403)
	call(token, "POST", "/stop?confirm_shared=true", 403)
	call(token, "DELETE", remove, 403)
	if err := db.Model(&ag).Updates(map[string]any{"scope": "SHARED", "owner_id": nil}).Error; err != nil {
		t.Fatal(err)
	}
	call(token, "POST", "/stop", 409)
	call(token, "DELETE", remove, 409)
	call(token, "DELETE", "/processes/999999?confirm_shared=true", 404)
	if w := doAuthedJSONReq(r, "POST", fmt.Sprintf("/api/agents/%d/lease/force-unlock", ag.ID), token, pid, nil); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := doAuthedJSONReq(r, "PUT", fmt.Sprintf("/api/processes/%d", first), token, pid, map[string]any{"name": "变更挂载", "agent_id": ag.ID}); w.Code != 403 {
		t.Fatalf("普通成员不得修改共享挂载 %d %s", w.Code, w.Body.String())
	}
	if calls.Load() != 0 {
		t.Fatal("预览或越界已触发 Agent")
	}
	fail.Store(true)
	call(token, "DELETE", remove+"?confirm_shared=true", 409)
	fail.Store(false)
	call(token, "DELETE", remove+"?confirm_shared=true", 200)
	var n models.Notification
	if db.Where("recipient_user_id=? AND source_id=?", owner.ID, sess.ID).First(&n).Error != nil || !strings.Contains(n.BodyMarkdown, "operator") {
		t.Fatalf("移除未通知发起人 %+v", n)
	}
	if err := db.Exec("DROP TABLE contract_notifications").Error; err != nil {
		t.Fatal(err)
	}
	call(token, "POST", "/stop?confirm_shared=true", 200)
	if err := commonAudit.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"remove_recording_process", "stop_session"} {
		var log models.SysAuditLog
		if db.Where("action=? AND user_id=? AND status_code=200", action, other.ID).First(&log).Error != nil || !strings.Contains(log.AfterData, "owner_id") || !strings.Contains(log.AfterData, "operator_id") || !strings.Contains(log.AfterData, "SUCCESS") {
			t.Fatalf("审计不完整 %+v", log)
		}
	}
	if db.First(&sess, sess.ID).Error != nil || sess.Status != "COMPLETED" {
		t.Fatal("站内信失败影响停录")
	}
	private := models.RecordingSession{SessionNo: "private", ProductID: pid, Name: "私人", Status: "RECORDING", Scope: "PRIVATE", OwnerID: owner.ID}
	add(&private)
	url = fmt.Sprintf("/api/recording-sessions/%d", private.ID)
	call(token, "POST", "/stop?confirm_shared=true", 403)
	call(own, "POST", "/stop", 200)
}
