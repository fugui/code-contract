# ADR-43: Pub/Sub 契约事件订阅侧感知自动补挂、重放门禁补强与跨会话导入

- **决策状态**：`Proposed`（基于对 2026-12-18 订阅侧感知提案的代码实证评审，给出修正后的演进架构与分阶段路线图）

| | |
|---|---|
| 文档编号 | ADR-43 |
| 文档版本 | v1.1.0（评审修订：D1.1 补固化期校验与逃生口、D1.3 补 Agent 级 `LIVE_PUBLISHER` 模式及边界、D2.1/D2.2 补模板种子全字段 enrich 与 `EntryOperation` 唯一性兜底、D3.2/M4-C 对齐 `403`/`422` 语义、D4.1 补前置 spike、修正 M4-A/M4-B 工作量与验收标准） |
| 日期 | 2026-12-18 |
| 关联特性 | `F-replay-event-channel` |
| 演进关系 | 延续 [ADR-42](./42-pubsub-event-capture-and-injection-for-replay-adr.md)（Pub/Sub 契约事件捕获与纯 Go 重放注入）；遵守 [ADR-37](./37-tenant-environment-binding-and-live-dial-target-adr.md)（同机多租户隔离与运行期归属）、[ADR-33](./33-rpc-record-and-call-chain-terminology-unification-adr.md)（受控术语）及 [ADR-22](./22-pluggable-transport-driver-and-mesh-capture-adr.md) / [ADR-23](./23-dophi-mesh-uprobe-bypass-capture-adr.md)（探针卫生与五出口幂等清理） |

---

## 1. 背景、案例根因与现状纠偏

### 1.1 问题背景与触发链路

在 [ADR-42](./42-pubsub-event-capture-and-injection-for-replay-adr.md) M1~M3 落地后，跨进程（如 `WAL` 订阅 `SC` 发布的 `MSC_PARA_EVENT`）的录制与重放闭环在全选发布方和订阅方进程时已可稳定 `PASS`；但在用户仅勾选入口/订阅方进程（如仅选 `WAL`）发起录制时，仍会触发如下断点链导致重放失败：

1. **录制期漏采发布者事件**：`resolveSessionEventTargets`（`internal/server/recorder/orchestrator.go:1178-1180`）仅按 `publisher_process_id IS NULL OR publisher_process_id IN (所选 archIDs)` 过滤绑定；当仅选订阅方时，真实发布者（`SC`）未被纳入 `event_target_pids`，同时现网部分 `contract_event_bindings` 记录存在 `publisher_process_id` 错填为入口归属进程、`subscriber_process_id` 为空的数据语义偏差，导致会话零事件入库。
2. **任务创建期漏拦**：`CheckStatefulSinglePacketGuard`（`internal/server/diff/event_injection.go:268-297`）仅在 `len(records) == 1` 时拦截；当用户勾选包含 `WALGetResultPeriodicScanA` 的多条记录（且无事件注入计划）时，门禁静默放行。
3. **重放期空等超时**：`SCQueueActionA` 全量命中 Mock，但依赖的 `MSC_PARA_EVENT` 永不到达，`WALGetResultPeriodicScanA` 在被测进程等待超时后触发异常分支并最终导致任务 `MOCK_MISS` / `TIMEOUT`。
4. **事后无法借用同构事件**：`HydrateEventInjectionPlans`（`internal/server/diff/event_injection.go:470-545`）强制要求 `event_record_id` 归属同一 `session_id`，零事件会话无法从同产品同构历史会话补配就绪事件快照。

### 1.2 代码实证纠偏（澄清已实现 vs 真缺口）

在对 2026-12-18 原始提案进行代码逐行核对后，以下三点需在设计前提中显式纠偏：

1. **重放弹窗自动推荐默认勾选已在主干实现**：
   - `frontend/src/pages/ReplayWorkbenchPage/ReplayTaskCreatorModal.tsx`（L264-313, L660-684）已实现选中 `selectedRecordIds` 后自动调用 `suggestSessionEventInjectionPlans`，并以 `disabledEventPlanKeys` 反向过滤（初始为空数组），推荐计划在前端默认即为勾选状态。
   - **真缺口**在于 `internal/server/callgraph/event_match.go`（L376-379）：当 `len(events) == 0` 时函数直接 `return nil, nil, nil, nil`，既不检查所选入口是否命中 `stateful` 绑定，也不返回任何告警，导致重放弹窗在「会话 0 事件」时事件区完全隐身。
