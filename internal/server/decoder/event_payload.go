package decoder

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"code-contract/models"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

const (
	EventLookupMatched   = "MATCHED"
	EventLookupAmbiguous = "AMBIGUOUS"
	EventLookupNotFound  = "NOT_FOUND"
)

// EventMessageKey 按 (source_schema, declared_proto_file, message_full_name) 唯一标识事件消息 (ADR-46 D7.2)
type EventMessageKey struct {
	SchemaID  uint64
	ProtoFile string
	FullName  string
}

// EventMessageEntry 已编译的事件 Protobuf Message 描述符索引项
type EventMessageEntry struct {
	SchemaID        uint64
	SchemaName      string
	SchemaVersion   int
	ProtoFile       string
	MessageFullName string
	ShortName       string
	Desc            protoreflect.MessageDescriptor
}

// EventMessageCandidate 消歧候选展示项
type EventMessageCandidate struct {
	FullName      string `json:"full_name"`
	ProtoFile     string `json:"proto_file"`
	SchemaID      uint64 `json:"schema_id"`
	SchemaName    string `json:"schema_name"`
	SchemaVersion int    `json:"schema_version"`
}

// EventMessageLookupResult 事件消息描述符查找结果 (MATCHED | AMBIGUOUS | NOT_FOUND)
type EventMessageLookupResult struct {
	Status     string                  `json:"status"`
	Entry      *EventMessageEntry      `json:"-"`
	Candidates []EventMessageCandidate `json:"candidates,omitempty"`
	Error      string                  `json:"error,omitempty"`
	Warning    string                  `json:"warning,omitempty"`
}

// EventPayloadDecodeResult 事件载荷版本化解码结果
type EventPayloadDecodeResult struct {
	Status          string                  `json:"status"` // OK | MATCHED | AMBIGUOUS | NOT_FOUND | DECODE_ERROR
	JSONBytes       []byte                  `json:"-"`
	RawHex          string                  `json:"raw_hex,omitempty"`
	MessageFullName string                  `json:"message_full_name,omitempty"`
	ProtoFile       string                  `json:"proto_file,omitempty"`
	SchemaID        *uint64                 `json:"schema_id,omitempty"`
	SchemaName      string                  `json:"schema_name,omitempty"`
	SchemaVersion   *int                    `json:"schema_version,omitempty"`
	Candidates      []EventMessageCandidate `json:"candidates,omitempty"`
	Error           string                  `json:"error,omitempty"`
}

type eventMessageIndex struct {
	byKey                  map[EventMessageKey]*EventMessageEntry
	byFull                 map[string][]*EventMessageEntry
	byFile                 map[string][]*EventMessageEntry
	shortMessages          map[string]*EventMessageEntry
	ambiguousShortMessages map[string][]*EventMessageEntry
	failedFiles            int
}

func normalizeEventProtoPath(p string) string {
	p = strings.TrimSpace(p)
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	return p
}

func toEventCandidate(e *EventMessageEntry) EventMessageCandidate {
	return EventMessageCandidate{
		FullName:      e.MessageFullName,
		ProtoFile:     e.ProtoFile,
		SchemaID:      e.SchemaID,
		SchemaName:    e.SchemaName,
		SchemaVersion: e.SchemaVersion,
	}
}

func sortEventEntries(entries []*EventMessageEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].MessageFullName != entries[j].MessageFullName {
			return entries[i].MessageFullName < entries[j].MessageFullName
		}
		if entries[i].ProtoFile != entries[j].ProtoFile {
			return entries[i].ProtoFile < entries[j].ProtoFile
		}
		return entries[i].SchemaID < entries[j].SchemaID
	})
}

