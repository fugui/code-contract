package models_test

import (
	"errors"
	"sync"
	"testing"

	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/gorm"
)

func TestProductVersions_ConcurrentDefault(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, err := models.SeedTestProductTree(db, "POOL", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := tree.Product.ID
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Go(func() {
			v, e := models.ResolveProductVersion(db, pid, 0, false)
			if e != nil || !v.IsDefault || v.ID == 0 || v.Status != "ACTIVE" {
				t.Errorf("并发初始化 %+v %v", v, e)
			}
		})
	}
	wg.Wait()
	var n int64
	if err := db.Model(&models.ProductVersion{}).Where("product_id=?", pid).Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("重复默认版本 %d %v", n, err)
	}
	if _, e := models.ResolveProductVersion(db, 0, 0, false); !errors.Is(e, gorm.ErrRecordNotFound) {
		t.Fatalf("不能使用无归属池 %v", e)
	}
}

func TestProductVersions_PoolConstraintsAndIdempotentSetup(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, err := models.SeedTestProductTree(db, "POOL_CFG", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := tree.Product.ID
	save := func(row any) {
		t.Helper()
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	pool, err := models.ResolveProductVersion(db, pid, 0, false)
	if err != nil || pool.TargetBranch != "main" {
		t.Fatalf("默认池 %+v %v", pool, err)
	}
	repo := models.GitRepo{ProductID: &pid, VersionID: pool.ID, PlatformRepoID: 900, Name: "main-repo", DefaultBranch: "main"}
	save(&repo)
	b := models.GitProtoBundle{ProductID: pid, VersionID: pool.ID, GitRepoID: repo.ID, BundleName: "core", TargetSchemaName: "demo"}
	save(&b)
	other := models.ProductVersion{ProductID: pid, VersionCode: "NEXT", Name: "另一池", TargetBranch: "main"}
	save(&other)
	if err := db.Create(&models.GitProtoBundle{ProductID: pid, VersionID: other.ID, GitRepoID: repo.ID, BundleName: "bad", TargetSchemaName: "bad"}).Error; err == nil {
		t.Error("跨版本 Bundle 关联必须被拒绝")
	}
	if err := db.Create(&models.ProtoImportOwner{ProductID: pid, VersionID: other.ID, OwnerGitRepoID: repo.ID, OwnerBundleID: b.ID, LogicalPath: "bad.proto"}).Error; err == nil {
		t.Error("跨版本导入裁决必须被拒绝")
	}
	if err := db.Create(&models.GitRepo{ProductID: &pid, VersionID: other.ID + 9999, PlatformRepoID: 2233, Name: "bad-version"}).Error; err == nil {
		t.Error("无效版本 ID 不应写入")
	}
	if err := db.Exec("DROP INDEX IF EXISTS uk_contract_git_repo_platform").Error; err == nil {
		t.Fatal("旧启动程序不得重建全局唯一键")
	}
	if err := db.Create(&models.GitRepo{ProductID: &pid, Name: "legacy", PlatformRepoID: 1100}).Error; err == nil {
		t.Fatal("禁止写入缺少版本 ID 的产品仓")
	}
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("二次幂等 SetupWithDB 失败: %v", err)
	}
}
