package models

import (
	"strings"
	"time"

	"code-contract/config"
	"gorm.io/datatypes"
)

const (
	DocSymbolService = "SERVICE"
	DocSymbolMethod  = "METHOD"
	DocSymbolMessage = "MESSAGE"
	DocSymbolEnum    = "ENUM"
)

// 24. ProtoDocSymbol 活体接口参考文档符号与注释元数据表 (contract_proto_doc_symbols, F-18 / M23)
type ProtoDocSymbol struct {
	VersionID           uint           `gorm:"default:0;index" json:"version_id"`
	ID                  uint64         `gorm:"primaryKey;autoIncrement" json:"id"`
	SchemaID            uint64         `gorm:"not null;uniqueIndex:uk_contract_pdoc_schema_kind_full,priority:1;index:idx_contract_pdoc_schema" json:"schema_id"`
	Schema              *ProtoSchema   `gorm:"foreignKey:SchemaID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
	SymbolKind          string         `gorm:"size:16;not null;uniqueIndex:uk_contract_pdoc_schema_kind_full,priority:2;check:chk_contract_pdoc_kind,symbol_kind IN ('SERVICE','METHOD','MESSAGE','ENUM')" json:"symbol_kind"`
	FullName            string         `gorm:"size:255;not null;uniqueIndex:uk_contract_pdoc_schema_kind_full,priority:3;index:idx_contract_pdoc_fullname" json:"full_name"`
	PackageName         string         `gorm:"size:128;not null;index:idx_contract_pdoc_pkg" json:"package_name"`
	ShortName           string         `gorm:"size:128;not null" json:"short_name"`
	ProtoFile           string         `gorm:"size:255;not null" json:"proto_file"`
	StartLine           int            `gorm:"not null;default:0" json:"start_line"`
	EndLine             int            `gorm:"not null;default:0" json:"end_line"`
	LeadingComments     string         `gorm:"type:text;not null;default:''" json:"leading_comments"`
	TrailingComments    string         `gorm:"type:text;not null;default:''" json:"trailing_comments"`
	Summary             string         `gorm:"size:512;not null;default:''" json:"summary"`
	IsDeprecated        bool           `gorm:"not null;default:false;index:idx_contract_pdoc_deprecated" json:"is_deprecated"`
	DeprecationReason   string         `gorm:"size:512;not null;default:''" json:"deprecation_reason"`
	OwnerTag            string         `gorm:"size:128;not null;default:''" json:"owner_tag"`
	ErrorCodesJSON      datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"error_codes_json"`
	FieldsMetaJSON      datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"fields_meta_json"`
	DefaultRequestJSON  datatypes.JSON `gorm:"type:jsonb;not null;default:'null'" json:"default_request_json"`
	DefaultResponseJSON datatypes.JSON `gorm:"type:jsonb;not null;default:'null'" json:"default_response_json"`
	SearchText          string         `gorm:"type:text;not null;default:''" json:"-"`
	CreatedAt           time.Time      `json:"created_at"`
	UpdatedAt           time.Time      `json:"updated_at"`
}

func (ProtoDocSymbol) TableName() string { return config.TablePrefix + "proto_doc_symbols" }

// EnsureSearchText 在未预先生成纯净检索文本时，按符号及结构化字段兜底填充小写 search_text。
func (m *ProtoDocSymbol) EnsureSearchText() {
	if m == nil || m.SearchText != "" {
		return
	}
	parts := []string{
		m.FullName,
		m.ShortName,
		m.Summary,
		m.LeadingComments,
		m.TrailingComments,
		m.OwnerTag,
		m.DeprecationReason,
		string(m.ErrorCodesJSON),
		string(m.FieldsMetaJSON),
	}
	m.SearchText = strings.ToLower(strings.Join(parts, " "))
}
