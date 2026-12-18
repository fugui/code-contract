package models_test

import (
	"code-contract/internal/testutil"
	"code-contract/models"
	"testing"
)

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
