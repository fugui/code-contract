package linter

import (
	"encoding/json"
	"log"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"code-contract/models"

	"gorm.io/datatypes"
)

var pkgVersionSegmentRe = regexp.MustCompile(`^v[0-9]+((alpha|beta|rc)[0-9]*)?$`)

func parseExemptionRule(raw datatypes.JSON) models.RuleExemptionConfig {
	var cfg models.RuleExemptionConfig
	if len(raw) == 0 {
		return cfg
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		log.Printf("[linter] 解析规则豁免配置失败: %v", err)
	}
	return cfg
}

func isExempted(exempt models.RuleExemptionConfig, protoFile, pkg, category string) bool {
	if category != "" {
		for _, c := range exempt.ExcludeCategories {
			if strings.EqualFold(strings.TrimSpace(c), strings.TrimSpace(category)) {
				return true
			}
		}
	}
	if protoFile != "" {
		normFile := strings.TrimPrefix(strings.ReplaceAll(protoFile, "\\", "/"), "./")
		for _, p := range exempt.ExcludePaths {
			clean := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"), "./")
			if clean == "" {
				continue
			}
			if strings.HasSuffix(clean, "/") {
				if strings.HasPrefix(normFile, clean) || strings.Contains(normFile, "/"+clean) {
					return true
				}
				continue
			}
			if strings.HasPrefix(normFile, clean) || strings.Contains(normFile, clean) {
				return true
			}
		}
	}
	if pkg != "" {
		for _, exPkg := range exempt.ExcludePackages {
			clean := strings.TrimSpace(exPkg)
			if clean == "" {
				continue
			}
			if pkg == clean || strings.HasPrefix(pkg, clean+".") {
				return true
			}
		}
	}
	return false
}

func renderSuggestion(tmpl, symbol, expected, example string) string {
	s := strings.TrimSpace(tmpl)
	if s == "" {
		if expected != "" {
			return "建议修改为 " + expected
		}
		return "请参考命名与注释规范调整 " + symbol
	}
	if example == "" {
		example = expected
	}
	replacer := strings.NewReplacer(
		"{symbol}", symbol,
		"{expected}", expected,
		"{example}", example,
	)
	return replacer.Replace(s)
}

func toSnakeCase(ident string) string {
	tokens := SplitIdentifierTokens(ident)
	if len(tokens) == 0 {
		return strings.ToLower(ident)
	}
	return strings.Join(tokens, "_")
}

func toUpperSnakeCase(ident string) string {
	return strings.ToUpper(toSnakeCase(ident))
}

func toPascalCase(ident string) string {
	tokens := SplitIdentifierTokens(ident)
	if len(tokens) == 0 {
		return ident
	}
	var b strings.Builder
	for _, tok := range tokens {
		runes := []rune(tok)
		if len(runes) == 0 {
			continue
		}
		runes[0] = unicode.ToUpper(runes[0])
		b.WriteString(string(runes))
	}
	return b.String()
}

func toLowerCamelCase(ident string) string {
	tokens := SplitIdentifierTokens(ident)
	if len(tokens) == 0 {
		return strings.ToLower(ident)
	}
	var b strings.Builder
	for idx, tok := range tokens {
		if idx == 0 {
			b.WriteString(strings.ToLower(tok))
			continue
		}
		runes := []rune(tok)
		if len(runes) == 0 {
			continue
		}
		runes[0] = unicode.ToUpper(runes[0])
		b.WriteString(string(runes))
	}
	return b.String()
}

func isDataDefProtoFile(protoFile string) bool {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(protoFile), "\\", "/"))
	return strings.HasSuffix(base, "Msg.proto") || strings.HasSuffix(base, "MsgT.proto")
}

func suggestProtoFileName(protoFile string, hasService bool) string {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(protoFile), "\\", "/"))
	stem := strings.TrimSuffix(base, ".proto")
	pascal := toPascalCase(stem)
	if pascal == "" {
		if hasService {
			return "DemoService.proto"
		}
		return "DemoMsg.proto"
	}
	for _, suf := range []string{"Service", "ServiceT", "Msg", "MsgT"} {
		if strings.HasSuffix(pascal, suf) {
			return pascal + ".proto"
		}
	}
	if hasService {
		return pascal + "Service.proto"
	}
	return pascal + "Msg.proto"
}

