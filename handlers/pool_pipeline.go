package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	commonModels "code-common/backend/models"
	"code-contract/config"
	"code-contract/internal/server/gitclient"
	"code-contract/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var versionActions = map[string]string{
	"git-repos/sync-all": "COLLECT", "git-repos/batch-sync": "COLLECT", "git-repos/:id/sync": "COLLECT", "git-repos/:id/re-normalize": "COLLECT",
	"proto-governance/apply-and-renormalize": "COLLECT", "proto-governance/reconcile-pool": "RECONCILE",
	"proto-pipeline/run": "RUN", "proto-pipeline/publish": "PUBLISH",
	"proto-pipeline/publish-runs/:runId/approve-breaking": "APPROVE", "proto-pipeline/publish-runs/:runId/confirm": "CONFIRM", "proto-pipeline/publish-runs/:runId/cancel": "CANCEL",
}

// poolPipelineEndpoint 显式绑定版本流水线 POST 路由。正常请求由 poolScopeMiddleware 在解析资源版本后直接交 handlePoolPipeline 执行；
// 若在无数据库（如纯路由守卫单测）场景直达该处理器，安全返回 503。
func poolPipelineEndpoint(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if models.DB == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未初始化"})
			return
		}
		path := strings.TrimPrefix(c.FullPath(), "/api/")
		handlePoolPipeline(c, models.DB.WithContext(c.Request.Context()), GetProductID(c), 0, path, action)
	}
}

type poolPipelineRequest struct {
	gitclient.SyncAllRequest
	FromStage      string                         `json:"from_stage"`
	PublishMode    string                         `json:"publish_mode"`
	SyncJobID      uint64                         `json:"sync_job_id"`
	ReconcileRunID uint64                         `json:"pool_reconcile_run_id"`
	SourceRunID    uint64                         `json:"reconcile_run_id"`
	SchemaIDs      []uint64                       `json:"schema_ids"`
	BundleIDs      []uint64                       `json:"bundle_ids"`
	BundleID       uint64                         `json:"bundle_id"`
	Branch         string                         `json:"branch"`
	BreakingReason string                         `json:"breaking_reason"`
	Config         *gitclient.GovernanceConfigDoc `json:"config"`
}

func (p *poolPipelineRequest) source(db *gorm.DB, pid, vid uint) (uint, error) {
	if p.SourceRunID != 0 {
		if p.ReconcileRunID != 0 && p.ReconcileRunID != p.SourceRunID {
			return 0, models.ErrInvalidVersion
		}
		p.ReconcileRunID = p.SourceRunID
	}
	for _, ref := range []struct {
		model any
		id    uint64
	}{{&models.ProtoSyncJob{}, p.SyncJobID}, {&models.ProtoPoolReconcileRun{}, p.ReconcileRunID}} {
		if ref.id == 0 {
			continue
		}
		var row struct{ VersionID uint }
		if err := db.Model(ref.model).Select("version_id").Where("product_id=? AND id=?", pid, ref.id).Take(&row).Error; err != nil {
			return 0, err
		}
		if row.VersionID == 0 || vid != 0 && vid != row.VersionID {
			return 0, gorm.ErrRecordNotFound
		}
		vid = row.VersionID
	}
	return vid, nil
}

