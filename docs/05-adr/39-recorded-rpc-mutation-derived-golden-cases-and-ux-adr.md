# ADR-39：基于录制 RPC 请求的 Schema 约束变异、派生黄金用例与双栏交互工坊架构决策

- **文档编号**：`39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md`
- **文档版本**：`v0.1.0`
- **日期**：`2026-12-09`
- **状态**：📝 Proposed（草案待评审）
- **关联特性**：`F-14`（双层语义比对）、`F-25`（黄金契约套件）、`F-27`（CI/CD 回归门禁）、`F-33`（CSG 服务发现与仿真重放）
- **关联设计**：[`01-system-architecture.md`](../02-design/01-system-architecture.md)、[`04-control-plane-and-web-console.md`](../02-design/04-control-plane-and-web-console.md)、[`05-database-schema.md`](../02-design/05-database-schema.md)、[`01-http-api-contract.md`](../03-api/01-http-api-contract.md)
- **演进关系**：
  - **衔接 [`ADR-06`](./06-proto-schema-repository-and-field-inspection-adr.md)**：复用后端反射产出的 `OperationSchemaTreeDTO` / `ProtoFieldNodeDTO` 字段字典树（含类型、基数、嵌套结构、注释及忽略路径），扩展枚举值与 `oneof` 分组元数据以驱动前端强约束编辑表单；
  - **演进 [`ADR-14`](./14-governance-dashboard-golden-suite-and-ci-gate-adr.md)**：在保持 `contract_golden_suite_items` 自包含快照架构与公私域防污染红线的前提下，引入 `RECORDED`（原生录制）与 `MUTATED`（派生变异）双血缘用例建模、草稿态隔离（`DRAFT`）以及双轨测试预言机（基线 Diff / 轻量声明式断言）；
  - **延续 [`ADR-21`](./21-csg-aware-agent-service-discovery-and-replay-mock-adr.md) 与 [`ADR-31`](./31-rpc-replay-end-to-end-audit-and-production-readiness-adr.md)**：严格遵循 `ScopedMockMatcher` 分层匹配、`HealSingleResponseFrame` 协议头自愈及 `MOCK_MISS` 严禁外泄至真实下游的数据面安全红线；新增派生用例命中顺序兜底（`SCOPED_SEQ_HIT`）时的显式风险提示；
  - **遵循 [`ADR-33`](./33-rpc-record-and-call-chain-terminology-unification-adr.md)**：全篇统一使用「RPC 记录 (`RpcRecord`)」「调用链」「调用闭包」术语，「事务」仅指数据库 ACID 事务；
  - **衔接 [`ADR-36`](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) 与 [`ADR-37`](./37-tenant-environment-binding-and-live-dial-target-adr.md)**：所有派生用例、预览与试跑接口严格遵守 `product_id` 多产品域隔离及目标环境/进程同构路由规则。

### 修订记录

| 版本 | 日期 | 修订说明 |
| :--- | :--- | :--- |
| `v0.1.0` | `2026-12-09` | 初稿：论证在已录制 RPC 请求及黄金契约上进行 Protobuf 约束参数加工的合理性与三大工程陷阱，确立 Copy-on-Write 种子派生、Schema 强约束编解码与 CROS 帧无损重封包、双轨预言机（Run-to-Capture + 声明式断言）、下游 `ScopedMocks` 变异与失配防护、`DRAFT` 隔离及双栏「用例变异工坊」UI/UX 规范。 |

---

## 1. 背景、诉求评估与核心陷阱诊断

### 1.1 诉求合理性与技术可行性

在基于录制与回放的契约回归体系中，业务研发与测试人员提出了一项典型诉求：**希望以已录制的 RPC 请求（包括已沉淀入库的黄金契约用例）为起点，对其中的请求参数进行加工微调（例如将 `amount` 从 `100` 改为 `-1`、切换枚举值、清空数组或填入边界字符），在确保仍严格符合 Protobuf 约束的前提下生成新的测试用例，从而扩大异常分支与边界场景的业务覆盖率。**

经过全链路架构评估，**该诉求完全合理，且是录制回放平台从“主干冒烟回归”迈向“高业务覆盖率质量防线”的必经阶段**：

