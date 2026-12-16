package gitclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"code-contract/models"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// ErrPoolReconcileRunNotFound 表示指定的全池协调运行记录不存在。
var ErrPoolReconcileRunNotFound = errors.New("全池协调运行记录不存在")

// RollbackAutoFixesRequest 定义按指定协调运行的 auto_fixes 审计记录批量还原源码内容的请求参数。
type RollbackAutoFixesRequest struct {
	ProductID         uint     `json:"-"`
	RunID             uint64   `json:"run_id"`
	FixKinds          []string `json:"fix_kinds,omitempty"`
	NewImportPrefixes []string `json:"new_import_prefixes,omitempty"`
	DryRun            bool     `json:"dry_run,omitempty"`
	TriggeredBy       string   `json:"-"`
	AlreadyLocked     bool     `json:"-"`
}

// RollbackAutoFixFileItem 描述单个受影响文件的还原策略与摘要。
type RollbackAutoFixFileItem struct {
	ProtoFileID   uint64 `json:"proto_file_id"`
	GitRepoID     uint64 `json:"git_repo_id"`
	BundleID      uint64 `json:"bundle_id"`
	FilePath      string `json:"file_path"`
	RepoName      string `json:"repo_name"`
	Strategy      string `json:"strategy"` // STAGE_B_BASELINE | RAW_RENORMALIZE | REVERSE_REPLAY
	MatchedFixes  int    `json:"matched_fixes"`
	RevertedFixes int    `json:"reverted_fixes"`
	OldSHA256     string `json:"old_sha256"`
	NewSHA256     string `json:"new_sha256"`
	Changed       bool   `json:"changed"`
}

// RollbackAutoFixesResult 汇总批量回滚操作的命中统计与单文件结果。
type RollbackAutoFixesResult struct {
	RunID               uint64                    `json:"run_id"`
	DryRun              bool                      `json:"dry_run"`
	MatchedEntryCount   int                       `json:"matched_entry_count"`
	TargetedFileCount   int                       `json:"targeted_file_count"`
	RestoredFileCount   int                       `json:"restored_file_count"`
	UnchangedFileCount  int                       `json:"unchanged_file_count"`
	SkippedMissingFiles int                       `json:"skipped_missing_files"`
	Files               []RollbackAutoFixFileItem `json:"files"`
}

