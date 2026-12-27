package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	commonModels "code-common/backend/models"
	"code-contract/internal/server/gitclient"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// 向后兼容 DTO 别名（保持外部测试与调用方零破坏）。
type (
	GitProtoBundleDTO  = gitclient.GitProtoBundleDTO
	GitRepoResponseDTO = gitclient.GitRepoResponseDTO
)

func computeRepoIsStale(repo models.GitRepo) bool {
	return gitclient.ComputeRepoIsStale(repo)
}

func toGitRepoResponseDTO(repo models.GitRepo, bundles []models.GitProtoBundle) GitRepoResponseDTO {
	return gitclient.ToGitRepoResponseDTO(repo, bundles)
}

func loadRepoWithBundles(db *gorm.DB, productID uint, repoID uint64) (*models.GitRepo, []models.GitProtoBundle, error) {
	return gitclient.LoadRepoWithBundles(db, productID, repoID)
}

func writeGitRepoServiceError(c *gin.Context, err error) {
	var rErr *gitclient.RepoServiceError
	if errors.As(err, &rErr) {
		if rErr.Code != "" {
			c.JSON(rErr.Status, gin.H{"code": rErr.Code, "error": rErr.Message})
			return
		}
		c.JSON(rErr.Status, gin.H{"error": rErr.Message})
		return
	}
	versionError(c, err)
}

// ListGitRepos GET /api/git-repos
func ListGitRepos(c *gin.Context) {
	page, pageSize := parseStandardPagination(c)
	var subID uint64
	if raw := strings.TrimSpace(c.Query("subsystem_id")); raw != "" {
		var err error
		subID, err = strconv.ParseUint(raw, 10, 64)
		if err != nil || subID == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 subsystem_id 参数"})
			return
		}
	}
	var syncEnabled *bool
	if rawEnabled := strings.TrimSpace(c.Query("sync_enabled")); rawEnabled != "" {
		parsed, err := strconv.ParseBool(rawEnabled)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 sync_enabled 参数"})
			return
		}
		syncEnabled = &parsed
	}
	var hasQuarantined *bool
	if rawQuarantined := strings.TrimSpace(c.Query("has_quarantined")); rawQuarantined != "" {
		parsed, err := strconv.ParseBool(rawQuarantined)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 has_quarantined 参数"})
			return
		}
		hasQuarantined = &parsed
	}

	res, err := gitclient.ListGitRepos(c.Request.Context(), poolDB(c), gitclient.ListGitReposInput{
		ProductID:      GetProductID(c),
		PoolVersionID:  poolVersion(c).ID,
		Page:           page,
		PageSize:       pageSize,
		SubsystemID:    uint(subID),
		Provider:       strings.TrimSpace(c.Query("provider")),
		LastSyncStatus: strings.TrimSpace(c.Query("last_sync_status")),
		ProtoStatus:    strings.TrimSpace(c.Query("proto_status")),
		SyncEnabled:    syncEnabled,
		HasQuarantined: hasQuarantined,
		ServiceGroup:   strings.TrimSpace(c.Query("service_group")),
		Search:         strings.TrimSpace(c.Query("search")),
	})
	if err != nil {
		writeGitRepoServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// UpdateGitRepo PUT /api/git-repos/:id
func UpdateGitRepo(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的仓库 ID"})
		return
	}
	var req gitclient.GitRepoUpdateInput
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求载荷 JSON 格式非法: " + err.Error()})
		return
	}

	beforeDTO, afterDTO, svcErr := gitclient.UpdateGitRepo(poolDB(c), GetProductID(c), poolVersion(c).ID, id, req)
	if svcErr != nil {
		writeGitRepoServiceError(c, svcErr)
		return
	}

	recordAudit(c, "contract_git:update_repo", commonModels.AuditLevelP2,
		fmt.Sprintf("更新 Git 仓库契约配置 [%s]", afterDTO.Name),
		"git_repo", afterDTO.ID, afterDTO.Name, beforeDTO, afterDTO)

	c.JSON(http.StatusOK, afterDTO)
}

