package ebpf

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"code-contract/pkg/agentproto"
)

// DefaultProcRoot 默认 /proc 根目录
const DefaultProcRoot = "/proc"

// ProcScanner 负责以只读方式解析 /proc 文件系统 (零 os/exec 依赖)
type ProcScanner struct {
	root     string
	rootPath string
}

// NewProcScanner 创建 procfs 扫描器，支持自定义根目录便于单测
func NewProcScanner(procRoot string) *ProcScanner {
	if procRoot == "" {
		procRoot = DefaultProcRoot
	}
	return &ProcScanner{root: procRoot}
}

// NewProcScannerWithRootPath 创建带环境 ROOT 路径过滤边界的 procfs 扫描器
func NewProcScannerWithRootPath(procRoot, rootPath string) *ProcScanner {
	s := NewProcScanner(procRoot)
	s.SetRootPath(rootPath)
	return s
}

// SetRootPath 设置全局环境 ROOT 路径过滤前缀
func (s *ProcScanner) SetRootPath(rootPath string) {
	if s == nil {
		return
	}
	s.rootPath = NormalizePathPrefix(rootPath)
}

// RootPath 返回当前生效的全局环境 ROOT 路径前缀
func (s *ProcScanner) RootPath() string {
	if s == nil {
		return ""
	}
	return s.rootPath
}

// cleanProcPath 清洗 /proc/<pid>/exe 或 cwd 的路径字符串（去除 " (deleted)" 后缀并做 Clean）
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

// PIDExists 检查目标 PID 在 procfs 下是否存活
func (s *ProcScanner) PIDExists(pid uint32) bool {
	if pid == 0 {
		return false
	}
	info, err := os.Stat(filepath.Join(s.root, strconv.FormatUint(uint64(pid), 10)))
	return err == nil && info.IsDir()
}

// ScanListenProcesses 扫描当前宿主机所有处于 TCP_LISTEN 状态的进程
func (s *ProcScanner) ScanListenProcesses() ([]agentproto.DiscoveredProcess, error) {
	// 1. 读取 /proc/net/tcp
	tcpPath := filepath.Join(s.root, "net", "tcp")
	f, err := os.Open(tcpPath)
	if err != nil {
		return nil, fmt.Errorf("打开 %s 失败: %w", tcpPath, err)
	}
	defer f.Close()

	// inode -> listenPort
	listenInodes := make(map[string]uint16)
	scanner := bufio.NewScanner(f)
	// 跳过第一行标题
	if scanner.Scan() {
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			fields := strings.Fields(line)
			if len(fields) < 10 {
				continue
			}
			// fields[3] 为连接状态，0A 表示 TCP_LISTEN
			if fields[3] != "0A" {
				continue
			}
			// fields[1] 为 local_address, 格式为 HEX_IP:HEX_PORT
			port, err := parseHexPort(fields[1])
			if err != nil {
				continue
			}
			inode := fields[9]
			listenInodes[inode] = port
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("读取 %s 失败: %w", tcpPath, err)
	}

	if len(listenInodes) == 0 {
		return nil, nil
	}

	// 2. 扫描 /proc/[pid]/fd 反查所属 PID
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, fmt.Errorf("读取 %s 目录失败: %w", s.root, err)
	}

	var results []agentproto.DiscoveredProcess
	seenPIDPort := make(map[string]bool)

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pidNum, err := strconv.ParseUint(entry.Name(), 10, 32)
		if err != nil {
			continue // 非数字目录，跳过
		}
		pid := uint32(pidNum)

		fdDir := filepath.Join(s.root, entry.Name(), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue // 权限不足或进程已退出
		}

		for _, fd := range fds {
			linkTarget, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err != nil {
				continue
			}
			// 匹配 socket:[12345]
			if strings.HasPrefix(linkTarget, "socket:[") && strings.HasSuffix(linkTarget, "]") {
				inode := linkTarget[8 : len(linkTarget)-1]
				if port, exists := listenInodes[inode]; exists {
					dedupKey := fmt.Sprintf("%d:%d", pid, port)
					if seenPIDPort[dedupKey] {
						continue
					}
					seenPIDPort[dedupKey] = true

					cmdline := s.readCmdline(pid)
					exeName := s.readExeName(pid)
					exePath := s.readExePath(pid, cmdline)
					workDir := s.readWorkDir(pid)
					if s.rootPath != "" && !MatchPathPrefix(s.rootPath, exePath, workDir, cmdline) {
						continue
					}

					results = append(results, agentproto.DiscoveredProcess{
						PID:        pid,
						ListenPort: port,
						Cmdline:    cmdline,
						ExeName:    exeName,
						ExePath:    exePath,
						WorkDir:    workDir,
					})
				}
			}
		}
	}

	return results, nil
}