// buildEventMessageIndex 在正常无冲突编译与冲突降级两条路径下，统一按 (source_schema, declared_proto_file, message_full_name)
// 构建完整事件消息索引以及 ShortMessages / AmbiguousShortMessages 索引 (ADR-46 D7.2)。
func buildEventMessageIndex(
	activeSchemas []models.ProtoSchema,
	globalFilesMap map[string]*descriptorpb.FileDescriptorProto,
	unifiedFiles *protoregistry.Files,
	poolDegraded bool,
) eventMessageIndex {
	idx := eventMessageIndex{
		byKey:                  make(map[EventMessageKey]*EventMessageEntry),
		byFull:                 make(map[string][]*EventMessageEntry),
		byFile:                 make(map[string][]*EventMessageEntry),
		shortMessages:          make(map[string]*EventMessageEntry),
		ambiguousShortMessages: make(map[string][]*EventMessageEntry),
	}
	if len(activeSchemas) == 0 {
		return idx
	}

	// 统计每个 declared_proto_file 被多少个激活 Schema 自有声明，捕获跨来源同名文件场景
	fileOwnerCount := make(map[string]int)
	schemaOwnNames := make(map[uint64][]string, len(activeSchemas))
	for _, s := range activeSchemas {
		own := extractSchemaOwnFileNames(s)
		schemaOwnNames[s.ID] = own
		seen := make(map[string]bool, len(own))
		for _, fn := range own {
			nf := normalizeEventProtoPath(fn)
			if nf == "" || seen[nf] {
				continue
			}
			seen[nf] = true
			fileOwnerCount[nf]++
		}
	}

	shortCandidates := make(map[string][]*EventMessageEntry)

	var collectMessages func(s models.ProtoSchema, protoFile string, msgs protoreflect.MessageDescriptors)
	collectMessages = func(s models.ProtoSchema, protoFile string, msgs protoreflect.MessageDescriptors) {
		for i := 0; i < msgs.Len(); i++ {
			md := msgs.Get(i)
			if md.IsMapEntry() {
				continue
			}
			fullName := string(md.FullName())
			shortName := string(md.Name())
			key := EventMessageKey{
				SchemaID:  s.ID,
				ProtoFile: protoFile,
				FullName:  fullName,
			}
			if _, exists := idx.byKey[key]; !exists {
				entry := &EventMessageEntry{
					SchemaID:        s.ID,
					SchemaName:      s.Name,
					SchemaVersion:   s.Version,
					ProtoFile:       protoFile,
					MessageFullName: fullName,
					ShortName:       shortName,
					Desc:            md,
				}
				idx.byKey[key] = entry
				idx.byFull[fullName] = append(idx.byFull[fullName], entry)
				idx.byFile[protoFile] = append(idx.byFile[protoFile], entry)
				if shortName != "" {
					shortCandidates[shortName] = append(shortCandidates[shortName], entry)
				}
			}
			if md.Messages().Len() > 0 {
				collectMessages(s, protoFile, md.Messages())
			}
		}
	}

	for _, s := range activeSchemas {
		ownList := schemaOwnNames[s.ID]
		if len(s.DescriptorBytes) == 0 {
			continue
		}
		var fds descriptorpb.FileDescriptorSet
		if err := proto.Unmarshal(s.DescriptorBytes, &fds); err != nil {
			if len(ownList) > 0 {
				idx.failedFiles += len(ownList)
			} else {
				idx.failedFiles++
			}
			continue
		}
		ownSet := make(map[string]bool, len(ownList))
		for _, fn := range ownList {
			ownSet[fn] = true
		}

		// 构建该 Schema 专属依赖视图：先放全局依赖，再用本 Schema 自有文件覆盖，避免被其他同名文件覆盖
		localFilesMap := make(map[string]*descriptorpb.FileDescriptorProto, len(globalFilesMap)+len(fds.File))
		for k, v := range globalFilesMap {
			localFilesMap[k] = v
		}
		for _, fp := range fds.File {
			if fp == nil || fp.GetName() == "" {
				continue
			}
			if ownSet[fp.GetName()] || localFilesMap[fp.GetName()] == nil {
				localFilesMap[fp.GetName()] = fp
			}
		}

		for _, rawOwnName := range ownList {
			normName := normalizeEventProtoPath(rawOwnName)
			if normName == "" {
				continue
			}
			var fd protoreflect.FileDescriptor
			if !poolDegraded && unifiedFiles != nil && fileOwnerCount[normName] == 1 {
				if found, err := unifiedFiles.FindFileByPath(rawOwnName); err == nil {
					fd = found
				}
			}
			if fd == nil {
				whole, perFile, _, cErr := buildClosureRegistryForFiles([]string{rawOwnName}, localFilesMap)
				if cErr == nil {
					reg := whole
					if reg == nil && perFile != nil {
						reg = perFile[rawOwnName]
					}
					if reg != nil {
						if found, err := reg.FindFileByPath(rawOwnName); err == nil {
							fd = found
						}
					}
				}
			}
			if fd != nil {
				collectMessages(s, normName, fd.Messages())
			} else {
				idx.failedFiles++
			}
		}
	}

	for k := range idx.byFull {
		sortEventEntries(idx.byFull[k])
	}
	for k := range idx.byFile {
		sortEventEntries(idx.byFile[k])
	}
	for shortName, entries := range shortCandidates {
		sortEventEntries(entries)
		if len(entries) == 1 {
			idx.shortMessages[shortName] = entries[0]
		} else if len(entries) > 1 {
			idx.ambiguousShortMessages[shortName] = entries
		}
	}
	return idx
}

