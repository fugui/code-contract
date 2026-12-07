package csg

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/csgdlink"
	"code-contract/pkg/ebpf"
)

const (
	ErrCodeDialTargetDrift     = agentproto.ErrCodeDialTargetDrift
	ErrCodeAmbiguousTarget     = agentproto.ErrCodeAmbiguousTarget
	ErrCodeServiceNotPublished = agentproto.ErrCodeServiceNotPublished
)

// DialTargetDriftError maps to HTTP 409 when strict_pin is enabled and live target drifted from DB registration.
type DialTargetDriftError struct {
	RegisteredAddr string
	ResolvedAddr   string
	ResolveSource  string
	ResolvedPID    uint32
	CSGEndpoint    string
	Message        string
	Snapshot       *DialTargetResolution
}

func (e *DialTargetDriftError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("拨号目标发生漂移: 登记 %s -> 现网 %s (%s)", e.RegisteredAddr, e.ResolvedAddr, e.ResolveSource)
}

// AmbiguousTargetError maps to HTTP 409 when multiple candidate instances match and cannot be disambiguated safely.
type AmbiguousTargetError struct {
	ServiceName string
	Message     string
	Candidates  []agentproto.DialTargetCandidate
	Snapshot    *DialTargetResolution
}

func (e *AmbiguousTargetError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("目标服务 %s 存在多个候选实例，拒绝猜测", e.ServiceName)
}

// ServiceNotPublishedError maps to HTTP 404 when CSG SUB returns 0 live instances and no DB fallback port exists.
type ServiceNotPublishedError struct {
	Services []string
	CSGAddr  string
	Message  string
	Snapshot *DialTargetResolution
}

func (e *ServiceNotPublishedError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("目标服务 %v 未在 CSG (%s) 上线发布", e.Services, e.CSGAddr)
}

// MeshUnsupportedError wraps ErrDataPlaneMeshUnsupported with full D1 resolution snapshot for 422 diagnostics.
type MeshUnsupportedError struct {
	Message  string
	Snapshot *DialTargetResolution
}

func (e *MeshUnsupportedError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return ErrDataPlaneMeshUnsupported.Error()
}

func (e *MeshUnsupportedError) Unwrap() error {
	return ErrDataPlaneMeshUnsupported
}

// DialTargetResolveInput configures ADR-37 D1 4-level runtime dial target resolution.
type DialTargetResolveInput struct {
	Strategy         agentproto.CSGReplayStrategy
	CSGAddr          string
	ExplicitDialAddr string
	FallbackHostIP   string
	ProcessSpec      agentproto.ProcessMonitorSpec
	IngressServices  []string
	TargetServices   []string
	Snapshots        []agentproto.CSGSnapshotRecord
	StrictPin        bool
	BindAddrBegin    uint16
	BindAddrEnd      uint16
	ProcRoot         string
	RootPath         string
	CLICSGAddrs      []string
	VerifyProc       bool
	Timeout          time.Duration
}

// DialTargetResolution captures the resolved dial target and D5 audit snapshot.
type DialTargetResolution struct {
	DialAddr           string
	DialIP             string
	DialPort           uint16
	Transport          string // "TCP" | "MESH"
	ResolvedPID        uint32
	CSGEndpoint        string
	TenantRoot         string
	ResolveSource      string // EXPLICIT | CSG_SUB | L1_SCAN | DB_CACHE
	RegisteredDialAddr string
	Adapted            bool
	StrictPin          bool
	AdaptationNote     string
	Candidates         []agentproto.DialTargetCandidate
	Resolutions        []agentproto.CSGResolution
}

