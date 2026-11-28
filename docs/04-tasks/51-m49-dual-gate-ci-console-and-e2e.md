# M49 作战卡：双闸门台账 (`contract_ci_gate_runs`)、`/ci-gates` 控制台与 ADR-32 归档 (`ADR-32 Phase 3`)

- **里程碑编号**：`M49`
- **对应 ADR**：[`ADR-32`（五线活体契约飞轮动线校准、双闸门可视拉通、破坏性变更 MR 溯源与黄金用例反向滋养）](../05-adr/32-five-lines-flywheel-ux-dual-gate-and-audit-traceability-adr.md)
- **对应特性**：`F-58`
- **对应验收场景**：`SC-37`（覆盖 `AC-02b`）
- **状态**：`⏳ 待实施`
- **前置依赖**：`M48`（`⏳ 待实施`）

---

## 1. 作战目标与 TDD 任务矩阵

补齐运行态 CI 门禁台账持久化、前置拦截态留痕、主控重启 `RUNNING` 对账及独立 `/ci-gates` 控制台，完成与设计态 `/proto-governance` 的双闸门完整对齐：

| 子任务 | 修改目标文件 | 核心设计要点 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **3.1 表 #44 `CIGateRun` 与 `EvaluateGate` 全态落库** | `models/ci_gate.go`<br>`models/db.go`<br>`handlers/gate_handler.go`<br>`handlers/gate_evaluate_test.go`<br>`internal/server/hub/manager.go` | 1. 新建 `models.CIGateRun`（`contract_ci_gate_runs`）及 9 态 CHECK（`RUNNING\|PASSED\|GATED_VIOLATION\|GATED_BREAKING_DIFF\|GATED_ENV_NOT_READY\|GATED_ENV_BUSY\|SUITE_NOT_FOUND\|REJECTED\|ERROR`）与 `reject_code`；加入 `BusinessTableNames()`（位于 `GoldenSuite`/`ReplayTask` 之前）；<br>2. `EvaluateGate` 绑定与必填校验通过后立即落库 `RUNNING`，`defer` 回写所有前置拦截与终态评估及可选调用上下文（`caller_repo`/`caller_commit_sha`/`caller_mr_iid`/`pipeline_url`），HTTP 状态码与响应体零破坏；<br>3. `hub.ReconcileStaleCIGateRuns` / `ServerRecoveryPipeline` 重启时将遗留 `RUNNING` 对账为 `ERROR` | `AC-02b` |
| **3.2 只读门禁台账 API 与 Anti-IDOR** | `handlers/ci_gate_run_handler.go`<br>`handlers/ci_gate_run_handler_test.go`<br>`handlers/routes.go`<br>`handlers/arch_proto_agent_test.go` | 1. 新增 `GET /api/ci-gate-runs` 与 `GET /api/ci-gate-runs/:id`（标准分页与状态/进程/Agent/关键字检索）；<br>2. `SHARED` 环境流水对全部已认证用户可见，指向 `PRIVATE` Agent 的 `SCOPE_NOT_SHARED` 等拒绝流水仅该 Agent owner 与 `contract_admin` 可见 | `AC-02b` |
| **3.3 `/ci-gates` 双闸门控制台与 `/replay?task_id=` 穿透** | `frontend/src/menu.ts`<br>`frontend/src/App.tsx`<br>`frontend/src/__tests__/MenuAndLegacyRoutes.test.tsx`<br>`frontend/src/types/ci_gate.ts`<br>`frontend/src/api/ci_gate.ts`<br>`frontend/src/pages/CIGatesWorkbenchPage/`<br>`frontend/src/pages/ReplayWorkbenchPage/ReplayWorkbenchPage.tsx`<br>`frontend/src/__tests__/ReplayWorkbenchADR31.test.tsx` | 1. 「开发合规」增设平级菜单 `CI 回归门禁 (/ci-gates)`，形成 6 组 15 项；<br>2. `/ci-gates` 展示多态徽标、`reject_code`、调用方上下文与 `MarkdownReport` 凭证抽屉，提供穿透链接 `/replay?trigger_source=CI_GATE&task_id=<id>`；<br>3. `/replay` 支持 URL `task_id` 自动拉取并打开 `ReplayReportDrawer` | `AC-02b` |
| **3.4 全仓验收、文档归档与单二进制构建验证** | `docs/05-adr/32-*.md`<br>`docs/04-tasks/01-roadmap.md`<br>`docs/01-features/01-feature-matrix.md`<br>`docs/README.md` | 归档 `ADR-32` 与 `M47~M49` 状态为 `Implemented` / `✅ 已交付`，核对 `cmd/agent/deps_test.go` 九包防腐与 `Non-Goals`，完成全量测试构建 | `AC-01` ~ `AC-04` |

---

## 2. 自动化验收标准 (`AC-02b`)

1. 模拟 `503 GATED_ENV_NOT_READY`、`503 GATED_ENV_BUSY`、`404 SUITE_NOT_FOUND`、`403 REJECTED/SCOPE_NOT_SHARED`、`400 PROCESS_NOT_MOUNTED`/`SUITE_EMPTY`、`422 GATED_VIOLATION`/`GATED_BREAKING_DIFF`、`200 PASSED`，`contract_ci_gate_runs` 均准确留痕且 HTTP 响应逐字节兼容；JSON 解析失败不落库；
2. `PRIVATE` Agent 拒绝流水对第三方普通用户隐藏且详情返 `403`；主控重启对账将遗留 `RUNNING` 转为 `ERROR`；
3. `MenuAndLegacyRoutes.test.tsx`（6 组 15 项）、`CIGatesWorkbenchPage.test.tsx` 与 `ReplayWorkbenchADR31.test.tsx`（`task_id` 穿透）全绿；
4. `TEST_DB_DSN=... make test`、`make lint`、`make build && make clean` 全绿通过。
