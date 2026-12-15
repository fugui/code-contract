package gitclient

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	depttree "code-common/backend/depttree"
	"code-contract/models"
	"gorm.io/gorm"
)

// 临时区只保存本次输入。候选过期后不能按任务 ID 读取正文。
type candidateInput struct {
	Manifest VersionManifest
	Inputs   []PoolFileInput
	Files    []*PoolFileState
}

func loadCandidate(db *gorm.DB, vid uint) (models.ContractCandidate, *candidateInput, error) {
	var row models.ContractCandidate
	err := db.Where("version_id=? AND expires_at>?", vid, time.Now()).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return row, nil, nil
	}
	if err != nil {
		return row, nil, err
	}
	reader, err := gzip.NewReader(bytes.NewReader(row.Data))
	if err != nil {
		return row, nil, err
	}
	defer reader.Close()
	var c candidateInput
	if err = json.NewDecoder(reader).Decode(&c); err != nil {
		return row, nil, err
	}
	if c.Manifest.InputFingerprint != row.InputFingerprint || c.Manifest.VersionID != vid || c.Manifest.ProductID != row.ProductID {
		return row, nil, ErrInputChanged
	}
	return row, &c, nil
}

func (x *versionRun) stage() error {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if err := json.NewEncoder(w).Encode(x.input); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	x.row.Data = buf.Bytes()
	x.row.ExpiresAt = time.Now().Add(24 * time.Hour)
	return x.locked(func(tx *gorm.DB) error {
		if err := tx.Delete(&models.ContractCandidate{}, "version_id=?", x.row.VersionID).Error; err != nil {
			return err
		}
		if err := tx.Create(&x.row).Error; err != nil {
			return err
		}
		return rejectReplacedPreviews(tx, x.row.VersionID)
	})
}

func (x *versionRun) selectRepos() error {
	req := x.req
	tree, err := models.LoadProductRepositories(x.db, req.ProductID)
	if err != nil {
		return err
	}
	var depts []uint
	if req.Scope == models.SyncJobScopeDepartment {
		if req.DepartmentID == 0 {
			return models.ErrInvalidVersion
		}
		depts, err = depttree.ResolveSubtreeIDs(x.db, uint(req.DepartmentID))
		if err != nil {
			return err
		}
	}
	ids := map[uint64]bool{}
	for i := range x.manifest.Items {
		item := &x.manifest.Items[i]
		if item.Status == models.GitRepoProtoStatusExcluded {
			continue
		}
		repo := tree[item.PlatformRepoID]
		switch req.Scope {
		case models.SyncJobScopeAll:
			item.selected = true
		case models.SyncJobScopeSelected:
			item.selected = slices.Contains(req.RepoIDs, item.RepoID)
		case models.SyncJobScopeFailedOnly:
			item.selected = item.repo.ProtoStatus == models.GitRepoProtoStatusSyncFailed || item.repo.ProtoStatus == models.GitRepoProtoStatusNoLocalCache || item.repo.LastSyncStatus == models.GitSyncStatusFailed
		case models.SyncJobScopeServiceGroup:
			item.selected = req.ServiceGroup != "" && req.ServiceGroup == repo.ServiceGroup
		case models.SyncJobScopeDepartment:
			item.selected = repo.DepartmentID != nil && slices.Contains(depts, *repo.DepartmentID)
		default:
			return models.ErrInvalidVersion
		}
		if item.selected {
			ids[item.RepoID] = true
		}
	}
	if req.Scope == models.SyncJobScopeSelected {
		for _, id := range req.RepoIDs {
			if !ids[id] {
				return gorm.ErrRecordNotFound
			}
		}
	}
	if req.Scope != models.SyncJobScopeAll && len(ids) == 0 {
		return models.ErrInvalidVersion
	}
	return nil
}

