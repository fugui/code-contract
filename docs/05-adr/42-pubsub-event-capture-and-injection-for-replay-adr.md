# ADR-42: Pub/Sub 契约事件捕获与纯 Go 重放注入

- **决策状态**：`Accepted`（由原 ADR-42/43/44 与独立复核报告合稿定版，评审项已全部闭环）

| | |
|---|---|
| 文档编号 | ADR-42 |
| 文档版本 | v1.1.0（在 v1.0.1 捕获/纯 Go 注入闭环基础上，补齐录制台账/事件解剖/重放闭包自动推荐/调用链树与泳道融合/拓扑只读叠加/大盘统计全栈展示） |
| 日期 | 2026-12-18 |
| 关联特性 | `F-replay-event-channel`（新增） |
| 关联设计 | [数据面与 CROS RPC 引擎](../02-design/02-data-plane-and-cros-rpc-engine.md)、[控制面与控制台](../02-design/04-control-plane-and-web-console.md)、[数据库 Schema](../02-design/05-database-schema.md)、[RPC 重放操作指南](../06-ops/03-rpc-replay-operations-guide.md)、[Dophi Pub/Sub 协议参考](../07-references/04-dophi-pubsub-protocol-reference.md) |
| 演进关系 | 延续 ADR-31（RPC 重放端到端核验）与 ADR-22/23（传输驱动与探针卫生）；扩展 ADR-33（调用链与契约术语）至事件通道；严格遵守 ADR-21 D1（纯 Go 零外部子进程）；复用 ADR-37（同机多租户运行时归属与拨号目标解析）与 ADR-39（黄金套件快照与变异边界） |

---

## 1. 背景、实证根因、缺口与否决方案

### 1.1 实证根因：`WALRequestPeriodicScanA` + `WALGetResultPeriodicScanA` 重放超时

在 `WALRequestPeriodicScanA`(343) + `WALGetResultPeriodicScanA`(350) 链路对重放中，Request（343）约 6.4ms `PASS`，但 GetResult（350）在重放执行器 5s 窗口下必然 `TIMEOUT`（若放任 WAL 等满 `wal_config.json` 的 `reqGetResultTimeoutDefault=25s`，WAL 会返回 `0x7ec05` 逻辑动作超时错误，而非成功应答）。经 DB 报文、活体日志、源码走读与抓包/探针实证，根因如下：

1. **GetResult 依赖进程间异步事件推送，而非下行 RPC 应答**：
   - 录制期完整链路：WAL 发起 `SCQueueActionA`（CROS RPC）→ SC 本地 `ActionIdGenerator` 生成 `actionId` 并经 `SCQueueActionRep.actionids` 返回 → SC 动作完成后通过 `ActionService::SendResultAvailableMsg` (`sc/ActionService.cpp:274`) 调用 `swp::pubsub::Publisher::Publish("MSC_PARA_EVENT", SCActionResultAvailableMsg)`；
   - 载荷仅 16B（`errorCode:8B @0`，`HGXY_ERR_CODE = unsigned long long`，见 `HGXY_type.h:72`；`actionId:4B @8`，`HGXY_INT32` 有符号整型；`isCancelled:4B @12`，与附录 A.3 spike 帧 `0A 10` 16B `rawData` 吻合），在 SWP 层由 `Publisher::PubsubDataWithTrace` (`Publisher.cpp:253-268`) 外包 `DataWithTrace` protobuf（field 1 `rawData`、field 2 `traceId`、field 3 `spanId`、field 4 `fatherSpanID`）；
   - 事件经本机 DophiServer Broker 中转：**控制面**走域套接字 abstract socket `@broker_ns<uid>`（`DLNK` 协议），**数据面**走宿主机 IP TCP（`*MQ*` 协议，端口由 Keeper 端口池动态分配并经 `0x8003` 应答下发，实测未必等于 `32500 + userId`）；
   - WAL 进程内 `sclof` 订阅者（`SyncControlLogicFacilitySC.cpp:52`）回调 `PhysicalActionResultAvailable`，随后调 `SCGetActionResultA`（CROS RPC，已在现有录制/Mock 面内，可被 `SCOPED_HIT` 代答）取真实结果填充 `logicalResultMap`，唤醒 GetResult 长轮询。
2. **现有数据面对事件通道完全不可见**：eBPF `connect4` 重定向、`EgressProxy` 以及 `DRT_WriteBulk`/`DRT_ReadNoCheckLen` uprobe 仅覆盖 CROS RPC（TCP 与 `dophi_mesh://` VPI SHM-ring），pubsub 客户端独立收发且不经过 DRT，导致录制期事件丢失、重放期 `mock_trace = null`。
3. **近期止血基线**：提交 `24f6424` 已先落地任务超时预算按条目数缩放、零出站超时诊断提示与隔离护栏；本 ADR 进一步补全事件通道的捕获与重放注入闭环（缺口只是那 16B 载荷及其 `DataWithTrace` 外壳）。

### 1.2 现状缺口表

| 编号 | 缺口 | 影响 |
|---|---|---|
| G-1 | 事件通道不在录制面：pubsub 发布不经过 TCP 代理与 DRT uprobe | 结果就绪类接口录制缺失，无法还原异步因果链 |
| G-2 | Agent 无纯 Go Broker 事件发布客户端与因果注入编排 | 重放无法补发事件，GetResult 类链路对 item 2 必然超时 |
| G-3 | 契约模型无事件绑定、`stateful` 拦截与快照语义 | 工作台无法前置拦截单条盲放，黄金套件缺少事件载荷资产 |
| G-4 | 主从信封协议与握手能力声明无事件通道字段 | 主控无法感知 Agent 事件捕获/注入就绪态并传输事件采集帧 |
| G-5 | 契约事件缺少受控术语约束 | 存在违反 ADR-33 术语静态门禁（`lint-arch`）风险 |

