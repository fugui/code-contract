# ADR-37：同机多租户环境归属与重放目标运行时自动发现适配架构决策

- **文档编号**：`37-tenant-environment-binding-and-live-dial-target-adr.md`
- **文档版本**：v0.4.0
- **日期**：`2026-12-07`
- **状态**：📝 草案待评审（Proposed —— 基于两台现网宿主机实测复核与源码级闭环审查，开放问题 Q1~Q4 已全部拍板闭合；v0.4.0 对齐 `dophi_mesh` 边界、补齐 Agent 发现/eBPF 防外泄缺口并完成全仓多环境影响面审计）
- **关联特性**：`F-12`（同构重放编排）、`F-25`（黄金契约套件脱机回归）、`F-27`（CI 门禁与合规审计）、`F-33`（CSG 现网服务自动发现）、`F-34`（CSG 三模仿真测试）
- **关联设计**：[`01-system-architecture.md`](../02-design/01-system-architecture.md)、[`05-database-schema.md`](../02-design/05-database-schema.md)、[`01-http-api-contract.md`](../03-api/01-http-api-contract.md)
- **演进关系**：
  - **演进 [`ADR-21`](./21-csg-aware-agent-service-discovery-and-replay-mock-adr.md) §3.3**：CSG 控制面端点定位从“配置首地址 / 扫描首端点”的单值回退，升级为**带租户归属的多端点环境模型**（真机实证单机最多 5 套租户栈并存），并修复 `LocateCSGEndpoints` / `DiscoverAndFuse` 归属污染；
  - **演进 [`ADR-24`](./24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md)**：发现融合补齐**绑定 IP 与传输类型**两个运行时维度（现网实证所有监听均绑定物理网卡 IP、主形态业务服务为 `dophi_mesh` 传输），并将 `PhysicalReconciler`、`Enroll`、`LiveDiscovery` 与 `static_topology` 升级为多租户隔离视图；
  - **修正 [`ADR-31`](./31-rpc-replay-end-to-end-audit-and-production-readiness-adr.md)**：重放拨号目标从“DB 静态登记”改为“**运行时四级解析管线**”，DB 降级为缓存与审计基线；预检 `TargetPIDs` 命中放行点补齐现网核验与 eBPF `target_pids_map` 防外泄一致性门禁；
  - **落实 [`ADR-34`](./34-runtime-service-instance-naming-convention-adr.md)**：`<服务名>-<实例名>` 命名在真机 CSG 注册表再次实证（`BizService-BizService`），并作为目标解析的精确检索键。

### 修订记录

| 版本 | 日期 | 修订说明 |
| :--- | :--- | :--- |
| v0.1.0 | 2026-12-07 | 初稿：基于 `SUITE_BIZ_001` 黄金套件回归 `connection refused` 事故的两台现网宿主机实测复核，完成 7 项全链路代码缺陷审计（G-1~G-7），提出 5 项决策（D1~D5）与 3 项待拍板开放问题。 |
| **v0.2.0** | **2026-12-07** | **决策转向：从“DB 核实拦截制”升级为“运行时自动发现 + 自动适配”**：<br>1. **现网真机验证 CSG 注册表即实时 SSOT**：直调现网 Agent `GET /agent/v1/csg/topology` 实证——同一服务名 `BizService-BizService` 在 CSG `31800`（`root` 栈）发布 `dophi_mesh://…:10053`（PID `20101`）、在 CSG `31806`（`tenant-a` 栈）发布 `dophi_mesh://…:17278`（PID `20301`），与 `ss` 实测逐一吻合；CSG 控制面按 `userId` 天然隔离，同名服务跨环境互不混淆；<br>2. **租户归属规则实证**：`csg_endpoints` 报告自带 `pid/work_dir`（`31800→/home/root/SW`、`31802→/home/tenant-b/SW`、`31806→/home/tenant-a/SW`、`31810→/home/tenant-d/SW`、`31811→/home/tenant-c/SW`），“CSG 端点 → DophiServer PID → `/proc` workdir → 租户归属”全链路运行时可推导，**无需任何数据库参与、无需独立环境实体表**（拍板 Q2）；`uid = 1000 + userId` 映射被证伪（`tenant-b` `uid=1007` 无 `31807`），`userId` 仅为部署配置标签（`port = 31800 + userId`）；<br>3. **新增 G-8**：现网主形态业务服务为 `dophi_mesh` 传输，PASSTHROUGH 以 CROS TCP 帧（`ucProtocol=1`）直拨 mesh 监听在传输层即不成立——拨号目标解析必须同时**自动适配传输类型**（`tcp://` / `dophi_mesh://`）；<br>4. **D1 重构为四级解析管线**：显式环境端点 → CSG SUB 实时实例（主路径，SSOT）→ L1 `/proc` 交叉核验（防注册过期/多实例歧义）→ DB 缓存兜底（审计基线）；漂移**默认自动适配**并审计透出，严格钉定（strict pin）降级为 CI 门禁可选项；<br>5. **D3 收敛**：环境身份 = CSG 端点 + workdir 租户归属规则，`Process` 仅留 `csg_endpoint` 缓存列做展示过滤，执行决策不依赖 DB；<br>6. 开放问题 Q2 关闭（拍板：不建独立实体表），Q1/Q3 按新决策重述，新增 Q4（同环境多实例选择与 SUB 超时预算）。 |
| **v0.3.0** | **2026-12-07** | **Q1/Q4 拍板闭合（现网再取证）**：<br>1. **同环境多实例真实存在且命名天然消歧（Q4 前半拍板）**：`31806` 环境实证 `SSPMonitorService` 契约前缀下 16+ 实例名并存，且为**真实存活的异构进程**（`MonitorProc`/`MgmtProc`/`LogProc`/`StoreProc`，各监听 `17200~17214`，`ss`+`ps` 双核实非幽灵注册）；实例名内嵌 PID（`…-1-<pid>`），两环境全量服务名**零重复**（`dup_names=0`）——ADR-34 `<服务名>-<实例名>` 保证精确匹配必唯一。拍板选择规则：**精确匹配，不猜**（全名直命中 → 短名/前缀走 L2 归属过滤 → 仍 `N>1` 拒绝并列候选清单）；<br>2. **strict pin 按触发来源分档（Q1 拍板）**：复用 `models/replay.go` 既有四态 `trigger_source`（`MANUAL`/`SINGLE_DEBUG`/`GOLDEN_SUITE`/`CI_GATE`）——交互式三态默认自动适配，`CI_GATE` 默认 strict；<br>3. **mesh 注入边界初版收敛（Q4 后半）**：沿用既有 `NormalizeFrameTransportForTCP` 与 `tcp://` 收敛边界（注：该条对在线真实 mesh SUT 的可注入性判断已在 v0.3.1/v0.4.0 修正）。 |
| **v0.3.1** | **2026-12-07** | **K7 升级为真机切换试验实证**：对 `31806` 环境执行 `SWP_CSG_TRANSPORT=tcp` 全栈切换试验（含回滚）——开关链路实证生效（`CSG register protocol: 1`），但**全部服务 Publish 在 `CrosModInit(TCP)` 失败**（`exception_code=1`）致零 PUB、基础进程订阅 `CoreMgmtService-CoreMgmtService` 30s 超时、全栈卡死；回滚验证一键恢复。结论：**TCP 承载切换当前实际不可用**（阻塞点在平台侧 TCP 传输初始化，非开关设置）。另沉淀运维红线：整机断电脚本为多租户共用主机全局关机操作，停栈必须使用单租户停栈脚本。 |
| **v0.3.2** | **2026-12-07** | **K7 根因钉死（dopra 源码走读 + 交付库现场取证双重闭环）**：`CrosModInit(TCP)` 失败根因 = 交付包 `libdophicros.so` 组库清单**漏编 `cros_tcpadapter` 组件**——`CROS_TcpModInit` 所依赖的适配钩子 `pnfRpcTcpAdaptInit` 的唯一注册方（自启动构造函数 `RPC_TcpAdaptSelfStart`）不在库中，全库反汇编零处调用 `CROS_TcpAdaptFuncReg`，钩子恒空 → 同步快速失败 `exception_code=1`。原两大嫌疑（单进程单传输互斥、TCP 前置配置缺失）均被源码排除。平台侧最小修复：dopra 组库清单补入 `cros_tcpadapter`（构造函数自注册，产品代码零改动）。 |
| **v0.4.0** | **2026-12-07** | **全链路代码核查对齐、脱敏归档与五大关键修正**：<br>1. **消除 `dophi_mesh` 与 `MOCK_SERVER` 口径矛盾（修正 D2 / Q4 / P0 验收标准）**：核查 `sim_controller.go` 与 `mockserver.go` 确认 `MOCK_SERVER` 仅做 CSG URI 改写，无法改变 SUT 数据面协议；在 K7 修复前对在线纯 mesh SUT，**所有策略均不可注入**，统一返 `422 CSG_DATAPLANE_MESH_UNSUPPORTED` 并直接引导修复 K7（移除“引导切换 MOCK_SERVER”的误导表述）；同步记录 `pkg/rpcmon/mesh_transport.go`（`CrosMeshBackend`）作为未来纯 Go 明文 mesh 入站扩展的备选评估路径；<br>2. **补齐 Agent 发现链两处 P0 缺陷（G-9 / G-10）**：修复 `LocateCSGEndpoints` 先入队 `PROC_ESTABLISHED` 覆盖 `PROC_LISTEN` 元数据导致 `csg_endpoints` 丢失 `DophiServer` 归属的缺陷（G-9），以及 `DiscoverAndFuse` 无 `--root-path` 时将全机进程批量误标单一 `csg_endpoint` 的缺陷（G-10）；<br>3. **补齐 D4 eBPF `target_pids_map` 防外泄硬门禁**：D1 自动适配跨租户/漂移 PID 时，预检除校验 `IsProcessArmed(ProcessID)` 外，必须校验 `resolved_pid` 已处于当前 eBPF 托管集合且无绕过代理的存量下游长连接，严守 `MOCK_MISS` 零外泄红线；<br>4. **补齐 `(agent_id, arch_process_id)` 去 1:1 约束完整影响面与会话重放路径**：纳入 `reconciler.go`（按多 `csg_endpoint` 分别巡检防误清）、`gate_handler.go`、`enroll.go`、`live_cache.go`、`static_topology.go`、`sim_planner.go` 与 `scheduler.go` 会话重放/`SINGLE_DEBUG` 路径；<br>5. **收敛策略边界、Q3 索引、P0 零 DDL 与关键运行边界**：理顺 `PASSTHROUGH` 与 `CLIENT_INJECT` 的入站寻址共用底座；将 Q3 `uk_contract_proc_agent_port` 演进为按 `(agent_id, csg_endpoint, effective_listen_port)` 隔离；P0 阶段解析快照落入 `ReplayTask.CSGSandboxReport` 做到真正零 DDL；显式声明 Agent 粒度租约、`0.0.0.0` 监听 IP 回落、多服务套件一致性与前端环境下拉经主控代理等边界。 |

