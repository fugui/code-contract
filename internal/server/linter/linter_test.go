package linter_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"code-contract/internal/server/linter"
	"code-contract/models"

	"gorm.io/datatypes"
)

func buildBuiltinRulesAndVocabFixture(t *testing.T) ([]models.CheckRule, []models.VocabularyTerm) {
	t.Helper()
	rules := []models.CheckRule{
		{
			ID:                 1,
			RuleCode:           "PKG_NAMING",
			Name:               "层级小写包名规范",
			Category:           models.RuleCategoryPackage,
			TargetScope:        models.RuleScopePackage,
			Severity:           models.RuleSeverityError,
			CheckMode:          models.RuleModeStructure,
			Pattern:            `^[a-z][a-z0-9]*(\.[a-z][a-z0-9]*)+$`,
			SuggestionTemplate: "包名 {symbol} 应采用「模块.子模块」层级的全小写点分格式且默认不带版本号，例如 {example}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 2,
			RuleCode:           "SVC_PASCAL_CASE",
			Name:               "Service 大驼峰",
			Category:           models.RuleCategoryNaming,
			TargetScope:        models.RuleScopeService,
			Severity:           models.RuleSeverityError,
			CheckMode:          models.RuleModeRegex,
			Pattern:            `^[A-Z][A-Za-z0-9]*$`,
			SuggestionTemplate: "服务名 {symbol} 应采用大驼峰，例如 {example}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 3,
			RuleCode:           "RPC_PASCAL_CASE",
			Name:               "RPC 大驼峰",
			Category:           models.RuleCategoryNaming,
			TargetScope:        models.RuleScopeRPC,
			Severity:           models.RuleSeverityError,
			CheckMode:          models.RuleModeRegex,
			Pattern:            `^[A-Z][A-Za-z0-9]*$`,
			SuggestionTemplate: "RPC 方法名 {symbol} 应采用大驼峰，例如 {example}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 4,
			RuleCode:           "MSG_PASCAL_CASE",
			Name:               "Message 大驼峰",
			Category:           models.RuleCategoryNaming,
			TargetScope:        models.RuleScopeMessage,
			Severity:           models.RuleSeverityError,
			CheckMode:          models.RuleModeRegex,
			Pattern:            `^[A-Z][A-Za-z0-9]*$`,
			SuggestionTemplate: "消息名 {symbol} 应采用大驼峰，例如 {example}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 5,
			RuleCode:           "FIELD_CAMEL_CASE",
			Name:               "Field 小驼峰命名",
			Category:           models.RuleCategoryNaming,
			TargetScope:        models.RuleScopeField,
			Severity:           models.RuleSeverityError,
			CheckMode:          models.RuleModeRegex,
			Pattern:            `^[a-z][a-zA-Z0-9]*$`,
			SuggestionTemplate: "字段名 {symbol} 应采用小驼峰 (camelCase) 命名，例如 {expected}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 10,
			RuleCode:           "FIELD_CASE_INSENSITIVE_UNIQUE",
			Name:               "Message 字段忽略大小写唯一性",
			Category:           models.RuleCategoryNaming,
			TargetScope:        models.RuleScopeField,
			Severity:           models.RuleSeverityError,
			CheckMode:          models.RuleModeStructure,
			SuggestionTemplate: "字段 {symbol} 与同消息内其他字段在忽略大小写后冲突，请重命名以避免 C++ 访问器重定义",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 11,
			RuleCode:           "ENUM_PASCAL_CASE",
			Name:               "Enum 大驼峰命名",
			Category:           models.RuleCategoryNaming,
			TargetScope:        models.RuleScopeEnum,
			Severity:           models.RuleSeverityWarning,
			CheckMode:          models.RuleModeRegex,
			Pattern:            `^[A-Z][A-Za-z0-9]*$`,
			SuggestionTemplate: "枚举类型名 {symbol} 应采用大驼峰 (PascalCase) 命名，例如 {expected}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 6,
			RuleCode:           "ENUM_UPPER_SNAKE_WITH_PREFIX",
			Name:               "Enum 大写下划线+前缀",
			Category:           models.RuleCategoryNaming,
			TargetScope:        models.RuleScopeEnumValue,
			Severity:           models.RuleSeverityWarning,
			CheckMode:          models.RuleModeStructure,
			Pattern:            `^[A-Z][A-Z0-9]*(_[A-Z0-9]+)*$`,
			SuggestionTemplate: "枚举值 {symbol} 建议使用 {expected}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 7,
			RuleCode:           "ENUM_ZERO_UNSPECIFIED",
			Name:               "Enum 0号 UNSPECIFIED",
			Category:           models.RuleCategoryStyle,
			TargetScope:        models.RuleScopeEnumValue,
			Severity:           models.RuleSeverityWarning,
			CheckMode:          models.RuleModeStructure,
			Pattern:            `.*_(UNSPECIFIED|UNKNOWN)$`,
			SuggestionTemplate: "枚举 0 号默认值 {symbol} 建议为 {expected}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 8,
			RuleCode:           "COMMENT_REQUIRED",
			Name:               "注释必填(默认WARNING)",
			Category:           models.RuleCategoryComment,
			TargetScope:        "ALL",
			Severity:           models.RuleSeverityWarning,
			CheckMode:          models.RuleModeComment,
			SuggestionTemplate: "请为 {symbol} 补充前导说明注释",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 9,
			RuleCode:           "VOCAB_STANDARD_TERM",
			Name:               "标准词汇词根规范",
			Category:           models.RuleCategoryVocab,
			TargetScope:        models.RuleScopeField,
			Severity:           models.RuleSeverityWarning,
			CheckMode:          models.RuleModeVocab,
			SuggestionTemplate: "词根 {symbol} 非标准缩写，建议替换为 {expected}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 12,
			RuleCode:           "ENUM_NO_MIN_MAX_PLACEHOLDER",
			Name:               "枚举禁用 _MIN/_MAX/_COUNT",
			Category:           models.RuleCategoryStyle,
			TargetScope:        models.RuleScopeEnumValue,
			Severity:           models.RuleSeverityWarning,
			CheckMode:          models.RuleModeStructure,
			SuggestionTemplate: "枚举项 {symbol} 为技术占位符，请删除",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 13,
			RuleCode:           "ENUM_FIRST_VALUE_ZERO",
			Name:               "枚举首值必须为 0",
			Category:           models.RuleCategoryStyle,
			TargetScope:        models.RuleScopeEnumValue,
			Severity:           models.RuleSeverityWarning,
			CheckMode:          models.RuleModeStructure,
			SuggestionTemplate: "枚举 {symbol} 的首个枚举值必须为 0，例如 {expected} = 0",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 14,
			RuleCode:           "SVC_SINGLE_PER_FILE",
			Name:               "单文件仅定义一个 Service",
			Category:           models.RuleCategoryStyle,
			TargetScope:        models.RuleScopeService,
			Severity:           models.RuleSeverityWarning,
			CheckMode:          models.RuleModeStructure,
			SuggestionTemplate: "请将多余服务 {symbol} 拆分至独立文件",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 15,
			RuleCode:           "FILE_NAMING",
			Name:               "Proto 文件大驼峰及后缀命名规范",
			Category:           models.RuleCategoryNaming,
			TargetScope:        models.RuleScopeFile,
			Severity:           models.RuleSeverityWarning,
			CheckMode:          models.RuleModeRegex,
			Pattern:            `^[A-Z][A-Za-z0-9]*(Service|Msg)(T)?\.proto$`,
			SuggestionTemplate: "文件名 {symbol} 应采用大驼峰并以 Service/Msg 结尾，例如 {expected}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 16,
			RuleCode:           "DD_FILE_NO_SERVICE",
			Name:               "数据定义文件禁用 Service",
			Category:           models.RuleCategoryStyle,
			TargetScope:        models.RuleScopeService,
			Severity:           models.RuleSeverityWarning,
			CheckMode:          models.RuleModeStructure,
			SuggestionTemplate: "数据定义文件不应定义 Service {symbol}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			ID:                 17,
			RuleCode:           "DD_FILE_NO_REQ_RPL",
			Name:               "数据定义文件禁用 Req/Rpl 消息",
			Category:           models.RuleCategoryStyle,
			TargetScope:        models.RuleScopeMessage,
			Severity:           models.RuleSeverityWarning,
			CheckMode:          models.RuleModeStructure,
			SuggestionTemplate: "数据定义文件中的消息 {symbol} 不应使用 Req/Rpl 后缀，建议 {expected}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
	}
	vocab := []models.VocabularyTerm{
		{
			ID:            1,
			Term:          "status",
			DescriptionEn: "Status",
			DescriptionZh: "运行状态",
			Aliases:       datatypes.JSON([]byte(`["stts","statuz","sts"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["state"]`)),
			Domain:        "GENERAL",
			Source:        models.VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			ID:            2,
			Term:          "ts",
			DescriptionEn: "Timestamp",
			DescriptionZh: "时间戳",
			Aliases:       datatypes.JSON([]byte(`["timestmp"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["timestamp"]`)),
			Domain:        "GENERAL",
			Source:        models.VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			ID:            3,
			Term:          "zero",
			DescriptionEn: "Zero",
			DescriptionZh: "设备归零",
			Aliases:       datatypes.JSON([]byte(`["homing"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["home"]`)),
			Domain:        "DEVICE",
			Source:        models.VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
	}
	return rules, vocab
}

func TestLinter_MultiSegmentPkg_AndCommentRequiredWarningDefault(t *testing.T) {
	rules, vocab := buildBuiltinRulesAndVocabFixture(t)

	// 场景 A: 合规层级包名 po.podrv.porfp + camelCase 字段 + Service.proto 文件名 + 仅缺失 RPC 注释 -> 仅 WARNING，状态应为 WARN 且 0 ERROR
	validMultiSegProto := `syntax = "proto3";
package po.podrv.porfp;

// 复位请求
message AxisZeroReq {
  int64 axisId = 1;
  int64 status = 2;
}

// 复位响应
message AxisZeroRpl {
  bool success = 1;
}

// 运动驱动服务
service MotionDriveService {
  rpc StartZero(AxisZeroReq) returns (AxisZeroRpl);
}
`
	outA, err := linter.EvaluateSources(context.Background(), rules, vocab, []linter.SourceInput{
		{ProtoFile: "po/podrv/porfp/MotionDriveService.proto", Content: validMultiSegProto, Category: "BUSINESS_API"},
	}, linter.EvaluateOptions{TriggerSource: models.TriggerSourceManual})
	if err != nil {
		t.Fatalf("EvaluateSources 场景 A 失败: %v", err)
	}
	if outA.Report.ErrorCount != 0 {
		t.Fatalf("合规层级包名 po.podrv.porfp 不应产生 ERROR，实际 ErrorCount=%d, violations=%+v", outA.Report.ErrorCount, outA.Violations)
	}
	if outA.Report.WarningCount == 0 {
		t.Fatalf("未注释 RPC StartZero 应当触发 COMMENT_REQUIRED WARNING")
	}
	if outA.Report.Status != models.ReportStatusWarn {
		t.Fatalf("仅存在 WARNING 时报告状态期望 WARN，实际 %q", outA.Report.Status)
	}

	var sawCommentWarn bool
	for _, v := range outA.Violations {
		if v.RuleCode == "PKG_NAMING" {
			t.Fatalf("po.podrv.porfp 不应误报 PKG_NAMING: %+v", v)
		}
		if v.RuleCode == "COMMENT_REQUIRED" {
			sawCommentWarn = true
			if v.Severity != models.RuleSeverityWarning || v.FileLine <= 0 {
				t.Fatalf("COMMENT_REQUIRED 违规属性异常: %+v", v)
			}
		}
	}
	if !sawCommentWarn {
		t.Fatalf("期望捕捉到 COMMENT_REQUIRED 警告")
	}

	// 场景 B: 违规包名(.v1)/snake_case 字段/大小写冲突/非法枚举/多 Service/文件名违规/非标词根 stts
	badProto := `syntax = "proto3";
package po.bad.v1;

enum order_status {
  UNKNOWN = 0;
  ACTIVE = 1;
  ORDER_STATUS_MAX = 99;
}

message bad_order_msg {
  int64 system_state = 1;
  int64 systemState = 2;
  int64 systemstate = 3;
  int64 sttsVal = 4;
}

service order_svc {
  rpc create_order(bad_order_msg) returns (bad_order_msg);
}

service ExtraSvc {
  rpc Ping(bad_order_msg) returns (bad_order_msg);
}
`
	outB, err := linter.EvaluateSources(context.Background(), rules, vocab, []linter.SourceInput{
		{ProtoFile: "po/bad/bad_order.proto", Content: badProto, Category: "BUSINESS_API"},
	}, linter.EvaluateOptions{TriggerSource: models.TriggerSourceManual})
	if err != nil {
		t.Fatalf("EvaluateSources 场景 B 失败: %v", err)
	}
	if outB.Report.Status != models.ReportStatusFailed || outB.Report.ErrorCount < 4 {
		t.Fatalf("包含多处 ERROR 违规时状态应为 FAILED 且 ErrorCount>=4，实际 status=%s err=%d violations=%+v", outB.Report.Status, outB.Report.ErrorCount, outB.Violations)
	}

	hitCodes := make(map[string]models.CheckViolation)
	for _, v := range outB.Violations {
		hitCodes[v.RuleCode] = v
		if v.FileLine <= 0 {
			t.Fatalf("规则 %s 必须附带精确 >0 的 FileLine: %+v", v.RuleCode, v)
		}
	}
	for _, requiredCode := range []string{
		"PKG_NAMING", "MSG_PASCAL_CASE", "FIELD_CAMEL_CASE", "FIELD_CASE_INSENSITIVE_UNIQUE",
		"RPC_PASCAL_CASE", "SVC_PASCAL_CASE", "ENUM_PASCAL_CASE", "ENUM_ZERO_UNSPECIFIED",
		"ENUM_UPPER_SNAKE_WITH_PREFIX", "ENUM_NO_MIN_MAX_PLACEHOLDER", "SVC_SINGLE_PER_FILE",
		"FILE_NAMING", "COMMENT_REQUIRED", "VOCAB_STANDARD_TERM",
	} {
		if _, ok := hitCodes[requiredCode]; !ok {
			t.Fatalf("场景 B 漏检规则 %s，已检出规则=%v", requiredCode, hitCodes)
		}
	}
	if !strings.Contains(hitCodes["FIELD_CAMEL_CASE"].Suggestion, "systemState") {
		t.Fatalf("FIELD_CAMEL_CASE 应建议将 system_state 替换为 systemState，实际: %q", hitCodes["FIELD_CAMEL_CASE"].Suggestion)
	}
	if !strings.Contains(hitCodes["VOCAB_STANDARD_TERM"].Suggestion, "status") {
		t.Fatalf("VOCAB_STANDARD_TERM 应建议将 stts 替换为 status，实际: %q", hitCodes["VOCAB_STANDARD_TERM"].Suggestion)
	}
}

func TestLinter_InternalSpecP0P1Rules_AndPathExemption(t *testing.T) {
	rules, vocab := buildBuiltinRulesAndVocabFixture(t)
	// 为 FIELD_CAMEL_CASE 配置 hsi/ 路径豁免，校验边界不误伤 xxhsi/
	for i := range rules {
		if rules[i].RuleCode == "FIELD_CAMEL_CASE" {
			rules[i].ExemptionRule = datatypes.JSON([]byte(`{"exclude_paths":["hsi/"]}`))
		}
	}

	// 1. proto2 首值非 0 + *Msg.proto 内含 Service 和 Req 消息 + _UNKNOWN 允许零值 + T 接口文件名合规
	ddProto := `syntax = "proto2";
package po.motion.core;

// 设备状态
enum DeviceMode {
  DEVICE_MODE_IDLE = 1;
}

// 合法零值 UNKNOWN
enum SensorState {
  SENSOR_STATE_UNKNOWN = 0;
  SENSOR_STATE_READY = 1;
}

// 查询请求
message QueryReq {
  optional int32 axisId = 1;
}

// 数据文件非法服务
service IllegalMsgService {
  // 探活
  rpc Ping(QueryReq) returns (QueryReq);
}
`
	outDD, err := linter.EvaluateSources(context.Background(), rules, vocab, []linter.SourceInput{
		{ProtoFile: "po/motion/PubsubMsg.proto", Content: ddProto},
		{ProtoFile: "po/motion/LotDefineServiceT.proto", Content: "syntax = \"proto3\";\npackage po.motion.lot;\n// 批次服务\nservice LotService {\n  // 获取\n  rpc GetLot(Empty) returns (Empty);\n}\n// 空\nmessage Empty {}\n"},
		{ProtoFile: "hsi/RegMsg.proto", Content: "syntax = \"proto3\";\npackage po.hsi.reg;\n// HSI\nmessage RegInfo { int32 REG_ADDR = 1; }\n"},
		{ProtoFile: "xxhsi/RegMsg.proto", Content: "syntax = \"proto3\";\npackage po.hsi.reg;\n// 非HSI\nmessage RegInfo { int32 reg_addr = 1; }\n"},
	}, linter.EvaluateOptions{TriggerSource: models.TriggerSourceManual})
	if err != nil {
		t.Fatalf("EvaluateSources 失败: %v", err)
	}

	var sawFirstZero, sawDDService, sawDDReq, sawXXHSICamel, sawFalseHSI, sawFalseFileT, sawFalseUnknown bool
	for _, v := range outDD.Violations {
		switch {
		case v.RuleCode == "ENUM_FIRST_VALUE_ZERO":
			sawFirstZero = true
		case v.RuleCode == "DD_FILE_NO_SERVICE":
			sawDDService = true
		case v.RuleCode == "DD_FILE_NO_REQ_RPL":
			sawDDReq = true
		case v.RuleCode == "FIELD_CAMEL_CASE" && v.ProtoFile == "xxhsi/RegMsg.proto":
			sawXXHSICamel = true
		case v.RuleCode == "FIELD_CAMEL_CASE" && v.ProtoFile == "hsi/RegMsg.proto":
			sawFalseHSI = true
		case v.RuleCode == "FILE_NAMING" && v.ProtoFile == "po/motion/LotDefineServiceT.proto":
			sawFalseFileT = true
		case v.RuleCode == "ENUM_ZERO_UNSPECIFIED" && strings.Contains(v.SymbolPath, "SENSOR_STATE_UNKNOWN"):
			sawFalseUnknown = true
		}
	}
	if !sawFirstZero || !sawDDService || !sawDDReq || !sawXXHSICamel {
		t.Fatalf("P1 规则或路径边界检查缺失: firstZero=%v ddSvc=%v ddReq=%v xxhsi=%v violations=%+v",
			sawFirstZero, sawDDService, sawDDReq, sawXXHSICamel, outDD.Violations)
	}
	if sawFalseHSI || sawFalseFileT || sawFalseUnknown {
		t.Fatalf("存在误报: falseHSI=%v falseFileT=%v falseUnknown=%v", sawFalseHSI, sawFalseFileT, sawFalseUnknown)
	}
}

func TestLinter_LLMFallbackOn3sTimeout_AndCacheHit(t *testing.T) {
	linter.ClearLLMCacheForTest()
	rules, vocab := buildBuiltinRulesAndVocabFixture(t)

	unknownProto := `syntax = "proto3";
package po.risk.ctrl;

// 风控检查请求
message RiskCheckReq {
  // 罕见定制词根 xkz
  string xkzCode = 1;
}

// 风控服务
service RiskService {
  // 执行风控检查
  rpc CheckRisk(RiskCheckReq) returns (RiskCheckReq);
}
`

	// 1. Mock 正常快速响应 LLM：验证 SUCCEEDED + 同 (token, vocab_hash) 二次命中缓存 HIT_CACHE
	var callCount int32
	fastSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&callCount, 1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]string{
						"content": `{"term":"xkz","description_en":"Risk Key Zone","description_zh":"风控识别区码","aliases":["xkz_cd"]}`,
					},
				},
			},
		})
	}))
	defer fastSrv.Close()

	srvHostPort := strings.TrimPrefix(fastSrv.URL, "http://")
	llmCfg := &linter.LLMSettings{
		Enabled:              true,
		BaseURL:              fastSrv.URL + "/v1",
		APIKey:               "sk-mock-key",
		Model:                "gpt-4o-mini",
		TimeoutMs:            3000,
		OutboundTrustedCIDRs: srvHostPort,
	}

	out1, err := linter.EvaluateSources(context.Background(), rules, vocab, []linter.SourceInput{
		{ProtoFile: "dophi/risk/v1/risk.proto", Content: unknownProto},
	}, linter.EvaluateOptions{
		IncludeLLM:  true,
		LLMOverride: llmCfg,
	})
	if err != nil {
		t.Fatalf("第一次 LLM 扫描失败: %v", err)
	}
	if out1.Report.LLMStatus != models.LLMStatusSucceeded {
		t.Fatalf("第一次 LLM 扫描状态期望 SUCCEEDED，实际 %q", out1.Report.LLMStatus)
	}
	if atomic.LoadInt32(&callCount) != 1 {
		t.Fatalf("期望调用 1 次 LLM，实际 %d", atomic.LoadInt32(&callCount))
	}

	// 二次相同输入必须直接命中进程内缓存，不发起任何 HTTP 调用
	out2, err := linter.EvaluateSources(context.Background(), rules, vocab, []linter.SourceInput{
		{ProtoFile: "dophi/risk/v1/risk.proto", Content: unknownProto},
	}, linter.EvaluateOptions{
		IncludeLLM:  true,
		LLMOverride: llmCfg,
	})
	if err != nil {
		t.Fatalf("第二次 LLM 缓存命中扫描失败: %v", err)
	}
	if out2.Report.LLMStatus != models.LLMStatusHitCache {
		t.Fatalf("第二次相同扫描状态期望 HIT_CACHE，实际 %q", out2.Report.LLMStatus)
	}
	if atomic.LoadInt32(&callCount) != 1 {
		t.Fatalf("命中缓存不应再次请求 LLM，期望 callCount=1，实际=%d", atomic.LoadInt32(&callCount))
	}

	// 2. Mock 阻塞 5s 不响应服务端：验证 3s 超时硬熔断，LLMStatus == TIMEOUT_FALLBACK 且静态违规不丢失
	linter.ClearLLMCacheForTest()
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(5 * time.Second):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
			return
		}
	}))
	defer slowSrv.Close()

	slowHostPort := strings.TrimPrefix(slowSrv.URL, "http://")
	slowProto := strings.ReplaceAll(unknownProto, "xkzCode", "zqbxStts")
	start := time.Now()
	outTimeout, err := linter.EvaluateSources(context.Background(), rules, vocab, []linter.SourceInput{
		{ProtoFile: "po/risk/ctrl/RiskSlowService.proto", Content: slowProto},
	}, linter.EvaluateOptions{
		IncludeLLM: true,
		LLMOverride: &linter.LLMSettings{
			Enabled:              true,
			BaseURL:              slowSrv.URL + "/v1",
			APIKey:               "sk-mock-key",
			Model:                "gpt-4o-mini",
			TimeoutMs:            3000,
			OutboundTrustedCIDRs: slowHostPort,
		},
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("LLM 超时降级扫描不应返回 error: %v", err)
	}
	if outTimeout.Report.LLMStatus != models.LLMStatusTimeoutFallback {
		t.Fatalf("期望 LLMStatus=TIMEOUT_FALLBACK，实际 %q", outTimeout.Report.LLMStatus)
	}
	if elapsed > 3800*time.Millisecond {
		t.Fatalf("3s 硬熔断失效，耗时过高: %v", elapsed)
	}
	// 静态规则 (stts -> status) 仍应完整保留
	var foundVocab bool
	for _, v := range outTimeout.Violations {
		if v.RuleCode == "VOCAB_STANDARD_TERM" && strings.Contains(v.Suggestion, "status") {
			foundVocab = true
		}
	}
	if !foundVocab {
		t.Fatalf("LLM 超时降级后仍必须完整输出静态词库检查结果 (stts -> status)")
	}

	// 3. 验证 SSRF 目标 (169.254.169.254) 被 SafeDialer 阻断并降级 ERROR_FALLBACK
	linter.ClearLLMCacheForTest()
	outSSRF, err := linter.EvaluateSources(context.Background(), rules, vocab, []linter.SourceInput{
		{ProtoFile: "dophi/risk/v1/ssrf.proto", Content: slowProto},
	}, linter.EvaluateOptions{
		IncludeLLM: true,
		LLMOverride: &linter.LLMSettings{
			Enabled:              true,
			BaseURL:              "http://169.254.169.254/latest/v1",
			APIKey:               "sk-mock-key",
			Model:                "gpt-4o-mini",
			TimeoutMs:            1000,
			OutboundTrustedCIDRs: "169.254.0.0/16",
		},
	})
	if err != nil {
		t.Fatalf("SSRF 拦截 LLM 时扫描本身不应崩溃: %v", err)
	}
	if outSSRF.Report.LLMStatus != models.LLMStatusErrorFallback {
		t.Fatalf("LLM URL 命中元数据 SSRF 硬阻断后期望 ERROR_FALLBACK，实际 %q", outSSRF.Report.LLMStatus)
	}
}
