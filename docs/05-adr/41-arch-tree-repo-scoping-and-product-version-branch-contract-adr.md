# ADR-41 按产品架构树入池与多版本多分支契约拉取

- **文档编号**　`41-arch-tree-repo-scoping-and-product-version-branch-contract-adr.md`
- **文档版本**　`v0.2.0`
- **日期**　`2026-12-15`
- **决策状态**：`Accepted`（Q1～Q4 已定稿，实施与验收见 §5）
- **关联设计**　[系统架构](../02-design/01-system-architecture.md)、[架构元素与拓扑](../02-design/03-architecture-elements-and-topology.md)、[控制面与控制台](../02-design/04-control-plane-and-web-console.md)、[数据库](../02-design/05-database-schema.md)

**架构树决定拉哪些仓，产品版本决定每仓读哪个 Git 引用。** 本决策以平台库和业务仓均已人工绑定架构元素为前提。产品只采集本产品树上绑定的活跃仓，同仓可被多个产品复用。`code-contract` 先管理版本与单仓覆写，`code-bench` 继续管理架构树和仓库。

### 演进关系

- [ADR-26](./26-shared-git-cache-and-subsystem-proto-tree-adr.md) 与 [ADR-27](./27-proto-export-directory-and-normalization-governance-adr.md) 保留共享 Git 缓存、两层锁和整仓白名单。将全平台一仓一条治理记录改为按产品、版本分别治理。
- [ADR-29](./29-proto-contract-pipeline-closure-and-ia-redesign-adr.md) 保留采集、清洗、依赖收敛、编译发布四阶段，各版本独立运行和发布。
- [ADR-36](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) 的产品边界不变，入池依据改为树上的 `repo_id`。文件归属沿用 [ADR-38](./38-proto-ownership-materialization-and-automated-topology-adr.md)，环境寻址沿用 [ADR-37](./37-tenant-environment-binding-and-live-dial-target-adr.md)。

### 修订记录

| 版本 | 日期 | 修订说明 |
| --- | --- | --- |
| `v0.1.0` | `2026-12-15` | 提出按树入池、按版本拉取分支的方案和四个开放问题。 |
| `v0.2.0` | `2026-12-15` | 记录 §6 的评审结论，补齐仓库解绑、分支回退、版本隔离、存量迁移与验收边界。 |

## 1. 背景与现状核查

同一产品的主干、发布分支和特性分支需要并行采集、编译和解码。以产品 A、B 共用一个平台库为例，A 的特性版本可以固定该库的 Tag，B 仍采集自己的目标分支。两者可以复用 Git 对象，但不能互相改变契约基线。

| 编号 | 现有实现 | 对决策的影响 |
| --- | --- | --- |
| G-01 | [同步任务](../../internal/server/gitclient/platform_sync_job.go)先全局对齐，随后按产品选仓。`GetSyncSummaryForProduct` 的活跃仓数和服务组仍查全平台。[采集页](../../frontend/src/pages/ProtoPipelineWorkbenchPage/StageCollectPane.tsx)写着“全平台”，[工作台](../../frontend/src/pages/ProtoPipelineWorkbenchPage/ProtoPipelineWorkbenchPage.tsx)用 `subsystem_id IS NULL` 提醒未归属。 | 已挂树的仓也可能被误报。需要同时调整统计、筛选、提醒和实际选仓。 |
| G-02 | `AlignPlatformRepositories` 与[整改前的归属同步](../../handlers/remediation_handler.go)都按 `repositories.subsystem_id` 重写产品。[平台绑定入口](../../../code-bench/handlers/repo_sync.go)支持功能组和模块，[文件归属](../../internal/server/topology/proto_ownership.go)则按模块及路径匹配。 | 同仓可挂多个节点或产品。单一子系统字段无法表达该关系，遗漏任一写入口都可能改错产品。 |
| G-03 | [仓库迁移](../../models/git_repo.go)会重建全局唯一的 `uk_contract_git_repo_platform`，还限制同产品仓名唯一。`ProtoImportOwner` 以产品和逻辑路径唯一。 | 仅改平台仓 ID 索引，同名仓仍无法跨版本并存，同路径导入裁决也会相互覆盖。 |
| G-04 | [流水线锁](../../internal/server/gitclient/pipeline_lock.go)、[聚合目录](../../config/config.go)、[生效索引](../../models/db.go)与[解码池](../../internal/server/decoder/registry.go)只区分产品。[系统基座](../../internal/server/gitclient/base_harvester.go)按保留仓 ID 全局查找。 | 切换分支会覆盖同产品基线，共享基座的可变产物也可能串入另一版本。 |
| G-05 | [采集器](../../internal/server/gitclient/collector.go)在 `CACHE_ONLY` 下依次读本地 `refs/remotes/origin/*` 和 `refs/contract/heads/*`。[gitsync](../../../code-common/backend/gitsync/objects.go) 的本地解析和远端拉取都可能隐式从 `master` 改选 `main`，`FetchBranchToRef` 仅拉分支。 | 本地缺引用无法证明远端缺分支。直接复用现有逻辑会绕过显式回退顺序，也无法精确固定 Tag。 |