1. **真实录制的天然局限（Happy Path Bias）**：现网或联调期采集到的 `RpcRecord` 绝大多数集中于正常成功路径。边界值（负数、零值、极值）、非法枚举、权限拦截、风控拒绝或空列表等分支，仅靠人工操作业务界面去“凑录制”不仅效率极低，部分防御性分支甚至无法通过常规前端操作触发。
2. **种子派生（Seed & Mutate）的高 ROI**：DOPHI `CROS RPC` 报文包含复杂的二进制协议头（`CommHead`、`SessionHead`、`ExtendHead`）以及深层嵌套的 Protobuf 业务载荷，手工从零构造整包几乎不可行。以真实录制报文作为“种子（Seed）”仅修改 1~2 个业务字段，既能天然继承合法鉴权上下文与协议元信息，又能低成本裂变出大量高价值边界用例。
3. **本仓技术底座已完备**：平台已具备 `internal/server/decoder` 中的 Protobuf Descriptor 注册与 `OperationSchemaTreeDTO` 反射提取能力，以及 `pkg/crosrpc` 中的无损帧解析/重封包能力，完全支撑 **“拆包 → Schema 强约束编辑 → `dynamicpb` 严格编码校验 → 重封 CROS 帧”** 的技术闭环。

### 1.2 为何不能“原地改参直接重放”：三大核心工程陷阱

虽然诉求合理，但若仅粗暴提供“修改请求字段并直接入库重放”的能力，将立刻引发以下三类结构性失效：

1. **陷阱一：测试预言机（Test Oracle / 预期基线）失效**
   - 现有 `GoldenSuiteItem`（[`models/golden_suite.go`](../../models/golden_suite.go)）之所以能实现“零人工编写断言”，核心前提是其冻结了录制时刻成对的 `RawReqPacket` 与 `RawRspPacket` / `BaselineStatus`。
   - 一旦将入参从 `100` 篡改为 `-1`，被测服务极可能返回业务错误码（如 `StatusCode = 4001`）及截然不同的错误结构体，**原 `RawRspPacket` 在改参瞬间即告作废**。若缺乏重新定基线或替代断言机制，后续回归必然报错，导致用例不可用。
2. **陷阱二：下游 `ScopedMocks` 闭环失配与“假通过”风险**
   - 根据 [`pkg/replay/matcher.go`](../../pkg/replay/matcher.go) 的分层匹配设计，离线重放时 `ScopedMockMatcher` 优先按精确请求载荷哈希（`exactMap`：`Service + Operation + ReqPayloadSHA256`）命中专属下游 Mock，未命中时退化为按接口顺序队列（`seqQueue`）兜底消费。
   - 当入参被改为 `-1` 时，下游行为会分化为三种截然不同的情形：
     - **情形 A（前置校验拦截，最理想）**：被测进程在参数校验阶段即拦截返回，不触发任何下游 RPC 调用，纯离线重放稳定可靠；
     - **情形 B（参数透传下游导致静默假绿）**：被测进程携带 `-1` 调用下游，`exactMap` 因 SHA-256 变化必然 Miss；若此时静默退化到 `seqQueue` 顺序兜底，会把当年入参为 `100` 时录制的“下游成功响应”喂给本次 `-1` 请求，制造**虚假通过（False Positive）**；
     - **情形 C（触发新代码分支导致 `MOCK_MISS`）**：入参变化触发了录制期从未调用过的下游接口或分叉，离线沙箱遵循 Fail-Closed 原则直接阻断并报告 `MOCK_MISS`（严禁向真实下游外泄）。
3. **陷阱三：观测事实污染与二进制帧一致性破坏**
   - `contract_rpc_records` 表是客观观测到的现网/联调事实账本（Evidence），原地修改会破坏审计溯源真实性；
   - 同理，在套件内混杂原生真实流量与人工编辑用例而不加区分，会导致 CI 门禁失败时研发无法判断是“真实行为发生退化”还是“人工编写的用例预期有误”；
   - 若直接修改 JSON 文本而不经 `dynamicpb` 重新编解码及重算 CROS 帧长校验和，将直接破坏 `RawReqPacket` 二进制合法性。

---

## 2. 架构决策细则（Decision Details）

为系统性解决上述三大陷阱，确立以下六项核心架构决策（`D1 ~ D6`）：

