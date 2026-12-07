# RPC 离线回放与 CSG / `dophi_mesh` 跨传输回归操作指南

- **文档编号**：`03-rpc-replay-operations-guide.md`
- **文档版本**：v1.0.0
- **编制日期**：2026-12-07
- **归属阶段**：阶段四：交付验证与运维指南
- **关联基线**：[`ADR-21`](../05-adr/21-csg-aware-agent-service-discovery-and-replay-mock-adr.md)、[`ADR-31`](../05-adr/31-rpc-replay-end-to-end-audit-and-production-readiness-adr.md)、[`ADR-34`](../05-adr/34-runtime-service-instance-naming-convention-adr.md)、[`03-csg-bind-addr-protocol-reference.md`](../07-references/03-csg-bind-addr-protocol-reference.md)

---

## 1. 适用范围与核心边界

本手册面向已完成 RPC 调用录制（[`调用采集`](/record)）并准备在验证环境开展**离线回放与防劣化回归**的一线研发与测试人员，重点覆盖 `dophi_mesh` 业务进程向 `tcp://` 收敛的跨传输回放流程、CSG 控制面寻址机制与四档仿真策略选型。

### 1.1 数据面统一收敛至 IPv4 `tcp://`

按平台架构边界，Agent 回放执行器（[`pkg/replay/executor.go`](../../pkg/replay/executor.go#L249-L320)）仅通过 IPv4 TCP 拨号注入入站请求，并在发送前调用 `NormalizeFrameTransportForTCP` 将录制报文头中的传输协议字段 `ucProtocol` 从 `4 (Mesh)` 原地归一化为 `1 (TCP)`（数据库落盘的原始录制报文保持 `ucProtocol = 4` 不可变）。

因此，**使用 `dophi_mesh` 开发的被测进程（SUT）在验证环境开展回放前，必须同时满足双向 `tcp://` 就绪条件**：

| 方向 | 要求 | 未满足时的系统表现 |
| :--- | :--- | :--- |
| **入站侧（被测服务被注入）** | 验证环境被测进程必须开启 **IPv4 TCP 监听端口**，且平台纳管进程具备 `listen_port > 0`。 | 非 `CLIENT_INJECT` 策略在兼容性预检（[`compatibility.go`](../../internal/server/diff/compatibility.go#L74-L77)）直接返回 `400`；`CLIENT_INJECT` 若在 CSG 中仅发现 `dophi_mesh://` 实例，会返回 `422 CSG_DATAPLANE_MESH_UNSUPPORTED`。 |
| **出站侧（被测服务调下游）** | 被测进程需允许订阅并调用 **`tcp://`** 协议的下游实例（用于承接 Agent 的本地 Mock 下游）。 | 即使通过 `MOCK_SERVER` 改写或 `PUB_STUB` 发布 `tcp://` 桩地址，若被测进程客户端拒绝建连 TCP，下游调用将无法命中 Mock。 |

---

## 2. 环境与资产前置检查（Checklist）

在发起回放任务前，请逐项确认以下条件：

| 序号 | 检查项 | 操作位置与要求 | 未满足时的影响 |
| :--- | :--- | :--- | :--- |
| 1 | **契约 `.pb` 已激活** | 在 **「契约入库流水线」**（`/proto-pipeline`）确认相关服务的 Proto 描述集处于 `ACTIVE` 状态；若 CSG 64B 运行期名（如 `<ShortServiceName>-<InstanceName>`）与 `.proto` 全限定名不一致，需在服务目录补充 `proto_service_name` 映射（见 [`ADR-34`](../05-adr/34-runtime-service-instance-naming-convention-adr.md)）。 | Layer 2 语义比对退化为原始字节比对（`<raw_bytes>`），无法展示 Proto 字段级 Diff，也无法按字段路径消噪。 |
| 2 | **架构进程蓝图对齐** | 在 **「架构元素」**（`/architecture`）或 **「现网发现」**（`/discovery`）确认来源录制进程与目标被测进程归属同一 `ArchProcess`（或目标进程完整承载所选调用涉及的全部模块）。 | 跨进程同构兼容性校验返回 `400`。 |
| 3 | **特权 Agent 就绪** | 在验证机以 `root` 或具备 `CAP_BPF + CAP_NET_ADMIN + CAP_PERFMON + CAP_SYS_PTRACE` 启动 `code-contract-agent`（可用 `./code-contract-agent --doctor` 自检）。若宿主机 `csg_server` 不在默认 `31800~31900` 端口段，启动时务必传入 `--csg-addr <ip>:<port>`（或环境变量 `CONTRACT_AGENT_CSG_ADDR`）。 | 缺少内核特权时无法挂载 eBPF 出站拦截；未配置非常规 CSG 端口会导致 Agent 无法自动定位 `csg_server`。 |
| 4 | **拥有可重放录制素材** | 在 **「调用采集」**（`/record`）完成停录，确认批次内含 `direction = INGRESS` 且 `is_replayable = true`（未截断 `is_truncated = false`，且 `exchange_type` 不为 `REQ_ONLY` / `RSP_ORPHAN` / `MNG`）的记录；若需隔离下游，同批次应包含该进程的成对 `EGRESS` 记录。 | 不可重放或截断记录会在创建任务时返 `400`；缺少 `EGRESS` 基线会导致出站调用触发 `MOCK_MISS`。 |

---

## 3. `csg_server` 地址如何发现与被测进程如何感知

验证环境无需修改业务进程代码或业务进程配置中的 `csg_server` 地址。控制面发现与数据面劫持由 Agent 与 eBPF 协同完成：

### 3.1 Agent 如何定位宿主机 `csg_server`（4 级优先级）

[`internal/agent/csg/locate.go`](../../internal/agent/csg/locate.go#L60-L120) 按如下优先级自动定位候选 `csg_server` 端点：

1. **显式参数**：重放请求中传入的 `csg_addr`，或 Agent 启动参数 `--csg-addr <ip>:<port>`（支持逗号分隔多端点）；
2. **环境变量**：`CONTRACT_AGENT_CSG_ADDR`；
3. **现网长连接反查**：扫描 `/proc/net/tcp` 中 `ESTABLISHED` 状态且远端端口位于 **`[31800, 31900]`** 的连接；
4. **本地监听探测**：扫描 `/proc/net/tcp` 中 `LISTEN` 状态且本地端口位于 **`[31800, 31900]`** 的端口。

> [!TIP]
> 若你的 `csg_server` 监听在 `31800~31900` 区间内，Agent 可零配置自动识别；若监听在其他端口（例如自定义端口 `28800`），启动 Agent 时指定 `--csg-addr 127.0.0.1:28800` 即可。

### 3.2 被测进程如何获知 Mock / Stub 地址

```mermaid
flowchart LR
    subgraph PUB_STUB["PUB_STUB 模式（下游停机缺席）"]
        A1["Agent"] -->|"1. 校验 Sub==0 后 PUB tcp://127.0.0.1:MockPort"| CSG["真实 csg_server"]
        SUT1["被测进程 (照常连真实 CSG)"] <-->|"2. dlink 订阅获取 tcp:// 桩地址"| CSG
        SUT1 -->|"3. 下游 TCP 请求"| Mock1["Agent 本地 MockServer"]
    end

    subgraph MOCK_SERVER["MOCK_SERVER 模式（全隔离沙箱）"]
        SUT2["被测进程 (按原配置连真实 CSG)"] -->|"1. connect(csg_server)"| BPF["eBPF cgroup/connect4"]
        BPF -->|"2. 重定向并记录 NAT origIP:origPort"| EP["EgressProxy"]
        EP -->|"3. 命中 31800~31900 或 csg_addr"| MockCSG["进程内 MockCSGServer (Mesh->TCP 改写)"]
        SUT2 -->|"4. 拿到 tcp:// 后发起下游请求"| EP
        EP -->|"5. ModeReplayMock 命中 ScopedMockMatcher"| Mock2["返回录制响应 (0 字节外泄)"]
    end
```

1. **`PUB_STUB` 模式**：被测进程照常连接真实 `csg_server`。Agent 预绑定本地随机 TCP 端口 `127.0.0.1:<MockDataPort>`，对所有下游服务执行前置 `Sub == 0` 门禁检查通过后，主动向真实 `csg_server` 发送 `PUB` 注册 `tcp://ipv4:127.0.0.1:<MockDataPort>`，由真实 `csg_server` 推给被测进程。任务结束（完成/取消/`/purge`/失联超时/退出信号）时自动执行 `UNPUB` 清理；严禁向真实 CSG 发送 `GET_BIND_ADDR` / `FREE_BIND_ADDR`。
2. **`MOCK_SERVER` 模式**：被测进程依然按原配置连向真实 `csg_server`。
   - 内核态 eBPF `cgroup/connect4`（[`pkg/ebpf/bpf/cros_probe.c`](../../pkg/ebpf/bpf/cros_probe.c#L255-L339)）拦截已 `ARMED` 目标 PID 发起的 TCP `connect()`，将连接透明重定向至本机 `127.0.0.1:<EgressProxyPort>`，并在 NAT Map 记录原始目的 `origIP:origPort`；
   - `EgressProxy` 在 `ModeReplayMock` 下反查 NAT，只要 `origPort` 落在 `[31800, 31900]` 或 `origIP:origPort` 匹配 Agent 解析出的 `csg_addr`（[`http_server.go`](../../internal/agent/server/http_server.go#L942-L956)），即通过 `SetCSGHandler` / `tryHandleCSGConn` 将连接直接交由进程内 `MockCSGServer.ServeConn` 处理，**对真实 `csg_server` 零连接泄漏**；
   - `MockCSGServer` 默认启用 `EnableMeshToTCPRewrite(true)`，自动将 `dophi_mesh://` 改写为 `tcp://` 返回给被测进程；后续被测进程发往这些下游地址的 TCP 请求再次经过 eBPF + `EgressProxy`，被 `ScopedMockMatcher` 拦截并返回录制响应。

### 3.3 入站拨号目标地址优先级

Agent 向被测进程注入入站请求时（[`pkg/replay/executor.go`](../../pkg/replay/executor.go#L249-L262)），按以下优先级确定拨号地址：
1. `MOCK_SERVER` 模式下观察到被测进程向沙箱 `MockCSGServer` 发送 `PUB` 后动态解析出的 `ip:port`；
2. `CLIENT_INJECT` 模式下向真实 `csg_server` 发送 `SUB` 解析到的 `tcp://ip:port`；
3. 目标进程在平台纳管登记的静态端口 `127.0.0.1:<EffectiveListenPort>`。

---

## 4. CSG 仿真策略选型矩阵与标准操作顺序

### 4.1 四档策略选型矩阵

| 策略 (`csg_strategy`) | 适用场景 | 是否需停下游 | 是否强制 `ARMED` + 重启 | 核心机理与门禁红线 |
| :--- | :--- | :--- | :--- | :--- |
| **`PUB_STUB`** | 验证环境**仅拉起单个被测进程**、下游全部停机缺席（**最推荐给已可订阅 `tcp://` 的 `dophi_mesh` 进程**） | **是**（必须全部离线） | 仅需放行/配合回放环境（无需依赖 `MOCK_SERVER` 劫持 `dlink`） | 前置 `Sub == 0` 门禁防抢占；若任一下游在线立即返 `409 CSG_SERVICE_ALREADY_PUBLISHED`。 |
| **`MOCK_SERVER`** | 下游在现网在线不能停、不能污染真实 CSG，或原始服务为 `dophi_mesh://` 需隔离改写为 `tcp://` | 否 | **是**（必须先 `ARMED` 再重启） | `EgressProxy` 拦截新建 `dlink` 连接交由 `MockCSGServer`，0 字节外泄；注意旧 `dlink` 长连接时序边界（见 §4.3）。 |
| **`CLIENT_INJECT`** | 验证环境整套链路在线、被测进程使用动态监听端口且发布 `tcp://` | 否（全链路联调） | 视是否拦截出站而定（有下游 Mock 或具备 eBPF 特权时需 `ARMED`） | Agent 向真实 CSG `SUB` 解析实时 `tcp://ip:port` 后直连注入并 `UNSUB`；纯 `dophi_mesh://` 返 `422`。 |
| **`PASSTHROUGH`** | 静态端口直连服务，无需干预 CSG 控制面，仅通过 `EgressProxy` 按历史 `IP:Port` 拦截出站 | 否 | 具备 eBPF 能力或带 `EgressMocks` 时需 `ARMED` | Agent 直连 `EffectiveListenPort` 注入，由 `EgressProxy` 拦截已知下游端口流量。 |

---

### 4.2 操作流程 A（最推荐给 `dophi_mesh` 进程单点回归）：`PUB_STUB` 孤立回放

适用于：**被测进程已开启入站 TCP 监听且可订阅 `tcp://` 下游，验证机可停掉真实下游进程**。

1. **停掉验证环境真实下游进程**：确保目标进程依赖的下游服务在真实 `csg_server` 上的在线实例数为 `0`（避免触发 `409 CSG_SERVICE_ALREADY_PUBLISHED`）。
2. **启动被测进程**：确保被测进程已开启 IPv4 TCP 监听，且正常连接到真实 `csg_server`。
3. **确认 Agent 与目标进程就绪**：
   - 在 **「Agent 与进程」**（`/agents`）确认验证机 Agent 在线，目标进程已关联到同构 `ArchProcess` 且 `listen_port > 0`；
   - 若 `csg_server` 不在 `31800~31900` 端口段，确认 Agent 启动时已携带 `--csg-addr <ip>:<port>`（或在创建任务表单填写 `csg_addr`）。
4. **发起回放任务（任选其一）**：
   - **批量回归**：进入 **「防劣化回归」**（`/replay`）→ 点击 **「+ 创建同构重放任务」** → 选择来源录制批次并勾选 `INGRESS` 请求 → 选择目标验证进程 → **CSG 策略选择 `PUB_STUB`** → 提交执行。
   - **单条因果闭包调试**：进入 **「调用链分析」**（`/call-chains`）→ 选中目标 `INGRESS` 记录打开单条重放抽屉 → 策略选择 `PUB_STUB` 发起。
   - **黄金用例脱机回归**：进入 **「黄金用例库」**（`/golden-suites`）→ 点击 **「立即脱机回归」** → 选择目标 Agent 与 `PUB_STUB`。
5. **等待结果与确认零残留**：任务完成后查看双层 Diff 报告；Agent 在任务退出时自动对注册过的桩执行 `UNPUB`，真实 `csg_server` 零残留。

---

### 4.3 操作流程 B（下游在线不可停 / 完全隔离真实 CSG）：`MOCK_SERVER` 沙箱回放

适用于：**下游服务在线且不能停机，或者需要完全隔离真实 `csg_server` 进行沙箱回归**。

1. **在控制台执行待命预挂 (`ARMED`)**：进入 **「Agent 与进程」**（`/agents`），挂载目标 `ArchProcess` 并开启待命预挂（`ARMED`），让宿主机挂载 `cgroup/connect4` 与 `EgressProxy`。
2. **在 `ARMED` 之后重启一次被测进程**：确保被测进程新建的出站连接与 CSG `dlink` 连接均经过 `cgroup/connect4` → `EgressProxy`（否则回放预检会触发 `409 NEED_RECONNECT`）。
3. **发起 `MOCK_SERVER` 回放**：在 `/replay`、`/call-chains` 或 `/golden-suites` 创建回放任务时，将 **CSG 策略选为 `MOCK_SERVER`**。
4. **⚠️ 必读运行期时序边界（`dlink` 存量长连接）**：
   - 按 [`pkg/ebpf/egress_proxy.go`](../../pkg/ebpf/egress_proxy.go#L426-L429) 与 [`ADR-31`](../05-adr/31-rpc-replay-end-to-end-audit-and-production-readiness-adr.md#L118-L119) 实现，`EgressProxy` 仅在回放执行期（`ModeReplayMock`）接收**新建的 CSG `dlink` TCP 连接**时，才会切入进程内 `MockCSGServer`。
   - 如果被测进程在启动时即与真实 `csg_server` 建立了持久化 `dlink` 长连接且回放期间不重连，该旧连接不会自动重路由到 `MockCSGServer`：
     - 若从真实 `csg_server` 订阅到的下游实例是 `tcp://`，数据面请求仍会被 `EgressProxy` 拦截至 `ScopedMockMatcher`（零外泄）；
     - 若真实 `csg_server` 上在线下游**仅注册了 `dophi_mesh://`**，而旧 `dlink` 未重连到 `MockCSGServer`，被测进程会拿到 `dophi_mesh://` 并尝试走共享内存（绕过 TCP `EgressProxy`）。
   - **处置建议**：若下游仅注册 `dophi_mesh://` 且被测进程不会在回放期重连 CSG，请优先采用 **操作流程 A（停掉下游 + `PUB_STUB`）**。

---

### 4.4 其他入口与策略补充

- **`CLIENT_INJECT`（在线动态 TCP 端口联调）**：适合整套服务在线、被测进程向真实 CSG 注册了 `tcp://` 动态端口的场景；若目标进程出站需 Mock 隔离，仍须先 `ARMED` 并重启一次。
- **`PASSTHROUGH`（静态直连）**：适合无 CSG 动态寻址的纯静态端口进程；若目标进程具备历史出站 Mock，仍须先 `ARMED` 并重启一次。
- **CI/CD 自动化门禁**：可在 **「CI 回归门禁」**（`/ci-gates`）或流水线调用 `POST /api/gates/evaluate`（携带 `csg_strategy`、`target_arch_process_id` 与共享 `env_agent_id`）触发阻塞式回归卡点。

---

## 5. 结果判读、故障定位与离线消噪（`Rediff`）

1. **全序裁决优先级**：每条明细与任务级状态严格按 **`ERROR > TIMEOUT > MOCK_MISS > FAILED > PASS`** 聚合（Fail-Closed，绝不将异常或未回包判为 `PASS`）。
2. **报告抽屉排障路径**（在 `/replay` 点击任务行进入报告抽屉）：
   - **`MOCK_MISS`**：表示被测进程发起了基线中不存在的新下游调用，或请求字段变化导致未命中录制规则（`EgressProxy` 已静默拦截，0 字节外泄）。在抽屉中查看 **「MockTrace 命中/未命中时序追踪」** 定位缺失的服务与方法。
   - **`FAILED`**：查看 Layer 1 协议头断言（`failed_layer = 1`）与 Layer 2 Protobuf 字段级 Diff 表（`MODIFIED` / `ADDED` / `REMOVED`），结合基线与实际报文四段解剖对比差异。
   - **架构漂移告警（`ViolationCount > 0`）**：核对实测出站调用 `observed_egress_calls`，确认是否存在未在架构依赖中声明的私自跨服务调用。
3. **离线重算消噪（`Rediff`）**：
   - 若确认部分字段差异为合法动态噪音（如服务端时间戳、随机 `trace_token`），无需重新发起网络注入，直接在报告抽屉点击 **「离线重算双层 Diff」**（`POST /api/replay-tasks/:id/rediff`）填入 `extra_ignore_paths`，系统将基于已落盘的 `RawActualPacket` 重算结果；
   - `Rediff` 仅对 `PASS` / `FAILED` 条目生效，已有的 `ERROR` / `TIMEOUT` / `MOCK_MISS` 异常态原样保留，不会被误翻为 `PASS`。

---

## 6. 常见报错与排查速查表

| 状态码 / 报错标识 | 常见原因 | 排查与处置方式 |
| :--- | :--- | :--- |
| **`400` 目标进程为纯客户端无监听端口** | 选用的目标进程 `EffectiveListenPort <= 0`，且策略不是 `CLIENT_INJECT`。 | 在验证环境为被测进程开启 IPv4 TCP 监听，并在平台同步/配置 `listen_port > 0`。 |
| **`400` 包含不可重放或截断报文** | 勾选记录中存在 `is_truncated = true`、`REQ_ONLY`、`RSP_ORPHAN` 或 `MNG` 帧。 | 在 `/replay` 创建列表仅勾选 `is_replayable = true` 的完整成对 `INGRESS` 记录。 |
| **`400` 目标进程未承载全部功能模块** | 源进程与目标进程 `ArchProcessID` 不同，且目标进程未包含请求所需的模块。 | 在 `/architecture` 或 `/discovery` 将目标进程绑定到正确的同构 `ArchProcess`。 |
| **`409 WAITING_PROC`** | Agent 在宿主机未扫描到匹配的运行中进程（端口或 `CmdPattern` 不匹配）。 | 确认被测进程已在验证机启动，核对监听端口、`CmdPattern` 与 `RootPath`。 |
| **`409 PROCESS_NOT_ARMED`** | 需要 eBPF 出站拦截，但目标进程尚未执行待命预挂（`ARMED`）。 | 在 `/agents` 对目标进程执行 **Arm 待命预挂**，并重启一次目标进程后再发起回放。 |
| **`409 NEED_RECONNECT`** | 被测进程存在未经过 `EgressProxy` 的存量出站 TCP 长连接。 | 在 `ARMED` 生效后**重启一次被测进程**，清除存量直连长连接。 |
| **`409 CSG_SERVICE_ALREADY_PUBLISHED`** | 使用 `PUB_STUB` 时，真实 `csg_server` 上仍有对应下游的在线实例（`Sub > 0`）。 | 停掉验证机上的真实下游进程使 `Sub == 0`，或改用 `MOCK_SERVER` 策略。 |
| **`422 CSG_DATAPLANE_MESH_UNSUPPORTED`** | 使用 `CLIENT_INJECT` 时，目标服务在 CSG 仅注册了 `dophi_mesh://`，无 `tcp://` 实例。 | 为被测进程开启入站 TCP 监听并注册 `tcp://`（或改用 `PUB_STUB` / `MOCK_SERVER`）。 |
| **`MOCK_MISS` / 下游超时** | 录制批次缺少对应 `EGRESS` 记录，或请求参数变更未命中匹配规则，或被测进程无法连入 `tcp://` Mock。 | 检查录制批次是否包含同批 `EGRESS` 流量、确认源头消噪规则未误删下游调用，并核实被测进程支持订阅 `tcp://`。 |
| **`MOCK_SERVER` 未劫持到 `csg_server`** | `csg_server` 端口不在 `31800~31900` 且未配 `--csg-addr`，或进程复用了启动时的旧 `dlink` 长连接。 | 启动 Agent 时显式传入 `--csg-addr <ip>:<port>`；若下游纯 Mesh 且进程不重连 CSG，改用流程 A（停下游 + `PUB_STUB`）。 |