## 2. 核心架构决策

### D1 按树选仓，按模块和路径判定文件归属

1. 从选定 `product` 沿 [`architecture_elements.parent_id`](../../models/platform_arch.go) 取其子树中 `subsystem`、`group`、`module` 绑定的 `repo_id`，关联 `repositories.id`，保留 `is_active = true` 的仓并按 ID 去重。产品无绑定时返回空集，读取失败时中止对齐。`repositories.subsystem_id`、`service_group` 和版本覆写都不能扩大集合。
2. 平台库沿用已有绑定。共享仓在 A、B 两棵树均有绑定时分别入池，只挂在 A 时不自动进入 B。`subsystem_id` 为空或指向别处均不影响选仓。无需兼容开关、批量新建 `CONTRACT_LIB` 节点或待挂载提醒。
3. 每仓执行一次 `CollectGlobs` 白名单采集，保留仓顶层 `pg/`。`module.subdirectory` 用于 ADR-38 文件归属。只有功能组绑定也可采集，但不能据此认领模块。仅当本产品内所有绑定指向同一子系统才写入仓级 `subsystem_element_id`，有歧义时留空，保留各绑定供文件匹配。
4. `module_kind` 由本仓 [`contract_arch_profiles`](../../models/arch_profile.go) 维护。按 [ADR-16](./16-multi-implementation-service-contract-adr.md)，`MULTI_IMPL` 仍由 `CONTRACT_LIB` 模块定义，各实现分属不同 `ArchProcess`。不根据仓库名称或“平台库”身份推断模块类型。
5. [ADR-28 R4](./28-uservice-normalization-pg-flattening-and-compile-closure-adr.md) 的系统基座虚拟仓仅承载共享依赖，不计入平台 Git 仓数，也不授予树外普通仓拉取资格。对已挂树的同一份源码优先使用本次解析的提交，避免从共享工作树重复读入另一分支。

### D2 共享物理缓存，分别维护治理记录

`codes/` 下按仓库物理路径复用 Git 对象。P1 按产品和平台仓 ID 对齐，P2 再加入产品版本。手动同步、[定时巡检](../../internal/server/gitclient/scheduler.go)、单仓重试和 `SyncExistingRepoOwnershipFromPlatform` 共用 D1 口径。跨产品共享时新建各自记录，禁止原地改写另一产品记录的 `product_id`。

只有完整读取目标产品的架构树后才能判定解绑。移除最后一个绑定时，仅停用该产品下的对应记录。平台仓全局停用时，各产品都停止同步该仓。两种情况都将旧产物移出下一次编译输入，并保留历史发布记录。

### D3 契约按产品和版本隔离，架构按产品共享

| 范围 | 行为 |
| --- | --- |
| `product_id` | 共享逻辑架构树、`ArchProcess`、服务认领与依赖主拓扑。版本发布只更新本版本的解析结果和发布快照。非默认版本的匹配结果不得自动改写共享认领、进程绑定或依赖关系。 |
| `(product_id, version_id)` | 隔离四阶段任务、锁、运行记录、进度事件、导入裁决、契约资产、磁盘目录与 `DecoderRegistry`。同版本写任务互斥，不同版本可并行。Git 物理仓的锁仍跨产品、版本共享。 |
| Agent 与任务 | `Agent.bound_version_id` 为空时取本产品当前默认版本。显式绑定只允许同产品的活跃版本，越界或已归档时拒绝绑定。缺少可用契约时保留原始录制并标示未解码，禁止静默改用其他版本。 |

