package protodiag

import (
	"fmt"
	"regexp"
	"strings"
)

const maxReasonZHDepth = 5

var (
	reQZHLineColPrefix     = regexp.MustCompile(`^L(\d+):(\d+)\s+(.+)$`)
	reQZHLineOnlyPrefix    = regexp.MustCompile(`^L(\d+):\s*(.+)$`)
	reQZHCascade           = regexp.MustCompile(`^cascade-victim\s*\(dep:\s*([^,]+),\s*root_reason:\s*(.+)\)$`)
	reQZHSuperseded        = regexp.MustCompile(`^superseded-by-active-copy\s*\(active_repo:\s*([^,]+),\s*prev_reason:\s*(.*)\)$`)
	reQZHShadowCollision   = regexp.MustCompile(`^shadow-symbol-collision\s*\(winner:\s*([^,]+),\s*symbol:\s*(.+)\)$`)
	reQZHGenuinelyMissing  = regexp.MustCompile(`^genuinely-missing\s*\(file does not exist in any repo\):\s*(.+)$`)
	reQZHGenuinelyMissAlt  = regexp.MustCompile(`^genuinely-missing:\s*(.+)$`)
	reQZHUnresolvedAlias   = regexp.MustCompile(`^unresolved-alias\s*\(import:\s*([^,]+),\s*candidates:\s*(.+)\)$`)
	reQZHCandidatesMore    = regexp.MustCompile(`\.\.\.\(\+(\d+)\)$`)
	reQZHAlreadyDefinedLoc = regexp.MustCompile(`^(?:symbol|type|extension|enum value)\s+"([^"]+)"\s+(?:is\s+)?already defined(?:\s+in package)?\s+at\s+([^;]+?)(?:;\s*(.+))?$`)
	reQZHAlreadyDefinedGen = regexp.MustCompile(`^(?:symbol|type|extension|enum value)\s+"([^"]+)"\s+(?:is\s+)?already defined(.*)$`)
	reQZHImportCycle       = regexp.MustCompile(`^import cycle encountered:\s*file\s+(.+?)\s+transitively imports itself$`)
	reQZHMissingImport     = []*regexp.Regexp{
		regexp.MustCompile(`^import\s+"([^"]+)"\s+not found$`),
		regexp.MustCompile(`^could not resolve import\s+"([^"]+)"$`),
		regexp.MustCompile(`^file does not exist:\s*(.+)$`),
		regexp.MustCompile(`^file\s+"([^"]+)"\s+not found$`),
		regexp.MustCompile(`^open\s+([^:]+):\s*(?:file does not exist|no such file.*)$`),
		regexp.MustCompile(`^dependencies is missing import\s+"([^"]+)"$`),
	}
	reQZHCannotCreateDep     = regexp.MustCompile(`^cannot create File for\s+"([^"]+)":\s*missing dependency for\s+"([^"]+)"$`)
	reQZHAlreadyImported     = regexp.MustCompile(`^"([^"]+)"\s+was already imported at\s+(.+)$`)
	reQZHDupImport           = regexp.MustCompile(`^duplicate import\s+"([^"]+)"$`)
	reQZHUnknownReqType      = regexp.MustCompile(`^unknown request type\s+"?([^";]+?)"?(?:;\s*resolved to\s+(\S+)\s+which is not defined.*)?$`)
	reQZHUnknownRespType     = regexp.MustCompile(`^unknown response type\s+"?([^";]+?)"?(?:;\s*resolved to\s+(\S+)\s+which is not defined.*)?$`)
	reQZHUnknownExtendeeType = regexp.MustCompile(`^unknown extendee type\s+"?([^";]+?)"?(?:;\s*resolved to\s+(\S+)\s+which is not defined.*)?$`)
	reQZHUnknownType         = regexp.MustCompile(`^unknown type\s+"?([^";]+?)"?(?:;\s*resolved to\s+(\S+)\s+which is not defined.*)?$`)
	reQZHUnknownExt          = regexp.MustCompile(`^unknown extension\s+"?([^";]+?)"?(?:;\s*resolved to\s+(\S+)\s+which is not defined.*)?$`)
	reQZHNotDefined          = regexp.MustCompile(`^(?:(?:type|symbol)\s+)?"?([A-Za-z_][A-Za-z0-9_.]*)"?\s+is not defined$`)
	reQZHInvalidReqType      = regexp.MustCompile(`^invalid request type:\s*(\S+)\s+is\s+.+,\s*not a message$`)
	reQZHInvalidRespType     = regexp.MustCompile(`^invalid response type:\s*(\S+)\s+is\s+.+,\s*not a message$`)
	reQZHInvalidFieldType    = regexp.MustCompile(`^invalid type:\s*(\S+)\s+is\s+.+,\s*not a message or enum$`)
	reQZHInvalidExtendee     = regexp.MustCompile(`^extendee is invalid:\s*(\S+)\s+is\s+.+,\s*not a message$`)
	reQZHInvalidExt          = regexp.MustCompile(`^invalid extension:\s*(\S+)\s+is\s+.+$`)
	reQZHMultiElemInFile     = regexp.MustCompile(`^file\s+"([^"]+)"\s+contains multiple elements with the name\s+(.+)$`)
	reQZHDupFieldTag         = regexp.MustCompile(`^fields\s+(\S+)\s+and\s+(\S+)\s+both have the same tag\s+(\d+)$`)
	reQZHTagInRange          = regexp.MustCompile(`^field\s+(\S+)\s+is using tag\s+(\d+)\s+which is in (reserved|extension) range\s+(\d+)\s+to\s+(\d+)$`)
	reQZHFieldReservedName   = regexp.MustCompile(`^field\s+(\S+)\s+is using a reserved name$`)
	reQZHDupEnumVal          = regexp.MustCompile(`^values\s+(\S+)\s+and\s+(\S+)\s+both have the same numeric value\s+(-?\d+).*$`)
	reQZHTagExceedsMax       = regexp.MustCompile(`^tag number\s+(\d+)\s+is higher than max allowed tag number\s+\((\d+)\)$`)
	reQZHExtTagOutOfRange    = regexp.MustCompile(`^tag\s+(\d+)\s+is not in valid range for extended type\s+(.+)$`)
	reQZHCouldNotParse       = regexp.MustCompile(`^could not parse\s+(.+)$`)
	reQZHSyntaxUnexpectedExp = regexp.MustCompile(`^syntax error:\s*unexpected\s+(.+?),\s*(?:expecting|expected)\s+(.+)$`)
	reQZHSyntaxUnexpected    = regexp.MustCompile(`^syntax error:\s*unexpected\s+(.+)$`)
	reQZHSyntaxOther         = regexp.MustCompile(`^syntax error:\s*(.+)$`)
	reQZHExpecting           = regexp.MustCompile(`^(?:expecting|expected)\s+(.+)$`)
	reQZHUnexpected          = regexp.MustCompile(`^unexpected\s+(.+)$`)
	reQZHScopePrefix         = regexp.MustCompile(`^(field|extension|extendee of extension|method|message|enum|service|oneof)\s+([^:]+):\s*(.+)$`)
)