// ResolveNonWildcardIP returns the first valid non-wildcard IPv4 address from candidates, falling back to 127.0.0.1.
func ResolveNonWildcardIP(candidates ...string) string {
	for _, raw := range candidates {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		trimmed = strings.TrimPrefix(trimmed, "tcp://")
		trimmed = strings.TrimPrefix(trimmed, "dophi_mesh://")
		trimmed = strings.TrimPrefix(trimmed, "ipv4:")
		if host, _, err := net.SplitHostPort(trimmed); err == nil {
			trimmed = host
		}
		ip := net.ParseIP(trimmed)
		if ip == nil {
			continue
		}
		v4 := ip.To4()
		if v4 == nil || v4.IsUnspecified() {
			continue
		}
		return v4.String()
	}
	return "127.0.0.1"
}

func isWildcardOrEmptyIP(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "0.0.0.0" || trimmed == "::" {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip == nil || ip.IsUnspecified()
}

func parseExplicitDialTarget(raw string) (transport, ip string, port uint16, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", 0, nil
	}
	if csgdlink.IsMeshAddr(trimmed) {
		hp, ok := csgdlink.ParseTCPTarget(trimmed)
		if ok {
			h, pStr, _ := net.SplitHostPort(hp)
			p, _ := strconv.Atoi(pStr)
			return "MESH", h, uint16(p), nil
		}
		return "MESH", "", 0, nil
	}
	if csgdlink.IsTCPAddr(trimmed) {
		h, p, ok := csgdlink.ParseAddrIPPort(trimmed)
		if !ok {
			return "", "", 0, fmt.Errorf("非法的显式 tcp:// 目标地址 %q", raw)
		}
		return "TCP", h, p, nil
	}
	stripped := strings.TrimPrefix(trimmed, "ipv4:")
	host, portStr, splitErr := net.SplitHostPort(stripped)
	if splitErr != nil {
		return "", "", 0, fmt.Errorf("非法的显式目标地址 %q (期望 <ip>:<port>)", raw)
	}
	parsedIP := net.ParseIP(strings.TrimSpace(host))
	if parsedIP == nil || parsedIP.To4() == nil {
		return "", "", 0, fmt.Errorf("非法的显式目标 IP %q", host)
	}
	pNum, pErr := strconv.Atoi(portStr)
	if pErr != nil || pNum <= 0 || pNum > 65535 {
		return "", "", 0, fmt.Errorf("非法的显式目标端口 %q", portStr)
	}
	return "TCP", parsedIP.To4().String(), uint16(pNum), nil
}

func buildRegisteredDialAddr(spec agentproto.ProcessMonitorSpec, fallbackHostIP string) string {
	if spec.ListenPort == 0 {
		return ""
	}
	ip := ResolveNonWildcardIP(spec.ListenIP, fallbackHostIP, "127.0.0.1")
	return net.JoinHostPort(ip, strconv.Itoa(int(spec.ListenPort)))
}