### D1：观测事实不可变 + Copy-on-Write 种子派生模型
1. **原始记录永久只读**：`contract_rpc_records` 及其原始二进制帧在任何场景下均不允许原地修改或覆盖。
2. **显式血缘与双源标识**：在 `contract_golden_suite_items` 中显式区分用例来源：
   - `origin_type = 'RECORDED'`：由真实录制调用链纳管的原生黄金用例，其 `RawReqPacket` 与 `RawRspPacket` 保持只读，仅允许维护 `MaskRules` 等元数据；
   - `origin_type = 'MUTATED'`：基于原生录制记录或已有黄金用例克隆派生的变异用例，通过 `parent_item_id`（指向同套件内父用例）和弱引用 `source_record_id` 保留完整血缘，并结构化持久化 `mutation_patch_json`（记录人类可读的变更路径、原值与新值摘要）。

### D2：Protobuf Schema 强约束编解码与 CROS 帧无损重封包
所有请求参数加工必须经过“双端强约束校验 + 原生协议帧重封”流水线：
1. **前置约束**：前端基于 `OperationSchemaTreeDTO`（包含字段类型、必选/数组/`map` 基数、枚举合法列表、`oneof` 互斥组）渲染结构化编辑表单，实时拦截非法输入（如向 `uint32` 写入负数）。
2. **权威重编码与协议帧组装**：后端收到变更请求后，从全局生效的 Protobuf Descriptor 池解析目标方法的 `Input` `MessageDescriptor`：
   - 将编辑后的完整载荷通过 `protojson.Unmarshal` 严格反序列化为 `dynamicpb.Message`（拒绝未知字段与类型溢出），再执行 `proto.Marshal` 生成权威 Protobuf 二进制载荷；
   - 解析原种子 `RawReqPacket` 的 `CommHead`、`SessionHead` 与 `ExtendHead`，保持业务上下文头不变，替换业务 Payload、重算包体长度并刷新请求期动态序号/追踪字段，组装为合法的全新 `RawReqPacket`，同步更新 `ReqPayloadSHA256`。

```mermaid
flowchart LR
    SEED["只读种子来源<br/>(RpcRecord / RECORDED 用例)"] -->|"1. 克隆并拆包"| DEC["Payload 解码 + Schema 树<br/>(OperationSchemaTreeDTO)"]
    DEC -->|"2. 左栏结构化编辑"| EDIT["Proto 表单树 / JSON 视图<br/>(类型校验 + 变更追踪)"]
    EDIT -->|"3. 无副作用预览校验"| ENC["dynamicpb 严格重编码<br/>+ CROS 帧重封包"]
    ENC -->|"4. 右栏 SINGLE_DEBUG 试跑"| DBG["ReplayScheduler 调度执行<br/>(离线 Mock 或 联调透传)"]
    DBG -->|"5a. 确认新响应"| BASE["固化 RawActualPacket 为新基线<br/>(BASELINE_DIFF)"]
    DBG -->|"5b. 编写轻量规则"| ASSERT["保存状态码与字段断言<br/>(ASSERTION_ONLY)"]
    BASE --> SAVE["落库派生黄金用例<br/>(origin_type = MUTATED)"]
    ASSERT --> SAVE
```

### D3：双轨测试预言机（Test Oracle）机制
针对改参后原基线失效的问题，派生用例在保存与执行时必须二选一明确指定校验模式（`verification_mode`）：
1. **`BASELINE_DIFF`（试跑定基线，Run-to-Capture —— 默认推荐）**：
   - 用户改参后，通过右栏 `SINGLE_DEBUG` 将变异请求发往同构目标进程试跑一次；
   - 用户人工检视实际返回的 `ActualStatus`、解码后的 Protobuf 响应内容及出站调用轨迹；
   - 点击「采纳为黄金基线」后，系统将本次试跑的 `RawActualPacket` 与 `ActualStatus` 固化为该派生用例的 `RawRspPacket` 与 `BaselineStatus`；后续回归无缝复用现有 `DiffLayer1Header` + `DiffLayer2ProtoSemantic` 及 `MaskRules`。
2. **`ASSERTION_ONLY`（声明式轻量断言模式 —— 面向异常与边界用例）**：
   - 针对大量参数拦截/报错场景，业务人员无需比对全量响应结构，仅需配置轻量化断言规则列表 `assertion_rules_json`（如 `status_code == 4001`、`rsp.err_msg contains "amount"`、`rsp.err_code != 0`）；
   - 执行引擎在 `ASSERTION_ONLY` 模式下强制校验两件事：**① 实际应答二进制载荷必须能按目标方法 `Output` `MessageDescriptor` 合法解码（Schema 合规底线）；② 逐条满足 `assertion_rules_json` 定义的所有断言条件**。