// 自动发现只补治理元数据，不修改现有文件及生效指针。
func (x *versionRun) normalize(ctx context.Context, item *VersionInput, res *CollectResult) error {
	if len(res.Files) == 0 {
		return nil
	}
	var bundles []models.GitProtoBundle
	repo := item.repo
	if err := models.WithPool(x.db, x.req.ProductID, x.req.VersionID, func(tx *gorm.DB) error {
		if err := tx.Where("git_repo_id=?", repo.ID).Order("length(subdir_path) desc,id").Find(&bundles).Error; err != nil {
			return err
		}
		dirs := map[string]bool{}
		for _, cf := range res.Files {
			if cf.PGDir != "" {
				dirs[cf.PGDir] = true
			}
		}
		for _, b := range bundles {
			if !b.AutoDiscovered {
				return nil
			}
			delete(dirs, b.SubdirPath)
		}
		var list []string
		for d := range dirs {
			list = append(list, d)
		}
		sort.Strings(list)
		if len(list) == 0 && len(bundles) == 0 {
			list = []string{"pg"}
		}
		slug := NormalizeSlug(repo.Name, nil, fmt.Sprintf("repo:%d", repo.ID), false)
		for _, cb := range buildCandidateBundles(slug, list) {
			b := models.GitProtoBundle{
				AutoDiscovered:   true,
				ProductID:        x.req.ProductID,
				GitRepoID:        repo.ID,
				BundleName:       cb.BundleName,
				TargetSchemaName: cb.TargetSchemaName,
				Category:         cb.Category,
				SubdirPath:       cb.SubdirPath,
				FileGlobsJSON:    []byte(`["**/*.proto"]`),
			}
			if err := tx.Create(&b).Error; err != nil {
				return err
			}
			bundles = append(bundles, b)
		}
		return nil
	}); err != nil {
		return err
	}
	raw := map[string][]byte{}
	var paths []string
	for _, f := range res.Files {
		paths = append(paths, f.RepoFilePath)
		raw[f.RepoFilePath] = f.Content
	}
	doc := &x.manifest.doc
	norm := NewRuleBasedNormalizer(doc)
	rules := norm.resolveRepoRules(repo)
	mapped, collisions, err := MapAndValidateIntraRepoPathsWithPG(paths, rules.stripPrefixes, rules.pathRewrites, rules.stripPGSegment)
	if err != nil {
		return err
	}
	if len(collisions) != 0 {
		return errors.New("清洗路径冲突")
	}
	out, err := norm.Normalize(ctx, NormalizeInput{Repo: repo, Files: raw, AuxConfigJSON: BuildEffectiveRepoAuxJSON(repo, doc)})
	if err != nil {
		return err
	}
	var imports []string
	grouped := map[uint64][]AnalyzedInputFile{}
	explicit := len(rules.stripPrefixes) > 0 || len(rules.pathRewrites) > 0
	for _, f := range res.Files {
		p := f.RepoFilePath
		nf, ok := out.Files[p]
		if !ok {
			return fmt.Errorf("%s 未清洗", p)
		}
		for _, d := range nf.Diagnostics {
			if d.Severity == "ERROR" {
				return fmt.Errorf("%s 清洗失败 %s", p, d.RuleID)
			}
		}
		gate := ParseProtoSyntaxOnly(p, nf.CleanContent)
		if !gate.Passed {
			return fmt.Errorf("%s 语法校验失败", p)
		}
		imports = append(imports, gate.Imports...)
		var b models.GitProtoBundle
		for i := range bundles {
			_, match, err := MatchBundleForRepoPath(&bundles[i], p)
			if err != nil {
				return err
			}
			if match && (b.ID == 0 || len(bundles[i].SubdirPath) > len(b.SubdirPath)) {
				b = bundles[i]
			}
		}
		if b.ID == 0 {
			return fmt.Errorf("%s 未匹配 Bundle", p)
		}
		clean := nf.CleanRelPath
		if clean == "" {
			clean = mapped[p]
		}
		input := PoolFileInput{
			GitRepoID:          repo.ID,
			RepoName:           repo.Name,
			SubsystemSlug:      repo.SubsystemSlug,
			BundleID:           b.ID,
			Category:           b.Category,
			RepoFilePath:       p,
			CleanRelPath:       clean,
			LogicalPath:        p,
			HasExplicitMapping: explicit,
			Content:            string(nf.CleanContent),
			StageBContent:      string(nf.CleanContent),
			RawContent:         string(f.Content),
			ContentSHA256:      nf.CleanSHA256,
			RawBlobSHA:         f.RawBlobSHA,
			PackageName:        gate.PackageName,
			Imports:            gate.Imports,
			Symbols:            gate.Symbols,
			LineMap:            nf.LineMap,
			IsUServiceSource:   nf.IsUServiceSource,
			PipelineStatus:     models.ProtoPipelineNormalized,
		}
		dir := f.PGDir
		if explicit {
			input.LogicalPath = clean
			dir = ""
		}
		grouped[b.ID] = append(grouped[b.ID], AnalyzedInputFile{RepoFilePath: input.LogicalPath, PGDir: dir, PackageName: gate.PackageName, Imports: gate.Imports, Symbols: gate.Symbols, ContentSHA256: nf.CleanSHA256})
		item.inputs = append(item.inputs, input)
	}
	for _, b := range bundles {
		mapping, _ := InferLogicalPathsAndIncludeDirs(b, grouped[b.ID], imports)
		for i := range item.inputs {
			f := &item.inputs[i]
			if f.BundleID != b.ID {
				continue
			}
			if path := mapping[f.LogicalPath]; path != "" {
				f.LogicalPath = path
			}
			f.LogicalPath = NormalizeLogicalPath(f.LogicalPath, rules.stripPGSegment)
		}
	}
	return nil
}

