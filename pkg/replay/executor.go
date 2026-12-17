package replay

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
)

// ReplayExecutor 离线隔离重放执行器
type ReplayExecutor struct {
	mu            sync.Mutex
	activeTasks   map[uint64]context.CancelFunc
	taskResults   map[uint64]*agentproto.ReplayTaskResultResp
	mockListener  net.Listener
	mockPort      uint16
	dialAddr      string
	dialResolver  func() string
	eventInjector EventInjectorFunc
}

// NewReplayExecutor 创建重放执行器
func NewReplayExecutor() *ReplayExecutor {
	return &ReplayExecutor{
		activeTasks: make(map[uint64]context.CancelFunc),
		taskResults: make(map[uint64]*agentproto.ReplayTaskResultResp),
	}
}

// MockPort 获取当前 Mock 监听端口
func (e *ReplayExecutor) MockPort() uint16 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.mockPort
}

// SetTargetDialOverride 设置入站重放连接目标覆盖地址 (如 CLIENT_INJECT 动态解析到的 ip:port)
func (e *ReplayExecutor) SetTargetDialOverride(addr string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dialAddr = addr
}

// SetTargetDialResolver 设置动态入站重放目标地址解析器 (如 MOCK_SERVER 观测到 SUT PUB 后实时更新的 ip:port)
func (e *ReplayExecutor) SetTargetDialResolver(fn func() string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dialResolver = fn
}

// SetEventInjector 注册纯 Go 契约事件注入器 (ADR-42 D2/D5)
func (e *ReplayExecutor) SetEventInjector(fn EventInjectorFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.eventInjector = fn
}

// EnsureMockListener 在重放启动前预绑定本地 MockServer 监听端口供 CSG PUB_STUB 注册使用
func (e *ReplayExecutor) EnsureMockListener() (uint16, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.mockListener != nil && e.mockPort > 0 {
		return e.mockPort, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("预绑定 MockServer 监听失败: %w", err)
	}
	e.mockListener = ln
	e.mockPort = uint16(ln.Addr().(*net.TCPAddr).Port)
	return e.mockPort, nil
}

// CloseMockListener 释放尚未进入 ExecuteWithMatcher 的预绑定 MockListener
func (e *ReplayExecutor) CloseMockListener() {
	e.mu.Lock()
	ln := e.mockListener
	e.mockListener = nil
	e.mockPort = 0
	e.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
}

// AttachCSGSandboxReport 将 CSG 仿真与 5 出口自洁报告附加到已完成的重放任务结果上
func (e *ReplayExecutor) AttachCSGSandboxReport(taskID uint64, report *agentproto.CSGSandboxReport, errCode string) {
	if report == nil && errCode == "" {
		return
	}
	sanitizeSandboxReport(report)
	cleanErrCode := cleanReplayStr(errCode)
	e.mu.Lock()
	defer e.mu.Unlock()
	res, ok := e.taskResults[taskID]
	if !ok || res == nil {
		return
	}
	res.CSGSandboxReport = report
	if cleanErrCode != "" {
		res.ErrorCode = cleanErrCode
	}
}

// SaveErrorResult 兜底写入失败结果，避免执行器 panic 或异常中断导致控制面轮询无限等待
func (e *ReplayExecutor) SaveErrorResult(taskID uint64, errMsg string) {
	msg := cleanReplayStr(errMsg)
	e.saveResult(taskID, &agentproto.ReplayTaskResultResp{
		TaskID:              taskID,
		Status:              "ERROR",
		ObservedEgressCalls: []agentproto.ObservedEgressCall{},
		Details:             msg,
	})
}

// Execute 执行重放任务
func (e *ReplayExecutor) Execute(ctx context.Context, req agentproto.ExecuteReplayReq) (*agentproto.ReplayTaskResultResp, error) {
	return e.ExecuteWithMatcher(ctx, req, nil)
}

