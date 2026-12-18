package models

import (
	"encoding/json"
	"time"

	"code-contract/config"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	GoldenSuiteStatusActive   = "ACTIVE"   // 权威生效态（参与 CI/CD 默认门禁匹配）
	GoldenSuiteStatusArchived = "ARCHIVED" // 已归档历史基线

	GoldenItemOriginRecorded = "RECORDED" // 原生录制黄金用例（二进制帧只读）
	GoldenItemOriginMutated  = "MUTATED"  // 派生变异黄金用例（Copy-on-Write）

	GoldenItemStatusActive   = "ACTIVE"   // 生效态（参与标准回归与 CI_GATE）
	GoldenItemStatusDraft    = "DRAFT"    // 草稿态（严格排除在标准回归、CI_GATE、大盘与目录之外）
	GoldenItemStatusDisabled = "DISABLED" // 已停用态

	VerificationModeBaselineDiff  = "BASELINE_DIFF"  // 全量双层基线对比
	VerificationModeAssertionOnly = "ASSERTION_ONLY" // 内置 Rule #0 + 声明式轻量断言
)

// MaskRule 用例级动态掩码与忽略路径规则
type MaskRule struct {
	Path     string `json:"path"`              // 例如 "token", "payload.timestamp"
	Strategy string `json:"strategy"`          // "IGNORE" | "REGEX" | "FIXED"
	Pattern  string `json:"pattern,omitempty"` // 正则模式或替换固定值
}

// MutationPatch 单字段变异摘要记录（用于列表胶囊、Diff 复核与二次编辑回显，ADR-39）
type MutationPatch struct {
	TargetScope string `json:"target_scope"`         // "REQ" | "MOCK_RSP"
	MockIndex   *int   `json:"mock_index,omitempty"` // TargetScope == "MOCK_RSP" 时对应 ScopedMocks 下标
	FieldPath   string `json:"field_path"`           // 规范 .proto 字段路径，如 "order.amount" 或 "items[0].sku_id"
	Action      string `json:"action"`               // "SET" | "ADD_ITEM" | "REMOVE_ITEM" | "CLEAR" | "ADD_MOCK" | "REMOVE_MOCK"
	OldValue    any    `json:"old_value,omitempty"`  // 原值快照（64位整型按字符串存）
	NewValue    any    `json:"new_value,omitempty"`  // 新值快照
}

// AssertionRule 声明式轻量断言规则（Rule #0 Schema 合法性由引擎内置强制执行，不在此表列举，ADR-39）
type AssertionRule struct {
	Target   string `json:"target"`             // "STATUS_CODE" | "RSP_FIELD"
	Path     string `json:"path,omitempty"`     // Target == "RSP_FIELD" 时的规范响应字段路径，如 "err_msg"
	Operator string `json:"operator"`           // "EQ" | "NE" | "GT" | "GTE" | "LT" | "LTE" | "IN" | "CONTAINS" | "NOT_CONTAINS" | "PREFIX" | "REGEX" | "LEN_EQ" | "LEN_GT" | "LEN_LT" | "EMPTY" | "NOT_EMPTY" | "EXISTS" | "NOT_EXISTS"
	Expected any    `json:"expected,omitempty"` // 期望比较值（64位整型支持字符串/数值）
}

