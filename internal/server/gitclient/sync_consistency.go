package gitclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"code-contract/internal/server/decoder"
	"code-contract/models"

	"gorm.io/gorm"
)

// ComputeConsistency 执行无状态只读 SHA256 对账（严禁写入任何数据库表）
func (s *SyncService) ComputeConsistency(
	ctx context.Context,
	repoID uint64,
	bundleID *uint64,
	branch string,
) (*ConsistencyReport, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("SyncService 未初始化")
	}
	var repo models.GitRepo
	if err := s.db.First(&repo, repoID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrGitRepoNotFound
		}
		return nil, err
	}

	targetBranch := strings.TrimSpace(branch)
	if targetBranch == "" {
		targetBranch = strings.TrimSpace(repo.DefaultBranch)
		if targetBranch == "" {
			targetBranch = "main"
		}
	}

	var bundles []models.GitProtoBundle
	q := s.db.Where("git_repo_id = ?", repo.ID)
	if bundleID != nil && *bundleID > 0 {
		q = q.Where("id = ?", *bundleID)
	}
	if err := q.Order("id ASC").Find(&bundles).Error; err != nil {
		return nil, err
	}
	if len(bundles) == 0 {
		return nil, ErrGitBundleNotFound
	}

	subdir := ""
	if bundleID != nil && *bundleID > 0 {
		subdir = bundles[0].SubdirPath
	}
	snap, err := s.fetchRemoteSnapshot(ctx, &repo, targetBranch, subdir, "")
	if err != nil {
		return nil, err
	}

	report := &ConsistencyReport{
		RepoID:    repo.ID,
		RepoName:  repo.Name,
		Branch:    targetBranch,
		CommitSHA: snap.CommitSHA,
		Items:     make([]ConsistencyFileItem, 0),
	}

	for _, b := range bundles {
		sliced, _, sliceErr := sliceBundleFiles(snap, b)
		if sliceErr != nil {
			return nil, sliceErr
		}
		remoteByPath := make(map[string]SlicedProtoFile, len(sliced))
		for _, sf := range sliced {
			remoteByPath[sf.FilePath] = sf
		}

		var dbFiles []models.ProtoFile
		if findErr := s.db.Where("bundle_id = ? AND is_deleted = false", b.ID).Order("file_path ASC").Find(&dbFiles).Error; findErr != nil {
			return nil, findErr
		}
		dbByPath := make(map[string]models.ProtoFile, len(dbFiles))
		for _, df := range dbFiles {
			dbByPath[df.FilePath] = df
		}

		allPathsSet := make(map[string]struct{}, len(remoteByPath)+len(dbByPath))
		for p := range remoteByPath {
			allPathsSet[p] = struct{}{}
		}
		for p := range dbByPath {
			allPathsSet[p] = struct{}{}
		}
		allPaths := make([]string, 0, len(allPathsSet))
		for p := range allPathsSet {
			allPaths = append(allPaths, p)
		}
		sort.Strings(allPaths)

		for _, p := range allPaths {
			rf, hasRemote := remoteByPath[p]
			df, hasDB := dbByPath[p]
			item := ConsistencyFileItem{
				BundleID:         b.ID,
				BundleName:       b.BundleName,
				TargetSchemaName: b.TargetSchemaName,
				FilePath:         p,
			}
			switch {
			case hasRemote && hasDB && rf.SHA256 == df.ContentSHA256:
				item.Status = ConsistencyInSync
				item.RemoteSHA256 = rf.SHA256
				item.DBSHA256 = df.ContentSHA256
				item.DBVersion = df.LatestVersionNum
				report.Summary.InSync++
			case hasRemote && hasDB:
				item.Status = ConsistencyModified
				item.RemoteSHA256 = rf.SHA256
				item.DBSHA256 = df.ContentSHA256
				item.DBVersion = df.LatestVersionNum
				report.Summary.Modified++
			case hasRemote:
				item.Status = ConsistencyRemoteOnly
				item.RemoteSHA256 = rf.SHA256
				report.Summary.RemoteOnly++
			default:
				item.Status = ConsistencyDBOnly
				item.DBSHA256 = df.ContentSHA256
				item.DBVersion = df.LatestVersionNum
				report.Summary.DBOnly++
			}
			report.Items = append(report.Items, item)
		}
	}

	return report, nil
}

func sliceBundleFiles(snap *RemoteCommitSnapshot, bundle models.GitProtoBundle) ([]SlicedProtoFile, []string, error) {
	if snap == nil {
		return nil, nil, errors.New("RemoteCommitSnapshot 不能为空")
	}
	subdir, err := SanitizeSubdirPath(bundle.SubdirPath)
	if err != nil {
		return nil, nil, err
	}

	includeGlobs := bundle.FileGlobs()
	excludeGlobs := bundle.ExcludeGlobs()

	out := make([]SlicedProtoFile, 0, len(snap.Files))
	paths := make([]string, 0, len(snap.Files))
	var totalBytes int64

	for _, rf := range snap.Files {
		rawRepoPath := strings.TrimSpace(rf.RepoFilePath)
		if rawRepoPath == "" {
			rawRepoPath = strings.TrimSpace(rf.FilePath)
		}
		if !strings.HasSuffix(rawRepoPath, ".proto") {
			continue
		}
		// 无论是否落在本 Bundle 子目录下，任何疑似穿越路径均立即拒绝
		repoRel, sErr := decoder.SanitizeProtoRelPath(rawRepoPath, true)
		if sErr != nil {
			return nil, nil, sErr
		}

		relPath := repoRel
		if subdir != "." {
			prefix := subdir + "/"
			if !strings.HasPrefix(repoRel, prefix) {
				continue
			}
			relPath = strings.TrimPrefix(repoRel, prefix)
		}
		cleanRel, relErr := decoder.SanitizeProtoRelPath(relPath, true)
		if relErr != nil {
			return nil, nil, relErr
		}

		if len(includeGlobs) > 0 && !matchAnyProtoGlob(includeGlobs, cleanRel) {
			continue
		}
		if len(excludeGlobs) > 0 && matchAnyProtoGlob(excludeGlobs, cleanRel) {
			continue
		}

		contentBytes := rf.Content
		totalBytes += int64(len(contentBytes))
		if totalBytes > int64(decoder.MaxDescriptorFileSize) {
			return nil, nil, fmt.Errorf("Bundle [%s] 的 .proto 源码总大小超出 16MB (%d Bytes) 上限", bundle.BundleName, decoder.MaxDescriptorFileSize)
		}
		shaHex := rf.SHA256
		if shaHex == "" {
			sum := sha256.Sum256(contentBytes)
			shaHex = hex.EncodeToString(sum[:])
		}
		contentStr := string(contentBytes)
		out = append(out, SlicedProtoFile{
			FilePath:     cleanRel,
			RepoFilePath: repoRel,
			PackageName:  parseProtoPackageName(contentStr),
			Content:      contentBytes,
			SHA256:       shaHex,
			LineCount:    countNormalizedLines(contentStr),
		})
		paths = append(paths, cleanRel)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].FilePath < out[j].FilePath })
	sort.Strings(paths)
	return out, paths, nil
}
