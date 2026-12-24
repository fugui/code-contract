package diff

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	commonAudit "code-common/backend/audit"
	"code-contract/config"
	"code-contract/internal/server/decoder"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"gorm.io/gorm"
)

const (
	ErrCodeEventInjectionPlanInvalid     = "EVENT_INJECTION_PLAN_INVALID"
	ErrCodeEventInjectionSharedForbidden = "EVENT_INJECTION_SHARED_FORBIDDEN"
	ErrCodeEventInjectionUIDMismatch     = "EVENT_INJECTION_UID_MISMATCH"
	ErrCodeEventInjectionAgentNotReady   = "EVENT_INJECTION_AGENT_NOT_READY"
	ErrCodeStatefulOpRequiresEventChain  = "STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN"
	ErrCodeTriggerSourceForbidden        = "TRIGGER_SOURCE_FORBIDDEN"
)

// EventInjectionValidationError 结构化事件注入前置校验错误 (403/422)
type EventInjectionValidationError struct {
	HTTPStatus          int                 `json:"-"`
	Code                string              `json:"code"`
	Message             string              `json:"error"`
	AffectedItems       []uint64            `json:"affected_items,omitempty"`
	MissingDependencies []MissingDependency `json:"missing_dependencies,omitempty"`
}

func (e *EventInjectionValidationError) Error() string {
	return fmt.Sprintf("%d %s: %s", e.HTTPStatus, e.Code, e.Message)
}

// EventInjectionValidationInput 前置校验输入
type EventInjectionValidationInput struct {
	Records         []models.RpcRecord
	MockActionIDs   map[uint64][]int32
	AllowedBindings []models.ContractEventBinding
	Plans           []agentproto.EventInjectionPlan
}

type EventInjectionAuthMetadata struct {
	TargetPID   uint32  `json:"target_pid"`
	Mode        string  `json:"mode"`
	PolicyID    uint64  `json:"policy_id,omitempty"`
	Endpoint    string  `json:"csg_endpoint"`
	ExpectedUID *uint32 `json:"expected_tenant_uid"`
	Fingerprint string  `json:"plan_fingerprint"`
	CI          bool    `json:"ci"`
}

