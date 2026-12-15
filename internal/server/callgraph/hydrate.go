package callgraph

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"code-contract/models"
	"gorm.io/gorm"
)

// HydrationCache 快照与元数据内存缓存
type HydrationCache struct {
	ProcessNames     map[uint64]string
	ArchProcessNames map[uint64]string
	ProcToArchID     map[uint64]uint64
	ModuleNames      map[uint64]string
	ConnIndices      map[string]int
	nextConnIndex    int
}

// NewHydrationCache 构造水合缓存
func NewHydrationCache() *HydrationCache {
	return &HydrationCache{
		ProcessNames:     make(map[uint64]string),
		ArchProcessNames: make(map[uint64]string),
		ProcToArchID:     make(map[uint64]uint64),
		ModuleNames:      make(map[uint64]string),
		ConnIndices:      make(map[string]int),
		nextConnIndex:    1,
	}
}

// LoadFromSession 快照预热缓存
func (c *HydrationCache) LoadFromSession(session *models.RecordingSession) {
	if session == nil || len(session.ProcessSnapshots) == 0 {
		return
	}
	var snapshots []models.ProcessSnapshotItem
	if err := json.Unmarshal(session.ProcessSnapshots, &snapshots); err == nil {
		for _, s := range snapshots {
			if s.ProcessID > 0 && s.Name != "" {
				c.ProcessNames[s.ProcessID] = s.Name
			}
			if s.ArchProcessID > 0 && s.Name != "" {
				c.ArchProcessNames[s.ArchProcessID] = s.Name
			}
			if s.ProcessID > 0 && s.ArchProcessID > 0 {
				c.ProcToArchID[s.ProcessID] = s.ArchProcessID
			}
		}
	}
}

// LoadFromDB 数据库批量加载补齐
func (c *HydrationCache) LoadFromDB(db *gorm.DB, procIDs []uint64, modIDs []uint64) {
	if db == nil {
		return
	}
	if len(procIDs) > 0 {
		var procs []models.Process
		if err := db.Select("id", "arch_process_id").Where("id IN (?)", procIDs).Find(&procs).Error; err == nil {
			var archIDs []uint64
			for _, p := range procs {
				if p.ArchProcessID > 0 {
					archIDs = append(archIDs, p.ArchProcessID)
					c.ProcToArchID[p.ID] = p.ArchProcessID
				}
			}
			if len(archIDs) > 0 {
				var archProcs []models.ArchProcess
				if err := db.Select("id", "name").Where("id IN (?)", archIDs).Find(&archProcs).Error; err == nil {
					archMap := make(map[uint64]string)
					for _, ap := range archProcs {
						archMap[ap.ID] = ap.Name
					}
					for _, p := range procs {
						if name, ok := archMap[p.ArchProcessID]; ok {
							c.ProcessNames[p.ID] = name
							c.ArchProcessNames[p.ArchProcessID] = name
						}
					}
				}
			}
		}
	}

	if len(modIDs) > 0 {
		elemIDs := make([]uint, 0, len(modIDs))
		for _, id := range modIDs {
			elemIDs = append(elemIDs, uint(id))
		}
		var elems []models.PlatformArchElement
		if err := db.Select("id", "identifier", "name_cn", "name_en").Where("id IN (?)", elemIDs).Find(&elems).Error; err == nil {
			for _, el := range elems {
				c.ModuleNames[uint64(el.ID)] = el.DisplayName()
			}
		}
		missing := make([]uint, 0)
		for _, eid := range elemIDs {
			if _, ok := c.ModuleNames[uint64(eid)]; !ok {
				missing = append(missing, eid)
			}
		}
		if len(missing) > 0 {
			var profs []models.ArchProfile
			if err := db.Select("arch_element_id", "cached_identifier", "cached_name").Where("arch_element_id IN (?)", missing).Find(&profs).Error; err == nil {
				for _, p := range profs {
					name := strings.TrimSpace(p.CachedName)
					if name == "" {
						name = strings.TrimSpace(p.CachedIdentifier)
					}
					if name == "" {
						name = "未知模块"
					}
					if !strings.HasSuffix(name, "(已移除)") {
						name += " (已移除)"
					}
					c.ModuleNames[uint64(p.ArchElementID)] = name
				}
			}
		}
	}
}

// GetConnIndex 获取连接紧凑短编号
func (c *HydrationCache) GetConnIndex(connKey string) int {
	if idx, exists := c.ConnIndices[connKey]; exists {
		return idx
	}
	idx := c.nextConnIndex
	c.nextConnIndex++
	c.ConnIndices[connKey] = idx
	return idx
}

type headerMeta struct {
	PeerProcName     string `json:"peer_proc_name"`
	BizError         bool   `json:"biz_error"`
	BizStatusSummary string `json:"biz_status_summary"`
	MngTypeName      string `json:"mng_type_name"`
	MngMsgTypeName   string `json:"mng_msg_type_name"`
	MngProcName      string `json:"mng_proc_name"`
	MngRspResult     *bool  `json:"mng_rsp_result"`
}

type headerWrapper struct {
	Meta *headerMeta `json:"meta"`
}