// FindPIDByCmd 纯客户端进程无监听端口时，按命令行特征反查实时 PID
func (s *ProcScanner) FindPIDByCmd(cmdPattern string) (uint32, error) {
	pids, err := s.FindAllPIDsByCmd(cmdPattern)
	if err != nil || len(pids) == 0 {
		return 0, err
	}
	return pids[0], nil
}

// FindAllPIDsByCmd 按命令行/可执行名/comm 特征反查所有匹配的实时 PID（升序去重）
func (s *ProcScanner) FindAllPIDsByCmd(cmdPattern string) ([]uint32, error) {
	return s.FindAllPIDsByCmdInRoot(cmdPattern, "")
}

// FindAllPIDsByCmdInRoot 按命令行特征与环境 ROOT 路径边界反查所有匹配的实时 PID（升序去重）
func (s *ProcScanner) FindAllPIDsByCmdInRoot(cmdPattern, rootPath string) ([]uint32, error) {
	cmdPattern = strings.TrimSpace(cmdPattern)
	if cmdPattern == "" {
		return nil, nil
	}
	normRoot := NormalizePathPrefix(rootPath)
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, fmt.Errorf("读取 %s 目录失败: %w", s.root, err)
	}
	selfPID := uint32(0)
	if s.root == DefaultProcRoot {
		selfPID = uint32(os.Getpid())
	}

	seen := make(map[uint32]struct{})
	var pids []uint32
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid64, err := strconv.ParseUint(entry.Name(), 10, 32)
		if err != nil {
			continue
		}
		pid := uint32(pid64)
		if pid == 0 || (selfPID > 0 && pid == selfPID) {
			continue
		}
		cmdline := s.readCmdline(pid)
		exePath := s.readExePath(pid, cmdline)
		exeName := s.readExeName(pid)
		workDir := s.readWorkDir(pid)
		commBytes, _ := os.ReadFile(filepath.Join(s.root, entry.Name(), "comm"))
		commName := strings.TrimSpace(string(commBytes))
		if cmdline == "" && exePath == "" && exeName == "" && commName == "" {
			continue
		}
		if s.rootPath != "" && !MatchPathPrefix(s.rootPath, exePath, workDir, cmdline) {
			continue
		}
		if normRoot != "" && !MatchPathPrefix(normRoot, exePath, workDir, cmdline) {
			continue
		}
		if strings.Contains(cmdline, cmdPattern) ||
			strings.Contains(exePath, cmdPattern) ||
			strings.Contains(exeName, cmdPattern) ||
			strings.Contains(workDir, cmdPattern) ||
			(commName != "" && strings.Contains(commName, cmdPattern)) {
			if _, ok := seen[pid]; !ok {
				seen[pid] = struct{}{}
				pids = append(pids, pid)
			}
		}
	}
	sort.Slice(pids, func(i, j int) bool { return pids[i] < pids[j] })
	return pids, nil
}

// FindPIDByPortAndCmd 按监听端口与命令行正则查找实时 PID (listenPort = 0 时按纯命令行特征查找客户端进程)
func (s *ProcScanner) FindPIDByPortAndCmd(listenPort uint16, cmdPattern string) (uint32, error) {
	pids, err := s.FindAllPIDsByPortAndCmd(listenPort, cmdPattern, false)
	if err != nil || len(pids) == 0 {
		return 0, err
	}
	return pids[0], nil
}

// FindAllPIDsByPortAndCmd 按监听端口与命令行特征查找全部匹配的实时 PID（升序去重）。
// 当 fallbackCmd 为 true 且端口匹配结果为空时（如纯 dophi_mesh 进程使用动态端口），回退按 cmdPattern 反查全量 PID。
func (s *ProcScanner) FindAllPIDsByPortAndCmd(listenPort uint16, cmdPattern string, fallbackCmd bool) ([]uint32, error) {
	return s.FindAllPIDsByPortAndCmdInRoot(listenPort, cmdPattern, fallbackCmd, "")
}

