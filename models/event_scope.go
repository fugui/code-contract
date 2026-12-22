package models

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"
)

const maxSingleEntryOpLen = 128

// ParseEntryOperations 按逗号拆分入口操作列表，trim、忽略空项并保序去重。
func ParseEntryOperations(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		op := strings.TrimSpace(part)
		if op == "" || seen[op] {
			continue
		}
		seen[op] = true
		out = append(out, op)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// NormalizeEntryOperations 校验并规范化逗号分隔的入口操作列表（仅支持逗号分隔、大小写精确匹配）。
func NormalizeEntryOperations(raw string) (string, []string, error) {
	if strings.ContainsAny(raw, "\x00\r\n") {
		return "", nil, fmt.Errorf("入口方法不能包含控制字符")
	}
	parts := strings.Split(raw, ",")
	ops := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		op := strings.TrimSpace(part)
		if op == "" {
			continue
		}
		if strings.ContainsAny(op, " \t") || strings.ContainsAny(op, "|/") {
			return "", nil, fmt.Errorf("入口方法 %q 格式无效，多个方法请使用英文逗号分隔且勿包含空白或 | /", op)
		}
		if len(op) > maxSingleEntryOpLen {
			return "", nil, fmt.Errorf("单个入口方法 %q 长度超过 %d 字节", op, maxSingleEntryOpLen)
		}
		if seen[op] {
			continue
		}
		seen[op] = true
		ops = append(ops, op)
	}
	normalized := strings.Join(ops, ",")
	if len(normalized) > MaxEntryOperationLen {
		return "", nil, fmt.Errorf("入口方法列表总长度超过 %d 字节", MaxEntryOperationLen)
	}
	if len(ops) == 0 {
		return "", nil, nil
	}
	return normalized, ops, nil
}

// EntryOperations 返回绑定配置的入口操作切片。
func (b ContractEventBinding) EntryOperations() []string {
	return ParseEntryOperations(b.EntryOperation)
}

// MatchesOperation 判断目标方法名是否精确命中绑定的任一入口操作。
func (b ContractEventBinding) MatchesOperation(op string) bool {
	op = strings.TrimSpace(op)
	if op == "" {
		return false
	}
	return slices.Contains(b.EntryOperations(), op)
}

type bindingScopeKey struct {
	topic, service        string
	publisher, subscriber uint64
}

type bindingOpKey struct {
	scope bindingScopeKey
	op    string
}

func (b ContractEventBinding) scopeKey() bindingScopeKey {
	k := bindingScopeKey{topic: b.Topic, service: b.EntryServiceName}
	if b.PublisherProcessID != nil {
		k.publisher = *b.PublisherProcessID
	}
	if b.SubscriberProcessID != nil {
		k.subscriber = *b.SubscriberProcessID
	}
	return k
}

// EffectiveEventBindings 精确版本按单个入口操作维度先占位，显式禁用也必须遮蔽同范围全局同名入口；
// 未审核草稿态 (DRAFT) 严禁参与计算且不得遮蔽全局有效项 (ADR-46 D7.1)。
func EffectiveEventBindings(db *gorm.DB, productID, versionID uint) ([]ContractEventBinding, error) {
	if db == nil {
		return nil, fmt.Errorf("事件绑定存储未就绪")
	}
	var rows []ContractEventBinding
	err := db.Where("product_id = ? AND version_id IN ? AND status <> ?", productID, []uint{versionID, 0}, EventBindingStatusDraft).Order("version_id DESC, id ASC").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("查询事件绑定失败: %w", err)
	}
	seenOp := map[bindingOpKey]bool{}
	out := make([]ContractEventBinding, 0, len(rows))
	for _, b := range rows {
		if b.IsDraft() {
			continue
		}
		effectiveEnabled := b.IsEffectiveEnabled()
		scope := b.scopeKey()
		ops := b.EntryOperations()
		if len(ops) == 0 {
			k := bindingOpKey{scope: scope, op: ""}
			if seenOp[k] {
				continue
			}
			seenOp[k] = true
			if effectiveEnabled {
				out = append(out, b)
			}
			continue
		}
		kept := make([]string, 0, len(ops))
		for _, op := range ops {
			k := bindingOpKey{scope: scope, op: op}
			if seenOp[k] {
				continue
			}
			seenOp[k] = true
			kept = append(kept, op)
		}
		if effectiveEnabled && len(kept) > 0 {
			b.EntryOperation = strings.Join(kept, ",")
			out = append(out, b)
		}
	}
	return out, resolveEventEntries(db, productID, versionID, out)
}

