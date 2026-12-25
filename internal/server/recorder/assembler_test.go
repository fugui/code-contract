package recorder

import (
	"encoding/binary"
	"encoding/json"
	"net"
	"testing"
	"time"

	"code-contract/internal/server/callgraph"
	"code-contract/internal/server/decoder"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/gorm"
)

func buildTestOrderFDS(t *testing.T) []byte {
	t.Helper()
	reqFields := []*descriptorpb.FieldDescriptorProto{
		{
			Name:   proto.String("order_id"),
			Number: proto.Int32(1),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_UINT64.Enum(),
		},
		{
			Name:   proto.String("sku_id"),
			Number: proto.Int32(2),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
		},
	}
	rspFields := []*descriptorpb.FieldDescriptorProto{
		{
			Name:   proto.String("code"),
			Number: proto.Int32(1),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(),
		},
		{
			Name:   proto.String("order_id"),
			Number: proto.Int32(2),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_UINT64.Enum(),
		},
		{
			Name:   proto.String("message"),
			Number: proto.Int32(3),
			Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
		},
	}

	fileProto := &descriptorpb.FileDescriptorProto{
		Syntax:  proto.String("proto3"),
		Name:    proto.String("dophi/order/v1/trade.proto"),
		Package: proto.String("dophi.order.v1"),
		MessageType: []*descriptorpb.DescriptorProto{
			{Name: proto.String("TradeServiceReq"), Field: reqFields},
			{Name: proto.String("TradeServiceRsp"), Field: rspFields},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("TradeService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String("CreateOrder"),
						InputType:  proto.String(".dophi.order.v1.TradeServiceReq"),
						OutputType: proto.String(".dophi.order.v1.TradeServiceRsp"),
					},
				},
			},
		},
	}

	fds := &descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{fileProto}}
	raw, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("marshal FDS failed: %v", err)
	}
	return raw
}