// ExecuteWithMatcher 执行重放任务，支持传入外部共享的 Mock 匹配器 (如与 EgressProxy 共享，ADR-12, M13)
func (e *ReplayExecutor) ExecuteWithMatcher(ctx context.Context, req agentproto.ExecuteReplayReq, existingMatcher *ScopedMockMatcher) (*agentproto.ReplayTaskResultResp, error) {
	taskCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	e.mu.Lock()
	e.activeTasks[req.TaskID] = cancel
	e.mu.Unlock()

	defer func() {
		e.mu.Lock()
		delete(e.activeTasks, req.TaskID)
		e.mu.Unlock()
	}()

	timeout := 30 * time.Second
	if req.TimeoutMs > 0 {
		timeout = time.Duration(req.TimeoutMs) * time.Millisecond
	}

	// 1. 初始化 Mock 匹配器
	matcher := existingMatcher
	if matcher == nil {
		matcher = NewScopedMockMatcher()
		for _, mng := range req.MngMocks {
			if len(mng) > 22 {
				matcher.AddMngMock(mng[22], mng)
			}
		}
		for recID, rules := range req.ScopedEgressMocks {
			for _, rule := range rules {
				_ = matcher.RegisterScopedDownstreamRule(recID, rule)
			}
		}
		for _, ingItem := range req.IngressItems {
			matcher.SetRecordStrictMatch(ingItem.RecordID, ingItem.StrictMockMatch)
		}
		for _, rule := range req.GlobalFallbackMocks {
			_ = matcher.RegisterGlobalFallbackRule(rule)
		}
		for i, eg := range req.EgressMocks {
			parsed, err := crosrpc.ParsePacket(eg)
			if err == nil {
				recID := uint64(i + 1)
				svc, op := "", ""
				if parsed.Req != nil {
					svc = parsed.Req.ServiceName
					op = parsed.Req.Operation
				} else if parsed.Rsp != nil {
					svc = parsed.Rsp.ServiceName
					op = parsed.Rsp.Operation
				}
				if svc != "" {
					var payload []byte
					if len(eg) > parsed.PayloadOffset {
						payload = eg[parsed.PayloadOffset:]
					}
					matcher.AddScopedMock(recID, svc, op, payload, [][]byte{eg})
					matcher.AddGlobalFallback(svc, op, payload, [][]byte{eg})
				}
			}
		}
	}

	if len(req.ProcessSpec.Downstreams) > 0 {
		epTags := make(map[string]string)
		for _, ds := range req.ProcessSpec.Downstreams {
			if ds.DstTag != "" {
				addr := net.JoinHostPort(ds.IP, strconv.Itoa(int(ds.Port)))
				epTags[addr] = ds.DstTag
				if ds.IP != "127.0.0.1" {
					epTags[net.JoinHostPort("127.0.0.1", strconv.Itoa(int(ds.Port)))] = ds.DstTag
				}
			}
		}
		matcher.SetEndpointTags(epTags)
	}

	// 2. 启动或复用预绑定的本地 MockServer
	e.mu.Lock()
	mockLn := e.mockListener
	e.mu.Unlock()
	if mockLn == nil {
		var lErr error
		mockLn, lErr = net.Listen("tcp", "127.0.0.1:0")
		if lErr != nil {
			return nil, fmt.Errorf("启动 MockServer 失败: %w", lErr)
		}
		e.mu.Lock()
		e.mockListener = mockLn
		e.mockPort = uint16(mockLn.Addr().(*net.TCPAddr).Port)
		e.mu.Unlock()
	}
	matcher.AddStubEndpoint(mockLn.Addr().String())
	if port := e.MockPort(); port > 0 {
		matcher.AddStubEndpoint(net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
	}
	defer func() {
		_ = mockLn.Close()
		e.mu.Lock()
		if e.mockListener == mockLn {
			e.mockListener = nil
			e.mockPort = 0
		}
		e.mu.Unlock()
	}()

	// 异步监听出站 Mock 连接
	go func() {
		for {
			conn, err := mockLn.Accept()
			if err != nil {
				return
			}
			go e.handleMockConn(taskCtx, conn, matcher)
		}
	}()

	// 3. 构造待执行请求序列并封装拨号/MNG建连复用逻辑
	type reqItem struct {
		recordID uint64
		rawReq   []byte
	}
	var items []reqItem
	if len(req.IngressItems) > 0 {
		items = make([]reqItem, len(req.IngressItems))
		for i, it := range req.IngressItems {
			items[i] = reqItem{recordID: it.RecordID, rawReq: it.RawReq}
		}
	} else {
		items = make([]reqItem, len(req.IngressRequests))
		for i, r := range req.IngressRequests {
			items[i] = reqItem{recordID: uint64(i + 1), rawReq: r}
		}
	}

	e.mu.Lock()
	overrideAddr := e.dialAddr
	dialResolver := e.dialResolver
	eventInjector := e.eventInjector
	e.mu.Unlock()

	var eventOrch *EventOrchestrator
	if len(req.EventInjectionPlans) > 0 {
		eventOrch = NewEventOrchestrator(req.EventInjectionPlans, eventInjector)
		matcher.SetHitObserver(eventOrch.ObserveMockHit)
		defer matcher.SetHitObserver(nil)
	}

	resolveDialIP := func(candidates ...string) string {
		for _, raw := range candidates {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				continue
			}
			trimmed = strings.TrimPrefix(trimmed, "tcp://")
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

	normalizeDialHostPort := func(raw string) (string, error) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return "", nil
		}
		if strings.HasPrefix(trimmed, "dophi_mesh://") {
			return "", fmt.Errorf("%s: 目标服务当前仅发布 dophi_mesh:// 协议，需先在运行环境合入 cros_tcpadapter 修复包（K7）以启用 TCP 承载后方可执行注入", agentproto.ErrCodeCSGDataPlaneMeshUnsupported)
		}
		trimmed = strings.TrimPrefix(trimmed, "tcp://")
		trimmed = strings.TrimPrefix(trimmed, "ipv4:")
		host, portStr, err := net.SplitHostPort(trimmed)
		if err != nil {
			return "", fmt.Errorf("非法拨号目标地址 %q: %w", raw, err)
		}
		ip := net.ParseIP(strings.TrimSpace(host))
		if ip == nil {
			return "", fmt.Errorf("非法拨号目标 IP %q", host)
		}
		if ip.IsUnspecified() {
			host = resolveDialIP(req.ProcessSpec.ListenIP, req.FallbackHostIP, "127.0.0.1")
		} else if v4 := ip.To4(); v4 != nil {
			host = v4.String()
		}
		return net.JoinHostPort(host, portStr), nil
	}

	resolveTargetAddr := func() (string, error) {
		if dialResolver != nil {
			if addr := strings.TrimSpace(dialResolver()); addr != "" {
				return normalizeDialHostPort(addr)
			}
		}
		if overrideAddr != "" {
			return normalizeDialHostPort(overrideAddr)
		}
		if strings.TrimSpace(req.ExplicitDialAddr) != "" {
			return normalizeDialHostPort(req.ExplicitDialAddr)
		}
		if req.ProcessSpec.IsPureMesh() && len(items) > 0 && req.CSGStrategy != agentproto.CSGStrategyMockServer {
			return "", fmt.Errorf("%s: 目标服务当前仅发布 dophi_mesh:// 协议，需先在运行环境合入 cros_tcpadapter 修复包（K7）以启用 TCP 承载后方可执行注入", agentproto.ErrCodeCSGDataPlaneMeshUnsupported)
		}
		if req.ProcessSpec.ListenPort > 0 {
			dialIP := resolveDialIP(req.ProcessSpec.ListenIP, req.FallbackHostIP, "127.0.0.1")
			return net.JoinHostPort(dialIP, strconv.Itoa(int(req.ProcessSpec.ListenPort))), nil
		}
		return "", nil
	}
	waitResolvedAddr := func(budget time.Duration, exclude string) string {
		if dialResolver == nil || budget <= 0 {
			return ""
		}
		deadline := time.NewTimer(budget)
		defer deadline.Stop()
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			if addr := strings.TrimSpace(dialResolver()); addr != "" && addr != exclude {
				if norm, nErr := normalizeDialHostPort(addr); nErr == nil && norm != "" {
					return norm
				}
				return addr
			}
			select {
			case <-taskCtx.Done():
				return ""
			case <-deadline.C:
				return ""
			case <-ticker.C:
			}
		}
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}

	dialAndSendMng := func() (net.Conn, *crosrpc.StreamFramer, error) {
		targetAddr, addrErr := resolveTargetAddr()
		if addrErr != nil {
			return nil, nil, addrErr
		}
		if targetAddr == "" && dialResolver != nil {
			budget := timeout
			if budget > 3*time.Second {
				budget = 3 * time.Second
			}
			targetAddr = waitResolvedAddr(budget, "")
		}
		if targetAddr == "" {
			return nil, nil, fmt.Errorf("连接目标进程地址失败: 未指定监听端口且 MOCK_SERVER 尚未观测到 SUT PUB 发布")
		}
		conn, dErr := dialer.DialContext(taskCtx, "tcp", targetAddr)
		if dErr != nil && dialResolver != nil && strings.TrimSpace(dialResolver()) == "" {
			budget := timeout
			if budget > 1500*time.Millisecond {
				budget = 1500 * time.Millisecond
			}
			if dynAddr := waitResolvedAddr(budget, targetAddr); dynAddr != "" {
				targetAddr = dynAddr
				conn, dErr = dialer.DialContext(taskCtx, "tcp", targetAddr)
			}
		}
		if dErr != nil {
			return nil, nil, fmt.Errorf("连接目标进程地址 %s 失败: %w", targetAddr, dErr)
		}
		for _, mng := range req.MngMocks {
			mngToSend := NormalizeFrameTransportForTCP(mng)
			if _, wErr := conn.Write(mngToSend); wErr != nil {
				_ = conn.Close()
				return nil, nil, fmt.Errorf("写入 MNG 消息失败: %w", wErr)
			}
		}
		return conn, crosrpc.NewStreamFramer(crosrpc.MaxPayloadLen), nil
	}

	total := len(items)
	passed := 0
	itemDetails := make([]agentproto.ReplayItemDetail, 0, total)

	buildResult := func(status string) *agentproto.ReplayTaskResultResp {
		detailsJSON, _ := json.Marshal(itemDetails)
		return &agentproto.ReplayTaskResultResp{
			TaskID:              req.TaskID,
			Status:              status,
			TotalRequests:       total,
			PassedRequests:      passed,
			MockHitCount:        matcher.MockHitCount(),
			MockMissCount:       matcher.MockMissCount(),
			Items:               itemDetails,
			MockEvents:          matcher.MockEvents(),
			EventTraces:         eventOrch.AllTraces(),
			ObservedEgressCalls: matcher.ObservedEgressCalls(),
			Details:             string(detailsJSON),
		}
	}

	var targetConn net.Conn
	var framer *crosrpc.StreamFramer
	defer func() {
		if targetConn != nil {
			_ = targetConn.Close()
		}
	}()

	var initDialErr error
	targetConn, framer, initDialErr = dialAndSendMng()
	if initDialErr != nil {
		for i, item := range items {
			svcName, opName, snoStr := extractReqFrameMeta(item.rawReq)
			itemDetails = append(itemDetails, agentproto.ReplayItemDetail{
				RecordID:     item.recordID,
				SeqNo:        int64(i + 1),
				ServiceName:  svcName,
				Operation:    opName,
				SNO:          snoStr,
				Status:       "ERROR",
				ErrorMessage: initDialErr.Error(),
			})
		}
		res := buildResult("ERROR")
		res.Details = initDialErr.Error()
		e.saveResult(req.TaskID, res)
		return res, nil
	}

	// 4. 逐条注入入站请求并等待应答（支持 MsgTypeRspSeg 多分片聚合及单条异常断连重连隔离）
	for i, item := range items {
		select {
		case <-taskCtx.Done():
			res := buildResult("CANCELLED")
			e.saveResult(req.TaskID, res)
			return res, nil
		default:
		}

		matcher.SetActiveRecordID(item.recordID)
		svcName, opName, snoStr := extractReqFrameMeta(item.rawReq)
		itemDetail := agentproto.ReplayItemDetail{
			RecordID:    item.recordID,
			SeqNo:       int64(i + 1),
			ServiceName: svcName,
			Operation:   opName,
			SNO:         snoStr,
			Status:      "ERROR",
		}
		itemStart := time.Now()

		// 若前序请求因超时/EOF 关闭了连接，在本条请求前重连目标进程（单条故障隔离）
		if targetConn == nil {
			var reconnErr error
			targetConn, framer, reconnErr = dialAndSendMng()
			if reconnErr != nil {
				itemDetail.LatencyUs = time.Since(itemStart).Microseconds()
				itemDetail.ErrorMessage = fmt.Sprintf("请求 #%d 重连目标进程失败: %v", i+1, reconnErr)
				traces, _ := matcher.MockEventsForRecord(item.recordID)
				itemDetail.MockTrace = traces
				itemDetails = append(itemDetails, itemDetail)
				continue
			}
		}

		reqToSend := NormalizeFrameTransportForTCP(item.rawReq)
		if _, err := targetConn.Write(reqToSend); err != nil {
			_ = targetConn.Close()
			targetConn = nil
			framer = nil
			// 复建长连接并重试写入一次，避免前一次半关连接引发误判
			reConn, reFramer, reconnErr := dialAndSendMng()
			if reconnErr == nil {
				if _, retryErr := reConn.Write(reqToSend); retryErr == nil {
					targetConn = reConn
					framer = reFramer
					err = nil
				} else {
					_ = reConn.Close()
					err = retryErr
				}
			} else {
				err = reconnErr
			}
			if err != nil {
				itemDetail.LatencyUs = time.Since(itemStart).Microseconds()
				itemDetail.ErrorMessage = fmt.Sprintf("请求 #%d (RecordID=%d) 写入失败: %v", i+1, item.recordID, err)
				traces, _ := matcher.MockEventsForRecord(item.recordID)
				itemDetail.MockTrace = traces
				itemDetails = append(itemDetails, itemDetail)
				continue
			}
		}

		// 检查是否为 Oneway 请求
		var reqType uint8
		if len(item.rawReq) > 24+136 {
			reqType = item.rawReq[24+136]
		}
		if reqType == crosrpc.ReqTypeOneway {
			itemDetail.LatencyUs = time.Since(itemStart).Microseconds()
			itemDetail.Status = "PASS"
			traces, hasMiss := matcher.MockEventsForRecord(item.recordID)
			itemDetail.MockTrace = traces
			if hasMiss {
				itemDetail.Status = "MOCK_MISS"
				if summary := formatMockMissSummary(traces); summary != "" {
					itemDetail.ErrorMessage = "下游 Mock 未命中: " + summary
				} else {
					itemDetail.ErrorMessage = "下游 Mock 未命中"
				}
			} else {
				passed++
			}
			eventOrch.MarkItemCompleted(item.recordID, itemDetail.Status == "PASS")
			itemDetails = append(itemDetails, itemDetail)
			continue
		}

		expectedSNO := binary.BigEndian.Uint64(item.rawReq[8:16])
		_ = targetConn.SetReadDeadline(time.Now().Add(timeout))

		// ADR-42 D5.2 唯一触发锚点：precondition_item_id 已完成 且 matcher.SetActiveRecordID(item.recordID) 已生效，在入站请求发出后异步触发注入与消费确认
		var eventDoneCh chan []agentproto.EventTraceEntry
		if eventOrch != nil && eventOrch.HasPlans(item.recordID) {
			eventDoneCh = make(chan []agentproto.EventTraceEntry, 1)
			recID := item.recordID
			go func() {
				eventDoneCh <- eventOrch.ExecuteForItem(taskCtx, recID, timeout)
			}()
		}

		var gotRsp bool
		var actualRspBytes []byte
		var actualRspSegsHex []string
		var timedOut bool
		var readErrMsg string
		buf := make([]byte, 65536)
		for !gotRsp {
			n, err := targetConn.Read(buf)
			if err != nil {
				if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
					timedOut = true
					readErrMsg = fmt.Sprintf("请求 #%d 等待响应超时 (%v)", i+1, timeout)
					break
				}
				if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
					readErrMsg = fmt.Sprintf("请求 #%d 对端连接关闭: %v", i+1, err)
					break
				}
				readErrMsg = fmt.Sprintf("请求 #%d 读取响应异常: %v", i+1, err)
				break
			}

			frames, fErr := framer.Feed(buf[:n])
			if fErr != nil {
				continue
			}
			for _, frame := range frames {
				frameData := frame.Data
				if len(frameData) >= 24 {
					sno := binary.BigEndian.Uint64(frameData[8:16])
					if sno == expectedSNO {
						msgType := frameData[22]
						if msgType == crosrpc.MsgTypeRspSeg {
							actualRspBytes = append(actualRspBytes, frameData...)
							actualRspSegsHex = append(actualRspSegsHex, hex.EncodeToString(frameData))
							continue
						}
						if msgType == crosrpc.MsgTypeRsp {
							actualRspBytes = append(actualRspBytes, frameData...)
							actualRspSegsHex = append(actualRspSegsHex, hex.EncodeToString(frameData))
							gotRsp = true
							break
						}
					}
				}
			}
		}

		itemDetail.LatencyUs = time.Since(itemStart).Microseconds()
		traces, hasMiss := matcher.MockEventsForRecord(item.recordID)
		itemDetail.MockTrace = traces
		itemDetail.ActualRspSegsHex = actualRspSegsHex
		if eventDoneCh != nil {
			itemDetail.EventTrace = <-eventDoneCh
		}

		if timedOut {
			// 关闭污染连接以免滞后回包或半残帧干扰下一条请求
			_ = targetConn.Close()
			targetConn = nil
			framer = nil
			if hasMiss {
				itemDetail.Status = "MOCK_MISS"
				if summary := formatMockMissSummary(traces); summary != "" {
					itemDetail.ErrorMessage = fmt.Sprintf("下游 Mock 未命中导致上游超时: %s (%s)", readErrMsg, summary)
				} else {
					itemDetail.ErrorMessage = "下游 Mock 未命中导致上游超时: " + readErrMsg
				}
			} else {
				itemDetail.Status = "TIMEOUT"
				if len(traces) == 0 {
					itemDetail.ErrorMessage = readErrMsg + "（期间未观测到下游 CROS RPC 出站调用：可能为被测进程内部耗时超过单请求超时阈值，或该接口依赖共享内存/进程间异步推送等非 RPC 侧通道而无法由网络层 Mock 触发，请结合被测进程日志核实）"
				} else {
					itemDetail.ErrorMessage = readErrMsg
				}
			}
			itemDetails = append(itemDetails, itemDetail)
			continue
		}

		if gotRsp && len(actualRspBytes) > 0 {
			itemDetail.ActualRspHex = hex.EncodeToString(actualRspBytes)
			if hasMiss {
				itemDetail.Status = "MOCK_MISS"
				if summary := formatMockMissSummary(traces); summary != "" {
					itemDetail.ErrorMessage = "上游已返回应答，但存在下游 Mock 未命中: " + summary
				} else {
					itemDetail.ErrorMessage = "上游已返回应答，但存在下游 Mock 未命中"
				}
			} else {
				itemDetail.Status = "PASS"
				passed++
			}
		} else {
			_ = targetConn.Close()
			targetConn = nil
			framer = nil
			itemDetail.Status = "ERROR"
			baseMsg := readErrMsg
			if baseMsg == "" {
				baseMsg = "未捕获到有效 CROS RPC 应答帧"
			}
			if hasMiss {
				itemDetail.Status = "MOCK_MISS"
				if summary := formatMockMissSummary(traces); summary != "" {
					itemDetail.ErrorMessage = fmt.Sprintf("%s (%s)", baseMsg, summary)
				} else {
					itemDetail.ErrorMessage = baseMsg
				}
			} else {
				itemDetail.ErrorMessage = baseMsg
			}
		}
		eventOrch.MarkItemCompleted(item.recordID, itemDetail.Status == "PASS")
		itemDetails = append(itemDetails, itemDetail)
	}

	status := "PASS"
	hasError := false
	hasTimeout := false
	hasMissItem := matcher.MockMissCount() > 0
	for _, d := range itemDetails {
		switch d.Status {
		case "ERROR":
			hasError = true
		case "TIMEOUT":
			hasTimeout = true
		case "MOCK_MISS":
			hasMissItem = true
		}
	}
	if hasError {
		status = "ERROR"
	} else if hasTimeout {
		status = "TIMEOUT"
	} else if hasMissItem {
		status = "MOCK_MISS"
	} else if passed < total {
		status = "FAILED"
	}

	result := buildResult(status)
	e.saveResult(req.TaskID, result)
	return result, nil
}

