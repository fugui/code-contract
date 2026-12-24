# RPC 离线回放实操指南

- **文档编号**：`03-rpc-replay-operations-guide.md`
- **文档版本**：v2.3.1（2026-12-18 校准 Agent 认领码及事件注入授权操作）
- **编制日期**：2026-12-08（2026-12-17 修订：补充回放前风险预检、异常冷路径基础设施兜底 Mock、单进程 Mock 隔离边界与非 RPC 侧通道限制、零出站超时排查及任务级超时预算说明）
- **归属阶段**：阶段四：交付验证与运维指南
- **关联基线**：[`ADR-21`](../05-adr/21-csg-aware-agent-service-discovery-and-replay-mock-adr.md)、[`ADR-31`](../05-adr/31-rpc-replay-end-to-end-audit-and-production-readiness-adr.md)、[`ADR-34`](../05-adr/34-runtime-service-instance-naming-convention-adr.md)、[`ADR-37`](../05-adr/37-tenant-environment-binding-and-live-dial-target-adr.md)、[`03-csg-bind-addr-protocol-reference.md`](../07-references/03-csg-bind-addr-protocol-reference.md)

---

## 开始前 30 秒速览

已有空闲且配置就绪的团队测试 Agent 时，登录后直接从第 4.3 节选择仿真策略。无需重复安装、登记或输入认领码。只有涉及契约事件注入的重放才需核对文末的授权条件。

首次搭建验证环境共 **4 步**。

| 步骤 | 要做什么 | 在哪操作 |
| :--- | :--- | :--- |
| **第 1 步** | **下载 Agent**：获取 `code-contract-agent` 可执行文件 | 目标验证机终端 或 平台页面 |
| **第 2 步** | **配权限并启动 Agent**：用 `sudo` 运行，或一次 `setcap` 后免 `sudo` 运行 | 目标验证机终端 |
| **第 3 步** | **开启 TCP 传输开关**：在本地启动脚本增加 **`export SWP_CSG_TRANSPORT=tcp`** 并重启租户环境 | 目标验证机启动脚本 |
| **第 4 步** | **平台界面操作**：登记 Agent → 挂载/按需预挂进程 → 选环境与策略 → 发起回放看报告 | 平台 Web 控制台 |

> [!NOTE]
> **发起前确认两份基础资产**：
> 1. **已有录制素材**：在 **「调用采集」**（`/record`）完成停录的批次（含可重放的 `INGRESS` 记录），或在 **「黄金用例库」**（`/golden-suites`）已有套件；
> 2. **契约 `.pb`（可选但推荐）**：在 **「契约入库」**（`/proto-pipeline`）确认服务处于 `ACTIVE` 状态，即可查看 Protobuf 字段级 Diff（未激活仍可执行回放，仅退化为原始报文对比）。

---

## 第 1 步：下载 `code-contract-agent`

任选以下一种方式将 `code-contract-agent` 放到目标验证机（Linux `amd64`）：

### 方式 A：在验证机终端直接拉取（推荐）

```bash
curl -fsSL "<平台地址>/contract/api/agent/download" -o code-contract-agent && chmod +x code-contract-agent
```

### 方式 B：从浏览器下载后上传

1. 登录平台，进入左侧菜单 **「Agent 与进程」**（`/agents`）；
2. 切换到 **「📥 Agent 下载与接入说明 (INSTALL)」** 标签页；
3. 点击 **「📥 浏览器直接下载 (Linux amd64)」**；
4. 上传到目标验证机后赋予执行权限：

```bash
chmod +x code-contract-agent
```

---

## 第 2 步：配置权限并启动 Agent

Agent 需要 Linux eBPF 内核能力才能拦截出站调用并挂载本地 Mock，启动前先做一次自检，再选择 `sudo` 或免 `sudo` 方式运行。

### 2.1 启动前体检（推荐）

```bash
sudo ./code-contract-agent --doctor
```

