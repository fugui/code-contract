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
