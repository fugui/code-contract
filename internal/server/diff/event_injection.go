package diff

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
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
)

// EventInjectionValidationError 结构化事件注入前置校验错误 (403/422)
type EventInjectionValidationError struct {
	HTTPStatus int
	Code       string
	Message    string
}

func (e *EventInjectionValidationError) Error() string {
	return fmt.Sprintf("%d %s: %s", e.HTTPStatus, e.Code, e.Message)
}

// EventInjectionValidationInput 前置校验输入
type EventInjectionValidationInput struct {
	Records            []models.RpcRecord
	MockActionIDs      map[uint64][]int32
	TargetAgent        *models.Agent
	AuthorizedForShare bool
	ExpectedTenantUID  *uint32
	ActualTenantUID    *uint32
	Plans              []agentproto.EventInjectionPlan
}

// EventInjectionAuthMetadata 记录任务级事件注入授权元信息
type EventInjectionAuthMetadata struct {
	Mode       string `json:"mode"` // "PRIVATE" | "PER_TASK" | "STANDING_GRANT"
	ApprovedBy uint   `json:"approved_by,omitempty"`
	ApprovedAt string `json:"approved_at,omitempty"`
	GrantID    uint64 `json:"grant_id,omitempty"`
}

// ValidateEventInjectionPlans 校验因果前置、actionId 一致性/改写、SHARED 授权与单 uid 隔离 (ADR-42 D5/D6)
func ValidateEventInjectionPlans(in EventInjectionValidationInput) ([]agentproto.EventInjectionPlan, error) {
	if len(in.Plans) == 0 {
		return nil, nil
	}

	if in.ExpectedTenantUID != nil && in.ActualTenantUID != nil && *in.ExpectedTenantUID != *in.ActualTenantUID {
		return nil, &EventInjectionValidationError{
			HTTPStatus: http.StatusForbidden,
			Code:       ErrCodeEventInjectionUIDMismatch,
			Message:    fmt.Sprintf("禁止跨 uid 注入契约事件 (expected=%d, actual=%d)", *in.ExpectedTenantUID, *in.ActualTenantUID),
		}
	}

	if in.TargetAgent != nil && in.TargetAgent.Scope == models.ScopeShared && !in.AuthorizedForShare {
		return nil, &EventInjectionValidationError{
			HTTPStatus: http.StatusForbidden,
			Code:       ErrCodeEventInjectionSharedForbidden,
			Message:    "SHARED 测试环境默认禁用契约事件注入，需环境所有者或管理员显式授权或授予常设授权",
		}
	}

	if in.TargetAgent != nil && !AgentEventChannelInjectReady(in.TargetAgent) {
		return nil, &EventInjectionValidationError{
			HTTPStatus: http.StatusUnprocessableEntity,
			Code:       ErrCodeEventInjectionAgentNotReady,
			Message:    "目标 Agent 事件通道 inject_ready=false 或未就绪，拒绝创建含事件注入计划的重放任务",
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
		if offset < 0 || offset+4 > len(p.PayloadSnapshot) {
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("事件 %s 载荷长度 %d 无法匹配 correlation_offset=%d", topic, len(p.PayloadSnapshot), offset),
			}
		}

		snapCopy := make([]byte, len(p.PayloadSnapshot))
		copy(snapCopy, p.PayloadSnapshot)
		origID := int32(binary.LittleEndian.Uint32(snapCopy[offset : offset+4]))

		mockIDs := in.MockActionIDs[p.PreconditionItemID]
		if len(mockIDs) > 0 {
			matched := false
			for _, mid := range mockIDs {
				if mid == origID {
					matched = true
					break
				}
			}
			if !matched {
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
		}

		p.Topic = topic
		p.CorrelationOffset = offset
		if strings.TrimSpace(p.CorrelationField) == "" {
			p.CorrelationField = models.DefaultActionResultCorrelationField
		}
		if strings.TrimSpace(p.ConsumerOperation) == "" {
			p.ConsumerOperation = "SCGetActionResultA"
		}
		p.PayloadSnapshot = snapCopy
		out = append(out, p)
	}
	return out, nil
}

// AgentEventChannelInjectReady 解析 Agent 的事件通道就绪声明并返回 inject_ready
func AgentEventChannelInjectReady(agent *models.Agent) bool {
	if agent == nil || len(agent.EventChannelCapability) == 0 {
		return false
	}
	var capDoc agentproto.ContractEventCapability
	if err := json.Unmarshal(agent.EventChannelCapability, &capDoc); err != nil {
		return false
	}
	return capDoc.InjectReady
}

// CheckStatefulSinglePacketGuard 拦截依赖有状态契约事件的单条盲放请求 (ADR-42 D4/D7)
func CheckStatefulSinglePacketGuard(records []models.RpcRecord, plans []agentproto.EventInjectionPlan, bindings []models.ContractEventBinding) error {
	if len(records) != 1 || len(plans) > 0 || len(bindings) == 0 {
		return nil
	}
	rec := records[0]
	recOp := strings.TrimSpace(rec.Operation)
	recSvc := strings.TrimSpace(rec.ServiceName)
	for _, b := range bindings {
		if !b.Enabled || !b.Stateful {
			continue
		}
		entryOp := strings.TrimSpace(b.EntryOperation)
		if entryOp == "" || entryOp != recOp {
			continue
		}
		entrySvc := strings.TrimSpace(b.EntryServiceName)
		if entrySvc != "" && recSvc != "" && entrySvc != recSvc {
			continue
		}
		return &EventInjectionValidationError{
			HTTPStatus: http.StatusUnprocessableEntity,
			Code:       ErrCodeStatefulOpRequiresEventChain,
			Message: fmt.Sprintf(
				"接口 %s 绑定了有状态契约事件 %s，严禁在无前置动作与事件注入计划下执行单条盲放，请勾选完整因果调用链后重放",
				recOp, b.Topic,
			),
		}
	}
	return nil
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

// ResolveEventInjectionAuth 统一解析 PRIVATE、PER_TASK（单次显式授权）与 STANDING_GRANT（CI/常设授权）
func ResolveEventInjectionAuth(
	agent *models.Agent,
	userID uint,
	isAdmin bool,
	explicitAuthorize bool,
	grants []models.ContractEventInjectionGrant,
	targetType string,
	targetID string,
	plans []agentproto.EventInjectionPlan,
	now time.Time,
) (*EventInjectionAuthMetadata, error) {
	if agent == nil || agent.Scope != models.ScopeShared {
		return &EventInjectionAuthMetadata{
			Mode:       "PRIVATE",
			ApprovedBy: userID,
			ApprovedAt: now.UTC().Format(time.RFC3339),
		}, nil
	}
	canExplicit := explicitAuthorize && (isAdmin || (agent.OwnerID != nil && *agent.OwnerID == userID))
	if canExplicit {
		return &EventInjectionAuthMetadata{
			Mode:       "PER_TASK",
			ApprovedBy: userID,
			ApprovedAt: now.UTC().Format(time.RFC3339),
		}, nil
	}
	fp := models.ComputeEventPlanFingerprint(plans)
	if grant := models.MatchActiveEventInjectionGrant(grants, agent.ID, targetType, targetID, fp, now); grant != nil {
		return &EventInjectionAuthMetadata{
			Mode:       "STANDING_GRANT",
			ApprovedBy: grant.AuthorizedBy,
			ApprovedAt: grant.CreatedAt.UTC().Format(time.RFC3339),
			GrantID:    grant.ID,
		}, nil
	}
	return nil, &EventInjectionValidationError{
		HTTPStatus: http.StatusForbidden,
		Code:       ErrCodeEventInjectionSharedForbidden,
		Message:    "SHARED 测试环境默认禁用契约事件注入，需管理员/所有者显式授权或配置未过期的常设授权",
	}
}

// BuildGoldenSuiteEventPlans 从黄金套件条目自包含快照重构事件注入计划与条目因果序，免疫源事件分区过期
func BuildGoldenSuiteEventPlans(items []models.GoldenSuiteItem) ([]models.RpcRecord, []agentproto.EventInjectionPlan) {
	records := make([]models.RpcRecord, 0, len(items))
	srcRecToSuiteItem := make(map[uint64]uint64, len(items))
	suiteItemSet := make(map[uint64]bool, len(items))
	for _, it := range items {
		records = append(records, models.RpcRecord{
			ID:          it.ID,
			ServiceName: it.ServiceName,
			Operation:   it.Operation,
		})
		suiteItemSet[it.ID] = true
		if it.SourceRecordID != nil && *it.SourceRecordID > 0 {
			srcRecToSuiteItem[*it.SourceRecordID] = it.ID
		}
	}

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
			if mappedPre, ok := srcRecToSuiteItem[p.PreconditionItemID]; ok {
				p.PreconditionItemID = mappedPre
			} else if !suiteItemSet[p.PreconditionItemID] && p.PreconditionItemID > 0 {
				// Leave unmapped ID as-is so ValidateEventInjectionPlans detects dangling precondition if corrupted.
			}
			plans = append(plans, p)
		}
	}
	return records, plans
}

