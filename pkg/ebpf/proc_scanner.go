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

// ScanProcessListenSockets 读取 /proc/<pid>/fd 与 /proc/<pid>/net/tcp（回退 /proc/net/tcp）返回该进程自有的 TCP_LISTEN 套接字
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

	var sockets []ListenSocket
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
			localIP, localPort, pErr := parseHexAddr(fields[1])
			if pErr != nil || localPort == 0 {
				continue
			}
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
	return sockets, nil
}

// PIDListensOn 核验目标 PID 是否确有监听 targetPort（若 targetIP 非空且 socket 非 0.0.0.0 则要求 IP 匹配）。
// readable 为 false 表示 /proc/<pid>/fd 或 net/tcp 不可读（如无权限或测试最小化伪造 proc），调用方可按需降级。
func (s *ProcScanner) PIDListensOn(pid uint32, targetIP string, targetPort uint16) (matchedIP string, matched bool, readable bool) {
	if s == nil || pid == 0 || targetPort == 0 {
		return "", false, false
	}
	socks, err := s.ScanProcessListenSockets(pid)
	if err != nil {
		return "", false, false
	}
	// 若 pid/net/tcp 与 /proc/net/tcp 均无任何内容，仅当 fd 目录存在时视为可读
	if len(socks) == 0 {
		// 检查是否存在至少一个 net/tcp 文件
		pidNetTCP := filepath.Join(s.root, strconv.FormatUint(uint64(pid), 10), "net", "tcp")
		globalNetTCP := filepath.Join(s.root, "net", "tcp")
		if _, err1 := os.Stat(pidNetTCP); err1 != nil {
			if _, err2 := os.Stat(globalNetTCP); err2 != nil {
				return "", false, false
			}
		}
		return "", false, true
	}

	targetIP = strings.TrimSpace(targetIP)
	wildcardMatch := false
	for _, sock := range socks {
		if sock.Port != targetPort {
			continue
		}
		if sock.IP == "0.0.0.0" {
			wildcardMatch = true
			continue
		}
		if targetIP == "" || targetIP == "0.0.0.0" || sock.IP == targetIP {
			return sock.IP, true, true
		}
	}
	if wildcardMatch {
		return "0.0.0.0", true, true
	}
	return "", false, true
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

	type listenEndpoint struct {
		ip   string
		port uint16
	}
	// inode -> listenEndpoint
	listenInodes := make(map[string]listenEndpoint)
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
						if results[idx].ListenIP == "" || results[idx].ListenIP == "0.0.0.0" {
							if ep.ip != "" && ep.ip != "0.0.0.0" {
								results[idx].ListenIP = ep.ip
							}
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
