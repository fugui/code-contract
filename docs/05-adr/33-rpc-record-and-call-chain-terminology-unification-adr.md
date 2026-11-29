# ADR-33：业务术语正名——以「RPC 记录 (RpcRecord)」与「调用链」取代「流量」与「事务」的全仓统一决策

- **文档编号**：`33-rpc-record-and-call-chain-terminology-unification-adr.md`
- **文档版本**：v1.1.0
- **日期**：`2026-11-29`
- **状态**：✅ 已实施（Implemented —— `M50` 全量交付，五道归零门禁与本地清库重建全部通过）
- **关联与演进**：
  - 演进 [`ADR-04`](./04-traffic-storage-partitioning-and-relational-normalization.md)（`contract_traffic_records` 分区表命名）、[`ADR-07`](./07-console-ia-restructuring-and-workflow-workbench-adr.md) / [`ADR-30`](./30-contract-library-and-three-lines-ia-adr.md) / [`ADR-32`](./32-five-lines-flywheel-ux-dual-gate-and-audit-traceability-adr.md)（菜单与五线主线命名）、[`ADR-12`](./12-packet-causality-call-tree-and-sequence-ux-adr.md) / [`ADR-13`](./13-traffic-debug-tree-metadata-hydration-and-ux-repair-adr.md)（事务调用树与时序泳道）、[`ADR-25`](./25-noise-service-filtering-and-traffic-denoising-adr.md)（「事务分析折叠」）；
  - 沿用 [`ADR-20`](./20-module-rebranding-code-traefik-to-code-contract-adr.md) 的「零现网包袱干净切换」与「历史文档冻结」原则；
  - 不改变 [`ADR-22`](./22-pluggable-transport-driver-and-mesh-capture-adr.md) / [`ADR-23`](./23-dophi-mesh-uprobe-bypass-capture-adr.md) 的传输层设计，仅校准其上层用词。

---

## 1. 背景与问题陈述

### 1.1 命名由来
项目早期（M3）以 Socket eBPF 截获目标进程 TCP 字节流起步，产品被定义为「业务流量录制工具」，「流量」一词由此渗透到菜单、数据表（`contract_traffic_records`）、API（`/api/traffic-records`）、Go/TS 符号（`TrafficRecord`）与全部 SDD 文档。随后 M13 引入调用树/时序泳道时又借用了「事务」一词（「事务分析」「事务调用树」「事务闭包重放」）。

### 1.2 「流量」的语义错位实证

| 证据维度 | 代码 / 设计现状 | 结论 |
| :--- | :--- | :--- |
| **持久化粒度** | [`models.TrafficRecord`](../../models/recording.go) 采用 Exchange-per-Row，一行即一次请求/响应往返，核心列为 `service_name`、`operation`、`schema_id`、`decode_status`、`payload_json`、`trace_id`/`span_id`/`father_span_id`、`dst_contract_id`；原始字节仅是 `raw_req_packet` / `raw_rsp_packet` 两个 `bytea` 列 | 实体本质是**已解码、已归因的一次 RPC 调用**，而非字节流 |
| **采集通道** | `builtin-drt-uprobe`（ADR-23）在 `libdopra.so` 的 `DRT_WriteBulk` / `DRT_ReadNoCheckLen` 上挂载 uprobe，截获的是进程内函数调用参数 | 「网络流量」在字面上已不成立 |
| **重放语义** | Mock 匹配、`ucProtocol 4 -> 1` 归一化、`ullSNO` 自愈、`ScopedMock` 因果闭包均在 CROS RPC 层完成 | 录制/重放的对象是 RPC 调用 |
| **产品定位** | 定位为「活体契约、架构一致性与防劣化自愈平台」；而中文「流量」强烈联想带宽、计费、抓包与安全审计 | 首次使用者易把 `/record` 误解为抓包工具，削弱契约治理心智 |
| **自身已漂移** | 菜单已出现「事务分析」「黄金用例库」「防劣化回归」，ADR-31 标题为「RPC 离线重放」 | 「流量记录 / 报文 / 事务 / RPC」多套说法并存，评审与检索成本高 |