// FormatQuarantineReasonZH 将后端/编译器产生的隔离原因或语法解析错误转换为简洁自然的简体中文描述。
func FormatQuarantineReasonZH(raw string) string {
	return formatReasonZHDepth(raw, 0)
}

func formatReasonZHDepth(raw string, depth int) string {
	s := strings.TrimSpace(raw)
	if s == "" || depth > maxReasonZHDepth {
		return s
	}

	// 1. 外层结构化中文前缀（嵌套内部原因需继续翻译）
	if rest, ok := cutPrefixFold(s, "人工仲裁文件编译失败，请复核仲裁:"); ok {
		return "人工仲裁文件编译失败（请复核仲裁）：" + formatReasonZHDepth(rest, depth+1)
	}
	if rest, ok := cutPrefixFold(s, "符号冲突根因:"); ok {
		return "符号冲突根因：" + formatReasonZHDepth(rest, depth+1)
	}

	// 2. 流水线结构化原因标签
	if m := reQZHCascade.FindStringSubmatch(s); len(m) == 3 {
		dep := strings.TrimSpace(m[1])
		root := formatReasonZHDepth(m[2], depth+1)
		if root == "" {
			return fmt.Sprintf("受上游依赖连带隔离：依赖 %s 已隔离", dep)
		}
		return fmt.Sprintf("受上游依赖连带隔离：依赖 %s 已隔离（根因：%s）", dep, root)
	}
	if strings.EqualFold(s, "cascade-victim") {
		return "受上游依赖连带隔离"
	}

	if m := reQZHSuperseded.FindStringSubmatch(s); len(m) == 3 {
		repo := strings.TrimSpace(m[1])
		prev := strings.TrimSpace(m[2])
		if prev != "" {
			return fmt.Sprintf("已被有效副本取代：仓库 %s 已有正常副本（原原因：%s）", repo, formatReasonZHDepth(prev, depth+1))
		}
		return fmt.Sprintf("已被有效副本取代：仓库 %s 已有正常副本", repo)
	}
	if strings.EqualFold(s, "superseded-by-active-copy") {
		return "已被同路径有效副本取代"
	}

	if m := reQZHShadowCollision.FindStringSubmatch(s); len(m) == 3 {
		winner := strings.TrimSpace(m[1])
		sym := strings.TrimSpace(m[2])
		return fmt.Sprintf("影子副本符号冲突：符号 %q 与权威文件 %s 重复定义，已隔离本副本", sym, winner)
	}
	if strings.EqualFold(s, "shadow-symbol-collision") {
		return "影子副本符号冲突，已隔离本副本"
	}

	if m := reQZHGenuinelyMissing.FindStringSubmatch(s); len(m) == 2 {
		return fmt.Sprintf("依赖文件缺失：全平台所有仓库均未找到 %s", strings.TrimSpace(m[1]))
	}
	if m := reQZHGenuinelyMissAlt.FindStringSubmatch(s); len(m) == 2 {
		return fmt.Sprintf("依赖文件缺失：全平台所有仓库均未找到 %s", strings.TrimSpace(m[1]))
	}
	if strings.EqualFold(s, "genuinely-missing") {
		return "依赖文件缺失（全平台所有仓库均未找到）"
	}

	if m := reQZHUnresolvedAlias.FindStringSubmatch(s); len(m) == 3 {
		imp := strings.TrimSpace(m[1])
		cands := formatCandidatesZH(m[2])
		return fmt.Sprintf("导入路径存在多候选冲突：引用 %s 无法唯一匹配（候选：%s）", imp, cands)
	}
	if strings.EqualFold(s, "unresolved-alias") {
		return "导入路径存在多候选冲突，无法自动唯一匹配"
	}

	if rest, ok := cutPrefixFold(s, "INTRA_BUNDLE_PATH_CONFLICT:"); ok {
		cleaned := strings.TrimSpace(rest)
		cleaned = strings.ReplaceAll(cleaned, "同 Bundle ", "同契约包")
		cleaned = strings.ReplaceAll(cleaned, "同 Bundle", "同契约包")
		return "同契约包路径冲突：" + cleaned
	}
	if strings.EqualFold(s, "INTRA_BUNDLE_PATH_CONFLICT") {
		return "同契约包路径冲突"
	}
	if rest, ok := cutPrefixFold(s, "INTRA_REPO_PATH_CONFLICT:"); ok {
		return "同仓库路径冲突：" + strings.TrimSpace(rest)
	}
	if rest, ok := cutPrefixFold(s, "FILE_QUARANTINED:"); ok {
		return "治理规则人工隔离：" + strings.TrimSpace(rest)
	}
	if rest, ok := cutPrefixFold(s, "PARSE_FAILED:"); ok {
		return "语法解析失败：" + formatReasonZHDepth(rest, depth+1)
	}
	if rest, ok := cutPrefixFold(s, "COLLECT_QUARANTINED:"); ok {
		return "采集阶段隔离：" + strings.TrimSpace(rest)
	}
	if rest, ok := cutPrefixFold(s, "BUNDLE_UNMATCHED:"); ok {
		return "未匹配契约包：" + strings.TrimSpace(rest)
	}
	if strings.EqualFold(s, "LFS_POINTER") || strings.HasPrefix(strings.ToUpper(s), "LFS_POINTER:") {
		return "Git LFS 指针文件（非真实 Proto 源码）"
	}

	// 3. 阶段枚举常量兜底
	switch strings.ToUpper(s) {
	case "NORMALIZE":
		return "清洗规范化阶段已隔离"
	case "RECONCILE_R8":
		return "全池编译收敛阶段已隔离"
	case "COLLECT":
		return "仓库采集阶段已隔离"
	}

	// 4. 行号/列号前缀（L12:34 <msg> / L12: <msg>）
	if m := reQZHLineColPrefix.FindStringSubmatch(s); len(m) == 4 {
		return fmt.Sprintf("第 %s 行第 %s 列：%s", m[1], m[2], formatReasonZHDepth(m[3], depth+1))
	}
	if m := reQZHLineOnlyPrefix.FindStringSubmatch(s); len(m) == 3 {
		return fmt.Sprintf("第 %s 行：%s", m[1], formatReasonZHDepth(m[2], depth+1))
	}

	// 5. 编译器/解析器报错模板
	return translateCompilerMessageZH(s)
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) {
		return "", false
	}
	if strings.EqualFold(s[:len(prefix)], prefix) {
		return strings.TrimSpace(s[len(prefix):]), true
	}
	return "", false
}