// 16. GoldenSuite 黄金契约测试套件资产主表 (contract_golden_suites, F-25, ADR-14)
type GoldenSuite struct {
	ID               uint64            `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID        uint              `gorm:"not null;default:0;uniqueIndex:uk_contract_golden_suite_code,priority:1;index:idx_contract_golden_suite_product" json:"product_id"`
	Code             string            `gorm:"size:64;not null;uniqueIndex:uk_contract_golden_suite_code,priority:2" json:"code"` // 产品域内唯一套件编码
	Name             string            `gorm:"size:128;not null;index:idx_contract_golden_suite_name" json:"name"`
	ArchProcessID    uint64            `gorm:"not null;index:idx_contract_golden_suite_arch_proc,priority:1" json:"arch_process_id"` // 绑定的标准架构进程蓝图 SSOT
	ArchProcess      *ArchProcess      `gorm:"foreignKey:ArchProcessID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"arch_process,omitempty"`
	Version          string            `gorm:"size:64;not null;default:'v1.0.0'" json:"version"`
	Status           string            `gorm:"size:24;not null;default:'ACTIVE';index:idx_contract_golden_suite_arch_proc,priority:2;check:chk_contract_golden_suite_status,status IN ('ACTIVE','ARCHIVED')" json:"status"`
	ExtraIgnorePaths datatypes.JSON    `gorm:"type:jsonb;not null;default:'[]'" json:"extra_ignore_paths"` // 套件级默认 Diff 忽略字段路径 []string
	ItemCount        int               `gorm:"not null;default:0" json:"item_count"`                       // 冗余用例总数，零 N+1 列表展示
	Description      string            `gorm:"type:text" json:"description"`
	Items            []GoldenSuiteItem `gorm:"foreignKey:SuiteID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"items,omitempty"`
	CreatedBy        uint              `gorm:"not null;default:0;index:idx_contract_golden_suite_creator" json:"created_by"`
	UpdatedBy        uint              `gorm:"not null;default:0" json:"updated_by"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
}

func (GoldenSuite) TableName() string { return config.TablePrefix + "golden_suites" }

// 17. GoldenSuiteItem 黄金契约套件完全自包含事务快照表 (contract_golden_suite_items, F-25, ADR-14)
// 关键防腐设计：完整深拷贝固化入站请求帧、基线应答帧及下游成对 ScopedMocks 闭包，
// 100% 免疫 contract_rpc_records 30 天按日分区 DROP TABLE 物理清理与源 RecordingSession 删除！
type GoldenSuiteItem struct {
	ID                      uint64         `gorm:"primaryKey;autoIncrement" json:"id"`
	SuiteID                 uint64         `gorm:"not null;uniqueIndex:uk_contract_golden_item_order,priority:1;index:idx_contract_golden_item_suite" json:"suite_id"`
	Suite                   *GoldenSuite   `gorm:"foreignKey:SuiteID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
	OrderNo                 int            `gorm:"not null;uniqueIndex:uk_contract_golden_item_order,priority:2" json:"order_no"` // 套件内严格串行执行序 (1, 2, 3...)
	Name                    string         `gorm:"size:128;not null" json:"name"`                                                 // 用例业务语义名称
	OriginType              string         `gorm:"size:16;not null;default:'RECORDED'" json:"origin_type"`                        // RECORDED | MUTATED
	ItemStatus              string         `gorm:"size:16;not null;default:'ACTIVE';index:idx_contract_golden_item_status" json:"item_status"`
	ParentItemID            *uint64        `gorm:"index:idx_contract_golden_item_parent" json:"parent_item_id,omitempty"` // 派生来源同套件用例 ID（ON DELETE SET NULL）
	MutationPatchJSON       datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"mutation_patch_json"`
	VerificationMode        string         `gorm:"size:24;not null;default:'BASELINE_DIFF'" json:"verification_mode"` // BASELINE_DIFF | ASSERTION_ONLY
	AssertionRulesJSON      datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"assertion_rules_json"`
	StrictMockMatch         bool           `gorm:"not null;default:false" json:"strict_mock_match"`
	SourceSessionID         *uint64        `gorm:"index:idx_contract_golden_item_src_sess" json:"source_session_id,omitempty"` // 可空溯源批次弱引用
	SourceRecordID          *uint64        `gorm:"index:idx_contract_golden_item_src_rec" json:"source_record_id,omitempty"`   // 可空溯源 RPC 记录弱引用（绝不强依赖回查）
	ServiceName             string         `gorm:"size:128;not null;index:idx_contract_golden_item_svc,priority:1" json:"service_name"`
	Operation               string         `gorm:"size:128;not null;index:idx_contract_golden_item_svc,priority:2" json:"operation"`
	BaselineStatus          U64Numeric     `gorm:"type:numeric(20,0);not null;default:0" json:"baseline_status,string"`
	RspSegCount             int            `gorm:"not null;default:1" json:"rsp_seg_count"`
	RawReqPacket            []byte         `gorm:"type:bytea;not null" json:"-"`                                      // 深拷贝固化的无损入站请求 CROS RPC 帧
	RawRspPacket            []byte         `gorm:"type:bytea;not null" json:"-"`                                      // 深拷贝固化的无损预期应答 CROS RPC 帧
	ScopedMocks             datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"scoped_mocks"`              // []agentproto.MockRuleDownstream 固化的专属下游请求+应答闭包
	EgressEndpoints         datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"egress_endpoints"`          // []agentproto.DownstreamEndpoint 固化的历史下游端点集
	CSGSnapshots            datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"csg_snapshots"`             // []agentproto.CSGSnapshotRecord 固化的录制期 CSG 地址快照
	MaskRulesJSON           datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"mask_rules_json"`           // []MaskRule 用例级动态掩码与忽略路径规则
	EventInjectionSnapshots datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"event_injection_snapshots"` // []agentproto.EventInjectionPlan 固化的自包含事件载荷快照 (ADR-42)
	CreatedBy               uint           `gorm:"not null;default:0" json:"created_by"`
	CreatedAt               time.Time      `json:"created_at"`
	UpdatedAt               time.Time      `json:"updated_at"`
}

func (GoldenSuiteItem) TableName() string { return config.TablePrefix + "golden_suite_items" }

// GoldenEventSummary 只返回编排关系，避免在列表中泄露快照载荷。
type GoldenEventSummary struct {
	Topic              string `json:"topic"`
	PreconditionItemID uint64 `json:"precondition_item_id"`
	TargetRecordID     uint64 `json:"target_record_id"`
}

// GoldenSuiteItemSummary 用例摘要 DTO（不透出 raw_*_packet 大字段）
type GoldenSuiteItemSummary struct {
	ID                  uint64               `json:"id"`
	SuiteID             uint64               `json:"suite_id"`
	OrderNo             int                  `json:"order_no"`
	Name                string               `json:"name"`
	OriginType          string               `json:"origin_type"`
	ItemStatus          string               `json:"item_status"`
	ParentItemID        *uint64              `json:"parent_item_id,omitempty"`
	MutationPatchJSON   datatypes.JSON       `json:"mutation_patch_json"`
	VerificationMode    string               `json:"verification_mode"`
	AssertionRulesJSON  datatypes.JSON       `json:"assertion_rules_json"`
	StrictMockMatch     bool                 `json:"strict_mock_match"`
	SourceSessionID     *uint64              `json:"source_session_id,omitempty"`
	SourceRecordID      *uint64              `json:"source_record_id,omitempty"`
	ServiceName         string               `json:"service_name"`
	Operation           string               `json:"operation"`
	BaselineStatus      U64Numeric           `json:"baseline_status,string"`
	RspSegCount         int                  `json:"rsp_seg_count"`
	RawReqLen           int                  `json:"raw_req_len"`
	RawRspLen           int                  `json:"raw_rsp_len"`
	ScopedMockCount     int                  `json:"scoped_mock_count"`
	EventInjectionPlans []GoldenEventSummary `json:"event_injection_plans,omitempty"`
	EventSnapshotCount  int                  `json:"event_snapshot_count"`
	EgressEndpoints     datatypes.JSON       `json:"egress_endpoints"`
	CSGSnapshots        datatypes.JSON       `json:"csg_snapshots"`
	MaskRulesJSON       datatypes.JSON       `json:"mask_rules_json"`
	CreatedBy           uint                 `json:"created_by"`
	CreatedAt           time.Time            `json:"created_at"`
	UpdatedAt           time.Time            `json:"updated_at"`
}

// ToSummary 转换为不含 bytea 大字段的轻量摘要对象
func (i *GoldenSuiteItem) ToSummary() GoldenSuiteItemSummary {
	mockCount := 0
	if len(i.ScopedMocks) > 0 {
		var mocks []interface{}
		if err := json.Unmarshal(i.ScopedMocks, &mocks); err == nil {
			mockCount = len(mocks)
		}
	}
	var snaps []GoldenEventSummary
	if len(i.EventInjectionSnapshots) > 0 {
		if err := json.Unmarshal(i.EventInjectionSnapshots, &snaps); err != nil {
			snaps = nil
		}
	}
	originType := i.OriginType
	if originType == "" {
		originType = GoldenItemOriginRecorded
	}
	itemStatus := i.ItemStatus
	if itemStatus == "" {
		itemStatus = GoldenItemStatusActive
	}
	verificationMode := i.VerificationMode
	if verificationMode == "" {
		verificationMode = VerificationModeBaselineDiff
	}
	mutationPatches := i.MutationPatchJSON
	if len(mutationPatches) == 0 {
		mutationPatches = datatypes.JSON("[]")
	}
	assertionRules := i.AssertionRulesJSON
	if len(assertionRules) == 0 {
		assertionRules = datatypes.JSON("[]")
	}
	return GoldenSuiteItemSummary{
		ID:                 i.ID,
		SuiteID:            i.SuiteID,
		OrderNo:            i.OrderNo,
		Name:               i.Name,
		OriginType:         originType,
		ItemStatus:         itemStatus,
		ParentItemID:       i.ParentItemID,
		MutationPatchJSON:  mutationPatches,
		VerificationMode:   verificationMode,
		AssertionRulesJSON: assertionRules,
		StrictMockMatch:    i.StrictMockMatch,
		SourceSessionID:    i.SourceSessionID,
		SourceRecordID:     i.SourceRecordID,
		ServiceName:        i.ServiceName,
		Operation:          i.Operation,
		BaselineStatus:     i.BaselineStatus,
		RspSegCount:        i.RspSegCount,
		RawReqLen:          len(i.RawReqPacket),
		RawRspLen:          len(i.RawRspPacket),
		ScopedMockCount:    mockCount,
		EventSnapshotCount: len(snaps), EventInjectionPlans: snaps,
		EgressEndpoints: i.EgressEndpoints,
		CSGSnapshots:    i.CSGSnapshots,
		MaskRulesJSON:   i.MaskRulesJSON,
		CreatedBy:       i.CreatedBy,
		CreatedAt:       i.CreatedAt,
		UpdatedAt:       i.UpdatedAt,
	}
}

// ensureADR39CaseMutationConstraints 幂等创建 ADR-39 用例变异与断言约束 (M67)。
func ensureADR39CaseMutationConstraints(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	stmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_contract_golden_item_status ON contract_golden_suite_items (item_status);`,
		`CREATE INDEX IF NOT EXISTS idx_contract_golden_item_parent ON contract_golden_suite_items (parent_item_id);`,
		`CREATE INDEX IF NOT EXISTS idx_contract_golden_item_svc_op ON contract_golden_suite_items (service_name, operation);`,
		`UPDATE contract_golden_suite_items SET origin_type = 'RECORDED' WHERE origin_type = '' OR origin_type IS NULL;`,
		`UPDATE contract_golden_suite_items SET item_status = 'ACTIVE' WHERE item_status = '' OR item_status IS NULL;`,
		`UPDATE contract_golden_suite_items SET verification_mode = 'BASELINE_DIFF' WHERE verification_mode = '' OR verification_mode IS NULL;`,
		`UPDATE contract_golden_suite_items SET mutation_patch_json = '[]'::jsonb WHERE mutation_patch_json IS NULL;`,
		`UPDATE contract_golden_suite_items SET assertion_rules_json = '[]'::jsonb WHERE assertion_rules_json IS NULL;`,
		`ALTER TABLE contract_golden_suite_items DROP CONSTRAINT IF EXISTS chk_contract_golden_item_origin;`,
		`ALTER TABLE contract_golden_suite_items ADD CONSTRAINT chk_contract_golden_item_origin CHECK (origin_type IN ('RECORDED','MUTATED'));`,
		`ALTER TABLE contract_golden_suite_items DROP CONSTRAINT IF EXISTS chk_contract_golden_item_status;`,
		`ALTER TABLE contract_golden_suite_items ADD CONSTRAINT chk_contract_golden_item_status CHECK (item_status IN ('ACTIVE','DRAFT','DISABLED'));`,
		`ALTER TABLE contract_golden_suite_items DROP CONSTRAINT IF EXISTS chk_contract_golden_item_verify_mode;`,
		`ALTER TABLE contract_golden_suite_items ADD CONSTRAINT chk_contract_golden_item_verify_mode CHECK (verification_mode IN ('BASELINE_DIFF','ASSERTION_ONLY'));`,
		`DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_golden_item_parent') THEN
        ALTER TABLE contract_golden_suite_items
        ADD CONSTRAINT fk_contract_golden_item_parent
        FOREIGN KEY (parent_item_id) REFERENCES contract_golden_suite_items(id)
        ON UPDATE CASCADE ON DELETE SET NULL;
    END IF;
END $$;`,
		`UPDATE contract_replay_items SET verification_mode = 'BASELINE_DIFF' WHERE verification_mode = '' OR verification_mode IS NULL;`,
		`UPDATE contract_replay_items SET req_fingerprint = '' WHERE req_fingerprint IS NULL;`,
		`UPDATE contract_replay_items SET assertion_results = '[]'::jsonb WHERE assertion_results IS NULL;`,
		`UPDATE contract_replay_items SET mock_match_warnings = '[]'::jsonb WHERE mock_match_warnings IS NULL;`,
		`UPDATE contract_golden_suite_items SET event_injection_snapshots = '[]'::jsonb WHERE event_injection_snapshots IS NULL;`,
	}
	for _, stmt := range stmts {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

type invalidMutationScopeError struct{ scope string }

func (e *invalidMutationScopeError) Error() string {
	return "MutationPatch target_scope 仅允许 REQ 或 MOCK_RSP，收到: " + e.scope
}

// ValidateMutationPatchScope 限制 MutationPatch 仅作用于 REQ 或 MOCK_RSP（ADR-42 D7 禁止篡改事件载荷）
func ValidateMutationPatchScope(scope string) error {
	switch scope {
	case "REQ", "MOCK_RSP":
		return nil
	default:
		return &invalidMutationScopeError{scope: scope}
	}
}
