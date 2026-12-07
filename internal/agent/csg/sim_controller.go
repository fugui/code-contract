package csg

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/csgdlink"
	"code-contract/pkg/csgmock"
)

const (
	ErrCodeServiceAlreadyPublished  = "CSG_SERVICE_ALREADY_PUBLISHED"
	ErrCodeDataPlaneMeshUnsupported = "CSG_DATAPLANE_MESH_UNSUPPORTED"
)

var (
	// ErrServiceAlreadyPublished maps to HTTP 409 when PUB_STUB preflight Sub > 0.
	ErrServiceAlreadyPublished = errors.New("目标 CSG 服务已在线注册，拒绝 PUB_STUB 抢占发布")
	// ErrDataPlaneMeshUnsupported maps to HTTP 422 when data plane requires pure dophi_mesh.
	ErrDataPlaneMeshUnsupported = errors.New("目标服务当前仅发布 dophi_mesh:// 协议，需先在运行环境合入 cros_tcpadapter 修复包（K7）以启用 TCP 承载后方可执行注入")
	// ErrInvalidBindConfig maps to HTTP 400 when MockCSGServer bind-addr options are invalid.
	ErrInvalidBindConfig = errors.New("MockCSGServer 端口分配配置非法")
)

// SimPrepareInput configures CSG control-plane simulation for a replay execution.
type SimPrepareInput struct {
	Strategy         agentproto.CSGReplayStrategy
	CSGAddr          string
	ExplicitDialAddr string
	FallbackHostIP   string
	ProcessSpec      agentproto.ProcessMonitorSpec
	StrictPin        bool
	VerifyProc       bool
	ProcRoot         string
	RootPath         string
	CLICSGAddrs      []string
	MockDataPort     uint16
	ListenPort       uint16
	TargetServices   []string
	IngressServices  []string
	Snapshots        []agentproto.CSGSnapshotRecord
	BindAddrBegin    uint16
	BindAddrEnd      uint16
	BindAddrIP       string
	BindAckFormat    string
	Timeout          time.Duration
}

// SimPrepareOutput exposes side effects needed by ReplayExecutor and EgressProxy.
type SimPrepareOutput struct {
	TargetDialAddr string
	ResolvedPID    uint32
	Resolution     *DialTargetResolution
	MockCSGServer  *csgmock.MockCSGServer
	SandboxReport  *agentproto.CSGSandboxReport
}

type publishedStub struct {
	serviceName string
	addr        string
}

// SimController manages the lifecycle of a single replay task's CSG strategy
// (PASSTHROUGH / CLIENT_INJECT / PUB_STUB / MOCK_SERVER) and guarantees idempotent
// cleanup across all 5 Agent exit paths.
type SimController struct {
	mu                  sync.Mutex
	strategy            agentproto.CSGReplayStrategy
	csgAddr             string
	timeout             time.Duration
	prepared            bool
	cleaned             bool
	stubClient          *csgdlink.Client
	activeStubs         []publishedStub
	mockCSG             *csgmock.MockCSGServer
	subSet              map[string]struct{}
	pubSet              map[string]struct{}
	publishedTargetAddr string
	meshOnlySvcs        []string
	resolutions         []agentproto.CSGResolution
	unpubSvcs           []string
	errCode             string
	errMsg              string
	resolution          *DialTargetResolution
}

// NewSimController constructs a fresh simulation lifecycle controller.
func NewSimController() *SimController {
	return &SimController{
		subSet: make(map[string]struct{}),
		pubSet: make(map[string]struct{}),
	}
}

