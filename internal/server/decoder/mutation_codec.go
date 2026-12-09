package decoder

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"code-contract/models"
	"code-contract/pkg/crosrpc"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

// FieldValidationError 字段级强约束校验错误 (ADR-39 §4.2)
type FieldValidationError struct {
	FieldPath string `json:"field_path"`
	Code      string `json:"code"` // UNKNOWN_FIELD | TYPE_MISMATCH | OUT_OF_RANGE | INVALID_ENUM | INVALID_BYTES | ONEOF_CONFLICT | REQUIRED_MISSING | INVALID_JSON
	Message   string `json:"message"`
}

// SchemaValidationError 聚合字段级强约束校验失败错误
type SchemaValidationError struct {
	FieldErrors []FieldValidationError
	Cause       error
}

func (e *SchemaValidationError) Error() string {
	if len(e.FieldErrors) > 0 {
		first := e.FieldErrors[0]
		return fmt.Sprintf("Protobuf Schema 校验失败 [%s] (%s): %s", first.FieldPath, first.Code, first.Message)
	}
	if e.Cause != nil {
		return fmt.Sprintf("Protobuf Schema 校验失败: %v", e.Cause)
	}
	return "Protobuf Schema 校验失败"
}

func (e *SchemaValidationError) Unwrap() error {
	return e.Cause
}

// GetOperationSchemaTreeByMethodForProduct 按 (serviceName, operation) 经 ADR-34 规则反查操作字典树
func (r *Registry) GetOperationSchemaTreeByMethodForProduct(productID uint, serviceName, operation string) (*OperationSchemaTreeDTO, *CompiledOperation, error) {
	if r == nil {
		return nil, nil, ErrSchemaNotFound
	}
	op := r.LookupOperationForProduct(productID, strings.TrimSpace(serviceName), strings.TrimSpace(operation))
	if op == nil {
		return nil, nil, ErrSchemaNotFound
	}

	if r.db != nil && op.OperationID > 0 {
		if tree, err := r.GetOperationSchemaTree(op.OperationID); err == nil && tree != nil {
			return tree, op, nil
		}
	}

	opIgnores := append([]string{}, op.DiffIgnorePaths...)
	inheritedIgnores := append([]string{}, op.ServiceIgnorePaths...)
	allIgnores := append(append([]string{}, opIgnores...), inheritedIgnores...)

	svcName := op.ContractServiceName
	if svcName == "" {
		svcName = op.ServiceName
	}

	dto := &OperationSchemaTreeDTO{
		OperationID:          fmt.Sprintf("%d", op.OperationID),
		OperationIDSnake:     fmt.Sprintf("%d", op.OperationID),
		ServiceName:          svcName,
		ServiceNameSnake:     svcName,
		Operation:            op.Operation,
		ProtoFile:            op.ProtoFile,
		ProtoFileSnake:       op.ProtoFile,
		ClientStreaming:      op.ClientStreaming,
		ServerStreaming:      op.ServerStreaming,
		DiffIgnorePaths:      opIgnores,
		DiffIgnoreSnake:      opIgnores,
		InheritedIgnorePaths: inheritedIgnores,
		InheritedIgnoreSnake: inheritedIgnores,
	}

	if op.ReqDesc != nil {
		fields := ExtractMessageFieldTreeWithIgnores(op.ReqDesc, allIgnores)
		subTree := &MessageSubTreeDTO{
			FullName: string(op.ReqDesc.FullName()),
			Fields:   fields,
		}
		dto.ReqMessage = subTree
		dto.ReqMessageSnake = subTree
	}
	if op.RspDesc != nil {
		fields := ExtractMessageFieldTreeWithIgnores(op.RspDesc, allIgnores)
		subTree := &MessageSubTreeDTO{
			FullName: string(op.RspDesc.FullName()),
			Fields:   fields,
		}
		dto.RspMessage = subTree
		dto.RspMessageSnake = subTree
	}

	return dto, op, nil
}

