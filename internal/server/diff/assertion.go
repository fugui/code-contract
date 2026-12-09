package diff

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"code-contract/internal/server/decoder"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

// ValidateAssertionRules 校验 ASSERTION_ONLY 模式下声明式规则列表与 Output Schema 兼容性 (ADR-39 D3)
func ValidateAssertionRules(dec *decoder.Registry, productID uint, serviceName, operation string, rules []models.AssertionRule) error {
	if len(rules) == 0 {
		return &MutationValidationError{
			Code:    ErrCodeSchemaValidationFailed,
			Message: "ASSERTION_ONLY 模式至少需要 1 条业务断言规则",
		}
	}
	if dec == nil {
		return &MutationValidationError{
			Code:    ErrCodeSchemaNotFound,
			Message: "Schema 解码注册表未就绪",
		}
	}
	op := dec.LookupOperationForProduct(productID, strings.TrimSpace(serviceName), strings.TrimSpace(operation))
	if op == nil || op.RspDesc == nil {
		return &MutationValidationError{
			Code:    ErrCodeSchemaNotFound,
			Message: fmt.Sprintf("未找到方法 [%s.%s] 的响应 Output Schema，无法配置断言规则", serviceName, operation),
		}
	}

	for idx, rule := range rules {
		target := strings.ToUpper(strings.TrimSpace(rule.Target))
		operator := strings.ToUpper(strings.TrimSpace(rule.Operator))

		switch target {
		case "STATUS_CODE":
			if !isOperatorInSet(operator, "EQ", "NE", "GT", "GTE", "LT", "LTE", "IN") {
				return &MutationValidationError{
					Code:    ErrCodeSchemaValidationFailed,
					Message: fmt.Sprintf("第 %d 条断言规则 STATUS_CODE 不支持操作符 %q", idx+1, rule.Operator),
				}
			}
			if operator == "IN" {
				arr, ok := toAnySlice(rule.Expected)
				if !ok || len(arr) == 0 {
					return &MutationValidationError{
						Code:    ErrCodeSchemaValidationFailed,
						Message: fmt.Sprintf("第 %d 条断言规则 IN 期望值必须为非空数组", idx+1),
					}
				}
				for _, item := range arr {
					if _, pErr := parseUint64Any(item); pErr != nil {
						return &MutationValidationError{
							Code:    ErrCodeSchemaValidationFailed,
							Message: fmt.Sprintf("第 %d 条断言规则 STATUS_CODE 期望值非法: %v", idx+1, pErr),
						}
					}
				}
			} else if _, pErr := parseUint64Any(rule.Expected); pErr != nil {
				return &MutationValidationError{
					Code:    ErrCodeSchemaValidationFailed,
					Message: fmt.Sprintf("第 %d 条断言规则 STATUS_CODE 期望值非法: %v", idx+1, pErr),
				}
			}

		case "RSP_FIELD":
			path := strings.TrimPrefix(strings.TrimSpace(rule.Path), "rsp.")
			if path == "" {
				return &MutationValidationError{
					Code:    ErrCodeSchemaValidationFailed,
					Message: fmt.Sprintf("第 %d 条断言规则 RSP_FIELD 缺少字段路径", idx+1),
				}
			}
			fd, err := resolveProtoFieldDescriptor(op.RspDesc, path)
			if err != nil {
				return &MutationValidationError{
					Code:    ErrCodeSchemaValidationFailed,
					Message: fmt.Sprintf("第 %d 条断言规则路径 %q 在 Output Schema 中不存在: %v", idx+1, rule.Path, err),
				}
			}
			if err := validateFieldOperatorCompatibility(idx+1, fd, operator, rule.Expected); err != nil {
				return err
			}

		default:
			return &MutationValidationError{
				Code:    ErrCodeSchemaValidationFailed,
				Message: fmt.Sprintf("第 %d 条断言规则 target %q 非法 (仅支持 STATUS_CODE / RSP_FIELD)", idx+1, rule.Target),
			}
		}
	}
	return nil
}

