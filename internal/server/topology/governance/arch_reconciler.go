package governance

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"code-contract/models"
	"gorm.io/gorm"
)

// DetachedProfileNotifier 解耦通知派发接口，避免 topology -> notify -> hub -> topology 循环依赖。
type DetachedProfileNotifier func(ctx context.Context, prof models.ArchProfile, reason string)

// ArchReconcileSummary 单次软引用防断链巡检汇总 (ADR-36 §6.1)。
type ArchReconcileSummary struct {
	CheckedCount   int `json:"checked_count"`
	RefreshedCount int `json:"refreshed_count"`
	HealedCount    int `json:"healed_count"`
	DetachedCount  int `json:"detached_count"`
}

// ArchElementSyncReconciler 周期巡检并自愈 contract_arch_profiles 与 architecture_elements 的软引用一致性。
type ArchElementSyncReconciler struct {
	db       *gorm.DB
	notifier DetachedProfileNotifier
}

// NewArchElementSyncReconciler 创建软引用对账巡检器。
func NewArchElementSyncReconciler(db *gorm.DB, notifier DetachedProfileNotifier) *ArchElementSyncReconciler {
	return &ArchElementSyncReconciler{
		db:       db,
		notifier: notifier,
	}
}

// ReconcileProduct 对指定产品（productID=0 时对全部产品）的 contract_arch_profiles 执行对账。
func (r *ArchElementSyncReconciler) ReconcileProduct(ctx context.Context, productID uint) (*ArchReconcileSummary, error) {
	summary := &ArchReconcileSummary{}
	if r == nil || r.db == nil {
		return summary, nil
	}

	var profiles []models.ArchProfile
	q := r.db.WithContext(ctx).Model(&models.ArchProfile{})
	if productID > 0 {
		q = q.Where("product_id = ?", productID)
	}
	if err := q.Order("id ASC").Find(&profiles).Error; err != nil {
		return nil, err
	}
	if len(profiles) == 0 {
		r.reconcileProtoOwnershipIfNeeded(ctx, productID)
		return summary, nil
	}

	var allElems []models.PlatformArchElement
	if err := r.db.WithContext(ctx).Order("id ASC").Find(&allElems).Error; err != nil {
		return nil, err
	}
	elemByID := make(map[uint]models.PlatformArchElement, len(allElems))
	for _, el := range allElems {
		elemByID[el.ID] = el
	}
	resolveRootProduct := func(el models.PlatformArchElement) uint {
		cur := el
		visited := make(map[uint]struct{}, 16)
		for depth := 0; depth < 32; depth++ {
			if cur.Type == models.ArchElemTypeProduct {
				return cur.ID
			}
			if cur.ParentID == nil || *cur.ParentID == 0 {
				return 0
			}
			if _, seen := visited[cur.ID]; seen {
				return 0
			}
			visited[cur.ID] = struct{}{}
			next, ok := elemByID[*cur.ParentID]
			if !ok {
				return 0
			}
			cur = next
		}
		return 0
	}

	now := time.Now()
	for _, prof := range profiles {
		summary.CheckedCount++
		el, exists := elemByID[prof.ArchElementID]
		if !exists {
			if prof.Status != models.ArchProfileStatusDetached || prof.DetachedReason != models.DetachedReasonElementDeleted {
				_ = r.db.WithContext(ctx).Model(&models.ArchProfile{}).
					Where("id = ?", prof.ID).
					Updates(map[string]any{
						"status":          models.ArchProfileStatusDetached,
						"detached_reason": models.DetachedReasonElementDeleted,
						"updated_at":      now,
					}).Error
				summary.DetachedCount++
				r.notifyDetached(ctx, prof, models.DetachedReasonElementDeleted)
			}
			continue
		}

		if strings.ToLower(strings.TrimSpace(el.Type)) != strings.ToLower(strings.TrimSpace(prof.ElementType)) {
			if prof.Status != models.ArchProfileStatusDetached || prof.DetachedReason != models.DetachedReasonTypeChanged {
				_ = r.db.WithContext(ctx).Model(&models.ArchProfile{}).
					Where("id = ?", prof.ID).
					Updates(map[string]any{
						"status":          models.ArchProfileStatusDetached,
						"detached_reason": models.DetachedReasonTypeChanged,
						"updated_at":      now,
					}).Error
				summary.DetachedCount++
				r.notifyDetached(ctx, prof, models.DetachedReasonTypeChanged)
			}
			continue
		}

		rootPID := resolveRootProduct(el)
		if prof.ProductID > 0 && rootPID != prof.ProductID {
			if prof.Status != models.ArchProfileStatusDetached || prof.DetachedReason != models.DetachedReasonProductMoved {
				_ = r.db.WithContext(ctx).Model(&models.ArchProfile{}).
					Where("id = ?", prof.ID).
					Updates(map[string]any{
						"status":          models.ArchProfileStatusDetached,
						"detached_reason": models.DetachedReasonProductMoved,
						"updated_at":      now,
					}).Error
				summary.DetachedCount++
				r.notifyDetached(ctx, prof, models.DetachedReasonProductMoved)
			}
			continue
		}

		// 节点存在、类型与归属产品一致：刷新快照，若曾为 DETACHED 则自愈恢复为 ACTIVE
		newIdent := strings.TrimSpace(el.Identifier)
		newName := el.DisplayName()
		parentChanged := (prof.CachedParentID == nil && el.ParentID != nil) ||
			(prof.CachedParentID != nil && el.ParentID == nil) ||
			(prof.CachedParentID != nil && el.ParentID != nil && *prof.CachedParentID != *el.ParentID)
		needsUpdate := prof.Status != models.ArchProfileStatusActive ||
			prof.DetachedReason != "" ||
			prof.CachedIdentifier != newIdent ||
			prof.CachedName != newName ||
			parentChanged

		if needsUpdate {
			wasDetached := prof.Status == models.ArchProfileStatusDetached
			_ = r.db.WithContext(ctx).Model(&models.ArchProfile{}).
				Where("id = ?", prof.ID).
				Updates(map[string]any{
					"status":            models.ArchProfileStatusActive,
					"detached_reason":   "",
					"cached_identifier": newIdent,
					"cached_name":       newName,
					"cached_parent_id":  el.ParentID,
					"updated_at":        now,
				}).Error
			if wasDetached {
				summary.HealedCount++
			} else {
				summary.RefreshedCount++
			}
		}
	}

	r.reconcileProtoOwnershipIfNeeded(ctx, productID)
	if _, convErr := AutoConvergeHighConfProcessBindings(ctx, r.db, productID, 0); convErr != nil {
		log.Printf("[ArchReconciler] 警告: ADR-38 高置信进程绑定自动收敛失败 (product=%d): %v", productID, convErr)
	}
	if _, depErr := AutoSynthesizeSingleModuleDependencies(ctx, r.db, productID, 0); depErr != nil {
		log.Printf("[ArchReconciler] 警告: ADR-38 单模块逻辑依赖自动合成失败 (product=%d): %v", productID, depErr)
	}
	return summary, nil
}

