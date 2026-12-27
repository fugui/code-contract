package pool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"code-contract/config"
	"code-contract/internal/server/gitclient/gitrepo"
	"code-contract/internal/server/gitclient/normalize"
	"code-contract/internal/server/topology"
	"code-contract/models"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// RunPoolReconcile 执行完整的 DB 级 Stage C+ 全池协调、持久化更新与运行时记录归档。
func RunPoolReconcile(ctx context.Context, db *gorm.DB, opts PoolReconcileOptions) (*models.ProtoPoolReconcileRun, *PoolReconcileReport, error) {
	if db == nil {
		return nil, nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !opts.AlreadyLocked {
		lk, lErr := gitrepo.TryAcquirePipelineLock(ctx, db, gitrepo.PipelineLockHolder{
			ProductID: opts.ProductID,
			JobType:   "RECONCILE",
			Holder:    strings.TrimSpace(opts.TriggeredBy),
		})
		if lErr != nil {
			return nil, nil, lErr
		}
		defer lk.Release()
	}
	startedAt := time.Now().UTC()

	govDoc := normalize.DefaultGovernanceConfig()
	govRev := 0
	govSHA := ""
	if opts.GovernanceConfig != nil {
		govDoc = *opts.GovernanceConfig
		_, govSHA, _ = normalize.MarshalGovernanceConfigCanonical(govDoc)
	} else if snap, err := normalize.LoadActiveGovernanceConfigForProduct(ctx, db, opts.ProductID); err == nil && snap != nil {
		govDoc = snap.Doc
		govRev = snap.Doc.Revision
		govSHA = snap.ConfigSHA256
	}
	stripPG := govDoc.Global.EffectiveStripPGSegment()
	prCfg := govDoc.Global.EffectivePoolReconcile()
	if !opts.ClosureOnly && opts.MaxR7Rounds == 0 && opts.MaxR8Rounds == 0 {
		opts.ClosureOnly = prCfg.EffectiveClosureOnly()
		opts.EnableR7AutoFix = prCfg.EffectiveEnableR7()
		opts.MaxR7Rounds = prCfg.EffectiveMaxR7Rounds()
		opts.EnableR8Quarantine = prCfg.EffectiveEnableR8()
		opts.MaxR8Rounds = prCfg.EffectiveMaxR8Rounds()
	}
	if opts.EnableUniqueBasenameRewrite == nil {
		v := prCfg.EffectiveEnableUniqueBasenameRewrite()
		opts.EnableUniqueBasenameRewrite = &v
	}
	if opts.PerClosureCompile == nil {
		v := prCfg.EffectivePerClosureCompile()
		opts.PerClosureCompile = &v
	}
	if opts.EnableUnusedImportStrip == nil {
		v := prCfg.EffectiveEnableUnusedImportStrip()
		opts.EnableUnusedImportStrip = &v
	}
	opts.StripPGSegment = stripPG
	opts.GovernanceConfig = &govDoc
	if strings.TrimSpace(opts.CodesDir) == "" {
		opts.CodesDir = config.AppConfig.Storage.GetCodesDir()
	}
	if strings.TrimSpace(opts.ProtosDir) == "" {
		opts.ProtosDir = gitrepo.ResolveProductProtosDir(&config.AppConfig, opts.ProductID)
	}

	run := models.ProtoPoolReconcileRun{
		ProductID:      opts.ProductID,
		Status:         models.PoolReconcileStatusRunning,
		TriggeredBy:    strings.TrimSpace(opts.TriggeredBy),
		ConfigRevision: govRev,
		ConfigSHA256:   govSHA,
		StripPGSegment: stripPG,
		ClosureOnly:    opts.ClosureOnly,
		StartedAt:      startedAt,
	}
	if err := db.WithContext(ctx).Create(&run).Error; err != nil {
		return nil, nil, err
	}
	if !opts.AlreadyLocked {
		gitrepo.SetActivePipelineLockJobID(run.ID, opts.ProductID)
	}

	emit := func(stage, msg string, report *PoolReconcileReport) {
		if opts.ProgressFn == nil {
			return
		}
		evt := PoolReconcileProgressEvent{
			RunID:   run.ID,
			Stage:   stage,
			Status:  run.Status,
			Message: msg,
		}
		if report != nil {
			evt.ServiceCount = report.Stats.ServiceCount
			evt.ClosureCount = report.Stats.ClosureFileCount
			evt.AutoFixCount = report.Stats.AutoFixCount
			evt.ConflictCount = report.Stats.ConflictCount
			evt.Quarantined = report.Stats.QuarantinedCount
		}
		opts.ProgressFn(evt)
	}

	emit("INDEXING", "正在构建共享基座内存索引与加载全池快照...", nil)

	// 加载当前产品启用仓库的非删除 ProtoFile 与最新源码（保留系统基座仓）
	var repos []models.GitRepo
	repoQ := gitrepo.ApplyGitRepoProductFilter(db.WithContext(ctx), "", opts.ProductID).Order("id ASC")
	if err := repoQ.Find(&repos).Error; err != nil {
		return nil, nil, failPoolRun(ctx, db, &run, startedAt, err)
	}
	if err := normalize.FilterPoolRepos(ctx, db, opts.ProductID, repos); err != nil {
		return nil, nil, failPoolRun(ctx, db, &run, startedAt, err)
	}
	if opts.BaseIndex == nil {
		idx, err := BuildSharedBaseMemoryIndex(ctx, govDoc.Global.SharedBaseSources, opts.CodesDir, &govDoc, repos...)
		if err != nil {
			return nil, nil, failPoolRun(ctx, db, &run, startedAt, err)
		}
		opts.BaseIndex = idx
	}
	repoByID := make(map[uint64]models.GitRepo, len(repos))
	repoIDs := make([]uint64, 0, len(repos))
	for _, r := range repos {
		repoByID[r.ID] = r
		repoIDs = append(repoIDs, r.ID)
	}
	if opts.PassiveHarvester == nil && strings.TrimSpace(opts.CodesDir) != "" {
		opts.PassiveHarvester = NewPassiveRepoHarvester(opts.CodesDir, repos, &govDoc)
	}

	var owners []models.ProtoImportOwner
	_ = db.WithContext(ctx).Where("product_id = ? AND source = ?", opts.ProductID, models.ImportOwnerSourceManual).Find(&owners).Error
	manualOwnerByPath := make(map[string]uint64, len(owners))
	for _, o := range owners {
		manualOwnerByPath[normalize.NormalizeLogicalPath(o.LogicalPath, stripPG)] = o.OwnerBundleID
	}
	opts.ManualOwners = manualOwnerByPath

	var dbFiles []models.ProtoFile
	if len(repoIDs) > 0 {
		if err := db.WithContext(ctx).Where("is_deleted = false AND git_repo_id IN ?", repoIDs).Order("id ASC").Find(&dbFiles).Error; err != nil {
			return nil, nil, failPoolRun(ctx, db, &run, startedAt, err)
		}
	}

	verIDs := make([]uint64, 0, len(dbFiles))
	for _, f := range dbFiles {
		if f.LatestVersionID != nil && *f.LatestVersionID > 0 {
			verIDs = append(verIDs, *f.LatestVersionID)
		}
	}
	verMap := make(map[uint64]models.ProtoFileVersion, len(verIDs))
	if len(verIDs) > 0 {
		var vers []models.ProtoFileVersion
		if err := db.WithContext(ctx).Where("id IN ?", verIDs).Find(&vers).Error; err == nil {
			for _, v := range vers {
				verMap[v.ProtoFileID] = v
			}
		}
	}

	inputs := make([]PoolFileInput, 0, len(dbFiles))
	for _, f := range dbFiles {
		r, ok := repoByID[f.GitRepoID]
		if !ok || (!r.SyncEnabled && r.PlatformRepoID != SystemSharedBasePlatformRepoID) {
			continue
		}
		v := verMap[f.ID]
		var imps []string
		if len(f.ImportsJSON) > 0 {
			_ = json.Unmarshal(f.ImportsJSON, &imps)
		}
		var syms []normalize.ParsedProtoSymbol
		if len(f.SymbolsJSON) > 0 {
			_ = json.Unmarshal(f.SymbolsJSON, &syms)
		}
		var lm map[int]int
		if len(f.LineMapJSON) > 0 {
			_ = json.Unmarshal(f.LineMapJSON, &lm)
		}
		baseContent := v.StageBContentText
		stageBContent := v.StageBContentText
		pkgName := f.PackageName
		contentSHA := f.ContentSHA256
		if baseContent != "" {
			sum := sha256.Sum256([]byte(baseContent))
			contentSHA = hex.EncodeToString(sum[:])
			if gate := normalize.ParseProtoSyntaxOnly(f.FilePath, []byte(baseContent)); gate.Passed {
				pkgName = gate.PackageName
				imps = gate.Imports
				syms = gate.Symbols
			}
		} else {
			baseContent = v.ContentText
			if f.AutoFixCount == 0 && baseContent != "" {
				stageBContent = baseContent
			}
		}
		inputs = append(inputs, PoolFileInput{
			ProtoFileID:         f.ID,
			GitRepoID:           f.GitRepoID,
			RepoName:            r.Name,
			SubsystemSlug:       r.SubsystemSlug,
			BundleID:            f.BundleID,
			Category:            f.Category,
			RepoFilePath:        f.RepoFilePath,
			CleanRelPath:        f.CleanRelPath,
			OriginalFilePath:    f.FilePath,
			LogicalPath:         f.FilePath,
			HasExplicitMapping:  len(r.StripPrefixes()) > 0 || len(r.PathRewrites()) > 0,
			Content:             baseContent,
			StageBContent:       stageBContent,
			RawContent:          v.RawContentText,
			ContentSHA256:       contentSHA,
			RawBlobSHA:          f.RawBlobSHA,
			PackageName:         pkgName,
			Imports:             imps,
			Symbols:             syms,
			LineMap:             lm,
			IsUServiceSource:    f.IsUServiceSource,
			IsHarvestedBase:     f.IsHarvestedBase,
			PipelineStatus:      f.PipelineStatus,
			QuarantineStage:     f.QuarantineStage,
			StatusReason:        f.StatusReason,
			ManualOwnerBundleID: manualOwnerByPath[normalize.NormalizeLogicalPath(f.FilePath, stripPG)],
		})
	}

	emit("RECONCILING", "正在执行 Stage C+ 全池投票、闭包收敛与编译自愈...", nil)

	out, err := ReconcilePoolInMemory(ctx, inputs, opts)
	if err != nil {
		return nil, nil, failPoolRun(ctx, db, &run, startedAt, err)
	}

	// 将协调结果、R4 新收割基座及 R7 修复写回 DB
	if err := persistPoolReconcileOutputWithGov(ctx, db, out, opts.BaseIndex, opts.GovernanceConfig); err != nil {
		return nil, nil, failPoolRun(ctx, db, &run, startedAt, err)
	}

	// 原子导出 workspace/ 与 .clean-report.json（M42 扩展 TreeKindWorkspace；此处按钩子安全执行）
	workspaceVer := ""
	if workspaceExportHook != nil {
		ver, _, wErr := workspaceExportHook(opts.ProtosDir, run.ID, out)
		if wErr != nil {
			return nil, nil, failPoolRun(ctx, db, &run, startedAt, wErr)
		}
		workspaceVer = ver
	}

	// ADR-38 M64 触发器 ①：Stage C+ 全池仲裁落库后自动执行 ProtoFile 设计期归属物化重算
	if _, ownErr := topology.ReconcileProtoFileOwnership(ctx, db, topology.ReconcileOwnershipOptions{
		ProductID: opts.ProductID,
	}); ownErr != nil {
		log.Printf("[PoolReconciler] 警告: ADR-38 归属物化重算未完成: %v", ownErr)
	}

	fin := time.Now().UTC()
	reportBytes, _ := json.Marshal(out.Report)
	run.Status = models.PoolReconcileStatusCompleted
	run.TotalFiles = out.Report.Stats.TotalFiles
	run.ServiceCount = out.Report.Stats.ServiceCount
	run.ClosureFileCount = out.Report.Stats.ClosureFileCount
	run.HarvestedBaseCount = out.Report.Stats.HarvestedBaseCount
	run.LogicalPathCount = out.Report.Stats.LogicalPathCount
	run.ConflictCount = out.Report.Stats.ConflictCount
	run.AutoFixCount = out.Report.Stats.AutoFixCount
	run.QuarantinedCount = out.Report.Stats.QuarantinedCount
	run.BareImportExpandedCount = out.Report.Stats.BareImportExpandedCount
	run.PostStripCollisionCount = out.Report.Stats.PostStripCollisionCount
	run.WorkspaceVersion = workspaceVer
	if fp, fpErr := ComputePoolInputFingerprint(ctx, db, opts.ProductID); fpErr == nil {
		run.InputFingerprint = fp
	}
	run.ReportJSON = datatypes.JSON(reportBytes)
	run.DurationMs = fin.Sub(startedAt).Milliseconds()
	run.FinishedAt = &fin

	if err := db.WithContext(ctx).Save(&run).Error; err != nil {
		return nil, nil, err
	}

	completeMsg := "全池 Stage C+ 编译收敛与工作区导出完成"
	if out.Report.Stats.R8BudgetExhausted {
		completeMsg = fmt.Sprintf("全池 Stage C+ 收敛完成（警告：R8 已达 %d 轮上限，仍有 %d 个编译错误未收敛）",
			out.Report.Stats.R8Rounds, out.Report.Stats.CompileErrorCount)
	}
	emit("COMPLETED", completeMsg, &out.Report)
	return &run, &out.Report, nil
}

// workspaceExportHook 允许 M42 接入 WriteAndSwitchWorkspace 导出 workspace/ 与 .clean-report.json。
var workspaceExportHook func(protosDir string, runID uint64, out *PoolReconcileOutput) (versionName string, linkPath string, err error)

func failPoolRun(ctx context.Context, db *gorm.DB, run *models.ProtoPoolReconcileRun, startedAt time.Time, cause error) error {
	fin := time.Now().UTC()
	run.Status = models.PoolReconcileStatusFailed
	run.ErrorMessage = cause.Error()
	run.DurationMs = fin.Sub(startedAt).Milliseconds()
	run.FinishedAt = &fin
	_ = db.WithContext(ctx).Save(run).Error
	return cause
}

func persistPoolReconcileOutput(ctx context.Context, db *gorm.DB, out *PoolReconcileOutput, baseIdx *SharedBaseMemoryIndex) error {
	return persistPoolReconcileOutputWithGov(ctx, db, out, baseIdx, nil)
}

func persistPoolReconcileOutputWithGov(ctx context.Context, db *gorm.DB, out *PoolReconcileOutput, _ *SharedBaseMemoryIndex, govDoc *normalize.GovernanceConfigDoc) error {
	if out == nil {
		return nil
	}
	var sysRepo *models.GitRepo
	var sysBundle *models.GitProtoBundle
	sysNormVer := normalize.RuleNormalizerBaseVersion
	needSysRepo := false
	for _, st := range out.Files {
		if st.ProtoFileID == 0 && st.IsHarvestedBase {
			needSysRepo = true
			break
		}
	}
	if needSysRepo {
		var err error
		sysRepo, sysBundle, err = EnsureSystemSharedBaseRepoAndBundle(ctx, db, out.ProductID)
		if err != nil {
			return err
		}
		if sysRepo != nil {
			if v := normalize.ExpectedRepoNormalizerVersion(*sysRepo, govDoc); v != "" {
				sysNormVer = v
			}
		}
	}

	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()

		batchByID := make(map[uint64]*PoolFileState, len(out.Files))
		bundleSet := make(map[uint64]struct{})
		missingBundleIDs := make([]uint64, 0)
		for _, st := range out.Files {
			if st == nil {
				continue
			}
			if st.ProtoFileID > 0 {
				batchByID[st.ProtoFileID] = st
				if st.BundleID > 0 {
					bundleSet[st.BundleID] = struct{}{}
				} else {
					missingBundleIDs = append(missingBundleIDs, st.ProtoFileID)
				}
			} else if st.BundleID > 0 {
				bundleSet[st.BundleID] = struct{}{}
			}
		}
		if sysBundle != nil && sysBundle.ID > 0 {
			bundleSet[sysBundle.ID] = struct{}{}
		}
		if len(missingBundleIDs) > 0 {
			sort.Slice(missingBundleIDs, func(i, j int) bool { return missingBundleIDs[i] < missingBundleIDs[j] })
			type idBundleRow struct {
				ID       uint64
				BundleID uint64
			}
			var resolved []idBundleRow
			if err := tx.Model(&models.ProtoFile{}).
				Select("id, bundle_id").
				Where("id IN ? AND is_deleted = false", missingBundleIDs).
				Scan(&resolved).Error; err != nil {
				return err
			}
			for _, r := range resolved {
				if r.BundleID > 0 {
					bundleSet[r.BundleID] = struct{}{}
				}
			}
		}

		dbCurPathByID := make(map[uint64]string)
		dbCurBundleByID := make(map[uint64]uint64)
		finalOccupiedByBundle := make(map[uint64]map[string]bool)
		wantedTargetByBundle := make(map[uint64]map[string]uint64)

		ensureBundleMap := func(bid uint64) {
			if finalOccupiedByBundle[bid] == nil {
				finalOccupiedByBundle[bid] = make(map[string]bool)
			}
			if wantedTargetByBundle[bid] == nil {
				wantedTargetByBundle[bid] = make(map[string]uint64)
			}
		}

		if len(bundleSet) > 0 {
			bundleIDs := make([]uint64, 0, len(bundleSet))
			for bid := range bundleSet {
				bundleIDs = append(bundleIDs, bid)
			}
			sort.Slice(bundleIDs, func(i, j int) bool { return bundleIDs[i] < bundleIDs[j] })

			type existingBundlePathRow struct {
				ID       uint64
				BundleID uint64
				FilePath string
			}
			var existingRows []existingBundlePathRow
			if err := tx.Model(&models.ProtoFile{}).
				Select("id, bundle_id, file_path").
				Where("bundle_id IN ? AND is_deleted = false", bundleIDs).
				Order("id ASC").
				Scan(&existingRows).Error; err != nil {
				return err
			}
			for _, row := range existingRows {
				dbCurPathByID[row.ID] = row.FilePath
				dbCurBundleByID[row.ID] = row.BundleID
				if batchByID[row.ID] == nil {
					ensureBundleMap(row.BundleID)
					finalOccupiedByBundle[row.BundleID][row.FilePath] = true
				}
			}
		}

		// DB 兜底碰撞预检（防止未在 out.Files 中加载的存量行或同 Bundle 遗漏冲突触发 23505）
		dbAdjusted := false
		conflictLPSet := make(map[string]struct{}, len(out.Report.Conflicts))
		for _, c := range out.Report.Conflicts {
			if c.LogicalPath != "" {
				conflictLPSet[c.LogicalPath] = struct{}{}
			}
		}
		for _, st := range out.Files {
			if st == nil || st.ProtoFileID == 0 {
				continue
			}
			bid := st.BundleID
			if bid == 0 {
				bid = dbCurBundleByID[st.ProtoFileID]
			}
			if bid == 0 {
				continue
			}
			ensureBundleMap(bid)
			used := finalOccupiedByBundle[bid]
			if used[st.LogicalPath] {
				collidingLP := st.LogicalPath
				var fallback string
				if curPath := dbCurPathByID[st.ProtoFileID]; curPath != "" && !used[curPath] {
					fallback = curPath
				} else {
					fallback = pickUniqueBundleFallbackPath(st, collidingLP, used, true)
				}
				st.LogicalPath = fallback
				st.InServiceClosure = false
				if st.AliasOf != "" {
					st.IsExternalCopy = true
				} else {
					if st.PipelineStatus != models.ProtoPipelineQuarantined {
						st.PipelineStatus = models.ProtoPipelineQuarantined
						st.QuarantineStage = models.ProtoQuarantineStageReconcileR8
						st.IsExternalCopy = true
						st.StatusReason = fmt.Sprintf(
							"INTRA_BUNDLE_PATH_CONFLICT: 同 Bundle 逻辑路径 %s 与库内既有记录冲突，已保留可区分坐标 %s",
							collidingLP, fallback,
						)
						out.Report.Quarantined = append(out.Report.Quarantined, PoolQuarantinedEntry{
							ProtoFileID:  st.ProtoFileID,
							LogicalPath:  fallback,
							RepoName:     st.RepoName,
							RepoFilePath: st.RepoFilePath,
							Reason:       st.StatusReason,
							ErrorCount:   1,
							IsRootCause:  true,
						})
					}
					if _, exists := conflictLPSet[collidingLP]; !exists {
						conflictLPSet[collidingLP] = struct{}{}
						out.Report.Conflicts = append(out.Report.Conflicts, PoolConflictEntry{
							LogicalPath: collidingLP,
							Reason:      "INTRA_BUNDLE_PATH_CONFLICT",
							Candidates: []PoolConflictCandidate{
								{
									ProtoFileID:   st.ProtoFileID,
									GitRepoID:     st.GitRepoID,
									RepoName:      st.RepoName,
									BundleID:      bid,
									SubsystemSlug: st.SubsystemSlug,
									RepoFilePath:  st.RepoFilePath,
									CleanRelPath:  st.CleanRelPath,
									ContentSHA256: st.ContentSHA256,
									IsWinner:      false,
								},
							},
						})
					}
				}
				dbAdjusted = true
			}
			used[st.LogicalPath] = true
			wantedTargetByBundle[bid][st.LogicalPath] = st.ProtoFileID
		}

		// Phase 1：消除同 Bundle 交换/链式改名导致的逐行 UPDATE 瞬态 23505
		var needTempMove []*PoolFileState
		for _, st := range out.Files {
			if st == nil || st.ProtoFileID == 0 {
				continue
			}
			bid := st.BundleID
			if bid == 0 {
				bid = dbCurBundleByID[st.ProtoFileID]
			}
			curPath := dbCurPathByID[st.ProtoFileID]
			if bid == 0 || curPath == "" || curPath == st.LogicalPath {
				continue
			}
			if holder := wantedTargetByBundle[bid][curPath]; holder > 0 && holder != st.ProtoFileID {
				needTempMove = append(needTempMove, st)
			}
		}
		sort.Slice(needTempMove, func(i, j int) bool {
			return needTempMove[i].ProtoFileID < needTempMove[j].ProtoFileID
		})
		for _, st := range needTempMove {
			tmpPath := fmt.Sprintf("__reconcile_tmp__/%d", st.ProtoFileID)
			if err := tx.Model(&models.ProtoFile{}).Where("id = ?", st.ProtoFileID).Update("file_path", tmpPath).Error; err != nil {
				return err
			}
		}

		// Phase 2：写入最终逻辑路径、状态及版本内容
		for _, st := range out.Files {
			impsJSON, _ := json.Marshal(gitrepo.NonNilStringsSlice(st.Imports))
			symsJSON, _ := json.Marshal(st.Symbols)
			var lmJSON datatypes.JSON
			if len(st.LineMap) > 0 {
				if b, err := json.Marshal(st.LineMap); err == nil {
					lmJSON = datatypes.JSON(b)
				}
			}

			if st.ProtoFileID == 0 && st.IsHarvestedBase && sysRepo != nil && sysBundle != nil {
				// 检查系统基座仓下是否已存在该逻辑路径记录，避免重复插入违反 uk_contract_pfile_bundle_path
				var existing models.ProtoFile
				_ = tx.Where("bundle_id = ? AND file_path = ? AND is_deleted = false", sysBundle.ID, st.LogicalPath).Limit(1).Find(&existing).Error
				if existing.ID > 0 {
					st.ProtoFileID = existing.ID
					st.GitRepoID = existing.GitRepoID
					st.BundleID = existing.BundleID
				} else {
					ensureBundleMap(sysBundle.ID)
					if finalOccupiedByBundle[sysBundle.ID][st.LogicalPath] {
						collidingLP := st.LogicalPath
						fallback := pickUniqueBundleFallbackPath(st, collidingLP, finalOccupiedByBundle[sysBundle.ID], true)
						st.LogicalPath = fallback
						st.InServiceClosure = false
						st.PipelineStatus = models.ProtoPipelineQuarantined
						st.QuarantineStage = models.ProtoQuarantineStageReconcileR8
						st.IsExternalCopy = true
						st.StatusReason = fmt.Sprintf(
							"INTRA_BUNDLE_PATH_CONFLICT: 共享基座逻辑路径 %s 与同 Bundle 既有文件冲突，已保留可区分坐标 %s",
							collidingLP, fallback,
						)
						out.Report.Quarantined = append(out.Report.Quarantined, PoolQuarantinedEntry{
							ProtoFileID:  st.ProtoFileID,
							LogicalPath:  fallback,
							RepoName:     st.RepoName,
							RepoFilePath: st.RepoFilePath,
							Reason:       st.StatusReason,
							ErrorCount:   1,
							IsRootCause:  true,
						})
						dbAdjusted = true
					}
					finalOccupiedByBundle[sysBundle.ID][st.LogicalPath] = true
					pf := models.ProtoFile{
						GitRepoID:         sysRepo.ID,
						BundleID:          sysBundle.ID,
						TargetSchemaName:  sysBundle.TargetSchemaName,
						Category:          models.ProtoCategoryBaseLib,
						FilePath:          st.LogicalPath,
						RepoFilePath:      st.RepoFilePath,
						CleanRelPath:      st.CleanRelPath,
						PackageName:       st.PackageName,
						RawBlobSHA:        st.RawBlobSHA,
						NormalizerVersion: sysNormVer,
						PipelineStatus:    st.PipelineStatus,
						QuarantineStage:   st.QuarantineStage,
						StatusReason:      st.StatusReason,
						LineMapJSON:       lmJSON,
						IsExternalCopy:    st.IsExternalCopy,
						IsUServiceSource:  st.IsUServiceSource,
						InServiceClosure:  st.InServiceClosure,
						IsHarvestedBase:   true,
						AutoFixCount:      st.AutoFixCount,
						ImportsJSON:       datatypes.JSON(impsJSON),
						SymbolsJSON:       datatypes.JSON(symsJSON),
						ContentSHA256:     st.ContentSHA256,
						LineCount:         gitrepo.CountNormalizedLines(st.Content),
						LatestVersionNum:  1,
						LatestCommitSHA:   "r4-harvest",
					}
					if err := tx.Create(&pf).Error; err != nil {
						return err
					}
					ver := models.ProtoFileVersion{
						ProtoFileID:       pf.ID,
						Version:           1,
						VersionTag:        "r4-harvest",
						SourceType:        models.ProtoSourceGitSync,
						CommitSHA:         "r4-harvest",
						CommitMessage:     "ADR-28 R4 共享基座自动收割",
						RawContentText:    st.RawContent,
						StageBContentText: st.Content,
						ContentText:       st.Content,
						ContentSHA256:     st.ContentSHA256,
						LineCount:         pf.LineCount,
						CommittedAt:       now,
					}
					if err := tx.Create(&ver).Error; err != nil {
						return err
					}
					if err := tx.Model(&pf).Update("latest_version_id", ver.ID).Error; err != nil {
						return err
					}
					st.ProtoFileID = pf.ID
					st.GitRepoID = sysRepo.ID
					st.BundleID = sysBundle.ID
					continue
				}
			}

			if st.ProtoFileID == 0 {
				continue
			}

			if st.PipelineStatus == models.ProtoPipelineNormalized {
				st.QuarantineStage = models.ProtoQuarantineStageNone
				st.StatusReason = ""
			}
			updates := map[string]any{
				"file_path":          st.LogicalPath,
				"clean_rel_path":     st.CleanRelPath,
				"pipeline_status":    st.PipelineStatus,
				"quarantine_stage":   st.QuarantineStage,
				"status_reason":      st.StatusReason,
				"is_external_copy":   st.IsExternalCopy,
				"is_uservice_source": st.IsUServiceSource,
				"in_service_closure": st.InServiceClosure,
				"is_harvested_base":  st.IsHarvestedBase,
				"auto_fix_count":     st.AutoFixCount,
				"imports_json":       datatypes.JSON(impsJSON),
				"symbols_json":       datatypes.JSON(symsJSON),
				"content_sha256":     st.ContentSHA256,
				"line_count":         gitrepo.CountNormalizedLines(st.Content),
			}
			if len(lmJSON) > 0 {
				updates["line_map_json"] = lmJSON
			}
			if err := tx.Model(&models.ProtoFile{}).Where("id = ?", st.ProtoFileID).Updates(updates).Error; err != nil {
				return err
			}
			if st.AutoFixCount > 0 || st.Content != "" {
				var curPF models.ProtoFile
				if err := tx.Select("id, latest_version_id").First(&curPF, st.ProtoFileID).Error; err == nil && curPF.LatestVersionID != nil && *curPF.LatestVersionID > 0 {
					_ = tx.Model(&models.ProtoFileVersion{}).Where("id = ?", *curPF.LatestVersionID).Updates(map[string]any{
						"content_text":   st.Content,
						"content_sha256": st.ContentSHA256,
						"line_count":     gitrepo.CountNormalizedLines(st.Content),
					}).Error
					if st.StageBContent != "" {
						_ = tx.Model(&models.ProtoFileVersion{}).
							Where("id = ? AND stage_b_content_text = ''", *curPF.LatestVersionID).
							Update("stage_b_content_text", st.StageBContent).Error
					}
				}
			}
		}
		if dbAdjusted {
			sort.Slice(out.Report.Conflicts, func(i, j int) bool {
				return out.Report.Conflicts[i].LogicalPath < out.Report.Conflicts[j].LogicalPath
			})
			sort.Slice(out.Report.Quarantined, func(i, j int) bool {
				if out.Report.Quarantined[i].LogicalPath != out.Report.Quarantined[j].LogicalPath {
					return out.Report.Quarantined[i].LogicalPath < out.Report.Quarantined[j].LogicalPath
				}
				if out.Report.Quarantined[i].RepoName != out.Report.Quarantined[j].RepoName {
					return out.Report.Quarantined[i].RepoName < out.Report.Quarantined[j].RepoName
				}
				return out.Report.Quarantined[i].RepoFilePath < out.Report.Quarantined[j].RepoFilePath
			})
			recomputeReportSummaryStats(out.Files, &out.Report, out.Report.Stats.BareImportExpandedCount)
		}
		return SyncR3WinnersToImportOwners(ctx, tx, out)
	})
}

