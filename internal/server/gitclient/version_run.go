package gitclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"code-contract/config"
	"code-contract/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type VersionRunRequest struct {
	SyncAllRequest
	Action, FromStage, TriggerSource, PublishMode string
	SyncJobID, ReconcileRunID, PublishRunID       uint64
	Progress                                      func(VersionRunResult)
	automatic                                     bool
}
type VersionRunResult struct {
	Sync      *models.ProtoSyncJob          `json:"sync_job,omitempty"`
	Reconcile *models.ProtoPoolReconcileRun `json:"reconcile_run,omitempty"`
	Publish   *models.ProtoPublishRun       `json:"publish_run,omitempty"`
	Pipeline  *models.ProtoPipelineRun      `json:"pipeline_run,omitempty"`
}
type versionRun struct {
	req       VersionRunRequest
	db        *gorm.DB
	st        config.StorageSection
	row       models.ContractCandidate
	input     *candidateInput
	manifest  *VersionManifest
	result    *VersionRunResult
	committed bool
	warnMu    sync.Mutex
	warnings  []string
}

func (x *versionRun) warn(msg string) {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		return
	}
	x.warnMu.Lock()
	defer x.warnMu.Unlock()
	if !slices.Contains(x.warnings, trimmed) {
		x.warnings = append(x.warnings, trimmed)
	}
}

func (x *versionRun) warningSummary() string {
	x.warnMu.Lock()
	defer x.warnMu.Unlock()
	if len(x.warnings) == 0 {
		return ""
	}
	return strings.Join(x.warnings, "；")
}

func (x *versionRun) matches(m *VersionManifest) bool {
	return m.VersionID == x.manifest.VersionID && m.ProductID == x.manifest.ProductID && m.InputFingerprint == x.manifest.InputFingerprint && m.ConfigRevision == x.manifest.ConfigRevision && m.Baseline == x.manifest.Baseline
}

func (x *versionRun) locked(fn func(*gorm.DB) error) error {
	return models.WithPool(x.db, x.req.ProductID, x.req.VersionID, func(tx *gorm.DB) error {
		var v models.ProductVersion
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&v, x.req.VersionID).Error; err != nil {
			return err
		}
		if v.Status != models.VersionActive || v.ConfigRevision != x.manifest.ConfigRevision || v.ActiveFingerprint != x.manifest.Baseline {
			return ErrInputChanged
		}
		return fn(tx)
	})
}

func (x *versionRun) progress(stage string) error {
	r := x.result
	var id uint64
	if r.Sync != nil {
		id = r.Sync.ID
	}
	if r.Reconcile != nil {
		id = r.Reconcile.ID
	}
	if r.Publish != nil {
		id = r.Publish.ID
	}
	if p := r.Pipeline; p != nil {
		id = p.ID
		p.CurrentStage = stage
		if x.row.SyncJobID != 0 {
			p.SyncJobID = &x.row.SyncJobID
		}
		if x.row.ReconcileRunID != 0 {
			p.ReconcileRunID = &x.row.ReconcileRunID
		}
		if x.row.PublishRunID != 0 {
			p.PublishRunID = &x.row.PublishRunID
		}
		if err := x.db.Save(p).Error; err != nil {
			return err
		}
	}
	SetActivePipelineLockJobID(id, x.req.ProductID, x.req.VersionID)
	if x.req.Progress != nil {
		x.req.Progress(*r)
	}
	return nil
}

