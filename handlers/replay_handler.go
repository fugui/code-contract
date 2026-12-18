package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/diff"
	"code-contract/internal/server/hub"
	"code-contract/internal/server/recorder"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var (
	globalReplayScheduler   *diff.ReplayScheduler
	globalReplaySchedulerMu sync.RWMutex
)

// InitGlobalReplayScheduler 初始化全局重放调度器
func InitGlobalReplayScheduler(s *diff.ReplayScheduler) {
	globalReplaySchedulerMu.Lock()
	defer globalReplaySchedulerMu.Unlock()
	globalReplayScheduler = s
}

// GetGlobalReplayScheduler 获取全局重放调度器
func GetGlobalReplayScheduler() *diff.ReplayScheduler {
	globalReplaySchedulerMu.RLock()
	defer globalReplaySchedulerMu.RUnlock()
	return globalReplayScheduler
}

// ResetGlobalReplayScheduler 重置全局重放调度器
func ResetGlobalReplayScheduler(s *diff.ReplayScheduler) {
	globalReplaySchedulerMu.Lock()
	defer globalReplaySchedulerMu.Unlock()
	globalReplayScheduler = s
}

// ListReplayTasks 分页检索重放任务 (GET /api/replay-tasks)
func ListReplayTasks(c *gin.Context) {
	sched := GetGlobalReplayScheduler()
	if sched == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "重放调度器未就绪"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	var query diff.ReplayTaskListQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的查询参数: " + err.Error()})
		return
	}
	query.ProductID = GetProductID(c)

	items, total, err := sched.ListTasks(c.Request.Context(), query, userID, isAdmin)
	if err != nil {
		if strings.Contains(err.Error(), "400") {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询重放任务失败: " + err.Error()})
		return
	}
	if items == nil {
		items = make([]models.ReplayTask, 0)
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     total,
		"page":      query.Page,
		"page_size": query.PageSize,
	})
}

// GetReplayTask 获取单条重放任务详情 (GET /api/replay-tasks/:id)
func GetReplayTask(c *gin.Context) {
	sched := GetGlobalReplayScheduler()
	if sched == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "重放调度器未就绪"})
		return
	}

	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的任务 ID"})
		return
	}
	if models.DB != nil {
		if _, findErr := findReplayTaskInProduct(models.DB, GetProductID(c), id); findErr != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": diff.ErrTaskNotFound.Error()})
			return
		}
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	task, err := sched.GetTask(c.Request.Context(), id, userID, isAdmin)
	if err != nil {
		if strings.Contains(err.Error(), "403") {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, diff.ErrTaskNotFound) || strings.Contains(err.Error(), "404") {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, task)
}

func replayVersionError(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, diff.ErrReplayContract):
		c.JSON(409, gin.H{"code": "REPLAY_CONTRACT_INCOMPATIBLE", "error": err.Error()})
	case errors.Is(err, models.ErrVersionConflict):
		c.JSON(409, gin.H{"code": "VERSION_CONFLICT", "error": err.Error()})
	case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, models.ErrInvalidVersion):
		versionError(c, err)
	default:
		return false
	}
	return true
}