// T-M13-04: 慢轨解码落盘与发起序单调自增、连接级 MNG 对端身份与业务错误提取
func TestAssembler_SlowTrackDecode_SeqNo_PeerProc_AndBizError(t *testing.T) {
	db := testutil.SetupContractDB(t)

	tree, ver := testutil.SeedDefaultPool(t, db, "ASM_SLOW")
	if err := models.WithPool(db, tree.Product.ID, ver.ID, func(tx *gorm.DB) error {
		r, err := decoder.NewRegistry(tx)
		if err != nil {
			return err
		}
		_, _, _, err = r.UploadSchema(decoder.UploadSchemaInput{
			ProductID:    tree.Product.ID,
			Name:         "trade_schema",
			VersionTag:   "v1.0.0",
			FileName:     "trade.pb",
			RawBytes:     buildTestOrderFDS(t),
			AutoActivate: true,
		})
		return err
	}); err != nil {
		t.Fatalf("UploadSchema failed: %v", err)
	}
	testutil.PublishDefaultVersion(t, db, tree.Product.ID, "fp-asm-slow")

	dec, err := decoder.NewRegistry(db)
	if err != nil {
		t.Fatalf("NewRegistry failed: %v", err)
	}
	if err := dec.ReloadProduct(tree.Product.ID); err != nil {
		t.Fatalf("ReloadProduct failed: %v", err)
	}

	sess := models.RecordingSession{
		ProductID: tree.Product.ID,
		SessionNo: "REC_ASM_SLOW_01",
		Name:      "慢轨解码测试会话",
		Scope:     models.ScopeShared,
		Status:    models.SessionStatusRecording,
	}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatalf("create RecordingSession failed: %v", err)
	}
	agt := models.Agent{
		ProductID:  tree.Product.ID,
		Name:       "asm-slow-agent",
		Endpoint:   "http://127.0.0.1:19801",
		Scope:      models.ScopeShared,
		Status:     models.AgentStatusOnline,
		LeaseType:  models.AgentLeaseRecording,
		LeaseRefID: &sess.ID,
	}
	if err := db.Create(&agt).Error; err != nil {
		t.Fatalf("create Agent failed: %v", err)
	}
	pins, err := decoder.PinRecording(db, &sess, []uint64{agt.ID})
	if err != nil {
		t.Fatalf("PinRecording failed: %v", err)
	}

	// 构造 ExchangeAssembler
	cfg := &AssemblerConfig{
		WorkerShards:    2,
		BatchSize:       10,
		FlushInterval:   50 * time.Millisecond,
		DefaultTimeout:  5 * time.Second,
		MaxPendingLimit: 100,
	}
	assembler := NewExchangeAssembler(db, nil, nil, nil, dec, cfg)
	defer assembler.Close()
	assembler.registerRecording(&sess, pins)

	sessionID := sess.ID
	agentID := agt.ID
	processID := uint64(10)
	pid := uint32(54321)

	// 连接四元组
	srcIP := net.ParseIP("192.168.1.100").To4()
	dstIP := net.ParseIP("192.168.1.200").To4()
	srcPort := uint16(43210)
	dstPort := uint16(8091)
	connSeq := uint32(1)

	// 1. 发送前置 MNG 握手帧 (MsgType=5), ProcName="api-gw"
	mngSession := make([]byte, 88)
	binary.BigEndian.PutUint16(mngSession[0:2], 1)
	binary.BigEndian.PutUint16(mngSession[2:4], 1)
	copy(mngSession[8:72], []byte("api-gw\x00"))

	commMng := crosrpc.CommHead{
		TransportProto: crosrpc.TransportTCP,
		SNO:            10,
		Length:         88,
		HeadLen:        88,
		MsgType:        crosrpc.MsgTypeMng,
		IsPacked:       1,
	}
	copy(commMng.Magic[:], []byte(crosrpc.MagicPrefix))
	mngPacket := append(commMng.Marshal(), mngSession...)

	mngEnv := agentproto.EnvelopeHeader{
		Magic:           agentproto.EnvelopeMagic,
		ProtoVer:        agentproto.EnvelopeProtoVer,
		EventType:       agentproto.EventCaptureFrame,
		SessionOrTaskID: sessionID,
		ProcessID:       processID,
		CapturedPID:     pid,
		Direction:       agentproto.DirectionIngress,
		CapturedAtNs:    5_000_000,
		SrcPort:         srcPort,
		DstPort:         dstPort,
		ConnSeq:         connSeq,
	}
	mngEnv.SetSrcIP(srcIP)
	mngEnv.SetDstIP(dstIP)
	assembler.Feed(agentID, mngEnv, mngPacket)

	// 2. 构造父 INGRESS 报文 (SNO=1001, t=10ms)
	// order_id = 9981 (field 1 varint: 0x08, 0xfd, 0x4d), sku_id = "SKU-99" (field 2 string: 0x12, 0x06, "SKU-99")
	orderReqPayload := []byte{0x08, 0xfd, 0x4d, 0x12, 0x06, 'S', 'K', 'U', '-', '9', '9'}
	// order_rsp: code = 4009 (field 1 varint: 0x08, 0xa9, 0x1f), order_id = 9981 (field 2 varint: 0x10, 0xfd, 0x4d)
	orderRspPayload := []byte{0x08, 0xa9, 0x1f, 0x10, 0xfd, 0x4d}

	parentReqPkt := buildCrosReqFrameWithDOTR(1001, "dophi.order.v1.TradeService", "CreateOrder", 8888, 1, 0, orderReqPayload)
	parentRspPkt := buildCrosRspFrame(1001, crosrpc.MsgTypeRsp, 1, 0, "dophi.order.v1.TradeService", "CreateOrder", orderRspPayload)

	parentEnvReq := agentproto.EnvelopeHeader{
		Magic:           agentproto.EnvelopeMagic,
		ProtoVer:        agentproto.EnvelopeProtoVer,
		EventType:       agentproto.EventCaptureFrame,
		SessionOrTaskID: sessionID,
		ProcessID:       processID,
		CapturedPID:     pid,
		Direction:       agentproto.DirectionIngress,
		CapturedAtNs:    10_000_000, // t=10ms
		SrcPort:         srcPort,
		DstPort:         dstPort,
		ConnSeq:         connSeq,
	}
	parentEnvReq.SetSrcIP(srcIP)
	parentEnvReq.SetDstIP(dstIP)

	// 注入父 INGRESS REQ
	assembler.Feed(agentID, parentEnvReq, parentReqPkt)

	// 3. 构造子 EGRESS 报文 (SNO=2001, t=12ms, 终结于 t=15ms)
	childSrcPort := uint16(51234)
	childDstPort := uint16(9090)
	childConnSeq := uint32(2)

	childReqPkt := buildCrosReqFrameWithDOTR(2001, "dophi.order.v1.TradeService", "CreateOrder", 8888, 2, 1, orderReqPayload)
	childRspPkt := buildCrosRspFrame(2001, crosrpc.MsgTypeRsp, 1, 0, "dophi.order.v1.TradeService", "CreateOrder", orderRspPayload)

	childEnvReq := agentproto.EnvelopeHeader{
		Magic:           agentproto.EnvelopeMagic,
		ProtoVer:        agentproto.EnvelopeProtoVer,
		EventType:       agentproto.EventCaptureFrame,
		SessionOrTaskID: sessionID,
		ProcessID:       processID,
		CapturedPID:     pid,
		Direction:       agentproto.DirectionEgress,
		CapturedAtNs:    12_000_000, // t=12ms
		SrcPort:         childSrcPort,
		DstPort:         childDstPort,
		ConnSeq:         childConnSeq,
	}
	childEnvReq.SetSrcIP(srcIP)
	childEnvReq.SetDstIP(dstIP)

	childEnvRsp := agentproto.EnvelopeHeader{
		Magic:           agentproto.EnvelopeMagic,
		ProtoVer:        agentproto.EnvelopeProtoVer,
		EventType:       agentproto.EventCaptureFrame,
		SessionOrTaskID: sessionID,
		ProcessID:       processID,
		CapturedPID:     pid,
		Direction:       agentproto.DirectionEgress,
		CapturedAtNs:    15_000_000, // t=15ms
		SrcPort:         childSrcPort,
		DstPort:         childDstPort,
		ConnSeq:         childConnSeq,
	}
	childEnvRsp.SetSrcIP(srcIP)
	childEnvRsp.SetDstIP(dstIP)

	// 注入子 EGRESS REQ -> 子 EGRESS RSP
	assembler.Feed(agentID, childEnvReq, childReqPkt)
	assembler.Feed(agentID, childEnvRsp, childRspPkt)

	// 4. 注入父 INGRESS RSP (t=25ms)
	parentEnvRsp := agentproto.EnvelopeHeader{
		Magic:           agentproto.EnvelopeMagic,
		ProtoVer:        agentproto.EnvelopeProtoVer,
		EventType:       agentproto.EventCaptureFrame,
		SessionOrTaskID: sessionID,
		ProcessID:       processID,
		CapturedPID:     pid,
		Direction:       agentproto.DirectionIngress,
		CapturedAtNs:    25_000_000, // t=25ms
		SrcPort:         srcPort,
		DstPort:         dstPort,
		ConnSeq:         connSeq,
	}
	parentEnvRsp.SetSrcIP(srcIP)
	parentEnvRsp.SetDstIP(dstIP)
	assembler.Feed(agentID, parentEnvRsp, parentRspPkt)

	// 刷新落盘
	assembler.Flush()
	time.Sleep(100 * time.Millisecond)

	// 查询落盘数据
	var records []models.RpcRecord
	if err := db.Where("session_id = ?", sessionID).Order("seq_no ASC").Find(&records).Error; err != nil {
		t.Fatalf("查询 rpc_records 失败: %v", err)
	}

	// 应该有 MNG(1), 父(1), 子(1) 共 3 条记录
	if len(records) < 3 {
		t.Fatalf("期望至少落盘 3 条记录，实际落盘 %d 条", len(records))
	}

	var mngRec, parentRec, childRec *models.RpcRecord
	for i := range records {
		r := &records[i]
		if r.ExchangeType == models.ExchangeMng {
			mngRec = r
		} else if r.Direction == models.RpcDirIngress && r.ExchangeType == models.ExchangeUnary {
			parentRec = r
		} else if r.Direction == models.RpcDirEgress && r.ExchangeType == models.ExchangeUnary {
			childRec = r
		}
	}

	if mngRec == nil || parentRec == nil || childRec == nil {
		t.Fatalf("未完整提取到 MNG、父 INGRESS 和子 EGRESS 记录")
	}

	if mngRec.DecodeStatus != decoder.DecodeStatusMngRaw {
		t.Errorf("MNG 记录 DecodeStatus 期望 %s，实际为 %q", decoder.DecodeStatusMngRaw, mngRec.DecodeStatus)
	}
	var mngHeaders map[string]interface{}
	if err := json.Unmarshal([]byte(mngRec.HeadersJSON), &mngHeaders); err != nil {
		t.Fatalf("反序列化 MNG headers_json 失败: %v", err)
	}
	mngMeta, _ := mngHeaders["meta"].(map[string]interface{})
	if mngMeta["mng_type_name"] != "CROS_AUTHORIZE_CONN" {
		t.Errorf("mng_type_name 期望 CROS_AUTHORIZE_CONN，实际为 %v", mngMeta["mng_type_name"])
	}

	// 断言发起序: MNG (SeqNo=1) < 父 (SeqNo=2) < 子 (SeqNo=3)
	if !(mngRec.SeqNo < parentRec.SeqNo && parentRec.SeqNo < childRec.SeqNo) {
		t.Errorf("发起序未保持单调递增: mng=%d, parent=%d, child=%d", mngRec.SeqNo, parentRec.SeqNo, childRec.SeqNo)
	}

	// 断言父记录 payload_json 包含真实解码的 req 与 rsp（绝非 null）
	var parentPayload map[string]interface{}
	if err := json.Unmarshal([]byte(parentRec.PayloadJSON), &parentPayload); err != nil {
		t.Fatalf("反序列化父记录 payload_json 失败: %v", err)
	}
	if parentPayload["req"] == nil {
		t.Errorf("父记录 req 载荷落盘为 null: %s", string(parentRec.PayloadJSON))
	}
	if parentPayload["rsp"] == nil {
		t.Errorf("父记录 rsp 载荷落盘为 null: %s", string(parentRec.PayloadJSON))
	}

	// 断言同连接前置 MNG 帧 acProcName="api-gw" 正确注入父记录 headers_json.meta.peer_proc_name
	var headers map[string]interface{}
	if err := json.Unmarshal([]byte(parentRec.HeadersJSON), &headers); err != nil {
		t.Fatalf("反序列化 headers_json 失败: %v", err)
	}
	meta, ok := headers["meta"].(map[string]interface{})
	if !ok || meta == nil {
		t.Fatalf("父记录 headers_json 缺少 meta: %s", string(parentRec.HeadersJSON))
	}
	if meta["peer_proc_name"] != "api-gw" {
		t.Errorf("peer_proc_name 期望 api-gw，实际为 %v", meta["peer_proc_name"])
	}

	// 断言业务错误被正确识别 (code = 4009)
	if meta["biz_error"] != true {
		t.Errorf("biz_error 期望 true，实际为 %v", meta["biz_error"])
	}
	if meta["biz_status_summary"] != "code=4009" {
		t.Errorf("biz_status_summary 期望 code=4009，实际为 %v", meta["biz_status_summary"])
	}
}

