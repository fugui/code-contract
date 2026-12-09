# M69 作战卡：草稿态隔离、边界裂变转正与 SC-40 端到端闭环

- **里程碑编号**：`M69`（`ADR-39` Phase 3）
- **对应 ADR**：[`ADR-39` v0.2.0（基于录制 RPC 请求的 Schema 约束变异、派生黄金用例与双栏交互工坊架构决策）](../05-adr/39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md)
- **关联特性**：`F-24`、`F-25`、`F-27`、`F-61`（端到端场景 `SC-40`）
- **状态**：`✅ 已交付`
- **前置依赖**：`M68` 已交付。

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-39`](../05-adr/39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md) §2 (`D5`, `D6`)、§4.3 与 §7 Phase 3 规划，完成全栈 6 处 `item_status = 'ACTIVE'` 隔离防污染检查点、批量边界草稿生成/试跑/转正接口与前端草稿箱交互，并交付 `SC-40` 全链路端到端验收：

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 3 / 69.1**<br>全栈 6 处 `DRAFT` 隔离检查点 | `internal/server/diff/scheduler.go`<br>`handlers/gate_handler.go`<br>`internal/server/dashboard/overview.go`<br>`internal/server/topology/catalog.go`<br>`handlers/golden_suite_handler.go`<br>`handlers/mutation_drafts_handler_test.go` | 1. `ExecuteGoldenSuiteWithOptions` 与 `ExecuteGoldenSuiteSyncWithOptions` 仅加载 `item_status = 'ACTIVE'`；<br>2. `EvaluateGate` 仅统计 `item_status = 'ACTIVE'`；<br>3. `overview.go` 与 `catalog.go` 仅聚合 `item_status = 'ACTIVE'`；<br>4. `golden_suite_handler.go` 冗余 `ItemCount` 及 `service_name` 过滤仅计 `ACTIVE`，`GoldenSuiteDTO` 新增 `draft_item_count`。 | `TestDraftIsolation_SixCheckpoints_ZeroPollution` 全绿 |
| **Phase 3 / 69.2**<br>批量边界裂变、草稿试跑与转正 API | `handlers/mutation_workbench_handler.go`<br>`internal/server/diff/mutate_debug.go`<br>`handlers/routes.go`<br>`handlers/architecture_guard_test.go`<br>`handlers/mutation_drafts_handler_test.go` | 1. `POST /api/golden-suites/:id/items/:itemId/generate-drafts`：分析数值/串/数组边界与套件未覆盖枚举，批量生成合法帧 `DRAFT` 用例（事务行锁分配 `order_no`，不增 `ItemCount`）；<br>2. `POST /api/golden-suites/:id/execute-drafts`：仅执行选定 `DRAFT` 用例，强制 `TriggerSource = 'SINGLE_DEBUG'` 落库 `req_fingerprint`；<br>3. `PATCH /api/golden-suites/:id/items/batch-status`：转正/停用执行 D6 负责人/管理员 RBAC（越权返 `403`）与 D3 完整性检查（无基线且非合法断言返 `422`，支持传 `adopt_replay_task_id` 采纳）。 | `TestMutationDraftsAPI_Generate_ExecuteSingleDebug_AndBatchStatusRBAC` 全绿 |
| **Phase 3 / 69.3**<br>前端草稿箱与批量裂变交互 | `frontend/src/pages/GoldenSuitesWorkbenchPage/GoldenSuitesWorkbenchPage.tsx`<br>`frontend/src/pages/GoldenSuitesWorkbenchPage/GoldenSuiteDetailDrawer.tsx`<br>`frontend/src/api/mutation.ts`<br>`frontend/src/__tests__/MutationDraftsM69.test.tsx` | 1. 套件列表展示 `draft_item_count` 待审阅草稿徽标；<br>2. 详情抽屉分签/过滤 `ACTIVE` / `DRAFT` / `DISABLED`；种子操作栏新增「⚡ 批量生成边界草稿」配置弹窗（`@code/common` `Modal`）；草稿箱支持多选「批量试跑草稿」「批量转正为生效」「批量停用」。 | `MutationDraftsM69.test.tsx`、`make lint` 全绿 |
| **Phase 3 / 69.4**<br>`SC-40` 全链路 E2E 与文档收口 | `e2e_adr39_mutation_test.go`<br>`docs/05-adr/39-*.md`<br>`docs/04-tasks/01-roadmap.md`<br>`docs/01-features/01-feature-matrix.md`<br>`docs/README.md` | 1. 编写 `TestSC40_RecordedRpcMutationToDraftPromotionEndToEnd` 串联 Phase 1 ~ Phase 3 全部关键路径；<br>2. 同步 `ADR-39` 状态为 `✅ Implemented` 及全量 SDD 文档交付状态。 | `TestSC40_RecordedRpcMutationToDraftPromotionEndToEnd` 与全量 `make lint && TEST_DB_DSN=... make test && make build` 全绿 |

---

## 2. 自动化验收命令基线

```bash
make lint
TEST_DB_DSN="host=127.0.0.1 port=5432 user=postgres password=<PWD> dbname=postgres sslmode=disable" make test
make test-db-gc
make build && make clean-bin
```

---

## 3. 准出验收标准 (Exit Gate / AC)

1. 套件包含 `DRAFT` 用例时，`CI_GATE`、标准回归、大盘健康分与服务目录覆盖统计均 100% 排除 `DRAFT`。
2. 批量试跑草稿记录 `TriggerSource = 'SINGLE_DEBUG'` 不影响大盘健康分；仅模块/子系统负责人或 `contract_admin` 可将达标草稿转为 `ACTIVE`。
3. `SC-40` 端到端测试与全仓 `make lint`、`make test`、`make build` 100% 零警告通过。
