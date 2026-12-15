# ADR-41 按产品架构树入池与多版本多分支契约拉取

- **文档编号**　`41-arch-tree-repo-scoping-and-product-version-branch-contract-adr.md`
- **文档版本**　`v0.3.0`
- **日期**　`2026-12-15`
- **决策状态**：`Accepted`（Q1～Q4 沿用，七项评审结论见 §6，实施与验收见 §5）
- **关联设计**　[系统架构](../02-design/01-system-architecture.md)、[架构元素与拓扑](../02-design/03-architecture-elements-and-topology.md)、[控制面与控制台](../02-design/04-control-plane-and-web-console.md)、[数据库](../02-design/05-database-schema.md)

**架构树决定拉哪些仓，产品版本决定每仓读哪个 Git 引用。同一 `(product_id, version_id)` 只保留最近一次成功发布的一套契约。** 平台库和业务仓均已人工绑定架构元素。`code-bench` 维护架构树和仓库，`code-contract` 维护产品版本和单仓覆写。

例如，产品 A 的 `DEV` 跟随 `feature/x`。提交 `a` 发布成功后，`b` 编译失败，`DEV` 继续使用 `a`。`c` 成功后，`DEV` 只保留 `c`，不再提供 `a` 的下载、比较或回滚。将 `DEV` 改绑到 `feature/y` 也按同样规则替换。产品 A 的 `DEFAULT` 和产品 B 的契约都不受影响。

### 演进关系

- [ADR-26](./26-shared-git-cache-and-subsystem-proto-tree-adr.md) 与 [ADR-27](./27-proto-export-directory-and-normalization-governance-adr.md) 保留共享 Git 缓存、两层锁和整仓白名单。将全平台一仓一条治理记录改为按产品、版本分别治理。
- [ADR-29](./29-proto-contract-pipeline-closure-and-ia-redesign-adr.md) 保留四阶段流水线、按 Bundle 编译与破坏性变更审批。P2 将局部激活改为整池切换，收紧 [ADR-18](./18-proto-full-lifecycle-and-git-mr-governance-adr.md) 中同一版本线的历史查询与激活范围。
- [ADR-36](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) 的产品边界不变，入池依据改为树上的 `repo_id`。文件归属沿用 [ADR-38](./38-proto-ownership-materialization-and-automated-topology-adr.md)，环境寻址沿用 [ADR-37](./37-tenant-environment-binding-and-live-dial-target-adr.md)。

### 修订记录

| 版本 | 日期 | 修订说明 |
| --- | --- | --- |
| `v0.1.0` | `2026-12-15` | 提出按树入池、按版本拉取分支的方案和四个开放问题。 |
| `v0.2.0` | `2026-12-15` | 记录 §6 的评审结论，补齐仓库解绑、分支回退、版本隔离、存量迁移与验收边界。 |
| `v0.3.0` | `2026-12-15` | 每个产品版本只留最新成功结果。补齐跨子系统整改、失败处理、重新解码、影响范围、交互与接口、迁移和故障恢复。 |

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

#### 跨子系统的整改责任

[现有计划生成器](../../internal/server/remediation/generator.go)和[重复供给整改](../../internal/server/remediation/duplicate_supply.go)会跳过 `subsystem_element_id` 为空的仓。按树入池后，仓级字段为空也要逐文件检查。子系统筛选取绑定关系的并集，汇总仍按仓去重。跨子系统仓使用稳定的仓 ID 区分导出目录，不任选一个子系统作为责任方。

- 优先使用经校验的人工归属，其次使用 ADR-38 唯一匹配的模块。沿模块祖先链找所属子系统。仅能唯一确定子系统的文件交给该子系统负责人，不据此自动认领服务。
- 同仓按责任模块或子系统分别生成[整改计划](./35-proto-source-remediation-and-plan-apply-governance-adr.md)。生成、查重、审批和核销均按产品、版本、治理仓、波次和责任元素分组。P1 尚无版本维度时按产品执行。按责任元素实时校验权限，禁止通过共享仓审批其他组的文件。`contract_admin` 保留管理权限。
- 多个候选无法消歧的文件进入归属缺口清单，人工裁决后重新生成，不阻断其他文件。整改绑定本次分支和提交，引用或归属变化后旧审批不得复用。固定 Tag 仅给出诊断，不派发分支修改任务。