func TestExchangeAssembler_PersistsTransportProto4Mesh_ZeroDDL(t *testing.T) {
	db := testutil.SetupContractDB(t)

	cfg := &AssemblerConfig{
		WorkerShards:    1,
		BatchSize:       10,
		FlushInterval:   20 * time.Millisecond,
		DefaultTimeout:  5 * time.Second,
		MaxPendingLimit: 100,
	}
	assembler := NewExchangeAssembler(db, nil, nil, nil, nil, cfg)
	defer assembler.Close()

	sessionID := uint64(9901)
	processID := uint64(55)
	pid := uint32(12345)

	srcIP := net.ParseIP("10.0.0.1").To4()
	dstIP := net.ParseIP("10.0.0.2").To4()
	srcPort := uint16(50001)
	dstPort := uint16(50002)

	// 1. Ingress Request with TransportProto = 4 (Mesh)
	reqPkt := make([]byte, crosrpc.CommHeadLen+160+20)
	copy(reqPkt[0:7], []byte(crosrpc.MagicPrefix))
	reqPkt[7] = crosrpc.TransportMesh // 4
	binary.BigEndian.PutUint64(reqPkt[8:16], 889900)
	binary.BigEndian.PutUint32(reqPkt[16:20], 180)
	binary.BigEndian.PutUint16(reqPkt[20:22], 160)
	reqPkt[22] = crosrpc.MsgTypeReq
	reqPkt[23] = 1
	copy(reqPkt[24+8:24+72], []byte("MeshOrderService\x00"))
	copy(reqPkt[24+72:24+136], []byte("CreateMeshOrder\x00"))
	copy(reqPkt[24+160:], []byte("mesh_protobuf_binary"))

	reqEnv := agentproto.EnvelopeHeader{
		Magic:           agentproto.EnvelopeMagic,
		ProtoVer:        agentproto.EnvelopeProtoVer,
		EventType:       agentproto.EventCaptureFrame,
		SessionOrTaskID: sessionID,
		ProcessID:       processID,
		CapturedPID:     pid,
		Direction:       agentproto.DirectionIngress,
		Flags:           0,
		TransportProto:  4, // MESH declared on envelope
		CapturedAtNs:    time.Now().UnixNano(),
		SrcPort:         srcPort,
		DstPort:         dstPort,
		ConnSeq:         1,
	}
	copy(reqEnv.SrcIPv4[:], srcIP)
	copy(reqEnv.DstIPv4[:], dstIP)

	assembler.Feed(1, reqEnv, reqPkt)

	// 2. Ingress Response (matching SNO 889900)
	rspPkt := make([]byte, crosrpc.CommHeadLen+156+10)
	copy(rspPkt[0:7], []byte(crosrpc.MagicPrefix))
	rspPkt[7] = crosrpc.TransportMesh // 4
	binary.BigEndian.PutUint64(rspPkt[8:16], 889900)
	binary.BigEndian.PutUint32(rspPkt[16:20], 166)
	binary.BigEndian.PutUint16(rspPkt[20:22], 156)
	rspPkt[22] = crosrpc.MsgTypeRsp
	rspPkt[23] = 1
	copy(rspPkt[24+8:24+72], []byte("MeshOrderService\x00"))
	copy(rspPkt[24+72:24+136], []byte("CreateMeshOrder\x00"))
	copy(rspPkt[24+156:], []byte("mesh_rsp_ok"))

	rspEnv := agentproto.EnvelopeHeader{
		Magic:           agentproto.EnvelopeMagic,
		ProtoVer:        agentproto.EnvelopeProtoVer,
		EventType:       agentproto.EventCaptureFrame,
		SessionOrTaskID: sessionID,
		ProcessID:       processID,
		CapturedPID:     pid,
		Direction:       agentproto.DirectionEgress,
		Flags:           0,
		TransportProto:  4, // MESH
		CapturedAtNs:    time.Now().UnixNano() + 1000000,
		SrcPort:         dstPort,
		DstPort:         srcPort,
		ConnSeq:         1,
	}
	copy(rspEnv.SrcIPv4[:], dstIP)
	copy(rspEnv.DstIPv4[:], srcIP)

	assembler.Feed(1, rspEnv, rspPkt)

	assembler.Flush()

	var record models.RpcRecord
	if err := db.Where("session_id = ? AND sno = ?", sessionID, 889900).First(&record).Error; err != nil {
		t.Fatalf("failed to find persisted rpc record: %v", err)
	}

	if record.TransportProto != 4 {
		t.Errorf("expected record.TransportProto == 4 (MESH), got %d", record.TransportProto)
	}
	if record.ExchangeType != models.ExchangeUnary {
		t.Errorf("expected ExchangeUnary, got %s", record.ExchangeType)
	}
}

