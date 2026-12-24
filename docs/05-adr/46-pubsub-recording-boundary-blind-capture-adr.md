# ADR-46　Pub/Sub 录制边界盲录、噪音自适应抑制与观测-契约分层

- **决策状态**：`Accepted`（`O-1`、`O-2` 与现网只读核实 `V-1`/`V-5`/`V-6` 已定案关闭，隔离真机验收项 `V-2`/`V-3`/`V-4` 已于 2026-12-23 全部实测通过，M46-A/B 已完成开发并满足 M46-A 正式开放与 M46-C1a 准入前置；M46-C1b 仍须独立准入评审）
- **文档版本**：v2.7.0（收口 M46-A/B 端到端闭环：记录 2026-12-24 降级池复验 `23/23`、823 条正式导入、`AllProcessInfo` 增量升级与 103 条存量回溯解码及五类端到端抽检 PASS；同步启动并落地 M46-C1a 核心实现）
- **决策日期**：2026-12-22（2026-12-23 验收定案）
- **适用范围**：事件通道录制（eBPF/uprobe 捕获面与观测层）、事件契约目录与载荷解码、录制抽屉候选项生成、重放注入边界与多侧关联；涉及 `pkg/ebpf/`、`pkg/transport/`、`pkg/agentproto/`、`internal/agent/server/`、`internal/server/{recorder,callgraph,diff,decoder}/`、`models/`、`handlers/`、`frontend/src/`
- **演进关系**：接续并修订 [ADR-43](./43-pubsub-subscriber-aware-capture-and-replay-guard-adr.md) §3 D4（投递侧捕获从「暂不立项」转为本 ADR 立项）；扩展 [ADR-42](./42-pubsub-event-capture-and-injection-for-replay-adr.md) M1（发布侧白名单探针 → 录制边界 PUB/SUB 双入口盲录 + 契约层白名单注入不变）；部分修订 [ADR-44](./44-intranet-access-policy-adr.md) §1/L97（仅对「明选进程 + 显式开启盲录」放开观测采集，自动补挂发布者及契约层严格延续逐 `(pid, topic)` 隔离与注入门禁）；对齐 [ADR-45](./45-user-friendly-identifier-display-policy-adr.md)（编号展示策略）、[ADR-25](./25-noise-service-filtering-and-traffic-denoising-adr.md)（降噪摘要持久化）、[ADR-33](./33-rpc-record-and-call-chain-terminology-unification-adr.md)（受控术语）、[ADR-36](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md)（多产品隔离）、[ADR-21](./21-csg-aware-agent-service-discovery-and-replay-mock-adr.md) D1（纯 Go 零外部子进程）、[ADR-22](./22-pluggable-transport-driver-and-mesh-capture-adr.md) / [ADR-23](./23-dophi-mesh-uprobe-bypass-capture-adr.md)（探针卫生与传输边界）
- **协议参考**：[Dophi Pub/Sub 协议参考](../07-references/04-dophi-pubsub-protocol-reference.md)

---

## 1. 背景、实证依据与立项前置核对

### 1.1 评审痛点与代码基线现状

在进入本 ADR 前，仓库已落地 [ADR-42](./42-pubsub-event-capture-and-injection-for-replay-adr.md)（`PUBSUB_ProduceDataOneWay` 捕获与纯 Go 注入）、[ADR-43](./43-pubsub-subscriber-aware-capture-and-replay-guard-adr.md)（`(pid, topic)` 二维内核白名单过滤 [pubsub_probe.c](../../pkg/ebpf/bpf/pubsub_probe.c)、发布者自动补挂 [event_targets.go](../../internal/server/recorder/event_targets.go)、回执核验 [event_ingestor.go](../../internal/server/recorder/event_ingestor.go)）以及 [ADR-44](./44-intranet-access-policy-adr.md)（`contract_agent_event_policies` 端点策略与 `bound_tenant_uid` 锚定）。

但既有「采集前白名单过滤」仍隐含一个前提：**录制者在开始录制前已经知道目标进程涉及哪些 topic**。调研与现网实测证伪了该假设：

1. **静态清单无法穷举运行期 topic**：三仓静态清点 995 条（去重 850 个名字），`<现网全系统环境>` 实测 140 个活跃 topic 中有 **75 个**不在静态清单内（源于运行期拼接与未扫描仓库）；
2. **录制抽屉冷启动门槛高**：没有观测证据时，录制者无从得知应勾选哪些 topic，「预览即计划」退化为手工核对部署配置；
3. **被动 SUB 消费也是被录制进程的入向激励**：录制对象是 1～3 个被选定进程，被动 SUB 消费与 CROS RPC 服务端收到请求同构，不能简单以「只有 PUB 侧才有因果」一概排除。

### 1.2 现网全系统实测量级与载荷长度分布

`<现网全系统环境>` 只读实测（2026-12-22，零探针、零写入）：

| 维度 | 实测数值 / 证据与口径说明 |
| --- | --- |
| 全系统消息量 | **第二轮 DOTR 二进制结构化重解析（`resyncs=0`、`end_gap=0`，`00:14–12:07` 滚动 44 分片）**：客户端总计 **1,864,659 次**，**全系统客户端 1s 峰值 `3,132 次/s`**（活跃秒分布 P50=121、P95=813、P99=1,137、Max=3,132，峰值由 `SWP_EH_EVENT` 21 进程 × 136/s + 设备数据突发构成）；*注：首轮 11.35h 的 1,282,399 次 / 9,985 活跃秒系角色令牌锚点法下界（漏采自定义名对象）；另 12h+ 窗口 Broker 侧 `BROKER_RECV` 393,939 条、`BROKER_FWD` 6,344,379 条（进一步佐证 R-3 不挂 Broker）*；DOTR 分片 11（~34 分钟）样本合计 `33,604` 次，均值 `≈16.5 次/s` |
| 活跃 topic 分布与覆盖率 | 早前 7.25h 窗口：**140 个活跃 topic**，静态清单命中 **65 个（名称覆盖率 46.4%）**；首轮角色令牌下界口径：**53/116（45.7%）**、量加权 **90.2%**；结构化口径（1,864,659）下 `AllProcessInfo` 占 `1,047,899`（~56.2%）、`SWP_EH_EVENT` 占 `562,211`（~30.2%），*不可与旧分母下界口径混算*。另证实**多节点部署下存在本机仅 SUB、PUB 在远端节点的 topic**（如 `WSSSD_R_STATUS_CHANGED`）；**产品 Proto 编译池内实际可解析率（口径②）**：2026-12-24 M46-B `dry_run` 预演（553 激活 Schema / 1,644 `.proto` 产品池，838 条清单零格式错误：38 `PROTOBUF` + 4 `C_STRUCT` + 796 `RAW_BYTES`）实测**原始 Protobuf 可解析率 `25/38 ≈ 65.8%`**，剔除 2 条误标为 Protobuf 的 C++ 裸结构体后**真实可解析率 `25/36 ≈ 69.4%`**（其余 11 条 `NOT_FOUND` 为 7 条未入池域 `.proto` 与 4 条源码树外短名） |
| 被录制进程视角（单 PID 结构化直测） | **`AllProcessInfo`**：**9 个主要订阅进程 × 约 12 个常驻 `Subscriber-N` 对象**（总扇出 `109.0`），单 PID 活跃秒速率**恒定 `12/s`（max `15/s`）**，SLCM 发布周期 ~3.8s（max `1/s`）；**`ProcessInfo`**：GUI 8 个对象（恒定 `8/s`）、LQS 1 个对象（`1/s`），扇出 `9.0`；**`MSC_PARA_EVENT`**：**4 个业务 PID**（CSDRL/WPL/WAL/FLL，精确扇出 `4.00`），单 PID `P50=11, P95=17, P99=19, max=21/s`；**`ESC_PARA_EVENT`**：**7 个业务 PID**（RPL/CSDRL/WPL/ICSEL/ICIPL/ISSIL/RAIPL，精确扇出 `7.00`），单 PID `P50=1, P95=7, P99=10, max=14–17/s`；**`WAC_STATUS_TOPIC_CHANGED`**：**1 个 PID**（MCS，精确扇出 `1.00`），`P50=3, P95=5, P99=7, max=7/s`；**`SWP_EH_EVENT`**：**PUB 侧（EHSF，1 PID）与 SUB 侧（20 个业务 PID，自定义对象名 `event0_1_*`）双侧均为高频突发**，单 PID 均为 `P50=9, P95=56–58, P99=96, max=136/s` |
| 载荷长度分布（DOTR 分片 11，~34 分钟） | PUB（n=4,593）：P50=299B、P95=11,627B、P99=11,627B、Max=11,627B，**>4096B 占 8.4%**；SUB（n=29,011）：P50=746B、P95=2,808B、P99=10,513B、Max=10,513B，**>4096B 占 4.0%** |
| 超 4096B topic（仅限该分片） | 在 DOTR 分片 11（~34 分钟）内观测到 **2 个**：`ProcessInfo`（10,513B，PUB+SUB）与 `GVVACGP_DEVICES_DATAS`（11,627B，仅 PUB）；其余业务 topic 均 ≤ 3.7KB（详细分布见附录 A.3）。*注：`<隔离验证环境>` 曾采到 `AllProcessInfo` 5,912B，截断判定一律按剥离 extern head 后的完整 `DataWithTrace` 字节长度执行* |

### 1.3 ADR-43 D4 五项立项前置条件核实结果

| # | D4 前置要求 | 核实依据（源码 + `<隔离验证环境>` 活体 `perf probe`） | 结论 |
| --- | --- | --- | --- |
| 1 | 无调试符号环境的符号可得性 | 部署版 `libdophipubsub.so` 动态符号表导出 `pubsubSubscribePassiveProc`（`T`）；不同部署副本文件偏移不同（`0x11b30` vs `0x11690`），须经运行期 `debug/elf` 动态解析（[pubsub_symbols.go](../../pkg/transport/pubsub_symbols.go)） | ✅ 已证实 |
| 2 | 防内联 / 每消息必经性 | 被动消费三路径（直通 `pubsub_trans_cache_inner.c:703`、异步 `pubsub_trans_cache_utils.c:962`、调度框架 `pubsub_trans_cache_sch.c:290`）**单点收敛于 `pubsubSubscribePassiveProc`**（`pubsub_trans_cache_utils.c:883`）；DOTR trace 打点同函数（`:904-924`），统计日 949,511 条计数自洽。*注：函数入口仅代表一次投递进入，不能证明业务回调执行成功* | ✅ 已证实 |
| 3 | 结构体偏移稳定性与纠偏 | 原提案误将 PUB 偏移套用于 SUB；实证 `DOPHI_SUB_TOPIC_S` 为 **`+16` `acSubTopicName[64]`、`+80` `ucTopicNameLen`、`+88` `ullConsumeSeq`（恒 0）、`+96` `ullTopicID`**（活体逐项验证）；`PUBSUB_CONSUME_MSG_S` 为 **`+0` `ppucMsg`（双重指针）、`+8` `uiMsgLen`、`+12` `usExternHeadLen`**（见附录 A.1） | ✅ 已纠偏并活体验证 |
| 4 | 完整单条 `DataWithTrace` 同构证据 | `<隔离真机 A>`（`libdophipubsub.so` SHA-256 `c375f8bd…`）活体 P-1+P-2 双挂证实 **119/119** 配对样本（`MSC_PARA_EVENT` 5/5、`AllProcessInfo` 114/114）剥离 `usExternHeadLen` 后完整 `DataWithTrace` SHA-256 逐字节一致，`MSC_PARA_EVENT` 内层 16B `RawData` 6/6 一致；同时 V-5 证实内层 `spanId` 高 32 bit 恒 0（121/121 + 三处源码闭环），且 extern head trace/span 与内层 `DataWithTrace` **数值不等**（已修正 D1.2）。*注：`ESC_PARA_EVENT` 双端配对与 4095/4096/4097B 边界归入 §6 `V-4` 剩余项* | ✅ 完整逐字节同构已实证 |
| 5 | 白名单过滤前提 | 「白名单」职责重定位：采集层改为录制边界盲录 + 噪音自适应抑制（契约 topic 豁免降采样）；**白名单与注入安全门禁严格保留在契约层** | 本 ADR 核心决策 |

### 1.4 术语边界与 `lint-arch` 门禁口径

