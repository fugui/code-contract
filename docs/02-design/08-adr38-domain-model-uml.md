# ADR-38 领域模型与关系全景 UML 架构图解（架构会议讲解版）

- **文档编号**：`08-adr38-domain-model-uml.md`
- **文档版本**：`v1.0.0`
- **更新日期**：`2026-12-09`
- **归属阶段**：阶段二：系统架构与数据模型设计 (`02-design`)
- **关联基线**：[`ADR-38`](../05-adr/38-proto-ownership-materialization-and-automated-topology-adr.md)（v0.2.1，已交付 `M64 ~ M66`）、[`ADR-36`](../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md)、[`ADR-34`](../05-adr/34-runtime-service-instance-naming-convention-adr.md)、[`ADR-24`](../05-adr/24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md)、[`ADR-16`](../05-adr/16-multi-implementation-service-contract-adr.md)
- **模型事实来源**：[`models/platform_arch.go`](../../models/platform_arch.go)、[`models/arch_profile.go`](../../models/arch_profile.go)、[`models/arch.go`](../../models/arch.go)、[`models/git_repo.go`](../../models/git_repo.go)、[`models/proto_schema.go`](../../models/proto_schema.go)、[`models/agent.go`](../../models/agent.go)、[`models/discovery.go`](../../models/discovery.go)

> **会议讲解定位**：本文面向架构评审与团队宣讲，用**「1 张概念桥接图 + 1 张全景 UML 类图 + 3 张分页聚焦类图 + 1 张 9 态状态机 + 1 张端到端时序图 + 4 张会议速查表」**，把原本分散在 `code-bench`、代码仓、Proto 契约、服务台账、宿主机进程与运行期依赖里的 **20 个核心实体**串成一张可自动收敛的统一模型网。

---

## 1. 一分钟讲清核心洞察：从「四座孤岛」到「四桥贯通」

过去，架构元素（`code-bench`）、代码仓与 `.proto` 文件、服务台账（`contract_module_services`）以及运行期物理进程/订阅边之间缺少持久化的连接键，导致：
- `857` 个模块挂了 `(repo_id, subdirectory)`、`4,103` 个 `.proto` 编译出了 `274` 个服务，但 `ProtoFile` 自身不知道归属谁；
- 运行期台账只有 `4` 条已认领服务，`dep_synthesis` 看到未认领服务直接跳过，拓扑长不出来。

**ADR-38 的核心突破**，是用 **4 条轻量级连接桥**（零新增物理表，继续维持 `48` 张 `contract_*` 自有表）把四座孤岛打通为一体化大陆：

```mermaid
flowchart LR
    subgraph DOMAIN_A["域 A：逻辑架构 SSOT (code-bench 只读 + 契约扩展)"]
        direction TB
        PAE["PlatformArchElement<br/>(architecture_elements)<br/>product → subsystem → group → module<br/>关键连接键: repo_id + subdirectory + artifacts"]
        AP["ArchProfile<br/>(contract_arch_profiles)<br/>layer_level | module_kind: BUSINESS / CONTRACT_LIB"]
        AP -. "软引用 arch_element_id" .-> PAE
    end

    subgraph DOMAIN_B["域 B：代码仓与设计期 Proto 资产"]
        direction TB
        REPO["Repository (repositories, 只读)"]
        GR["GitRepo (contract_git_repos)<br/>platform_repo_id + subsystem_element_id"]
        GPB["GitProtoBundle"]
        PF["ProtoFile (contract_proto_files)<br/>★ 物化 8 列: owner_element_id / owner_subsystem_element_id<br/>owner_match_status (9 态) / owner_gap_reason"]
        PS["ProtoSchema → ProtoOperation<br/>274 个设计期服务 ({pkg}.{Svc})"]
        GR -. "软引用" .-> REPO
        GR --> GPB --> PF
        PS --> PF
    end

    subgraph DOMAIN_C["域 C：服务供给与逻辑拓扑"]
        direction TB
        SC["ServiceContract (MULTI_IMPL)<br/>definer_element_id = CONTRACT_LIB"]
        MS["ModuleService (contract_module_services)<br/>线网 &lt;ShortSvc&gt;-&lt;Instance&gt;<br/>auto_claimed / claim_locked"]
        MD["ModuleDependency (contract_module_dependencies)<br/>dep_source: MANUAL / AUTO_CSG_SYNTH / AUTO_RPC_ATTR"]
        DD["DependencyDecision (IGNORED / VIOLATION)"]
        MS --> SC
        MD --> MS
        DD --> MS
    end

    subgraph DOMAIN_D["域 D：物理环境与运行期发现"]
        direction TB
        AG["Agent (SHARED / PRIVATE)"]
        APG["ArchProcessGroup → ArchProcess (标准蓝图)"]
        PROC["Process (contract_processes)<br/>observed_exe_path / observed_loaded_libs (.so)"]
        MPB["ModuleProcessBinding (N:M 桥表)<br/>ARTIFACT_MATCH / SO_MAP_MATCH / PROTO_INFERRED"]
        SP["ServicePlacement (物理放置事实)"]
        PD["ProcessDependency (CSG_SUB / RPC_OBSERVED)"]
        AG --> PROC
        APG --> APROC["ArchProcess"]
        APROC --> PROC
        MPB --> APROC
        PROC --> SP
        PROC --> PD
    end

    PAE == "桥 1：设计期归属物化<br/>(repo_id, subdirectory) 最长前缀匹配<br/>+ GitRepo.subsystem_element_id 回退" ==> PF
    GR -. "subsystem_element_id 回退" .-> PAE
    PS == "桥 2：ADR-34 四级撮合 + Tier 1c SupplyHint<br/>MATCHED_EXACT & BUSINESS → 自动认领" ==> MS
    PAE == "桥 3：N:M 逻辑↔物理桥<br/>三通道高置信自动绑定" ==> MPB
    PD == "桥 4：dep_synthesis 自动升维<br/>单模块进程直落 / 多模块 RPC 归因" ==> MD
    PF -. "ImportsJSON (仅只读 SCHEMA_IMPORT 图层<br/>严禁混入 ModuleDependency)" .-> MD
    SP --> MS
```

### 演讲开场 4 句话（对应 4 条桥）