---

## 1. 背景、现网实证事实与问题复盘

### 1.1 现网真实拓扑实证（脱敏汇总）

> **脱敏说明**：以下宿主机 IP、Agent 名称、OS 租户账号、进程 PID、套件编码及内部业务进程/服务名均已做脱敏与例化处理，仅保留端口布局、协议形态与因果结构。

对两台现网宿主机登录实测（`ss -ltnp` / `ps` / `/proc` 取证），拓扑如下：

**宿主机 A — `198.51.100.10`**（平台 Agent `agent-host-a`，endpoint `http://198.51.100.10:9091`）：

| OS 租户栈（`$HOME/SW`） | DophiServer PID | CSG 控制面端口 | 业务进程（`BizProc`）PID | 实际监听 | 实测传输 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `/home/root` | 20100 | `198.51.100.10:31800` | 20101 | `198.51.100.10:10053` | `dophi_mesh` |
| `/home/tenant-b` | 20200 | `198.51.100.10:31802` | 20201 | （未逐一取端口） | `dophi_mesh` |
| `/home/tenant-a` | 20300 | **`198.51.100.10:31806`** | 20301 | **`198.51.100.10:17278`** | `dophi_mesh` |
| `/home/tenant-d` | 20400 | `198.51.100.10:31810` | 20401 | （未逐一取端口） | `dophi_mesh` |
| `/home/tenant-c` | 20500 | `198.51.100.10:31811` | 20501 | （未逐一取端口） | `dophi_mesh` |

另有跨租户共享的服务端口池 `198.51.100.10:10040~10059`（20 个同形态监听，归属各租户栈内业务进程，`10053` 为 `root` 栈 `BizProc` 当前占用）。

**宿主机 B — `198.51.100.20`**（与 `203.0.113.20` 为同一物理机双网卡归属；平台 Agent 运行于 `:9091`）：

| OS 租户栈 | DophiServer PID | CSG 控制面端点 | 业务进程（`BizProc`）PID | 实际监听 | 实测传输 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `/home/tenant-e` | 30100 | **`203.0.113.20:31805`** | 30101 | `203.0.113.20:16048` | `dophi_mesh` |
| `/home/root` | 30200 | `198.51.100.20:31801` | 30201 | （root 栈监听无普通用户可见性） | — |

由此提炼七项**现网关键事实**：