// ValidateEventInjectionPlans 校验因果前置、白名单绑定、Oneway 拒绝、actionId 一致性/改写(fail-closed)。目标身份和通道由 authorizeEvents 核验。
func ValidateEventInjectionPlans(in EventInjectionValidationInput) ([]agentproto.EventInjectionPlan, error) {
	if len(in.Plans) == 0 {
		return nil, nil
	}

	// E2 + ADR-46 D7.1: 构建当前版本有效的重放注入白名单索引
	// 严格解耦 enabled 与 inject_enabled：仅 status=ENABLED && enabled=true && inject_enabled=true && stateful=true 才允许重放注入
	allowedTopics := make(map[string]models.ContractEventBinding, len(in.AllowedBindings))
	disabledInjectTopics := make(map[string]bool)
	for _, b := range in.AllowedBindings {
		if !b.IsEffectiveEnabled() {
			continue
		}
		t := strings.TrimSpace(b.Topic)
		if t == "" {
			continue
		}
		if !b.InjectEnabled || !b.Stateful {
			disabledInjectTopics[t] = true
			continue
		}
		if _, exists := allowedTopics[t]; !exists {
			allowedTopics[t] = b
		}
	}

	recIndex := make(map[uint64]int, len(in.Records))
	for i, r := range in.Records {
		recIndex[r.ID] = i
	}

	out := make([]agentproto.EventInjectionPlan, 0, len(in.Plans))
	for idx, p := range in.Plans {
		topic := strings.TrimSpace(p.Topic)
		if topic == "" {
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("第 %d 条事件注入计划缺少 topic", idx+1),
			}
		}
		if _, whitelisted := allowedTopics[topic]; !whitelisted {
			msg := fmt.Sprintf("事件 topic %q 未在当前产品版本有效的 contract_event_bindings 重放注入白名单中", topic)
			if disabledInjectTopics[topic] {
				msg = fmt.Sprintf("事件 topic %q 未开启重放注入白名单 (inject_enabled=false) 或为 B 类非有状态事件 (stateful=false)，禁止重放注入（ADR-46 D7）", topic)
			}
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    msg,
			}
		}
		if len(p.PayloadSnapshot) == 0 {
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("事件 %s 缺少 payload_snapshot 快照", topic),
			}
		}
		targetPos, hasTarget := recIndex[p.TargetRecordID]
		if !hasTarget {
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("事件 %s 目标 target_record_id=%d 不在当前重放条目中", topic, p.TargetRecordID),
			}
		}
		// P2-2: Oneway 请求在执行器中无应答等待窗口，禁止作为事件注入目标
		targetRec := in.Records[targetPos]
		if isOnewayReplayRecord(targetRec) {
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("事件 %s 目标条目 target_record_id=%d 为 Oneway 请求，不支持挂载事件注入计划", topic, p.TargetRecordID),
			}
		}
		prePos, hasPre := recIndex[p.PreconditionItemID]
		if p.PreconditionItemID == 0 || !hasPre || prePos >= targetPos {
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("事件 %s 的 precondition_item_id=%d 必须存在且先于 target_record_id=%d", topic, p.PreconditionItemID, p.TargetRecordID),
			}
		}

		offset := p.CorrelationOffset
		if offset == 0 && len(p.PayloadSnapshot) == models.DefaultActionResultPayloadLen {
			offset = models.DefaultActionResultCorrelationOffset
		}
		if offset < 0 || offset > len(p.PayloadSnapshot)-4 {
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("事件 %s 载荷长度 %d 无法匹配 correlation_offset=%d", topic, len(p.PayloadSnapshot), offset),
			}
		}

		snapCopy := make([]byte, len(p.PayloadSnapshot))
		copy(snapCopy, p.PayloadSnapshot)
		origID := int32(binary.LittleEndian.Uint32(snapCopy[offset : offset+4]))

		// E4 fail-closed: 必须从前置条目的 Mock 应答中解析出有效 actionids 并核验一致性/显式映射
		mockIDs := in.MockActionIDs[p.PreconditionItemID]
		if len(mockIDs) == 0 {
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("事件 %s 前置条目 precondition_item_id=%d 未解析出有效的 Mock actionids，拒绝 fail-open 跳过校验", topic, p.PreconditionItemID),
			}
		}
		matched := false
		for _, mid := range mockIDs {
			if mid == origID {
				matched = true
				break
			}
		}
		if !matched || len(p.ActionIDRewriteMap) > 0 {
			mapped, hasMap := p.ActionIDRewriteMap[origID]
			if !hasMap {
				return nil, &EventInjectionValidationError{
					HTTPStatus: http.StatusUnprocessableEntity,
					Code:       ErrCodeEventInjectionPlanInvalid,
					Message:    fmt.Sprintf("事件 %s 载荷 actionId=%d 与前置 Mock SCQueueActionRep.actionids=%v 不一致，必须提供显式 action_id_rewrite_map", topic, origID, mockIDs),
				}
			}
			mappedMatches := false
			for _, mid := range mockIDs {
				if mid == mapped {
					mappedMatches = true
					break
				}
			}
			if !mappedMatches {
				return nil, &EventInjectionValidationError{
					HTTPStatus: http.StatusUnprocessableEntity,
					Code:       ErrCodeEventInjectionPlanInvalid,
					Message:    fmt.Sprintf("事件 %s action_id_rewrite_map 目标值 %d 未命中前置 Mock actionids=%v", topic, mapped, mockIDs),
				}
			}
			binary.LittleEndian.PutUint32(snapCopy[offset:offset+4], uint32(mapped))
		}

		p.Topic = topic
		p.CorrelationOffset = offset
		if strings.TrimSpace(p.CorrelationField) == "" {
			p.CorrelationField = models.DefaultActionResultCorrelationField
		}
		if strings.TrimSpace(p.ConsumerOperation) == "" {
			p.ConsumerOperation = "SCGetActionResultA"
		}
		if p.OriginalActionID == nil {
			p.OriginalActionID = &origID
		}
		p.ActionIDRewriteMap = nil
		p.PayloadSnapshot = snapCopy
		out = append(out, p)
	}
	return out, nil
}

func isOnewayReplayRecord(rec models.RpcRecord) bool {
	if rec.ReqType == crosrpc.ReqTypeOneway || strings.EqualFold(strings.TrimSpace(rec.ExchangeType), models.ExchangeOneway) {
		return true
	}
	if len(rec.RawReqPacket) > 24+136 && rec.RawReqPacket[24+136] == crosrpc.ReqTypeOneway {
		return true
	}
	return false
}