### D2 共享物理缓存，分别维护治理记录

`codes/` 下按仓库物理路径复用 Git 对象。P1 按产品和平台仓 ID 对齐，P2 再加入产品版本。手动同步、[定时巡检](../../internal/server/gitclient/scheduler.go)、单仓重试和 `SyncExistingRepoOwnershipFromPlatform` 共用 D1 口径。跨产品共享时新建各自记录，禁止原地改写另一产品记录的 `product_id`。

只有完整读取目标产品的架构树后才能判定解绑。移除最后一个绑定时，仅停用该产品下的对应记录。平台仓全局停用时，各产品都停止同步该仓。两种情况都将旧产物移出下一次编译输入，成功发布时清除不再提供的文件和服务。重新挂树时复用同范围的治理记录，保留人工禁用设置，重新计算采集输入。

### D3 契约按产品和版本隔离，架构按产品共享

每个 `(product_id, version_id)` 对应一个独立的契约池。一个产品可以并行拥有 `DEFAULT`、`RELEASE`、`DEV` 等池。同池的流水线写任务互斥，不同池可并行。物理 Git 仓的锁仍跨产品、版本共享。

| 范围 | 读写边界 |
| --- | --- |
| 产品 | 共享逻辑架构树、`ArchProcess`、服务认领、模块绑定和依赖主拓扑。非默认版本只展示本池匹配结果，禁止自动改写共享拓扑。 |
| 治理与导出 | 治理规则、仓库启停、清洗、目录碰撞检测、文件归属、导入裁决、R4 基座产物与整改计划按池隔离。相同仓、路径在两个池中可以取不同内容。 |
| 流水线与查询 | 四阶段锁、任务、重试、进度事件、源码、描述集、文档、搜索、影响分析与解码缓存均携带池标识。按 ID 读取时也校验归属。跨版本 Diff 仅比较同产品两个不同池当前生效的契约。 |
| 定时同步、Webhook 与 MR | 仅调度活跃版本。按平台仓和引用名称、类型匹配各池。目标或回退分支新建、推进、删除时重新解析优先级。MR 门禁按目标分支找到对应池，逐池检查并汇总，未匹配时明确标示。按池和仓合并重复通知，执行时重新读取引用，避免晚到事件把契约改回旧提交。 |
| CI、黄金用例与重放 | CI 凭据限定产品，门禁结果按池区分。黄金用例及其原始期望值仍按产品和原权限管理。执行时校验目标版本，记录实际采用的池。候选与当前契约的破坏性差异在替换前检查。 |
| Agent | `bound_version_id` 为空才取本产品默认版本，只可显式绑定同产品活跃版本。同一 Agent 上的 CSG 租户共用版本，端点寻址与单机排他租约沿用 ADR-37。 |

### D4 精确读取 Git 引用

- `CACHE_ONLY` 始终离线，只读已有引用和对象。私有 Ref 拉取权限与工作树写权限分开，默认关闭。仅显式允许网络拉取且满足 ADR-26 两层锁与部署前提时，才可写入 Git 对象库及 `refs/contract/heads/*` 或 `refs/contract/tags/*`。禁止 `checkout`，不改已有工作树、索引和 `refs/remotes/origin/*`。
- 对远端按类型精确查找 `refs/heads/<branch>` 或 `refs/tags/<tag>`，本地只读对应类型的缓存引用。禁用底层隐式 `master → main`，需要时将 `main` 显式列入回退链。带注释 Tag 解引用到提交，拒绝不能解析为提交的引用。
- 在物理仓锁保护下固定提交 SHA。拉取持独占锁，对象读取持共享锁。后续 `ls-tree` 和 `cat-file` 按固定提交及其对象读取，即使另一任务更新同名引用，也不能改变本次输入。