1. **受控术语界定**（对齐 [ADR-33](./33-rpc-record-and-call-chain-terminology-unification-adr.md) 与 [ADR-42](./42-pubsub-event-capture-and-injection-for-replay-adr.md)）：
   - **「契约事件」**：已归因至 `contract_event_bindings` 中启用 topic、通过回执核验且未截断的 Pub/Sub 消息，存储于 `contract_event_records`，可用于重放注入与黄金套件。
   - **「未归因事件」**（ADR-42 既有概念）：在契约捕获面出现但尚未匹配到启用绑定或入口规则的事件。
   - **「观测记录」**（本 ADR 新增）：由盲录观测通道（`0x0A`）采集、独立落入 `contract_pubsub_observation_records` 的只读观测数据（含 `PUB`/`DELIVER`、允许截断标记），**不可直接用于重放注入**，仅用于观测检索、速率分析、候选发现与绑定草稿生成。
2. **门禁机制说明**：[check-terminology-guard.mjs](../../scripts/check-terminology-guard.mjs) 为**黑名单**机制（仅扫描 `.go/.ts/.tsx` 中的禁用标识符与禁用短语，无白名单概念），因此「观测记录」无需加入白名单放行；代码中仍严禁出现「消息队列」「旁路通知」「事务（非 DB）」等禁用词。

---

## 2. 不采用的方案

| 编号 | 方案 | 否决理由 |
| --- | --- | --- |
| R-1 | cctrace / DOTR 日志挖掘作为产品机制 | ADR-42 R-5 已否决（无原始载荷、时延大、无注入能力）；产品机制不依赖日志挖掘 |
| R-2 | 挂 `PUBSUB_MsgRecv` / `PUBSUB_ClientUcMsgRecv` 从订阅应答重建映射 | ADR-43 R-1 已否决（常驻进程订阅早于录制窗口、线上帧仅数字 `topicId`、需处理拆包/批量）；收敛点 P-2 可直接读取 topic 名 |
| R-3 | Broker 全系统投递面盲录（挂 Broker 采全部 DELIVER） | 记录量 = 全系统 × 订阅者数（实测 80 万次/日，心跳扇出占 70%），且越权采集非被录制进程载荷，违反 `SHARED`/`PRIVATE` 所有权边界 |
| R-4 | `LD_PRELOAD` 拦截或修改 `dopra`/`swp`/Broker | 违反 ADR-42 总体红线 1 与零侵入原则 |
| R-5 | 维持「采集前纯白名单过滤」不变 | 证伪于 §1.1：录制者无法预知候选，且未知/动态 topic 永不可见 |
| R-6 | eBPF 挂 Broker `pubsubPubTopicInfoFill` 建全系统映射表（原提案 D3-1） | ① **符号归因错误**：源码证实 `pubsubPubTopicInfoFill` 位于客户端库 `pubsub_client_suber.c:68`（订阅成功处理 Sub Ack 时填充发布者信息），并非 Broker 函数；② **违背 `ARMED` 零挂载**：录制抽屉在非 `CAPTURING` 期间就要展示候选，常驻挂探针违规，仅 `CAPTURING` 期挂又抓不到常驻进程启动时已完成的注册；③ 跨租户越权观测与 Broker 共享核心组件故障域风险 |
| R-7 | Agent 自动调用管理面 `show pubsub`（原提案 D3-2） | 依赖外部产品管理面（SSP `DBG_CmdExec_Show`）对接，且 Agent 受 [deps_test.go](../../cmd/agent/deps_test.go) 零 `os/exec` 守卫限制；`show pubsub`（`pubsub_clientdbg.c:782-786`）仅保留为部署期人工维测对账手段，不进自动链路 |

---

## 3. 核心架构决策（D1 ~ D7）

### D1　录制边界双入口盲录（P-1 + P-2）、授权判定矩阵与首期裁剪

录制会话（`RecordingSession`）内，仅对**明确授权范围内的进程**（`SHARED`/`PRIVATE` 所有权校验与单机排他租约不变，越权 `403`、争抢 `409`）挂载以下入口 `uprobe`。**握手仅声明 Agent 能力，每次录制启动均须显式下发观测目标与盲录开关；普通录制、快速录制、单进程移除统一遵循下表规则**（服务端、Agent、入库器共用同一判定语义）：

#### 录制边界授权判定矩阵（必守）

| 场景 | 允许挂载与采集范围 | 必须验证 |
| --- | --- | --- |
| **明选进程 + 显式开启盲录 + 无绑定** | 挂 P-1、P-2，全部命中进观测通道（`0x0A`） | 按会话、Agent、进程实例、端点、UID、方向核验回执 |
| **明选进程 + 勾选有效 PUB 绑定** | 对应 PUB 走契约通道（`0x09`），其他许可流量按观测规则走 `0x0A` | 明确同一事件不重复计入候选统计；自发自收场景按 `(pid, side, topic)` 分侧区分 |
| **仅自动补挂发布者（`auto_publisher_heal`）** | **仅挂 P-1 且仅限已确认的契约 topic 与绑定**；严禁挂 P-2 | 未授权 topic **在复制载荷与预留 ringbuf 空间前丢弃**，不得借盲录越权采集发布者其他 topic |
| **下次全量（降采样豁免）** | 仅取消指定观测项的速率降采样 | 不得扩大进程授权范围，不得赋予重放注入资格 |
| **显式去勾 / 盲录关闭 / 旧 Agent 未协商** | 严禁扩大采集范围 | 显式区分「仅取消契约采集」与「完全排除」；完全排除时两通道均不得回收数据 |

| 探针点 | 符号 | 覆盖范围 | 句柄/参数读取 |
| --- | --- | --- | --- |
| **P-1 发布入口** | `PUBSUB_ProduceDataOneWay` | 进程主动 `PUB` | `DOPHI_PUB_TOPIC_S`：`+16` `acPubTopicName[64]`、`+88` `ullTopicID`；`rsi` 为 `DataWithTrace` 字节流，`edx` 为长度 |
| **P-2 被动消费收敛点** | `pubsubSubscribePassiveProc` | 全部被动 `SUB` 消费（直通/异步/调度框架三路径） | `%rdi`=`DOPHI_SUB_TOPIC_S*`（`+16` `acSubTopicName[64]`、`+80` `ucTopicNameLen`、`+96` `ullTopicID`）；`%rsi`=`PUBSUB_CONSUME_MSG_S*`（`+0` `ppucMsg` 双重指针、`+8` `uiMsgLen`、`+12` `usExternHeadLen`） |

关键实现约束：

1. **授权范围与抽样策略解耦（支持自发自收分侧）**：
   - 同一 PID 同一 topic 可能同时存在主动 PUB 与被动 SUB（如 `AllProcessInfo`），单一 `uint8` 豁免值无法表达分侧授权。内核侧须拆分为：PID 级授权模式位（显式区分「允许 P-1 盲录」「允许 P-2 盲录」「仅契约白名单」）+ 按 **`(pid, side, topic)`** 索引的授权/豁免策略 map。
2. **P-2 ABI 校验时机与内核读取安全边界**：
   - **挂载前**仅可检查：CPU 架构、目标进程映射的 `libdophipubsub.so` 路径、动态符号偏移与匿名 PMU 挂载能力（`ucTopicNameLen` 属于运行期入参实例字段，挂载前无从定位该实例）；
   - **P-2 运行期命中时**核验：`ucTopicNameLen`（`+80`）与实际 NUL 位置一致且满足 `0 < len < 64`；`pstConsumeMsg->ppucMsg`（`+0`）两次解引用逐级判空；读取 `uiMsgLen`（`+8`）与 `usExternHeadLen`（`+12`）后**校验 `usExternHeadLen <= uiMsgLen && usExternHeadLen <= 256`** 再执行指针偏移 `msg_ptr + usExternHeadLen`，防止无符号下溢与 Verifier 拒绝。无命中时记为「待运行期验证」；持续异常时按 PID 降级关闭 P-2 并保留 P-1；
   - **严禁硬编码 `usExternHeadLen == 20`，且严禁以 extern head 提取跨侧关联 trace**：同 topic（如 `MSC_PARA_EVENT`）在不同构建/轮次已实测同时存在 `usExternHeadLen == 0` 与 `20`，须逐包按 `+12` 动态剥离；V-5 活体反例证实同一条消息中 extern head 的 `PUBSUB_DOTR_TRACE_KEY_S`（传输层在 P-1 后附加的发送侧上下文）与内层 `DataWithTrace` 的 `traceId/spanId` **数值不等**，因此 **P-1 与 P-2 必须统一在剥离 extern head 后的 `DataWithTrace` 中解码提取 `traceId / spanId / fatherSpanId`**，extern head 仅用于计算剥离偏移。
3. **运行时符号解析、多挂点跟踪与降级**：
   - 严格沿用 [pubsub_symbols.go](../../pkg/transport/pubsub_symbols.go) 的纯 Go `debug/elf` 动态偏移解析，**严禁硬编码任何 `.so` 文件偏移**（同符号不同部署副本已实测偏移不同：`0x11b30` vs `0x11690`）；
   - 现行 [pubsub_manager.go](../../pkg/ebpf/pubsub_manager.go) 按单 `PID` 仅存一个 `io.Closer` 且拒绝重复 PID；实施须升级为按 **`(pid, hook)`** 跟踪多链接，完整覆盖同 PID 双挂（P-1 + P-2）、第二挂点失败回滚、单进程移除（同时卸载该 PID 的 P-1/P-2）及五出口幂等清理；
   - P-2 符号缺失或匿名挂载失败时显式降级为仅 P-1，并在会话诊断回执中可见。
4. **首期裁剪决策**：
   - **P-3（`pubsubDataActiveConsumeMsgProc`）不立项**：在平台仓 `swp` 与业务仓全库检索为 **0 处使用**，无业务方需求；
   - **首期不引入 `uretprobe`**：消费结果仅存在于函数返回值，时延结构 `PUBSUB_SUBER_CONSUME_TIME_STAMP_S` 实为 48B 6 字段结构（非四元组）。M46-A 仅挂 P-1 + P-2 入口 `uprobe` 采集 `topic + payload + trace_key`，暂不采消费结果与时延字段，以规避 verifier 复杂度、异常退出配对泄漏与工期膨胀。
5. **载荷截断上限维持 `PUBSUB_MAX_PAYLOAD = 4096B`**：
   - 现行 [pubsub_probe.c](../../pkg/ebpf/bpf/pubsub_probe.c) 在 `:132-135` 通过 `if (copy_len > PUBSUB_MAX_PAYLOAD)` 执行截断钳制，而在 `:151/:158` 的 `else` 分支（覆盖**全部 `copy_len < PUBSUB_MAX_PAYLOAD`** 的包）使用位掩码 `copy_len & (PUBSUB_MAX_PAYLOAD - 1)` 满足 Verifier 边界检查；**严禁直接改为非 2 的幂值（如 `12288` = `0x3000`，掩码 `0x2FFF` 会抹掉 bit 12）**，否则 `5912`（`0x1718`）会仅读取 `1816B` 却上报 `data_len=5912, truncated=0` 且混入 `4096B` 未初始化 ringbuf 脏内存（`4096` 甚至会读取 `0B`），同时每条事件内存占用从 `~4.2KB` 膨胀至 `~12.3KB`、大幅压缩 ringbuf 可容纳条数。
   - **截断边界统一定义**：**内核态须先按 `msg_ptr + usExternHeadLen` 剥头定位 `DataWithTrace`，再基于 `DataWithTrace` 净长度判定截断并拷贝最多 `4096B`**；严禁先截断含 extern head 的原包再在用户态剥头（否则 `4096B` 净载荷 + `20B` extern head 会被误截成 `4076B`）。验收必须覆盖 `4095 / 4096 / 4097B` × `usExternHeadLen = 0 / 20B` 组合。M46-A 保持 `4096B` 上限：**观测层允许 `truncated=true` 入库并显式标记（禁止用于注入），契约层保持拒收截断帧**（[event_ingestor.go](../../internal/server/recorder/event_ingestor.go)）。后续若确需扩大上限，必须取 2 的幂（如 `16384`）或改写边界钳制并同步复核 `evt->data` 与 ringbuf 容量预算。

### D2　噪音自适应抑制、全链路背压隔离与停录排空

