// Package csg implements dual-layer CSG endpoint discovery, L1+L2 process/topology
// fusion, and three-mode CSG simulation for replay on the Agent data plane.
package csg

import (
	"bufio"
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
	"code-contract/pkg/ebpf"
)

const (
	DefaultCSGPortMin uint16 = 31800
	DefaultCSGPortMax uint16 = 31900
)

// LocateOptions controls multi-tenant CSG endpoint discovery priority.
type LocateOptions struct {
	CLICSGAddrs []string
	EnvCSGAddr  string
	ProcRoot    string
	RootPath    string
	PortMin     uint16
	PortMax     uint16
}

// ParseCSGAddr extracts a normalized IPv4 address and TCP port from <ip>:<port>,
// ipv4:<ip>:<port>, or tcp://ipv4:<ip>:<port>.
func ParseCSGAddr(raw string) (string, uint16, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", 0, false
	}
	s = strings.TrimPrefix(s, "tcp://")
	s = strings.TrimPrefix(s, "ipv4:")
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return "", 0, false
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil {
		return "", 0, false
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p <= 0 || p > 65535 {
		return "", 0, false
	}
	return ip.To4().String(), uint16(p), true
}

// LocateCSGEndpoints returns candidate CSG dlink endpoints ordered by authority:
// CLI flag > CONTRACT_AGENT_CSG_ADDR env > /proc/net/tcp LISTEN [31800,31900] > ESTABLISHED [31800,31900].
// G-9 (ADR-37): PROC_LISTEN must be admitted before PROC_ESTABLISHED so DophiServer's PID/WorkDir/ExePath
// is never overwritten by a client socket's metadata, and explicit CLI/ENV endpoints inherit matching LISTEN metadata.
func LocateCSGEndpoints(opts LocateOptions) ([]agentproto.CSGEndpointInfo, error) {
	if opts.ProcRoot == "" {
		opts.ProcRoot = "/proc"
	}
	if opts.PortMin == 0 {
		opts.PortMin = DefaultCSGPortMin
	}
	if opts.PortMax == 0 {
		opts.PortMax = DefaultCSGPortMax
	}
	if opts.EnvCSGAddr == "" {
		opts.EnvCSGAddr = os.Getenv("CONTRACT_AGENT_CSG_ADDR")
	}

	var result []agentproto.CSGEndpointInfo
	seenIdx := make(map[string]int)
	addUnique := func(ep agentproto.CSGEndpointInfo) {
		key := ep.Addr()
		if key == "" {
			return
		}
		if idx, exists := seenIdx[key]; exists {
			// 当已有条目为 CLI_FLAG / ENV 且缺少进程元数据时，允许 PROC_LISTEN 补齐归属元数据 (保留原 Source)
			if ep.Source == "PROC_LISTEN" && result[idx].PID == 0 && result[idx].WorkDir == "" && result[idx].ExePath == "" {
				result[idx].PID = ep.PID
				result[idx].ExeName = ep.ExeName
				result[idx].ExePath = ep.ExePath
				result[idx].WorkDir = ep.WorkDir
				result[idx].Cmdline = ep.Cmdline
			}
			return
		}
		seenIdx[key] = len(result)
		result = append(result, ep)
	}

	for _, raw := range opts.CLICSGAddrs {
		for _, part := range strings.Split(raw, ",") {
			if ip, port, ok := ParseCSGAddr(part); ok {
				addUnique(agentproto.CSGEndpointInfo{
					ListenIP:   ip,
					ListenPort: port,
					Source:     "CLI_FLAG",
				})
			}
		}
	}

	if opts.EnvCSGAddr != "" {
		for _, part := range strings.Split(opts.EnvCSGAddr, ",") {
			if ip, port, ok := ParseCSGAddr(part); ok {
				addUnique(agentproto.CSGEndpointInfo{
					ListenIP:   ip,
					ListenPort: port,
					Source:     "ENV",
				})
			}
		}
	}

	estab, listen, err := scanProcNetTCPForCSG(opts.ProcRoot, opts.PortMin, opts.PortMax)
	if err != nil {
		// /proc may be unavailable on non-Linux hosts if explicit flags/env were supplied;
		// only surface error when no explicit endpoints exist.
		if len(result) == 0 {
			return nil, err
		}
		return result, nil
	}

	rootPrefix := ebpf.NormalizePathPrefix(opts.RootPath)
	matchesRoot := func(ep agentproto.CSGEndpointInfo) bool {
		if rootPrefix == "" {
			return true
		}
		if ep.ExePath == "" && ep.WorkDir == "" && ep.Cmdline == "" {
			return true
		}
		return ebpf.MatchPathPrefix(rootPrefix, ep.ExePath, ep.WorkDir, ep.Cmdline)
	}

	// G-9: PROC_LISTEN 优先于 PROC_ESTABLISHED 入队，确保保留 DophiServer 服务端工作目录与 PID
	sort.Slice(listen, func(i, j int) bool {
		if listen[i].ListenPort != listen[j].ListenPort {
			return listen[i].ListenPort < listen[j].ListenPort
		}
		return listen[i].ListenIP < listen[j].ListenIP
	})
	for _, ep := range listen {
		if !matchesRoot(ep) {
			continue
		}
		addUnique(ep)
	}

	sort.Slice(estab, func(i, j int) bool {
		if estab[i].ListenPort != estab[j].ListenPort {
			return estab[i].ListenPort < estab[j].ListenPort
		}
		return estab[i].ListenIP < estab[j].ListenIP
	})
	for _, ep := range estab {
		if !matchesRoot(ep) {
			continue
		}
		addUnique(ep)
	}

	return result, nil
}