// RollbackPoolAutoFixes 按指定 ProtoPoolReconcileRun 的 auto_fixes 审计记录无损还原文件源码与元数据：
// 还原优先级：1) Stage B 基线 (stage_b_content_text) -> 2) RawContentText 免网络重洗 -> 3) auto_fixes 逆序精确反向重放。
func RollbackPoolAutoFixes(ctx context.Context, db *gorm.DB, req RollbackAutoFixesRequest) (*RollbackAutoFixesResult, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if req.RunID == 0 {
		return nil, errors.New("run_id 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var run models.ProtoPoolReconcileRun
	if err := db.WithContext(ctx).First(&run, req.RunID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: #%d", ErrPoolReconcileRunNotFound, req.RunID)
		}
		return nil, err
	}
	if req.ProductID > 0 && run.ProductID != req.ProductID {
		return nil, fmt.Errorf("%w: #%d", ErrPoolReconcileRunNotFound, req.RunID)
	}

	if !req.DryRun && !req.AlreadyLocked {
		lk, lErr := TryAcquirePipelineLock(ctx, db, PipelineLockHolder{
			ProductID: run.ProductID,
			VersionID: run.VersionID,
			JobType:   "ROLLBACK_AUTO_FIXES",
			JobID:     req.RunID,
			Holder:    strings.TrimSpace(req.TriggeredBy),
		})
		if lErr != nil {
			return nil, lErr
		}
		defer lk.Release()
	}

	var report PoolReconcileReport
	if len(run.ReportJSON) > 0 {
		if err := json.Unmarshal(run.ReportJSON, &report); err != nil {
			return nil, fmt.Errorf("解析 run #%d report_json 失败: %w", req.RunID, err)
		}
	}

	kindFilter := make(map[string]struct{})
	matchAllKinds := false
	rawKinds := req.FixKinds
	if len(rawKinds) == 0 {
		rawKinds = []string{"fix(a)"}
	}
	for _, k := range rawKinds {
		tk := strings.ToLower(strings.TrimSpace(k))
		if tk == "" {
			continue
		}
		if tk == "*" {
			matchAllKinds = true
			break
		}
		kindFilter[tk] = struct{}{}
	}
	prefixes := make([]string, 0, len(req.NewImportPrefixes))
	for _, p := range req.NewImportPrefixes {
		tp := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"), "/")
		if tp != "" {
			prefixes = append(prefixes, tp)
		}
	}

	type fixGroupKey struct {
		RepoID   uint64
		BundleID uint64
		FilePath string
	}
	grouped := make(map[fixGroupKey][]PoolAutoFixEntry)
	matchedEntryCount := 0
	for _, fx := range report.AutoFixes {
		fk := strings.ToLower(strings.TrimSpace(fx.FixKind))
		if !matchAllKinds {
			if _, ok := kindFilter[fk]; !ok {
				continue
			}
		}
		if len(prefixes) > 0 {
			newImp := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(fx.NewImport), "\\", "/"), "/")
			hitPrefix := false
			for _, pfx := range prefixes {
				if strings.HasPrefix(newImp, pfx) {
					hitPrefix = true
					break
				}
			}
			if !hitPrefix {
				continue
			}
		}
		matchedEntryCount++
		gk := fixGroupKey{
			RepoID:   fx.RepoID,
			BundleID: fx.BundleID,
			FilePath: strings.TrimSpace(fx.FilePath),
		}
		grouped[gk] = append(grouped[gk], fx)
	}

	res := &RollbackAutoFixesResult{
		RunID:             req.RunID,
		DryRun:            req.DryRun,
		MatchedEntryCount: matchedEntryCount,
		Files:             make([]RollbackAutoFixFileItem, 0, len(grouped)),
	}
	if len(grouped) == 0 {
		return res, nil
	}

	var allFiles []models.ProtoFile
	if err := db.WithContext(ctx).Where("is_deleted = false").Order("id ASC").Find(&allFiles).Error; err != nil {
		return nil, err
	}
	type repoBundlePathKey struct {
		RepoID   uint64
		BundleID uint64
		Path     string
	}
	type repoPathKey struct {
		RepoID uint64
		Path   string
	}
	byExact := make(map[repoBundlePathKey]models.ProtoFile, len(allFiles))
	byRepoPath := make(map[repoPathKey]models.ProtoFile, len(allFiles))
	byPath := make(map[string]models.ProtoFile, len(allFiles))
	for _, pf := range allFiles {
		if pf.BundleID > 0 && pf.FilePath != "" {
			k := repoBundlePathKey{RepoID: pf.GitRepoID, BundleID: pf.BundleID, Path: pf.FilePath}
			if _, exists := byExact[k]; !exists {
				byExact[k] = pf
			}
		}
		if pf.FilePath != "" {
			rk := repoPathKey{RepoID: pf.GitRepoID, Path: pf.FilePath}
			if _, exists := byRepoPath[rk]; !exists {
				byRepoPath[rk] = pf
			}
			if _, exists := byPath[pf.FilePath]; !exists {
				byPath[pf.FilePath] = pf
			}
		}
		if pf.CleanRelPath != "" {
			rk := repoPathKey{RepoID: pf.GitRepoID, Path: pf.CleanRelPath}
			if _, exists := byRepoPath[rk]; !exists {
				byRepoPath[rk] = pf
			}
			if _, exists := byPath[pf.CleanRelPath]; !exists {
				byPath[pf.CleanRelPath] = pf
			}
		}
	}

	// 按合并后的 ProtoFileID 去重，避免同文件多条键重复处理
	fixesByFileID := make(map[uint64][]PoolAutoFixEntry)
	pfByID := make(map[uint64]models.ProtoFile)
	groupKeys := make([]fixGroupKey, 0, len(grouped))
	for gk := range grouped {
		groupKeys = append(groupKeys, gk)
	}
	sort.Slice(groupKeys, func(i, j int) bool {
		if groupKeys[i].RepoID != groupKeys[j].RepoID {
			return groupKeys[i].RepoID < groupKeys[j].RepoID
		}
		if groupKeys[i].BundleID != groupKeys[j].BundleID {
			return groupKeys[i].BundleID < groupKeys[j].BundleID
		}
		return groupKeys[i].FilePath < groupKeys[j].FilePath
	})

	for _, gk := range groupKeys {
		var matched *models.ProtoFile
		if gk.BundleID > 0 {
			if pf, ok := byExact[repoBundlePathKey{RepoID: gk.RepoID, BundleID: gk.BundleID, Path: gk.FilePath}]; ok {
				matched = &pf
			}
		}
		if matched == nil && gk.RepoID > 0 {
			if pf, ok := byRepoPath[repoPathKey{RepoID: gk.RepoID, Path: gk.FilePath}]; ok {
				matched = &pf
			}
		}
		if matched == nil {
			if pf, ok := byPath[gk.FilePath]; ok {
				matched = &pf
			}
		}
		if matched == nil || matched.LatestVersionID == nil || *matched.LatestVersionID == 0 {
			res.SkippedMissingFiles++
			continue
		}
		pfByID[matched.ID] = *matched
		fixesByFileID[matched.ID] = append(fixesByFileID[matched.ID], grouped[gk]...)
	}

	if len(pfByID) == 0 {
		return res, nil
	}

	verIDs := make([]uint64, 0, len(pfByID))
	repoIDSet := make(map[uint64]struct{}, len(pfByID))
	fileIDs := make([]uint64, 0, len(pfByID))
	for fid, pf := range pfByID {
		fileIDs = append(fileIDs, fid)
		verIDs = append(verIDs, *pf.LatestVersionID)
		repoIDSet[pf.GitRepoID] = struct{}{}
	}
	sort.Slice(fileIDs, func(i, j int) bool { return fileIDs[i] < fileIDs[j] })

	var vers []models.ProtoFileVersion
	if err := db.WithContext(ctx).Where("id IN ?", verIDs).Find(&vers).Error; err != nil {
		return nil, err
	}
	verByID := make(map[uint64]models.ProtoFileVersion, len(vers))
	for _, v := range vers {
		verByID[v.ID] = v
	}

	repoIDs := make([]uint64, 0, len(repoIDSet))
	for rid := range repoIDSet {
		repoIDs = append(repoIDs, rid)
	}
	var repos []models.GitRepo
	if len(repoIDs) > 0 {
		if err := db.WithContext(ctx).Where("id IN ?", repoIDs).Find(&repos).Error; err != nil {
			return nil, err
		}
	}
	repoByID := make(map[uint64]models.GitRepo, len(repos))
	for _, r := range repos {
		repoByID[r.ID] = r
	}

	govDoc := DefaultGovernanceConfig()
	if snap, gErr := LoadActiveGovernanceConfig(ctx, db); gErr == nil && snap != nil {
		govDoc = snap.Doc
	}
	norm := NewRuleBasedNormalizer(&govDoc)

	type pendingUpdate struct {
		pf               models.ProtoFile
		ver              models.ProtoFileVersion
		restoredContent  string
		newSHA           string
		lineCount        int
		pkgName          string
		importsJSON      datatypes.JSON
		symbolsJSON      datatypes.JSON
		stageBToBackfill string
		item             RollbackAutoFixFileItem
	}
	updates := make([]pendingUpdate, 0, len(fileIDs))

	for _, fid := range fileIDs {
		pf := pfByID[fid]
		ver, ok := verByID[*pf.LatestVersionID]
		if !ok {
			res.SkippedMissingFiles++
			continue
		}
		repo := repoByID[pf.GitRepoID]
		fixes := fixesByFileID[fid]

		strategy := ""
		restored := ""
		stageBToBackfill := ""
		revertedCount := 0

		switch {
		case ver.StageBContentText != "":
			strategy = "STAGE_B_BASELINE"
			restored = ver.StageBContentText
			revertedCount = len(fixes)
		case ver.RawContentText != "":
			rp := pf.RepoFilePath
			if rp == "" {
				rp = pf.FilePath
			}
			auxJSON := BuildEffectiveRepoAuxJSON(repo, &govDoc)
			normOut, nErr := norm.Normalize(ctx, NormalizeInput{
				Repo:          repo,
				Files:         map[string][]byte{rp: []byte(ver.RawContentText)},
				AuxConfigJSON: auxJSON,
			})
			if nErr == nil {
				if nf, exists := normOut.Files[rp]; exists {
					strategy = "RAW_RENORMALIZE"
					restored = string(nf.CleanContent)
					stageBToBackfill = restored
					revertedCount = len(fixes)
				}
			}
		}
		if strategy == "" {
			strategy = "REVERSE_REPLAY"
			cur := ver.ContentText
			for i := len(fixes) - 1; i >= 0; i-- {
				fx := fixes[i]
				if fx.OldImport != "" && fx.NewImport != "" {
					if next, replaced := replaceImportPathInSource(cur, fx.NewImport, fx.OldImport); replaced {
						cur = next
						revertedCount++
					}
				}
			}
			restored = cur
		}

		sum := sha256.Sum256([]byte(restored))
		newSHA := hex.EncodeToString(sum[:])
		changed := restored != ver.ContentText || pf.AutoFixCount != 0

		pkgName := pf.PackageName
		var imps []string
		if len(pf.ImportsJSON) > 0 {
			_ = json.Unmarshal(pf.ImportsJSON, &imps)
		}
		var syms []ParsedProtoSymbol
		if len(pf.SymbolsJSON) > 0 {
			_ = json.Unmarshal(pf.SymbolsJSON, &syms)
		}
		if gate := ParseProtoSyntaxOnly(pf.FilePath, []byte(restored)); gate.Passed {
			pkgName = gate.PackageName
			imps = gate.Imports
			syms = gate.Symbols
		} else {
			var fallbackImps []string
			for _, ln := range strings.Split(restored, "\n") {
				if m := reImportPathLine.FindStringSubmatch(ln); len(m) >= 2 {
					fallbackImps = append(fallbackImps, m[1])
				}
			}
			imps = fallbackImps
		}
		impsJSON, _ := json.Marshal(nonNilStringsSlice(imps))
		symsJSON, _ := json.Marshal(syms)

		repoName := repo.Name
		if repoName == "" && len(fixes) > 0 {
			repoName = fixes[0].RepoName
		}
		item := RollbackAutoFixFileItem{
			ProtoFileID:   pf.ID,
			GitRepoID:     pf.GitRepoID,
			BundleID:      pf.BundleID,
			FilePath:      pf.FilePath,
			RepoName:      repoName,
			Strategy:      strategy,
			MatchedFixes:  len(fixes),
			RevertedFixes: revertedCount,
			OldSHA256:     ver.ContentSHA256,
			NewSHA256:     newSHA,
			Changed:       changed,
		}
		updates = append(updates, pendingUpdate{
			pf:               pf,
			ver:              ver,
			restoredContent:  restored,
			newSHA:           newSHA,
			lineCount:        countNormalizedLines(restored),
			pkgName:          pkgName,
			importsJSON:      datatypes.JSON(impsJSON),
			symbolsJSON:      datatypes.JSON(symsJSON),
			stageBToBackfill: stageBToBackfill,
			item:             item,
		})
	}

	res.TargetedFileCount = len(updates)
	for _, u := range updates {
		res.Files = append(res.Files, u.item)
		if u.item.Changed {
			res.RestoredFileCount++
		} else {
			res.UnchangedFileCount++
		}
	}

	if !req.DryRun && res.RestoredFileCount > 0 {
		if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			for _, u := range updates {
				if !u.item.Changed {
					continue
				}
				verUpdates := map[string]any{
					"content_text":   u.restoredContent,
					"content_sha256": u.newSHA,
					"line_count":     u.lineCount,
				}
				if u.stageBToBackfill != "" && u.ver.StageBContentText == "" {
					verUpdates["stage_b_content_text"] = u.stageBToBackfill
				}
				if err := tx.Model(&models.ProtoFileVersion{}).Where("id = ?", u.ver.ID).Updates(verUpdates).Error; err != nil {
					return err
				}
				if err := tx.Model(&models.ProtoFile{}).Where("id = ?", u.pf.ID).Updates(map[string]any{
					"auto_fix_count": 0,
					"package_name":   u.pkgName,
					"imports_json":   u.importsJSON,
					"symbols_json":   u.symbolsJSON,
					"content_sha256": u.newSHA,
					"line_count":     u.lineCount,
				}).Error; err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}

	return res, nil
}
