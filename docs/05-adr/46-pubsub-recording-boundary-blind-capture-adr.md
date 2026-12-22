# ADR-46　Pub/Sub 录制边界盲录、噪音自适应抑制与观测-契约分层

- **决策状态**：`Proposed`（已完成代码基线复核与现网活体实证，待 O-1 共享观测权限口径拍板后进入 M46-A 实施）
- **文档版本**：v2.2.0（在 v2.1.0 基础上定案独立事件目录表 `contract_event_catalogs`、补齐 `DecodeEventPayload` 注册表查找规则、显式化 `inject_enabled × stateful` 组合门禁、`PROTOBUF` 关联键路径变异与 Agent 零 `dynamicpb` 约束，并细化附录 B 规格）
- **决策日期**：2026-12-22
- **适用范围**：事件通道录制（eBPF/uprobe 捕获面与观测层）、事件契约目录与载荷解码、录制抽屉候选项生成、重放注入边界与多侧去重；涉及 `pkg/ebpf/`、`pkg/transport/`、`pkg/agentproto/`、`internal/agent/server/`、`internal/server/{recorder,callgraph,diff,decoder}/`、`models/`、`handlers/`、`frontend/src/`
- **演进关系**：接续并修订 [ADR-43](./43-pubsub-subscriber-aware-capture-and-replay-guard-adr.md) §3 D4（投递侧捕获从「暂不立项」转为本 ADR 立项）；扩展 [ADR-42](./42-pubsub-event-capture-and-injection-for-replay-adr.md) M1（发布侧白名单探针 → 录制边界 PUB/SUB 双入口盲录 + 契约层白名单注入不变）；对齐 [ADR-44](./44-intranet-access-policy-adr.md)（共享环境注入策略与 UID 锚定）、[ADR-45](./45-user-friendly-identifier-display-policy-adr.md)（编号展示策略）、[ADR-25](./25-noise-service-filtering-and-traffic-denoising-adr.md)（降噪摘要持久化）、[ADR-33](./33-rpc-record-and-call-chain-terminology-unification-adr.md)（受控术语）、[ADR-36](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md)（多产品隔离）、[ADR-21](./21-csg-aware-agent-service-discovery-and-replay-mock-adr.md) D1（纯 Go 零外部子进程）、[ADR-22](./22-pluggable-transport-driver-and-mesh-capture-adr.md) / [ADR-23](./23-dophi-mesh-uprobe-bypass-capture-adr.md)（探针卫生与传输边界）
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

| 维度 | 实测数值 / 证据 |
| --- | --- |
| 全系统消息量 | PUB 145,437 + SUB 投递 804,074 ≈ 949,511 次/活跃日（≈25 PUB/s + 135 SUB/s 含扇出） |
| 活跃 topic 分布 | **140 个活跃 topic**（75 个不在静态清单内）；`AllProcessInfo` 心跳单 topic 占 70%（6,100 次发布 × ~109 订阅者扇出）；Top 4 心跳/健康类占 85%；其余 136 个 topic 多为每分钟个位数 |
| 被录制进程视角 | 常规业务进程 SUB 消费为个位数～二十次/秒；10 分钟录制数百～数千事件，挂消费收敛点后记录量 = 被录制进程实际消费量，不存在全系统扇出膨胀 |
| 载荷长度分布（DOTR 分片 11，~34 分钟） | PUB（n=4,593）：P50=299B、P95=11,627B、P99=11,627B、Max=11,627B，**>4096B 占 8.4%**；SUB（n=29,011）：P50=746B、P95=2,808B、P99=10,513B、Max=10,513B，**>4096B 占 4.0%** |
| 超 4096B topic | 仅 **2 个**：`ProcessInfo`（10,513B，PUB+SUB）与 `GVVACGP_DEVICES_DATAS`（11,627B，仅 PUB）；其余业务 topic 均 ≤ 3.7KB（详细分布见附录 A.3） |

### 1.3 ADR-43 D4 五项立项前置条件核实结果

| # | D4 前置要求 | 核实依据（源码 + `<隔离验证环境>` 活体 `perf probe`） | 结论 |
| --- | --- | --- | --- |
| 1 | 无调试符号环境的符号可得性 | 部署版 `libdophipubsub.so` 动态符号表导出 `pubsubSubscribePassiveProc`（`T`）；不同部署副本文件偏移不同（`0x11b30` vs `0x11690`），须经运行期 `debug/elf` 动态解析（[pubsub_symbols.go](../../pkg/transport/pubsub_symbols.go)） | ✅ 已证实 |
| 2 | 防内联 / 每消息必经性 | 被动消费三路径（直通 `pubsub_trans_cache_inner.c:703`、异步 `pubsub_trans_cache_utils.c:962`、调度框架 `pubsub_trans_cache_sch.c:290`）**单点收敛于 `pubsubSubscribePassiveProc`**（`pubsub_trans_cache_utils.c:883`）；DOTR trace 打点同函数（`:904-924`），单日 949,511 条计数自洽 | ✅ 已证实 |
| 3 | 结构体偏移稳定性与纠偏 | 原提案误将 PUB 偏移套用于 SUB；实证 `DOPHI_SUB_TOPIC_S` 为 **`+16` `acSubTopicName[64]`、`+80` `ucTopicNameLen`、`+88` `ullConsumeSeq`（恒 0）、`+96` `ullTopicID`**（活体逐项验证）；`PUBSUB_CONSUME_MSG_S` 为 **`+0` `ppucMsg`（双重指针）、`+8` `uiMsgLen`、`+12` `usExternHeadLen`**（见附录 A.1） | ✅ 已纠偏并活体验证 |
| 4 | 完整单条 `DataWithTrace` 同构证据 | `<隔离验证环境>` 同消息 P-1 / P-2 双端活体捕获证实：剥离 `usExternHeadLen` 后字节流与 P-1 采到的 SWP `DataWithTrace` **逐字节同构**（`SWP_EH_EVENT` Δ252µs、`AllProcessInfo` Δ194µs）；且 `MSC_PARA_EVENT` 实测 `usExternHeadLen == 0`；extern head 16B `PUBSUB_DOTR_TRACE_KEY_S` 与 `DataWithTrace` trace 字段同源（见附录 A.2） | ✅ 已证实 |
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