func (b ContractEventBinding) MatchesEntry(r RpcRecord, archID uint64) bool {
	return b.IsEffectiveEnabled() && b.MatchesOperation(r.Operation) &&
		(b.EntryServiceName == "" || b.EntryServiceName == r.ServiceName || slices.Contains(b.entryInstances, r.ServiceName)) &&
		(b.SubscriberProcessID == nil || *b.SubscriberProcessID == archID)
}

func (s RecordingSession) EventScope(db *gorm.DB, r RpcRecord) (uint, uint64, error) {
	snap, err := s.AgentContract(r.AgentID)
	if err != nil {
		return 0, 0, err
	}
	var rows []ProcessSnapshotItem
	if len(s.ProcessSnapshots) > 0 {
		if err := json.Unmarshal(s.ProcessSnapshots, &rows); err != nil {
			return 0, 0, err
		}
		for _, p := range rows {
			if p.ProcessID == r.ProcessID {
				return snap.VersionID, p.ArchProcessID, nil
			}
		}
	}
	var archID uint64
	if r.ProcessID != 0 {
		if err := db.Model(&Process{}).Where("id=?", r.ProcessID).Pluck("arch_process_id", &archID).Error; err != nil {
			return 0, 0, err
		}
	}
	return snap.VersionID, archID, nil
}

func (b ContractEventBinding) EntryConflict() bool { return b.scopeConflict }

// 从已认领的服务正向展开运行实例。操作仅用于查找唯一候选，无法确认时不扩大自动补挂范围。
func resolveEventEntries(db *gorm.DB, product, version uint, bindings []ContractEventBinding) error {
	if len(bindings) == 0 {
		return nil
	}
	owners, err := eventServiceOwners(db, product)
	if err != nil {
		return err
	}
	var missing []string
	seenMissing := map[string]bool{}
	for _, b := range bindings {
		if b.EntryServiceName == "" && b.SubscriberProcessID == nil {
			for _, op := range b.EntryOperations() {
				if !seenMissing[op] {
					seenMissing[op] = true
					missing = append(missing, op)
				}
			}
		}
	}
	var ops []ProtoOperation
	if len(missing) > 0 && version != 0 {
		if err := db.Select("service_name,operation").Where("product_id=? AND version_id=? AND is_active AND operation IN ?", product, version, missing).Find(&ops).Error; err != nil {
			return err
		}
	}
	for i := range bindings {
		b := &bindings[i]
		svc := b.EntryServiceName
		if svc == "" {
			if b.SubscriberProcessID != nil {
				continue
			}
			for _, op := range ops {
				if !b.MatchesOperation(op.Operation) {
					continue
				}
				if svc != "" && svc != op.ServiceName {
					svc = ""
					break
				}
				svc = op.ServiceName
			}
			if svc == "" {
				continue
			}
		}
		seen := map[uint64]bool{}
		multi := false
		for _, o := range owners {
			if !o.matches(svc) {
				continue
			}
			seen[o.ArchProcessID] = true
			multi = multi || o.ProvideMode == "MULTI_IMPL"
			if b.SubscriberProcessID == nil || o.ArchProcessID == *b.SubscriberProcessID {
				b.entryInstances = append(b.entryInstances, o.ServiceName)
			}
		}
		if b.SubscriberProcessID != nil {
			b.scopeConflict = len(seen) > 0 && !seen[*b.SubscriberProcessID]
			continue
		}
		if len(seen) == 1 && !multi {
			for id := range seen {
				b.SubscriberProcessID = Uint64Ptr(id)
			}
			b.EntryServiceName = svc
		}
	}
	return nil
}

