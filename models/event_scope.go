package models

import (
	"encoding/json"
	"fmt"
	"slices"

	"gorm.io/gorm"
)

type bindingKey struct {
	topic, service, operation string
	publisher, subscriber     uint64
}

func (b ContractEventBinding) key() bindingKey {
	k := bindingKey{topic: b.Topic, service: b.EntryServiceName, operation: b.EntryOperation}
	if b.PublisherProcessID != nil {
		k.publisher = *b.PublisherProcessID
	}
	if b.SubscriberProcessID != nil {
		k.subscriber = *b.SubscriberProcessID
	}
	return k
}

// EffectiveEventBindings 精确版本先占位，显式禁用也必须遮蔽同范围全局项。
func EffectiveEventBindings(db *gorm.DB, productID, versionID uint) ([]ContractEventBinding, error) {
	if db == nil {
		return nil, fmt.Errorf("事件绑定存储未就绪")
	}
	var rows []ContractEventBinding
	err := db.Where("product_id = ? AND version_id IN ?", productID, []uint{versionID, 0}).Order("version_id DESC, id ASC").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("查询事件绑定失败: %w", err)
	}
	seen := map[bindingKey]bool{}
	out := make([]ContractEventBinding, 0, len(rows))
	for _, b := range rows {
		k := b.key()
		if seen[k] {
			continue
		}
		seen[k] = true
		if b.Enabled {
			out = append(out, b)
		}
	}
	return out, resolveEventEntries(db, productID, versionID, out)
}

func (b ContractEventBinding) MatchesEntry(r RpcRecord, archID uint64) bool {
	return b.Enabled && b.EntryOperation != "" && b.EntryOperation == r.Operation &&
		(b.EntryServiceName == "" || b.EntryServiceName == r.ServiceName || slices.Contains(b.entryInstances, r.ServiceName)) &&
		(b.SubscriberProcessID == nil || *b.SubscriberProcessID == archID)
}

func (s RecordingSession) EventScope(db *gorm.DB, r RpcRecord) (uint, uint64, error) {
	snap, err := s.AgentContract(r.AgentID)
	if err != nil {
		return 0, 0, err
	}
	var rows []ProcessSnapshotItem
	if len(s.ProcessSnapshots) > 0 {
		if err := json.Unmarshal(s.ProcessSnapshots, &rows); err != nil {
			return 0, 0, err
		}
		for _, p := range rows {
			if p.ProcessID == r.ProcessID {
				return snap.VersionID, p.ArchProcessID, nil
			}
		}
	}
	var archID uint64
	if r.ProcessID != 0 {
		if err := db.Model(&Process{}).Where("id=?", r.ProcessID).Pluck("arch_process_id", &archID).Error; err != nil {
			return 0, 0, err
		}
	}
	return snap.VersionID, archID, nil
}

func (b ContractEventBinding) EntryConflict() bool { return b.scopeConflict }

// 从已认领的服务正向展开运行实例。操作仅用于查找唯一候选，无法确认时不扩大自动补挂范围。
func resolveEventEntries(db *gorm.DB, product, version uint, bindings []ContractEventBinding) error {
	if len(bindings) == 0 {
		return nil
	}
	type owner struct {
		ServiceName, ProtoServiceName, ContractName string
		ArchProcessID                               uint64
		ProvideMode                                 string
	}
	var owners []owner
	if err := db.Table((ModuleService{}).TableName()+" AS ms").
		Select("ms.service_name, ms.proto_service_name, c.service_name AS contract_name, c.provide_mode, mp.arch_process_id").
		Joins("LEFT JOIN "+(ServiceContract{}).TableName()+" c ON c.id=ms.contract_id AND c.product_id=ms.product_id").
		Joins("JOIN "+(ModuleProcessBinding{}).TableName()+" mp ON mp.module_element_id=ms.module_element_id AND mp.product_id=ms.product_id").
		Where("ms.product_id=?", product).Order("ms.id,mp.id").Scan(&owners).Error; err != nil {
		return err
	}
	var missing []string
	for _, b := range bindings {
		if b.EntryServiceName == "" && b.SubscriberProcessID == nil && b.EntryOperation != "" {
			missing = append(missing, b.EntryOperation)
		}
	}
	var ops []ProtoOperation
	if len(missing) > 0 && version != 0 {
		if err := db.Select("service_name,operation").Where("product_id=? AND version_id=? AND is_active AND operation IN ?", product, version, missing).Find(&ops).Error; err != nil {
			return err
		}
	}
	for i := range bindings {
		b := &bindings[i]
		svc := b.EntryServiceName
		if svc == "" {
			if b.SubscriberProcessID != nil {
				continue
			}
			for _, op := range ops {
				if op.Operation != b.EntryOperation {
					continue
				}
				if svc != "" && svc != op.ServiceName {
					svc = ""
					break
				}
				svc = op.ServiceName
			}
			if svc == "" {
				continue
			}
		}
		seen := map[uint64]bool{}
		multi := false
		for _, o := range owners {
			if o.ServiceName != svc && o.ProtoServiceName != svc && o.ContractName != svc {
				continue
			}
			seen[o.ArchProcessID] = true
			multi = multi || o.ProvideMode == "MULTI_IMPL"
			if b.SubscriberProcessID == nil || o.ArchProcessID == *b.SubscriberProcessID {
				b.entryInstances = append(b.entryInstances, o.ServiceName)
			}
		}
		if b.SubscriberProcessID != nil {
			b.scopeConflict = len(seen) > 0 && !seen[*b.SubscriberProcessID]
			continue
		}
		if len(seen) == 1 && !multi {
			for id := range seen {
				b.SubscriberProcessID = Uint64Ptr(id)
			}
			b.EntryServiceName = svc
		}
	}
	return nil
}