### D1　录制边界双入口盲录（P-1 + P-2）与首期裁剪

录制会话（`RecordingSession`）内，仅对被录制进程（`SHARED`/`PRIVATE` 所有权校验与单机排他租约不变，越权 `403`、争抢 `409`）挂载以下两个入口 `uprobe`，无采集前 topic 白名单拦截：

| 探针点 | 符号 | 覆盖范围 | 句柄/参数读取 |
| --- | --- | --- | --- |
| **P-1 发布入口** | `PUBSUB_ProduceDataOneWay` | 进程主动 `PUB` | `DOPHI_PUB_TOPIC_S`：`+16` `acPubTopicName[64]`、`+88` `ullTopicID`；`rsi` 为 `DataWithTrace` 字节流，`edx` 为长度 |
| **P-2 被动消费收敛点** | `pubsubSubscribePassiveProc` | 全部被动 `SUB` 消费（直通/异步/调度框架三路径） | `%rdi`=`DOPHI_SUB_TOPIC_S*`（`+16` `acSubTopicName[64]`、`+80` `ucTopicNameLen`、`+96` `ullTopicID`）；`%rsi`=`PUBSUB_CONSUME_MSG_S*`（`+0` `ppucMsg` 双重指针、`+8` `uiMsgLen`、`+12` `usExternHeadLen`） |

关键实现约束：

1. **P-2 内核读取安全边界**：
   - `topic` 数组为 64B（含 NUL 终止符），有效长度严格 **`≤ 63B`**，挂载/读取时结合 `ucTopicNameLen`（`+80`）做合法性校验（`0 < len < 64`）；
   - `pstConsumeMsg->ppucMsg`（`+0`）为**双重指针**，eBPF 须两次解引用并逐级判空；
   - 读取 `uiMsgLen`（`+8`）与 `usExternHeadLen`（`+12`）后，**必须校验 `usExternHeadLen <= uiMsgLen && usExternHeadLen <= 256`** 再执行指针偏移 `msg_ptr + usExternHeadLen`，防止无符号下溢与 Verifier 拒绝；
   - **严禁硬编码 `usExternHeadLen == 20`**：`<隔离验证环境>` 实测 `MSC_PARA_EVENT` 的 `usExternHeadLen == 0`；仅当 `usExternHeadLen >= 16` 时从 extern head 前 16B 提取 `PUBSUB_DOTR_TRACE_KEY_S`，否则由用户态解码 `DataWithTrace` 补提 trace 信息。
2. **运行时符号解析与降级**：严格沿用 [pubsub_symbols.go](../../pkg/transport/pubsub_symbols.go) 的纯 Go `debug/elf` 动态偏移解析，**严禁硬编码任何 `.so` 文件偏移**（同符号不同部署副本已实测偏移不同：`0x11b30` vs `0x11690`）。P-2 符号缺失或预检失败时显式降级为仅 P-1，并在会话诊断回执中可见。
3. **首期裁剪决策**：
   - **P-3（`pubsubDataActiveConsumeMsgProc`）不立项**：在平台仓 `swp` 与业务仓全库检索为 **0 处使用**，无业务方需求；
   - **首期不引入 `uretprobe`**：消费结果仅存在于函数返回值，时延结构 `PUBSUB_SUBER_CONSUME_TIME_STAMP_S` 实为 48B 6 字段结构（非四元组）。M46-A 仅挂 P-1 + P-2 入口 `uprobe` 采集 `topic + payload + trace_key`，暂不采消费结果与时延字段，以规避 verifier 复杂度、异常退出配对泄漏与工期膨胀。
4. **载荷截断上限维持 `PUBSUB_MAX_PAYLOAD = 4096B`**：
   - 现行 [pubsub_probe.c](../../pkg/ebpf/bpf/pubsub_probe.c) 在 `:132-135` 通过 `if (copy_len > PUBSUB_MAX_PAYLOAD)` 执行截断钳制，而在 `:151/:158` 的 `else` 分支（覆盖**全部 `copy_len < PUBSUB_MAX_PAYLOAD`** 的包）使用位掩码 `copy_len & (PUBSUB_MAX_PAYLOAD - 1)` 满足 Verifier 边界检查；**严禁直接改为非 2 的幂值（如 `12288` = `0x3000`，掩码 `0x2FFF` 会抹掉 bit 12）**，否则 `5912`（`0x1718`）会仅读取 `1816B` 却上报 `data_len=5912, truncated=0` 且混入 `4096B` 未初始化 ringbuf 脏内存（`4096` 甚至会读取 `0B`），同时每条事件内存占用从 `~4.2KB` 膨胀至 `~12.3KB`、大幅压缩 ringbuf 可容纳条数。
   - 实测超 4096B 的仅 2 个非契约大包（`ProcessInfo` 与 `GVVACGP_DEVICES_DATAS`），其余业务 topic 均 ≤ 3.7KB。因此 M46-A 保持 `4096B` 上限：**观测层允许 `truncated=true` 入库并显式标记（禁止用于注入），契约层保持拒收截断帧**（[event_ingestor.go](../../internal/server/recorder/event_ingestor.go)）。后续若确需扩大上限，必须取 2 的幂（如 `16384`）或改写边界钳制并同步复核 `evt->data` 与 ringbuf 容量预算。

