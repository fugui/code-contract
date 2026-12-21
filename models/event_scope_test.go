package models_test

import (
	"code-contract/internal/testutil"
	"code-contract/models"
	"reflect"
	"strings"
	"testing"
)

func TestEntryOperations_ParseNormalizeAndMatches(t *testing.T) {
	got := models.ParseEntryOperations(" WALGetResultPeriodicScanA , WALGetResultZigzagScanA,,WALGetResultPeriodicScanA ")
	want := []string{"WALGetResultPeriodicScanA", "WALGetResultZigzagScanA"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseEntryOperations = %v, want %v", got, want)
	}

	norm, ops, err := models.NormalizeEntryOperations(" WALGetResultPeriodicScanA, WALGetResultZigzagScanA ,WALGetResultPeriodicScanA")
	if err != nil || norm != "WALGetResultPeriodicScanA,WALGetResultZigzagScanA" || !reflect.DeepEqual(ops, want) {
		t.Fatalf("NormalizeEntryOperations = (%q, %v, %v)", norm, ops, err)
	}

	for _, bad := range []string{
		"A|B",
		"A/B",
		"A B",
		"A\nB",
		"A\x00B",
		strings.Repeat("a", 129),
		strings.Join([]string{
			strings.Repeat("a", 100),
			strings.Repeat("b", 100),
			strings.Repeat("c", 100),
			strings.Repeat("d", 100),
			strings.Repeat("e", 100),
			strings.Repeat("f", 20),
		}, ","),
	} {
		if _, _, err := models.NormalizeEntryOperations(bad); err == nil {
			t.Fatalf("expected error for invalid entry_operation %q", bad)
		}
	}

	b := models.ContractEventBinding{
		Enabled:        true,
		EntryOperation: "WALGetResultPeriodicScanA,WALGetResultZigzagScanA",
	}
	if !b.MatchesEntry(models.RpcRecord{Operation: "WALGetResultPeriodicScanA"}, 1) {
		t.Fatal("should match Periodic")
	}
	if !b.MatchesEntry(models.RpcRecord{Operation: "WALGetResultZigzagScanA"}, 1) {
		t.Fatal("should match Zigzag")
	}
	if b.MatchesEntry(models.RpcRecord{Operation: "walgetresultzigzagscana"}, 1) {
		t.Fatal("case mismatch must not match")
	}
	if b.MatchesEntry(models.RpcRecord{Operation: "WALGetResultLinearScanA"}, 1) {
		t.Fatal("unrelated op must not match")
	}
	empty := models.ContractEventBinding{Enabled: true, EntryOperation: ""}
	if empty.MatchesEntry(models.RpcRecord{Operation: "WALGetResultPeriodicScanA"}, 1) {
		t.Fatal("empty entry_operation must not match")
	}
}