### 1.3 「事务」的二次错位
「事务分析 / 事务调用树 / 事务闭包重放」所指的结构，是以入口 RPC 调用为根、按 `trace_id` / `span_id` / `father_span_id` 与因果缝合构成的调用树，**不具备任何 ACID 原子性**；而代码库中同时大量存在真正的数据库事务（GORM `db.Transaction`、描述集激活事务、PostgreSQL 事务级咨询锁）。同词双义造成评审、检索与新人理解歧义。

### 1.4 影响面基线（2026-11-29 实测）

| 维度 | 规模 |
| :--- | :--- |
| `docs/` 中文「流量」 | 56 个文件 / 约 280 处 |
| 非文档文件中文「流量」 | 82 个文件（Go 注释与错误文案、前端文案、README、demo 文档） |
| `traffic` 英文标识 | 约 140 个受版本控制文件；`TrafficRecord` ≈ 204 处、`TrafficRecordSummary` ≈ 73 处、`TrafficDir*` ≈ 89 处、`EventTrafficFrame` ≈ 29 处、`trafficApi` ≈ 25 处 |
| 业务语义 `Transaction*` | 约 25 个符号、3 个前端组件文件、2 条 HTTP 路由 |
| 持久化 / 对外标识 | 1 张分区母表 + 按日子分区 + 序列、约 35 处 `idx_contract_tr_*` / `chk_contract_tr_*`、配置键 `traffic_retention_days`、枚举 `TRAFFIC_OBSERVED` / `STAGE2_TRAFFIC`、6 条 HTTP 路由、2 个 SSE 事件名、2 个 JSON 字段 |
| 跨仓引用 | `code-bench` / `code-common` / `code-archdoc` 实测**零引用** |

### 1.5 零包袱窗口
系统**尚未上线**：无生产存量数据、无外部 CI 调用旧 API、无旧深链用户。因此与 ADR-20 一致，采取**彻底干净切换**，不保留任何兼容垫片、旧路由重定向或数据迁移代码。

---

## 2. 决策：分层术语模型

### 2.1 四层术语定义

| 层次 | 指代对象 | 中文标准术语 | 英文 / 代码标准 | 允许出现范围 |
| :--- | :--- | :--- | :--- | :--- |
| **L0 传输层** | eBPF / uprobe 截获的字节、CROS 帧、Tracepoint 负载、外泄字节数 | **报文、帧、字节流**；「流量」仅限表达带宽 / 吞吐 / 字节量（如「大流量 Tracepoint」） | `frame` / `packet` / `bytes` | `pkg/{ebpf,transport,crosrpc,agentproto}`、`internal/agent`、`cmd/agent`、`02-design/02` 数据面章节、`07-references` |
| **L1 RPC 层** | 一次请求/响应往返（`exchange_type` ∈ `UNARY/STREAM_RSP/ONEWAY/REQ_ONLY/RSP_ORPHAN/MNG`），即 `contract_rpc_records` 一行 | **RPC 调用**；持久化实体称 **RPC 记录**；UI 上下文明确时可简称「调用」 | `RpcRecord` / `rpc_record` / `rpc-records` | 全仓默认用语 |
| **L2 契约层** | 已归因到 `ServiceContract` / `ProtoOperation` 的 RPC 调用 | **契约调用** | 不设独立实体，由 `dst_contract_id` / `schema_id` 表达 | 仅限归因成功语境；未归因称「未归因调用」，`MNG` 称「管理帧」 |
| **链路层** | 以根调用为根、按 trace/span/因果缝合构成的调用集合 | **调用链**（树形视图 = 调用树；时序视图 = 时序泳道；根节点 = 根调用） | `CallChain` / `call-chains` | 取代业务语义的「事务」 |

