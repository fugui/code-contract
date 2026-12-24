# Dophi Pub/Sub 协议参考（DLNK 控制面 + `*MQ*` 数据面）

> 适用范围：`pkg/dophi_pubsub`（纯 Go stdlib 事件注入客户端，遵循 ADR-42 D2）。
> 来源：现网活体 269 行纯 Go spike、wiretap 抓包样本以及 `dopra` 源码结构体定义交叉核验；所有宿主机 IP 已按 ADR-37 脱敏。

---

## 1. 传输通道与核心常量

- **控制面（DLNK）**：本机 abstract domain socket `@broker_ns<uid>`，需使用 **110 字节全长 `sockaddr_un`**（`AF_UNIX` + `\0broker_ns<uid>` + 末尾 `\0` 补齐至 110B），以匹配内核精确 `addrlen` 校验。
- **数据面（`*MQ*`）**：TCP 连接至 `0x8003` 应答返回的地址与端口（宿主机 IPv4 + Keeper 端口池动态分配端口，直取 `0x8003` 应答；未必等于 `32500 + userId`，实测存在 `uid=1001` 分配 `32505` 的环境）。
- **DLNK `LinkID`**：Pub/Sub Broker 固定观测值为 `0x02030000`（区别于 CSG 服务面 `0x020A0000`）。
- **Ack 去重**：Broker 对每条控制面 ack（`0xFF01`、`0x8001`、`0x8003`）连续发送两次，读取侧必须按 `(subType, corrID)` 去重。
- **红线约束**：严禁构造或发送任何 topic 删除帧；断开连接后 Broker 自动清理发布者记录。

---

## 2. 控制面 DLNK 帧布局（大端序）

### 2.1 通用 32B `DDM_DLINK_MSG_HEAD_S`

| 偏移 | 长度 | 类型 | 字段 | 说明 |
|---|---|---|---|---|
| 0 | 4 | `uint32` BE | `Magic` | `0x444C4E4B` (`"DLNK"`) |
| 4 | 2 | `uint16` BE | `Type` | `0` = Request, `1` = Reply, `2` = Notify |
| 6 | 2 | `uint16` BE | `HeadLen` | `32` |
| 8 | 2 | `uint16` BE | `Size` | Body 字节长度 |
| 10 | 2 | `uint16` BE | `SubType` | 请求/应答子类型 |
| 12 | 4 | `uint32` BE | `CorrID` | 关联序号 |
| 16 | 4 | `uint32` BE | `LinkID` | **`0x02030000`** |
| 20 | 4 | `uint32` BE | `Reserved` | `0` |
| 24 | 8 | `uint64` BE | `TimeStamp` | 纳秒时间戳 |

### 2.2 `REGISTER` (`0xFF00`, 16B Body) → `REGISTER_ACK` (`0xFF01`, 8B Body)

- **Request (`0xFF00`)**：
  - `@0..4`: `0xFFFFFFFF` (`uint32` BE)
  - `@4..8`: `pid` (**`uint32` LE**)
  - `@8..12`: `pid` (**`uint32` BE**)
  - `@12..16`: `0` (4B)
- **Reply (`0xFF01`)**：
  - `@0..4`: `uiRst` (`uint32` BE) — **注意：`0` 为成功**（区别于 `0x8001`/`0x8003` 的 `1`）
  - `@4..8`: `dlinkChannel` (`uint32` BE)
- **wiretap 原始抓包样本（`pid = 74115 = 0x12183`, `dlinkChannel = 0x157`）**：
  - `SEND 48B`：`444c4e4b000000200010ff000000000002030000000000000000056a273d2beb` + `ffffffff832101000001218300000000`
  - `RECV 40B`（去重前单帧）：`444c4e4b000100200008ff010000000002030000000000000000056a273d2cc6` + `0000000000000157`

### 2.3 `PUBSUB_CONNECT` (`0x0001`, 8B Body) → `0x8001`