func validateFieldOperatorCompatibility(ruleNo int, fd protoreflect.FieldDescriptor, operator string, expected any) error {
	switch {
	case fd.IsMap():
		if !isOperatorInSet(operator, "LEN_EQ", "LEN_GT", "LEN_LT", "EMPTY", "NOT_EMPTY", "EXISTS", "NOT_EXISTS") {
			return &MutationValidationError{
				Code:    ErrCodeSchemaValidationFailed,
				Message: fmt.Sprintf("第 %d 条断言规则 MAP 字段 [%s] 不支持操作符 %q", ruleNo, fd.Name(), operator),
			}
		}
		if isOperatorInSet(operator, "LEN_EQ", "LEN_GT", "LEN_LT") {
			if _, err := parseUint64Any(expected); err != nil {
				return &MutationValidationError{Code: ErrCodeSchemaValidationFailed, Message: fmt.Sprintf("第 %d 条长度比较值非法: %v", ruleNo, err)}
			}
		}
		return nil

	case fd.IsList():
		if !isOperatorInSet(operator, "LEN_EQ", "LEN_GT", "LEN_LT", "EMPTY", "NOT_EMPTY", "CONTAINS", "EXISTS", "NOT_EXISTS") {
			return &MutationValidationError{
				Code:    ErrCodeSchemaValidationFailed,
				Message: fmt.Sprintf("第 %d 条断言规则 REPEATED 字段 [%s] 不支持操作符 %q", ruleNo, fd.Name(), operator),
			}
		}
		if operator == "CONTAINS" && fd.Kind() == protoreflect.MessageKind {
			return &MutationValidationError{
				Code:    ErrCodeSchemaValidationFailed,
				Message: fmt.Sprintf("第 %d 条断言规则 REPEATED MESSAGE [%s] 暂不支持 CONTAINS", ruleNo, fd.Name()),
			}
		}
		if isOperatorInSet(operator, "LEN_EQ", "LEN_GT", "LEN_LT") {
			if _, err := parseUint64Any(expected); err != nil {
				return &MutationValidationError{Code: ErrCodeSchemaValidationFailed, Message: fmt.Sprintf("第 %d 条长度比较值非法: %v", ruleNo, err)}
			}
		}
		return nil
	}

	switch fd.Kind() {
	case protoreflect.MessageKind:
		if !isOperatorInSet(operator, "EXISTS", "NOT_EXISTS") {
			return &MutationValidationError{
				Code:    ErrCodeSchemaValidationFailed,
				Message: fmt.Sprintf("第 %d 条断言规则 MESSAGE 字段 [%s] 仅支持 EXISTS / NOT_EXISTS", ruleNo, fd.Name()),
			}
		}
	case protoreflect.BoolKind:
		if !isOperatorInSet(operator, "EQ", "NE", "EXISTS", "NOT_EXISTS") {
			return &MutationValidationError{
				Code:    ErrCodeSchemaValidationFailed,
				Message: fmt.Sprintf("第 %d 条断言规则 BOOL 字段 [%s] 不支持操作符 %q", ruleNo, fd.Name(), operator),
			}
		}
		if isOperatorInSet(operator, "EQ", "NE") {
			if _, err := parseBoolAny(expected); err != nil {
				return &MutationValidationError{Code: ErrCodeSchemaValidationFailed, Message: fmt.Sprintf("第 %d 条 BOOL 期望值非法: %v", ruleNo, err)}
			}
		}
	case protoreflect.EnumKind:
		if !isOperatorInSet(operator, "EQ", "NE", "IN", "EXISTS", "NOT_EXISTS") {
			return &MutationValidationError{
				Code:    ErrCodeSchemaValidationFailed,
				Message: fmt.Sprintf("第 %d 条断言规则 ENUM 字段 [%s] 不支持操作符 %q", ruleNo, fd.Name(), operator),
			}
		}
	case protoreflect.BytesKind:
		if !isOperatorInSet(operator, "LEN_EQ", "LEN_GT", "LEN_LT", "EMPTY", "NOT_EMPTY", "EXISTS", "NOT_EXISTS") {
			return &MutationValidationError{
				Code:    ErrCodeSchemaValidationFailed,
				Message: fmt.Sprintf("第 %d 条断言规则 BYTES 字段 [%s] 不支持操作符 %q", ruleNo, fd.Name(), operator),
			}
		}
		if isOperatorInSet(operator, "LEN_EQ", "LEN_GT", "LEN_LT") {
			if _, err := parseUint64Any(expected); err != nil {
				return &MutationValidationError{Code: ErrCodeSchemaValidationFailed, Message: fmt.Sprintf("第 %d 条长度比较值非法: %v", ruleNo, err)}
			}
		}
	case protoreflect.StringKind:
		if !isOperatorInSet(operator, "EQ", "NE", "CONTAINS", "NOT_CONTAINS", "PREFIX", "REGEX", "IN", "EMPTY", "NOT_EMPTY", "EXISTS", "NOT_EXISTS") {
			return &MutationValidationError{
				Code:    ErrCodeSchemaValidationFailed,
				Message: fmt.Sprintf("第 %d 条断言规则 STRING 字段 [%s] 不支持操作符 %q", ruleNo, fd.Name(), operator),
			}
		}
		if operator == "REGEX" {
			pat := fmt.Sprint(expected)
			if _, err := regexp.Compile(pat); err != nil {
				return &MutationValidationError{Code: ErrCodeSchemaValidationFailed, Message: fmt.Sprintf("第 %d 条正则表达式 %q 非法: %v", ruleNo, pat, err)}
			}
		}
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		if !isOperatorInSet(operator, "EQ", "NE", "GT", "GTE", "LT", "LTE", "IN", "EXISTS", "NOT_EXISTS") {
			return &MutationValidationError{
				Code:    ErrCodeSchemaValidationFailed,
				Message: fmt.Sprintf("第 %d 条断言规则有符号整型字段 [%s] 不支持操作符 %q", ruleNo, fd.Name(), operator),
			}
		}
		if err := validateNumericExpectation(ruleNo, operator, expected, true, false); err != nil {
			return err
		}
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		if !isOperatorInSet(operator, "EQ", "NE", "GT", "GTE", "LT", "LTE", "IN", "EXISTS", "NOT_EXISTS") {
			return &MutationValidationError{
				Code:    ErrCodeSchemaValidationFailed,
				Message: fmt.Sprintf("第 %d 条断言规则无符号整型字段 [%s] 不支持操作符 %q", ruleNo, fd.Name(), operator),
			}
		}
		if err := validateNumericExpectation(ruleNo, operator, expected, false, false); err != nil {
			return err
		}
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		if !isOperatorInSet(operator, "EQ", "NE", "GT", "GTE", "LT", "LTE", "IN", "EXISTS", "NOT_EXISTS") {
			return &MutationValidationError{
				Code:    ErrCodeSchemaValidationFailed,
				Message: fmt.Sprintf("第 %d 条断言规则浮点字段 [%s] 不支持操作符 %q", ruleNo, fd.Name(), operator),
			}
		}
		if err := validateNumericExpectation(ruleNo, operator, expected, false, true); err != nil {
			return err
		}
	default:
		return &MutationValidationError{Code: ErrCodeSchemaValidationFailed, Message: fmt.Sprintf("不支持的字段类型 %s", fd.Kind())}
	}
	return nil
}