// ValidateMutationPatches 限制黄金用例 MutationPatch 仅作用于 REQ 与 MOCK_RSP
func ValidateMutationPatches(patches []models.MutationPatch) error {
	for _, p := range patches {
		if err := models.ValidateMutationPatchScope(p.TargetScope); err != nil {
			return &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    err.Error(),
			}
		}
	}
	return nil
}

// BuildGoldenSuiteEventPlans 从黄金套件条目自包含快照重构事件注入计划与条目因果序，免疫源事件分区过期
func suiteEntries(items []models.GoldenSuiteItem) []models.RpcRecord {
	records := make([]models.RpcRecord, 0, len(items))
	for _, it := range items {
		records = append(records, models.RpcRecord{
			ID:    it.ID,
			SeqNo: int64(it.OrderNo), RawReqPacket: it.RawReqPacket,
			ServiceName: it.ServiceName,
			Operation:   it.Operation,
		})

	}
	return records
}

func BuildGoldenSuiteEventPlans(items []models.GoldenSuiteItem) ([]models.RpcRecord, []agentproto.EventInjectionPlan) {
	records := suiteEntries(items)
	var plans []agentproto.EventInjectionPlan
	for _, it := range items {
		if len(it.EventInjectionSnapshots) == 0 {
			continue
		}
		var itemPlans []agentproto.EventInjectionPlan
		if err := json.Unmarshal(it.EventInjectionSnapshots, &itemPlans); err != nil || len(itemPlans) == 0 {
			continue
		}
		for _, p := range itemPlans {
			p.TargetRecordID = it.ID
			// 前置 ID 已在固化批次中解析。派生条目的目标为自身，禁止再按源记录 ID 映射。
			plans = append(plans, p)
		}
	}
	return records, plans
}

func planTopics(plans []agentproto.EventInjectionPlan) []string {
	var topics []string
	seen := map[string]bool{}
	for _, p := range plans {
		if !seen[p.Topic] {
			seen[p.Topic] = true
			topics = append(topics, p.Topic)
		}
	}
	return topics
}

// AssignServerIdempotencyKeys 服务端生成并覆写确定性幂等键前缀 (replay_task_id:item_id:event_record_id)
func AssignServerIdempotencyKeys(taskID uint64, plans []agentproto.EventInjectionPlan) []agentproto.EventInjectionPlan {
	if len(plans) == 0 || taskID == 0 {
		return plans
	}
	out := make([]agentproto.EventInjectionPlan, len(plans))
	copy(out, plans)
	for i := range out {
		var evID uint64
		if out[i].EventRecordID != nil {
			evID = *out[i].EventRecordID
		}
		out[i].IdempotencyKey = fmt.Sprintf("%d:%d:%d", taskID, out[i].TargetRecordID, evID)
	}
	return out
}

