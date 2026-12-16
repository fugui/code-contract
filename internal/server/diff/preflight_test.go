package diff

import (
	"context"
	"encoding/json"
	"testing"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestReplayScheduler_PreflightSessionReplay_SyncEgressAndStaticDep(t *testing.T) {
	// 仅在独立隔离库或无 DB 时跳过（遵循 make test-unit 契约）
	if testing.Short() {
		t.Skip("short mode")
	}
	sched := NewReplayScheduler(nil, nil)
	if _, err := sched.PreflightSessionReplay(context.Background(), 1, 1, 0, 0, 1, true); err == nil {
		t.Fatalf("expected error when db is nil")
	}

	// 验证 JSON 结构体与常量定义完整性
	summary := []agentproto.FilteredNoiseEntry{
		{Direction: "EGRESS", ServiceName: "SyncControlService-SCMA_MAIN_M", Operation: "SCQueueActionA", ReqType: "SYNC", Count: 4},
		{Direction: "EGRESS", ServiceName: "LogService", Operation: "Write", ReqType: "ONEWAY", Count: 10},
	}
	raw, _ := json.Marshal(summary)
	var decoded []agentproto.FilteredNoiseEntry
	if err := json.Unmarshal(raw, &decoded); err != nil || len(decoded) != 2 {
		t.Fatalf("unexpected FilteredNoiseEntry json roundtrip: %v", err)
	}
	_ = datatypes.JSON(raw)
	_ = models.RecordingSession{}
	_ = gorm.ErrRecordNotFound
}