### D5 分支解析与发布条件

版本的必需仓为 D1 集合扣除明确停用和排除的仓。操作员选中的子集只限定本次采集工作量，不能缩小发布校验范围。`CACHE_ONLY` 的“最新”限于本地可见引用，显示缓存来源和提交时间。允许联网时精确查询远端当前引用，即使本地有同名引用也需检查更新。

| 情况 | 采集和发布行为 |
| --- | --- |
| 单仓排除 | 不采集，不沿用该仓旧文件，整池仍须通过依赖闭包检查。 |
| 单仓固定分支或 Tag | 仅解析指定引用，缺失时阻断。关键仓可用固定分支关闭自动回退。 |
| 无覆写 | 先取 `target_branch`，仅在远端确认不存在时依次尝试 `fallback_branches`。空链或全部缺失时阻断。 |
| 仅本地缺缓存 | 标记 `NO_LOCAL_CACHE`，阻断发布，不推断远端缺分支。同一分支的远端跟踪引用和私有引用不一致时报告冲突，通过在线刷新或平台同步解决，禁止按提交时间猜测分支头。 |
| 鉴权失败、超时、网络错误或对象损坏 | 记录失败原因并阻断，禁止以回退或上次采集结果代替。 |
| 已成功扫描，白名单内无 `.proto` | 记为 `NO_PROTO`，按空输入处理。包括此前有文件而本次全部删除的情况，继续检查依赖及服务删除带来的破坏性变更。 |
| 清洗失败、缺依赖、编译失败或审批未通过 | 展示涉及的仓和原因，保留当前契约。待审批、预览及部分成功均不改变生效结果。 |

[同步任务](../../internal/server/gitclient/platform_sync_job.go)分别统计 `NoCacheCount` 与 `FailedCount`，[现有编排器](../../internal/server/gitclient/pipeline_orchestrator.go)在同步返回空错误时就会继续。实施时需逐仓核对完整性，不能只判断 `error`、`COMPLETED` 或成功仓数。

阶段 ① 的工作清单记录每仓请求引用、尝试顺序、实际引用类型和名称、`resolved_branch`、`resolved_commit`、`branch_resolution_source`（`OVERRIDE`、`TARGET`、`FALLBACK`）及原因。预览、单仓同步、重试、Webhook 和 MR 合入共用解析器。成功发布后只保留当前清单，失败记录只留排障摘要。

### D6 当前产品统计与拉取范围一致

P0 先将标题、按钮、提示和空态改为“当前产品”，`PlatformActiveTotal` 与服务组筛选沿用当前同步任务的产品范围，移除全平台未归属告警。P1 选仓和统计同时切到 D1，子系统筛选取自当前产品的绑定关系。P2 再按选定版本展示台账、最近任务与进度。区分“树上活跃仓数”和“本次拉取仓数”，后者只统计启用同步、通过治理规则且符合本次筛选条件的仓。

### D7 同一产品版本整套替换，只留一份

1. **准备。** 在池锁内读取当前生效指纹。把仓集合、分支策略、实际引用与 SHA、治理配置、导入裁决及编译工具版本纳入输入指纹。暂存区与生效目录隔离，阶段 ①～③ 不改写生效的文件、导入裁决或解码池。
2. **重试和续跑。** 单仓重试只补齐当前候选。未变仓仅在提交与相关配置相同时复用输入。重跑阶段 ③、④ 或确认预览时检查池标识、清单完整性及指纹。仓集合、引用或配置变化时，拒绝沿用过期结果，返回 `409` 并提示从受影响的最早阶段重跑。没有完整候选时禁止从旧目录拼接发布。
3. **校验。** 阶段 ④ 可按受影响的 Bundle 增量编译，必须对最终全集做依赖、重名、破坏性变更和解码试加载检查。预览、审批仅绑定本次输入和当前生效指纹。每池至多一个临时候选，等待人工确认时释放写锁。替换、取消、失败或超时后清理。自动发布和人工确认均在切换前持锁复核分支头、配置和审批，过期时拒绝生效。
4. **切换。** 在池锁内以数据库事务一次替换该池的源码、描述集、方法、文档索引、依赖和当前清单，校验写入前的生效指纹未变。失败则撤销本次写入。事务提交前继续对外提供当前契约，首次发布失败时显示“尚未发布”。整套输入确认为空且通过删除检查时，发布空集合，移除已消失的服务。
5. **恢复与清理。** 数据库中已提交的当前内容为准。目录和内存解码器标注相同指纹，切换时原子替换各自入口。读取发现不一致时等待重载或明确返回暂不可用。提交后进程中断，从数据库重建同一份内容，幂等清除失效目录和临时文件。重复发布相同输入不增加修订。分支在运行中再次前进时合并触发下一轮，只取最新可见提交。