### 2.2 用词铁律
1. **「流量」仅限 L0 且仅表达字节 / 带宽 / 吞吐含义**；控制面、数据库、API、前端与产品文档（L1 及以上）一律禁用。
2. **「契约调用」不得泛指全部 RPC 记录**，避免把管理帧、孤儿响应与未归因调用夸大为契约事实。
3. **「事务」仅保留数据库 ACID 语义**（「数据库事务」「事务内」「事务级咨询锁」、GORM `db.Transaction`）；业务链路一律称「调用链」。
4. **英文统一为 `RpcRecord`**（首字母大写 + 其余小写的 `Rpc` 形式，与仓内既有 `GetRpcServerNumInfo` 等一致；不采用 `RPCRecord` / `ExchangeRecord` / `CallRecord`）；snake / kebab 形式统一为 `rpc_record` / `rpc-records`。字段 `exchange_type` 表示 RPC 交互类型，保留不变。
5. 「录制批次（`RecordingSession`）」以及「录制 / 采集 / 重放」等动作词保留，只把宾语由「流量」改为「调用」。

### 2.3 中文措辞替换词典（精确短语替换，**严禁对「流量」「事务」做全局盲替换**）

| 旧措辞 | 新措辞 |
| :--- | :--- |
| 流量记录 / 往返流量记录 | RPC 记录 |
| 流量录制 / 流量采集 | 调用录制 / 调用采集 |
| 流量重放 / 重放流量 / 回放流量 | 调用重放 |
| 流量注入 / 重放流量注入 | 调用注入（Agent 能力位描述为「RPC 报文注入」） |
| 流量调试 / 独立流量调试工作台 / 事务分析 / 事务分析台 | 调用链分析 / 调用链分析台 |
| 流量核验与回归 | 调用核验与回归 |
| 流量检索 | RPC 记录检索 |
| 流量解剖 / 流量报文解剖 / 流量解剖抽屉 | 报文解剖 / 报文解剖抽屉 |
| 流量详情 | 调用详情 |
| 实测流量 | 实测调用 |
| 近期流量 N 条 | 近期调用 N 次 |
| 流量方向 / 出站流量 / 入站流量 | 调用方向 / 出站调用 / 入站调用 |
| 流量保留期 / 历史流量清理 | RPC 记录保留期 / 历史 RPC 记录清理 |
| 流量录制素材工作台 | 调用录制素材工作台 |
| Stage 2 流量推荐 | Stage 2 调用推荐 |
| 业务流量帧（Agent 降噪） | 业务 RPC 帧 |
| 流量捕获 / 流量拦截（Agent 体检输出） | RPC 报文捕获 |
| 流量数据流 / 流量信道（Agent WebSocket） | 采集帧数据流 / 采集帧信道 |
| 基于真实流量的活体契约… | 基于真实 RPC 调用的活体契约… |
| 以运行态真实流量为活水 | 以运行态真实调用为活水 |
| 业务流量录制工具 / 业务流量监控与重放（历史定位） | 活跃文档中改写为「RPC 调用录制与重放」 |
| 事务调用树 / 事务树 | 调用树 |
| 根事务 / 入口事务 / 根入站事务 | 根调用 / 根入站调用 |
| 事务闭包重放 / 事务重放 | 调用链闭包重放 / 调用链重放 |
| 前置依赖事务链 / 依赖事务 | 前置依赖调用链 |
| 单事务时序泳道 | 单条调用链时序泳道 |
| N 笔事务（门禁报告） | N 次调用 |
| 实测事务 | 实测调用链 |
| 跨事务业务实体生命周期 | 跨调用链业务实体生命周期 |
| **保留不改**：数据库事务、激活事务、事务内、事务级咨询锁、ACID transaction | — |

---

## 3. 全维度标识映射 (Target Mapping)