录制开始时按参与 Agent 固定有效版本和发布快照，保留 [RPC 记录的 `schema_id`](../../models/recording.go)。[重放任务](../../models/replay.go)分别记录源基线与目标 Agent 的有效版本和快照。切换默认版本、重新绑定或再次发布只影响新任务，历史数据仍可按原快照解析。一个 Agent 上的多个 CSG 租户共用该绑定，端点寻址和单机排他租约仍按 ADR-37 执行。

### D4 精确读取 Git 引用

- `CACHE_ONLY` 始终离线，只读已有引用和对象。私有 Ref 拉取权限与工作树写权限分开，默认关闭。仅显式允许网络拉取且满足 ADR-26 两层锁与部署前提时，才可写入 Git 对象库及 `refs/contract/heads/*` 或 `refs/contract/tags/*`。禁止 `checkout`，不改已有工作树、索引和 `refs/remotes/origin/*`。
- 对远端按类型精确查找 `refs/heads/<branch>` 或 `refs/tags/<tag>`，对本地只读对应类型的缓存引用。禁用底层隐式 `master → main`，需要时将 `main` 显式列入回退链。带注释 Tag 解引用到提交，拒绝不能解析为提交的引用。
- 在物理仓锁保护下固定提交 SHA。拉取持独占锁，对象读取持共享锁。后续 `ls-tree` 和 `cat-file` 按固定提交及其对象读取，即使另一任务更新同名引用，也不能改变本次输入。

### D5 单仓覆写优先，其次目标分支，最后有序回退

| 条件 | 处理 |
| --- | --- |
| 单仓明确排除 | 在 D1 范围内移出该版本的采集集合，仍需通过依赖闭包检查。 |
| 单仓固定分支或 Tag | 仅使用指定引用，未命中即报错。关键仓可固定目标分支来关闭自动回退。 |
| 无覆写 | 先查 `target_branch`。仅在确认分支不存在时，按 `fallback_branches` 顺序逐一查找。空链表示不回退。 |
| 鉴权失败、网络错误、超时或对象损坏 | 终止该仓解析并记录原因，不能当作缺分支。仅本地缺缓存时报告 `NO_LOCAL_CACHE`，不能据此切向其他分支。 |

阶段 ① 按任务和仓保存请求引用、尝试顺序、命中来源 `branch_resolution_source`（`OVERRIDE`、`TARGET`、`FALLBACK`）、实际引用类型和名称、`resolved_commit` 与回退原因。台账保留分支的 `resolved_branch`，Tag 单独显示。后续阶段复用同一清单。必需仓解析失败时保留上一份生效快照，禁止拼入旧提交发布。

### D6 当前产品统计与拉取范围一致

P0 先将标题、按钮、提示和空态改为“当前产品”，`PlatformActiveTotal` 与服务组筛选沿用当前同步任务的产品范围，移除全平台未归属告警。P1 选仓和统计同时切到 D1，子系统筛选取自当前产品的绑定关系。P2 再按选定版本展示台账、最近任务与进度。区分“树上活跃仓数”和“本次拉取仓数”，后者只统计启用同步、通过治理规则且符合本次筛选条件的仓。

## 3. 否决方案

| 编号 | 备选方案 | 否决理由 |
| --- | --- | --- |
| R1 | 仅采集 `module.subdirectory` 下的文件 | 模块源码可能位于 `src/order/`，而契约位于仓顶层 `pg/`。只扫描前者会漏掉契约及其依赖。 |
| R2 | 在共享仓执行 `git checkout` 后扫描 | 切换工作树会干扰 `code-shield` 和 `code-archdoc` 的并发任务。 |
| R3 | 产品内切换分支，覆盖原契约池 | 特性分支发布会同时改变主干解码、黄金用例校验和 MR 门禁的基线。 |
| R4 | 为每个版本复制架构树与进程蓝图 | 同一模块的归属或进程绑定需要多次维护。契约并行发布只需隔离编译输入与发布结果。 |

## 4. 数据模型与隔离边界

### 4.1 同一版本的多仓解析示例

产品 A 的 `DEV` 版本目标为 `feature/x`，回退链为 `develop → master`。订单仓有目标分支，库存仓确认缺少目标分支，平台库固定为 `v1.0.2`。三份源码在同一次发布中共同编译。

