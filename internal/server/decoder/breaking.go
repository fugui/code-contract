package decoder

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"code-contract/models"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/gorm"
)

// 6 类 FATAL 级破坏性规则常量 (M16 / ADR-14)
const (
	RuleServiceOrMethodRemoved = "SERVICE_OR_METHOD_REMOVED"
	RuleMethodSignatureChanged = "METHOD_SIGNATURE_CHANGED"
	RuleTagMutation            = "TAG_MUTATION"
	RuleTypeIncompatible       = "TYPE_INCOMPATIBLE"
	RuleRemovedWithoutReserve  = "REMOVED_WITHOUT_RESERVE"
	RuleEnumBreakingChange     = "ENUM_BREAKING_CHANGE"
)

// BreakingRuleViolation 单项 AST 破坏性违规项
type BreakingRuleViolation struct {
	Rule        string `json:"rule"`
	ProtoFile   string `json:"proto_file"`
	Symbol      string `json:"symbol"`
	Message     string `json:"message"`
	ServiceName string `json:"service_name,omitempty"`
}

// AffectedDependent 关联下游依赖模块 DTO
type AffectedDependent struct {
	ModuleID        uint64 `json:"module_id"`
	ModuleCode      string `json:"module_code"`
	ModuleName      string `json:"module_name"`
	ArchProcessCode string `json:"arch_process_code"`
	OwnerName       string `json:"owner_name"`
}

// SchemaBreakingError 激活门禁检出破坏性变更阻断错误
type SchemaBreakingError struct {
	BreakingRules      []BreakingRuleViolation `json:"breaking_rules"`
	AffectedDependents []AffectedDependent     `json:"affected_dependents"`
}

func (e *SchemaBreakingError) Error() string {
	return fmt.Sprintf("检测到 %d 项破坏性 Protobuf 契约变更，已阻断激活", len(e.BreakingRules))
}

type serviceEntry struct {
	FullName   string
	ProtoFile  string
	Descriptor *descriptorpb.ServiceDescriptorProto
}

type messageEntry struct {
	FullName   string
	ProtoFile  string
	Descriptor *descriptorpb.DescriptorProto
}

type enumEntry struct {
	FullName   string
	ProtoFile  string
	Descriptor *descriptorpb.EnumDescriptorProto
}

func normalizeTypeName(s string) string {
	return strings.TrimPrefix(strings.TrimSpace(s), ".")
}