1. **内核 Map 容量与分侧策略编码**：
   - [pubsub_probe.c](../../pkg/ebpf/bpf/pubsub_probe.c) 中策略 map 键升级为 **`{ __u32 pid; __u8 side; char topic[64]; }`**（对齐 D1 自发自收分侧授权），容量由 `256` 扩至 **`1024`**（与同文件 `pubsub_target_pids_map` 对齐，规避多进程 × 百余活跃 topic 溢出）。
   - Map `value` 仅表达**抽样豁免语义**（进程能否盲录由独立的 PID 级授权模式位决定，严禁混淆授权与抽样）：
     - `1 = CONTRACT_EXEMPT`：已在 `contract_event_bindings` 中启用的契约 topic，**天然豁免自适应降采样**（防止单次 Zigzag 扫描短时连发 29 条 `MSC_PARA_EVENT` 触发限流而漏采契约事件）；
     - `2 = USER_PROMOTED`：用户显式升格为全量采集的观测 topic（**仅下次录制生效**，M46-A 轻量化实现为会话启动参数或产品级配置项显式下发，不做复杂多用户状态机与录制中热更新）；
     - 未命中：仅对已开启盲录模式位的明选进程执行观测模式与自适应速率降采样；对自动补挂发布者（仅契约模式）在复制载荷前直接丢弃。
2. **速率降采样参数规格与分层统计**：
   - 按 `(pid, side, topic)` 维护滑动窗口速率计数（窗口时长 `window_sec` 默认 **`5s`**，支持配置为 `1s`；超阈后采样率 `1/N` 默认 `1/10`、计数 map 建议容量 `2048` 并在满表时执行保守降采样或 LRU 淘汰，均须可配置且有界）；*实证：`ECS_TOPIC_EXPO_FIELD_STATUS_CHANGED` 单 PID 1,746 次发布每次新建 `Publisher-N` 对象（1,746 个不同名），按 `(pid, side, topic)` 建键天然免疫对象 churn*；
   - **双机制降采样定案（基于 V-1 第二轮结构化单 PID 直测）**：
     1. **滑动窗口与突发阈值定案**：直测证实 `MSC_PARA_EVENT` 单 PID `P99=19/s, max=21/s`、`ESC_PARA_EVENT` `max=14–17/s`，默认采用 **`5s` 滑动窗口（默认阈值 `100 次/5s/进程`）** 均化吸收短突发；若切回 `1s` 粒度则默认阈值设为 **`25 次/秒/进程`**；
     2. **PUB/SUB 双侧心跳与事件枢纽默认降采样规则**：直测证实 `AllProcessInfo` 单 PID 恒定 `12/s`（max `15/s`）、`ProcessInfo` 恒定 `8/s`（纯速率阈值无法抑制），而 `SWP_EH_EVENT` 在 **PUB（EHSF）与 SUB（20 个业务进程）双侧**均高达 `P99=96/s, max=136/s`；因此对心跳/设备数据族/事件枢纽类 topic（`AllProcessInfo`、`ProcessInfo`、`SWP_EH_EVENT`、`GV*`/`TC*`/`OCP*`）引入可配置的「**PUB/SUB 双侧默认降采样规则**」（支持「下次全量」覆写豁免）。*实现边界：M46-A 内核态**不新增**对 `acPubOrSubName`（如 `event0_1_` 前缀）的读取，避免引入未验证的额外结构体偏移风险*；
   - 停录抑制摘要对齐 [ADR-25](./25-noise-service-filtering-and-traffic-denoising-adr.md)，经 `StopMonitorResp` 新增字段回传并持久化到 `RecordingSession`。须按 `(pid, topic, side)` 分别统计：**采样前命中数、主动抑制数、内核 ringbuf 丢弃数、Agent 缓冲丢弃数、主控异步队列丢弃数、实际落库数**；
   - UI 候选榜中「最大载荷长度」「截断比例」若仅来自留样，必须显式标注为「**基于留样统计**」。
3. **内核 → Agent → 主控全链路背压隔离与停录排空**：
   - **内核侧（关键）**：现行 [pubsub_probe.c](../../pkg/ebpf/bpf/pubsub_probe.c) 仅有一个 4MB `pubsub_ringbuf`。**仅拆分 Agent 侧 64MB 内存缓冲无法防止观测帧在内核态挤占契约事件空间**。必须在 `bpf_ringbuf_reserve` 与载荷拷贝前完成分类，**拆分契约事件与观测帧的内核 ringbuf 预算**（优先采用独立双 ringbuf：如契约 ringbuf + 观测 ringbuf，或严格硬隔离预留预算）；
   - **Agent 侧**：现行 `RecordingSession.MaxFrames`（[recording.go](../../models/recording.go)、[assembler.go](../../internal/server/recorder/assembler.go)）仅约束 RPC 组帧器；`0x0A` 观测帧必须走**独立有界缓冲或低优先级背压丢弃通道**（预算用尽优先丢弃观测帧并计数），严禁挤爆 64MB [BoundedSessionBuffer](../../internal/agent/server/buffer.go) 导致核心 RPC 或 `0x09` 契约事件丢帧；
   - **主控侧**：`0x0A` 观测帧入库必须走**有界异步批量写入**，严禁在 WebSocket 读循环中同步写库阻塞 RPC 组帧与 `0x09` 入库；
   - **停录排空顺序**：现行 [orchestrator.go](../../internal/server/recorder/orchestrator.go) 收到 `0x07 EventSessionDrained` 会立即退出 WS 读循环。停录必须严格按 **「① 停止探针生产 → ② 分别排空核心/契约队列与观测低优队列（超时则统计超时丢弃）→ ③ 最后发送 `0x07 EventSessionDrained`」** 执行，严禁 `0x07` 抢先送达截断观测尾部。

### D3　观测聚合候选发现（零额外探针）

放弃 R-6（Broker 挂点）与 R-7（管理面自动命令），采用零额外探针方案：

- **候选项视图** = 观测记录按 `(product_id, arch_process_id, topic, side)` 聚合统计（含活跃频次、首末次时间、最大载荷长度、截断比例） ∪ 静态清单；
- 录制抽屉按实测速率分级展示（正常业务 / 高频疑似心跳 / 已绑定契约），用户勾选候选即可生成 `contract_event_bindings` 草稿，进入负责人审核启用流；
- `<现网全系统环境>` 的活跃 topic 实测分布与长度统计可直接作为候选视图排序与 UI 验收基准。

### D4　观测-契约分层、ADR-44 门禁对齐与 ADR-43 共存口径

| 层 | 存储表 | 允许能力 | 安全与质量门禁 |
| --- | --- | --- | --- |
| **观测层** | `contract_pubsub_observation_records` | 统计/候选共享、检索、速率分析、绑定草稿生成、跨侧候选关联 | **O-1 已定案**：共享会话成员共享统计与候选，原始载荷/Hex/解码 JSON 默认仅会话所有者与管理员可读（`PRIVATE -> SHARED` 保持限制）；**严禁用于重放注入**（尝试注入一律返 `422`） |
| **契约层** | `contract_event_records` | 重放注入、黄金套件、有状态门禁 | 必须启用 `contract_event_bindings`、未截断、剥壳成功、通过分侧回执与来源证明核验；注入严格遵循 ADR-44 门禁 |

1. **O-1 访问权限与生命周期隔离（已定案）**：
   - 跨产品严格隔离；共享会话对可见成员**仅共享候选列表与统计计数**，原始 `payload_bytes`、Hex 与解码 JSON **默认仅会话所有者与管理员可读**（列表接口省略载荷列，详情接口强制校验 Owner/Admin，他人越权返 `403`）；
   - 会话由 `PRIVATE` 发布为 `SHARED`（`PublishSession`）时，**继续保持原有未知观测载荷的 Owner/Admin 访问限制**；
   - 跨会话候选视图必须**先按当前用户有权访问的会话集合过滤再聚合**，防止从 topic 名、时间窗口与频次推知他人 `PRIVATE` 录制；
   - 删除会话（`DeleteSession`）时级联删除关联的 `contract_pubsub_observation_records` 行；停录抑制摘要随 `RecordingSession` 生命周期保留/删除；*注：M46-A 暂不新增未知载荷明文共享审批流，一期硬限制为 Owner/Admin 可读*。
2. **注入门禁严格对齐 ADR-44（纠正原提案 `PUB_STUB / Sub==0` 混淆）**：
   - `PUB_STUB` 与 `Sub==0`（冲突返 `409 CSG_SERVICE_ALREADY_PUBLISHED`）是 [ADR-21](./21-csg-aware-agent-service-discovery-and-replay-mock-adr.md) 针对 **CSG RPC 服务仿真桩**的门禁（[sim_controller.go](../../internal/agent/csg/sim_controller.go)），目的为防止抢占在线真实 RPC 实例；
   - **Pub/Sub 事件注入语义恰恰相反**：补发事件要求目标进程在线订阅该 topic（`Sub >= 1`）。其真实安全门禁以 [ADR-44](./44-intranet-access-policy-adr.md) 为准：`contract_agent_event_policies` 三元组端点策略、`bound_tenant_uid` 锚定、载荷快照 SHA-256 校验、白名单绑定与单机排他 `REPLAY` 租约（严格区分状态码：`403` 策略拒绝/UID 变更、`409` 租约冲突、`422` 计划非法/通道未就绪）。
3. **禁止追认原始盲录 & `DELIVER` 来源证明**：
   - 现行 [event_ingestor.go](../../internal/server/recorder/event_ingestor.go) 按发布者架构进程匹配绑定与挂载回执并写入发布者身份；P-2 仅能证明「订阅者收到了消息」，**无法单独证明哪一个发布者发送了它**；
   - **首次盲录仅能生成草稿**，绑定审批生效后须重新录制；`DELIVER` 若要入契约层，必须具备分侧契约授权、挂载回执并分别记录「捕获进程、订阅者、已核实的发布者」。无法独立核实来源时继续保持只读，**严禁将订阅者填作发布者或用目录声明替代现场证据**。
4. **与 ADR-43 D2 共存 & 四元组重定位为「跨侧候选关联键」**：
   - **优先级**：保留 ADR-43 D2 的同租户发布者自动补挂作为契约层首选 `PUB` 来源；P-2 盲录用于未知 topic 发现及发布者无法纳管时的只读观测（**多节点部署下存在 PUB 在远端节点、本机仅见 SUB 的 topic，如 `WSSSD_R_STATUS_CHANGED`，此时 P-2 盲录为唯一可观测入口**）；
   - **展示口径**：同批次同时捕获 `PUB` 与 `DELIVER` 时，调用链与时序泳道默认主展示 `PUB`，`DELIVER` 作为对账与观测辅通道；
   - **四元组 `(topic, trace_id, span_id, payload_sha256)` 仅作跨侧候选关联键，严禁作强制去重键**：若同一 span 连续发布两条完全相同的消息且两个订阅者各收两次，正确结果必须保留全部 **2 条 PUB 和 4 条 DELIVER**（单 PID 同秒多订阅对象投递，如 `AllProcessInfo` 单 PID ~12 个常驻对象，亦须按 `source_seq` 独立保真，严禁合并）。存储幂等、视图关联与重放选择必须分离：每条采集记录携带稳定来源序号（`source_seq`），跨侧关联优先使用剥头后的完整 `RawData` SHA-256 并按订阅实例与发生次序呈现一对多关系；`trace_id == ""`、缺 span、截断或同键多解时仅作弱候选提示，不自动合并也不生成重复注入计划；
   - **既有唯一索引与 span 宽度定案**：实施时须同步复核 [event_partition_manager.go](../../models/event_partition_manager.go) 中 `uk_contract_er_dedup` 与新观测表索引，避免同一时间戳下不同 `side` / `process_id` 发生误冲突；V-5 已证实内层 `DataWithTrace.spanId` 高 32 bit 恒 0（发布侧 `uint32` 零扩展、订阅侧 `static_cast<VOS_UINT32>`、生成侧 32 位，121/121 活体零例外），跨侧关联**直接按内层 `DataWithTrace.spanId` 匹配，严禁混用 extern head 的 `uiPubsubSpanID`**。
5. **SUB 重放分类与拆分推进（M46-C1a / M46-C1b vs M46-C2）**：
   - **A 类（因果闭环型）**：如 `MSC_PARA_EVENT` / `ESC_PARA_EVENT`（前置 RPC 返 ID → 事件携 ID → 后置拉取 RPC 消费 ID），拆分为两段独立评审推进：
     - **M46-C1a**：聚焦来源可证、运行于独立重放环境的现有 `SCActionResultAvailableMsg` 结构体链路与跨侧候选关联展示；
     - **M46-C1b**：通用 `PROTOBUF` 关联键路径变异与重放引擎扩展（前置应答 / 事件关联键 / 消费请求三处通用字段路径定义、独立于盲录的注入能力协商），**单独准入评审并重估工期**；
   - **B 类（无前置纯通知型）**：如 `WASSD_STATUS_TOPIC_CHANGED`（源码核实 WAL 是 `WAC_STATUS_TOPIC_CHANGED` 的**发布方**、是 `WASSD_STATUS_TOPIC_CHANGED` 的**订阅方**），无前置 RPC、无关联键、无后置拉取 RPC，**从本 ADR 剥离，单列后续 ADR（M46-C2）设计**。
