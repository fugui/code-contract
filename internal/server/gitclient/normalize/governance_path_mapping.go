package normalize

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"code-contract/internal/server/decoder"
	"code-contract/internal/server/gitclient/gitrepo"
	"code-contract/models"

	"gorm.io/gorm"
)

// ResolveEffectiveExportTarget 按 ADR-27 方案 A 计算单仓在 protos/clean/ 下的有效导出目录。
// 注意：protos/raw/ 始终使用平台原始 subsystem_slug + repo_slug，不受此覆写影响。
func ResolveEffectiveExportTarget(repo models.GitRepo, override *RepoGovernanceSpec) (subsystemSlug string, repoDirSlug string) {
	rawSub := strings.TrimSpace(repo.ExportTargetSubsystem)
	if override != nil && strings.TrimSpace(override.ExportTargetSubsystem) != "" {
		rawSub = strings.TrimSpace(override.ExportTargetSubsystem)
	}
	if rawSub != "" {
		subsystemSlug = gitrepo.NormalizeSlug(rawSub, nil, "exp-sub:"+rawSub, true)
	} else if strings.TrimSpace(repo.SubsystemSlug) != "" {
		subsystemSlug = gitrepo.NormalizeSlug(repo.SubsystemSlug, nil, "sub:"+repo.SubsystemSlug, true)
	} else {
		subsystemSlug = gitrepo.UnassignedSubsystemSlug
	}

	rawDir := strings.TrimSpace(repo.ExportTargetRepoDir)
	if override != nil && strings.TrimSpace(override.ExportTargetRepoDir) != "" {
		rawDir = strings.TrimSpace(override.ExportTargetRepoDir)
	}
	if rawDir != "" {
		repoDirSlug = gitrepo.NormalizeSlug(rawDir, nil, fmt.Sprintf("exp-repo:%d", repo.ID), false)
	} else {
		repoDirSlug = gitrepo.NormalizeSlug(repo.Name, nil, fmt.Sprintf("repo:%d", repo.ID), false)
	}
	return subsystemSlug, repoDirSlug
}

// CheckGlobalExportTargetCollisions 检测同产品（默认 productID=0）启用同步仓库之间的 (effective_subsystem, effective_repo_dir) 碰撞。
func CheckGlobalExportTargetCollisions(
	ctx context.Context,
	db *gorm.DB,
	overridesByRepoID map[uint64]*RepoGovernanceSpec,
	productID ...uint,
) ([]ExportTargetCollision, error) {
	if db == nil {
		return nil, nil
	}
	var pid uint
	if len(productID) > 0 {
		pid = productID[0]
	}
	var repos []models.GitRepo
	if err := gitrepo.ApplyGitRepoProductFilter(db.WithContext(ctx), "", pid).Order("id ASC").Find(&repos).Error; err != nil {
		return nil, err
	}

	type bucket struct {
		sub   string
		dir   string
		ids   []uint64
		names []string
	}
	buckets := make(map[string]*bucket, len(repos))
	var keys []string

	for _, r := range repos {
		ov := overridesByRepoID[r.ID]
		enabled := r.SyncEnabled
		if ov != nil && ov.SyncEnabled != nil {
			enabled = *ov.SyncEnabled
		}
		if !enabled {
			continue
		}
		sub, dir := ResolveEffectiveExportTarget(r, ov)
		k := sub + "\x00" + dir
		b, ok := buckets[k]
		if !ok {
			b = &bucket{sub: sub, dir: dir}
			buckets[k] = b
			keys = append(keys, k)
		}
		b.ids = append(b.ids, r.ID)
		b.names = append(b.names, r.Name)
	}

	sort.Strings(keys)
	var collisions []ExportTargetCollision
	for _, k := range keys {
		b := buckets[k]
		if len(b.ids) > 1 {
			collisions = append(collisions, ExportTargetCollision{
				TargetSubsystem: b.sub,
				TargetRepoDir:   b.dir,
				RepoIDs:         b.ids,
				RepoNames:       b.names,
			})
		}
	}
	if len(collisions) > 0 {
		first := collisions[0]
		return collisions, fmt.Errorf("%w: clean/%s/%s 被仓库 %v 同时占用",
			ErrExportTargetConflict, first.TargetSubsystem, first.TargetRepoDir, first.RepoNames)
	}
	return nil, nil
}