### D4：下游 `ScopedMocks` 可视化变异与失配显式防护
1. **下游 Mock 响应同款变异能力（高价值延伸）**：
   - 相比改动入参，系统在下游超时/返回错误码/返回空列表时的容错降级逻辑往往更难通过真实录制覆盖。
   - 派生用例允许复用同一套 Protobuf Schema 表单编辑 `GoldenSuiteItem.ScopedMocks` 中的下游应答载荷（或状态码），实现**“入参不变、下游故障注入”**的纯离线回归用例，且零下游失配风险。
2. **顺序兜底失配显式告警与严格开关**：
   - 对 `origin_type = 'MUTATED'` 的用例执行离线重放时，若下游调用未能命中 `SCOPED_HIT`（精确哈希匹配）而退化命中 `SCOPED_SEQ_HIT`（顺序队列兜底），重放结果必须记录显式告警 `SCOPED_SEQ_FALLBACK_ON_MUTATED`，在 UI 面板高亮提示用户核对下游逻辑；
   - 每个派生用例支持配置 `strict_mock_match`（布尔值，默认 `false` 仅告警；开启为 `true` 时禁止退化至顺序兜底，哈希不匹配即直接判定 `MOCK_MISS`）；
   - **安全红线重申**：任何情况下 `MOCK_MISS` 均严禁穿透 `EgressProxy` 外泄至真实下游节点。

### D5：草稿态隔离（`DRAFT`）与 CI/CD 门禁及大盘防污染红线
1. **用例生命周期状态机**：为 `GoldenSuiteItem` 引入 `item_status`（`ACTIVE` | `DRAFT` | `DISABLED`）。所有人工克隆并完成验证/断言配置的常规派生用例可直接存为 `ACTIVE`；由自动边界推荐批量生成的候选变异用例**默认强制置为 `DRAFT`（草稿态）**。
2. **门禁与指标严格隔离**：
   - `CI_GATE`（`POST /api/gates/evaluate`）与套件标准回归仅执行 `item_status = 'ACTIVE'` 的用例，`DRAFT` 用例**绝不参与 CI 阻断**；
   - 遵循 `ADR-14` 健康分防污染原则，变异试跑（`SINGLE_DEBUG`）及 `DRAFT` 用例均不计入全局治理健康评分（Health Score）。

### D6：产品边界与不实施红线（Out of Scope）
1. **不做重型多步骤编排测试平台**：本能力聚焦“单入口请求/下游 Mock 快照的 Schema 约束局部变异与确定性回归”，**不引入**跨接口变量提取（JSONPath/Regex 变量传递）、前置造数 SQL、循环/条件脚本编排或复杂状态机。
2. **不放开“未验证即沿用旧基线”**：当用户修改了入参且校验模式为 `BASELINE_DIFF` 时，前后端均强制阻断“未试跑确认新响应就直接保存”，防止静默生成必挂用例。
3. **不脱离 Protobuf Schema 自由发裸二进制**：所有编辑必须受对应 `Operation` 的 Descriptor 约束，不提供任意 hex 字节篡改入口。

---

## 3. 数据模型与 Schema 演进设计

### 3.1 `contract_golden_suite_items` 增量字段（[`models/golden_suite.go`](../../models/golden_suite.go)）

所有字段均提供向后兼容默认值，存量已入库记录自动归类为原生生效态基线对比用例，零历史数据迁移风险：

| 列名 | 类型 / 约束 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `origin_type` | `varchar(16) NOT NULL` (`CHECK IN ('RECORDED','MUTATED')`) | `'RECORDED'` | 用例血缘类型：原生录制 vs 派生变异 |
| `item_status` | `varchar(16) NOT NULL` (`CHECK IN ('ACTIVE','DRAFT','DISABLED')`) | `'ACTIVE'` | 用例状态：`DRAFT` 不参与 `CI_GATE` 与标准回归 |
| `parent_item_id` | `bigint NULL` (自关联弱引用/索引) | `NULL` | 克隆来源 `GoldenSuiteItem.ID`（若从套件内派生） |
| `mutation_patch_json` | `jsonb NOT NULL` | `'[]'` | `[]MutationPatch`：记录入参及下游 Mock 的结构化变更摘要 |
| `verification_mode` | `varchar(24) NOT NULL` (`CHECK IN ('BASELINE_DIFF','ASSERTION_ONLY')`) | `'BASELINE_DIFF'` | 校验预言机模式：全量基线对比 vs 声明式轻量断言 |
| `assertion_rules_json` | `jsonb NOT NULL` | `'[]'` | `[]AssertionRule`：当 `verification_mode='ASSERTION_ONLY'` 时生效 |
| `strict_mock_match` | `boolean NOT NULL` | `false` | 为 `true` 时禁用 `seqQueue` 顺序兜底，仅允许精确载荷命中 |

