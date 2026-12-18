# 架构与活体契约治理 (`code-contract`) 管理面服务、微前端控制台与回归断言设计

当前菜单与操作入口见[工作台与页面组织](./09-workbench.md)。

- **文档编号**：`04-control-plane-and-web-console.md`
- **文档版本**：v1.24.1
- **更新日期**：2026-12-18
- **归属阶段**：阶段二：系统架构与数据模型设计 (`02-design`)
- **状态**：M1~M66 已交付 (`✅ 已交付`)；依据 `ADR-39` 规划基于录制 RPC 变异派生黄金用例与双栏交互工坊演进 (`M67 ~ M69`)
- **上位基线**：[`01-feature-matrix.md`](../01-features/01-feature-matrix.md) (v2.36.0)、[`01-system-architecture.md`](./01-system-architecture.md) (v1.17.0)、[`02-data-plane-and-cros-rpc-engine.md`](./02-data-plane-and-cros-rpc-engine.md) (v1.14.0)、[`03-architecture-elements-and-topology.md`](./03-architecture-elements-and-topology.md) (v1.16.0)、[`ADR-24`](../05-adr/24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md) ~ [`ADR-39`](../05-adr/39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md)

### 修订记录

| 版本 | 日期 | 作者 | 变更说明 |
| :--- | :--- | :--- | :--- |
| **v1.24.1** | **2026-12-18** | Codex | 区分共享环境的使用与配置，校准 MR 重跑、私有资源与共享录制的现行权限。 |
| **`v1.24.0`** | **2026-12-16** | **Architecture Team** | **沉淀 CROS `MNG` 握手全链路对齐与重放持久化 NUL 防御契约**：1. 更新 §1.2 `ExchangeAssembler` `MNG.acProcName` 方向+`bRspResult` 对端过滤及 `MNG_RAW` 元数据写入规则；2. 更新 §1.3 补充 PostgreSQL `jsonb`/`text` `SQLSTATE 22P05` NUL 防御（`SanitizeTextForPG` / `SanitizeJSONForJSONB`）、持久化失败 Fail-Closed（`markTaskFailed` + `defer` 守卫）与 `ReconcileStaleTasks` 滞留任务启动对账；3. 更新 §1.5 明确纯 `MNG` 握手不参与业务时间窗挂载且默认作为内置噪音隐藏；4. 更新 §4.3 补齐 `MngHeadSummaryDTO` 与 `BuildPacketAnatomy` 对 `MNG` / `MNG_RAW` 的分型渲染契约 |
| **`v1.23.0`** | **2026-12-09** | **Architecture Team** | **依据 [`ADR-39` v0.2.0](../05-adr/39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md)（`M67 ~ M69`）新增 §7 用例变异工坊、双轨预言机、指纹防篡改与草稿隔离设计**：补齐 `decoder` `ProtoFieldNodeDTO` 枚举/`oneof`/`map` 元数据与 `EncodeJSONToProtoPayload` 严格编解码、`mutate-debug` 异步调度与 `req_fingerprint` 校验、`ASSERTION_ONLY`（Rule #0 + 操作符矩阵）与 `RediffTask` 双轨分流、`buildSuiteExecReq` 去 `EgressMocks` 混池污染与旧 Agent `MOCK_MISS` 兜底降级、全栈 6 处 `item_status = 'ACTIVE'` 检查点、D6 模块负责人/管理员 RBAC 及双栏 `CaseMutationWorkbenchDrawer` |
| **`v1.22.0`** | **2026-12-08** | **Architecture Team** | **依据 [`ADR-38` v0.2.1](../05-adr/38-proto-ownership-materialization-and-automated-topology-adr.md)（`M64 ~ M66`）新增 §6 归属物化消费面与自动化控制台工作台演进** |
| **`v1.21.0`** | **2026-12-07** | **Architecture Team** | **依据 [`ADR-35` v1.1.0](../05-adr/35-proto-source-remediation-and-plan-apply-governance-adr.md)（`M58 ~ M60`）新增 §4.22 源码整改工作台 (`/proto-remediation`) 与跨工作台联动设计**：在「开发合规」分组新增第 16 个菜单项 `/proto-remediation`，补齐仓级总览、按规则分组 Diff 审阅、豁免沉淀、不可变冻结导出、`X-Remediation-Token` 管理、合入后自动核销及与 `/proto-pipeline`、`/dashboard`、`NotificationBell` 的三处联动 |
| **`v1.20.0`** | **2026-12-06** | **Architecture Team** | **依据 [`ADR-36` v1.2.0](../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md)（`M53 ~ M57`）新增 §4.21 全产品域强隔离运行底座、前端顶栏产品切换器与绑定工作台重塑设计**：补齐 `ProductContextMiddleware`、分产品 `ProductDecoderPool`/`protodoc` 缓存/`SSEBroker`/AST 查重/Pipeline 锁与去抖/`contract_product_ci_tokens`/分产品噪音规则/`Dashboard`、顶栏全局产品切换器与 `/architecture` 绑定治理台、及 `cmd/resetdb` 保留 5 张共享表与清理 `data/protos/` 洁净重建契约 |
| **`v1.19.0`** | **2026-11-29** | **Architecture Team** | **依据 [`ADR-33`](../05-adr/33-rpc-record-and-call-chain-terminology-unification-adr.md)（`M50` 规划）同步控制面与前端术语正名**：保留期配置键统一为 `rpc_record_retention_days`、移除旧深链重定向并统一前端工作台目录/组件/路由为 `CallChainWorkbenchPage` (`/call-chains`) 与 `RpcRecordTable`，精确区分调用链与数据库事务 |
| **`v1.18.0`** | **`2026-11-29`** | **Architecture Team** | **依据 [`ADR-32`](../05-adr/32-five-lines-flywheel-ux-dual-gate-and-audit-traceability-adr.md)（`M47 ~ M49`）更新管理面编排与控制台设计**：1. §4.1 校准「架构与契约对齐」和「调用核验与回归」菜单顺位，于 M49 将「开发合规」扩展为 6 组 15 项（新增 `/ci-gates`），并补充 `/discovery` 空态双引导、`/replay?trigger_source=&task_id=` 与 `/golden-suites?service_name=`；2. 新增 §4.20 详述 `CI_GATE` 只读可见性、`contract_ci_gate_runs` 全态落库与重启对账、`decoder.Registry` 事务后钩子 + `gitclient.BreakingAttributor`（`git log --first-parent -m` 兼容 Squash 与 Merge Commit）七态异步 MR 归因、`protodoc` 黄金覆盖率投影及大盘终态/零评估口径校准 |
| **`v1.17.0`** | **`2026-11-28`** | **Architecture Team** | **依据 [`ADR-31`](../05-adr/31-rpc-replay-end-to-end-audit-and-production-readiness-adr.md)（`M46`）完善控制面重放编排与前端工作台契约 (`D2`/`D3`/`D4`)**：1. §1.3 新增 Fail-Closed 回收红线（严禁回退 `rec.RawRspPacket`/`item.ExpectedRspPacket` 自比较）、共享 `evaluateReplayItem` 管线（`ONEWAY` 跳过 Layer 1）、`ActualPayload` `.pb` 解码落库、`CANCELLED` 防并发覆盖守卫、`RediffTask` 合并 `ExtraIgnorePaths`/`MaskRulesJSON` 且保留 `TIMEOUT`/`MOCK_MISS`/`ERROR` 异常并更新 `MockTrace`、`SSEBroker` 推送 `replay.item_done`/`replay.completed` 与 `csg_exec` `409 Conflict` 结构化错误包；2. §4.1/§4.5/§4.6 升级 `SinglePacketReplayDrawer` 迁移至 `arch_process_id` + `csg_strategy` + `/api/replay-tasks/:id` 轮询闭环，解耦 `ReplayTaskCreatorModal` 源/目标过程选择并联动 `/discovery` 就绪检查与 `ReplayTaskTable`/`ReplayReportDrawer`/`HeaderAssertionCard` 精确计数展示 |
| `v1.8.0` | `2026-11-11` | Architecture Team | 同步 ADR-16 (`v1.0.0`) 多实现服务契约及契约实现覆盖率 |
| `v1.9.0` | `2026-11-13` | Architecture Team | 同步 [`ADR-17`](../05-adr/17-topology-single-layer-drilldown-and-layout-ux-adr.md) (`v1.0.0` / `M21`) 单层平铺下钻、4 组工具栏与智能连线 |
| `v1.9.1` | `2026-11-13` | Architecture Team | 依据 [`ADR-17` (`v1.1.0`)](../05-adr/17-topology-single-layer-drilldown-and-layout-ux-adr.md) 加固 §4.2 与 §4.9 |
| `v1.10.0` | `2026-11-13` | Architecture Team | 依据 [`ADR-18` (`v1.1.0`)](../05-adr/18-proto-full-lifecycle-and-git-mr-governance-adr.md) (`M22~M25`) 全面补齐 Proto 全生命周期治理与 Git/MR 门禁设计 |
| `v1.11.0` | `2026-11-13` | Architecture Team | 依据 [`ADR-18` (`v1.2.0`)](../05-adr/18-proto-full-lifecycle-and-git-mr-governance-adr.md) (`M22~M26`) 检视修订 Monorepo Bundles、原位评论、定向 SSE 与跨机 `code-notifier` |
| `v1.12.0` | `2026-11-15` | Architecture Team | 依据 [`ADR-19` (`v1.0.0`)](../05-adr/19-proto-contract-ia-unbundling-and-four-workbenches-adr.md) (`M27`) 拆解重构 Proto 控制台信息架构 |
| `v1.13.0` | `2026-11-18` | Architecture Team | **依据 [`ADR-21` (`v2.1.0`)](../05-adr/21-csg-aware-agent-service-discovery-and-replay-mock-adr.md) (`M28`) 增补 CSG 控制面协同编排与前端工作台设计**：1. 更新 §1.2 录制期 `csg_snapshots` 固化、`EVENT_CSG_OBSERVATION` 接收与 §1.3 重放调度器四档 `csg_strategy`（`PASSTHROUGH`/`CLIENT_INJECT`/`PUB_STUB`/`MOCK_SERVER`）及 `CSGSandboxReport` 门禁订阅核验；2. 更新 §2.1 `decoder.Registry` 加载 `ModuleService.proto_service_name` 至 `ServiceAliases` 及 PID 后缀归一化解码；3. 新增 §4.11 `/agents` CSG 现网拓扑透视与一键蓝图导入抽屉 & `/replay` 四档 CSG 仿真策略选择器完整 TypeScript 契约 |
| `v1.14.0` | `2026-11-19` | Architecture Team | **依据 [`ADR-22` (`v2.0.0`)](../05-adr/22-pluggable-transport-driver-and-mesh-capture-adr.md) 与 [`ADR-23` (`v1.1.0`)](../05-adr/23-dophi-mesh-uprobe-bypass-capture-adr.md) (`M29`) 同步多传输协议解析与跨传输重放控制面设计**：1. 更新 §1.2 `ExchangeAssembler` 通过 `resolveTransportProto(env.TransportProto, comm.TransportProto)` 零 DDL 迁移落盘 `transport_proto = 1 \| 4`；2. 更新 §1.3 重放调度器对 Mesh 录制批次经 `MOCK_SERVER` / `PUB_STUB` 改道 TCP 无缝放行；3. 更新 §4.3 `CommHeadAnatomyDTO` 精确映射 `4 -> "RPC_TRANSPORT_MESH"` (`"CSE.TCP" + MESH(4)`) 与 §4.11 `HandshakeResp.transport_drivers` 驱动能力展示 |
| **`v1.15.0`** | `2026-11-25` | Architecture Team | **依据 [`ADR-24` (`v1.1.0`)](../05-adr/24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md) (`M30a ~ M32`) 增补现网发现引擎、控制台 IA 与渐进治理设计** |
| **`v1.16.0`** | **`2026-11-28`** | **Architecture Team** | **同步 `M30a~M45` 全量交付及 [`ADR-25`](../05-adr/25-noise-service-filtering-and-traffic-denoising-adr.md) / [`ADR-30`](../05-adr/30-contract-library-and-three-lines-ia-adr.md) 演进**：1. 更新 §4.1 菜单矩阵为当前 **6 组 14 项**（`全局概览` · `契约库与构建` · `架构与契约对齐` · `调用核验与回归` · `开发合规` · `系统与环境`）；2. 新增 §4.19 阐述六组十四项主线 IA、契约库三视图与双视图目录树/图谱优化、`ADR-25` 降噪视图及 `/proto-governance?gov_tab=breaking-audit` 非阻断破坏性变更审计台 |

---

## 1. Server 控制面核心服务与调度编排 (`internal/server`)

```mermaid
flowchart TB
    subgraph Handlers["Gin HTTP / SSE 控制器层 (handlers/)"]
        H_Arch["架构与拓扑 API"]
        H_Proto["Proto 编译 / 文档 / 源码 API"]
        H_Git["Git 同步 / MR Webhook / 规则 API"]
        H_Agent["Agent 纳管 API"]
        H_Rec["录制与 RPC 记录查询 API"]
        H_Replay["重放与 Diff 报告 API"]
        H_Notif["持久化通知中心 API"]
        H_SSE["SSE 实时推送 (/api/events)"]
    end

    subgraph CoreServices["控制面领域引擎层 (internal/server/)"]
        SecSvc["security (AES-256-GCM / SafeDialer SSRF / 常量验签)"]
        TopoSvc["topology.Engine (架构树 / layer_level / 静态推导 / 一致性验证)"]
        DecoderSvc["decoder.Registry (protocompile / atomic 缓存 / dynamicpb / Breaking AST)"]
        DocSvc["protodoc.Extractor (SourceCodeInfo / @标签 / 黄金&缺省样例 / Markdown)"]
        LinterSvc["linter.Engine (规则矩阵 / 词库 / 3s LLM / 倒排桶重复 AST)"]
        GitSvc["gitclient.SyncAndGate (无状态 REST/memfs / MR 虚拟树 / Merge 自动编译)"]
        NotifySvc["notify.Dispatcher (站内持久通知 / code-notifier / SMTP)"]
        DashSvc["dashboard.Overview (三维健康分 + F-24 静态合标率)"]
        HubSvc["hub.Manager (10s 心跳 / WS 接收池 / SSE 广播总线)"]
        RecSvc["recorder.Orchestrator (多进程协同编排 / 发起序 SeqNo + SNO 配对 / 批量落盘)"]
        CallGraphSvc["callgraph.Engine (DOTR 调用树 / 跨跳缝合 / 参数与实体血缘)"]
        ReplaySvc["diff.ReplayScheduler (ScopedMock 闭包组装 / 优先级状态聚合)"]
        DiffSvc["diff.AssertionEngine (协议头 + protoreflect 双层 Diff)"]
        Cleaner["recorder.RetentionCleaner (30天 TTL 分批清理)"]
    end

    H_Arch --> TopoSvc
    H_Proto --> DecoderSvc
    H_Proto --> DocSvc
    H_Git --> GitSvc --> DecoderSvc
    GitSvc --> LinterSvc
    GitSvc --> NotifySvc
    GitSvc --> SecSvc
    LinterSvc --> SecSvc
    NotifySvc --> SecSvc
    NotifySvc --> HubSvc
    H_Notif --> NotifySvc
    H_Agent --> HubSvc
    H_Rec --> RecSvc
    H_Rec --> CallGraphSvc
    H_Replay --> ReplaySvc --> DiffSvc
    ReplaySvc --> CallGraphSvc
    H_SSE --> HubSvc
    HubSvc -- "原始信封帧流" --> RecSvc
    HubSvc -- "重放结果帧" --> ReplaySvc
    RecSvc --> DecoderSvc
    RecSvc --> TopoSvc
    DocSvc --> DecoderSvc
    DashSvc --> TopoSvc
    DashSvc --> LinterSvc
    DiffSvc --> DecoderSvc
```

### 1.1 多 Agent 信封路由与双轨分发管道 (`hub.Manager` & `recorder.Orchestrator`)

当多台公私域 Agent（`SHARED` 或个人 `PRIVATE`）同时处于不同用户的活跃会话时，Server 基于 56B `EnvelopeHeader` 执行租约核验与**「快轨 SSE 实时推送 + 慢轨异步配对双模落盘」**双轨无阻塞分流：

```mermaid
flowchart LR
    subgraph Agents["多台数据面 Agent (公私隔离 / 单机单租约)"]
        Ag1["SHARED Agent_1 (WS 二进制流)"]
        Ag2["PRIVATE Agent_2 (WS 二进制流)"]
    end

    subgraph Hub["hub.Manager (接收与双轨路由层)"]
        LeaseChk["信封头解析 + 活跃租约核验 (SessionID == Agent.LeaseRefID)"]
        FastHead["pkg/crosrpc 极速提取公共头与会话头"]
        SSEBus["Track A 快轨: SSE 广播总线 (按 session_id 与公私权限过滤)"]
    end

    subgraph SlowTrack["Track B 慢轨: 连接哈希分片异步落盘池 (N = NumCPU)"]
        Shard["一致性分片 fnv64a(session_id, process_id, dir, conn_key)"]
        PairWin["ExchangeAssembler (2s 滑动配对窗口: ullSNO 聚合 REQ + RSP_SEG/RSP)"]
        Decode["decoder.Registry 动态反序列化 + topology.Engine 模块穿透"]
        BatchDB["微批聚合器 (200 行 或 200ms CreateInBatches)"]
    end

    PG[("PostgreSQL contract_rpc_records (raw_req_packet + raw_rsp_packet + payload_json)")]
    Browser["前端监控台 (/api/events SSE)"]

    Ag1 --> LeaseChk
    Ag2 --> LeaseChk
    LeaseChk --> FastHead
    FastHead -- "非阻塞扇出 (满载跳跃预览)" --> SSEBus --> Browser
    FastHead -- "有界队列投递" --> Shard --> PairWin --> Decode --> BatchDB --> PG
    BatchDB -. "补推 rpc_record.persisted 绑定正式 record_id" .-> SSEBus
```

1. **周期心跳、Single-Flight 自动预挂补齐 (`Auto-Rearm`)、离线熔断与悬空租约自愈**：
   - 后台协程按 `10s` 间隔并发探活所有已登记 Agent（`GET /agent/v1/handshake`，超时 `3s`），刷新 `status = 'ONLINE'`、`last_heartbeat_at`，核对 `ActiveLeaseType / ActiveRefID` 与规范化预挂载摘要 `ArmedDigest`；
   - **Single-Flight 版本化预挂对账与指数退避**：当在线且空闲（`lease_type == ''`）的 Agent 返回的 `ArmedDigest` 与 `contract_agents.expected_armed_digest` 不一致或 `BootID` 刷新时，`hub.Manager` 在单机互斥锁 `rearmMu[agentID]` 保护下携带最新 `mounts_revision` 调用 `PUT /agent/v1/monitors/arm` 补齐待命探针并回写统一七态 `probe_status`；若遇 `CAP_DENIED`/`ERROR` 等持久性错误自动进入 `10s -> 30s -> 60s -> 300s` 指数退避（配置变更或手动触发立即重置退避）；
   - 连续 **3 个周期（30s）** 探活失败则将数据库状态切换为 `OFFLINE`、将该 Agent 名下挂载进程 `probe_status` 同步置为 `'OFFLINE'`，**自动释放残留排他租约**并将关联录制批次或重放任务置为异常终止，防止共享测试环境 Agent 发生死锁挂死。
2. **Track A 快轨（前端 SSE 实时预览推送）**：
   - 为每个已认证订阅者分配容量为 `128` 的缓冲 Channel；推送前严格校验订阅者对目标 `session_id` 的访问权（`PRIVATE` 批次仅推送给 `owner_id` 本人及 `contract_admin`）；
   - Channel 瞬时满载时仅跳过实时预览通知，绝不反向阻塞 WebSocket 读取协程与 Track B 落盘管道，确保端到端呈现延迟 `<= 1s`。

### 1.2 预挂就绪零重启录制编排与无损+结构化双模落盘流水线 (`recorder.Orchestrator`)

1. **多进程排他租约获取、有序采集闸门、CSG 控制面快照捕获与停录不断连**：
   - 校验发起人对所选 `target_process_ids` 所属环境 Agent 的访问权（普通用户可组合本人 `PRIVATE` Agent 与当前空闲的任意 `SHARED` 环境 Agent），固化 `process_snapshots` 进程蓝图快照（解耦日后卸载挂载实例）与 `endpoint_snapshots` 下游端点映射快照（`[{endpoint, arch_process_id, source}]`，供多实现服务契约 `EGRESS` 调用历史幂等定位目的实现模块，[`ADR-16`](../05-adr/16-multi-implementation-service-contract-adr.md)），**并在启用 CSG 发现的环境中于开录前抓取首版 CSG 服务/实例快照初始化 `csg_snapshots`**；按 `agent_id` 升序调用 `AcquireAgentLeases` 原子加锁（冲突立即返回 `409 Conflict` 及持锁人信息）；
   - 并发调用各 Agent `PUT /agent/v1/monitors/sync` 下发 `[]ProcessMonitorSpec`（携带 `CSGServiceNames` 与 `CSGAddr`）：Agent 实时复检 `/proc/<pid>/fd` 后按序先注入 `activeSessionID` 并开启 `EgressProxy` `CAPTURING` 分帧（目标 PID 默认全出站透明代理；对首包匹配 `"DLNK"` 的连接旁路挂载 `csgdlink.Observer`，经 WebSocket 信封 `0x08 (EVENT_CSG_OBSERVATION)` 实时推送 `SUB`/`SUB_ACK`/`PUB`/`NOTIFY` 观测结果，由控制面幂等并入 `contract_recording_sessions.csg_snapshots`，**绝不干扰 `pkg/crosrpc.StreamFramer`**）、再预热存量已建立入站 FD 至 `ing_conn_map` 并动态挂载入站读写钩子（已 `ARMED` 进程 **0ms 零重启开录**，`DISARMED` 进程兜底临时挂载），将最新诊断写入 `contract_recording_sessions.process_diagnostics`；WebSocket 读取协程将真实采集 `agt.ID` 透传至 `ExchangeAssembler.Feed(agt.ID, env, payload)`（禁止硬编码 `agent_id = 1`）；
   - 录制正常结束或触发上限时，严格调用 **`POST /agent/v1/monitors/{sessionId}/stop`**（携带路径参数 `sessionId`）：Agent 先卸载入站读写钩子 -> `200ms` 在途应答排空 -> 卸载 `csgdlink.Observer` 并将 `EgressProxy` 拨回 `PASSTHROUGH` 并清零 `activeSessionID`（**不断开业务 TCP 长连接**） -> 发送 `EVENT_SESSION_DRAINED` 并释放本地 `RECORDING` 租约，主控在统一收尾函数中原子释放全部 DB 租约。
2. **双阈值自动停录守卫**：
   - 内存原子维护当前批次 `capturedFrames` 与启动定时器 `time.AfterFunc(MaxDuration)`（默认 `30 分钟` / `100,000 帧`）；任一阈值触发时自动向全部参与 Agent 发送 `/stop`、刷空配对窗口并释放租约，状态落盘为 **`COMPLETED_BY_LIMIT`**。
3. **Track B 慢轨：连接内 `ullSNO` 往返配对与双模归档 (`ExchangeAssembler`)**：
   - **无锁分片亲和**：按 `(session_id, process_id, direction, conn_key)` 哈希路由至固定 Worker，保证同一 TCP 连接上的 `REQ`、`RSP_SEG` 与 `RSP` 100% 由同一协程串行处理；
   - **单行往返聚合与发起序锚定规则（Exchange-per-Row，目标吞吐 `>= 2000 帧/s`，[`ADR-12`](../05-adr/12-packet-causality-call-tree-and-sequence-ux-adr.md)）**：
     - **请求到达瞬间原子分配发起序号 (`SeqNo`)**：每个活跃录制批次维护 `atomic.Int64` 序号器 `sessionSeq`；收到任意 `REQ` 首帧创建挂起项瞬间（以及 `ONEWAY`、`MNG`、`RSP_ORPHAN` 到达瞬间）立即执行 `seqNo = sessionSeq.Add(1)` 绑定至挂起上下文，彻底根治因下游 `EGRESS RSP` 先于父 `INGRESS RSP` 完成落盘而导致的列表父子倒挂；
     - **连接级 `MNG.acProcName` 对端身份缓存与 `MNG_RAW` 语义落盘**：当某 `(session_id, process_id, conn_key)` 捕获到 `ucMsgType ∈ {5, 6, 7}` (`MNG`) 握手管理帧且 `MngHead.ProcName` 非空时，**仅在满足对端自报条件 `(Direction != EGRESS && !bRspResult) || (Direction == EGRESS && bRspResult)` 时**写入 Worker 本地字典 `connPeerProc[connKey]`，避免同连接本端握手帧覆写 `peer_proc_name`；`MNG` 记录落盘时固定设 `decode_status = 'MNG_RAW'`（截断时为 `'TRUNCATED'`），并将 `mng_msg_type`、`mng_role / mng_role_name`、`mng_type / mng_type_name`、`mng_rsp_result`、`mng_proc_name`、`mng_proc_ret` 写入 `headers_json.meta`；
     - **`ONEWAY` 单向请求**（`ucMsgType == 2 && ucReqType == 3`）：无需等待应答，直接组装 `raw_req_packet = frame`、`raw_rsp_packet = nil`、`payload_json = {"req": reqObj, "rsp": null}`；
     - **标准 `UNARY` 与多段流式 `STREAM_RSP`**：收到 `REQ` 时携带已分配的 `seqNo` 暂存至 Worker 本地 `pendingMap[(process_id, direction, conn_key, sno)]`；后续收到 `ucMsgType == 4 (RSP_SEG)` 时按序追加分片字节至 `rspBuf` 并递增 `rsp_seg_count`；收到终结帧 `ucMsgType == 3 (RSP)` 时弹出配对项，无损拼接 `raw_rsp_packet`（可通过 `crosrpc.SplitFrames` 零歧义逐片还原），组装 `payload_json = {"req": reqObj, "rsp": rspObjOrSegArray}`，提取轻量调用图摘要 `headers_json.meta`（含 `peer_proc_name`、`biz_error`、`biz_status_summary` 及顶层实体主键摘要 `produced_entities / consumed_entities`），并精确计算微秒级往返耗时 `latency_us = (rspCapturedAtNs - reqCapturedAtNs) / 1000`；
     - **自适应配对超时与孤立帧兜底**：
       - 滑动配对超时时间基于报文会话头动态计算：取 `max(ReqHead.uiTimeOutSecondLimit, 30s)`；
       - 若收到 Agent 投递的 `EVENT_CONN_CLOSED` 连接关闭事件，立即刷空该连接的所有挂起请求，置为 `exchange_type = 'REQ_ONLY'` 落盘；
       - 连接中途切入捕获到的无头孤立应答以 `exchange_type = 'RSP_ORPHAN'` 落盘（`raw_req_packet = nil`）；连接管理帧以 `exchange_type = 'MNG'` 归档；
       - 每个 Worker 设立最大 `10000` 条挂起请求预算，防止慢连接恶意泄漏内存；
   - **多传输底座协议解析与零 DDL 迁移归档（`ADR-22 v2.0 D3`）**：`ExchangeAssembler` 在 `processFrame` 与 `buildSingleRecord` 中执行 `resolveTransportProto(env.TransportProto, comm.TransportProto)`（优先取 56B 信封偏移 `26` 的 `TransportProto`，为 `0` 时回退 `comm.TransportProto`，仍为 `0` 缺省 `1 = TCP`），直接写入既有列 `contract_rpc_records.transport_proto`（`1 = TCP`、`4 = MESH`），全链路解码、因果树与拓扑一致性比对 100% 传输无关；
   - **微批写入**：每凑满 `200` 条往返记录或每 `200ms` 触发一次 GORM `CreateInBatches` 分区表写入。

### 1.3 跨 Agent 同构重放调度器、CSG 三模策略编排与多请求明细持久化 (`diff.ReplayScheduler`)

1. **权限、快照解耦同构兼容性、就绪硬门禁、CSG 策略适配与排他租约校验**：
   - 校验选定的 `INGRESS` 往返记录均属于同一 `session_id` 与同一源进程 `source_process_id`，且 `is_replayable == true`（`raw_req_packet` 非空且未被 4MB 截断）；
   - 调用基于 `session.ProcessSnapshots` 与统一 `ContractResolver` 解耦的 `topology.ValidateReplayProcessCompatibility`（即使源环境 Agent 日后已卸载原挂载实例亦不受阻碍；针对多实现服务契约的 `INGRESS` 调用，按录制时源进程快照 `sourceSnap` 中承载的具体实现模块 `M_impl` 核验目标进程同构性，[`ADR-16`](../05-adr/16-multi-implementation-service-contract-adr.md)），校验发起人对录制素材与目标进程 `target_process_id` 所属环境 Agent 的权限及模块同构性（**当 `csg_strategy == CLIENT_INJECT` 时允许目标 `listen_port == 0` 动态寻址；`PASSTHROUGH` 等静态端口模式仍要求 `listen_port > 0`**）；
   - **CSG 仿真策略校验与跨传输 (`Mesh ➔ TCP`) 快照装配（`ADR-21` / `ADR-22 v2.0 D5`）**：校验入参 `csg_strategy ∈ {PASSTHROUGH, CLIENT_INJECT, PUB_STUB, MOCK_SERVER}`（空值默认 `PASSTHROUGH`），持久写入 `contract_replay_tasks.csg_strategy`；从录制会话 `session.CSGSnapshots`（或黄金套件明细 `item.CSGSnapshots`）读取固化快照列表填入 `ExecuteReplayReq.CSGSnapshots` 与可选 `CSGAddr`；对于录制自 `dophi_mesh`（`transport_proto = 4`）的资产，主控原样下发二进制录制帧（不改动原始数据库记录），由 Agent 侧 `MockCSGServer` 改写 `dophi_mesh:// -> tcp://` 放行并在 `ReplayExecutor` / `HealResponseFrames` TCP 发送副本中原地将 `ucProtocol (4 -> 1)` 归一化，回收后 `DiffLayer1Header`（对 `ucProtocol` 传输层差异不判错，仅比对 `MsgType`、`StatusCode`、`RspMsgNo` 与 Payload）自动完成跨传输回归比对；若 Agent 预检返回 `CSG_SERVICE_ALREADY_PUBLISHED`，主控原子释放租约并映射为 **`409 Conflict`** 透传；仅当 `CLIENT_INJECT` 遇现网目标仅发布纯 `dophi_mesh://` 且无 TCP 监听返回 `CSG_DATAPLANE_MESH_UNSUPPORTED` 时，映射为 **`422 Unprocessable Entity`** 明确提示切换 `MOCK_SERVER`；
   - **重放零外泄前置硬门禁与历史 `EGRESS` 端点自动并集（[`ADR-11`](../05-adr/11-single-process-bidirectional-capture-and-recording-ux-adr.md) & [`ADR-16`](../05-adr/16-multi-implementation-service-contract-adr.md)）**：主控自动取「`CompileProcessDownstreams(target)` 静态推导下游端点（含展开 `DISPATCH` 多实现契约的全部实现进程端点并标记 `dst_tag = ArchProcess.Code`）$\cup$ 源录制批次中该源进程实测捕获的全部 `EGRESS` 记录 `DstAddr (IP:Port)`」合并写入 `ExecuteReplayReq.ProcessSpec.Downstreams`（附带 `CSGServiceNames`）；实时核验目标进程就绪态（若处于 `WAITING_PROC` 或非豁免模式下持有指向 Mock 端点集的 `NEED_RECONNECT` 直连，**拒绝启动返 `409 Conflict`**）；
   - 对目标进程所属 Agent 获取 `REPLAY` 排他租约（冲突立即返回 `409 Conflict`）。
