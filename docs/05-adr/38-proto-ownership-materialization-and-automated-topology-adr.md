# ADR-38：基于 `(repo_id, subdirectory)` 连接键物化的 Proto 归属自动推导与架构拓扑自动生成架构决策

- **文档编号**：`38-proto-ownership-materialization-and-automated-topology-adr.md`
- **文档版本**：`v0.2.1`
- **日期**：`2026-12-08`
- **决策状态**：`Partially Superseded`
- **条款调整**　保留归属物化和人工锁定。提交 `f7b0340` 停用 `SO_MAP_MATCH`，当前推荐和供给线索见[架构设计 §8～9](../02-design/03-architecture-elements-and-topology.md)。
- **关联交付记录**　[M64～M66](../04-tasks/02-archive/10-m64-m66-ownership.md#m64)
- **关联特性**：`F-01`（平台逻辑架构映射）、`F-02`（模块服务契约）、`F-04`（分层复合架构拓扑）、`F-05`（实测调用拓扑还原）、`F-18`（活体参考文档与契约血缘）、`F-26`（MR 破坏性变更影响面）、`F-33`（CSG 现网服务自动发现）
- **关联设计**：[`01-system-architecture.md`](../02-design/01-system-architecture.md)、[`03-architecture-elements-and-topology.md`](../02-design/03-architecture-elements-and-topology.md)、[`04-control-plane-and-web-console.md`](../02-design/04-control-plane-and-web-console.md)、[`05-database-schema.md`](../02-design/05-database-schema.md)、[`01-http-api-contract.md`](../03-api/01-http-api-contract.md)
- **演进关系**：
  - **衔接 [`ADR-16`](./16-multi-implementation-service-contract-adr.md)**：保留 `CONTRACT_LIB`（纯契约接口库）与 `BUSINESS`（运行期业务模块）角色分离，设计期归属可落定到 `CONTRACT_LIB`，但向运行期 `PROVIDE` 投影时严格分流至 `ServiceContract` / `MULTI_INSTANCE_CONTRACT`，严禁 `CONTRACT_LIB` 承接运行期服务供给或进程绑定；
  - **演进 [`ADR-24`](./24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md)**：解除依赖合成引擎对人工认领的前置卡点，打通“设计期归属物化 → 运行期服务自动认领 → `ProcessDependency` 自动合成为 `ModuleDependency`”的拓扑自动生长闭环；
  - **延续 [`ADR-28`](./28-uservice-normalization-pg-flattening-and-compile-closure-adr.md) 与 [`ADR-29`](./29-proto-contract-pipeline-closure-and-ia-redesign-adr.md)**：在 Stage C+ 全池仲裁（`is_external_copy` 去重与 `is_harvested_base` 基座收割）之后计算并持久化权威文件归属；将显式共享基座豁免与未豁免跨仓重复供给副本分离，形成 `exempt_globs` 运营闭环；
  - **演进 [`ADR-34`](./34-runtime-service-instance-naming-convention-adr.md)**：坚守 `contract_module_services.service_name` 存储线网 `<ShortServiceName>-<InstanceName>` 的规范；在 `Tier 1c` 多包同名短名冲突场景新增供给仓/模块交集消歧信号（`SupplyHint`），高置信唯一命中即直接升格 `EXACT`；
  - **衔接 [`ADR-35`](./35-proto-source-remediation-and-plan-apply-governance-adr.md)**：未豁免的跨仓分叉/冗余拷贝重复供给侦测工单，除支持一键加入共享基座豁免外，可直接转入 `RemediationPlan` 进行源码整改清理；
  - **局部修订 [`ADR-36`](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) D5**：延续 `code-bench` 只读逻辑架构 SSOT、`product_id` 隔离与跨库软引用红线；将 `ADR-36` D5 原先保守的「只推荐、不静默落库」正式修订为**「高置信自动收敛落库 + 人工纠偏锁定 + 低置信/歧义进收件箱」**，把架构元素与拓扑的人工维护成本降至近乎零。

### 修订记录

| 版本 | 日期 | 修订说明 |
| :--- | :--- | :--- |
| `v0.1.0` | `2026-12-08` | 初稿：依据架构师核心洞察与全仓实测数据，提出以 `(repo_id, subdirectory)` 连接键物化为底座的设计期归属持久化、运行期自动认领、三通道高置信进程自动绑定、逻辑依赖自动合成与 `code-bench` 数据回流闭环方案。 |
| **`v0.2.0`** | **`2026-12-08`** | **评审吸纳与定稿闭环 (`Accepted`)**：<br>1. **新增 `MATCHED_SUBSYSTEM_FALLBACK` 子系统级回退归因（`D1` / §4.2）**：针对 68 个“有 proto 无模块”但 100% 已绑 `subsystem_element_id` 的仓（2,196 个文件），增加正交列 `owner_subsystem_element_id` 与 `owner_gap_reason`，仅用于文档/目录/大盘只读展示与按子系统派单，严禁用于自动认领、进程绑定与依赖合成；<br>2. **新增 `ADR-34` Tier 1c 供给消歧信号 `SupplyHint`（`D8` / §5.2）**：在 `proto_match.go` 新增 `MatchWithHint`，利用进程高置信归属模块/仓与冲突候选 `.proto` 的供给模块/仓做分层交集，唯一命中即升格 `EXACT`，突破多包同名短名死角；<br>3. **新增重复供给侦测与运营闭环（`D9` / §5.3）**：将 `EXEMPT_SHARED_BASE` 与 `EXTERNAL_COPY` 分离；在 `RECONCILE` 阶段基于 R3 `PoolConflictEntry` 侦测未豁免的多仓重复供给路径，支持一键反哺追加 `exempt_globs` 或转入 `ADR-35` 源码整改；<br>4. **新增 §9 附录 A 实证验收基线 SQL 口径**：固化 `SQL-1 ~ SQL-5` 五条可重放验证 SQL，覆盖 9 态分布、歧义率、重复供给、服务覆盖比与幂等回归校验；<br>5. **`Q1 ~ Q5` 全部按建议方案拍板采纳（§8）**。 |
| **`v0.2.1`** | **`2026-12-08`** | **明确未来 TODO 与本期不实施边界（§7.1）**：记录「跨 Agent（多机 / 跨 LDC）依赖解析 (`TODO-1`)」与「源码侧消费者静态扫描 (`TODO-2 / Out of Scope`)」，明确标记当前均不实施，作为后续按需演进的 TODO 储备项。 |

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
        MAT["ProtoFile 归属物化引擎<br/>(9 态 + 子系统回退 + 重复侦测)"]
        CAT2["设计期服务台账 274 条<br/>(活体文档 / MR影响面 / 缺口派单)"]
        CSG2["CSG 发现 + Tier1c SupplyHint<br/>(自动认领 + 补全进程绑定)"]
        TOPO["dep_synthesis 自动合成<br/>(逻辑/物理拓扑自动长出)"]

        CB2 --> MAT
        MAT --> CAT2
        MAT --> CSG2
        CSG2 --> TOPO
    end
```

### 1.2 实测数据与现状代码审计矩阵

基于现网与共享库（`codeshield`）实测基线统计：
- 库中已有 **`857` 个模块**挂载了 `(repo_id, subdirectory)`，**`4,103` 个 Proto 文件**带有仓内路径，前缀命中率 **`46.5%`**；
- 实测通过 `(repo_id, subdirectory)` 追溯归属的**歧义/误判率仅为 `0.34%`**，几乎是确定性映射；
- **`68` 个“有 proto 但未挂模块”的仓**（涉及 **`2,196` 个 Proto 文件**），其 `subsystem_element_id` 已 **100% 绑定**；
- 事后分析挖出 **`94` 条双仓重复供给路径**，未进入豁免清单时无法自动识别是基座还是非法拷贝；
- 经 Proto 流水线已产出 **`274` 个服务**，但 `contract_module_services` 台账仅有 **`4` 条**已归属记录。

逐文件核查现有代码库后，确认以下 **8 处结构性断点（`G-01` ~ `G-08`）**：

| 编号 | 模块 / 代码位置 | 现状问题 | 对自动化的阻塞影响 |
| :---: | :--- | :--- | :--- |
| **`G-01`** | [`models/git_repo.go`](../../models/git_repo.go#L450-L481) (`ProtoFile`)<br>[`models/proto_schema.go`](../../models/proto_schema.go#L68-L85) (`ProtoOperation`) | 模型未存储 `owner_element_id`、`owner_subsystem_element_id`、`owner_match_status` 等归属物化字段 | Proto 文件与编译出的 Service 从诞生起不知道自己属于哪个模块或子系统 |
| **`G-02`** | [`internal/server/topology/binding_recommendation.go`](../../internal/server/topology/governance/binding_recommendation.go#L492-L709)（通道 3 `PROTO_INFERRED`） | 每次请求现场全量扫表倒推，返回 DTO 后即丢弃；且存在 **3 处隐患**：① 查 `ProtoFile` 未过滤 `is_deleted = false AND is_external_copy = false`（可能拿副本路径乱匹配）；② `subDir == ""` 时赋 `prefixLen = 0`（在 Monorepo 部分模块缺 `repo_id` 时会错误吞噬全仓 Proto）；③ 同深度多模块平票时静默取 `bestMods[0]` | 重算开销大、结果不可复用、无法产出缺口审计，且在 Monorepo 缺数据时误匹配风险高 |
| **`G-03`** | [`internal/server/topology/dep_synthesis.go`](../../internal/server/topology/governance/dep_synthesis.go#L157) | 第 157 行硬性拦截 `if pd.Service == nil \|\| !pd.Service.IsClaimed() { continue }` | 服务台账只有 4 条已认领，导致运行期观测到的 `ProcessDependency` 几乎全被丢弃，无法自动合成逻辑依赖拓扑 |
| **`G-04`** | [`catalog.go`](../../internal/server/topology/catalog/catalog_radar.go#L88-L110) / [`overview.go`](../../internal/server/dashboard/overview.go#L406-L446)<br>[`extractor_service.go`](../../internal/server/protodoc/extractor_service.go#L88-L125) / [`breaking.go`](../../internal/server/decoder/breaking.go#L796-L801) | 统一服务目录、大盘健康分、活体文档子系统归属及 MR 破坏性变更影响面全部强依赖 `contract_module_services.module_element_id IS NOT NULL`；且未利用 `GitRepo.SubsystemElementID` 做展示层托底 | 270 个已供给服务在目录和文档中呈「未认领/无归属」，68 仓 2,196 个文件本可知晓所属子系统却全部显示“无归属” |
| **`G-05`** | [`ADR-36`](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) D5 策略约束 | 规定三通道推理「只推荐、不静默落库」，强制所有服务认领与进程绑定必须经人工在收件箱逐批确认 | 即使准确率高达 `99.66%` 仍要求海量手工点击，难以实现“零手工拓扑生成” |
| **`G-06`** | 上游数据缺失与共享目录冲突 | 无专门的数据缺口聚合报表；`extpg/` 等共享基座目录缺少归属豁免策略 | 无法精准向 `code-bench` 开工单回流补齐 `repo_id`，共享目录文件会反复污染候选匹配 |
| **`G-07`** | [`internal/server/topology/proto_match.go`](../../internal/server/topology/catalog/proto_match.go#L119-L150)（ADR-34 Tier 1c） | 多包同名短名冲突时仅能返回 `ConflictCandidates`，无从利用“进程所属仓/模块 ↔ `.proto` 供给仓/模块”交集消歧 | 在无 RPC 调用记录计算 `FINGERPRINT` 前无法拿到 `EXACT`，直接卡住 `Enroll` 自动认领 |
| **`G-08`** | [`internal/server/gitclient/pool_reconciler.go`](../../internal/server/gitclient/pool/reconciler_inmem.go#L838-L869)（R3 仲裁） | 虽已在内部生成 `PoolConflictEntry`，但未在归属层对「显式豁免基座」与「未豁免跨仓重复供给副本」做区分与工单闭环 | 新增的未豁免跨仓拷贝或分叉 `.proto`（如 94 条双仓路径）可能静默穿过，既不归属也不告警 |

### 1.3 否决方案永久记录 (Rejected Alternatives)

| 被否决方案 | 否决理由 |
| :--- | :--- |
| **`R1`：Proto 编译时直接向 `contract_module_services` 静默插入 `{package}.{Service}` 作为 `PROVIDE`** | **直接破坏 `ADR-34` 与 `ADR-16`**：① 运行期 CSG 采集到的 `service_name` 主形态是 `<ShortServiceName>-<InstanceName>`（如 `AccountService-LocalAccountService`、`PaymentService-WeChat`），编译期并不知道运行期实例后缀；强行写入契约全名后，CSG `Enroll` 时因 `service_name` 不匹配会再新建未认领行，造成“一服务两行”台账裂脑；② 若目标模块在 `code-contract` 是 `CONTRACT_LIB`，直接写 `PROVIDE` 违反 `ADR-16` 禁令。 |
| **`R2`：仅在 Git Sync / Proto 编译钩子中单次计算归属** | `architecture_elements` 由 `code-bench` 独立维护。后续通过工单在 `code-bench` 补录 `repo_id` 与 `subdirectory` 时，Git 仓并不会产生新 commit；若只在编译时计算一次，补数后归属仍不会刷新。 |
| **`R3`：将 `ProtoFile.ImportsJSON` 直接转换为 `contract_module_dependencies`（RPC 调用依赖）** | 语义混淆严重：`a.proto` `import` `b.proto` 绝大多数是复用公共结构体/枚举（Schema 依赖）；而业务进程 A 调用 B 的 RPC 时，C++ 源码通常 `#include` B 生成的头文件，A 自己的 `.proto` 中根本没有该 `import`。混用会导致业务调用拓扑充斥大量虚假依赖边。 |
| **`R4`：在匹配逻辑中硬编码跳过 `extpg`，并在同深度多模块平票时按最小 `ID` 盲选** | 硬编码不可维护且覆盖不了其他共享基座目录；多模块平票盲选会掩盖配置缺陷，必须显式标为 `AMBIGUOUS` 保留候选集供裁决。 |
| **`R5`：将 `MATCHED_SUBSYSTEM_FALLBACK` 直接用于服务自动认领或依赖合成，或用其覆盖缺口原因** | 违背“模糊归因不固化为台账”底线（同一子系统下往往有数十个模块，回退到子系统不能确定具体供给模块）；且必须保留 `owner_gap_reason`，不能因为知道子系统就掩盖 `code-bench` 缺少模块 `repo_id` 的问题。 |

---

## 2. 核心架构决策矩阵 (Decisions)

为贯彻「**高置信全自动收敛 + 展示层降级托底 + 例外最小化人工裁决**」原则，正式确定以下 9 项架构决策（`D1 ~ D9`）：

| 编号 | 决策领域 | 选定方案（已采纳） | 核心收益与边界约束 |
| :---: | :--- | :--- | :--- |
| **`D1`** | **设计期归属物化层（含子系统回退）** | 在 `contract_proto_files` 持久化 **8 列**（零新增物理表，维持 `48` 张自有表）：`owner_element_id`、`owner_subsystem_element_id`、`owner_match_status`（9 态 MECE）、`owner_gap_reason`、`owner_matched_subdir`、`owner_candidates_json`、`owner_manual_override`、`owner_resolved_at`。当模块未命中但 `GitRepo.SubsystemElementID != NULL` 时落 `MATCHED_SUBSYSTEM_FALLBACK` + `owner_subsystem_element_id`（`owner_element_id = NULL`） | Proto 与 `ProtoOperation` 从诞生起即携带模块或子系统归属；68 个无模块仓的 2,196 个文件在文档/目录/大盘立即呈现子系统归属，同时严格禁止子系统回退用于自动认领/进程绑定/依赖合成 |
| **`D2`** | **权威筛选、豁免拆分与防吞噬护栏** | 仅对 `is_deleted = false` 且非 `BASE_LIB` 虚拟仓文件做模块归属；严格拆开「命中 `ownership_attribution.exempt_globs`（如 `**/extpg/**`）的 `EXEMPT_SHARED_BASE`」与「未豁免的 R3 降级跨仓副本 `EXTERNAL_COPY`」；空 `subdirectory` 仅在该仓唯一挂有 1 个模块时生效，绝不吞噬 Monorepo；平票必落 `AMBIGUOUS`；允许 `CONTRACT_LIB` 参与设计期归属 | 彻底消除外部副本、共享基座、Monorepo 根路径吞噬与盲选误归属，且避免未豁免跨仓重复供给静默穿过 |
| **`D3`** | **三触发幂等重算引擎** | 抽离纯幂等函数 `ReconcileProtoFileOwnership`，由三处触发：① Proto Stage C+ / Stage ④ 发布末尾；② [`ArchElementSyncReconciler`](../../internal/server/topology/governance/arch_reconciler.go#L38) 检测 `architecture_elements.(repo_id, subdirectory)` 或 `GitRepo.SubsystemElementID` 变更自动重算；③ 管理员接口手动触发 | 无论新合入 `.proto` 还是 `code-bench` 工单回流补齐 `repo_id`/`subdirectory`，归属全自动增量刷新；尊重 `owner_manual_override = true` 永不覆写 |
| **`D4`** | **双层台账 + 高置信运行期自动认领（修订 `ADR-36` D5）** | **采纳双层台账方案**：`274` 个设计期服务由已物化 `ProtoOperation + ProtoFile` 直接呈现；`contract_module_services` 保真 `ADR-34` 线网真实名。CSG `Enroll` 经撮合命中 `EXACT` 且 `ProtoFile.owner_match_status == MATCHED_EXACT`、`ModuleKind == BUSINESS`、满足 `I4'` 时，**默认自动落定认领与宿主进程补绑**（可审计、支持人工纠偏锁定）；`MATCHED_SUBSYSTEM_FALLBACK` / `CONTRACT_LIB` / `AMBIGUOUS` 严禁自动认领 | 零破坏 `ADR-34` 与 `ADR-16`，消除 99% 手工服务认领点击，且绝不污染线网服务名 |
| **`D5`** | **物理绑定与逻辑拓扑全自动生长** | 联合通道 1（`ARTIFACT_MATCH` 精确唯一）、通道 2（`SO_MAP_MATCH` 精确唯一）与通道 3（`PROTO_INFERRED` 精确唯一）自动收敛 `ModuleProcessBinding`；[`dep_synthesis.go`](../../internal/server/topology/governance/dep_synthesis.go) 在开启 `auto_synthesize_single_module_dep` 时对单模块消费进程的高置信 `ProcessDependency` 自动合成 `ModuleDependency`（标注 `dep_source = AUTO_CSG_SYNTH`，支持人工改判 `IGNORED`/`VIOLATION` 锁定），多模块进程结合 Stage 2 RPC 调用链归因消歧 | 实现从「代码仓 + 现网发现 → 模块进程绑定 → 服务归属 → 逻辑依赖边 → 分层拓扑图」的全链路无人值守自动生长 |
| **`D6`** | **调用拓扑与 Schema 引用分层解耦** | `contract_module_dependencies` 严格只表达运行期 RPC 调用依赖（CSG `SUB`、`RPC_OBSERVED` 或显式声明）；`ProtoFile.ImportsJSON` 跨模块引用单独透出为拓扑可选只读图层 `SCHEMA_IMPORT` | 保持调用拓扑与 `F-27` / 分层防倒挂合规审计语义绝对纯净 |
| **`D7`** | **数据缺口可观测与 `code-bench` 回流飞轮** | 新增归属覆盖率看板与按「产品 → 子系统 → 仓库」聚合的缺口清单接口（按 `owner_gap_reason` 区分 `NO_REPO_MODULE` / `NO_SUBDIR` 与 `AMBIGUOUS`），支持一键导出工单附件给 `code-bench` 补数；结合附录 A 5 条基线 SQL 量化追踪收敛曲线 | 让 `code-bench` 补数与 68 仓收敛过程可度量、可派单、可回归对账 |
| **`D8`** | **`ADR-34` Tier 1c 供给消歧信号 (`SupplyHint`)** | 扩展 [`proto_match.go`](../../internal/server/topology/catalog/proto_match.go) 的 `ProtoMatchIndex` 索引候选契约的 `(owner_element_id, platform_repo_id)`，新增 `MatchWithHint(serviceName, recOps, hint *ProtoMatchSupplyHint)`：多包同名短名冲突时，用进程高置信归属（确认绑定 > `SO_MAP` > 精确 `ARTIFACT`，禁模糊前缀）依次做**模块级交集 → 仓级交集**，唯一命中即升格为 `EXACT`（标记 `DisambiguationSource = "SUPPLY_HINT"`），`FINGERPRINT` 退居兜底 | 把通道 1/2 与通道 3 证据前移复用至 `ADR-34` 撮合层，打通多包短名冲突下的全自动 `EXACT` 认领 |
| **`D9`** | **重复供给侦测工单与 `exempt_globs` 运营闭环** | 在 Stage C+ `RECONCILE` 阶段复用 R3 [`PoolConflictEntry`](../../internal/server/gitclient/pool/reconciler_inmem.go#L137-L148)，对 `distinct(git_repo_id) > 1` 且未命中 `exempt_globs`、未手工 `ProtoImportOwner(source='MANUAL')` 裁决的路径产出「重复供给」治理工单（附两侧仓、路径、`ContentIdentical` 与 `SymbolDiff`），提供双出口闭环：① 确认为基座 → 一键追加至 `exempt_globs`；② 确认为分叉/冗余拷贝 → 转入 [`ADR-35`](./35-proto-source-remediation-and-plan-apply-governance-adr.md) 整改计划 | 把 `exempt_globs` 从静态“人工先验清单”升级为“侦测驱动的运营闭环”，及时拦截类似 94 条双仓路径的新增跨仓复制 |

---

## 3. 自动化全链路架构与治理分层

### 3.1 端到端自动化生成闭环

```mermaid
flowchart TD
    subgraph IN["上游事实源（SSOT）"]
        CB["code-bench: architecture_elements<br/>(module: repo_id, subdirectory, artifacts)"]
        GIT["Git 代码仓 + GitRepo<br/>(subsystem_element_id + Stage A~C+ R3 仲裁)"]
        AG["现网 Agent 发现 (L0 -> L1)<br/>(ObservedExePath / .so / ServicePlacement / ProcessDep)"]
    end

    subgraph L1["层 1：设计期归属物化与侦测闭环 (P0)"]
        RECON["ReconcileProtoFileOwnership<br/>(精确匹配 + 豁免/副本分离 + 子系统回退)"]
        PF_OWN["contract_proto_files (9 态 + owner_subsystem_element_id)"]
        DUP["R3 重复供给侦测工单<br/>(ContentIdentical / SymbolDiff)"]
        GAP["缺口派单 (NO_REPO_MODULE / NO_SUBDIR) -> code-bench"]
        DOC["274 设计期服务台账<br/>活体文档 / MR 影响面 / 大盘展示"]
    end

    subgraph L2["层 2：运行期 Tier 1c 消歧与自动收敛 (P1)"]
        HINT["Tier 1c SupplyHint 消歧<br/>(进程归属模块/仓 ∩ 候选 Proto 供给模块/仓 -> EXACT)"]
        AUTO_BIND["三通道高置信自动绑定引擎<br/>(ARTIFACT + SO_MAP + PROTO_INFERRED)"]
        AUTO_CLAIM["Enroll 同步自动认领<br/>(仅 MATCHED_EXACT & BUSINESS -> 自动落定)"]
        INBOX["架构收件箱 (仅剩极少数例外)<br/>(AMBIGUOUS / CONTRACT_LIB / MULTI_IMPL / SUBSYSTEM_FALLBACK)"]
    end

    subgraph L3["层 3：拓扑自动生长 (P2)"]
        DEP_AUTO["dep_synthesis 自动依赖合成<br/>(单模块高置信直落 / 多模块 RPC 归因)"]
        TOPO_OUT["逻辑与物理分层拓扑<br/>(+ 只读 SCHEMA_IMPORT 叠加图层)"]
    end

    CB --> RECON
    GIT --> RECON
    RECON --> PF_OWN
    GIT --> DUP
    DUP -->|"确认为基座"| EXEMPT["追加 exempt_globs 并重算"]
    EXEMPT --> RECON
    DUP -->|"确认为拷贝"| REM["转入 ADR-35 源码整改"]
    PF_OWN --> GAP
    PF_OWN --> DOC
    PF_OWN --> HINT
    PF_OWN --> AUTO_BIND
    AG --> HINT
    HINT --> AUTO_CLAIM
    PF_OWN --> AUTO_CLAIM
    AG --> AUTO_BIND
    AUTO_CLAIM --> INBOX
    AUTO_BIND --> DEP_AUTO
    AUTO_CLAIM --> DEP_AUTO
    AG --> DEP_AUTO
    DEP_AUTO --> TOPO_OUT
    PF_OWN -. "ImportsJSON" .-> TOPO_OUT
```

### 3.2 自动化决策分层矩阵

| 治理动作 | 自动落库条件（免人工点击） | 降级托底 / 退回人工条件 | 人工纠偏与防覆盖机制 |
| :--- | :--- | :--- | :--- |
| **Proto 文件模块归属** | `MATCHED_EXACT`（权威非豁免文件命中唯一非空 `subdirectory`）或 `MATCHED_REPO_ROOT`（单模块仓唯一命中） | 模块未命中但仓已绑子系统 → 落 **`MATCHED_SUBSYSTEM_FALLBACK`**（仅只读展示）；平票 → `AMBIGUOUS`；未豁免跨仓副本 → `EXTERNAL_COPY` + 重复供给侦测 | 管理员手工指定 `owner_element_id` 后置 `owner_manual_override = true`；重算引擎跳过手工锁定行 |
| **`Tier 1c` 短名冲突消歧** | 多包同名短名冲突时，`SupplyHint` 与候选契约模块级/仓级交集唯一命中（`len == 1`）→ 升格 `EXACT` | 交集为 `0` 或 `> 1` → 安全回落 `FINGERPRINT` → `ConflictCandidates` | 人工在收件箱/目录确认 `.pb` 全名写入 `ModuleService.proto_service_name` 并锁定 |
| **服务认领 (`ModuleService`)** | `Enroll` 经撮合命中 `EXACT`（含 `SupplyHint` 升格）且 `ProtoFile` 为 `MATCHED_EXACT`、模块为 `BUSINESS`、满足 `I4'` | `MATCHED_SUBSYSTEM_FALLBACK`（严禁认领）、`CONTRACT_LIB`（转 `ServiceContract` 多实现）、`AMBIGUOUS`、未匹配 `.pb` | 审计标明自动认领；人工 `Unclaim` 或改认领后置 `claim_locked = true`，禁止自动任务覆写 |
| **进程↔模块绑定 (`ModuleProcessBinding`)** | 三通道任一通道唯一 `HIGH` 置信命中且无跨通道矛盾（且非 `MATCHED_SUBSYSTEM_FALLBACK`） | 同产物命中多模块（`MEDIUM`）、通道冲突、目标模块为 `CONTRACT_LIB` | `binding_source` 溯源；人工删绑自动写入 `ignored_binding_recs`，禁止重复自动绑定 |
| **逻辑依赖 (`ModuleDependency`)** | `SHARED + CONFIRMED` 环境下，消费进程仅绑 1 个业务模块且存在活跃 `ProcessDependency`（`CSG_SUB` + 已模块级认领 `Service`） | 消费进程承载多模块且 Stage 2 RPC 归因不唯一、服务未模块级认领、违反分层门禁 | 人工裁决 `IGNORED` 或 `VIOLATION` 写入 `contract_dependency_decisions` 后，自动合成永久跳过 |
| **重复供给治理** | `RECONCILE` 自动侦测未豁免 `distinct(git_repo_id) > 1` 冲突组并产出工单（带 `ContentIdentical` 与 `SymbolDiff`） | 需架构师/仓负责人判断是“共享基座”还是“冗余/分叉拷贝” | 确认基座一键追加 `exempt_globs`；确认拷贝转 `ADR-35` 整改或 `ProtoImportOwner(MANUAL)` 裁决 |

---

## 4. 数据模型、约束与治理配置演进

### 4.1 `contract_proto_files` 归属物化列（零新增物理表）

严格遵守 `ADR-36` §3.1 隔离铁律：**不新增独立跨库外键**，仅在现有 [`models.ProtoFile`](../../models/git_repo.go#L450-L481)（`contract_proto_files`）上幂等扩展 **8 列**（继续维持 `48` 张 `contract_*` 自有表总量）：

| 列名 | 类型与约束 | 说明 |
| :--- | :--- | :--- |
| `owner_element_id` | `INTEGER NULL`（索引 `idx_contract_pfile_owner`） | 软引用 `architecture_elements.id`（`type = 'module'`，允许 `BUSINESS` 与 `CONTRACT_LIB`）；`MATCHED_SUBSYSTEM_FALLBACK`、未匹配、豁免或副本时为 `NULL` |
| `owner_subsystem_element_id` | `INTEGER NULL`（索引 `idx_contract_pfile_sub_owner`） | 软引用 `architecture_elements.id`（`type = 'subsystem'`）；模块命中时由模块祖先推导填充，模块未命中时回退取 `GitRepo.SubsystemElementID` |
| `owner_match_status` | `VARCHAR(32) NOT NULL DEFAULT 'PENDING'`（`CHECK` 约束 + 索引） | 9 态 MECE 归属状态机，枚举见 §4.2 |
| `owner_gap_reason` | `VARCHAR(32) NOT NULL DEFAULT ''`（`CHECK IN ('','NO_REPO_MODULE','NO_SUBDIR')`） | 正交缺口原因：即便状态落入 `MATCHED_SUBSYSTEM_FALLBACK`，仍精确保留缺模块 `repo_id` 还是缺 `subdirectory`，保证派单不失真 |
| `owner_matched_subdir` | `VARCHAR(512) NOT NULL DEFAULT ''` | 命中的规范化子目录前缀（用于审计与前端归属证据展示） |
| `owner_candidates_json` | `JSONB NOT NULL DEFAULT '[]'` | 当状态为 `AMBIGUOUS` 时记录并列候选模块列表 `[{module_id, identifier, name, subdirectory, module_kind}]` |
| `owner_manual_override` | `BOOLEAN NOT NULL DEFAULT false` | 人工手工指定/清除归属后置 `true`，免疫自动重算引擎覆盖 |
| `owner_resolved_at` | `TIMESTAMPTZ NULL` | 最近一次归属计算/锁定时间戳 |

> **为何不冗余扩展 `contract_proto_operations`？**
> `ProtoOperation` 已通过 `schema_id -> ProtoSchema.git_repo_id` 与 `proto_file` 关联；查询或构索引时批量映射 `contract_proto_files` 即可毫秒级透出模块与子系统归属，避免同一文件归属变更时同步刷写历史多版本 `ProtoOperation` 带来的写放大。

### 4.2 归属状态机枚举 (`owner_match_status`，9 态 MECE)

| 状态值 | 含义 | `owner_element_id` | `owner_subsystem_element_id` | 下游行为边界 |
| :--- | :--- | :---: | :---: | :--- |
| `PENDING` | 尚未执行归属计算 | `NULL` | `NULL` | 等待 Stage C+ / 对账器处理 |
| `MATCHED_EXACT` | 权威文件命中仓内唯一非空 `subdirectory` | 模块 ID | 派生子系统 ID | **允许自动认领、自动进程绑定、Tier 1c 消歧、直出目录/文档** |
| `MATCHED_REPO_ROOT` | 仓内仅挂 1 个模块且其 `subdirectory` 为空，兜底命中 | 模块 ID | 派生子系统 ID | 设计期目录/文档展示并标「仓根兜底」；运行期进收件箱确认 |
| `MATCHED_SUBSYSTEM_FALLBACK` | 模块未命中（`owner_gap_reason` 记录 `NO_REPO_MODULE` 或 `NO_SUBDIR`），但 `GitRepo.SubsystemElementID != NULL` | **`NULL`** | **仓库子系统 ID** | **仅用于活体文档、目录、大盘只读展示与按子系统派单；严禁自动认领、进程绑定与依赖合成** |
| `AMBIGUOUS` | 同最长子目录前缀命中 $\ge 2$ 个模块（或跨同路径平票） | `NULL` | 仓子系统 ID（若有） | 记录 `owner_candidates_json`，进收件箱/缺口报表待裁决 |
| `EXEMPT_SHARED_BASE` | 命中 `ownership_attribution.exempt_globs` 或 `BASE_LIB` 虚拟仓 | `NULL` | `NULL` | 明确排除在模块供给归属之外，不报缺口与重复告警 |
| `EXTERNAL_COPY` | 未命中豁免规则，但在 Stage C+ R3 仲裁中因跨仓重复被判为 `is_external_copy = true` 的非权威副本 | `NULL` | 仓子系统 ID（若有） | 不参与服务供给归属；同步触发 D9「重复供给」治理侦测工单 |
| `UNMATCHED_NO_REPO_MODULE` | 仓内无模块挂 `repo_id` 且仓未绑 `subsystem_element_id`（`owner_gap_reason = 'NO_REPO_MODULE'`） | `NULL` | `NULL` | 聚合进 `code-bench` 补数工单清单 |
| `UNMATCHED_NO_SUBDIR` | 仓有模块挂 `repo_id` 但路径不落入任何 `subdirectory`，且仓未绑 `subsystem_element_id`（`owner_gap_reason = 'NO_SUBDIR'`） | `NULL` | `NULL` | 聚合进 `code-bench` 补数工单清单 |

### 4.3 `contract_module_services`、`contract_module_process_bindings` 与 `contract_module_dependencies` 自动化溯源字段

1. **`contract_module_services`**：新增可选布尔标记 `auto_claimed BOOLEAN NOT NULL DEFAULT false` 与 `claim_locked BOOLEAN NOT NULL DEFAULT false`；用户修改归属或 `Unclaim` 后置 `claim_locked = true`，防止后续 `Enroll` 或对账再次自动认领。
2. **`contract_module_process_bindings`**：复用既有 `binding_source` 与 `confidence`；仅 `HIGH` 置信自动写入；用户删绑自动写入 `product.<id>.ignored_binding_recs`（[`binding_recommendation.go`](../../internal/server/topology/governance/binding_recommendation.go#L105-L127)），自动绑定前必校验过滤。
3. **`contract_module_dependencies`**：新增来源列 `dep_source VARCHAR(24) NOT NULL DEFAULT 'MANUAL'`（`MANUAL | AUTO_CSG_SYNTH | AUTO_RPC_ATTR`）；自动合成严格跳过 `contract_dependency_decisions` 中已有 `IGNORED` 或 `VIOLATION` 的元组。

### 4.4 `proto-governance/v1` 新增自动化与豁免配置节

在 [`internal/server/gitclient/governance_config.go`](../../internal/server/gitclient/normalize/governance_config.go) 的 `GovernanceConfigDoc.Global` 下新增配置节 `ownership_attribution`：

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

---

## 5. 核心算法与架构不变量

### 5.1 归属物化算法 (`ReconcileProtoFileOwnership`)

对指定 `product_id` 下全量 `owner_manual_override = false` 的 `ProtoFile` 执行幂等计算：

1. **步骤 1 — 路径归一化与显式共享基座豁免（先于副本判定）**：
   - 若 `pf.IsDeleted`：跳过；
   - 若 `pf.IsHarvestedBase || pf.Category == models.ProtoCategoryBaseLib` 或 `PlatformRepoID == 0 || PlatformRepoID == SystemSharedBasePlatformRepoID`：标为 `EXEMPT_SHARED_BASE`；
   - 取 `repoRelPath := posixClean(firstNonEmpty(pf.RepoFilePath, pf.CleanRelPath, pf.FilePath))`；使用 glob 引擎匹配 `ownership_attribution.exempt_globs`（如 `**/extpg/**`），命中即标 **`EXEMPT_SHARED_BASE`** 并结束。
2. **步骤 2 — 未豁免外部副本隔离**：
   - 若 `pf.IsExternalCopy`（说明未命中豁免清单但在 R3 中输给另一仓权威文件）：标为 **`EXTERNAL_COPY`**，记录 `owner_subsystem_element_id = gitRepo.SubsystemElementID`，交由 §5.3 重复供给侦测处理。
3. **步骤 3 — 仓内模块段边界最长前缀匹配（含防吞噬护栏）**：
   - 查找当前 `product_id` 下所有 `type = 'module' AND repo_id == PlatformRepoID` 的活跃 `PlatformArchElement`（含 `BUSINESS` 与 `CONTRACT_LIB`）；
   - 若无模块：确定 `gapReason = 'NO_REPO_MODULE'`；
   - 若有模块，先仅匹配 `subDir := posixClean(mod.Subdirectory) != ""`，按 `repoRelPath == subDir || strings.HasPrefix(repoRelPath, subDir + "/")` 选出最大 `len(subDir)` 集合 `bestMods`：
     - `len(bestMods) == 1` → **`MATCHED_EXACT`**，`owner_element_id = bestMods[0].ID`，`owner_subsystem_element_id = resolveSubsystem(bestMods[0])`，`owner_gap_reason = ''`；
     - `len(bestMods) > 1` → **`AMBIGUOUS`**，记录 `owner_candidates_json`；
   - 若非空子目录均未命中，仅当 `allow_repo_root_fallback == true` 且全仓有且仅有 1 个模块且其 `subDir == ""` 时，判为 **`MATCHED_REPO_ROOT`**；否则（包括 Monorepo 存在带子目录模块的情况，严禁空子目录兜底吞噬）确定 `gapReason = 'NO_SUBDIR'`。
4. **步骤 4 — 子系统级回退归因（针对未命中模块的文件）**：
   - 若步骤 3 产生缺口（`gapReason ∈ {'NO_REPO_MODULE', 'NO_SUBDIR'}`）：
     - 若 `gitRepo.SubsystemElementID != nil && *gitRepo.SubsystemElementID > 0`：状态落 **`MATCHED_SUBSYSTEM_FALLBACK`**，`owner_element_id = NULL`，`owner_subsystem_element_id = *gitRepo.SubsystemElementID`，`owner_gap_reason = gapReason`；
     - 否则：状态落 **`UNMATCHED_NO_REPO_MODULE`** 或 **`UNMATCHED_NO_SUBDIR`**。

### 5.2 `ADR-34` Tier 1c 供给消歧算法 (`MatchWithHint`)

在 [`internal/server/topology/proto_match.go`](../../internal/server/topology/catalog/proto_match.go) 扩展 `ProtoMatchIndex`：

```go
type ProtoMatchSupplyHint struct {
	ConfidentModuleIDs []uint // 来源限于：已确认 ModuleProcessBinding、通道 2 SO_MAP_MATCH、通道 1 精确 ARTIFACT_MATCH（严禁模糊前缀）
	ConfidentRepoIDs   []uint // 上述模块对应的 platform_repo_id 集合
}
```

当 `Tier 1c` 命中多包同名短名冲突（`len(matches) > 1`）且 `hint != nil` 时：
1. **第一级（模块级精确交集）**：筛选 `matches` 中 `ProtoService` 关联的 `ProtoFile`（`owner_match_status == MATCHED_EXACT`）的 `owner_element_id` 落在 `hint.ConfidentModuleIDs` 中的候选集合 `modHits`；若 `len(modHits) == 1`，直接返回 `Confidence = EXACT`（`DisambiguationSource = "SUPPLY_HINT_MODULE"`）。
2. **第二级（仓级精确交集）**：若 `len(modHits) == 0`，筛选 `matches` 中对应权威 `ProtoFile` 所属 `platform_repo_id` 落在 `hint.ConfidentRepoIDs` 中的候选集合 `repoHits`；若 `len(repoHits) == 1`，直接返回 `Confidence = EXACT`（`DisambiguationSource = "SUPPLY_HINT_REPO"`）。
3. **安全兜底**：若交集数为 `0`（例如该进程实现了来自 `CONTRACT_LIB` 独立仓的契约）或仍 `> 1`，不升格 `EXACT`，无缝交回原 `FINGERPRINT`（$\ge 80\%$ 方法指纹）或 `ConflictCandidates` 护栏。

### 5.3 重复供给侦测与双出口运营闭环算法

在 Stage C+ `RECONCILE` 末尾复用 `report.Conflicts`（[`PoolConflictEntry`](../../internal/server/gitclient/pool/reconciler_inmem.go#L137-L148)）：
1. 过滤掉已命中 `ownership_attribution.exempt_globs` 或已有 `ProtoImportOwner(source='MANUAL')` 裁决的 `logical_path`；
2. 对剩余条目按候选的 `git_repo_id` 去重计数，凡 **`distinct(git_repo_id) > 1`**（即发生跨仓重复供给），生成「重复供给侦测项」：
   - **分叉重复供给**（`ContentIdentical == false`，高优）：透出两侧仓库、文件相对路径及 `SymbolDiff` 差异，默认推荐**「转入 `ADR-35` 源码整改」**；
   - **等价重复供给**（`ContentIdentical == true`，中优）：透出两侧仓库与哈希，提供双操作出口——**「确认为共享基座 → 追加路径模式至 `exempt_globs`」** 或 **「确认为冗余拷贝 → 转入 `ADR-35` 整改」**。

### 5.4 核心不变量

- **不变量 `O-1`（权威唯一与副本绝缘）**：被 Stage C+ 裁决为 `is_external_copy = true` 的文件**永不参与**模块服务供给归属。
- **不变量 `O-2`（`CONTRACT_LIB` 隔离边界）**：允许 `ProtoFile.owner_element_id` 指向 `CONTRACT_LIB` 模块，但自动认领与自动进程绑定遇到 `CONTRACT_LIB` 时必须拦截分流至 `ServiceContract` / `MULTI_INSTANCE_CONTRACT`。
- **不变量 `O-3`（物理一致性 `I4'` 守恒）**：自动认领服务严格遵守 `I4'` 校验与 `auto_bind_process` 补绑；若自动绑定与已有高置信信号冲突则退回收件箱。
- **不变量 `O-4`（人工优先于自动）**：凡 `owner_manual_override = true`、`claim_locked = true`、在 `ignored_binding_recs` 中、或存在 `contract_dependency_decisions` 裁决的记录，自动算子一律跳过。
- **不变量 `O-5`（子系统回退只读隔离红线）**：`owner_match_status == MATCHED_SUBSYSTEM_FALLBACK` 时 `owner_element_id` 必须为 `NULL`，**严禁**被 `Enroll` 自动认领、进程自动绑定、Tier 1c 模块交集及 `dep_synthesis` 依赖合成引用。
- **不变量 `O-6`（Tier 1c 供给消歧唯一定向红线）**：`MatchWithHint` 仅允许使用精确/确认信号（严禁 4 字符模糊匹配）且仅当交集唯一（`len == 1`）时才可升格 `EXACT`。

---

## 6. 全链路消费面、API 与前端体验影响

### 6.1 后端消费面改造矩阵

| 模块 / 文件 | 现有行为 | 改造后自动化行为 |
| :--- | :--- | :--- |
| [`internal/server/gitclient/pool_reconciler.go`](../../internal/server/gitclient/pool/reconciler_inmem.go)<br>[`internal/server/gitclient/version_publish.go`](../../internal/server/gitclient/version_publish.go) | Stage C+ / Stage ④ 结束后不计算模块归属，重复冲突未转工单 | 末尾自动触发 `ReconcileProtoFileOwnership`，并产出未豁免跨仓重复供给侦测结果 |
| [`internal/server/topology/arch_reconciler.go`](../../internal/server/topology/governance/arch_reconciler.go) | 巡检 `architecture_elements` 仅校验删/改型/跨产品 | 对比 `(repo_id, subdirectory)` 与 `GitRepo.SubsystemElementID` 变更，自动增量触发 `ReconcileProtoFileOwnership` |
| [`internal/server/topology/proto_match.go`](../../internal/server/topology/catalog/proto_match.go) | `Match` 仅靠静态名字与可选 `recOps` 指纹 | 新增 `MatchWithHint`，在 Tier 1c 冲突时结合 `SupplyHint` 分层交集消歧升格 `EXACT` |
| [`internal/server/topology/binding_recommendation.go`](../../internal/server/topology/governance/binding_recommendation.go) | 通道 3 现场联查 4 张表重算 `(repo_id, subdir)` 匹配 | 删除现场重算代码，直读 `ProtoFile.owner_element_id`（严禁消费 `MATCHED_SUBSYSTEM_FALLBACK`）；支持高置信唯一自动落定 `ModuleProcessBinding` |
| [`internal/server/discovery/enroll.go`](../../internal/server/discovery/enroll.go) | 纳管创建未认领 `ModuleService` 并做 `.pb` 撮合 | 构造进程 `SupplyHint` 调 `MatchWithHint`；命中 `EXACT` 且 `ProtoFile` 为 `MATCHED_EXACT + BUSINESS` 时同步自动认领并补全 `ModuleProcessBinding` |
| [`internal/server/topology/catalog.go`](../../internal/server/topology/catalog/catalog_radar.go) | 仅查已认领 `ModuleService` | 融合「设计期归属（模块优先，回退 `owner_subsystem_element_id`）」与「运行期实例」；274 服务立即完整呈现 |
| [`internal/server/protodoc/extractor_service.go`](../../internal/server/protodoc/extractor_service.go) | `resolveSubsystemMap` 仅查已认领 `ModuleService` | 运行期已认领 → `ProtoFile.owner_element_id` → `ProtoFile.owner_subsystem_element_id` 三级只读回退，彻底消除文档“无归属” |
| [`internal/server/decoder/breaking.go`](../../internal/server/decoder/breaking.go) | `FindAffectedDependentsForProduct` 仅查运行期服务表 | 对未上线/未认领变更 `.proto`，直接定位 `owner_element_id` / `owner_subsystem_element_id` 及对应负责人 |
| [`internal/server/topology/dep_synthesis.go`](../../internal/server/topology/governance/dep_synthesis.go) | 跳过未认领服务；建议全部等手工审批 | 自动认领解锁下游合成；单模块高置信边支持配置化自动落库 `ModuleDependency(dep_source='AUTO_CSG_SYNTH')` |
| [`internal/server/dashboard/overview.go`](../../internal/server/dashboard/overview.go) | 仅按运行期认领计算资产健康分 | 区分「设计期模块归属率」「子系统兜底覆盖率」与「运行期实例上线率」 |
| [`internal/server/remediation/`](../../internal/server/remediation/) | 仅承接语法/命名/路径规范化整改 | 新增“重复供给冗余/分叉拷贝”条目转入 `RemediationPlan` 的快捷入口 |

### 6.2 新增与扩展 HTTP API 契约规划

| Method | Path | 守卫 | 用途与返回要点 |
| :--- | :--- | :--- | :--- |
| `POST` | `/api/proto-ownership/reconcile` | `AdminOnly` | 手动触发当前产品全量归属物化重算，返回 9 态分布计数与耗时 |
| `GET` | `/api/proto-ownership/gaps` | `JWT` | 按「子系统 → 仓库」聚合归属覆盖率及缺口明细（含 `MATCHED_SUBSYSTEM_FALLBACK` 的 `owner_gap_reason`、`UNMATCHED_*`、`AMBIGUOUS`），支持导出 CSV/JSON 工单附件回流 `code-bench` |
| `PUT` | `/api/proto-files/:id/ownership` | `ModuleOwnerOrAdminGuard` / `AdminOnly` | 人工裁决 `AMBIGUOUS` 或修正 `0.34%` 特例，置 `owner_manual_override = true`（或恢复自动） |
| `GET` | `/api/proto-ownership/duplicate-supplies` | `JWT` | 返回未豁免多仓重复供给侦测清单（含两侧仓、路径、`content_identical`、`symbol_diff` 及是否已有 `MANUAL` 裁决） |
| `POST` | `/api/proto-ownership/duplicate-supplies/exempt` | `AdminOnly` | 确认某重复供给为共享基座，一键追加路径模式到 `ownership_attribution.exempt_globs` 并自动重算归属 |
| `POST` | `/api/proto-ownership/duplicate-supplies/remediate` | `AdminOnly` | 确认某重复供给为非法/分叉拷贝，批量生成或关联 `ADR-35` `RemediationPlan` 整改工单 |
| `GET` | `/api/topology/schema-imports` | `JWT` | 按产品返回跨模块 `ProtoFile.ImportsJSON` 引用边（供 `/topology` 独立图层叠加查看） |

### 6.3 前端工作台减负方向

1. **统一契约目录（`/proto-catalog`）与活体文档（`/proto-docs`）**：模块详情页自动列出「设计期供给服务 + 运行期实例状态」；68 个无模块仓的 2,196 个文件在文档树不再处于“未归属”，而是清晰挂在对应子系统下并附轻量化 `子系统托底 · 待补模块` 提示。
2. **架构收件箱（`/architecture` / Inbox）**：瘦身为纯例外与运营工单处理台（`AMBIGUOUS` 歧义、`CONTRACT_LIB` 多实现、多模块 RPC 归因、`重复供给` 双出口处置、`code-bench` 缺 `repo_id` 派单）。
3. **拓扑画布（`/topology`）**：逻辑与物理拓扑自动长出，提供 `自动推导` / `人工锁定` 徽章、右键原地改判 `忽略`/`违规`、以及 `显示 Proto 模型引用 (SCHEMA_IMPORT)` 独立开关。

---

## 7. 分期实施路线 (`P0 ~ P2` / `M64 ~ M66`) 与验收标准

| 分期 | 里程碑 | 核心交付物 | 关键验收标准 (AC) |
| :---: | :---: | :--- | :--- |
| **`P0`** | **`M64`：设计期归属物化、子系统回退与重复供给闭环** | 1. `ProtoFile` 新增 8 列（含 `owner_subsystem_element_id`、`owner_gap_reason`）与 9 态 `CHECK`/索引；<br>2. 实现 `ReconcileProtoFileOwnership`、`ownership_attribution` 豁免配置及三触发重算；<br>3. 上线 `/api/proto-ownership/gaps` 缺口导出与 `/api/proto-ownership/duplicate-supplies*` 侦测+双出口闭环 API；<br>4. `catalog`、`protodoc`、`breaking`、`binding_recommendation` 消费切换；<br>5. 跑通附录 A `SQL-1 ~ SQL-5` 记入初始验收基线 | 1. `4,103` 个 Proto 与 `857` 个模块秒级物化完成，`SQL-5` 连续两次重算 diff 为 `0` 且 `owner_manual_override` 零覆写；<br>2. 68 个无模块仓 2,196 个文件 100% 落入 `MATCHED_SUBSYSTEM_FALLBACK` 且 `owner_element_id IS NULL`；<br>3. 未豁免双仓重复供给（94 条基线）100% 被侦测并可一键转豁免或转 `ADR-35` 整改；<br>4. `274` 服务在目录/活体文档立即带出模块或子系统归属 |
| **`P1`** | **`M65`：Tier 1c 供给消歧、自动认领与进程自动绑定** | 1. `proto_match.go` 实现 `MatchWithHint` 模块/仓级分层交集消歧；<br>2. `Enroll` 命中 `MATCHED_EXACT + BUSINESS` 时自动认领服务并补全 `ModuleProcessBinding`；<br>3. 后台周期/触发式高置信进程绑定自动收敛与人工纠偏锁定（`claim_locked` / `ignored_binding_recs`） | 1. 多包同名短名且进程归属仓唯一命中时 `MatchWithHint` 直接返回 `EXACT`；<br>2. CSG 现网发现后无需人工确认，`SQL-4` 运行期已认领覆盖比跃升至 $>95\%$（以当前模块已补数仓为分母）；<br>3. `MATCHED_SUBSYSTEM_FALLBACK` 与 `CONTRACT_LIB` 零误入运行期 `PROVIDE` |
| **`P2`** | **`M66`：逻辑依赖自动合成与拓扑自动生长** | 1. `dep_synthesis` 支持单模块消费进程高置信 `ProcessDependency` 自动合成 `ModuleDependency`（可配置开关）+ 多模块 Stage 2 RPC 归因推荐；<br>2. 新增 `/api/topology/schema-imports` 与前端只读叠加图层；<br>3. 拓扑画布自动/锁定徽章与原地改判交互 | 1. 接入环境完成一轮发现后，`/topology` 自动渲染出模块间服务供给与依赖调用拓扑，无需手工画线；<br>2. 人工标注 `IGNORED`/`VIOLATION` 的边永久不被自动合成覆盖；<br>3. Proto `import` 引用边与业务 RPC 调用边严格分图层隔离 |

### 7.1 未来演进与当前不实施范围 (`Future TODO / Out of Scope`)

以下两项能力经评估确认**当前不实施（不纳入 `M64 ~ M66`）**，仅作为后续演进 TODO 项留档：

| 编号 | TODO 项 | 当前状态与现状约束 | 未来演进方向（触发条件） |
| :---: | :--- | :--- | :--- |
| **`TODO-1`** | **跨 Agent（多机 / 跨 LDC）依赖解析** | **⏸️ 当前不实施（Future TODO）**<br>[`enroll.go`](../../internal/server/discovery/enroll.go#L682-L738) 与 [`reconciler.go`](../../internal/server/discovery/reconciler.go#L369-L408) 目前仅在单 `agent_id + csg_endpoint` 范围内解析 `ProcessDependency` 的提供方；当同产品进程跨多台宿主机部署时，跨机调用会落为 `REMOTE_LDC` / `OFFLINE` 且 `service_id = NULL`、`provider_arch_process_id = NULL`，导致物理图连向虚拟外部节点、逻辑图在 [`dep_synthesis.go`](../../internal/server/topology/governance/dep_synthesis.go#L81) 被跳过（注：单机 / 单 Agent 环境不受影响） | 当业务广泛采用跨宿主机多 Agent 联合部署时，在 `enroll.go` 与 `reconciler.go` 增加**同 `product_id` 跨 Agent 回退解析**：本地 `agent_id` 未命中时，按 `sub.ProviderEndpoint` 或 `service_name` 检索同产品其他 `SHARED` Agent 活跃 `ServicePlacement`（及 `ModuleService`），唯一命中后回填 `service_id` 与 `provider_arch_process_id` |
| **`TODO-2`** | **源码侧消费者静态扫描（解决“1 进程 N 模块”静态调用归因）** | **⏸️ 当前不实施（Out of Scope）**<br>CSG 订阅仅到进程粒度；对承载多个业务模块的聚合进程，静态扫描 C++ `#include "*Service.pb.h"` / 客户端 Stub 调用工作量较大、非当前重点，当前继续依赖运行期 Stage 2 RPC 调用链归因与收件箱人工消歧 | 仅当多模块聚合进程占比高且运行期 `FatherSpanID` 覆盖不足时，再评估沿 `(repo_id, subdirectory)` 扩展轻量级消费者静态扫描 |

---

## 8. 架构师评审拍板结论 (`Q1 ~ Q5` ✅ 已全部采纳闭环)

以下 5 项关键边界已按推荐方案全部拍板确定，直接作为 `M64 ~ M66` 工程实施准绳：

| 编号 | 议题内容 | 最终拍板结论 |
| :---: | :--- | :--- |
| **`Q1`** | **「设计期 274 服务」如何与 `contract_module_services` 衔接？** | **✅ 采纳方案 A（双层台账 + `Enroll` 即自动认领）**：设计期服务由已物化的 `ProtoOperation + ProtoFile` 直接呈现；`contract_module_services` 仅存运行期发现实例，严守 `ADR-34` 线网服务名规范，CSG 发现命中 `MATCHED_EXACT` 后自动认领落库。 |
| **`Q2`** | **是否修订 [`ADR-36`](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) D5 允许高置信自动落库？** | **✅ 采纳选项 A（高置信自动落库 + 审计 + 人工纠偏锁定）**：正式修订 `ADR-36` D5，允许 `MATCHED_EXACT` 自动认领与三通道唯一 `HIGH` 置信自动绑定直接落库，同时通过锁定标志防止人工纠偏被覆盖。 |
| **`Q3`** | **单模块消费进程的 `ProcessDependency` 是否自动合成为 `ModuleDependency`？** | **✅ 采纳选项 A（可配置自动合成）**：通过治理配置 `auto_synthesize_single_module_dep` 控制，在 P1 验证认领/绑定准确率后，于 P2 启用单模块高置信依赖自动合成，支持画布内右键改判锁定。 |
| **`Q4`** | **Proto `import` 关系在拓扑中如何定位？** | **✅ 采纳选项 A（独立只读 `SCHEMA_IMPORT` 图层）**：`ModuleDependency` 严格只表达 RPC 调用依赖；跨模块 Proto `import` 作为模型依赖单独图层展示，不污染合规审计。 |
| **`Q5`** | **共享基座豁免目录与 `code-bench` 补数如何推进？** | **✅ 采纳“基线派单 + D9 侦测运营闭环”**：P0 优先上线缺口导出 API 给 `code-bench` 按子系统派单补齐 `repo_id`；`exempt_globs` 不靠人工先验穷举，而是通过 D9 重复供给侦测驱动“确认基座 → 一键追加豁免”的运营闭环。 |

---

## 9. 附录 A：实证验收基线与可重放 SQL 口径 (`SQL-1` ~ `SQL-5`)

### A.1 初始实证基线对照表

P0 交付前应在目标环境数据库（`codeshield` / `code-contract` 共享库）跑通以下 5 条只读 SQL 留档基线，后续每次优化、`code-bench` 批量补数及发版验收均重跑对比：

| 指标项 | 当前实测基线 | P0 验收预期 | P1/P2 验收预期 | 对应口径 |
| :--- | :---: | :---: | :---: | :---: |
| 有效 Proto 文件归属分布 | `4,103` 文件 / `46.5%` 前缀命中 | 全量完成 9 态物化（`PENDING == 0`） | 随着 `code-bench` 补数，`MATCHED_EXACT` 占比持续爬坡 | `SQL-1` |
| 模块级归属歧义率 & 无模块仓 | 歧义率 `0.34%`；`68` 仓（`2,196` 文件） | `68` 仓文件 100% 落入 `MATCHED_SUBSYSTEM_FALLBACK` | 随补数推进，`68` 仓与 `NO_REPO_MODULE` 单调收敛下降 | `SQL-1`, `SQL-2` |
| 未豁免跨仓重复供给路径 | `94` 条双仓路径 | 100% 显式落入 `EXTERNAL_COPY` + 侦测列表 | 经运营处置（加豁免或整改）后持续清零 | `SQL-3` |
| 设计期服务 vs 运行期台账覆盖 | `274` 服务 vs `4` 条认领 | `274` 服务按模块/子系统完整展示归属 | 已补数模块下的发现服务自动认领覆盖率 $>95\%$ | `SQL-4` |
| 幂等重算与手工锁定稳定性 | — | 连续 2 次重算 Diff == `0`，`override` 零覆写 | 任何补数或重跑均满足零漂移 | `SQL-5` |

### A.2 验收校验 SQL 集（PostgreSQL 只读口径）

#### `SQL-1`：Proto 文件归属 9 态分布、前缀命中率与子系统回退占比

```sql
SELECT
  owner_match_status,
  owner_gap_reason,
  COUNT(*) AS file_count,
  ROUND(COUNT(*) * 100.0 / NULLIF(SUM(COUNT(*)) OVER (), 0), 2) AS pct
FROM contract_proto_files
WHERE is_deleted = false
GROUP BY owner_match_status, owner_gap_reason
ORDER BY file_count DESC;
```

#### `SQL-2`：模块级歧义率与按子系统聚合的缺口仓 Top 清单（追踪 `0.34%` 与 `68` 仓收敛）

```sql
-- 2a. 模块级歧义率（AMBIGUOUS / 已企图匹配模块的非豁免权威文件）
SELECT
  COUNT(*) FILTER (WHERE owner_match_status = 'AMBIGUOUS') AS ambiguous_files,
  COUNT(*) FILTER (WHERE owner_match_status IN ('MATCHED_EXACT','MATCHED_REPO_ROOT','AMBIGUOUS')) AS matched_or_ambiguous_files,
  ROUND(
    COUNT(*) FILTER (WHERE owner_match_status = 'AMBIGUOUS') * 100.0 /
    NULLIF(COUNT(*) FILTER (WHERE owner_match_status IN ('MATCHED_EXACT','MATCHED_REPO_ROOT','AMBIGUOUS')), 0),
    2
  ) AS ambiguity_pct
FROM contract_proto_files
WHERE is_deleted = false;

-- 2b. 按子系统与仓库聚合待补数清单（对账 68 个“有 proto 无模块”仓收敛曲线）
SELECT
  COALESCE(sub.identifier, 'UNBOUND_SUBSYSTEM') AS subsystem_code,
  gr.platform_repo_id,
  gr.name AS repo_name,
  pf.owner_gap_reason,
  COUNT(*) AS affected_proto_files
FROM contract_proto_files pf
JOIN contract_git_repos gr ON gr.id = pf.git_repo_id
LEFT JOIN architecture_elements sub ON sub.id = pf.owner_subsystem_element_id
WHERE pf.is_deleted = false
  AND pf.owner_gap_reason <> ''
GROUP BY sub.identifier, gr.platform_repo_id, gr.name, pf.owner_gap_reason
ORDER BY affected_proto_files DESC;
```

#### `SQL-3`：未豁免多仓重复供给路径计数与等价/分叉分布（对账 `94` 条双仓路径）

```sql
SELECT
  COALESCE(NULLIF(pf.clean_rel_path, ''), pf.file_path) AS logical_path,
  COUNT(DISTINCT pf.git_repo_id) AS repo_count,
  COUNT(*) AS file_copies,
  COUNT(DISTINCT pf.content_sha256) AS content_variant_count,
  CASE WHEN COUNT(DISTINCT pf.content_sha256) = 1 THEN true ELSE false END AS content_identical,
  ARRAY_AGG(DISTINCT gr.name ORDER BY gr.name) AS repos
FROM contract_proto_files pf
JOIN contract_git_repos gr ON gr.id = pf.git_repo_id
LEFT JOIN contract_proto_import_owners pio
  ON pio.product_id = COALESCE(gr.product_id, 0)
 AND pio.logical_path = COALESCE(NULLIF(pf.clean_rel_path, ''), pf.file_path)
 AND pio.source = 'MANUAL'
WHERE pf.is_deleted = false
  AND pf.owner_match_status <> 'EXEMPT_SHARED_BASE'
  AND pio.id IS NULL
GROUP BY COALESCE(NULLIF(pf.clean_rel_path, ''), pf.file_path)
HAVING COUNT(DISTINCT pf.git_repo_id) > 1
ORDER BY content_variant_count DESC, repo_count DESC, logical_path ASC;
```

#### `SQL-4`：设计期 Proto 服务 vs 运行期 `ModuleService` 台账覆盖比（追踪 `274 vs 4` 跃迁）

```sql
WITH active_proto_services AS (
  SELECT DISTINCT
    ps.product_id,
    po.service_name,
    MAX(CASE WHEN pf.owner_element_id IS NOT NULL THEN 1 ELSE 0 END) AS has_module_owner,
    MAX(CASE WHEN pf.owner_subsystem_element_id IS NOT NULL THEN 1 ELSE 0 END) AS has_subsystem_owner
  FROM contract_proto_operations po
  JOIN contract_proto_schemas ps ON ps.id = po.schema_id AND ps.is_active = true
  LEFT JOIN contract_proto_files pf
    ON pf.git_repo_id = ps.git_repo_id
   AND pf.is_deleted = false
   AND (pf.file_path = po.proto_file OR pf.clean_rel_path = po.proto_file OR pf.repo_file_path = po.proto_file)
  WHERE po.is_active = true
  GROUP BY ps.product_id, po.service_name
),
runtime_ledger AS (
  SELECT
    product_id,
    COUNT(*) AS total_runtime_services,
    COUNT(*) FILTER (WHERE module_element_id IS NOT NULL) AS claimed_runtime_services,
    COUNT(*) FILTER (WHERE module_element_id IS NOT NULL AND proto_match_confidence = 'EXACT') AS exact_claimed_services
  FROM contract_module_services
  GROUP BY product_id
)
SELECT
  aps.product_id,
  COUNT(*) AS design_service_count,
  COUNT(*) FILTER (WHERE aps.has_module_owner = 1) AS design_module_owned_count,
  COUNT(*) FILTER (WHERE aps.has_subsystem_owner = 1) AS design_subsystem_covered_count,
  COALESCE(rl.total_runtime_services, 0) AS total_runtime_services,
  COALESCE(rl.claimed_runtime_services, 0) AS claimed_runtime_services,
  COALESCE(rl.exact_claimed_services, 0) AS exact_claimed_services
FROM active_proto_services aps
LEFT JOIN runtime_ledger rl ON rl.product_id = aps.product_id
GROUP BY aps.product_id, rl.total_runtime_services, rl.claimed_runtime_services, rl.exact_claimed_services
ORDER BY aps.product_id;
```

#### `SQL-5`：幂等重算回归对比与手工锁定保护校验

```sql
-- 在连续执行两次 POST /api/proto-ownership/reconcile 前后：
-- 1) 第一次重算前创建基线临时表：
--    CREATE TEMP TABLE tmp_own_snap_1 AS
--    SELECT id, owner_element_id, owner_subsystem_element_id, owner_match_status, owner_gap_reason, owner_manual_override
--    FROM contract_proto_files;
-- 2) 第二次重算后比对（预期 diff_rows = 0）：
SELECT COUNT(*) AS diff_rows
FROM contract_proto_files cur
JOIN tmp_own_snap_1 prev ON prev.id = cur.id
WHERE cur.owner_element_id IS DISTINCT FROM prev.owner_element_id
   OR cur.owner_subsystem_element_id IS DISTINCT FROM prev.owner_subsystem_element_id
   OR cur.owner_match_status IS DISTINCT FROM prev.owner_match_status
   OR cur.owner_gap_reason IS DISTINCT FROM prev.owner_gap_reason;
```
