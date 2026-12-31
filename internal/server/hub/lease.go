package hub

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 常量定义
const (
	DefaultLeaseTTL        = 30 * time.Second
	HeartbeatTimeout       = 2 * time.Second
	DiscoveryTimeout       = 25 * time.Second
	MaxMissedHeartbeats    = 3
	MinAgentPort           = 1024
	MaxAgentPort           = 65535
	AlibabaCloudMetadataIP = "100.100.100.200"
)

// 哨兵错误定义
var (
	ErrNotImplemented         = errors.New("hub: not implemented")
	ErrAgentNotFound          = errors.New("hub: agent not found")
	ErrAgentOffline           = errors.New("hub: agent is offline")
	ErrAgentForbidden         = errors.New("hub: permission denied for agent")
	ErrInvalidAgentEndpoint   = errors.New("hub: invalid agent endpoint")
	ErrMetadataEndpoint       = errors.New("hub: cloud metadata endpoint is forbidden")
	ErrAgentPortOutOfRange    = errors.New("hub: agent port must be between 1024 and 65535")
	ErrAgentClaimCodeMismatch = errors.New("hub: agent claim code mismatch")
	ErrAgentVersionMismatch   = errors.New("hub: agent protocol version mismatch")
	ErrAgentHasProcesses      = errors.New("hub: cannot delete agent with existing processes")
	ErrAgentLeaseActive       = errors.New("hub: cannot delete or modify agent with active lease")
	ErrAgentLeaseLost         = errors.New("hub: agent lease lost or expired before activation")
	errRetryWithMoreLocks     = errors.New("hub: retry with expanded sorted agent lock set")
)

const maxLeaseLockRetries = 3

type leasePair struct {
	leaseType string
	refID     uint64
}

type purgeTarget struct {
	endpoint   string
	claimCode  string
	leaseType  string
	leaseRefID uint64
}

func sortUniqueAgentIDs(agentIDs []uint64) []uint64 {
	idMap := make(map[uint64]struct{}, len(agentIDs))
	uniqueIDs := make([]uint64, 0, len(agentIDs))
	for _, id := range agentIDs {
		if _, ok := idMap[id]; !ok {
			idMap[id] = struct{}{}
			uniqueIDs = append(uniqueIDs, id)
		}
	}
	sort.Slice(uniqueIDs, func(i, j int) bool {
		return uniqueIDs[i] < uniqueIDs[j]
	})
	return uniqueIDs
}

func mergeAgentIDs(base, extra []uint64) ([]uint64, bool) {
	seen := make(map[uint64]struct{}, len(base)+len(extra))
	merged := make([]uint64, 0, len(base)+len(extra))
	for _, id := range base {
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			merged = append(merged, id)
		}
	}
	added := false
	for _, id := range extra {
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			merged = append(merged, id)
			added = true
		}
	}
	if added {
		sort.Slice(merged, func(i, j int) bool {
			return merged[i] < merged[j]
		})
	}
	return merged, added
}

func clearAgentLeaseColumns() map[string]interface{} {
	return map[string]interface{}{
		"lease_type":        models.AgentLeaseNone,
		"lease_ref_id":      nil,
		"lease_holder_id":   nil,
		"lease_acquired_at": nil,
		"lease_expires_at":  nil,
	}
}

func failLeasedTaskTx(tx *gorm.DB, leaseType string, leaseRefID uint64, reason string, now time.Time) error {
	if leaseRefID == 0 {
		return nil
	}
	switch leaseType {
	case models.AgentLeaseRecording:
		return tx.Model(&models.RecordingSession{}).
			Where("id = ? AND status IN ?", leaseRefID, []string{models.SessionStatusPending, models.SessionStatusRecording}).
			Updates(map[string]interface{}{
				"status":      models.SessionStatusFailed,
				"stop_reason": reason,
				"stopped_at":  &now,
			}).Error
	case models.AgentLeaseReplay:
		return tx.Model(&models.ReplayTask{}).
			Where("id = ? AND lifecycle_state NOT IN ('CANCELLED','FAILED','COMPLETED')", leaseRefID).
			Updates(map[string]interface{}{
				"lifecycle_state": models.SessionStatusFailed,
				"error_message":   reason,
			}).Error
	default:
		return nil
	}
}