// DetectBreakingChanges 对比既有生效版本与候选版本的自有 .proto AST 结构，检出 6 类 FATAL 违规
func DetectBreakingChanges(oldFiles, newFiles []*descriptorpb.FileDescriptorProto) []BreakingRuleViolation {
	var violations []BreakingRuleViolation

	oldServices := make(map[string]*serviceEntry)
	oldMessages := make(map[string]*messageEntry)
	oldEnums := make(map[string]*enumEntry)

	newServices := make(map[string]*serviceEntry)
	newMessages := make(map[string]*messageEntry)
	newEnums := make(map[string]*enumEntry)

	// 1. 递归提取 Old AST 符号表
	for _, f := range oldFiles {
		collectSymbols(f, oldServices, oldMessages, oldEnums)
	}
	// 2. 递归提取 New AST 符号表
	for _, f := range newFiles {
		collectSymbols(f, newServices, newMessages, newEnums)
	}

	// 3. 构建血缘引用反向图，以便受损 Message/Enum 自动关联对应的 ServiceName
	serviceMapForSymbol := buildServiceMapForSymbols(oldFiles, oldServices, oldMessages, oldEnums)

	resolveService := func(symbol string) string {
		norm := normalizeTypeName(symbol)
		if svc, ok := serviceMapForSymbol[norm]; ok && svc != "" {
			return svc
		}
		// 尝试剥离最末字段名再匹配
		idx := strings.LastIndex(norm, ".")
		if idx > 0 {
			parent := norm[:idx]
			if svc, ok := serviceMapForSymbol[parent]; ok && svc != "" {
				return svc
			}
		}
		return ""
	}

	// 4. 规则 1 & 2: SERVICE_OR_METHOD_REMOVED 与 METHOD_SIGNATURE_CHANGED
	for oldSvcName, oldSvc := range oldServices {
		newSvc, exists := newServices[oldSvcName]
		if !exists {
			violations = append(violations, BreakingRuleViolation{
				Rule:        RuleServiceOrMethodRemoved,
				ProtoFile:   oldSvc.ProtoFile,
				Symbol:      oldSvc.FullName,
				Message:     fmt.Sprintf("服务 '%s' 已被删除", oldSvc.FullName),
				ServiceName: oldSvc.FullName,
			})
			continue
		}

		newMethods := make(map[string]*descriptorpb.MethodDescriptorProto)
		for _, m := range newSvc.Descriptor.Method {
			newMethods[m.GetName()] = m
		}

		for _, oldM := range oldSvc.Descriptor.Method {
			mName := oldM.GetName()
			newM, ok := newMethods[mName]
			if !ok {
				violations = append(violations, BreakingRuleViolation{
					Rule:        RuleServiceOrMethodRemoved,
					ProtoFile:   oldSvc.ProtoFile,
					Symbol:      fmt.Sprintf("%s.%s", oldSvc.FullName, mName),
					Message:     fmt.Sprintf("RPC 方法 '%s' 已在服务 '%s' 中被删除", mName, oldSvc.FullName),
					ServiceName: oldSvc.FullName,
				})
				continue
			}

			methodSymbol := fmt.Sprintf("%s.%s", oldSvc.FullName, mName)

			// 检查入参变异
			if normalizeTypeName(oldM.GetInputType()) != normalizeTypeName(newM.GetInputType()) {
				violations = append(violations, BreakingRuleViolation{
					Rule:        RuleMethodSignatureChanged,
					ProtoFile:   oldSvc.ProtoFile,
					Symbol:      methodSymbol,
					Message:     fmt.Sprintf("RPC 方法 '%s' 入参类型从 '%s' 变更为 '%s'", mName, normalizeTypeName(oldM.GetInputType()), normalizeTypeName(newM.GetInputType())),
					ServiceName: oldSvc.FullName,
				})
			}
			// 检查出参变异
			if normalizeTypeName(oldM.GetOutputType()) != normalizeTypeName(newM.GetOutputType()) {
				violations = append(violations, BreakingRuleViolation{
					Rule:        RuleMethodSignatureChanged,
					ProtoFile:   oldSvc.ProtoFile,
					Symbol:      methodSymbol,
					Message:     fmt.Sprintf("RPC 方法 '%s' 出参类型从 '%s' 变更为 '%s'", mName, normalizeTypeName(oldM.GetOutputType()), normalizeTypeName(newM.GetOutputType())),
					ServiceName: oldSvc.FullName,
				})
			}
			// 检查 client_streaming
			if oldM.GetClientStreaming() != newM.GetClientStreaming() {
				violations = append(violations, BreakingRuleViolation{
					Rule:        RuleMethodSignatureChanged,
					ProtoFile:   oldSvc.ProtoFile,
					Symbol:      methodSymbol,
					Message:     fmt.Sprintf("RPC 方法 '%s' client_streaming 模式从 %t 变更为 %t", mName, oldM.GetClientStreaming(), newM.GetClientStreaming()),
					ServiceName: oldSvc.FullName,
				})
			}
			// 检查 server_streaming
			if oldM.GetServerStreaming() != newM.GetServerStreaming() {
				violations = append(violations, BreakingRuleViolation{
					Rule:        RuleMethodSignatureChanged,
					ProtoFile:   oldSvc.ProtoFile,
					Symbol:      methodSymbol,
					Message:     fmt.Sprintf("RPC 方法 '%s' server_streaming 模式从 %t 变更为 %t", mName, oldM.GetServerStreaming(), newM.GetServerStreaming()),
					ServiceName: oldSvc.FullName,
				})
			}
		}
	}

	// 5. 规则 3、4、5: TAG_MUTATION、TYPE_INCOMPATIBLE、REMOVED_WITHOUT_RESERVE
	for msgName, oldMsg := range oldMessages {
		if oldMsg.Descriptor.GetOptions().GetMapEntry() {
			continue // MapEntry 消息由其宿主字段比对
		}
		newMsg, exists := newMessages[msgName]
		if !exists {
			// 消息被直接移除
			for _, f := range oldMsg.Descriptor.Field {
				violations = append(violations, BreakingRuleViolation{
					Rule:        RuleRemovedWithoutReserve,
					ProtoFile:   oldMsg.ProtoFile,
					Symbol:      fmt.Sprintf("%s.%s", oldMsg.FullName, f.GetName()),
					Message:     fmt.Sprintf("所属消息 '%s' 已被删除，字段 '%s' (Tag: %d) 未被保留", oldMsg.FullName, f.GetName(), f.GetNumber()),
					ServiceName: resolveService(oldMsg.FullName),
				})
			}
			continue
		}

		oldFieldsByName := make(map[string]*descriptorpb.FieldDescriptorProto)
		oldFieldsByTag := make(map[int32]*descriptorpb.FieldDescriptorProto)
		for _, f := range oldMsg.Descriptor.Field {
			oldFieldsByName[f.GetName()] = f
			oldFieldsByTag[f.GetNumber()] = f
		}

		newFieldsByName := make(map[string]*descriptorpb.FieldDescriptorProto)
		newFieldsByTag := make(map[int32]*descriptorpb.FieldDescriptorProto)
		for _, f := range newMsg.Descriptor.Field {
			newFieldsByName[f.GetName()] = f
			newFieldsByTag[f.GetNumber()] = f
		}

		// 3a. 同名字段 Tag 篡改
		for fname, oldF := range oldFieldsByName {
			if newF, ok := newFieldsByName[fname]; ok {
				if oldF.GetNumber() != newF.GetNumber() {
					violations = append(violations, BreakingRuleViolation{
						Rule:        RuleTagMutation,
						ProtoFile:   newMsg.ProtoFile,
						Symbol:      fmt.Sprintf("%s.%s", oldMsg.FullName, fname),
						Message:     fmt.Sprintf("字段 '%s' 的 Tag 从 %d 变更为 %d", fname, oldF.GetNumber(), newF.GetNumber()),
						ServiceName: resolveService(oldMsg.FullName),
					})
				}
			}
		}

		// 3b. 原数字 Tag 被不同字段复用
		for tag, newF := range newFieldsByTag {
			if oldF, ok := oldFieldsByTag[tag]; ok {
				if oldF.GetName() != newF.GetName() {
					violations = append(violations, BreakingRuleViolation{
						Rule:        RuleTagMutation,
						ProtoFile:   newMsg.ProtoFile,
						Symbol:      fmt.Sprintf("%s.%s", newMsg.FullName, newF.GetName()),
						Message:     fmt.Sprintf("数字 Tag %d 原为字段 '%s'，在新版中被字段 '%s' 复用", tag, oldF.GetName(), newF.GetName()),
						ServiceName: resolveService(oldMsg.FullName),
					})
				}
			}
		}

		// 4. TYPE_INCOMPATIBLE 比对
		for fname, oldF := range oldFieldsByName {
			newF, ok := newFieldsByName[fname]
			if !ok {
				continue
			}
			fieldSymbol := fmt.Sprintf("%s.%s", oldMsg.FullName, fname)
			svcName := resolveService(oldMsg.FullName)

			// 检查单值与 repeated 之间变异
			oldRepeated := oldF.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED
			newRepeated := newF.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED
			if oldRepeated != newRepeated {
				violations = append(violations, BreakingRuleViolation{
					Rule:        RuleTypeIncompatible,
					ProtoFile:   newMsg.ProtoFile,
					Symbol:      fieldSymbol,
					Message:     fmt.Sprintf("字段 '%s' 基数标签在单值与 repeated 之间发生不兼容变更", fname),
					ServiceName: svcName,
				})
			}

			// 检查 Map 结构变异
			oldMapEntry := findMapEntry(oldF, oldMessages)
			newMapEntry := findMapEntry(newF, newMessages)
			if (oldMapEntry != nil) != (newMapEntry != nil) {
				violations = append(violations, BreakingRuleViolation{
					Rule:        RuleTypeIncompatible,
					ProtoFile:   newMsg.ProtoFile,
					Symbol:      fieldSymbol,
					Message:     fmt.Sprintf("字段 '%s' 的 map 结构发生不兼容变异", fname),
					ServiceName: svcName,
				})
			} else if oldMapEntry != nil && newMapEntry != nil {
				oldK, oldV := getMapEntryTypes(oldMapEntry)
				newK, newV := getMapEntryTypes(newMapEntry)
				if oldK != newK || oldV != newV {
					violations = append(violations, BreakingRuleViolation{
						Rule:        RuleTypeIncompatible,
						ProtoFile:   newMsg.ProtoFile,
						Symbol:      fieldSymbol,
						Message:     fmt.Sprintf("Map 字段 '%s' 的键值类型发生不兼容变更 (旧: map<%s,%s>, 新: map<%s,%s>)", fname, oldK, oldV, newK, newV),
						ServiceName: svcName,
					})
				}
			} else {
				// 检查标量或消息/枚举类型
				if oldF.GetType() != newF.GetType() {
					violations = append(violations, BreakingRuleViolation{
						Rule:        RuleTypeIncompatible,
						ProtoFile:   newMsg.ProtoFile,
						Symbol:      fieldSymbol,
						Message:     fmt.Sprintf("字段 '%s' 类型从 %s 变更为 %s", fname, oldF.GetType().String(), newF.GetType().String()),
						ServiceName: svcName,
					})
				} else if (oldF.GetType() == descriptorpb.FieldDescriptorProto_TYPE_MESSAGE || oldF.GetType() == descriptorpb.FieldDescriptorProto_TYPE_ENUM) &&
					normalizeTypeName(oldF.GetTypeName()) != normalizeTypeName(newF.GetTypeName()) {
					violations = append(violations, BreakingRuleViolation{
						Rule:        RuleTypeIncompatible,
						ProtoFile:   newMsg.ProtoFile,
						Symbol:      fieldSymbol,
						Message:     fmt.Sprintf("字段 '%s' 引用的消息/枚举类型从 '%s' 变更为 '%s'", fname, normalizeTypeName(oldF.GetTypeName()), normalizeTypeName(newF.GetTypeName())),
						ServiceName: svcName,
					})
				}
			}

			// 检查 oneof 拆并
			oldOneof := getOneofName(oldMsg.Descriptor, oldF)
			newOneof := getOneofName(newMsg.Descriptor, newF)
			if (oldOneof != "") != (newOneof != "") {
				violations = append(violations, BreakingRuleViolation{
					Rule:        RuleTypeIncompatible,
					ProtoFile:   newMsg.ProtoFile,
					Symbol:      fieldSymbol,
					Message:     fmt.Sprintf("字段 '%s' 的 oneof 归属发生不兼容变异", fname),
					ServiceName: svcName,
				})
			} else if oldOneof != "" && newOneof != "" && oldOneof != newOneof {
				violations = append(violations, BreakingRuleViolation{
					Rule:        RuleTypeIncompatible,
					ProtoFile:   newMsg.ProtoFile,
					Symbol:      fieldSymbol,
					Message:     fmt.Sprintf("字段 '%s' 从 oneof '%s' 迁移至 oneof '%s'", fname, oldOneof, newOneof),
					ServiceName: svcName,
				})
			}
		}

		// 5. REMOVED_WITHOUT_RESERVE: 删除字段但未落入 ReservedRange [Start, End) 闭开区间
		for fname, oldF := range oldFieldsByName {
			if _, ok := newFieldsByName[fname]; !ok {
				tag := oldF.GetNumber()
				if !isTagCoveredByReservedRange(newMsg.Descriptor.GetReservedRange(), tag) {
					violations = append(violations, BreakingRuleViolation{
						Rule:        RuleRemovedWithoutReserve,
						ProtoFile:   oldMsg.ProtoFile,
						Symbol:      fmt.Sprintf("%s.%s", oldMsg.FullName, fname),
						Message:     fmt.Sprintf("已删除字段 '%s' (Tag: %d) 未在保留范围 reserved 中声明数字 Tag", fname, tag),
						ServiceName: resolveService(oldMsg.FullName),
					})
				}
			}
		}
	}

	// 6. 规则 6: ENUM_BREAKING_CHANGE
	for enumName, oldEnum := range oldEnums {
		newEnum, exists := newEnums[enumName]
		if !exists {
			violations = append(violations, BreakingRuleViolation{
				Rule:        RuleEnumBreakingChange,
				ProtoFile:   oldEnum.ProtoFile,
				Symbol:      oldEnum.FullName,
				Message:     fmt.Sprintf("枚举 '%s' 已被删除", oldEnum.FullName),
				ServiceName: resolveService(oldEnum.FullName),
			})
			continue
		}

		oldValsByName := make(map[string]*descriptorpb.EnumValueDescriptorProto)
		for _, v := range oldEnum.Descriptor.Value {
			oldValsByName[v.GetName()] = v
		}
		newValsByName := make(map[string]*descriptorpb.EnumValueDescriptorProto)
		for _, v := range newEnum.Descriptor.Value {
			newValsByName[v.GetName()] = v
		}

		for vname, oldV := range oldValsByName {
			if newV, ok := newValsByName[vname]; ok {
				if oldV.GetNumber() != newV.GetNumber() {
					violations = append(violations, BreakingRuleViolation{
						Rule:        RuleEnumBreakingChange,
						ProtoFile:   newEnum.ProtoFile,
						Symbol:      fmt.Sprintf("%s.%s", oldEnum.FullName, vname),
						Message:     fmt.Sprintf("枚举项 '%s' 的数值从 %d 变更为 %d", vname, oldV.GetNumber(), newV.GetNumber()),
						ServiceName: resolveService(oldEnum.FullName),
					})
				}
			} else {
				// 枚举值被删除，检查是否在 EnumReservedRange [Start, End] 闭区间内保留
				val := oldV.GetNumber()
				if !isEnumValueCoveredByReservedRange(newEnum.Descriptor.GetReservedRange(), val) {
					violations = append(violations, BreakingRuleViolation{
						Rule:        RuleEnumBreakingChange,
						ProtoFile:   oldEnum.ProtoFile,
						Symbol:      fmt.Sprintf("%s.%s", oldEnum.FullName, vname),
						Message:     fmt.Sprintf("已删除枚举项 '%s' (数值: %d) 未在 reserved 中保留数值", vname, val),
						ServiceName: resolveService(oldEnum.FullName),
					})
				}
			}
		}
	}

	return violations
}