func (x *versionRun) finish(err error) error {
	// 请求取消后仍需关闭自己的任务，不能清除已替换的其他候选。
	db := x.db.WithContext(context.Background())
	now := time.Now().UTC()
	r := x.result
	var cleanup error
	if err != nil && !x.committed {
		if x.row.SyncJobID != 0 {
			cleanup = db.Delete(&models.ContractCandidate{}, "version_id=? AND sync_job_id=?", x.req.VersionID, x.row.SyncJobID).Error
		}
		if j := r.Sync; j != nil && j.Status == models.SyncJobStatusRunning {
			j.Status = models.SyncJobStatusFailed
			j.FinishedAt = &now
			cleanup = errors.Join(cleanup, db.Save(j).Error)
		}
		if a := r.Reconcile; a != nil && a.Status == models.PoolReconcileStatusRunning {
			a.Status = models.PoolReconcileStatusFailed
			a.FinishedAt = &now
			a.ErrorMessage = err.Error()
			cleanup = errors.Join(cleanup, db.Save(a).Error)
		}
		if b := r.Publish; b != nil {
			b.Status = models.PublishRunStatusFailed
			if errors.Is(err, ErrInputChanged) {
				b.Status = models.PublishRunStatusRejectedStale
			}
			b.FinishedAt = &now
			b.ErrorMessage = err.Error()
			b.PublishedCount = 0
			cleanup = errors.Join(cleanup, db.Save(b).Error)
		}
	}
	if p := r.Pipeline; p != nil {
		p.FinishedAt = &now
		p.Status = models.PipelineRunStatusCompleted
		if r.Publish != nil && r.Publish.Status == models.PublishRunStatusPartialBlocked {
			p.Status = models.PipelineRunStatusPartialBlocked
		}
		warnText := x.warningSummary()
		if err != nil {
			p.ErrorMessage = err.Error()
			if warnText != "" && !strings.Contains(p.ErrorMessage, warnText) {
				p.ErrorMessage = p.ErrorMessage + "（前置跳过：" + warnText + "）"
			}
			if !x.committed {
				p.Status = models.PipelineRunStatusFailed
			}
		} else if warnText != "" {
			p.ErrorMessage = warnText
		}
		cleanup = errors.Join(cleanup, db.Save(p).Error)
	}
	if x.req.Progress != nil {
		x.req.Progress(*r)
	}
	return errors.Join(err, cleanup)
}

// ExecuteVersionPipeline 只接受全局 DB。一次调用持有一个池锁，等待人工决策时释放。
func ExecuteVersionPipeline(ctx context.Context, db *gorm.DB, st config.StorageSection, req VersionRunRequest) (*VersionRunResult, error) {
	if models.PoolID(db) != 0 {
		return nil, models.ErrVersionConflict
	}
	db = db.WithContext(ctx)
	v, err := models.ResolveProductVersion(db, req.ProductID, req.VersionID, true)
	if err != nil {
		return nil, err
	}
	req.VersionID = v.ID
	if req.Scope == "" {
		req.Scope = models.SyncJobScopeAll
	}
	if req.PublishMode == "" {
		req.PublishMode = config.AppConfig.ProtoPipeline.EffectivePublishMode()
	}
	if req.PublishMode != models.PublishModeAuto && req.PublishMode != models.PublishModePreview {
		return nil, models.ErrInvalidVersion
	}
	if req.FromStage == "" {
		req.FromStage = models.PipelineStageCollectNormalize
	}
	switch req.Action {
	case "RUN":
		if req.FromStage != models.PipelineStageCollectNormalize && req.FromStage != models.PipelineStageReconcile && req.FromStage != models.PipelineStagePublish {
			return nil, models.ErrInvalidVersion
		}
	case "COLLECT":
		req.FromStage = models.PipelineStageCollectNormalize
	case "RECONCILE":
		req.FromStage = models.PipelineStageReconcile
	case "PUBLISH", "APPROVE", "CONFIRM", "CANCEL":
		req.FromStage = models.PipelineStagePublish
	default:
		return nil, models.ErrInvalidVersion
	}
	lock, err := TryAcquirePipelineLock(ctx, db, PipelineLockHolder{ProductID: v.ProductID, VersionID: v.ID, JobType: req.Action, Holder: req.TriggeredBy})
	if err != nil {
		return nil, err
	}
	defer lock.Release()
	x := &versionRun{req: req, db: db, st: st, result: &VersionRunResult{}}
	err = x.run(ctx)
	return x.result, x.finish(err)
}