### 3.1 产品定位与信息架构
| 项 | 旧 | 新 |
| :--- | :--- | :--- |
| 定位标语 | 基于真实流量的活体契约、架构一致性与防劣化自愈平台 | 基于真实 RPC 调用的活体契约、架构一致性与防劣化自愈平台 |
| 五线主线三 | 现网采集 ➔ 事务分析 | 现网采集 ➔ 调用链分析 |
| 菜单分组（`frontend/src/menu.ts`） | 流量核验与回归 | 调用核验与回归 |
| 菜单项 `/record` | 流量采集 | 调用采集（路径不变） |
| 菜单项 `/debug` | 事务分析 | 调用链分析，路径改为 `/call-chains` |
| 旧深链 | `/traffic`、`${MODULE_BASE_PATH}/traffic` 重定向 | **删除**；`/debug` 不保留重定向 |
| CI 门禁 Markdown 报告（`handlers/gate_handler.go`） | `/contract/debug?replay_task_id=`、「事务分析台」「N 笔事务」 | `/contract/call-chains?replay_task_id=`、「调用链分析台」「N 次调用」 |

### 3.2 HTTP API 与 SSE
| 旧 | 新 |
| :--- | :--- |
| `GET /api/traffic-records` | `GET /api/rpc-records` |
| `GET /api/traffic-records/:id/anatomy` | `GET /api/rpc-records/:id/anatomy` |
| `GET /api/traffic-records/:id/replay-closure` | `GET /api/rpc-records/:id/replay-closure` |
| `POST /api/traffic-records/:id/redecode` | `POST /api/rpc-records/:id/redecode` |
| `GET /api/recording-sessions/:id/transactions` | `GET /api/recording-sessions/:id/call-chains` |
| `GET /api/recording-sessions/:id/transactions/:rootRecordId/sequence` | `GET /api/recording-sessions/:id/call-chains/:rootRecordId/sequence` |
| SSE `traffic.preview` / `traffic.persisted` | SSE `rpc_record.preview` / `rpc_record.persisted` |

### 3.3 数据库（核心表总数不变：44 张业务表 + `contract_settings`）
| 旧 | 新 |
| :--- | :--- |
| 分区母表 `contract_traffic_records` | `contract_rpc_records` |
| 按日子分区 `contract_traffic_records_yYYYYmMMdDD`（`models/partition_manager.go` 正则与命名函数） | `contract_rpc_records_yYYYYmMMdDD` |
| 序列 `contract_traffic_records_id_seq` | `contract_rpc_records_id_seq` |
| 索引 / 约束前缀 `idx_contract_tr_*` / `chk_contract_tr_*` | `idx_contract_rr_*` / `chk_contract_rr_*` |
| 配置键 `traffic_retention_days` | `rpc_record_retention_days` |
| `contract_process_dependencies.source` 枚举 `TRAFFIC_OBSERVED`（含 `chk_contract_pdep_source`） | `RPC_OBSERVED` |
| 依赖推荐来源 `STAGE2_TRAFFIC` | `STAGE2_RPC` |

### 3.4 JSON / DTO 字段
| 旧 | 新 |
| :--- | :--- |
| `sample_traffic_record_id`（`internal/server/topology/consistency.go`） | `sample_rpc_record_id` |
| `recent_traffic_count`（`internal/server/topology/catalog.go`） | `recent_rpc_count` |
| 已中性字段 `record_id` / `root_record_id` / `source_record_id` / `selected_record_ids` / `exchange_type` | **保留** |

