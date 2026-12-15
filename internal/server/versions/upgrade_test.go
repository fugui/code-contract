package versions_test

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"testing"

	"code-contract/internal/server/versions"
	"code-contract/internal/testutil"
	"code-contract/models"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestPoolUpgradeRehearsal(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, err := models.SeedTestProductTree(db, "REHEARSE", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := models.ProtoSchema{ProductID: tree.Product.ID, Name: "old", Version: 1, SourceType: models.ProtoSourceUploadPB, IsActive: true, DescriptorBytes: []byte("broken"), FileSize: 6}
	s.FileSHA256 = fmt.Sprintf("%x", sha256.Sum256(s.DescriptorBytes))
	if err := db.Create(&s).Error; err != nil {
		t.Fatal(err)
	}
	// 模拟刚完成 P1、尚未添加 version_id 的库。演练后列与旧唯一键必须原样保留。
	if err := db.Exec("ALTER TABLE contract_proto_schemas DROP COLUMN version_id CASCADE").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("ALTER TABLE contract_recording_sessions DROP COLUMN contract_snapshots; ALTER TABLE contract_replay_tasks DROP COLUMN decoder_fingerprint").Error; err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := versions.RunUpgrade(db, "check", &out); err != nil || !bytes.Contains(out.Bytes(), []byte(s.FileSHA256)) {
		t.Fatal(err, out.String())
	}
	for _, mode := range []string{"rehearse", "apply"} {
		if err := versions.RunUpgrade(db, mode, &out); err == nil || db.Migrator().HasColumn(&models.ProtoSchema{}, "version_id") {
			t.Fatal("损坏的描述集必须阻断并回滚结构变更", mode, err)
		}
	}
	s.DescriptorBytes, err = proto.Marshal(&descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{{Name: proto.String("a.proto"), Syntax: proto.String("proto3")}}})
	if err != nil {
		t.Fatal(err)
	}
	s.FileSize = len(s.DescriptorBytes)
	s.FileSHA256 = fmt.Sprintf("%x", sha256.Sum256(s.DescriptorBytes))
	if err := db.Omit("VersionID").Save(&s).Error; err != nil {
		t.Fatal(err)
	}
	if err := versions.RunUpgrade(db, "rehearse", &out); err != nil {
		t.Fatal(err)
	}
	if db.Migrator().HasColumn(&models.ProtoSchema{}, "version_id") {
		t.Fatal("演练不能遗留结构变更")
	}
	if ready, err := models.PoolWritesReady(db); ready || err != nil {
		t.Fatal("演练不应提交数据库", err)
	}
	var n int64
	if err := db.Model(&models.ProductVersion{}).Count(&n).Error; err != nil || n != 0 {
		t.Fatal("演练应回滚版本", n, err)
	}
	for range 2 {
		if err := versions.RunUpgrade(db, "apply", &out); err != nil {
			t.Fatalf("正式切换或幂等重跑失败 %v", err)
		}
		if ready, err := models.PoolWritesReady(db); !ready || err != nil {
			t.Fatal("未开放版本写入", err)
		}
		if !db.Migrator().HasColumn(&models.RecordingSession{}, "contract_snapshots") || !db.Migrator().HasColumn(&models.ReplayTask{}, "decoder_fingerprint") {
			t.Error("升级必须补全录制和重放的快照字段")
		}
		if err := models.SetupWithDB(db); err != nil {
			t.Fatal("重复启动失败", err)
		}
	}
	var d models.ProductVersion
	if err := db.Where("product_id=? AND is_default", tree.Product.ID).First(&d).Error; err != nil || d.ActiveFingerprint == "" {
		t.Fatal(err, d)
	}
	orphan := models.GitRepo{VersionID: d.ID, Name: "invalid", PlatformRepoID: 991}
	if err := db.Create(&orphan).Error; err == nil {
		t.Error("无归属记录不得引用正常版本")
	}
	// 重跑时也须校验非默认池，禁止已有的损坏描述集通过校验。
	dev := models.ProductVersion{ProductID: tree.Product.ID, VersionCode: "DEV", Name: "开发", TargetBranch: "dev"}
	if err := db.Create(&dev).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.ProtoSchema{ProductID: tree.Product.ID, VersionID: dev.ID, Name: "old", Version: 1, SourceType: models.ProtoSourceUploadPB, IsActive: true, DescriptorBytes: []byte("invalid"), FileSize: 7}).Error; err != nil {
		t.Fatal(err)
	}
	if err := versions.RunUpgrade(db, "apply", &out); err == nil {
		t.Error("重跑跳过了其他契约池")
	}
	if err := versions.RunUpgrade(db, "invalid", &out); err == nil {
		t.Fatal("禁止未知升级模式")
	}
}

func TestPoolUpgradeRequiresDrainedTasks(t *testing.T) {
	db := testutil.SetupContractDB(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	tree, err := models.SeedTestProductTree(db, "DRAIN", nil)
	must(err)
	pid := tree.Product.ID
	user := models.User{Username: "drain", Name: "升级", Email: "drain@example.com", Password: "x", IsActive: true}
	must(db.Create(&user).Error)
	group := models.ArchProcessGroup{ProductID: pid, Name: "D", Code: "d"}
	must(db.Create(&group).Error)
	ap := models.ArchProcess{ProductID: pid, GroupID: &group.ID, Name: "D", Code: "d", DefaultListenPort: 9520}
	must(db.Create(&ap).Error)
	agent := models.Agent{ProductID: pid, Name: "D", Endpoint: "http://localhost:9520", Scope: models.ScopeShared}
	must(db.Create(&agent).Error)
	session := models.RecordingSession{ProductID: pid, OwnerID: user.ID, Name: "D", SessionNo: "D", Status: models.SessionStatusStopping}
	task := models.ReplayTask{ProductID: pid, OwnerID: user.ID, Name: "D", TaskNo: "D", ArchProcessID: ap.ID, AgentID: agent.ID, LifecycleState: "INJECTING"}
	must(db.Create(&session).Error)
	must(db.Create(&task).Error)
	report, err := models.InspectContractPools(db)
	must(err)
	if report.Running != 2 {
		t.Errorf("未排空录制与重放，应报告两项运行任务，实际 %d", report.Running)
	}
	if err := versions.RunUpgrade(db, "apply", io.Discard); !errors.Is(err, models.ErrPoolBusy) {
		t.Fatalf("有任务未结束时应拒绝升级 %v", err)
	}
	must(db.Model(&session).Update("status", models.SessionStatusCompleted).Error)
	must(db.Model(&task).Update("lifecycle_state", "FAILED").Error)
	report, err = models.InspectContractPools(db)
	must(err)
	if report.Running != 0 {
		t.Fatal("已结束的任务不得阻止升级")
	}
}