1. **桥 1（设计期归属物化）**：`code-bench` 的 `(repo_id, subdirectory)` 本质上就是代码仓目录到模块的所有权声明；把算出的归属直接物化到 `contract_proto_files`（含 `owner_subsystem_element_id` 回退），`4,103` 个 Proto 与 `274` 个服务立刻知道自己属于哪个模块或子系统。
2. **桥 2（双层台账 + Tier 1c `SupplyHint`）**：坚持设计期 `{package}.{Service}` 与运行期 `<ShortServiceName>-<InstanceName>`（`ADR-34`）双层分离；在 `Enroll` 时用宿主进程的模块/仓线索去消歧多包同名短名冲突，高置信唯一命中即自动认领 `ModuleService`。
3. **桥 3（逻辑↔物理 N:M 自动化）**：通过 `ARTIFACT_MATCH`、`SO_MAP_MATCH`、`PROTO_INFERRED` 三通道高置信收敛 `ModuleProcessBinding`，并把已知的模块/仓绑定反过来喂给桥 2 做 `SupplyHint` 消歧，形成正反馈飞轮。
4. **桥 4（物理→逻辑依赖自动合成 + Schema 分层隔离）**：认领与进程绑定到位后，`dep_synthesis` 自动把运行期 `ProcessDependency` 合成为模块间 `ModuleDependency`；同时 `ProtoFile.imports_json` 只在独立只读图层 `SCHEMA_IMPORT` 展示，绝不污染 RPC 调用依赖。

---

## 2. 全景 UML 类图（Master Domain Class Diagram）

> **图例约定（会议讲解必读）**：
> - **实线箭头（`-->` / `*--` / `o--`）**：`code-contract` 自有 `contract_*` 表之间的**物理外键或强组合关系**。
> - **虚线箭头（`..>`）**：
>   1. **跨库软引用**（遵循 `ADR-36` 隔离铁律：严禁向共享表 `architecture_elements` / `repositories` 建物理外键，支持 `ArchElementSyncReconciler` 断链保护）；
>   2. **逻辑连接键映射**（如 `ProtoOperation ..> ProtoFile` 通过 `(git_repo_id, proto_file)` 批量映射，避免历史多版本写放大）。