2. **重放生命周期状态机、CSG 三模协同与 `CSGSandboxReport` 回收**：
   - **状态机流转**：`PENDING` -> `RUNNING`（Agent 根据 `CSGStrategy` 执行：`PASSTHROUGH` 直连 `ListenPort` + `REPLAY_MOCK`；`CLIENT_INJECT` 通过 `csgdlink.Sub` 解析最新 `tcp://ipv4` 注入；`PUB_STUB` 前置 `Sub==0` 后注册本地 TCP Mock 桩并禁止 `GET_BIND_ADDR`；`MOCK_SERVER` 在 `REPLAY_MOCK` 下分流 `"DLNK"` 至内置 `MockCSGServer`） -> `COMPLETED / CANCELLED / FAILED`；
   - **按 `RecordID` 因果子树组装 `ScopedEgressMocks` 与 `dst_tag` 多实现隔离（[`ADR-12`](../05-adr/12-packet-causality-call-tree-and-sequence-ux-adr.md) & [`ADR-16`](../05-adr/16-multi-implementation-service-contract-adr.md)）**：从 `contract_rpc_records` 按 `req_captured_at_ns ASC, seq_no ASC, id ASC` 提取选定 `INGRESS` 记录组装 `IngressItems: []ReplayIngressItem{RecordID, RawReq}`，并调用 `callgraph.BuildReplayClosure` 切分专属 `ScopedEgressMocks[recordID]` 与 `GlobalFallbackMocks`（填充 `DstTag`），纯二进制下发 Agent；
   - **双轨可靠回收与 `CSGSandboxReport` 审计持久化**：
     - 重放执行进度与结果通过 WebSocket `EVENT_REPLAY_ITEM_DONE` / `hub.SSEBroker.BroadcastReplayItemDone` (`replay.item_done`) 与 `BroadcastReplayCompleted` (`replay.completed`) 实时推送至订阅 `/api/events` 的前端工作台（`hub.SSEBroker` 原生承载广播方法，严格遵守 `internal/server/diff` 不反向依赖 `handlers` 包的架构防腐边界），同时支持通过 `GET /agent/v1/replays/:taskId/result` 幂等拉取结构化 `Items` 与 `MockEvents`；
     - **Fail-Closed 回收与共享评估管线 (`D2` / `ADR-31`)**：主控优先读取 `ReplayTaskResultResp.Items`（向后兼容旧 `Details` JSON 数组）。**严禁在缺失 `actual_rsp_hex` 或响应切片为空时回退 `rec.RawRspPacket` / `item.ExpectedRspPacket` 执行“自比较伪绿”**——当目标 Agent 判定非 `ONEWAY` 入口条目的 `ActualRspHex` 缺失或分帧/解析失败时，强制 Fail-Closed 判定为 `ERROR`（`failed_layer = 1`）。录制批次重放、黄金套件重放与 `RediffTask` 统一收口于共享函数 `evaluateReplayItem`（`ONEWAY` 跳过 Layer 1，`ActualPayload` 解码持久化，`FailedLayer` 持久化，`lifecycle_state != 'CANCELLED'` 防并发覆写守卫，`csg_exec` `409 Conflict` 结构化错误包透传，`RediffTask` 合并 `ExtraIgnorePaths`/`MaskRulesJSON` 并保留 `TIMEOUT`/`MOCK_MISS`/`ERROR` 且刷新 `MockTrace`）；
     - `ReplayTaskResultResp.CSGSandboxReport`（`MOCK_SERVER` 下由 `MockCSGServer.Snapshot()` 导出）完整持久化至 `contract_replay_tasks.csg_sandbox_report`，并作为 `POST /api/gates/evaluate`（`F-27`）校验被测进程沙箱期 `SUB` 合规性的权威依据；
     - 每条请求重放回收的实际原始应答帧（`actual_rsp_packet` bytea）、`actual_payload`、`failed_layer` 及双层比对结果独立持久化至 **`contract_replay_items`** 表，支持前端标准服务端分页查询（含 `?record_id=` 过滤与 Anti-IDOR 校验）及 `ReplayTask`/`ReplayItem` 派生汇总计数实时水合！
     - **PostgreSQL JSONB/TEXT NUL 防御、持久化 Fail-Closed 与滞留任务启动对账**：Go `json.Marshal` 会将非法 UTF-8 替换为合法 `\uFFFD`，但会原样保留 `\u0000`，而 PostgreSQL `jsonb` 与 `text` 列均以 `SQLSTATE 22P05` 拒写 NUL。因此写入 `contract_replay_items` 与 `contract_replay_tasks` 前统一经 `internal/server/diff/sanitize.go`（`SanitizeTextForPG`、`SanitizeJSONForJSONB` 配合 `json.Decoder.UseNumber()` 保留 64 位整数精度）递归清洗 `mock_events`、`observed_egress_calls`、`csg_sandbox_report`、`mock_trace`、`field_diffs`、`actual_payload` 等全部文本与 JSONB 列；**严禁吞掉 `Create`/`Updates` 写库错误**，任意持久化失败必须写日志并调用 `markTaskFailed`（含降级无报告更新兜底）收敛为 `FAILED` 并广播 SSE；轮询评估协程退出前通过 `defer` 守卫（含 `recover()`）保证未达终态的任务强制按 `FAILED` 收敛；控制面轮询上下文（`calcReplayPollTimeout`）与 Agent 租约 TTL（`calcReplayLeaseTTL`）按任务总超时预算 `min(timeout_ms × max(total_requests, 1), 30m)` 分别叠加 `10s` 与 `120s` 计算；控制面启动恢复流水线（`cmd/server/main.go`）调用 `ReplayScheduler.ReconcileStaleTasks`，将 `lifecycle_state IN ('ARMED', 'INJECTING')` 且超过任务总超时预算 `+ 60s`（`calcReplayStaleThreshold`）未更新的滞留任务自动收敛为 `FAILED`、释放租约并广播 SSE。
3. **多请求状态聚合优先级定律**：
   单条请求及整包重放任务的最终 `result_status` 严格遵循以下全序优先级取最高异常级别：

   $$\text{ERROR} \succ \text{TIMEOUT} \succ \text{MOCK\_MISS} \succ \text{FAILED} \succ \text{PASS}$$

### 1.4 历史RPC 记录保留期自动清理器 (`recorder.RetentionCleaner`)

每 `6 小时` 巡检一次超过保留期（默认 `30 天`，配置项 `rpc_record_retention_days`）且非活跃状态的录制批次，按每批 `5000` 行分批删除关联RPC 记录与过期会话，避免长事务锁表，并通过 `commonAudit.Push` 写入一条系统级清理审计记录。

### 1.5 DOTR 因果调用树、跨进程跳点缝合与数据流血缘引擎 (`internal/server/callgraph`, [`ADR-12`](../05-adr/12-packet-causality-call-tree-and-sequence-ux-adr.md))

为支撑 `/call-chains` 默认「调用树 + 内联迷你甘特瀑布条」、交互式 UML 时序泳道图及有状态重放闭包预览，`internal/server/callgraph` 提供以下五大确定性纯算法能力：

1. **批量架构水合与连接短编号消歧 (`HydrateRecordSummaries`)**：
   - 一次性批量加载批次涉及的 `Module` 字典与 `RecordingSession.ProcessSnapshots`（辅以存活 `Process` 表兜底），`O(1)` 回填每条记录的 `src_module_name`、`dst_module_name`、`process_name`、`arch_process_name` 及 `headers_json.meta.peer_proc_name`（来自同连接 `MNG.acProcName`）；
   - 按连接首次出现时序为批次内每个唯一 `(process_id, conn_key)` 生成紧凑短编号 `Conn#1, Conn#2, ...`，消除不同 TCP 长连接各自独立递增 `ullSNO`（如两条不同连接均出现 `SNO=1002`）引发的视觉混淆。
2. **多进程 `EgressProxy` 跨跳合并缝合 (`StitchCrossProcessHops`)**：
   - 当同一录制批次纳管了上下游多个业务进程（$P_1 \rightarrow \text{EgressProxy} \rightarrow P_2$）时，`EgressProxy` 代拨会产生新客户端临时端口，导致 $P_1.\text{EGRESS}$ 与 $P_2.\text{INGRESS}$ 四元组不同；
   - **一级权威匹配 (`DOTR_EXACT`)**：在同一非空 `TraceID` 内，将满足 `i.Direction == INGRESS && i.ProcessID != e.ProcessID && (i.SpanID == e.SpanID || i.FatherSpanID == e.SpanID) && i.ServiceName == e.ServiceName && i.Operation == e.Operation` 且时间距离最近的单条未配对入站记录与出站记录 $e$ 双向缝合（记录 `linked_peer_record_id` 并估算单跳网络传输耗时 `net_hop_us = max(0, e.latency_us - i.latency_us)`）；
   - **二级指纹兜底 (`FINGERPRINT_INFERRED`)**：针对无 `TraceID` 报文，按 `(ServiceName, Operation, ReqPayloadSHA256, DstPort)` 相等且 `|i.ReqCapturedAtNs - e.ReqCapturedAtNs| <= 50ms` 缝合。
3. **DOTR 主路径调用树构建、同层兄弟分类与甘特坐标归一化 (`BuildCallChains`)**：
   - **父子挂载与安全边界**：优先在同一 `TraceID` 内依据 `child.FatherSpanID == parent.SpanID`（兼容同进程内 `EGRESS` 继承入口 `INGRESS` 上下文）挂载子孙节点；无 `TraceID` 的孤儿 `EGRESS` 回退在同 `(session_id, process_id)` 内寻找满足 `[parent.ReqNs - 500μs, parent.RspNs + 500μs]` 的最内层入口 `INGRESS` 挂载（标记 `TEMPORAL_INFERRED`）；**`exchange_type = 'MNG'` 的握手帧严禁参与业务时间窗父子挂载（既不作为子调用挂入业务 `INGRESS`，也不作为父节点挂载 `EGRESS`），并在 `hide_noise = true` 时作为内置可隐藏噪音过滤（仅显式筛选 `exchange_type=MNG` 或关闭 `hide_noise` 时展示）**；强制执行 `visited` 破环保护、最大树深 `max_depth = 16` 与单根调用返回子节点上限 `max_children = 200`；
   - **兄弟时序关系与软错误标记**：同父节点下按发起序比较相邻子调用区间，自动标注 `PARALLEL`（重叠 `> 50μs`）、`COMPENSATION`（位于前序异常或 `biz_error` 之后且方法名匹配 `Cancel* / Release* / Rollback* / Refund* / Unlock* / Compensate* / Revert*`）与 `SEQUENTIAL`；以根调用 `[rootStartNs, rootEndNs]` 为基准计算每个节点的 `waterfall_offset_pct (0..100)`、`waterfall_width_pct (0.5..100)`、净自身执行耗时 `self_exec_us` 与 `is_critical_path`；
   - **筛选保树语义**：当用户在 `/call-chains` 传入方法名、异常或关键字过滤命中深层子节点时，引擎自动保留其所属根调用及完整祖先链路（非命中兄弟可折叠或标记弱化），并严格以**根调用**为单位进行分页切片，确保同一调用链绝不跨页割裂。
4. **单条调用链参数数据流血缘提取 (`ExtractParameterLineage`)**：
   - 面向单条调用链时序泳道接口按需触发（节点上限 `<= 200`，单 JSON 递归深度 `<= 6`、标量叶节点上限 `<= 500`）：遍历事务内按发起序排列的已解码 `payload_json.{req, rsp}`，当上游输入或前序子调用应答产出的非噪声标量值（关键标识字段 `*_id / *_no / *_code / *_key / *_token / sku*` 或长度 `>= 4` 的高熵字符串/业务长整型）在后续调用入参或最终入口出参中精确复现时，生成有向参数血缘边 `ParameterLineageEdgeDTO`。
5. **跨调用链有状态业务实体生命线与重放闭包诊断 (`BuildEntityChains` & `BuildReplayClosurePreview`)**：
   - 基于批次各根调用 `headers_json.meta`（历史无 `meta` 小批次受控回退扫描顶层载荷）：当某根调用在 `rsp` 中首次产出某业务主键（`req` 未携带而 `rsp` 出现，如 `CreateOrder.rsp.order_id = "ORD_9981"`，角色 `PRODUCER`），后续根调用在 `req` 中携带同一键值（如 `GetOrderDetail / CancelOrder`，角色 `CONSUMER`），自动串联为跨调用链实体生命线；
   - 当用户对任一 `CONSUMER` 入口记录请求 `GET /api/rpc-records/:id/replay-closure` 时，除返回其专属 `ScopedEgressMocks` 预览清单外，自动附带前置 `PRODUCER`（及中间状态变更调用）有序依赖链与一键连带回放推荐 `recommended_record_ids`。

### 1.6 Git 无状态客户端、Monorepo `1:N` Bundle 对账与 MR 四合一虚拟目录树门禁 (`internal/server/gitclient`, `F-21` / `F-29` / `F-31` / M25~M26)

1. **凭据加密、SSRF 信任白名单与双模无状态读取适配器**：
   - `GitRepo` 凭据（`PersonalAccessToken` / `BasicAuth` / `DeployKey`）与 `WebhookSecret` 经 `internal/server/security.AESGCM` 使用主密钥（**`CONTRACT_CRYPTO_KEY`** `32B` 环境变量或 KMS 注入；生产环境禁止无密钥静默回退，测试期显式注入）加密存库；响应体与 `commonAudit` Diff 彻底隐藏密文与 `*_enc`/`*_sha256` 内部键，仅返回 `has_credentials` / `has_webhook_secret` / 脱敏 Hint；
   - 出站 HTTP/Git/Webhook/LLM/Notifier 通信强制注入 `security.SafeDialer`：永久硬阻断云元数据（`169.254.0.0/16`、`fe80::/10`、`100.100.100.200/32`），默认拦截未授权回环/私网 RFC1918，同时显式读取 `contract_settings.outbound_trusted_cidrs` 信任白名单（放行企业内网 GitLab、内网 LLM 网关及**同内网另一台主机部署的 `code-notifier`**），并在 Dial/Control 阶段对解析后的目标 IP 二次核验防范 DNS 重绑定；优先通过托管平台 **REST API** 拉取树与文件流，通用 Git URL (`GENERIC`) 回退使用 `go-git` `memfs` (`memory.NewStorage()` + `memfs.New()`, `Depth: 1`) **纯内存浅克隆**，宿主机零残留。
2. **`GitRepo (1) -> GitProtoBundle (N)` 全量只读同步与 SHA256 对账 (`SyncGitRepo` / `ReconcileRepoConsistency`)**：
   - 将仓库连接凭据与编译打包单元正式拆分，单个 Monorepo `GitRepo` 可下挂多条 `GitProtoBundle`（各自定义 `proto_root_dir`、`proto_include_dirs`、`target_schema_name` UNIQUE、`target_category`）；创建单仓 `GitRepo` 支持内联一键建默认 Bundle；
   - 全量同步遍历远端默认分支下位于 Bundle `ProtoRootDir` 与 `ProtoIncludeDirs`（均经 `path.Clean` 防 `..` 穿越）内的全部 `.proto` 文件：对比各相对路径 SHA256 与 DB 现有 `contract_proto_files`：新增或 SHA256 变更则写入新版本 `contract_proto_file_versions`（记录 `CommitSHA`、`AuthorName`、`CommitMessage`、`CommittedAt`），远端已删除的路径标记 `is_deleted=true` 保留只读历史 Diff；随后触发 `protocompile` Compilation Bundle 编译写入新版 `ProtoSchema (source_type='GIT_SYNC', source_bundle_id=bundle.ID)` 并提取 `ProtoDocSymbol` 与静态检查报告，推送 SSE `git_sync.completed`；
   - 一致性对账接口为纯只读校验，比对远端 SHA256 与 DB `contract_proto_files` 输出 `{in_sync, remote_only_files, db_only_files, modified_files}`。
3. **MR Webhook 常量时间验签、Fast-Forward 幂等去重与原位评论更新 (`EvaluateMRCheckRun`, M26)**：
   - 推荐 `POST /api/webhooks/git-mr/:repoId` 精准定位 `GitRepo`（保留按归一化 `ssh/https` URL 匹配兼容路径 `/api/webhooks/git-mr`），使用 `subtle.ConstantTimeCompare` / `hmac.Equal` 校验签名；通过唯一防重键 **`uk_contract_mr_dedup` (`git_repo_id, COALESCE(bundle_id, 0), event_phase, head_commit_sha, target_head_sha`)** 入库 `MRCheckRun`，其中 `event_phase ∈ {'MR_GATE', 'MAIN_MERGE'}` 且纳入 `target_head_sha`，彻底避免 Fast-Forward / Rebase 合入主干时与 MR 相同 `head_commit_sha` 被误判为重复 webhook 而漏跑主干编译！
   - **MR 虚拟目录树合成算法（根治「删除既有文件残留幽灵引用」缺陷）**：按命中的 `GitProtoBundle` 拉取 `TargetBranch` 基线树，写入 `ADDED / MODIFIED` 并强制移除 `DELETED / RENAMED(OldPath)`；
   - **四合一门禁流水线顺序执行**：① `protocompile` 虚拟树全量编译（`compile_passed`，跳过全部 `external_imports` Service 且仅自有 `.proto` 保留完整 `SourceCodeInfo`）；② `linter` 命名/注释/词库检测；③ 三护栏 AST 重复结构检测（统一 `Jaccard >= 0.85`）；④ 若 `TargetSchemaName` 在生效池存在基准版本，执行 `decoder.DetectBreakingChanges` + `FindAffectedDependents`（`breaking.go` 新增当 `ServiceName == ""` 时沿 `CompiledRegistry.Files` 反向 `import` 闭包穿透 `BASE_LIB` 受影响下游服务与模块责任人）；
   - **原位评论更新 (`remote_comment_id`)、`Approve with Override` 与 Merge 自动入池**：
     - 首次回写 Bot 评审评论后将平台返回的 `comment_id` 存入 `MRCheckRun.RemoteCommentID`，同一 MR 新提交推送（`UPDATE`）时优先调用平台 Update Comment API 原位更新同一条评论，避免多轮 push 刷爆 MR 讨论区；
     - 管理员对 `FAILED` 记录执行 `POST /api/mr-check-runs/:id/override` 时，**强制校验 `compile_passed == true`**，生成 **`AuditLevelP1`** 审计日志、原位刷新状态并发送 `MR_GATE_OVERRIDDEN` 通知；
     - 当 Webhook 携带 `MAIN_MERGE` / `merge` 事件时，按配置执行 `GIT_MR_AUTO` 编译（含 `source_bundle_id`）及可选无 Breaking 安全激活。

### 1.7 可配置静态规范检查、多段包名规则、原生词库与带护栏重复结构引擎 (`internal/server/linter`, `F-30` / M24)

1. **可配置规则引擎与合理默认值 (`contract_check_rules`)**：
   - 按 `RuleType`（`NAMING | COMMENT | VOCABULARY | STRUCTURE | DUPLICATE`）逐文件扫描 AST 与 `SourceCodeInfo`；支持基于 `ExemptionRule` 剔除 `google/protobuf/*`、`third_party/*` 或指定 `BASE_LIB` 路径；
   - **多段包名兼容规则 (`PACKAGE_NAMING`)**：默认正则 `^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*(\.v[0-9]+((alpha|beta|rc)[0-9]*)?)?$` 完整兼容 `dophi.order.v1` 多段语义版本包名与单段包名（避免早期原型硬编码只支持单段包名的设计缺陷）；
   - **`COMMENT_REQUIRED` 默认 `WARNING`**：缺失 Service/RPC/Message/Enum 注释默认记录 `WARNING` 并在合规报告统计，**不直接阻断 MR**，管理员可在规则配置中显式切换级别或豁免旧目录。
2. **复合词根切分、原生标准词典 (`BUILTIN_SEED`) 与 3s 熔断可选 LLM 建议器**：
   - 将字段名（如 `cust_ord_amnt` / `tradeTsMs`）拆分为规范小写词元切片 `[cust, ord, amnt]`；首先查原生 `contract_vocabulary_terms` 标准词 `term` 与 `aliases` 映射表（启动时由 `BUILTIN_SEED` 幂等预置高频通用词根并支持 Web CRUD 维护，若命中 `amnt -> amt`，立即生成精确规范化替换建议）；
   - 未命中的生僻缩写词元先查询本地进程内 TTL 缓存（避免同仓跨文件重复调用）；若系统设置启用了 `llm_enabled=true` 且配置有效，通过受 `SafeDialer` 保护的 HTTP 客户端发起 **3 秒硬超时**（`context.WithTimeout(ctx, 3*time.Second)`）异步或有限并发批请求获取英文词根释义建议，将结果写入本地缓存并可选写回 `contract_vocabulary_terms(is_approved=false, source='LLM_SUGGESTED')` 供架构师审核；**超时、HTTP 错误或未配置 LLM 时 100% 静默降级为纯确定性报告（`LLMStatus=TIMEOUT_FALLBACK|ERROR_FALLBACK|SKIPPED`），绝不拖垮或失败静态检查任务**。
3. **带三重护栏与倒排桶预筛选的跨文件 AST 重复结构体探测 (`DetectDuplicateMessages`)**：
   - **护栏 ① 短包装豁免**：统计有效非保留字段数，凡 **`effective_field_count < 3`** 的小型消息（如仅含 `{id, name}`、`PageReq`、`Empty`）直接跳过不参与重复比对；
   - **护栏 ② `BASE_LIB` 与配置路径豁免**：排除 `TargetCategory == 'BASE_LIB'` 及命中 `ExemptionRule` 的公共底座消息，鼓励正常引用公共结构而不误报；
   - **护栏 ③ 同包多版本演进豁免**：对包名提取去版本前缀键（正则剥离末尾 `.v\d+((alpha|beta|rc)\d*)?$`，如 `dophi.order.v1` ➔ `dophi.order`），同一归一化包键下的 `v1.CreateOrderReq` 与 `v2.CreateOrderReq` 视为正常契约版本演进，**严禁报重复**；
   - **倒排桶预筛选 + 规范 AST 结构指纹（零 $O(N^2)$ 复杂度爆炸）**：
     1. 对每条通过护栏的 Message，剥离字段 Tag 序号与注释，提取规范化签名集合 `Tokens = {(normalizedType, normalizeFieldStem(name), cardinality)}`（按字母序排列计算精确同构哈希 `ExactASTHash`）；
     2. 建立倒排桶索引 `Bucket[token] -> []MessageID`：仅与同一 `Bucket` 中共享 `>= 2` 个字段特征的候选消息比较精确哈希或高重叠度相似度（`Jaccard >= 0.85` 近似重复 或 `ExactASTHash` 100% 同构），按聚类簇输出 `CheckViolation(RuleCode="DUPLICATE_MESSAGE_AST", Severity="WARNING", DuplicateClusterHash=hash)`，附带各副本精确 `file:line` 与「抽离下沉至公共 `BASE_LIB`」重构建议。

### 1.8 持久化站内通知中心、按用户定向 SSE 与跨机 `code-notifier` 邮件分发 (`internal/server/notify`, M26)

1. **受众解析、站内持久化与 `SSEBroker(userID)` 定向推送**：MR Gate 失败/豁免、Git 同步失败、Merge 自动入池成功、破坏性影响警告事件触发时，引擎按 `MRAuthorEmail/Username`（解析对应 `users.id` 及邮箱）、`AffectedDependents` 所属模块/子系统 `OwnerID` 及兜底 `contract_admin` 解析接收人集合（去重），批量持久化写入 `contract_notifications`；同时将既有 `handlers/sse_handler.go` 的 `SSEBroker` 升级为绑定 `userID uint64` 的订阅管理，通过 **`BroadcastToUsers(recipientIDs, "notification.created", payload)`** 仅向目标收件人推送消息（彻底消除共享房间广播导致的跨用户未读提醒泄露）。
2. **跨机部署的同内网 `code-notifier` 与可选 SMTP 异步外发（失败不阻断）**：
   - **`code-notifier` 跨机内网部署契约**：团队 `code-notifier` 部署在网络上另一台独立主机上提供邮件投递服务；管理后台开启 `code_notifier_enabled=true` 并配置 `code_notifier_url`（将对应主机/CIDR 配置进 `contract_settings.outbound_trusted_cidrs` 供 `SafeDialer` 放行）。控制面异步调用 `POST <code_notifier_url>/api/notify/email` 时，必须构造完整 `NotifyPayload`：
     - 必填 `notification_id`、`subject`、`html_content` 与**非空 `markdown_content`**（校验 `len(strings.TrimSpace(md)) > 0`，匹配 `code-notifier` 接口必填校验，避免空串触发 `400 Bad Request`）；
     - 将目标收件人（作者与受影响模块/子系统 Owner）从平台 `users` 表查询解析真实公司邮箱填入 `recipients: {to: [...], cc?: [...]}`，附带 `source_app: "code-contract"`、`category` 与 `idempotency_key`；
   - 若未配置 `code-notifier` 但配置了 SMTP 服务器则回落 SMTP 发送；外发成功/失败后回写 `contract_notifications.email_status`（`SENT | FAILED | SKIPPED`）及错误信息。**远程 `code-notifier` 网络不可达或返回异常时绝不阻塞站内持久化与 Git MR 门禁主流程**。

### 1.9 治理大盘静态规范合标率独立指标卡片 (`internal/server/dashboard`, `F-24` / M26)

为遵循 [`ADR-18`](../05-adr/18-proto-full-lifecycle-and-git-mr-governance-adr.md) §1.8 保持既定 `HealthScore`（`40 + 30 + 30 = 100` 三支柱分数模型与现有回归单测基线）不被稀释，在 `DashboardOverviewDTO` 中以向后兼容新增独立聚合结构 **`StaticComplianceDTO`**（前端 `/dashboard` 呈现独立「Proto 静态规范合标率」卡片，与三维运行期健康分清晰分区）：
- `ComplianceRatePct`：跨全部纳管 Git 仓最近一次有效 `CheckReport.ComplianceScore` 加权均值（或无 Git 仓时为 `null`/未启用引导态）；
- `EvaluatedRepoCount`、`OpenErrorViolations`、`OpenWarningViolations`、`DuplicateMessageGroups`、`MRGates30d`、`MRGatePassRate30d`。

### 1.10 现网发现引擎、快照 Diff、一键直录 Saga、仿真编排与存量迁移 (`internal/server/discovery`, `ADR-24` / M30a~M32)

控制面新增内聚包 `internal/server/discovery`，作为「发现 ➔ 纳管 ➔ 直录/仿真 ➔ 对账 ➔ 迁移」的执行编排中心（100% 运行于 `cmd/server`）：

| 文件路径 | 阶段 | 核心职责 |
| :--- | :---: | :--- |
| `live_cache.go` | M30a | 按 `(agent_id, csg_addr)` 维护进程内 `singleflight.Group` + 5 秒 TTL 缓存；`refresh=true` 绕过缓存（每用户每 Agent 限 1 次 / 3 秒）；Agent 离线或超时自动回退最近 `contract_discovery_snapshots` 并标注 `stale=true, captured_at`；进程主轴聚合（多 PID 折叠、纯客户端一级行、跨板 LDC 分组、结合既有蓝图/身份填充匹配与撮合徽章） |
| `redactor.go` | M30a | `RedactionVersion = 1`：`cmdline` / 环境变量敏感参数规则（`password`, `passwd`, `token`, `secret`, `api_key`, `key=` 等）脱敏为 `***`，供快照落盘 `payload_json` 与前端展示共用 |
| `snapshot_diff.go` | M30a | 计算规范化内容 SHA-256 `content_hash`（剔除 PID、动态端口数值、时间戳，对齐键为 `规范化进程键 + StripCSGPIDSuffix(service_name)`）；执行 `AUTO/SCHEDULED` 连续去重、每 `(agent_id, csg_addr)` FIFO 保留 `50` 条非置顶（`is_pinned` 上限 `20` 条）；提供同环境时间轴 Diff 与跨环境 Diff 引擎 |
| `fingerprint.go` | M30b | 三阶进程身份解析（P1 `CmdPattern` ➔ P2 版本化 `identity_fingerprint` ➔ P3 低置信 `procName`）与版本滚动重算（算法细节见 [`03-architecture-elements-and-topology.md` §7.2](./03-architecture-elements-and-topology.md)） |
| `enroll.go` | M30b | `POST /api/discovery/enroll` 单个数据库事务幂等观测纳管（`ScopeEnrollGuard`、`DISARMED` 缺省、`PROVISIONAL/CONFIRMED` 规则）与提交后 `.pb` 撮合 / `AUTO` 快照钩子 |
| `reconciler.go` | M30b | `PhysicalReconciler` 周期巡检、共享 singleflight 探测、`ACTIVE ➔ STALE ➔ RETIRED` 状态衰减、Agent 离线冻结衰减与每日受限 GC |
| `quick_record_saga.go` | M31 | 一键直录 4 步 Saga 状态机、按 `request_id` 幂等去重、租约期临时布防与失败逐级补偿 |
| `sim_planner.go` | M31 | 基于目标进程 `ProcessDependency`（及实况订阅边）在线状态与传输制式自动推荐 `CLIENT_INJECT` / `PUB_STUB` / `MOCK_SERVER` 策略及预填 `ServiceNames` |
| `migration.go` | M30b | 存量占位假模块识别、阻断检测、单个数据库事务备份至 `contract_mig_backups`、迁移转换、`MIGRATION` RPC 记录改写作业与 dry-run/rollback 引擎 |

1. **一键直录 4 步 Saga 状态机与补偿表 (`quick_record_saga.go`, M31)**：
   - 携带幂等键 `request_id`（服务端在内存/表缓存同 `(user_id, request_id)` 映射，重复提交返回同一 `RecordingSession`）：

| 步骤 | 执行动作 | 失败或异常补偿策略 |
| :---: | :--- | :--- |
| **Step 1** | 对尚未纳管的选中 `process_keys[]` 执行 `Enroll`（**独立数据库事务先提交**） | 遇 `IDENTITY_AMBIGUOUS` / `LOW_CONFIDENCE_CONFIRM_REQUIRED` 返回 `422` 终止；已提交的 `DISARMED` 挂载保留（零网络副作用） |
| **Step 2** | 调用 `AcquireAgentLeases` 抢占目标 Agent `RECORDING` 排他租约 | 冲突直接返回 `409 LEASE_CONFLICT`（附当前持锁人与过期时间） |
| **Step 3** | 创建 `RecordingSession`（携带 `target_pids[] = Process.observed_pids`，按 `observed_transports` 选择 `builtin-tcp` / `builtin-drt-uprobe` 驱动并固化 `process_snapshots` / `endpoint_snapshots`） | 释放 Step 2 持有的 Agent 排他租约 |
| **Step 4** | 下发 Agent `/agent/v1/monitors/sync`（租约期临时布防，注入 `target_pids[]` 开启采集闸门） | 将会话状态置 `FAILED` 并释放 Agent 排他租约 |

   - 响应同时返回采集覆盖度警告：若存在未常驻布防的 `builtin-tcp` 进程且具备存量直连 (`NEED_RECONNECT`)，如实提示“入站完整覆盖，出向仅覆盖录制开始后新建连接”。