func validateNumericExpectation(ruleNo int, operator string, expected any, signed, isFloat bool) error {
	if isOperatorInSet(operator, "EXISTS", "NOT_EXISTS") {
		return nil
	}
	checkOne := func(v any) error {
		if isFloat {
			_, err := parseFloat64Any(v)
			return err
		}
		if signed {
			_, err := parseInt64Any(v)
			return err
		}
		_, err := parseUint64Any(v)
		return err
	}
	if operator == "IN" {
		arr, ok := toAnySlice(expected)
		if !ok || len(arr) == 0 {
			return &MutationValidationError{Code: ErrCodeSchemaValidationFailed, Message: fmt.Sprintf("第 %d 条 IN 期望值必须为非空数组", ruleNo)}
		}
		for _, item := range arr {
			if err := checkOne(item); err != nil {
				return &MutationValidationError{Code: ErrCodeSchemaValidationFailed, Message: fmt.Sprintf("第 %d 条期望数值非法: %v", ruleNo, err)}
			}
		}
		return nil
	}
	if err := checkOne(expected); err != nil {
		return &MutationValidationError{Code: ErrCodeSchemaValidationFailed, Message: fmt.Sprintf("第 %d 条期望数值非法: %v", ruleNo, err)}
	}
	return nil
}

// EvaluateAssertionRules 执行 Rule #0 (内置不可移除 Schema 解码底线) 与全量声明式断言矩阵评估 (ADR-39 D3)
func EvaluateAssertionRules(
	dec *decoder.Registry,
	productID uint,
	serviceName, operation string,
	rawActualPacket []byte,
	rules []models.AssertionRule,
) (bool, []models.AssertionEvalResult, string) {
	results := make([]models.AssertionEvalResult, 0, len(rules)+1)

	// Rule #0 检查 1: 应答帧非空且通过 CROS RPC 协议解码
	if len(rawActualPacket) < crosrpc.CommHeadLen {
		res0 := models.AssertionEvalResult{
			RuleIndex: 0,
			Target:    "SCHEMA",
			Operator:  "SCHEMA_VALID",
			Passed:    false,
			Reason:    "实际应答报文为空或不足 CROS 最小帧头长度",
		}
		results = append(results, res0)
		return false, results, res0.Reason
	}

	var mergedPayload []byte
	var actualStatus uint64
	var parseErr error
	frames, splitErr := crosrpc.SplitFrames(rawActualPacket)
	if splitErr == nil && len(frames) > 0 {
		for _, fr := range frames {
			parsed, err := crosrpc.ParsePacket(fr)
			if err != nil || parsed == nil || parsed.IsTruncated {
				parseErr = fmt.Errorf("应答分片帧解析失败: %v", err)
				break
			}
			if parsed.Rsp != nil {
				actualStatus = parsed.Rsp.StatusCode
			}
			if len(fr) > parsed.PayloadOffset {
				mergedPayload = append(mergedPayload, fr[parsed.PayloadOffset:]...)
			}
		}
	} else {
		parsed, err := crosrpc.ParsePacket(rawActualPacket)
		if err != nil || parsed == nil || parsed.IsTruncated {
			parseErr = fmt.Errorf("应答帧解析失败: %v", err)
		} else {
			if parsed.Rsp != nil {
				actualStatus = parsed.Rsp.StatusCode
			}
			if len(rawActualPacket) > parsed.PayloadOffset {
				mergedPayload = rawActualPacket[parsed.PayloadOffset:]
			}
		}
	}
	if parseErr != nil {
		res0 := models.AssertionEvalResult{
			RuleIndex: 0,
			Target:    "SCHEMA",
			Operator:  "SCHEMA_VALID",
			Passed:    false,
			Reason:    parseErr.Error(),
		}
		results = append(results, res0)
		return false, results, res0.Reason
	}

	// Rule #0 检查 2: 合并后的二进制载荷通过 op.RspDesc 反序列化
	if dec == nil {
		res0 := models.AssertionEvalResult{
			RuleIndex: 0,
			Target:    "SCHEMA",
			Operator:  "SCHEMA_VALID",
			Passed:    false,
			Reason:    "Schema 注册表未就绪，无法验证 Output Schema",
		}
		results = append(results, res0)
		return false, results, res0.Reason
	}
	op := dec.LookupOperationForProduct(productID, strings.TrimSpace(serviceName), strings.TrimSpace(operation))
	if op == nil || op.RspDesc == nil {
		res0 := models.AssertionEvalResult{
			RuleIndex: 0,
			Target:    "SCHEMA",
			Operator:  "SCHEMA_VALID",
			Passed:    false,
			Reason:    fmt.Sprintf("未找到 [%s.%s] 生效 Output Schema", serviceName, operation),
		}
		results = append(results, res0)
		return false, results, res0.Reason
	}
	rspMsg := dynamicpb.NewMessage(op.RspDesc)
	if uErr := proto.Unmarshal(mergedPayload, rspMsg); uErr != nil {
		res0 := models.AssertionEvalResult{
			RuleIndex: 0,
			Target:    "SCHEMA",
			Operator:  "SCHEMA_VALID",
			Passed:    false,
			Reason:    fmt.Sprintf("应答 Protobuf 载荷反序列化失败: %v", uErr),
		}
		results = append(results, res0)
		return false, results, res0.Reason
	}
	results = append(results, models.AssertionEvalResult{
		RuleIndex: 0,
		Target:    "SCHEMA",
		Operator:  "SCHEMA_VALID",
		Passed:    true,
		Reason:    "Rule #0 通过: CROS 帧与 Protobuf Output Schema 反序列化合法",
	})

	allPassed := true
	firstFailReason := ""
	for i, rule := range rules {
		ev := evaluateSingleAssertionRule(i+1, rule, actualStatus, rspMsg)
		if !ev.Passed {
			allPassed = false
			if firstFailReason == "" {
				firstFailReason = ev.Reason
			}
		}
		results = append(results, ev)
	}
	return allPassed, results, firstFailReason
}

