package gitclient

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"code-common/backend/gitsync"
	"code-contract/internal/server/versions"
	"code-contract/models"
)

var (
	ErrFetchDisabled  = errors.New("未启用私有引用联网权限")
	ErrRefMissing     = errors.New("远端不存在指定引用")
	ErrRefConflict    = errors.New("同名本地缓存引用不一致")
	ErrNotCommit      = errors.New("引用无法解析为提交")
	ErrInputChanged   = errors.New("契约池输入已变化，请重新预览")
	ErrRepoAccess     = errors.New("远端仓库访问或鉴权失败")
	ErrRepoCorrupt    = errors.New("仓库引用或对象损坏")
	ErrNoTargetBranch = errors.New("平台仓未配置默认分支且未设置回退分支")
)

type ReferenceRequest struct {
	CodesDir, URL       string
	Policy              string
	AllowFetch, Preview bool
	Target              string
	Fallbacks           []string
	Pin                 *models.VersionRepoOverride
}

type RepoResolution struct {
	Requested   string     `json:"requested_ref"`
	Attempts    []string   `json:"attempts"`
	Kind        string     `json:"ref_type"`
	Name        string     `json:"resolved_ref"`
	Branch      string     `json:"resolved_branch"`
	Commit      string     `json:"resolved_commit"`
	Source      string     `json:"branch_resolution_source"`
	CacheSource string     `json:"cache_source,omitempty"`
	CommitTime  *time.Time `json:"commit_time,omitempty"`
	Reason      string     `json:"reason,omitempty"`
}

