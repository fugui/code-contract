package handlers_test

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	commonModels "code-common/backend/models"
	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/callgraph"
	"code-contract/internal/server/diff"
	"code-contract/internal/server/recorder"
	"code-contract/internal/server/topology"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"code-contract/pkg/replay"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/datatypes"
)

// buildTestCrosReqFrame 构造请求帧
func buildTestCrosReqFrame(sno uint64, reqType uint8, svc, op string, payload []byte) []byte {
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

// buildTestCrosRspFrame 构造应答帧
func buildTestCrosRspFrame(sno uint64, msgType uint8, msgNo uint16, statusCode uint32, svc, op string, payload []byte) []byte {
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

func buildTestProtoDescriptor(t *testing.T) []byte {
	t.Helper()
	fd := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("order_service.proto"),
		Package: proto.String("order"),
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("CreateOrderReq"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto.String("order_id"),
						Number:   proto.Int32(1),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
						JsonName: proto.String("order_id"),
					},
					{
						Name:     proto.String("amount_cents"),
						Number:   proto.Int32(2),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum(),
						JsonName: proto.String("amount_cents"),
					},
				},
			},
			{
				Name: proto.String("CreateOrderRsp"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto.String("code"),
						Number:   proto.Int32(1),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(),
						JsonName: proto.String("code"),
					},
					{
						Name:     proto.String("message"),
						Number:   proto.Int32(2),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
						JsonName: proto.String("message"),
					},
					{
						Name:     proto.String("order_id"),
						Number:   proto.Int32(3),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
						JsonName: proto.String("order_id"),
					},
				},
			},
		},
	}
	fds := &descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{fd}}
	raw, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("marshal test pb descriptor failed: %v", err)
	}
	return raw
}