### D2　噪音自适应抑制、契约豁免与双优先级背压隔离

1. **内核 Map 容量与语义升级**：
   - [pubsub_probe.c](../../pkg/ebpf/bpf/pubsub_probe.c) 中 `pubsub_topic_whitelist_map`（键 `{ __u32 pid; char topic[64]; }`）容量由 `256` 扩至 **`1024`**（与同文件 `pubsub_target_pids_map` 对齐，规避多进程 × 百余活跃 topic 溢出）。
   - Map `value` 由单一放行标志升级为 `uint8` 语义编码：
     - `1 = CONTRACT_EXEMPT`：已在 `contract_event_bindings` 中启用的契约 topic，**天然豁免自适应降采样**（防止单次 Zigzag 扫描短时连发 29 条 `MSC_PARA_EVENT` 触发 20/s 限流而漏采契约事件）；
     - `2 = USER_PROMOTED`：用户显式升格为全量采集的观测 topic（**仅下次录制生效**，会话启动时一次性下发内核 map，不做录制中三级热更新）；
     - 未命中：盲录观测模式，执行自适应速率降采样。
2. **速率降采样与用户可见性**：
   - 按 `(pid, topic)` 维护滑动窗口速率计数，默认超过 **`20 次/秒/进程`**（`<现网全系统环境>` 实测仅心跳/健康类命中）的未豁免 topic 自动降采样（保留首条 + `1/N` 抽样）；
   - 停录抑制摘要对齐 [ADR-25](./25-noise-service-filtering-and-traffic-denoising-adr.md)，经 `StopMonitorResp` 新增字段回传并持久化到 `RecordingSession`，录制抽屉展示「已抑制噪音」计数与 Top 榜，支持一键标记「下次全量」。
3. **观测帧与核心 RPC / 契约事件缓冲隔离**：
   - 现行 `RecordingSession.MaxFrames`（[recording.go](../../models/recording.go)、[assembler.go](../../internal/server/recorder/assembler.go)）仅约束 RPC 组帧器，不约束事件帧；但 `0x09` 与 RPC 帧共用 Agent 64MB [BoundedSessionBuffer](../../internal/agent/server/buffer.go)（Drop-Newest）。
   - 盲录观测帧必须走**独立有界缓冲或低优先级背压丢弃通道**（预算用尽优先丢弃观测帧并计数），严禁高频心跳观测帧挤爆 64MB 缓冲导致核心 RPC 或契约事件丢帧。

### D3　观测聚合候选发现（零额外探针）

放弃 R-6（Broker 挂点）与 R-7（管理面自动命令），采用零额外探针方案：

- **候选项视图** = 观测记录按 `(product_id, arch_process_id, topic, side)` 聚合统计（含活跃频次、首末次时间、最大载荷长度、截断比例） ∪ 静态清单；
- 录制抽屉按实测速率分级展示（正常业务 / 高频疑似心跳 / 已绑定契约），用户勾选候选即可生成 `contract_event_bindings` 草稿，进入负责人审核启用流；
- `<现网全系统环境>` 的活跃 topic 实测分布与长度统计可直接作为候选视图排序与 UI 验收基准。

### D4　观测-契约分层、ADR-44 门禁对齐与 ADR-43 共存口径

| 层 | 存储表 | 允许能力 | 安全与质量门禁 |
| --- | --- | --- | --- |
| **观测层** | `contract_pubsub_observation_records` | 查看、检索、速率分析、候选发现、绑定草稿生成、跨侧对账 | 会话所有权校验（O-1 待定案）；**严禁用于重放注入**（尝试注入一律返 `422`） |
| **契约层** | `contract_event_records` | 重放注入、黄金套件、有状态门禁 | 必须启用 `contract_event_bindings`、未截断、通过回执核验；注入严格遵循 ADR-44 门禁 |

1. **注入门禁严格对齐 ADR-44（纠正原提案 `PUB_STUB / Sub==0` 混淆）**：
   - `PUB_STUB` 与 `Sub==0`（冲突返 `409 CSG_SERVICE_ALREADY_PUBLISHED`）是 [ADR-21](./21-csg-aware-agent-service-discovery-and-replay-mock-adr.md) 针对 **CSG RPC 服务仿真桩**的门禁（[sim_controller.go](../../internal/agent/csg/sim_controller.go)），目的为防止抢占在线真实 RPC 实例；
   - **Pub/Sub 事件注入语义恰恰相反**：补发事件要求目标进程在线订阅该 topic（`Sub >= 1`）。其真实安全门禁以 [ADR-44](./44-intranet-access-policy-adr.md) 为准：`contract_agent_event_policies` 三元组端点策略、`bound_tenant_uid` 锚定、载荷快照 SHA-256 校验（违者 `422`）、白名单绑定与单机排他 `REPLAY` 租约（冲突 `409`）。
2. **与 ADR-43 D2（发布者自动补挂）共存与跨侧去重**：
   - **优先级**：保留 ADR-43 D2 的同租户发布者自动补挂作为契约层首选 `PUB` 来源；P-2 盲录用于未知 topic 发现及发布者无法纳管时的兜底观测；
   - **展示口径**：同批次同时捕获 `PUB` 与 `DELIVER` 时，调用链与时序泳道默认主展示 `PUB`，`DELIVER` 作为对账与观测辅通道；
   - **精确跨侧关联与去重键**：采用 **`(topic, trace_id, span_id, payload_sha256)`**（不得仅用 `(traceID, spanID)`，以防 `traceID == 0` 定时事件碰撞及同一 span 内批量连发多条不同 `actionId` 的消息被误合并）。`usExternHeadLen == 0` 时由用户态解码 `DataWithTrace` 补提 trace 字段；`trace_id == ""` 时仅在视图按 `(topic, payload_sha256, Δt)` 弱提示，不做强制合并。