确认以下 6 项均显示 `[✓]`：
- `[1/6]` Linux 操作系统
- `[2/6]` 内核版本 `>= 5.8`
- `[3/6]` Capabilities / `sudo` 特权完整
- `[4/6]` `/proc`、`/sys/fs/bpf` 与 `tracefs` 真实读权限就绪（TCP 入站 `syscall tracepoint` 必需）
- `[5/6]` Cgroup v2 挂载路径就绪（`connect4`/`sock_ops` 出站劫持必需）
- `[6/6]` Pub/Sub 契约事件通道就绪（只读连接 `@broker_ns<uid>` 握手与 `0x8003` 解析通过，零真实事件发送；异常时仍可降级启用纯 RPC 回放，仅拦截含契约事件注入的任务）

### 2.2 启动方式（二选一）

#### 方式 A：直接 `sudo` 启动（推荐）

```bash
sudo ./code-contract-agent \
  --listen 0.0.0.0:9091 \
  --allow-ips "<平台主控IP>,127.0.0.1"
```

#### 方式 B：一次性 `setcap` 授权完整 5 项能力后启动（仅在禁止 `sudo` 时使用）

- Agent 启动默认开启全量权限门禁（`--require-caps=true`），缺基础能力或 `tracefs` 不可读都会打印原因并**直接退出**，防止静默失效；
- **同 network namespace 部署**：需 `cap_net_admin,cap_sys_ptrace,cap_perfmon,cap_bpf,cap_dac_read_search=ep`（`cap_dac_read_search` 用于读取 `0700` `tracefs` 下的 syscall tracepoint id）；
- **跨容器 / 跨 network namespace 拨号 `@broker_ns<uid>`（调用 `setns`）**：额外需要 `cap_sys_admin`。

```bash
# 非 root 完整 5 项能力集；如需跨 netns 拨号请追加 cap_sys_admin
sudo setcap 'cap_net_admin,cap_sys_ptrace,cap_perfmon,cap_bpf,cap_dac_read_search=ep' ./code-contract-agent

# 如需跨 netns 拨号 @broker_ns<uid>：
# sudo setcap 'cap_net_admin,cap_sys_ptrace,cap_sys_admin,cap_perfmon,cap_bpf,cap_dac_read_search=ep' ./code-contract-agent

# 2. 授权完成后，普通用户常驻启动
./code-contract-agent \
  --listen 0.0.0.0:9091 \
  --allow-ips "<平台主控IP>,127.0.0.1"
```

### 2.3 常用参数速查

| 参数 | 对应环境变量 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `--listen` | — | `0.0.0.0:9091` | Agent HTTP 管控监听地址与端口 |
| `--allow-ips` | `CONTRACT_AGENT_ALLOW_IPS` | 见[启动默认值](../../cmd/agent/main.go) | 部署时填实际的平台主控 IP 或 CIDR，多个值用逗号分隔 |
| `--claim-code` | `CONTRACT_AGENT_CLAIM_CODE` | 空 | 选填。启用后在登记 Agent 时填写匹配值 |
| `--csg-addr` | `CONTRACT_AGENT_CSG_ADDR` | 自动探测 | 当 `csg_server` 不在 `31800~31900` 端口段时显式指定 `<ip>:<port>`（支持逗号分隔） |
| `--root-path` | `CONTRACT_AGENT_ROOT_PATH` | 空 | 可选，同机多租户环境下限定该 Agent 仅过滤某个租户根路径前缀 |
| `--require-caps` | — | `true` | 启动时强制校验完整 eBPF、`tracefs` 读权限与 `cgroup2`，不满足直接报错退出；仅本地排障可显式传 `--require-caps=false` |

### 2.4 确认主控可以访问 Agent

检查启动日志中的监听地址，确认白名单包含主控实际来源。日志显示认领码校验“未启用”时，登记页的认领凭证留空。只有显式配置过认领码时才填写对应值。启动日志只显示启用状态，无需从日志寻找或复制密钥。

---

## 第 3 步：在本地启动脚本中设置 `SWP_CSG_TRANSPORT=tcp`（关键步骤）

> [!IMPORTANT]
> **为什么必须设置这一步？**
> 平台离线回放统一通过 IPv4 `tcp://` 通道向被测进程注入请求并承载下游 Mock。如果业务进程仍以默认的 `dophi_mesh://` 运行，在页面上**无论选择哪一种仿真策略**，发起回放都会被直接拦截并返回 `422 CSG_DATAPLANE_MESH_UNSUPPORTED`。

### 3.1 在本地启动脚本中加入环境变量

