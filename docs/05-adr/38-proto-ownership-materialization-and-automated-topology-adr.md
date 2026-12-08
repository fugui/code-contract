# ADR-38：基于 `(repo_id, subdirectory)` 连接键物化的 Proto 归属自动推导与架构拓扑自动生成架构决策

- **文档编号**：`38-proto-ownership-materialization-and-automated-topology-adr.md`
- **文档版本**：`v0.1.0`
- **日期**：`2026-12-08`
- **状态**：📝 Proposed（草案待架构师评审）
- **关联特性**：`F-01`（平台逻辑架构映射）、`F-02`（模块服务契约）、`F-04`（分层复合架构拓扑）、`F-05`（实测调用拓扑还原）、`F-18`（活体参考文档与契约血缘）、`F-26`（MR 破坏性变更影响面）、`F-33`（CSG 现网服务自动发现）
- **关联设计**：[`01-system-architecture.md`](../02-design/01-system-architecture.md)、[`03-architecture-elements-and-topology.md`](../02-design/03-architecture-elements-and-topology.md)、[`04-control-plane-and-web-console.md`](../02-design/04-control-plane-and-web-console.md)、[`05-database-schema.md`](../02-design/05-database-schema.md)、[`01-http-api-contract.md`](../03-api/01-http-api-contract.md)
- **演进关系**：
  - **衔接 [`ADR-16`](./16-multi-implementation-service-contract-adr.md)**：保留 `CONTRACT_LIB`（纯契约接口库）与 `BUSINESS`（运行期业务模块）角色分离，设计期归属可落定到 `CONTRACT_LIB`，但向运行期 `PROVIDE` 投影时严格分流至 `ServiceContract` / `MULTI_INSTANCE_CONTRACT`，严禁 `CONTRACT_LIB` 承接运行期服务供给或进程绑定；
  - **演进 [`ADR-24`](./24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md)**：解除依赖合成引擎对人工认领的前置卡点，打通“设计期归属物化 → 运行期服务自动认领 → `ProcessDependency` 自动/半自动合成为 `ModuleDependency`”的拓扑自动生长闭环；
  - **延续 [`ADR-28`](./28-uservice-normalization-pg-flattening-and-compile-closure-adr.md) 与 [`ADR-29`](./29-proto-contract-pipeline-closure-and-ia-redesign-adr.md)**：在 Stage C+ 全池仲裁（`is_external_copy` 去重与 `is_harvested_base` 基座收割）之后计算并持久化权威文件归属，并为 `extpg/` 等共享目录提供配置化豁免；
  - **遵循 [`ADR-34`](./34-runtime-service-instance-naming-convention-adr.md)**：坚守 `contract_module_services.service_name` 存储线网 `<ShortServiceName>-<InstanceName>` 的规范，不以编译期 `{package}.{Service}` 污染运行期台账，而是将设计期与运行期通过确定性连接键双向贯通；
  - **局部修订 [`ADR-36`](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) D5**：延续 `code-bench` 只读逻辑架构 SSOT、`product_id` 隔离与跨库软引用红线；将 `ADR-36` D5 原先保守的「只推荐、不静默落库」升级为**「高置信自动收敛落库 + 人工纠偏锁定 + 低置信/歧义进收件箱」**，把架构元素与拓扑的人工维护成本降至近乎零。

### 修订记录

| 版本 | 日期 | 修订说明 |
| :--- | :--- | :--- |
| `v0.1.0` | `2026-12-08` | 初稿：依据架构师核心洞察与全仓实测数据，提出以 `(repo_id, subdirectory)` 连接键物化为底座的设计期归属持久化、运行期自动认领、三通道高置信进程自动绑定、逻辑依赖自动合成与 `code-bench` 数据回流闭环方案，提交架构师审阅拍板 `Q1~Q5`。 |

---

## 1. 背景、核心洞察与现状断点诊断

### 1.1 自动化架构理念与四段一体连接模型

平台的核心理念是：**架构元素与服务拓扑应当尽可能依据代码仓、契约源码与运行期观测事实自动化生成，将人工工作量压缩到只处理极少数歧义与架构裁决例外。**

架构师指出，当前领域中看似分散的四个实体实质上是同一件事的四段表述，中间连接键只有一对——**`(repo_id, subdirectory)`**：

1. **架构元素 `module`（`code-bench`）→ 代码仓/子目录**：`architecture_elements` 中模块声明 `(repo_id, subdirectory)`，回答“谁在哪儿写代码”；
2. **代码仓/子目录 → `.proto` 文件**：「我供给」策略使目录内自有 `.proto` 的归属天然确定，回答“哪儿供给哪些契约文件”；
3. **`.proto` 文件 → `Service`（`service {}` / `rpc`）**：编译产出的 `ProtoOperation` 就是该模块的对外契约能力，回答“谁供给什么服务”。

```mermaid
flowchart LR
    subgraph BEFORE["现状：连接键未物化 + 被动等运行期倒推"]
        direction TB
        CB1["code-bench module<br/>(857 模块挂有 repo_id + subdir)"]
        PF1["4,103 个 ProtoFile<br/>(有 repo_file_path, 无 owner)"]
        SVC1["已编译 274 个 ProtoService<br/>(台账仅 4 条已认领)"]
        CSG1["CSG 运行期发现<br/>(enroll 创建未认领行)"]
        REC1["binding_recommendation 通道 3<br/>(现场联查倒推, 用完即丢)"]
        DEP1["dep_synthesis<br/>(未认领即跳过 -> 依赖断链)"]

        PF1 --> SVC1
        CSG1 --> REC1
        CB1 -.->|"现场重算"| REC1
        SVC1 -.->|"无归属"| DEP1
    end

    subgraph AFTER["目标态：连接键物化 + 自动收敛 + 拓扑生长"]
        direction TB
        CB2["code-bench module<br/>(repo_id, subdirectory)"]
        MAT["ProtoFile 归属物化引擎<br/>(owner_element_id + status)"]
        CAT2["设计期服务台账 274 条<br/>(活体文档 / MR影响面 / 缺口报表)"]
        CSG2["CSG 发现 + ADR-34 撮合<br/>(自动认领 + 补全进程绑定)"]
        TOPO["dep_synthesis 自动合成<br/>(逻辑/物理拓扑自动长出)"]

        CB2 --> MAT
        MAT --> CAT2
        MAT --> CSG2
        CSG2 --> TOPO
    end
```