3. **SUB 重放分类推进（M46-C1 vs M46-C2）**：
   - **A 类（因果闭环型）**：如 `MSC_PARA_EVENT` / `ESC_PARA_EVENT`（前置 RPC 返 ID → 事件携 ID → 后置拉取 RPC 消费 ID），P-1/P-2 载荷已证实逐字节同构，M46-C1 可直接复用 ADR-42/43/44 重放引擎；
   - **B 类（无前置纯通知型）**：如 `WASSD_STATUS_TOPIC_CHANGED`（源码核实 WAL 是 `WAC_STATUS_TOPIC_CHANGED` 的**发布方**、是 `WASSD_STATUS_TOPIC_CHANGED` 的**订阅方**），无前置 RPC、无关联键、无后置拉取 RPC。现行重放编排强依赖这三者，**从本 ADR M46-C1 剥离，单列后续 ADR（M46-C2）设计**。
4. **多订阅者广播污染风险纠偏**：
   - `<现网全系统环境>` 实测显示 **`MSC_PARA_EVENT` 存在 4 个订阅者、`ESC_PARA_EVENT` 存在约 7 个订阅者**（推翻 [ADR-42 附录 A.4](./42-pubsub-event-capture-and-injection-for-replay-adr.md) 中「单订阅者」的旧环境假设）。常规 `Publish` 会向同 uid 下全部订阅者广播，M46-C 需评估独立重放租户或 `PUBSUB_MSG_ATTR_SUBER_ID` 定向单播隔离（见 §5 O-2）。

### D5　存储模型、信封协议与编号展示

1. **新观测表 `contract_pubsub_observation_records`**：
   - 严格遵循 `config.TablePrefix`（`contract_`）前缀红线（[architecture_guard_test.go](../../models/architecture_guard_test.go)）；
   - 包含 `product_id`（ADR-36 C 类业务表必填），核心字段：`id, occurred_at, product_id, session_id, process_id, arch_process_id, side(PUB|DELIVER), topic, topic_id, pid, uid, process_name, payload_bytes, payload_sha256, orig_len, truncated, trace_id, span_id, father_span_id, sample_rate, suppressed_count`；
   - 仿照 [event_partition_manager.go](../../models/event_partition_manager.go) 按 `occurred_at` 执行 PostgreSQL 按日 `PARTITION BY RANGE`，接入 [retention.go](../../internal/server/recorder/retention.go) 自动 DROP 过期子分区，**独立短保留期建议 7 天**（独立于契约事件 30 天）；
   - 同步更新 `models/db.go`（`OwnModels` / `BusinessTableNames`）与 `models/architecture_guard_test.go` 表计数守卫。
2. **新事件目录表 `contract_event_catalogs`（M46-B 新增）**：
   - 严格遵循 `config.TablePrefix`（`contract_`）与 ADR-36 `product_id` 要求，**唯一键为 `(product_id, version_id, topic)`**；
   - 承载 topic 级契约定义：`id, product_id, version_id, topic, is_dynamic, topic_pattern, payload_format, payload_type, proto_file, struct_size, struct_layout, decode_enabled, stateful_hint, manifest_sha256, source_refs, created_at, updated_at`；
   - `contract_event_bindings` 通过可选外键 `catalog_id`（或按 `(product_id, version_id, topic)`）引用目录定义，彻底消除同一 topic 多订阅者（如 `MSC_PARA_EVENT` 实测 4 订阅者）在多条 binding 行间维护解码定义必然漂移的问题；
   - **`models/architecture_guard_test.go` 表计数守卫演进路径**：现行 `53 OwnModels + 2 分区表 = 55 张`（`BusinessTableNames = 54`）→ M46-A 新增分区表 `contract_pubsub_observation_records` 后 **`53 + 3 = 56 张`**（`BusinessTableNames = 55`）→ M46-B 新增普通表 `contract_event_catalogs` 后 **`54 + 3 = 57 张`**（`BusinessTableNames = 56`）。
3. **主从协议与能力协商**：
   - `HandshakeResp.contract_event`（[protocol.go](../../pkg/agentproto/protocol.go)）新增 `blind_observation: bool` 与 `mount_points` 动态声明；
   - 新增独立 WebSocket 事件信封 **`EventPubsubObservation = 0x0A`**（与 `0x09 EventContractEvent` 物理路由和缓冲队列解耦，保持 `event_ingestor.go` 对 `0x09` 的强校验不被削弱）；旧版 Agent 未协商 `blind_observation` 时自动降级为仅契约模式。
4. **编号展示**：遵循 [ADR-45](./45-user-friendly-identifier-display-policy-adr.md)，录制/重放上下文中 `#` 专指 `seq_no`，数据库主键统一显式标 `ID:`。

### D6　探针卫生与物理防腐红线（继承不变）

- **`ARMED` 零挂载**：仅 `CAPTURING` 期间通过匿名 `perf_event_open` 挂载 uprobe；完成 / 取消 / `/purge` / 主控失联 5 分钟 / 退出信号五出口幂等清理；
- **内核能力准确表述**：uprobe + `pt_regs` + `bpf_probe_read_user` **不依赖 BTF**，依赖内核 `uprobe`/`perf_event_open` 与 `CAP_BPF` / `CAP_PERFMON` / `CAP_SYS_PTRACE`（[manager.go](../../pkg/ebpf/manager.go)）；
- **零侵入与纯 Go**：`dopra`/`swp`/Broker 零修改；Agent 纯 Go、零 CGO、零 `os/exec`（[deps_test.go](../../cmd/agent/deps_test.go)）；
- **租户隔离**：单 uid 租户隔离与 `@broker_ns<uid>` 限定不变，越权 `403`、租约争抢 `409`。

