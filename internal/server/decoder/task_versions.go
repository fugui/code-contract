package decoder

import (
	"encoding/json"
	"fmt"

	"code-contract/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RecordingDecoders 由一次录制独占。同一 Agent 的所有进程和租户共用解析结果。
type RecordingDecoders map[uint64]*Registry

func AgentVersion(db *gorm.DB, agent models.Agent, requested uint) (models.ProductVersion, error) {
	var bound uint
	if agent.BoundVersionID != nil {
		bound = *agent.BoundVersionID
	}
	v, err := models.ResolveProductVersion(db, agent.ProductID, bound, true)
	if err == nil && requested != 0 && requested != v.ID {
		if _, err := models.ResolveProductVersion(db, agent.ProductID, requested, true); err != nil {
			return v, err
		}
		return v, fmt.Errorf("请求版本与目标 Agent 的有效版本不符: %w", models.ErrVersionConflict)
	}
	return v, err
}

// PinRecording 必须在取得租约后、下发采集指令前调用。快照提交与默认切换、归档串行化。
func PinRecording(db *gorm.DB, session *models.RecordingSession, ids []uint64) (RecordingDecoders, error) {
	pins := make(RecordingDecoders)
	pid := session.ProductID
	if _, err := models.ResolveProductVersion(db, pid, 0, false); err != nil {
		return nil, err
	}
	err := models.WithProductLock(db, pid, func(tx *gorm.DB) error {
		var agents []models.Agent
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("product_id=? AND id IN ? AND lease_type=? AND lease_ref_id=?", pid, ids, models.AgentLeaseRecording, session.ID).Order("id").Find(&agents).Error; err != nil {
			return err
		}
		if len(agents) == 0 || len(agents) != len(ids) {
			return models.ErrPoolBusy
		}
		byVersion := map[uint]*Registry{}
		refs := map[uint64]models.ContractSnapshot{}
		for _, agent := range agents {
			v, err := AgentVersion(tx, agent, 0)
			if err != nil {
				return err
			}
			if byVersion[v.ID] == nil {
				// LoadVersion 的事务使用池内 search_path，必须与控制事务隔离。
				byVersion[v.ID], err = LoadVersion(db, pid, v.ID)
				if err != nil {
					return err
				}
			}
			pins[agent.ID] = byVersion[v.ID]
			refs[agent.ID] = pins[agent.ID].Snapshot(pid)
		}
		raw, err := json.Marshal(refs)
		if err != nil {
			return err
		}
		session.ContractSnapshots = raw
		res := tx.Model(session).Where("product_id=? AND contract_snapshots='{}'::jsonb", pid).Update("contract_snapshots", session.ContractSnapshots)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return models.ErrVersionConflict
		}
		return nil
	})
	return pins, err
}

// RestoreRecording 不从 Agent 或产品默认值推断缺失的快照。无法恢复时只保留原报文。
func RestoreRecording(db *gorm.DB, session *models.RecordingSession) RecordingDecoders {
	pins := make(RecordingDecoders)
	var refs map[uint64]models.ContractSnapshot
	if json.Unmarshal(session.ContractSnapshots, &refs) != nil {
		return pins
	}
	byVersion := map[uint]*Registry{}
	for id, ref := range refs {
		if ref.VersionID == 0 || ref.Fingerprint == "" {
			continue
		}
		reg, ok := byVersion[ref.VersionID]
		if !ok {
			reg, _ = LoadVersion(db, session.ProductID, ref.VersionID)
			byVersion[ref.VersionID] = reg
		}
		if reg != nil && reg.Snapshot(session.ProductID) == ref {
			pins[id] = reg
		}
	}
	return pins
}