func evaluateStaticRules(files []parsedFile, rules []models.CheckRule) []models.CheckViolation {
	violations := make([]models.CheckViolation, 0)

	for _, rule := range rules {
		if !rule.IsEnabled {
			continue
		}
		if rule.CheckMode == models.RuleModeASTDuplicate || rule.CheckMode == models.RuleModeVocab {
			continue
		}
		exempt := parseExemptionRule(rule.ExemptionRule)
		var compiledRe *regexp.Regexp
		if strings.TrimSpace(rule.Pattern) != "" {
			re, err := regexp.Compile(strings.TrimSpace(rule.Pattern))
			if err != nil {
				continue
			}
			compiledRe = re
		}

		for _, f := range files {
			if isExempted(exempt, f.ProtoFile, f.Package, f.Category) {
				continue
			}
			switch rule.CheckMode {
			case models.RuleModeRegex:
				if compiledRe == nil {
					continue
				}
				violations = append(violations, evalRegexRuleOnFile(rule, compiledRe, f)...)
			case models.RuleModeComment:
				violations = append(violations, evalCommentRuleOnFile(rule, f)...)
			case models.RuleModeStructure:
				violations = append(violations, evalStructureRuleOnFile(rule, compiledRe, f)...)
			}
		}
	}

	return violations
}

func makeRuleViolation(rule models.CheckRule, protoFile, symbolPath string, line, col int, msg, suggestion string) models.CheckViolation {
	var ruleID *uint64
	if rule.ID > 0 {
		id := rule.ID
		ruleID = &id
	}
	if line <= 0 {
		line = 1
	}
	if col <= 0 {
		col = 1
	}
	return models.CheckViolation{
		RuleID:           ruleID,
		RuleCode:         rule.RuleCode,
		Severity:         rule.Severity,
		ProtoFile:        protoFile,
		SymbolPath:       symbolPath,
		FileLine:         line,
		FileColumn:       col,
		Message:          msg,
		Suggestion:       suggestion,
		SuggestionSource: models.SuggestionSourceRuleTemplate,
	}
}

