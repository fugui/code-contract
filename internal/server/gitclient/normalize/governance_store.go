package normalize

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"code-contract/internal/server/gitclient/gitrepo"
	"code-contract/models"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func matchRepoSpecInDoc(repo models.GitRepo, doc *GovernanceConfigDoc) (RepoGovernanceSpec, bool) {
	if doc == nil || len(doc.Repos) == 0 {
		return RepoGovernanceSpec{}, false
	}
	if spec, ok := doc.Repos[repo.Name]; ok {
		return spec, true
	}
	for _, spec := range doc.Repos {
		if spec.PlatformRepoID > 0 && spec.PlatformRepoID == repo.PlatformRepoID {
			return spec, true
		}
	}
	return RepoGovernanceSpec{}, false
}

// MergeRepoGovernanceSpecFromModel 将 DB 中单仓治理字段合并导出为 RepoGovernanceSpec（用于生成 .json 视图）。
func MergeRepoGovernanceSpecFromModel(repo models.GitRepo) (RepoGovernanceSpec, bool) {
	normCfg := ParseRepoNormalizeConfig(repo.RepoNormalizeConfigJSON)
	stripPrefixes := repo.StripPrefixes()
	pathRewrites := repo.PathRewrites()
	hasOverride := !repo.SyncEnabled ||
		strings.TrimSpace(repo.ExportTargetSubsystem) != "" ||
		strings.TrimSpace(repo.ExportTargetRepoDir) != "" ||
		normCfg.DisableStripPGSegment ||
		len(stripPrefixes) > 0 ||
		len(pathRewrites) > 0 ||
		len(repo.CollectGlobs()) > 0 ||
		len(repo.ExcludeGlobs()) > 0 ||
		len(normCfg.DisabledRules) > 0 ||
		len(normCfg.RegexRewrites) > 0 ||
		len(normCfg.ImportRewrites) > 0 ||
		len(normCfg.ExemptFiles) > 0 ||
		len(normCfg.QuarantinedFiles) > 0
	if !hasOverride {
		return RepoGovernanceSpec{}, false
	}
	enabled := repo.SyncEnabled
	return RepoGovernanceSpec{
		PlatformRepoID:        repo.PlatformRepoID,
		SyncEnabled:           &enabled,
		SyncStrategy:          repo.SyncStrategy,
		ExportTargetSubsystem: repo.ExportTargetSubsystem,
		ExportTargetRepoDir:   repo.ExportTargetRepoDir,
		DisableStripPGSegment: normCfg.DisableStripPGSegment,
		StripPrefixes:         stripPrefixes,
		PathRewrites:          pathRewrites,
		CollectGlobs:          repo.CollectGlobs(),
		ExcludeGlobs:          repo.ExcludeGlobs(),
		DisabledRules:         normCfg.DisabledRules,
		RegexRewrites:         normCfg.RegexRewrites,
		ImportRewrites:        normCfg.ImportRewrites,
		ExemptFiles:           normCfg.ExemptFiles,
		QuarantinedFiles:      normCfg.QuarantinedFiles,
	}, true
}

// BuildEffectiveRepoAuxJSON 构造融合全局治理配置与单仓治理字段的规范 JSON，供 EffectiveNormalizerVersion 计算缓存键。
func BuildEffectiveRepoAuxJSON(repo models.GitRepo, globalCfg *GovernanceConfigDoc) []byte {
	payload := map[string]any{
		"export_target_subsystem": repo.ExportTargetSubsystem,
		"export_target_repo_dir":  repo.ExportTargetRepoDir,
		"strip_prefixes":          repo.StripPrefixes(),
		"path_rewrites":           repo.PathRewrites(),
		"repo_normalize_config":   ParseRepoNormalizeConfig(repo.RepoNormalizeConfigJSON),
	}
	if globalCfg != nil {
		payload["global"] = globalCfg.Global
		if spec, ok := matchRepoSpecInDoc(repo, globalCfg); ok {
			payload["doc_repo_override"] = spec
		}
	}
	raw, _ := json.Marshal(payload)
	return raw
}

// ExpectedRepoNormalizerVersion 计算给定仓库在当前全局治理配置下的期望 normalizer_version，
// 与 Stage B 采集及免网络重洗落库的 EffectiveNormalizerVersion 保持严格同源。
func ExpectedRepoNormalizerVersion(repo models.GitRepo, globalCfg *GovernanceConfigDoc) string {
	return EffectiveNormalizerVersion(NewRuleBasedNormalizer(globalCfg), BuildEffectiveRepoAuxJSON(repo, globalCfg))
}

