package gitclient

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"code-contract/config"
	"code-contract/internal/server/decoder"
	"code-contract/models"
	"gorm.io/gorm"
)

var ErrPoolUnavailable = errors.New("契约池目录暂不可用，请等待重建")

func CheckVersionDir(st config.StorageSection, v models.ProductVersion) error {
	if v.PublishedAt == nil {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(st.GetVersionProtosDir(v.ProductID, v.ID), ".fingerprint"))
	if err != nil || v.ActiveFingerprint == "" || string(b) != v.ActiveFingerprint {
		return ErrPoolUnavailable
	}
	return nil
}

// 调用方持池锁。只删除本版本曾创建的临时目录和旧链接，不遍历共享 Git 缓存。
func rebuildVersionDir(db *gorm.DB, st config.StorageSection, pid, vid uint) error {
	v, err := models.ResolveProductVersion(db, pid, vid, false)
	if err != nil {
		return err
	}
	dir := st.GetVersionProtosDir(pid, vid)
	parent := filepath.Dir(dir)
	prefix := fmt.Sprintf(".pool-%d-", vid)
	if err = os.MkdirAll(parent, 0750); err != nil {
		return err
	}
	current, err := os.Readlink(dir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != current && strings.HasPrefix(entry.Name(), prefix) {
			if err = os.RemoveAll(filepath.Join(parent, entry.Name())); err != nil {
				return err
			}
		}
	}
	if CheckVersionDir(st, v) == nil {
		return nil
	}
	tmp, err := os.MkdirTemp(parent, prefix)
	if err != nil {
		return err
	}
	link := tmp + "-link"
	switched := false
	defer func() {
		if !switched {
			os.Remove(link)
			os.RemoveAll(tmp)
		}
	}()
	for _, sub := range []string{"raw", "clean", "workspace"} {
		if err = os.Mkdir(filepath.Join(tmp, sub), 0750); err != nil {
			return err
		}
	}
	if err = models.WithPool(db, pid, vid, func(tx *gorm.DB) error {
		var repos []models.GitRepo
		if err := tx.Find(&repos).Error; err != nil {
			return err
		}
		for _, r := range repos {
			sub, slug := ResolveEffectiveExportTarget(r, nil)
			rawSub, rawSlug := ResolveEffectiveExportTarget(models.GitRepo{ID: r.ID, Name: r.Name, SubsystemSlug: r.SubsystemSlug}, nil)
			var files []struct {
				models.ProtoFile
				RawContentText, StageBContentText, ContentText string
			}
			if err := tx.Table("contract_proto_files f").Select("f.*,v.raw_content_text,v.stage_b_content_text,v.content_text").Joins("JOIN contract_proto_file_versions v ON v.id=f.latest_version_id").Where("f.git_repo_id=? AND NOT f.is_deleted", r.ID).Scan(&files).Error; err != nil {
				return err
			}
			for _, f := range files {
				write := func(root, name, body string) error {
					if !filepath.IsLocal(name) || name == "." {
						return errors.New("契约文件路径非法")
					}
					path := filepath.Join(tmp, root, name)
					if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
						return err
					}
					out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0640)
					if err != nil {
						return err
					}
					_, err = out.WriteString(body)
					return errors.Join(err, out.Close())
				}
				if err := write(filepath.Join("raw", rawSub, rawSlug), f.RepoFilePath, f.RawContentText); err != nil {
					return err
				}
				clean := f.CleanRelPath
				if clean == "" {
					clean = f.FilePath
				}
				if err := write(filepath.Join("clean", sub, slug), clean, f.StageBContentText); err != nil {
					return err
				}
				if !f.IsExternalCopy {
					if err := write("workspace", f.FilePath, f.ContentText); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(tmp, ".fingerprint"), []byte(v.ActiveFingerprint), 0640); err != nil {
		return err
	}
	if err = os.Symlink(filepath.Base(tmp), link); err != nil {
		return err
	}
	if err = os.Rename(link, dir); err != nil {
		return err
	}
	switched = true
	if filepath.Base(current) == current && strings.HasPrefix(current, prefix) {
		return os.RemoveAll(filepath.Join(parent, current))
	}
	return nil
}

// RecoverUpgradedPools 在停写切换后逐池重建并试读，任一池忙碌或不可用都需保留停写状态。
func RecoverUpgradedPools(ctx context.Context, db *gorm.DB, st config.StorageSection) error {
	return recoverVersionPools(ctx, db, st, true)
}

func RecoverVersionPools(ctx context.Context, db *gorm.DB, st config.StorageSection) error {
	return recoverVersionPools(ctx, db, st, false)
}

func recoverVersionPools(ctx context.Context, db *gorm.DB, st config.StorageSection, verify bool) error {
	db = db.WithContext(ctx)
	ready, err := models.PoolWritesReady(db)
	if verify && err == nil && !ready {
		return errors.New("数据库尚未完成契约池切换")
	}
	if err != nil || !ready {
		return err
	}
	var versions []models.ProductVersion
	if err = db.Find(&versions).Error; err != nil {
		return err
	}
	for _, v := range versions {
		lock, err := TryAcquirePipelineLock(ctx, db, PipelineLockHolder{ProductID: v.ProductID, VersionID: v.ID, JobType: "RECOVER"})
		if !verify && errors.Is(err, ErrPipelineLocked) {
			continue
		}
		if err != nil {
			return err
		}
		err = recoverLockedPool(db, st, v)
		if err == nil && verify {
			err = verifyRecoveredPool(db, st, v)
		}
		lock.Release()
		if err != nil {
			return err
		}
	}
	return nil
}

func verifyRecoveredPool(db *gorm.DB, st config.StorageSection, v models.ProductVersion) error {
	if err := CheckVersionDir(st, v); err != nil {
		return fmt.Errorf("版本 %d 目录校验失败: %w", v.ID, err)
	}
	reg, err := decoder.LoadVersion(db, v.ProductID, v.ID)
	if err != nil {
		return fmt.Errorf("版本 %d 解码器加载失败: %w", v.ID, err)
	}
	snapshot := reg.Snapshot(v.ProductID)
	if snapshot.VersionID != v.ID || snapshot.Fingerprint != v.ActiveFingerprint {
		return fmt.Errorf("版本 %d 解码器与升级基线不符", v.ID)
	}
	return nil
}

func recoverLockedPool(db *gorm.DB, st config.StorageSection, v models.ProductVersion) error {
	if err := models.WithPool(db, v.ProductID, v.ID, func(tx *gorm.DB) error {
		now := time.Now().UTC()
		// 获取锁前读取的版本列表可能已经过期，按锁内的最新基线清理。
		if err := tx.Raw("SELECT id,product_id,config_revision,active_fingerprint FROM contract_product_versions WHERE id=? FOR SHARE", v.ID).Take(&v).Error; err != nil {
			return err
		}
		if err := tx.Delete(&models.ContractCandidate{}, "expires_at<=? OR config_revision<>? OR baseline<>?", now, v.ConfigRevision, v.ActiveFingerprint).Error; err != nil {
			return err
		}
		if err := rejectReplacedPreviews(tx, v.ID); err != nil {
			return err
		}
		// MR 检查持有版本行锁。超时后仍处于等待状态的记录来自中断的异步派发。
		if err := tx.Model(&models.MRCheckRun{}).Where("status IN ? AND updated_at<?", []string{models.MRCheckStatusPending, models.MRCheckStatusRunning}, now.Add(-3*time.Minute)).Updates(map[string]any{"status": models.MRCheckStatusFailed, "completed_at": now, "compile_error_text": "主控中断，请重跑 MR 检查"}).Error; err != nil {
			return err
		}
		// 发布状态与生效内容同事务提交，外层编排可能尚未来得及收尾。
		if err := tx.Exec(`UPDATE contract_proto_pipeline_runs p SET
 status=CASE WHEN b.status='PARTIAL_BLOCKED' THEN 'PARTIAL_BLOCKED' ELSE 'COMPLETED' END,
 finished_at=b.finished_at FROM contract_proto_publish_runs b
 WHERE p.version_id=? AND p.status='RUNNING' AND p.publish_run_id=b.id AND p.input_fingerprint=b.input_fingerprint AND b.status IN ('COMPLETED','PARTIAL_BLOCKED','PREVIEW_READY')`, v.ID).Error; err != nil {
			return err
		}
		for _, table := range []any{&models.ProtoSyncJob{}, &models.ProtoPipelineRun{}, &models.ProtoPublishRun{}, &models.ProtoPoolReconcileRun{}} {
			if err := tx.Model(table).Where("status=?", "RUNNING").Updates(map[string]any{"status": "FAILED", "finished_at": now}).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return rebuildVersionDir(db, st, v.ProductID, v.ID)
}

func rejectReplacedPreviews(tx *gorm.DB, vid uint) error {
	return tx.Model(&models.ProtoPublishRun{}).Where("version_id=? AND status IN ? AND id NOT IN (?)", vid, []string{models.PublishRunStatusPartialBlocked, models.PublishRunStatusPreviewReady}, tx.Model(&models.ContractCandidate{}).Select("publish_run_id").Where("version_id=?", vid)).Updates(map[string]any{"status": models.PublishRunStatusRejectedStale, "error_message": "候选已过期，请从采集阶段重新执行"}).Error
}
