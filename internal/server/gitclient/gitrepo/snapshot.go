package gitrepo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"code-common/backend/gitsync"
	"code-contract/config"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/security"
	"code-contract/models"

	"gorm.io/gorm"
)

// ResolveEffectiveRepoLocalPath 解析仓库在宿主机共享缓存中的物理路径及实际采集策略（r4：统一走共享缓存）。
func ResolveEffectiveRepoLocalPath(repo *models.GitRepo, codesDir string, sharedWriteEnabled bool) (localPath string, strategy string, err error) {
	return ResolveEffectiveRepoLocalPathWithPolicy(repo, codesDir, "", sharedWriteEnabled)
}

// ResolveEffectiveRepoLocalPathWithPolicy 结合批处理缓存策略与共享写开关解析宿主机共享路径及采集策略。
func ResolveEffectiveRepoLocalPathWithPolicy(repo *models.GitRepo, codesDir, cachePolicy string, sharedWriteEnabled bool) (localPath string, strategy string, err error) {
	if repo == nil {
		return "", "", errors.New("GitRepo 不能为空")
	}
	if strings.TrimSpace(codesDir) == "" {
		codesDir = config.AppConfig.Storage.GetCodesDir()
	}

	localPath, err = gitsync.ResolveRepoLocalPath(codesDir, repo.RepoURL)
	if err != nil {
		return "", "", err
	}

	policy := strings.ToUpper(strings.TrimSpace(cachePolicy))
	switch policy {
	case models.SyncCachePolicyCacheOnly:
		return localPath, models.GitSyncStrategyLocalCacheOnly, nil
	case models.SyncCachePolicyFetchMissing:
		if sharedWriteEnabled {
			return localPath, models.GitSyncStrategyFetchAndRead, nil
		}
		return localPath, models.GitSyncStrategyLocalCacheOnly, nil
	}

	strategy = strings.ToUpper(strings.TrimSpace(repo.SyncStrategy))
	if strategy == "" {
		strategy = models.GitSyncStrategyLocalCacheOnly
	}
	if !sharedWriteEnabled {
		strategy = models.GitSyncStrategyLocalCacheOnly
	}
	return localPath, strategy, nil
}

// FetchRemoteSnapshot 优先通过 REST API 获取远端分支 Proto 快照，支持按策略回退至本地 Git 缓存。
func FetchRemoteSnapshot(
	ctx context.Context,
	db *gorm.DB,
	repo *models.GitRepo,
	branch string,
	subdir string,
	preferredMode string,
) (*RemoteCommitSnapshot, error) {
	dialer, err := security.NewSafeDialer(LoadOutboundTrustedCIDRs(db))
	if err != nil {
		return nil, fmt.Errorf("初始化 SSRF 出站白名单守卫失败: %w", err)
	}
	creds, err := repo.DecryptCredentials()
	if err != nil {
		return nil, fmt.Errorf("解密 Git 仓库访问凭证失败: %w", err)
	}

	mode := strings.ToLower(strings.TrimSpace(preferredMode))
	useGitCache := mode == "git" ||
		repo.Provider == models.GitProviderGeneric ||
		repo.AuthType == models.GitAuthSSHKey

	if useGitCache {
		return FetchSnapshotViaLocalCache(ctx, dialer, repo, branch, subdir)
	}

	snap, restErr := FetchViaRESTAPI(ctx, dialer, repo, creds, branch, subdir)
	if restErr != nil {
		if errors.Is(restErr, ErrRESTFallbackAllowed) && mode == "" && strings.HasPrefix(strings.ToLower(repo.RepoURL), "http") {
			return FetchSnapshotViaLocalCache(ctx, dialer, repo, branch, subdir)
		}
		return nil, restErr
	}
	return snap, nil
}

func ValidateRepoURLSSRF(ctx context.Context, dialer *security.SafeDialer, rawURL string) error {
	if dialer == nil {
		return nil
	}
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "ssh://") {
		if err := dialer.ValidateURL(ctx, rawURL); err != nil {
			return fmt.Errorf("SSRF 防护拦截 Git 出站请求: %w", err)
		}
	}
	return nil
}

