package normalize

import (
	"context"

	"code-contract/models"

	"gorm.io/gorm"
)

// LoadCollectionScope 在树的活跃仓范围内应用 R0 与版本覆写，不改动人工同步开关。
func LoadCollectionScope(ctx context.Context, db *gorm.DB, productID uint) (models.ProductRepositories, error) {
	snap, err := LoadActiveGovernanceConfigForProduct(ctx, db, productID)
	if err != nil {
		return nil, err
	}
	repos, err := models.LoadProductRepositories(db.WithContext(ctx), productID)
	if err != nil {
		return nil, err
	}
	if vid := models.PoolID(db); vid != 0 {
		var excluded []uint64
		if err := db.WithContext(ctx).Model(&models.VersionRepoOverride{}).Where("product_id=? AND version_id=? AND NOT enabled", productID, vid).Pluck("platform_repo_id", &excluded).Error; err != nil {
			return nil, err
		}
		for _, id := range excluded {
			delete(repos, id)
		}
	}
	for id, r := range repos {
		if ShouldExcludeRepoByR0(r.ServiceGroup, r.Name, snap.Doc.Global) {
			delete(repos, id)
		}
	}
	return repos, nil
}

// FilterPoolRepos 只修改本次输入副本，保留被排除仓的路径，避免 R4 再扫描其工作树。
func FilterPoolRepos(ctx context.Context, db *gorm.DB, productID uint, repos []models.GitRepo) error {
	if productID == 0 {
		return nil
	}
	scope, err := LoadCollectionScope(ctx, db, productID)
	if err != nil {
		return err
	}
	for i, r := range repos {
		if _, ok := scope[r.PlatformRepoID]; !ok && r.PlatformRepoID != models.SystemSharedBasePlatformRepoID {
			repos[i].SyncEnabled = false
		}
	}
	return nil
}
