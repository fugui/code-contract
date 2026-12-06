# M60 作战卡：大盘收敛率卡片、站内通知联动与全链路端到端验收

- **里程碑编号**：`M60`
- **对应 ADR**：[`ADR-35` v1.1.0（业务仓 Proto 源码源头整改 Plan → Approve → Apply 与跨团队接口契约架构决策）](../05-adr/35-proto-source-remediation-and-plan-apply-governance-adr.md)
- **关联特性**：`F-59`
- **状态**：`✅ 已交付`
- **前置依赖**：`M59`（Phase 2 `/proto-remediation` 工作台与自动核销闭环已交付）

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-35` v1.1.0](../05-adr/35-proto-source-remediation-and-plan-apply-governance-adr.md) §3.1 与 §6.2，完成 Phase 3 收口交付：在治理大盘 `StaticComplianceCard` 增补「存量源码整改收敛率」指标区（严格保持 40+30+30 `HealthScore` 不变）；打通计划生成与自动核销两类站内通知（携带 `product_id` 深链切换产品）；编写端到端全链路验收测试（覆盖 `SC-38`）并完成文档归档。

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 3 / 60.1**<br>大盘「存量源码整改收敛率」聚合与前端卡片 | `internal/server/dashboard/overview.go`<br>`internal/server/dashboard/overview_test.go`<br>`frontend/src/types/dashboard.ts`<br>`frontend/src/pages/DashboardWorkbenchPage/{StaticComplianceCard,DashboardWorkbenchPage}.tsx` | 1. `StaticComplianceDTO` 新增 `remediation_convergence`（按 `product_id` 与可选 `subsystemID` 聚合每仓最新非 `SUPERSEDED` 计划的待确认、待修复、MR 进行中、已核销与收敛率）；<br>2. `StaticComplianceCard` 渲染收敛率指标与「前往源码整改工作台」跳转入口，40+30+30 主健康分零变动 | `dashboard/overview_test.go` & 前端 `DashboardWorkbench` 单测全绿 |
| **Phase 3 / 60.2**<br>站内通知与深链产品切换联动 | `internal/server/remediation/notifier.go`（新增）<br>`handlers/remediation_handler.go`<br>`internal/server/gitclient/compiler_pipeline.go` | 1. 解析仓库关联模块/子系统/产品祖先链 `owner_id`；<br>2. 计划生成含整改项时推送 `REMEDIATION_PLAN_GENERATED`；自动核销 `VERIFIED` 时推送 `REMEDIATION_PLAN_VERIFIED`，`LinkURL` 附带 `?plan_id=<id>&product_id=<pid>` 供 `NotificationBell` 无损切换产品直达 | `remediation` 通知触发与防越权单测全绿 |
| **Phase 3 / 60.3**<br>全链路 E2E 验收与 SDD 文档收口 | `e2e_remediation_test.go`（新增）<br>`docs/05-adr/35-*.md`<br>`docs/04-tasks/{01-roadmap.md,62-m60-*.md}` | 1. 完整端到端跑通 `SC-38`（双产品隔离 + `UNASSIGNED` 跳过 + 通知 + 祖先链审阅与豁免 + 冻结 + Token 防伪造 `X-Product-Id` + 字节 SHA 校验 + 幂等 `ExecutionReport` + 合入新 Commit 自动 `VERIFIED` + 大盘收敛率 + 重生成跳过已豁免）；<br>2. 更新 ADR-35 与路线图状态为已交付 | `make build && make lint && TEST_DB_DSN=... make test && make clean` 全绿 |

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

- **M60 Phase 3 交付**：`✅ 已交付`（大盘 `StaticComplianceCard` 存量整改收敛率与 `40+30+30` 健康分零侵入、祖先链 `owner_id` 生成/核销通知及 `product_id` 深链切换、`e2e_remediation_test.go` `SC-38` 与文档收口全部通过 `make build && make lint && TEST_DB_DSN=... make test` 全量验收）