每池仅保留一套当前源码、清洗结果、依赖、描述集和解码数据。暂存区不提供历史访问。任务状态、字段级审计与门禁结论只保留必要的元数据和差异摘要，不记录旧正文、描述集或完整历史清单。共享 Git 对象由平台管理，契约清理不删除其他系统使用的引用或对象。

### D8 查看录制、重新解码和重放

| 操作 | 采用的数据和契约 |
| --- | --- |
| 查看录制 | 展示已经保存的原始报文、当时的解码结果及状态。原来未解码的仍标示未解码。无需加载旧描述集。 |
| 主动重新解码 | 对原报文使用指定产品版本当前生效的契约，省略版本取录制时所属版本的当前契约。旧数据缺版本时明确提示使用产品默认版本。只返回本次结果，取消[现有重解码](../../internal/server/recorder/anatomy.go)对原记录的覆盖。 |
| 重放、重新比对与 CI | 重放按目标 Agent 有效版本执行，显式目标与绑定冲突时拒绝。离线重新比对使用所选版本的当前契约。原报文、黄金用例期望值和历史执行结论保持独立。缺少所需方法或契约不兼容时明确报告，不能换池或判为通过。 |

录制开始时按参与 Agent 解析版本。没有生效契约时仍保存原始报文并标示未解码。重放和门禁开始时也只解析一次。任务仅在内存中持有已取得的解码器至结束，随后释放。新任务使用新生效结果。进程重启后若指纹已变化，禁止拼接两版解码结果，录制保留原报文并标示未解码，依赖原解码器的重放或检查须重新发起。禁止为任务恢复长期保存旧契约。

## 3. 否决方案

| 编号 | 备选方案 | 否决理由 |
| --- | --- | --- |
| R1 | 仅采集 `module.subdirectory` 下的文件 | 模块源码可能位于 `src/order/`，而契约位于仓顶层 `pg/`。只扫描前者会漏掉契约及其依赖。 |
| R2 | 在共享仓执行 `git checkout` 后扫描 | 切换工作树会干扰 `code-shield` 和 `code-archdoc` 的并发任务。 |
| R3 | 同一产品的所有版本共用一个契约池 | 特性分支发布会同时改变主干解码、黄金用例校验和 MR 门禁的基线。 |
| R4 | 为每个版本复制架构树与进程蓝图 | 同一模块的归属或进程绑定需要多次维护。契约并行发布只需隔离编译输入与发布结果。 |
| R5 | 每次发布永久保存一份 `ReleaseSnapshot` | 特性分支频繁变化，同一版本只消费最新成功结果。短时暂存与输入指纹已能防止半成品生效，无需提供同版本的历史重建。 |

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

由 `code-contract` 在 [`models/db.go`](../../models/db.go) 注册两张自有表，对平台架构和仓库只做软引用。`version_id` 指产品版本，`ProtoSchema.version` 和 `ProtoFileVersion.version` 仅作为当前内容的兼容修订号，不据此保留旧行。

