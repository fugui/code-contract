package hub_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/internal/server/hub"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"

	commonModels "code-common/backend/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func setupTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("TEST_DB_DSN")
	if dsn == "" {
		t.Skip("TEST_DB_DSN 未配置，跳过 Hub 隔离数据库集成测试")
	}
	db := testutil.SetupContractDB(t)
	return db
}

// createTestUser 辅助函数：在公共 sys_users 表创建测试用户
func createTestUser(t *testing.T, db *gorm.DB, username, role string) *commonModels.User {
	t.Helper()
	user := &commonModels.User{
		Username: username,
		Name:     username,
		Email:    username + "@example.com",
		Password: "hashed_password",
		Roles:    datatypes.JSON([]byte(`["` + role + `"]`)),
	}
	if err := db.Create(user).Error; err != nil {
		t.Fatalf("创建测试用户失败: %v", err)
	}
	return user
}

func TestAgentSSRFGuardAndClaimCode(t *testing.T) {
	// 1. SSRF 纯函数校验
	t.Run("SSRFEndpointValidation", func(t *testing.T) {
		// 回环地址：非 Dev 模式严格拒绝
		_, err := hub.ValidateAgentEndpoint("http://127.0.0.1:9091", false)
		if err == nil {
			t.Fatalf("期望非 Dev 模式拒绝 127.0.0.1 回环地址，但校验通过")
		}

		// 回环地址：Dev 模式允许
		ep, err := hub.ValidateAgentEndpoint("http://127.0.0.1:9091", true)
		if err != nil || !strings.Contains(ep, "127.0.0.1:9091") {
			t.Fatalf("期望 Dev 模式允许 127.0.0.1，得到: %v, ep: %s", err, ep)
		}

		// 云元数据链路地址 (169.254.169.254) 严格拒绝
		_, err = hub.ValidateAgentEndpoint("http://169.254.169.254:80", true)
		if err == nil {
			t.Fatalf("期望拒绝 169.254.169.254 元数据地址")
		}

		// 阿里云内部元数据地址 (100.100.100.200) 严格拒绝
		_, err = hub.ValidateAgentEndpoint("http://100.100.100.200:80", true)
		if err == nil {
			t.Fatalf("期望拒绝 100.100.100.200 阿里云元数据地址")
		}

		// 组播与广播地址严格拒绝
		for _, invalidIP := range []string{"224.0.0.1:9090", "255.255.255.255:9090", "0.0.0.0:9090"} {
			_, err = hub.ValidateAgentEndpoint("http://"+invalidIP, true)
			if err == nil {
				t.Fatalf("期望拒绝组播/广播/零地址 %s", invalidIP)
			}
		}

		// 特权端口 (< 1024) 严格拒绝
		_, err = hub.ValidateAgentEndpoint("http://192.168.1.100:80", true)
		if err == nil {
			t.Fatalf("期望拒绝特权端口 80")
		}

		// 合法局域网大端口允许
		validEp, err := hub.ValidateAgentEndpoint("192.168.1.100:9091", false)
		if err != nil || validEp != "http://192.168.1.100:9091" {
			t.Fatalf("合法内网地址校验失败: %v, ep: %s", err, validEp)
		}
	})

	// 2. Mock Agent 握手探活、认领码与公私域权限
	t.Run("MockAgentHandshakeAndClaimCodeRBAC", func(t *testing.T) {
		db := setupTestDB(t)
		admin := createTestUser(t, db, "hub_admin", "contract_admin")
		userA := createTestUser(t, db, "hub_user_a", "operator")
		userB := createTestUser(t, db, "hub_user_b", "operator")

		expectedClaimCode := "secret-claim-code-123"
		currentBootID := "boot-uuid-001"

		// 启动 Mock Agent (支持 /agent/v1/health)
		mockAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/agent/v1/health" {
				claimCodeHeader := r.Header.Get(agentproto.HeaderClaimCode)
				if claimCodeHeader != "" && claimCodeHeader != expectedClaimCode {
					w.WriteHeader(http.StatusForbidden)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid claim code"})
					return
				}
				resp := agentproto.HandshakeResp{
					AgentVersion:    "1.0.0",
					ProtocolVersion: "1.0",
					BootID:          currentBootID,
					KernelVersion:   "5.15.0-generic",
					HasEbpfCap:      true,
					CapDetail:       "ebpf_trace,ull_sno_replay",
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(resp)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer mockAgent.Close()

		mockPrivateAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/agent/v1/health" {
				claimCodeHeader := r.Header.Get(agentproto.HeaderClaimCode)
				if claimCodeHeader != expectedClaimCode {
					w.WriteHeader(http.StatusForbidden)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid claim code"})
					return
				}
				resp := agentproto.HandshakeResp{
					AgentVersion:    "1.0.0",
					ProtocolVersion: "1.0",
					BootID:          currentBootID,
					KernelVersion:   "5.15.0-generic",
					HasEbpfCap:      true,
					CapDetail:       "ebpf_trace,ull_sno_replay",
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(resp)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer mockPrivateAgent.Close()

		cfg := &config.Config{
			AgentHub: config.AgentHubSection{
				DevAllowLoopback:     true, // 测试允许 loopback
				HeartbeatIntervalSec: 2,
			},
		}
		mgr := hub.NewManager(db, cfg)

		// 场景 A: 普通用户注册 SHARED Agent 必须返回 403 Forbidden
		_, err := mgr.RegisterAgent(context.Background(), hub.AgentRegisterReq{
			Name:     "Shared-Agent-1",
			Scope:    models.ScopeShared,
			Endpoint: mockAgent.URL,
		}, userA.ID, false)
		if err == nil {
			t.Fatalf("普通用户注册 SHARED Agent 必须被拦截并返回 403")
		}

		// 场景 B: 管理员注册 SHARED Agent 成功
		sharedAgent, err := mgr.RegisterAgent(context.Background(), hub.AgentRegisterReq{
			Name:     "Shared-Agent-1",
			Scope:    models.ScopeShared,
			Endpoint: mockAgent.URL,
		}, admin.ID, true)
		if err != nil {
			t.Fatalf("管理员注册 SHARED Agent 失败: %v", err)
		}
		if sharedAgent.Scope != models.ScopeShared || sharedAgent.Status != models.AgentStatusOnline {
			t.Fatalf("SHARED Agent 状态不符合预期: %+v", sharedAgent)
		}

		// 场景 C: 普通用户注册 PRIVATE Agent，但 ClaimCode 错误 -> 握手失败被拒 (403)
		_, err = mgr.RegisterAgent(context.Background(), hub.AgentRegisterReq{
			Name:      "UserA-Private-Agent",
			Scope:     models.ScopePrivate,
			Endpoint:  mockPrivateAgent.URL,
			ClaimCode: "wrong-code",
		}, userA.ID, false)
		if err == nil {
			t.Fatalf("错误的认领码必须被 Agent 拒绝并阻断注册")
		}

		// 场景 D: 普通用户注册 PRIVATE Agent，携带正确 ClaimCode -> 注册成功
		privateAgent, err := mgr.RegisterAgent(context.Background(), hub.AgentRegisterReq{
			Name:      "UserA-Private-Agent",
			Scope:     models.ScopePrivate,
			Endpoint:  mockPrivateAgent.URL,
			ClaimCode: expectedClaimCode,
		}, userA.ID, false)
		if err != nil {
			t.Fatalf("普通用户 A 注册有效 PRIVATE Agent 失败: %v", err)
		}
		if privateAgent.OwnerID == nil || *privateAgent.OwnerID != userA.ID {
			t.Fatalf("PRIVATE Agent OwnerID 未正确绑定用户 A: %+v", privateAgent)
		}

		// 场景 E: 普通用户 B 横向越权查看/更新用户 A 的 PRIVATE Agent -> 403 Forbidden
		_, err = mgr.GetAgent(context.Background(), privateAgent.ID, userB.ID, false)
		if err == nil {
			t.Fatalf("普通用户 B 查看用户 A 的 PRIVATE Agent 必须被拦截 (403)")
		}

		// 场景 F: 管理员可以查看用户 A 的 PRIVATE Agent (运维巡检)
		adminView, err := mgr.GetAgent(context.Background(), privateAgent.ID, admin.ID, true)
		if err != nil || adminView.ID != privateAgent.ID {
			t.Fatalf("管理员查看 PRIVATE Agent 失败: %v", err)
		}
	})
}

func TestAcquireAgentLeasesMutexAndHeartbeatReconcile(t *testing.T) {
	db := setupTestDB(t)
	userA := createTestUser(t, db, "lease_user_a", "operator")
	userB := createTestUser(t, db, "lease_user_b", "operator")

	var bootIDAtomic atomic.Value
	bootIDAtomic.Store("boot-uuid-original")
	var isOffline atomic.Bool
	isOffline.Store(false)

	mockAgent1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isOffline.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		resp := agentproto.HandshakeResp{
			AgentVersion:    "1.0.0",
			ProtocolVersion: "1.0",
			BootID:          bootIDAtomic.Load().(string),
			KernelVersion:   "5.15.0-generic",
			HasEbpfCap:      true,
			CapDetail:       "ebpf_trace",
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer mockAgent1.Close()

	mockAgent2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isOffline.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		resp := agentproto.HandshakeResp{
			AgentVersion:    "1.0.0",
			ProtocolVersion: "1.0",
			BootID:          bootIDAtomic.Load().(string),
			KernelVersion:   "5.15.0-generic",
			HasEbpfCap:      true,
			CapDetail:       "ebpf_trace",
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer mockAgent2.Close()

	agent1 := &models.Agent{
		Name:     "Lease-Test-Agent-1",
		Scope:    models.ScopeShared,
		Endpoint: mockAgent1.URL,
		Status:   models.AgentStatusOnline,
		BootID:   "boot-uuid-original",
	}
	agent2 := &models.Agent{
		Name:     "Lease-Test-Agent-2",
		Scope:    models.ScopeShared,
		Endpoint: mockAgent2.URL,
		Status:   models.AgentStatusOnline,
		BootID:   "boot-uuid-original",
	}
	if err := db.Create(agent1).Error; err != nil {
		t.Fatalf("创建 Agent 1 失败: %v", err)
	}
	if err := db.Create(agent2).Error; err != nil {
		t.Fatalf("创建 Agent 2 失败: %v", err)
	}

	// 1. 并发互斥申请测试 (规避死锁，恰有 1 个成功，另 1 个返回 409 Conflict)
	t.Run("ConcurrentCrossAcquireMutex", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		var wg sync.WaitGroup
		wg.Add(2)

		var userASuccess, userBSuccess bool
		var userAErr, userBErr error

		// 用户 A 申请 [agent1, agent2]
		go func() {
			defer wg.Done()
			err := hub.AcquireAgentLeases(ctx, db, []uint64{agent1.ID, agent2.ID}, models.AgentLeaseRecording, 1001, userA.ID, 30*time.Second)
			if err == nil {
				userASuccess = true
			} else {
				userAErr = err
			}
		}()

		// 用户 B 反序申请 [agent2, agent1] (考验内部排序升序加锁防死锁)
		go func() {
			defer wg.Done()
			err := hub.AcquireAgentLeases(ctx, db, []uint64{agent2.ID, agent1.ID}, models.AgentLeaseReplay, 2001, userB.ID, 30*time.Second)
			if err == nil {
				userBSuccess = true
			} else {
				userBErr = err
			}
		}()

		wg.Wait()

		// 必须恰好 1 成功 1 失败
		if userASuccess == userBSuccess {
			t.Fatalf("并发租约申请互斥失败: userA=%v (err=%v), userB=%v (err=%v)", userASuccess, userAErr, userBSuccess, userBErr)
		}

		var conflictErr *hub.LeaseConflictError
		var failedErr error
		if !userASuccess {
			failedErr = userAErr
		} else {
			failedErr = userBErr
		}

		if !strings.Contains(failedErr.Error(), "already leased") && !errors.As(failedErr, &conflictErr) {
			t.Fatalf("期望得到租约冲突错误 (409 Conflict)，实际得到: %v", failedErr)
		}

		// 释放持有的租约
		if userASuccess {
			if err := hub.ReleaseAgentLeases(context.Background(), db, []uint64{agent1.ID, agent2.ID}, models.AgentLeaseRecording, 1001); err != nil {
				t.Fatalf("释放租约失败: %v", err)
			}
		} else {
			if err := hub.ReleaseAgentLeases(context.Background(), db, []uint64{agent1.ID, agent2.ID}, models.AgentLeaseReplay, 2001); err != nil {
				t.Fatalf("释放租约失败: %v", err)
			}
		}
	})

	// 2. 心跳失联与重启自愈 (Reconciliation) 测试
	t.Run("HeartbeatOfflineAndRebootReconcile", func(t *testing.T) {
		// 先给 agent1 赋予一个活跃录制租约，并创建对应的 RecordingSession 模拟正在录制
		session := &models.RecordingSession{
			SessionNo:        "REC-TEST-001",
			Name:             "Active-Recording-Session",
			Scope:            models.ScopeShared,
			OwnerID:          userA.ID,
			Status:           models.SessionStatusRecording,
			TargetProcessIDs: []byte("[]"),
			CreatedBy:        userA.ID,
		}
		if err := db.Create(session).Error; err != nil {
			t.Fatalf("创建录制任务失败: %v", err)
		}

		if err := hub.AcquireAgentLeases(context.Background(), db, []uint64{agent1.ID}, models.AgentLeaseRecording, session.ID, userA.ID, 30*time.Second); err != nil {
			t.Fatalf("获取录制租约失败: %v", err)
		}

		cfg := &config.Config{
			AgentHub: config.AgentHubSection{
				DevAllowLoopback:     true,
				HeartbeatIntervalSec: 1,
			},
		}
		mgr := hub.NewManager(db, cfg)

		// 模拟 Agent 突然下线
		isOffline.Store(true)

		// 探活连续 3 次失败
		for i := 0; i < hub.MaxMissedHeartbeats; i++ {
			_ = mgr.ProbeAgentOnce(context.Background(), agent1.ID)
		}

		// 校验 Agent 状态应变为 OFFLINE，租约自动清空
		var freshAgent models.Agent
		if err := db.First(&freshAgent, agent1.ID).Error; err != nil {
			t.Fatalf("查询 Agent 失败: %v", err)
		}
		if freshAgent.Status != models.AgentStatusOffline {
			t.Fatalf("3 次失联后 Agent 状态未更新为 OFFLINE，实际: %s", freshAgent.Status)
		}
		if freshAgent.LeaseType != models.AgentLeaseNone {
			t.Fatalf("Agent 下线后排他租约未清空，实际: %s", freshAgent.LeaseType)
		}

		// 校验录制任务应自动被置为 FAILED 并记录失联原因
		var freshSession models.RecordingSession
		if err := db.First(&freshSession, session.ID).Error; err != nil {
			t.Fatalf("查询 Session 失败: %v", err)
		}
		if freshSession.Status != models.SessionStatusFailed {
			t.Fatalf("Agent 下线后关联的录制任务未置为 FAILED，实际: %s", freshSession.Status)
		}

		// 模拟 Agent 重启上线，但换了新的 boot_id
		isOffline.Store(false)
		bootIDAtomic.Store("boot-uuid-rebooted-999")

		// 重新给 Agent 绑定一个重放任务与租约
		archGroup := &models.ArchProcessGroup{
			Code:      "DEFAULT_GRP",
			Name:      "默认进程组",
			SortOrder: 1,
		}
		_ = db.Create(archGroup).Error
		archProc := &models.ArchProcess{
			GroupID:           models.Uint64Ptr(archGroup.ID),
			Code:              "proc-test-hub",
			Name:              "测试进程",
			DefaultListenPort: 8080,
		}
		_ = db.Create(archProc).Error

		replayTask := &models.ReplayTask{
			TaskNo:            "REP-TEST-001",
			Name:              "Active-Replay-Task",
			OwnerID:           userA.ID,
			SessionID:         &session.ID,
			ArchProcessID:     archProc.ID,
			AgentID:           agent1.ID,
			LifecycleState:    "RUNNING",
			SelectedRecordIDs: []byte("[]"),
		}
		if err := db.Create(replayTask).Error; err != nil {
			t.Fatalf("创建重放任务失败: %v", err)
		}
		// 将 Agent 强制置为 ONLINE 并绑定新租约
		now := time.Now()
		exp := now.Add(30 * time.Second)
		_ = db.Model(&models.Agent{}).Where("id = ?", agent1.ID).Updates(map[string]interface{}{
			"status":           models.AgentStatusOnline,
			"lease_type":       models.AgentLeaseReplay,
			"lease_ref_id":     replayTask.ID,
			"lease_holder_id":  userA.ID,
			"lease_expires_at": &exp,
			"boot_id":          "boot-uuid-original", // 此时 DB 仍是旧 boot_id
		}).Error

		// 探活单次触发，检测到 BootID 变更
		if err := mgr.ProbeAgentOnce(context.Background(), agent1.ID); err != nil {
			t.Fatalf("探活单次执行失败: %v", err)
		}

		// 校验 Agent 的 boot_id 已更新，且租约被清空，重放任务被置为 FAILED
		if err := db.First(&freshAgent, agent1.ID).Error; err != nil {
			t.Fatalf("查询 Agent 失败: %v", err)
		}
		if freshAgent.BootID != "boot-uuid-rebooted-999" {
			t.Fatalf("Agent boot_id 未对齐，实际: %s", freshAgent.BootID)
		}
		if freshAgent.LeaseType != models.AgentLeaseNone {
			t.Fatalf("Agent 重启后悬挂租约未释放，实际: %s", freshAgent.LeaseType)
		}

		var freshReplayTask models.ReplayTask
		if err := db.First(&freshReplayTask, replayTask.ID).Error; err != nil {
			t.Fatalf("查询重放任务失败: %v", err)
		}
		if freshReplayTask.LifecycleState != models.SessionStatusFailed {
			t.Fatalf("Agent 重启后关联重放任务未置为 FAILED，实际: %s", freshReplayTask.LifecycleState)
		}
	})
}

// TestAgentHub_SingleFlightRearm_BackoffAndOptimisticLock 测试 Single-Flight 预挂待命对账、指数退避与状态流转 (ADR-09, AC-M10-02)
func TestAgentHub_SingleFlightRearm_BackoffAndOptimisticLock(t *testing.T) {
	db := setupTestDB(t)

	// 1. 创建测试架构进程组与架构进程
	pgrp := models.ArchProcessGroup{Code: "PGRP_TEST", Name: "测试进程组"}
	if err := db.Create(&pgrp).Error; err != nil {
		t.Fatalf("创建进程组失败: %v", err)
	}
	archProc := models.ArchProcess{
		GroupID:           models.Uint64Ptr(pgrp.ID),
		Code:              "ARCH_PROC_ORDER",
		Name:              "订单服务进程",
		DefaultListenPort: 18080,
		DefaultCmdPattern: "order-svc",
	}
	if err := db.Create(&archProc).Error; err != nil {
		t.Fatalf("创建架构进程失败: %v", err)
	}

	// 2. 模拟 Agent HTTP 服务端
	var armRequestCount int32
	var shouldFailArm int32
	agentServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/v1/health" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(agentproto.HandshakeResp{
				AgentVersion:    "1.0.0",
				ProtocolVersion: "1.0",
				BootID:          "test-boot-123",
				HasEbpfCap:      true,
				ActiveLeaseType: "",
			})
			return
		}
		if r.URL.Path == "/agent/v1/monitors/arm" {
			atomic.AddInt32(&armRequestCount, 1)
			if atomic.LoadInt32(&shouldFailArm) == 1 {
				http.Error(w, "internal arm failure", http.StatusInternalServerError)
				return
			}
			if atomic.LoadInt32(&shouldFailArm) == 2 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"error": "缺少必要的 eBPF 特权",
					"diagnostics": []agentproto.ProcessDiagStatus{
						{
							ProcessID: 1,
							Status:    "CAP_DENIED",
							Message:   "缺少特权: CAP_BPF, CAP_NET_ADMIN (CapEff: 0x0)",
						},
					},
				})
				return
			}
			var req agentproto.ArmStandbyReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			digest := agentproto.ComputeArmedDigest(req.Processes)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(agentproto.ArmStandbyResp{
				Revision:    req.Revision,
				ArmedDigest: digest,
				Diagnostics: []agentproto.ProcessDiagStatus{
					{
						ProcessID:        1,
						Status:           "MONITORING",
						ResolvedPID:      12345,
						EstablishedConns: 0,
						NeedReconnect:    false,
					},
				},
			})
			return
		}
	}))
	defer agentServer.Close()

	// 3. 数据库创建 Agent 与 Process
	agent := models.Agent{
		Name:           "DevAgent-1",
		Endpoint:       agentServer.URL,
		Scope:          models.ScopeShared,
		Status:         models.AgentStatusOnline,
		MountsRevision: 1,
	}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("创建 Agent 失败: %v", err)
	}

	proc := models.Process{
		AgentID:             agent.ID,
		ArchProcessID:       archProc.ID,
		EffectiveListenPort: 18080,
		ProbeDesiredState:   models.ProbeDesiredStateArmed,
		ProbeStatus:         models.ProbeStatusDisarmed,
	}
	if err := db.Create(&proc).Error; err != nil {
		t.Fatalf("创建 Process 失败: %v", err)
	}

	mgr := hub.NewManager(db, &config.Config{})

	// 4. 测试 Single-Flight 并发防重暴风锁：并发触发 10 次 AutoRearmAgent
	var wg sync.WaitGroup
	errCh := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := mgr.AutoRearmAgent(context.Background(), agent.ID)
			if err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("AutoRearmAgent 并发执行异常: %v", err)
	}

	// 核心断言：10 次并发请求，Agent HTTP 端点仅收到恰好 1 次 /monitors/arm 请求！
	reqCount := atomic.LoadInt32(&armRequestCount)
	if reqCount != 1 {
		t.Fatalf("Single-Flight 并发控制失败，期望 arm 请求 1 次，实际收到: %d", reqCount)
	}

	// 验证进程状态已晋级为 READY
	var freshProc models.Process
	if err := db.First(&freshProc, proc.ID).Error; err != nil {
		t.Fatalf("查询 Process 失败: %v", err)
	}
	if freshProc.ProbeStatus != models.ProbeStatusReady {
		t.Fatalf("对账后进程状态期望 READY，实际: %s", freshProc.ProbeStatus)
	}

	// 5. 测试指数退避机制：开启失败注入
	atomic.StoreInt32(&shouldFailArm, 1)
	atomic.StoreInt32(&armRequestCount, 0)

	_, failErr := mgr.AutoRearmAgent(context.Background(), agent.ID)
	if failErr == nil {
		t.Fatalf("期望对账失败，但返回 nil")
	}

	// 再次立即重试，应当命中退避拦截
	_, backoffErr := mgr.AutoRearmAgent(context.Background(), agent.ID)
	if backoffErr == nil || !strings.Contains(backoffErr.Error(), "退避中") {
		t.Fatalf("期望命中退避拦截，实际返回: %v", backoffErr)
	}

	// 检查数据库中进程状态标记为 ERROR
	if err := db.First(&freshProc, proc.ID).Error; err != nil {
		t.Fatalf("查询 Process 失败: %v", err)
	}
	if freshProc.ProbeStatus != models.ProbeStatusError {
		t.Fatalf("对账失败后进程状态期望 ERROR，实际: %s", freshProc.ProbeStatus)
	}

	// 6. 测试 503 CAP_DENIED 精准落盘与 ExpectedArmedDigest 提前持久化
	atomic.StoreInt32(&shouldFailArm, 2)

	_, capErr := mgr.RearmAgentProbes(context.Background(), agent.ID)
	if capErr == nil {
		t.Fatalf("期望对账返回特权不足失败，但返回 nil")
	}

	if err := db.First(&freshProc, proc.ID).Error; err != nil {
		t.Fatalf("查询 Process 失败: %v", err)
	}
	if freshProc.ProbeStatus != models.ProbeStatusCapDenied {
		t.Fatalf("503 特权不足对账失败后期望 CAP_DENIED，实际: %s", freshProc.ProbeStatus)
	}
	if !strings.Contains(freshProc.DiagMessage, "缺少特权") {
		t.Fatalf("期望 DiagMessage 包含缺少特权详情，实际: %s", freshProc.DiagMessage)
	}

	var freshAgent models.Agent
	if err := db.First(&freshAgent, agent.ID).Error; err != nil {
		t.Fatalf("查询 Agent 失败: %v", err)
	}
	if freshAgent.ExpectedArmedDigest == "" {
		t.Fatalf("期望即便失败也提前固化 ExpectedArmedDigest，实际为空")
	}

	// 7. 测试 RearmAgentProbes 强制清除退避并自愈恢复
	atomic.StoreInt32(&shouldFailArm, 0)
	rearmResp, rearmOkErr := mgr.RearmAgentProbes(context.Background(), agent.ID)
	if rearmOkErr != nil || rearmResp == nil {
		t.Fatalf("RearmAgentProbes 期望成功，实际报错: %v", rearmOkErr)
	}

	if err := db.First(&freshProc, proc.ID).Error; err != nil {
		t.Fatalf("查询 Process 失败: %v", err)
	}
	if freshProc.ProbeStatus != models.ProbeStatusReady {
		t.Fatalf("自愈恢复后期望 READY，实际: %s", freshProc.ProbeStatus)
	}
}

