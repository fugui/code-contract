package diff

import (
	"code-contract/internal/server/callgraph"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"fmt"
	"gorm.io/gorm"
)

// LoadReplayEgress 先在目标调用内核实查询证据，再筛选可下发或固化的出站记录。
func LoadReplayEgress(db *gorm.DB, product uint, session uint64, records []models.RpcRecord, plans []agentproto.EventInjectionPlan) ([]models.RpcRecord, error) {
	var rows []models.RpcRecord
	err := db.Where("product_id=? AND session_id=? AND direction=?", product, session, models.RpcDirEgress).
		Where("(is_truncated=false AND exchange_type<>?) OR operation=?", models.ExchangeReqOnly, "SCGetActionResultA").
		Order(models.ReplayCaptureOrder).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	var invalid []models.RpcRecord
	usable := rows[:0]
	for _, eg := range rows {
		if eg.Operation == "SCGetActionResultA" {
			req, parseErr := crosrpc.ParsePacket(eg.RawReqPacket)
			if eg.IsTruncated || eg.ExchangeType == models.ExchangeReqOnly || len(eg.RawRspPacket) == 0 || parseErr != nil || req == nil || req.Req == nil || req.IsTruncated || req.Req.Operation != eg.Operation {
				invalid = append(invalid, eg)
				continue
			}
		}
		usable = append(usable, eg)
	}
	if len(invalid) > 0 {
		targets := map[uint64]bool{}
		for _, p := range plans {
			targets[p.TargetRecordID] = true
		}
		for _, r := range records {
			if !targets[r.ID] {
				continue
			}
			if bad := callgraph.ScopeEgress(r, invalid); len(bad) > 0 {
				e := missingChain(r, fmt.Sprintf("结果查询 %s 的请求或应答不完整", formatCoverageRecordRef(bad[0])))
				e.MissingDependencies[0].QueryRecordID = bad[0].ID
				return nil, e
			}
		}
	}
	return usable, nil
}
