package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"code-contract/internal/server/protodiag"
	"code-contract/internal/server/protodoc"
	"code-contract/internal/server/topology"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type protoFileArchInfo struct {
	ElementID     *uint
	ElementType   string
	ElementCode   string
	ElementName   string
	SubsystemID   *uint
	SubsystemName string
}

func buildGitProtoFileDTO(
	pf models.ProtoFile,
	repoNames map[uint64]string,
	bundleNames map[uint64]string,
	schemaByID map[uint64]models.ProtoSchema,
	latestVerSchemaByFile map[uint64]uint64,
	activeSchemaByName map[string]models.ProtoSchema,
	archInfoByFile map[uint64]protoFileArchInfo,
) ProtoFileDTO {
	repoID := pf.GitRepoID
	bundleID := pf.BundleID
	schemaID := latestVerSchemaByFile[pf.ID]
	var isActiveSchema bool

	if sc, ok := schemaByID[schemaID]; ok && schemaID > 0 {
		isActiveSchema = sc.IsActive
	} else if sc, ok := activeSchemaByName[pf.TargetSchemaName]; ok {
		schemaID = sc.ID
		isActiveSchema = sc.IsActive
	}

	origin := models.ProtoSourceGitSync
	if pf.IsDeleted {
		origin = "GIT_DELETED"
	}

	var statusReasonZH string
	if pf.PipelineStatus == models.ProtoPipelineQuarantined {
		if rawReason := strings.TrimSpace(pf.StatusReason); rawReason != "" {
			statusReasonZH = protodiag.FormatQuarantineReasonZH(rawReason)
		} else if pf.QuarantineStage != "" {
			statusReasonZH = protodiag.FormatQuarantineReasonZH(pf.QuarantineStage)
		}
	}

	arch := archInfoByFile[pf.ID]
	return ProtoFileDTO{
		ID:                pf.ID,
		SchemaID:          schemaID,
		GitRepoID:         &repoID,
		GitRepoName:       repoNames[repoID],
		BundleID:          &bundleID,
		BundleName:        bundleNames[bundleID],
		TargetSchemaName:  pf.TargetSchemaName,
		Category:          pf.Category,
		FilePath:          pf.FilePath,
		RepoFilePath:      pf.RepoFilePath,
		CleanRelPath:      pf.CleanRelPath,
		PackageName:       pf.PackageName,
		LatestVersion:     pf.LatestVersionNum,
		LatestCommitSHA:   pf.LatestCommitSHA,
		ContentSHA256:     pf.ContentSHA256,
		IsActiveSchema:    isActiveSchema,
		HasSourceInfo:     true,
		IsDeleted:         pf.IsDeleted,
		PipelineStatus:    pf.PipelineStatus,
		QuarantineStage:   pf.QuarantineStage,
		StatusReason:      pf.StatusReason,
		StatusReasonZH:    statusReasonZH,
		NormalizerVersion: pf.NormalizerVersion,
		IsExternalCopy:    pf.IsExternalCopy,
		IsUServiceSource:  pf.IsUServiceSource,
		InServiceClosure:  pf.InServiceClosure,
		IsHarvestedBase:   pf.IsHarvestedBase,
		AutoFixCount:      pf.AutoFixCount,
		RawBlobSHA:        pf.RawBlobSHA,
		SourceOrigin:      origin,
		LineCount:         pf.LineCount,
		UpdatedAt:         pf.UpdatedAt,
		ArchElementID:     arch.ElementID,
		ArchElementType:   arch.ElementType,
		ArchElementCode:   arch.ElementCode,
		ArchElementName:   arch.ElementName,
		ArchSubsystemID:   arch.SubsystemID,
		ArchSubsystemName: arch.SubsystemName,
	}
}

func buildGitProtoFileVersionDTO(ver models.ProtoFileVersion, activeSchemaID uint64) ProtoFileVersionDTO {
	var schemaID uint64
	if ver.SchemaID != nil {
		schemaID = *ver.SchemaID
	}
	summary := strings.TrimSpace(ver.CommitMessage)
	if summary == "" {
		summary = fmt.Sprintf("Commit %s (%s)", ver.CommitSHA, ver.VersionTag)
	}
	author := strings.TrimSpace(ver.AuthorName)
	if author == "" {
		author = "git-bot"
	}
	return ProtoFileVersionDTO{
		ID:            ver.ID,
		ProtoFileID:   ver.ProtoFileID,
		SchemaID:      schemaID,
		Version:       ver.Version,
		VersionTag:    ver.VersionTag,
		CommitSHA:     ver.CommitSHA,
		CommitMessage: ver.CommitMessage,
		ContentSHA:    ver.ContentSHA256,
		SourceType:    ver.SourceType,
		AuthorName:    author,
		AuthorEmail:   ver.AuthorEmail,
		Summary:       summary,
		CommittedAt:   ver.CommittedAt,
		CreatedAt:     ver.CreatedAt,
		LineCount:     ver.LineCount,
		IsActiveVer:   schemaID > 0 && activeSchemaID > 0 && schemaID == activeSchemaID,
	}
}

