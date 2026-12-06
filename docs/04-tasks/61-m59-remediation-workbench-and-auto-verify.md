# M59 作战卡：源码整改工作台 (`/proto-remediation`)、合入后自动核销闭环与流水线联动

- **里程碑编号**：`M59`
- **对应 ADR**：[`ADR-35` v1.1.0（业务仓 Proto 源码源头整改 Plan → Approve → Apply 与跨团队接口契约架构决策）](../05-adr/35-proto-source-remediation-and-plan-apply-governance-adr.md)
- **关联特性**：`F-59`
- **状态**：`✅ 已交付`
- **前置依赖**：`M58`（Phase 1 数据模型、L1 引擎与控制面 API 已交付）

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-35` v1.1.0](../05-adr/35-proto-source-remediation-and-plan-apply-governance-adr.md) §1.2、§3 与 §4.2，完成 Phase 2 全栈交付：实现 Git 同步后置自动复检核销闭环（`VERIFIED`）；上线「开发合规」分组下的 `/proto-remediation` 源码整改工作台（总览表、基线漂移提示、按规则分组审阅与 Diff 预览、豁免沉淀、不可变冻结导出与执行回执追踪）；打通 `/proto-pipeline` 生成入口与 `/admin/settings` 机器 Token 管理卡片。

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 2 / 59.1**<br>合入后自动核销闭环与同步后置钩子 | `internal/server/remediation/verifier.go`（新增）<br>`internal/server/remediation/verifier_test.go`（新增）<br>`internal/server/gitclient/compiler_pipeline.go` | 1. 实现 `VerifyPlansForRepo`：校验过期计划、使用最新源码重新运行 L1 检测，已达标/不再触发条目自动置 `VERIFIED`，全部批准条目核销时推进计划为 `VERIFIED`；<br>2. 在 `compiler_pipeline.go` 单仓同步更新后以 best-effort 方式挂载复检钩子 | `verifier_test.go` 验证 `MR_CREATED` → 新 Commit 同步 → `VERIFIED` 及部分修复/未修复边界 |
| **Phase 2 / 59.2**<br>前端菜单路由与 `/proto-remediation` 工作台 | `frontend/src/menu.ts` & `App.tsx`<br>`frontend/src/types/remediation.ts`（新增）<br>`frontend/src/api/remediation.ts`（新增）<br>`frontend/src/pages/ProtoRemediationWorkbenchPage/{ProtoRemediationWorkbenchPage.tsx,RemediationPlanDetailDrawer.tsx,ProtoRemediationWorkbenchPage.css,index.ts}`（新增） | 1. 「开发合规」菜单新增 `/proto-remediation`（6 组 16 项），路由支持 `?plan_id=` 深链穿透；<br>2. 总览台账响应 `ProductContext` 切换，支持子系统/仓/波次/等级/状态筛选、标准 `15/25/50/100` 分页及基线 Commit 漂移提示；<br>3. 详情抽屉（`<Drawer>` + `useConfirm`）支持按规则分组折叠与组内全选批准、`ProtoCommitDiffView` 双栏 Diff、逐条批准/拒绝（必填理由 + 写入永久豁免）/暂缓、冻结快照、导出 Markdown/JSON 与执行回执追踪 | `ProtoRemediationWorkbench.test.tsx` & `MenuAndLegacyRoutes.test.tsx` 全绿；Overlay & 主题 Token 零违例 |
| **Phase 2 / 59.3**<br>`/proto-pipeline` 与 `/admin/settings` 联动 | `frontend/src/pages/ProtoPipelineWorkbenchPage/{StageNormalizePane,StageReconcilePane}.tsx`<br>`frontend/src/pages/AdminSettingsPage.tsx`<br>`frontend/src/__tests__/AdminSettingsPage.test.tsx` | 1. `/proto-pipeline` 阶段 ②/③ 结果区新增管理员「生成/刷新本批次整改建议」按钮与跳转；<br>2. `/admin/settings` 新增当前产品 `X-Remediation-Token` 轮换/吊销卡片 | `AdminSettingsPage.test.tsx` & `ProtoPipelineWorkbenchPage.test.tsx` 全绿 |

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

- **M59 Phase 2 交付**：`✅ 已交付`（同步后自动核销闭环 `VerifyPlansForRepo` 与 `compiler_pipeline.go` 钩子、`/proto-remediation` 源码整改工作台、流水线与系统设置 `X-Remediation-Token` 联动全部通过 `make build && make lint && TEST_DB_DSN=... make test` 全量验收）