func loadActiveEventBindings(ctx context.Context, db *gorm.DB, productID uint) []models.ContractEventBinding {
	if db == nil || !db.Migrator().HasTable(&models.ContractEventBinding{}) {
		return nil
	}
	var out []models.ContractEventBinding
	_ = db.WithContext(ctx).
		Where("product_id = ? AND enabled = ?", productID, true).
		Find(&out).Error
	return out
}

func loadActiveEventInjectionGrants(ctx context.Context, db *gorm.DB, productID uint, agentID uint64) []models.ContractEventInjectionGrant {
	if db == nil || agentID == 0 || !db.Migrator().HasTable(&models.ContractEventInjectionGrant{}) {
		return nil
	}
	var out []models.ContractEventInjectionGrant
	_ = db.WithContext(ctx).
		Where("product_id = ? AND agent_id = ? AND revoked_at IS NULL", productID, agentID).
		Find(&out).Error
	return out
}

// HydrateEventInjectionPlans 从 contract_event_records 补齐缺失的 payload_snapshot，实现源分区过期免疫
func HydrateEventInjectionPlans(ctx context.Context, db *gorm.DB, plans []agentproto.EventInjectionPlan) ([]agentproto.EventInjectionPlan, error) {
	if len(plans) == 0 || db == nil {
		return plans, nil
	}
	out := make([]agentproto.EventInjectionPlan, len(plans))
	copy(out, plans)
	for i := range out {
		if len(out[i].PayloadSnapshot) > 0 || out[i].EventRecordID == nil || *out[i].EventRecordID == 0 {
			continue
		}
		var rec models.ContractEventRecord
		if err := db.WithContext(ctx).Where("id = ?", *out[i].EventRecordID).First(&rec).Error; err != nil {
			return nil, &EventInjectionValidationError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       ErrCodeEventInjectionPlanInvalid,
				Message:    fmt.Sprintf("引用的事件记录 event_record_id=%d 不存在或已过期清理", *out[i].EventRecordID),
			}
		}
		out[i].PayloadSnapshot = append([]byte(nil), rec.PayloadBytes...)
		if strings.TrimSpace(out[i].Topic) == "" {
			out[i].Topic = rec.Topic
		}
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
	for recID, rules := range scopedMocks {
		for _, rule := range rules {
			parsedReq, err := crosrpc.ParsePacket(rule.ReqPacket)
			if err != nil || parsedReq == nil || parsedReq.Req == nil {
				continue
			}
			if !strings.Contains(parsedReq.Req.Operation, "SCQueueAction") {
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
				var doc map[string]any
				if json.Unmarshal(res.JSONBytes, &doc) != nil {
					continue
				}
				for k, v := range doc {
					lk := strings.ToLower(strings.TrimSpace(k))
					if lk == "actionids" || lk == "action_ids" {
						if arr, ok := v.([]any); ok {
							for _, elem := range arr {
								switch n := elem.(type) {
								case float64:
									out[recID] = append(out[recID], int32(n))
								case string:
									if id, pErr := strconv.ParseInt(strings.TrimSpace(n), 10, 32); pErr == nil {
										out[recID] = append(out[recID], int32(id))
									}
								}
							}
						}
					}
				}
			}
		}
	}
	return out
}

