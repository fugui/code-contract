package remediation

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"code-contract/models"

	"github.com/bufbuild/protocompile/parser"
	"github.com/bufbuild/protocompile/reporter"
	"gorm.io/datatypes"
)

var (
	reSyntaxDecl      = regexp.MustCompile(`(?m)^\s*syntax\s*=\s*["']proto[23]["']\s*;`)
	reImportStmt      = regexp.MustCompile(`^(\s*import\s+(?:public\s+|weak\s+)?)["']([^"']+)["'](\s*;?\s*(?://.*)?)$`)
	reImportWithMod   = regexp.MustCompile(`^\s*import\s+(?:(public|weak)\s+)?["']([^"']+)["']`)
	rePackageStmt     = regexp.MustCompile(`^(\s*package\s+)([^;]+)(;\s*(?://.*)?)$`)
	reInvalidPkgChar  = regexp.MustCompile(`[^A-Za-z0-9_.]`)
	reUServiceHeader  = regexp.MustCompile(`(?i)^\s*uService\s+[A-Za-z_][A-Za-z0-9_]*\s*\{?`)
	rePreprocessor    = regexp.MustCompile(`^\s*#\s*(include|define|undef|ifdef|ifndef|if|else|elif|endif|pragma)\b`)
	reDophiMacro      = regexp.MustCompile(`^\s*(DOPHI_DECLARE_MESSAGE|DOPHI_EXPORT|DECLARE_MSG|END_DECLARE_MSG)\b.*$`)
	reUnifiedHunkHead = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)
)