### 3.5 Go 符号与文件
| 旧 | 新 |
| :--- | :--- |
| `models.TrafficRecord` / `TrafficRecordSummary` | `models.RpcRecord` / `RpcRecordSummary` |
| `models.TrafficDirIngress` / `TrafficDirEgress`（值 `INGRESS`/`EGRESS` 不变） | `RpcDirIngress` / `RpcDirEgress` |
| `models.ProcDepSourceTraffic` | `ProcDepSourceRpc` |
| `topology.RecommendSourceStage2Traffic` / `findStage2TrafficRecommendedModule` | `RecommendSourceStage2Rpc` / `findStage2RpcRecommendedModule` |
| `RecentTrafficCount` / `svcTrafficAgg` / `trafficCountMap` / `trafficCounts` | `RecentRpcCount` / `svcRpcAgg` / `rpcCountMap` / `rpcCounts` |
| `SampleTrafficRecID` | `SampleRpcRecordID` |
| `TrafficRecordListQuery` / `ListTrafficRecords` / `GetTrafficRecordAnatomy` / `GetTrafficRecordReplayClosure` / `RedecodeTrafficRecord` / `resolveTrafficNoiseConfig` | `RpcRecordListQuery` / `ListRpcRecords` / `GetRpcRecordAnatomy` / `GetRpcRecordReplayClosure` / `RedecodeRpcRecord` / `resolveRpcNoiseConfig` |
| `TransactionListQuery` / `GetRecordingSessionTransactions` / `GetRecordingSessionTransactionSequence` | `CallChainListQuery` / `GetRecordingSessionCallChains` / `GetRecordingSessionCallChainSequence` |
| `callgraph.TransactionTreeNodeDTO` / `TransactionTreeGroupDTO` / `TransactionSequenceDTO` / `TransactionTreesResult` | `CallChainNodeDTO` / `CallChainGroupDTO` / `CallChainSequenceDTO` / `CallChainsResult` |
| `BuildTransactionTrees` / `BuildTransactionTreesWithStats` / `BuildTransactionSequence` / `BuildTransactionSequenceWithOptions` | `BuildCallChains` / `BuildCallChainsWithStats` / `BuildCallChainSequence` / `BuildCallChainSequenceWithOptions` |
| `agentproto.EventTrafficFrame`（线值 `0x01` 不变） | `agentproto.EventCaptureFrame` |
| 测试辅助 `seedTraffic` / `insertTrafficOp` 及 `Test*Traffic*` 测试函数名、`TestStreamFramer_NonCrosTraffic*`、测试字面量 `MESH-TRAFFIC-PAYLOAD` | `seedRpcRecords` / `insertRpcRecordOp` / `Test*RpcRecord*`、`TestStreamFramer_NonCrosBytes*`、`MESH-RAW-PAYLOAD` |
| 文件 `handlers/traffic_handler.go` / `handlers/traffic_callgraph_test.go` | `handlers/rpc_record_handler.go` / `handlers/rpc_record_callgraph_test.go` |

### 3.6 前端符号、文件、路由与样式
| 旧 | 新 |
| :--- | :--- |
| `src/api/traffic.ts`（命名空间导入 `trafficApi`） | `src/api/recording.ts`（`recordingApi`） |
| `src/types/traffic.ts`（`src/types.ts` 再导出） | `src/types/recording.ts` |
| `listTrafficRecords` / `getTrafficRecordAnatomy` / `redecodeTrafficRecord` | `listRpcRecords` / `getRpcRecordAnatomy` / `redecodeRpcRecord` |
| `getTransactionTrees` / `getTransactionSequence` / `TransactionListParams` / `TransactionTreeListResponse` | `listCallChains` / `getCallChainSequence` / `CallChainListParams` / `CallChainListResponse` |
| 目录 `pages/TrafficDebugWorkbenchPage/`（含 `.tsx` / `.css` / `index.ts`） | `pages/CallChainWorkbenchPage/` |
| `TrafficRecordTable(.tsx/Props)` / `LiveTrafficFilterForm(.tsx/Props)` / `TrafficFilterValues` | `RpcRecordTable` / `LiveRpcFilterForm` / `RpcFilterValues` |
| `TransactionCallTreeTable` / `TransactionSequenceDrawer` / `__tests__/TransactionCallTreeAndSequence.test.tsx` | `CallChainTreeTable` / `CallChainSequenceDrawer` / `__tests__/CallChainTreeAndSequence.test.tsx` |
| `onViewTrafficRecord` / `handleViewTrafficRecord` / `sampleTrafficRecordId` | `onViewRpcRecord` / `handleViewRpcRecord` / `sampleRpcRecordId` |
| 联合类型值 `'STAGE2_TRAFFIC'` | `'STAGE2_RPC'` |
| CSS `code-traffic-debug-workbench` / `traffic-debug-workbench-page` / `code-traffic-filter-bar` / `traffic-record-table` / `traffic-row-` / `live-traffic-filter-form` | `code-call-chain-workbench` / `call-chain-workbench-page` / `code-rpc-filter-bar` / `rpc-record-table` / `rpc-row-` / `live-rpc-filter-form` |
| 杂项：录制默认名兜底 `'traffic'`、进程匹配占位符 `re:.*traffic-gen.*` | `'rpc'`、`re:.*load-gen.*` |
| 路由 `/debug`（独立与 `MODULE_BASE_PATH` 双模）及全部 `navigate('/debug…')` 深链 | `/call-chains` |