### 1.3 否决方案表

| 编号 | 方案 | 否决理由 |
|---|---|---|
| R-1 | 拉长重放超时窗口（30s/60s） | 实证证伪：WAL 等满 25s 返回 `0x7ec05` 错误应答，拉长窗口只会变成基线比对失败，不会 `PASS` |
| R-2 | `LD_PRELOAD` 拦截业务进程 PSSAF 调用 | 需修改启动环境并重启业务进程，违反「不中断现网业务」红线 |
| R-3 | 修改或劫持 DophiServer（Broker） | vendor 组件不可修改，且违背隔离与零侵入原则 |
| R-4 | 引入 Broker 持久化 / MQ 补偿模式 | PSSAF MSG 模式为 fire-and-forget；引入持久化会改变被测系统拓扑 |
| R-5 | 仅解析 DOTR/cctrace 跟踪日志作为数据源 | 无原始载荷、时延大、无注入能力；降级为录制期对账辅通道 |
| R-6 | CGO 链接 `libPSSAF.so` 进 Agent（Go）进程 | 拖入 26+ C++/VOS 依赖并破坏故障域隔离，直接违反 `cmd/agent/deps_test.go` 九包纯 Go 零 CGO 红线 |
| R-7 | 新增 C++ sidecar 伴生进程（`pssaf-injector`） | 虽在初稿曾作为备选，但已通过 269 行 `CGO_ENABLED=0` 纯 Go 发布 spike 实证 2/2 逐字节一致交付。C++ sidecar 需破例放开 ADR-21 D1 零外部子进程红线，并持续承担 `go:embed`/x86 宏锁定/glibc 基线/临时文件可执行性/子进程防 `connect4` 劫持等治理负债，因此否决 |

### 1.4 总体红线

1. **`dopra/swp` 零修改**：全程不修改、不重编译、不替换任何 `dopra`/`swp` 组件（含 DophiServer Broker）。捕获只读采样，注入经由 Broker 常规发布路径。
2. **Agent 纯 Go / 零 CGO / 零外部子进程（ADR-21 D1 不变）**：捕获侧仅增纯 Go + eBPF；注入侧由 Agent 内嵌纯 Go 协议包实现，`cmd/agent/deps_test.go` 现有零 CGO、零 `os/exec` 防腐守卫完全保持，不新增任何外部伴生二进制。
3. **业务 topic 硬禁删**：注入器不得构造或发送任何 topic 删除帧；连接生命周期清理仅限「断开连接 + Broker 断连自愈」。
4. **单 uid 单系统租户隔离**：一个 Linux `uid` 代表一套完整独立系统，本方案不支持、也不需要跨 uid 通信。目标 Broker `@broker_ns<uid>` 严格限定为目标进程所属 uid，越权拦截返 `403`。
5. **fail-closed 与探针卫生**：捕获遵循 `ARMED` 待命零挂载、仅 `CAPTURING` 期间挂载、五出口幂等清理；注入预检失败仅禁用注入能力，不影响捕获；注入失败只记录 `event_trace`，严禁外泄替代请求至真实下游。

---

## 2. 核心架构决策（D1 ~ D7）

### D1 事件捕获：发布侧主挂载点 `PUBSUB_ProduceDataOneWay`（纯 Go + eBPF uprobe）

1. **发布侧唯一主挂载点 = `PUBSUB_ProduceDataOneWay`**：
   - 经 `dopra`/`swp` 源码考证与活体 `perf probe` 实证，pubsub 收发路径与 `DRT_WriteBulk`/`DRT_ReadNoCheckLen` 零交集，必须新增独立 eBPF 程序 `pkg/ebpf/pubsub_probe_*.o`（不复用 DRT BPF 源码与寄存器逻辑）。
   - `DataWithTrace` 序列化包裹发生在 SWP 层的 `Publisher::Publish` (`Publisher.cpp:253-268`)，而非 dopra 内部；因此 dopra C 导出符号 `PUBSUB_ProduceDataOneWay(hTopicHandle, pcMsgBuf, uiBufLength, pstAttr)` (`pubsub_trans_cache.h:165-166`) 入口处：
     - `rdi` (`hTopicHandle`) 指向 `DOPHI_PUB_TOPIC_S`，首字段为 16B 链表节点，偏移 `+16` 处即 `acPubTopicName[64]`（`pubsub_client.ph:296-300`），eBPF 可在入口直接读取 topic 名并按归因白名单过滤，避免高频无关事件洪峰（已通过 `perf probe` 3/3 活体命中验证）；
     - `rsi` (`pcMsgBuf`) 与 `edx` (`uiBufLength`) **直接就是已序列化的 `DataWithTrace` 字节流**，与重放注入载荷 100% 同构；
     - 位于传输抽象层之上，同时覆盖 socket 与 UC（`pfnMsgSendFunc`）两种底层传输，彻底规避 `PUBSUB_SendMsg` 线上帧无 topic 名及 UC 模式失效的盲区。
   - 如后续遇到需要捕获同步可靠发布的场景，可按需扩展挂载 `PUBSUB_ProduceDataSync`（启用前须实测核验参数偏移）。
