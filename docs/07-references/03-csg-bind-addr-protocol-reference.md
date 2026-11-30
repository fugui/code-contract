# CSG 端口绑定协议（GET_BIND_ADDR / FREE_BIND_ADDR）实测与源码参考

> 数据来源：DOPRA vendor drop（`DOPRA DDM/DOPRA_DDM_DEV/`）源码逐行核验 + 2026-11-30 两台现网 `DophiServer` 环境（`192.4.4.48:31805` `userId=5` 与 `10.29.92.80:31806` `userId=6`）逐字节抓包/短连接探测实测验证。  
> 对应实现：[`pkg/csgdlink/protocol.go`](../../pkg/csgdlink/protocol.go)、[`pkg/csgmock/mockserver.go`](../../pkg/csgmock/mockserver.go)、[`demo/cmd/csgserver/main.go`](../../demo/cmd/csgserver/main.go)（里程碑 [`M51`](../04-tasks/53-m51-csgmock-bind-addr-and-replay-closure.md)）。

---

## 1. 控制面 dlink 帧头与 `REGISTER` 前置要求

1. **32 字节大端帧头（`DDM_DLINK_MSG_HEAD_S`）**：

   | 偏移 | 长度 | 字段 | 说明 |
   |---|---|---|---|
   | 0 | 4 | `Magic` | `"DLNK"` = `0x444C4E4B` |
   | 4 | 2 | `Type` | 请求=`0`，应答=`1`，通知=`2`，故障=`3` |
   | 6 | 2 | `HeadLen` | `32` |
   | 8 | 2 | `Size` | 消息体长度 |
   | 10 | 2 | `SubType` | `7`/`1007` (`GET_BIND_ADDR`), `8`/`1008` (`FREE_BIND_ADDR`) |
   | 12 | 4 | `CorrID` | **应答必须回显请求值**（同步请求/应答匹配键） |
   | 16 | 4 | `LinkID` | **应答必须回显请求值**（现网为 `0x020A0000`） |
   | 20 | 4 | `Reserved` | `0` |
   | 24 | 8 | `TimeStamp` | 微秒时间戳（`DDM_OsalGetTimeUs()`，`ddm_dlink_msg.c:678`），**服务端不校验取值** |

2. **`REGISTER (0xFF00)` 前置约束（现网实测确认）**：
   - 客户端建连后**必须先发系统消息 `REGISTER`（`subtype=0xFF00`）**，服务端据此创建 `PClient` dlink 后，后续用户消息才按 `LinkID` 分发并返回应答；跳过 `REGISTER` 直接发送 `CLIENT_ID` / `GET_BIND_ADDR`，现网服务端会全部静默丢弃、无任何应答。
   - 请求体 8B：`uiUUID`（4B BE，填 `0xFFFFFFFF` 由服务端分配）+ `uiPid`（4B）；应答 `0xFF01` 体 8B：`uiRst=0`（4B BE）+ `uiUUID`（4B BE）。

---

## 2. `GET_BIND_ADDR` / `FREE_BIND_ADDR` 逐字节协议布局

字节序一律为**大端（网络序）**。

### 2.1 `GET_BIND_ADDR` 请求（`subtype=7`）

- 消息体 `8` 字节全零（`CSG_GET_BIND_ADDR_MSG_S` 仅含 `aucReserved[8]`，`csg_comm.ph:247-250`；客户端发送前清零，`csg_client.c:2034-2037`）。

### 2.2 `GET_BIND_ADDR_ACK` 应答（`subtype=1007`）——两代不兼容线缆格式

两台现网 `DophiServer` 返回 **8 字节短格式（Format S）**，而本地 vendor drop（`DOPRA DDM/DOPRA_DDM_DEV`）定义并解析 **40 字节长格式（Format L）**。两者在线缆上不兼容：
- 将 Format S 发给按 Format L 解析的客户端，客户端会把 `usPort << 16` 读成非零 `uiRst` 并报错 `"Csg get bind addr ack return unsuccess"`；
- 反向同样解析错位。因此 `MockCSGServer` 通过 `SetBindAckFormat("long" | "short")` 与 `-bind-ack-format` 参数暴露切换（默认 `long`）。

