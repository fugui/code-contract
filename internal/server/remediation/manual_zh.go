package remediation

import (
	"fmt"
	"regexp"
	"strings"

	"code-contract/internal/server/protodiag"
	"code-contract/models"
)

var (
	reLegacySyntaxPrecheckMsg = regexp.MustCompile(`^(?:文件包含无法通过自动卫生修复解决的语法或非标扩展错误|单文件语法预检未通过)（(.+)），(?:已转为人工处理|已撤销自动卫生修改并转为人工处理)$`)
)

const (
	defaultSyntaxPrecheckSuggestion = "请按提示行号排查并修复 .proto 语法错误后重新提交"
	defaultInvalidPkgSuggestion     = "请将 package 改为仅包含小写字母、数字、下划线和点号（.）的规范包名"
	defaultPkgConflictSuggestion    = "请核对同文件内的多条 package 声明，仅保留一条权威包名声明"
)

// BuildQuarantineFinding 构造带有简体中文原因与处置建议的 R8_QUARANTINE 人工待办项。
func BuildQuarantineFinding(gitRepoID uint64, filePath, rawReason string) ManualFindingDTO {
	raw := strings.TrimSpace(rawReason)
	return ManualFindingDTO{
		FindingID:    ComputeManualFindingID(gitRepoID, "R8_QUARANTINE", filePath, raw),
		RuleID:       "R8_QUARANTINE",
		RiskLevel:    models.RemediationRiskL3ManualOnly,
		FilePath:     filePath,
		Message:      protodiag.FormatQuarantineReasonZH(raw),
		Suggestion:   BuildQuarantineSuggestionZH(raw),
		Source:       ManualFindingSourcePipeline,
		VerifyStatus: models.RemediationVerifyUnverified,
	}
}

// BuildSyntaxPrecheckFinding 构造带有简体中文语法诊断与处置建议的 L3_SYNTAX_PRECHECK_FAILED 人工待办项。
func BuildSyntaxPrecheckFinding(gitRepoID uint64, filePath, syntaxErr string) ManualFindingDTO {
	translated := protodiag.FormatQuarantineReasonZH(strings.TrimSpace(syntaxErr))
	if translated == "" {
		translated = "存在无法自动解析的语法错误"
	}
	return ManualFindingDTO{
		FindingID:    ComputeManualFindingID(gitRepoID, "L3_SYNTAX_PRECHECK_FAILED", filePath, syntaxErr),
		RuleID:       "L3_SYNTAX_PRECHECK_FAILED",
		RiskLevel:    models.RemediationRiskL3ManualOnly,
		FilePath:     filePath,
		Message:      fmt.Sprintf("单文件语法预检未通过（%s），已撤销自动卫生修改并转为人工处理", translated),
		Suggestion:   defaultSyntaxPrecheckSuggestion,
		Source:       ManualFindingSourcePipeline,
		VerifyStatus: models.RemediationVerifyUnverified,
	}
}