### 3.7 明确保留清单
1. GORM `db.Transaction` 与一切数据库事务措辞；
2. `exchange_type`、`ExchangeAssembler` 及已中性的 `*record_id*` 字段；
3. `RecordingSession`、`/record` 页面路径与 `/api/recording-sessions` 资源；
4. L0 目录中表达带宽 / 字节量的「流量」（如「大流量 Tracepoint」）；
5. 已冻结的历史 ADR / 作战卡正文，以及 ADR-04 / ADR-13 / ADR-25 的**文件名**（避免链接失效）。

---

## 4. 否决的备选方案
| 方案 | 否决理由 |
| :--- | :--- |
| 只改 UI 文案，代码与表名保留 `traffic` | 前后端术语长期分裂；新人在 UI、API、表名之间来回切换说法；系统尚未上线，此时彻底改名的代价最低 |
| 全部改称「契约调用」 | `MNG`、`RSP_ORPHAN`、`REQ_ONLY` 与未归因调用并非契约事实，会夸大归因结果 |
| `ExchangeRecord` | 「Exchange」是组装器内部的技术术语，用户无感知；保留为 `exchange_type` 字段即可 |
| `CallRecord` / `RPCRecord` | 已统一决策采用 `RpcRecord`，与仓内既有 `Rpc*` 风格一致，保证中英文检索一一对应 |
| 保留「事务」 | 与数据库事务同词双义，且调用链不具备原子性语义 |
| 保留旧 API / 旧路由兼容垫片 | 无外部调用方与存量用户，垫片只会成为永久技术债（同 ADR-20 §4.2） |

---

## 5. 干净切换策略

### 5.1 数据库一次性清库重建（不写入启动代码）
不做在线 `RENAME` 迁移，不在 `models.SetupWithDB` 中加入任何 `DROP` 旧名逻辑。由于约束 `chk_contract_pdep_source` 与旧 `contract_traffic_records` 会以同名形式残留在既有库中，**本地开发库与 `TEST_DB_DSN` 物理测试库均须**在切换前执行以下一次性脚本（沉淀到 `docs/06-ops/01-verification-and-deployment-guide.md`），然后启动一次服务（或运行测试），由 `SetupWithDB` 从零重建，再执行 `make reset-db` 恢复内置规则：

```sql
-- ADR-33 一次性清库：删除全部 contract_* 物理表（含分区母表与子分区），保留平台共享表 users / departments / sys_audit_logs
DO $$ DECLARE r record; BEGIN
  FOR r IN SELECT tablename FROM pg_tables WHERE schemaname = 'public' AND tablename LIKE 'contract\_%' LOOP
    EXECUTE format('DROP TABLE IF EXISTS %I CASCADE', r.tablename);
  END LOOP;
END $$;
DROP SEQUENCE IF EXISTS contract_traffic_records_id_seq;
```