```mermaid
flowchart LR
    Tree["code-bench<br/>产品 A 架构树"] --> Scope["按 repo_id 去重"]
    Version["code-contract<br/>产品 A · DEV"] --> Rules["逐仓解析"]
    Scope --> Rules
    Rules --> Target["订单仓 · TARGET<br/>feature/x"]
    Rules --> Fallback["库存仓 · FALLBACK<br/>develop"]
    Rules --> Pin["平台库 · OVERRIDE<br/>Tag v1.0.2"]
    Target --> Manifest["本次任务的提交清单"]
    Fallback --> Manifest
    Pin --> Manifest
    Manifest --> Pool["A · DEV<br/>编译、发布与解码池"]
    DevAgent["绑定 DEV 的 Agent"] -.-> Pool
    DefaultAgent["未绑定的 Agent"] -.-> Default["A · 默认版本解码池"]
```

### 4.2 版本配置

由 `code-contract` 在 [`models/db.go`](../../models/db.go) 注册两张自有表，对平台架构和仓库只做软引用。`version_id` 指产品版本，`ProtoSchema.version` 和 `ProtoFileVersion.version` 仍为各自的修订序号。

| 模型与表 | 字段与约束 |
| --- | --- |
| `ProductVersion` · `contract_product_versions` | `id`、`product_id`、`version_code`、`name`、`target_branch`、`fallback_branches_json`、`is_default`、`status`。`(product_id, version_code)` 唯一。`status` 取 `ACTIVE` 或 `ARCHIVED`。 |
| `VersionRepoOverride` · `contract_version_repo_overrides` | `product_id`、`version_id`、`platform_repo_id`、`enabled`、`ref_type`、`branch_or_tag`。`(version_id, platform_repo_id)` 唯一。无记录时继承版本策略，`enabled=false` 表示显式排除，启用时必须指定 `BRANCH` 或 `TAG` 及其名称。 |

每个已初始化产品恰有一个活跃默认版本。`(product_id) WHERE is_default = true` 的唯一索引仅保证至多一个，创建、切换和归档还需在产品级数据库事务内保证至少一个。默认版本须先切换再归档。仍有显式绑定或任务运行的版本不可归档。

服务端按可信产品上下文校验版本、仓库和 Agent 的归属，写入覆写与实际执行时都校验 D1 范围。版本配置写操作沿用 `contract_admin` 权限并记录字段级差异审计。Agent 绑定保留 `SHARED` / `PRIVATE` 所有权校验及排他租约，越权返回 `403`，争抢租约返回 `409`。

### 4.3 既有表和运行时组件

下表的“池”指 `(product_id, version_id)`。正常产品池的两个 ID 均为正值，禁止以空版本充当默认版本。流水线和 CI 请求省略版本时，在入口解析一次默认版本。录制和重放按 D3 解析，后续步骤均透传确定的 ID。

| 对象 | 迁移与约束 |
| --- | --- |
| `contract_git_repos` | P1 将 `uk_contract_git_repo_platform` 改为 `(COALESCE(product_id, 0), platform_repo_id)`。P2 将其改为 `(COALESCE(product_id, 0), version_id, platform_repo_id)`，同步将 `uk_contract_git_repo_name` 改为 `(COALESCE(product_id, 0), version_id, name)`。保留单仓最近一次解析摘要，历史以任务清单为准。 |
| `contract_git_proto_bundles`、`contract_proto_files` | `uk_contract_git_bundle_target` 改为池内 `target_schema_name` 唯一。文件经 `bundle_id`、`git_repo_id` 继承同一池，保留未删除文件的 `(bundle_id, file_path)` 唯一约束。 |
| `contract_proto_import_owners` | `uk_contract_import_owner_path` 改为池内 `logical_path` 唯一。人工裁决及引用的仓、Bundle 必须同池。R4 虚拟仓及其产物按池维护，禁止按保留仓 ID 跨池并入。 |
| `contract_proto_schemas`、`contract_proto_operations` | `uk_contract_proto_name_ver` 改为池内 `(name, version)` 唯一。`uk_contract_proto_active_name` 和 `uk_contract_active_proto_op` 分别约束池内生效的 `name` 与 `(service_name, operation)`，保留 `WHERE is_active = true`。 |
| `ProtoSyncJob`、`ProtoPoolReconcileRun`、`ProtoPublishRun`、`ProtoPipelineRun` | 保存池标识，锁、进度推送、最近任务查询和重试使用相同标识。采集时记录本次使用的治理配置修订号，后续阶段校验输入同池。 |
| 聚合目录与 `DecoderRegistry` | 目录使用 `data/protos/products/<pid>/versions/<vid>/`。发布、激活、回滚、重载和查找都按池执行。契约差异对比显式选取两份发布快照。 |
| `contract_agents` | 新增可空 `bound_version_id`。任务按 D3 保存解析结果，避免运行中再次读取可变的默认版本。 |