// HydrateEventInjectionPlans 从 contract_event_records 校验并补齐载荷快照（E3：强制校验 event_record_id 归属、topic 与 SHA-256 来源）
func HydrateEventInjectionPlans(
	ctx context.Context,
	db *gorm.DB,
	productID uint,
	sessionID uint64,
	plans []agentproto.EventInjectionPlan,
) ([]agentproto.EventInjectionPlan, error) {
	if len(plans) == 0 {
		return plans, nil
	}
	for i := range plans {
		refType := strings.ToUpper(strings.TrimSpace(plans[i].ReferenceType))
		if refType == "OBSERVATION" || refType == "OBSERVATION_RECORD" {
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("第 %d 条事件注入计划引用了盲录观测记录，观测层严禁用于重放注入（ADR-46 D4）", i+1),
			}
		}
	}
	if db == nil {
		return nil, &EventInjectionValidationError{
			HTTPStatus: http.StatusServiceUnavailable,
			Code:       ErrCodeEventInjectionPlanInvalid,
			Message:    "数据库未就绪，无法校验事件载荷来源",
		}
	}
	out := make([]agentproto.EventInjectionPlan, len(plans))
	copy(out, plans)
	for i := range out {
		refType := strings.ToUpper(strings.TrimSpace(out[i].ReferenceType))
		if refType == "OBSERVATION" || refType == "OBSERVATION_RECORD" {
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("第 %d 条事件注入计划引用了盲录观测记录，观测层严禁用于重放注入（ADR-46 D4）", i+1),
			}
		}
		if out[i].EventRecordID == nil || *out[i].EventRecordID == 0 {
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("第 %d 条事件注入计划缺少 event_record_id，严禁无来源任意载荷注入", i+1),
			}
		}
		q := db.WithContext(ctx).Where("id = ?", *out[i].EventRecordID)
		if productID > 0 {
			q = q.Where("product_id = ?", productID)
		}
		if sessionID > 0 {
			q = q.Where("session_id = ?", sessionID)
		}
		var rec models.ContractEventRecord
		if err := q.First(&rec).Error; err != nil {
			var obsCnt int64
			if db.Migrator().HasTable(&models.PubsubObservationRecord{}) {
				_ = db.WithContext(ctx).Model(&models.PubsubObservationRecord{}).Where("id = ?", *out[i].EventRecordID).Count(&obsCnt).Error
			}
			if obsCnt > 0 {
				return nil, &EventInjectionValidationError{
					HTTPStatus: http.StatusUnprocessableEntity,
					Code:       ErrCodeEventInjectionPlanInvalid,
					Message:    fmt.Sprintf("引用的记录 ID:%d 属于盲录观测层，观测记录严禁用于重放注入，请审核启用绑定后重新录制契约事件（ADR-46 D4）", *out[i].EventRecordID),
				}
			}
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("引用的事件记录 event_record_id=%d 不存在、跨项目越权或已过期清理", *out[i].EventRecordID),
			}
		}
		if len(rec.PayloadBytes) == 0 {
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("引用的事件记录 event_record_id=%d 载荷为空，禁止重放注入", rec.ID),
			}
		}
		if strings.EqualFold(rec.Side, models.EventSideDeliver) {
			if rec.PublisherArchProcessID == 0 || rec.SubscriberArchProcessID == 0 || len(rec.PayloadBytes) != models.DefaultActionResultPayloadLen {
				return nil, &EventInjectionValidationError{
					HTTPStatus: http.StatusUnprocessableEntity,
					Code:       ErrCodeEventInjectionPlanInvalid,
					Message:    "DELIVER 契约记录缺少独立核实的发布者/订阅者来源证明或载荷不完整，禁止重放注入",
				}
			}
		}
		reqTopic := strings.TrimSpace(out[i].Topic)
		if reqTopic != "" && reqTopic != rec.Topic {
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("事件 plan topic %q 与源记录 event_record_id=%d 的 topic %q 不一致", reqTopic, rec.ID, rec.Topic),
			}
		}
		expectedSHA := strings.ToLower(strings.TrimSpace(rec.PayloadSHA256))
		if expectedSHA == "" {
			sum := sha256.Sum256(rec.PayloadBytes)
			expectedSHA = hex.EncodeToString(sum[:])
		}
		if len(out[i].PayloadSnapshot) > 0 {
			clientSum := sha256.Sum256(out[i].PayloadSnapshot)
			clientSHA := hex.EncodeToString(clientSum[:])
			if clientSHA != expectedSHA {
				return nil, &EventInjectionValidationError{
					HTTPStatus: http.StatusUnprocessableEntity,
					Code:       ErrCodeEventInjectionPlanInvalid,
					Message:    fmt.Sprintf("事件 event_record_id=%d payload_snapshot SHA-256 校验失败，禁止伪造或篡改事件载荷", rec.ID),
				}
			}
		}
		out[i].PayloadSnapshot = append([]byte(nil), rec.PayloadBytes...)
		out[i].Topic = rec.Topic
		out[i].SourcePublisherArchID = rec.PublisherArchProcessID
		out[i].SourceBindingIDs = nil
		if rec.BindingID != nil {
			out[i].SourceBindingIDs = []uint64{*rec.BindingID}
		} else if len(rec.BindingIDs) > 0 {
			if err := json.Unmarshal(rec.BindingIDs, &out[i].SourceBindingIDs); err != nil {
				return nil, invalidChain("事件的绑定清单损坏")
			}
		}
		out[i].OriginalActionID = nil
		out[i].ReferenceType = ""
		out[i].RecordedTraceID = 0
		if out[i].RecordedTraceID == 0 && rec.TraceID != "" {
			if tid, pErr := strconv.ParseUint(rec.TraceID, 10, 64); pErr == nil {
				out[i].RecordedTraceID = tid
			}
		}
	}
	return out, nil
}