// DecodePayloadWithUnknownCheckForProduct 解码载荷并检测是否存在当前 .pb 未定义的未知字段 (ADR-39 D2)
func (r *Registry) DecodePayloadWithUnknownCheckForProduct(productID uint, serviceName, operation string, msgType uint8, payload []byte) (DecodeResult, bool) {
	if r == nil {
		return DecodeResult{
			DecodeStatus: DecodeStatusNoSchemaRawHex,
			RawHex:       hex.EncodeToString(payload),
		}, false
	}
	op := r.LookupOperationForProduct(productID, serviceName, operation)
	if op == nil {
		return DecodeResult{
			DecodeStatus: DecodeStatusNoSchemaRawHex,
			RawHex:       hex.EncodeToString(payload),
		}, false
	}

	var desc protoreflect.MessageDescriptor
	switch msgType {
	case crosrpc.MsgTypeReq:
		desc = op.ReqDesc
	case crosrpc.MsgTypeRsp, crosrpc.MsgTypeRspSeg:
		desc = op.RspDesc
	default:
		if op.ReqDesc != nil {
			desc = op.ReqDesc
		} else {
			desc = op.RspDesc
		}
	}
	if desc == nil {
		return DecodeResult{
			DecodeStatus:  DecodeStatusNoSchemaRawHex,
			SchemaID:      &op.SchemaID,
			SchemaVersion: &op.SchemaVersion,
			SchemaName:    op.SchemaName,
			RawHex:        hex.EncodeToString(payload),
		}, false
	}

	msg := dynamicpb.NewMessage(desc)
	if err := proto.Unmarshal(payload, msg); err != nil {
		return DecodeResult{
			DecodeStatus:    DecodeStatusDecodeErrRawHex,
			SchemaID:        &op.SchemaID,
			SchemaVersion:   &op.SchemaVersion,
			SchemaName:      op.SchemaName,
			MessageFullName: string(desc.FullName()),
			RawHex:          hex.EncodeToString(payload),
		}, false
	}

	hasUnknown := len(msg.GetUnknown()) > 0
	opts := protojson.MarshalOptions{
		UseProtoNames:   true,
		EmitUnpopulated: false,
	}
	jsonBytes, err := opts.Marshal(msg)
	if err != nil {
		return DecodeResult{
			DecodeStatus:    DecodeStatusDecodeErrRawHex,
			SchemaID:        &op.SchemaID,
			SchemaVersion:   &op.SchemaVersion,
			SchemaName:      op.SchemaName,
			MessageFullName: string(desc.FullName()),
			RawHex:          hex.EncodeToString(payload),
		}, hasUnknown
	}

	return DecodeResult{
		DecodeStatus:    DecodeStatusDecodedJSON,
		SchemaID:        &op.SchemaID,
		SchemaVersion:   &op.SchemaVersion,
		SchemaName:      op.SchemaName,
		MessageFullName: string(desc.FullName()),
		JSONBytes:       jsonBytes,
	}, hasUnknown
}

// EncodeJSONToProtoPayloadForProduct 按 product_id 将规范 JSON 严格编码为 Protobuf 二进制载荷 (ADR-39 D2)
func (r *Registry) EncodeJSONToProtoPayloadForProduct(productID uint, serviceName, operation string, msgType uint8, rawJSON []byte) ([]byte, []FieldValidationError, error) {
	if r == nil {
		return nil, nil, ErrSchemaNotFound
	}
	op := r.LookupOperationForProduct(productID, serviceName, operation)
	if op == nil {
		return nil, nil, ErrSchemaNotFound
	}

	var desc protoreflect.MessageDescriptor
	if msgType == crosrpc.MsgTypeRsp || msgType == crosrpc.MsgTypeRspSeg {
		desc = op.RspDesc
	} else {
		desc = op.ReqDesc
	}
	if desc == nil {
		return nil, nil, ErrSchemaNotFound
	}

	return EncodeJSONWithMessageDesc(desc, rawJSON)
}