func recordEventInjectionAudit(taskID uint64, actorID uint, authCredential string, plans []agentproto.EventInjectionPlan, traces []agentproto.EventTraceEntry) {
	if len(plans) == 0 && len(traces) == 0 {
		return
	}
	traceByRec := make(map[uint64]agentproto.EventTraceEntry)
	for _, tr := range traces {
		traceByRec[tr.RecordID] = tr
	}
	for _, p := range plans {
		sum := sha256.Sum256(p.PayloadSnapshot)
		shaHex := hex.EncodeToString(sum[:])
		outcome := "DISPATCHED"
		var targetUID uint32
		if tr, ok := traceByRec[p.TargetRecordID]; ok {
			outcome = tr.Status
			targetUID = tr.TargetUID
		}
		commonAudit.Push(&models.SysAuditLog{
			CreatedAt:  time.Now(),
			Service:    config.ServiceName,
			Module:     config.ModuleKey,
			Action:     "event_channel_inject",
			Level:      "P2",
			Summary:    fmt.Sprintf("契约事件注入: task=%d, topic=%s, sha256=%s, uid=%d, auth=%s, result=%s", taskID, p.Topic, shaHex[:12], targetUID, authCredential, outcome),
			TargetType: "replay_task",
			TargetID:   fmt.Sprintf("%d", taskID),
			UserID:     actorID,
			Username:   fmt.Sprintf("user_%d", actorID),
			StatusCode: 200,
		})
	}
}
