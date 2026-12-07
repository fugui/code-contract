# M63 作战卡：多租户环境健康徽标、注册漂移流、快照按环境分组与多实例候选选择器

- **里程碑编号**：`M63`
- **对应 ADR**：[`ADR-37` v0.4.0（同机多租户环境归属与重放目标运行时自动发现适配架构决策）](../05-adr/37-tenant-environment-binding-and-live-dial-target-adr.md)
- **关联特性**：`F-02`、`F-12`、`F-15`、`F-25`、`F-27`、`F-36`
- **状态**：`✅ 已交付`
- **前置依赖**：`M61`（P0）、`M62`（P1）均已交付验收；本阶段严格**零 DDL / 不新增实体表**（维持 `48` 张 `contract_*` 自有表）。

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-37` v0.4.0](../05-adr/37-tenant-environment-binding-and-live-dial-target-adr.md) §3 P2 规划，打通同机多租户运维可视性、发现快照分环境浏览及 `409 AMBIGUOUS_TARGET` 交互式一键消歧闭环：

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 2 / 63.1**<br>后端环境健康聚合与漂移事件流 API | `handlers/csg_discovery_handler.go`<br>`handlers/routes.go`<br>`handlers/architecture_guard_test.go`<br>`handlers/agent_drift_events_adr37_test.go` | 1. 扩展 `GET /api/agents/:id/environments`：单环境项聚合 `health_status`（`HEALTHY \| DRIFTED \| DEGRADED \| OFFLINE`）、`ready_process_count`、`stale_process_count`、`drift_count`、`last_drift_at`，顶层附带 `recent_drift_events`；<br>2. 新增 `GET /api/agents/:id/drift-events`（支持 `?csg_endpoint=` 与 `?limit=`，严格执行产品域 + `SHARED`/`PRIVATE` Anti-IDOR `403`）；聚合 `ReplayTask` 拨号漂移/适配记录（`DIAL_TARGET_ADAPTED` / `DIAL_TARGET_DRIFT`）与 `Process` 失联告警（`PROCESS_STALE`） | `TestAgentDriftEvents_EnvHealthBadges_AntiIDOR403_AndAmbiguousTarget409_ADR37` 与 `TestArchitectureGuard_*` 全绿 |
| **Phase 2 / 63.2**<br>`409 AMBIGUOUS_TARGET` 多实例候选选择器 | `frontend/src/types/{agent,replay}.ts`<br>`frontend/src/api/{agent,golden_suite,replay}.ts`<br>`frontend/src/components/AmbiguousTargetCandidatePicker.tsx`<br>`GoldenSuiteExecuteModal.tsx`<br>`ReplayTaskCreatorModal.tsx`<br>`SinglePacketReplayDrawer.tsx` | 1. `executeGoldenSuite` / `createReplayTask` 改用 `apiRequestWithErrorPayload` 完整保留 `409 AMBIGUOUS_TARGET` 中的 `candidates[]` 结构化载荷；<br>2. 新增 `AmbiguousTargetCandidatePicker` 复用组件（100% `theme.css` 语义令牌），展示冲突提示、各实例 `service_name`、`dialAddr`、`transport`、`pid`、`proc_name`、`work_dir`，点击「一键指定并重试」携带 `explicit_dial_addr` 精确重试；<br>3. 全面接入黄金套件回归弹窗、重放任务创建弹窗与单报文调试抽屉 | `EnvHealthDriftAndCandidatePickerADR37.test.tsx` 与 `tsc --noEmit` / `eslint` 全绿 |
| **Phase 2 / 63.3**<br>绑定工作台环境健康徽标与漂移事件流 | `frontend/src/pages/AgentManagementPage/AgentManagementPage.tsx` | 1. 在进程映射列表上方渲染环境健康徽标条（`agent-env-health-bar`），展示各租户端点 `HEALTHY/DRIFTED/DEGRADED/OFFLINE`、就绪/挂载比、漂移计数，支持点击筛选进程表；<br>2. 新增注册漂移与健康事件流卡片（`agent-drift-events-panel`），清晰呈现 `登记地址 ➔ 实测地址` 与来源；<br>3. 每张环境卡片与事件条目均提供「一键重新发现」按钮，深链直达 `/discovery?agent_id=...&csg_addr=...&refresh=1` | `EnvHealthDriftAndCandidatePickerADR37.test.tsx` 与 `AgentProcessMountAndReadiness.test.tsx` 全绿 |
| **Phase 2 / 63.4**<br>发现快照按环境分组视图与强刷联动 | `frontend/src/pages/DiscoveryWorkbenchPage/DiscoveryWorkbenchPage.tsx`<br>`frontend/src/pages/DiscoveryWorkbenchPage/DiscoverySnapshotDiffDrawer.tsx` | 1. `DiscoveryWorkbenchPage` 识别 URL `?refresh=1` 自动穿透缓存重新发现并清除一次性参数；新增快照范围切换 `[全部环境 \| 仅当前环境]`；<br>2. `DiscoverySnapshotDiffDrawer` 默认开启「按环境分组」视图（`snapshot-env-group-<csg_addr>`），展示每组快照数与置顶数，并支持切换「平铺列表」，每张卡片显示 `csg_addr` 环境徽标 | `EnvHealthDriftAndCandidatePickerADR37.test.tsx` 与 `DiscoveryWorkbench.test.tsx` 全绿 |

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

- **零 DDL 与架构守卫**：维持 `OwnModels` 47 张 + 分区表 1 = 48 张自有表不变，`TestArchitectureGuard_RBACAndRouteHygiene` 与全仓 `make lint`（含 `tsc`/`eslint`/`overlay-guard`/`lint-arch`）零错误通过。
- **后端健康聚合与漂移流**：`handlers/agent_drift_events_adr37_test.go` 全绿，验证 `GET /api/agents/:id/environments` 环境健康状态（`HEALTHY`/`DRIFTED`/`DEGRADED`/`OFFLINE`）聚合、`GET /api/agents/:id/drift-events` 按 `csg_endpoint` 筛选与 Anti-IDOR `403`，以及 `POST /api/golden-suites/:id/execute` `409 AMBIGUOUS_TARGET` 返回候选清单与 `explicit_dial_addr` 重试闭环。
- **前端体验增强与单测**：`frontend/src/__tests__/EnvHealthDriftAndCandidatePickerADR37.test.tsx` 与 `DiscoveryWorkbench.test.tsx`、`AgentProcessMountAndReadiness.test.tsx`、`MultiTenantEnvironmentSelectorADR37.test.tsx` 及全量 Vitest 全绿，覆盖三处 `AmbiguousTargetCandidatePicker` 入口、Agent 环境健康徽标条/漂移流与一键重新发现（`?refresh=1`）以及现网发现快照按 `csg_addr` 分组视图。
