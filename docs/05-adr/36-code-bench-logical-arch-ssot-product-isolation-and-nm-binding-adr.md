# ADR-36：逻辑架构归口 code-bench、全产品域隔离、现网发现驱动物理架构与 N:M 物理绑定架构决策

- **文档编号**：`36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md`
- **文档版本**：v1.2.0
- **日期**：`2026-12-06`
- **决策状态**：`Partially Superseded`
- **条款调整**　逻辑树归口 code-bench。归属物化与自动认领见 [ADR-38](./38-proto-ownership-materialization-and-automated-topology-adr.md)，提交 `f7b0340` 停用 `SO_MAP_MATCH`，当前推荐和供给线索见[架构设计 §8～9](../02-design/03-architecture-elements-and-topology.md)。契约入池改按产品树上的仓库绑定，版本隔离范围见 [ADR-41](./41-arch-tree-repo-scoping-and-product-version-branch-contract-adr.md)。
- **关联交付记录**　[M53～M57](../04-tasks/02-archive/08-m53-m57-binding.md#m53)
- **关联特性**：`F-01`~`F-05`、`F-08`、`F-14`、`F-15`、`F-18`、`F-24`~`F-34`、`F-39`、`F-44`~`F-49`
- **关联设计**：[`01-system-architecture.md`](../02-design/01-system-architecture.md)、[`03-architecture-elements-and-topology.md`](../02-design/03-architecture-elements-and-topology.md)、[`04-control-plane-and-web-console.md`](../02-design/04-control-plane-and-web-console.md)、[`05-database-schema.md`](../02-design/05-database-schema.md)、[`01-http-api-contract.md`](../03-api/01-http-api-contract.md)
- **关联外部基线**：[`code-bench ADR-01：架构元素四级层级演进（引入产品/系统层）与工程构建/职能域元数据扩展`](../../../code-bench/docs/05-adr/01-arch-element-product-tier-and-metadata-extension.md)
- **演进关系**：
  - **正式汇入五仓联动体系（对齐 `code-bench ADR-01`）**：终止 `code-contract` 自建逻辑架构主数据与 `architecture_elements` 物理隔离的状态，将 `code-bench` 的四级逻辑架构（`product → subsystem → group → module`）与 `repositories.subsystem_id` 确立为唯一逻辑真实源（SSOT）；
  - **演进并局部修订 [`ADR-09`](./09-arch-process-ssot-and-ebpf-premount-standby-adr.md)**：废止「单模块至多归属 1 个标准进程（A-03）」限制，演进为 `Module ↔ ArchProcess` **N:M** 多对多绑定模型；同时弱化手工 `ArchProcessGroup` 前置门槛，允许 `ArchProcess.GroupID` 可空；
  - **演进 [`ADR-15`](./15-scalable-topology-focus-and-layout-persistence-adr.md)**：`TopologyLayout` 的 `SHARED` 基准布局与 `PRIVATE` 书签全面按 `product_id` 隔离；
  - **演进 [`ADR-16`](./16-multi-implementation-service-contract-adr.md)**：多实现契约（`ServiceContract` / `CONTRACT_LIB` / `MULTI_IMPL`）适配 `PlatformArchElement` 软引用与 `N:M` 绑定校验；
  - **演进 [`ADR-17`](./17-topology-single-layer-drilldown-and-layout-ux-adr.md)**：逻辑拓扑兼容 `module` 直挂 `subsystem`（无 `group` 节点），物理拓扑默认按逻辑 `subsystem` 动态聚类展示；
  - **演进 [`ADR-24`](./24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md)**：默认转正 `discovery.v2_enabled` 并移除 v1 `import-blueprint` 遗留路径；升级 `I4` 认领一致性、`MULTI_HOST` 多宿主与 `PLACEMENT_DRIFT` 放置漂移语义以原生支持公共模块多进程部署；
  - **演进 [`ADR-26`](./26-shared-git-cache-and-subsystem-proto-tree-adr.md) 与 [`ADR-29`](./29-proto-contract-pipeline-closure-and-ia-redesign-adr.md)**：共享 Git 同步优先读取 `repositories.subsystem_id -> product_id`，聚合 Proto 目录树（`data/protos/products/<product_id>/`）与动态解码池（`DecoderRegistry`）全面按 `product_id` 隔离；
  - **作为 [`ADR-35`](./35-proto-source-remediation-and-plan-apply-governance-adr.md) 的前置实施底座（先全量交付本 ADR，再实施 ADR-35）**：本 ADR（M53~M57）优先落地全系统 `product_id` 强隔离、`code-bench` 逻辑架构与仓库归属 SSOT（`repositories.subsystem_id -> product_id`）、分产品聚合 Proto 目录树与祖先链 `owner_id` 鉴权体系，为 ADR-35 源码整改工作台、分仓 `RemediationPlan v1` 契约及分产品外部执行凭据提供稳定地基，避免跨团队契约与数据模型二次返工。

### 修订记录

| 版本 | 日期 | 修订说明 |
| :--- | :--- | :--- |
| v1.0.0 | 2026-12-06 | 初稿：确立逻辑架构归口 `code-bench` 只读 SSOT、彻底下线旧三表、全系统按 `product_id` 强隔离、现网发现驱动物理架构、`Module ↔ ArchProcess` N:M 绑定、三通道智能推荐绑定与 M53~M57 分期落地路线。 |
| v1.1.0 | 2026-12-06 | 全仓检视与零包袱修订：<br>1. 明确项目尚未现网部署、每次部署前先执行 `make reset-db`，**彻底移除存量数据迁移脚本 (`cmd/migrate-adr36`)**，同步清理历史迁移表 `contract_mig_backups` 与 `MigrateCSGPlaceholderModules` 债务，确立 `make reset-db` 洁净重建契约（§8）；<br>2. 新增 **§9 `demo` 靶场、Proto 沙箱与大规模拓扑压测工具改造设计**（`SANDBOX_DEMO` 独立产品、直挂子系统样本、`artifacts` 对齐与测试夹具）；<br>3. 补齐全仓产品域隔离遗漏的 8 项运行时/安全/缓存组件：**分产品 `contract_product_ci_tokens`**、`SSEBroker` 按产品过滤、`protodoc` 缓存键、AST 重复结构体分产品隔离、Pipeline 分产品互斥锁与去抖、噪音规则分产品隔离、跨实体同产品一致性不变量，以及 `dashboard/overview` 与 `callgraph/hydrate` 适配。 |
| **v1.2.0** | **2026-12-06** | **演进顺序与后续准入规范明确**：确立**先全量实施本 ADR（M53~M57）、再实施 `ADR-35`** 的演进顺序；明确后续新增业务表产品域分类准入约束（§3.5）、分产品机器 Token 标准隔离范式（§6.2）以及 M53~M57 与 `ADR-35` 的衔接约定（§10）。 |

---

## 1. 背景、现状割裂诊断与战略目标

### 1.1 现状对比与五仓联动拓扑演进

平台已在 `code-bench` 中通过共享表 `architecture_elements` 落地了包含 `product`（产品/系统）→ `subsystem`（子系统）→ `group`（功能组）→ `module`（功能模块）的严格四级逻辑架构主数据，并在 [`code-bench ADR-01`](../../../code-bench/docs/05-adr/01-arch-element-product-tier-and-metadata-extension.md) 中带动 `code-shield`、`code-archdoc`、`code-pipeline` 实现了共享库只读接入与「产品/系统 → 子系统」两级联动。唯有 `code-contract` 仍独立维护着 `contract_subsystems`、`contract_functional_groups`、`contract_modules` 三张封闭物理表，与平台主数据完全割裂。

```mermaid
flowchart LR
    subgraph BEFORE["现状：逻辑双写割裂 + 缺失产品域 + 高手工门槛"]
        direction TB
        CB1["code-bench<br/>architecture_elements<br/>(product/subsystem/group/module)<br/>+ artifacts / repo_id / subdir"]
        SH1["code-shield / archdoc / pipeline<br/>已直读共享表"]
        CC1["code-contract<br/>自建 contract_subsystems/groups/modules<br/>(三级全局唯一, 无 product)"]
        CB1 -->|"只读共享"| SH1
        CB1 -.->|"完全隔离 (手工重复录入)"| CC1
    end

    subgraph AFTER["目标态：逻辑归口 code-bench + 现网构建物理 + N:M 轻量绑定"]
        direction TB
        CB2["code-bench (唯一逻辑 SSOT)<br/>architecture_elements + repositories"]
        subgraph CC2["code-contract (按 product_id 强隔离)"]
            PROF["contract_arch_profiles<br/>(layer_level / module_kind)"]
            DISC["现网发现 (L0 → L1)<br/>Agent 自动建 ArchProcess / Process / Placement"]
            BIND["contract_module_process_bindings<br/>(N:M 绑定 + 三通道智能推荐)"]
            DISC --> BIND
            PROF --> BIND
        end
        CB2 -->|"共享只读 PlatformArchElement"| PROF
        CB2 -->|"repositories.subsystem_id → product_id"| CC2
    end
```

`code-bench` 与 `code-contract` 当前实现的精确结构差异如下：

| 对比维度 | `code-bench`（平台 SSOT） | `code-contract`（当前实现） | 割裂导致的问题 |
| :--- | :--- | :--- | :--- |
| **层级结构** | 四级：`product` → `subsystem` → `group`（可嵌套 / **可省略**）→ `module`（`models/models.go`） | 三级：`Subsystem` → `FunctionalGroup` → `Module`（`models/arch.go`） | **缺失顶层「产品/系统」概念**；`Module.GroupID NOT NULL` 与 `code-bench` 允许 `module` 直挂 `subsystem` 冲突 |
| **唯一性作用域** | `subsystem` / `module` 在**所属 `product` 内唯一**，跨产品允许重名（`handlers/arch.go`） | `Subsystem.Code`、`Module.Code`、`ArchProcess.Code`、`ModuleService.ServiceName`、`ProtoSchema.Name` 均**全局唯一** | 接入多产品线时必然爆发编码与服务名冲突，拓扑、收件箱、契约库与大盘无法按产品隔离 |
| **工程元数据** | 已沉淀 `owner_id`、`related_developers`、`repo_id`、`subdirectory`、`artifacts`（`name:SCH,LCH,MCH,DHH`）、`fd_code` | 仅存基础编码、名称与 `owner_id` | 用户被迫手工重复录入架构树，且完全浪费了现成的代码仓路径与构建产物线索 |
| **契约治理属性** | 无（通用平台主数据，不宜污染） | `LayerLevel`（分层防倒挂）、`ModuleKind`（`BUSINESS`/`CONTRACT_LIB`）、进程绑定、`ModuleService`、`ServiceContract`、`ModuleDependency` | 必须保留在 `code-contract` 作为领域扩展属性 |
| **物理架构来源** | 无（只负责逻辑架构） | [`ADR-24`](./24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md) 已建成 L0 快照 → L1 物理实例（`Process` / `ServicePlacement` / `ProcessDependency`）与类型（`ArchProcess`），但 `discovery.v2_enabled` 默认仍为 `false` | 现网发现能力已就绪，但仍被旧表结构和手工前置心智拖累 |

### 1.2 四大核心痛点总结

1. **双份维护造成极高手工成本**：架构师与研发已在 `code-bench` 维护了完整的产品四级树、负责人与代码仓映射，进入 `code-contract` 却必须重新手工创建子系统、功能组、模块与进程组，严重阻碍规模化推广。
2. **缺乏「产品/系统 (`product`)」一等域，无法隔离单一产品视角**：实际研发、测试、录制、回放与契约治理工作均围绕**单一产品**展开；缺乏 `product_id` 隔离会导致多产品的逻辑节点、物理环境（Agent）、Proto 描述集、黄金用例与拓扑混杂在同一命名空间。
3. **不变量 `A-03`（1 模块至多归属 1 个进程）不符合公共模块客观部署**：既有公共功能模块常被多个不同业务子系统或不同物理进程打包/加载复用；强行限制单进程绑定导致公共模块绑定失效或被迫造出多个重复模块。
4. **已有线索未被用于自动化绑定**：`code-bench` 的 `artifacts`（构建产物列表）和 `(repo_id, subdirectory)` 与 `code-contract` 现网发现的 `ObservedExePath` / 64B 服务结合，本可直接自动推导「进程 ↔ 模块」与「服务 ↔ 模块」关系，目前却完全依赖人工逐条查找与绑定。

### 1.3 否决方案永久记录 (Rejected Alternatives)

| 被否决方案 | 否决理由 |
| :--- | :--- |
| **R1：继续通过定时任务把 `architecture_elements` 拷贝同步到旧三张表** | 会制造长期双写与同步延迟；`contract_modules.group_id NOT NULL` 无法承接直挂 `subsystem` 的模块；产品重命名或节点调整时同步脚本极易出错。 |
| **R2：保留 `contract_modules` 作为长期 1:1 影子对齐表（仅放开 `group_id` 可空）** | 虽能减少既有外键列名改造，但长期存在“幽灵影子行”清理与状态漂移负担；不如彻底废除旧三表、直接软引用 `architecture_elements.id` + 轻量扩展表干净彻底。 |
| **R3：将 `layer_level`、`module_kind`、`arch_process` 绑定等契约字段反向加进 `code-bench.architecture_elements`** | 破坏微前端子系统边界分离原则，使基础平台主数据表耦合特定子系统业务语义，且无法满足 `code-contract` 独立迭代节奏。 |
| **R4：在 PostgreSQL 中从 `contract_*` 表向共享表 `architecture_elements` 建物理外键** | 违背子模块只读共享表架构红线（参见 `models/architecture_guard_test.go`），会导致 `code-bench` 重组、清理或导入架构节点时被下游表外键死锁阻断。 |
| **R5：维持 `A-03` 单进程限制，要求业务为每个进程拆分独立逻辑模块** | 强迫研发为了迎合工具限制去扭曲真实逻辑架构，人为制造重复模块，直接推高手工维护成本。 |

---

## 2. 核心架构决策矩阵 (Decisions)

| 编号 | 决策领域 | 选定方案 | 核心收益与边界约束 |
| :--- | :--- | :--- | :--- |
| **D1** | **逻辑架构 SSOT 归口（干净切换）** | 彻底废除 `contract_subsystems`、`contract_functional_groups`、`contract_modules` 三张自建主表；在 `models/` 定义只读共享模型 `PlatformArchElement`（映射 `architecture_elements`，**严禁**入 `OwnModels()`）；新增轻量扩展表 `contract_arch_profiles` 存储契约治理专有属性（`layer_level`、`module_kind`）与断链快照 | 零双写、零主数据重复录入；`code-contract` 不再提供逻辑架构 CRUD，仅保留只读浏览与外链跳转 `code-bench` |
| **D2** | **全域按 `product_id` 强隔离** | 引入 `product_id`（对应 `architecture_elements.id WHERE type = 'product'`）作为一等隔离域；覆盖逻辑树、物理资产（`Agent` / `ArchProcessGroup` / `ArchProcess`）、契约定义（`ModuleService` / `ServiceContract` / `ModuleDependency`）、Proto 流水线/磁盘目录/内存解码池、录制/RPC 记录/黄金用例/重放/CI 门禁、拓扑布局、大盘与收件箱 | 全部唯一索引由全局唯一演进为 `(product_id, ...)`；所有研发与治理工作严格收敛在单一产品上下文中，多产品零冲突、零串流 |
| **D3** | **放开 `Module ↔ ArchProcess` 为 N:M 绑定** | 废止 [`ADR-09`](./09-arch-process-ssot-and-ebpf-premount-standby-adr.md) `A-03` 单进程限制；新增 `contract_module_process_bindings` 关联表，原生支持「1 进程承载 N 模块」与「1 公共模块部署于 M 进程」；升级 `I4'` 认领校验、多宿主/放置漂移判定、拓扑边类型与 Stage 2 录制归因 | 如实反映公共模块被同产品内多个子系统/进程复用的客观事实；保留 `CONTRACT_LIB` 禁绑进程的约束 |
| **D4** | **现网发现驱动物理架构** | 将 `discovery.v2_enabled` 默认置为 `true` 并下线 v1 `import-blueprint` 造假模块路径；手工创建 `ArchProcess` 降级为兜底入口；放开 `ArchProcess.GroupID` 可空，物理拓扑默认按所绑模块归属的 `subsystem` 动态聚类展示 | 实现「注册 Agent → 现网发现自动产出 `ArchProcess` / `Process` / `ServicePlacement` / `ProcessDependency`」零手工物理建模 |
| **D5** | **三通道智能推荐绑定引擎** | 综合 `architecture_elements.artifacts`（+ 可选 Agent `/proc/<pid>/maps` 动态库采样）与 `(repo_id, subdirectory)` × `ProtoFile` 溯源，自动计算并推送「进程 ↔ 模块」和「服务 ↔ 模块」绑定建议 | **只推荐、不静默落库**；依据 `owner_id` / `related_developers` 分发至架构收件箱，由负责人一键确认 |
| **D6** | **跨系统软引用防断链与孤儿自愈** | `contract_arch_profiles` 保存 `status (ACTIVE \| DETACHED)` 及最后已知快照 `cached_identifier` / `cached_name` / `cached_parent_id`；通过周期巡检 `ArchElementSyncReconciler` 与请求时惰性校验捕获平台删除/改型/跨产品迁移 | 平台调整架构节点时 `code-contract` 零崩溃，历史录制、调用链与黄金用例可正常回溯，异常节点进入收件箱提示重新绑定 |
| **D7** | **统一产品上下文 API 协议与 RBAC 协同** | 新增 `ProductContextMiddleware` 解析并校验 `X-Product-Id` / `?product_id=`，所有业务接口强制执行跨产品 IDOR 熔断；Webhook 与 CI Gate 自动或显式定域 `product_id`；沿 `architecture_elements` 祖先链实时取用 `owner_id` 协同授权 | 单产品环境可配置自动回退唯一产品；本人负责模块/子系统的绑定与服务认领可由负责人自助完成 |
| **D8** | **控制台 IA 收敛与绑定工作台重塑** | 顶栏新增全局「产品/系统」切换器；`/architecture` 从“逻辑/物理元素录入台”重塑为「逻辑-物理绑定与治理台」；菜单、树组件与拓扑画布全面适配 `module` 直挂 `subsystem` 场景 | 聚焦“看现网、确认推荐绑定、理清依赖、看合规”，大幅削减菜单操作深度与手工录入表单 |

---

## 3. 数据模型重构与全库产品域隔离设计

### 3.1 只读共享模型 `PlatformArchElement` 与防误迁移红线

在 `code-contract/models/` 新增只读共享模型 `PlatformArchElement`（字段严格对齐 `code-bench/models/models.go` 与 `code-archdoc/models/shared.go`）：

```go
// PlatformArchElement 映射 code-bench 维护的平台共享表 architecture_elements（本服务只读不写，严禁入 OwnModels）。
type PlatformArchElement struct {
	ID                uint           `gorm:"primaryKey" json:"id"`
	Identifier        string         `gorm:"not null" json:"identifier"`
	NameCn            string         `gorm:"not null" json:"name_cn"`
	NameEn            string         `gorm:"not null" json:"name_en"`
	Type              string         `gorm:"not null" json:"type"` // "product" | "subsystem" | "group" | "module"
	ParentID          *uint          `json:"parent_id"`
	OwnerID           *uint          `json:"owner_id"`
	RepoID            *uint          `json:"repo_id"`
	Artifacts         string         `gorm:"type:text;default:''" json:"artifacts"`
	FDCode            string         `gorm:"column:fd_code;size:10;default:''" json:"fd_code"`
	Subdirectory      string         `gorm:"default:''" json:"subdirectory"`
	RelatedDevelopers datatypes.JSON `json:"related_developers"`
	Description       string         `gorm:"default:''" json:"description"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

func (PlatformArchElement) TableName() string { return "architecture_elements" }
```

**隔离铁律**：
1. `PlatformArchElement` 仅放入 `SharedModels()` 供 `SetupWithDB` 单测隔离库迁移使用，**严禁放入 `OwnModels()`**；
2. 同步扩展 [`models/architecture_guard_test.go`](../../models/architecture_guard_test.go)，在 `TestArchitectureGuard_TablePrefixAndModelContracts` 中断言 `OwnModels()` 严禁包含 `*PlatformArchElement`；
3. `code-contract` 运行期对 `architecture_elements` **只读不写**，任何增删改均在 `code-bench` 完成。

### 3.2 废弃表清单

因逻辑架构主数据完全归口 `code-bench` 且零存量部署无需保留历史过渡回滚快照，以下 **4 张**历史表彻底下线并移除对应 `OwnModels()` / `BusinessTableNames()` 条目、路由与源码：
- `contract_subsystems`（原 `models.Subsystem`）
- `contract_functional_groups`（原 `models.FunctionalGroup`）
- `contract_modules`（原 `models.Module`）
- `contract_mig_backups`（原 `models.MigBackup`，连同 `internal/server/discovery/migration.go` 及 `POST /api/admin/migrations/csg-placeholder-modules` 一并下线）

### 3.3 新增 3 张契约领域核心表

#### 表 1：`contract_arch_profiles`（平台逻辑元素契约治理扩展表，按需懒创建）

| 列名 | 类型与约束 | 说明 |
| :--- | :--- | :--- |
| `id` | `BIGSERIAL PRIMARY KEY` | 主键 |
| `product_id` | `BIGINT NOT NULL` (`index`) | 所属产品 `architecture_elements.id`（`type='product'`） |
| `arch_element_id` | `BIGINT NOT NULL` (`UNIQUE uk_contract_arch_prof_elem`) | 软引用 `architecture_elements.id`（无 DB 物理外键） |
| `element_type` | `VARCHAR(16) NOT NULL` (`CHECK IN ('subsystem','module')`) | 仅子系统与模块需要契约治理扩展 |
| `layer_level` | `INTEGER NOT NULL DEFAULT 0` (`CHECK 0..99`) | 架构分层等级（`0` 继承子系统 / 豁免，`1..99` 显式分层） |
| `module_kind` | `VARCHAR(16) NOT NULL DEFAULT 'BUSINESS'` (`CHECK IN ('BUSINESS','CONTRACT_LIB')`) | 仅 `element_type='module'` 生效；标识业务模块或纯契约接口库 |
| `status` | `VARCHAR(16) NOT NULL DEFAULT 'ACTIVE'` (`CHECK IN ('ACTIVE','DETACHED')`) | 软引用生命周期状态；`DETACHED` 表示平台侧已删除/改型/跨产品移动 |
| `detached_reason` | `VARCHAR(255) NOT NULL DEFAULT ''` | 断链原因（如 `ELEMENT_DELETED` / `TYPE_CHANGED` / `PRODUCT_MOVED`） |
| `cached_identifier` | `VARCHAR(128) NOT NULL DEFAULT ''` | 最后一次同步的节点编码快照，用于历史与断链展示 |
| `cached_name` | `VARCHAR(128) NOT NULL DEFAULT ''` | 最后一次同步的中文名称快照 |
| `cached_parent_id` | `BIGINT` | 最后一次同步的父节点 ID 快照 |
| `created_by` / `updated_by` | `BIGINT NOT NULL DEFAULT 0` | 操作人 |
| `created_at` / `updated_at` | `TIMESTAMPTZ` | 时间戳 |

> **懒创建策略**：未配置过非默认 `layer_level` / `module_kind` 且未发生绑定的平台子系统或模块，无需提前在 `contract_arch_profiles` 占位落行；读取时缺省视为 `layer_level = 0, module_kind = 'BUSINESS', status = 'ACTIVE'`。当发生绑定、服务认领、设置分层或标为 `CONTRACT_LIB` 时，幂等 Upsert 写入扩展行及快照字段以保障断链可追溯。

#### 表 2：`contract_module_process_bindings`（逻辑模块 ↔ 标准物理进程 N:M 绑定表）

| 列名 | 类型与约束 | 说明 |
| :--- | :--- | :--- |
| `id` | `BIGSERIAL PRIMARY KEY` | 主键 |
| `product_id` | `BIGINT NOT NULL` (`index`) | 所属产品 ID（冗余隔离索引，创建/更新强制校验与 `ArchProcess.ProductID` 一致） |
| `module_element_id` | `BIGINT NOT NULL` (`UNIQUE uk_contract_mod_proc_bind` #1, `index`) | 软引用 `architecture_elements.id`（`type='module'`） |
| `arch_process_id` | `BIGINT NOT NULL` (`UNIQUE uk_contract_mod_proc_bind` #2, `FK -> contract_arch_processes(id) ON DELETE CASCADE`) | 关联标准架构物理进程 |
| `binding_source` | `VARCHAR(24) NOT NULL DEFAULT 'MANUAL'` (`CHECK IN ('MANUAL','ARTIFACT_MATCH','SO_MAP_MATCH','PROTO_INFERRED','CLAIM_AUTO')`) | 绑定来源（手工 / 构建产物匹配 / `.so` 映射 / Proto 溯源 / 认领自动补建） |
| `confidence` | `VARCHAR(16) NOT NULL DEFAULT 'HIGH'` (`CHECK IN ('HIGH','MEDIUM','LOW')`) | 推荐/确认时的置信度记录 |
| `artifact_hint` | `VARCHAR(255) NOT NULL DEFAULT ''` | 命中的构建产物名或 `.so` 证据摘要 |
| `created_by` | `BIGINT NOT NULL DEFAULT 0` | 确认绑定操作人 |
| `created_at` / `updated_at` | `TIMESTAMPTZ` | 时间戳 |

#### 表 3：`contract_product_ci_tokens`（分产品 CI/CD 机器门禁凭据表）

> 原先将唯一 `ci_gate_token_sha256` 存放在全局 `contract_settings` 中，多产品场景下会导致产品 A 的流水线凭据越权触发或查询产品 B 门禁。本表实现「1 产品 1 专属 CI Token」强隔离。

| 列名 | 类型与约束 | 说明 |
| :--- | :--- | :--- |
| `id` | `BIGSERIAL PRIMARY KEY` | 主键 |
| `product_id` | `BIGINT NOT NULL` (`UNIQUE uk_contract_prod_ci_tok_prod`) | 归属产品 `architecture_elements.id`（`type='product'`） |
| `token_sha256` | `VARCHAR(64) NOT NULL` (`UNIQUE uk_contract_prod_ci_tok_hash`) | SHA-256 摘要（常量时间比对，严禁明文落盘） |
| `token_hint` | `VARCHAR(32) NOT NULL DEFAULT ''` | 脱敏尾部提示（如 `cigt_****9f1a`） |
| `rotated_by` | `BIGINT NOT NULL DEFAULT 0` | 轮换操作人 |
| `rotated_at` | `TIMESTAMPTZ` | 最近轮换时间 |
| `created_at` / `updated_at` | `TIMESTAMPTZ` | 时间戳 |

### 3.4 既有核心表字段演进与唯一索引改造清单

所有跨表外键从旧 `contract_modules(id)` / `contract_subsystems(id)` 迁移为对 `architecture_elements(id)` 的软引用列（统一命名 `*_element_id`，移除指向旧表的物理外键），并全面升级全局唯一索引为产品域内唯一：

| 表名 | 新增/改造字段 | 唯一索引与约束升级 |
| :--- | :--- | :--- |
| **`contract_agents`** | 新增 `product_id NOT NULL` | `uk_contract_agents_name` 升级为 `(product_id, name)`；`uk_contract_agents_endpoint` 保持全局唯一（单宿主机 Agent 实例不可跨产品重复注册） |
| **`contract_arch_process_groups`** | 新增 `product_id NOT NULL` | `uk_contract_arch_pgrp_code` ➔ `(product_id, code)`；`uk_contract_arch_pgrp_name` ➔ `(product_id, name)` |
| **`contract_arch_processes`** | 新增 `product_id NOT NULL`；**`group_id` 改为可空 (`*uint64`)** | `uk_contract_arch_proc_code` ➔ `(product_id, code)`；指纹索引 `idx_contract_arch_proc_fp` ➔ `(product_id, fingerprint_version, identity_fingerprint)` |
| **`contract_module_services`** | 新增 `product_id NOT NULL`；`module_id` 演进为 `module_element_id *uint`（软引用，无物理外键） | `uk_contract_mod_svc_name_excl` ➔ `(product_id, service_name) WHERE contract_id IS NULL OR is_custom_service_name = true`；`uk_contract_mod_svc_contract_mod` ➔ `(contract_id, module_element_id) WHERE contract_id IS NOT NULL`；`idx_contract_mod_svc_unclaimed` ➔ `(product_id, service_name) WHERE module_element_id IS NULL` |
| **`contract_service_contracts`** | 新增 `product_id NOT NULL`；`definer_module_id` 演进为 `definer_element_id uint` | `uk_contract_svc_contract_name` ➔ `(product_id, service_name)` |
| **`contract_module_dependencies`** | 新增 `product_id NOT NULL`；`consumer_module_id` ➔ `consumer_element_id uint`，`provider_module_id` ➔ `provider_element_id *uint` | `uk_contract_dep_tuple` ➔ `(consumer_element_id, service_id)`；`uk_contract_dep_consumer_contract` ➔ `(consumer_element_id, contract_id) WHERE contract_id IS NOT NULL`；保留 `chk_contract_dep_target_xor` 三选一约束 |
| **`contract_dependency_decisions`** | 新增 `product_id NOT NULL`；`consumer_module_id` ➔ `consumer_element_id uint` | `uk_contract_ddec_mod_svc` ➔ `(consumer_element_id, service_id)` |
| **`contract_topology_layouts`** | 新增 `product_id NOT NULL` | `uk_contract_topo_layout_shared` ➔ `(product_id, view) WHERE scope = 'SHARED'`；`uk_contract_topo_layout_private_name` ➔ `(product_id, owner_id, view, name) WHERE scope = 'PRIVATE'`；`uk_contract_topo_layout_private_default` ➔ `(product_id, owner_id, view, focus_scope) WHERE scope = 'PRIVATE' AND is_default` |
| **`contract_git_repos`** | 新增 `product_id *uint`（由 `repositories.subsystem_id -> parent_id` 自动派生）、`subsystem_element_id *uint`；移除 `SubsystemSlug` 对 `service_group` 的主归属依赖 | `uk_contract_git_repo_plat` (`platform_repo_id`) 保持唯一；`uk_contract_git_repo_name` ➔ `(COALESCE(product_id, 0), name)`；未绑 `subsystem_id` 的仓库 `product_id IS NULL` 归入 `UNASSIGNED` 隔离池，不参与任何产品编译发布 |
| **`contract_git_proto_bundles`** | 新增 `product_id NOT NULL` | `uk_contract_git_bundle_target` ➔ `(product_id, target_schema_name)` |
| **`contract_proto_schemas`** | 新增 `product_id NOT NULL` | `uk_contract_proto_name_ver` ➔ `(product_id, name, version)`；`uk_contract_proto_active_name` ➔ `(product_id, name) WHERE is_active = true` |
| **`contract_proto_operations`** | 新增 `product_id NOT NULL` | `uk_contract_active_proto_op` ➔ `(product_id, service_name, operation) WHERE is_active = true` |
| **`contract_proto_import_owners`** | 新增 `product_id NOT NULL` | `uk_contract_import_owner_path` ➔ `(product_id, logical_path)` |
| **`contract_golden_suites`** | 新增 `product_id NOT NULL` | `uk_contract_golden_suite_code` ➔ `(product_id, code)` |
| **`contract_rpc_records`**（分区表） | 新增 `product_id NOT NULL`；`subsystem_id` / `src_module_id` / `dst_module_id` / `src_candidate_module_ids` 改存对应 `architecture_elements.id`（软引用） | 保留日分区键 `(created_at)`，分产品归因索引 `idx_contract_rr_product_session` |
| **`contract_recording_sessions`、`contract_replay_tasks`、`contract_ci_gate_runs`、`contract_mr_check_runs`、`contract_breaking_change_events`、`contract_check_reports`、`contract_notifications`、`contract_attribution_jobs`、`contract_proto_governance_configs`、`contract_proto_sync_jobs`、`contract_proto_pool_reconcile_runs`、`contract_proto_publish_runs`、`contract_proto_pipeline_runs`** | 全部新增 `product_id NOT NULL`（及 `index:idx_*_product`） | 任务流水单号（`session_no` / `task_no`）可保持全局唯一，查询与权限边界强制附加 `WHERE product_id = ?` |

### 3.5 全库表结构产品域分类全景矩阵

为确保 `models/db.go`（44 个自有模型 + 1 个分区表 = 45 张既有物理表）零遗漏改造，按改造策略归为 5 类（删除 4 张、新增 3 张，改造后合计 44 张自有业务与配置表）：

| 分类 | 数量 | 涉及物理表清单 | 说明 |
| :--- | :---: | :--- | :--- |
| **A. 彻底删除** | 4 | `contract_subsystems`、`contract_functional_groups`、`contract_modules`、`contract_mig_backups` | 由共享只读表 `architecture_elements` 取代逻辑三表；零存量环境下移除历史迁徙备份表 |
| **B. 新增表** | 3 | `contract_arch_profiles`、`contract_module_process_bindings`、`contract_product_ci_tokens` | 契约领域扩展、N:M 物理绑定与分产品 CI 机器门禁凭据 |
| **C. 显式增加 `product_id`** | 28 | `contract_agents`、`contract_arch_process_groups`、`contract_arch_processes`、`contract_service_contracts`、`contract_module_services`、`contract_module_dependencies`、`contract_dependency_decisions`、`contract_topology_layouts`、`contract_git_repos`（`*uint`）、`contract_git_proto_bundles`、`contract_proto_import_owners`、`contract_proto_sync_jobs`、`contract_proto_governance_configs`、`contract_proto_pool_reconcile_runs`、`contract_proto_publish_runs`、`contract_proto_pipeline_runs`、`contract_proto_schemas`、`contract_proto_operations`、`contract_breaking_change_events`、`contract_recording_sessions`、`contract_rpc_records`、`contract_replay_tasks`、`contract_golden_suites`、`contract_ci_gate_runs`、`contract_check_reports`、`contract_mr_check_runs`、`contract_notifications`、`contract_attribution_jobs` | 作为产品一级隔离边界直接承担查询与唯一约束 |
| **D. 外键隐式继承产品域** | 10 | `contract_processes`（via `agent_id`）、`contract_discovery_snapshots`（via `agent_id`）、`contract_service_placements`（via `agent_id`/`module_service_id`）、`contract_process_dependencies`（via `agent_id`）、`contract_proto_files`（via `git_repo_id`/`bundle_id`）、`contract_proto_file_versions`（via `proto_file_id`）、`contract_proto_doc_symbols`（via `schema_id`）、`contract_golden_suite_items`（via `suite_id`）、`contract_replay_items`（via `task_id`）、`contract_check_violations`（via `report_id`） | 严格受所属父表 `product_id` 约束，跨表校验防止跨产品关联 |
| **E. 平台全局共享配置** | 3 | `contract_settings`、`contract_check_rules`、`contract_vocabulary_terms` | 系统级默认治理参数、检查规则与基础标准词库，保持平台共享 |

> **后续新增业务表准入约定**：自本 ADR 落地起，所有后续特性新增业务表（含 [`ADR-35`](./35-proto-source-remediation-and-plan-apply-governance-adr.md) 预留的 `contract_remediation_*` 等表）均须直接按上述 **C 类**（显式 `product_id NOT NULL`）或 **D 类**（经父表外键隐式继承 `product_id`）归类并纳入 `models/architecture_guard_test.go` 与 `BusinessTableNames()`，严禁再引入无产品域隔离的新业务表。

### 3.6 磁盘目录、内存缓存、实时推送与并发锁的产品域隔离

1. **聚合 Proto 目录树按产品隔离**：[`StorageSection.GetProtosDir()`](../../config/config.go) 下的只读聚合产物调整为：
   ```text
   data/protos/
   └── products/
       └── <product_id>/
           ├── raw/<subsystem_slug>/<repo_slug>/...
           ├── clean/<subsystem_slug>/<repo_slug>/...
           └── workspace/<subsystem_slug>/<repo_slug>/...
   ```
   - 宿主机共享 Git 裸仓缓存 `data/codes/` 仍按仓库唯一存储复用（不因产品重复克隆），仅在 Stage A 导出及后续 Stage B/C/D 编译发布时隔离进入对应 `<product_id>` 子目录。
2. **动态解码池按产品隔离**：`internal/server/decoder/registry.go` 中的 `DecoderRegistry` 从单一全局描述池重构为 `map[uint]*ProductDecoderPool`（按 `product_id` 索引），仅加载 `WHERE product_id = ? AND is_active = true` 的描述集；不同产品下同名同包名但字段结构不同的 Proto 服务不再互相污染或阻塞激活。
3. **活体文档内存缓存隔离 (`internal/server/protodoc/cache.go`)**：
   - `docTreeCacheKey` 增加 `productID uint`；`activeFilesCache`、`emptySymCache` 与 `BuildDocTree` 查询均强制绑定 `product_id`；
   - 描述集激活/发布触发的缓存失效仅清理目标 `product_id` 对应切片，避免产品 B 发版导致产品 A 活体文档 ETag 抖动或串树。
4. **SSE 实时推送分产品定域 (`internal/server/hub/sse_broker.go`)**：
   - `UserSSEEvent` 新增 `ProductID uint`；客户端连接 `/api/events` 时通过 Query/上下文绑定 `sseClient.productID`（前端切换产品时重连 SSE）；
   - `Dispatch` 除现有的 `RecipientUserIDs` 白名单过滤外，额外校验 `evt.ProductID == 0 || cli.productID == evt.ProductID`，防止产品 B 的同步进度/录制完成/门禁通知事件触发产品 A 界面误刷新。
5. **AST 重复结构体检测分产品隔离 (`internal/server/linter/duplicate_ast.go`)**：
   - `DetectDuplicateMessages` 与 MR 门禁静态检查必须限定在同一 `product_id` 活跃 Proto 池内扫描与建桶比对，禁止不同产品之间相互报出「AST 重复结构体」。
6. **Proto 流水线锁与去抖队列分片 (`internal/server/gitclient/pipeline_lock.go` & `pipeline_debouncer.go`)**：
   - 将原全系统全局互斥锁与去抖器升级为按 `product_id` 维度分片的 `map[uint]*sync.Mutex` 与分产品去抖队列，确保产品 A 执行全量四阶段编译时不会阻塞产品 B 的 MR 增量合入同步。

---

## 4. N:M 绑定模型与核心不变量 / 算法升级详解

### 4.1 实体关系与作用域全景

```mermaid
erDiagram
    PLATFORM_ARCH_ELEMENT["architecture_elements (只读 SSOT)"] {
        uint id PK
        string type "product | subsystem | group | module"
        uint parent_id
        uint owner_id
        uint repo_id
        string subdirectory
        string artifacts
    }
    CONTRACT_ARCH_PROFILE["contract_arch_profiles"] {
        uint64 id PK
        uint product_id
        uint arch_element_id UK
        int layer_level "0..99"
        string module_kind "BUSINESS | CONTRACT_LIB"
        string status "ACTIVE | DETACHED"
    }
    CONTRACT_MODULE_PROCESS_BINDING["contract_module_process_bindings (N:M)"] {
        uint64 id PK
        uint product_id
        uint module_element_id
        uint64 arch_process_id FK
        string binding_source
    }
    ARCH_PROCESS["contract_arch_processes"] {
        uint64 id PK
        uint product_id
        uint64 group_id "可空"
        string code
        string lifecycle "PROVISIONAL | CONFIRMED"
    }
    PROCESS["contract_processes (按 Agent 实例)"] {
        uint64 id PK
        uint64 agent_id FK
        uint64 arch_process_id FK
    }
    SERVICE_PLACEMENT["contract_service_placements"] {
        uint64 id PK
        uint64 module_service_id FK
        uint64 process_id FK
        uint64 arch_process_id FK
        string status "ACTIVE | STALE | RETIRED"
    }
    MODULE_SERVICE["contract_module_services"] {
        uint64 id PK
        uint product_id
        uint module_element_id "可空(未认领)"
        uint64 contract_id FK
        string service_name
    }

    PLATFORM_ARCH_ELEMENT ||--o| CONTRACT_ARCH_PROFILE : "扩展治理属性"
    PLATFORM_ARCH_ELEMENT ||--o{ CONTRACT_MODULE_PROCESS_BINDING : "module 端 (M)"
    ARCH_PROCESS ||--o{ CONTRACT_MODULE_PROCESS_BINDING : "process 端 (N)"
    ARCH_PROCESS ||--o{ PROCESS : "跨环境实例"
    PROCESS ||--o{ SERVICE_PLACEMENT : "运行期发布"
    MODULE_SERVICE ||--o{ SERVICE_PLACEMENT : "物理放置"
    PLATFORM_ARCH_ELEMENT |o--o{ MODULE_SERVICE : "认领归属"
```

### 4.2 公共模块复用边界（同产品跨子系统 vs 跨产品）

- **同产品内跨子系统/跨进程复用（核心支持场景）**：公共模块 `M`（如产品内公共基础通信/鉴权/日志模块）归属子系统 `S_common`，同时被业务子系统 `S_A` 的进程 `P1` 与业务子系统 `S_B` 的进程 `P2` 打包运行。通过 `contract_module_process_bindings` 建立 `(M, P1)` 与 `(M, P2)` 两条绑定，直接表达 1 个逻辑模块多进程承载的现实。
- **跨产品边界（严格隔离）**：遵循 `code-bench ADR-01`（每个 `module` 节点在树上严格归属单一 `product`）及本 ADR 的全产品强隔离原则，不同产品拥有各自的逻辑树与契约实例，彼此完全隔离、不跨产品共享绑定或引用。

### 4.3 核心不变量与裁决算法升级对照

| 规则 / 算法 | 原有约束 (`ADR-09` / `ADR-16` / `ADR-24`) | ADR-36 升级后规则 |
| :--- | :--- | :--- |
| **`A-03'` 进程-模块绑定** | 单模块至多绑定 1 个标准进程 (`Module.ArchProcessID`) | 放开为 **N:M** (`contract_module_process_bindings`)；强校验：① `module` 与 `ArchProcess` 必须同属一个 `product_id`；② `module_kind = 'CONTRACT_LIB'` 禁止绑定任何进程 |
| **`ADR-16` 多实现互斥** | 同 `ServiceContract` 的实现所属 `Module.ArchProcessID` 必须两两不同 | 升级为检查同 `ServiceContract` 下各实现模块通过 `contract_module_process_bindings`（及活跃 `ServicePlacement`）映射出的进程集合：若两实现未自定义运行期短名且可能落在同一 `ArchProcess`，则阻断并要求配置差异化 `ServiceName`（或遵循 [`ADR-34`](./34-runtime-service-instance-naming-convention-adr.md) `<ShortServiceName>-<InstanceName>`） |
| **`I4'` 服务认领一致性 (`ClaimServices`)** | 要求服务在 `SHARED + CONFIRMED` 环境的唯一活跃进程等于 `Module.ArchProcessID` | 令 $B(M)$ 为模块 $M$ 已绑定 `ArchProcessID` 集合，$P_{\text{act}}(S)$ 为服务 $S$ 在 `SHARED + CONFIRMED` 环境的 `ACTIVE` 放置 `ArchProcessID` 集合：<br>1. 若 $P_{\text{act}}(S) = \emptyset$ 或 $P_{\text{act}}(S) \subseteq B(M)$，直接通过；<br>2. 若存在未绑定的宿主差集 $\Delta = P_{\text{act}}(S) \setminus B(M) \neq \emptyset$：<br>　- 传参 `auto_bind_process = true`（认领界面默认勾选「同时将模块绑定到当前宿主进程」）：同一数据库事务内自动为 $\Delta$ 写入 `binding_source = 'CLAIM_AUTO'` 绑定，再完成认领；<br>　- 传参 `auto_bind_process = false`（严格门禁）：返回 `422 CLAIM_PLACEMENT_MISMATCH` 并列出差集 $\Delta$ |
| **多宿主 (`MULTI_HOST`) 与放置漂移 (`PLACEMENT_DRIFT`)** | 已认领服务只要有多个 `ArchProcessID` 或与单值 `ArchProcessID` 不一致即告警 | 1. **已认领服务**：若 $P_{\text{act}}(S) \subseteq B(M)$（即便 $|P_{\text{act}}(S)| > 1$，代表公共模块在多进程合法部署），**不触发漂移告警**；仅当 $P_{\text{act}}(S) \setminus B(M) \neq \emptyset$ 时标为 `PLACEMENT_DRIFT`；<br>2. **未认领多宿主 (`|P_act(S)| > 1`)**：在架构收件箱支持三种裁决：① **归属单一多进程公共模块 $M$**（若允许自动绑定，一键将 $P_{\text{act}}(S)$ 全部绑定至 $M$）；② **同一模块冗余部署**；③ **拆分为 `MULTI_IMPL` 多实现契约**（交由不同模块实现） |
| **逻辑拓扑边进程内外判定 (`BuildTopologyGraph`)** | 单值 `consumer.ArchProcessID == provider.ArchProcessID` | 令 $B(C)$ 为消费方模块绑定进程集，$B(P)$ 为提供方模块绑定进程集：<br>- $B(C) = \emptyset$ 或 $B(P) = \emptyset$ ➔ **`UNDEPLOYED`**；<br>- $B(C) \cap B(P) = \emptyset$ ➔ **`CROSS_PROCESS`**；<br>- $B(C) = B(P)$（同宿完全重合）➔ **`INTRA_PROCESS`**；<br>- $B(C) \cap B(P) \neq \emptyset$ 且 $B(C) \neq B(P)$ ➔ **`HYBRID_PROCESS`**（局部同进程、局部跨进程，边元数据附带 `shared_process_ids`） |
| **分层合规校验 (`LayerGuard`)** | 查询 `contract_modules` + `contract_subsystems` | 沿 `architecture_elements` 树将 `module` 向上回溯至所属 `subsystem`（兼容中间跳过 `group`），结合 `contract_arch_profiles` 计算 `EffectiveLayerLevel(subLayer, modLayer)`，在当前 `product_id` 内校验正向依赖与防环 |
| **录制 Stage 2 逻辑归因** | 依据 `ArchProcess.Modules` 填充 `ModuleIDs` | 1. 录制会话快照 `ProcessSnapshotItem.ModuleIDs` / `EndpointSnapshotItem.ModuleIDs` 改由 `contract_module_process_bindings` 填充；<br>2. 被调方归因 `DstModuleElementID` 优先按 `(product_id, service_name)` 精确命中 `ModuleService.ModuleElementID`；遇 `MULTI_IMPL` 时结合 `DstArchProcessID` 与该模块的绑定进程求交集消歧；<br>3. 主调方归因 `SrcModuleElementID` 从主调进程绑定模块集 $M_{\text{src}}$ 查找：$|M_{\text{src}}| = 1$ 直接归因；$|M_{\text{src}}| > 1$ 时结合 `ModuleDependency` 中实际声明消费了目标服务/契约的模块收口，仍多候选时写入 `SrcAttributionMode = 'AMBIGUOUS_MULTI_MODULE'` 与 `SrcCandidateModuleIDs` |
| **调用链水合 (`callgraph/hydrate.go`)** | 查 `contract_modules` 补全 `ModuleNames` | `HydrationCache.LoadFromDB` 改为批量查询 `PlatformArchElement`（`NameCn` 优先，空则回退 `NameEn` / `Identifier`）；若平台节点已删除或 `DETACHED`，回退读取 `contract_arch_profiles.cached_name` 并追加 `(已移除)` 标记，保证历史调用链树与泳道图完整展示 |

---

## 5. 现网发现驱动物理架构与三通道智能推荐绑定引擎

### 5.1 物理架构全自动沉淀与弱化手工进程组

1. **Discovery v2 默认转正与旧路径退场**：
   - 将 `discovery.v2_enabled` 默认值由 `false` 提升为 `true`；
   - 彻底移除旧 v1 `import-blueprint` 创建 `CSG_DISCOVERED` 与 `MOD_<procName>` 占位假模块的逻辑，新物理资产统一通过现网发现 `Enroll` 写入 `ArchProcess`（`CONFIRMED`/`PROVISIONAL`）、`Process`（`DISARMED`）、`ServicePlacement`、`ProcessDependency` 与未认领 `ModuleService`。
2. **手工进程建模降级为兜底**：`/architecture` 不再将「手工建进程组 / 建标准进程」作为主操作入口；保留 `/arch/processes` 作为极端离线预建模或手工调整端口/启动匹配特征的辅助管理台。
3. **弱化 `ArchProcessGroup` 前置约束**：
   - `ArchProcess.GroupID` 改为可空（`*uint64`），不再强迫发现纳管把进程统一塞进 `PGRP_CSG_AUTO` 再人工迁移；
   - **物理拓扑动态聚类规则**：在 `/topology?view=PHYSICAL` 中，默认按「进程所绑定模块所属的逻辑 `subsystem`」自动折叠成子系统聚类容器展示；同时承载多个子系统模块的进程归入「跨子系统共享进程」聚类并展示多子系统徽章，尚未绑定任何逻辑模块的进程归入「待绑定现网进程」聚类；仅当管理员显式配置了 `ArchProcessGroup` 且切换至「按进程组视图」时才按进程组展示。

### 5.2 三通道智能推荐绑定引擎（自动推导 + 一键确认）

利用 `code-bench` 与 `code-contract` 同库汇合的优势，系统定时或在 `Enroll` / `ProtoSync` 完成后运行 `BindingRecommendationService`，从三条正交线索交叉推导并计算置信度：

```mermaid
flowchart LR
    subgraph SRC["四源输入事实"]
        ART["code-bench 逻辑模块<br/>artifacts + repo_id + subdirectory"]
        PROC["L1 物理进程<br/>ArchProcess.Code + ObservedExePath<br/>(+ 可选 /proc/&lt;pid&gt;/maps .so)"]
        SVC["L1 现网服务<br/>ModuleService (64B 名)<br/>+ ServicePlacement"]
        PF["Proto 流水线<br/>ProtoSchema/Operation<br/>+ ProtoFile(platform_repo_id, file_path)"]
    end

    subgraph ENGINE["三通道推荐引擎 (BindingRecommendationService)"]
        C1["通道 1: ARTIFACT_MATCH<br/>构建产物可执行名 ↔ 进程名/ExePath"]
        C2["通道 2: SO_MAP_MATCH (增强)<br/>运行期加载 .so ↔ artifacts"]
        C3["通道 3: PROTO_INFERRED<br/>64B服务 → .pb → ProtoFile → 仓+子目录 → 模块"]
    end

    subgraph OUT["收件箱按负责人推送 (不自动落库)"]
        REC1["「进程 ↔ 模块」绑定建议"]
        REC2["「服务 ↔ 模块」认领建议"]
        OWNER["按 owner_id / related_developers<br/>分发给负责人一键批量确认"]
    end

    ART --> C1
    PROC --> C1
    ART --> C2
    PROC --> C2
    SVC --> C3
    PF --> C3
    ART --> C3

    C1 --> REC1
    C2 --> REC1
    C3 --> REC2
    C3 -.->|"反向补充宿主进程"| REC1
    REC1 --> OWNER
    REC2 --> OWNER
```

三通道匹配规则与置信度分级如下：

| 通道 | `binding_source` | 匹配算法与证据提取 | 置信度分级规则 |
| :--- | :--- | :--- | :--- |
| **通道 1：构建产物名称匹配** | `ARTIFACT_MATCH` | 解析 `architecture_elements.artifacts`（按 `;` 拆分，剥离 `:SCH,LCH,MCH,DHH` 架构后缀与 `.exe`/前缀差异），归一化比对 `Process.ObservedExePath` basename 及 `ArchProcess.Code` | **HIGH**：产物名全等命中且对应单模块；<br>**MEDIUM**：前缀/模糊匹配或同名产物命中多个候选模块 |
| **通道 2：运行期动态库实证（可选增强）** | `SO_MAP_MATCH` | Agent 在 L0 发现探测时轻量读取 `/proc/<pid>/maps`（过滤 `/lib`、`/usr/lib`、C++ 标准库等系统白名单），提取进程加载的业务 `.so` 文件名列表，回传控制面与 `artifacts` 中的 `lib*.so` / 模块产物匹配 | **HIGH**：精确命中 `.so` 产物名，直接自动揭示「1 宿主进程加载 N 个逻辑模块」清单 |
| **通道 3：代码仓与 Proto 路径溯源** | `PROTO_INFERRED` | 现网发现服务 ➔ 四级契约撮合（[`ADR-34`](./34-runtime-service-instance-naming-convention-adr.md)）命中 `.pb` `ProtoService` ➔ 反查所属 `ProtoFile(platform_repo_id, file_path)` ➔ 匹配 `architecture_elements(repo_id, subdirectory)` 最长目录前缀 | **HIGH**：`EXACT`/`SHORT_NAME_EXACT` 撮合且唯一命中单个 `(repo_id, subdirectory)` 模块；同时推荐服务认领与对应宿主进程绑定；<br>**MEDIUM**：同仓多模块共享根目录或模糊撮合 |

**防误绑红线**：
- 推荐结果仅作为候选视图实时计算或缓存展示，**严禁未经人工确认静默写入 `contract_module_process_bindings` 或更新 `ModuleService.ModuleElementID`**；
- 收件箱默认聚合展示「**与我相关的待确认绑定**」（命中当前用户在 `code-bench` 中担任 `owner_id`、上级子系统/产品负责人或在 `related_developers` 中的模块），支持一键「确认绑定」或「忽略本条建议」。

---

## 6. 跨系统软引用防断链、产品上下文 API 契约与 RBAC 协同

### 6.1 软引用防断链与周期对账 (`ArchElementSyncReconciler`)

由于不建立跨系统 DB 物理外键，`code-bench` 管理员随时可能删除、合并、修改编码、变更类型（例如 `module` 改为 `group`）或跨产品移动某个节点。本 ADR 确立双层防断链策略：
1. **快照兜底展示**：所有曾参与绑定或契约治理的 `subsystem` / `module` 均在 `contract_arch_profiles` 保存 `cached_identifier`、`cached_name`、`cached_parent_id`。当实时 JOIN `architecture_elements` 返回空或类型不匹配时，前端/拓扑/调用链分析自动回退展示缓存快照并标注「`平台节点已失效 (DETACHED)`」标签，**绝不出现空指针异常或历史页面打不开**。
2. **`ArchElementSyncReconciler` 周期巡检 + 请求时惰性核验**：
   - 周期对比 `contract_arch_profiles` / `contract_module_process_bindings` 与 `architecture_elements`：
     - 节点存在且仍在同 `product_id`、类型未变：同步刷新 `cached_identifier` / `cached_name` / `cached_parent_id`；若曾为 `DETACHED` 则自愈恢复为 `ACTIVE`；
     - 节点在 `architecture_elements` 中已不存在：将 `profile.status` 置为 `DETACHED`（`detached_reason = 'ELEMENT_DELETED'`），冻结或挂起对应待确认建议并推送管理员/原负责人收件箱；
     - 节点类型变更或被移动至其他 `product_id`：标记 `DETACHED`（`TYPE_CHANGED` / `PRODUCT_MOVED`），阻断继续向该节点发起新绑定或新认领，引导用户执行「迁移重绑至新模块」。

### 6.2 统一产品上下文协议与防 IDOR 守卫

1. **统一上下文中间件 (`ProductContextMiddleware`)**：
   - 除免密接口、全局用户/配置接口（`/api/me`、`/api/admin/settings`、`/api/arch/products`、Agent 上报心跳/注册接口及外部 Webhook）外，所有产品域业务 API 均经由 `ProductContextMiddleware` 解析 `product_id`：
     - 优先级：**HTTP Header `X-Product-Id` > URL Query `?product_id=`**；
     - 校验 `product_id` 必须在 `architecture_elements` 中存在且 `type = 'product'`；
     - **单产品部署兜底开关**：若配置项 `arch.auto_select_single_product = true`（默认 `true`），且库中恰好仅有 1 个 `product` 节点而调用方未显式传参时，自动兜底选中该唯一产品；若存在多个产品且未传参，统一返回 `400 Bad Request`（错误码 `PRODUCT_CONTEXT_REQUIRED`）。
2. **跨产品 IDOR 强熔断与跨实体同产品一致性不变量**：
   - 所有按主键或编号读取/修改单个资源的接口（`Agent` / `Process` / `ArchProcess` / `ModuleService` / `ServiceContract` / `ProtoSchema` / `RecordingSession` / `GoldenSuite` / `ReplayTask` / `CIGateRun`），**必须追加 `WHERE product_id = ctx.ProductID` 校验**，跨产品越权访问一律返回 `404` 或 `403`；
   - **跨实体同产品强校验矩阵**（写入/更新时强制拦截跨产品关联）：
     1. `Agent.FallbackAgentID` 必须指向同 `product_id` 且 `scope = 'SHARED'` 的 Agent；
     2. `RecordingSession` 协同录制的全部 `TargetProcessIDs` / `LeasedAgentIDs` 必须同属同一 `product_id`；
     3. `ReplayTask` 的 `ArchProcessID`、`SessionID`、`GoldenSuiteID`、`SourceProcessID`、`TargetProcessID` 必须同属同一 `product_id`；
     4. `GoldenSuite` 的 `ArchProcessID` 与来源 `RecordingSession` 必须同属同一 `product_id`；
     5. `ModuleDependency` / `DependencyDecision` 的消费方、目标服务/契约与提供方必须同属同一 `product_id`；
     6. `Notification` 必须携带 `product_id`，前端通知铃铛展示所属产品标签并在点击跳转深链时同步切换目标 `product_id`。
3. **非前端入口定域、分产品 CI Token 与噪音规则隔离**：
   - **Git Push / MR Webhook**：通过 `platform_repo_id -> repositories.subsystem_id -> architecture_elements(parent_id=product_id)` 自动定域所属产品；未绑 `subsystem_id` 的仓库记录日志并跳过契约流水线；
   - **CI Gate Token (`handlers/ci_auth.go`)**：`CIOrAdminGuard` 校验 `X-Contract-CI-Token` 时查询 `contract_product_ci_tokens`（保持常量时间比对与滑动窗口限流），认证通过后直接由 Token 记录派生可信 `product_id` 注入上下文（不信任调用方伪造的 `X-Product-Id`）；该「1 产品 1 专属机器 Token → 服务端派生可信 `product_id`」模式确立为本系统面向外部自动化调用的标准隔离范式，供后续特性（如 [`ADR-35`](./35-proto-source-remediation-and-plan-apply-governance-adr.md) `remediation_executor`）直接复用；
   - **噪音服务规则 (`internal/server/noise/rules.go`)**：`LoadEffectiveNoiseConfig(ctx, db, productID)` 必须按 `product_id` 过滤 `contract_module_services.is_noise_service = true`，防止产品 A 标记的噪音服务误丢弃产品 B 同名业务服务的录制 RPC 记录；全局通配规则按「平台基线 + 分产品覆写（`product.<id>.noise_service_rules`）」生效；
   - **Agent 管控与注册**：Agent 注册或下载安装命令生成时强制关联选定产品的 `product_id`（Agent 心跳/上报按自身已绑 `agent.product_id` 归档，不依赖 HTTP Header）。

### 6.3 核心 API 路由重构清单

| 变更动作 | 路由 | 说明 |
| :--- | :--- | :--- |
| **下线废止** | `POST/PUT/DELETE /api/arch/subsystems*`<br>`POST/PUT/DELETE /api/arch/functional-groups*`<br>`POST/PUT/DELETE /api/arch/modules`（含原 `PUT`/`DELETE` 主数据接口）<br>`POST /api/arch/modules/:id/process-binding`（旧单值接口）<br>`POST /api/agents/:id/csg-discovery/import-blueprint`<br>`POST /api/admin/migrations/csg-placeholder-modules` | 彻底移除逻辑架构主数据写入口、旧单进程绑定、v1 造假模块导入及历史过渡迁移入口 |
| **新增接口** | `GET /api/arch/products` | 返回 `code-bench` 所有 `product` 节点列表及各产品关联统计摘要（供顶栏选择器使用） |
| **新增接口** | `GET /api/arch/elements/tree` | 按当前 `product_id` 实时组装 `code-bench` 四级树，叠加 `contract_arch_profiles`（`layer_level`/`module_kind`/`status`）、已绑进程数、已认领服务数与待确认推荐数 |
| **新增接口** | `PUT /api/arch/profiles/:elementId` | 维护子系统/模块的契约领域扩展属性（`layer_level`、`module_kind`） |
| **新增接口** | `GET /api/arch/bindings`<br>`POST /api/arch/bindings`<br>`POST /api/arch/bindings/batch`<br>`DELETE /api/arch/bindings/:id` | 管理「逻辑模块 ↔ 标准物理进程」N:M 绑定关系（支持单条与一键批量确认） |
| **新增接口** | `GET /api/arch/binding-recommendations`<br>`POST /api/arch/binding-recommendations/confirm`<br>`POST /api/arch/binding-recommendations/ignore` | 获取三通道智能推荐绑定清单（支持按 `only_mine=true` 过滤本人负责模块），支持一键批量确认或忽略 |
| **改造接口** | `GET /api/arch/inbox`、`POST /api/arch/services/claim`、`GET /api/arch/topology/graph`、`GET/PUT /api/arch/topology/layouts*`、`/api/discovery/*`、`/api/agents*`、`/api/proto-*`、`/api/recording-sessions*`、`/api/replay-tasks*`、`/api/golden-suites*`、`/api/ci-gates*`、`GET /api/dashboard/overview`（`GetOverview(ctx, db, productID, subsystemElementID)`）、`POST/DELETE /api/admin/ci-token`（按产品轮换/吊销）、`GET /api/events`（SSE 绑定 `product_id`） | 全面接入 `ProductContextMiddleware` 强隔离，`module_id` 参数语义统一为 `module_element_id`；大盘、CI Token 与实时推送严格分产品运行 |

### 6.4 跨系统权限协同（RBAC）

| 操作类型 | 允许执行角色 | 授权判定依据 |
| :--- | :--- | :--- |
| 查看全部产品域内逻辑/物理/契约数据 | 全员（受私有 Agent 可见性守卫） | 已登录用户 |
| **L0/L1 现网发现纳管 (`Enroll`)、一键直录与仿真** | 全员（`SHARED` 任意已认证用户；`PRIVATE` 仅 Owner 或管理员） | 沿用 [`ADR-24`](./24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md) D4/D5 租约与可见性守卫 |
| **确认本人模块绑定 / 服务认领 / 处理推荐建议** | **模块负责人 / 上级子系统负责人 / 上级产品负责人** / `contract_admin` | 沿 `architecture_elements` 祖先链实时判定 `owner_id == currentUser.ID`（并可配置允许 `related_developers` 发起认领/绑定确认） |
| **修改 `layer_level`、`module_kind` (`CONTRACT_LIB`)、逻辑依赖裁决、`MULTI_IMPL` 拆分、`DETACHED` 迁移、提升 `PROVISIONAL` 进程** | `contract_admin`（可选授权产品/子系统负责人） | 强治理动作由管理员或产品架构师把关，确保分层防倒挂与契约库纯净 |

---

## 7. 前端信息架构（IA）与核心工作台重塑

### 7.1 顶栏全局「产品/系统」切换器

- 在微前端嵌入式与独立运行模式的顶部工具栏区域（[`WorkspaceUtilityHeader`](../../frontend/src/components/WorkspaceUtilityHeader)）新增全局 **「产品/系统」下拉选择器**（样式与筛选交互对齐 `code-bench` / `code-shield` / `code-archdoc` / `code-pipeline`）：
  - 选中值同步至 URL Query（`product_id`）及浏览器本地持久化（作为缺省偏好），并通过前端全局 Context 经 `api/client.ts` 自动为所有 Axios 请求注入 `X-Product-Id` Header；
  - 仅存在 1 个产品时自动选中并展示为只读标识，多产品时切换即刷新当前工作台数据并自动重置分页、筛选与拓扑聚焦范围；
  - **跨子系统跳转兼容**：从 `code-bench` 等宿主子系统跳转而来时自动继承当前选定产品。

### 7.2 `/architecture` 重塑为「逻辑-物理绑定与治理台」

[`ArchitectureWorkbenchPage`](../../frontend/src/pages/ArchitectureWorkbenchPage/ArchitectureWorkbenchPage.tsx) 从过去“手工建子系统/功能组/模块/进程组/进程”的录入页面，彻底重定位为 **「逻辑-物理对齐绑定与治理工作台」**：

1. **左栏：平台逻辑架构只读树（`SubsystemGroupTreePanel` 升级）**：
   - 树节点来源全面切换为 `code-bench` 实时四级树（去掉左侧「新建子系统 / 新建功能组 / 新建模块」及编辑/删除按钮）；
   - **原生兼容无 `FunctionalGroup` 直挂模式**：子系统下可直接渲染 `module` 叶节点与嵌套 `group` 混合列表；
   - 节点徽章直接展示：已绑进程数、`LayerLevel`（如 `L2`）、`CONTRACT_LIB` 标识、待确认推荐绑定气泡数、以及异常 `DETACHED` 警示标识；
   - 树顶部提供显式引导条：**「逻辑架构由 CodeBench 统一维护 ➔ 前往 CodeBench 编辑」**（带跳转外链）。
2. **右栏：绑定与治理工作区**：
   - 选中「逻辑模块」后展示 4 个高内聚页签（不再出现逻辑表单编辑）：
     - **物理绑定 (N:M)**：展示当前模块已绑定的全部标准物理进程（含来源标识：`构建产物匹配` / `.so 映射` / `人工绑定`）、关联 Agent 运行状态；支持一键添加多个物理进程绑定或解绑；展示来自 `code-bench` 的只读工程元数据卡片（代码仓、`Subdirectory`、`Artifacts`、`FDCode`、负责人与相关开发）；
     - **智能推荐确认**：高亮展示系统基于 `artifacts` / `.so` / `Proto` 推导的待确认绑定与服务认领建议，支持单条/批量一键确认或忽略；
     - **供给服务与依赖**：展示已认领服务、自动合成及待审批依赖、所属 `LayerLevel` 与 `ModuleKind` 配置；
     - **关联代码与文档**：快捷链接至对应的 `code-bench` 仓库、`code-contract` `/proto-docs` 契约文档。
   - **架构收件箱 (`DiscoveryInboxPane`)**：支持按「与我相关」过滤，集中处理未认领服务、多宿主服务（含新增「归属多进程公共模块」动作）、放置漂移、反向依赖审批及 `DETACHED` 孤儿模块重绑。

### 7.3 其他主要工作台适配要点

| 工作台路由 | 适配改造重点 |
| :--- | :--- |
| **`/discovery`（现网发现）** | 默认转正为主入口（移除 v1 兼容分支）；展示当前产品下 Agent 的进程树、端口与服务；针对已 `Enroll` 进程旁直接显示**智能推荐匹配的逻辑模块气泡**，支持在发现页直接「绑定到推荐模块」 |
| **`/topology`（架构拓扑）** | 1. `LOGICAL` 视图：兼容 `subsystem -> module` 无功能组路径，支持 `HYBRID_PROCESS` 混合边样式；<br>2. `PHYSICAL` 视图：**默认按所绑逻辑模块所属 `subsystem` 动态聚类展示**（未绑定进程归入「待绑定进程」组，多子系统共宿进程标注多归属徽章）；<br>3. 布局持久化：加载/保存当前 `product_id` 专属的团队基准布局与个人书签 |
| **`/proto-pipeline`（契约入库流水线）** | 基于 `repositories.subsystem_id -> product_id` 展示当前产品纳管仓；若检测到存在 `subsystem_id IS NULL` 的平台未归类仓，在页面顶部显示提示条（**「发现 N 个未绑定子系统的代码仓，请前往 CodeBench 完善归属后纳入本产品流水线」**） |
| **`/proto-catalog` / `/proto-docs`** | 严格按当前 `product_id` 的 `ProductDecoderPool` 与 `ProtoSchema` 展示五态健康雷达与契约文档 |
| **`/agents`、`AdminSettingsPage`** | 新增 Agent 时绑定当前 `product_id`（支持迁移切换归属产品）；移除 `discovery.v2_enabled` 灰度隐藏开关与旧迁移面板入口；CI Token 轮换与噪音规则按当前产品管理 |
| **`/dashboard`、`NotificationBell`、SSE** | 1. `/dashboard` 独立按当前 `product_id` 聚合三维健康分、漂移雷达、五态雷达与静态合规；<br>2. `NotificationBell` 展示消息所属产品并在点击跳转时切换上下文；<br>3. `frontend/src/api/sse.ts` 随顶栏产品切换自动重连并携带 `product_id` |

---

## 8. 零存量包袱、`make reset-db` 洁净重建契约与自动化门禁

> **核心前提**：系统当前尚未现网部署，且每次上线/迭代均先执行 `make reset-db` 重置业务库再启动服务。因此 **不引入一次性存量数据迁移脚本（`cmd/migrate-adr36`）**，所有改造均保持零历史包袱的洁净设计与一次性清理。

### 8.1 `make reset-db`（`cmd/resetdb/main.go`）洁净重建规范

1. **严守平台共享表零触碰边界**：
   - `resetLocalData` 仅 `TRUNCATE` `models.BusinessTableNames()`（即全部自有 `contract_*` 业务表，排除 `contract_settings` 全局配置）；
   - **严禁触碰或清空** 5 张平台共享表：`users`、`departments`、`repositories`、`architecture_elements`、`sys_audit_logs`（同步更新命令行输出日志，明确提示保留这 5 张平台共享表）。
2. **幂等清理已废止历史残留表**：
   - 在 `models/db.go` 的 `setupWithDB` 与 `cmd/resetdb` 中执行幂等清理：
     ```sql
     DROP TABLE IF EXISTS
       contract_modules,
       contract_functional_groups,
       contract_subsystems,
       contract_mig_backups CASCADE;
     ```
   - 确保研发/测试环境从旧分支切入后首次建库或 reset 时，本地数据库中不残留已废止的旧表与旧外键约束。
3. **联动清理磁盘旧聚合 Proto 目录**：
   - `cmd/resetdb` 同步递归清理 `config.AppConfig.Storage.GetProtosDir()`（`./data/protos/`）下的历史导出产物，避免残留旧结构目录污染分产品新目录树；
   - **保留** `GetCodesDir()`（`./data/codes/`）下的共享 Git 裸仓缓存，避免重建后重新拉取 500+ 业务代码仓耗时。
4. **更新冷启动引导文案**：
   - 将 `cmd/resetdb` 结束提示更新为新流水线引导：「① 确认 `code-bench` 中产品四级逻辑架构已就绪 → ② 在顶栏选择目标产品 → ③ 注册 Agent 并在 `/discovery` 通过现网发现自动构建物理架构 → ④ 在收件箱一键确认智能推荐绑定」。

### 8.2 历史迁移债务一并清零

随本次重构一并下线已无业务价值的存量过渡代码：
- 移除 `internal/server/discovery/migration.go`（`MigrateCSGPlaceholderModules` 存量 CSG 假模块迁移逻辑）；
- 移除 `models.MigBackup`（`contract_mig_backups`）及 `POST /api/admin/migrations/csg-placeholder-modules` 接口；
- 简化 `models/db.go` 中不再需要的早期兼容回填逻辑（新库从 `AutoMigrate` 起步即满足最终约束）。

### 8.3 自动化架构与质量门禁升级

1. **`models/architecture_guard_test.go` 扩展**：
   - 校验 `OwnModels()` 严禁出现 `PlatformArchElement`、`Department`、`User`、`Repository`、`SysAuditLog`；
   - 校验 C 类 28 张业务表结构体必须声明 `ProductID` 字段（防止后续开发遗漏 `product_id` 隔离）；
   - 校验 `BusinessTableNames()` 不再包含已下线表，且严格覆盖新增表（`contract_arch_profiles`、`contract_module_process_bindings`、`contract_product_ci_tokens`）。
2. **`handlers/architecture_guard_test.go` 扩展**：
   - 校验新增产品域接口路由必须挂载 `ProductContextMiddleware`；
   - 校验不存在已废弃的 `/api/arch/subsystems` / `/api/arch/functional-groups` / `/api/arch/modules` CRUD 路由及 `/api/admin/migrations/csg-placeholder-modules`。
3. **跨产品隔离与 N:M 专项测试集**：
   - 编写跨产品同名子系统、同名模块、同名 `ArchProcess.Code`、同名 `ModuleService`、同名 `ProtoSchema` 并行运行的隔离回归测试；
   - 编写跨产品 IDOR、分产品 CI Token、`SSEBroker` 事件过滤、`protodoc` 缓存键、AST 重复检测隔离拦截测试；
   - 编写公共模块绑定 2 个以上进程时的 `ClaimServices (I4')`、`HYBRID_PROCESS` 拓扑边与 Stage 2 多模块归因测试。

---

## 9. Demo 靶场工程、Proto 沙箱与压测播种工具改造设计

彻底废除旧三表后，仓库内所有自动造数、靶场演练与大规模压测工具必须同步演进，否则将编译报错或无法与 `code-bench` 体系打通。

### 9.1 Proto 沙箱（`demo/cmd/proto-sandbox` & `demo/pkg/protosandbox/`）——核心改造

现状 [`demo/pkg/protosandbox/seed.go`](../../demo/pkg/protosandbox/seed.go) 直接向 `contract_subsystems`、`contract_functional_groups`、`contract_modules` 写入 `SBX_*`，且播种 `repositories` 时未回填 `SubsystemID`。改造方案如下：

1. **创建独立沙箱产品 `SANDBOX_DEMO`**：
   - `SeedSandboxDB` 在共享表 `architecture_elements` 中幂等创建顶层节点：`Identifier = "SANDBOX_DEMO"`, `NameCn = "沙箱演练产品"`, `Type = "product"`；
   - **天然实现双产品并行演练**：真实产品 `PRODUCT_A` 与沙箱产品 `SANDBOX_DEMO` 互不污染，正好用于直接验证顶栏产品切换器与全系统产品域隔离。
2. **播种符合真实特征的四级逻辑树与元数据**：
   - 在 `SANDBOX_DEMO` 下创建 6 个子系统（`SBX_PLATFORM`、`SBX_ASSET`、`SBX_FULFILL`、`SBX_PAYMENT`、`SBX_TRADE`、`SBX_FABCTRL`）与对应模块，覆盖三大关键场景：
     - **直挂模块样本**：至少 1 个模块直接挂载到 `subsystem`（跳过 `group`），验证无功能组场景；
     - **公共 N:M 模块样本**：至少 1 个公共基础模块（如 `MOD_COMMON_AUTH` / `MOD_COMMON_BASE`）供多个进程复用绑定；
     - **`CONTRACT_LIB` 样本**：将支付契约定义模块在 `contract_arch_profiles` 标记为 `module_kind = 'CONTRACT_LIB'`。
   - 精准填充工程元数据：写入真实 `RepoID`、`Subdirectory`、`OwnerID`、`RelatedDevelopers`，并在对应业务模块的 `Artifacts` 字段写入与靶场进程名对齐的产物名（如 `sut-order:SCH`、`backend-account:SCH`、`backend-inventory:SCH`、`backend-payment:SCH`）。
3. **回填平台仓库外键**：
   - 播种 `repositories` 表中的 `sandbox-*` 仓库时，同步写入 `SubsystemID` 指向 `SANDBOX_DEMO` 下对应子系统的 `architecture_elements.id`。
4. **物理侧默认留白、支持发现演练（可选 `--seed-bindings`）**：
   - 在 `contract_*` 表仅播种 `SANDBOX_DEMO` 的 `contract_arch_profiles`（`layer_level`、`module_kind`）、词库与治理配置；默认不再手工硬造 `ArchProcess` 和进程组，以便演练「现网发现 → 自动建物理进程 → 智能推荐绑定 → 一键确认」完整动线（同时保留 `--seed-bindings` 可选开关供自动化回归脚本快速建置全量基线）。
5. **洁净清理 (`CleanSandboxDB`)**：
   - 按 `SANDBOX_DEMO` 的 `product_id` 精准清理对应的 `contract_*` 数据、`sandbox-*` 仓及 `SANDBOX_DEMO` 在 `architecture_elements` 中的整棵子树，零误伤其他产品。

### 9.2 CROS RPC + CSG 微服务靶场集群（`demo/cmd/*` & `demo/*_test.go`）

- **进程与协议层零破坏性改动**：`demo/cmd/` 下的 `csgserver`、`sut-order`、`backend-account`、`backend-inventory`、`backend-payment` 双实例及 `client` 的运行期 CROS RPC / CSG 行为保持不变；
- **现网发现即推荐闭环**：结合 §9.1 在 `architecture_elements.artifacts` 中对这 4 个可执行产物名的精确对齐，本地运行 `./demo/start.sh` 拉起集群及本地 Agent 后，在 `/discovery` 执行现网发现即可开箱触发 `ARTIFACT_MATCH` + `PROTO_INFERRED` 双通道高置信度推荐绑定；
- **集成测试适配**：同步更新 `demo/csg_integration_test.go`、`demo/replay_readiness_e2e_test.go`、`demo/integration_test.go` 与 `e2e_scenarios_test.go`，改用 `PlatformArchElement` + `ProductID` + `ModuleProcessBinding` 构建测试夹具。

### 9.3 大规模拓扑压测播种工具（`scripts/seed-large-topology/main.go`）

- 重构为在测试/开发库 `architecture_elements` 中创建独立压测产品 `PERF_BENCH_PRODUCT` 及 2500+ 级四级节点（含部分直挂 `subsystem` 的模块）；
- 在 `contract_arch_profiles`、`contract_arch_processes` 与 `contract_module_process_bindings` 中写入 N:M 绑定关系（让公共底座模块同时绑定多个业务进程，用于压测 `HYBRID_PROCESS` 边与大规模动态聚类渲染）。

### 9.4 `StandaloneMode` 独立开发与单测夹具契约

- **生产 / 联调环境**：依赖同一 PostgreSQL 实例中由 `code-bench` 初始化并维护的共享表 `architecture_elements`；
- **单元测试（隔离库）**：通过 `models.SetupWithDB(db)` 自动迁移 `SharedModels()`（含 `PlatformArchElement`），并在测试公共助手中提供 `SeedTestProductTree(db)` 快速构造四级测试树；
- **独立本地开发 (`StandaloneMode`)**：执行 `go run ./demo/cmd/proto-sandbox seed` 即可在空白库自动生成可用产品（`SANDBOX_DEMO`）及四级架构树，无需手工操作数据库。

---

## 10. 分期里程碑规划 (M53 ~ M57)

| 里程碑 | 主题 | 前置依赖 | 核心交付物 | 关键验收标准 (AC) |
| :--- | :--- | :--- | :--- | :--- |
| **M53** | **产品域隔离底座 & Proto 流水线分产品改造** | 无 | 1. 全库 28 张 C 类表及 `contract_product_ci_tokens` 补齐 `product_id` 与复合唯一索引；<br>2. `ProductContextMiddleware`、跨实体同产品校验与防 IDOR 守卫；<br>3. `GitRepo` 按 `repositories.subsystem_id -> product_id` 对齐、`data/protos/products/<product_id>/`、分产品 `ProductDecoderPool`、Pipeline 分产品锁/去抖、`protodoc/cache`、`DuplicateAST`、`Noise`、`SSEBroker` 与 `Dashboard` 隔离 | 多产品同名子系统、同名仓库、同名 Proto 可并行独立入库编译解码且零串流；CI Token、SSE 事件、缓存、噪音与大盘 100% 隔离；`make test` + `make lint-arch` 全绿 |
| **M54** | **逻辑架构归口 `code-bench`、软引用防断链 & `reset-db` 重构** | M53 | 1. 新增只读 `PlatformArchElement` 与 `contract_arch_profiles`；<br>2. 彻底移除旧三表、`contract_mig_backups`、`MigrateCSGPlaceholderModules` 及旧逻辑 CRUD；<br>3. 实现 `ArchElementSyncReconciler` 断链巡检与 `callgraph/hydrate` 快照回退；<br>4. 改造 `cmd/resetdb`（保留 5 张共享表 + 幂等清理废止表 + 清 `data/protos/`） | `code-bench` 修改模块名称/层级/负责人后 `code-contract` 实时反映；删除平台节点后系统标为 `DETACHED` 且历史记录不报错；`make reset-db` 干净可用；守卫测试拦截 `OwnModels` 越界 |
| **M55** | **N:M 物理绑定 & Discovery v2 转正** | M54 | 1. 新增 `contract_module_process_bindings`；<br>2. 升级 `I4'`、多宿主/漂移、拓扑边 (`HYBRID_PROCESS`)、`ADR-16` 与 Stage 2 归因；<br>3. 默认启用 Discovery v2 并下线 v1 `import-blueprint`；`ArchProcess.GroupID` 可空化 | 单公共模块成功绑定 3 个不同进程且拓扑、录制归因与多宿主均准确；认领 `auto_bind_process` 自动补绑正常；无需预建 `ArchProcessGroup` 即可完成发现纳管 |
| **M56** | **三通道智能推荐绑定引擎 & Demo/压测工具升级** | M55 | 1. 实现 `BindingRecommendationService`（通道 1 `ARTIFACT_MATCH` + 通道 3 `PROTO_INFERRED`）；<br>2. 可选扩展 Agent `/proc/<pid>/maps` `.so` 采样支持通道 2 `SO_MAP_MATCH`；<br>3. 架构收件箱按 `owner_id` / `related_developers` 分发与一键确认 API；<br>4. 完成 `demo/pkg/protosandbox`（`SANDBOX_DEMO`）、`demo/*_test.go` 与 `scripts/seed-large-topology` 适配 | `demo/start.sh` + `proto-sandbox seed` 跑通「现网发现 → 双通道推荐 → 一键确认绑定」闭环；压测脚本支持 2500+ 节点 N:M 造数 |
| **M57** | **前端全局产品切换器 & 绑定工作台重塑** | M53~M56 | 1. 顶栏全局「产品/系统」切换器、Header 注入与 SSE 重连；<br>2. `/architecture` 重塑为只读树（兼容无 `group`）+ N:M 绑定/推荐确认台；<br>3. `/topology` 物理视图按逻辑 `subsystem` 动态聚类；<br>4. `/discovery` / `/proto-pipeline` / `/dashboard` / `NotificationBell` 适配与全链路 E2E 验收 | 全链路无需手工建任何逻辑模块或进程蓝图，从 `code-bench` 配好树与仓库 + Agent 现网发现，即可一键确认绑定并跑通拓扑/录制/回放/CI 门禁 |

> **与 [`ADR-35`](./35-proto-source-remediation-and-plan-apply-governance-adr.md) 的实施顺序约定**：待本 ADR 的 **M53 ~ M57 全量实施并验收通过后，再启动 `ADR-35` 的后端与前端编码实施**；M53 ~ M57 推进期间，仅并行完成 `ADR-35` 的三方方案评审与外部自动化脚本离线 Mock 准备。

---

## 11. 架构师评审重点议题清单 (Open Questions for Architect Review)

请架构师在批准本 ADR 转为 `Accepted` 前，重点确认以下 6 项边界决策：

| 编号 | 议题内容 | 候选方案对比 | 本 ADR 建议默认值 |
| :---: | :--- | :--- | :--- |
| **Q1** | **未在 `code-bench` 绑定 `subsystem_id` 的平台代码仓如何处理？** | **选项 A**：`contract_git_repos.product_id = NULL`，归入 `UNASSIGNED` 隔离池并在 `/proto-pipeline` 顶部警示，待在 `code-bench` 补充归属后再纳入产品编译；<br>**选项 B**：强行兜底挂入默认产品（`PRODUCT_A`），多产品环境下极易导致污染 | **建议选项 A**：严守产品隔离红线，不在多产品下猜测归属，用明显提示引导去 `code-bench` 补齐 `subsystem_id` |
| **Q2** | **若未来真出现“跨多个产品复用”的超公共基础库/中间件，如何处置？** | **选项 A**：严格遵循本 ADR 全产品强隔离，各产品在 `code-bench` 各自声明/同步自身逻辑模块与契约视图，零跨产品共享；<br>**选项 B**：未来按需增加系统级只读「平台共享基础产品」供跨产品引用 | **建议选项 A**：当前所有工作聚焦单一产品，优先保证模型纯粹、安全边界简单清晰；待未来确有强诉求再单独评估选项 B |
| **Q3** | **是否同期实施 Agent 侧 `/proc/<pid>/maps` 业务 `.so` 轻量采样（通道 2）？** | **选项 A**：M56 同步在 Agent L0 发现周期采集非系统路径 `.so` 文件名列表（仅字符串 basename，零敏感数据、无内核探针）；<br>**选项 B**：首期仅做通道 1（`artifacts` 可执行名）与通道 3（`repo + subdir + proto`），暂不改 Agent | **建议选项 A（若业务存在多 `.so` 同进程加载）**：如果现网大量存在「1 宿主进程 `dlopen`/链接 N 个业务模块 `.so`」，仅靠进程名无法推导出 N 个模块，`.so` 采样能直接把手工绑定降至接近零 |
| **Q4** | **噪音服务通配规则（`noise_service_rules`）是否按产品隔离？** | **选项 A**：采用「平台默认基线 + 分产品覆写（`product.<id>.noise_service_rules`）」，且 `ModuleService.IsNoiseService` 严格按 `product_id` 隔离；<br>**选项 B**：全局通配规则跨产品共享，仅台账标记按产品隔离 | **建议选项 A**：避免产品 A 配置的通配规则误过滤产品 B 的真实业务服务 |
| **Q5** | **单产品部署下，API 未显式携带 `X-Product-Id` / `?product_id=` 是否允许兜底？** | **选项 A**：开启 `arch.auto_select_single_product = true`，库中仅 1 个产品时自动选中，多产品时严格报错 `400 PRODUCT_CONTEXT_REQUIRED`；<br>**选项 B**：无论多少产品均强制要求显式传参 | **建议选项 A**：兼顾已有 CI 脚本、OpenAPI 调用向后兼容与多产品严格防误操作 |
| **Q6** | **`CONTRACT_LIB`（多实现纯契约库，ADR-16）若在 `code-bench` 中无对应模块如何处理？** | **选项 A**：坚持逻辑模块唯一源在 `code-bench`，若存在纯契约接口模块（如公共标准协议模块），在 `code-bench` 建好对应 `module` 后在 `code-contract` 标记为 `CONTRACT_LIB`；<br>**选项 B**：允许 `ServiceContract` 直接挂载到 `subsystem` 而无需归属 `module` | **建议选项 A**：架构上公共契约库本来也是代码与架构模块，在 `code-bench` 建模块能复用 `repo_id`、`owner_id` 与 `code-archdoc` 文档能力，避免再制造孤立概念 |