// EncodeJSONWithMessageDesc 依据指定 MessageDescriptor 执行字段级预检 + protojson 严格编码
func EncodeJSONWithMessageDesc(desc protoreflect.MessageDescriptor, rawJSON []byte) ([]byte, []FieldValidationError, error) {
	if desc == nil {
		return nil, nil, ErrSchemaNotFound
	}
	trimmed := bytes.TrimSpace(rawJSON)
	if len(trimmed) == 0 {
		trimmed = []byte("{}")
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var parsedObj map[string]any
	if err := dec.Decode(&parsedObj); err != nil {
		fe := []FieldValidationError{{
			FieldPath: "$",
			Code:      "INVALID_JSON",
			Message:   fmt.Sprintf("JSON 格式非法: %v", err),
		}}
		return nil, fe, &SchemaValidationError{FieldErrors: fe, Cause: err}
	}
	if parsedObj == nil {
		parsedObj = map[string]any{}
	}

	var fieldErrs []FieldValidationError
	validateMessageMapAgainstDesc(desc, parsedObj, "", &fieldErrs)
	if len(fieldErrs) > 0 {
		return nil, fieldErrs, &SchemaValidationError{
			FieldErrors: fieldErrs,
			Cause:       errors.New(fieldErrs[0].Message),
		}
	}

	msg := dynamicpb.NewMessage(desc)
	unmarshalOpts := protojson.UnmarshalOptions{
		DiscardUnknown: false,
		AllowPartial:   false,
	}
	if err := unmarshalOpts.Unmarshal(trimmed, msg); err != nil {
		fe := []FieldValidationError{{
			FieldPath: "$",
			Code:      "TYPE_MISMATCH",
			Message:   err.Error(),
		}}
		return nil, fe, &SchemaValidationError{FieldErrors: fe, Cause: err}
	}

	outBytes, err := proto.MarshalOptions{Deterministic: true}.Marshal(msg)
	if err != nil {
		fe := []FieldValidationError{{
			FieldPath: "$",
			Code:      "REQUIRED_MISSING",
			Message:   err.Error(),
		}}
		return nil, fe, &SchemaValidationError{FieldErrors: fe, Cause: err}
	}
	return outBytes, nil, nil
}

func joinFieldPath(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "." + name
}

func validateMessageMapAgainstDesc(desc protoreflect.MessageDescriptor, obj map[string]any, prefix string, errs *[]FieldValidationError) {
	if desc == nil {
		return
	}
	// Well-Known Types 使用 protojson 自身校验规则（如 google.protobuf.Timestamp RFC3339 串等）
	if strings.HasPrefix(string(desc.FullName()), "google.protobuf.") {
		return
	}

	fields := desc.Fields()
	byName := make(map[string]protoreflect.FieldDescriptor, fields.Len())
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		byName[string(fd.Name())] = fd
	}

	// 检查未知字段（按 UseProtoNames: true 仅接受 .proto 原始字段名；若用户误传 camelCase 且不等于原始名，同样按未知字段拦截避免静默丢数）
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	oneofSeen := make(map[string]string)

	for _, k := range keys {
		val := obj[k]
		fd, ok := byName[k]
		if !ok {
			*errs = append(*errs, FieldValidationError{
				FieldPath: joinFieldPath(prefix, k),
				Code:      "UNKNOWN_FIELD",
				Message:   fmt.Sprintf("字段 %q 未在消息 %s 中定义", k, desc.FullName()),
			})
			continue
		}
		path := joinFieldPath(prefix, k)
		if val == nil {
			continue
		}

		// 检查 real oneof 互斥冲突
		if oo := fd.ContainingOneof(); oo != nil && !oo.IsSynthetic() {
			ooName := string(oo.Name())
			if prev, exists := oneofSeen[ooName]; exists {
				*errs = append(*errs, FieldValidationError{
					FieldPath: path,
					Code:      "ONEOF_CONFLICT",
					Message:   fmt.Sprintf("oneof 分组 %q 互斥冲突：不能同时设置 %s 与 %s", ooName, prev, k),
				})
				*errs = append(*errs, FieldValidationError{
					FieldPath: joinFieldPath(prefix, prev),
					Code:      "ONEOF_CONFLICT",
					Message:   fmt.Sprintf("oneof 分组 %q 互斥冲突：不能同时设置 %s 与 %s", ooName, prev, k),
				})
				continue
			}
			oneofSeen[ooName] = k
		}

		if fd.IsMap() {
			mVal, isObj := val.(map[string]any)
			if !isObj {
				*errs = append(*errs, FieldValidationError{
					FieldPath: path,
					Code:      "TYPE_MISMATCH",
					Message:   fmt.Sprintf("字段 %q 期望 JSON 对象表示 map", k),
				})
				continue
			}
			mKeys := make([]string, 0, len(mVal))
			for mk := range mVal {
				mKeys = append(mKeys, mk)
			}
			sort.Strings(mKeys)
			for _, mk := range mKeys {
				entryPath := fmt.Sprintf("%s[%s]", path, mk)
				validateScalarStringKey(fd.MapKey(), mk, entryPath, errs)
				validateFieldValueAgainstDesc(fd.MapValue(), mVal[mk], entryPath, errs)
			}
			continue
		}

		if fd.IsList() {
			arr, isArr := val.([]any)
			if !isArr {
				*errs = append(*errs, FieldValidationError{
					FieldPath: path,
					Code:      "TYPE_MISMATCH",
					Message:   fmt.Sprintf("字段 %q 期望 JSON 数组", k),
				})
				continue
			}
			for idx, elem := range arr {
				elemPath := fmt.Sprintf("%s[%d]", path, idx)
				validateFieldValueAgainstDesc(fd, elem, elemPath, errs)
			}
			continue
		}

		validateFieldValueAgainstDesc(fd, val, path, errs)
	}

	// 检查 proto2 REQUIRED 缺失
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		if fd.Cardinality() == protoreflect.Required {
			v, exists := obj[string(fd.Name())]
			if !exists || v == nil {
				*errs = append(*errs, FieldValidationError{
					FieldPath: joinFieldPath(prefix, string(fd.Name())),
					Code:      "REQUIRED_MISSING",
					Message:   fmt.Sprintf("proto2 必填字段 %q 缺失", fd.Name()),
				})
			}
		}
	}
}

