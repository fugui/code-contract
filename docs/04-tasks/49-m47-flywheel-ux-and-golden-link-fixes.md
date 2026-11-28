# M47 作战卡：五线飞轮动线校准、CI_GATE 可见性与黄金样本联动修复 (`ADR-32 Phase 1`)

- **里程碑编号**：`M47`
- **对应 ADR**：[`ADR-32`（五线活体契约飞轮动线校准、双闸门可视拉通、破坏性变更 MR 溯源与黄金用例反向滋养）](../05-adr/32-five-lines-flywheel-ux-dual-gate-and-audit-traceability-adr.md)
- **对应特性**：`F-56`
- **对应验收场景**：`SC-35`（覆盖 `AC-01`、`AC-02a`、`AC-04a`）
- **状态**：`✅ 已交付`
- **前置依赖**：`M46`（`✅ 已交付`）

---

## 1. 作战目标与 TDD 任务矩阵

聚焦最小侵入 P0 体验断层与权限可见性修复（零 DDL 变更），按「红灯单测先行 ➔ 最小正确实现 ➔ 检视与门禁验证」闭环落地：

| 子任务 | 修改目标文件 | 核心设计要点 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **1.1 因果链菜单顺序校准 & `/discovery` 空态双引导** | `frontend/src/menu.ts`<br>`frontend/src/__tests__/MenuAndLegacyRoutes.test.tsx`<br>`frontend/src/pages/DiscoveryWorkbenchPage/DiscoveryWorkbenchPage.tsx`<br>`frontend/src/pages/DiscoveryWorkbenchPage/DiscoveryWorkbench.css`<br>`frontend/src/__tests__/DiscoveryWorkbench.test.tsx` | 1. 将「架构与契约对齐」校准为 `现网发现 (/discovery) -> 契约认领与雷达 (/proto-catalog) -> 架构元素 (/architecture) -> 架构拓扑 (/topology)`；<br>2. 将「流量核验与回归」校准为 `流量采集 (/record) -> 事务分析 (/debug) -> 黄金用例库 (/golden-suites) -> 防劣化回归 (/replay)`；<br>3. `/discovery` 在无可用 Agent 时渲染双引导卡片（前往 `/agents` 接入现网节点 / 跳过现网前往 `/proto-catalog` 静态认领） | `AC-01` |
| **1.2 `CI_GATE` 检索与只读可见性拉通 (`Phase A`)** | `internal/server/diff/scheduler.go`<br>`handlers/replay_handler.go`<br>`handlers/replay_visibility_test.go`<br>`frontend/src/api/replay.ts`<br>`frontend/src/pages/ReplayWorkbenchPage/ReplayWorkbenchPage.tsx`<br>`frontend/src/pages/ReplayWorkbenchPage/ReplayTaskTable.tsx`<br>`frontend/src/pages/DashboardWorkbenchPage/DashboardWorkbenchPage.tsx` | 1. `ReplayTaskListQuery` 新增 `trigger_source`（校验 `MANUAL\|SINGLE_DEBUG\|GOLDEN_SUITE\|CI_GATE`，非法返 `400`）与 `arch_process_id`；<br>2. `ListTasks` / `GetTask` / `ListItems` / `GetItem` 对非管理员放宽为 `owner_id = ? OR trigger_source = 'CI_GATE'`，`/cancel` 与 `/rediff` 维持 owner 或 `contract_admin` 独占（越权返 `403`）；<br>3. `/replay` 新增 `trigger_source` 下拉与 URL 双向同步、`ReplayTaskTable` 增「触发来源」与「架构违规边」列；<br>4. 大盘 `RegressionDefenseCard` 新增跳转 `/replay?trigger_source=CI_GATE` 按钮 | `AC-02a` |
| **1.3 `/proto-docs` 黄金样本服务筛选与多样本切换** | `handlers/golden_suite_handler.go`<br>`handlers/golden_suite_handler_test.go`<br>`frontend/src/api/golden_suite.ts`<br>`frontend/src/pages/GoldenSuitesWorkbenchPage/GoldenSuitesWorkbenchPage.tsx`<br>`frontend/src/pages/ProtoSchemaWorkbenchPage/ServiceReferenceDocView.tsx` | 1. `ListGoldenSuites` 新增 `service_name` 参数（`EXISTS (... contract_golden_suite_items.service_name = ?)`），保留 `search` 原有语义；<br>2. `ServiceReferenceDocView`「关联黄金用例」改为 `/golden-suites?service_name=...`，方法卡片开放最多 5 条 `golden_samples` 切换器并附 `/golden-suites?search=<suite_code>` 直达链接；<br>3. `/golden-suites` 读取 URL `service_name` 并展示筛选标签与重置按钮 | `AC-04a` |

---

## 2. 自动化验收标准 (`AC-01`, `AC-02a`, `AC-04a`)

1. `MenuAndLegacyRoutes.test.tsx` 断言两组新顺位与全部历史路由重定向全绿；`DiscoveryWorkbench.test.tsx` 断言无 Agent 空态渲染双引导卡片；
2. `handlers/replay_visibility_test.go` 断言普通用户可检索/查看 CI Token 触发的 `CI_GATE` 任务及明细、不可看他人私有任务，且对 `CI_GATE` 调用 `/cancel` 或 `/rediff` 返回 `403`；
3. `handlers/golden_suite_handler_test.go` 断言 `GET /api/golden-suites?service_name=...` 精准命中关联套件；`LivingProtoDocsPane.test.tsx` 与 `GoldenSuiteWorkbench.test.tsx` 验证多样本切换与服务过滤全绿；
4. `TEST_DB_DSN=... make test` 与 `make lint` 全绿通过。
