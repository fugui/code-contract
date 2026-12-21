# ADR-45　用户友好编号展示策略（全流程编号语义消歧）

- **决策状态**：`Accepted`
- **决策日期**：2026-12-21
- **适用范围**：`code-contract` 全站 Web 控制台（录制、调用链、重放、黄金套件、用例变异、事件解剖）以及面向用户的后端校验/建议警告文案。

## 1. 背景与问题

随着录制批次、调用链时序泳道、契约事件注入、黄金用例套件与变异工作台的演进，界面中多类编号长期共用裸 `#<数字>` 符号，导致排障与评审时极易混淆：

1. **同一符号多重语义**：`#` 同时被用于会话捕获序号 `seq_no`（[RpcRecordTable.tsx](../../frontend/src/pages/CallChainWorkbenchPage/RpcRecordTable.tsx)）、数据库主键 `record_id` / `suite_item_id`（[ReplayTaskCreatorModal.tsx](../../frontend/src/pages/ReplayWorkbenchPage/ReplayTaskCreatorModal.tsx)、[EventAnatomyDrawer.tsx](../../frontend/src/components/PacketAnatomyDrawer/EventAnatomyDrawer.tsx)）、时序泳道局部步骤号 `step_index`（[SequenceSwimlaneCanvas.tsx](../../frontend/src/pages/CallChainWorkbenchPage/SequenceSwimlaneCanvas.tsx)）、协议流水号 `SNO`（[CaseMutationWorkbenchDrawer.tsx](../../frontend/src/components/CaseMutationWorkbench/CaseMutationWorkbenchDrawer.tsx)）及 0-based Mock 索引（[ScopedMockEditorTab.tsx](../../frontend/src/components/CaseMutationWorkbench/ScopedMockEditorTab.tsx)）。
2. **字段与标签错位**：[BusinessSummaryBar.tsx](../../frontend/src/components/PacketAnatomyDrawer/BusinessSummaryBar.tsx) 曾将 `recordId` 错误标为「流水号 (SNO)」，与专家模式下的 `commHead.snoDec` 不一致。
3. **跨视图无法互认**：同一条记录在勾选表格、契约事件注入计划、后端建议引擎警告、事件解剖关联 RPC 四处呈现完全不同的编号；黄金套件卡片顶部显示用例 `order_no`，卡片内固化事件却显示裸数据库 `suite_item_id`；重放报告条目 chip 未标注任务内序号，同名方法多次调用无法分辨。
4. **同名不同义**：`RpcRecord.seq_no` 是会话内全局递增的物理捕获序号（涵盖 `INGRESS`、`EGRESS`、`MNG` 帧），而 `ReplayItem.seq_no` 是单个重放任务内的执行顺序 `1..M`。

## 2. 架构决策

确立全站统一的用户可见编号展示契约。**本次为纯展示层与文案层规范，所有 API JSON 字段名、请求参数及快照持久化结构一律不变。**

### 2.1 全局展示编号矩阵

| 编号类型 | 数据来源 | 唯一展示格式 | 作用域与说明 |
| --- | --- | --- | --- |
| 会话捕获序号 | `RpcRecord.seq_no` | `#<N>`（主编号） | 录制/调用链/重放/事件上下文中，`#` **专指** `seq_no`。因涵盖所有方向与控制帧，筛选列表时允许跳跃不连续 |
| 数据库记录主键 | `record_id` / `suite_item_id` / `id` | `ID:<id>` | 辅助排障信息，严禁使用裸 `#<id>`；任意展示处须直接可见或通过悬停/一次点击查到 |
| 双编号引用（推荐） | `seq_no` + `record_id` | `#<N> (ID:<id>)` | 用于跨区域指认（注入计划行、警告文案、事件解剖关联 RPC、前置链、例外勾选、抽屉标题等） |
| 协议流水号 | `sno` / `commHead.snoDec` | `SNO <val>` 或独立次要列 | 协议层字段，严禁加 `#` 前缀 |
| 重放任务内序号 | `ReplayItem.seq_no` | `任务内 #<N>` | 与捕获 `seq_no` 显式区分；API JSON 字段名维持 `seq_no` 不变 |
| 黄金套件用例序 | `GoldenSuiteItem.order_no` | `用例 #<N>` | 套件内固化事件锚点指向 `SUITE_ITEM` 时优先映射为 `用例 #<order_no> (ID:<suite_item_id>)` |
| 时序泳道局部步骤号 | `SequenceStepDTO.step_index` | `S<N>` / `步骤 <N>` | 仅表示当前调用树时序图内的局部顺序，不抢占 `#` 符号 |
| 局部下游 Mock 序号 | `mock.index`（0-based） | `Mock #<N>`（1-based 展示） | 展示层加 1，内部状态与 `data-testid` 保持原索引 |

### 2.2 降级兜底规则

- 当 `seq_no` 缺失（后端 `<= 0`、前端映射表未命中或未加载完成）时，**严禁输出 `#0`、`#undefined`、`#null`、`#-`**，统一降级输出 `ID:<id>`。
- 后端警告文案（如 [event_match.go](../../internal/server/callgraph/event_match.go) 的 `SuggestEventInjectionPlans` 与 [coverage.go](../../internal/server/diff/coverage.go) 的门禁报错）由服务端直接从 `RpcRecord.SeqNo` 生成，禁止前端猜测。
- 涉及双编号引用时统一复用共享工具 [displayId.ts](../../frontend/src/utils/displayId.ts)。

### 2.3 API 与快照红线