func validateScalarStringKey(keyFd protoreflect.FieldDescriptor, keyStr, path string, errs *[]FieldValidationError) {
	if keyFd == nil {
		return
	}
	switch keyFd.Kind() {
	case protoreflect.StringKind:
		return
	case protoreflect.BoolKind:
		if keyStr != "true" && keyStr != "false" {
			*errs = append(*errs, FieldValidationError{FieldPath: path, Code: "TYPE_MISMATCH", Message: "map 布尔键仅支持 \"true\" 或 \"false\""})
		}
	default:
		validateFieldValueAgainstDesc(keyFd, keyStr, path, errs)
	}
}

func validateFieldValueAgainstDesc(fd protoreflect.FieldDescriptor, val any, path string, errs *[]FieldValidationError) {
	if fd == nil {
		return
	}
	if val == nil {
		*errs = append(*errs, FieldValidationError{
			FieldPath: path,
			Code:      "TYPE_MISMATCH",
			Message:   "列表或映射元素不能为 null",
		})
		return
	}

	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		if fd.Message() != nil && strings.HasPrefix(string(fd.Message().FullName()), "google.protobuf.") {
			return
		}
		subMap, ok := val.(map[string]any)
		if !ok {
			*errs = append(*errs, FieldValidationError{
				FieldPath: path,
				Code:      "TYPE_MISMATCH",
				Message:   fmt.Sprintf("字段 %q 期望嵌套对象", fd.Name()),
			})
			return
		}
		validateMessageMapAgainstDesc(fd.Message(), subMap, path, errs)

	case protoreflect.BoolKind:
		if _, ok := val.(bool); !ok {
			*errs = append(*errs, FieldValidationError{
				FieldPath: path,
				Code:      "TYPE_MISMATCH",
				Message:   "期望布尔类型 (true/false)",
			})
		}

	case protoreflect.StringKind:
		if _, ok := val.(string); !ok {
			*errs = append(*errs, FieldValidationError{
				FieldPath: path,
				Code:      "TYPE_MISMATCH",
				Message:   "期望字符串类型",
			})
		}

	case protoreflect.BytesKind:
		s, ok := val.(string)
		if !ok {
			*errs = append(*errs, FieldValidationError{
				FieldPath: path,
				Code:      "INVALID_BYTES",
				Message:   "bytes 字段期望 Base64 字符串",
			})
			return
		}
		if _, err := base64.StdEncoding.DecodeString(s); err != nil {
			if _, urlErr := base64.RawStdEncoding.DecodeString(s); urlErr != nil {
				*errs = append(*errs, FieldValidationError{
					FieldPath: path,
					Code:      "INVALID_BYTES",
					Message:   fmt.Sprintf("无效的 Base64 编码: %v", err),
				})
			}
		}

	case protoreflect.EnumKind:
		ed := fd.Enum()
		switch v := val.(type) {
		case string:
			if ed != nil && ed.Values().ByName(protoreflect.Name(v)) == nil {
				if num, err := strconv.ParseInt(v, 10, 32); err != nil || ed.Values().ByNumber(protoreflect.EnumNumber(num)) == nil {
					*errs = append(*errs, FieldValidationError{
						FieldPath: path,
						Code:      "INVALID_ENUM",
						Message:   fmt.Sprintf("非法枚举值 %q", v),
					})
				}
			}
		case json.Number:
			n, err := strconv.ParseInt(v.String(), 10, 32)
			if err != nil {
				*errs = append(*errs, FieldValidationError{
					FieldPath: path,
					Code:      "INVALID_ENUM",
					Message:   fmt.Sprintf("非法枚举数值 %q", v.String()),
				})
				return
			}
			if ed != nil && ed.Values().ByNumber(protoreflect.EnumNumber(n)) == nil {
				*errs = append(*errs, FieldValidationError{
					FieldPath: path,
					Code:      "INVALID_ENUM",
					Message:   fmt.Sprintf("枚举 %s 中不存在数值 %d", ed.FullName(), n),
				})
			}
		default:
			*errs = append(*errs, FieldValidationError{
				FieldPath: path,
				Code:      "INVALID_ENUM",
				Message:   "枚举字段期望枚举名称字符串或合法整数",
			})
		}

	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		validateSignedInt(val, math.MinInt32, math.MaxInt32, path, errs)

	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		validateUnsignedInt(val, math.MaxUint32, path, errs)

	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		validateSignedInt(val, math.MinInt64, math.MaxInt64, path, errs)

	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		validateUnsignedInt(val, math.MaxUint64, path, errs)

	case protoreflect.FloatKind, protoreflect.DoubleKind:
		switch v := val.(type) {
		case json.Number:
			if _, err := strconv.ParseFloat(v.String(), 64); err != nil {
				*errs = append(*errs, FieldValidationError{FieldPath: path, Code: "TYPE_MISMATCH", Message: "期望合法浮点数"})
			}
		case string:
			if v != "NaN" && v != "Infinity" && v != "-Infinity" {
				if _, err := strconv.ParseFloat(v, 64); err != nil {
					*errs = append(*errs, FieldValidationError{FieldPath: path, Code: "TYPE_MISMATCH", Message: "期望合法浮点数"})
				}
			}
		default:
			*errs = append(*errs, FieldValidationError{FieldPath: path, Code: "TYPE_MISMATCH", Message: "期望浮点数类型"})
		}
	}
}