- **Request (`0x0001`, `PUBSUB_CONNECT_BROKER_MSG_S`)**：
  - `@0..8`: `ullResv = 0` (`uint64`)
- **Reply (`0x8001`, `PUBSUB_CONNECT_BROKER_ACK_MSG_S`, ≥40B)**：
  - `@0..4`: `uiRst` (`uint32` BE, **`1` = 成功**)
  - `@4..8`: `uiConnID` (`uint32` BE)
  - `@8..32`: `stTopicAddr` (24B)
  - `@32..36`: `bDistributedFlag` (`uint32` BE)
  - `@36..40`: `uiReserved` (`uint32` BE)

### 2.4 `TOPIC_PUB` (`0x0003`, 124B Body, `pack(1)`) → `0x8003`

- **Request (`0x0003`, `PUBSUB_TOPIC_PUB_MSG_S`)**：
  - `@0..4`: `uiConnID` (`uint32` BE)
  - `@4..8`: `uiPuberProcId` (`uint32` BE, PID)
  - `@8..40`: `acPublisherName[32]` (`PUBSUB_PUBLISHER_NAME_MAX_LEN = 32`)
  - `@40..104`: `acTopicName[64]`
  - `@104..108`: `uiProtoType` (`uint32` BE, **`3` = MQ 模式必填**)
  - `@108..112`: `uiScopeType` (`0`)
  - `@112..116`: `uiPubCid` (`0`)
  - `@116`: `ucIsOverUcm` (**`1` 必填**)
  - `@117`: `ucIsSpecial` (`0`)
  - `@118..120`: `aucReserved[2]` (`0`)
  - `@120..124`: `uiSpecialBrokerID` (`0`)
- **Reply (`0x8003`, `PUBSUB_TOPIC_PUB_ACK_MSG_S`, ≥28B)**：
  - `@0..4`: `uiRst` (`uint32` BE, **`1` = 成功**)
  - `@4..8`: `uiBrokerID` (`uint32` BE，非 `topicId`)
  - `@8..16`: **`ullTopicID` (`uint64` BE)**
  - `@22..24`: `MQPort` (`uint16` BE, Keeper 端口池动态分配，直取 `0x8003` 实值；未必等于 `32500 + userId`)
  - `@24..28`: `MQIPv4` (4B IPv4)

---

## 3. 数据面 `*MQ*` 帧布局（大端序）

### 3.1 通用 32B `PUBSUB_COMM_MSG_HEAD_S`

| 偏移 | 长度 | 类型 | 字段 | 说明 |
|---|---|---|---|---|
| 0 | 4 | `uint32` BE | `uiMagic` | `0x2A4D512A` (`"*MQ*"`) |
| 4 | 4 | `uint32` BE | `uiMsgType` | `0`=CTRL_PUBLISH, `1`=CTRL_PUBLISH_ACK, `8`=DATA_PUBLISH, `10`=DATA_PUBLISH_ACK |
| 8 | 8 | `uint64` BE | `ullSNO` | 序号（`CTRL_PUBLISH` 取 `1`，`DATA_PUBLISH` 取 `0`） |
| 16 | 4 | `uint32` BE | `uiMsgLen` | COMM 头之后的全部字节长度（`len(body)`） |
| 20 | 4 | `uint32` BE | `uiHeadLen` | 紧随 COMM 头的业务头长度（`120` 或 `40` 或 `16`） |
| 24 | 8 | `[8]byte` | `aucReserved` | `0` |

### 3.2 `CTRL_PUBLISH` (`uiMsgType=0`, 120B Body = `PUBSUB_PUB_TOPIC_MSG_S`, 总长 152B)