func buildProtoFileArchInfo(
	el models.PlatformArchElement,
	snap *topology.ProductArchSnapshot,
	fallbackSubID *uint,
) protoFileArchInfo {
	id := el.ID
	info := protoFileArchInfo{
		ElementID:   &id,
		ElementType: el.Type,
		ElementCode: el.Identifier,
		ElementName: el.DisplayName(),
	}
	if el.Type == models.ArchElemTypeSubsystem {
		subID := el.ID
		info.SubsystemID = &subID
		info.SubsystemName = el.DisplayName()
		return info
	}
	if snap != nil {
		if sub := snap.SubsystemOf(el.ID); sub != nil && sub.ID > 0 {
			subID := sub.ID
			info.SubsystemID = &subID
			info.SubsystemName = sub.DisplayName()
			return info
		}
		if fallbackSubID != nil && *fallbackSubID > 0 {
			if subEl, ok := snap.ElementsByID[*fallbackSubID]; ok {
				subID := subEl.ID
				info.SubsystemID = &subID
				info.SubsystemName = subEl.DisplayName()
			}
		}
	}
	return info
}

func resolveProtoFileArchInfo(
	pf models.ProtoFile,
	repo models.GitRepo,
	snap *topology.ProductArchSnapshot,
	elemsByRepo map[uint][]models.PlatformArchElement,
	modsByRepo map[uint][]models.PlatformArchElement,
) protoFileArchInfo {
	if snap == nil {
		return protoFileArchInfo{}
	}

	// 1. 优先使用已物化的设计期归属元素 (owner_element_id)
	if pf.OwnerElementID != nil && *pf.OwnerElementID > 0 {
		if el, ok := snap.ElementsByID[*pf.OwnerElementID]; ok {
			return buildProtoFileArchInfo(el, snap, pf.OwnerSubsystemElementID)
		}
	}

	// 2. 实时按仓库与子目录绑定匹配（覆盖未运行 Stage 3 的 PENDING 文件、EXTERNAL_COPY、业务仓内的共享基座等）
	if repo.PlatformRepoID > 0 && repo.PlatformRepoID != models.SystemSharedBasePlatformRepoID {
		repoRelPath := ""
		for _, candidate := range []string{pf.RepoFilePath, pf.CleanRelPath, pf.FilePath} {
			if cleaned := models.CleanProtoRelPath(candidate); cleaned != "" {
				repoRelPath = cleaned
				break
			}
		}

		mods := modsByRepo[uint(repo.PlatformRepoID)]
		if len(mods) > 0 {
			bestMods := topology.MatchRepoModulePaths(repoRelPath, mods)
			if len(bestMods) == 1 {
				return buildProtoFileArchInfo(bestMods[0], snap, repo.SubsystemElementID)
			}
			if len(bestMods) == 0 && len(mods) == 1 && topology.IsRepoRootModule(mods[0]) {
				return buildProtoFileArchInfo(mods[0], snap, repo.SubsystemElementID)
			}
		}

		allBound := elemsByRepo[uint(repo.PlatformRepoID)]
		if len(allBound) > 0 {
			bestElems := topology.MatchRepoModulePaths(repoRelPath, allBound)
			if len(bestElems) == 1 {
				return buildProtoFileArchInfo(bestElems[0], snap, repo.SubsystemElementID)
			}
			if len(bestElems) == 0 && len(allBound) == 1 && topology.IsRepoRootModule(allBound[0]) {
				return buildProtoFileArchInfo(allBound[0], snap, repo.SubsystemElementID)
			}
		}
	}

	// 3. 子系统兜底回退（仅当能唯一确定所属子系统时）
	if pf.OwnerSubsystemElementID != nil && *pf.OwnerSubsystemElementID > 0 {
		if subEl, ok := snap.ElementsByID[*pf.OwnerSubsystemElementID]; ok {
			return buildProtoFileArchInfo(subEl, snap, nil)
		}
	}
	if repo.SubsystemElementID != nil && *repo.SubsystemElementID > 0 {
		if subEl, ok := snap.ElementsByID[*repo.SubsystemElementID]; ok {
			return buildProtoFileArchInfo(subEl, snap, nil)
		}
	}
	if repo.PlatformRepoID > 0 && repo.PlatformRepoID != models.SystemSharedBasePlatformRepoID {
		var uniqueSub *models.PlatformArchElement
		ambiguousSub := false
		for _, el := range elemsByRepo[uint(repo.PlatformRepoID)] {
			sub := snap.SubsystemOf(el.ID)
			if sub == nil || sub.ID == 0 {
				continue
			}
			if uniqueSub == nil {
				cp := *sub
				uniqueSub = &cp
			} else if uniqueSub.ID != sub.ID {
				ambiguousSub = true
				break
			}
		}
		if !ambiguousSub && uniqueSub != nil {
			return buildProtoFileArchInfo(*uniqueSub, snap, nil)
		}
	}

	return protoFileArchInfo{}
}