func validateSignedInt(val any, minVal, maxVal int64, path string, errs *[]FieldValidationError) {
	var str string
	switch v := val.(type) {
	case json.Number:
		str = v.String()
	case string:
		str = strings.TrimSpace(v)
	default:
		*errs = append(*errs, FieldValidationError{FieldPath: path, Code: "TYPE_MISMATCH", Message: "期望整数值或整数字符串"})
		return
	}
	parsed, err := strconv.ParseInt(str, 10, 64)
	if err != nil {
		if numErr, ok := err.(*strconv.NumError); ok && errors.Is(numErr.Err, strconv.ErrRange) {
			*errs = append(*errs, FieldValidationError{FieldPath: path, Code: "OUT_OF_RANGE", Message: fmt.Sprintf("整数 %q 超出范围 [%d, %d]", str, minVal, maxVal)})
			return
		}
		*errs = append(*errs, FieldValidationError{FieldPath: path, Code: "TYPE_MISMATCH", Message: fmt.Sprintf("非法的整数格式 %q", str)})
		return
	}
	if parsed < minVal || parsed > maxVal {
		*errs = append(*errs, FieldValidationError{FieldPath: path, Code: "OUT_OF_RANGE", Message: fmt.Sprintf("整数 %d 超出范围 [%d, %d]", parsed, minVal, maxVal)})
	}
}

