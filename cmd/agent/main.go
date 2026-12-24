package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	commonVersion "code-common/backend/version"
	"code-contract/internal/agent/server"
	"code-contract/pkg/dophi_pubsub"
	"code-contract/pkg/ebpf"
)

// DefaultAllowIPs 默认受信任主控 IP 白名单（支持环回联调及现网主控服务器 10.1.64.178 直连挂载）
const DefaultAllowIPs = "127.0.0.1,10.1.64.178"

// resolveDefaultAllowIPs 支持环境变量 CONTRACT_AGENT_ALLOW_IPS 覆盖默认白名单
func resolveDefaultAllowIPs() string {
	if env := os.Getenv("CONTRACT_AGENT_ALLOW_IPS"); env != "" {
		return env
	}
	return DefaultAllowIPs
}

// resolveDefaultVerbose 支持环境变量 CONTRACT_AGENT_VERBOSE 开启详细诊断日志
func resolveDefaultVerbose() bool {
	val := strings.ToLower(strings.TrimSpace(os.Getenv("CONTRACT_AGENT_VERBOSE")))
	switch val {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// parseAllowIPs 解析逗号分隔的 IP / CIDR 字符串
func parseAllowIPs(raw string) []string {
	var allowIPs []string
	if raw != "" {
		parts := strings.Split(raw, ",")
		for _, p := range parts {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				allowIPs = append(allowIPs, trimmed)
			}
		}
	}
	return allowIPs
}

// runDoctorCheck 执行宿主机环境与 eBPF 内核特权就绪诊断
func runDoctorCheck(procRoot string) int {
	fmt.Println("================================================================================")
	fmt.Printf("   code-contract-agent 运行环境与内核特权就绪诊断 (Doctor) - %s\n", commonVersion.Full())
	fmt.Println("================================================================================")

	hasErrors := false

	// 1. 操作系统与系统架构检查
	fmt.Printf("[1/6] 操作系统与系统架构检查:\n")
	fmt.Printf("      - 操作系统: %s\n", runtime.GOOS)
	fmt.Printf("      - 系统架构: %s\n", runtime.GOARCH)
	if runtime.GOOS != "linux" {
		fmt.Printf("      - [✗] 错误: eBPF 探针仅支持 Linux 操作系统\n")
		hasErrors = true
	} else {
		fmt.Printf("      - [✓] 操作系统检查通过\n")
	}

	// 2. Linux 内核版本预检
	fmt.Printf("\n[2/6] Linux 内核版本预检:\n")
	releaseBytes, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		fmt.Printf("      - [?] 无法读取 /proc/sys/kernel/osrelease: %v\n", err)
	} else {
		releaseStr := strings.TrimSpace(string(releaseBytes))
		fmt.Printf("      - 内核版本: %s\n", releaseStr)
		var major, minor int
		if _, err := fmt.Sscanf(releaseStr, "%d.%d", &major, &minor); err == nil {
			if major > 5 || (major == 5 && minor >= 8) {
				fmt.Printf("      - [✓] 内核版本满足 eBPF RingBuf 与 SocketOps 推荐标准 (>= 5.8)\n")
			} else {
				fmt.Printf("      - [⚠️] 警告: 当前内核版本 %d.%d 低于 5.8，部分 eBPF 特性可能受限\n", major, minor)
			}
		}
	}

	// 3. 内核运行特权与 Linux Capabilities 探测
	fmt.Printf("\n[3/6] 内核运行特权与 Capabilities 探测:\n")
	checker := ebpf.NewLinuxCapabilityChecker()
	hasCaps, missing, detail := checker.CheckCapabilities()
	fmt.Printf("      - 运行 UID: EUID=%d\n", os.Geteuid())
	fmt.Printf("      - 特权详情: %s\n", detail)
	if !hasCaps {
		fmt.Printf("      - [✗] 权限不足: 缺少必要 Capabilities: %s\n", strings.Join(missing, ", "))
		fmt.Printf("      - [💡] 修复指引: 请使用 sudo 权限启动 Agent (sudo ./bin/code-contract-agent)，或通过 setcap 授权\n")
		hasErrors = true
	} else {
		fmt.Printf("      - [✓] Linux Capabilities 具备状态完整\n")
	}

	// 4. 关键虚拟文件系统挂载探测 (/proc 与 /sys/fs/bpf)
	fmt.Printf("\n[4/6] 关键虚拟文件系统挂载探测:\n")
	if _, err := os.Stat(procRoot); err != nil {
		fmt.Printf("      - [✗] Procfs 无法访问 (%s): %v\n", procRoot, err)
		hasErrors = true
	} else {
		fmt.Printf("      - [✓] Procfs 正常可读 (%s)\n", procRoot)
	}
	if _, err := os.Stat("/sys/fs/bpf"); err != nil {
		fmt.Printf("      - [⚠️] 提示: /sys/fs/bpf 未挂载或不可直接访问: %v\n", err)
	} else {
		fmt.Printf("      - [✓] BPF 文件系统就绪 (/sys/fs/bpf)\n")
	}
	if tracefsOK, tracefsDetail := ebpf.CheckTracefsReadable(); !tracefsOK {
		fmt.Printf("      - [✗] Tracefs 不可读 (TCP 入站采集不可用；纯 dophi_mesh / Pub/Sub 匿名 uprobe 不受影响): %s\n", tracefsDetail)
		fmt.Printf("      - [💡] 修复指引: 如需录制 TCP 进程，请以 root 启动、按安全评审补充 cap_dac_read_search，或放开 tracefs 只读权限\n")
		hasErrors = true
	} else {
		fmt.Printf("      - [✓] Tracefs 可读 (TCP 入站 syscall tracepoint 就绪): %s\n", tracefsDetail)
	}

	// 5. Cgroup v2 挂载路径探测 (connect4/sock_ops 出站劫持必需)
	cgPath, cgFS := ebpf.DetectCgroupV2Info()
	fmt.Printf("\n[5/6] Cgroup v2 挂载路径探测:\n")
	fmt.Printf("      - 探测路径: %s (fstype=%s)\n", cgPath, cgFS)
	if cgFS != "cgroup2" {
		fmt.Printf("      - [✗] 警告: 未检测到 cgroup2 文件系统 (当前 fstype=%s)，eBPF connect4/sock_ops 出站劫持将无法挂载！\n", cgFS)
		hasErrors = true
	} else {
		fmt.Printf("      - [✓] Cgroup v2 就绪\n")
	}

	// 6. Pub/Sub 契约事件通道就绪探测 (ADR-42)
	fmt.Printf("\n[6/6] Pub/Sub 契约事件通道预检 (PUBSUB_ProduceDataOneWay + 纯 Go Broker 自检):\n")
	if _, specErr := ebpf.LoadPubsubProbeSpec(); specErr != nil {
		fmt.Printf("      - [⚠️] 警告: pubsub_probe eBPF 对象加载失败 (probe_ready=false): %v\n", specErr)
	} else {
		fmt.Printf("      - [✓] pubsub_probe eBPF 对象就绪 (主挂载点: PUBSUB_ProduceDataOneWay)\n")
	}
	selfUID := uint32(os.Getuid())
	psCli := dophi_pubsub.NewClient(dophi_pubsub.Config{UID: selfUID, Timeout: 800 * time.Millisecond})
	if detail, scErr := psCli.SelfCheck(context.Background(), selfUID, ""); scErr != nil {
		if selfUID == 0 {
			fmt.Printf("      - [⚠️] 提示: 当前以 root (uid=0) 运行，@broker_ns0 未监听属正常（业务 Broker 按租户 uid 启动）；Arm 目标进程后将自动按目标进程 uid 探测 @broker_ns<uid> (%v)\n", scErr)
		} else {
			fmt.Printf("      - [⚠️] 提示: @broker_ns%d 无副作用自检未连通 (inject_ready=false，不影响捕获): %v\n", selfUID, scErr)
		}
	} else {
		fmt.Printf("      - [✓] 纯 Go 事件注入无副作用自检通过 (inject_ready=true): %s\n", detail)
	}
	_ = psCli.Close()

	fmt.Println("================================================================================")
	if hasErrors {
		fmt.Printf("体检结论: 存在阻塞性环境或特权问题，无法正常挂载 eBPF 探针进行 RPC 报文捕获！\n")
		return 1
	}
	fmt.Printf("体检结论: 环境与内核特权完全就绪，可随时承接管控端预挂载与 RPC 报文捕获！\n")
	return 0
}