func evalRegexRuleOnFile(rule models.CheckRule, re *regexp.Regexp, f parsedFile) []models.CheckViolation {
	out := make([]models.CheckViolation, 0)
	switch rule.TargetScope {
	case models.RuleScopePackage:
		if strings.TrimSpace(f.Package) == "" {
			sugg := renderSuggestion(rule.SuggestionTemplate, "<empty>", "module.submodule", "po.podrv.porfp")
			out = append(out, makeRuleViolation(rule, f.ProtoFile, "package", f.PkgLine, f.PkgCol, "缺少 package 声明", sugg))
			return out
		}
		if !re.MatchString(f.Package) {
			expected := strings.ToLower(strings.ReplaceAll(f.Package, "-", ""))
			expected = strings.ReplaceAll(expected, "_", "")
			sugg := renderSuggestion(rule.SuggestionTemplate, f.Package, expected, "po.podrv.porfp")
			out = append(out, makeRuleViolation(rule, f.ProtoFile, f.Package, f.PkgLine, f.PkgCol, "包名 "+f.Package+" 不符合规范 "+rule.Pattern, sugg))
		}
	case models.RuleScopeFile:
		base := path.Base(strings.ReplaceAll(strings.TrimSpace(f.ProtoFile), "\\", "/"))
		if base != "" && !re.MatchString(base) {
			exp := suggestProtoFileName(f.ProtoFile, len(f.Services) > 0)
			out = append(out, makeRuleViolation(rule, f.ProtoFile, f.ProtoFile, 1, 1,
				"文件名 "+base+" 不符合大驼峰及 Service/Msg 后缀规范",
				renderSuggestion(rule.SuggestionTemplate, base, exp, exp)))
		}
	case models.RuleScopeService:
		for _, svc := range f.Services {
			if !re.MatchString(svc.Name) {
				exp := toPascalCase(svc.Name)
				out = append(out, makeRuleViolation(rule, f.ProtoFile, svc.FullName, svc.Line, svc.Col,
					"Service 命名 "+svc.Name+" 不符合大驼峰规范",
					renderSuggestion(rule.SuggestionTemplate, svc.Name, exp, exp)))
			}
		}
	case models.RuleScopeRPC:
		for _, svc := range f.Services {
			for _, rpc := range svc.Methods {
				if !re.MatchString(rpc.Name) {
					exp := toPascalCase(rpc.Name)
					out = append(out, makeRuleViolation(rule, f.ProtoFile, rpc.FullName, rpc.Line, rpc.Col,
						"RPC 方法 "+rpc.Name+" 不符合大驼峰规范",
						renderSuggestion(rule.SuggestionTemplate, rpc.Name, exp, exp)))
				}
			}
		}
	case models.RuleScopeMessage:
		for _, msg := range f.Messages {
			if !re.MatchString(msg.Name) {
				exp := toPascalCase(msg.Name)
				out = append(out, makeRuleViolation(rule, f.ProtoFile, msg.FullName, msg.Line, msg.Col,
					"Message 命名 "+msg.Name+" 不符合大驼峰规范",
					renderSuggestion(rule.SuggestionTemplate, msg.Name, exp, exp)))
			}
		}
	case models.RuleScopeField:
		for _, msg := range f.Messages {
			for _, fld := range msg.Fields {
				if !re.MatchString(fld.Name) {
					if rule.RuleCode == "FIELD_SNAKE_CASE" {
						exp := toSnakeCase(fld.Name)
						out = append(out, makeRuleViolation(rule, f.ProtoFile, msg.FullName+"."+fld.Name, fld.Line, fld.Col,
							"字段 "+fld.Name+" 不符合 lowercase snake_case 规范",
							renderSuggestion(rule.SuggestionTemplate, fld.Name, exp, exp)))
					} else {
						exp := toLowerCamelCase(fld.Name)
						out = append(out, makeRuleViolation(rule, f.ProtoFile, msg.FullName+"."+fld.Name, fld.Line, fld.Col,
							"字段 "+fld.Name+" 不符合 lowerCamelCase 小驼峰规范",
							renderSuggestion(rule.SuggestionTemplate, fld.Name, exp, exp)))
					}
				}
			}
		}
	case models.RuleScopeEnum:
		for _, en := range f.Enums {
			if !re.MatchString(en.Name) {
				exp := toPascalCase(en.Name)
				out = append(out, makeRuleViolation(rule, f.ProtoFile, en.FullName, en.Line, en.Col,
					"Enum 命名 "+en.Name+" 不符合大驼峰规范",
					renderSuggestion(rule.SuggestionTemplate, en.Name, exp, exp)))
			}
		}
	case models.RuleScopeEnumValue:
		for _, en := range f.Enums {
			for _, v := range en.Values {
				if !re.MatchString(v.Name) {
					exp := toUpperSnakeCase(v.Name)
					out = append(out, makeRuleViolation(rule, f.ProtoFile, en.FullName+"."+v.Name, v.Line, v.Col,
						"枚举值 "+v.Name+" 不符合正则规范",
						renderSuggestion(rule.SuggestionTemplate, v.Name, exp, exp)))
				}
			}
		}
	}
	return out
}

func evalCommentRuleOnFile(rule models.CheckRule, f parsedFile) []models.CheckViolation {
	out := make([]models.CheckViolation, 0)
	checkRPC := rule.TargetScope == models.RuleScopeRPC || rule.TargetScope == "" || rule.TargetScope == "ALL"
	checkSvc := rule.TargetScope == models.RuleScopeService || rule.TargetScope == "ALL"
	checkMsg := rule.TargetScope == models.RuleScopeMessage || rule.TargetScope == "ALL"

	if checkSvc {
		for _, svc := range f.Services {
			if strings.TrimSpace(svc.LeadingComment) == "" {
				out = append(out, makeRuleViolation(rule, f.ProtoFile, svc.FullName, svc.Line, svc.Col,
					"Service "+svc.Name+" 缺少前导注释",
					renderSuggestion(rule.SuggestionTemplate, svc.Name, "// "+svc.Name+" 服务说明", "// "+svc.Name)))
			}
		}
	}
	if checkRPC {
		for _, svc := range f.Services {
			for _, rpc := range svc.Methods {
				if strings.TrimSpace(rpc.LeadingComment) == "" {
					out = append(out, makeRuleViolation(rule, f.ProtoFile, rpc.FullName, rpc.Line, rpc.Col,
						"RPC 方法 "+rpc.Name+" 缺少前导注释",
						renderSuggestion(rule.SuggestionTemplate, rpc.FullName, "// "+rpc.Name+" 接口说明", "// "+rpc.Name)))
				}
			}
		}
	}
	if checkMsg {
		for _, msg := range f.Messages {
			if strings.TrimSpace(msg.LeadingComment) == "" {
				out = append(out, makeRuleViolation(rule, f.ProtoFile, msg.FullName, msg.Line, msg.Col,
					"Message "+msg.Name+" 缺少前导注释",
					renderSuggestion(rule.SuggestionTemplate, msg.FullName, "// "+msg.Name+" 结构说明", "// "+msg.Name)))
			}
		}
	}
	return out
}