- `@0..32`: `acPublisherName[32]`
- `@32..96`: `acTopicName[64]`
- `@96..104`: `ullTopicID` (`uint64` BE)
- `@104..108`: `uiTopicAckType` (`0`)
- `@108`: `ucTopicPriority` (`0`)
- `@109`: `ucPartitionNum` (**`1` 必填**)
- `@110`: `delConsumed` (`0`), `@111`: `isAsync` (`0`), `@112`: `ucIsOrderPreserving` (`0`), `@113`: `ucIsPerceiveSubLinkStatus` (`0`), `@114..116`: `resv` (`0`), `@116..120`: `uiCachedMsgCnt` (`0`)
- **Reply (`CTRL_PUBLISH_ACK`, `uiMsgType=1`, 16B Body = `PUBSUB_PUB_TOPIC_ACK_MSG_S`, 总长 48B)**：
  - COMM 头 `@4 = 1`, `@16 = 16`, `@20 = 16`
  - Body `@0..8`: `ullTopicID` (`uint64` BE)
  - Body `@8..12`: `uiAckResult` (`uint32` BE, **`0` = 成功**)
  - Body `@12..16`: `priority` / `maxPriority` / `partitionNum` / `isAsync`（各 1B，观测均为 `0`）

### 3.3 `DATA_PUBLISH` (`uiMsgType=8`, 40B `PUBSUB_CACHE_DATA_MSG_S` + Payload)

- COMM 头：`@4 = 8`, `@8 = 0`, `@16 = 40 + len(payload)`, `@20 = 40`
- CACHE 40B (`PUBSUB_CACHE_DATA_MSG_S`)：
  - `@0..8`: `ullTopicId` (`uint64` BE)
  - `@8..16`: `ullMsgSeq` (`uint64` BE，从 `0` 递增)
  - `@16..20`: `uiMsgLen` (`uint32` BE, `len(payload)`)
  - `@20..24`: `uiMsgId` (`uint32` BE, **`0xFFFFFFFF`**)
  - `@24..28`: `uiMsgNum` (`uint32` BE, **`0`**)
  - `@28`: `ucIsAsync` (`0`), `@29`: `ucIsActiveConsume` (`0`), `@30`: `ucPartitionNo` (`0`)
  - `@31`: `ucIsOneway` (**`1`**)
  - `@32..40`: `usExternHeadLen=0` + `usAbortField=0` + `aucReserved[4]=0`
- Payload：SWP `DataWithTrace` protobuf（field 1 `rawData`, field 2 `traceId`, field 3 `spanId`, field 4 `fatherSpanID`）。
- 黄金捕获帧（96B = 32B COMM + 40B CACHE + 24B `DataWithTrace`）：
  `2a4d512a00000008000000000000000000000040000000280000000000000000`
  `00000000000100e8000000000000000000000018ffffffff00000000000000010000000000000000`
  `0a10303132333435363738393a3b3c3d3e3f103418022001`
- Broker 会对每次 `DATA_PUBLISH` 回显 `uiMsgType=10`（`DATA_PUBLISH_ACK`, `uiMsgLen=68`），复用连接时读取侧按 `COMM` 长度跳过即可。
- `DATA_PUBLISH_ACK` wiretap 32B 头十六进制样本：`2a4d512a0000000a000000000000000000000044000000280000000000000000` + `68B` 回显体。

---

## 4. dopra / SWP 源码结构体对照索引