func (x *versionRun) run(ctx context.Context) error {
	req := x.req
	row, prev, err := loadCandidate(x.db, req.VersionID)
	if err != nil {
		return err
	}
	first := req.FromStage == models.PipelineStageCollectNormalize
	if first {
		if err := models.WithPool(x.db, req.ProductID, req.VersionID, func(tx *gorm.DB) error { _, _, _, err := AlignProductRepositories(ctx, tx, req.ProductID); return err }); err != nil {
			return err
		}
		if req.CachePolicy == "" {
			req.CachePolicy = models.SyncCachePolicyCacheOnly
		}
	} else {
		if req.FromStage == models.PipelineStageReconcile && req.SyncJobID == 0 || req.FromStage == models.PipelineStagePublish && req.ReconcileRunID == 0 && req.PublishRunID == 0 {
			return ErrInputChanged
		}
		if prev == nil || req.SyncJobID != 0 && req.SyncJobID != row.SyncJobID || req.ReconcileRunID != 0 && req.ReconcileRunID != row.ReconcileRunID {
			return ErrInputChanged
		}
		if req.Action == "APPROVE" || req.Action == "CONFIRM" || req.Action == "CANCEL" {
			if req.PublishRunID == 0 || req.PublishRunID != row.PublishRunID {
				return ErrInputChanged
			}
			var pub models.ProtoPublishRun
			if err = x.db.Where("version_id=?", req.VersionID).First(&pub, req.PublishRunID).Error; err != nil {
				return err
			}
			if pub.InputFingerprint != row.InputFingerprint || pub.Status != models.PublishRunStatusPreviewReady && pub.Status != models.PublishRunStatusPartialBlocked {
				return ErrInputChanged
			}
			if req.Action == "CANCEL" {
				return x.db.Transaction(func(tx *gorm.DB) error {
					if err := tx.Delete(&models.ContractCandidate{}, "version_id=?", req.VersionID).Error; err != nil {
						return err
					}
					return tx.Model(&pub).Updates(map[string]any{"status": models.PublishRunStatusFailed, "error_message": "已取消"}).Error
				})
			}
			if (req.Action == "APPROVE") != (pub.BreakingBlockedCount > 0) {
				return models.ErrVersionConflict
			}
			x.result.Publish = &pub
		}
		if req.FromStage == models.PipelineStagePublish && row.ReconcileRunID == 0 {
			return ErrInputChanged
		}
		req.CachePolicy = prev.Manifest.CachePolicy
		x.row = row
		x.input = prev
	}
	m, err := PreviewVersion(ctx, x.db, x.st, req.ProductID, req.VersionID, req.CachePolicy, nil)
	if err != nil {
		return err
	}
	x.manifest = m
	// 定时轮询和重复事件不能替换同一输入的待审候选或重复发布。
	if req.automatic && first && (m.InputFingerprint == m.Baseline ||
		prev != nil && row.PublishRunID != 0 && x.matches(&prev.Manifest)) {
		return nil
	}
	if req.InputFingerprint != "" && req.InputFingerprint != m.InputFingerprint || !first && !x.matches(&prev.Manifest) {
		return ErrInputChanged
	}
	if req.Action == "RUN" {
		p := &models.ProtoPipelineRun{
			ProductID:        m.ProductID,
			VersionID:        m.VersionID,
			InputFingerprint: m.InputFingerprint,
			ConfigRevision:   m.ConfigRevision,
			Status:           models.PipelineRunStatusRunning,
			TriggerSource:    req.TriggerSource,
			TriggeredBy:      req.TriggeredBy,
			FromStage:        req.FromStage,
			CurrentStage:     req.FromStage,
			StartedAt:        time.Now().UTC(),
		}
		if err = x.locked(func(tx *gorm.DB) error { return tx.Create(p).Error }); err != nil {
			return err
		}
		x.result.Pipeline = p
	}
	if first {
		if err = x.collect(ctx, prev); err != nil {
			return err
		}
		if req.Action == "COLLECT" {
			return x.stage()
		}
	}
	if req.FromStage != models.PipelineStagePublish {
		x.row.PublishRunID = 0
		if err = x.reconcile(ctx); err != nil {
			return err
		}
		if req.Action == "RECONCILE" {
			return x.stage()
		}
	}
	return x.publish(ctx)
}