### 1.2 实测数据与现状代码审计矩阵

基于现网与测试库实测统计：
- 库中已有 **`857` 个模块**挂载了 `(repo_id, subdirectory)`，**`4,103` 个 Proto 文件**带有仓内路径；
- 经 Proto 流水线已产出 **`274` 个服务**，但 `contract_module_services` 台账仅有 **`4` 条**已归属记录；
- 实测通过 `(repo_id, subdirectory)` 追溯归属的**误判率仅为 `0.34%`**，几乎是确定性映射；
- 唯一需要补齐的两项数据前提缺口是：① 约一半 `.proto` 文件连不上模块，是因为 `code-bench` 侧模块尚未填写 `repo_id`；② 少数共享基座目录（如 `extpg/`）的重复供给需增加豁免规则。

逐文件核查现有代码库后，确认以下 **6 处结构性断点（`G-01` ~ `G-06`）**：

| 编号 | 模块 / 代码位置 | 现状问题 | 对自动化的阻塞影响 |
| :---: | :--- | :--- | :--- |
| **`G-01`** | [`models/git_repo.go`](../../models/git_repo.go#L450-L481) (`ProtoFile`)<br>[`models/proto_schema.go`](../../models/proto_schema.go#L68-L85) (`ProtoOperation`) | 两个模型均未存储 `owner_element_id`、`owner_match_status` 等归属物化字段 | Proto 文件与编译出的 Service 从诞生起不知道自己属于哪个模块 |
| **`G-02`** | [`internal/server/topology/binding_recommendation.go`](../../internal/server/topology/binding_recommendation.go#L492-L709)（通道 3 `PROTO_INFERRED`） | 每次请求现场全量扫表倒推，返回 DTO 后即丢弃；且存在 **3 处隐患**：① 查 `ProtoFile` 未过滤 `is_deleted = false AND is_external_copy = false`（可能拿副本路径乱匹配）；② `subDir == ""` 时赋 `prefixLen = 0`（在 Monorepo 部分模块缺 `repo_id` 时会错误吞噬全仓 Proto）；③ 同深度多模块平票时静默取 `bestMods[0]` | 重算开销大、结果不可复用、无法产出缺口审计，且在 Monorepo 缺数据时误匹配风险高 |
| **`G-03`** | [`internal/server/topology/dep_synthesis.go`](../../internal/server/topology/dep_synthesis.go#L157) | 第 157 行硬性拦截 `if pd.Service == nil \|\| !pd.Service.IsClaimed() { continue }` | 服务台账只有 4 条已认领，导致运行期观测到的 `ProcessDependency` 几乎全被丢弃，无法自动合成逻辑依赖拓扑 |
| **`G-04`** | [`catalog.go`](../../internal/server/topology/catalog.go#L88-L110) / [`overview.go`](../../internal/server/dashboard/overview.go#L406-L446)<br>[`extractor_service.go`](../../internal/server/protodoc/extractor_service.go#L88-L125) / [`breaking.go`](../../internal/server/decoder/breaking.go#L796-L801) | 统一服务目录、大盘健康分、活体文档子系统归属及 MR 破坏性变更影响面全部强依赖 `contract_module_services.module_element_id IS NOT NULL` | 270 个已供给服务在目录和文档中呈「未认领/无归属」，大盘认领分归零，MR 破坏性变更定位不到供给方负责人 |
| **`G-05`** | [`ADR-36`](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md#L99) D5 策略约束 | 规定三通道推理「只推荐、不静默落库」，强制所有服务认领与进程绑定必须经人工在收件箱逐批确认 | 即使准确率高达 `99.66%` 仍要求海量手工点击，难以实现“零手工拓扑生成” |
| **`G-06`** | 上游数据缺失与共享目录冲突 | 无专门的数据缺口聚合报表；`extpg/` 等共享基座目录缺少归属豁免策略 | 无法精准向 `code-bench` 开工单回流补齐 `repo_id`，共享目录文件会反复污染候选匹配 |

### 1.3 否决方案永久记录 (Rejected Alternatives)

| 被否决方案 | 否决理由 |
| :--- | :--- |
| **`R1`：Proto 编译时直接向 `contract_module_services` 静默插入 `{package}.{Service}` 作为 `PROVIDE`** | **直接破坏 `ADR-34` 与 `ADR-16`**：① 运行期 CSG 采集到的 `service_name` 主形态是 `<ShortServiceName>-<InstanceName>`（如 `AccountService-LocalAccountService`、`PaymentService-WeChat`），编译期并不知道运行期实例后缀；强行写入契约全名后，CSG `Enroll` 时因 `service_name` 不匹配会再新建未认领行，造成“一服务两行”台账裂脑；② 若目标模块在 `code-contract` 是 `CONTRACT_LIB`（或尚未懒创建 `ArchProfile` 标为 `CONTRACT_LIB`），直接写 `PROVIDE` 违反 `ADR-16` 禁令。 |
| **`R2`：仅在 Git Sync / Proto 编译钩子中单次计算归属** | `architecture_elements` 由 `code-bench` 独立维护。后续通过工单在 `code-bench` 补录 `repo_id` 与 `subdirectory` 时，Git 仓并不会产生新 commit；若只在编译时计算一次，补数后归属仍不会刷新。 |
| **`R3`：将 `ProtoFile.ImportsJSON` 直接转换为 `contract_module_dependencies`（RPC 调用依赖）** | 语义混淆严重：`a.proto` `import` `b.proto` 绝大多数是复用公共结构体/枚举（Schema 依赖）；而业务进程 A 调用 B 的 RPC 时，C++ 源码通常 `#include` B 生成的头文件，A 自己的 `.proto` 中根本没有该 `import`。混用会导致业务调用拓扑充斥大量虚假依赖边。 |
| **`R4`：在匹配逻辑中硬编码跳过 `extpg`，并在同深度多模块命中时按最小 `ID` 盲选** | 硬编码不可维护且覆盖不了其他共享基座目录；多模块平票盲选会掩盖配置缺陷，必须显式标为 `AMBIGUOUS` 保留候选集供裁决。 |

---

## 2. 核心架构决策矩阵 (Decisions)

为贯彻「**高置信全自动收敛 + 例外最小化人工裁决**」原则，确立以下 7 项核心决策：

| 编号 | 决策领域 | 选定方案 | 核心收益与边界约束 |
| :---: | :--- | :--- | :--- |
| **`D1`** | **设计期归属物化层** | 在 `contract_proto_files` 持久化软引用 `owner_element_id`、`owner_match_status`（6 态）、`owner_matched_subdir`、`owner_candidates_json`、`owner_manual_override` 与 `owner_resolved_at`；严禁跨库物理外键 | Proto 源文件与 `ProtoOperation` 从诞生起即携带确定性模块归属，直接赋能服务目录、活体文档、MR 影响面与智能推荐，无需现场重复扫表 |
| **`D2`** | **权威筛选、豁免与确定性匹配算法** | 仅在 Stage C+ 仲裁后对 `is_deleted = false AND is_external_copy = false AND is_harvested_base = false` 的权威文件计算归属；在 `proto-governance/v1` 新增可配置 `ownership_exempt_globs`（预置 `**/extpg/**` 等）；空 `subdirectory` 仅在该仓唯一挂有 1 个模块时生效，绝不吞噬 Monorepo；平票必落 `AMBIGUOUS`；允许 `CONTRACT_LIB` 参与设计期归属 | 彻底消除外部副本、共享基座、Monorepo 根路径吞噬与盲选导致的误归属；`0.34%` 极少数特例支持人工锁定覆盖 |
| **`D3`** | **三触发幂等重算引擎** | 抽离纯幂等函数 `ReconcileProtoFileOwnership`，由三处触发：① Proto Stage C+ / Stage ④ 发布末尾自动跑；② [`ArchElementSyncReconciler`](../../internal/server/topology/arch_reconciler.go#L38) 周期对账 `architecture_elements` 时检测 `(repo_id, subdirectory)` 变更自动重算；③ 管理员接口手动触发 | 无论新合入 `.proto` 还是 `code-bench` 工单回流补齐 `repo_id`/`subdirectory`，归属均可全自动增量刷新；尊重 `owner_manual_override = true` 永不覆写 |
| **`D4`** | **双层台账 + 高置信运行期自动认领（修订 `ADR-36` D5）** | **设计期层**（`274` 个已编译 `ProtoService`）直接通过 `ProtoFile.owner_element_id` 自动带出模块归属；**运行期层**（`contract_module_services`）保持 `ADR-34` 线网真实名，当 CSG `Enroll` 经四级撮合命中 `.pb` 且目标模块归属为 `MATCHED_EXACT`、`ModuleKind == BUSINESS`、满足 `I4'` 时，**默认自动落定认领与宿主进程补绑**（写明自动来源与审计日志，支持一键改判锁定）；低置信/`CONTRACT_LIB`/`MULTI_INSTANCE` 进收件箱 | 在零破坏 `ADR-34` 与 `ADR-16` 的前提下，消除 99% 的手工服务认领操作，同时保障 100% 现网发现即在线可用 |
| **`D5`** | **物理绑定与逻辑拓扑自动生长** | 联合通道 1（`ARTIFACT_MATCH` 精确唯一）、通道 2（`SO_MAP_MATCH` 精确唯一）与通道 3（`PROTO_INFERRED` 精确唯一）自动收敛 `ModuleProcessBinding`；[`dep_synthesis.go`](../../internal/server/topology/dep_synthesis.go) 对单模块消费进程的高置信 `ProcessDependency` 自动合成 `ModuleDependency`（标注自动来源，支持人工改判 `IGNORED`/`VIOLATION` 锁定），多模块消费进程结合 Stage 2 RPC 调用链归因消歧 | 实现从「代码仓 + 现网发现 → 模块进程绑定 → 服务归属 → 逻辑依赖边 → 分层拓扑图」的全链路无人值守自动生长 |
| **`D6`** | **调用拓扑与 Schema 引用分层解耦** | `contract_module_dependencies` 严格只表达运行期 RPC 调用依赖（来源于 CSG `SUB`、Stage 2 `RPC_OBSERVED` 或显式声明）；`ProtoFile.ImportsJSON` 跨模块引用单独透出为拓扑可选只读图层 `SCHEMA_IMPORT` | 保持架构调用图与一致性校验（`F-27` / 分层防倒挂）语义绝对纯净，同时保留接口模型复用可视能力 |
| **`D7`** | **数据缺口可观测与 `code-bench` 回流飞轮** | 新增归属覆盖率看板与按「产品 → 子系统 → 仓库」聚合的缺口清单接口（区分 `UNMATCHED_NO_REPO_MODULE`、`UNMATCHED_NO_SUBDIR`、`AMBIGUOUS`），一键导出工单附件给 `code-bench` 补数 | 将“约一半 Proto 缺 `repo_id`”转化成可量化追踪、可分派到具体子系统负责人的治理闭环 |

> **关于 `D4` 的备选方案记录**：若业务要求在**完全不接入任何测试环境 / Agent** 的纯静态状态下就能预先手工编辑 `ModuleDependency`，可采用 **方案 B（`PROTO_DECLARED` 预置 + 首次发现原地升级）**——详见 `§8 Q1` 供架构师最终拍板，本 ADR 默认推荐对现有体系冲击最小、零裂脑风险的 **双层台账 + 运行期自动认领（方案 A）**。

---

## 3. 自动化全链路架构与治理分层

### 3.1 端到端自动化生成闭环

```mermaid
flowchart TD
    subgraph IN["上游事实源（SSOT）"]
        CB["code-bench: architecture_elements<br/>(module: repo_id, subdirectory, artifacts)"]
        GIT["Git 代码仓: .proto 源码<br/>(Stage A~C+: 去重 is_external_copy, 基座收割)"]
        AG["现网 Agent 发现 (L0 -> L1)<br/>(Process / ServicePlacement / ProcessDependency)"]
    end

    subgraph L1["层 1：设计期归属物化 (P0)"]
        RECON["ReconcileProtoFileOwnership<br/>(最长目录前缀 + extpg 豁免 + 歧义保护)"]
        PF_OWN["contract_proto_files<br/>(owner_element_id + 6 态 status)"]
        GAP["缺口聚合报表 -> code-bench 补数工单"]
        DOC["274 设计期服务台账<br/>活体文档 / MR 影响面 / 覆盖率"]
    end

    subgraph L2["层 2：运行期自动收敛 (P1)"]
        AUTO_BIND["高置信自动绑定引擎<br/>(ARTIFACT + SO_MAP + PROTO_INFERRED)"]
        AUTO_CLAIM["Enroll 同步自动认领<br/>(MATCHED_EXACT & BUSINESS -> 自动落定)"]
        INBOX["架构收件箱 (仅剩 <5% 例外)<br/>(AMBIGUOUS / CONTRACT_LIB / MULTI_IMPL / 漂移)"]
    end

    subgraph L3["层 3：拓扑自动生长 (P2)"]
        DEP_AUTO["dep_synthesis 自动依赖合成<br/>(单模块高置信直落 / 多模块 RPC 归因)"]
        TOPO_OUT["逻辑与物理分层拓扑<br/>(+ 只读 SCHEMA_IMPORT 叠加图层)"]
    end

    CB --> RECON
    GIT --> RECON
    RECON --> PF_OWN
    PF_OWN --> GAP
    PF_OWN --> DOC
    PF_OWN --> AUTO_BIND
    PF_OWN --> AUTO_CLAIM
    AG --> AUTO_BIND
    AG --> AUTO_CLAIM
    AUTO_CLAIM --> INBOX
    AUTO_BIND --> DEP_AUTO
    AUTO_CLAIM --> DEP_AUTO
    AG --> DEP_AUTO
    DEP_AUTO --> TOPO_OUT
    PF_OWN -. "ImportsJSON" .-> TOPO_OUT
```

### 3.2 自动化决策分层矩阵

为避免“全自动失控”或“全手工卡死”，每类写入动作均按置信度划定自动化边界，并赋予**人工纠偏锁定权**：

| 治理动作 | 自动落库条件（免人工点击） | 退回人工/收件箱条件 | 人工纠偏与防覆盖机制 |
| :--- | :--- | :--- | :--- |
| **Proto 文件归属模块** | `MATCHED_EXACT`（权威文件、非豁免、唯一非空 `subdirectory` 命中）或 `MATCHED_REPO_ROOT`（单模块仓唯一命中） | `AMBIGUOUS`（同深度多模块平票）、`UNMATCHED_*` | 管理员可手工指定 `owner_element_id` 并置 `owner_manual_override = true`；重算引擎跳过手工锁定行 |
| **服务认领 (`ModuleService`)** | CSG `Enroll` 经 `ADR-34` 命中 `.pb`（`EXACT`）且 `ProtoFile` 为 `MATCHED_EXACT`、模块为 `BUSINESS`、满足 `I4'` | `CONTRACT_LIB`（需建/归并 `ServiceContract` 多实现）、`AMBIGUOUS`、未匹配 `.pb`、跨模块冲突 | 通过 `source`/`claimed_by=0 (SYSTEM_AUTO)` 可追溯；人工 `Unclaim` 或改认领后写入锁定标记（或 `MANUAL` 覆盖），禁止自动任务回滚覆写 |
| **进程↔模块绑定 (`ModuleProcessBinding`)** | 三通道（`SO_MAP_MATCH`、`ARTIFACT_MATCH`、`PROTO_INFERRED`）任一通道唯一 `HIGH` 置信命中且无跨通道矛盾 | 同产物命中多模块（`MEDIUM`）、通道间结论冲突、目标模块为 `CONTRACT_LIB` | `binding_source` 区分自动来源与 `MANUAL`；人工删绑时自动记录 `ignored_binding_recs`，后续自动化严禁重复自动绑定 |
| **逻辑依赖 (`ModuleDependency`)** | 权威 `SHARED + CONFIRMED` 环境下，消费进程仅绑 1 个业务模块且存在活跃 `ProcessDependency`（`CSG_SUB` + 已归属 `Service`） | 消费进程承载多模块且 Stage 2 RPC 归因无法唯一定位（`AMBIGUOUS`）、违反分层门禁（`layer_level` 倒挂） | 人工裁决为 `IGNORED` 或 `VIOLATION` 写入 `contract_dependency_decisions` 后，自动合成永久跳过该边 |

---

## 4. 数据模型、约束与治理配置演进

### 4.1 `contract_proto_files` 归属物化列（零新增物理表）

严格遵守 `ADR-36` §3.1 隔离铁律：**不新增独立跨库外键**，仅在现有 [`models.ProtoFile`](../../models/git_repo.go#L450-L481)（`contract_proto_files`）上幂等扩展 6 列（继续维持 `48` 张 `contract_*` 自有表总量）：

| 列名 | 类型与约束 | 说明 |
| :--- | :--- | :--- |
| `owner_element_id` | `INTEGER NULL`（索引 `idx_contract_pfile_owner`） | 软引用 `architecture_elements.id`（`type = 'module'`，允许 `BUSINESS` 与 `CONTRACT_LIB`）；未匹配或豁免时为 `NULL` |
| `owner_match_status` | `VARCHAR(32) NOT NULL DEFAULT 'PENDING'`（`CHECK` 约束 + 索引） | 归属状态机，7 态枚举见 §4.2 |
| `owner_matched_subdir` | `VARCHAR(512) NOT NULL DEFAULT ''` | 命中的规范化子目录前缀（用于审计与前端归属证据展示） |
| `owner_candidates_json` | `JSONB NOT NULL DEFAULT '[]'` | 当状态为 `AMBIGUOUS` 时记录并列候选模块列表 `[{module_id, identifier, name, subdirectory, module_kind}]` |
| `owner_manual_override` | `BOOLEAN NOT NULL DEFAULT false` | 人工手工指定/清除归属后置 `true`，免疫自动重算引擎覆盖 |
| `owner_resolved_at` | `TIMESTAMPTZ NULL` | 最近一次归属计算/锁定时间戳 |

> **为何暂不在 `contract_proto_operations` 冗余 `owner_element_id`？**
> `ProtoOperation` 已通过 `schema_id -> ProtoSchema.git_repo_id` 与 `proto_file` 关联；在单次查询或内存索引构建时，通过 `(git_repo_id, file_path / clean_rel_path)` 批量映射 `contract_proto_files` 即可在毫秒级完成归属透出，避免同一文件归属变更时同步刷写历史多版本 `ProtoOperation` 带来的写放大。

### 4.2 归属状态机枚举 (`owner_match_status`)

| 状态值 | 含义 | 下游自动行为 |
| :--- | :--- | :--- |
| `PENDING` | 尚未执行归属计算（新同步或未触发对账） | 等待 Stage C+ / 对账器处理 |
| `MATCHED_EXACT` | 命中仓内唯一非空 `subdirectory`（排除共享基座/外部副本） | **允许自动认领、自动进程绑定、直出设计期服务目录** |
| `MATCHED_REPO_ROOT` | 仓内仅挂 1 个模块且其 `subdirectory` 为空，兜底命中 | 出现在设计期目录并标「仓根兜底」，运行期认领进收件箱确认 |
| `AMBIGUOUS` | 同最长子目录前缀命中 $\ge 2$ 个模块（或跨同路径平票） | 记录 `owner_candidates_json`，进收件箱/缺口报表待裁决 |
| `EXEMPT_SHARED_BASE` | 命中豁免目录规则（如 `**/extpg/**`）、`BASE_LIB` 虚拟仓或 `is_external_copy = true` | 明确排除在模块供给归属之外，不报缺口告警 |
| `UNMATCHED_NO_REPO_MODULE` | 所属平台仓在 `architecture_elements` 无任何模块挂载该 `repo_id` | 聚合进 `code-bench` 补数工单清单（高优先缺 `repo_id`） |
| `UNMATCHED_NO_SUBDIR` | 所属仓已有模块挂载 `repo_id`，但该 `.proto` 路径不落入任何已声明 `subdirectory` | 聚合进 `code-bench` 补数工单清单（缺 `subdirectory` 或拆模块） |

### 4.3 `contract_module_services`、`contract_module_process_bindings` 与 `contract_module_dependencies` 自动化溯源字段

为区分「系统高置信自动落库」与「人工手工确认/修改」，避免自动任务与人工意图打架：

1. **`contract_module_services`**：
   - 在 `claim_mode` / 审计维度标识自动认领（可新增可选列 `auto_claimed BOOLEAN NOT NULL DEFAULT false` 及 `claim_locked BOOLEAN NOT NULL DEFAULT false`）；
   - 当用户通过 `PUT` 修改归属模块或显式 `Unclaim` 时，自动置 `claim_locked = true`（或在审计/配置中登记排除键），防止下一次 CSG `Enroll` 或对账任务再次自动认领到原模块。
2. **`contract_module_process_bindings`**：
   - 已有 `binding_source`（`MANUAL | ARTIFACT_MATCH | SO_MAP_MATCH | PROTO_INFERRED | CLAIM_AUTO`）与 `confidence`（`HIGH | MEDIUM | LOW`）；
   - 自动绑定仅写入 `HIGH` 置信度条目；若用户删绑，自动写入 `product.<id>.ignored_binding_recs`（复用 [`binding_recommendation.go`](../../internal/server/topology/binding_recommendation.go#L105-L127) 既有存储键），自动绑定引擎在写库前必须过滤该忽略集合。
3. **`contract_module_dependencies`**：
   - 新增来源列 `dep_source VARCHAR(24) NOT NULL DEFAULT 'MANUAL'`（`MANUAL | AUTO_CSG_SYNTH | AUTO_RPC_ATTR`）；
   - 自动合成引擎严格跳过 `contract_dependency_decisions` 中已有 `IGNORED` 或 `VIOLATION` 裁决的 `(consumer_element_id, service_id)` 元组。

### 4.4 `proto-governance/v1` 新增自动化与豁免配置节

在 [`internal/server/gitclient/governance_config.go`](../../internal/server/gitclient/governance_config.go) 的 `GovernanceConfigDoc.Global` 下新增可选配置节 `ownership_attribution`（完全向后兼容，缺省使用安全默认值）：

```json
{
  "schema_version": "proto-governance/v1",
  "global": {
    "ownership_attribution": {
      "exempt_globs": [
        "**/extpg/**",
        "**/intpg/**",
        "**/include/**",
        "**/third_party/**"
      ],
      "allow_repo_root_fallback": true,
      "auto_claim_on_enroll": true,
      "auto_bind_process_high_conf": true,
      "auto_synthesize_single_module_dep": false
    }
  }
}
```

> **默认值说明**：`auto_claim_on_enroll` 与 `auto_bind_process_high_conf` 在 P1 验收开启；`auto_synthesize_single_module_dep` 先默认 `false`（或随 P2 灰度开启），支持按产品在治理配置抽屉一键切换。

---

## 5. 核心算法与架构不变量

### 5.1 归属物化算法 (`ReconcileProtoFileOwnership`)

对指定 `product_id` 下全量非手工锁定（`owner_manual_override = false`）的 `ProtoFile` 执行幂等计算：

1. **步骤 1 — 权威性与共享基座豁免前置过滤**：
   - 若 `pf.IsDeleted`：跳过或保持原状；
   - 若 `pf.IsExternalCopy || pf.IsHarvestedBase || pf.Category == models.ProtoCategoryBaseLib`：直接标为 `EXEMPT_SHARED_BASE`（`owner_element_id = NULL`）；
   - 通过 `GitRepo(pf.GitRepoID).PlatformRepoID` 反查 `PlatformRepoID`；若 `PlatformRepoID == 0 || PlatformRepoID == SystemSharedBasePlatformRepoID`：标为 `EXEMPT_SHARED_BASE`。
2. **步骤 2 — 路径归一化与目录豁免规则匹配**：
   - 取 `repoRelPath := posixClean(firstNonEmpty(pf.RepoFilePath, pf.CleanRelPath, pf.FilePath))`；
   - 使用 `doublestar` / 既有 glob 引擎匹配 `ownership_attribution.exempt_globs`（如 `**/extpg/**`）；命中即标 `EXEMPT_SHARED_BASE` 并结束。
3. **步骤 3 — 仓内模块检索与防吞噬护栏**：
   - 查找当前 `product_id` 下所有 `type = 'module'` 且 `repo_id == PlatformRepoID` 的 `PlatformArchElement`（排除已 `DETACHED` 模块，保留 `BUSINESS` 与 `CONTRACT_LIB`）：
   - 若候选模块列表为空：标为 **`UNMATCHED_NO_REPO_MODULE`**；
   - 若候选模块非空，先仅匹配 `posixClean(mod.Subdirectory) != ""` 的模块，采用**目录段边界最长前缀匹配**：
     - 判定条件：`repoRelPath == subDir || strings.HasPrefix(repoRelPath, subDir + "/")`（严格防止 `order` 误匹配 `order_v2/a.proto`）；
     - 选出命中 `len(subDir)` 最大的候选集合 `bestMods`：
       - `len(bestMods) == 1` → **`MATCHED_EXACT`**，`owner_element_id = bestMods[0].ID`；
       - `len(bestMods) > 1` → **`AMBIGUOUS`**，记录 `owner_candidates_json`，`owner_element_id = NULL`。
   - 若非空 `subdirectory` 均未命中，再检查空 `subdirectory` 模块（`subDir == ""`）：
     - **防吞噬铁律**：仅当 `allow_repo_root_fallback == true` **且**该 `PlatformRepoID` 下**全仓有且仅有 1 个模块**且其 `subDir == ""` 时，才判为 **`MATCHED_REPO_ROOT`**；
     - 若同仓存在其他带 `subdirectory` 的模块，空 `subdirectory` 模块**严禁兜底吞噬**未匹配路径，文件判为 **`UNMATCHED_NO_SUBDIR`**（若存在多个空 `subdirectory` 模块，判为 **`AMBIGUOUS`**）。

### 5.2 核心不变量

- **不变量 O-1（权威唯一与副本绝缘）**：被 Stage C+ 裁决为 `is_external_copy = true` 的引用副本**永不参与**模块服务供给归属，防止同一 `.proto` 拷贝在 N 个仓库中被重复认领为 N 个模块提供同一服务。
- **不变量 O-2（`CONTRACT_LIB` 隔离边界）**：允许 `ProtoFile.owner_element_id` 指向 `CONTRACT_LIB` 模块（完整回答“契约定义在哪个库模块”），但任何自动认领（`ModuleService`）或自动进程绑定（`ModuleProcessBinding`）遇到 `ModuleKind == CONTRACT_LIB` 时必须拦截分流：服务走 `ServiceContract` / `MULTI_INSTANCE_CONTRACT` 聚合，不生成业务 `PROVIDE` 与进程绑定。
- **不变量 O-3（物理一致性 `I4'` 守恒）**：自动认领服务到模块 `M` 时，若服务当前已有 `SHARED + CONFIRMED + ACTIVE` 的 `ServicePlacement`，同样遵守 `ADR-36` `I4'` 校验与 `auto_bind_process` 补绑逻辑；若自动绑定的进程与另一路径高置信信号发生冲突，则退回 `AMBIGUOUS` 进收件箱而非静默覆写。
- **不变量 O-4（人工优先于自动）**：凡 `owner_manual_override = true`、`claim_locked = true`、在 `ignored_binding_recs` 之中、或在 `contract_dependency_decisions` 中存在裁决的记录，所有自动化算子均必须只读跳过。

---

## 6. 全链路消费面、API 与前端体验影响

### 6.1 后端消费面改造矩阵

| 模块 / 文件 | 现有行为 | 改造后自动化行为 |
| :--- | :--- | :--- |
| [`internal/server/gitclient/pool_reconciler.go`](../../internal/server/gitclient/pool_reconciler.go)<br>[`internal/server/gitclient/workspace_publisher.go`](../../internal/server/gitclient/workspace_publisher.go) | Stage C+ / Stage ④ 结束后不计算模块归属 | 末尾自动触发 `ReconcileProtoFileOwnership` 刷新本产品受影响仓/全池 `ProtoFile` 归属 |
| [`internal/server/topology/arch_reconciler.go`](../../internal/server/topology/arch_reconciler.go) | 巡检 `architecture_elements` 仅校验删/改型/跨产品 | 缓存 `(repo_id, subdirectory)` 摘要对比；发现平台侧补录或修改时，自动增量触发 `ReconcileProtoFileOwnership` |
| [`internal/server/topology/binding_recommendation.go`](../../internal/server/topology/binding_recommendation.go) | 通道 3 现场联查 4 张表重算 `(repo_id, subdir)` 匹配 | 删除现场重算代码，直接读取 `ProtoFile.owner_element_id` 与 `owner_match_status`；高置信唯一组合支持在后台任务自动落定 `ModuleProcessBinding` |
| [`internal/server/discovery/enroll.go`](../../internal/server/discovery/enroll.go) | 纳管创建未认领 `ModuleService` 并做 `.pb` 撮合 | 撮合命中 `EXACT` 后顺查 `ProtoFile` 归属；命中 `MATCHED_EXACT` 且 `BUSINESS` 模块时（开关开启下）同步自动认领并自动补全 `ModuleProcessBinding` |
| [`internal/server/topology/catalog.go`](../../internal/server/topology/catalog.go) | 依赖 `ModuleService.IsClaimed()` 判断归属与子系统 | 新增「设计期归属（来自 `ProtoFile.owner_element_id`）」与「运行期实例（来自 `ModuleService`）」融合字段；274 个服务零认领即可按子系统/模块完整呈现 |
| [`internal/server/protodoc/extractor_service.go`](../../internal/server/protodoc/extractor_service.go) | `resolveSubsystemMap` 仅查已认领 `ModuleService` | 优先读运行期已认领模块，未认领时自动回退读取 `ProtoFile.owner_element_id` 所属子系统与模块负责人 |
| [`internal/server/decoder/breaking.go`](../../internal/server/decoder/breaking.go) | `FindAffectedDependentsForProduct` 仅查 `ModuleService`/`ModuleDependency` | 对未上线/未认领的变更 `.proto`，直接通过 `ProtoFile.owner_element_id` 定位供给方模块及 `owner_id` 发出破坏性变更告警 |
| [`internal/server/topology/dep_synthesis.go`](../../internal/server/topology/dep_synthesis.go) | 跳过未认领服务；合成建议全部等待手工审批 | 因 `Enroll` 已自动认领，下游依赖建议立刻涌现；单模块进程高置信边支持自动落库为 `ModuleDependency` |
| [`internal/server/dashboard/overview.go`](../../internal/server/dashboard/overview.go) | 仅按运行期认领计算服务覆盖 | 新增「设计期 Proto 归属覆盖率」指标，区分设计期契约归属与运行期实例上线率 |

### 6.2 新增与扩展 HTTP API 契约规划

所有接口挂载 `ProductContextMiddleware` 与对应 RBAC 守卫，遵循 `ADR-36` 产品域强隔离：

| Method | Path | 守卫 | 用途与返回要点 |
| :--- | :--- | :--- | :--- |
| `POST` | `/api/proto-ownership/reconcile` | `AdminOnly` | 手动触发当前产品全量归属物化重算（配合 `code-bench` 批量补数后立即可见），返回各状态分布计数与耗时 |
| `GET` | `/api/proto-ownership/gaps` | `JWT` | 按「子系统 → 仓库」聚合返回归属覆盖率及缺口明细（`UNMATCHED_NO_REPO_MODULE`、`UNMATCHED_NO_SUBDIR`、`AMBIGUOUS`、样例 `.proto` 路径、受影响服务数），支持导出 CSV/JSON 工单附件回流 `code-bench` |
| `PUT` | `/api/proto-files/:id/ownership` | `ModuleOwnerOrAdminGuard` / `AdminOnly` | 人工裁决歧义（`AMBIGUOUS`）或修正极少数 `0.34%` 特例，支持设置 `owner_element_id` 与 `manual_override = true`（或重置恢复自动重算） |
| `GET` | `/api/topology/schema-imports` | `JWT` | 按产品返回跨模块 `ProtoFile.ImportsJSON` 模型引用关系边（供 `/topology` 独立图层叠加查看，不混入 `ModuleDependency`） |

### 6.3 前端工作台减负方向

1. **统一契约目录（`/proto-catalog`）与模块详情页**：展示融合视图——模块详情页默认自动列出该模块「设计期供给的 Proto 服务清单（274 个立即有归属）」及「运行期已上线实例状态」，不再一片空白。
2. **架构收件箱（`/architecture` / Inbox）**：从“数百条机械认领/绑定”瘦身为**纯例外工作台**（仅展示 `AMBIGUOUS` 歧义裁决、`CONTRACT_LIB` 多实现聚合、多模块进程调用归因与 `code-bench` 缺 `repo_id` 提示）。
3. **拓扑画布（`/topology`）**：逻辑视图与物理视图支持基于自动认领、自动进程绑定与自动依赖合成直接长出完整调用拓扑；边与绑定卡片展示轻量化 `自动推导` / `人工锁定` 徽章，支持画布内右键直接改判 `忽略` / `违规` 并永久锁定；新增可选图层开关「显示 Proto 模型引用 (`SCHEMA_IMPORT`)」。

---

## 7. 分期实施路线 (`P0 ~ P2` / `M64 ~ M66`) 与验收标准

| 分期 | 里程碑 | 核心交付物 | 关键验收标准 (AC) |
| :---: | :---: | :--- | :--- |
| **`P0`** | **`M64`：设计期归属物化底座与数据回流闭环** | 1. `ProtoFile` 新增 6 个归属物化列及 `CHECK`/索引；<br>2. 实现 `ReconcileProtoFileOwnership`、`ownership_attribution` 豁免配置（预置 `**/extpg/**`）与三触发重算（Stage C+/④、`ArchElementSyncReconciler`、手工 API）；<br>3. 上线 `/api/proto-ownership/gaps` 缺口导出供 `code-bench` 开工单补齐 `repo_id`；<br>4. `catalog`、`protodoc`、`breaking`、`binding_recommendation` 消费切换至物化结果 | 1. `4,103` 个 Proto 与 `857` 个模块完成秒级全量物化，幂等可重复运行；<br>2. `extpg/` 与 `is_external_copy` 零误归属，Monorepo 空 `subdirectory` 零吞噬；<br>3. `274` 个服务在目录/活体文档立即带出所属模块与子系统（按当前 `code-bench` 补数进度覆盖），缺口清单可一键导出 |
| **`P1`** | **`M65`：运行期高置信自动认领与进程自动绑定** | 1. `Enroll` 撮合命中 `MATCHED_EXACT + BUSINESS` 时自动认领服务并补全 `ModuleProcessBinding`；<br>2. 后台周期/触发式高置信进程绑定自动收敛；<br>3. 完善自动来源标识、审计日志与人工纠偏锁定（`claim_locked` / `ignored_binding_recs`） | 1. CSG 现网发现后无需人工逐条确认，`contract_module_services` 已认领台账与实际发布服务对齐率 $>95\%$（剩余均为真实歧义/多实现/缺 `repo_id`）；<br>2. 人工解绑/改认领后再次发现不会被自动任务覆写；<br>3. `CONTRACT_LIB` 零误入运行期 `PROVIDE` |
| **`P2`** | **`M66`：逻辑依赖自动合成与拓扑自动生长** | 1. `dep_synthesis` 支持单模块消费进程高置信 `ProcessDependency` 自动合成 `ModuleDependency`（可配置开关）+ 多模块 Stage 2 RPC 归因推荐；<br>2. 新增 `/api/topology/schema-imports` 与前端「模型引用」只读叠加图层；<br>3. 拓扑画布自动/锁定徽章与原地改判交互 | 1. 接入环境并完成一轮发现后，`/topology` 自动渲染出模块间服务供给与依赖调用拓扑，无需手工画线；<br>2. 人工标注 `IGNORED`/`VIOLATION` 的边永久不被自动合成覆盖；<br>3. Proto `import` 引用边与业务 RPC 调用边严格分图层隔离，互不污染合规审计 |

---

## 8. 架构师评审拍板清单 (Open Questions for Architect Review)

请架构师在批准本 ADR 转为 `Accepted` 前，重点拍板以下 5 项决策边界：

| 编号 | 议题内容 | 候选方案对比 | 本 ADR 建议默认值 |
| :---: | :--- | :--- | :--- |
| **`Q1`** | **「设计期 274 服务」如何与 `contract_module_services` 衔接？** | **方案 A（双层台账 + `Enroll` 即自动认领）**：`274` 个设计期服务由已物化的 `ProtoOperation + ProtoFile` 直接呈现；`contract_module_services` 仅存运行期发现实例（保真 `ADR-34` `<服务名>-<实例名>`），CSG 发现后自动认领落库；<br>**方案 B（`PROTO_DECLARED` 预置 + 原地升级）**：编译归属后直接预插 `ModuleService(source='PROTO_DECLARED')`，首次 CSG 发现时再原地改写 `service_name` 为运行期真实名 | **建议方案 A**：完全不污染 `ADR-34` 线网服务名，杜绝预置名与运行期实例名（含多实例）裂脑与复杂回滚；除非团队强诉求在**完全无 Agent / 无运行环境**时就手工画静态 `ModuleDependency` |
| **`Q2`** | **是否正式修订 [`ADR-36`](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) D5，允许高置信推理直接自动落库？** | **选项 A（高置信自动落库 + 审计 + 人工纠偏锁定）**：`MATCHED_EXACT` 自动认领服务、三通道唯一 `HIGH` 置信自动绑定进程，允许极少数 `0.34%` 误差通过一键纠偏修正；<br>**选项 B（维持仅推荐不落库）**：全部停留在收件箱等待人工点确认 | **建议选项 A**：实测误判率仅 `0.34%`，自动落库是实现“架构与拓扑自动化生成、减少人工工作量”的核心杠杆，且纠偏锁定机制可兜底安全 |
| **`Q3`** | **单模块消费进程的 `ProcessDependency` 是否在 P2 默认自动合成为 `ModuleDependency`？** | **选项 A（可配置自动合成）**：通过治理配置 `auto_synthesize_single_module_dep` 控制，单模块进程高置信 CSG 订阅边直接生成 `ModuleDependency(dep_source='AUTO_CSG_SYNTH')` 并在拓扑自动绘出，支持画布内一键标为 `IGNORED`/`VIOLATION`；<br>**选项 B（保持收件箱一键全部批准）**：自动认领后仍须在收件箱批复依赖边才入 `ModuleDependency` | **建议选项 A（带开关灰度启用）**：单模块进程下消费模块唯一确定，自动合成可直接达成“发现即出拓扑”；P1 先验证认领与绑定准确率，P2 开启依赖自动合成开关 |
| **`Q4`** | **Proto `import` 关系在拓扑中如何定位？** | **选项 A（独立只读 `SCHEMA_IMPORT` 图层）**：`ModuleDependency` 严格只表达 RPC 调用依赖；Proto 间 `import` 作为模型依赖单独图层展示，不参与运行期一致性校验；<br>**选项 B（将 Proto `import` 直接写入 `ModuleDependency` 候选）** | **建议选项 A**：C++ 跨服务 RPC 调用多不体现在 `.proto` `import` 中，而 `.proto` `import` 大量指向公共消息定义，混合会严重误导调用拓扑与 `F-27` 越权审计 |
| **`Q5`** | **共享基座豁免目录与 `code-bench` 补数如何协同推进？** | 1. 确认除 `**/extpg/**`、`**/intpg/**`、`**/include/**`、`**/third_party/**` 外，现网还有哪些跨模块重复出现的共享 proto 目录需默认加入 `exempt_globs`；<br>2. 确认 `P0` 导出缺口清单后，由 `code-bench` 侧组织补充缺失 `repo_id` 的工单节奏与负责人范围 | **建议 P0 优先上线缺口导出 API**：先拿现网真实数据跑出按子系统聚合的 Top 缺口仓清单，一次性精准派单给对应子系统负责人补齐 |
