package diff

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"code-contract/internal/server/decoder"
	"code-contract/internal/server/hub"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"gorm.io/gorm"
)

func TestVersionedReplay(t *testing.T) {
	db := setupIsolatedDiffDB(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	tree, err := models.SeedTestProductTree(db, "RP", nil)
	must(err)
	pid := tree.Product.ID
	must(models.UpgradeContractPools(db, func(*gorm.DB, models.ProductVersion) error { return nil }))
	def, err := models.ResolveProductVersion(db, pid, 0, true)
	must(err)
	v := models.ProductVersion{ProductID: pid, VersionCode: "DEV", Name: "开发", TargetBranch: "dev", ActiveFingerprint: "A"}
	must(db.Create(&v).Error)
	const service = "dophi.order.OrderService"
	const method = "CreateOrder"
	raw := orderDescriptor(t)
	schema := models.ProtoSchema{ProductID: pid, VersionID: v.ID, Name: "order", FileName: "order.pb", Version: 1, DescriptorBytes: raw, FileSize: len(raw), IsActive: true}
	must(db.Create(&schema).Error)
	op := models.ProtoOperation{ProductID: pid, VersionID: v.ID, SchemaID: schema.ID, ServiceName: service, Operation: method, ProtoFile: "order.proto", ReqMessageFullName: "dophi.order.OrderReq", RspMessageFullName: "dophi.order.OrderRsp", IsActive: true}
	must(db.Create(&op).Error)
	req := buildValidReqFrameForDiffTest(t, service, method, []byte{10, 1, 'q'}, crosrpc.ReqTypeSync, 1)
	rsp := buildValidRspFrameForDiffTest(t, []byte{10, 1, 'a'}, 0, 1)
	var calls atomic.Int32
	var golden models.GoldenSuiteItem
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/cancel") {
			if err := db.Model(&models.ReplayTask{}).Where("product_id=? AND lifecycle_state='INJECTING'", pid).Update("lifecycle_state", "COMPLETED").Error; err != nil {
				t.Error(err)
			}
			return
		}
		if r.Method == "POST" {
			if calls.Add(1) == 1 {
				if err := db.Model(&v).Update("active_fingerprint", "B").Error; err != nil {
					t.Error(err)
				}
				if err := db.Model(&op).Update("is_active", false).Error; err != nil {
					t.Error(err)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ARMED"})
			return
		}
		_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{Status: models.ReplayResultPass, Items: []agentproto.ReplayItemDetail{{RecordID: golden.ID, Status: "PASS", SeqNo: 1, ActualRspHex: hex.EncodeToString(rsp)}}})
	}))
	defer server.Close()
	g := models.ArchProcessGroup{Code: "RP", Name: "RP", ProductID: pid}
	must(db.Create(&g).Error)
	ap := models.ArchProcess{GroupID: &g.ID, ProductID: pid, Name: "AP", Code: "ap", DefaultListenPort: 9501}
	must(db.Create(&ap).Error)
	agent := models.Agent{ProductID: pid, Name: "env", Endpoint: server.URL, BoundVersionID: &v.ID, Status: models.AgentStatusOnline}
	must(db.Create(&agent).Error)
	proc := models.Process{AgentID: agent.ID, ArchProcessID: ap.ID, EffectiveListenPort: 9501, ProbeStatus: models.ProbeStatusReady}
	must(db.Create(&proc).Error)
	suite := models.GoldenSuite{ProductID: pid, Name: "suite", Code: "suite", ArchProcessID: ap.ID, Status: models.GoldenSuiteStatusActive}
	must(db.Create(&suite).Error)
	golden = models.GoldenSuiteItem{SuiteID: suite.ID, Name: "order", ServiceName: service, Operation: method, RawReqPacket: req, RawRspPacket: rsp}
	must(db.Create(&golden).Error)
	reg, err := decoder.NewRegistry(db)
	must(err)
	s := NewReplayScheduler(db, reg)
	exec := func(id uint) (*models.ReplayTask, error) {
		return s.ExecuteGoldenSuiteSyncWithOptions(ctx, suite.ID, agent.ID, models.TriggerSourceGoldenSuite, 1, true, 3000, 0, GoldenSuiteExecOptions{VersionID: id, ProductID: pid})
	}
	if _, err := exec(def.ID); !errors.Is(err, models.ErrVersionConflict) || calls.Load() != 0 {
		t.Fatalf("目标冲突仍派发 %v", err)
	}
	task, err := exec(0)
	must(err)
	if task.VersionID != v.ID || task.DecoderFingerprint != "A" || task.ResultStatus != models.ReplayResultPass {
		t.Fatalf("运行中更换了解码器 %+v", task)
	}
	var item models.ReplayItem
	must(db.Where("task_id=?", task.ID).First(&item).Error)
	if !strings.Contains(string(item.ActualPayload), "a") {
		t.Fatalf("未用原快照解码 %s", item.ActualPayload)
	}
	if _, err := exec(0); !errors.Is(err, ErrReplayContract) || calls.Load() != 1 {
		t.Fatalf("目标方法不存在仍执行 %v", err)
	}
	if _, err := s.RediffVersion(ctx, task.ID, nil, 1, true, pid, v.ID); !errors.Is(err, ErrReplayContract) {
		t.Fatalf("重比缺方法误通过 %v", err)
	}
	must(db.Model(&op).Update("is_active", true).Error)
	must(db.Model(&v).Update("active_fingerprint", "C").Error)
	again, err := s.RediffVersion(ctx, task.ID, nil, 1, true, pid, v.ID)
	must(err)
	if again.ID == task.ID || again.RediffOfTaskID == nil || *again.RediffOfTaskID != task.ID || again.DecoderFingerprint != "C" || again.ResultStatus != "PASS" {
		t.Fatalf("未单独记录重比结论 %+v", again)
	}
	var original models.ReplayTask
	must(db.First(&original, task.ID).Error)
	must(db.First(&golden, golden.ID).Error)
	if original.DecoderFingerprint != "A" || !bytes.Equal(golden.RawRspPacket, rsp) {
		t.Fatal("覆盖了历史结论或黄金期望")
	}
	invalid := buildValidRspFrameForDiffTest(t, []byte{8, 1}, 0, 1)
	frozen, err := decoder.LoadVersion(db, pid, v.ID)
	must(err)
	if _, _, layer, _ := diffHeadersAndPayloadsForProduct(frozen, pid, service, method, invalid, invalid, nil); layer == 0 {
		t.Fatal("相同字节绕过类型校验")
	}
	must(db.Model(&golden).Update("raw_rsp_packet", invalid).Error)
	if _, err := exec(v.ID); !errors.Is(err, ErrReplayContract) || calls.Load() != 1 {
		t.Fatalf("不兼容期望未被拒绝 %v", err)
	}
	must(db.Model(&golden).Update("raw_rsp_packet", rsp).Error)
	must(db.Exec("ALTER TABLE contract_replay_items ADD CONSTRAINT simulate_failure CHECK (false) NOT VALID").Error)
	if out, err := exec(v.ID); err == nil {
		t.Fatalf("明细写入失败仍返回结论 %+v", out)
	}
	must(db.First(&agent, agent.ID).Error)
	if agent.LeaseType != "" {
		t.Fatal("落库失败未释放租约")
	}
	must(db.Model(&original).Update("lifecycle_state", "INJECTING").Error)
	if _, err := s.CancelTask(ctx, original.ID, 1, true, pid); !errors.Is(err, ErrTaskAlreadyDone) {
		t.Fatalf("迟到的取消覆盖完成状态 %v", err)
	}
	must(db.Model(&original).Update("lifecycle_state", "INJECTING").Error)
	must(hub.InterruptVersionReplays(ctx, db))
	must(db.First(&original, task.ID).Error)
	if original.LifecycleState != "FAILED" || !strings.Contains(original.ErrorMessage, "重新发起") {
		t.Fatalf("主控重启后未中断旧任务 %+v", original)
	}
}