2. **投递侧（DELIVER）与数据源口径**：
   - **重放数据源严格取发布侧（PUB）单消息粒度记录**：1 次 `PUBSUB_ProduceDataOneWay` = 1 条契约事件记录，与投递侧广播副本数无关。
   - `*MQ*` 数据面接收入口（`PUBSUB_ClientUcMsgRecv` / `PUBSUB_MsgRecv`）的线上帧仅携带 Broker 分配的 `topicId` 而无 topic 名，无法在无注册阶段上下文的情况下可靠还原 topic 白名单；因此 M1 不强制挂载投递侧底层 MQ 帧 uprobe，录制结束对账以发布侧 PUB 计数对比 WAL `Host.log` / DOTR 跟踪计数为准（偏差期望为 `0`）。后续若确需补充投递侧观测，应挂载可取得 topic 名的上层订阅回调分发入口。
3. **符号解析、归属与生命周期**：
   - 沿用 `pkg/transport/drt_symbols.go` 的运行期 ELF 符号地址解析机制（无需目标 `.so` 携带 debuginfo，绝对偏移 uprobe 挂载已实证可行）；关键符号缺失时置 `probe_ready=false` 显式降级，不阻塞其余 RPC 录制能力。
   - 目标发布进程按 ADR-37 运行时归属规则锁定，生命周期严格遵守 ADR-22/23 探针卫生红线（`ARMED` 待命零挂载、`CAPTURING` 期间挂载、完成/取消/`/purge`/主控失联 5 分钟/退出信号五出口幂等卸载）。

### D2 事件注入：Agent 内嵌纯 Go 协议客户端（`pkg/dophi_pubsub`）

1. **包定位与防腐守卫**：新增纯标准库包 `pkg/dophi_pubsub`（复用 `pkg/csgdlink` 32B `DLNK` 帧头与 `REGISTER 0xFF00` 编解码），纳入 `cmd/agent/deps_test.go` 九包零 CGO、零 `os/exec`、零 SQL 守卫。
2. **7 步纯 Go 发布流程（已由 269 行静态 spike 实证 2/2 逐字节交付）**：
   - `STEP1`：连接本租户控制面 abstract socket `@broker_ns<uid>`（必须使用 **110B 全长 `sockaddr_un`** 末尾补零匹配内核精确长度校验，否则 `ECONNREFUSED`）；
   - `STEP2`：发送 `DLNK REGISTER (0xFF00)`（DLNK 传输层返回 `0xFF01 REGISTER_ACK`，其中 `uiRst=0` 为 `VOS_OK` 成功，区别于 PUBSUB 业务层 `0x8001`/`0x8003` 的 `uiRst=1`=`LNK_LINK_REQ_ACK_OK`；且 Broker 对每个 DLNK ack 会重复发送两次，接收侧按 `(subType, corrID)` 去重）；
   - `STEP3`：发送 `PUBSUB CONNECT (0x0001)` 获取 `connID`；
   - `STEP4`：发送 `TOPIC_PUB (0x0003)` 注册目标 topic 发布者身份，从应答 `0x8003` 提取 Broker 分配的 `topicId` 及 MQ 数据面宿主机 IP/端口（偏移 22 为端口、24..28 为 IPv4，直取 `0x8003` 实值；仅显式传入正整数 `ExpectedUserID` 时才启用 `32500 + userId` 校验）；
   - `STEP5`：TCP 建连 MQ 数据面；
   - `STEP6`：发送 `*MQ* msgType=0` 发布注册并校验 `msgType=1` 应答 `ackResult=0`；
   - `STEP7`：发送 `*MQ* msgType=8` 发布数据（CACHE 头必须严格对齐 C 基线 `uiMsgNum=0, ucPartitionNo=0, ucIsOneway=1`，`msgId=0xFFFFFFFF`）。
3. **`DataWithTrace` 构造与 `trace_id` 策略**：
   - Go 侧构造 `DataWithTrace` protobuf wire format（field 1 `rawData` / field 2 `traceId` / field 3 `spanId` / field4 `fatherSpanID`），`rawData` 取事件载荷快照。
   - 重放注入**生成全新的 `replay_trace_id`**，不复用录制期 `trace_id`，防止录制链与重放链在 DOTR 中串线污染归因；`event_trace` 记录 `recorded_trace_id → replay_trace_id` 映射。
4. **无副作用启动自检与生命周期自愈**：
   - Agent 启动或预检时执行只读性质自检：走 `STEP1~STEP4` 对隔离自检 topic 做 `TOPIC_PUB` 注册、校验 `topicId` 与 MQ 地址有效后立即断开，不做任何数据发布、不触碰业务 topic；自检失败置 `inject_ready=false` 并在 `--doctor` 显式上报，捕获功能不受影响。
   - **五出口幂等清理与断连自愈**：任务完成 / 取消 / Agent 退出 / 主控失联 5 分钟 / 退出信号五出口统一关闭 MQ 与 DLNK 连接。源码实证客户端断开后 Broker 经 `EPOLLHUP/RDHUP` → `PUBSUB_BrokerLinkFaultProc` → `pubsubBrokerConnectDestroy` → `pubsubBrokerCleanPubList`（`pubsub_broker.c:877`）自动清理发布者记录（`topic` 节点仅在 brokerdata 空表时清理），无需也严禁发送主动删除 topic 帧。
5. **`connect4` 互操作豁免**：
   - Agent 自身 PID 已在 `pkg/ebpf/bpf/cros_probe.c:336` (`pid == cfg->agent_pid`) 获得出站豁免，注入连接不会被劫持。
   - `REPLAY_MOCK` 期间被测 SUT 若重连或建连 Broker MQ 端口（由 `0x8003` 探测或注入应答获取的实值，探测不可用时回退 `32500 + userId` 经验预估），需在捕获面配置中增加该租户 MQ 目的端口白名单豁免，防止被 `connect4` 误重定向至 EgressProxy。

