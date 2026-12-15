package models_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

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

func TestProductVersions_UpgradeAndRecovery(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, err := models.SeedTestProductTree(db, "OLD", nil)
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
	var repo models.GitRepo
	for i, branch := range []string{"release/1", "main", "main"} {
		r := models.GitRepo{ProductID: &pid, PlatformRepoID: uint64(900 + i), Name: fmt.Sprintf("legacy-%d", i), DefaultBranch: "main", ResolvedBranch: branch, LastSyncCommit: "commit-a"}
		save(&r)
		sub := models.PlatformArchElement{Identifier: r.Name, Type: "subsystem", ParentID: &pid}
		save(&sub)
		testutil.BindGovernanceRepo(t, db, r, sub.ID)
		if i == 0 {
			repo = r
		}
	}
	save(&models.GitRepo{PlatformRepoID: 1001, Name: "orphan"})
	b := models.GitProtoBundle{ProductID: pid, GitRepoID: repo.ID, BundleName: "old", TargetSchemaName: "demo"}
	save(&b)
	s := models.ProtoSchema{ProductID: pid, Name: "demo", Version: 2, IsActive: true, GitRepoID: &repo.ID, SourceBundleID: &b.ID, SourceCommitSHA: "commit-a", DescriptorBytes: []byte("active"), FileSize: 6, FileSHA256: "96879611650f80a81392a52e0db9b0237669087c4518e1c130e541a505e0eeef"}
	save(&s)
	pending := s
	pending.ID = 0
	pending.Version = 3
	pending.IsActive = false
	pending.SourceCommitSHA = "commit-b"
	save(&pending)
	save(&models.ProtoOperation{ProductID: pid, SchemaID: s.ID, IsActive: true, ServiceName: "Demo", Operation: "Get"})
	f := models.ProtoFile{GitRepoID: repo.ID, BundleID: b.ID, FilePath: "x.proto", TargetSchemaName: s.Name}
	save(&f)
	v := models.ProtoFileVersion{ProtoFileID: f.ID, Version: 1, ContentText: "a", ContentSHA256: "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb", CommitSHA: "commit-a", SchemaID: &s.ID, CommittedAt: time.Now()}
	save(&v)
	newer := v
	newer.ID = 0
	newer.Version = 2
	newer.ContentText = "b"
	newer.CommitSHA = "commit-b"
	newer.SchemaID = &pending.ID
	save(&newer)
	if err := db.Model(&f).Updates(map[string]any{"latest_version_id": newer.ID, "latest_version_num": 2}).Error; err != nil {
		t.Fatal(err)
	}
	report, err := models.InspectContractPools(db)
	if err != nil || report.Unassigned != 1 || report.InactiveSchemas != 1 || report.ObsoleteContents != 1 || len(report.Active) != 1 || report.Active[0].ID != s.ID || report.Active[0].Operations != 1 || len(report.Branches) != 3 {
		t.Fatalf("预检 %+v %v", report, err)
	}
	job := models.ProtoSyncJob{ProductID: pid, Status: "RUNNING", Scope: "ALL", CachePolicy: "CACHE_ONLY"}
	save(&job)
	verify := func(tx *gorm.DB, pool models.ProductVersion) error { return nil }
	if err := models.UpgradeContractPools(db, verify); !errors.Is(err, models.ErrPoolBusy) {
		t.Fatalf("未排空应阻断 %v", err)
	}
	if err := db.Delete(&job).Error; err != nil {
		t.Fatal(err)
	}
	interrupted := errors.New("试加载失败")
	if err := models.UpgradeContractPools(db, func(tx *gorm.DB, pool models.ProductVersion) error { return interrupted }); !errors.Is(err, interrupted) {
		t.Fatalf("应回滚 %v", err)
	}
	if err := db.First(&pending, pending.ID).Error; err != nil {
		t.Fatal("回滚后应保留完整原数据")
	}
	if err := db.Model(&v).Update("schema_id", nil).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&v).Update("commit_sha", "unknown").Error; err != nil {
		t.Fatal(err)
	}
	if err := models.UpgradeContractPools(db, verify); !errors.Is(err, models.ErrUnknownSource) {
		t.Fatalf("来源不明不能晋升 %v", err)
	}
	if err := db.Model(&v).Updates(map[string]any{"schema_id": s.ID, "commit_sha": "commit-a"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := models.UpgradeContractPools(db, func(tx *gorm.DB, pool models.ProductVersion) error {
		return tx.Model(&models.ProtoOperation{}).Where("schema_id=?", s.ID).Update("is_active", false).Error
	}); !errors.Is(err, models.ErrUnknownSource) {
		t.Fatalf("试加载后与预检数量不同，应回滚 %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := models.UpgradeContractPools(db, verify); err != nil {
			t.Fatal(err)
		}
		pool, err := models.ResolveProductVersion(db, pid, 0, false)
		if err != nil || pool.TargetBranch != "main" || pool.PublishedAt == nil || pool.ActiveFingerprint == "" {
			t.Fatalf("迁移后默认池 %+v %v", pool, err)
		}
		var overrides []models.VersionRepoOverride
		if err := db.Where("version_id=?", pool.ID).Find(&overrides).Error; err != nil || len(overrides) != 1 || overrides[0].PlatformRepoID != repo.PlatformRepoID || overrides[0].BranchOrTag != "release/1" {
			t.Fatalf("异构分支丢失 %+v %v", overrides, err)
		}
		var live []models.ProtoSchema
		if err := db.Where("product_id=?", pid).Find(&live).Error; err != nil || len(live) != 1 || live[0].ID != s.ID || live[0].VersionID != pool.ID {
			t.Fatalf("只能迁移生效描述集 %+v %v", live, err)
		}
		var content []models.ProtoFileVersion
		if err := db.Find(&content).Error; err != nil || len(content) != 1 || content[0].ID != v.ID {
			t.Fatalf("迁移了错误文件 %+v %v", content, err)
		}
		if err := db.First(&f, f.ID).Error; err != nil || f.LatestVersionID == nil || *f.LatestVersionID != v.ID || f.LatestVersionNum != 1 {
			t.Fatalf("文件指针错误 %+v %v", f, err)
		}
		if i == 0 {
			if err := models.SetupWithDB(db); err != nil {
				t.Fatalf("重启 %v", err)
			}
		}
	}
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
		t.Fatal("切换后禁止旧写入")
	}
}