// IsWellKnownProtoImport 判断是否为标准 Protobuf Well-Known Types 导入路径（永不改写或剥离）。
func IsWellKnownProtoImport(relPath string) bool {
	cleaned := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"), "./")
	return strings.HasPrefix(cleaned, "google/protobuf/")
}

var wellKnownBareProtoNames = map[string]string{
	"any.proto":            "google/protobuf/any.proto",
	"api.proto":            "google/protobuf/api.proto",
	"descriptor.proto":     "google/protobuf/descriptor.proto",
	"duration.proto":       "google/protobuf/duration.proto",
	"empty.proto":          "google/protobuf/empty.proto",
	"field_mask.proto":     "google/protobuf/field_mask.proto",
	"source_context.proto": "google/protobuf/source_context.proto",
	"struct.proto":         "google/protobuf/struct.proto",
	"timestamp.proto":      "google/protobuf/timestamp.proto",
	"type.proto":           "google/protobuf/type.proto",
	"wrappers.proto":       "google/protobuf/wrappers.proto",
}

// ResolveWellKnownBareProtoImport 将裸标准 Google WKT 文件名（如 empty.proto）规范为 google/protobuf/<name>。
func ResolveWellKnownBareProtoImport(relPath string) (string, bool) {
	cleaned := strings.TrimSpace(strings.ReplaceAll(relPath, "\\", "/"))
	for strings.HasPrefix(cleaned, "./") {
		cleaned = strings.TrimPrefix(cleaned, "./")
	}
	if cleaned == "" || strings.Contains(cleaned, "/") {
		return "", false
	}
	canonical, ok := wellKnownBareProtoNames[cleaned]
	return canonical, ok
}

// StripPGPathSegment 按 POSIX '/' 切分路径段，仅移除严格等于 "pg" 且非最后一段文件名的独立目录段 (ADR-28 §2.1)。
// 严禁使用子串替换，确保 extpg/intpg/pggen/pg_common/mypg 与文件名 pg.proto 绝对不被误伤。
func StripPGPathSegment(relPath string) string {
	trimmed := strings.TrimSpace(strings.ReplaceAll(relPath, "\\", "/"))
	if trimmed == "" {
		return ""
	}
	for strings.HasPrefix(trimmed, "./") {
		trimmed = strings.TrimPrefix(trimmed, "./")
	}
	if IsWellKnownProtoImport(trimmed) {
		return trimmed
	}
	segs := strings.Split(strings.Trim(trimmed, "/"), "/")
	if len(segs) <= 1 {
		return strings.Trim(trimmed, "/")
	}
	out := make([]string, 0, len(segs))
	lastIdx := len(segs) - 1
	for i, seg := range segs {
		if seg == "" || seg == "." {
			continue
		}
		if i < lastIdx && seg == "pg" {
			continue
		}
		out = append(out, seg)
	}
	if len(out) == 0 {
		return segs[lastIdx]
	}
	return strings.Join(out, "/")
}

// NormalizeLogicalPath 将任意相对路径或 import 路径归一化至全池唯一逻辑坐标系 (ADR-28 §2.1)。
func NormalizeLogicalPath(relPath string, stripPG bool) string {
	cur := strings.TrimSpace(strings.ReplaceAll(relPath, "\\", "/"))
	for strings.HasPrefix(cur, "./") {
		cur = strings.TrimPrefix(cur, "./")
	}
	cur = strings.TrimLeft(cur, "/")
	if cur == "" {
		return ""
	}
	if IsWellKnownProtoImport(cur) {
		return cur
	}
	if stripPG {
		cur = StripPGPathSegment(cur)
	}
	if cleaned, err := decoder.SanitizeProtoRelPath(cur, true); err == nil && cleaned != "" {
		return cleaned
	}
	return cur
}

