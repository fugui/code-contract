# M58 作战卡：契约冻结、C/D 类数据模型、Wave 1 L1 整改引擎与控制面 API

- **里程碑编号**：`M58`
- **对应 ADR**：[`ADR-35` v1.1.0（业务仓 Proto 源码源头整改 Plan → Approve → Apply 与跨团队接口契约架构决策）](../05-adr/35-proto-source-remediation-and-plan-apply-governance-adr.md)
- **关联特性**：`F-59`
- **状态**：`✅ 已交付`
- **前置依赖**：`M53` ~ `M57`（`ADR-36` 全产品域隔离与 `code-bench` 只读 SSOT 已交付）

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-35` v1.1.0](../05-adr/35-proto-source-remediation-and-plan-apply-governance-adr.md) §5~§6，完成 Phase 1 后端底座：新增 C/D 类控制面 4 表、实现严格遵循 7 条 L1 硬护栏与单文件 `protocompile/parser` 语法门禁的整改引擎（`internal/server/remediation`），以及支持祖先链 `owner_id` 审批、豁免沉淀、不可变冻结与分产品 `X-Remediation-Token` 鉴权的控制面 REST API。

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 1 / 58.1**<br>C/D 类数据模型与架构门禁 | `models/remediation.go`（新增）<br>`models/notification.go`<br>`models/db.go`<br>`models/architecture_guard_test.go`<br>`models/remediation_test.go`（新增） | 1. 新增 C 类 `RemediationPlan` (`contract_remediation_plans`)、`ProductRemediationToken` (`contract_product_remediation_tokens`) 与 D 类 `RemediationItem` (`contract_remediation_items`)、`RemediationExecution` (`contract_remediation_executions`)；<br>2. 严禁向 `architecture_elements` 建物理外键，纳入 `OwnModels()` 与 `BusinessTableNames()`（48 张自有表）；<br>3. 扩展 `Notification` 常量供 M60 使用 | `models/architecture_guard_test.go` & `models/remediation_test.go` 全绿 |
| **Phase 1 / 58.2**<br>Wave 1 L1 整改引擎与顺序补丁合成 | `internal/server/remediation/types.go`（新增）<br>`internal/server/remediation/rules_l1.go`（新增）<br>`internal/server/remediation/generator.go`（新增）<br>`internal/server/remediation/service.go`（新增）<br>`internal/server/remediation/remediation_test.go`（新增） | 1. 严格实现 `REM-L1-001`~`REM-L1-007`（含硬护栏：仅补 `proto2`、`is_uservice_source` 跳过 `REM-L1-003`、不改 `import` 路径、不删 `./`、相同修饰符才去重 `import`、仅完全相等才去重 `package`）；<br>2. 排除 Wave 1 禁改项（如 `NORM-003/004/006/007` 与 R8 隔离项进入 `manual_findings`）；<br>3. 第一道 `protocompile/parser` 单文件语法预检 + `ApplyApprovedItemsToFile` 与独立回放 `ApplyPlanItemPatch` 字节 SHA 100% 一致；<br>4. 跳过 `UNASSIGNED` 隔离仓、尊重 `ExemptFiles`/`DisabledRules`、支持审批与冻结快照不可变 | `remediation_test.go` 覆盖全部 L1 规则/护栏/回放一致性/`UNASSIGNED` 过滤全绿 |
| **Phase 1 / 58.3**<br>分产品 Token、祖先链 RBAC 与 REST API | `handlers/settings.go`<br>`handlers/remediation_auth.go`（新增）<br>`handlers/remediation_handler.go`（新增）<br>`handlers/routes.go`<br>`handlers/architecture_guard_test.go`<br>`handlers/remediation_handler_test.go`（新增） | 1. 新增 `/api/admin/remediation-token/rotate` & `DELETE /api/admin/remediation-token` 及 `/api/admin/settings` 状态回显；<br>2. `RemediationAuthGuard` 常量时间比对 `X-Remediation-Token` 并派生可信 `product_id`（拒绝 Query 传 Token）；<br>3. 注册 `/api/remediation/plans*` 6 个接口，按 `architecture_elements` 祖先链 `owner_id` 判定审批/冻结权限（`contract_admin` 禁代批 L2），跨产品 IDOR 返 `404`，冻结后变更返 `409`，回执按 `(plan_id, execution_id)` 幂等 | `remediation_handler_test.go` & `architecture_guard_test.go` 全绿 |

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

- **M58 Phase 1 交付**：`✅ 已交付`（4 表模型与架构守卫、Wave 1 L1 引擎与 `protocompile/parser` 单文件语法门禁、分产品 `X-Remediation-Token` 与祖先链 `owner_id` RBAC 全部通过 `make build && make lint && TEST_DB_DSN=... make test` 全量验收）