// ComputePoolInputFingerprint 计算全池参与收敛与编译文件集合的确定性输入快照指纹。
func ComputePoolInputFingerprint(ctx context.Context, db *gorm.DB, productID ...uint) (string, error) {
	if db == nil {
		return "", errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pid := uint(0)
	if len(productID) > 0 {
		pid = productID[0]
	}
	type fpRow struct {
		ID             uint64
		FilePath       string
		ContentSHA256  string
		PipelineStatus string
	}
	var rows []fpRow
	q := db.WithContext(ctx).
		Table("contract_proto_files AS f").
		Select("f.id, f.file_path, f.content_sha256, f.pipeline_status").
		Joins("JOIN contract_git_repos AS r ON r.id = f.git_repo_id").
		Where("f.is_deleted = false AND (r.sync_enabled = true OR r.platform_repo_id = ?)", SystemSharedBasePlatformRepoID)
	q = gitrepo.ApplyGitRepoProductFilter(q, "r", pid)
	if pid > 0 {
		scope, err := normalize.LoadCollectionScope(ctx, db, pid)
		if err != nil {
			return "", err
		}
		q = q.Where("r.platform_repo_id IN ?", append(scope.IDs(0), SystemSharedBasePlatformRepoID))
	}
	if err := q.Order("f.id ASC").Scan(&rows).Error; err != nil {
		return "", err
	}
	h := sha256.New()
	for _, r := range rows {
		_, _ = fmt.Fprintf(h, "%d|%s|%s|%s\n", r.ID, r.FilePath, r.ContentSHA256, r.PipelineStatus)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// SyncR3WinnersToImportOwners 在同一事务内将多候选 R3 胜出方以 R3_AUTO 写入 contract_proto_import_owners，
// 不覆盖 MANUAL 与 BASE_LIB，并清理本轮已不存在冲突的过期 R3_AUTO 记录。
func SyncR3WinnersToImportOwners(ctx context.Context, tx *gorm.DB, out *PoolReconcileOutput) error {
	if out == nil {
		return nil
	}
	type winnerSpec struct {
		GitRepoID uint64
		BundleID  uint64
	}
	multiWinnerByLP := make(map[string]winnerSpec, len(out.Report.Conflicts))
	conflictLPs := make(map[string]struct{}, len(out.Report.Conflicts))
	for _, c := range out.Report.Conflicts {
		if c.LogicalPath != "" {
			conflictLPs[c.LogicalPath] = struct{}{}
		}
	}
	for _, st := range out.Files {
		if st.LogicalPath == "" || st.PipelineStatus == models.ProtoPipelineQuarantined || st.IsExternalCopy {
			continue
		}
		if _, isMulti := conflictLPs[st.LogicalPath]; !isMulti {
			continue
		}
		if st.GitRepoID > 0 && st.BundleID > 0 {
			multiWinnerByLP[st.LogicalPath] = winnerSpec{
				GitRepoID: st.GitRepoID,
				BundleID:  st.BundleID,
			}
		}
	}

	var existingOwners []models.ProtoImportOwner
	if err := tx.WithContext(ctx).Where("product_id = ?", out.ProductID).Find(&existingOwners).Error; err != nil {
		return err
	}
	existingByLP := make(map[string]models.ProtoImportOwner, len(existingOwners))
	for _, ow := range existingOwners {
		existingByLP[ow.LogicalPath] = ow
		if ow.Source == models.ImportOwnerSourceR3Auto {
			if _, keep := multiWinnerByLP[ow.LogicalPath]; !keep {
				if err := tx.WithContext(ctx).Delete(&models.ProtoImportOwner{}, ow.ID).Error; err != nil {
					return err
				}
			}
		}
	}

	keys := make([]string, 0, len(multiWinnerByLP))
	for lp := range multiWinnerByLP {
		keys = append(keys, lp)
	}
	sort.Strings(keys)

	for _, lp := range keys {
		w := multiWinnerByLP[lp]
		if existing, ok := existingByLP[lp]; ok {
			if existing.Source == models.ImportOwnerSourceManual || existing.Source == models.ImportOwnerSourceBaseLib {
				continue
			}
			if existing.OwnerGitRepoID != w.GitRepoID || existing.OwnerBundleID != w.BundleID || existing.Source != models.ImportOwnerSourceR3Auto {
				if err := tx.WithContext(ctx).Model(&models.ProtoImportOwner{}).Where("id = ?", existing.ID).Updates(map[string]any{
					"owner_git_repo_id": w.GitRepoID,
					"owner_bundle_id":   w.BundleID,
					"source":            models.ImportOwnerSourceR3Auto,
					"updated_by":        "pool_reconciler",
				}).Error; err != nil {
					return err
				}
			}
			continue
		}
		rec := models.ProtoImportOwner{
			ProductID:      out.ProductID,
			LogicalPath:    lp,
			OwnerGitRepoID: w.GitRepoID,
			OwnerBundleID:  w.BundleID,
			Source:         models.ImportOwnerSourceR3Auto,
			UpdatedBy:      "pool_reconciler",
		}
		if err := tx.WithContext(ctx).Create(&rec).Error; err != nil {
			return err
		}
	}
	return nil
}