| 模型与表 | 字段与约束 |
| --- | --- |
| `ProductVersion` · `contract_product_versions` | `id`、`product_id`、`version_code`、`name`、`target_branch`、`fallback_branches_json`、`is_default`、`status`、`active_fingerprint`、`published_at`、`current_manifest_json`。后三项仅在成功替换时更新，首次发布前为空。`(product_id, version_code)` 唯一。`status` 取 `ACTIVE` 或 `ARCHIVED`。 |
| `VersionRepoOverride` · `contract_version_repo_overrides` | `product_id`、`version_id`、`platform_repo_id`、`enabled`、`ref_type`、`branch_or_tag`。`(version_id, platform_repo_id)` 唯一。无记录时继承版本策略，`enabled=false` 表示显式排除，启用时必须指定 `BRANCH` 或 `TAG` 及其名称。 |

每个已初始化产品恰有一个活跃默认版本。`(product_id) WHERE is_default = true` 的唯一索引仅保证至多一个，创建、切换和归档还需在产品级数据库事务内保证至少一个。默认版本须先切换再归档。仍有显式绑定或任务运行的版本不可归档。

服务端按可信产品上下文校验版本、仓库和 Agent 的归属，写入覆写与实际执行时都校验 D1 范围。版本配置写操作沿用 `contract_admin` 权限并记录字段级差异审计。Agent 绑定保留 `SHARED` / `PRIVATE` 所有权校验及排他租约，越权返回 `403`，争抢租约返回 `409`。

### 4.3 既有表和运行时组件

正常契约池的产品与版本 ID 均为正值，禁止以空版本充当默认版本。列表、流水线和 CI 请求省略版本时，在入口解析一次默认版本。录制和重放按 D3 与 D8 解析。CI 触发重放时须校验所选版本与目标 Agent 一致。后续步骤均透传确定的 ID。

| 对象 | 迁移与约束 |
| --- | --- |
| `contract_git_repos` | P1 将 `uk_contract_git_repo_platform` 改为 `(COALESCE(product_id, 0), platform_repo_id)`。P2 将其改为 `(COALESCE(product_id, 0), version_id, platform_repo_id)`，同步将 `uk_contract_git_repo_name` 改为 `(COALESCE(product_id, 0), version_id, name)`。最后一次尝试结果与当前生效引用分开展示。 |
| `contract_git_proto_bundles`、`contract_proto_files` | `uk_contract_git_bundle_target` 改为池内 `target_schema_name` 唯一。文件经 `bundle_id`、`git_repo_id` 继承同一池，保留未删除文件的 `(bundle_id, file_path)` 唯一约束。 |
| `contract_proto_file_versions` | 清理旧内容后改为 `proto_file_id` 唯一。当前文件的 `latest_version_id` 指向唯一内容行。`version` 仍随正文变化递增，防止旧链接读到不同内容。候选另存于临时工作区，成功后在同一事务内更新正文、行号映射与提交，已移除文件不保留旧正文。 |
| `contract_proto_import_owners` | `uk_contract_import_owner_path` 改为池内 `logical_path` 唯一。人工裁决及引用的仓、Bundle 必须同池。ADR-28 R4 虚拟仓及其产物按池维护，禁止按保留仓 ID 跨池并入。 |
| `contract_proto_schemas`、`contract_proto_operations`、`contract_proto_doc_symbols` | 用池内 `name` 唯一替换 `uk_contract_proto_name_ver` 和 `uk_contract_proto_active_name`。`uk_contract_active_proto_op` 约束池内 `(service_name, operation)` 唯一。只写当前集合，待审候选不写入生效表，`pending_breaking_schema_id` 改由候选任务标识替代。变更的描述集使用新 ID，删除旧行时按[外键](../../models/db.go)清理旧方法和文档，在同池按服务与方法继承仍有效的忽略规则，更新 Bundle 和文件内容行上的描述集引用。 |
| `contract_proto_governance_configs` 与整改 | 配置按池隔离，目录碰撞检查仅在池内进行。扩展 `RemediationPlan` 的责任元素字段及 `uk_contract_rem_plan_ver`，按池、治理仓、波次、责任元素、计划序号唯一。审批材料与执行审计沿用 ADR-35。 |
| `ProtoSyncJob`、`ProtoPoolReconcileRun`、`ProtoPublishRun`、`ProtoPipelineRun` | 保存池标识、输入指纹、配置修订号和执行摘要。锁、进度、最近任务、确认及重试均按池校验。结束后不将任务明细用作契约存档。 |
| 聚合目录与 `DecoderRegistry` | 目录使用 `data/protos/products/<pid>/versions/<vid>/`。每池一份生效目录与解码器。临时目录按任务隔离，查询和清理均不得越过本池。 |
| `contract_agents`、录制与重放 | Agent 新增可空 `bound_version_id`。录制按 Agent 记录有效版本，重放记录目标版本和解码指纹。`RpcRecord.schema_id` 仅作当时的标识，旧 ID 不复用，缺少对应行仍可读取报文和已存结果。 |

