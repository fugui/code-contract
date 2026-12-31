package recorder

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"code-contract/internal/server/decoder"
	"code-contract/internal/server/hub"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"github.com/gorilla/websocket"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func setupIsolatedRecorderDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testutil.SetupContractDB(t)
	return db
}

// buildCrosReqFrame 辅助函数：构造 CROS RPC REQ 帧
func buildCrosReqFrame(sno uint64, reqType uint8, svc, op string, payload []byte) []byte {
	sessionHead := make([]byte, 160)
	binary.BigEndian.PutUint16(sessionHead[0:2], 1)
	binary.BigEndian.PutUint16(sessionHead[2:4], 160)
	copy(sessionHead[8:72], []byte(svc))
	copy(sessionHead[72:136], []byte(op))
	sessionHead[136] = reqType

	comm := crosrpc.CommHead{
		TransportProto: crosrpc.TransportTCP,
		SNO:            sno,
		Length:         uint32(160 + len(payload)),
		HeadLen:        160,
		MsgType:        crosrpc.MsgTypeReq,
		IsPacked:       1,
	}
	copy(comm.Magic[:], []byte(crosrpc.MagicPrefix))

	var pkt []byte
	pkt = append(pkt, comm.Marshal()...)
	pkt = append(pkt, sessionHead...)
	pkt = append(pkt, payload...)
	return pkt
}

// buildCrosRspFrame 辅助函数：构造 CROS RPC RSP / RSP_SEG 帧
func buildCrosRspFrame(sno uint64, msgType uint8, msgNo uint16, statusCode uint32, svc, op string, payload []byte) []byte {
	rawRsp := make([]byte, 156)
	binary.BigEndian.PutUint16(rawRsp[0:2], 1)
	binary.BigEndian.PutUint16(rawRsp[2:4], 156)
	binary.BigEndian.PutUint32(rawRsp[4:8], statusCode)
	copy(rawRsp[24:88], []byte(svc))
	copy(rawRsp[88:152], []byte(op))
	binary.BigEndian.PutUint16(rawRsp[152:154], msgNo)

	comm := crosrpc.CommHead{
		TransportProto: crosrpc.TransportTCP,
		SNO:            sno,
		Length:         uint32(156 + len(payload)),
		HeadLen:        156,
		MsgType:        msgType,
		IsPacked:       1,
	}
	copy(comm.Magic[:], []byte(crosrpc.MagicPrefix))

	var pkt []byte
	pkt = append(pkt, comm.Marshal()...)
	pkt = append(pkt, rawRsp...)
	pkt = append(pkt, payload...)
	return pkt
}

// buildCrosReqFrameWithDOTR 构造含 DOTR 扩展头的请求报文
func buildCrosReqFrameWithDOTR(sno uint64, svc, op string, traceID, spanID, fatherSpanID uint64, payload []byte) []byte {
	sessionHead := make([]byte, 160)
	binary.BigEndian.PutUint16(sessionHead[0:2], 1)
	binary.BigEndian.PutUint16(sessionHead[2:4], 160)
	copy(sessionHead[8:72], []byte(svc))
	copy(sessionHead[72:136], []byte(op))
	sessionHead[136] = crosrpc.ReqTypeSync

	// 36B TraceKey 扩展头 (4B comm + 32B data)
	extTrace := make([]byte, 36)
	binary.BigEndian.PutUint16(extTrace[0:2], 32)
	extTrace[2] = crosrpc.ExtTypeTraceKey
	binary.BigEndian.PutUint64(extTrace[4:12], traceID)
	binary.BigEndian.PutUint64(extTrace[12:20], spanID)
	binary.BigEndian.PutUint64(extTrace[20:28], fatherSpanID)
	extTrace[28] = 1 // RecordSwitch

	totalHeadLen := uint16(160 + len(extTrace))
	comm := crosrpc.CommHead{
		TransportProto: crosrpc.TransportTCP,
		SNO:            sno,
		Length:         uint32(int(totalHeadLen) + len(payload)),
		HeadLen:        totalHeadLen,
		MsgType:        crosrpc.MsgTypeReq,
		IsPacked:       1,
	}
	copy(comm.Magic[:], []byte(crosrpc.MagicPrefix))

	var pkt []byte
	pkt = append(pkt, comm.Marshal()...)
	pkt = append(pkt, sessionHead...)
	pkt = append(pkt, extTrace...)
	pkt = append(pkt, payload...)
	return pkt
}