6. **独立重放环境前提与共享环境禁注门禁（O-2 已定案关闭）**：
   - 现行 `SelfCheck`（[client.go](../../pkg/dophi_pubsub/client.go)）仅在隔离自检 topic `CCTR_SELFTEST_<pid>` 注册发布，无法排除同租户的其他订阅者；V-6 PID 级精确清单确认 `MSC_PARA_EVENT` 确定性投递至 **4 个有状态业务 PID**（CSDRL/WPL/WAL/FLL，扇出 `4.00`）、`ESC_PARA_EVENT` 投递至 **7 个有状态业务 PID**（RPL/CSDRL/WPL/ICSEL/ICIPL/ISSIL/RAIPL，扇出 `7.00`），且现网存在调试进程（如 `python3 suber116`）订阅业务 topic；同时源码核实 `PUBSUB_MSG_ATTR_SUBER_ID` 走 `PUBSUB_ProduceDataSync` 且目标不匹配时**静默回退为 0 长度槽（无错误反馈）**，**否决定向单播作为共享环境注入首选机制**；
   - **O-2 正式关闭定案**：平台重放环境**均为独立独占环境，不存在跨用户/跨业务域的共享环境重放**。据此固化两条硬门禁：① 事件注入**仅允许在独立重放环境执行，严禁对共享环境开启 `inject_enabled`**；② 严格保留 ADR-44 端点策略、`bound_tenant_uid` 锚定与单机排他 `REPLAY` 租约（严格区分 `403`/`409`/`422`）作为防误配护栏。

### D5　存储模型、条件唯一索引、信封协议与编号展示

1. **新观测表 `contract_pubsub_observation_records`**：
   - 严格遵循 `config.TablePrefix`（`contract_`）前缀红线（[architecture_guard_test.go](../../models/architecture_guard_test.go)）；
   - 包含 `product_id`（ADR-36 C 类业务表必填），核心字段：`id, occurred_at, product_id, version_id, agent_id, session_id, source_seq, process_id, arch_process_id, side(PUB|DELIVER), topic, topic_id, pid, uid, process_name, envelope_status(OK|EMPTY_RAW|DECODE_FAILED), payload_bytes, payload_sha256, orig_len, truncated, trace_id, span_id, father_span_id, sample_rate, suppressed_count`（其中 `version_id`/`agent_id` 用于从会话快照定位对应的版本化解码器，`source_seq` 为单会话内单 Agent 的稳定来源序号）；
   - 仿照 [event_partition_manager.go](../../models/event_partition_manager.go) 按 `occurred_at` 执行 PostgreSQL 按日 `PARTITION BY RANGE`，接入 [retention.go](../../internal/server/recorder/retention.go) 自动 DROP 过期子分区，**独立短保留期建议 7 天**（独立于契约事件 30 天）；`DeleteSession` 同步级联删除该会话观测行；
   - 同步更新 `models/db.go`（`OwnModels` / `BusinessTableNames`）与 `models/architecture_guard_test.go` 表计数守卫。
2. **新事件目录表 `contract_event_catalogs`（M46-B 新增）**：
   - 严格遵循 `config.TablePrefix`（`contract_`）与 ADR-36 `product_id` 要求；
   - **两条互斥条件唯一索引**（避免多个动态模板省略 `topic` 时撞同一空串键或无法去重）：
     - 精确项：`UNIQUE (product_id, version_id, topic) WHERE is_dynamic = false`；
     - 动态模板：`UNIQUE (product_id, version_id, topic_pattern) WHERE is_dynamic = true`；
     - 配合 `CHECK` 约束确保 `is_dynamic = false` 时 `topic` 非空且 `topic_pattern` 为空、`is_dynamic = true` 时 `topic_pattern` 非空且 `topic` 为空。
   - 承载 topic 级契约定义与线索字段：`id, product_id, version_id, topic, is_dynamic, topic_pattern, payload_format, payload_type, proto_file, struct_size, struct_layout, decode_enabled, stateful_hint, correlation_field_hint, publishers_hint, subscribers_hint, description, catalog_sha256, manifest_sha256, source_refs, created_at, updated_at`；
   - **目录快照防篡改**：`contract_event_bindings` 通过可选外键 `catalog_id` 引用目录定义，且**已批准开启 `inject_enabled = true` 的绑定必须同步锁定引用时的 `catalog_sha256`**（目录重新导入改动布局或路径时，不得静默改变存量已批准重放绑定，须保持固定快照或自动暂停注入直至复核）；
   - **`models/architecture_guard_test.go` 表计数守卫演进路径**：现行 `53 OwnModels + 2 分区表 = 55 张`（`BusinessTableNames = 54`）→ M46-A 新增分区表 `contract_pubsub_observation_records` 后 **`53 + 3 = 56 张`**（`BusinessTableNames = 55`）→ M46-B 新增普通表 `contract_event_catalogs` 后 **`54 + 3 = 57 张`**（`BusinessTableNames = 56`）。
3. **主从协议与能力协商**：
   - `HandshakeResp.contract_event`（[protocol.go](../../pkg/agentproto/protocol.go)）新增 `blind_observation: bool` 与 `mount_points` 动态声明；**每次录制启动仍须显式下发观测目标与盲录开关**，握手仅作能力声明；
   - 新增独立 WebSocket 事件信封 **`EventPubsubObservation = 0x0A`**（与 `0x09 EventContractEvent` 物理路由和缓冲队列解耦，保持 `event_ingestor.go` 对 `0x09` 的强校验不被削弱）；旧版 Agent 未协商 `blind_observation` 时自动降级为仅契约模式；
   - M46-C1b 通用 `PROTOBUF` 注入须另行新增**独立于盲录的注入能力协商位**，旧 Agent 在下发前即被拦截。
4. **编号展示**：遵循 [ADR-45](./45-user-friendly-identifier-display-policy-adr.md)，录制/重放上下文中 `#` 专指 `seq_no`，数据库主键统一显式标 `ID:`。

### D6　探针卫生与物理防腐红线（继承并加固）

- **`ARMED` 零挂载与零 tracefs 回退**：仅 `CAPTURING` 期间通过匿名 `perf_event_open` 挂载 uprobe；完成 / 取消 / `/purge` / 主控失联 5 分钟 / 退出信号五出口幂等清理。**严禁 `cilium/ebpf` 静默回退 tracefs**：当前依赖 `cilium/ebpf v0.22.0` 的 `link/uprobe.go` 在 perf PMU 路径返回不支持时会尝试写全局 tracefs（`uprobe_events`）；实现须确保匿名 PMU 路径不可用时直接拒绝该挂点并上报降级，不得写入全局 tracefs（详见 §6 `V-2`）；
- **内核能力与 `RLIMIT_MEMLOCK`（区分基线与 uprobe 自身）**：目标内核 `6.4.0-150700.51-default`（SLES 15 SP7、`perf_event_paranoid=2`、`ulimit -l=8192KB`）已实证匿名 `perf_event_open` uprobe 可用且零 `uprobe_events` 写入。uprobe + `pt_regs` + `bpf_probe_read_user` **不依赖 BTF**，依赖内核 `uprobe`/`perf_event_open` 与 `CAP_BPF` / `CAP_PERFMON` / `CAP_SYS_PTRACE`；非 root 模式下现行 Agent 统一能力检查 [manager.go](../../pkg/ebpf/manager.go) 还会校验 `CAP_NET_ADMIN`（Agent 网络捕获基线需求），文档与预检提示应分开表述两者。**工程约束与实证定案**：M46-A 在 Agent 启动/加载前调用 `rlimit.RemoveMemlock()`（兼顾低 `RLIMIT_MEMLOCK` 或老内核）并将 BPF 加载失败映射为显式降级诊断而非静默重试；`V-2` 隔离真机已实证 **A 组最小权限（`CAP_BPF`、`CAP_PERFMON`、`CAP_SYS_PTRACE`、`CAP_NET_ADMIN`）直接通过，`rlimit.RemoveMemlock()` 成功、无需 `CAP_SYS_RESOURCE`**。此外，非 root 若缺少 tracefs 只读权限（DAC 文件权限，非 `CAP_SYS_PTRACE`），核心常驻钩子 `sched_process_exec` 会打印告警并自动降级为 2s 后台进程巡检（2/3 常驻钩子），**仅不影响 Pub/Sub 与 DRT 匿名 uprobe 挂载与采集；TCP 入站（TCP-In）依赖 syscall tracepoint，tracefs 不可读会导致 TCP 录制 fail-fast（HTTP 503 `INGRESS_UNAVAILABLE`）**。生产 Agent 启动默认强制校验完整权限含 `tracefs` 可读（`--require-caps=true`，推荐 `sudo` 运行，不足则直接退出）；仅做 `V-2` 隔离单项实测或纯 uprobe 场景时才需传 `--require-caps=false` 或补充 `cap_dac_read_search`；
- **零侵入与纯 Go**：`dopra`/`swp`/Broker 零修改；Agent 纯 Go、零 CGO、零 `os/exec`（[deps_test.go](../../cmd/agent/deps_test.go)）；
- **租户隔离**：单 uid 租户隔离与 `@broker_ns<uid>` 限定不变，越权 `403`、租约争抢 `409`。

### D7　事件契约目录、载荷格式极简定义与轻量 JSON 批量导入（双轮驱动）

观测盲录解决了「先看见」的问题，但如果没有载荷格式定义，`DataWithTrace.rawData` 始终只是十六进制字节流，既不可读也无法在重放变异时改写关联键。本决策以**「静态目录导入（目标覆盖 ~80% 已知 topic 载荷契约；当前三仓初筛命中现网活跃名 `65/140 = 46.4%`，剩余 75 个含未扫仓库与动态拼接）+ 动态盲录观测（覆盖动态 topic 与运行拓扑）」**双轮驱动，同时避免为事件另造第二套 `.proto` 真源：

1. **四态解耦与 `inject_enabled × stateful` 组合门禁**：
   - 解码定义归属独立目录表 `contract_event_catalogs`（条件唯一索引见 D5），重放运行绑定归属 `contract_event_bindings`（可选外键 `catalog_id` 并锁定已批准时的 `catalog_sha256`）。**显式解耦四类状态**：
     - **目录解码（`decode_enabled`）**：仅控制报文可读解剖，低门槛可批量导入；
     - **绑定生效态（`DRAFT` vs `ENABLED` / `DISABLED`）**：未审核草稿（`DRAFT`）**严禁参与 `EffectiveEventBindings` 计算，也不得遮蔽全局有效项**；需明确区分显式禁用覆盖、全局版本与历史套件迁移口径（修正现行 [contract_event_binding_handler.go](../../handlers/contract_event_binding_handler.go) 默认 `enabled=true, stateful=true, correlation_field="actionId"` 及模型默认偏移 `8`）；
     - **重放注入白名单（`inject_enabled`）**：限模块/子系统负责人或 `contract_admin` 确认并受 ADR-44 策略约束（**存量 `contract_event_bindings` 当前无 `inject_enabled` 字段，迁移需显式复核**）；
     - **有状态依赖（`stateful`）**：标识入口是否要求前置 RPC 因果闭环。`correlation_offset` 改用可空类型（指针），严格区分合法偏移 `0` 与「未设置」。
   - **`inject_enabled × stateful` 组合门禁（严禁放松重放校验）**：
     - **A 类（`stateful = true`）** 开启 `inject_enabled = true` 必须同时具备非空 `correlation_field`（`C_STRUCT` 须含有效偏移锚点、`PROTOBUF` 须含合法字段路径）+ 前置 RPC / 依赖组证据；
     - **B 类（`stateful = false`，纯通知型）** **持续禁止开启 `inject_enabled = true`，直至 M46-C2 新机制正式启用**（独立 ADR 立项本身不改变授权）；
     - 目录 JSON 导入仅允许写入 `stateful_hint` / `correlation_field_hint` 提示位，严禁修改或开启 `inject_enabled`。
