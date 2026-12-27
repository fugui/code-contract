package gitrepo

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"

	"code-contract/config"
	"code-contract/internal/server/decoder"
	"code-contract/models"

	"gorm.io/gorm"
)

const UnassignedSubsystemSlug = "_unassigned"

// ErrRefConflict 表示同名本地缓存引用不一致。
var (
	ErrRefConflict       = errors.New("同名本地缓存引用不一致")
	ErrGitRepoNotFound   = errors.New("未找到指定的 Git 仓库配置")
	ErrGitBundleNotFound = errors.New("未找到指定的 Monorepo Proto Bundle 配置")
)

// ApplyGitRepoProductFilter 按 product_id 过滤 GitRepo 查询（productID == 0 兼容历史未归属行）。
func ApplyGitRepoProductFilter(q *gorm.DB, alias string, productID uint) *gorm.DB {
	col := "product_id"
	if alias != "" {
		col = alias + ".product_id"
	}
	if productID == 0 {
		return q.Where("(" + col + " IS NULL OR " + col + " = 0)")
	}
	return q.Where(col+" = ?", productID)
}

// ResolveProductProtosDir 返回指定产品隔离根目录；productID == 0 时兼容返回全局 ProtosDir。
func ResolveProductProtosDir(cfg *config.Config, productID uint) string {
	if cfg == nil {
		cfg = &config.AppConfig
	}
	if productID > 0 {
		return cfg.Storage.GetProductProtosDir(productID)
	}
	return cfg.Storage.GetProtosDir()
}

// NormalizeSlug 按 ADR-26 §2.5.3 规范化子系统或仓库目录名（仅保留 [A-Za-z0-9._-]）。
func NormalizeSlug(raw string, used map[string]string, stableKey string, isSubsystem bool) string {
	trimmed := strings.TrimSpace(raw)
	if isSubsystem && trimmed == "" {
		return UnassignedSubsystemSlug
	}

	var b strings.Builder
	prevDash := false
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		isSafe := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if isSafe {
			b.WriteByte(c)
			prevDash = false
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")

	shortHash := func(seed string) string {
		sum := sha1.Sum([]byte(seed))
		return hex.EncodeToString(sum[:])[:6]
	}

	isReserved := func(s string) bool {
		return s == "" || s == "." || s == ".." || s == UnassignedSubsystemSlug || s == ".versions" || s == ".tmp"
	}

	if isReserved(slug) {
		if slug == "" || slug == "." || slug == ".." {
			slug = "item-" + shortHash(stableKey)
		} else {
			slug = slug + "-" + shortHash(stableKey)
		}
	}

	if used != nil {
		if owner, exists := used[slug]; exists && owner != stableKey {
			slug = slug + "-" + shortHash(stableKey)
		}
		used[slug] = stableKey
	}
	return slug
}

// NonNilStringsSlice 确保 JSON 序列化输出 [] 而非 null。
func NonNilStringsSlice(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// CountNormalizedLines 统计归一化换行后的源码行数。
func CountNormalizedLines(content string) int {
	trimmed := strings.TrimSuffix(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	if trimmed == "" {
		return 0
	}
	return len(strings.Split(trimmed, "\n"))
}

// ShortCommitTag 返回 7 位短提交标签。
func ShortCommitTag(commitSHA string) string {
	trimmed := strings.TrimSpace(commitSHA)
	if len(trimmed) > 7 {
		return "git-" + trimmed[:7]
	}
	if trimmed == "" {
		return "git-sync"
	}
	return "git-" + trimmed
}

// SanitizeSubdirPath 清洗并校验 Bundle 子目录路径，拒绝路径穿越。
func SanitizeSubdirPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "." || trimmed == "/" {
		return ".", nil
	}
	if strings.ContainsAny(trimmed, "\x00\\") {
		return "", fmt.Errorf("%w: subdir_path 包含非法控制字符或反斜杠 (%q)", decoder.ErrPathTraversalDenied, raw)
	}
	if strings.HasPrefix(trimmed, "/") {
		return "", fmt.Errorf("%w: subdir_path 禁止绝对路径 (%q)", decoder.ErrPathTraversalDenied, raw)
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: subdir_path 禁止 '..' (%q)", decoder.ErrPathTraversalDenied, raw)
		}
	}
	cleaned := strings.Trim(path.Clean(trimmed), "/")
	if cleaned == "" || cleaned == "." {
		return ".", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("%w: subdir_path 非法 (%q)", decoder.ErrPathTraversalDenied, raw)
	}
	return cleaned, nil
}

// UpsertCurrentProtoFileVersion 在单版本终态（uk_contract_current_file）下原地更新或新建文件的当前版本记录。
func UpsertCurrentProtoFileVersion(tx *gorm.DB, cur *models.ProtoFile, next models.ProtoFileVersion) (models.ProtoFileVersion, int, error) {
	var existing models.ProtoFileVersion
	err := tx.Where("proto_file_id = ?", cur.ID).Take(&existing).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return existing, 0, err
	}
	nextVer := cur.LatestVersionNum + 1
	if existing.ID > 0 {
		if existing.Version >= nextVer {
			nextVer = existing.Version + 1
		}
		next.ID = existing.ID
		next.CreatedAt = existing.CreatedAt
	}
	next.ProtoFileID = cur.ID
	next.Version = nextVer
	if err := tx.Save(&next).Error; err != nil {
		return next, 0, err
	}
	return next, nextVer, nil
}
