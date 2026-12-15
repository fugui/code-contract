package models

import (
	"sort"

	"gorm.io/gorm"
)

// RepoBinding 保留仓在当前产品树上的每个挂载点。子系统来自祖先链。
type RepoBinding struct {
	ID            uint
	Type          string
	Identifier    string
	RepoID        uint64
	Subdirectory  string
	SubsystemID   uint
	SubsystemCode string
}

type ProductRepository struct {
	Repository
	Bindings []RepoBinding
}

// UniqueSubsystem 仅在所有绑定都有相同的子系统时返回仓级归属。
func (r ProductRepository) UniqueSubsystem() *uint {
	var id uint
	for _, b := range r.Bindings {
		if b.SubsystemID == 0 || (id != 0 && b.SubsystemID != id) {
			return nil
		}
		id = b.SubsystemID
	}
	if id == 0 {
		return nil
	}
	return &id
}

type ProductRepositories map[uint64]ProductRepository

// IDs 返回去重后的平台 ID。指定子系统时取全部挂载点的并集。
func (repos ProductRepositories) IDs(subsystemID uint) []uint64 {
	ids := make([]uint64, 0, len(repos))
	for id, r := range repos {
		for _, b := range r.Bindings {
			if subsystemID == 0 || b.SubsystemID == subsystemID {
				ids = append(ids, id)
				break
			}
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// LoadProductRepositories 完整读取产品子树后再选活跃仓。空树、根不存在与查询失败分别处理。
func LoadProductRepositories(db *gorm.DB, productID uint) (ProductRepositories, error) {
	out := make(ProductRepositories)
	if productID == 0 {
		return out, nil
	}
	var bindings []RepoBinding
	err := db.Raw(`
WITH RECURSIVE tree AS (
 SELECT id, type, identifier, repo_id, subdirectory, 0::bigint AS subsystem_id, ''::text AS subsystem_code
 FROM architecture_elements WHERE id = ? AND type = 'product'
 UNION ALL
 SELECT e.id, e.type, e.identifier, e.repo_id, e.subdirectory,
        CASE WHEN e.type = 'subsystem' THEN e.id ELSE t.subsystem_id END,
        CASE WHEN e.type = 'subsystem' THEN e.identifier::text ELSE t.subsystem_code END
 FROM architecture_elements e JOIN tree t ON e.parent_id = t.id
 WHERE e.type IN ('subsystem','group','module')
)
SELECT * FROM tree WHERE type = 'product' OR repo_id IS NOT NULL ORDER BY id`, productID).Scan(&bindings).Error
	if err != nil {
		return nil, err
	}
	if len(bindings) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	byRepo := make(map[uint64][]RepoBinding)
	for _, b := range bindings {
		if b.Type != ArchElemTypeProduct && b.RepoID > 0 && b.RepoID != SystemSharedBasePlatformRepoID {
			byRepo[b.RepoID] = append(byRepo[b.RepoID], b)
		}
	}
	if len(byRepo) == 0 {
		return out, nil
	}
	ids := make([]uint64, 0, len(byRepo))
	for id := range byRepo {
		ids = append(ids, id)
	}
	var rows []Repository
	if err := db.Where("id IN ? AND is_active", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[uint64(r.ID)] = ProductRepository{Repository: r, Bindings: byRepo[uint64(r.ID)]}
	}
	return out, nil
}
