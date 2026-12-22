package diff

import (
	"code-contract/internal/server/decoder"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"encoding/json"
	"fmt"
	"google.golang.org/protobuf/encoding/protowire"
	"slices"
	"strings"
)

type StatefulException struct {
	ItemIDs []uint64 `json:"stateful_blind_item_ids,omitempty"`
	Allow   bool     `json:"allow_stateful_blind,omitempty"`
	Reason  string   `json:"stateful_blind_reason,omitempty"`
}

func (e StatefulException) Validate(permitted, ci bool) error {
	if !e.Allow && len(e.ItemIDs) == 0 {
		return nil
	}
	if ci || !permitted {
		return &EventInjectionValidationError{HTTPStatus: 403, Code: "STATEFUL_BLIND_FORBIDDEN", Message: "CI 或未授权操作者不得跳过有状态入口检查"}
	}
	if !e.Allow || len(e.ItemIDs) == 0 {
		return invalidChain("请明确勾选本次允许缺计划的条目")
	}
	seen := map[uint64]bool{}
	for _, id := range e.ItemIDs {
		if id == 0 || seen[id] {
			return invalidChain("例外条目 ID 必须为正数且不可重复")
		}
		seen[id] = true
	}
	if strings.TrimSpace(e.Reason) == "" || len(e.Reason) > 512 {
		return invalidChain("请填写本次跳过原因（不超过 512 字节）")
	}
	return nil
}

func invalidChain(msg string, args ...any) error {
	return &EventInjectionValidationError{HTTPStatus: 422, Code: ErrCodeEventInjectionPlanInvalid, Message: fmt.Sprintf(msg, args...)}
}

type MissingDependency struct {
	QueryRecordID   uint64 `json:"query_record_id,omitempty"`
	ItemID          uint64 `json:"item_id"`
	Reason          string `json:"reason"`
	Topic           string `json:"topic,omitempty"`
	DependencyGroup string `json:"dependency_group,omitempty"`
	ActionID        *int32 `json:"action_id,omitempty"`
}

func formatCoverageRecordRef(r models.RpcRecord) string {
	if r.SeqNo > 0 {
		return fmt.Sprintf("#%d (ID:%d)", r.SeqNo, r.ID)
	}
	return fmt.Sprintf("ID:%d", r.ID)
}

func missingChain(r models.RpcRecord, reason string) *EventInjectionValidationError {
	return &EventInjectionValidationError{HTTPStatus: 422, Code: ErrCodeStatefulOpRequiresEventChain,
		Message:       fmt.Sprintf("入口 %s %s，请核实绑定、前置和通知后重新录制或选择完整调用链", formatCoverageRecordRef(r), reason),
		AffectedItems: []uint64{r.ID}, MissingDependencies: []MissingDependency{{ItemID: r.ID, Reason: reason}}}
}

