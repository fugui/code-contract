package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"code-contract/config"
	"code-contract/internal/server/gitclient"
	"code-contract/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const poolVersionKey = "contract_pool_version"
const poolDBKey = "contract_pool_db"
const poolAfterCommitKey = "code-contract:pool-after-commit"

func afterPoolCommit(c *gin.Context, fn func()) {
	if value, ok := c.Get(poolAfterCommitKey); ok {
		if hooks, ok := value.(*[]func()); ok {
			*hooks = append(*hooks, fn)
			return
		}
	}
	fn()
}

func poolDB(c *gin.Context) *gorm.DB {
	if value, ok := c.Get(poolDBKey); ok {
		return value.(*gorm.DB)
	}
	return models.DB
}
func poolVersion(c *gin.Context) models.ProductVersion {
	value, _ := c.Get(poolVersionKey)
	v, _ := value.(models.ProductVersion)
	return v
}

func requestVersion(c *gin.Context) (uint, error) {
	var vid uint
	if values, ok := c.Request.URL.Query()["version_id"]; ok {
		if len(values) != 1 {
			return 0, models.ErrInvalidVersion
		}
		n, err := strconv.ParseUint(values[0], 10, 63)
		if err != nil || n == 0 {
			return 0, models.ErrInvalidVersion
		}
		vid = uint(n)
	}
	if c.Request.Method != http.MethodGet && c.Request.Body != nil && c.ContentType() == "application/json" {
		data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<20))
		if err != nil {
			return 0, models.ErrInvalidVersion
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(data))
		var raw struct {
			VersionID json.RawMessage `json:"version_id"`
		}
		if len(bytes.TrimSpace(data)) > 0 && json.Unmarshal(data, &raw) != nil {
			return 0, models.ErrInvalidVersion
		}
		if raw.VersionID != nil {
			var id uint
			if err := json.Unmarshal(raw.VersionID, &id); err != nil || id == 0 || uint64(id) > 1<<63-1 {
				return 0, models.ErrInvalidVersion
			}
			if vid != 0 && id != vid {
				return 0, gorm.ErrRecordNotFound
			}
			vid = id
		}
	}
	return vid, nil
}

// resourceVersion 在进入默认池之前定位资源。仅允许由路由定义决定表和列。
func resourceVersion(c *gin.Context, db *gorm.DB, pid uint, path string) (uint, error) {
	var row any
	key, param := "id", "id"
	switch {
	case strings.HasPrefix(path, "git-repos/sync-jobs/"):
		row, param = &models.ProtoSyncJob{}, "jobId"
	case strings.HasPrefix(path, "git-repos/:id"):
		row = &models.GitRepo{}
	case strings.HasPrefix(path, "check-reports/:id"):
		row = &models.CheckReport{}
	case strings.HasPrefix(path, "proto-schemas/:id"):
		row = &models.ProtoSchema{}
	case strings.HasPrefix(path, "proto-operations/:id"):
		row = &models.ProtoOperation{}
	case strings.HasPrefix(path, "proto-files/:id"):
		id, err := strconv.ParseUint(c.Param("id"), 10, 63)
		if err != nil || id == 0 {
			return 0, models.ErrInvalidVersion
		}
		var result struct{ ProductID, VersionID uint }
		err = db.Table("contract_proto_files f").Select("g.product_id,g.version_id").Joins("JOIN contract_git_repos g ON g.id=f.git_repo_id").Where("f.id=?", id).Take(&result).Error
		if errors.Is(err, gorm.ErrRecordNotFound) && id >= 1000 {
			err = db.Model(&models.ProtoSchema{}).Select("product_id,version_id").Where("id=?", id/1000).Take(&result).Error
		}
		if err != nil {
			return 0, err
		}
		if result.ProductID != pid || result.VersionID == 0 {
			return 0, gorm.ErrRecordNotFound
		}
		return result.VersionID, nil
	case strings.HasPrefix(path, "proto-pipeline/runs/:"):
		row, param = &models.ProtoPipelineRun{}, "runId"
	case strings.HasPrefix(path, "proto-pipeline/publish-runs/:"):
		row, param = &models.ProtoPublishRun{}, "runId"
	case strings.HasPrefix(path, "proto-governance/reconcile-runs/:"):
		row = &models.ProtoPoolReconcileRun{}
	case strings.HasPrefix(path, "proto-import-owners/:id"):
		row = &models.ProtoImportOwner{}
	case strings.HasPrefix(path, "remediation/plans/:"):
		row, key, param = &models.RemediationPlan{}, "plan_id", "plan_id"
	case strings.HasPrefix(path, "breaking-change-events/:"):
		row = &models.BreakingChangeEvent{}
	case strings.HasPrefix(path, "ci-gate-runs/:"):
		row = &models.CIGateRun{}
	case strings.HasPrefix(path, "mr-check-runs/:"):
		row = &models.MRCheckRun{}
	default:
		return 0, nil
	}
	var value any = c.Param(param)
	if key == "id" {
		id, err := strconv.ParseUint(c.Param(param), 10, 63)
		if err != nil || id == 0 {
			return 0, models.ErrInvalidVersion
		}
		value = id
	}
	var result struct{ VersionID uint }
	if err := db.Model(row).Select("version_id").Where("product_id=? AND "+key+"=?", pid, value).Take(&result).Error; err != nil {
		return 0, err
	}
	if result.VersionID == 0 {
		return 0, gorm.ErrRecordNotFound
	}
	return result.VersionID, nil
}

