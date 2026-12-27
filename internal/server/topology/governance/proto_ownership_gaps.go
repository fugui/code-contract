package governance

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"

	"gorm.io/gorm"
)

// BuildProtoOwnershipGaps 按「子系统 → 仓库」聚合当前产品的归属覆盖率与缺口清单。
func BuildProtoOwnershipGaps(ctx context.Context, db *gorm.DB, q ProtoOwnershipGapsQuery) (*ProtoOwnershipGapsResponseDTO, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	snap, err := archsnap.LoadProductArchSnapshot(db.WithContext(ctx), q.ProductID)
	if err != nil {
		return nil, err
	}

	var repos []models.GitRepo
	repoQ := db.WithContext(ctx).Where("sync_enabled = true")
	if q.ProductID > 0 {
		repoQ = repoQ.Where("product_id = ?", q.ProductID)
	}
	if err := repoQ.Order("id ASC").Find(&repos).Error; err != nil {
		return nil, err
	}

	resp := &ProtoOwnershipGapsResponseDTO{
		ProductID:  q.ProductID,
		Summary:    ProtoOwnershipGapsSummaryDTO{StatusCounts: newEmptyOwnershipStatusCounts()},
		Subsystems: make([]ProtoOwnershipGapSubsystemDTO, 0),
		Ambiguous:  make([]ProtoOwnershipGapFileDTO, 0),
	}
	if len(repos) == 0 {
		return resp, nil
	}

	repoByID := make(map[uint64]models.GitRepo, len(repos))
	repoIDs := make([]uint64, 0, len(repos))
	for _, r := range repos {
		repoByID[r.ID] = r
		repoIDs = append(repoIDs, r.ID)
	}

	var pfiles []models.ProtoFile
	if err := db.WithContext(ctx).
		Where("is_deleted = false AND git_repo_id IN ?", repoIDs).
		Order("git_repo_id ASC, repo_file_path ASC, file_path ASC, id ASC").
		Find(&pfiles).Error; err != nil {
		return nil, err
	}

	gapFilter := strings.ToUpper(strings.TrimSpace(q.GapReason))
	type repoAgg struct {
		dto        ProtoOwnershipGapRepoDTO
		gapReasons map[string]int
	}
	repoAggs := make(map[uint64]*repoAgg)

	for _, pf := range pfiles {
		repo := repoByID[pf.GitRepoID]
		effSubID := pf.OwnerSubsystemElementID
		if effSubID == nil && repo.SubsystemElementID != nil && *repo.SubsystemElementID > 0 {
			sid := *repo.SubsystemElementID
			effSubID = &sid
		}
		if q.SubsystemID > 0 && (effSubID == nil || *effSubID != q.SubsystemID) {
			continue
		}

		st := pf.OwnerMatchStatus
		if st == "" {
			st = models.OwnerMatchStatusPending
		}
		resp.Summary.TotalFiles++
		resp.Summary.StatusCounts[st]++
		switch st {
		case models.OwnerMatchStatusMatchedExact:
			resp.Summary.MatchedExactFiles++
		case models.OwnerMatchStatusMatchedRepoRoot:
			resp.Summary.MatchedRepoRootFiles++
		case models.OwnerMatchStatusMatchedSubsystemFallback:
			resp.Summary.SubsystemFallbackFiles++
		case models.OwnerMatchStatusAmbiguous:
			resp.Summary.AmbiguousFiles++
		case models.OwnerMatchStatusExemptSharedBase:
			resp.Summary.ExemptSharedBaseFiles++
		case models.OwnerMatchStatusExternalCopy:
			resp.Summary.ExternalCopyFiles++
		case models.OwnerMatchStatusUnmatchedNoRepoModule:
			resp.Summary.UnmatchedNoRepoModFiles++
		case models.OwnerMatchStatusUnmatchedNoSubdir:
			resp.Summary.UnmatchedNoSubdirFiles++
		case models.OwnerMatchStatusPending:
			resp.Summary.PendingFiles++
		}

		var cands []models.ProtoOwnerCandidate
		if len(pf.OwnerCandidatesJSON) > 0 {
			_ = json.Unmarshal(pf.OwnerCandidatesJSON, &cands)
		}
		if st == models.OwnerMatchStatusAmbiguous && (gapFilter == "" || gapFilter == "AMBIGUOUS") {
			resp.Ambiguous = append(resp.Ambiguous, ProtoOwnershipGapFileDTO{
				ProtoFileID:      pf.ID,
				FilePath:         pf.FilePath,
				RepoFilePath:     pf.RepoFilePath,
				OwnerMatchStatus: st,
				OwnerGapReason:   pf.OwnerGapReason,
				Candidates:       cands,
			})
		}

		isGap := pf.OwnerGapReason != "" || st == models.OwnerMatchStatusAmbiguous
		if gapFilter != "" {
			if gapFilter == "AMBIGUOUS" {
				isGap = st == models.OwnerMatchStatusAmbiguous
			} else {
				isGap = pf.OwnerGapReason == gapFilter
			}
		}

		ra, ok := repoAggs[repo.ID]
		if !ok {
			subCode := "UNBOUND_SUBSYSTEM"
			subName := "未绑定子系统"
			if effSubID != nil {
				if el, exists := snap.ElementsByID[*effSubID]; exists {
					subCode = el.Identifier
					subName = el.DisplayName()
				}
			}
			ra = &repoAgg{
				dto: ProtoOwnershipGapRepoDTO{
					GitRepoID:          repo.ID,
					PlatformRepoID:     repo.PlatformRepoID,
					RepoName:           repo.Name,
					SubsystemElementID: effSubID,
					SubsystemCode:      subCode,
					SubsystemName:      subName,
					StatusCounts:       newEmptyOwnershipStatusCounts(),
				},
				gapReasons: make(map[string]int),
			}
			repoAggs[repo.ID] = ra
		}
		ra.dto.TotalFiles++
		ra.dto.StatusCounts[st]++
		if st == models.OwnerMatchStatusMatchedExact || st == models.OwnerMatchStatusMatchedRepoRoot {
			ra.dto.MatchedExactFiles++
		}
		if isGap {
			ra.dto.GapFileCount++
			resp.Summary.TotalGapFiles++
			rKey := pf.OwnerGapReason
			if rKey == "" && st == models.OwnerMatchStatusAmbiguous {
				rKey = "AMBIGUOUS"
			}
			if rKey != "" {
				ra.gapReasons[rKey]++
			}
			if len(ra.dto.SampleFiles) < 20 {
				ra.dto.SampleFiles = append(ra.dto.SampleFiles, ProtoOwnershipGapFileDTO{
					ProtoFileID:      pf.ID,
					FilePath:         pf.FilePath,
					RepoFilePath:     pf.RepoFilePath,
					OwnerMatchStatus: st,
					OwnerGapReason:   pf.OwnerGapReason,
					Candidates:       cands,
				})
			}
		}
	}

	nonExemptDenom := resp.Summary.TotalFiles - resp.Summary.ExemptSharedBaseFiles - resp.Summary.ExternalCopyFiles
	if nonExemptDenom > 0 {
		resp.Summary.ModuleCoverageRatio = float64(resp.Summary.MatchedExactFiles+resp.Summary.MatchedRepoRootFiles) / float64(nonExemptDenom)
		resp.Summary.EffectiveCoverageRatio = float64(resp.Summary.MatchedExactFiles+resp.Summary.MatchedRepoRootFiles+resp.Summary.SubsystemFallbackFiles) / float64(nonExemptDenom)
	}

	subBuckets := make(map[string]*ProtoOwnershipGapSubsystemDTO)
	for _, ra := range repoAggs {
		if gapFilter != "" && ra.dto.GapFileCount == 0 {
			continue
		}
		// 确定仓库主导缺口原因（同票时优先输出需回流 code-bench 补数的 NO_REPO_MODULE / NO_SUBDIR）
		bestReason := ""
		bestCnt := 0
		for reason, cnt := range ra.gapReasons {
			if cnt > bestCnt || (cnt == bestCnt && (bestReason == "AMBIGUOUS" || (reason != "AMBIGUOUS" && reason < bestReason))) {
				bestReason = reason
				bestCnt = cnt
			}
		}
		ra.dto.PrimaryGapReason = bestReason

		subKey := "0"
		if ra.dto.SubsystemElementID != nil {
			subKey = fmt.Sprintf("%d", *ra.dto.SubsystemElementID)
		}
		sb, ok := subBuckets[subKey]
		if !ok {
			sb = &ProtoOwnershipGapSubsystemDTO{
				SubsystemElementID: ra.dto.SubsystemElementID,
				SubsystemCode:      ra.dto.SubsystemCode,
				SubsystemName:      ra.dto.SubsystemName,
				Repos:              make([]ProtoOwnershipGapRepoDTO, 0),
			}
			subBuckets[subKey] = sb
		}
		sb.TotalFiles += ra.dto.TotalFiles
		sb.MatchedExactFiles += ra.dto.MatchedExactFiles
		sb.GapFileCount += ra.dto.GapFileCount
		sb.Repos = append(sb.Repos, ra.dto)
	}

	for _, sb := range subBuckets {
		if sb.TotalFiles > 0 {
			sb.CoverageRatio = float64(sb.MatchedExactFiles) / float64(sb.TotalFiles)
		}
		sort.Slice(sb.Repos, func(i, j int) bool {
			if sb.Repos[i].GapFileCount != sb.Repos[j].GapFileCount {
				return sb.Repos[i].GapFileCount > sb.Repos[j].GapFileCount
			}
			return sb.Repos[i].RepoName < sb.Repos[j].RepoName
		})
		resp.Subsystems = append(resp.Subsystems, *sb)
	}
	sort.Slice(resp.Subsystems, func(i, j int) bool {
		if resp.Subsystems[i].GapFileCount != resp.Subsystems[j].GapFileCount {
			return resp.Subsystems[i].GapFileCount > resp.Subsystems[j].GapFileCount
		}
		return resp.Subsystems[i].SubsystemCode < resp.Subsystems[j].SubsystemCode
	})

	return resp, nil
}