### D7　事件契约目录、载荷格式极简定义与轻量 JSON 批量导入（双轮驱动）

观测盲录解决了「先看见」的问题，但如果没有载荷格式定义，`DataWithTrace.rawData` 始终只是十六进制字节流，既不可读也无法在重放变异时改写关联键。本决策以**「静态目录导入（解决 ~80% 已知 topic 载荷契约）+ 动态盲录观测（解决剩余 ~20% 动态 topic 与运行拓扑）」**双轮驱动，同时避免为事件另造第二套 `.proto` 真源：

1. **职责解耦与 `inject_enabled × stateful` 组合门禁**：
   - 解码定义归属独立目录表 `contract_event_catalogs`（唯一键 `(product_id, version_id, topic)`，见 D5），重放运行绑定归属 `contract_event_bindings`（可选外键 `catalog_id` 引用目录）：
     - **解码定义**（`decode_enabled = true, inject_enabled = false`）：低门槛、可批量导入，仅影响报文可读解剖；
     - **重放注入白名单**（`inject_enabled = true`）：限模块/子系统负责人或 `contract_admin` 确认并受 ADR-44 策略约束。
   - 对现有 `contract_event_bindings` 减负：`publisher_process_id` / `subscriber_process_id` 优先由盲录观测或导入线索自动回填，`entry_operation` 随证据优先机制降级为可选兜底，普通/非因果事件允许 `correlation_field` 与 `correlation_offset` 留空（不再强制默认 `actionId@8`）。
   - **`inject_enabled × stateful` 组合门禁（严禁放松重放校验）**：
     - **A 类（`stateful = true`）** 开启 `inject_enabled = true` 必须同时具备非空 `correlation_field`（`C_STRUCT` 须含有效偏移锚点、`PROTOBUF` 须含合法字段路径）+ 前置 RPC / 依赖组证据；
     - **B 类（`stateful = false`，纯通知型）** 在 M46-C2 独立 ADR 立项前**一律禁止开启 `inject_enabled = true`**；
     - 目录 JSON 导入仅允许写入 `stateful_hint` 提示位，严禁修改或开启 `inject_enabled`。
2. **三类载荷格式、解码对象边界与 `Registry` 新增 API**：
   - **`PROTOBUF`（主力，覆盖绝大多数业务事件）**：只需声明 `payload_type`（完整 Protobuf Message 全名，如 `wa.wal.WACStatusChangedMsg`，可选 `proto_file` 用于重名消歧），直接复用 `internal/server/decoder` 产品版本编译池与描述集解码为 JSON，天然共享 Proto 破坏性变更检测；**严禁为事件另行生成或维护独立 `.proto` 文件**；
   - **`C_STRUCT`（极少数裸结构体，如 16B `SCActionResultAvailableMsg`）**：通过声明式 `struct_layout`（字段名、类型、偏移、可选 `size` / `is_correlation`）替代 [contract_event.go](../../models/contract_event.go) 中的 Go 硬编码解析；
   - **`RAW_BYTES`（默认兜底）**：零配置，仅展示 Hex 与字节长度，不阻塞先录先看。
   - **解码对象与截断门禁**：业务解码严格作用于**经 `DecodeDataWithTrace` 剥离信封后的内层 `RawData`**（[event_ingestor.go](../../internal/server/recorder/event_ingestor.go) 现行兜底落存整个 `DataWithTrace` 信封时，禁止将其喂给业务 `payload_type`，须回退 Hex 并标 `ENVELOPE_DECODE_FAILED`）；`truncated == true` 的观测帧**禁止产出可信解码结果**（跳过解码或标 `TRUNCATED_UNTRUSTED`，防止截断 protobuf 尾部字段静默丢失）。
   - **`CompiledRegistry` 新增事件解码入口（非零改动复用）**：现行 [registry.go](../../internal/server/decoder/registry.go) 全部索引与公开入口均为 operation 级（`Operations` / `ShortOperations` / `AmbiguousShortOps`）。须新增 `DecodeEventPayload(productID, typeName, protoFile, rawData)` 与 `LookupEventMessageDescriptor(...)`，并补建 `ShortMessages` / `AmbiguousShortMessages` 索引（对齐现有短名歧义机制）。查找优先级：
     1. 显式携带 `proto_file` 时，**优先查 `FileClosures[proto_file]`**（规避全局 `Files` 遇跨仓同名文件跳过冲突）；
     2. 未带 `proto_file` 且为全名时，查全局 `Files.FindDescriptorByName(FullName)`；
     3. 无包前缀短名查 `ShortMessages` / `AmbiguousShortMessages`，多包同名报 `AMBIGUOUS` 并列出全部候选 `(full_name, proto_file)`。
   - **`PROTOBUF` 关联键路径变异与 Agent 零 `dynamicpb` 约束（M46-C1 前置依赖）**：`PROTOBUF` 的关联键为解码后 JSON 的字段路径（而非固定字节偏移）。因 Protobuf 采用变长 varint 编码无法按固定偏移覆写，服务端在 `ValidateEventInjectionPlans` 阶段须复用 `internal/server/decoder/mutation_codec.go` 的按路径反序列化→改写→重序列化能力；同时为遵守 [deps_test.go](../../cmd/agent/deps_test.go) 的 Agent 零 `dynamicpb` / `protoregistry` 守卫，M46-C1 须扩展 `EventInjectionPlan` 由服务端显式下发 `InjectedActionID`，避免 Agent 侧 [event_orchestrator.go](../../pkg/replay/event_orchestrator.go)（`preparePlanPayload`）再按 `CorrelationOffset` 从最终载荷反读报越界。