// HydrateRecord 将单条 RpcRecord 转换为水合摘要
func (c *HydrationCache) HydrateRecord(r *models.RpcRecord) RpcRecordSummary {
	var meta headerMeta
	if len(r.HeadersJSON) > 0 {
		var hw headerWrapper
		if err := json.Unmarshal(r.HeadersJSON, &hw); err == nil && hw.Meta != nil {
			meta = *hw.Meta
		}
	}

	connIdx := c.GetConnIndex(r.ConnKey)
	procName := c.ProcessNames[r.ProcessID]
	archProcIDStr := ""
	archProcName := ""
	if r.ProcessID > 0 {
		if archID, ok := c.ProcToArchID[r.ProcessID]; ok && archID > 0 {
			archProcIDStr = strconv.FormatUint(archID, 10)
			archProcName = c.ArchProcessNames[archID]
		}
		if archProcName == "" {
			archProcName = c.ArchProcessNames[r.ProcessID]
		}
	}
	if archProcIDStr == "" {
		if r.Direction == models.RpcDirIngress && r.DstArchProcessID != nil && *r.DstArchProcessID > 0 {
			archProcIDStr = strconv.FormatUint(*r.DstArchProcessID, 10)
		} else if r.Direction == models.RpcDirEgress && r.SrcArchProcessID != nil && *r.SrcArchProcessID > 0 {
			archProcIDStr = strconv.FormatUint(*r.SrcArchProcessID, 10)
		}
	}

	var srcModIDStr, dstModIDStr *string
	var srcModName, dstModName string
	if r.SrcModuleID != nil && *r.SrcModuleID > 0 {
		s := strconv.FormatUint(*r.SrcModuleID, 10)
		srcModIDStr = &s
		srcModName = c.ModuleNames[*r.SrcModuleID]
	}
	if r.DstModuleID != nil && *r.DstModuleID > 0 {
		s := strconv.FormatUint(*r.DstModuleID, 10)
		dstModIDStr = &s
		dstModName = c.ModuleNames[*r.DstModuleID]
	}

	var rspCapturedStr string
	if r.RspCapturedAtNs != nil {
		rspCapturedStr = strconv.FormatInt(*r.RspCapturedAtNs, 10)
	}

	snoStr := r.SNO.String()
	statusCodeStr := r.StatusCode.String()
	mngTypeName := meta.MngTypeName
	if mngTypeName == "" {
		mngTypeName = meta.MngMsgTypeName
	}

	return RpcRecordSummary{
		ID:               strconv.FormatUint(r.ID, 10),
		SessionID:        strconv.FormatUint(r.SessionID, 10),
		SeqNo:            r.SeqNo,
		ProcessID:        strconv.FormatUint(r.ProcessID, 10),
		ArchProcessID:    archProcIDStr,
		ProcessName:      procName,
		ArchProcessName:  archProcName,
		PeerProcName:     meta.PeerProcName,
		ConnKey:          r.ConnKey,
		ConnIndex:        connIdx,
		Direction:        r.Direction,
		ExchangeType:     r.ExchangeType,
		SrcAddr:          r.SrcAddr,
		DstAddr:          r.DstAddr,
		ReqCapturedAtNs:  strconv.FormatInt(r.ReqCapturedAtNs, 10),
		RspCapturedAtNs:  rspCapturedStr,
		SNO:              snoStr,
		ServiceName:      r.ServiceName,
		Operation:        r.Operation,
		LatencyUs:        r.LatencyUs,
		StatusCode:       statusCodeStr,
		BizError:         meta.BizError,
		BizStatusSummary: meta.BizStatusSummary,
		TraceID:          r.TraceID,
		SpanID:           r.SpanID,
		FatherSpanID:     r.FatherSpanID,
		SrcModuleID:      srcModIDStr,
		SrcModuleName:    srcModName,
		DstModuleID:      dstModIDStr,
		DstModuleName:    dstModName,
		DecodeStatus:     r.DecodeStatus,
		IsTruncated:      r.IsTruncated,
		IsReplayable:     r.IsReplayable,
		MngTypeName:      mngTypeName,
		MngProcName:      meta.MngProcName,
		MngRspResult:     meta.MngRspResult,
		CreatedAt:        r.CreatedAt.Format(time.RFC3339),
	}
}

// HydrateRecords 批量水合
func HydrateRecords(db *gorm.DB, session *models.RecordingSession, records []models.RpcRecord) []RpcRecordSummary {
	cache := NewHydrationCache()
	if session != nil {
		cache.LoadFromSession(session)
	}

	var missingProcIDs []uint64
	var modIDs []uint64
	seenProc := make(map[uint64]bool)
	seenMod := make(map[uint64]bool)

	for _, r := range records {
		if r.ProcessID > 0 && !seenProc[r.ProcessID] {
			seenProc[r.ProcessID] = true
			if cache.ProcessNames[r.ProcessID] == "" || cache.ProcToArchID[r.ProcessID] == 0 {
				missingProcIDs = append(missingProcIDs, r.ProcessID)
			}
		}
		if r.SrcModuleID != nil && *r.SrcModuleID > 0 && !seenMod[*r.SrcModuleID] {
			seenMod[*r.SrcModuleID] = true
			modIDs = append(modIDs, *r.SrcModuleID)
		}
		if r.DstModuleID != nil && *r.DstModuleID > 0 && !seenMod[*r.DstModuleID] {
			seenMod[*r.DstModuleID] = true
			modIDs = append(modIDs, *r.DstModuleID)
		}
	}

	if len(missingProcIDs) > 0 || len(modIDs) > 0 {
		cache.LoadFromDB(db, missingProcIDs, modIDs)
	}

	res := make([]RpcRecordSummary, len(records))
	for i := range records {
		res[i] = cache.HydrateRecord(&records[i])
	}
	return res
}
