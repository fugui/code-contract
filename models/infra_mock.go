package models

import (
	"time"

	"code-contract/config"
	"gorm.io/datatypes"
)

// InfraMockFixture 产品级基础设施公共兜底 Mock 夹具表 (contract_infra_mock_fixtures)
// 用于为异常路径/框架横切等健康录制期未上线的冷路径只读依赖提供零外泄可复用二进制兜底响应。
type InfraMockFixture struct {
	ID             uint64         `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID      uint           `gorm:"not null;default:0;uniqueIndex:uk_contract_infra_mock_prod_svc_op,priority:1;index:idx_contract_infra_mock_prod_enabled,priority:1" json:"product_id"`
	ServiceName    string         `gorm:"size:128;not null;uniqueIndex:uk_contract_infra_mock_prod_svc_op,priority:2" json:"service_name"`
	Operation      string         `gorm:"size:128;not null;uniqueIndex:uk_contract_infra_mock_prod_svc_op,priority:3" json:"operation"`
	StatusCode     U64Numeric     `gorm:"type:numeric(20,0);not null;default:0" json:"status_code,string"`
	RspPayloadJSON datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'" json:"rsp_payload_json"`
	RawReqPacket   []byte         `gorm:"type:bytea" json:"-"`
	RawRspPacket   []byte         `gorm:"type:bytea" json:"-"`
	SourceRecordID *uint64        `gorm:"index:idx_contract_infra_mock_src_rec" json:"source_record_id,omitempty"`
	Enabled        bool           `gorm:"not null;default:true;index:idx_contract_infra_mock_prod_enabled,priority:2" json:"enabled"`
	Description    string         `gorm:"size:255;not null;default:''" json:"description"`
	CreatedBy      string         `gorm:"size:64;not null;default:''" json:"created_by"`
	UpdatedBy      string         `gorm:"size:64;not null;default:''" json:"updated_by"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

func (InfraMockFixture) TableName() string { return config.TablePrefix + "infra_mock_fixtures" }