// FindAllPIDsByPortAndCmdInRoot 按监听端口、命令行特征与环境 ROOT 路径边界查找全部匹配的实时 PID（升序去重）。
func (s *ProcScanner) FindAllPIDsByPortAndCmdInRoot(listenPort uint16, cmdPattern string, fallbackCmd bool, rootPath string) ([]uint32, error) {
	if listenPort == 0 {
		return s.FindAllPIDsByCmdInRoot(cmdPattern, rootPath)
	}
	normRoot := NormalizePathPrefix(rootPath)
	procs, err := s.ScanListenProcesses()
	if err != nil {
		if fallbackCmd && strings.TrimSpace(cmdPattern) != "" {
			return s.FindAllPIDsByCmdInRoot(cmdPattern, rootPath)
		}
		return nil, err
	}

	seen := make(map[uint32]struct{})
	var pids []uint32
	for _, p := range procs {
		if p.ListenPort == listenPort {
			if normRoot != "" && !MatchPathPrefix(normRoot, p.ExePath, p.WorkDir, p.Cmdline) {
				continue
			}
			if cmdPattern == "" ||
				strings.Contains(p.Cmdline, cmdPattern) ||
				strings.Contains(p.ExePath, cmdPattern) ||
				strings.Contains(p.ExeName, cmdPattern) ||
				strings.Contains(p.WorkDir, cmdPattern) {
				if _, ok := seen[p.PID]; !ok {
					seen[p.PID] = struct{}{}
					pids = append(pids, p.PID)
				}
			}
		}
	}
	sort.Slice(pids, func(i, j int) bool { return pids[i] < pids[j] })
	if len(pids) == 0 && fallbackCmd && strings.TrimSpace(cmdPattern) != "" {
		return s.FindAllPIDsByCmdInRoot(cmdPattern, rootPath)
	}
	return pids, nil
}

// PIDMatchesRootPath 校验目标 PID 是否存活且满足 Agent 全局 RootPath 与进程级 rootPath 双重边界
func (s *ProcScanner) PIDMatchesRootPath(pid uint32, rootPath string) bool {
	if !s.PIDExists(pid) {
		return false
	}
	normRoot := NormalizePathPrefix(rootPath)
	if s.rootPath == "" && normRoot == "" {
		return true
	}
	cmdline := s.readCmdline(pid)
	exePath := s.readExePath(pid, cmdline)
	workDir := s.readWorkDir(pid)
	if s.rootPath != "" && !MatchPathPrefix(s.rootPath, exePath, workDir, cmdline) {
		return false
	}
	if normRoot != "" && !MatchPathPrefix(normRoot, exePath, workDir, cmdline) {
		return false
	}
	return true
}

// InferLaunchPathForPIDs 从一组已定位 PID 推导稳定的启动路径前缀，用于多环境隔离自动锚定
func (s *ProcScanner) InferLaunchPathForPIDs(pids []uint32) string {
	paths := make([]string, 0, len(pids))
	for _, pid := range pids {
		if !s.PIDExists(pid) {
			continue
		}
		cmdline := s.readCmdline(pid)
		exePath := s.readExePath(pid, cmdline)
		workDir := s.readWorkDir(pid)
		if p := InferProcessLaunchPath(exePath, workDir, cmdline); p != "" {
			paths = append(paths, p)
		}
	}
	return CommonPathPrefix(paths)
}

// EstablishedSocket 表示由目标进程自有 Socket Inode 关联的 TCP_ESTABLISHED 状态连接 (F-08, ADR-11)
type EstablishedSocket struct {
	FD        int32
	Inode     string
	LocalIP   string
	LocalPort uint16
	RemIP     string
	RemPort   uint16
}

