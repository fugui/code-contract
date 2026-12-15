# ADR-41：基于逻辑架构元素树的按产品入池与产品多版本多分支契约拉取架构决策

- **文档编号**：`41-arch-tree-repo-scoping-and-product-version-branch-contract-adr.md`
- **文档版本**：`v0.1.0`
- **日期**：`2026-12-15`
- **决策状态**：`Proposed`（待架构师评审拍板）
- **关联设计**：[`01-system-architecture.md`](../02-design/01-system-architecture.md)、[`03-architecture-elements-and-topology.md`](../02-design/03-architecture-elements-and-topology.md)、[`04-control-plane-and-web-console.md`](../02-design/04-control-plane-and-web-console.md)、[`05-database-schema.md`](../02-design/05-database-schema.md)
- **演进关系**：
  - **拟局部演进 [`ADR-26`](./26-shared-git-cache-and-subsystem-proto-tree-adr.md)**：保留宿主机共享 Git 缓存目录全平台单份物理复用与无工作树对象读取基线；打破 `contract_git_repos.platform_repo_id` 全局 `1:1` 唯一索引约束，使共享代码仓可按产品（及产品版本）独立入池治理；明确“写入私有 Ref（`refs/contract/heads/<branch>`）”与“修改工作树”权限解耦。
  - **拟局部演进 [`ADR-29`](./29-proto-contract-pipeline-closure-and-ia-redesign-adr.md)**：保留四阶段（仓库拉取 → 清洗规范化 → 全池依赖收敛 → 拓扑编译与发布）流水线闭环，将流水线运行上下文、磁盘聚合树、契约资产表与拓扑发布快照由「产品单活单分支」升维为「`(product_id, version_id)` 多版本多分支并行」。
  - **拟局部演进 [`ADR-36`](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md)**：延续 `code-bench` 逻辑架构 SSOT 与跨库软引用边界；将代码仓按产品入池口径由单一 `repositories.subsystem_id` 演进为以“逻辑架构元素树（`architecture_elements.repo_id`）”为主口径；在保持 `architecture_elements`、`ArchProcess` 等架构主数据仅按 `product_id` 共享的同时，将 `DecoderRegistry` 升维至 `(product_id, version_id)`。
  - **衔接 [`ADR-37`](./37-tenant-environment-binding-and-live-dial-target-adr.md)**：在多租户仿真/测试环境（`contract_agents`）上支持可选绑定 `bound_version_id`（默认指向当前产品的默认版本），实现现网版本与特性/开发版本并行录制、解码与拨号验证。
  - **衔接 [`ADR-38`](./38-proto-ownership-materialization-and-automated-topology-adr.md)**：使阶段 ① 仓库入池口径与 `ADR-38` 依赖 `(repo_id, subdirectory)` 的设计期归属物化引擎对齐，消除“有树无仓”或“有仓无树”的口径割裂。
  - **跨仓协同预案**：若 §6 中 `Q4` 评审决定将 `ProductVersion` 主数据下沉至 `code-bench` 作为全平台统一基线，将同步在 `code-bench` 新建 `ADR-04` 作为平台级 SSOT 契约，并由本 ADR 引用。

### 修订记录

| 版本 | 日期 | 修订说明 |
| :--- | :--- | :--- |
| `v0.1.0` | `2026-12-15` | 初稿（`Proposed`）：响应架构师关于“按逻辑架构元素树定产品拉取范围”与“按产品多版本切换对应分支拉取契约”两项核心建议，完成代码基线核查、架构决策矩阵（`D1`~`D6`）、否决方案（`R1`~`R4`）、数据模型演进草案与待拍板清单（`Q1`~`Q4`）。 |

---

## 1. 背景、架构师建议与现状断点诊断

### 1.1 架构师建议与核心诉求

在多产品并行及同一产品多版本并行研发的背景下，架构师对当前「契约入库」阶段 ①（代码仓拉取与契约采集）提出两项明确建议：

1. **按产品与逻辑架构元素树界定拉取范围**：拉取代码仓不应表现为“拉全平台代码仓”，而应严格按当前选定产品，仅针对**“架构模型 → 逻辑架构元素树”中纳入管理的代码仓**拉取其中的 `.proto` 文件。
2. **支持产品多版本对应多分支的契约拉取**：一个产品存在多个并行版本且对应不同 Git 分支（例如：默认版本 `master`、发布版本 `release/v1.0`、开发版本 `develop`、特性版本 `feature/big-feature` 等），契约入库应当支持按目标产品版本切换到对应分支拉取并形成对应版本的契约基线。

