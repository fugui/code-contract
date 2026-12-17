package replay

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
)

func cleanReplayStr(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "\uFFFD")
}

var (
	ErrInvalidFrame = errors.New("crosrpc invalid frame")
)

// MatchResultType 匹配分类
type MatchResultType string

const (
	MatchHitScoped    MatchResultType = "SCOPED_HIT"
	MatchHitScopedSeq MatchResultType = "SCOPED_SEQ_HIT"
	MatchHitGlobal    MatchResultType = "GLOBAL_FALLBACK_HIT"
	MatchHitInfra     MatchResultType = "INFRA_FALLBACK_HIT"
	MatchHitMng       MatchResultType = "MNG_HIT"
	MatchOneway       MatchResultType = "ONEWAY_HIT"
	MatchMiss         MatchResultType = "MOCK_MISS"
)

// MatchResult 匹配结果封装
type MatchResult struct {
	Result         MatchResultType
	ServiceName    string
	Operation      string
	ResponseFrames [][]byte // 自愈后的应答帧（单帧或分片），MOCK_MISS 或 Oneway 为空
	Detail         string
}

// MockMissRecord 记录 Mock 未命中事件
type MockMissRecord struct {
	ServiceName string
	Operation   string
	SNO         uint64
	PayloadHash string
}

type mockEntry struct {
	consumed  bool
	reusable  bool
	exactKey  string
	methodKey string
	dstTag    string
	rsps      [][]byte
}

type scopedPool struct {
	exactMap    map[string][]*mockEntry
	seqQueue    map[string][]*mockEntry
	anyExactMap map[string][]*mockEntry
	anySeqQueue map[string][]*mockEntry
}

func newScopedPool() *scopedPool {
	return &scopedPool{
		exactMap:    make(map[string][]*mockEntry),
		seqQueue:    make(map[string][]*mockEntry),
		anyExactMap: make(map[string][]*mockEntry),
		anySeqQueue: make(map[string][]*mockEntry),
	}
}

func (p *scopedPool) add(exactKey, methodKey, baseExactKey, baseMethodKey, dstTag string, rsps [][]byte, reusable bool) {
	entry := &mockEntry{
		reusable:  reusable,
		exactKey:  exactKey,
		methodKey: methodKey,
		dstTag:    dstTag,
		rsps:      rsps,
	}
	p.exactMap[exactKey] = append(p.exactMap[exactKey], entry)
	p.seqQueue[methodKey] = append(p.seqQueue[methodKey], entry)
	if dstTag != "" {
		p.anyExactMap[baseExactKey] = append(p.anyExactMap[baseExactKey], entry)
		p.anySeqQueue[baseMethodKey] = append(p.anySeqQueue[baseMethodKey], entry)
	}
}

func popFromMap(m map[string][]*mockEntry, key string) ([][]byte, bool) {
	entries := m[key]
	for i, entry := range entries {
		if !entry.consumed {
			if entry.reusable {
				return entry.rsps, true
			}
			entry.consumed = true
			m[key] = cleanUnconsumed(entries[i+1:])
			return entry.rsps, true
		}
	}
	return nil, false
}

func cleanUnconsumed(entries []*mockEntry) []*mockEntry {
	cleaned := entries[:0]
	for _, entry := range entries {
		if !entry.consumed {
			cleaned = append(cleaned, entry)
		}
	}
	return cleaned
}

func matchInPool(
	pool *scopedPool,
	dstTag, taggedExactKey, baseExactKey, taggedMethodKey, baseMethodKey string,
	allowStubFallback bool,
	strictMode bool,
	exactHit, seqHit MatchResultType,
) ([][]byte, MatchResultType, string) {
	if pool == nil {
		return nil, "", ""
	}
	if dstTag != "" {
		if rsps, found := popFromMap(pool.exactMap, taggedExactKey); found {
			return rsps, exactHit, "EXACT_HASH"
		}
	}
	if rsps, found := popFromMap(pool.exactMap, baseExactKey); found {
		return rsps, exactHit, "EXACT_HASH"
	}
	if allowStubFallback {
		if rsps, found := popFromMap(pool.anyExactMap, baseExactKey); found {
			return rsps, exactHit, "EXACT_HASH"
		}
	}
	if strictMode {
		return nil, "", ""
	}
	if dstTag != "" {
		if rsps, found := popFromMap(pool.seqQueue, taggedMethodKey); found {
			return rsps, seqHit, "ORDER_FALLBACK"
		}
	}
	if rsps, found := popFromMap(pool.seqQueue, baseMethodKey); found {
		return rsps, seqHit, "ORDER_FALLBACK"
	}
	if allowStubFallback {
		if rsps, found := popFromMap(pool.anySeqQueue, baseMethodKey); found {
			return rsps, seqHit, "ORDER_FALLBACK"
		}
	}
	return nil, "", ""
}