// 辅助方法：递归提取文件内全部服务、消息与枚举
func collectSymbols(
	file *descriptorpb.FileDescriptorProto,
	services map[string]*serviceEntry,
	messages map[string]*messageEntry,
	enums map[string]*enumEntry,
) {
	pkg := file.GetPackage()
	fileName := file.GetName()

	for _, svc := range file.Service {
		fullName := svc.GetName()
		if pkg != "" {
			fullName = pkg + "." + svc.GetName()
		}
		services[fullName] = &serviceEntry{
			FullName:   fullName,
			ProtoFile:  fileName,
			Descriptor: svc,
		}
	}

	for _, enum := range file.EnumType {
		fullName := enum.GetName()
		if pkg != "" {
			fullName = pkg + "." + enum.GetName()
		}
		enums[fullName] = &enumEntry{
			FullName:   fullName,
			ProtoFile:  fileName,
			Descriptor: enum,
		}
	}

	for _, msg := range file.MessageType {
		collectNestedSymbols(pkg, msg, fileName, messages, enums)
	}
}

func collectNestedSymbols(
	prefix string,
	msg *descriptorpb.DescriptorProto,
	fileName string,
	messages map[string]*messageEntry,
	enums map[string]*enumEntry,
) {
	fullName := msg.GetName()
	if prefix != "" {
		fullName = prefix + "." + msg.GetName()
	}

	messages[fullName] = &messageEntry{
		FullName:   fullName,
		ProtoFile:  fileName,
		Descriptor: msg,
	}

	for _, nestedMsg := range msg.NestedType {
		collectNestedSymbols(fullName, nestedMsg, fileName, messages, enums)
	}

	for _, nestedEnum := range msg.EnumType {
		enumFull := fullName + "." + nestedEnum.GetName()
		enums[enumFull] = &enumEntry{
			FullName:   enumFull,
			ProtoFile:  fileName,
			Descriptor: nestedEnum,
		}
	}
}

