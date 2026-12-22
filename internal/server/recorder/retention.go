package recorder

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	commonAudit "code-common/backend/audit"
	"code-contract/config"
	"code-contract/models"
	"gorm.io/gorm"
)

// RetentionCleaner 历史RPC 记录保留期自动清理器
type RetentionCleaner struct {
	db *gorm.DB
	pm *models.PartitionManager
}

// NewRetentionCleaner 构造清理器
func NewRetentionCleaner(db *gorm.DB) *RetentionCleaner {
	return &RetentionCleaner{
		db: db,
		pm: &models.PartitionManager{},
	}
}

// CleanExpired 执行 30 天历史 RPC 记录物理分区清理与会话清理
func (c *RetentionCleaner) CleanExpired(ctx context.Context, retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		retentionDays = 30
	}
	now := time.Now()

	// 1. DROP 过期按日物理分区表 (轻量瞬间释放磁盘)
	droppedPartitions, err := c.pm.PurgeExpiredPartitions(c.db, retentionDays, now)
	if err != nil {
		log.Printf("[RetentionCleaner] 警告: DROP 分区表部分失败: %v", err)
	}
	epm := &models.EventPartitionManager{}
	if droppedEventParts, eErr := epm.PurgeExpiredPartitions(c.db, retentionDays, now); eErr != nil {
		log.Printf("[RetentionCleaner] 警告: DROP 契约事件分区表部分失败: %v", eErr)
	} else if len(droppedEventParts) > 0 {
		droppedPartitions = append(droppedPartitions, droppedEventParts...)
	}

	// 1.5 独立短保留期（默认 7 天）自动 DROP 过期的 Pub/Sub 盲录观测分区表 (ADR-46 D5)
	obsRetentionDays := models.DefaultObservationRetentionDays
	var obsSetting models.ModuleSetting
	if sErr := c.db.WithContext(ctx).Where("setting_key = ?", "pubsub_observation_retention_days").First(&obsSetting).Error; sErr == nil {
		if parsed, pErr := strconv.Atoi(strings.TrimSpace(obsSetting.SettingVal)); pErr == nil && parsed > 0 {
			obsRetentionDays = parsed
		}
	}
	opm := &models.PubsubObservationPartitionManager{}
	if droppedObsParts, oErr := opm.PurgeExpiredPartitions(c.db, obsRetentionDays, now); oErr != nil {
		log.Printf("[RetentionCleaner] 警告: DROP Pub/Sub 观测分区表部分失败: %v", oErr)
	} else if len(droppedObsParts) > 0 {
		droppedPartitions = append(droppedPartitions, droppedObsParts...)
	}

	// 2. 分批清理过期终态会话及其关联记录
	cutoff := now.AddDate(0, 0, -retentionDays)
	var deletedSessionsCount int64

	var sessionIDs []uint64
	if err := c.db.WithContext(ctx).Model(&models.RecordingSession{}).
		Where("created_at < ? AND status IN (?, ?, ?)", cutoff,
			models.SessionStatusCompleted, models.SessionStatusCompletedByLimit, models.SessionStatusFailed).
		Limit(5000).
		Pluck("id", &sessionIDs).Error; err != nil {
		return 0, fmt.Errorf("查询过期会话失败: %w", err)
	}

	if len(sessionIDs) > 0 {
		// 删除关联未分区的辅助数据与残余事件/观测行
		_ = c.db.WithContext(ctx).Where("session_id IN ?", sessionIDs).Delete(&models.RpcRecord{}).Error
		_ = c.db.WithContext(ctx).Where("session_id IN ?", sessionIDs).Delete(&models.ContractEventRecord{}).Error
		if c.db.Migrator().HasTable(&models.PubsubObservationRecord{}) {
			_ = c.db.WithContext(ctx).Where("session_id IN ?", sessionIDs).Delete(&models.PubsubObservationRecord{}).Error
		}
		res := c.db.WithContext(ctx).Where("id IN ?", sessionIDs).Delete(&models.RecordingSession{})
		deletedSessionsCount = res.RowsAffected
	}

	// 3. 记录系统操作审计日志
	commonAudit.Push(&models.SysAuditLog{
		CreatedAt:  time.Now(),
		Service:    config.ServiceName,
		Module:     config.ModuleKey,
		Action:     "purge_retention",
		Level:      "P2",
		Summary:    fmt.Sprintf("清理过期保留 RPC 记录完成: droppedPartitions=%d, deletedSessions=%d, retentionDays=%d", len(droppedPartitions), deletedSessionsCount, retentionDays),
		TargetType: "retention_cleaner",
		TargetID:   "system",
		Username:   "system_cron",
		StatusCode: 200,
	})

	return deletedSessionsCount, nil
}