### 4.4 存量升级与异常恢复

| 顺序 | 操作与检查 |
| --- | --- |
| 1. 预检 | 暂停流水线、定时同步与 Webhook 消费，排空写任务。核对树上绑定与现有仓的差集，列出重复键、无归属记录、未完成审批及待清理的旧内容。记录每产品当前生效的描述集哈希、服务方法数、导入归属和实际分支。为本次升级准备可恢复的临时数据库与目录备份。 |
| 2. P1 按树对齐 | 先升级[启动迁移](../../models/git_repo.go)和索引，阻止旧实例重建全局唯一约束。原产品仍有绑定时保留治理仓 ID，新增产品引用独立建档。无归属记录隔离，不通过仓名猜产品。原先仅靠 `subsystem_id` 转移仓记录的[测试](../../internal/server/gitclient/product_isolation_test.go)改为验证按树增减。 |
| 3. P2 回填 | 增加可空版本字段，每产品幂等创建 `DEFAULT`，逐仓保留实际分支，异构分支用覆写表达。先回填仓、Bundle、治理规则及导入裁决，再处理源码、已生效的描述集、方法和关联任务。按当前生效内容选取，严禁以最大修订号代替生效判断。无法确认对应源码的条目先核对或重采，不把待审内容当成已发布内容。 |
| 4. 切换与验证 | 只把核准的当前集合写入新表和新目录，验证目标唯一键、非空约束、跨表同池关系、文件指针与 R4 归属。逐池试加载并对照预检哈希、方法数及代表性报文。同步调整模型声明、[建索引逻辑](../../models/db.go)与读写路径。切换后重复启动，验证默认版本唯一及索引稳定。 |
| 5. 清理 | 校验通过后解除失效的待审指针，清理已替换的旧表、旧索引及旧目录，恢复写入。保留独立的录制、黄金用例、权限配置与审计数据。升级验证结束后清理临时备份，不对外提供旧契约入口。 |

**异常恢复边界。** 放开写入前校验失败，停止切换并恢复配套的数据库、目录和程序。启用多产品共享或多版本写入后，禁止直接启动会重建旧唯一索引的程序。暂停写入并在兼容新结构的程序上修复、重跑幂等迁移或重建当前目录。日常更新失败按 D7 处理。已成功替换后若需撤销源码变更，在 Git 修正目标分支并重新发布。

### 4.5 使用流程与接口约定

在契约入库、契约中心、源码浏览和整改页，将版本选择器放在产品选择器旁。URL 保留 `product_id` 和 `version_id`，切产品时清除旧版本选择并加载新产品默认版本。切换版本只改变视图，取消旧查询与事件订阅，运行中任务留在原池。显示“当前生效提交”和“最近尝试结果”，让用户能区分发布成功、更新失败和尚未发布。

管理员可从同产品版本复制分支策略、单仓覆写和治理配置，不复制契约、运行记录或 Agent 绑定。保存前校验所有仓仍在树内。支持批量选择继承、固定分支、固定 Tag、排除。提交前可预览目标、命中、回退原因、缺失引用和预计采集数量。预览不修改共享仓引用、治理状态或生效契约。

