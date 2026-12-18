package handlers

import (
	"slices"
	"strconv"
	"strings"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/diff"
	"code-contract/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func sharedPolicyAgent(c *gin.Context) *models.Agent {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(400, gin.H{"error": "无效的 Agent"})
		return nil
	}
	a, err := findAgentInProduct(models.DB.WithContext(c.Request.Context()), GetProductID(c), id)
	if err != nil {
		c.JSON(404, gin.H{"error": "未找到目标环境"})
		return nil
	}
	if a.Scope != models.ScopeShared {
		c.JSON(403, gin.H{"error": "仅共享环境可配置事件策略"})
		return nil
	}
	return a
}

type policyView struct {
	models.AgentEventPolicy
	Topics []string `json:"topics"`
}

func ListAgentEventPolicies(c *gin.Context) {
	a := sharedPolicyAgent(c)
	if a == nil {
		return
	}
	db := models.DB.WithContext(c.Request.Context())
	var procs []models.Process
	var policies []models.AgentEventPolicy
	if db.Where("agent_id=? AND csg_endpoint<>''", a.ID).Order("id").Find(&procs).Error != nil || db.Where("product_id=? AND agent_id=?", a.ProductID, a.ID).Find(&policies).Error != nil {
		c.JSON(500, gin.H{"error": "无法读取环境策略"})
		return
	}
	views := map[string]*policyView{}
	for _, p := range policies {
		views[p.CSGEndpoint] = &policyView{AgentEventPolicy: p, Topics: []string{}}
	}
	// 版本失效或挂载已移除时仍须允许关闭。
	v, verErr := decoder.AgentVersion(db, *a, 0)
	var bindings []models.ContractEventBinding
	if verErr == nil {
		var err error
		bindings, err = models.EffectiveEventBindings(db, a.ProductID, v.ID)
		if err != nil {
			eventReject(c, err)
			return
		}
	}
	for _, p := range procs {
		ep := p.CSGEndpoint
		if strings.TrimSpace(ep) == "" {
			continue
		}
		if views[ep] == nil {
			views[ep] = &policyView{AgentEventPolicy: models.AgentEventPolicy{AgentID: a.ID, ProductID: a.ProductID, CSGEndpoint: ep, Mode: models.EventPolicyOff}, Topics: []string{}}
		}
		view := views[ep]
		for _, b := range bindings {
			if b.PublisherProcessID != nil && *b.PublisherProcessID > 0 && b.SubscriberProcessID != nil && *b.SubscriberProcessID == p.ArchProcessID && !b.EntryConflict() && !slices.Contains(view.Topics, b.Topic) {
				view.Topics = append(view.Topics, b.Topic)
			}
		}
	}
	rows := []*policyView{}
	for _, view := range views {
		rows = append(rows, view)
	}
	slices.SortFunc(rows, func(a, b *policyView) int { return strings.Compare(a.CSGEndpoint, b.CSGEndpoint) })
	c.JSON(200, gin.H{"items": rows, "version_id": v.ID})
}

func PutAgentEventPolicy(c *gin.Context) {
	a := sharedPolicyAgent(c)
	if a == nil {
		return
	}
	var in struct {
		Endpoint string `json:"csg_endpoint"`
		Mode     string `json:"mode"`
	}
	if c.ShouldBindJSON(&in) != nil || strings.TrimSpace(in.Endpoint) == "" || len(in.Endpoint) > 128 || !slices.Contains([]string{models.EventPolicyOff, models.EventPolicyManual, models.EventPolicyManualCI}, in.Mode) {
		c.JSON(422, gin.H{"error": "请选择有效端点和事件注入模式"})
		return
	}
	ctx := c.Request.Context()
	db := models.DB.WithContext(ctx)
	row := models.AgentEventPolicy{ProductID: a.ProductID, AgentID: a.ID, CSGEndpoint: strings.TrimSpace(in.Endpoint), Mode: in.Mode, UpdatedBy: commonAuth.GetUserContext(c).UserID}
	var before models.AgentEventPolicy
	if err := db.Where("product_id=? AND agent_id=? AND csg_endpoint=?", a.ProductID, a.ID, row.CSGEndpoint).Limit(1).Find(&before).Error; err != nil {
		eventReject(c, err)
		return
	}
	if row.Mode != models.EventPolicyOff {
		var procs []models.Process
		if err := db.Where("agent_id=? AND csg_endpoint=?", a.ID, row.CSGEndpoint).Find(&procs).Error; err != nil {
			eventReject(c, err)
			return
		}
		sched := diff.NewReplayScheduler(db, nil)
		for _, proc := range procs {
			st, err := sched.ProbeTenant(ctx, a, proc.ResolvedPID)
			if err != nil {
				eventReject(c, err)
				return
			}
			if row.BoundTenantUID != nil && *row.BoundTenantUID != *st.UID || proc.ResolvedUID != nil && *proc.ResolvedUID != *st.UID {
				c.JSON(422, gin.H{"error": "端点租户身份不一致，请重新探活"})
				return
			}
			row.BoundTenantUID = st.UID
		}
		if row.BoundTenantUID == nil {
			c.JSON(422, gin.H{"error": "未确认端点运行进程，请重新探活"})
			return
		}
	}
	if err := db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "product_id"}, {Name: "agent_id"}, {Name: "csg_endpoint"}}, DoUpdates: clause.AssignmentColumns([]string{"mode", "bound_tenant_uid", "updated_by", "updated_at"})}, clause.Returning{}).Create(&row).Error; err != nil {
		eventReject(c, err)
		return
	}
	recordAudit(c, "update", commonModels.AuditLevelP2, "配置共享环境事件注入", "agent_event_policy", row.ID, a.Name, before, row)
	c.JSON(200, row)
}

type affectedEnv struct {
	Name        string `json:"name"`
	CSGEndpoint string `json:"csg_endpoint"`
	Mode        string `json:"mode"`
}

func bindingImpact(db *gorm.DB, product, version uint, subscriber *uint64) ([]affectedEnv, error) {
	rows := []affectedEnv{}
	q := db.Table("contract_agent_event_policies p").Select("DISTINCT a.name,p.csg_endpoint,p.mode").Joins("JOIN contract_agents a ON a.id=p.agent_id AND a.product_id=p.product_id").Where("p.product_id=? AND a.scope=? AND p.mode<>?", product, models.ScopeShared, models.EventPolicyOff)
	if version != 0 {
		q = q.Where("COALESCE(a.bound_version_id,(SELECT id FROM contract_product_versions WHERE product_id=? AND is_default))=?", product, version)
	}
	if subscriber != nil {
		q = q.Joins("JOIN contract_processes proc ON proc.agent_id=a.id AND proc.csg_endpoint=p.csg_endpoint AND proc.arch_process_id=?", *subscriber)
	}
	err := q.Order("a.name,p.csg_endpoint,p.mode").Scan(&rows).Error
	return rows, err
}

func EventBindingImpact(c *gin.Context) {
	v, err := requestVersion(c)
	if err != nil {
		versionError(c, err)
		return
	}
	var sub *uint64
	if raw := c.Query("subscriber_process_id"); raw != "" {
		id, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || id == 0 {
			c.JSON(400, gin.H{"error": "无效订阅进程"})
			return
		}
		sub = &id
	}
	rows, err := bindingImpact(models.DB.WithContext(c.Request.Context()), GetProductID(c), v, sub)
	if err != nil {
		eventReject(c, err)
		return
	}
	c.JSON(200, gin.H{"items": rows})
}