// DeriveEndpointTenantRoot 从 CSG 端点对应 DophiServer 的 WorkDir / ExePath / Cmdline 推导规范化租户根路径 (ADR-37 D3)。
// 不硬编码目录层级，保证至少 2 级路径深度以避免退化为 "/" 或 "/home"。
func DeriveEndpointTenantRoot(ep agentproto.CSGEndpointInfo) string {
	hasMinDepth := func(p string) bool {
		cleaned := ebpf.NormalizePathPrefix(p)
		if cleaned == "" || cleaned == "/" {
			return false
		}
		parts := strings.Split(strings.TrimPrefix(cleaned, "/"), "/")
		return len(parts) >= 2
	}

	workDir := ebpf.NormalizePathPrefix(ep.WorkDir)
	exePath := ebpf.NormalizePathPrefix(ep.ExePath)
	if hasMinDepth(workDir) {
		if exePath != "" {
			exeDir := filepath.Dir(exePath)
			if common := agentproto.CommonPathPrefix([]string{workDir, exeDir}); hasMinDepth(common) {
				return common
			}
		}
		return workDir
	}

	if launch := agentproto.InferProcessLaunchPath(ep.ExePath, ep.WorkDir, ep.Cmdline); launch != "" {
		dir := filepath.Dir(launch)
		if hasMinDepth(dir) {
			return dir
		}
	}
	return ""
}

type procMeta struct {
	pid        uint32
	exeName    string
	exePath    string
	workDir    string
	cmdline    string
	loadedLibs []string
}