// ComputeGitBlobSHA 按 Git 对象格式 (sha1("blob <len>\0<content>")) 计算 40 位小写十六进制 SHA-1。
func ComputeGitBlobSHA(content []byte) string {
	h := sha1.New()
	h.Write([]byte("blob "))
	h.Write([]byte(strconv.Itoa(len(content))))
	h.Write([]byte{0})
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

// ComputePlanItemID 生成同仓同规则同文件稳定确定性条目 ID。
func ComputePlanItemID(gitRepoID uint64, ruleID, filePath string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%s", gitRepoID, ruleID, filePath)))
	return "remi_" + hex.EncodeToString(sum[:])[:16]
}

// ComputeManualFindingID 生成确定性人工待办项 ID。
func ComputeManualFindingID(gitRepoID uint64, ruleID, filePath, detail string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%s|%s", gitRepoID, ruleID, filePath, detail)))
	return "manf_" + hex.EncodeToString(sum[:])[:16]
}

// CheckProtoSyntaxSingleFile 使用纯 Go protocompile/parser 对单文件源码进行语法校验（零外部 protoc 进程）。
func CheckProtoSyntaxSingleFile(filename string, content []byte) (bool, string) {
	if len(bytes.TrimSpace(content)) == 0 {
		return false, "文件内容为空"
	}
	var firstErr string
	errRep := reporter.NewReporter(func(errWithPos reporter.ErrorWithPos) error {
		if firstErr == "" {
			pos := errWithPos.GetPosition()
			msg := errWithPos.Error()
			if uw := errWithPos.Unwrap(); uw != nil {
				msg = uw.Error()
			}
			firstErr = fmt.Sprintf("L%d:%d %s", pos.Line, pos.Col, msg)
		}
		return nil
	}, nil)
	handler := reporter.NewHandler(errRep)
	astFile, parseErr := parser.Parse(filename, bytes.NewReader(content), handler)
	if parseErr != nil || astFile == nil {
		if firstErr != "" {
			return false, firstErr
		}
		if parseErr != nil {
			return false, parseErr.Error()
		}
		return false, "Proto 语法解析失败"
	}
	return true, ""
}

// repoNormalizeFilter 提取 contract_git_repos.repo_normalize_config_json 中的豁免与禁用规则。
type repoNormalizeFilter struct {
	ExemptFiles   map[string]struct{}
	DisabledRules map[string]struct{}
}

func parseRepoNormalizeFilter(raw datatypes.JSON) repoNormalizeFilter {
	out := repoNormalizeFilter{
		ExemptFiles:   make(map[string]struct{}),
		DisabledRules: make(map[string]struct{}),
	}
	if len(raw) == 0 {
		return out
	}
	var doc struct {
		DisabledRules []string `json:"disabled_rules"`
		ExemptFiles   []string `json:"exempt_files"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return out
	}
	for _, f := range doc.ExemptFiles {
		if trimmed := strings.TrimSpace(f); trimmed != "" {
			out.ExemptFiles[trimmed] = struct{}{}
		}
	}
	for _, r := range doc.DisabledRules {
		if trimmed := strings.TrimSpace(r); trimmed != "" {
			out.DisabledRules[trimmed] = struct{}{}
		}
	}
	return out
}

func (f repoNormalizeFilter) isFileExempt(filePath string) bool {
	if _, ok := f.ExemptFiles[filePath]; ok {
		return true
	}
	for pat := range f.ExemptFiles {
		if matched, err := path.Match(pat, filePath); err == nil && matched {
			return true
		}
	}
	return false
}

func (f repoNormalizeFilter) isRuleDisabled(ruleID string) bool {
	if _, ok := f.DisabledRules[ruleID]; ok {
		return true
	}
	// 同时兼容 NORM-* 全局/单仓禁用配置映射
	switch ruleID {
	case RuleIDStripUTF8BOM, RuleIDNormalizeEOLLF:
		_, ok := f.DisabledRules["NORM-001"]
		return ok
	case RuleIDAddSyntaxProto2:
		_, ok := f.DisabledRules["NORM-002"]
		return ok
	case RuleIDNormalizeImportStmt, RuleIDNormalizeImportSlash, RuleIDDedupImports:
		_, ok := f.DisabledRules["NORM-005"]
		return ok
	case RuleIDDedupPackages:
		_, ok := f.DisabledRules["NORM-003"]
		return ok
	}
	return false
}

type fileRuleEvaluation struct {
	Items          []ChangeItemDTO
	ManualFindings []ManualFindingDTO
	FinalBytes     []byte
}

// EvaluateFileWave1 对单份原始文件执行 Wave 1 (L1) 规则扫描、L2/L3 人工待办提取与单文件语法预检。
func EvaluateFileWave1(
	gitRepoID uint64,
	filePath string,
	rawBytes []byte,
	isUServiceDBFlag bool,
	quarantineReason string,
	filter repoNormalizeFilter,
) fileRuleEvaluation {
	res := fileRuleEvaluation{
		FinalBytes: append([]byte(nil), rawBytes...),
	}

	if filter.isFileExempt(filePath) {
		return res
	}

	blobSHA := ComputeGitBlobSHA(rawBytes)
	isUService := isUServiceDBFlag || detectUServiceContent(rawBytes)

	// 收集非自动化 L2/L3 人工待办项（Wave 1 显式排除项）
	res.ManualFindings = collectManualFindings(gitRepoID, filePath, rawBytes, isUService, quarantineReason)

	type candidateRule struct {
		ruleID     string
		applyOrder int
	}
	ordered := []candidateRule{
		{RuleIDStripUTF8BOM, 10},
		{RuleIDNormalizeEOLLF, 20},
		{RuleIDAddSyntaxProto2, 30},
		{RuleIDNormalizeImportStmt, 40},
		{RuleIDNormalizeImportSlash, 45},
		{RuleIDDedupImports, 50},
		{RuleIDDedupPackages, 60},
	}

	cur := append([]byte(nil), rawBytes...)
	var generated []ChangeItemDTO

	for _, r := range ordered {
		if filter.isRuleDisabled(r.ruleID) {
			continue
		}
		if r.ruleID == RuleIDAddSyntaxProto2 && isUService {
			// 硬护栏：uService 源码严禁自动插入 syntax = "proto2";
			continue
		}
		next, item, changed := applyL1RuleStep(gitRepoID, filePath, blobSHA, cur, r.ruleID, r.applyOrder)
		if !changed {
			continue
		}
		cur = next
		generated = append(generated, item)
	}

	if len(generated) > 0 {
		// 第一道质量门禁：全量应用本文件 L1 建议后必须通过单文件 protocompile/parser 语法校验
		if ok, syntaxErr := CheckProtoSyntaxSingleFile(filePath, cur); !ok {
			res.ManualFindings = append(res.ManualFindings, ManualFindingDTO{
				FindingID: ComputeManualFindingID(gitRepoID, "L3_SYNTAX_PRECHECK_FAILED", filePath, syntaxErr),
				RuleID:    "L3_SYNTAX_PRECHECK_FAILED",
				RiskLevel: models.RemediationRiskL3ManualOnly,
				FilePath:  filePath,
				Message:   fmt.Sprintf("文件包含无法通过自动卫生修复解决的语法或非标扩展错误（%s），已转为人工处理", syntaxErr),
			})
			return res
		}
		res.Items = generated
		res.FinalBytes = cur
	}

	return res
}

func applyL1RuleStep(
	gitRepoID uint64,
	filePath string,
	blobSHA string,
	cur []byte,
	ruleID string,
	applyOrder int,
) ([]byte, ChangeItemDTO, bool) {
	itemID := ComputePlanItemID(gitRepoID, ruleID, filePath)
	switch ruleID {
	case RuleIDStripUTF8BOM:
		if !bytes.HasPrefix(cur, []byte{0xEF, 0xBB, 0xBF}) {
			return cur, ChangeItemDTO{}, false
		}
		next := append([]byte(nil), cur[3:]...)
		return next, ChangeItemDTO{
			ItemID:      itemID,
			RuleID:      RuleIDStripUTF8BOM,
			RiskLevel:   models.RemediationRiskL1Hygiene,
			AutoFixable: true,
			FilePath:    filePath,
			FileBlobSHA: blobSHA,
			ApplyOrder:  applyOrder,
			LineRange:   &LineRange{Start: 1, End: 1},
			Reason:      "移除文件头 UTF-8 BOM (EF BB BF)，避免部分解析器首行识别异常",
			PatchFormat: models.RemediationPatchRuleOp,
			RuleOp:      &RuleOp{Op: RuleOpStripUTF8BOM},
			Decision:    models.RemediationDecisionPending,
		}, true

	case RuleIDNormalizeEOLLF:
		if !bytes.ContainsRune(cur, '\r') {
			return cur, ChangeItemDTO{}, false
		}
		next := bytes.ReplaceAll(cur, []byte("\r\n"), []byte("\n"))
		next = bytes.ReplaceAll(next, []byte("\r"), []byte("\n"))
		if bytes.Equal(next, cur) {
			return cur, ChangeItemDTO{}, false
		}
		lineCount := bytes.Count(next, []byte("\n"))
		if lineCount == 0 {
			lineCount = 1
		}
		return next, ChangeItemDTO{
			ItemID:      itemID,
			RuleID:      RuleIDNormalizeEOLLF,
			RiskLevel:   models.RemediationRiskL1Hygiene,
			AutoFixable: true,
			FilePath:    filePath,
			FileBlobSHA: blobSHA,
			ApplyOrder:  applyOrder,
			LineRange:   &LineRange{Start: 1, End: lineCount},
			Reason:      "将行尾换行符统一归一化为 POSIX LF (\\n)，保持逻辑行内容与空行数量不变",
			PatchFormat: models.RemediationPatchRuleOp,
			RuleOp:      &RuleOp{Op: RuleOpNormalizeEOLLF},
			Decision:    models.RemediationDecisionPending,
		}, true

	case RuleIDAddSyntaxProto2:
		beforeText := string(cur)
		afterText, insertLine, changed := applyAddSyntaxProto2(beforeText)
		if !changed {
			return cur, ChangeItemDTO{}, false
		}
		diff := BuildMultiHunkUnifiedDiff(filePath, beforeText, afterText)
		return []byte(afterText), ChangeItemDTO{
			ItemID:      itemID,
			RuleID:      RuleIDAddSyntaxProto2,
			RiskLevel:   models.RemediationRiskL1Hygiene,
			AutoFixable: true,
			FilePath:    filePath,
			FileBlobSHA: blobSHA,
			ApplyOrder:  applyOrder,
			LineRange:   &LineRange{Start: insertLine, End: insertLine},
			Reason:      "文件缺失 syntax 声明，显式补齐 syntax = \"proto2\";（Protobuf 缺省语义，零语义变更）",
			PatchFormat: models.RemediationPatchUnifiedDiff,
			UnifiedDiff: diff,
			Decision:    models.RemediationDecisionPending,
		}, true

	case RuleIDNormalizeImportStmt:
		beforeText := string(cur)
		afterText, firstLine, lastLine, changed := applyNormalizeImportQuoteAndSemicolon(beforeText)
		if !changed {
			return cur, ChangeItemDTO{}, false
		}
		diff := BuildMultiHunkUnifiedDiff(filePath, beforeText, afterText)
		return []byte(afterText), ChangeItemDTO{
			ItemID:      itemID,
			RuleID:      RuleIDNormalizeImportStmt,
			RiskLevel:   models.RemediationRiskL1Hygiene,
			AutoFixable: true,
			FilePath:    filePath,
			FileBlobSHA: blobSHA,
			ApplyOrder:  applyOrder,
			LineRange:   &LineRange{Start: firstLine, End: lastLine},
			Reason:      "import 声明存在单引号或缺失末尾分号，规范化为双引号与分号（不改动导入路径）",
			PatchFormat: models.RemediationPatchUnifiedDiff,
			UnifiedDiff: diff,
			Decision:    models.RemediationDecisionPending,
		}, true

	case RuleIDNormalizeImportSlash:
		beforeText := string(cur)
		afterText, firstLine, lastLine, changed := applyNormalizeImportSlash(beforeText)
		if !changed {
			return cur, ChangeItemDTO{}, false
		}
		diff := BuildMultiHunkUnifiedDiff(filePath, beforeText, afterText)
		return []byte(afterText), ChangeItemDTO{
			ItemID:      itemID,
			RuleID:      RuleIDNormalizeImportSlash,
			RiskLevel:   models.RemediationRiskL1Hygiene,
			AutoFixable: true,
			FilePath:    filePath,
			FileBlobSHA: blobSHA,
			ApplyOrder:  applyOrder,
			LineRange:   &LineRange{Start: firstLine, End: lastLine},
			Reason:      "import 路径包含 Windows 反斜杠 \\，统一替换为 POSIX /（不改前导 ./ 或目录映射）",
			PatchFormat: models.RemediationPatchUnifiedDiff,
			UnifiedDiff: diff,
			Decision:    models.RemediationDecisionPending,
		}, true

	case RuleIDDedupImports:
		beforeText := string(cur)
		afterText, firstLine, lastLine, changed := applyDedupImports(beforeText)
		if !changed {
			return cur, ChangeItemDTO{}, false
		}
		diff := BuildMultiHunkUnifiedDiff(filePath, beforeText, afterText)
		return []byte(afterText), ChangeItemDTO{
			ItemID:      itemID,
			RuleID:      RuleIDDedupImports,
			RiskLevel:   models.RemediationRiskL1Hygiene,
			AutoFixable: true,
			FilePath:    filePath,
			FileBlobSHA: blobSHA,
			ApplyOrder:  applyOrder,
			LineRange:   &LineRange{Start: firstLine, End: lastLine},
			Reason:      "同文件存在完全重复的 import 声明，保留首行并移除后续冗余声明",
			PatchFormat: models.RemediationPatchUnifiedDiff,
			UnifiedDiff: diff,
			Decision:    models.RemediationDecisionPending,
		}, true

	case RuleIDDedupPackages:
		beforeText := string(cur)
		afterText, firstLine, lastLine, changed := applyDedupPackages(beforeText)
		if !changed {
			return cur, ChangeItemDTO{}, false
		}
		diff := BuildMultiHunkUnifiedDiff(filePath, beforeText, afterText)
		return []byte(afterText), ChangeItemDTO{
			ItemID:      itemID,
			RuleID:      RuleIDDedupPackages,
			RiskLevel:   models.RemediationRiskL1Hygiene,
			AutoFixable: true,
			FilePath:    filePath,
			FileBlobSHA: blobSHA,
			ApplyOrder:  applyOrder,
			LineRange:   &LineRange{Start: firstLine, End: lastLine},
			Reason:      "同文件存在完全相同的重复 package 声明，保留首行并移除后续冗余声明",
			PatchFormat: models.RemediationPatchUnifiedDiff,
			UnifiedDiff: diff,
			Decision:    models.RemediationDecisionPending,
		}, true
	}
	return cur, ChangeItemDTO{}, false
}

// RecomputeApprovedItemsAndTargets 在确认单冻结阶段按实际 APPROVED 的条目子集重新逐条顺序应用，
// 生成严格无偏移、可 100% 独立回放的补丁及 expected_final_blob_sha。
func RecomputeApprovedItemsAndTargets(
	rawFiles map[string][]byte,
	items []models.RemediationItem,
) (updatedItems []models.RemediationItem, fileTargets []FileTarget, err error) {
	byFile := make(map[string][]models.RemediationItem)
	fileOrder := make([]string, 0)
	for _, it := range items {
		if _, seen := byFile[it.FilePath]; !seen {
			fileOrder = append(fileOrder, it.FilePath)
		}
		byFile[it.FilePath] = append(byFile[it.FilePath], it)
	}
	sort.Strings(fileOrder)

	updatedItems = make([]models.RemediationItem, len(items))
	copy(updatedItems, items)
	idxByItemID := make(map[string]int, len(updatedItems))
	for i := range updatedItems {
		idxByItemID[updatedItems[i].ItemID] = i
	}

	for _, fp := range fileOrder {
		rawBytes, ok := rawFiles[fp]
		if !ok {
			return nil, nil, fmt.Errorf("缺少文件 %s 的原始快照，建议刷新基线后重试", fp)
		}
		baseSHA := ComputeGitBlobSHA(rawBytes)

		fileItems := append([]models.RemediationItem(nil), byFile[fp]...)
		sort.Slice(fileItems, func(i, j int) bool {
			if fileItems[i].ApplyOrder != fileItems[j].ApplyOrder {
				return fileItems[i].ApplyOrder < fileItems[j].ApplyOrder
			}
			return fileItems[i].ItemID < fileItems[j].ItemID
		})

		cur := append([]byte(nil), rawBytes...)
		var approvedIDs []string
		for _, it := range fileItems {
			if it.Decision != models.RemediationDecisionApproved || !it.AutoFixable {
				continue
			}
			next, dto, changed := applyL1RuleStep(0, fp, baseSHA, cur, it.RuleID, it.ApplyOrder)
			if !changed {
				// 该条目对当前已叠加内容已天然幂等满足，保留原 diff 并以当前文本为准
				approvedIDs = append(approvedIDs, it.ItemID)
				continue
			}
			// 校验：刚产出的补丁必须能够被外部独立脚本严格回放并产出逐字节一致的 next
			replayed, rErr := ApplyPlanItemPatch(cur, ChangeItemDTO{
				ItemID:      it.ItemID,
				RuleID:      it.RuleID,
				PatchFormat: dto.PatchFormat,
				UnifiedDiff: dto.UnifiedDiff,
				RuleOp:      dto.RuleOp,
			})
			if rErr != nil || !bytes.Equal(replayed, next) {
				return nil, nil, fmt.Errorf("文件 %s 规则 %s 补丁重算回放校验失败: %v", fp, it.RuleID, rErr)
			}
			cur = next
			if idx, exists := idxByItemID[it.ItemID]; exists {
				updatedItems[idx].PatchFormat = dto.PatchFormat
				updatedItems[idx].UnifiedDiff = dto.UnifiedDiff
				if dto.RuleOp != nil {
					b, _ := json.Marshal(dto.RuleOp)
					updatedItems[idx].RuleOpJSON = datatypes.JSON(b)
				}
				if dto.LineRange != nil {
					updatedItems[idx].LineStart = dto.LineRange.Start
					updatedItems[idx].LineEnd = dto.LineRange.End
				}
			}
			approvedIDs = append(approvedIDs, it.ItemID)
		}

		if len(approvedIDs) == 0 {
			continue
		}
		fileTargets = append(fileTargets, FileTarget{
			FilePath:             fp,
			BaseBlobSHA:          baseSHA,
			ExpectedFinalBlobSHA: ComputeGitBlobSHA(cur),
			ApprovedItemIDs:      approvedIDs,
		})
	}

	return updatedItems, fileTargets, nil
}

// ApplyPlanItemPatch 实现与外部自动化脚本完全一致的单条目严格补丁应用逻辑（严禁模糊上下文合并）。
func ApplyPlanItemPatch(content []byte, item ChangeItemDTO) ([]byte, error) {
	switch item.PatchFormat {
	case models.RemediationPatchRuleOp:
		if item.RuleOp == nil {
			return nil, errors.New("RULE_OP 缺少 rule_op 操作定义")
		}
		switch item.RuleOp.Op {
		case RuleOpStripUTF8BOM:
			return bytes.TrimPrefix(content, []byte{0xEF, 0xBB, 0xBF}), nil
		case RuleOpNormalizeEOLLF:
			next := bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))
			next = bytes.ReplaceAll(next, []byte("\r"), []byte("\n"))
			return next, nil
		default:
			return nil, fmt.Errorf("未知 rule_op: %s", item.RuleOp.Op)
		}
	case models.RemediationPatchUnifiedDiff:
		res, err := ApplyUnifiedDiffStrict(string(content), item.UnifiedDiff)
		if err != nil {
			return nil, err
		}
		return []byte(res), nil
	default:
		return nil, fmt.Errorf("不支持的 patch_format: %s", item.PatchFormat)
	}
}

func splitLinesPreserveTrailing(text string) ([]string, bool) {
	if text == "" {
		return nil, false
	}
	hasTrail := strings.HasSuffix(text, "\n")
	raw := strings.Split(text, "\n")
	if hasTrail && len(raw) > 0 && raw[len(raw)-1] == "" {
		raw = raw[:len(raw)-1]
	}
	return raw, hasTrail
}

func joinLinesPreserveTrailing(lines []string, hasTrail bool) string {
	if len(lines) == 0 {
		return ""
	}
	res := strings.Join(lines, "\n")
	if hasTrail {
		res += "\n"
	}
	return res
}

func applyAddSyntaxProto2(text string) (string, int, bool) {
	lines, hasTrail := splitLinesPreserveTrailing(text)
	if len(lines) == 0 {
		return text, 0, false
	}
	inBlock := false
	hasNonComment := false
	insertIdx := 0
	foundInsert := false
	for i, line := range lines {
		code, nextBlk := stripComments(line, inBlock)
		inBlock = nextBlk
		trimmed := strings.TrimSpace(code)
		if trimmed == "" {
			continue
		}
		hasNonComment = true
		if reSyntaxDecl.MatchString(code) {
			return text, 0, false
		}
		if !foundInsert {
			insertIdx = i
			foundInsert = true
		}
	}
	if !hasNonComment {
		return text, 0, false
	}

	inserted := make([]string, 0, len(lines)+2)
	inserted = append(inserted, lines[:insertIdx]...)
	inserted = append(inserted, `syntax = "proto2";`)
	if insertIdx < len(lines) && strings.TrimSpace(lines[insertIdx]) != "" {
		inserted = append(inserted, "")
	}
	inserted = append(inserted, lines[insertIdx:]...)
	return joinLinesPreserveTrailing(inserted, hasTrail || len(inserted) > 0), insertIdx + 1, true
}

func applyNormalizeImportQuoteAndSemicolon(text string) (string, int, int, bool) {
	lines, hasTrail := splitLinesPreserveTrailing(text)
	inBlock := false
	changed := false
	firstLine, lastLine := 0, 0

	for i, line := range lines {
		code, nextBlk := stripComments(line, inBlock)
		inBlock = nextBlk
		if strings.TrimSpace(code) == "" {
			continue
		}
		m := reImportStmt.FindStringSubmatch(line)
		if len(m) != 4 {
			continue
		}
		prefix, impPath, suffix := m[1], m[2], m[3]
		newSuffix := suffix
		if !strings.Contains(newSuffix, ";") {
			if cIdx := strings.Index(newSuffix, "//"); cIdx >= 0 {
				newSuffix = "; " + strings.TrimSpace(newSuffix[cIdx:])
			} else {
				newSuffix = ";" + newSuffix
			}
		}
		rebuilt := fmt.Sprintf(`%s"%s"%s`, prefix, impPath, newSuffix)
		if rebuilt != line {
			lines[i] = rebuilt
			changed = true
			if firstLine == 0 {
				firstLine = i + 1
			}
			lastLine = i + 1
		}
	}
	if !changed {
		return text, 0, 0, false
	}
	return joinLinesPreserveTrailing(lines, hasTrail), firstLine, lastLine, true
}

func applyNormalizeImportSlash(text string) (string, int, int, bool) {
	lines, hasTrail := splitLinesPreserveTrailing(text)
	inBlock := false
	changed := false
	firstLine, lastLine := 0, 0

	for i, line := range lines {
		code, nextBlk := stripComments(line, inBlock)
		inBlock = nextBlk
		if strings.TrimSpace(code) == "" {
			continue
		}
		m := reImportStmt.FindStringSubmatch(line)
		if len(m) != 4 {
			continue
		}
		impPath := m[2]
		if !strings.Contains(impPath, `\`) {
			continue
		}
		normPath := strings.ReplaceAll(impPath, `\`, "/")
		// 仅替换路径中的反斜杠，保留原本引号字符和末尾字符
		idx := strings.Index(line, impPath)
		if idx >= 0 {
			rebuilt := line[:idx] + normPath + line[idx+len(impPath):]
			if rebuilt != line {
				lines[i] = rebuilt
				changed = true
				if firstLine == 0 {
					firstLine = i + 1
				}
				lastLine = i + 1
			}
		}
	}
	if !changed {
		return text, 0, 0, false
	}
	return joinLinesPreserveTrailing(lines, hasTrail), firstLine, lastLine, true
}

func applyDedupImports(text string) (string, int, int, bool) {
	lines, hasTrail := splitLinesPreserveTrailing(text)
	inBlock := false
	seen := make(map[string]struct{})
	out := make([]string, 0, len(lines))
	changed := false
	firstLine, lastLine := 0, 0

	for i, line := range lines {
		code, nextBlk := stripComments(line, inBlock)
		inBlock = nextBlk
		if strings.TrimSpace(code) != "" {
			if m := reImportWithMod.FindStringSubmatch(line); len(m) == 3 {
				mod := strings.ToLower(strings.TrimSpace(m[1]))
				impPath := strings.ReplaceAll(strings.TrimSpace(m[2]), `\`, "/")
				key := mod + "|" + impPath
				if _, dup := seen[key]; dup {
					changed = true
					if firstLine == 0 {
						firstLine = i + 1
					}
					lastLine = i + 1
					continue
				}
				seen[key] = struct{}{}
			}
		}
		out = append(out, line)
	}
	if !changed {
		return text, 0, 0, false
	}
	return joinLinesPreserveTrailing(out, hasTrail), firstLine, lastLine, true
}

func applyDedupPackages(text string) (string, int, int, bool) {
	lines, hasTrail := splitLinesPreserveTrailing(text)
	inBlock := false
	firstPkg := ""
	out := make([]string, 0, len(lines))
	changed := false
	firstLine, lastLine := 0, 0

	for i, line := range lines {
		code, nextBlk := stripComments(line, inBlock)
		inBlock = nextBlk
		if strings.TrimSpace(code) != "" {
			if m := rePackageStmt.FindStringSubmatch(code); len(m) == 4 {
				pkgIdent := strings.TrimSpace(m[2])
				// 硬护栏：含非法字符时不自动改写或去重
				if pkgIdent == "" || reInvalidPkgChar.MatchString(pkgIdent) {
					out = append(out, line)
					continue
				}
				if firstPkg == "" {
					firstPkg = pkgIdent
					out = append(out, line)
					continue
				}
				if pkgIdent == firstPkg {
					changed = true
					if firstLine == 0 {
						firstLine = i + 1
					}
					lastLine = i + 1
					continue
				}
				// 两个不同 package 冲突，严禁自动删除
				out = append(out, line)
				continue
			}
		}
		out = append(out, line)
	}
	if !changed {
		return text, 0, 0, false
	}
	return joinLinesPreserveTrailing(out, hasTrail), firstLine, lastLine, true
}

func collectManualFindings(gitRepoID uint64, filePath string, rawBytes []byte, isUService bool, quarantineReason string) []ManualFindingDTO {
	var out []ManualFindingDTO
	if isUService {
		out = append(out, ManualFindingDTO{
			FindingID: ComputeManualFindingID(gitRepoID, "NORM-006_USERVICE_DSL", filePath, "uservice"),
			RuleID:    "NORM-006_USERVICE_DSL",
			RiskLevel: models.RemediationRiskL3ManualOnly,
			FilePath:  filePath,
			Message:   "文件包含非标 uService DSL 扩展语法（需业务生成器支持），严禁自动改写为标准 proto service",
		})
	}

	normalized := strings.ReplaceAll(strings.TrimPrefix(string(rawBytes), "\xEF\xBB\xBF"), "\r\n", "\n")
	lines, _ := splitLinesPreserveTrailing(normalized)
	inBlock := false
	hasPreprocessor := false
	seenPkg := ""
	hasInvalidPkg := false
	hasPkgConflict := false

	for _, line := range lines {
		code, nextBlk := stripComments(line, inBlock)
		inBlock = nextBlk
		trimmed := strings.TrimSpace(code)
		if trimmed == "" {
			continue
		}
		if !hasPreprocessor && (rePreprocessor.MatchString(line) || reDophiMacro.MatchString(line)) {
			hasPreprocessor = true
		}
		if m := rePackageStmt.FindStringSubmatch(code); len(m) == 4 {
			pkgIdent := strings.TrimSpace(m[2])
			if pkgIdent != "" && reInvalidPkgChar.MatchString(pkgIdent) {
				hasInvalidPkg = true
			}
			if seenPkg == "" {
				seenPkg = pkgIdent
			} else if pkgIdent != seenPkg {
				hasPkgConflict = true
			}
		}
	}

	if hasPreprocessor {
		out = append(out, ManualFindingDTO{
			FindingID: ComputeManualFindingID(gitRepoID, "NORM-004_DIRECTIVE_MACRO", filePath, "macro"),
			RuleID:    "NORM-004_DIRECTIVE_MACRO",
			RiskLevel: models.RemediationRiskL3ManualOnly,
			FilePath:  filePath,
			Message:   "文件包含 C/C++ 预处理指令或 DOPHI 宏，属于构建生成器依赖，严禁自动剥离",
		})
	}
	if hasInvalidPkg {
		out = append(out, ManualFindingDTO{
			FindingID: ComputeManualFindingID(gitRepoID, "NORM-003_INVALID_PACKAGE", filePath, "invalid_pkg"),
			RuleID:    "NORM-003_INVALID_PACKAGE",
			RiskLevel: models.RemediationRiskL2BuildImpact,
			FilePath:  filePath,
			Message:   "package 标识符含非法字符（如 - 或 /），修改会影响 C++ namespace 与协议全名，请业务评估重构（Wave 3）",
		})
	}
	if hasPkgConflict {
		out = append(out, ManualFindingDTO{
			FindingID: ComputeManualFindingID(gitRepoID, "NORM-003_PACKAGE_CONFLICT", filePath, "pkg_conflict"),
			RuleID:    "NORM-003_PACKAGE_CONFLICT",
			RiskLevel: models.RemediationRiskL3ManualOnly,
			FilePath:  filePath,
			Message:   "同文件存在多个相互冲突的 package 声明，无法自动去重，需人工核对保留权威包名",
		})
	}
	if strings.Contains("/"+filePath, "/pg/") {
		out = append(out, ManualFindingDTO{
			FindingID: ComputeManualFindingID(gitRepoID, "NORM-007_PG_FLATTEN", filePath, "pg_path"),
			RuleID:    "NORM-007_PG_FLATTEN",
			RiskLevel: models.RemediationRiskL2BuildImpact,
			FilePath:  filePath,
			Message:   "文件位于 /pg/ 路径层级下，涉及业务仓 CMake/Makefile -I 搜索路径与 #include 协同改造（Wave 3）",
		})
	}
	if q := strings.TrimSpace(quarantineReason); q != "" {
		out = append(out, ManualFindingDTO{
			FindingID: ComputeManualFindingID(gitRepoID, "R8_QUARANTINE", filePath, q),
			RuleID:    "R8_QUARANTINE",
			RiskLevel: models.RemediationRiskL3ManualOnly,
			FilePath:  filePath,
			Message:   q,
		})
	}
	return out
}

func detectUServiceContent(raw []byte) bool {
	text := strings.ReplaceAll(strings.TrimPrefix(string(raw), "\xEF\xBB\xBF"), "\r\n", "\n")
	lines, _ := splitLinesPreserveTrailing(text)
	inBlock := false
	for _, line := range lines {
		code, nextBlk := stripComments(line, inBlock)
		inBlock = nextBlk
		if reUServiceHeader.MatchString(code) {
			return true
		}
	}
	return false
}

func stripComments(line string, inBlock bool) (string, bool) {
	var b strings.Builder
	i := 0
	inStr := byte(0)
	for i < len(line) {
		ch := line[i]
		if inBlock {
			if ch == '*' && i+1 < len(line) && line[i+1] == '/' {
				inBlock = false
				i += 2
				continue
			}
			i++
			continue
		}
		if inStr != 0 {
			b.WriteByte(ch)
			if ch == '\\' && i+1 < len(line) {
				b.WriteByte(line[i+1])
				i += 2
				continue
			}
			if ch == inStr {
				inStr = 0
			}
			i++
			continue
		}
		if ch == '"' || ch == '\'' {
			inStr = ch
			b.WriteByte(ch)
			i++
			continue
		}
		if ch == '/' && i+1 < len(line) {
			if line[i+1] == '/' {
				break
			}
			if line[i+1] == '*' {
				inBlock = true
				i += 2
				continue
			}
		}
		b.WriteByte(ch)
		i++
	}
	return b.String(), inBlock
}

type diffOp struct {
	kind byte // ' ', '-', '+'
	text string
}

// BuildMultiHunkUnifiedDiff 生成标准多 Hunk Unified Diff（带最多 3 行前后上下文，无外部 diff 进程依赖）。
func BuildMultiHunkUnifiedDiff(filePath, before, after string) string {
	if before == after {
		return ""
	}
	bLines, _ := splitLinesPreserveTrailing(before)
	aLines, _ := splitLinesPreserveTrailing(after)

	ops := computeLineDiffOps(bLines, aLines)
	type indexedOp struct {
		op      diffOp
		oldLine int // 1-based line in bLines (for ' ' and '-')
		newLine int // 1-based line in aLines (for ' ' and '+')
	}
	seq := make([]indexedOp, 0, len(ops))
	oldCursor, newCursor := 1, 1
	var changedIdx []int
	for _, op := range ops {
		switch op.kind {
		case ' ':
			seq = append(seq, indexedOp{op: op, oldLine: oldCursor, newLine: newCursor})
			oldCursor++
			newCursor++
		case '-':
			changedIdx = append(changedIdx, len(seq))
			seq = append(seq, indexedOp{op: op, oldLine: oldCursor, newLine: newCursor})
			oldCursor++
		case '+':
			changedIdx = append(changedIdx, len(seq))
			seq = append(seq, indexedOp{op: op, oldLine: oldCursor, newLine: newCursor})
			newCursor++
		}
	}
	if len(changedIdx) == 0 {
		return ""
	}

	const ctxLines = 3
	type hunkRange struct {
		start int
		end   int
	}
	var ranges []hunkRange
	for _, ci := range changedIdx {
		s := ci - ctxLines
		if s < 0 {
			s = 0
		}
		e := ci + ctxLines
		if e >= len(seq) {
			e = len(seq) - 1
		}
		if len(ranges) > 0 && s <= ranges[len(ranges)-1].end+1 {
			if e > ranges[len(ranges)-1].end {
				ranges[len(ranges)-1].end = e
			}
		} else {
			ranges = append(ranges, hunkRange{start: s, end: e})
		}
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("--- a/%s\n+++ b/%s\n", filePath, filePath))
	for _, rg := range ranges {
		oldCount, newCount := 0, 0
		oldStart, newStart := 0, 0
		for idx := rg.start; idx <= rg.end; idx++ {
			it := seq[idx]
			if oldStart == 0 {
				oldStart = it.oldLine
			}
			if newStart == 0 {
				newStart = it.newLine
			}
			switch it.op.kind {
			case ' ':
				oldCount++
				newCount++
			case '-':
				oldCount++
			case '+':
				newCount++
			}
		}
		if oldCount == 0 {
			oldStart--
			if oldStart < 0 {
				oldStart = 0
			}
		}
		if newCount == 0 {
			newStart--
			if newStart < 0 {
				newStart = 0
			}
		}
		sb.WriteString(fmt.Sprintf("@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount))
		for idx := rg.start; idx <= rg.end; idx++ {
			it := seq[idx]
			sb.WriteByte(it.op.kind)
			sb.WriteString(it.op.text)
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

func computeLineDiffOps(bLines, aLines []string) []diffOp {
	// 先剥离公共前缀与后缀以缩减 DP 维度
	prefix := 0
	for prefix < len(bLines) && prefix < len(aLines) && bLines[prefix] == aLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(bLines)-prefix && suffix < len(aLines)-prefix &&
		bLines[len(bLines)-1-suffix] == aLines[len(aLines)-1-suffix] {
		suffix++
	}

	bMid := bLines[prefix : len(bLines)-suffix]
	aMid := aLines[prefix : len(aLines)-suffix]

	var out []diffOp
	for i := 0; i < prefix; i++ {
		out = append(out, diffOp{kind: ' ', text: bLines[i]})
	}

	n, m := len(bMid), len(aMid)
	if n*m <= 2_000_000 {
		dp := make([][]int, n+1)
		for i := range dp {
			dp[i] = make([]int, m+1)
		}
		for i := n - 1; i >= 0; i-- {
			for j := m - 1; j >= 0; j-- {
				if bMid[i] == aMid[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else if dp[i+1][j] >= dp[i][j+1] {
					dp[i][j] = dp[i+1][j]
				} else {
					dp[i][j] = dp[i][j+1]
				}
			}
		}
		i, j := 0, 0
		for i < n && j < m {
			if bMid[i] == aMid[j] {
				out = append(out, diffOp{kind: ' ', text: bMid[i]})
				i++
				j++
			} else if dp[i+1][j] >= dp[i][j+1] {
				out = append(out, diffOp{kind: '-', text: bMid[i]})
				i++
			} else {
				out = append(out, diffOp{kind: '+', text: aMid[j]})
				j++
			}
		}
		for i < n {
			out = append(out, diffOp{kind: '-', text: bMid[i]})
			i++
		}
		for j < m {
			out = append(out, diffOp{kind: '+', text: aMid[j]})
			j++
		}
	} else {
		for _, s := range bMid {
			out = append(out, diffOp{kind: '-', text: s})
		}
		for _, s := range aMid {
			out = append(out, diffOp{kind: '+', text: s})
		}
	}

	for i := len(bLines) - suffix; i < len(bLines); i++ {
		out = append(out, diffOp{kind: ' ', text: bLines[i]})
	}
	return out
}

// ApplyUnifiedDiffStrict 严格零模糊应用标准 Unified Diff；任何上下文不匹配均立即报错拒绝。
func ApplyUnifiedDiffStrict(beforeText, unifiedDiff string) (string, error) {
	if strings.TrimSpace(unifiedDiff) == "" {
		return beforeText, nil
	}
	origLines, hasTrail := splitLinesPreserveTrailing(beforeText)
	diffLines, _ := splitLinesPreserveTrailing(unifiedDiff)

	var out []string
	origIdx := 0
	i := 0
	for i < len(diffLines) {
		line := diffLines[i]
		if strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") {
			i++
			continue
		}
		if !strings.HasPrefix(line, "@@ ") {
			i++
			continue
		}
		m := reUnifiedHunkHead.FindStringSubmatch(line)
		if len(m) < 5 {
			return "", fmt.Errorf("非法的 unified diff hunk 头: %s", line)
		}
		oldStart, err := strconv.Atoi(m[1])
		if err != nil {
			return "", err
		}
		oldCount := 1
		if m[2] != "" {
			oldCount, _ = strconv.Atoi(m[2])
		}
		newCount := 1
		if m[4] != "" {
			newCount, _ = strconv.Atoi(m[4])
		}

		targetStart := oldStart - 1
		if oldCount == 0 {
			targetStart = oldStart
		}
		if targetStart < origIdx || targetStart > len(origLines) {
			return "", fmt.Errorf("hunk 起始行越界: oldStart=%d origIdx=%d len=%d", oldStart, origIdx, len(origLines))
		}
		out = append(out, origLines[origIdx:targetStart]...)
		origIdx = targetStart

		i++
		consumedOld, producedNew := 0, 0
		for i < len(diffLines) && !strings.HasPrefix(diffLines[i], "@@ ") {
			hl := diffLines[i]
			if hl == `\ No newline at end of file` {
				i++
				continue
			}
			if hl == "" {
				i++
				continue
			}
			prefix := hl[0]
			body := hl[1:]
			switch prefix {
			case ' ':
				if origIdx >= len(origLines) || origLines[origIdx] != body {
					return "", fmt.Errorf("strict patch 上下文不匹配 (line %d)", origIdx+1)
				}
				out = append(out, origLines[origIdx])
				origIdx++
				consumedOld++
				producedNew++
			case '-':
				if origIdx >= len(origLines) || origLines[origIdx] != body {
					return "", fmt.Errorf("strict patch 删除行不匹配 (line %d)", origIdx+1)
				}
				origIdx++
				consumedOld++
			case '+':
				out = append(out, body)
				producedNew++
			default:
				return "", fmt.Errorf("未知 diff 行前缀: %q", prefix)
			}
			i++
		}
		if consumedOld != oldCount || producedNew != newCount {
			return "", fmt.Errorf("hunk 行数统计不一致: got (-%d,+%d) want (-%d,+%d)", consumedOld, producedNew, oldCount, newCount)
		}
	}
	out = append(out, origLines[origIdx:]...)
	return joinLinesPreserveTrailing(out, hasTrail || len(out) > 0), nil
}