#### 结构化 JSON 契约定义

```go
// MutationPatch 单字段变异摘要记录（用于列表胶囊展示、Diff 复核与二次编辑回显）
type MutationPatch struct {
	TargetScope string `json:"target_scope"`          // "REQ" | "MOCK_RSP"
	MockIndex   *int   `json:"mock_index,omitempty"`  // TargetScope == "MOCK_RSP" 时对应 ScopedMocks 下标
	FieldPath   string `json:"field_path"`            // 规范字段路径，如 "order.amount" 或 "items[0].sku_id"
	Action      string `json:"action"`                // "SET" | "ADD_ITEM" | "REMOVE_ITEM" | "CLEAR"
	OldValue    any    `json:"old_value,omitempty"`   // 原值快照
	NewValue    any    `json:"new_value,omitempty"`   // 新值快照
}

// AssertionRule 声明式轻量断言规则
type AssertionRule struct {
	Target   string `json:"target"`             // "STATUS_CODE" | "RSP_FIELD" | "SCHEMA_VALID"
	Path     string `json:"path,omitempty"`     // Target == "RSP_FIELD" 时的响应字段路径，如 "err_msg"
	Operator string `json:"operator"`           // "EQ" | "NE" | "GT" | "LT" | "CONTAINS" | "EXISTS"
	Expected any    `json:"expected,omitempty"` // 期望比较值
}
```

### 3.2 `contract_replay_items` 增量字段（[`models/replay.go`](../../models/replay.go)）

| 列名 | 类型 / 约束 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `verification_mode` | `varchar(24) NOT NULL` | `'BASELINE_DIFF'` | 快照记录本次执行采用的预言机模式 |
| `assertion_results` | `jsonb NOT NULL` | `'[]'` | `ASSERTION_ONLY` 模式下每条断言规则的逐条评估结果（`passed` / `actual` / `reason`） |
| `mock_match_warnings` | `jsonb NOT NULL` | `'[]'` | 下游 Mock 匹配告警（例如 `MUTATED` 用例命中 `SCOPED_SEQ_HIT` 时的风险提示） |

### 3.3 `ProtoFieldNodeDTO` 增量元数据（[`internal/server/decoder/schema_tree.go`](../../internal/server/decoder/schema_tree.go)）

为支撑左栏强约束控件渲染，扩展字段树节点 DTO：

| 字段 | 类型 | 说明 |
| :--- | :--- | :--- |
| `enum_values` | `[]ProtoEnumValueDTO` | 当 `kind == "ENUM"` 时返回全部合法枚举定义（`name`、`number`、`comments`），驱动下拉选择器 |
| `oneof_group` | `string` | 所属 `oneof` 分组名称，驱动前端切换互斥分支时自动清理同组其他字段 |

---

## 4. 控制面 API 契约与权限/租约边界

所有新增/扩展端点均挂载于产品域上下文分组（`/api/...`），严格执行 `product_id` 隔离、`SHARED`/`PRIVATE` Anti-IDOR 校验（越权返回 `403`）以及单 Agent 排他重放租约校验（争抢返回 `409`）：