func dispatchPurgeTargets(targets []purgeTarget) {
	for _, t := range targets {
		if strings.TrimSpace(t.endpoint) == "" {
			continue
		}
		// 最佳努力异步调用 Agent /agent/v1/purge（携带 ClaimCode 与 Fencing 期望租约头防误杀新会话）
		go func(target purgeTarget) {
			client := &http.Client{
				Timeout: 2 * time.Second,
				CheckRedirect: func(req *http.Request, via []*http.Request) error {
					return http.ErrUseLastResponse
				},
			}
			req, err := http.NewRequest(http.MethodPost, target.endpoint+"/agent/v1/purge", nil)
			if err != nil {
				return
			}
			if target.claimCode != "" {
				req.Header.Set(agentproto.HeaderClaimCode, target.claimCode)
			}
			if target.leaseType != "" {
				req.Header.Set(agentproto.HeaderExpectedLeaseType, target.leaseType)
			}
			if target.leaseRefID > 0 {
				req.Header.Set(agentproto.HeaderExpectedLeaseRef, strconv.FormatUint(target.leaseRefID, 10))
			}
			resp, err := client.Do(req)
			if err == nil {
				_ = resp.Body.Close()
			}
		}(t)
	}
}

// LeaseConflictError 排他租约冲突错误 (409 Conflict)
type LeaseConflictError struct {
	AgentID       uint64
	AgentName     string
	LeaseType     string
	LeaseRefID    uint64
	LeaseHolderID uint64
	ExpireAt      time.Time
}

func (e *LeaseConflictError) Error() string {
	return fmt.Sprintf("hub: agent %d (%s) is already leased by user %d for %s ref %d until %s",
		e.AgentID, e.AgentName, e.LeaseHolderID, e.LeaseType, e.LeaseRefID, e.ExpireAt.Format(time.RFC3339))
}

// ValidateAgentEndpoint 校验 Agent 注册/更新地址并进行严格 SSRF 防护
func ValidateAgentEndpoint(rawEndpoint string) (string, error) {
	trimmed := strings.TrimSpace(rawEndpoint)
	if trimmed == "" {
		return "", ErrInvalidAgentEndpoint
	}

	raw := trimmed
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		raw = "http://" + raw
	}

	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", ErrInvalidAgentEndpoint
	}
	if u.Scheme != "http" {
		return "", ErrInvalidAgentEndpoint
	}

	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		return "", ErrInvalidAgentEndpoint
	}

	port, err := strconv.Atoi(portStr)
	if err != nil || port < MinAgentPort || port > MaxAgentPort {
		return "", ErrAgentPortOutOfRange
	}

	// 必须为合法 IPv4 地址，严禁域名与 IPv6
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil {
		return "", ErrInvalidAgentEndpoint
	}

	// 链路本地元数据地址 (169.254.0.0/16) 拦截
	if ip.IsLinkLocalUnicast() {
		return "", ErrMetadataEndpoint
	}

	// 阿里云内部元数据地址 (100.100.100.200) 拦截
	if host == AlibabaCloudMetadataIP {
		return "", ErrMetadataEndpoint
	}

	// 组播 (224.0.0.0/4)、广播与未指定全零 (0.0.0.0) 拦截
	if ip.IsMulticast() || ip.IsUnspecified() || host == "255.255.255.255" {
		return "", ErrInvalidAgentEndpoint
	}

	return fmt.Sprintf("http://%s:%d", ip.String(), port), nil
}

// NormalizeEndpoint 标准化 Agent Endpoint 为 http://ip:port
func NormalizeEndpoint(raw string) (string, error) {
	return ValidateAgentEndpoint(raw)
}