// 在 RBAC 及资源归属校验后接管所有版本流水线写入口，长任务不复用 HTTP 事务。
func handlePoolPipeline(c *gin.Context, db *gorm.DB, pid, vid uint, path, action string) {
	var p poolPipelineRequest
	if err := c.ShouldBindJSON(&p); err != nil && !errors.Is(err, io.EOF) {
		versionError(c, models.ErrInvalidVersion)
		return
	}
	if p.VersionID != 0 && vid != 0 && p.VersionID != vid {
		versionError(c, gorm.ErrRecordNotFound)
		return
	}
	if p.VersionID != 0 {
		vid = p.VersionID
	}
	vid, err := p.source(db, pid, vid)
	if err != nil {
		versionError(c, err)
		return
	}
	v, err := models.ResolveProductVersion(db, pid, vid, true)
	if err != nil {
		versionError(c, err)
		return
	}
	c.Set(poolVersionKey, v)
	p.ProductID = pid
	p.VersionID = v.ID
	p.OperatorID, p.TriggeredBy = currentOperatorName(c)
	if p.Branch != "" {
		c.JSON(400, gin.H{"error": "请在产品版本中设置分支或仓库覆写"})
		return
	}
	if p.BundleID != 0 {
		p.BundleIDs = append(p.BundleIDs, p.BundleID)
	}
	if len(p.BundleIDs) > 0 {
		var count int64
		q := db.Model(&models.GitProtoBundle{}).Where("version_id=? AND id IN ?", v.ID, p.BundleIDs)
		if id := c.Param("id"); id != "" {
			q = q.Where("git_repo_id=?", id)
		}
		if err := q.Count(&count).Error; err != nil {
			versionError(c, err)
			return
		}
		if count != int64(len(p.BundleIDs)) {
			versionError(c, gorm.ErrRecordNotFound)
			return
		}
	}
	if id := c.Param("id"); id != "" {
		n, _ := strconv.ParseUint(id, 10, 63)
		p.RepoIDs = []uint64{n}
	}
	if len(p.RepoIDs) > 0 && action == "COLLECT" {
		p.Scope = models.SyncJobScopeSelected
	}
	if path == "proto-governance/apply-and-renormalize" && p.Config != nil {
		err = models.WithPool(db, pid, v.ID, func(tx *gorm.DB) error {
			res := tx.Model(&models.ProductVersion{}).Where("id=? AND status=? AND config_revision=?", v.ID, models.VersionActive, v.ConfigRevision).Update("config_revision", gorm.Expr("config_revision+1"))
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return gitclient.ErrInputChanged
			}
			_, _, _, err := gitclient.SaveGovernanceConfigForProduct(c.Request.Context(), tx, pid, *p.Config, p.TriggeredBy)
			return err
		})
		if err != nil {
			versionError(c, err)
			return
		}
	}
	runID, _ := strconv.ParseUint(c.Param("runId"), 10, 63)
	if action == "APPROVE" {
		if len([]rune(strings.TrimSpace(p.BreakingReason))) < 8 {
			c.JSON(400, gin.H{"error": gitclient.ErrInvalidBreakingReason.Error()})
			return
		}
		var pub models.ProtoPublishRun
		if err = db.Where("version_id=?", v.ID).First(&pub, runID).Error; err != nil {
			versionError(c, err)
			return
		}
		var d gitclient.PublishRunDetails
		if err = json.Unmarshal(pub.DetailsJSON, &d); err != nil {
			versionError(c, err)
			return
		}
		var expected []uint64
		for _, item := range d.BreakingItems {
			expected = append(expected, item.SchemaID)
		}
		slices.Sort(expected)
		slices.Sort(p.SchemaIDs)
		if len(expected) == 0 || !slices.Equal(expected, p.SchemaIDs) {
			c.JSON(400, gin.H{"error": "须一次审批本次整池发布涉及的全部破坏性变更"})
			return
		}
	}
	req := gitclient.VersionRunRequest{
		SyncAllRequest: p.SyncAllRequest,
		Action:         action,
		FromStage:      strings.ToUpper(strings.TrimSpace(p.FromStage)),
		PublishMode:    p.PublishMode,
		SyncJobID:      p.SyncJobID,
		ReconcileRunID: p.ReconcileRunID,
		PublishRunID:   runID,
	}
	req.Progress = poolProgress(depsFromContext(c).SSEBroker(), pid, v.ID)
	async := !p.WaitSync && (action == "COLLECT" || action == "RUN" || action == "RECONCILE")
	res, err := submitPoolRun(c.Request.Context(), models.DB, config.AppConfig.Storage, req, async)
	if err != nil {
		if handlePipelineLockOrStaleError(c, err) {
			return
		}
		if errors.Is(err, gitclient.ErrCollectionIncomplete) {
			c.JSON(409, gin.H{"error": err.Error(), "code": "COLLECTION_INCOMPLETE", "result": res})
			return
		}
		versionError(c, err)
		return
	}
	code := http.StatusOK
	if async || action == "COLLECT" {
		code = http.StatusAccepted
	}
	var id uint64
	if res.Pipeline != nil {
		id = res.Pipeline.ID
	} else if res.Publish != nil {
		id = res.Publish.ID
	} else if res.Reconcile != nil {
		id = res.Reconcile.ID
	} else if res.Sync != nil {
		id = res.Sync.ID
	} else {
		id = runID
	}
	recordAudit(c, "contract_proto_pipeline:"+strings.ToLower(action), commonModels.AuditLevelP1, fmt.Sprintf("管理员 [%s] 操作版本 #%d 整池任务 #%d %s %s", p.TriggeredBy, v.ID, id, action, p.BreakingReason), "product_version", uint64(v.ID), v.VersionCode, nil, gin.H{"job_id": id, "version_id": v.ID, "product_id": pid})
	switch action {
	case "COLLECT":
		c.JSON(code, res.Sync)
	case "RUN":
		c.JSON(code, gin.H{"product_id": pid, "version_id": v.ID, "pipeline_run": res.Pipeline, "lock_holder": gitclient.GetActivePipelineLockHolder(pid, v.ID)})
	case "RECONCILE":
		c.JSON(code, gin.H{"product_id": pid, "version_id": v.ID, "run": res.Reconcile, "report": res.Reconcile.ReportJSON})
	case "CANCEL":
		c.JSON(code, gin.H{"product_id": pid, "version_id": v.ID, "run_id": runID})
	default:
		respondWithPublishRun(c, res.Publish)
	}
}