func formatMockMissSummary(traces []agentproto.MockTraceEvent) string {
	type missKey struct {
		service string
		op      string
		peer    string
	}
	var order []missKey
	counts := make(map[missKey]int)
	hitCount := 0
	for _, ev := range traces {
		if !ev.IsMiss {
			hitCount++
			continue
		}
		k := missKey{
			service: strings.TrimSpace(ev.ServiceName),
			op:      strings.TrimSpace(ev.Operation),
			peer:    strings.TrimSpace(ev.PeerAddr),
		}
		if _, exists := counts[k]; !exists {
			order = append(order, k)
		}
		counts[k]++
	}
	if len(order) == 0 {
		return ""
	}
	parts := make([]string, 0, len(order))
	for _, k := range order {
		svc := k.service
		if svc == "" {
			svc = "<unknown>"
		}
		op := k.op
		if op == "" {
			op = "<unknown>"
		}
		target := svc + "/" + op
		if k.peer != "" {
			target += "@" + k.peer
		}
		parts = append(parts, fmt.Sprintf("%s ×%d", target, counts[k]))
	}
	summary := "未命中: " + strings.Join(parts, ", ")
	if hitCount > 0 {
		summary = fmt.Sprintf("命中 %d 次; %s", hitCount, summary)
	}
	return summary
}