// AcquireAgentLeases 原子申请一组 Agent 的排他租约（严格按 AgentID 升序死锁规避）。
// 若惰性自愈接管了已过 TTL 的租约，会在同一事务内级联将原 PENDING/RECORDING 会话标为 FAILED
// 并释放其持有的同批次其余 Agent，随后异步下发带 Fencing 标识的 /agent/v1/purge。
func AcquireAgentLeases(ctx context.Context, db *gorm.DB, agentIDs []uint64, leaseType string, leaseRefID uint64, holderID uint, ttl time.Duration) error {
	if len(agentIDs) == 0 {
		return nil
	}

	uniqueIDs := sortUniqueAgentIDs(agentIDs)
	reqSet := make(map[uint64]struct{}, len(uniqueIDs))
	for _, id := range uniqueIDs {
		reqSet[id] = struct{}{}
	}
	lockIDs := append([]uint64(nil), uniqueIDs...)

	var purgeTargets []purgeTarget
	var lastErr error

	for attempt := 0; attempt < maxLeaseLockRetries; attempt++ {
		now := time.Now()
		var attemptPurges []purgeTarget
		var expandedLockIDs []uint64

		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var agents []models.Agent
			if err := tx.Where("id IN ?", lockIDs).
				Order("id ASC").
				Clauses(clause.Locking{Strength: "UPDATE"}).
				Find(&agents).Error; err != nil {
				return err
			}

			agentByID := make(map[uint64]models.Agent, len(agents))
			for _, agt := range agents {
				agentByID[agt.ID] = agt
			}

			evictedMap := make(map[leasePair]struct{})
			var evictedPairs []leasePair

			for _, id := range uniqueIDs {
				agt, ok := agentByID[id]
				if !ok {
					return ErrAgentNotFound
				}

				// 防越权校验：若为个人私有 Agent，必须为本人持有
				if agt.Scope == models.ScopePrivate {
					if agt.OwnerID == nil || *agt.OwnerID != holderID {
						return ErrAgentForbidden
					}
				}

				// 离线节点禁止申请租约
				if agt.Status != models.AgentStatusOnline {
					return ErrAgentOffline
				}

				// 检查现有租约冲突
				if agt.LeaseType != models.AgentLeaseNone {
					// 检查是否已安全硬性到期（惰性自愈 + 级联淘汰原会话）
					if agt.LeaseExpiresAt != nil && agt.LeaseExpiresAt.Before(now) {
						if agt.LeaseRefID != nil && *agt.LeaseRefID > 0 {
							pair := leasePair{leaseType: agt.LeaseType, refID: *agt.LeaseRefID}
							if !(pair.leaseType == leaseType && pair.refID == leaseRefID &&
								agt.LeaseHolderID != nil && *agt.LeaseHolderID == holderID) {
								if _, exists := evictedMap[pair]; !exists {
									evictedMap[pair] = struct{}{}
									evictedPairs = append(evictedPairs, pair)
								}
							}
						}
					} else if agt.LeaseType == leaseType && agt.LeaseRefID != nil && *agt.LeaseRefID == leaseRefID &&
						agt.LeaseHolderID != nil && *agt.LeaseHolderID == holderID {
						// 重复续约持有，允许
					} else {
						holderIDVal := uint64(0)
						if agt.LeaseHolderID != nil {
							holderIDVal = uint64(*agt.LeaseHolderID)
						}
						refIDVal := uint64(0)
						if agt.LeaseRefID != nil {
							refIDVal = *agt.LeaseRefID
						}
						expVal := time.Time{}
						if agt.LeaseExpiresAt != nil {
							expVal = *agt.LeaseExpiresAt
						}
						return &LeaseConflictError{
							AgentID:       agt.ID,
							AgentName:     agt.Name,
							LeaseType:     agt.LeaseType,
							LeaseRefID:    refIDVal,
							LeaseHolderID: holderIDVal,
							ExpireAt:      expVal,
						}
					}
				}
			}

			// 若存在被淘汰的旧租约，查出其关联的其余兄弟 Agent，确保按升序一次性锁全
			if len(evictedPairs) > 0 {
				var missingSiblings []uint64
				for _, ev := range evictedPairs {
					var sibIDs []uint64
					if err := tx.Model(&models.Agent{}).
						Where("lease_type = ? AND lease_ref_id = ?", ev.leaseType, ev.refID).
						Pluck("id", &sibIDs).Error; err != nil {
						return err
					}
					nextSet, added := mergeAgentIDs(lockIDs, sibIDs)
					if added {
						missingSiblings = nextSet
						lockIDs = nextSet
					}
				}
				if len(missingSiblings) > 0 {
					expandedLockIDs = missingSiblings
					return errRetryWithMoreLocks
				}

				// 在同一事务内将全部被淘汰会话/任务置为 FAILED，并释放其其余兄弟 Agent
				for _, ev := range evictedPairs {
					if err := failLeasedTaskTx(tx, ev.leaseType, ev.refID, "租约已过期被新任务接管", now); err != nil {
						return err
					}
				}

				var siblingReleaseIDs []uint64
				for _, agt := range agents {
					if agt.LeaseType == models.AgentLeaseNone || agt.LeaseRefID == nil || *agt.LeaseRefID == 0 {
						continue
					}
					pair := leasePair{leaseType: agt.LeaseType, refID: *agt.LeaseRefID}
					if _, evicted := evictedMap[pair]; !evicted {
						continue
					}
					if _, isRequested := reqSet[agt.ID]; !isRequested {
						siblingReleaseIDs = append(siblingReleaseIDs, agt.ID)
						attemptPurges = append(attemptPurges, purgeTarget{
							endpoint:   agt.Endpoint,
							claimCode:  agt.ClaimCode,
							leaseType:  pair.leaseType,
							leaseRefID: pair.refID,
						})
					}
				}
				if len(siblingReleaseIDs) > 0 {
					if err := tx.Model(&models.Agent{}).
						Where("id IN ?", siblingReleaseIDs).
						Updates(clearAgentLeaseColumns()).Error; err != nil {
						return err
					}
				}
			}

			// 全量通过，执行批量排他锁定
			exp := now.Add(ttl)
			if err := tx.Model(&models.Agent{}).Where("id IN ?", uniqueIDs).Updates(map[string]interface{}{
				"lease_type":        leaseType,
				"lease_ref_id":      leaseRefID,
				"lease_holder_id":   holderID,
				"lease_acquired_at": &now,
				"lease_expires_at":  &exp,
			}).Error; err != nil {
				return err
			}
			purgeTargets = attemptPurges
			return nil
		})
		if err == nil {
			dispatchPurgeTargets(purgeTargets)
			return nil
		}
		if errors.Is(err, errRetryWithMoreLocks) && len(expandedLockIDs) > 0 {
			lockIDs = expandedLockIDs
			lastErr = err
			continue
		}
		return err
	}
	if lastErr != nil {
		return ErrAgentLeaseLost
	}
	return nil
}