// 从目标条目的结果查询 Mock 读 ID。字段号由该版本的契约确定，不能猜测第一个 varint。
func requiredActionIDs(dec *decoder.Registry, productID uint, mocks []agentproto.MockRuleDownstream) ([]int32, uint32, error) {
	var ids []int32
	var field uint32
	for _, m := range mocks {
		req, err := crosrpc.ParsePacket(m.ReqPacket)
		if err != nil || req == nil || req.Req == nil || req.Req.Operation != "SCGetActionResultA" {
			continue
		}
		if dec == nil || req.IsTruncated || len(m.RspPackets) == 0 || req.PayloadOffset >= len(m.ReqPacket) {
			return nil, 0, invalidChain("结果查询缺契约或完整 Mock")
		}
		for _, raw := range m.RspPackets {
			rsp, err := crosrpc.ParsePacket(raw)
			if err != nil || rsp == nil || rsp.Rsp == nil || rsp.IsTruncated || (rsp.Rsp.Operation != "" && rsp.Rsp.Operation != req.Req.Operation) || (rsp.Rsp.ServiceName != "" && rsp.Rsp.ServiceName != req.Req.ServiceName) {
				return nil, 0, invalidChain("结果查询应答帧损坏、截断或与请求不匹配")
			}
		}
		op := dec.LookupOperationForProduct(productID, req.Req.ServiceName, req.Req.Operation)
		if op == nil || op.ReqDesc == nil {
			return nil, 0, invalidChain("结果查询请求契约未知")
		}
		var n uint32
		fields := op.ReqDesc.Fields()
		for i := 0; i < fields.Len(); i++ {
			f := fields.Get(i)
			if strings.EqualFold(strings.ReplaceAll(string(f.Name()), "_", ""), "actionId") {
				n = uint32(f.Number())
				break
			}
		}
		if n == 0 || field != 0 && n != field {
			return nil, 0, invalidChain("无法确认结果查询 actionId 字段号")
		}
		field = n
		wire := m.ReqPacket[req.PayloadOffset:]
		found := false
		for len(wire) > 0 {
			num, kind, l := protowire.ConsumeTag(wire)
			if l < 0 {
				return nil, 0, invalidChain("结果查询载荷无效")
			}
			wire = wire[l:]
			size := protowire.ConsumeFieldValue(num, kind, wire)
			if size < 0 {
				return nil, 0, invalidChain("结果查询载荷不完整")
			}
			if uint32(num) == field {
				if found || kind != protowire.VarintType {
					return nil, 0, invalidChain("结果查询 actionId 不唯一或类型不支持")
				}
				v, _ := protowire.ConsumeVarint(wire)
				ids = append(ids, int32(v))
				found = true
			}
			wire = wire[size:]
		}
		if !found {
			return nil, 0, invalidChain("结果查询缺 actionId")
		}
	}
	return ids, field, nil
}

// 每次只核验一组，组内任一已核实来源均可满足一个 ID。
func checkEventCoverage(r models.RpcRecord, group []models.ContractEventBinding, plans []agentproto.EventInjectionPlan, ids []int32) error {
	b := group[0]
	if b.PayloadSchema != models.DefaultActionResultSchema {
		return invalidChain("入口 %s 未支持的有状态载荷 %s", formatCoverageRecordRef(r), b.PayloadSchema)
	}
	missing := func(id *int32, reason string) error {
		e := missingChain(r, reason)
		d := &e.MissingDependencies[0]
		d.Topic, d.DependencyGroup, d.ActionID = b.Topic, b.DependencyGroup, id
		return e
	}
	if len(ids) == 0 {
		return missing(nil, "缺少 "+b.Topic+" 对应的结果查询 Mock")
	}
	covered := map[int32]bool{}
	for _, p := range plans {
		if p.TargetRecordID != r.ID || !slices.ContainsFunc(group, func(x models.ContractEventBinding) bool { return p.Topic == x.Topic }) {
			continue
		}
		_, id, _, err := models.ParseSCActionResultAvailableMsg(p.PayloadSnapshot)
		if err != nil || covered[id] {
			return invalidChain("入口 %s 的通知损坏或重复", formatCoverageRecordRef(r))
		}
		if !slices.Contains(ids, id) {
			return missing(&id, fmt.Sprintf("缺少 %s actionId=%d 的目标结果查询 Mock", p.Topic, id))
		}
		covered[id] = true
	}
	for _, id := range ids {
		if !covered[id] {
			return missing(&id, fmt.Sprintf("缺少 %s actionId=%d 的通知", b.Topic, id))
		}
	}
	return nil
}

// 按实际请求帧中的完整服务名拆分排队和查询，避免跨控制器借用证据。
func mocksByService(rules []agentproto.MockRuleDownstream, op string) map[string][]agentproto.MockRuleDownstream {
	out := map[string][]agentproto.MockRuleDownstream{}
	for _, m := range rules {
		pkt, err := crosrpc.ParsePacket(m.ReqPacket)
		if err == nil && pkt != nil && pkt.Req != nil && pkt.Req.Operation == op {
			svc := pkt.Req.ServiceName
			out[svc] = append(out[svc], m)
		}
	}
	return out
}