#### Format L（40 字节，vendor drop，默认）

`CSG_GET_BIND_ADDR_ACK_MSG_S`（`csg_comm.ph:264-268`）内嵌 `CROS_BIND_ADDR_S`（`cros_typedef.h:610-613`），按 C 结构体 4 字节对齐（`4+4+4+4+2+2+1+3+16 = 40B`）：

| 偏移 | 长度 | 字段 | 字节序 | 取值（成功 / TCP 模式） | dopra 源码依据 |
|---|---|---|---|---|---|
| 0 | 4 | `uiRst` | 大端 | `0`=成功（`VOS_OK`），`1`=失败（`VOS_ERR`） | `vos_errno.h:77,81`；`csgs_dlink_adapt.c:578`、`csg_client.c:2044` |
| 4 | 4 | `reserved` | — | `0` | — |
| 8 | 4 | `enProtocol` | 大端 | `1`（`RPC_TRANSPORT_TCP`）/ `4`（`MESH`） | `cros_base.h:75,78`；`csgs_dlink_adapt.c:569`、`csg_client.c:2048` |
| 12 | 4 | `uiReserved` | — | `0`（`CROS_BIND_ADDR_S.uiReserved`） | — |
| 16 | 2 | `usSvrInstId` | 大端 | `0`（由绑定方自行填充） | — |
| 18 | 2 | `usPort` | 大端 | 分配到的端口 | `csgs_dlink_adapt.c:572` |
| 20 | 1 | `ucFamily` | 单字节 | `0`（`RPC_SOCK_FAMILY_AFNET`，IPv4） | `cros_typedef.h:340` |
| 21 | 3 | `reserved` | — | `0`（4 字节对齐填充） | — |
| 24 | 4 | `unAddr.uiIpv4` | 大端 | IPv4 按 `a.b.c.d` 顺序直接写入 4 字节 | `csgs_dlink_adapt.c:574` |
| 28 | 12 | `unAddr` 尾部 | — | `0`（联合体共 16B，IPv4 仅占前 4B） | — |

- **失败应答**：同样返回完整 `40` 字节，`uiRst=1`，其余全零（对应 `csgs_dlink_adapt.c:575-577`）。
- **客户端拷贝容错**：`DDM_DlinkSyncRspMsgChange`（`ddm_dlink.c:1540-1568`）先清零目标结构再按 `min(期望长度, 帧内 size)` 拷贝——应答偏长会截断多余字节，偏短会将缺失字段留零；Format L 严格输出完整 `40` 字节。

#### Format S（8 字节，现网部署代次）

| 偏移 | 长度 | 字段 | 字节序 | 取值（成功） | 实测依据 |
|---|---|---|---|---|---|
| 0 | 2 | `usPort` | 大端 | 分配到的端口（失败为 `0`） | `146`: `3e80`=16000、`3e81`=16001；`80`: `4330`=17200 |
| 2 | 6 | `reserved` | — | `0` | 现网抓包其余 6 字节全零 |

### 2.3 `FREE_BIND_ADDR` 请求（`subtype=8`）与应答（`subtype=1008`）

- **请求（8 字节，两代格式一致）**：`0..1: usPort`（大端，`csg_client.c:2128`）、`2..7: reserved`（`0`）。
- **应答（8 字节）**：`0..3: uiRst`（大端，`0`=成功）、`4..7: reserved`（`0`）。
- **幂等释放语义**：即使释放从未分配过的端口（如 `19999`），真实服务端（`csg_server.c:676-688`）与两台现网实测均返回 `uiRst=0`，`MockCSGServer` 保持完全一致。

---

## 3. 服务端端口池行为语义（现网实测核验）

