// Package versions 管理产品内版本配置，发布状态只能由发布事务写入。
package versions

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"code-contract/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Change struct {
	VersionCode       string    `json:"version_code"`
	Name              *string   `json:"name"`
	TargetBranch      *string   `json:"target_branch"`
	FallbackBranches  *[]string `json:"fallback_branches"`
	IsDefault         *bool     `json:"is_default"`
	Status            *string   `json:"status"`
	CopyFromVersionID *uint     `json:"copy_from_version_id"`
}

var codePattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$")

// ValidRef 校验不带命名空间的 Git 短引用，后续读取始终显式拼接 heads 或 tags。
func ValidRef(name string) bool {
	if name == "" || len(name) > 255 || name == "@" || name == "HEAD" || !utf8.ValidString(name) || strings.HasPrefix(name, "refs/") || strings.HasPrefix(name, "-") || strings.HasSuffix(name, ".") || strings.Contains(name, "..") || strings.Contains(name, "@{") || strings.ContainsAny(name, " ~^:?*[\\") {
		return false
	}
	for _, r := range name {
		if r < 32 || r == 127 {
			return false
		}
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part[0] == '.' || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func validate(v models.ProductVersion) error {
	if !codePattern.MatchString(v.VersionCode) || v.Name == "" || utf8.RuneCountInString(v.Name) > 128 || !ValidRef(v.TargetBranch) || (v.Status != models.VersionActive && v.Status != models.VersionArchived) {
		return models.ErrInvalidVersion
	}
	seen := map[string]bool{v.TargetBranch: true}
	for _, r := range v.FallbackBranches {
		if !ValidRef(r) || seen[r] {
			return models.ErrInvalidVersion
		}
		seen[r] = true
	}
	if v.Status == models.VersionArchived && v.IsDefault {
		return models.ErrVersionConflict
	}
	return nil
}

func ChangeVersion(db *gorm.DB, pid, id uint, req Change) (before, after models.ProductVersion, err error) {
	ready, err := models.PoolWritesReady(db)
	if err != nil {
		return before, after, err
	}
	if !ready {
		return before, after, models.ErrVersionConflict
	}
	err = models.WithProductLock(db, pid, func(tx *gorm.DB) error {
		current, e := models.ResolveProductVersion(tx, pid, 0, false)
		if e != nil {
			return e
		}
		var src models.ProductVersion
		if id == 0 {
			after = models.ProductVersion{ProductID: pid, VersionCode: strings.TrimSpace(req.VersionCode), Status: models.VersionActive, FallbackBranches: []string{}}
			if req.CopyFromVersionID != nil {
				if *req.CopyFromVersionID == 0 {
					return models.ErrInvalidVersion
				}
				src, e = models.ResolveProductVersion(tx, pid, *req.CopyFromVersionID, false)
				if e != nil {
					return e
				}
				after.TargetBranch = src.TargetBranch
				after.FallbackBranches = src.FallbackBranches
			}
		} else {
			if req.VersionCode != "" || req.CopyFromVersionID != nil {
				return models.ErrInvalidVersion
			}
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("product_id=? AND id=?", pid, id).First(&before).Error; err != nil {
				return err
			}
			after = before
			after.ConfigRevision++
		}
		if req.Status != nil {
			after.Status = *req.Status
		}
		if req.Name != nil {
			after.Name = strings.TrimSpace(*req.Name)
		}
		if req.TargetBranch != nil {
			after.TargetBranch = *req.TargetBranch
		}
		if req.FallbackBranches != nil {
			after.FallbackBranches = *req.FallbackBranches
		}
		if req.IsDefault != nil {
			after.IsDefault = *req.IsDefault
		}
		if err := validate(after); err != nil {
			return err
		}
		if before.IsDefault && !after.IsDefault || id == 0 && after.Status != models.VersionActive {
			return models.ErrVersionConflict
		}
		if before.Status == models.VersionArchived && after.Status == before.Status {
			return models.ErrVersionConflict
		}
		if after.Status == models.VersionArchived {
			if err := checkArchivable(tx, pid, id); err != nil {
				return err
			}
			if err := tx.Delete(&models.ContractCandidate{}, "version_id=?", id).Error; err != nil {
				return err
			}
		}
		if after.IsDefault && current.ID != id {
			if err := tx.Model(&current).Updates(map[string]any{"is_default": false, "config_revision": gorm.Expr("config_revision+1")}).Error; err != nil {
				return err
			}
		}
		if id == 0 {
			if err := tx.Create(&after).Error; err != nil {
				return err
			}
			if src.ID != 0 {
				if err := copyConfig(tx, src, after); err != nil {
					return err
				}
			}
		} else if err := tx.Save(&after).Error; err != nil {
			return err
		}
		var n int64
		if err := tx.Model(&models.ProductVersion{}).Where("product_id=? AND is_default AND status='ACTIVE'", pid).Count(&n).Error; err != nil {
			return err
		}
		if n != 1 {
			return models.ErrVersionConflict
		}
		return nil
	})
	return
}

func checkArchivable(tx *gorm.DB, pid, id uint) error {
	var agents int64
	if err := tx.Model(&models.Agent{}).Where("product_id=? AND bound_version_id=?", pid, id).Count(&agents).Error; err != nil {
		return err
	}
	jobs, err := models.CountPoolJobs(tx, pid, id)
	if err != nil {
		return err
	}
	var recordings int64
	if err := tx.Model(&models.RecordingSession{}).Where("product_id=? AND status IN ? AND EXISTS (SELECT 1 FROM jsonb_each(contract_snapshots) AS snapshots WHERE snapshots.value->>'version_id'=?)", pid, []string{models.SessionStatusPending, models.SessionStatusRecording, models.SessionStatusStopping}, fmt.Sprint(id)).Count(&recordings).Error; err != nil {
		return err
	}
	var replays int64
	if err := tx.Model(&models.ReplayTask{}).Where("product_id=? AND version_id=? AND lifecycle_state NOT IN ?", pid, id, []string{"FAILED", "CANCELLED", "COMPLETED"}).Count(&replays).Error; err != nil {
		return err
	}
	if agents+jobs+recordings+replays > 0 {
		return models.ErrPoolBusy
	}
	return nil
}

func copyConfig(tx *gorm.DB, src, dst models.ProductVersion) error {
	scope, err := models.LoadProductRepositories(tx, dst.ProductID)
	if err != nil {
		return err
	}
	var overrides []models.VersionRepoOverride
	if err := tx.Where("product_id=? AND version_id=?", src.ProductID, src.ID).Find(&overrides).Error; err != nil {
		return err
	}
	for _, o := range overrides {
		if _, ok := scope[o.PlatformRepoID]; !ok {
			return models.ErrVersionConflict
		}
		copied := models.VersionRepoOverride{ProductID: dst.ProductID, VersionID: dst.ID, PlatformRepoID: o.PlatformRepoID, Enabled: o.Enabled, RefType: o.RefType, BranchOrTag: o.BranchOrTag}
		if err := tx.Create(&copied).Error; err != nil {
			return err
		}
	}
	var repos []models.GitRepo
	if err := tx.Where("product_id=? AND version_id=? AND platform_repo_id<>?", src.ProductID, src.ID, models.SystemSharedBasePlatformRepoID).Find(&repos).Error; err != nil {
		return err
	}
	for _, r := range repos {
		platform, ok := scope[r.PlatformRepoID]
		if !ok {
			return models.ErrVersionConflict
		}
		copied := models.GitRepo{
			ProductID: &dst.ProductID, VersionID: dst.ID, PlatformRepoID: r.PlatformRepoID, Name: r.Name, RepoURL: platform.URL, DefaultBranch: platform.Branch,
			SubsystemElementID: platform.UniqueSubsystem(), SubsystemSlug: r.SubsystemSlug,
			ExportTargetSubsystem: r.ExportTargetSubsystem, ExportTargetRepoDir: r.ExportTargetRepoDir, StripPrefixesJSON: r.StripPrefixesJSON, PathRewritesJSON: r.PathRewritesJSON,
			RepoNormalizeConfigJSON: r.RepoNormalizeConfigJSON, CollectGlobsJSON: r.CollectGlobsJSON, ExcludeGlobsJSON: r.ExcludeGlobsJSON, SyncStrategy: r.SyncStrategy,
		}
		if err := tx.Create(&copied).Error; err != nil {
			return err
		}
		if !r.SyncEnabled && !r.ResumeOnRebind {
			if err := tx.Model(&copied).Updates(map[string]any{"sync_enabled": false, "proto_status": models.GitRepoProtoStatusExcluded}).Error; err != nil {
				return err
			}
		}
	}
	var doc models.ProtoGovernanceConfig
	err = tx.Where("product_id=? AND version_id=? AND is_active", src.ProductID, src.ID).Take(&doc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return tx.Create(&models.ProtoGovernanceConfig{ProductID: dst.ProductID, VersionID: dst.ID, Revision: 1, IsActive: true, ConfigJSON: doc.ConfigJSON, ConfigSHA256: doc.ConfigSHA256}).Error
}