// ResolveDialTarget executes ADR-37 D1 4-level runtime dial target resolution:
// L0 explicit_dial_addr -> L1 CSG SUB live instance -> L2 /proc cross-verify & scan -> L3 DB cache fallback.
func ResolveDialTarget(ctx context.Context, in DialTargetResolveInput) (*DialTargetResolution, error) {
	timeout := in.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	opTimeout := timeout
	if opTimeout > 2*time.Second {
		opTimeout = 2 * time.Second
	}

	procRoot := strings.TrimSpace(in.ProcRoot)
	if procRoot == "" {
		procRoot = ebpf.DefaultProcRoot
	}
	rootPrefix := ebpf.NormalizePathPrefix(in.ProcessSpec.RootPath)
	if rootPrefix == "" {
		rootPrefix = ebpf.NormalizePathPrefix(in.RootPath)
	}
	scanner := ebpf.NewProcScannerWithRootPath(procRoot, in.RootPath)

	effectiveCSGAddr := strings.TrimSpace(in.CSGAddr)
	if effectiveCSGAddr == "" {
		effectiveCSGAddr = strings.TrimSpace(in.ProcessSpec.CSGAddr)
	}
	tenantRoot := rootPrefix

	if eps, locErr := LocateCSGEndpoints(LocateOptions{
		CLICSGAddrs: in.CLICSGAddrs,
		ProcRoot:    procRoot,
		RootPath:    in.RootPath,
	}); locErr == nil && len(eps) > 0 {
		if effectiveCSGAddr != "" {
			for _, ep := range eps {
				if ep.Addr() == effectiveCSGAddr {
					if r := DeriveEndpointTenantRoot(ep); r != "" {
						tenantRoot = r
					}
					break
				}
			}
		} else if tenantRoot != "" {
			var matched []agentproto.CSGEndpointInfo
			for _, ep := range eps {
				if r := DeriveEndpointTenantRoot(ep); r != "" && ebpf.PathWithinPrefix(tenantRoot, r) || (r != "" && ebpf.PathWithinPrefix(r, tenantRoot)) {
					matched = append(matched, ep)
				}
			}
			if len(matched) == 1 {
				effectiveCSGAddr = matched[0].Addr()
				if r := DeriveEndpointTenantRoot(matched[0]); r != "" {
					tenantRoot = r
				}
			}
		} else if len(eps) == 1 {
			effectiveCSGAddr = eps[0].Addr()
			if r := DeriveEndpointTenantRoot(eps[0]); r != "" {
				tenantRoot = r
			}
		}
	}

	registeredAddr := buildRegisteredDialAddr(in.ProcessSpec, in.FallbackHostIP)
	res := &DialTargetResolution{
		CSGEndpoint:        effectiveCSGAddr,
		TenantRoot:         tenantRoot,
		RegisteredDialAddr: registeredAddr,
		StrictPin:          in.StrictPin,
	}

	// L0: 显式指定拨号目标
	if strings.TrimSpace(in.ExplicitDialAddr) != "" {
		tr, expIP, expPort, pErr := parseExplicitDialTarget(in.ExplicitDialAddr)
		if pErr != nil {
			return nil, pErr
		}
		if tr == "MESH" {
			res.Transport = "MESH"
			res.ResolveSource = agentproto.ResolveSourceExplicit
			if expIP != "" && expPort > 0 {
				res.DialIP = expIP
				res.DialPort = expPort
				res.DialAddr = net.JoinHostPort(expIP, strconv.Itoa(int(expPort)))
			}
			return nil, &MeshUnsupportedError{
				Message:  fmt.Sprintf("%s（显式目标 %s）", ErrDataPlaneMeshUnsupported.Error(), in.ExplicitDialAddr),
				Snapshot: res,
			}
		}
		dialIP := ResolveNonWildcardIP(expIP, in.ProcessSpec.ListenIP, in.FallbackHostIP, "127.0.0.1")
		res.DialIP = dialIP
		res.DialPort = expPort
		res.DialAddr = net.JoinHostPort(dialIP, strconv.Itoa(int(expPort)))
		res.Transport = "TCP"
		res.ResolveSource = agentproto.ResolveSourceExplicit
		if in.VerifyProc {
			if pids, fErr := scanner.FindAllPIDsByPortAndCmdInRoot(expPort, in.ProcessSpec.CmdPattern, false, tenantRoot); fErr == nil && len(pids) > 0 {
				res.ResolvedPID = pids[0]
			}
		}
		res.Resolutions = append(res.Resolutions, agentproto.CSGResolution{
			ServiceName:   firstServiceName(in.IngressServices, in.TargetServices),
			Strategy:      string(in.Strategy),
			OriginalAddr:  in.ExplicitDialAddr,
			EffectiveAddr: res.DialAddr,
			Note:          "L0 显式指定目标地址",
		})
		markAdaptationIfNeeded(res, in.ProcessSpec, in.FallbackHostIP)
		return res, nil
	}

	// 确定需要解析的入站服务列表
	servicesToResolve := uniqueNonEmpty(in.IngressServices)
	if len(servicesToResolve) == 0 && in.Strategy == agentproto.CSGStrategyClientInject {
		servicesToResolve = uniqueNonEmpty(in.TargetServices)
	}

	// MOCK_SERVER 全隔离沙箱绝不连接真实 CSG；若目标在线纯 mesh 且未配动态端口池则直截返回 K7 422 引导
	if in.Strategy == agentproto.CSGStrategyMockServer {
		if len(servicesToResolve) > 0 && in.ProcessSpec.IsPureMesh() && in.BindAddrBegin == 0 && in.BindAddrEnd == 0 {
			res.Transport = "MESH"
			res.ResolveSource = agentproto.ResolveSourceDBCache
			return nil, &MeshUnsupportedError{
				Message:  fmt.Sprintf("%s（进程 #%d 当前仅观测到 dophi_mesh:// 传输）", ErrDataPlaneMeshUnsupported.Error(), in.ProcessSpec.ProcessID),
				Snapshot: res,
			}
		}
		if in.ProcessSpec.ListenPort > 0 {
			dialIP := ResolveNonWildcardIP(in.ProcessSpec.ListenIP, in.FallbackHostIP, "127.0.0.1")
			res.DialIP = dialIP
			res.DialPort = in.ProcessSpec.ListenPort
			res.DialAddr = net.JoinHostPort(dialIP, strconv.Itoa(int(in.ProcessSpec.ListenPort)))
			res.Transport = "TCP"
			res.ResolveSource = agentproto.ResolveSourceDBCache
		}
		return res, nil
	}

	// L1: CSG SUB 实时实例 + L2 /proc 交叉核验
	var subQueried bool
	var subZeroHitServices []string

	if effectiveCSGAddr != "" && len(servicesToResolve) > 0 {
		subCtx, cancel := context.WithTimeout(ctx, defaultSubEnrichBudget)
		defer cancel()

		client, dErr := csgdlink.Dial(effectiveCSGAddr, cappedOpTimeout(subCtx, opTimeout))
		if dErr == nil {
			defer func() { _ = client.Close() }()
			if _, rErr := client.Register(cappedOpTimeout(subCtx, opTimeout)); rErr == nil {
				if _, cErr := client.ClientID(cappedOpTimeout(subCtx, opTimeout)); cErr == nil {
					subQueried = true
					type resolvedSvcTarget struct {
						service string
						cand    agentproto.DialTargetCandidate
						rawInst csgdlink.Instance
						ip      string
						port    uint16
					}
					var resolvedList []resolvedSvcTarget

					for _, svc := range servicesToResolve {
						if subCtx.Err() != nil {
							break
						}
						insts, subErr := client.Sub(svc, cappedOpTimeout(subCtx, opTimeout))
						unsubTimeout := opTimeout
						if unsubTimeout > time.Second {
							unsubTimeout = time.Second
						}
						_ = client.Unsub(svc, unsubTimeout)
						if subErr != nil {
							continue
						}
						if len(insts) == 0 {
							subZeroHitServices = append(subZeroHitServices, svc)
							continue
						}

						type liveInst struct {
							inst      csgdlink.Instance
							transport string
							hostIP    string
							port      uint16
							workDir   string
						}
						var liveTCP []liveInst
						var liveMesh []liveInst
						var unverifiedTCP []liveInst
						var unverifiedMesh []liveInst

						for _, inst := range insts {
							hostIP, port, ok := csgdlink.ParseAddrIPPort(inst.Addr)
							isMesh := csgdlink.IsMeshAddr(inst.Addr)
							isTCP := csgdlink.IsTCPAddr(inst.Addr)
							if !isMesh && !isTCP {
								continue
							}
							item := liveInst{
								inst:   inst,
								hostIP: hostIP,
								port:   port,
							}
							if isMesh {
								item.transport = "MESH"
							} else {
								item.transport = "TCP"
							}

							if !in.VerifyProc || inst.ProcID == 0 {
								if isMesh {
									liveMesh = append(liveMesh, item)
								} else if ok {
									liveTCP = append(liveTCP, item)
								}
								continue
							}

							if !scanner.PIDExists(inst.ProcID) {
								if isMesh {
									unverifiedMesh = append(unverifiedMesh, item)
								} else if ok {
									unverifiedTCP = append(unverifiedTCP, item)
								}
								continue
							}
							_, wd, _ := scanner.ReadProcessMeta(inst.ProcID)
							item.workDir = wd
							if tenantRoot != "" && !scanner.PIDMatchesRootPath(inst.ProcID, tenantRoot) {
								continue
							}
							if isTCP && port > 0 {
								if matchedIP, matched, readable := scanner.PIDListensOn(inst.ProcID, hostIP, port); readable {
									if !matched {
										// 幽灵注册：PID 存活但当前未监听该端口
										continue
									}
									if matchedIP != "" && matchedIP != "0.0.0.0" {
										item.hostIP = matchedIP
									}
								}
							}
							if isMesh {
								liveMesh = append(liveMesh, item)
							} else if ok {
								liveTCP = append(liveTCP, item)
							}
						}

						if len(liveTCP) == 0 && len(liveMesh) == 0 {
							if len(unverifiedTCP) > 0 || len(unverifiedMesh) > 0 {
								// /proc 中全部实例均已退出（幽灵注册），视为无存活实例
								subZeroHitServices = append(subZeroHitServices, svc)
								continue
							}
							subZeroHitServices = append(subZeroHitServices, svc)
							continue
						}

						if len(liveTCP) == 0 && len(liveMesh) > 0 {
							chosen := liveMesh[0]
							dialIP := ResolveNonWildcardIP(chosen.hostIP, in.ProcessSpec.ListenIP, in.FallbackHostIP, "127.0.0.1")
							res.DialIP = dialIP
							res.DialPort = chosen.port
							if chosen.port > 0 {
								res.DialAddr = net.JoinHostPort(dialIP, strconv.Itoa(int(chosen.port)))
							}
							res.Transport = "MESH"
							res.ResolvedPID = chosen.inst.ProcID
							res.ResolveSource = agentproto.ResolveSourceCSGSub
							return nil, &MeshUnsupportedError{
								Message: fmt.Sprintf("%s（服务 %s 实例=%s, PID=%d, CSG=%s）",
									ErrDataPlaneMeshUnsupported.Error(), svc, chosen.inst.Addr, chosen.inst.ProcID, effectiveCSGAddr),
								Snapshot: res,
							}
						}

						// 多实例消解：精确匹配，不猜
						candidates := liveTCP
						if len(candidates) > 1 {
							var exact []liveInst
							for _, c := range candidates {
								if strings.TrimSpace(c.inst.Name64) == svc {
									exact = append(exact, c)
								}
							}
							if len(exact) > 0 {
								candidates = exact
							}
						}
						if len(candidates) > 1 {
							var filtered []liveInst
							targetPIDSet := make(map[uint32]struct{}, len(in.ProcessSpec.TargetPIDs))
							for _, tp := range in.ProcessSpec.TargetPIDs {
								if tp > 0 {
									targetPIDSet[tp] = struct{}{}
								}
							}
							for _, c := range candidates {
								if len(targetPIDSet) > 0 {
									if _, ok := targetPIDSet[c.inst.ProcID]; ok {
										filtered = append(filtered, c)
										continue
									}
								}
								if tenantRoot != "" && c.inst.ProcID > 0 && scanner.PIDMatchesRootPath(c.inst.ProcID, tenantRoot) {
									if in.ProcessSpec.CmdPattern == "" {
										filtered = append(filtered, c)
										continue
									}
									exePath, workDir, cmdline := scanner.ReadProcessMeta(c.inst.ProcID)
									if strings.Contains(cmdline, in.ProcessSpec.CmdPattern) || strings.Contains(exePath, in.ProcessSpec.CmdPattern) || strings.Contains(workDir, in.ProcessSpec.CmdPattern) {
										filtered = append(filtered, c)
									}
								}
							}
							if len(filtered) > 0 {
								candidates = filtered
							}
						}

						if len(candidates) > 1 {
							diagCands := make([]agentproto.DialTargetCandidate, 0, len(candidates))
							for _, c := range candidates {
								ip := ResolveNonWildcardIP(c.hostIP, in.ProcessSpec.ListenIP, in.FallbackHostIP, "127.0.0.1")
								diagCands = append(diagCands, agentproto.DialTargetCandidate{
									ServiceName: c.inst.Name64,
									PID:         c.inst.ProcID,
									DialAddr:    net.JoinHostPort(ip, strconv.Itoa(int(c.port))),
									RawAddr:     c.inst.Addr,
									Transport:   "TCP",
									WorkDir:     c.workDir,
								})
							}
							res.Candidates = diagCands
							res.ResolveSource = agentproto.ResolveSourceCSGSub
							return nil, &AmbiguousTargetError{
								ServiceName: svc,
								Message:     fmt.Sprintf("服务 %s 在 CSG (%s) 命中 %d 个存活实例，请显式指定目标实例地址", svc, effectiveCSGAddr, len(diagCands)),
								Candidates:  diagCands,
								Snapshot:    res,
							}
						}

						chosen := candidates[0]
						ip := ResolveNonWildcardIP(chosen.hostIP, in.ProcessSpec.ListenIP, in.FallbackHostIP, "127.0.0.1")
						dialAddr := net.JoinHostPort(ip, strconv.Itoa(int(chosen.port)))
						resolvedList = append(resolvedList, resolvedSvcTarget{
							service: svc,
							rawInst: chosen.inst,
							ip:      ip,
							port:    chosen.port,
							cand: agentproto.DialTargetCandidate{
								ServiceName: chosen.inst.Name64,
								PID:         chosen.inst.ProcID,
								DialAddr:    dialAddr,
								RawAddr:     chosen.inst.Addr,
								Transport:   "TCP",
								WorkDir:     chosen.workDir,
							},
						})
						res.Resolutions = append(res.Resolutions, agentproto.CSGResolution{
							ServiceName:   svc,
							Strategy:      string(in.Strategy),
							OriginalAddr:  chosen.inst.Addr,
							EffectiveAddr: dialAddr,
							ResolvedBySub: true,
						})
					}

					// 多服务套件一致性校验
					if len(resolvedList) > 0 {
						first := resolvedList[0]
						var conflictCands []agentproto.DialTargetCandidate
						hasConflict := false
						for _, item := range resolvedList {
							conflictCands = append(conflictCands, item.cand)
							if first.cand.PID > 0 && item.cand.PID > 0 {
								if item.cand.PID != first.cand.PID {
									hasConflict = true
								}
							} else if item.cand.DialAddr != first.cand.DialAddr {
								hasConflict = true
							}
						}
						if hasConflict {
							res.Candidates = conflictCands
							res.ResolveSource = agentproto.ResolveSourceCSGSub
							return nil, &AmbiguousTargetError{
								ServiceName: strings.Join(servicesToResolve, ","),
								Message:     fmt.Sprintf("多服务套件在 CSG (%s) 解析出不一致的目标进程/端点，拒绝混合执行", effectiveCSGAddr),
								Candidates:  conflictCands,
								Snapshot:    res,
							}
						}

						res.DialIP = first.ip
						res.DialPort = first.port
						res.DialAddr = first.cand.DialAddr
						res.Transport = "TCP"
						res.ResolvedPID = first.cand.PID
						res.ResolveSource = agentproto.ResolveSourceCSGSub
						if err := checkStrictPinDrift(res, in); err != nil {
							return nil, err
						}
						return res, nil
					}
				}
			}
		}
	}

	// 纯 mesh 进程拦截（仅当存在实际入站服务或报文待注入时拦截，保持纯 mesh 预检无入站帧回归兼容）
	if in.ProcessSpec.IsPureMesh() && len(servicesToResolve) > 0 {
		res.Transport = "MESH"
		res.ResolveSource = agentproto.ResolveSourceDBCache
		return nil, &MeshUnsupportedError{
			Message:  fmt.Sprintf("%s（进程 #%d 当前仅观测到 dophi_mesh:// 传输）", ErrDataPlaneMeshUnsupported.Error(), in.ProcessSpec.ProcessID),
			Snapshot: res,
		}
	}

	// L2: L1 /proc 扫描兜底
	if in.VerifyProc && !in.ProcessSpec.IsPureMesh() {
		var l1PID uint32
		for _, tp := range in.ProcessSpec.TargetPIDs {
			if tp > 0 && scanner.PIDMatchesRootPath(tp, tenantRoot) {
				l1PID = tp
				break
			}
		}
		if l1PID == 0 && (in.ProcessSpec.ListenPort > 0 || strings.TrimSpace(in.ProcessSpec.CmdPattern) != "") {
			if pids, fErr := scanner.FindAllPIDsByPortAndCmdInRoot(in.ProcessSpec.ListenPort, in.ProcessSpec.CmdPattern, false, tenantRoot); fErr == nil && len(pids) > 0 {
				l1PID = pids[0]
			} else if in.ProcessSpec.ListenPort > 0 && strings.TrimSpace(in.ProcessSpec.CmdPattern) != "" {
				if pidsCmd, cErr := scanner.FindAllPIDsByCmdInRoot(in.ProcessSpec.CmdPattern, tenantRoot); cErr == nil && len(pidsCmd) == 1 {
					l1PID = pidsCmd[0]
				}
			}
		}
		if l1PID > 0 {
			if socks, sErr := scanner.ScanProcessListenSockets(l1PID); sErr == nil && len(socks) > 0 {
				chosenSock := socks[0]
				for _, sk := range socks {
					if in.ProcessSpec.ListenPort > 0 && sk.Port == in.ProcessSpec.ListenPort {
						chosenSock = sk
						break
					}
					if !isWildcardOrEmptyIP(sk.IP) {
						chosenSock = sk
					}
				}
				dialIP := ResolveNonWildcardIP(chosenSock.IP, in.ProcessSpec.ListenIP, in.FallbackHostIP, "127.0.0.1")
				res.DialIP = dialIP
				res.DialPort = chosenSock.Port
				res.DialAddr = net.JoinHostPort(dialIP, strconv.Itoa(int(chosenSock.Port)))
				res.Transport = "TCP"
				res.ResolvedPID = l1PID
				res.ResolveSource = agentproto.ResolveSourceL1Scan
				if err := checkStrictPinDrift(res, in); err != nil {
					return nil, err
				}
				return res, nil
			}
		}
	}

	// L3: DB 缓存兜底
	if in.ProcessSpec.ListenPort > 0 {
		if hasNonTCPOnlyTransport(in.ProcessSpec.Transports) {
			res.ResolveSource = agentproto.ResolveSourceDBCache
			return nil, fmt.Errorf("目标进程 #%d 仅观测到非 TCP 传输 %v，禁止静默猜帧重放", in.ProcessSpec.ProcessID, in.ProcessSpec.Transports)
		}
		dialIP := ResolveNonWildcardIP(in.ProcessSpec.ListenIP, in.FallbackHostIP, "127.0.0.1")
		res.DialIP = dialIP
		res.DialPort = in.ProcessSpec.ListenPort
		res.DialAddr = net.JoinHostPort(dialIP, strconv.Itoa(int(in.ProcessSpec.ListenPort)))
		res.Transport = "TCP"
		res.ResolveSource = agentproto.ResolveSourceDBCache
		res.Resolutions = append(res.Resolutions, agentproto.CSGResolution{
			ServiceName:   firstServiceName(in.IngressServices, in.TargetServices),
			Strategy:      string(in.Strategy),
			EffectiveAddr: res.DialAddr,
			Note:          "CSG 无在线实例或未启用 CSG，回退到 DB 登记缓存",
		})
		markAdaptationIfNeeded(res, in.ProcessSpec, in.FallbackHostIP)
		return res, nil
	}

	if subQueried && len(subZeroHitServices) > 0 {
		res.ResolveSource = agentproto.ResolveSourceCSGSub
		return nil, &ServiceNotPublishedError{
			Services: subZeroHitServices,
			CSGAddr:  effectiveCSGAddr,
			Message:  fmt.Sprintf("服务 %v 在 CSG (%s) 上线实例数为 0 且无可用兜底监听端口", subZeroHitServices, effectiveCSGAddr),
			Snapshot: res,
		}
	}

	return res, nil
}