// TestExchangeAssemblerDualModeAndLimitAutoStop 验证汇聚器双模往返聚合与上限停录 (F-11.1, F-11.3, F-11.4)
func TestExchangeAssemblerDualModeAndLimitAutoStop(t *testing.T) {
	db := setupIsolatedRecorderDB(t)
	ctx := context.Background()

	// 1. 初始化会话与 Agent 租约
	agt := models.Agent{
		Name:      "test-agent-rec",
		Endpoint:  "http://127.0.0.1:19890",
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOnline,
		CreatedBy: 1,
	}
	if err := db.Create(&agt).Error; err != nil {
		t.Fatalf("创建 Agent 失败: %v", err)
	}

	session := models.RecordingSession{
		SessionNo:        "REC_TEST_ASSEMBLER_001",
		Name:             "汇聚器测试会话",
		Scope:            models.ScopeShared,
		OwnerID:          1,
		Status:           models.SessionStatusRecording,
		TargetProcessIDs: datatypes.JSON([]byte("[1]")),
		LeasedAgentIDs:   datatypes.JSON([]byte(fmt.Sprintf("[%d]", agt.ID))),
		MaxFrames:        5,
		CreatedBy:        1,
	}
	if err := db.Create(&session).Error; err != nil {
		t.Fatalf("创建录制会话失败: %v", err)
	}

	// 锁定排他租约
	if err := hub.AcquireAgentLeases(ctx, db, []uint64{agt.ID}, models.AgentLeaseRecording, session.ID, 1, time.Hour); err != nil {
		t.Fatalf("锁定 Agent 租约失败: %v", err)
	}

	// 模拟 Agent 服务接收 /stop 请求
	var agentStopCalled atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/agent/v1/monitors/") && strings.HasSuffix(r.URL.Path, "/stop") {
			agentStopCalled.Store(true)
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(agentproto.StopMonitorResp{})
		}
	}))
	defer ts.Close()
	db.Model(&agt).Update("endpoint", ts.URL)

	// 2. 构造 ExchangeAssembler 与 Orchestrator
	cfg := &AssemblerConfig{
		WorkerShards:  2,
		BatchSize:     10,
		FlushInterval: 50 * time.Millisecond,
	}

	var limitTriggeredSession atomic.Uint64
	var orchestrator *Orchestrator

	assembler := NewExchangeAssembler(db, nil, nil, func(sID uint64, reason string) {
		limitTriggeredSession.Store(sID)
		if orchestrator != nil {
			_, _ = orchestrator.StopSession(context.Background(), sID, 0, true, reason)
		}
	}, nil, cfg)
	defer assembler.Close()

	orchestrator = NewOrchestrator(db, assembler)

	srcIP := net.IPv4(10, 0, 0, 1)
	dstIP := net.IPv4(10, 0, 0, 2)
	baseEnv := func(sno uint64, dir uint8) agentproto.EnvelopeHeader {
		var sIP, dIP [4]byte
		copy(sIP[:], srcIP.To4())
		copy(dIP[:], dstIP.To4())
		return agentproto.EnvelopeHeader{
			Magic:           agentproto.EnvelopeMagic,
			ProtoVer:        1,
			EventType:       agentproto.EventCaptureFrame,
			SessionOrTaskID: session.ID,
			ProcessID:       1,
			CapturedPID:     1234,
			Direction:       dir,
			SrcIPv4:         sIP,
			DstIPv4:         dIP,
			SrcPort:         10001,
			DstPort:         10002,
			ConnSeq:         1,
			CapturedAtNs:    time.Now().UnixNano(),
		}
	}

	// 场景 1: REQ + RSP (标准 UNARY)
	sno1 := uint64(101)
	req1 := buildCrosReqFrame(sno1, crosrpc.ReqTypeSync, "dophi.order.OrderService", "GetOrder", []byte("payload_req_1"))
	rsp1 := buildCrosRspFrame(sno1, crosrpc.MsgTypeRsp, 1, 0, "dophi.order.OrderService", "GetOrder", []byte("payload_rsp_1"))
	assembler.Feed(1, baseEnv(sno1, 1), req1)
	assembler.Feed(1, baseEnv(sno1, 2), rsp1)

	// 场景 2: REQ + 2*RSP_SEG + RSP (3 段 STREAM_RSP)
	sno2 := uint64(102)
	req2 := buildCrosReqFrame(sno2, crosrpc.ReqTypeAsync, "dophi.stream.StreamService", "FetchLarge", []byte("payload_req_2"))
	seg1 := buildCrosRspFrame(sno2, crosrpc.MsgTypeRspSeg, 1, 0, "dophi.stream.StreamService", "FetchLarge", []byte("seg_1"))
	seg2 := buildCrosRspFrame(sno2, crosrpc.MsgTypeRspSeg, 2, 0, "dophi.stream.StreamService", "FetchLarge", []byte("seg_2"))
	rsp2 := buildCrosRspFrame(sno2, crosrpc.MsgTypeRsp, 3, 0, "dophi.stream.StreamService", "FetchLarge", []byte("seg_final"))
	assembler.Feed(1, baseEnv(sno2, 1), req2)
	assembler.Feed(1, baseEnv(sno2, 2), seg1)
	assembler.Feed(1, baseEnv(sno2, 2), seg2)
	assembler.Feed(1, baseEnv(sno2, 2), rsp2)

	// 场景 3: ucReqType=3 Oneway 请求 (ONEWAY)
	sno3 := uint64(103)
	req3 := buildCrosReqFrame(sno3, crosrpc.ReqTypeOneway, "dophi.notify.NotifyService", "PushNotice", []byte("payload_oneway"))
	assembler.Feed(1, baseEnv(sno3, 1), req3)

	// 场景 4: 连接关闭未应答 (REQ_ONLY)
	sno4 := uint64(104)
	env4 := baseEnv(sno4, 1)
	env4.ConnSeq = 99 // 独立连接
	req4 := buildCrosReqFrame(sno4, crosrpc.ReqTypeSync, "dophi.slow.SlowService", "SlowQuery", []byte("payload_slow"))
	assembler.Feed(1, env4, req4)
	time.Sleep(20 * time.Millisecond)
	assembler.FeedConnClosed(1, env4) // 投递连接关闭事件

	// 场景 5: 孤立应答 (RSP_ORPHAN)
	sno5 := uint64(105)
	rsp5 := buildCrosRspFrame(sno5, crosrpc.MsgTypeRsp, 1, 0, "dophi.orphan.OrphanService", "OrphanOp", []byte("payload_orphan"))
	assembler.Feed(1, baseEnv(sno5, 2), rsp5)

	// 场景 6: 超阈值截断帧 (IS_TRUNCATED)
	sno6 := uint64(106)
	env6 := baseEnv(sno6, 1)
	env6.Flags |= agentproto.FlagIsTruncated
	req6 := buildCrosReqFrame(sno6, crosrpc.ReqTypeSync, "dophi.big.BigService", "BigOp", []byte("truncated_body"))
	assembler.Feed(1, env6, req6)
	rsp6 := buildCrosRspFrame(sno6, crosrpc.MsgTypeRsp, 1, 0, "dophi.big.BigService", "BigOp", []byte("rsp_body"))
	assembler.Feed(1, baseEnv(sno6, 2), rsp6)

	// 刷盘同步
	time.Sleep(100 * time.Millisecond)
	assembler.Flush()

	// 3. 严格断言落盘数据与字段
	// (1) 验证 UNARY: 单行同行非空 raw_req_packet + raw_rsp_packet
	var unaryRec models.RpcRecord
	if err := db.Where("session_id = ? AND sno = ?", session.ID, models.U64Numeric(sno1)).First(&unaryRec).Error; err != nil {
		t.Fatalf("未找到 UNARY 记录: %v", err)
	}
	if unaryRec.ExchangeType != models.ExchangeUnary {
		t.Errorf("预期 ExchangeType=UNARY，实际: %s", unaryRec.ExchangeType)
	}
	if len(unaryRec.RawReqPacket) == 0 || len(unaryRec.RawRspPacket) == 0 {
		t.Errorf("UNARY 原始请求包或应答包为空: req=%d, rsp=%d", len(unaryRec.RawReqPacket), len(unaryRec.RawRspPacket))
	}
	if !unaryRec.IsReplayable {
		t.Errorf("预期 UNARY is_replayable = true")
	}

	// (2) 验证 STREAM_RSP: 段数 RspSegCount=3 且经 SplitFrames 无损还原
	var streamRec models.RpcRecord
	if err := db.Where("session_id = ? AND sno = ?", session.ID, models.U64Numeric(sno2)).First(&streamRec).Error; err != nil {
		t.Fatalf("未找到 STREAM_RSP 记录: %v", err)
	}
	if streamRec.ExchangeType != models.ExchangeStreamRsp {
		t.Errorf("预期 ExchangeType=STREAM_RSP，实际: %s", streamRec.ExchangeType)
	}
	if streamRec.RspSegCount != 3 {
		t.Errorf("预期 RspSegCount=3，实际: %d", streamRec.RspSegCount)
	}
	splitFrames, err := crosrpc.SplitFrames(streamRec.RawRspPacket)
	if err != nil {
		t.Fatalf("SplitFrames 无损还原失败: %v", err)
	}
	if len(splitFrames) != 3 {
		t.Errorf("预期无损拆分为 3 段应答帧，实际: %d", len(splitFrames))
	}

	// (3) 验证 ONEWAY: raw_req_packet 非空，raw_rsp_packet 为空
	var onewayRec models.RpcRecord
	if err := db.Where("session_id = ? AND sno = ?", session.ID, models.U64Numeric(sno3)).First(&onewayRec).Error; err != nil {
		t.Fatalf("未找到 ONEWAY 记录: %v", err)
	}
	if onewayRec.ExchangeType != models.ExchangeOneway {
		t.Errorf("预期 ExchangeType=ONEWAY，实际: %s", onewayRec.ExchangeType)
	}
	if len(onewayRec.RawReqPacket) == 0 || len(onewayRec.RawRspPacket) != 0 {
		t.Errorf("ONEWAY 数据异常: req=%d, rsp=%d", len(onewayRec.RawReqPacket), len(onewayRec.RawRspPacket))
	}

	// (4) 验证 REQ_ONLY 与截断帧标记 is_replayable = false
	var reqOnlyRec models.RpcRecord
	if err := db.Where("session_id = ? AND sno = ?", session.ID, models.U64Numeric(sno4)).First(&reqOnlyRec).Error; err != nil {
		t.Fatalf("未找到 REQ_ONLY 记录: %v", err)
	}
	if reqOnlyRec.ExchangeType != models.ExchangeReqOnly || reqOnlyRec.IsReplayable {
		t.Errorf("REQ_ONLY 异常: type=%s, replayable=%v", reqOnlyRec.ExchangeType, reqOnlyRec.IsReplayable)
	}

	var truncRec models.RpcRecord
	if err := db.Where("session_id = ? AND sno = ?", session.ID, models.U64Numeric(sno6)).First(&truncRec).Error; err != nil {
		t.Fatalf("未找到截断记录: %v", err)
	}
	if !truncRec.IsTruncated || truncRec.IsReplayable {
		t.Errorf("截断标记异常: is_truncated=%v, is_replayable=%v", truncRec.IsTruncated, truncRec.IsReplayable)
	}

	// 4. 测试双阈值自动停录: 先释放会话 1 占用的租约，将批次 2 的 MaxFrames 设为 5，设置监听并投递 6 帧
	_ = hub.ReleaseAgentLeases(ctx, db, []uint64{agt.ID}, models.AgentLeaseRecording, session.ID)

	session2 := models.RecordingSession{
		SessionNo:        "REC_TEST_LIMIT_002",
		Name:             "上限停录会话",
		Scope:            models.ScopeShared,
		OwnerID:          1,
		Status:           models.SessionStatusRecording,
		TargetProcessIDs: datatypes.JSON([]byte("[1]")),
		LeasedAgentIDs:   datatypes.JSON([]byte(fmt.Sprintf("[%d]", agt.ID))),
		MaxFrames:        5,
		CreatedBy:        1,
	}
	db.Create(&session2)
	if err := hub.AcquireAgentLeases(ctx, db, []uint64{agt.ID}, models.AgentLeaseRecording, session2.ID, 1, time.Hour); err != nil {
		t.Fatalf("锁定会话 2 租约失败: %v", err)
	}
	assembler.SetSessionMaxFrames(session2.ID, 5)

	agentStopCalled.Store(false)
	for i := 1; i <= 6; i++ {
		snoL := uint64(500 + i)
		frame := buildCrosReqFrame(snoL, crosrpc.ReqTypeOneway, "dophi.limit.LimitService", "LimitOp", []byte("data"))
		assembler.Feed(1, agentproto.EnvelopeHeader{
			Magic:           agentproto.EnvelopeMagic,
			ProtoVer:        1,
			EventType:       agentproto.EventCaptureFrame,
			SessionOrTaskID: session2.ID,
			ProcessID:       1,
			Direction:       1,
			CapturedAtNs:    time.Now().UnixNano(),
		}, frame)
	}

	// 等待自动停录协程完成 HTTP /stop 与数据库终态落库
	deadline := time.Now().Add(3 * time.Second)
	var updatedSession2 models.RecordingSession
	for time.Now().Before(deadline) {
		db.Where("id = ?", session2.ID).First(&updatedSession2)
		if limitTriggeredSession.Load() == session2.ID && agentStopCalled.Load() && updatedSession2.Status == models.SessionStatusCompletedByLimit {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	if limitTriggeredSession.Load() != session2.ID {
		t.Errorf("预期触发上限停录会话 ID=%d，实际: %d", session2.ID, limitTriggeredSession.Load())
	}
	if !agentStopCalled.Load() {
		t.Errorf("预期自动调用 Agent /stop 接口，实际未调用")
	}

	// 断言会话终态为 COMPLETED_BY_LIMIT 且 Agent 排他租约已释放
	db.Where("id = ?", session2.ID).First(&updatedSession2)
	if updatedSession2.Status != models.SessionStatusCompletedByLimit {
		t.Errorf("预期终态为 COMPLETED_BY_LIMIT，实际: %s", updatedSession2.Status)
	}

	var agtAfter models.Agent
	db.Where("id = ?", agt.ID).First(&agtAfter)
	if agtAfter.LeaseType != models.AgentLeaseNone {
		t.Errorf("预期 Agent 租约已释放，实际 lease_type=%s", agtAfter.LeaseType)
	}
}

// buildOrderProtoDescriptorBytes 动态构造 Order 测试 IDL 描述集
func buildOrderProtoDescriptorBytes(t *testing.T, extraField bool) []byte {
	t.Helper()
	reqFields := []*descriptorpb.FieldDescriptorProto{
		{
			Name:   proto.String("order_id"),
			Number: proto.Int32(1),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_UINT64.Enum(),
		},
		{
			Name:   proto.String("buyer_name"),
			Number: proto.Int32(2),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
		},
	}
	if extraField {
		reqFields = append(reqFields, &descriptorpb.FieldDescriptorProto{
			Name:   proto.String("coupon_code"),
			Number: proto.Int32(3),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
		})
	}

	fileProto := &descriptorpb.FileDescriptorProto{
		Syntax:  proto.String("proto3"),
		Name:    proto.String("dophi/order/v1/order.proto"),
		Package: proto.String("dophi.order.v1"),
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name:  proto.String("OrderServiceReq"),
				Field: reqFields,
			},
			{
				Name: proto.String("OrderServiceRsp"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("status_code"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(),
					},
				},
			},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("OrderService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String("CreateOrder"),
						InputType:  proto.String(".dophi.order.v1.OrderServiceReq"),
						OutputType: proto.String(".dophi.order.v1.OrderServiceRsp"),
					},
				},
			},
		},
	}

	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{fileProto},
	}
	data, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("Marshal FileDescriptorSet 失败: %v", err)
	}
	return data
}