- **K1（无 loopback 监听）**：两台机器上**全部** CSG 控制面与业务数据面监听均绑定物理网卡 IP（`198.51.100.10` / `203.0.113.20` / `198.51.100.20`），不存在任何 `127.0.0.1` 或 `0.0.0.0` 的业务监听。
- **K2（同机多租户栈）**：单台宿主机并发运行多套 OS 租户栈（A 机 5 套、B 机 2 套），同一可执行（如 `bin/biz/BizProc`）存在多实例、各监听不同端口。
- **K3（CSG 端点可异 IP）**：CSG 控制面端口 = `31800 + userId`（与 ADR-21 §3.3 实证一致），不同租户栈的 CSG 可绑定**不同网卡 IP**（B 机 `31805@203.0.113.20` 与 `31801@198.51.100.20` 并存），端点不可用“端口”单一维度标识。
- **K4（端口池跨租户复用）**：`10040~10059` 等服务端口池由各租户栈共享占用，同一端口在不同时刻可能归属不同租户的进程——端口不具备跨环境的稳定身份语义。
- **K5（端口为运行时动态事实）**：业务监听端口（`10053` / `17278` / `16048`）在租户栈 `$SW/config` 静态配置中**均无出处**（全目录 grep 无命中），系运行期动态分配；进程重启、换租户环境部署均会改变监听端口。
- **K6（主形态为 mesh 传输）**：现网主形态业务服务（`BizProc` 及全部枚举服务）在 CSG 注册的实例地址均为 **`dophi_mesh://ipv4:<ip>:<port>`**，非 `tcp://`。
- **K7（TCP 承载切换改造：已随包下发、开关链路通、但 CROS TCP 传输初始化失败——真机试验与源码双重闭环）**：按平台组 TCP 承载切换交接说明（开关 `SWP_CSG_TRANSPORT=tcp`）对 `31806` 环境完成一次**真实切换试验**（含回滚）：
  - **部署核实（二进制取证）**：4 个改动点产物均已含开关读取——`~/SW/lib/3rd/dopra/libdophicros.so`、`bin/sw/DophiServer` 主程序、`bin/biz/BizProc` 业务二进制及大量生成的业务客户端库（`lib*Client*.so`），**改造确已随部署包下发**；
  - **切换试验（全栈带开关重启）**：开关正确注入并生效——`DophiServer` 日志实证生效（`DopraConfiger.cpp:566 SetConfig() CSG register protocol: 1 (SWP_CSG_TRANSPORT=tcp)`），但**全部服务 Publish 失败**：`CsgService.cpp:236 Func=Publish, Cros service(...) CrosModInit unsuccess`（`exception_code=1`）——即 `SetCommType(CROS_TYPE_TCP)` 生效后，**进程内 CROS TCP 传输初始化（`RPC_TransModeInit(TCP)` 链）失败**，零服务 PUB；基础进程等待 `CoreMgmtService-CoreMgmtService` 发布 30s 超时（`exception_code=0x62400006`），全栈启动卡死在基础控制面进程，业务子系统全部未拉起；
  - **回滚验证（无开关重启）**：`unset` 后全栈一键恢复，CSG 服务全部回归 `dophi_mesh://`，`BizProc` 以新动态端口 `17250` 重新发布（再次印证 K5 端口漂移）；
  - **根因钉死（dopra 源码走读 + 现场交付库取证双重闭环）**：失败链为 `CrosModInit(CROS_TYPE_TCP)` → `CROS_ModInit4Cpp(RPC_TRANSPORT_TCP)`（`cros_cppadapter.c`，dlsym 挂接 `CROS_TcpModInit`）→ `RPC_TransModeInit(TCP)`（`cros_trans.c:137`）→ `CROS_TcpModInit`（`cros_rpctcp.c:2906`）——该函数**全部逻辑**就是调用经 `CROS_TcpAdaptFuncReg` 预注册的适配钩子 `pnfRpcTcpAdaptInit`，钩子为空则打日志 `The tcp adapt init hook is not registered` 并直接返回 `VOS_ERR`（即现场 `exception_code=1`，同步快速失败，与“全部 Publish 立即失败而非超时失败”的现场特征吻合）。该钩子的**唯一注册方**是 `cros_tcpadapter` 组件的自启动构造函数 `RPC_TcpAdaptSelfStart`（`cros_rpctcpadapt.c:166-169`，`__attribute__((constructor))` → `CROS_TcpAdaptFuncReg(rpcTcpModInit)`）。**现场交付库取证（`~/SW/lib/3rd/dopra/libdophicros.so`）：库内编入了 `cros_tcp` 全部符号（`CROS_TcpModInit`/`CROS_TcpBaseInit`/`CROS_TcpAdaptFuncReg`/`CROS_RpcTcpSelfStart` 等），却完全没有编入 `cros_tcpadapter` 组件——全符号表无 `rpcTcpModInit`/`RPC_TcpAdaptSelfStart`；扫遍该机 `~/SW` 下全部 `.so` 及业务二进制均 0 命中；反汇编确认库内无任何代码调用 `CROS_TcpAdaptFuncReg`**。原两大嫌疑（单进程 mesh+TCP 互斥、TCP 前置配置缺失）均被源码排除：core 层 hook 按传输类型分槽（`apstRpcCommHook[enType]`）且初始化加锁幂等，而失败发生在进入 `CROS_TcpBaseInit` 之前。
  - **平台侧修复方案与交付验收**：在 dopra 构建系统的 `libdophicros.so` 组库清单中**补入 `cros_tcpadapter` 组件**（与 `cros_tcp` 同属 fRPC，靠构造函数自注册，产品代码零修改）。交付验收三步：① `nm libdophicros.so | grep -E 'rpcTcpModInit|RPC_TcpAdaptSelfStart'` 非空；② dopra 纯业务 TCP 示例带 `SWP_CSG_TRANSPORT=tcp` 能完成 Publish；③ 现场日志不再出现 `The tcp adapt init hook is not registered`。遗留次级风险（仅链接修复后仍失败时排查）：服务端 listen 创建需 `DDM_CFG_CMD_HITLS_SWITCH` 配置项存在（`cros_rpctcp.c:1195`），且启动时序需保证 `CROS_TcpModInitWait` 不被看门狗截断。
  - **对本平台当前决策的约束**：**K7 是现网 `tcp://` 重放闭环的硬前置依赖**。在平台侧补编 `cros_tcpadapter` 并验收前，现网在线 `dophi_mesh` SUT（无论是 `PASSTHROUGH`、`CLIENT_INJECT` 还是 `MOCK_SERVER`）均无法以 CROS TCP（`ucProtocol=1`）注入（详见 D2）。
  - **运维红线**：多租户共用宿主机上，整机断电脚本会执行全局关机影响全部租户栈，日常停栈必须使用单租户停栈脚本。

### 1.2 现网真机验证：CSG 注册表即目标解析的实时 SSOT

直调现网 Agent 发现 API（`GET /agent/v1/csg/topology?csg_addr=…`，内部走 `RPCMonitorService` 全量枚举 + dlink SUB 逐服务富化，ADR-21 §4 既有链路），关键结果：