### 1.2 现状代码核查与结构性断点 (`G-01` ~ `G-05`)

逐一核查当前 `code-contract`、`code-bench` 与 `code-common` 代码实现后，确认现有系统存在以下 5 处结构性断点：

| 编号 | 模块 / 代码位置 | 现状实现 | 存在问题与阻塞影响 |
| :---: | :--- | :--- | :--- |
| **`G-01`** | [`PipelineStepperHeader.tsx`](../../frontend/src/pages/ProtoPipelineWorkbenchPage/PipelineStepperHeader.tsx)<br>[`StageCollectPane.tsx`](../../frontend/src/pages/ProtoPipelineWorkbenchPage/StageCollectPane.tsx)<br>[`platform_sync_job.go`](../../internal/server/gitclient/platform_sync_job.go) | 后端 `RunSyncAllJob` 实际已按 `product_id` 过滤，但前端标题/按钮仍称“全平台 Git 仓同步 / 立即拉取全平台仓库”；`GetSyncSummaryForProduct` 中 `PlatformActiveTotal` 仍执行全表 `repositories WHERE is_active = true` 计数 | 切换至新产品（如 `B产品`）后，页面顶部显示未归属仓库告警且 KPI 仍展示全平台仓数（`14`），造成“按全平台拉取且未隔离”的直观误解 |
| **`G-02`** | [`platform_sync_job.go`](../../internal/server/gitclient/platform_sync_job.go) (`AlignPlatformRepositories`)<br>[`proto_ownership.go`](../../internal/server/topology/proto_ownership.go) | `AlignPlatformRepositories` 仅依据 `repositories.subsystem_id -> architecture_elements(subsystem) -> product` 归属产品；而下游 `ADR-38` 归属物化引擎读取 `architecture_elements.repo_id`（`module` 绑定仓） | 入池口径与归属物化口径双轨割裂：逻辑架构树节点已绑定的仓若未同步维护 `repositories.subsystem_id` 则无法入池；跨产品共用的公共基础仓亦无法同时进入多个产品 |
| **`G-03`** | [`git_repo.go`](../../models/git_repo.go) (`GitRepo` / `ensureADR26SchemaAndBackfill`) | `contract_git_repos` 建有全局唯一索引 `uk_contract_git_repo_platform (platform_repo_id)` | 强行限定 `1` 个平台物理仓全平台仅能 `1:1` 映射 `1` 条契约治理记录（归属单个 `product_id`），彻底封死了“同一公共仓被产品 A 与产品 B 的架构树同时引用并各自入池”的可能 |
| **`G-04`** | [`proto_schema.go`](../../models/proto_schema.go)<br>[`git_repo.go`](../../models/git_repo.go)<br>[`registry.go`](../../internal/server/decoder/registry.go) | `GitProtoBundle`、`ProtoFile`、`ProtoSchema`、`ProtoOperation`、磁盘聚合目录（`data/protos/products/<product_id>/`）与内存 `DecoderRegistry` 均仅以 `product_id` 隔离，无版本维度；`GitRepo` 仅记录单个 `DefaultBranch` / `ResolvedBranch` | 无法做到 `master`、`release/v1.0`、`develop`、`feature/big-feature` 多版本契约并行生效、独立解码及跨版本差异对比；若直接切分支重拉会直接覆盖冲毁线上主干契约基线 |
| **`G-05`** | [`collector.go`](../../internal/server/gitclient/collector.go)<br>[`objects.go`](../../../code-common/backend/gitsync/objects.go) | 底层已具备无工作树对象直读能力（`FetchBranchToRef` 拉取至 `refs/contract/heads/<branch>` + `ls-tree` + `cat-file --batch`）；但在现网只读模式 `shared_write_enabled=false`（`CACHE_ONLY`）下禁止一切网络 fetch，仅能读宿主机共享缓存中 `code-shield` 同步的默认分支 | 宿主机共享缓存目录默认仅含 `master` 等主干引用，缺失 `release/v1.0` / `feature/*` 分支对象，直接导致非默认分支在 `CACHE_ONLY` 模式下稳定命中 `NO_LOCAL_CACHE` 而无法采集 |

---

## 2. 核心架构决策矩阵 (`D1` ~ `D6`)

