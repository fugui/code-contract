package recorder

import (
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"testing"
)

func TestEventTargetScope(t *testing.T) {
	uid, other := uint32(17), uint32(18)
	sub := models.Process{ID: 1, AgentID: 10, CSGEndpoint: "tenant", ArchProcessID: 11, ResolvedUID: &uid}
	pub := models.Process{ID: 2, AgentID: 10, CSGEndpoint: "tenant", ArchProcessID: 12, ResolvedUID: &uid, ProbeDesiredState: "ARMED", ResolvedPID: 45}
	b := models.ContractEventBinding{ID: 1, Enabled: true, Topic: "X", SubscriberProcessID: &sub.ArchProcessID, PublisherProcessID: &pub.ArchProcessID}
	a := models.Agent{ID: 10, EventChannelCapability: []byte(`{"target_filter":true,"supported":true}`)}
	resolve := func(excluded []uint64) []agentproto.EventTarget {
		got, _ := eventTargets(&a, []models.Process{sub}, []models.Process{pub}, []models.ContractEventBinding{b}, excluded)
		return got
	}
	if v := resolve(nil); len(v) != 1 || v[0].Source != "auto_publisher_heal" || v[0].ProcessID != 2 || v[0].PIDs[0] != 45 {
		t.Fatalf("补挂错误: %+v", v)
	}
	if len(resolve([]uint64{1})) != 0 {
		t.Fatal("去勾未生效")
	}
	pub.ResolvedUID = &other
	if len(resolve(nil)) != 0 {
		t.Fatal("跨 UID")
	}
	pub.ResolvedUID = &uid
	pub.CSGEndpoint = ""
	if len(resolve(nil)) != 0 {
		t.Fatal("空端点回退")
	}
	pub.CSGEndpoint = "tenant"
	pub.ProbeDesiredState = "DISARMED"
	if len(resolve(nil)) != 0 {
		t.Fatal("未布防")
	}
	pub.ProbeDesiredState = "ARMED"
	pub.ObservedPIDs = []byte("[45,46]")
	if len(resolve(nil)) != 0 {
		t.Fatal("未核实角色不能补挂")
	}
	b.PublisherArg = "--role=measure"
	if len(resolve(nil)) != 1 {
		t.Fatal("应交由 Agent 精确核验")
	}
	a.EventChannelCapability = nil
	if len(resolve(nil)) != 0 {
		t.Fatal("旧 Agent 不应自动补挂")
	}
}

func TestRestrictEventSelection(t *testing.T) {
	targets := []agentproto.EventTarget{{ProcessID: 11, Topics: []string{"X", "Y"}, BindingIDs: map[string][]uint64{"X": {1, 2}, "Y": {3}}}}
	only, w := restrictEventSelection(targets, nil, []uint64{2})
	if len(w) != 1 || len(only) != 1 || len(only[0].BindingIDs["X"]) != 1 || only[0].BindingIDs["X"][0] != 2 {
		t.Fatalf("选择未收窄 %v", only)
	}
	none, _ := restrictEventSelection(targets, nil, []uint64{})
	if none == nil || len(none) != 0 {
		t.Fatal("清空时应下发 []")
	}
}

func TestEventSelectionPinsInstanceAndProcessIdentity(t *testing.T) {
	uid := uint32(1000)
	a := agentproto.EventTarget{ProcessID: 11, ExpectedUID: &uid, Endpoint: "tenant-a", PIDs: []uint32{31}, PublisherArg: "--role=measure", Topics: []string{"X"}, BindingIDs: map[string][]uint64{"X": {7}}}
	b := a
	b.ProcessID = 12
	keys := []string{eventTargetKey(3, a)}
	for _, other := range []agentproto.EventTarget{b, {ProcessID: 11, Endpoint: "tenant-b"}} {
		got, diag := restrictEventTargets(3, []agentproto.EventTarget{other, a}, nil, keys)
		if len(got) != 1 || got[0].ProcessID != 11 || len(diag) != 1 {
			t.Fatalf("不得按绑定扩大范围 %+v", got)
		}
	}
	for _, change := range []func(*agentproto.EventTarget){
		func(t *agentproto.EventTarget) { t.PIDs = []uint32{32} },
		func(t *agentproto.EventTarget) { t.Endpoint = "tenant-b" },
		func(t *agentproto.EventTarget) { t.PublisherArg = "--role=expose" },
		func(t *agentproto.EventTarget) { t.ExpectedUID = nil },
	} {
		changed := a
		change(&changed)
		if got, _ := restrictEventTargets(3, []agentproto.EventTarget{changed}, nil, keys); len(got) != 0 {
			t.Fatal("身份变化应重新预览")
		}
	}
	if got, _ := restrictEventTargets(4, []agentproto.EventTarget{a}, nil, keys); len(got) != 0 {
		t.Fatal("版本变化应重新预览")
	}
}
