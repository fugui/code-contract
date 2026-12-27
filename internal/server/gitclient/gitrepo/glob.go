package gitrepo

import (
	"path"
	"regexp"
	"strings"

	"code-contract/models"

	"gorm.io/gorm"
)

var packageLinePattern = regexp.MustCompile(`(?m)^\s*package\s+([a-zA-Z0-9_.]+)\s*;`)

// MatchCollectGlobsStrict 使用严格大小写 POSIX doublestar 匹配采集白名单。
func MatchCollectGlobsStrict(globs []string, relPath string) bool {
	if len(globs) == 0 {
		return false
	}
	return MatchAnyDoublestar(globs, relPath)
}

// MatchAnyDoublestar 判断路径是否命中任一 doublestar (**) 规则。
func MatchAnyDoublestar(globs []string, relPath string) bool {
	for _, g := range globs {
		trimmed := strings.TrimSpace(g)
		if trimmed == "" {
			continue
		}
		if MatchDoublestar(trimmed, relPath) {
			return true
		}
	}
	return false
}

// MatchDoublestar 实现严格区分大小写的标准 POSIX doublestar (**) 路径匹配。
func MatchDoublestar(pattern, relPath string) bool {
	patSegs := strings.Split(strings.Trim(pattern, "/"), "/")
	pathSegs := strings.Split(strings.Trim(relPath, "/"), "/")
	return matchSegs(patSegs, pathSegs)
}

func matchSegs(patSegs, pathSegs []string) bool {
	for len(patSegs) > 0 {
		p := patSegs[0]
		if p == "**" {
			for len(patSegs) > 1 && patSegs[1] == "**" {
				patSegs = patSegs[1:]
			}
			if len(patSegs) == 1 {
				return true
			}
			for i := 0; i <= len(pathSegs); i++ {
				if matchSegs(patSegs[1:], pathSegs[i:]) {
					return true
				}
			}
			return false
		}
		if len(pathSegs) == 0 {
			return false
		}
		ok, err := path.Match(p, pathSegs[0])
		if err != nil || !ok {
			return false
		}
		patSegs = patSegs[1:]
		pathSegs = pathSegs[1:]
	}
	return len(pathSegs) == 0
}

// MatchAnyProtoGlob 判断路径是否命中任一 Bundle glob 规则。
func MatchAnyProtoGlob(globs []string, relPath string) bool {
	for _, g := range globs {
		p := strings.TrimSpace(g)
		if p == "" {
			continue
		}
		if matchProtoGlob(p, relPath) {
			return true
		}
	}
	return false
}

func matchProtoGlob(pattern, relPath string) bool {
	if pattern == "*" || pattern == "**" || pattern == "*.proto" || pattern == "**/*.proto" {
		return strings.HasSuffix(relPath, ".proto")
	}
	if strings.Contains(pattern, "**") {
		parts := strings.Split(pattern, "**")
		if len(parts) == 2 {
			prefix := strings.TrimRight(parts[0], "/")
			suffix := strings.TrimLeft(parts[1], "/")
			if prefix != "" && !strings.HasPrefix(relPath, prefix+"/") && relPath != prefix {
				return false
			}
			if suffix == "" {
				return true
			}
			if ok, err := path.Match(suffix, path.Base(relPath)); err == nil && ok {
				return true
			}
			return strings.HasSuffix(relPath, strings.TrimPrefix(suffix, "*"))
		}
	}
	if !strings.Contains(pattern, "/") {
		ok, err := path.Match(pattern, path.Base(relPath))
		return err == nil && ok
	}
	ok, err := path.Match(pattern, relPath)
	return err == nil && ok
}

// ParseProtoPackageName 提取 .proto 文本中的 package 声明。
func ParseProtoPackageName(content string) string {
	m := packageLinePattern.FindStringSubmatch(content)
	if len(m) >= 2 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

// LoadOutboundTrustedCIDRs 从系统设置加载出站信任 CIDR 白名单。
func LoadOutboundTrustedCIDRs(db *gorm.DB) string {
	if db == nil {
		return ""
	}
	var setting models.ModuleSetting
	if err := db.Where("setting_key = ?", "outbound_trusted_cidrs").Limit(1).Find(&setting).Error; err != nil {
		return ""
	}
	return strings.TrimSpace(setting.SettingVal)
}