// 辅助方法：构建消息/枚举到顶层 RPC Service 的引用推导图 (BFS)
func buildServiceMapForSymbols(
	files []*descriptorpb.FileDescriptorProto,
	services map[string]*serviceEntry,
	messages map[string]*messageEntry,
	enums map[string]*enumEntry,
) map[string]string {
	// msg/enum -> []service
	directServices := make(map[string][]string)
	// target -> []referencingMessage
	msgRefs := make(map[string][]string)

	for _, svc := range services {
		for _, m := range svc.Descriptor.Method {
			in := normalizeTypeName(m.GetInputType())
			out := normalizeTypeName(m.GetOutputType())
			if in != "" {
				directServices[in] = append(directServices[in], svc.FullName)
			}
			if out != "" {
				directServices[out] = append(directServices[out], svc.FullName)
			}
		}
	}

	for msgName, msg := range messages {
		for _, f := range msg.Descriptor.Field {
			if f.GetType() == descriptorpb.FieldDescriptorProto_TYPE_MESSAGE || f.GetType() == descriptorpb.FieldDescriptorProto_TYPE_ENUM {
				target := normalizeTypeName(f.GetTypeName())
				if target != "" {
					msgRefs[target] = append(msgRefs[target], msgName)
				}
			}
		}
	}

	result := make(map[string]string)
	for sName := range services {
		result[sName] = sName
	}

	// 为所有 Message / Enum 进行 BFS 搜索关联到的第一个 ServiceName
	for target := range messages {
		if svc := findServiceForTarget(target, directServices, msgRefs); svc != "" {
			result[target] = svc
		}
	}
	for target := range enums {
		if svc := findServiceForTarget(target, directServices, msgRefs); svc != "" {
			result[target] = svc
		}
	}

	return result
}

