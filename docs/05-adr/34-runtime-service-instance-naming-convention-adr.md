# ADR-34：现网「服务名-实例名」命名规范、四级契约撮合、多实例治理与 Demo 重构架构决策

- **文档编号**：`34-runtime-service-instance-naming-convention-adr.md`
- **文档版本**：v1.1.0
- **日期**：`2026-12-05`
- **决策状态**：`Partially Superseded`
- **条款调整**　保留服务短名匹配规则。多包同名冲突的供给线索消歧见 [ADR-38](./38-proto-ownership-materialization-and-automated-topology-adr.md)。
- **关联交付记录**　[M52](../04-tasks/02-archive/07-m46-m52-replay.md#m52)
- **关联特性**：`F-02`（物理进程蓝图与模块服务契约）、`F-05`（实测调用拓扑还原与一致性验证）、`F-12`（同构重放编排）、`F-14`（字段级 Diff 与忽略规则）、`F-18`（活体参考文档与契约认领）、`F-26`（MR 破坏性变更与影响面分析）、`F-27`（CI 门禁与合规审计）、`F-33`（CSG 现网服务自动发现）、`F-34`（CSG 三模仿真测试）
- **关联设计**：[`01-system-architecture.md`](../02-design/01-system-architecture.md)、[`03-architecture-elements-and-topology.md`](../02-design/03-architecture-elements-and-topology.md)、[`04-control-plane-and-web-console.md`](../02-design/04-control-plane-and-web-console.md)、[`05-database-schema.md`](../02-design/05-database-schema.md)、[`01-http-api-contract.md`](../03-api/01-http-api-contract.md)
- **演进关系**：
  - **演进 [`ADR-16`](./16-multi-implementation-service-contract-adr.md)**：将多实现自定义运行期发布名公式由“前缀派生（`{impl_key}_{Service}`）”校准为现网实证的“**`<服务名>-<实例名>`**”，维持单模块不重复实现同一契约（`UNIQUE(contract_id, module_id)`），并在架构收件箱中补齐同契约多实例自动聚合成组与原子归并闭环；
  - **修正 [`ADR-21`](./21-csg-aware-agent-service-discovery-and-replay-mock-adr.md) §3.3**：明确线网 64B 服务名连字符 `-` 的真实语义为 **`<服务名>-<实例名>`**（前段为契约服务名、后段为实例名），修正早期将前后段理解倒置为 `<ClassName>-<svrName>`（如 `OrderServiceImpl-OrderService`）的设计假设；
  - **演进 [`ADR-24`](./24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md)**：将统一契约目录的撮合引擎升级为结构化**四级 `.pb` 自动撮合**（含无 package 短名全局唯一直接 `EXACT` 自动确认与纳管同步撮合），并为架构收件箱引入**同契约多实例 (`MULTI_INSTANCE_CONTRACT`)** 聚合治理分支；
  - **补充 [`ADR-31`](./31-rpc-replay-end-to-end-audit-and-production-readiness-adr.md)**：修复重放合规审计（F-27）与 CSG 下游编排在 `DISPATCH` 多实现契约下的运行期实例名展开漏判。

### 修订记录

| 版本 | 日期 | 修订说明 |
| :--- | :--- | :--- |
| v0.1.0 | 2026-12-05 | 初稿：完成 `<服务名>-<实例名>` 现网命名模式分析、10 项全链路代码缺陷审计及分期重构设计，提出 3 项待拍板开放问题。 |
| **v1.0.0** | **2026-12-05** | **评审拍板定稿与全链路架构检视修订**：<br>1. **拍板无 package 短名直接 `EXACT` 自动确认**（Tier 1c）：确立现网主形态 `<ShortServiceName>-<InstanceName>`，当全库 `.pb` 短名唯一命中时直接自动确认写入 `proto_service_name`；同步增加多包同名短名冲突护栏与 `proto_conflict_candidates`；<br>2. **解码器同步补齐短名零配置回退**：`CompiledRegistry` 新增 `ShortOperations` 与 `AmbiguousShortOps` 隔离池，支持无 package 短名直录零配置 JSON 解码与四级 `ServiceIgnorePaths` 继承；<br>3. **拍板单模块单实例约束**：确认单一 `Module` 不会同时提供同一服务的多个实例，严格维持 `ADR-16` 的 `UNIQUE(contract_id, module_id)`；<br>4. **拍板零历史包袱干净切换**：系统尚未正式上线、发版前执行 `make reset-db`，明确不做存量兼容垫片与数据迁移，彻底清除下划线前缀与倒序启发逻辑；<br>5. **补全 `Enroll` 纳管同步撮合**（消除 `G-11` 瞬态无契约空窗）；<br>6. **补全 `NoiseMatcher` 裸名对 `<服务名>-<实例名>` 的规则匹配**（修复 `G-12`）；<br>7. **补全 `ContractResolver` 短名契约回退索引**（确保新上线短名多实例可落入 `IMPL_UNRESOLVED`）；<br>8. **补充 `claim-multi-instance` 错误码矩阵与拓扑图短名实例标签表达**；<br>9. **Demo 默认全量切换为现网短名主形态**（`OrderService-OrderService` / `PaymentService-Alipay` 等，保留 `--service-name` 覆写支持）。 |
| **v1.1.0** | **2026-12-05** | **全仓 `ServiceName` 逐文件拉网审计补遗**：<br>基于对全仓全部 Go 后端与前端 TS/TSX 文件的逐一排查，补齐新发现的 5 项遗漏（`G-13` ~ `G-17`）：治理大盘资产健康分（`overview.go`）、描述集台账池统计与 `/api/proto-services` 目录（`proto_handler.go`）、控制面噪音 SQL 过滤（`BuildNoiseSQLFilter`）、跨工作台 3 处深链断链（`ServiceReferenceDocView.tsx` ➔ `golden_suite_handler.go`/`rpc_record_handler.go`、`ModuleContractDetailPane.tsx` ➔ `/schemas`），以及跨进程重放兼容校验与重放明细检索（`compatibility.go` / `scheduler.go`），并增补 §6.4 全仓已核验安全链路清单。 |

---

## 1. 背景、现网命名事实与问题复盘

### 1.1 现网真实命名事实

根据现网环境及研发团队确认的一手运行期约定，CROS RPC / CSG 控制面实际采集到的服务名称遵循**`<服务名>-<实例名>`** 的结构化命名模式：以首个连字符 `-` 为界，**`-` 之前为契约服务名，`-` 之后为运行期实例名**；且**现网生产环境主形态为无 package 前缀的短服务名**，同时部分场景也会使用带 package 的全限定名：

| 业务形态 | 契约服务名（`.proto` / LIB 定义） | 现网采集到的运行期服务名（`<服务名>-<实例名>`） | 语义说明 |
| :--- | :--- | :--- | :--- |
| **普通单实例（默认短名·现网主形态）** | `demo.account.AccountService` | `AccountService-AccountService` | 单实例部署且使用无 package 短名，实例名默认回填短服务名 `AccountService` |
| **普通单实例（定制实例·现网主形态）** | `demo.account.AccountService` | `AccountService-LocalAccountService` | 单实例采用本地/定制实现名 `LocalAccountService` |
| **多实例（多渠道实现·现网主形态）** | `demo.payment.PaymentService` | `PaymentService-WeChat`<br>`PaymentService-Alipay` | 同一 `PaymentService` 接口存在多种实例，通过 `-<实例名>` 清晰区分 |
| **带 package 全限定名（兼容形态）** | `demo.payment.PaymentService` | `demo.payment.PaymentService-WeChat`<br>`demo.account.AccountService-LocalAccountService` | 保留完整 `{package}.{service}` 前缀的显式命名形态 |
| **DOPRA 31B 截断边界形态** | `pkg.EquipmentDataCollectTrafficService` | `EquipmentDataCollectTrafficServ-EquipmentDataCollectTrafficServ` | 受 DOPRA 历史 31B 段截断影响的服务名 |
| **带运行期 PID 后缀** | `demo.foo.FooService` | `FooService-0-52341` | 末尾 `-<数字实例号>-<PID>` 需先行剥离 PID 后缀再切分 |

### 1.2 历史设计假设与现网错位复盘

回顾平台既有设计文档与 Demo 实现，共有三处结构性错位叠加导致了当前“现网有流量、雷达报裸奔、纸面报未上线”的割裂现象：

1. **ADR-16 v2.0 对自定义发布名的前缀假设**：[`16-multi-implementation-service-contract-adr.md`](16-multi-implementation-service-contract-adr.md) 假设多实现实例名以 `{impl_key}_{Service}` 前缀形式构造（例如 `DH_SyncService`、`ALIPAY_PaymentService`），前端 [`ModuleContractDetailPane.tsx`](../../frontend/src/pages/ArchitectureWorkbenchPage/ModuleContractDetailPane.tsx#L329-L338) 也以此公式辅助生成服务名；
2. **ADR-21 §3.3 对 `-` 前后段语义倒置**：[`21-csg-aware-agent-service-discovery-and-replay-mock-adr.md`](21-csg-aware-agent-service-discovery-and-replay-mock-adr.md) 与解码单测 [`csg_alias_test.go`](../../internal/server/decoder/csg_alias_test.go#L49-L55) 将 `-` 解析假设为 `<ClassName>-<svrName>`（前段为实现类、后段为服务名，如 `OrderServiceImpl-OrderService`），与现网真实的 **`<服务名>-<实例名>`** 恰好相反；
3. **Demo 集群与沙箱的“双标”失真**：
   - `sut-order`、`backend-account`、`backend-inventory` 在 Demo 中直接向 CSG `PUB` 了带包名但无 `-<实例名>` 后缀的裸契约名（如 `demo.account.AccountService`）；
   - `backend-payment` 则按早期前缀假设发布下划线名 `demo.payment.ALIPAY_PaymentService` 与 `demo.payment.WECHAT_PaymentService`（见 [`demo/pkg/payment/service.go`](../../demo/pkg/payment/service.go#L58-L61)）。
   - 结果在 `/proto-catalog`（契约认领与五态雷达）中出现典型的双面错位：**`demo.payment.ALIPAY_PaymentService` / `WECHAT_PaymentService` 显示「未匹配 .pb · 无契约在线」，而对应的 `demo.payment.PaymentService` 却显示「0 个实例 · 纸面未上线」**。

### 1.3 零现网历史包袱窗口（Clean Cutover，沿用 ADR-20 / ADR-33）

平台目前**尚未正式上线**，研发与验证流程每次发版均通过 `make reset-db` 重建数据库并清零历史记录。因此本 ADR 采取**彻底干净切换原则**：
- **不做存量数据迁移脚本或旧格式兼容垫片**（如 `ALIPAY_PaymentService` 下划线前缀或 `<ImplClass>-<Service>` 倒序启发兜底均予以彻底清除，避免多套语义长期并存产生误匹配）；
- 直接按新规范重写受影响单元测试、Demo 微服务与 `proto-sandbox` 播种数据。

---

## 2. 全链路现状代码缺陷审计矩阵

针对 `<服务名>-<实例名>` 模式对现有代码库执行端到端逐文件排查后，已确认 **17 处核心缺陷**（`G-01` ~ `G-17`，若直接接入现网命名而不修复，将出现撮合失败、解码失效、大盘健康分归零、误报越权、MR 漏报、噪音漏滤、深链断链与文档血缘断裂）：

| 编号 | 模块 / 链路 | 代码位置 | 现状缺陷 | 对 `<服务名>-<实例名>` 的直接影响 |
| :---: | :--- | :--- | :--- | :--- |
| **G-01** | **契约撮合引擎** | [`internal/server/topology/catalog.go`](../../internal/server/topology/catalog/catalog_radar.go#L1552-L1628) | `CorrelateCatalogServices` 的 Tier 1 未拆解 `-`；Tier 2 `matchHeuristicProtoService` 先取 `tokens[last]`（实例名）再取 `tokens[0]`，且无 package 短名唯一命中仅能写建议、无法自动确认 | `PaymentService-WeChat`、`AccountService-LocalAccountService` 无法自动确认 `.pb`；`AccountService-LocalAccountService` **Tier 1/2 全部 MISS** |
| **G-02** | **现网发现实时匹配** | [`internal/server/discovery/live_cache.go`](../../internal/server/discovery/live_cache.go#L893-L898) | 未入库服务仅拿完整运行期名直查 `protoOpsByName` | `/discovery` 工作台中所有 `<服务名>-<实例名>` 未纳管服务均显示「未匹配 .pb」 |
| **G-03** | **动态解码器** | [`internal/server/decoder/registry.go`](../../internal/server/decoder/registry.go#L1725-L1767) | `LookupOperation` 仅查 `Operations` 与数据库加载的 `ServiceAliases`，无结构化前缀回退与短名索引 | 在「发现即直录（零建模直录）」路径下，未经过人工撮合落库的 `PaymentService-WeChat` 等报文全部退化为 `NO_SCHEMA_RAW_HEX` |
| **G-04** | **架构收件箱与多实现拆分** | [`internal/server/topology/inbox.go`](../../internal/server/topology/governance/inbox.go#L199-L226)<br>[`internal/server/topology/claim.go`](../../internal/server/topology/governance/claim.go#L290-L515) | `MULTI_HOST` 仅认「同一 `service_name` 落在多个 `ArchProcess`」；`SplitMultiImpl` 仅拆单条同名服务 | `PaymentService-WeChat` 与 `PaymentService-Alipay` 是两条不同 `ModuleService` 行，收件箱视为两个互不相关的孤儿，**无法识别为同契约多实例族并一步共建 `ServiceContract`** |
| **G-05** | **目标模块解析器** | [`internal/server/topology/contract_resolver.go`](../../internal/server/topology/graph/contract_resolver.go#L93-L200) | 将所有服务的 `ProtoServiceName` 写入 `aliasedImplMap` / `exclusiveMap`（先到先得）；Tier 2 仅按完整名查 `contracts` | 多实例共享同一 `ProtoServiceName` 时会相互覆盖别名表；现网新上线未登记短名实例（如 `PaymentService-UnionPay`）也无法识别归属契约 `IMPL_UNRESOLVED` |
| **G-06** | **重放合规审计 (F-27)** | [`internal/server/topology/consistency.go`](../../internal/server/topology/graph/consistency.go#L757-L768) | 当 `dep.Contract != nil` 时，只把 `dep.Contract.ServiceName` 加入 `allowedServices`，**未展开契约下各实现的运行期 `ServiceName`** | 声明了 `DISPATCH` 依赖 `PaymentService` 的订单服务，重放调用 `PaymentService-WeChat` 时会被 F-27 **误报越权 `VIOLATION`** |
| **G-07** | **重放 CSG 下游编排** | [`internal/server/diff/csg_exec.go`](../../internal/server/diff/csg_exec.go#L110-L120) | `PUB_STUB` / `MOCK_SERVER` 提取静态下游服务列表时，`dep.Contract != nil` 仅加入 `Contract.ServiceName` | 遗漏向 CSG 注册/沙箱注入各实现真实运行期服务名（`PaymentService-Alipay` / `PaymentService-WeChat`） |
| **G-08** | **MR 破坏性变更影响面** | [`internal/server/decoder/breaking.go`](../../internal/server/decoder/breaking.go#L866-L879) | `FindAffectedDependents` 仅执行 `WHERE service_name IN ?`，漏查 `proto_service_name`（对比 [`mr_runner.go`](../../internal/server/gitclient/mrgate/mr_runner.go#L1379) 已查 `proto_service_name`） | 独占服务按 `AccountService-AccountService` 登记后，修改 `account.proto` 破坏性字段将**漏报服务提供方与直接消费方模块** |
| **G-09** | **活体参考文档与血缘** | [`internal/server/protodoc/extractor_service.go`](../../internal/server/protodoc/extractor_service.go#L87-L110)<br>[`extractor_service.go`](../../internal/server/protodoc/extractor_service.go#L1265-L1275) | `resolveSubsystemMap` 与 `ResolveServiceLineage` 均仅关联 `ms.service_name`，未关联 `ms.proto_service_name` | 单实例服务按 `<服务名>-<实例名>` 认领后，活体文档树丢失子系统归属、血缘卡片显示「未认领」且看不到现网实例清单 |
| **G-10** | **可认领目录、覆盖率与前端公式** | [`catalog.go`](../../internal/server/topology/catalog/catalog_radar.go#L84-L89)<br>[`catalog.go`](../../internal/server/topology/catalog/catalog_radar.go#L1270-L1285)<br>[`ModuleContractDetailPane.tsx`](../../frontend/src/pages/ArchitectureWorkbenchPage/ModuleContractDetailPane.tsx#L329-L338) | `ListClaimableProtoServices` 未汇总 `ProtoServiceName` 映射服务；`lookupCatalogServiceCoverage` 先查 `ProtoServiceName` 后查 `ServiceName`；前端默认公式为 `${implKey}_${Service}` | 可认领目录状态失真；多实例下单个实例的黄金覆盖率可能串扰给同契约其他实例；前端继续引导用户生成下划线前缀名 |
| **G-11** | **`Enroll` 纳管同步撮合空窗** | [`internal/server/discovery/enroll.go`](../../internal/server/discovery/enroll.go#L502-L520) | `Enroll` 仅比对 `contractByName[cleanSvc]`，对无 package 短名（如 `PaymentService-WeChat`）未在纳管时同步触发 `.pb` 撮合 | 纳管完成瞬间跳转目录/收件箱仍短暂显示「未匹配 .pb」，需额外等待或手动触发全量撮合 |
| **G-12** | **噪音规则裸名未命中实例后缀** | [`pkg/agentproto/noise_filter.go`](../../pkg/agentproto/noise_filter.go#L131-L162) | `NoiseMatcher.Match` 仅做整串大小写通配与 `-<instIdx>-<pid>` 剥离，当用户配置裸规则 `LogService` 时无法命中 `LogService-Local` | 现网配置噪音服务短名规则后仍漏过带 `-<实例名>` 的噪音调用 |
| **G-13** | **治理大盘契约认领率与健康分** | [`internal/server/dashboard/overview.go`](../../internal/server/dashboard/overview.go#L382-L425) | `activeServicesMap` 键为 `.pb` 全限定名，而 `claimedServicesMap` 仅写入 `ms.ServiceName`，漏写 `ms.ProtoServiceName` 与 `ServiceContract.ServiceName` | 切换短名后，大盘 `ClaimedRatio` 跌至 **`0%`**、`AssetSubScore` 归 **`0/30`**，全部已认领服务误报进 `TopOrphanServices` |
| **G-14** | **描述集台账池概览与 `/api/proto-services` 目录** | [`handlers/proto_handler.go`](../../handlers/proto_handler.go#L168-L177)<br>[`proto_handler.go`](../../handlers/proto_handler.go#L427-L436)<br>[`proto_handler.go`](../../handlers/proto_handler.go#L1164-L1168)<br>[`proto_handler.go`](../../handlers/proto_handler.go#L1232-L1247) | 4 处统计与认领查询仅按 `ms.service_name IN ?` 关联 `ProtoOperation.ServiceName`（且 `#L1165/#L1167` 漏了 `module_id IS NOT NULL`） | `/schemas` 顶部池概览与单 Schema 认领率全为 **`0%`**；`/api/proto-services` 列表 `is_claimed` 全为 `false`、`claimed_status` 筛选失效 |
| **G-15** | **控制面噪音 SQL 过滤口径撕裂** | [`internal/server/noise/rules.go`](../../internal/server/noise/rules.go#L185-L221) | `BuildNoiseSQLFilter` 未对无 `-` 无 `*` 裸服务名规则匹配 `split_part(service_name, '-', 1)` | 配置裸名规则 `LogService` 时，Agent `NoiseMatcher` 会丢弃 `LogService-Local`，但调用链分析列表 `HideNoise=true` 过滤不命中 |
| **G-16** | **跨工作台深链联动断链（3 处）** | [`ServiceReferenceDocView.tsx`](../../frontend/src/pages/ProtoSchemaWorkbenchPage/ServiceReferenceDocView.tsx#L504-L519)<br>[`golden_suite_handler.go`](../../handlers/golden_suite_handler.go#L55-L60)<br>[`rpc_record_handler.go`](../../handlers/rpc_record_handler.go#L129-L146)<br>[`ModuleContractDetailPane.tsx`](../../frontend/src/pages/ArchitectureWorkbenchPage/ModuleContractDetailPane.tsx#L1303) | 1. 活体文档跳 `/golden-suites?service_name=<.pb全名>`，后端按 `i.service_name = ?` 精确查，查不到短名条目；<br>2. 活体文档跳 `/call-chains?search=<.pb全名>`，后端按 `.pb` 全名 `ILIKE`，查不到无包名短名记录；<br>3. 架构元素点击独占服务跳 `/schemas?search=...` 时 `schemaSearchName` 漏掉 `svc.proto_service_name` | 三个高频生态联动入口跳转后均为空列表（0 条结果） |
| **G-17** | **跨进程重放兼容校验与重放明细检索** | [`internal/server/diff/compatibility.go`](../../internal/server/diff/compatibility.go#L101-L106)<br>[`internal/server/diff/scheduler.go`](../../internal/server/diff/scheduler.go#L901-L903) | `compatibility.go` 查 `provideMap[svc]` 未做 `StripCSGPIDSuffix` 回退；`ListReplayItems` 的 `service_name` 筛选仅精确等值 | 带 PID 后缀的旧录制跨进程重放可能误判未登记接口；按 `.pb` 全名筛选短名重放明细返回空 |

---

## 3. 核心架构决策矩阵 (Decisions)

| 编号 | 决策领域 | 选定方案 | 核心依据与收益 |
| :---: | :--- | :--- | :--- |
| **D1** | **Protobuf 语法不变量与三层正交身份** | 利用 `.proto` 包名/服务名严格只含 `[A-Za-z0-9._]`、**绝不含 `-`** 的语法铁律，以剥离 PID 后缀后的**首个 `-`** 切分出运行期规范名（`ServiceName`）、契约基名（`BaseServiceName`）与实例标识（`InstanceName`） | 即使 `<实例名>` 内部再带 `-`（如 `WeChat-CN`、`Local-01`），切分依然 100% 无歧义 |
| **D2** | **零冗余列持久化策略** | `contract_module_services.service_name` 恒存线网归一化名（`<服务名>-<实例名>`）；**不新增 `instance_name` 数据库列**，由统一纯函数 `ParseRuntimeServiceName` 在 DTO 层确定性派生 | 杜绝 DB 双写漂移，100% 保持线网采集、CSG 寻址、Mock 匹配与黄金用例键一致性，且天然豁免 `ADR-16` A-09 跨进程互斥 |
| **D3** | **精准四级 `.pb` 自动撮合 + 短名直认 + 同步落定** | 升级为 `Tier 1a 全名直中 (EXACT)` ➔ `Tier 1b 全限定前缀直中 (EXACT)` ➔ **`Tier 1c 无 package 短名全库唯一直中 (EXACT)`** ➔ `Tier 2 31B 截断前缀唯一匹配 (SUGGESTED)` ➔ `Tier 3 方法指纹 ≥80% (SUGGESTED)`；多包同名短名冲突严禁盲选并透出 `proto_conflict_candidates`；`Enroll` 末尾同步执行轻撮合 | 覆盖现网主流短名（`PaymentService-WeChat` / `AccountService-LocalAccountService`）纳管即自动落定 `.pb`，消除假无契约在线与瞬态空窗 |
| **D4** | **解码器零配置全限定与短名双回退** | `CompiledRegistry` 新增 `ShortOperations`（全局唯一短名索引）与 `AmbiguousShortOps`（多包同名隔离集合）；`LookupOperation` 在 DB `ServiceAliases` 之后支持全限定前缀与安全短名双回退；`ServiceIgnorePaths` 四级继承 | 零建模「一键直录」时，无 package 短名与带包名报文均可即时 JSON 解码，多包同名冲突绝不误解 |
| **D5** | **单模块单实例与多实例分级治理** | 确认**单模块不会提供同服务多实例**，严格保持 `ADR-16` 的 `UNIQUE(contract_id, module_id)` 约束；单实例默认走 `EXCLUSIVE`；同契约多实例族在收件箱自动聚合成 `MULTI_INSTANCE_CONTRACT` 组，经 `POST /api/arch/services/claim-multi-instance` 原地无损共建/增量归并；同名多宿主保留 `MULTI_HOST` | 兼顾普通单实例极简建模与多实例渠道平滑收敛，且保持历史 `service_id` 不变 |
| **D6** | **全链路语义对齐与缺陷清零** | 同步修复 `ContractResolver`（含短名契约索引）、F-27 合规审计、`csg_exec`、`FindAffectedDependents`、活体文档血缘、可认领目录、黄金覆盖顺序与 `NoiseMatcher` 裸名匹配 | 打通“发现 → 降噪 → 解码 → 认领 → 拓扑 → 回归 → MR 门禁 → 文档”全生命周期一致性 |
| **D7** | **前端实例分层视觉表达** | 统一契约目录与现网发现页主展示「契约基名 + `[实例徽章]`」（副行/悬浮显示线网全名）；提供「按 `.pb` 契约分组」视图切换与多包冲突候选一键确认；架构表单快捷公式默认为 `${shortServiceName}-${implKey}`（支持可选全名）并实时校验 `≤ 63B` | 契合现网短名习惯，单行内直观分辨契约与实例归属 |
| **D8** | **Demo 与沙箱全量切至现网短名主形态** | 全部 5 个 Demo 服务与 `proto-sandbox` 种子默认切换为现网短名 `<ShortServiceName>-<InstanceName>`（`OrderService-OrderService`、`AccountService-AccountService` / `--instance=LocalAccountService`、`PaymentService-Alipay/WeChat` 等），保留 `--service-name` CLI 覆写能力 | 本地靶场与 E2E 测试 100% 复刻现网生产形态 |
| **D9** | **零历史包袱干净切换** | 依托发版前 `make reset-db` 窗口，不编写存量迁移脚本、彻底删除下划线前缀公式与 `<ImplClass>-<Service>` 历史倒序猜测逻辑，重写相关单测 | 避免双语义并存引发回归复杂性与隐性误匹配 |

---

## 4. 三层正交身份模型与统一解析原语

### 4.1 三层身份正交职责

```mermaid
flowchart LR
    RAW["线网 64B 原始服务名<br/>PaymentService-WeChat<br/>（或 demo.payment.PaymentService-WeChat / FooService-0-52341）"] --> NORM["1. 运行期规范名 (ServiceName)<br/>剥离末尾 PID 后缀<br/>PaymentService-WeChat"]
    NORM --> BASE["2. 契约服务基名 (BaseServiceName)<br/>首个 '-' 之前（严格不含 '-'）<br/>PaymentService（或 demo.payment.PaymentService）"]
    NORM --> INST["3. 运行期实例标识 (InstanceName)<br/>首个 '-' 之后（允许含 '-'）<br/>WeChat"]

    NORM -. "唯一标识" .-> RT["CSG PUB/SUB · CROS 报文头<br/>ServicePlacement · ProcessDependency<br/>ScopedMockMatcher · GoldenSuiteItem"]
    BASE -. "自动对齐" .-> PB["ProtoOperation (.pb 解码)<br/>ServiceContract (多实现契约)<br/>MR 破坏性影响面 · 活体文档血缘"]
    INST -. "派生展示与预填" .-> GOV["UI 实例徽章 · Contract 分组视图<br/>ServiceContract.ImplKey 缺省值<br/>同契约多实例隔离标识"]
```

### 4.2 统一解析原语设计（`ParseRuntimeServiceName`）

在 [`pkg/agentproto`](../../pkg/agentproto/) 定义纯标准库、无 DB 依赖的解析原语，供 Agent（含 `NoiseMatcher`）与 `internal/server/{discovery,decoder,topology,protodoc,diff}` 全栈复用：

```go
// ParsedServiceName 描述现网「<服务名>-<实例名>」运行期服务名的结构化拆解结果
type ParsedServiceName struct {
	Raw               string // 原始输入字符串
	Normalized        string // 剥离末尾 -<instIdx>-<pid> 中 PID 后的稳定运行期名
	BaseServiceName   string // 首个 '-' 之前（服务名部分，例如 PaymentService 或 demo.account.AccountService）
	ShortServiceName  string // BaseServiceName 最后一个 '.' 之后（例如 PaymentService 或 AccountService）
	InstanceName      string // 首个 '-' 之后（实例名部分，例如 LocalAccountService、WeChat、CN-01）
	HasInstanceSuffix bool   // 是否满足非空 BaseServiceName + '-' + 非空 InstanceName
	IsFullProtoFormat bool   // BaseServiceName 是否包含 '.'（即符合 {package}.{service} 形态）
	IsDefaultInstance bool   // InstanceName 是否忽略大小写等于 ShortServiceName（如 AccountService-AccountService）
}
```

**解析算法不变量**：
1. **空白裁剪**：`trimmed := strings.TrimSpace(raw)`，空串直接返回零值结构体；
2. **PID 剥离**：先执行既有的 `^(.+-\d+)-(\d+)$` 规则得到 `Normalized`（例如 `FooService-0-52341` ➔ `FooService-0`）；
3. **首个连字符切分**：查找 `idx := strings.IndexByte(Normalized, '-')`：
   - 若不存在 `-` 或首尾为空（`idx <= 0 || idx >= len(Normalized)-1`）：`HasInstanceSuffix = false`，`BaseServiceName = Normalized`，`InstanceName = ""`；
   - 若存在有效切分：`HasInstanceSuffix = true`，`BaseServiceName = Normalized[:idx]`，`InstanceName = Normalized[idx+1:]`；
4. **短名与默认实例判定**：
   - `ShortServiceName` 取 `BaseServiceName` 最后一个 `.` 之后子串（无 `.` 则等于 `BaseServiceName`）；
   - `IsFullProtoFormat = strings.Contains(BaseServiceName, ".")`（且首尾非 `.`、不含非法空白）；
   - `IsDefaultInstance = HasInstanceSuffix && strings.EqualFold(InstanceName, ShortServiceName)`。

### 4.3 存储约束与线网长度预算

- **不新增 DB 列**：`contract_module_services` 不增加冗余 `instance_name` 列；所有 API DTO（`UnifiedServiceCatalogDTO`、`DiscoveryLiveServiceDTO`、`InboxServiceItemDTO`、`ServiceImplementationDTO`）按需调用 `ParseRuntimeServiceName(ms.ServiceName)` 动态填充 `base_service_name`、`instance_name`、`is_default_instance`，确保 `service_name` 变更后零同步成本。
- **64B 线网硬约束**：CROS RPC 会话头 `ascServiceName[64]` 与 CSG `acServiceName[64]` 最大有效长度为 **63 字符 + `\0`**。保持 [`static_topology.go`](../../internal/server/topology/graph/static_topology.go#L57-L58) 与 [`service_contract.go`](../../internal/server/topology/governance/service_contract.go#L35) 的校验规则：
  - `ModuleService.ServiceName`：`^[A-Za-z0-9._-]{1,63}$`；
  - `ProtoServiceName`：`^[A-Za-z0-9._]{1,128}$`（`.pb` 契约名明确禁止 `-`）；
  - 现网主形态采用无 package 短名（如 `PaymentService-WeChat` 仅 21B、`AccountService-LocalAccountService` 仅 34B），从根源上避开 63B 截断；对历史超过 63B 被 DOPRA 截断为 31B+31B 的极长服务名，由 §5 Tier 2 前缀截断规则兜底。

---

## 5. 精准四级 `.pb` 自动撮合与解码器零配置回退

### 5.1 统一四级撮合算法（`CorrelateCatalogServices`、`Enroll` 与 `/discovery` 共用）

合并并升级 [`catalog.go`](../../internal/server/topology/catalog/catalog_radar.go#L1478-L1651)、[`live_cache.go`](../../internal/server/discovery/live_cache.go#L893-L898) 与 [`enroll.go`](../../internal/server/discovery/enroll.go#L502-L520) 的匹配逻辑，抽离统一的纯匹配函数：

| 级别 | 名称 | 匹配判定条件 | 置信度 & 写入策略 | 典型命中示例 |
| :---: | :--- | :--- | :--- | :--- |
| **Tier 1a** | **全名直中 (`EXACT`)** | `Parsed.Normalized` 精确命中已激活 `ProtoOperation.ServiceName` | `EXACT` ➔ **自动确认**写入 `proto_service_name` | `demo.account.AccountService` |
| **Tier 1b** | **全限定前缀直中 (`EXACT`)** | `Parsed.HasInstanceSuffix && Parsed.IsFullProtoFormat` 为真，且 `Parsed.BaseServiceName` 精确命中已激活 `ProtoOperation.ServiceName` | `EXACT` ➔ **自动确认**写入 `proto_service_name` 并触发解码器重载 | `demo.account.AccountService-LocalAccountService`<br>`demo.payment.PaymentService-WeChat` |
| **Tier 1c** | **无 package 短名唯一直中 (`EXACT` · 现网主路径)** | `!Parsed.IsFullProtoFormat` 时，用 `Parsed.BaseServiceName` 查询全库已激活 `ProtoOperation.ProtoService` 短名索引，**全局唯一命中（`len(matches) == 1`）** | `EXACT` ➔ **自动确认**写入 `proto_service_name` 并触发解码器重载 | `PaymentService-WeChat` ➔ `demo.payment.PaymentService`<br>`AccountService-LocalAccountService` ➔ `demo.account.AccountService`<br>`RPCMonitorService-RPCMonitorService` ➔ `swp.rpc.RPCMonitorService` |
| **冲突护栏** | **多包同名短名冲突处理** | `!Parsed.IsFullProtoFormat` 且 `len(matches) > 1`（例如同时存在 `v1.PaymentService` 与 `v2.PaymentService`） | **严禁盲选自动确认**；先在 `matches` 子集内按录制方法指纹（`>= 80%` 且唯一）输出 `proto_suggested_name`；仍不唯一则保持 `UNMATCHED` 并在目录返回 `proto_conflict_candidates: matches` 供人工一键择一确认 | `PaymentService-WeChat` 面临 `v1/v2` 双包冲突时待择一 |
| **Tier 2** | **31B 截断前缀启发 (`HEURISTIC`)** | 仅针对 `len(Parsed.BaseServiceName) == 31`（DOPRA 历史 31B 截断），按 `strings.HasPrefix(protoSvc, Parsed.BaseServiceName)` 查找已激活短名，**唯一命中**时生效（**彻底废除倒序 `InstanceName` 兜底**） | `HEURISTIC` ➔ 写入 `proto_suggested_name`（**待确认建议**） | `EquipmentDataCollectTrafficServ-EquipmentDataCollectTrafficServ` |
| **Tier 3** | **方法指纹 (`FINGERPRINT`)** | 已有录制 `RpcRecord.Operation` 集合覆盖某个已激活 `.pb` 服务接口数 `>= 80%` 且全局唯一 | `FINGERPRINT` ➔ 写入 `proto_suggested_name`（**待确认建议**） | 任意与 `.proto` 命名完全无关的自定义发布名 |

> **关键行为保证**：
> - **`Enroll` 纳管同步撮合（修复 `G-11`）**：[`enroll.go`](../../internal/server/discovery/enroll.go) 事务提交新建/更新未认领服务后，立即针对本次新建 `serviceIDs` 同步调用统一撮合（无需全表扫）；若存在 `EXACT` 命中则当场落定 `proto_service_name` 并触发 `decoder.Registry.Reload()`，确保纳管完成立即可见「已确认 `.pb`」且可即时解码；
> - **五态健康雷达覆盖同步**：`evaluateCatalogAndRadar` 中所有存在非 `RETIRED` 放置且通过 Tier 1a/1b/1c 落定 `proto_service_name` 的实例，均将其对应的 `.pb` 全名写入 `coveredProtoSvcs`，**彻底消除截图中“假无契约在线”与“假纸面未上线”双侧误报**；
> - **`/discovery` L0 实时展示**：未纳管阶段即复用同一撮合函数，实时标注「已匹配 (.pb) / 多包待择一 / 建议匹配 / 未匹配」。

### 5.2 解码器零配置结构化回退（`decoder.Registry`）

为支撑「发现即直录（零建模、未入库撮合直接抓取并解剖）」对现网无 package 短名报文（如 `PaymentService-WeChat`）的即时 JSON 解码，在 [`internal/server/decoder/registry.go`](../../internal/server/decoder/registry.go#L133-L143) 与 [`#L1725-L1767`](../../internal/server/decoder/registry.go#L1725-L1767) 进行如下升级：

1. **新增编译期短名安全索引（在 `Reload()` 构建）**：
   - `CompiledRegistry.ShortOperations map[string]*CompiledOperation`：键为 `protoService + ":" + operation`（如 `"PaymentService:AuthorizePay"`）；
   - `CompiledRegistry.AmbiguousShortOps map[string]bool`：构建时若发现两个不同包名（如 `v1.PaymentService` 与 `v2.PaymentService`）定义了同一 `protoService:operation`，**立即将该键标记为歧义并从 `ShortOperations` 中剔除**，杜绝跨包误解码。
2. **`LookupOperation(serviceName, operation)` 四层查找链**（严格维持 DB `ServiceAliases` 最高优先级）：
   1. **精确直查**：`compiled.Operations[serviceName + ":" + operation]`；
   2. **显式别名映射**：`compiled.ServiceAliases[serviceName]`（来自 DB `ProtoServiceName` 或 `ServiceContract`，多包同名冲突经人工确认后必走此路径精准消歧）；
   3. **PID 后缀归一化重试**：若 `stripDecoderPIDSuffix(serviceName)` 发生剥离，对归一化名重试步骤 1、2；
   4. **结构化前缀零配置回退（支持全限定与短名双分支）**：调用 `parsed := ParseRuntimeServiceName(serviceName)`：
      - 若 `parsed.IsFullProtoFormat`（带 package）：查 `compiled.Operations[parsed.BaseServiceName + ":" + operation]` 或 `compiled.ServiceAliases[parsed.BaseServiceName]`；
      - 若 `!parsed.IsFullProtoFormat`（无 package 短名，如 `PaymentService-WeChat` 或裸短名 `PaymentService`）：仅当 `!compiled.AmbiguousShortOps[parsed.BaseServiceName + ":" + operation]` 时，查 `compiled.ShortOperations[parsed.BaseServiceName + ":" + operation]`；
   - **Diff 忽略规则四级继承**：命中后克隆 `CompiledOperation` 并绑定当前 `serviceName`，`ServiceIgnorePaths` 按 **`ServiceIgnores[serviceName]` ➔ `ServiceIgnores[parsed.Normalized]` ➔ `ServiceIgnores[parsed.BaseServiceName]` ➔ `ServiceIgnores[op.ServiceName]`（`.pb` 全限定名）** 顺序解析，确保实例级自定义忽略规则不丢失，未单独配置时自动继承契约级默认忽略规则。

---

## 6. 单实例与多实例契约治理闭环及全链路修复规范

### 6.1 三类真实部署态的分级治理策略

结合「单一业务模块不会提供同一服务的多个实例」的业务前提，平台对现网部署态进行三类清晰分流：

| 部署态 | 现网观测样例 | 推荐模型形态 | 架构收件箱识别与约束 |
| :--- | :--- | :--- | :--- |
| **A. 单实例服务** | 仅存在 `AccountService-AccountService` 或仅存在 `AccountService-LocalAccountService` | **`EXCLUSIVE`**（`contract_id = NULL`，`proto_service_name = demo.account.AccountService`） | 归类 `UNCLAIMED`，直接批量认领进业务模块（如 `AccountCore`），**无需强制建 `CONTRACT_LIB`** |
| **B. 同契约多实例族**（不同模块提供不同实例） | `PaymentService-WeChat` 与 `PaymentService-Alipay` 同时在线 | **`MULTI_IMPL`**（归属 `ServiceContract(demo.payment.PaymentService)`，各实例 `is_custom_service_name = true`，`impl_key = WeChat / Alipay`） | 归类 **`MULTI_INSTANCE_CONTRACT`**，支持一键共建多实现契约或增量归入；**严格保持 `UNIQUE(contract_id, module_id)`（单模块禁止重复实现同一契约）** |
| **C. 同名多宿主** | 两个不同 `ArchProcess` 都发布完全相同的 `FooService-FooService` | 保留 ADR-24 `MULTI_HOST` | 合并误拆进程或按进程拆分同名共享 `ServiceContract` |

### 6.2 架构收件箱多实例聚合成组与原子归并接口

1. **收件箱 `GET /api/arch/inbox` 增量聚合（[`inbox.go`](../../internal/server/topology/governance/inbox.go)）**：
   - 在保留现有按 `ArchProcess` 分组的 `process_groups` 基础上，响应结构体新增 `contract_instance_groups: ContractInstanceGroupDTO[]` 与计数 `summary.multi_instance_count`；
   - **分组触发条件**（严格限权威 `SHARED + CONFIRMED` 环境 `ACTIVE` 放置）：
     - 同一已确认 `proto_service_name` 下存在 `>= 2` 个活跃的 `ModuleService` 实例，且其中至少 `1` 个尚未归入 `ServiceContract(service_name = proto_service_name)`；
     - **或**全库已存在 `ServiceContract(service_name = proto_service_name)`，而现网新发现了 `1` 个共享该 `proto_service_name` 且尚未挂入该契约的新实例（如新上线 `PaymentService-UnionPay`）。
   - 每组返回：`proto_service_name`、是否已有 `existing_contract_id` / `definer_module_id`、以及实例列表（`service_id`、`service_name`、`instance_name`、建议 `suggested_impl_key = instance_name`、部署进程信息、当前认领状态）。

2. **新增原子归并接口 `POST /api/arch/services/claim-multi-instance`**：
   - **权限**：`contract_admin`（与 `SplitMultiImpl` 一致，审计级别 `P1`）。
   - **入参**：
     ```json
     {
       "contract_service_name": "demo.payment.PaymentService",
       "contract_id": 0,
       "definer_module_id": 12,
       "impl_key_label": "支付渠道",
       "convert_dependents_to_dispatch": true,
       "instances": [
         { "service_id": 101, "module_id": 21, "impl_key": "Alipay" },
         { "service_id": 102, "module_id": 22, "impl_key": "WeChat" }
       ]
     }
     ```
   - **单事务不变量（5 步闭环）**：
     1. 校验入参 `instances` 中 `service_id`、`module_id`、`impl_key` 各自两两互异（维持 `UNIQUE(contract_id, module_id)` 与 `UNIQUE(contract_id, impl_key)`）；校验每个 `service_id` 权威放置所在进程满足 I4（`module.arch_process_id ∈ {NULL, placement.arch_process_id}`），为空时回填；校验 `definer_module` 为 `CONTRACT_LIB`（复用已有契约时需一致）；
     2. 查找或创建 `ServiceContract(service_name = contract_service_name)`；
     3. 对每个实例执行**原地无损更新**（**严禁删除/重建 `ModuleService` 行**，从而 100% 保留既有 `service_id`、历史 `RpcRecord`、`ServicePlacement`、`ProcessDependency` 与 `GoldenSuiteItem`）：更新 `module_id`、`contract_id`、`impl_key`、`is_custom_service_name = (service_name != contract.service_name)`、`proto_service_name = contract.service_name`、`claimed_at`、`claimed_by`；
     4. 若 `convert_dependents_to_dispatch = true`，将直连这些实例 `service_id` 的既有 `ModuleDependency` 自动升级并去重合并为指向 `contract.id` 的 `DISPATCH` 依赖；
     5. 提交后刷新 `decoder.Registry`，并异步投递 `REATTRIBUTE` 归因回补任务（覆盖全部实例 `service_name`）。
   - **结构化错误码矩阵**：`403 CLAIM_FORBIDDEN`、`409 DUPLICATE_IMPL_KEY`、`409 MODULE_ALREADY_IMPLEMENTS_CONTRACT`、`422 CLAIM_PLACEMENT_MISMATCH`、`422 INVALID_INPUT`。

3. **依赖反向合成增强（[`dep_synthesis.go`](../../internal/server/topology/governance/dep_synthesis.go)）**：
   - 当某消费进程订阅了已归属某 `ServiceContract` 的运行期实例（如 `PaymentService-WeChat`），反向依赖建议附加 `contract_id`、`contract_service_name`；
   - `DecideDependencySuggestion` 支持 `decision_scope = "DISPATCH"`（批准为契约分发依赖，自动合并去重并抑制同一契约下其他实例的重复建议）或 `"INSTANCE"`（批准为具体实现依赖）。

### 6.3 §2 全链路代码缺陷逐项修复规约

1. **修复 `ContractResolver` 别名覆盖与短名未知实例归属（[`contract_resolver.go`](../../internal/server/topology/graph/contract_resolver.go#L93-L200)）**：
   - `LoadContractResolver` 严禁将多实现服务的 `ProtoServiceName` 写入 `aliasedImplMap`；
   - `exclusiveMap` 仅在某 `ProtoServiceName` 全库唯一对应 **1 条**独占 `ModuleService` 时才注册回退键；
   - `ContractResolver` 新增 `contractsByShortName map[string][]MultiImplContractInfo`（按 `.pb` 契约短名索引）；
   - `ResolveDestinationFull` 在 Tier 2 未直接命中 `r.contracts[normKey]` 时，对 `parsed := ParseRuntimeServiceName(normKey)` 先查 `r.contracts[parsed.BaseServiceName]`；若 `!parsed.IsFullProtoFormat` 则查 `r.contractsByShortName[parsed.BaseServiceName]`（仅当唯一命中 1 个契约时匹配），命中后标定 `dstContractID` 并按策略回退 `(nil, &contractID)`（归入 `IMPL_UNRESOLVED`），避免隐式降级为完全未知服务。
2. **修复 F-27 合规审计误报（[`consistency.go`](../../internal/server/topology/graph/consistency.go#L757-L768)）**：
   - 遍历 `deps` 时，当 `dep.Contract != nil` 且 `dep.ContractID != nil`，批量加载该 `ContractID` 下所有实现 `ModuleService` 的运行期 `ServiceName` 纳入 `allowedServices`。
3. **修复重放 CSG 下游展开遗漏（[`csg_exec.go`](../../internal/server/diff/csg_exec.go#L110-L120)）**：
   - 对 `dep.Contract != nil` 的 `DISPATCH` 依赖，除 `dep.Contract.ServiceName` 外，一并展开该契约下全部实现的运行期 `ServiceName`（含 `PaymentService-Alipay` / `PaymentService-WeChat`）。
4. **修复 MR 破坏性变更影响面漏查（[`breaking.go`](../../internal/server/decoder/breaking.go#L866-L879)）**：
   - `FindAffectedDependents` 查询 `ModuleService` 改为 `WHERE service_name IN ? OR proto_service_name IN ?`，并在 `BASE_LIB` 反向 import 闭包穿透逻辑中同步匹配 `closureSvcSet[ms.ProtoServiceName]`。
5. **修复活体接口文档子系统归属与血缘（[`extractor_service.go`](../../internal/server/protodoc/extractor_service.go#L87-L135), [`#L1230-L1320`](../../internal/server/protodoc/extractor_service.go#L1230-L1320)）**：
   - `resolveSubsystemMap` 增加按 `ms.proto_service_name` 关联子系统的 SQL 兜底分支（优先级：`ms.service_name` > `ms.proto_service_name` > `sc.service_name`）；
   - `ResolveServiceLineage` 将查询条件由 `service_name = ?` 扩展为 `service_name = ? OR proto_service_name = ?`（在非 `hasContract` 场景下若命中多条运行期实例，全部输出至 `Implementations` 并标明各自 `InstanceName` 与 `ServiceName`）。
6. **修复可认领目录与黄金用例覆盖口径（[`catalog.go`](../../internal/server/topology/catalog/catalog_radar.go#L84-L162), [`#L1270-L1285`](../../internal/server/topology/catalog/catalog_radar.go#L1270-L1285)）**：
   - `ListClaimableProtoServices` 按 `ms.ServiceName` 与 `ms.ProtoServiceName` 双键关联，准确反映多个实例或单一实例对 `.pb` 契约的认领状态；
   - `lookupCatalogServiceCoverage` 调整优先级为**先精确查实例 `serviceName`，仅在无记录时回退查 `protoServiceName`**，防止单个实例的黄金覆盖率错误透传至同契约其他实例。
7. **修复 `NoiseMatcher` 裸名匹配与拓扑实例表达（[`noise_filter.go`](../../pkg/agentproto/noise_filter.go#L131-L162), [`graph_topology.go`](../../internal/server/topology/graph/graph_topology.go#L488-L495)）**：
   - `NoiseMatcher.Match` 新增精确基名匹配分支：当规则不含 `-` 且不含 `*` 时，若 `parsed := ParseRuntimeServiceName(svc)` 含 `-<实例名>` 且 `strings.EqualFold(parsed.BaseServiceName, entry.svcPattern)`，直接判定命中，使裸规则 `LogService` 精确拦截 `LogService-Local` 且不误伤 `MyLogService-Local`；
   - 拓扑图实现标签与边明细同步透出 `InstanceName` 徽章，清晰区分 `PaymentService-Alipay` 与 `PaymentService-WeChat`。
8. **修复治理大盘资产健康分与孤儿统计（[`overview.go`](../../internal/server/dashboard/overview.go#L382-L425)）**：
   - `claimedServicesMap` 在写入 `ms.ServiceName` 的同时，必须同步收录非空的 `ms.ProtoServiceName` 以及所属 `ServiceContract.ServiceName`，确保大盘 `ClaimedRatio`、`AssetSubScore` 与 `TopOrphanServices` 准确反映 `.pb` 契约认领实况。
9. **修复描述集台账池统计与 `/api/proto-services` 目录（[`proto_handler.go`](../../handlers/proto_handler.go#L168-L177), [`#L427-L436`](../../handlers/proto_handler.go#L427-L436), [`#L1164-L1168`](../../handlers/proto_handler.go#L1164-L1168), [`#L1232-L1247`](../../handlers/proto_handler.go#L1232-L1247)）**：
   - 上述 4 处统一改为以 `(service_name IN ? OR proto_service_name IN ?) AND module_id IS NOT NULL` 查询已认领服务，并在构建 `claimedSvcSet` / `claimedMap` 时按 `ms.ServiceName` 与 `ms.ProtoServiceName` 双键回填，同步修复 `ListProtoServices` 漏判 `module_id IS NOT NULL` 的问题。
10. **对齐控制面噪音 SQL 过滤口径（[`rules.go`](../../internal/server/noise/rules.go#L185-L221)）**：
    - `BuildNoiseSQLFilter` 对不含 `-` 且不含 `*` 的裸服务名规则，追加精确基名比对条件 `split_part(service_name, '-', 1) ILIKE ? ESCAPE '\'`（需先剥离末尾 PID 后缀或同时覆盖），与 Agent 端 `NoiseMatcher.Match` 保持 100% 一致。
11. **修复跨工作台深链检索与重放兼容/明细检索（[`golden_suite_handler.go`](../../handlers/golden_suite_handler.go#L55-L60), [`rpc_record_handler.go`](../../handlers/rpc_record_handler.go#L129-L146), [`compatibility.go`](../../internal/server/diff/compatibility.go#L101-L106), [`scheduler.go`](../../internal/server/diff/scheduler.go#L901-L903)）**：
    - `golden_suite_handler`、`rpc_record_handler` 与 `scheduler.ListReplayItems` 接收 `service_name` 参数（或活体文档按 `.pb` 全名深链 `search`）时，自动联查 `contract_module_services` 中 `proto_service_name = ?` 关联的运行期 `service_name` 集合（以及 `ServiceContract` 下属实现名），展开为 `IN (...)` 过滤条件；
    - `compatibility.go` 查 `provideMap[svc]` 未命中时追加 `StripCSGPIDSuffix(svc)` 回退查找。

### 6.4 全仓拉网核验安全链路清单

经逐文件核查全仓非测试 Go 与前端代码，以下链路均原生基于线网运行期 `ServiceName` 闭环工作，无需额外改写结构：
- **Agent 与数据面协议栈**：[`pkg/crosrpc`](../../pkg/crosrpc/)、[`pkg/csgdlink`](../../pkg/csgdlink/)、[`pkg/csgmock`](../../pkg/csgmock/)、[`pkg/rpcmon`](../../pkg/rpcmon/)、[`pkg/replay`](../../pkg/replay/)、[`internal/agent/csg`](../../internal/agent/csg/)、[`internal/server/recorder`](../../internal/server/recorder/)；
- **物理对账与快照 Diff**：[`internal/server/discovery/reconciler.go`](../../internal/server/discovery/reconciler.go)、[`snapshot_diff.go`](../../internal/server/discovery/snapshot_diff.go)、[`sim_planner.go`](../../internal/server/discovery/sim_planner.go)；
- **归因 `dependMap` 与拓扑一致性**：[`attribution.go`](../../internal/server/topology/graph/attribution.go#L124-L153)（已展开契约实现的运行期名）、[`consistency.go`](../../internal/server/topology/graph/consistency.go#L134-L155)（`VerifySessionTopology` 已展开 `contractImplsMap`）；
- **MR 现网影响面查询**：[`mr_runner.go`](../../internal/server/gitclient/mrgate/mr_runner.go#L1379)（`QueryAuthoritativeLiveImpact` 已同时匹配 `proto_service_name = ? OR service_name = ? OR contract_id IN ?`）。

---

## 7. 前端工作台 UX 与可视化呈现设计

1. **统一契约目录与五态雷达（[`UnifiedCatalogPane.tsx`](../../frontend/src/pages/ProtoSchemaWorkbenchPage/UnifiedCatalogPane.tsx)）**：
   - **「现网服务名」列分层排版**：利用前端等价的 `parseRuntimeServiceName` 工具函数，当存在 `-<实例名>` 时主行展示「契约基名」+「实例徽章」（例如 `PaymentService` + `[WeChat]`；默认实例 `AccountService-AccountService` 显示淡色徽章 `[AccountService]`），次行以等宽小字展示完整线网名并支持一键复制；
   - **多包同名短名冲突处置**：当 `proto_conflict_candidates.length > 1` 时，在「.pb 契约匹配状态」列显示冲突提示与候选下拉框，支持一键确认绑定目标全限定 `.pb` 服务；
   - **新增「按 .pb 契约分组」视图切换开关**（平铺列表 ↔ 契约分组折叠）：分组视图下，`demo.payment.PaymentService` 自动折叠聚合旗下 `PaymentService-Alipay`、`PaymentService-WeChat` 两个实例行，直观呈现「1 个契约 → N 个运行实例」拓扑映射与各实例独立覆盖率。
2. **现网发现工作台（[`DiscoveryProcessTreeTable.tsx`](../../frontend/src/pages/DiscoveryWorkbenchPage/DiscoveryProcessTreeTable.tsx)）**：
   - 进程展开后的服务子行同步展示「契约基名 + `[实例名]` 徽章」及基于四级撮合的 `.pb` 实时状态（「已匹配」/「多包待择一」/「建议匹配」/「未匹配」）。
3. **架构元素管理表单（[`ModuleContractDetailPane.tsx`](../../frontend/src/pages/ArchitectureWorkbenchPage/ModuleContractDetailPane.tsx#L329-L338)）**：
   - 将 `buildSuggestedPublishedName(contractSvcName, implKey)` 重构为**默认生成现网短名 `${shortServiceName}-${cleanKey}`**（如 `PaymentService-WeChat`），同时支持一键切换为带包名格式 `${contractSvcName}-${cleanKey}` 与自由编辑；
   - 服务名输入框下方实时展示 CROS 线网字节计数器（`N / 63 字节`），超限时前置拦截；
   - 新增/编辑独占服务时，提供快捷生成 `${shortProto}-${shortProto}` 默认实例名辅助按钮。
4. **架构收件箱（[`DiscoveryInboxPane.tsx`](../../frontend/src/pages/ArchitectureWorkbenchPage/DiscoveryInboxPane.tsx)）**：
   - 新增「同契约多实例」页签/筛选胶囊，集中展示 `contract_instance_groups`，支持在组内勾选多个实例并弹窗一键关联 `CONTRACT_LIB`、配置各模块与 `impl_key`（自动预填 `InstanceName`），或一键增量并入既有 `ServiceContract`。
5. **跨工作台深链联动修复（[`ModuleContractDetailPane.tsx`](../../frontend/src/pages/ArchitectureWorkbenchPage/ModuleContractDetailPane.tsx#L1303), [`ServiceReferenceDocView.tsx`](../../frontend/src/pages/ProtoSchemaWorkbenchPage/ServiceReferenceDocView.tsx#L504-L519)）**：
   - `ModuleContractDetailPane` 跳转 `/schemas` 时将 `schemaSearchName` 改为优先取 `svc.proto_service_name || svc.contract_service_name || svc.service_name`，确保独占短名服务（如 `AccountService-AccountService`）也能直达对应描述集；
   - `ServiceReferenceDocView` 跳转 `/golden-suites` 与 `/call-chains` 配合后端 `.pb` 全名展开（`G-16`），打通活体文档到实测调用链及黄金用例的联动跳转。

---

## 8. Demo 与 `proto-sandbox` 全面重构蓝图

### 8.1 Demo 微服务命名映射表（切换至现网短名主形态）

为使本地靶场 100% 复刻真实生产环境（验证「**现网无 package 短名 `<ShortServiceName>-<InstanceName>` ⇄ `.pb` 带 package 全名**」全链路闭环），所有 Demo 进程默认切换为现网短名（同时保留 `--service-name` 参数供单测验证带 package 全名形态）：

| Demo 进程 | 端口 | 旧运行期服务名 | 新默认运行期服务名（`<ShortServiceName>-<InstanceName>`） | 长度 (≤63B) | 演示验证意图 |
| :--- | :---: | :--- | :--- | :---: | :--- |
| `sut-order` | `:9001` | `demo.order.OrderService` | **`OrderService-OrderService`** | 25B | 网关核心默认实例命名 |
| `backend-account` | `:9002` | `demo.account.AccountService` | **`AccountService-AccountService`**<br>（支持 `--instance=LocalAccountService` 切换为 `AccountService-LocalAccountService`） | 29B<br>(34B) | 覆盖默认单实例 & 定制单实例（`LocalAccountService`） |
| `backend-inventory` | `:9003` | `demo.inventory.InventoryService` | **`InventoryService-InventoryService`** | 33B | 常规后端默认实例命名 |
| `backend-payment` (Alipay) | `:9004` | `demo.payment.ALIPAY_PaymentService` | **`PaymentService-Alipay`** | 21B | 多实现实例 A（`impl_key = Alipay`） |
| `backend-payment` (WeChat) | `:9005` | `demo.payment.WECHAT_PaymentService` | **`PaymentService-WeChat`** | 21B | 多实现实例 B（`impl_key = WeChat`） |

### 8.2 涉及改造的 `demo/` 与单测清理清单

- [`demo/pkg/payment/service.go`](../../demo/pkg/payment/service.go)：`DefaultPublishedServiceName` 改为 `PaymentService-<Instance>`（内置规范化映射 `ALIPAY -> Alipay`、`WECHAT -> WeChat`），**彻底删除**旧的 `ALIPAY_PaymentService` / `WECHAT_PaymentService` 命名公式；
- [`demo/cmd/backend-account/main.go`](../../demo/cmd/backend-account/main.go) & `service.go`、[`demo/cmd/backend-inventory/main.go`](../../demo/cmd/backend-inventory/main.go) & `service.go`：新增 `--instance`（默认 `AccountService` / `InventoryService`）与 `--service-name` 参数；
- [`demo/cmd/sut-order/main.go`](../../demo/cmd/sut-order/main.go) & [`service.go`](../../demo/cmd/sut-order/service.go)：默认发布 `OrderService-OrderService`，订阅和调用下游切换为 `AccountService-AccountService`、`InventoryService-InventoryService`、`PaymentService-Alipay`、`PaymentService-WeChat`（支持 `--account-service` / `--inventory-service` / `--payment-alipay-service` / `--payment-wechat-service` CLI 覆写）；
- [`demo/cmd/client/main.go`](../../demo/cmd/client/main.go) & [`tui.go`](../../demo/cmd/client/tui.go)：默认连接目标切为 `OrderService-OrderService`；
- [`demo/pkg/protosandbox/seed.go`](../../demo/pkg/protosandbox/seed.go#L405-L424) & [`fixtures.go`](../../demo/pkg/protosandbox/fixtures.go#L375)：同步更新沙箱播种的 5 条 `ModuleService`（`ServiceName` 使用新短名、`ProtoServiceName` 保持 `.pb` 全名、`IsCustomServiceName = true`）及 `payment.proto` 注释；
- [`internal/server/decoder/csg_alias_test.go`](../../internal/server/decoder/csg_alias_test.go)：重写旧的 `OrderServiceImpl-OrderService` 倒序用例，改为验证 `OrderService-OrderService`、`AccountService-LocalAccountService` 与多包同名冲突隔离；
- [`demo/integration_test.go`](../../demo/integration_test.go)、[`demo/csg_integration_test.go`](../../demo/csg_integration_test.go)、[`demo/replay_readiness_e2e_test.go`](../../demo/replay_readiness_e2e_test.go)、[`demo/start.sh`](../../demo/start.sh)、[`demo/scripts/start_all.sh`](../../demo/scripts/start_all.sh)、[`demo/README.md`](../../demo/README.md) 同步更新。

### 8.3 改造后五态健康雷达预期收敛效果

Demo 与平台代码按本 ADR 落地后，在 `/proto-catalog` 页面中的呈现将收敛为：
- `AccountService-AccountService`（或 `AccountService-LocalAccountService`）➔ `.pb` **自动已确认**（`demo.account.AccountService`）；
- `InventoryService-InventoryService` ➔ `.pb` **自动已确认**（`demo.inventory.InventoryService`）；
- `OrderService-OrderService` ➔ `.pb` **自动已确认**（`demo.order.OrderService`）；
- `PaymentService-Alipay` ➔ `.pb` **自动已确认**（`demo.payment.PaymentService` · 实例 `Alipay`）；
- `PaymentService-WeChat` ➔ `.pb` **自动已确认**（`demo.payment.PaymentService` · 实例 `WeChat`）；
- `demo.payment.PaymentService` ➔ **不再误报「纸面未上线」**，且在 `/architecture` 收件箱自动聚合为一个「同契约多实例待归并」卡片。

---

## 9. 分阶段实施路线图与 TDD 验收基线

正式实施拆分为 4 个递进阶段，前一阶段 `make test`、`make lint` 全绿后再推进下一阶段（涉及 DB 读写的 Go 单测严格使用 `code-common/backend/testdb.SetupIsolatedDB(t)`）：

| 阶段 | 范围 | 核心交付物与 TDD 必测基线 |
| :---: | :--- | :--- |
| **Phase 1** | **基础解析原语与单元测试** | 在 `pkg/agentproto` 实现 `ParseRuntimeServiceName`（及前端 TS 对等实现）；单测覆盖无 package 短名、带包名全格式、默认实例、多 `-` 实例名、31B 截断、PID 后缀、空串与异常边界；同步更新 `NoiseMatcher` 裸名匹配单测 |
| **Phase 2** | **撮合、解码与全链路修复** | 升级 `catalog.go` 四级撮合（含 Tier 1c 短名直认与多包同名冲突护栏）、`enroll.go` 同步撮合、`live_cache.go`、`decoder.Registry` (`ShortOperations`/`AmbiguousShortOps` 零配置解码与四级 `ServiceIgnores` 继承)；修复 `ContractResolver`（含短名契约 `IMPL_UNRESOLVED`）、`consistency.go`、`csg_exec.go`、`breaking.go`、`extractor_service.go`、`overview.go`、`proto_handler.go`、`rules.go` (`BuildNoiseSQLFilter` 与 `NoiseMatcher` 等价)、`compatibility.go`；重写 `csg_alias_test.go` 并补齐全部隔离 DB 单测 |
| **Phase 3** | **多实例治理闭环与前端升级** | 实现 `inbox.go` `contract_instance_groups`、`claim-multi-instance` 原子事务接口（严格校验单模块单实例与完整错误码）、`dep_synthesis.go` `DISPATCH` 建议；修复 `golden_suite_handler.go`、`rpc_record_handler.go`、`scheduler.go` (`ListReplayItems`) 按 `.pb` 全名展开关联实例过滤；落地 `/proto-catalog`、`/discovery`、`/architecture` 前端分层展示、多包冲突候选确认、契约分组视图与深链修复 |
| **Phase 4** | **Demo 与沙箱切换、文档校准与全量验证** | 升级 `demo/` 微服务、`proto-sandbox` 种子、脚本与集成测试；同步更新 [`01-http-api-contract.md`](../03-api/01-http-api-contract.md)、[`03-architecture-elements-and-topology.md`](../02-design/03-architecture-elements-and-topology.md)、[`04-control-plane-and-web-console.md`](../02-design/04-control-plane-and-web-console.md) 与 [`AGENTS.md`](../../AGENTS.md) 规范条款；跑通 `make reset-db`、`make test`、`make lint`、`make build` 与 Demo 集群全链路 E2E 验证 |

---

## 10. 评审裁决与检视修订闭环台账 (2026-12-05)

### 10.1 三项开放问题最终裁决

| 编号 | 原开放议题 | 最终拍板裁决 | 对应文档落点 |
| :---: | :--- | :--- | :--- |
| **Q1** | 无 package 短名（如 `PaymentService-WeChat`）全库短名唯一命中时的处理级别 | **直接 `EXACT` 自动确认并启用零配置解码**：现网基本全部使用无 package 短名；当全库 `.pb` 唯一命中时自动落定 `proto_service_name` 并支持零配置解码，同时对多包同名冲突做严格护栏拦截 | D3、D4、§5.1 (Tier 1c)、§5.2 (`ShortOperations`/`AmbiguousShortOps`) |
| **Q2** | 同一个业务模块 (`Module`) 是否会同时提供同一服务的多个实例？ | **不会**：维持 `ADR-16` 的 `UNIQUE(contract_id, module_id)` 不变，并在多实例归并接口中显式校验入参 `module_id` 两两互异 | D5、§6.1、§6.2 (`claim-multi-instance`) |
| **Q3** | 历史数据与旧命名兼容边界 | **零历史包袱干净切换**：系统尚未正式上线、发版前执行 `make reset-db` 清零，不做存量兼容与迁移代码，彻底清理旧前缀公式与倒序猜测，直接更新单测与 Demo | D9、§1.3、§8.2 |

### 10.2 架构检视与全仓审计修订闭环表

| 编号 | 检视发现问题 | 修订措施与落点 |
| :---: | :--- | :--- |
| **1** | v0.1.0 仅对带 package 全名启用解码零配置回退，拍板短名直认后若不扩展解码器将出现「短名直录仍 `NO_SCHEMA_RAW_HEX`」 | §5.2 为 `CompiledRegistry` 新增全局唯一短名索引 `ShortOperations` 与多包歧义屏蔽集合 `AmbiguousShortOps` |
| **2** | `Enroll` 纳管仅按 `contractByName` 匹配，存在短名服务纳管后瞬态未匹配 `.pb` 的空窗（`G-11`） | §2 (`G-11`) & §5.1 要求 `Enroll` 事务后对新建 `serviceIDs` 同步执行轻撮合与按需解码重载 |
| **3** | `NoiseMatcher` 仅做整串匹配，裸名规则 `LogService` 无法命中 `LogService-Local`（`G-12`） | §2 (`G-12`) & §6.3 第 7 条新增裸规则对 `ParseRuntimeServiceName.BaseServiceName` 的精确比对 |
| **4** | `ContractResolver` 对未登记的新短名多实例无法识别其归属契约 `IMPL_UNRESOLVED` | §6.3 第 1 条新增 `contractsByShortName` 回退索引 |
| **5** | v0.1.0 Tier 2 保留了与现网相反的“倒序 `InstanceName` 兜底”及旧包袱表述 | §1.3、§5.1 彻底清除倒序兜底，仅保留 31B DOPRA 截断前缀启发 |
| **6** | v0.1.0 Demo 映射仍沿用带 package 前缀格式，未能直观验证现网短名主形态 | §8.1 将 Demo 默认发布名统一改为 `OrderService-OrderService` / `PaymentService-Alipay` 等现网短名，保留 `--service-name` 覆写 |
| **7** | `claim-multi-instance` 缺少显式错误码矩阵 | §6.2 第 2 条补充 `403` / `409` / `422` 完整错误码契约 |
| **8** | `ServiceIgnorePaths` 回退链路在短名场景下未覆盖到 `.pb` 全限定名规则 | §5.2 补齐四级继承顺序（实例名 ➔ 归一化名 ➔ `BaseServiceName` ➔ `.pb` 全限定名） |
| **9** | 拓扑图实现标签与前端公式未显式对齐短名主形态 | §6.3 第 7 条、§7 第 3 条明确短名默认公式 `${shortServiceName}-${cleanKey}` 与实例徽章透出 |
| **10** | 治理大盘 `overview.go` `claimedServicesMap` 漏写 `ProtoServiceName` 导致认领率与健康分归零（`G-13`） | §2 (`G-13`) & §6.3 第 8 条要求同步收录 `ProtoServiceName` 与 `ServiceContract.ServiceName` |
| **11** | `proto_handler.go` 描述集台账池概览与 `/api/proto-services` 仅查 `ms.service_name`（`G-14`） | §2 (`G-14`) & §6.3 第 9 条补齐双列匹配与 `module_id IS NOT NULL` 校验 |
| **12** | 控制面 `BuildNoiseSQLFilter` 未与 `NoiseMatcher` 同步支持裸名基串过滤（`G-15`） | §2 (`G-15`) & §6.3 第 10 条增补 `split_part(service_name, '-', 1)` 精确匹配 |
| **13** | 活体文档 ➔ 黄金用例/调用链、架构元素 ➔ 描述集 3 处跨工作台深链断链（`G-16`） | §2 (`G-16`)、§6.3 第 11 条与 §7 第 5 条补齐后端 `.pb` 展开及前端 `proto_service_name` 优先传参 |
| **14** | 跨进程重放兼容校验缺 PID 回退、`ListReplayItems` 缺 `.pb` 展开过滤（`G-17`） | §2 (`G-17`) & §6.3 第 11 条补齐 `StripCSGPIDSuffix` 回退与契约名展开过滤 |