| 查询环境 | 检索服务名 | CSG 注册实例地址 | 注册 PID | 与 `ss` 实测对照 | 结论 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| CSG `198.51.100.10:31806`（`tenant-a` 栈） | `BizService-BizService` | `dophi_mesh://ipv4:198.51.100.10:17278` | 20301 | ✅ 完全一致 | **期望环境可运行时直达** |
| CSG `198.51.100.10:31800`（`root` 栈） | `BizService-BizService` | `dophi_mesh://ipv4:198.51.100.10:10053` | 20101 | ✅ 完全一致 | **同名服务跨环境天然隔离** |

三项衍生结论：

1. **CSG 控制面本身就是按 `userId` 隔离的实时服务注册表**：检索键为 ADR-34 实证的 `<服务名>-<实例名>`（黄金套件用例自带 `ServiceName`），返回值即该环境该服务的实时实例地址（含传输类型）。**目标解析的主路径不需要数据库。**
2. **租户归属规则运行时自洽**：发现报告 `csg_endpoints` 对应 `DophiServer` 进程的 `pid/work_dir`——真机实测 `31800→/home/root/SW`、`31802→/home/tenant-b/SW`、`31806→/home/tenant-a/SW`、`31810→/home/tenant-d/SW`、`31811→/home/tenant-c/SW`（注：需先修复 G-9 保证 `csg_endpoints` 保留 `DophiServer` LISTEN 侧元数据）。即 **“CSG 端点 → DophiServer PID → `/proc/<pid>` workdir → 租户根路径归属”** 全链路可在 Agent 运行时推导；业务进程经 `/proc/<pid>/exe`（如 `BizProc` PID `20301` → `/home/tenant-a/SW/bin/biz/BizProc`）前缀匹配即得环境归属。**不需要独立环境实体表。**
3. **`uid = 1000 + userId` 映射被证伪**：真机 `tenant-b` `uid=1007` 而其栈 CSG 为 `31802`（`userId=2`），`tenant-c` `uid=1005` 而其栈为 `31811`（`userId=11`）。`userId` 是各租户栈的部署配置值，仅可作为展示标签（`port − 31800`）；**归属判定必须依赖 CSG 端点→PID→workdir 规则，而非 uid/端口猜测**。

**同环境多实例实证与 ADR-34 命名天然消歧**：

对 `31806` 环境拓扑报告按契约前缀聚合，发现 `SSPMonitorService` 前缀下并存 **16+ 个实例名**（`SSPMonitorService-SSPMonitorService-1-<pid>`），逐一 `ps` + `ss` 核实为**真实存活的异构进程**而非幽灵注册：

| 实例名（截断） | PID | 实际进程 | 监听端口 |
| :--- | :--- | :--- | :--- |
| `SSPMonitorService-…-1-20310` | 20310 | `MonitorProc (instance=1)` | 17200 |
| `SSPMonitorService-…-1-20311` | 20311 | `MgmtProc (instance=1)` | 17203 |
| `SSPMonitorService-…-1-20312` | 20312 | `LogProc (instance=1)` | 17205 |
| `SSPMonitorService-…-1-20313` | 20313 | `StoreProc (instance=1)` | 17206 |

同时两环境全量服务名（260 + 273 个）**零重复**（`dup_names=0`）——实例名内嵌 PID 使 ADR-34 的 `<服务名>-<实例名>` 在多实例场景下仍保证全名唯一。**结论：CSG SUB 精确匹配全名即可唯一定位实例；歧义仅出现在用例只登记短名/前缀时，须靠归属规则而非“取第一个”消解**（规则见 D1）。

### 1.3 事故复盘：`SUITE_BIZ_001` 黄金套件回归 `connection refused`

用户在 `/golden-suites` 对套件 `SUITE_BIZ_001` 发起脱机回归（目标 Agent `agent-host-a`），收到：

```text
连接目标进程地址 127.0.0.1:10053 失败: dial tcp 127.0.0.1:10053: connect: connection refused
```

完整故障链路（四重错位叠加）：

1. **执行模态框留空 `csg_addr` 且默认 `PASSTHROUGH`**：Agent 端 `resolveEffectiveCSGAddr`（`internal/agent/server/csg_routes.go:29`）回落到“配置首地址 / 扫描首端点”，5 套 CSG 中选中哪套不可控；`PASSTHROUGH` 下该地址亦不参与 SUT 寻址。
2. **调度侧按“单机 × 架构进程”1:1 唯一挂载记录取端口**（`internal/server/diff/scheduler.go:1067-1074` 的 `First()` + `:1417` 的 `ListenPort: uint16(targetProc.EffectiveListenPort)`）：取到 `10053`——现网实测该端口归属 **`root` 租户栈**的 `BizProc`（PID `20101`），而用户期望的是 **`31806` 环境（`/home/tenant-a` 租户栈）**、其 `BizProc` 实际监听 `17278`。同机 5 个 `BizProc` 实例，挂载即“抽签”。
3. **执行器硬编码 loopback 拨号**（`pkg/replay/executor.go:258-259` 的 `net.JoinHostPort("127.0.0.1", strconv.Itoa(...))`）：按 K1 现网不存在 loopback 监听——**现网 `PASSTHROUGH` 重放 100% `connection refused`**。
4. **传输类型错配（G-8）**：即便 IP/端口全对，对 `dophi_mesh` 监听（K6）以 CROS TCP 帧（`ucProtocol=1`）直拨在传输层即不成立——目标解析必须同时感知并适配传输类型。

同时 Agent 预检链（`internal/agent/server/http_server.go:843-854`）因 `TargetPIDs` 命中（或按命令行特征定位）直接放行，未发现“登记端口上并无监听 / 监听 IP 并非 loopback / 目标实为 mesh 监听 / 跨租户适配后 PID 未纳入 eBPF 托管”的错位。

### 1.4 全链路代码缺陷审计矩阵

