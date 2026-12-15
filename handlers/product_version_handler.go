package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/config"
	"code-contract/internal/server/gitclient"
	"code-contract/internal/server/versions"
	"code-contract/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func versionError(c *gin.Context, err error) {
	status, code, msg := http.StatusInternalServerError, "VERSION_ERROR", "读取或保存产品版本失败"
	var state interface{ SQLState() string }
	switch {
	case errors.Is(err, gitclient.ErrPoolUnavailable):
		status, code, msg = 503, "POOL_UNAVAILABLE", err.Error()
	case errors.Is(err, gitclient.ErrFetchDisabled):
		status, code, msg = 403, "REF_FETCH_DISABLED", err.Error()
	case errors.Is(err, gitclient.ErrInputChanged):
		status, code, msg = 409, "RECONCILE_STALE", err.Error()
	case errors.Is(err, gorm.ErrRecordNotFound):
		status, code, msg = 404, "VERSION_NOT_FOUND", "当前产品中未找到该版本或仓库"
	case errors.Is(err, models.ErrInvalidVersion):
		status, code, msg = 400, "INVALID_VERSION", err.Error()
	case errors.Is(err, models.ErrPoolBusy):
		status, code, msg = 409, "VERSION_IN_USE", err.Error()
	case errors.Is(err, models.ErrVersionConflict):
		status, code, msg = 409, "VERSION_CONFLICT", err.Error()
	case errors.Is(err, gorm.ErrDuplicatedKey) || errors.As(err, &state) && state.SQLState() == "23505":
		status, code, msg = 409, "VERSION_EXISTS", "产品内版本编码已存在"
	}
	c.JSON(status, gin.H{"error": msg, "code": code})
}

func ListProductVersions(c *gin.Context) {
	db := models.DB.WithContext(c.Request.Context())
	pid := GetProductID(c)
	if _, err := models.ResolveProductVersion(db, pid, 0, false); err != nil {
		versionError(c, err)
		return
	}
	var items []models.ProductVersion
	if err := db.Omit("current_manifest_json").Where("product_id=?", pid).Order("is_default DESC,id").Find(&items).Error; err != nil {
		versionError(c, err)
		return
	}
	var visible []struct {
		ID   uint64 `json:"id"`
		Name string `json:"name"`
	}
	uc := commonAuth.GetUserContext(c)
	q := db.Model(&models.Agent{}).Where("product_id=? AND bound_version_id IS NULL", pid)
	if !isCurrentUserAdmin(uc) || c.Query("all_owners") != "true" {
		q = q.Where("scope=? OR (scope=? AND owner_id=?)", models.ScopeShared, models.ScopePrivate, uc.UserID)
	}
	if err := q.Select("id,name").Order("id").Find(&visible).Error; err != nil {
		versionError(c, err)
		return
	}
	ready, err := models.PoolWritesReady(db)
	if err != nil {
		versionError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "unbound_agents": visible, "writable": ready})
}

func parseVersionID(c *gin.Context) (uint, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 63)
	if err != nil || id == 0 {
		versionError(c, models.ErrInvalidVersion)
		return 0, false
	}
	return uint(id), true
}

func bindVersionInput(c *gin.Context, body any) bool {
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(body); err != nil || decoder.Decode(new(any)) != io.EOF {
		versionError(c, models.ErrInvalidVersion)
		return false
	}
	return true
}

func changeProductVersion(c *gin.Context, id uint) {
	var req versions.Change
	if !bindVersionInput(c, &req) {
		return
	}
	before, after, err := versions.ChangeVersion(models.DB.WithContext(c.Request.Context()), GetProductID(c), id, req)
	if err != nil {
		versionError(c, err)
		return
	}
	status, action := http.StatusOK, "contract_version:update"
	if id == 0 {
		status, action = http.StatusCreated, "contract_version:create"
	}
	before.CurrentManifestJSON = nil
	after.CurrentManifestJSON = nil
	recordAudit(c, action, commonModels.AuditLevelP1, "维护产品版本 "+after.VersionCode, "product_version", uint64(after.ID), after.Name, before, after)
	c.JSON(status, after)
}

func CreateProductVersion(c *gin.Context) { changeProductVersion(c, 0) }
func PatchProductVersion(c *gin.Context) {
	if id, ok := parseVersionID(c); ok {
		changeProductVersion(c, id)
	}
}

func GetVersionOverrides(c *gin.Context) {
	id, ok := parseVersionID(c)
	if !ok {
		return
	}
	items, err := versions.ListOverrides(models.DB.WithContext(c.Request.Context()), GetProductID(c), id)
	if err != nil {
		versionError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}
func PutVersionOverrides(c *gin.Context) {
	id, ok := parseVersionID(c)
	if !ok {
		return
	}
	var input struct {
		Items []versions.OverrideChange `json:"items"`
	}
	if !bindVersionInput(c, &input) {
		return
	}
	before, after, err := versions.SaveOverrides(models.DB.WithContext(c.Request.Context()), GetProductID(c), id, input.Items)
	if err != nil {
		versionError(c, err)
		return
	}
	recordAudit(c, "contract_version:overrides", commonModels.AuditLevelP1, "批量维护版本仓库覆写", "product_version", uint64(id), strconv.Itoa(int(id)), gin.H{"items": before}, gin.H{"items": after})
	c.JSON(http.StatusOK, gin.H{"items": after})
}
func PreviewProductVersion(c *gin.Context) {
	id, ok := parseVersionID(c)
	if !ok {
		return
	}
	var input struct {
		Items       []versions.OverrideChange `json:"items"`
		CachePolicy string                    `json:"cache_policy"`
	}
	if !bindVersionInput(c, &input) {
		return
	}
	if input.CachePolicy == models.SyncCachePolicyFetchMissing && !isCurrentUserAdmin(commonAuth.GetUserContext(c)) {
		versionError(c, gitclient.ErrFetchDisabled)
		return
	}
	m, err := gitclient.PreviewVersion(c.Request.Context(), models.DB, config.AppConfig.Storage, GetProductID(c), id, input.CachePolicy, input.Items)
	if err != nil {
		versionError(c, err)
		return
	}
	c.JSON(http.StatusOK, m)
}

func CompareProductVersions(c *gin.Context) {
	var ids [2]uint
	for i, key := range []string{"left_version_id", "right_version_id"} {
		values := c.QueryArray(key)
		if len(values) != 1 {
			versionError(c, models.ErrInvalidVersion)
			return
		}
		n, err := strconv.ParseUint(values[0], 10, 63)
		if err != nil || n == 0 {
			versionError(c, models.ErrInvalidVersion)
			return
		}
		ids[i] = uint(n)
	}
	out, err := versions.Compare(models.DB.WithContext(c.Request.Context()), GetProductID(c), ids[0], ids[1])
	if err != nil {
		versionError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}
