package gitclient

import (
	"strings"

	"code-contract/internal/server/protodiag"
)

// PopulateQuarantinedReasonsZH 为收敛报告中的每条隔离条目填充中文原因摘要（ReasonZH），
// 保留原始机器可读 Reason 不变以便排障检索与下游状态机兼容。
func PopulateQuarantinedReasonsZH(report *PoolReconcileReport) {
	if report == nil {
		return
	}
	for i := range report.Quarantined {
		raw := strings.TrimSpace(report.Quarantined[i].Reason)
		if raw == "" {
			report.Quarantined[i].ReasonZH = ""
			continue
		}
		report.Quarantined[i].ReasonZH = FormatQuarantineReasonZH(raw)
	}
}

// FormatQuarantineReasonZH 将后端/编译器产生的隔离原因转换为简洁自然的简体中文描述。
func FormatQuarantineReasonZH(raw string) string {
	return protodiag.FormatQuarantineReasonZH(raw)
}