// degradedUniqueMatchWarning builds a non-blocking warning when a unique message is matched
// inside a degraded or partially failed descriptor pool (ADR-46 D7.2).
func degradedUniqueMatchWarning(compiled *CompiledRegistry, entry *EventMessageEntry) string {
	if compiled == nil || entry == nil {
		return ""
	}
	if !compiled.EventPoolDegraded && compiled.EventFailedFiles == 0 {
		return ""
	}
	if compiled.EventFailedFiles > 0 {
		return fmt.Sprintf("当前描述集池处于降级态且存在 %d 个未编译文件，已按唯一已编译定义匹配并自动锁定 %s (%s)", compiled.EventFailedFiles, entry.MessageFullName, entry.ProtoFile)
	}
	return fmt.Sprintf("当前描述集池处于全局冲突降级态，已通过逐文件独立闭包唯一匹配并自动锁定 %s (%s)", entry.MessageFullName, entry.ProtoFile)
}

// LookupEventMessageDescriptor 按 ADR-46 D7.2 三条规则在产品已编译池中定位事件 Protobuf Message 描述符：
//  1. 显式携带 proto_file 时，核验声明文件与来源描述集确实匹配；跨来源同名文件无法唯一定位时返 AMBIGUOUS 并列出候选；
//  2. 未带 proto_file 且为全名时，查全池索引（存在多个定义时返 AMBIGUOUS；全局冲突降级态下全池唯一定义返 MATCHED + Warning 并自动锁定来源）；
//  3. 无包前缀短名查 ShortMessages / AmbiguousShortMessages（多包同名报 AMBIGUOUS 并列出全部候选；降级态下全池唯一定义返 MATCHED + Warning 并自动锁定来源）。
func (r *Registry) LookupEventMessageDescriptor(productID uint, typeName, protoFile string) EventMessageLookupResult {
	compiled := r.CurrentForProduct(productID)
	return LookupEventMessageDescriptorFromCompiled(compiled, typeName, protoFile)
}

