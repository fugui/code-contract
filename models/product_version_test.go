package models_test

import (
	"errors"
	"slices"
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
	if err != nil || pool.TargetBranch != "" || len(pool.FallbackBranches) != 0 || !pool.UsesRepoDefaultBranch() {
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
	if err := db.Create(&models.GitRepo{Name: "unassigned", PlatformRepoID: 1101}).Error; err == nil {
		t.Error("禁止写入同时缺少产品和版本的仓库")
	}
	if err := db.Exec("ALTER TABLE contract_proto_import_owners DROP CONSTRAINT fk_contract_owner_bundle_pool").Error; err != nil {
		t.Fatal(err)
	}
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("二次幂等 SetupWithDB 失败: %v", err)
	}
	if !db.Migrator().HasConstraint(&models.ProtoImportOwner{}, "fk_contract_owner_bundle_pool") {
		t.Fatal("重启未修复单独缺失的同池外键")
	}
}

func TestProductVersions_MigrationRollbackPreservesViews(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, v := testutil.SeedDefaultPool(t, db, "POOL_ROLLBACK")
	pid := tree.Product.ID
	if err := db.Exec("ALTER TABLE contract_git_repos DROP CONSTRAINT chk_pool_git_repos, DROP CONSTRAINT fk_pool_git_repos").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.GitRepo{ProductID: &pid, Name: "old", PlatformRepoID: 112}).Error; err != nil {
		t.Fatal(err)
	}
	if err := models.SetupWithDB(db); err == nil {
		t.Fatal("正常启动应拒绝无版本的旧记录")
	}
	// WithPool 会检查全部视图，并且不应读到无版本记录。
	if err := models.WithPool(db, pid, v.ID, func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&models.GitRepo{}).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return errors.New("无版本记录进入了隔离视图")
		}
		return nil
	}); err != nil {
		t.Fatalf("迁移失败后原有隔离视图不可用 %v", err)
	}
}

func TestProductVersion_ResolveBranchChain(t *testing.T) {
	for _, def := range []models.ProductVersion{
		{TargetBranch: "", FallbackBranches: nil},
		{TargetBranch: "", FallbackBranches: []string{"master", "main"}},
	} {
		if !def.UsesRepoDefaultBranch() {
			t.Fatal("空目标分支应视为跟随平台仓默认分支")
		}
		for _, tc := range []struct {
			repoBranch    string
			wantTarget    string
			wantFallbacks []string
		}{
			{repoBranch: "develop", wantTarget: "develop", wantFallbacks: []string{"master", "main"}},
			{repoBranch: "master", wantTarget: "master", wantFallbacks: []string{"main"}},
			{repoBranch: "main", wantTarget: "main", wantFallbacks: []string{"master"}},
			{repoBranch: "  ", wantTarget: "", wantFallbacks: []string{"master", "main"}},
		} {
			target, fallbacks := def.ResolveBranchChain(tc.repoBranch)
			if target != tc.wantTarget || !slices.Equal(fallbacks, tc.wantFallbacks) {
				t.Fatalf("fb=%v repo=%q target=%q fallbacks=%v want=(%q, %v)", def.FallbackBranches, tc.repoBranch, target, fallbacks, tc.wantTarget, tc.wantFallbacks)
			}
		}
	}
	for _, tc := range []struct {
		name          string
		ver           models.ProductVersion
		repoBranch    string
		wantTarget    string
		wantFallbacks []string
	}{
		{
			name:          "指定分支无回退",
			ver:           models.ProductVersion{TargetBranch: "feature/x"},
			repoBranch:    "develop",
			wantTarget:    "feature/x",
			wantFallbacks: []string{"develop", "master", "main"},
		},
		{
			name:          "指定分支与用户回退",
			ver:           models.ProductVersion{TargetBranch: "feature/x", FallbackBranches: []string{"release/2"}},
			repoBranch:    "develop",
			wantTarget:    "feature/x",
			wantFallbacks: []string{"release/2", "develop", "master", "main"},
		},
		{
			name:          "用户回退包含 main 去重",
			ver:           models.ProductVersion{TargetBranch: "feature/x", FallbackBranches: []string{"main"}},
			repoBranch:    "develop",
			wantTarget:    "feature/x",
			wantFallbacks: []string{"main", "develop", "master"},
		},
		{
			name:          "平台仓默认分支为 main 去重",
			ver:           models.ProductVersion{TargetBranch: "feature/x"},
			repoBranch:    "main",
			wantTarget:    "feature/x",
			wantFallbacks: []string{"main", "master"},
		},
		{
			name:          "平台仓默认分支为空",
			ver:           models.ProductVersion{TargetBranch: "feature/x"},
			repoBranch:    "",
			wantTarget:    "feature/x",
			wantFallbacks: []string{"master", "main"},
		},
		{
			name:          "用户回退含重复项和空格",
			ver:           models.ProductVersion{TargetBranch: "feature/x", FallbackBranches: []string{"feature/x", "master", "main", "master", ""}},
			repoBranch:    "develop",
			wantTarget:    "feature/x",
			wantFallbacks: []string{"master", "main", "develop"},
		},
	} {
		if tc.ver.UsesRepoDefaultBranch() {
			t.Fatalf("%s: 固定目标分支不应视为跟随仓默认分支", tc.name)
		}
		target, fallbacks := tc.ver.ResolveBranchChain(tc.repoBranch)
		if target != tc.wantTarget || !slices.Equal(fallbacks, tc.wantFallbacks) {
			t.Fatalf("%s: target=%q fallbacks=%v want=(%q, %v)", tc.name, target, fallbacks, tc.wantTarget, tc.wantFallbacks)
		}
	}
}
