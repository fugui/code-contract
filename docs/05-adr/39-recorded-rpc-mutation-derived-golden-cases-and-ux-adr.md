# ADR-39：基于录制 RPC 请求的 Schema 约束变异、派生黄金用例与双栏交互工坊架构决策

- **文档编号**：`39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md`
- **文档版本**：`v0.2.0`
- **日期**：`2026-12-09`
- **决策状态**：`Accepted`
- **关联交付记录**　[M67～M69](../04-tasks/02-archive/11-m67-m69-mutation.md#m67)
- **关联特性**：`F-14`（双层语义比对）、`F-25`（黄金契约套件）、`F-27`（CI/CD 回归门禁）、`F-33`（CSG 服务发现与仿真重放）
- **关联设计**：[`01-system-architecture.md`](../02-design/01-system-architecture.md)、[`02-data-plane-and-cros-rpc-engine.md`](../02-design/02-data-plane-and-cros-rpc-engine.md)、[`04-control-plane-and-web-console.md`](../02-design/04-control-plane-and-web-console.md)、[`05-database-schema.md`](../02-design/05-database-schema.md)、[`01-http-api-contract.md`](../03-api/01-http-api-contract.md)
- **演进关系**：
  - **衔接 [`ADR-06`](./06-proto-schema-repository-and-field-inspection-adr.md)**：复用后端反射产出的 `OperationSchemaTreeDTO` / `ProtoFieldNodeDTO` 字段字典树（含类型、基数、嵌套结构、注释及忽略路径），扩展枚举值、`oneof` 分组、`map` 键值类型及 proto2/proto3 存在性元数据，驱动前端强约束编辑表单；
  - **演进 [`ADR-14`](./14-governance-dashboard-golden-suite-and-ci-gate-adr.md)**：在保持 `contract_golden_suite_items` 自包含快照架构与公私域/大盘防污染红线的前提下，引入 `RECORDED`（原生录制）与 `MUTATED`（派生变异）双血缘建模、草稿态隔离（`DRAFT`）以及双轨测试预言机（试跑定基线 / 轻量声明式断言）；
  - **延续 [`ADR-21`](./21-csg-aware-agent-service-discovery-and-replay-mock-adr.md) 与 [`ADR-31`](./31-rpc-replay-end-to-end-audit-and-production-readiness-adr.md)**：严格遵循 `ScopedMockMatcher` 分层匹配、`HealSingleResponseFrame` 协议头自愈及 `MOCK_MISS` 严禁外泄至真实下游的 Fail-Closed 数据面安全红线；明确 `CSGStrategy` 仅控制 CSG 控制面仿真策略（四模下出站均受 `EgressProxy` 沙箱接管）；打通 Agent + Server 双端 `strict_mock_match` 闭环；
  - **遵循 [`ADR-33`](./33-rpc-record-and-call-chain-terminology-unification-adr.md)**：全篇统一使用「RPC 记录 (`RpcRecord`)」「调用链」「调用闭包」「重放」术语，「事务」仅指数据库 ACID 事务；
  - **遵循 [`ADR-34`](./34-runtime-service-instance-naming-convention-adr.md)**：按 `(service_name, operation)` 反查 Schema 时，必须经 `Registry.LookupOperationForProduct` 兼容运行期 `<ShortServiceName>-<InstanceName>` 与包限定名映射，严禁按后缀倒序猜测契约；
  - **衔接 [`ADR-36`](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md)、[`ADR-37`](./37-tenant-environment-binding-and-live-dial-target-adr.md) 与 [`ADR-38`](./38-proto-ownership-materialization-and-automated-topology-adr.md)**：所有读写、试跑、固化及权限判定严格遵守 `product_id` 隔离、`AgentEnvironmentSelect` / `AmbiguousTargetCandidatePicker` 同构路由，以及基于 `ArchProcessID` 绑定模块/子系统负责人的 RBAC 校验。

### 修订记录

| 版本 | 日期 | 修订说明 |
| :--- | :--- | :--- |
| `v0.1.0` | `2026-12-09` | 初稿：论证在已录制 RPC 请求及黄金契约上进行 Protobuf 约束参数加工的合理性与三大工程陷阱，提出 Copy-on-Write 种子派生、Schema 强约束编解码、双轨预言机、下游 `ScopedMocks` 变异、`DRAFT` 隔离及双栏「用例变异工坊」设计思路。 |
| `v0.2.0` | `2026-12-09` | **设计与实施准入定稿版**：<br>1. **修正架构误区**：澄清 `PASSTHROUGH` 并非下游“联调透传”，所有 `CSGStrategy` 下出站连接均由 `EgressProxy` 执行 Fail-Closed `REPLAY_MOCK` 拦截；将 `MOCK_MISS` 闭环收敛为“一键合成离线 Mock 规则”+“引导常规录制工作台”；<br>2. **补全 CROS 协议重封包规范**：修正“帧长校验和”误述（`CommHead` 无校验和），给出 `RebuildReqFrame`、`RebuildRspFrame`（含 V1~V4 `StatusCode` 布局与多分片收敛）及 `SynthesizeMockPair` 的精确字节规范与前置拒收错误码；<br>3. **明确 `protojson` 与边界类型契约**：对齐全仓 `UseProtoNames: true` + `DiscardUnknown: false`，规范 64 位整型精度、`ENUM`/`BYTES`/深层截断子树/Well-Known Types 及 `422` 字段级校验返回体；<br>4. **打通 `strict_mock_match` 双端防护**：扩展 `agentproto.ReplayIngressItem`、`ScopedMockMatcher` 与 `buildSuiteExecReq`（移除混池 `EgressMocks` 污染），并在服务端 `evaluateReplayItemForProduct` 增加旧版 Agent 兜底降级；<br>5. **补齐试跑指纹防篡改与 `RediffTask` 兼容**：增加 `req_fingerprint` 校验固化一致性，规范 `mutate-debug` 异步生命周期与 `ASSERTION_ONLY` 重算路径；<br>6. **规范化 `ASSERTION_ONLY` 断言引擎**：确立内置不可移除的 Schema 解码底线（Rule #0）及「字段类型 × 操作符」合法性矩阵；<br>7. **补全引导/Schema API 与全栈 6 处 `DRAFT` 隔离检查点**，并将原 Q1/Q2/Q3 收口为正式决策 `D6`/`D4`/`D7`。 |

---

## 1. 背景、诉求评估、现状缺口与否决方案

### 1.1 诉求合理性与技术可行性

在基于录制与重放的契约回归体系中，业务研发与测试人员希望：**以已录制的 RPC 请求（包括已沉淀入库的黄金契约用例）为起点，对其中的请求参数进行加工微调（例如将 `amount` 从 `100` 改为 `-1`、切换枚举值、清空数组或填入边界字符），在确保仍严格符合 Protobuf 约束的前提下生成新的黄金测试用例，从而扩大异常分支与边界场景的业务覆盖率。**

经过全链路架构评估，**该诉求完全合理，且是平台从“主干冒烟回归”迈向“高业务覆盖率质量防线”的关键能力**：

1. **真实录制的天然局限（Happy Path Bias）**：现网或联调期采集到的 `RpcRecord` 绝大多数集中于正常成功路径。边界值（负数、零值、极值）、非法枚举、风控拒绝或空列表等防御性分支，仅靠人工操作业务界面去“凑录制”不仅成本极高，部分分支甚至无法通过前端常规交互触发。
2. **种子派生（Seed & Mutate）的高 ROI**：DOPHI `CROS RPC` 报文包含变长协议头（24B `CommHead`、160B~256B+ `ReqHead` V1~V5 及对齐扩展头 `ExtendHead`）和深层嵌套 Protobuf 载荷，从零手工构造二进制帧几乎不可行。以真实录制报文作为“种子（Seed）”仅修改少量业务字段，既能继承合法协议头与上下文，又能低成本裂变高价值边界用例。
3. **本仓技术底座已具备核心拼图**：平台已有 `internal/server/decoder`（`Registry`、`OperationSchemaTreeDTO`）、`pkg/crosrpc`（`ParsePacket`、`ValidateCommHead`、`LookupRspLayout`）、`pkg/replay`（`ScopedMockMatcher`、`HealSingleResponseFrame`）及 `internal/server/diff`（`ReplayScheduler`、`DiffLayer1Header`、`DiffLayer2ProtoSemantic`），可组装出 **“拆包解码 → Schema 强约束编辑 → `dynamicpb` 严格重编码 → CROS 帧重封包 → 同构试跑 → 双轨定基线”** 完整闭环。

### 1.2 为何不能“原地改参直接重放”：三大核心工程陷阱

1. **陷阱一：测试预言机（Test Oracle / 预期基线）失效**
   - 现有 [`GoldenSuiteItem`](../../models/golden_suite.go#L48-L69) 之所以能“零人工写断言”，前提是成对冻结了录制时刻的 `RawReqPacket` 与 `RawRspPacket` / `BaselineStatus`。
   - 一旦入参从 `100` 改为 `-1`，被测服务可能返回错误码（如 `StatusCode = 4001`）及错误体，原 `RawRspPacket` 立即作废。缺乏“试跑定基线”或“声明式断言”机制，必然导致必挂用例。
2. **陷阱二：下游 `ScopedMocks` 闭环失配与“假通过”风险**
   - 根据 [`ScopedMockMatcher`](../../pkg/replay/matcher.go#L111-L147) 的分层匹配设计，离线重放时优先按 `exactMap`（`Service + Operation + ReqPayloadSHA256`）命中，未命中则退化为 `seqQueue`（顺序队列 `SCOPED_SEQ_HIT`），再未命中还会穿透至 `globalFallback`（`GLOBAL_FALLBACK_HIT`）。
   - 入参篡改后下游存在三种分化：
     - **情形 A（前置校验拦截）**：被测进程在参数校验阶段即返回，不触发下游 RPC，纯离线稳定可测；
     - **情形 B（参数透传下游导致静默假绿）**：入参变化导致下游出站载荷 SHA-256 改变，`exactMap` 必然 Miss；若静默退化为 `SCOPED_SEQ_HIT` 或 `GLOBAL_FALLBACK_HIT`，会把旧入参对应的成功下游响应喂给本次错误入参请求，制造**虚假通过（False Positive）**；
     - **情形 C（走入新代码分支触发 `MOCK_MISS`）**：入参触发了录制期未调用的新下游接口，离线沙箱遵循 Fail-Closed 原则阻断并返回 `MOCK_MISS`。
3. **陷阱三：观测事实污染与二进制帧格式破坏**
   - `contract_rpc_records` 是客观观测事实账本，原地篡改会破坏审计可信度；
   - 套件内若不区分原生录制用例与派生用例、或允许未验证的自动裂变草稿直接进入 `CI_GATE`，会直接污染 CI 阻断可信度与健康指数；
   - 若直接篡改字节流或 JSON 而未经 `dynamicpb` 编码与 `CommHead.Length` 重算，会破坏 CROS RPC 帧边界导致对端解析失败或连接重置。

### 1.3 现状工程缺口清点（Codebase Gap Audit）

对照仓库当前实现，落实本能力需同步填平以下 8 项具体工程缺口（`G-01 ~ G-08`）：

| 缺口编号 | 现状代码位置 | 现状局限与根因 | 本 ADR 解决策略 |
| :--- | :--- | :--- | :--- |
| **`G-01`** | [`models/golden_suite.go`](../../models/golden_suite.go#L48-L94) | `GoldenSuiteItem` 无血缘（`RECORDED`/`MUTATED`）、无状态（`ACTIVE`/`DRAFT`/`DISABLED`）、无校验模式（`BASELINE_DIFF`/`ASSERTION_ONLY`）与严格 Mock 开关字段 | `D1`、`D3`、`D4`、`D5` 及 §3.1 增量表结构与 DTO 同步透出 |
| **`G-02`** | [`internal/server/decoder/schema_tree.go`](../../internal/server/decoder/schema_tree.go#L14-L34) | `ProtoFieldNodeDTO` 仅导出 `kind`/`typeName`/`isMap`，缺少枚举值列表、`oneof` 互斥组、`map` 键值类型及 proto2/proto3 存在性标记，前端无法渲染下拉、互斥单选与精度校验 | §3.3 扩展 `ProtoFieldNodeDTO` 反射元数据（保持 camelCase + snake_case 双命名兼容） |
| **`G-03`** | [`internal/server/decoder/registry.go`](../../internal/server/decoder/registry.go#L1947-L2016)<br>[`pkg/crosrpc/`](../../pkg/crosrpc/) | 仅有二进制解码至 JSON（`DecodePayloadToJSONForProduct`）与帧解析（`ParsePacket`），缺少“JSON → `dynamicpb` 严格编码 + CROS 请求/应答/Mock 合成重封包”能力 | `D2` 确立 `EncodeJSONToProtoPayload`、`RebuildReqFrame`、`RebuildRspFrame` 与 `SynthesizeMockPair` |
| **`G-04`** | [`internal/server/diff/scheduler.go`](../../internal/server/diff/scheduler.go#L131-L528)<br>[`handlers/replay_handler.go`](../../handlers/replay_handler.go#L133-L237) | `CreateAndExecuteTask` 强依赖 `session_id` + 数据库 `RpcRecord`，且从 DB 读取原始 `RawReqPacket`，不支持临时编辑后的请求帧与临时覆写 `ScopedMocks` 试跑 | §4 新增 `POST /api/replay-tasks/mutate-debug`（异步任务 + 指纹固化，复用 `ReplayScheduler` 租约与 CSG 管线） |
| **`G-05`** | [`pkg/agentproto/protocol.go`](../../pkg/agentproto/protocol.go#L244-L247)<br>[`pkg/replay/matcher.go`](../../pkg/replay/matcher.go#L111-L160)<br>[`internal/server/diff/scheduler.go`](../../internal/server/diff/scheduler.go#L1526-L1604) | `ReplayIngressItem` 无 `strict_mock_match`；`ScopedMockMatcher` 仅靠 `exactMap -> seqQueue -> globalFallback` 无条件降级；`buildSuiteExecReq` 还会把每条 `ScopedMocks` 塞进兼容字段 `EgressMocks`，被 Agent 注入 `globalFallback` 造成跨用例污染 | `D4` 打通 `StrictMockMatch` 双端传递、`buildSuiteExecReq` 停止混入 `EgressMocks`，并在 `evaluateReplayItemForProduct` 增加服务端兜底降级 |
| **`G-06`** | [`internal/server/diff/evaluate.go`](../../internal/server/diff/evaluate.go#L215-L300)<br>[`internal/server/diff/scheduler.go`](../../internal/server/diff/scheduler.go#L763-L908) | `evaluateReplayItemForProduct` 与 `RediffTask` 均假定必有 `expectedRsp` 帧并强执行 `DiffLayer1Header` + `DiffLayer2ProtoSemantic`，对 `ASSERTION_ONLY`（无基线应答帧）会直接误判失败 | `D3` 在执行评估与 `RediffTask` 中按 `verification_mode` 双轨分流，并持久化 `assertion_results` |
| **`G-07`** | [`handlers/gate_handler.go`](../../handlers/gate_handler.go#L321-L329)<br>[`overview.go`](../../internal/server/dashboard/overview.go#L619-L633)<br>[`catalog.go`](../../internal/server/topology/catalog.go#L1118-L1127) | `ExecuteGoldenSuite*`、`EvaluateGate`、`overview.go`、`catalog.go` 与 `GoldenSuite.ItemCount` 均按 `suite_id` 全量计入 `GoldenSuiteItem`，缺少 `item_status = 'ACTIVE'` 过滤，若引入 `DRAFT` 将直接污染门禁与大盘指标 | `D5` 显式锁定全栈 6 处 `item_status = 'ACTIVE'` 过滤检查点 |
| **`G-08`** | [`handlers/golden_suite_handler.go`](../../handlers/golden_suite_handler.go#L362-L370)<br>[`handlers/routes.go`](../../handlers/routes.go#L362-L370) | 套件写操作路由挂在 `prodAdmin` 下或缺少细粒度模块负责人校验；无按 `(service_name, operation)` 反查 Schema 树及无 `suite_id` 预览接口 | §4 定义独立预览/引导路由、`D6` 确立 `DRAFT` 开放与 `ACTIVE` 负责人级 RBAC 边界 |

### 1.4 否决方案永久记录（Rejected Alternatives）

| 被否决方案 | 否决理由 |
| :--- | :--- |
| **`R1`：允许就地修改 `RpcRecord.RawReqPacket` 或 `RECORDED` 黄金用例二进制帧** | 破坏 `contract_rpc_records` 观测账本与原生基线不可变性；使 CI 门禁无法区分“被测代码退化”与“人为改坏样本”。 |
| **`R2`：在 `mutate-debug` 中提供“绕过 `EgressProxy` 直连真实下游的联调透传模式”** | 违背 `ADR-21`/`ADR-31` 数据面核心安全红线：只要目标进程存在已 Arm 的 eBPF 拦截或 Mock 配置，所有回放均必须 Fail-Closed 禁绝 `MOCK_MISS` 外泄污染真实下游；真实下游交互只能通过常规录制获取。 |
| **`R3`：跳过 Protobuf 编译校验，允许前端提交任意 JSON 或手写 Hex 字节发包** | 无法保证线网二进制与 `.proto` 契约一致，且 `map`/64 位整型/枚举/未知字段极易静默丢数或引发服务反序列化崩溃。 |
| **`R4`：将未验证的自动边界裂变用例直接存为 `ACTIVE` 或允许无试跑保存 `BASELINE_DIFF`** | 必然向 `CI_GATE` 注入大量“预期缺失/必挂”噪音，导致门禁公信力崩塌与大盘健康分失真。 |

---

## 2. 架构决策细则（Decision Details）

为系统性解决三大陷阱与 `G-01 ~ G-08` 缺口，确立以下七项核心架构决策（`D1 ~ D7`）：

### D1：观测事实不可变 + Copy-on-Write 种子派生模型

1. **原始记录与原生用例双只读**：
   - `contract_rpc_records` 及其原始二进制帧永久只读；
   - `contract_golden_suite_items` 中 `origin_type = 'RECORDED'` 的原生录制用例，其 `RawReqPacket`、`RawRspPacket`、`BaselineStatus`、`ScopedMocks` 保持只读，仅允许维护 `Name`、`OrderNo` 与 `MaskRulesJSON`。
2. **显式血缘与结构化变更摘要**：
   - 派生用例标记为 `origin_type = 'MUTATED'`，保留弱引用 `source_session_id`、`source_record_id` 与自关联弱外键 `parent_item_id`（`ON DELETE SET NULL`，父用例被删除后派生用例仍自包含完整 `RawReqPacket`/`ScopedMocks`，绝不失效）；
   - 结构化持久化 `mutation_patch_json`（`[]MutationPatch`），精确记录入参（`REQ`）及下游 Mock（`MOCK_RSP`）的变更路径、动作、原值与新值摘要，用于列表胶囊展示、保存前复核与二次编辑回显。
3. **并发序号防冲突**：
   - 任何向既有套件新增 `GoldenSuiteItem` 的写操作（包括 `CurateGoldenSuite` 与派生保存）必须在数据库事务内对目标 `GoldenSuite` 行执行 `SELECT ... FOR UPDATE` 行锁后计算 `MAX(order_no) + 1`，消除并发写入触犯 `uk_contract_golden_item_order` 唯一索引冲突的风险。

### D2：Protobuf Schema 强约束编解码与 CROS 帧无损重封包

所有参数加工必须通过后端权威编解码与二进制重封包流水线，前端仅做 UX 辅助校验，**权威校验与封包唯一归口服务端**：

```mermaid
flowchart LR
    SEED["只读种子来源\n(RpcRecord 或 GoldenSuiteItem)"] -->|"1. 加载上下文与 Schema 树"| CTX["DecodePayload + OperationSchemaTreeDTO\n(标注未知字段/Schema漂移)"]
    CTX -->|"2. 左栏结构化编辑"| EDIT["Proto 表单树 / JSON 视图\n(UseProtoNames: true)"]
    EDIT -->|"3. 无副作用预览校验"| ENC["protojson.Unmarshal (DiscardUnknown: false)\n-> proto.Marshal -> RebuildReqFrame"]
    ENC -->|"4. 右栏 SINGLE_DEBUG 试跑"| DBG["ReplayScheduler 异步调度\n(EgressProxy REPLAY_MOCK + CSGStrategy)"]
    DBG -->|"5a. 采纳真实响应"| BASE["校验 req_fingerprint 一致\n固化 RawActualPacket (BASELINE_DIFF)"]
    DBG -->|"5b. 编写轻量规则"| ASSERT["校验 Output Schema + 规则合法性\n(ASSERTION_ONLY)"]
    BASE --> SAVE["落库派生黄金用例\n(origin_type = MUTATED)"]
    ASSERT --> SAVE
```

1. **规范 JSON 编解码契约（与 `internal/server/decoder/registry.go` 100% 对齐）**：
   - **字段键名统一**：沿用 `registry.go` 当前 `protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: false}` 规范，前后端统一使用 `.proto` 原始蛇形字段名（对应 `ProtoFieldNodeDTO.Name`、`FieldDiff.FieldPath`），避免 `jsonName` 驼峰混用导致路径对齐失效；
   - **严格反序列化**：服务端使用 `protojson.UnmarshalOptions{DiscardUnknown: false, AllowPartial: false}` 反序列化为 `dynamicpb.Message(op.ReqDesc)`（若编辑下游 Mock 响应则使用对应下游方法的 `op.RspDesc`），拒绝未知字段、非法枚举名、类型不匹配及数值溢出，再执行 `proto.Marshal` 输出规范 Protobuf 载荷；
   - **边界类型约定**：
     - 64 位整型（`INT64`/`UINT64`/`SINT64`/`FIXED64`/`SFIXED64`）：`protojson` 序列化与提交统一使用十进制字符串（如 `"9007199254740993"`），前端使用 `BigInt` 校验有符号 `[-2^63, 2^63-1]` 与无符号 `[0, 2^64-1]` 范围，彻底规避 JS `Number.MAX_SAFE_INTEGER` 精度截断；
     - `ENUM`：在 `protojson` 中使用枚举成员名称（如 `"CURRENCY_CNY"`），前端下拉同时展示 `Name (Number)` 及注释；
     - `BYTES`：采用标准 Base64 编码，前端提供「Base64 / UTF-8 文本」辅助切换（写入时自动转 Base64）；
     - `IsTruncated`（深度达 `MaxFieldTreeDepth = 12`）与 Google Well-Known Types（`Any`/`Struct`/`Timestamp`/`Duration`）：左栏表单提供行内 JSON 子编辑器回退；
     - **种子未知字段提示**：若原种子 `RawReqPacket` 反序列化后 `len(msg.GetUnknown()) > 0`，上下文引导接口返回 `seed_has_unknown_fields: true`，在工坊顶部提示“种子报文包含当前 `.pb` 未定义字段，重新编码将丢弃未知字段”。
2. **CROS RPC 二进制帧重封包权威规范（`pkg/crosrpc`）**：
   - **明确协议事实**：经核查 [`comm_head.go`](../../pkg/crosrpc/comm_head.go#L10-L47)，24 字节 `CommHead` **不包含校验和（Checksum/CRC）字段**，由 `Magic[7]`（`"CSE.TCP"`）、`TransportProto`（1B）、`SNO`（8B）、`Length`（4B）、`HeadLen`（2B）、`MsgType`（1B）、`IsPacked`（1B）组成。
   - **`RebuildReqFrame(seedRawReq []byte, newPayload []byte, newSNO uint64, refreshSendTime bool) ([]byte, error)`**：
     1. 通过 `crosrpc.ParsePacket(seedRawReq)` 校验源帧非截断（`!parsed.IsTruncated`）且 `Comm.MsgType == crosrpc.MsgTypeReq`；
     2. 计算新载荷长度 `len(newPayload)`，校验 `uint64(parsed.Comm.HeadLen) + uint64(len(newPayload)) <= uint64(crosrpc.MaxPayloadLen) + uint64(parsed.Comm.HeadLen)`（否则返回 `422 PAYLOAD_TOO_LARGE`）；
     3. 原样拷贝源帧头部切片 `[0 : 24+int(parsed.Comm.HeadLen)]`（完整保留 `ReqHead` V1~V5 及所有 8 字节对齐 `ExtendHeads`）；
     4. 覆写 `CommHead`：`Length = uint32(parsed.Comm.HeadLen) + uint32(len(newPayload))`（偏移 `16:20` 大端）；若 `newSNO > 0` 则覆写 `SNO`（偏移 `8:16` 大端）；
     5. 若 `refreshSendTime == true` 且 `ReqHead` 为 V05+（`ReqHeadLen >= 256`），刷新偏移 `24+248 : 24+256` 的 `SendTimeStamp`；
     6. 拼接 `newPayload`，对结果帧再次执行 `crosrpc.ParsePacket` 与 `crosrpc.ValidateCommHead` 自检。
   - **`RebuildRspFrame(seedRawRsp []byte, newStatusCode uint64, newPayload []byte) ([]byte, error)`（用于下游 Mock 应答编辑）**：
     1. 若原 Mock 响应包含多段分片（`SplitFrames` > 1 且含 `MsgTypeRspSeg`），取终结帧（`MsgTypeRsp`）的 `24+HeadLen` 头部作为模板；
     2. 通过 `crosrpc.LookupRspLayout(rspSessionLen)` 查表定位 V1(156B)/V2(164B)/V3(188B)/V4(200B) 布局：V1~V3 将 `uint32(newStatusCode)` 写入会话头偏移 `4:8`（若状态码溢出 `uint32` 返回 `422`），V4 将 `uint64(newStatusCode)` 写入 `layout.StatusCode64Offset`（`184:192`）；
     3. 将 `CommHead.MsgType` 置为 `crosrpc.MsgTypeRsp (3)`、将 `RspHead.RspMsgNo`（`layout.RspMsgNoOffset`）清零（单帧收敛），重算 `CommHead.Length = uint32(HeadLen) + uint32(len(newPayload))` 并拼接 `newPayload`。
   - **`SynthesizeMockPair(serviceName, operation string, reqPayload, rspPayload []byte, statusCode uint64) (agentproto.MockRuleDownstream, error)`（用于红标 `MOCK_MISS` 一键补录新离线 Mock）**：
     1. 构造最小合法 `CommHead(24B)` + `ReqHead V1(160B)`（`MsgStructVer=1`, `ReqHeadLen=160`, `ServiceName` 64B, `Operation` 64B, `ReqType=ReqTypeSync`, `TransportProto=TransportTCP`, `IsPacked=1`）+ `reqPayload`；
     2. 构造最小合法 `CommHead(24B)` + `RspHead V4(200B)`（支持完整 64 位 `statusCode`）+ `rspPayload`；
     3. 经 `crosrpc.ParsePacket` 双帧校验通过后封装为 `agentproto.MockRuleDownstream`，确保可直接被 `ScopedMockMatcher.RegisterScopedDownstreamRule` 与 `HealSingleResponseFrame` 消费。
3. **前置拒收条件（Fail-Fast `422`）**：
   - 源请求帧为截断帧（`IsTruncated == true`）→ `422 SEED_FRAME_TRUNCATED`；
   - 源请求帧非 `MsgTypeReq`（如 TLS 帧 `MsgTypeTLSReq`）→ `422 UNSUPPORTED_MSG_TYPE`；
   - 目标方法为客户端/服务端流式接口（`ClientStreaming || ServerStreaming`）→ `422 STREAMING_UNSUPPORTED`；
   - 目标方法无生效 Protobuf `ReqDesc`（编辑态）或 `RspDesc`（`ASSERTION_ONLY` / 响应 Mock 编辑）→ `422 SCHEMA_NOT_FOUND`；
   - 单向请求 `ReqTypeOneway`（无响应语义）→ Phase 1 暂不支持派生（`422 ONEWAY_MUTATION_UNSUPPORTED`）。

### D3：双轨测试预言机（Test Oracle）与评估/Rediff 兼容机制

派生用例创建与更新时必须二选一指定 `verification_mode`：

1. **`BASELINE_DIFF`（试跑定基线，Run-to-Capture —— 默认推荐）**：
   - 改参后必须先经 `POST /api/replay-tasks/mutate-debug` 执行一次试跑；
   - 服务端在 `contract_replay_items` 持久化本次试跑的 `req_fingerprint = SHA-256(mutatedReqPayload || 0x00 || canonicalScopedMocksDigest)`；
   - 用户确认采纳并提交 `adopted_replay_item_id` 时，服务端执行 4 项强制一致性校验（任一失败返 `422`）：
     1. 目标 `ReplayItem` 归属当前 `product_id` 且调用者有权读取对应 `ReplayTask`（Anti-IDOR）；
     2. `ResultStatus == 'PASS'` 且 `len(RawActualPacket) > 0`；
     3. `ServiceName`、`Operation` 与 `Task.ArchProcessID` 与种子及目标套件完全一致；
     4. `ReplayItem.ReqFingerprint` 与本次待保存的规范载荷 + `ScopedMocks` 摘要完全一致（彻底杜绝前端修改入参后仍强绑旧试跑结果）；
   - 校验通过后，服务端将 `RawActualPacket` 深拷贝至 `GoldenSuiteItem.RawRspPacket`，同步计算 `RspSegCount = max(1, len(crosrpc.SplitFrames(RawActualPacket)))` 与 `BaselineStatus = ActualStatus`。后续回归完全复用 `DiffLayer1Header` + `DiffLayer2ProtoSemantic` 及 `MaskRulesJSON`。
2. **`ASSERTION_ONLY`（声明式轻量断言模式 —— 面向大量报错/边界场景）**：
   - 不要求录制/保存 `RawRspPacket`（存空非 nil 切片 `[]byte{}` 满足现有 `bytea NOT NULL` 约束）；
   - **Rule #0（内置不可移除底线）**：实际应答包必须非空、通过 `crosrpc.ParsePacket` 解析且对合并后的 Protobuf 载荷执行 `proto.Unmarshal(payload, dynamicpb.NewMessage(op.RspDesc))` 成功（不依赖规则列表配置，强制执行）；
   - **规则列表 `assertion_rules_json`（保存期至少 1 条且全量路径/类型合法）**：
     - `AssertionRule.Target` 限定为 `STATUS_CODE` | `RSP_FIELD`；
     - 服务端保存时自动归一化剥离可选 `rsp.` 前缀，并校验 `Path` 在 `op.RspDesc` 中真实存在且「字段类型 × 操作符」组合合法（不合法返 `422`）；
     - 64 位整型采用精确 `int64/uint64` 解析比较（零 `float64` 精度丢失）；`ENUM` 支持按枚举名或整数值比较；`EXISTS`/`NOT_EXISTS` 基于 `protoreflect.Message.Has(fd)` 判断（proto3 隐式标量字段非空存在性需标注提示，explicit `optional` 与 `message` 字段精确支持）；`REGEX` 使用 Go 标准 `regexp`（RE2 线性时间引擎，禁止回溯炸弹，且限制模式长度 `<= 256` 字符）。
3. **试跑阶段 Diff 语义与 `RediffTask` 双轨分流**：
   - 在 `SINGLE_DEBUG`（`mutate-debug`）试跑时，收到合法 `RawActualPacket` 且无 `MOCK_MISS`/`TIMEOUT`/`ERROR` 时，`ReplayItem.ResultStatus` 必须记为 **`PASS`**（即使与原种子响应不同）；与原种子响应的 `FieldDiffs` 仅作为非阻断参考信息返回供 UI「与原基线 Diff」页签对比，避免阻断后续 `BASELINE_DIFF` 采纳；
   - `ReplayScheduler.RediffTask`（`POST /api/replay-tasks/:id/rediff`）必须读取关联 `GoldenSuiteItem.VerificationMode`：若为 `ASSERTION_ONLY`，跳过对空 `RawRspPacket` 调用 `DiffLayer1Header`，改为重新执行 Rule #0 + `assertion_rules_json` 评估，并同步刷新 `contract_replay_items.assertion_results`。

#### 声明式断言「字段类型 × 合法操作符」约束矩阵

| `Target` / `ProtoFieldKind` | 允许的 `Operator` | `Expected` 格式与比较语义 |
| :--- | :--- | :--- |
| `STATUS_CODE` | `EQ`, `NE`, `GT`, `GTE`, `LT`, `LTE`, `IN` | 无符号 64 位整数（或十进制字符串）及数组（`IN`） |
| `INT32` / `SINT32` / `INT64` / `SINT64` / `UINT32` / `UINT64` / `FLOAT` / `DOUBLE` | `EQ`, `NE`, `GT`, `GTE`, `LT`, `LTE`, `IN`, `EXISTS`, `NOT_EXISTS` | 精确整数/浮点比较（64 位用 `strconv.ParseInt`/`ParseUint`）；`EXISTS`/`NOT_EXISTS` 无需 `Expected` |
| `BOOL` | `EQ`, `NE`, `EXISTS`, `NOT_EXISTS` | `true` / `false` |
| `ENUM` | `EQ`, `NE`, `IN`, `EXISTS`, `NOT_EXISTS` | 枚举名（如 `"ORDER_REJECTED"`）或枚举数值 |
| `STRING` | `EQ`, `NE`, `CONTAINS`, `NOT_CONTAINS`, `PREFIX`, `REGEX`, `IN`, `EMPTY`, `NOT_EMPTY`, `EXISTS`, `NOT_EXISTS` | 字符串精确/子串/前缀/RE2 正则匹配；`EMPTY`/`NOT_EMPTY` 判定 `len(s) == 0` |
| `BYTES` | `LEN_EQ`, `LEN_GT`, `LEN_LT`, `EMPTY`, `NOT_EMPTY`, `EXISTS`, `NOT_EXISTS` | 字节长度整数比较或判空 |
| `REPEATED` / `MAP` | `LEN_EQ`, `LEN_GT`, `LEN_LT`, `EMPTY`, `NOT_EMPTY`, `CONTAINS` (仅基础元素列表) | 列表/映射元素个数比较或标量包含判定 |
| `MESSAGE` | `EXISTS`, `NOT_EXISTS` | 仅判断子消息是否显式设置（`m.Has(fd)`） |

### D4：下游 `ScopedMocks` 闭环、双端 `strict_mock_match` 防护与 `MOCK_MISS` 合规处置

1. **下游 Mock 响应同款变异能力**：
   - 派生用例允许基于同一套 `OperationSchemaTreeDTO` 表单编辑 `GoldenSuiteItem.ScopedMocks` 中的下游应答载荷与 `StatusCode`（服务端调用 `RebuildRspFrame` 无损重封包），并支持在 `ScopedMocks` 中追加新规则（服务端调用 `SynthesizeMockPair` 合成），实现纯离线“下游故障注入/降级覆盖”且 `exactMap` 100% 精确命中。
2. **修正 `buildSuiteExecReq` 跨用例混池污染与打通双端 `strict_mock_match`**：
   - **清理混池污染**：[`buildSuiteExecReq`](../../internal/server/diff/scheduler.go#L1526-L1540) 当前会把所有 `GoldenSuiteItem.ScopedMocks` 的 `RspPackets` 塞进旧兼容字段 `ExecuteReplayReq.EgressMocks`，Agent 收到后会全部注入 `matcher.globalFallback`（[`http_server.go#L1012-L1030`](../../internal/agent/server/http_server.go#L1012-L1030)），导致甲用例的下游 Mock 泄漏给乙用例。修订后：只要 `len(scopedEgressMocks) > 0`，`buildSuiteExecReq` 与 `mutate-debug` 下发请求均**禁止填充 `EgressMocks` 与 `GlobalFallbackMocks`**，严格按 `RecordID`/`SuiteItemID` 作用域隔离；
   - **Agent 侧精确控制**：
     - `agentproto.ReplayIngressItem` 新增 `StrictMockMatch bool`（`json:"strict_mock_match,omitempty"`）；
     - `ScopedMockMatcher` 新增 `strictRecords map[uint64]bool` 与 `SetRecordStrictMatch(recordID uint64, strict bool)`；
     - 当 `m.strictRecords[m.activeRecordID] == true` 时，`matchInPool` 对局部池禁用 `seqQueue`（`ORDER_FALLBACK`），且**跳过 `m.globalFallback`**，精确哈希未命中即直接判定 `MOCK_MISS`；
   - **服务端告警与旧版 Agent 纵深兜底**：
     - 对 `origin_type = 'MUTATED'` 用例，只要 `MockTrace` 出现 `SCOPED_SEQ_HIT` 或 `GLOBAL_FALLBACK_HIT`，服务端均写入 `contract_replay_items.mock_match_warnings`（告警码 `SCOPED_SEQ_FALLBACK_ON_MUTATED` / `GLOBAL_FALLBACK_ON_MUTATED`）；
     - 若该用例配置了 `strict_mock_match = true`，即使旧版 Agent 未升级而返回了 `SCOPED_SEQ_HIT` 或 `GLOBAL_FALLBACK_HIT`，服务端 `evaluateReplayItemForProduct` 在检查 `MockTrace` 时执行 Fail-Closed 强降级，直接将该条目判定为 `ResultStatus = 'MOCK_MISS'`。
3. **`MOCK_MISS` 红标合规处置（绝不外泄真实下游）**：
   - **澄清架构事实**：`CSGStrategy`（`PASSTHROUGH | CLIENT_INJECT | PUB_STUB | MOCK_SERVER`）仅控制 **CSG 控制面寻址与仿真模式**；在所有 4 种策略下，只要进程受 eBPF 托管或携带 Mock，[`http_server.go#L898-L1048`](../../internal/agent/server/http_server.go#L898-L1048) 均将 `EgressProxy` 置于 `REPLAY_MOCK` 拦截态，严禁 `MOCK_MISS` 流出到真实下游。因此**不存在也绝不允许存在“在变异调试中关闭沙箱透传真实下游”的开关**。
   - **红标两步引导闭环**：
     1. **路径一（推荐 — 工坊内一键补录离线 Mock）**：针对红标报告中的缺失接口，点击 **「为该 MISS 接口合成离线 Mock」**，自动带入 `MockTrace` 捕获的 `(service_name, operation, dst_tag)`，在左栏 Tab 2 拉取该下游方法的 `OperationSchemaTreeDTO` 并通过 `SynthesizeMockPair` 生成一条可控离线 Mock 规则，立即重新试跑；
     2. **路径二（需真实下游实测响应时）**：引导至常规录制工作台（[`RecordingWorkbenchPage`](../../frontend/src/pages/RecordingWorkbenchPage/RecordingWorkbenchPage.tsx)）发起一次合规的带下游真实调用录制，再从新生成的 `RpcRecord` 纳管或派生。

### D5：草稿态隔离（`DRAFT`）与全栈 6 处门禁/大盘防污染检查点

1. **用例生命周期状态机**：为 `GoldenSuiteItem` 引入 `item_status`（`ACTIVE` | `DRAFT` | `DISABLED`）。人工在变异工坊完成验证/断言保存的用例默认为 `ACTIVE`（或可选存为 `DRAFT`）；Phase 3 自动批量生成的边界候选用例**默认强制置为 `DRAFT`**。
2. **全栈 6 处强制隔离检查点**（所有相关 SQL/GORM 查询均须显式附带 `item_status = 'ACTIVE'`）：
   1. [`internal/server/diff/scheduler.go`](../../internal/server/diff/scheduler.go#L1120-L1140)（`ExecuteGoldenSuiteWithOptions`）：仅加载 `item_status = 'ACTIVE'` 用例参与套件常规回归，若激活态用例数为 0 返回 `400`；
   2. [`internal/server/diff/scheduler.go`](../../internal/server/diff/scheduler.go#L1320-L1340)（`ExecuteGoldenSuiteSyncWithOptions`）：仅加载 `item_status = 'ACTIVE'` 用例参与 `CI_GATE` 同步门禁，**`DRAFT`/`DISABLED` 用例绝不触发 CI 阻断**；
   3. [`handlers/gate_handler.go`](../../handlers/gate_handler.go#L321-L329)（`EvaluateGate` 前置用例数量检查）：统计 `suite_id = ? AND item_status = 'ACTIVE'`，避免全草稿套件误过空套件检查或虚报阻断；
   4. [`internal/server/dashboard/overview.go`](../../internal/server/dashboard/overview.go#L619-L633)（大盘 `GoldenCoveredServices` 统计）：`JOIN` 条件中过滤 `i.item_status = 'ACTIVE'`（同时保持 `trigger_source IN ('GOLDEN_SUITE', 'CI_GATE')`，确保 `SINGLE_DEBUG` 试跑绝不污染 `RegressionSubScore`）；
   5. [`internal/server/topology/catalog.go`](../../internal/server/topology/catalog.go#L1118-L1127)（`aggregateCatalogGoldenCoverage`）：`WHERE` 条件过滤 `i.item_status = 'ACTIVE'`，防止未转正草稿虚增服务目录下的 `golden_item_count`；
   6. [`handlers/golden_suite_handler.go`](../../handlers/golden_suite_handler.go#L459-L463)（`GoldenSuite.ItemCount` 冗余维护）：`ItemCount` 仅统计 `item_status = 'ACTIVE'` 用例数；同时在 `GoldenSuiteDTO` 新增非持久化字段 `draft_item_count` 供列表展示待审阅草稿角标。

### D6：RBAC 权限边界与审计合规

沿用仓库既有的职责分离模式（[`handlers/proto_ownership_handler.go`](../../handlers/proto_ownership_handler.go#L151-L176) 与 `handlers/routes.go`）：

1. **探索、试跑与草稿编辑（开放给同产品认证研发/测试）**：
   - 调用只读引导/Schema 接口、`POST /api/mutation-workbench/preview`、`POST /api/replay-tasks/mutate-debug`，以及以 `item_status = 'DRAFT'` 创建/修改/删除个人草稿用例，对同 `product_id` 下已认证用户开放（仍受 `RecordingSession` `SHARED`/`PRIVATE` Anti-IDOR、目标 `Agent` `SHARED`/`PRIVATE` 权限及单机排他重放租约校验）。
2. **正式生效资产写入与转正（`ACTIVE` / `DISABLED` 限权管控）**：
   - 将派生用例保存为 `ACTIVE`、修改 `ACTIVE` 派生用例内容、或执行 `DRAFT -> ACTIVE` 批量转正，**仅限套件 `ArchProcessID` 关联模块/子系统的负责人（`topology.IsUserElementStakeholder(db, moduleOrSubsysID, userID, true)`）或 `contract_admin`（`isCurrentUserAdmin(uc)`）**；越权返回 `403 Forbidden`，并写入 `AuditLevelP2` 系统审计日志；
   - 上述权限策略在 `handlers/architecture_guard_test.go` 增补路由未登录 `401` 与越权 `403` 守卫测试。

### D7：Proto Schema 升级漂移检测与产品不实施红线（Out of Scope）

1. **Schema 升级漂移非阻断提示**：加载上下文时，后端比对 `mutation_patch_json` 中的 `field_path` 与最新生效的 `OperationSchemaTreeDTO`；若发现字段已重命名或删除，返回 `schema_drifted_paths` 并在工坊及套件详情页显示黄色弱提示（“契约字段已变更，建议重新编辑验证”）；已固化的 `RawReqPacket` 仍按原样参与确定性回归以暴露真实破坏性不兼容。
2. **永久不实施边界（Out of Scope）**：
   - **不做重型多步骤编排测试平台**：不引入跨接口变量提取（JSONPath/Regex 传递）、前置造数 SQL、循环/条件控制流脚本；
   - **不放开“未验证即沿用旧基线”**：修改入参后选择 `BASELINE_DIFF` 且无匹配 `req_fingerprint` 的有效试跑回执时，前后端均强制阻断保存；
   - **不提供绕过 Schema 的任意 Hex 改包入口**。

---

## 3. 数据模型与 Schema 演进设计

### 3.1 `contract_golden_suite_items` 增量字段（[`models/golden_suite.go`](../../models/golden_suite.go)）

所有增量列均带向后兼容默认值，存量已入库记录自动归类为 `RECORDED` + `ACTIVE` + `BASELINE_DIFF`：

| 列名 | 类型 / 约束 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `origin_type` | `varchar(16) NOT NULL` (`CHECK IN ('RECORDED','MUTATED')`) | `'RECORDED'` | 用例血缘类型：原生录制 vs 派生变异 |
| `item_status` | `varchar(16) NOT NULL` (`CHECK IN ('ACTIVE','DRAFT','DISABLED')`) | `'ACTIVE'` | 用例状态：`DRAFT`/`DISABLED` 不参与 `CI_GATE` 与标准回归 |
| `parent_item_id` | `bigint NULL` (`index`, `ON DELETE SET NULL`) | `NULL` | 克隆来源同套件 `GoldenSuiteItem.ID` 弱关联 |
| `mutation_patch_json` | `jsonb NOT NULL` | `'[]'` | `[]MutationPatch`：记录入参及下游 Mock 结构化变更摘要 |
| `verification_mode` | `varchar(24) NOT NULL` (`CHECK IN ('BASELINE_DIFF','ASSERTION_ONLY')`) | `'BASELINE_DIFF'` | 校验预言机模式：全量基线对比 vs 声明式轻量断言 |
| `assertion_rules_json` | `jsonb NOT NULL` | `'[]'` | `[]AssertionRule`：当 `verification_mode='ASSERTION_ONLY'` 时生效 |
| `strict_mock_match` | `boolean NOT NULL` | `false` | 为 `true` 时双端禁用 `seqQueue` 顺序兜底与全局兜底，仅允许精确载荷命中 |

> **`GoldenSuiteItemSummary` DTO 同步扩展**：必须在 [`models/golden_suite.go#L74-L94`](../../models/golden_suite.go#L74-L94) 的 `GoldenSuiteItemSummary` 与 `ToSummary()` 中同步透出上述 7 个字段（不透出 `raw_*_packet`），并同步更新前端 [`frontend/src/types/golden_suite.ts`](../../frontend/src/types/golden_suite.ts)。

#### 结构化 JSON 契约定义

```go
// MutationPatch 单字段变异摘要记录（用于列表胶囊、Diff 复核与二次编辑回显）
type MutationPatch struct {
	TargetScope string `json:"target_scope"`         // "REQ" | "MOCK_RSP"
	MockIndex   *int   `json:"mock_index,omitempty"` // TargetScope == "MOCK_RSP" 时对应 ScopedMocks 下标
	FieldPath   string `json:"field_path"`           // 规范 .proto 字段路径，如 "order.amount" 或 "items[0].sku_id"
	Action      string `json:"action"`               // "SET" | "ADD_ITEM" | "REMOVE_ITEM" | "CLEAR" | "ADD_MOCK"
	OldValue    any    `json:"old_value,omitempty"`  // 原值快照（64位整型按字符串存）
	NewValue    any    `json:"new_value,omitempty"`  // 新值快照
}

// AssertionRule 声明式轻量断言规则（Rule #0 Schema 合法性由引擎内置强制执行，不在此表列举）
type AssertionRule struct {
	Target   string `json:"target"`             // "STATUS_CODE" | "RSP_FIELD"
	Path     string `json:"path,omitempty"`     // Target == "RSP_FIELD" 时的规范响应字段路径，如 "err_msg"
	Operator string `json:"operator"`           // "EQ" | "NE" | "GT" | "GTE" | "LT" | "LTE" | "IN" | "CONTAINS" | "NOT_CONTAINS" | "PREFIX" | "REGEX" | "LEN_EQ" | "LEN_GT" | "LEN_LT" | "EMPTY" | "NOT_EMPTY" | "EXISTS" | "NOT_EXISTS"
	Expected any    `json:"expected,omitempty"` // 期望比较值（64位整型支持字符串/数值）
}
```

### 3.2 `contract_replay_items` 增量字段（[`models/replay.go`](../../models/replay.go)）

| 列名 | 类型 / 约束 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `req_fingerprint` | `varchar(64) NOT NULL` | `''` | 请求+Mock 组合 SHA-256 指纹，用于 `BASELINE_DIFF` 采纳保存防篡改核验 |
| `verification_mode` | `varchar(24) NOT NULL` | `'BASELINE_DIFF'` | 快照记录本次评估采用的预言机模式 |
| `assertion_results` | `jsonb NOT NULL` | `'[]'` | `[]AssertionEvalResult`：含 Rule #0 及逐条声明式规则的 `passed`/`actual`/`reason` |
| `mock_match_warnings` | `jsonb NOT NULL` | `'[]'` | `[]MockMatchWarning`：如 `SCOPED_SEQ_FALLBACK_ON_MUTATED`、`GLOBAL_FALLBACK_ON_MUTATED` |

### 3.3 `agentproto.ReplayIngressItem` 增量字段（[`pkg/agentproto/protocol.go`](../../pkg/agentproto/protocol.go#L243-L247)）

| 字段 | 类型 | JSON Tag | 说明 |
| :--- | :--- | :--- | :--- |
| `StrictMockMatch` | `bool` | `strict_mock_match,omitempty` | 为 `true` 时通知 Agent `ScopedMockMatcher` 对该 `RecordID` 禁用顺序兜底与全局兜底 |

### 3.4 `ProtoFieldNodeDTO` 增量元数据（[`internal/server/decoder/schema_tree.go`](../../internal/server/decoder/schema_tree.go#L14-L34)）

严格遵循现有 `schema_tree.go` 的 **camelCase + snake_case 双字段透出惯例**（对应 [`frontend/src/types/schema_tree.ts`](../../frontend/src/types/schema_tree.ts)）：

| 字段（Camel / Snake） | 类型 | 说明 |
| :--- | :--- | :--- |
| `enumValues` / `enum_values` | `[]ProtoEnumValueDTO` | 当 `kind == "ENUM"` 时返回全部枚举项 `{name, number, comments}` |
| `oneofGroup` / `oneof_group` | `string` | 所属 `oneof` 分组名称（排除 proto3 synthetic oneof），驱动互斥单选与自动清理 |
| `mapKeyKind` / `map_key_kind` | `string` | `isMap == true` 时的键类型（`STRING`/`INT32`/`INT64` 等） |
| `mapValueKind` / `map_value_kind` | `string` | `isMap == true` 时的值类型 |
| `mapValueEnumValues` / `map_value_enum_values` | `[]ProtoEnumValueDTO` | 当 `map` 值为枚举时返回合法枚举列表 |
| `protoSyntax` / `proto_syntax` | `string` | `"proto2"` 或 `"proto3"` |
| `isExplicitOptional` / `is_explicit_optional` | `bool` | 是否具备显式存在性跟踪（影响 `EXISTS` 语义及表单清空行为） |

---

## 4. 控制面 API 契约与权限/租约边界

所有新增/扩展端点均挂载于认证 + 产品上下文分组（[`handlers/routes.go`](../../handlers/routes.go) `prod` 组），统一校验 `product_id`、`SHARED`/`PRIVATE` Anti-IDOR（越权返 `403`）及 Agent 单机排他租约（争抢返 `409`）。

### 4.1 工坊引导与 Schema 查询（只读）

| 方法与路径 | 定位与职责 | 核心出参与边界 |
| :--- | :--- | :--- |
| `GET /api/rpc-records/:id/mutation-context` | **入口 A 工坊初始化上下文** | 校验 `RecordingSession` 归属与权限；仅放行 `INGRESS` 且 `IsReplayable && !IsTruncated` 记录；返回 `seed_meta`、`req_payload_json`（`UseProtoNames: true`）、`rsp_payload_json`、`baseline_status`、`req_head_summary`、`scoped_mocks`（含解码后下游 `rsp_payload_json` 与 `status_code`）、`schema_tree`（`OperationSchemaTreeDTO`）、`seed_has_unknown_fields`、`eligible`（含不适用原因码）。 |
| `GET /api/golden-suites/:id/items/:itemId/mutation-context` | **入口 B 克隆或二次编辑上下文** | 基于套件自包含快照解码，不回查 `contract_rpc_records`（免疫 30 天分区清理）；额外返回 `item_summary`、`mutation_patch_json`、`verification_mode`、`assertion_rules_json`、`strict_mock_match`、`schema_drifted_paths`（`D7`）。 |
| `GET /api/proto-operations/schema-tree/by-method?service_name=...&operation=...` | **按方法名反查 Schema 树** | 经 `Registry.LookupOperationForProduct` 按 `ADR-34` 规则解析运行期服务名，用于红标 `MOCK_MISS` 一键补录下游 Mock 时按需加载下游方法 `OperationSchemaTreeDTO`。 |

### 4.2 预览校验、单包试跑与固化落库

| 方法与路径 | 定位与职责 | 核心校验与安全边界 |
| :--- | :--- | :--- |
| `POST /api/mutation-workbench/preview` | **无副作用 Schema 校验与重封包预览**（解耦套件 ID，入口 A/B 通用） | 传入 `{source_type: "RECORD" \| "SUITE_ITEM", source_id, req_payload_json, scoped_mock_overrides?}`；执行 `protojson.Unmarshal` + `RebuildReqFrame` + `RebuildRspFrame`/`SynthesizeMockPair`；成功返 `200`（`req_payload_bytes`, `req_payload_sha256`, `req_fingerprint`, `mutation_patches`）；类型/枚举/溢出非法返 `422` + `field_errors: []FieldValidationError{field_path, code, message}`。 |
| `POST /api/replay-tasks/mutate-debug` | **变异载荷单包异步试跑（`TriggerSource = 'SINGLE_DEBUG'`）** | 传入 `{source_type, source_id, target_process_id, csg_strategy, csg_addr?, explicit_dial_addr?, strict_dial_target?, req_payload_json, scoped_mock_overrides?, strict_mock_match?, timeout_ms?}`。服务端完成 Schema 校验与重封包后，创建 `ReplayTask`（`TriggerSource='SINGLE_DEBUG'`）并立即返回 **`201 Created`**；前端复用既有 SSE（`/api/events`）+ 轮询（`GET /api/replay-tasks/:id` & `items`）获取结果，支持 `POST /api/replay-tasks/:id/cancel` 取消；复用 `409 AMBIGUOUS_TARGET`/`DIAL_TARGET_DRIFT`/`PROCESS_NOT_ARMED` 及 `422 CSG_DATAPLANE_MESH_UNSUPPORTED` 处理；`ReplayItem` 写入 `req_fingerprint` 并附带参考性“与原基线 Diff”。 |
| `POST /api/golden-suites/mutate` | **固化保存新派生黄金用例**（支持入口 A 新建/追加套件 & 入口 B 套件内克隆） | 接收 `{suite_id?, new_suite?, source_type, source_id, name, item_status?, verification_mode, adopted_replay_item_id?, assertion_rules_json?, req_payload_json, scoped_mock_overrides?, strict_mock_match?, mask_rules_json?}`。执行 `D3` 指纹强校验（`BASELINE_DIFF` 无匹配有效试跑返回 `422`）及 `D6` RBAC 校验（`ACTIVE` 需负责人/管理员权限，越权返 `403`）；在套件行锁下分配 `order_no` 并更新 `item_count`。 |
| `PUT /api/golden-suites/:id/items/:itemId/mutation` | **二次编辑已有派生用例** | 仅允许 `origin_type = 'MUTATED'`（对 `RECORDED` 强制返 `403/422`）；同样执行 `D3` 指纹校验与 `D6` RBAC 校验。 |

### 4.3 批量边界草稿与转正（Phase 3）

| 方法与路径 | 定位与职责 | 核心校验与安全边界 |
| :--- | :--- | :--- |
| `POST /api/golden-suites/:id/items/:itemId/generate-drafts` | **批量生成边界草稿** | 依据 `OperationSchemaTreeDTO` 分析整型边界与当前套件尚未覆盖的枚举值，批量创建 `item_status = 'DRAFT'`、默认带 `ASSERTION_ONLY`（或待定基线占位标记）的草稿用例；同步返回生成清单。 |
| `POST /api/golden-suites/:id/execute-drafts` | **一键批量试跑草稿** | 仅筛选套件内指定 `item_ids`（`item_status = 'DRAFT'`）下发异步重放任务，**`TriggerSource` 强制设为 `'SINGLE_DEBUG'`**，确保绝不计入大盘健康分与门禁统计。 |
| `PATCH /api/golden-suites/:id/items/batch-status` | **草稿批量转正/停用** | 支持将选定草稿流转为 `ACTIVE` / `DISABLED`；转正为 `ACTIVE` 时执行 `D3` 完整性检查（不允许无基线且无断言的半成品转正，返 `422`）与 `D6` 负责人/管理员 RBAC 校验（越权返 `403`）。 |

---

## 5. 用户界面与交互设计规范（UI/UX Specification）

UI 设计遵循 **“长在现有工作流中，而非割裂造包页”** 与 **“30 秒内完成改参 → 试跑 → 定基线”** 原则，严格使用 `@code/common` `Drawer`/`Modal` 组件（满足 `check-overlay-guard` 零原生弹窗要求），并遵守 `check-terminology-guard`（ADR-33）及 `check-module-route-guard` 门禁。

### 5.1 两大原生入口

1. **入口 A（调用链工作台 — 发现即派生）**：在 [`CallChainWorkbenchPage`](../../frontend/src/pages/CallChainWorkbenchPage/CallChainWorkbenchPage.tsx) 单条 `INGRESS` `RpcRecord` 操作栏及 [`SinglePacketReplayDrawer`](../../frontend/src/pages/CallChainWorkbenchPage/SinglePacketReplayDrawer.tsx) 内，与「单包调试」「纳管为黄金用例」并列提供 **「变异调试」** 入口。
2. **入口 B（黄金套件详情 — 套件内裂变与二次编辑）**：在 [`GoldenSuiteDetailDrawer`](../../frontend/src/pages/GoldenSuitesWorkbenchPage/GoldenSuiteDetailDrawer.tsx) 的用例操作栏中，为所有用例提供 **「克隆并变异」** 入口，为 `MUTATED` 用例额外提供 **「编辑变异」** 入口（Phase 3 增加 **「⚡ 批量生成边界草稿」** 与草稿页签）。

### 5.2 核心界面：双栏「用例变异工坊」抽屉（`CaseMutationWorkbenchDrawer`）

采用宽抽屉（`@code/common` `Drawer`，宽度 `min(94vw, 1320px)`）左右分栏布局，左栏无错改参，右栏实时试跑、观测下游与定基线：

```text
+------------------------------------------------------------------------------+
| [派生变异] CreateOrder - 负数金额校验     血缘: 派生自 #1042 (原录制只读)    |
| Service: OrderService / CreateOrder · Schema v12   [▶ 试跑验证] [✓ 采纳保存] |
+--------------------------------------+---------------------------------------+
| 左栏 (55%)：参数加工区                | 右栏 (45%)：试跑验证 & 验收定基线区   |
|                                      |                                       |
| [入参编辑(已改2)] [下游Mock(3)] [头]  | 靶点进程: [order-svc @ dev-01 ▼]      |
| 视图: [表单树] [JSON]  🔍 搜索字段    | CSG策略:  [PASSTHROUGH ▼] 环境: [..]  |
| [✓] 仅看已修改字段                    +---------------------------------------+
|                                      | -- 试跑结果 (SINGLE_DEBUG 沙箱) --    |
| ▼ order (OrderInfo)                  | Status: 4001 (原基线 0) · 12ms        |
|   │ user_id  uint64  用户ID          | [✓ 符合 Protobuf Schema]              |
|   │   [ 8839201 ]                    | [● 未调用下游：前置校验直接拦截]      |
| ┃ │ amount   int32   下单金额(分) ⚡  |                                       |
| ┃ │   [ -1        ]  原:100 -> -1 ↺  | [新响应 JSON] [与原基线Diff] [Mock]   |
| ┃ │ currency enum    币种            | {                                     |
| ┃ │   [ CNY (1) ▼ ]  原:USD -> CNY ↺ |   "err_code": 4001,                   |
|   │ tags     repeated<string> [+新增] |   "err_msg": "amount must > 0"        |
|   │   ["vip"] [×]  [清空]            | }                                     |
|                                      +---------------------------------------+
|                                      | -- 保存后的验收方式 (Oracle) --       |
|                                      | (•) 全量基线对比（采纳本次响应为基线）|
|                                      | ( ) 仅声明式断言（适合异常/错误码）   |
|                                      |     Status [EQ] [4001]                |
|                                      |     err_msg [CONTAINS] [amount]       |
+--------------------------------------+---------------------------------------+
```

### 5.3 左栏：Proto Schema 强约束编辑体验

1. **按 Protobuf 类型渲染防呆控件**：
   - `INT32 / INT64 / UINT32 / UINT64 / SINT* / FLOAT / DOUBLE`：数值输入框配合实时范围校验（向 `uint32` 输入 `-1` 即时标红并阻塞提交）；64 位整型基于 `BigInt` 与字符串精准传输；
   - `ENUM`：下拉选择器展示 `Name (Number)` 及注释，彻底杜绝非法枚举值；
   - `BOOL`：切换开关；`ONEOF`：单选分组切换，选定某分支时自动折叠并清空同组其他互斥字段；
   - `REPEATED / MAP`：支持行内 `+ 新增一项`、单项移除、一键 `[清空]`；`MAP` 键支持重复键即时拦截；
   - `BYTES`：支持 Base64 / UTF-8 预览切换；`IsTruncated` 深层结构与 Well-Known Types 回退行内 JSON 子编辑器。
2. **业务快捷边界芯片（`⚡`）**：按类型一键填入常用边界值（如 `0`/`-1`/`Int32Max`/`UInt32Max`/`""`/超长串/`[]`）。
3. **Dirty Tracking 与双视图同步**：变更字段高亮色条 + Inline 变更胶囊（`原: 100 -> -1`）+ 单字段还原按钮 `↺`；支持按字段名/注释搜索与「仅看已修改字段」复核；「表单树 / JSON（`UseProtoNames: true`）」双向同步并实时展示后端 `422` `FieldValidationError` 行内红标。
4. **Tab 2「下游 Mock 覆写」**：展示既有 `ScopedMocks` 清单，展开单条即可用同一套 Protobuf 表单修改下游 `StatusCode` 与应答 Payload，并支持点击「+ 新增离线 Mock」按需合成新下游应答规则；提供 `[✓] 严格 Mock 匹配 (禁止顺序兜底)` 开关（`strict_mock_match`）。
5. **Tab 3「协议头（只读）」**：只读展示原 CROS `CommHead` / `ReqHead` / `ExtendHead` 核心字段，注明重封包时自动处理 `Length` 与 `SNO`。

### 5.4 右栏：试跑闭环、三色 Mock 状态与防呆门禁

1. **全量复用现有选靶与报告组件**：
   - 靶点选择复用 [`AgentEnvironmentSelect`](../../frontend/src/components/AgentEnvironmentSelect.tsx) 与 [`AmbiguousTargetCandidatePicker`](../../frontend/src/components/AmbiguousTargetCandidatePicker.tsx)，提供真实四模 `CSGStrategy`（`PASSTHROUGH | CLIENT_INJECT | PUB_STUB | MOCK_SERVER`）选择；
   - 响应差异与下游追踪复用 [`ProtoFieldDiffTable`](../../frontend/src/pages/ReplayWorkbenchPage/ReplayReportDrawer/ProtoFieldDiffTable.tsx) 与 [`MockHitMissTimeline`](../../frontend/src/pages/ReplayWorkbenchPage/ReplayReportDrawer/MockHitMissTimeline.tsx)。
2. **关键交互防呆**：当左栏入参或下游 Mock 存在相对于最近一次 `PASS` 试跑结果的未验证变更（即本地未对齐 `req_fingerprint`）、且右栏验收方式选为 `BASELINE_DIFF` 时，顶部 **「采纳保存」按钮强制置灰禁用**，并明确提示：*“请求或下游 Mock 已变更，请先点击「试跑验证」确认新响应，或切换为「仅声明式断言」模式”*。
3. **下游命中三色状态提示**：
   - **🟢 绿标（前置拦截 / 精确命中）**：`未触发下游调用` 或 `全部精确命中 SCOPED_HIT`，可放心纯离线回归；
   - **🟡 黄标（顺序/全局兜底提醒）**：命中 `SCOPED_SEQ_HIT` 或 `GLOBAL_FALLBACK_HIT`，高亮提示“下游请求载荷已随入参变化，当前返回的是顺序兜底旧响应，建议在「下游 Mock」Tab 同步调整或开启严格匹配”；
   - **🔴 红标（触发 `MOCK_MISS`）**：沙箱已 Fail-Closed 拦截（绝不外泄真实下游），提供 **「为该 MISS 接口合成离线 Mock」** 一键动作（直接跳至 Tab 2 填入该接口 Schema 表单），或引导至录制工作台获取真实调用序列。

### 5.5 资产列表与重放报告的可视化区分

1. **黄金套件详情抽屉（`GoldenSuiteDetailDrawer`）**：支持「生效用例 (`ACTIVE`)」与「草稿箱 (`DRAFT`)」分签或过滤，采用**父子缩进树 + 变更摘要胶囊**展示血缘，显示 `[派生变异]` / `[基线]` / `[断言]` / `[严格Mock]` / `[草稿]` 标签；原生 `RECORDED` 保持只读，`MUTATED` 支持二次编辑与（权限内）转正/停用；入口 A 保存支持选择既有套件或行内创建新套件。
2. **重放报告抽屉（[`ReplayReportDrawer`](../../frontend/src/pages/ReplayWorkbenchPage/ReplayReportDrawer/ReplayReportDrawer.tsx)）**：明细行展示来源与预言机模式徽标；`ASSERTION_ONLY` 用例展开优先展示 Rule #0（Schema 解码校验）及逐条声明式规则结果（`assertion_results`）；存在 `mock_match_warnings` 时置顶显示黄标 Warning。

---

## 6. 代码改动影响面清单与门禁合规要求

### 6.1 后端 & 共享协议文件清单

| 层级 | 文件路径 | 核心改动内容 |
| :--- | :--- | :--- |
| **数据模型** | [`models/golden_suite.go`](../../models/golden_suite.go)<br>[`models/replay.go`](../../models/replay.go) | 增补 `GoldenSuiteItem` / `GoldenSuiteItemSummary` / `ReplayItem` 增量列、`MutationPatch`/`AssertionRule`/`AssertionEvalResult`/`MockMatchWarning` 结构体与常量 |
| **CROS 封包** | `pkg/crosrpc/rebuilder.go`（新增） | 实现 `RebuildReqFrame`、`RebuildRspFrame`、`SynthesizeMockPair` 与单测 |
| **Agent 协议与匹配** | [`pkg/agentproto/protocol.go`](../../pkg/agentproto/protocol.go)<br>[`pkg/replay/matcher.go`](../../pkg/replay/matcher.go)<br>[`pkg/replay/executor.go`](../../pkg/replay/executor.go)<br>[`internal/agent/server/http_server.go`](../../internal/agent/server/http_server.go) | `ReplayIngressItem.StrictMockMatch`；`ScopedMockMatcher` 按 `RecordID` 禁用 `seqQueue` 与 `globalFallback`；Agent 路由注册 `strictRecords` |
| **Decoder 编解码与树** | [`internal/server/decoder/schema_tree.go`](../../internal/server/decoder/schema_tree.go)<br>[`internal/server/decoder/registry.go`](../../internal/server/decoder/registry.go) | 扩展 `ProtoFieldNodeDTO` 元数据；新增 `EncodeJSONToProtoPayload`（`DiscardUnknown: false`）、未知字段检测与字段级 `422` 错误映射 |
| **断言与调度引擎** | `internal/server/diff/assertion.go`（新增）<br>[`internal/server/diff/evaluate.go`](../../internal/server/diff/evaluate.go)<br>[`internal/server/diff/scheduler.go`](../../internal/server/diff/scheduler.go) | 声明式断言校验与评估引擎（含 Rule #0）；`MutateDebug` 调度；`buildSuiteExecReq` 停止混入 `EgressMocks`；双轨评估与 `RediffTask` 适配；6 处 `item_status = 'ACTIVE'` 检查点（含 `gate_handler.go`、`overview.go`、`catalog.go`） |
| **HTTP 路由与守卫** | [`handlers/routes.go`](../../handlers/routes.go)<br>[`handlers/golden_suite_handler.go`](../../handlers/golden_suite_handler.go)<br>[`handlers/replay_handler.go`](../../handlers/replay_handler.go)<br>[`handlers/proto_handler.go`](../../handlers/proto_handler.go)<br>[`handlers/rpc_record_handler.go`](../../handlers/rpc_record_handler.go)<br>[`handlers/architecture_guard_test.go`](../../handlers/architecture_guard_test.go) | 注册 §4 全部新路由；实现上下文引导、预览、试跑、固化、二次编辑、批量草稿与转正 handler；`D6` 模块负责人/管理员 RBAC 校验与审计；补充 `TestArchitectureGuard_RBACAndRouteHygiene` 守卫用例 |

### 6.2 前端文件清单

| 目录 | 文件路径 | 核心改动内容 |
| :--- | :--- | :--- |
| **类型与 API** | [`frontend/src/types/golden_suite.ts`](../../frontend/src/types/golden_suite.ts)<br>[`frontend/src/types/schema_tree.ts`](../../frontend/src/types/schema_tree.ts)<br>[`frontend/src/types/replay.ts`](../../frontend/src/types/replay.ts)<br>[`frontend/src/api/golden_suite.ts`](../../frontend/src/api/golden_suite.ts)<br>[`frontend/src/api/replay.ts`](../../frontend/src/api/replay.ts)<br>[`frontend/src/api/schema.ts`](../../frontend/src/api/schema.ts) | 同步增量 DTO 字段与 §4 API 封装 |
| **变异工坊组件** | `frontend/src/components/CaseMutationWorkbench/`（新增目录） | `CaseMutationWorkbenchDrawer.tsx`、`ProtoFormFieldEditor.tsx`（含类型控件、边界芯片、`oneof`/`map`/64 位整型）、`ScopedMockEditorTab.tsx`、`AssertionRuleBuilder.tsx` |
| **既有页面集成** | [`CallChainWorkbenchPage`](../../frontend/src/pages/CallChainWorkbenchPage/CallChainWorkbenchPage.tsx) / [`SinglePacketReplayDrawer`](../../frontend/src/pages/CallChainWorkbenchPage/SinglePacketReplayDrawer.tsx)<br>[`GoldenSuiteDetailDrawer`](../../frontend/src/pages/GoldenSuitesWorkbenchPage/GoldenSuiteDetailDrawer.tsx)<br>[`ReplayReportDrawer`](../../frontend/src/pages/ReplayWorkbenchPage/ReplayReportDrawer/ReplayReportDrawer.tsx) | 接入「变异调试」「克隆并变异」「编辑变异」入口；展示父子血缘与变更胶囊；展示 `ASSERTION_ONLY` 逐条结果与 `mock_match_warnings`；Phase 3 增加批量生成边界草稿 `Modal` |

### 6.3 自动化门禁合规要求

实施期间与合并前必须确保以下全部仓级自动化门禁通过：
- `make lint-arch`（含 `TestAgentDependencies`、`TestArchitectureGuard`、`check-terminology-guard.mjs` ADR-33 术语检查、`check-module-route-guard.mjs` 微前端路由前缀检查）；
- `make lint`（含 `tsc`、`eslint`、`check-overlay-guard.mjs` 禁止原生 `alert/confirm/prompt` 检查）；
- `make test-unit` 与 `TEST_DB_DSN=... make test`（物理隔离库全量测试）。

---

## 7. 分阶段演进路线图与验收标准（Roadmap & AC）

| 阶段 | 核心交付范围 | 可测试验收标准（AC） |
| :--- | :--- | :--- |
| **Phase 1（MVP 最小闭环）** | ① `GoldenSuiteItem` / `ReplayItem` 增量列及 `ProtoFieldNodeDTO` 枚举/`oneof`/`map` 元数据扩展；<br>② `pkg/crosrpc` `RebuildReqFrame` + `decoder` `protojson` 严格编码校验；<br>③ `mutation-context` / `by-method` / `preview` / `mutate-debug` / `mutate` / `mutation` API 及 `D6` RBAC；<br>④ 双栏 `CaseMutationWorkbenchDrawer`（表单树 + JSON 双视图、试跑定基线、`req_fingerprint` 校验）与入口 A/B 集成；<br>⑤ 套件列表父子缩进与来源徽标。 | 1. 向 `uint32` 传 `-1`、非法枚举或未知字段，`preview`/`mutate-debug` 均返回 `422` 含精确 `field_path`；合法值重封包后能通过 `crosrpc.ParsePacket` 与 `ValidateCommHead`；<br>2. 改参后未试跑或改参后未重跑，以 `BASELINE_DIFF` 保存强制返回 `422`；试跑 `PASS` 采纳后 `RawActualPacket` 固化成功，离线套件重放稳定 `PASS`；<br>3. 源 `RpcRecord` 与父 `RECORDED` 用例字节 100% 不变；非负责人以 `ACTIVE` 保存返 `403`。 |
| **Phase 2（断言 + 下游 Mock 变异 + 双端严格匹配）** | ① `ASSERTION_ONLY` 校验/评估引擎（含 Rule #0 与全部操作符矩阵）及 `RediffTask` 双轨适配；<br>② `RebuildRspFrame` + `SynthesizeMockPair` 与左栏 Tab 2「下游 Mock 覆写/合成」；<br>③ `agentproto.ReplayIngressItem.StrictMockMatch` + `ScopedMockMatcher` 双端防护 + `buildSuiteExecReq` 去混池 + `mock_match_warnings` 告警与 `ReplayReportDrawer` 展示。 | 1. `ASSERTION_ONLY` 用例不存 `RawRspPacket` 可稳定回归；篡改响应二进制导致解码失败时 Rule #0 必拦（`FAILED`）；`RediffTask` 可重算断言结果；<br>2. 修改下游 Mock 错误码可纯离线覆盖本服务降级分支；红标 `MOCK_MISS` 可在 Tab 2 一键合成离线 Mock 后跑通，全程零真实下游外泄；<br>3. 触发 `SCOPED_SEQ_HIT` 报告必现告警；开启 `strict_mock_match` 后双端均严格转报 `MOCK_MISS`。 |
| **Phase 3（`DRAFT` 草稿隔离 + 覆盖率批量裂变）** | ① 全栈 6 处 `item_status = 'ACTIVE'` 过滤检查点（调度器、CI 门禁、大盘、目录、套件计数）；<br>② `generate-drafts`、`execute-drafts`（`TriggerSource = 'SINGLE_DEBUG'`）及 `batch-status` 接口；<br>③ 批量边界/未覆盖枚举生成弹窗与草稿批量试跑转正工作流。 | 1. 套件含 `DRAFT` 用例时，`CI_GATE`、标准回归、大盘健康分与服务目录计数均 100% 排除 `DRAFT`；<br>2. 批量试跑草稿记录 `TriggerSource = 'SINGLE_DEBUG'` 不影响健康分；仅负责人/管理员可将达标草稿转为 `ACTIVE`。 |

---

## 8. 风险与缓解矩阵

| 风险项 | 影响面 | 缓解措施 |
| :--- | :--- | :--- |
| **旧版 Agent 尚未升级不支持 `StrictMockMatch`** | 开启 `strict_mock_match = true` 的变异用例在旧 Agent 上仍可能返回 `SCOPED_SEQ_HIT` | **服务端兜底**：`evaluateReplayItemForProduct` 在检查 `MockTrace` 时，只要发现 `strict_mock_match == true` 且命中 `SCOPED_SEQ_HIT`/`GLOBAL_FALLBACK_HIT`，强制 Fail-Closed 降级判定 `ResultStatus = 'MOCK_MISS'`。 |
| **派生用例批量增长导致套件耗时上升** | 过多异常用例拉长 `CI_GATE` 阻塞等待时间 | 批量裂变默认置 `DRAFT` 人工筛选后再转正；支持 `DISABLED` 停用冗余用例；大盘与门禁仅统计 `ACTIVE`。 |
| **前端对 64 位整型/深层嵌套/Map 序列化失真** | 提交错误数据类型引发反复 `422` | 左栏严格基于 `BigInt` 字符串处理 64 位整型；后端 `OperationSchemaTreeDTO` 返回 `mapKeyKind`/`mapValueKind`/`isTruncated` 驱动专属控件；统一使用 `UseProtoNames: true` 消除命名转换歧义。 |
| **动态路由/鉴权遗漏触发架构门禁或 IDOR** | 越权读写他人私有会话/Agent 或绕过产品隔离 | 所有新端点挂入 `prod` 产品上下文组并显式校验会话/Agent 归属、单机租约与 `D6` 负责人权限，同步覆盖 `TestArchitectureGuard_RBACAndRouteHygiene` 测试用例。 |