| 编号 | 级别 | 位置 | 缺陷描述 |
| :--- | :--- | :--- | :--- |
| **G-1** | P0 | `pkg/replay/executor.go:258-259` | 拨号 IP 硬编码 `127.0.0.1`，与现网 K1（全部绑定物理网卡 IP）根本性冲突 |
| **G-2** | P0 | `models/agent.go:79-81`（`uk_contract_proc_agent_arch`） | `Process` 表“单机 × 架构进程”严格 1:1 唯一约束，**同机多租户环境无法并存建模**，多实例挂载互相覆盖（且 `reconciler`/`enroll`/`gate`/`topology` 均强依赖该 1:1 假设） |
| **G-3** | P0 | `internal/agent/server/http_server.go:843-854, 868-885` | 预检 `TargetPIDs` 命中即放行，既不核验解析地址上确有监听，也未核验自适应后的 `resolved_pid` 是否真在 eBPF `target_pids_map` 中受控（存在出站外泄风险） |
| **G-4** | P1 | `pkg/agentproto/protocol.go:73-87`、`pkg/ebpf/proc_scanner.go:108-195` | `DiscoveredProcess` 仅采集 `ListenPort` 无绑定 IP 字段；L1 扫描源数据（`/proc/net/tcp` local addr）本有 IP 却被丢弃 |
| **G-5** | P1 | `models/agent.go:86`（`AdvertiseIP`） | 该字段已存在且用于拓扑归因（`internal/server/topology/attribution.go:205`），但**重放链路完全未使用**——`ProcessMonitorSpec` 无 IP 字段可承载 |
| **G-6** | P1 | `internal/agent/server/csg_routes.go:29-41` | `resolveEffectiveCSGAddr` 取 `cfg.CSGAddrs[0]` 或扫描首端点；按 K3 端点可异 IP，“第一个”不可预测，且与目标 SUT 的环境归属无交叉校验 |
| **G-7** | P2 | `frontend/src/pages/GoldenSuitesWorkbenchPage/GoldenSuiteExecuteModal.tsx:227-247` | 执行模态框无“环境”选择概念；`csg_addr` 为自由文本、留空语义不透明（“听 Agent 的”），且 `PASSTHROUGH` 下不参与寻址 |
| **G-8** | P0 | `pkg/replay/executor.go`、`internal/agent/csg/sim_controller.go` | 目标拨号无传输类型感知：现网主形态服务为 `dophi_mesh://`（K6），以 CROS TCP 帧（`ucProtocol=1`）直拨 mesh 监听协议不匹配；且 `MOCK_SERVER` 仅改写 CSG URI 字符串，在 K7 未修复前同样无法改变 SUT 监听协议 |
| **G-9** | **P0** | **`internal/agent/csg/locate.go:141-159`** | **`LocateCSGEndpoints` 先入队 `estab`（`PROC_ESTABLISHED` 任意客户端 socket）再入队 `listen`（`PROC_LISTEN` `DophiServer` socket）并按 `ip:port` 去重**：只要存在客户端连接，`addUnique` 会保留客户端的 `PID`/`WorkDir` 而丢弃 `DophiServer` 的 LISTEN 元数据，直接破坏 D3 的租户归属推导 |
| **G-10** | **P0** | **`internal/agent/csg/discoverer.go:131-135`** | **L1 扫描结果被错误批量打上单一 `csg_endpoint`**：单 Agent 未配全局 `--root-path` 时，`ScanListenProcesses()` 会扫出整机多套租户的全部进程，而 `DiscoverAndFuse` 直接给所有 L1 进程赋上当前查询的 `csgAddr`，导致跨租户归属污染 |

---

## 2. 架构决策

### 决策总纲

**运行时自动发现 + 自动适配为主，数据库降级为缓存与审计基线。** 目标解析的每一级事实（环境、服务实例、拨号地址、传输类型）均以现网为准实时获取；现网规则（CSG `userId` 隔离、租户根路径归属、`<服务名>-<实例名>` 检索）天然消歧，不需要独立环境实体表，也不依赖 DB 静态登记的正确性。

### D1：拨号目标四级运行时解析管线（通用入站寻址底座）

**决策**：重放执行时（**统一覆盖黄金套件回归、`CreateAndExecuteTask` 会话重放、`SINGLE_DEBUG` 单条调试与 `CI_GATE` 门禁**），Agent 按以下优先级解析目标 `dial_target`（`ip:port` + `transport` + `resolved_pid`），逐级回退、逐级留痕：

```text
L0  显式指定（用户在执行时明确给出的 ip:port / 实例地址）         —— 调试与覆盖用
L1  CSG SUB 实时实例（主路径·SSOT）
    黄金套件用例 / 录制报文自带 ServiceName（<服务名>-<实例名>）
    → 对“选定环境的 CSG 端点”执行 dlink SUB（复用 pkg/csgdlink.ResolveServiceInstances）
    → 返回该环境下该服务的实时实例地址、PID 与传输类型（tcp:// / dophi_mesh://）
L2  L1 /proc 交叉核验（防注册过期与多实例歧义）
    SUB 返回的 pid → /proc/<pid>/exe & cwd 前缀核验租户归属 == 选定环境租户根（复用 ebpf.PathWithinPrefix）
    且 /proc/net/tcp 中该 PID 确有对应监听（同时拦截幽灵注册）
    （SUB 多实例时按下述消解规则过滤；全部失联则回退 L3）
L3  DB 缓存兜底（Process.EffectiveListenPort / AdvertiseIP / Process.ListenIP）
    仅作最后回退与审计基线，命中时标记 resolve_source=DB_CACHE
```

**策略边界理顺（`PASSTHROUGH` vs `CLIENT_INJECT`）**：
- 将 D1「运行时 CSG SUB 目标解析」下沉为**所有重放策略共用的入站寻址底座**；
- `PASSTHROUGH` 定位为“默认直通 + 复用 D1 运行时入站寻址、不做 CSG 桩/沙箱劫持”；`CLIENT_INJECT` 与 `PASSTHROUGH` 在入站寻址能力上不再分裂（避免在交互模态框中出现重叠的“Sub 动态寻址”选项，后续可评估将 `CLIENT_INJECT` 语义并入 `PASSTHROUGH` 或仅作兼容别名保留）。

**多实例消解规则（原则：精确匹配，不猜）**：

1. 用例/报文登记的 `ServiceName` 为 ADR-34 全名（`<服务名>-<实例名>`）→ CSG SUB 精确匹配，**必唯一**（真机实证两环境 533 个服务名零重复），直接命中；
2. 仅登记短名/前缀（历史数据或人工录入）→ 先按 L2 归属规则过滤（租户根路径匹配 + 架构进程绑定 `ArchProcessID` 一致），过滤后唯一即命中；
3. 过滤后仍 `N>1` → **拒绝执行**（`409 AMBIGUOUS_TARGET`，新增诊断码），诊断信息列出全部候选 `(实例名, pid, dial_addr)` 交由用户在 L0 显式指定——**严禁静默取第一个**（事故中 `First()` 抽签教训的运行时版本）；
4. **多服务套件一致性校验**：单套件内包含属于同一 `ArchProcess` 的多个 `ServiceName` 时，D1 须保证所有用例解析出的实例归属同一目标 `PID`/租户根路径；若指向不同进程则拒绝执行并返回诊断清单；
5. SUB 零命中 → 视为服务未 PUB，按策略回退 L3 或报 `404 SERVICE_NOT_PUBLISHED`（`PUB_STUB` 门禁沿用既有 `Sub==0` 语义）。