### D3 协议承载、能力声明与数据模型

1. **WebSocket 信封与能力声明**：
   - 56B 定长信封头新增 `EventType 0x09 = EventContractEvent`（承载契约事件采集帧，显式区别于 `EventCSGObservation 0x08` 与 CSG 服务发布 `PUB_STUB`）。
   - **不占用** ADR-22 的传输驱动 `Cap*` 位图（pubsub 不是传输驱动）。`HandshakeResp` 新增顶层结构：
     ```json
     "contract_event": {
       "supported": true,
       "probe_ready": true,
       "inject_ready": true,
       "mount_points": ["PUBSUB_ProduceDataOneWay"]
     }
     ```
2. **事件存储表 `contract_event_records`**：
   - 沿用 `models/partition_manager.go` 中 `contract_rpc_records` 的物理分区规范：按 `occurred_at` 执行 PostgreSQL 按日 `PARTITION BY RANGE (occurred_at)`，主键含分区键 `(id, occurred_at)`，配套预建与日常 `Ensure` 自动维护；
   - 核心字段：`id, occurred_at, product_id, session_id, topic, side(PUB|DELIVER), payload_bytes bytea, payload_json jsonb, trace_id, span_id, father_span_id, correlation jsonb, pid, process_name, tenant_root`；
   - 索引：`(session_id, topic, occurred_at)` 组合 B-Tree 索引，以及在 **`correlation`（`jsonb`）与 `payload_json`（`jsonb`）** 上按分区建立 GIN 索引（不在 `bytea` 列建 GIN 索引）；
   - 去重键：`(topic, trace_id, sha256(payload_bytes))`，并按单条事件消息粒度落库（若底层出现批量载荷，按消息条数拆分为独立行）。
3. **分区 DROP 弱引用与双端快照**：
   - 遵循 `ReplayItem.RecordID` 可空弱引用先例：创建包含 `EventInjectionPlan` 的重放任务时，将引用到的 `payload_bytes` 与 `correlation` **全量快照**进 `ReplayItem`（允许源事件分区过期 DROP）；
   - 从录制记录派生或固化黄金套件条目（F-25）时，同步在 `GoldenSuiteItem` 中快照事件载荷；遵循 ADR-39，`MutationPatch` 仍仅允许 `TargetScope = REQ | MOCK_RSP`，事件载荷不参与变异（需变更事件载荷时重录）。

### D4 契约归因、目标进程选择与受控术语

1. **事件归因绑定模型（`contract_event_bindings`）**：
   - 新增归因绑定配置表 `contract_event_bindings`（归属契约/架构域，由模块/子系统负责人或 `contract_admin` 维护）：包含 `id, product_id, version_id, topic, correlation_field, correlation_offset, payload_schema, publisher_process_id, subscriber_process_id, entry_service_name, entry_operation, stateful`；
   - 首批绑定同时登记同构兄弟 topic：`topic = "MSC_PARA_EVENT"`（测量端）与 `topic = "ESC_PARA_EVENT"`（曝光端分支，`SyncControlA.h:30` `SC_EXP_RESULT_AVAIL_EVENT` / `ActionService.cpp:276`，共用同一 `SCActionResultAvailableMsg` 布局与 `correlation_offset = 8`），按目标环境控制器类型选择生效；`correlation_field = "actionId"`（偏移 8B 处 4B 小端有符号整型 `HGXY_INT32`，`correlation_offset = 8`）；入口接口 `WALGetResultPeriodicScanA` 标注 `stateful: true` 与关联绑定。
2. **录制期目标进程与白名单下发**：
   - 启动录制会话时，主控根据所选进程匹配的 `contract_event_bindings`（`publisher_process_id`），随 `PUT /agent/v1/monitors/sync` 扩展字段向 Agent 下发 `event_topics` 白名单及需要挂载 `PUBSUB_ProduceDataOneWay` 的目标 PID。
3. **工作台与任务创建前置拦截**：
   - 对标注 `stateful: true` 的接口，工作台前置拦截单条盲放并提示「该接口依赖异步契约事件推送，请按完整链路对重放或配置事件注入」；
   - 当重放任务包含 `EventInjectionPlan` 而目标 Agent `HandshakeResp.contract_event.inject_ready == false` 时，主控在任务创建/下发校验阶段直接拒绝，绝不放任重放空等超时。
4. **受控术语扩展（对齐 ADR-33 与 `scripts/check-terminology-guard.mjs`）**：
   - **「契约事件」**：已归因至 `contract_event_bindings` 中注册 topic 的 pub/sub 消息（列入术语表白名单）；
   - **「未归因事件」**：捕获到但尚未归因至绑定表或契约接口的事件（不使用「旁路通知」，避免与 dlink/uprobe「旁路观测」混淆）；
   - 继续严禁在 L1+ 代码与界面中使用「事务」指代业务链路，且不使用「消息队列」称呼 PSSAF MSG 通道。

### D5 重放编排、因果锚定与消费确认