func validateUnsignedInt(val any, maxVal uint64, path string, errs *[]FieldValidationError) {
	var str string
	switch v := val.(type) {
	case json.Number:
		str = v.String()
	case string:
		str = strings.TrimSpace(v)
	default:
		*errs = append(*errs, FieldValidationError{FieldPath: path, Code: "TYPE_MISMATCH", Message: "期望无符号整数值或字符串"})
		return
	}
	if strings.HasPrefix(str, "-") {
		*errs = append(*errs, FieldValidationError{FieldPath: path, Code: "OUT_OF_RANGE", Message: fmt.Sprintf("无符号整数不允许负数 %q", str)})
		return
	}
	parsed, err := strconv.ParseUint(str, 10, 64)
	if err != nil {
		if numErr, ok := err.(*strconv.NumError); ok && errors.Is(numErr.Err, strconv.ErrRange) {
			*errs = append(*errs, FieldValidationError{FieldPath: path, Code: "OUT_OF_RANGE", Message: fmt.Sprintf("无符号整数 %q 超出范围 [0, %d]", str, maxVal)})
			return
		}
		*errs = append(*errs, FieldValidationError{FieldPath: path, Code: "TYPE_MISMATCH", Message: fmt.Sprintf("非法的无符号整数格式 %q", str)})
		return
	}
	if parsed > maxVal {
		*errs = append(*errs, FieldValidationError{FieldPath: path, Code: "OUT_OF_RANGE", Message: fmt.Sprintf("无符号整数 %d 超出范围 [0, %d]", parsed, maxVal)})
	}
}

// ComputeMutationPatches 对比基线 JSON 与变异 JSON，生成结构化变更摘要 (ADR-39 D1)
func ComputeMutationPatches(baseJSON, mutatedJSON []byte) []models.MutationPatch {
	baseObj := parseJSONObjectSafe(baseJSON)
	mutObj := parseJSONObjectSafe(mutatedJSON)
	var patches []models.MutationPatch
	diffJSONMap("", baseObj, mutObj, &patches)
	if patches == nil {
		return []models.MutationPatch{}
	}
	return patches
}

func parseJSONObjectSafe(raw []byte) map[string]any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return map[string]any{}
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}