// ExtractMockActionIDsByPrecondition 从前置条目的 SCQueueActionA Mock 应答中提取 actionids
func ExtractMockActionIDsByPrecondition(
	dec *decoder.Registry,
	productID uint,
	scopedMocks map[uint64][]agentproto.MockRuleDownstream,
) map[uint64][]int32 {
	out := make(map[uint64][]int32)
	if dec == nil || len(scopedMocks) == 0 {
		return out
	}
	seenByRec := make(map[uint64]map[int32]bool)
	for recID, rules := range scopedMocks {
		seen := seenByRec[recID]
		if seen == nil {
			seen = make(map[int32]bool)
			seenByRec[recID] = seen
		}
		add := func(id int32) {
			if !seen[id] {
				seen[id] = true
				out[recID] = append(out[recID], id)
			}
		}
		for _, rule := range rules {
			parsedReq, err := crosrpc.ParsePacket(rule.ReqPacket)
			if err != nil || parsedReq == nil || parsedReq.Req == nil {
				continue
			}
			if parsedReq.Req.Operation != "SCQueueActionA" {
				continue
			}
			for _, rspFrame := range rule.RspPackets {
				parsedRsp, rErr := crosrpc.ParsePacket(rspFrame)
				if rErr != nil || parsedRsp == nil || len(rspFrame) <= parsedRsp.PayloadOffset {
					continue
				}
				res := dec.DecodePayloadToJSONForProduct(productID, parsedReq.Req.ServiceName, parsedReq.Req.Operation, crosrpc.MsgTypeRsp, rspFrame[parsedRsp.PayloadOffset:])
				if len(res.JSONBytes) == 0 {
					continue
				}
				var doc any
				if json.Unmarshal(res.JSONBytes, &doc) != nil {
					continue
				}
				// 真实 SCQueueActionRep 解码形如 {"actionIds": {"actionIds": [1000026], ...}}（嵌套对象），
				// 必须递归下钻且不在外层同名 key 处截断，并兼容数组包对象。
				walkActionIDFields(doc, add)
			}
		}
	}
	return out
}

func walkActionIDFields(node any, add func(int32)) {
	switch typed := node.(type) {
	case map[string]any:
		for k, v := range typed {
			lk := strings.ToLower(strings.TrimSpace(k))
			if lk == "actionids" || lk == "action_ids" || lk == "actionid" || lk == "action_id" {
				switch val := v.(type) {
				case []any:
					for _, elem := range val {
						if id, ok := coerceActionIDInt32(elem); ok {
							add(id)
						} else {
							walkActionIDFields(elem, add)
						}
					}
				case map[string]any:
					walkActionIDFields(val, add)
				default:
					if id, ok := coerceActionIDInt32(v); ok {
						add(id)
					}
				}
			} else {
				walkActionIDFields(v, add)
			}
		}
	case []any:
		for _, elem := range typed {
			walkActionIDFields(elem, add)
		}
	}
}

func coerceActionIDInt32(v any) (int32, bool) {
	switch n := v.(type) {
	case float64:
		if math.Trunc(n) == n && n >= math.MinInt32 && n <= math.MaxInt32 {
			return int32(n), true
		}
	case int64:
		if n >= math.MinInt32 && n <= math.MaxInt32 {
			return int32(n), true
		}
	case int32:
		return n, true
	case int:
		if n >= math.MinInt32 && n <= math.MaxInt32 {
			return int32(n), true
		}
	case string:
		if id, err := strconv.ParseInt(strings.TrimSpace(n), 10, 32); err == nil {
			return int32(id), true
		}
	case json.Number:
		if id, err := n.Int64(); err == nil && id >= math.MinInt32 && id <= math.MaxInt32 {
			return int32(id), true
		}
	}
	return 0, false
}

func resolveAuditUsername(db *gorm.DB, actorID uint) string {
	if actorID == 0 {
		return "system"
	}
	if db != nil && db.Migrator().HasTable(&models.User{}) {
		var u models.User
		if err := db.Select("username").Where("id = ?", actorID).First(&u).Error; err == nil && strings.TrimSpace(u.Username) != "" {
			return u.Username
		}
	}
	return fmt.Sprintf("user_%d", actorID)
}