func TestSC05_SC07_SC08_EndToEndRecordingAndReplayPipeline(t *testing.T) {
	r, db := setupRouterAndDB(t)

	// 1. 创建基础测试用户
	admin := createTestUserInDB(t, db, "admin_m4", "contract_admin")
	adminToken := generateTestJWT(t, admin)
	_ = adminToken

	alice := createTestUserInDB(t, db, "alice_m4", "operator")
	aliceToken := generateTestJWT(t, alice)

	tree, ver := testutil.SeedDefaultPool(t, db, "SC05")
	pid := tree.Product.ID
	_ = testutil.PublishDefaultVersion(t, db, pid, "")

	// 2. 构造三级架构模型 (Order 与 Stock 模块, ADR-36 PlatformArchElement)
	subsystem := models.PlatformArchElement{
		Identifier:  "COMMERCE",
		NameCn:      "电商交易核心子系统",
		NameEn:      "COMMERCE",
		Type:        models.ArchElemTypeSubsystem,
		ParentID:    &pid,
		Description: "测试子系统",
	}
	if err := db.Create(&subsystem).Error; err != nil {
		t.Fatalf("创建子系统失败: %v", err)
	}

	fnGroup := models.PlatformArchElement{
		Identifier: "ORDER_GRP",
		NameCn:     "订单与履约功能组",
		NameEn:     "ORDER_GRP",
		Type:       models.ArchElemTypeGroup,
		ParentID:   &subsystem.ID,
	}
	if err := db.Create(&fnGroup).Error; err != nil {
		t.Fatalf("创建功能组失败: %v", err)
	}

	modOrder := models.PlatformArchElement{
		Identifier: "Mod_Order",
		NameCn:     "订单处理模块",
		NameEn:     "Mod_Order",
		Type:       models.ArchElemTypeModule,
		ParentID:   &fnGroup.ID,
	}
	if err := db.Create(&modOrder).Error; err != nil {
		t.Fatalf("创建 Mod_Order 失败: %v", err)
	}

	modStock := models.PlatformArchElement{
		Identifier: "Mod_Stock",
		NameCn:     "库存扣减模块",
		NameEn:     "Mod_Stock",
		Type:       models.ArchElemTypeModule,
		ParentID:   &fnGroup.ID,
	}
	if err := db.Create(&modStock).Error; err != nil {
		t.Fatalf("创建 Mod_Stock 失败: %v", err)
	}

	// 接口契约：Mod_Order PROVIDE OrderService, DEPEND StockService
	svcProvide := models.ModuleService{
		ProductID:       pid,
		ModuleElementID: models.UintPtr(modOrder.ID),
		ServiceName:     "OrderService",
	}
	if err := db.Create(&svcProvide).Error; err != nil {
		t.Fatalf("创建 OrderService 契约失败: %v", err)
	}

	depStock := models.ModuleDependency{
		ProductID:         pid,
		ConsumerElementID: modOrder.ID,
		IsExternal:        true,
		ExternalService:   "StockService",
	}
	if err := db.Create(&depStock).Error; err != nil {
		t.Fatalf("创建 StockService 依赖失败: %v", err)
	}

	// 激活 Proto 描述集
	pbBytes := buildTestProtoDescriptor(t)
	schema := models.ProtoSchema{
		ProductID:       pid,
		VersionID:       ver.ID,
		Name:            "order_service",
		Version:         1,
		FileSize:        len(pbBytes),
		DescriptorBytes: pbBytes,
		IsActive:        true,
	}
	if err := db.Create(&schema).Error; err != nil {
		t.Fatalf("创建 ProtoSchema 失败: %v", err)
	}
	opOrder := models.ProtoOperation{
		ProductID:          pid,
		VersionID:          ver.ID,
		SchemaID:           schema.ID,
		ProtoFile:          "order_service.proto",
		ProtoPackage:       "order",
		ProtoService:       "OrderService",
		ServiceName:        "OrderService",
		Operation:          "CreateOrder",
		ReqMessageFullName: "order.CreateOrderReq",
		RspMessageFullName: "order.CreateOrderRsp",
		IsActive:           true,
	}
	if err := db.Create(&opOrder).Error; err != nil {
		t.Fatalf("创建 ProtoOperation 失败: %v", err)
	}

	// 重新载入 Registry
	if dec := handlers.GetGlobalReplayScheduler(); dec != nil {
		_ = dec
	}
	decReg, _ := handlers.GlobalDecoderRegistry, error(nil)
	if decReg != nil {
		_ = decReg.Reload()
	}

	// 3. 构造 Mock Agent 1 (录制源) 与 Mock Agent 2 (重放执行目标)
	var agent1StopCalled atomic.Bool
	agent1Server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/agent/v1/handshake":
			_ = json.NewEncoder(w).Encode(agentproto.HandshakeResp{
				AgentVersion: "1.0", HasEbpfCap: true,
			})
		case r.Method == http.MethodPut && r.URL.Path == "/agent/v1/monitors/sync":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"diagnostics": []interface{}{}})
		case r.Method == http.MethodPost && r.URL.Path == "/agent/v1/monitors/stop":
			agent1StopCalled.Store(true)
			_ = json.NewEncoder(w).Encode(agentproto.StopMonitorResp{CapturedFrames: 2})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer agent1Server.Close()

	var replayExecCallCount atomic.Int32
	var replayResultResp agentproto.ReplayTaskResultResp
	agent2Server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/agent/v1/handshake":
			_ = json.NewEncoder(w).Encode(agentproto.HandshakeResp{
				AgentVersion: "1.0", HasEbpfCap: true,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/agent/v1/replays/execute":
			replayExecCallCount.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "ARMED"})
		case r.Method == http.MethodGet && len(r.URL.Path) > 17 && r.URL.Path[:17] == "/agent/v1/replays":
			_ = json.NewEncoder(w).Encode(replayResultResp)
		case r.Method == http.MethodPost && len(r.URL.Path) > 17 && r.URL.Path[:17] == "/agent/v1/replays":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"cancelled": true})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer agent2Server.Close()

	// 注册 Agent 模型
	now := time.Now()
	agent1 := models.Agent{
		ProductID:       pid,
		Name:            "agent_source_prod",
		Endpoint:        agent1Server.URL,
		Scope:           models.ScopeShared,
		Status:          models.AgentStatusOnline,
		HasEbpfCap:      true,
		LastHeartbeatAt: &now,
	}
	if err := db.Create(&agent1).Error; err != nil {
		t.Fatalf("创建 Agent 1 失败: %v", err)
	}

	agent2 := models.Agent{
		ProductID:       pid,
		Name:            "agent_target_test",
		Endpoint:        agent2Server.URL,
		Scope:           models.ScopeShared,
		Status:          models.AgentStatusOnline,
		HasEbpfCap:      true,
		LastHeartbeatAt: &now,
	}
	if err := db.Create(&agent2).Error; err != nil {
		t.Fatalf("创建 Agent 2 失败: %v", err)
	}

	// 注册架构进程蓝图与挂载实例
	pgrp := models.ArchProcessGroup{ProductID: pid, Code: "PGRP_REC", Name: "录制组"}
	db.Create(&pgrp)
	archOrder := models.ArchProcess{ProductID: pid, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_ORDER", Name: "order_service", DefaultListenPort: 8081}
	archStock := models.ArchProcess{ProductID: pid, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_STOCK", Name: "stock_service", DefaultListenPort: 8082}
	db.Create(&archOrder)
	db.Create(&archStock)

	db.Create(&models.ModuleProcessBinding{ModuleElementID: modOrder.ID, ArchProcessID: archOrder.ID, BindingSource: models.BindingSourceManual})
	db.Create(&models.ModuleProcessBinding{ModuleElementID: modStock.ID, ArchProcessID: archStock.ID, BindingSource: models.BindingSourceManual})

	// proc1 (Order, Agent 1), proc2 (Stock, Agent 1), proc3 (Order, Agent 2)
	proc1 := models.Process{
		AgentID:             agent1.ID,
		ArchProcessID:       archOrder.ID,
		EffectiveListenPort: 8081,
		AdvertiseIP:         "192.168.56.18",
		ProbeDesiredState:   models.ProbeDesiredStateArmed,
		ProbeStatus:         models.ProbeStatusReady,
	}
	if err := db.Create(&proc1).Error; err != nil {
		t.Fatalf("创建 Process 1 失败: %v", err)
	}

	proc2 := models.Process{
		AgentID:             agent1.ID,
		ArchProcessID:       archStock.ID,
		EffectiveListenPort: 8082,
		AdvertiseIP:         "192.168.56.18",
		ProbeDesiredState:   models.ProbeDesiredStateArmed,
		ProbeStatus:         models.ProbeStatusReady,
	}
	if err := db.Create(&proc2).Error; err != nil {
		t.Fatalf("创建 Process 2 失败: %v", err)
	}

	ov18081 := 18081
	proc3 := models.Process{
		AgentID:             agent2.ID,
		ArchProcessID:       archOrder.ID,
		OverrideListenPort:  &ov18081,
		EffectiveListenPort: 18081,
		AdvertiseIP:         "192.168.56.18",
		ProbeDesiredState:   models.ProbeDesiredStateArmed,
		ProbeStatus:         models.ProbeStatusReady,
	}
	if err := db.Create(&proc3).Error; err != nil {
		t.Fatalf("创建 Process 3 失败: %v", err)
	}

	// -------------------------------------------------------------------------
	// 4. SC-05 协同录制与双模微批落盘
	// -------------------------------------------------------------------------
	t.Log("===> Step 1: 启动协同录制会话 (POST /api/recording-sessions)")
	startReqBody := recorder.StartSessionReq{
		Name:             "电商业务全链路协同录制",
		Scope:            models.ScopeShared,
		TargetProcessIDs: []uint64{proc1.ID, proc2.ID},
		MaxFrames:        1000,
		MaxDurationSec:   300,
	}
	startJSON, _ := json.Marshal(startReqBody)

	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/api/recording-sessions", bytes.NewReader(startJSON))
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("启动协同录制期望 201 Created，实际返回 %d: %s", w.Code, w.Body.String())
	}

	var sessionResp models.RecordingSession
	if err := json.Unmarshal(w.Body.Bytes(), &sessionResp); err != nil {
		t.Fatalf("解析录制会话响应失败: %v", err)
	}
	if sessionResp.ID == 0 || sessionResp.Status != models.SessionStatusRecording {
		t.Fatalf("会话状态异常: ID=%d, Status=%s", sessionResp.ID, sessionResp.Status)
	}

	// 断言 ProcessSnapshots 固化质量 (AC-02: 杜绝值拷贝失效导致的空 Code/Name)
	var snapshots []models.ProcessSnapshotItem
	if err := json.Unmarshal(sessionResp.ProcessSnapshots, &snapshots); err != nil {
		t.Fatalf("反序列化 ProcessSnapshots 失败: %v", err)
	}
	if len(snapshots) != 2 {
		t.Fatalf("期望 2 个快照项，实际为: %d", len(snapshots))
	}
	for _, s := range snapshots {
		if s.Code == "" || s.Name == "" {
			t.Fatalf("ProcessSnapshotItem Code/Name 为空: %+v", s)
		}
	}

	// 检查 Agent 1 租约已被占用
	var checkAgent1 models.Agent
	if err := db.First(&checkAgent1, agent1.ID).Error; err != nil {
		t.Fatalf("查询 Agent 1 失败: %v", err)
	}
	if checkAgent1.LeaseType != models.AgentLeaseRecording {
		t.Fatalf("Agent 1 租约期望 RECORDING，实际为: %s", checkAgent1.LeaseType)
	}

	t.Log("===> Step 2: 投递 CROS RPC 往返帧至 ExchangeAssembler")
	assembler := handlers.GetGlobalOrchestrator()
	if assembler == nil {
		t.Fatalf("Orchestrator 未注册")
	}

	// 注入同连接两笔往返事务
	// 事务 1: SNO=1001, UNARY 成功往返
	reqPkt1 := buildTestCrosReqFrame(1001, crosrpc.ReqTypeSync, "OrderService", "CreateOrder", nil)
	rspPkt1 := buildTestCrosRspFrame(1001, crosrpc.MsgTypeRsp, 1, 0, "OrderService", "CreateOrder", nil)

	// 事务 2: SNO=1002, UNARY 成功往返
	reqPkt2 := buildTestCrosReqFrame(1002, crosrpc.ReqTypeSync, "OrderService", "CreateOrder", nil)
	rspPkt2 := buildTestCrosRspFrame(1002, crosrpc.MsgTypeRsp, 1, 0, "OrderService", "CreateOrder", nil)

	// 取得全局 assembler 并 Feed
	glbAssembler := handlers.GetGlobalOrchestrator().Assembler()
	makeEnv := func(dir uint8, payloadLen int) agentproto.EnvelopeHeader {
		return agentproto.EnvelopeHeader{
			Magic:           agentproto.EnvelopeMagic,
			ProtoVer:        1,
			EventType:       agentproto.EventCaptureFrame,
			SessionOrTaskID: sessionResp.ID,
			ProcessID:       proc1.ID,
			CapturedPID:     10001,
			Direction:       dir,
			SrcIPv4:         [4]byte{192, 168, 56, 100},
			DstIPv4:         [4]byte{192, 168, 56, 18},
			SrcPort:         45678,
			DstPort:         8081,
			ConnSeq:         1,
			PayloadLen:      uint32(payloadLen),
			CapturedAtNs:    time.Now().UnixNano(),
		}
	}

	glbAssembler.Feed(agent1.ID, makeEnv(agentproto.DirectionIngress, len(reqPkt1)), reqPkt1)
	glbAssembler.Feed(agent1.ID, makeEnv(agentproto.DirectionIngress, len(rspPkt1)), rspPkt1)
	glbAssembler.Feed(agent1.ID, makeEnv(agentproto.DirectionIngress, len(reqPkt2)), reqPkt2)
	glbAssembler.Feed(agent1.ID, makeEnv(agentproto.DirectionIngress, len(rspPkt2)), rspPkt2)

	// 强制落盘（轮询等待 Worker 完成 DB 解析与刷盘）
	var savedRecords []models.RpcRecord
	saveDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(saveDeadline) {
		glbAssembler.Flush()
		savedRecords = nil
		if err := db.Where("session_id = ?", sessionResp.ID).Order("sno ASC").Find(&savedRecords).Error; err != nil {
			t.Fatalf("查询RPC 记录失败: %v", err)
		}
		if len(savedRecords) >= 2 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if len(savedRecords) < 2 {
		t.Fatalf("期望至少落盘 2 条往返记录，实际落盘 %d", len(savedRecords))
	}
	rec1 := savedRecords[0]
	rec2 := savedRecords[1]
	if rec1.ExchangeType != "UNARY" || !rec1.IsReplayable || len(rec1.RawReqPacket) == 0 || len(rec1.RawRspPacket) == 0 {
		t.Fatalf("往返记录 1 字段不符合预期: type=%s, replayable=%v, rawReqLen=%d, rawRspLen=%d",
			rec1.ExchangeType, rec1.IsReplayable, len(rec1.RawReqPacket), len(rec1.RawRspPacket))
	}

	t.Log("===> Step 3: 分页查询RPC 记录检索列表 (GET /api/rpc-records)")
	w = httptest.NewRecorder()
	req, _ = http.NewRequest(http.MethodGet, fmt.Sprintf("/api/rpc-records?session_id=%d", sessionResp.ID), nil)
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("查询RPC 记录列表期望 200 OK，实际返回 %d: %s", w.Code, w.Body.String())
	}

	t.Log("===> Step 4: 查询单条报文四段解剖 DTO (GET /api/rpc-records/:id/anatomy)")
	w = httptest.NewRecorder()
	req, _ = http.NewRequest(http.MethodGet, fmt.Sprintf("/api/rpc-records/%d/anatomy", rec1.ID), nil)
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("查询报文解剖期望 200 OK，实际返回 %d: %s", w.Code, w.Body.String())
	}
	var anatomyResp recorder.PacketAnatomyDrawerDTO
	if err := json.Unmarshal(w.Body.Bytes(), &anatomyResp); err != nil {
		t.Fatalf("解析报文解剖响应失败: %v", err)
	}
	if anatomyResp.ReqSide == nil || anatomyResp.RspSide == nil {
		t.Fatalf("报文解剖未返回完整的 reqSide 或 rspSide")
	}

	t.Log("===> Step 5: 停止录制会话并触发离线架构归属与租约释放 (POST /api/recording-sessions/:id/stop)")
	w = httptest.NewRecorder()
	req, _ = http.NewRequest(http.MethodPost, fmt.Sprintf("/api/recording-sessions/%d/stop", sessionResp.ID), nil)
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("停止录制会话期望 200 OK，实际返回 %d: %s", w.Code, w.Body.String())
	}

	// 确认 Agent 1 租约已释放
	if err := db.First(&checkAgent1, agent1.ID).Error; err != nil {
		t.Fatalf("查询 Agent 1 失败: %v", err)
	}
	if checkAgent1.LeaseType != "" {
		t.Fatalf("停止会话后 Agent 1 租约期望释放为空，实际为: %s", checkAgent1.LeaseType)
	}

	t.Log("===> Step 6: 验证架构一致性比对报告 (GET /api/recording-sessions/:id/consistency-report)")
	w = httptest.NewRecorder()
	req, _ = http.NewRequest(http.MethodGet, fmt.Sprintf("/api/recording-sessions/%d/consistency-report?refresh=true", sessionResp.ID), nil)
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("生成一致性报告期望 200 OK，实际返回 %d: %s", w.Code, w.Body.String())
	}

	// -------------------------------------------------------------------------
	// 5. SC-07 跨 Agent 同构离线重放与自愈验证 (PASS)
	// -------------------------------------------------------------------------
	t.Log("===> Step 7: 跨 Agent 创建同构重放任务 (POST /api/replay-tasks) -> PASS")
	replayResultResp = agentproto.ReplayTaskResultResp{
		TaskID:         1,
		Status:         models.ReplayResultPass,
		TotalRequests:  1,
		PassedRequests: 1,
		MockHitCount:   1,
		MockMissCount:  0,
		Details: fmt.Sprintf(`[{"record_id": %d, "status": "PASS", "actual_rsp_hex": "%s"}]`,
			rec1.ID, hex.EncodeToString(rec1.RawRspPacket)),
	}

	createReplayReq := diff.CreateReplayTaskReq{
		Name:              "跨Agent同构重放-基线测试",
		SessionID:         sessionResp.ID,
		SourceProcessID:   proc1.ID,
		TargetProcessID:   proc3.ID,
		SelectedRecordIDs: []uint64{rec1.ID},
		TimeoutMs:         5000,
	}
	replayJSON, _ := json.Marshal(createReplayReq)

	w = httptest.NewRecorder()
	req, _ = http.NewRequest(http.MethodPost, "/api/replay-tasks", bytes.NewReader(replayJSON))
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建重放任务期望 201 Created，实际返回 %d: %s", w.Code, w.Body.String())
	}

	var replayTaskResp models.ReplayTask
	if err := json.Unmarshal(w.Body.Bytes(), &replayTaskResp); err != nil {
		t.Fatalf("解析重放任务响应失败: %v", err)
	}

	// 调度器写入 COMPLETED 后才在退出时释放租约，两步均完成后才能发起下一次重放。
	var finalTask models.ReplayTask
	var checkAgent2 models.Agent
	for attempt := 0; attempt < 20; attempt++ {
		time.Sleep(100 * time.Millisecond)
		if err := db.First(&finalTask, replayTaskResp.ID).Error; err != nil {
			t.Fatalf("查询重放任务失败: %v", err)
		}
		if finalTask.LifecycleState != "COMPLETED" {
			continue
		}
		if err := db.First(&checkAgent2, agent2.ID).Error; err != nil {
			t.Fatalf("查询 Agent 2 失败: %v", err)
		}
		if checkAgent2.LeaseType == "" {
			break
		}
	}
	if finalTask.LifecycleState != "COMPLETED" || finalTask.ResultStatus != models.ReplayResultPass {
		t.Fatalf("重放任务状态不符合预期: state=%s, result=%s", finalTask.LifecycleState, finalTask.ResultStatus)
	}

	if checkAgent2.LeaseType != "" {
		t.Fatalf("重放结束后 Agent 2 租约期望释放为空，实际为: %s", checkAgent2.LeaseType)
	}

	// -------------------------------------------------------------------------
	// 6. SC-08 突变 Diff 与 MockMiss 检出与状态全序聚合
	// -------------------------------------------------------------------------
	t.Log("===> Step 8: 创建包含突变应答与 MockMiss 的重放任务并验证全序聚合")
	// 构造一笔突变报文 (篡改状态码为 5001)
	mutatedRsp := buildTestCrosRspFrame(1001, crosrpc.MsgTypeRsp, 1, 5001, "OrderService", "CreateOrder", nil)

	replayResultResp = agentproto.ReplayTaskResultResp{
		TaskID:         2,
		Status:         models.ReplayResultMockMiss,
		TotalRequests:  2,
		PassedRequests: 0,
		MockHitCount:   0,
		MockMissCount:  1,
		Details: fmt.Sprintf(`[
			{"record_id": %d, "status": "FAILED", "actual_rsp_hex": "%s"},
			{"record_id": %d, "status": "MOCK_MISS"}
		]`, rec1.ID, hex.EncodeToString(mutatedRsp), rec2.ID),
	}

	createTask2Req := diff.CreateReplayTaskReq{
		Name:              "注入突变与MockMiss测试",
		SessionID:         sessionResp.ID,
		SourceProcessID:   proc1.ID,
		TargetProcessID:   proc3.ID,
		SelectedRecordIDs: []uint64{rec1.ID, rec2.ID},
		TimeoutMs:         5000,
	}
	task2JSON, _ := json.Marshal(createTask2Req)

	w = httptest.NewRecorder()
	req, _ = http.NewRequest(http.MethodPost, "/api/replay-tasks", bytes.NewReader(task2JSON))
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建任务 2 期望 201 Created，实际返回 %d: %s", w.Code, w.Body.String())
	}

	var task2 models.ReplayTask
	_ = json.Unmarshal(w.Body.Bytes(), &task2)

	// 等待完成
	for attempt := 0; attempt < 20; attempt++ {
		time.Sleep(100 * time.Millisecond)
		if err := db.First(&task2, task2.ID).Error; err == nil {
			if task2.LifecycleState == "COMPLETED" {
				break
			}
		}
	}

	// 状态全序聚合断言: ERROR > TIMEOUT > MOCK_MISS > FAILED > PASS
	// 包含 FAILED 与 MOCK_MISS，最终聚合状态必须为 MOCK_MISS
	if task2.ResultStatus != models.ReplayResultMockMiss {
		t.Fatalf("全序聚合期望 MOCK_MISS，实际为: %s", task2.ResultStatus)
	}

	t.Log("===> Step 9: 按 result_status=MOCK_MISS 分页检索重放明细条目")
	w = httptest.NewRecorder()
	req, _ = http.NewRequest(http.MethodGet, fmt.Sprintf("/api/replay-tasks/%d/items?result_status=MOCK_MISS", task2.ID), nil)
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("筛选 MOCK_MISS 条目期望 200 OK，实际返回 %d: %s", w.Code, w.Body.String())
	}
	var itemsResp struct {
		Items []models.ReplayItem `json:"items"`
		Total int64               `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &itemsResp); err != nil {
		t.Fatalf("解析明细条目失败: %v", err)
	}
	if itemsResp.Total != 1 || len(itemsResp.Items) != 1 || itemsResp.Items[0].ResultStatus != "MOCK_MISS" {
		t.Fatalf("MOCK_MISS 筛选结果不符合预期: total=%d, items=%+v", itemsResp.Total, itemsResp.Items)
	}

	t.Log("===> Step 10: 测试重放条目四段解剖明细 (GET /api/replay-tasks/:id/items/:itemId)")
	failedItem := itemsResp.Items[0]
	w = httptest.NewRecorder()
	req, _ = http.NewRequest(http.MethodGet, fmt.Sprintf("/api/replay-tasks/%d/items/%d", task2.ID, failedItem.ID), nil)
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("获取重放条目解剖明细期望 200 OK，实际返回 %d: %s", w.Code, w.Body.String())
	}

	t.Log("===> Step 11: 测试离线重算双层 Diff (POST /api/replay-tasks/:id/rediff)")
	rediffReqBody := []byte(`{"extra_ignore_paths":["error_code"]}`)
	w = httptest.NewRecorder()
	req, _ = http.NewRequest(http.MethodPost, fmt.Sprintf("/api/replay-tasks/%d/rediff", task2.ID), bytes.NewReader(rediffReqBody))
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("离线重算 Diff 期望 200 OK，实际返回 %d: %s", w.Code, w.Body.String())
	}

	// -------------------------------------------------------------------------
	// 7. 审计日志完整性门禁断言
	// -------------------------------------------------------------------------
	t.Log("===> Step 12: 验证操作审计日志落盘")
	// 等待审计日志异步刷盘
	time.Sleep(100 * time.Millisecond)

	var auditLogs []commonModels.SysAuditLog
	if err := db.Where("module = ?", "contract").Find(&auditLogs).Error; err != nil {
		t.Fatalf("查询审计日志失败: %v", err)
	}

	actionsMap := make(map[string]bool)
	for _, l := range auditLogs {
		actionsMap[l.Action] = true
	}

	expectedActions := []string{"start_session", "stop_session", "execute_replay"}
	for _, act := range expectedActions {
		if !actionsMap[act] {
			t.Errorf("缺少预期的审计操作日志: %s (实际记录: %+v)", act, actionsMap)
		}
	}
	t.Logf("审计日志验证通过，共记录 %d 条审计事件", len(auditLogs))
}

func TestListRpcRecords_HasErrorFilter(t *testing.T) {
	r, db := setupRouterAndDB(t)

	admin := createTestUserInDB(t, db, "admin_m8_p1", "contract_admin")
	adminToken := generateTestJWT(t, admin)

	session := models.RecordingSession{
		SessionNo:        fmt.Sprintf("REC-%d", time.Now().UnixNano()),
		Name:             "M8-P1-Filter-Session",
		Scope:            models.ScopeShared,
		OwnerID:          admin.ID,
		Status:           models.SessionStatusCompleted,
		TargetProcessIDs: datatypes.JSON([]byte("[]")),
	}
	if err := db.Create(&session).Error; err != nil {
		t.Fatalf("创建测试会话失败: %v", err)
	}

	now := time.Now()
	// ① UNARY + status_code=0
	rec1 := models.RpcRecord{
		SessionID:       session.ID,
		SeqNo:           1,
		CreatedAt:       now,
		AgentID:         1,
		ProcessID:       1,
		CapturedPID:     1001,
		ConnKey:         "127.0.0.1:1001->127.0.0.1:2001",
		Direction:       models.RpcDirIngress,
		ExchangeType:    models.ExchangeUnary,
		SrcAddr:         "127.0.0.1:1001",
		DstAddr:         "127.0.0.1:2001",
		ReqCapturedAtNs: now.UnixNano(),
		ServiceName:     "order.OrderService",
		Operation:       "CreateOrder",
		StatusCode:      models.U64Numeric(0),
		SNO:             models.U64Numeric(101),
	}
	// ② UNARY + status_code=5001
	rec2 := models.RpcRecord{
		SessionID:       session.ID,
		SeqNo:           2,
		CreatedAt:       now,
		AgentID:         1,
		ProcessID:       1,
		CapturedPID:     1001,
		ConnKey:         "127.0.0.1:1002->127.0.0.1:2002",
		Direction:       models.RpcDirIngress,
		ExchangeType:    models.ExchangeUnary,
		SrcAddr:         "127.0.0.1:1002",
		DstAddr:         "127.0.0.1:2002",
		ReqCapturedAtNs: now.UnixNano(),
		ServiceName:     "order.OrderService",
		Operation:       "CreateOrder",
		StatusCode:      models.U64Numeric(5001),
		SNO:             models.U64Numeric(102),
	}
	// ③ REQ_ONLY + status_code=0
	rec3 := models.RpcRecord{
		SessionID:       session.ID,
		SeqNo:           3,
		CreatedAt:       now,
		AgentID:         1,
		ProcessID:       1,
		CapturedPID:     1001,
		ConnKey:         "127.0.0.1:1003->127.0.0.1:2003",
		Direction:       models.RpcDirIngress,
		ExchangeType:    models.ExchangeReqOnly,
		SrcAddr:         "127.0.0.1:1003",
		DstAddr:         "127.0.0.1:2003",
		ReqCapturedAtNs: now.UnixNano(),
		ServiceName:     "order.OrderService",
		Operation:       "CreateOrder",
		StatusCode:      models.U64Numeric(0),
		SNO:             models.U64Numeric(103),
	}

	if err := db.Create(&rec1).Error; err != nil {
		t.Fatalf("插入 rec1 失败: %v", err)
	}
	if err := db.Create(&rec2).Error; err != nil {
		t.Fatalf("插入 rec2 失败: %v", err)
	}
	if err := db.Create(&rec3).Error; err != nil {
		t.Fatalf("插入 rec3 失败: %v", err)
	}

	type listResp struct {
		Items []callgraph.RpcRecordSummary `json:"items"`
		Total int64                        `json:"total"`
	}

	// 1. 请求 ?session_id=S&has_error=true 精确返回记录 ② 与 ③（共 2 条）
	{
		w := httptest.NewRecorder()
		req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("/api/rpc-records?session_id=%d&has_error=true", session.ID), nil)
		req.Header.Set("Authorization", "Bearer "+adminToken)
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("has_error=true 请求期望 200 OK，实际返回 %d: %s", w.Code, w.Body.String())
		}
		var resp listResp
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("解析响应失败: %v", err)
		}
		if resp.Total != 2 || len(resp.Items) != 2 {
			t.Fatalf("has_error=true 期望返回 2 条记录，实际 total=%d, len=%d", resp.Total, len(resp.Items))
		}
		sno0, _ := strconv.ParseUint(resp.Items[0].SNO, 10, 64)
		sno1, _ := strconv.ParseUint(resp.Items[1].SNO, 10, 64)
		snoSet := map[uint64]bool{
			sno0: true,
			sno1: true,
		}
		if !snoSet[102] || !snoSet[103] {
			t.Fatalf("has_error=true 期望返回 SNO 102 与 103，实际返回: %+v", resp.Items)
		}
	}

	// 2. 请求 ?session_id=S&has_error=false 仅返回记录 ①（1 条）
	{
		w := httptest.NewRecorder()
		req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("/api/rpc-records?session_id=%d&has_error=false", session.ID), nil)
		req.Header.Set("Authorization", "Bearer "+adminToken)
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("has_error=false 请求期望 200 OK，实际返回 %d: %s", w.Code, w.Body.String())
		}
		var resp listResp
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("解析响应失败: %v", err)
		}
		if resp.Total != 1 || len(resp.Items) != 1 {
			t.Fatalf("has_error=false 期望返回 1 条记录，实际 total=%d, len=%d", resp.Total, len(resp.Items))
		}
		sno0, _ := strconv.ParseUint(resp.Items[0].SNO, 10, 64)
		if sno0 != 101 {
			t.Fatalf("has_error=false 期望返回 SNO 101，实际返回: %+v", resp.Items[0])
		}
	}

	// 3. 非法参数 ?has_error=abc 返回 400 Bad Request 且不泄露 SQL 细节
	{
		w := httptest.NewRecorder()
		req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("/api/rpc-records?session_id=%d&has_error=abc", session.ID), nil)
		req.Header.Set("Authorization", "Bearer "+adminToken)
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("has_error=abc 请求期望 400 Bad Request，实际返回 %d: %s", w.Code, w.Body.String())
		}
		if bytes.Contains(bytes.ToLower(w.Body.Bytes()), []byte("sql")) || bytes.Contains(bytes.ToLower(w.Body.Bytes()), []byte("select")) {
			t.Fatalf("400 响应中不应泄露 SQL 细节: %s", w.Body.String())
		}
	}
}

// TestSingleProcessZeroTopology_BidirectionalCapture_StopRelease_AndZeroLeakReplay 校验单进程零拓扑双录、停录路由与历史EGRESS并集重放 (M12-P2, ADR-11)
func TestSingleProcessZeroTopology_BidirectionalCapture_StopRelease_AndZeroLeakReplay(t *testing.T) {
	r, db := setupRouterAndDB(t)

	adminUser := createTestUserInDB(t, db, "admin_m12_replay", config.AdminRole)
	adminToken := generateTestJWT(t, adminUser)

	tree, _ := testutil.SeedDefaultPool(t, db, "M12_ZERO")
	pid := tree.Product.ID
	_ = testutil.PublishDefaultVersion(t, db, pid, "")
	if _, _, _, err := compileTestProtoSchemaForProduct(t, db, pid, "m12_zero_order", models.ProtoCategoryBusiness, "v1", map[string]string{
		"order.proto": `syntax = "proto3"; package order; message PlaceOrderReq {} message PlaceOrderRsp {} service OrderService { rpc PlaceOrder (PlaceOrderReq) returns (PlaceOrderRsp); }`,
	}, true, false, ""); err != nil {
		t.Fatalf("compileTestProtoSchemaForProduct failed: %v", err)
	}

	var (
		agentStopHit       atomic.Bool
		agentStopSessionID atomic.Uint64
		mockDownstreams    []agentproto.DownstreamEndpoint
		replayExecuted     atomic.Bool
		replayRecordID     atomic.Uint64
	)

	// Mock Agent 服务端
	mockAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		path := req.URL.Path
		switch {
		case strings.HasPrefix(path, "/agent/v1/monitors/") && strings.HasSuffix(path, "/stop"):
			agentStopHit.Store(true)
			// 提取 sessionId
			parts := strings.Split(strings.Trim(path, "/"), "/")
			if len(parts) >= 4 {
				if sID, err := strconv.ParseUint(parts[3], 10, 64); err == nil {
					agentStopSessionID.Store(sID)
				}
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(agentproto.StopMonitorResp{})
		case strings.HasPrefix(path, "/agent/v1/monitors/sync"):
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "ARMED"})
		case strings.HasPrefix(path, "/agent/v1/replays/execute"):
			var execReq agentproto.ExecuteReplayReq
			_ = json.NewDecoder(req.Body).Decode(&execReq)
			mockDownstreams = execReq.ProcessSpec.Downstreams
			if len(execReq.IngressItems) > 0 {
				replayRecordID.Store(execReq.IngressItems[0].RecordID)
			}
			replayExecuted.Store(true)
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "ARMED"})
		case strings.HasPrefix(path, "/agent/v1/replays/") && strings.HasSuffix(path, "/result"):
			recID := replayRecordID.Load()
			ingRsp := buildTestCrosRspFrame(2001, crosrpc.MsgTypeRsp, 1, 0, "OrderService", "PlaceOrder", nil)
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{
				Status:         "PASS",
				TotalRequests:  1,
				PassedRequests: 1,
				MockHitCount:   1,
				Items: []agentproto.ReplayItemDetail{
					{
						RecordID:     recID,
						SeqNo:        1,
						Status:       "PASS",
						ActualRspHex: hex.EncodeToString(ingRsp),
						LatencyUs:    120,
					},
				},
			})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer mockAgent.Close()

	// 1. 创建固定 Agent ID = 7
	agent7 := &models.Agent{
		ID:             7,
		ProductID:      pid,
		Name:           "agent_zero_topology_7",
		Endpoint:       mockAgent.URL,
		Scope:          models.ScopeShared,
		Status:         models.AgentStatusOnline,
		CreatedBy:      adminUser.ID,
		UpdatedBy:      adminUser.ID,
		MountsRevision: 0,
	}
	if err := db.Create(agent7).Error; err != nil {
		t.Fatalf("创建 Agent 7 失败: %v", err)
	}

	// 2. 挂载单进程 sut-order (端口 9001, 无 ModuleDependency, 无 extra_downstreams)
	grp := &models.ArchProcessGroup{
		ProductID: pid,
		Code:      "sut_group",
		Name:      "SUT进程组",
		CreatedBy: adminUser.ID,
		UpdatedBy: adminUser.ID,
	}
	if err := db.Create(grp).Error; err != nil {
		t.Fatalf("创建 ArchProcessGroup 失败: %v", err)
	}

	archProc := &models.ArchProcess{
		ProductID:         pid,
		GroupID:           models.Uint64Ptr(grp.ID),
		Code:              "sut_order",
		Name:              "订单服务SUT",
		DefaultListenPort: 9001,
		DefaultCmdPattern: "./bin/sut-order",
		CreatedBy:         adminUser.ID,
		UpdatedBy:         adminUser.ID,
	}
	if err := db.Create(archProc).Error; err != nil {
		t.Fatalf("创建 ArchProcess 失败: %v", err)
	}

	procSUT := &models.Process{
		AgentID:             agent7.ID,
		ArchProcessID:       archProc.ID,
		EffectiveListenPort: 9001,
		ProbeDesiredState:   models.ProbeDesiredStateArmed,
		ProbeStatus:         models.ProbeStatusReady,
		CreatedBy:           adminUser.ID,
		UpdatedBy:           adminUser.ID,
	}
	if err := db.Create(procSUT).Error; err != nil {
		t.Fatalf("创建 Process SUT 失败: %v", err)
	}

	// 3. 发起录制会话
	startReq := recorder.StartSessionReq{
		Name:             "M12单进程双录测试",
		Scope:            models.ScopeShared,
		TargetProcessIDs: []uint64{procSUT.ID},
		MaxDurationSec:   300,
	}
	body, _ := json.Marshal(startReq)
	req := httptest.NewRequest(http.MethodPost, "/api/recording-sessions", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminToken)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("发起录制期望 201，实际: %d %s", w.Code, w.Body.String())
	}
	var sessionResp models.RecordingSession
	_ = json.Unmarshal(w.Body.Bytes(), &sessionResp)

	// 4. 模拟外部入站调用 (INGRESS: 外部 -> sut-order:9001) 与出站调用 (EGRESS: sut-order:9001 -> downstream:9002)
	ingReq := buildTestCrosReqFrame(2001, crosrpc.ReqTypeSync, "OrderService", "PlaceOrder", nil)
	ingRsp := buildTestCrosRspFrame(2001, crosrpc.MsgTypeRsp, 1, 0, "OrderService", "PlaceOrder", nil)

	egReq := buildTestCrosReqFrame(3001, crosrpc.ReqTypeSync, "DownstreamPayment", "Charge", nil)
	egRsp := buildTestCrosRspFrame(3001, crosrpc.MsgTypeRsp, 1, 0, "DownstreamPayment", "Charge", nil)

	glbAssembler := handlers.GetGlobalOrchestrator().Assembler()

	// Ingress envelope (Src=192.168.1.50:51234, Dst=127.0.0.1:9001, Direction=1)
	ingEnv := func(sno uint64, pLen int) agentproto.EnvelopeHeader {
		var h agentproto.EnvelopeHeader
		h.Magic = agentproto.EnvelopeMagic
		h.ProtoVer = 1
		h.EventType = agentproto.EventCaptureFrame
		h.SessionOrTaskID = sessionResp.ID
		h.ProcessID = procSUT.ID
		h.CapturedPID = 8888
		h.Direction = agentproto.DirectionIngress
		h.SetSrcIP(net.IPv4(192, 168, 1, 50))
		h.SetDstIP(net.IPv4(127, 0, 0, 1))
		h.SrcPort = 51234
		h.DstPort = 9001
		h.ConnSeq = 10
		h.PayloadLen = uint32(pLen)
		h.CapturedAtNs = time.Now().UnixNano()
		return h
	}

	// Egress envelope (Src=127.0.0.1:41234, Dst=127.0.0.1:9002, Direction=2)
	egEnv := func(sno uint64, pLen int) agentproto.EnvelopeHeader {
		var h agentproto.EnvelopeHeader
		h.Magic = agentproto.EnvelopeMagic
		h.ProtoVer = 1
		h.EventType = agentproto.EventCaptureFrame
		h.SessionOrTaskID = sessionResp.ID
		h.ProcessID = procSUT.ID
		h.CapturedPID = 8888
		h.Direction = agentproto.DirectionEgress
		h.SetSrcIP(net.IPv4(127, 0, 0, 1))
		h.SetDstIP(net.IPv4(127, 0, 0, 1))
		h.SrcPort = 41234
		h.DstPort = 9002
		h.ConnSeq = 20
		h.PayloadLen = uint32(pLen)
		h.CapturedAtNs = time.Now().UnixNano()
		return h
	}

	glbAssembler.Feed(agent7.ID, ingEnv(2001, len(ingReq)), ingReq)
	glbAssembler.Feed(agent7.ID, ingEnv(2001, len(ingRsp)), ingRsp)
	glbAssembler.Feed(agent7.ID, egEnv(3001, len(egReq)), egReq)
	glbAssembler.Feed(agent7.ID, egEnv(3001, len(egRsp)), egRsp)

	// 等待异步 Worker 完成 ResolveDestination 并同步刷盘（-race 下 DB 查询可能超过 150ms）
	var records []models.RpcRecord
	flushDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(flushDeadline) {
		glbAssembler.Flush()
		records = nil
		if err := db.Where("session_id = ?", sessionResp.ID).Order("id ASC").Find(&records).Error; err != nil {
			t.Fatalf("查询RPC 记录失败: %v", err)
		}
		if len(records) == 2 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if len(records) != 2 {
		t.Fatalf("预期落盘 2 条往返记录 (INGRESS+EGRESS)，实际: %d", len(records))
	}

	var hasIngress, hasEgress bool
	var ingRecordID uint64
	for _, rec := range records {
		if rec.AgentID != 7 {
			t.Errorf("记录 AgentID 期望为 7 (真实 AgentID)，实际: %d", rec.AgentID)
		}
		if rec.Direction == models.RpcDirIngress {
			hasIngress = true
			ingRecordID = rec.ID
		}
		if rec.Direction == models.RpcDirEgress {
			hasEgress = true
			if rec.DstAddr != "127.0.0.1:9002" {
				t.Errorf("EGRESS 记录 DstAddr 期望 '127.0.0.1:9002'，实际: '%s'", rec.DstAddr)
			}
		}
	}
	if !hasIngress || !hasEgress {
		t.Fatalf("双录失败：hasIngress=%v, hasEgress=%v", hasIngress, hasEgress)
	}

	// 6. 停录：POST /api/recording-sessions/:id/stop
	req = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/recording-sessions/%d/stop", sessionResp.ID), nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("停录请求期望 200，实际: %d %s", w.Code, w.Body.String())
	}

	// 断言 Agent 收到停录且 SessionID 一致
	if !agentStopHit.Load() {
		t.Errorf("预期向 Agent 发送 /stop 请求，实际未收到")
	}
	if agentStopSessionID.Load() != sessionResp.ID {
		t.Errorf("停录路由 SessionID 期望 %d，实际: %d", sessionResp.ID, agentStopSessionID.Load())
	}

	// 断言 Agent 租约恢复 IDLE
	var chkAgent models.Agent
	_ = db.First(&chkAgent, agent7.ID)
	if chkAgent.LeaseType != "" {
		t.Errorf("Agent 租约期望释放为空 (IDLE)，实际为: '%s'", chkAgent.LeaseType)
	}

	// 7. 发起重放：对单进程批次发起离线重放
	replayReq := diff.CreateReplayTaskReq{
		Name:              "M12单进程重放",
		SessionID:         sessionResp.ID,
		SourceProcessID:   procSUT.ID,
		TargetProcessID:   procSUT.ID,
		SelectedRecordIDs: []uint64{ingRecordID},
		TimeoutMs:         3000,
	}
	replayBody, _ := json.Marshal(replayReq)
	req = httptest.NewRequest(http.MethodPost, "/api/replay-tasks", bytes.NewReader(replayBody))
	req.Header.Set("Authorization", "Bearer "+adminToken)
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK && w.Code != http.StatusCreated {
		t.Fatalf("发起重放期望 200/201，实际: %d %s", w.Code, w.Body.String())
	}

	// 等待重放调度完成
	time.Sleep(500 * time.Millisecond)

	// 断言重放已下发，且 Downstreams 自动合并了历史 EGRESS 的 127.0.0.1:9002！
	if !replayExecuted.Load() {
		t.Fatalf("重放任务未被执行")
	}

	foundHistoryEP := false
	for _, ep := range mockDownstreams {
		if ep.Port == 9002 {
			foundHistoryEP = true
			break
		}
	}
	if !foundHistoryEP {
		t.Errorf("重放 ProcessSpec.Downstreams 未自动纳入历史 EGRESS 端口 9002: %+v", mockDownstreams)
	}
}

func TestSC12_MultiImplContractDispatchVerifyAndIsolatedMockReplay(t *testing.T) {
	r, db := setupRouterAndDB(t)

	admin := createTestUserInDB(t, db, "admin_sc12", "contract_admin")
	adminToken := generateTestJWT(t, admin)

	// 1. 搭建三级架构：子系统 + 功能组 (ADR-36 PlatformArchElement)
	subsys := models.PlatformArchElement{Identifier: "PAY_SYS", NameCn: "支付子系统", NameEn: "PAY_SYS", Type: models.ArchElemTypeSubsystem}
	if err := db.Create(&subsys).Error; err != nil {
		t.Fatalf("创建子系统失败: %v", err)
	}
	grp := models.PlatformArchElement{Identifier: "PAY_CORE", NameCn: "支付中枢", NameEn: "PAY_CORE", Type: models.ArchElemTypeGroup, ParentID: &subsys.ID}
	if err := db.Create(&grp).Error; err != nil {
		t.Fatalf("创建功能组失败: %v", err)
	}

	// 2. 接口契约库模块 A (CONTRACT_LIB)
	modA := models.PlatformArchElement{
		Identifier: "LIB_ORDER_CONTRACT",
		NameCn:     "订单接口契约库",
		NameEn:     "LIB_ORDER_CONTRACT",
		Type:       models.ArchElemTypeModule,
		ParentID:   &grp.ID,
	}
	if err := db.Create(&modA).Error; err != nil {
		t.Fatalf("创建模块 A 失败: %v", err)
	}
	if err := db.Create(&models.ArchProfile{
		ArchElementID:    modA.ID,
		ElementType:      models.ArchElemTypeModule,
		ModuleKind:       models.ModuleKindContractLib,
		Status:           models.ArchProfileStatusActive,
		CachedIdentifier: modA.Identifier,
		CachedName:       modA.NameCn,
		CachedParentID:   modA.ParentID,
	}).Error; err != nil {
		t.Fatalf("创建模块 A Profile 失败: %v", err)
	}

	// 登记多实现服务契约 OrderProcessor (MULTI_IMPL)
	contract := models.ServiceContract{
		ServiceName:      "dophi.order.v1.OrderProcessor",
		DefinerElementID: modA.ID,
		ProvideMode:      models.ContractProvideModeMultiImpl,
		ImplKeyLabel:     "order_type",
		Description:      "多实现订单处理器通用契约",
	}
	if err := db.Create(&contract).Error; err != nil {
		t.Fatalf("创建服务契约失败: %v", err)
	}

	// 3. 创建标准架构物理进程与物理进程：ProcB, ProcC, ProcD, ProcX
	agent := models.Agent{
		Name:      "test-agent-sc12",
		Endpoint:  "127.0.0.1:9091",
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOnline,
		LeaseType: "",
	}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("创建 Agent 失败: %v", err)
	}

	archGroup := models.ArchProcessGroup{Code: "CORE_PROC_GRP", Name: "核心服务进程组"}
	if err := db.Create(&archGroup).Error; err != nil {
		t.Fatalf("创建进程组失败: %v", err)
	}

	archProcB := models.ArchProcess{GroupID: models.Uint64Ptr(archGroup.ID), Code: "PROC_B", Name: "proc_b", DefaultListenPort: 9002}
	archProcC := models.ArchProcess{GroupID: models.Uint64Ptr(archGroup.ID), Code: "PROC_C", Name: "proc_c", DefaultListenPort: 9003}
	archProcD := models.ArchProcess{GroupID: models.Uint64Ptr(archGroup.ID), Code: "PROC_D", Name: "proc_d", DefaultListenPort: 9004}
	archProcX := models.ArchProcess{GroupID: models.Uint64Ptr(archGroup.ID), Code: "PROC_X", Name: "proc_x", DefaultListenPort: 9001}
	db.Create(&archProcB)
	db.Create(&archProcC)
	db.Create(&archProcD)
	db.Create(&archProcX)

	procB := models.Process{AgentID: agent.ID, ArchProcessID: archProcB.ID, EffectiveListenPort: 9002}
	procC := models.Process{AgentID: agent.ID, ArchProcessID: archProcC.ID, EffectiveListenPort: 9003}
	procD := models.Process{AgentID: agent.ID, ArchProcessID: archProcD.ID, EffectiveListenPort: 9004}
	procX := models.Process{AgentID: agent.ID, ArchProcessID: archProcX.ID, EffectiveListenPort: 9001}
	db.Create(&procB)
	db.Create(&procC)
	db.Create(&procD)
	db.Create(&procX)

	// 4. 实现模块 B, C, D 与调度模块 X
	modB := models.PlatformArchElement{Identifier: "MOD_B", NameCn: "模块B", NameEn: "MOD_B", Type: models.ArchElemTypeModule, ParentID: &grp.ID}
	modC := models.PlatformArchElement{Identifier: "MOD_C", NameCn: "模块C", NameEn: "MOD_C", Type: models.ArchElemTypeModule, ParentID: &grp.ID}
	modD := models.PlatformArchElement{Identifier: "MOD_D", NameCn: "模块D", NameEn: "MOD_D", Type: models.ArchElemTypeModule, ParentID: &grp.ID}
	modX := models.PlatformArchElement{Identifier: "MOD_X", NameCn: "调度模块X", NameEn: "MOD_X", Type: models.ArchElemTypeModule, ParentID: &grp.ID}
	db.Create(&modB)
	db.Create(&modC)
	db.Create(&modD)
	db.Create(&modX)
	db.Create(&models.ModuleProcessBinding{ModuleElementID: modB.ID, ArchProcessID: archProcB.ID, BindingSource: models.BindingSourceManual})
	db.Create(&models.ModuleProcessBinding{ModuleElementID: modC.ID, ArchProcessID: archProcC.ID, BindingSource: models.BindingSourceManual})
	db.Create(&models.ModuleProcessBinding{ModuleElementID: modD.ID, ArchProcessID: archProcD.ID, BindingSource: models.BindingSourceManual})
	db.Create(&models.ModuleProcessBinding{ModuleElementID: modX.ID, ArchProcessID: archProcX.ID, BindingSource: models.BindingSourceManual})

	// B, C, D 声明 PROVIDE 实现同一契约，分支各不相同
	svcB := models.ModuleService{ModuleElementID: models.UintPtr(modB.ID), ServiceName: contract.ServiceName, ContractID: &contract.ID, ImplKey: "b"}
	svcC := models.ModuleService{ModuleElementID: models.UintPtr(modC.ID), ServiceName: contract.ServiceName, ContractID: &contract.ID, ImplKey: "c"}
	svcD := models.ModuleService{ModuleElementID: models.UintPtr(modD.ID), ServiceName: contract.ServiceName, ContractID: &contract.ID, ImplKey: "d"}
	db.Create(&svcB)
	db.Create(&svcC)
	db.Create(&svcD)

	// X 声明对 contract 的 DISPATCH 依赖
	depX := models.ModuleDependency{
		ConsumerElementID: modX.ID,
		ContractID:        &contract.ID,
		IsExternal:        false,
		Description:       "动态分发订单处理",
	}
	db.Create(&depX)

	// 5. 验证静态拓扑展开与 Downstreams
	downstreams, err := topology.CompileProcessDownstreams(db, procX.ID, []uint64{procX.ID}, nil)
	if err != nil {
		t.Fatalf("CompileProcessDownstreams 失败: %v", err)
	}
	// 应包含 B, C, D 3 个下游端点
	if len(downstreams) != 3 {
		t.Fatalf("CompileProcessDownstreams 展开数量期望 3，实际: %d (%+v)", len(downstreams), downstreams)
	}
	for _, ds := range downstreams {
		if ds.DstTag == "" {
			t.Errorf("下游端点未填充 DstTag: %+v", ds)
		}
	}

	// 6. 构造录制会话与 RPC 记录（含 endpoint_snapshots 快照）
	endpointSnapshots := map[string]interface{}{
		"10.0.0.2:9002": map[string]interface{}{
			"module_id":         modB.ID,
			"arch_process_id":   archProcB.ID,
			"arch_process_code": "PROC_B",
			"service_name":      contract.ServiceName,
		},
		"10.0.0.3:9003": map[string]interface{}{
			"module_id":         modC.ID,
			"arch_process_id":   archProcC.ID,
			"arch_process_code": "PROC_C",
			"service_name":      contract.ServiceName,
		},
	}
	snapBytes, _ := json.Marshal(endpointSnapshots)

	targetPIDs, _ := json.Marshal([]uint64{procX.ID, procB.ID, procC.ID, procD.ID})
	session := models.RecordingSession{
		SessionNo:         "SESS_SC12",
		Name:              "SC12_MultiImplRecording",
		OwnerID:           admin.ID,
		LeasedAgentIDs:    datatypes.JSON(fmt.Sprintf("[%d]", agent.ID)),
		TargetProcessIDs:  datatypes.JSON(targetPIDs),
		Status:            models.SessionStatusCompleted,
		EndpointSnapshots: datatypes.JSON(snapBytes),
	}
	if err := db.Create(&session).Error; err != nil {
		t.Fatalf("创建录制会话失败: %v", err)
	}

	// 注入 3 条 RPC 记录：
	// ① X -> B (10.0.0.2:9002): EGRESS，返回 from_B
	reqPayload1 := []byte(`{"order_id":"ORD_001","type":"b"}`)
	rspPayloadB := []byte(`{"code":0,"msg":"success_from_B"}`)
	rawReq1 := buildTestCrosReqFrame(1001, crosrpc.ReqTypeSync, contract.ServiceName, "Process", reqPayload1)
	rawRspB := buildTestCrosRspFrame(1001, crosrpc.MsgTypeRsp, 1, 0, contract.ServiceName, "Process", rspPayloadB)
	rec1 := models.RpcRecord{
		SessionID:       session.ID,
		AgentID:         agent.ID,
		ProcessID:       procX.ID,
		Direction:       "EGRESS",
		SrcAddr:         "10.0.0.1:45000",
		DstAddr:         "10.0.0.2:9002",
		ConnKey:         "10.0.0.1:45000-10.0.0.2:9002",
		ReqCapturedAtNs: time.Now().UnixNano(),
		SrcModuleID:     models.Uint64Ptr(uint64(modX.ID)),
		DstModuleID:     models.Uint64Ptr(uint64(modB.ID)),
		DstContractID:   &contract.ID,
		ServiceName:     contract.ServiceName,
		Operation:       "Process",
		RawReqPacket:    rawReq1,
		RawRspPacket:    rawRspB,
		PayloadJSON:     datatypes.JSON(`{"req":{"order_id":"ORD_001"},"rsp":{"code":0}}`),
		ExchangeType:    "UNARY",
		SNO:             models.U64Numeric(1001),
	}
	db.Create(&rec1)

	// ② X -> C (10.0.0.3:9003): EGRESS，返回 from_C
	reqPayload2 := []byte(`{"order_id":"ORD_002","type":"c"}`)
	rspPayloadC := []byte(`{"code":0,"msg":"success_from_C"}`)
	rawReq2 := buildTestCrosReqFrame(1002, crosrpc.ReqTypeSync, contract.ServiceName, "Process", reqPayload2)
	rawRspC := buildTestCrosRspFrame(1002, crosrpc.MsgTypeRsp, 1, 0, contract.ServiceName, "Process", rspPayloadC)
	rec2 := models.RpcRecord{
		SessionID:       session.ID,
		AgentID:         agent.ID,
		ProcessID:       procX.ID,
		Direction:       "EGRESS",
		SrcAddr:         "10.0.0.1:45001",
		DstAddr:         "10.0.0.3:9003",
		ConnKey:         "10.0.0.1:45001-10.0.0.3:9003",
		ReqCapturedAtNs: time.Now().UnixNano(),
		SrcModuleID:     models.Uint64Ptr(uint64(modX.ID)),
		DstModuleID:     models.Uint64Ptr(uint64(modC.ID)),
		DstContractID:   &contract.ID,
		ServiceName:     contract.ServiceName,
		Operation:       "Process",
		RawReqPacket:    rawReq2,
		RawRspPacket:    rawRspC,
		PayloadJSON:     datatypes.JSON(`{"req":{"order_id":"ORD_002"},"rsp":{"code":0}}`),
		ExchangeType:    "UNARY",
		SNO:             models.U64Numeric(1002),
	}
	db.Create(&rec2)

	// ③ X -> 未知下游 (10.0.0.99:9099): EGRESS，未解析到具体模块
	reqPayload3 := []byte(`{"order_id":"ORD_999","type":"unknown"}`)
	rspPayloadUnknown := []byte(`{"code":500,"msg":"unresolved"}`)
	rawReq3 := buildTestCrosReqFrame(1003, crosrpc.ReqTypeSync, contract.ServiceName, "Process", reqPayload3)
	rawRspUnknown := buildTestCrosRspFrame(1003, crosrpc.MsgTypeRsp, 1, 0, contract.ServiceName, "Process", rspPayloadUnknown)
	rec3 := models.RpcRecord{
		SessionID:       session.ID,
		AgentID:         agent.ID,
		ProcessID:       procX.ID,
		Direction:       "EGRESS",
		SrcAddr:         "10.0.0.1:45002",
		DstAddr:         "10.0.0.99:9099",
		ConnKey:         "10.0.0.1:45002-10.0.0.99:9099",
		ReqCapturedAtNs: time.Now().UnixNano(),
		SrcModuleID:     models.Uint64Ptr(uint64(modX.ID)),
		DstContractID:   &contract.ID,
		ServiceName:     contract.ServiceName,
		Operation:       "Process",
		RawReqPacket:    rawReq3,
		RawRspPacket:    rawRspUnknown,
		PayloadJSON:     datatypes.JSON(`{"req":{"order_id":"ORD_999"},"rsp":{"code":500}}`),
		ExchangeType:    "UNARY",
		SNO:             models.U64Numeric(1003),
	}
	db.Create(&rec3)

	// 7. 验证一致性比对 API (GET /api/recording-sessions/:id/consistency-report)
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/recording-sessions/%d/consistency-report?refresh=true", session.ID), nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("consistency-report 期望 200，实际: %d %s", w.Code, w.Body.String())
	}

	var reportResp struct {
		Edges []struct {
			SrcModuleID *uint64                     `json:"src_module_id"`
			DstModuleID *uint64                     `json:"dst_module_id"`
			Status      topology.VerificationStatus `json:"status"`
			ServiceName string                      `json:"service_name"`
			Category    topology.VerificationStatus `json:"category"`
		} `json:"edges"`
		Stats map[string]int `json:"stats"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reportResp); err != nil {
		t.Fatalf("反序列化一致性报告失败: %v", err)
	}

	// 断言 X -> B: VERIFIED; X -> C: VERIFIED; X -> D: UNCOVERED; 未知: IMPL_UNRESOLVED
	var verifiedB, verifiedC, uncoveredD, implUnres bool
	for _, edge := range reportResp.Edges {
		st := edge.Status
		if st == "" {
			st = edge.Category
		}
		if edge.DstModuleID != nil && *edge.DstModuleID == uint64(modB.ID) && st == topology.StatusVerified {
			verifiedB = true
		}
		if edge.DstModuleID != nil && *edge.DstModuleID == uint64(modC.ID) && st == topology.StatusVerified {
			verifiedC = true
		}
		if edge.DstModuleID != nil && *edge.DstModuleID == uint64(modD.ID) && st == topology.StatusUncovered {
			uncoveredD = true
		}
		if st == topology.StatusImplUnresolved {
			implUnres = true
		}
	}

	if !verifiedB {
		t.Errorf("未找到 X -> B (VERIFIED) 边")
	}
	if !verifiedC {
		t.Errorf("未找到 X -> C (VERIFIED) 边")
	}
	if !uncoveredD {
		t.Errorf("未找到 X -> D (UNCOVERED) 边")
	}
	if !implUnres {
		t.Errorf("未找到未知对端 IMPL_UNRESOLVED 边")
	}

	// 8. Agent ScopedMockMatcher DstTag 隔离重放验证
	matcher := replay.NewScopedMockMatcher()
	matcher.SetEndpointTags(map[string]string{
		"10.0.0.2:9002": "PROC_B",
		"10.0.0.3:9003": "PROC_C",
	})
	_ = matcher.RegisterScopedDownstreamRule(rec1.ID, agentproto.MockRuleDownstream{
		ReqPacket:  rawReq1,
		RspPackets: [][]byte{rawRspB},
		DstTag:     "PROC_B",
	})
	_ = matcher.RegisterScopedDownstreamRule(rec1.ID, agentproto.MockRuleDownstream{
		ReqPacket:  rawReq2,
		RspPackets: [][]byte{rawRspC},
		DstTag:     "PROC_C",
	})
	matcher.SetActiveRecordID(rec1.ID)

	// 测试请求发送给 10.0.0.2:9002 (B's endpoint)
	resB, err := matcher.MatchAndHealWithDst(rawReq1, "10.0.0.2:9002")
	if err != nil {
		t.Fatalf("10.0.0.2:9002 MatchAndHealWithDst 失败: %v", err)
	}
	if resB.Result != replay.MatchHitScoped {
		t.Fatalf("10.0.0.2:9002 期望匹配成功 (MatchHitScoped)，实际: %v", resB.Result)
	}
	if len(resB.ResponseFrames) == 0 || !bytes.Contains(resB.ResponseFrames[0], []byte("success_from_B")) {
		t.Fatalf("10.0.0.2:9002 匹配响应期望包含 success_from_B，实际不匹配")
	}

	// 测试请求发送给 10.0.0.3:9003 (C's endpoint)
	resC, err := matcher.MatchAndHealWithDst(rawReq2, "10.0.0.3:9003")
	if err != nil {
		t.Fatalf("10.0.0.3:9003 MatchAndHealWithDst 失败: %v", err)
	}
	if resC.Result != replay.MatchHitScoped {
		t.Fatalf("10.0.0.3:9003 期望匹配成功 (MatchHitScoped)，实际: %v", resC.Result)
	}
	if len(resC.ResponseFrames) == 0 || !bytes.Contains(resC.ResponseFrames[0], []byte("success_from_C")) {
		t.Fatalf("10.0.0.3:9003 匹配响应期望包含 success_from_C，实际不匹配")
	}

	// 测试未知下游 10.0.0.99:9099 必须 MISS (重放零外泄红线)
	resUnknown, err := matcher.MatchAndHealWithDst(rawReq3, "10.0.0.99:9099")
	if err != nil {
		t.Fatalf("10.0.0.99:9099 匹配异常: %v", err)
	}
	if resUnknown.Result != replay.MatchMiss {
		t.Fatalf("10.0.0.99:9099 未知端点期望 MatchMiss，实际为 %v (违反重放隔离红线)", resUnknown.Result)
	}

	t.Logf("SC-12 多实现服务契约端到端全链路闭环验证通过！")
}
