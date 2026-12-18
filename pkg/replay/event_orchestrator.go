package replay

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"code-contract/pkg/agentproto"
)

// EventInjectorFunc injects a single event payload for plan and attempt (1-based),
// returning the generated replay_trace_id and target Linux UID.
type EventInjectorFunc func(ctx context.Context, plan agentproto.EventInjectionPlan, payload []byte, attempt int) (replayTraceID uint64, targetUID uint32, err error)

// EventConsumptionWaitWindow computes ADR-42 D5.3 consumption wait window: min(2s, item_timeout/3).
func EventConsumptionWaitWindow(itemTimeout time.Duration) time.Duration {
	if itemTimeout <= 0 {
		itemTimeout = 30 * time.Second
	}
	w := itemTimeout / 3
	if w > 2*time.Second {
		w = 2 * time.Second
	}
	if w <= 0 {
		w = 50 * time.Millisecond
	}
	return w
}

type consumeKey struct {
	service  string
	recordID uint64
	actionID int32
}

type consumeNotification struct {
	tier string
	op   string
	atNs int64
}

// EventOrchestrator coordinates precondition gating, causal injection after SetActiveRecordID,
// SCGetActionResultA consumption confirmation, and 1x retry.
type EventOrchestrator struct {
	mu            sync.Mutex
	plansByTarget map[uint64][]agentproto.EventInjectionPlan
	completed     map[uint64]bool
	waiters       map[consumeKey]chan consumeNotification
	sendMu        sync.Mutex
	injector      EventInjectorFunc
	traces        []agentproto.EventTraceEntry
}

// NewEventOrchestrator builds an orchestrator from ExecuteReplayReq plans.
func NewEventOrchestrator(plans []agentproto.EventInjectionPlan, injector EventInjectorFunc) *EventOrchestrator {
	byTarget := make(map[uint64][]agentproto.EventInjectionPlan)
	for _, p := range plans {
		byTarget[p.TargetRecordID] = append(byTarget[p.TargetRecordID], p)
	}
	return &EventOrchestrator{
		plansByTarget: byTarget,
		completed:     make(map[uint64]bool),
		waiters:       make(map[consumeKey]chan consumeNotification),

		injector: injector,
	}
}

// HasPlans reports whether targetRecordID has any attached EventInjectionPlans.
func (o *EventOrchestrator) HasPlans(targetRecordID uint64) bool {
	if o == nil {
		return false
	}
	return len(o.plansByTarget[targetRecordID]) > 0
}

// MarkItemCompleted records whether an item completed PASS so downstream plans can unlock.
func (o *EventOrchestrator) MarkItemCompleted(recordID uint64, passed bool) {
	if o == nil || !passed {
		return
	}
	o.mu.Lock()
	o.completed[recordID] = true
	o.mu.Unlock()
}

// ObserveMockHit is registered on ScopedMockMatcher.SetHitObserver to detect SCGetActionResultA consumption.
func (o *EventOrchestrator) ObserveMockHit(recordID uint64, tier MatchResultType, svc, op string, reqPayload []byte) {
	if o == nil {
		return
	}
	observedAt := time.Now().UnixNano()
	if tier != MatchHitScoped && tier != MatchHitScopedSeq {
		return
	}
	o.mu.Lock()
	plans := o.plansByTarget[recordID]
	o.mu.Unlock()
	if len(plans) == 0 {
		return
	}

	var consumerService string
	var fieldNum uint32
	matchedOp := false
	for _, p := range plans {
		if p.ConsumerServiceName != "" && svc != p.ConsumerServiceName {
			continue
		}
		wantOp := strings.TrimSpace(p.ConsumerOperation)
		if wantOp == "" {
			wantOp = "SCGetActionResultA"
		}
		if strings.EqualFold(strings.TrimSpace(op), wantOp) {
			consumerService = p.ConsumerServiceName
			matchedOp = true
			if p.ConsumerFieldNum > 0 {
				fieldNum = p.ConsumerFieldNum
			}
			break
		}
	}
	if !matchedOp {
		return
	}

	aid, ok, err := ReadActionIDFromRequest(reqPayload, fieldNum)
	if err != nil || !ok {
		return
	}
	note := consumeNotification{
		tier: string(tier),
		op:   op,
		atNs: observedAt,
	}
	key := consumeKey{service: consumerService, recordID: recordID, actionID: aid}

	o.mu.Lock()
	ch := o.waiters[key]
	o.mu.Unlock()
	if ch != nil {
		select {
		case ch <- note:
		default:
		}
	}
}

