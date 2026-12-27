package gitclient

import (
	"errors"

	"code-contract/internal/server/decoder"
	"code-contract/models"

	"gorm.io/gorm"
)

var (
	// ErrReconcileStale 表示全池协调后输入文件发生变化或尚无有效收敛结果，拒绝发布。
	ErrReconcileStale = errors.New("全池收敛结果已过期或不存在，请先重新执行阶段 ③ 全池收敛")
	// ErrPublishRunNotFound 表示未找到指定的阶段 ④ 发布记录。
	ErrPublishRunNotFound = errors.New("未找到指定的发布批次记录")
	// ErrInvalidBreakingReason 表示放行破坏性变更时未提供足够长度的原因。
	ErrInvalidBreakingReason = errors.New("强制放行破坏性变更必须填写不少于 8 个字符的原因 (breaking_reason)")
)

// PublishProgressEvent 为 SSE proto_publish.progress 事件载荷。
type PublishProgressEvent struct {
	RunID                uint64 `json:"run_id"`
	Stage                string `json:"stage"`
	Status               string `json:"status"`
	Message              string `json:"message"`
	TotalBundles         int    `json:"total_bundles"`
	ProcessedBundles     int    `json:"processed_bundles"`
	PublishedCount       int    `json:"published_count"`
	SkippedCount         int    `json:"skipped_count"`
	BreakingBlockedCount int    `json:"breaking_blocked_count"`
	ConflictBlockedCount int    `json:"conflict_blocked_count"`
	PendingUpstreamCount int    `json:"pending_upstream_count"`
	FailedCount          int    `json:"failed_count"`
}

// PublishBreakingItem 描述阶段 ④ 被破坏性门禁局部挂起的单仓详情。
type PublishBreakingItem struct {
	BundleID           uint64                          `json:"bundle_id"`
	BundleName         string                          `json:"bundle_name"`
	TargetSchemaName   string                          `json:"target_schema_name"`
	SchemaID           uint64                          `json:"schema_id"`
	Version            int                             `json:"version"`
	BreakingRules      []decoder.BreakingRuleViolation `json:"breaking_rules"`
	AffectedDependents []decoder.AffectedDependent     `json:"affected_dependents,omitempty"`
}

// PublishConflictRiskItem 描述涉及未人工裁决内容不等价冲突的发布项。
type PublishConflictRiskItem struct {
	BundleID         uint64   `json:"bundle_id"`
	BundleName       string   `json:"bundle_name"`
	TargetSchemaName string   `json:"target_schema_name"`
	LogicalPaths     []string `json:"logical_paths"`
	Blocked          bool     `json:"blocked"`
}

// PublishBundleResultItem 记录单个 Bundle 在阶段 ④ 中的处置结论。
type PublishBundleResultItem struct {
	BundleID         uint64   `json:"bundle_id"`
	GitRepoID        uint64   `json:"git_repo_id"`
	RepoName         string   `json:"repo_name"`
	SubsystemSlug    string   `json:"subsystem_slug"`
	BundleName       string   `json:"bundle_name"`
	TargetSchemaName string   `json:"target_schema_name"`
	Category         string   `json:"category"`
	Layer            int      `json:"layer"`
	Status           string   `json:"status"`
	SchemaID         *uint64  `json:"schema_id,omitempty"`
	ActiveSchemaID   *uint64  `json:"active_schema_id,omitempty"`
	AutoResolvedRisk bool     `json:"auto_resolved_risk,omitempty"`
	BlockedByBundles []string `json:"blocked_by_bundles,omitempty"`
	Reason           string   `json:"reason,omitempty"`
}

// PublishRunDetails 存储于 ProtoPublishRun.DetailsJSON 中的结构化报告。
type PublishRunDetails struct {
	PublishMode          string                    `json:"publish_mode"`
	PoolReconcileRunID   uint64                    `json:"pool_reconcile_run_id"`
	InputFingerprint     string                    `json:"input_fingerprint"`
	BlockOnConflict      bool                      `json:"block_on_unresolved_conflict"`
	EstimatedSeconds     int                       `json:"estimated_seconds"`
	AutoDeactivatedIDs   []uint64                  `json:"auto_deactivated_archive_ids,omitempty"`
	BreakingAuditCount   int                       `json:"breaking_audit_count,omitempty"`
	BreakingItems        []PublishBreakingItem     `json:"breaking_items,omitempty"`
	ConflictRisks        []PublishConflictRiskItem `json:"conflict_risks,omitempty"`
	PendingUpstreamItems []PublishBundleResultItem `json:"pending_upstream_items,omitempty"`
	BundleResults        []PublishBundleResultItem `json:"bundle_results"`
	LayerBatches         [][]uint64                `json:"layer_batches,omitempty"`
}

// upsertCurrentProtoFileVersion 在单版本终态（uk_contract_current_file）下原地更新或新建文件的当前版本记录。
func upsertCurrentProtoFileVersion(tx *gorm.DB, cur *models.ProtoFile, next models.ProtoFileVersion) (models.ProtoFileVersion, int, error) {
	var existing models.ProtoFileVersion
	err := tx.Where("proto_file_id = ?", cur.ID).Take(&existing).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return existing, 0, err
	}
	nextVer := cur.LatestVersionNum + 1
	if existing.ID > 0 {
		if existing.Version >= nextVer {
			nextVer = existing.Version + 1
		}
		next.ID = existing.ID
		next.CreatedAt = existing.CreatedAt
	}
	next.ProtoFileID = cur.ID
	next.Version = nextVer
	if err := tx.Save(&next).Error; err != nil {
		return next, 0, err
	}
	return next, nextVer, nil
}

func nonNilStringsSlice(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