func TestFetchAgentCSGTopology_ExceedsHeartbeatTimeout(t *testing.T) {
	db := setupTestDB(t)

	slowAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent/v1/csg/topology" {
			http.NotFound(w, r)
			return
		}
		time.Sleep(hub.HeartbeatTimeout + 200*time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(agentproto.CSGTopologyReport{
			DiscoveryMode: "CROSMESH_RPCMON",
			Services: []agentproto.CSGServiceInfo{
				{ServiceName: "SlowProbeSvc-SlowProbeSvc", IsLocal: true},
			},
		})
	}))
	defer slowAgent.Close()

	agent := models.Agent{
		Name:     "SlowCSGAgent",
		Endpoint: slowAgent.URL,
		Scope:    models.ScopeShared,
		Status:   models.AgentStatusOnline,
	}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("create agent failed: %v", err)
	}

	mgr := hub.NewManager(db, &config.Config{})
	rep, err := mgr.FetchAgentCSGTopology(context.Background(), agent.ID, "", 1, true)
	if err != nil {
		t.Fatalf("expected FetchAgentCSGTopology to tolerate >HeartbeatTimeout latency, got err: %v", err)
	}
	if rep.DiscoveryMode != "CROSMESH_RPCMON" || len(rep.Services) != 1 {
		t.Fatalf("unexpected topology report: %+v", rep)
	}
}