| 结构体 / 常量 | 源码位置 | 关键点 |
|---|---|---|
| `PUBSUB_COMM_MSG_HEAD_S` | `pubsub/base/pubsub_base/include/dopra/pubsub_mq_base.ph:486` | `uiMagic@0` / `uiMsgType@4` / `ullSNO@8` / `uiMsgLen@16` / `uiHeadLen@20` / `resv@24` |
| `PUBSUB_CONNECT_BROKER_MSG_S` | `pubsub/base/pubsub_base/include/dopra/pubsub_base.ph:264` | 仅 `ullResv`（8B） |
| `PUBSUB_CONNECT_BROKER_ACK_MSG_S` | `pubsub/base/pubsub_base/include/dopra/pubsub_base.ph:269` | `uiRst@0`（`1`=成功）/ `uiConnID@4` / `stTopicAddr@8` / `bDistributedFlag@32` / `uiReserved@36` |
| `PUBSUB_TOPIC_PUB_MSG_S` | `pubsub/base/pubsub_base/include/dopra/pubsub_base.ph:290` | 124B，`connID@0` / `pid@4` / `name[32]@8` / `topic[64]@40` / `protoType@104` / `isOverUcm@116` |
| `PUBSUB_TOPIC_PUB_ACK_MSG_S` | `pubsub/base/pubsub_base/include/dopra/pubsub_base.ph:321` | `uiRst@0`（`1`=成功）/ `uiBrokerID@4` / `ullTopicID u64@8` / `stTopicAddr@16`（port@22、IP@24） |
| `PUBSUB_PUBLISHER_NAME_MAX_LEN=32` | `pubsub/base/pubsub_base/include/dopra/pubsub_base.ph:153`、`pubsub_client.h:49` | 实例/发布者名一律 32B |
| `PUBSUB_PUB_TOPIC_MSG_S` | `pubsub/base/pubsub_base/include/dopra/pubsub_mq_data.ph:59` | 120B，`name[32]@0` / `topic[64]@32` / `ullTopicID@96` / `partitionNum@109` |
| `PUBSUB_PUB_TOPIC_ACK_MSG_S` | `pubsub/base/pubsub_base/include/dopra/pubsub_mq_data.ph:77` | `ullTopicID@0` / `uiAckResult@8`（`0`=成功）/ `priority@12` |
| `PUBSUB_CACHE_DATA_MSG_S` | `pubsub/base/pubsub_base/include/dopra/pubsub_mq_data.ph:238` | 40B，`ullTopicId@0` / `ullMsgSeq@8` / `uiMsgLen@16` / `uiMsgId@20` / `uiMsgNum@24` / `isOneway@31` |
| `swp::pubsub::Publisher` 挂载与封装点 | `swp/platform/pss/pssaf/src/libPSSAF/Publisher.cpp:228/253/272` | `DataWithTrace` protobuf 序列化封装与 `PUBSUB_ProduceDataOneWay` 调用点 |

---

## 5. uprobe 捕获点 ABI 与结构体偏移对照（PUB / SUB 分列）

> 适用于 `pkg/ebpf/bpf/pubsub_probe.c` 与 `pkg/transport/`（遵循 ADR-42、ADR-43 与 ADR-46 实证归档）。PUB 与 SUB 句柄结构布局不同，**严禁混用偏移**。

### 5.1 挂载点与结构偏移

| 挂载点 / 结构体 | 源码位置 | 寄存器与字段偏移（x86_64，活体已验证） |
| --- | --- | --- |
| **P-1** `PUBSUB_ProduceDataOneWay` | `pubsub_trans_cache.h:165` | `%rdi` = `DOPHI_PUB_TOPIC_S*`，`%rsi` = `pcMsgBuf`（`DataWithTrace` 字节流），`%edx` = `uiBufLength` |
| `DOPHI_PUB_TOPIC_S` | `pubsub_client.ph:296-300` | `+0` 链表节点（16B）、`+16` `acPubTopicName[64]`、`+80` `pstPublisher*`（8B）、**`+88` `ullTopicID`** |
| **P-2** `pubsubSubscribePassiveProc` | `pubsub_trans_cache_utils.c:883` | `%rdi` = `DOPHI_SUB_TOPIC_S*`，`%rsi` = `PUBSUB_CONSUME_MSG_S*`，`%rdx` = `pfnMsgConsume`，`%rcx` = `PUBSUB_SUBER_CONSUME_TIME_STAMP_S*`（48B，6 个 `uint64`） |
| `DOPHI_SUB_TOPIC_S` | `pubsub_client.ph:337-370` | `+0` 链表节点（16B）、`+16` `acSubTopicName[64]`、**`+80` `ucTopicNameLen`**、`+88` `ullConsumeSeq`（被动消费恒 `0`）、**`+96` `ullTopicID`** |
| `PUBSUB_CONSUME_MSG_S`（16B） | `pubsub_trans_cache.ph:57-62` | `+0` `ppucMsg`（`VOS_UINT8**` **双重指针**）、`+8` `uiMsgLen`（`uint32`）、`+12` `usExternHeadLen`（`uint16`）、`+14` `usReserved` |
| `PUBSUB_DOTR_TRACE_KEY_S`（16B） | `pubsub_base.h:260-264` | extern head 前 16B：`ullPubsubTraceID`（8B）+ `uiPubsubSpanID`（4B）+ `uiPubsubFatherSpanID`（4B）；`usExternHeadLen=20` 时后接 4B 尾头；**与内层 `DataWithTrace` 数值不等，仅用于剥离偏移** |

