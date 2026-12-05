package agentproto

import (
	"path/filepath"
	"strings"
)

func cleanProcPath(raw string) string {
	p := strings.TrimSpace(raw)
	p = strings.TrimSuffix(p, " (deleted)")
	p = strings.TrimSpace(p)
	if p == "" || !strings.HasPrefix(p, "/") {
		return ""
	}
	return filepath.Clean(p)
}

// NormalizePathPrefix 规范化环境 ROOT 路径前缀（仅保留合法绝对路径）
func NormalizePathPrefix(raw string) string {
	return cleanProcPath(raw)
}

// PathWithinPrefix 判断候选绝对路径是否归属 prefix 目录或其本身（严格目录边界）
func PathWithinPrefix(candidate, prefix string) bool {
	normPrefix := NormalizePathPrefix(prefix)
	if normPrefix == "" {
		return true
	}
	normCand := cleanProcPath(candidate)
	if normCand == "" {
		return false
	}
	if normPrefix == "/" {
		return true
	}
	return normCand == normPrefix || strings.HasPrefix(normCand, normPrefix+"/")
}

// MatchPathPrefix 判断进程路径元数据（exePath/workDir/cmdline）是否匹配指定 ROOT 路径前缀
func MatchPathPrefix(prefix, exePath, workDir, cmdline string) bool {
	normPrefix := NormalizePathPrefix(prefix)
	if normPrefix == "" {
		return true
	}
	if PathWithinPrefix(exePath, normPrefix) {
		return true
	}
	if PathWithinPrefix(workDir, normPrefix) {
		return true
	}
	for _, tok := range strings.Fields(cmdline) {
		cand := tok
		if eqIdx := strings.IndexByte(tok, '='); eqIdx >= 0 {
			cand = tok[eqIdx+1:]
		}
		cand = strings.Trim(cand, `"'`)
		if strings.HasPrefix(cand, "/") && PathWithinPrefix(cand, normPrefix) {
			return true
		}
	}
	return false
}

func isCommonRuntimeExe(base string) bool {
	lower := strings.ToLower(strings.TrimSpace(base))
	if lower == "" {
		return false
	}
	if strings.HasPrefix(lower, "python") {
		return true
	}
	switch lower {
	case "java", "javaw", "node", "nodejs", "sh", "bash", "dash", "zsh", "perl", "ruby", "env":
		return true
	default:
		return false
	}
}

// InferProcessLaunchPath 从 exePath / workDir / cmdline 中推导稳定的进程启动路径（用于单环境锚定）
func InferProcessLaunchPath(exePath, workDir, cmdline string) string {
	cleanExe := cleanProcPath(exePath)
	if cleanExe != "" && !isCommonRuntimeExe(filepath.Base(cleanExe)) {
		return cleanExe
	}

	fields := strings.Fields(cmdline)
	for i := 1; i < len(fields); i++ {
		tok := strings.Trim(fields[i], `"'`)
		if tok == "" {
			continue
		}
		if tok == "-jar" && i+1 < len(fields) {
			if p := cleanProcPath(strings.Trim(fields[i+1], `"'`)); p != "" {
				return p
			}
			continue
		}
		if !strings.HasPrefix(tok, "-") && strings.HasPrefix(tok, "/") {
			if p := cleanProcPath(tok); p != "" {
				return p
			}
		}
	}

	cleanWorkDir := cleanProcPath(workDir)
	if cleanWorkDir != "" && cleanWorkDir != "/" {
		return cleanWorkDir
	}

	if len(fields) > 0 {
		if first := cleanProcPath(strings.Trim(fields[0], `"'`)); first != "" && !isCommonRuntimeExe(filepath.Base(first)) {
			return first
		}
	}
	return ""
}

// CommonPathPrefix 提取多实例路径的公共目录前缀（至少保留 2 级深度，避免退化为 "/" 或 "/opt" 等系统顶层目录）
func CommonPathPrefix(paths []string) string {
	cleaned := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		p := cleanProcPath(raw)
		if p == "" || p == "/" {
			continue
		}
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			cleaned = append(cleaned, p)
		}
	}
	if len(cleaned) == 0 {
		return ""
	}
	if len(cleaned) == 1 {
		return cleaned[0]
	}

	splitParts := make([][]string, len(cleaned))
	minLen := -1
	for i, p := range cleaned {
		parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
		splitParts[i] = parts
		if minLen < 0 || len(parts) < minLen {
			minLen = len(parts)
		}
	}

	commonCount := 0
	for idx := 0; idx < minLen; idx++ {
		seg := splitParts[0][idx]
		allMatch := true
		for i := 1; i < len(splitParts); i++ {
			if splitParts[i][idx] != seg {
				allMatch = false
				break
			}
		}
		if !allMatch {
			break
		}
		commonCount++
	}
	if commonCount < 2 {
		return ""
	}
	return "/" + strings.Join(splitParts[0][:commonCount], "/")
}