// LoadActiveGovernanceConfig 读取当前生效的 proto-governance/v1 配置（默认 product_id=0）。
func LoadActiveGovernanceConfig(ctx context.Context, db *gorm.DB) (*GovernanceConfigSnapshot, error) {
	return LoadActiveGovernanceConfigForProduct(ctx, db, 0)
}

// LoadActiveGovernanceConfigForProduct 按 product_id 读取当前生效的 proto-governance/v1 配置；若尚未保存过则返回内置默认配置。
func LoadActiveGovernanceConfigForProduct(ctx context.Context, db *gorm.DB, productID uint) (*GovernanceConfigSnapshot, error) {
	doc := DefaultGovernanceConfig()
	if db != nil {
		var rec models.ProtoGovernanceConfig
		err := db.WithContext(ctx).Where("product_id = ? AND is_active = true", productID).Order("revision DESC, id DESC").First(&rec).Error
		if err == nil {
			var parsed GovernanceConfigDoc
			if err := json.Unmarshal(rec.ConfigJSON, &parsed); err != nil {
				return nil, err
			}
			doc = parsed
			doc.Revision = rec.Revision
			_, canonicalSHA, _ := MarshalGovernanceConfigCanonical(doc)
			if rec.ConfigSHA256 != "" {
				canonicalSHA = rec.ConfigSHA256
			}
			return &GovernanceConfigSnapshot{
				Doc:          doc,
				ConfigSHA256: canonicalSHA,
				UpdatedBy:    rec.UpdatedBy,
			}, nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}

		// 若表为空，自动补充本产品已有单仓治理配置以便导出 .json 时完整体现当前状态
		var repos []models.GitRepo
		if err := gitrepo.ApplyGitRepoProductFilter(db.WithContext(ctx), "", productID).Order("id ASC").Find(&repos).Error; err == nil {
			for _, r := range repos {
				if spec, ok := MergeRepoGovernanceSpecFromModel(r); ok {
					doc.Repos[r.Name] = spec
				}
			}
		}
	}
	_, shaHex, _ := MarshalGovernanceConfigCanonical(doc)
	return &GovernanceConfigSnapshot{
		Doc:          doc,
		ConfigSHA256: shaHex,
	}, nil
}