type observedCallKey struct {
	serviceName string
	operation   string
	dstAddr     string
	matchStatus string
}

// ScopedMockMatcher 零 .pb 纯二进制 Mock 分层匹配器
type ScopedMockMatcher struct {
	mu             sync.Mutex
	activeRecordID uint64
	scopedMocks    map[uint64]*scopedPool
	strictRecords  map[uint64]bool
	globalFallback *scopedPool
	infraFallback  *scopedPool
	mngMocks       map[uint8][]byte  // msgType -> raw mng packet
	endpointTags   map[string]string // "IP:Port" -> DstTag
	stubEndpoints  map[string]bool   // ephemeral stub endpoints (e.g. PUB_STUB MockPort)
	mockHitCount   int
	mockMissCount  int
	missRecords    []MockMissRecord
	mockEvents     []agentproto.MockTraceEvent
	observedCalls  map[observedCallKey]int
	observedOrder  []observedCallKey
	hitObserver    func(recordID uint64, tier MatchResultType, svc, op string, reqPayload []byte)
}

// NewScopedMockMatcher 创建匹配器
func NewScopedMockMatcher() *ScopedMockMatcher {
	return &ScopedMockMatcher{
		scopedMocks:    make(map[uint64]*scopedPool),
		strictRecords:  make(map[uint64]bool),
		globalFallback: newScopedPool(),
		infraFallback:  newScopedPool(),
		mngMocks:       make(map[uint8][]byte),
		endpointTags:   make(map[string]string),
		stubEndpoints:  make(map[string]bool),
		observedCalls:  make(map[observedCallKey]int),
	}
}

// AddStubEndpoint 注册由 Agent 临时接管发布的本地 Stub 端点地址（如 PUB_STUB 监听口）
func (m *ScopedMockMatcher) AddStubEndpoint(addr string) {
	if addr == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stubEndpoints == nil {
		m.stubEndpoints = make(map[string]bool)
	}
	m.stubEndpoints[addr] = true
}

// SetEndpointTags 设置网络端点到进程 DstTag 的映射 (IP:Port -> DstTag)
func (m *ScopedMockMatcher) SetEndpointTags(tags map[string]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.endpointTags = make(map[string]string, len(tags))
	for k, v := range tags {
		m.endpointTags[k] = v
	}
}

// SetActiveRecordID 设定当前活跃入站请求的 record_id
func (m *ScopedMockMatcher) SetActiveRecordID(recordID uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.activeRecordID = recordID
}

// SetHitObserver 注册下游 Mock 命中消费观测回调（不持锁触发，避免死锁）
func (m *ScopedMockMatcher) SetHitObserver(fn func(recordID uint64, tier MatchResultType, svc, op string, reqPayload []byte)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hitObserver = fn
}

// SetRecordStrictMatch 设定指定入站请求是否启用严格下游载荷匹配（禁用顺序兜底与全局兜底，ADR-39 D4）
func (m *ScopedMockMatcher) SetRecordStrictMatch(recordID uint64, strict bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.strictRecords == nil {
		m.strictRecords = make(map[uint64]bool)
	}
	if strict {
		m.strictRecords[recordID] = true
	} else {
		delete(m.strictRecords, recordID)
	}
}

// AddScopedMock 录入专属局部 Mock
func (m *ScopedMockMatcher) AddScopedMock(recordID uint64, service, operation string, reqPayload []byte, rsps [][]byte) {
	m.AddScopedMockWithTag(recordID, service, operation, "", reqPayload, rsps)
}

// AddScopedMockWithTag 录入带 DstTag 隔离标签的专属局部 Mock (M20)
func (m *ScopedMockMatcher) AddScopedMockWithTag(recordID uint64, service, operation, dstTag string, reqPayload []byte, rsps [][]byte) {
	m.mu.Lock()
	defer m.mu.Unlock()

	pool, ok := m.scopedMocks[recordID]
	if !ok {
		pool = newScopedPool()
		m.scopedMocks[recordID] = pool
	}

	service = cleanReplayStr(service)
	operation = cleanReplayStr(operation)
	dstTag = cleanReplayStr(dstTag)
	baseMethodKey := service + ":" + operation
	methodKey := baseMethodKey
	if dstTag != "" {
		methodKey = methodKey + "@" + dstTag
	}
	hash := sha256.Sum256(reqPayload)
	hashHex := hex.EncodeToString(hash[:])
	baseExactKey := baseMethodKey + ":" + hashHex
	exactKey := methodKey + ":" + hashHex
	pool.add(exactKey, methodKey, baseExactKey, baseMethodKey, dstTag, rsps, false)
}