func evaluateSingleAssertionRule(
	ruleIdx int,
	rule models.AssertionRule,
	actualStatus uint64,
	rspMsg *dynamicpb.Message,
) models.AssertionEvalResult {
	target := strings.ToUpper(strings.TrimSpace(rule.Target))
	opName := strings.ToUpper(strings.TrimSpace(rule.Operator))
	res := models.AssertionEvalResult{
		RuleIndex: ruleIdx,
		Target:    target,
		Path:      rule.Path,
		Operator:  opName,
		Expected:  rule.Expected,
	}

	if target == "STATUS_CODE" {
		res.Actual = strconv.FormatUint(actualStatus, 10)
		passed, reason := compareUint64(actualStatus, opName, rule.Expected)
		res.Passed = passed
		res.Reason = reason
		return res
	}

	normPath := strings.TrimPrefix(strings.TrimSpace(rule.Path), "rsp.")
	fd, val, hasField, resolveErr := extractProtoFieldValue(rspMsg, normPath)
	if resolveErr != nil {
		res.Passed = false
		res.Reason = fmt.Sprintf("提取响应字段 %q 失败: %v", rule.Path, resolveErr)
		return res
	}

	if opName == "EXISTS" {
		res.Actual = hasField
		res.Passed = hasField
		if !res.Passed {
			res.Reason = fmt.Sprintf("字段 %s 未显式设置或为空", rule.Path)
		}
		return res
	}
	if opName == "NOT_EXISTS" {
		res.Actual = hasField
		res.Passed = !hasField
		if !res.Passed {
			res.Reason = fmt.Sprintf("字段 %s 期望不存在，但实际已设置", rule.Path)
		}
		return res
	}

	switch {
	case fd.IsMap():
		mLen := val.Map().Len()
		res.Actual = mLen
		passed, reason := evaluateCollectionOperator(mLen, opName, rule.Expected, nil)
		res.Passed = passed
		res.Reason = reason
		return res

	case fd.IsList():
		listVal := val.List()
		res.Actual = listVal.Len()
		if opName == "CONTAINS" {
			passed, reason := evaluateListContains(fd, listVal, rule.Expected)
			res.Passed = passed
			res.Reason = reason
			return res
		}
		passed, reason := evaluateCollectionOperator(listVal.Len(), opName, rule.Expected, nil)
		res.Passed = passed
		res.Reason = reason
		return res
	}

	switch fd.Kind() {
	case protoreflect.MessageKind:
		res.Passed = false
		res.Reason = fmt.Sprintf("MESSAGE 字段 [%s] 不支持操作符 %s", rule.Path, opName)
	case protoreflect.BoolKind:
		b := val.Bool()
		res.Actual = b
		expB, err := parseBoolAny(rule.Expected)
		if err != nil {
			res.Passed = false
			res.Reason = err.Error()
			return res
		}
		if opName == "EQ" {
			res.Passed = b == expB
		} else if opName == "NE" {
			res.Passed = b != expB
		}
		if !res.Passed {
			res.Reason = fmt.Sprintf("字段 %s 期望 %s %v，实际 %v", rule.Path, opName, expB, b)
		}
	case protoreflect.EnumKind:
		enumNum := val.Enum()
		enumName := string(fd.Enum().Values().ByNumber(enumNum).Name())
		if enumName == "" {
			enumName = strconv.FormatInt(int64(enumNum), 10)
		}
		res.Actual = enumName
		passed, reason := compareEnum(enumNum, enumName, opName, rule.Expected)
		res.Passed = passed
		res.Reason = reason
	case protoreflect.BytesKind:
		b := val.Bytes()
		res.Actual = len(b)
		passed, reason := evaluateCollectionOperator(len(b), opName, rule.Expected, nil)
		res.Passed = passed
		res.Reason = reason
	case protoreflect.StringKind:
		s := val.String()
		res.Actual = s
		passed, reason := compareString(s, opName, rule.Expected)
		res.Passed = passed
		res.Reason = reason
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		n := val.Int()
		res.Actual = strconv.FormatInt(n, 10)
		passed, reason := compareInt64(n, opName, rule.Expected)
		res.Passed = passed
		res.Reason = reason
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		u := val.Uint()
		res.Actual = strconv.FormatUint(u, 10)
		passed, reason := compareUint64(u, opName, rule.Expected)
		res.Passed = passed
		res.Reason = reason
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		f := val.Float()
		res.Actual = f
		passed, reason := compareFloat64(f, opName, rule.Expected)
		res.Passed = passed
		res.Reason = reason
	}
	return res
}