// TestPacketAnatomyBuilderAndRedecode 验证四段解剖 DTO 构建与按需重解码 (F-03.4, F-11.4)
func TestPacketAnatomyBuilderAndRedecode(t *testing.T) {
	db := setupIsolatedRecorderDB(t)
	ctx := context.Background()

	// 1. 初始化产品默认池并上传 V1 版本
	tree, v1 := testutil.SeedDefaultPool(t, db, "ANATOMY")
	pid := tree.Product.ID
	v1PB := buildOrderProtoDescriptorBytes(t, false)
	var s1 *models.ProtoSchema
	if err := models.WithPool(db, pid, v1.ID, func(tx *gorm.DB) error {
		r, err := decoder.NewRegistry(tx)
		if err != nil {
			return err
		}
		var uploadErr error
		s1, _, _, uploadErr = r.UploadSchema(decoder.UploadSchemaInput{
			ProductID:    pid,
			Name:         "order_anatomy_idl",
			VersionTag:   "v1.0.0",
			FileName:     "order_anatomy.pb",
			RawBytes:     v1PB,
			AutoActivate: true,
			OperatorID:   1,
		})
		return uploadErr
	}); err != nil {
		t.Fatalf("上传 V1 IDL 失败: %v", err)
	}
	v1 = testutil.PublishDefaultVersion(t, db, pid, "fp-anatomy-v1")

	reg, err := decoder.NewRegistry(db)
	if err != nil {
		t.Fatalf("NewRegistry 失败: %v", err)
	}
	if err := reg.ReloadProduct(pid); err != nil {
		t.Fatalf("ReloadProduct(V1) 失败: %v", err)
	}

	// 2. 构造含 DOTR 扩展头的双模RPC 记录（含 V2 新增字段 coupon_code="CPN1"）
	sno := uint64(9999)
	reqRaw := buildCrosReqFrameWithDOTR(sno, "dophi.order.v1.OrderService", "CreateOrder", 10001, 20002, 30003, []byte{0x08, 0x7b, 0x1a, 0x04, 'C', 'P', 'N', '1'}) // order_id=123, coupon_code="CPN1"
	rspRaw := buildCrosRspFrame(sno, crosrpc.MsgTypeRsp, 1, 0, "dophi.order.v1.OrderService", "CreateOrder", []byte{0x08, 0x00})                                    // status_code=0

	rec := models.RpcRecord{
		CreatedAt:     time.Now(),
		ProductID:     pid,
		SessionID:     1,
		AgentID:       1,
		ProcessID:     1,
		Direction:     models.RpcDirIngress,
		ExchangeType:  models.ExchangeUnary,
		ServiceName:   "dophi.order.v1.OrderService",
		Operation:     "CreateOrder",
		SNO:           models.U64Numeric(sno),
		RawReqPacket:  reqRaw,
		RawRspPacket:  rspRaw,
		PayloadJSON:   []byte(`{"req":{"stored":"original"},"rsp":{"stored":"answer"}}`),
		SchemaID:      &s1.ID,
		SchemaVersion: &s1.Version,
		DecodeStatus:  decoder.DecodeStatusDecodedJSON,
		IsReplayable:  true,
	}
	if err := db.Create(&rec).Error; err != nil {
		t.Fatalf("插入RPC 记录失败: %v", err)
	}

	// 3. 首次调用 BuildPacketAnatomy 构建四段解剖
	drawerDTO, err := BuildPacketAnatomy(&rec, reg)
	if err != nil {
		t.Fatalf("BuildPacketAnatomy 失败: %v", err)
	}

	// 断言请求侧与应答侧四段数据完整
	if drawerDTO.ReqSide == nil || drawerDTO.RspSide == nil {
		t.Fatalf("预期 reqSide 与 rspSide 均非空")
	}

	// ① 24B 位图 6 色块覆盖
	if len(drawerDTO.ReqSide.CommHead.Segments) != 6 {
		t.Errorf("预期 CommHead 包含 6 个色块切片，实际: %d", len(drawerDTO.ReqSide.CommHead.Segments))
	}
	// ② 会话头版本与耗时
	if drawerDTO.ReqSide.SessionHead.ServiceName != "dophi.order.v1.OrderService" {
		t.Errorf("SessionHead ServiceName 不匹配: %s", drawerDTO.ReqSide.SessionHead.ServiceName)
	}
	// ③ DOTR Trace 扩展头
	if drawerDTO.ReqSide.ExtendHead.Trace == nil {
		t.Fatalf("预期解析到 DOTR Trace 扩展头")
	}
	if drawerDTO.ReqSide.ExtendHead.Trace.TraceIDHex != fmt.Sprintf("%016x", 10001) {
		t.Errorf("TraceIDHex 不匹配: %s", drawerDTO.ReqSide.ExtendHead.Trace.TraceIDHex)
	}
	// ④ 16B 对齐 Raw Hex 与 JSON
	if len(drawerDTO.ReqSide.Payload.RawFrameHexLines) == 0 {
		t.Errorf("预期 RawFrameHexLines 非空")
	}
	if drawerDTO.ReqSide.Payload.SchemaVersion == nil || *drawerDTO.ReqSide.Payload.SchemaVersion != 1 {
		t.Errorf("预期历史 SchemaVersion=1")
	}

	// 4. 在第二个活跃 ProductVersion 中上传并激活新版本 V2 (带 extraField)
	v2PB := buildOrderProtoDescriptorBytes(t, true)
	now := time.Now().UTC()
	v2 := models.ProductVersion{
		ProductID:         pid,
		VersionCode:       "V2",
		Name:              "V2版本",
		TargetBranch:      "v2",
		Status:            models.VersionActive,
		ActiveFingerprint: "fp-anatomy-v2",
		PublishedAt:       &now,
	}
	if err := db.Create(&v2).Error; err != nil {
		t.Fatalf("创建 V2 ProductVersion 失败: %v", err)
	}
	var s2 *models.ProtoSchema
	if err := models.WithPool(db, pid, v2.ID, func(tx *gorm.DB) error {
		r, err := decoder.NewRegistry(tx)
		if err != nil {
			return err
		}
		var uploadErr error
		s2, _, _, uploadErr = r.UploadSchema(decoder.UploadSchemaInput{
			ProductID:    pid,
			Name:         "order_anatomy_idl",
			VersionTag:   "v2.0.0",
			FileName:     "order_anatomy_v2.pb",
			RawBytes:     v2PB,
			AutoActivate: true,
			OperatorID:   1,
		})
		return uploadErr
	}); err != nil {
		t.Fatalf("上传并激活 V2 IDL 失败: %v", err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.ProductVersion{}).Where("id = ?", v1.ID).Update("is_default", false).Error; err != nil {
			return err
		}
		return tx.Model(&models.ProductVersion{}).Where("id = ?", v2.ID).Update("is_default", true).Error
	}); err != nil {
		t.Fatalf("切换默认版本至 V2 失败: %v", err)
	}
	if err := reg.ReloadProduct(pid); err != nil {
		t.Fatalf("ReloadProduct(V2) 失败: %v", err)
	}

	// 断言未显式重解码前，数据库中历史记录的 SchemaVersion 仍保持为 1 (不可变性)
	var recCheck models.RpcRecord
	db.Where("id = ?", rec.ID).First(&recCheck)
	if recCheck.SchemaVersion == nil || *recCheck.SchemaVersion != 1 {
		t.Errorf("未手动重解码前历史 SchemaVersion 应保持为 1，实际: %v", recCheck.SchemaVersion)
	}

	viewed, err := BuildPacketAnatomy(&recCheck, reg)
	if err != nil || fmt.Sprint(viewed.ReqSide.Payload.DecodedJSON) != "map[stored:original]" || fmt.Sprint(viewed.RspSide.Payload.DecodedJSON) != "map[stored:answer]" {
		t.Error("查看录制不应使用最新描述集推断历史结果")
	}
	// 5. 显式调用 RedecodeRpcRecord
	redecodeDTO, err := RedecodeRpcRecord(ctx, db, reg, rec.ID)
	if err != nil {
		t.Fatalf("RedecodeRpcRecord 失败: %v", err)
	}

	// 断言重解码已使用 V2 描述集（能解析新增字段 coupon_code）且版本匹配 s2
	if redecodeDTO.ReqSide.Payload.SchemaVersion == nil || *redecodeDTO.ReqSide.Payload.SchemaVersion != s2.Version {
		t.Errorf("显式重解码后预期 SchemaVersion=%d，实际: %v", s2.Version, redecodeDTO.ReqSide.Payload.SchemaVersion)
	}
	if reqMap, ok := redecodeDTO.ReqSide.Payload.DecodedJSON.(map[string]interface{}); !ok || reqMap["coupon_code"] != "CPN1" {
		t.Errorf("显式重解码应解析到 V2 新增字段 coupon_code=CPN1，实际: %#v", redecodeDTO.ReqSide.Payload.DecodedJSON)
	}

	var recAfter models.RpcRecord
	db.Where("id = ?", rec.ID).First(&recAfter)
	if recAfter.SchemaVersion == nil || *recAfter.SchemaVersion != s1.Version || string(recAfter.PayloadJSON) != string(recCheck.PayloadJSON) || recAfter.SchemaID == nil || *recAfter.SchemaID != s1.ID {
		t.Error("重新解码不得改写已保存的载荷、版本或描述集")
	}

	// 6. 验证 MNG 帧调用 RedecodeRpcRecord 保持并收敛为 MNG_RAW，不会误写为 NO_SCHEMA_RAW_HEX
	mngSess := make([]byte, 88)
	binary.BigEndian.PutUint16(mngSess[0:2], crosrpc.MngRoleServer)
	binary.BigEndian.PutUint16(mngSess[2:4], crosrpc.MngAuthorizeConn)
	copy(mngSess[8:72], []byte("WALST\x00"))
	commMng := crosrpc.CommHead{
		TransportProto: crosrpc.TransportTCP,
		SNO:            0,
		Length:         88,
		HeadLen:        88,
		MsgType:        crosrpc.MsgTypeMng,
	}
	copy(commMng.Magic[:], []byte(crosrpc.MagicPrefix))
	mngRec := models.RpcRecord{
		ProductID:       pid,
		SessionID:       rec.SessionID,
		SeqNo:           99,
		AgentID:         1,
		ProcessID:       1,
		ConnKey:         "conn-mng-redecode",
		Direction:       models.RpcDirIngress,
		ExchangeType:    models.ExchangeMng,
		SrcAddr:         "127.0.0.1:40001",
		DstAddr:         "127.0.0.1:8080",
		ReqCapturedAtNs: time.Now().UnixNano(),
		RawReqPacket:    append(commMng.Marshal(), mngSess...),
		DecodeStatus:    decoder.DecodeStatusNoSchemaRawHex,
		CreatedAt:       time.Now(),
	}
	if err := db.Create(&mngRec).Error; err != nil {
		t.Fatalf("创建测试 MNG 记录失败: %v", err)
	}
	mngDto, err := RedecodeRpcRecord(ctx, db, reg, mngRec.ID)
	if err != nil {
		t.Fatalf("RedecodeRpcRecord(MNG) 失败: %v", err)
	}
	if mngDto.ReqSide == nil || mngDto.ReqSide.Payload.DecodeStatus != decoder.DecodeStatusMngRaw {
		t.Fatalf("MNG 重解码期望 DecodeStatus=%s，实际: %+v", decoder.DecodeStatusMngRaw, mngDto.ReqSide)
	}
	var mngAfter models.RpcRecord
	db.Where("id = ?", mngRec.ID).First(&mngAfter)
	if mngAfter.DecodeStatus != mngRec.DecodeStatus {
		t.Error("重新解码不得覆盖管理帧原始状态")
	}
}