2. **存量占位假模块一次性迁移 (`MigrateCSGPlaceholderModules`, M30b)**：
   - **识别条件**：功能组 `code = 'CSG_DISCOVERED'`、模块 `code LIKE 'MOD\_%'`、`arch_process_id IS NOT NULL`，且未被人工改造（名称为导入生成值、`updated_by = created_by`、描述为空或默认导入文案）；
   - **5 类阻断条件（跳过并输出至 `blocked_items` 清单交人工处理）**：模块作为 `ModuleDependency` 消费方或提供方；名下服务被 `ModuleDependency.service_id` 引用；模块为 `ServiceContract` 定义方；名下服务 `contract_id IS NOT NULL`；模块包含 `source != 'CSG_DISCOVERED'` 的手工服务；
   - **单个数据库事务迁移动作**：将模块/服务完整快照写入 `contract_mig_backups` ➔ 名下服务置 `module_id = NULL, source = 'MIGRATED'` ➔ 为挂载了 `module.arch_process_id` 的每个 `Process` 生成 `ServicePlacement (status = 'STALE')` 等待 `PhysicalReconciler` 复核 ➔ `ArchProcess.origin = 'MIGRATED', lifecycle = 'CONFIRMED'` ➔ 删除假模块（功能组变空后一并删除）➔ 创建 `job_type = 'MIGRATION'` 的 `contract_attribution_jobs` 分批改写 `contract_rpc_records` 中指向假模块的 `src/dst_module_id` 为 `src/dst_arch_process_id` 并清空模块 ID；
   - **Dry-Run 与回滚**：正式执行前必须运行 `dry_run = true` 审阅可迁移数量、影响会话数与阻断列表；以 `migration_key` 保证幂等；`rollback` 依据 `contract_mig_backups` 恢复原模块与未再认领服务的归属。

3. **现网发现的 10 项治理参数**（[初始化代码](../../models/discovery.go)）

| 参数键 (`setting_key`) | 默认值 | 生效阶段 | 合法范围与说明 |
| :--- | :---: | :---: | :--- |
| `discovery.v2_enabled` | `true` | M30b 引入，M55 默认开启 | 控制观测纳管和一键直录等入口，关闭时相应接口返回 `404`。已有显式配置保持原值 |
| `discovery.enroll_batch_limit_shared` | `50` | M30b | `SHARED` 环境单次 `Enroll` 进程上限（`1..200`） |
| `discovery.reconcile_interval_sec` | `600` | M30b | `PhysicalReconciler` 周期对账间隔秒数（`60..86400`） |
| `discovery.stale_miss_threshold` | `3` | M30b | 连续未观测触发 `STALE` 的次数阈值（`1..20`） |
| `discovery.stale_hours` | `24` | M30b | 未观测触发 `STALE` 的时长阈值（小时，`1..720`） |
| `discovery.retire_days` | `7` | M30b | `STALE` 转 `RETIRED` 的等待天数（`1..90`） |
| `discovery.gc_days` | `30` | M30b | 全放置 `RETIRED` 后未认领身份/孤立 `PROVISIONAL` 进程 GC 保留天数（`7..365`） |
| `discovery.snapshot_retention_count` | `50` | M30a | 每个 `(agent_id, csg_addr)` 保留的非置顶快照上限（`10..500`） |
| `discovery.snapshot_pin_limit` | `20` | M30a | 每个 `(agent_id, csg_addr)` 置顶基线快照上限（`5..100`） |
| `discovery.auto_downstreams` | `false` | M31 | 是否将同环境 `ACTIVE` TCP 订阅边自动并入常驻布防进程 `connect4` 下游集合 |

---

## 2. IDL 描述集引擎、跨集依赖闭包与 `dynamicpb` 动态编解码 (`internal/server/decoder`)

### 2.1 `.pb` 多描述集依赖闭包解析、`CompileTrialPool` 仲裁与全局单一生效池 (`ADR-10`)

系统内所有运行环境与 Agent 共享唯一的全局生效契约池（`Single Active Schema Pool`），支持超大型系统将公共基础协议（`BASE_LIB`）与各业务域（`BUSINESS` / `GATEWAY`）拆分为多个独立 `.pb` 描述集协同治理：

1. **上传预检、去重拓扑闭包与忽略规则向前继承 (`UploadSchema`)**：
   - **流式上限与基础校验**：通过 `http.MaxBytesReader` 强制限制上传请求 `<= 16MB (16,777,216 Bytes) + 64KB`；校验扩展名白名单（`.pb/.bin/.desc/.protoset`）与 `category IN ('BASE_LIB', 'BUSINESS', 'GATEWAY')`；`proto.Unmarshal` 解析为 `descriptorpb.FileDescriptorSet`（强制校验 `len(fds.File) > 0` 且 `UnknownFields` 为空）；
   - **自有文件与外部依赖分离**：提取本文件携带的 `ProtoFiles`（`own_proto_files`），遍历 `file.GetDependency()` 计算不在自有集合内且非内置 `google/protobuf/*` Well-Known Types 的缺失路径记入 `ExternalImports`（`jsonb []string`）；
   - **去重 DAG 拓扑合并**：当存在外部 `import` 时，按 **「本描述集自有文件 $\succ$ 当前生效 `BASE_LIB` $\succ$ 其他生效描述集（当 `auto_activate=false` 仅草稿归档时，允许回退取未生效各 `BASE_LIB` 最新版本）$\succ$ Go 标准库内置 `google/protobuf/*` WKT」** 优先级按 `file.GetName()` 严格去重并按 `import` 拓扑序重排后执行 `protodesc.NewFiles`（若仍缺失依赖，返回 `400 Bad Request` 并精准列出 `missing_imports` 文件名）；
   - **自有服务提取与 `0` Service 基础库支持**：**仅遍历 `own_proto_files` 提取 `(service_name, operation)`**（若非 `BASE_LIB` 业务包因 `--include_imports` 重复打包了已生效 `BASE_LIB` 中的同名文件，自动跳过基础库已托管文件的 `Service` 提取），严格按点分规范 **`service_name = string(file.Package()) + "." + string(svc.Name())`**（无 `package` 时为 `string(svc.Name())`）生成映射；完全允许 `OperationCount == 0` 的纯消息体 `BASE_LIB` 入库与激活；
   - **咨询锁递增版本与 `DiffIgnorePaths` 向前继承**：在 PostgreSQL 事务入口获取 `pg_advisory_xact_lock(hashtext('contract_proto_schema_registry'))` 计算 `version = max(version) + 1`；若 `version > 1`，自动读取同名当前生效版本（无生效版本则取 `version - 1`）的非空 `ProtoOperation.DiffIgnorePaths`，按 `(service_name, operation)` 无损向前继承。
2. **`CompileTrialPool` 激活 / 批量激活 / 停用双向门禁 (`Activate` / `BatchActivate` / `Deactivate`)**：
   - 任何改变全局生效池的操作均在咨询锁事务内先推导出变更后的候选生效集合 $S_{\text{next}}$：
     - **单集激活 (`Activate`)**：$S_{\text{next}} = (S_{\text{active}} \setminus \{\text{同名旧版}\}) \cup \{s_{\text{target}}\}$；
     - **批量激活 (`BatchActivate`)**：校验 `schema_ids` 非空且不含同名多版本后，$S_{\text{next}} = \{s \in S_{\text{active}} \mid s.\text{Name} \notin N_T\} \cup T$；
     - **停用下线 (`Deactivate`)**：$S_{\text{next}} = S_{\text{active}} \setminus \{s_{\text{target}}\}$；
   - **门禁 ①（跨集方法全局唯一）**：校验 $S_{\text{next}}$ 导出的全部 `(service_name, operation)` 两两无交集（重叠立即回滚返 `409 Conflict` 及 `conflicts` 明细）；
   - **门禁 ②（`CompileTrialPool(S_next)` 联合预编译与反向依赖保护）**：仅使用 $S_{\text{next}}$ 内部成员（加内置 WKT）执行去重拓扑联合 `protodesc.NewFiles`，并逐一核验 $S_{\text{next}}$ 全部 `ProtoOperation` 的 `ReqMessageFullName / RspMessageFullName` 均可解析为 `MessageDescriptor`。若待激活业务包依赖的 `BASE_LIB` 未激活，或停用/升级某基础库破坏了下游已生效业务包的依赖闭包，立即回滚并返回 **`409 Conflict`**（携带 `broken_dependents: [{schema_id, schema_name, version, reason}]`）；
   - 校验通过后提交事务，并在 `reloadMu` 保护下执行 `Reload()` 将联合编译出的统一 `CompiledRegistry{Files, Operations, ServiceAliases}` 原子写入 `atomic.Pointer[CompiledRegistry]`。
3. **CSG 64B 运行期服务名映射、`ShortOperations` 零配置短名解码与 PID 后缀归一化 (`ServiceAliases`, `ADR-21` / `ADR-34`)**：
   - 复用 [`ADR-16`](../05-adr/16-multi-implementation-service-contract-adr.md) 引入的 `CompiledRegistry.ServiceAliases`（`map[string]string`），`Reload()` 在构建映射时扫描全库 `contract_module_services`：凡 `proto_service_name != "" && proto_service_name != service_name`（如 `service_name = "AccountService-AccountService"`，`proto_service_name = "demo.account.AccountService"`），直接注入 `ServiceAliases[service_name] = proto_service_name`；同时仅按 `.pb` 服务短名建立全库唯一短名池 `ShortOperations` 与多包同名歧义隔离池 `AmbiguousShortOps`（禁止任何按实例后缀倒序猜测，未配置 `ServiceAliases` 时，若运行期 `<ShortServiceName>-<InstanceName>` 的 `BaseServiceName` 在 `ShortOperations` 中唯一命中则零配置完成解码，命中 `AmbiguousShortOps` 则拒绝误解码）；
   - 对带实例号与运行期 PID 后缀的服务名（如 `SSPMonitorService-SSPMonitorService-1-52341`），当 `ServiceAliases` 与 `Operations` 直接查找未命中时，按正则 `^(.+-\d+)-(\d+)$` 剥离尾部 `-{pid}` 回退匹配登记基名后再查 `ServiceAliases` 与 `ShortOperations`；同时 `ServiceIgnorePaths` 按「精确服务名 ➔ 剥离 PID 名 ➔ 解析 `.pb` 契约名 ➔ 逻辑契约名」四级继承加载默认 Diff 忽略规则，确保线上采集、字典树展示与双层 Diff 100% 透明一致。

### 2.2 动态编解码与历史版本不可变契约

- **动态解码 (`DecodePayloadToJSON`)**：按 `(serviceName, operation, msgType)` 查找生效的 `protoreflect.MessageDescriptor`，实例化 `dynamicpb.NewMessage(desc)` 执行 `proto.Unmarshal(payload)`，再以 `protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: false}` 序列化为标准 JSON（注：ProtoJSON 标准自动将 64 位整数编码为十进制字符串，天然杜绝前端 JS `Number.MAX_SAFE_INTEGER` 精度截断）。
- **无映射优雅降级**：若未注册对应 `.pb` 或二进制反序列化失败，保留完整 CROS RPC 头解析结果，将 `decode_status` 置为 `NO_SCHEMA_RAW_HEX` 或 `DECODE_ERR_RAW_HEX`，前端自动切换纯 Hex 视图，绝不中断采集链路。
- **历史不可变与按需重解码**：落盘时快照记录当时使用的 `(schema_id, schema_version)`；后续切换 `.pb` 生效版本不会隐式篡改历史记录，用户可在调用详情抽屉显式点击「使用当前生效版本重新解码」。

### 2.3 消息体参数定义字典树反射与源文件导出 (`F-03.2`, `F-03.4`)

为彻底解决“请求/应答参数定义不可见”与“描述集黑盒无法导出”的痛点，控制面提供基于 `protodesc` 的动态字典树反射服务：

1. **服务端动态字典树递归反射 (`ExtractMessageFieldTree` & 跨集联合池回退)**：
   - 给定 `ProtoOperation` 的 `req_message_full_name` 或 `rsp_message_full_name`：若所属 `ProtoSchema.IsActive == true`，直接从内存 `CompiledRegistry.Files`（联合生效类型池）`O(1)` 查找目标 `protoreflect.MessageDescriptor`；若为未生效的历史/草稿版本，自动将该版本的 `DescriptorBytes` 与当前生效池（及最新 `BASE_LIB`）合并去重构建临时 `*protoregistry.Files`，确保拆包编译的未激活版本同样 100% 可展开字典树；
   - 递归遍历其包含的全部 `protoreflect.FieldDescriptor`，提取出结构化的 `ProtoFieldNodeDTO`：
     - `name`: 字段名（Proto 原名，如 `server_time`、`order_id`）；
     - `json_name`: JSON 序列化名（如 `serverTime`）；
     - `tag_number`: 字段编号（如 `#1`、`#2`）；
     - `kind`: 字段基本数据类型（`INT64`、`STRING`、`BOOL`、`MESSAGE`、`ENUM`、`BYTES` 等）；
     - `cardinality`: 规则修饰（`OPTIONAL`、`REQUIRED`、`REPEATED`）；
     - `is_map`: 是否为 Map 键值映射；
     - `comments`: 源码注释（自动提取 `SourceCodeInfo` 中的 `leading_comments` 与 `trailing_comments`）；
     - `children`: 针对子 Message 递归提取子字段集合（内置防循环引用深度截断，最大深度 12 层）；
     - `field_path`: 预计算的标准点分路径（如 `header.server_time`、`items[*].create_time`）。
2. **描述集源文件树透视与原文件导出**：
   - 提取 `FileDescriptorSet` 内包含的全部 `.proto` 源文件名（如 `account.proto`、`common.proto`）及各自声明的 `Service` / `Message` 清单；
   - 提供 `GET /api/proto-schemas/:id/download` 原始二进制流下载接口，附带 `Content-Disposition: attachment; filename="<schema_name>_v<ver>.pb"`，便于开发本地使用 `protoc` 或 `grpcurl` 排查。

### 2.4 可视化 Diff 忽略字段规则与三级优先级继承模型 (`F-03.3`)

在调用回归对比场景中，动态变化的时间戳、随机请求流水号与签名必须精准豁免比对，传统手工输入路径容易发生拼写与大小写错误：

1. **点分路径与通配符生成规则**：
   - 单层字段：`fieldName`（如 `server_time`）；
   - 嵌套对象：`parent.child`（如 `header.timestamp`）；
   - 数组/列表元素：`array[*].field`（如 `orders[*].trace_token`）；
   - 忽略整个对象/子树：`data.debug_info`。
2. **三级优先级合并继承模型**：
   当回归 Diff 引擎比对单次 RPC 应答时，最终生效的忽略路径集合由三级合并计算：
   $$\text{FinalIgnorePaths} = \text{ReplayTask.ExtraIgnorePaths} \cup \text{Operation.DiffIgnorePaths} \cup \text{ModuleService.DiffIgnorePaths}$$
   - **L1 任务级临时忽略 (`ReplayTask.ExtraIgnorePaths`)**：发起单次重放任务时用户临时附加的针对性忽略项；
   - **L2 方法级精准忽略 (`ProtoOperation.DiffIgnorePaths`)**：在契约工作台字段树上可视化勾选、并持久化至 `contract_proto_operations` 的方法级专属规则；
   - **L3 服务级全局默认 (`ModuleService.DiffIgnorePaths`)**：在架构中心供给服务上配置的服务级通用忽略规则（如公共网关头 `header.*`）。

### 2.5 纯 Go `protocompile` 编译底座与统一四级虚拟 `Resolver` (`F-21`, `ADR-18` / M22 & M25)

为彻底消除对宿主机外部 `protoc` 二进制及临时文件系统的依赖，在 `internal/server/decoder` 中引入纯 Go 编译器 **`github.com/bufbuild/protocompile`**（启用 `compiler.Compiler{Resolver: ..., SourceInfoMode: protocompile.SourceInfoStandard}`）：

1. **输入安全规范与跨 Bundle 编译边界铁律**：
   - 接收虚拟目录树 `map[relPath][]byte` 与可选 `proto_include_dirs`（默认 `["."]`），对全部路径执行 `path.Clean` 并强制校验为**非空安全 POSIX 相对路径**，拒绝任何前导 `/`、`..` 上级路径穿越或包含 `\0` 的畸形路径；单次编译总源码体积强制受 `<= 16MB` 限制；
   - **外部导入降噪与体积守卫**：`extractOperationsFromDescriptor` **跳过全部 `external_imports`**（不仅是 `BASE_LIB`），绝不将跨 Bundle 依赖的 `Service/Operation` 重复登记入当前制品包导致生效池冲突；构建输出 `FileDescriptorSet` 时，仅当前 Bundle 自有 `own_proto_files` 完整保留 `SourceCodeInfo`（供给文档中心 `contract_proto_doc_symbols` 与行号锚点），被跨级解析引入的外部依赖 `FileDescriptorProto` **显式剥离 `SourceCodeInfo`**，确保存入 `ProtoSchema` 的二进制制品严格控制 `<= 16MB`。
2. **统一四级优先级虚拟 `Resolver` (`LayeredVirtualResolver`)**：
   通过 `decoder.ProtoSourceProvider` 抽象解耦 M22 与 M25（M22 先以已编译源缓存实现，M25 接入 DB `contract_proto_files`）：
   1. **第一优先级（当次编译虚拟目录树）**：按 `proto_include_dirs` 组合候选相对路径匹配本轮提交/同步/MR 合成树的 `.proto` 源文件；
   2. **第二优先级（数据库内已同步且未软删的 `.proto` 源码）**：经 `ProtoSourceProvider` 检索 `contract_proto_files`（`is_deleted = false`）主干最新源码，存在同名路径时 **`BASE_LIB` 仓库优先**；
   3. **第三优先级（当前全局生效池 `CompiledRegistry.Files`）**：从生效池获取已反序列化 `FileDescriptorProto`（直接满足无源码存量 `.pb` 基础库依赖）；
   4. **第四优先级（标准 WKT 内置库）**：Go `protocompile.WithStandardImports()` 内置 `google/protobuf/*.proto`。
3. **产物封装、`BASE_LIB` 影响面传播与既有防线无缝对接**：
   - 将编译返回的 `linker.Files` 封装为标准 `descriptorpb.FileDescriptorSet`，校验 `<= 16MB` 后直接复用 §2.1 的 **`UploadSchema` / `CompileTrialPool` / `F-26` AST 破坏性变更雷达** 与 `atomic.Pointer[CompiledRegistry]` 原子热切换流水线；任何编译失败行精确映射为结构化 `CompileDiagnosticDTO{File, Line, Column, Message}`；
   - **升级 `decoder/breaking.go` (`FindAffectedDependents`) 穿透 `BASE_LIB`（0-Service）传播链**：当破坏性变更落在无 `Service` 的公共基础库 `.proto` 文件（`Violation.ServiceName == ""`）时，沿当前 `CompiledRegistry.Files` 的 `Dependency` 反向 `import` 闭包图传递检索直接与间接引用该基础文件的全部业务 `.proto` 所定义 `Service`，再映射至 `contract_module_services`、下游 `DEPEND`/`DISPATCH` 消费模块及其负责人与所属 `ArchProcess`。

### 2.6 活体接口参考文档中心与 `SourceCodeInfo` 萃取引擎 (`internal/server/protodoc`, `F-18`, `ADR-18` / M23)

依托 `protocompile`（`SourceInfoStandard`）或带有 `--include_source_info` 的 `.pb` 描述集，`protodoc` 在描述集编译或激活时同步增量萃取全注释驱动结构并持久化至 `contract_proto_doc_symbols`：

1. **`SourceCodeInfo` 行号跨度与结构化标签萃取 (`ExtractDocSymbols`)**：
   - 遍历 `FileDescriptorProto.SourceCodeInfo.Location`，按 `Path` 索引解析 `Service`、`Method`、`Message`、`Field`、`Enum` 与 `EnumValue` 的 `StartLine` / `EndLine`（1-based）、`LeadingComments`、`TrailingComments`；
   - 结构化标签解析器识别注释中的三类规范标记：
     - **`@deprecated`（或字段/方法/服务 Option `deprecated = true`）**：提取废弃原因并在接口页渲染高危淘汰警示横幅；
     - **`@owner <team_or_user>`**：标注接口维护负责人；
     - **`@error_code <code> <http_or_cros_code> <description>`**：逐行萃取为结构化错误码明细表 `error_codes_json`。
2. **Enum 全量字典、架构多实现血缘、黄金真实样本与缺省 JSON 样例**：
   - **Enum 值字典**：提取全部枚举项名称、整数值、注释及行号；
   - **黄金用例优先 + 缺省样本生成**：查询 `contract_golden_suite_items` 中匹配 `(service_name, operation)` 的最新精选报文反序列化 JSON 作为「真实推荐调用样例」；若无黄金样本，基于 `protoreflect.MessageDescriptor` 递归构造类型安全的缺省 JSON Request/Response 模板（内置循环引用检测与 `max_depth <= 12` 护栏，64 位整数输出字符串示例）；
   - **多实现契约血缘聚合（`ADR-16` 联动）**：查询 `contract_service_contracts` 与 `contract_module_services` 关联输出 `Service` 所属「定义契约库 (`CONTRACT_LIB`)」、「独占实现模块」或「全部多实现模块 (`impl_key + ArchProcess`)」，附带跳转 `/topology` / `/architecture` 锚点；
   - **Markdown 一键导出 (`ExportMarkdown`)**：生成包含服务摘要、方法入参/出参嵌套表格、枚举字典、错误码说明、血缘与示例 JSON 的自包含标准 Markdown 手册（所有 `.proto` 注释在入库/导出前强制纯净转义，Web 渲染严禁 `dangerouslySetInnerHTML`）。

---

## 3. 协议头级 + Protobuf 语义字段级双层回归 Diff 引擎 (`internal/server/diff`)

双层回归断言引擎对每条重放请求的录制基线应答组（`Expected`）与实际回收应答组（`Actual`）执行递进式精准比对：

### 3.1 第一层：CROS RPC 协议头与载荷字节快速比对

| 比对项 | 比对策略 | 差异判定结果 |
| :--- | :--- | :--- |
| **分片数量与类型** | 比对帧序列长度、`ucMsgType`（`RSP` vs `RSP_SEG`）、`usRspMsgNo`、`isPacked` | 不一致直接标记头层 `FAILED` |
| **业务返回状态码** | 比对 `uiStatusCode` 及 V4 `ullStatusCode`（例如 `0` 突变为错误码） | 不一致直接标记头层 `FAILED` 并高亮状态码字段 |
| **固定豁免头字段** | 服务端时间戳 `ullServerRecvTime`、`ullServerSendTime`、扩展头 `ullServerEnqueueTime`，以及客户端运行态回显 `ullSNO`、`aucTraceBuff`、`ullClientSendTime` | **永久豁免，不参与相等性断言** |
| **Payload 原始字节** | `bytes.Equal(expectedPayload, actualPayload)` | 若完全相等且头层通过，直接短路返回 **`PASS`**（跳过第二层开销） |

### 3.2 第二层：`protoreflect` 类型感知语义树 Diff 算法

当第一层协议头一致但 `Payload` 原始字节存在差异时（例如 `map` 序列化字节顺序不同、或包含被忽略的动态业务字段、或发生真实业务数值突变），触发第二层语义比对：

1. **无 `.pb` 映射降级**：直接计算并返回 `ByteDiffSummary`（期望长度、实际长度、首个差异字节偏移量 `FirstDiffOffset` 及前后 32B Hex 切片），判定为 `FAILED`。
2. **有 `.pb` 映射递归语义比对 (`DiffProtoMessages`)**：
   - **严格快照 Schema 版本锁定**：解码 `Actual` 原始载荷时，必须严格使用录制基线记录所归档的 `(schema_id, schema_version)`，杜绝因管理员激活新 IDL 版本导致回归基线漂移；
   - 将 `Expected` 与 `Actual` 分别反序列化为 `dynamicpb.Message`；
   - **未知字段防漏判机制**：通过 `protoreflect.Message.GetUnknown()` 提取双方原始载荷中未在当前 `.pb` 中声明的额外 Tag 字段；若 `Actual` 存在非空未知字节而 `Expected` 没有，记录 `FieldPath = "<unknown_fields>"`，判定为 **`FAILED`**（提示新代码引入了未备案的扩展字段，防止漏判）；
   - 合并生效忽略规则集合：`IgnoreMatcher = CompilePaths(Interface.DiffIgnorePaths ∪ Task.ExtraIgnorePaths)`（支持点分路径如 `header.server_time` 与数组通配路径如 `orders[*].trace_token`）；
   - 递归遍历 `Expected` 与 `Actual` 中所有被设置（`Has(fd)`）的 `protoreflect.FieldDescriptor`：
     - 若当前 `fieldPath` 命中 `IgnoreMatcher`，直接跳过；
     - **`fd.IsMap()`（无序键值语义，F-14.5）**：提取双方全部 Map Key 集合并排序遍历，仅当某 Key 缺失、多出或对应 Value 递归不等时记录 `FieldPath = path + "[" + keyStr + "]"`，**彻底免疫 Go/C++ Map 迭代乱序导致的字节差异**；
     - **`fd.IsList()`（`repeated` 严格保序语义，F-14.5）**：按索引 `i = 0 .. max(lenExp, lenAct)-1` 逐位比对，索引错位或长度不等均记录 `FieldPath = fmt.Sprintf("%s[%d]", path, i)`；
     - **嵌套 `MessageKind`**：拼接 `path + "." + string(fd.Name())` 递归下钻；
     - **标量与枚举类型**：精确比较原始值（浮点数处理 `-0.0 == +0.0` 与 `NaN`）。
   - **最终裁决**：若过滤忽略路径与 Map 顺序噪声后 `len(fieldDiffs) == 0`，则该请求最终裁决为 **`PASS`**！否则裁决为 **`FAILED`** 并输出完整 `[]FieldDiff`。

```go
package diff

type FieldDiff struct {
	FieldPath string `json:"field_path"` // 如 "pricing.discount_cents" 或 "items[2].sku_id"
	DiffKind  string `json:"diff_kind"`  // "MODIFIED" | "ADDED" | "REMOVED"
	Expected  any    `json:"expected"`   // 64 位整数统一格式化为 string 防前端精度丢失
	Actual    any    `json:"actual"`
}
```

---

## 4. 微前端控制台架构与组件设计 (`frontend/src/`)

### 4.1 模块联邦导出契约、六组菜单与路由矩阵 (`ADR-24`, `ADR-29`, `ADR-30`, `ADR-32`, `ADR-40`)

前端通过 `vite.config.ts` 固定 `base: '/contract/'`，向外暴露 `./App` 与 `./menu`。独立与嵌入模式共用 `contractMenuConfig`，共 6 组 16 项，普通用户可见 15 项。当前布局见 [ADR-40](../05-adr/40-workbench.md)。

| 菜单分组 | 菜单名称 | 子路由路径 (`MODULE_BASE_PATH = '/contract'`) | 页面组件 | 可见角色 | URL Search Params 状态同步项 |
| :--- | :--- | :--- | :--- | :---: | :--- |
| **总览** *(默认首页)* | **工作台** | `/dashboard` | `DashboardWorkbenchPage` | 全体登录用户 | `view` (`tasks` \| `overview`), `subsystem_id`（三维健康分 + **`F-24` 静态规范合标率卡片** + **`F-38` 五态服务雷达卡片** + `has_evaluations_30d`/黄金覆盖率） |
| **接口与契约** | **契约中心** | `/proto-docs` | `ProtoDocsWorkbenchPage` | 全体登录用户 | `docs_view` (`reference` \| `sources` \| `graph`), `service_name`, `schema_id`, `repo_id`, `file_id`, `search`, `#L<n>` |
| **接口与契约** | **契约入库** | `/proto-pipeline` | `ProtoPipelineWorkbenchPage` | 全体登录用户（写操作限 `Admin`） | `stage` (`collect` \| `normalize` \| `reconcile` \| `publish`), `repo_id`, `run_id`, `search` |
| **现网与架构** | **现网发现** | `/discovery` | `DiscoveryWorkbenchPage` | 全体登录用户（受 Agent 可见性守卫） | `agent_id`, `csg_addr`, `mode` (`tree` \| `graph`), `scope_tab` (`local` \| `ldc`), `search`, `diff_left`, `diff_right`（无 Agent 时展示 `/agents` + `/proto-catalog` 双引导卡片） |
| **现网与架构** | **服务对齐与认领** | `/proto-catalog` | `ProtoCatalogWorkbenchPage` | 全体登录用户 | `catalog_view` (`radar` \| `inbox` \| `methods`), `state`, `service_name`, `golden_filter`, `schema_id`, `claimed_status`, `search`, `page`, `page_size` |
| **现网与架构** | **架构模型** | `/architecture` | `ArchitectureWorkbenchPage` | 全体登录用户 | `tree` (`logical` \| `physical`), `subsystem_id`, `group_id`, `module_id`, `proc_group_id`, `arch_process_id` |
| **现网与架构** | **架构拓扑** | `/topology` | `TopologyWorkbenchPage` | 全体登录用户 | `view` (`LOGICAL` \| `PHYSICAL`), `env_agent_id`, `session_id`, `focus` / `topo_focus`, `topo_ego`, `topo_ego_hops`, `topo_subsystems`, `topo_my`, `topo_status`, `topo_hide_isolated`, `topo_hub_fold`, `topo_contract_mode` (`AGG` \| `EXPAND`), `topo_realization` (`1` \| `0`), `topo_layout_id`（支持高清 `PNG/SVG` 导出） |
| **调用与回归** | **调用录制** | `/record` | `RecordingWorkbenchPage` | 全体登录用户 | `scope` (`SHARED` \| `PRIVATE`), `status`, `search`, `auto_start` (`1`), `agent_id`, `page`, `page_size` |
| **调用与回归** | **调用链分析** | `/call-chains` | `CallChainWorkbenchPage` | 全体登录用户 | `session_id`, `view` (`tree` \| `flat`, 默认 `tree`), `live` (`1`), `hide_noise`, `direction`, `exchange_type`, `service_name`, `operation`, `sno`, `trace_id`, `entity_key`, `has_error` (`true`), `is_replayable`, `keyword`, `seq_root_id`, `page`, `page_size` |
| **调用与回归** | **黄金用例库** | `/golden-suites` | `GoldenSuitesWorkbenchPage` | 全体登录用户 | `arch_process_id`, `service_name`, `status`, `suite_id`, `search`, `page`, `page_size` |
| **调用与回归** | **重放与回归** | `/replay` | `ReplayWorkbenchPage` | 全体登录用户 | `trigger_source`, `task_id`, `session_id`, `auto_create` (`1`), `agent_id`, `arch_process_id`, `strategy`, `target_process_id`, `status`, `page`, `page_size` |
| **变更与门禁** | **MR 门禁与规范** | `/proto-governance` | `ProtoGovernanceWorkbenchPage` | 全体登录用户 | `gov_tab` (`mr-gates` \| `breaking-audit` \| `rules` \| `vocab` \| `report`), `runId`, `mr_page`, `mr_page_size`, `repo` |
| **变更与门禁** *(M49)* | **CI 回归门禁** | `/ci-gates` | `CIGatesWorkbenchPage` | 全体登录用户 | `gate_status`, `arch_process_id`, `env_agent_id`, `search`, `page`, `page_size` |
| **变更与门禁** | **源码整改建议** | `/proto-remediation` | `ProtoRemediationWorkbenchPage` | 全体登录用户 | `status`, `wave`, `keyword`, `plan_id` |
| **环境与设置** *(沉底低频)* | **Agent 与进程** | `/agents` | `AgentManagementPage` | 全体登录用户 | `scope` (`SHARED` \| `PRIVATE`), `agent_id`, `process_id`, `open_mount` (`1`), `lease_state`, `status`, `page`, `page_size` |
| **环境与设置** | **模块参数配置** | `/admin/settings` | `AdminSettingsPage` | `contract_admin` (`adminOnly`) | -（含 CI Token、LLM 建议、`outbound_trusted_cidrs` 信任白名单、`noise_service_rules` 与跨机 `code-notifier`/SMTP 参数脱敏配置） |