| 编号 | 决策领域 | 选定方案 | 核心收益与边界约束 |
| :---: | :--- | :--- | :--- |
| **`D1`** | **产品入池范围：以逻辑架构元素树为主口径，保留整仓白名单采集** | 1. 某产品待拉取的代码仓集合，定义为该产品在 `architecture_elements` 子树（`subsystem`/`group`/`module`）下通过 `repo_id` 绑定的去重平台仓库集合（加上 `ADR-28` 系统共享基座配置，若启用）；<br>2. 纯公共契约仓（无业务进程对应）约定在产品架构树下以 `module_kind = CONTRACT_LIB` 的模块节点挂载 `repo_id`；<br>3. 单仓内的文件采集仍执行**整仓白名单**（`CollectGlobs`，如 `**/pg/**/*.proto`），而非仅限于 `module.subdirectory`；<br>4. 对 `repositories.subsystem_id` 属该产品但尚未挂树模块的仓，在 UI 提供“待挂载提醒”作为过渡引导 | 严格贴合架构树治理边界，避免未纳管仓噪声入池；整仓白名单保障 Monorepo 顶层 `pg/` 或共享 `common/` 目录不漏采，维持阶段 ③/④ 全池 `import` 闭包自洽；多模块同仓自动去重仅采集一次 |
| **`D2`** | **物理缓存与治理视图解耦（打破全局 `1:1` 限制）** | 1. **磁盘物理共享缓存**：`codes/` 下各仓库仍按 `RepoURL` 全平台仅存 1 份，零磁盘冗余；<br>2. **契约治理视图（`contract_git_repos`）**：移除全局唯一索引 `uk_contract_git_repo_platform (platform_repo_id)`，演进为按作用域唯一——`P1` 演进为 `(COALESCE(product_id, 0), platform_repo_id)`，`P2` 演进为 `(COALESCE(product_id, 0), version_id, platform_repo_id)` | 同一个公共代码仓（如平台中间件或公共底座仓）可同时被产品 A、产品 B 以及同一产品的多个并行版本纳入契约治理，各自独立维护同步态、清洗规则与产出 |
| **`D3`** | **产品多版本并行共存与明确隔离边界** | 引入 **`ProductVersion`（产品版本）** 一等维度，严格划分两层边界：<br>1. **按 `(product_id, version_id)` 并行隔离**：四阶段流水线任务锁与运行记录、`contract_git_repos`、`contract_git_proto_bundles`、`contract_proto_files`、`contract_proto_schemas`、`contract_proto_operations`、磁盘树 `data/protos/products/<pid>/versions/<vid>/` 与内存 `DecoderRegistry`；<br>2. **保持 `product_id` 共享（一期不分版本）**：逻辑架构树（`architecture_elements`）、物理进程蓝图（`ArchProcess`）、服务认领与依赖主拓扑；<br>3. **环境版本绑定**：`contract_agents` 新增 `bound_version_id`（空则回退产品默认版本 `is_default = true`） | `master`、`release/v1.0`、`develop`、`feature/big-feature` 四套契约池可同时在线生效互不覆盖；不同测试/仿真 Agent 可分别按绑定版本精确解码流量；天然支持跨版本契约 Diff 与 Breaking Change 预检；同时避免复制整棵架构树带来的极高维护成本 |
| **`D4`** | **无工作树私有 Ref 多分支采集（严禁 `git checkout`）** | 1. 严禁在多服务共享的 `codes/` 目录执行 `git checkout` 切换工作树分支；<br>2. 复用 `code-common/backend/gitsync` 的 `FetchBranchToRef` + `ListTreeEntries` + `ReadBlobsBatch`，将目标分支拉入私有命名空间 `refs/contract/heads/<branch>` 并基于 Git 对象库直读 `.proto`；<br>3. 将“写入私有 Ref（仅新增 git objects，不改工作树、index 与 `refs/remotes/origin/*`）”从 `shared_write_enabled` 的工作树写保护中解耦（或配置独立只读对象 fetch 凭据/bare mirror） | 彻底免疫并发运行的 `code-shield` / `code-archdoc` 工作区干扰；打通 `release/*`、`develop`、`feature/*` 非默认分支拉取通道 |
| **`D5`** | **多仓分支异构治理：回退链 + 单仓 Manifest 覆写** | 每个 `ProductVersion` 配置：<br>1. `target_branch`（首选目标分支，如 `feature/big-feature`）；<br>2. `fallback_branches`（有序回退链，如 `["develop", "master", "main"]`）；<br>3. 单仓级覆写清单 `VersionRepoOverride`（支持显式固定某仓的分支或 Tag，如 `common-proto -> v1.0.2`）。<br>阶段 ① 台账精确记录每仓最终命中的 `resolved_branch`、`resolved_commit` 及是否发生回退 | 解决特性版本仅在少数仓建分支、其余数十个仓仅有 `develop`/`master` 的客观事实，避免未建分支仓库拉取失败导致全池编译闭包断裂 |
| **`D6`** | **P0 阶段先纠偏 UI 文案与产品级统计口径** | 立即将 `契约入库` 页面文案由“全平台”修订为“当前产品”，并将 `GetSyncSummaryForProduct` 的 `PlatformActiveTotal` 等统计按当前产品口径过滤（同步单独展示待挂载提醒计数） | 最小成本消除当前界面的“拉取全平台”误导，为后续 `P1`/`P2` 平滑铺路 |