- **持久化配置（推荐）**：打开你当前验证环境的启动脚本（例如单租户环境下的 `start.sh` 或环境初始化脚本，确保在拉起 `DophiServer` 与被测业务进程之前生效），加入一行：

```bash
export SWP_CSG_TRANSPORT=tcp
```

- **临时单次验证**：也可以先在当前终端执行 `export SWP_CSG_TRANSPORT=tcp`，再在同一个终端中启动你的租户环境脚本。

### 3.2 重启你的租户环境

> [!CAUTION]
> **多租户共用宿主机运维红线**：
> 停启环境时，**必须使用当前租户的单租户停栈/启栈脚本**，**严禁执行整机断电或全局关机脚本**，避免影响同机其他租户的运行环境。

### 3.3 确认开关已生效

重启完成后，用以下任一方式确认被测进程已切换至 `tcp://`：

1. **查看进程启动日志**：`DophiServer` 日志中出现：
   ```text
   CSG register protocol: 1 (SWP_CSG_TRANSPORT=tcp)
   ```
2. **在平台页面确认**：进入 **「现网发现」**（`/discovery`），确认目标服务的注册实例地址已变为 `tcp://ipv4:<ip>:<port>`（不再是 `dophi_mesh://`）。

> [!NOTE]
> **前置库依赖自检与一键回滚**：
> - `SWP_CSG_TRANSPORT=tcp` 依赖运行库 `libdophicros.so` 已包含 `cros_tcpadapter` 组件（K7 修复包）。如怀疑环境缺包，可执行以下命令核验（有输出即表示支持）：
>   ```bash
>   nm <租户目录>/lib/3rd/dopra/libdophicros.so | grep -E 'rpcTcpModInit|RPC_TcpAdaptSelfStart'
>   ```
> - 若开启开关后出现服务 Publish 失败（如 `CrosModInit unsuccess` 或 `The tcp adapt init hook is not registered`），说明当前运行库尚未合入 `cros_tcpadapter`。此时删除启动脚本中的 `export SWP_CSG_TRANSPORT=tcp`（或执行 `unset SWP_CSG_TRANSPORT`）并用单租户脚本重启，即可立即恢复原状，同时联系平台侧补齐 `cros_tcpadapter`。

---

## 第 4 步：在平台界面操作（登记、预挂、选策略、发起回放）

### 4.1 登记 Agent

1. 进入左侧菜单 **「Agent 与进程」**（`/agents`）；
2. 切换到 **「我的私有 Agent (PRIVATE)」**（如果是团队公共验证机，管理员可切到 **「团队公共 Agent (SHARED)」**）；
3. 点击 **「+ 登记我的私有 Agent」**，填写弹窗：
   - **Agent 唯一名称**：自定义标识，例如 `my-dev-agent-01`；
   - **HTTP 管控端点**：填写 `http://<验证机IP>:9091`；
   - **私有 Agent 认领凭证**默认留空，已启用时按第 2.4 节填写。
4. 点击 **「登记并探活」**，确认 Agent 状态显示在线且内核特权已就绪。

### 4.2 挂载被测进程并按需激活 `ARMED`

1. 在 **「Agent 与进程」**（`/agents`）选中刚登记的 Agent，点击 **「⚡ 批量挂载架构进程」**，将被测进程关联到对应的标准架构进程；
2. 根据你是否需要 Mock 下游，决定是否开启 `ARMED`：
   - **仅直连调试、不需要 Mock 下游**：保持默认即可，无需重启被测进程；
   - **需要拦截并 Mock 下游**（选择 `MOCK_SERVER`，或回放期间依赖本地下游 Mock）：
     1. 在进程列表中将该目标进程激活为 **`ARMED`**（待命预挂）；
     2. **关键顺序**：`ARMED` 生效后，**必须用单租户脚本重启一次被测进程**，让被测进程新建的出站连接经过 eBPF 代理（否则会触发 `409 NEED_RECONNECT`）。

### 4.3 按环境现状选择「CSG 控制面仿真策略」