func TestAutoRearmAgent_PureMeshProcessNormalizesNeedReconnectToReady(t *testing.T) {
	db := setupTestDB(t)

	group := models.ArchProcessGroup{Code: "PG_MESH", Name: "Mesh 进程组"}
	if err := db.Create(&group).Error; err != nil {
		t.Fatalf("创建进程组失败: %v", err)
	}
	archProc := models.ArchProcess{
		GroupID:           models.Uint64Ptr(group.ID),
		Code:              "mesh-worker",
		Name:              "Mesh业务进程",
		DefaultListenPort: 0,
		DefaultCmdPattern: "mesh_worker",
	}
	if err := db.Create(&archProc).Error; err != nil {
		t.Fatalf("创建架构进程失败: %v", err)
	}

	var capturedReq agentproto.ArmStandbyReq
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent/v1/monitors/arm" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&capturedReq)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(agentproto.ArmStandbyResp{
			Revision:    capturedReq.Revision,
			ArmedDigest: agentproto.ComputeArmedDigest(capturedReq.Processes),
			Diagnostics: []agentproto.ProcessDiagStatus{
				{
					ProcessID:        capturedReq.Processes[0].ProcessID,
					Status:           "MONITORING",
					ResolvedPID:      3301,
					EstablishedConns: 2,
					NeedReconnect:    true, // 模拟旧版 Agent 误报 NEED_RECONNECT
					Message:          "检测到 2 条存量已建立长连接",
				},
			},
		})
	}))
	defer agentSrv.Close()

	agent := models.Agent{
		Name:           "MeshAgent",
		Endpoint:       agentSrv.URL,
		Scope:          models.ScopeShared,
		Status:         models.AgentStatusOnline,
		MountsRevision: 1,
	}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("create agent failed: %v", err)
	}

	proc := models.Process{
		AgentID:             agent.ID,
		ArchProcessID:       archProc.ID,
		EffectiveListenPort: 0,
		ObservedTransports:  datatypes.JSON(`["MESH"]`),
		ObservedPIDs:        datatypes.JSON(`[3301,3302]`),
		ProbeDesiredState:   models.ProbeDesiredStateArmed,
		ProbeStatus:         models.ProbeStatusNeedReconnect,
		NeedReconnect:       true,
	}
	if err := db.Create(&proc).Error; err != nil {
		t.Fatalf("create proc failed: %v", err)
	}

	mgr := hub.NewManager(db, &config.Config{})
	if _, err := mgr.AutoRearmAgent(context.Background(), agent.ID); err != nil {
		t.Fatalf("AutoRearmAgent failed: %v", err)
	}

	if len(capturedReq.Processes) != 1 {
		t.Fatalf("expected 1 spec, got %d", len(capturedReq.Processes))
	}
	if !capturedReq.Processes[0].IsPureMesh() {
		t.Fatalf("expected Transports=[MESH] forwarded to Agent, got %+v", capturedReq.Processes[0].Transports)
	}
	if len(capturedReq.Processes[0].TargetPIDs) != 2 {
		t.Fatalf("expected TargetPIDs=[3301,3302], got %v", capturedReq.Processes[0].TargetPIDs)
	}

	var fresh models.Process
	if err := db.First(&fresh, proc.ID).Error; err != nil {
		t.Fatalf("query process failed: %v", err)
	}
	if fresh.ProbeStatus != models.ProbeStatusArmed || fresh.NeedReconnect || fresh.EstablishedConns != 0 {
		t.Fatalf("expected pure mesh process normalized to READY with need_reconnect=false, got status=%s need_reconnect=%v conns=%d",
			fresh.ProbeStatus, fresh.NeedReconnect, fresh.EstablishedConns)
	}
}