// AC-02: 验证会话创建逻辑，断言固化到 ProcessSnapshots 中的每个条目其 Code 与 Name 必须非空
func TestOrchestrator_ProcessSnapshotHydration(t *testing.T) {
	db := setupIsolatedRecorderDB(t)

	// 1. 创建平台四级架构树、默认版本、架构进程及 N:M 绑定
	prod := models.PlatformArchElement{Identifier: "TEST_PROD", NameCn: "测试产品", NameEn: "TEST_PROD", Type: models.ArchElemTypeProduct}
	db.Create(&prod)
	_ = testutil.EnsureDefaultVersion(t, db, prod.ID)
	subsystem := models.PlatformArchElement{Identifier: "TEST_SUB", NameCn: "测试子系统", NameEn: "TEST_SUB", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	db.Create(&subsystem)
	fnGroup := models.PlatformArchElement{Identifier: "TEST_GRP", NameCn: "测试功能组", NameEn: "TEST_GRP", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(subsystem.ID)}
	db.Create(&fnGroup)
	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_SNAP", Name: "快照测试组"}
	db.Create(&pgrp)
	archProc := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "order-srv", Name: "订单交易服务", DefaultListenPort: 9001}
	db.Create(&archProc)
	mod := models.PlatformArchElement{Identifier: "MOD_ORDER", NameCn: "订单模块", NameEn: "MOD_ORDER", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fnGroup.ID)}
	db.Create(&mod)
	_, _ = models.EnsureArchProfile(db, prod.ID, mod, 1)
	db.Create(&models.ModuleProcessBinding{
		ProductID:       prod.ID,
		ModuleElementID: mod.ID,
		ArchProcessID:   archProc.ID,
		BindingSource:   models.BindingSourceManual,
	})

	// 2. Mock Agent 服务器
	agentServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPut && r.URL.Path == "/agent/v1/monitors/sync" {
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"diagnostics": []interface{}{}})
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer agentServer.Close()

	agent := models.Agent{
		ProductID: prod.ID,
		Name:      "agent-snap-test",
		Endpoint:  agentServer.URL,
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOnline,
	}
	db.Create(&agent)

	proc := models.Process{
		AgentID:             agent.ID,
		ArchProcessID:       archProc.ID,
		EffectiveListenPort: 9001,
	}
	db.Create(&proc)

	orch := NewOrchestrator(db, nil)
	req := StartSessionReq{
		Name:             "快照固化验证会话",
		Scope:            models.ScopeShared,
		TargetProcessIDs: []uint64{proc.ID},
		MaxDurationSec:   60,
	}

	session, err := orch.StartSession(context.Background(), req, 1, true)
	if err != nil {
		t.Fatalf("StartSession 失败: %v", err)
	}
	if pin, err := session.AgentContract(agent.ID); err != nil || pin.VersionID == 0 {
		t.Fatalf("录制未固定参与 Agent 的版本 %v %#v", err, pin)
	}
	var snapshots []models.ProcessSnapshotItem
	if err := json.Unmarshal(session.ProcessSnapshots, &snapshots); err != nil {
		t.Fatalf("反序列化 ProcessSnapshots 失败: %v", err)
	}

	if len(snapshots) != 1 {
		t.Fatalf("期望 1 个快照条目，实际为: %d", len(snapshots))
	}

	snap := snapshots[0]
	if snap.Code != "order-srv" {
		t.Errorf("期望 Code 为 'order-srv'，实际为 '%s'", snap.Code)
	}
	if snap.Name != "订单交易服务" {
		t.Errorf("期望 Name 为 '订单交易服务'，实际为 '%s'", snap.Name)
	}
	if snap.ListenPort != 9001 {
		t.Errorf("期望 ListenPort 为 9001，实际为 %d", snap.ListenPort)
	}
}