func (x *versionRun) reconcile(ctx context.Context) error {
	m := x.manifest
	doc := &m.doc
	pr := doc.Global.EffectivePoolReconcile()
	rewrite := pr.EffectiveEnableUniqueBasenameRewrite()
	opts := PoolReconcileOptions{
		ProductID:                   m.ProductID,
		GovernanceConfig:            doc,
		ManualOwners:                m.owners,
		CodesDir:                    x.st.GetCodesDir(),
		StripPGSegment:              doc.Global.EffectiveStripPGSegment(),
		EnableR7AutoFix:             pr.EffectiveEnableR7(),
		MaxR7Rounds:                 pr.EffectiveMaxR7Rounds(),
		EnableR8Quarantine:          pr.EffectiveEnableR8(),
		MaxR8Rounds:                 pr.EffectiveMaxR8Rounds(),
		EnableUniqueBasenameRewrite: &rewrite,
	}
	_, hash, err := MarshalGovernanceConfigCanonical(*doc)
	if err != nil {
		return err
	}
	run := &models.ProtoPoolReconcileRun{
		ProductID:        m.ProductID,
		VersionID:        m.VersionID,
		Status:           models.PoolReconcileStatusRunning,
		TriggeredBy:      x.req.TriggeredBy,
		InputFingerprint: m.InputFingerprint,
		ConfigSHA256:     hash,
		ConfigRevision:   doc.Revision,
		StripPGSegment:   opts.StripPGSegment,
		StartedAt:        time.Now().UTC(),
	}
	if err = x.db.Create(run).Error; err != nil {
		return err
	}
	x.result.Reconcile = run
	x.row.ReconcileRunID = run.ID
	if err = x.progress(models.PipelineStageReconcile); err != nil {
		return err
	}
	var repos []models.GitRepo
	for _, item := range m.Items {
		if item.Status != models.GitRepoProtoStatusExcluded {
			repo := item.repo
			repo.LastCollectedCommit = item.Commit
			repos = append(repos, repo)
		}
	}
	if len(repos) > 0 {
		opts.BaseIndex, err = BuildSharedBaseMemoryIndex(ctx, doc.Global.SharedBaseSources, opts.CodesDir, doc, repos...)
		if err != nil {
			return err
		}
		opts.PassiveHarvester = NewPassiveRepoHarvester(opts.CodesDir, repos, doc)
	}
	out, err := ReconcilePoolInMemory(ctx, x.input.Inputs, opts)
	if err != nil {
		return err
	}
	stats := out.Report.Stats
	run.TotalFiles = stats.TotalFiles
	run.ServiceCount = stats.ServiceCount
	run.ClosureFileCount = stats.ClosureFileCount
	run.HarvestedBaseCount = stats.HarvestedBaseCount
	run.LogicalPathCount = stats.LogicalPathCount
	run.ConflictCount = stats.ConflictCount
	run.AutoFixCount = stats.AutoFixCount
	run.QuarantinedCount = stats.QuarantinedCount
	run.BareImportExpandedCount = stats.BareImportExpandedCount
	run.PostStripCollisionCount = stats.PostStripCollisionCount
	out.Report.LogicalMap = nil
	run.ReportJSON, err = json.Marshal(out.Report)
	if err != nil {
		return err
	}
	unresolved := 0
	for _, conflict := range out.Report.Conflicts {
		if !conflict.ContentIdentical && !conflict.HasManualOwner {
			unresolved++
		}
	}
	normalCount := 0
	for _, f := range out.Files {
		if f.PipelineStatus != models.ProtoPipelineQuarantined && !f.IsExternalCopy && f.AliasOf == "" {
			normalCount++
		}
	}
	if len(x.input.Inputs) > 0 && normalCount == 0 {
		now := time.Now().UTC()
		run.FinishedAt = &now
		run.DurationMs = now.Sub(run.StartedAt).Milliseconds()
		_ = x.db.Save(run).Error
		return fmt.Errorf("全池无任何可编译契约文件（共隔离 %d 个文件，编译错误 %d）", stats.QuarantinedCount, stats.CompileErrorCount)
	}
	if stats.QuarantinedCount > 0 || stats.CompileErrorCount > 0 || unresolved > 0 {
		var parts []string
		if stats.QuarantinedCount > 0 {
			parts = append(parts, fmt.Sprintf("隔离 %d 个异常文件", stats.QuarantinedCount))
		}
		if stats.CompileErrorCount > 0 {
			parts = append(parts, fmt.Sprintf("残余编译错误 %d 项", stats.CompileErrorCount))
		}
		if unresolved > 0 {
			parts = append(parts, fmt.Sprintf("未人工裁决冲突 %d 项", unresolved))
		}
		warnMsg := "阶段 ③ 收敛跳过异常继续（" + strings.Join(parts, "，") + "）"
		run.ErrorMessage = warnMsg
		x.warn(warnMsg)
	}
	var base *models.GitProtoBundle
	for _, f := range out.Files {
		if !f.IsHarvestedBase {
			continue
		}
		if base == nil {
			if err = models.WithPool(x.db, m.ProductID, m.VersionID, func(tx *gorm.DB) error {
				_, b, e := EnsureSystemSharedBaseRepoAndBundle(ctx, tx, m.ProductID)
				base = b
				return e
			}); err != nil {
				return err
			}
		}
		f.GitRepoID = base.GitRepoID
		f.BundleID = base.ID
		f.StageBContent = f.Content
	}
	x.input.Files = out.Files
	now := time.Now().UTC()
	run.FinishedAt = &now
	run.DurationMs = now.Sub(run.StartedAt).Milliseconds()
	run.Status = models.PoolReconcileStatusCompleted
	return x.db.Save(run).Error
}