| 你的验证环境现状 | 选择策略 | 操作要点 |
| :--- | :--- | :--- |
| **整套链路/下游都在线**，直接往被测进程发请求 | **`PASSTHROUGH`**（默认，推荐） | 系统自动通过运行时 CSG 寻址定位目标实例，无需手工配端口（`CLIENT_INJECT` 与其入站寻址能力一致）。 |
| **只想单起被测进程**，下游进程全部停掉 | **`PUB_STUB`** | 确保真实 CSG 上对应下游已全部离线（`Sub == 0`），Agent 会自动注册本地 TCP Mock 桩并在任务结束后自动清理。 |
| **下游在线不能停**，但绝不能让回放流量打到真实下游 | **`MOCK_SERVER`** | 务必先对目标进程开启 **`ARMED`** 并重启一次被测进程；Agent 在进程内沙箱拦截下游并零外泄返回录制响应。 |

> [!TIP]
> **同机多租户不用手动填端口**：一台机器上同时跑了多套租户环境时，只需在发起回放的表单里，从 **「目标运行环境 (CSG 控制面端点)」** 下拉框选中自己的租户环境，平台会自动实时解析对应环境的 IP 与动态端口。

### 4.4 发起回放（按场景三选一）

- **场景 A：批量离线回归（最常用）**
  1. 进入 **「防劣化回归」**（`/replay`），点击 **「+ 创建同构重放任务」**；
  2. 填写 **任务名称**，选择 **来源录制素材**、**源录制进程** 与 **重放同构目标运行进程**；
  3. 勾选要重放的 `INGRESS` 请求；
  4. 选择 **CSG 控制面仿真策略** 与 **目标运行环境 (CSG 控制面端点)**；
  5. 点击 **「启动同构重放与双层断言」**。
- **场景 B：黄金契约套件脱机回归**
  1. 进入 **「黄金用例库」**（`/golden-suites`），点击目标套件右侧的 **「脱机回归」**；
  2. 选择 **目标执行环境 Agent**、**CSG 控制面仿真策略** 与 **目标运行环境**；
  3. 点击 **「立即脱机回归」**。
- **场景 C：单条调用链快速调试**
  1. 进入 **「调用链分析」**（`/call-chains`），选中目标 `INGRESS` 调用记录打开单条重放抽屉；
  2. 选定目标环境与策略后直接发起单条回放。
- **补充（CI 门禁自动化）**：流水线可在 **「CI 回归门禁」**（`/ci-gates`）配置或调用 `POST /api/gates/evaluate` 触发阻塞式回归卡点。

> [!WARNING]
> **回放前风险预检、隔离边界与非 RPC 侧通道限制**：
> - 发起批量回放前，平台会自动调用 `GET /api/replay-tasks/preflight` 核验该录制批次是否存在被噪音规则丢弃的同步 `EGRESS` 记录或静态依赖冲突；若提示高风险缺口，建议取消对应业务服务的噪音规则后重新录制。
> - **隔离红线**：单进程 Mock 仅隔离下游 CROS RPC 出站流量，不隔离被测进程自身的内存状态机与内部副作用（回放请求会真实驱动目标进程状态机），**严禁指向生产进程或同时承担真实业务的共享进程**。团队公共 Agent 的 `SHARED` 只标识可见范围，重放应使用隔离的测试实例。写类或带状态机契约触发的残留状态可能走入异常分支，建议优先验证只读契约，或在 **「改参派生用例」** 中变异唯一键后再执行回放。
> - **异步契约事件通道（PUB/SUB）**：对于「CROS RPC 提交 + Dophi Pub/Sub 异步事件回调」的有状态接口（如 `WALRequestPeriodicScanA` + `MSC_PARA_EVENT` / `ESC_PARA_EVENT` + `WALGetResultPeriodicScanA`），单靠网络层 RPC Mock 无法触发异步事件推送。请先确保录制时启用了对应 `contract_event_bindings` 绑定并捕获了契约事件，在创建重放任务或单包闭包重放时勾选系统自动推荐的 **契约事件注入计划 (`EventInjectionPlan`)**，由 Agent 在前置 RPC 完成后通过纯 Go 客户端向目标租户 Broker 注入事件快照。若依赖的是未纳管的其他进程内共享内存通道且未配置事件绑定，则仍需由被测进程启用自身仿真桩或在独立环境做非 Mock 联调。

---

## 第 5 步：查看回放结果与离线消噪（`Rediff`）