```mermaid
classDiagram
    direction TB

    namespace LogicalArch_SSOT {
        class PlatformArchElement {
            <<shared_ssot: architecture_elements>>
            +uint id PK
            +string identifier
            +string name_cn
            +string type "product | subsystem | group | module"
            +uint? parent_id
            +uint? owner_id
            +uint? repo_id "连接键 1: 平台仓 ID"
            +string subdirectory "连接键 2: 仓内子目录"
            +string artifacts "可执行文件/so 产物列表"
        }
        class ArchProfile {
            <<contract_ext: contract_arch_profiles>>
            +uint64 id PK
            +uint product_id
            +uint arch_element_id UK
            +string element_type "subsystem | module"
            +int layer_level "0..99 分层防倒挂"
            +string module_kind "BUSINESS | CONTRACT_LIB"
            +string status "ACTIVE | DETACHED"
            +string detached_reason
        }
    }

    namespace CodeRepo_Proto_Domain {
        class Repository {
            <<shared_ssot: repositories>>
            +uint id PK
            +string url
            +string http_url
            +string branch
        }
        class GitRepo {
            <<contract_ext: contract_git_repos>>
            +uint64 id PK
            +uint64 platform_repo_id UK
            +uint? product_id
            +uint? subsystem_element_id "子系统托底软引用"
            +string proto_status
            +string name
        }
        class GitProtoBundle {
            <<contract_table: contract_git_proto_bundles>>
            +uint64 id PK
            +uint product_id
            +uint64 git_repo_id FK
            +string target_schema_name
            +string subdir_path
            +string category "BASE_LIB | BUSINESS | GATEWAY"
            +uint64? last_schema_id
        }
        class ProtoFile {
            <<contract_table: contract_proto_files>>
            +uint64 id PK
            +uint64 git_repo_id FK
            +uint64 bundle_id FK
            +string file_path "Stage C+ 去/pg逻辑路径"
            +string repo_file_path "仓库根相对路径"
            +string clean_rel_path
            +bool is_external_copy
            +bool is_harvested_base
            +jsonb imports_json "仅用于 SCHEMA_IMPORT 图层"
            +uint? owner_element_id "ADR-38: 模块归属(可为CONTRACT_LIB)"
            +uint? owner_subsystem_element_id "ADR-38: 子系统回退归属"
            +string owner_match_status "9态 MECE 状态机"
            +string owner_gap_reason "NO_REPO_MODULE | NO_SUBDIR"
            +string owner_matched_subdir
            +jsonb owner_candidates_json "AMBIGUOUS 候选"
            +bool owner_manual_override "手工锁定免疫重算"
            +timestamptz? owner_resolved_at
        }
        class ProtoImportOwner {
            <<contract_table: contract_proto_import_owners>>
            +uint64 id PK
            +uint product_id
            +string logical_path
            +uint64 owner_git_repo_id
            +uint64 owner_bundle_id
            +string source "MANUAL | BASE_LIB | AUTO | R3_AUTO"
        }
        class ProtoSchema {
            <<contract_table: contract_proto_schemas>>
            +uint64 id PK
            +uint product_id
            +uint64? git_repo_id
            +uint64? source_bundle_id
            +string name
            +int version
            +bool is_active
        }
        class ProtoOperation {
            <<contract_table: contract_proto_operations>>
            +uint64 id PK
            +uint64 schema_id FK
            +string proto_file
            +string proto_package
            +string proto_service "短名 e.g. AccountService"
            +string service_name "{package}.{serviceName}"
            +string operation
            +bool is_active
        }
    }

    namespace ServiceSupply_Topology_Domain {
        class ServiceContract {
            <<contract_table: contract_service_contracts>>
            +uint64 id PK
            +uint product_id
            +string service_name "{package}.{serviceName}"
            +uint definer_element_id "CONTRACT_LIB 模块"
            +string provide_mode "MULTI_IMPL"
            +string impl_key_label
        }
        class ModuleService {
            <<contract_table: contract_module_services>>
            +uint64 id PK
            +uint product_id
            +uint? module_element_id "BUSINESS 认领模块"
            +uint64? contract_id FK
            +string service_name "ADR-34 线网名 Short-Instance"
            +string proto_service_name "撮合后 .pb 全名"
            +string source "MANUAL | CSG_DISCOVERED | MIGRATED"
            +string proto_match_confidence "NONE|FINGERPRINT|HEURISTIC|EXACT|MANUAL"
            +bool auto_claimed "ADR-38 自动认领标记"
            +bool claim_locked "ADR-38 人工纠偏锁定"
            +bool is_noise_service
        }
        class ModuleDependency {
            <<contract_table: contract_module_dependencies>>
            +uint64 id PK
            +uint product_id
            +uint consumer_element_id
            +uint64? service_id FK
            +uint64? contract_id FK
            +uint? provider_element_id
            +string dep_source "MANUAL | AUTO_CSG_SYNTH | AUTO_RPC_ATTR"
            +bool is_external
        }
        class DependencyDecision {
            <<contract_table: contract_dependency_decisions>>
            +uint64 id PK
            +uint product_id
            +uint consumer_element_id
            +uint64 service_id FK
            +string decision "IGNORED | VIOLATION"
        }
    }

    namespace PhysicalRuntime_Discovery_Domain {
        class Agent {
            <<contract_table: contract_agents>>
            +uint64 id PK
            +uint product_id
            +string endpoint
            +string scope "SHARED | PRIVATE"
            +string status
            +string lease_type "RECORDING | REPLAY"
        }
        class ArchProcessGroup {
            <<contract_table: contract_arch_process_groups>>
            +uint64 id PK
            +uint product_id
            +string code
            +string name
        }
        class ArchProcess {
            <<contract_table: contract_arch_processes>>
            +uint64 id PK
            +uint product_id
            +uint64? group_id FK
            +string code
            +string declared_role "SERVER | CLIENT_ONLY | DUAL"
            +string identity_fingerprint
            +string lifecycle "PROVISIONAL | CONFIRMED"
            +string origin "MANUAL | DISCOVERY | MIGRATED"
        }
        class Process {
            <<contract_table: contract_processes>>
            +uint64 id PK
            +uint64 agent_id FK
            +string csg_endpoint
            +uint64 arch_process_id FK
            +int effective_listen_port
            +string observed_exe_path
            +jsonb observed_loaded_libs ".so 列表"
            +string observed_role
        }
        class ModuleProcessBinding {
            <<bridge_table: contract_module_process_bindings>>
            +uint64 id PK
            +uint product_id
            +uint module_element_id
            +uint64 arch_process_id FK
            +string binding_source "MANUAL|ARTIFACT_MATCH|SO_MAP_MATCH|PROTO_INFERRED|CLAIM_AUTO"
            +string confidence "HIGH | MEDIUM | LOW"
            +string artifact_hint
        }
        class DiscoverySnapshot {
            <<runtime_fact: contract_discovery_snapshots>>
            +uint64 id PK
            +uint64 agent_id FK
            +string csg_addr
            +string trigger_mode
            +timestamptz captured_at
        }
        class ServicePlacement {
            <<runtime_fact: contract_service_placements>>
            +uint64 id PK
            +uint64 module_service_id FK
            +uint64 process_id FK
            +uint64 agent_id FK
            +uint64 arch_process_id FK
            +uint64? last_snapshot_id FK
            +string raw_service_name
            +string observed_transport "TCP | MESH | MIXED"
            +string status "ACTIVE | STALE | RETIRED"
        }
        class ProcessDependency {
            <<runtime_fact: contract_process_dependencies>>
            +uint64 id PK
            +uint64 consumer_process_id FK
            +uint64 agent_id FK
            +uint64 consumer_arch_process_id FK
            +string service_name
            +uint64? service_id FK
            +string provider_kind "LOCAL_ENROLLED|LOCAL_UNENROLLED|REMOTE_LDC|OFFLINE"
            +uint64? provider_process_id FK
            +uint64? provider_arch_process_id FK
            +string source "CSG_SUB | RPC_OBSERVED"
            +string status "ACTIVE | STALE | RETIRED"
        }
    }

    %% 1. 逻辑架构内部与跨库软引用
    PlatformArchElement "0..1" --> "0..*" PlatformArchElement : parent_id 四级树
    ArchProfile "0..1" ..> "1" PlatformArchElement : 软引用 arch_element_id

    %% 2. 代码仓与 Proto 资产链
    GitRepo "0..1" ..> "1" Repository : 软引用 platform_repo_id
    GitRepo "0..*" ..> "0..1" PlatformArchElement : 软引用 subsystem_element_id
    GitRepo "1" *-- "0..*" GitProtoBundle : git_repo_id
    GitRepo "1" *-- "0..*" ProtoFile : git_repo_id
    GitProtoBundle "1" o-- "0..*" ProtoFile : bundle_id
    ProtoSchema "0..*" ..> "0..1" GitRepo : git_repo_id
    ProtoSchema "0..*" ..> "0..1" GitProtoBundle : source_bundle_id
    ProtoSchema "1" *-- "0..*" ProtoOperation : schema_id
    ProtoOperation "0..*" ..> "0..1" ProtoFile : (git_repo_id, proto_file) 映射
    ProtoImportOwner "0..*" ..> "1" GitRepo : owner_git_repo_id

    %% 3. ADR-38 桥 1: 设计期归属物化
    ProtoFile "0..*" ..> "0..1" PlatformArchElement : owner_element_id (repo_id+subdir)
    ProtoFile "0..*" ..> "0..1" PlatformArchElement : owner_subsystem_element_id (回退)

    %% 4. 服务供给与多实现契约
    ServiceContract "0..*" ..> "1" PlatformArchElement : definer_element_id (CONTRACT_LIB)
    ModuleService "0..*" ..> "0..1" PlatformArchElement : module_element_id (BUSINESS认领)
    ModuleService "0..*" --> "0..1" ServiceContract : contract_id (MULTI_IMPL)
    ModuleService "0..*" ..> "0..1" ProtoOperation : ADR-34 + Tier1c 撮合

    %% 5. 物理架构与进程发现
    ArchProcessGroup "0..1" o-- "0..*" ArchProcess : group_id
    Agent "1" *-- "0..*" Process : agent_id
    ArchProcess "1" *-- "0..*" Process : arch_process_id
    Agent "1" *-- "0..*" DiscoverySnapshot : agent_id
    ModuleProcessBinding "0..*" ..> "1" PlatformArchElement : module_element_id (BUSINESS)
    ModuleProcessBinding "0..*" --> "1" ArchProcess : arch_process_id (N:M)

    %% 6. 运行期服务放置与物理依赖
    ModuleService "1" *-- "0..*" ServicePlacement : module_service_id
    Process "1" *-- "0..*" ServicePlacement : process_id
    ServicePlacement "0..*" --> "0..1" DiscoverySnapshot : last_snapshot_id
    Process "1" *-- "0..*" ProcessDependency : consumer_process_id
    Process "0..1" <-- "0..*" ProcessDependency : provider_process_id
    ModuleService "0..1" <-- "0..*" ProcessDependency : service_id

    %% 7. 逻辑依赖合成与裁决保护
    ModuleDependency "0..*" ..> "1" PlatformArchElement : consumer_element_id
    ModuleDependency "0..*" ..> "0..1" PlatformArchElement : provider_element_id
    ModuleDependency "0..*" --> "0..1" ModuleService : service_id
    ModuleDependency "0..*" --> "0..1" ServiceContract : contract_id
    ModuleDependency "0..*" ..> "0..*" ProcessDependency : dep_source=AUTO_CSG_SYNTH
    DependencyDecision "0..*" --> "1" ModuleService : service_id
    DependencyDecision "0..*" ..> "1" PlatformArchElement : consumer_element_id
```