// ExecuteForItem runs all EventInjectionPlans for targetRecordID.
// Caller MUST have already called matcher.SetActiveRecordID(targetRecordID).
func (o *EventOrchestrator) ExecuteForItem(
	ctx context.Context,
	targetRecordID uint64,
	itemTimeout time.Duration,
) []agentproto.EventTraceEntry {
	if o == nil {
		return nil
	}
	plans := o.plansByTarget[targetRecordID]
	if len(plans) == 0 {
		return nil
	}

	waitWindow := EventConsumptionWaitWindow(itemTimeout)
	// 首次发送保持计划顺序，消费等待互不阻塞。允许收到全部通知后才查询结果。
	out := make([]agentproto.EventTraceEntry, len(plans))
	var wg sync.WaitGroup
	for i, plan := range plans {
		sent := make(chan struct{})
		wg.Add(1)
		go func() { defer wg.Done(); out[i] = o.runPlan(ctx, plan, waitWindow, sent) }()
		<-sent
	}
	wg.Wait()
	o.mu.Lock()
	o.traces = append(o.traces, out...)
	o.mu.Unlock()
	return out
}

// AllTraces returns all EventTraceEntry items recorded across the replay task.
func (o *EventOrchestrator) AllTraces() []agentproto.EventTraceEntry {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]agentproto.EventTraceEntry, len(o.traces))
	copy(out, o.traces)
	return out
}