1. **`actionId` 生命周期与免映射校验**：
   - 源码考证：`actionId` 由 SC 在处理 `SCQueueActionA` 时通过 `ActionIdGenerator` 生成（ID 区间由 SC 部署 ini 配置经 `ScConfig.cpp:29` `ReadIniFile`/`RqadInitConfig` 加载，非源码硬编码；现网日志 `logical action 1000113` 可作量级佐证）并随 `SCQueueActionRep.actionids` 返回，WAL/SCLOF 透传并以此作为 `PhysicalActionResultAvailable` 与 `WALGetResultPeriodicScanA` 的匹配键；未命中 `FindPhysicalEntry` 时 WAL 静默丢弃事件（`errIId=0x0`）。
   - `EventInjectionPlan` 字段：`{precondition_item_id, event_record_id, payload_snapshot, topic, correlation_field, action_id_rewrite_map, idempotency_key}`，其中幂等键取 `(replay_task_id, item_id, event_record_id, attempt)`（重跑任务生成新 `replay_task_id`，键域天然隔离）。
   - **plan 前置校验**：主控在校验阶段比对 `precondition_item_id` 对应 Mock 应答（`SCQueueActionRep.actionids`）与事件快照中的 `actionId`：一致时允许免改写直接注入；不一致（如 ADR-39 变异用例或真实 SC 在环）时必须携带显式 `action_id_rewrite_map` 在注入前改写载荷，否则校验阶段直接拒绝。同时拒绝悬空的 `precondition_item_id`。
2. **唯一触发锚点（对齐 `pkg/replay/executor.go:460` `SetActiveRecordID`）**：
   - 必须保证两个前置条件：① `precondition_item_id`（如 item 343）已完整执行完毕（确保 WAL 已完成 `SCQueueActionRep` 处理与 LAB 登记，消除提前到达导致静默丢弃的竞态）；② 已进入目标 item（如 item 350）迭代且 **`matcher.SetActiveRecordID(item.recordID)` 已生效**（发送 350 入站请求前或紧随发出后执行注入）。
   - 该设计避免事件触发后 WAL 微秒级发出的 `SCGetActionResultA` 错落入 item 343 的 `MockTrace` 与 `scopedMocks[343]` 作用域，确保 `SCOPED_HIT` 精确归属 item 350。
3. **消费确认、重试与 `event_trace`**：
   - **消费确认**：注入发出后，监听本 item 作用域内 `SCGetActionResultA` 命中 `SCOPED_HIT`，由 Agent 使用轻量级 protobuf wire 读取器（纯 Go 零 `dynamicpb`，按 `correlation_field` 配置字段号读取）核对请求中的 `actionId` 是否与注入值一致；一致则标记 `consumed`。
   - **重试窗口与无害性**：实测 WAL 回调耗时仅 `18~28µs`，等待窗口设定为 **`min(2s, item_timeout / 3)`**（远小于 WAL 25s 超时与单条 5s 窗口）。超时未观测到消费时标 `injected_not_consumed` 并**最多重注 1 次**（源码考证 WAL `RESULT_AVAILABLE` + `RemoveLogicalEntry` + `m_releaseMap` 守卫使重复回调短路无害）；仍未消费则不再阻断，交由既有 item 超时机制收口。
   - **不新增 `ResultStatus`**：保持 `models/replay.go` 既有 `PASS | FAILED | MOCK_MISS | TIMEOUT | ERROR` 枚举不变，所有注入与消费结果（`injected`、`consumed`、`injected_not_consumed`、`inject_disabled`、时间线及 `recorded_trace_id → replay_trace_id` 映射）统一写入结构化 `event_trace`（与 `mock_trace` 同级）供详情页展示与断言。

### D6 租户隔离、控制面 API 与安全审计

1. **单 uid 租户边界与 netns 处理**：
   - 依据 ADR-37 运行时发现规则（`(agent_id, csg_endpoint, arch_process_id)` → PID → `/proc/<pid>` 的 `uid` 与 `netns`）计算目标 Broker `@broker_ns<uid>`，并与重放任务绑定的预期 UID交叉校验，不一致直接拒绝（`403`）。因单 uid 即完整独立系统，**禁止跨 uid 注入**。
   - **能力面声明**：目标与 Agent 同 netns（常规默认场景）时，纯 Go 注入路径**零额外 Linux capabilities**；若目标运行于独立 netns，需临时切换 netns 拨号，必须在 Go 侧配合 `runtime.LockOSThread()` 执行 `setns`、建连后恢复原 netns 再 `UnlockOSThread`（失败则直接退出并保持锁线程不归还调度池），避免污染 Agent 其余 goroutine。
   - **ops 权限文档基线说明**：`pkg/ebpf/manager.go` 基础能力检查为 4 项 capability（`CAP_NET_ADMIN` / `CAP_SYS_PTRACE` / `CAP_PERFMON` / `CAP_BPF`），启动门禁（`--require-caps=true`，默认开启）另行强制校验 `tracefs` 真实读权限（对应 `sudo` 或 `CAP_DAC_READ_SEARCH`）与 `cgroup2`；跨 netns 拨号需额外追加 `CAP_SYS_ADMIN`，详见 [RPC 重放操作指南](../06-ops/03-rpc-replay-operations-guide.md)。
2. **受控 API（无通用发布原语）**：
   - Agent 仅暴露 `GET /agent/v1/event-channel/status`（返回 `probe_ready`、`inject_ready`、自检详情）与 `POST /agent/v1/event-channel/inject`（仅接受重放引擎携带完整 `EventInjectionPlan` 快照调用）。
   - **严禁提供任意 topic/任意载荷的通用发布接口**；服务端下发前与 Agent 执行前双重校验 `topic ∈ 白名单`、载荷源自 `event_record_id` 快照、`precondition` 闭合、当前持有有效排他 `REPLAY` 租约（争抢 `409`）及 `SHARED`/`PRIVATE` 所有权（越权 `403`）。
3. **共享注入采用 [ADR-44 §2](./44-intranet-access-policy-adr.md) 的端点策略**。按目标 PID 核实绑定 UID 和通道，手工与 CI 分档。
   - 每次注入均写不可抵赖审计日志（操作者和策略标识、任务 ID、topic、载荷 SHA-256、目标 uid、执行结果）。