func TestExchangeAssembler_BidirectionalMngDoesNotOverwritePeerProcName(t *testing.T) {
	db := testutil.SetupContractDB(t)

	cfg := &AssemblerConfig{
		WorkerShards:    1,
		BatchSize:       10,
		FlushInterval:   20 * time.Millisecond,
		DefaultTimeout:  5 * time.Second,
		MaxPendingLimit: 100,
	}
	assembler := NewExchangeAssembler(db, nil, nil, nil, nil, cfg)
	defer assembler.Close()

	sessionID := uint64(7003)
	processID := uint64(30)
	pid := uint32(65432)
	srcIP := net.ParseIP("10.10.1.11").To4()
	dstIP := net.ParseIP("10.10.1.22").To4()
	srcPort := uint16(41000)
	dstPort := uint16(8092)
	connSeq := uint32(7)

	buildMng := func(role uint16, mngType uint16, rspResult uint32, procName string) []byte {
		sess := make([]byte, 88)
		binary.BigEndian.PutUint16(sess[0:2], role)
		binary.BigEndian.PutUint16(sess[2:4], mngType)
		binary.BigEndian.PutUint32(sess[4:8], rspResult)
		copy(sess[8:72], []byte(procName+"\x00"))
		comm := crosrpc.CommHead{
			TransportProto: crosrpc.TransportTCP,
			SNO:            0,
			Length:         88,
			HeadLen:        88,
			MsgType:        crosrpc.MsgTypeMng,
			IsPacked:       0,
		}
		copy(comm.Magic[:], []byte(crosrpc.MagicPrefix))
		return append(comm.Marshal(), sess...)
	}

	makeEnv := func(dir uint8, ts int64) agentproto.EnvelopeHeader {
		env := agentproto.EnvelopeHeader{
			Magic:           agentproto.EnvelopeMagic,
			ProtoVer:        agentproto.EnvelopeProtoVer,
			EventType:       agentproto.EventCaptureFrame,
			SessionOrTaskID: sessionID,
			ProcessID:       processID,
			CapturedPID:     pid,
			Direction:       dir,
			CapturedAtNs:    ts,
			SrcPort:         srcPort,
			DstPort:         dstPort,
			ConnSeq:         connSeq,
		}
		env.SetSrcIP(srcIP)
		env.SetDstIP(dstIP)
		return env
	}

	// 1. INGRESS 鉴权请求 (bRspResult=0, procName="WALST")
	assembler.Feed(1, makeEnv(agentproto.DirectionIngress, 1_000_000), buildMng(crosrpc.MngRoleClient, crosrpc.MngAuthorizeConn, 0, "WALST"))
	// 2. 同连接紧随的 INGRESS 鉴权应答 (bRspResult=1, procName="WAL"，本端自身名不应覆写 WALST)
	assembler.Feed(1, makeEnv(agentproto.DirectionIngress, 1_500_000), buildMng(crosrpc.MngRoleServer, crosrpc.MngAuthorizeConn, 1, "WAL"))
	// 3. 紧随的业务调用
	reqPkt := buildCrosReqFrameWithDOTR(101, "WALService-WALService", "WALRequestPeriodicScanA", 1, 1, 0, []byte{0x08, 0x01})
	rspPkt := buildCrosRspFrame(101, crosrpc.MsgTypeRsp, 1, 0, "WALService-WALService", "WALRequestPeriodicScanA", []byte{0x08, 0x00})
	assembler.Feed(1, makeEnv(agentproto.DirectionIngress, 2_000_000), reqPkt)
	assembler.Feed(1, makeEnv(agentproto.DirectionIngress, 3_000_000), rspPkt)

	assembler.Flush()
	time.Sleep(80 * time.Millisecond)

	var records []models.RpcRecord
	if err := db.Where("session_id = ?", sessionID).Order("seq_no ASC, id ASC").Find(&records).Error; err != nil {
		t.Fatalf("查询 rpc_records 失败: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("期望落盘 3 条记录，实际 %d 条", len(records))
	}
	for i := 0; i < 2; i++ {
		if records[i].ExchangeType != models.ExchangeMng || records[i].DecodeStatus != decoder.DecodeStatusMngRaw {
			t.Fatalf("MNG 记录 #%d 状态不符合预期: exchange=%s decode_status=%q", i, records[i].ExchangeType, records[i].DecodeStatus)
		}
		if records[i].ServiceName != "" || records[i].Operation != "" {
			t.Fatalf("MNG 记录 #%d 不应写入伪造契约名: svc=%q op=%q", i, records[i].ServiceName, records[i].Operation)
		}
	}

	var bizHeaders map[string]interface{}
	if err := json.Unmarshal([]byte(records[2].HeadersJSON), &bizHeaders); err != nil {
		t.Fatalf("解析业务记录 headers_json 失败: %v", err)
	}
	meta, _ := bizHeaders["meta"].(map[string]interface{})
	if meta["peer_proc_name"] != "WALST" {
		t.Fatalf("peer_proc_name 被本端应答覆写，期望 WALST，实际 %v", meta["peer_proc_name"])
	}
}

func TestExchangeAssembler_PeerInfoFallbackPriorityAndDrain(t *testing.T) {
	db := testutil.SetupContractDB(t)

	cfg := &AssemblerConfig{
		WorkerShards:    1,
		BatchSize:       10,
		FlushInterval:   20 * time.Millisecond,
		DefaultTimeout:  5 * time.Second,
		MaxPendingLimit: 100,
	}
	assembler := NewExchangeAssembler(db, nil, nil, nil, nil, cfg)
	defer assembler.Close()

	makeEnv := func(sessionID uint64, srcIP, dstIP string, srcPort, dstPort uint16, connSeq uint32, evType uint8, ts int64) agentproto.EnvelopeHeader {
		env := agentproto.EnvelopeHeader{
			Magic:           agentproto.EnvelopeMagic,
			ProtoVer:        agentproto.EnvelopeProtoVer,
			EventType:       evType,
			SessionOrTaskID: sessionID,
			ProcessID:       10,
			CapturedPID:     100,
			Direction:       agentproto.DirectionIngress,
			CapturedAtNs:    ts,
			SrcPort:         srcPort,
			DstPort:         dstPort,
			ConnSeq:         connSeq,
		}
		env.SetSrcIP(net.ParseIP(srcIP))
		env.SetDstIP(net.ParseIP(dstIP))
		return env
	}

	buildMng := func(procName string) []byte {
		sess := make([]byte, 88)
		binary.BigEndian.PutUint16(sess[0:2], crosrpc.MngRoleClient)
		binary.BigEndian.PutUint16(sess[2:4], crosrpc.MngAuthorizeConn)
		binary.BigEndian.PutUint32(sess[4:8], 0)
		copy(sess[8:72], []byte(procName+"\x00"))
		comm := crosrpc.CommHead{
			TransportProto: crosrpc.TransportTCP,
			SNO:            0,
			Length:         88,
			HeadLen:        88,
			MsgType:        crosrpc.MsgTypeMng,
		}
		copy(comm.Magic[:], []byte(crosrpc.MagicPrefix))
		return append(comm.Marshal(), sess...)
	}

	buildOneway := func(sno uint64, op string) []byte {
		sessionHead := make([]byte, 160)
		binary.BigEndian.PutUint16(sessionHead[0:2], 1)
		binary.BigEndian.PutUint16(sessionHead[2:4], 160)
		copy(sessionHead[8:72], []byte("WALService-0"))
		copy(sessionHead[72:136], []byte(op))
		sessionHead[136] = crosrpc.ReqTypeOneway
		comm := crosrpc.CommHead{
			TransportProto: crosrpc.TransportTCP,
			SNO:            sno,
			Length:         uint32(len(sessionHead) + 2),
			HeadLen:        uint16(len(sessionHead)),
			MsgType:        crosrpc.MsgTypeReq,
		}
		copy(comm.Magic[:], []byte(crosrpc.MagicPrefix))
		return append(append(comm.Marshal(), sessionHead...), 0x08, 0x01)
	}

	fbBytes := func(pid uint32, name string) []byte {
		b, _ := json.Marshal(agentproto.ConnPeerInfoPayload{PeerPID: pid, PeerProcName: name})
		return b
	}

	s1 := uint64(8101)
	s2 := uint64(8102)

	// Case 1: 连接 1 仅 FeedPeerInfo -> UNARY、ONEWAY、REQ_ONLY 均注入兜底 peer_proc_name 与 peer_pid
	assembler.FeedPeerInfo(1, makeEnv(s1, "10.29.92.80", "10.29.92.80", 45101, 9001, 11, agentproto.EventConnPeerInfo, 1_000_000), fbBytes(200, "order_client"))
	assembler.Feed(1, makeEnv(s1, "10.29.92.80", "10.29.92.80", 45101, 9001, 11, agentproto.EventCaptureFrame, 2_000_000),
		buildCrosReqFrameWithDOTR(1, "WALService-0", "OpUnary", 1, 1, 0, []byte{0x08, 0x01}))
	assembler.Feed(1, makeEnv(s1, "10.29.92.80", "10.29.92.80", 45101, 9001, 11, agentproto.EventCaptureFrame, 3_000_000),
		buildCrosRspFrame(1, crosrpc.MsgTypeRsp, 1, 0, "WALService-0", "OpUnary", []byte{0x08, 0x00}))
	assembler.Feed(1, makeEnv(s1, "10.29.92.80", "10.29.92.80", 45101, 9001, 11, agentproto.EventCaptureFrame, 4_000_000),
		buildOneway(2, "OpOneway"))
	assembler.Feed(1, makeEnv(s1, "10.29.92.80", "10.29.92.80", 45101, 9001, 11, agentproto.EventCaptureFrame, 5_000_000),
		buildCrosReqFrameWithDOTR(3, "WALService-0", "OpReqOnly", 1, 2, 0, []byte{0x08, 0x01}))
	assembler.FeedConnClosed(1, makeEnv(s1, "10.29.92.80", "10.29.92.80", 45101, 9001, 11, agentproto.EventConnClosed, 6_000_000))

	// Case 2: MNG 对端自报进程名优先级高于 FeedPeerInfo（MNG 在后也应覆盖兜底）
	assembler.FeedPeerInfo(1, makeEnv(s1, "10.29.92.80", "10.29.92.80", 45102, 9001, 12, agentproto.EventConnPeerInfo, 1_000_000), fbBytes(201, "proc_exe_fallback"))
	assembler.Feed(1, makeEnv(s1, "10.29.92.80", "10.29.92.80", 45102, 9001, 12, agentproto.EventCaptureFrame, 2_000_000), buildMng("MNG_AUTH_NAME"))
	assembler.Feed(1, makeEnv(s1, "10.29.92.80", "10.29.92.80", 45102, 9001, 12, agentproto.EventCaptureFrame, 3_000_000),
		buildOneway(4, "OpAfterMng"))

	// Case 3: 另一会话 s2 的兜底不应受 DrainSession(s1) 影响
	assembler.FeedPeerInfo(1, makeEnv(s2, "10.29.92.80", "10.29.92.80", 45201, 9001, 21, agentproto.EventConnPeerInfo, 1_000_000), fbBytes(300, "s2_client"))
	assembler.drainRecording(s1)

	// drainRecording(s1) 后 s1 兜底应被清理
	for _, w := range assembler.workers {
		for k := range w.peerProcFallbacks {
			if len(k) >= 5 && k[:5] == "8101#" {
				t.Fatalf("expected s1 peerProcFallbacks cleared after drainRecording, found %s", k)
			}
		}
	}

	// s2 兜底仍保留
	assembler.Feed(1, makeEnv(s2, "10.29.92.80", "10.29.92.80", 45201, 9001, 21, agentproto.EventCaptureFrame, 2_000_000),
		buildOneway(5, "OpS2"))
	assembler.Flush()
	time.Sleep(80 * time.Millisecond)

	var s1Records []models.RpcRecord
	if err := db.Where("session_id = ?", s1).Order("seq_no ASC, id ASC").Find(&s1Records).Error; err != nil {
		t.Fatalf("query s1 records: %v", err)
	}
	byOp := make(map[string]models.RpcRecord)
	for _, r := range s1Records {
		if r.Operation != "" {
			byOp[r.Operation] = r
		}
	}
	for _, op := range []string{"OpUnary", "OpOneway", "OpReqOnly"} {
		rec, ok := byOp[op]
		if !ok {
			t.Fatalf("missing record for %s", op)
		}
		var hdr map[string]interface{}
		_ = json.Unmarshal([]byte(rec.HeadersJSON), &hdr)
		meta, _ := hdr["meta"].(map[string]interface{})
		if meta["peer_proc_name"] != "order_client" {
			t.Fatalf("%s peer_proc_name = %v, want order_client", op, meta["peer_proc_name"])
		}
		if pidVal, _ := meta["peer_pid"].(float64); uint32(pidVal) != 200 {
			t.Fatalf("%s peer_pid = %v, want 200", op, meta["peer_pid"])
		}
	}
	recMng := byOp["OpAfterMng"]
	var mngHdr map[string]interface{}
	_ = json.Unmarshal([]byte(recMng.HeadersJSON), &mngHdr)
	mngMeta, _ := mngHdr["meta"].(map[string]interface{})
	if mngMeta["peer_proc_name"] != "MNG_AUTH_NAME" {
		t.Fatalf("expected MNG name to override fallback, got %v", mngMeta["peer_proc_name"])
	}
	if _, hasPID := mngMeta["peer_pid"]; hasPID {
		t.Fatalf("expected peer_pid omitted when resolved from MNG, got %v", mngMeta["peer_pid"])
	}

	// 验证与 callgraph.HydrateRecords 串联后 PeerProcName 正确水合
	hydrated := callgraph.HydrateRecords(db, nil, []models.RpcRecord{byOp["OpUnary"]})
	if len(hydrated) != 1 || hydrated[0].PeerProcName != "order_client" {
		t.Fatalf("HydrateRecords PeerProcName mismatch: %+v", hydrated)
	}

	var s2Records []models.RpcRecord
	if err := db.Where("session_id = ?", s2).Find(&s2Records).Error; err != nil || len(s2Records) != 1 {
		t.Fatalf("expected 1 s2 record, got %d err=%v", len(s2Records), err)
	}
	s2Hydrated := callgraph.HydrateRecords(db, nil, s2Records)
	if s2Hydrated[0].PeerProcName != "s2_client" {
		t.Fatalf("expected s2 fallback preserved, got %q", s2Hydrated[0].PeerProcName)
	}
}