func checkStrictPinDrift(res *DialTargetResolution, in DialTargetResolveInput) error {
	portDrifted, explicitIPDrifted := detectDrift(res, in.ProcessSpec, in.FallbackHostIP)
	markAdaptationIfNeeded(res, in.ProcessSpec, in.FallbackHostIP)
	if in.StrictPin && (portDrifted || explicitIPDrifted) {
		return &DialTargetDriftError{
			RegisteredAddr: res.RegisteredDialAddr,
			ResolvedAddr:   res.DialAddr,
			ResolveSource:  res.ResolveSource,
			ResolvedPID:    res.ResolvedPID,
			CSGEndpoint:    res.CSGEndpoint,
			Message:        fmt.Sprintf("严格目标钉定拦截：登记 %s 与现网 %s (%s) 不一致", res.RegisteredDialAddr, res.DialAddr, res.ResolveSource),
			Snapshot:       res,
		}
	}
	return nil
}

func detectDrift(res *DialTargetResolution, spec agentproto.ProcessMonitorSpec, _ string) (portDrifted bool, explicitIPDrifted bool) {
	if res == nil || spec.ListenPort == 0 || res.DialPort == 0 {
		return false, false
	}
	if spec.ListenPort != res.DialPort {
		portDrifted = true
	}
	if !isWildcardOrEmptyIP(spec.ListenIP) && res.DialIP != "" && spec.ListenIP != res.DialIP {
		explicitIPDrifted = true
	}
	return portDrifted, explicitIPDrifted
}

