package gitclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"code-common/backend/gitsync"
	"code-contract/internal/server/decoder"
	"code-contract/models"

	"gorm.io/gorm"
)

const (
	// SystemSharedBasePlatformRepoID 为 R4 共享基座收割器在 contract_git_repos 中使用的固定系统保留平台 ID（免疫平台仓自动停用）。
	SystemSharedBasePlatformRepoID uint64 = models.SystemSharedBasePlatformRepoID
	// SystemSharedBaseRepoName 为 R4 按需收割基座的平台系统仓名称。
	SystemSharedBaseRepoName = "_shared_base_harvested"
	// SystemSharedBaseBundleName 为 R4 系统基座仓下默认 BASE_LIB Bundle 名称。
	SystemSharedBaseBundleName = "shared-base-lib"
	// SystemSharedBaseSchemaName 为 R4 系统基座仓默认目标 Schema 名称。
	SystemSharedBaseSchemaName = "shared-base-lib"
)

// SharedBaseSourceCandidate 描述单次目录扫描索引中的一条共享基座 .proto 候选文件。
type SharedBaseSourceCandidate struct {
	AbsPath          string              `json:"abs_path"`
	RelPath          string              `json:"rel_path"`
	NormPath         string              `json:"norm_path"`
	Basename         string              `json:"basename"`
	Priority         int                 `json:"priority"`
	IsChannelA       bool                `json:"is_channel_a"`
	RawBytes         []byte              `json:"-"`
	CleanBytes       []byte              `json:"-"`
	RawBlobSHA       string              `json:"raw_blob_sha"`
	CleanSHA256      string              `json:"clean_sha256"`
	PackageName      string              `json:"package_name"`
	Imports          []string            `json:"imports"`
	Symbols          []ParsedProtoSymbol `json:"symbols"`
	IsUServiceSource bool                `json:"is_uservice_source"`
	LineMap          map[int]int         `json:"line_map,omitempty"`
	SyntaxOK         bool                `json:"syntax_ok"`
}

// SharedBaseMemoryIndex 为纯 Go 单次遍历构建的共享基座内存索引（绝不调用外部 find/protoc）。
type SharedBaseMemoryIndex struct {
	StripPG    bool
	Candidates []SharedBaseSourceCandidate
	ByNormPath map[string][]int
	ByBasename map[string][]int
	BySymbol   map[string][]int
}

type baseWalkRoot struct {
	absDir     string
	priority   int
	isChannelA bool
}

