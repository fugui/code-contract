package gitclient

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"code-contract/internal/server/decoder"
	"code-contract/internal/server/protodoc"
	"code-contract/models"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/gorm"
)

type versionBuild struct {
	bundles     map[uint64]models.GitProtoBundle
	schemas     []models.ProtoSchema
	ops         map[uint64][]models.ProtoOperation
	docSymbols  map[uint64][]models.ProtoDocSymbol
	commits     map[uint64]string
	previous    map[string]models.ProtoSchema
	details     PublishRunDetails
	failedCount int
}

func (x *versionRun) compile(ctx context.Context) (*versionBuild, error) {
	m := x.manifest
	build := &versionBuild{
		bundles:  map[uint64]models.GitProtoBundle{},
		ops:      map[uint64][]models.ProtoOperation{},
		commits:  map[uint64]string{},
		previous: map[string]models.ProtoSchema{},
		details: PublishRunDetails{PublishMode: x.result.Publish.PublishMode,
			PoolReconcileRunID: x.row.ReconcileRunID,
			InputFingerprint:   m.InputFingerprint,
			BlockOnConflict:    true,
			BundleResults:      []PublishBundleResultItem{}},
	}
	repoNames := make(map[uint64]string, len(m.Items))
	for _, item := range m.Items {
		if item.RepoID > 0 {
			repoNames[item.RepoID] = item.RepoName
		}
		if item.Status != models.GitRepoProtoStatusExcluded {
			build.commits[item.RepoID] = item.Commit
		}
	}
	var bundles []models.GitProtoBundle
	if err := x.db.Where("version_id=?", m.VersionID).Order("id").Find(&bundles).Error; err != nil {
		return nil, err
	}
	for _, b := range bundles {
		build.bundles[b.ID] = b
	}
	provider := decoder.NewInMemoryProtoSourceProvider()
	files := map[uint64]map[string]string{}
	paths := map[string]bool{}
	for _, f := range x.input.Files {
		if f.IsExternalCopy || f.AliasOf != "" || f.PipelineStatus == models.ProtoPipelineQuarantined {
			continue
		}
		if paths[f.LogicalPath] || build.bundles[f.BundleID].GitRepoID != f.GitRepoID {
			return nil, fmt.Errorf("重复路径或 Bundle 归属不符 %s", f.LogicalPath)
		}
		paths[f.LogicalPath] = true
		if err := provider.Put(f.LogicalPath, f.Category, []byte(f.Content)); err != nil {
			return nil, err
		}
		if files[f.BundleID] == nil {
			files[f.BundleID] = map[string]string{}
		}
		files[f.BundleID][f.LogicalPath] = f.Content
	}
	var active []models.ProtoSchema
	if err := x.db.Where("version_id=? AND is_active", m.VersionID).Order("id").Find(&active).Error; err != nil {
		return nil, err
	}
	for _, s := range active {
		build.previous[s.Name] = s
	}
	schemaOwnFiles := make(map[uint64][]*descriptorpb.FileDescriptorProto)
	for _, b := range bundles {
		if len(files[b.ID]) == 0 {
			continue
		}
		repoName := repoNames[b.GitRepoID]
		appendFailed := func(reason string) {
			build.details.BundleResults = append(build.details.BundleResults, PublishBundleResultItem{
				BundleID:         b.ID,
				GitRepoID:        b.GitRepoID,
				RepoName:         repoName,
				BundleName:       b.BundleName,
				TargetSchemaName: b.TargetSchemaName,
				Category:         b.Category,
				Status:           models.BundlePublishStatusFailed,
				Reason:           reason,
			})
		}
		out, err := decoder.CompileProtoBundle(ctx, nil, decoder.CompileProtoBundleInput{ProductID: m.ProductID, Name: b.TargetSchemaName, Category: b.Category, Files: files[b.ID], SourceProvider: provider})
		if err != nil {
			appendFailed(fmt.Sprintf("%s 编译失败: %v", b.TargetSchemaName, err))
			continue
		}
		var fds descriptorpb.FileDescriptorSet
		if err = proto.Unmarshal(out.DescriptorBytes, &fds); err != nil {
			appendFailed(fmt.Sprintf("%s 描述集解析失败: %v", b.TargetSchemaName, err))
			continue
		}
		s := models.ProtoSchema{
			ID:                 b.ID,
			ProductID:          m.ProductID,
			VersionID:          m.VersionID,
			Name:               b.TargetSchemaName,
			Version:            1,
			Category:           b.Category,
			SourceType:         "GIT_PIPELINE",
			GitRepoID:          &b.GitRepoID,
			SourceBundleID:     &b.ID,
			SourceCommitSHA:    build.commits[b.GitRepoID],
			CompileInputSHA256: m.InputFingerprint,
			PublishRunID:       &x.result.Publish.ID,
			FileName:           b.TargetSchemaName + ".pb",
			FileSHA256:         fmt.Sprintf("%x", sha256.Sum256(out.DescriptorBytes)),
			FileSize:           len(out.DescriptorBytes),
			DescriptorBytes:    out.DescriptorBytes,
			IsActive:           true,
			ProtoFileCount:     len(out.OwnProtoFiles),
			OperationCount:     len(out.Operations),
			CreatedBy:          x.req.OperatorID,
		}
		if old, ok := build.previous[s.Name]; ok {
			s.Version = old.Version
			s.Description = old.Description
			if old.FileSHA256 != s.FileSHA256 {
				s.Version++
			}
		}
		s.ProtoFiles, _ = json.Marshal(out.OwnProtoFiles)
		s.ExternalImports, _ = json.Marshal(out.ExternalImports)
		for _, f := range fds.File {
			if slices.Contains(out.OwnProtoFiles, f.GetName()) {
				schemaOwnFiles[b.ID] = append(schemaOwnFiles[b.ID], f)
				s.ServiceCount += len(f.Service)
			}
		}
		build.schemas = append(build.schemas, s)
		build.ops[b.ID] = out.Operations
		build.details.BundleResults = append(build.details.BundleResults, PublishBundleResultItem{BundleID: b.ID, GitRepoID: b.GitRepoID, RepoName: repoName, BundleName: b.BundleName, TargetSchemaName: s.Name, Category: b.Category, Status: models.BundlePublishStatusPending})
	}
	resultIdxByBundle := make(map[uint64]int, len(build.details.BundleResults))
	for i := range build.details.BundleResults {
		resultIdxByBundle[build.details.BundleResults[i].BundleID] = i
	}
	stripSchemas := func(removeIDs map[uint64]string) bool {
		if len(removeIDs) == 0 {
			return false
		}
		kept := build.schemas[:0]
		removedAny := false
		for _, s := range build.schemas {
			if reason, bad := removeIDs[s.ID]; bad {
				removedAny = true
				delete(build.ops, s.ID)
				if idx, ok := resultIdxByBundle[s.ID]; ok {
					build.details.BundleResults[idx].Status = models.BundlePublishStatusFailed
					build.details.BundleResults[idx].Reason = reason
				}
				continue
			}
			kept = append(kept, s)
		}
		build.schemas = kept
		return removedAny
	}
	maxTrialRounds := len(build.schemas)
	for round := 0; round < maxTrialRounds && len(build.schemas) > 0; round++ {
		trialErr := (&decoder.Registry{}).CompileTrialPool(build.schemas, build.ops)
		if trialErr == nil {
			break
		}
		var brokenErr *decoder.SchemaBrokenDependentsError
		if errors.As(trialErr, &brokenErr) {
			removeIDs := make(map[uint64]string)
			for _, item := range brokenErr.BrokenDependents {
				if item.SchemaID > 0 {
					reason := item.Reason
					if reason == "" && len(item.MissingProtos) > 0 {
						reason = fmt.Sprintf("缺失外部依赖文件: %v", item.MissingProtos)
					}
					if reason == "" {
						reason = "依赖闭包不自洽"
					}
					removeIDs[item.SchemaID] = reason
				}
			}
			if stripSchemas(removeIDs) {
				continue
			}
			return nil, trialErr
		}
		var conflictErr *decoder.SchemaConflictError
		if errors.As(trialErr, &conflictErr) {
			conflictPairs := make(map[string]decoder.OperationConflictItem, len(conflictErr.Conflicts))
			for _, c := range conflictErr.Conflicts {
				conflictPairs[c.ServiceName+":"+c.Operation] = c
			}
			removeIDs := make(map[uint64]string)
			for _, s := range build.schemas {
				for _, op := range build.ops[s.ID] {
					if c, hit := conflictPairs[op.ServiceName+":"+op.Operation]; hit && s.ID != c.ConflictSchemaID {
						removeIDs[s.ID] = fmt.Sprintf("接口 [%s:%s] 与 [%s] 冲突", c.ServiceName, c.Operation, c.ConflictSchemaName)
						break
					}
				}
			}
			if stripSchemas(removeIDs) {
				continue
			}
			return nil, trialErr
		}
		return nil, trialErr
	}
	for _, br := range build.details.BundleResults {
		if br.Status == models.BundlePublishStatusFailed {
			build.failedCount++
		}
	}
	var next []*descriptorpb.FileDescriptorProto
	for _, s := range build.schemas {
		next = append(next, schemaOwnFiles[s.ID]...)
	}
	for _, old := range active {
		var fds descriptorpb.FileDescriptorSet
		if err := proto.Unmarshal(old.DescriptorBytes, &fds); err != nil {
			return nil, err
		}
		var own []string
		if len(old.ProtoFiles) != 0 {
			if err := json.Unmarshal(old.ProtoFiles, &own); err != nil {
				return nil, err
			}
		}
		var before []*descriptorpb.FileDescriptorProto
		for _, f := range fds.File {
			if len(own) == 0 || slices.Contains(own, f.GetName()) {
				before = append(before, f)
			}
		}
		if rules := decoder.DetectBreakingChanges(before, next); len(rules) > 0 {
			var b models.GitProtoBundle
			if old.SourceBundleID != nil {
				b = build.bundles[*old.SourceBundleID]
			}
			build.details.BreakingItems = append(build.details.BreakingItems, PublishBreakingItem{BundleID: b.ID, BundleName: b.BundleName, TargetSchemaName: old.Name, SchemaID: old.ID, Version: old.Version, BreakingRules: rules})
		}
	}
	return build, nil
}

