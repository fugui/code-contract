package agentproto

import (
	"regexp"
	"strings"
)

// MaxRuntimeServiceNameBytes CROS RPC 与 CSG 64B 服务名缓冲区的最大有效字节长度（63B + '\0'）
const MaxRuntimeServiceNameBytes = 63

var runtimePIDSuffixPattern = regexp.MustCompile(`^(.+-\d+)-(\d+)$`)

// ParsedServiceName 描述现网「<服务名>-<实例名>」运行期服务名的结构化拆解结果
type ParsedServiceName struct {
	Raw               string // 原始输入字符串
	Normalized        string // 剥离末尾 -<instIdx>-<pid> 中 PID 后的稳定运行期名
	BaseServiceName   string // 首个 '-' 之前（服务名部分，例如 PaymentService 或 demo.account.AccountService）
	ShortServiceName  string // BaseServiceName 最后一个 '.' 之后（例如 PaymentService 或 AccountService）
	InstanceName      string // 首个 '-' 之后（实例名部分，例如 LocalAccountService、WeChat、CN-01）
	HasInstanceSuffix bool   // 是否满足非空 BaseServiceName + '-' + 非空 InstanceName
	IsFullProtoFormat bool   // BaseServiceName 是否包含 '.'（即符合 {package}.{service} 形态）
	IsDefaultInstance bool   // InstanceName 是否忽略大小写等于 ShortServiceName（如 AccountService-AccountService）
}

// StripRuntimePIDSuffix 裁剪空白并剥离末尾 -<instIdx>-<pid> 中的 PID 后缀
func StripRuntimePIDSuffix(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if m := runtimePIDSuffixPattern.FindStringSubmatch(trimmed); len(m) == 3 {
		return m[1]
	}
	return trimmed
}

// ParseRuntimeServiceName 按现网「<服务名>-<实例名>」规范拆解运行期服务名
func ParseRuntimeServiceName(raw string) ParsedServiceName {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ParsedServiceName{}
	}

	normalized := StripRuntimePIDSuffix(trimmed)

	baseName := normalized
	instanceName := ""
	hasInstanceSuffix := false
	if idx := strings.IndexByte(normalized, '-'); idx > 0 && idx < len(normalized)-1 {
		baseName = normalized[:idx]
		instanceName = normalized[idx+1:]
		hasInstanceSuffix = true
	}

	shortName := baseName
	if dotIdx := strings.LastIndexByte(baseName, '.'); dotIdx >= 0 && dotIdx+1 < len(baseName) {
		shortName = baseName[dotIdx+1:]
	}

	isFullProto := strings.Contains(baseName, ".") &&
		!strings.HasPrefix(baseName, ".") &&
		!strings.HasSuffix(baseName, ".") &&
		!strings.Contains(baseName, "..") &&
		!strings.ContainsAny(baseName, " \t\r\n")

	isDefaultInstance := hasInstanceSuffix &&
		shortName != "" &&
		strings.EqualFold(instanceName, shortName)

	return ParsedServiceName{
		Raw:               raw,
		Normalized:        normalized,
		BaseServiceName:   baseName,
		ShortServiceName:  shortName,
		InstanceName:      instanceName,
		HasInstanceSuffix: hasInstanceSuffix,
		IsFullProtoFormat: isFullProto,
		IsDefaultInstance: isDefaultInstance,
	}
}