// Prepare executes preflight validation and sets up the requested CSG strategy.
func (c *SimController) Prepare(ctx context.Context, in SimPrepareInput) (*SimPrepareOutput, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	timeout := in.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	strat, ok := agentproto.ParseCSGReplayStrategy(string(in.Strategy))
	if !ok {
		return nil, fmt.Errorf("未知的 CSG 重放策略: %q", in.Strategy)
	}
	c.strategy = strat
	c.csgAddr = strings.TrimSpace(in.CSGAddr)
	c.timeout = timeout
	c.prepared = true

	if c.csgAddr == "" && strat != agentproto.CSGStrategyPassthrough && strat != agentproto.CSGStrategyMockServer {
		if eps, err := LocateCSGEndpoints(LocateOptions{
			CLICSGAddrs: in.CLICSGAddrs,
			ProcRoot:    in.ProcRoot,
			RootPath:    in.RootPath,
		}); err == nil && len(eps) > 0 {
			c.csgAddr = eps[0].Addr()
		}
	}

	switch strat {
	case agentproto.CSGStrategyPassthrough:
		return c.preparePassthroughLocked(ctx, in)

	case agentproto.CSGStrategyClientInject:
		return c.prepareClientInjectLocked(ctx, in)

	case agentproto.CSGStrategyPubStub:
		return c.preparePubStubLocked(ctx, in)

	case agentproto.CSGStrategyMockServer:
		return c.prepareMockServerLocked(ctx, in)

	default:
		return &SimPrepareOutput{SandboxReport: c.buildReportLocked()}, nil
	}
}

func (c *SimController) resolveViaPipelineLocked(ctx context.Context, in SimPrepareInput) (*DialTargetResolution, error) {
	spec := in.ProcessSpec
	if spec.ListenPort == 0 && in.ListenPort > 0 {
		spec.ListenPort = in.ListenPort
	}
	if spec.CSGAddr == "" && c.csgAddr != "" {
		spec.CSGAddr = c.csgAddr
	}
	res, err := ResolveDialTarget(ctx, DialTargetResolveInput{
		Strategy:         c.strategy,
		CSGAddr:          c.csgAddr,
		ExplicitDialAddr: in.ExplicitDialAddr,
		FallbackHostIP:   in.FallbackHostIP,
		ProcessSpec:      spec,
		IngressServices:  in.IngressServices,
		TargetServices:   in.TargetServices,
		Snapshots:        in.Snapshots,
		StrictPin:        in.StrictPin,
		BindAddrBegin:    in.BindAddrBegin,
		BindAddrEnd:      in.BindAddrEnd,
		ProcRoot:         in.ProcRoot,
		RootPath:         in.RootPath,
		CLICSGAddrs:      in.CLICSGAddrs,
		VerifyProc:       in.VerifyProc,
		Timeout:          c.timeout,
	})
	if res != nil {
		c.resolution = res
		if res.CSGEndpoint != "" {
			c.csgAddr = res.CSGEndpoint
		}
		for _, r := range res.Resolutions {
			c.upsertResolutionLocked(r)
		}
		return res, nil
	}
	if err != nil {
		var meshErr *MeshUnsupportedError
		var driftErr *DialTargetDriftError
		var ambigErr *AmbiguousTargetError
		var notPubErr *ServiceNotPublishedError
		switch {
		case errors.As(err, &meshErr):
			c.errCode = agentproto.ErrCodeCSGDataPlaneMeshUnsupported
			c.errMsg = meshErr.Error()
			if meshErr.Snapshot != nil {
				c.resolution = meshErr.Snapshot
				if meshErr.Snapshot.CSGEndpoint != "" {
					c.csgAddr = meshErr.Snapshot.CSGEndpoint
				}
			}
		case errors.As(err, &driftErr):
			c.errCode = agentproto.ErrCodeDialTargetDrift
			c.errMsg = driftErr.Error()
			if driftErr.Snapshot != nil {
				c.resolution = driftErr.Snapshot
				if driftErr.Snapshot.CSGEndpoint != "" {
					c.csgAddr = driftErr.Snapshot.CSGEndpoint
				}
			}
		case errors.As(err, &ambigErr):
			c.errCode = agentproto.ErrCodeAmbiguousTarget
			c.errMsg = ambigErr.Error()
			if ambigErr.Snapshot != nil {
				c.resolution = ambigErr.Snapshot
				if ambigErr.Snapshot.CSGEndpoint != "" {
					c.csgAddr = ambigErr.Snapshot.CSGEndpoint
				}
			}
		case errors.As(err, &notPubErr):
			c.errCode = agentproto.ErrCodeServiceNotPublished
			c.errMsg = notPubErr.Error()
			if notPubErr.Snapshot != nil {
				c.resolution = notPubErr.Snapshot
				if notPubErr.Snapshot.CSGEndpoint != "" {
					c.csgAddr = notPubErr.Snapshot.CSGEndpoint
				}
			}
		default:
			c.errMsg = err.Error()
		}
	}
	return nil, err
}