func scanProcNetTCPForCSG(procRoot string, portMin, portMax uint16) ([]agentproto.CSGEndpointInfo, []agentproto.CSGEndpointInfo, error) {
	type pendingSock struct {
		ip     string
		port   uint16
		inode  string
		listen bool
	}

	var pending []pendingSock
	neededInodes := make(map[string]struct{})
	var firstErr error
	openedAny := false

	for _, proto := range []string{"tcp", "tcp6"} {
		tcpPath := filepath.Join(procRoot, "net", proto)
		f, err := os.Open(tcpPath)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("open %s: %w", tcpPath, err)
			}
			continue
		}
		openedAny = true

		scanner := bufio.NewScanner(f)
		first := true
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if first {
				first = false
				continue
			}
			if line == "" {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 10 {
				continue
			}
			localAddr, remAddr, state, inode := fields[1], fields[2], fields[3], fields[9]
			switch state {
			case "01": // TCP_ESTABLISHED -> remote address in [portMin, portMax] indicates CSG server
				ip, port, ok := parseProcHexAddr(remAddr)
				if ok && port >= portMin && port <= portMax {
					if ip == "0.0.0.0" || ip == "::" {
						ip = "127.0.0.1"
					}
					pending = append(pending, pendingSock{ip: ip, port: port, inode: inode, listen: false})
					if inode != "" && inode != "0" {
						neededInodes[inode] = struct{}{}
					}
				}
			case "0A": // TCP_LISTEN -> local CSG port in [portMin, portMax]
				ip, port, ok := parseProcHexAddr(localAddr)
				if ok && port >= portMin && port <= portMax {
					if ip == "0.0.0.0" || ip == "::" {
						ip = "127.0.0.1"
					}
					pending = append(pending, pendingSock{ip: ip, port: port, inode: inode, listen: true})
					if inode != "" && inode != "0" {
						neededInodes[inode] = struct{}{}
					}
				}
			}
		}
		scanErr := scanner.Err()
		_ = f.Close()
		if scanErr != nil {
			return nil, nil, fmt.Errorf("scan %s: %w", tcpPath, scanErr)
		}
	}
	if !openedAny && firstErr != nil {
		return nil, nil, firstErr
	}

	inodeOwners := mapInodesToProcs(procRoot, neededInodes)
	var estab, listen []agentproto.CSGEndpointInfo
	for _, item := range pending {
		ep := agentproto.CSGEndpointInfo{
			ListenIP:   item.ip,
			ListenPort: item.port,
			Source:     "PROC_ESTABLISHED",
		}
		if item.listen {
			ep.Source = "PROC_LISTEN"
		}
		if owner, ok := inodeOwners[item.inode]; ok {
			ep.PID = owner.pid
			ep.ExeName = owner.exeName
			ep.ExePath = owner.exePath
			ep.WorkDir = owner.workDir
			ep.Cmdline = owner.cmdline
		}
		if item.listen {
			listen = append(listen, ep)
		} else {
			estab = append(estab, ep)
		}
	}
	return estab, listen, nil
}

func mapInodesToProcs(procRoot string, targetInodes map[string]struct{}) map[string]procMeta {
	out := make(map[string]procMeta)
	if len(targetInodes) == 0 {
		return out
	}
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid64, err := strconv.ParseUint(entry.Name(), 10, 32)
		if err != nil {
			continue
		}
		pid := uint32(pid64)
		pidDir := filepath.Join(procRoot, entry.Name())
		fdDir := filepath.Join(pidDir, "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		var meta *procMeta
		for _, fd := range fds {
			link, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err != nil {
				continue
			}
			if !strings.HasPrefix(link, "socket:[") || !strings.HasSuffix(link, "]") {
				continue
			}
			inode := link[len("socket:[") : len(link)-1]
			if _, ok := targetInodes[inode]; !ok {
				continue
			}
			if meta == nil {
				loaded := readProcMeta(pidDir, pid)
				meta = &loaded
			}
			out[inode] = *meta
		}
	}
	return out
}

