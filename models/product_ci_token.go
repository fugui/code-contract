package models

import (
	"time"

	"code-contract/config"
)

// ProductCIToken 分产品 CI/CD 机器门禁凭据表 (contract_product_ci_tokens, ADR-36 §3.3)。
// 遵循「1 产品 1 专属机器 Token → 服务端派生可信 product_id」标准隔离范式。
type ProductCIToken struct {
	ID          uint64     `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID   uint       `gorm:"not null;uniqueIndex:uk_contract_prod_ci_tok_prod" json:"product_id"`
	TokenSHA256 string     `gorm:"size:64;not null;uniqueIndex:uk_contract_prod_ci_tok_hash" json:"-"`
	TokenHint   string     `gorm:"size:32;not null;default:''" json:"token_hint"`
	Description string     `gorm:"size:255;not null;default:''" json:"description"`
	RotatedBy   uint       `gorm:"not null;default:0" json:"rotated_by"`
	RotatedAt   *time.Time `json:"rotated_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// TableName 指定带模块前缀的数据表名。
func (ProductCIToken) TableName() string {
	return config.TablePrefix + "product_ci_tokens"
}