func (c *SimController) preparePassthroughLocked(ctx context.Context, in SimPrepareInput) (*SimPrepareOutput, error) {
	res, err := c.resolveViaPipelineLocked(ctx, in)
	if err != nil {
		return nil, err
	}
	return &SimPrepareOutput{
		TargetDialAddr: res.DialAddr,
		ResolvedPID:    res.ResolvedPID,
		Resolution:     res,
		SandboxReport:  c.buildReportLocked(),
	}, nil
}

func (c *SimController) prepareClientInjectLocked(ctx context.Context, in SimPrepareInput) (*SimPrepareOutput, error) {
	if c.csgAddr == "" && strings.TrimSpace(in.ExplicitDialAddr) == "" {
		return nil, fmt.Errorf("CLIENT_INJECT 模式缺少可用 CSG 控制面端点 csg_addr")
	}
	targets := collectTargetServices(in.TargetServices, in.Snapshots)
	if len(targets) == 0 && len(in.IngressServices) == 0 && strings.TrimSpace(in.ExplicitDialAddr) == "" {
		return &SimPrepareOutput{SandboxReport: c.buildReportLocked()}, nil
	}

	res, err := c.resolveViaPipelineLocked(ctx, in)
	if err != nil {
		return nil, err
	}
	return &SimPrepareOutput{
		TargetDialAddr: res.DialAddr,
		ResolvedPID:    res.ResolvedPID,
		Resolution:     res,
		SandboxReport:  c.buildReportLocked(),
	}, nil
}

func (c *SimController) preparePubStubLocked(ctx context.Context, in SimPrepareInput) (*SimPrepareOutput, error) {
	if c.csgAddr == "" {
		return nil, fmt.Errorf("PUB_STUB 模式缺少可用 CSG 控制面端点 csg_addr")
	}
	if in.MockDataPort == 0 {
		return nil, fmt.Errorf("PUB_STUB 模式缺少本地 Mock 监听端口")
	}
	targets := collectTargetServices(in.TargetServices, in.Snapshots)
	if len(targets) == 0 {
		return &SimPrepareOutput{SandboxReport: c.buildReportLocked()}, nil
	}

	client, err := csgdlink.Dial(c.csgAddr, c.timeout)
	if err != nil {
		return nil, fmt.Errorf("连接 CSG %s 失败: %w", c.csgAddr, err)
	}
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			_ = client.Close()
		}
	}()

	if _, err := client.Register(c.timeout); err != nil {
		return nil, fmt.Errorf("dlink REGISTER 失败: %w", err)
	}
	if _, err := client.ClientID(c.timeout); err != nil {
		return nil, fmt.Errorf("dlink CLIENT_ID 失败: %w", err)
	}

	// Preflight Sub == 0 gate (NEVER call GET_BIND_ADDR or FREE_BIND_ADDR).
	for _, svc := range targets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		insts, err := client.Sub(svc, c.timeout)
		_ = client.Unsub(svc, c.timeout)
		if err != nil {
			return nil, fmt.Errorf("PUB_STUB 前置 Sub 检测 %s 失败: %w", svc, err)
		}
		if len(insts) > 0 {
			c.errCode = ErrCodeServiceAlreadyPublished
			c.errMsg = fmt.Sprintf("服务 %s 当前在线存在 %d 个真实实例，禁止 PUB_STUB 抢占", svc, len(insts))
			return nil, fmt.Errorf("%w: %s", ErrServiceAlreadyPublished, c.errMsg)
		}
	}

	stubURI := fmt.Sprintf("tcp://ipv4:127.0.0.1:%d", in.MockDataPort)
	for _, svc := range targets {
		if err := client.Pub(svc, stubURI, c.timeout); err != nil {
			// Roll back any already-published stubs on partial failure
			for _, prev := range c.activeStubs {
				_ = client.Unpub(prev.serviceName, prev.addr, c.timeout)
			}
			c.activeStubs = nil
			return nil, fmt.Errorf("dlink PUB %s 失败: %w", svc, err)
		}
		c.activeStubs = append(c.activeStubs, publishedStub{serviceName: svc, addr: stubURI})
		c.resolutions = append(c.resolutions, agentproto.CSGResolution{
			ServiceName:   svc,
			Strategy:      string(agentproto.CSGStrategyPubStub),
			EffectiveAddr: stubURI,
			PubStubActive: true,
		})
	}

	c.stubClient = client
	cleanupOnErr = false

	out := &SimPrepareOutput{SandboxReport: c.buildReportLocked()}
	if len(in.IngressServices) > 0 || strings.TrimSpace(in.ExplicitDialAddr) != "" {
		// 对 PUB_STUB 入站调用同样复用 D1 解析底座（仅当入站服务非纯桩服务时）
		targetSet := make(map[string]struct{}, len(targets))
		for _, t := range targets {
			targetSet[t] = struct{}{}
		}
		var ingressToResolve []string
		for _, svc := range in.IngressServices {
			if _, isStub := targetSet[svc]; !isStub {
				ingressToResolve = append(ingressToResolve, svc)
			}
		}
		if len(ingressToResolve) > 0 || strings.TrimSpace(in.ExplicitDialAddr) != "" {
			subIn := in
			subIn.IngressServices = ingressToResolve
			if res, rErr := c.resolveViaPipelineLocked(ctx, subIn); rErr != nil {
				// 失败时立即回滚刚刚发布的 PUB 桩，避免残留
				for _, st := range c.activeStubs {
					_ = client.Unpub(st.serviceName, st.addr, 2*time.Second)
				}
				_ = client.Close()
				c.stubClient = nil
				c.activeStubs = nil
				return nil, rErr
			} else if res != nil {
				out.TargetDialAddr = res.DialAddr
				out.ResolvedPID = res.ResolvedPID
				out.Resolution = res
			}
		}
	}
	out.SandboxReport = c.buildReportLocked()
	return out, nil
}