* **历史深链与默认落地页平滑重定向契约（100% 无损保留 Query 参数与 `#hash`）**：
  - `/`、`/contract`、`/contract/` $\rightarrow$ `replace` 重定向至 `/dashboard`；`/sessions` $\rightarrow$ `replace` 重定向至 `/record`；
  - `/architecture?tab=topology|verify|physical&...` $\rightarrow$ `replace` 重定向至 `/topology?...`；
  - `/proto-sources?view=governance&...` $\rightarrow$ `ProtoSourcesRouteWrapper` 重定向至 `/proto-pipeline?...`；其余 `/proto-sources?...` $\rightarrow$ `/proto-docs?docs_view=sources&...`（完整保留 `file_id`、`repo_id`、`bundle_id` 与 `#L<n>`）；
  - `/proto-docs?docs_view=catalog|catalog-ops|unified-catalog` 或未指定 `reference|sources|graph` 且携带 `?state=*`/`?claimed_status=UNCLAIMED` $\rightarrow$ `ProtoDocsRouteWrapper` 重定向至 `/proto-catalog?...`；
  - `/schemas`（无 `tab` 或 `tab=assets`）$\rightarrow$ `/proto-pipeline?stage=publish`；`/schemas?tab=docs|sources|graph` $\rightarrow$ `/proto-docs?docs_view=reference|sources|graph`；`/schemas?tab=catalog*` $\rightarrow$ `/proto-catalog`；`/schemas?tab=mr-gates|lint-*` $\rightarrow$ `/proto-governance?gov_tab=*`。

> **通用分页硬约束**：所有分页列表统一复用 `@code/common` 的 `Pagination` 与 `usePaginationState`（同步至 `useSearchParams`），每页条数选项固定为 **`15 / 25 / 50 / 100`（默认 `25`）**，控件布局严格为 `[首页] [上一页] [5页连续数字滑动窗口] [下一页] [末页] [条/页下拉框]`。

### 4.2 核心工作台 React 组件分层树

```text
src/
├── components/
│   ├── WorkspaceUtilityHeader/             # [M26/ADR-18] 适配门户嵌入模式 (EmbeddedRoutes 无 sub-app 顶栏) 与 StandaloneShell 的通用右上角轻量化工具条
│   ├── NotificationBell/                   # [M26/ADR-18] 全局站内通知铃铛、未读计数徽章与 Popover 收件箱（挂载于 StandaloneShell 与 WorkspaceUtilityHeader）
│   │   ├── NotificationBellPopover.tsx     # 未读角标、SSEBroker(userID) notification.created 定向刷新、单条/一键已读及跳链直达
│   │   └── NotificationInboxDrawer.tsx     # 全量分页历史通知检索（15/25/50/100）
│   ├── ArchCanvas/                         # 通用单层平铺逐级下钻架构拓扑引擎 (React Flow v12 + ELK Inline Worker, ADR-15/17/18)
│   │   ├── ArchCanvas.tsx                  # 视口底座 (.code-arch-canvas 作用域 / 平移缩放 / 小地图 / Esc返回上一级 / LOD 类名)
│   │   ├── ArchCanvas.css                  # 100% --color-* Token 样式、box-sizing:border-box 1:1 尺寸契约及 4 组工具栏/Popover 样式
│   │   ├── layout/
│   │   │   ├── elk.worker.ts               # ELK 单层正交排版内联 Worker (?worker&inline)
│   │   │   ├── useElkLayout.ts             # 单层 layered 参数 (nodeNodeBetweenLayers=110, FIRST/LAST) 与 1:1 节点宽高映射
│   │   │   ├── layoutProcessor.ts          # ELK 坐标后处理、四向智能锚点选择、React Flow 平面节点/边模型构建与同组偏移计算
│   │   │   ├── layoutMerger.ts             # [M19/M21] 按作用域隔离位置记忆、仅 pinned 节点锁定、单层碰撞消解与节点集合 Diff
│   │   │   └── layoutPersistence.ts        # [M19/M21] 加载优先级、团队基准/书签 `${focusScope}::${extId}` 差量与作用域草稿叠加
│   │   ├── model/
│   │   │   ├── hierarchy.ts                # 树索引、祖先物化路径、面包屑链与 LCA (最近公共祖先) 纯函数
│   │   │   ├── overlay.ts                  # [M19/M20] 一致性叠加合成: 动态 VIOLATION/UNATTRIBUTED/IMPL_UNRESOLVED 边/虚拟节点与静态边状态映射
│   │   │   ├── rollup.ts                   # 纯前端单层边汇总 (直接子容器代表 + 外部传送门)、AGG/EXPAND 投影与最差状态收敛
│   │   │   ├── subgraph.ts                 # [M19/M21] 单层聚焦裁剪 (仅直属子节点 + 外部传送门)、有向邻域、多维过滤与规模守卫
│   │   │   ├── noiseReduction.ts           # [M19] Hub 插头折叠 (违规边豁免) 与 1-Hop 聚光灯集合
│   │   │   └── metrics.ts                  # Tarjan SCC 循环依赖分析与扇入扇出统计 (排除 REALIZATION 实现关系边)
│   │   ├── nodes/
│   │   │   ├── ContainerNode.tsx           # 单层容器卡 (260x96 border-box、4向双向Handle、双击/[进入 ▸] 下钻、📌 图钉、Hub 插头徽章)
│   │   │   ├── ModuleNode.tsx              # 功能模块与 «interface» 库卡 (240x88 border-box、4向双向Handle、📌 图钉、✨ 新增徽标)
│   │   │   ├── ExternalContextNode.tsx     # [M19/M21] 聚焦视图外部传送门卡 (240x104 border-box、4向双向Handle、FIRST/LAST 方向修饰与跳转聚焦)
│   │   │   ├── ExternalNode.tsx            # 外部系统/外部端点终端卡 (216x72 border-box、4向双向Handle)
│   │   │   └── UnregisteredInterfaceNode.tsx # 未登记接口与「实现待定 (IMPL_UNRESOLVED)」虚拟终端卡 (216x72 border-box、4向双向Handle)
│   │   ├── edges/
│   │   │   └── RollupEdge.tsx              # 四向智能锚点正交折线/SmoothStep 汇总边 (多边同锚点偏移、八分类着色、REALIZATION UML 虚线)
│   │   └── panels/
│   │       ├── ArchCanvasToolbar.tsx       # 4 组渐进式工具栏 (视角环境 / 搜索与异常快筛 / [⚙️ 筛选与图层] Popover + Filter Chip / 布局书签)
│   │       ├── TopologyBreadcrumbBar.tsx   # [M21] 顶部层级面包屑导航条 (返回上一级 + 层级路径 + 当前层统计胶囊 + 返回全局)
│   │       ├── TopologyBookmarkDrawer.tsx  # [M19] 个人视图书签管理抽屉 (基于 @code/common Drawer)
│   │       ├── VisibilityGuardDialog.tsx   # [M19] 可见节点守卫引导弹窗 (先过滤 / 仍要展示)
│   │       ├── ArchSummaryBar.tsx          # 一致性比对八分类摘要栏 (含第八类 IMPL_UNRESOLVED「实现待定」) 与待定归属待办入口
│   │       ├── NodeInspectDrawer.tsx       # 选中节点属性画像、上下游关系与 PROVIDE/DEPEND/多实现契约快速跳转抽屉
│   │       └── EdgeDetailDrawer.tsx        # 汇总边底层契约明细抽屉 (通过 nodeMap 解析展示节点中文名与类型徽章 + 跳转源/目标域)
│   └── PacketAnatomyDrawer/                # 面向业务视角的报文调用透视与底层解剖抽屉 (供调用链分析台与拓扑一致性边复用)
│       ├── PacketAnatomyDrawer.tsx         # 抽屉外壳与无模态嵌入容器 (支持 [💼 业务视图 | 🔬 协议专家] 双模切换)
│       ├── BusinessSummaryBar.tsx          # 顶部业务调用概览条 (服务/方法大标题、状态码徽章、TraceID 一键复制、往返耗时与链路)
│       ├── BusinessPayloadCompareView.tsx  # 核心业务孪生视窗: 请求入参 vs 返回结果左右双栏并排 (Split View, 树状高亮/折叠/一键复制)
│       ├── RpcLatencyWaterfallBar.tsx      # 微秒级阶段耗时彩色甘特条 (网络传输 / 入队排队 / 服务端业务执行)
│       ├── AdvancedProtocolAccordion.tsx   # 底层协议与十六进制专家排错手风琴折叠区 (默认收起，反序列化失败自动展开)
│       ├── CommHeadBitmapCard.tsx          # ① 24B 公共头字节偏移位图可视化卡片 (折叠区子组件)
│       ├── SessionHeadDetailCard.tsx       # ② 会话头版本识别与底层二进制字段表 (折叠区子组件)
│       ├── ExtendHeadTraceCard.tsx         # ③ DOTR 扩展头 TLV 原始段与时间戳 (折叠区子组件)
│       └── PayloadJsonHexSplitView.tsx     # ④ 16B 对齐 Raw Hex 与底层报文对照视窗 (折叠区子组件)
├── pages/
│   ├── DiscoveryWorkbenchPage/             # 0a. [架构数字孪生] 现网发现工作台 (/discovery - ADR-24, M30a~M31)
│   │   ├── DiscoveryTopBar.tsx             # Agent(SHARED/PRIVATE 过滤)、单行 csg_addr 选择器、离线 stale 横幅、[刷新]/[保存快照]/[快照对比] 与 [树表|依赖图] 切换
│   │   ├── DiscoveryProcessTreeTable.tsx   # 默认模式 A: 进程主轴树表(多PID折叠/观测角色/纳管状态/身份置信/纯客户端一级行/本机与跨板LDC页签/服务撮合与多宿主徽章)
│   │   ├── DiscoveryLiveDepGraph.tsx       # 模式 B: 零抓包实时依赖图 (订阅进程 -> 服务名 -> 发布进程, 1-Hop Ego 聚焦)
│   │   ├── DiscoverySnapshotDiffDrawer.tsx # 680px Drawer: 快照时间线(置顶/标签/删除) + 时间轴与跨环境双模 Diff
│   │   ├── DiscoveryBatchActionBar.tsx     # 底部批处理条: [纳管到物理蓝图](M30b) / [一键立即录制](M31) / [编排仿真任务](M31)
│   │   └── IdentityDisambiguationModal.tsx # 身份歧义候选选择 & P3 低置信确认弹窗
│   ├── DashboardWorkbenchPage/             # 0. [全局概览] 契约治理全景大盘 (/dashboard - F-24)
│   │   ├── DashboardWorkbenchPage.tsx      # 三维健康指数总分 (40+30+30)、漂移雷达、契约认领看板、回归防线
│   │   ├── StaticComplianceCard.tsx        # [M25/F-24] 独立 Proto 静态规范合标率指标卡（Git 合标均值、ERROR/WARNING 分布、MR 门禁率与跳转 /schemas?tab=mr-gates）
│   │   └── FiveStateRadarCard.tsx          # [M31/F-38] 权威 SHARED 环境五态服务健康雷达 (现网裸奔/无主孤儿/纸面僵尸/认领后消失/放置漂移)
│   ├── RecordingWorkbenchPage/             # 1. [契约核验与回归] 契约采集工作台 (/record)
│   │   ├── ActiveRecordingBanner.tsx       # 活跃录制状态卡: 实时帧计数、A-01 存量长连接重连告警、一键停录与【实时跟流调试】
│   │   ├── RecordingStartDrawer.tsx        # 发起协同录制抽屉(680px Drawer): 卡片式作用域、Agent 在线/租约防呆与预挂就绪分组进程树
│   │   └── RecordingSessionTable.tsx       # 录制素材分页台账表: 展示进程/帧数/归属，内置 [去调试] [发起重放] [架构验证] [发布共享] [删除]
│   ├── CallChainWorkbenchPage/          # 2. [调用作业] 调用链分析工作台 (/call-chains - 默认可折叠调用树 + 内联甘特瀑布)
│   │   ├── DebugSessionContextBar.tsx      # 调试上下文顶栏: 录制批次切换、[🌳 调用树 | 📋 原始时序平铺] 视图切换与 SSE 实时跟流控制
│   │   ├── LiveRpcFilterForm.tsx       # 多维 URL 筛选器: Service/Operation/ullSNO/TraceID/方向/has_error(含软错误)/关键字
│   │   ├── EntityLifecycleFilterStrip.tsx  # 跨调用链有状态业务实体生命线快捷胶囊条 (如 order_id=ORD_9981 [创建➔详情➔取消])
│   │   ├── CallChainTreeTable.tsx    # [默认主表 ?view=tree] 按根调用不割裂分页的多级可折叠因果调用树 (跨跳合并/并发/补偿徽章)
│   │   ├── InlineWaterfallBar.tsx          # 行内迷你甘特瀑布条 (以根调用跨度为 100% 轨道，--color-* 语义着色与关键路径高亮)
│   │   ├── RpcRecordTable.tsx          # [平铺备选视图 ?view=flat] 按请求发起序排列的平铺报文表 (#Seq + Conn#k·SNO + 水合架构链路)
│   │   ├── CallChainSequenceDrawer.tsx   # 全链路时序泳道 + 四段解剖双栏联动宽屏抽屉 (支持叠加重放 Diff / MOCK_MISS 图层)
│   │   ├── SequenceSwimlaneCanvas.tsx      # 纯原生 React SVG 交互式 UML 时序泳道画布 (三段耗时柱 + 可开关参数传递血缘弧线)
│   │   └── SinglePacketReplayDrawer.tsx    # 调用链闭包快速重放抽屉: 专属下游 ScopedMock 闭包透明预览、前置状态依赖链勾选回放与原地 Diff
│   ├── ReplayWorkbenchPage/                # 3. [调用作业] 调用重放工作台 (/replay)
│   │   ├── ReplayTaskCreatorModal.tsx      # 批量同构重放创建弹窗 (支持 URL ?session_id=X&auto_create=1 自动预选唤起)
│   │   ├── ReplayTaskTable.tsx             # 重放任务台账表 (PASS/FAILED/MOCK_MISS/TIMEOUT/ERROR 全序裁决)
│   │   └── ReplayReportDrawer/             # 双层回归 Diff 报告抽屉 (HeaderAssertionCard + ProtoFieldDiffTable + MockHitMissTimeline)
│   ├── GoldenSuitesWorkbenchPage/          # 4. [契约核验与回归] 黄金契约套件库 (/golden-suites - F-25)
│   │   ├── GoldenSuitesWorkbenchPage.tsx   # 按标准架构进程组织的自包含黄金套件台账、回归执行与明细管理
│   │   └── GoldenSuiteDetailDrawer.tsx     # 套件明细、入/出站报文样本与关联断言检查
│   ├── TopologyWorkbenchPage/              # 5. [架构与契约] 架构拓扑工作台 (/topology - 全屏独立画布外壳，含 SVG/PNG 导出)
│   │   └── TopologyWorkbenchPage.tsx       # 零外层胶囊 Tab，挂载 ArchTopologyTabPane 全视口高度承载逻辑/物理拓扑画布
│   ├── ArchitectureWorkbenchPage/          # 5. [架构与契约] 架构元素工作台 (/architecture - 左树顶部 [逻辑架构 | 物理进程] 双视图 SSOT)
│   │   ├── ArchTopologyTabPane.tsx         # [M19/M21] 拓扑画布核心状态编排宿主 (URL 同步、五段式管线、按 (view, focus_scope) 位置记忆与基准/书签管理)
│   │   ├── SubsystemGroupTreePanel.tsx     # [逻辑架构 ?tree=logical]: 子系统 ➔ 8级功能组 ➔ 功能模块/«interface»契约库模块定位与跨层搜索
│   │   ├── ModuleContractDetailPane.tsx    # 业务模块 PROVIDE(自动切实现契约+impl_key)/DEPEND(分发/具体实现)双表 & CONTRACT_LIB「定义的接口」页签(契约登记/实现矩阵/分发调用方)
│   │   ├── ArchProcessTreePanel.tsx        # [物理进程 ?tree=physical]: 标准进程组 (ArchProcessGroup) ➔ 标准业务进程 (ArchProcess) 树与搜索/CRUD
│   │   └── ArchProcessDetailPane.tsx       # 标准架构进程详情: 默认端口(含0纯客户端)/启动特征、组装承载的 FM 模块、汇总服务契约与宿主机挂载就绪血缘
│   ├── ProtoSchemaWorkbenchPage/           # 6. [Proto 契约治理] 四大独立工作台套件 (/proto-docs, /proto-sources, /proto-governance, /schemas - ADR-06/10/18/19)
│   │   ├── ProtoDocsWorkbenchPage.tsx      # [独立工作台 /proto-docs] 轻量专注接口文档与契约认领目录（无 SchemaPoolSummaryBar、双胶囊切换 reference/catalog-ops）
│   │   ├── ProtoSourcesWorkbenchPage.tsx   # [独立工作台 /proto-sources] 源码与 Git 仓专注工作台（无 SchemaPoolSummaryBar、直接承载 GitSourcesWorkbenchPane）
│   │   ├── ProtoGovernanceWorkbenchPage.tsx # [独立工作台 /proto-governance] MR 门禁流水 / 静态规则 / 领域词库 / AST 重复簇 4 页签主工作台（URL ?gov_tab=...）
│   │   ├── ProtoSchemaWorkbenchPage.tsx    # [独立工作台 /schemas] 描述集资产与跨包依赖工作台（保留 SchemaPoolSummaryBar + assets/graph 双页签 + 快捷导流）
│   │   ├── SchemaPoolSummaryBar.tsx        # /schemas 专属顶部全局生效池健康摘要栏: 生效制品数(含BASE_LIB)/服务数/方法数/架构认领率与 .proto/.pb 入口
│   │   ├── LivingProtoDocsPane.tsx         # [F-18] 活体接口参考文档中心: 左树包/服务分组导航 + 右侧文档视图、Markdown 导出
│   │   ├── ServiceReferenceDocView.tsx     # 服务级文档详情: 所属架构(定义方+全量实现方)、RPC 方法折叠卡片、@deprecated/@owner/@error_code、Enum 字典、黄金/缺省 JSON、file.proto#L42 跳链（指向 /proto-sources）
│   │   ├── GitSourcesWorkbenchPane.tsx     # [F-21/F-28/F-29] Git 契约仓绑定（AES 凭据脱敏表单、一键同步、一致性对账）、文件树与只读源码浏览
│   │   ├── ProtoReadOnlyCodeViewer.tsx     # 轻量级自研只读语法着色器（行号锚点 #L42 高亮、100% --color-* Token，无 Monaco 体积膨胀）
│   │   ├── ProtoCommitDiffView.tsx         # 基于 --color-* Token 的双栏/行内只读 Git 提交历史对比视图
│   │   ├── LintRuleAndVocabDrawer.tsx      # [F-30] 导出嵌入式 LintRuleAndVocabPanel（供 /proto-governance 主区平铺）与兼容抽屉壳 LintRuleAndVocabDrawer
│   │   ├── MRGateWorkbenchPane.tsx         # [F-29/F-31] Git MR 四合一门禁台账、变更文件虚拟树摘要、违规行号明细、Breaking 影响面与管理员 Override 审批弹窗
│   │   ├── SchemaAssetLedgerTable.tsx      # [/schemas ?tab=assets] 制品资产全景宽表: 默认按制品名聚合、source_type 来源徽章、在线源码 compile、批量激活与行内[⬆️新版本]
│   │   ├── SchemaAssetInspectDrawer.tsx    # 制品详情与历史抽屉(680px Drawer): 自有 .proto/外部 import/Git Commit 溯源、服务认领明细与同名全版本时间线回滚/停用/清理
│   │   ├── ProtoDependenciesGraphPane.tsx  # [/schemas ?tab=graph, F-32] 基于 @xyflow/react + elkjs 复用的跨 Schema import 依赖图与 PNG/SVG 导出
│   │   ├── SchemaUploadModal.tsx           # .pb 上传 & 在线纯 Go protocompile 源码包提交双模弹窗
│   │   ├── SchemaConflictModal.tsx         # 409 冲突与反向依赖阻断受控弹窗（结构化呈现方法冲突表 conflicts 或受影响下游制品表 broken_dependents）
│   │   ├── OperationMappingTable.tsx       # （挂载于 /proto-docs catalog-ops 胶囊或供断言复用）服务与 RPC 方法认领目录表
│   │   ├── ServiceSummaryRow.tsx           # 外层服务行组件: 服务全名、来源 .pb 制品、源 Proto、认领模块、RPC 计数
│   │   ├── OperationDocDrawer.tsx          # 方法级参数字典树与回归 Diff 忽略路径配置抽屉
│   │   ├── MessageSchemaInspectorTree.tsx  # 消息体参数定义字典树组件 (多层递归展开、Tag、类型高亮、注释透视)
│   │   └── DiffIgnoreFieldToggle.tsx       # 字段级 Diff 忽略复选框与路径自动生成控制器
│   ├── AgentManagementPage/                # 7. [环境与治理] Agent 与进程工作台 (/agents - 1:1 架构进程挂载、本地覆盖与预挂就绪看板)
│   │   ├── AgentScopeTabs.tsx              # 切换「团队公共 Agent (SHARED)」与「我的私有 Agent (PRIVATE)」
│   │   ├── AgentLeaseStatusBadge.tsx       # 实时展示空闲 / 录制占用 / 重放占用，管理员支持强制解锁
│   │   ├── AgentMountedProcessTree.tsx     # 右栏分组进程挂载与就绪树台账: 四色探针就绪灯、[本地已覆盖] 标记、组级/整机暂停恢复与 [前往发起录制 ->]
│   │   └── AgentProcessMountDrawer.tsx     # 挂载架构进程抽屉(680px Drawer): 架构进程树 1:1 勾选、⚡自动扫描宿主机匹配、内联本地覆盖与跳回 /architecture 引导
│   └── AdminSettingsPage.tsx               # 8. [环境与治理] 模块参数配置 (/admin/settings - adminOnly)
```

### 4.3 四段报文解剖抽屉前后端 TypeScript DTO 契约 (`PacketAnatomyDTO`)

由于单行 `RpcRecord` 同时归档无损 `raw_req_packet`、`raw_rsp_packet` 与结构化 `payload_json: {req, rsp}`，解剖抽屉一次加载即可在请求侧（`reqSide`）与应答侧（`rspSide`）之间零延迟切换。所有 `uint64` 字段在 JSON 契约中统一采用 **`string`**，严禁使用 `any`：

```typescript
// frontend/src/types/recording.ts

export interface ByteSliceSegment {
  offsetStart: number;       // 起始字节偏移，如 0, 8, 16, 20, 22, 23
  byteLength: number;        // 字节长度
  fieldName: string;         // 如 "unMagicInfo", "ullSNO", "uiLength", "usHeadLen"
  rawHex: string;            // 如 "43 53 45 2E 54 43 50 01" 或 "43 53 45 2E 54 43 50 04"
  displayValue: string;      // 如 '"CSE.TCP" + TCP(1)'、'"CSE.TCP" + MESH(4)' 或 "0x000000010009A2B3"
}

/** ① 第一段：24B 公共头偏移位图与校验概览 */
export interface CommHeadAnatomyDTO {
  magicAscii: string;        // "CSE.TCP"
  transportProtocol: number; // 0 = DEFAULT, 1 = TCP, 4 = MESH (dophi_mesh), ..., 7 = CUSTOMIZE
  transportName: string;     // "RPC_TRANSPORT_TCP" | "RPC_TRANSPORT_MESH" | ...
  snoDec: string;            // uint64 十进制字符串
  snoHex: string;            // "0x000000010009a2b3"
  uiLength: number;
  usHeadLen: number;
  ucMsgType: number;
  msgTypeName: string;       // "RPC_MSG_TYPE_REQ" | "RPC_MSG_TYPE_RSP" | ...
  isPacked: number;
  segments: ByteSliceSegment[]; // 精确覆盖偏移 0..23 的 6 个位图色块
}

/** 管理会话头语义摘要 (RPC_MNG_HEAD_S) */
export interface MngHeadSummaryDTO {
  role: number;
  roleName: string;
  type: number;
  typeName: string;
  rspResult: boolean;
  procName: string;
  procRet: number;
  svrAuthorize: boolean;
  encryption: number;
  enIntegrity: number;
  cipherSuite: number;
}

/** ② 第二段：多版本会话头明细与阶段耗时计算 */
export interface SessionHeadAnatomyDTO {
  headKind: 'REQ' | 'RSP' | 'MNG';
  detectedVersion: string;   // 如 "V05 (256B)" 或 "V04 (200B)"
  sessionHeadLen: number;
  serviceName: string;       // "{package}.{serviceName}"
  operation: string;
  reqType?: number;          // 1=Sync, 2=Async, 3=Oneway
  uiStatusCode?: number;
  ullStatusCode?: string;
  rspMsgNo?: number;
  traceBuffHex?: string;     // 16B aucTraceBuff Hex
  timingBreakdownUs?: {      // V3+ RSP 联合 TIME_STAMP 扩展头自动拆解的微秒级阶段耗时 (ADR-12)
    clientToServerUs?: number;
    networkAndFramingUs?: number; // max(0, roundTripLatencyUs - serverProcessUs)
    queueWaitUs?: number;         // ullServerEnqueueTime - ullServerRecvTime
    serverExecUs?: number;        // ullServerSendTime - ullServerEnqueueTime
    serverProcessUs?: number;     // ullServerSendTime - ullServerRecvTime (服务端总驻留)
  };
  mng?: MngHeadSummaryDTO;
  fields: Array<{ name: string; offsetRange: string; value: string }>;
}

/** ③ 第三段：0..N 段扩展头（DOTR Trace 与入队时间戳） */
export interface ExtendHeadAnatomyDTO {
  totalExtendBytes: number;
  trace?: {
    traceIdHex: string;      // 点击可一键筛选同批次全链路报文
    spanIdHex: string;
    fatherSpanIdHex: string;
    recordMsgSwitch: number;
  };
  serverEnqueueTime?: string;
  queueWaitUs?: number;      // 入队时间戳与处理开始时间差
  items: Array<{ ucType: number; typeName: string; usHeadLen: number; rawHex: string }>;
}

/** ④ 第四段：Protobuf 动态 JSON 与 16B 对齐 Raw Hex 对照 */
export interface PayloadAnatomyDTO {
  payloadOffset: number;     // 24 + usHeadLen
  payloadLength: number;
  isTruncated: boolean;
  isReplayable: boolean;
  decodeStatus: 'DECODED_JSON' | 'NO_SCHEMA_RAW_HEX' | 'DECODE_ERR_RAW_HEX' | 'TRUNCATED' | 'MNG_RAW'; // BuildPacketAnatomy 对 parsed.Mng != nil 须与 DecodeCrosFrameForProduct 对齐置 MNG_RAW（headKind='MNG' 且填充 mng 摘要与 fields），前端按管理帧分型渲染（「连接鉴权 / 管理帧，无业务载荷」），严禁因 serviceName 为空退化为 NO_SCHEMA_RAW_HEX 误报缺描述集
  schemaName?: string;
  schemaVersion?: number;
  messageFullName?: string;
  decodedJson?: Record<string, unknown> | Array<Record<string, unknown>>; // 支持单包对象或多段 RSP_SEG 数组
  rawFrameHexLines: Array<{  // 基于 raw_req_packet / raw_rsp_packet 按每行 16B 切片对齐生成的对照行
    offsetHex: string;       // "00000018"
    hexCols: string;         // "00 05 01 00 00 00 00 01  64 6f 70 68 69 2e 6f 72"
    asciiCols: string;       // "........dophi.or"
    region: 'COMM_HEAD' | 'SESSION_HEAD' | 'EXTEND_HEAD' | 'PAYLOAD';
  }>;
}

/** 单侧报文四段完整解剖结构（用于 reqSide 或 rspSide） */
export interface FrameSideAnatomyDTO {
  commHead: CommHeadAnatomyDTO;
  sessionHead: SessionHeadAnatomyDTO;
  extendHead: ExtendHeadAnatomyDTO;
  payload: PayloadAnatomyDTO;
  segmentCount: number;      // REQ 恒为 1；STREAM_RSP 为实际拼接的 RSP_SEG + RSP 总段数
}

export interface PacketAnatomyDrawerDTO {
  recordId: string;
  sessionId: string;
  direction: 'INGRESS' | 'EGRESS';
  exchangeType: 'UNARY' | 'STREAM_RSP' | 'ONEWAY' | 'REQ_ONLY' | 'RSP_ORPHAN' | 'MNG';
  roundTripLatencyUs?: number;
  srcModuleName?: string;
  dstModuleName?: string;
  reqSide?: FrameSideAnatomyDTO; // RSP_ORPHAN 时为空
  rspSide?: FrameSideAnatomyDTO; // ONEWAY 或 REQ_ONLY 时为空
}
```

### 4.4 消息体参数定义字典树与契约嵌套表 TypeScript DTO 契约 (`MessageSchemaTreeDTO`)

#### (1) 参数字段字典树节点契约
```typescript
// frontend/src/types/schema.ts

export type ProtoFieldKind =
  | 'INT32' | 'INT64' | 'UINT32' | 'UINT64' | 'SINT32' | 'SINT64'
  | 'BOOL' | 'ENUM' | 'STRING' | 'BYTES'
  | 'FLOAT' | 'DOUBLE' | 'MESSAGE';

export interface ProtoFieldNodeDTO {
  name: string;                // Proto 原名字段，如 "server_time"
  jsonName: string;            // JSON 序列化键，如 "serverTime"
  tagNumber: number;           // 字段编号，如 1, 2
  kind: ProtoFieldKind;        // 数据类型
  typeName?: string;           // 嵌套 Message 或 Enum 的类型全名，如 "dophi.common.Head"
  cardinality: 'OPTIONAL' | 'REQUIRED' | 'REPEATED';
  isMap: boolean;              // 是否为 map<K, V> 映射
  comments?: string;           // 提取自 SourceCodeInfo 的注释
  fieldPath: string;           // 自动计算的规范点分/数组通配路径，如 "header.server_time", "items[*].id"
  isIgnoredInDiff: boolean;    // 当前方法或服务级是否已配置忽略
  children?: ProtoFieldNodeDTO[]; // 针对 MESSAGE 递归展开的子字段树 (最大递归深度 12)
}

export interface OperationSchemaTreeDTO {
  operationId: string;
  serviceName: string;         // "{package}.{serviceName}"
  operation: string;           // "DeductBalance"
  protoFile: string;           // "account.proto"
  clientStreaming: boolean;
  serverStreaming: boolean;
  diffIgnorePaths: string[];   // 当前方法生效的忽略路径清单
  inheritedIgnorePaths: string[]; // 继承自架构服务级的忽略清单
  reqMessage: {
    fullName: string;
    fields: ProtoFieldNodeDTO[];
  };
  rspMessage: {
    fullName: string;
    fields: ProtoFieldNodeDTO[];
  };
}
```