1. 在 **「防劣化回归」**（`/replay`）点击任务行打开报告抽屉；
2. 状态裁决优先级固定为 **`ERROR > TIMEOUT > MOCK_MISS > FAILED > PASS`**（异常或未命中绝不会误判为通过）；
3. 常见结果处理方式：
   - **`MOCK_MISS`**：被测进程发起了录制素材里没有的下游调用，或请求参数变化未命中 Mock（平台已静默拦截，不会发送到真实下游）。任务的 `error_message` 会直接汇总未命中的 `service/operation@peer_addr ×N` 明细，也可在抽屉中查看 **「MockTrace 命中/未命中时序追踪」** 定位缺失的服务与方法；
   - **`FAILED`**：展开明细查看 Layer 1 协议头断言与 Layer 2 Protobuf 字段级 Diff（`MODIFIED` / `ADDED` / `REMOVED`）；
   - **合法动态字段消噪（无需重跑回放）**：如果差异只是时间戳、随机 `trace_token` 等动态字段，直接在报告抽屉点击 **「离线重算双层 Diff」**，填入额外忽略路径（如 `header.client_time, items[*].id`）即可基于已保存的实测回包立即重算（仅重算 `PASS` / `FAILED` 条目，已有 `ERROR` / `TIMEOUT` / `MOCK_MISS` 原样保留）。

---

## 第 6 步：常见问题排查速查表