// FormatProtoOwnershipGapsCSV 将归属缺口按「子系统 → 仓库」序列化为 CSV 工单附件供 code-bench 补数。
func FormatProtoOwnershipGapsCSV(resp *ProtoOwnershipGapsResponseDTO) ([]byte, error) {
	var buf bytes.Buffer
	// 写入 UTF-8 BOM 方便 Excel 直接打开中文不乱码
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(&buf)
	if err := w.Write([]string{
		"subsystem_code", "subsystem_name", "platform_repo_id", "repo_name",
		"primary_gap_reason", "total_files", "matched_exact_files", "gap_file_count", "sample_paths",
	}); err != nil {
		return nil, err
	}
	if resp != nil {
		for _, sub := range resp.Subsystems {
			for _, repo := range sub.Repos {
				samples := make([]string, 0, len(repo.SampleFiles))
				for _, sf := range repo.SampleFiles {
					p := sf.RepoFilePath
					if p == "" {
						p = sf.FilePath
					}
					samples = append(samples, p)
					if len(samples) >= 5 {
						break
					}
				}
				if err := w.Write([]string{
					sub.SubsystemCode,
					sub.SubsystemName,
					fmt.Sprintf("%d", repo.PlatformRepoID),
					repo.RepoName,
					repo.PrimaryGapReason,
					fmt.Sprintf("%d", repo.TotalFiles),
					fmt.Sprintf("%d", repo.MatchedExactFiles),
					fmt.Sprintf("%d", repo.GapFileCount),
					strings.Join(samples, "; "),
				}); err != nil {
					return nil, err
				}
			}
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ListDuplicateSupplies 查询当前产品下未豁免且未人工裁决的跨仓重复供给路径清单 (ADR-38 D9 / SQL-3)。
func ListDuplicateSupplies(ctx context.Context, db *gorm.DB, q DuplicateSupplyQuery) (*DuplicateSuppliesResponseDTO, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	snap, err := archsnap.LoadProductArchSnapshot(db.WithContext(ctx), q.ProductID)
	if err != nil {
		return nil, err
	}
	cfg := LoadProductOwnershipConfig(ctx, db, q.ProductID)

	var repos []models.GitRepo
	repoQ := db.WithContext(ctx).Where("sync_enabled = true")
	if q.ProductID > 0 {
		repoQ = repoQ.Where("product_id = ?", q.ProductID)
	}
	if err := repoQ.Order("id ASC").Find(&repos).Error; err != nil {
		return nil, err
	}

	resp := &DuplicateSuppliesResponseDTO{
		ProductID: q.ProductID,
		Items:     make([]DuplicateSupplyItemDTO, 0),
	}
	if len(repos) == 0 {
		return resp, nil
	}

	repoByID := make(map[uint64]models.GitRepo, len(repos))
	repoIDs := make([]uint64, 0, len(repos))
	for _, r := range repos {
		repoByID[r.ID] = r
		repoIDs = append(repoIDs, r.ID)
	}

	var owners []models.ProtoImportOwner
	if err := db.WithContext(ctx).
		Where("product_id = ? AND source = ?", q.ProductID, models.ImportOwnerSourceManual).
		Find(&owners).Error; err != nil {
		return nil, err
	}
	manualPaths := make(map[string]bool, len(owners))
	for _, o := range owners {
		if lp := posixCleanRelPath(o.LogicalPath); lp != "" {
			manualPaths[lp] = true
		}
	}

	var pfiles []models.ProtoFile
	if err := db.WithContext(ctx).
		Where("is_deleted = false AND git_repo_id IN ?", repoIDs).
		Order("id ASC").
		Find(&pfiles).Error; err != nil {
		return nil, err
	}

	groups := make(map[string][]models.ProtoFile)
	for _, pf := range pfiles {
		if pf.OwnerMatchStatus == models.OwnerMatchStatusExemptSharedBase {
			continue
		}
		repoRel := posixCleanRelPath(archsnap.FirstNonEmptyString(pf.RepoFilePath, pf.CleanRelPath, pf.FilePath))
		lp := posixCleanRelPath(archsnap.FirstNonEmptyString(pf.CleanRelPath, pf.FilePath))
		if lp == "" {
			continue
		}
		if matchesAnyGlob(cfg.ExemptGlobs, repoRel, lp) {
			continue
		}
		groups[lp] = append(groups[lp], pf)
	}

	paths := make([]string, 0, len(groups))
	for lp := range groups {
		paths = append(paths, lp)
	}
	sort.Strings(paths)

	for _, lp := range paths {
		grp := groups[lp]
		distinctRepos := make(map[uint64]bool)
		distinctSHAs := make(map[string]bool)
		for _, pf := range grp {
			distinctRepos[pf.GitRepoID] = true
			if pf.ContentSHA256 != "" {
				distinctSHAs[pf.ContentSHA256] = true
			}
		}
		if len(distinctRepos) <= 1 {
			continue
		}
		hasManual := manualPaths[lp]
		if hasManual && !q.IncludeResolved {
			continue
		}
		identical := len(distinctSHAs) <= 1
		if q.ContentIdentical != nil && identical != *q.ContentIdentical {
			continue
		}

		// 计算各候选的符号集合与差异
		symSets := make([]map[string]bool, len(grp))
		commonSyms := make(map[string]int)
		for i, pf := range grp {
			var syms []string
			if len(pf.SymbolsJSON) > 0 {
				_ = json.Unmarshal(pf.SymbolsJSON, &syms)
			}
			set := make(map[string]bool, len(syms))
			for _, s := range syms {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					set[trimmed] = true
				}
			}
			symSets[i] = set
			for s := range set {
				commonSyms[s]++
			}
		}

		symbolDiff := make(map[string][]string)
		cands := make([]DuplicateSupplyCandidateDTO, 0, len(grp))
		for i, pf := range grp {
			repo := repoByID[pf.GitRepoID]
			var uniq []string
			for s := range symSets[i] {
				if commonSyms[s] < len(grp) {
					uniq = append(uniq, s)
				}
			}
			sort.Strings(uniq)
			if len(uniq) > 0 {
				symbolDiff[repo.Name] = uniq
			}
			subName := ""
			if repo.SubsystemElementID != nil {
				if subEl, ok := snap.ElementsByID[*repo.SubsystemElementID]; ok {
					subName = subEl.DisplayName()
				}
			}
			cands = append(cands, DuplicateSupplyCandidateDTO{
				ProtoFileID:    pf.ID,
				GitRepoID:      repo.ID,
				PlatformRepoID: repo.PlatformRepoID,
				RepoName:       repo.Name,
				BundleID:       pf.BundleID,
				SubsystemID:    repo.SubsystemElementID,
				SubsystemName:  subName,
				RepoFilePath:   pf.RepoFilePath,
				CleanRelPath:   pf.CleanRelPath,
				ContentSHA256:  pf.ContentSHA256,
				IsWinner:       !pf.IsExternalCopy,
				UniqueSymbols:  uniq,
			})
		}

		recAction := "REMEDIATE"
		if identical {
			recAction = "EXEMPT_OR_REMEDIATE"
		}
		item := DuplicateSupplyItemDTO{
			LogicalPath:       lp,
			RepoCount:         len(distinctRepos),
			FileCopies:        len(grp),
			ContentIdentical:  identical,
			HasManualOwner:    hasManual,
			RecommendedAction: recAction,
			Candidates:        cands,
		}
		if len(symbolDiff) > 0 {
			item.SymbolDiff = symbolDiff
		}
		resp.Items = append(resp.Items, item)
	}

	sort.Slice(resp.Items, func(i, j int) bool {
		if resp.Items[i].ContentIdentical != resp.Items[j].ContentIdentical {
			return !resp.Items[i].ContentIdentical // 分叉冲突优先展示
		}
		if resp.Items[i].RepoCount != resp.Items[j].RepoCount {
			return resp.Items[i].RepoCount > resp.Items[j].RepoCount
		}
		return resp.Items[i].LogicalPath < resp.Items[j].LogicalPath
	})
	resp.Total = len(resp.Items)
	return resp, nil
}

// ownershipFingerprintCache 供 ArchElementSyncReconciler 增量检测 (repo_id, subdirectory) 与 GitRepo.SubsystemElementID 变更。
type ownershipFingerprintCache struct {
	mu   sync.Mutex
	byID map[uint]string
}

var globalOwnershipFPCache = &ownershipFingerprintCache{
	byID: make(map[uint]string),
}

func computeOwnershipTriggerFingerprint(ctx context.Context, db *gorm.DB, productID uint) (string, bool, error) {
	var modRows []models.PlatformArchElement
	if productID > 0 {
		loaded, err := models.LoadProductArchElements(db.WithContext(ctx), productID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return "", false, err
		}
		for _, el := range loaded {
			if el.Type == models.ArchElemTypeModule {
				modRows = append(modRows, el)
			}
		}
	} else {
		if err := db.WithContext(ctx).
			Select("id, repo_id, subdirectory").
			Where("type = ?", models.ArchElemTypeModule).
			Order("id ASC").
			Find(&modRows).Error; err != nil {
			return "", false, err
		}
	}

	var repos []models.GitRepo
	rq := db.WithContext(ctx).Select("id, product_id, subsystem_element_id").Order("id ASC")
	if productID > 0 {
		rq = rq.Where("product_id = ?", productID)
	}
	if err := rq.Find(&repos).Error; err != nil {
		return "", false, err
	}

	var pendingCount int64
	pq := db.WithContext(ctx).
		Table("contract_proto_files AS pf").
		Joins("JOIN contract_git_repos AS r ON r.id = pf.git_repo_id").
		Where("pf.is_deleted = false AND pf.owner_match_status = ?", models.OwnerMatchStatusPending)
	if productID > 0 {
		pq = pq.Where("r.product_id = ?", productID)
	}
	_ = pq.Count(&pendingCount).Error

	var b strings.Builder
	for _, m := range modRows {
		rid := uint(0)
		if m.RepoID != nil {
			rid = *m.RepoID
		}
		fmt.Fprintf(&b, "m:%d:%d:%s|", m.ID, rid, posixCleanRelPath(m.Subdirectory))
	}
	for _, r := range repos {
		sid := uint(0)
		if r.SubsystemElementID != nil {
			sid = *r.SubsystemElementID
		}
		fmt.Fprintf(&b, "r:%d:%d|", r.ID, sid)
	}
	return b.String(), pendingCount > 0, nil
}

// IsRepoRootModule 统一路径清理后判断是否可作为整仓回退。
func IsRepoRootModule(m models.PlatformArchElement) bool {
	return posixCleanRelPath(m.Subdirectory) == ""
}

// MatchRepoModulePaths 按 ADR-38 段边界取最长匹配，保留同长度候选供调用方消歧。
func MatchRepoModulePaths(repoRelPath string, candidates []models.PlatformArchElement) []models.PlatformArchElement {
	repoRelPath = posixCleanRelPath(repoRelPath)
	bestLen := 0
	var bestMods []models.PlatformArchElement
	for _, mod := range candidates {
		subDir := posixCleanRelPath(mod.Subdirectory)
		if subDir == "" {
			continue
		}
		if repoRelPath == subDir || strings.HasPrefix(repoRelPath, subDir+"/") {
			if len(subDir) > bestLen {
				bestLen = len(subDir)
				bestMods = []models.PlatformArchElement{mod}
			} else if len(subDir) == bestLen {
				bestMods = append(bestMods, mod)
			}
		}
	}

	return bestMods
}