func resolveProtoFileRelations(db *gorm.DB, productID uint, files []models.ProtoFile) (
	repoNames map[uint64]string,
	bundleNames map[uint64]string,
	schemaByID map[uint64]models.ProtoSchema,
	latestVerSchemaByFile map[uint64]uint64,
	activeSchemaByName map[string]models.ProtoSchema,
	archInfoByFile map[uint64]protoFileArchInfo,
) {
	repoNames = make(map[uint64]string)
	bundleNames = make(map[uint64]string)
	schemaByID = make(map[uint64]models.ProtoSchema)
	latestVerSchemaByFile = make(map[uint64]uint64)
	activeSchemaByName = make(map[string]models.ProtoSchema)
	archInfoByFile = make(map[uint64]protoFileArchInfo)
	if db == nil || len(files) == 0 {
		return
	}

	repoIDs := make([]uint64, 0, len(files))
	bundleIDs := make([]uint64, 0, len(files))
	verIDs := make([]uint64, 0, len(files))
	targetNames := make([]string, 0, len(files))

	repoSeen := make(map[uint64]struct{})
	bundleSeen := make(map[uint64]struct{})
	nameSeen := make(map[string]struct{})

	for _, f := range files {
		if _, ok := repoSeen[f.GitRepoID]; !ok && f.GitRepoID > 0 {
			repoSeen[f.GitRepoID] = struct{}{}
			repoIDs = append(repoIDs, f.GitRepoID)
		}
		if _, ok := bundleSeen[f.BundleID]; !ok && f.BundleID > 0 {
			bundleSeen[f.BundleID] = struct{}{}
			bundleIDs = append(bundleIDs, f.BundleID)
		}
		if f.LatestVersionID != nil && *f.LatestVersionID > 0 {
			verIDs = append(verIDs, *f.LatestVersionID)
		}
		if _, ok := nameSeen[f.TargetSchemaName]; !ok && f.TargetSchemaName != "" {
			nameSeen[f.TargetSchemaName] = struct{}{}
			targetNames = append(targetNames, f.TargetSchemaName)
		}
	}

	reposByID := make(map[uint64]models.GitRepo, len(repoIDs))
	if len(repoIDs) > 0 {
		var repos []models.GitRepo
		if err := db.Select("id, name, platform_repo_id, subsystem_element_id").Where("id IN ?", repoIDs).Find(&repos).Error; err == nil {
			for _, r := range repos {
				repoNames[r.ID] = r.Name
				reposByID[r.ID] = r
			}
		}
	}
	if len(bundleIDs) > 0 {
		var bundles []models.GitProtoBundle
		if err := db.Select("id, bundle_name, last_schema_id").Where("id IN ?", bundleIDs).Find(&bundles).Error; err == nil {
			for _, b := range bundles {
				bundleNames[b.ID] = b.BundleName
			}
		}
	}

	schemaIDs := make([]uint64, 0)
	if len(verIDs) > 0 {
		var vers []models.ProtoFileVersion
		if err := db.Select("id, proto_file_id, schema_id").Where("id IN ?", verIDs).Find(&vers).Error; err == nil {
			for _, v := range vers {
				if v.SchemaID != nil && *v.SchemaID > 0 {
					latestVerSchemaByFile[v.ProtoFileID] = *v.SchemaID
					schemaIDs = append(schemaIDs, *v.SchemaID)
				}
			}
		}
	}
	if len(schemaIDs) > 0 {
		var schemas []models.ProtoSchema
		if err := db.Select("id, name, version, is_active").Where("id IN ?", schemaIDs).Find(&schemas).Error; err == nil {
			for _, s := range schemas {
				schemaByID[s.ID] = s
			}
		}
	}
	if len(targetNames) > 0 {
		var schemas []models.ProtoSchema
		if err := applyProductScope(db, productID).Select("id, name, version, is_active").
			Where("name IN ?", targetNames).
			Order("is_active DESC, id DESC").
			Find(&schemas).Error; err == nil {
			for _, s := range schemas {
				if _, ok := activeSchemaByName[s.Name]; !ok {
					activeSchemaByName[s.Name] = s
				}
			}
		}
	}

	if snap, snapErr := topology.LoadProductArchSnapshot(db, productID); snapErr == nil && snap != nil {
		elemsByRepo := make(map[uint][]models.PlatformArchElement)
		modsByRepo := make(map[uint][]models.PlatformArchElement)
		for _, el := range snap.Elements {
			if el.Type == models.ArchElemTypeProduct || el.RepoID == nil || *el.RepoID == 0 {
				continue
			}
			if snap.ProfileStatus(el.ID) == models.ArchProfileStatusDetached {
				continue
			}
			elemsByRepo[*el.RepoID] = append(elemsByRepo[*el.RepoID], el)
			if el.Type == models.ArchElemTypeModule {
				modsByRepo[*el.RepoID] = append(modsByRepo[*el.RepoID], el)
			}
		}
		for rid := range elemsByRepo {
			sort.Slice(elemsByRepo[rid], func(i, j int) bool { return elemsByRepo[rid][i].ID < elemsByRepo[rid][j].ID })
		}
		for rid := range modsByRepo {
			sort.Slice(modsByRepo[rid], func(i, j int) bool { return modsByRepo[rid][i].ID < modsByRepo[rid][j].ID })
		}
		for _, f := range files {
			if info := resolveProtoFileArchInfo(f, reposByID[f.GitRepoID], snap, elemsByRepo, modsByRepo); info.ElementID != nil {
				archInfoByFile[f.ID] = info
			}
		}
	}
	return
}