### D7 代码影响面、路线图与风险矩阵

#### 1. 代码改动影响面

| 模块 | 改动内容 |
|---|---|
| `pkg/dophi_pubsub`（新增） | 纯 Go stdlib 实现 DLNK + `*MQ*` 客户端、110B abstract socket 拨号、ack 去重、`DataWithTrace` 编码、无副作用自检（复用 `pkg/csgdlink`） |
| `pkg/ebpf` + `pkg/transport` | 新增 `pubsub_probe_*.o` 挂载 `PUBSUB_ProduceDataOneWay`（`+16(%di)` topic 过滤 + 载荷采样）；更新 `cros_probe` 捕获配置豁免 SUT MQ 端口 |
| `pkg/agentproto` | 新增 `EventContractEvent = 0x09`、`HandshakeResp.contract_event` 与 `event_trace` 结构 |
| `internal/agent` + `pkg/replay` | 事件上报通道、`/agent/v1/event-channel/*` 路由、因果锚点注入编排、消费确认与 1 次重试、`SetActiveRecordID` 作用域对齐 |
| `models` + `internal/server` | `contract_event_records` 按日分区管理、`contract_event_bindings` 表、事件单条解剖 `event_anatomy.go`、闭包/重放推荐 `event_match.go`、调用链与时序泳道事件融合、拓扑只读 `pubsub_edges.go`、大盘独立 `event_channel`、快照入 `ReplayItem` / `GoldenSuiteItem`、`SHARED` 授权与审计 |
| `frontend/src` | 契约事件绑定配置、`EventPoliciesModal`、录制台账事件明细/对账/预告、`EventAnatomyDrawer`、`ReplayTaskCreatorModal`/`SinglePacketReplayDrawer`/`GoldenCurateDrawer` 事件注入联动、`CallChainTreeTable`/`SequenceSwimlaneCanvas` 事件与血缘融合、`ArchCanvas` `PUBSUB_EVENT` 只读图层、大盘 `EventChannelCard` |
| `cmd/agent/deps_test.go` + `scripts/` | 纳入 `pkg/dophi_pubsub` 至九包零 CGO / 零 `os/exec` 守卫；「契约事件」「未归因事件」更新至 ADR-33 术语检查表 |

### D8 全工作台可观测、报文解剖与交互展示闭环（v1.1.0 新增）

1. **独立事件报文解剖（不强套 RPC 四段头部模型）**：
   - PUB/SUB 捕获自 `PUBSUB_ProduceDataOneWay`，载荷为单向事件（`DataWithTrace` + 业务载荷），不具有 CROS RPC 的 24B `CommHead` / `SessionHead` / `REQ+RSP` 往返结构。
   - 新增只读端点 `GET /api/contract-events/:id/anatomy`（`ScopeReadGuard` + `ProductCtx`），返回 `ContractEventAnatomyDTO`：包含归因状态（「契约事件」/「未归因事件」）、`DataWithTrace`（`trace_id`/`span_id`/`father_span_id`）、`correlation` 字段与偏移、载荷分段拆解（如 `SCActionResultAvailableMsg` 16B 拆分为 `errorCode@0`、`actionId@8`、`isCancelled@12`）、16B 对齐 Hex/ASCII 行（高亮关联键字节区间）以及同批次关联因果 RPC 列表。
   - 前端提供独立的 `EventAnatomyDrawer` / `EventAnatomyContent`，供录制批次明细、调用树事件子行、重放任务创建预览及泳道底部面板复用。
2. **录制工作台可观测与启动预告**：
   - `RecordingSession` 透出虚拟聚合字段 `captured_event_count`（基于 `contract_event_records` 单次 `GROUP BY` 填充，零 N+1）。
   - 录制台账新增契约事件计数徽标与 `SessionContractEventsDrawer`（内含 `ContractEventTable` 与 `reconcile` 偏差横幅）；`RecordingStartDrawer` 按选中进程实时预览将下发的 `event_topics` 白名单及 Agent `probe_ready` 状态。
3. **重放与黄金套件交互闭环（自动推荐）**：
   - 新增 `GET /api/recording-sessions/:id/event-injection-plans/suggest` 并扩展 `BuildReplayClosurePreview`：依据 `contract_event_bindings` 与同会话 `RpcRecord.PayloadJSON`（产出端 `actionids` / 消费端 `actionId`）自动补全前置 `INGRESS` 入口并生成 `EventInjectionPlan` 推荐列表。
   - `ReplayTaskCreatorModal`、`SinglePacketReplayDrawer`、`GoldenCurateDrawer` 均已打通自动推荐勾选、`SHARED` 环境策略提示、快照固化与 `EventTraceTimeline` 展示。
