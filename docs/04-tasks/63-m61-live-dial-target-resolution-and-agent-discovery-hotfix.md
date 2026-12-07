# M61 作战卡：同机多租户拨号目标四级运行时解析与 Agent 发现/防外泄 P0 热修复

- **里程碑编号**：`M61`
- **对应 ADR**：[`ADR-37` v0.4.0（同机多租户环境归属与重放目标运行时自动发现适配架构决策）](../05-adr/37-tenant-environment-binding-and-live-dial-target-adr.md)
- **关联特性**：`F-12`、`F-25`、`F-27`、`F-33`、`F-34`
- **状态**：`✅ 已交付`
- **前置依赖**：`M58 ~ M60` 已交付；**P0 严守零 DDL 迁移红线**（不动数据库表结构/索引，解析快照落入 `ReplayTask.CSGSandboxReport`）

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-37` v0.4.0](../05-adr/37-tenant-environment-binding-and-live-dial-target-adr.md) §2~§4，在**零数据库 DDL**前提下，消除 `SUITE_BIZ_001` 回归 `connection refused` 四重错位（G-1, G-3, G-4, G-5, G-6, G-8, G-9, G-10）并筑牢跨租户 eBPF 防外泄门禁：

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 0 / 61.1**<br>协议扩展与 L1/eBPF 托管检测 | `pkg/agentproto/{protocol,csg,protocol_test}.go`<br>`pkg/ebpf/{proc_scanner,manager,ebpf_unit_test}.go` | 1. `DiscoveredProcess` / `ProcessMonitorSpec` 增加 `ListenIP`（不改 `ComputeArmedDigest`）；`ExecuteReplayReq` 增加 `ExplicitDialAddr`、`StrictDialTarget`、`TriggerSource`、`FallbackHostIP`；`CSGSandboxReport` 顶层增加 D5 解析快照字段与 `Candidates`；<br>2. `ProcScanner.ScanListenProcesses` 透传绑定 IP，新增 `ScanProcessListenSockets` / `PIDListensOn` / `ReadProcessMeta`；<br>3. `ebpf.Manager.IsPIDArmed(processID, pid)` 校验目标 `resolved_pid` 已纳入当前 `target_pids_map` 托管 | `pkg/agentproto` & `pkg/ebpf` 单测全绿，九包零违规 |
| **Phase 0 / 61.2**<br>修复 G-9 与 G-10（发现租户隔离） | `internal/agent/csg/{locate,discoverer,discoverer_test}.go` | 1. **G-9**：`LocateCSGEndpoints` 按 `CLI_FLAG > ENV > PROC_LISTEN > PROC_ESTABLISHED` 排序，先入队 `PROC_LISTEN` 保留 `DophiServer` 的 `PID/WorkDir/ExePath` 并向同 `ip:port` 的 `CLI_FLAG`/`ENV` 富化元数据，提供 `DeriveEndpointTenantRoot`；<br>2. **G-10**：`DiscoverAndFuse` 严禁无 `--root-path` 时将全机进程误标单一 `csg_endpoint`，按选定端点推导的租户根路径过滤或按端点分别归属并透传 `ListenIP` | `TestLocateCSGEndpoints_ListenMetadataWinsOverEstablishedClient` & `TestDiscoverAndFuse_MultiTenantL1IsolationNoCrossStamp` 全绿 |
| **Phase 0 / 61.3**<br>D1 四级解析管线 + D2 双适配 | `internal/agent/csg/{resolver,resolver_test,sim_controller,sim_controller_test}.go`<br>`pkg/replay/{executor,replay_test}.go` | 1. 实现 D1 四级解析（`EXPLICIT` > `CSG_SUB` + `/proc` 核验 > `L1_SCAN` > `DB_CACHE`）：精确匹配 ADR-34 全名、短名 L2 归属过滤、多候选 `409 AMBIGUOUS_TARGET`、多服务一致性、零命中 `404 SERVICE_NOT_PUBLISHED`、`trigger_source` 分档漂移适配 / `409 DIAL_TARGET_DRIFT`；<br>2. 统一共用入站底座（`PASSTHROUGH`、`CLIENT_INJECT`、`PUB_STUB`、`MOCK_SERVER` 在线 mesh 拦截）；在线 `dophi_mesh://` SUT 统一返回 `422 CSG_DATAPLANE_MESH_UNSUPPORTED` 并直接引导合入 K7 `cros_tcpadapter`；<br>3. `ReplayExecutor` 废除 `127.0.0.1` 硬编码，实施 `ListenIP > FallbackHostIP > 127.0.0.1` 与 `0.0.0.0` 回落 | `resolver_test.go`、`sim_controller_test.go`、`replay_test.go` 全绿 |
| **Phase 0 / 61.4**<br>D4 预检核验与 eBPF 防外泄门禁 | `internal/agent/server/{csg_routes,http_server,csg_routes_test,server_test}.go` | 1. 改造 `resolveEffectiveCSGAddr` 结合 `RootPath` 消除“随机选第一个”；`prepareReplayCSG` 覆盖全策略返回 `404`/`409`/`422`；<br>2. `handleExecuteReplay` 核验 `resolved_pid` 存活、租户根与 `PIDListensOn` 监听；强制核验 `IsPIDArmed(processID, pid)` 拦截未入 `target_pids_map` 跨租户 PID（`409 PROCESS_NOT_ARMED`），`200 OK` 即时透出 `csg_sandbox_report` | `internal/agent/server` 全部单测全绿 |
| **Phase 0 / 61.5**<br>Server 全链路接入与 D5 快照审计 | `models/ci_gate.go`<br>`internal/server/diff/{compatibility,csg_exec,scheduler,scheduler_adr37_test}.go`<br>`handlers/{golden_suite,replay,gate}_handler.go`<br>`demo/csg_integration_test.go` | 1. `buildSessionExecReq` & `buildSuiteExecReq` 透传 `AdvertiseIP` (`ListenIP`)、`FallbackHostIP`、`ExplicitDialAddr`、`StrictDialTarget`（`CI_GATE` 默认 `true`，可覆盖）；<br>2. 零 DDL 将快照写入 `ReplayTask.CSGSandboxReport`（含失败快照），自动适配/覆盖/拦截均写 `SysAuditLog`（`dial_target_adapted` / `dial_target_drift_blocked`）；<br>3. `demo/csg_integration_test.go` 新增双环境并存 `PASSTHROUGH` 解析、漂移适配、StrictPin 409 与 Mesh 422 E2E | `internal/server/diff`、`handlers`、`demo` 全绿 |

---

## 2. 自动化验收命令基线

```bash
make build
make lint
TEST_DB_DSN="host=127.0.0.1 port=5432 user=postgres password=<PWD> dbname=postgres sslmode=disable" make test
make clean
```

---

## 3. 阶段验收结论记录

- **M61 Phase 0 交付**：`✅ 已交付`（G-9/G-10 发现租户隔离、D1 四级运行时解析管线、D2 非 loopback IP / `0.0.0.0` 回落与 K7 `422 CSG_DATAPLANE_MESH_UNSUPPORTED` 统一拦截、D4 监听核验与 `target_pids_map` 防外泄硬门禁、D5 `CSGSandboxReport` 零 DDL 快照落库与 `SysAuditLog` 全部通过 `make build && make lint && TEST_DB_DSN=... make test` 全量验收，56 个前端测试文件 304 用例与全部 Go 隔离库包级测试 100% 通过）