func findServiceForTarget(start string, directServices map[string][]string, msgRefs map[string][]string) string {
	visited := make(map[string]bool)
	queue := []string{start}
	visited[start] = true

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]

		if svcs, ok := directServices[curr]; ok && len(svcs) > 0 {
			return svcs[0]
		}

		for _, parent := range msgRefs[curr] {
			if !visited[parent] {
				visited[parent] = true
				queue = append(queue, parent)
			}
		}

		// 若当前是嵌套消息，也可向上推导至外层消息
		idx := strings.LastIndex(curr, ".")
		if idx > 0 {
			outer := curr[:idx]
			if !visited[outer] {
				visited[outer] = true
				queue = append(queue, outer)
			}
		}
	}
	return ""
}

func isTagCoveredByReservedRange(ranges []*descriptorpb.DescriptorProto_ReservedRange, tag int32) bool {
	// [Start, End) 闭开区间
	for _, r := range ranges {
		if tag >= r.GetStart() && tag < r.GetEnd() {
			return true
		}
	}
	return false
}

func isEnumValueCoveredByReservedRange(ranges []*descriptorpb.EnumDescriptorProto_EnumReservedRange, val int32) bool {
	// [Start, End] 闭闭区间
	for _, r := range ranges {
		if val >= r.GetStart() && val <= r.GetEnd() {
			return true
		}
	}
	return false
}

func getOneofName(msg *descriptorpb.DescriptorProto, f *descriptorpb.FieldDescriptorProto) string {
	if f.OneofIndex != nil {
		idx := int(f.GetOneofIndex())
		if idx >= 0 && idx < len(msg.OneofDecl) {
			return msg.OneofDecl[idx].GetName()
		}
	}
	return ""
}

func findMapEntry(f *descriptorpb.FieldDescriptorProto, messages map[string]*messageEntry) *descriptorpb.DescriptorProto {
	if f.GetLabel() != descriptorpb.FieldDescriptorProto_LABEL_REPEATED || f.GetType() != descriptorpb.FieldDescriptorProto_TYPE_MESSAGE {
		return nil
	}
	targetName := normalizeTypeName(f.GetTypeName())
	if entry, ok := messages[targetName]; ok && entry.Descriptor.GetOptions().GetMapEntry() {
		return entry.Descriptor
	}
	return nil
}

func getMapEntryTypes(entry *descriptorpb.DescriptorProto) (string, string) {
	var kType, vType string
	for _, f := range entry.Field {
		if f.GetName() == "key" {
			kType = f.GetType().String()
		} else if f.GetName() == "value" {
			vType = f.GetType().String()
			if f.GetType() == descriptorpb.FieldDescriptorProto_TYPE_MESSAGE || f.GetType() == descriptorpb.FieldDescriptorProto_TYPE_ENUM {
				vType = normalizeTypeName(f.GetTypeName())
			}
		}
	}
	return kType, vType
}

// ExtractOwnFilesFromSchema 从已保存的 ProtoSchema 模型中提取其自有 .proto 的 FileDescriptorProto 集合
func ExtractOwnFilesFromSchema(schema *models.ProtoSchema) ([]*descriptorpb.FileDescriptorProto, error) {
	if schema == nil || len(schema.DescriptorBytes) == 0 {
		return nil, errors.New("描述集二进制为空")
	}
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(schema.DescriptorBytes, &fds); err != nil {
		return nil, fmt.Errorf("解析描述集二进制失败: %w", err)
	}

	var protoFileNames []string
	if len(schema.ProtoFiles) > 0 {
		_ = json.Unmarshal(schema.ProtoFiles, &protoFileNames)
	}
	if len(protoFileNames) == 0 {
		return fds.File, nil
	}

	nameSet := make(map[string]struct{}, len(protoFileNames))
	for _, fn := range protoFileNames {
		nameSet[fn] = struct{}{}
	}

	var own []*descriptorpb.FileDescriptorProto
	for _, f := range fds.File {
		if _, ok := nameSet[f.GetName()]; ok {
			own = append(own, f)
		}
	}
	if len(own) == 0 {
		return fds.File, nil
	}
	return own, nil
}

