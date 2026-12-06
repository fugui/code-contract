package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"code-contract/config"
	"code-contract/internal/server/topology"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	ginKeyProductID = "contract_product_id"

	ErrCodeInvalidProductID       = "INVALID_PRODUCT_ID"
	ErrCodeProductNotFound        = "PRODUCT_NOT_FOUND"
	ErrCodeProductContextRequired = "PRODUCT_CONTEXT_REQUIRED"
)

// ArchProductItem 描述 GET /api/arch/products 返回的单个产品域摘要。
type ArchProductItem struct {
	ID                uint   `json:"id"`
	Identifier        string `json:"identifier"`
	Name              string `json:"name"`
	NameCn            string `json:"name_cn"`
	NameEn            string `json:"name_en"`
	OwnerID           *uint  `json:"owner_id,omitempty"`
	Description       string `json:"description"`
	SubsystemCount    int64  `json:"subsystem_count"`
	ModuleCount       int64  `json:"module_count"`
	AgentCount        int64  `json:"agent_count"`
	ActiveSchemaCount int64  `json:"active_schema_count"`
}

// GetProductID 从 Gin 上下文读取当前可信产品域 ID（0 表示无产品配置测试兼容模式）。
func GetProductID(c *gin.Context) uint {
	if c == nil {
		return 0
	}
	v, ok := c.Get(ginKeyProductID)
	if !ok {
		return 0
	}
	if pid, ok := v.(uint); ok {
		return pid
	}
	return 0
}

// SetProductID 将可信产品域 ID 写入 Gin 上下文。
func SetProductID(c *gin.Context, productID uint) {
	if c == nil {
		return
	}
	c.Set(ginKeyProductID, productID)
}

// resolveProductContext 解析并校验请求头/查询参数中的 product_id；失败时直接写入 HTTP 错误响应并中止请求。
func resolveProductContext(c *gin.Context) (uint, bool) {
	if models.DB == nil {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "数据库连接未就绪"})
		return 0, false
	}

	raw := strings.TrimSpace(c.GetHeader("X-Product-Id"))
	if raw == "" {
		raw = strings.TrimSpace(c.Query("product_id"))
	}

	if raw != "" {
		parsed, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || parsed == 0 {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
				"error": "产品 ID 格式无效，必须为正整数",
				"code":  ErrCodeInvalidProductID,
			})
			return 0, false
		}
		var prod models.PlatformArchElement
		findErr := models.DB.WithContext(c.Request.Context()).
			Where("id = ? AND type = ?", uint(parsed), models.ArchElemTypeProduct).
			First(&prod).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{
				"error": "指定的产品域不存在",
				"code":  ErrCodeProductNotFound,
			})
			return 0, false
		}
		if findErr != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
				"error": "校验产品上下文失败",
			})
			return 0, false
		}
		return prod.ID, true
	}

	var products []models.PlatformArchElement
	if err := models.DB.WithContext(c.Request.Context()).
		Select("id").
		Where("type = ?", models.ArchElemTypeProduct).
		Order("id ASC").
		Limit(2).
		Find(&products).Error; err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
			"error": "查询平台产品列表失败",
		})
		return 0, false
	}

	autoSelect := config.AppConfig.Arch.ShouldAutoSelectSingleProduct()
	switch len(products) {
	case 0:
		if autoSelect {
			return 0, true
		}
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
			"error": "缺少产品上下文，请通过 X-Product-Id 请求头或 product_id 查询参数指定",
			"code":  ErrCodeProductContextRequired,
		})
		return 0, false
	case 1:
		if autoSelect {
			return products[0].ID, true
		}
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
			"error": "缺少产品上下文，请通过 X-Product-Id 请求头或 product_id 查询参数指定",
			"code":  ErrCodeProductContextRequired,
		})
		return 0, false
	default:
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
			"error": "当前存在多个产品，请通过 X-Product-Id 请求头或 product_id 查询参数显式指定产品上下文",
			"code":  ErrCodeProductContextRequired,
		})
		return 0, false
	}
}