2. **三类载荷格式、剥壳状态贯通与版本化 `Registry` 查找规则**：
   - **`PROTOBUF`（主力）**：只需声明 `payload_type`（完整 Protobuf Message 全名，如 `wa.wal.WACStatusChangedMsg`，可选 `proto_file` 用于重名消歧），直接复用 `internal/server/decoder` 产品版本编译池解码为 JSON；**严禁为事件另行生成或维护独立 `.proto` 文件**；
   - **`C_STRUCT`（极少数裸结构体，如 16B `SCActionResultAvailableMsg`）**：通过声明式 `struct_layout`（字段名、类型、偏移、可选 `size` / `is_correlation`）替代 [contract_event.go](../../models/contract_event.go) 中的 Go 硬编码解析；除导入期静态 `struct_size` 校验外，**运行期解析必须再次校验实际 `len(rawData)` 不越界**；
   - **`RAW_BYTES`（默认兜底）**：零配置，仅展示 Hex 与字节长度，不阻塞先录先看。
   - **剥壳状态与截断门禁（贯通 Agent → 入库 → 展示 → 关联 → 注入）**：现行 [pubsub_uprobe_probe.go](../../pkg/transport/pubsub_uprobe_probe.go) 在 `DecodeDataWithTrace` 失败时会把整段原始字节塞入 `PayloadBytes`，[event_ingestor.go](../../internal/server/recorder/event_ingestor.go) 仍会尝试提取关联键。M46-A 须在 Agent 侧即显式上报 `envelope_status`（区分 `OK` / `EMPTY_RAW` / `DECODE_FAILED`），入库器**严禁对 `DECODE_FAILED` 或 `truncated == true` 的帧执行关联键提取与可信业务解码**（仅留存观测，绝不进入契约关联与推荐）；完整空 `RawData`（`EMPTY_RAW`）与剥壳失败必须分开表示。
   - **`CompiledRegistry` 新增事件解码入口（修正 `FileClosures` 空值缺陷）**：现行 [registry.go](../../internal/server/decoder/registry.go) 中 `fileClosures` **仅在全池联合编译冲突降级时才会构建，正常无冲突编译时为空**，且 `collectOwnFilesMapFromSchemas` 在更早的合并阶段就可能按同名文件路径覆盖。新增 `DecodeEventPayload(productID, typeName, protoFile, rawData)` 与 `LookupEventMessageDescriptor(...)` 时，须在**正常编译与冲突降级两条路径**下统一按 **`(source_schema, declared_proto_file, message_full_name)`** 建立事件消息索引（并补建 `ShortMessages` / `AmbiguousShortMessages` 索引）：
     1. 显式携带 `proto_file` 时，核验声明文件与来源描述集确实匹配；跨来源同名文件无法唯一定位时返 `AMBIGUOUS` 并列出候选；
     2. 未带 `proto_file` 且为全名时，查全池索引（仅存在多定义冲突 `len > 1` 时返 `AMBIGUOUS`；全局冲突降级态下因已逐 `(source_schema, own_file)` 构建独立闭包并采集同名冲突，全池唯一定义放行 `MATCHED`、输出非阻塞 `Warning` 并在导入时自动固化 `payload_type` 与 `proto_file`）；
     3. 无包前缀短名查 `ShortMessages` / `AmbiguousShortMessages`，多包同名报 `AMBIGUOUS` 并列出全部候选 `(full_name, proto_file)`；全局冲突降级态下全池唯一定义同样放行 `MATCHED` + 非阻塞 `Warning` 并自动固化 `payload_type` 与 `proto_file`。
   - **会话快照版本化解码**：同一会话可包含多个 Agent 版本，详情解码须通过会话快照 `ForVersion`（[task_versions.go](../../internal/server/decoder/task_versions.go)、[registry.go](../../internal/server/decoder/registry.go)）恢复对应版本解码器；快照无法恢复时显式报错并回退 Hex，不得静默改用当前默认版本。
   - **通用 `PROTOBUF` 关联键变异与重放引擎改造范围（归入 M46-C1b）**：现行 [coverage.go](../../internal/server/diff/coverage.go) 与 [event_orchestrator.go](../../pkg/replay/event_orchestrator.go) 硬编码了 `SCActionResultAvailableMsg`、`SCQueueActionA` 与 `SCGetActionResultA`；`PROTOBUF` 重放除复用 `mutation_codec.go` 改写字段路径并保持 Agent 零 `dynamicpb`（[deps_test.go](../../cmd/agent/deps_test.go)）下发最终 `InjectedActionID` 外，还须定义前置应答 / 事件关联键 / 消费请求三处的通用字段路径与类型、新增独立注入能力协商位拦截旧 Agent，并同步覆盖普通重放、黄金固化与执行、CI 及租约后复核。
3. **轻量 JSON 批量导入与安全幂等规则**：
   - 新增导入接口 `POST /api/contract-event-catalog/import?dry_run=true|false`（载荷格式见附录 B：`EventCatalogManifest v1.0`）；**权限须逐条校验目标 topic 关联模块负责人或 `contract_admin`**，防止单模块负责人静默覆盖跨模块共享目录；
   - **`dry_run=true` 预演校验**：逐条校验 `topic ≤ 63B`、`topic` 与 `topic_pattern` 互斥、`C_STRUCT` 偏移/长度不越界，并输出每条 `PROTOBUF` 在当前 `(product_id, version_id, descriptor_fingerprint)` 池中的匹配状态（`MATCHED` / `AMBIGUOUS` / `NOT_FOUND`）；
   - **安全幂等写入**：预演与正式写入须校验同一产品版本与描述集快照；按 D5 两条互斥条件唯一索引幂等 Upsert。正式导入对同名不同定义、无法解析与部分失败须显式报告（默认原子事务回滚或显式勾选跳过失败项），**严禁静默覆盖跨模块定义，严禁自动开启 `inject_enabled=true`，且不得影响已批准绑定锁定的 `catalog_sha256` 快照**；
   - **动态 topic 模板**：静态扫描识别出的运行期拼接 topic 以 `is_dynamic: true` + `topic_pattern` 导入作为参考模板，不直接写入精确 topic 白名单。
4. **ADR-46 落地后的用户操作流**：
   - **冷启动一次**：现网代码扫描导出 `event-catalog.json` → 在平台执行 `dry_run` 预演与一键导入 → 解锁已知且在 Proto 池内匹配成功的 topic 明文 JSON 解码；
   - **日常录制（零前置配置）**：勾选目标进程并显式开启盲录直接开录；高频心跳自动降采样、已绑定契约 topic 天然豁免；偶发误抑制在停录后配置「下次全量」；
   - **日常重放**：已建档链路零配置自动推荐；新发现的动态 topic 经候选榜生成 `DRAFT` 草稿，补选 Protobuf Message（若需解码），仅在通过来源证明与独立重放环境/ADR-44 策略校验后开启「允许重放注入」。

---

## 4. 分阶段交付顺序、影响面与验收清单

### 4.1 分阶段计划与工期估算

| 阶段 | 范围 | 主要影响模块 | 估算工作量（含联调/回归） |
| --- | --- | --- | --- |
| **M46-A　观测盲录闭环** | D1（授权判定矩阵、P-1/P-2 分侧多挂点与运行期 ABI 自检、零 tracefs 回退、4096B 上限与截断边界）+ D2（内核/Agent/主控全链路背压隔离、停录先排空后 `0x07`、分层统计）+ D5（`contract_pubsub_observation_records` 分区表、`0x0A` 信封、`envelope_status`/`source_seq`/`version_id`、`DeleteSession` 级联删除）+ O-1 权限落地 | `pkg/ebpf/`（含 `bpf2go` 生成）、`pkg/transport/`、`pkg/agentproto/`、`internal/agent/server/`、`internal/server/recorder/`、`models/`、`handlers/`、`frontend/src/` | **已交付**（2026-12-23 通过 §6 `V-2`/`V-3`/`V-4` 隔离真机全部门禁） |
| **M46-B　观测聚合候选与事件目录导入** | D3（按权限过滤后聚合候选榜 ∪ 静态清单，生成 `DRAFT` 草稿，留样口径提示）+ D5（`contract_event_catalogs` 互斥条件唯一索引、`catalog_sha256` 锁定与守卫 `56 → 57`）+ D7（四态解耦、`EventCatalogManifest v1.0` 逐条权限导入、`dry_run` 同指纹预演、正常/冲突两路径版本化 `DecodeEventPayload` 解码、声明式 `C_STRUCT` 运行期越界校验） | `models/`、`internal/server/recorder/`、`internal/server/discovery/`、`internal/server/decoder/`、`handlers/`、`frontend/src/` | **已交付**（2026-12-24 降级池复验 `23/23`、823 条正式导入、`AllProcessInfo` 增量升级与存量 103 条回溯解码及五类抽检 PASS） |
| **M46-C1a　现有 SC 结构体链路 SUB 归因与跨侧关联** | 来源可证、运行于独立重放环境的现有 `SCActionResultAvailableMsg` 链路、跨侧候选关联视图（保留一对多真实投递，不强制合并）、复核 `uk_contract_er_dedup` 与 span 宽度规则 | `internal/server/callgraph/`、`internal/server/recorder/`、`models/`、`frontend/src/` | **核心能力已落地**（`uk_contract_er_dedup` 8 列防碰撞、`DELIVER` 来源证明门禁、跨侧一对多候选关联引擎与抽屉视图已实现并配齐自动化单测） |
| **M46-C1b　通用 `PROTOBUF` 关联键重放扩展** | 前置应答 / 事件关联键 / 消费请求三处通用字段路径定义、服务端 `mutation_codec` 动态消息路径改写（保留未知字段）、`EventInjectionPlan.InjectedActionID` 显式下发与独立注入能力协商（旧 Agent 下发前拦截）、普通重放/黄金套件/CI/租约后复核全链路统一 | `internal/server/decoder/`、`internal/server/diff/`、`pkg/agentproto/`、`pkg/replay/`、`models/` | **独立准入评审后重估**（原 3–5 人日未覆盖引擎全链路改造） |
| **M46-C2　无前置纯通知型 SUB 重放** | 针对 `WASSD_STATUS_TOPIC_CHANGED` 等 B 类事件，设计无前置事件驱动触发与多订阅者隔离方案（新机制正式启用前 B 类禁注入） | 待独立立项 | **单列后续 ADR 评估** |

### 4.2 必须覆盖的验收场景

- **M46-A**：
  1. **授权矩阵**：明选进程开盲录可采 P-1/P-2；仅 `auto_publisher_heal` 自动补挂发布者只挂 P-1 且非授权 topic 在复制载荷前丢弃、绝不挂 P-2；显式完全排除时两通道均不回收；自发自收按 `(pid, side, topic)` 正确区分；
  2. **ABI 运行期校验与多挂点**：挂载前仅查架构/库/符号/匿名 PMU；P-2 命中时校验 `ucTopicNameLen`（`+80`）、`ppucMsg` 双重解引用与 `usExternHeadLen`（含 `==0` 路径），**P-1/P-2 统一从剥头后 `DataWithTrace` 提取 `traceId/spanId/fatherSpanId`，不读 extern head trace 字段**，持续异常按 PID 降级保 P-1；`PubsubManager` 支持同 PID 双挂、第二挂点失败回滚、单进程移除与五出口幂等清理；
  3. **零 tracefs 与符号动态解析**：仓库零硬编码偏移；真实 Agent 挂载期间核对全局 `uprobe_events` 无新增、FD 确为 `anon_inode:[perf_event]`，匿名路径不可用时拒绝挂点不回退 tracefs；
  4. **全链路背压与停录排空**：使用固定输入同时构造高频心跳突发 + `29/s` 契约消息 + 慢 DB + 停录积压，对照关闭盲录基线逐层核对损失（区分契约豁免抽样与全链路零丢失），验证 `0x07` 不抢先截断观测尾部；
  5. **截断边界与剥壳失败贯通**：验证**内核先剥 `usExternHeadLen` 再按 `4096B` 截断**，覆盖 `4095 / 4096 / 4097B` × `usExternHeadLen = 0 / 20B`（含 `4096B + 20B ext = 4116B` 必须 `truncated=false` 且完整保留 `4096B`）；剥壳失败的 16B 数据（偏移 8 恰为 7）标 `DECODE_FAILED` 仅留观测，绝不产出 `actionId=7` 或进入契约关联；`EMPTY_RAW` 与 `DECODE_FAILED` 严格区分；
  6. **O-1 权限与表守卫**：覆盖跨产品隔离、他人 `PRIVATE` 不可见、`PRIVATE -> SHARED` 转共享后载荷仍仅 Owner/Admin 可读、`DeleteSession` 级联删除、越权 `403` 与租约冲突 `409`；`contract_pubsub_observation_records` 通过 `make lint-arch` 与 7 天分区 DROP 单测；
  7. **`ARMED` 期零 uprobe 与五出口清理归零**。