// resolveReverseImportServices 针对无 Service 声明的文件（例如 BASE_LIB 公共结构），沿着 CompiledRegistry.Files
// 及活跃 Schema 描述集的反向 import 闭包递归穿透，定位所有受影响的下游对外 Service 全名
func resolveReverseImportServices(
	db *gorm.DB,
	productID uint,
	regFiles *protoregistry.Files,
	startFiles []string,
) map[string]struct{} {
	reverseDeps := make(map[string]map[string]struct{})
	fileServices := make(map[string]map[string]struct{})

	addRevEdge := func(importedFile, importingFile string) {
		if importedFile == "" || importingFile == "" {
			return
		}
		if reverseDeps[importedFile] == nil {
			reverseDeps[importedFile] = make(map[string]struct{})
		}
		reverseDeps[importedFile][importingFile] = struct{}{}
	}
	addFileSvc := func(filePath, fullSvc string) {
		if filePath == "" || fullSvc == "" {
			return
		}
		if fileServices[filePath] == nil {
			fileServices[filePath] = make(map[string]struct{})
		}
		fileServices[filePath][fullSvc] = struct{}{}
	}

	if regFiles != nil {
		regFiles.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
			fp := fd.Path()
			imports := fd.Imports()
			for i := 0; i < imports.Len(); i++ {
				addRevEdge(imports.Get(i).Path(), fp)
			}
			svcs := fd.Services()
			for i := 0; i < svcs.Len(); i++ {
				addFileSvc(fp, string(svcs.Get(i).FullName()))
			}
			return true
		})
	}

	if db != nil {
		var activeSchemas []models.ProtoSchema
		if err := db.Where("product_id = ? AND is_active = true", productID).Find(&activeSchemas).Error; err == nil {
			for _, s := range activeSchemas {
				if len(s.DescriptorBytes) == 0 {
					continue
				}
				var ownNames []string
				if len(s.ProtoFiles) > 0 {
					if err := json.Unmarshal(s.ProtoFiles, &ownNames); err != nil {
						ownNames = nil
					}
				}
				ownSet := make(map[string]struct{}, len(ownNames))
				for _, on := range ownNames {
					ownSet[on] = struct{}{}
				}

				var fds descriptorpb.FileDescriptorSet
				if err := proto.Unmarshal(s.DescriptorBytes, &fds); err != nil {
					continue
				}
				for _, f := range fds.File {
					fp := f.GetName()
					if len(ownSet) > 0 {
						if _, isOwn := ownSet[fp]; !isOwn {
							continue
						}
					}
					for _, dep := range f.Dependency {
						addRevEdge(dep, fp)
					}
					pkg := f.GetPackage()
					for _, svc := range f.Service {
						fullSvc := svc.GetName()
						if pkg != "" {
							fullSvc = pkg + "." + svc.GetName()
						}
						addFileSvc(fp, fullSvc)
					}
				}
			}
		}
	}

	visited := make(map[string]struct{}, len(startFiles))
	queue := make([]string, 0, len(startFiles))
	for _, sf := range startFiles {
		if sf == "" {
			continue
		}
		if _, seen := visited[sf]; !seen {
			visited[sf] = struct{}{}
			queue = append(queue, sf)
		}
	}

	result := make(map[string]struct{})
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		for svc := range fileServices[cur] {
			result[svc] = struct{}{}
		}
		for importer := range reverseDeps[cur] {
			for svc := range fileServices[importer] {
				result[svc] = struct{}{}
			}
			if _, seen := visited[importer]; !seen {
				visited[importer] = struct{}{}
				queue = append(queue, importer)
			}
		}
	}
	return result
}

// FindAffectedDependents 联合查询 contract_module_services, contract_service_contracts 与 contract_module_dependencies 提取下游受影响模块血缘
// 当违例来自无 Service 的公共库 (Violation.ServiceName == "") 时，自动沿反向 import 闭包穿透定位下游关联服务与消费模块
func FindAffectedDependents(db *gorm.DB, violations []BreakingRuleViolation, regFiles ...*protoregistry.Files) []AffectedDependent {
	return FindAffectedDependentsForProduct(db, 0, violations, regFiles...)
}