// AddGlobalFallback 录入全局兜底 Mock
func (m *ScopedMockMatcher) AddGlobalFallback(service, operation string, reqPayload []byte, rsps [][]byte) {
	m.AddGlobalFallbackWithTag(service, operation, "", reqPayload, rsps)
}

// AddGlobalFallbackWithTag 录入带 DstTag 隔离标签的全局兜底 Mock (M20)
func (m *ScopedMockMatcher) AddGlobalFallbackWithTag(service, operation, dstTag string, reqPayload []byte, rsps [][]byte) {
	m.addPoolRule(m.globalFallback, service, operation, dstTag, reqPayload, rsps, false)
}

// AddInfraFallbackWithTag 录入基础设施公共兜底 Mock（支持可复用多次命中）
func (m *ScopedMockMatcher) AddInfraFallbackWithTag(service, operation, dstTag string, reqPayload []byte, rsps [][]byte, reusable bool) {
	m.mu.Lock()
	if m.infraFallback == nil {
		m.infraFallback = newScopedPool()
	}
	m.mu.Unlock()
	m.addPoolRule(m.infraFallback, service, operation, dstTag, reqPayload, rsps, reusable)
}

func (m *ScopedMockMatcher) addPoolRule(pool *scopedPool, service, operation, dstTag string, reqPayload []byte, rsps [][]byte, reusable bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	service = cleanReplayStr(service)
	operation = cleanReplayStr(operation)
	dstTag = cleanReplayStr(dstTag)
	baseMethodKey := service + ":" + operation
	methodKey := baseMethodKey
	if dstTag != "" {
		methodKey = methodKey + "@" + dstTag
	}
	hash := sha256.Sum256(reqPayload)
	hashHex := hex.EncodeToString(hash[:])
	baseExactKey := baseMethodKey + ":" + hashHex
	exactKey := methodKey + ":" + hashHex
	pool.add(exactKey, methodKey, baseExactKey, baseMethodKey, dstTag, rsps, reusable)
}

// RegisterScopedDownstreamRule 解析出站请求帧与应答帧列表，注册到指定 RecordID 的专属局部作用域 (ADR-12, M13, M20)
func (m *ScopedMockMatcher) RegisterScopedDownstreamRule(recordID uint64, rule agentproto.MockRuleDownstream) error {
	if len(rule.ReqPacket) < crosrpc.CommHeadLen {
		return ErrFrameTooShort
	}
	parsed, err := crosrpc.ParsePacket(rule.ReqPacket)
	if err != nil {
		return err
	}
	svc, op := "", ""
	if parsed.Req != nil {
		svc = parsed.Req.ServiceName
		op = parsed.Req.Operation
	} else if parsed.Rsp != nil {
		svc = parsed.Rsp.ServiceName
		op = parsed.Rsp.Operation
	}
	if svc == "" {
		return ErrInvalidFrame
	}
	var payload []byte
	if len(rule.ReqPacket) > parsed.PayloadOffset {
		payload = rule.ReqPacket[parsed.PayloadOffset:]
	}
	m.AddScopedMockWithTag(recordID, svc, op, rule.DstTag, payload, rule.RspPackets)
	return nil
}

// RegisterGlobalFallbackRule 解析出站请求帧与应答帧列表，注册到全局兜底作用域（或基础设施公共兜底作用域）(ADR-12, M13, M20)
func (m *ScopedMockMatcher) RegisterGlobalFallbackRule(rule agentproto.MockRuleDownstream) error {
	if rule.IsInfraFallback {
		return m.RegisterInfraFallbackRule(rule)
	}
	svc, op, payload, err := parseMockRulePacket(rule.ReqPacket)
	if err != nil {
		return err
	}
	m.addPoolRule(m.globalFallback, svc, op, rule.DstTag, payload, rule.RspPackets, rule.Reusable)
	return nil
}