| 页面报错 / 异常现象 | 常见原因 | 怎么解决 |
| :--- | :--- | :--- |
| **`422 CSG_DATAPLANE_MESH_UNSUPPORTED`** | 目标服务仍以 `dophi_mesh://` 运行，未开启 TCP 承载。 | 检查第 3 步是否已在启动脚本加入 `export SWP_CSG_TRANSPORT=tcp` 并重启租户环境；并用 `nm` 确认 `libdophicros.so` 已合入 `cros_tcpadapter`（K7）。 |
| **加了 `SWP_CSG_TRANSPORT=tcp` 后服务启动 Publish 失败（`CrosModInit unsuccess`）** | 运行库 `libdophicros.so` 缺少 `cros_tcpadapter` 组件。 | 用 `nm` 核验后联系平台侧补齐该库；如需先恢复环境，移除环境变量（`unset SWP_CSG_TRANSPORT`）并用单租户脚本重启即可。 |
| **Agent 报权限不足 / 预挂返 `503`** | 未以 `sudo` 启动，且二进制未授予 Linux Capabilities。 | 改用 `sudo` 启动，或执行第 2.2 节的 `sudo setcap ...` 后再普通用户启动，并用 `--doctor` 复查。 |
| **`409 PROCESS_NOT_ARMED`** | 当前策略需要 eBPF 出站拦截，但目标进程尚未预挂。 | 在 **「Agent 与进程」**（`/agents`）将目标进程设为 `ARMED`，并重启一次被测进程。 |
| **`409 NEED_RECONNECT`** | 被测进程在 `ARMED` 生效前就建立了直连下游的存量长连接。 | 在确认 `ARMED` 生效后，用单租户脚本**重启一次被测进程**。 |
| **`409 WAITING_PROC`** | Agent 在验证机上没匹配到运行中的目标进程。 | 确认被测进程已启动，且在 **「Agent 与进程」** 中配置的进程名、命令行特征或租户路径无误。 |
| **`409 CSG_SERVICE_ALREADY_PUBLISHED`** | 使用 `PUB_STUB` 时，真实 `csg_server` 上仍有在线下游实例。 | 停掉真实下游进程使在线实例数为 0，或改用 `MOCK_SERVER` 策略。 |
| **`409 AMBIGUOUS_TARGET`** | 目标环境下匹配到多个同前缀服务实例。 | 在弹窗下方自动展开的候选实例列表中直接点选目标实例并一键重试。 |
| **`MOCK_MISS` / 下游调用超时** | 1. 录制批次缺少对应 `EGRESS` 记录，或开启噪音过滤规则（`noise_exclude_rules`）把必须的同步下游 `EGRESS` 滤除（`EGRESS = 0`）；<br>2. **异常路径/框架冷依赖漏采**：健康录制期因进程内缓存命中从未上线缆的只读查询（如异常配置查询 `ExceptionHandleService:GetExceptionConfig`），在重放触发业务异常分支时被 fail-closed 拦截导致 `5s×N` 超时；<br>3. 请求参数变更未命中精确规则。 | 1. 查看报错汇总与 **MockTrace** 定位未命中的 `service/operation@peer_addr ×N`；<br>2. 若为噪音误滤，关注创建弹窗的 `preflight` 高风险告警，取消对应业务的噪音过滤后重录；<br>3. 若为异常路径只读基础设施冷依赖，在系统设置中登记产品级 **基础设施兜底 Mock**（`GET/POST /api/infra-mocks`，命中记 `INFRA_FALLBACK_HIT`，仅限只读/幂等基础设施服务，严格不穿透 `strict_mock_match`，严禁对写类/有副作用接口放宽）。 |
| **请求 `TIMEOUT` 且 `MockTrace` 为空（零出站 CROS RPC）** | 1. 被测进程内部处理耗时超过了任务配置的 `timeout_ms`（如内部计算、磁盘/数据库 I/O 或定时器等待）；<br>2. **异步契约事件缺失或未配置事件注入**：被测接口（如 `GetResult` 类状态轮询接口）依赖 Dophi Pub/Sub 契约事件唤醒，但重放任务未携带前置请求或未勾选 `EventInjectionPlan`（或目标 Agent `inject_ready=false`）。 | 1. 先排查被测进程日志确认内部阻塞原因与超时时间，若为纯计算耗时可适当调大 `timeout_ms`；<br>2. 若为有状态异步事件接口，先在 **「调用录制」** 或 **「调用链分析 → 契约事件」** 核查录制批次是否捕获到对应事件及对账偏差（`Δ=0`），并在 **「防劣化回归」** 创建弹窗或闭包重放抽屉勾选自动推荐的 **前置 RPC + 契约事件注入计划**；<br>3. 重放完成后在报告抽屉查看 **「契约事件注入与消费确认轨迹 (`EventTraceTimeline`)」**，确认状态是否为 `consumed`。 |
| **回放结束后立即开展录制，部分下游长连接帧无声消失** | 旧版 Agent 的 `EgressProxy.handleMockConnection` 未在循环中复查代理模式且未关闭被接管连接，导致重放结束后既有长连接仍滞留 Mock 循环（不转发、不捕获）。 | 升级 Agent 至包含 `EgressProxy.ExitReplayMock()` 与 `handleMockConnection` 模式复查的版本（退出回放自动先切 `PASSTHROUGH` 再关闭 `mockHijackedConns` 促其重连自愈）。 |
| **重放任务长期停留在 `INJECTING` 无结果 / 前端持续转圈** | 可能是 Agent 执行器仍在运行、发生未捕获异常，或旧版 Agent/Server 未清洗 C++ 定长字段 `\x00` 尾字节导致控制面写入 PostgreSQL `jsonb`/`text` 触发 `SQLSTATE 22P05`（`\u0000 cannot be converted to text`）失败。 | 1. 在验证机执行 `curl http://127.0.0.1:<agent_port>/agent/v1/replays/<task_id>/result` 确认 Agent 侧是否已产出结果；<br>2. 检查控制面数据库日志（如 `slow_sql.log`）是否出现 `22P05` 报错，若出现则升级 Agent 与 Server（含 `crosrpc.CString` 首 NUL 截断与双端 JSONB 清洗 + fail-closed 收敛）；<br>3. 重启 Server 时会自动通过 `ReconcileStaleTasks` 将超过任务总超时预算 (`timeout_ms × 请求数`，上限 `30min`) `+ 60s` 的滞留 `ARMED`/`INJECTING` 任务收敛为 `FAILED` 并释放租约。 |
| **Agent 找不到 `csg_server`** | 环境的 `csg_server` 不在默认 `31800~31900` 端口段。 | 启动 Agent 时显式加上 `--csg-addr <ip>:<port>`（或环境变量 `CONTRACT_AGENT_CSG_ADDR`）。 |

---

## 附录：机制与架构设计延伸阅读（按需查阅）