func TestAutoRearmAgent_PortDriftAutoAdapt_DiscoveryProcess(t *testing.T) {
	db := setupTestDB(t)

	group := models.ArchProcessGroup{Code: "PG_WAL_DRIFT", Name: "WAL 进程组"}
	_ = db.Create(&group).Error
	archProc := models.ArchProcess{
		GroupID:           models.Uint64Ptr(group.ID),
		Code:              "wal-proc",
		Name:              "WAL",
		DefaultListenPort: 0,
		DefaultCmdPattern: "WAL",
	}
	if err := db.Create(&archProc).Error; err != nil {
		t.Fatalf("create archProc failed: %v", err)
	}

	var armCalls atomic.Int32
	var seenPorts []uint16
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent/v1/monitors/arm" {
			http.NotFound(w, r)
			return
		}
		var req agentproto.ArmStandbyReq
		_ = json.NewDecoder(r.Body).Decode(&req)
		callNo := armCalls.Add(1)
		seenPorts = append(seenPorts, req.Processes[0].ListenPort)

		w.Header().Set("Content-Type", "application/json")
		if callNo == 1 {
			// 第一次收到旧端口 17290，回报 PORT_DRIFT(17295)
			_ = json.NewEncoder(w).Encode(agentproto.ArmStandbyResp{
				Revision:    req.Revision,
				ArmedDigest: agentproto.ComputeArmedDigest(req.Processes),
				Diagnostics: []agentproto.ProcessDiagStatus{
					{
						ProcessID:          req.Processes[0].ProcessID,
						Status:             "PORT_DRIFT",
						ResolvedPID:        3301,
						ResolvedPIDs:       []uint32{3301},
						ObservedListenIP:   "10.29.92.80",
						ObservedListenPort: 17295,
						ObservedPorts:      []uint16{17295},
						Message:            "检测到端口漂移 (PORT_DRIFT): 特征进程 [WAL] (PID=[3301]) 实际监听端口 17295 ≠ 配置端口 17290",
					},
				},
			})
			return
		}
		// 第二次收到自动适配后的新端口 17295，返回 MONITORING
		_ = json.NewEncoder(w).Encode(agentproto.ArmStandbyResp{
			Revision:    req.Revision,
			ArmedDigest: agentproto.ComputeArmedDigest(req.Processes),
			Diagnostics: []agentproto.ProcessDiagStatus{
				{
					ProcessID:    req.Processes[0].ProcessID,
					Status:       "MONITORING",
					ResolvedPID:  3301,
					ResolvedPIDs: []uint32{3301},
				},
			},
		})
	}))
	defer agentSrv.Close()

	agent := models.Agent{
		Name:           "DriftAgent",
		Endpoint:       agentSrv.URL,
		Scope:          models.ScopeShared,
		Status:         models.AgentStatusOnline,
		MountsRevision: 2,
	}
	_ = db.Create(&agent).Error

	proc := models.Process{
		AgentID:             agent.ID,
		CSGEndpoint:         "10.29.92.80:31806",
		ArchProcessID:       archProc.ID,
		EnrollSource:        models.EnrollSourceDiscovery,
		EffectiveListenPort: 17290,
		ListenIP:            "10.29.92.80",
		ObservedPIDs:        datatypes.JSON(`[2200]`),
		ProbeDesiredState:   models.ProbeDesiredStateArmed,
		ProbeStatus:         models.ProbeStatusWaitingProc,
	}
	if err := db.Create(&proc).Error; err != nil {
		t.Fatalf("create proc failed: %v", err)
	}

	mgr := hub.NewManager(db, &config.Config{})
	resp, err := mgr.AutoRearmAgent(context.Background(), agent.ID)
	if err != nil {
		t.Fatalf("AutoRearmAgent failed: %v", err)
	}
	if armCalls.Load() != 2 || len(seenPorts) != 2 || seenPorts[0] != 17290 || seenPorts[1] != 17295 {
		t.Fatalf("expected 2 arm calls [17290, 17295], got calls=%d ports=%v", armCalls.Load(), seenPorts)
	}
	if resp.Revision != 3 {
		t.Fatalf("expected Revision incremented to 3, got %d", resp.Revision)
	}

	var freshProc models.Process
	_ = db.First(&freshProc, proc.ID).Error
	if freshProc.EffectiveListenPort != 17295 || freshProc.ProbeStatus != models.ProbeStatusReady || freshProc.ResolvedPID != 3301 {
		t.Fatalf("expected port adapted to 17295 and READY, got %+v", freshProc)
	}
	if !strings.Contains(freshProc.DiagMessage, "17290") || !strings.Contains(freshProc.DiagMessage, "17295") {
		t.Fatalf("expected adaptation note in diag_message, got %q", freshProc.DiagMessage)
	}

	var freshAgent models.Agent
	_ = db.First(&freshAgent, agent.ID).Error
	if freshAgent.MountsRevision != 3 || freshAgent.ArmedDigest == "" || freshAgent.ArmedDigest != freshAgent.ExpectedArmedDigest {
		t.Fatalf("expected MountsRevision=3 and synced digests, got %+v", freshAgent)
	}
}