func (c *SimController) prepareMockServerLocked(ctx context.Context, in SimPrepareInput) (*SimPrepareOutput, error) {
	// D2 (v0.4.0): 仅当在线纯 dophi_mesh SUT 且无动态端口池时拦截 422；不接触真实 CSG
	var preRes *DialTargetResolution
	if len(in.IngressServices) > 0 || strings.TrimSpace(in.ExplicitDialAddr) != "" {
		res, rErr := c.resolveViaPipelineLocked(ctx, in)
		if rErr != nil {
			return nil, rErr
		}
		preRes = res
	}
	mock := csgmock.NewMockCSGServer("127.0.0.1:0")
	mock.EnableMeshToTCPRewrite(true)

	hasExplicitRange := in.BindAddrBegin > 0 || in.BindAddrEnd > 0
	effBegin, effEnd := csgmock.DefaultBindAddrBegin, csgmock.DefaultBindAddrEnd
	if hasExplicitRange {
		if in.BindAddrBegin > 0 {
			effBegin = in.BindAddrBegin
		}
		if in.BindAddrEnd > 0 {
			effEnd = in.BindAddrEnd
		}
		if err := mock.SetBindAddrRange(effBegin, effEnd); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidBindConfig, err)
		}
	}
	if strings.TrimSpace(in.BindAddrIP) != "" {
		if err := mock.SetBindAddrIP(in.BindAddrIP); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidBindConfig, err)
		}
	}
	if strings.TrimSpace(in.BindAckFormat) != "" {
		if err := mock.SetBindAckFormat(in.BindAckFormat); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidBindConfig, err)
		}
	}
	if in.ListenPort > 0 && (!hasExplicitRange || (in.ListenPort >= effBegin && in.ListenPort <= effEnd)) {
		mock.SetPreferredBindPort(in.ListenPort)
	}

	mock.SetSubObservedHook(func(_ uint32, serviceName string) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.subSet[serviceName] = struct{}{}
	})
	mock.SetMeshOnlySubHook(func(serviceName string) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.meshOnlySvcs = appendUniqueString(c.meshOnlySvcs, serviceName)
	})
	ingressSet := make(map[string]struct{}, len(in.IngressServices))
	for _, svc := range in.IngressServices {
		if t := strings.TrimSpace(svc); t != "" {
			ingressSet[t] = struct{}{}
			ingressSet[csgmock.NormalizeServiceName(t)] = struct{}{}
		}
	}
	mock.SetPubObservedHook(func(inst csgdlink.Instance) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if inst.Name64 != "" {
			c.pubSet[inst.Name64] = struct{}{}
		}
		effective := csgdlink.RewriteMeshAddrToTCP(inst.Addr)
		hp, ok := csgdlink.ParseTCPTarget(effective)
		if !ok || hp == "" {
			return
		}
		matchesIngress := false
		if len(ingressSet) > 0 {
			_, exact := ingressSet[inst.Name64]
			_, norm := ingressSet[csgmock.NormalizeServiceName(inst.Name64)]
			matchesIngress = exact || norm
		}
		if matchesIngress || (len(ingressSet) == 0 && c.publishedTargetAddr == "") {
			c.publishedTargetAddr = hp
			c.upsertResolutionLocked(agentproto.CSGResolution{
				ServiceName:   inst.Name64,
				Strategy:      string(agentproto.CSGStrategyMockServer),
				OriginalAddr:  inst.Addr,
				EffectiveAddr: hp,
				MeshRewritten: effective != inst.Addr,
				Note:          "SUT 动态 PUB 更新入站重放目标",
			})
		}
	})

	seeded := make(map[string]struct{})
	for _, snap := range in.Snapshots {
		if strings.TrimSpace(snap.ServiceName) == "" {
			continue
		}
		seeded[snap.ServiceName] = struct{}{}
		mock.SeedInstance(csgdlink.Instance{
			ClientID: 1,
			Name32:   snap.ServiceName,
			Addr:     snap.Addr,
			Name64:   snap.ServiceName,
		})
		effective := csgdlink.RewriteMeshAddrToTCP(snap.Addr)
		c.resolutions = append(c.resolutions, agentproto.CSGResolution{
			ServiceName:   snap.ServiceName,
			Strategy:      string(agentproto.CSGStrategyMockServer),
			OriginalAddr:  snap.Addr,
			EffectiveAddr: effective,
			MeshRewritten: effective != snap.Addr,
		})
	}

	if in.MockDataPort > 0 {
		for _, svc := range in.TargetServices {
			if _, ok := seeded[svc]; ok || strings.TrimSpace(svc) == "" {
				continue
			}
			stubURI := fmt.Sprintf("tcp://ipv4:127.0.0.1:%d", in.MockDataPort)
			mock.SeedInstance(csgdlink.Instance{
				ClientID: 1,
				Name32:   svc,
				Addr:     stubURI,
				Name64:   svc,
			})
			c.resolutions = append(c.resolutions, agentproto.CSGResolution{
				ServiceName:   svc,
				Strategy:      string(agentproto.CSGStrategyMockServer),
				EffectiveAddr: stubURI,
			})
		}
	}

	if err := mock.Start(); err != nil {
		return nil, fmt.Errorf("启动 MockCSGServer 失败: %w", err)
	}
	c.mockCSG = mock

	out := &SimPrepareOutput{
		MockCSGServer: mock,
		SandboxReport: c.buildReportLocked(),
	}
	if preRes != nil {
		out.TargetDialAddr = preRes.DialAddr
		out.ResolvedPID = preRes.ResolvedPID
		out.Resolution = preRes
	}
	return out, nil
}