func (r *ArchElementSyncReconciler) reconcileProtoOwnershipIfNeeded(ctx context.Context, productID uint) {
	if r == nil || r.db == nil {
		return
	}
	fp, hasPending, err := computeOwnershipTriggerFingerprint(ctx, r.db, productID)
	if err != nil {
		return
	}
	globalOwnershipFPCache.mu.Lock()
	prev, exists := globalOwnershipFPCache.byID[productID]
	changed := !exists || prev != fp
	if changed {
		globalOwnershipFPCache.byID[productID] = fp
	}
	globalOwnershipFPCache.mu.Unlock()

	if changed || hasPending {
		if _, recErr := ReconcileProtoFileOwnership(ctx, r.db, ReconcileOwnershipOptions{
			ProductID: productID,
		}); recErr != nil {
			log.Printf("[ArchReconciler] 警告: ADR-38 归属自动重算失败 (product=%d): %v", productID, recErr)
		}
	}
}

func (r *ArchElementSyncReconciler) notifyDetached(ctx context.Context, prof models.ArchProfile, reason string) {
	if r.notifier != nil {
		r.notifier(ctx, prof, reason)
		return
	}
	if r.db == nil {
		return
	}
	// 默认兜底直接写入站内通知表，保证即使未注入外部 Dispatcher 也能留痕
	var users []models.User
	_ = r.db.WithContext(ctx).Where("is_active = true").Order("id ASC").Limit(50).Find(&users).Error
	adminIDs := make([]uint, 0)
	for _, u := range users {
		rolesRaw := string(u.Roles)
		if u.IsSuperAdmin() || strings.Contains(rolesRaw, "contract_admin") || strings.Contains(rolesRaw, "admin") {
			adminIDs = append(adminIDs, u.ID)
		}
	}
	if len(adminIDs) == 0 {
		return
	}
	label := strings.TrimSpace(prof.CachedName)
	if label == "" {
		label = strings.TrimSpace(prof.CachedIdentifier)
	}
	if label == "" {
		label = fmt.Sprintf("元素 #%d", prof.ArchElementID)
	}
	now := time.Now().UTC()
	for _, uid := range adminIDs {
		_ = r.db.WithContext(ctx).Create(&models.Notification{
			ProductID:       prof.ProductID,
			RecipientUserID: uid,
			Category:        models.NotifCategoryArchDetached,
			Severity:        models.NotifSeverityWarning,
			Title:           fmt.Sprintf("平台逻辑节点已断链 (DETACHED): %s", label),
			BodyMarkdown:    fmt.Sprintf("节点 `%s`（ID: %d）在 code-bench 中发生变更（原因：`%s`），已标记为 `DETACHED`，请前往架构收件箱迁移重绑。", label, prof.ArchElementID, reason),
			LinkURL:         fmt.Sprintf("/architecture?tab=inbox&product_id=%d", prof.ProductID),
			SourceType:      "ARCH_PROFILE",
			SourceID:        prof.ID,
			ExternalChannel: models.ExternalChannelNone,
			EmailStatus:     models.EmailStatusSkipped,
			CreatedAt:       now,
		}).Error
	}
}

// StartPeriodicReconciler 启动后台周期性软引用对账巡检协程。
func (r *ArchElementSyncReconciler) StartPeriodicReconciler(ctx context.Context, interval time.Duration) {
	if r == nil || r.db == nil {
		return
	}
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = r.ReconcileProduct(ctx, 0)
			}
		}
	}()
}