// BuildSharedBaseMemoryIndex 单次扫描 shared_base_sources（通道 A）与 codesDir 共享目录（通道 B 兜底），
// 严格免疫 R0 exclude_subsystems 与 exclude_globs 规则，经 Stage B v2 清洗与统一坐标归一后构建内存索引。
func BuildSharedBaseMemoryIndex(
	ctx context.Context,
	baseSources []SharedBaseSourceSpec,
	fallbackCodesDir string,
	govDoc *GovernanceConfigDoc,
	repos ...models.GitRepo,
) (*SharedBaseMemoryIndex, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if govDoc == nil {
		def := DefaultGovernanceConfig()
		govDoc = &def
	}
	stripPG := govDoc.Global.EffectiveStripPGSegment()

	// 构建不含 R0 exclude_globs 的基座专用清洗配置（绝对不误伤 **/il/**、**/alpha/** 等基座路径）
	baseCfg := *govDoc
	baseCfg.Global.ExcludeSubsystems = nil
	baseCfg.Global.ExcludeRepoPatterns = nil
	baseCfg.Global.ExcludeGlobs = nil
	norm := NewRuleBasedNormalizer(&baseCfg)
	dummyRepo := models.GitRepo{
		ID:             SystemSharedBasePlatformRepoID,
		Name:           SystemSharedBaseRepoName,
		PlatformRepoID: SystemSharedBasePlatformRepoID,
		SourceMode:     models.GitSourceModePlatformShared,
	}
	auxJSON := BuildEffectiveRepoAuxJSON(dummyRepo, &baseCfg)

	// 挂树仓屏蔽整个工作树，包括未采集、已解绑和停用的仓。目录在工作树缺失时也要检索提交。
	pinned := make(map[string]models.GitRepo)
	pinnedOnly := false
	for _, repo := range repos {
		if repo.VersionID != 0 {
			pinnedOnly = true
		}
		if repo.PlatformRepoID == SystemSharedBasePlatformRepoID || fallbackCodesDir == "" {
			continue
		}
		local, err := gitsync.ResolveRepoLocalPath(fallbackCodesDir, repo.RepoURL)
		if err != nil {
			continue
		}
		abs, err := filepath.Abs(local)
		if err != nil {
			return nil, err
		}
		if previous, exists := pinned[abs]; exists && repo.VersionID > 0 && previous.LastCollectedCommit != repo.LastCollectedCommit {
			return nil, ErrRefConflict
		}
		pinned[abs] = repo
	}
	var roots []baseWalkRoot
	seenRoot := make(map[string]struct{})
	addRoot := func(dir string, prio int, channelA bool) {
		trimmed := strings.TrimSpace(dir)
		if trimmed == "" {
			return
		}
		candidates := []string{trimmed}
		if !filepath.IsAbs(trimmed) && strings.TrimSpace(fallbackCodesDir) != "" {
			candidates = append([]string{filepath.Join(fallbackCodesDir, filepath.FromSlash(trimmed))}, candidates...)
		}
		for _, c := range candidates {
			abs, err := filepath.Abs(c)
			if err != nil {
				continue
			}
			st, sErr := os.Stat(abs)
			if sErr != nil || !st.IsDir() {
				if _, found := pinnedRoot(pinned, abs); !found {
					continue
				}
			}
			if _, ok := seenRoot[abs]; ok {
				return
			}
			seenRoot[abs] = struct{}{}
			roots = append(roots, baseWalkRoot{
				absDir:     abs,
				priority:   prio,
				isChannelA: channelA,
			})
			return
		}
	}

	sortedSpecs := append([]SharedBaseSourceSpec(nil), baseSources...)
	sort.Slice(sortedSpecs, func(i, j int) bool {
		if sortedSpecs[i].Priority != sortedSpecs[j].Priority {
			return sortedSpecs[i].Priority < sortedSpecs[j].Priority
		}
		return sortedSpecs[i].PathHint < sortedSpecs[j].PathHint
	})
	for i, sp := range sortedSpecs {
		prio := sp.Priority
		if prio <= 0 {
			prio = i + 1
		}
		addRoot(sp.PathHint, prio, true)
	}

	// 通道 B 兜底基座目录（include / ltcommon / simulator 等），支持单层与 <Group>/<Repo> 两层目录，仅在显式根目录外补充扫描
	if pinnedOnly {
		// 版本池只能从清单中的提交收割，裸缓存和工作树必须产生相同结果。
		var dirs []string
		for dir := range pinned {
			dirs = append(dirs, dir)
		}
		sort.Strings(dirs)
		for i, dir := range dirs {
			name := strings.ToLower(filepath.Base(dir))
			if strings.Contains(name, "include") || strings.Contains(name, "ltcommon") || strings.Contains(name, "simulator") {
				addRoot(filepath.Join(dir, "include"), 1000+2*i, false)
				addRoot(dir, 1001+2*i, false)
			}
		}
	} else if strings.TrimSpace(fallbackCodesDir) != "" {
		absCodes, err := filepath.Abs(fallbackCodesDir)
		if err == nil {
			if entries, rErr := os.ReadDir(absCodes); rErr == nil {
				sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
				prio := 1000
				isChannelBBaseDir := func(name string) bool {
					nl := strings.ToLower(name)
					return strings.Contains(nl, "include") || strings.Contains(nl, "ltcommon") || strings.Contains(nl, "simulator")
				}
				isSkippedSubDir := func(name string) bool {
					if name == ".git" {
						return true
					}
					switch strings.ToLower(name) {
					case "testbench", "lt_include", "testdata", "mock", "mocks":
						return true
					}
					return false
				}
				addChannelBCandidate := func(dirPath string) {
					incSub := filepath.Join(dirPath, "include")
					if st, sErr := os.Stat(incSub); sErr == nil && st.IsDir() {
						addRoot(incSub, prio, false)
						prio++
					}
					addRoot(dirPath, prio, false)
					prio++
				}
				for _, ent := range entries {
					if !ent.IsDir() || isSkippedSubDir(ent.Name()) {
						continue
					}
					firstDir := filepath.Join(absCodes, ent.Name())
					if isChannelBBaseDir(ent.Name()) {
						addChannelBCandidate(firstDir)
						continue
					}
					// 兼容 <codesDir>/<Group>/<Repo> 两层仓库目录结构
					subEntries, sErr := os.ReadDir(firstDir)
					if sErr != nil {
						continue
					}
					sort.Slice(subEntries, func(i, j int) bool { return subEntries[i].Name() < subEntries[j].Name() })
					for _, sub := range subEntries {
						if !sub.IsDir() || isSkippedSubDir(sub.Name()) {
							continue
						}
						if isChannelBBaseDir(sub.Name()) {
							addChannelBCandidate(filepath.Join(firstDir, sub.Name()))
						}
					}
				}
			}
		}
	}

	var rawItems []SharedBaseSourceCandidate
	seenAbs := make(map[string]struct{})
	for _, root := range roots {
		for dir, repo := range pinned {
			if !isWithinBase(root.absDir, dir) && !isWithinBase(dir, root.absDir) {
				continue
			}
			if !repo.SyncEnabled || repo.LastCollectedCommit == "" || ShouldExcludeRepoByR0(repo.SubsystemSlug, repo.Name, govDoc.Global) {
				continue
			}
			items, err := readPinnedBase(ctx, fallbackCodesDir, dir, repo.LastCollectedCommit, root, seenAbs, stripPG)
			if err != nil {
				return nil, err
			}
			rawItems = append(rawItems, items...)
		}
		if _, ok := pinnedRoot(pinned, root.absDir); pinnedOnly || ok {
			continue
		}
		err := filepath.WalkDir(root.absDir, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			if _, ok := pinned[p]; ok {
				return filepath.SkipDir
			}
			if d.IsDir() {
				nameLower := strings.ToLower(d.Name())
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				if !root.isChannelA {
					switch nameLower {
					case "testbench", "lt_include", "testdata", "mock", "mocks":
						return filepath.SkipDir
					}
				}
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".proto") {
				return nil
			}
			absFile, aErr := filepath.Abs(p)
			if aErr != nil {
				absFile = p
			}
			if _, ok := seenAbs[absFile]; ok {
				return nil
			}
			seenAbs[absFile] = struct{}{}

			rel, rErr := filepath.Rel(root.absDir, absFile)
			if rErr != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			rawBytes, readErr := os.ReadFile(absFile)
			if readErr != nil {
				return nil
			}
			rawItems = append(rawItems, SharedBaseSourceCandidate{
				AbsPath:    absFile,
				RelPath:    relSlash,
				NormPath:   NormalizeLogicalPath(relSlash, stripPG),
				Basename:   path.Base(relSlash),
				Priority:   root.priority,
				IsChannelA: root.isChannelA,
				RawBytes:   rawBytes,
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	sort.Slice(rawItems, func(i, j int) bool {
		if rawItems[i].Priority != rawItems[j].Priority {
			return rawItems[i].Priority < rawItems[j].Priority
		}
		if rawItems[i].NormPath != rawItems[j].NormPath {
			return rawItems[i].NormPath < rawItems[j].NormPath
		}
		return rawItems[i].AbsPath < rawItems[j].AbsPath
	})

	idx := &SharedBaseMemoryIndex{
		StripPG:    stripPG,
		Candidates: make([]SharedBaseSourceCandidate, 0, len(rawItems)),
		ByNormPath: make(map[string][]int),
		ByBasename: make(map[string][]int),
		BySymbol:   make(map[string][]int),
	}

	if len(rawItems) == 0 {
		return idx, nil
	}

	// 批量运行 Stage B v2 清洗，同时保留每个候选自己的 normPath 键
	for _, item := range rawItems {
		normOut, nErr := norm.Normalize(ctx, NormalizeInput{
			Repo:          dummyRepo,
			Files:         map[string][]byte{item.RelPath: item.RawBytes},
			AuxConfigJSON: auxJSON,
		})
		if nErr != nil {
			continue
		}
		res, ok := normOut.Files[item.RelPath]
		if !ok {
			continue
		}
		rawSum := sha256.Sum256(item.RawBytes)
		item.RawBlobSHA = hex.EncodeToString(rawSum[:])
		item.CleanBytes = res.CleanContent
		item.CleanSHA256 = res.CleanSHA256
		item.IsUServiceSource = res.IsUServiceSource
		item.LineMap = res.LineMap

		gate := ParseProtoSyntaxOnly(item.NormPath, res.CleanContent)
		item.SyntaxOK = gate.Passed
		if gate.Passed {
			item.PackageName = gate.PackageName
			item.Imports = gate.Imports
			item.Symbols = gate.Symbols
		}

		cIdx := len(idx.Candidates)
		idx.Candidates = append(idx.Candidates, item)
		idx.ByNormPath[item.NormPath] = append(idx.ByNormPath[item.NormPath], cIdx)
		idx.ByBasename[item.Basename] = append(idx.ByBasename[item.Basename], cIdx)
		for _, sym := range item.Symbols {
			if sym.FullName == "" {
				continue
			}
			idx.BySymbol[sym.FullName] = append(idx.BySymbol[sym.FullName], cIdx)
			if dot := strings.LastIndex(sym.FullName, "."); dot >= 0 && dot+1 < len(sym.FullName) {
				shortName := sym.FullName[dot+1:]
				idx.BySymbol[shortName] = append(idx.BySymbol[shortName], cIdx)
			}
		}
	}

	return idx, nil
}

func (idx *SharedBaseMemoryIndex) expandTransitive(seedIndices []int, alreadyHarvested map[string]bool) []SharedBaseSourceCandidate {
	if idx == nil || len(seedIndices) == 0 {
		return nil
	}
	visitedNorm := make(map[string]bool, len(alreadyHarvested)+len(seedIndices))
	for k, v := range alreadyHarvested {
		if v {
			visitedNorm[k] = true
		}
	}
	queue := append([]int(nil), seedIndices...)
	var out []SharedBaseSourceCandidate

	for len(queue) > 0 {
		curIdx := queue[0]
		queue = queue[1:]
		if curIdx < 0 || curIdx >= len(idx.Candidates) {
			continue
		}
		cand := idx.Candidates[curIdx]
		if visitedNorm[cand.NormPath] {
			continue
		}
		visitedNorm[cand.NormPath] = true
		out = append(out, cand)

		sortedImps := append([]string(nil), cand.Imports...)
		sort.Strings(sortedImps)
		for _, imp := range sortedImps {
			if IsWellKnownProtoImport(imp) {
				continue
			}
			normImp := NormalizeLogicalPath(imp, idx.StripPG)
			if visitedNorm[normImp] {
				continue
			}
			if hits := idx.ByNormPath[normImp]; len(hits) > 0 {
				queue = append(queue, hits[0])
				continue
			}
			base := path.Base(normImp)
			if baseHits := idx.ByBasename[base]; len(baseHits) > 0 {
				queue = append(queue, baseHits[0])
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].NormPath != out[j].NormPath {
			return out[i].NormPath < out[j].NormPath
		}
		return out[i].Priority < out[j].Priority
	})
	return out
}

// CollectChannelABases 收集通道 A（显式声明的 shared_base_sources）中全部共享基座及其递归依赖。
func (idx *SharedBaseMemoryIndex) CollectChannelABases(_ context.Context, alreadyInPool map[string]bool) []SharedBaseSourceCandidate {
	if idx == nil || len(idx.Candidates) == 0 {
		return nil
	}
	var seeds []int
	for i, c := range idx.Candidates {
		if c.IsChannelA {
			seeds = append(seeds, i)
		}
	}
	return idx.expandTransitive(seeds, alreadyInPool)
}

// HarvestOnDemandByImport 按缺失 import 路径从内存索引按需收割对应基座及其递归依赖。
func (idx *SharedBaseMemoryIndex) HarvestOnDemandByImport(importPath string, alreadyHarvested map[string]bool) []SharedBaseSourceCandidate {
	if idx == nil || IsWellKnownProtoImport(importPath) {
		return nil
	}
	normImp := NormalizeLogicalPath(importPath, idx.StripPG)
	if normImp == "" {
		return nil
	}
	if hits := idx.ByNormPath[normImp]; len(hits) > 0 {
		return idx.expandTransitive([]int{hits[0]}, alreadyHarvested)
	}
	base := path.Base(normImp)
	if baseHits := idx.ByBasename[base]; len(baseHits) > 0 {
		// 仅当 basename 唯一或命中单一规范路径时才按 basename 兜底收割
		distinctNorm := make(map[string]int)
		for _, bi := range baseHits {
			np := idx.Candidates[bi].NormPath
			if _, exists := distinctNorm[np]; !exists {
				distinctNorm[np] = bi
			}
		}
		if len(distinctNorm) == 1 {
			return idx.expandTransitive([]int{baseHits[0]}, alreadyHarvested)
		}
	}
	return nil
}

// HarvestOnDemandBySymbol 当未写 import 且符号在共享基座索引中唯一定义时，触发通道 B 按需收割。
func (idx *SharedBaseMemoryIndex) HarvestOnDemandBySymbol(symName string, alreadyHarvested map[string]bool) (*SharedBaseSourceCandidate, []SharedBaseSourceCandidate) {
	if idx == nil || strings.TrimSpace(symName) == "" {
		return nil, nil
	}
	trimmed := strings.TrimSpace(symName)
	hits := idx.BySymbol[trimmed]
	if len(hits) == 0 {
		return nil, nil
	}
	distinctNorm := make(map[string]int)
	for _, ci := range hits {
		np := idx.Candidates[ci].NormPath
		if _, exists := distinctNorm[np]; !exists {
			distinctNorm[np] = ci
		}
	}
	if len(distinctNorm) != 1 {
		return nil, nil
	}
	primaryIdx := hits[0]
	primary := idx.Candidates[primaryIdx]
	all := idx.expandTransitive([]int{primaryIdx}, alreadyHarvested)
	return &primary, all
}

// EnsureSystemSharedBaseRepoAndBundle 确保平台系统基座仓与 BASE_LIB Bundle 幂等存在，用于持久化 R4 收割资产。
func EnsureSystemSharedBaseRepoAndBundle(ctx context.Context, db *gorm.DB, productID uint) (*models.GitRepo, *models.GitProtoBundle, error) {
	if db == nil {
		return nil, nil, errors.New("db 不能为空")
	}
	var repo models.GitRepo
	err := applyGitRepoProductFilter(db.WithContext(ctx), "", productID).Where("platform_repo_id = ?", SystemSharedBasePlatformRepoID).Limit(1).Find(&repo).Error
	if err != nil {
		return nil, nil, err
	}
	if repo.ID == 0 {
		repo = models.GitRepo{
			ProductID:       &productID,
			PlatformRepoID:  SystemSharedBasePlatformRepoID,
			SourceMode:      models.GitSourceModePlatformShared,
			SyncStrategy:    models.GitSyncStrategyLocalCacheOnly,
			ProtoStatus:     models.GitRepoProtoStatusHasProto,
			SyncEnabled:     true,
			SubsystemSlug:   "shared-base",
			Name:            SystemSharedBaseRepoName,
			Provider:        models.GitProviderGeneric,
			RepoURL:         "local://shared-base-harvested",
			DefaultBranch:   "main",
			AuthType:        models.GitAuthNone,
			SyncMode:        models.GitSyncManual,
			PollIntervalSec: 86400,
			AutoCompile:     true,
			LintOnSync:      false,
			LastSyncStatus:  models.GitSyncStatusSuccess,
			Description:     "ADR-28 R4 共享基座自动收割系统仓（免疫 R0 排除）",
		}
		if cErr := db.WithContext(ctx).Create(&repo).Error; cErr != nil {
			return nil, nil, cErr
		}
	} else if !repo.SyncEnabled || repo.ProtoStatus != models.GitRepoProtoStatusHasProto {
		if err := db.WithContext(ctx).Model(&repo).Updates(map[string]any{
			"sync_enabled": true,
			"proto_status": models.GitRepoProtoStatusHasProto,
		}).Error; err != nil {
			return nil, nil, err
		}
		repo.SyncEnabled = true
		repo.ProtoStatus = models.GitRepoProtoStatusHasProto
	}

	var bundle models.GitProtoBundle
	if err := db.WithContext(ctx).Where("git_repo_id = ? AND bundle_name = ?", repo.ID, SystemSharedBaseBundleName).Limit(1).Find(&bundle).Error; err != nil {
		return nil, nil, err
	}
	if bundle.ID == 0 {
		bundle = models.GitProtoBundle{
			ProductID:        productID,
			GitRepoID:        repo.ID,
			BundleName:       SystemSharedBaseBundleName,
			TargetSchemaName: SystemSharedBaseSchemaName,
			Category:         models.ProtoCategoryBaseLib,
			SubdirPath:       ".",
			AutoCompile:      true,
			AutoActivate:     false,
			MRAutoPublish:    models.MRAutoPublishDisabled,
			LintOnSync:       false,
			Description:      "R4 共享基座库聚合单元",
		}
		if cErr := db.WithContext(ctx).Create(&bundle).Error; cErr != nil {
			return nil, nil, cErr
		}
	}
	return &repo, &bundle, nil
}

type passiveProtoEntry struct {
	repo        models.GitRepo
	localPath   string
	fullRef     string
	blobSHA     string
	relPath     string
	normPath    string
	isLocalFile bool
}

// PassiveRepoHarvester 为真缺失 import 路径提供按需、轻量缓存、受 R0 排除规则约束的被动式收割器。
type PassiveRepoHarvester struct {
	CodesDir      string
	GovDoc        *GovernanceConfigDoc
	Repos         []models.GitRepo
	LocalRepoDirs map[uint64]string
	stripPG       bool
	norm          *RuleBasedNormalizer
	excludeGlobs  []string
	cache         map[uint64][]passiveProtoEntry
	failedRepos   map[uint64]bool
}

// NewPassiveRepoHarvester 构建基于宿主机共享 Git 缓存的被动收割器（绝不执行全盘 WalkDir）。
func NewPassiveRepoHarvester(codesDir string, repos []models.GitRepo, govDoc *GovernanceConfigDoc) *PassiveRepoHarvester {
	doc := DefaultGovernanceConfig()
	if govDoc != nil {
		doc = *govDoc
	}
	sortedRepos := make([]models.GitRepo, 0, len(repos))
	for _, r := range repos {
		if !r.SyncEnabled || r.PlatformRepoID == SystemSharedBasePlatformRepoID {
			continue
		}
		if ShouldExcludeRepoByR0(r.SubsystemSlug, r.Name, doc.Global) {
			continue
		}
		sortedRepos = append(sortedRepos, r)
	}
	sort.Slice(sortedRepos, func(i, j int) bool {
		if sortedRepos[i].ID != sortedRepos[j].ID {
			return sortedRepos[i].ID < sortedRepos[j].ID
		}
		return sortedRepos[i].Name < sortedRepos[j].Name
	})

	return &PassiveRepoHarvester{
		CodesDir:     strings.TrimSpace(codesDir),
		GovDoc:       &doc,
		Repos:        sortedRepos,
		stripPG:      doc.Global.EffectiveStripPGSegment(),
		norm:         NewRuleBasedNormalizer(&doc),
		excludeGlobs: append([]string(nil), doc.Global.ExcludeGlobs...),
		cache:        make(map[uint64][]passiveProtoEntry),
		failedRepos:  make(map[uint64]bool),
	}
}

// NewPassiveRepoHarvesterFromDirs 构建直接面向本地目录映射的被动收割器（用于纯本地目录或单测场景）。
func NewPassiveRepoHarvesterFromDirs(dirs map[string]string, govDoc *GovernanceConfigDoc) *PassiveRepoHarvester {
	names := make([]string, 0, len(dirs))
	for n := range dirs {
		names = append(names, n)
	}
	sort.Strings(names)
	repos := make([]models.GitRepo, 0, len(names))
	localDirs := make(map[uint64]string, len(names))
	for i, name := range names {
		id := uint64(i + 1)
		repos = append(repos, models.GitRepo{
			ID:             id,
			PlatformRepoID: id,
			Name:           name,
			SubsystemSlug:  strings.ToLower(name),
			SyncEnabled:    true,
		})
		localDirs[id] = dirs[name]
	}
	h := NewPassiveRepoHarvester("", repos, govDoc)
	h.LocalRepoDirs = localDirs
	return h
}

func (h *PassiveRepoHarvester) repoEntries(ctx context.Context, repo models.GitRepo) []passiveProtoEntry {
	if h == nil || h.failedRepos[repo.ID] {
		return nil
	}
	if cached, ok := h.cache[repo.ID]; ok {
		return cached
	}

	var entries []passiveProtoEntry
	if dir, ok := h.LocalRepoDirs[repo.ID]; ok && strings.TrimSpace(dir) != "" {
		absDir, err := filepath.Abs(dir)
		if err != nil {
			h.failedRepos[repo.ID] = true
			return nil
		}
		_ = filepath.WalkDir(absDir, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			if d.IsDir() {
				nameLower := strings.ToLower(d.Name())
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				switch nameLower {
				case "testbench", "lt_include", "testdata", "mock", "mocks":
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".proto") {
				return nil
			}
			rel, rErr := filepath.Rel(absDir, p)
			if rErr != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			cleanedPath, sErr := decoder.SanitizeProtoRelPath(relSlash, true)
			if sErr != nil {
				return nil
			}
			if matchAnyDoublestar(h.excludeGlobs, cleanedPath) {
				return nil
			}
			entries = append(entries, passiveProtoEntry{
				repo:        repo,
				localPath:   p,
				relPath:     cleanedPath,
				normPath:    NormalizeLogicalPath(cleanedPath, h.stripPG),
				isLocalFile: true,
			})
			return nil
		})
		sort.Slice(entries, func(i, j int) bool { return entries[i].relPath < entries[j].relPath })
		h.cache[repo.ID] = entries
		return entries
	}

	if strings.TrimSpace(h.CodesDir) == "" || strings.TrimSpace(repo.RepoURL) == "" {
		h.failedRepos[repo.ID] = true
		return nil
	}
	localPath, err := gitsync.ResolveRepoLocalPath(h.CodesDir, repo.RepoURL)
	if err != nil {
		h.failedRepos[repo.ID] = true
		return nil
	}
	if st, statErr := os.Stat(filepath.Join(localPath, ".git")); statErr != nil || !st.IsDir() {
		h.failedRepos[repo.ID] = true
		return nil
	}

	lk, err := gitsync.AcquireRepoLock(ctx, h.CodesDir, localPath, gitsync.LockShared)
	if err != nil {
		h.failedRepos[repo.ID] = true
		return nil
	}
	defer func() { _ = lk.Release() }()

	fullRef := repo.LastCollectedCommit
	if fullRef == "" {
		return nil
	}
	treeEntries, err := gitsync.ListTreeEntries(ctx, localPath, fullRef, true, false)
	if err != nil {
		h.failedRepos[repo.ID] = true
		return nil
	}
	for _, te := range treeEntries {
		if te.Type != "blob" || (te.Mode != "100644" && te.Mode != "100755") {
			continue
		}
		if !strings.HasSuffix(te.Path, ".proto") {
			continue
		}
		cleanedPath, sErr := decoder.SanitizeProtoRelPath(te.Path, true)
		if sErr != nil {
			continue
		}
		if matchAnyDoublestar(h.excludeGlobs, cleanedPath) {
			continue
		}
		entries = append(entries, passiveProtoEntry{
			repo:      repo,
			localPath: localPath,
			fullRef:   fullRef,
			blobSHA:   te.SHA,
			relPath:   cleanedPath,
			normPath:  NormalizeLogicalPath(cleanedPath, h.stripPG),
		})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].relPath < entries[j].relPath })
	h.cache[repo.ID] = entries
	return entries
}

func (h *PassiveRepoHarvester) readAndNormalizeEntry(ctx context.Context, ent passiveProtoEntry, targetNormPath string) (SharedBaseSourceCandidate, bool) {
	var rawBytes []byte
	if ent.isLocalFile {
		b, err := os.ReadFile(ent.localPath)
		if err != nil {
			return SharedBaseSourceCandidate{}, false
		}
		rawBytes = b
	} else {
		lk, err := gitsync.AcquireRepoLock(ctx, h.CodesDir, ent.localPath, gitsync.LockShared)
		if err != nil {
			return SharedBaseSourceCandidate{}, false
		}
		blobs, blobErrs, bErr := gitsync.ReadBlobsBatch(ctx, ent.localPath, []string{ent.blobSHA}, 2*1024*1024)
		_ = lk.Release()
		if bErr != nil || blobErrs[ent.blobSHA] != nil {
			return SharedBaseSourceCandidate{}, false
		}
		rawBytes = blobs[ent.blobSHA]
	}
	if len(rawBytes) == 0 {
		return SharedBaseSourceCandidate{}, false
	}
	if strings.HasPrefix(strings.TrimSpace(string(rawBytes)), "version https://git-lfs.github.com/spec/v1") {
		return SharedBaseSourceCandidate{}, false
	}

	auxJSON := BuildEffectiveRepoAuxJSON(ent.repo, h.GovDoc)
	normOut, nErr := h.norm.Normalize(ctx, NormalizeInput{
		Repo:          ent.repo,
		Files:         map[string][]byte{ent.relPath: rawBytes},
		AuxConfigJSON: auxJSON,
	})
	if nErr != nil {
		return SharedBaseSourceCandidate{}, false
	}
	res, ok := normOut.Files[ent.relPath]
	if !ok {
		return SharedBaseSourceCandidate{}, false
	}
	gate := ParseProtoSyntaxOnly(targetNormPath, res.CleanContent)
	if !gate.Passed {
		return SharedBaseSourceCandidate{}, false
	}
	rawSum := sha256.Sum256(rawBytes)
	absPath := ent.localPath
	if !ent.isLocalFile {
		absPath = ent.localPath + ":" + ent.relPath
	}
	return SharedBaseSourceCandidate{
		AbsPath:          absPath,
		RelPath:          ent.relPath,
		NormPath:         targetNormPath,
		Basename:         path.Base(targetNormPath),
		Priority:         2000,
		IsChannelA:       false,
		RawBytes:         rawBytes,
		CleanBytes:       res.CleanContent,
		RawBlobSHA:       hex.EncodeToString(rawSum[:]),
		CleanSHA256:      res.CleanSHA256,
		PackageName:      gate.PackageName,
		Imports:          gate.Imports,
		Symbols:          gate.Symbols,
		IsUServiceSource: res.IsUServiceSource,
		LineMap:          res.LineMap,
		SyntaxOK:         true,
	}, true
}

// HarvestOnDemandByImport 按缺失 import 路径（至少两段路径）从非白名单仓内目录按需收割，
// 多仓命中时要求内容一致且严格遵守 R0 排除规则。
func (h *PassiveRepoHarvester) HarvestOnDemandByImport(ctx context.Context, missingImp string, alreadyHarvested map[string]bool) []SharedBaseSourceCandidate {
	if h == nil || len(h.Repos) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	visited := make(map[string]bool, len(alreadyHarvested)+4)
	for k, v := range alreadyHarvested {
		if v {
			visited[k] = true
		}
	}

	var out []SharedBaseSourceCandidate
	var walk func(imp string, depth int)
	walk = func(imp string, depth int) {
		if depth > 5 {
			return
		}
		normImp := NormalizeLogicalPath(imp, h.stripPG)
		if normImp == "" || IsWellKnownProtoImport(normImp) || !strings.Contains(normImp, "/") {
			return
		}
		if visited[normImp] {
			return
		}

		firstSeg := strings.ToLower(strings.Split(normImp, "/")[0])
		orderedRepos := append([]models.GitRepo(nil), h.Repos...)
		sort.Slice(orderedRepos, func(i, j int) bool {
			rank := func(r models.GitRepo) int {
				nameL := strings.ToLower(r.Name)
				subL := strings.ToLower(r.SubsystemSlug)
				if firstSeg != "" && (strings.Contains(subL, firstSeg) || strings.Contains(nameL, firstSeg)) {
					return 0
				}
				if strings.Contains(nameL, "include") || strings.Contains(nameL, "common") || strings.Contains(nameL, "ltcommon") {
					return 1
				}
				return 2
			}
			ri, rj := rank(orderedRepos[i]), rank(orderedRepos[j])
			if ri != rj {
				return ri < rj
			}
			return orderedRepos[i].ID < orderedRepos[j].ID
		})

		var matchedCands []SharedBaseSourceCandidate
		for _, repo := range orderedRepos {
			entries := h.repoEntries(ctx, repo)
			for _, ent := range entries {
				if ent.normPath == normImp || strings.HasSuffix(ent.normPath, "/"+normImp) {
					if cand, ok := h.readAndNormalizeEntry(ctx, ent, normImp); ok {
						matchedCands = append(matchedCands, cand)
					}
				}
			}
		}
		if len(matchedCands) == 0 {
			return
		}

		// 若多仓命中同一后缀路径，必须内容等价才允许自动收割，防止跨版本误拉
		firstHash := matchedCands[0].CleanSHA256
		for _, mc := range matchedCands[1:] {
			if mc.CleanSHA256 != firstHash {
				return
			}
		}

		chosen := matchedCands[0]
		// fix RawBlobSHA (above used res.CleanSHA256 briefly; recompute from RawBytes accurately)
		rawSum := sha256.Sum256(chosen.RawBytes)
		chosen.RawBlobSHA = hex.EncodeToString(rawSum[:])

		visited[normImp] = true
		out = append(out, chosen)

		sortedImps := append([]string(nil), chosen.Imports...)
		sort.Strings(sortedImps)
		for _, depImp := range sortedImps {
			if IsWellKnownProtoImport(depImp) {
				continue
			}
			walk(depImp, depth+1)
		}
	}

	walk(missingImp, 0)
	sort.Slice(out, func(i, j int) bool {
		if out[i].NormPath != out[j].NormPath {
			return out[i].NormPath < out[j].NormPath
		}
		return out[i].AbsPath < out[j].AbsPath
	})
	return out
}

func isWithinBase(root, dir string) bool {
	return dir == root || strings.HasPrefix(dir, root+string(filepath.Separator))
}

func pinnedRoot(pinned map[string]models.GitRepo, dir string) (models.GitRepo, bool) {
	for {
		if repo, ok := pinned[dir]; ok {
			return repo, true
		}
		parent := filepath.Dir(dir)
		if dir == parent {
			return models.GitRepo{}, false
		}
		dir = parent
	}
}

// readPinnedBase 以同一次采集的对象构建 R4 候选，缺失时禁止退回工作树。
func readPinnedBase(ctx context.Context, codes, dir, sha string, root baseWalkRoot, seen map[string]struct{}, stripPG bool) ([]SharedBaseSourceCandidate, error) {
	lock, err := gitsync.AcquireRepoLock(ctx, codes, dir, gitsync.LockShared)
	if err != nil {
		return nil, err
	}
	defer lock.Release()
	entries, err := gitsync.ListTreeEntries(ctx, dir, sha, true, false)
	if err != nil {
		return nil, err
	}
	var items []SharedBaseSourceCandidate
	var ids []string
	for _, entry := range entries {
		if entry.Type != "blob" || (entry.Mode != "100644" && entry.Mode != "100755") || !strings.HasSuffix(entry.Path, ".proto") {
			continue
		}
		clean, err := decoder.SanitizeProtoRelPath(entry.Path, true)
		if err != nil {
			return nil, err
		}
		abs := filepath.Join(dir, filepath.FromSlash(clean))
		if !isWithinBase(root.absDir, abs) {
			continue
		}
		if _, ok := seen[abs]; ok {
			continue
		}
		rel, err := filepath.Rel(root.absDir, abs)
		if err != nil {
			return nil, err
		}
		rel = filepath.ToSlash(rel)
		if !root.isChannelA && matchAnyDoublestar([]string{"**/testbench/**", "**/lt_include/**", "**/testdata/**", "**/mock/**", "**/mocks/**"}, strings.ToLower(rel)) {
			continue
		}
		seen[abs] = struct{}{}
		ids = append(ids, entry.SHA)
		items = append(items, SharedBaseSourceCandidate{AbsPath: abs, RelPath: rel, NormPath: NormalizeLogicalPath(rel, stripPG), Basename: path.Base(rel), Priority: root.priority, IsChannelA: root.isChannelA})
	}
	if len(ids) == 0 {
		return nil, nil
	}
	blobs, failures, err := gitsync.ReadBlobsBatch(ctx, dir, ids, 2*1024*1024)
	if err != nil {
		return nil, err
	}
	for i, id := range ids {
		if err := failures[id]; err != nil {
			return nil, err
		}
		items[i].RawBytes = blobs[id]
	}
	return items, nil
}