- 严禁修改 `record_ids`、`selected_record_ids`、`precondition_item_id`、`target_record_id`、`event_record_id`、`ReplayItem.seq_no` 等任何 API 请求/响应字段名及类型。
- 严禁修改快照自包含引用（如 `EventInjectionSnapshots` 内的锚点 ID）及数据库表结构。
- 数据库主键 `ID:<id>` 必须始终保留在 tooltip、副文本、详情或警告文案中，保证排障时可精确回溯日志与 API。

## 3. 非目标边界

以下场景自带清晰领域前缀或属于独立研发契约域，不与录制捕获序产生冲突，不纳入本决策改造范围：

- Proto 源码定位 `#L<line>`、Protobuf 字段编号 `#<tag>` 及契约流水线/发布批次号（`ProtoSchemaWorkbenchPage`、`ProtoPipelineWorkbenchPage`、`ProtoRemediationWorkbenchPage`）。
- 架构配置、环境与管理页面中缺名称时的实体兜底文案（如 `Agent #3`、`模块 #12`、`用户 #5`、`蓝图 #49`）。
- 跨页引用录制批次/重放任务号（`session_no` / `task_no` 替换零散 `批次 #id` / `任务 #id`）列为后续演进项（P2）。

## 4. 关键实现落点

1. **后端警告与门禁文案**：
   - [event_match.go](../../internal/server/callgraph/event_match.go)：在 `SuggestEventInjectionPlans` 的 `sessionRecords` 查询中补齐 `seq_no` 列，并统一 6 处警告文案使用 `formatRecordRef` 输出 `#<seq> (ID:<id>[, <op>])`。
   - [coverage.go](../../internal/server/diff/coverage.go)：统一 422 校验报错中的入口编号为 `formatCoverageRecordRef`。
2. **前端公共工具**：[displayId.ts](../../frontend/src/utils/displayId.ts) 提供 `formatRecordPrimarySeq`、`formatRecordRef`、`lookupRecordSeq`、`formatEventAnchorPair`、`formatSuiteAnchorPair`。
3. **前端核心页面（P0 + P1）**：
   - 修复错标：[BusinessSummaryBar.tsx](../../frontend/src/components/PacketAnatomyDrawer/BusinessSummaryBar.tsx)、[CaseMutationWorkbenchDrawer.tsx](../../frontend/src/components/CaseMutationWorkbench/CaseMutationWorkbenchDrawer.tsx)、[ScopedMockEditorTab.tsx](../../frontend/src/components/CaseMutationWorkbench/ScopedMockEditorTab.tsx)。
   - 创建重放与解剖闭环：[ReplayTaskCreatorModal.tsx](../../frontend/src/pages/ReplayWorkbenchPage/ReplayTaskCreatorModal.tsx)（主列改为 `#seq · operation`、副文本显示 `ID:`、搜索覆盖 `seq_no` 与 `id`、SNO 列后移、计划行双编号）、[StatefulException.tsx](../../frontend/src/pages/StatefulException.tsx)、[EventAnatomyDrawer.tsx](../../frontend/src/components/PacketAnatomyDrawer/EventAnatomyDrawer.tsx)、[SinglePacketReplayDrawer.tsx](../../frontend/src/pages/CallChainWorkbenchPage/SinglePacketReplayDrawer.tsx)。
   - 黄金套件、时序泳道与重放报告：[GoldenSuiteDetailDrawer.tsx](../../frontend/src/pages/GoldenSuitesWorkbenchPage/GoldenSuiteDetailDrawer.tsx)、[GoldenSuiteExecuteModal.tsx](../../frontend/src/pages/GoldenSuitesWorkbenchPage/GoldenSuiteExecuteModal.tsx)、[GoldenCurateDrawer.tsx](../../frontend/src/pages/CallChainWorkbenchPage/GoldenCurateDrawer.tsx)、[GoldenSuiteCreateModal.tsx](../../frontend/src/pages/GoldenSuitesWorkbenchPage/GoldenSuiteCreateModal.tsx)、[CallChainSequenceDrawer.tsx](../../frontend/src/pages/CallChainWorkbenchPage/CallChainSequenceDrawer.tsx)、[SequenceSwimlaneCanvas.tsx](../../frontend/src/pages/CallChainWorkbenchPage/SequenceSwimlaneCanvas.tsx)、[ReplayReportDrawer.tsx](../../frontend/src/pages/ReplayWorkbenchPage/ReplayReportDrawer/ReplayReportDrawer.tsx)、[HeaderAssertionCard.tsx](../../frontend/src/pages/ReplayWorkbenchPage/ReplayReportDrawer/HeaderAssertionCard.tsx)、[EventTraceTimeline.tsx](../../frontend/src/pages/ReplayWorkbenchPage/ReplayReportDrawer/EventTraceTimeline.tsx)。

## 5. 验收清单

- 同一条录制记录在「INGRESS 勾选表格、契约事件注入计划行、建议引擎警告、事件解剖关联 RPC」四处均以会话捕获序号 `#<seq_no>` 为主编号，且记录 `ID:<id>` 可直接查看或悬停/点击查到。
- `BusinessSummaryBar` 中 `流水号 (SNO)` 展示真实 `snoDec`，与专家模式 `CommHeadBitmapCard` 一致，记录主键独立展示为 `ID:<id>`。
- 黄金套件用例卡片顶部 `#{order_no}` 与固化事件锚点 `用例 #<order_no> (ID:<suite_item_id>)` 可直接互相指认。
- 时序泳道局部步骤统一为 `S<N>` / `步骤 <N>`，不再与会话捕获 `#<seq_no>` 撞符号。
- `make lint`（含 `lint-docs`、`lint-arch`）、前后端单测与构建全部通过。