---

## 3. 备选与否决方案记录 (`R1` ~ `R4`)

| 被否决方案 | 核心做法 | 否决理由 |
| :--- | :--- | :--- |
| **`R1`：只采集 `module.subdirectory` 目录下的 `.proto`** | 仅扫描架构树模块节点声明的 `subdirectory` 子路径中的 `.proto` | 业务仓库常将 `module.subdirectory` 设为源码目录（如 `src/order`），而将契约集中在仓顶层 `pg/` 或 `idl/` 目录；限制扫描子目录会导致大面积漏采与编译闭包断裂 |
| **`R2`：拉取前在本地共享仓执行 `git checkout <branch>`** | 直接在 `codes/<repo>` 工作区切换分支再扫描目录 | `codes/` 目录由 `code-shield`、`code-archdoc`、`code-contract` 共享复用；切换工作区分支会破坏并发静态扫描或文档反推任务，且产生严重磁盘锁竞争 |
| **`R3`：产品内单槽位“切分支覆盖重拉”** | 不引入版本维度，每次在 UI 选一个分支覆盖重拉当前产品的契约表 | 后一次拉取直接覆盖前一次生效契约，导致 `master` 线网解码池、黄金用例校验与 MR 门禁基线被破坏，且产生大量伪 Breaking Change 告警，无法支撑多人并行开发 |
| **`R4`：同步对 `architecture_elements` 逻辑树做多版本分叉** | 为每个产品版本复制一份独立逻辑架构树与物理进程蓝图 | 架构树与进程拓扑变更是低频演进资产，按版本多份拷贝会成倍放大维护成本与跨系统同步复杂度；一期仅需对契约池做版本并行隔离 |

---

## 4. 数据模型与隔离拓扑草案

### 4.1 多产品、多版本与无工作树拉取拓扑

```mermaid
flowchart LR
    subgraph Bench["code-bench 逻辑架构 SSOT"]
        Prod["Product 产品域"]
        Tree["逻辑架构元素树\nmodule.repo_id 与 CONTRACT_LIB"]
        Prod --> Tree
    end

    subgraph VersionCfg["产品版本与分支策略"]
        Ver["ProductVersion\n如 master / release-v1.0 / feature-x"]
        Rule["target_branch + fallback_branches\n+ 单仓 Manifest 覆写"]
        Ver --> Rule
    end

    subgraph SharedGit["宿主机共享 Git 对象缓存 (全平台 1 份)"]
        RefM["refs/contract/heads/master"]
        RefR["refs/contract/heads/release/v1.0"]
        RefF["refs/contract/heads/feature/x"]
    end

    subgraph ContractPools["code-contract 按 product_id x version_id 隔离池"]
        PoolM["默认版本契约池与 DecoderRegistry"]
        PoolR["release/v1.0 契约池与 DecoderRegistry"]
        PoolF["feature/x 契约池与 DecoderRegistry"]
    end

    subgraph Runtime["运行态环境绑定 (ADR-37)"]
        Agent1["公共仿真 Agent\nbound_version = release/v1.0"]
        Agent2["个人开发 Agent\nbound_version = feature/x"]
    end

    Tree -->|"确定产品入池仓集合"| Rule
    Rule -->|"无工作树 FetchBranchToRef"| RefM & RefR & RefF
    RefM -->|"git ls-tree / cat-file"| PoolM
    RefR -->|"git ls-tree / cat-file"| PoolR
    RefF -->|"git ls-tree / cat-file"| PoolF
    Agent1 -.->|"按绑定版本解码/重放"| PoolR
    Agent2 -.->|"按绑定版本解码/重放"| PoolF
```

### 4.2 核心新增实体与字段演进草案