---

## 3. 分页聚焦类图（按架构会议 PPT 节奏逐层拆解）

为了避免单张全景图在投影仪上字体过小，建议会议中按 **「设计期供给链 → 运行期收敛链 → 拓扑生长链」** 三页依次展开。

### 3.1 第一页：设计期供给链（代码仓 `(repo_id, subdirectory)` → `ProtoFile` 物化 → 274 服务台账）

**讲解要点**：
- **上游双输入**：`PlatformArchElement` 提供 `(repo_id, subdirectory)`；`GitRepo` 额外提供 `subsystem_element_id`（支撑 68 个“有 proto 无模块”仓、2,196 个文件的 100% 子系统托底）。
- **零写放大**：不冗余扩展 `contract_proto_operations`，通过 `(git_repo_id, proto_file)` 批量关联 `ProtoFile` 即可把归属透出至服务目录、活体文档与 MR 破坏性变更影响面。
- **角色分流（不变量 `O-2`）**：`ProtoFile.owner_element_id` 允许指向 `CONTRACT_LIB`（设计期可以知道接口库归属），但投影至运行期供给时严格分流到 `ServiceContract`（`MULTI_IMPL`）。

```mermaid
classDiagram
    direction LR

    class PlatformArchElement {
        <<architecture_elements>>
        +uint id
        +string type "subsystem | module"
        +uint? repo_id
        +string subdirectory
    }
    class ArchProfile {
        <<contract_arch_profiles>>
        +uint arch_element_id
        +string module_kind "BUSINESS | CONTRACT_LIB"
        +int layer_level
    }
    class GitRepo {
        <<contract_git_repos>>
        +uint64 id
        +uint64 platform_repo_id
        +uint? subsystem_element_id
    }
    class ProtoFile {
        <<contract_proto_files>>
        +uint64 id
        +uint64 git_repo_id
        +string repo_file_path
        +string clean_rel_path
        +bool is_external_copy
        +bool is_harvested_base
        +uint? owner_element_id
        +uint? owner_subsystem_element_id
        +string owner_match_status "9 态 MECE"
        +string owner_gap_reason "NO_REPO_MODULE | NO_SUBDIR"
        +string owner_matched_subdir
        +bool owner_manual_override
    }
    class ProtoSchema {
        <<contract_proto_schemas>>
        +uint64 id
        +uint64? git_repo_id
        +bool is_active
    }
    class ProtoOperation {
        <<contract_proto_operations>>
        +uint64 id
        +uint64 schema_id
        +string proto_file
        +string service_name "{pkg}.{Svc}"
        +string operation
    }
    class ServiceContract {
        <<contract_service_contracts>>
        +uint64 id
        +string service_name
        +uint definer_element_id
        +string provide_mode "MULTI_IMPL"
    }

    ArchProfile "0..1" ..> "1" PlatformArchElement : arch_element_id
    GitRepo "0..*" ..> "0..1" PlatformArchElement : subsystem_element_id
    GitRepo "1" *-- "0..*" ProtoFile : git_repo_id
    ProtoFile "0..*" ..> "0..1" PlatformArchElement : owner_element_id (命中模块)
    ProtoFile "0..*" ..> "0..1" PlatformArchElement : owner_subsystem_element_id (子系统回退)
    ProtoSchema "1" *-- "0..*" ProtoOperation : schema_id
    ProtoOperation "0..*" ..> "0..1" ProtoFile : (git_repo_id, proto_file) 映射
    ServiceContract "0..*" ..> "1" PlatformArchElement : definer_element_id (CONTRACT_LIB)
```

---

### 3.2 第二页：运行期收敛链（三通道绑进程 + `Tier 1c SupplyHint` + 双层服务自动认领）

**讲解要点**：
- **双层台账（拍板 `Q1`）**：`ProtoOperation` 管设计期 `{package}.{Service}`；`contract_module_services` 严守 `ADR-34` 线网真实名 `<ShortServiceName>-<InstanceName>`（如 `AccountService-LocalAccountService`），绝不在编译期盲插假服务。
- **飞轮闭环（`D8` + `D4`）**：
  1. 进程可以通过通道 1（可执行产物 `ARTIFACT_MATCH`）、通道 2（动态库 `.so` `SO_MAP_MATCH`）或通道 3（已归属 `ProtoFile` 反推 `PROTO_INFERRED`）高置信绑定到模块；
  2. 多包同名短名冲突（`Tier 1c`）时，用进程已高置信归属的模块/仓集合构造 `ProtoMatchSupplyHint`，与候选 `.proto` 的 `(owner_element_id, platform_repo_id)` 做**模块级 → 仓级分层交集**，唯一命中直接升格 `EXACT`；
  3. 当 `ProtoFile.owner_match_status == MATCHED_EXACT` 且 `ModuleKind == BUSINESS` 时，`Enroll` 自动落定 `ModuleService(auto_claimed=true)` 并反向补全 `ModuleProcessBinding(CLAIM_AUTO)`。