1. **全局顺序游标 + 回绕**：维护跨连接全局游标 `usNextPortNum`，从段首起 `+1` 顺序分配，越过段尾回绕至段首，整圈均被占用才返回失败（`csgServerAssignPort`，`csg_server.c:642-670`）。`MockCSGServer` 默认额外支持「优先分配录制 `ListenPort`（不冲突且在范围约束内时）」。
2. **端口池范围与公式**：现网按工作站 `userId` 配置为 **`10000 + userId × 1200`** 起连续 `1200` 个端口（实测 `userId=5` 段首 `16000`、`userId=6` 段首 `17200`）；dopra 源码未配置时的兜底 `[32768, 49151]`（`csg_comm.ph:43-44`）在现网不生效且与 Linux ephemeral 端口段（`32768+`）冲突。`MockCSGServer` 默认使用 `[10000, 29999]` 全集段并避免落入 ephemeral 区。
3. **跨连接全局去重与一连接多端口**：同一连接可多次申请端口，多连接并发申请跨全局游标不撞号。
4. **`FREE` 不回退游标**：释放已分配端口后游标保持前进不回退，被释放端口待游标回绕或端口池变空复位段首后再被分配。
5. **断连即时回收**：连接关闭时按会话即时回收其申请的全部端口（`csg_server.c:270-292`）。
6. **返回 IP 选择**：默认取该 dlink 连接的本端 IPv4（`conn.LocalAddr()`），解析不出时回退 `127.0.0.1`；支持显式 `BindAddrIP` / `-bind-ip` 覆盖。

---

## 4. 现网实测记录与逐字节帧样本（2026-11-30）

### 4.1 实测环境与 12 条核验结论

- **环境 A**：`192.4.4.48:31805`（`DophiServer` 监听，`userId=5`）
- **环境 B**：`10.29.92.80:31806`（`DophiServer` 监听，`userId=6`）
- 方法：AF_PACKET 被动抓包 + 短连接主动探测（`REGISTER → CLIENT_ID → GET×2 → FREE → GET → FREE(19999)`）。

| # | 结论 | 证据摘要 |
|---|---|---|
| 1 | `REGISTER (0xFF00)` 是用户消息前置 | 无 `REGISTER` 时全部用户消息零应答；补 `REGISTER` 后全部正常应答 |
| 2 | `REGISTER_ACK` 8B：`uiRst=0` + `uiUUID` | `146`: `00000000000001da` (474)；`80`: `00000000000001a4` (420) |
| 3 | `CLIENT_ID` 应答 16B，格式与源码一致 | ACK: `0000000000000000000000000000013f` |
| 4 | 现网 `GET_BIND_ADDR_ACK` 为 8B Format S | `146`: `3e80000000000000`(16000)、`3e81000000000000`(16001)；`80`: `4330...`(17200) |
| 5 | 顺序分配、游标跨连接全局、不撞号 | 双连接交替申请得 `16000, 16001, 16002, 16003`（`80` 为 `17200~17203`） |
| 6 | `FREE` 后游标不回退 | 释放 `16000` 后立即再申请得 `16002` |
| 7 | `FREE` 未分配端口返回 `uiRst=0` | `FREE 19999` → `0000000000000000`，两台一致 |
| 8 | `FREE` 请求格式两代一致 | 发送 `3e80000000000000` 成功释放 `16000` |
| 9 | `10000+userId×1200` 端口段公式吻合 | 全新连接首分配精准落在 `16000` (`userId=5`) / `17200` (`userId=6`) |
| 10 | 断连后端口回池（现网偶见 dlink 老化滞后） | 回收后重连从段首分配；未老化完时游标短时继续前进（如 `16004`） |
| 11 | 帧头 `TimeStamp` 服务端不校验 | 探测填任意值均被正常处理；真机值为微秒计数 |
| 12 | `GET_BIND_ADDR` 仅在服务发布时触发 | 120s 稳态抓包仅见 `RPCMonitor` `SUB/UNSUB`，`GET/FREE` 均为 0 帧 |

### 4.2 实测逐字节帧样本（环境 A，Format S）

```text
GET_BIND_ADDR REQ (subtype=7, corr=0x00001002):
  444c4e4b 0000 0020 0008 0007 00001002 020a0000 00000000 6174ff62a266 0000000000000000
GET_BIND_ADDR ACK (subtype=1007, corr=0x00001002, port=16000):
  444c4e4b 0001 0020 0008 1007 00001002 020a0000 00000000 6174ffxxxxxx 3e80000000000000

FREE_BIND_ADDR REQ (subtype=8, corr=0x00001005, port=16000):
  444c4e4b 0000 0020 0008 0008 00001005 020a0000 00000000 <ts8>        3e80000000000000
FREE_BIND_ADDR ACK (subtype=1008, corr=0x00001005):
  444c4e4b 0001 0020 0008 1008 00001005 020a0000 00000000 <ts8>        0000000000000000
```

