package models_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/gorm"
)

func TestPoolScope_SameNamesRawSQLAndRollback(t *testing.T) {
	db := testutil.SetupContractDB(t)
	a, err := models.SeedTestProductTree(db, "SCOPED", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := a.Product.ID
	base, err := models.ResolveProductVersion(db, pid, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	dev := models.ProductVersion{ProductID: pid, VersionCode: "DEV", Name: "开发", TargetBranch: "dev"}
	if err := db.Create(&dev).Error; err != nil {
		t.Fatal(err)
	}
	for _, v := range []models.ProductVersion{base, dev} {
		err := models.WithPool(db, pid, v.ID, func(tx *gorm.DB) error {
			if models.PoolID(tx) != v.ID {
				return errors.New("事务未传递版本")
			}
			r := models.GitRepo{ProductID: &pid, Name: "api", PlatformRepoID: 4}
			if err := tx.Create(&r).Error; err != nil {
				return err
			}
			b := models.GitProtoBundle{ProductID: pid, GitRepoID: r.ID, BundleName: "default", TargetSchemaName: "api"}
			if err := tx.Create(&b).Error; err != nil {
				return err
			}
			s := models.ProtoSchema{ProductID: pid, Name: "api", Version: 1, IsActive: true, GitRepoID: &r.ID, SourceBundleID: &b.ID, FileSize: 2, DescriptorBytes: []byte("ok")}
			if err := tx.Create(&s).Error; err != nil {
				return err
			}
			f := models.ProtoFile{GitRepoID: r.ID, BundleID: b.ID, FilePath: "api.proto", TargetSchemaName: s.Name}
			if err := tx.Create(&f).Error; err != nil {
				return err
			}
			fv := models.ProtoFileVersion{ProtoFileID: f.ID, Version: 1, ContentText: v.VersionCode, SchemaID: &s.ID, CommittedAt: time.Now()}
			if err := tx.Create(&fv).Error; err != nil {
				return err
			}
			for _, row := range []any{&models.ProtoOperation{ProductID: pid, SchemaID: s.ID, IsActive: true, ServiceName: "Hello", Operation: "Say"}, &models.ProtoImportOwner{ProductID: pid, OwnerGitRepoID: r.ID, OwnerBundleID: b.ID, LogicalPath: "api.proto"}, &models.ProtoGovernanceConfig{ProductID: pid, IsActive: true, ConfigJSON: []byte("{}")}} {
				if err := tx.Create(row).Error; err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range []models.ProductVersion{base, dev} {
		if err := models.WithPool(db, pid, v.ID, func(tx *gorm.DB) error {
			var rows []string
			if err := tx.Raw(`SELECT content_text FROM contract_proto_file_versions fv JOIN contract_proto_files f ON f.id=fv.proto_file_id JOIN contract_git_repos r ON r.id=f.git_repo_id`).Scan(&rows).Error; err != nil {
				return err
			}
			if len(rows) != 1 || rows[0] != v.VersionCode {
				return fmt.Errorf("原生查询跨池 %v", rows)
			}
			var ops []models.ProtoOperation
			if err := tx.Preload("Schema").Find(&ops).Error; err != nil {
				return err
			}
			if len(ops) != 1 || ops[0].Schema == nil || ops[0].Schema.VersionID != v.ID {
				return fmt.Errorf("关联加载跨池 %v", ops)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := models.WithPool(db, pid, dev.ID, func(tx *gorm.DB) error {
		return tx.Exec("UPDATE contract_git_repos SET version_id=? WHERE name='api'", base.ID).Error
	}); err == nil {
		t.Fatal("拒绝跨池写入")
	}
	if err := models.WithPool(db, pid+1, dev.ID, func(*gorm.DB) error { return nil }); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal(err)
	}
	var fv models.ProtoFileVersion
	if err := db.First(&fv).Error; err != nil {
		t.Fatal(err)
	}
	fv.ID = 0
	fv.Version++
	if err := db.Create(&fv).Error; err == nil {
		t.Fatal("允许同一文件保留多份正文")
	}
	var n int64
	if err := db.Model(&models.GitRepo{}).Count(&n).Error; err != nil || n != 2 {
		t.Fatal("连接未释放范围", n, err)
	}
	if err := models.SetupWithDB(db); err != nil {
		t.Fatal("重启结构迁移", err)
	}
	if err := db.Exec("DROP VIEW contract_pool.contract_proto_operations").Error; err != nil {
		t.Fatal(err)
	}
	if err := models.WithPool(db, pid, dev.ID, func(*gorm.DB) error { return nil }); err == nil {
		t.Fatal("缺少视图时禁止回落全局表")
	}
}

func TestWithPoolSnapshot_DoesNotBlockOnForUpdate(t *testing.T) {
	db := testutil.SetupContractDB(t)
	a, err := models.SeedTestProductTree(db, "SNAP_LOCK", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := a.Product.ID
	base, err := models.ResolveProductVersion(db, pid, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := models.WithPool(db, pid, base.ID, func(tx *gorm.DB) error {
		return tx.Create(&models.ProtoSchema{
			ProductID:       pid,
			Name:            "snap-api",
			Version:         1,
			IsActive:        true,
			FileSize:        2,
			DescriptorBytes: []byte("ok"),
		}).Error
	}); err != nil {
		t.Fatal(err)
	}

	lockedReady := make(chan struct{})
	releaseLock := make(chan struct{})
	writerErr := make(chan error, 1)

	go func() {
		writerErr <- db.Transaction(func(tx *gorm.DB) error {
			var locked models.ProductVersion
			if err := tx.Raw("SELECT id,status,is_default FROM contract_product_versions WHERE id=? AND product_id=? FOR UPDATE", base.ID, pid).Scan(&locked).Error; err != nil {
				close(lockedReady)
				return err
			}
			close(lockedReady)
			<-releaseLock
			return nil
		})
	}()

	<-lockedReady
	snapshotDone := make(chan error, 1)
	go func() {
		snapshotDone <- models.WithPoolSnapshot(db, pid, base.ID, func(tx *gorm.DB) error {
			var snapshot models.ProductVersion
			if err := tx.Raw("SELECT id,product_id,active_fingerprint,published_at FROM contract_product_versions WHERE id=? AND product_id=?", base.ID, pid).Take(&snapshot).Error; err != nil {
				return err
			}
			var count int64
			if err := tx.Model(&models.ProtoSchema{}).Count(&count).Error; err != nil {
				return err
			}
			if count != 1 {
				return fmt.Errorf("期望读取到 1 条 Schema，实际 %d", count)
			}
			return nil
		})
	}()

	select {
	case err := <-snapshotDone:
		close(releaseLock)
		if err != nil {
			t.Fatalf("WithPoolSnapshot 失败: %v", err)
		}
	case <-time.After(2 * time.Second):
		close(releaseLock)
		t.Fatal("WithPoolSnapshot 在 FOR UPDATE 持锁期间发生阻塞")
	}

	if err := <-writerErr; err != nil {
		t.Fatalf("写事务失败: %v", err)
	}
}