// ProductContextMiddleware 统一产品域上下文解析与校验中间件 (ADR-36 §3.2)。
func ProductContextMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		pid, ok := resolveProductContext(c)
		if !ok {
			return
		}
		SetProductID(c, pid)
		c.Next()
	}
}

// GetArchProducts 返回平台所有产品节点及关联统计摘要 GET /api/arch/products（免产品上下文）。
func GetArchProducts(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库连接未就绪"})
		return
	}
	ctx := c.Request.Context()

	var allElems []models.PlatformArchElement
	if err := models.DB.WithContext(ctx).
		Select("id, identifier, name_cn, name_en, type, parent_id, owner_id, description").
		Order("id ASC").
		Find(&allElems).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取平台架构产品列表失败"})
		return
	}

	elemByID := make(map[uint]models.PlatformArchElement, len(allElems))
	products := make([]models.PlatformArchElement, 0)
	for _, el := range allElems {
		elemByID[el.ID] = el
		if el.Type == models.ArchElemTypeProduct {
			products = append(products, el)
		}
	}

	resolveRootProduct := func(el models.PlatformArchElement) uint {
		cur := el
		for depth := 0; depth < 32; depth++ {
			if cur.Type == models.ArchElemTypeProduct {
				return cur.ID
			}
			if cur.ParentID == nil || *cur.ParentID == 0 {
				return 0
			}
			parent, ok := elemByID[*cur.ParentID]
			if !ok {
				return 0
			}
			cur = parent
		}
		return 0
	}

	subsystemCounts := make(map[uint]int64, len(products))
	moduleCounts := make(map[uint]int64, len(products))
	for _, el := range allElems {
		switch el.Type {
		case models.ArchElemTypeSubsystem:
			if pid := resolveRootProduct(el); pid > 0 {
				subsystemCounts[pid]++
			}
		case models.ArchElemTypeModule:
			if pid := resolveRootProduct(el); pid > 0 {
				moduleCounts[pid]++
			}
		}
	}

	type productCountRow struct {
		ProductID uint
		Cnt       int64
	}
	agentCounts := make(map[uint]int64, len(products))
	var agentRows []productCountRow
	if err := models.DB.WithContext(ctx).Model(&models.Agent{}).
		Select("product_id, COUNT(*) AS cnt").
		Where("product_id > 0").
		Group("product_id").
		Scan(&agentRows).Error; err == nil {
		for _, r := range agentRows {
			agentCounts[r.ProductID] = r.Cnt
		}
	}

	schemaCounts := make(map[uint]int64, len(products))
	var schemaRows []productCountRow
	if err := models.DB.WithContext(ctx).Model(&models.ProtoSchema{}).
		Select("product_id, COUNT(*) AS cnt").
		Where("product_id > 0 AND is_active = true").
		Group("product_id").
		Scan(&schemaRows).Error; err == nil {
		for _, r := range schemaRows {
			schemaCounts[r.ProductID] = r.Cnt
		}
	}

	items := make([]ArchProductItem, 0, len(products))
	for _, p := range products {
		items = append(items, ArchProductItem{
			ID:                p.ID,
			Identifier:        p.Identifier,
			Name:              p.DisplayName(),
			NameCn:            p.NameCn,
			NameEn:            p.NameEn,
			OwnerID:           p.OwnerID,
			Description:       p.Description,
			SubsystemCount:    subsystemCounts[p.ID],
			ModuleCount:       moduleCounts[p.ID],
			AgentCount:        agentCounts[p.ID],
			ActiveSchemaCount: schemaCounts[p.ID],
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"items":                      items,
		"total":                      len(items),
		"auto_select_single_product": config.AppConfig.Arch.ShouldAutoSelectSingleProduct(),
	})
}