func formatCandidatesZH(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return s
	}
	return reQZHCandidatesMore.ReplaceAllString(s, "等（另含 $1 个候选）")
}

func translateCompilerMessageZH(msg string) string {
	s := strings.TrimSpace(msg)
	if s == "" {
		return s
	}

	// 若带有常见作用域前缀（如 "field foo: ..." / "method Bar.Call: ..." / "file: ..."），提取后统一拼接中文前缀
	scopePrefixZH := ""
	body := s
	if rest, ok := cutPrefixFold(s, "file:"); ok {
		scopePrefixZH = "文件"
		body = rest
	} else if m := reQZHScopePrefix.FindStringSubmatch(s); len(m) == 4 {
		kindZH := translateScopeKindZH(m[1])
		if kindZH != "" {
			scopePrefixZH = fmt.Sprintf("%s %s ", kindZH, strings.TrimSpace(m[2]))
			body = strings.TrimSpace(m[3])
		}
	}

	if translated, ok := translateCompilerBodyZH(body, scopePrefixZH); ok {
		return translated
	}
	if scopePrefixZH != "" {
		return strings.TrimSpace(scopePrefixZH) + "：" + body
	}
	return s
}

func translateScopeKindZH(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "field":
		return "字段"
	case "extension":
		return "扩展字段"
	case "extendee of extension":
		return "被扩展类型（扩展"
	case "method":
		return "方法"
	case "message":
		return "消息"
	case "enum":
		return "枚举"
	case "service":
		return "服务"
	case "oneof":
		return "oneof"
	default:
		return ""
	}
}