func main() {
	defaultAllowIPs := resolveDefaultAllowIPs()
	defaultVerbose := resolveDefaultVerbose()

	var (
		listenAddr     = flag.String("listen", "0.0.0.0:9091", "Agent 监听地址 (IP:Port)")
		allowIPsStr    = flag.String("allow-ips", defaultAllowIPs, "允许访问的主控 IP/CIDR 白名单 (逗号分隔)")
		claimCode      = flag.String("claim-code", os.Getenv("CONTRACT_AGENT_CLAIM_CODE"), "可选认领码 (默认留空即不启用，信任 --allow-ips 白名单主控；显式配置后所有接口强制校验 X-Claim-Code)")
		claimFile      = flag.String("claim-code-file", "", "认领码保存路径 (如 /var/run/code-contract/claim.token)")
		maxBufferMB    = flag.Int64("max-buffer-mb", 64, "单个活跃会话有界缓冲上限 (MB)")
		procRoot       = flag.String("proc-root", "/proc", "宿主机 procfs 挂载路径")
		rootPath       = flag.String("root-path", os.Getenv("CONTRACT_AGENT_ROOT_PATH"), "可选环境 ROOT 路径过滤前缀（用于同机多环境进程与 CSG 隔离）")
		showVersion    = flag.Bool("version", false, "显示版本信息并退出")
		doctor         = flag.Bool("doctor", false, "执行环境与内核特权就绪体检诊断并退出")
		check          = flag.Bool("check", false, "执行环境与内核特权就绪体检诊断并退出 (等同于 --doctor)")
		requireCaps    = flag.Bool("require-caps", false, "是否强制要求必须具备 eBPF 内核特权，若缺少则拒绝启动")
		verbose        = flag.Bool("verbose", defaultVerbose, "开启详细控制台诊断日志（不打印业务 payload）")
		verboseShort   = flag.Bool("v", defaultVerbose, "等同于 --verbose")
		csgAddr        = flag.String("csg-addr", os.Getenv("CONTRACT_AGENT_CSG_ADDR"), "可选预设 CSG 控制面端点 (<ip>:<port>，支持逗号分隔)")
		csgMonitorAddr = flag.String("csg-monitor-addr", os.Getenv("CONTRACT_AGENT_CSG_MONITOR_ADDR"), "可选预设 RPCMonitorService 端点 (<ip>:<port> 或 dophi_mesh://ipv4:<ip>:<port>)")
	)
	flag.Parse()

	if *showVersion {
		commonVersion.PrintCLI("code-contract-agent")
		os.Exit(0)
	}

	if *doctor || *check {
		os.Exit(runDoctorCheck(*procRoot))
	}

	allowIPs := parseAllowIPs(*allowIPsStr)

	var csgAddrs []string
	for _, part := range strings.Split(*csgAddr, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			csgAddrs = append(csgAddrs, trimmed)
		}
	}

	effectiveVerbose := *verbose || *verboseShort

	cfg := server.AgentServerConfig{
		ListenAddr:            *listenAddr,
		AllowIPs:              allowIPs,
		ClaimCode:             *claimCode,
		ClaimCodeFile:         *claimFile,
		MaxSessionBufferBytes: *maxBufferMB * 1024 * 1024,
		AgentVersion:          commonVersion.Short(),
		ProcRoot:              *procRoot,
		RootPath:              strings.TrimSpace(*rootPath),
		CSGAddrs:              csgAddrs,
		CSGMonitorAddr:        strings.TrimSpace(*csgMonitorAddr),
		Verbose:               effectiveVerbose,
	}

	srv, err := server.NewAgentServer(cfg)
	if err != nil {
		log.Fatalf("初始化 code-contract-agent 失败: %v", err)
	}

	log.Printf("[Agent] 启动 code-contract-agent 版本: %s", commonVersion.Full())
	log.Printf("[Agent] 监听地址: %s, 白名单: %v", *listenAddr, allowIPs)
	if srv.ClaimCode() != "" {
		log.Printf("[Agent] 认领码校验 (ClaimCode): 已启用 (显式配置，仅放行匹配 X-Claim-Code 的请求)")
	} else {
		log.Printf("[Agent] 认领码校验 (ClaimCode): 未启用 (默认信任白名单 IP: %v；如需开启请通过 --claim-code 显式配置)", allowIPs)
	}
	log.Printf("[Agent] 实例 BootID: %s", srv.BootID())
	log.Printf("[Agent] CSG 发现配置: csg_addrs=%v, monitor_addr=%q, root_path=%q (支持纯 Go dlink 自动发现 tcp:// 与 dophi_mesh://)", cfg.CSGAddrs, cfg.CSGMonitorAddr, cfg.RootPath)
	log.Printf("[Agent] 日志模式: verbose=%v (可通过 --verbose / -v 或 CONTRACT_AGENT_VERBOSE=1 开启)", cfg.Verbose)

	// 启动特权自检与显式横幅输出
	if srv.EbpfManager() != nil {
		hasCaps, missing, capDetail := srv.EbpfManager().CheckCapabilities()
		if hasCaps {
			if tcpInOK, tcpInDetail := srv.EbpfManager().CheckTCPIngressCapabilities(); tcpInOK {
				log.Printf("[Agent] [✓] 内核特权检测通过: %s (TCP 入站 tracefs 就绪)", capDetail)
			} else {
				log.Printf("[Agent] [✓] 基础内核特权检测通过: %s (纯 dophi_mesh / Pub/Sub 匿名 uprobe 可用)", capDetail)
				log.Printf("[Agent] ======================================================================")
				log.Printf("[Agent] [⚠️  警告: tracefs 不可读，TCP 入站采集不可用]")
				log.Printf("[Agent] 详情: %s", tcpInDetail)
				log.Printf("[Agent] 影响: 录制非纯 dophi_mesh (TCP) 进程时将 fail-fast 返回 HTTP 503 (INGRESS_UNAVAILABLE)!")
				log.Printf("[Agent] 建议: 如需采集 TCP 流量，请以 root 启动、经安全评审补充 cap_dac_read_search，或放开 tracefs 读权限。")
				log.Printf("[Agent] ======================================================================")
			}
		} else {
			log.Printf("[Agent] ======================================================================")
			log.Printf("[Agent] [⚠️  警告: 当前进程缺少 eBPF 内核特权]")
			log.Printf("[Agent] 运行 UID: EUID=%d, 缺少 Capabilities: %s", os.Geteuid(), strings.Join(missing, ", "))
			log.Printf("[Agent] 详情: %s", capDetail)
			log.Printf("[Agent] 影响: Agent 将无法向内核挂载探针，后续预挂载与 RPC 报文捕获请求将被拒绝 (HTTP 503)!")
			log.Printf("[Agent] 建议: 请使用 sudo 权限运行 (sudo %s)，或通过 setcap 授权。", os.Args[0])
			log.Printf("[Agent] ======================================================================")
			if *requireCaps {
				log.Fatalf("[Agent] 错误: 已开启 --require-caps，由于缺少特权，启动中止。")
			}
		}
	}

	if err := srv.Start(); err != nil {
		log.Fatalf("启动监听失败: %v", err)
	}

	// 捕获操作系统退出信号
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	sig := <-sigChan
	log.Printf("[Agent] 收到信号 %v，正在执行 PurgeAllMonitors 安全自洁与卸载...", sig)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("[Agent] 关闭服务异常: %v", err)
	} else {
		log.Printf("[Agent] 内核探针已全部卸载，服务安全退出。")
	}
}