| 方法与路径 | 定位与职责 | 核心校验与安全边界 |
| :--- | :--- | :--- |
| `POST /api/golden-suites/:id/items/mutate-preview` | **无副作用 Schema 校验与重封包预览** | 校验入参 JSON 是否严格符合目标 `Operation` Protobuf 约束；返回编码后的载荷字节大小、`ReqPayloadSHA256` 及 `MutationPatch` 差异清单；类型或枚举非法直接返回 `422` 精确字段定位错误。 |
| `POST /api/replay-tasks/mutate-debug` | **变异载荷单包试跑（`SINGLE_DEBUG`）** | 接受源 `record_id` 或 `suite_item_id`、编辑后的 `req_payload_json` 及可选覆写的 `scoped_mocks`；服务端完成 Schema 校验并实时组装临时 `RawReqPacket`，复用既有 `ReplayScheduler` 排他租约、同构进程检查与 CSG 策略执行单包试跑，返回解码后的实际响应、耗时及下游 `MockTrace` / `ObservedEgressCalls`。 |
| `POST /api/golden-suites/:id/items/mutate` | **固化保存派生黄金用例** | 支持以 `BASELINE_DIFF`（必须携带来自有效试跑 `replay_item_id` 的确认标记，服务端校验其请求摘要一致后拷贝 `RawActualPacket` 作为新 `RawRspPacket`）或 `ASSERTION_ONLY`（必须含有效断言规则）落库 `origin_type = 'MUTATED'`。**未试跑即选 `BASELINE_DIFF` 保存强制返回 `422`**。 |
| `PUT /api/golden-suites/:id/items/:itemId/mutation` | **二次编辑已有派生用例** | 仅允许 `origin_type = 'MUTATED'` 的用例调用；若目标为 `RECORDED` 原生用例，强制返回 `403/422` 拒绝原地篡改。 |
| `POST /api/golden-suites/:id/items/:itemId/generate-drafts` | **批量生成边界草稿（Phase 3）** | 基于 Protobuf Descriptor 自动分析整型边界及当前套件尚未覆盖的枚举值，批量生成 `item_status = 'DRAFT'` 用例草稿；`DRAFT` 用例需经批量试跑确认后方可流转为 `ACTIVE`。 |

---

## 5. 用户界面与交互设计规范（UI/UX Specification）

UI 设计遵循 **“长在现有工作流中，而非割裂造包页”** 与 **“30 秒内完成改参 → 试跑 → 定基线”** 的核心原则，严格复用 `@code/common` `Drawer`/`Modal` 组件（满足 `check-overlay-guard` 零原生弹窗要求）。

### 5.1 两大原生入口

1. **入口 A（调用链工作台 — 发现即派生）**：在 `CallChainWorkbenchPage` 的单条 `INGRESS` `RpcRecord` 操作栏及 `SinglePacketReplayDrawer` 内，与「单包调试」「纳管为黄金用例」并列提供 **「变异调试」** 入口，方便研发录制完主流程后顺手验证边界分支并沉淀用例。
2. **入口 B（黄金套件详情 — 套件内裂变）**：在 `GoldenSuiteDetailDrawer` 的用例操作栏中，与「编辑掩码」「删除」并列提供 **「克隆并变异」** 入口（Phase 3 增加 **「批量生成边界草稿」** 入口）。

### 5.2 核心界面：双栏「用例变异工坊」抽屉（`CaseMutationWorkbenchDrawer`）

采用宽抽屉（`Drawer`，宽度 `min(92vw, 1280px)`）左右分栏布局，左栏负责无错改参，右栏负责实时试跑、观测下游与定基线：

```text
+------------------------------------------------------------------------------+
| [派生变异] CreateOrder - 负数金额校验     血缘: 派生自 #1042 (原录制只读)    |
| Service: OrderService / CreateOrder · Schema v12   [▶ 试跑验证] [✓ 采纳保存] |
+--------------------------------------+---------------------------------------+
| 左栏 (55%)：参数加工区                | 右栏 (45%)：试跑验证 & 验收定基线区   |
|                                      |                                       |
| [入参编辑(已改2)] [下游Mock(3)] [头]  | 靶点进程: [order-svc @ dev-01 ▼]      |
| 视图: [表单树] [JSON]  🔍 搜索字段    | 下游策略: (•) 离线Mock  ( ) 联调透传  |
| [✓] 仅看已修改字段                    +---------------------------------------+
|                                      | -- 试跑结果 --                        |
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
|                                      |     Status [==] [4001]                |
|                                      |     err_msg [contains] [amount]       |
+--------------------------------------+---------------------------------------+
```

### 5.3 左栏：Proto Schema 强约束编辑体验