#### (2) 描述集制品台账与服务级分页契约目录树 TypeScript DTO 契约 (`ADR-10`)
```typescript
export type ProtoCategory = 'BASE_LIB' | 'BUSINESS' | 'GATEWAY';

export interface ResolvedSchemaDependencyDTO {
  schema_id: string;
  schema_name: string;
  version: number;
  category: ProtoCategory;
  is_active: boolean;
  matched_protos: string[];    // 由该前置描述集供给的 import .proto 路径
}

export interface BrokenDependentItemDTO {
  schema_id: string;
  schema_name: string;
  version: number;
  missing_import_or_symbol: string; // 停用或破坏性升级导致的缺失文件或 Message 符号
}

export interface ProtoSchemaLedgerItemDTO extends ProtoSchema {
  category: ProtoCategory;
  proto_file_count: number;
  service_count: number;
  operation_count: number;
  external_imports: string[];
  claimed_service_count: number;
  claimed_ratio: number;       // service_count == 0 (纯类型 BASE_LIB) 时为 1.0，UI 展示“基础类型库”
  version_count: number;       // 同名制品累计版本数 (latest_only=true 聚合徽章使用)
  latest_version: number;
  active_version?: number;
  created_by_name?: string;
  resolved_dependencies: ResolvedSchemaDependencyDTO[];
}

export interface ServiceContractGroupDTO {
  serviceName: string;         // 聚合键: "{package}.{serviceName}"
  protoPackage: string;
  protoService: string;
  protoFile: string;
  sourceSchema?: {             // 来源 .pb 制品徽章 (全局契约目录树跨集溯源)
    id: string;
    name: string;
    version: number;
    category: ProtoCategory;
    isActive: boolean;
  };
  claimedByModule?: {          // 架构血缘: 认领此服务的公共架构模块
    id: string;
    code: string;
    name: string;
    subsystemName: string;
  };
  totalOperations: number;
  unaryCount: number;
  streamCount: number;
  isActive: boolean;
  operations: ProtoOperation[]; // 服务端保证同一 Service 下的全部方法完整不跨页割裂
}
```

### 4.5 架构物理进程蓝图、Agent `1:1` 挂载就绪与跨工作台流转契约 (`F-15.1`~`F-15.5`, `ADR-09`)

#### (1) 架构物理进程蓝图与 Agent 挂载就绪 TypeScript DTO 契约（零 `any`）
```typescript
// frontend/src/types/arch.ts & frontend/src/types/agent.ts

export type ProbeDesiredState = 'ARMED' | 'DISARMED';

export type ProbeReadinessStatus =
  | 'READY'          // 🟢 eBPF 已预挂 + PID 已定位 + 存量直连连接数 == 0 (随时 0ms 零重启开录/重放)
  | 'NEED_RECONNECT' // 🟡 eBPF 已预挂 + PID 已定位 + 存在预挂前存量直连 (空闲期重连一次即可永久就绪；重放硬阻断 409)
  | 'WAITING_PROC'   // 🔵 eBPF 已预挂 + sched_process_exec/fork 待命等待目标进程启动
  | 'MONITORING'     // 🟣 当前正处于活跃录制/重放作业中
  | 'DISARMED'       // ⚪ 用户手动暂停该进程探针
  | 'OFFLINE'        // ⚫ 所属环境 Agent 离线失联
  | 'CAP_DENIED'     // 🔴 Agent 缺少 CAP_BPF / CAP_NET_ADMIN / CAP_PERFMON / CAP_SYS_PTRACE 权限
  | 'ERROR';         // 🔴 探针挂载或规则同步异常

export interface AgentEnvironmentDTO {
  id: number;
  name: string;                        // 1 台 Agent = 1 套独立环境 (如 "SIT-公共环境-01", "Alice-本地联调")
  endpoint: string;
  scope: 'SHARED' | 'PRIVATE';
  owner_id: number | null;
  fallback_agent_id: number | null;    // 可选绑定的公共 SHARED 基线环境 Agent ID（同机未挂载下游兜底）
  status: 'ONLINE' | 'OFFLINE';
  mounts_revision: number;             // 乐观并发版本号，保存挂载抽屉时回传 expected_revision
  expected_armed_digest: string;
  armed_digest: string;
  lease_type: '' | 'RECORDING' | 'REPLAY';
  lease_holder_name?: string;
}

export interface ArchProcessGroupDTO {
  id: number;
  code: string;
  name: string;
  sort_order: number;
  description: string;
  processes?: ArchProcessDTO[];
}

export interface ArchProcessDTO {
  id: number;
  group_id: number;
  group?: ArchProcessGroupDTO;
  code: string;                        // 全局唯一标准进程编码，如 "sut-order"
  name: string;                        // 展示名称，如 "订单核心服务进程"
  default_listen_port: number;         // 0..65535 (0 表示纯客户端无监听端口)
  default_cmd_pattern: string;         // 默认 /proc/<pid>/cmdline 匹配特征
  default_extra_downstreams: string[]; // 默认补充下游 ["IP:Port"]
  sort_order: number;
  description: string;
  modules?: ArchModuleSummaryDTO[];    // 架构层唯一组装承载的 FM 功能模块集合 (1:N)
  mount_count?: number;                // 已被宿主机 Agent 挂载的实例数
}

export interface AgentProcessMountDTO {
  id: number;                          // contract_processes.id
  agent_id: number;
  arch_process_id: number;             // UNIQUE(agent_id, arch_process_id) 单机严格 1:1
  arch_process?: ArchProcessDTO;
  // 有效继承值（方便三工作台分组进程树统一渲染）
  group_id: number;
  group_name: string;
  code: string;
  name: string;
  listen_port: number;                 // EffectiveListenPort = override_listen_port ?? default_listen_port
  cmd_pattern: string;                 // EffectiveCmdPattern = override_cmd_pattern || default_cmd_pattern
  // 本地覆盖配置（为空/null 表示完全继承架构蓝图默认基线）
  has_override: boolean;
  override_listen_port: number | null;
  override_cmd_pattern: string;
  advertise_ip: string;
  extra_downstreams: string[];
  description: string;
  // eBPF 默认自动预挂与实时就绪诊断快照
  probe_desired_state: ProbeDesiredState;
  probe_status: ProbeReadinessStatus;
  resolved_pid: number;
  established_conns: number;
  need_reconnect: boolean;
  diag_message: string;
  last_diag_at?: string;
}
```

#### (2) 「架构进程定义 ➔ Agent 常驻待命挂载 ➔ 智能预选秒级双录」三台同构树与双向深链动线 (`ADR-09` & `ADR-11`)
- **`架构元素` (`/architecture?tree=physical`) 定义蓝图**：左栏顶部分段开关切换 `[逻辑架构 | 物理进程]`；在 `物理进程` 树中由 `contract_admin` 统一维护 `ArchProcessGroup ➔ ArchProcess`、默认端口/启动特征及 `FM` 模块组装；点击任一组装模块可切回 `?tree=logical&module_id=M`，点击服务契约跳 `/schemas?active_only=true&search=<service_name>`，点击下方宿主机挂载血缘跳 `/agents?scope=<scope>&agent_id=<aid>&process_id=<pid>`；
- **`Agent 与进程` (`/agents`) Day-1 环境级 `1:1` 挂载与常驻预挂待命**：
  - `GET /api/agents/:id` 与 `PUT /api/agents/:id/process-mounts` 强制预加载 `ArchProcess.Group` 与 `ArchProcess.Modules`，按 `effective_listen_port ASC, id ASC` 排序并调用 `FillFromArchProcess()` 填充完整继承属性（严禁忽略 DB 查询错误）；
  - 右栏副标题明确标注为 **「环境进程部署映射与常驻待命探针 (配置一次 · 零损耗待命)」**，展示七态探针就绪徽章、`[本地已覆盖]` 标记与按进程/组/整机 `暂停探针 / 恢复预挂`；
  - 点击 `[⚡ 批量挂载架构进程]`（或响应跨工作台深链 **`/agents?scope=<scope>&agent_id=<id>&open_mount=1`**，具备写权限时自动滑出）打开 **`AgentProcessMountDrawer` (`680px` Drawer)**：支持 `/proc` 自动匹配高亮、`expected_revision` 乐观并发保护，保存时在线空闲 Agent 自动触发 `/agent/v1/monitors/arm`；
  - 右栏顶栏提供 **`[🎬 发起录制]`** 按钮（当 Agent `ONLINE`、空闲且已挂载进程时启用），点击直达 `/record?auto_start=1&agent_id=<id>`；
- **`调用录制` (`/record`) Day-2 任务级智能预选与开箱双录 (`RecordingStartDrawer`)**：
  - `RecordingWorkbenchPage` 解析 URL `?auto_start=1&agent_id=<id>` 自动打开 `RecordingStartDrawer` 并预选指定环境 Agent（抽屉关闭时自动清理一次性 `auto_start` 参数避免刷新重弹）；若当前所选 Agent 尚未挂载任何进程，空状态卡片渲染 **`[前往挂载架构进程 →]`** 按钮一键跳回 `/agents?scope=<scope>&agent_id=<id>&open_mount=1`；
  - 进程选择器标题消歧为 **「本次采集目标进程（从已挂载进程中圈定范围 · 默认同时录制入口 INGRESS 与出口 EGRESS）」**；
  - **智能默认预勾选规则**：打开抽屉或切换环境 Agent 时，筛选 `probe_desired_state !== 'DISARMED'` 的可用进程——当可用数 `1 <= N <= 5` 时**默认自动全选**（单进程及常规联调 0 次手动勾选直接开录），当 `N > 5` 时默认仅自动勾选 `probe_status === 'READY'` 的进程；`DISARMED` 进程置灰禁用勾选；工具栏提供 `[全选可用]`、`[仅选就绪]`、`[🔗 勾选关联下游]`（根据当前已勾选进程承载模块的 `DEPEND` 契约自动补选同 Agent 下游挂载进程）与 `[清空]`。

#### (3) 「录制 ➔ 调试 ➔ 重放 / 架构验证」高频作业闭环动线
- **从 `调用录制` (`/record`) 出发**：
  - 活跃录制进行中时，点击顶部状态卡【实时跟流调试】$\rightarrow$ 跳转 `/call-chains?session_id=<id>&live=1`，自动开启 SSE `rpc_record.persisted` 实时订阅；
  - 在录制素材台账表任一行点击 `[去调试]` $\rightarrow$ 跳转 `/call-chains?session_id=<id>`；点击 `[发起重放]` $\rightarrow$ 跳转 `/replay?session_id=<id>&auto_create=1` 自动唤起 `ReplayTaskCreatorModal`；点击 `[架构验证]` $\rightarrow$ 跳转 `/topology?session_id=<id>` 自动叠加六分类架构一致性报告。
- **在 `调用链分析` (`/call-chains`) 执行调用链因果检视、时序泳道联动与闭包重放调试 (`ADR-12`)**：
  - **默认可折叠调用树与内联迷你甘特瀑布 (`?view=tree`)**：默认按根调用分页呈现入口请求及其多级子孙 `EGRESS` / 跨进程缝合跳 `[P1 ➔ P2]`，内联渲染归一化甘特瀑布条、兄弟 `串行/并发/补偿` 徽章与协议+业务双态状态码；支持一键切换 `?view=flat` 查看严格按发起时刻升序排列的平铺表，或点击顶部 `EntityLifecycleFilterStrip` 实体胶囊筛选某业务单据（如 `order_id=ORD_9981`）的完整增删查改生命线；
  - **全链路时序泳道与四段解剖双栏联动 (`CallChainSequenceDrawer`)**：点击任意调用链的 `[📊 时序泳道]` 滑出宽屏抽屉，左栏通过纯原生 React SVG 渲染 UML 参与者泳道、三段阶段耗时柱与可开关的参数传递血缘弧线（如 `rsp.lock_id ➔ req.lock_id`），点击任意一跳箭头即在右栏零延迟联动刷新四段报文解剖并高亮关联字段；
  - **调用链闭包重放与前置状态依赖链回放 (`SinglePacketReplayDrawer`, `ADR-31`)**：
    - **触发条件**：当入口或已缝合入站记录 `direction === 'INGRESS'` 且 `is_replayable === true` 时，激活【调用链重放】按钮；
    - **下游闭包预览与前置实体防呆**：自动请求 `GET /api/rpc-records/:id/replay-closure`，透明列出本调用链绑定的专属 `ScopedEgressMocks` 清单；若检出当前请求消费了同批次前序调用链产出的业务实体主键（如直接重放 `CancelOrder` 依赖前序 `CreateOrder`），醒目提示前置依赖链并支持勾选 **`[☑ 按序连带回放前置依赖调用链]`**；
    - **同构 `arch_process_id` 匹配、四档仿真与轮询诊断**：优先按录制记录的 `arch_process_id`（兼容回退 `process_id`）匹配在线同构且就绪的 `READY` 目标进程（允许选择 `csg_strategy`，当 `CLIENT_INJECT` 时允许 `listen_port == 0`），提交 `POST /api/replay-tasks` 后轮询 `GET /api/replay-tasks/:id` 直至终态再拉取 `GET /api/replay-tasks/:id/items?record_id=`，原地渲染双层 Diff、`FailedLayer` 与 `MockTrace` 并将故障跳点叠加回传至时序泳道图。
  - **防劣化重放工作台与报告契约 (`ReplayWorkbenchPage` / `ReplayTaskCreatorModal` / `ReplayReportDrawer`, `ADR-31`)**：
    - `ReplayTaskCreatorModal` 强制解耦**「1. 选定源录制进程 (`source_process_id`) -> 2. 自动按 `arch_process_id` 筛选并选择可用目标运行进程 (`target_process_id`)」**（排除未就绪/不兼容实例）；对 `WAITING_PROC` / `NEED_RECONNECT` / `DISARMED` 显示探针就绪告警并提供前往 `/agents` / `/discovery` 引导（`GoldenSuiteExecuteModal` 同步对齐告警与 `--color-*` 语义 Token）；
    - `/replay` 解析并预填 `?session_id=&auto_create=&agent_id=&arch_process_id=&strategy=&target_process_id=` 参数，挂载 SSE (`replay.item_done`/`replay.completed`) 与有界自动刷新；`ReplayTaskTable`、`ReplayReportDrawer`、`HeaderAssertionCard` 与 `MockHitMissTimeline` 全面绑定后端派生的 5 态计数、`failed_layer`、`header_diff_passed`、`sno`、`actual_status_code`/`baseline_status_code` 及结构化 `mock_trace`。

### 4.6 调用链分析调用树、时序泳道、数据血缘与闭包重放 TypeScript DTO 契约（`ADR-12` / `ADR-31`，零 `any`）

```typescript
// frontend/src/types/recording.ts

export type CallLinkConfidence = 'DOTR_EXACT' | 'FINGERPRINT_INFERRED' | 'TEMPORAL_INFERRED' | 'ROOT';
export type SiblingRelationKind = 'ROOT' | 'SEQUENTIAL' | 'PARALLEL' | 'COMPENSATION';

/** 水合增强后的单条往返记录摘要（平铺列表与调用树节点共用基座） */
export interface RpcRecordSummary {
  id: string;
  session_id: string;
  seq_no: number;                 // 请求到达瞬间原子分配的发起序号 (#1, #2, ...)
  process_id: string;
  arch_process_id?: string;       // 所属标准架构进程蓝图 ID（供单包重放跨环境同构目标匹配）
  process_name?: string;
  arch_process_name?: string;
  peer_proc_name?: string;        // 来自同连接 MNG.acProcName 的对端自报进程名
  conn_key: string;
  conn_index: number;             // 批次内紧凑连接短编号 (展示为 Conn#1 · SNO)
  direction: 'INGRESS' | 'EGRESS';
  exchange_type: 'UNARY' | 'STREAM_RSP' | 'ONEWAY' | 'REQ_ONLY' | 'RSP_ORPHAN' | 'MNG';
  src_addr: string;
  dst_addr: string;
  req_captured_at_ns: string;     // 64位纳秒时间戳统一使用十进制字符串防精度丢失
  rsp_captured_at_ns?: string;
  sno: string;
  service_name: string;
  operation: string;
  latency_us?: number;
  status_code: string;
  biz_error: boolean;             // 协议头 status_code==0 但业务载荷返回非零错误码
  biz_status_summary?: string;    // 如 "code=4009"
  trace_id: string;
  span_id: string;
  father_span_id: string;
  src_module_id?: string;
  src_module_name?: string;
  dst_module_id?: string;
  dst_module_name?: string;
  decode_status: string;
  is_truncated: boolean;
  is_replayable: boolean;
  created_at: string;
}

/** 调用树递归节点（支持多进程 EGRESS ⇔ INGRESS 跨跳缝合与内联瀑布百分比） */
export interface CallChainNodeDTO {
  record: RpcRecordSummary;
  stitched_ingress_record?: RpcRecordSummary; // 多进程协同录制下缝合的下游对端 INGRESS 记录
  net_hop_us?: number;                            // 跨进程缝合估算的单跳网络开销
  depth: number;                                  // 0..16
  link_confidence: CallLinkConfidence;
  sibling_relation: SiblingRelationKind;
  waterfall_offset_pct: number;                   // 相对根调用起点的百分比偏移 [0, 100]
  waterfall_width_pct: number;                    // 相对根调用总耗时的百分比宽度 [0.5, 100]
  self_exec_us?: number;                          // 扣除子调用并集耗时后的自身净耗时
  is_critical_path: boolean;
  matched_filter: boolean;                        // 搜索命中深层子节点时标记高亮
  children: CallChainNodeDTO[];
}

/** 跨调用链业务实体生命周期摘要项（如 order_id="ORD_9981"） */
export interface EntityLifecycleChainDTO {
  entity_key: string;             // 如 "order_id:ORD_9981"
  field_name: string;             // "order_id"
  entity_value: string;           // "ORD_9981"
  producer_root_record_id?: string;
  steps: Array<{
    root_record_id: string;
    seq_no: number;
    operation: string;
    role: 'PRODUCER' | 'CONSUMER';
  }>;
}

/** GET /api/recording-sessions/:id/call-chains 单页根调用组 */
export interface CallChainGroupDTO {
  root_record_id: string;
  trace_id: string;
  total_node_count: number;
  truncated_children_count: number; // 超出 max_children=200 上限被折叠的尾部节点数
  total_duration_us: number;
  has_protocol_error: boolean;
  has_biz_error: boolean;
  has_compensation: boolean;
  entity_tags: string[];            // 关联的业务实体键值标签
  root: CallChainNodeDTO;
}

/** 单条调用链内参数数据流传递血缘有向边 */
export interface ParameterLineageEdgeDTO {
  from_record_id: string;
  from_side: 'REQ' | 'RSP';
  from_field_path: string;          // 如 "rsp.lock_id"
  to_record_id: string;
  to_side: 'REQ' | 'RSP';
  to_field_path: string;            // 如 "req.lock_id"
  sample_value: string;             // 截断脱敏展示摘要 (<= 64 字符)
}

/** 交互式 UML 全链路时序泳道与可选重放叠加 DTO */
export interface SequenceParticipantDTO {
  participant_key: string;          // 如 "ext:api-gateway" | "proc:12" | "svc:demo.inventory.InventoryService"
  title: string;                    // 泳道主标题 (模块名或服务名)
  subtitle: string;                 // 进程名 / IP:Port
  kind: 'EXTERNAL_CALLER' | 'MONITORED_PROCESS' | 'EXTERNAL_DOWNSTREAM';
}

export interface SequenceStepDTO {
  step_index: number;
  record: RpcRecordSummary;
  stitched_ingress_record?: RpcRecordSummary;
  from_participant: string;
  to_participant: string;
  sibling_relation: SiblingRelationKind;
  offset_us: number;
  duration_us: number;
  stage_timing?: {
    network_and_framing_us?: number;
    queue_wait_us?: number;
    server_exec_us?: number;
  };
  replay_overlay?: {                // 传入 replay_task_id 时叠加的实际回放裁决
    status: 'PASS' | 'FAILED' | 'MOCK_MISS' | 'SCOPED_HIT' | 'GLOBAL_FALLBACK_HIT' | 'TIMEOUT' | 'ERROR';
    diff_count?: number;
    summary?: string;
  };
}

export interface CallChainSequenceDTO {
  root_record_id: string;
  trace_id: string;
  total_duration_us: number;
  participants: SequenceParticipantDTO[];
  steps: SequenceStepDTO[];
  parameter_lineages: ParameterLineageEdgeDTO[];
  entity_chains: EntityLifecycleChainDTO[];
}

/** GET /api/rpc-records/:id/replay-closure 调用链闭包重放预览与前置依赖诊断 */
export interface ReplayClosurePreviewDTO {
  ingress_record: RpcRecordSummary;
  scoped_egress_mocks: Array<{
    record_id: string;
    seq_no: number;
    service_name: string;
    operation: string;
    exchange_type: string;
    status_code: string;
    link_confidence: CallLinkConfidence;
    usable_as_mock: boolean;
    warning?: string;               // 如录制期为 REQ_ONLY 无应答时提示重放可能触发超时
  }>;
  prerequisite_chain: Array<{
    record_id: string;
    seq_no: number;
    service_name: string;
    operation: string;
    shared_entity_key: string;      // 如 "order_id=ORD_9981"
    role: 'PRODUCER' | 'STATE_MUTATOR';
  }>;
  recommended_record_ids: string[]; // 包含前置依赖 + 当前入口记录的发起序列表
}
```

### 4.7 面向业务开发者的报文调用与结果透视抽屉架构设计 (F-15.2 / M18)

#### 4.7.1 设计目标与信息架构分层
将原本偏向 Wireshark/网络协议抓包的四段二进制界面彻底重构为**以业务工程师日常排查为核心的高质感视窗**：
1. **第一层：业务调用总览 Bar (`BusinessSummaryBar`)**
   - **标题与接口**：直接外显点分服务名与 RPC 方法大标题（如 `demo.inventory.InventoryService / GetItemStock`），支持一键复制完整全名；
   - **调用结果与状态**：成功时呈现醒目绿色 `🟢 成功 (Code: 0)`；发生业务错误或协议异常时呈现高亮红色/黄色胶囊（如 `🔴 业务异常 (Code: 5001 - ITEM_OUT_OF_STOCK)`），若存在 `biz_status_summary` 则外露业务提示信息；
   - **耗时与流向**：展示往返耗时（如 `3.30 ms` / `3303 μs`）、架构链路（`MOD_1 ➔ MOD_3`）、交换模式（`UNARY` / `STREAM`）与流向（`INGRESS` / `EGRESS`）；
   - **TraceID 快速复制与联动**：外显 DOTR TraceID，附带一键复制与“一键过滤本 Trace”动作。
2. **第二层：业务请求与响应孪生对比视窗 (`BusinessPayloadCompareView`)**
   - **左右双栏并排 (Split View)**：
     - **左栏（业务请求入参 Request）**：展示请求 Schema 名（如 `ItemStockRequest` v1）与格式化 JSON；
     - **右栏（业务返回结果 Response）**：展示响应状态码、状态提示与返回数据 JSON；
     - **自适应降级**：若为 `ONEWAY`（单向通知）或 `REQ_ONLY`（未收到应答/超时），右栏展示清晰的状态占位与排查提示；若为 `RSP_ORPHAN`（孤立应答），左栏展示无头应答说明；
   - **高质感工具栏**：提供 **[复制 JSON]**、**[折叠/展开]**、以及 **[按 生效 .pb 重新解码]** 快捷按钮。
3. **第三层：微秒级阶段耗时瀑布分解 (`RpcLatencyWaterfallBar`)**
   - 提取会话头与扩展头中的耗时指标，按微秒计算总耗时与各阶段占比并渲染直观的彩色横向进度条：
     - 客户端网络传输耗时 (`clientToServerUs`)
     - 队列排队等待耗时 (`queueWaitUs`)
     - 服务端业务执行耗时 (`serverProcessUs` / `serverExecUs`)
   - 附带业务诊断文案（如：“耗时主要集中在服务端业务处理（91%），网关与传输无延迟”）。
4. **第四层：底层协议与十六进制专家排错手风琴折叠区 (`AdvancedProtocolAccordion`)**
   - 默认折叠收起，仅在卡片头部显示摘要标签（`24B 公共头 · 会话头 V05 · 1 个扩展头 · Raw Hex 205B`）；
   - 当点击展开或当载荷出现 `NO_SCHEMA_RAW_HEX` / `DECODE_ERR_RAW_HEX` 时自动展开；
   - 内部完整容纳原有的 ① CommHead 24B 位图色块、② SessionHead 二进制字段偏移表、③ ExtendHead 原始段以及 ④ 16B 对齐 Raw Hex 与 ASCII 对照视窗，保持底层排错能力 100% 完整。

```typescript
// frontend/src/components/PacketAnatomyDrawer/types.ts
export type PacketInspectorViewMode = 'BUSINESS' | 'EXPERT';

export interface BusinessSummaryProps {
  data: PacketAnatomyDrawerDTO;
  onFilterTrace?: (traceId: string) => void;
  onRedecode?: (recordId: string) => Promise<void>;
  extraActions?: React.ReactNode;
}
```

### 4.8 多实现服务契约管理、拓扑双模表达与第八类一致性状态交互设计 (`F-02.1`, `F-04.4`, `F-05.1` / [`ADR-16`](../05-adr/16-multi-implementation-service-contract-adr.md))

#### 4.8.1 架构元素工作台 (`/architecture`) 多实现契约建模交互 (`F-02.1`)

为支撑 CROS 架构中「头文件库模块 `A` 仅定义 `.pb` 接口且不编译进单一进程，多个业务功能模块 `B/C/D` 在不同进程中各自实现同一 `ascServiceName`，调度模块 `X` 按运行时条件向各实现分发调用」的模式，同时对 `95%+` 单一实现（`EXCLUSIVE`）服务保持零额外配置负担，`/architecture` 工作台提供以下渐进式交互：

1. **模块表单「模块类型 (`module_kind`)」选择**：
   - 在新建/编辑功能模块弹窗中提供分段单选控件：
     - `业务功能模块 (BUSINESS)`（默认）：常规业务模块，可绑定所属标准架构进程（`arch_process_id`），可声明提供服务（`PROVIDE`）与消费依赖（`DEPEND`）；
     - `接口契约库 (CONTRACT_LIB，仅定义 .pb 契约，不绑定特定进程)`：选中后自动隐藏并置空「所属标准架构进程」选择器（后端约束 `chk_contract_modules_lib_no_proc` 强制 `arch_process_id IS NULL`）；左侧架构树中该模块渲染专属 `«interface»` 徽标。
2. **库模块详情「定义的接口」页签 (`ModuleContractDetailPane.tsx`)**：
   - 当左侧架构树选中 `module_kind === 'CONTRACT_LIB'` 的模块时，右侧详情面板不展示常规的「提供服务 / 消费依赖」双表，而是呈现专属的 **「定义的接口 (Service Contracts)」** 页签：
     - **契约登记与存量独占升级**：点击 `[+ 登记多实现服务契约]`，从全局生效 `.pb` 服务池中选择 `service_name`，填写实现标识语义说明 `impl_key_label`（如 `"业务类型 biz_type"`、`"渠道编码 channel"`）与备注；若某服务此前已按独占模式（`EXCLUSIVE`）登记在某业务模块名下，提供 `[⚡ 从独占服务升级为多实现契约]` 向导（调用 `POST /api/arch/service-contracts/convert`，在单个数据库事务内创建契约、将原独占行原地转为首个实现并保留历史 `service_id` 关联，可选将既有消费依赖切换为 `DISPATCH`）；
     - **实现矩阵 (Implementation Matrix)**：在契约展开行或详情抽屉中以表格展示全部已登记实现：`[实现标识 impl_key | 实现模块 (跳模块详情) | 所属标准进程 (跳物理进程树) | 负责人 | 最近验证状态]`；
     - **分发调用方列表 (Dispatch Consumers)**：列出所有声明了 `contract_id`（`DISPATCH` 分发依赖）的上游消费模块及一键跳转链接。
3. **`PROVIDE` 表单自动切换「实现契约」并要求必填 `impl_key`**：
   - 在普通 `BUSINESS` 模块点击 `[+ 登记提供服务]` 时：
     - 若所选 `service_name` 未在任何 `CONTRACT_LIB` 登记为多实现契约 $\rightarrow$ 维持原有「独占服务 (`EXCLUSIVE`)」极简表单（无需填写 `impl_key`）；
     - 若所选 `service_name` 已在某 `CONTRACT_LIB` 模块 `A` 登记为多实现契约 $\rightarrow$ 表单顶部自动切换为提示横幅 **`「实现多实现契约（定义于：<库模块 A 名称>）」`**，并动态展开必填输入框 **`实现分支标识 (impl_key)`**（Placeholder 显示该契约的 `impl_key_label`，校验正则 `^[A-Za-z0-9._-]{1,64}$`）；默认推荐按 `ADR-34` 短名公式 `${shortServiceName}-${implKey}` 生成运行期发布名（支持勾选是否含 package 前缀与 `63B` UTF-8 字节实时计数校验）；若检测到目标模块所属 `arch_process_id` 已被同契约的另一实现模块占用（违反假设 `A-09`），立即内联阻断并提示冲突进程与模块。
4. **依赖（`DEPEND`）表单区分「依赖接口（分发）/ 依赖具体实现」**：
   - 在 `BUSINESS` 模块点击 `[+ 登记消费依赖]` 选择内部多实现契约服务时，提供单选模式切换：
     - **`⚡ 依赖接口（运行时分发到全部实现 DISPATCH）`**（默认推荐）：提交 `contract_id`（`service_id = null`），表示该调用方作为调度/分发中心，在静态拓扑与一致性验证中自动展开到该契约名下的全部实现模块；
     - **`🎯 依赖具体实现`**：展开二级下拉框选择具体某一个实现分支 `[impl_key] 实现模块名 (所属标准进程)`，提交对应的 `service_id`（`contract_id = null`）；若实测调用调用了该契约的其他未声明实现分支，一致性引擎将精准判定为 `VIOLATION`。

#### 4.8.2 架构拓扑画布 (`/topology`) 多实现契约表达与第八类一致性状态交互 (`F-04.4`, `F-05.1`)

1. **拓扑画布 `«interface»` 库卡与物理视图去库化 (`ModuleNode.tsx`)**：
   - **逻辑视图 (`LOGICAL`)**：`CONTRACT_LIB` 模块渲染为虚线边框卡片（`border: 1.5px dashed var(--color-border-strong)`），标题栏冠以 `«interface»` 徽标，副标题显示 `N 契约 · M 实现`；
   - **物理视图 (`PHYSICAL`)**：由于物理视图以标准架构进程（`ArchProcess`）为一级容器，且 `CONTRACT_LIB` 不对应任何运行期进程，后端与画布在物理视图下**完全隐藏 `CONTRACT_LIB` 节点**（绝不归入 `undeployed_container` 未绑定容器，消除“接口库永远显示为未部署异常”的视觉噪音）；各业务实现模块卡片的 `implements` 徽标直接展示其所实现的契约与 `[impl_key]`。
2. **`REALIZATION` 图层开关与算法豁免 (`ArchCanvasToolbar.tsx`、`RollupEdge.tsx`、`metrics.ts`)**：
   - **视觉样式**：每个实现模块 `B` 指向接口契约库模块 `A` 的关系边标记为 `Kind = 'REALIZATION'`，采用 UML 标准浅灰虚线 + 空心三角箭头（`B ⇢ A`）；
   - **独立图层开关**：逻辑视图工具栏新增 **`[◁⋯ 实现关系]`** 显隐开关（同步 URL 参数 `topo_realization=1|0`，默认开启；物理视图自动隐藏该开关）；
   - **图算法严格豁免**：`REALIZATION` 边仅表达静态编译期实现关系，**不参与** Tarjan 强连通分量（SCC）循环依赖检测（`metrics.ts`）、**不参与**调用边聚合（`rollup.ts`）、**不叠加**运行时调用一致性状态染色。