// Cleanup idempotently unpublishes stubs and shuts down MockCSGServer across all 5 exits.
func (c *SimController) Cleanup() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cleaned {
		return nil
	}
	c.cleaned = true

	var firstErr error
	if c.stubClient != nil {
		for _, st := range c.activeStubs {
			if err := c.stubClient.Unpub(st.serviceName, st.addr, 2*time.Second); err != nil && firstErr == nil {
				firstErr = err
			}
			c.unpubSvcs = append(c.unpubSvcs, st.serviceName)
		}
		if err := c.stubClient.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		c.stubClient = nil
		c.activeStubs = nil
	}

	if c.mockCSG != nil {
		if err := c.mockCSG.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ResolveTargetDialAddr returns the latest SUT ingress ip:port observed via PUB in MOCK_SERVER mode.
func (c *SimController) ResolveTargetDialAddr() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.publishedTargetAddr
}

func (c *SimController) upsertResolutionLocked(res agentproto.CSGResolution) {
	for i := range c.resolutions {
		if c.resolutions[i].ServiceName == res.ServiceName && c.resolutions[i].Note == res.Note {
			c.resolutions[i] = res
			return
		}
	}
	c.resolutions = append(c.resolutions, res)
}

// Report returns the immutable CSGSandboxReport reflecting observed sandbox subscriptions and cleanup status.
func (c *SimController) Report() *agentproto.CSGSandboxReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buildReportLocked()
}