// StatefulDependencyGroups 只对同一入口已命中的规则分组。未建组的绑定各自独立。
func StatefulDependencyGroups(matches []ContractEventBinding) ([][]ContractEventBinding, error) {
	var groups [][]ContractEventBinding
	named := map[string]int{}
	services := map[string]bool{}
	for _, b := range matches {
		if !b.Stateful {
			continue
		}
		if b.DependencyGroup != "" {
			if b.ControllerRole == "" || b.ControllerServiceName == "" || b.PublisherProcessID == nil || *b.PublisherProcessID == 0 {
				return nil, fmt.Errorf("依赖组 %s 缺少控制器或发布进程", b.DependencyGroup)
			}
			if i, ok := named[b.DependencyGroup]; ok {
				a := groups[i][0]
				if a.ControllerRole != b.ControllerRole || a.ControllerServiceName != b.ControllerServiceName || *a.PublisherProcessID != *b.PublisherProcessID || a.PublisherArg != b.PublisherArg || a.PayloadSchema != b.PayloadSchema || a.CorrelationField != b.CorrelationField || !a.SameCorrelationOffset(b) {
					return nil, fmt.Errorf("依赖组 %s 控制器或载荷布局不一致", b.DependencyGroup)
				}
				groups[i] = append(groups[i], b)
				continue
			}
			named[b.DependencyGroup] = len(groups)
		}
		if services[b.ControllerServiceName] {
			return nil, fmt.Errorf("独立依赖须配置可区分的结果服务名")
		}
		services[b.ControllerServiceName] = true
		groups = append(groups, []ContractEventBinding{b})
	}
	if len(groups) > 1 {
		for _, g := range groups {
			if g[0].ControllerServiceName == "" || g[0].ControllerRole == "" {
				return nil, fmt.Errorf("独立依赖须配置控制器角色和结果服务名")
			}
		}
	}
	return groups, nil
}

// EventServiceOwner 供建档与运行期共享。只按已认领服务正向关联，不拆分实例名。
type EventServiceOwner struct {
	ModuleServiceID  uint64 `json:"module_service_id"`
	ServiceName      string `json:"service_name"`
	ProtoServiceName string `json:"proto_service_name"`
	ContractName     string `json:"contract_name"`
	ArchProcessID    uint64 `json:"arch_process_id"`
	ProvideMode      string `json:"provide_mode"`
}

func (o EventServiceOwner) matches(svc string) bool {
	return svc != "" && (o.ServiceName == svc || o.ProtoServiceName == svc || o.ContractName == svc)
}

func eventServiceOwners(db *gorm.DB, product uint) ([]EventServiceOwner, error) {
	var owners []EventServiceOwner
	if err := db.Table((ModuleService{}).TableName()+" AS ms").
		Select("ms.id as module_service_id,ms.service_name, ms.proto_service_name, c.service_name AS contract_name, c.provide_mode, mp.arch_process_id").
		Joins("LEFT JOIN "+(ServiceContract{}).TableName()+" c ON c.id=ms.contract_id AND c.product_id=ms.product_id").
		Joins("JOIN "+(ModuleProcessBinding{}).TableName()+" mp ON mp.module_element_id=ms.module_element_id AND mp.product_id=ms.product_id").
		Joins("JOIN "+(ArchProcess{}).TableName()+" ap ON ap.id=mp.arch_process_id AND ap.product_id=mp.product_id").
		Where("ms.product_id=?", product).Order("ms.id,mp.id").Scan(&owners).Error; err != nil {
		return nil, err
	}

	return owners, nil
}

func EventBindingCandidates(db *gorm.DB, product, version uint, operation string) ([]EventServiceOwner, error) {
	ops := ParseEntryOperations(operation)
	if len(ops) == 0 {
		return []EventServiceOwner{}, nil
	}
	var services []string
	if err := db.Model(&ProtoOperation{}).Where("product_id=? AND version_id=? AND is_active AND operation IN ?", product, version, ops).Distinct().Pluck("service_name", &services).Error; err != nil {
		return nil, err
	}
	owners, err := eventServiceOwners(db, product)
	if err != nil {
		return nil, err
	}
	result := []EventServiceOwner{}
	for _, o := range owners {
		if slices.ContainsFunc(services, o.matches) {
			result = append(result, o)
		}
	}
	return result, nil
}
