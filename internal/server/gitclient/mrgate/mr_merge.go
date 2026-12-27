package mrgate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"code-contract/internal/server/decoder"
	"code-contract/internal/server/gitclient/gitrepo"
	"code-contract/models"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/gorm"
)

var (
	mrMergeEnqueuerMu sync.RWMutex
	mrMergeEnqueuer   func(productID, versionID uint, platformRepoID, repoID uint64) bool
)

// SetMRMergeVersionEnqueuer 注册 MR 合入触发版本流水线的统一回调（由 gitclient.InitGlobalMRMergeScheduler 注入）。
func SetMRMergeVersionEnqueuer(fn func(productID, versionID uint, platformRepoID, repoID uint64) bool) {
	mrMergeEnqueuerMu.Lock()
	mrMergeEnqueuer = fn
	mrMergeEnqueuerMu.Unlock()
}

func enqueueMRMergeVersion(productID, versionID uint, platformRepoID, repoID uint64) bool {
	mrMergeEnqueuerMu.RLock()
	fn := mrMergeEnqueuer
	mrMergeEnqueuerMu.RUnlock()
	if fn == nil {
		return false
	}
	return fn(productID, versionID, platformRepoID, repoID)
}

func (r *MRGateRunner) loadBaselineDescriptorFiles(ctx context.Context, bundle *models.GitProtoBundle) []*descriptorpb.FileDescriptorProto {
	if r == nil || r.db == nil || bundle == nil {
		return nil
	}
	var baseSchema models.ProtoSchema
	err := r.db.WithContext(ctx).
		Where("product_id = ? AND name = ? AND is_active = true", bundle.ProductID, bundle.TargetSchemaName).
		Order("version DESC, id DESC").
		First(&baseSchema).Error
	if err != nil && bundle.LastSchemaID != nil && *bundle.LastSchemaID > 0 {
		err = r.db.WithContext(ctx).First(&baseSchema, *bundle.LastSchemaID).Error
	}
	if err != nil || len(baseSchema.DescriptorBytes) == 0 {
		return nil
	}
	var ownNames []string
	if len(baseSchema.ProtoFiles) > 0 {
		if uErr := json.Unmarshal(baseSchema.ProtoFiles, &ownNames); uErr != nil {
			ownNames = nil
		}
	}
	return extractOwnDescriptorFiles(baseSchema.DescriptorBytes, ownNames)
}

func extractOwnDescriptorFiles(descriptorBytes []byte, ownNames []string) []*descriptorpb.FileDescriptorProto {
	if len(descriptorBytes) == 0 {
		return nil
	}
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(descriptorBytes, &fds); err != nil {
		return nil
	}
	ownSet := make(map[string]struct{}, len(ownNames))
	for _, n := range ownNames {
		ownSet[n] = struct{}{}
	}
	out := make([]*descriptorpb.FileDescriptorProto, 0, len(fds.File))
	for _, f := range fds.File {
		if len(ownSet) > 0 {
			if _, ok := ownSet[f.GetName()]; !ok {
				continue
			}
		}
		out = append(out, f)
	}
	return out
}

func (r *MRGateRunner) resolveBaseLibDependentsFromProtoFiles(ctx context.Context, productID uint, changedBaseFiles []string) []decoder.AffectedDependent {
	if r == nil || r.db == nil || len(changedBaseFiles) == 0 {
		return []decoder.AffectedDependent{}
	}
	// 构造虚拟 BreakingRuleViolation (ServiceName == "") 以复用 decoder.FindAffectedDependentsForProduct 的反向 import 穿透图
	synthetic := make([]decoder.BreakingRuleViolation, 0, len(changedBaseFiles))
	for _, fp := range changedBaseFiles {
		synthetic = append(synthetic, decoder.BreakingRuleViolation{
			Rule:      "BASE_LIB_MODIFIED",
			ProtoFile: fp,
		})
	}
	dependents := decoder.FindAffectedDependentsForProduct(r.db.WithContext(ctx), productID, synthetic)
	return dependents
}