// ShouldExcludeRepoByR0 判断普通业务仓库是否命中 R0 仓库/子系统级排除规则（严禁用于 R4 shared_base_sources）。
func ShouldExcludeRepoByR0(subsystem, repoName string, global GlobalGovernanceSection) bool {
	subTrim := strings.TrimSpace(subsystem)
	for _, exSub := range global.ExcludeSubsystems {
		if exSub != "" && strings.EqualFold(strings.TrimSpace(exSub), subTrim) {
			return true
		}
	}
	nameTrim := strings.TrimSpace(repoName)
	for _, pat := range global.ExcludeRepoPatterns {
		if pat == "" {
			continue
		}
		if re, err := regexp.Compile(pat); err == nil && re.MatchString(nameTrim) {
			return true
		}
	}
	return false
}

// CheckPoolStripPGCollisions 对全池路径（业务仓 + R4 基座）执行去 /pg 剥离前后碰撞检测。
// 仅报告「剥离后新产生、而在剥离前未出现」的碰撞组，确保去 /pg 动作本身不新增任何冲突。
func CheckPoolStripPGCollisions(candidates []PoolPathCandidate) []PoolStripCollision {
	if len(candidates) == 0 {
		return nil
	}
	preBuckets := make(map[string]map[string]struct{}, len(candidates))
	postBuckets := make(map[string][]PoolPathCandidate, len(candidates))
	for _, c := range candidates {
		pre := strings.TrimSpace(c.PreStripPath)
		post := strings.TrimSpace(c.PostStripPath)
		if post == "" {
			continue
		}
		if pre != "" {
			if preBuckets[pre] == nil {
				preBuckets[pre] = make(map[string]struct{})
			}
			preBuckets[pre][fmt.Sprintf("%d:%s", c.RepoID, c.RepoName)] = struct{}{}
		}
		postBuckets[post] = append(postBuckets[post], c)
	}

	keys := make([]string, 0, len(postBuckets))
	for k := range postBuckets {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var collisions []PoolStripCollision
	for _, post := range keys {
		group := postBuckets[post]
		if len(group) <= 1 {
			continue
		}
		// 若该组内所有成员原本在 PreStripPath 下就已经指向同一个路径（即原池已有的多仓同名冲突），
		// 不算由去 /pg 引入的新碰撞。
		distinctPre := make(map[string]struct{}, len(group))
		for _, item := range group {
			distinctPre[item.PreStripPath] = struct{}{}
		}
		if len(distinctPre) <= 1 {
			continue
		}
		sort.Slice(group, func(i, j int) bool {
			if group[i].RepoID != group[j].RepoID {
				return group[i].RepoID < group[j].RepoID
			}
			return group[i].PreStripPath < group[j].PreStripPath
		})
		prePaths := make([]string, 0, len(group))
		repoIDs := make([]uint64, 0, len(group))
		repoNames := make([]string, 0, len(group))
		for _, item := range group {
			prePaths = append(prePaths, item.PreStripPath)
			repoIDs = append(repoIDs, item.RepoID)
			repoNames = append(repoNames, item.RepoName)
		}
		collisions = append(collisions, PoolStripCollision{
			PostStripPath: post,
			PreStripPaths: prePaths,
			RepoIDs:       repoIDs,
			RepoNames:     repoNames,
		})
	}
	return collisions
}

// ApplyIntraRepoPathMapping 应用单仓 strip_prefixes（按配置顺序首次命中即剥离）与 path_rewrites（最长前缀替换）。
func ApplyIntraRepoPathMapping(repoRelPath string, stripPrefixes []string, pathRewrites map[string]string) (string, error) {
	return ApplyIntraRepoPathMappingWithPG(repoRelPath, stripPrefixes, pathRewrites, false)
}

// ApplyIntraRepoPathMappingWithPG 按 ADR-28 §2.1 确定性顺序执行：strip_prefixes -> path_rewrites -> StripPGPathSegment(若启用) -> SanitizeProtoRelPath。
func ApplyIntraRepoPathMappingWithPG(repoRelPath string, stripPrefixes []string, pathRewrites map[string]string, stripPG bool) (string, error) {
	cleaned, err := decoder.SanitizeProtoRelPath(repoRelPath, true)
	if err != nil {
		return "", err
	}
	cur := cleaned

	for _, rawPrefix := range stripPrefixes {
		pfx := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(rawPrefix), "\\", "/"), "./")
		if pfx == "" {
			continue
		}
		if !strings.HasSuffix(pfx, "/") {
			pfx += "/"
		}
		if strings.HasPrefix(cur, pfx) {
			trimmed := strings.TrimPrefix(cur, pfx)
			if trimmed != "" {
				cur = trimmed
			}
			break
		}
	}

	if len(pathRewrites) > 0 {
		type kv struct {
			from string
			to   string
		}
		rules := make([]kv, 0, len(pathRewrites))
		for k, v := range pathRewrites {
			nk := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(k), "\\", "/"), "./")
			if nk == "" {
				continue
			}
			rules = append(rules, kv{from: nk, to: strings.ReplaceAll(strings.TrimSpace(v), "\\", "/")})
		}
		sort.Slice(rules, func(i, j int) bool {
			if len(rules[i].from) != len(rules[j].from) {
				return len(rules[i].from) > len(rules[j].from)
			}
			return rules[i].from < rules[j].from
		})
		for _, r := range rules {
			if strings.HasPrefix(cur, r.from) {
				rest := strings.TrimPrefix(cur, r.from)
				to := r.to
				if to != "" && !strings.HasSuffix(to, "/") && rest != "" && !strings.HasPrefix(rest, "/") {
					if strings.HasSuffix(r.from, "/") {
						to += "/"
					}
				}
				joined := strings.TrimLeft(to+rest, "/")
				if joined != "" {
					cur = joined
				}
				break
			}
		}
	}

	if stripPG {
		cur = StripPGPathSegment(cur)
	}

	mapped, err := decoder.SanitizeProtoRelPath(cur, true)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrIntraRepoPathConflict, err)
	}
	return mapped, nil
}