// CreateReplayTask 创建并下发重放任务 (POST /api/replay-tasks)
func CreateReplayTask(c *gin.Context) {
	sched := GetGlobalReplayScheduler()
	if sched == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "重放调度器未就绪"})
		return
	}

	var req diff.CreateReplayTaskReq
	vid, versionErr := requestVersion(c)
	if versionErr != nil {
		versionError(c, versionErr)
		return
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数校验失败: " + err.Error()})
		return
	}
	productID := GetProductID(c)
	if vid != 0 {
		req.VersionID = vid
	}
	req.ProductID = productID
	if models.DB != nil {
		if req.SessionID > 0 {
			if _, findErr := findRecordingSessionInProduct(models.DB, productID, req.SessionID); findErr != nil {
				c.JSON(http.StatusNotFound, gin.H{"error": "源录制批次不存在或不属于当前产品"})
				return
			}
		}
		if req.TargetProcessID > 0 {
			if _, findErr := findProcessInProduct(models.DB, productID, req.TargetProcessID); findErr != nil {
				c.JSON(http.StatusNotFound, gin.H{"error": "目标被测进程不存在或不属于当前产品"})
				return
			}
		}
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	userName := ""
	if uc != nil {
		userID = uc.UserID
		userName = uc.Username
	}

	task, err := sched.CreateAndExecuteTask(c.Request.Context(), req, userID, isAdmin)
	var leaseConflict *hub.LeaseConflictError
	if errors.As(err, &leaseConflict) {
		c.JSON(409, gin.H{"error": "目标环境已占用，请改选或重试"})
		return
	}
	if err != nil {
		var evErr *diff.EventInjectionValidationError
		if errors.As(err, &evErr) {
			c.JSON(evErr.HTTPStatus, evErr)
			return
		}
		if replayVersionError(c, err) {
			return
		}

		var csgConflict *diff.CSGConflictError
		if errors.As(err, &csgConflict) {
			payload := gin.H{"code": csgConflict.Code, "error": csgConflict.Message}
			if len(csgConflict.Candidates) > 0 {
				payload["candidates"] = csgConflict.Candidates
			}
			if csgConflict.SandboxReport != nil {
				payload["csg_sandbox_report"] = csgConflict.SandboxReport
			}
			c.JSON(http.StatusConflict, payload)
			return
		}
		var csgMesh *diff.CSGMeshUnsupportedError
		if errors.As(err, &csgMesh) {
			payload := gin.H{"code": csgMesh.Code, "error": csgMesh.Message}
			if csgMesh.SandboxReport != nil {
				payload["csg_sandbox_report"] = csgMesh.SandboxReport
			}
			c.JSON(http.StatusUnprocessableEntity, payload)
			return
		}
		var csgNotPub *diff.CSGNotPublishedError
		if errors.As(err, &csgNotPub) {
			payload := gin.H{"code": csgNotPub.Code, "error": csgNotPub.Message}
			if csgNotPub.SandboxReport != nil {
				payload["csg_sandbox_report"] = csgNotPub.SandboxReport
			}
			c.JSON(http.StatusNotFound, payload)
			return
		}
		if strings.Contains(err.Error(), "403") {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		if strings.Contains(err.Error(), "404") {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if strings.Contains(err.Error(), "409") {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, diff.ErrRecordNotReplay) || strings.Contains(err.Error(), "400") {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(
		c,
		"execute_replay",
		commonModels.AuditLevelP2,
		fmt.Sprintf("用户 %s 创建并执行重放任务: %s", userName, task.Name),
		"REPLAY_TASK",
		task.ID,
		task.Name,
		nil,
		task,
	)

	c.JSON(http.StatusCreated, task)
}

// CancelReplayTask 取消正在执行的重放任务 (POST /api/replay-tasks/:id/cancel)
func CancelReplayTask(c *gin.Context) {
	sched := GetGlobalReplayScheduler()
	if sched == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "重放调度器未就绪"})
		return
	}

	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的任务 ID"})
		return
	}
	if models.DB != nil {
		if _, findErr := findReplayTaskInProduct(models.DB, GetProductID(c), id); findErr != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": diff.ErrTaskNotFound.Error()})
			return
		}
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	task, err := sched.CancelTask(c.Request.Context(), id, userID, isAdmin)
	if err != nil {
		if strings.Contains(err.Error(), "403") {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, diff.ErrTaskNotFound) || strings.Contains(err.Error(), "404") {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, diff.ErrTaskAlreadyDone) || strings.Contains(err.Error(), "409") {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(
		c,
		"cancel_replay",
		commonModels.AuditLevelP1,
		fmt.Sprintf("取消重放任务: %s", task.Name),
		"REPLAY_TASK",
		task.ID,
		task.Name,
		nil,
		task,
	)

	c.JSON(http.StatusOK, task)
}

// ListReplayItems 分页检索重放条目 (GET /api/replay-tasks/:id/items)
func ListReplayItems(c *gin.Context) {
	sched := GetGlobalReplayScheduler()
	if sched == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "重放调度器未就绪"})
		return
	}

	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的任务 ID"})
		return
	}
	if models.DB != nil {
		if _, findErr := findReplayTaskInProduct(models.DB, GetProductID(c), id); findErr != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": diff.ErrTaskNotFound.Error()})
			return
		}
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	var query diff.ReplayItemListQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的查询参数: " + err.Error()})
		return
	}

	items, total, err := sched.ListItems(c.Request.Context(), id, query, userID, isAdmin)
	if err != nil {
		if strings.Contains(err.Error(), "403") {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, diff.ErrTaskNotFound) || strings.Contains(err.Error(), "404") {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if items == nil {
		items = make([]models.ReplayItem, 0)
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     total,
		"page":      query.Page,
		"page_size": query.PageSize,
	})
}