func checkControllerCoverage(dec *decoder.Registry, pid uint, r models.RpcRecord, matches []models.ContractEventBinding, plans []agentproto.EventInjectionPlan, mocks map[uint64][]agentproto.MockRuleDownstream) error {
	groups, err := models.StatefulDependencyGroups(matches)
	if err != nil {
		return invalidChain("入口 %s %v", formatCoverageRecordRef(r), err)
	}
	queries := mocksByService(mocks[r.ID], "SCGetActionResultA")
	queues := map[uint64]map[string][]agentproto.MockRuleDownstream{}
	for _, g := range groups {
		svc := g[0].ControllerServiceName
		if svc == "" && len(queries) == 1 {
			for name := range queries {
				svc = name
			}
		}
		if svc == "" && len(queries) > 1 {
			return invalidChain("入口 %s 请按控制器指定结果服务名", formatCoverageRecordRef(r))
		}
		ids, field, err := requiredActionIDs(dec, pid, queries[svc])
		if err != nil {
			return err
		}
		if err := checkEventCoverage(r, g, plans, ids); err != nil {
			return err
		}
		delete(queries, svc)
		queueIDs := map[uint64][]int32{}
		for i := range plans {
			p := &plans[i]
			if p.TargetRecordID != r.ID || !slices.ContainsFunc(g, func(b models.ContractEventBinding) bool { return b.Topic == p.Topic }) {
				continue
			}
			pre := p.PreconditionItemID
			if queues[pre] == nil {
				queues[pre] = mocksByService(mocks[pre], "SCQueueActionA")
			}
			if _, ok := queueIDs[pre]; !ok {
				queueIDs[pre] = ExtractMockActionIDsByPrecondition(dec, pid, map[uint64][]agentproto.MockRuleDownstream{pre: queues[pre][svc]})[pre]
			}
			_, id, _, err := models.ParseSCActionResultAvailableMsg(p.PayloadSnapshot)
			if err != nil || !slices.Contains(queueIDs[pre], id) {
				return missingChain(r, fmt.Sprintf("缺少 %s 排队应答中的 actionId=%d", svc, id))
			}
			p.ConsumerServiceName, p.ConsumerOperation, p.ConsumerFieldNum = svc, "SCGetActionResultA", field
		}
	}
	if len(queries) > 0 {
		return invalidChain("入口 %s 存在未归属控制器的结果查询", formatCoverageRecordRef(r))
	}
	return nil
}

func hasApplicableActionResultBinding(bindings []models.ContractEventBinding, arch uint64) bool {
	for _, b := range bindings {
		if b.Enabled && b.Stateful &&
			strings.EqualFold(strings.TrimSpace(b.PayloadSchema), models.DefaultActionResultSchema) &&
			(b.SubscriberProcessID == nil || arch == 0 || *b.SubscriberProcessID == arch) {
			return true
		}
	}
	return false
}