### 5.2 实现约束

1. **`usExternHeadLen` 可为 `0`**：实测 `MSC_PARA_EVENT` 的 `usExternHeadLen == 0`，其余常规消息多为 `20`。剥离长度必须读取 `+12` 字段值，严禁硬编码 `20`；eBPF 侧须校验 `usExternHeadLen <= uiMsgLen && usExternHeadLen <= 256` 后再计算 `msg_ptr + usExternHeadLen`。剥离后字节流与 P-1 采到的 SWP `DataWithTrace` 逐字节同构。
2. **双重指针判空与边界检查**：`PUBSUB_CONSUME_MSG_S.ppucMsg`（`+0`）须执行两次 `bpf_probe_read_user` 解引用并逐级判空；topic 字符串合法长度严格 `≤ 63B`（64B 数组含 NUL 终止符），可结合 `ucTopicNameLen`（`+80`）交叉校验。
3. **运行期动态符号偏移解析**：同一符号在不同部署副本上的 `.so` 文件偏移实测不同（如 `0x11b30` vs `0x11690`），必须通过 `pkg/transport/pubsub_symbols.go` 的纯 Go `debug/elf` 解析，禁止硬编码文件偏移。
4. **2 的幂截断上限规则**：`pkg/ebpf/bpf/pubsub_probe.c` 在 `:132-135` 用 `if (copy_len > PUBSUB_MAX_PAYLOAD)` 钳制上限，并在 `:151/:158` 的 `else` 分支（覆盖全部 `copy_len < PUBSUB_MAX_PAYLOAD`）采用位掩码 `copy_len & (PUBSUB_MAX_PAYLOAD - 1)` 满足 Verifier 边界检查，当前 `PUBSUB_MAX_PAYLOAD = 4096`。如需扩容，必须取 2 的幂（如 `16384`）或同步改写钳制逻辑，并复核 `evt->data` 与 ringbuf 容量预算；严禁直接改为非 2 的幂值（如 `12288` = `0x3000`，掩码 `0x2FFF` 抹掉 bit 12 会使 `5912` 仅读 `1816B` 且混入 `4096B` 未初始化 ringbuf 脏内存、`4096` 甚至读 `0B`）。
5. **非目标符号备忘**：`pubsubPubTopicInfoFill` 实为客户端库函数（`pubsub_client_suber.c:68`），非 Broker 函数；主动消费入口 `pubsubDataActiveConsumeMsgProc` 在平台与业务仓中为 0 处使用。
6. **trace/span 来源与宽度约束（V-5 实证）**：extern head 承载的是发送侧传输层上下文，与内层 `DataWithTrace` 的 `traceId`/`spanId` 仅结构同源、**数值不等**（活体 5 组配对反例已证实），因此 extern head **仅用于计算剥离偏移，严禁用于跨侧关联**。内层 `DataWithTrace.spanId` 高 32 bit 恒为 `0`（121/121 活体样本零例外 + `Publisher.cpp:253-266` / `Subscriber.cpp:122-140` / `dotr_track.c:69-80` 三处源码闭环）。
7. **定向单播 `PUBSUB_MSG_ATTR_SUBER_ID` 协议行为（M46-C2 防踩坑备忘）**：`PUBSUB_MSG_ATTR_SUBER_ID` 携带订阅者名字符串（`≤ 32B`，extern head `type=2`），Broker 在 `pubsub_brokerdata_utils.c:1091-1102` 按 `strcmp` 匹配 `pcSubscriberName`；该路径走 `PUBSUB_ProduceDataSync` 而非 `OneWay`（`Publisher.cpp:276-298`），且目标名不匹配时**静默回退为 0 长度槽（无错误反馈）**，不宜作为共享环境重放隔离首选机制。