// ScanProcessEstablishedSockets 读取 /proc/<pid>/fd 提取该进程持有的全部 socket:[inode]，
// 再扫描 /proc/<pid>/net/tcp (或 /proc/net/tcp) 求交集，仅返回归属该 pid 自有的 TCP_ESTABLISHED 连接 (F-08, ADR-11)
func (s *ProcScanner) ScanProcessEstablishedSockets(pid uint32) ([]EstablishedSocket, error) {
	fdDir := filepath.Join(s.root, strconv.FormatUint(uint64(pid), 10), "fd")
	entries, err := os.ReadDir(fdDir)
	if err != nil {
		return nil, nil // 进程不存在或无权读取
	}

	inodeToFD := make(map[string]int32)
	for _, entry := range entries {
		linkTarget, err := os.Readlink(filepath.Join(fdDir, entry.Name()))
		if err != nil {
			continue
		}
		if strings.HasPrefix(linkTarget, "socket:[") && strings.HasSuffix(linkTarget, "]") {
			inode := linkTarget[8 : len(linkTarget)-1]
			fdNum, err := strconv.ParseInt(entry.Name(), 10, 32)
			if err == nil {
				inodeToFD[inode] = int32(fdNum)
			}
		}
	}
	if len(inodeToFD) == 0 {
		return nil, nil
	}

	tcpPath := filepath.Join(s.root, strconv.FormatUint(uint64(pid), 10), "net", "tcp")
	f, err := os.Open(tcpPath)
	if err != nil {
		tcpPath = filepath.Join(s.root, "net", "tcp")
		f, err = os.Open(tcpPath)
		if err != nil {
			return nil, err
		}
	}
	defer f.Close()

	var sockets []EstablishedSocket
	scanner := bufio.NewScanner(f)
	if scanner.Scan() { // 跳过标题行
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			fields := strings.Fields(line)
			if len(fields) < 10 {
				continue
			}
			if fields[3] != "01" { // 仅关注 TCP_ESTABLISHED
				continue
			}
			inode := fields[9]
			fd, ok := inodeToFD[inode]
			if !ok {
				continue // 必须存在于目标进程 /proc/<pid>/fd 中
			}
			localIP, localPort, err := parseHexAddr(fields[1])
			if err != nil {
				continue
			}
			remIP, remPort, err := parseHexAddr(fields[2])
			if err != nil {
				continue
			}
			sockets = append(sockets, EstablishedSocket{
				FD:        fd,
				Inode:     inode,
				LocalIP:   localIP,
				LocalPort: localPort,
				RemIP:     remIP,
				RemPort:   remPort,
			})
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return sockets, nil
}

// DiagnoseEstablishedConns 诊断目标进程当前存量已建立长连接数 (A-01, F-08, ADR-11)
// 基于 /proc/<pid>/fd 自有 Inode 精准诊断，排除入站监听端口与 127.0.0.1:proxyPort 已代理连接
// 若 downstreams 为空，统计该进程全部未代理直连出站连接；若指定 downstreams，按目标端点集精准匹配
func (s *ProcScanner) DiagnoseEstablishedConns(pid uint32, downstreams []agentproto.DownstreamEndpoint, extra ...uint16) (int, bool, error) {
	listenPort := uint16(0)
	proxyPort := uint16(0)
	csgPort := uint16(0)
	if len(extra) > 0 {
		listenPort = extra[0]
	}
	if len(extra) > 1 {
		proxyPort = extra[1]
	}
	if len(extra) > 2 {
		csgPort = extra[2]
	}

	socks, err := s.ScanProcessEstablishedSockets(pid)
	if err != nil {
		return 0, false, err
	}

	matchMap := make(map[string]bool)
	for _, ds := range downstreams {
		ip := ds.IP
		if ip == "127.0.0.1" || ip == "localhost" {
			matchMap[fmt.Sprintf("127.0.0.1:%d", ds.Port)] = true
		} else {
			matchMap[fmt.Sprintf("%s:%d", ds.IP, ds.Port)] = true
		}
	}

	count := 0
	for _, sock := range socks {
		// 1. 排除入站连接 (本地端口等于自身监听端口)
		if listenPort > 0 && sock.LocalPort == listenPort {
			continue
		}

		// 2. 排除已受 EgressProxy 接管的代理连接 (对端为 127.0.0.1:proxyPort)
		if proxyPort > 0 && (sock.RemIP == "127.0.0.1" || sock.RemIP == "localhost") && sock.RemPort == proxyPort {
			continue
		}

		// 3. 排除 CSG dlink 控制面连接（非业务数据面出站连接）
		if csgPort > 0 && sock.RemPort == csgPort {
			continue
		}

		// 4. 统计未受代理的直连出站长连接
		if len(downstreams) == 0 {
			if sock.RemPort >= 31800 && sock.RemPort <= 31900 {
				continue
			}
			count++
		} else {
			key := fmt.Sprintf("%s:%d", sock.RemIP, sock.RemPort)
			if matchMap[key] {
				count++
			}
		}
	}

	return count, count > 0, nil
}

// FindPeerPIDForLocalPort 给定本地连接对端临时端口，反查宿主机上所属同机进程 PID
func (s *ProcScanner) FindPeerPIDForLocalPort(localPort uint16) (uint32, error) {
	tcpPath := filepath.Join(s.root, "net", "tcp")
	f, err := os.Open(tcpPath)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	var targetInode string
	scanner := bufio.NewScanner(f)
	if scanner.Scan() {
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) < 10 {
				continue
			}
			port, err := parseHexPort(fields[1])
			if err == nil && port == localPort {
				targetInode = fields[9]
				break
			}
		}
	}

	if targetInode == "" || targetInode == "0" {
		return 0, nil
	}

	entries, err := os.ReadDir(s.root)
	if err != nil {
		return 0, err
	}

	targetPattern := fmt.Sprintf("socket:[%s]", targetInode)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pidNum, err := strconv.ParseUint(entry.Name(), 10, 32)
		if err != nil {
			continue
		}
		pid := uint32(pidNum)

		fdDir := filepath.Join(s.root, entry.Name(), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			linkTarget, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err == nil && linkTarget == targetPattern {
				return pid, nil
			}
		}
	}

	return 0, nil
}