// RegisterInfraFallbackRule 解析并注册产品级基础设施公共兜底 Mock 规则
func (m *ScopedMockMatcher) RegisterInfraFallbackRule(rule agentproto.MockRuleDownstream) error {
	svc, op, payload, err := parseMockRulePacket(rule.ReqPacket)
	if err != nil {
		return err
	}
	m.AddInfraFallbackWithTag(svc, op, rule.DstTag, payload, rule.RspPackets, rule.Reusable)
	return nil
}

func parseMockRulePacket(reqPacket []byte) (svc, op string, payload []byte, err error) {
	if len(reqPacket) < crosrpc.CommHeadLen {
		return "", "", nil, ErrFrameTooShort
	}
	parsed, err := crosrpc.ParsePacket(reqPacket)
	if err != nil {
		return "", "", nil, err
	}
	if parsed.Req != nil {
		svc = parsed.Req.ServiceName
		op = parsed.Req.Operation
	} else if parsed.Rsp != nil {
		svc = parsed.Rsp.ServiceName
		op = parsed.Rsp.Operation
	}
	if svc == "" {
		return "", "", nil, ErrInvalidFrame
	}
	if len(reqPacket) > parsed.PayloadOffset {
		payload = reqPacket[parsed.PayloadOffset:]
	}
	return svc, op, payload, nil
}

// AddMngMock 录入管理类消息
func (m *ScopedMockMatcher) AddMngMock(msgType uint8, rawMng []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mngMocks[msgType] = rawMng
}

// MatchAndHeal 针对 liveReq 执行匹配与表驱动头部自愈
func (m *ScopedMockMatcher) MatchAndHeal(liveReq []byte) (*MatchResult, error) {
	return m.MatchAndHealWithDst(liveReq, "")
}

// MatchAndHealWithDst 针对 liveReq 附带目的地址执行匹配与表驱动头部自愈，并记录 ObservedEgressCall (ADR-14, M17)
func (m *ScopedMockMatcher) MatchAndHealWithDst(liveReq []byte, dstAddr string) (*MatchResult, error) {
	return m.MatchAndHealWithDstTag(liveReq, dstAddr, "")
}

// MatchAndHealWithDstTag 针对 liveReq 附带目的地址与目的标签执行多实现隔离匹配与自愈 (ADR-16, M20)
func (m *ScopedMockMatcher) MatchAndHealWithDstTag(liveReq []byte, dstAddr, dstTag string) (*MatchResult, error) {
	m.mu.Lock()
	res, obs, recID, reqPayload, err := m.matchAndHealLocked(liveReq, dstAddr, dstTag)
	m.mu.Unlock()
	if err == nil && res != nil && obs != nil && res.Result != MatchMiss && res.Result != MatchHitMng {
		obs(recID, res.Result, res.ServiceName, res.Operation, reqPayload)
	}
	return res, err
}