2. **录制前预览存在误导性兜底假象**：
   - `frontend/src/pages/RecordingWorkbenchPage/RecordingStartDrawer.tsx`（L650-664）在计算 `matchedEventTopics` 时，当 `matched.length === 0` 会回退展示全部 `enabled` 绑定的 topic（`matched.length > 0 ? matched : eventBindings.filter((b) => b.enabled)`）。这导致用户只选订阅方时界面仍展示预期捕获 topic，而后端 `resolveSessionEventTargets` 实际将其过滤为空，造成前后端语义割裂。
3. **`action_id_rewrite_map` 的触发边界**：
   - 同会话正常录制时，事件快照中的 `actionId` 与前置 `SCQueueActionRep.actionids` 天然一致，按 ADR-42 D5.1 免改写直接注入即可。仅在**跨会话导入**或**变异派生修改了 Mock 应答 `actionids`**（ADR-39）时才需要构造 `action_id_rewrite_map`。

---

## 2. 明确否决的原提案方案与实证依据（R-1 ~ R-2）

为避免将不可靠方案带入实施里程碑，以下两项原提案设计经代码与协议约束核查后予以否决：

| 编号 | 原提案设计 | 否决依据 |
|---|---|---|
| **R-1** | 挂载底层 `PUBSUB_MsgRecv` / `PUBSUB_ClientUcMsgRecv` 并在捕获期拦截 `TOPIC_SUB`（`0x8003` ack）建立 BPF map `(pid, topicId) -> topicName[64]`，实现投递侧直接落库 `side=DELIVER`（原提案 P2） | **四项硬伤**：<br>1. **冷启动盲区（致命）**：遵守平台探针卫生红线（`ARMED` 待命零挂载，仅 `CAPTURING` 期间挂载），长驻业务进程在启动初始化时早已完成 `TOPIC_SUB`；热录制期间拦截 `0x8003` ack 几乎无法获得已订阅 topic 的映射，映射命中率趋近于 0（亦为 ADR-42 D1.2 原文否决底层收帧的核心原因）。<br>2. **去重键失效**：`models/event_partition_manager.go`（L48）与 `internal/server/recorder/event_ingestor.go`（L215-224）的唯一索引 `(session_id, topic, trace_id, payload_sha256, occurred_at)` 因 PostgreSQL 分区表主键要求包含纳秒级 `occurred_at`；`PUB` 与 `DELIVER` 侧（及多订阅者广播副本）的捕获时间戳必然不同，唯一索引无法对双侧或多副本去重。且 `SuggestEventInjectionPlans`（`event_match.go:487`）显式跳过 `DELIVER`，`ReconcileSessionEvents`（`event_ingestor.go:366`）硬编码仅统计 `PUB`。<br>3. **高频洪峰风险**：原提案在映射未命中时仍放行上报「未归因事件」，绕过了 `pubsub_topic_whitelist_map` 前置过滤，会把 `AllProcessInfo`/`ProcessInfo`/`SWP_EH_EVENT` 等高频系统周期事件全量灌入 4MB ringbuf 与按日分区表。<br>4. **底层流式帧复杂度**：TCP `*MQ*` 接收路径存在拆包、粘包及批量帧解析风险，稳定性远低于上层业务 API。 |
| **R-2** | 捕获期部署控制面轻探针拦截运行期 `TOPIC_SUB` 帧以自动发现订阅关系并回溯归因未归因事件（原提案 P3） | 与 R-1 存在完全相同的**冷启动盲区**：长驻进程订阅注册发生在启动期而非录制窗口内。同时 `LD_PRELOAD`（ADR-42 R-2）仅限实验室离线协议勘探，不得作为平台运行期自发现机制。 |

---

## 3. 核心架构决策（D1 ~ D4）