Format L（40B）对照样本（`rst=0, proto=1(TCP), port=16000, family=0, ip=192.4.4.48`）：

```text
00000000 00000000 00000001 00000000 0000 3e80 00 000000 c0040430 000000000000000000000000
```

---

## 5. 真机 dopra TCP 模式联测指引与常见故障判别

1. **启动独立 Mock CSG**：
   - 在已应用 TCP 传输补丁的环境设置 `export SWP_CSG_TRANSPORT=tcp`，启动 `demo/cmd/csgserver`（可指定 `--bind-begin 16000 --bind-end 17199`，或由 Agent `MOCK_SERVER` + `EgressProxy` 透明接管）。
2. **故障判别**：
   - **客户端报 `"Invalid protocol 1"`**（`csg_client.c:2056`）：被测进程尚未包含 TCP 传输相关平台补丁，非 mock 缺陷；
   - **客户端报 `"Csg get bind addr ack return unsuccess"` 且错误码形如 `port << 16`**（如申请到 `16000` 却打印 `0x3E800000`）：被测进程按现网代次 **Format S** 解析而 mock 发了 Format L，在 `demo/cmd/csgserver` 切换 `--bind-ack-format short`（或 `ExecuteReplayReq.BindAckFormat = "short"`）重试即可。
3. **联测验收标准**：
   - SUT 成功申请端口并监听，mock 事件/monitor 中出现 `tcp://ipv4:<ip>:<port>` 的 `PUB` 记录；
   - 调用方（或 `ReplayExecutor`）经动态发现/解析调用成功；
   - SUT 退出时可见 `FREE_BIND_ADDR` 且断连回收后 `AllocatedBindPorts` 归零。
4. **已知边界**：`SESSION_ID_GET`（subtype `6`，FRPC 用）与服务端主动推送 `PUB_UPDATE`/`SUBER_QUIT` 暂未在 `MockCSGServer` 实现，联测遇阻时按需单独立项。

---

## 6. dopra 源码索引（相对 `DOPRA DDM/DOPRA_DDM_DEV/`）

| 内容 | 源码位置 |
|---|---|
| CSG 控制消息 subtype 枚举（`7/8/1007/1008`） | `src/dophi/csg/base/csg_base/include/dopra/csg_comm.ph:60-86` |
| `GET`/`FREE_BIND_ADDR` 消息结构体 | `csg_comm.ph:247-268` |
| `RPC_TRANSPORT_TCP=1 / MESH=4` | `src/dophi/cros/base/cros_base/include/cros_base.h:75,78` |
| `RPC_TCP_ADDR_S` / `CROS_BIND_ADDR_S` / `RPC_SOCK_FAMILY_AFNET=0` | `src/dophi/cros/base/cros_base/include/cros_typedef.h:340,352-364,483-493,610-613` |
| 服务端 `GET_BIND_ADDR` 处理 | `src/dophi/csg/server/csg_server/src/csgs_dlink_adapt.c:538-584` |
| 服务端 `FREE_BIND_ADDR` 处理 | `csgs_dlink_adapt.c:587-628` |
| 顺序分配游标算法与释放语义 | `src/dophi/csg/server/csg_server/src/csg_server.c:642-688` |
| 端口池范围注入（`10000+userId×1200`） | `csg_server.c:698-730`（来源 swp `RpcCfgParser.cpp:104-120`） |
| 客户端断连回收端口 | `csg_server.c:270-292` |
| 客户端 `GET/FREE` 收发与字节序 | `src/dophi/csg/client/csg_client/src/csg_client.c:2016-2153` |
| dlink 应答结构体零填与拷贝容错 | `ddm_dlink.c:1540-1568` (`DDM_DlinkSyncRspMsgChange`) |