// 延迟发送响应，避免事务提交失败时已经向客户端确认成功。
type poolResponse struct {
	gin.ResponseWriter
	body    bytes.Buffer
	code    int
	written bool
}

func (w *poolResponse) WriteHeader(code int) {
	if !w.written {
		w.code = code
	}
}
func (w *poolResponse) WriteHeaderNow()             { w.written = true }
func (w *poolResponse) Write(b []byte) (int, error) { w.written = true; return w.body.Write(b) }
func (w *poolResponse) WriteString(s string) (int, error) {
	w.written = true
	return w.body.WriteString(s)
}
func (w *poolResponse) Written() bool { return w.written }
func (w *poolResponse) Size() int {
	if !w.written {
		return -1
	}
	return w.body.Len()
}
func (w *poolResponse) Status() int { return w.code }
func (w *poolResponse) Flush()      {}

func poolRoute(path string) bool {
	group, _, _ := strings.Cut(path, "/")
	return strings.HasPrefix(group, "proto-") || group == "git-repos" || group == "check-reports" || path == "dashboard/overview" || path == "arch/proto-services/claimable" || strings.HasPrefix(path, "arch/binding-recommendations") || group == "catalog" || group == "remediation" || group == "breaking-change-events" || group == "ci-gate-runs" || group == "mr-check-runs" || path == "topology/schema-imports"
}

func retiredPoolOperation(method, path string) bool {
	return path == "proto-governance/reconcile-runs/:id/rollback-auto-fixes" || path == "proto-files/:id/diff" || path == "proto-schemas/batch-activate" || path == "proto-schemas/:id/activate" || path == "proto-schemas/:id/deactivate" || path == "proto-schemas/:id" && method == http.MethodDelete
}

func changesPoolConfig(path, method string) bool {
	if method == http.MethodGet {
		return false
	}
	switch path {
	case "proto-governance/auto-fixes/promote", "git-repos/:id", "git-repos/:id/governance", "git-repos/:id/bundles", "git-repos/:id/bundles/:bundleId", "proto-governance/config", "proto-import-owners", "proto-import-owners/:id", "proto-conflicts/resolve", "proto-ownership/duplicate-supplies/exempt":
		return true
	}
	return false
}

func poolGone(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusGone, gin.H{"code": "CONTRACT_HISTORY_REMOVED", "error": "仅保留当前发布的契约，历史修订与单独激活操作已下线"})
}