// FindAffectedDependentsForProduct 按 product_id 隔离提取下游受影响模块血缘。
func FindAffectedDependentsForProduct(db *gorm.DB, productID uint, violations []BreakingRuleViolation, regFiles ...*protoregistry.Files) []AffectedDependent {
	if db == nil || len(violations) == 0 {
		return []AffectedDependent{}
	}

	svcSet := make(map[string]struct{})
	zeroSvcFileSet := make(map[string]struct{})
	for _, v := range violations {
		if v.ServiceName != "" {
			svcSet[v.ServiceName] = struct{}{}
		} else if v.ProtoFile != "" {
			zeroSvcFileSet[v.ProtoFile] = struct{}{}
		}
	}

	var suppliedFiles *protoregistry.Files
	for _, rf := range regFiles {
		if rf != nil {
			suppliedFiles = rf
			break
		}
	}

	closureSvcSet := make(map[string]struct{})
	if len(zeroSvcFileSet) > 0 {
		startFiles := make([]string, 0, len(zeroSvcFileSet))
		for fp := range zeroSvcFileSet {
			startFiles = append(startFiles, fp)
		}
		closureSvcSet = resolveReverseImportServices(db, productID, suppliedFiles, startFiles)
		for svc := range closureSvcSet {
			svcSet[svc] = struct{}{}
		}
	}

	if len(svcSet) == 0 && len(zeroSvcFileSet) == 0 {
		return []AffectedDependent{}
	}

	services := make([]string, 0, len(svcSet))
	for s := range svcSet {
		services = append(services, s)
	}

	dedup := make(map[uint64]AffectedDependent)
	elemByID := make(map[uint]models.PlatformArchElement)
	var allElems []models.PlatformArchElement
	if productID > 0 {
		allElems, _ = models.LoadProductArchElements(db, productID)
	} else {
		_ = db.Order("id ASC").Find(&allElems).Error
	}
	for _, el := range allElems {
		elemByID[el.ID] = el
	}
	profByElemID := make(map[uint]models.ArchProfile)
	var profs []models.ArchProfile
	_ = db.Where("product_id = ?", productID).Find(&profs).Error
	for _, p := range profs {
		profByElemID[p.ArchElementID] = p
	}
	procCodeByModID := make(map[uint]string)
	var bindings []models.ModuleProcessBinding
	_ = db.Preload("ArchProcess").Where("product_id = ?", productID).Order("id ASC").Find(&bindings).Error
	for _, b := range bindings {
		if _, exists := procCodeByModID[b.ModuleElementID]; !exists && b.ArchProcess != nil {
			procCodeByModID[b.ModuleElementID] = b.ArchProcess.Code
		}
	}
	ownerNames := make(map[uint]string)
	var ownerIDs []uint
	for _, el := range allElems {
		if el.OwnerID != nil && *el.OwnerID > 0 {
			ownerIDs = append(ownerIDs, *el.OwnerID)
		}
	}
	if len(ownerIDs) > 0 {
		var users []models.User
		if err := db.Select("id, name, username").Where("id IN ?", ownerIDs).Find(&users).Error; err == nil {
			for _, u := range users {
				if u.Name != "" {
					ownerNames[u.ID] = u.Name
				} else {
					ownerNames[u.ID] = u.Username
				}
			}
		}
	}

	addModuleIDToDedup := func(modElemID uint) {
		if modElemID == 0 {
			return
		}
		code := ""
		name := ""
		ownerName := ""
		if el, ok := elemByID[modElemID]; ok {
			code = el.Identifier
			name = el.DisplayName()
			if el.OwnerID != nil {
				ownerName = ownerNames[*el.OwnerID]
			}
		} else if p, ok := profByElemID[modElemID]; ok {
			code = p.CachedIdentifier
			name = p.CachedName
		} else {
			code = fmt.Sprintf("MOD_%d", modElemID)
			name = code
		}
		dedup[uint64(modElemID)] = AffectedDependent{
			ModuleID:        uint64(modElemID),
			ModuleCode:      code,
			ModuleName:      name,
			ArchProcessCode: procCodeByModID[modElemID],
			OwnerName:       ownerName,
		}
	}

	// 1. 查找服务列表对应的 ModuleService 与 ServiceContract（同时覆盖运行期 service_name 与 .pb proto_service_name）
	var modSvcs []models.ModuleService
	if len(services) > 0 {
		_ = db.Where("product_id = ? AND (service_name IN ? OR proto_service_name IN ?)", productID, services, services).Find(&modSvcs).Error
	}

	// 若由 0-Service (如 BASE_LIB) 反向 import 闭包穿透而来，其服务提供方模块亦直接受影响
	for _, ms := range modSvcs {
		_, fromClosureSvc := closureSvcSet[ms.ServiceName]
		_, fromClosureProto := closureSvcSet[ms.ProtoServiceName]
		if (fromClosureSvc || fromClosureProto) && ms.ModuleElementID != nil {
			addModuleIDToDedup(*ms.ModuleElementID)
		}
	}

	var contracts []models.ServiceContract
	if len(services) > 0 {
		_ = db.Where("product_id = ? AND service_name IN ?", productID, services).Find(&contracts).Error
	}

	contractIDSet := make(map[uint64]struct{})
	for _, c := range contracts {
		contractIDSet[c.ID] = struct{}{}
	}
	for _, ms := range modSvcs {
		if ms.ContractID != nil && *ms.ContractID > 0 {
			contractIDSet[*ms.ContractID] = struct{}{}
		}
	}

	// 2. 如果关联到 ServiceContract (多实现契约 / CONTRACT_LIB)
	if len(contractIDSet) > 0 {
		cIDs := make([]uint64, 0, len(contractIDSet))
		for cid := range contractIDSet {
			cIDs = append(cIDs, cid)
		}

		var fullContracts []models.ServiceContract
		_ = db.Where("product_id = ? AND id IN ?", productID, cIDs).Find(&fullContracts).Error

		// (a) 定义模块 (Definer Module, 即 FM A 本身)
		for _, fc := range fullContracts {
			addModuleIDToDedup(fc.DefinerElementID)
		}

		// (b) 全部实现模块 (Implementation Modules, FM B/C/D)
		var implSvcs []models.ModuleService
		_ = db.Where("product_id = ? AND contract_id IN ?", productID, cIDs).Find(&implSvcs).Error
		for _, is := range implSvcs {
			if is.ModuleElementID != nil {
				addModuleIDToDedup(*is.ModuleElementID)
			}
			modSvcs = append(modSvcs, is)
		}

		// (c) 声明了 DISPATCH 契约依赖的消费模块 (FM X)
		var dispatchDeps []models.ModuleDependency
		_ = db.Where("product_id = ? AND contract_id IN ?", productID, cIDs).Find(&dispatchDeps).Error
		for _, dep := range dispatchDeps {
			addModuleIDToDedup(dep.ConsumerElementID)
		}
	}

	// 3. 消费具体服务 ID 的下游模块
	if len(modSvcs) > 0 {
		svcIDs := make([]uint64, 0, len(modSvcs))
		for _, ms := range modSvcs {
			svcIDs = append(svcIDs, ms.ID)
		}

		var deps []models.ModuleDependency
		if err := db.Where("product_id = ? AND service_id IN ?", productID, svcIDs).Find(&deps).Error; err == nil {
			for _, dep := range deps {
				addModuleIDToDedup(dep.ConsumerElementID)
			}
		}
	}

	// 4. ADR-38 M64：对未上线/未认领变更 .proto，直接依据 ProtoFile.owner_element_id / owner_subsystem_element_id 定位归属与负责人
	violationFiles := make([]string, 0)
	seenVFile := make(map[string]bool)
	for _, v := range violations {
		cleaned := models.CleanProtoRelPath(v.ProtoFile)
		if cleaned != "" && !seenVFile[cleaned] {
			seenVFile[cleaned] = true
			violationFiles = append(violationFiles, cleaned)
		}
	}
	if len(violationFiles) > 0 {
		var repos []models.GitRepo
		rq := db.Select("id").Where("sync_enabled = true")
		if productID > 0 {
			rq = rq.Where("product_id = ?", productID)
		}
		if err := rq.Find(&repos).Error; err == nil && len(repos) > 0 {
			rids := make([]uint64, 0, len(repos))
			for _, r := range repos {
				rids = append(rids, r.ID)
			}
			var pfiles []models.ProtoFile
			if err := db.Where("git_repo_id IN ? AND is_deleted = false AND is_external_copy = false", rids).Find(&pfiles).Error; err == nil {
				pfLookup := models.BuildProtoFileLookupMap(pfiles)
				for _, rid := range rids {
					for _, vf := range violationFiles {
						pf, ok := pfLookup[fmt.Sprintf("%d|%s", rid, vf)]
						if !ok {
							continue
						}
						if pf.OwnerElementID != nil && *pf.OwnerElementID > 0 {
							addModuleIDToDedup(*pf.OwnerElementID)
						} else if pf.OwnerSubsystemElementID != nil && *pf.OwnerSubsystemElementID > 0 {
							addModuleIDToDedup(*pf.OwnerSubsystemElementID)
						}
					}
				}
			}
		}
	}

	result := make([]AffectedDependent, 0, len(dedup))
	for _, ad := range dedup {
		result = append(result, ad)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].ModuleID < result[j].ModuleID
	})
	return result
}