下表为目标接口，沿用 [`X-Product-Id` 或 `product_id`](../../handlers/product_context.go) 和现有授权。读请求用查询参数 `version_id`，新建任务用请求体 `version_id`。版本列表与跨版本比较沿用产品读权限，配置变更和联网预览限 `contract_admin`。按资源 ID 访问时从资源解析池，显式参数冲突时拒绝访问。D8 的重解码在校验原录制读取权限后，可另选同产品目标版本。已有任务的重试和确认始终使用原池，禁止随默认版本切换。

| 入口 | 请求与结果 |
| --- | --- |
| `GET /api/product-versions`、`POST /api/product-versions`、`PATCH /api/product-versions/:id` | 产品内查询、新建、修改。创建可带 `copy_from_version_id`。`is_default`、`status` 受 §4.2 约束。切换默认版本前显示受影响的未绑定 Agent。 |
| `GET /api/product-versions/:id/overrides`、`PUT /api/product-versions/:id/overrides` | 按 `platform_repo_id` 批量读写，`items[]` 内逐仓提交覆写，`inherit=true` 删除该仓覆写。未列出的仓不变，任一越界则整批拒绝。 |
| `POST /api/product-versions/:id/preview` | 接收 `cache_policy` 和可选的未保存覆写。返回 `items[]`、`blocking_count`、`input_fingerprint`。在线预览仅读远端引用，受 D4 联网权限限制。从预览发起同步时须先保存配置，并携带预览指纹校验一致性。 |
| `POST /api/git-repos/sync-all`、`POST /api/proto-pipeline/run` 与现有收敛、发布和确认接口 | 支持选择目标池，返回有效 `product_id`、`version_id` 与任务 ID。列表、摘要、详情和 SSE 透传同一范围。续跑引用原任务，输入过期返回 `409 RECONCILE_STALE`。 |
| `PUT /api/agents/:id`、`POST /api/rpc-records/:id/redecode` | Agent 传 `bound_version_id`，省略保持原值，`null` 恢复跟随默认。重解码可传 `version_id`，返回本次解码结果与实际选用版本，保留原有录制访问控制。 |
| `GET /api/product-versions/diff` | `left_version_id`、`right_version_id` 必填，校验同产品且版本不同。返回两侧当前指纹以及新增、删除和变更的服务与方法。任一侧未发布时提示缺少基线。 |

缺省版本兼容规则见 §4.3。非法参数返回 `400`，已授权产品内找不到资源或资源跨池返回 `404`，无操作权限返回 `403`，锁冲突、过期输入及归档冲突返回 `409`。无匹配契约时保留原始数据并返回可识别的失败原因。

[既有接口](../../handlers/routes.go)中，`GET /api/proto-files/:id/versions` 仅返回当前一项。内容接口只支持当前修订，`prev`、同文件历史 Diff 和已淘汰修订不再可用。移除契约管理页的历史激活与回滚，禁止通过单条激活、批量激活、停用或删除绕过整池发布。旧客户端请求已取消的历史操作时明确返回 `410`，不能把最新内容冒充指定旧修订。现行 HTTP 契约的变更在实施前同步到 `03-api`。

## 5. 分阶段实施与验收

本次只更新架构决策。以下为拟议里程碑。实施前按 `01-features` → `02-design` → `03-api` 与 `04-tasks` 补齐特性、设计、接口和任务，再按 TDD 落地。各阶段先验证再推进。多版本写入在全链路隔离验证完成后开放。