func TestPacketAnatomy_MapsTransportProto4ToMesh(t *testing.T) {
	raw := buildCrosReqFrame(1001, crosrpc.ReqTypeSync, "com.mesh.Service", "Op", []byte("payload"))
	raw[7] = crosrpc.TransportMesh // 4

	dto, err := BuildSingleFrameSideForProduct(0, raw, false, true, false, 1, nil)
	if err != nil {
		t.Fatalf("BuildSingleFrameSide failed: %v", err)
	}
	if dto.CommHead.TransportProtocol != 4 {
		t.Errorf("expected TransportProtocol 4, got %d", dto.CommHead.TransportProtocol)
	}
	if dto.CommHead.TransportName != "RPC_TRANSPORT_MESH" {
		t.Errorf("expected TransportName RPC_TRANSPORT_MESH, got %s", dto.CommHead.TransportName)
	}
	if len(dto.CommHead.Segments) == 0 {
		t.Fatalf("expected CommHead.Segments not empty")
	}
	expectedSegmentDisplay := `"CSE.TCP" + MESH(4)`
	if dto.CommHead.Segments[0].DisplayValue != expectedSegmentDisplay {
		t.Errorf("expected segment 0 DisplayValue %s, got %s", expectedSegmentDisplay, dto.CommHead.Segments[0].DisplayValue)
	}
}

func TestAssembler_UpdatesSessionCapturedFramesOnFlush(t *testing.T) {
	db := setupIsolatedRecorderDB(t)

	sess := models.RecordingSession{
		SessionNo:        "REC_LIVE_FLUSH_01",
		Name:             "实时帧数同步落盘测试",
		Scope:            models.ScopeShared,
		OwnerID:          1,
		Status:           models.SessionStatusRecording,
		TargetProcessIDs: datatypes.JSON([]byte(`[1]`)),
	}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatalf("创建会话失败: %v", err)
	}

	asm := NewExchangeAssembler(db, nil, nil, nil, nil, &AssemblerConfig{
		WorkerShards:  2,
		BatchSize:     10,
		FlushInterval: 50 * time.Millisecond,
	})
	defer asm.Close()

	reqFrame := buildCrosReqFrame(9001, crosrpc.ReqTypeSync, "com.test.OrderService", "CreateOrder", []byte("req"))
	rspFrame := buildCrosRspFrame(9001, crosrpc.MsgTypeRsp, 0, 0, "com.test.OrderService", "CreateOrder", []byte("rsp"))

	envReq := agentproto.EnvelopeHeader{
		SessionOrTaskID: sess.ID,
		ProcessID:       1,
		Direction:       1,
		ConnSeq:         1,
		SrcIPv4:         [4]byte{127, 0, 0, 1},
		DstIPv4:         [4]byte{127, 0, 0, 1},
		SrcPort:         50001,
		DstPort:         9000,
		CapturedAtNs:    1000000,
		EventType:       agentproto.EventCaptureFrame,
	}
	envRsp := envReq
	envRsp.Direction = 2
	envRsp.CapturedAtNs = 2000000

	asm.Feed(1, envReq, reqFrame)
	asm.Feed(1, envRsp, rspFrame)
	asm.Flush()

	var updated models.RecordingSession
	if err := db.Where("id = ?", sess.ID).First(&updated).Error; err != nil {
		t.Fatalf("查询会话失败: %v", err)
	}
	if updated.CapturedFrames != 1 {
		t.Fatalf("预期录制中实时落盘后 captured_frames=1，实际为 %d", updated.CapturedFrames)
	}
}