```mermaid
classDiagram
    direction LR

    class Agent {
        <<contract_agents>>
        +uint64 id
        +string scope "SHARED | PRIVATE"
    }
    class ArchProcess {
        <<contract_arch_processes>>
        +uint64 id
        +string code
        +string identity_fingerprint
        +string lifecycle "PROVISIONAL | CONFIRMED"
    }
    class Process {
        <<contract_processes>>
        +uint64 id
        +uint64 agent_id
        +uint64 arch_process_id
        +string observed_exe_path
        +jsonb observed_loaded_libs
    }
    class ModuleProcessBinding {
        <<contract_module_process_bindings>>
        +uint64 id
        +uint module_element_id
        +uint64 arch_process_id
        +string binding_source "ARTIFACT | SO_MAP | PROTO_INFERRED | CLAIM_AUTO"
        +string confidence "HIGH | MEDIUM | LOW"
    }
    class ProtoMatchSupplyHint {
        <<runtime_dto: proto_match.go>>
        +uint[] ConfidentModuleIDs
        +uint[] ConfidentRepoIDs
    }
    class ProtoMatchIndex {
        <<runtime_index: proto_match.go>>
        +MatchWithHint(svcName, recOps, hint)
        +string DisambiguationSource "SUPPLY_HINT_MODULE | SUPPLY_HINT_REPO"
    }
    class ServicePlacement {
        <<contract_service_placements>>
        +uint64 id
        +uint64 module_service_id
        +uint64 process_id
        +string raw_service_name
        +string status "ACTIVE | STALE | RETIRED"
    }
    class ModuleService {
        <<contract_module_services>>
        +uint64 id
        +uint? module_element_id
        +string service_name "ShortSvc-Instance"
        +string proto_service_name "{pkg}.{Svc}"
        +string proto_match_confidence "EXACT | FINGERPRINT | HEURISTIC | NONE"
        +bool auto_claimed
        +bool claim_locked
    }

    Agent "1" *-- "0..*" Process : agent_id
    ArchProcess "1" *-- "0..*" Process : arch_process_id
    ModuleProcessBinding "0..*" --> "1" ArchProcess : arch_process_id
    Process "1" *-- "0..*" ServicePlacement : process_id
    ModuleService "1" *-- "0..*" ServicePlacement : module_service_id
    ModuleProcessBinding ..> ProtoMatchSupplyHint : 贡献 ConfidentModuleIDs / RepoIDs
    Process ..> ProtoMatchSupplyHint : 贡献 SO_MAP / ARTIFACT 精确信号
    ProtoMatchSupplyHint ..> ProtoMatchIndex : Tier 1c 模块/仓交集消歧
    ProtoMatchIndex ..> ModuleService : EXACT 且 MATCHED_EXACT & BUSINESS -> auto_claimed=true
```

---

### 3.3 第三页：拓扑自动生长链（物理订阅升维逻辑依赖 + `SCHEMA_IMPORT` 正交图层）

**讲解要点**：
- **为什么之前拓扑长不出来？** `dep_synthesis.go` 以前遇到未认领服务就跳过（`4` 条认领 → 几乎全丢弃）。现在自动认领和自动进程绑定就绪后：
  - 若消费进程只绑了 **1 个业务模块** 且存在活跃 `CSG_SUB` `ProcessDependency`，在 `auto_synthesize_single_module_dep = true` 时直接合成 `ModuleDependency(dep_source='AUTO_CSG_SYNTH')`；
  - 若消费进程承载 **多个业务模块**（聚合进程），结合 Stage 2 RPC 调用链归因推送推荐到架构收件箱（`RecommendationSource = STAGE2_RPC`）。
- **人工裁决防覆盖（不变量 `O-4`）**：用户在画布或收件箱标为 `IGNORED` 或 `VIOLATION` 的元组写入 `DependencyDecision`，自动合成引擎永久跳过。
- **语义正交隔离（`D6` / `Q4`）**：`ProtoFile.imports_json` 跨模块引用仅在 `/api/topology/schema-imports` 作为独立只读图层 `SCHEMA_IMPORT` 叠加展示，绝不写进 `ModuleDependency`。

```mermaid
classDiagram
    direction LR

    class ProcessDependency {
        <<contract_process_dependencies>>
        +uint64 id
        +uint64 consumer_process_id
        +uint64 consumer_arch_process_id
        +uint64? service_id
        +uint64? provider_arch_process_id
        +string source "CSG_SUB | RPC_OBSERVED"
        +string status "ACTIVE | STALE"
    }
    class ModuleProcessBinding {
        <<contract_module_process_bindings>>
        +uint module_element_id
        +uint64 arch_process_id
    }
    class ModuleService {
        <<contract_module_services>>
        +uint64 id
        +uint? module_element_id
        +uint64? contract_id
    }
    class DependencyDecision {
        <<contract_dependency_decisions>>
        +uint64 id
        +uint consumer_element_id
        +uint64 service_id
        +string decision "IGNORED | VIOLATION"
    }
    class ModuleDependency {
        <<contract_module_dependencies>>
        +uint64 id
        +uint consumer_element_id
        +uint64? service_id
        +uint? provider_element_id
        +string dep_source "MANUAL | AUTO_CSG_SYNTH | AUTO_RPC_ATTR"
    }
    class ProtoFile {
        <<contract_proto_files>>
        +uint64 id
        +uint? owner_element_id
        +jsonb imports_json
    }
    class SchemaImportGraph {
        <<readonly_view: GET /api/topology/schema-imports>>
        +uint source_module_id
        +uint target_module_id
        +string import_path
    }

    ProcessDependency "0..*" --> "0..1" ModuleService : service_id (已认领)
    ProcessDependency ..> ModuleProcessBinding : consumer_arch_process_id -> 消费方模块集合
    ModuleProcessBinding ..> ModuleDependency : 1 个业务模块 -> AUTO_CSG_SYNTH
    ModuleService "0..1" <-- "0..*" ModuleDependency : service_id
    DependencyDecision "0..*" --> "1" ModuleService : 拦截已裁决 IGNORED / VIOLATION
    ProtoFile ..> SchemaImportGraph : 仅跨模块 imports_json 独立只读图层
```

---

## 4. 设计期归属物化 9 态 MECE 状态机（`owner_match_status`）

**讲解要点**：每一份未删除的 `ProtoFile` 在 `ReconcileProtoFileOwnership` 中**互斥且完备（MECE）**地落入以下 9 态之一；其中 `owner_manual_override = true` 直接免疫自动重算，而 `MATCHED_SUBSYSTEM_FALLBACK` 是一条关键的**只读托底分支**（有归属展现，但严禁自动认领与依赖合成）。