// SaveGovernanceConfigForProduct 按 product_id 验证 proto-governance/v1、检测同产品目录碰撞并持久化为新激活版本。
func SaveGovernanceConfigForProduct(
	ctx context.Context,
	db *gorm.DB,
	productID uint,
	doc GovernanceConfigDoc,
	updatedBy string,
) (*GovernanceConfigSnapshot, []models.GitRepo, []ExportTargetCollision, error) {
	if db == nil {
		return nil, nil, nil, errors.New("db 不能为空")
	}
	if err := ValidateGovernanceConfig(&doc); err != nil {
		return nil, nil, nil, err
	}

	var repos []models.GitRepo
	if err := gitrepo.ApplyGitRepoProductFilter(db.WithContext(ctx), "", productID).Order("id ASC").Find(&repos).Error; err != nil {
		return nil, nil, nil, err
	}
	overridesByRepoID := make(map[uint64]*RepoGovernanceSpec)
	matchedSpecByRepoID := make(map[uint64]RepoGovernanceSpec)
	for _, r := range repos {
		if spec, ok := matchRepoSpecInDoc(r, &doc); ok {
			sp := spec
			overridesByRepoID[r.ID] = &sp
			matchedSpecByRepoID[r.ID] = sp
		}
	}

	if cols, cErr := CheckGlobalExportTargetCollisions(ctx, db, overridesByRepoID, productID); cErr != nil {
		return nil, nil, cols, cErr
	}

	var snapshot *GovernanceConfigSnapshot
	var affectedRepos []models.GitRepo

	txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var maxRev int
		_ = tx.Model(&models.ProtoGovernanceConfig{}).
			Where("product_id = ?", productID).
			Select("COALESCE(MAX(revision), 0)").
			Scan(&maxRev).Error
		doc.Revision = maxRev + 1

		canonBytes, shaHex, mErr := MarshalGovernanceConfigCanonical(doc)
		if mErr != nil {
			return mErr
		}

		if err := tx.Model(&models.ProtoGovernanceConfig{}).
			Where("product_id = ? AND is_active = true", productID).
			Update("is_active", false).Error; err != nil {
			return err
		}

		rec := models.ProtoGovernanceConfig{
			ProductID:    productID,
			Revision:     doc.Revision,
			ConfigSHA256: shaHex,
			ConfigJSON:   datatypes.JSON(canonBytes),
			UpdatedBy:    updatedBy,
			IsActive:     true,
		}
		if err := tx.Create(&rec).Error; err != nil {
			return err
		}

		for _, r := range repos {
			spec, ok := matchedSpecByRepoID[r.ID]
			if !ok {
				continue
			}
			updates := make(map[string]any)
			if spec.SyncEnabled != nil && (*spec.SyncEnabled != r.SyncEnabled || r.ResumeOnRebind) {
				updates["resume_on_rebind"] = false
				updates["sync_enabled"] = *spec.SyncEnabled
				r.SyncEnabled = *spec.SyncEnabled
				if !*spec.SyncEnabled {
					updates["proto_status"] = models.GitRepoProtoStatusExcluded
					r.ProtoStatus = models.GitRepoProtoStatusExcluded
				} else if r.ProtoStatus == models.GitRepoProtoStatusExcluded {
					updates["proto_status"] = models.GitRepoProtoStatusPending
					r.ProtoStatus = models.GitRepoProtoStatusPending
				}
			}
			if spec.SyncStrategy != "" && spec.SyncStrategy != r.SyncStrategy {
				updates["sync_strategy"] = spec.SyncStrategy
				r.SyncStrategy = spec.SyncStrategy
			}
			if spec.ExportTargetSubsystem != r.ExportTargetSubsystem {
				updates["export_target_subsystem"] = strings.TrimSpace(spec.ExportTargetSubsystem)
				r.ExportTargetSubsystem = strings.TrimSpace(spec.ExportTargetSubsystem)
			}
			if spec.ExportTargetRepoDir != r.ExportTargetRepoDir {
				updates["export_target_repo_dir"] = strings.TrimSpace(spec.ExportTargetRepoDir)
				r.ExportTargetRepoDir = strings.TrimSpace(spec.ExportTargetRepoDir)
			}
			if b, err := json.Marshal(gitrepo.NonNilStringsSlice(spec.StripPrefixes)); err == nil {
				updates["strip_prefixes_json"] = datatypes.JSON(b)
				r.StripPrefixesJSON = datatypes.JSON(b)
			}
			if spec.PathRewrites != nil {
				if b, err := json.Marshal(spec.PathRewrites); err == nil {
					updates["path_rewrites_json"] = datatypes.JSON(b)
					r.PathRewritesJSON = datatypes.JSON(b)
				}
			}
			if len(spec.CollectGlobs) > 0 {
				if b, err := json.Marshal(spec.CollectGlobs); err == nil {
					updates["collect_globs_json"] = datatypes.JSON(b)
					r.CollectGlobsJSON = datatypes.JSON(b)
				}
			}
			mergedExclude := append([]string(nil), spec.ExcludeGlobs...)
			mergedExclude = append(mergedExclude, spec.ExtraExcludeGlobs...)
			if len(mergedExclude) > 0 {
				if b, err := json.Marshal(mergedExclude); err == nil {
					updates["exclude_globs_json"] = datatypes.JSON(b)
					r.ExcludeGlobsJSON = datatypes.JSON(b)
				}
			}
			normCfg := RepoNormalizeConfig{
				DisableStripPGSegment: spec.DisableStripPGSegment,
				DisabledRules:         gitrepo.NonNilStringsSlice(spec.DisabledRules),
				RegexRewrites:         spec.RegexRewrites,
				ImportRewrites:        spec.ImportRewrites,
				ExemptFiles:           gitrepo.NonNilStringsSlice(spec.ExemptFiles),
				QuarantinedFiles:      gitrepo.NonNilStringsSlice(spec.QuarantinedFiles),
			}
			if b, err := json.Marshal(normCfg); err == nil {
				updates["repo_normalize_config_json"] = datatypes.JSON(b)
				r.RepoNormalizeConfigJSON = datatypes.JSON(b)
			}
			if len(updates) > 0 {
				if err := tx.Model(&models.GitRepo{}).Where("id = ?", r.ID).Updates(updates).Error; err != nil {
					return err
				}
				affectedRepos = append(affectedRepos, r)
			}
		}

		snapshot = &GovernanceConfigSnapshot{
			Doc:          doc,
			ConfigSHA256: shaHex,
			UpdatedBy:    updatedBy,
		}
		return nil
	})
	if txErr != nil {
		return nil, nil, nil, txErr
	}
	return snapshot, affectedRepos, nil, nil
}
