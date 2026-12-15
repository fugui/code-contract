# ADR-35：业务仓 Proto 源码源头整改（Plan → Approve → Apply）与跨团队接口契约架构决策

- **文档编号**：`35-proto-source-remediation-and-plan-apply-governance-adr.md`
- **文档版本**：v1.2.0
- **日期**：`2026-12-07`
- **决策状态**：`Partially Superseded`
- **条款调整**　保留审批、外部执行和核销流程。共享仓按文件确定整改责任，涉及多个子系统时分组生成计划，见 [ADR-41](./41-arch-tree-repo-scoping-and-product-version-branch-contract-adr.md)。
- **关联交付记录**　[M58～M60](../04-tasks/02-archive/09-m58-m63-environments.md#m58)
- **关联特性**：`F-24`（开发静态规范检查与合标率）、`F-26`（MR 破坏性变更与影响面分析）、`F-32`（分层编译与依赖图）、`F-44`~`F-49`（共享 Git 缓存、Stage B 清理整顿、全池协调与四阶段契约流水线）
- **关联设计**：[`01-system-architecture.md`](../02-design/01-system-architecture.md)、[`04-control-plane-and-web-console.md`](../02-design/04-control-plane-and-web-console.md)、[`05-database-schema.md`](../02-design/05-database-schema.md)、[`01-http-api-contract.md`](../03-api/01-http-api-contract.md)
- **演进关系**：
  - **前置硬依赖——严格后置于 [`ADR-36`](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md)（先全量实施 ADR-36 M53~M57，再启动本 ADR 实施）**：本 ADR 的全部数据模型、API、前端工作台、负责人权限判定与跨团队执行契约均直接构建在 ADR-36 的底座之上（全系统 `product_id` 强隔离、`code-bench` 只读 SSOT `architecture_elements` 与 `repositories.subsystem_id -> product_id`、分产品聚合目录树 `data/protos/products/<product_id>/` 及祖先链 `owner_id` 授权）。
  - **承接并延展 [`ADR-26`](./26-shared-git-cache-and-subsystem-proto-tree-adr.md)、[`ADR-27`](./27-proto-export-directory-and-normalization-governance-adr.md) 与 [`ADR-28`](./28-uservice-normalization-pg-flattening-and-compile-closure-adr.md)**：延续 `code-contract` 对 `code-bench` 业务代码仓“仅只读采集、严禁持有写凭据”的唯读边界；同时将 Stage B (`rule-normalizer/v2`) 与 Stage C+ (R7 自愈 / R8 隔离) 暴露出的存量源码问题，从“平台侧兜底清洗”前移为“分仓建议 → 业务确认 → 独立脚本源头整改”的治本闭环；
  - **扩展 [`ADR-29`](./29-proto-contract-pipeline-closure-and-ia-redesign-adr.md)、[`ADR-30`](./30-contract-library-and-three-lines-ia-adr.md) 与 [`ADR-32`](./32-five-lines-flywheel-ux-dual-gate-and-audit-traceability-adr.md)**：在「开发合规」分组补齐与「增量 MR/CI 门禁」对称的「存量源码整改」工作台，并在 `/proto-pipeline` 与 `/dashboard` 增加轻量联动入口。

### 修订记录

| 版本 | 日期 | 修订说明 |
| :--- | :--- | :--- |
| v1.0.0 | 2026-12-06 | 初稿：确立 Plan → Approve → Apply → Verify 治本架构、L1/L2/L3 可回写分级策略、控制台菜单与功能设计、三方团队 RACI 边界，以及《RemediationPlan & ExecutionReport 接口契约草案》（含第一批 L1 规则清单与防漂移硬规则）。 |
| **v1.1.0** | **2026-12-06** | **与 ADR-36 对齐修订**：<br>1. 正式确立**先全量实施 `ADR-36`（M53~M57）、再实施本 ADR** 的前置硬依赖顺序；<br>2. 全面接入 `product_id` 强隔离与 `code-bench` 只读 SSOT（以 `product_id` + `subsystem_element_id` / `subsystem_code` 替代旧 `service_group` 归属，`UNASSIGNED` 隔离仓不参与计划生成）；<br>3. 修订 `RemediationPlan v1` 契约、分产品 `remediation_executor` Token 鉴权、C/D 类数据模型归类与 `owner_id` 祖先链 RBAC 判定规则。 |
| **v1.2.0** | **2026-12-07** | **规则瘦身与低打扰策略收敛**：遵循“容许漏报、不打扰用户”原则（详见 [`07-proto-source-remediation-rules-policy.md`](../02-design/07-proto-source-remediation-rules-policy.md)）：<br>1. 删除 `NORM-007_PG_FLATTEN`（团队规范明确要求 `.proto` 放在 `pg/` 及子目录，由构建与清洗脚本处理）；<br>2. `NORM-006_USERVICE_DSL` 与 `NORM-004_DIRECTIVE_MACRO` 不再上报为人工待办，改为整文件静默跳过 L1 与单文件语法预检（杜绝连带误报 `L3_SYNTAX_PRECHECK_FAILED`，仅保留真实 `R8_QUARANTINE`）；<br>3. `SPEC-*` 静态规范仅保留白名单 `SPEC-FIELD_CASE_INSENSITIVE_UNIQUE`（L2 编译重定义硬伤），其余命名/注释/风格规则留在「规范与 MR 门禁」做增量约束。 |

---

## 1. 背景与核心设计理念（Plan → Approve → Apply → Verify）

### 1.1 现状痛点与动机

通过 [`ADR-26`](./26-shared-git-cache-and-subsystem-proto-tree-adr.md) ~ [`ADR-28`](./28-uservice-normalization-pg-flattening-and-compile-closure-adr.md) 建成的共享 Git 四阶段流水线，平台已能利用 Stage B（`rule-normalizer/v2`，规则 `NORM-001` ~ `NORM-007`）与 Stage C+（R7 编译自愈、R8 隔离）将 500+ 业务代码仓中大量不规范 `.proto` 清洗并收敛为可编译的契约描述集。然而“仅在平台侧兜底清洗”长期存在三方面局限：

1. **治标不治本，平台规则持续膨胀**：业务仓源码中的 BOM 头、CRLF、缺失 `syntax`、单引号/漏分号 `import`、重复声明等问题长期滞留，导致平台侧每接入新仓都要叠加维护正则与特判；
2. **源码与平台契约视图存在心理割裂**：平台内 `clean/` 与 `workspace/` 可编译通过，但业务研发打开自己仓库的 `.proto` 依然面对不规范写法，MR 门禁与日常阅读缺乏统一基线；
3. **跨仓架构债无法靠单向清洗消化**：如影子副本符号冲突（`shadow-symbol-collision`）、跨仓缺失依赖（`genuinely-missing`）及构建路径混乱，必须由业务仓 Owner 在源头拍板重构。

### 1.2 核心架构原则（解耦与唯读红线）

本 ADR 确立 **Plan → Approve → Apply → Verify** 四段式源头整改模式：

1. **严格维持 `code-contract` 对业务仓的只读边界**：延续 `ADR-27` §2.1 决策，`code-contract` **绝不申请业务仓 Git 写权限**，也不直接修改任何业务代码仓分支；
2. **只输出“确定性修改建议与确认单”，不越权拍板**：平台负责基于流水线真实产物生成分仓整改建议、精确 Diff 与结构化 `Confirmed Plan`；是否允许改动由业务仓 Owner 在控制台逐条或按规则批量确认；
3. **修改执行完全解耦给独立外部脚本/自动化修复团队**：由独立的自动化修复团队消费平台冻结的 `RemediationPlan` JSON，在隔离分支上校验 `file_blob_sha` 防漂移、应用批准项、本地预检语法并提交 MR/PR，最后回传 `ExecutionReport`；
4. **合入即自动核销，无需人工闭环**：业务 MR 合入主干后，`code-contract` 在下一轮 Git 同步与流水线执行中重新扫描最新 Commit，原建议条目不再复现时自动标记为 `VERIFIED`。

---

## 2. 可回写性分级策略（Writeback Policy：L1 / L2 / L3）与分波次演进

平台侧清洗规则的目标是“喂给标准 `protocompile` 编译”，而业务仓 `.proto` 同时是业务构建链（CMake / Makefile / `protoc -I`）与 C++ 生成代码（`*.pb.h` / `*.pb.cc`）的直接输入。因此**并非所有平台清洗规则都可以回写至业务源码**。所有规则与诊断必须经过 Writeback Policy 严格分级：

> **v1.2.0 规则落地收敛说明**：实际在线上生效的 L1/L2/L3 规则清单以 [`07-proto-source-remediation-rules-policy.md`](../02-design/07-proto-source-remediation-rules-policy.md) 为准。其中原规划的 `NORM-007_PG_FLATTEN` 已取消；`NORM-006`（uService）与 `NORM-004`（预处理/DOPHI 宏）转为内部静默跳过护栏不再上报待办；静态规范 `SPEC-*` 仅桥接白名单 `FIELD_CASE_INSENSITIVE_UNIQUE`。

### 2.1 三级可回写性分类矩阵

| 分级 | 定义与判定标准 | 对应现有平台规则 / 诊断来源 | 源码处理策略 |
| :--- | :--- | :--- | :--- |
| **L1：纯源码卫生** | **零语义变更、零构建影响、零线协议影响**；仅修正文件编码、换行与 Protobuf 明确语法表层瑕疵 | - `NORM-001`（剥离 UTF-8 BOM、CRLF/CR → LF）<br>- `NORM-002`（无 `syntax` 声明时显式补齐 `proto2`）<br>- `NORM-005` 纯语法子集（单引号改双引号、补全缺失 `;`、反斜杠 `\` → `/`）<br>- 同文件完全重复的 `import` 去重<br>- `NORM-003` 去重子集（同文件完全一致的重复 `package` 去重） | **允许自动回写（Wave 1 默认纳入）** |
| **L2：构建 / 契约语义相关** | 修改可能影响业务仓 `protoc -I` 搜索路径、C++ `#include "*.pb.h"` 路径、C++ `namespace` 或 Protobuf `full_name`（破坏性变更） | - `NORM-005` 跨目录/别名路径重写（含 `ImportRewrites` / R7 `AUTO_FIX_IMPORT_REWRITE`）<br>- `NORM-007` 去 `/pg` 目录扁平化<br>- `NORM-003` 改写 `package` 标识符（替换 `-`/`/` 等非法字符）<br>- R7 `AUTO_FIX_UNUSED_IMPORT_STRIP`（删除疑似未用 `import`）、`AUTO_FIX_ADD_IMPORT`、`AUTO_FIX_SWAP_BAD_DEP` | **默认禁止 Wave 1 自动回写**：<br>- 未用 `import` 剥离需业务确认后归入 **Wave 2**；<br>- 路径/`package`/构建重构归入 **Wave 3** 专项治理 |
| **L3：平台兼容型 / 架构债** | 属于业务自有代码生成器的合法扩展输入，或属于跨仓架构冲突/缺依赖问题，平台单方面改写必然导致业务构建失败或越权 | - `NORM-006`（uService DSL 转标准 `proto service`）<br>- `NORM-004`（剥离 `#include`/`#ifdef`/`DOPHI_DECLARE_MESSAGE` 等 C/C++ 预处理指令与宏）<br>- R8 隔离项：`shadow-symbol-collision`、`genuinely-missing`、`unresolved-alias`、`cascade-victim` | **严禁自动回写源码**：<br>- 报告中归类为 `MANUAL_ONLY`（人工待办项），展示根因中文摘要与影响面，引导业务侧人工重构或由平台配置豁免 |

### 2.2 分波次推进路线（Wave 1 ~ Wave 3）

为避免“大杂烩 MR”导致业务方难以 Review 甚至拒签，整改建议按波次隔离下发：

- **Wave 1（纯源码卫生清扫）**：仅包含 L1 规则（`REM-L1-001` ~ `REM-L1-007`）。单仓变动可预测、几乎零构建回归风险，适合作为首批全量铺开与自动化试点的突破口。
- **Wave 2（低风险无害清理）**：在 Wave 1 流程验证顺畅后引入，针对确认零引用且缺失的无效 `import`（`AUTO_FIX_UNUSED_IMPORT_STRIP`）以及业务方已确认废弃的重复/影子副本清理，仍需业务 Owner 逐条或按仓审阅批准。
- **Wave 3（结构与构建协同治理）**：针对 L2 项（统一 `import` 基准路径、剥离 `/pg` 层级对齐、不规范 `package` 命名重构及公共基础库抽离），需要业务仓同步调整 CMake/Makefile 与 C++ 引用代码，作为专项治理项目逐仓推进，不在日常批量自动化脚本中盲目改写。

---

## 3. 控制台信息架构、菜单落点与功能设计

### 3.1 菜单落点与多工作台联动

遵循 [`ADR-30`](./30-contract-library-and-three-lines-ia-adr.md) 确立的「两条主线 + 独立开发合规线」信息架构（[`frontend/src/menu.ts`](../../frontend/src/menu.ts)）：

1. **主阵地（放在「开发合规」分组，不放进「契约入库流水线」）**：
   - `/proto-pipeline` 面向平台管理员运维入库状态，业务负责人日常不会进入该页面；
   - 将源码整改主工作台置于「开发合规」分组下，与现有的 `规范与 MR 门禁`（`/proto-governance`）、`CI 回归门禁`（`/ci-gates`）并列，形成 **“增量提交卡点 + 存量源码清债”** 的对称闭环：
     - **正式目标路由**：新增菜单项 **`源码整改建议`（`/proto-remediation`）**。
     - **轻量过渡可选方案**：若首期暂不改动宿主机 `remoteEntry.js` 侧边栏菜单项数，可先作为 [`ProtoGovernanceWorkbenchPage`](../../frontend/src/pages/ProtoSchemaWorkbenchPage/ProtoGovernanceWorkbenchPage.tsx) 下的新增子页签（`gov_tab=remediation`）灰度上线，流程验证成熟后再升格为独立菜单。

2. **三处轻量联动入口（均运行在 ADR-36 顶栏全局「产品/系统（`product_id`）」上下文中，避免能力重复建设）**：
   - **契约入库流水线（`/proto-pipeline`）**：在 `清理整顿 (normalize)` 与 `全池协调 (reconcile)` 阶段结果区提供 **「生成/刷新本批次整改建议」** 触发入口，将当前选定产品（`product_id`）下发现的清洗与隔离问题直接转成仓级整改报告。
   - **治理大盘（`/dashboard`）**：在 [`StaticComplianceCard`](../../frontend/src/pages/DashboardWorkbenchPage/StaticComplianceCard.tsx) 中增补 **「存量源码整改收敛率」** 指标卡（按当前 `product_id` 聚合展示待确认、已批准待修复、MR 进行中、已合入核销占比）。
   - **站内通知（[`NotificationBellPopover`](../../frontend/src/components/NotificationBell/NotificationBellPopover.tsx)）**：新整改报告生成时向对应业务仓负责人发送携带 `product_id` 的通知；MR 合入且平台完成自动核销后推送闭环通知；用户点击深链跳转时同步切换目标产品上下文。

### 3.2 工作台四大核心功能模块

1. **仓级整改总览列表（管理员 & 业务 Owner 共享视图，运行于当前选定 `product_id` 上下文）**
   - 在当前选定产品（`product_id`）域内，支持按 `code-bench` 逻辑子系统（`subsystem_element_id`）、业务代码仓、负责人、波次（`WAVE_1`/`WAVE_2`/`WAVE_3`）、风险分级（`L1`/`L2`/`L3`）与生命周期状态筛选；
   - **未归属仓过滤规则（对齐 `ADR-36` Q1）**：处于 `ADR-36` `UNASSIGNED` 隔离池（`repositories.subsystem_id IS NULL`）的代码仓不纳入产品整改计划生成，待在 `code-bench` 补齐子系统归属并纳入产品流水线后再生成建议；
   - 每行清晰展示：基线 `base_commit_sha`（若平台已拉取到更新的仓 HEAD，高亮提示 **「源码已演进，建议刷新基线」**）、各等级问题计数（`L1` 可自动修正数 / `L2` 构建相关数 / `L3` 人工待办数）、审批进度（待审阅 / 部分批准 / 已冻结）以及修复执行状态（未派发 / MR 进行中 + MR 链接 / 已核销 `VERIFIED` / 已过期）。
   - 管理员支持在当前产品域内按仓或按子系统批量发起波次报告生成。

2. **单仓整改审阅与确认工作区（面向业务团队）**
   - **按规则聚合审阅**：默认先按规则分组折叠（例如 `REM-L1-001 剥离 UTF-8 BOM (42 处)`、`REM-L1-003 显式补齐 proto2 语法头 (18 处)`），允许业务负责人对 L1 零风险规则**按组一键全选批准**，也支持展开到具体文件逐条审阅。
   - **双栏 Diff 预览与影响面标签**：复用现有 Diff 视图交互（参考 [`ProtoCommitDiffView.tsx`](../../frontend/src/pages/ProtoSchemaWorkbenchPage/ProtoCommitDiffView.tsx)），展示改前/改后精确源码行级 Diff、触发规则 ID、中文原因说明以及风险提示标签（如 `零语义变更`、`仅文件卫生` vs `人工待办`）。
   - **细粒度审批与拒签沉淀**：
     - 对每条可执行建议支持 **`批准 (APPROVED)`**、**`拒绝 (REJECTED，需填写理由)`**、**`暂缓 (DEFERRED)`**；
     - **关键联动**：当业务 Owner 拒绝某条建议时，可勾选 **「将此文件/规则加入本仓永久豁免」**，平台自动将豁免条目回写至该仓治理配置（`RepoNormalizeConfig` 中的 `ExemptFiles` / `DisabledRules`），避免后续波次重复扫描和反复打扰。
   - **冻结生成不可变确认单（`Confirm`）**：业务负责人审阅完毕点击「确认并冻结方案」，系统生成带唯一 `plan_id`、`plan_version`、`base_commit_sha`、各文件 `file_blob_sha` 与 `expected_final_blob_sha` 的只读快照；**任何后续修改需生成新版本 Plan，禁止篡改已冻结内容**。
   - **离线评审导出**：支持一键导出单仓 Markdown 审阅报告供团队内部评审，但最终确认签字必须在平台内完成以保证审计留痕与 SHA 冻结。

3. **确认单交付与执行回执面板（面向自动化修复团队与审计）**
   - **双通道交付**：支持界面人工下载 `remediation-plan.json`，同时提供标准 REST API 供自动化修复脚本按状态（`APPROVED` / `PARTIALLY_APPROVED`）定时或事件驱动拉取；
   - **执行回执追踪**：在确认单详情抽屉中展示自动化脚本回传的每次执行记录（执行时间、脚本版本、分支名、MR/PR 直达链接、成功应用条目数、因漂移/语法检查跳过的条目清单与原因）；
   - **自动闭环核销**：MR 合入目标分支后，待平台同步最新 Commit 并重跑解析检查，原 `APPLIED` 条目若不再触发对应规则，状态自动推进为 **`VERIFIED`**。

4. **RBAC 权限隔离（沿用系统角色体系）**

| 角色 | 权限范围 | 明确禁止事项 |
| :--- | :--- | :--- |
| **平台管理员 (`contract_admin`)** | 配置可回写白名单与波次策略、在当前产品域内发起全仓/分批建议生成、查看产品收敛率、管理分产品自动化服务账号 Token | 不越权替代业务 Owner 点击批准高风险（L2）修改 |
| **业务仓 / 子系统负责人** | 审阅归属仓库的建议报告、执行 `Approve / Reject / Defer`、提交豁免配置、冻结 `Confirmed Plan`（授权依据遵循 `ADR-36` §6.4，沿 `code-bench` `architecture_elements` 祖先链实时判定 `owner_id == currentUser.ID`） | 无权修改平台全局规则分级策略；无权跨产品访问或审批 |
| **自动化修复服务账号 (`remediation_executor`)** | 采用分产品隔离凭据（参照 `ADR-36` `contract_product_ci_tokens` 模式，由服务 Token 派生可信 `product_id` 定域，详见 §5.5），仅允许只读拉取本产品已冻结（`APPROVED` / `PARTIALLY_APPROVED`）的 `RemediationPlan` JSON，并上报 `ExecutionReport` | **无审批/冻结权**、无权写入治理配置与豁免列表、严禁跨产品拉取或回传 |

---

## 4. 三方团队配合关系（RACI、五步闭环与质量兜底）

### 4.1 职责边界切分

| 团队 | 核心职责（Owns） | 明确边界（Does NOT Own） |
| :--- | :--- | :--- |
| **平台团队（`code-contract`）** | 1. 维护 L1/L2/L3 规则分级与可回写策略；<br>2. 准确生成分仓 Diff 建议与单文件 `protocompile` 语法预检；<br>3. 提供审阅确认工作台、JSON 契约 API、通知提醒与合入后自动核销度量。 | **不持有业务仓写权限**；不直接向业务仓推送提交或合入 MR；不替业务 Owner 拍板破坏性变更。 |
| **业务团队（业务仓 Owner）** | 1. 在平台审阅确认本仓建议（批量批准 L1、拒绝/豁免特例）；<br>2. Review 自动化团队提交的整改 MR、关注业务仓自身 CI 构建结果并完成合入；<br>3. 排期消化 L3 人工待办项（如消除跨仓重复定义、补齐缺失依赖）。 | 无需自行编写批量脚本修改 `.proto`；无需手工逐个更新平台整改工单状态。 |
| **自动化修复团队（独立脚本）** | 1. 严格按 `RemediationPlan v1` 契约消费已冻结确认单；<br>2. 执行前强制校验文件 `file_blob_sha` 防漂移，仅修改 `decision == APPROVED` 的条目；<br>3. 在独立分支改码、运行本地语法检查、发起 MR 并指派业务 Owner；<br>4. 向平台回传 `ExecutionReport v1`（含分支、MR URL、应用/跳过明细）。 | **严禁自行扩展或修改未批准的规则/文件**；严禁直接 push 主分支或跳过 MR Review 自动合入。 |

### 4.2 五步端到端协作闭环

```mermaid
sequenceDiagram
    autonumber
    participant P as "平台团队 (code-contract)"
    participant B as "业务团队 (仓 Owner)"
    participant E as "自动化修复团队 (独立脚本)"
    participant G as "业务 Git 仓 & CI"

    P->>P: "1. 按 product_id 隔离扫描已绑 subsystem_id 仓，生成 Wave 建议 (含 Diff 与 L1/L2/L3 分级)"
    P-->>B: "站内通知 (带 product_id)：新整改报告待审阅"
    B->>P: "2. 审阅 Diff，批准/拒绝/豁免，冻结生成 Confirmed Plan"
    E->>P: "3. 持产品 Token 拉取本产品已确认 Plan JSON (GET /api/remediation/plans)"
    E->>G: "校验目标文件 blob_sha，切分支应用 APPROVED 项并跑语法检查"
    E->>G: "创建治理分支与 MR/PR (指派业务 Owner)"
    E->>P: "回传 ExecutionReport (MR 链接、已应用与漂移跳过清单)"
    G->>B: "4. 业务 CI 编译通过 + 平台 MR 门禁校验"
    B->>G: "Review 并合入 MR 到目标分支"
    G-->>P: "5. 平台下一轮同步最新 Commit"
    P->>P: "复检原条目不再触发 -> 自动核销为 VERIFIED"
```

### 4.3 质量责任三段式兜底与试点推进

1. **三段式质量兜底**：
   - **第一道（平台侧）**：所有可自动修正的 `ChangeItem` 在生成阶段必须经过纯 Go `protocompile/parser` 单文件语法验证，保证建议本身不引入语法错；
   - **第二道（自动化脚本侧）**：应用修改后在本地临时工作区执行一次语法校验并对比 `expected_final_blob_sha`，若不匹配或引入错误则中止提交 MR 并通过 `ExecutionReport` 报失败原因；
   - **第三道（业务仓侧）**：任何自动改码必须走标准 MR 流程，经过业务仓自身的 CMake/Makefile 全量编译与 `code-contract` MR 门禁双重验证后才由业务 Owner 合入。
2. **试点策略**：首期仅开放 **Wave 1（L1 纯源码卫生）**，选取 2~3 个典型业务仓跑通“平台出单 → 业务确认 → 独立脚本提 MR → 业务合入 → 平台自动核销”全链路，固化契约与 MR 模板后再分批推广。

---

## 5. 《RemediationPlan & ExecutionReport 接口契约草案》（v1）

平台与自动化修复团队之间**不共享数据库，不耦合实现语言**，仅通过以下两份版本化 JSON 契约（及配套只读/回执 HTTP API）协作。

### 5.1 第一批（Wave 1 / L1）可回写规则清单

Wave 1 仅开放以下 **7 条确定性 L1 规则**，所有规则均源自现有 `rule-normalizer/v2` 中“零语义变更、零构建路径改变”的最小安全子集：

| 整改规则 ID | 映射平台既有规则 | 规则名称 | 确定性修正动作 | 强约束与安全护栏 |
| :--- | :--- | :--- | :--- | :--- |
| **`REM-L1-001`** | `NORM-001`（BOM 子集） | 剥离 UTF-8 BOM 头 | 移除文件起始处的 `\xEF\xBB\xBF` 字节序列 | 仅移除文件头部 3 字节 BOM；不改变文件内部任何字符编码或中文注释。 |
| **`REM-L1-002`** | `NORM-001`（EOL 子集） | 统一行尾换行符为 LF | 将 `\r\n`（CRLF）及孤立 `\r`（CR）统一替换为 `\n`（LF） | 保持逻辑行内容与空行数量 100% 不变。 |
| **`REM-L1-003`** | `NORM-002`（保守子集） | 缺失 `syntax` 时补齐 `proto2` | 当文件未声明 `syntax = "...";` 时，在文件头注释/BOM 之后插入 `syntax = "proto2";` | **硬护栏**：Protobuf 规范缺省即 `proto2`，**仅允许补 `syntax = "proto2";`，严禁猜测并写入 `proto3`**；若文件属于 uService DSL（`is_uservice_source == true`），禁止触发此规则。 |
| **`REM-L1-004`** | `NORM-005`（语法子集） | `import` 引号与分号规范化 | 将 `import 'foo.proto'` 单引号改为双引号 `"foo.proto"`；为缺失末尾 `;` 的 `import` 行补全 `;` | 仅修正引号与分号语法格式，**绝不修改引号内部的导入路径字符串**。 |
| **`REM-L1-005`** | `NORM-005`（分隔符子集） | `import` 路径分隔符归一化 | 将 `import` 路径中的 Windows 反斜杠 `\` 统一替换为 POSIX `/` | 仅做字符 `\` → `/` 替换，不删减前导 `./`（除非后续单独评审），不做跨目录重映射。 |
| **`REM-L1-006`** | `NORM-005`（去重子集） | 同文件重复 `import` 去重 | 当同一文件内存在多行指向**完全相同规范路径**的 `import` 时，保留首次出现行并删除后续重复行 | 仅在目标路径字符串（含规范化分隔符后）完全一致时去重；若修饰符不同（如 `import public` 与普通 `import`）不自动删除。 |
| **`REM-L1-007`** | `NORM-003`（去重子集） | 同文件完全一致的重复 `package` 去重 | 当同一文件内出现多行完全相同的 `package foo.bar;` 声明时，保留首行并移除后续冗余声明 | **硬护栏**：仅在多次声明的 `package` 名称**完全相等**时去重；若存在两个不同的 `package` 冲突或非法字符（如 `-`/`/`），严禁自动改名，交由人工处理。 |

**Wave 1 显式排除项（禁止出现在自动化可执行条目中）**：
- `NORM-003` 修改 `package` 标识符本身（改变 C++ `namespace` 与协议全限定名）；
- `NORM-004` 剥离 `#include`/`#ifdef`/DOPHI 宏（业务生成器依赖）；
- `NORM-005` 跨路径重写（`ImportRewrites` / 唯一 basename 重写，可能破坏 `protoc -I`）；
- `NORM-006` uService DSL 转标准 `proto service`；
- `NORM-007` 去 `/pg` 目录扁平化与仓内文件移动；
- `AUTO_FIX_UNUSED_IMPORT_STRIP` / `AUTO_FIX_ADD_IMPORT` / `AUTO_FIX_SWAP_BAD_DEP`（延至 Wave 2/3）。

---

### 5.2 `RemediationPlan v1` JSON 契约（平台 → 自动化修复团队）

- **Schema 标识**：`proto-remediation-plan/v1`
- **编码与完整性**：UTF-8 JSON；冻结时计算整体校验和 `checksum_sha256`（或对 `items` 规范化序列化后摘要），自动化脚本拉取后须先校验契约版本与状态。

#### 5.2.1 顶层结构定义

| 字段路径 | 类型 | 必填 | 说明 |
| :--- | :--- | :---: | :--- |
| `schema_version` | string | 是 | 固定值 `"proto-remediation-plan/v1"` |
| `product_id` | uint64 | 是 | 归属产品 `architecture_elements.id`（`type='product'`，与 `repo.product_id` 一致） |
| `plan_id` | string | 是 | 全局唯一确认单 ID（如 `"remp_01JEX9K2..."`） |
| `plan_version` | integer | 是 | 同仓同波次递增版本号（从 `1` 开始） |
| `wave` | string | 是 | 波次枚举：`WAVE_1` \| `WAVE_2` \| `WAVE_3` |
| `status` | string | 是 | 计划状态：`DRAFT` \| `IN_REVIEW` \| `APPROVED` \| `PARTIALLY_APPROVED` \| `SUPERSEDED` \| `EXPIRED` \| `VERIFIED`；**自动化脚本仅消费 `APPROVED` 或 `PARTIALLY_APPROVED`** |
| `generated_at` | string (RFC3339) | 是 | 建议生成时间 |
| `confirmed_at` | string (RFC3339) | 条件 | 当 `status` 为 `APPROVED` / `PARTIALLY_APPROVED` 时必填，表示业务冻结时间 |
| `confirmed_by` | string | 条件 | 冻结确认的业务负责人账号/标识 |
| `expires_at` | string (RFC3339) | 是 | 确认单有效期上限（建议默认 `confirmed_at + 14 天`） |
| `repo` | object | 是 | 目标代码仓元数据与 Git 基线锚点（见下表） |
| `policy` | object | 是 | 执行策略与防漂移门禁阈值（见下表） |
| `summary` | object | 是 | 统计摘要：`total_items`、`approved_auto_fix_count`、`rejected_count`、`manual_only_count` |
| `file_targets` | array\<object\> | 是 | 按文件聚合的终态锚点，每项含 `file_path`、`base_blob_sha`、`expected_final_blob_sha`、`approved_item_ids` |
| `items` | array\<object\> | 是 | 原子变更条目数组（`ChangeItem`，见 5.2.3） |
| `manual_findings` | array\<object\> | 否 | L2/L3 人工待办清单（供展示与 MR 附注参考，脚本禁止修改代码） |

#### 5.2.2 `repo` 与 `policy` 对象字段

| 字段路径 | 类型 | 必填 | 说明 |
| :--- | :--- | :---: | :--- |
| `repo.platform_repo_id` | uint64 | 是 | `code-bench` 仓库唯一 ID |
| `repo.name` | string | 是 | 仓库名称（如 `"order-service"`） |
| `repo.product_id` | uint64 | 是 | 所属产品 ID（`architecture_elements.id`，`type='product'`） |
| `repo.product_code` | string | 是 | 所属产品编码（`architecture_elements.identifier`，如 `"TRADE_PLATFORM"`） |
| `repo.subsystem_element_id` | uint64 | 是 | 所属子系统元素 ID（`repositories.subsystem_id`） |
| `repo.subsystem_code` | string | 是 | 所属子系统编码（`architecture_elements.identifier`，取代原 `service_group`，如 `"trade-core"`） |
| `repo.git_url` | string | 是 | 仓库克隆地址（HTTPS/SSH 规范 URL，不含凭据） |
| `repo.target_branch` | string | 是 | 目标主干/基准分支（如 `"main"` 或 `"master"`） |
| `repo.base_commit_sha` | string (40位hex) | 是 | 生成本计划时扫描的 Git Commit SHA |
| `policy.branch_prefix` | string | 是 | 建议创建的整改分支前缀（如 `"chore/proto-remediation"`） |
| `policy.drift_abort_ratio` | number | 是 | 单仓漂移跳过熔断阈值（如 `0.30`，超过 30% 文件发生漂移则中止提 MR 并上报重算） |
| `policy.require_syntax_check` | boolean | 是 | 默认 `true`；修改后必须在本地运行 Proto 语法预检 |
| `policy.commit_message_template` | string | 否 | 建议的 Git Commit 标题模板 |

> **归属与隔离约束（对齐 `ADR-36`）**：仅在 `code-bench` 中已绑定 `repositories.subsystem_id` 且成功派生有效 `product_id` 的仓库才允许生成 `RemediationPlan`（`UNASSIGNED` 隔离池仓库直接跳过）；Plan 中的清洗输入与 Diff 基线取自 `ADR-36` 分产品聚合目录 `data/protos/products/<product_id>/`。

#### 5.2.3 `ChangeItem`（`items[]` 元素）字段定义

| 字段名 | 类型 | 必填 | 说明 |
| :--- | :--- | :---: | :--- |
| `item_id` | string | 是 | 确定性条目 ID（同仓同规则同文件位置保持稳定，便于跨版本去重与核销） |
| `rule_id` | string | 是 | 规则编号（如 `"REM-L1-001"`） |
| `risk_level` | string | 是 | 风险分级：`L1_HYGIENE` \| `L2_BUILD_IMPACT` \| `L3_MANUAL_ONLY` |
| `auto_fixable` | boolean | 是 | 是否允许自动化脚本应用；Wave 1 中仅 L1 项为 `true` |
| `file_path` | string | 是 | 仓库内相对路径（POSIX `/` 分隔，如 `"pg/order/v1/order.proto"`） |
| `file_blob_sha` | string (40位hex) | 是 | 生成本计划时该文件的 Git 对象 SHA-1（`git hash-object` / `git ls-tree` 值） |
| `apply_order` | integer | 是 | 同文件内多条目的确定性应用顺序（如 `10` BOM → `20` EOL → `30` syntax → `40` import/package） |
| `line_range` | object | 否 | 原始影响行号区间 `{ "start": 1, "end": 3 }` |
| `reason` | string | 是 | 面向研发的中文原因说明 |
| `patch_format` | string | 是 | 补丁格式：`UNIFIED_DIFF` \| `RULE_OP`（推荐优先携带 `UNIFIED_DIFF`，辅助结构化参数 `rule_op` 处理不可见字符如 BOM/CRLF） |
| `unified_diff` | string | 条件 | 标准 Unified Diff 文本（`patch_format == UNIFIED_DIFF` 时必填） |
| `rule_op` | object | 条件 | 确定性原子操作描述（如 `{ "op": "STRIP_UTF8_BOM" }`、`{ "op": "NORMALIZE_EOL_LF" }`，用于解决纯文本 Diff 难以无损表达 BOM/CRLF 的问题） |
| `decision` | string | 是 | 业务审批结论：`PENDING` \| `APPROVED` \| `REJECTED` \| `DEFERRED`；**脚本仅应用 `APPROVED`** |
| `decision_by` | string | 否 | 审批人账号 |
| `decision_at` | string (RFC3339) | 否 | 审批时间 |
| `reject_reason` | string | 否 | 拒绝原因（当 `REJECTED` 时填写） |

#### 5.2.4 `RemediationPlan v1` JSON 示例

```json
{
  "schema_version": "proto-remediation-plan/v1",
  "product_id": 1001,
  "plan_id": "remp_01JEX9K2M4P8Q7R6S5T4V3W2X1",
  "plan_version": 1,
  "wave": "WAVE_1",
  "status": "PARTIALLY_APPROVED",
  "generated_at": "2026-12-06T09:30:00Z",
  "confirmed_at": "2026-12-06T11:15:00Z",
  "confirmed_by": "zhangsan",
  "expires_at": "2026-12-20T11:15:00Z",
  "repo": {
    "platform_repo_id": 1042,
    "name": "order-service",
    "product_id": 1001,
    "product_code": "TRADE_PLATFORM",
    "subsystem_element_id": 1012,
    "subsystem_code": "trade-core",
    "git_url": "https://git.example.internal/trade-core/order-service.git",
    "target_branch": "main",
    "base_commit_sha": "8f3c2a1b9d4e5f60718293a4b5c6d7e8f9012345"
  },
  "policy": {
    "branch_prefix": "chore/proto-remediation",
    "drift_abort_ratio": 0.30,
    "require_syntax_check": true,
    "commit_message_template": "chore(proto): apply wave-1 hygiene remediation ({plan_id})"
  },
  "summary": {
    "total_items": 3,
    "approved_auto_fix_count": 2,
    "rejected_count": 1,
    "manual_only_count": 1
  },
  "file_targets": [
    {
      "file_path": "pg/order/v1/order.proto",
      "base_blob_sha": "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
      "expected_final_blob_sha": "99887766554433221100ffeeddccbbaa11223344",
      "approved_item_ids": ["remi_001", "remi_002"]
    }
  ],
  "items": [
    {
      "item_id": "remi_001",
      "rule_id": "REM-L1-001",
      "risk_level": "L1_HYGIENE",
      "auto_fixable": true,
      "file_path": "pg/order/v1/order.proto",
      "file_blob_sha": "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
      "apply_order": 10,
      "line_range": { "start": 1, "end": 1 },
      "reason": "移除文件头 UTF-8 BOM (EF BB BF)，避免部分解析器首行识别异常",
      "patch_format": "RULE_OP",
      "rule_op": { "op": "STRIP_UTF8_BOM" },
      "decision": "APPROVED",
      "decision_by": "zhangsan",
      "decision_at": "2026-12-06T11:14:20Z"
    },
    {
      "item_id": "remi_002",
      "rule_id": "REM-L1-003",
      "risk_level": "L1_HYGIENE",
      "auto_fixable": true,
      "file_path": "pg/order/v1/order.proto",
      "file_blob_sha": "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
      "apply_order": 30,
      "line_range": { "start": 1, "end": 1 },
      "reason": "文件缺失 syntax 声明，显式补齐 syntax = \"proto2\";（零语义变更）",
      "patch_format": "UNIFIED_DIFF",
      "unified_diff": "--- a/pg/order/v1/order.proto\n+++ b/pg/order/v1/order.proto\n@@ -1,3 +1,5 @@\n+syntax = \"proto2\";\n+\n package trade.order.v1;\n \n import \"common/base.proto\";\n",
      "decision": "APPROVED",
      "decision_by": "zhangsan",
      "decision_at": "2026-12-06T11:14:20Z"
    },
    {
      "item_id": "remi_003",
      "rule_id": "REM-L1-004",
      "risk_level": "L1_HYGIENE",
      "auto_fixable": true,
      "file_path": "pg/order/v1/legacy.proto",
      "file_blob_sha": "b2c3d4e5f60718293a4b5c6d7e8f901234567890",
      "apply_order": 40,
      "line_range": { "start": 4, "end": 4 },
      "reason": "import 声明使用单引号且缺失末尾分号",
      "patch_format": "UNIFIED_DIFF",
      "unified_diff": "--- a/pg/order/v1/legacy.proto\n+++ b/pg/order/v1/legacy.proto\n@@ -3,3 +3,3 @@\n package trade.order.v1;\n-import 'common/old.proto'\n+import \"common/old.proto\";\n",
      "decision": "REJECTED",
      "decision_by": "zhangsan",
      "decision_at": "2026-12-06T11:14:50Z",
      "reject_reason": "该文件下个迭代整体下线"
    }
  ],
  "manual_findings": [
    {
      "finding_id": "manf_001",
      "rule_id": "R8_GENUINELY_MISSING",
      "risk_level": "L3_MANUAL_ONLY",
      "file_path": "pg/order/v1/order.proto",
      "message": "依赖文件缺失：全平台所有仓库均未找到 ext/deleted_type.proto，需业务确认是否替换或下线"
    }
  ]
}
```

---

### 5.3 防漂移与幂等执行规范（6 条硬规则）

自动化修复脚本在应用任何 `RemediationPlan` 时，必须严格遵守以下 6 条硬约束：

1. **文件级 Git `blob_sha` 强校验（防代码漂移）**
   - 脚本拉取目标分支最新 `HEAD` 后，对每个涉及修改的文件计算当前 Git blob SHA（`git hash-object <file>`）。
   - 若 `current_blob_sha != item.file_blob_sha` 且 `current_blob_sha != file_target.expected_final_blob_sha`，判定为源码已发生并发演进：**立即跳过该文件全部待应用条目，状态上报 `SKIPPED_DRIFT`**，严禁使用模糊上下文（fuzzy patch）强行合并。
2. **同文件多条目确定性合并且校验 `expected_final_blob_sha`**
   - 当同一文件存在多个 `APPROVED` 条目（例如先去 BOM、再改 LF、再插 `syntax`），平台在冻结确认单时即按 `apply_order` 升序逐个应用所有 `APPROVED` 项并计算出准确的 `expected_final_blob_sha`；
   - 脚本应用完同一文件的所有批准条目后，**必须比对结果文件哈希与 `expected_final_blob_sha`**；若不一致，说明补丁串行叠加异常或编码处理有偏差，须回滚该文件并标记 `FAILED_CHECKSUM_MISMATCH`。
3. **幂等已达标识别（`ALREADY_COMPLIANT`）**
   - 若目标分支当前文件 `current_blob_sha == file_target.expected_final_blob_sha`（例如业务研发已手工先行修复），脚本标记为 `ALREADY_COMPLIANT` 并计入幂等成功，不产生空变更。
4. **权限过滤与分支铁律**
   - 脚本**只能**执行同时满足 `decision == "APPROVED"` 且 `auto_fixable == true` 的条目；
   - 必须从目标分支最新 `HEAD` 检出独立治理分支（推荐命名：`chore/proto-remediation-<wave>-<plan_id_short>`），**严禁直接 push 主分支、严禁 `git push --force`**。
5. **改后本地语法门禁（Fail-Closed）**
   - 当 `policy.require_syntax_check == true` 时，脚本在提交 Commit 前须对本次修改的所有 `.proto` 文件执行单文件语法解析验证（`protoc` / `protocompile` 语法模式）；若任何修改后文件引入新语法错误，**中止提 MR**，状态置为 `FAILED_SYNTAX_CHECK`。
6. **过期窗口与高漂移率熔断**
   - 若当前时间已超过 `expires_at`，脚本拒绝执行并上报 `EXPIRED`；
   - 若实际执行中发生 `SKIPPED_DRIFT` 的文件占比超过 `policy.drift_abort_ratio`（默认 30%），脚本应中止本轮 MR 提交（避免提一个残缺不全的 MR），在回执中建议平台基于最新 Commit 重新生成建议。

---

### 5.4 `ExecutionReport v1` JSON 契约（自动化修复团队 → 平台）

- **Schema 标识**：`proto-remediation-execution/v1`
- **幂等性要求**：每次执行生成唯一 `execution_id`，平台接口按 `(plan_id, execution_id)` 做幂等落库，允许网络超时重试回传；同时控制面强制校验 `plan.product_id == ctx.ProductID`，跨产品越权上报直接熔断返回 `404`/`403`。

#### 5.4.1 顶层与明细字段定义

| 字段路径 | 类型 | 必填 | 说明 |
| :--- | :--- | :---: | :--- |
| `schema_version` | string | 是 | 固定值 `"proto-remediation-execution/v1"` |
| `execution_id` | string | 是 | 本次脚本运行的全局唯一幂等 ID（如 `"exec_20261206_001"`） |
| `plan_id` | string | 是 | 对应的 `RemediationPlan.plan_id` |
| `plan_version` | integer | 是 | 对应的 `RemediationPlan.plan_version` |
| `executor` | object | 是 | 执行器元数据：`{ "name": "proto-autofix-bot", "version": "1.0.0", "run_url": "..." }` |
| `started_at` / `finished_at` | string (RFC3339) | 是 | 起止时间戳 |
| `status` | string | 是 | 整体状态枚举：<br>- `MR_CREATED`（已提 MR，含全量或部分应用）<br>- `NO_OP_COMPLIANT`（全部文件均已提前达标，无需提 MR）<br>- `ABORTED_DRIFT`（超过漂移熔断阈值，未提 MR）<br>- `ABORTED_EXPIRED`（Plan 已过期，未执行）<br>- `FAILED`（拉仓、语法检查或提 MR 失败） |
| `head_commit_sha_at_run` | string (40位hex) | 是 | 脚本执行时目标分支的实际最新 `HEAD` SHA |
| `git_branch` | string | 条件 | 成功创建分支时必填 |
| `commit_sha` | string (40位hex) | 条件 | 成功提交代码后必填 |
| `mr_url` | string | 条件 | 创建 MR/PR 后必填 |
| `mr_id` | string | 条件 | 仓库托管平台 MR/PR 编号 |
| `summary` | object | 是 | 计数：`applied`、`already_compliant`、`skipped_drift`、`failed` |
| `item_results` | array\<object\> | 是 | 逐条目执行明细，每项含：<br>- `item_id`、`file_path`<br>- `status`：`APPLIED` \| `ALREADY_COMPLIANT` \| `SKIPPED_DRIFT` \| `SKIPPED_NOT_APPROVED` \| `FAILED_CHECKSUM_MISMATCH` \| `FAILED_SYNTAX_CHECK`<br>- `actual_blob_sha_before` / `actual_blob_sha_after`、`message` |

#### 5.4.2 `ExecutionReport v1` JSON 示例

```json
{
  "schema_version": "proto-remediation-execution/v1",
  "execution_id": "exec_01JEXD4R9T0M2N3P4Q5R6S7T8V",
  "plan_id": "remp_01JEX9K2M4P8Q7R6S5T4V3W2X1",
  "plan_version": 1,
  "executor": {
    "name": "proto-autofix-worker",
    "version": "1.2.0",
    "run_url": "https://ci.example.internal/autofix/runs/88421"
  },
  "started_at": "2026-12-06T12:00:02Z",
  "finished_at": "2026-12-06T12:00:19Z",
  "status": "MR_CREATED",
  "head_commit_sha_at_run": "8f3c2a1b9d4e5f60718293a4b5c6d7e8f9012345",
  "git_branch": "chore/proto-remediation-wave1-01JEX9K2",
  "commit_sha": "4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f70",
  "mr_url": "https://git.example.internal/trade-core/order-service/-/merge_requests/412",
  "mr_id": "412",
  "summary": {
    "applied": 2,
    "already_compliant": 0,
    "skipped_drift": 0,
    "failed": 0
  },
  "item_results": [
    {
      "item_id": "remi_001",
      "file_path": "pg/order/v1/order.proto",
      "status": "APPLIED",
      "actual_blob_sha_before": "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
      "actual_blob_sha_after": "99887766554433221100ffeeddccbbaa11223344",
      "message": "OK"
    },
    {
      "item_id": "remi_002",
      "file_path": "pg/order/v1/order.proto",
      "status": "APPLIED",
      "actual_blob_sha_before": "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
      "actual_blob_sha_after": "99887766554433221100ffeeddccbbaa11223344",
      "message": "OK"
    }
  ]
}
```

---

### 5.5 配套控制面 HTTP API 契约草案（预留）

#### 产品上下文与 `remediation_executor` 鉴权隔离规则（对齐 `ADR-36` §6.2）

1. **全路由强制产品域隔离**：全部 `/api/remediation/*` 路由均挂载 `ProductContextMiddleware`；所有按 `:plan_id` 读写资源的接口强制追加 `WHERE product_id = ctx.ProductID` 跨产品 IDOR 守卫。
2. **分产品机器凭据定域（`remediation_executor`）**：自动化修复脚本通过分产品专属机器凭据（Header `X-Remediation-Token`，参照 `ADR-36` `contract_product_ci_tokens`「1 产品 1 Token + SHA-256 摘要常量时间比对」模式）认证；认证通过后由服务端直接从 Token 记录派生可信 `product_id` 注入上下文（不信任调用方伪造 `X-Product-Id`）。若单一修复 Worker 需服务多产品，只需配置各产品 Token 列表逐产品轮询拉取与回传即可，确保零跨产品串流。

| 方法与路径 | 调用方角色 | 核心职责 |
| :--- | :--- | :--- |
| `POST /api/remediation/plans/generate` | `contract_admin` | 在当前 `product_id` 产品域内，按仓库范围（单仓/子系统/全产品已归属仓）与 `wave` 生成或刷新 `DRAFT` 整改计划 |
| `GET /api/remediation/plans` | 全角色（按产品上下文与权限过滤） | 在当前 `product_id` 产品域内分页查询确认单列表；支持 `?status=APPROVED,PARTIALLY_APPROVED&wave=WAVE_1` 供自动化脚本按产品 Token 定域轮询待执行任务 |
| `GET /api/remediation/plans/:plan_id` | 管理员 / 仓 Owner / `remediation_executor` | 校验 `product_id` 归属后返回完整的 `RemediationPlan v1` JSON；支持 `?format=markdown` 导出人类可读评审报告 |
| `POST /api/remediation/plans/:plan_id/decisions` | 业务仓 Owner（祖先链 `owner_id` 鉴权） | 在当前 `product_id` 域内批量或逐条更新 `items[].decision`（`APPROVED` / `REJECTED` / `DEFERRED`），支持附带 `add_repo_exempt: true` 沉淀豁免 |
| `POST /api/remediation/plans/:plan_id/confirm` | 业务仓 Owner（祖先链 `owner_id` 鉴权） | 在当前 `product_id` 域内校验审批状态、重算各文件 `expected_final_blob_sha` 并冻结为不可变 `APPROVED` / `PARTIALLY_APPROVED` 确认单 |
| `POST /api/remediation/plans/:plan_id/executions` | `remediation_executor`（产品 Token 定域） / 管理员 | 校验 `plan.product_id == ctx.ProductID` 后幂等接收 `ExecutionReport v1`（按 `execution_id` 去重），更新确认单修复进度并保存 MR 链接 |

---

## 6. 预留数据模型边界与分期演进路线

### 6.1 数据模型（严格遵守 `ADR-01` `contract_` 表前缀与 `ADR-36` §3.5 产品域隔离规范）

后续实施时严格按 [`ADR-36`](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) §3.5 分类体系新增以下控制面表（严禁向 `code-bench` 共享表 `architecture_elements` 建物理外键，且全部纳入 `BusinessTableNames()` 与 `models/architecture_guard_test.go` 守卫）：

- **C 类（显式 `product_id NOT NULL` 产品域隔离表）**：
  - `contract_remediation_plans`：记录 `product_id`（`NOT NULL`）、`subsystem_element_id`（软引用 `architecture_elements.id`）、`plan_id`、`git_repo_id`、`plan_version`、`wave`、`status`、`base_commit_sha`、`confirmed_by`、`confirmed_at`、`expires_at`、`plan_snapshot_json`（冻结后的完整 JSON 归档，保证读回 100% 一致），并建立 `(product_id, git_repo_id, wave, plan_version)` 唯一约束；
  - `contract_product_remediation_tokens`：分产品自动化修复机器凭据表（与 `contract_product_ci_tokens` 对称，存储 `product_id`、`token_sha256`、`token_hint`、`rotated_by`、`rotated_at`；实施期亦可评估统一为泛化的分产品机器凭据模型）。
- **D 类（经 `plan_id` 外键隐式继承产品域表）**：
  - `contract_remediation_items`：拆解单仓条目（`plan_id`、`item_id`、`rule_id`、`risk_level`、`file_path`、`file_blob_sha`、`apply_order`、`decision`、`verify_status`），支持按规则聚合查询、拒签豁免联动与合入后自动核销；
  - `contract_remediation_executions`：记录外部自动化脚本上报的 `ExecutionReport v1`（`plan_id`、`execution_id` 唯一索引防重、`status`、`git_branch`、`mr_url`、`report_json`）。

### 6.2 分期实施路线

> **前置实施顺序硬门禁**：**须等待 [`ADR-36`](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) 全部里程碑（M53 ~ M57）实施并验收完成后，再启动本 ADR 的编码落地**。在 ADR-36 实施期间，仅可并行完成本 ADR 的三方联合评审，以及自动化修复团队基于 `RemediationPlan v1` / `ExecutionReport v1` Mock JSON 的离线脚本开发准备。

1. **Phase 1（ADR-36 验收后启动：契约冻结与 Wave 1 引擎）**：三方评审定稿本 ADR 契约；在 ADR-36 产品隔离底座与 `data/protos/products/<product_id>/` 目录树上，实现基于 `RuleBasedNormalizer` + L1 Writeback Policy 的计划生成器、C/D 类数据模型、分产品 `remediation_executor` Token 鉴权及 `/api/remediation/*` 控制面接口。
2. **Phase 2（审阅确认工作台与试点联调）**：前端直接挂接 ADR-36 顶栏全局「产品/系统」切换器，交付 `/proto-remediation` 工作台、祖先链 `owner_id` 审批鉴权与豁免沉淀联动；与自动化修复团队在 2~3 个已归属试点仓完成 `MR_CREATED` → 合入 → 自动 `VERIFIED` 全链路联调。
3. **Phase 3（波次扩展与大盘收敛）**：接入分产品治理大盘 `StaticComplianceCard` 收敛率卡片与带 `product_id` 深链的通知提醒，并按实际业务反馈审慎评估 Wave 2（无害清理）与 Wave 3（L2 构建协同治理）推进节奏。