func FetchSnapshotViaLocalCache(
	ctx context.Context,
	dialer *security.SafeDialer,
	repo *models.GitRepo,
	branch string,
	subdir string,
) (*RemoteCommitSnapshot, error) {
	if repo == nil {
		return nil, errors.New("GitRepo 不能为空")
	}
	if err := ValidateRepoURLSSRF(ctx, dialer, repo.RepoURL); err != nil {
		return nil, err
	}
	codesDir := config.AppConfig.Storage.GetCodesDir()
	sharedWrite := config.AppConfig.Storage.SharedWriteEnabled
	localPath, strategy, err := ResolveEffectiveRepoLocalPath(repo, codesDir, sharedWrite)
	if err != nil {
		return nil, err
	}

	targetBranch := gitsync.ResolveBranchDefault(branch)
	var fullRef string
	if strategy == models.GitSyncStrategyLocalCacheOnly {
		_, fullRef, err = gitsync.ResolveLocalRef(ctx, localPath, "refs/remotes/origin", targetBranch)
		if err != nil {
			_, fullRef, err = gitsync.ResolveLocalRef(ctx, localPath, "refs/contract/heads", targetBranch)
		}
		if err != nil {
			return nil, err
		}
	} else {
		_, fullRef, err = gitsync.FetchBranchToRef(ctx, codesDir, localPath, repo.RepoURL, targetBranch, "refs/contract/heads")
		if err != nil {
			return nil, err
		}
	}

	lk, err := gitsync.AcquireRepoLock(ctx, codesDir, localPath, gitsync.LockShared)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lk.Release() }()

	meta, err := gitsync.ReadCommitMeta(ctx, localPath, fullRef)
	if err != nil {
		return nil, err
	}
	entries, err := gitsync.ListTreeEntries(ctx, localPath, fullRef, true, false)
	if err != nil {
		return nil, err
	}

	cleanSubdir, err := SanitizeSubdirPath(subdir)
	if err != nil {
		return nil, err
	}
	maxSingleBytes := config.AppConfig.ProtoCollect.MaxFileBytes
	if maxSingleBytes <= 0 {
		maxSingleBytes = 2 * 1024 * 1024
	}

	var shas []string
	type blobMeta struct {
		path string
		sha  string
	}
	var targets []blobMeta
	for _, ent := range entries {
		if ent.Type != "blob" || (ent.Mode != "100644" && ent.Mode != "100755") {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(ent.Path), ".proto") {
			continue
		}
		rel, sErr := decoder.SanitizeProtoRelPath(ent.Path, true)
		if sErr != nil {
			return nil, sErr
		}
		if cleanSubdir != "." && rel != cleanSubdir && !strings.HasPrefix(rel, cleanSubdir+"/") {
			continue
		}
		targets = append(targets, blobMeta{path: rel, sha: ent.SHA})
		shas = append(shas, ent.SHA)
	}

	blobs, _, err := gitsync.ReadBlobsBatch(ctx, localPath, shas, maxSingleBytes)
	if err != nil {
		return nil, err
	}

	snap := &RemoteCommitSnapshot{
		CommitSHA:     meta.CommitSHA,
		CommitMessage: meta.CommitMessage,
		AuthorName:    meta.AuthorName,
		AuthorEmail:   meta.AuthorEmail,
		CommittedAt:   meta.CommittedAt,
		Files:         make([]RemoteProtoFile, 0, len(targets)),
	}
	var totalBytes int64
	for _, tgt := range targets {
		raw := blobs[tgt.sha]
		if raw == nil {
			continue
		}
		totalBytes += int64(len(raw))
		if totalBytes > int64(decoder.MaxDescriptorFileSize) {
			return nil, fmt.Errorf("仓库 .proto 源码总体积超过 16MB (%d Bytes) 安全上限", decoder.MaxDescriptorFileSize)
		}
		sum := sha256.Sum256(raw)
		snap.Files = append(snap.Files, RemoteProtoFile{
			RepoFilePath: tgt.path,
			FilePath:     tgt.path,
			Content:      raw,
			SHA256:       hex.EncodeToString(sum[:]),
			Size:         len(raw),
		})
	}
	sort.Slice(snap.Files, func(i, j int) bool {
		return snap.Files[i].RepoFilePath < snap.Files[j].RepoFilePath
	})
	return snap, nil
}

func ListBranchesViaGitCLI(ctx context.Context, dialer *security.SafeDialer, repo *models.GitRepo) ([]string, error) {
	if repo == nil {
		return nil, errors.New("GitRepo 不能为空")
	}
	if err := ValidateRepoURLSSRF(ctx, dialer, repo.RepoURL); err != nil {
		return nil, err
	}

	out, _, runErr := gitsync.ExecCommandWithProcessGroupEnv(ctx, "", nil, "git", "ls-remote", "--heads", repo.RepoURL)
	if runErr != nil {
		return nil, fmt.Errorf("枚举远端分支失败: %s: %w", gitsync.SanitizeGitOutput(string(out)), runErr)
	}
	var branches []string
	seen := make(map[string]struct{})
	for _, line := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		ref := strings.TrimSpace(fields[1])
		if strings.HasPrefix(ref, "refs/heads/") {
			name := strings.TrimPrefix(ref, "refs/heads/")
			if _, ok := seen[name]; !ok {
				seen[name] = struct{}{}
				branches = append(branches, name)
			}
		}
	}
	sort.Strings(branches)
	return branches, nil
}