func markAdaptationIfNeeded(res *DialTargetResolution, spec agentproto.ProcessMonitorSpec, fallbackHostIP string) {
	if res == nil || res.DialAddr == "" {
		return
	}
	if res.RegisteredDialAddr == "" {
		return
	}
	portDrifted, explicitIPDrifted := detectDrift(res, spec, fallbackHostIP)
	if portDrifted || explicitIPDrifted {
		res.Adapted = true
		res.AdaptationNote = fmt.Sprintf("已自动适配：登记 %s → 现网 %s (%s)", res.RegisteredDialAddr, res.DialAddr, res.ResolveSource)
		return
	}
	if res.DialAddr != res.RegisteredDialAddr {
		res.Adapted = true
		res.AdaptationNote = fmt.Sprintf("已自动补全拨号 IP：登记 %s → 现网 %s (%s)", res.RegisteredDialAddr, res.DialAddr, res.ResolveSource)
	}
}

func hasNonTCPOnlyTransport(transports []string) bool {
	if len(transports) == 0 {
		return false
	}
	hasNonTCP := false
	for _, t := range transports {
		switch strings.ToUpper(strings.TrimSpace(t)) {
		case "":
			continue
		case "TCP", "MIXED":
			return false
		default:
			hasNonTCP = true
		}
	}
	return hasNonTCP
}

func uniqueNonEmpty(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	var out []string
	for _, it := range items {
		t := strings.TrimSpace(it)
		if t == "" {
			continue
		}
		if _, ok := seen[t]; !ok {
			seen[t] = struct{}{}
			out = append(out, t)
		}
	}
	return out
}

func firstServiceName(groups ...[]string) string {
	for _, g := range groups {
		for _, s := range g {
			if t := strings.TrimSpace(s); t != "" {
				return t
			}
		}
	}
	return ""
}