- **M46-B**：
  1. **候选与权限**：候选视图先过滤可见会话再聚合，最大长度/截断比例标注「基于留样统计」；勾选候选生成 `DRAFT` 草稿，验证未审核草稿不参与 `EffectiveEventBindings` 且不遮蔽全局有效项；
  2. **目录条件唯一索引**：两个 `is_dynamic = true` 模板连续导入两次可正确去重/更新，不撞空串唯一键；`contract_event_catalogs` 通过 `make lint-arch` 表计数校验（`54 OwnModels + 3 分区表 = 57 张`）；
  3. **导入校验与权限**：`POST /api/contract-event-catalog/import?dry_run=true` 输出 `MATCHED` / `AMBIGUOUS`（含候选列表）/ `NOT_FOUND`、`topic > 63B`、互斥约束与 `C_STRUCT` 静态越界；正式导入逐条校验模块负责人权限、同指纹校验、严禁开启 `inject_enabled=true` 且不篡改已批准绑定锁定的 `catalog_sha256`；
  4. **版本化解码**：覆盖正常无冲突编译、同短名歧义、跨来源同文件名、默认版本切换、会话快照无法恢复；`C_STRUCT` 运行期校验实际 `len(rawData)`；`truncated=true` 或 `DECODE_FAILED` 不产出可信解码；
  5. **四态隔离**：区分合法偏移 `0` 与未设置偏移；B 类（`stateful=false`）在 M46-C2 正式启用前开启 `inject_enabled=true` 被拒。
- **M46-C1a**：
  1. A 类同构未截断且来源可独立核实的 SC 结构体 SUB 记录完成审批后重录方可进入重放闭环；原始盲录观测或截断记录尝试注入返 `422`；
  2. 事件注入限定运行于独立重放环境，遵循 ADR-44 端点策略、`bound_tenant_uid` 与排他 `REPLAY` 租约门禁（按 `403`/`409`/`422` 区分），严禁向共享环境开启注入；
  3. 同一 span 连发 2 条相同消息且 2 订阅者各收 2 次时，保留全部 2 条 PUB 与 4 条 DELIVER，跨侧仅展示一对多候选关联，无误合并、无重复注入计划。
- **M46-C1b**（独立评审准入后验收）：
  1. `PROTOBUF` A 类事件完成前置应答/事件/消费请求三处通用字段路径校验、保留未知字段改写，并由服务端复核最终 `InjectedActionID` 纳入计划指纹一致性校验；
  2. 旧 Agent 在下发前即被新注入能力协商拦截；新 Agent 零 `dynamicpb` 按 `InjectedActionID` 确认消费；普通重放、黄金固化与执行、CI 与租约后复核结果一致。

---

## 5. 已关闭项与待决项

> 以下事项已关闭：
> - ~~原 O-1（`DOPHI_SUB_TOPIC_S` 偏移活体读取）~~ → 已关闭，纠偏为 `+16` / `+80` / `+96`（附录 A.1）；
> - ~~原 O-2（P-3 主动消费使用率）~~ → 已关闭，全仓 0 处使用，不立项；
> - ~~原 O-4（「观测记录」术语白名单与 `lint-arch`）~~ → 已关闭，`check-terminology-guard.mjs` 为黑名单，无需白名单改动；
> - ~~原 O-5（无 BTF 环境可用性）~~ → 已关闭，uprobe 不依赖 BTF，按内核 `perf_event_open` 与 CAP 能力清单校验；
> - ~~v2.2.0 O-1（`SHARED` 共享录制会话中盲录观测记录的访问权限）~~ → **已关闭定案**：可见成员仅共享候选列表与统计计数，原始载荷 / Hex / 解码 JSON 默认仅会话所有者与管理员可读（`PRIVATE -> SHARED` 保持限制，跨会话候选先按权限过滤再聚合，详见 D4.1）；
> - ~~§6 V-5（extern head 32 位 span 与 `DataWithTrace` 64 位 span 映射）~~ → **已关闭定案**：内层 `DataWithTrace.spanId` 高 32 bit 恒 0（121/121 活体 + 三处源码闭环），extern head trace/span 与内层数值不等，已修正 D1.2/D4.4 统一取内层；
> - ~~§6 V-4 核心同构项（P-1 与剥头后 P-2 全载荷 SHA-256）~~ → **核心同构已关闭**：119/119 配对逐字节一致（含 `MSC_PARA_EVENT` 5/5、`AllProcessInfo` 114/114），`MSC_PARA_EVENT` 内层 16B `RawData` 6/6 一致；仅 4095/4096/4097B 边界与 `ESC_PARA_EVENT` 配对留 §6；
> - ~~§6 V-6 定向单播隔离路线评估~~ → **已关闭**：源码核实 `PUBSUB_MSG_ATTR_SUBER_ID` 走 `PUBSUB_ProduceDataSync` 且目标不匹配时静默回退 0 长度槽（无错误反馈），否决作为共享环境注入首选方案；
> - ~~§6 V-1（单 PID 真实秒级分布、Top 4 心跳与全系统 1s 峰值）~~ → **已关闭定案**：第二轮 DOTR 结构化重解析（`resyncs=0`）补齐单 PID 分布、Top 4 音量 topic 与 1s 峰值 `3,132/s`，彻底消解「每族 12 实例」矛盾，锁死 D2 双侧降采样与 `5s`/`25s` 阈值；
> - ~~§6 V-6 & O-2（共享环境多订阅者广播核查与重放隔离）~~ → **已关闭定案**：PID 级精确清单确认 `MSC` 4 进程、`ESC` 7 进程、`WAC` 1 进程，否决定向单播；且架构前提已明确平台**重放环境全部为独立独占环境，不面向共享环境开放事件注入**，保留 ADR-44 租约与策略护栏；
> - ~~§6 V-2（非 root 最小能力集实测与真实 Agent 五出口清理）~~ → **已关闭通过（2026-12-23）**：A 组（`CAP_BPF`、`CAP_PERFMON`、`CAP_SYS_PTRACE`、`CAP_NET_ADMIN`）无需 `CAP_SYS_RESOURCE` 即通过 `rlimit.RemoveMemlock()`；`ARMED` FD=0、`CAPTURING` 匿名 `perf_event` FD=15 与 links=15 精确一致、`uprobe_events` 零新增；五出口（正常停录/超限/`/purge`/失联看门狗/`SIGTERM`）全部归零；
> - ~~§6 V-3（真实 Agent 多挂点回滚、`RemovePID` 双删、新建线程与洪峰六层对账）~~ → **已关闭通过（2026-12-23）**：同 PID 双挂、`auto_publisher_heal` 仅 P-1、`RemovePID` 双删、新建线程 12/12 落库、P-2 符号缺失与运行时 ABI 异常降级保 P-1 均真机通过（`AllowP2Degrade=false` 回滚由单测覆盖）；20 万实验组与 40 万增强压力组六层精确闭合且 DB 精确相等，核心 RPC/0x09 零被挤丢；
> - ~~§6 V-4（4095/4096/4097B 截断边界与 `ESC_PARA_EVENT` 双端配对）~~ → **已关闭通过（2026-12-23）**：6 组 `4095/4096/4097B × ext=0/20B` 边界全过（`4096B+20B=4116B` 为 `truncated=false`），`ESC_PARA_EVENT` P-1/P-2 36B `DataWithTrace` 与 16B `RawData` 逐字节一致、内层 trace 三元组一致且 `spanId` 高 32bit 为 0。

> **当前无未闭环架构待决项（`O-1`、`O-2` 均已关闭）与 §6 隔离真机剩余门禁（`V-2`/`V-3`/`V-4` 已全部 PASS 清零）**；仅 M46-C1b 按 §4.1 保留独立准入评审。

---

## 6. 隔离真机核实清单（仅保留待补核剩余项，现网只读项已全部清零）

> **两轮核实收口说明**：2026-12-22 两轮实测（首轮报告 + 第二轮 DOTR 二进制结构化重解析）叠加「重放环境全部独立」架构定案，已**全部闭环并删除 `V-1`、`V-5`、`V-6`**，并复核探针 worktree `go.mod` 确认所用 `cilium/ebpf` 确为 **`v0.22.0`**。本章**仅保留隔离真机与 M46-A 联调 / C1a 准入的 3 项剩余验证（`V-2`、`V-3`、`V-4`）**，不再有现网只读补采任务。
>
> **执行安全红线**：
> 1. 本章全部任务**仅限独立隔离测试环境执行**，执行完毕后必须确认无残留 uprobe、无新增 tracefs 条目、无测试脏数据。
> 2. 回填材料涉及宿主机 IP、路径、租户名或完整业务明文载荷时请先脱敏，保留长度、摘要、时间戳与十六进制头字段。
> 3. **证据留档提示**：两轮脱敏证据包（`46-adr46-s6-verify-evidence-20261222/`）可按需同步归档。

### V-2（P0｜隔离真机｜剩余项）非 root 最小能力集实测与真实 Agent 五出口清理

- **关联决策**：D6、`RLIMIT_MEMLOCK` 兼容与非 root 部署基线
- **剩余缺口**：首轮仅测了 `sudo` 全量特权（`CapEff: 000001ffffffffff`）与完全无特权；`cilium/ebpf` 在缺 `CAP_BPF` 返回 `EPERM` 时也会统一打印 `(MEMLOCK may be too low)`，需甄别 6.4 内核上是否真的额外依赖 `CAP_SYS_RESOURCE` / 调高 `RLIMIT_MEMLOCK`。此外，`/purge` 与失联 5 分钟定时器属产品 Agent 状态机，尚未验证。
- **操作要点**：
  1. **非 root 最小能力集（隔离真机可先补测）**：在目标内核上以**非 root + `CAP_BPF,CAP_PERFMON,CAP_SYS_PTRACE`**（另组可选叠加 `CAP_NET_ADMIN`）实测 BPF 加载，明确是否必须额外授予 `CAP_SYS_RESOURCE` / 调用 `rlimit.RemoveMemlock()`；同时**顺手清理隔离机 `uprobe_events` 上遗留的 5 条旧 `perf probe`**；
  2. **真实 Agent 五出口（M46-A 联调门禁）**：补充验证「取消 / `/purge` / 主控失联 5 分钟定时器」清理后 `uprobe_events` 零新增且匿名 `perf_event` FD 归零（禁用 PMU 路径拒绝挂点不回退 tracefs 若无专用机则由代码评审 + 单测桩兜底）。
- **准出标准**：明确非 root 最小 Capabilities 清单并验证真实 Agent 五出口清理残留为 0。

### V-3（P0｜隔离真机真实 Agent｜M46-A 正式上线前门禁）合成洪峰背压隔离、六层计数对账与停录排空

- **关联决策**：D1（`(pid, hook)` 多挂点）、D2（内核/Agent/主控隔离与停录排空）
- **剩余缺口**：*不阻断 M46-A 开发启动，但阻断 M46-A 正式上线开放*；首轮仅完成等效探针双挂与多线程 ABI 验证，产品 Agent 本体链路均未覆盖。
- **操作要点**：
  1. 通过真实 Agent 验证：同 PID 双挂下**第二挂点失败回滚**、**`RemovePID` 双删**后其他进程不受影响、运行期**新建工作线程**自动捕获；
  2. 构造固定输入对照实验（**关闭盲录基线 vs 开启盲录**）：叠加高频心跳突发 + `29/s` 已绑定契约事件 + 慢 DB 写延迟 + 停录积压；
  3. 逐层对账六层计数：**采样前命中数、主动抑制数、内核 ringbuf 丢弃数、Agent 缓冲丢弃数、主控异步队列丢弃数、实际落库数**，以及核心 RPC 帧数与 `0x09` 契约帧数。
- **准出标准**：新建线程正常捕获；开启盲录后核心 RPC 与 `0x09` 契约帧数与基线一致（零被挤丢）；停录按「停生产 → 排空双队列 → 发 `0x07`」顺序执行且超时丢弃计数准确。

### V-4（P1｜隔离真机｜剩余项）4095/4096/4097B 截断边界与 `ESC_PARA_EVENT` 双端配对