// LookupEventMessageDescriptorFromCompiled 在指定不可变 CompiledRegistry 快照上执行事件消息查找
func LookupEventMessageDescriptorFromCompiled(compiled *CompiledRegistry, typeName, protoFile string) EventMessageLookupResult {
	typeName = strings.TrimSpace(typeName)
	protoFile = normalizeEventProtoPath(protoFile)
	if typeName == "" {
		return EventMessageLookupResult{
			Status: EventLookupNotFound,
			Error:  "payload_type 不能为空",
		}
	}
	if compiled == nil {
		return EventMessageLookupResult{
			Status: EventLookupNotFound,
			Error:  "当前产品版本尚无已编译的 Protobuf 描述集",
		}
	}

	// 规则 1: 显式携带 proto_file
	if protoFile != "" {
		entries := compiled.EventMessagesByFile[protoFile]
		if len(entries) == 0 {
			return EventMessageLookupResult{
				Status: EventLookupNotFound,
				Error:  fmt.Sprintf("声明的 proto_file (%s) 不存在于当前产品版本的激活描述集中", protoFile),
			}
		}
		isShort := !strings.Contains(typeName, ".")
		var matched []*EventMessageEntry
		for _, e := range entries {
			if e.MessageFullName == typeName || (isShort && e.ShortName == typeName) {
				matched = append(matched, e)
			}
		}
		if len(matched) == 0 {
			return EventMessageLookupResult{
				Status: EventLookupNotFound,
				Error:  fmt.Sprintf("proto_file (%s) 中未找到消息类型 %s", protoFile, typeName),
			}
		}
		if len(matched) == 1 {
			return EventMessageLookupResult{
				Status: EventLookupMatched,
				Entry:  matched[0],
			}
		}
		cands := make([]EventMessageCandidate, 0, len(matched))
		for _, e := range matched {
			cands = append(cands, toEventCandidate(e))
		}
		return EventMessageLookupResult{
			Status:     EventLookupAmbiguous,
			Candidates: cands,
			Error:      fmt.Sprintf("跨来源存在 %d 个同名文件 %s 均定义了 %s，无法唯一定位", len(matched), protoFile, typeName),
		}
	}

	// 规则 2: 未带 proto_file 且为带包前缀全名
	if strings.Contains(typeName, ".") {
		entries := compiled.EventMessagesByFull[typeName]
		if len(entries) == 0 {
			return EventMessageLookupResult{
				Status: EventLookupNotFound,
				Error:  fmt.Sprintf("未在当前产品版本描述集池中找到消息全名 %s", typeName),
			}
		}
		if len(entries) > 1 {
			cands := make([]EventMessageCandidate, 0, len(entries))
			for _, e := range entries {
				cands = append(cands, toEventCandidate(e))
			}
			return EventMessageLookupResult{
				Status:     EventLookupAmbiguous,
				Candidates: cands,
				Error:      fmt.Sprintf("存在 %d 个同名消息 %s，请补充 proto_file 消歧", len(entries), typeName),
			}
		}
		return EventMessageLookupResult{
			Status:  EventLookupMatched,
			Entry:   entries[0],
			Warning: degradedUniqueMatchWarning(compiled, entries[0]),
		}
	}

	// 规则 3: 无包前缀短名（含无 package 的顶层消息）
	if ambEntries := compiled.AmbiguousShortMessages[typeName]; len(ambEntries) > 0 {
		cands := make([]EventMessageCandidate, 0, len(ambEntries))
		for _, e := range ambEntries {
			cands = append(cands, toEventCandidate(e))
		}
		return EventMessageLookupResult{
			Status:     EventLookupAmbiguous,
			Candidates: cands,
			Error:      fmt.Sprintf("短名 %s 在 %d 个定义间存在歧义，请选择完整消息名或补充 proto_file", typeName, len(ambEntries)),
		}
	}
	if uniqueEntry := compiled.ShortMessages[typeName]; uniqueEntry != nil {
		return EventMessageLookupResult{
			Status:  EventLookupMatched,
			Entry:   uniqueEntry,
			Warning: degradedUniqueMatchWarning(compiled, uniqueEntry),
		}
	}
	return EventMessageLookupResult{
		Status: EventLookupNotFound,
		Error:  fmt.Sprintf("未在当前产品版本描述集池中找到短名消息 %s", typeName),
	}
}

// DecodeEventPayload 在当前 Registry 对应的产品版本池中动态解码 Protobuf 事件载荷 (ADR-46 D7.2)
func (r *Registry) DecodeEventPayload(productID uint, typeName, protoFile string, rawData []byte) EventPayloadDecodeResult {
	lookup := r.LookupEventMessageDescriptor(productID, typeName, protoFile)
	rawHex := hex.EncodeToString(rawData)
	if lookup.Status != EventLookupMatched || lookup.Entry == nil || lookup.Entry.Desc == nil {
		return EventPayloadDecodeResult{
			Status:     lookup.Status,
			RawHex:     rawHex,
			Candidates: lookup.Candidates,
			Error:      lookup.Error,
		}
	}

	entry := lookup.Entry
	msg := dynamicpb.NewMessage(entry.Desc)
	if err := proto.Unmarshal(rawData, msg); err != nil {
		sid := entry.SchemaID
		sver := entry.SchemaVersion
		return EventPayloadDecodeResult{
			Status:          "DECODE_ERROR",
			RawHex:          rawHex,
			MessageFullName: entry.MessageFullName,
			ProtoFile:       entry.ProtoFile,
			SchemaID:        &sid,
			SchemaName:      entry.SchemaName,
			SchemaVersion:   &sver,
			Error:           fmt.Sprintf("Protobuf 反序列化失败: %v", err),
		}
	}

	opts := protojson.MarshalOptions{
		UseProtoNames:   true,
		EmitUnpopulated: true,
	}
	jsonBytes, err := opts.Marshal(msg)
	if err != nil {
		sid := entry.SchemaID
		sver := entry.SchemaVersion
		return EventPayloadDecodeResult{
			Status:          "DECODE_ERROR",
			RawHex:          rawHex,
			MessageFullName: entry.MessageFullName,
			ProtoFile:       entry.ProtoFile,
			SchemaID:        &sid,
			SchemaName:      entry.SchemaName,
			SchemaVersion:   &sver,
			Error:           fmt.Sprintf("Protobuf JSON 序列化失败: %v", err),
		}
	}

	sid := entry.SchemaID
	sver := entry.SchemaVersion
	return EventPayloadDecodeResult{
		Status:          "OK",
		JSONBytes:       jsonBytes,
		RawHex:          rawHex,
		MessageFullName: entry.MessageFullName,
		ProtoFile:       entry.ProtoFile,
		SchemaID:        &sid,
		SchemaName:      entry.SchemaName,
		SchemaVersion:   &sver,
	}
}