func (x *versionRun) publish(ctx context.Context) error {
	m := x.manifest
	pub := x.result.Publish
	resume := pub != nil
	if !resume {
		pub = &models.ProtoPublishRun{
			VersionID:          m.VersionID,
			ProductID:          m.ProductID,
			InputFingerprint:   m.InputFingerprint,
			ConfigRevision:     m.ConfigRevision,
			PoolReconcileRunID: x.row.ReconcileRunID,
			PublishMode:        x.req.PublishMode,
			Status:             models.PublishRunStatusRunning,
			StartedAt:          time.Now().UTC(),
			TriggeredBy:        x.req.TriggeredBy,
		}
		if err := x.db.Create(pub).Error; err != nil {
			return err
		}
		x.result.Publish = pub
		x.row.PublishRunID = pub.ID
	}
	if err := x.progress(models.PipelineStagePublish); err != nil {
		return err
	}
	build, err := x.compile(ctx)
	if err != nil {
		return err
	}
	pub.TotalBundles = len(build.details.BundleResults)
	pub.FailedCount = build.failedCount
	pub.BreakingBlockedCount = len(build.details.BreakingItems)
	now := time.Now().UTC()
	pub.DurationMs = now.Sub(pub.StartedAt).Milliseconds()
	pub.FinishedAt = &now
	if len(build.schemas) == 0 && build.failedCount > 0 {
		pub.DetailsJSON, _ = json.Marshal(build.details)
		return fmt.Errorf("全部 %d 个契约包编译失败，生效池保持不变", build.failedCount)
	}
	if build.failedCount > 0 {
		warnMsg := fmt.Sprintf("阶段 ④ 跳过 %d 个编译失败的契约包（%d 个已编译通过）", build.failedCount, len(build.schemas))
		pub.ErrorMessage = warnMsg
		x.warn(warnMsg)
	}
	if !resume && (pub.PublishMode == models.PublishModePreview || pub.BreakingBlockedCount > 0) {
		pub.Status = models.PublishRunStatusPreviewReady
		if pub.BreakingBlockedCount > 0 {
			pub.Status = models.PublishRunStatusPartialBlocked
		}
		pub.DetailsJSON, _ = json.Marshal(build.details)
		if err = x.db.Save(pub).Error; err != nil {
			return err
		}
		return x.stage()
	}
	if pub.BreakingBlockedCount > 0 && x.req.Action != "APPROVE" {
		return ErrInputChanged
	}
	latest, err := PreviewVersion(ctx, x.db, x.st, m.ProductID, m.VersionID, m.CachePolicy, nil)
	if err != nil {
		return err
	}
	if !x.matches(latest) {
		return ErrInputChanged
	}
	if err = x.preExtractDocSymbols(build); err != nil {
		return err
	}
	if err = x.locked(func(tx *gorm.DB) error {
		if resume {
			var count int64
			if err := tx.Model(&models.ContractCandidate{}).Where("publish_run_id=? AND expires_at>?", pub.ID, time.Now()).Count(&count).Error; err != nil {
				return err
			}
			if count != 1 {
				return ErrInputChanged
			}
		}
		if err := x.replace(tx, build); err != nil {
			return err
		}
		pub.Status = models.PublishRunStatusCompleted
		build.details.BreakingAuditCount = pub.BreakingBlockedCount
		pub.BreakingBlockedCount = 0
		pub.DetailsJSON, _ = json.Marshal(build.details)
		if err := tx.Save(pub).Error; err != nil {
			return err
		}
		if err := tx.Delete(&models.ContractCandidate{}, "version_id=?", m.VersionID).Error; err != nil {
			return err
		}
		if err := rejectReplacedPreviews(tx, m.VersionID); err != nil {
			return err
		}
		manifest, err := json.Marshal(x.input.Manifest)
		if err != nil {
			return err
		}
		return tx.Model(&models.ProductVersion{}).Where("id=?", m.VersionID).Updates(map[string]any{"current_manifest_json": string(manifest), "published_at": time.Now().UTC(), "active_fingerprint": m.InputFingerprint}).Error
	}); err != nil {
		return err
	}
	x.committed = true
	protodoc.InvalidateDocCache(x.db)
	if err := rebuildVersionDir(x.db.WithContext(context.Background()), x.st, m.ProductID, m.VersionID); err != nil {
		return fmt.Errorf("%w: %w", ErrPoolUnavailable, err)
	}
	return nil
}