func (o *EventOrchestrator) runSinglePlan(
	ctx context.Context,
	plan agentproto.EventInjectionPlan,
	waitWindow time.Duration,
) agentproto.EventTraceEntry {
	return o.runPlan(ctx, plan, waitWindow, nil)
}
func (o *EventOrchestrator) runPlan(ctx context.Context, plan agentproto.EventInjectionPlan, waitWindow time.Duration, sent chan struct{}) agentproto.EventTraceEntry {
	notify := func() {
		if sent != nil {
			close(sent)
			sent = nil
		}
	}
	defer notify()
	payloadCopy, origID, injectedID, err := preparePlanPayload(plan)
	sum := sha256.Sum256(payloadCopy)

	entry := agentproto.EventTraceEntry{
		RecordID:           plan.TargetRecordID,
		PreconditionItemID: plan.PreconditionItemID,
		Topic:              plan.Topic,
		PlanIdempotencyKey: plan.IdempotencyKey,
		IdempotencyKey:     plan.IdempotencyKey,
		RecordedTraceID:    plan.RecordedTraceID,
		CorrelationField:   plan.CorrelationField,
		PayloadSHA256:      hex.EncodeToString(sum[:]),
		ConsumerOperation:  plan.ConsumerOperation,
	}
	if plan.EventRecordID != nil {
		entry.EventRecordID = *plan.EventRecordID
	}
	if entry.ConsumerOperation == "" {
		entry.ConsumerOperation = "SCGetActionResultA"
	}
	if origID != nil {
		v := *origID
		entry.OriginalActionID = &v
	}
	if injectedID != nil {
		v := *injectedID
		entry.InjectedActionID = &v
	}
	if err != nil {
		entry.Status = agentproto.EventTraceStatusInjectFailed
		entry.ErrorMessage = err.Error()
		return entry
	}

	o.mu.Lock()
	preOK := plan.PreconditionItemID == 0 || o.completed[plan.PreconditionItemID]
	o.mu.Unlock()
	if !preOK {
		entry.Status = agentproto.EventTraceStatusInjectDisabled
		entry.ErrorMessage = fmt.Sprintf("前置 item #%d 未完成 PASS，禁止触发事件注入", plan.PreconditionItemID)
		return entry
	}

	if o.injector == nil {
		entry.Status = agentproto.EventTraceStatusInjectDisabled
		entry.ErrorMessage = "Agent 事件注入器未启用"
		return entry
	}

	var key consumeKey
	var waitCh chan consumeNotification
	if injectedID != nil {
		key = consumeKey{service: plan.ConsumerServiceName, recordID: plan.TargetRecordID, actionID: *injectedID}
		waitCh = make(chan consumeNotification, 2)
		o.mu.Lock()
		if o.waiters[key] != nil {
			o.mu.Unlock()
			entry.Status = agentproto.EventTraceStatusInjectDisabled
			entry.ErrorMessage = "同一目标的 actionId 重复"
			return entry
		}
		o.waiters[key] = waitCh
		o.mu.Unlock()
		defer func() {
			o.mu.Lock()
			delete(o.waiters, key)
			o.mu.Unlock()
		}()
	}

	const maxAttempts = 2 // 初次注入 + 超时最多重注 1 次 (ADR-42 D5.3)
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if ctx.Err() != nil {
			if entry.Status == "" {
				entry.Status = agentproto.EventTraceStatusInjectFailed
				entry.ErrorMessage = ctx.Err().Error()
			}
			return entry
		}
		entry.Attempts = attempt
		planForAttempt := plan
		if plan.IdempotencyKey != "" {
			attemptKey := fmt.Sprintf("%s:%d", plan.IdempotencyKey, attempt)
			entry.IdempotencyKey = attemptKey
			planForAttempt.IdempotencyKey = attemptKey
		}
		o.sendMu.Lock()
		if attempt == 1 {
			entry.FirstSendAtNs = time.Now().UnixNano()
		}
		replayTraceID, targetUID, injErr := o.injector(ctx, planForAttempt, payloadCopy, attempt)
		o.sendMu.Unlock()
		notify()
		if replayTraceID != 0 {
			entry.ReplayTraceID = replayTraceID
		}
		if targetUID != 0 {
			entry.TargetUID = targetUID
		}
		entry.InjectedAtNs = time.Now().UnixNano()
		if injErr != nil {
			entry.Status = agentproto.EventTraceStatusInjectFailed
			entry.ErrorMessage = injErr.Error()
			continue
		}
		entry.Status = agentproto.EventTraceStatusInjected

		if waitCh == nil {
			return entry
		}

		timer := time.NewTimer(waitWindow)
	wait:
		for {
			select {
			case note := <-waitCh:
				if note.atNs < entry.FirstSendAtNs {
					continue
				}
				timer.Stop()
				entry.Status = agentproto.EventTraceStatusConsumed
				entry.ConsumedAtNs = note.atNs
				entry.ConsumerTier = note.tier
				entry.ConsumerOperation = note.op
				return entry
			case <-timer.C:
				entry.Status = agentproto.EventTraceStatusInjectedNotConsumed
				break wait
			case <-ctx.Done():
				timer.Stop()
				return entry
			}
		}
	}

	return entry
}

func preparePlanPayload(plan agentproto.EventInjectionPlan) (payload []byte, origID, injectedID *int32, err error) {
	if len(plan.PayloadSnapshot) == 0 {
		return nil, nil, nil, fmt.Errorf("replay: empty event payload_snapshot for topic %s", plan.Topic)
	}
	payload = make([]byte, len(plan.PayloadSnapshot))
	copy(payload, plan.PayloadSnapshot)

	offset := plan.CorrelationOffset
	if offset == 0 && len(payload) == 16 && strings.EqualFold(plan.CorrelationField, "actionId") {
		offset = 8
	}
	if offset >= 0 && offset <= len(payload)-4 {
		orig := int32(binary.LittleEndian.Uint32(payload[offset : offset+4]))
		inj := orig
		if len(plan.ActionIDRewriteMap) != 0 {
			return nil, nil, nil, fmt.Errorf("载荷应由服务端完成改写")
		}
		if plan.OriginalActionID != nil {
			orig = *plan.OriginalActionID
		}
		origID = &orig
		injectedID = &inj
	} else {
		return nil, nil, nil, fmt.Errorf("事件关联字段越界")
	}
	return payload, origID, injectedID, nil
}
