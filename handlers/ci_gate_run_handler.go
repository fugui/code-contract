package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	commonAuth "code-common/backend/auth"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func getCurrentUserIDAndAdmin(c *gin.Context) (uint, bool) {
	uc := commonAuth.GetUserContext(c)
	if uc == nil {
		return 0, false
	}
	return uc.UserID, isCurrentUserAdmin(uc)
}

// ListCIGateRuns GET /api/ci-gate-runs (JWT)
// 查询运行态 CI 自动化门禁评估台账（SHARED 对全员可见，PRIVATE 拒绝流水仅对 Agent Owner 与管理员可见）
func ListCIGateRuns(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未初始化"})
		return
	}
	userID, isAdmin := getCurrentUserIDAndAdmin(c)
	page, pageSize := parsePagination(c)

	query := applyProductScope(models.DB.WithContext(c.Request.Context()).Model(&models.CIGateRun{}), GetProductID(c))
	if !isAdmin {
		query = query.Where("agent_scope <> ? OR agent_owner_id = ?", models.ScopePrivate, userID)
	}

	if status := strings.TrimSpace(c.Query("gate_status")); status != "" {
		query = query.Where("gate_status = ?", status)
	}
	if archProcStr := strings.TrimSpace(c.Query("arch_process_id")); archProcStr != "" {
		archProcID, err := strconv.ParseUint(archProcStr, 10, 64)
		if err != nil || archProcID == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "arch_process_id 参数非法"})
			return
		}
		query = query.Where("arch_process_id = ?", archProcID)
	}
	if agentStr := strings.TrimSpace(c.Query("env_agent_id")); agentStr != "" {
		agentID, err := strconv.ParseUint(agentStr, 10, 64)
		if err != nil || agentID == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "env_agent_id 参数非法"})
			return
		}
		query = query.Where("env_agent_id = ?", agentID)
	}
	if search := strings.TrimSpace(c.Query("search")); search != "" {
		like := "%" + strings.ToLower(search) + "%"
		query = query.Where(
			"LOWER(gate_run_no) LIKE ? OR LOWER(arch_process_name) LIKE ? OR LOWER(agent_name) LIKE ? OR LOWER(caller_repo) LIKE ? OR LOWER(caller_commit_sha) LIKE ? OR LOWER(reject_code) LIKE ?",
			like, like, like, like, like, like,
		)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询门禁流水总数失败: " + err.Error()})
		return
	}

	var items []models.CIGateRun
	offset := (page - 1) * pageSize
	if err := query.Order("created_at DESC, id DESC").Limit(pageSize).Offset(offset).Find(&items).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询门禁流水列表失败: " + err.Error()})
		return
	}
	if items == nil {
		items = []models.CIGateRun{}
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// GetCIGateRunDetail GET /api/ci-gate-runs/:id (JWT + Anti-IDOR)
func GetCIGateRunDetail(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未初始化"})
		return
	}
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "门禁流水 ID 非法"})
		return
	}

	var run models.CIGateRun
	if err := applyProductScope(models.DB.WithContext(c.Request.Context()), GetProductID(c)).First(&run, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "门禁评估流水不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询门禁评估流水失败"})
		return
	}

	userID, isAdmin := getCurrentUserIDAndAdmin(c)
	if run.AgentScope == models.ScopePrivate && !isAdmin && run.AgentOwnerID != userID {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权查看归属他人私有 (PRIVATE) 环境的门禁评估流水"})
		return
	}

	c.JSON(http.StatusOK, run)
}