func TestEventScopeMultiOpShadowingAndResolve(t *testing.T) {
	db := testutil.SetupContractDB(t)
	one := uint64(1)

	// 场景 1: v0="A" 被 v5="A,B" 完全遮蔽（不得双行并存）
	g1 := models.ContractEventBinding{ProductID: 41, VersionID: 0, Topic: "MSC", EntryOperation: "A", SubscriberProcessID: &one, Enabled: true, Stateful: true}
	v5 := models.ContractEventBinding{ProductID: 41, VersionID: 5, Topic: "MSC", EntryOperation: "A,B", SubscriberProcessID: &one, Enabled: true, Stateful: true}
	if err := db.Create(&g1).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&v5).Error; err != nil {
		t.Fatal(err)
	}
	got, err := models.EffectiveEventBindings(db, 41, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != v5.ID || got[0].EntryOperation != "A,B" {
		t.Fatalf("v5 应完全遮蔽 v0 的 A: %+v", got)
	}

	// 场景 2: v0="A,B" 被 v6="B"(disabled) 部分遮蔽，仅保留 v0 的 "A" 且 ID 不变
	g2 := models.ContractEventBinding{ProductID: 42, VersionID: 0, Topic: "MSC", EntryOperation: "A,B", SubscriberProcessID: &one, Enabled: true, Stateful: true}
	v6 := models.ContractEventBinding{ProductID: 42, VersionID: 6, Topic: "MSC", EntryOperation: "B", SubscriberProcessID: &one, Enabled: false, Stateful: true}
	if err := db.Create(&g2).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&v6).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&v6).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	got2, err := models.EffectiveEventBindings(db, 42, 6)
	if err != nil {
		t.Fatal(err)
	}
	if len(got2) != 1 || got2[0].ID != g2.ID || got2[0].EntryOperation != "A" {
		t.Fatalf("v6 禁用 B 后应只保留 g2 的 A: %+v", got2)
	}

	// 场景 3: resolveEventEntries 与 EventBindingCandidates 多值自动补挂/查询
	tree, ver := testutil.SeedDefaultPool(t, db, "MULTIOP")
	pid := tree.Product.ID
	schema := models.ProtoSchema{
		ProductID: pid, VersionID: ver.ID, Name: "wal", FileName: "wal.pb", Category: models.ProtoCategoryBusiness,
		Version: 1, FileSize: 10, FileSHA256: "sha-wal-multiop", DescriptorBytes: []byte{1}, SourceType: "ONLINE_COMPILE", IsActive: true,
	}
	if err := db.Create(&schema).Error; err != nil {
		t.Fatal(err)
	}
	for _, op := range []models.ProtoOperation{
		{ProductID: pid, VersionID: ver.ID, SchemaID: schema.ID, ServiceName: "dophi.WAL", Operation: "WALGetResultPeriodicScanA", IsActive: true},
		{ProductID: pid, VersionID: ver.ID, SchemaID: schema.ID, ServiceName: "dophi.WAL", Operation: "WALGetResultZigzagScanA", IsActive: true},
		{ProductID: pid, VersionID: ver.ID, SchemaID: schema.ID, ServiceName: "dophi.Other", Operation: "OtherOp", IsActive: true},
	} {
		if err := db.Create(&op).Error; err != nil {
			t.Fatal(err)
		}
	}
	arch := models.ArchProcess{ProductID: pid, Code: "WAL", Name: "WAL进程"}
	if err := db.Create(&arch).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.ModuleProcessBinding{ProductID: pid, ModuleElementID: tree.Module.ID, ArchProcessID: arch.ID, BindingSource: models.BindingSourceManual}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.ModuleService{ProductID: pid, ModuleElementID: models.UintPtr(tree.Module.ID), ServiceName: "WAL-Main", ProtoServiceName: "dophi.WAL", Source: models.ServiceSourceManual}).Error; err != nil {
		t.Fatal(err)
	}

	bSame := models.ContractEventBinding{ProductID: pid, VersionID: ver.ID, Topic: "MSC", EntryOperation: "WALGetResultPeriodicScanA,WALGetResultZigzagScanA", Enabled: true, Stateful: true}
	if err := db.Create(&bSame).Error; err != nil {
		t.Fatal(err)
	}
	bCross := models.ContractEventBinding{ProductID: pid, VersionID: ver.ID, Topic: "ESC", EntryOperation: "WALGetResultPeriodicScanA,OtherOp", Enabled: true, Stateful: true}
	if err := db.Create(&bCross).Error; err != nil {
		t.Fatal(err)
	}
	resolved, err := models.EffectiveEventBindings(db, pid, ver.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 2 {
		t.Fatalf("expected 2 bindings, got %+v", resolved)
	}
	if resolved[0].EntryServiceName != "dophi.WAL" || resolved[0].SubscriberProcessID == nil || *resolved[0].SubscriberProcessID != arch.ID {
		t.Fatalf("同服务多值应自动补挂订阅者: %+v", resolved[0])
	}
	if resolved[1].EntryServiceName != "" || resolved[1].SubscriberProcessID != nil {
		t.Fatalf("跨服务多值不得自动补挂: %+v", resolved[1])
	}

	cands, err := models.EventBindingCandidates(db, pid, ver.ID, "WALGetResultPeriodicScanA,WALGetResultZigzagScanA")
	if err != nil || len(cands) != 1 || cands[0].ServiceName != "WAL-Main" {
		t.Fatalf("EventBindingCandidates 多值查询异常: cands=%+v err=%v", cands, err)
	}
}

func TestEventScopePerSubscriber(t *testing.T) {
	db := testutil.SetupContractDB(t)
	one, two := uint64(1), uint64(2)
	b := models.ContractEventBinding{ProductID: 31, Topic: "T", EntryOperation: "Get", SubscriberProcessID: &one, Enabled: true, Stateful: true}
	if err := db.Create(&b).Error; err != nil {
		t.Fatal(err)
	}
	b.ID = 0
	b.SubscriberProcessID = &two
	if err := db.Create(&b).Error; err != nil {
		t.Fatal(err)
	}
	b.ID = 0
	b.VersionID = 3
	if err := db.Create(&b).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&b).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	got, err := models.EffectiveEventBindings(db, 31, 3)
	if err != nil || len(got) != 1 || *got[0].SubscriberProcessID != one {
		t.Fatalf("禁用覆盖范围异常: %v %v", got, err)
	}
	all, err := models.EffectiveEventBindings(db, 31, 4)
	if err != nil || len(all) != 2 {
		t.Fatalf("误伤其他版本: %v %v", all, err)
	}
	empty, err := models.EffectiveEventBindings(db, 32, 4)
	if err != nil || len(empty) != 0 {
		t.Fatalf("空配置不能恢复模板: %v %v", empty, err)
	}
}