// 描述集字节变更必须使用新 ID，旧方法的忽略规则按池内服务和方法继承。
func (x *versionRun) replace(tx *gorm.DB, build *versionBuild) error {
	var ops []models.ProtoOperation
	if err := tx.Find(&ops).Error; err != nil {
		return err
	}
	ignored := map[[2]string][]byte{}
	for _, o := range ops {
		ignored[[2]string{o.ServiceName, o.Operation}] = o.DiffIgnorePaths
	}
	keep := map[uint64]bool{}
	for _, s := range build.schemas {
		if old := build.previous[s.Name]; old.ID != 0 && s.FileSHA256 == old.FileSHA256 && old.SourceBundleID != nil && *old.SourceBundleID == s.ID {
			keep[old.ID] = true
		}
	}
	for _, old := range build.previous {
		if !keep[old.ID] {
			if err := tx.Delete(&models.ProtoSchema{}, old.ID).Error; err != nil {
				return err
			}
		}
	}
	pub := x.result.Publish
	ids := map[uint64]uint64{}
	if err := tx.Model(&models.GitProtoBundle{}).Where("version_id=?", pub.VersionID).Updates(map[string]any{"last_schema_id": nil, "pending_breaking_schema_id": nil, "last_sync_commit": "", "last_publish_status": models.BundlePublishStatusPending}).Error; err != nil {
		return err
	}
	var added []struct {
		bid    uint64
		schema models.ProtoSchema
	}
	schemaByName := make(map[string]models.ProtoSchema, len(build.schemas))
	resultByBundle := make(map[uint64]*PublishBundleResultItem, len(build.details.BundleResults))
	for i := range build.details.BundleResults {
		br := &build.details.BundleResults[i]
		resultByBundle[br.BundleID] = br
		if br.Status == models.BundlePublishStatusFailed {
			if err := tx.Model(&models.GitProtoBundle{}).Where("id=?", br.BundleID).Updates(map[string]any{
				"last_publish_status": models.BundlePublishStatusFailed,
				"last_publish_run_id": pub.ID,
			}).Error; err != nil {
				return err
			}
		}
	}
	for _, s := range build.schemas {
		bid := s.ID
		old := build.previous[s.Name]
		result := resultByBundle[bid]
		var pubStatus string
		if keep[old.ID] {
			s.ID = old.ID
			pub.SkippedCount++
			pubStatus = models.BundlePublishStatusSkippedUnchanged
			if err := tx.Model(&s).Updates(map[string]any{"source_commit_sha": s.SourceCommitSHA, "compile_input_sha256": s.CompileInputSHA256, "publish_run_id": pub.ID, "category": s.Category}).Error; err != nil {
				return err
			}
		} else {
			s.ID = 0
			if err := tx.Create(&s).Error; err != nil {
				return err
			}
			for i := range build.ops[bid] {
				o := &build.ops[bid][i]
				o.SchemaID = s.ID
				o.VersionID = s.VersionID
				o.ProductID = s.ProductID
				o.IsActive = true
				if paths := ignored[[2]string{o.ServiceName, o.Operation}]; len(paths) > 0 {
					o.DiffIgnorePaths = paths
				}
			}
			if len(build.ops[bid]) > 0 {
				if err := tx.CreateInBatches(build.ops[bid], 200).Error; err != nil {
					return err
				}
			}
			added = append(added, struct {
				bid    uint64
				schema models.ProtoSchema
			}{bid: bid, schema: s})
			pub.PublishedCount++
			pubStatus = models.BundlePublishStatusPublished
		}
		schemaByName[s.Name] = s
		if result != nil {
			result.Status = pubStatus
			result.SchemaID = &s.ID
			result.ActiveSchemaID = &s.ID
		}
		ids[bid] = s.ID
		if err := tx.Model(&models.GitProtoBundle{}).Where("id=?", bid).Updates(map[string]any{"last_schema_id": s.ID, "last_sync_commit": s.SourceCommitSHA, "last_sync_at": time.Now(), "last_publish_status": pubStatus, "last_publish_run_id": pub.ID}).Error; err != nil {
			return err
		}
	}
	if err := x.replaceFiles(tx, build, ids); err != nil {
		return err
	}
	for _, item := range added {
		symbols := build.docSymbols[item.bid]
		if len(symbols) == 0 {
			continue
		}
		rows := make([]models.ProtoDocSymbol, len(symbols))
		copy(rows, symbols)
		for i := range rows {
			rows[i].ID = 0
			rows[i].SchemaID = item.schema.ID
			rows[i].VersionID = item.schema.VersionID
		}
		if err := tx.CreateInBatches(rows, 200).Error; err != nil {
			return err
		}
	}
	for _, item := range build.details.BreakingItems {
		old := build.previous[item.TargetSchemaName]
		var fromID *uint64
		if old.ID > 0 {
			idCopy := old.ID
			fromID = &idCopy
		}
		var toSchemaID uint64
		var toVersion int
		var toCommitSHA string
		if nextSchema, ok := schemaByName[item.TargetSchemaName]; ok {
			toSchemaID = nextSchema.ID
			toVersion = nextSchema.Version
			toCommitSHA = strings.TrimSpace(nextSchema.SourceCommitSHA)
		}
		var bundleID *uint64
		var gitRepoID *uint64
		if item.BundleID > 0 {
			bidCopy := item.BundleID
			bundleID = &bidCopy
			if b, ok := build.bundles[item.BundleID]; ok && b.GitRepoID > 0 {
				ridCopy := b.GitRepoID
				gitRepoID = &ridCopy
			}
		}
		if bundleID == nil && old.SourceBundleID != nil {
			bundleID = old.SourceBundleID
		}
		if gitRepoID == nil && old.GitRepoID != nil {
			gitRepoID = old.GitRepoID
		}
		rulesJSON, err := json.Marshal(item.BreakingRules)
		if err != nil {
			return err
		}
		ev := models.BreakingChangeEvent{
			ProductID:              pub.ProductID,
			VersionID:              pub.VersionID,
			Source:                 models.BreakingSourcePipelinePublish,
			PublishRunID:           &pub.ID,
			GitRepoID:              gitRepoID,
			BundleID:               bundleID,
			BundleName:             item.BundleName,
			SchemaName:             item.TargetSchemaName,
			FromSchemaID:           fromID,
			FromVersion:            old.Version,
			ToSchemaID:             toSchemaID,
			ToVersion:              toVersion,
			FromCommitSHA:          strings.TrimSpace(old.SourceCommitSHA),
			ToCommitSHA:            toCommitSHA,
			AttributionStatus:      models.BreakingAttrUnattributed,
			BreakingCount:          len(item.BreakingRules),
			AffectedCount:          0,
			BreakingRulesJSON:      rulesJSON,
			AffectedDependentsJSON: []byte("[]"),
			Status:                 models.BreakingAuditStatusOpen,
			TriggeredBy:            strings.TrimSpace(x.req.TriggeredBy),
		}
		if err := tx.Create(&ev).Error; err != nil {
			return err
		}
	}
	return nil
}