// VerifyAgentLeases 校验一组 Agent 租约仍归属于指定 (leaseType, leaseRefID) 且未过期（非加锁读）
func VerifyAgentLeases(ctx context.Context, db *gorm.DB, agentIDs []uint64, leaseType string, leaseRefID uint64) error {
	if len(agentIDs) == 0 {
		return nil
	}
	uniqueIDs := sortUniqueAgentIDs(agentIDs)
	now := time.Now()

	var agents []models.Agent
	if err := db.WithContext(ctx).
		Where("id IN ?", uniqueIDs).
		Order("id ASC").
		Find(&agents).Error; err != nil {
		return err
	}
	return validateAgentLeaseRows(agents, uniqueIDs, leaseType, leaseRefID, now)
}

// VerifyAgentLeasesTx 在事务内按升序 FOR UPDATE 锁定并校验一组 Agent 租约仍归属于指定 (leaseType, leaseRefID) 且未过期
func VerifyAgentLeasesTx(tx *gorm.DB, agentIDs []uint64, leaseType string, leaseRefID uint64, now time.Time) error {
	if len(agentIDs) == 0 {
		return nil
	}
	uniqueIDs := sortUniqueAgentIDs(agentIDs)

	var agents []models.Agent
	if err := tx.Where("id IN ?", uniqueIDs).
		Order("id ASC").
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Find(&agents).Error; err != nil {
		return err
	}
	return validateAgentLeaseRows(agents, uniqueIDs, leaseType, leaseRefID, now)
}

func validateAgentLeaseRows(agents []models.Agent, uniqueIDs []uint64, leaseType string, leaseRefID uint64, now time.Time) error {
	if len(agents) != len(uniqueIDs) {
		return ErrAgentLeaseLost
	}
	for _, agt := range agents {
		if agt.LeaseType != leaseType || agt.LeaseRefID == nil || *agt.LeaseRefID != leaseRefID {
			return ErrAgentLeaseLost
		}
		if agt.LeaseExpiresAt != nil && !agt.LeaseExpiresAt.After(now) {
			return ErrAgentLeaseLost
		}
	}
	return nil
}

// ReleaseAgentLeases 原子释放一组 Agent 的排他租约
func ReleaseAgentLeases(ctx context.Context, db *gorm.DB, agentIDs []uint64, leaseType string, leaseRefID uint64) error {
	if len(agentIDs) == 0 {
		return nil
	}

	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, aid := range agentIDs {
			var agt models.Agent
			if err := tx.First(&agt, aid).Error; err == nil {
				if agt.LeaseType == leaseType && agt.LeaseRefID != nil && *agt.LeaseRefID == leaseRefID {
					_ = tx.Model(&models.Agent{}).Where("id = ?", aid).Updates(clearAgentLeaseColumns()).Error
				}
			}
		}
		return nil
	})
}