// AnalyzeMutatedMockTraceWarnings 检查派生用例回放的 MockTrace 是否触发兜底匹配并生成告警与 strict Fail-Closed 判定 (ADR-39 D4)
func AnalyzeMutatedMockTraceWarnings(
	originType string,
	strictMockMatch bool,
	trace []agentproto.MockTraceEvent,
) ([]models.MockMatchWarning, bool) {
	if originType != models.GoldenItemOriginMutated && !strictMockMatch {
		return nil, false
	}
	var warnings []models.MockMatchWarning
	hasFallback := false
	for _, ev := range trace {
		switch ev.Tier {
		case "SCOPED_SEQ_HIT":
			hasFallback = true
			warnings = append(warnings, models.MockMatchWarning{
				Code:        "SCOPED_SEQ_FALLBACK_ON_MUTATED",
				ServiceName: ev.ServiceName,
				Operation:   ev.Operation,
				Tier:        ev.Tier,
				Message:     fmt.Sprintf("下游调用 [%s.%s] 未按载荷精确哈希命中，已回退至局部顺序兜底 (SCOPED_SEQ_HIT)", ev.ServiceName, ev.Operation),
			})
		case "GLOBAL_FALLBACK_HIT":
			hasFallback = true
			warnings = append(warnings, models.MockMatchWarning{
				Code:        "GLOBAL_FALLBACK_ON_MUTATED",
				ServiceName: ev.ServiceName,
				Operation:   ev.Operation,
				Tier:        ev.Tier,
				Message:     fmt.Sprintf("下游调用 [%s.%s] 未命中局部 Mock 池，已跨层级回退至全局兜底 (GLOBAL_FALLBACK_HIT)", ev.ServiceName, ev.Operation),
			})
		}
	}
	strictViolated := strictMockMatch && hasFallback
	return warnings, strictViolated
}

