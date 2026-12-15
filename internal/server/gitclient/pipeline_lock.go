package gitclient

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"code-contract/models"
	"gorm.io/gorm"
)

func pipelineAdvisoryLockKeyForProduct(productID uint, vid ...uint) string {
	if len(vid) > 0 && vid[0] != 0 {
		return fmt.Sprintf("contract_proto_pipeline:%d:%d", productID, vid[0])
	}
	return fmt.Sprintf("contract_proto_pipeline:%d", productID)
}

var (
	// ErrPipelineLocked 表示当前产品的四阶段流水线互斥锁已被另一项作业持有。
	ErrPipelineLocked = errors.New("当前契约池 Proto 流水线互斥锁已被占用")
	// ErrPipelineLockTimeout 表示等待当前产品流水线互斥锁超时。
	ErrPipelineLockTimeout = errors.New("等待当前契约池 Proto 流水线互斥锁超时")
)

// PipelineLockHolder 描述当前持有产品流水线互斥锁的作业信息。
type PipelineLockHolder struct {
	VersionID  uint      `json:"version_id"`
	ProductID  uint      `json:"product_id"`
	JobType    string    `json:"job_type"` // PIPELINE_RUN | SYNC_ALL | RECONCILE | PUBLISH | REPO_SYNC | MR_MERGE | RENORMALIZE
	JobID      uint64    `json:"job_id,omitempty"`
	Holder     string    `json:"holder"`
	AcquiredAt time.Time `json:"acquired_at"`
}

// PipelineLockError 携带当前持锁摘要的结构化锁冲突错误。
type PipelineLockError struct {
	Cause  error
	Holder *PipelineLockHolder
}

func (e *PipelineLockError) Error() string {
	if e.Holder != nil && e.Holder.JobType != "" {
		if e.Holder.JobID > 0 {
			return fmt.Sprintf("%s（当前运行中作业: %s #%d，触发人: %s）", e.Cause.Error(), e.Holder.JobType, e.Holder.JobID, e.Holder.Holder)
		}
		return fmt.Sprintf("%s（当前运行中作业: %s，触发人: %s）", e.Cause.Error(), e.Holder.JobType, e.Holder.Holder)
	}
	return e.Cause.Error()
}

func (e *PipelineLockError) Unwrap() error { return e.Cause }

var (
	activePipelineLockMu      sync.Mutex
	activePipelineLockHolders = make(map[string]*PipelineLockHolder)
)

// PipelineLock 代表绑定在独占物理 *sql.Conn 上的按 product_id 分片 PostgreSQL 会话级咨询锁。
type PipelineLock struct {
	conn    *sql.Conn
	lockKey string
	holder  PipelineLockHolder
	once    sync.Once
}

// Release 解锁并归还独占数据库连接。
func (l *PipelineLock) Release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		activePipelineLockMu.Lock()
		if cur := activePipelineLockHolders[l.lockKey]; cur != nil &&
			cur.JobType == l.holder.JobType &&
			cur.AcquiredAt.Equal(l.holder.AcquiredAt) {
			delete(activePipelineLockHolders, l.lockKey)
		}
		activePipelineLockMu.Unlock()

		if l.conn != nil {
			key := l.lockKey
			if key == "" {
				key = pipelineAdvisoryLockKeyForProduct(l.holder.ProductID, l.holder.VersionID)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, _ = l.conn.ExecContext(ctx, `SELECT pg_advisory_unlock(hashtext($1))`, key)
			cancel()
			_ = l.conn.Close()
		}
	})
}

// TryAcquirePipelineLock 非阻塞尝试获取按 holder.ProductID 分片的流水线会话级咨询锁。
func TryAcquirePipelineLock(ctx context.Context, db *gorm.DB, holder PipelineLockHolder) (*PipelineLock, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if holder.VersionID == 0 {
		if ready, err := models.PoolWritesReady(db); err != nil {
			return nil, err
		} else if ready {
			return nil, models.ErrVersionConflict
		}
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return nil, err
	}

	lockKey := pipelineAdvisoryLockKeyForProduct(holder.ProductID, holder.VersionID)
	var acquired bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtext($1))`, lockKey).Scan(&acquired); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if !acquired {
		_ = conn.Close()
		cur := GetActivePipelineLockHolder(holder.ProductID, holder.VersionID)
		return nil, &PipelineLockError{
			Cause:  ErrPipelineLocked,
			Holder: cur,
		}
	}

	if holder.AcquiredAt.IsZero() {
		holder.AcquiredAt = time.Now().UTC()
	}
	activePipelineLockMu.Lock()
	copyHolder := holder
	activePipelineLockHolders[lockKey] = &copyHolder
	activePipelineLockMu.Unlock()

	return &PipelineLock{
		conn:    conn,
		lockKey: lockKey,
		holder:  holder,
	}, nil
}

// AcquirePipelineLockWithTimeout 在指定超时时间内轮询等待按 holder.ProductID 分片的流水线互斥锁（供单仓同步与 MR 合入落库使用）。
func AcquirePipelineLockWithTimeout(ctx context.Context, db *gorm.DB, holder PipelineLockHolder, timeout time.Duration) (*PipelineLock, error) {
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := time.Now().Add(timeout)
	for {
		lk, err := TryAcquirePipelineLock(ctx, db, holder)
		if err == nil {
			return lk, nil
		}
		if !errors.Is(err, ErrPipelineLocked) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, &PipelineLockError{
				Cause:  ErrPipelineLockTimeout,
				Holder: GetActivePipelineLockHolder(holder.ProductID, holder.VersionID),
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// GetActivePipelineLockHolder 返回本进程指定产品（默认 0）当前已知的锁持有作业信息（未持有则返回 nil）。
func GetActivePipelineLockHolder(productID ...uint) *PipelineLockHolder {
	var pid, vid uint
	if len(productID) > 0 {
		pid = productID[0]
	}
	if len(productID) > 1 {
		vid = productID[1]
	}
	activePipelineLockMu.Lock()
	defer activePipelineLockMu.Unlock()
	cur := activePipelineLockHolders[pipelineAdvisoryLockKeyForProduct(pid, vid)]
	if cur == nil {
		return nil
	}
	cp := *cur
	return &cp
}

// SetActivePipelineLockJobID 在获取锁创建持久化任务记录后补充更新对应产品的 JobID。
func SetActivePipelineLockJobID(jobID uint64, productID ...uint) {
	var pid, vid uint
	if len(productID) > 0 {
		pid = productID[0]
	}
	if len(productID) > 1 {
		vid = productID[1]
	}
	activePipelineLockMu.Lock()
	defer activePipelineLockMu.Unlock()
	if cur := activePipelineLockHolders[pipelineAdvisoryLockKeyForProduct(pid, vid)]; cur != nil {
		cur.JobID = jobID
	}
}