### 4.4 存量迁移

1. P1 先核对现有仓与树上绑定的差集，切换到产品级唯一索引后再为新增产品引用独立建档。原产品仍有绑定时保留治理记录 ID。失去绑定的记录停用并保留历史。无法确定产品的旧记录留在隔离区，不参与正常产品的采集与发布。
2. P2 为每个产品幂等创建 `DEFAULT`，逐仓保留原有效分支，分支不同的仓以单仓覆写表达，避免统一改成 `master`。将已有资产、导入裁决、运行记录和目录迁至各自默认版本，校验生效描述集与迁移前一致。
3. P2 回填后校验唯一性，约束正常产品的 `version_id` 非空且属于同一产品，再切换索引和读写路径。同步调整 [ADR-26 迁移函数](../../models/git_repo.go)、模型索引声明与[启动建索引逻辑](../../models/db.go)。验证重复启动不会恢复旧索引或重复创建默认版本，再开放第二个版本。

## 5. 分阶段实施与验收

本次定稿仅涉及架构决策。下列功能待按 `01-features` → `02-design` → `03-api` 与 `04-tasks` → TDD 实施和验收。

| 阶段 | 交付内容 | 必测场景与预期 |
| --- | --- | --- |
| P0 | 统一采集页文案、统计与筛选 | 切换产品时不出现其他产品的服务组、仓数或告警。空产品显示零，未选择产品不得发起全平台拉取。 |
| P1 | 按树对齐，调整唯一索引，覆盖后台任务和整改入口 | A 的两个模块和 B 的一个功能组绑定同一平台库，`subsystem_id` 为空。A、B 各采一次。A 移除一个绑定不影响同步，移除最后一个后只停 A。仅有 `subsystem_id` 的仓、停用仓和树外仓均不入池。 |
| P2 · 版本与采集 | 本仓版本管理界面、迁移、单仓覆写与解析台账 | 重复迁移保留默认基线。验证 §4.1 的三种命中来源、分支与 Tag 同名、固定引用缺失、仅缓存缺失、鉴权失败与无隐式回退。共享仓工作树及已有远端跟踪引用保持不变。 |
| P2 · 发布与运行 | 多版本隔离、Agent 绑定、历史解码及跨版本差异对比 | 同产品两版本用同名仓、同导入路径、同服务方法发布不同描述集。并发发布后各自解码，任一版本失败或回滚不改变另一池。切换默认版本后核对在途任务、历史记录与新任务。拒绝跨产品绑定、越权和租约争抢。 |

## 6. 评审结论（Q1～Q4）

| 问题 | 结论 | 对应决策 |
| --- | --- | --- |
| Q1 平台库和业务仓如何入池 | 已人工确保所有代码仓绑定架构元素。统一按当前产品树入池，平台库复用已有绑定。取消仅靠 `subsystem_id` 入池的过渡方案。 | D1、D2、D6 |
| Q2 多仓分支不同如何解析 | 采纳目标分支、有序回退链及单仓分支或 Tag 覆写。关键仓可禁止回退，逐仓展示实际命中与提交。 | D4、D5 |
| Q3 哪些数据按版本隔离 | 采纳契约池按产品和版本隔离、架构与进程蓝图按产品共享的方案。Agent 可绑定版本。 | D3 |
| Q4 谁维护产品版本 | 采纳选项 B。先由 `code-contract` 维护 `ProductVersion` 和 `VersionRepoOverride`。其他子系统确需统一版本视图时再评估上移 `code-bench`。 | §4.2 |

## 7. 风险与缓解措施

- **离线环境缺少目标分支。** 由平台同步器预置所需的分支、Tag 与对象，缺失时展示仓名和请求引用，保持 `CACHE_ONLY` 离线语义。
- **版本增加导致常驻开销上升。** 归档后释放对应解码池的常驻内存。清理前检查任务和历史引用，保留可重建快照所需的描述集与提交清单。
- **共享架构树先于分支演进。** 新增挂树仓会进入各版本的候选集合。仅特性版本使用的仓可在其他版本显式排除，依赖不完整时阻止发布。共享架构本身的版本化另行评估。