- **关联决策**：§1.3 #4、D1.5（内核先剥头再按 4096B 截断）
- **剩余缺口**：首轮已闭环主体同构（119/119），但未测最易暴露位掩码缺陷的精确边界组合与 `ext=0` 大包（且首轮探针为先截原包再用户态剥头，与产品「内核先剥头再截断」相反），另缺 `ESC_PARA_EVENT` 双端配对样本。
- **操作要点**：
  1. **截断边界（M46-A 联调补测）**：构造并实测剥头后 `4095B` / `4096B` / `4097B` × `usExternHeadLen = 0 / 20B` 共 6 组用例，重点验证 **`4096B + 20B ext = 4116B` 必须 `truncated=false` 且完整保留 `4096B`**；
  2. **`ESC_PARA_EVENT` 配对（M46-C1a 准入前）**：在隔离环境补充 ESNC 触发源，抓取同消息 P-1 与剥头后 P-2 的 `DataWithTrace` / `RawData` SHA-256 配对；若需完整闭环 `SWP_EH_EVENT` 亦可顺带补采其 P-1 侧样本。
- **准出标准**：6 组边界全部无越界、无脏内存、无误标；`ESC_PARA_EVENT` 双端摘要逐字节一致。

### 剩余核实项汇总表

| 编号 | 优先级 | 核实项（仅剩余缺口） | 阻塞阶段 | 实测结果摘要 | 证据 / 日志路径（脱敏） | 结论 | 核实人 / 日期 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `V-2` | P0 | 非 root 最小能力集实测、清旧 `perf probe` 与真实 Agent 五出口清理 | M46-A 正式上线门禁 | 已清理 5 条历史 `perf probe`；A 组非 root（`cap_bpf,cap_perfmon,cap_sys_ptrace,cap_net_admin=ep`，无 `cap_sys_resource`，`ulimit -l=8192KB`）直接通过 `rlimit.RemoveMemlock()`；`ARMED` FD=0、`CAPTURING` 匿名 `perf_event` FD=15 == `bpftool perf list` 15 links、`uprobe_events` 零新增；五出口（正常停录 / `max_duration_sec` 超限 / `/purge` / 失联看门狗 t+294s 真实触发 t+315s 归零 / `SIGTERM`）全部 FD=0、零孤儿、零 tracefs（观察项：非 root 缺 tracefs 读权限致 `sched_process_exec` 降级为 2s 巡检，仅不影响 Pub/Sub 与 DRT 匿名 uprobe；**勘误：TCP 入站 `TCP-In` 依赖 syscall tracepoint，tracefs 不可读会导致 TCP 录制 fail-fast 返回 HTTP 503 `INGRESS_UNAVAILABLE`；生产 Agent 启动默认开启 `--require-caps=true` 强制校验完整权限含 `tracefs` 可读，推荐 `sudo` 运行**） | 隔离真机脱敏证据包 `#01–#13`（2026-12-23） | `PASS` | 现网验证同事 / 2026-12-23 |
| `V-3` | P0 | 真实 Agent 第二挂点回滚、`RemovePID` 双删、新建线程与洪峰六层对账 | M46-A 正式上线门禁 | 同 PID 双挂 PUB+DELIVER 闭环；`auto_publisher_heal` 仅挂 P-1（`mode_flags=1`、零 `0x0A`）；`RemovePID` 双删且后续零入库；`CAPTURING` 期新建工作线程 12/12 落库；P-2 符号缺失与运行时非法 `usExternHeadLen=600` 均降级保 P-1（`AllowP2Degrade=false` 回滚分支生产写死 `true`，由 `TestADR46_MultiHookAttachRollbackDegradeAndRemovePID` 兜底）；洪峰实验组 `200149=180010+0+0+15867+4272` 与增强压力组 `400155=104+251261+105255+15017+28518` 六层精确闭合且 DB 精确相等，三层溢出下核心 `RPC=24` / `0x09=15` 与关闭盲录基线一致，`obs_tdrop=0` | 隔离真机脱敏证据包 `#16–#22`（2026-12-23） | `PASS` | 现网验证同事 / 2026-12-23 |
| `V-4` | P1 | 内核先剥头 `4095/4096/4097B` 边界（M46-A）与 `ESC` 双端配对（C1a） | M46-A 联调 / M46-C1a 准入 | 6 组 `4095/4096/4097B × ext=0/20B` 边界全过，`4096B+20B=4116B` 判定 `truncated=false`（未误截为 `4076B`），并明确 `OK` 行 `orig_len` 记 `DataWithTrace` 净长度、`payload_bytes` 存内层 `RawData`（4077/4078B），截断行 `DECODE_FAILED` 存前 `4096B` 且无脏内存；`ESC_PARA_EVENT` 双端 P-1/P-2 36B `DataWithTrace`（SHA-256 `dd44ee71…c7bf22`）与内层 16B `SCActionResultAvailableMsg`（SHA-256 `7e809475…836ae`）逐字节一致，`actionId` 位于 `offset=8`，内层 trace 三元组一致且 `spanId` 高 32bit 恒为 0 | 隔离真机脱敏证据包 `#14–#15/#23–#24`（2026-12-23） | `PASS` | 现网验证同事 / 2026-12-23 |

---

## 附录 A：现网活体实证与 ABI 速查（脱敏归档）

> 数据来源：`<隔离验证环境>`（`perf probe` 活体挂点无符号 `libdophipubsub.so`，4 轮采样后已全部卸载）与 `<现网全系统环境>`（全程只读 DOTR 日志解析）。宿主机 IP 与个人路径均已脱敏。

### A.1 PUB / SUB 双结构 ABI 偏移对照（严禁混用）

| 结构体 | 源码出处 | 关键偏移与活体验证结果 |
| --- | --- | --- |
| `DOPHI_PUB_TOPIC_S`（P-1 `%rdi`） | `pubsub_client.ph:296-300` | `+0` 链表节点（16B）、`+16` `acPubTopicName[64]`、`+80` `pstPublisher*`（8B）、**`+88` `ullTopicID`** |
| `DOPHI_SUB_TOPIC_S`（P-2 `%rdi`） | `pubsub_client.ph:337-370` | `+0` 链表节点（16B）、`+16` `acSubTopicName[64]`、**`+80` `ucTopicNameLen`**（活体 `0xc`/`0xe`）、`+88` `ullConsumeSeq`（活体恒 `0`）、**`+96` `ullTopicID`**（活体 `0x10022`/`0x1014e`/`0x10189`/`0x101ae`） |
| `PUBSUB_CONSUME_MSG_S`（P-2 `%rsi`，16B） | `pubsub_trans_cache.ph:57-62` | `+0` `ppucMsg`（`VOS_UINT8**` **双重指针**）、`+8` `uiMsgLen`（`uint32`，活体 `AllProcessInfo`=3166/5932、`SWP_EH_EVENT`=212/247、`WAC`=44/38）、`+12` `usExternHeadLen`（`uint16`，常规 `20`，`MSC_PARA_EVENT` 实测 `0`）、`+14` `usReserved` |
| `PUBSUB_DOTR_TRACE_KEY_S`（extern head 前 16B） | `pubsub_base.h:260-264` | `ullPubsubTraceID`（8B）+ `uiPubsubSpanID`（4B）+ `uiPubsubFatherSpanID`（4B）；`usExternHeadLen=20` 时后接 4B 尾头；**同属 dotr 体系但数值不等（V-5 已证为发送传输层独立上下文），仅用于剥离偏移，严禁用于跨侧关联** |
| `PUBSUB_SUBER_CONSUME_TIME_STAMP_S`（P-2 `%rcx`，48B） | `pubsub_trans_cache.ph:29-36` | 6 个 `uint64`（入队/开始/结束/epoll 唤醒×2/处理线程唤醒），首期不采集 |

### A.2 P-1 与 P-2 逐字节同构实证与 V-5 反例归档

**`<隔离真机 A>` 全载荷 SHA-256 对账**（`libdophipubsub.so` SHA-256 `c375f8bd0cb0a9c50b7480f5219f03ef529c2bc716955042490216a8e028be17`，119.1s 采样 683 事件，`abi_bad=0`，总对账 **119/119 配对逐字节一致**）：

- **`MSC_PARA_EVENT`**（16B `SCActionResultAvailableMsg`，5 组配对全部一致，内层 `RawData` 6/6 一致）：
  - P-1：`uiMsgLen=36, ext=0`，前 16B `0a10000000000000000075430f000000`，`DataWithTrace` SHA-256 `4feff31600e356d6…`
  - P-2：`uiMsgLen=56, ext=20`，剥离 20B extern head 后 `dwt=36`，SHA-256 `4feff31600e356d6…` **逐字节一致**；内层 trace 三元组两侧一致（如 `traceId=0x7f1f8cd13f88, spanId=0x8cd14070, fatherSpanId=0x7f1f`）。
  - *注：早前 `<隔离验证环境>` 另一构建曾实测 `mlen=32, ext=0`，证实 `usExternHeadLen` 随构建/路径差异既可为 `0` 也可为 `20`。*
- **`AllProcessInfo`**（114 组配对全部一致）：
  - 非截断 `3,146B`：P-1 `msg_len=3146, ext=0` ↔ P-2 `3166, ext=20`，剥头后 SHA-256 与内层 `RawData` SHA-256 均一致（如 `22b1f35bd4bc0cd4…` / `8c976828f5f403ca…`）；
  - 截断 `5,912B`：P-2 `5,932B`（含 20B ext）截前 4096B，剥头后前 `4,076B` 与 P-1 前 `4,076B` 一致（`truncated=true`）。
- **`SWP_EH_EVENT`**：早前 `<隔离验证环境>`（Δ252µs）已验证 `P-1 plen=192` vs `P-2 mlen=212, ext=20` 前 12B 一致；`<隔离真机 A>` 采得 P-2 侧 26 样本非截断（`dwt=192`）。
- 全部所列活体样本满足 `plen == uiMsgLen - usExternHeadLen`（`36=56-20`、`3146=3166-20`、`5912=5932-20`、`192=212-20`、`24=44-20`、`18=38-20`、`32=32-0`）。

**V-5 关键反例（同一条 `MSC_PARA_EVENT` 投递中 extern head vs 内层 `DataWithTrace` 数值不等）**：

| 字段 | extern head（P-2 前 16B） | 内层 `DataWithTrace`（两侧一致） |
| --- | --- | --- |
| `traceId` | `0xb3bfdc0800001000` | `0x7f1f8cd13be8` |
| `spanId` | `0xad1a0ae5`（u32） | `0x8cd13cd0`（u64，高 32 bit 恒 0） |
| `fatherSpanId` | `0x8b7d0000`（u32） | `0x7f1f` |

> 5 组配对样本均呈同模式（extern trace 低 32 位恒 `0x00001000`、extern span 同族递增），证明两者分别为传输层发送上下文与消息信封自身 trace；121/121 样本内层 `spanId` 高 32 bit 恒 0（max `0x8fd44e10`）。

### A.3 载荷长度分布与扇出均摊比统计（`<现网全系统环境>`）

**载荷长度分布（DOTR 分片 11，~34 分钟只读统计）**：

| 方向 | 样本数 | P50 | P95 | P99 | Max | >4096B 占比 |
| --- | --- | --- | --- | --- | --- | --- |
| PUB | 4,593 | 299B | 11,627B | 11,627B | 11,627B | 385 条（8.4%） |
| SUB | 29,011 | 746B | 2,808B | 10,513B | 10,513B | 1,152 条（4.0%） |

在该 34 分钟分片内，超 4096B 仅观测到 `ProcessInfo`（10,513B）与 `GVVACGP_DEVICES_DATAS`（11,627B）两个非契约大包；常见业务 topic 均 ≤ 3.7KB（如 `MHSX_CARRIER_WAFERS_UPDATE` 3,706B、`TCUCWCP_DEVICES_DATA` 2,010B、`SWP_EH_EVENT` ≤ 314B、`*_STATUS_CHANGED` 24～54B）。注意同名 topic 载荷长度随部署变化（如 `AllProcessInfo` 在 `<隔离验证环境>` 为 3,146/5,912B，在 `<现网全系统环境>` 为 2,808B）。

**典型 topic 单 PID 结构化实测与精确扇出比（2026-12-22 第二轮 DOTR 二进制结构化解析，`resyncs=0`、`end_gap=0`）**：