3. **轻量 JSON 批量导入与安全幂等规则**：
   - 新增导入接口 `POST /api/contract-event-catalog/import?dry_run=true|false`（限负责人或 `contract_admin`），载荷格式见附录 B（`EventCatalogManifest v1.0`）；
   - **`dry_run=true` 预演校验**：逐条校验 `topic ≤ 63B`、`C_STRUCT` 偏移/长度不越界，并输出每条 `PROTOBUF` 在当前产品版本 Proto 池中的匹配状态（`MATCHED` / `AMBIGUOUS` / `NOT_FOUND`）；
   - **安全幂等写入**：按 `(product_id, version_id, topic)` 幂等 Upsert，**仅更新解码契约与拓扑线索，严禁自动开启 `inject_enabled=true`，且不得覆盖管理员已手工锁定的重放绑定字段**；
   - **动态 topic 模板**：静态扫描识别出的运行期拼接 topic 允许以 `is_dynamic: true` + `topic_pattern` 导入作为参考模板，不直接写入精确 topic 白名单。
4. **ADR-46 落地后的用户操作流**：
   - **冷启动一次**：现网代码扫描导出 `event-catalog.json` → 在平台执行 `dry_run` 预演与一键导入 → 立刻解锁绝大多数已知 topic 的明文 JSON 解码；
   - **日常录制（零前置配置）**：勾选目标进程直接开录；高频心跳自动降采样、已绑定契约 topic 天然豁免；偶发误抑制在停录后点一次「下次全量」；
   - **日常重放**：已建档链路零配置自动推荐；新发现的动态 topic 在候选榜勾选「转正」，下拉补选 Protobuf Message（若需解码），并仅对真正需要参与重放的少量 topic 开启「允许重放注入」。

---

## 4. 分阶段交付顺序、影响面与验收清单

### 4.1 分阶段计划与工期估算

| 阶段 | 范围 | 主要影响模块 | 估算工作量（含联调/回归） |
| --- | --- | --- | --- |
| **M46-A　观测盲录闭环** | D1（P-1 + P-2 入口 uprobe，无 `uretprobe`，4096B 上限 + 截断标记）+ D2（Map 扩 1024 与契约豁免限流、独立缓冲/低优先背压、停录抑制摘要）+ D5（`contract_pubsub_observation_records` 分区表与 `0x0A` 信封协商） | `pkg/ebpf/`（含 `bpf2go` 生成）、`pkg/transport/`、`pkg/agentproto/`、`internal/agent/server/`、`internal/server/recorder/`、`models/`、`handlers/`、`frontend/src/` | **10–15 人日** |
| **M46-B　观测聚合候选与事件目录导入** | D3（按 `product_id, arch_process_id, topic, side` 聚合候选榜 ∪ 静态清单，一键生成绑定草稿，支持标记「下次全量」）+ D5（`contract_event_catalogs` 表与守卫 `56 → 57`）+ D7（`EventCatalogManifest v1.0` 导入接口与 `dry_run` 预演、新增 `DecodeEventPayload` 解码 `PROTOBUF`、声明式 `C_STRUCT` 字段解剖） | `models/`、`internal/server/recorder/`、`internal/server/discovery/`、`internal/server/decoder/`、`handlers/`、`frontend/src/` | **5–8 人日**（零额外 eBPF 改动） |
| **M46-C1　因果闭环型 SUB 入契约** | D4 A 类 SUB 事件（载荷同构、未截断、有前置 RPC/关联键/消费 RPC）复用 ADR-42/43/44 重放引擎，补齐 `(topic, trace_id, span_id, payload_sha256)` 跨侧关联去重；补齐 `PROTOBUF` 关联键路径变异与 `EventInjectionPlan.InjectedActionID` 显式下发 | `internal/server/callgraph/`、`internal/server/diff/`、`internal/server/decoder/`、`pkg/agentproto/`、`pkg/replay/` | **3–5 人日** |
| **M46-C2　无前置纯通知型 SUB 重放** | 针对 `WASSD_STATUS_TOPIC_CHANGED` 等 B 类事件，设计无前置事件驱动触发与多订阅者隔离方案 | 待独立立项 | **单列后续 ADR 评估** |

### 4.2 必须覆盖的验收场景

- **M46-A**：
  1. SUB 句柄 ABI 按 PUB/SUB 分列偏移实现（`ullTopicID` `+96` vs `+88`，`ppucMsg` 双重解引用，`usExternHeadLen` 字段化并含 `==0` 路径），挂载前用 `ucTopicNameLen`（`+80`）完成自检；
  2. 符号偏移全量运行期 `debug/elf` 解析（仓库零硬编码偏移）；P-2 缺失环境显式降级 P-1 并有回执；
  3. 盲录窗口内业务 topic 正常捕获，`AllProcessInfo` 等高频心跳命中降采样且停录抑制摘要可回显；已绑定的 `MSC_PARA_EVENT` 在突发连发（>20/s）时零降采样漏采；
  4. 构造高频心跳洪峰场景，验证独立缓冲/低优先级背压不会导致核心 RPC 帧或 `0x09` 契约事件丢失；
  5. 超 `4096B` 包（如 `ProcessInfo`）在观测层带 `truncated=true` 落库，在契约层仍被拒收；
  6. `contract_pubsub_observation_records` 通过 `make lint-arch` 与 `RetentionCleaner` 7 天分区 DROP 单测；
  7. `ARMED` 期零 uprobe，五出口幂等清理验证为空。