3. **契约调用显示模式 `topo_contract_mode=AGG|EXPAND`**：
   - **逻辑视图默认聚合 (`topo_contract_mode=AGG`)**：工具栏提供分段切换 **`契约调用: [聚合到接口 (AGG) | 展开到实现 (EXPAND)]`**（URL 参数 `topo_contract_mode`，逻辑视图默认 `AGG`）：
     - 在 `AGG` 模式下，分发调用方 `X` 对多实现契约 `A` 旗下各实现的调用收敛为一条指向接口库的汇总边 `X ➔ A`，边胶囊显示 `pkg.IfaceSvc ×3 实现`，边颜色取各实现分支的最差验证状态（点击边抽屉可查看 `B/C/D` 各分支独立状态明细）；
     - 在 `EXPAND` 模式下，直接绘制 `X ➔ B`、`X ➔ C`、`X ➔ D` 三条具体模块调用边，边标签携带实现标识 `pkg.IfaceSvc [b]`；此时 `X ➔ A` 边自动隐藏（**唯一例外**：当存在未能解析具体实现的 `IMPL_UNRESOLVED` 调用时，保留一条琥珀色虚线 `X ➔ A` 承载该告警，避免告警丢失）。
   - **物理视图恒展开 (`PHYSICAL`)**：物理视图下恒按 `EXPAND` 展开为真实的进程间调用边 `ProcX ➔ ProcB`、`ProcX ➔ ProcC`、`ProcX ➔ ProcD`。
4. **一致性图例第八类 `IMPL_UNRESOLVED`（琥珀色虚线，复用 `--color-warning`）及「实现待定」虚拟节点**：
   - **状态定义与优先级**：当实测 `EGRESS` 调用的 `service_name` 命中已登记的多实现契约（`dst_contract_id != null`），但对端 `dst_addr (IP:Port)` 无法匹配任何已登记实现模块所属进程（`dst_module_id == null`）时，归入第八类状态 **`IMPL_UNRESOLVED`（多实现契约已匹配但目的实现进程未定位）**，彻底避免误判为 `EXTERNAL_UNDECLARED` 或污染具体实现边的 `UNCOVERED` 分母；
   - **最差状态收敛全序（8 级）**：
     $$\text{VIOLATION} \succ \text{EXTERNAL\_UNDECLARED} \succ \text{IMPL\_UNRESOLVED} \succ \text{UNATTRIBUTED} \succ \text{UNDEPLOYED} \succ \text{UNCOVERED} \succ \text{EXTERNAL\_VERIFIED} \succ \text{VERIFIED}$$
   - **视觉编码与「实现待定」虚拟节点**：
     - 边样式采用**琥珀色长虚线**，直接复用现有语义颜色 Token **`var(--color-warning)`**（`strokeDasharray: '8 4'`，严禁新增自定义颜色 Token）；顶部 `ArchSummaryBar` 图例新增第 8 项 **`🟡 实现待定 (IMPL_UNRESOLVED)`**，并纳入「仅看异常 (`ABNORMAL`)」过滤集；
     - 在**逻辑视图**下，该状态直接渲染在 `X ➔ A (接口库)` 契约边上；
     - 在**物理视图**下（因接口库 `A` 不存在），`overlay.ts` 自动按 `(src_process_id, dst_contract_id)` 动态合成虚拟终点节点 **`[实现待定: <service_name>]`**（节点 ID 形如 `virtual_impl_unresolved_<contract_id>`，复用 `ExternalNode.tsx` 琥珀色虚线告警样式），并将琥珀色虚线边挂载于 `ProcX ➔ [实现待定: <service_name>]`；点击该边或虚拟节点，右侧抽屉直接列出未匹配的对端 `dst_addr` 样本与修复指引（`“请为该环境的对端进程配置 advertise_ip 或挂载对应标准架构进程”`）。

#### 4.8.3 治理大盘 (`/dashboard`) 契约实现覆盖率指标 (`F-24` / [`ADR-16`](../05-adr/16-multi-implementation-service-contract-adr.md))

在 `/dashboard` 治理全景大盘（`DashboardWorkbenchPage.tsx`）的契约认领与架构覆盖卡片中，新增**多实现契约实现覆盖率 (`contract_impl_coverage`)** 统计维度：
- **契约认领判定**：已在 `contract_service_contracts` 登记为多实现契约的 `service_name` 视为已被架构认领（不再计入孤儿 Proto 服务）；
- **实现覆盖率展示**：展示 `已落地进程绑定的多实现契约数 / 多实现契约总数` 以及累计注册的 `实现分支总数 (impl_count)`；若存在已登记契约但尚无任何绑定进程的实现模块（`deployed_impl_count == 0`），提供一键深链跳转 `/architecture?tree=logical&module_id=<definer_module_id>` 引导架构师补齐实现模块登记。

#### 4.8.4 多实现服务契约与拓扑扩展 TypeScript DTO 契约（零 `any`）

```typescript
// frontend/src/types/arch.ts & frontend/src/types/topology_graph.ts

export type ModuleKind = 'BUSINESS' | 'CONTRACT_LIB';
export type ContractProvideMode = 'MULTI_IMPL';
export type DependencyTargetMode = 'EXCLUSIVE_OR_SPECIFIC_IMPL' | 'CONTRACT_DISPATCH' | 'EXTERNAL';
export type TopoContractMode = 'AGG' | 'EXPAND';

export type VerificationStatus =
  | 'VERIFIED'
  | 'EXTERNAL_VERIFIED'
  | 'UNCOVERED'
  | 'UNDEPLOYED'
  | 'UNATTRIBUTED'
  | 'IMPL_UNRESOLVED'      // [M20 新增第八类] 契约已匹配但目的实现进程未定位 (琥珀色虚线 var(--color-warning))
  | 'EXTERNAL_UNDECLARED'
  | 'VIOLATION';

export type GraphEdgeKind =
  | 'INTRA_PROCESS'
  | 'CROSS_PROCESS'
  | 'UNDEPLOYED'
  | 'EXTERNAL'
  | 'REALIZATION'          // [M20 新增] 实现模块 ⇢ 接口契约库模块 (UML 空心三角虚线，不参与环路检测与调用聚合)
  | 'VIOLATION'
  | 'UNATTRIBUTED'
  | 'IMPL_UNRESOLVED';

export interface ServiceContractImplementationItemDTO {
  service_id: string;
  contract_id: string;
  impl_key: string;                 // 如 "b", "channel_wechat"
  module_id: string;
  module_code: string;
  module_name: string;
  arch_process_id?: string | null;
  arch_process_code?: string;
  arch_process_name?: string;
  owner?: string;
  latest_verify_status?: VerificationStatus;
}

export interface ServiceContractDispatchConsumerDTO {
  dependency_id: string;
  consumer_module_id: string;
  consumer_module_code: string;
  consumer_module_name: string;
  arch_process_id?: string | null;
  arch_process_name?: string;
}

export interface ServiceContractDTO {
  id: string;
  service_name: string;             // "{package}.{serviceName}"
  definer_module_id: string;        // 指向 module_kind === 'CONTRACT_LIB' 的模块
  definer_module_code?: string;
  definer_module_name?: string;
  provide_mode: ContractProvideMode;
  impl_key_label: string;           // 如 "业务类型 biz_type"
  description: string;
  impl_count: number;
  deployed_impl_count: number;
  dispatch_consumer_count: number;
  implementations?: ServiceContractImplementationItemDTO[];
  dispatch_consumers?: ServiceContractDispatchConsumerDTO[];
  created_at: string;
  updated_at: string;
}
```

### 4.9 架构拓扑「单层平铺逐级下钻」交互、四组工具栏与智能连线 UX 设计 (`F-04.1`~`F-04.3`, [`ADR-17` (v1.1.0)](../05-adr/17-topology-single-layer-drilldown-and-layout-ux-adr.md) / `M21`)

#### 4.9.1 单层平铺逐级下钻流程、节点悬浮动作条与面包屑导航栏 (`TopologyBreadcrumbBar`)
1. **画布信息层级纯化与统一容器下钻动作**：
   - 全局初始态 (`focusScope = 'GLOBAL'`) 仅渲染顶层节点卡片（子系统或物理进程组 + 外部域）；
   - 双击任意容器卡片、点击其右上角主动作 `[进入 ▸]`、点击选中容器浮动动作条（`arch-node-action-bar`）的 **`[进入容器 ▸]`** 或对选中容器按 **`Enter` 键**，统一直接下钻进入该容器作用域（`focusNodeId = container.id`）：**画布不渲染聚焦根自身的外层虚线包裹框**，内部仅平铺该容器的**直接子节点**（`relativeDepth === 1`）与左/右跨界外部传送门卡；同时移除 `ArchCanvas.tsx` 浮动动作条中旧版的 `展开一层` / `展开全部` / `收起容器` 按钮；
   - 按 `Esc` / `Backspace`（无选中且不在输入框聚焦时）或双击画布空白处，直接返回上一级聚焦域。
2. **顶栏面包屑导航条 (`.code-arch-breadcrumb`)**：
   - **左端控制**：`[← 返回上一级]`（在 `GLOBAL` 态下禁用置灰） + 层次链接链 `🌐 全系统全景 (L0)` `>` `💳 支付与结算子系统 (L1 · 子系统)` `>` `📦 支付通道与接口契约组 (L2 · 功能组)`（支持点击任一上级胶囊直接回跳）；
   - **右端统计与回全局**：当前层实时概要胶囊（例如 `3 个直属节点 · 1 个外部关联域 · 3 条契约调用`）+ `[🌐 返回全局]` 快捷重置。

#### 4.9.2 工具栏 4 组渐进式收敛与 Filter Chips (`ArchCanvasToolbar`)
废除原有的 `层级滑杆 (L0~Ln)`、`[全展]` 与 `[滚轮展开]`，顶部工具栏严格收敛为 **4 个高信噪比分组**，并在下方/右侧按需渲染激活项 Filter Chips：

| 组别 | 核心控件 | 交互与 URL 状态同步语义 |
| :---: | :--- | :--- |
| **① 视角与环境** | `[逻辑架构 \| 物理部署]` 分段切换；物理环境 `env_agent_id` 下拉；一致性录制批次 `session_id` 下拉 | 切换视角保留通用过滤项并重置 `focus` 至 `GLOBAL`；选择录制批次后下方滑入 `ArchSummaryBar` 八分类摘要条 |
| **② 搜索与异常快筛** | `🔍 搜索节点` 候选下拉（`<= 20` 项分组）；`[全部 \| 仅异常 \| 仅违规]` 分段控件 | 搜索支持模糊匹配名称/编码：选中后若目标不在当前聚焦层，**自动切换 `focus` 至其直接父容器**，并在新作用域 ELK 布局完成（`!isLayouting` 且目标节点已出现在 `flowNodes`）后执行 `fitView({ nodes: [{ id }], maxZoom: 1.15, duration: 360 })` 及居中高亮脉冲 `2s`；状态快筛在未选中录制批次时禁用 |
| **③ 筛选与图层 Popover** | `[⚙️ 筛选与图层 (N)]` 弹层按钮（显示激活条件计数徽章）+ 工具栏末端可单点关闭 Filter Chips | 弹层内部有序分组收纳：<br>• **契约视图（逻辑视图专属）**：契约调用 `[聚合到接口 AGG \| 展开到实现 EXPAND]` (`topo_contract_mode`)、`[☑ 显示实现关系边 REALIZATION]` (`topo_realization`)；<br>• **范围与降噪**：`[☑ 仅看我负责的]` (`topo_my`)、`[☑ 隐藏孤立节点]` (`topo_hide_isolated`)、`[☑ 高扇入 Hub 插头折叠]` (`topo_hub_fold`)、顶层容器多选 (`topo_subsystems`) 与 `1跳/2跳上下游邻域` 快捷控制 |
| **④ 布局与视图** | `[✨ 自动整理]`、`[🎯 居中]`、`[📑 视图书签]`、（`contract_admin`）`[🏛️ 发布基准]` | 点击 `[✨ 自动整理]` 清除临时非固定位移，保留所有显式 `📌` 固定节点后对当前单层重新执行 ELK 正交布局并执行 `fitView` |

#### 4.9.3 `1:1 border-box` 极简节点卡片、四向智能锚点与可读边详情抽屉
1. **五类节点卡片内信息密度治理（`1:1 border-box; overflow: hidden`，禁止内容撑破 ELK 尺寸）**：
   - `ContainerNode` (`260 × 96`)：首行 `[类型徽章] Code + 名称 (单行省略 + title Tooltip) + [📌] [进入 ▸]`；次行展示子节点数量、内部依赖/进程内调用计数与状态点；
   - `ModuleNode` (`240 × 88`)：首行 `[模块徽章] Code + 名称 (单行省略 + title Tooltip) + [📌]`（`CONTRACT_LIB` 带虚线框与 `«interface»` 角标）；次行精简展示供给/实现契约数量胶囊；
   - `ExternalContextNode` (`240 × 104`)：展示方向标 `⬅️ 上游调用方` / `➡️ 下游依赖方` / `↔️ 双向关联`、域名称、`跨边界边: N` 与 `[↗ 跳转至该域]` 主按钮；
   - `ExternalNode` 与 `UnregisteredInterfaceNode` (`216 × 72`)：统一 `box-sizing: border-box; width: 216px; height: 72px; overflow: hidden;`，覆盖外部系统、外部端点、未登记接口与 `IMPL_UNRESOLVED`（「实现待定」）虚拟卡。
2. **四向双向 `<Handle>` 与 `selectOptimalHandles` 路由策略**：
   - 上述五类节点四周均挂载支持双向连接（`source` + `target`）的固定方位锚点（成对 `src-top/tgt-top`... 或 `ConnectionMode.Loose` 下的 `top` / `right` / `bottom` / `left`）；
   - 当边未标记 `isDegraded` 且 `selectOptimalHandles(srcRect, tgtRect)` 返回默认水平正向 `right -> left` 时，沿用 ELK 计算出的正交入口出口与 `bendPoints`；
   - 当 `selectOptimalHandles(srcRect, tgtRect)` 判定为纵向直线（`bottom -> top` / `top -> bottom`，如上下排布的 `REALIZATION` 实现边）或反向水平（`left -> right`），或节点发生拖拽/固定位移（`isDegraded`）时，主动清空该边的 ELK `bendPoints` 并交由 `RollupEdge` 调用 `getSmoothStepPath` 正交绘制，并对汇聚同一锚点的多条边施加确定性偏移 $\text{offset} = (\text{idx} - (K - 1) / 2) \times 26\text{px}$，确保 `"1 契约"` 标签胶囊清晰可读、互不压盖。
3. **`EdgeDetailDrawer` 可读化升级**：
   - 通过 `nodeMap.get(edge.source)` 与 `nodeMap.get(edge.target)` 解析业务节点元数据，在抽屉头部渲染 **`[类型中文徽章] 节点中文名称 (Code)` ➔ `[类型中文徽章] 节点中文名称 (Code)`**，彻底隐藏原始 `mod_101` / `ext_ctx_sub_2` 内部 ID；并提供 `[🎯 进入源域]` / `[🎯 进入目标域]` 快捷穿透导航。

### 4.10 Proto 契约四大专注工作台、活体参考文档、只读 Git 源码与强类型 DTO 设计 (`ADR-18` / `ADR-19` / M22~M27)

1. **四大正交工作台拆解与零编辑铁律（取代原 `/schemas` 重型五合一页面）**：
   - 在双模 `WorkspaceUtilityHeader`（门户嵌入态）与 `StandaloneShell`（独立壳）继续统一托管全局 `NotificationBell` 的基础上，将原 `/schemas` 彻底拆解为职责纯粹的四座工作台：
     1. **📖 接口参考文档 (`ProtoDocsWorkbenchPage` at `/proto-docs`, `F-18`)**：**移除 `SchemaPoolSummaryBar` 与管理员上传/编辑入口**，仅保留紧凑头部 + `.code-tab-pills` 双胶囊切换（`全注释参考文档` `reference` / `契约认领与方法目录` `catalog-ops`，URL 同步 `docs_view`）；左侧按 `Package / Subsystem` 分组的轻量虚拟搜索树，右侧展示服务端完整文档与 Markdown 导出；点击任何符号行号链接（如 `order.proto#L42`）在当前页拉起 `ProtoReadOnlyCodeViewer` 抽屉高亮定位或跳链 `/proto-sources?file_id=...#L42`；
     2. **🗂️ 源码与 Git 仓 (`ProtoSourcesWorkbenchPage` at `/proto-sources`, `F-21` / `F-28` / `F-29`)**：**移除 `SchemaPoolSummaryBar`**，直接全屏承载 `GitSourcesWorkbenchPane`：左栏展示 `GitRepo` / `GitProtoBundle` (`1:N` Monorepo 多包) 与目录树，主区**仅提供全只读代码浏览 (`ProtoReadOnlyCodeViewer`)、只读双栏历史提交对比 (`ProtoCommitDiffView`) 与单文件最近静态合规报告 (`CheckViolation`) 侧栏**——**严禁任何 Web 编辑器、保存草稿按钮或编辑锁 UI**；
     3. **🚦 MR 门禁与规范 (`ProtoGovernanceWorkbenchPage` at `/proto-governance`, `F-29` / `F-30` / `F-31`)**：**移除 `SchemaPoolSummaryBar`**，采用 **4 枚 URL 同步一级主标签（`gov_tab=mr-gates | rules | vocab | report`）**，将原本藏于 960px 抽屉的「静态检查规则」「领域标准词库」「体检报告与 AST 重复簇」通过复用组件 `LintRuleAndVocabPanel` 解放至主工作区平铺操作，与 `MRGateWorkbenchPane`（`15/25/50/100` 标准分页、变更补丁摘要、`Override` 审批弹窗及违规代码行号抽屉定位）正交协同；
     4. **📦 描述集与依赖 (`ProtoSchemaWorkbenchPage` at `/schemas`, `F-03.5` / `F-26` / `F-32`)**：专职底层描述集治理，**保留 `SchemaPoolSummaryBar` 全局生效池摘要栏**（含 `[在线源码直编 (.proto)]` 与 `[上传描述集 (.pb)]` 按钮），主体简化为 **2 枚平级页签**：**描述集资产台账 (`?tab=assets`)** 与 **跨包依赖关系图 (`?tab=graph`)**，并在标签栏右侧放置前往 `/proto-docs` 与 `/proto-governance` 的轻量导流入口。
2. **轻量化 `<= 150KB gzip`（`<= 500KB` raw）增量构建红线与主题双模契约**：
   - 以 M21 交付基线（`__federation_expose_App` ~2.83MB / `elk.bundled` ~1.47MB）为准，严禁引入 `@monaco-editor/react` 或 `monaco-editor`（避免数 MB Web Worker 与静态包膨胀）；`M22~M26` 新增 JS 产物体积总增量严格控制在 **`<= 150KB gzip`（`<= 500KB` 未压缩）**，`ProtoReadOnlyCodeViewer` 与 `ProtoCommitDiffView` 必须采用**纯 React + 轻量线性分词高亮器**实现（`< 25KB` Gzip 前），关键字/类型/注释/行号高亮/增删 Diff 背景严格消费 `theme.css` `--color-*` 语义 Token，彻底禁止 `#fff`/`#000` 硬编码。
3. **前后端交互强类型 TypeScript DTO 契约（`frontend/src/types/`，严禁使用 `any`）**：

```typescript
// frontend/src/types/proto_lifecycle.ts (M22~M26 新增模块严格类型定义，uint64 均以 string 或 number 安全传输)

export type ProtoSourceType = 'UPLOAD_PB' | 'ONLINE_COMPILE' | 'GIT_SYNC' | 'GIT_MR_AUTO';
export type MRGateStatus = 'PENDING' | 'RUNNING' | 'PASSED' | 'FAILED' | 'OVERRIDDEN' | 'ERROR';
export type CheckSeverity = 'ERROR' | 'WARNING' | 'INFO';

export interface DocErrorCodeItem {
  code: string;
  http_or_cros_code?: string;
  description: string;
}

export interface DocEnumValueItem {
  name: string;
  number: number;
  description: string;
  deprecated: boolean;
  line: number;
}

export interface DocFieldMetaItem {
  name: string;
  json_name: string;
  tag_number: number;
  type_display: string;
  cardinality: 'OPTIONAL' | 'REQUIRED' | 'REPEATED';
  is_map: boolean;
  comments: string;
  deprecated: boolean;
  line: number;
  children?: DocFieldMetaItem[];
}

export interface ServiceContractLineageDTO {
  provide_mode: 'EXCLUSIVE' | 'MULTI_IMPL' | 'UNCLAIMED';
  definer_module_name?: string;
  implementations: Array<{
    module_id: string;
    module_code: string;
    module_name: string;
    impl_key?: string;
    arch_process_code?: string;
    service_name: string;
  }>;
}

export interface ProtoMethodDocDTO {
  operation_id?: string;
  service_name: string;
  operation: string;
  proto_file: string;
  start_line: number;
  summary: string;
  leading_comments: string;
  deprecated: boolean;
  deprecation_reason?: string;
  owner_tag?: string;
  error_codes: DocErrorCodeItem[];
  req_message_full_name: string;
  rsp_message_full_name: string;
  req_fields: DocFieldMetaItem[];
  rsp_fields: DocFieldMetaItem[];
  golden_sample?: {
    suite_id: string;
    suite_name: string;
    req_json: Record<string, unknown>;
    rsp_json: Record<string, unknown>;
  } | null;
  default_request_json?: Record<string, unknown>;
  default_response_json?: Record<string, unknown>;
  diff_ignore_paths: string[];
}

export interface ProtoServiceDocDetailDTO {
  schema_id: string;
  schema_name: string;
  schema_version: number;
  service_name: string;
  proto_file: string;
  start_line: number;
  file_id?: string;
  summary: string;
  deprecated: boolean;
  owner_tag?: string;
  lineage: ServiceContractLineageDTO;
  methods: ProtoMethodDocDTO[];
  enums: Array<{
    full_name: string;
    short_name: string;
    proto_file: string;
    start_line: number;
    summary: string;
    values: DocEnumValueItem[];
  }>;
}

export interface GitRepoDTO {
  id: string;
  name: string;
  provider: 'GITLAB' | 'GITHUB' | 'GITEA' | 'GENERIC';
  repo_url: string;
  web_base_url: string;
  default_branch: string;
  auth_type: 'NONE' | 'TOKEN' | 'BASIC' | 'SSH_KEY';
  has_credentials: boolean;      // 脱敏状态位，永不返回密文或明文
  credential_hint?: string;      // 如 "glpat-****"
  has_webhook_secret: boolean;
  last_synced_commit_sha: string;
  last_sync_status: 'NEVER' | 'RUNNING' | 'SUCCESS' | 'FAILED';
  last_sync_error?: string;
  last_sync_at?: string;
  bundles: GitProtoBundleDTO[];  // 1:N Compilation Bundles (Monorepo 支持；POST 支持内联默认 Bundle)
}

export interface DuplicateMemberDTO {
  message_full_name: string;
  proto_file: string;
  target_schema_name?: string;
  start_line: number;
  field_count: number;
}

export interface DuplicateGroupDTO {
  cluster_hash: string;
  similarity: number; // Jaccard >= 0.85
  suggestion: string;
  members: DuplicateMemberDTO[];
}

export interface GitProtoBundleDTO {
  id: string;
  git_repo_id: string;
  name: string;
  proto_root_dir: string;
  proto_include_dirs: string[];
  target_schema_name: string;
  target_category: 'BASE_LIB' | 'BUSINESS' | 'GATEWAY';
  subsystem_id?: string;
  auto_compile_on_merge: boolean;
  auto_activate_on_merge: boolean;
  merge_blocking_enabled: boolean;
  last_synced_commit_sha?: string;
}

export interface MRCheckRunDTO {
  id: string;
  git_repo_id: string;
  bundle_id?: string;
  bundle_name?: string;
  target_schema_name?: string;
  event_phase: 'MR_GATE' | 'MAIN_MERGE';
  mr_iid: number;
  mr_title: string;
  mr_url?: string;
  author_name: string;
  source_branch: string;
  target_branch: string;
  head_commit_sha: string;
  target_head_sha: string;
  remote_comment_id?: string;
  status: MRGateStatus;
  compile_passed: boolean;
  lint_passed: boolean;
  duplicate_passed: boolean;
  breaking_passed: boolean;
  compile_errors: Array<{ file: string; line: number; column: number; message: string }>;
  check_report_id?: string;
  breaking_report?: {
    breaking_rules: Array<{ rule: string; proto_file: string; symbol: string; message: string; service_name?: string }>;
    affected_dependents: Array<{ module_id: string; module_code: string; module_name: string; arch_process_code: string; owner_name: string }>;
  };
  duplicate_findings: DuplicateGroupDTO[];
  changed_files: Array<{ path: string; old_path?: string; change_type: 'ADDED' | 'MODIFIED' | 'DELETED' | 'RENAMED' }>;
  can_override: boolean; // 仅当 status === 'FAILED' 且 compile_passed === true 时为 true
  overridden_by_name?: string;
  override_reason?: string;
  overridden_at?: string;
  compiled_schema_id?: string;
  finished_at?: string;
  created_at: string;
}

export interface NotificationItemDTO {
  id: string;
  event_type: string;
  severity: 'CRITICAL' | 'WARNING' | 'INFO';
  title: string;
  body_markdown: string;
  link_url: string;
  resource_type: string;
  resource_id: string;
  is_read: boolean;
  external_channel: 'WEB_ONLY' | 'CODE_NOTIFIER' | 'SMTP';
  email_status: 'SKIPPED' | 'PENDING' | 'SENT' | 'FAILED';
  email_error?: string;
  created_at: string;
}

export interface StaticComplianceDTO {
  compliance_rate_pct: number | null;
  evaluated_repo_count: number;
  open_error_violations: number;
  open_warning_violations: number;
  duplicate_message_groups: number;
  mr_gates_30d: number;
  mr_gate_pass_rate_30d: number;
}
```

### 4.11 CSG 现网拓扑透视、一键蓝图导入与三模仿真策略控制台设计 (`ADR-21` / M28)

1. **`Agent与进程` 工作台 (`/agents`) 新增「CSG 现网发现与架构对账」面板与蓝图导入抽屉 (`CSGBlueprintImportDrawer`)**：
   - 在右栏顶部新增 **`[🧭 探测 CSG 现网拓扑]`** 按钮，调用 `GET /api/agents/:id/csg/topology` 展示：
     - **多租户端点与端口池概览条**：按 `csg_addr`（`host:31800+userId`）显示 `DiscoveryMode`（`CROSTCP_RPCMON` / `CROSMESH_RPCMON` / `PROC_ONLY`）、本机 IP 端口池水位（如 `81 / 1200`）与「本机实例数 vs 已隔离跨板 LDC 数」；
     - **三态对账双视图标签（`[发布服务 PROVIDE]` / `[订阅依赖 DEPEND]`）**：高亮 `MATCHED`（绿色）、`UNDECLARED_IN_SSOT`（amber 虚标提示未建模）与 `MISSING_IN_LIVE`（弱化灰标），支持按本机/跨板 LDC 开关切换；
     - **管理员一键导入抽屉 (`CSGBlueprintImportDrawer`, 680px 右侧抽屉，仅 `contract_admin` 可见)**：复选未登记的本机进程（含 `listen_port=0` 纯客户端与 `dophi_mesh://` 标识）、64B 发布服务名（提供 `.pb` 别名下拉推荐 `proto_service_name`）与订阅依赖边，提交 `POST /api/agents/:id/csg/import-blueprint` 完成增量导入并刷新 `/agents` 与 `/architecture`。
2. **`防劣化回归` (`/replay`) 与 `黄金用例库` (`/golden-suites`) 新增「CSG 仿真策略四档选择器」**：
   - 创建重放抽屉及黄金套件执行弹窗中增加 **`CSG 仿真策略 (csg_strategy)`** 分段控件：
     - `PASSTHROUGH`（默认 · 直连静态端口 + `EgressProxy` 数据面 Mock）；
     - `CLIENT_INJECT`（模式一 · `Sub` 动态寻址注入，免重启、无静态端口依赖）；
     - `PUB_STUB`（模式二 · 缺席下游桩注册，前置在线冲突提示 `409 CSG_SERVICE_ALREADY_PUBLISHED`）；
     - `MOCK_SERVER`（模式三 · 控制面/数据面全隔离沙箱，可在重放结果详情中查看 `CSGSandboxReport` 被测进程沙箱期发布的 `Servers` 与订阅的 `Clients` 轨迹）；
   - 所有组件 100% 遵循 `theme.css` `--color-*` 语义 Token、禁止内联固定色值与 `any` 类型。
3. **传输驱动能力透视与 `dophi_mesh` 解剖徽标 (`ADR-22 v2.0` & `ADR-23 v1.1` / M29)**：
   - `/agents` 右栏头部读取 `HandshakeResp.transport_drivers`（`TransportDriverCapabilityDTO[]`）展示当前宿主机传输驱动就绪胶囊（`builtin-tcp`、`builtin-drt-uprobe` 及不可用原因提示）；
   - `/call-chains` 列表与报文解剖抽屉依据 `transport_proto === 4` 渲染 `MESH (dophi_mesh)` 语义徽标，`/replay` 报告抽屉在 `MOCK_SERVER` 模式下展示 `mesh_rewrites` 改写计数且不误标 `422` 失败。

```typescript
export interface TransportDriverCapabilityDTO {
  name: 'builtin-tcp' | 'builtin-drt-uprobe' | string;
  version: string;
  transports: string[];
  transport_code: number; // 1 = TCP, 4 = MESH
  capabilities: number;   // bitmask: 1=Discover | 2=Capture | 4=Inject | 8=Stub
  available: boolean;
  detail?: string;
}

export type CSGReplayStrategy = 'PASSTHROUGH' | 'CLIENT_INJECT' | 'PUB_STUB' | 'MOCK_SERVER';
export type CSGReconcileState = 'MATCHED' | 'UNDECLARED_IN_SSOT' | 'MISSING_IN_LIVE';

export interface CSGPortUsageDTO {
  ip_addr: string;
  port_used: number;
  port_total: number;
  is_local_ip: boolean;
}

export interface CSGServiceReconcileItemDTO {
  service_name: string;
  proc_name: string;
  pid: number;
  server_addr: string;
  instance_addr?: string;
  transport?: 'tcp' | 'mesh' | 'unknown';
  port?: number;
  csg_addr?: string;
  user_id?: number;
  is_remote_ldc: boolean;
  reconcile_state: CSGReconcileState;
  ssot_module_id?: number;
  suggested_proto_service?: string;
}

export interface CSGSubscriptionReconcileItemDTO {
  proc_name: string;
  pid: number;
  client_addr: string;
  service_name: string;
  is_remote_ldc: boolean;
  reconcile_state: CSGReconcileState;
  provider_procs?: string[];
}

export interface CSGTopologyReconcileDTO {
  csg_addr: string;
  user_id: number;
  discovery_mode: 'CROSTCP_RPCMON' | 'CROSMESH_RPCMON' | 'PROC_ONLY';
  timestamp: number;
  server_num: number;
  client_num: number;
  local_server_count: number;
  remote_ldc_server_count: number;
  ports: CSGPortUsageDTO[];
  servers: CSGServiceReconcileItemDTO[];
  clients: CSGSubscriptionReconcileItemDTO[];
}

export interface CSGSandboxReportDTO {
  captured_at: string;
  servers: Array<{ proc_name: string; pid: number; server_name: string; server_addr: string }>;
  clients: Array<{ proc_name: string; pid: number; client_addr: string; server_name: string }>;
  pub_swallowed_count: number;
  mesh_only_sub_count: number;
}
```