// CreateGitRepoBundle POST /api/git-repos/:id/bundles
func CreateGitRepoBundle(c *gin.Context) {
	repoID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || repoID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的仓库 ID"})
		return
	}
	var req gitclient.BundleUpsertInput
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求载荷 JSON 格式非法: " + err.Error()})
		return
	}

	dto, svcErr := gitclient.CreateGitRepoBundle(poolDB(c), GetProductID(c), repoID, req)
	if svcErr != nil {
		writeGitRepoServiceError(c, svcErr)
		return
	}

	recordAudit(c, "contract_git:upsert_bundle", commonModels.AuditLevelP2,
		fmt.Sprintf("新增 Monorepo Bundle [%s -> %s]", dto.BundleName, dto.TargetSchemaName),
		"git_proto_bundle", dto.ID, dto.BundleName, nil, dto)

	c.JSON(http.StatusCreated, dto)
}

// UpdateGitRepoBundle PUT /api/git-repos/:id/bundles/:bundleId
func UpdateGitRepoBundle(c *gin.Context) {
	repoID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || repoID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的仓库 ID"})
		return
	}
	bundleID, err := strconv.ParseUint(c.Param("bundleId"), 10, 64)
	if err != nil || bundleID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 Bundle ID"})
		return
	}
	var req gitclient.BundleUpsertInput
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求载荷 JSON 格式非法: " + err.Error()})
		return
	}

	beforeDTO, afterDTO, svcErr := gitclient.UpdateGitRepoBundle(poolDB(c), GetProductID(c), repoID, bundleID, req)
	if svcErr != nil {
		writeGitRepoServiceError(c, svcErr)
		return
	}

	recordAudit(c, "contract_git:upsert_bundle", commonModels.AuditLevelP2,
		fmt.Sprintf("更新 Monorepo Bundle [%s -> %s]", afterDTO.BundleName, afterDTO.TargetSchemaName),
		"git_proto_bundle", afterDTO.ID, afterDTO.BundleName, beforeDTO, afterDTO)

	c.JSON(http.StatusOK, afterDTO)
}

// DeleteGitRepoBundle DELETE /api/git-repos/:id/bundles/:bundleId
func DeleteGitRepoBundle(c *gin.Context) {
	repoID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || repoID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的仓库 ID"})
		return
	}
	bundleID, err := strconv.ParseUint(c.Param("bundleId"), 10, 64)
	if err != nil || bundleID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 Bundle ID"})
		return
	}

	beforeDTO, svcErr := gitclient.DeleteGitRepoBundle(poolDB(c), GetProductID(c), poolVersion(c).ID, repoID, bundleID)
	if svcErr != nil {
		writeGitRepoServiceError(c, svcErr)
		return
	}

	recordAudit(c, "contract_git:upsert_bundle", commonModels.AuditLevelP2,
		fmt.Sprintf("删除 Monorepo Bundle [%s -> %s]（已入池 Schema 已保留归档）", beforeDTO.BundleName, beforeDTO.TargetSchemaName),
		"git_proto_bundle", beforeDTO.ID, beforeDTO.BundleName, beforeDTO, nil)

	c.JSON(http.StatusOK, gin.H{"message": "Monorepo Proto Bundle 已删除"})
}

// GetGitRepoConsistency GET /api/git-repos/:id/consistency
func GetGitRepoConsistency(c *gin.Context) {
	repoID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || repoID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的仓库 ID"})
		return
	}
	bundleID, ok := parseOptionalUint64Query(c, "bundle_id")
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 bundle_id 参数"})
		return
	}

	res, svcErr := gitclient.GetGitRepoConsistency(c.Request.Context(), poolDB(c), GetProductID(c), repoID, bundleID, strings.TrimSpace(c.Query("branch")))
	if svcErr != nil {
		writeGitRepoServiceError(c, svcErr)
		return
	}
	c.JSON(http.StatusOK, res)
}

// ListGitRepoBranches GET /api/git-repos/:id/branches
func ListGitRepoBranches(c *gin.Context) {
	repoID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || repoID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的仓库 ID"})
		return
	}

	defaultBranch, branches, svcErr := gitclient.ListGitRepoBranches(c.Request.Context(), poolDB(c), GetProductID(c), repoID)
	if svcErr != nil {
		writeGitRepoServiceError(c, svcErr)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"default_branch": defaultBranch,
		"branches":       branches,
	})
}