// 异步请求在真正获得池锁并创建首个任务后才返回。只向请求线程传递独立副本。
func submitPoolRun(ctx context.Context, db *gorm.DB, st config.StorageSection, req gitclient.VersionRunRequest, async bool) (*gitclient.VersionRunResult, error) {
	if !async {
		return gitclient.ExecuteVersionPipeline(ctx, db, st, req)
	}
	type response struct {
		result *gitclient.VersionRunResult
		err    error
	}
	ch := make(chan response, 1)
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		sent := false
		progress := req.Progress
		req.Progress = func(r gitclient.VersionRunResult) {
			if progress != nil {
				progress(r)
			}
			if sent || r.Sync == nil && r.Reconcile == nil && r.Publish == nil {
				return
			}
			var copy gitclient.VersionRunResult
			data, err := json.Marshal(r)
			if err == nil {
				err = json.Unmarshal(data, &copy)
			}
			sent = true
			ch <- response{&copy, err}
		}
		res, err := gitclient.ExecuteVersionPipeline(bg, db, st, req)
		if !sent {
			ch <- response{res, err}
		}
	}()
	select {
	case r := <-ch:
		return r.result, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// 将运行状态复制为独立的进度摘要。异步投递不持有数据库模型、错误明细或候选正文。
func poolProgress(b *SSEBroker, pid, vid uint) func(gitclient.VersionRunResult) {
	if b == nil {
		return nil
	}
	return func(r gitclient.VersionRunResult) {
		send := func(name string, data gin.H) {
			data["product_id"] = pid
			data["version_id"] = vid
			b.BroadcastEvent(SSEEvent{Event: name, ProductID: pid, VersionID: vid, Data: data})
		}
		if j := r.Sync; j != nil {
			send("proto_sync_job.progress", gin.H{"job_id": j.ID, "scope": j.Scope, "cache_policy": j.CachePolicy, "status": j.Status, "total_repos": j.TotalRepos, "processed_repos": j.ProcessedRepos, "has_proto_count": j.HasProtoCount, "no_proto_count": j.NoProtoCount, "no_cache_count": j.NoCacheCount, "failed_count": j.FailedCount, "started_at": j.StartedAt, "finished_at": j.FinishedAt})
		}
		if v := r.Reconcile; v != nil {
			msg := "正在执行全池依赖收敛..."
			if v.Status == models.PoolReconcileStatusCompleted {
				msg = fmt.Sprintf("全池依赖收敛完成（闭包 %d 文件，自愈 %d，隔离 %d）", v.ClosureFileCount, v.AutoFixCount, v.QuarantinedCount)
				if v.ErrorMessage != "" {
					msg = v.ErrorMessage
				}
			} else if v.Status == models.PoolReconcileStatusFailed {
				msg = v.ErrorMessage
				if msg == "" {
					msg = "全池依赖收敛失败"
				}
			}
			send("proto_pool_reconcile.progress", gin.H{
				"run_id":            v.ID,
				"status":            v.Status,
				"stage":             "RECONCILE",
				"message":           msg,
				"error_message":     v.ErrorMessage,
				"service_count":     v.ServiceCount,
				"closure_count":     v.ClosureFileCount,
				"auto_fix_count":    v.AutoFixCount,
				"conflict_count":    v.ConflictCount,
				"quarantined_count": v.QuarantinedCount,
			})
		}
		if v := r.Publish; v != nil {
			msg := fmt.Sprintf("正在编译发布契约包（共 %d 个）...", v.TotalBundles)
			switch v.Status {
			case models.PublishRunStatusCompleted:
				msg = fmt.Sprintf("发布完成：更新 %d 个，无变更 %d 个", v.PublishedCount, v.SkippedCount)
				if v.FailedCount > 0 {
					msg += fmt.Sprintf("，跳过失败 %d 个", v.FailedCount)
				}
			case models.PublishRunStatusPreviewReady:
				msg = fmt.Sprintf("预览预编译完成：共 %d 个契约包待确认生效", v.TotalBundles)
			case models.PublishRunStatusPartialBlocked:
				msg = fmt.Sprintf("存在 %d 个待审破坏性变更契约包", v.BreakingBlockedCount)
			case models.PublishRunStatusFailed, models.PublishRunStatusRejectedStale:
				msg = v.ErrorMessage
				if msg == "" {
					msg = "拓扑编译发布失败"
				}
			}
			send("proto_publish.progress", gin.H{
				"run_id":                 v.ID,
				"status":                 v.Status,
				"stage":                  "PUBLISH",
				"message":                msg,
				"error_message":          v.ErrorMessage,
				"total_bundles":          v.TotalBundles,
				"processed_bundles":      v.PublishedCount + v.SkippedCount,
				"published_count":        v.PublishedCount,
				"skipped_count":          v.SkippedCount,
				"breaking_blocked_count": v.BreakingBlockedCount,
				"failed_count":           v.FailedCount,
			})
		}
		if p := r.Pipeline; p != nil {
			msg := "流水线执行中..."
			switch p.Status {
			case models.PipelineRunStatusRunning:
				switch p.CurrentStage {
				case models.PipelineStageCollectNormalize:
					msg = "阶段 ①/② 正在拉取并清洗代码仓..."
				case models.PipelineStageReconcile:
					msg = "阶段 ③ 正在执行全池依赖收敛与自愈..."
				case models.PipelineStagePublish:
					msg = "阶段 ④ 正在执行单仓拓扑编译与发布..."
				}
			case models.PipelineRunStatusCompleted:
				if p.ErrorMessage != "" {
					msg = "流水线执行完成（部分异常已跳过）：" + p.ErrorMessage
				} else {
					msg = "四阶段契约流水线执行完成"
				}
			case models.PipelineRunStatusPartialBlocked:
				msg = "流水线执行完成，存在待审核破坏性变更"
				if p.ErrorMessage != "" {
					msg += "（" + p.ErrorMessage + "）"
				}
			case models.PipelineRunStatusFailed:
				msg = p.ErrorMessage
				if msg == "" {
					msg = "流水线执行失败"
				}
			}
			data := gin.H{
				"pipeline_run_id": p.ID,
				"from_stage":      p.FromStage,
				"current_stage":   p.CurrentStage,
				"status":          p.Status,
				"trigger_source":  p.TriggerSource,
				"message":         msg,
				"error_message":   p.ErrorMessage,
				"started_at":      p.StartedAt,
				"finished_at":     p.FinishedAt,
			}
			if p.SyncJobID != nil {
				data["sync_job_id"] = *p.SyncJobID
			}
			if p.ReconcileRunID != nil {
				data["reconcile_run_id"] = *p.ReconcileRunID
			}
			if p.PublishRunID != nil {
				data["publish_run_id"] = *p.PublishRunID
			}
			send("proto_pipeline.progress", data)
		}
	}
}