func extractReqFrameMeta(rawReq []byte) (serviceName, operation, sno string) {
	if len(rawReq) >= 16 {
		sno = strconv.FormatUint(binary.BigEndian.Uint64(rawReq[8:16]), 10)
	}
	parsed, err := crosrpc.ParsePacket(rawReq)
	if err == nil && parsed != nil {
		if parsed.Req != nil {
			return parsed.Req.ServiceName, parsed.Req.Operation, sno
		}
		if parsed.Rsp != nil {
			return parsed.Rsp.ServiceName, parsed.Rsp.Operation, sno
		}
	}
	return "", "", sno
}

func (e *ReplayExecutor) handleMockConn(ctx context.Context, conn net.Conn, matcher *ScopedMockMatcher) {
	defer conn.Close()
	dstAddr := ""
	if conn.LocalAddr() != nil {
		dstAddr = conn.LocalAddr().String()
	}
	framer := crosrpc.NewStreamFramer(crosrpc.MaxPayloadLen)
	buf := make([]byte, 32768)

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		n, err := conn.Read(buf)
		if err != nil {
			return
		}

		frames, err := framer.Feed(buf[:n])
		if err != nil {
			continue
		}

		for _, frame := range frames {
			matchRes, mErr := matcher.MatchAndHealWithDst(frame.Data, dstAddr)
			if mErr != nil || matchRes == nil {
				continue
			}

			if matchRes.Result == MatchMiss {
				// MOCK_MISS 保持静默，严禁向客户端写回任何字节，等待目标进程自身超时
				continue
			}

			for _, rspFrame := range matchRes.ResponseFrames {
				if _, wErr := conn.Write(rspFrame); wErr != nil {
					return
				}
			}
		}
	}
}