| 阶段 | 交付内容 | 验收场景 |
| --- | --- | --- |
| M70 · P0/P1 | 产品统计、按树入池、跨子系统整改 | A 的两个不同子系统与 B 的功能组共用同仓，`subsystem_id` 为空。每产品只采一次，按文件分派，歧义文件可见，跨组审批被拒绝。A 解绑不影响 B，空产品为零，仅有 `subsystem_id`、树外或已停用的仓均不入池。 |
| M71 · P2 | 版本配置、默认版本与升级 | 验证异构分支回填、默认版本并发切换、归档冲突和重复启动。模拟回填中断、读写切换前校验失败以及旧程序误启动，验证 §4.4 的恢复边界。 |
| M72 · P2 | 覆写、预览和多仓采集 | 覆盖 §4.1 三类命中、同名分支与 Tag、目标分支新建或删除、禁止隐式回退、本地缺缓存、鉴权失败、`NO_PROTO`。预览后分支变化时拒绝过期输入。 |
| M73 · P2 | 版本隔离、整池替换与清理 | 两池同名仓、同路径、同服务并行发布。验证 `a` 成功 → `b` 失败 → `c` 成功、首发失败、删除全部文件、部分重试、过期确认与提交后重启。重复更新后，每池仅一套生效数据，旧内容不可查询，临时区可回收。 |
| M74 · P2 | Agent 绑定、录制、重解码与重放 | 录制中发布新契约、换默认版本或改绑，运行中任务不混用解码器。旧描述集清理后仍能查看原报文，重新解码不改写原结果。跨产品绑定、越权、租约争抢及不兼容契约均有明确结果。 |
| M75 · P2 | 跨版本比较、CI、MR 与端到端验收 | 从预览到发布、搜索、整改、录制与回归逐池验证。切换页面无旧池事件，延迟通知不覆盖新提交。验证跨版本 Diff、门禁隔离及旧修订请求返回 `410`。 |

## 6. 评审结论

### 原有决策（Q1～Q4）

| 问题 | 结论 | 对应决策 |
| --- | --- | --- |
| Q1 平台库和业务仓如何入池 | 已人工确保所有代码仓绑定架构元素。统一按当前产品树入池，平台库复用已有绑定。取消仅靠 `subsystem_id` 入池的过渡方案。 | D1、D2、D6 |
| Q2 多仓分支不同如何解析 | 采纳目标分支、有序回退链及单仓分支或 Tag 覆写。关键仓可禁止回退，逐仓展示实际命中与提交。 | D4、D5 |
| Q3 哪些数据按版本隔离 | 采纳契约池按产品和版本隔离、架构与进程蓝图按产品共享的方案。Agent 可绑定版本。同版本只保留最新成功契约。 | D3、D7、D8 |
| Q4 谁维护产品版本 | 采纳选项 B。先由 `code-contract` 维护 `ProductVersion` 和 `VersionRepoOverride`。其他子系统确需统一版本视图时再评估上移 `code-bench`。 | §4.2 |

### 七项实施评审

| 评审问题 | 本次结论 | 验收 |
| --- | --- | --- |
| 1. 同仓跨子系统 | 按树选仓，按文件确定整改责任，歧义单列。 | M70 |
| 2. 部分采集或解析失败 | 必需仓失败则整池不切换，重试和续跑校验完整输入。 | M72、M73 |
| 3. 版本与发布结果 | 每版本仅一份当前契约，分支推进或改绑后成功替换，无历史发布实体。 | M73 |
| 4. 原录制与重新解码 | 保存录制事实，按所选版本的最新契约临时重解码。 | M74 |
| 5. 隔离范围 | D3 覆盖各类生产者与消费者，明确产品共享及池内独立的资产。 | M73～M75 |
| 6. 前端与接口 | §4.5 统一版本选择、配置复制、批量覆写、预览及旧接口处理。 | M71、M72、M75 |
| 7. 升级与恢复 | §4.4 将迁移失败恢复与日常契约更新分开处理。 | M71、M73 |

## 7. 已知取舍

- **同版本无法复现旧契约。** 保留原始报文和已存结果可以查看当时的事实。若最新契约已经删除某个方法，重新解码或比对可能失败。
- **单仓故障会延迟整个版本更新。** 其他版本独立运行。界面展示阻断仓、具体原因和当前生效时间，修复后按 D7 重试。
- **离线模式只能看到本地状态。** 平台同步器需预置所需的引用与对象。未查远端时不得宣称与远端最新提交一致。
- **共享架构树先于分支演进。** 特性版本独有仓可在其他版本显式排除。版本归档后停止同步、释放常驻解码器，只保留该版本最后一份成功契约。