| topic | 方向 / 订阅 PID 数 | 每进程对象数 | 单 PID 秒级速率（P50 / P95 / P99 / Max） | 精确扇出比（SUB/PUB） | 主要进程 |
| --- | --- | --- | --- | --- | --- |
| `AllProcessInfo` | **9**（主要订阅进程） | ~12（`Subscriber-N`） | SUB 恒定 `12 / 12 / 12 / 15`；PUB max `1` | **109.0** | FLL/ICSEL/ECS/WAL/RAIPL/ISSIL/ENVSL/MCS/SLCM |
| `ProcessInfo` | **2**（GUI + LQS） | GUI 8 / LQS 1 | GUI 恒定 `8/s`；LQS `1/s` | **9.0** | GUI、LQS（SLCM 发布） |
| `SWP_EH_EVENT` | PUB 1 / SUB **20** | 1（`event0_1_*`） | PUB/SUB 均为 `9 / 56–58 / 96 / 136` | **20** | EHSF（PUB）→ 20 业务进程（SUB） |
| `MSC_PARA_EVENT` | **4**（有状态业务 PID） | 1 | `11 / 17 / 19 / 21` | **4.00** | CSDRL、WPL、WAL、FLL |
| `ESC_PARA_EVENT` | **7**（有状态业务 PID） | 1 | `1 / 7 / 10 / 14–17` | **7.00** | RPL、CSDRL、WPL、ICSEL、ICIPL、ISSIL、RAIPL |
| `WAC_STATUS_TOPIC_CHANGED` | **1** | 1 | `3 / 5 / 7 / 7` | **1.00** | MCS（WAL 发布） |

**第二轮结构化解析新发现摘要**：
1. **对象 churn 实证**：`ECS_TOPIC_EXPO_FIELD_STATUS_CHANGED` 单 PID（ECSEXC）1,746 次发布每次新建 `Publisher-N` 对象（1,746 个不同名），验证 D2 按 `(pid, side, topic)` 建键不受对象 churn 影响；
2. **多节点部署特征**：存在 ~10 个设备数据 topic 在本机发布各 ~10,131 次却零本地订阅（消费者在远端或无消费），同时存在 `WSSSD_R_STATUS_CHANGED` 等本机仅 SUB、PUB 在远端节点的 topic；
3. **Broker 侧记录体量**：12h+ 窗口 `BROKER_RECV` 393,939 条、`BROKER_FWD` 6,344,379 条（每转发一条记录且 ext1 无 topic/对象名），进一步印证 R-3 不挂 Broker；
4. **DOTR 解析口径提示**：同文件混记 PUBSUB（`ucTraceType==3`）与 RPC（`ucTraceType==2`），结构化解析须按 `ucTraceType==3` 过滤；`DOTR_TRACE_DATA_S` 的 `u64@+48` 单位未证实，时间间隔一律以 `acTimeString` 为准。

### A.4 M46-B 现网目录预演、Proto 池缺口清单与实测观察项（2026-12-24，脱敏）

基于脱敏产品域（553 个激活 Proto Schema / 1,644 个 `.proto`）与 838 条 `EventCatalogManifest v1.0` 清单（从 850 个去重 topic 剔除 12 个非 `swp::pubsub` 条目：含未用常量、进程内队列与仅测试条目）执行 `dry_run` 预演与端到端解码抽检：

1. **已实证的核心解码映射**：
   - **`C_STRUCT`（4 条）**：`SCActionResultAvailableMsg`（16B，`MSC_PARA_EVENT` / `ESC_PARA_EVENT`：`HGXY_ERR_CODE` 8B LE + `actionId` 4B LE @8 + `isCancelled` 4B LE @12，已逐字节核对 `0x000F4277 = 1000055`）与 `SCQueueSpaceAvailableMsg`（8B ×2）；
   - **`PROTOBUF` 实证抽检**：`WAC_STATUS_TOPIC_CHANGED`（`WACStatusChangedMsg`）、`WASSD_STATUS_TOPIC_CHANGED`（`WASSDStatusChangedMsg`）、`AllProcessInfo`（`ProcessInfoList`，`sw/slcm/ControllerLifecycleMsg.proto`，含 103 条存量历史观测回溯实时解码 OK）。
2. **Proto 池覆盖面缺口清单（供后续按需纳管拉升覆盖率）**：
   - **未入池域 `.proto`（7 条）**：`me/mcs` 域 `MeasureSeqCtrlAMsg`（4 条 `MSC/ESC_STATUS_*`）、`3M/mic` 域 `LiveDefectDetectionServiceMsgA.proto`、`ems_facility` 域 `ErrorCodeReportMsg.proto`、`icc` 域 `ICCPreparationShutdownMsgA.proto`；
   - **源码树外短名（4 条）**：`LPCStatusTransferMsg`、`ShsStatusUpdateMsg`、`MhsxCarrierStateUpdateMsg`、`DefaultReticleLoadedMsg`；
   - **静态扫描误标为 Protobuf 的 C++ 裸结构体（2 条，清单侧应归为 `C_STRUCT`/`RAW_BYTES`）**：`SCPHFSaraEventMsg`、`Subsystem2SSInfoMsg`。
3. **现网非 Pub/Sub 附带观察项备忘**：
   - 同租户下 `SC-M` 与 `SC-E` 共享相同 `comm/uid`，在 CROS RPC 侧 `target_comms_map` 存在键冲突告警（按 PID 索引的 Pub/Sub P-1/P-2 不受影响，留作 RPC 进程识别后续跟踪项）。

---

## 附录 B：现网代码扫描导出格式规范（`EventCatalogManifest v1.0`）

> 供现网与开发同事在现有三仓 topic 扫描脚本基础上扩展使用，导出轻量 JSON 清单直接导入平台（见 D7）。**无需生成新的 `.proto` 文件**，直接引用现有仓内 Protobuf Message 名称。

### B.1 顶层与单条事件字段表

**顶层对象**：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `schema_version` | `string` | 是 | 固定 `"1.0"` |
| `product_code` | `string` | 否 | 产品标识，导入时以当前选中产品上下文为准 |
| `generated_at` | `string` | 否 | 生成时间（ISO 8601） |
| `manifest_sha256` | `string` | 否 | 清单指纹（SHA-256 hex）；若请求携带，规范化口径为**排除自身 `manifest_sha256` 字段、对象键按字典序排序、保留数组顺序、无多余空白的 UTF-8 JSON** 计算 SHA-256。服务端入库时重新计算并写入审计日志与 `contract_event_catalogs.manifest_sha256`，`dry_run` 与正式写入须校验同一 `(product_id, version_id, descriptor_fingerprint)` |
| `source_repos` | `string[]` | 否 | 扫描来源仓库列表 |
| `events` | `EventCatalogItem[]` | 是 | 事件目录条目数组 |

**`EventCatalogItem` 字段**：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `topic` | `string` | 非动态时必填 | 精确 topic 名，严格 `≤ 63B`，不含 NUL；**与 `topic_pattern` 互斥**（`is_dynamic=false` 必填，`is_dynamic=true` 必须省略或留空） |
| `is_dynamic` | `boolean` | 否 | 默认 `false`；运行期拼接 topic 置 `true` |
| `topic_pattern` | `string` | 动态时必填 | 动态 topic 模式（如 `"DEVICE_STATUS_{id}"`），**与 `topic` 互斥**，仅作参考模板，按条件唯一索引去重，不进精确白名单 |
| `payload_format` | `string` | 是 | 枚举：`"PROTOBUF"` \| `"C_STRUCT"` \| `"RAW_BYTES"` |
| `payload_type` | `string` | `PROTOBUF`/`C_STRUCT` 必填 | Protobuf Message 全名（如 `"wa.wal.WACStatusChangedMsg"`；若脚本暂只能提取 C++ 短类名，可先填短名并由 `dry_run` 预演辅助消歧）或 C 结构体名 |
| `proto_file` | `string` | 否 | 可选 `.proto` 相对路径，用于同名 Message 消歧 |
| `struct_size` | `number` | 有 `struct_layout` 时必填 | 结构体固定总字节数；用于校验 `offset + field_size <= struct_size` 静态越界（缺省拒绝通过） |
| `struct_layout` | `StructField[]` | `C_STRUCT` 必填 | 字段偏移定义数组（见下表） |
| `publishers` | `string[]` | 否 | 发布方进程/模块名线索（仅用于辅助自动关联，导入时不覆盖人工锁定） |
| `subscribers` | `string[]` | 否 | 订阅方进程/模块名线索 |
| `stateful` | `boolean` | 否 | 默认 `false`；是否属于需前置 RPC 闭环的 A 类有状态事件（导入时仅写入 `stateful_hint` 提示位，绝不开启 `inject_enabled`） |
| `correlation_field` | `string` | 否 | A 类事件的关联字段：`C_STRUCT` 须对应 `struct_layout` 中 `is_correlation: true` 的偏移锚点；`PROTOBUF` 为解码后 JSON 的字段路径（如 `"actionId"` 或 `"meta.actionId"`）；普通事件留空 |
| `description` | `string` | 否 | 事件用途简述 |
| `source_refs` | `string[]` | 否 | 代码出处定位列表（`repo-rel-path:line`） |

**`StructField` 字段（仅 `C_STRUCT` 使用）**：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | `string` | 是 | 字段名 |
| `type` | `string` | 是 | 枚举：`"uint8"` \| `"int8"` \| `"uint16_le"` \| `"int16_le"` \| `"uint32_le"` \| `"int32_le"` \| `"uint64_le"` \| `"int64_le"` \| `"uint16_be"` \| `"int16_be"` \| `"uint32_be"` \| `"int32_be"` \| `"uint64_be"` \| `"int64_be"` \| `"float32_le"` \| `"float64_le"` \| `"bytes"` \| `"string"` |
| `offset` | `number` | 是 | 起始字节偏移（`>= 0`） |
| `size` | `number` | `bytes`/`string` 必填 | 字节长度；定长数值类型可省略。`string` 编码语义固定为 **`NUL` 终止的定长 `char[size]` 数组**（遇首个 `\0` 截断，无 `\0` 时截断至 `size` 字节，按 UTF-8/ASCII 展示） |
| `is_correlation` | `boolean` | 否 | 默认 `false`；标识该字段是否为因果关联键 |

### B.2 参考样例 JSON

```json
{
  "schema_version": "1.0",
  "product_code": "example-product",
  "generated_at": "2026-12-22T10:30:00+08:00",
  "source_repos": ["swp", "wa", "sc"],
  "events": [
    {
      "topic": "WAC_STATUS_TOPIC_CHANGED",
      "payload_format": "PROTOBUF",
      "payload_type": "wa.wal.WACStatusChangedMsg",
      "proto_file": "wa/wal/proto/wac_status.proto",
      "publishers": ["wal"],
      "subscribers": ["..."],
      "stateful": false,
      "description": "WAC 状态变更通知（B 类无前置通知）",
      "source_refs": ["wal/src/support/stateManager/WALStateManager.cpp:94"]
    },
    {
      "topic": "MSC_PARA_EVENT",
      "payload_format": "C_STRUCT",
      "payload_type": "SCActionResultAvailableMsg",
      "struct_size": 16,
      "struct_layout": [
        { "name": "errorCode", "type": "uint64_le", "offset": 0 },
        { "name": "actionId", "type": "int32_le", "offset": 8, "is_correlation": true },
        { "name": "isCancelled", "type": "int32_le", "offset": 12 }
      ],
      "publishers": ["sc"],
      "subscribers": ["wal"],
      "stateful": true,
      "correlation_field": "actionId",
      "description": "测量端 SC 异步动作结果就绪事件（A 类因果闭环）",
      "source_refs": ["sc/ActionService.cpp:274"]
    },
    {
      "is_dynamic": true,
      "topic_pattern": "UNIT_STATUS_{unitId}",
      "payload_format": "PROTOBUF",
      "payload_type": "UnitStatusMsg",
      "publishers": ["unit_ctrl"],
      "description": "运行期拼接 topic 参考模板（不进入精确白名单）"
    },
    {
      "topic": "LEGACY_CUSTOM_BIN_EVENT",
      "payload_format": "RAW_BYTES",
      "publishers": ["legacy_proc"],
      "description": "暂未整理结构体的事件，先按原始字节观测"
    }
  ]
}
```

### B.3 现网扫描脚本提取提示

1. **同时提取类型与位置**：在现有扫描 `Publisher::Publish` / `Subscriber::Subscribe` 的正则/AST 逻辑中，同步提取载荷参数的 C++ 类型名（如 `WACStatusChangedMsg msg;`、`SCActionResultAvailableMsg`）与所在源码文件路径及行号；
2. **短类名兼容**：若 C++ 代码难以直接解析 `.proto` `package` 前缀，脚本可先填短类名（如 `UnitStatusMsg`），导入预演（`dry_run=true`）会在产品版本 Proto 编译池中自动尝试匹配并标出 `MATCHED` 或 `AMBIGUOUS` 候选列表；
3. **仅作解码与线索，严禁绕过注入审批**：导入脚本产出的清单默认一律以 `decode_enabled=true, inject_enabled=false` 落库，无需在扫描阶段判断重放安全性。