### D1：有状态接口重放门禁补强与前置提示闭环

1. **全量程 `stateful` 门禁（消除多条盲放漏洞）**：
   - 扩展 `CheckStatefulSinglePacketGuard`（`internal/server/diff/event_injection.go:268`）：只要 `len(records) >= 1` 且任一选中条目命中 `enabled && stateful` 的 `contract_event_bindings` 规则，而任务未针对该入口提供有效事件注入计划，即返回 `422 STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN`（不再局限于 `len(records) == 1`，也不再以「同会话事件数 == 0」作为拦截前提——从而同步堵住「会话有事件但调用方未传/去勾计划」的盲放路径）。
   - 根据同会话该入口关联 topic 的已捕获事件数区分引导文案：事件数为 `0` 时明确提示「录制未纳管发布者或未捕获该 topic，请补齐发布者重录或跨会话导入事件」；事件数 `> 0` 时提示「本会话已捕获可用事件，请为任务勾选或配置事件注入计划」。
   - **黄金套件固化期与执行期双端对齐**：通过黄金套件触发重放的调度路径（`prepareGoldenSuiteEventPlans`）须执行该校验（检查条目快照中是否包含对应入口的事件注入计划），用于兜底存量套件与固化后新启用的 `stateful` 绑定；且校验必须**前移至固化（curate）时点**（`handlers/golden_suite_handler.go` `CurateGoldenSuite`）——若固化所选链包含 `stateful` 入口但未固化对应事件注入快照，默认直接返回 `422 STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN` 阻断，仅当请求显式传 `allow_stateful_blind=true` 时允许放行并写入 `sys_audit_logs`。
2. **同构兄弟 topic 分组 OR 语义**：
   - 针对同一 `EntryOperation`（及非空 `EntryServiceName`）存在多条同构绑定（如 `MSC_PARA_EVENT` 与 `ESC_PARA_EVENT` 同绑 `WALGetResultPeriodicScanA`），门禁校验与前置告警必须按入口操作分组采用 **OR 逻辑**：组内任一 topic 存在有效注入计划（或存在可用事件）即视为满足，严禁按 AND 逻辑在单测量端或单曝光端环境中误拦。
3. **受控审计逃生口与 Agent 级模式声明**：
   - 创建重放任务 / 黄金套件固化 / 黄金套件执行请求支持显式布尔字段 `allow_stateful_blind=true`；启用时允许放行无注入计划的 `stateful` 任务或固化条目（用于故意验证超时路径等单次场景），但必须强制写入 `sys_audit_logs` 记录操作者、入口接口与跳过原因。
   - **半实车常驻场景免逐次传参（Agent 级 `event_chain_mode`）**：在 `Agent` 级（`contract_agents.event_chain_mode`，遵循 ADR-37 Q2 不建独立环境表，同时避免产品级开关穿透同产品纯仿真环境与 CI 门禁）新增事件链模式声明，取值 `SIMULATED`（默认：发布者由平台 Mock/事件注入仿真）与 `LIVE_PUBLISHER`（真实发布者常驻在环，`stateful` 入口默认不配注入计划）。声明为 `LIVE_PUBLISHER` 的 Agent 上任务创建/执行免传 `allow_stateful_blind` 即可放行，但每次放行仍写 `sys_audit_logs`；模式声明本身须由 Agent 所有者（`OwnerID`）或 `contract_admin` 设置并留痕。
   - **模式互斥与固化期边界**：① `LIVE_PUBLISHER` 仅适用于真实发布者确实在环且未被下游 Mock 阻断的链路（如 `PASSTHROUGH` / 半实车外部硬件激励场景），前端与调度器在放行时须提示确认发布者未被全代答 `REPLAY_MOCK` 拦截；② 黄金套件固化期**不因**某台 Agent 为 `LIVE_PUBLISHER` 而静默跳过校验（仍须固化事件快照或显式传 `allow_stateful_blind=true`），防止无快照套件流入 `SIMULATED` CI 门禁。
