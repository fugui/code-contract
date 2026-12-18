# ADR-43　Pub/Sub 契约事件订阅侧感知补挂、重放门禁与跨会话导入

- **决策状态**：`Proposed`
- **文档版本**　v1.2.2（2026-12-18）
- **关联特性**　`F-replay-event-channel`
- **评审基线**　`code-contract@f6b9b49`（v1.2.1）。本版排除研发期跨版本的历史数据转换。合并内容已核对，架构决策仍待批准。
- **相关决策**　[ADR-42 事件通道](./42-pubsub-event-capture-and-injection-for-replay-adr.md)、[ADR-37 租户与寻址](./37-tenant-environment-binding-and-live-dial-target-adr.md)、[ADR-39 黄金用例](./39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md)、[ADR-34 服务命名](./34-runtime-service-instance-naming-convention-adr.md)、[ADR-16 多实现](./16-multi-implementation-service-contract-adr.md)。

**提议先修复执行顺序，再阻止缺少事件依赖的重放，并为只选订阅者的录制补挂同租户发布者。** 普通任务按录制时序执行，黄金套件按编排顺序执行。两条路径均用实际下发顺序校验。跨会话导入与真实发布者在环分别评审，首期默认仿真。[第 5 节](#5-待现网进一步确认)供现网核实证据和记录结论，未确认项不视为已具备的能力。

## 1. 故障与证据

### 1.1 WAL 周期扫描

正常录制中，WAL 在 `WALRequestPeriodicScanA` 内调用 `SCQueueActionA`。SC 返回 `actionids`，完成动作后发布就绪通知。WAL 按 `actionId` 关联通知，调用 `SCGetActionResultA` 取回结果。仿真时排队请求由 Mock 代答，WAL 仍需收到匹配的通知。

| 现场反馈 | 代码复核 | 处理 |
| --- | --- | --- |
| 产品 5359，session 11 仅选 WAL，零事件。task 20 无计划，4 次排队均由 Mock 代答，未见结果查询，随后出现 2 次 `GetExceptionConfig` 未命中 | [现有门禁](../../internal/server/diff/event_injection.go#L268-L297)只拦单条。缺少通知能解释等待，异常分支的因果关系待日志确认 | D1 拦截不完整的重放，D2 补齐发布侧捕获。用同租户 WAL、SC 联合录制作对照 |
| session 12 报前置 848 必须先于目标 863。源记录确认 848 早 8.878689 ms | 逆序数组能复现 422。事后查询返回 `[848,863]`，报错当次的请求与校验输入未留存 | §1.3 单独修复，保留真正的前置依赖检查 |

### 1.2 当前能力与缺口

- [重放弹窗](../../frontend/src/pages/ReplayWorkbenchPage/ReplayTaskCreatorModal.tsx#L264)已有推荐和默认勾选。[推荐函数](../../internal/server/callgraph/event_match.go#L376-L379)在零事件时直接返回，[闭包预览](../../internal/server/callgraph/closure.go#L269-L280)也会跳过推荐或丢弃告警。
- [录制预览](../../frontend/src/pages/RecordingWorkbenchPage/RecordingStartDrawer.tsx#L650)无匹配时显示全部启用项。[服务端](../../internal/server/recorder/orchestrator.go#L1169-L1213)按发布者过滤后，绑定缺少发布者时取全部已选 PID，查询结果为空时又回退到 MSC、ESC 默认模板及全部已选 PID。两条路径都漏掉未选中的 SC。显示 topic 不能证明挂载成功。
- 同会话原样重放先核对通知与前置 Mock 的 ID，一致时沿用载荷。跨会话导入或派生用例修改 Mock 返回值时按 D3.3 明确映射。

### 1.3 M4-P0　校验顺序与下发顺序一致

[普通任务](../../internal/server/diff/scheduler.go#L253-L260)和[黄金固化](../../handlers/golden_suite_handler.go#L266-L270)均以无排序的 `IN` 查询取源记录。数据库不保证按传入 ID 或录制顺序返回。[校验器](../../internal/server/diff/event_injection.go#L118-L170)用数组位置检查前置，[普通任务下发](../../internal/server/diff/scheduler.go#L671-L678)和[固化编号](../../handlers/golden_suite_handler.go#L429-L438)也沿用数组顺序。单独放宽 422 会让目标先执行，Agent 因前置未通过而禁用注入。

| 路径 | 唯一执行顺序 | 实施要求 |
| --- | --- | --- |
| 普通任务、推荐与闭包 | `(req_captured_at_ns ASC, seq_no ASC, id ASC)` | 选择列表只表达成员。查询时排序，推荐与闭包使用同一比较规则筛选严格在先的候选。校验、`IngressItems` 和结果编号使用同一序列 |
| `CurateGoldenSuite` | 新增批次沿用普通任务顺序 | 源记录查询补相同的 `ORDER BY`，锁定套件后依序追加 `order_no`，保留已有条目的编排 |
| 黄金套件手工执行与 CI | 生效条目的 `order_no ASC` | [手工](../../internal/server/diff/scheduler.go#L1361-L1365)与 [CI](../../internal/server/diff/scheduler.go#L1586-L1590)已排序。`BuildGoldenSuiteEventPlans` 将合成记录的 `SeqNo` 设为 `int64(item.OrderNo)`，用于核对顺序和诊断。快照重建、校验与[下发](../../internal/server/diff/scheduler.go#L1804-L1811)共用同一条目序列 |

**校验器只检查实际执行序列，不自行重排。** [套件合成记录](../../internal/server/diff/event_injection.go#L357-L371)当前未填采集时间和序号，按普通任务规则再排会退化为按 ID 升序。隔离验证中，按 `order_no` 下发 `[22,11]` 时，二次排序会误拒 `22 → 11` 并错误放行 `11 → 22`。编排违反依赖时返回冲突条目，禁止静默修改套件顺序。

[序号由组帧器分配](../../internal/server/recorder/assembler.go#L269-L276)，可能与采集时间不一致。[推荐](../../internal/server/callgraph/event_match.go#L513-L540)与[闭包](../../internal/server/callgraph/closure.go#L222-L232)须同时改掉现有的不同先后判断。顺序只用于排除不可能的前置，仍需 D1.2 的业务关联。前端选择改变时清空旧推荐，忽略过期响应，提交时由服务端重验。

## 2. 不采用的方案

| 编号 | 原提案设计 | 否决依据 |
| --- | --- | --- |
| R-1 | 挂载 `PUBSUB_MsgRecv` 或 `PUBSUB_ClientUcMsgRecv`，从订阅应答重建 topic 映射并直接采集 `DELIVER` | 当前[协议定义](../../pkg/dophi_pubsub/protocol.go#L27-L31)只证实 `0x8003` 为 `TOPIC_PUB` 应答，缺少订阅应答同码的依据。常驻进程通常已完成订阅，录制窗口内无法可靠恢复映射。放行未知 topic 会绕过前置过滤，还需处理拆包、批量消息和双侧去重 |
| R-2 | 在捕获期监听 `TOPIC_SUB`，自动发现订阅关系 | 同样缺少启动期注册证据。保留待命零挂载约束，禁止使用 `LD_PRELOAD` 作为运行期发现机制。静态候选及回调验证见 D4 |

## 3. 拟议决策

研发期每次更新版本先执行 `make reset-db`，再重新录制。无需开发存量事件绑定迁移或旧版黄金套件快照转换功能。

### D1　有状态入口的重放条件

#### D1.1　普通任务与黄金套件共用门禁

每个命中 `enabled && stateful` 的入口都要通过 D1.2，包括单条、多条、重复调用及存量套件。使用服务端解析的产品、版本、进程、服务与操作。加载规则出错时停止校验并报告错误，禁止视为无绑定。没有计划也必须经过门禁，移除[套件零计划提前放行](../../internal/server/diff/scheduler.go#L1964-L1967)。

| 时点 | 应检查的内容 | 失败处理 |
| --- | --- | --- |
| 普通任务创建、下发 | 核实选中记录、有效计划、实际目标环境、权限和 Agent 能力。下发前复核目标未漂移 | 缺依赖返回 `422 STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN`，列出目标和缺项。悬空、倒序、内容非法返回 `422 EVENT_INJECTION_PLAN_INVALID` |
| 黄金固化或追加 | 核实同一架构进程的有序 INGRESS、前置、Mock 和自包含事件快照。新建套件、条目、引用与计数同一数据库事务提交 | 回滚后不留空 `ACTIVE` 套件、不占编码、不改变已有套件。缺计划默认拒绝，显式保存草稿见 D1.3 |
| 调序、派生、激活 | 依照变更后的生效序列和 Mock 重新校验，包含前置被停用、移除或修改 ID 的情况 | 不合法的变更不得生效，返回受影响条目。草稿不进入标准回归或 CI |
| 手工执行、CI | 按目标版本复核生效条目、快照、绑定、授权和执行序。覆盖固化后新增或变更的规则 | 旧套件缺快照、快照损坏或前置不唯一时给出修复提示，禁止静默跳过 |

固化时在同一批次内把源记录引用转换为黄金条目引用，持久化时标明引用类型。重建时不得把黄金条目 ID 再作为源记录 ID 查找。当前[单值映射](../../internal/server/diff/event_injection.go#L359-L389)会让后一次固化覆盖前一次。同一对源记录两次固化为 `11 → 12` 和 `13 → 14` 时，两组须各自引用本组前置。

#### D1.2　有效计划按目标调用和必需依赖判定

[HydrateEventInjectionPlans](../../internal/server/diff/event_injection.go#L470-L545)负责核实事件来源、topic 和载荷。仅补齐载荷、存在快照、同会话有事件或其他条目有计划，都不能证明当前目标已覆盖。校验须从每个目标条目出发。

1. 按目标环境和有效绑定确定独立依赖组。同组只允许明确可替代、结构兼容且控制器适用的 topic 取 OR。独立组、不同目标调用及每个必需 `actionId` 均须覆盖。不能仅凭同一 `EntryOperation` 合并分组。
2. 对 WAL，用业务规则和目标作用域内录到的 `SCGetActionResultA` 请求核定必需 ID，核对严格在先的 `SCQueueActionRep.actionids`、通知 ID、目标结果查询 Mock 及其作用域。四次排队不直接推定等待四个 ID。无法确定时返回缺失证据，禁止按数量猜测或自动扇出。
3. 例如单测量端依赖 A、B 两个 ID，MSC 计划覆盖两者即可，无需另配 ESC。只覆盖 A、只覆盖另一次调用、控制器不匹配或缺查询 Mock 均拒绝。一个依赖只选一个有效来源，重复计划不得重复计数。
4. [预检](../../internal/server/diff/scheduler.go#L536-L542)、[下发](../../internal/server/diff/scheduler.go#L591-L598)和[固化](../../handlers/golden_suite_handler.go#L386-L388)统一按目标取齐并排序相关出站记录，同一次执行复用已校验的 Mock 集合。推荐与校验不得把前 500 条当全集，分页未取全时明确报告，禁止用截断数据判定无依赖。
5. 固化时保留原始请求帧，套件合成记录传入 `RawReqPacket`，让[单向请求检查](../../internal/server/diff/event_injection.go#L245-L253)同样能拒绝 Oneway 注入目标。创建与执行时验证最终载荷、[环境策略](./44-intranet-access-policy-adr.md)、内部一致性摘要、`inject_ready`、UID 和白名单。仅在前置已 `PASS` 且目标作用域已激活后注入。保留 ADR-42 的重试上限和结果枚举，消费证据另按 D3.4 记录。

#### D1.3　单次例外、CI 与真实发布者在环

**M4-A 默认执行 `SIMULATED`。** 服务端从实际调用路径识别 [CI 门禁](../../handlers/gate_handler.go#L420-L438)，向共用调度逻辑传递可信触发上下文。`TriggerSourceCIGate` 对有状态入口始终要求有效快照和执行授权，禁止继承任何豁免。内部 `isAdmin=true`、请求自报来源和 Agent 配置都不能改变该规则。

- 有相应权限的操作者可在手工创建任务、固化或执行黄金套件时显式传 `allow_stateful_blind=true`，并填写跳过原因，例如验证超时分支。只放宽本次指定条目的缺计划检查，不放宽无效计划、访问权限、租户校验、租约和下游隔离。固化时只允许将缺计划条目保存为 `DRAFT`。激活、重跑、派生、跨套件和 CI 均不继承。
- 例外和配置变更写入 `sys_audit_logs`，记录操作者、原因、产品、目标环境、入口、条目、命中规则及结果。实际执行时再次核实权限与环境。

**M4-L 单独评审 `LIVE_PUBLISHER`，默认关闭。** [CSG PASSTHROUGH](../../internal/agent/csg/sim_controller.go#L232-L243)解析入口，Agent 在 eBPF 管理器存在时仍会[设置出站 Mock](../../internal/agent/server/http_server.go#L1174-L1228)。若排队 RPC 被代答，SC 不会因该调用产生真实动作。须先按第 5 节给出独立激励、同租户事件、ID 对应及消费证据。不能仅凭进程在线、MQ 端口豁免或人工提示确认放行。

- 拟用 `contract_agents.event_chain_mode_rules`（JSONB 数组，默认 `[]`）承载规则，不新增独立环境表或 Agent 全局模式开关。Agent 行提供产品与 `agent_id`，每条保存 `csg_endpoint`、`expected_uid`、目标架构进程、入口服务与操作、绑定或依赖组、`mode`、`reason`、`updated_by`、`updated_at`。仅 PRIVATE 所有者或 `contract_admin` 可维护，SHARED 由 `contract_admin` 维护。
- 依 D2.3 在创建与执行前严格匹配实际端点、进程、`resolved_uid` 与指定入口依赖。仅唯一命中 `mode=LIVE_PUBLISHER` 且在环证据成立时，真实来源才可替代该依赖的注入。无匹配、歧义、UID 缺失或环境漂移时取消豁免，回到 `SIMULATED` 复核。身份不明时禁止注入，无法排除真实来源并发时拒绝执行。无注入计划时也须独立校验 UID 并记录实际消费。
- 同一目标调用的同一依赖已启用本次真实发布且又提交注入计划时拒绝，提示二选一，不静默删除快照。**历史录制的 PUB 是计划来源，不参与在环冲突判断。** 在环声明不豁免固化，不改变 CI 规则。

#### D1.4　预览、推荐与诊断

录制预览与实际下发复用 D2 解析结果，去掉前端回退到全部绑定的逻辑。`SuggestEventInjectionPlans` 在零事件时仍加载绑定。重放弹窗、单包闭包预览和黄金固化抽屉展示相同的缺项及修复建议，选择入口时展示有序前置，出站调用只作为 Mock 证据。

- 未捕获所需 topic 时区分发布者未挂载、挂载后无事件和查询失败。提示核实发布者并重录，M4-C 启用后才展示导入入口。
- 已有事件时区分未勾选、缺前置、ID 不符、缺结果查询 Mock 及权限或能力不足。没有有效候选时不得显示“已有可用事件”。

### D2　只选择订阅者时补挂同租户发布者

#### D2.1　绑定来源与生效范围

`publisher_process_id` 和 `subscriber_process_id` 引用 `ArchProcess.ID`。`process_id` 是运行实例，PID 是操作系统进程号，三者禁止混用。建档时按产品与版本核实 WAL 订阅、SC 发布及控制器适用范围。

- [默认模板](../../models/contract_event.go#L75-L99)缺少服务与双方进程。套用模板或新建产品档案时，可沿 `EntryOperation → 当前产品版本的有效 ProtoOperation → ModuleService / ServiceContract → ModuleProcessBinding → ArchProcess` 生成候选。按 ADR-34 从契约正向展开实例名，禁止按实例后缀倒推。整个版本内唯一命中才可预填服务和订阅者候选。未认领、多命中、`MULTI_IMPL` 转人工。RPC 归属不能单独证明订阅或发布关系。发布者须另据配置、源码或现场记录确认。
- 允许保存未补齐的候选及多订阅者绑定，提示缺项与冲突。由有权限的负责人或 `contract_admin` 核实后启用。缺少发布者时告警，不把全部所选 PID 当作发布者。
- 录制、入库、推荐、重放使用同一套有效绑定规则。录制锁定源版本，重放复核目标版本和兼容性。按产品、topic、入口服务与操作、订阅者及发布者区分绑定。相同范围精确版本优先于全局版本，先判定覆盖再判断启用状态。显式禁用压制同范围的全局项和模板，不连带禁用其他版本或其他订阅者。
- 替换[推荐端补模板](../../internal/server/callgraph/event_match.go#L22-L46)、[调度端仅按 topic 和操作去重](../../internal/server/diff/event_injection.go#L395-L423)和[入库端按 topic 取首条](../../internal/server/recorder/event_ingestor.go#L168-L184)的分散规则。禁用、未配置、无匹配、查询失败分别诊断。模板只供建档，不自动恢复采集或授权。多订阅者共用一次发布时，保留适用绑定集合，禁止随机归到首个订阅者。

#### D2.2　目标选择与降级

`resolveSessionEventTargets` 按两条路径计算候选，常规录制和快速录制共用相同规则。

- **直接选择发布者**　仅给该发布者配置已确认的 topic，不附带其他进程的白名单。
- **仅选择订阅者**　已填 `subscriber_process_id` 时只按该字段匹配。为空才查 `entry_service_name` 的归属，两者都空才用 D2.1 的唯一操作归属定位历史候选。显式不匹配立即停止，声明矛盾或归属不唯一时提示修复。确认匹配后，按 D2.3 补挂发布者，记 `source=auto_publisher_heal`。只挂 `PUBSUB_ProduceDataOneWay`，不进入 RPC 录制范围，不占 RPC 帧预算。
- **预览与操作**　展示发布者实例、端点、PID、topic、来源和降级原因，允许按目标去勾。直接选择与补挂重复时合并已授权的组合并尊重去勾，启动前重新核实。去勾涉及有状态入口时提示风险，补挂、去勾和降级均留痕。

#### D2.3　同租户身份校验

按 `(agent_id, csg_endpoint, arch_process_id)` 精确查找发布者，交叉校验发布者和订阅者 `resolved_uid` 均已解析且相同。按 ADR-37 核实实际端点，Agent 在挂载前逐 PID 核验仍属目标实例且 UID 正确。自动补挂、在环授权与注入授权不得使用 [FindTargetProcessForEnv 的空端点或评分回退](../../internal/server/diff/csg_exec.go#L417-L462)。

现场同一租户同时运行测量端和曝光端 SC（Q3）。[一个运行实例可记录多个 PID](../../models/agent.go#L79-L105)。端点、UID 与架构进程一致只确定租户和候选范围。还须依据经核实的部署配置或发现事实，将控制器角色与当前 PID、适用 topic 对应。无法区分时跳过该补挂并提示核实，禁止按历史 PID、进程名或列表顺序猜测。

身份缺失、歧义、不同 UID、跨 Agent、发布者 `DISARMED`、进程退出、无权限、符号预检或挂载失败时跳过该补挂，不阻塞已有权限的 RPC 录制。写入 `session.process_diagnostics`，不得泄露不可见实例信息。授权路径无法核实时拒绝执行。补挂不改变进程布防状态、会话所有权或单机排他租约。

#### D2.4　协议、内核过滤与挂载回执

1. **按目标下发。** 扩展 [SyncMonitorReq](../../pkg/agentproto/protocol.go#L235-L244)，每个 `event_targets[]` 条目含 `process_id`、`arch_process_id`、`process_name`、`pids`、`expected_uid`、`source`、`topics` 和各 topic 对应的 `binding_ids`。同一条目中的 PID 必须具有完全相同的授权 topic 与绑定集合。否则拆分条目，即使 `process_id` 相同也不得将两组 PID 和 topic 分别合并。新协议的列表是唯一依据，显式 `[]` 表示不采，序列化须区分未传和空列表。禁止再合入 [RPC 诊断 PID、裸 PID 或全局 topic](../../internal/agent/server/http_server.go#L1516-L1567)。握手协商能力，旧字段仅供旧协议使用。旧 Agent 无法保证目标范围时，关闭该次事件采集并报告升级要求，禁止扩大范围。
2. **按组合过滤。** 当前 [pubsub_probe.c](../../pkg/ebpf/bpf/pubsub_probe.c#L87-L120) 使用两张独立表，会交叉放行 A/Y、B/X。保留 `pubsub_target_pids_map[pid]` 取得会话和进程身份，将 `pubsub_topic_whitelist_map` 的键改为 `{ __u32 pid; char topic[64]; }`。从同一 PID 和实际 topic 构造零初始化的键，在申请 ringbuf 空间前精确命中才放行。Go 与 C 对齐布局、终止符和长度边界，禁止截断造成别名。以去重后的组合数检查容量，超限或写表失败时清理未完成的挂载并明确降级。
3. **打通构建链。** 同步修改 `internal/agent/server/`、[采集控制器](../../pkg/transport/pubsub_uprobe_probe.go#L173)、[PubsubManager](../../pkg/ebpf/pubsub_manager.go#L143) 和 `pkg/ebpf/bpf/pubsub_probe.c`，取消全局 topics 与 PID 的交叉写入。按 [pubsub_gen.go](../../pkg/ebpf/pubsub_gen.go) 的 `bpf2go` 指令运行 `go generate -run pubsub_probe ./pkg/ebpf`，重新生成并提交 `pubsub_probe_bpfel`、`pubsub_probe_bpfeb` 两套 `.go` 与 `.o`。检查 Map 键、容量与内嵌对象，在目标内核验证 verifier、实际挂载、交叉拒绝和清理。编译工具仅在构建期使用。
4. **回执与对账。** Agent 针对每个发布者执行 `PrecheckSymbols`，返回会话、实例、PID、UID、绑定、topic、实际挂载状态与原因。裸 PID 归到首个 RPC 进程会污染信封 `ProcessID`，[进程名](../../pkg/transport/pubsub_uprobe_probe.go#L305)取自实际 PID，不能单凭名称验收。[接收端](../../internal/server/recorder/orchestrator.go#L1114)须保留信封实例身份，核对回执、PID、UID、绑定和入库事件。区分未纳管、用户去勾、降级未挂、已挂零事件和已捕获。

### D3　显式跨会话导入与注入审计

#### D3.1　来源和权限

默认由 `HydrateEventInjectionPlans` 强制同会话。仅显式传入不同的 `source_session_id` 才启用跨会话导入。服务端先限定产品和源会话，验证调用者的读取权限以及目标资产的共享范围，再读取对应事件。引用同产品无权访问的他人 PRIVATE 会话返回 403。跨产品、记录不存在、与所指会话不符或已清理统一返回 `422 EVENT_INJECTION_PLAN_INVALID`。禁止借导入将私有载荷自动公开。

#### D3.2　仅导入正向就绪通知

逐项验证源记录、topic、目标版本有效绑定、载荷结构及 SHA-256。仅允许经确认的同构正向就绪通知。对 [SCActionResultAvailableMsg](../../models/contract_event.go#L101-L110) 使用固定 16B 布局，校验 `errorCode == 0 && isCancelled == 0`，从偏移 8 取 `actionId`。禁止借自定义偏移绕过解析。**异常错误码和取消分支的负向回归采用同会话原样录制重放。** 上下文相关业务数据须补齐发布者重录，不提供跨会话模板复用。

#### D3.3　服务端只改写一次

> [ADR-44 §2](./44-intranet-access-policy-adr.md) 调整此处和 D1.3 的共享环境授权依据。最终载荷、前置依赖与消费证据仍须逐项核实。

同一历史通知按已核定的必需 ID 展开为多条独立计划。每条跨会话计划显式给出唯一的原始 ID 到目标 ID 的映射。即使原始 ID 也在前置返回集合中，仍核验并应用指定映射。拒绝缺项、映射链、重复目标依赖及目标未出现在对应前置 Mock 中的计划。

1. 服务端保存 `source_session_id`、`source_event_record_id`、源摘要和独立的 `original_action_id`。生成最终 `PayloadSnapshot`、`injected_action_id` 与最终摘要，清空发往 Agent 的 `ActionIDRewriteMap`。
2. 对最终载荷、目标、依赖和规则计算内部一致性摘要，另行核对[共享环境策略](./44-intranet-access-policy-adr.md)。普通任务、黄金套件、CI 及变异重放共用该步骤。重录后按新证据校验，无需重新开启环境。`ReplayItem.EventInjectionSnapshot` 和 `GoldenSuiteItem.EventInjectionSnapshots` 保存自包含数据，源分区清理后无需再次读取源事件。
3. [preparePlanPayload](../../pkg/replay/event_orchestrator.go#L318-L340) 只核验最终载荷、摘要和目标 ID。轨迹的 `OriginalActionID` 取服务端保存的原始值，`InjectedActionID` 取核验后的目标值。不得再执行映射或从最终载荷反推原始 ID。新协议收到非空映射或核验不一致时拒绝注入，未协商能力的 Agent 不执行跨会话改写计划。

#### D3.4　稳定的计划标识与消费证据

- [AssignServerIdempotencyKeys](../../internal/server/diff/event_injection.go#L441-L456) 为每条计划生成唯一稳定的 `baseKey`，例如 `taskID:targetRecordID:eventRecordID:planIndex`。同一任务内冻结计划顺序。`EventInjectionPlan.IdempotencyKey` 保存 `baseKey`，[EventTraceEntry](../../pkg/agentproto/contract_event.go#L66-L86) 新增 `PlanIdempotencyKey` 原样回传，`IdempotencyKey` 继续记录 `baseKey:attempt`。例如第二次成功时分别为 `42:863:901:0` 与 `42:863:901:0:2`。
- [审计落库](../../internal/server/diff/event_injection.go#L694-L707) 按任务与完整 `PlanIdempotencyKey` 精确关联，逐计划记录来源、原始及注入 ID、最终摘要、`targetUID`、尝试次数和结果。禁止按 `recordID` 覆盖、模糊前缀匹配或把尝试键与计划键直接比较。无法关联的旧轨迹单列诊断。
- **同会话自 M4-B 起执行消费时间窗检查。** 在目标作用域激活后按目标条目与注入 ID 登记等待者，紧靠首次发送前记录起点。只认起点后对应作用域内匹配 ID 的结果查询 Mock 命中，包括发送过程中到达的快速回调。更早的命中只作诊断，重试不重置首次起点。分别记录注入、消费与基线结果。验收须逐个核对必需 ID，单独的 `PASS` 不足以证明消费。

### D4　投递侧捕获及绑定发现（暂不立项）

优先从 `Publisher::Publish`、`Subscriber::Subscribe` 与部署配置静态提取候选，经授权负责人审核。若跨机发布者确实无法纳管，再验证 dopra client 查到 `tagSubTopic.acSubTopicName[64]` 后调用 `pfnDataFunc` 或 `pfnCallback` 的路径。立项前提供无调试符号环境的符号可得性、防内联、偏移稳定性、每消息必经性及完整单条 `DataWithTrace` 证据。保持采集前白名单过滤。

启用 `DELIVER` 前须设计跨侧及多订阅者去重，含 `occurred_at` 的现有唯一索引无法合并时间不同的副本。推荐优先 `PUB`、必要时用 `DELIVER`，对账按侧分开统计。

## 4. 交付顺序与验收

M4-P0 独立优先合入，随后先取得同租户联合录制的成功重放对照。M4-A 强制门禁切换前使用重置后新建的套件核查 CI。M4-B 按已核实的控制器范围启用。当前暂缓 M4-C，M4-L 保持关闭。以下为评审估算，真机排期和在环可行性以第 5 节为准。

| 阶段 | 交付范围与主要影响模块 | 工作量 |
| --- | --- | --- |
| M4-P0　执行顺序 | §1.3。`internal/server/diff/{scheduler,event_injection}.go`、`internal/server/callgraph/{event_match,closure}.go`、`handlers/golden_suite_handler.go` 和选择界面 | 约 1–2 人日 |
| M4-A　门禁与绑定治理 | D1 仿真路径、D2.1。`models/`、`handlers/`（黄金固化、CI、派生和绑定）、`internal/server/{diff,callgraph,recorder}/`、录制和重放工作台、`CallChainWorkbenchPage/GoldenCurateDrawer.tsx` | 约 3–5 人日 |
| M4-B　发布者补挂 | D2.2–D2.4 及 D3.4 消费确认。`internal/server/{recorder,discovery,diff}/`、`pkg/agentproto/`、`internal/agent/server/`、`pkg/transport/`、`pkg/ebpf/`、`pkg/replay/`、录制与对账界面 | 原 3–5 人日仅覆盖应用层，另估 eBPF 生成、兼容及真机回归 |
| M4-C　跨会话导入 | D3。导入接口与选择界面、`internal/server/diff/`、`models/`、`pkg/agentproto/`、`pkg/replay/`、快照与审计 | 按需，核实历史样本和授权后估算 |
| M4-L　真实发布者在环 | D1.3 独立规则、配置界面、调度授权、Agent 实际环境核验和消费观测 | 证据通过评审后单独估算 |

### 4.1 必须覆盖的验收场景

- **M4-P0**　逆序勾选 `[863,848]` 且 848 确实更早时，推荐、闭包、固化、校验与普通下发均为 `848 → 863`。覆盖 §1.3 的黄金套件正反例、相同时间戳、相同序号、时间与序号相反、缺前置及存量调序。
- **M4-A**　零事件、有事件但去勾、多目标漏一条、必需 ID 漏一个、错误控制器均不放行。单端等价 topic 覆盖齐全可通过。验证第 501 条关键 Mock、重复固化、校验失败零残留、草稿激活重验、例外缺原因拒绝与 CI 不免检。禁用规则不被模板恢复，按 ADR-34 验证实例名匹配。
- **M4-B**　同租户只选 WAL 时 SC 只采事件。覆盖同一 `process_id` 下两个 PID 的场景。用隔离测试 topic 验证 A/X、B/Y 各捕获，A/Y、B/X 均在内核过滤。回执与入库身份一致。去勾、空列表、旧 Agent、端点未命中、跨 UID、`DISARMED` 与失联均不误挂，降级有记录。和联合录制作对照，两组分别满足全部必需 ID 的作用域消费确认和基线 `PASS`。
- **M4-C**　覆盖 403/422、错误码与取消通知拒绝导入、同会话负向回归、原 ID 也在目标集合、重试成功与同目标一成一败。对已证明需要四个 ID 的样本，验收四条独立计划、4/4 消费、四条可区分的审计和基线 `PASS`。源分区清理后任务与套件快照仍可使用。
- **M4-L**　同机切换端点、UID 或入口不继承豁免。历史 PUB 与注入计划可共存，本次真实来源与同一依赖注入冲突时拒绝。缺少在环证据、命中多条规则或目标漂移均不得免检。

### 4.2 共同约束

遵循 [ADR-22](./22-pluggable-transport-driver-and-mesh-capture-adr.md)、[ADR-23](./23-dophi-mesh-uprobe-bypass-capture-adr.md) 和 [ADR-33](./33-rpc-record-and-call-chain-terminology-unification-adr.md)。保持 DOPHI CROS RPC 与 Protobuf 边界，仿真重放使用 `tcp://`，`MOCK_MISS` 不向真实下游转发。保留 SHARED/PRIVATE 所有权检查（403）和单机排他租约（409）。不修改或重编 dopra、swp、Broker。Agent 纯 Go、零 CGO、零子进程。

`ARMED` 零 uprobe，仅在 `CAPTURING` 用匿名 `perf_event_open` 挂载。完成、取消、`/purge`、主控失联 5 分钟及退出信号五条路径均须幂等清理。各阶段执行仓库测试、构建、`make lint`（含 `lint-docs` 与 `lint-arch`），内核实测另留回执。

## 5. 待现网进一步确认

**2026-12-18 回填范围**　依据现场《ADR-43 v1.2.0 合并核对结论与 §5 遗留清单 Q1–Q7 回复》和 `7d98643` 代码复核。现场数据限产品 5359 的测试回放环境，真机仅做只读检查，未触及业务环境、未挂载新探针。下表区分可据此采取的行动与仍待验证的推断。后续证据按编号补充日期、脱敏环境、构建版本、负责人及工单。

| 编号 | 本轮确认的事实 | 尚缺证据与处置 |
| --- | --- | --- |
| Q1　顺序 | session 12 的 848（`seq_no=5`，`1797574554316876906 ns`）早于 863（`seq_no=10`，`1797574554325755595 ns`）。事后无排序查询返回 `[848,863]`，未查到该会话的重放任务或下发记录 | 时序确认。无法从事后查询反推当次勾选序或 422 原因。复现时同次记录接口、请求 ID 列表、查询结果、校验输入和计划。M4-P0 可先行 |
| Q2　重放 | task 20 的 834 通过（5.85 ms），4 次 `SCQueueActionA` 均 `SCOPED_HIT / EXACT_HASH`，未见 `SCGetActionResultA`。841 阶段 `GetExceptionConfig` 两次 `MOCK_MISS`。另有 task 18、19 带 4 条计划仍均 `FAILED`，各通过 0/2 | 缺通知与 task 20 症状相符。尚无成功重放对照。先核查 18、19 的条目结果和消费轨迹，再判定各轮所需 ID，见 §5.1 |
| Q3　归属 | 同机多租户，同租户测量端 M 与曝光端 E 为不同 SC 进程。45 条 MSC 的 PUB 均指向 M，ESC 为 0 条。入口均为 `WALService-WALService / WALGetResultPeriodicScanA` | 绑定 1（MSC）修正候选为发布者 `3(sc)`、订阅者 `2(wal)`。绑定 2（ESC）双方及适用版本待核实。共存不能证明可互替，禁止批量对调 |
| Q4　真机 | 测试机 `x86_64`、内核 `6.4.0-150700.51-default`，BPF、uprobe、perf 配置与 BTF 可见。SC 和 WAL 均映射导出目标符号的 `libdophipubsub.so`，Broker 端口与 Agent 回执一致 | 只读检查支持进入隔离验证。补 Agent 构建版本、符号预检、verifier、实际挂载、峰值组合数及交叉拒绝回执。`uprobe_events` 当时为空不能证明匿名探针五出口均已清理 |
| Q5　在环 | task 20 使用 `PASSTHROUGH`，4 次排队均由 Mock 代答，未发现匹配本轮 ID 的独立激励 | 测试环境的 M4-L 保持关闭。申请启用时补同次触发、发布、消费时序及 UID |
| Q6　历史数据 | 会话 8、9 为 SHARED，10、12 为 PRIVATE。45 条 16B 通知均满足 `errorCode=0 && isCancelled=0`。未发现必须保留且不可重录的样本 | 优先重录，暂缓 M4-C。保留会话 11 作负向对照。异常与取消分支需同会话样本，私有载荷共享仍须另行授权 |
| Q7　黄金套件 | 仅套件 1 在用。条目 1 源自 700，条目 2 与草稿 3 同源于 709。生效顺序为 `1 → 2`。task 19 为该套件的 CI 回归 | 从两条生效条目核对前置与快照。草稿未进入本次执行，不据同源直接合并或删除。M4-A 切换前完成 §5.2 的 CI 对照 |

**Q1 的证据边界。** [推荐函数](../../internal/server/callgraph/event_match.go#L533-L556)在前置未被选中或勾选序颠倒时产生告警。普通任务的 [422 校验](../../internal/server/diff/scheduler.go#L378-L392)使用重新查询的记录数组，前置缺失或排在目标之后都能触发相同错误。[固化入口](../../handlers/golden_suite_handler.go#L406-L419)当前只补齐载荷。仅排序请求 ID 不能替代 §1.3 的查询和执行序修复。

**Q3 的变更范围。** 两条绑定现均为 `version_id=0`、发布者 `2(wal)`、订阅者空。由 `contract_admin` 在核实产品版本与影响面后单独处理 MSC，保留变更前值与审计。若证据仅覆盖测量端指定版本，使用对应范围的规则，不直接推广到全局。ESC 不据此启用补挂。

### 5.1 逐个 actionId 的核对记录

会话 8 的事件 18–21 和套件 1 的四条快照提供了测量端样本。已知 ID 为 `1000090`、`1000091`、`1000092`、`1000093`。仍需逐条对应前置应答、通知及结果查询，不能据此推定 task 20 等待全部四个 ID，或把这组 ID 跨任务套用。

| 运行与目标 | 前置返回 ID | 通知或注入 ID | 结果查询、作用域与时间 | 消费及基线 |
| --- | --- | --- | --- | --- |
| task 20，841 | 834 排队 4 次，SNO 49–52，返回 ID 待取 | 零事件、零计划 | 未见结果查询 | 无消费证据，`MOCK_MISS` |
| task 18、19，套件条目 2 | 条目 1 的排队返回值待核 | 各 4 条计划，实际注入待核 | 按下方查询逐任务、逐 ID 展开 | 消费待核，均 `FAILED` |
| 联合录制重放（M4-P0 后） | 待填 | 待填 | 待填 | 待填 |
| 仅选 WAL 重放（M4-B） | 待填 | 待填 | 待填 | 待填 |

**先查失败条目。** 两次套件回归均报告 `mock_hit=5`、`mock_miss=0`、`violation_count=1`。任务级 `mock_events` 为 JSON `null`，不能据此判断是否注入或消费。[条目轨迹](../../internal/server/diff/scheduler.go#L2262-L2295)写入 `contract_replay_items.event_trace`。服务端[汇总条目结果](../../internal/server/diff/scheduler.go#L2307-L2314)与[统计拓扑违规](../../internal/server/diff/scheduler.go#L2337-L2355)分开执行。还须区分 [Agent 标记的前置完成](../../pkg/replay/executor.go#L683)和后续服务端基线对比，不能从 0/2 推定前置从未解锁。

以上编号仅为历史分析记录。复验一律重录。下列只读查询用 psql 变量 product_id、suite_id、task_id 指向本轮产品、套件和任务。保留无轨迹条目，不输出载荷。若轨迹缺失，继续核对 Agent 回执、条目 `mock_trace`、`failed_layer`、字段差异、断言和 CI 违规明细。历史轨迹的 `injected_at_ns` 在[注入调用返回后](../../pkg/replay/event_orchestrator.go#L279-L286)写入，不能充当 D3.4 的首次发送起点。

```sql
SELECT t.id AS task_id, t.result_status AS task_status, t.violation_count,
       i.suite_item_id, i.seq_no, i.result_status AS item_status, i.failed_layer,
       CASE WHEN jsonb_typeof(i.event_injection_snapshot) = 'array'
            THEN jsonb_array_length(i.event_injection_snapshot) END AS plan_count,
       e.trace ->> 'event_record_id' AS event_id,
       e.trace ->> 'injected_action_id' AS action_id,
       e.trace ->> 'status' AS event_status, e.trace ->> 'attempts' AS attempts,
       e.trace ->> 'consumer_operation' AS consumer_op,
       e.trace ->> 'consumer_tier' AS consumer_tier,
       e.trace ->> 'injected_at_ns' AS injected_ns,
       e.trace ->> 'consumed_at_ns' AS consumed_ns
FROM contract_replay_tasks AS t
LEFT JOIN contract_replay_items AS i ON i.task_id = t.id
LEFT JOIN LATERAL jsonb_array_elements(
    CASE WHEN jsonb_typeof(i.event_trace) = 'array'
         THEN i.event_trace ELSE '[]'::jsonb END
) WITH ORDINALITY AS e(trace, n) ON true
WHERE t.product_id = :product_id AND t.golden_suite_id = :suite_id AND t.id = :task_id
ORDER BY t.id, i.seq_no, e.n;
```

若条目有计划但无轨迹，先核对 Agent 实际收到的计划和结果回传。若为 `inject_disabled`，核对前置完成状态与注入器就绪情况。若为 `injected_not_consumed`，核对控制器、ID、目标作用域和查询 Mock。若已逐条确认消费但基线仍失败，按失败层定位应答或断言差异。

首次取得成功对照时，每个 ID 单独一行，注明是否必需及其依据、发布者与 topic、触发时间、结果查询命中时间和基线结果。两次独立运行的 ID 数值无需相同。

### 5.2 架构决策回填

- **建议先行**　M4-P0 不依赖现场 422 的唯一归因。历史编号仅为问题背景，验收一律使用新录制证据。修复后优先用同租户 WAL 与 SC 联合录制建立成功重放对照，再验证仅选 WAL 的补挂路径。
- **CI 切换条件**　按当前绑定，条目 1 的 `WALRequestPeriodicScanA` 为前置生产者，自身不要求就绪计划。确认条目 2 的四条计划均引用条目 1，并与实际消费一致。[手工执行](../../internal/server/diff/scheduler.go#L1361-L1365)和 [CI](../../internal/server/diff/scheduler.go#L1586-L1590) 仅加载 ACTIVE 条目。草稿 3 在激活前独立复核。同源目标与重复前置不同，尚无证据表明本套件发生前置覆盖。若需重固化，从会话 8 新建对照套件，验证通过后再切换并保留原套件回滚。
- **待批准**　ADR 保持 `Proposed`。适用版本、灰度范围、切换与回滚条件、责任人、批准人和日期待架构师回填。