func (r *MRGateRunner) syncAndPublishMergedBundle(
	ctx context.Context,
	repo *models.GitRepo,
	bundle *models.GitProtoBundle,
	run *models.MRCheckRun,
	virtualTree map[string]string,
) *models.ProtoSchema {
	if bundle.MRAutoPublish == models.MRAutoPublishDisabled && !bundle.AutoCompile {
		return nil
	}

	// 1. 将合入后的虚拟树文件同步落库至 contract_proto_files & contract_proto_file_versions (SourceType = GIT_MR_AUTO)
	paths := make([]string, 0, len(virtualTree))
	for p := range virtualTree {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	subdir, _ := gitrepo.SanitizeSubdirPath(bundle.SubdirPath)
	now := time.Now().UTC()
	versionTag := fmt.Sprintf("mr-%d-%s", run.MRIID, shortSHA(run.HeadCommitSHA))
	touchedVerIDs := make([]uint64, 0, len(paths))

	var lockPID uint
	if repo.ProductID != nil {
		lockPID = *repo.ProductID
	}
	lk, lErr := gitrepo.AcquirePipelineLockWithTimeout(ctx, r.db, gitrepo.PipelineLockHolder{
		ProductID: lockPID,
		VersionID: repo.VersionID,
		JobType:   "MR_MERGE",
		JobID:     repo.ID,
		Holder:    strings.TrimSpace(run.AuthorUsername),
	}, 10*time.Minute)
	if lErr != nil {
		log.Printf("[mr-gate] MAIN_MERGE 获取流水线锁失败: %v", lErr)
	}

	txErr := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing []models.ProtoFile
		if err := tx.Where("bundle_id = ? AND is_deleted = false", bundle.ID).Find(&existing).Error; err != nil {
			return err
		}
		byPath := make(map[string]*models.ProtoFile, len(existing))
		for i := range existing {
			byPath[existing[i].FilePath] = &existing[i]
		}

		activeSet := make(map[string]struct{}, len(paths))
		for _, p := range paths {
			activeSet[p] = struct{}{}
			content := virtualTree[p]
			sum := sha256.Sum256([]byte(content))
			shaHex := hex.EncodeToString(sum[:])
			repoPath := p
			if subdir != "." && subdir != "" {
				repoPath = subdir + "/" + p
			}
			lineCnt := gitrepo.CountNormalizedLines(content)
			pkgName := gitrepo.ParseProtoPackageName(content)

			cur := byPath[p]
			if cur == nil {
				pf := models.ProtoFile{
					GitRepoID:        repo.ID,
					BundleID:         bundle.ID,
					TargetSchemaName: bundle.TargetSchemaName,
					Category:         bundle.Category,
					FilePath:         p,
					RepoFilePath:     repoPath,
					PackageName:      pkgName,
					ContentSHA256:    shaHex,
					LineCount:        lineCnt,
					LatestVersionNum: 1,
					LatestCommitSHA:  run.HeadCommitSHA,
					IsDeleted:        false,
				}
				if err := tx.Create(&pf).Error; err != nil {
					return err
				}
				ver := models.ProtoFileVersion{
					ProtoFileID:   pf.ID,
					Version:       1,
					VersionTag:    versionTag,
					SourceType:    models.ProtoSourceGitMRAuto,
					CommitSHA:     run.HeadCommitSHA,
					CommitMessage: run.MRTitle,
					AuthorName:    run.AuthorUsername,
					AuthorEmail:   run.AuthorEmail,
					ContentText:   content,
					ContentSHA256: shaHex,
					LineCount:     lineCnt,
					CommittedAt:   now,
				}
				if err := tx.Create(&ver).Error; err != nil {
					return err
				}
				if err := tx.Model(&pf).Update("latest_version_id", ver.ID).Error; err != nil {
					return err
				}
				touchedVerIDs = append(touchedVerIDs, ver.ID)
				continue
			}

			if cur.ContentSHA256 == shaHex {
				if cur.LatestVersionID != nil {
					touchedVerIDs = append(touchedVerIDs, *cur.LatestVersionID)
				}
				continue
			}

			ver, nextVer, err := gitrepo.UpsertCurrentProtoFileVersion(tx, cur, models.ProtoFileVersion{
				VersionTag:    versionTag,
				SourceType:    models.ProtoSourceGitMRAuto,
				CommitSHA:     run.HeadCommitSHA,
				CommitMessage: run.MRTitle,
				AuthorName:    run.AuthorUsername,
				AuthorEmail:   run.AuthorEmail,
				ContentText:   content,
				ContentSHA256: shaHex,
				LineCount:     lineCnt,
				CommittedAt:   now,
			})
			if err != nil {
				return err
			}
			if err := tx.Model(cur).Updates(map[string]any{
				"repo_file_path":     repoPath,
				"package_name":       pkgName,
				"content_sha256":     shaHex,
				"line_count":         lineCnt,
				"latest_version_id":  ver.ID,
				"latest_version_num": nextVer,
				"latest_commit_sha":  run.HeadCommitSHA,
			}).Error; err != nil {
				return err
			}
			touchedVerIDs = append(touchedVerIDs, ver.ID)
		}

		for p, oldFile := range byPath {
			if _, ok := activeSet[p]; !ok {
				if err := tx.Model(oldFile).Update("is_deleted", true).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if lk != nil {
		lk.Release()
	}
	if txErr != nil {
		log.Printf("[mr-gate] MAIN_MERGE 同步 Bundle #%d 源文件失败: %v", bundle.ID, txErr)
	}

	if r.reg == nil {
		return nil
	}

	wantAutoActivate := bundle.AutoActivate || bundle.MRAutoPublish == models.MRAutoPublishAutoActivate
	repoIDCopy := repo.ID
	bundleIDCopy := bundle.ID
	mrIIDCopy := run.MRIID

	// ADR-29 §2.3.2: MR 合入单仓不再直接激活，仅保存 GIT_MR_AUTO 预览草稿；
	// 当开启 AUTO_ACTIVATE 时，入队 5 分钟去抖的 from_stage=RECONCILE 增量流水线由阶段 ③④ 统一收敛发布。
	pid := resolveMRProductID(repo, bundle, run)
	compileIn := decoder.CompileProtoBundleInput{
		ProductID:        pid,
		Name:             bundle.TargetSchemaName,
		Category:         bundle.Category,
		VersionTag:       versionTag,
		Description:      fmt.Sprintf("Git MR !%d 合入自动编译: %s", run.MRIID, run.MRTitle),
		Files:            virtualTree,
		ProtoIncludeDirs: bundle.IncludeDirs(),
		EntryPoints:      bundle.EntryFiles(),
		AutoActivate:     false,
		SourceType:       models.ProtoSourceGitMRAuto,
		GitRepoID:        &repoIDCopy,
		SourceBundleID:   &bundleIDCopy,
		SourceCommitSHA:  run.HeadCommitSHA,
		SourceMRIID:      &mrIIDCopy,
		SourceProvider:   decoder.NewDBProtoSourceProviderForProduct(r.db, pid),
	}

	schema, _, _, compErr := r.reg.CompileAndSaveSchema(ctx, compileIn)
	if compErr != nil || schema == nil {
		log.Printf("[mr-gate] MAIN_MERGE 预览编译 Schema [%s] 失败: %v", bundle.TargetSchemaName, compErr)
	} else {
		if len(touchedVerIDs) > 0 {
			if err := r.db.WithContext(ctx).Model(&models.ProtoFileVersion{}).
				Where("id IN ?", touchedVerIDs).
				Update("schema_id", schema.ID).Error; err != nil {
				log.Printf("[mr-gate] 更新 ProtoFileVersion schema_id 失败: %v", err)
			}
		}
		if err := r.db.WithContext(ctx).Model(bundle).Updates(map[string]any{
			"last_schema_id":   schema.ID,
			"last_sync_commit": run.HeadCommitSHA,
			"last_sync_at":     &now,
		}).Error; err != nil {
			log.Printf("[mr-gate] 更新 Bundle last_schema_id 失败: %v", err)
		}
	}

	if wantAutoActivate {
		versionID := repo.VersionID
		if versionID == 0 && pid > 0 {
			if v, vErr := models.ResolveProductVersion(r.db.WithContext(ctx), pid, 0, false); vErr == nil {
				versionID = v.ID
			}
		}
		if pid > 0 && versionID > 0 {
			enqueueMRMergeVersion(pid, versionID, repo.PlatformRepoID, repo.ID)
		}
	}
	return schema
}