func (x *versionRun) collect(ctx context.Context, prev *candidateInput) error {
	m := x.manifest
	if err := x.selectRepos(); err != nil {
		return err
	}
	job := &models.ProtoSyncJob{
		ProductID:        m.ProductID,
		VersionID:        m.VersionID,
		Scope:            x.req.Scope,
		CachePolicy:      m.CachePolicy,
		InputFingerprint: m.InputFingerprint,
		ConfigRevision:   m.ConfigRevision,
		Status:           models.SyncJobStatusRunning,
		TriggeredBy:      x.req.TriggeredBy,
		StartedAt:        time.Now().UTC(),
	}
	for _, item := range m.Items {
		if item.selected {
			job.TotalRepos++
		}
	}
	if err := x.locked(func(tx *gorm.DB) error {
		if err := tx.Delete(&models.ContractCandidate{}, "version_id=?", m.VersionID).Error; err != nil {
			return err
		}
		if err := rejectReplacedPreviews(tx, m.VersionID); err != nil {
			return err
		}
		return tx.Create(job).Error
	}); err != nil {
		return err
	}
	x.result.Sync = job
	x.row = models.ContractCandidate{VersionID: m.VersionID, ProductID: m.ProductID, Baseline: m.Baseline, InputFingerprint: m.InputFingerprint, ConfigRevision: m.ConfigRevision, SyncJobID: job.ID}
	x.input = &candidateInput{}
	if err := x.progress(models.PipelineStageCollectNormalize); err != nil {
		return err
	}
	// 只有上一候选的完整指纹一致才可复用。未拉取且无候选的仓保持 PENDING。
	if prev != nil && x.matches(&prev.Manifest) {
		for i := range m.Items {
			item := &m.Items[i]
			if item.selected {
				continue
			}
			for _, old := range prev.Manifest.Items {
				if old.RepoID == item.RepoID && old.Commit == item.Commit {
					item.Status = old.Status
				}
			}
			for _, f := range prev.Inputs {
				if f.GitRepoID == item.RepoID {
					item.inputs = append(item.inputs, f)
				}
			}
		}
	}
	m.eachRequired(func(item *VersionInput) {
		if !item.selected || item.Status != models.GitRepoProtoStatusPending {
			return
		}
		res, err := item.collect(ctx)
		if err != nil {
			// 预览后目标推进或消失，保留类型给调度器补跑，避免把普通缺仓误判为可重试。
			item.stale = errors.Is(err, ErrInputChanged) || errors.Is(err, ErrRefMissing)
			item.fail(err)
			return
		}
		if err = x.normalize(ctx, item, res); err != nil {
			item.Status = models.GitRepoProtoStatusSyncFailed
			item.Reason = err.Error()
			return
		}
		item.Status = models.GitRepoProtoStatusHasProto
		if len(res.Files) == 0 {
			item.Status = models.GitRepoProtoStatusNoProto
		}
	})
	problems := []SyncJobErrorItem{}
	m.BlockingCount = 0
	now := time.Now().UTC()
	for _, item := range m.Items {
		if item.Status == models.GitRepoProtoStatusExcluded {
			continue
		}
		if item.Status != models.GitRepoProtoStatusHasProto && item.Status != models.GitRepoProtoStatusNoProto {
			m.BlockingCount++
		}
		x.input.Inputs = append(x.input.Inputs, item.inputs...)
		if !item.selected {
			continue
		}
		job.ProcessedRepos++
		updates := map[string]any{"proto_status": item.Status, "last_sync_at": now, "last_sync_status": models.GitSyncStatusSuccess, "last_sync_error": ""}
		switch item.Status {
		case models.GitRepoProtoStatusNoProto:
			job.NoProtoCount++
		case models.GitRepoProtoStatusHasProto:
			job.HasProtoCount++
		default:
			if item.Status == models.GitRepoProtoStatusNoLocalCache {
				job.NoCacheCount++
			} else {
				job.FailedCount++
			}
			problems = append(problems, SyncJobErrorItem{GitRepoID: item.RepoID, RepoName: item.RepoName, Error: item.Reason})
			updates["last_sync_status"] = models.GitSyncStatusFailed
			updates["last_sync_error"] = item.Reason
		}
		if updates["last_sync_status"] == models.GitSyncStatusSuccess {
			updates["last_collected_commit"] = item.Commit
		}
		if err := x.db.Model(&models.GitRepo{}).Where("id=? AND version_id=?", item.RepoID, m.VersionID).Updates(updates).Error; err != nil {
			return err
		}
	}
	job.Status = models.SyncJobStatusCompleted
	if len(problems) > 0 {
		job.Status = models.SyncJobStatusPartialFailed
		if len(problems) == job.TotalRepos {
			job.Status = models.SyncJobStatusFailed
		}
	}
	job.FinishedAt = &now
	job.ErrorSummaryJSON, _ = json.Marshal(problems)
	job.FilterJSON, _ = json.Marshal(map[string]any{"scope": job.Scope, "blocking_count": m.BlockingCount, "repo_ids": x.req.RepoIDs})
	if err := x.db.Save(job).Error; err != nil {
		return err
	}
	x.input.Manifest = *m
	if err := checkCollectionComplete(job); err != nil {
		if slices.ContainsFunc(m.Items, func(i VersionInput) bool { return i.stale }) {
			return errors.Join(err, ErrInputChanged)
		}
		if len(problems) == 0 {
			return err
		}
		return fmt.Errorf("%w: %s", err, problems[0].Error)
	}
	return nil
}