// Cancel 取消任务
func (e *ReplayExecutor) Cancel(taskID uint64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	cancel, ok := e.activeTasks[taskID]
	if ok {
		cancel()
		delete(e.activeTasks, taskID)
		return true
	}
	return false
}

// GetResult 获取任务结果
func (e *ReplayExecutor) GetResult(taskID uint64) (*agentproto.ReplayTaskResultResp, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	res, ok := e.taskResults[taskID]
	return res, ok
}

func (e *ReplayExecutor) saveResult(taskID uint64, res *agentproto.ReplayTaskResultResp) {
	SanitizeReplayTaskResult(res)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.taskResults[taskID] = res
}

// SanitizeReplayTaskResult 清洗重放任务结果中的所有字符串字段，清除 NUL 与非法 UTF-8 序列
func SanitizeReplayTaskResult(res *agentproto.ReplayTaskResultResp) {
	if res == nil {
		return
	}
	res.Status = cleanReplayStr(res.Status)
	res.Details = cleanReplayStr(res.Details)
	res.ErrorCode = cleanReplayStr(res.ErrorCode)
	for i := range res.Items {
		res.Items[i].ServiceName = cleanReplayStr(res.Items[i].ServiceName)
		res.Items[i].Operation = cleanReplayStr(res.Items[i].Operation)
		res.Items[i].SNO = cleanReplayStr(res.Items[i].SNO)
		res.Items[i].Status = cleanReplayStr(res.Items[i].Status)
		res.Items[i].ActualRspHex = cleanReplayStr(res.Items[i].ActualRspHex)
		res.Items[i].ErrorMessage = cleanReplayStr(res.Items[i].ErrorMessage)
		for j := range res.Items[i].ActualRspSegsHex {
			res.Items[i].ActualRspSegsHex[j] = cleanReplayStr(res.Items[i].ActualRspSegsHex[j])
		}
		sanitizeMockTraceEvents(res.Items[i].MockTrace)
	}
	sanitizeMockTraceEvents(res.MockEvents)
	for i := range res.ObservedEgressCalls {
		res.ObservedEgressCalls[i].ServiceName = cleanReplayStr(res.ObservedEgressCalls[i].ServiceName)
		res.ObservedEgressCalls[i].Operation = cleanReplayStr(res.ObservedEgressCalls[i].Operation)
		res.ObservedEgressCalls[i].DstAddr = cleanReplayStr(res.ObservedEgressCalls[i].DstAddr)
		res.ObservedEgressCalls[i].MatchStatus = cleanReplayStr(res.ObservedEgressCalls[i].MatchStatus)
	}
	sanitizeSandboxReport(res.CSGSandboxReport)
}

