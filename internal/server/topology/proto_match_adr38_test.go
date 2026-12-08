package topology

import (
	"testing"

	"code-contract/models"
)

func TestProtoMatchWithHint_ModuleAndRepoIntersection_ZeroFalsePromotion(t *testing.T) {
	modA := uint(101)
	modB := uint(102)
	modFallbackOwner := uint(103)

	activeOps := []models.ProtoOperation{
		{SchemaID: 1, ServiceName: "alpha.v1.OrderService", ProtoService: "OrderService", Operation: "Create"},
		{SchemaID: 1, ServiceName: "alpha.v1.OrderService", ProtoService: "OrderService", Operation: "Query"},
		{SchemaID: 2, ServiceName: "beta.v1.OrderService", ProtoService: "OrderService", Operation: "Refund"},
		{SchemaID: 3, ServiceName: "gamma.v1.OrderService", ProtoService: "OrderService", Operation: "Audit"},
	}

	ownership := map[string]ProtoServiceOwnershipMeta{
		"alpha.v1.OrderService": {
			OwnerElementID:   &modA,
			OwnerMatchStatus: models.OwnerMatchStatusMatchedExact,
			PlatformRepoID:   501,
		},
		"beta.v1.OrderService": {
			OwnerElementID:   &modB,
			OwnerMatchStatus: models.OwnerMatchStatusMatchedExact,
			PlatformRepoID:   502,
		},
		"gamma.v1.OrderService": {
			OwnerElementID:   &modFallbackOwner,
			OwnerMatchStatus: models.OwnerMatchStatusMatchedSubsystemFallback,
			PlatformRepoID:   503,
		},
	}

	idx := BuildProtoMatchIndexWithOwnership(activeOps, ownership)

	t.Run("无提示维持冲突候选护栏", func(t *testing.T) {
		res := idx.MatchWithHint("OrderService-OrderService", nil, nil)
		if res.Confidence != models.ProtoMatchConfNone || res.MatchedName != "" {
			t.Fatalf("expected NONE without hint, got %+v", res)
		}
		if len(res.ConflictCandidates) != 3 {
			t.Fatalf("expected 3 conflict candidates, got %+v", res.ConflictCandidates)
		}
		// Match 与 MatchWithHint(..., nil) 行为一致
		legacy := idx.Match("OrderService-OrderService", nil)
		if legacy.Confidence != res.Confidence || len(legacy.ConflictCandidates) != 3 {
			t.Fatalf("expected legacy Match identical, got %+v", legacy)
		}
	})

	t.Run("模块级唯一交集消歧直接升格EXACT", func(t *testing.T) {
		res := idx.MatchWithHint("OrderService-OrderService", nil, &ProtoMatchSupplyHint{
			ConfidentModuleIDs: []uint{modA},
			ConfidentRepoIDs:   []uint{501, 502},
		})
		if res.Confidence != models.ProtoMatchConfExact || res.MatchedName != "alpha.v1.OrderService" {
			t.Fatalf("expected module hint EXACT alpha.v1.OrderService, got %+v", res)
		}
		if res.DisambiguationSource != DisambiguationSourceSupplyHintModule {
			t.Fatalf("expected DisambiguationSource=%s, got %q", DisambiguationSourceSupplyHintModule, res.DisambiguationSource)
		}
	})

	t.Run("模块级未命中时回退仓级唯一交集消歧", func(t *testing.T) {
		res := idx.MatchWithHint("OrderService-Instance1", nil, &ProtoMatchSupplyHint{
			ConfidentModuleIDs: []uint{999},
			ConfidentRepoIDs:   []uint{502},
		})
		if res.Confidence != models.ProtoMatchConfExact || res.MatchedName != "beta.v1.OrderService" {
			t.Fatalf("expected repo hint EXACT beta.v1.OrderService, got %+v", res)
		}
		if res.DisambiguationSource != DisambiguationSourceSupplyHintRepo {
			t.Fatalf("expected DisambiguationSource=%s, got %q", DisambiguationSourceSupplyHintRepo, res.DisambiguationSource)
		}
	})

	t.Run("SUBSYSTEM_FALLBACK严禁在模块级被误升格", func(t *testing.T) {
		res := idx.MatchWithHint("OrderService-Instance1", nil, &ProtoMatchSupplyHint{
			ConfidentModuleIDs: []uint{modFallbackOwner},
		})
		if res.Confidence == models.ProtoMatchConfExact {
			t.Fatalf("must NOT promote MATCHED_SUBSYSTEM_FALLBACK in module-level intersection: %+v", res)
		}
		if len(res.ConflictCandidates) != 3 {
			t.Fatalf("expected fallback to 3 conflict candidates, got %+v", res.ConflictCandidates)
		}
	})

	t.Run("多模块或多仓歧义不误升格且保留FINGERPRINT能力", func(t *testing.T) {
		// 两个模块同时命中 -> 禁止放宽到单仓
		ambigModRes := idx.MatchWithHint("OrderService", map[string]bool{"Create": true, "Query": true}, &ProtoMatchSupplyHint{
			ConfidentModuleIDs: []uint{modA, modB},
			ConfidentRepoIDs:   []uint{501},
		})
		if ambigModRes.Confidence != models.ProtoMatchConfFingerprint || ambigModRes.SuggestedName != "alpha.v1.OrderService" {
			t.Fatalf("expected FINGERPRINT fallback on ambiguous module hint, got %+v", ambigModRes)
		}

		// 两个仓同时命中 -> 回落冲突候选
		ambigRepoRes := idx.MatchWithHint("OrderService", nil, &ProtoMatchSupplyHint{
			ConfidentRepoIDs: []uint{501, 502},
		})
		if ambigRepoRes.Confidence != models.ProtoMatchConfNone || len(ambigRepoRes.ConflictCandidates) != 3 {
			t.Fatalf("expected NONE + conflict candidates on ambiguous repo hint, got %+v", ambigRepoRes)
		}
	})
}
