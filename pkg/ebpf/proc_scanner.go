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
	"syscall"

	"code-contract/pkg/agentproto"
)

// DefaultProcRoot 默认 /proc 根目录
const DefaultProcRoot = "/proc"

// CommUIDWildcard 表示 target_comms_map 中不限 UID 的通配键
const CommUIDWildcard uint32 = 0xFFFFFFFF

// ProcScanner 负责以只读方式解析 /proc 文件系统 (零 os/exec 依赖)
type ProcScanner struct {
	root       string
	rootPath   string
	localIPsFn func() map[string]bool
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

// SetLocalIPsFunc 注入本机网卡 IPv4 集合获取函数（用于单测隔离真实网卡地址）
func (s *ProcScanner) SetLocalIPsFunc(fn func() map[string]bool) {
	if s == nil {
		return
	}
	s.localIPsFn = fn
}

func normalizeIPv4String(raw string) string {
	ip := net.ParseIP(strings.TrimSpace(raw))
	if ip == nil {
		return ""
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ""
}

// IsLocalHostIP 判断给定 IP 是否属于本机（回环地址或本机网卡 IPv4 地址）
func (s *ProcScanner) IsLocalHostIP(ipStr string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	target := v4.String()
	if s != nil && s.localIPsFn != nil {
		return s.localIPsFn()[target]
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		var cand net.IP
		switch v := addr.(type) {
		case *net.IPNet:
			cand = v.IP
		case *net.IPAddr:
			cand = v.IP
		}
		if cv4 := cand.To4(); cv4 != nil && cv4.String() == target {
			return true
		}
	}
	return false
}

// ReadProcessName 读取指定 PID 的进程名（优先 /proc/<pid>/exe 基名，回退 /proc/<pid>/comm）
func (s *ProcScanner) ReadProcessName(pid uint32) string {
	if s == nil || pid == 0 {
		return ""
	}
	return s.readExeName(pid)
}

// cleanProcPath 清洗 /proc/<pid>/exe 或 cwd 的路径字符串（去除 " (deleted)" 后缀并做 Clean）
func cleanProcPath(raw string) string {
	return agentproto.NormalizePathPrefix(raw)
}

// NormalizePathPrefix 规范化环境 ROOT 路径前缀（仅保留合法绝对路径）
func NormalizePathPrefix(raw string) string {
	return agentproto.NormalizePathPrefix(raw)
}

// PathWithinPrefix 判断候选绝对路径是否归属 prefix 目录或其本身（严格目录边界）
func PathWithinPrefix(candidate, prefix string) bool {
	return agentproto.PathWithinPrefix(candidate, prefix)
}

// MatchPathPrefix 判断进程路径元数据（exePath/workDir/cmdline）是否匹配指定 ROOT 路径前缀
func MatchPathPrefix(prefix, exePath, workDir, cmdline string) bool {
	return agentproto.MatchPathPrefix(prefix, exePath, workDir, cmdline)
}

// InferProcessLaunchPath 从 exePath / workDir / cmdline 中推导稳定的进程启动路径（用于单环境锚定）
func InferProcessLaunchPath(exePath, workDir, cmdline string) string {
	return agentproto.InferProcessLaunchPath(exePath, workDir, cmdline)
}

// CommonPathPrefix 提取多实例路径的公共目录前缀（至少保留 2 级深度，避免退化为 "/" 或 "/opt" 等系统顶层目录）
func CommonPathPrefix(paths []string) string {
	return agentproto.CommonPathPrefix(paths)
}

// PIDExists 检查目标 PID 在 procfs 下是否存活
func (s *ProcScanner) PIDExists(pid uint32) bool {
	if pid == 0 {
		return false
	}
	info, err := os.Stat(filepath.Join(s.root, strconv.FormatUint(uint64(pid), 10)))
	return err == nil && info.IsDir()
}

// ListenSocket 描述目标进程自有的 TCP_LISTEN 套接字 (ADR-37)
type ListenSocket struct {
	IP    string
	Port  uint16
	Inode string
}

// ReadProcessMeta 读取目标 PID 的路径元数据 (exePath, workDir, cmdline)
func (s *ProcScanner) ReadProcessMeta(pid uint32) (exePath, workDir, cmdline string) {
	if s == nil || pid == 0 {
		return "", "", ""
	}
	cmdline = s.readCmdline(pid)
	exePath = s.readExePath(pid, cmdline)
	workDir = s.readWorkDir(pid)
	return exePath, workDir, cmdline
}

// isWildcardIP 判断是否为通配监听地址（空、"0.0.0.0" 或 "::"）
func isWildcardIP(ip string) bool {
	trimmed := strings.TrimSpace(ip)
	return trimmed == "" || trimmed == "0.0.0.0" || trimmed == "::"
}

// openProcNetPair 打开进程级或全局 /proc/net/<proto> 文件列表（兼容 IPv4 tcp 与 IPv6 tcp6）
func (s *ProcScanner) openProcNetFiles(pid uint32, protos ...string) ([]*os.File, error) {
	var files []*os.File
	var firstErr error
	for _, proto := range protos {
		var f *os.File
		var err error
		if pid > 0 {
			pidPath := filepath.Join(s.root, strconv.FormatUint(uint64(pid), 10), "net", proto)
			f, err = os.Open(pidPath)
			if err != nil {
				globalPath := filepath.Join(s.root, "net", proto)
				f, err = os.Open(globalPath)
			}
		} else {
			globalPath := filepath.Join(s.root, "net", proto)
			f, err = os.Open(globalPath)
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		files = append(files, f)
	}
	if len(files) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return files, nil
}

// ScanProcessListenSockets 读取 /proc/<pid>/fd 与 /proc/<pid>/net/{tcp,tcp6}（回退 /proc/net/{tcp,tcp6}）返回该进程自有的 TCP_LISTEN 套接字
func (s *ProcScanner) ScanProcessListenSockets(pid uint32) ([]ListenSocket, error) {
	if s == nil || pid == 0 {
		return nil, nil
	}
	fdDir := filepath.Join(s.root, strconv.FormatUint(uint64(pid), 10), "fd")
	entries, err := os.ReadDir(fdDir)
	if err != nil {
		return nil, err
	}

	inodes := make(map[string]struct{})
	for _, entry := range entries {
		linkTarget, lErr := os.Readlink(filepath.Join(fdDir, entry.Name()))
		if lErr != nil {
			continue
		}
		if strings.HasPrefix(linkTarget, "socket:[") && strings.HasSuffix(linkTarget, "]") {
			inode := linkTarget[8 : len(linkTarget)-1]
			if inode != "" && inode != "0" {
				inodes[inode] = struct{}{}
			}
		}
	}
	if len(inodes) == 0 {
		return nil, nil
	}

	files, err := s.openProcNetFiles(pid, "tcp", "tcp6")
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, f := range files {
			_ = f.Close()
		}
	}()

	var sockets []ListenSocket
	seenInodes := make(map[string]struct{})
	for _, f := range files {
		scanner := bufio.NewScanner(f)
		if scanner.Scan() {
			for scanner.Scan() {
				line := strings.TrimSpace(scanner.Text())
				fields := strings.Fields(line)
				if len(fields) < 10 || fields[3] != "0A" {
					continue
				}
				inode := fields[9]
				if _, ok := inodes[inode]; !ok {
					continue
				}
				if _, dup := seenInodes[inode]; dup {
					continue
				}
				localIP, localPort, pErr := parseHexAddr(fields[1])
				if pErr != nil || localPort == 0 {
					continue
				}
				seenInodes[inode] = struct{}{}
				sockets = append(sockets, ListenSocket{
					IP:    localIP,
					Port:  localPort,
					Inode: inode,
				})
			}
		}
		if err := scanner.Err(); err != nil {
			return nil, err
		}
	}
	return sockets, nil
}

// PIDListensOn 核验目标 PID 是否确有监听 targetPort（若 targetIP 非空且 socket 非通配 0.0.0.0/:: 则要求 IP 匹配）。
// readable 为 false 表示 /proc/<pid>/fd 或 net/{tcp,tcp6} 不可读（如无权限或测试最小化伪造 proc），调用方可按需降级。
func (s *ProcScanner) PIDListensOn(pid uint32, targetIP string, targetPort uint16) (matchedIP string, matched bool, readable bool) {
	if s == nil || pid == 0 || targetPort == 0 {
		return "", false, false
	}
	socks, err := s.ScanProcessListenSockets(pid)
	if err != nil {
		return "", false, false
	}
	// 若 pid/net/{tcp,tcp6} 与 /proc/net/{tcp,tcp6} 均无任何内容，仅当 fd 目录存在且存在至少一个 net 文件时视为可读
	if len(socks) == 0 {
		hasNetFile := false
		for _, proto := range []string{"tcp", "tcp6"} {
			pidNet := filepath.Join(s.root, strconv.FormatUint(uint64(pid), 10), "net", proto)
			globalNet := filepath.Join(s.root, "net", proto)
			if _, err1 := os.Stat(pidNet); err1 == nil {
				hasNetFile = true
				break
			}
			if _, err2 := os.Stat(globalNet); err2 == nil {
				hasNetFile = true
				break
			}
		}
		if !hasNetFile {
			return "", false, false
		}
		return "", false, true
	}

	targetIP = strings.TrimSpace(targetIP)
	wildcardMatchIP := ""
	for _, sock := range socks {
		if sock.Port != targetPort {
			continue
		}
		if isWildcardIP(sock.IP) {
			if wildcardMatchIP == "" {
				wildcardMatchIP = sock.IP
			}
			continue
		}
		if isWildcardIP(targetIP) || sock.IP == targetIP {
			return sock.IP, true, true
		}
	}
	if wildcardMatchIP != "" {
		return wildcardMatchIP, true, true
	}
	return "", false, true
}

// ScanListenProcesses 扫描当前宿主机所有处于 TCP_LISTEN 状态的进程（同时覆盖 IPv4 /proc/net/tcp 与 IPv6 /proc/net/tcp6）
func (s *ProcScanner) ScanListenProcesses() ([]agentproto.DiscoveredProcess, error) {
	// 1. 读取 /proc/net/tcp 与 /proc/net/tcp6
	files, err := s.openProcNetFiles(0, "tcp", "tcp6")
	if err != nil {
		tcpPath := filepath.Join(s.root, "net", "tcp")
		return nil, fmt.Errorf("打开 %s 失败: %w", tcpPath, err)
	}
	defer func() {
		for _, f := range files {
			_ = f.Close()
		}
	}()

	type listenEndpoint struct {
		ip   string
		port uint16
	}
	// inode -> listenEndpoint
	listenInodes := make(map[string]listenEndpoint)
	for _, f := range files {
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
				ip, port, err := parseHexAddr(fields[1])
				if err != nil || port == 0 {
					continue
				}
				inode := fields[9]
				listenInodes[inode] = listenEndpoint{ip: ip, port: port}
			}
		}
		if err := scanner.Err(); err != nil {
			return nil, fmt.Errorf("读取 %s 失败: %w", f.Name(), err)
		}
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
	seenPIDPort := make(map[string]int)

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
				if ep, exists := listenInodes[inode]; exists {
					dedupKey := fmt.Sprintf("%d:%d", pid, ep.port)
					if idx, dup := seenPIDPort[dedupKey]; dup {
						// 同 PID 同端口有多个 socket 时优先保留非通配具体网卡 IP
						if isWildcardIP(results[idx].ListenIP) && !isWildcardIP(ep.ip) {
							results[idx].ListenIP = ep.ip
						} else if results[idx].ListenIP == "" && ep.ip != "" {
							results[idx].ListenIP = ep.ip
						}
						continue
					}

					cmdline := s.readCmdline(pid)
					exeName := s.readExeName(pid)
					exePath := s.readExePath(pid, cmdline)
					workDir := s.readWorkDir(pid)
					if s.rootPath != "" && !MatchPathPrefix(s.rootPath, exePath, workDir, cmdline) {
						continue
					}

					seenPIDPort[dedupKey] = len(results)
					results = append(results, agentproto.DiscoveredProcess{
						PID:        pid,
						ListenIP:   ep.ip,
						ListenPort: ep.port,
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

// PIDMatchesCmdAndRoot 校验目标 PID 是否存活、满足环境 RootPath 边界且匹配 cmdPattern（若非空）
func (s *ProcScanner) PIDMatchesCmdAndRoot(pid uint32, cmdPattern, rootPath string) bool {
	if !s.PIDMatchesRootPath(pid, rootPath) {
		return false
	}
	cmdPattern = strings.TrimSpace(cmdPattern)
	if cmdPattern == "" {
		return true
	}
	cmdline := s.readCmdline(pid)
	exePath := s.readExePath(pid, cmdline)
	exeName := s.readExeName(pid)
	workDir := s.readWorkDir(pid)
	commBytes, _ := os.ReadFile(filepath.Join(s.root, strconv.FormatUint(uint64(pid), 10), "comm"))
	commName := strings.TrimSpace(string(commBytes))
	return strings.Contains(cmdline, cmdPattern) ||
		strings.Contains(exePath, cmdPattern) ||
		strings.Contains(exeName, cmdPattern) ||
		strings.Contains(workDir, cmdPattern) ||
		(commName != "" && strings.Contains(commName, cmdPattern))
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

	files, err := s.openProcNetFiles(pid, "tcp", "tcp6")
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, f := range files {
			_ = f.Close()
		}
	}()

	var sockets []EstablishedSocket
	seenInodes := make(map[string]struct{})
	for _, f := range files {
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
				if _, dup := seenInodes[inode]; dup {
					continue
				}
				localIP, localPort, err := parseHexAddr(fields[1])
				if err != nil {
					continue
				}
				remIP, remPort, err := parseHexAddr(fields[2])
				if err != nil {
					continue
				}
				seenInodes[inode] = struct{}{}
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
	}
	return sockets, nil
}

// DiagnoseEstablishedConns 诊断目标进程当前存量已建立长连接数 (A-01, F-08, ADR-11)
// 基于 /proc/<pid>/fd 自有 Inode 精准诊断，排除全部自有入站监听端口、自连豁免端口与 127.0.0.1:proxyPort 已代理连接
// 若 downstreams 为空，统计该进程全部未代理直连出站连接；若指定 downstreams，按目标端点集精准匹配
func (s *ProcScanner) DiagnoseEstablishedConns(pid uint32, downstreams []agentproto.DownstreamEndpoint, extra ...uint16) (int, bool, error) {
	count, needRec, _, err := s.DiagnoseEstablishedConnsDetail(pid, downstreams, extra...)
	return count, needRec, err
}

// DiagnoseEstablishedConnsDetail 在 DiagnoseEstablishedConns 基础上返回最多 3 个去重直连对端样例 (ip:port) 供排障透出
func (s *ProcScanner) DiagnoseEstablishedConnsDetail(pid uint32, downstreams []agentproto.DownstreamEndpoint, extra ...uint16) (int, bool, []string, error) {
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
		return 0, false, nil, err
	}

	ownListenPorts := make(map[uint16]bool)
	if listenPort > 0 {
		ownListenPorts[listenPort] = true
	}
	if listenSocks, lErr := s.ScanProcessListenSockets(pid); lErr == nil {
		for _, ls := range listenSocks {
			if ls.Port > 0 {
				ownListenPorts[ls.Port] = true
			}
		}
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
	var samplePeers []string
	seenPeers := make(map[string]struct{})
	recordPeer := func(ip string, port uint16) {
		if len(samplePeers) >= 3 {
			return
		}
		peer := fmt.Sprintf("%s:%d", ip, port)
		if _, exists := seenPeers[peer]; !exists {
			seenPeers[peer] = struct{}{}
			samplePeers = append(samplePeers, peer)
		}
	}

	for _, sock := range socks {
		// 1. 排除全部自有监听端口的入站连接（含未显式登记的管理/内部监听端口）
		if ownListenPorts[sock.LocalPort] {
			continue
		}

		// 1b. 与内核 cros_connect4 豁免规则对称：排除目的端口等于自身监听端口的自连连接
		if listenPort > 0 && sock.RemPort == listenPort {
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
			recordPeer(sock.RemIP, sock.RemPort)
		} else {
			key := fmt.Sprintf("%s:%d", sock.RemIP, sock.RemPort)
			if matchMap[key] {
				count++
				recordPeer(sock.RemIP, sock.RemPort)
			}
		}
	}

	return count, count > 0, samplePeers, nil
}

// FindPeerPIDForLocalPort 给定本地连接对端临时端口，反查宿主机上所属同机进程 PID
func (s *ProcScanner) FindPeerPIDForLocalPort(localPort uint16) (uint32, error) {
	files, err := s.openProcNetFiles(0, "tcp", "tcp6")
	if err != nil {
		return 0, err
	}
	defer func() {
		for _, f := range files {
			_ = f.Close()
		}
	}()

	var targetInode string
	for _, f := range files {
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
		if targetInode != "" && targetInode != "0" {
			break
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

// ScanProcessSocketByFD 按目标进程 PID 与 FD 编号反查 TCP_ESTABLISHED 套接字四元组与 inode
func (s *ProcScanner) ScanProcessSocketByFD(pid uint32, fd int32) (EstablishedSocket, bool) {
	if s == nil || pid == 0 || fd < 0 {
		return EstablishedSocket{}, false
	}
	fdLink := filepath.Join(s.root, strconv.FormatUint(uint64(pid), 10), "fd", strconv.FormatInt(int64(fd), 10))
	linkTarget, err := os.Readlink(fdLink)
	if err != nil || !strings.HasPrefix(linkTarget, "socket:[") || !strings.HasSuffix(linkTarget, "]") {
		return EstablishedSocket{}, false
	}
	inode := linkTarget[8 : len(linkTarget)-1]
	if inode == "" || inode == "0" {
		return EstablishedSocket{}, false
	}

	files, err := s.openProcNetFiles(pid, "tcp", "tcp6")
	if err != nil {
		return EstablishedSocket{}, false
	}
	defer func() {
		for _, f := range files {
			_ = f.Close()
		}
	}()

	for _, f := range files {
		scanner := bufio.NewScanner(f)
		if scanner.Scan() { // 跳过标题行
			for scanner.Scan() {
				fields := strings.Fields(scanner.Text())
				if len(fields) < 10 {
					continue
				}
				if fields[3] != "01" || fields[9] != inode {
					continue
				}
				localIP, localPort, lErr := parseHexAddr(fields[1])
				if lErr != nil {
					continue
				}
				remIP, remPort, rErr := parseHexAddr(fields[2])
				if rErr != nil {
					continue
				}
				return EstablishedSocket{
					FD:        fd,
					Inode:     inode,
					LocalIP:   localIP,
					LocalPort: localPort,
					RemIP:     remIP,
					RemPort:   remPort,
				}, true
			}
		}
	}
	return EstablishedSocket{}, false
}

// FindPeerProcessForTuple 依据服务端视角四元组精确反查同机客户端进程 PID 与可执行文件名
func (s *ProcScanner) FindPeerProcessForTuple(serverLocalIP string, serverLocalPort uint16, clientRemIP string, clientRemPort uint16, excludePID uint32) (uint32, string, error) {
	if s == nil || serverLocalPort == 0 || clientRemPort == 0 {
		return 0, "", nil
	}
	srvIP := normalizeIPv4String(serverLocalIP)
	cliIP := normalizeIPv4String(clientRemIP)
	if srvIP == "" || cliIP == "" {
		return 0, "", nil
	}

	files, err := s.openProcNetFiles(excludePID, "tcp", "tcp6")
	if err != nil {
		return 0, "", err
	}
	defer func() {
		for _, f := range files {
			_ = f.Close()
		}
	}()

	var targetInode string
	for _, f := range files {
		scanner := bufio.NewScanner(f)
		if scanner.Scan() { // 跳过标题行
			for scanner.Scan() {
				fields := strings.Fields(scanner.Text())
				if len(fields) < 10 || fields[3] != "01" {
					continue
				}
				localIP, localPort, lErr := parseHexAddr(fields[1])
				if lErr != nil {
					continue
				}
				remIP, remPort, rErr := parseHexAddr(fields[2])
				if rErr != nil {
					continue
				}
				if localPort == clientRemPort && remPort == serverLocalPort &&
					normalizeIPv4String(localIP) == cliIP && normalizeIPv4String(remIP) == srvIP {
					targetInode = fields[9]
					break
				}
			}
		}
		if targetInode != "" && targetInode != "0" {
			break
		}
	}

	if targetInode == "" || targetInode == "0" {
		return 0, "", nil
	}

	entries, err := os.ReadDir(s.root)
	if err != nil {
		return 0, "", err
	}

	targetPattern := fmt.Sprintf("socket:[%s]", targetInode)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pidNum, pErr := strconv.ParseUint(entry.Name(), 10, 32)
		if pErr != nil {
			continue
		}
		pid := uint32(pidNum)
		if excludePID > 0 && pid == excludePID {
			continue
		}
		fdDir := filepath.Join(s.root, entry.Name(), "fd")
		fds, fErr := os.ReadDir(fdDir)
		if fErr != nil {
			continue
		}
		for _, fd := range fds {
			linkTarget, rErr := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if rErr == nil && linkTarget == targetPattern {
				return pid, s.readExeName(pid), nil
			}
		}
	}

	return 0, "", nil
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

// parseHexAddr 从 "0100007F:1F90" (IPv4) 或 "0000000000000000FFFF0000505C1D0A:438A" (IPv6) 提取 IP 和 端口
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
	if err != nil {
		return "", 0, fmt.Errorf("解码 IP 失败: %s", parts[0])
	}

	switch len(ipBytes) {
	case 4:
		// /proc/net/tcp 中 IPv4 为小端序 (Little-Endian)
		ip := net.IPv4(ipBytes[3], ipBytes[2], ipBytes[1], ipBytes[0]).String()
		return ip, uint16(port), nil
	case 16:
		// /proc/net/tcp6 为 4 个 32-bit 小端整数（每 4 字节单独字节序反转）
		beBytes := make([]byte, 16)
		for w := 0; w < 4; w++ {
			off := w * 4
			beBytes[off+0] = ipBytes[off+3]
			beBytes[off+1] = ipBytes[off+2]
			beBytes[off+2] = ipBytes[off+1]
			beBytes[off+3] = ipBytes[off+0]
		}
		ip := net.IP(beBytes)
		if v4 := ip.To4(); v4 != nil {
			return v4.String(), uint16(port), nil
		}
		if ip.IsUnspecified() {
			return "::", uint16(port), nil
		}
		return ip.String(), uint16(port), nil
	default:
		return "", 0, fmt.Errorf("解码 IP 失败: %s", parts[0])
	}
}

func truncateComm(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) > 15 {
		s = s[:15]
	}
	return s
}

func isGenericComm(comm string) bool {
	lower := strings.ToLower(strings.TrimSpace(comm))
	if len(lower) < 2 {
		return true
	}
	if strings.HasPrefix(lower, "python") {
		return true
	}
	switch lower {
	case "sh", "bash", "dash", "zsh", "ash", "ksh", "csh", "tcsh", "fish",
		"java", "javaw", "node", "nodejs", "perl", "ruby", "env", "sudo", "su", "systemd":
		return true
	default:
		return false
	}
}

// ReadProcessCommAndUID 读取指定 PID 的内核 comm（最长 15 字节）与真实 UID
func (s *ProcScanner) ReadProcessCommAndUID(pid uint32) (comm string, uid uint32, hasUID bool) {
	if s == nil || pid == 0 {
		return "", 0, false
	}
	pidStr := strconv.FormatUint(uint64(pid), 10)
	if data, err := os.ReadFile(filepath.Join(s.root, pidStr, "comm")); err == nil {
		comm = truncateComm(string(data))
	}
	if comm == "" {
		comm = truncateComm(s.readExeName(pid))
	}

	if data, err := os.ReadFile(filepath.Join(s.root, pidStr, "status")); err == nil {
		scanner := bufio.NewScanner(bytes.NewReader(data))
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "Uid:") {
				fields := strings.Fields(strings.TrimPrefix(line, "Uid:"))
				if len(fields) > 0 {
					if v, pErr := strconv.ParseUint(fields[0], 10, 32); pErr == nil {
						return comm, uint32(v), true
					}
				}
				break
			}
		}
	}
	if info, err := os.Stat(filepath.Join(s.root, pidStr)); err == nil {
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			return comm, st.Uid, true
		}
	}
	return comm, 0, false
}

// InferCommAndUIDForSpec 为目标监控规格推导内核态 target_comms_map 使用的 (comm, uid) 键。
// 对通用解释器（sh/bash/java/python 等）、正则 CmdPattern 或过短名称返回 ok=false，防止误劫持无关进程。
func (s *ProcScanner) InferCommAndUIDForSpec(pids []uint32, spec agentproto.ProcessMonitorSpec, effectiveRoot string) (comm string, uid uint32, ok bool) {
	for _, pid := range pids {
		c, u, hasU := s.ReadProcessCommAndUID(pid)
		if c != "" && !isGenericComm(c) {
			if !hasU {
				u = CommUIDWildcard
			}
			return c, u, true
		}
	}

	uid = CommUIDWildcard
	if effectiveRoot != "" {
		if info, err := os.Stat(effectiveRoot); err == nil {
			if st, stOK := info.Sys().(*syscall.Stat_t); stOK {
				uid = st.Uid
			}
			if !info.IsDir() {
				cand := truncateComm(filepath.Base(effectiveRoot))
				if !isGenericComm(cand) {
					return cand, uid, true
				}
			}
		}
	}

	pat := strings.TrimSpace(spec.CmdPattern)
	if pat == "" || strings.HasPrefix(pat, "re:") {
		return "", 0, false
	}
	for _, tok := range strings.Fields(pat) {
		cleaned := strings.Trim(tok, `"'`)
		if cleaned == "" || strings.HasPrefix(cleaned, "-") {
			continue
		}
		cand := truncateComm(filepath.Base(cleaned))
		if !isGenericComm(cand) {
			return cand, uid, true
		}
		break
	}
	return "", 0, false
}

// Ensure interface check or helper exports
var _ io.Closer = (*os.File)(nil)