### 5.2 零兼容垫片
旧 HTTP 路由、SSE 事件名、前端 `/traffic` 与 `/debug` 深链、配置键、枚举值一律直接切换，不保留别名、重定向或双读逻辑。

### 5.3 历史文档冻结
- `ADR-01` ~ `ADR-32` 与 `docs/04-tasks/02` ~ `51` 属于工程演进历史快照，**不回改正文**；只在直接受影响的 `ADR-04`、`ADR-07`、`ADR-12`、`ADR-13`、`ADR-25`、`ADR-30`、`ADR-32` 顶部元数据区各追加一行：`> 术语演进：本文中的「流量记录 / contract_traffic_records / 事务」已由 ADR-33 统一更名为「RPC 记录 / contract_rpc_records / 调用链」。`
- 全部改动收口于**活跃基线文档**：`README.md`、`AGENTS.md`（§1.1 术语边界表追加本 ADR 用词铁律，§2 红线 3 改为 `contract_rpc_records`）、`docs/README.md`、`docs/00-prompt/*`、`docs/01-features/*`、`docs/02-design/*`、`docs/03-api/*`、`docs/04-tasks/01-roadmap.md`、`docs/06-ops/*`、`demo/README.md`、`demo/docs/*`；新增作战卡 `docs/04-tasks/52-m50-rpc-record-and-call-chain-terminology.md`。

---

## 6. 实施路线与验收门禁（`M50`）

### 6.1 替换顺序（从长到短、精确边界、逐处核对）
1. `contract_traffic_records`（含 `_y`、`_id_seq`）➔ `contract_rpc_records`；
2. `TrafficRecordSummary`、`TrafficRecordListQuery`、`TrafficRecordTable` 等长符号 ➔ 对应 `RpcRecord*`，最后处理 `TrafficRecord` ➔ `RpcRecord`；
3. `traffic-records`、`sample_traffic_record_id`、`traffic_retention_days`、`recent_traffic_count`、`TRAFFIC_OBSERVED`、`STAGE2_TRAFFIC`、`traffic.preview` / `traffic.persisted`、`idx_contract_tr_` / `chk_contract_tr_`；
4. 业务 `Transaction*` 符号与 `/transactions` 路由（逐个核对，排除 GORM `db.Transaction`）；
5. 其余 `traffic` 标识（§3.5、§3.6）；
6. 文件 / 目录 `git mv`；
7. 中文措辞按 §2.3 词典精确替换。

### 6.2 分阶段计划
1. **阶段一：后端与数据库**——完成 §3.2 ~ §3.5，`go build ./... && go vet ./...` 通过；
2. **阶段二：前端**——完成 §3.1、§3.6，`make lint` 与 `cd frontend && npm test` 通过；
3. **阶段三：文档**——按 §5.3 更新活跃文档、追加历史 ADR 演进提示、新增 M50 作战卡，并在路线图与特性矩阵登记版本；
4. **阶段四：门禁验证与交付**——执行 §6.3 全部门禁，按 §5.1 重建本地库与测试库后跑通全量测试，提交并推送。