func matchesProtoFileSearch(dto ProtoFileDTO, searchLower string) bool {
	if searchLower == "" {
		return true
	}
	for _, field := range []string{
		dto.TargetSchemaName,
		dto.FilePath,
		dto.RepoFilePath,
		dto.CleanRelPath,
		dto.PackageName,
		dto.StatusReason,
		dto.StatusReasonZH,
		dto.GitRepoName,
		dto.ArchElementName,
		dto.ArchElementCode,
		dto.ArchSubsystemName,
	} {
		if field != "" && strings.Contains(strings.ToLower(field), searchLower) {
			return true
		}
	}
	return false
}

// ListProtoFiles GET /api/proto-files
// 优先返回持久化只读 Git 源文件列表（contract_proto_files），对无 Git 绑定的存量 Schema 无缝保留 M23 只读源码浏览兼容性（严禁任何悲观锁字段）
func ListProtoFiles(c *gin.Context) {
	page, pageSize := parseStandardPagination(c)

	gitRepoID, ok := parseOptionalUint64Query(c, "git_repo_id")
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 git_repo_id 参数"})
		return
	}
	bundleID, ok := parseOptionalUint64Query(c, "bundle_id")
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 bundle_id 参数"})
		return
	}
	targetSchema := strings.TrimSpace(c.Query("target_schema_name"))
	packageFilter := strings.TrimSpace(c.Query("package_name"))
	search := strings.TrimSpace(c.Query("search"))
	searchLower := strings.ToLower(search)

	includeDeleted := false
	if rawDel := strings.TrimSpace(c.Query("include_deleted")); rawDel != "" {
		parsed, err := strconv.ParseBool(rawDel)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 include_deleted 参数"})
			return
		}
		includeDeleted = parsed
	}

	productID := GetProductID(c)
	q := poolDB(c).Model(&models.ProtoFile{}).
		Where("git_repo_id IN (?)", applyGitRepoProductScope(poolDB(c).Model(&models.GitRepo{}).Select("id"), productID))
	if gitRepoID != nil {
		q = q.Where("git_repo_id = ?", *gitRepoID)
	}
	if bundleID != nil {
		q = q.Where("bundle_id = ?", *bundleID)
	}
	if targetSchema != "" {
		q = q.Where("target_schema_name = ?", targetSchema)
	}
	if packageFilter != "" {
		q = q.Where("package_name = ?", packageFilter)
	}
	if !includeDeleted {
		q = q.Where("is_deleted = false")
	}
	pStatus := strings.ToUpper(strings.TrimSpace(c.Query("pipeline_status")))
	if pStatus != "" {
		q = q.Where("pipeline_status = ?", pStatus)
	}
	qStage := strings.ToUpper(strings.TrimSpace(c.Query("quarantine_stage")))
	if qStage != "" {
		switch qStage {
		case models.ProtoQuarantineStageCollect, models.ProtoQuarantineStageNormalize, models.ProtoQuarantineStageReconcileR8:
			q = q.Where("quarantine_stage = ?", qStage)
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 quarantine_stage 参数"})
			return
		}
	}
	if incExt := strings.TrimSpace(c.Query("include_external_copy")); incExt == "false" {
		q = q.Where("is_external_copy = false")
	}
	if closureRaw := strings.TrimSpace(c.Query("in_service_closure")); closureRaw != "" {
		if b, bErr := strconv.ParseBool(closureRaw); bErr == nil {
			q = q.Where("in_service_closure = ?", b)
		}
	}
	if usvcRaw := strings.TrimSpace(c.Query("is_uservice_source")); usvcRaw != "" {
		if b, bErr := strconv.ParseBool(usvcRaw); bErr == nil {
			q = q.Where("is_uservice_source = ?", b)
		}
	}
	if baseRaw := strings.TrimSpace(c.Query("is_harvested_base")); baseRaw != "" {
		if b, bErr := strconv.ParseBool(baseRaw); bErr == nil {
			q = q.Where("is_harvested_base = ?", b)
		}
	}
	if search != "" {
		like := "%" + search + "%"
		repoSubQ := applyGitRepoProductScope(
			poolDB(c).Model(&models.GitRepo{}).Select("id").Where("name ILIKE ?", like),
			productID,
		)
		elemIDsSubQ := poolDB(c).Model(&models.PlatformArchElement{}).
			Select("id").
			Where("name_cn ILIKE ? OR name_en ILIKE ? OR identifier ILIKE ?", like, like, like)
		elemRepoIDsSubQ := poolDB(c).Model(&models.PlatformArchElement{}).
			Select("repo_id").
			Where("repo_id IS NOT NULL AND (name_cn ILIKE ? OR name_en ILIKE ? OR identifier ILIKE ?)", like, like, like)

		// 若产品子树已加载，额外把命中子系统/功能组下的后代元素及其绑定仓库一并纳入候选，
		// 以便未物化 owner_element_id 的文件也能通过所属子系统/父功能组关键词检索命中。
		var extraElemIDs []uint
		var extraPlatRepoIDs []uint
		if snap, snapErr := topology.LoadProductArchSnapshot(poolDB(c), productID); snapErr == nil && snap != nil {
			directMatch := make(map[uint]bool)
			for _, el := range snap.Elements {
				if el.Type == models.ArchElemTypeProduct {
					continue
				}
				if strings.Contains(strings.ToLower(el.NameCn), searchLower) ||
					strings.Contains(strings.ToLower(el.NameEn), searchLower) ||
					strings.Contains(strings.ToLower(el.Identifier), searchLower) {
					directMatch[el.ID] = true
				}
			}
			if len(directMatch) > 0 {
				hasMatchedAncestor := func(el models.PlatformArchElement) bool {
					cur := el
					for depth := 0; depth < 32; depth++ {
						if directMatch[cur.ID] {
							return true
						}
						if cur.ParentID == nil || *cur.ParentID == 0 {
							return false
						}
						parent, ok := snap.ElementsByID[*cur.ParentID]
						if !ok {
							return false
						}
						cur = parent
					}
					return false
				}
				for _, el := range snap.Elements {
					if el.Type == models.ArchElemTypeProduct {
						continue
					}
					if hasMatchedAncestor(el) {
						extraElemIDs = append(extraElemIDs, el.ID)
						if el.RepoID != nil && *el.RepoID > 0 {
							extraPlatRepoIDs = append(extraPlatRepoIDs, *el.RepoID)
						}
					}
				}
			}
		}

		repoElemCond := poolDB(c).Where("subsystem_element_id IN (?) OR platform_repo_id IN (?)", elemIDsSubQ, elemRepoIDsSubQ)
		if len(extraElemIDs) > 0 {
			repoElemCond = repoElemCond.Or("subsystem_element_id IN ?", extraElemIDs)
		}
		if len(extraPlatRepoIDs) > 0 {
			repoElemCond = repoElemCond.Or("platform_repo_id IN ?", extraPlatRepoIDs)
		}
		repoByElemSubQ := applyGitRepoProductScope(
			poolDB(c).Model(&models.GitRepo{}).Select("id").Where(repoElemCond),
			productID,
		)
		q = q.Where(
			"target_schema_name ILIKE ? OR file_path ILIKE ? OR repo_file_path ILIKE ? OR package_name ILIKE ? OR status_reason ILIKE ? OR git_repo_id IN (?) OR owner_element_id IN (?) OR owner_subsystem_element_id IN (?) OR git_repo_id IN (?)",
			like, like, like, like, like, repoSubQ, elemIDsSubQ, elemIDsSubQ, repoByElemSubQ,
		)
	}

	var realFiles []models.ProtoFile
	if err := q.Order("target_schema_name ASC, file_path ASC").Find(&realFiles).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	repoNames, bundleNames, schemaByID, latestVerSchemaByFile, activeSchemaByName, archInfoByFile := resolveProtoFileRelations(poolDB(c), productID, realFiles)
	allItems := make([]ProtoFileDTO, 0, len(realFiles))
	coveredSchemas := make(map[string]struct{})
	for _, rf := range realFiles {
		coveredSchemas[rf.TargetSchemaName] = struct{}{}
		dto := buildGitProtoFileDTO(rf, repoNames, bundleNames, schemaByID, latestVerSchemaByFile, activeSchemaByName, archInfoByFile)
		if searchLower != "" && !matchesProtoFileSearch(dto, searchLower) {
			continue
		}
		allItems = append(allItems, dto)
	}

	storageMode := "M25_GIT_SNAPSHOTS"
	if gitRepoID == nil && bundleID == nil && !includeDeleted && pStatus == "" && qStage == "" {
		virtualDTOs, vErr := listVirtualProtoFileDTOs(poolDB(c), productID, targetSchema, packageFilter, searchLower, coveredSchemas)
		if vErr == nil && len(virtualDTOs) > 0 {
			if len(allItems) == 0 {
				storageMode = "M23_DESCRIPTOR_VIRTUAL"
			} else {
				storageMode = "HYBRID_GIT_AND_DESCRIPTOR"
			}
			allItems = append(allItems, virtualDTOs...)
		}
	}

	sort.Slice(allItems, func(i, j int) bool {
		if allItems[i].TargetSchemaName != allItems[j].TargetSchemaName {
			return allItems[i].TargetSchemaName < allItems[j].TargetSchemaName
		}
		if allItems[i].FilePath != allItems[j].FilePath {
			return allItems[i].FilePath < allItems[j].FilePath
		}
		return allItems[i].ID < allItems[j].ID
	})

	total := len(allItems)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}

	c.JSON(http.StatusOK, gin.H{
		"items":        allItems[start:end],
		"total":        total,
		"page":         page,
		"page_size":    pageSize,
		"storage_mode": storageMode,
	})
}