func sanitizeMockTraceEvents(events []agentproto.MockTraceEvent) {
	for i := range events {
		events[i].SNO = cleanReplayStr(events[i].SNO)
		events[i].ServiceName = cleanReplayStr(events[i].ServiceName)
		events[i].Operation = cleanReplayStr(events[i].Operation)
		events[i].Tier = cleanReplayStr(events[i].Tier)
		events[i].HitKind = cleanReplayStr(events[i].HitKind)
		events[i].PeerAddr = cleanReplayStr(events[i].PeerAddr)
		events[i].ErrorMessage = cleanReplayStr(events[i].ErrorMessage)
		for j := range events[i].HealedFields {
			events[i].HealedFields[j] = cleanReplayStr(events[i].HealedFields[j])
		}
	}
}

func sanitizeSandboxReport(rep *agentproto.CSGSandboxReport) {
	if rep == nil {
		return
	}
	rep.Strategy = agentproto.CSGReplayStrategy(cleanReplayStr(string(rep.Strategy)))
	rep.CSGAddr = cleanReplayStr(rep.CSGAddr)
	rep.MockCSGAddr = cleanReplayStr(rep.MockCSGAddr)
	rep.ErrorCode = cleanReplayStr(rep.ErrorCode)
	rep.ErrorMessage = cleanReplayStr(rep.ErrorMessage)
	rep.ResolvedDialAddr = cleanReplayStr(rep.ResolvedDialAddr)
	rep.ResolvedTransport = cleanReplayStr(rep.ResolvedTransport)
	rep.ResolvedCSGEndpoint = cleanReplayStr(rep.ResolvedCSGEndpoint)
	rep.ResolvedTenantRoot = cleanReplayStr(rep.ResolvedTenantRoot)
	rep.ResolveSource = cleanReplayStr(rep.ResolveSource)
	rep.RegisteredDialAddr = cleanReplayStr(rep.RegisteredDialAddr)
	rep.AdaptationNote = cleanReplayStr(rep.AdaptationNote)
	for i := range rep.SandboxSubscribedSvcs {
		rep.SandboxSubscribedSvcs[i] = cleanReplayStr(rep.SandboxSubscribedSvcs[i])
	}
	for i := range rep.SandboxPublishedSvcs {
		rep.SandboxPublishedSvcs[i] = cleanReplayStr(rep.SandboxPublishedSvcs[i])
	}
	for i := range rep.UnpublishedStubs {
		rep.UnpublishedStubs[i] = cleanReplayStr(rep.UnpublishedStubs[i])
	}
	for i := range rep.Resolutions {
		rep.Resolutions[i].ServiceName = cleanReplayStr(rep.Resolutions[i].ServiceName)
		rep.Resolutions[i].Strategy = cleanReplayStr(rep.Resolutions[i].Strategy)
		rep.Resolutions[i].OriginalAddr = cleanReplayStr(rep.Resolutions[i].OriginalAddr)
		rep.Resolutions[i].EffectiveAddr = cleanReplayStr(rep.Resolutions[i].EffectiveAddr)
		rep.Resolutions[i].Note = cleanReplayStr(rep.Resolutions[i].Note)
	}
	for i := range rep.Candidates {
		rep.Candidates[i].ServiceName = cleanReplayStr(rep.Candidates[i].ServiceName)
		rep.Candidates[i].DialAddr = cleanReplayStr(rep.Candidates[i].DialAddr)
		rep.Candidates[i].RawAddr = cleanReplayStr(rep.Candidates[i].RawAddr)
		rep.Candidates[i].Transport = cleanReplayStr(rep.Candidates[i].Transport)
		rep.Candidates[i].WorkDir = cleanReplayStr(rep.Candidates[i].WorkDir)
	}
}