- **M46-B**：
  1. 候选视图正确聚合活跃频次、最大长度与截断比例，未绑定高频 topic 可一键「下次全量」并在下次录制生效，勾选候选可生成 `contract_event_bindings` 草稿；
  2. `contract_event_catalogs` 唯一键 `(product_id, version_id, topic)` 生效，多订阅者 topic 共享同一目录定义，通过 `make lint-arch` 表计数校验（`54 OwnModels + 3 分区表 = 57 张`）；
  3. `POST /api/contract-event-catalog/import?dry_run=true` 正确按 `FileClosures` → `Files` → `ShortMessages` 顺序报告 `PROTOBUF` 匹配状态（`MATCHED` / `AMBIGUOUS` 含候选列表 / `NOT_FOUND`）、`topic > 63B` 及 `C_STRUCT` 偏移越界；
  4. 正式导入严格默认 `inject_enabled=false`、仅写 `stateful_hint` 且不覆盖已锁定的重放绑定字段；`is_dynamic: true` 模板不进入精确白名单；B 类（`stateful=false`）在 M46-C2 立项前尝试开启 `inject_enabled=true` 被拒；
  5. 解码对象严格为剥壳后的 `RawData`（信封剥离失败标 `ENVELOPE_DECODE_FAILED` 绝不喂给业务类型），`truncated=true` 观测帧标 `TRUNCATED_UNTRUSTED` 不产出可信解码；`PROTOBUF` 经 `DecodeEventPayload` 正确解码为 JSON，`C_STRUCT` 按声明式 `struct_layout`（含 `NUL` 终止定长 `string`）输出字段切分与高亮，`RAW_BYTES` 兜底正常展示 Hex。
- **M46-C1**：
  1. A 类同构未截断 SUB 记录完成绑定后可进入重放闭环；未绑定或截断观测记录尝试注入返 `422`；
  2. `PROTOBUF` A 类事件经服务端 `mutation_codec` 按路径改写关联键，并经 `EventInjectionPlan.InjectedActionID` 显式下发后在 Agent 侧零 `dynamicpb` 完成消费确认；
  3. `trace_id != ""` 且批量同 span 多事件场景按 `(topic, trace_id, span_id, payload_sha256)` 正确关联去重，无误合并；`trace_id == ""` 场景不做错误强制去重。

---

## 5. 已关闭项与待决项

> 原提案的 4 项开放问题已在本轮复核与实证中关闭：
> - ~~原 O-1（`DOPHI_SUB_TOPIC_S` 偏移活体读取）~~ → 已关闭，纠偏为 `+16` / `+80` / `+96`（附录 A.1）；
> - ~~原 O-2（P-3 主动消费使用率）~~ → 已关闭，全仓 0 处使用，不立项；
> - ~~原 O-4（「观测记录」术语白名单与 `lint-arch`）~~ → 已关闭，`check-terminology-guard.mjs` 为黑名单，无需白名单改动；
> - ~~原 O-5（无 BTF 环境可用性）~~ → 已关闭，uprobe 不依赖 BTF，按内核 `perf_event_open` 与 CAP 能力清单校验。

| 编号 | 待决项 | 说明与处置 |
| --- | --- | --- |
| **O-1**（唯一阻塞 M46-A 拍板项） | **`SHARED` 共享录制会话中盲录观测记录的访问权限** | 盲录可能采到未审核 topic 载荷。*注：经核查仓库无现成事件载荷脱敏中间件（`internal/server/discovery/redactor.go` 仅脱敏 `cmdline` 与发现快照，ADR-44 §1.3 亦暂缓字段级明文权限）。*<br>• **方案 A（推荐）**：跟随会话 `SHARED` + 7 天短保留 + **列表/聚合接口默认不返回 `payload_bytes`** + 详情解剖按 `ScopeReadGuard` 按需读取 + 录制抽屉提供盲录显式开关；<br>• **方案 B**：强制 `PRIVATE`（仅会话所有者/管理员可见，但会导致协作排障视角残缺）。 |
| **O-2**（旁路告警，不阻塞 M46-A） | **现网 `MSC_PARA_EVENT` / `ESC_PARA_EVENT` 多订阅者核查与重放隔离** | 实测 `MSC_PARA_EVENT` 有 4 个订阅者、`ESC_PARA_EVENT` 有约 7 个订阅者，与 ADR-42 A.4 原「单订阅者」前提不符。请现网确认其余订阅者身份（无状态监控还是有状态业务），并在 M46-C 评估独立重放租户或 `PUBSUB_MSG_ATTR_SUBER_ID` 定向单播（需核实 `*MQ*` 协议帧是否携带目标订阅者 ID）。 |

---

## 附录 A：现网活体实证与 ABI 速查（脱敏归档）

> 数据来源：`<隔离验证环境>`（`perf probe` 活体挂点无符号 `libdophipubsub.so`，4 轮采样后已全部卸载）与 `<现网全系统环境>`（全程只读 DOTR 日志解析）。宿主机 IP 与个人路径均已脱敏。

### A.1 PUB / SUB 双结构 ABI 偏移对照（严禁混用）

