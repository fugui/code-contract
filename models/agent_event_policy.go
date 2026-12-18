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
	EventPolicyOff      = "OFF"
	EventPolicyManual   = "MANUAL"
	EventPolicyManualCI = "MANUAL_CI"
)

// AgentEventPolicy 仅适用于同产品共享 Agent 的一个专用租户，关闭后无需续期。
type AgentEventPolicy struct {
	ID             uint64    `gorm:"primaryKey" json:"id"`
	ProductID      uint      `gorm:"not null;uniqueIndex:uk_contract_agent_event_policy" json:"product_id"`
	AgentID        uint64    `gorm:"not null;uniqueIndex:uk_contract_agent_event_policy" json:"agent_id"`
	CSGEndpoint    string    `gorm:"size:128;not null;uniqueIndex:uk_contract_agent_event_policy;check:chk_event_endpoint,btrim(csg_endpoint) <> ''" json:"csg_endpoint"`
	Mode           string    `gorm:"size:16;not null;default:OFF;check:chk_event_policy,mode = 'OFF' OR (mode IN ('MANUAL', 'MANUAL_CI') AND bound_tenant_uid IS NOT NULL)" json:"mode"`
	BoundTenantUID *uint32   `json:"bound_tenant_uid"`
	UpdatedBy      uint      `gorm:"not null;default:0" json:"updated_by"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func (AgentEventPolicy) TableName() string { return config.TablePrefix + "agent_event_policies" }

func (p AgentEventPolicy) Allows(ci bool) bool {
	return p.BoundTenantUID != nil && strings.TrimSpace(p.CSGEndpoint) != "" && (p.Mode == EventPolicyManualCI || !ci && p.Mode == EventPolicyManual)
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
