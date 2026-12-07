package remediation

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"code-contract/internal/server/linter"
	"code-contract/models"

	"gorm.io/gorm"
)

const maxManualFindingSamples = 10

// RemediationSpecRuleAllowlist 定义允许桥接进入「源码整改建议」的静态规范白名单（方案 A：低打扰，仅保留直接导致编译失败的硬伤）。
var RemediationSpecRuleAllowlist = []string{
	"FIELD_CASE_INSENSITIVE_UNIQUE",
}

func normalizeProtoBytesForLinter(raw []byte) string {
	s := strings.TrimPrefix(string(raw), "\xEF\xBB\xBF")
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// EvaluateProtoSpecManualFindings 将白名单内静态检查规则评估结果桥接为 Wave 1 人工整改待办（按规则×文件聚合），
// 同时遵守规则级 exemption_rule 与仓库级 repo_normalize_config_json 双层豁免。
func EvaluateProtoSpecManualFindings(
	ctx context.Context,
	db *gorm.DB,
	gitRepoID uint64,
	sources []linter.SourceInput,
	filter repoNormalizeFilter,
) ([]ManualFindingDTO, error) {
	if db == nil || len(sources) == 0 || len(RemediationSpecRuleAllowlist) == 0 {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	filteredSources := make([]linter.SourceInput, 0, len(sources))
	for _, src := range sources {
		if strings.TrimSpace(src.ProtoFile) == "" || strings.TrimSpace(src.Content) == "" {
			continue
		}
		if filter.isFileExempt(src.ProtoFile) {
			continue
		}
		filteredSources = append(filteredSources, src)
	}
	if len(filteredSources) == 0 {
		return nil, nil
	}

	var rules []models.CheckRule
	if err := db.WithContext(ctx).
		Where("is_enabled = ? AND rule_code IN ?", true, RemediationSpecRuleAllowlist).
		Order("is_builtin DESC, id ASC").
		Find(&rules).Error; err != nil {
		return nil, err
	}
	if len(rules) == 0 {
		return nil, nil
	}

	evalOut, err := linter.EvaluateSources(ctx, rules, nil, filteredSources, linter.EvaluateOptions{
		TriggerSource:     models.TriggerSourceManual,
		IncludeDuplicates: false,
		IncludeLLM:        false,
	})
	if err != nil {
		return nil, err
	}
	if evalOut == nil || len(evalOut.Violations) == 0 {
		return nil, nil
	}

	filtered := make([]models.CheckViolation, 0, len(evalOut.Violations))
	for _, v := range evalOut.Violations {
		if filter.isRuleDisabled(v.RuleCode) || filter.isRuleDisabled(SpecRuleIDPrefix+v.RuleCode) {
			continue
		}
		filtered = append(filtered, v)
	}
	if len(filtered) == 0 {
		return nil, nil
	}

	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].ProtoFile != filtered[j].ProtoFile {
			return filtered[i].ProtoFile < filtered[j].ProtoFile
		}
		if filtered[i].RuleCode != filtered[j].RuleCode {
			return filtered[i].RuleCode < filtered[j].RuleCode
		}
		if filtered[i].FileLine != filtered[j].FileLine {
			return filtered[i].FileLine < filtered[j].FileLine
		}
		if filtered[i].SymbolPath != filtered[j].SymbolPath {
			return filtered[i].SymbolPath < filtered[j].SymbolPath
		}
		return filtered[i].Message < filtered[j].Message
	})

	type groupKey struct {
		filePath string
		ruleCode string
	}
	groups := make(map[groupKey][]models.CheckViolation)
	orderedKeys := make([]groupKey, 0)
	for _, v := range filtered {
		k := groupKey{filePath: v.ProtoFile, ruleCode: v.RuleCode}
		if _, exists := groups[k]; !exists {
			orderedKeys = append(orderedKeys, k)
		}
		groups[k] = append(groups[k], v)
	}

	out := make([]ManualFindingDTO, 0, len(orderedKeys))
	for _, k := range orderedKeys {
		items := groups[k]
		first := items[0]
		count := len(items)
		specRuleID := SpecRuleIDPrefix + k.ruleCode
		riskLevel, impactNote := specRuleRiskAndImpact(k.ruleCode)

		symbolPath := first.SymbolPath
		msg := first.Message
		suggestion := first.Suggestion
		var samples []ManualFindingDetail

		if count > 1 {
			if symbolPath != "" {
				symbolPath = fmt.Sprintf("%s 等 %d 处", symbolPath, count)
			} else {
				symbolPath = fmt.Sprintf("共 %d 处", count)
			}
			msg = fmt.Sprintf("同文件共发现 %d 处不符合规范：%s", count, first.Message)
			if suggestion != "" {
				suggestion = fmt.Sprintf("%s（同文件共 %d 处，详见明细样例）", suggestion, count)
			}
			limit := count
			if limit > maxManualFindingSamples {
				limit = maxManualFindingSamples
			}
			samples = make([]ManualFindingDetail, 0, limit)
			for _, it := range items[:limit] {
				samples = append(samples, ManualFindingDetail{
					Line:       it.FileLine,
					SymbolPath: it.SymbolPath,
					Message:    it.Message,
					Suggestion: it.Suggestion,
				})
			}
		}

		out = append(out, ManualFindingDTO{
			FindingID:       ComputeManualFindingID(gitRepoID, specRuleID, k.filePath, "proto_spec"),
			RuleID:          specRuleID,
			RiskLevel:       riskLevel,
			FilePath:        k.filePath,
			Message:         msg,
			Line:            first.FileLine,
			SymbolPath:      symbolPath,
			Suggestion:      suggestion,
			ImpactNote:      impactNote,
			OccurrenceCount: count,
			Samples:         samples,
			Source:          ManualFindingSourceProtoSpec,
			VerifyStatus:    models.RemediationVerifyUnverified,
		})
	}

	return out, nil
}