func formatScopeHead(scopePrefixZH string) string {
	trimmed := strings.TrimSpace(scopePrefixZH)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "被扩展类型（扩展 ") {
		return trimmed + "）"
	}
	if trimmed == "文件" {
		return "当前文件"
	}
	return trimmed
}

func translateCompilerBodyZH(body, scopePrefixZH string) (string, bool) {
	scopeHead := formatScopeHead(scopePrefixZH)
	withScope := func(text string) string {
		if scopeHead == "" {
			return text
		}
		return scopeHead + "：" + text
	}

	if m := reQZHAlreadyDefinedLoc.FindStringSubmatch(body); len(m) >= 3 {
		sym := m[1]
		loc := strings.TrimSpace(m[2])
		suffix := ""
		if len(m) >= 4 {
			suffix = strings.TrimSpace(m[3])
		}
		if suffix != "" {
			return withScope(fmt.Sprintf("符号 %q 重复定义（首次定义位置：%s；%s）", sym, loc, suffix)), true
		}
		return withScope(fmt.Sprintf("符号 %q 重复定义（首次定义位置：%s）", sym, loc)), true
	}
	if m := reQZHAlreadyDefinedGen.FindStringSubmatch(body); len(m) >= 2 {
		return withScope(fmt.Sprintf("符号 %q 重复定义", m[1])), true
	}

	if m := reQZHImportCycle.FindStringSubmatch(body); len(m) == 2 {
		return withScope(fmt.Sprintf("检测到循环导入：文件 %s 间接导入了自身", strings.TrimSpace(m[1]))), true
	}

	for _, re := range reQZHMissingImport {
		if m := re.FindStringSubmatch(body); len(m) == 2 {
			return withScope(fmt.Sprintf("找不到导入文件 %q", strings.TrimSpace(m[1]))), true
		}
	}
	if m := reQZHCannotCreateDep.FindStringSubmatch(body); len(m) == 3 {
		return withScope(fmt.Sprintf("文件 %q 缺少依赖文件 %q", m[1], m[2])), true
	}

	if m := reQZHAlreadyImported.FindStringSubmatch(body); len(m) == 3 {
		return withScope(fmt.Sprintf("文件 %q 重复导入（首次导入位置：%s）", m[1], strings.TrimSpace(m[2]))), true
	}
	if m := reQZHDupImport.FindStringSubmatch(body); len(m) == 2 {
		return withScope(fmt.Sprintf("重复导入文件 %q", m[1])), true
	}

	if m := reQZHUnknownReqType.FindStringSubmatch(body); len(m) >= 2 {
		tName := strings.TrimSpace(m[1])
		if len(m) >= 3 && strings.TrimSpace(m[2]) != "" {
			return withScope(fmt.Sprintf("引用了未定义的请求类型 %q（解析为 %s 但未定义）", tName, strings.TrimSpace(m[2]))), true
		}
		return withScope(fmt.Sprintf("引用了未定义的请求类型 %q", tName)), true
	}
	if m := reQZHUnknownRespType.FindStringSubmatch(body); len(m) >= 2 {
		tName := strings.TrimSpace(m[1])
		if len(m) >= 3 && strings.TrimSpace(m[2]) != "" {
			return withScope(fmt.Sprintf("引用了未定义的响应类型 %q（解析为 %s 但未定义）", tName, strings.TrimSpace(m[2]))), true
		}
		return withScope(fmt.Sprintf("引用了未定义的响应类型 %q", tName)), true
	}
	if m := reQZHUnknownExtendeeType.FindStringSubmatch(body); len(m) >= 2 {
		tName := strings.TrimSpace(m[1])
		if len(m) >= 3 && strings.TrimSpace(m[2]) != "" {
			return withScope(fmt.Sprintf("引用了未定义的被扩展类型 %q（解析为 %s 但未定义）", tName, strings.TrimSpace(m[2]))), true
		}
		return withScope(fmt.Sprintf("引用了未定义的被扩展类型 %q", tName)), true
	}
	if m := reQZHUnknownType.FindStringSubmatch(body); len(m) >= 2 {
		tName := strings.TrimSpace(m[1])
		if len(m) >= 3 && strings.TrimSpace(m[2]) != "" {
			return withScope(fmt.Sprintf("引用了未定义的类型 %q（解析为 %s 但未定义）", tName, strings.TrimSpace(m[2]))), true
		}
		return withScope(fmt.Sprintf("引用了未定义的类型 %q", tName)), true
	}
	if m := reQZHUnknownExt.FindStringSubmatch(body); len(m) >= 2 {
		tName := strings.TrimSpace(m[1])
		if len(m) >= 3 && strings.TrimSpace(m[2]) != "" {
			return withScope(fmt.Sprintf("引用了未定义的扩展 %q（解析为 %s 但未定义）", tName, strings.TrimSpace(m[2]))), true
		}
		return withScope(fmt.Sprintf("引用了未定义的扩展 %q", tName)), true
	}
	if m := reQZHNotDefined.FindStringSubmatch(body); len(m) == 2 {
		return withScope(fmt.Sprintf("符号 %q 未定义", m[1])), true
	}

	if m := reQZHInvalidReqType.FindStringSubmatch(body); len(m) == 2 {
		return withScope(fmt.Sprintf("请求类型无效：%s 不是消息（message）类型", m[1])), true
	}
	if m := reQZHInvalidRespType.FindStringSubmatch(body); len(m) == 2 {
		return withScope(fmt.Sprintf("响应类型无效：%s 不是消息（message）类型", m[1])), true
	}
	if m := reQZHInvalidFieldType.FindStringSubmatch(body); len(m) == 2 {
		return withScope(fmt.Sprintf("字段类型无效：%s 不是消息（message）或枚举（enum）类型", m[1])), true
	}
	if m := reQZHInvalidExtendee.FindStringSubmatch(body); len(m) == 2 {
		return withScope(fmt.Sprintf("被扩展目标无效：%s 不是消息（message）类型", m[1])), true
	}
	if m := reQZHInvalidExt.FindStringSubmatch(body); len(m) == 2 {
		return withScope(fmt.Sprintf("扩展定义无效：%s 不是合法扩展字段", m[1])), true
	}

	if m := reQZHMultiElemInFile.FindStringSubmatch(body); len(m) == 3 {
		return withScope(fmt.Sprintf("文件 %q 中存在多个同名元素 %s", m[1], strings.TrimSpace(m[2]))), true
	}
	if m := reQZHDupFieldTag.FindStringSubmatch(body); len(m) == 4 {
		return withScope(fmt.Sprintf("字段 %s 与 %s 使用了重复的字段编号 %s", m[1], m[2], m[3])), true
	}
	if m := reQZHTagInRange.FindStringSubmatch(body); len(m) == 6 {
		rangeKind := "保留"
		if m[3] == "extension" {
			rangeKind = "扩展"
		}
		return withScope(fmt.Sprintf("字段 %s 使用了编号 %s，该编号位于%s区间（%s 到 %s）", m[1], m[2], rangeKind, m[4], m[5])), true
	}
	if m := reQZHFieldReservedName.FindStringSubmatch(body); len(m) == 2 {
		return withScope(fmt.Sprintf("字段 %s 使用了保留名称", m[1])), true
	}
	if m := reQZHDupEnumVal.FindStringSubmatch(body); len(m) == 4 {
		return withScope(fmt.Sprintf("枚举值 %s 与 %s 使用了相同的数值 %s（如需别名请设置 allow_alias = true）", m[1], m[2], m[3])), true
	}
	if m := reQZHTagExceedsMax.FindStringSubmatch(body); len(m) == 3 {
		return withScope(fmt.Sprintf("字段编号 %s 超过允许的最大值（%s）", m[1], m[2])), true
	}
	if m := reQZHExtTagOutOfRange.FindStringSubmatch(body); len(m) == 3 {
		return withScope(fmt.Sprintf("扩展字段编号 %s 不在被扩展类型 %s 允许的扩展范围内", m[1], strings.TrimSpace(m[2]))), true
	}

	lower := strings.ToLower(body)
	switch {
	case strings.Contains(lower, "files should have only one package declaration") || strings.Contains(lower, "multiple package"):
		return withScope("一个文件只能包含一个 package 声明"), true
	case strings.Contains(lower, `syntax value must be "proto2" or "proto3"`):
		return withScope(`syntax 声明值必须为 "proto2" 或 "proto3"`), true
	case strings.Contains(lower, "enums must define at least one value"):
		return withScope("枚举必须至少定义一个枚举值"), true
	case strings.Contains(lower, "proto3 requires that first value of enum have numeric value zero"):
		return withScope("proto3 要求枚举的第一个值必须为 0"), true
	case strings.Contains(lower, "allow_alias is true but no values are aliases"):
		return withScope("已开启 allow_alias，但未定义重复数值的别名"), true
	case strings.Contains(lower, "label 'required' is not allowed in proto3"):
		return withScope("proto3 或 editions 不允许使用 required 修饰符"), true
	case strings.Contains(lower, "default values are not allowed in proto3"):
		return withScope("proto3 不允许设置字段默认值（default）"), true
	case strings.Contains(lower, "field has no label; proto2 requires explicit 'optional' label"):
		return withScope("proto2 字段必须显式声明 optional/required/repeated 修饰符"), true
	case strings.Contains(lower, "extension fields cannot be 'required'"):
		return withScope("扩展字段不能使用 required 修饰符"), true
	case strings.Contains(lower, "extension ranges are not allowed in proto3"):
		return withScope("proto3 不允许定义 extensions 扩展范围"), true
	case strings.Contains(lower, "groups are not allowed in proto3 or editions"):
		return withScope("proto3 或 editions 不允许使用 group 语法"), true
	case strings.Contains(lower, "extend blocks in proto3 can only be used to define custom options"):
		return withScope("proto3 中 extend 块仅可用于定义自定义 option"), true
	case strings.Contains(lower, "missing field tag number"):
		return withScope("缺少字段编号"), true
	case strings.Contains(lower, "oneof must contain at least one field"):
		return withScope("oneof 块中必须至少包含一个字段"), true
	case strings.Contains(lower, "extend sections must define at least one extension"):
		return withScope("extend 块中必须至少定义一个扩展字段"), true
	case strings.Contains(lower, "syntax error: unexpected eof") || lower == "unexpected eof":
		return withScope("语法错误：文件意外结束（EOF）"), true
	case strings.Contains(lower, "unterminated string literal"):
		return withScope("语法错误：存在未闭合的字符串字面量"), true
	case strings.Contains(lower, "unterminated block comment"):
		return withScope("语法错误：存在未闭合的块注释"), true
	case strings.Contains(lower, "invalid syntax"):
		return withScope("语法格式无效"), true
	case strings.Contains(lower, "invalid number"):
		return withScope("数字字面量格式无效"), true
	case strings.Contains(lower, "invalid escape"):
		return withScope("字符串转义序列无效"), true
	case strings.Contains(lower, "invalid unicode"):
		return withScope("Unicode 转义编码无效"), true
	}

	if m := reQZHCouldNotParse.FindStringSubmatch(body); len(m) == 2 {
		return withScope(fmt.Sprintf("无法解析 %s", strings.TrimSpace(m[1]))), true
	}
	if m := reQZHSyntaxUnexpectedExp.FindStringSubmatch(body); len(m) == 3 {
		return withScope(fmt.Sprintf("语法错误：意外的 %s，期望 %s", strings.TrimSpace(m[1]), strings.TrimSpace(m[2]))), true
	}
	if m := reQZHSyntaxUnexpected.FindStringSubmatch(body); len(m) == 2 {
		return withScope(fmt.Sprintf("语法错误：意外的 %s", strings.TrimSpace(m[1]))), true
	}
	if m := reQZHSyntaxOther.FindStringSubmatch(body); len(m) == 2 {
		return withScope(fmt.Sprintf("语法错误：%s", strings.TrimSpace(m[1]))), true
	}
	if m := reQZHExpecting.FindStringSubmatch(body); len(m) == 2 {
		return withScope(fmt.Sprintf("语法错误：期望 %s", strings.TrimSpace(m[1]))), true
	}
	if m := reQZHUnexpected.FindStringSubmatch(body); len(m) == 2 {
		return withScope(fmt.Sprintf("语法错误：意外的 %s", strings.TrimSpace(m[1]))), true
	}

	return "", false
}