func (x *versionRun) preExtractDocSymbols(build *versionBuild) error {
	if build == nil || len(build.schemas) == 0 {
		return nil
	}
	var needExtract []models.ProtoSchema
	for _, s := range build.schemas {
		old := build.previous[s.Name]
		if old.ID != 0 && s.FileSHA256 == old.FileSHA256 && old.SourceBundleID != nil && *old.SourceBundleID == s.ID {
			continue
		}
		needExtract = append(needExtract, s)
	}
	if len(needExtract) == 0 {
		return nil
	}
	poolFiles, err := decoder.BuildPoolFilesFromSchemas(build.schemas)
	if err != nil {
		return err
	}
	build.docSymbols = make(map[uint64][]models.ProtoDocSymbol, len(needExtract))
	for i := range needExtract {
		s := needExtract[i]
		symbols, _, err := protodoc.ExtractSymbols(&s, poolFiles)
		if err != nil {
			return err
		}
		build.docSymbols[s.ID] = symbols
	}
	return nil
}

func ptrUint64Equal(a, b *uint64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (x *versionRun) replaceFiles(tx *gorm.DB, build *versionBuild, ids map[uint64]uint64) error {
	m := x.manifest
	var files []models.ProtoFile
	if err := tx.Find(&files).Error; err != nil {
		return err
	}
	type fileKey struct {
		id   uint64
		path string
	}
	old := map[fileKey]models.ProtoFile{}
	verIDs := make([]uint64, 0, len(files))
	for _, f := range files {
		if !f.IsDeleted {
			old[fileKey{f.GitRepoID, f.RepoFilePath}] = f
			if f.LatestVersionID != nil && *f.LatestVersionID > 0 {
				verIDs = append(verIDs, *f.LatestVersionID)
			}
		}
	}
	verByID := make(map[uint64]models.ProtoFileVersion, len(verIDs))
	if len(verIDs) > 0 {
		var existingVers []models.ProtoFileVersion
		if err := tx.Where("id IN ?", verIDs).Find(&existingVers).Error; err != nil {
			return err
		}
		for _, ev := range existingVers {
			verByID[ev.ID] = ev
		}
	}
	if err := tx.Model(&models.ProtoFile{}).Where("NOT is_deleted").Update("is_deleted", true).Error; err != nil {
		return err
	}
	if err := tx.Model(&models.GitRepo{}).Where("version_id=?", m.VersionID).Updates(map[string]any{"last_sync_commit": "", "resolved_branch": "", "resolved_ref_type": "", "ref_commit_time": nil}).Error; err != nil {
		return err
	}
	norms := map[uint64]string{}
	for _, item := range m.Items {
		if item.Status != models.GitRepoProtoStatusHasProto && item.Status != models.GitRepoProtoStatusNoProto {
			continue
		}
		norms[item.RepoID] = ExpectedRepoNormalizerVersion(item.repo, &m.doc)
		if err := tx.Model(&models.GitRepo{}).Where("id=?", item.RepoID).Updates(map[string]any{"last_sync_commit": item.Commit, "resolved_branch": item.Name, "resolved_ref_type": item.Kind, "ref_commit_time": item.CommitTime}).Error; err != nil {
			return err
		}
	}
	type pendingNewFile struct {
		inputIdx int
		row      models.ProtoFile
		ver      models.ProtoFileVersion
	}
	var pendingNew []pendingNewFile
	var pendingExistingVer []models.ProtoFileVersion
	now := time.Now().UTC()

	for idx, f := range x.input.Files {
		row := old[fileKey{f.GitRepoID, f.RepoFilePath}]
		var v models.ProtoFileVersion
		if row.LatestVersionID != nil {
			v = verByID[*row.LatestVersionID]
		}
		if v.ID == 0 || v.ContentText != f.Content || v.StageBContentText != f.StageBContent || v.RawContentText != f.RawContent {
			row.LatestVersionNum++
		}
		row.IsDeleted = false
		row.GitRepoID = f.GitRepoID
		row.BundleID = f.BundleID
		row.TargetSchemaName = build.bundles[f.BundleID].TargetSchemaName
		row.Category = f.Category
		row.FilePath = f.LogicalPath
		row.RepoFilePath = f.RepoFilePath
		row.CleanRelPath = f.CleanRelPath
		row.PackageName = f.PackageName
		row.RawBlobSHA = f.RawBlobSHA
		row.NormalizerVersion = norms[f.GitRepoID]
		if f.PipelineStatus == models.ProtoPipelineQuarantined {
			row.PipelineStatus = models.ProtoPipelineQuarantined
			stage := f.QuarantineStage
			if stage == "" {
				stage = models.ProtoQuarantineStageReconcileR8
			}
			row.QuarantineStage = stage
			row.StatusReason = f.StatusReason
		} else {
			row.PipelineStatus = models.ProtoPipelineNormalized
			row.QuarantineStage = ""
			row.StatusReason = ""
		}
		row.LineMapJSON, _ = json.Marshal(f.LineMap)
		row.ImportsJSON, _ = json.Marshal(f.Imports)
		row.SymbolsJSON, _ = json.Marshal(f.Symbols)
		row.IsExternalCopy = f.IsExternalCopy
		row.IsUServiceSource = f.IsUServiceSource
		row.InServiceClosure = f.InServiceClosure
		row.IsHarvestedBase = f.IsHarvestedBase
		row.AutoFixCount = f.AutoFixCount
		row.ContentSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(f.Content)))
		row.LineCount = countNormalizedLines(f.Content)
		row.LatestCommitSHA = build.commits[f.GitRepoID]

		var nextSchemaID *uint64
		if sid := ids[f.BundleID]; sid != 0 && !f.IsExternalCopy && f.PipelineStatus != models.ProtoPipelineQuarantined {
			sidCopy := sid
			nextSchemaID = &sidCopy
		}
		verChanged := v.ID == 0 ||
			v.Version != row.LatestVersionNum ||
			v.CommitSHA != row.LatestCommitSHA ||
			v.ContentSHA256 != row.ContentSHA256 ||
			v.RawContentText != f.RawContent ||
			v.StageBContentText != f.StageBContent ||
			v.ContentText != f.Content ||
			!ptrUint64Equal(v.SchemaID, nextSchemaID)

		v.Version = row.LatestVersionNum
		v.CommitSHA = row.LatestCommitSHA
		v.RawContentText = f.RawContent
		v.StageBContentText = f.StageBContent
		v.ContentText = f.Content
		v.ContentSHA256 = row.ContentSHA256
		v.LineCount = row.LineCount
		v.CommittedAt = now
		v.SchemaID = nextSchemaID

		if row.ID == 0 {
			pendingNew = append(pendingNew, pendingNewFile{inputIdx: idx, row: row, ver: v})
			continue
		}
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		f.ProtoFileID = row.ID
		v.ProtoFileID = row.ID
		if v.ID == 0 {
			pendingExistingVer = append(pendingExistingVer, v)
		} else if verChanged {
			if err := tx.Save(&v).Error; err != nil {
				return err
			}
		}
	}

	if len(pendingNew) > 0 {
		newRows := make([]models.ProtoFile, len(pendingNew))
		for i := range pendingNew {
			newRows[i] = pendingNew[i].row
		}
		if err := tx.CreateInBatches(&newRows, 200).Error; err != nil {
			return err
		}
		newVers := make([]models.ProtoFileVersion, len(pendingNew))
		for i := range pendingNew {
			fid := newRows[i].ID
			x.input.Files[pendingNew[i].inputIdx].ProtoFileID = fid
			newVers[i] = pendingNew[i].ver
			newVers[i].ProtoFileID = fid
		}
		if err := tx.CreateInBatches(&newVers, 200).Error; err != nil {
			return err
		}
	}
	if len(pendingExistingVer) > 0 {
		if err := tx.CreateInBatches(&pendingExistingVer, 200).Error; err != nil {
			return err
		}
	}
	if len(pendingNew) > 0 || len(pendingExistingVer) > 0 {
		if err := tx.Exec(`
			UPDATE contract_proto_files f
			SET latest_version_id = v.id
			FROM contract_proto_file_versions v
			WHERE v.proto_file_id = f.id AND f.latest_version_id IS NULL
		`).Error; err != nil {
			return err
		}
	}
	if err := tx.Delete(&models.ProtoFile{}, "is_deleted").Error; err != nil {
		return err
	}
	var run models.ProtoPoolReconcileRun
	if err := tx.First(&run, x.row.ReconcileRunID).Error; err != nil {
		return err
	}
	out := &PoolReconcileOutput{ProductID: m.ProductID, Files: x.input.Files}
	if err := json.Unmarshal(run.ReportJSON, &out.Report); err != nil {
		return err
	}
	return syncR3WinnersToImportOwners(tx.Statement.Context, tx, out)
}