// MapAndValidateIntraRepoPaths 对仓内所有源文件应用裁剪与重写，并在出现多对一碰撞时返回冲突明细。
func MapAndValidateIntraRepoPaths(
	paths []string,
	stripPrefixes []string,
	pathRewrites map[string]string,
) (map[string]string, []IntraRepoPathCollision, error) {
	return MapAndValidateIntraRepoPathsWithPG(paths, stripPrefixes, pathRewrites, false)
}

// MapAndValidateIntraRepoPathsWithPG 对仓内所有源文件按是否剥离 /pg 执行裁剪重写与仓内碰撞检测。
func MapAndValidateIntraRepoPathsWithPG(
	paths []string,
	stripPrefixes []string,
	pathRewrites map[string]string,
	stripPG bool,
) (map[string]string, []IntraRepoPathCollision, error) {
	sortedPaths := append([]string(nil), paths...)
	sort.Strings(sortedPaths)

	mapped := make(map[string]string, len(sortedPaths))
	reverse := make(map[string][]string, len(sortedPaths))
	for _, p := range sortedPaths {
		m, err := ApplyIntraRepoPathMappingWithPG(p, stripPrefixes, pathRewrites, stripPG)
		if err != nil {
			return nil, nil, err
		}
		mapped[p] = m
		reverse[m] = append(reverse[m], p)
	}

	var keys []string
	for k, sources := range reverse {
		if len(sources) > 1 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	collisions := make([]IntraRepoPathCollision, 0, len(keys))
	for _, k := range keys {
		collisions = append(collisions, IntraRepoPathCollision{
			MappedPath:  k,
			SourcePaths: reverse[k],
		})
	}
	if len(collisions) > 0 {
		first := collisions[0]
		return mapped, collisions, fmt.Errorf("%w: %v 同时映射到 %s",
			ErrIntraRepoPathConflict, first.SourcePaths, first.MappedPath)
	}
	return mapped, nil, nil
}