func TestAutoRearmAgent_PortDriftBlocked_ManualOverrideOrAmbiguousOrConflict(t *testing.T) {
	db := setupTestDB(t)

	group := models.ArchProcessGroup{Code: "PG_DRIFT_BLK", Name: "阻塞组"}
	_ = db.Create(&group).Error
	ap1 := models.ArchProcess{GroupID: models.Uint64Ptr(group.ID), Code: "blk-1", Name: "锁定进程", DefaultCmdPattern: "blk1"}
	ap2 := models.ArchProcess{GroupID: models.Uint64Ptr(group.ID), Code: "blk-2", Name: "歧义进程", DefaultCmdPattern: "blk2"}
	ap3 := models.ArchProcess{GroupID: models.Uint64Ptr(group.ID), Code: "blk-3", Name: "冲突进程", DefaultCmdPattern: "blk3"}
	ap4 := models.ArchProcess{GroupID: models.Uint64Ptr(group.ID), Code: "blk-4", Name: "占坑进程", DefaultCmdPattern: "blk4"}
	_ = db.Create(&ap1).Error
	_ = db.Create(&ap2).Error
	_ = db.Create(&ap3).Error
	_ = db.Create(&ap4).Error

	var armCalls atomic.Int32
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req agentproto.ArmStandbyReq
		_ = json.NewDecoder(r.Body).Decode(&req)
		armCalls.Add(1)
		diags := make([]agentproto.ProcessDiagStatus, 0, len(req.Processes))
		for _, sp := range req.Processes {
			switch sp.CmdPattern {
			case "blk1":
				diags = append(diags, agentproto.ProcessDiagStatus{
					ProcessID: sp.ProcessID, Status: "PORT_DRIFT", ResolvedPID: 401,
					ObservedListenPort: 17295, ObservedPorts: []uint16{17295},
					Message: "检测到端口漂移 (PORT_DRIFT): 17295 ≠ 17290",
				})
			case "blk2":
				diags = append(diags, agentproto.ProcessDiagStatus{
					ProcessID: sp.ProcessID, Status: "PORT_DRIFT", ResolvedPID: 402,
					ObservedListenPort: 0, ObservedPorts: []uint16{17296, 17297},
					Message: "检测到端口漂移 (PORT_DRIFT): 多端口 [17296 17297]",
				})
			case "blk3":
				diags = append(diags, agentproto.ProcessDiagStatus{
					ProcessID: sp.ProcessID, Status: "PORT_DRIFT", ResolvedPID: 403,
					ObservedListenPort: 17299, ObservedPorts: []uint16{17299},
					Message: "检测到端口漂移 (PORT_DRIFT): 17299 ≠ 17292",
				})
			default:
				diags = append(diags, agentproto.ProcessDiagStatus{
					ProcessID: sp.ProcessID, Status: "MONITORING", ResolvedPID: 404,
				})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(agentproto.ArmStandbyResp{
			Revision:    req.Revision,
			ArmedDigest: agentproto.ComputeArmedDigest(req.Processes),
			Diagnostics: diags,
		})
	}))
	defer agentSrv.Close()

	agent := models.Agent{Name: "BlockedDriftAgent", Endpoint: agentSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline, MountsRevision: 1}
	_ = db.Create(&agent).Error

	ov := 17290
	pOverride := models.Process{
		AgentID: agent.ID, CSGEndpoint: "10.29.92.80:31806", ArchProcessID: ap1.ID,
		EnrollSource: models.EnrollSourceDiscovery, OverrideListenPort: &ov, EffectiveListenPort: 17290,
		ProbeDesiredState: models.ProbeDesiredStateArmed, ProbeStatus: models.ProbeStatusArmed,
	}
	pAmbig := models.Process{
		AgentID: agent.ID, CSGEndpoint: "10.29.92.80:31806", ArchProcessID: ap2.ID,
		EnrollSource: models.EnrollSourceDiscovery, EffectiveListenPort: 17291,
		ProbeDesiredState: models.ProbeDesiredStateArmed, ProbeStatus: models.ProbeStatusArmed,
	}
	pConflict := models.Process{
		AgentID: agent.ID, CSGEndpoint: "10.29.92.80:31806", ArchProcessID: ap3.ID,
		EnrollSource: models.EnrollSourceDiscovery, EffectiveListenPort: 17292,
		ProbeDesiredState: models.ProbeDesiredStateArmed, ProbeStatus: models.ProbeStatusArmed,
	}
	pHolder := models.Process{
		AgentID: agent.ID, CSGEndpoint: "10.29.92.80:31806", ArchProcessID: ap4.ID,
		EnrollSource: models.EnrollSourceDiscovery, EffectiveListenPort: 17299,
		ProbeDesiredState: models.ProbeDesiredStateArmed, ProbeStatus: models.ProbeStatusArmed,
	}
	_ = db.Create(&pOverride).Error
	_ = db.Create(&pAmbig).Error
	_ = db.Create(&pConflict).Error
	_ = db.Create(&pHolder).Error

	mgr := hub.NewManager(db, &config.Config{})
	if _, err := mgr.AutoRearmAgent(context.Background(), agent.ID); err != nil {
		t.Fatalf("AutoRearmAgent failed: %v", err)
	}
	if armCalls.Load() != 1 {
		t.Fatalf("expected only 1 arm call when all PORT_DRIFT blocked, got %d", armCalls.Load())
	}

	var f1, f2, f3 models.Process
	_ = db.First(&f1, pOverride.ID).Error
	_ = db.First(&f2, pAmbig.ID).Error
	_ = db.First(&f3, pConflict.ID).Error
	if f1.EffectiveListenPort != 17290 || f1.ProbeStatus != models.ProbeStatusWaitingProc || !strings.Contains(f1.DiagMessage, "覆盖端口") {
		t.Fatalf("override proc should not auto-adapt: %+v", f1)
	}
	if f2.EffectiveListenPort != 17291 || f2.ProbeStatus != models.ProbeStatusWaitingProc || !strings.Contains(f2.DiagMessage, "多个候选") {
		t.Fatalf("ambiguous proc should not auto-adapt: %+v", f2)
	}
	if f3.EffectiveListenPort != 17292 || f3.ProbeStatus != models.ProbeStatusWaitingProc || !strings.Contains(f3.DiagMessage, "占用") {
		t.Fatalf("conflicting proc should not auto-adapt: %+v", f3)
	}
}