4. **前置可观测与引导修复**：
   - 升级 `SuggestEventInjectionPlans`（`internal/server/callgraph/event_match.go:366`）：即使 `len(events) == 0`，仍需加载 `activeBindings` 检查选中记录是否命中 `stateful` 绑定，返回明确的结构化缺失告警与缺失绑定信息供 `ReplayTaskCreatorModal` 直接展示。
   - 修复 `RecordingStartDrawer.tsx:650-664`：移除无条件回退到全部 `enabled` 绑定的兜底逻辑，仅展示与当前所选进程（含 D2 自动补挂后）真实匹配的事件 topic，避免给用户制造「会捕获事件」的假象。

### D2：订阅侧拓扑驱动的发布者自动补挂（零新探针，核心治本）

1. **前置数据修正与弹性校验**：
   - 一次性迁移修正现网 `contract_event_bindings` 中填反的 `publisher_process_id` / `subscriber_process_id`（例如 `MSC_PARA_EVENT` / `ESC_PARA_EVENT` 绑定中将发布者置为 `SC` 蓝图、订阅者置为 `WAL` 蓝图）。
   - **模板种子数据全字段 enrich**：`DefaultContractEventBindingTemplates`（`models/contract_event.go`）当前 `PublisherProcessID`、`SubscriberProcessID` 与 `EntryServiceName` 均为空——新产品以模板播种后，不仅 D2.2 分支 B 的判定 ①② 落空，且因缺少 `publisher_process_id` 也无法锁定待补挂发布者，自动补挂将开箱失效。迁移与新产品播种须沿 `EntryOperation → ProtoOperation(product_id, version_id, is_active=true) → ModuleService / ServiceContract → ModuleProcessBinding → ArchProcess` 反查，**仅在唯一命中时**自动补齐 `EntryServiceName` 与 `SubscriberProcessID`（多命中或命中 ADR-16 `MULTI_IMPL` 时标为待 `contract_admin` 人工确认，严禁猜测），并**同步引导/补齐 `PublisherProcessID`**；同时 D2.2 分支 B 保留判定 ③ 兜底历史绑定数据。
   - 绑定管理 CRUD（`handlers/contract_event_binding_handler.go`）采用**「允许可选 + 语义告警」**而非强校验「publisher ≠ subscriber 且二者必填」，以兼容内置默认模板及多订阅者/过渡期绑定；仅当 `publisher_process_id` 有效且命中 D2.2 分支 B 任一订阅者判定时才启用自动补挂；若订阅者命中但 `publisher_process_id` 为空，须在 `process_diagnostics` 与录制启动预览中输出显式提示，严禁静默失效。
   - 审计并按需调整 `loadActiveEventBindings`（`internal/server/diff/event_injection.go:415`）按 `Topic|EntryOperation` 去重的规则，确保同一 topic 存在多个订阅方绑定时不会在构建白名单或反查期间被误裁剪。
2. **`resolveSessionEventTargets` 扩展双分支**：
   - 保留现状分支 A：所选进程为绑定发布者 → 下发 topic + 该进程 PID。
   - 新增分支 B：所选进程为绑定订阅者，按以下三判定**依次匹配、命中其一即触发**（兜底模板种子与历史绑定数据）：
     ① `subscriber_process_id ∈ 所选 archIDs`；
     ② `entry_service_name` 归属 `ArchProcess` ∈ 所选；
     ③ 仅当 `subscriber_process_id` 与 `entry_service_name` 双空时兜底：`EntryOperation` 沿 `ProtoOperation(product_id, version_id, is_active=true) → ModuleService / ServiceContract → ModuleProcessBinding` 反查归属 `ArchProcess` ∈ 所选；若反查结果基数 > 1 或命中 ADR-16 `MULTI_IMPL` 多实现契约，拒绝静默盲挂并在诊断中告警提示补齐显式归属。
     命中后：① 照常下发 topic 白名单；② 反查同机同租户的发布者运行期 PID 追加至事件探针列表（标记 `source = auto_publisher_heal`）。**补挂的发布者仅挂 `PUBSUB_ProduceDataOneWay` 事件探针，不进入 RPC 录制范围，不占用 RPC 帧预算**。
   - 迁移过渡期兼容：若旧绑定 `publisher_process_id` 等于入口归属进程且 `subscriber_process_id` 为空，按旧语义运行并在预览与对账中输出修正提示。