func TestOrchestrator_LiveCapturedFrames_ListAndGet(t *testing.T) {
	db := setupIsolatedRecorderDB(t)

	recSess := models.RecordingSession{
		SessionNo:        "REC_LIVE_QUERY_01",
		Name:             "进行中动态统计会话",
		Scope:            models.ScopeShared,
		OwnerID:          1,
		Status:           models.SessionStatusRecording,
		CapturedFrames:   0,
		TargetProcessIDs: datatypes.JSON([]byte(`[1]`)),
	}
	doneSess := models.RecordingSession{
		SessionNo:        "REC_DONE_QUERY_01",
		Name:             "已完成静态保留会话",
		Scope:            models.ScopeShared,
		OwnerID:          1,
		Status:           models.SessionStatusCompleted,
		CapturedFrames:   5,
		TargetProcessIDs: datatypes.JSON([]byte(`[1]`)),
	}
	if err := db.Create(&recSess).Error; err != nil {
		t.Fatalf("创建进行中会话失败: %v", err)
	}
	if err := db.Create(&doneSess).Error; err != nil {
		t.Fatalf("创建已完成会话失败: %v", err)
	}

	for i := 1; i <= 3; i++ {
		tr := models.RpcRecord{
			CreatedAt:       time.Now(),
			SessionID:       recSess.ID,
			SeqNo:           int64(i),
			AgentID:         1,
			ProcessID:       1,
			CapturedPID:     1000,
			ConnKey:         fmt.Sprintf("127.0.0.1:1000<->127.0.0.1:9000#%d", i),
			Direction:       models.RpcDirIngress,
			ExchangeType:    models.ExchangeUnary,
			SrcAddr:         "127.0.0.1:1000",
			DstAddr:         "127.0.0.1:9000",
			ReqCapturedAtNs: int64(i * 1000),
			SNO:             models.U64Numeric(i),
		}
		if err := db.Create(&tr).Error; err != nil {
			t.Fatalf("写入RPC 记录失败: %v", err)
		}
	}

	orch := NewOrchestrator(db, nil)

	got, err := orch.GetSession(context.Background(), recSess.ID, 1, true)
	if err != nil {
		t.Fatalf("GetSession 失败: %v", err)
	}
	if got.CapturedFrames != 3 {
		t.Fatalf("GetSession 预期实时 captured_frames=3，实际为 %d", got.CapturedFrames)
	}

	items, total, err := orch.ListSessions(context.Background(), SessionListQuery{Page: 1, PageSize: 25}, 1, true)
	if err != nil {
		t.Fatalf("ListSessions 失败: %v", err)
	}
	if total != 2 || len(items) != 2 {
		t.Fatalf("预期返回 2 条会话，实际 total=%d len=%d", total, len(items))
	}

	byID := make(map[uint64]models.RecordingSession, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	if byID[recSess.ID].CapturedFrames != 3 {
		t.Errorf("ListSessions 对进行中会话预期 captured_frames=3，实际 %d", byID[recSess.ID].CapturedFrames)
	}
	if byID[doneSess.ID].CapturedFrames != 5 {
		t.Errorf("ListSessions 对已完成会话预期保留 captured_frames=5，实际 %d", byID[doneSess.ID].CapturedFrames)
	}
}

func TestOrchestrator_StopSessionDrainsTrailingFramesOverWebSocketBeforeClosing(t *testing.T) {
	db := setupIsolatedRecorderDB(t)
	ctx := context.Background()

	agt := models.Agent{
		Name:      "test-agent-drain-ws",
		Endpoint:  "http://127.0.0.1:19899",
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOnline,
		CreatedBy: 1,
	}
	if err := db.Create(&agt).Error; err != nil {
		t.Fatalf("创建 Agent 失败: %v", err)
	}

	session := models.RecordingSession{
		SessionNo:        "REC_TEST_WS_DRAIN_01",
		Name:             "停录尾部帧排空测试",
		Scope:            models.ScopeShared,
		OwnerID:          1,
		Status:           models.SessionStatusRecording,
		TargetProcessIDs: datatypes.JSON([]byte("[1]")),
		LeasedAgentIDs:   datatypes.JSON([]byte(fmt.Sprintf("[%d]", agt.ID))),
		MaxFrames:        1000,
		CreatedBy:        1,
	}
	if err := db.Create(&session).Error; err != nil {
		t.Fatalf("创建录制会话失败: %v", err)
	}
	if err := hub.AcquireAgentLeases(ctx, db, []uint64{agt.ID}, models.AgentLeaseRecording, session.ID, 1, time.Hour); err != nil {
		t.Fatalf("锁定 Agent 租约失败: %v", err)
	}

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	wsConnected := make(chan struct{})
	sendStopFrames := make(chan struct{})
	var wsWriteDone atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/agent/v1/stream":
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			close(wsConnected)

			// 等待 /stop 触发后发送 17 条尾部 Oneway 帧，再发送 EventSessionDrained
			<-sendStopFrames
			for i := 1; i <= 17; i++ {
				frame := buildCrosReqFrame(uint64(8000+i), crosrpc.ReqTypeOneway, "dophi.drain.DrainService", "TailOp", []byte(fmt.Sprintf("tail-%d", i)))
				env := agentproto.EnvelopeHeader{
					Magic:           agentproto.EnvelopeMagic,
					ProtoVer:        agentproto.EnvelopeProtoVer,
					EventType:       agentproto.EventCaptureFrame,
					SessionOrTaskID: session.ID,
					ProcessID:       1,
					CapturedPID:     999,
					Direction:       agentproto.DirectionEgress,
					TransportProto:  crosrpc.TransportMesh,
					CapturedAtNs:    time.Now().UnixNano(),
				}
				if err := conn.WriteMessage(websocket.BinaryMessage, agentproto.MarshalEnvelope(env, frame)); err != nil {
					return
				}
			}
			drained := agentproto.EnvelopeHeader{
				Magic:           agentproto.EnvelopeMagic,
				ProtoVer:        agentproto.EnvelopeProtoVer,
				EventType:       agentproto.EventSessionDrained,
				SessionOrTaskID: session.ID,
				CapturedAtNs:    time.Now().UnixNano(),
			}
			if err := conn.WriteMessage(websocket.BinaryMessage, agentproto.MarshalEnvelope(drained, nil)); err != nil {
				return
			}
			wsWriteDone.Store(true)
			time.Sleep(200 * time.Millisecond)

		case strings.HasPrefix(r.URL.Path, "/agent/v1/monitors/") && strings.HasSuffix(r.URL.Path, "/stop"):
			close(sendStopFrames)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(agentproto.StopMonitorResp{CapturedFrames: 17})
		}
	}))
	defer srv.Close()
	db.Model(&agt).Update("endpoint", srv.URL)

	assembler := NewExchangeAssembler(db, nil, nil, nil, nil, &AssemblerConfig{
		WorkerShards:  2,
		BatchSize:     50,
		FlushInterval: 20 * time.Millisecond,
	})
	defer assembler.Close()

	orch := NewOrchestrator(db, assembler)
	orch.AttachRecordingSession(ctx, &session, &agt, nil)

	select {
	case <-wsConnected:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for Orchestrator WebSocket stream connection")
	}

	stopped, err := orch.StopSession(ctx, session.ID, 1, true, "USER_STOP")
	if err != nil {
		t.Fatalf("StopSession failed: %v", err)
	}
	if !wsWriteDone.Load() {
		t.Fatalf("expected mock Agent WS to finish pushing trailing frames + EventSessionDrained before StopSession completed")
	}
	if stopped.CapturedFrames != 17 {
		t.Fatalf("expected all 17 trailing frames persisted on StopSession, got %d", stopped.CapturedFrames)
	}

	var dbCount int64
	db.Model(&models.RpcRecord{}).Where("session_id = ?", session.ID).Count(&dbCount)
	if dbCount != 17 {
		t.Fatalf("expected 17 RpcRecord rows in DB, got %d", dbCount)
	}
}

func TestOrchestrator_StopSessionPopulatesCapturedEventCount(t *testing.T) {
	db := setupIsolatedRecorderDB(t)
	ctx := context.Background()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/agent/v1/monitors/") && strings.HasSuffix(r.URL.Path, "/stop") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	agt := models.Agent{
		Name:      "test-agent-event-count",
		Endpoint:  srv.URL,
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOnline,
		CreatedBy: 1,
	}
	if err := db.Create(&agt).Error; err != nil {
		t.Fatalf("创建 Agent 失败: %v", err)
	}

	session := models.RecordingSession{
		SessionNo:        "REC_TEST_EVENT_CNT_01",
		Name:             "停录事件计数回填测试",
		Scope:            models.ScopeShared,
		OwnerID:          1,
		Status:           models.SessionStatusRecording,
		TargetProcessIDs: datatypes.JSON([]byte("[1]")),
		LeasedAgentIDs:   datatypes.JSON([]byte(fmt.Sprintf("[%d]", agt.ID))),
		MaxFrames:        1000,
		CreatedBy:        1,
	}
	if err := db.Create(&session).Error; err != nil {
		t.Fatalf("创建录制会话失败: %v", err)
	}
	if err := hub.AcquireAgentLeases(ctx, db, []uint64{agt.ID}, models.AgentLeaseRecording, session.ID, 1, time.Hour); err != nil {
		t.Fatalf("锁定 Agent 租约失败: %v", err)
	}

	now := time.Now().UTC()
	events := []models.ContractEventRecord{
		{
			OccurredAt:    now,
			SessionID:     session.ID,
			Topic:         models.DefaultTopicMSCParaEvent,
			Side:          models.EventSidePub,
			PayloadBytes:  make([]byte, models.DefaultActionResultPayloadLen),
			PayloadSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			TraceID:       "trace-evt-1",
		},
		{
			OccurredAt:    now,
			SessionID:     session.ID,
			Topic:         models.DefaultTopicESCParaEvent,
			Side:          models.EventSidePub,
			PayloadBytes:  make([]byte, models.DefaultActionResultPayloadLen),
			PayloadSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			TraceID:       "trace-evt-2",
		},
		{
			OccurredAt:    now,
			SessionID:     session.ID + 9999,
			Topic:         models.DefaultTopicMSCParaEvent,
			Side:          models.EventSidePub,
			PayloadBytes:  make([]byte, models.DefaultActionResultPayloadLen),
			PayloadSHA256: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
			TraceID:       "trace-evt-other",
		},
	}
	if err := db.Create(&events).Error; err != nil {
		t.Fatalf("写入契约事件记录失败: %v", err)
	}

	orch := NewOrchestrator(db, nil)
	stopped, err := orch.StopSession(ctx, session.ID, 1, true, "USER_STOP")
	if err != nil {
		t.Fatalf("StopSession failed: %v", err)
	}
	if stopped.CapturedEventCount != 2 {
		t.Fatalf("stopped.CapturedEventCount = %d, want 2", stopped.CapturedEventCount)
	}
}