// ProtoViolationOverlayDTO 将静态规则扫描违规信息适配为代码查看器高亮波浪线格式（同时保留 file_line 与前端 line）
type ProtoViolationOverlayDTO struct {
	models.CheckViolation
	Line   int `json:"line"`
	Column int `json:"column"`
}

func loadProtoFileViolationOverlay(db *gorm.DB, pf models.ProtoFile, schemaID uint64) []ProtoViolationOverlayDTO {
	out := make([]ProtoViolationOverlayDTO, 0)
	if db == nil {
		return out
	}

	// 优先查找关联到该单文件或该 Bundle 或对应 Schema 的最新 CheckReport
	var report models.CheckReport
	found := false
	queries := []*gorm.DB{
		db.Where("proto_file_id = ?", pf.ID),
		db.Where("bundle_id = ?", pf.BundleID),
	}
	if schemaID > 0 {
		queries = append(queries, db.Where("schema_id = ?", schemaID))
	}
	for _, q := range queries {
		if err := q.Order("id DESC").Limit(1).First(&report).Error; err == nil && report.ID > 0 {
			found = true
			break
		}
	}
	if !found {
		return out
	}

	paths := []string{pf.FilePath}
	if pf.RepoFilePath != "" && pf.RepoFilePath != pf.FilePath {
		paths = append(paths, pf.RepoFilePath)
	}
	var raw []models.CheckViolation
	if err := db.Where("report_id = ? AND proto_file IN ?", report.ID, paths).
		Order("file_line ASC, id ASC").
		Find(&raw).Error; err != nil {
		return out
	}
	for _, v := range raw {
		line := v.FileLine
		if line <= 0 {
			line = 1
		}
		col := v.FileColumn
		if col <= 0 {
			col = 1
		}
		out = append(out, ProtoViolationOverlayDTO{
			CheckViolation: v,
			Line:           line,
			Column:         col,
		})
	}
	return out
}

