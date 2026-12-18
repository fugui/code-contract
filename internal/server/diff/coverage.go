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
	Allow  bool   `json:"allow_stateful_blind,omitempty"`
	Reason string `json:"stateful_blind_reason,omitempty"`
}

func (e StatefulException) Validate(permitted, ci bool) error {
	if !e.Allow {
		return nil
	}
	if ci || !permitted {
		return &EventInjectionValidationError{403, "STATEFUL_BLIND_FORBIDDEN", "CI 或未授权操作者不得跳过有状态入口检查"}
	}
	if strings.TrimSpace(e.Reason) == "" || len(e.Reason) > 512 {
		return invalidChain("请填写本次跳过原因（不超过 512 字节）")
	}
	return nil
}

func invalidChain(msg string, args ...any) error {
	return &EventInjectionValidationError{422, ErrCodeEventInjectionPlanInvalid, fmt.Sprintf(msg, args...)}
}
func missingChain(id uint64, reason string) error {
	return &EventInjectionValidationError{422, ErrCodeStatefulOpRequiresEventChain, fmt.Sprintf("入口 #%d %s，请核实绑定、前置和通知后重新录制或选择完整调用链", id, reason)}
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
		if dec == nil || len(m.RspPackets) == 0 || len(m.RspPackets[0]) == 0 || req.PayloadOffset >= len(m.ReqPacket) {
			return nil, 0, invalidChain("结果查询缺契约或完整 Mock")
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

// 未声明互替关系的绑定独立检查。WAL 的每个必需 ID 只允许一份通知。
func checkEventCoverage(r models.RpcRecord, bindings []models.ContractEventBinding, plans []agentproto.EventInjectionPlan, ids []int32) error {
	need := map[int32]bool{}
	for _, id := range ids {
		need[id] = true
	}
	for _, b := range bindings {
		if !b.Stateful {
			continue
		}
		covered := map[int32]bool{}
		for _, p := range plans {
			if p.TargetRecordID != r.ID || b.Topic != p.Topic {
				continue
			}
			if b.PayloadSchema != models.DefaultActionResultSchema {
				return invalidChain("入口 #%d 未支持的有状态载荷 %s", r.ID, b.PayloadSchema)
			}
			_, id, _, err := models.ParseSCActionResultAvailableMsg(p.PayloadSnapshot)
			if err != nil || covered[id] {
				return invalidChain("入口 #%d 的通知损坏或重复", r.ID)
			}
			if !need[id] {
				return missingChain(r.ID, fmt.Sprintf("缺少 actionId=%d 的目标结果查询 Mock", id))
			}
			covered[id] = true
		}
		if len(covered) == 0 {
			return missingChain(r.ID, "缺少 "+b.Topic+" 注入计划")
		}
		for _, id := range ids {
			if !covered[id] {
				return missingChain(r.ID, fmt.Sprintf("缺少 %s actionId=%d", b.Topic, id))
			}
		}
	}
	return nil
}

// CheckReplayCoverage 在已核实来源、顺序和前置 ID 的计划上，逐个目标审查覆盖。
func CheckReplayCoverage(dec *decoder.Registry, pid uint, arch uint64, records []models.RpcRecord, bindings []models.ContractEventBinding, plans []agentproto.EventInjectionPlan, mocks map[uint64][]agentproto.MockRuleDownstream, blind bool) (map[uint64]bool, error) {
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
				return nil, invalidChain("入口 #%d 服务与订阅者声明矛盾", r.ID)
			}
			if _, dup := byTopic[b.Topic]; dup {
				return nil, invalidChain("入口 #%d 的 %s 发布者存在歧义", r.ID, b.Topic)
			}
			matches = append(matches, b)
			byTopic[b.Topic] = b
			required = required || b.Stateful
		}
		var idx []int
		usedIDs := map[int32]bool{}
		for i, p := range plans {
			if p.TargetRecordID != r.ID {
				continue
			}
			b, ok := byTopic[p.Topic]
			if !ok || b.ID != 0 && !slices.Contains(p.SourceBindingIDs, b.ID) || p.CorrelationOffset != b.CorrelationOffset || p.CorrelationField != b.CorrelationField {
				return nil, invalidChain("入口 #%d 的 topic 或关联字段与有效绑定不符", r.ID)
			}
			if b.PayloadSchema == models.DefaultActionResultSchema && (b.CorrelationOffset != models.DefaultActionResultCorrelationOffset || len(p.PayloadSnapshot) != models.DefaultActionResultPayloadLen) {
				return nil, invalidChain("入口 #%d 的通知布局不符合契约", r.ID)
			}
			if b.Stateful && b.PayloadSchema == models.DefaultActionResultSchema {
				_, id, _, parseErr := models.ParseSCActionResultAvailableMsg(p.PayloadSnapshot)
				if parseErr != nil || usedIDs[id] {
					return nil, invalidChain("入口 #%d 的 actionId 损坏或重复，无法独立确认消费", r.ID)
				}
				usedIDs[id] = true
			}
			idx = append(idx, i)
		}
		if !required {
			continue
		}
		if len(idx) == 0 {
			if blind {
				skipped[r.ID] = true
				continue
			}
			return nil, missingChain(r.ID, "缺少有状态事件计划")
		}
		ids, field, err := requiredActionIDs(dec, pid, mocks[r.ID])
		if err != nil {
			return nil, err
		}
		if err := checkEventCoverage(r, matches, plans, ids); err != nil {
			return nil, err
		}
		for _, i := range idx {
			plans[i].ConsumerOperation = "SCGetActionResultA"
			plans[i].ConsumerFieldNum = field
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
			return nil, invalidChain("条目 #%d 的 Mock 损坏", it.ID)
		}
		var snaps []agentproto.EventInjectionPlan
		if len(it.EventInjectionSnapshots) > 0 && json.Unmarshal(it.EventInjectionSnapshots, &snaps) != nil {
			return nil, invalidChain("条目 #%d 的事件快照损坏", it.ID)
		}
		for _, p := range snaps {
			if p.ReferenceType != "SUITE_ITEM" || p.PreconditionItemID == 0 {
				return nil, invalidChain("条目 #%d 缺少套件前置引用", it.ID)
			}
		}
		mocks[it.ID] = rules
	}
	return mocks, nil
}