1. **按 Protobuf 类型渲染防呆控件**：
   - `INT32 / INT64 / UINT32 / UINT64 / SINT*`：数值输入框配合实时范围校验（例如向 `uint32` 输入 `-1` 时，输入框即时标红提示“无符号整型不允许负数”，且阻塞试跑提交）；`64` 位整型内部以字符串精度传递，防止 JS Number 溢出；
   - `ENUM`：下拉选择器展示 `Name (Number)` 及注释，彻底杜绝非法枚举值；
   - `BOOL`：切换开关；`ONEOF`：单选分组切换，选定某分支时自动折叠并清空同组其他互斥字段；
   - `REPEATED / MAP`：支持行内 `+ 新增一项`、单项移除以及一键 `[清空数组]`。
2. **业务快捷边界芯片（`⚡`）**：悬浮/点击字段旁 `⚡` 图标，按字段类型提供高频边界值一键填入（有符号整型提供 `0` / `-1` / `Int32Max`；无符号整型提供 `0` / `UInt32Max`；字符串提供 `""` / 超长边界；数组提供 `[]`）。
3. **Dirty Tracking 与防误改**：
   - 发生修改的字段左侧显示高亮色条、Inline 变更胶囊（如 `原: 100 -> -1`）以及单字段一键还原按钮 `↺`；
   - 支持按字段名或 Proto 中文注释快速检索，支持一键切换 **「仅看已修改字段」** 进行保存前复核。
4. **表单树 / JSON 双视图双向同步**：业务人员默认使用表单树，高阶研发可切换至 JSON 视图批量粘贴/编辑并同步经过 Schema 校验。
5. **Tab 2「下游 Mock 覆写」**：展示原用例 `ScopedMocks` 清单，展开单条下游响应后复用同一套 Protobuf 表单树即可修改下游返回码或消息体，低门槛构造“下游超时/故障降级”测试场景。
6. **Tab 3「协议头（只读）」**：只读展示原 CROS `CommHead` / `SessionHead` / `ExtendHead` 核心字段，明确告知系统会在重封包时自动处理长度与流水号。

### 5.4 右栏：试跑闭环、三色 Mock 状态与防呆门禁

1. **组件复用**：靶点选择复用 `AgentEnvironmentSelect` 与 `AmbiguousTargetCandidatePicker`（`ADR-37`），响应差异与下游追踪复用 `ReplayReportDrawer` 下的 `ProtoFieldDiffTable` 与 `MockHitMissTimeline`。
2. **关键交互防呆**：当左栏入参或下游 Mock 存在未验证变更、且右栏验收方式选为「全量基线对比（`BASELINE_DIFF`）」时，顶部 **「采纳保存」按钮强制置灰禁用**，悬浮提示：*“请求已变更，原基线已失效，请先点击「试跑验证」确认新响应，或切换为「仅声明式断言」模式”*。
3. **下游命中三色状态提示**：
   - **🟢 绿标（前置拦截 / 精确命中）**：`未触发下游调用` 或 `全部精确命中 SCOPED_HIT`，可直接放心离线回归；
   - **🟡 黄标（顺序兜底提醒）**：`命中顺序兜底 (SCOPED_SEQ_HIT)`，醒目提示“下游请求体已随入参变化，当前返回的是旧录制顺序响应，请确认是否需要在「下游 Mock」Tab 同步调整或开启严格匹配”；
   - **🔴 红标（触发 `MOCK_MISS`）**：提示“参数变化走入新下游分支”，并提供一键引导切换为 **「联调透传（`PASSTHROUGH`）」** 在测试环境试跑验证。

### 5.5 资产列表与重放报告的可视化区分

1. **黄金套件详情抽屉（`GoldenSuiteDetailDrawer`）**：采用**父子缩进树 + 变更摘要胶囊**展现血缘，原生用例保持只读，派生用例显示 `[派生变异]` 徽标、变更字段胶囊（如 `amount: 100 -> -1`）、校验模式标签（`[基线]` / `[断言]`）或状态标签（`[草稿 DRAFT]`），并允许二次编辑。
2. **重放报告抽屉（`ReplayReportDrawer`）**：明细行展示来源徽标（`原生` / `变异`）与校验模式；若为 `ASSERTION_ONLY` 用例，展开后优先展示逐条断言规则的通过/失败明细；若触发顺序兜底告警，置顶显示黄标 Warning。

### 5.6 进阶交互：批量边界草稿裂变（Phase 3）

