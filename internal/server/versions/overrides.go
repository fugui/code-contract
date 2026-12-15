package versions

import (
	"code-contract/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type OverrideChange struct {
	PlatformRepoID uint64 `json:"platform_repo_id"`
	Inherit        bool   `json:"inherit"`
	Enabled        *bool  `json:"enabled"`
	RefType        string `json:"ref_type"`
	BranchOrTag    string `json:"branch_or_tag"`
}

func ListOverrides(db *gorm.DB, pid, vid uint) ([]models.VersionRepoOverride, error) {
	rows := []models.VersionRepoOverride{}
	if _, err := models.ResolveProductVersion(db, pid, vid, false); err != nil {
		return nil, err
	}
	err := db.Where("product_id=? AND version_id=?", pid, vid).Order("platform_repo_id").Find(&rows).Error
	return rows, err
}

// EffectiveOverrides 预览与保存共用相同的树校验，只处理本次明列的变更。
func EffectiveOverrides(tree models.ProductRepositories, pid, vid uint, saved []models.VersionRepoOverride, changes []OverrideChange) (map[uint64]models.VersionRepoOverride, error) {
	out := make(map[uint64]models.VersionRepoOverride)
	for _, row := range saved {
		out[row.PlatformRepoID] = row
	}
	seen := make(map[uint64]bool)
	for _, item := range changes {
		id := item.PlatformRepoID
		if id == 0 || seen[id] || item.Inherit == (item.Enabled != nil) {
			return nil, models.ErrInvalidVersion
		}
		seen[id] = true
		if _, ok := tree[id]; !ok {
			return nil, gorm.ErrRecordNotFound
		}
		enabled := item.Enabled != nil && *item.Enabled
		if enabled {
			if (item.RefType != models.RefBranch && item.RefType != models.RefTag) || !ValidRef(item.BranchOrTag) {
				return nil, models.ErrInvalidVersion
			}
		} else if item.RefType != "" || item.BranchOrTag != "" {
			return nil, models.ErrInvalidVersion
		}
		if item.Inherit {
			delete(out, id)
			continue
		}
		out[id] = models.VersionRepoOverride{ProductID: pid, VersionID: vid, PlatformRepoID: id, Enabled: enabled, RefType: item.RefType, BranchOrTag: item.BranchOrTag}
	}
	return out, nil
}

func SaveOverrides(db *gorm.DB, pid, vid uint, changes []OverrideChange) (before, after []models.VersionRepoOverride, err error) {
	if len(changes) == 0 {
		return nil, nil, models.ErrInvalidVersion
	}
	ready, err := models.PoolWritesReady(db)
	if err != nil {
		return nil, nil, err
	}
	if !ready {
		return nil, nil, models.ErrVersionConflict
	}
	err = models.WithProductLock(db, pid, func(tx *gorm.DB) error {
		if _, e := models.ResolveProductVersion(tx, pid, vid, true); e != nil {
			return e
		}
		tree, e := models.LoadProductRepositories(tx, pid)
		if e != nil {
			return e
		}
		before, e = ListOverrides(tx, pid, vid)
		if e != nil {
			return e
		}
		effective, e := EffectiveOverrides(tree, pid, vid, before, changes)
		if e != nil {
			return e
		}
		for _, item := range changes {
			if item.Inherit {
				if e := tx.Where("product_id=? AND version_id=? AND platform_repo_id=?", pid, vid, item.PlatformRepoID).Delete(&models.VersionRepoOverride{}).Error; e != nil {
					return e
				}
				continue
			}
			row := effective[item.PlatformRepoID]
			if e := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "version_id"}, {Name: "platform_repo_id"}}, DoUpdates: clause.AssignmentColumns([]string{"enabled", "ref_type", "branch_or_tag", "updated_at"})}).Create(&row).Error; e != nil {
				return e
			}
		}
		if e := tx.Model(&models.ProductVersion{}).Where("id=? AND product_id=?", vid, pid).Update("config_revision", gorm.Expr("config_revision+1")).Error; e != nil {
			return e
		}
		after, e = ListOverrides(tx, pid, vid)
		return e
	})
	return
}