func (c *SimController) buildReportLocked() *agentproto.CSGSandboxReport {
	rep := &agentproto.CSGSandboxReport{
		Strategy:         c.strategy,
		CSGAddr:          c.csgAddr,
		Resolutions:      append([]agentproto.CSGResolution(nil), c.resolutions...),
		UnpublishedStubs: append([]string(nil), c.unpubSvcs...),
		RealCSGLeakCount: 0,
		CleanupCompleted: c.cleaned || c.strategy == agentproto.CSGStrategyPassthrough || c.strategy == agentproto.CSGStrategyClientInject,
		ErrorCode:        c.errCode,
		ErrorMessage:     c.errMsg,
	}
	if c.mockCSG != nil {
		rep.MockCSGAddr = c.mockCSG.Addr()
		rep.MeshRewrites = c.mockCSG.MeshRewriteCount()
		rep.AllocatedBindPorts = c.mockCSG.AllocatedBindPorts()
	}
	if len(c.subSet) > 0 {
		subs := make([]string, 0, len(c.subSet))
		for s := range c.subSet {
			subs = append(subs, s)
		}
		sort.Strings(subs)
		rep.SandboxSubscribedSvcs = subs
	}
	if len(c.pubSet) > 0 {
		pubs := make([]string, 0, len(c.pubSet))
		for s := range c.pubSet {
			pubs = append(pubs, s)
		}
		sort.Strings(pubs)
		rep.SandboxPublishedSvcs = pubs
	}
	if c.resolution != nil {
		rep.ResolvedDialAddr = c.resolution.DialAddr
		rep.ResolvedTransport = c.resolution.Transport
		rep.ResolvedPID = c.resolution.ResolvedPID
		if c.resolution.CSGEndpoint != "" {
			rep.ResolvedCSGEndpoint = c.resolution.CSGEndpoint
		} else {
			rep.ResolvedCSGEndpoint = c.csgAddr
		}
		rep.ResolvedTenantRoot = c.resolution.TenantRoot
		rep.ResolveSource = c.resolution.ResolveSource
		rep.RegisteredDialAddr = c.resolution.RegisteredDialAddr
		rep.DialTargetAdapted = c.resolution.Adapted
		rep.StrictPin = c.resolution.StrictPin
		rep.AdaptationNote = c.resolution.AdaptationNote
		if len(c.resolution.Candidates) > 0 {
			rep.Candidates = append([]agentproto.DialTargetCandidate(nil), c.resolution.Candidates...)
		}
	}
	return rep
}

func collectTargetServices(explicit []string, snaps []agentproto.CSGSnapshotRecord) []string {
	var out []string
	seen := make(map[string]struct{})
	for _, s := range explicit {
		if t := strings.TrimSpace(s); t != "" {
			if _, ok := seen[t]; !ok {
				seen[t] = struct{}{}
				out = append(out, t)
			}
		}
	}
	for _, snap := range snaps {
		if t := strings.TrimSpace(snap.ServiceName); t != "" {
			if _, ok := seen[t]; !ok {
				seen[t] = struct{}{}
				out = append(out, t)
			}
		}
	}
	return out
}