// BreakingBundleMeta 描述破坏性变更审计关联的契约包与仓库元信息。
type BreakingBundleMeta struct {
	GitRepoID  *uint64
	BundleID   *uint64
	BundleName string
}

// SchemaBreakingObservation 表示一次非阻断激活过程中检出并落库的破坏性变更观测结果。
type SchemaBreakingObservation struct {
	ProductID          uint
	EventID            uint64
	SchemaName         string
	FromSchemaID       *uint64
	FromVersion        int
	ToSchemaID         uint64
	ToVersion          int
	BundleID           *uint64
	BundleName         string
	BreakingRules      []BreakingRuleViolation
	AffectedDependents []AffectedDependent
}

// BreakingAuditContext 透传激活入口来源信息与观测回调，用于非阻断写入规范与 MR 门禁审计。
type BreakingAuditContext struct {
	Source         string
	PublishRunID   *uint64
	TriggeredBy    string
	BundleBySchema map[uint64]BreakingBundleMeta
	OnObserved     func(SchemaBreakingObservation)
}

func persistBreakingChangeObservation(
	tx *gorm.DB,
	source string,
	publishRunID *uint64,
	triggeredBy string,
	meta *BreakingBundleMeta,
	active *models.ProtoSchema,
	target *models.ProtoSchema,
	violations []BreakingRuleViolation,
	affected []AffectedDependent,
) (*SchemaBreakingObservation, error) {
	if tx == nil || target == nil || len(violations) == 0 {
		return nil, nil
	}
	if strings.TrimSpace(source) == "" {
		source = models.BreakingSourcePipelinePublish
	}
	if affected == nil {
		affected = []AffectedDependent{}
	}
	rulesBytes, err := json.Marshal(violations)
	if err != nil {
		return nil, err
	}
	affectedBytes, err := json.Marshal(affected)
	if err != nil {
		return nil, err
	}

	var gitRepoID *uint64
	var bundleID *uint64
	var bundleName string
	if meta != nil {
		gitRepoID = meta.GitRepoID
		bundleID = meta.BundleID
		bundleName = strings.TrimSpace(meta.BundleName)
	}
	if gitRepoID == nil && target.GitRepoID != nil {
		gitRepoID = target.GitRepoID
	}
	if bundleID == nil && target.SourceBundleID != nil {
		bundleID = target.SourceBundleID
	}
	if bundleName == "" && bundleID != nil && *bundleID > 0 {
		var b models.GitProtoBundle
		if err := tx.Select("bundle_name").First(&b, *bundleID).Error; err == nil {
			bundleName = b.BundleName
		}
	}

	var fromID *uint64
	var fromVer int
	var fromCommitSHA string
	if active != nil && active.ID > 0 {
		idCopy := active.ID
		fromID = &idCopy
		fromVer = active.Version
		fromCommitSHA = strings.TrimSpace(active.SourceCommitSHA)
	}

	ev := models.BreakingChangeEvent{
		ProductID:              target.ProductID,
		Source:                 source,
		PublishRunID:           publishRunID,
		GitRepoID:              gitRepoID,
		BundleID:               bundleID,
		BundleName:             bundleName,
		SchemaName:             target.Name,
		FromSchemaID:           fromID,
		FromVersion:            fromVer,
		ToSchemaID:             target.ID,
		ToVersion:              target.Version,
		FromCommitSHA:          fromCommitSHA,
		ToCommitSHA:            strings.TrimSpace(target.SourceCommitSHA),
		AttributionStatus:      models.BreakingAttrUnattributed,
		BreakingCount:          len(violations),
		AffectedCount:          len(affected),
		BreakingRulesJSON:      rulesBytes,
		AffectedDependentsJSON: affectedBytes,
		Status:                 models.BreakingAuditStatusOpen,
		TriggeredBy:            strings.TrimSpace(triggeredBy),
	}
	if err := tx.Create(&ev).Error; err != nil {
		return nil, err
	}
	return &SchemaBreakingObservation{
		ProductID:          target.ProductID,
		EventID:            ev.ID,
		SchemaName:         target.Name,
		FromSchemaID:       fromID,
		FromVersion:        fromVer,
		ToSchemaID:         target.ID,
		ToVersion:          target.Version,
		BundleID:           bundleID,
		BundleName:         bundleName,
		BreakingRules:      violations,
		AffectedDependents: affected,
	}, nil
}