func (m *ScopedMockMatcher) matchAndHealLocked(liveReq []byte, dstAddr, dstTag string) (*MatchResult, func(uint64, MatchResultType, string, string, []byte), uint64, []byte, error) {

	dstAddr = cleanReplayStr(dstAddr)
	dstTag = cleanReplayStr(dstTag)
	if dstTag == "" && m.endpointTags != nil && dstAddr != "" {
		if tag, ok := m.endpointTags[dstAddr]; ok {
			dstTag = cleanReplayStr(tag)
		}
	}

	if len(liveReq) < crosrpc.CommHeadLen {
		return nil, nil, 0, nil, ErrFrameTooShort
	}

	msgType := liveReq[22]

	// 1. 管理会话 (MNG) 消息处理
	if msgType == crosrpc.MsgTypeMng || msgType == crosrpc.MsgTypeMngReq || msgType == crosrpc.MsgTypeUUIDReq {
		if rawMng, ok := m.mngMocks[msgType]; ok {
			healed := make([]byte, len(rawMng))
			copy(healed, rawMng)
			copy(healed[8:16], liveReq[8:16]) // 覆写 SNO
			if healed[7] > crosrpc.TransportTCP {
				healed[7] = crosrpc.TransportTCP
			}
			m.mockHitCount++
			return &MatchResult{
				Result:         MatchHitMng,
				ResponseFrames: [][]byte{healed},
			}, nil, 0, nil, nil
		}
		// 没有录制 MNG 则安全忽略
		return &MatchResult{Result: MatchHitMng}, nil, 0, nil, nil
	}

	// 2. 仅对 REQ (MsgType == 2) 进行匹配
	if msgType != crosrpc.MsgTypeReq {
		return &MatchResult{Result: MatchMiss}, nil, 0, nil, nil
	}

	// 提取请求类型、ServiceName、Operation 与 Payload 偏移（优先走 crosrpc.ParsePacket 单一权威解析，失败时兼容最小帧并用 CString 截断）
	var reqType uint8
	var serviceName, operation string
	var payloadOffset int
	if parsed, pErr := crosrpc.ParsePacket(liveReq); pErr == nil && parsed != nil && parsed.Req != nil {
		reqType = parsed.Req.ReqType
		serviceName = cleanReplayStr(parsed.Req.ServiceName)
		operation = cleanReplayStr(parsed.Req.Operation)
		payloadOffset = parsed.PayloadOffset
	} else {
		if len(liveReq) > 24+136 {
			reqType = liveReq[24+136]
		}
		if len(liveReq) >= 24+136 {
			serviceName = crosrpc.CString(liveReq[24+8 : 24+72])
			operation = crosrpc.CString(liveReq[24+72 : 24+136])
		}
		headLen := int(liveReq[20])<<8 | int(liveReq[21])
		if headLen == 0 && len(liveReq) >= 28 {
			headLen = int(liveReq[26])<<8 | int(liveReq[27])
		}
		payloadOffset = 24 + headLen
	}
	baseMethodKey := serviceName + ":" + operation

	// 单向调用 (Oneway) 仅记录, 不回包
	if reqType == crosrpc.ReqTypeOneway {
		m.mockHitCount++
		if serviceName != "" {
			m.recordObservedCallLocked(serviceName, operation, dstAddr, string(MatchOneway))
		}
		return &MatchResult{
			Result:      MatchOneway,
			ServiceName: serviceName,
			Operation:   operation,
		}, m.hitObserver, m.activeRecordID, nil, nil
	}

	// 计算 Payload SHA256
	var payload []byte
	if len(liveReq) > payloadOffset {
		payload = liveReq[payloadOffset:]
	}
	hash := sha256.Sum256(payload)
	hashHex := hex.EncodeToString(hash[:])
	baseExactKey := baseMethodKey + ":" + hashHex

	taggedMethodKey := baseMethodKey
	taggedExactKey := baseExactKey
	if dstTag != "" {
		taggedMethodKey = baseMethodKey + "@" + dstTag
		taggedExactKey = taggedMethodKey + ":" + hashHex
	}

	allowStubFallback := dstTag == "" && dstAddr != "" && m.stubEndpoints[dstAddr]

	snoStr := strconv.FormatUint(binary.BigEndian.Uint64(liveReq[8:16]), 10)

	strictMode := m.strictRecords != nil && m.strictRecords[m.activeRecordID]

	// 3. 检查专属局部池
	matchedRsps, hitType, hitKind := matchInPool(
		m.scopedMocks[m.activeRecordID],
		dstTag, taggedExactKey, baseExactKey, taggedMethodKey, baseMethodKey,
		allowStubFallback,
		strictMode,
		MatchHitScoped, MatchHitScopedSeq,
	)

	// 4. 专属池未命中时：strict_mock_match=true 严禁回退全局兜底，直接落入 MOCK_MISS
	if matchedRsps == nil && !strictMode {
		matchedRsps, hitType, hitKind = matchInPool(
			m.globalFallback,
			dstTag, taggedExactKey, baseExactKey, taggedMethodKey, baseMethodKey,
			allowStubFallback,
			false,
			MatchHitGlobal, MatchHitGlobal,
		)
	}

	// 4.5 基础设施公共兜底池：仅对显式登记的产品级冷路径规则生效（支持可复用重试），严禁穿透 strict_mock_match
	if matchedRsps == nil && !strictMode && m.infraFallback != nil {
		matchedRsps, hitType, hitKind = matchInPool(
			m.infraFallback,
			dstTag, taggedExactKey, baseExactKey, taggedMethodKey, baseMethodKey,
			true,
			false,
			MatchHitInfra, MatchHitInfra,
		)
		if matchedRsps != nil {
			hitKind = "INFRA_FALLBACK"
		}
	}

	// 5. 命中处理：自愈头部并返回
	if matchedRsps != nil {
		healed, err := HealResponseFrames(liveReq, matchedRsps)
		if err != nil {
			return nil, nil, 0, nil, err
		}
		m.mockHitCount++
		if serviceName != "" {
			m.recordObservedCallLocked(serviceName, operation, dstAddr, string(hitType))
		}
		healedFields := []string{"ullSNO", "aucTraceBuff", "ullClientSendTime"}
		m.mockEvents = append(m.mockEvents, agentproto.MockTraceEvent{
			RecordID:     m.activeRecordID,
			SeqNo:        int64(len(m.mockEvents) + 1),
			SNO:          snoStr,
			ServiceName:  serviceName,
			Operation:    operation,
			Tier:         string(hitType),
			HitKind:      hitKind,
			HealedFields: healedFields,
			IsMiss:       false,
			PeerAddr:     dstAddr,
			TimestampNs:  time.Now().UnixNano(),
		})
		payloadCopy := make([]byte, len(payload))
		copy(payloadCopy, payload)
		return &MatchResult{
			Result:         hitType,
			ServiceName:    serviceName,
			Operation:      operation,
			ResponseFrames: healed,
		}, m.hitObserver, m.activeRecordID, payloadCopy, nil
	}

	// 6. 严禁外泄连接真实下游！记录 MOCK_MISS 并保持静默
	m.mockMissCount++
	m.missRecords = append(m.missRecords, MockMissRecord{
		ServiceName: serviceName,
		Operation:   operation,
		SNO:         binary.BigEndian.Uint64(liveReq[8:16]),
		PayloadHash: hashHex,
	})
	if serviceName != "" {
		m.recordObservedCallLocked(serviceName, operation, dstAddr, string(MatchMiss))
	}
	m.mockEvents = append(m.mockEvents, agentproto.MockTraceEvent{
		RecordID:     m.activeRecordID,
		SeqNo:        int64(len(m.mockEvents) + 1),
		SNO:          snoStr,
		ServiceName:  serviceName,
		Operation:    operation,
		Tier:         string(MatchMiss),
		HitKind:      "MISS",
		IsMiss:       true,
		PeerAddr:     dstAddr,
		ErrorMessage: "未命中局部/全局 Mock 规则，已拦截以防外泄",
		TimestampNs:  time.Now().UnixNano(),
	})

	return &MatchResult{
		Result:      MatchMiss,
		ServiceName: serviceName,
		Operation:   operation,
	}, nil, 0, nil, nil
}