func validObjectID(v string) bool {
	if len(v) != 40 && len(v) != 64 {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}

func gitObjectCommand(ctx context.Context, dir string, args ...string) (string, int, error) {
	if err := ctx.Err(); err != nil {
		return "", -1, err
	}
	flags := []string{"-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "core.hooksPath=/dev/null"}
	out, code, err := gitsync.ExecCommandWithProcessGroupEnv(ctx, dir, []string{"GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1"}, "git", append(flags, args...)...)
	if ctx.Err() != nil {
		return "", code, ctx.Err()
	}
	if err != nil {
		if gitsync.IsAuthOrPermissionError(string(out)) {
			return "", code, ErrRepoAccess
		}
		return "", code, fmt.Errorf("Git %s 失败，退出码 %d", args[0], code)
	}
	return strings.TrimSpace(string(out)), code, nil
}

// remoteObject 仅精确匹配完整引用。只有远端明确报告没有匹配项时才可回退。
func remoteObject(ctx context.Context, url, ref string) (string, string, error) {
	out, code, err := gitObjectCommand(ctx, "", "ls-remote", "--exit-code", "--", url, ref, ref+"^{}")
	if err != nil {
		if code == 2 && ctx.Err() == nil && !errors.Is(err, ErrRepoAccess) {
			return "", "", ErrRefMissing
		}
		return "", "", err
	}
	var object, peeled string
	for _, line := range strings.Split(out, "\n") {
		oid, full, ok := strings.Cut(line, "\t")
		if !ok || !validObjectID(oid) {
			continue
		}
		switch full {
		case ref:
			object = oid
		case ref + "^{}":
			peeled = oid
		}
	}
	if object == "" {
		return "", "", ErrRepoCorrupt
	}
	if peeled == "" {
		peeled = object
	}
	return object, peeled, nil
}

func peelCommit(ctx context.Context, local, oid string) (string, error) {
	if !validObjectID(oid) {
		return "", ErrRepoCorrupt
	}
	out, _, err := gitObjectCommand(ctx, local, "rev-parse", "--verify", oid+"^{commit}")
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil || !validObjectID(out) {
		return "", ErrNotCommit
	}
	return out, nil
}

// 不允许部分克隆在读取 blob 时隐式联网，也不接受无法核对来源或替换了对象的缓存。
func verifyObjectCache(ctx context.Context, local, url string) error {
	origin, _, err := gitObjectCommand(ctx, local, "config", "--local", "--get", "remote.origin.url")
	if err != nil || origin == "" || gitsync.NormalizeGitURL(origin) != gitsync.NormalizeGitURL(url) {
		return ErrRepoCorrupt
	}
	if _, code, _ := gitObjectCommand(ctx, local, "config", "--get-regexp", `^(remote\..*\.promisor|extensions\.partialclone)$`); code != 1 {
		return ErrRepoCorrupt
	}
	replace, _, err := gitObjectCommand(ctx, local, "for-each-ref", "--count=1", "--format=%(refname)", "refs/replace/")
	if err != nil || replace != "" {
		return ErrRepoCorrupt
	}
	return nil
}

func readCachedRef(ctx context.Context, local, ref string, hit *RepoResolution) error {
	names := []string{"refs/contract/" + strings.TrimPrefix(ref, "refs/")}
	if hit.Kind == models.RefBranch {
		names = append(names, "refs/remotes/origin/"+hit.Name)
	} else {
		names = append(names, ref)
	}
	var chosen string
	for _, name := range names {
		oid, code, err := gitObjectCommand(ctx, local, "show-ref", "--verify", "--hash", name)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// show-ref 缺引用与损坏可能同码。quiet 仅以 1 表示不存在。
			if _, missing, _ := gitObjectCommand(ctx, local, "show-ref", "--verify", "--quiet", name); missing == 1 {
				continue
			}
			return fmt.Errorf("%w: %s (%d)", ErrRepoCorrupt, name, code)
		}
		if chosen != "" && chosen != oid {
			return ErrRefConflict
		}
		chosen = oid
		if hit.CacheSource == "" {
			hit.CacheSource = name
		}
	}
	if chosen == "" {
		return ErrLocalCacheMissing
	}
	sha, err := peelCommit(ctx, local, chosen)
	if err != nil {
		return err
	}
	hit.Commit = sha
	return nil
}

func fetchPrivateRef(ctx context.Context, local, url, ref, oid, want string) error {
	if _, err := os.Stat(filepath.Join(local, ".git")); errors.Is(err, os.ErrNotExist) {
		entries, err := os.ReadDir(local)
		if (err != nil && !errors.Is(err, os.ErrNotExist)) || len(entries) > 0 {
			return errors.New("拒绝初始化非空共享目录")
		}
		if err := os.MkdirAll(local, 0775); err != nil {
			return err
		}
		if _, _, err := gitObjectCommand(ctx, local, "init", "--quiet", "--template="); err != nil {
			return err
		}
		if _, _, err := gitObjectCommand(ctx, local, "remote", "add", "origin", url); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := verifyObjectCache(ctx, local, url); err != nil {
		return err
	}
	// 以 URL 和空 refmap 拉对象，禁止更新 FETCH_HEAD、平台跟踪引用或自动跟随 Tag。
	if _, _, err := gitObjectCommand(ctx, local, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--refmap=", "--", url, ref); err != nil {
		return err
	}
	sha, err := peelCommit(ctx, local, oid)
	if err != nil {
		return err
	}
	if sha != want {
		return ErrInputChanged
	}
	private := "refs/contract/" + strings.TrimPrefix(ref, "refs/")
	_, _, err = gitObjectCommand(ctx, local, "update-ref", "--no-deref", private, oid)
	return err
}

// ResolveRepoReference 每个仓仅在同一物理锁内固定对象。预览从不初始化或更新共享仓。
func ResolveRepoReference(ctx context.Context, req ReferenceRequest) (RepoResolution, error) {
	hasTarget := req.Target != ""
	hit := RepoResolution{Kind: models.RefBranch, Source: "TARGET", Requested: req.Target}
	var names []string
	switch {
	case req.Pin != nil:
		if !req.Pin.Enabled || (req.Pin.RefType != models.RefBranch && req.Pin.RefType != models.RefTag) {
			return hit, models.ErrInvalidVersion
		}
		hit.Kind, hit.Source, hit.Requested = req.Pin.RefType, "OVERRIDE", req.Pin.BranchOrTag
		names = []string{hit.Requested}
	case hasTarget:
		names = append([]string{req.Target}, req.Fallbacks...)
	case len(req.Fallbacks) > 0:
		hit.Source, hit.Requested = "FALLBACK", req.Fallbacks[0]
		names = append([]string(nil), req.Fallbacks...)
	default:
		return hit, ErrNoTargetBranch
	}
	for _, name := range names {
		if !versions.ValidRef(name) {
			return hit, models.ErrInvalidVersion
		}
	}
	online := req.Policy == models.SyncCachePolicyFetchMissing
	if !online && req.Policy != models.SyncCachePolicyCacheOnly {
		return hit, models.ErrInvalidVersion
	}
	if online && !req.AllowFetch {
		return hit, ErrFetchDisabled
	}
	local, err := gitsync.ResolveRepoLocalPath(req.CodesDir, req.URL)
	if err != nil {
		return hit, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	mode := gitsync.LockShared
	if online && !req.Preview {
		mode = gitsync.LockExclusive
	}
	if ctx.Err() != nil {
		return hit, ctx.Err()
	}
	lock, err := gitsync.AcquireRepoLock(ctx, req.CodesDir, local, mode)
	if err != nil {
		return hit, err
	}
	defer lock.Release()
	if _, err := os.Stat(filepath.Join(local, ".git")); err == nil {
		if err := verifyObjectCache(ctx, local, req.URL); err != nil {
			return hit, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return hit, err
	} else if !online {
		hit.Attempts = []string{hit.Requested}
		return hit, ErrLocalCacheMissing
	}
	for i, name := range names {
		hit.Attempts = append(hit.Attempts, name)
		hit.Name = name
		ref := "refs/heads/" + name
		if hit.Kind == models.RefTag {
			ref = "refs/tags/" + name
		} else {
			hit.Branch = name
		}
		if !online {
			if err := readCachedRef(ctx, local, ref, &hit); err != nil {
				return hit, err
			}
			if req.Pin == nil && !hasTarget {
				hit.Source = "FALLBACK"
				hit.Reason = "平台仓未配置默认分支"
			}
		} else {
			oid, sha, err := remoteObject(ctx, req.URL, ref)
			if errors.Is(err, ErrRefMissing) && i+1 < len(names) {
				continue
			}
			if err != nil {
				return hit, err
			}
			if req.Pin == nil && !hasTarget {
				hit.Source = "FALLBACK"
				if i == 0 {
					hit.Reason = "平台仓未配置默认分支"
				} else {
					hit.Reason = "平台仓未配置默认分支，且远端缺少 " + strings.Join(names[:i], "、")
				}
			} else if i > 0 {
				hit.Source = "FALLBACK"
				hit.Reason = "远端缺少 " + strings.Join(names[:i], "、")
			}
			hit.Commit = sha
			hit.CacheSource = "REMOTE"
			if req.Preview {
				return hit, nil
			}
			if err := fetchPrivateRef(ctx, local, req.URL, ref, oid, sha); err != nil {
				return hit, err
			}
		}
		meta, err := gitsync.ReadCommitMeta(ctx, local, hit.Commit)
		if err != nil {
			return hit, err
		}
		hit.CommitTime = &meta.CommittedAt
		return hit, nil
	}
	return hit, ErrRefMissing
}