func resolveProtoFieldDescriptor(desc protoreflect.MessageDescriptor, path string) (protoreflect.FieldDescriptor, error) {
	parts := strings.Split(strings.TrimSpace(path), ".")
	curDesc := desc
	for i, part := range parts {
		name := stripIndexSuffix(part)
		if name == "" {
			return nil, fmt.Errorf("空字段段 %q", part)
		}
		fd := curDesc.Fields().ByName(protoreflect.Name(name))
		if fd == nil {
			return nil, fmt.Errorf("消息 %s 中不存在字段 %q", curDesc.FullName(), name)
		}
		if i == len(parts)-1 {
			return fd, nil
		}
		if fd.Kind() != protoreflect.MessageKind || fd.IsMap() {
			return nil, fmt.Errorf("字段 %q 不是可扩展子消息，无法继续下钻", part)
		}
		curDesc = fd.Message()
	}
	return nil, errors.New("空路径")
}

func extractProtoFieldValue(msg *dynamicpb.Message, path string) (protoreflect.FieldDescriptor, protoreflect.Value, bool, error) {
	parts := strings.Split(strings.TrimSpace(path), ".")
	var curMsg protoreflect.Message = msg
	for i, part := range parts {
		name, idx, hasIdx, idxErr := parseSegmentIndex(part)
		if idxErr != nil {
			return nil, protoreflect.Value{}, false, idxErr
		}
		fd := curMsg.Descriptor().Fields().ByName(protoreflect.Name(name))
		if fd == nil {
			return nil, protoreflect.Value{}, false, fmt.Errorf("字段 %q 不存在", name)
		}
		has := curMsg.Has(fd)
		val := curMsg.Get(fd)

		if i == len(parts)-1 {
			if hasIdx {
				if !fd.IsList() {
					return fd, protoreflect.Value{}, false, fmt.Errorf("字段 %q 非数组类型，禁止使用下标", name)
				}
				l := val.List()
				if idx < 0 || idx >= l.Len() {
					return fd, protoreflect.Value{}, false, nil
				}
				return fd, l.Get(idx), true, nil
			}
			if fd.IsList() {
				has = val.List().Len() > 0
			} else if fd.IsMap() {
				has = val.Map().Len() > 0
			} else if fd.Cardinality() != protoreflect.Repeated && !fd.HasPresence() && fd.Kind() != protoreflect.MessageKind {
				// proto3 无显式 presence 的标量按 Has() 或 Get 判定：对于 EXISTS 判断，Has(fd) 在非零值时为 true
				has = curMsg.Has(fd)
			}
			return fd, val, has, nil
		}

		if fd.IsList() {
			if !hasIdx {
				return nil, protoreflect.Value{}, false, fmt.Errorf("中间 repeated 字段 %q 必须指定数组下标", name)
			}
			l := val.List()
			if idx < 0 || idx >= l.Len() {
				return fd, protoreflect.Value{}, false, nil
			}
			curMsg = l.Get(idx).Message()
		} else {
			if !has {
				return fd, protoreflect.Value{}, false, nil
			}
			curMsg = val.Message()
		}
	}
	return nil, protoreflect.Value{}, false, errors.New("空路径")
}

func stripIndexSuffix(seg string) string {
	if idx := strings.IndexByte(seg, '['); idx >= 0 {
		return seg[:idx]
	}
	return seg
}

func parseSegmentIndex(seg string) (string, int, bool, error) {
	open := strings.IndexByte(seg, '[')
	if open < 0 {
		return seg, 0, false, nil
	}
	closeIdx := strings.IndexByte(seg, ']')
	if closeIdx <= open {
		return "", 0, false, fmt.Errorf("非法下标语法 %q", seg)
	}
	idxStr := seg[open+1 : closeIdx]
	n, err := strconv.Atoi(idxStr)
	if err != nil || n < 0 {
		return "", 0, false, fmt.Errorf("非法数组下标 %q", idxStr)
	}
	return seg[:open], n, true, nil
}

func isOperatorInSet(op string, allowed ...string) bool {
	for _, a := range allowed {
		if op == a {
			return true
		}
	}
	return false
}

func toAnySlice(v any) ([]any, bool) {
	if arr, ok := v.([]any); ok {
		return arr, true
	}
	if sArr, ok := v.([]string); ok {
		out := make([]any, len(sArr))
		for i, s := range sArr {
			out[i] = s
		}
		return out, true
	}
	if iArr, ok := v.([]int); ok {
		out := make([]any, len(iArr))
		for i, n := range iArr {
			out[i] = n
		}
		return out, true
	}
	return nil, false
}