3. **ADR-37 同机多租户精确消歧（关键安全约束）**：
   - `contract_event_bindings.publisher_process_id` 为架构蓝图 `ArchProcess.ID`，而宿主机同一 Agent 下常并行运行多套独立租户（同机多 `csg_endpoint` / 多 Linux `uid`，共享同一 `arch_process_id`）。
   - 反查运行期发布者 `models.Process` 时，**严禁仅按 `(agent_id, arch_process_id)` 查询**，必须严格限定与所选订阅进程匹配的 **`(agent_id, csg_endpoint)`**，并交叉核验双方的 `resolved_uid` 一致（若任一方缺少有效 `resolved_uid` 或不一致则拒绝补挂并降级诊断），彻底杜绝跨租户事件串线。
4. **结构化事件探针目标协议（修复 Agent 进程归属）**：
   - 现状 `internal/agent/server/http_server.go:1546-1552` 将 `req.EventTargetPIDs` 中的所有裸 PID 一律归属至 `req.Processes[0].ProcessID`，会导致自动补挂发布的事件在 `ContractEventRecord` 中被错误标注为订阅方的进程身份，且 Agent 无法对补挂发布者做独立符号预检。
   - 扩展 `SyncMonitorReq`：新增结构化 `event_targets`（含 `process_id`、`arch_process_id`、`process_name`、`pids`、`expected_uid`、`source`），Agent 侧按条目真实 `process_id` 与 `expected_uid` 执行 `PrecheckSymbols`、挂载 `PUBSUB_ProduceDataOneWay` 并回填 `process_name`。保留旧 `event_target_pids` 字段作向后兼容。
5. **布防边界、可控降级与审计**：
   - **尊重 `DISARMED` 边界**：若匹配到的同租户发布者进程 `probe_desired_state == 'DISARMED'`、进程未运行、已跨 Agent 或当前用户无访问权限，**不越权强行挂载、不阻塞录制启动**，在 `session.process_diagnostics` 写入显式降级事实与原因。
   - **前端可控性与对账区分**：`RecordingStartDrawer` 展示「自动补挂发布者」清单（topic / 发布者实例 / PID / `csg_endpoint` / 补挂来源）并允许用户显式去勾（若对应 `stateful` 入口，去勾后显示明确风险提示）；`SessionContractEventsDrawer` 对账横幅明确区分「发布者未纳管（或降级未挂）」与「已纳管但零事件」两种口径；自动补挂与用户去勾动作均写入 `sys_audit_logs`。

### D3：显式跨会话契约事件导入（按需补救能力）

1. **默认同会话 + 显式跨会话双路径**：
   - `HydrateEventInjectionPlans`（`internal/server/diff/event_injection.go:470`）默认行为保持不变，继续强制同 `session_id` 校验；仅当计划显式传入 `source_session_id`（且不等于当前重放会话 ID）时进入跨会话导入分支。
2. **权限、租户与载荷校验（不可放松）**：
   - 必须校验调用者对 `source_session_id` 所属 `RecordingSession` 的读取权限：**引用他人同产品 `PRIVATE` 会话严格返回 `403`**（Anti-IDOR，禁止越权读取他人私有录制载荷）；**跨产品、不存在或已过期清理的 `source_session_id` / `event_record_id` 统一返回 `422 EVENT_INJECTION_PLAN_INVALID`**（与 `HydrateEventInjectionPlans` 现有语义一致，且防止跨产品 ID 存在性探测）。
   - 复用 E3/E4 校验：同 `product_id`、同 `topic`、命中当前版本有效绑定白名单、`payload_bytes` SHA-256 校验，且源事件 `actionId` 必须通过显式 `action_id_rewrite_map` 对齐前置 Mock `SCQueueActionRep.actionids`。