func readProcMeta(pidDir string, pid uint32) procMeta {
	meta := procMeta{pid: pid}
	if b, err := os.ReadFile(filepath.Join(pidDir, "comm")); err == nil {
		meta.exeName = strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile(filepath.Join(pidDir, "cmdline")); err == nil {
		parts := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
		meta.cmdline = strings.TrimSpace(strings.Join(parts, " "))
	}
	if target, err := os.Readlink(filepath.Join(pidDir, "exe")); err == nil {
		cleaned := ebpf.NormalizePathPrefix(strings.TrimSuffix(target, " (deleted)"))
		if cleaned != "" {
			meta.exePath = cleaned
			if meta.exeName == "" {
				meta.exeName = filepath.Base(cleaned)
			}
		}
	}
	if meta.exePath == "" && meta.cmdline != "" {
		if fields := strings.Fields(meta.cmdline); len(fields) > 0 {
			if cand := ebpf.NormalizePathPrefix(strings.Trim(fields[0], `"'`)); cand != "" {
				meta.exePath = cand
			}
		}
	}
	if target, err := os.Readlink(filepath.Join(pidDir, "cwd")); err == nil {
		meta.workDir = ebpf.NormalizePathPrefix(target)
	}
	meta.loadedLibs = readLoadedBusinessLibs(pidDir)
	return meta
}

var systemLibPathPrefixes = []string{
	"/lib/",
	"/lib64/",
	"/usr/lib/",
	"/usr/lib64/",
	"/usr/local/lib/",
	"/usr/libexec/",
	"/etc/",
	"/var/cache/",
	"/run/",
	"/dev/",
	"/memfd:",
}

var systemLibBasePrefixes = []string{
	"libc.so",
	"libc-",
	"libm.so",
	"libm-",
	"libpthread",
	"libdl.so",
	"libdl-",
	"librt.so",
	"librt-",
	"libstdc++",
	"libgcc_s",
	"libresolv",
	"libnss_",
	"libnsl",
	"libcrypt",
	"libutil",
	"libz.so",
	"libssl",
	"libcrypto",
	"ld-linux",
	"linux-vdso",
	"libvdso",
	"libgomp",
	"libatomic",
	"libasan",
	"libtsan",
	"libubsan",
	"libtcmalloc",
	"libjemalloc",
}

func readLoadedBusinessLibs(pidDir string) []string {
	f, err := os.Open(filepath.Join(pidDir, "maps"))
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	return ParseProcMapsBusinessLibs(f)
}

// ParseProcMapsBusinessLibs extracts deduplicated, sorted non-system shared library (.so)
// basenames from a Linux /proc/<pid>/maps stream using stdlib only (ADR-36 §5.2 Channel 2).
func ParseProcMapsBusinessLibs(r io.Reader) []string {
	const maxLibs = 256
	if r == nil {
		return nil
	}
	seen := make(map[string]struct{})
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		pathPart := strings.Join(fields[5:], " ")
		pathPart = strings.TrimSpace(strings.TrimSuffix(pathPart, " (deleted)"))
		if !strings.HasPrefix(pathPart, "/") {
			continue
		}
		base := filepath.Base(pathPart)
		lowerBase := strings.ToLower(base)
		if !strings.HasSuffix(lowerBase, ".so") && !strings.Contains(lowerBase, ".so.") {
			continue
		}
		lowerPath := strings.ToLower(pathPart)
		skipPath := false
		for _, pfx := range systemLibPathPrefixes {
			if strings.HasPrefix(lowerPath, pfx) {
				skipPath = true
				break
			}
		}
		if skipPath {
			continue
		}
		skipBase := false
		for _, pfx := range systemLibBasePrefixes {
			if strings.HasPrefix(lowerBase, pfx) {
				skipBase = true
				break
			}
		}
		if skipBase {
			continue
		}
		seen[base] = struct{}{}
		if len(seen) >= maxLibs {
			break
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for lib := range seen {
		out = append(out, lib)
	}
	sort.Strings(out)
	return out
}

func parseProcHexAddr(hexAddr string) (string, uint16, bool) {
	parts := strings.Split(hexAddr, ":")
	if len(parts) != 2 {
		return "", 0, false
	}
	ipRaw, err := hex.DecodeString(parts[0])
	if err != nil {
		return "", 0, false
	}
	port64, err := strconv.ParseUint(parts[1], 16, 16)
	if err != nil || port64 == 0 {
		return "", 0, false
	}
	switch len(ipRaw) {
	case 4:
		// /proc/net/tcp encodes IPv4 as little-endian 32-bit word.
		ip := net.IPv4(ipRaw[3], ipRaw[2], ipRaw[1], ipRaw[0]).String()
		return ip, uint16(port64), true
	case 16:
		// /proc/net/tcp6 encodes IPv6 as 4 little-endian 32-bit words.
		beBytes := make([]byte, 16)
		for w := 0; w < 4; w++ {
			off := w * 4
			beBytes[off+0] = ipRaw[off+3]
			beBytes[off+1] = ipRaw[off+2]
			beBytes[off+2] = ipRaw[off+1]
			beBytes[off+3] = ipRaw[off+0]
		}
		ip := net.IP(beBytes)
		if v4 := ip.To4(); v4 != nil {
			return v4.String(), uint16(port64), true
		}
		if ip.IsUnspecified() {
			return "::", uint16(port64), true
		}
		return ip.String(), uint16(port64), true
	default:
		return "", 0, false
	}
}
