package gitclient

import (
	"context"
	"errors"
	"testing"

	"gorm.io/gorm"
)

func TestPipelineEntrypoints_ReturnImmediatelyOnCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// 传入非 nil 的占位 *gorm.DB（未初始化底层连接）；若未在入口快速检查 ctx.Err()，后续数据库调用会触发 nil dialector panic。
	dummyDB := &gorm.DB{}

	if _, err := ReNormalizeRepo(ctx, dummyDB, nil, nil, 232, PipelineOptions{AlreadyLocked: true}); !errors.Is(err, context.Canceled) {
		t.Fatalf("ReNormalizeRepo expected context.Canceled, got %v", err)
	}
	if _, err := RunFourStagePipeline(ctx, dummyDB, nil, nil, 232, PipelineOptions{AlreadyLocked: true}); !errors.Is(err, context.Canceled) {
		t.Fatalf("RunFourStagePipeline expected context.Canceled, got %v", err)
	}
	if _, err := DetectConflictsAndMarkExternalCopiesForProduct(ctx, dummyDB, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("DetectConflictsAndMarkExternalCopiesForProduct expected context.Canceled, got %v", err)
	}
}