### 6.3 残留归零门禁（Definition of Done）
```bash
# 门禁 1：英文 traffic 标识归零（排除冻结历史文档、本 ADR、M50 作战卡及 ADR-04/13/25 文件名链接），输出必须为 0 行
git grep -n -i traffic -- . \
  ':!docs/05-adr/[0-2]*' ':!docs/05-adr/3[0-3]-*' \
  ':!docs/04-tasks/0[2-9]-*' ':!docs/04-tasks/[1-4][0-9]-*' ':!docs/04-tasks/5[0-2]-*' \
  | grep -v -E '04-traffic-storage-partitioning|13-traffic-debug-tree|25-noise-service-filtering-and-traffic-denoising'

# 门禁 2：L1 及以上范围中文「流量」归零，输出必须为 0 行
git grep -n "流量" -- frontend/src handlers models internal/server cmd ':!cmd/agent' scripts e2e_scenarios_test.go \
  README.md AGENTS.md demo docs/README.md docs/00-prompt docs/01-features docs/03-api docs/04-tasks/01-roadmap.md docs/06-ops \
  docs/02-design/01-system-architecture.md docs/02-design/03-architecture-elements-and-topology.md \
  docs/02-design/04-control-plane-and-web-console.md docs/02-design/05-database-schema.md \
  docs/02-design/06-agent-observability-and-self-healing-design.md
# 人工复核：以下 L0 范围的残留命中必须全部是字节 / 带宽语义
git grep -n "流量" -- pkg internal/agent cmd/agent docs/02-design/02-data-plane-and-cros-rpc-engine.md docs/07-references

# 门禁 3：业务语义「事务」归零
git grep -n "事务" -- frontend/src                                    # 必须 0 行
git grep -n -E "Transaction(Tree|Sequence|CallTree|List)|BuildTransaction|SessionTransaction|getTransaction|/transactions" -- '*.go' '*.ts' '*.tsx'   # 必须 0 行
git grep -n -E "事务(分析|调用树|调用层级|闭包|树|重放|链|卡片|下游)|根事务|笔事务|入口事务|单事务|实测事务|跨事务|前序事务|依赖事务|选定事务" -- . \
  ':!docs/05-adr/[0-2]*' ':!docs/05-adr/3[0-3]-*' ':!docs/04-tasks/0[2-9]-*' ':!docs/04-tasks/[1-4][0-9]-*' ':!docs/04-tasks/5[0-2]-*'   # 必须 0 行

# 门禁 4：前端旧深链归零
git grep -n -E "['\"\`]/debug|/contract/debug" -- frontend/src handlers   # 必须 0 行

# 门禁 5：构建与测试
TEST_DB_DSN="host=127.0.0.1 port=5432 user=postgres password=PWD dbname=postgres sslmode=disable" make test
make lint
make build && make clean
```

---

## 7. 风险评估
| 风险 | 影响 | 缓解措施 |
| :--- | :--- | :--- |
| 旧库同名约束 `chk_contract_pdep_source` 残留 | 写入 `RPC_OBSERVED` 违反 CHECK，测试大面积失败 | 本地库与 `TEST_DB_DSN` 库均先执行 §5.1 清库脚本 |
| 对「事务」「流量」全局盲替换 | 误伤数据库事务措辞与 L0 合法用法 | 只按 §2.3 词典精确替换，并对门禁 2、3 做人工复核 |
| SSE 事件名前后端不同步 | 实时跟流预览失效 | 前后端同一提交切换；验收时实测录制页实时预览 |
| `/debug` 深链遗漏 | 页面 404 或白屏 | 执行门禁 4，并更新 `MenuAndLegacyRoutes` 测试 |
| ADR 文件名被替换 | 历史链接失效 | 冻结 ADR-04/13/25 文件名，门禁 1 白名单过滤 |
| 大规模重命名引发分支冲突 | 合并困难 | M50 一次性闭环交付，期间不并行其他特性分支 |
| `RpcRecord` 与 Go 首字母缩写惯例（`RPC`）不一致 | 风格争议 | 当前 `make test` 仅启用 `go vet`、未启用 ST1003；全仓统一 `Rpc` 以保证检索一致 |

---

## 8. 变更记录 (Changelog)
| 版本 | 日期 | 说明 |
| :--- | :--- | :--- |
| v1.1.0 | 2026-11-29 | **M50 实施归档**：全仓完成 `RpcRecord` / `CallChain` 术语正名、表/API/SSE/前端路由干净切换、本地库清库重建及 §6.3 五道验收门禁 |
| v1.0.0 | 2026-11-29 | 初稿定稿：确立 L0/L1/L2/链路层四层术语模型、`RpcRecord` 与「调用链」命名、全维度映射、干净切换策略与 M50 残留归零门禁 |
