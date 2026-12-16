package replay

import (
	"testing"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
)

func TestScopedMockMatcher_InfraFallbackReusableAndStrictMode(t *testing.T) {
	m := NewScopedMockMatcher()

	seedReq, seedRsp, err := crosrpc.BuildSynthesizedMockPairFrames(
		"ExceptionHandleService-ExceptionHandleService",
		"GetExceptionConfig",
		[]byte("default"),
		[]byte("cfg_ok"),
		0,
	)
	if err != nil {
		t.Fatalf("BuildSynthesizedMockPairFrames failed: %v", err)
	}

	if err := m.RegisterGlobalFallbackRule(agentproto.MockRuleDownstream{
		ReqPacket:       seedReq,
		RspPackets:      [][]byte{seedRsp},
		Reusable:        true,
		IsInfraFallback: true,
	}); err != nil {
		t.Fatalf("RegisterGlobalFallbackRule failed: %v", err)
	}

	// 模拟不同异常码载荷的重试 2 次调用，均可连续命中可复用 INFRA_FALLBACK_HIT
	m.SetActiveRecordID(101)
	live1, _, _ := crosrpc.BuildSynthesizedMockPairFrames("ExceptionHandleService-ExceptionHandleService", "GetExceptionConfig", []byte("ex_0x7ec02_1"), []byte(""), 0)
	live2, _, _ := crosrpc.BuildSynthesizedMockPairFrames("ExceptionHandleService-ExceptionHandleService", "GetExceptionConfig", []byte("ex_0x7ec02_2"), []byte(""), 0)

	for i, req := range [][]byte{live1, live2} {
		res, err := m.MatchAndHealWithDst(req, "127.0.0.1:17208")
		if err != nil {
			t.Fatalf("attempt %d MatchAndHealWithDst failed: %v", i+1, err)
		}
		if res.Result != MatchHitInfra || len(res.ResponseFrames) == 0 {
			t.Fatalf("attempt %d expected INFRA_FALLBACK_HIT, got %+v", i+1, res)
		}
	}

	events := m.MockEvents()
	if len(events) != 2 || events[0].Tier != string(MatchHitInfra) || events[0].HitKind != "INFRA_FALLBACK" {
		t.Fatalf("unexpected MockEvents: %+v", events)
	}

	// 验证 strict_mock_match=true 严禁穿透基础设施兜底
	m.SetActiveRecordID(202)
	m.SetRecordStrictMatch(202, true)
	resStrict, err := m.MatchAndHealWithDst(live1, "127.0.0.1:17208")
	if err != nil {
		t.Fatalf("strict MatchAndHealWithDst failed: %v", err)
	}
	if resStrict.Result != MatchMiss {
		t.Fatalf("expected MOCK_MISS under strict_mock_match=true, got %v", resStrict.Result)
	}
}