**漂移处置与 strict pin 分档**：L1/L2 解析结果与 DB 登记值不一致时，**默认自动适配**——采用现网实测值继续执行，将 `(登记值, 实测值, resolve_source)` 写入任务快照与 `SysAuditLog`（P2，`action=dial_target_adapted`），诊断信息同步透出（如“已自动适配：登记 `10053` → 现网 `17278`（CSG SUB）”）。**strict pin 按 `trigger_source` 分档**：复用 `models/replay.go` 既有四态——`MANUAL` / `SINGLE_DEBUG` / `GOLDEN_SUITE`（交互式三态）默认**自动适配**（消除“换环境部署后必须先手工重新发现”的操作摩擦）；`CI_GATE` 默认 **strict**（漂移时 `409 DIAL_TARGET_DRIFT` 拦截，保证门禁结论与基线环境严格一致），门禁任务定义中可显式覆盖为自动适配（覆盖行为写审计）。

### D2：拨号 IP 与传输双自动适配（G-1 / G-4 / G-5 / G-8）

**决策**：

1. **IP 解析链**：`现网解析结果（L1/L2 非通配 IP） > Process.AdvertiseIP > Agent endpoint IP > 127.0.0.1（仅单机自测/Demo 兜底）`——废除硬编码 loopback 主路径。配套 `agentproto.ProcessMonitorSpec` / `DiscoveredProcess` 增加 `ListenIP`（G-4），L1 扫描透传 `/proc/net/tcp` local addr。**通配地址规范**：若 `/proc/net/tcp` 采集到 `0.0.0.0`（开发机或 Demo 常见），**严禁直接用于 `net.Dial`**，必须按 `AdvertiseIP > Agent endpoint IP > 127.0.0.1` 顺序回落。
2. **传输自动适配与 `dophi_mesh` 边界（v0.4.0 修正，对齐 K7 与源码核查）**：
   - 解析结果携带传输类型——`tcp://` 走 CROS TCP 帧（`ucProtocol=1`）；
   - **由平台控管的 `MOCK_SERVER` / `PUB_STUB` 沙箱目标**：当平台控制的进程能够或已通过 TCP 端口承载（`tcp://` 或平台桩 `MockCSGServer` 改写受控副本），继续复用执行器既有的 `NormalizeFrameTransportForTCP`（`pkg/replay/executor.go:313,407`，发送副本 `ucProtocol 4→1`）与 `AGENTS.md`「仿真重放统一收敛至 `tcp://`」边界，不新增帧路径；
   - **在线真实 `dophi_mesh://` SUT（严禁静默猜帧与误导）**：核查 `sim_controller.go` 与 `mockserver.go` 确认，`MOCK_SERVER` 仅在 CSG 控制面把 `dophi_mesh://` URI 改写为 `tcp://`，**无法改变 SUT 进程内部已初始化的传输层协议**。在 K7（`libdophicros.so` 补编 `cros_tcpadapter`）修复前，开启 `SWP_CSG_TRANSPORT=tcp` 会导致 SUT 启动失败，而未开开关时 SUT 的监听 socket 讲的是 `dophi_mesh` 帧（128B HELLO + 40B `MESH_MSG_DATA_HEAD_S` + `ucProtocol=4`），无论 `PASSTHROUGH`、`CLIENT_INJECT` 还是 `MOCK_SERVER` 均无法以 CROS TCP 帧（`ucProtocol=1`）注入！因此，**任何策略解析到在线 `dophi_mesh://` SUT 且无 `tcp://` 实例时，必须统一明确拦截并返回 `422 CSG_DATAPLANE_MESH_UNSUPPORTED`**，诊断文案直指根因：**“目标服务当前仅发布 `dophi_mesh://` 协议，需先在运行环境合入 `cros_tcpadapter` 修复包（K7）以启用 TCP 承载后方可执行注入”**——移除“引导切换 MOCK_SERVER”的误导性建议；
   - **备选扩展路径记录（待按需另立评审）**：代码库 `pkg/rpcmon/mesh_transport.go`（`CrosMeshBackend`）已实现纯 Go 明文 `dophi_mesh` 客户端（128B HELLO + 40B `MESH_MSG_DATA_HEAD_S` + `ucProtocol=4`），且 §1.2 已实证其在现网 `sec_opt=0` 明文 TCP-mesh 上可用。若业务确需在 K7 修复前对明文 mesh SUT 做入站直拨，须另立 ADR 评估放开 `AGENTS.md`“仿真重放统一收敛至 `tcp://`”边界并单独评估 SUT 出站 mesh 下游拦截方案；
   - **传输不可知兜底**：L3 命中且无传输历史时按 `ObservedTransports` 判定，仍不可知则拒绝执行并给出明确诊断，禁止静默猜帧。

### D3：环境身份 = CSG 端点 + 租户归属规则，不建独立实体表（G-2 / G-6 / G-7 / G-9 / G-10）

**决策**：

1. **环境标识与安全推导前提（修复 G-9 / G-10）**：
   - 环境标识 = `CSG 控制面端点 ip:port`；语义标签 `userId = port − 31800`（仅展示用，不作归属依据）；租户归属 = 该端点 `DophiServer` PID 的 `/proc` workdir（如 `$HOME/<tenant>/SW`），由发现报告 `csg_endpoints.pid/work_dir` 直接携带——**运行时全自洽，无需持久化环境表**；
   - **G-9 修复（`internal/agent/csg/locate.go`）**：`LocateCSGEndpoints` 必须优先保留 `PROC_LISTEN`（`DophiServer` 服务端 socket）的 `PID`/`WorkDir`/`ExePath`，`PROC_ESTABLISHED` 仅作为无 LISTEN 权限或远端 CSG 端点时的补充，**严禁客户端 socket 覆盖 LISTEN 侧元数据**；
   - **G-10 修复（`internal/agent/csg/discoverer.go`）**：`DiscoverAndFuse` 融合 L1 扫描进程时，不得在无 `--root-path` 时给整机所有进程无差别贴上当前查询的 `csgAddr`；必须根据选定 `csgAddr` 对应 `DophiServer` 推算出的规范化租户根路径（复用 `agentproto.InferProcessLaunchPath` / `ebpf.PathWithinPrefix`，禁止硬编码路径结构）对 L1 进程做归属过滤或按端点分别归属。