func poolScopeMiddleware(c *gin.Context) {
	path := strings.TrimPrefix(c.FullPath(), "/api/")
	if !poolRoute(path) || models.DB == nil {
		c.Next()
		return
	}
	fail := func(err error) { c.Abort(); versionError(c, err) }
	db := models.DB.WithContext(c.Request.Context())
	pid := GetProductID(c)
	vid, err := requestVersion(c)
	if err != nil {
		fail(err)
		return
	}
	rid, err := resourceVersion(c, db, pid, path)
	if err != nil {
		fail(err)
		return
	}
	if rid != 0 {
		if vid != 0 && rid != vid {
			fail(gorm.ErrRecordNotFound)
			return
		}
		vid = rid
	}
	if action, ok := versionActions[path]; ok && c.Request.Method == http.MethodPost {
		c.Abort()
		handlePoolPipeline(c, db, pid, vid, path, action)
		return
	}
	if retiredPoolOperation(c.Request.Method, path) {
		poolGone(c)
		return
	}
	v, err := models.ResolveProductVersion(db, pid, vid, c.Request.Method != http.MethodGet)
	if err != nil {
		fail(err)
		return
	}
	if !v.IsDefault && c.Request.Method != http.MethodGet && (strings.HasPrefix(path, "arch/") || strings.HasPrefix(path, "catalog/")) {
		fail(models.ErrVersionConflict)
		return
	}
	c.Set(poolVersionKey, v)

	writer := &poolResponse{ResponseWriter: c.Writer, code: 200}
	var afterCommitHooks []func()
	rollback := errors.New("请求未通过校验")
	withPool := models.WithPool
	if c.Request.Method == http.MethodGet {
		withPool = models.WithPoolSnapshot
	}
	err = withPool(db, pid, v.ID, func(tx *gorm.DB) error {
		if c.Request.Method == http.MethodGet {
			// REPEATABLE READ 快照下首条查询即确立一致性读视图，无需 FOR SHARE 行锁。
			var snapshot models.ProductVersion
			if err := tx.Raw("SELECT id,product_id,active_fingerprint,published_at FROM contract_product_versions WHERE id=? AND product_id=?", v.ID, pid).Take(&snapshot).Error; err != nil {
				return err
			}
			if strings.HasPrefix(path, "proto-files") || strings.HasPrefix(path, "proto-schemas") || strings.HasPrefix(path, "proto-doc") {
				if err := gitclient.CheckVersionDir(config.AppConfig.Storage, snapshot); err != nil {
					return err
				}
			}
		} else {
			// 配置与默认版本切换不能插入同一笔产品写入中。
			var current models.ProductVersion
			if err := tx.Raw("SELECT id,status,is_default FROM contract_product_versions WHERE id=? AND product_id=? FOR UPDATE", v.ID, pid).Scan(&current).Error; err != nil {
				return err
			}
			if current.Status != models.VersionActive || current.IsDefault != v.IsDefault {
				return models.ErrVersionConflict
			}
		}
		c.Set(poolDBKey, tx)
		c.Set(poolAfterCommitKey, &afterCommitHooks)
		c.Writer = writer
		defer func() { c.Writer = writer.ResponseWriter }()
		c.Next()
		if writer.code >= 400 {
			return rollback
		}
		if changesPoolConfig(path, c.Request.Method) {
			return tx.Model(&models.ProductVersion{}).Where("product_id=? AND id=?", pid, v.ID).Update("config_revision", gorm.Expr("config_revision + 1")).Error
		}
		return nil
	})
	if err != nil && !errors.Is(err, rollback) {
		c.Writer.Header().Del("Content-Encoding")
		c.Writer.Header().Del("Content-Length")
		fail(err)
		return
	}
	if err == nil {
		for _, fn := range afterCommitHooks {
			fn()
		}
	}
	c.Writer.WriteHeader(writer.code)
	if writer.body.Len() > 0 {
		if _, err := writer.body.WriteTo(c.Writer); err != nil {
			c.Error(err)
		}
	}
}