---

## 6. DOTR 离线只读日志帧结构（维测与容量评估参考）

> 来源：vendor 源码（`dotr_public.h`、`dotr_factory.h`、`dotr_storage.c`、`pubsub_cache_dotr.h`、`pubsub_broker_dotr.h`）交叉核验，并经全量滚动 44 分片 `resyncs=0`、`end_gap=0` 实证。仅用于离线只读维测分析与容量评估，**不进入产品采集链路**（ADR-42 R-5 / ADR-46 R-1）。

### 6.1 单条记录二进制布局

| 段 | 长度 | 字段构成 |
| --- | --- | --- |
| `ROLE` | `24 B` | `acProcessName[16]` + `uiProcessPid` (`u32`) + `uiLocalId` (`u32`) |
| `KEY` | `16 B` | `ullTraceId` (`u64`) + `uiSpanId` (`u32`) + `uiFatherSpanId` (`u32`) |
| `DATA` | `64 B` | `uiTotalLen` (`u32`) + `usDataHdrLen` (`u16`, 固定 `64`) + `ucTraceType` (`u8`: `1=MESH` / `2=RPC` / `3=PUBSUB`) + `ucTraceAction` (`u8`, PUBSUB: `1–4=PUB` / `5–6=Broker` / `7–9=SUB`) + `u64@+48`（**单位未证实，弃用**）+ `auiExtDataLen[4]` (`u32`) + `acTimeString[32]` |
| `ext1`（客户端） | 变长 | `PUBSUB_DOTR_TRACE_INFO_S`：`uiMsgLen` (`u32`)、`uiRet` (`u32`)、`ullTopicID` (`u64`)、`acTopicName[64]`、`acPubOrSubName[32]`、`uiReserved` (`u32`)、`uiSubGroupNameLen` (`u32`)、`acSubGroupName[]` |
| `ext1`（Broker） | 定长 | `PUBSUB_BROKERDATA_DOTR_TRACE_INFO_S`（8×`u64` 时间戳，无 topic 与对象名） |
| 分隔符 | `1 B` | `'\n'`（`dotrStorageWriteFile` 追加，**不计入 `uiTotalLen`**） |

链式行走步长：`pos += uiTotalLen + 1`，且校验 `uiTotalLen == 104 + ΣauiExtDataLen`。

### 6.2 离线解析避坑要点

1. **必须按 `ucTraceType == 3` 过滤**：同一 DOTR 文件混记 `MESH(1)` / `RPC(2)` / `PUBSUB(3)`。
2. **严禁用 `(Publisher|Subscriber)-\d+` 角色令牌锚点**：发布/订阅对象名可为自定义名（如事件枢纽客户端 `event0_1_*`、自定义调试订阅名），角色令牌锚点会整类漏采（实测 `SWP_EH_EVENT` 漏采近 24 倍）。
3. **严禁明文字符串扫 topic 名**：会误命中 `SWP_EH_EVENT` 等消息载荷内嵌的 topic 名产生假阳性。
4. **时间间隔一律以 `acTimeString` 为准**：`DATA` 头 `u64@+48` 字段单位未证实，不可用于间隔统计。