2. **归属缓存列**：`Process` 新增 `csg_endpoint`（与 `listen_ip`）缓存列（纳管/发现时由 `DiscoveredProcess.CSGEndpoint` 回填，`''` 表示未归属），**仅用于控制台展示、对账分桶与候选过滤，不作为执行时的最终拨号依据**；执行决策完全由 D1 管线现网解析。
3. **唯一约束演进（G-2 + Q3 收敛）**：
   - `uk_contract_proc_agent_arch`：`(agent_id, arch_process_id)` → `(agent_id, csg_endpoint, arch_process_id)`，允许同机多环境各自挂载同架构进程并存。平台尚未正式上线，沿用 ADR-34 §1.3 **Clean Cutover 原则**：发版前 `make reset-db`，不做存量迁移垫片；
   - `uk_contract_proc_agent_port`（Q3 修订）：基于 K4（端口池跨租户复用）与 K5（动态端口随重启漂移），不建议简单维持 `(agent_id, effective_listen_port)` 现状（否则跨租户动态复用同一端口时纳管必然频繁 `409`）。P1 将该部分唯一索引演进为 `UNIQUE (agent_id, csg_endpoint, effective_listen_port) WHERE effective_listen_port > 0`（同租户环境内防端口冲突，跨租户端口池复用不误杀），并在 `PhysicalReconciler` 观测到动态端口变化时刷新 `DISCOVERY` 纳管记录的缓存端口；
   - **全仓 1:1 假设同步解除**：所有以 `(agent_id, arch_process_id)` 为唯一假设的模块（`reconciler.go`、`enroll.go`、`live_cache.go`、`scheduler.go`、`gate_handler.go`、`static_topology.go`、`sim_planner.go`）在 P1 必须按 `(agent_id, csg_endpoint, arch_process_id)` 升级（特别是 `PhysicalReconciler.ReconcileAgent` 须遍历该 Agent 上全部已挂载的 `csg_endpoint` 分别巡检，防止多租户环境下误将其他租户的 `ServicePlacement` 判定失联并被 GC 清理）。
4. **执行模态框与安全代理边界（G-7）**：`csg_addr` 自由文本升级为**环境下拉**（数据源 = 经主控代理的 Agent `GET /agent/v1/csg/topology` 上报的端点列表 × 各端点租户归属 × 各端点下已纳管进程），**严禁前端直连 Agent**，主控端严格执行 `SHARED`/`PRIVATE` 所有权校验（越权返 `403`）；选定环境即 D1 管线的 L0 显式输入。
5. **排他租约粒度边界声明**：按 `models/agent.go` 既有模型，Agent 的 `RECORDING`/`REPLAY` 排他租约仍维持**单机 `Agent` 粒度**（同机多租户共用一个 Agent 时并发任务互斥排队），本 ADR 不将租约拆细到 `csg_endpoint` 粒度（可作为后续独立演进项）。

### D4：预检改造为“解析结果核验”与 eBPF PID 防外泄门禁（G-3）

**决策**：
1. Agent 预检链中“进程存在性检查”保留，语义收敛为对 D1 解析结果的核验：解析出的目标 `resolved_pid` 必须存活、归属选定环境租户根路径、监听 socket（IP:Port）与解析地址一致；纯 Mesh 进程豁免端口核对（维持 `IsPureMesh()` + cmd 定位 + 端口 0 的既有语义，`pkg/ebpf` 既有回归保持不变）。原“DB 端口比对拦截”职责并入 D1 的漂移自动适配 / strict pin。
2. **eBPF `target_pids_map` PID 一致性与防外泄硬门禁（安全红线）**：核查 `http_server.go:868-885` 与 `cros_probe.c:275-283` 可知，`IsProcessArmed(ProcessID)` 仅校验了主控挂载 ID，而内核 `cros_connect4` 按 `target_pids_map` 中的具体 OS PID 执行重定向。当 D1 自动适配到与 DB 登记不同的环境或重启后漂移的新 PID 且本次重放需要 eBPF 出站拦截时，**必须同时核验 D1 最终解析出的 `resolved_pid` 已在当前 eBPF `target_pids_map` 托管集合中且无绕过 `EgressProxy` 的存量下游长连接**；若未托管则拒绝放行（`409 PROCESS_NOT_ARMED`）或先同步刷新托管后检查重连，严守 `AGENTS.md`「重放 `MOCK_MISS` 严禁外泄至真实下游」红线。

### D5：审计与可复现——任务快照落库（补充 ADR-31，P0 零 DDL 衔接）

**决策**：每次重放任务落实测解析快照，记录 `resolved_dial_addr`、`resolved_transport`、`resolved_pid`、`resolved_csg_endpoint`、`resolve_source`（`EXPLICIT` / `CSG_SUB` / `L1_SCAN` / `DB_CACHE`）及 `registered_dial_addr`（DB 登记值对照）；`dial_target_adapted`（自动适配）与 strict pin 拦截均写 `SysAuditLog`（P2）。
- **P0 零 DDL 实现**：P0 阶段在不改数据库表结构的前提下，将上述解析快照结构化写入 `ReplayTask` **已有的 `csg_sandbox_report`（JSONB）字段**（`agentproto.CSGSandboxReport` 扩展字段），并透传展示；
- **P1 结构化列提升**：P1 Clean Cutover 时，同步将高频筛选与审计列（`resolved_csg_endpoint`、`resolve_source`、`resolved_dial_addr` 等）提升为 `ReplayTask` 独立列，满足 ADR-31 端到端审计与检索需求。

---

## 3. 分期实施计划

| 阶段 | 范围 | 验收标准 |
| :--- | :--- | :--- |
| **P0 热修复**（严格不动 schema） | 1. 修复 G-9（`locate.go` 优先保留 `PROC_LISTEN`）与 G-10（`discoverer.go` 按端点根路径过滤归属）；<br>2. 落地 D1 四级解析管线（覆盖套件/会话/单条调试/门禁，含多实例消解、多服务一致性校验、`trigger_source` 分档 strict pin）；<br>3. 落地 D2 双适配（`ListenIP` 透传 + `0.0.0.0` 回落 + 废除 `127.0.0.1` 硬编码 + 在线 mesh SUT 统一返 `422 CSG_DATAPLANE_MESH_UNSUPPORTED` 引导修复 K7）；<br>4. 落地 D4 预检核验与 `resolved_pid` eBPF 托管一致性门禁；<br>5. 落地 D5 解析快照写入 `ReplayTask.CSGSandboxReport` 与 `SysAuditLog` | 1. **解析与防误拨真机验收**：在 `198.51.100.10` 上分别选定 `31806` 与 `31800` 对 `BizService-BizService` 发起校验，准确解析出 `17278`（PID `20301`）与 `10053`（PID `20101`）且不互串；因现网 K7 未修，精准返回 `422 CSG_DATAPLANE_MESH_UNSUPPORTED` 指向 `cros_tcpadapter`；<br>2. **TCP 注入与漂移适配验收**（使用 TCP 沙箱实例或 K7 修复后真机）：将 DB 登记端口故意改错后，交互式重放自动适配成功并写 `dial_target_adapted` 审计；`CI_GATE` 触发同场景被 `409 DIAL_TARGET_DRIFT` 拦截；<br>3. **安全门禁验收**：解析到未入 `target_pids_map` 的跨租户 PID 时被 `409 PROCESS_NOT_ARMED` 拦截，零外泄 |
| **P1 环境贯通**（Clean Cutover） | 1. `Process` 表新增 `csg_endpoint`、`listen_ip` 并演进唯一索引 `uk_contract_proc_agent_arch` / `uk_contract_proc_agent_port`（`make reset-db`）；`ReplayTask` 提升解析快照独立列；<br>2. 解除全仓 `(agent_id, arch_process_id)` 1:1 假设（`reconciler.go` 多端点遍历、`enroll.go`、`live_cache.go`、`scheduler.go`、`gate_handler.go`、`static_topology.go`、`sim_planner.go`）；<br>3. 执行模态框升级为经主控代理（带 `403` 权限校验）的环境下拉（同步理顺 `PASSTHROUGH`/`CLIENT_INJECT` 入口） | 1. 同机多套租户栈（如 `31806` 与 `31800`）各自挂载同架构进程并存，跨租户复用端口池（K4）不再触发误冲突；<br>2. `PhysicalReconciler` 对多租户分别对账，不误退役其他租户 `ServicePlacement`；<br>3. 模态框选定 `31806` 环境后精准命中 `17278` 实例，`POST /api/gates/evaluate` 支持指定 `csg_addr` |
| **P2 体验增强** | 环境健康徽标（端点/进程/注册漂移事件流）、发现快照按环境分组视图、多实例候选选择 UI（承接 `409 AMBIGUOUS_TARGET` 候选清单一键指定） | 漂移事件在绑定工作台可见并可一键重新发现 |