// ReplayItemDetailResponse 重放明细四段解剖响应结构
type ReplayItemDetailResponse struct {
	Item               *models.ReplayItem            `json:"item"`
	BaselineRspAnatomy *recorder.FrameSideAnatomyDTO `json:"baseline_rsp_anatomy,omitempty"`
	ActualRspAnatomy   *recorder.FrameSideAnatomyDTO `json:"actual_rsp_anatomy,omitempty"`
}

// GetReplayItemDetail 查询单条重放结果的基线与实际报文四段解剖 (GET /api/replay-tasks/:id/items/:itemId)
func GetReplayItemDetail(c *gin.Context) {
	sched := GetGlobalReplayScheduler()
	if sched == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "重放调度器未就绪"})
		return
	}

	taskID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的任务 ID"})
		return
	}

	itemID, err := strconv.ParseUint(c.Param("itemId"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的条目 ID"})
		return
	}
	productID := GetProductID(c)
	var task *models.ReplayTask
	if models.DB != nil {
		var findErr error
		task, findErr = findReplayTaskInProduct(models.DB, productID, taskID)
		if findErr != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": diff.ErrTaskNotFound.Error()})
			return
		}
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	item, err := sched.GetItem(c.Request.Context(), taskID, itemID, userID, isAdmin, productID)
	if err != nil {
		if strings.Contains(err.Error(), "403") {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		if strings.Contains(err.Error(), "404") {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	resp := ReplayItemDetailResponse{
		Item: item,
	}

	// 历史报告展示任务已保存的解码结果。当前默认版本不能解释其他池的历史响应。
	dec := GlobalDecoderRegistry
	if task != nil && task.VersionID != 0 {
		dec = nil
	}
	db := models.DB
	if db != nil {
		var baseRsp []byte
		var segCount int = 1
		var isTruncated, isReplayable bool = false, true

		if item.RecordID != nil {
			var baseRec models.RpcRecord
			if err := db.WithContext(c.Request.Context()).Where("id = ? AND product_id=?", *item.RecordID, productID).First(&baseRec).Error; err == nil {
				baseRsp = baseRec.RawRspPacket
				segCount = baseRec.RspSegCount
				isTruncated = baseRec.IsTruncated
				isReplayable = baseRec.IsReplayable
			}
		} else if item.SuiteItemID != nil {
			var suiteItem models.GoldenSuiteItem
			if err := db.WithContext(c.Request.Context()).Where("id = ? AND suite_id IN (?)", *item.SuiteItemID, db.Model(&models.GoldenSuite{}).Select("id").Where("product_id=?", productID)).First(&suiteItem).Error; err == nil {
				baseRsp = suiteItem.RawRspPacket
				segCount = suiteItem.RspSegCount
				isTruncated = false
				isReplayable = true
			}
		}

		if len(baseRsp) > 0 {
			if segCount <= 0 {
				segCount = 1
			}
			baseAnatomy, bErr := recorder.BuildSingleFrameSideForProduct(productID, baseRsp, isTruncated, isReplayable, true, segCount, dec)
			if bErr == nil {
				resp.BaselineRspAnatomy = baseAnatomy
			}
		}
	}

	if len(item.RawActualPacket) > 0 {
		actAnatomy, aErr := recorder.BuildSingleFrameSideForProduct(productID, item.RawActualPacket, false, false, true, 1, dec)
		if aErr == nil {
			if dec == nil && len(item.ActualPayload) > 0 {
				if err := json.Unmarshal(item.ActualPayload, &actAnatomy.Payload.DecodedJSON); err == nil && actAnatomy.Payload.DecodedJSON != nil {
					actAnatomy.Payload.DecodeStatus = decoder.DecodeStatusDecodedJSON
				}
			}
			resp.ActualRspAnatomy = actAnatomy
		}
	}

	c.JSON(http.StatusOK, resp)
}

// RediffReplayTask 离线重算双层回归 Diff (POST /api/replay-tasks/:id/rediff)
func RediffReplayTask(c *gin.Context) {
	sched := GetGlobalReplayScheduler()
	if sched == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "重放调度器未就绪"})
		return
	}

	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的任务 ID"})
		return
	}

	var req struct {
		ExtraIgnorePaths []string `json:"extra_ignore_paths"`
	}
	vid, versionErr := requestVersion(c)
	if versionErr != nil {
		versionError(c, versionErr)
		return
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数解析失败: " + err.Error()})
		return
	}
	if models.DB != nil {
		if _, findErr := findReplayTaskInProduct(models.DB, GetProductID(c), id); findErr != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": diff.ErrTaskNotFound.Error()})
			return
		}
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	task, err := sched.RediffVersion(c.Request.Context(), id, req.ExtraIgnorePaths, userID, isAdmin, GetProductID(c), vid)
	if err != nil {
		if replayVersionError(c, err) {
			return
		}

		if strings.Contains(err.Error(), "403") {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, diff.ErrTaskNotFound) || strings.Contains(err.Error(), "404") {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(
		c,
		"execute_replay",
		commonModels.AuditLevelP2,
		fmt.Sprintf("离线重算重放任务双层 Diff: %s", task.Name),
		"REPLAY_TASK",
		task.ID,
		task.Name,
		nil,
		task,
	)

	c.JSON(http.StatusOK, task)
}

// PreflightReplayTask 回放前精准风险预检 (GET /api/replay-tasks/preflight)
func PreflightReplayTask(c *gin.Context) {
	sched := GetGlobalReplayScheduler()
	if sched == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "重放调度器未就绪"})
		return
	}

	sessionIDStr := strings.TrimSpace(c.Query("session_id"))
	if sessionIDStr == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "session_id 不能为空"})
		return
	}
	sessionID, err := strconv.ParseUint(sessionIDStr, 10, 64)
	if err != nil || sessionID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 session_id"})
		return
	}
	var sourceProcID, targetProcID uint64
	if raw := strings.TrimSpace(c.Query("source_process_id")); raw != "" {
		sourceProcID, _ = strconv.ParseUint(raw, 10, 64)
	}
	if raw := strings.TrimSpace(c.Query("target_process_id")); raw != "" {
		targetProcID, _ = strconv.ParseUint(raw, 10, 64)
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	resp, err := sched.PreflightSessionReplay(c.Request.Context(), uint64(GetProductID(c)), sessionID, sourceProcID, targetProcID, userID, isAdmin)
	if err != nil {
		if strings.Contains(err.Error(), "403") {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		if strings.Contains(err.Error(), "404") {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, resp)
}