func parseUint64Any(v any) (uint64, error) {
	switch t := v.(type) {
	case uint64:
		return t, nil
	case uint:
		return uint64(t), nil
	case uint32:
		return uint64(t), nil
	case int:
		if t < 0 {
			return 0, fmt.Errorf("负数 %d 不能转为无符号整数", t)
		}
		return uint64(t), nil
	case int64:
		if t < 0 {
			return 0, fmt.Errorf("负数 %d 不能转为无符号整数", t)
		}
		return uint64(t), nil
	case float64:
		if t < 0 || float64(uint64(t)) != t {
			return 0, fmt.Errorf("非精确无符号整数 %v", t)
		}
		return uint64(t), nil
	case string:
		return strconv.ParseUint(strings.TrimSpace(t), 10, 64)
	default:
		return strconv.ParseUint(strings.TrimSpace(fmt.Sprint(v)), 10, 64)
	}
}

func parseInt64Any(v any) (int64, error) {
	switch t := v.(type) {
	case int64:
		return t, nil
	case int:
		return int64(t), nil
	case int32:
		return int64(t), nil
	case uint64:
		return int64(t), nil
	case float64:
		if float64(int64(t)) != t {
			return 0, fmt.Errorf("非精确有符号整数 %v", t)
		}
		return int64(t), nil
	case string:
		return strconv.ParseInt(strings.TrimSpace(t), 10, 64)
	default:
		return strconv.ParseInt(strings.TrimSpace(fmt.Sprint(v)), 10, 64)
	}
}

func parseFloat64Any(v any) (float64, error) {
	switch t := v.(type) {
	case float64:
		return t, nil
	case float32:
		return float64(t), nil
	case int:
		return float64(t), nil
	case int64:
		return float64(t), nil
	case uint64:
		return float64(t), nil
	default:
		return strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(v)), 64)
	}
}

func parseBoolAny(v any) (bool, error) {
	if b, ok := v.(bool); ok {
		return b, nil
	}
	return strconv.ParseBool(strings.TrimSpace(fmt.Sprint(v)))
}

func compareUint64(actual uint64, op string, expected any) (bool, string) {
	if op == "IN" {
		arr, ok := toAnySlice(expected)
		if !ok {
			return false, "IN 期望值必须为数组"
		}
		for _, item := range arr {
			e, err := parseUint64Any(item)
			if err == nil && actual == e {
				return true, ""
			}
		}
		return false, fmt.Sprintf("实际值 %d 不在期望集合 %v 内", actual, arr)
	}
	e, err := parseUint64Any(expected)
	if err != nil {
		return false, err.Error()
	}
	var passed bool
	switch op {
	case "EQ":
		passed = actual == e
	case "NE":
		passed = actual != e
	case "GT":
		passed = actual > e
	case "GTE":
		passed = actual >= e
	case "LT":
		passed = actual < e
	case "LTE":
		passed = actual <= e
	}
	if !passed {
		return false, fmt.Sprintf("实际值 %d 未满足 %s %d", actual, op, e)
	}
	return true, ""
}

func compareInt64(actual int64, op string, expected any) (bool, string) {
	if op == "IN" {
		arr, ok := toAnySlice(expected)
		if !ok {
			return false, "IN 期望值必须为数组"
		}
		for _, item := range arr {
			e, err := parseInt64Any(item)
			if err == nil && actual == e {
				return true, ""
			}
		}
		return false, fmt.Sprintf("实际值 %d 不在期望集合 %v 内", actual, arr)
	}
	e, err := parseInt64Any(expected)
	if err != nil {
		return false, err.Error()
	}
	var passed bool
	switch op {
	case "EQ":
		passed = actual == e
	case "NE":
		passed = actual != e
	case "GT":
		passed = actual > e
	case "GTE":
		passed = actual >= e
	case "LT":
		passed = actual < e
	case "LTE":
		passed = actual <= e
	}
	if !passed {
		return false, fmt.Sprintf("实际值 %d 未满足 %s %d", actual, op, e)
	}
	return true, ""
}

func compareFloat64(actual float64, op string, expected any) (bool, string) {
	if op == "IN" {
		arr, ok := toAnySlice(expected)
		if !ok {
			return false, "IN 期望值必须为数组"
		}
		for _, item := range arr {
			e, err := parseFloat64Any(item)
			if err == nil && actual == e {
				return true, ""
			}
		}
		return false, fmt.Sprintf("实际值 %v 不在期望集合 %v 内", actual, arr)
	}
	e, err := parseFloat64Any(expected)
	if err != nil {
		return false, err.Error()
	}
	var passed bool
	switch op {
	case "EQ":
		passed = actual == e
	case "NE":
		passed = actual != e
	case "GT":
		passed = actual > e
	case "GTE":
		passed = actual >= e
	case "LT":
		passed = actual < e
	case "LTE":
		passed = actual <= e
	}
	if !passed {
		return false, fmt.Sprintf("实际值 %v 未满足 %s %v", actual, op, e)
	}
	return true, ""
}

