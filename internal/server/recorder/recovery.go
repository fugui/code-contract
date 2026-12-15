package recorder

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"

	"code-contract/internal/server/decoder"
	"code-contract/internal/server/hub"
	"code-contract/models"
)

// RestoreRecordings 仅重新订阅仍持有原租约的会话，不重复下发采集指令。
func (o *Orchestrator) RestoreRecordings(ctx context.Context) error {
	db := o.db.WithContext(ctx)
	ready, err := models.PoolWritesReady(db)
	if err != nil || !ready {
		return err
	}
	var sessions []models.RecordingSession
	if err := db.Where("status IN ?", []string{models.SessionStatusRecording, models.SessionStatusPending, models.SessionStatusStopping}).Find(&sessions).Error; err != nil {
		return err
	}
	for i := range sessions {
		s := &sessions[i]
		var ids []uint64
		if err := json.Unmarshal(s.LeasedAgentIDs, &ids); err != nil {
			return err
		}
		var agents []models.Agent
		if err := db.Where("product_id=? AND id IN ? AND lease_type=? AND lease_ref_id=? AND (lease_expires_at IS NULL OR lease_expires_at>now())", s.ProductID, ids, models.AgentLeaseRecording, s.ID).Find(&agents).Error; err != nil {
			return err
		}
		if s.Status != models.SessionStatusRecording || s.StartedAt == nil || len(agents) == 0 || len(agents) != len(ids) {
			if err := db.Model(s).Updates(map[string]any{"status": models.SessionStatusFailed, "stop_reason": "主控重启，录制启动或停止中断，或原租约已失效", "stopped_at": time.Now()}).Error; err != nil {
				return err
			}
			if err := hub.ReleaseAgentLeases(ctx, db, ids, models.AgentLeaseRecording, s.ID); err != nil {
				return err
			}
			continue
		}
		var stats struct {
			Seq      int64
			Captured int64
		}
		if err := db.Model(&models.RpcRecord{}).Where("session_id=? AND product_id=?", s.ID, s.ProductID).Select("COALESCE(max(seq_no),0) AS seq,count(*) AS captured").Scan(&stats).Error; err != nil {
			return err
		}
		seq := new(atomic.Int64)
		seq.Store(stats.Seq)
		o.assembler.sessionSeqs.Store(s.ID, seq)
		o.attachStreams(ctx, s, agents, decoder.RestoreRecording(db, s), stats.Captured)
	}
	return nil
}

// 外部取消租约、探活失败等路径可能先在数据库结束批次。
func (o *Orchestrator) releaseEndedRecordings(ctx context.Context) {
	var ids []uint64
	o.streamCancels.Range(func(k, v any) bool { ids = append(ids, k.(uint64)); return true })
	if len(ids) == 0 {
		return
	}
	var ended []models.RecordingSession
	if err := o.db.WithContext(ctx).Select("id", "leased_agent_ids").Where("id IN ? AND status IN ?", ids, []string{models.SessionStatusCompleted, models.SessionStatusFailed, models.SessionStatusCompletedByLimit}).Find(&ended).Error; err != nil {
		return
	}
	for _, s := range ended {
		cancel, ok := o.streamCancels.LoadAndDelete(s.ID)
		if !ok {
			continue
		}
		cancel.(context.CancelFunc)()
		if timer, ok := o.timers.LoadAndDelete(s.ID); ok {
			timer.(*time.Timer).Stop()
		}
		o.streamDrains.Delete(s.ID)
		if o.assembler != nil {
			o.assembler.RemoveSessionLimit(s.ID)
			o.assembler.drainRecording(s.ID)
			o.assembler.releaseRecording(s.ID)
		}
		var agents []uint64
		if json.Unmarshal(s.LeasedAgentIDs, &agents) == nil {
			_ = hub.ReleaseAgentLeases(ctx, o.db, agents, models.AgentLeaseRecording, s.ID)
		}
	}
}

func (o *Orchestrator) WatchRecordings(ctx context.Context) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			o.releaseEndedRecordings(ctx)
		}
	}
}

func (o *Orchestrator) attachStreams(ctx context.Context, s *models.RecordingSession, agents []models.Agent, pins decoder.RecordingDecoders, captured int64) {
	remaining := time.Duration(s.MaxDurationSec) * time.Second
	if remaining <= 0 {
		remaining = 30 * time.Minute
	}
	if s.StartedAt != nil {
		remaining = time.Until(s.StartedAt.Add(remaining))
	}
	if o.assembler != nil {
		o.assembler.registerRecording(s, pins)
		if limit := int64(s.MaxFrames); limit > 0 {
			if captured >= limit {
				remaining = 0
			} else {
				o.assembler.SetSessionMaxFrames(s.ID, limit-captured)
			}
		}
	}
	streamCtx, cancel := context.WithCancel(ctx)
	o.streamCancels.Store(s.ID, cancel)
	if remaining > 0 {
		for i := range agents {
			go o.startAgentStream(streamCtx, s.ID, &agents[i])
		}
	}
	id := s.ID
	timer := time.AfterFunc(remaining, func() { _, _ = o.StopSession(context.Background(), id, 0, true, "COMPLETED_BY_LIMIT") })
	o.timers.Store(id, timer)
}
