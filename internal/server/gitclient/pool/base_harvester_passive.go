package pool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"code-common/backend/gitsync"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/gitclient/gitrepo"
	"code-contract/internal/server/gitclient/normalize"
	"code-contract/models"
)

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
	GovDoc        *normalize.GovernanceConfigDoc
	Repos         []models.GitRepo
	LocalRepoDirs map[uint64]string
	stripPG       bool
	norm          *normalize.RuleBasedNormalizer
	excludeGlobs  []string
	cache         map[uint64][]passiveProtoEntry
	failedRepos   map[uint64]bool
}

// NewPassiveRepoHarvester 构建基于宿主机共享 Git 缓存的被动收割器（绝不执行全盘 WalkDir）。
func NewPassiveRepoHarvester(codesDir string, repos []models.GitRepo, govDoc *normalize.GovernanceConfigDoc) *PassiveRepoHarvester {
	doc := normalize.DefaultGovernanceConfig()
	if govDoc != nil {
		doc = *govDoc
	}
	sortedRepos := make([]models.GitRepo, 0, len(repos))
	for _, r := range repos {
		if !r.SyncEnabled || r.PlatformRepoID == SystemSharedBasePlatformRepoID {
			continue
		}
		if normalize.ShouldExcludeRepoByR0(r.SubsystemSlug, r.Name, doc.Global) {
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
		norm:         normalize.NewRuleBasedNormalizer(&doc),
		excludeGlobs: append([]string(nil), doc.Global.ExcludeGlobs...),
		cache:        make(map[uint64][]passiveProtoEntry),
		failedRepos:  make(map[uint64]bool),
	}
}

// NewPassiveRepoHarvesterFromDirs 构建直接面向本地目录映射的被动收割器（用于纯本地目录或单测场景）。
func NewPassiveRepoHarvesterFromDirs(dirs map[string]string, govDoc *normalize.GovernanceConfigDoc) *PassiveRepoHarvester {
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
			if gitrepo.MatchAnyDoublestar(h.excludeGlobs, cleanedPath) {
				return nil
			}
			entries = append(entries, passiveProtoEntry{
				repo:        repo,
				localPath:   p,
				relPath:     cleanedPath,
				normPath:    normalize.NormalizeLogicalPath(cleanedPath, h.stripPG),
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
		if gitrepo.MatchAnyDoublestar(h.excludeGlobs, cleanedPath) {
			continue
		}
		entries = append(entries, passiveProtoEntry{
			repo:      repo,
			localPath: localPath,
			fullRef:   fullRef,
			blobSHA:   te.SHA,
			relPath:   cleanedPath,
			normPath:  normalize.NormalizeLogicalPath(cleanedPath, h.stripPG),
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

	auxJSON := normalize.BuildEffectiveRepoAuxJSON(ent.repo, h.GovDoc)
	normOut, nErr := h.norm.Normalize(ctx, normalize.NormalizeInput{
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
	gate := normalize.ParseProtoSyntaxOnly(targetNormPath, res.CleanContent)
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
		normImp := normalize.NormalizeLogicalPath(imp, h.stripPG)
		if normImp == "" || normalize.IsWellKnownProtoImport(normImp) || !strings.Contains(normImp, "/") {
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
			if normalize.IsWellKnownProtoImport(depImp) {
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
		if !root.isChannelA && gitrepo.MatchAnyDoublestar([]string{"**/testbench/**", "**/lt_include/**", "**/testdata/**", "**/mock/**", "**/mocks/**"}, strings.ToLower(rel)) {
			continue
		}
		seen[abs] = struct{}{}
		ids = append(ids, entry.SHA)
		items = append(items, SharedBaseSourceCandidate{AbsPath: abs, RelPath: rel, NormPath: normalize.NormalizeLogicalPath(rel, stripPG), Basename: path.Base(rel), Priority: root.priority, IsChannelA: root.isChannelA})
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