// applyProductScope 为 C 类业务表查询统一附加 product_id = ? 过滤。
func applyProductScope(db *gorm.DB, productID uint) *gorm.DB {
	return db.Where("product_id = ?", productID)
}

// applyProcessProductScope 为 contract_processes 通过所属 contract_agents 附加产品域过滤。
func applyProcessProductScope(db *gorm.DB, productID uint) *gorm.DB {
	return db.Where("EXISTS (SELECT 1 FROM contract_agents a WHERE a.id = contract_processes.agent_id AND a.product_id = ?)", productID)
}

// validateModuleElementInProduct 校验指定模块元素存在于当前产品且未处于 DETACHED 状态。
func validateModuleElementInProduct(db *gorm.DB, productID uint, moduleID uint64) (*models.PlatformArchElement, *models.ArchProfile, error) {
	return topology.ResolveAndValidateModuleElement(db, productID, uint(moduleID))
}

// validateModuleElementsInProduct 批量校验一组模块元素全部属于当前产品且有效。
func validateModuleElementsInProduct(db *gorm.DB, productID uint, moduleIDs []uint64) error {
	for _, mid := range moduleIDs {
		if _, _, err := topology.ResolveAndValidateModuleElement(db, productID, uint(mid)); err != nil {
			return err
		}
	}
	return nil
}

// applyGitRepoProductScope 为 GitRepo 查询附加分产品过滤（product_id=0 时兼容 NULL 兜底供旧测试使用）。
func applyGitRepoProductScope(db *gorm.DB, productID uint) *gorm.DB {
	if productID == 0 {
		return db.Where("product_id IS NULL OR product_id = 0")
	}
	return db.Where("product_id = ?", productID)
}

// findAgentInProduct 按 Agent ID 与 product_id 查询，防止跨产品 IDOR 访问。
func findAgentInProduct(db *gorm.DB, productID uint, agentID uint64) (*models.Agent, error) {
	var agent models.Agent
	if err := db.Where("id = ? AND product_id = ?", agentID, productID).First(&agent).Error; err != nil {
		return nil, err
	}
	return &agent, nil
}

// findProcessInProduct 按 Process ID 与所属 Agent 的 product_id 查询，防止跨产品 IDOR 访问。
func findProcessInProduct(db *gorm.DB, productID uint, processID uint64) (*models.Process, error) {
	var proc models.Process
	if err := applyProcessProductScope(db, productID).Where("id = ?", processID).First(&proc).Error; err != nil {
		return nil, err
	}
	return &proc, nil
}

// findRecordingSessionInProduct 按 RecordingSession ID 与 product_id 查询，防止跨产品 IDOR 访问。
func findRecordingSessionInProduct(db *gorm.DB, productID uint, sessionID uint64) (*models.RecordingSession, error) {
	var sess models.RecordingSession
	if err := db.Where("id = ? AND product_id = ?", sessionID, productID).First(&sess).Error; err != nil {
		return nil, err
	}
	return &sess, nil
}

// findReplayTaskInProduct 按 ReplayTask ID 与 product_id 查询，防止跨产品 IDOR 访问。
func findReplayTaskInProduct(db *gorm.DB, productID uint, taskID uint64) (*models.ReplayTask, error) {
	var task models.ReplayTask
	if err := db.Where("id = ? AND product_id = ?", taskID, productID).First(&task).Error; err != nil {
		return nil, err
	}
	return &task, nil
}

// findGoldenSuiteInProduct 按 GoldenSuite ID 与 product_id 查询，防止跨产品 IDOR 访问。
func findGoldenSuiteInProduct(db *gorm.DB, productID uint, suiteID uint64) (*models.GoldenSuite, error) {
	var suite models.GoldenSuite
	if err := db.Where("id = ? AND product_id = ?", suiteID, productID).First(&suite).Error; err != nil {
		return nil, err
	}
	return &suite, nil
}