func evalStructureRuleOnFile(rule models.CheckRule, re *regexp.Regexp, f parsedFile) []models.CheckViolation {
	out := make([]models.CheckViolation, 0)
	switch rule.RuleCode {
	case "PKG_NAMING":
		if strings.TrimSpace(f.Package) == "" {
			sugg := renderSuggestion(rule.SuggestionTemplate, "<empty>", "po.podrv.porfp", "po.podrv.porfp")
			out = append(out, makeRuleViolation(rule, f.ProtoFile, "package", f.PkgLine, f.PkgCol, "缺少 package 声明", sugg))
			return out
		}
		segs := strings.Split(f.Package, ".")
		hasVersionSeg := false
		cleanSegs := make([]string, 0, len(segs))
		for _, seg := range segs {
			if pkgVersionSegmentRe.MatchString(seg) {
				hasVersionSeg = true
				continue
			}
			sanitized := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(seg, "-", ""), "_", ""))
			if sanitized != "" {
				cleanSegs = append(cleanSegs, sanitized)
			}
		}
		expected := strings.Join(cleanSegs, ".")
		if len(cleanSegs) < 2 {
			expected = "po.podrv.porfp"
		}
		if re != nil && !re.MatchString(f.Package) {
			sugg := renderSuggestion(rule.SuggestionTemplate, f.Package, expected, "po.podrv.porfp")
			msg := "包名 " + f.Package + " 不符合「模块.子模块」全小写点分规范 " + rule.Pattern
			if hasVersionSeg {
				msg = "包名 " + f.Package + " 不符合层级点分规范且包含版本号段（默认不引入 v1/v2 版本号）"
			}
			out = append(out, makeRuleViolation(rule, f.ProtoFile, f.Package, f.PkgLine, f.PkgCol, msg, sugg))
		} else if hasVersionSeg {
			sugg := renderSuggestion(rule.SuggestionTemplate, f.Package, expected, "po.podrv.porfp")
			out = append(out, makeRuleViolation(rule, f.ProtoFile, f.Package, f.PkgLine, f.PkgCol,
				"包名 "+f.Package+" 包含版本号段（默认不引入 v1/v2 版本号）", sugg))
		}
	case "FIELD_CASE_INSENSITIVE_UNIQUE":
		for _, msg := range f.Messages {
			if msg.IsMapEntry {
				continue
			}
			seen := make(map[string]string, len(msg.Fields))
			for _, fld := range msg.Fields {
				lower := strings.ToLower(fld.Name)
				if first, dup := seen[lower]; dup {
					out = append(out, makeRuleViolation(rule, f.ProtoFile, msg.FullName+"."+fld.Name, fld.Line, fld.Col,
						"字段 "+fld.Name+" 与同消息内字段 "+first+" 在忽略大小写后重名，将导致 C++ 访问器编译冲突",
						renderSuggestion(rule.SuggestionTemplate, fld.Name, fld.Name+"Value", fld.Name+"Value")))
					continue
				}
				seen[lower] = fld.Name
			}
		}
	case "ENUM_NO_MIN_MAX_PLACEHOLDER":
		for _, en := range f.Enums {
			for _, val := range en.Values {
				upper := strings.ToUpper(val.Name)
				if strings.HasSuffix(upper, "_MIN") || strings.HasSuffix(upper, "_MAX") || strings.HasSuffix(upper, "_COUNT") {
					out = append(out, makeRuleViolation(rule, f.ProtoFile, en.FullName+"."+val.Name, val.Line, val.Col,
						"枚举项 "+val.Name+" 使用了禁用的边界占位后缀（_MIN/_MAX/_COUNT）",
						renderSuggestion(rule.SuggestionTemplate, val.Name, "", "")))
				}
			}
		}
	case "ENUM_FIRST_VALUE_ZERO":
		for _, en := range f.Enums {
			if len(en.Values) > 0 && en.Values[0].Number != 0 {
				first := en.Values[0]
				expected := toUpperSnakeCase(en.Name) + "_UNSPECIFIED"
				out = append(out, makeRuleViolation(rule, f.ProtoFile, en.FullName+"."+first.Name, first.Line, first.Col,
					"枚举 "+en.Name+" 首个枚举值 "+first.Name+" 为 "+strconv.Itoa(int(first.Number))+"，必须为 0",
					renderSuggestion(rule.SuggestionTemplate, en.Name, expected, expected)))
			}
		}
	case "SVC_SINGLE_PER_FILE":
		if len(f.Services) > 1 {
			for _, svc := range f.Services[1:] {
				out = append(out, makeRuleViolation(rule, f.ProtoFile, svc.FullName, svc.Line, svc.Col,
					"文件包含多个 Service，多余服务 "+svc.Name+" 应拆分至独立文件",
					renderSuggestion(rule.SuggestionTemplate, svc.Name, svc.Name+".proto", svc.Name+".proto")))
			}
		}
	case "DD_FILE_NO_SERVICE":
		if isDataDefProtoFile(f.ProtoFile) {
			base := path.Base(strings.ReplaceAll(f.ProtoFile, "\\", "/"))
			for _, svc := range f.Services {
				out = append(out, makeRuleViolation(rule, f.ProtoFile, svc.FullName, svc.Line, svc.Col,
					"数据定义文件 "+base+" 禁止定义 Service "+svc.Name,
					renderSuggestion(rule.SuggestionTemplate, svc.Name, svc.Name+".proto", svc.Name+".proto")))
			}
		}
	case "DD_FILE_NO_REQ_RPL":
		if isDataDefProtoFile(f.ProtoFile) {
			for _, msg := range f.Messages {
				if msg.IsMapEntry {
					continue
				}
				if strings.HasSuffix(msg.Name, "Req") || strings.HasSuffix(msg.Name, "Rpl") {
					trimmed := strings.TrimSuffix(strings.TrimSuffix(msg.Name, "Req"), "Rpl")
					if trimmed == "" {
						trimmed = msg.Name + "Data"
					}
					out = append(out, makeRuleViolation(rule, f.ProtoFile, msg.FullName, msg.Line, msg.Col,
						"数据定义文件中的消息 "+msg.Name+" 禁止使用 Req/Rpl 后缀",
						renderSuggestion(rule.SuggestionTemplate, msg.Name, trimmed, trimmed)))
				}
			}
		}
	case "ENUM_ZERO_UNSPECIFIED":
		for _, en := range f.Enums {
			enumPrefix := toUpperSnakeCase(en.Name)
			for _, val := range en.Values {
				if val.Number != 0 {
					continue
				}
				matched := strings.HasSuffix(val.Name, "_UNSPECIFIED")
				if re != nil {
					matched = re.MatchString(val.Name)
				}
				if !matched {
					expected := enumPrefix + "_UNSPECIFIED"
					out = append(out, makeRuleViolation(rule, f.ProtoFile, en.FullName+"."+val.Name, val.Line, val.Col,
						"枚举 0 号默认值 "+val.Name+" 应以 _UNSPECIFIED 结尾",
						renderSuggestion(rule.SuggestionTemplate, val.Name, expected, expected)))
				}
			}
		}
	case "ENUM_UPPER_SNAKE_WITH_PREFIX":
		for _, en := range f.Enums {
			enumPrefix := toUpperSnakeCase(en.Name) + "_"
			for _, val := range en.Values {
				badFormat := re != nil && !re.MatchString(val.Name)
				missingPrefix := enumPrefix != "_" && !strings.HasPrefix(val.Name, enumPrefix)
				if badFormat || missingPrefix {
					expected := enumPrefix + strings.TrimPrefix(toUpperSnakeCase(val.Name), enumPrefix)
					out = append(out, makeRuleViolation(rule, f.ProtoFile, en.FullName+"."+val.Name, val.Line, val.Col,
						"枚举值 "+val.Name+" 建议使用大写下划线并携带前缀 "+enumPrefix,
						renderSuggestion(rule.SuggestionTemplate, val.Name, expected, expected)))
				}
			}
		}
	default:
		if re != nil {
			out = append(out, evalRegexRuleOnFile(rule, re, f)...)
		}
	}
	return out
}