func specRuleRiskAndImpact(ruleCode string) (string, string) {
	switch ruleCode {
	case "PKG_NAMING":
		return models.RemediationRiskL3ManualOnly, "修改 package 将变更 C++ namespace 及线上 CROS RPC 服务全名，属于破坏性变更，需协同上下游评估"
	case "ENUM_FIRST_VALUE_ZERO":
		return models.RemediationRiskL3ManualOnly, "修改 proto2 枚举首项为 0 将改变未赋值默认值语义，须评估存量序列化兼容性"
	case "FIELD_CASE_INSENSITIVE_UNIQUE":
		return models.RemediationRiskL2BuildImpact, "protoc 生成 C++ 访问器统一转为小写，重名字段会导致 C++ 编译期重定义失败"
	case "FIELD_CAMEL_CASE":
		return models.RemediationRiskL2BuildImpact, "不影响 Wire Tag 二进制编码，但会变更 C++ 生成访问器名称，业务代码须同步改写"
	case "FILE_NAMING", "SVC_SINGLE_PER_FILE", "DD_FILE_NO_SERVICE", "DD_FILE_NO_REQ_RPL":
		return models.RemediationRiskL2BuildImpact, "影响 C++ #include \"*.pb.h\" 路径与 CMake/Makefile 构建配置，需业务仓协同调整"
	case "ENUM_NO_MIN_MAX_PLACEHOLDER", "ENUM_ZERO_UNSPECIFIED", "ENUM_UPPER_SNAKE_WITH_PREFIX", "ENUM_PASCAL_CASE",
		"SVC_PASCAL_CASE", "RPC_PASCAL_CASE", "MSG_PASCAL_CASE":
		return models.RemediationRiskL2BuildImpact, "变更枚举或接口生成符号名，直接引用该符号的 C++ 业务代码需同步修改"
	default:
		return models.RemediationRiskL2BuildImpact, "需结合业务语义人工补充注释或替换标准词汇词根"
	}
}