// BuildQuarantineSuggestionZH 根据流水线隔离根因生成可执行的简体中文处置建议。
func BuildQuarantineSuggestionZH(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(lower, "genuinely-missing") ||
		strings.Contains(lower, "file does not exist") ||
		strings.Contains(lower, "not found") ||
		strings.Contains(lower, "依赖文件缺失") ||
		strings.Contains(lower, "找不到导入文件"):
		return "请确认被导入文件是否位于本仓或依赖仓，补齐对应 .proto 文件或修正 import 路径后重新同步"
	case strings.Contains(lower, "shadow-symbol-collision") ||
		strings.Contains(lower, "already defined") ||
		strings.Contains(lower, "影子副本符号冲突") ||
		strings.Contains(lower, "重复定义"):
		return "同一符号已在权威文件中定义，请移除本仓重复的影子副本，或统一改为 import 引用权威文件"
	case strings.Contains(lower, "cascade-victim") ||
		strings.Contains(lower, "受上游依赖连带隔离"):
		return "当前文件因引用了已隔离的上游依赖而受连带影响，请先修复或解除对应上游依赖文件的隔离状态"
	case strings.Contains(lower, "unresolved-alias") ||
		strings.Contains(lower, "导入路径存在多候选冲突"):
		return "存在多个同名候选文件导致无法唯一解析 import，请补充更精确的导入路径或清理冗余副本"
	case strings.Contains(lower, "superseded-by-active-copy") ||
		strings.Contains(lower, "已被有效副本取代") ||
		strings.Contains(lower, "已被同路径有效副本取代"):
		return "平台已采纳其他仓库中的权威有效副本，请核对并清理本仓陈旧或失效的副本文件"
	case strings.Contains(lower, "intra_bundle_path_conflict") ||
		strings.Contains(lower, "intra_repo_path_conflict") ||
		strings.Contains(lower, "同契约包路径冲突") ||
		strings.Contains(lower, "同仓库路径冲突"):
		return "同包或同仓内存在路径冲突的多个源文件，请调整目录层级或剔除冗余重复文件"
	case strings.Contains(lower, "lfs_pointer") ||
		strings.Contains(lower, "git lfs 指针"):
		return "当前文件为 Git LFS 指针占位符，请拉取真实文件内容并提交实体源码，或在治理配置中豁免"
	case strings.Contains(lower, "parse_failed") ||
		strings.Contains(lower, "syntax error") ||
		strings.Contains(lower, "语法解析失败") ||
		strings.Contains(lower, "语法错误"):
		return defaultSyntaxPrecheckSuggestion
	case strings.Contains(lower, "file_quarantined") ||
		strings.Contains(lower, "治理规则人工隔离"):
		return "该文件已在仓库治理配置中标记为人工隔离，如需纳入治理请先复核并移出隔离清单"
	default:
		return "请结合契约流水线隔离详情核对依赖、符号冲突或语法问题后人工调整"
	}
}

// LocalizeManualFindingZH 对单个 ManualFindingDTO 执行幂等简体中文化兜底（兼容历史已落库英文记录）。
func LocalizeManualFindingZH(mf ManualFindingDTO) ManualFindingDTO {
	out := mf
	if len(mf.Samples) > 0 {
		out.Samples = make([]ManualFindingDetail, len(mf.Samples))
		for i, smp := range mf.Samples {
			out.Samples[i] = smp
			if strings.TrimSpace(smp.Message) != "" {
				out.Samples[i].Message = protodiag.FormatQuarantineReasonZH(smp.Message)
			}
		}
	}

	switch out.RuleID {
	case "R8_QUARANTINE":
		orig := strings.TrimSpace(out.Message)
		if orig != "" {
			out.Message = protodiag.FormatQuarantineReasonZH(orig)
		}
		if strings.TrimSpace(out.Suggestion) == "" {
			out.Suggestion = BuildQuarantineSuggestionZH(orig)
		}
	case "L3_SYNTAX_PRECHECK_FAILED":
		orig := strings.TrimSpace(out.Message)
		if m := reLegacySyntaxPrecheckMsg.FindStringSubmatch(orig); len(m) == 2 {
			innerZH := protodiag.FormatQuarantineReasonZH(strings.TrimSpace(m[1]))
			out.Message = fmt.Sprintf("单文件语法预检未通过（%s），已撤销自动卫生修改并转为人工处理", innerZH)
		} else if orig != "" {
			if translated := protodiag.FormatQuarantineReasonZH(orig); translated != orig {
				out.Message = fmt.Sprintf("单文件语法预检未通过（%s），已撤销自动卫生修改并转为人工处理", translated)
			}
		}
		if strings.TrimSpace(out.Suggestion) == "" {
			out.Suggestion = defaultSyntaxPrecheckSuggestion
		}
	case "NORM-003_INVALID_PACKAGE":
		out.Message = strings.ReplaceAll(out.Message, "C++ namespace", "C++ 命名空间")
		out.Message = strings.ReplaceAll(out.Message, "（Wave 3）", "")
		if strings.TrimSpace(out.Suggestion) == "" {
			out.Suggestion = defaultInvalidPkgSuggestion
		}
	case "NORM-003_PACKAGE_CONFLICT":
		if strings.TrimSpace(out.Suggestion) == "" {
			out.Suggestion = defaultPkgConflictSuggestion
		}
	}
	return out
}

// LocalizeManualFindingsZH 返回简体中文化后的 ManualFindingDTO 新切片副本，不篡改原始切片。
func LocalizeManualFindingsZH(list []ManualFindingDTO) []ManualFindingDTO {
	if len(list) == 0 {
		return list
	}
	out := make([]ManualFindingDTO, len(list))
	for i, item := range list {
		out[i] = LocalizeManualFindingZH(item)
	}
	return out
}
