package models

import (
	"errors"
	"log"
	"strconv"
	"strings"
	"time"

	"code-contract/config"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 静态检查与词汇治理领域常量
const (
	RuleCategoryNaming    = "NAMING"
	RuleCategoryComment   = "COMMENT"
	RuleCategoryPackage   = "PACKAGE"
	RuleCategoryStyle     = "STYLE"
	RuleCategoryDuplicate = "DUPLICATE"
	RuleCategoryVocab     = "VOCAB"

	RuleScopePackage   = "PACKAGE"
	RuleScopeService   = "SERVICE"
	RuleScopeRPC       = "RPC"
	RuleScopeMessage   = "MESSAGE"
	RuleScopeField     = "FIELD"
	RuleScopeEnum      = "ENUM"
	RuleScopeEnumValue = "ENUM_VALUE"
	RuleScopeFile      = "FILE"

	BuiltinLinterSeedRevKey    = "builtin_linter_seed_rev"
	BuiltinVocabSeedRevKey     = "builtin_vocab_seed_rev"
	TargetBuiltinLinterSeedRev = 1
	TargetBuiltinVocabSeedRev  = 1

	RuleSeverityError   = "ERROR"
	RuleSeverityWarning = "WARNING"
	RuleSeverityInfo    = "INFO"

	RuleModeRegex        = "REGEX"
	RuleModeStructure    = "STRUCTURE"
	RuleModeComment      = "COMMENT"
	RuleModeASTDuplicate = "AST_DUPLICATE"
	RuleModeVocab        = "VOCAB"

	VocabSourceManual       = "MANUAL"
	VocabSourceBuiltinSeed  = "BUILTIN_SEED"
	VocabSourceLLMSuggested = "LLM_SUGGESTED"

	CheckTriggerGitSync  = "GIT_SYNC"
	CheckTriggerMRGate   = "MR_GATE"
	CheckTriggerSchedule = "SCHEDULE"

	ReportStatusPassed = "PASSED"
	ReportStatusWarn   = "WARN"
	ReportStatusFailed = "FAILED"

	LLMStatusSucceeded       = "SUCCEEDED"
	LLMStatusHitCache        = "HIT_CACHE"
	LLMStatusTimeoutFallback = "TIMEOUT_FALLBACK"
	LLMStatusErrorFallback   = "ERROR_FALLBACK"
	LLMStatusSkipped         = "SKIPPED"

	SuggestionSourceRuleTemplate = "RULE_TEMPLATE"
	SuggestionSourceVocabMatch   = "VOCAB_MATCH"
	SuggestionSourceASTDup       = "AST_DUP"
	SuggestionSourceLLMSuggested = "LLM_SUGGESTED"
)

// RuleExemptionConfig 规则豁免配置结构（对应 exemption_rule JSONB）
type RuleExemptionConfig struct {
	ExcludePaths      []string `json:"exclude_paths,omitempty"`
	ExcludePackages   []string `json:"exclude_packages,omitempty"`
	ExcludeCategories []string `json:"exclude_categories,omitempty"`
}

// DuplicateMemberDTO 重复结构体簇成员契约（冻结）
type DuplicateMemberDTO struct {
	ProtoFile string `json:"proto_file"`
	Package   string `json:"package"`
	Message   string `json:"message"`
	FileLine  int    `json:"file_line"`
	FieldCnt  int    `json:"field_cnt"`
}

// DuplicateGroupDTO 重复结构体探测簇前端渲染 DTO（冻结）
type DuplicateGroupDTO struct {
	ClusterHash string               `json:"cluster_hash"`
	Similarity  float64              `json:"similarity"` // Jaccard >= 0.85
	Suggestion  string               `json:"suggestion"`
	Members     []DuplicateMemberDTO `json:"members"`
}

// CheckRule #25 Protobuf 静态检查规则配置表
type CheckRule struct {
	ID                 uint64         `gorm:"primaryKey" json:"id"`
	RuleCode           string         `gorm:"size:64;uniqueIndex;not null" json:"rule_code"`
	Name               string         `gorm:"size:128;not null" json:"name"`
	Category           string         `gorm:"size:32;not null;index" json:"category"`
	TargetScope        string         `gorm:"size:32;not null" json:"target_scope"`
	Severity           string         `gorm:"size:16;not null;default:'WARNING'" json:"severity"`
	CheckMode          string         `gorm:"size:32;not null;default:'REGEX'" json:"check_mode"`
	Pattern            string         `gorm:"type:text" json:"pattern"`
	Description        string         `gorm:"type:text" json:"description"`
	SuggestionTemplate string         `gorm:"type:text" json:"suggestion_template"`
	ExemptionRule      datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'" json:"exemption_rule"`
	IsBuiltin          bool           `gorm:"not null;default:false" json:"is_builtin"`
	IsEnabled          bool           `gorm:"not null;default:true;index" json:"is_enabled"`
	UpdatedBy          uint           `gorm:"default:0" json:"updated_by"`
	CreatedAt          time.Time      `json:"created_at"`
	UpdatedAt          time.Time      `json:"updated_at"`
}

// TableName 指定带模块前缀的数据表名
func (CheckRule) TableName() string {
	return config.TablePrefix + "check_rules"
}

// VocabularyTerm #26 Protobuf 标准词汇/词根库表
type VocabularyTerm struct {
	ID            uint64         `gorm:"primaryKey" json:"id"`
	Term          string         `gorm:"size:64;uniqueIndex;not null" json:"term"`
	DescriptionEn string         `gorm:"size:256" json:"description_en"`
	DescriptionZh string         `gorm:"size:256;not null" json:"description_zh"`
	Aliases       datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"aliases"`
	SimilarTerms  datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"similar_terms"`
	Domain        string         `gorm:"size:64;index;not null;default:'GENERAL'" json:"domain"`
	Source        string         `gorm:"size:32;not null;default:'MANUAL';index" json:"source"`
	IsApproved    bool           `gorm:"not null;default:true;index" json:"is_approved"`
	CreatedBy     uint           `gorm:"default:0" json:"created_by"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

// TableName 指定带模块前缀的数据表名
func (VocabularyTerm) TableName() string {
	return config.TablePrefix + "vocabulary_terms"
}

// CheckReport #27 Protobuf 静态检查报告汇总表
type CheckReport struct {
	VersionID           uint                `gorm:"default:0;index" json:"version_id"`
	ID                  uint64              `gorm:"primaryKey" json:"id"`
	ProductID           uint                `gorm:"not null;default:0;index:idx_contract_check_report_product" json:"product_id"`
	GitRepoID           *uint64             `gorm:"index" json:"git_repo_id,omitempty"`
	BundleID            *uint64             `gorm:"index" json:"bundle_id,omitempty"`
	ProtoFileID         *uint64             `gorm:"index" json:"proto_file_id,omitempty"`
	SchemaID            *uint64             `gorm:"index" json:"schema_id,omitempty"`
	MRCheckRunID        *uint64             `gorm:"index" json:"mr_check_run_id,omitempty"`
	TriggerSource       string              `gorm:"size:32;not null;default:'MANUAL'" json:"trigger_source"`
	Status              string              `gorm:"size:16;not null" json:"status"`
	ErrorCount          int                 `gorm:"not null;default:0" json:"error_count"`
	WarningCount        int                 `gorm:"not null;default:0" json:"warning_count"`
	InfoCount           int                 `gorm:"not null;default:0" json:"info_count"`
	DuplicateGroupCount int                 `gorm:"not null;default:0" json:"duplicate_group_count"`
	LLMStatus           string              `gorm:"size:32;not null;default:'SKIPPED'" json:"llm_status"`
	DurationMs          int                 `gorm:"not null;default:0" json:"duration_ms"`
	TriggeredBy         uint                `gorm:"default:0" json:"triggered_by"`
	CreatedAt           time.Time           `json:"created_at"`
	Violations          []CheckViolation    `gorm:"foreignKey:ReportID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"violations,omitempty"`
	DuplicateGroups     []DuplicateGroupDTO `gorm:"-" json:"duplicate_groups,omitempty"`
}

// TableName 指定带模块前缀的数据表名
func (CheckReport) TableName() string {
	return config.TablePrefix + "check_reports"
}

// CheckViolation #28 Protobuf 检查报告明细项表
type CheckViolation struct {
	ID                   uint64         `gorm:"primaryKey" json:"id"`
	ReportID             uint64         `gorm:"index;not null" json:"report_id"`
	RuleID               *uint64        `gorm:"index" json:"rule_id,omitempty"`
	RuleCode             string         `gorm:"size:64;not null;index" json:"rule_code"`
	Severity             string         `gorm:"size:16;not null;index" json:"severity"`
	ProtoFile            string         `gorm:"size:512;not null;index" json:"proto_file"`
	SymbolPath           string         `gorm:"size:256;not null;index" json:"symbol_path"`
	FileLine             int            `gorm:"not null;default:1" json:"file_line"`
	FileColumn           int            `gorm:"not null;default:1" json:"file_column"`
	Message              string         `gorm:"type:text;not null" json:"message"`
	Suggestion           string         `gorm:"type:text" json:"suggestion"`
	SuggestionSource     string         `gorm:"size:32;not null;default:'RULE_TEMPLATE'" json:"suggestion_source"`
	DuplicateClusterHash string         `gorm:"size:64;index" json:"duplicate_cluster_hash,omitempty"`
	DuplicateSimilarity  float64        `gorm:"default:0" json:"duplicate_similarity,omitempty"`
	MetadataJSON         datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'" json:"metadata_json,omitempty"`
	CreatedAt            time.Time      `json:"created_at"`
}

// TableName 指定带模块前缀的数据表名
func (CheckViolation) TableName() string {
	return config.TablePrefix + "check_violations"
}

// EnsureBuiltinCheckRules 幂等初始化并按版本迁移内置静态检查规则（保留管理员自定义修改）
func EnsureBuiltinCheckRules(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	builtins := []CheckRule{
		{
			RuleCode:           "PKG_NAMING",
			Name:               "层级小写包名规范",
			Category:           RuleCategoryPackage,
			TargetScope:        RuleScopePackage,
			Severity:           RuleSeverityError,
			CheckMode:          RuleModeStructure,
			Pattern:            `^[a-z][a-z0-9]*(\.[a-z][a-z0-9]*)+$`,
			Description:        "Protobuf package 必须为全小写点分格式，体现「模块.子模块」层级（至少两段，如 po.podrv.porfp），禁止大写与下划线；默认不引入 v1/v2 版本号段。依据《Protobuf 接口设计与开发规范》",
			SuggestionTemplate: "包名 {symbol} 应采用「模块.子模块」层级的全小写点分格式且默认不带版本号，例如 {example}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "SVC_PASCAL_CASE",
			Name:               "Service 大驼峰命名",
			Category:           RuleCategoryNaming,
			TargetScope:        RuleScopeService,
			Severity:           RuleSeverityError,
			CheckMode:          RuleModeRegex,
			Pattern:            `^[A-Z][A-Za-z0-9]*$`,
			Description:        "Service 服务定义名必须采用 PascalCase 大驼峰格式，且不含下划线",
			SuggestionTemplate: "服务名 {symbol} 应采用大驼峰 (PascalCase) 命名，例如 {example}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "RPC_PASCAL_CASE",
			Name:               "RPC 方法大驼峰命名",
			Category:           RuleCategoryNaming,
			TargetScope:        RuleScopeRPC,
			Severity:           RuleSeverityError,
			CheckMode:          RuleModeRegex,
			Pattern:            `^[A-Z][A-Za-z0-9]*$`,
			Description:        "RPC 方法名必须采用 PascalCase 大驼峰格式，且不含下划线",
			SuggestionTemplate: "RPC 方法名 {symbol} 应采用大驼峰 (PascalCase) 命名，例如 {example}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "MSG_PASCAL_CASE",
			Name:               "Message 大驼峰命名",
			Category:           RuleCategoryNaming,
			TargetScope:        RuleScopeMessage,
			Severity:           RuleSeverityError,
			CheckMode:          RuleModeRegex,
			Pattern:            `^[A-Z][A-Za-z0-9]*$`,
			Description:        "Message 结构体名称必须采用 PascalCase 大驼峰格式",
			SuggestionTemplate: "消息名 {symbol} 应采用大驼峰 (PascalCase) 命名，例如 {example}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "FIELD_CAMEL_CASE",
			Name:               "Field 小驼峰命名",
			Category:           RuleCategoryNaming,
			TargetScope:        RuleScopeField,
			Severity:           RuleSeverityError,
			CheckMode:          RuleModeRegex,
			Pattern:            `^[a-z][a-zA-Z0-9]*$`,
			Description:        "Message 字段必须采用 lowerCamelCase 小驼峰命名（禁止 snake_case 与大写开头）；HSI 大写下划线场景可通过豁免规则配置排除。依据《Protobuf 接口设计与开发规范》",
			SuggestionTemplate: "字段名 {symbol} 应采用小驼峰 (camelCase) 命名，例如 {expected}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "FIELD_CASE_INSENSITIVE_UNIQUE",
			Name:               "Message 字段忽略大小写唯一性",
			Category:           RuleCategoryNaming,
			TargetScope:        RuleScopeField,
			Severity:           RuleSeverityError,
			CheckMode:          RuleModeStructure,
			Pattern:            "",
			Description:        "同一 Message 内禁止出现忽略大小写后重名的字段（如 systemState 与 systemstate），否则 protoc 生成 C++ 访问器函数将发生重定义编译失败",
			SuggestionTemplate: "字段 {symbol} 与同消息内其他字段在忽略大小写后冲突，请重命名以避免 C++ 访问器重定义",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "ENUM_PASCAL_CASE",
			Name:               "Enum 大驼峰命名",
			Category:           RuleCategoryNaming,
			TargetScope:        RuleScopeEnum,
			Severity:           RuleSeverityWarning,
			CheckMode:          RuleModeRegex,
			Pattern:            `^[A-Z][A-Za-z0-9]*$`,
			Description:        "Enum 枚举类型名称必须采用 PascalCase 大驼峰格式，不含下划线。依据《Protobuf 接口设计与开发规范》",
			SuggestionTemplate: "枚举类型名 {symbol} 应采用大驼峰 (PascalCase) 命名，例如 {expected}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "ENUM_UPPER_SNAKE_WITH_PREFIX",
			Name:               "Enum 枚举值全大写下划线及前缀规范",
			Category:           RuleCategoryNaming,
			TargetScope:        RuleScopeEnumValue,
			Severity:           RuleSeverityWarning,
			CheckMode:          RuleModeStructure,
			Pattern:            `^[A-Z][A-Z0-9]*(_[A-Z0-9]+)*$`,
			Description:        "枚举值应使用 UPPER_SNAKE_CASE 格式，并推荐携带枚举名 UPPER_SNAKE 前缀避免同包命名冲突",
			SuggestionTemplate: "枚举值 {symbol} 建议使用大写下划线并带枚举前缀，例如 {expected}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "ENUM_ZERO_UNSPECIFIED",
			Name:               "Enum 0号枚举 UNSPECIFIED 规范",
			Category:           RuleCategoryStyle,
			TargetScope:        RuleScopeEnumValue,
			Severity:           RuleSeverityWarning,
			CheckMode:          RuleModeStructure,
			Pattern:            `.*_(UNSPECIFIED|UNKNOWN)$`,
			Description:        "枚举 0 号默认值建议以 _UNSPECIFIED 或 _UNKNOWN 结尾以明确未赋值态；例外：二态开关量（Enable/Disable、Ok/Nok）、客观事实（周/季节）及嵌入式 0 值优化场景。依据《Protobuf 接口设计与开发规范》",
			SuggestionTemplate: "枚举 0 号默认值 {symbol} 建议命名为 {expected}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "ENUM_NO_MIN_MAX_PLACEHOLDER",
			Name:               "枚举禁用 _MIN/_MAX/_COUNT 技术占位符",
			Category:           RuleCategoryStyle,
			TargetScope:        RuleScopeEnumValue,
			Severity:           RuleSeverityWarning,
			CheckMode:          RuleModeStructure,
			Pattern:            "",
			Description:        "枚举内禁止定义 _MIN/_MAX/_COUNT 等边界占位枚举项：锁死演进空间且 protoc 已自动生成边界常量与 IsValid() 判定。依据《Protobuf 接口设计与开发规范》",
			SuggestionTemplate: "枚举项 {symbol} 为技术占位符，请删除并使用 protoc 生成的边界常量或 IsValid() 判定",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "ENUM_FIRST_VALUE_ZERO",
			Name:               "枚举首个枚举值必须为 0",
			Category:           RuleCategoryStyle,
			TargetScope:        RuleScopeEnumValue,
			Severity:           RuleSeverityWarning,
			CheckMode:          RuleModeStructure,
			Pattern:            "",
			Description:        "每个 Enum 的首个枚举值必须为 0（proto2 编译器不强制校验，需静态检查兜底，避免默认值未定义）。依据《Protobuf 接口设计与开发规范》",
			SuggestionTemplate: "枚举 {symbol} 的首个枚举值必须为 0，请调整首项枚举值为 0（如 {expected} = 0）",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "SVC_SINGLE_PER_FILE",
			Name:               "单文件仅定义一个 Service",
			Category:           RuleCategoryStyle,
			TargetScope:        RuleScopeService,
			Severity:           RuleSeverityWarning,
			CheckMode:          RuleModeStructure,
			Pattern:            "",
			Description:        "每个 .proto 文件仅允许定义一个 Service，便于服务边界拆分与独立演进。依据《Protobuf 接口设计与开发规范》",
			SuggestionTemplate: "文件已定义多个 Service，请将多余服务 {symbol} 拆分至独立的 *Service.proto 文件",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "FILE_NAMING",
			Name:               "Proto 文件大驼峰及后缀命名规范",
			Category:           RuleCategoryNaming,
			TargetScope:        RuleScopeFile,
			Severity:           RuleSeverityWarning,
			CheckMode:          RuleModeRegex,
			Pattern:            `^[A-Z][A-Za-z0-9]*(Service|Msg)(T)?\.proto$`,
			Description:        "Proto 文件名应采用 PascalCase 并携带 Service 或 Msg 后缀（T 接口可追加 T 后缀，如 SystemMonitorService.proto、PubsubMsg.proto、LotDefineServiceT.proto）；常数类等特例可通过豁免规则排除。依据《Protobuf 接口设计与开发规范》",
			SuggestionTemplate: "文件名 {symbol} 应采用大驼峰并以 Service.proto / Msg.proto（或 ServiceT.proto / MsgT.proto）结尾，例如 {expected}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "DD_FILE_NO_SERVICE",
			Name:               "数据定义文件 (*Msg.proto) 禁止定义 Service",
			Category:           RuleCategoryStyle,
			TargetScope:        RuleScopeService,
			Severity:           RuleSeverityWarning,
			CheckMode:          RuleModeStructure,
			Pattern:            "",
			Description:        "以 Msg.proto（或 MsgT.proto）结尾的数据定义文件仅用于定义公共数据结构，禁止在其中声明 Service。依据《Protobuf 接口设计与开发规范》",
			SuggestionTemplate: "数据定义文件不应定义 Service {symbol}，请迁移至对应的 *Service.proto 文件",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "DD_FILE_NO_REQ_RPL",
			Name:               "数据定义文件 (*Msg.proto) 禁用 Req/Rpl 后缀消息",
			Category:           RuleCategoryStyle,
			TargetScope:        RuleScopeMessage,
			Severity:           RuleSeverityWarning,
			CheckMode:          RuleModeStructure,
			Pattern:            "",
			Description:        "以 Msg.proto（或 MsgT.proto）结尾的数据定义文件仅存放通用业务实体，消息名禁止以 Req 或 Rpl 结尾（RPC 出入参应归属对应 *Service.proto）。依据《Protobuf 接口设计与开发规范》",
			SuggestionTemplate: "数据定义文件中的消息 {symbol} 不应使用 Req/Rpl 后缀，请移除后缀或迁移至对应的 *Service.proto 文件",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "COMMENT_REQUIRED",
			Name:               "Service/RPC/Message 前导注释要求",
			Category:           RuleCategoryComment,
			TargetScope:        "ALL",
			Severity:           RuleSeverityWarning,
			CheckMode:          RuleModeComment,
			Pattern:            "",
			Description:        "Service、RPC 方法与 Message 必须补充清晰的前导说明注释（默认 WARNING，不阻塞历史基线）。依据《Protobuf 接口设计与开发规范》",
			SuggestionTemplate: "请为 {symbol} 补充清晰的前导业务说明注释（如：// 获取系统运行状态）",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "VOCAB_STANDARD_TERM",
			Name:               "团队标准词汇词根规范",
			Category:           RuleCategoryVocab,
			TargetScope:        RuleScopeField,
			Severity:           RuleSeverityWarning,
			CheckMode:          RuleModeVocab,
			Pattern:            "",
			Description:        "切分字段标识符并匹配企业标准词根库，识别非标准简写别名并提供标准词根替换建议",
			SuggestionTemplate: "字段词根 {symbol} 非标准缩写，建议替换为标准词根 {expected}",
			ExemptionRule:      datatypes.JSON([]byte(`{}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
		{
			RuleCode:           "DUPLICATE_MESSAGE",
			Name:               "AST 高相似度重复结构体探测",
			Category:           RuleCategoryDuplicate,
			TargetScope:        RuleScopeMessage,
			Severity:           RuleSeverityWarning,
			CheckMode:          RuleModeASTDuplicate,
			Pattern:            "0.85",
			Description:        "基于字段规范类型+语义词根倒排桶探测跨服务高相似度重复结构体（Jaccard >= 0.85）",
			SuggestionTemplate: "结构体与 {expected} 高度重复（相似度 {example}），建议抽离复用公共基础库 Message",
			ExemptionRule:      datatypes.JSON([]byte(`{"exclude_categories":["BASE_LIB"]}`)),
			IsBuiltin:          true,
			IsEnabled:          true,
		},
	}

	return db.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector != nil && tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", int64(74291001)).Error; err != nil {
				return err
			}
		}

		// 第一步始终执行 ON CONFLICT DO NOTHING 插入，保证清空业务表但保留配置表时仍可恢复全部内置规则
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "rule_code"}},
			DoNothing: true,
		}).Create(&builtins).Error; err != nil {
			return err
		}

		currentRev, err := readSeedRevision(tx, BuiltinLinterSeedRevKey)
		if err != nil {
			return err
		}
		if currentRev >= TargetBuiltinLinterSeedRev {
			return nil
		}

		// 版本升级（0 -> 1）：同步内置规则定义，严格保留管理员修改过的 severity/pattern 与启停/豁免状态
		for _, b := range builtins {
			var existing CheckRule
			findErr := tx.Where("rule_code = ?", b.RuleCode).First(&existing).Error
			if errors.Is(findErr, gorm.ErrRecordNotFound) {
				continue
			}
			if findErr != nil {
				return findErr
			}
			if !existing.IsBuiltin {
				continue
			}
			updates := map[string]any{
				"name":                b.Name,
				"category":            b.Category,
				"target_scope":        b.TargetScope,
				"check_mode":          b.CheckMode,
				"description":         b.Description,
				"suggestion_template": b.SuggestionTemplate,
			}
			if existing.UpdatedBy == 0 {
				updates["severity"] = b.Severity
				updates["pattern"] = b.Pattern
			}
			if err := tx.Model(&CheckRule{}).Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
				return err
			}
		}

		// 停用未手工修改过的旧 FIELD_SNAKE_CASE 规则（保留记录供历史 check_violations 关联）
		if err := tx.Model(&CheckRule{}).
			Where("rule_code = ? AND is_builtin = ? AND updated_by = ?", "FIELD_SNAKE_CASE", true, 0).
			Update("is_enabled", false).Error; err != nil {
			return err
		}

		var manualSnake CheckRule
		if err := tx.Where("rule_code = ? AND is_builtin = ? AND updated_by <> ? AND is_enabled = ?", "FIELD_SNAKE_CASE", true, 0, true).
			First(&manualSnake).Error; err == nil {
			log.Printf("[linter] 检测到管理员(uid=%d)曾修改 FIELD_SNAKE_CASE 且仍处于启用状态，升级保留该设置，请人工确认是否停用并切换至 FIELD_CAMEL_CASE", manualSnake.UpdatedBy)
		}

		return writeSeedRevision(tx, BuiltinLinterSeedRevKey, TargetBuiltinLinterSeedRev, "内置静态检查规则种子版本号")
	})
}

// EnsureBuiltinVocabularyTerms 幂等初始化并按版本迁移基础标准词根库（BUILTIN_SEED）
func EnsureBuiltinVocabularyTerms(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	seeds := []VocabularyTerm{
		{
			Term:          "id",
			DescriptionEn: "Identifier",
			DescriptionZh: "通用主键标识",
			Aliases:       datatypes.JSON([]byte(`["ident","idx_id"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["uid","key"]`)),
			Domain:        "GENERAL",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "ts",
			DescriptionEn: "Timestamp",
			DescriptionZh: "时间戳（毫秒/秒）",
			Aliases:       datatypes.JSON([]byte(`["timestmp","tmstmp","t_stamp"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["timestamp","time","created_at","updated_at"]`)),
			Domain:        "GENERAL",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "seq",
			DescriptionEn: "Sequence Number",
			DescriptionZh: "递增序列号/流水号",
			Aliases:       datatypes.JSON([]byte(`["seqno","sq_no"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["sequence","nonce"]`)),
			Domain:        "GENERAL",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "err",
			DescriptionEn: "Error",
			DescriptionZh: "错误信息/错误对象",
			Aliases:       datatypes.JSON([]byte(`["errr","errmsg_raw"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["error","code","msg"]`)),
			Domain:        "GENERAL",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "msg",
			DescriptionEn: "Message",
			DescriptionZh: "消息描述/提示文本",
			Aliases:       datatypes.JSON([]byte(`["mesg","mssg"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["message","desc"]`)),
			Domain:        "GENERAL",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "req",
			DescriptionEn: "Request",
			DescriptionZh: "请求报文",
			Aliases:       datatypes.JSON([]byte(`["rqst","reqst"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["request"]`)),
			Domain:        "GENERAL",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "rpl",
			DescriptionEn: "Reply",
			DescriptionZh: "响应报文（Rpl 后缀标准词根）",
			Aliases:       datatypes.JSON([]byte(`["resp_obj","rslt_rsp","rsp"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["reply","response"]`)),
			Domain:        "GENERAL",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "cfg",
			DescriptionEn: "Configuration",
			DescriptionZh: "配置参数",
			Aliases:       datatypes.JSON([]byte(`["confg","confs"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["config","setting"]`)),
			Domain:        "GENERAL",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "status",
			DescriptionEn: "Status",
			DescriptionZh: "运行状态标识",
			Aliases:       datatypes.JSON([]byte(`["stts","statuz","sts"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["state"]`)),
			Domain:        "GENERAL",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "version",
			DescriptionEn: "Version",
			DescriptionZh: "协议或软件版本号",
			Aliases:       datatypes.JSON([]byte(`["ver_str","versn"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["ver","revision"]`)),
			Domain:        "GENERAL",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "user",
			DescriptionEn: "User",
			DescriptionZh: "系统操作用户",
			Aliases:       datatypes.JSON([]byte(`["usr_id","userid_val","usr"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["operator","account"]`)),
			Domain:        "GENERAL",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "zero",
			DescriptionEn: "Zero / Homing",
			DescriptionZh: "设备归零/回零动作",
			Aliases:       datatypes.JSON([]byte(`["homing","zeroing"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["home","origin"]`)),
			Domain:        "DEVICE",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "axis",
			DescriptionEn: "Motion Axis",
			DescriptionZh: "运动控制轴标识",
			Aliases:       datatypes.JSON([]byte(`["ax_id","axes_id"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["stage","channel"]`)),
			Domain:        "DEVICE",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "lot",
			DescriptionEn: "Production Lot",
			DescriptionZh: "生产批次/晶圆批次",
			Aliases:       datatypes.JSON([]byte(`["lot_no","batch_id"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["batch","wafer"]`)),
			Domain:        "PROCESS",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "recipe",
			DescriptionEn: "Process Recipe",
			DescriptionZh: "工艺配方",
			Aliases:       datatypes.JSON([]byte(`["rcp","recp"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["formula","profile"]`)),
			Domain:        "PROCESS",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "alarm",
			DescriptionEn: "Equipment Alarm",
			DescriptionZh: "设备告警/故障事件",
			Aliases:       datatypes.JSON([]byte(`["alrm","alm"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["alert","fault"]`)),
			Domain:        "DEVICE",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
		{
			Term:          "sensor",
			DescriptionEn: "Sensor",
			DescriptionZh: "传感器/检测器",
			Aliases:       datatypes.JSON([]byte(`["snsr","sens"]`)),
			SimilarTerms:  datatypes.JSON([]byte(`["detector","probe"]`)),
			Domain:        "DEVICE",
			Source:        VocabSourceBuiltinSeed,
			IsApproved:    true,
		},
	}

	legacyVocabTerms := []string{"amt", "qty", "ccy", "px", "fee", "acct", "ord", "trd", "sts", "rsp"}

	return db.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector != nil && tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", int64(74291002)).Error; err != nil {
				return err
			}
		}

		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "term"}},
			DoNothing: true,
		}).Create(&seeds).Error; err != nil {
			return err
		}

		currentRev, err := readSeedRevision(tx, BuiltinVocabSeedRevKey)
		if err != nil {
			return err
		}
		if currentRev >= TargetBuiltinVocabSeedRev {
			return nil
		}

		if err := tx.Where("source = ? AND term IN ?", VocabSourceBuiltinSeed, legacyVocabTerms).
			Delete(&VocabularyTerm{}).Error; err != nil {
			return err
		}

		for _, s := range seeds {
			var existing VocabularyTerm
			findErr := tx.Where("term = ?", s.Term).First(&existing).Error
			if errors.Is(findErr, gorm.ErrRecordNotFound) {
				continue
			}
			if findErr != nil {
				return findErr
			}
			if existing.Source == VocabSourceBuiltinSeed && existing.CreatedBy == 0 {
				if err := tx.Model(&VocabularyTerm{}).Where("id = ?", existing.ID).Updates(map[string]any{
					"description_en": s.DescriptionEn,
					"description_zh": s.DescriptionZh,
					"aliases":        s.Aliases,
					"similar_terms":  s.SimilarTerms,
					"domain":         s.Domain,
				}).Error; err != nil {
					return err
				}
			}
		}

		return writeSeedRevision(tx, BuiltinVocabSeedRevKey, TargetBuiltinVocabSeedRev, "内置标准词库种子版本号")
	})
}

func readSeedRevision(tx *gorm.DB, key string) (int, error) {
	var setting ModuleSetting
	err := tx.Where("setting_key = ?", key).First(&setting).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	v, convErr := strconv.Atoi(strings.TrimSpace(setting.SettingVal))
	if convErr != nil {
		return 0, nil
	}
	return v, nil
}

func writeSeedRevision(tx *gorm.DB, key string, rev int, desc string) error {
	item := ModuleSetting{
		SettingKey:  key,
		SettingVal:  strconv.Itoa(rev),
		Description: desc,
		UpdatedBy:   "system",
	}
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "setting_key"}},
		DoUpdates: clause.Assignments(map[string]any{
			"setting_val": item.SettingVal,
			"description": item.Description,
			"updated_by":  item.UpdatedBy,
		}),
	}).Create(&item).Error
}

// ensureLinterConstraints 为静态检查与词库表补充幂等 CHECK 约束
func ensureLinterConstraints(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	stmts := []string{
		`DO $$ BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_vocab_source') THEN
				ALTER TABLE contract_vocabulary_terms ADD CONSTRAINT chk_contract_vocab_source
					CHECK (source IN ('MANUAL', 'BUILTIN_SEED', 'LLM_SUGGESTED'));
			END IF;
		END $$;`,
		`DO $$ BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_check_rule_severity') THEN
				ALTER TABLE contract_check_rules ADD CONSTRAINT chk_contract_check_rule_severity
					CHECK (severity IN ('ERROR', 'WARNING', 'INFO'));
			END IF;
		END $$;`,
		`DO $$ BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_check_report_status') THEN
				ALTER TABLE contract_check_reports ADD CONSTRAINT chk_contract_check_report_status
					CHECK (status IN ('PASSED', 'WARN', 'FAILED'));
			END IF;
		END $$;`,
	}
	for _, stmt := range stmts {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

// ensureM24DefaultSettings 幂等补充 M24 SSRF 白名单与 LLM 默认系统参数
func ensureM24DefaultSettings(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	defaults := []ModuleSetting{
		{
			SettingKey:  "outbound_trusted_cidrs",
			SettingVal:  "",
			Description: "出向 HTTP/Git/LLM 受信网段白名单（逗号分隔 CIDR 或 host:port，云元数据 169.254.0.0/16 与 100.100.100.200/32 永久硬阻断）",
			UpdatedBy:   "system",
		},
		{
			SettingKey:  "llm_enabled",
			SettingVal:  "false",
			Description: "是否启用 3s 超时熔断 LLM 辅助词根识别",
			UpdatedBy:   "system",
		},
		{
			SettingKey:  "llm_base_url",
			SettingVal:  "",
			Description: "OpenAI 兼容 LLM 接口 Base URL（经 SafeDialer 校验）",
			UpdatedBy:   "system",
		},
		{
			SettingKey:  "llm_model",
			SettingVal:  "gpt-4o-mini",
			Description: "LLM 词根识别模型名称",
			UpdatedBy:   "system",
		},
		{
			SettingKey:  "llm_timeout_ms",
			SettingVal:  "3000",
			Description: "LLM 单次请求超时毫秒数（硬上限 3000ms）",
			UpdatedBy:   "system",
		},
		{
			SettingKey:  "code_notifier_enabled",
			SettingVal:  "false",
			Description: "是否启用跨机 LAN code-notifier 统一邮件通知通道",
			UpdatedBy:   "system",
		},
		{
			SettingKey:  "code_notifier_url",
			SettingVal:  "",
			Description: "code-notifier 服务地址（如 http://192.168.56.18:8090，经 SafeDialer 校验）",
			UpdatedBy:   "system",
		},
		{
			SettingKey:  "smtp_host",
			SettingVal:  "",
			Description: "备用 SMTP 邮件网关主机名",
			UpdatedBy:   "system",
		},
		{
			SettingKey:  "smtp_port",
			SettingVal:  "587",
			Description: "备用 SMTP 邮件网关端口",
			UpdatedBy:   "system",
		},
		{
			SettingKey:  "smtp_username",
			SettingVal:  "",
			Description: "备用 SMTP 认证用户名",
			UpdatedBy:   "system",
		},
		{
			SettingKey:  "smtp_from",
			SettingVal:  "",
			Description: "备用 SMTP 发件人邮箱地址",
			UpdatedBy:   "system",
		},
	}
	for _, item := range defaults {
		var existing ModuleSetting
		err := db.Where("setting_key = ?", item.SettingKey).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if createErr := db.Create(&item).Error; createErr != nil {
				return createErr
			}
		} else if err != nil {
			return err
		}
	}
	return nil
}