func compareEnum(enumNum protoreflect.EnumNumber, enumName string, op string, expected any) (bool, string) {
	matchOne := func(exp any) bool {
		if num, err := parseInt64Any(exp); err == nil {
			return int64(enumNum) == num
		}
		return strings.TrimSpace(fmt.Sprint(exp)) == enumName
	}
	switch op {
	case "EQ":
		if matchOne(expected) {
			return true, ""
		}
		return false, fmt.Sprintf("枚举实际值 %s(%d) != %v", enumName, enumNum, expected)
	case "NE":
		if !matchOne(expected) {
			return true, ""
		}
		return false, fmt.Sprintf("枚举实际值 %s(%d) 不应等于 %v", enumName, enumNum, expected)
	case "IN":
		arr, ok := toAnySlice(expected)
		if !ok {
			return false, "IN 期望值必须为数组"
		}
		for _, item := range arr {
			if matchOne(item) {
				return true, ""
			}
		}
		return false, fmt.Sprintf("枚举实际值 %s(%d) 不在集合 %v 内", enumName, enumNum, arr)
	default:
		return false, fmt.Sprintf("不支持的枚举操作符 %s", op)
	}
}

func compareString(actual string, op string, expected any) (bool, string) {
	switch op {
	case "EMPTY":
		if len(actual) == 0 {
			return true, ""
		}
		return false, fmt.Sprintf("期望空串，实际长度 %d (%q)", len(actual), actual)
	case "NOT_EMPTY":
		if len(actual) > 0 {
			return true, ""
		}
		return false, "期望非空串，实际为空"
	case "IN":
		arr, ok := toAnySlice(expected)
		if !ok {
			return false, "IN 期望值必须为数组"
		}
		for _, item := range arr {
			if fmt.Sprint(item) == actual {
				return true, ""
			}
		}
		return false, fmt.Sprintf("实际值 %q 不在集合 %v 内", actual, arr)
	}

	expStr := fmt.Sprint(expected)
	var passed bool
	switch op {
	case "EQ":
		passed = actual == expStr
	case "NE":
		passed = actual != expStr
	case "CONTAINS":
		passed = strings.Contains(actual, expStr)
	case "NOT_CONTAINS":
		passed = !strings.Contains(actual, expStr)
	case "PREFIX":
		passed = strings.HasPrefix(actual, expStr)
	case "REGEX":
		re, err := regexp.Compile(expStr)
		if err != nil {
			return false, fmt.Sprintf("正则表达式 %q 非法: %v", expStr, err)
		}
		passed = re.MatchString(actual)
	}
	if !passed {
		return false, fmt.Sprintf("字符串 %q 未满足 %s %q", actual, op, expStr)
	}
	return true, ""
}

func evaluateCollectionOperator(actualLen int, op string, expected any, _ any) (bool, string) {
	switch op {
	case "EMPTY":
		if actualLen == 0 {
			return true, ""
		}
		return false, fmt.Sprintf("期望为空集合/字节串，实际长度 %d", actualLen)
	case "NOT_EMPTY":
		if actualLen > 0 {
			return true, ""
		}
		return false, "期望非空集合/字节串，实际为空"
	case "LEN_EQ", "LEN_GT", "LEN_LT":
		expU, err := parseUint64Any(expected)
		if err != nil {
			return false, err.Error()
		}
		expLen := int(expU)
		var passed bool
		switch op {
		case "LEN_EQ":
			passed = actualLen == expLen
		case "LEN_GT":
			passed = actualLen > expLen
		case "LEN_LT":
			passed = actualLen < expLen
		}
		if !passed {
			return false, fmt.Sprintf("实际长度 %d 未满足 %s %d", actualLen, op, expLen)
		}
		return true, ""
	default:
		return false, fmt.Sprintf("不支持的集合操作符 %s", op)
	}
}

func evaluateListContains(fd protoreflect.FieldDescriptor, listVal protoreflect.List, expected any) (bool, string) {
	for i := 0; i < listVal.Len(); i++ {
		elem := listVal.Get(i)
		switch fd.Kind() {
		case protoreflect.StringKind:
			if elem.String() == fmt.Sprint(expected) {
				return true, ""
			}
		case protoreflect.BoolKind:
			if b, err := parseBoolAny(expected); err == nil && elem.Bool() == b {
				return true, ""
			}
		case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
			protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
			if n, err := parseInt64Any(expected); err == nil && elem.Int() == n {
				return true, ""
			}
		case protoreflect.Uint32Kind, protoreflect.Fixed32Kind,
			protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
			if u, err := parseUint64Any(expected); err == nil && elem.Uint() == u {
				return true, ""
			}
		case protoreflect.EnumKind:
			enumName := string(fd.Enum().Values().ByNumber(elem.Enum()).Name())
			if ok, _ := compareEnum(elem.Enum(), enumName, "EQ", expected); ok {
				return true, ""
			}
		}
	}
	return false, fmt.Sprintf("列表未包含期望元素 %v", expected)
}