#### 新增模型草案：`ProductVersion` & `VersionRepoOverride`

| 模型 | 核心字段（草案） | 说明 |
| :--- | :--- | :--- |
| **`ProductVersion`** | `id`、`product_id`、`version_code`（如 `DEFAULT`、`V1_0`、`DEV`）、`name`、`target_branch`、`fallback_branches_json`、`is_default`（每产品唯一默认版本）、`status`（`ACTIVE` / `ARCHIVED`） | 产品级版本容器；唯一索引 `(product_id, version_code)` 及部分唯一索引 `(product_id) WHERE is_default = true` |
| **`VersionRepoOverride`** | `id`、`product_id`、`version_id`、`platform_repo_id`、`branch_or_tag`、`ref_type`（`BRANCH` / `TAG`）、`enabled`（是否在该版本显式纳入或排除） | 单仓级分支/Tag 覆写清单（Manifest）；唯一索引 `(version_id, platform_repo_id)` |

#### 既有表维度与唯一索引演进

| 现有表 / 运行时组件 | 现状隔离键 / 唯一约束 | 演进目标（`P1` → `P2`） |
| :--- | :--- | :--- |
| `contract_git_repos` | `uk_contract_git_repo_platform (platform_repo_id)` | `P1`：`(COALESCE(product_id, 0), platform_repo_id)`；<br>`P2`：新增 `version_id`，唯一键 `(COALESCE(product_id, 0), version_id, platform_repo_id)`；记录 `branch_resolution_source`（`TARGET` / `FALLBACK` / `OVERRIDE`） |
| `contract_git_proto_bundles` | `(product_id, target_schema_name)` | `P2`：新增 `version_id`，演进为 `(product_id, version_id, target_schema_name)` |
| `contract_proto_files` | `(bundle_id, file_path)` + `product_id` 过滤 | 经 `bundle_id` / `git_repo_id` 继承版本归属，冗余或关联 `version_id` 便于按版本直查 |
| `contract_proto_schemas` | `uk_contract_proto_name_ver (product_id, name, version)`、`uk_contract_proto_active_name (product_id, name) WHERE is_active = true` | `P2`：全部升维加入 `version_id`，允许同一产品下不同版本各自激活同包同服务的 `.pb` 描述集 |
| `contract_proto_operations` | `uk_contract_proto_active_op (product_id, service_name, operation) WHERE is_active = true` | `P2`：升维至 `(product_id, version_id, service_name, operation) WHERE is_active = true` |
| `data/protos/` 与 `DecoderRegistry` | `data/protos/products/<product_id>/` 与 `CompiledRegistry` Map 按 `product_id` 索引 | `P2`：目录升维为 `products/<pid>/versions/<vid>/`；`DecoderRegistry` 缓存键升级为 `(product_id, version_id)` |
| `contract_agents` | `product_id` | `P2`：新增可空 `bound_version_id`（`NULL` 时默认解析为该产品 `is_default = true` 的版本），录制/重放解码优先路由至绑定版本 |

---

## 5. 分阶段实施路线图 (`P0` / `P1` / `P2`)

| 阶段 | 目标范围 | 关键交付项与验收标准 |
| :---: | :--- | :--- |
| **`P0`** | **口径止血与文案纠偏** | 1. 修正前端 `契约入库` 标题、按钮及提示文案（“全平台” → “当前产品”）；<br>2. 修正 `GetSyncSummaryForProduct` 的 `PlatformActiveTotal` 等统计口径为当前产品作用域，单独展示未绑定警告数。 |
| **`P1`** | **逻辑架构元素树按产品入池（落地建议 1）** | 1. 重构 `AlignPlatformRepositories`：按产品读取 `architecture_elements` 子树绑定了 `repo_id` 的去重仓库集合入池（兼容未挂树但 `subsystem_id` 属该产品的仓库提示）；<br>2. 解除 `contract_git_repos.platform_repo_id` 全局 `1:1` 唯一索引，升级为 `(product_id, platform_repo_id)`，支持公共基础仓多产品共享；<br>3. 约定并验证公共契约仓通过 `CONTRACT_LIB` 节点挂树采集与 `ADR-38` 归属联动闭环。 |
| **`P2`** | **产品多版本多分支契约池（落地建议 2）** | 1. 落地 `ProductVersion` 与 `VersionRepoOverride` 主数据及管理界面（含默认版本初始化回填）；<br>2. 升级四阶段流水线、契约表结构、磁盘目录与 `DecoderRegistry` 至 `(product_id, version_id)`；<br>3. 放开无工作树私有 Ref 多分支拉取权限并实现分支回退链逻辑；<br>4. 打通 `Agent` 版本绑定与跨版本契约 Diff 对比能力。 |