如需要深入了解底层实现细节（如 eBPF 重定向、四级目标解析管线、协议头改写或多租户隔离设计），可按需查阅：
- [`ADR-21`：CSG 感知服务发现与仿真 Mock](../05-adr/21-csg-aware-agent-service-discovery-and-replay-mock-adr.md)
- [`ADR-31`：RPC 离线回放端到端审计与生产就绪](../05-adr/31-rpc-replay-end-to-end-audit-and-production-readiness-adr.md)
- [`ADR-34`：运行期服务实例命名规范](../05-adr/34-runtime-service-instance-naming-convention-adr.md)
- [`ADR-37`：同机多租户环境归属与运行时目标解析适配](../05-adr/37-tenant-environment-binding-and-live-dial-target-adr.md)
- [`ADR-42`：Pub/Sub 契约事件捕获与纯 Go 重放注入](../05-adr/42-pubsub-event-capture-and-injection-for-replay-adr.md)
- [`03-csg-bind-addr-protocol-reference.md`：CSG BindAddr 与协议参考](../07-references/03-csg-bind-addr-protocol-reference.md)

### 共享环境的事件注入与日常操作
1. 若重放任务涉及 `stateful=true` 契约事件（如 `MSC_PARA_EVENT` / `ESC_PARA_EVENT` → `WALGetResultPeriodicScanA`），请确保录制时已启用相应事件捕获并在架构模型「契约事件绑定」页签维护绑定规则；单条盲放将被前置拦截（`422 STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN`）。
2. 当目标 PID 对应的租户自检返回 `inject_ready=false` 时，平台将在创建任务或门禁评估前返回 `422 EVENT_INJECTION_AGENT_NOT_READY`；请在对应宿主机确认 `dophi_broker` 已随目标租户同 UID 启动后重试探活与自检。
3. Server 和 Agent 一起升级。自检须返回指定 PID 与 UID，执行时须核对预期 PID 与 UID。管理员在「环境与设置 → Agent 与进程」探活共享测试 Agent，进入「事件注入策略」，核实专用 CSG 端点和当前版本主题，选择关闭、仅手工或手工和 CI。保存时由 Agent 从 PID 读取 UID，确认绑定结果。关闭无需在线。
4. 本人私有环境沿用归属。共享环境由系统检查策略，成员按名称选择环境、查看事件后执行。重录或重试无需续签。
5. 环境关闭或仅允许手工时改选环境。UID 漂移时先重新探活，再由管理员确认新租户并重新绑定。目标进程重启后可直接发起新的事件重放。原 PID 已退出或已被清空时，系统按同端点、命令、端口和启动路径查找唯一候选，并复核 UID 和通道。自检异常或多实例无法区分时，请重新探活。排队中的任务若目标变化，须重新发起。保留执行任务号、每条通知的尝试、消费和断言。门禁报告中 `missing` 表示缺少证据，`duplicate` 表示同一计划键重复，`mismatch` 表示证据与计划不符。未消费时核查实际结果查询与目标 UID，切勿按缺计划补录直接放行。
6. 个人草稿可试跑和删除，默认 CI 选择最新且有生效条目的生效套件。请关联人检查套件和门禁影响再转正。停止他人共享录制或移除进程前核对影响并确认一次，发起人通过站内信了解结果。


## 成员日常操作

- 登录后沿用产品、版本和已接入的环境。发现时可以直接观测，纳管后由管理员为共享挂载布防。服务认领仍由模块或所属子系统负责人、管理员完成。机器忙时改选或等待，成员不必申请强制解锁。
- 在录制台账停止他人的共享批次或移除一个进程时，核对发起人、运行时长、任务及影响进程，确认一次。移除最后一个进程将结束批次。按录制批次查审计可区分原发起人、实际操作人和结果，收件箱故障时以审计为准。
- 在套件页快捷新建时，从最近 100 条可重放入站样本中选取一条，系统生成编码并将用例存为个人草稿。更早样本可从调用链固化。普通固化和变异保存时，留意条目状态。没有基线维护权时默认保存个人草稿。选中本人草稿试跑、查看差异，或删除草稿撤销。试跑保留在单次调试记录中。基线维护者转正前核对套件和受影响的 CI，变更立即生效。
- 默认门禁选择同产品、同架构进程、有生效条目的最新生效套件。指定空套件会收到 SUITE_EMPTY，先转正合格用例或改选已有基线。没有任何可用套件时会收到 SUITE_NOT_FOUND。
- 在仓库配置中使用 Dry-Run 做本地只读预检，无需 Git 回写权限。正式重跑可能更新评论和提交状态，由管理员操作，豁免填写一次原因。接入凭据由管理员配置，排查时记录任务号和错误码，禁止转贴密钥。