```mermaid
stateDiagram-v2
    [*] --> PENDING : 新同步 ProtoFile 入库

    PENDING --> MANUAL_LOCKED : owner_manual_override = true
    state "人工锁定态 (免疫自动重算)" as MANUAL_LOCKED

    PENDING --> EXEMPT_SHARED_BASE : 步骤1: IsHarvestedBase / BASE_LIB\n或命中 exempt_globs (如 **/extpg/**)
    PENDING --> EXTERNAL_COPY : 步骤2: 未豁免且 is_external_copy = true\n(Stage C+ R3 落败副本)

    state "步骤3: 仓内模块 (repo_id) 段边界最长前缀匹配" as STEP3 {
        [*] --> MATCHED_EXACT : 命中唯一非空 subdirectory\nowner_element_id = module.id
        [*] --> AMBIGUOUS : 最长前缀命中 >= 2 个模块\n写入 owner_candidates_json
        [*] --> MATCHED_REPO_ROOT : 无非空匹配且全仓仅 1 个模块\n(subdirectory == "" & allow_repo_root_fallback)
        [*] --> GAP_CHECK : 未命中任何模块\n设定 owner_gap_reason (NO_REPO_MODULE / NO_SUBDIR)
    }

    PENDING --> STEP3 : 步骤1 & 步骤2 均未命中

    GAP_CHECK --> MATCHED_SUBSYSTEM_FALLBACK : 步骤4a: GitRepo.SubsystemElementID != NULL\nowner_element_id = NULL\nowner_subsystem_element_id = 仓子系统ID
    GAP_CHECK --> UNMATCHED_NO_REPO_MODULE : 步骤4b: 仓未绑子系统\ngap_reason = NO_REPO_MODULE
    GAP_CHECK --> UNMATCHED_NO_SUBDIR : 步骤4c: 仓未绑子系统\ngap_reason = NO_SUBDIR

    note right of MATCHED_EXACT
        唯一全自动准入态 (当 ModuleKind == BUSINESS):
        1. 允许 Enroll 自动认领 ModuleService
        2. 允许三通道 PROTO_INFERRED 自动进程绑定
        3. 允许 Tier 1c SupplyHint 消歧
        (若为 CONTRACT_LIB 则分流至 ServiceContract)
    end note

    note right of MATCHED_SUBSYSTEM_FALLBACK
        只读展示托底红线 (不变量 O-5):
        - 活体文档 / 目录 / 大盘正常归属到子系统
        - 保留 owner_gap_reason 供 code-bench 派单补数
        - 严禁用于自动认领、进程绑定与依赖合成
    end note

    note right of EXTERNAL_COPY
        不变量 O-1 + D9 运营闭环:
        触发「重复供给侦测工单」
        出口1: 确认为基座 -> 追加 exempt_globs
        出口2: 确认为拷贝 -> 转 ADR-35 源码整改
    end note
```

---

## 5. 端到端自动化联动时序图（三触发物化 → `Enroll` 自动收敛 → 拓扑自动生长）

```mermaid
sequenceDiagram
    autonumber
    actor Admin as 架构师 / 管理员
    participant CB as code-bench<br/>(architecture_elements)
    participant Pipe as Proto 流水线 /<br/>ArchElementSyncReconciler
    participant Own as ReconcileProtoFileOwnership<br/>(proto_ownership.go)
    participant Agent as 现网 Agent<br/>(CSG + /proc)
    participant Enroll as Discovery Enroll<br/>(enroll.go + proto_match.go)
    participant Synth as 依赖自动合成<br/>(dep_synthesis.go)
    participant Topo as /topology & /proto-catalog

    rect rgb(238, 245, 255)
        Note over CB,Own: 阶段一：设计期归属物化（三处幂等触发，P0 / M64）
        alt 触发 1: Git Sync Stage C+ / Stage ④ 发布末尾
            Pipe->>Own: ReconcileProtoFileOwnership(product_id)
        else 触发 2: code-bench 补录 repo_id / subdirectory
            CB-->>Pipe: ArchElementSyncReconciler 检测到变更指纹变化
            Pipe->>Own: 自动增量触发 ReconcileProtoFileOwnership
        else 触发 3: 手动对账
            Admin->>Own: POST /api/proto-ownership/reconcile
        end
        Own->>Own: 跳过 owner_manual_override=true<br/>按 9 态 MECE 落库 owner_element_id & owner_subsystem_element_id
        Own-->>Topo: 274 设计期服务 & 68 仓 2,196 文件立即可见归属；未豁免副本产出 D9 工单
    end

    rect rgb(240, 253, 244)
        Note over Agent,Enroll: 阶段二：运行期发现、Tier 1c 消歧与双层自动收敛（P1 / M65）
        Agent->>Enroll: 上报运行进程、exe 路径、.so 列表、CSG PUB/SUB
        Enroll->>Enroll: 创建/刷新 ArchProcess, Process, ServicePlacement<br/>写入线网 ModuleService (<ShortSvc>-<Inst>)
        Enroll->>Enroll: BuildProcessSupplyHints()<br/>(确认绑定 > SO_MAP > 精确 ARTIFACT，禁模糊前缀)
        Enroll->>Enroll: ProtoMatchIndex.MatchWithHint(svcName, recOps, hint)
        alt Tier 1c 短名冲突但模块/仓交集唯一 (len == 1)
            Enroll->>Enroll: 升格 Confidence = EXACT (SUPPLY_HINT_MODULE / REPO)
        end
        alt EXACT 且 ProtoFile == MATCHED_EXACT 且 BUSINESS & !claim_locked
            Enroll->>Enroll: 自动认领 ModuleService (auto_claimed=true)<br/>并补全 ModuleProcessBinding (CLAIM_AUTO)
        else CONTRACT_LIB / AMBIGUOUS / SUBSYSTEM_FALLBACK
            Enroll-->>Topo: 严禁自动认领：分流 ServiceContract 或入架构收件箱
        end
    end

    rect rgb(255, 247, 237)
        Note over Enroll,Topo: 阶段三：拓扑自动生长与图层隔离（P2 / M66）
        Enroll->>Synth: 活跃 ProcessDependency (CSG_SUB, service_id 已认领)
        Synth->>Synth: 校验消费方 ArchProcess 是否仅绑 1 个 BUSINESS 模块<br/>且不在 DependencyDecision (IGNORED / VIOLATION)
        alt auto_synthesize_single_module_dep == true
            Synth->>Topo: 自动写入 ModuleDependency (dep_source = AUTO_CSG_SYNTH)
        else 多模块聚合进程
            Synth-->>Topo: 结合 Stage 2 RPC 调用链归因推送收件箱推荐
        end
        Topo->>Topo: /topology 叠加可选只读图层 GET /api/topology/schema-imports
    end
```