| 结构体 | 源码出处 | 关键偏移与活体验证结果 |
| --- | --- | --- |
| `DOPHI_PUB_TOPIC_S`（P-1 `%rdi`） | `pubsub_client.ph:296-300` | `+0` 链表节点（16B）、`+16` `acPubTopicName[64]`、`+80` `pstPublisher*`（8B）、**`+88` `ullTopicID`** |
| `DOPHI_SUB_TOPIC_S`（P-2 `%rdi`） | `pubsub_client.ph:337-370` | `+0` 链表节点（16B）、`+16` `acSubTopicName[64]`、**`+80` `ucTopicNameLen`**（活体 `0xc`/`0xe`）、`+88` `ullConsumeSeq`（活体恒 `0`）、**`+96` `ullTopicID`**（活体 `0x10022`/`0x1014e`/`0x10189`/`0x101ae`） |
| `PUBSUB_CONSUME_MSG_S`（P-2 `%rsi`，16B） | `pubsub_trans_cache.ph:57-62` | `+0` `ppucMsg`（`VOS_UINT8**` **双重指针**）、`+8` `uiMsgLen`（`uint32`，活体 `AllProcessInfo`=3166/5932、`SWP_EH_EVENT`=212/247、`WAC`=44/38）、`+12` `usExternHeadLen`（`uint16`，常规 `20`，`MSC_PARA_EVENT` 实测 `0`）、`+14` `usReserved` |
| `PUBSUB_DOTR_TRACE_KEY_S`（extern head 前 16B） | `pubsub_base.h:260-264` | `ullPubsubTraceID`（8B）+ `uiPubsubSpanID`（4B）+ `uiPubsubFatherSpanID`（4B）；`usExternHeadLen=20` 时后接 4B 尾头；与 SWP `DataWithTrace` trace 字段同源 |
| `PUBSUB_SUBER_CONSUME_TIME_STAMP_S`（P-2 `%rcx`，48B） | `pubsub_trans_cache.ph:29-36` | 6 个 `uint64`（入队/开始/结束/epoll 唤醒×2/处理线程唤醒），首期不采集 |

### A.2 P-1 与 P-2 同消息逐字节同构样本（`<隔离验证环境>`）

- **样本 1：`SWP_EH_EVENT`**（发布方 `EHSF` → 消费方 `Async_event0`，端到端 Δ252µs）：
  - P-1：`plen=192`，前 16B：`0a ab 01 0a 01 30 12 a5 01 08 e5 f0 0b 10 86 fc`
  - P-2：`mlen=212, ext=20`，剥离 20B extern head 后 `20..31B`：`0a ab 01 0a 01 30 12 a5 01 08 e5 f0`（重叠 12B **逐字节一致**）
- **样本 2：`AllProcessInfo`**（`SLCM` 自发自收，Δ194µs）：
  - P-1：`plen=3146`，前 12B：`0a b5 18 0a 2a 0a 04 43 4d 4d 41 10`
  - P-2：`mlen=3166, ext=20`，剥离 20B extern head 后前 12B：`0a b5 18 0a 2a 0a 04 43 4d 4d 41 10`（**逐字节一致**）
- **样本 3：`MSC_PARA_EVENT`**：实测 `mlen=32, ext=0`（无 extern head，直接为 32B `DataWithTrace`）。
- 全部活体样本满足 `plen == uiMsgLen - usExternHeadLen`（`3146=3166-20`、`5912=5932-20`、`192=212-20`、`24=44-20`、`18=38-20`、`32=32-0`）。

### A.3 载荷长度分布与多订阅者统计（`<现网全系统环境>`）

**载荷长度分布（DOTR 分片 11，~34 分钟只读统计）**：

| 方向 | 样本数 | P50 | P95 | P99 | Max | >4096B 占比 |
| --- | --- | --- | --- | --- | --- | --- |
| PUB | 4,593 | 299B | 11,627B | 11,627B | 11,627B | 385 条（8.4%） |
| SUB | 29,011 | 746B | 2,808B | 10,513B | 10,513B | 1,152 条（4.0%） |

超 4096B 仅 `ProcessInfo`（10,513B）与 `GVVACGP_DEVICES_DATAS`（11,627B）两个非契约大包；常见业务 topic 均 ≤ 3.7KB（如 `MHSX_CARRIER_WAFERS_UPDATE` 3,706B、`TCUCWCP_DEVICES_DATA` 2,010B、`SWP_EH_EVENT` ≤ 314B、`*_STATUS_CHANGED` 24～54B）。注意同名 topic 载荷长度随部署变化（如 `AllProcessInfo` 在 `<隔离验证环境>` 为 3,146/5,912B，在 `<现网全系统环境>` 为 2,808B）。

**典型 topic 日度 PUB/SUB 与订阅者数估算**：

| topic | PUB/日 | SUB/日 | 估算订阅者数 |
| --- | --- | --- | --- |
| `WAC_STATUS_TOPIC_CHANGED` | 240 | 240 | 1（当前部署事实，非协议保证） |
| `MSC_PARA_EVENT` | 2,220 | 8,880 | **4** |
| `ESC_PARA_EVENT` | 7,396 | 51,754 | **≈7** |
| `AllProcessInfo` | 6,100 | 664,863 | ≈109（心跳扇出） |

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
| `manifest_sha256` | `string` | 否 | 清单指纹（SHA-256 hex）；服务端入库时对规范化清单自动计算并写入审计日志与 `contract_event_catalogs.manifest_sha256`，若请求携带则做一致性核验 |
| `source_repos` | `string[]` | 否 | 扫描来源仓库列表 |
| `events` | `EventCatalogItem[]` | 是 | 事件目录条目数组 |

**`EventCatalogItem` 字段**：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `topic` | `string` | 非动态时必填 | 精确 topic 名，严格 `≤ 63B`，不含 NUL；动态模板可留空 |
| `is_dynamic` | `boolean` | 否 | 默认 `false`；运行期拼接 topic 置 `true` |
| `topic_pattern` | `string` | 动态时必填 | 动态 topic 模式（如 `"DEVICE_STATUS_{id}"`），仅作参考模板，不进精确白名单 |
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
  "manifest_sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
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