// ForceUnlockAgentLease 管理员强制解除 Agent 排他租约并触发 Agent 探针自洁。
// 若目标 Agent 关联了多 Agent 会话/任务，会在同一事务内按升序锁定并级联失败（含 PENDING/RECORDING）
// 并释放同租约全部 Agent，最后异步发送携带 ClaimCode 与 Fencing 期望租约头的 /agent/v1/purge。
func ForceUnlockAgentLease(ctx context.Context, db *gorm.DB, agentID uint64, adminUserID uint, reason string) error {
	var initial models.Agent
	if err := db.WithContext(ctx).First(&initial, agentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAgentNotFound
		}
		return err
	}

	lockIDs := []uint64{agentID}
	if initial.LeaseType != models.AgentLeaseNone && initial.LeaseRefID != nil && *initial.LeaseRefID > 0 {
		var sibIDs []uint64
		if err := db.WithContext(ctx).Model(&models.Agent{}).
			Where("lease_type = ? AND lease_ref_id = ?", initial.LeaseType, *initial.LeaseRefID).
			Pluck("id", &sibIDs).Error; err != nil {
			return err
		}
		lockIDs, _ = mergeAgentIDs(lockIDs, sibIDs)
	}

	var purgeTargets []purgeTarget
	var lastErr error

	for attempt := 0; attempt < maxLeaseLockRetries; attempt++ {
		now := time.Now()
		var attemptPurges []purgeTarget
		var expandedLockIDs []uint64

		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var agents []models.Agent
			if err := tx.Where("id IN ?", lockIDs).
				Order("id ASC").
				Clauses(clause.Locking{Strength: "UPDATE"}).
				Find(&agents).Error; err != nil {
				return err
			}

			var targetAgt *models.Agent
			for i := range agents {
				if agents[i].ID == agentID {
					targetAgt = &agents[i]
					break
				}
			}
			if targetAgt == nil {
				return ErrAgentNotFound
			}

			if targetAgt.LeaseType != models.AgentLeaseNone && targetAgt.LeaseRefID != nil && *targetAgt.LeaseRefID > 0 {
				lType := targetAgt.LeaseType
				lRef := *targetAgt.LeaseRefID

				var sibIDs []uint64
				if err := tx.Model(&models.Agent{}).
					Where("lease_type = ? AND lease_ref_id = ?", lType, lRef).
					Pluck("id", &sibIDs).Error; err != nil {
					return err
				}
				nextSet, added := mergeAgentIDs(lockIDs, sibIDs)
				if added {
					expandedLockIDs = nextSet
					return errRetryWithMoreLocks
				}

				if err := failLeasedTaskTx(tx, lType, lRef, "管理员强制释放租约: "+reason, now); err != nil {
					return err
				}

				var releaseIDs []uint64
				for _, agt := range agents {
					if agt.ID == agentID || (agt.LeaseType == lType && agt.LeaseRefID != nil && *agt.LeaseRefID == lRef) {
						releaseIDs = append(releaseIDs, agt.ID)
						attemptPurges = append(attemptPurges, purgeTarget{
							endpoint:   agt.Endpoint,
							claimCode:  agt.ClaimCode,
							leaseType:  lType,
							leaseRefID: lRef,
						})
					}
				}
				if err := tx.Model(&models.Agent{}).
					Where("id IN ?", releaseIDs).
					Updates(clearAgentLeaseColumns()).Error; err != nil {
					return err
				}
			} else {
				if err := tx.Model(&models.Agent{}).
					Where("id = ?", agentID).
					Updates(clearAgentLeaseColumns()).Error; err != nil {
					return err
				}
				// 空闲 Agent 手动清理仍保持无条件 Purge（无期望租约头）
				attemptPurges = append(attemptPurges, purgeTarget{
					endpoint:  targetAgt.Endpoint,
					claimCode: targetAgt.ClaimCode,
				})
			}

			purgeTargets = attemptPurges
			return nil
		})
		if err == nil {
			dispatchPurgeTargets(purgeTargets)
			return nil
		}
		if errors.Is(err, errRetryWithMoreLocks) && len(expandedLockIDs) > 0 {
			lockIDs = expandedLockIDs
			lastErr = err
			continue
		}
		return err
	}
	if lastErr != nil {
		return ErrAgentLeaseLost
	}
	return nil
}