func TestAutoRearmAgent_DigestMismatchBackoff(t *testing.T) {
	db := setupTestDB(t)

	group := models.ArchProcessGroup{Code: "PG_DIGEST", Name: "摘要组"}
	_ = db.Create(&group).Error
	ap := models.ArchProcess{GroupID: models.Uint64Ptr(group.ID), Code: "dig-proc", Name: "DigProc", DefaultListenPort: 17290}
	_ = db.Create(&ap).Error

	var calls atomic.Int32
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req agentproto.ArmStandbyReq
		_ = json.NewDecoder(r.Body).Decode(&req)
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(agentproto.ArmStandbyResp{
			Revision:    req.Revision,
			ArmedDigest: "legacy-mismatched-digest",
			Diagnostics: []agentproto.ProcessDiagStatus{
				{ProcessID: req.Processes[0].ProcessID, Status: "MONITORING", ResolvedPID: 501},
			},
		})
	}))
	defer agentSrv.Close()

	agent := models.Agent{Name: "DigestMismatchAgent", Endpoint: agentSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline, MountsRevision: 1}
	_ = db.Create(&agent).Error
	proc := models.Process{AgentID: agent.ID, ArchProcessID: ap.ID, EffectiveListenPort: 17290, ProbeDesiredState: models.ProbeDesiredStateArmed}
	_ = db.Create(&proc).Error

	mgr := hub.NewManager(db, &config.Config{})
	if _, err := mgr.AutoRearmAgent(context.Background(), agent.ID); err != nil {
		t.Fatalf("first AutoRearmAgent failed: %v", err)
	}
	if _, err := mgr.AutoRearmAgent(context.Background(), agent.ID); err == nil || !strings.Contains(err.Error(), "退避") {
		t.Fatalf("expected second AutoRearmAgent blocked by backoff after digest mismatch, got %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected only 1 HTTP call before backoff, got %d", calls.Load())
	}
}