// CheckReplayCoverage 在已核实来源、顺序和前置 ID 的计划上，逐个目标审查覆盖。
func CheckReplayCoverage(dec *decoder.Registry, pid uint, arch uint64, records []models.RpcRecord, bindings []models.ContractEventBinding, plans []agentproto.EventInjectionPlan, mocks map[uint64][]agentproto.MockRuleDownstream, blindIDs []uint64) (map[uint64]bool, error) {
	skipped := map[uint64]bool{}
	for _, r := range records {
		var matches []models.ContractEventBinding
		byTopic := map[string]models.ContractEventBinding{}
		required := false
		for _, b := range bindings {
			if !b.MatchesEntry(r, arch) {
				continue
			}
			if b.EntryConflict() {
				return nil, invalidChain("入口 %s 服务与订阅者声明矛盾", formatCoverageRecordRef(r))
			}
			if _, dup := byTopic[b.Topic]; dup {
				return nil, invalidChain("入口 %s 的 %s 发布者存在歧义", formatCoverageRecordRef(r), b.Topic)
			}
			matches = append(matches, b)
			byTopic[b.Topic] = b
			required = required || b.Stateful
		}
		hasPlan := false
		usedIDs := map[int32]bool{}
		for _, p := range plans {
			if p.TargetRecordID != r.ID {
				continue
			}
			b, ok := byTopic[p.Topic]
			bOff, hasBOff := b.CorrelationOffsetValue()
			if !ok || b.ID != 0 && !slices.Contains(p.SourceBindingIDs, b.ID) || (hasBOff && p.CorrelationOffset != bOff) || p.CorrelationField != b.CorrelationField {
				return nil, invalidChain("入口 %s 的 topic 或关联字段与有效绑定不符", formatCoverageRecordRef(r))
			}
			if b.PayloadSchema == models.DefaultActionResultSchema && ((!hasBOff || bOff != models.DefaultActionResultCorrelationOffset) || len(p.PayloadSnapshot) != models.DefaultActionResultPayloadLen) {
				return nil, invalidChain("入口 %s 的通知布局不符合契约", formatCoverageRecordRef(r))
			}
			if b.Stateful && b.PayloadSchema == models.DefaultActionResultSchema {
				_, id, _, parseErr := models.ParseSCActionResultAvailableMsg(p.PayloadSnapshot)
				if parseErr != nil || usedIDs[id] {
					return nil, invalidChain("入口 %s 的 actionId 损坏或重复，无法独立确认消费", formatCoverageRecordRef(r))
				}
				usedIDs[id] = true
			}
			hasPlan = true
		}
		if !required {
			if len(mocksByService(mocks[r.ID], "SCGetActionResultA")) > 0 && hasApplicableActionResultBinding(bindings, arch) {
				if slices.Contains(blindIDs, r.ID) {
					skipped[r.ID] = true
					continue
				}
				return nil, missingChain(r, fmt.Sprintf("方法 %s 存在 SCGetActionResultA 结果查询但未匹配任何启用的事件绑定，请将该入口方法加入事件绑定的 entry_operation", r.Operation))
			}
			continue
		}
		if !hasPlan {
			if slices.Contains(blindIDs, r.ID) {
				skipped[r.ID] = true
				continue
			}
			return nil, missingChain(r, "缺少有状态事件计划")
		}
		if err := checkControllerCoverage(dec, pid, r, matches, plans, mocks); err != nil {
			return nil, err
		}
	}
	for _, id := range blindIDs {
		if !skipped[id] {
			return nil, invalidChain("例外条目 ID:%d 不在本次缺计划的有状态入口中", id)
		}
	}
	return skipped, nil
}

// 快照解析错误必须显式报告，禁止按零计划降级。
func GoldenMocks(items []models.GoldenSuiteItem) (map[uint64][]agentproto.MockRuleDownstream, error) {
	mocks := map[uint64][]agentproto.MockRuleDownstream{}
	for _, it := range items {
		var rules []agentproto.MockRuleDownstream
		if len(it.ScopedMocks) > 0 && json.Unmarshal(it.ScopedMocks, &rules) != nil {
			return nil, invalidChain("条目 ID:%d 的 Mock 损坏", it.ID)
		}
		var snaps []agentproto.EventInjectionPlan
		if len(it.EventInjectionSnapshots) > 0 && json.Unmarshal(it.EventInjectionSnapshots, &snaps) != nil {
			return nil, invalidChain("条目 ID:%d 的事件快照损坏", it.ID)
		}
		for _, p := range snaps {
			if p.ReferenceType != "SUITE_ITEM" || p.PreconditionItemID == 0 {
				return nil, invalidChain("条目 ID:%d 缺少套件前置引用", it.ID)
			}
		}
		mocks[it.ID] = rules
	}
	return mocks, nil
}