// DecodeCStructPayload 按 ADR-46 附录 B.1 的声明式 C_STRUCT 布局解码裸结构体，
// 除导入期静态校验外，运行期再次严格校验 len(rawData) 边界防止越界读取 (ADR-46 D7.2)。
func DecodeCStructPayload(structSize int, layout []models.StructField, rawData []byte) (map[string]any, []byte, error) {
	if err := models.ValidateCStructLayout(structSize, layout); err != nil {
		return nil, nil, err
	}
	if len(rawData) < structSize {
		return nil, nil, fmt.Errorf("C_STRUCT 运行期越界: 实际载荷长度 %d 小于声明 struct_size %d", len(rawData), structSize)
	}

	result := make(map[string]any, len(layout))
	for _, f := range layout {
		name := strings.TrimSpace(f.Name)
		ft := strings.TrimSpace(f.Type)
		sz, err := models.CStructFieldByteSize(ft, f.Size)
		if err != nil {
			return nil, nil, err
		}
		if f.Offset < 0 || f.Offset+sz > len(rawData) {
			return nil, nil, fmt.Errorf("C_STRUCT 字段 %q (offset=%d, size=%d) 超出实际载荷长度 %d", name, f.Offset, sz, len(rawData))
		}
		slice := rawData[f.Offset : f.Offset+sz]
		switch ft {
		case "uint8":
			result[name] = uint64(slice[0])
		case "int8":
			result[name] = int64(int8(slice[0]))
		case "uint16_le":
			result[name] = uint64(binary.LittleEndian.Uint16(slice))
		case "int16_le":
			result[name] = int64(int16(binary.LittleEndian.Uint16(slice)))
		case "uint16_be":
			result[name] = uint64(binary.BigEndian.Uint16(slice))
		case "int16_be":
			result[name] = int64(int16(binary.BigEndian.Uint16(slice)))
		case "uint32_le":
			result[name] = uint64(binary.LittleEndian.Uint32(slice))
		case "int32_le":
			result[name] = int64(int32(binary.LittleEndian.Uint32(slice)))
		case "uint32_be":
			result[name] = uint64(binary.BigEndian.Uint32(slice))
		case "int32_be":
			result[name] = int64(int32(binary.BigEndian.Uint32(slice)))
		case "uint64_le":
			result[name] = binary.LittleEndian.Uint64(slice)
		case "int64_le":
			result[name] = int64(binary.LittleEndian.Uint64(slice))
		case "uint64_be":
			result[name] = binary.BigEndian.Uint64(slice)
		case "int64_be":
			result[name] = int64(binary.BigEndian.Uint64(slice))
		case "float32_le":
			v := math.Float32frombits(binary.LittleEndian.Uint32(slice))
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				result[name] = fmt.Sprintf("%v", v)
			} else {
				result[name] = v
			}
		case "float64_le":
			v := math.Float64frombits(binary.LittleEndian.Uint64(slice))
			if math.IsNaN(v) || math.IsInf(v, 0) {
				result[name] = fmt.Sprintf("%v", v)
			} else {
				result[name] = v
			}
		case "bytes":
			result[name] = hex.EncodeToString(slice)
		case "string":
			// 附录 B.1：NUL 终止定长 char[size]，遇首个 \0 截断，无 \0 截断至 size 字节
			end := len(slice)
			for i, b := range slice {
				if b == 0 {
					end = i
					break
				}
			}
			result[name] = string(slice[:end])
		default:
			return nil, nil, fmt.Errorf("不支持的 C_STRUCT 字段类型: %q", ft)
		}
	}

	jsonBytes, err := json.Marshal(result)
	if err != nil {
		return nil, nil, err
	}
	return result, jsonBytes, nil
}