4. **调用链树与时序泳道因果融合**：
   - `GET /api/recording-sessions/:id/call-chains` 与 `GET /api/recording-sessions/:id/call-chains/:rootRecordId/sequence` **共用同一挂接引擎（SSOT）**（`matchSessionEventsToTrees`），统一支持 `TRACE_EXACT` → `CORRELATION_MATCH` → `TEMPORAL_BINDING` 三级挂接；`CORRELATION_MATCH` 区分 Producer/Consumer 角色（允许跨角色同时挂接以支持产出/消费桥接），同角色命中多棵调用树时优先保留落在宽松窗口 `[rootStart-5m, rootEnd+10m]` 内的树，全部超窗时取时间最近者并下发 `window_warning` 软告警（不硬丢弃）。
   - **双视图语义约定**：调用树表格的事件块表达「结构归属」，置于全部子调用（及折叠噪音胶囊）之后，带分组说明、毫秒级时间与相对根调用有符号偏移；时序泳道标题为 `DOTR 因果时序`，**RPC 步骤严格保持 DOTR DFS 因果序不变**，异步契约事件按发生时刻插入对应槽位（避免事件叠加扰动 RPC 顺序或跨进程时钟漂移倒置父子关系），并在早于根调用（`BEFORE_ROOT`）或晚于链路结束（`AFTER_CHAIN`）的事件上展示窗外角标。
   - 时序泳道融合 `CONTRACT_EVENT` 步骤（紫色虚线异步箭头，支持 `EventTrace` 叠加）并生成 `RPC(RSP) -> EVENT -> RPC(REQ)` 参数传递血缘弧线；点击泳道事件步直接在底部面板渲染 `EventAnatomyContent`。
5. **架构拓扑只读叠加与大盘独立指标**：
   - 新增 `GET /api/topology/pubsub-events`（只读读取 `contract_event_bindings` 与各 topic 捕获计数），在 `ArchCanvas` 以 `PUBSUB_EVENT` 虚线边按需叠加（`LOGICAL`/`PHYSICAL` 双视角），参照 `SCHEMA_IMPORT` 严禁写入 `contract_module_dependencies` 且不参与 Tarjan 循环依赖检测。
   - `DashboardOverviewDTO` 新增独立 `event_channel`（`EventChannelSummaryDTO`），严禁修改既有 `HealthScore`（`40+30+30`）计算逻辑。

#### 2. 分阶段路线图与量化验收（M4 AFI 暂不立项）

| 里程碑 | 范围 | 量化验收标准 |
|---|---|---|
| **M1 事件捕获** | eBPF `PUBSUB_ProduceDataOneWay` 探针 + 信封 `0x09` + 分区表 + 绑定基础结构 | 录制 343→350 链路：`contract_event_records` 捕获 `MSC_PARA_EVENT` PUB 记录 ≥4 条；`correlation.actionId` 与同窗口 `SCQueueActionRep.actionids` 匹配；PUB 条数与 WAL `Host.log` 回调次数偏差 = `0`；链路耗时偏差在噪音带内；`ARMED` 期 0 uprobe |
| **M2 纯 Go 事件注入** | `pkg/dophi_pubsub` + 自检 + 因果锚定 + 消费确认 + `event_trace` + MQ 端口豁免 | CI golden 帧逐字节测试通过；重放 343+350 链路 item 350 **对比基线 `PASS`**（无 25s 超时），`event_trace` 记录注入 1 次、消费 1 次、`SCGetActionResultA` 为 `SCOPED_HIT`；三出口清理后 Broker 无残留连接与发布记录；未授权 `SHARED` 场景注入被拒并落审计 |
| **M3 契约与回归闭环** | 绑定配置 UI + `stateful` 工作台前置拦截 + `inject_ready` 前置校验 + 黄金套件快照 + 端点策略 + 全工作台事件展示闭环（事件解剖/录制明细与对账/闭包与任务创建自动推荐/调用链与泳道融合/拓扑只读叠加/大盘统计） | `inject_ready=false` 环境创建含注入 plan 任务被前置拒绝；`stateful` 接口单条盲放被拦截；黄金套件脱机变异回归在源分区清理后仍 `PASS`；事件解剖、调用链泳道融合、拓扑 `PUBSUB_EVENT` 零环路误报与大盘独立指标单测通过；`make lint`（含 `lint-arch`）与 `make lint-docs` 全通过 |

*(注：原设想与 AFI `event_delete` 互操作的 M4 项尚未定义接口契约，本 ADR 不立项，保留作后续独立演进候选。)*

#### 3. 风险矩阵

| 风险 | 等级 | 缓解措施 |
|---|---|---|
| Broker 默认无鉴权且 MQ 端口监听宿主机 IP | 中 | 明确环境基线声明；控制面严格限定同机目标 uid 的 abstract socket；白名单 topic + 快照载荷 + `SHARED` 端点策略 + 全量审计；Broker 开启鉴权插件作为平台后续独立议题 |
| `*MQ*` CACHE 头未文档化字段出错导致静默 0 投递（`ackResult=0`） | 中 | 协议常量集中管理并标注源码出处 + CI golden 帧逐字节回归 + `min(2s, item_timeout/3)` 消费确认 + 最多 1 次重试 |
| `dopra` 版本升级导致符号/结构体偏移变化 | 中 | 运行期 ELF 解析符号地址；`PUBSUB_ProduceDataOneWay` 参数与 `+16` topic 偏移随 `--doctor` 预检；自检失败 fail-closed 降级置 `inject_ready=false` / `probe_ready=false` |
| `REPLAY_MOCK` 下 SUT 连 Broker MQ (`0x8003` 下发端口) 被 `connect4` 劫持 | 中 | 捕获配置增加租户 MQ 目的端口豁免（前置探测 + 注入后增量兜底），并纳入 M2 验收 |
| 可靠发布路径（`msgId>0` / `PUBSUB_ProduceDataSync`）未覆盖 | 低 | M1/M2 明确限定于单向事件（`NO_REPLY`）；若后续扩展可靠发布场景须先做源码与活体 spike |

---

## 附录 A：实证与协议/ABI 速查（脱敏版）

> 以下记录汇总自 `<验证环境-1>`（`198.51.100.20`，租户 `<租户A>`，`userId=6`）的独立复核与两轮 spike；所有宿主机 IP、账号名与内部目录均已脱敏。

### A.1 根因取证与通道形态修正