在黄金用例上点击 **「⚡ 批量生成边界草稿」** 弹出配置模态框（`Modal`）：
1. 系统依据 `OperationSchemaTreeDTO` 自动列出可变异字段及推荐边界值，并对 `ENUM` 类型自动高亮**当前套件尚无用例覆盖的枚举成员**；
2. 勾选生成后，系统创建多条 `item_status = 'DRAFT'` 的草稿用例；
3. 支持在套件抽屉内对草稿列表发起 **「一键批量试跑草稿」**，集中展示每条草稿的实际返回状态码与摘要，业务人员勾选确认后批量转为 `ACTIVE` 生效，绝不污染未确认的门禁环境。

---

## 6. 分阶段演进路线图与验收标准（Roadmap & AC）

| 阶段 | 核心交付范围 | 关键验收标准（AC） |
| :--- | :--- | :--- |
| **Phase 1（MVP 最小闭环）** | ① `contract_golden_suite_items` 增量字段（`origin_type`、`parent_item_id`、`mutation_patch_json`、`verification_mode`）；<br>② 后端 `dynamicpb` 校验 + CROS 重封包 + `mutate-preview` / `mutate-debug` / `mutate` API；<br>③ 双栏「用例变异工坊」抽屉（表单树 + JSON 双视图、试跑定基线、`BASELINE_DIFF` 未试跑防呆）；<br>④ 黄金套件列表父子缩进与来源徽标展示。 | 1. 基于录制/黄金项修改整型/枚举字段，后端校验非法值返 `422`，合法值能成功生成可解码的 `RawReqPacket`；<br>2. 改参后未试跑无法以 `BASELINE_DIFF` 保存；试跑确认后固化新基线，离线重放稳定 `PASS`；<br>3. 原 `RpcRecord` 与父 `RECORDED` 用例字节保持 100% 不变。 |
| **Phase 2（断言 + 下游 Mock 变异）** | ① `ASSERTION_ONLY` 声明式轻量断言模式与评估引擎；<br>② 左栏 Tab 2「下游 Mock 响应」同款 Schema 编辑；<br>③ `MUTATED` 用例命中 `SCOPED_SEQ_HIT` 显式告警与 `strict_mock_match` 开关；<br>④ `ReplayReportDrawer` 断言明细与告警透出。 | 1. `ASSERTION_ONLY` 用例可不依赖全量基线完成回归，且同步强制校验响应符合 Protobuf Schema；<br>2. 修改下游 Mock 错误码可纯离线覆盖本服务降级分支；<br>3. 触发 `SCOPED_SEQ_HIT` 时报告准确输出 Warning，开启 `strict_mock_match` 后转报 `MOCK_MISS`。 |
| **Phase 3（覆盖率洞察 + 批量裂变）** | ① `item_status = 'DRAFT'` 草稿隔离机制（门禁/大盘豁免）；<br>② 基于 Schema 枚举/边界缺口的「批量生成边界草稿」弹窗与批量试跑采纳流程。 | 1. `DRAFT` 用例严格被 `CI_GATE` 与大盘健康分排除；<br>2. 一键可批量生成未覆盖枚举的边界草稿并批量试跑转 `ACTIVE`。 |

---

## 7. 待评审开放议题（Open Questions）

1. **Q1：派生用例转正（`DRAFT -> ACTIVE`）的 RBAC 权责边界**
   - *建议方案*：所有有权访问工作台的研发/测试人员均可使用「变异调试」、创建 `DRAFT` 草稿及个人试跑；将派生用例正式纳入或修改为 `ACTIVE`（参与 `CI_GATE` 强阻断）沿用当前黄金套件写权限，仅限模块/子系统负责人或 `contract_admin`。
2. **Q2：`PASSTHROUGH` 联调试跑发现新下游分支后的闭包更新机制**
   - *建议方案*：当用户在 `PASSTHROUGH` 模式下试跑变异请求并成功跑通时，右栏提供可选开关「同时提取本次观测到的下游出站调用作为该用例专属 Mock 闭包」（前提是目标进程当前具备可读的出站采集数据），默认不静默覆盖既有 `ScopedMocks`。
3. **Q3：Proto Schema 升级（字段重命名/删除）对既有 `MUTATED` 用例的影响提示**
   - *建议方案*：沿用现有破坏性变更扫描与重放双层 Diff；当 `mutation_patch_json` 中的 `field_path` 在最新激活 `.pb` 描述集中已不存在时，在黄金套件详情及变异工坊打开时给出“Schema 已变更，建议重新编辑并验证”弱提示，已固化的 `RawReqPacket` 仍可按契约回归暴露实际不兼容问题。