## 4. 影响面清单

- **协议**：`pkg/agentproto`（`ProcessMonitorSpec.ListenIP` / `DiscoveredProcess.ListenIP`、`CSGSandboxReport` 解析快照扩展字段、执行诊断码 `DIAL_TARGET_DRIFT`、`AMBIGUOUS_TARGET`、`SERVICE_NOT_PUBLISHED`）。
- **Agent 发现与数据面**：
  - `internal/agent/csg/locate.go`（修复 G-9：优先保留 `PROC_LISTEN`）；
  - `internal/agent/csg/discoverer.go`（修复 G-10：按端点根路径过滤 L1 进程归属）；
  - `internal/agent/csg/sim_controller.go` & `pkg/csgdlink`（D1 运行时 SUB 解析、多实例消解与全策略共用底座）；
  - `internal/agent/server/http_server.go` & `csg_routes.go`（D4 预检监听核验 + `resolved_pid` eBPF 托管一致性门禁 + `resolveEffectiveCSGAddr` 改造）；
  - `pkg/ebpf/proc_scanner.go`（采集透传 `ListenIP`）；
  - `pkg/replay/executor.go`（废除 `127.0.0.1` 硬编码、D2 IP 解析与 `0.0.0.0` 回落、mesh 明确拦截）。
- **Server 控制面**：
  - `internal/server/diff/scheduler.go`（统一覆盖 `buildSessionExecReq` 会话/单条调试、`buildSuiteExecReq`、`ExecuteGoldenSuite` 与 `ExecuteGoldenSuiteSyncWithCSG`；环境过滤与快照落库）；
  - `handlers/gate_handler.go` & `handlers/golden_suite_handler.go` & `handlers/agent_handler.go`（`csg_addr` 环境维度入参、环境下拉代理接口及 `SHARED`/`PRIVATE` 越权 `403` 校验）；
  - `internal/server/discovery/reconciler.go`（P1 必须按已挂载全部 `csg_endpoint` 分别巡检）；
  - `internal/server/discovery/enroll.go` & `live_cache.go` & `sim_planner.go`（解除 `mountedByArch` 单键假设）；
  - `internal/server/topology/static_topology.go`（挂载校验与 `CompileProcessDownstreams` 限定同 `csg_endpoint` 防止跨租户串线）。
- **前端**：`GoldenSuiteExecuteModal.tsx`（经主控代理的环境下拉替代自由文本、收敛 `PASSTHROUGH`/`CLIENT_INJECT` 冗余选择）、录制/单条调试弹窗环境选择、绑定工作台环境列。
- **数据库**：P0 零 DDL（快照写入 `ReplayTask.CSGSandboxReport`）；P1 Clean Cutover（`make reset-db`）演进 `Process` 表（`csg_endpoint`、`listen_ip`、`uk_contract_proc_agent_arch`、`uk_contract_proc_agent_port`）与 `ReplayTask` 结构化快照列。
- **测试**：四级解析管线单测（逐级回退、归属核验、多实例消解四分支、多服务一致性、传输判定与 `422` 拦截）、G-9/G-10 发现隔离单测、D4 跨租户 `resolved_pid` 防外泄单测、双环境并存挂载-对账-执行 E2E（参照 `demo/csg_integration_test.go` 扩展）。

## 5. 开放问题（已全部拍板闭合）

- **Q1**（已拍板）：`strict pin` 按既有 `trigger_source` 四态分档——`MANUAL`/`SINGLE_DEBUG`/`GOLDEN_SUITE` 默认自动适配，`CI_GATE` 默认 strict；门禁任务定义可显式覆盖为自动适配（覆盖写审计）。
- **Q2**（已拍板）：不建独立环境实体表。环境身份 = CSG 端点 + 租户归属规则，`Process.csg_endpoint` 仅作缓存列；若后续 P2 事件流需要环境级元数据再评估升级。
- **Q3**（已拍板，v0.4.0 修订）：基于 K4（端口池跨租户复用）与 K5（动态端口随重启漂移），`uk_contract_proc_agent_port` 不维持无环境维度的跨租户互斥，P1 演进为 `UNIQUE (agent_id, csg_endpoint, effective_listen_port) WHERE effective_listen_port > 0`（同租户环境内互斥、跨租户端口池复用不误拦截），并在 `reconcile` 时刷新 `DISCOVERY` 观测端口。
- **Q4**（已拍板，v0.4.0 校准）：
  - *多实例选择*：精确匹配 ADR-34 全名（真机实证零重复、必唯一）→ 短名/前缀走 L2 归属过滤 → 仍 `N>1` 拒绝并列候选（`409 AMBIGUOUS_TARGET`），严禁取第一个；SUB 零命中回退 L3 或报 `404 SERVICE_NOT_PUBLISHED`。SUB 超时预算沿用 `enrichServicesByDlink` 既有逐服务预算（`defaultSubEnrichBudget` 8s 总预算 + 单操作 2s 上限）；
  - *mesh 注入边界*：在 K7（`cros_tcpadapter`）修复前，任何策略（含 `PASSTHROUGH`/`CLIENT_INJECT`/`MOCK_SERVER`）遇到在线纯 `dophi_mesh://` SUT 均**不可直拨**，统一返回 `422 CSG_DATAPLANE_MESH_UNSUPPORTED` 并直接引导修复 K7；仅平台控管的 `tcp://` 沙箱桩复用 `NormalizeFrameTransportForTCP`（`ucProtocol 4→1`）收敛路径，不新增帧路径；若未来需不等 K7 支持明文 mesh 直拨，再基于 `pkg/rpcmon/mesh_transport.go` 另立 ADR 评估。