func buildEventInjectionAuditLogs(
	db *gorm.DB,
	taskID uint64,
	actorID uint,
	authCredential string,
	plans []agentproto.EventInjectionPlan,
	traces []agentproto.EventTraceEntry,
	fallbackOutcome string,
	statusCode int,
) []*models.SysAuditLog {
	if len(plans) == 0 && len(traces) == 0 {
		return nil
	}
	if statusCode == 0 {
		statusCode = http.StatusOK
	}
	if strings.TrimSpace(fallbackOutcome) == "" {
		fallbackOutcome = "DISPATCHED"
	}
	username := resolveAuditUsername(db, actorID)
	traceByKey := make(map[string]agentproto.EventTraceEntry)
	for _, tr := range traces {
		if tr.PlanIdempotencyKey != "" {
			traceByKey[tr.PlanIdempotencyKey] = tr
		}
	}
	// 门禁、任务与审计采用同一套消费证据判定，不能把错配回执记为已消费。
	if fallbackOutcome == "DISPATCHED" {
		for _, issue := range ConsumptionIssues(plans, traces) {
			tr := traceByKey[issue.PlanIdempotencyKey]
			tr.RecordID, tr.EventRecordID = issue.RecordID, issue.EventRecordID
			tr.Status, tr.Attempts, tr.InjectedActionID = issue.Status, issue.Attempts, issue.InjectedActionID
			traceByKey[issue.PlanIdempotencyKey] = tr
		}
	}
	logs := make([]*models.SysAuditLog, 0, len(plans))
	for _, p := range plans {
		sum := sha256.Sum256(p.PayloadSnapshot)
		shaHex := hex.EncodeToString(sum[:])
		outcome := fallbackOutcome
		var targetUID uint32
		tr, ok := traceByKey[p.IdempotencyKey]
		if ok && tr.RecordID == p.TargetRecordID {
			outcome = tr.Status
			targetUID = tr.TargetUID
		}
		logs = append(logs, &models.SysAuditLog{
			CreatedAt:  time.Now(),
			Service:    config.ServiceName,
			Module:     config.ModuleKey,
			Action:     "event_channel_inject",
			Level:      "P2",
			Summary:    fmt.Sprintf("契约事件注入: task=%d, topic=%s, sha256=%s, uid=%d, auth=%s, result=%s, key=%s, attempts=%d, event=%d, original=%v, injected=%v", taskID, p.Topic, shaHex, targetUID, authCredential, outcome, p.IdempotencyKey, tr.Attempts, tr.EventRecordID, auditID(tr.OriginalActionID), auditID(tr.InjectedActionID)),
			TargetType: "replay_task",
			TargetID:   fmt.Sprintf("%d", taskID),
			UserID:     actorID,
			Username:   username,
			StatusCode: statusCode,
		})
	}
	return logs
}

func recordEventRejection(db *gorm.DB, actor uint, plans []agentproto.EventInjectionPlan, err error) {
	status, outcome := http.StatusInternalServerError, "FAILED"
	var validation *EventInjectionValidationError
	switch {
	case errors.As(err, &validation):
		status, outcome = validation.HTTPStatus, validation.Code
		if validation.Code == ErrCodeEventInjectionSharedForbidden {
			outcome = "DENIED_SHARED"
		}
	case errors.Is(err, ErrForbiddenPrivateAgent):
		status, outcome = http.StatusForbidden, "DENIED_PRIVATE"
	}
	recordEventInjectionAudit(db, 0, actor, "DENIED", plans, nil, outcome, status)
}

func recordEventInjectionAudit(
	db *gorm.DB,
	taskID uint64,
	actorID uint,
	authCredential string,
	plans []agentproto.EventInjectionPlan,
	traces []agentproto.EventTraceEntry,
	fallbackOutcome string,
	statusCode int,
) {
	for _, entry := range buildEventInjectionAuditLogs(db, taskID, actorID, authCredential, plans, traces, fallbackOutcome, statusCode) {
		commonAudit.Push(entry)
	}
}

func auditBlind(db *gorm.DB, userID uint, task *models.ReplayTask, e StatefulException, skipped map[uint64]bool) {
	typ, id := "replay_task", task.ID
	if task.GoldenSuiteID != nil {
		typ, id = "golden_suite", *task.GoldenSuiteID
	}
	commonAudit.Push(&models.SysAuditLog{CreatedAt: time.Now(), Service: config.ServiceName, Module: config.ModuleKey, Action: "allow_stateful_blind", Level: "P2", Summary: fmt.Sprintf("手工缺计划例外 product=%d agent=%d process=%d entries=%v reason=%q", task.ProductID, task.AgentID, *task.TargetProcessID, skipped, e.Reason), TargetType: typ, TargetID: fmt.Sprint(id), UserID: userID, Username: resolveAuditUsername(db, userID), StatusCode: 200})
}

func auditID(v *int32) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprint(*v)
}
