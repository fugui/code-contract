# M48 作战卡：破坏性变更七态异步 MR 溯源、黄金覆盖率反向滋养与大盘零评估校准 (`ADR-32 Phase 2`)

- **里程碑编号**：`M48`
- **对应 ADR**：[`ADR-32`（五线活体契约飞轮动线校准、双闸门可视拉通、破坏性变更 MR 溯源与黄金用例反向滋养）](../05-adr/32-five-lines-flywheel-ux-dual-gate-and-audit-traceability-adr.md)
- **对应特性**：`F-57`
- **对应验收场景**：`SC-36`（覆盖 `AC-03`、`AC-04b`）
- **状态**：`⏳ 待实施`
- **前置依赖**：`M47`（`⏳ 待实施`）

---

## 1. 作战目标与 TDD 任务矩阵

补齐非阻断破坏性变更与设计态 MR 门禁的客观归因纽带，并将黄金用例覆盖率与权威回归态反向投射至契约库、目录雷达与治理大盘（严格守住 `O(1)` 零 `bytea` 查询与 `40+30+30` 健康分公式）：

| 子任务 | 修改目标文件 | 核心设计要点 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **2.1 `BreakingChangeEvent` 模型扩展、SHA 抄录与事务后异步钩子** | `models/breaking_audit.go`<br>`models/db.go`<br>`internal/server/decoder/breaking.go`<br>`internal/server/decoder/registry.go`<br>`internal/server/gitclient/workspace_publisher.go`<br>`cmd/server/main.go` | 1. 扩展 `from_commit_sha`/`to_commit_sha`、七态 `attribution_status`（CHECK 约束）、`attribution_summary`、`attributed_at`、`primary_mr_run_id`（`ON DELETE SET NULL`）、`primary_mr_iid`、`related_mr_run_ids` 及存量 SHA 幂等回填；<br>2. 补齐 `models.BusinessTableNames()`（位于 `MRCheckRun` 之前）；<br>3. `persistBreakingChangeObservation` 事务内仅零 I/O 抄录 SHA；`decoder.Registry` 新增 `SetBreakingObservedHook` 在事务提交并 `Reload()` 后异步驱动归因 | `AC-03` |
| **2.2 七态异步 MR 归因引擎 & 重算 API** | `internal/server/gitclient/breaking_attribution.go`<br>`internal/server/gitclient/breaking_attribution_test.go`<br>`handlers/breaking_audit_handler.go`<br>`handlers/routes.go`<br>`handlers/proto_breaking_test.go`<br>`frontend/src/pages/ProtoSchemaWorkbenchPage/BreakingAuditWorkbenchPane.tsx` | 1. 共享 Git 缓存以 `gitsync.LockShared` 仅包裹 Git 命令，完成后即释锁写库；<br>2. 严格区分 `UNATTRIBUTED` / `PIPELINE_OR_DEP_CHANGE`（同 SHA 或 `git log --first-parent -m` 未触及 Bundle proto）/ `MANUAL_ROLLBACK`（`merge-base --is-ancestor`）及四源 IID 解析下的 `MR_FAILED_MERGED > DIRECT_PUSH_SUSPECTED > MR_OVERRIDDEN > MR_PASSED_UNDETECTED`；<br>3. 新增管理员 `/reattribute` 与 `/reattribute-batch`（`P2` 审计）及 `attribution_status` 过滤；前端展示溯源结论徽标、短 SHA 与 `gov_tab=mr-gates&runId=` 穿透 | `AC-03` |
| **2.3 契约库与目录黄金覆盖率 `O(1)` 零 `bytea` 聚合** | `internal/server/protodoc/extractor.go`<br>`internal/server/protodoc/extractor_service.go`<br>`internal/server/protodoc/protodoc_test.go`<br>`internal/server/topology/catalog.go`<br>`internal/server/topology/catalog_test.go`<br>`handlers/catalog_handler.go`<br>`frontend/src/pages/ProtoSchemaWorkbenchPage/ServiceReferenceDocView.tsx`<br>`frontend/src/pages/ProtoSchemaWorkbenchPage/UnifiedCatalogPane.tsx`<br>`frontend/src/pages/ProtoSchemaWorkbenchPage/ProtoCatalogWorkbenchPage.tsx` | 1. `protodoc` 服务/方法增补 `golden_coverage` 与 `latest_regression_status`；<br>2. `catalog` 增补 `golden_suite_count`/`golden_item_count`/`golden_method_coverage`/`latest_regression_status` 及 `golden_filter=UNPROTECTED_CLAIMED`；<br>3. 新增聚合逻辑严格限制 `<= 2` 条 `GROUP BY`/`DISTINCT ON` SQL 且零 `raw_*_packet` `bytea` 读取；顺修 `/proto-catalog?service_name=` 透传 | `AC-04b` |
| **2.4 治理大盘终态校准与零评估显性化** | `internal/server/dashboard/overview.go`<br>`handlers/dashboard_handler_test.go`<br>`frontend/src/types/dashboard.ts`<br>`frontend/src/pages/DashboardWorkbenchPage/DashboardWorkbenchPage.tsx`<br>`frontend/src/pages/DashboardWorkbenchPage/__tests__/DashboardWorkbench.test.tsx` | 1. `replayTasks30d` 过滤 `result_status <> ''` 与 `lifecycle_state <> 'CANCELLED'` 并按 `created_at DESC, id DESC` 排序；<br>2. 保持 `40+30+30` 健康分公式及 `PassRate30d=1.0` 兼容不变，新增 `has_evaluations_30d`、`active_golden_suite_count`、`golden_covered_services`、`golden_service_coverage_ratio`；<br>3. `has_evaluations_30d == false` 时 `ActionHints` 末尾提示“未经验证的满分”，前端显示「暂无评估」、「未验证」与「黄金套件服务覆盖率」磁贴 | `AC-04b` |

---

## 2. 自动化验收标准 (`AC-03`, `AC-04b`)

1. `internal/server/gitclient/breaking_attribution_test.go` 覆盖 Squash Merge (`MR_OVERRIDDEN`)、多提交 Merge Commit、同 SHA/未触及 proto (`PIPELINE_OR_DEP_CHANGE`)、历史回滚 (`MANUAL_ROLLBACK`)、多 MR 优先级（`MR_FAILED_MERGED > DIRECT_PUSH_SUSPECTED > MR_OVERRIDDEN > MR_PASSED_UNDETECTED`）与缓存缺失非阻断容错 (`UNATTRIBUTED`)；
2. `protodoc_test.go` 与 `catalog_test.go` 通过 SQL 回调计数器断言覆盖率聚合 SQL `<= 2` 条且零 `bytea` 列投影；
3. `dashboard_handler_test.go` 断言在途任务不计入阻断、既有 `40+30+30` 断言全绿、`evalCount == 0` 输出 `has_evaluations_30d == false` 与行动提示；
4. `TEST_DB_DSN=... make test` 与 `make lint` 全绿通过。
