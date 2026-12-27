package graph

import (
	"context"
	"strings"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"
	"gorm.io/gorm"
)

// PubSubTopologyEdgeDTO 只读 PUB/SUB 契约事件拓扑叠加边（不写入 contract_module_dependencies）
type PubSubTopologyEdgeDTO struct {
	BindingID             uint64 `json:"binding_id"`
	Topic                 string `json:"topic"`
	PayloadSchema         string `json:"payload_schema"`
	CorrelationField      string `json:"correlation_field"`
	EntryServiceName      string `json:"entry_service_name,omitempty"`
	EntryOperation        string `json:"entry_operation,omitempty"`
	Stateful              bool   `json:"stateful"`
	PublisherProcessID    uint64 `json:"publisher_process_id,omitempty"`
	PublisherProcessName  string `json:"publisher_process_name,omitempty"`
	SubscriberProcessID   uint64 `json:"subscriber_process_id,omitempty"`
	SubscriberProcessName string `json:"subscriber_process_name,omitempty"`
	PublisherModuleIDs    []uint `json:"publisher_module_ids,omitempty"`
	SubscriberModuleIDs   []uint `json:"subscriber_module_ids,omitempty"`
	ObservedEventCount    int64  `json:"observed_event_count"`
}

// PubSubTopologyEdgesResponseDTO 返回 GET /api/topology/pubsub-events 载荷
type PubSubTopologyEdgesResponseDTO struct {
	ProductID uint                    `json:"product_id"`
	Edges     []PubSubTopologyEdgeDTO `json:"edges"`
}

// BuildPubSubTopologyEdges 构建产品隔离的只读 PUB/SUB 契约事件拓扑叠加边
func BuildPubSubTopologyEdges(ctx context.Context, db *gorm.DB, productID uint) (*PubSubTopologyEdgesResponseDTO, error) {
	out := &PubSubTopologyEdgesResponseDTO{
		ProductID: productID,
		Edges:     []PubSubTopologyEdgeDTO{},
	}
	if db == nil {
		return out, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !db.Migrator().HasTable(&models.ContractEventBinding{}) {
		return out, nil
	}

	var bindings []models.ContractEventBinding
	bq := db.WithContext(ctx).Where("enabled = ?", true)
	if productID > 0 {
		bq = bq.Where("product_id = ?", productID)
	}
	if err := bq.Order("id ASC").Find(&bindings).Error; err != nil {
		return nil, err
	}
	if len(bindings) == 0 {
		return out, nil
	}

	snap, err := archsnap.LoadProductArchSnapshot(db.WithContext(ctx), productID)
	if err != nil {
		return nil, err
	}

	procNameMap := make(map[uint64]string)
	if db.Migrator().HasTable(&models.ArchProcess{}) {
		var procs []models.ArchProcess
		pq := db.WithContext(ctx).Select("id", "name", "code")
		if productID > 0 {
			pq = pq.Where("product_id = ?", productID)
		}
		if err := pq.Find(&procs).Error; err == nil {
			for _, p := range procs {
				name := strings.TrimSpace(p.Name)
				if name == "" {
					name = p.Code
				}
				procNameMap[p.ID] = name
			}
		}
	}

	eventCountByTopic := make(map[string]int64)
	if db.Migrator().HasTable(&models.ContractEventRecord{}) {
		type topicCountRow struct {
			Topic string `gorm:"column:topic"`
			Cnt   int64  `gorm:"column:cnt"`
		}
		var rows []topicCountRow
		eq := db.WithContext(ctx).Model(&models.ContractEventRecord{}).
			Select("topic, COUNT(*) AS cnt")
		if productID > 0 {
			eq = eq.Where("product_id = ?", productID)
		}
		if err := eq.Group("topic").Scan(&rows).Error; err == nil {
			for _, r := range rows {
				eventCountByTopic[r.Topic] = r.Cnt
			}
		}
	}

	for _, b := range bindings {
		var pubID, subID uint64
		var pubMods, subMods []uint
		if b.PublisherProcessID != nil && *b.PublisherProcessID > 0 {
			pubID = *b.PublisherProcessID
			pubMods = snap.BoundModuleIDs(pubID)
		}
		if b.SubscriberProcessID != nil && *b.SubscriberProcessID > 0 {
			subID = *b.SubscriberProcessID
			subMods = snap.BoundModuleIDs(subID)
		}
		out.Edges = append(out.Edges, PubSubTopologyEdgeDTO{
			BindingID:             b.ID,
			Topic:                 b.Topic,
			PayloadSchema:         b.PayloadSchema,
			CorrelationField:      b.CorrelationField,
			EntryServiceName:      b.EntryServiceName,
			EntryOperation:        b.EntryOperation,
			Stateful:              b.Stateful,
			PublisherProcessID:    pubID,
			PublisherProcessName:  procNameMap[pubID],
			SubscriberProcessID:   subID,
			SubscriberProcessName: procNameMap[subID],
			PublisherModuleIDs:    pubMods,
			SubscriberModuleIDs:   subMods,
			ObservedEventCount:    eventCountByTopic[b.Topic],
		})
	}
	return out, nil
}