func loadProtoFileSymbolAnchors(db *gorm.DB, pf models.ProtoFile, schemaID uint64) []protodoc.ProtoSymbolAnchorDTO {
	anchors := make([]protodoc.ProtoSymbolAnchorDTO, 0)
	if db == nil || schemaID == 0 {
		return anchors
	}

	var syms []models.ProtoDocSymbol
	paths := []string{pf.FilePath}
	if pf.RepoFilePath != "" && pf.RepoFilePath != pf.FilePath {
		paths = append(paths, pf.RepoFilePath)
	}
	if err := db.Where("schema_id = ? AND proto_file IN ?", schemaID, paths).
		Order("start_line ASC, id ASC").
		Find(&syms).Error; err != nil {
		return anchors
	}
	if len(syms) == 0 {
		var sc models.ProtoSchema
		if err := db.First(&sc, schemaID).Error; err == nil {
			protodoc.EnsureSymbolsForSchema(db, &sc)
			_ = db.Where("schema_id = ? AND proto_file IN ?", schemaID, paths).
				Order("start_line ASC, id ASC").
				Find(&syms).Error
		}
	}
	for _, s := range syms {
		anchors = append(anchors, protodoc.ProtoSymbolAnchorDTO{
			SymbolKind:     s.SymbolKind,
			SymbolFullName: s.FullName,
			StartLine:      s.StartLine,
			EndLine:        s.EndLine,
		})
	}
	return anchors
}

