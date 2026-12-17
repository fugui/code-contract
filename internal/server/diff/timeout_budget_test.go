package diff

import (
	"testing"
	"time"
)

func TestCalcReplayTaskTimeoutBudget(t *testing.T) {
	// 1. 默认值回退：perItemTimeoutMs <= 0 或 totalRequests <= 0
	if got := calcReplayTaskTimeoutBudget(0, 0); got != 30*time.Second {
		t.Fatalf("expected 30s default budget for (0,0), got %v", got)
	}
	if got := calcReplayTaskTimeoutBudget(-100, -3); got != 30*time.Second {
		t.Fatalf("expected 30s default budget for negative inputs, got %v", got)
	}

	// 2. 多条请求按单请求超时线性放大
	if got := calcReplayTaskTimeoutBudget(30000, 4); got != 120*time.Second {
		t.Fatalf("expected 120s budget for 30000ms * 4, got %v", got)
	}
	if got := calcReplayPollTimeout(30000, 4); got != 130*time.Second {
		t.Fatalf("expected 130s poll timeout for 30000ms * 4, got %v", got)
	}
	if got := calcReplayStaleThreshold(30000, 4); got != 180*time.Second {
		t.Fatalf("expected 180s stale threshold for 30000ms * 4, got %v", got)
	}
	if got := calcReplayLeaseTTL(30000, 4); got != 240*time.Second {
		t.Fatalf("expected 240s lease ttl for 30000ms * 4, got %v", got)
	}

	// 3. 超大批次上限截顶（不超过 30m）
	if got := calcReplayTaskTimeoutBudget(60000, 100); got != maxReplayTaskPollBudget {
		t.Fatalf("expected capped budget %v, got %v", maxReplayTaskPollBudget, got)
	}
	if got := calcReplayPollTimeout(60000, 100); got != maxReplayTaskPollBudget+10*time.Second {
		t.Fatalf("expected capped poll timeout %v, got %v", maxReplayTaskPollBudget+10*time.Second, got)
	}
	if got := calcReplayLeaseTTL(60000, 100); got != maxReplayTaskPollBudget+120*time.Second {
		t.Fatalf("expected capped lease ttl %v, got %v", maxReplayTaskPollBudget+120*time.Second, got)
	}
}