func diffJSONMap(prefix string, base, mut map[string]any, out *[]models.MutationPatch) {
	keySet := make(map[string]bool, len(base)+len(mut))
	for k := range base {
		keySet[k] = true
	}
	for k := range mut {
		keySet[k] = true
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		path := joinFieldPath(prefix, k)
		bv, bOk := base[k]
		mv, mOk := mut[k]
		if !bOk && mOk {
			*out = append(*out, models.MutationPatch{
				TargetScope: "REQ",
				FieldPath:   path,
				Action:      "SET",
				NewValue:    mv,
			})
			continue
		}
		if bOk && !mOk {
			*out = append(*out, models.MutationPatch{
				TargetScope: "REQ",
				FieldPath:   path,
				Action:      "CLEAR",
				OldValue:    bv,
			})
			continue
		}
		diffJSONValue(path, bv, mv, out)
	}
}

func diffJSONValue(path string, bv, mv any, out *[]models.MutationPatch) {
	bMap, bIsMap := bv.(map[string]any)
	mMap, mIsMap := mv.(map[string]any)
	if bIsMap && mIsMap {
		diffJSONMap(path, bMap, mMap, out)
		return
	}

	bArr, bIsArr := bv.([]any)
	mArr, mIsArr := mv.([]any)
	if bIsArr && mIsArr {
		maxLen := len(bArr)
		if len(mArr) > maxLen {
			maxLen = len(mArr)
		}
		for i := 0; i < maxLen; i++ {
			elemPath := fmt.Sprintf("%s[%d]", path, i)
			if i >= len(bArr) {
				*out = append(*out, models.MutationPatch{
					TargetScope: "REQ",
					FieldPath:   elemPath,
					Action:      "ADD_ITEM",
					NewValue:    mArr[i],
				})
				continue
			}
			if i >= len(mArr) {
				*out = append(*out, models.MutationPatch{
					TargetScope: "REQ",
					FieldPath:   elemPath,
					Action:      "REMOVE_ITEM",
					OldValue:    bArr[i],
				})
				continue
			}
			diffJSONValue(elemPath, bArr[i], mArr[i], out)
		}
		return
	}

	if !reflect.DeepEqual(normalizePatchScalar(bv), normalizePatchScalar(mv)) {
		*out = append(*out, models.MutationPatch{
			TargetScope: "REQ",
			FieldPath:   path,
			Action:      "SET",
			OldValue:    bv,
			NewValue:    mv,
		})
	}
}

func normalizePatchScalar(v any) any {
	if num, ok := v.(json.Number); ok {
		return num.String()
	}
	return v
}

// DetectSchemaDriftedPaths 比对既有 REQ 变异路径与最新 Schema 树，返回已不存在的路径 (ADR-39 D7)
func DetectSchemaDriftedPaths(tree *OperationSchemaTreeDTO, patches []models.MutationPatch) []string {
	if tree == nil || tree.ReqMessage == nil || len(patches) == 0 {
		return nil
	}
	validPaths := make(map[string]bool)
	var collect func(nodes []ProtoFieldNodeDTO)
	collect = func(nodes []ProtoFieldNodeDTO) {
		for _, n := range nodes {
			norm := strings.ReplaceAll(n.FieldPath, "[*]", "")
			validPaths[norm] = true
			validPaths[n.FieldPath] = true
			if len(n.Children) > 0 {
				collect(n.Children)
			}
		}
	}
	collect(tree.ReqMessage.Fields)

	seen := make(map[string]bool)
	var drifted []string
	for _, p := range patches {
		if p.TargetScope != "" && p.TargetScope != "REQ" {
			continue
		}
		norm := normalizeIndexedPath(p.FieldPath)
		if norm == "" {
			continue
		}
		if !validPaths[norm] && !validPaths[norm+"[*]"] && !seen[p.FieldPath] {
			seen[p.FieldPath] = true
			drifted = append(drifted, p.FieldPath)
		}
	}
	return drifted
}

func normalizeIndexedPath(path string) string {
	var b strings.Builder
	inBracket := false
	for i := 0; i < len(path); i++ {
		ch := path[i]
		if ch == '[' {
			inBracket = true
			continue
		}
		if ch == ']' {
			inBracket = false
			continue
		}
		if !inBracket {
			b.WriteByte(ch)
		}
	}
	return b.String()
}