// GetProtoFileContent GET /api/proto-files/:id/content
// 返回只读源码正文、静态检查 Violation 波浪线叠加列表与文档/AST Symbol 行号锚点（支持 ?version= 回溯历史 Commit）
func GetProtoFileContent(c *gin.Context) {
	fileID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || fileID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 proto file ID"})
		return
	}

	productID := GetProductID(c)
	var pf models.ProtoFile
	if err := poolDB(c).Where("id = ? AND git_repo_id IN (?)", fileID, applyGitRepoProductScope(poolDB(c).Model(&models.GitRepo{}).Select("id"), productID)).First(&pf).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// 先确认是否为其他产品的实体 IDOR 访问，避免落入 virtual lookup
			var otherCount int64
			if cErr := poolDB(c).Model(&models.ProtoFile{}).Where("id = ?", fileID).Count(&otherCount).Error; cErr == nil && otherCount > 0 {
				c.JSON(http.StatusNotFound, gin.H{"error": "未找到目标 Proto 文件"})
				return
			}
			getVirtualProtoFileContent(c, fileID)
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var ver models.ProtoFileVersion
	if verRaw := strings.TrimSpace(c.Query("version")); verRaw != "" {
		if poolVersion(c).ID != 0 && verRaw == "prev" {
			poolGone(c)
			return
		}
		verNum, parseErr := strconv.Atoi(verRaw)
		if parseErr != nil || verNum <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 version 版本号参数"})
			return
		}
		if poolVersion(c).ID != 0 && verNum != pf.LatestVersionNum {
			poolGone(c)
			return
		}
		if findErr := poolDB(c).Where("proto_file_id = ? AND version = ?", pf.ID, verNum).First(&ver).Error; findErr != nil {
			if errors.Is(findErr, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "指定版本文件不存在"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": findErr.Error()})
			return
		}
	} else {
		if pf.LatestVersionID != nil && *pf.LatestVersionID > 0 {
			err = poolDB(c).First(&ver, *pf.LatestVersionID).Error
		} else {
			err = poolDB(c).Where("proto_file_id = ?", pf.ID).Order("version DESC").First(&ver).Error
		}
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "该源文件尚未写入任何历史 Commit 快照"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}

	repoNames, bundleNames, schemaByID, latestVerSchemaByFile, activeSchemaByName, archInfoByFile := resolveProtoFileRelations(poolDB(c), productID, []models.ProtoFile{pf})
	fileDTO := buildGitProtoFileDTO(pf, repoNames, bundleNames, schemaByID, latestVerSchemaByFile, activeSchemaByName, archInfoByFile)

	var targetSchemaID uint64
	if ver.SchemaID != nil && *ver.SchemaID > 0 {
		targetSchemaID = *ver.SchemaID
	} else {
		targetSchemaID = fileDTO.SchemaID
	}
	var activeSchemaID uint64
	if sc, ok := activeSchemaByName[pf.TargetSchemaName]; ok {
		activeSchemaID = sc.ID
	}

	violations := loadProtoFileViolationOverlay(poolDB(c), pf, targetSchemaID)
	anchors := loadProtoFileSymbolAnchors(poolDB(c), pf, targetSchemaID)
	var lineMap map[string]int
	if len(pf.LineMapJSON) > 0 && string(pf.LineMapJSON) != "null" {
		_ = json.Unmarshal(pf.LineMapJSON, &lineMap)
	}

	c.JSON(http.StatusOK, gin.H{
		"file":           fileDTO,
		"version":        buildGitProtoFileVersionDTO(ver, activeSchemaID),
		"content":        ver.ContentText,
		"raw_content":    ver.RawContentText,
		"line_map":       lineMap,
		"violations":     violations,
		"symbol_anchors": anchors,
	})
}

