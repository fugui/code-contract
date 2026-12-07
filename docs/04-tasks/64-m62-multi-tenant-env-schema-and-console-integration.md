# M62 作战卡：同机多租户环境模型贯通（Clean Cutover）与控制台环境下拉

- **里程碑编号**：`M62`
- **对应 ADR**：[`ADR-37` v0.4.0（同机多租户环境归属与重放目标运行时自动发现适配架构决策）](../05-adr/37-tenant-environment-binding-and-live-dial-target-adr.md)
- **关联特性**：`F-02`、`F-12`、`F-15`、`F-25`、`F-27`、`F-36`、`F-37`
- **状态**：`✅ 已交付`
- **前置依赖**：`M61`（ADR-37 P0 零 DDL 热修复）已交付验收；遵循 Clean Cutover 原则（不建独立环境实体表，保持 `48` 张 `contract_*` 自有表）

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-37` v0.4.0](../05-adr/37-tenant-environment-binding-and-live-dial-target-adr.md) P1 规划，彻底解除全仓 `(agent_id, arch_process_id)` 1:1 单环境挂载假设，补齐 `Process` 归属与 `ReplayTask` D5 结构化提升列，并打通主控代理的控制台多租户环境下拉与展示工作台：

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 1 / 62.1**<br>数据库模型与 Clean Cutover 索引演进 | `models/agent.go`<br>`models/replay.go`<br>`models/db.go`<br>`models/models_test.go` | 1. `Process` 新增 `csg_endpoint`、`listen_ip`，严禁新增物理表（维持 `OwnModels` 47 + 分区表 1 = 48 张表）；<br>2. 演进 `uk_contract_proc_agent_arch` 为 `(agent_id, csg_endpoint, arch_process_id)`、`uk_contract_proc_agent_port` 为 `(agent_id, csg_endpoint, effective_listen_port) WHERE effective_listen_port > 0`（并在 `models/db.go` 幂等重建旧两列索引）；<br>3. `ReplayTask` 新增 D5 提升列（`resolved_csg_endpoint`, `resolve_source`, `resolved_dial_addr`, `resolved_transport`, `resolved_pid`, `registered_dial_addr`, `dial_target_adapted`） | `TestMultiTenantProcessMountsAndCrossTenantPortReuse_ADR37` 与 `TestArchitectureGuard_*` 全绿 |
| **Phase 1 / 62.2**<br>解除 Discovery / Reconciler 1:1 假设 | `internal/server/discovery/{live_cache,enroll,reconciler,sim_planner}.go`<br>`handlers/discovery_handler.go`<br>`internal/server/discovery/reconciler_adr37_test.go` | 1. `live_cache.go`：`GetLiveDiscovery` 优先保底 `requestedCSGAddr`、`DiscoveryProcessGroupDTO` 透传 `csg_endpoint`/`listen_ip`、`loadSSOTReadOnlyMeta` 按 `csg_endpoint` 隔离已挂载进程匹配；<br>2. `enroll.go`：按 `(arch_process_id, csg_endpoint)` 去重建/更新，回填 `csg_endpoint`/`listen_ip`，同环境提供方限定同 `csg_endpoint`；<br>3. `reconciler.go`：`ReconcileAgent` 按已挂载全部 `csg_endpoint` 分桶分别巡检与快照、单端点故障独立冻结、刷新 `DISCOVERY` 动态端口与 `listen_ip`，绝不跨租户误衰减 `ServicePlacement`/`ProcessDependency`；<br>4. `sim_planner.go`：按 `(agent_id, arch_process_id, csg_addr)` 精准选定目标进程 | `reconciler_adr37_test.go` 与全量 `discovery` 单测全绿 |
| **Phase 1 / 62.3**<br>解除 Topology / Hub / Scheduler / Gate 1:1 假设 | `internal/server/topology/static_topology.go`<br>`internal/server/hub/manager.go`<br>`internal/server/diff/{scheduler,csg_exec}.go`<br>`handlers/{agent,process,arch_process,replay,gate}_handler.go` | 1. `CreateProcess`/`UpdateProcess`/`BatchUpdateProcessMounts` 适配 `(agent_id, csg_endpoint, arch_process_id)` 与 `(agent_id, csg_endpoint, effective_listen_port)` 约束；<br>2. `CompileProcessDownstreams` 限定同机下游查询与 peer 端口聚合归属同 `csg_endpoint`，防跨租户串线；<br>3. 新增 `diff.FindTargetProcessForEnv` 共用函数，在黄金套件、会话重放与 `CI_GATE` 按 `(agent_id, csg_addr, arch_process_id)` 精确匹配；<br>4. 6 处 `ReplayTask` 落库与失败路径同步写 D5 提升列并支持 `GET /api/replay-tasks` 按 `resolved_csg_endpoint` / `resolve_source` 筛选 | `static_topology_test.go`、`scheduler_adr37_test.go`、`demo/csg_integration_test.go` 全绿 |
| **Phase 1 / 62.4**<br>主控代理环境下拉接口 (`GET /api/agents/:id/environments`) | `handlers/routes.go`<br>`handlers/csg_discovery_handler.go`<br>`handlers/architecture_guard_test.go`<br>`handlers/agent_environments_adr37_test.go` | 1. 在主控侧新增 `GET /api/agents/:id/environments` 聚合 Agent 实时 `csg_endpoints`（含 `user_id_label`、`tenant_root`、`display_label`）与各端点已挂载 `mounted_processes`（可选 `?arch_process_id=` 过滤）；<br>2. 严格执行产品域 + `SHARED`/`PRIVATE` Anti-IDOR `403` 校验，Agent 离线时优雅降级返回 DB 已挂载端点视图 | `agent_environments_adr37_test.go` & `architecture_guard_test.go` 全绿 |
| **Phase 1 / 62.5**<br>控制台前端多租户环境升级 | `frontend/src/types/{agent,replay}.ts`<br>`frontend/src/api/{agent,golden_suite,replay}.ts`<br>`frontend/src/components/AgentEnvironmentSelect.tsx`<br>`frontend/src/pages/{GoldenSuitesWorkbenchPage/GoldenSuiteExecuteModal,ReplayWorkbenchPage/ReplayTaskCreatorModal,ReplayWorkbenchPage/ReplayReportDrawer/ReplayReportDrawer,CallChainWorkbenchPage/SinglePacketReplayDrawer,AgentManagementPage/AgentManagementPage}.tsx` | 1. 新增复用组件 `AgentEnvironmentSelect`（经主控 `GET /api/agents/:id/environments` 拉取环境下拉并保留手工兜底输入框，严格使用 `theme.css` 语义令牌）；<br>2. 升级黄金套件执行弹窗、重放任务创建弹窗与单报文调试抽屉为多租户环境下拉，精简 `PASSTHROUGH`/`CLIENT_INJECT` 描述；<br>3. Agent 进程映射表增补「所属环境 (CSG)」列与过滤，重放报告抽屉透出 D5 解析快照 | `MultiTenantEnvironmentSelectorADR37.test.tsx` 与全量 Vitest 单测全绿 |

---

## 2. 自动化验收命令基线

```bash
make build
make lint
TEST_DB_DSN="host=127.0.0.1 port=5432 user=postgres password=<PWD> dbname=postgres sslmode=disable" make test
make clean
```

---

## 3. 阶段验收结论

- **数据库与 Clean Cutover 模型层**：`models/models_test.go::TestMultiTenantProcessMountsAndCrossTenantPortReuse_ADR37` 与 `TestArchitectureGuard_*` 全绿；维持 `OwnModels` 47 张表 + 分区表 1 = 48 张表零新增实体表；`uk_contract_proc_agent_arch` 与 `uk_contract_proc_agent_port` 幂等演进为三列复合唯一索引，`ReplayTask` 完成 7 项 D5 提升列落库。
- **服务端多租户隔离与路由层**：`internal/server/discovery/reconciler_adr37_test.go`、`internal/server/topology/static_topology_adr37_test.go`、`internal/server/diff/scheduler_adr37_test.go`、`handlers/agent_environments_adr37_test.go` 与 `demo/csg_integration_test.go::TestDemoCSG_ADR37_P1_MultiTenantMountReconcileAndExecute` 全绿，验证同机多 CSG 控制面并发挂载、分桶对账、静态下游编译隔离、Anti-IDOR `403` 环境下拉代理、Gateway/Gate 按 `csg_addr` 精确路由及 D5 列查询筛选闭环。
- **前端多租户交互与报告展示层**：`frontend/src/__tests__/MultiTenantEnvironmentSelectorADR37.test.tsx` 与全量 Vitest、`tsc --noEmit`、`make lint` 全绿，覆盖 `AgentEnvironmentSelect`、黄金套件执行、离线重放创建、单报文调试、Agent 进程表与重放报告 D5 快照展示。