### 4.12 现网发现工作台 (`/discovery`)、架构收件箱与五态雷达控制台设计 (`ADR-24` / M30a~M32)

1. **`现网发现` 一级工作台 (`/discovery`, `DiscoveryWorkbenchPage`, M30a~M31)**：
   - **顶部环境与动作栏 (`DiscoveryTopBar`)**：受 `ScopeReadGuard` 过滤的 Agent 下拉框（`PRIVATE` 显示“私有 · 仅本人可见”徽章）+ 单行候选 `csg_addr` 选择器 + `[刷新]`（3s 防抖限流）+ `[保存快照]` + `[快照对比]` + `[进程树表 | 实时依赖图]` 视图切换；Agent 离线时自动显示最近快照并提示“离线 · 采集于 HH:mm”；仅在 `PROC_ONLY` 降级或失败时呈现诊断告警。
   - **模式 A · 进程主轴分组树表 (`DiscoveryProcessTreeTable`)**：
     - 一级行（物理进程）：`[勾选框] | 进程名 (多实例徽章 "2 PIDs · 12345, 12398") | 观测角色 (SERVER / CLIENT_ONLY / DUAL) | 纳管状态 (未纳管 / 已纳管·未布防 / 已布防·就绪态) | 身份匹配 (已匹配 / 歧义待选 / 低置信) | 提供服务数 | 传输制式 (TCP / MESH / MIXED) | 订阅下游数 | 行内操作 ([直录] / [仿真])`；纯客户端进程（`0` 服务）作为一等公民入树；
     - 二级子行：64B `ServiceName`、监听端点、`Proto` 撮合徽章（已匹配 / 建议待确认 / 裸奔）、逻辑认领状态、多宿主标记与订阅方数；
     - 本机进程（可纳管/可直录）与跨板 LDC 远端节点（只读参考）页签切换；搜索服务名/进程名自动高亮并展开命中父行。
   - **模式 B · 零抓包实时依赖图 (`DiscoveryLiveDepGraph`)**：直接用 `rpcmon` 的 `Servers + Clients` 构建 `订阅进程 ➔ 服务名 ➔ 发布进程` 关系图，支持单击节点 1-Hop Ego 聚焦。
   - **快照与 Diff 抽屉 (`DiscoverySnapshotDiffDrawer`)** & **批处理动作条 (`DiscoveryBatchActionBar`)**：支持置顶（上限 `20`）、时间轴/跨环境双模 Diff；勾选本机进程后底部滑出 `[纳管到物理蓝图]`（M30b，缺省 `PGRP_CSG_AUTO`，遇 `AMBIGUOUS`/`LOW_CONFIDENCE` 弹 `IdentityDisambiguationModal`）、`[一键立即录制]`（M31）与 `[编排仿真任务]`（M31）。
2. **关联工作台增量演进**：
   - **`/agents`（M30a/M31）**：M30a 将 CSG 探测抽屉降级为轻量摘要与 `/discovery?agent_id=:id` 深链；M31 在 `import-blueprint` 连续 14 天零调用后移除旧抽屉入口；
   - **`/topology`（M30b）**：物理视图增加 `env_agent_id` 选择器（缺省“全部权威 `SHARED` 环境”聚合视图），`>150` 进程默认按 `ArchProcessGroup` 折叠提示；
   - **`/dashboard`（M31）**：新增 `FiveStateRadarCard`（展示权威 `SHARED` 环境五态计数并带参跳往 `/proto-docs` 或 `/architecture?tree=inbox`，**不改动既有 `40+30+30` 健康分公式**）；
   - **`/architecture`（M32）**：新增 `DiscoveryInboxPane`（`?tree=inbox`，按 `CONFIRMED` `ArchProcess` 分组承载单宿主认领、多宿主 `MULTI_IMPL` 拆分、放置漂移告警、逻辑依赖反向审批与归因回补进度条）；
   - **`/admin/settings`（M30b）**：新增 10 项 `discovery.*` 参数配置与 `MigrateCSGPlaceholderModules` dry-run/执行/回滚面板。
3. **前端红线**：全部新组件与抽屉 100% 复用 `@code/common` `<Drawer>` / `<Modal>` / `useConfirm`、`--color-*` 语义 Token、标准 `15/25/50/100` URL 分页，严禁 `any` 与硬编码色值。

```typescript
export interface DiscoveryProcessGroupDTO {
  process_key: string;
  proc_name: string;
  exe_name: string;
  identity_fingerprint: string;
  pids: number[];
  observed_role: 'SERVER' | 'CLIENT_ONLY' | 'DUAL';
  observed_transports: Array<'TCP' | 'MESH'>;
  enroll_status: 'UNENROLLED' | 'ENROLLED_DISARMED' | 'ARMED_READY' | 'ARMED_NEED_RECONNECT';
  identity_match: 'MATCHED' | 'AMBIGUOUS' | 'LOW_CONFIDENCE' | 'NEW';
  arch_process_id?: number;
  process_id?: number;
  is_remote_ldc: boolean;
  services: DiscoveryLiveServiceDTO[];
  subscriptions: DiscoveryLiveSubDTO[];
}
```

---

## 5. RBAC 权限矩阵与操作审计接入规范 (RBAC & Audit Governance)

### 5.1 角色权限守卫与公私域防越权矩阵

在受限内网，登录后优先让成员自助使用已配置的资源。下表列出现行权限。服务端使用 `AuthMiddleware`、`RequireAdmin("contract_admin")` 及资源归属校验，自动判断每次操作。**共享 Agent 的使用权与配置权分开**，普通成员不需要为录制或普通重放申请管理员角色。涉及事件注入时，另见[现行授权规则](../03-api/04-event-replay.md)和[简化提案 ADR-44](../05-adr/44-intranet-access-policy-adr.md)。

| 业务资源与操作动作 | 免密访客 | 普通认证用户 (JWT) | 模块管理员 (`contract_admin` / `super_admin`) |
| :--- | :---: | :---: | :---: |
| 健康检查 (`/api/health`) 与认证配置 (`/api/auth/*`) | 允许 | 允许 | 允许 |
| 查看公共三级逻辑架构、**物理进程蓝图 (`ArchProcessGroup / CONFIRMED ArchProcess`)**、**多实现服务契约 (`ServiceContract`)**、模块契约、静态拓扑与 `.pb` 映射 | `401` | **允许**（`PROVISIONAL` 进程仅 `origin_agent_id` 的 owner 与管理员可见） | **允许** |
| **L0 现网实况与快照（`/discovery`、实时探测、时间轴/跨环境 Diff）** | `401` | **允许**（`SHARED` 全员可读；`PRIVATE` 仅本人可读，`SHARED` 快照置顶/删除限创建人与管理员） | **允许** |
| **L1 物理观测纳管（`POST /api/discovery/enroll`）、一键直录/仿真与未认领身份 `.pb` 建议确认** | `401` | **允许**（受 `ScopeEnrollGuard` 限制：新挂载为 `DISARMED`、`SHARED` 默认单次 ≤ 50；直录受排他租约 `409` 保护） | **允许** |
| **L1 资产提升 (`PROVISIONAL ➔ CONFIRMED`)、新建 `ArchProcessGroup`、批量上限/对账/迁移接口** | `401` | `403` | **允许** |
| **L2 服务认领 / 取消认领 (`claim` / `unclaim`) 与已认领服务 `.pb` 建议确认** | `401` | **模块/子系统负责人 (`Module.owner` / `Subsystem.owner`) 允许操作本人负责模块**；非负责人返 `403` | **允许** |
| **L2 逻辑蓝图结构 CRUD、多宿主 `MULTI_IMPL` 拆分与依赖建议裁决 (`decide`)** | `401` | `403` | **允许** |
| **活体接口参考文档中心 / 只读 Git 源码与 Diff / MR 门禁列表 / 依赖图查看与文档/图片导出** (`F-18`, `F-28`, `F-29`, `F-32`) | `401` | **允许**（只读浏览、导出 Markdown 与 SVG/PNG） | **允许** |
| **Git 仓库配置、手动全量同步、规则矩阵与词库配置、MR 正式重跑和人工豁免** | `401` | `403` | **允许**（[正式重跑](../../internal/server/gitclient/mr_runner.go)可能回写 Git 评论与提交状态，人工豁免须说明原因） |
| **手动静态扫描 (`POST /api/check-reports/scan`)** 与 **个人持久化通知收件箱** (`/api/notifications*`) | `401` | **允许**（通知严格按 `recipient_user_id == currentUser.ID` 防横向越权隔离） | **允许** |
| **Git 平台 Webhook 回调** (`POST /api/webhooks/git-mr/:repoId`) | 经 Webhook Secret (`X-Gitlab-Token` / `X-Hub-Signature-256` / `X-Gitea-Signature`) 常量时间验签放行（无有效签名为 `401/403`） | — | — |
| **CI/CD 质量门禁** (`POST /api/gates/evaluate`) | `X-Contract-CI-Token` 常量时间验证放行（无效返回 `401`） | `403` | **允许** |
| 查看公共 `SHARED` Agent、挂载进程就绪灯态、**CSG 现网拓扑对账** (`GET /api/agents/:id/csg/topology`) 与刷新就绪诊断；创建并全权管理**本人 `PRIVATE` Agent**（`1:1` 勾选挂载架构进程、本地覆盖、预挂/暂停探针、`/discover-processes`） | `401` | **允许**（访问或开关他人 `PRIVATE` Agent 探针/CSG 拓扑返 `403`；修改 `SHARED` Agent 挂载配置返 `403`） | **允许**（全团队 `SHARED` 与各用户 `PRIVATE` Agent 均可见；负责管理 `SHARED` Agent 挂载/探针及强制释放异常租约） |
| 租用空闲 Agent 发起录制或普通重放 | `401` | **允许**（`SHARED` 或本人的 `PRIVATE`，占用时返回 `409`） | **允许**（含他人的 `PRIVATE`，以管理员本人身份发起，同样遵守租约） |
| 停止录制、从录制中移除进程 | `401` | **允许**（按[录制批次](../../internal/server/recorder/orchestrator.go)的可见范围，限本产品 `SHARED` 或本人 `PRIVATE` 批次） | **允许** |
| 查看 `SHARED` 录制素材及**本人的 `PRIVATE` 录制素材**；将本人 `PRIVATE` 素材发布为 `SHARED` 或删除本人 `PRIVATE` 素材 | `401` | **允许**（访问或删除他人 `PRIVATE` 素材返 `403`；删除公共 `SHARED` 素材返 `403`） | **允许**（全团队 `SHARED` 与所有用户的 `PRIVATE` 录制素材均可见与审计；可治理并删除无引用的素材） |
| **跨 Agent 同构离线重放（含 CSG 多模式仿真策略 `PASSTHROUGH \| CLIENT_INJECT \| PUB_STUB \| MOCK_SERVER`）**：选用有权限的 `SHARED` 或本人 `PRIVATE` 素材，投递至空闲 `SHARED` 或本人 `PRIVATE` Agent 的同构挂载进程 | `401` | **允许**（支持投递至本人私有或空闲共享环境，架构进程/模块不匹配返 `400`，Agent 被占用或 `PUB_STUB` 冲突返 `409`，`CLIENT_INJECT` 目标在线且仅有 Mesh、没有 TCP 监听时返 `422`） | **允许**（具备跨公私域同构调度与故障恢复特权） |
| **Proto 归属人工裁决 (`PUT /api/proto-files/:id/ownership`)** | `401` | **对应模块/子系统负责人允许裁决本人负责模块**；非负责人返 `403` | **允许** |
| **全量归属重算、重复供给加豁免/转整改 (`POST /api/proto-ownership/*`)** | `401` | `403` | **允许** |
| **归属缺口清单/重复供给侦测/Schema 引用图层只读查询 (`GET /api/proto-ownership/*`, `GET /api/topology/schema-imports`)** | `401` | **允许**（按 `product_id` 隔离只读浏览与 CSV/JSON 导出） | **允许** |
| 修改模块全局治理参数 (`/api/admin/settings`) | `401` | `403` | **允许** |

### 5.2 `commonAudit` 字段级 Diff 与操作事件审计埋点字典

所有写操作控制器统一调用 `commonAudit.SetAuditContext(c, module, action, level, summary, targetType, targetID, targetName, beforeSnapshot, afterSnapshot)`，由 `commonAudit.Middleware("contract")` 自动通过 `CalculateDiff` 生成字段级 `OldVal / NewVal` 写入平台共享 `audit_logs` 表：

| 审计子模块 (`module`) | 动作标识 (`action`) | 风险等级 | `before` / `after` 快照策略与必含上下文 |
| :--- | :--- | :---: | :--- |
| `contract_arch` | `create` / `update` / `move` / `delete` / `convert_contract` / `import_csg_blueprint` / **`promote_arch_process`** / **`claim_services`** / **`unclaim_service`** / **`split_multi_impl`** / **`decide_dep_suggestion`** / **`delete_module_migrate_services`** | `P1` (删除/转换/蓝图导入/提升/认领/拆分/裁决) / `P2` | 传入变更前后的 `Subsystem` / `FunctionalGroup` / `Module` / `ServiceContract` / `ModuleService`（含 `proto_service_name`） / `ModuleDependency` / `DependencyDecision` / `ArchProcessGroup` / `ArchProcess`（含 `lifecycle`）结构体快照；`import_csg_blueprint` 附带来源 `agent_id`、`csg_addr` 与批量新增实体计数 |
| `contract_discovery` | **`save_snapshot`** / **`update_snapshot`** / **`delete_snapshot`** / **`enroll`** / **`quick_record`** / **`confirm_proto`** | `P2` (`P1` 当已认领服务确认 `.pb`) | 记录快照 `id` / `agent_id` / `content_hash`（禁存未脱敏 `cmdline`）、`Enroll` 纳管进程/服务/依赖边计数、`quick_record` `request_id` 与租约目标、`confirm_proto` 映射前后值 |
| `contract_migration` | **`migrate_csg_placeholders`** / **`rollback_csg_placeholders`** | `P1` | 记录 `migration_key`、迁移假模块数、生成放置数、阻断项清单与关联 `MIGRATION` 归因任务 ID |
| `contract_agent` | `create` / `update` / `delete` / `sync_mounts` / `toggle_probe` / `force_unlock_lease` | `P1` | 传入 `Agent`（含 `scope`、`owner_id`、`endpoint`）或 `Process` 挂载实例（含 `arch_process_id`、`override_listen_port`、`override_cmd_pattern`、`probe_desired_state`）快照；管理员强制解锁记录原持锁人及原因 |
| `contract_schema` | `upload` / `compile` / `activate` / `delete` / `update_op_ignores` | `P1` | 记录描述集 `name`、`version`、`source_type`、`file_sha256`、`is_active` 切换前后版本对比及方法级 `diff_ignore_paths` 变更（剔除大体积 `descriptor_bytes` 二进制字段与编译源码内容） |
| `contract_git` | `create_repo` / `update_repo` / `delete_repo` / `upsert_bundle` / `manual_sync` | `P1` (删除/修改) / `P2` | 记录仓库 `name`、`provider`、`repo_url`、Bundle `target_schema_name`、`default_branch`；**严禁在审计前后快照中写入 `credentials_encrypted`、`webhook_secret_encrypted` 或明文密钥；`settings:update` 同理严禁将 `llm_api_key` / `smtp_password` / `code_notifier_token` 明文写入 `commonAudit` 字段级 Diff** |
| `contract_mr_gate` | `override_mr_gate` / `rerun_mr_gate` | **`P1`** (Override) / `P2` | 记录 `git_repo_id`、`mr_iid`、`head_commit_sha`、原状态与 `override_reason`；`Webhook` 自动执行显式调用 `commonAudit.Skip(c)` 避免非人工事件刷爆表 |
| `contract_linter` | `create_rule` / `update_rule` / `delete_rule` / `upsert_vocab` / `delete_vocab` / `run_scan` | `P2` | 记录静态规则编码/正则/启用态、词根增删改或手动扫描范围 |
| `contract_record` | `start_session` / `stop_session` / `publish_session` / `delete_session` | `P1` | 操作事件审计：记录操作人、`session_no`、`scope`（`SHARED`/`PRIVATE`）、加锁的 `agent_id` 与 `process_id` 列表、停止原因 |
| `contract_replay` | `execute_replay` / `cancel_replay` | `P2` | 操作事件审计：记录操作人、`task_no`、来源 `(session_id, source_process_id)`、目标 `(agent_id, target_process_id)`、`csg_strategy` 与 `extra_ignore_paths` |
| `contract_system` | `retention_cleanup` | `P2` | 后台定时任务直接调用 `commonAudit.Push` 记录清理过期批次数量与释放 RPC 记录行数 |

---

### 4.15 平台代码仓发现导入、双视图源码树与冲突仲裁工作台 (`ADR-26` / M34~M36)

1. **`/proto-sources` 主入口升级与双视图**：
   - **批量发现与一键导入向导 (`PlatformRepoImportDrawer`)**：按 `code-bench` 部门与 `service_group` 子系统过滤平台 `repositories`，实时展示探测到的全小写 `pg` 目录（根目录 `pg/` 及一级子目录 `<dir>/pg/`）、白名单文件数、白名单外 `.proto` 数量及 Stage B 语法预检结果；默认每个 `pg` 目录生成 1 个候选 Bundle，支持合并/拆分后一键批量导入（默认 `auto_activate = false`）。
   - **双视图切换**：支持在 **「按子系统 / 代码仓树」**（定位归属、展示 `COLLECTED`/`NORMALIZED`/`QUARANTINED` 状态、`外部副本`标记、同步新鲜度与「缓存陈旧」/`LOCAL_CACHE_ONLY` 提示）与 **「按 Proto Package 逻辑树」**（跨仓检索 Package/Service/File）间一键切换。
   - **raw / clean 对比与 `line_map` 跳转**：`ProtoReadOnlyCodeViewer` 支持切换「清理后源码 / 原始源码 (raw) / 原始 vs 清理后对比」，当 `line_map` 非空时在行号槽旁标注原始行号并支持点击回溯到原始行。
2. **存量关联、重跑清理与基线报告**：
   - 管理员可将既有 `EXTERNAL_STANDALONE` 仓库按归一化 URL 匹配并一键关联为 `PLATFORM_SHARED`（自动清除冗余加密凭据）；支持触发单仓「仅重跑清理（基于 raw/Git 对象，无需 `git fetch`）」与查看全平台基线报告（语法通过率、试编译通过率、错误分布）。
3. **跨仓冲突仲裁台 (`ProtoConflictArbitrationDrawer`)**：
   - 展示 `IMPORT_AMBIGUOUS` 逻辑路径多方提供候选与全限定符号内容分歧列表，支持管理员指认唯一权威仓库/Bundle（写入 `contract_proto_import_owners` 并记录 `commonAudit` 字段级 Diff 审计，自动将同哈希非权威副本标为 `is_external_copy = true`）。

| 审计子模块 (`module`) | 动作标识 (`action`) | 风险等级 | `before` / `after` 快照策略 |
| :--- | :--- | :---: | :--- |
| `contract_git` | `sync_all_repos` / `re_normalize` / `update_repo_governance` / `update_governance_config` / `apply_governance_renormalize` / `upsert_import_owner` / `delete_import_owner` / `resolve_proto_conflict` | `P1` (冲突裁决/归属指认/全局配置变更) / `P2` | 记录操作仓/路径/目录覆写/规则版本摘要与任务 ID；严禁写入任何解密凭证 |

---

### 4.16 500+ 平台仓全量同步、导出目录治理与双子标签 IA (`ADR-26 r4 / ADR-27` / M37~M39)

1. **`/contract/proto-sources` 双子标签信息架构 (`?view=sources|governance`)**：
   - **子标签 1「源码浏览」（默认 `?view=sources`）**：保留全部既有深链（`?file_id=`、`?repo_id=`、`?bundle_id=`、`#L<n>`）；移除 `+ 接入 Git 仓库`、`平台仓导入` 与 `关联平台仓` 入口；仓库过滤器仅列出 `proto_status = HAS_PROTO` 且 `sync_enabled = true` 的仓库并提供子系统筛选与关键字搜索；双视图树支持 `summary_only=true` 摘要懒加载与按节点展开文件明细。
   - **子标签 2「仓库导出与治理」（`?view=governance`）**：
     - 顶部 6 态汇总卡（平台活跃仓总数、`HAS_PROTO`、`NO_PROTO`、`NO_LOCAL_CACHE`、`SYNC_FAILED`、`EXCLUDED`）+ 双按钮异步同步控制（主按钮 **「仅同步已有缓存」** `CACHE_ONLY` vs 二次确认次按钮 **「缺失时自动拉取」** `FETCH_MISSING`，当 `shared_write_enabled=false` 时禁用次按钮并提示）+ SSE `proto_sync_job.progress` 实时进度条与可折叠失败明细；
     - 全局治理操作区：**「全局清理规则配置」**、**「导出治理 JSON」**、**「导入治理 JSON（含 Dry-Run 校验）」**、**「基线试编译报告」**；
     - 下方 500+ 仓标准分页台账（`useSearchParams` 同步 `page`/`pageSize`/筛选条件，`15/25/50/100` 默认 `25`），提供状态分面筛选 Tab 与单仓操作（`目录与清理治理`、`免网络重清洗`、`启用/停用采集`）。
2. **方案 A 导出治理与 Stage B 闭环**：
   - **单仓契约治理抽屉 (`GitRepoConfigDrawer`)**：平台仓名、URL、分支、`service_group`、部门、负责人一律只读展示（移除独立建仓、删仓与凭据表单）；支持配置 `sync_enabled`、`export_target_subsystem`、`export_target_repo_dir`、`strip_prefixes`、`path_rewrites`、`collect_globs`、`exclude_globs` 与仓级规则覆写，并内置 **Dry-Run 对比预览**（零网络、零写盘返回目录对照、碰撞告警、Unified Diff 与语法通过率对比）与「保存并免网络重出树」。
   - **全局治理与辅助 `.json` 抽屉 (`GlobalGovernanceConfigDrawer`)**：支持维护内置规则 `NORM-001`~`NORM-005` 开关与全局 `import_rewrites`，双向导入/导出 `proto-governance/v1` `.json`，执行全局 Dry-Run 校验（含 409 目标目录碰撞拦截）与一键免网络批量重出树。

---

### 4.17 现网 `uService` 清洗、`clean/` 去 `/pg` 扁平化与全池编译收敛控制面 (`ADR-28` / `M40 ~ M42`)

1. **Stage B `rule-normalizer/v2` 与统一坐标系**：
   - `RuleBasedNormalizer` 升级为 `rule-normalizer/v2`（利用 `(raw_blob_sha, normalizer_version)` 增量键在升级后免 `git fetch` 自动全量重洗），按确定性 8 步执行：`NORM-001` (BOM/LF) → `NORM-004` (C 预处理/非标宏) → `regex_rewrites` → `NORM-006` (`uservice_converter.go` 注释感知状态机转换 + 块内 `import` 提升 + `implicit_symbol_imports` 单一真值源注入) → `NORM-003` (增强重复 `package` 去重) → `NORM-005` (兼容单引号与缺失分号) → `NORM-007` (`StripPGPathSegment` 剥离独立 `"pg"` 段) → `NORM-002` (`default_syntax = "auto" | "proto2" | "proto3"`)。
   - **单一去 `/pg` 坐标系硬约束**：`raw/` 永久保留原始路径与字节；当 `global.strip_pg_segment = true`（默认）时，`file_path`、`workspace/` 与全部非 WKT `import` 全池强制处于统一去 `/pg` 空间，单仓 `disable_strip_pg_segment: true` 仅作用于该仓磁盘 `clean/` 展示路径（`clean_rel_path`），绝不撕裂逻辑坐标系。仓内与全池剥离双层碰撞门禁确保去 `/pg` 不引入新碰撞（`post_strip_collisions \ pre_strip_collisions == ∅`）。
2. **Stage C+ 全池协调器（`pool_reconciler.go` + `base_harvester.go` + `pool_r7_r8.go`）**：
   - **R0 与 R4 隔离**：R0 `exclude_subsystems` / `exclude_repo_patterns` / 变体 `exclude_globs` 仅作用于普通业务仓，严禁作用在 `shared_base_sources`（通道 A）与 `SharedBaseMemoryIndex`（通道 B，单次内存建索引零 `exec("find")`）收割的 `BASE_LIB` 基座（标 `is_harvested_base = true`）。
   - **R2 投票与 R1/R3/R4 协同迭代**：在统一去 `/pg` 坐标系下，以全池唯一 `basename` 的 `import` 投票映射 65 类非启发式目录（`显式规则 > 最高票[平票字典序] > 归一化启发式`），展开全部裸文件名 `import`；从 `is_uservice_source = true` 种子执行协同 BFS 标记 `in_service_closure`（非闭包 `*TC.proto` 留库可供源码查阅）；多候选触发 7 级确定性 R3 自动消歧，输出带 `content_sha256`、`content_identical` 与 `symbol_diff` 的冲突摘要。
   - **纯 Go `protocompile` R7 自愈与 R8 隔离**：基于 Stage B 提取的 `Symbols` 构建全池内存符号倒排索引，联合 `protocompile@v0.14.1` 结构化报错驱动 `fix(a)`、`fix(b)`（同目录兄弟优先 + 唯一基座触发 R4）、`fix(c)`（含 `(file, basename, target)` 防震荡集合）与 `variant swap` 四类修复，任一有进展即续轮（上限 `max_r7_rounds` 默认 12）；残余错误进入 R8 按「根因错误高权重 > 受害者错误低权重」隔离（上限 `max_r8_rounds` 默认 150）。全池所有遍历均基于排序切片保证 100% 确定性。
3. **磁盘三视图与 `/contract/proto-sources` 前端增强**：
   - `ProtoTreeManager` 新增 `TreeKindWorkspace = "workspace"`，原子切换 `<protos_dir>/workspace/<logical_path_without_pg>` 及 `.clean-report.json`；
   - `GlobalGovernanceConfigDrawer` 增加 `NORM-006`/`007`、`default_syntax (auto/proto2/proto3)`、`strip_pg_segment`、`exclude_subsystems`、`implicit_symbol_imports`、`shared_base_sources` 与「载入现网 uService + 去 /pg 治理预设」快捷按钮；
   - `ProtoExportGovernancePane` 增加「全池编译收敛与工作区导出」操作、SSE `proto_pool_reconcile.progress` 进度条与 `PoolReconcileReportDrawer`（分 Tab 展示 `conflicts` 含哈希/`symbol_diff`、`auto_fixes` 勾选固化、`quarantined`、`harvested` 并支持点击跳转源码）；
   - `GitSourcesWorkbenchPane` 筛选栏增加「仅看服务闭包（排除 `*TC` 等非闭包文件）」开关，展示 `uService 已转换`、`R7 自动修复`、`R4 收割基座` 徽标与去 `/pg` 对照。

| 审计子模块 (`module`) | 动作标识 (`action`) | 风险等级 | `before` / `after` 快照策略 |
| :--- | :--- | :---: | :--- |
| `contract_git` | `pool_reconcile` / `promote_auto_fixes` | `P2` (`pool_reconcile`) / `P1` (`promote_auto_fixes`) | 记录协调运行 ID/统计摘要，以及被固化的修复规则、`import_rewrites` 或 `MANUAL` 归属变更前后快照 |

---

### 4.18 「Proto 契约治理」四阶段可视化流水线、自封闭边界与四菜单 IA (`ADR-29` / `M43 ~ M45`)

1. **四菜单信息架构与全量无损重定向**：
   - 将 `menu.ts` 中 `Proto 契约治理` 调整为「消费端 (`接口文档与目录` `/proto-docs`) → 源码库 (`Proto 源码库` `/proto-sources`) → 生产流水线 (`契约同步与发布` `/proto-pipeline`) → 看护门禁 (`规范与 MR 门禁` `/proto-governance`)」。
   - `/proto-docs` 收拢为 `reference`（全注释参考文档）、`catalog`（服务目录与认领：合并原方法目录与统一五态雷达单表行内展开）与 `graph`（服务依赖图，自 `/schemas` 提升至此）三视图，旧 `docs_view=catalog-ops|unified-catalog` 页面内 `replace` 归一化为 `catalog`。
   - `/proto-sources` 剥离 `?view=governance` 与冲突仲裁抽屉，仅保留只读源码浏览、对比与「前往流水线治理此仓 ↗」跳链。
   - `App.tsx` 在嵌入与独立双模式及 `${MODULE_BASE_PATH}` 变体注册 `/proto-pipeline`、`ProtoSourcesRouteWrapper`（`?view=governance` → `/proto-pipeline`）及升级后的 `SchemasRouteWrapper`（`tab=assets`/无 `tab` → `/proto-pipeline?stage=publish`、`tab=graph` → `/proto-docs?docs_view=graph`、`tab=docs` → `/proto-docs?docs_view=reference`、`tab=catalog` → `/proto-docs?docs_view=catalog`、`tab=sources` → `/proto-sources`、`tab=mr-gates|lint-*` → `/proto-governance?gov_tab=*`），统一经 `resolveModulePath` 计算目标并保留 Query 与 `#L<n>`；后端 MR 站内信与前端大盘链接同步更新。
2. **阶段 ④ 单仓拓扑发布引擎与同源自封闭闭环**：
   - **同源解析与互斥锁**：`selectR3Winner` 将 `MANUAL` 设为 tier 0 最高优先级，`variant_swap` 不得覆盖 `MANUAL`；`RunPoolReconcile` 同事务持久化多候选 R3 胜出方至 `contract_proto_import_owners`（`source = 'R3_AUTO'`，不覆盖 `MANUAL`/`BASE_LIB`，并清理过期 `R3_AUTO`），写入 `input_fingerprint`；全流水线写路径统一由 PostgreSQL 会话级 advisory lock（`hashtext('contract_proto_pipeline')`，独占物理 `*sql.Conn`）保护。
   - **单仓拓扑编译发布 (`PublishWorkspaceBundles`)**：校验实时 `input_fingerprint`（不匹配返 `409 RECONCILE_STALE`）；按 `ComputeBundleSCCs` 拓扑层序推进（`BASE_LIB` 先行，SCC 作为同进同退激活单元）；支持 `compile_input_sha256` 增量跳过；上游存在 `BLOCKED_BREAKING | BLOCKED_CONFLICT | FAILED` 时下游传递标记 `PENDING_UPSTREAM` 不编译不激活；`proto_pipeline.publish_mode` 支持 `AUTO`（默认自动原子激活 + `protodoc.RebuildForSchema`）与 `PREVIEW`（待确认生效）；`block_on_unresolved_conflict` 默认关闭（告警放行），开启后未人工裁决的内容不等价冲突挂起为 `BLOCKED_CONFLICT` 并向下游传播。
   - **激活入口收口与完全自封闭**：`sync-all` 默认 `skip_compile=true`；单仓同步与 Webhook 强制不激活；MR `AUTO_ACTIVATE` 合入落库后入队 `from_stage=RECONCILE` 的去抖增量流水线（默认 5 分钟）；下线 `POST /api/proto-schemas`、`POST /api/proto-schemas/compile` 与前端 `SchemaUploadModal`；激活/回滚来源守卫拦截历史 `UPLOAD_PB`/`ONLINE_COMPILE`（`422 SCHEMA_SOURCE_ARCHIVED`）；归档生效资产被 Git 服务全集覆盖时自动停用，未覆盖者上线满 30 天每 30 天发送站内信提醒。
