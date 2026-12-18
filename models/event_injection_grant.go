package models

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"code-contract/config"
	"code-contract/pkg/agentproto"
)

const (
	GrantTargetGoldenSuite     = "GOLDEN_SUITE"
	GrantTargetTaskTemplate    = "TASK_TEMPLATE"
	GrantTargetServiceContract = "SERVICE_CONTRACT"
)

// ContractEventInjectionGrant 带有效期的契约事件注入常设授权表 (contract_event_injection_grants, ADR-42 D6)
// 用于 SHARED 测试环境及 CI 门禁套件 (F-27) 在绑定计划未变更前提下的可信自动注入。
type ContractEventInjectionGrant struct {
	ID              uint64     `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID       uint       `gorm:"not null;default:0;index:idx_contract_eig_product" json:"product_id"`
	AgentID         uint64     `gorm:"not null;index:idx_contract_eig_agent" json:"agent_id"`
	TargetType      string     `gorm:"size:32;not null;default:'GOLDEN_SUITE'" json:"target_type"`
	TargetID        string     `gorm:"size:128;not null;index:idx_contract_eig_target" json:"target_id"`
	PlanFingerprint string     `gorm:"size:64;not null;index:idx_contract_eig_fp" json:"plan_fingerprint"`
	AuthorizedBy    uint       `gorm:"not null;default:0" json:"authorized_by"`
	ExpiresAt       time.Time  `gorm:"not null;index:idx_contract_eig_expires" json:"expires_at"`
	RevokedAt       *time.Time `json:"revoked_at,omitempty"`
	Note            string     `gorm:"type:text" json:"note"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

func (ContractEventInjectionGrant) TableName() string {
	return config.TablePrefix + "event_injection_grants"
}

// IsActive 判断授权是否在有效期内且未被撤销
func (g *ContractEventInjectionGrant) IsActive(now time.Time) bool {
	if g == nil || g.RevokedAt != nil || g.ExpiresAt.IsZero() {
		return false
	}
	return now.Before(g.ExpiresAt)
}

// IsValidGrantTargetType 检查常设授权目标类型是否受支持
func IsValidGrantTargetType(targetType string) bool {
	switch strings.ToUpper(strings.TrimSpace(targetType)) {
	case GrantTargetGoldenSuite, GrantTargetTaskTemplate, GrantTargetServiceContract:
		return true
	default:
		return false
	}
}

// ComputeEventPlanFingerprint 计算事件注入计划集合的确定性 SHA-256 指纹
func ComputeEventPlanFingerprint(plans []agentproto.EventInjectionPlan) string {
	if len(plans) == 0 {
		return ""
	}
	parts := make([]string, 0, len(plans))
	for _, p := range plans {
		payloadSum := sha256.Sum256(p.PayloadSnapshot)
		consumer := strings.TrimSpace(p.ConsumerOperation)
		if p.ConsumerServiceName != "" {
			consumer = fmt.Sprintf("%q.%s", p.ConsumerServiceName, consumer)
		}
		parts = append(parts, fmt.Sprintf(
			"%d|%d|%s|%s|%d|%s|%s",
			p.PreconditionItemID,
			p.TargetRecordID,
			strings.TrimSpace(p.Topic),
			strings.TrimSpace(p.CorrelationField),
			p.CorrelationOffset,
			consumer,
			hex.EncodeToString(payloadSum[:]),
		))
	}
	sort.Strings(parts)
	h := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(h[:])
}

// MatchActiveEventInjectionGrant 从候选授权列表中匹配有效且指纹一致的常设授权
func MatchActiveEventInjectionGrant(
	grants []ContractEventInjectionGrant,
	agentID uint64,
	targetType string,
	targetID string,
	planFingerprint string,
	now time.Time,
) *ContractEventInjectionGrant {
	normType := strings.ToUpper(strings.TrimSpace(targetType))
	normTargetID := strings.TrimSpace(targetID)
	normFP := strings.ToLower(strings.TrimSpace(planFingerprint))
	if agentID == 0 || normType == "" || normTargetID == "" || normFP == "" {
		return nil
	}
	for i := range grants {
		g := &grants[i]
		if g.AgentID != agentID {
			continue
		}
		if strings.ToUpper(strings.TrimSpace(g.TargetType)) != normType {
			continue
		}
		if strings.TrimSpace(g.TargetID) != normTargetID {
			continue
		}
		if strings.ToLower(strings.TrimSpace(g.PlanFingerprint)) != normFP {
			continue
		}
		if !g.IsActive(now) {
			continue
		}
		return g
	}
	return nil
}
