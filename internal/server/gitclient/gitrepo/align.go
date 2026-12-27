package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"code-common/backend/gitsync"
	"code-contract/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func equalUintPtr(a, b *uint) bool {
	if a == nil || *a == 0 {
		return b == nil || *b == 0
	}
	if b == nil || *b == 0 {
		return false
	}
	return *a == *b
}

// AlignPlatformRepositories 供定时任务遍历所有产品。手动入口只对齐可信产品。
func AlignPlatformRepositories(ctx context.Context, db *gorm.DB) (created, updated, deactivated int, err error) {
	if db == nil {
		return 0, 0, 0, errors.New("db 不能为空")
	}
	var products []uint
	if err = db.WithContext(ctx).Model(&models.PlatformArchElement{}).Where("type = ?", models.ArchElemTypeProduct).Order("id").Pluck("id", &products).Error; err != nil {
		return
	}
	for _, productID := range products {
		c, u, d, e := AlignProductRepositories(ctx, db, productID)
		if e != nil {
			return created, updated, deactivated, e
		}
		created += c
		updated += u
		deactivated += d
	}
	return
}

// AlignProductRepositories 按产品和平台仓 ID 对齐。完整读取后才可停用差集。
func AlignProductRepositories(ctx context.Context, db *gorm.DB, productID uint) (created, updated, deactivated int, err error) {
	if productID == 0 {
		return 0, 0, 0, gorm.ErrRecordNotFound
	}
	if models.PoolID(db) == 0 {
		v, e := models.ResolveProductVersion(db.WithContext(ctx), productID, 0, true)
		if e != nil {
			return 0, 0, 0, e
		}
		err = models.WithPool(db.WithContext(ctx), productID, v.ID, func(tx *gorm.DB) error {
			var innerErr error
			created, updated, deactivated, innerErr = AlignProductRepositories(ctx, tx, productID)
			return innerErr
		})
		return created, updated, deactivated, err
	}
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		domain, key := int32(0x41524131), int32(productID)
		if vid := models.PoolID(db); vid != 0 {
			domain, key = 0x41524132, int32(vid)
		}
		if e := tx.Exec("SELECT pg_advisory_xact_lock(?, ?)", domain, key).Error; e != nil {
			return e
		}
		scope, e := models.LoadProductRepositories(tx, productID)
		if e != nil {
			return e
		}
		var rows []models.GitRepo
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("product_id = ? AND platform_repo_id <> ?", productID, models.SystemSharedBasePlatformRepoID).Order("id").Find(&rows).Error; e != nil {
			return e
		}
		existing := make(map[uint64]models.GitRepo, len(rows))
		names := make(map[string]bool, len(rows))
		for _, r := range rows {
			names[r.Name] = true
			existing[r.PlatformRepoID] = r
			if _, ok := scope[r.PlatformRepoID]; ok {
				continue
			}
			if !r.SyncEnabled && r.ProtoStatus == models.GitRepoProtoStatusExcluded && r.SubsystemElementID == nil && r.LastCollectedCommit == "" {
				continue
			}
			if e := tx.Model(&r).Updates(map[string]any{
				"sync_enabled": false, "resume_on_rebind": r.SyncEnabled || r.ResumeOnRebind,
				"proto_status": models.GitRepoProtoStatusExcluded, "subsystem_element_id": nil,
				"last_collected_commit": "",
			}).Error; e != nil {
				return e
			}
			deactivated++
		}
		for _, id := range scope.IDs(0) {
			p := scope[id]
			url := strings.TrimSpace(p.URL)
			if url == "" {
				url = strings.TrimSpace(p.HTTPURL)
			}
			branch := gitsync.ResolveBranchDefault(p.Branch)
			sub := p.UniqueSubsystem()
			slug := NormalizeSlug(p.ServiceGroup, nil, "sub:"+p.ServiceGroup, true)
			if sub == nil {
				slug = fmt.Sprintf("shared-repo-%d", id)
			} else if p.ServiceGroup == "" {
				slug = NormalizeSlug(p.Bindings[0].SubsystemCode, nil, fmt.Sprintf("sub:%d", *sub), true)
			}
			r, ok := existing[id]
			if !ok {
				name := strings.TrimSpace(p.Name)
				if name == "" {
					name = fmt.Sprintf("repo-%d", id)
				}
				if names[name] {
					name = fmt.Sprintf("%s-%d", name, id)
				}
				for n := 1; names[name]; n++ {
					name = fmt.Sprintf("plat-repo-%d-%d", id, n)
				}
				names[name] = true
				r = models.GitRepo{ProductID: &productID, SubsystemElementID: sub, PlatformRepoID: id,
					Name: name, RepoURL: url, DefaultBranch: branch, SubsystemSlug: slug,
					SyncEnabled: true, SourceMode: models.GitSourceModePlatformShared,
					SyncStrategy: models.GitSyncStrategyLocalCacheOnly, ProtoStatus: models.GitRepoProtoStatusPending}
				if e := tx.Create(&r).Error; e != nil {
					return e
				}
				created++
				continue
			}
			changes := make(map[string]any)
			if models.PoolID(db) == 0 && (r.RepoURL != url || r.DefaultBranch != branch) {
				changes["last_sync_commit"] = ""
				changes["resolved_branch"] = ""
			}
			if r.RepoURL != url {
				changes["repo_url"] = url
			}
			if r.DefaultBranch != branch {
				changes["default_branch"] = branch
			}
			if r.SubsystemSlug != slug {
				changes["subsystem_slug"] = slug
			}
			if !equalUintPtr(r.SubsystemElementID, sub) {
				changes["subsystem_element_id"] = sub
			}
			if r.ResumeOnRebind {
				changes["sync_enabled"] = true
				changes["resume_on_rebind"] = false
			}
			if len(changes) == 0 {
				continue
			}
			changes["last_collected_commit"] = ""
			if r.SyncEnabled || r.ResumeOnRebind {
				changes["proto_status"] = models.GitRepoProtoStatusPending
			}
			if e := tx.Model(&r).Updates(changes).Error; e != nil {
				return e
			}
			updated++
		}
		return nil
	})
	if err != nil {
		return 0, 0, 0, err
	}
	return
}

// SyncExistingRepoOwnershipFromPlatform 与手动同步共用对齐规则，不跨产品转移记录。
func SyncExistingRepoOwnershipFromPlatform(ctx context.Context, db *gorm.DB, productID uint) (int, error) {
	c, u, d, err := AlignProductRepositories(ctx, db, productID)
	return c + u + d, err
}
