package versions_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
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
	var out bytes.Buffer
	if err := versions.RunUpgrade(db, "check", &out); err != nil || !bytes.Contains(out.Bytes(), []byte(s.FileSHA256)) {
		t.Fatal(err, out.String())
	}
	if err := versions.RunUpgrade(db, "rehearse", &out); err == nil {
		t.Fatal("损坏的描述集不能通过试加载")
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
	if err := versions.RunUpgrade(db, "invalid", &out); err == nil {
		t.Fatal("禁止未知升级模式")
	}
}