---

## 6. 架构会议讲解速查表（直接应对评审 Q&A）

### 6.1 表 A：核心实体、连接键与代码落点速查（20 个实体）

| 所属域 | 实体（表名） | 关键连接键 / 关系 | 物理 / 软引用性质 | 代码定义 |
| :--- | :--- | :--- | :--- | :--- |
| **逻辑架构 SSOT** | `PlatformArchElement` (`architecture_elements`) | `id`、`parent_id`、`repo_id`、`subdirectory`、`artifacts` | `code-bench` 只读共享表 | [`models/platform_arch.go`](../../models/platform_arch.go#L20-L36) |
| **逻辑架构扩展** | `ArchProfile` (`contract_arch_profiles`) | `arch_element_id`（UK）、`layer_level`、`module_kind` | 软引用 `architecture_elements` | [`models/arch_profile.go`](../../models/arch_profile.go#L38-L54) |
| **代码仓 SSOT** | `Repository` (`repositories`) | `id`、`url`、`branch` | 平台只读共享表 | [`models/types.go`](../../models/types.go#L15) |
| **契约仓配置** | `GitRepo` (`contract_git_repos`) | `platform_repo_id`（UK）、`subsystem_element_id` | 软引用 `repositories` 与子系统 | [`models/git_repo.go`](../../models/git_repo.go#L209-L252) |
| **编译包单元** | `GitProtoBundle` (`contract_git_proto_bundles`) | `git_repo_id`、`subdir_path`、`target_schema_name` | 表内关联 `GitRepo` (1:N) | [`models/git_repo.go`](../../models/git_repo.go#L477-L502) |
| **Proto 源文件** | `ProtoFile` (`contract_proto_files`) | `git_repo_id`、`repo_file_path`、**8 个物化归属列** | `owner_*` 软引用 `architecture_elements` | [`models/git_repo.go`](../../models/git_repo.go#L540-L579) |
| **跨仓导入裁决** | `ProtoImportOwner` (`contract_proto_import_owners`) | `(product_id, logical_path)` → `owner_git_repo_id` | `MANUAL` 裁决免于重复告警 | [`models/git_repo.go`](../../models/git_repo.go#L647-L657) |
| **编译描述集** | `ProtoSchema` (`contract_proto_schemas`) | `git_repo_id`、`source_bundle_id`、`is_active` | 关联 `GitRepo` / `Bundle` | [`models/proto_schema.go`](../../models/proto_schema.go#L35-L63) |
| **契约服务方法** | `ProtoOperation` (`contract_proto_operations`) | `schema_id`、`proto_file`、`service_name`、`proto_service` | 外键 `ProtoSchema`；按 `(git_repo_id, proto_file)` 映射 `ProtoFile` | [`models/proto_schema.go`](../../models/proto_schema.go#L68-L85) |
| **多实现契约** | `ServiceContract` (`contract_service_contracts`) | `service_name`（UK）、`definer_element_id`（`CONTRACT_LIB`） | 软引用定义方 `CONTRACT_LIB` | [`models/arch.go`](../../models/arch.go#L90-L103) |
| **运行期服务台账** | `ModuleService` (`contract_module_services`) | `module_element_id`、`contract_id`、`service_name`、`auto_claimed`、`claim_locked` | 软引用 `BUSINESS` 模块；外键 `ServiceContract` | [`models/arch.go`](../../models/arch.go#L134-L162) |
| **逻辑依赖边** | `ModuleDependency` (`contract_module_dependencies`) | `consumer_element_id`、`service_id`、`provider_element_id`、`dep_source` | 软引用消费/提供模块；外键 `ModuleService` | [`models/arch.go`](../../models/arch.go#L192-L211) |
| **依赖裁决锁定** | `DependencyDecision` (`contract_dependency_decisions`) | `(consumer_element_id, service_id)` → `IGNORED/VIOLATION` | 外键 `ModuleService`；防自动覆盖 | [`models/discovery.go`](../../models/discovery.go#L243-L253) |
| **宿主机 Agent** | `Agent` (`contract_agents`) | `endpoint`、`scope(SHARED\|PRIVATE)` | 物理宿主机运行环境锚点 | [`models/agent.go`](../../models/agent.go#L33-L71) |
| **进程分组** | `ArchProcessGroup` (`contract_arch_process_groups`) | `product_id`、`code` | 1:N 分组 `ArchProcess` | [`models/arch.go`](../../models/arch.go#L11-L23) |
| **标准物理进程** | `ArchProcess` (`contract_arch_processes`) | `code`、`identity_fingerprint`、`lifecycle` | 跨环境稳定进程蓝图 | [`models/arch.go`](../../models/arch.go#L43-L67) |
| **逻辑↔物理桥** | `ModuleProcessBinding` (`contract_module_process_bindings`) | `(module_element_id, arch_process_id)`、`binding_source`、`confidence` | N:M 桥表；外键 `ArchProcess` | [`models/arch_profile.go`](../../models/arch_profile.go#L59-L71) |
| **进程实例** | `Process` (`contract_processes`) | `(agent_id, csg_endpoint, arch_process_id)`、`observed_exe_path`、`observed_loaded_libs` | 外键 `Agent` 与 `ArchProcess` | [`models/agent.go`](../../models/agent.go#L77-L122) |
| **现网发现快照** | `DiscoverySnapshot` (`contract_discovery_snapshots`) | `(agent_id, csg_addr, captured_at)` | 外键 `Agent` | [`models/discovery.go`](../../models/discovery.go#L57-L74) |
| **服务放置事实** | `ServicePlacement` (`contract_service_placements`) | `(module_service_id, process_id)`、`observed_transport`、`status` | 外键 `ModuleService` / `Process` / `Agent` / `ArchProcess` | [`models/discovery.go`](../../models/discovery.go#L124-L146) |
| **物理订阅边** | `ProcessDependency` (`contract_process_dependencies`) | `(consumer_process_id, service_name)`、`service_id`、`provider_process_id` | 外键 `Process` / `ArchProcess` / `ModuleService` | [`models/discovery.go`](../../models/discovery.go#L182-L207) |

---

### 6.2 表 B：6 条核心架构不变量（`O-1 ~ O-6`）与 4 道人工锁定护栏

| 不变量 / 护栏 | 约束内容 | 防呆落点 |
| :--- | :--- | :--- |
| **`O-1` 副本绝缘** | Stage C+ 裁决 `is_external_copy = true` 且未命中 `exempt_globs` 的文件落 `EXTERNAL_COPY`，**永不参与**模块供给归属 | [`proto_ownership.go`](../../internal/server/topology/proto_ownership.go) |
| **`O-2` `CONTRACT_LIB` 隔离** | 允许 `ProtoFile.owner_element_id` 指向 `CONTRACT_LIB` 表达设计期归属，但运行期自动认领与进程绑定遇到 `CONTRACT_LIB` 时必须分流至 `ServiceContract` | [`auto_claim.go`](../../internal/server/topology/auto_claim.go) |
| **`O-3` 物理一致性 `I4'`** | 自动认领服务严格同步校验并补齐宿主进程的 `ModuleProcessBinding`；若与高置信信号冲突则退回收件箱 | `enroll.go` / `auto_claim.go` |
| **`O-4` 人工优先于自动** | **4 道防覆盖锁**：① `ProtoFile.owner_manual_override = true`；② `ModuleService.claim_locked = true`；③ `ignored_binding_recs` 列表；④ `DependencyDecision` (`IGNORED`/`VIOLATION`) | 全链路自动算子 |
| **`O-5` 子系统回退红线** | `MATCHED_SUBSYSTEM_FALLBACK` 时 `owner_element_id` 必为 `NULL`，**严禁**被 `Enroll` 自动认领、自动进程绑定、`Tier 1c` 模块交集及 `dep_synthesis` 引用 | [`proto_ownership.go`](../../internal/server/topology/proto_ownership.go)、[`schema_imports.go`](../../internal/server/topology/schema_imports.go) |
| **`O-6` `SupplyHint` 严禁模糊** | `MatchWithHint` 仅允许使用确认绑定、`SO_MAP_MATCH` 与精确 `ARTIFACT_MATCH`（严禁 4 字符模糊匹配），且交集必须 `len == 1` 才升格 `EXACT` | [`proto_match.go`](../../internal/server/topology/proto_match.go)、[`auto_claim.go`](../../internal/server/topology/auto_claim.go) |

---

### 6.3 表 C：会议评审高频追问 6 问速答

| 评审高频追问 | 架构结论与依据 |
| :--- | :--- |
| **Q1：为什么不在 Proto 编译时直接往 `contract_module_services` 插入 274 条服务？** | 破坏 `ADR-34` 与 `ADR-16`：运行期线网服务名是 `<ShortServiceName>-<InstanceName>`（编译期不知道实例后缀），强行插入会造成“一服务两行”台账裂脑；且 `CONTRACT_LIB` 不可直接写 `PROVIDE`。采用**双层台账**即可兼顾设计期展示与运行期保真。 |
| **Q2：既然 68 个仓 100% 绑定了子系统，为什么不顺便自动认领服务？** | 一个子系统下往往有数十个业务模块，子系统回退无法确定具体供给模块，强行认领会污染拓扑。因此 `MATCHED_SUBSYSTEM_FALLBACK` 严格限用于活体文档/目录/大盘只读展示，并保留 `owner_gap_reason` 向 `code-bench` 派单补数。 |
| **Q3：如果 Monorepo 里某个模块 `subdirectory` 为空，会不会把整个仓的 Proto 全吞了？** | 不会。防吞噬护栏规定：**空 `subdirectory` 仅在该仓有且仅有 1 个模块时才触发 `MATCHED_REPO_ROOT` 兜底**；只要仓内存在带子目录的模块（Monorepo），空子目录绝不兜底吞噬，而是落为缺口 `NO_SUBDIR` 等待补数。 |
| **Q4：为什么不把 `ProtoFile.imports_json` 直接合成为 `ModuleDependency`？** | 语义混淆：`a.proto` `import` `b.proto` 绝大多数是复用公共结构体/枚举（Schema 模型依赖）；而 C++ RPC 调用方通常 `#include` 被调方的 `.pb.h`，在自身 `.proto` 中并没有 `import`。因此拆为独立只读图层 `SCHEMA_IMPORT`，保证调用拓扑与合规审计纯净。 |
| **Q5：全自动落库后，人工改判会不会在下一次发现或重算时被覆盖？** | 不会。4 个自动算子均配置了独立防覆盖锁（`owner_manual_override`、`claim_locked`、`ignored_binding_recs`、`DependencyDecision`），人工一旦改判即永久锁定。 |
| **Q6：目前跨机多 Agent 或“1 进程 N 模块”的消费端调用归因有什么边界？** | 严守 `ADR-38 §7.1` 边界：**跨 Agent（多机 / 跨 LDC）依赖解析 (`TODO-1`)** 与 **源码侧消费者静态扫描 (`TODO-2`)** 本期均不实施；单模块消费进程自动合成 `ModuleDependency`，多模块聚合进程依赖运行期 Stage 2 RPC 调用链归因推送到架构收件箱裁决。 |

---

### 6.4 表 D：实证基线与量化成效（来自 `ADR-38` 实测数据）

| 观测维度 | 改造前现状基线 | `ADR-38` 交付态（`M64 ~ M66`） |
| :--- | :--- | :--- |
| **设计期归属物化** | `857` 模块挂 `(repo_id, subdir)`、`4,103` Proto 仅现场临时倒推；歧义率 `0.34%` | 全量 9 态持久化物化（`PENDING == 0`），连续重算 Diff == `0`，`owner_manual_override` 零覆写 |
| **无模块但有子系统仓** | `68` 个仓（`2,196` 个 Proto）在目录与文档全部显示“无归属” | **100%** 落入 `MATCHED_SUBSYSTEM_FALLBACK`，活体文档/目录立即归入对应子系统并支持派单 |
| **跨仓重复供给治理** | `94` 条双仓重复供给路径静默混杂，无法分辨共享基座与非法拷贝 | `EXEMPT_SHARED_BASE` 与 `EXTERNAL_COPY` 严格分离，100% 侦测并打通一键豁免 / `ADR-35` 整改双出口 |
| **服务台账与拓扑生长** | `274` 个设计期服务 vs 运行期仅 `4` 条已认领；`dep_synthesis` 几乎全跳过 | 设计期 `274` 服务完整透出；`Tier 1c SupplyHint` + 自动认领 + 自动绑定解锁拓扑自动生长 |
