package testutil

import (
	"testing"
	"time"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/models"

	"gorm.io/gorm"
)

const contractSchemaTemplateKey = "contract_full_schema_v2"

// SetupContractDB 创建并初始化物理隔离测试库（启用 testdb.RunMain 时自动复用进程级模板库）。
func SetupContractDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.SetupIsolatedDBWithInit(t, config.ServiceName, contractSchemaTemplateKey, func(tplDB *gorm.DB) error {
		return models.SetupWithDB(tplDB)
	})
	models.DB = db
	return db
}

// BindPlatformRepos 在隔离库建立真实树绑定，平台仓的旧子系统字段不参与选仓。
func BindPlatformRepos(t *testing.T, db *gorm.DB, repos ...models.Repository) uint {
	t.Helper()
	tree, err := models.SeedTestProductTree(db, "SYNC", nil)
	if err != nil {
		t.Fatal(err)
	}
	nodes := make([]models.PlatformArchElement, 0, len(repos))
	for _, repo := range repos {
		nodes = append(nodes, models.PlatformArchElement{
			Identifier: repo.Name, NameCn: repo.Name, NameEn: repo.Name, Type: models.ArchElemTypeModule,
			ParentID: &tree.Group.ID, RepoID: &repo.ID,
		})
	}
	if err := db.CreateInBatches(&nodes, 100).Error; err != nil {
		t.Fatal(err)
	}
	return tree.Product.ID
}

// BindGovernanceRepo 给预先构造的治理仓补齐平台记录和指定节点的绑定。
func BindGovernanceRepo(t *testing.T, db *gorm.DB, repo models.GitRepo, elementID uint) {
	t.Helper()
	platform := models.Repository{ID: uint(repo.PlatformRepoID), Name: repo.Name, URL: repo.RepoURL,
		ServiceGroup: repo.SubsystemSlug, Branch: repo.DefaultBranch, IsActive: true}
	if err := db.Create(&platform).Error; err != nil {
		t.Fatal(err)
	}
	if elementID != 0 {
		if err := db.Model(&models.PlatformArchElement{}).Where("id = ?", elementID).Update("repo_id", platform.ID).Error; err != nil {
			t.Fatal(err)
		}
	}
}

// EnsureDefaultVersion 解析或初始化指定产品的默认版本，确保池内写操作携带有效 version_id。
func EnsureDefaultVersion(t *testing.T, db *gorm.DB, pid uint) models.ProductVersion {
	t.Helper()
	v, err := models.ResolveProductVersion(db, pid, 0, true)
	if err != nil {
		t.Fatalf("EnsureDefaultVersion(%d) 失败: %v", pid, err)
	}
	return v
}

// PublishDefaultVersion 解析默认版本并标记为已发布状态，供重放/门禁/解码等测试使用。
func PublishDefaultVersion(t *testing.T, db *gorm.DB, pid uint, fingerprint string) models.ProductVersion {
	t.Helper()
	v := EnsureDefaultVersion(t, db, pid)
	if fingerprint == "" {
		fingerprint = "test-fp"
	}
	now := time.Now().UTC()
	if err := db.Model(&v).Updates(map[string]any{
		"active_fingerprint": fingerprint,
		"published_at":       &now,
	}).Error; err != nil {
		t.Fatalf("PublishDefaultVersion(%d) 失败: %v", pid, err)
	}
	v.ActiveFingerprint = fingerprint
	v.PublishedAt = &now
	return v
}

// SeedDefaultPool 创建标准测试产品架构树并立即初始化其默认版本。
func SeedDefaultPool(t *testing.T, db *gorm.DB, code string) (models.TestProductTreeFixtures, models.ProductVersion) {
	t.Helper()
	tree, err := models.SeedTestProductTree(db, code, nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree(%s) 失败: %v", code, err)
	}
	return tree, EnsureDefaultVersion(t, db, tree.Product.ID)
}