3. **1→N 多 `actionId` 扇出与幂等键防碰撞**：
   - 一次入口调用（如 `WALRequestPeriodicScanA`）可能产生多个 `actionId`（例如 4 次 `SCQueueActionA`）。跨会话借用同一条同构就绪通知事件模板（如 16B `SCActionResultAvailableMsg`）时，允许按目标 `actionId` 扇出展开为多条 `EventInjectionPlan`（每条绑定独立的 `orig -> target` `action_id_rewrite_map`）。
   - 升级 `AssignServerIdempotencyKeys`（`internal/server/diff/event_injection.go:442-456`）：将目标改写后 `actionId` 或计划索引纳入 `IdempotencyKey`（如 `taskID:targetRecordID:eventRecordID:planIndexOrActionID`），消除多条扇出复用同一 `event_record_id` 时的幂等键碰撞；并确保服务端改写后的 `PayloadSnapshot` 在 Agent 侧 `preparePlanPayload`（`pkg/replay/event_orchestrator.go:196`）不再触发二次冲突改写。
4. **自包含快照与适用边界**：
   - 导入后载荷全量快照进 `ReplayItem.EventInjectionSnapshot` 及 `GoldenSuiteItem.EventInjectionSnapshots`（免疫源事件分区过期 `DROP`），任务元数据与审计日志记录 `source_session_id` 与 `source_event_record_id`。
   - UI 入口（「本会话无事件？从历史会话导入」）显式提示：跨会话导入仅适用于**载荷结构同构的纯就绪通知类事件**（如 16B `SCActionResultAvailableMsg`）；若事件载荷携带依赖上下文计算的业务数据，仍应补齐发布者重录。

### D4：长期演进边界（暂不立项，记录正确替代路径）

以下能力当前不立项，若后续确因跨机分布式 Broker 拓扑或无绑定动态采集产生刚需，应按本路径推进而非采用已否决的 R-1/R-2 方案：

1. **投递侧（`DELIVER`）捕获演进路径**：
   - 遵循 ADR-42 D1.2 原文指引，在 `dopra`/`swp` 源码中定位**已完成本地订阅表查表、可直接读取 `topicName[64]` 的上层订阅回调分发入口**（与 `PUBSUB_ProduceDataOneWay` 读 `hTopicHandle+16` 对称），确保 BPF 入口白名单过滤继续有效且无冷启动盲区。
   - **前置 spike（立项准入门槛）**：候选挂载点须先经线上符号/偏移实证——`PUBSUB_ProduceDataOneWay` 可挂载源于 ADR-42 A.2 的实测，而收帧侧尚未实证。PSSAF 层候选点（如 `Subscriber.cpp` 的 `wrapContext->topic` / `TopicsSubSearch`）属 C++ 模板与 wrapper，符号稳定性弱于 dopra C 层，挂载点应优先落在 dopra client 内部「查订阅表得 `tagSubTopic.acSubTopicName[64]` 后调用 `pfnDataFunc`/`pfnCallback`」的单一直线路径上。spike 结论（无 debuginfo `.so` 符号可得性与防内联核验、偏移稳定性、每消息必经性、回调入参是否为完整单条 `DataWithTrace` 载荷）作为 D4 立项评审的准入材料。
   - 若启用 `DELIVER` 入库，必须同步解决数据库去重策略（不再依赖含 `occurred_at` 的唯一索引去重双侧副本）、`SuggestEventInjectionPlans` 的 `PUB` 优先/`DELIVER` 兜底口径，以及 `ReconcileSessionEvents` 的双侧统计分离。
2. **绑定自发现演进路径**：
   - 优先通过**静态源码或配置扫描**（提取 `Publisher::Publish` / `Subscriber::Subscribe` 的 topic 常量与所属模块归属）自动生成 `contract_event_bindings` 候选记录，经 `contract_admin` 或模块负责人审核生效，零运行期开销且无冷启动盲区。

---

## 4. 分阶段路线图、影响面与量化验收