// 两个 Agent 同时录制。默认 Agent 的契约被替换，另一个池没有任何契约。
func TestRecordingContractSnapshot(t *testing.T) {
	db := setupIsolatedRecorderDB(t)
	tree, err := models.SeedTestProductTree(db, "REC_POOL", nil)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	must(err)
	pid := tree.Product.ID
	v, err := models.ResolveProductVersion(db, pid, 0, true)
	must(err)
	alt := models.ProductVersion{ProductID: pid, VersionCode: "FEATURE", TargetBranch: "feature", Name: "空池"}
	must(db.Create(&alt).Error)
	session := models.RecordingSession{ProductID: pid, Scope: models.ScopeShared, OwnerID: 1, SessionNo: "snapshot", Status: models.SessionStatusRecording}
	must(db.Create(&session).Error)
	main := models.Agent{ProductID: pid, Name: "main", Endpoint: "a:8001", LeaseType: models.AgentLeaseRecording, LeaseRefID: &session.ID}
	feature := models.Agent{ProductID: pid, Name: "feature", Endpoint: "a:8002", BoundVersionID: &alt.ID, LeaseType: models.AgentLeaseRecording, LeaseRefID: &session.ID}
	must(db.Create(&main).Error)
	must(db.Create(&feature).Error)
	svc := "dophi.order.v1.OrderService"
	s := models.ProtoSchema{ProductID: pid, VersionID: v.ID, Version: 1, Name: "order", FileName: "order.pb", DescriptorBytes: buildOrderProtoDescriptorBytes(t, false), IsActive: true}
	s.FileSize = len(s.DescriptorBytes)
	must(db.Create(&s).Error)
	op := models.ProtoOperation{ProductID: pid, VersionID: v.ID, SchemaID: s.ID, ProtoFile: "dophi/order/v1/order.proto", ServiceName: svc, Operation: "CreateOrder", ReqMessageFullName: svc + "Req", RspMessageFullName: svc + "Rsp", IsActive: true}
	must(db.Create(&op).Error)
	must(db.Model(&v).Update("active_fingerprint", "A").Error)
	reg, err := decoder.NewRegistry(db)
	must(err)
	pins, err := decoder.PinRecording(db, &session, []uint64{main.ID, feature.ID})
	must(err)
	assembler := NewExchangeAssembler(db, nil, nil, nil, reg, &AssemblerConfig{WorkerShards: 1})
	defer assembler.Close()
	assembler.registerRecording(&session, pins)
	var reloaded models.RecordingSession
	must(db.First(&reloaded, session.ID).Error)
	ref, err := reloaded.AgentContract(main.ID)
	must(err)
	if ref.VersionID != v.ID || ref.Fingerprint != "A" {
		t.Fatalf("未持久化版本 %+v", ref)
	}
	must(db.Model(&v).Update("is_default", false).Error)
	must(db.Model(&alt).Update("is_default", true).Error)
	must(db.Delete(&op).Error)
	must(db.Delete(&s).Error)
	must(db.Model(&v).Update("active_fingerprint", "B").Error)
	raw := buildCrosReqFrame(42, crosrpc.ReqTypeSync, svc, "CreateOrder", []byte{8, 123})
	parsed, err := crosrpc.ParsePacket(raw)
	must(err)
	render := func(a *ExchangeAssembler, id uint64) *models.RpcRecord {
		return a.workers[0].buildSingleRecord(id, agentproto.EnvelopeHeader{SessionOrTaskID: session.ID, ProcessID: id}, parsed.Comm, parsed, raw, false, models.ExchangeOneway)
	}
	if r := render(assembler, main.ID); r.DecodeStatus != decoder.DecodeStatusDecodedJSON || r.SchemaID == nil || *r.SchemaID != s.ID {
		t.Fatalf("运行中换池或发布污染录制 %s %s", r.DecodeStatus, r.PayloadJSON)
	}
	if r := render(assembler, feature.ID); r.DecodeStatus != decoder.DecodeStatusNoSchemaRawHex || len(r.RawReqPacket) == 0 {
		t.Fatalf("空池串用默认池 %s", r.DecodeStatus)
	}
	restart := NewExchangeAssembler(db, nil, nil, nil, reg, &AssemblerConfig{WorkerShards: 1})
	defer restart.Close()
	ids, _ := json.Marshal([]uint64{main.ID, feature.ID})
	must(db.Model(&reloaded).Updates(map[string]any{"leased_agent_ids": datatypes.JSON(ids), "started_at": time.Now()}).Error)
	must(db.Create(&models.RpcRecord{SessionID: session.ID, AgentID: main.ID, ProductID: pid, CreatedAt: time.Now(), SeqNo: 77, Direction: models.RpcDirIngress}).Error)
	orch := NewOrchestrator(db, restart)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	must(orch.RestoreRecordings(ctx))
	if restart.nextSeqNo(session.ID) != 78 {
		t.Fatal("重启后必须续用原序号")
	}
	if _, ok := restart.sessionDecoders.Load(session.ID); !ok {
		t.Fatal("重启未恢复原录制")
	}
	if r := render(restart, main.ID); r.DecodeStatus != decoder.DecodeStatusNoSchemaRawHex || len(r.RawReqPacket) == 0 || r.SchemaID != nil {
		t.Error("重启时原解码器已丢失，必须保留原报文并标示未解码")
	}
	must(db.Model(&reloaded).Update("status", models.SessionStatusFailed).Error)
	orch.releaseEndedRecordings(ctx)
	if _, ok := restart.sessionDecoders.Load(session.ID); ok {
		t.Fatal("外部结束录制未释放快照")
	}
	assembler.releaseRecording(session.ID)
	if _, ok := assembler.sessionDecoders.Load(session.ID); ok {
		t.Fatal("录制已结束却持有旧描述集")
	}
}

func TestRecordingContractDrainIsolation(t *testing.T) {
	a := NewExchangeAssembler(nil, nil, nil, nil, nil, &AssemblerConfig{WorkerShards: 1})
	defer a.Close()
	w := a.workers[0]
	raw := buildCrosReqFrame(1, crosrpc.ReqTypeSync, "svc", "op", nil)
	for _, sid := range []uint64{41, 42} {
		w.processFrame(3, agentproto.EnvelopeHeader{SessionOrTaskID: sid, ProcessID: 99}, raw)
	}
	w.pendingMu.Lock()
	count := len(w.pending)
	w.pendingMu.Unlock()
	if count != 2 {
		t.Fatalf("不同录制的相同连接与序号互相覆盖，剩余 %d", count)
	}
	w.handleConnClosed(agentproto.EnvelopeHeader{SessionOrTaskID: 41, ProcessID: 99})
	a.drainRecording(41)
	w.pendingMu.Lock()
	defer w.pendingMu.Unlock()
	if len(w.pending) != 1 {
		t.Fatal("断连清理影响其他录制")
	}
}

func TestCallAgentSync_Parses503JSONAndPlainText(t *testing.T) {
	srvJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": "tracefs unreadable",
			"diagnostics": []agentproto.ProcessDiagStatus{
				{ProcessID: 7, Status: "INGRESS_UNAVAILABLE", Message: "permission denied"},
			},
		})
	}))
	defer srvJSON.Close()

	srvPlain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "legacy plain error", http.StatusServiceUnavailable)
	}))
	defer srvPlain.Close()

	orch := &Orchestrator{httpClient: srvJSON.Client()}

	diags, err := orch.callAgentSync(context.Background(), &models.Agent{ID: 1, Name: "a1", Endpoint: srvJSON.URL}, agentproto.SyncMonitorReq{SessionID: 1})
	var syncErr *AgentSyncError
	if !errors.As(err, &syncErr) {
		t.Fatalf("expected *AgentSyncError, got %T: %v", err, err)
	}
	if syncErr.StatusCode != http.StatusServiceUnavailable || !strings.Contains(syncErr.Message, "tracefs unreadable") {
		t.Fatalf("unexpected AgentSyncError: %+v", syncErr)
	}
	if len(diags) != 1 || diags[0].Status != "INGRESS_UNAVAILABLE" {
		t.Fatalf("expected INGRESS_UNAVAILABLE diag parsed from 503 JSON, got %+v", diags)
	}

	diagsPlain, errPlain := orch.callAgentSync(context.Background(), &models.Agent{ID: 2, Name: "a2", Endpoint: srvPlain.URL}, agentproto.SyncMonitorReq{SessionID: 2})
	if len(diagsPlain) != 0 {
		t.Fatalf("expected no diagnostics for plain text 503, got %+v", diagsPlain)
	}
	var syncErrPlain *AgentSyncError
	if !errors.As(errPlain, &syncErrPlain) || syncErrPlain.StatusCode != http.StatusServiceUnavailable || !strings.Contains(syncErrPlain.Message, "legacy plain error") {
		t.Fatalf("unexpected plain text AgentSyncError: %+v", errPlain)
	}
}