func TestProbeAgentOnce_HasProcessDriftTriggersRearm(t *testing.T) {
	db := setupTestDB(t)

	group := models.ArchProcessGroup{Code: "PG_HB_DRIFT", Name: "心跳漂移组"}
	_ = db.Create(&group).Error
	ap := models.ArchProcess{GroupID: models.Uint64Ptr(group.ID), Code: "hb-wal", Name: "WAL", DefaultCmdPattern: "WAL"}
	_ = db.Create(&ap).Error

	var armDone atomic.Bool
	var armCalls atomic.Int32
	var seenPorts []uint16
	var mu sync.Mutex
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/agent/v1/health":
			_ = json.NewEncoder(w).Encode(agentproto.HandshakeResp{
				ProtocolVersion: "1.0",
				BootID:          "boot-stable",
				HasEbpfCap:      true,
				ArmedDigest:     "same-digest",
				HasProcessDrift: !armDone.Load(),
			})
		case "/agent/v1/monitors/arm":
			var req agentproto.ArmStandbyReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			c := armCalls.Add(1)
			mu.Lock()
			seenPorts = append(seenPorts, req.Processes[0].ListenPort)
			mu.Unlock()
			if c == 1 {
				_ = json.NewEncoder(w).Encode(agentproto.ArmStandbyResp{
					Revision:    req.Revision,
					ArmedDigest: agentproto.ComputeArmedDigest(req.Processes),
					Diagnostics: []agentproto.ProcessDiagStatus{{
						ProcessID: req.Processes[0].ProcessID, Status: "PORT_DRIFT",
						ResolvedPID: 701, ResolvedPIDs: []uint32{701},
						ObservedListenPort: 17295, ObservedPorts: []uint16{17295},
						Message: "检测到端口漂移 (PORT_DRIFT): 17295 ≠ 17290",
					}},
				})
				return
			}
			armDone.Store(true)
			_ = json.NewEncoder(w).Encode(agentproto.ArmStandbyResp{
				Revision:    req.Revision,
				ArmedDigest: agentproto.ComputeArmedDigest(req.Processes),
				Diagnostics: []agentproto.ProcessDiagStatus{{
					ProcessID: req.Processes[0].ProcessID, Status: "MONITORING",
					ResolvedPID: 701, ResolvedPIDs: []uint32{701},
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer agentSrv.Close()

	agent := models.Agent{
		Name:                "HBDriftAgent",
		Endpoint:            agentSrv.URL,
		Scope:               models.ScopeShared,
		Status:              models.AgentStatusOnline,
		BootID:              "boot-stable",
		ArmedDigest:         "same-digest",
		ExpectedArmedDigest: "same-digest",
		MountsRevision:      1,
	}
	_ = db.Create(&agent).Error
	proc := models.Process{
		AgentID: agent.ID, CSGEndpoint: "10.29.92.80:31806", ArchProcessID: ap.ID,
		EnrollSource: models.EnrollSourceDiscovery, EffectiveListenPort: 17290,
		ProbeDesiredState: models.ProbeDesiredStateArmed, ProbeStatus: models.ProbeStatusReady,
	}
	_ = db.Create(&proc).Error

	mgr := hub.NewManager(db, &config.Config{})
	if err := mgr.ProbeAgentOnce(context.Background(), agent.ID); err != nil {
		t.Fatalf("ProbeAgentOnce failed: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if armDone.Load() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !armDone.Load() {
		t.Fatalf("expected ProbeAgentOnce HasProcessDrift to trigger async AutoRearmAgent")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seenPorts) != 2 || seenPorts[0] != 17290 || seenPorts[1] != 17295 {
		t.Fatalf("expected async auto-adapt [17290, 17295], got %v", seenPorts)
	}
}

func TestProbeAgentOnce_PurgedRecordingLeaseReconcilesAfterThreshold(t *testing.T) {
	db := setupTestDB(t)
	user := createTestUser(t, db, "purge-reconcile-user", "contract_admin")

	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/v1/health" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(agentproto.HandshakeResp{
				AgentVersion:    "1.0.0",
				ProtocolVersion: "1.0",
				BootID:          "boot-stable-purge",
				HasEbpfCap:      true,
				ActiveLeaseType: "",
				ActiveRefID:     0,
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer agentSrv.Close()

	agent := models.Agent{
		Name:           "PurgedRecordingAgent",
		Endpoint:       agentSrv.URL,
		Scope:          models.ScopeShared,
		Status:         models.AgentStatusOnline,
		BootID:         "boot-stable-purge",
		MountsRevision: 1,
	}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("create agent: %v", err)
	}
	sess := models.RecordingSession{
		SessionNo:        "REC-PURGE-RECONCILE",
		Name:             "Purged-Session",
		Scope:            models.ScopeShared,
		OwnerID:          user.ID,
		Status:           models.SessionStatusRecording,
		TargetProcessIDs: datatypes.JSON([]byte("[]")),
		CreatedBy:        user.ID,
	}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := hub.AcquireAgentLeases(context.Background(), db, []uint64{agent.ID}, models.AgentLeaseRecording, sess.ID, user.ID, 30*time.Second); err != nil {
		t.Fatalf("acquire recording lease: %v", err)
	}

	mgr := hub.NewManager(db, &config.Config{AgentHub: config.AgentHubSection{DevAllowLoopback: true}})

	// First two heartbeats must NOT kill the session (race window protection).
	for i := 0; i < hub.MaxRecordingLeaseMismatches-1; i++ {
		if err := mgr.ProbeAgentOnce(context.Background(), agent.ID); err != nil {
			t.Fatalf("probe #%d failed: %v", i+1, err)
		}
		var s models.RecordingSession
		_ = db.First(&s, sess.ID).Error
		if s.Status != models.SessionStatusRecording {
			t.Fatalf("probe #%d prematurely changed session status to %s", i+1, s.Status)
		}
	}

	// Third consecutive mismatch must reconcile session to FAILED and release lease.
	if err := mgr.ProbeAgentOnce(context.Background(), agent.ID); err != nil {
		t.Fatalf("probe #%d failed: %v", hub.MaxRecordingLeaseMismatches, err)
	}
	var freshSess models.RecordingSession
	_ = db.First(&freshSess, sess.ID).Error
	if freshSess.Status != models.SessionStatusFailed {
		t.Fatalf("expected purged recording session to become FAILED, got %s", freshSess.Status)
	}
	var freshAgent models.Agent
	_ = db.First(&freshAgent, agent.ID).Error
	if freshAgent.LeaseType != models.AgentLeaseNone {
		t.Fatalf("expected agent lease released, got %s", freshAgent.LeaseType)
	}

	// REPLAY lease reporting empty active lease must NOT be prematurely killed (server may still fetch /result).
	pgrp := models.ArchProcessGroup{Code: "PGRP_PURGE_TEST", Name: "purge-grp"}
	_ = db.Create(&pgrp).Error
	ap := models.ArchProcess{GroupID: models.Uint64Ptr(pgrp.ID), Code: "AP_PURGE_TEST", Name: "purge-ap", DefaultListenPort: 18088}
	_ = db.Create(&ap).Error
	replayTask := models.ReplayTask{
		TaskNo:            "REP-PURGE-KEEP",
		Name:              "Replay-Keep",
		OwnerID:           user.ID,
		SessionID:         &sess.ID,
		ArchProcessID:     ap.ID,
		AgentID:           agent.ID,
		LifecycleState:    "RUNNING",
		SelectedRecordIDs: datatypes.JSON([]byte("[]")),
	}
	if err := db.Create(&replayTask).Error; err != nil {
		t.Fatalf("create replay task: %v", err)
	}
	if err := hub.AcquireAgentLeases(context.Background(), db, []uint64{agent.ID}, models.AgentLeaseReplay, replayTask.ID, user.ID, 30*time.Second); err != nil {
		t.Fatalf("acquire replay lease: %v", err)
	}
	for i := 0; i < hub.MaxRecordingLeaseMismatches+1; i++ {
		if err := mgr.ProbeAgentOnce(context.Background(), agent.ID); err != nil {
			t.Fatalf("replay probe #%d failed: %v", i+1, err)
		}
	}
	var freshTask models.ReplayTask
	_ = db.First(&freshTask, replayTask.ID).Error
	if freshTask.LifecycleState != "RUNNING" {
		t.Fatalf("expected REPLAY task to remain RUNNING, got %s", freshTask.LifecycleState)
	}
	_ = db.First(&freshAgent, agent.ID).Error
	if freshAgent.LeaseType != models.AgentLeaseReplay {
		t.Fatalf("expected REPLAY lease to remain intact, got %s", freshAgent.LeaseType)
	}
}
