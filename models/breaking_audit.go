package models

import (
	"time"

	"code-contract/config"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	BreakingSourcePipelinePublish = "PIPELINE_PUBLISH"
	BreakingSourceManualActivate  = "MANUAL_ACTIVATE"
	BreakingSourceBatchActivate   = "BATCH_ACTIVATE"
	BreakingSourceAutoActivate    = "AUTO_ACTIVATE"

	BreakingAuditStatusOpen         = "OPEN"
	BreakingAuditStatusAcknowledged = "ACKNOWLEDGED"

	// BreakingChangeEvent 七态 MR 归因状态枚举 (ADR-32)
	BreakingAttrUnattributed        = "UNATTRIBUTED"
	BreakingAttrPipelineOrDepChange = "PIPELINE_OR_DEP_CHANGE"
	BreakingAttrManualRollback      = "MANUAL_ROLLBACK"
	BreakingAttrMRFailedMerged      = "MR_FAILED_MERGED"
	BreakingAttrDirectPushSuspected = "DIRECT_PUSH_SUSPECTED"
	BreakingAttrMROverridden        = "MR_OVERRIDDEN"
	BreakingAttrMRPassedUndetected  = "MR_PASSED_UNDETECTED"
)

// BreakingChangeEvent 记录非阻断式契约上线（流水线发布 / 手动激活 / 批量激活）中检出的破坏性变更审计事件。
type BreakingChangeEvent struct {
	VersionID              uint           `gorm:"default:0;index" json:"version_id"`
	ID                     uint64         `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID              uint           `gorm:"not null;default:0;index:idx_contract_bce_product" json:"product_id"`
	Source                 string         `gorm:"size:32;not null;default:'PIPELINE_PUBLISH';index:idx_contract_bce_source" json:"source"`
	PublishRunID           *uint64        `gorm:"index:idx_contract_bce_pub_run" json:"publish_run_id,omitempty"`
	GitRepoID              *uint64        `gorm:"index:idx_contract_bce_repo" json:"git_repo_id,omitempty"`
	BundleID               *uint64        `gorm:"index:idx_contract_bce_bundle" json:"bundle_id,omitempty"`
	BundleName             string         `gorm:"size:160;not null;default:''" json:"bundle_name"`
	SchemaName             string         `gorm:"size:160;not null;index:idx_contract_bce_schema_name" json:"schema_name"`
	FromSchemaID           *uint64        `json:"from_schema_id,omitempty"`
	FromVersion            int            `gorm:"not null;default:0" json:"from_version"`
	ToSchemaID             uint64         `gorm:"not null;index:idx_contract_bce_to_schema" json:"to_schema_id"`
	ToVersion              int            `gorm:"not null;default:0" json:"to_version"`
	FromCommitSHA          string         `gorm:"size:64;not null;default:''" json:"from_commit_sha"`
	ToCommitSHA            string         `gorm:"size:64;not null;default:'';index:idx_contract_bce_to_sha" json:"to_commit_sha"`
	AttributionStatus      string         `gorm:"size:32;not null;default:'UNATTRIBUTED';index:idx_contract_bce_attr_status" json:"attribution_status"`
	AttributionSummary     string         `gorm:"type:text;not null;default:''" json:"attribution_summary"`
	AttributedAt           *time.Time     `gorm:"default:null" json:"attributed_at,omitempty"`
	PrimaryMRRunID         *uint64        `gorm:"column:primary_mr_run_id;default:null;index:idx_contract_bce_primary_mr" json:"primary_mr_run_id,omitempty"`
	PrimaryMRIID           *int           `gorm:"column:primary_mr_iid;default:null" json:"primary_mr_iid,omitempty"`
	RelatedMRRunIDsJSON    datatypes.JSON `gorm:"column:related_mr_run_ids;type:jsonb;not null;default:'[]'" json:"related_mr_run_ids"`
	BreakingCount          int            `gorm:"not null;default:0" json:"breaking_count"`
	AffectedCount          int            `gorm:"not null;default:0" json:"affected_count"`
	BreakingRulesJSON      datatypes.JSON `gorm:"column:breaking_rules;type:jsonb;not null;default:'[]'" json:"breaking_rules"`
	AffectedDependentsJSON datatypes.JSON `gorm:"column:affected_dependents;type:jsonb;not null;default:'[]'" json:"affected_dependents"`
	Status                 string         `gorm:"size:24;not null;default:'OPEN';index:idx_contract_bce_status" json:"status"`
	TriggeredBy            string         `gorm:"size:100;not null;default:''" json:"triggered_by"`
	AcknowledgedBy         *uint          `gorm:"default:null" json:"acknowledged_by,omitempty"`
	AcknowledgedByName     string         `gorm:"size:100;not null;default:''" json:"acknowledged_by_name"`
	AcknowledgeNote        string         `gorm:"type:text;not null;default:''" json:"acknowledge_note"`
	AcknowledgedAt         *time.Time     `gorm:"default:null" json:"acknowledged_at,omitempty"`
	CreatedAt              time.Time      `json:"created_at"`
	UpdatedAt              time.Time      `json:"updated_at"`
}

// TableName 指定破坏性变更审计事件表名（带模块前缀）。
func (BreakingChangeEvent) TableName() string {
	return config.TablePrefix + "breaking_change_events"
}

// ensureBreakingChangeEventConstraints 幂等创建破坏性变更审计表索引、外键、CHECK 约束与存量 SHA 回填。
func ensureBreakingChangeEventConstraints(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	stmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_contract_bce_status_created
			ON contract_breaking_change_events (status, created_at DESC)`,
		`DO $$ BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_bce_status') THEN
				ALTER TABLE contract_breaking_change_events ADD CONSTRAINT chk_contract_bce_status
					CHECK (status IN ('OPEN', 'ACKNOWLEDGED'));
			END IF;
		END $$;`,
		`DO $$ BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_bce_attr_status') THEN
				ALTER TABLE contract_breaking_change_events ADD CONSTRAINT chk_contract_bce_attr_status
					CHECK (attribution_status IN (
						'UNATTRIBUTED',
						'PIPELINE_OR_DEP_CHANGE',
						'MANUAL_ROLLBACK',
						'MR_FAILED_MERGED',
						'DIRECT_PUSH_SUSPECTED',
						'MR_OVERRIDDEN',
						'MR_PASSED_UNDETECTED'
					));
			END IF;
		END $$;`,
		`DO $$ BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_bce_primary_mr') THEN
				ALTER TABLE contract_breaking_change_events ADD CONSTRAINT fk_contract_bce_primary_mr
					FOREIGN KEY (primary_mr_run_id) REFERENCES contract_mr_check_runs(id) ON DELETE SET NULL;
			END IF;
		END $$;`,
		`UPDATE contract_breaking_change_events e
		 SET from_commit_sha = COALESCE(s_from.source_commit_sha, '')
		 FROM contract_proto_schemas s_from
		 WHERE e.from_schema_id = s_from.id AND e.from_commit_sha = '' AND COALESCE(s_from.source_commit_sha, '') <> ''`,
		`UPDATE contract_breaking_change_events e
		 SET to_commit_sha = COALESCE(s_to.source_commit_sha, '')
		 FROM contract_proto_schemas s_to
		 WHERE e.to_schema_id = s_to.id AND e.to_commit_sha = '' AND COALESCE(s_to.source_commit_sha, '') <> ''`,
	}
	for _, stmt := range stmts {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}