| 阶段 | 核心交付 | 预估工作量 | 主要影响模块 | 量化验收标准 |
|---|---|---|---|---|
| **M4-A 门禁与可观测止血** | 现网 `contract_event_bindings` 归属数据修正与模板种子全字段 enrich（D2.1）；D1 全量程 `stateful` 门禁（含兄弟 topic OR 语义、`allow_stateful_blind` 逃生口、Agent 级 `event_chain_mode` 与审计）；黄金套件固化期校验；`SuggestEventInjectionPlans` 零事件告警；`RecordingStartDrawer` 预览假象修复 | 2~3 天 | `models/`（`agent.go`、迁移脚本）、`internal/server/diff/event_injection.go`、`internal/server/diff/scheduler.go`、`internal/server/callgraph/event_match.go`、`handlers/golden_suite_handler.go`、Agent 配置 handler、`frontend/src/pages/ReplayWorkbenchPage/`（`ReplayTaskCreatorModal.tsx`、`GoldenCurateDrawer`）、`frontend/src/pages/RecordingWorkbenchPage/RecordingStartDrawer.tsx`、Agent 配置表单 | 多条含 `stateful` 入口且无注入计划的任务创建返回 `422 STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN`；同组兄弟 topic 满足其一即放行；`allow_stateful_blind=true` 放行且写入 `sys_audit_logs`；黄金套件固化无事件快照默认返回 `422` 且传 `allow_stateful_blind=true` 写审计；Agent 设 `LIVE_PUBLISHER` 后任务放行并写审计且不放开固化期校验；模板种子唯一反查补齐、多命中不误填；只选订阅方时录制预览不再误报无关 topic |
| **M4-B 订阅侧自动补挂发布者** | D2 `resolveSessionEventTargets` 订阅者分支 + ADR-37 `(agent_id, csg_endpoint, resolved_uid)` 多租户消歧；`SyncMonitorReq` 结构化 `event_targets` 升级；`DISARMED`/跨 Agent 可控降级；预览去勾、对账口径区分与全量审计（跨 server/agentproto/agent/frontend 四层，含协议字段升级与 Agent 符号预检改造） | 3~5 天 | `internal/server/recorder/orchestrator.go`、`pkg/agentproto/`、`internal/agent/server/http_server.go`、`handlers/contract_event_binding_handler.go`、`frontend/src/pages/RecordingWorkbenchPage/` | 仅选订阅方 `WAL` 创建录制会话时，同租户发布者 `SC` 自动纳入事件探针，捕获 `MSC_PARA_EVENT` `PUB` 记录且归属进程为 `SC`；同机多租户环境无跨 `uid` 误挂；发布者 `DISARMED` 或失联时录制不阻塞且 `process_diagnostics` 留痕；后续重放自动推荐并通过基线 `PASS` |
| **M4-C 显式跨会话事件导入（按需）** | D3 显式 `source_session_id` 导入校验（含 `PRIVATE` 403 越权拦截）、1→N 多 `actionId` 扇出与 `IdempotencyKey` 防碰撞、跨会话事件选择与导入 UI | 2 天 | `internal/server/diff/event_injection.go`、`internal/server/diff/scheduler.go`、`pkg/replay/event_orchestrator.go`、`handlers/`、`frontend/src/pages/ReplayWorkbenchPage/` | 跨产品或引用他人 `PRIVATE` 会话导入被拒（引用他人 `PRIVATE` 会话返回 `403` 越权、跨产品返回 `422 EVENT_INJECTION_PLAN_INVALID` 资源域不匹配）；复用单条历史事件模板扇出至 4 个 `actionId` 重放 `PASS` 且 `event_trace` 4/4 消费确认；源分区清理后任务与黄金套件仍可独立重放 |

### 继承红线与门禁约束

1. **`dopra/swp` 零修改**：所有阶段不修改或重编译任何 `dopra`/`swp` 二进制或 Broker。
2. **Agent 纯 Go 零 CGO / 零子进程**：保持 `cmd/agent/deps_test.go` 守卫不变。
3. **单 `uid` 租户隔离与探针卫生**：自动补挂严格校验同 `(agent_id, csg_endpoint, resolved_uid)`，继续遵守 `ARMED` 待命零 uprobe 挂载与五出口幂等清理。
4. **术语与文档门禁**：遵循 ADR-33 术语约束，通过 `make lint`、`make lint-arch` 与 `make lint-docs`。