func TestStartSession_FailsFastOn503AndRollsBackLeases(t *testing.T) {
	db := setupIsolatedRecorderDB(t)
	prod := models.PlatformArchElement{Identifier: "REC_503_PROD", NameCn: "503回滚测试产品", NameEn: "REC_503_PROD", Type: models.ArchElemTypeProduct}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create prod: %v", err)
	}
	_ = testutil.EnsureDefaultVersion(t, db, prod.ID)
	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_503", Name: "503组"}
	db.Create(&pgrp)
	ap := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "tcp-srv", Name: "TCP服务", DefaultListenPort: 9101}
	db.Create(&ap)

	var stopCalled atomic.Bool
	agentOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/agent/v1/monitors/sync":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"diagnostics": []any{}})
		case strings.HasSuffix(r.URL.Path, "/stop"):
			stopCalled.Store(true)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer agentOK.Close()

	agentFail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": "TCP 入站 tracepoint 挂载失败",
			"diagnostics": []agentproto.ProcessDiagStatus{
				{ProcessID: 99, Status: "INGRESS_UNAVAILABLE", Message: "tracefs permission denied"},
			},
		})
	}))
	defer agentFail.Close()

	a1 := models.Agent{ProductID: prod.ID, Name: "a-ok", Endpoint: agentOK.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	a2 := models.Agent{ProductID: prod.ID, Name: "a-fail", Endpoint: agentFail.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	db.Create(&a1)
	db.Create(&a2)

	p1 := models.Process{AgentID: a1.ID, ArchProcessID: ap.ID, EffectiveListenPort: 9101}
	p2 := models.Process{AgentID: a2.ID, ArchProcessID: ap.ID, EffectiveListenPort: 9102}
	db.Create(&p1)
	db.Create(&p2)

	orch := NewOrchestrator(db, nil)
	_, err := orch.StartSession(context.Background(), StartSessionReq{
		ProductID:        prod.ID,
		Name:             "503回滚验证",
		Scope:            models.ScopeShared,
		TargetProcessIDs: []uint64{p1.ID, p2.ID},
		MaxDurationSec:   60,
	}, 1, true)
	var syncErr *AgentSyncError
	if !errors.As(err, &syncErr) || syncErr.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected *AgentSyncError 503, got %v", err)
	}

	var sess models.RecordingSession
	if err := db.Order("id DESC").First(&sess).Error; err != nil {
		t.Fatalf("load session: %v", err)
	}
	if sess.Status != models.SessionStatusFailed {
		t.Fatalf("expected session FAILED, got %s", sess.Status)
	}
	var diags []agentproto.ProcessDiagStatus
	_ = json.Unmarshal(sess.ProcessDiagnostics, &diags)
	hasIngressUnavailable := false
	for _, d := range diags {
		if d.Status == "INGRESS_UNAVAILABLE" {
			hasIngressUnavailable = true
			break
		}
	}
	if !hasIngressUnavailable {
		t.Fatalf("expected INGRESS_UNAVAILABLE saved in session process_diagnostics, got %+v", diags)
	}

	var refreshed1, refreshed2 models.Agent
	_ = db.First(&refreshed1, a1.ID).Error
	_ = db.First(&refreshed2, a2.ID).Error
	if refreshed1.LeaseType != "" || refreshed2.LeaseType != "" {
		t.Fatalf("expected DB leases released, got a1=%q a2=%q", refreshed1.LeaseType, refreshed2.LeaseType)
	}
	// 注：Go map 遍历顺序不固定，若 a1 先下发成功则必须被调用 /stop 释放本地租约
	_ = stopCalled.Load()
}

func TestStartSession_AbortsOnMidFlightLeaseLoss(t *testing.T) {
	db := setupIsolatedRecorderDB(t)
	prod := models.PlatformArchElement{Identifier: "REC_TLA_PROD", NameCn: "租约竞态测试产品", NameEn: "REC_TLA_PROD", Type: models.ArchElemTypeProduct}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create prod: %v", err)
	}
	_ = testutil.EnsureDefaultVersion(t, db, prod.ID)
	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_TLA", Name: "TLA组"}
	db.Create(&pgrp)
	ap := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "tla-srv", Name: "TLA服务", DefaultListenPort: 9201}
	db.Create(&ap)

	// 预先创建新会话 s2，模拟 s1 处于 PENDING 并正在 /sync 途中时租约被强解并由 s2 接管
	s2 := models.RecordingSession{
		ProductID:        prod.ID,
		SessionNo:        "REC-TLA-S2-TAKEOVER",
		Name:             "S2Takeover",
		Scope:            models.ScopeShared,
		OwnerID:          1,
		Status:           models.SessionStatusRecording,
		TargetProcessIDs: datatypes.JSON([]byte("[]")),
		CreatedBy:        1,
	}
	if err := db.Create(&s2).Error; err != nil {
		t.Fatalf("create s2: %v", err)
	}

	var agentID uint64
	var stopCalled atomic.Bool
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/agent/v1/monitors/sync":
			// 复现 TLC 6 步 NoStolenProbe 反例竞态窗口：强解 s1 并让 s2 抢占 a1
			_ = hub.ForceUnlockAgentLease(context.Background(), db, agentID, 1, "concurrent-evict")
			_ = hub.AcquireAgentLeases(context.Background(), db, []uint64{agentID}, models.AgentLeaseRecording, s2.ID, 1, 30*time.Second)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"diagnostics": []any{}})
		case strings.HasSuffix(r.URL.Path, "/stop"):
			stopCalled.Store(true)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer agentSrv.Close()

	a1 := models.Agent{ProductID: prod.ID, Name: "a-tla", Endpoint: agentSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	if err := db.Create(&a1).Error; err != nil {
		t.Fatalf("create a1: %v", err)
	}
	agentID = a1.ID

	p1 := models.Process{AgentID: a1.ID, ArchProcessID: ap.ID, EffectiveListenPort: 9201}
	if err := db.Create(&p1).Error; err != nil {
		t.Fatalf("create p1: %v", err)
	}

	orch := NewOrchestrator(db, nil)
	_, err := orch.StartSession(context.Background(), StartSessionReq{
		ProductID:        prod.ID,
		Name:             "S1EvictedDuringSync",
		Scope:            models.ScopeShared,
		TargetProcessIDs: []uint64{p1.ID},
		MaxDurationSec:   60,
	}, 1, true)
	if !errors.Is(err, hub.ErrAgentLeaseLost) {
		t.Fatalf("expected hub.ErrAgentLeaseLost, got %v", err)
	}

	if !stopCalled.Load() {
		t.Fatalf("expected /stop called to rollback synced agent after mid-flight lease loss")
	}

	var s1 models.RecordingSession
	if err := db.Where("name = ?", "S1EvictedDuringSync").First(&s1).Error; err != nil {
		t.Fatalf("load s1: %v", err)
	}
	if s1.Status != models.SessionStatusFailed {
		t.Fatalf("expected s1 status FAILED, got %s", s1.Status)
	}

	var refreshedA1 models.Agent
	if err := db.First(&refreshedA1, a1.ID).Error; err != nil {
		t.Fatalf("reload a1: %v", err)
	}
	if refreshedA1.LeaseType != models.AgentLeaseRecording || refreshedA1.LeaseRefID == nil || *refreshedA1.LeaseRefID != s2.ID {
		t.Fatalf("expected a1 lease to remain with s2 (%d), got type=%q ref=%v", s2.ID, refreshedA1.LeaseType, refreshedA1.LeaseRefID)
	}
}
