package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"code-contract/config"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/gitclient"
	"code-contract/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (d *ServerDeps) configureScheduledProgress(s *gitclient.SyncScheduler) {
	s.SetVersionProgress(func(pid, vid uint) func(gitclient.VersionRunResult) {
		return poolProgress(d.SSEBroker(), pid, vid)
	})
}

// Webhook 密钥归属签名仓所在产品。同一平台仓在其他产品的密钥不授予本产品读取权。
func webhookTargets(c *gin.Context, repo *models.GitRepo, kind, name string, gate bool) ([]gitclient.VersionTarget, bool) {
	if repo.ProductID == nil || *repo.ProductID == 0 || repo.VersionID == 0 {
		versionError(c, gorm.ErrRecordNotFound)
		return nil, false
	}
	targets, err := gitclient.MatchVersionRefs(c.Request.Context(), models.DB, *repo.ProductID, repo.PlatformRepoID, kind, name, gate)
	if err != nil {
		versionError(c, err)
		return nil, false
	}
	if len(targets) == 0 {
		c.JSON(http.StatusAccepted, gin.H{"status": "NO_MATCH", "summary": "NO_MATCH", "pools": targets})
		return nil, false
	}
	return targets, true
}

func scheduleTargets(c *gin.Context, targets []gitclient.VersionTarget, source string) error {
	deps := depsFromContext(c)
	reg, _ := deps.DecoderRegistry()
	sched := deps.EnsureSyncScheduler(models.DB, reg, deps.SSEBroker())
	delay := 250 * time.Millisecond
	if source == models.PipelineTriggerMRMerge && config.AppConfig.ProtoPipeline.MRMergeDebounceSec > 0 {
		delay = time.Duration(config.AppConfig.ProtoPipeline.MRMergeDebounceSec) * time.Second
	}
	var errs []error
	for _, t := range targets {
		if !strings.EqualFold(c.Query("sync"), "true") {
			sched.EnqueueVersion(t, source, delay)
			continue
		}
		err := sched.RunVersionTarget(c.Request.Context(), t, source)
		if errors.Is(err, gitclient.ErrPipelineLocked) || errors.Is(err, gitclient.ErrInputChanged) {
			sched.EnqueueVersion(t, source, time.Second)
		} else if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func handleVersionPush(c *gin.Context, repo *models.GitRepo, raw []byte) {
	var payload struct {
		Branch string `json:"branch"`
		Ref    string `json:"ref"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		versionError(c, models.ErrInvalidVersion)
		return
	}
	kind, name := models.RefBranch, payload.Branch
	switch {
	case strings.HasPrefix(payload.Ref, "refs/heads/"):
		name = strings.TrimPrefix(payload.Ref, "refs/heads/")
	case strings.HasPrefix(payload.Ref, "refs/tags/"):
		name = strings.TrimPrefix(payload.Ref, "refs/tags/")
		kind = models.RefTag
	case payload.Ref != "":
		versionError(c, models.ErrInvalidVersion)
		return
	}
	if payload.Branch != "" && (kind != models.RefBranch || payload.Branch != name) {
		versionError(c, models.ErrInvalidVersion)
		return
	}
	targets, ok := webhookTargets(c, repo, kind, name, false)
	if !ok {
		return
	}
	if err := scheduleTargets(c, targets, "push"); err != nil {
		versionError(c, err)
		return
	}
	c.JSON(202, gin.H{"status": "accepted", "pools": targets, "ref_type": kind, "ref": name})
}

func (p *unifiedMRWebhook) input(repo *models.GitRepo, b *models.GitProtoBundle) gitclient.MRExecuteInput {
	return gitclient.MRExecuteInput{Repo: repo, Bundle: b, MRIID: p.MRIID, EventPhase: p.EventPhase, MRTitle: p.MRTitle, MRURL: p.MRURL, SourceBranch: p.SourceBranch, TargetBranch: p.TargetBranch, HeadCommitSHA: p.HeadCommitSHA, TargetHeadSHA: p.TargetHeadSHA, AuthorUsername: p.AuthorUsername, AuthorEmail: p.AuthorEmail, PatchFiles: p.PatchFiles}
}

type mrPoolResult struct {
	gitclient.VersionTarget
	Status   string   `json:"status"`
	CheckIDs []uint64 `json:"check_run_ids"`
}

func mrSummary(a, b string) string {
	rank := map[string]int{"NO_MATCH": 0, "SKIPPED": 1, "PASSED": 2, "OVERRIDDEN": 3, "WARN": 4, "PENDING": 5, "RUNNING": 5, "FAILED": 6, "ERROR": 7}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

func withMRPool(ctx context.Context, db *gorm.DB, target gitclient.VersionTarget, fn func(*gorm.DB) error) error {
	return models.WithPool(db.WithContext(ctx), target.ProductID, target.VersionID, func(tx *gorm.DB) error {
		var v models.ProductVersion
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id,status").First(&v, target.VersionID).Error; err != nil {
			return err
		}
		if v.Status != models.VersionActive {
			return models.ErrVersionConflict
		}
		return fn(tx)
	})
}

// 异步执行在登记事务提交后重新进入原池，不能把请求事务交给后台任务。
func executeMRAsync(db *gorm.DB, t gitclient.VersionTarget, id uint64, p *unifiedMRWebhook, reg *decoder.Registry, broker *SSEBroker) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	err := withMRPool(ctx, db, t, func(tx *gorm.DB) error {
		_, err := gitclient.NewMRGateRunner(tx, reg, broker).ExecuteCheckRun(ctx, id, p.PatchFiles, false)
		return err
	})
	if err != nil {
		e := db.Model(&models.MRCheckRun{}).Where("id=? AND version_id=? AND status='PENDING'", id, t.VersionID).Updates(map[string]any{"status": "FAILED", "compile_error_text": "异步检查中断，请重跑", "completed_at": time.Now()}).Error
		log.Printf("MR 检查 #%d 失败 %v", id, errors.Join(err, e))
	}
}

func handleVersionMR(c *gin.Context, source *models.GitRepo, p *unifiedMRWebhook, reg *decoder.Registry) {
	targets, ok := webhookTargets(c, source, models.RefBranch, p.TargetBranch, p.EventPhase == models.MREventPhaseGate)
	if !ok {
		return
	}
	if strings.TrimSpace(p.HeadCommitSHA) == "" {
		c.JSON(400, gin.H{"error": "缺少 MR 提交标识"})
		return
	}
	if _, err := gitclient.FilterAffectedBundles([]models.GitProtoBundle{{SubdirPath: "."}}, p.PatchFiles); err != nil {
		c.JSON(400, gin.H{"code": "PATH_TRAVERSAL_DENIED", "error": err.Error()})
		return
	}
	db := models.DB
	ctx := c.Request.Context()
	broker := depsFromContext(c).SSEBroker()
	pools := []mrPoolResult{}
	runs := []MRCheckRunDTO{}
	ids := []uint64{}
	async := strings.EqualFold(c.Query("async"), "true")
	dedup := true
	summary := "NO_MATCH"
	for _, target := range targets {
		result := mrPoolResult{VersionTarget: target, Status: "SKIPPED", CheckIDs: []uint64{}}
		var queued []uint64
		var checked []MRCheckRunDTO
		err := withMRPool(ctx, db, target, func(tx *gorm.DB) error {
			if target.RepoID == 0 {
				return nil
			}
			var repo models.GitRepo
			if err := tx.Where("id=? AND platform_repo_id=? AND sync_enabled", target.RepoID, target.PlatformRepoID).First(&repo).Error; err != nil {
				return err
			}
			var bundles []models.GitProtoBundle
			if err := tx.Where("git_repo_id=?", repo.ID).Order("id").Find(&bundles).Error; err != nil {
				return err
			}
			matched, err := gitclient.FilterAffectedBundles(bundles, p.PatchFiles)
			if err != nil {
				return err
			}
			runner := gitclient.NewMRGateRunner(tx, reg, broker)
			for _, b := range matched {
				run, exists, err := runner.CreateOrGetCheckRun(ctx, p.input(&repo, &b))
				if err != nil {
					return err
				}
				if !exists {
					dedup = false
					if async {
						queued = append(queued, run.ID)
					} else {
						run, err = runner.ExecuteCheckRun(ctx, run.ID, p.PatchFiles, false)
						if err != nil {
							return err
						}
					}
				}
				result.Status = mrSummary(result.Status, run.Status)
				result.CheckIDs = append(result.CheckIDs, run.ID)
				checked = append(checked, toMRCheckRunDTO(tx, *run, &repo, &b))
			}
			return nil
		})
		if err != nil {
			log.Printf("MR !%d 版本 #%d 检查失败 %v", p.MRIID, target.VersionID, err)
			result.Status = "ERROR"
			result.CheckIDs = []uint64{}
		} else {
			ids = append(ids, result.CheckIDs...)
			runs = append(runs, checked...)
			for _, id := range queued {
				go executeMRAsync(db, target, id, p, reg, broker)
			}
		}
		pools = append(pools, result)
		summary = mrSummary(summary, result.Status)
	}
	// 合入只唤醒整池流水线。不能把 Webhook 的补丁树直接发布为有效契约。
	if p.EventPhase == models.MREventPhaseMainMerge {
		if err := scheduleTargets(c, targets, models.PipelineTriggerMRMerge); err != nil {
			versionError(c, fmt.Errorf("合入调度失败: %w", err))
			return
		}
	}
	status := 202
	if summary == "ERROR" {
		status = 500
	}
	c.JSON(status, gin.H{"status": "accepted", "summary": summary, "event_phase": p.EventPhase, "pools": pools, "runs": runs, "deduplicated": len(ids) > 0 && dedup, "check_run_ids": ids})
}