// ListProtoFileVersions GET /api/proto-files/:id/versions
// 标准分页返回不可变 Commit 历史摘要列表（绝不返回大文本 content 正文）
func ListProtoFileVersions(c *gin.Context) {
	fileID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || fileID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 proto file ID"})
		return
	}
	page, pageSize := parseStandardPagination(c)

	productID := GetProductID(c)
	var pf models.ProtoFile
	if err := poolDB(c).Where("id = ? AND git_repo_id IN (?)", fileID, applyGitRepoProductScope(poolDB(c).Model(&models.GitRepo{}).Select("id"), productID)).First(&pf).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			var otherCount int64
			if cErr := poolDB(c).Model(&models.ProtoFile{}).Where("id = ?", fileID).Count(&otherCount).Error; cErr == nil && otherCount > 0 {
				c.JSON(http.StatusNotFound, gin.H{"error": "未找到目标 Proto 文件"})
				return
			}
			listVirtualProtoFileVersions(c, fileID, page, pageSize)
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var total int64
	q := poolDB(c).Model(&models.ProtoFileVersion{}).Where("proto_file_id = ?", pf.ID)
	if err := q.Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var vers []models.ProtoFileVersion
	offset := (page - 1) * pageSize
	if err := q.Omit("content_text", "raw_content_text", "stage_b_content_text").Order("version DESC").Offset(offset).Limit(pageSize).Find(&vers).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	_, _, _, _, activeSchemaByName, _ := resolveProtoFileRelations(poolDB(c), productID, []models.ProtoFile{pf})
	var activeSchemaID uint64
	if sc, ok := activeSchemaByName[pf.TargetSchemaName]; ok {
		activeSchemaID = sc.ID
	}

	items := make([]ProtoFileVersionSummaryDTO, 0, len(vers))
	for _, v := range vers {
		full := buildGitProtoFileVersionDTO(v, activeSchemaID)
		items = append(items, ProtoFileVersionSummaryDTO{
			ID:            full.ID,
			ProtoFileID:   full.ProtoFileID,
			SchemaID:      full.SchemaID,
			Version:       full.Version,
			VersionTag:    full.VersionTag,
			CommitSHA:     full.CommitSHA,
			CommitMessage: full.CommitMessage,
			ContentSHA:    full.ContentSHA,
			SourceType:    full.SourceType,
			AuthorName:    full.AuthorName,
			AuthorEmail:   full.AuthorEmail,
			Summary:       full.Summary,
			LineCount:     full.LineCount,
			IsActiveVer:   full.IsActiveVer,
			CommittedAt:   full.CommittedAt,
			CreatedAt:     full.CreatedAt,
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// GetProtoFileDiff GET /api/proto-files/:id/diff
// 纯只读比较历史 Commit 版本间的源码逐行差异并输出标准 Unified Diff
func GetProtoFileDiff(c *gin.Context) {
	fileID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || fileID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 proto file ID"})
		return
	}
	fromParam := strings.TrimSpace(c.Query("from_version"))
	if fromParam == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "必须指定 from_version 参数 (整数版本号或 prev)"})
		return
	}
	toParam := strings.TrimSpace(c.DefaultQuery("to_version", "latest"))

	productID := GetProductID(c)
	var pf models.ProtoFile
	if err := poolDB(c).Where("id = ? AND git_repo_id IN (?)", fileID, applyGitRepoProductScope(poolDB(c).Model(&models.GitRepo{}).Select("id"), productID)).First(&pf).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			var otherCount int64
			if cErr := poolDB(c).Model(&models.ProtoFile{}).Where("id = ?", fileID).Count(&otherCount).Error; cErr == nil && otherCount > 0 {
				c.JSON(http.StatusNotFound, gin.H{"error": "未找到目标 Proto 文件"})
				return
			}
			getVirtualProtoFileDiff(c, fileID, fromParam, toParam)
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var metas []models.ProtoFileVersion
	if err := poolDB(c).Omit("content_text", "raw_content_text", "stage_b_content_text").
		Where("proto_file_id = ?", pf.ID).
		Order("version DESC").
		Find(&metas).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if len(metas) == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "暂无可用文件版本历史"})
		return
	}

	toIdx := -1
	if toParam == "" || strings.EqualFold(toParam, "latest") {
		toIdx = 0
	} else {
		toVer, convErr := strconv.Atoi(toParam)
		if convErr != nil || toVer <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 to_version 参数"})
			return
		}
		for i, m := range metas {
			if m.Version == toVer {
				toIdx = i
				break
			}
		}
	}
	if toIdx < 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "目标对比版本 to_version 不存在"})
		return
	}

	fromIdx := -1
	if strings.EqualFold(fromParam, "prev") {
		if toIdx+1 < len(metas) {
			fromIdx = toIdx + 1
		} else {
			c.JSON(http.StatusBadRequest, gin.H{"error": "当前已是首个历史版本，无前序 prev 版本可对比"})
			return
		}
	} else {
		fromVer, convErr := strconv.Atoi(fromParam)
		if convErr != nil || fromVer <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 from_version 参数"})
			return
		}
		for i, m := range metas {
			if m.Version == fromVer {
				fromIdx = i
				break
			}
		}
	}
	if fromIdx < 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "源对比版本 from_version 不存在"})
		return
	}

	var fromVerFull, toVerFull models.ProtoFileVersion
	if err := poolDB(c).First(&fromVerFull, metas[fromIdx].ID).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if metas[toIdx].ID == metas[fromIdx].ID {
		toVerFull = fromVerFull
	} else if err := poolDB(c).First(&toVerFull, metas[toIdx].ID).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	repoNames, bundleNames, schemaByID, latestVerSchemaByFile, activeSchemaByName, archInfoByFile := resolveProtoFileRelations(poolDB(c), productID, []models.ProtoFile{pf})
	var activeSchemaID uint64
	if sc, ok := activeSchemaByName[pf.TargetSchemaName]; ok {
		activeSchemaID = sc.ID
	}

	unifiedDiff, added, deleted := computeUnifiedDiff(
		fmt.Sprintf("%s@v%d", pf.FilePath, fromVerFull.Version),
		fmt.Sprintf("%s@v%d", pf.FilePath, toVerFull.Version),
		fromVerFull.ContentText,
		toVerFull.ContentText,
	)

	c.JSON(http.StatusOK, gin.H{
		"file":          buildGitProtoFileDTO(pf, repoNames, bundleNames, schemaByID, latestVerSchemaByFile, activeSchemaByName, archInfoByFile),
		"from_version":  buildGitProtoFileVersionDTO(fromVerFull, activeSchemaID),
		"to_version":    buildGitProtoFileVersionDTO(toVerFull, activeSchemaID),
		"unified_diff":  unifiedDiff,
		"added_lines":   added,
		"deleted_lines": deleted,
	})
}