---

## 6. 待架构师评审拍板清单 (`Q1` ~ `Q4`)

本 ADR 当前处于 **`Proposed`** 状态，需架构师针对以下 4 个关键设计点拍板定稿后，方可进入四阶段流水线（`01-features` → `02-design` → `03-api` & `04-tasks` → TDD）实施：

1. **`Q1`（公共基础契约仓的入池规范）**：
   - **提案**：纯公共 `.proto` 仓库（无业务进程绑定）统一在 `code-bench` 逻辑架构元素树中创建 `CONTRACT_LIB` 模块节点绑定 `repo_id`，以确保“按树入池”不丢失公共依赖；对仅在 `repositories.subsystem_id` 归属产品但未挂树的仓库，在契约入库页提供“待挂载架构模块”提醒而非静默拉取。
   - **待确认**：是否认可该运营契约？是否需要保留短期灰度开关兼容历史仅靠 `subsystem_id` 入池的存量仓？
2. **`Q2`（多仓分支异构解析策略）**：
   - **提案**：采用“版本目标分支 + 有序回退链（如 `feature -> develop -> master`）+ 单仓分支/Tag 覆写清单（Manifest）”组合策略，并在阶段 ① 台账显式展示每仓命中的 `resolved_branch` 与回退标识。
   - **待确认**：回退链机制是否满足团队研发分支模型（GitFlow / Trunk-Based / Release 分支）？是否允许对特定关键仓关闭自动回退（未命中目标分支直接标红告警）？
3. **`Q3`（多版本隔离边界）**：
   - **提案**：仅对「契约拉取流水线、契约资产表、磁盘聚合树与内存解码池」做 `(product_id, version_id)` 并行隔离；逻辑架构元素树（`architecture_elements`）与物理进程蓝图（`ArchProcess`）保持 `product_id` 共享；通过 `Agent.bound_version_id` 关联不同测试环境与对应版本契约池。
   - **待确认**：一期不复制/不分叉逻辑架构树的边界是否可接受？
4. **`Q4`（`ProductVersion` 主数据归属）**：
   - **选项 A（平台级 SSOT 下沉 `code-bench`）**：在 `code-bench` 建立 `product_versions` 及单仓分支覆写表（同步立 `code-bench ADR-04`），供 `code-contract`、`code-shield`、`code-pipeline`、`code-archdoc` 未来统一消费。
   - **选项 B（`code-contract` 先行试点）**：先在 `code-contract` 自建 `contract_product_versions` 与 `contract_version_repo_overrides` 快速闭环验证，后续跨子系统确定需要统一版本视图时再上移至 `code-bench`。
   - **待确认**：架构师倾向选项 A 还是选项 B？

---

## 7. 风险与缓解措施

1. **私有 Ref 拉取与只读部署策略冲突风险**：若生产/测试环境出于安全合规限制完全禁止后端容器访问 Git 远端（无 SSH/Token 凭据），则即使解耦工作树写保护仍无法拉取非默认分支。**缓解**：支持双轨策略——优先放开 `code-contract` 写入私有 Ref 的只读拉取权限；若网络隔离禁止直连 Git，则协调平台仓库同步服务（`code-shield` / `code-pipeline` 同步器）配置多分支镜像拉取（同步 `release/*`、`develop` 等活跃分支至共享裸对象库）。
2. **多版本并行导致的磁盘与内存膨胀风险**：产品版本过多（如大量短期 `feature/*` 分支未清理）会增加磁盘聚合目录与 `DecoderRegistry` 内存快照占用。**缓解**：支持版本生命周期归档（`ARCHIVED` 状态版本释放内存 `DecoderRegistry` 常驻快照，仅在按需查看历史报告时惰性加载；定期清理已合并特性版本）。
3. **跨版本架构变更漂移风险**：若特性分支新增了尚未合入主干的新微服务模块，而一期逻辑架构树按 `product_id` 共享，可能出现“特性分支独有模块暂时挂在同一架构树上”的情况。**缓解**：`module` 在逻辑架构树中本就允许逐步演进，新增模块节点对 `master` 版本无副作用（`master` 分支无对应文件/服务即静默为空）；后续若确有架构树本身跨版本大幅重构诉求，再评估是否需要版本化架构快照。