func (m *ScopedMockMatcher) recordObservedCallLocked(serviceName, operation, dstAddr, matchStatus string) {
	key := observedCallKey{
		serviceName: cleanReplayStr(serviceName),
		operation:   cleanReplayStr(operation),
		dstAddr:     cleanReplayStr(dstAddr),
		matchStatus: cleanReplayStr(matchStatus),
	}
	if _, exists := m.observedCalls[key]; !exists {
		m.observedOrder = append(m.observedOrder, key)
	}
	m.observedCalls[key]++
}

// MockEvents 导出全量下游 Mock 命中/未命中轨迹事件
func (m *ScopedMockMatcher) MockEvents() []agentproto.MockTraceEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]agentproto.MockTraceEvent, len(m.mockEvents))
	copy(out, m.mockEvents)
	return out
}

// MockEventsForRecord 导出指定入口 RecordID 关联的 Mock 轨迹与是否存在未命中
func (m *ScopedMockMatcher) MockEventsForRecord(recordID uint64) ([]agentproto.MockTraceEvent, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []agentproto.MockTraceEvent
	hasMiss := false
	for _, ev := range m.mockEvents {
		if ev.RecordID == recordID {
			out = append(out, ev)
			if ev.IsMiss {
				hasMiss = true
			}
		}
	}
	return out, hasMiss
}

// ObservedEgressCalls 导出重放期间观测到的所有出站调用汇总 (ADR-14, M17)
func (m *ScopedMockMatcher) ObservedEgressCalls() []agentproto.ObservedEgressCall {
	m.mu.Lock()
	defer m.mu.Unlock()

	calls := make([]agentproto.ObservedEgressCall, 0, len(m.observedOrder))
	for _, k := range m.observedOrder {
		calls = append(calls, agentproto.ObservedEgressCall{
			ServiceName: k.serviceName,
			Operation:   k.operation,
			DstAddr:     k.dstAddr,
			CallCount:   m.observedCalls[k],
			MatchStatus: k.matchStatus,
		})
	}
	return calls
}

// MockHitCount 命中计数
func (m *ScopedMockMatcher) MockHitCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mockHitCount
}

// MockMissCount 未命中计数
func (m *ScopedMockMatcher) MockMissCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mockMissCount
}

// MissRecords 未命中详情
func (m *ScopedMockMatcher) MissRecords() []MockMissRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	res := make([]MockMissRecord, len(m.missRecords))
	copy(res, m.missRecords)
	return res
}