- **DB 与日志取证**：item #1（343 `PASS`）`mock_trace` 显示 4 次 `SCQueueActionA` 全部命中 Mock（`SCOPED_HIT`/`EXACT_HIT`），真实 SC（pid 11697）零执行；item #2（350）`mock_trace = null`；单放 350 时 WAL（pid 77177）真实阻塞 25s 后在 `/log/<租户A>/debug/wa/wal.log` 记录 `get the logical action result is timeout, logical action 1000113` 并返回 `0x7ec05`。其余 4 租户（`<租户B>`、`<租户C>`、`<租户D>`、`<租户E>`）日志在重放时段均无相关活动，排除跨租户误命中。
- **物理通道纠偏**：早先代码注释曾初判事件通道「纯共享内存不走网络」；经 `LD_PRELOAD` wiretap 实测更正为：**控制面走本机 abstract socket `@broker_ns<uid>`（`DLNK` 协议），数据面走宿主机 IP TCP（`*MQ*` 协议，端口由 Keeper 端口池分配并经 `0x8003` 下发，验证环境-1 上为 `:32506`）**。

### A.2 `PUBSUB_ProduceDataOneWay` 活体探针验证（`perf probe`）

- 在 `libdophipubsub.so` 上注册：`probedow=PUBSUB_ProduceDataOneWay topic=+16(%di):string`、`ucmsgrecv`（无 debuginfo 时按运行期解析的绝对偏移 `0x1b2b0` 注册成功）。
- 45s 观测窗口内：向隔离 topic `CCTR_PROBE_T3` 发布 3 次，`probedow` **精确命中 3 次且 `topic="CCTR_PROBE_T3"`**，同步捕获到的系统周期事件（`AllProcessInfo`/`ProcessInfo`/`SWP_EH_EVENT`）topic 字符串同样逐字正确，验证完已清理全部临时探针（`perf probe -l` 为 `0`）。

### A.3 `DLNK` + `*MQ*` 线上帧与 269 行纯 Go 发布 spike 实录

1. **wiretap 核心控制面/数据面时序（隔离 topic `CCTR_PROBE_T2`，更正初稿误读）**：
   - **控制面建连**：`socket(AF_UNIX)+connect` 110B 全长 sockaddr `\0broker_ns1006`；
   - **DLNK 握手**：发 48B `DLNK 00000020 0010FF00 ...`（按 `DDM_DLINK_MSG_HEAD_S` 为 `Type=0, HeadLen=32, Size=16, SubType=0xFF00 REGISTER`）；收 `DLNK 00010020 0008FF01 ...`（`Size=8`，整帧 40B，`0xFF01` 为 `REGISTER_ACK`，库以「先读 32B 头、再读体」模式读取随后的心跳/连接应答帧，而非分片）；
   - **注册发布者**：发 156B `DLNK`（`SubType=0x0003 TOPIC_PUB`，含 16B 实例名 + 64B topic 名），收 `0x8003` 应答得 Broker 分配 `topicId=0x000100E8` 与 MQ 数据面地址（`0200 7EFA C6336414`，即 `<验证环境-1>:32506`）；
   - **数据面发布**：TCP 连 `:32506` → 发 `*MQ*`（magic `0x2a4d512a`）`msgType=0` 发布注册（152B）收 `msgType=1` ACK → 发 `*MQ* msgType=8` 发布帧（96B：`COMM` 头 + `CACHE` 头 + `topicId` + `msgId=0xFFFFFFFF` + 24B `DataWithTrace` `0A 10 ... 10 34 18 02 20 01`）。
2. **269 行 `CGO_ENABLED=0` 纯 Go spike 结果**：
   - 实现 7 步发布流程并向隔离 topic `CCTR_PROBE_T3` 发布 2 条事件，C 监听器收到 `[cb #N] msgId=4294967295 len=24 raw: 0A 10 ... 10 34 18 02 20 01`，**2/2 逐字节一致**（保活与短连接模式均成功）。
   - 实踩 6 项协议细节：① 110B 全长 sockaddr 补零；② DLNK ack 双发去重；③ DLNK `0xFF01 REGISTER_ACK` 以 `uiRst=0`（`VOS_OK`）为成功，PUBSUB 业务层 `0x8001`/`0x8003` 以 `uiRst=1`（`LNK_LINK_REQ_ACK_OK`）为成功；④ CACHE 头 `uiMsgNum=0 / ucPartitionNo=0 / ucIsOneway=1`（填 `1/1/0` 时 `ackResult=0` 但静默 0 投递，字节级对齐 C 基线后立即 2/2 交付）；⑤ 发布/订阅侧 `topicId` 各自独立分配，投递按 topic 名匹配；⑥ MQ 地址直取自 `0x8003` ack 偏移 22/24..28（由 Keeper 端口池分配，未必等于 `32500 + userId`）。

### A.4 首轮业务 topic 实测与隔离说明

- 首轮可行性 spike 曾向 `MSC_PARA_EVENT` 注入 3 条未知 `actionId`（`0x5A5A5A01~03`）事件，WAL（pid 77177）`Host.log` 在对应时间戳精确触发 3 次 `PhysicalActionResultAvailable` 回调并以 `errIId=0x0` 安全丢弃，证实「未知 `actionId` 静默无害」且 `NORMAL` 消费类型为广播副本、不抢占业务消息；经源码清点该 topic 在生产拓扑为单发布者（SC）→ 单订阅者（WAL `sclof`），未造成业务状态机扰动。后续验证（含第二轮纯 Go spike 与 `perf probe`）均严格限定在隔离 topic `CCTR_PROBE_*` 执行。