3. **Stale 漂移感知与去黑话界面**：
   - `GET /api/proto-pipeline/overview` 基于最近同步/规则变更/人工仲裁/输入指纹/最近发布计算 `normalize_stale`、`reconcile_stale`、`publish_stale` 与原因文案，驱动 Stepper 四卡红黄绿状态与引导；界面全面替换底层算法枚举为业务化文案。

| 审计子模块 (`module`) | 动作标识 (`action`) | 风险等级 | `before` / `after` 快照策略 |
| :--- | :--- | :---: | :--- |
| `contract_proto_pipeline` | `run` / `publish` / `confirm_preview` / `archive_auto_deactivate` | `P2` | 记录流水线/发布运行 ID、触发来源、模式与汇总计数 |
| `contract_proto_pipeline` | `approve_breaking` | `P1` | 记录放行 Schema IDs、非空 `breaking_reason`、受影响下游与补发结果 |

---

### 4.19 六组十四项主线 IA 重塑、降噪视图与非阻断破坏性变更审计台 (`ADR-25` / `ADR-30` / 后 M45 演进)

1. **按五大能力主线整合契约消费与对齐入口 (`ADR-30`)**：
   - **`/proto-pipeline`（契约入库流水线）**：在阶段 ①/② 补齐带仓库台账、Commit 日期与状态筛选的内联工作区，使管理员无需跳转即可从源码仓同步一路推进到生效发布。
   - **`/proto-docs`（契约库，纯只读消费）**：收拢 `reference`（可折叠双视图服务树，支持按子系统/包目录浏览与切服务自动回顶）、`sources`（左侧 `clean/` 懒加载目录树 + Raw/Clean 对照与 `line_map` 跳转）与 `graph`（全屏自适应跨包依赖图、点击节点弹出只读契约包详情抽屉 `ProtoGraphNodeInspectDrawer` 分流至文档或源码、SVG/PNG 导出）。
   - **`/proto-catalog`（契约认领与雷达）**：独立承载「五态健康雷达 / 服务方法认领目录」双正交视图，专注“契约库 ↔ 架构元素 ↔ 现网实例”三方对齐，彻底从只读文档中剥离认领操作与状态治理。
2. **全链路噪音降噪视图 (`ADR-25`)**：
   - 录制抽屉支持默认勾选 `DROP_AT_AGENT` 并透出生效双源噪音规则；`/call-chains` 默认 `hide_noise=true`，`callgraph` 先基于全量节点完成 `SelfExecUs` 与甘特瀑布计算后再折叠业务树内非异常噪音节点（`folded_noise_summary` 胶囊支持原地展开），异常报文严格破格显露；管理员页 `/admin/settings` 内置三组安全推荐模板一键追加。
3. **非阻断上线破坏性变更审计台 (`BreakingAuditWorkbenchPane`)**：
   - 取消入库发布与手动/批量激活阶段的破坏性变更硬阻断（使生效契约池真实反映代码仓主干最新状态）；
   - 将检出的不兼容变更自动沉淀为 `contract_breaking_change_events`（区分 `OPEN` 与 `ACKNOWLEDGED` 状态），在 `/proto-governance?gov_tab=breaking-audit` 提供筛选检索、影响下游明细透视及管理员单条/批量确认闭环（记 `P1` 审计）。

| 审计子模块 (`module`) | 动作标识 (`action`) | 风险等级 | `before` / `after` 快照策略 |
| :--- | :--- | :---: | :--- |
| `breaking_change_event` | `acknowledge` / `batch_acknowledge` | `P1` | 记录确认人、确认备注、单条或批量事件 ID 列表与状态变更快照 |
| `breaking_change_event` | `reattribute` / `reattribute_batch` | `P2` | 记录触发异步/手动重新归因的事件 ID 列表与归因前后状态摘要 |
| `module_settings` | `append_noise_rule` | `P1` | 记录追加前后 `EffectiveNoiseConfigDTO` 全局生效规则变更 |

---

### 4.20 五线飞轮双闸门台账、七态异步 MR 归因与黄金反向滋养 (`ADR-32` / `M47 ~ M49`)

1. **`CI_GATE` 只读可见性与 `contract_ci_gate_runs` 台账（`M47` + `M49`）**：
   - `ReplayScheduler` 支持 `trigger_source`（`MANUAL | SINGLE_DEBUG | GOLDEN_SUITE | CI_GATE`）与 `arch_process_id` 检索；`ListTasks`、`GetTask`、`ListItems`、`GetItem` 对非管理员放宽为 `owner_id = currentUser.ID OR trigger_source = 'CI_GATE'`，而 `/cancel` 与 `/rediff` 维持仅限 owner 或 `contract_admin`。
   - `EvaluateGate` 在请求体 JSON 绑定及 `target_arch_process_id`/`env_agent_id` 必填校验通过后立即写入 `contract_ci_gate_runs`（`gate_status='RUNNING'`），通过 `defer` 回写 9 态终态（`PASSED | GATED_VIOLATION | GATED_BREAKING_DIFF | GATED_ENV_NOT_READY | GATED_ENV_BUSY | SUITE_NOT_FOUND | REJECTED + reject_code | ERROR`），保持既有一切 HTTP 状态码与响应体 100% 兼容；主控启动 `hub.Manager.ServerRecoveryPipeline` 对遗留 `RUNNING` 流水执行幂等对账置为 `ERROR`。
   - `GET /api/ci-gate-runs` 与 `GET /api/ci-gate-runs/:id` 对 `SHARED` Agent 流水全员可见，对指向 `PRIVATE` Agent 的 `SCOPE_NOT_SHARED` 等拒绝流水实施 Anti-IDOR 仅允许该 Agent owner 与 `contract_admin` 查看；前端 `/ci-gates` 展示完整 `MarkdownReport` 并支持穿透 `/replay?trigger_source=CI_GATE&task_id=<id>` 自动加载并打开 `ReplayReportDrawer`。
2. **破坏性变更七态异步 MR 归因溯源（`M48`）**：
   - `decoder.persistBreakingChangeObservation` 在激活事务内仅零 I/O 抄录 `FromCommitSHA` / `ToCommitSHA`；`decoder.Registry` 在事务提交并 `Reload()` 后触发全局 `BreakingObservedHook`，由有界并发 worker 异步执行 `gitclient.BreakingAttributor.AttributeEvent`。
   - `BreakingAttributor` 以 `gitsync.LockShared` 保护共享宿主机 `codes/` 缓存的只读 `git` 查询（完成后即释锁写库），先校验 `git cat-file` 存在性与 `merge-base --is-ancestor` 识别 `UNATTRIBUTED` / `PIPELINE_OR_DEP_CHANGE` / `MANUAL_ROLLBACK`，再执行 `git log --first-parent -m <from>..<to> -- <bundle proto pathspecs>` 提取触及本 Bundle `.proto` 的主干提交（空集合即判 `PIPELINE_OR_DEP_CHANGE`）。
   - 对区间提交按 4 级优先级解析 MR IID（① `toSchema.SourceMRIID`；② `MAIN_MERGE` `head_commit_sha`；③ 提交信息 MR/PR 引用如 `See merge request <path>!<iid>`；④ Merge Commit 非首父 `P1..P2` 祖先链命中 `MR_GATE.head_commit_sha`），按 `MR_FAILED_MERGED > DIRECT_PUSH_SUSPECTED > MR_OVERRIDDEN > MR_PASSED_UNDETECTED` 裁决，并支持管理员调用 `/api/breaking-change-events/:id/reattribute` 重算。
3. **契约文档/目录反向滋养与治理大盘校准（`M47` + `M48`）**：
   - `GET /api/golden-suites` 新增 `service_name` `EXISTS` 精准过滤；`ServiceReferenceDocView` 支持切换方法级最多 5 条 `golden_samples` 并直达对应套件。
   - `protodoc.GetServiceDocDetail` 与 `topology.ListUnifiedCatalogServices` 通过 `<= 2` 条零 `bytea` 聚合 SQL 填充 `golden_coverage` 与 `latest_regression_status`，目录支持 `golden_filter=UNPROTECTED_CLAIMED` 筛选无黄金保护的已认领服务。
   - `dashboard.GetOverview` 在 `replayTasks30d` 追加终态过滤（排除 `result_status=''` 与 `CANCELLED`）并按 `created_at DESC, id DESC` 排序，严格保留 `HealthScore` `40+30+30` 权重及 `PassRate30d=1.0` 兼容性，新增 `has_evaluations_30d` 与黄金覆盖率指标，在零评估时于 `ActionHints` 末尾提示「未经验证的满分」，前端渲染「暂无评估」与「未验证」标记。

---

### 4.21 全产品域隔离运行底座、顶栏产品切换器与绑定工作台重塑 (`ADR-36` / `M53 ~ M57`)

1. **控制面产品上下文与 8 项运行时隔离**：
   - `ProductContextMiddleware` 按 `X-Product-Id > ?product_id=` 解析并验证 `architecture_elements(type='product')`；`arch.auto_select_single_product = true` 时单产品自动回退选中，多产品未传参返 `400 PRODUCT_CONTEXT_REQUIRED`；路由注册保证 `requireAdmin` 先于 `ProductContextMiddleware` 执行。
   - **分产品 CI 机器凭据**：`CIOrAdminGuard` 查询 `contract_product_ci_tokens`（SHA-256 常量时间比对 + 限流），校验通过后直接从 Token 派生可信 `product_id` 注入上下文。
   - **8 项核心隔离组件**：`GitRepo` 对齐优先读取 `repositories.subsystem_id -> product_id`（无绑定归入 `UNASSIGNED`）；聚合目录树切分至 `data/protos/products/<product_id>/`；`decoder.Registry` 拆分为按 `product_id` 索引的 `ProductDecoderPool`；`protodoc/cache` 缓存键增 `productID` 并按产品失效；`SSEBroker` 客户端订阅与 `UserSSEEvent` 携带 `ProductID` 并过滤投递；`linter` AST 查重限定同 `product_id`；`pipeline_lock` 与 `pipeline_debouncer` 按 `product_id` 分片互斥与去抖；`noise.LoadEffectiveNoiseConfig` 合并平台基线与 `product.<id>.noise_service_rules` 及同产品台账噪音；`dashboard.GetOverview` 与 `callgraph/hydrate` 全面按产品与 `PlatformArchElement` 快照回退运作。
2. **前端全局产品切换器与工作台重塑**：
   - `ProductContext` 在嵌入模式 (`WorkspaceUtilityHeader`) 与独立模式 (`StandaloneShell` 顶栏) 均挂载 `.code-select` 产品切换器，同步 URL `?product_id=` 与 `localStorage`，并通过 `api/client.ts` 及全部直连 `fetch()`（`getTopologyGraph`、`downloadProtoSchema`、`exportProtoDocsMarkdown`、`sse.ts`）注入 `X-Product-Id`，切换时自动清理拓扑/文档客户端缓存并重连 SSE。
   - `/architecture` 彻底转为「逻辑-物理绑定与治理台」：左树只读加载 `GET /api/arch/elements/tree`（支持无 `group` 直挂与外链 CodeBench），模块详情收拢为「物理绑定 (N:M) / 智能推荐确认 / 供给服务与依赖 / 关联代码与文档」4 页签；收件箱支持 `only_mine`、认领默认 `auto_bind_process`、多宿主「归属多进程公共模块」及 `DETACHED` 重绑。
   - `/discovery`（默认转正并展示推荐气泡，移除 `/agents` 旧 `CSGBlueprintImportDrawer`）、`/topology`（`HYBRID_PROCESS` 与物理按 `subsystem` 动态聚类）、`/proto-pipeline`（`UNASSIGNED` 仓提示条）、`/admin/settings`（移除 `discovery.v2_enabled` 开关与旧迁移入口，按产品轮换 CI Token 与噪音规则）、`/dashboard` 与 `NotificationBell`（带产品徽章并支持跳链切换产品）全部适配完成。
3. **`cmd/resetdb` 洁净重建契约**：
   - 仅 `TRUNCATE` `models.BusinessTableNames()`，**严禁触碰 5 张平台共享表**（`users`、`departments`、`repositories`、`architecture_elements`、`sys_audit_logs`）；幂等 `DROP TABLE IF EXISTS` 废止四表并递归清理 `data/protos/`（严格保留 `data/codes/` 裸仓缓存）。

---

### 4.22 业务仓源码整改工作台 (`/proto-remediation`) 与自动核销闭环 (`ADR-35` / `M58 ~ M60`)

1. **菜单落点与多工作台联动（6 组 16 项）**：
   - 在 `frontend/src/menu.ts` 「开发合规」分组新增 `源码整改建议 (/proto-remediation)`（与 `/proto-governance`、`/ci-gates` 并列）。
   - **三处联动入口（均运行在 `ProductContext` 下）**：① `/proto-pipeline` 阶段 ②/③ 结果区提供管理员「生成/刷新本批次整改建议」按钮；② `/dashboard` `StaticComplianceCard` 增补「存量源码整改收敛率」卡片与跳转链接；③ `NotificationBell` 接收计划生成与自动核销通知（携带 `product_id` 支持一键跳转切换产品并打开 `?plan_id=` 详情抽屉）。
2. **`/proto-remediation` 工作台四大能力与 RBAC**：
   - **总览与漂移感知**：按 `product_id` 展示各已归属仓整改计划（过滤 `UNASSIGNED` 隔离仓），支持按子系统、仓名、波次、风险分级与状态筛选，遵循标准 `15/25/50/100` 分页并同步 `useSearchParams`；当仓库最新同步提交已演进超过 `base_commit_sha` 时高亮「源码已演进，建议刷新基线」。
   - **单仓按规则聚合审阅与豁免沉淀**：`RemediationPlanDetailDrawer`（复用 `@code/common` `<Drawer>` 与 `ProtoCommitDiffView`）支持按 `rule_id` 分组折叠与 L1 规则按组一键批准；逐条支持 `批准` / `拒绝（必填理由 + 可选加入本仓永久豁免至 RepoNormalizeConfig）` / `暂缓`；业务仓 Owner（沿 `architecture_elements` 祖先链实时校验 `owner_id == currentUser.ID`）可冻结生成不可变 `RemediationPlan v1`（支持导出 Markdown 与下载 `remediation-plan.json`）。
   - **机器凭据隔离与合入自动核销**：`/admin/settings` 新增当前产品 `X-Remediation-Token` 轮换/吊销卡片；自动化脚本回传 `ExecutionReport v1` 后在抽屉展示 MR 链接与应用/漂移跳过明细；Git 同步主干新 Commit 后 `compiler_pipeline` 自动调用 `remediation.VerifyPlansForRepo` 复检，达标条目及计划自动推进至 `VERIFIED`。

| 审计子模块 (`module`) | 动作标识 (`action`) | 风险等级 | `before` / `after` 快照策略 |
| :--- | :--- | :---: | :--- |
| `remediation` | `generate_plans` / `update_decisions` / `confirm_plan` / `record_execution` | `P2` (`generate`/`decisions`/`execution`) / `P1` (`confirm_plan`) | 记录 `plan_id`、波次、操作人、审批数量摘要、豁免沉淀项与 MR 链接 |
| `module_settings` | `rotate_remediation_token` / `revoke_remediation_token` | `P1` | 仅记录 `product_id` 与脱敏 `token_hint`，严禁写入明文 Token 或 `token_sha256` |
| `proto_ownership` | `reconcile_ownership` / `override_proto_file_ownership` / `exempt_duplicate_supply` / `remediate_duplicate_supply` | `P2` (`reconcile`) / `P1` (`override`/`exempt`/`remediate`) | 记录 `product_id`、文件/路径标识、9 态与 `owner_element_id` 变更前后快照、追加的 `exempt_globs` 或关联生成的 `plan_id` 列表 |

---

## 6. ADR-38 归属物化消费面与自动化控制台工作台演进 (`M64 ~ M66`)

1. **后端消费面全链路联动改造（`M64 ~ M66`）**：
   - **`internal/server/topology/catalog.go`**：`ListCatalogServices` / `ListClaimableProtoServices` 融合「设计期归属（优先 `ProtoFile.owner_element_id`，模块缺失时只读回退 `ProtoFile.owner_subsystem_element_id` 并附 `owner_match_status` / `owner_gap_reason`）」与「运行期实例状态」，使 `274` 设计期服务即时呈现模块或子系统归属。
   - **`internal/server/protodoc/extractor_service.go`**：`resolveSubsystemMap` 升级为三级只读回退——① 运行期已认领 `ModuleService` → ② `ProtoFile.owner_element_id` 祖先子系统 → ③ `ProtoFile.owner_subsystem_element_id`（`MATCHED_SUBSYSTEM_FALLBACK`），消除 68 仓 2,196 文件在文档树中的“无归属”真空。
   - **`internal/server/decoder/breaking.go`**：`FindAffectedDependentsForProduct` 针对未上线或未认领变更 `.proto`，直接依据 `ProtoFile.owner_element_id` / `owner_subsystem_element_id` 定位受影响模块/子系统及对应负责人。
   - **`internal/server/dashboard/overview.go`**：`GetDashboardOverview` 在保留原 `40+30+30` 健康分计算兼容性前提下，细化透出「设计期模块归属率」「子系统托底覆盖率」与「运行期实例认领覆盖率」。
   - **`internal/server/remediation/`**：提供从 D9 重复供给侦测清单直接生成或关联 `ADR-35` `RemediationPlan`（标注重复拷贝清理条目）的快捷入口。
2. **微前端控制台四大工作台体验升级**：
   - **统一契约目录（`/proto-catalog`）与活体文档（`/proto-docs`）**：模块详情页自动并列呈现「设计期供给服务 + 运行期实例状态」；对 `MATCHED_SUBSYSTEM_FALLBACK` 资产按子系统归类展示，并附轻量化 `子系统托底 · 待补模块` 徽标与引导提示。
   - **架构收件箱（`/architecture`）瘦身与治理闭环**：常规 `MATCHED_EXACT` 自动收敛后不再入箱，收件箱聚焦处理 `AMBIGUOUS` 歧义裁决（调用 `PUT /api/proto-files/:id/ownership`）、`CONTRACT_LIB` 多实现分流、多模块进程 RPC 归因、D9「重复供给」双出口处置（一键加入 `exempt_globs` 或转入 `ADR-35` 整改），以及按「子系统 → 仓库」聚合缺口并导出 CSV/JSON 工单给 `code-bench` 补数。
   - **服务与绑定溯源标示（`/architecture` / `/proto-catalog`）**：展示 `auto_claimed`（「自动认领」）与 `claim_locked`（「已人工锁定」）标记，显式支持重新锁定或恢复自动。
   - **分层拓扑画布（`/topology`）**：逻辑与物理拓扑自动生长渲染，支持边来源徽章（`自动推导` `AUTO_CSG_SYNTH` / `人工锁定` `MANUAL`）、右键原地改判 `忽略` / `违规`（永久防覆写），以及独立的 `显示 Proto 模型引用 (SCHEMA_IMPORT)` 图层切换开关（调用 `GET /api/topology/schema-imports`）。
3. **新增接口鉴权与审计约束**：
   - `POST /api/proto-ownership/reconcile`、`POST /api/proto-ownership/duplicate-supplies/exempt`、`POST /api/proto-ownership/duplicate-supplies/remediate` 严格走 `prodAdmin`（`requireAdmin` 先于 `ProductContextMiddleware`）；
   - `PUT /api/proto-files/:id/ownership` 走 `ElementOwnerOrAdmin`（校验目标模块或文件所属子系统负责人 / `contract_admin`）+ `ProductCtx`；
   - `GET /api/proto-ownership/gaps`、`GET /api/proto-ownership/duplicate-supplies`、`GET /api/topology/schema-imports` 走 `JWT` + `ProductCtx`；所有写操作均通过 `commonAudit.SetAuditContext` 记录 `proto_ownership` 模块审计日志。

---

## 7. ADR-39 用例变异工坊、双轨预言机与全栈草稿隔离 (`M67 ~ M69`)

1. **严格编解码与方法反查 (`internal/server/decoder`)**：
   - `ProtoFieldNodeDTO` 按 camelCase + snake_case 双字段惯例扩展 `enumValues`/`oneofGroup`/`mapKeyKind`/`mapValueKind`/`mapValueEnumValues`/`protoSyntax`/`isExplicitOptional`。
   - 编解码统一遵循 `protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: false}` 与 `protojson.UnmarshalOptions{DiscardUnknown: false, AllowPartial: false}`；64 位整型一律以十进制字符串校验与传输；对类型越界、未知字段、`oneof` 冲突、proto2 `REQUIRED` 缺失等返回精确蛇形 `field_path` 的 `[]FieldValidationError`（`422`）；提供 `GetOperationSchemaTreeByMethodForProduct`（按 `ADR-34` 映射运行期服务名）及未知字段/Schema 漂移检测。
2. **试跑防篡改 (`req_fingerprint`)、双轨预言机与旧 Agent 兜底 (`internal/server/diff`)**：
   - **`mutate-debug` 异步调度**：复用 `ReplayScheduler` 租约与 CSG 拨号管线执行 `TriggerSource = 'SINGLE_DEBUG'` 单包试跑，计算并落库 `req_fingerprint = SHA-256(mutatedReqPayload || 0x00 || canonicalScopedMocksDigest)`；收到有效应答且无 `MOCK_MISS`/`TIMEOUT`/`ERROR` 时 `ReplayItem.ResultStatus = 'PASS'`（与原种子差异仅作非阻断参考 Diff）。采纳保存 `BASELINE_DIFF` 时强制核验 4 项一致性（`product_id` & 权限、`PASS` & 非空、`ServiceName`/`Operation`/`ArchProcessID` 一致、`req_fingerprint` 精确匹配），并在事务内对 `GoldenSuite` 加 `SELECT ... FOR UPDATE` 行锁后分配 `order_no`。
   - **`ASSERTION_ONLY` 引擎 (`assertion.go`)**：强制执行不可移除的 **Rule #0**（应答包非空、CROS 解析合法且 `proto.Unmarshal` 到 `op.RspDesc` 成功）+ 全量「字段类型 × 操作符」校验与精确评估（RE2 正则长度 `<= 256`、`EXISTS` 判 `msg.Has(fd)`）；`RediffTask` 按 `VerificationMode` 双轨分流，对 `ASSERTION_ONLY` 跳过 `DiffLayer1Header` 并重算断言。
   - **去混池污染与严格匹配兜底**：`buildSuiteExecReq` 在存在 `ScopedEgressMocks` 时不再填充旧字段 `EgressMocks`，并透传 `StrictMockMatch`；`evaluateReplayItemForProduct` 对 `MUTATED` 用例命中 `SCOPED_SEQ_HIT`/`GLOBAL_FALLBACK_HIT` 写入 `mock_match_warnings`，并在 `strict_mock_match = true` 时执行服务端 Fail-Closed 强降级为 `MOCK_MISS`。
3. **全栈 6 处 `item_status = 'ACTIVE'` 隔离与 D6 RBAC**：
   - 在 `ExecuteGoldenSuiteWithOptions`、`ExecuteGoldenSuiteSyncWithOptions`、`handlers/gate_handler.go:EvaluateGate`、`dashboard/overview.go`、`topology/catalog.go:aggregateCatalogGoldenCoverage` 及 `handlers/golden_suite_handler.go` 冗余 `ItemCount`（另透出 `draft_item_count`）全部强制过滤 `item_status = 'ACTIVE'`。
   - 探索、预览、试跑与 `DRAFT` 草稿编辑对同产品认证用户开放（仍受 `RecordingSession`/`Agent` Anti-IDOR 与单机租约校验）；保存/修改 `ACTIVE`/`DISABLED` 或 `batch-status` 转正仅限套件 `ArchProcessID` 关联模块/子系统负责人（`topology.IsUserElementStakeholder`）或 `contract_admin`，越权返 `403` 并写 `P2` 审计。
4. **双栏交互工坊 (`CaseMutationWorkbenchDrawer`)**：
   - 从 `/call-chains`（`INGRESS` 且 `is_replayable && !is_truncated`）与 `GoldenSuiteDetailDrawer` 接入「变异调试」「克隆并变异」「编辑变异」；采用 `@code/common` `Drawer`（`min(94vw, 1320px)`）左 55%/右 45% 分栏，左栏提供强约束类型控件（`BigInt` 64 位、枚举下拉、`oneof` 互斥、`map` 重复键拦截、`BYTES` Base64/UTF-8、`⚡` 边界芯片、Dirty Tracking 与表单/JSON 双视图）及 Tab 2「下游 Mock 覆写/合成」+ Tab 3「协议头只读」；右栏集成 `AgentEnvironmentSelect`、`AmbiguousTargetCandidatePicker`、四模 `CSGStrategy`、三色 Mock 状态条（红标 `MOCK_MISS` 一键跳 Tab 2 合成离线 Mock）与 `BASELINE_DIFF`/`ASSERTION_ONLY` 采纳门禁；Phase 3 扩展批量生成边界草稿、草稿试跑与批量转正工作流。

---

## 8. ADR-42 Pub/Sub 契约事件通道、报文解剖与全工作台融合演进

1. **事件捕获入库、对账与单条报文解剖 (`internal/server/recorder/`)**：
   - `EventIngestor` 消费 Agent 上行 `0x09 EventContractEvent` 信封，解包 SWP `DataWithTrace` 后按 `ContractEventBinding`（含默认 `MSC_PARA_EVENT`/`ESC_PARA_EVENT` 模板）提取 `correlation` 与 `payload_json`，经 `(topic, trace_id, sha256(payload_bytes))` 去重并按日分区落库 `contract_event_records`。
   - `ReconcileSessionEvents` 对比同录制会话内 `PUB` 契约事件与同窗口 `SCQueueActionRep.actionids` 产出偏差核验摘要。
   - `BuildContractEventAnatomy`（`event_anatomy.go`）避免将单向事件硬套进 RPC 四段头模型，独立生成归因标签（`契约事件` / `未归因事件`）、`DataWithTrace` 追踪字段、载荷字段偏移分段（如 `SCActionResultAvailableMsg` 16B 的 `errorCode@0` / `actionId@8` / `isCancelled@12`）、16B 对齐 Hex/ASCII 行（带关联键高亮区间）及同批次关联因果 RPC 列表。
2. **因果匹配推荐与调用链融合 (`internal/server/callgraph/`)**：
   - `event_match.go` 从 `RpcRecord.PayloadJSON` 递归抽取产出/消费关联值，打通三条链路：① `SuggestEventInjectionPlans` 与 `BuildReplayClosurePreview` 自动补全前置 `INGRESS` 并生成 `EventInjectionPlan` 快照清单；② `AttachEventsToCallChains` 在调用树列表为每条调用链挂载匹配的契约事件；③ `BuildCallChainSequenceWithOptions` 在时序泳道按时间偏移融合 `CONTRACT_EVENT` 步骤、叠加重放 `EventTrace` 消费态，并生成 `RPC(RSP) -> EVENT -> RPC(REQ)` 参数血缘边。
3. **控制面事件注入鉴权与安全编排 (`internal/server/diff/event_injection.go`)**：
   - `HydrateEventInjectionPlans` 强制核验 `event_record_id` 归属、topic 与载荷 SHA-256，防止客户端伪造载荷；`ValidateEventInjectionPlans` 校验 `Agent.event_channel_capability.inject_ready`、先验/运行期租户 UID 一致性（禁止跨 uid）、`SHARED` 环境逐任务授权或常设 `ContractEventInjectionGrant` 授权；`CheckStatefulSinglePacketGuard` 阻断缺计划的 `stateful=true` 单条盲放（`422 STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN`）。
4. **微前端全工作台交互闭环 (`frontend/src/`)**：
   - **独立事件解剖 & 通用台账**：`EventAnatomyDrawer` / `EventAnatomyContent`（展示字段分段、关联键 Hex 高亮与因果 RPC 跳转）与 `ContractEventTable`（含 Topic/方向筛选、对账横幅与解剖入口）。
   - **录制工作台**：`RecordingSessionTable` 展示 `captured_event_count` 徽标与 `SessionContractEventsDrawer`；`RecordingStartDrawer` 根据选中进程与绑定规则实时预告 `event_topics` 捕获白名单及 Agent `probe_ready` 状态。
   - **重放与黄金套件联动**：`ReplayTaskCreatorModal`、`SinglePacketReplayDrawer` 与 `GoldenCurateDrawer` 均自动拉取并支持勾选推荐的 `EventInjectionPlan`（及 `SHARED` 环境授权确认）；`SinglePacketReplayDrawer` 与 `ReplayReportDrawer` 共同渲染 `EventTraceTimeline`；`GoldenSuiteDetailDrawer` 展示条目的契约事件快照数量与清单。
   - **调用链与时序泳道**：`CallChainWorkbenchPage` 新增「契约事件」页签、`CallChainTreeTable` 根行事件角标与展开态异步事件子行、`SequenceSwimlaneCanvas` 紫色虚线 `CONTRACT_EVENT` 异步箭头及 `RPC↔EVENT` 血缘弧线、`CallChainSequenceDrawer` 底部按步骤类型自动切换 `EventAnatomyContent` / `PacketAnatomyContent`。
   - **拓扑只读图层与大盘卡片**：`ArchCanvas` 新增 `PUBSUB_EVENT` 只读图层开关（`LOGICAL`/`PHYSICAL` 双视角按需加载 `/topology/pubsub-events`，在 `rollup.ts`/`metrics.ts` 严格隔离，零参与 Tarjan 循环依赖告警）；`DashboardWorkbenchPage` 独立渲染 `EventChannelCard`（零改动 40+30+30 `HealthScore`）。


## 9. ADR-43 建档、录制与重放

### 9.1 建档和运行期解析

架构工作台沿当前版本的活跃操作、契约、已认领的服务、模块进程关系正向列出运行服务与订阅进程。点击候选只填写入口服务和订阅方，发布方、控制器服务与角色参数由负责人核实。多个实现时逐项确认。绑定按相同范围的精确版本优先，禁用也遮蔽全局项。模板仅用于填表。

录制工作台调用预览接口，按实例显示端点、UID、候选 PID 和绑定。用户取消勾选后只提交保留项的选择键。主控按启动时的版本重新计算范围并取交集，未命中时通过会话诊断提示。预览失败时界面明确提示仅录 RPC。排查时先看实际回执，再看入库事件，最后核对逐条消费。

### 9.2 门禁和黄金套件生命周期

| 触发点 | 服务端检查 | 失败后的处理 |
| --- | --- | --- |
| 推荐与闭包 | 以采集顺序选择同进程的前置，检查结果查询是否完整 | 报告缺失的前置或异常查询，重新勾选或重录 |
| 普通创建与固化 | 按作用域保留全部结果查询，逐依赖组验证 ID、排队应答、通知及查询 Mock | 422 返回受影响条目，部分计划不能使用例外 |
| 同批固化 | 先校验，再在套件行锁保护下分配顺序并将源引用转换为 `SUITE_ITEM` | 创建失败不留空套件，同源再次固化使用新批次引用 |
| 草稿激活、调序与删除 | 用保存的快照重验生效集合 | 缺计划、移除前置或使前置后移时回滚 |
| 手工或 CI 执行 | 按目标版本与套件顺序校验，获取租约后复核身份和授权 | 端点歧义、授权撤销或绑定变更时停止执行 |

[详细设计](11-event-replay.md) · [接口示例](../03-api/04-event-replay.md) · [回归台账](../04-tasks/04-event-replay.md)