func (s *ProcScanner) readCmdline(pid uint32) string {
	cmdPath := filepath.Join(s.root, strconv.FormatUint(uint64(pid), 10), "cmdline")
	data, err := os.ReadFile(cmdPath)
	if err != nil {
		return ""
	}
	// /proc/<pid>/cmdline 以 \0 分隔
	parts := bytes.Split(data, []byte{0})
	var strParts []string
	for _, p := range parts {
		if len(p) > 0 {
			strParts = append(strParts, string(p))
		}
	}
	return strings.Join(strParts, " ")
}

func (s *ProcScanner) readExeName(pid uint32) string {
	exePath := filepath.Join(s.root, strconv.FormatUint(uint64(pid), 10), "exe")
	target, err := os.Readlink(exePath)
	if err == nil && target != "" {
		cleaned := strings.TrimSpace(strings.TrimSuffix(target, " (deleted)"))
		if cleaned != "" {
			return filepath.Base(cleaned)
		}
	}

	commPath := filepath.Join(s.root, strconv.FormatUint(uint64(pid), 10), "comm")
	data, err := os.ReadFile(commPath)
	if err == nil {
		return strings.TrimSpace(string(data))
	}
	return ""
}

func (s *ProcScanner) readExePath(pid uint32, cmdline string) string {
	exeLink := filepath.Join(s.root, strconv.FormatUint(uint64(pid), 10), "exe")
	if target, err := os.Readlink(exeLink); err == nil {
		if cleaned := cleanProcPath(target); cleaned != "" {
			return cleaned
		}
	}
	fields := strings.Fields(cmdline)
	if len(fields) > 0 {
		if first := cleanProcPath(strings.Trim(fields[0], `"'`)); first != "" {
			return first
		}
	}
	return ""
}

func (s *ProcScanner) readWorkDir(pid uint32) string {
	cwdLink := filepath.Join(s.root, strconv.FormatUint(uint64(pid), 10), "cwd")
	if target, err := os.Readlink(cwdLink); err == nil {
		return cleanProcPath(target)
	}
	return ""
}

// parseHexPort 从 "0100007F:0050" 格式提取端口 80
func parseHexPort(addrStr string) (uint16, error) {
	parts := strings.Split(addrStr, ":")
	if len(parts) != 2 {
		return 0, fmt.Errorf("非法地址格式: %s", addrStr)
	}
	p, err := strconv.ParseUint(parts[1], 16, 16)
	if err != nil {
		return 0, err
	}
	return uint16(p), nil
}

// parseHexAddr 从 "0100007F:1F90" 提取 IP 和 端口
func parseHexAddr(addrStr string) (string, uint16, error) {
	parts := strings.Split(addrStr, ":")
	if len(parts) != 2 {
		return "", 0, fmt.Errorf("非法地址格式: %s", addrStr)
	}

	port, err := strconv.ParseUint(parts[1], 16, 16)
	if err != nil {
		return "", 0, err
	}

	ipBytes, err := hex.DecodeString(parts[0])
	if err != nil || len(ipBytes) != 4 {
		return "", 0, fmt.Errorf("解码 IP 失败: %s", parts[0])
	}

	// /proc/net/tcp 中 IPv4 为小端序 (Little-Endian)
	ip := net.IPv4(ipBytes[3], ipBytes[2], ipBytes[1], ipBytes[0]).String()
	return ip, uint16(port), nil
}

// Ensure interface check or helper exports
var _ io.Closer = (*os.File)(nil)
