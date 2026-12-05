# ADR-34：现网「服务名-实例名」命名规范、四级契约撮合、多实例治理与 Demo 重构架构决策

- **文档编号**：`34-runtime-service-instance-naming-convention-adr.md`
- **文档版本**：v0.1.0
- **日期**：`2026-12-05`
- **状态**：📝 提案待评审（Proposed —— 已完成全链路代码审计与设计定稿，待评审拍板 §10 开放问题后分期实施）
- **关联特性**：`F-02`（物理进程蓝图与模块服务契约）、`F-05`（实测调用拓扑还原与一致性验证）、`F-12`（同构重放编排）、`F-14`（字段级 Diff 与忽略规则）、`F-18`（活体参考文档与契约认领）、`F-26`（MR 破坏性变更与影响面分析）、`F-27`（CI 门禁与合规审计）、`F-33`（CSG 现网服务自动发现）、`F-34`（CSG 三模仿真测试）
- **关联设计**：[`01-system-architecture.md`](../02-design/01-system-architecture.md)、[`03-architecture-elements-and-topology.md`](../02-design/03-architecture-elements-and-topology.md)、[`04-control-plane-and-web-console.md`](../02-design/04-control-plane-and-web-console.md)、[`05-database-schema.md`](../02-design/05-database-schema.md)、[`01-http-api-contract.md`](../03-api/01-http-api-contract.md)
- **演进关系**：
  - **演进 [`ADR-16`](./16-multi-implementation-service-contract-adr.md)**：将多实现自定义运行期发布名公式由“前缀派生（`{impl_key}_{Service}`）”校准为现网实证的“**`<服务名>-<实例名>`**”，并在架构收件箱中补齐同契约多实例自动聚合成组与原子归并闭环；
  - **修正 [`ADR-21`](./21-csg-aware-agent-service-discovery-and-replay-mock-adr.md) §3.3**：明确线网 64B 服务名连字符 `-` 的真实语义为 **`<服务名>-<实例名>`**（前段为契约服务名、后段为实例名），修正早期将前后段理解倒置为 `<ClassName>-<svrName>`（如 `OrderServiceImpl-OrderService`）的设计假设；
  - **演进 [`ADR-24`](./24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md)**：将统一契约目录的撮合引擎升级为结构化**四级 `.pb` 自动撮合**，并为架构收件箱引入**同契约多实例 (`MULTI_INSTANCE_CONTRACT`)** 聚合治理分支；
  - **补充 [`ADR-31`](./31-rpc-replay-end-to-end-audit-and-production-readiness-adr.md)**：修复重放合规审计（F-27）与 CSG 下游编排在 `DISPATCH` 多实现契约下的运行期实例名展开漏判。

---

## 1. 背景、现网命名事实与问题复盘

### 1.1 现网真实命名事实

根据现网环境及研发团队同步的一手运行期约定，CROS RPC / CSG 控制面实际采集到的服务名称遵循**`<服务名>-<实例名>`** 的结构化命名模式：以首个连字符 `-` 为界，**`-` 之前为契约服务名，`-` 之后为运行期实例名**：

| 业务形态 | 契约服务名（`.proto` / LIB 定义） | 现网采集到的运行期服务名（`<服务名>-<实例名>`） | 语义说明 |
| :--- | :--- | :--- | :--- |
| **普通单实例（默认实例）** | `demo.account.AccountService` | `demo.account.AccountService-AccountService` | 仅单实例部署，实例名默认回填短服务名 `AccountService` |
| **普通单实例（定制实例）** | `demo.account.AccountService` | `demo.account.AccountService-LocalAccountService` | 单实例采用本地/特定实现命名 `LocalAccountService` |
| **多实例（多渠道实现）** | `demo.payment.PaymentService` | `demo.payment.PaymentService-WeChat`<br>`demo.payment.PaymentService-Alipay` | 同一 `PaymentService` 接口存在多种实例，通过 `-<实例名>` 清晰区分 |
| **历史/无 package 短名兼容** | `pkg.SyncService` | `SyncService-WeChat` / `EquipmentDataCollectTrafficServ-EquipmentDataCollectTrafficServ` | 无包名前缀或触及 DOPRA 31B 截断边界的既有服务 |
| **带运行期 PID 后缀** | `demo.foo.FooService` | `demo.foo.FooService-0-52341` | 末尾 `-<数字实例号>-<PID>` 需先行剥离 PID 后缀再切分 |

### 1.2 历史设计假设与现网错位复盘

回顾平台既有设计文档与 Demo 实现，共有三处结构性错位叠加导致了当前“现网有流量、雷达报裸奔、纸面报未上线”的割裂现象：

1. **ADR-16 v2.0 对自定义发布名的前缀假设**：[`16-multi-implementation-service-contract-adr.md`](16-multi-implementation-service-contract-adr.md#L44) 假设多实现实例名以 `{impl_key}_{Service}` 前缀形式构造（例如 `DH_SyncService`、`ALIPAY_PaymentService`），前端 [`ModuleContractDetailPane.tsx`](../../frontend/src/pages/ArchitectureWorkbenchPage/ModuleContractDetailPane.tsx#L329-L338) 也以此公式辅助生成服务名；
2. **ADR-21 §3.3 对 `-` 前后段语义倒置**：[`21-csg-aware-agent-service-discovery-and-replay-mock-adr.md`](21-csg-aware-agent-service-discovery-and-replay-mock-adr.md#L194) 与解码单测 [`csg_alias_test.go`](../../internal/server/decoder/csg_alias_test.go#L49-L55) 将 `-` 解析假设为 `<ClassName>-<svrName>`（前段为实现类、后段为服务名，如 `OrderServiceImpl-OrderService`），与现网真实的 **`<服务名>-<实例名>`** 恰好相反；
3. **Demo 集群与沙箱的“双标”失真**：
   - `sut-order`、`backend-account`、`backend-inventory` 在 Demo 中直接向 CSG `PUB` 了裸契约名（如 `demo.account.AccountService`），未携带 `-<实例名>` 后缀；
   - `backend-payment` 则按早期前缀假设发布下划线名 `demo.payment.ALIPAY_PaymentService` 与 `demo.payment.WECHAT_PaymentService`（见 [`demo/pkg/payment/service.go`](../../demo/pkg/payment/service.go#L58-L61)）。
   - 结果在 `/proto-catalog`（契约认领与五态雷达）中出现典型的双面错位：**`demo.payment.ALIPAY_PaymentService` / `WECHAT_PaymentService` 显示「未匹配 .pb · 无契约在线」，而对应的 `demo.payment.PaymentService` 却显示「0 个实例 · 纸面未上线」**。

---

## 2. 全链路现状代码缺陷审计矩阵

针对 `<服务名>-<实例名>` 模式对现有代码库执行端到端排查后，已确认 **10 处核心缺陷**（若直接接入现网命名而不修复，将出现解码失效、误报越权、MR 漏报与文档血缘断裂）：

| 编号 | 模块 / 链路 | 代码位置 | 现状缺陷 | 对 `<服务名>-<实例名>` 的直接影响 |
| :---: | :--- | :--- | :--- | :--- |
| **G-01** | **契约撮合引擎** | [`internal/server/topology/catalog.go`](../../internal/server/topology/catalog.go#L1552-L1628) | `CorrelateCatalogServices` 的 Tier 1 未拆解 `-`；Tier 2 `matchHeuristicProtoService` 先取 `tokens[last]`（实例名）再取 `tokens[0]`，且 `shortToServices` **仅索引短名 `ProtoService`、未索引全限定名** | `demo.account.AccountService-LocalAccountService`、`demo.payment.PaymentService-WeChat` **Tier 1/2 全部 MISS**；仅 `-AccountService` 靠实例名碰巧等于短名才勉强落入待确认建议 |
| **G-02** | **现网发现实时匹配** | [`internal/server/discovery/live_cache.go`](../../internal/server/discovery/live_cache.go#L893-L898) | 未入库服务仅拿完整运行期名直查 `protoOpsByName` | `/discovery` 工作台中所有 `<服务名>-<实例名>` 未纳管服务均显示「未匹配 .pb」 |
| **G-03** | **动态解码器** | [`internal/server/decoder/registry.go`](../../internal/server/decoder/registry.go#L1725-L1767) | `LookupOperation` 仅查 `Operations` 与数据库加载的 `ServiceAliases`，无结构化前缀回退 | 在「发现即直录（零建模直录）」路径下，未经过人工撮合落库的 `<服务名>-<实例名>` 报文全部退化为 `NO_SCHEMA_RAW_HEX` |
| **G-04** | **架构收件箱与多实现拆分** | [`internal/server/topology/inbox.go`](../../internal/server/topology/inbox.go#L199-L226)<br>[`internal/server/topology/claim.go`](../../internal/server/topology/claim.go#L290-L515) | `MULTI_HOST` 仅认「同一 `service_name` 落在多个 `ArchProcess`」；`SplitMultiImpl` 仅拆单条同名服务 | `PaymentService-WeChat` 与 `PaymentService-Alipay` 是两条不同 `ModuleService` 行，收件箱视为两个互不相关的孤儿，**无法识别为同契约多实例族并一步共建 `ServiceContract`** |
| **G-05** | **目标模块解析器** | [`internal/server/topology/contract_resolver.go`](../../internal/server/topology/contract_resolver.go#L93-L200) | 将所有服务的 `ProtoServiceName` 写入 `aliasedImplMap` / `exclusiveMap`（先到先得）；Tier 2 仅按完整名查 `contracts` | 多实例共享同一 `ProtoServiceName` 时会相互覆盖别名表；现网新上线未登记实例（如 `PaymentService-UnionPay`）也无法识别归属契约 `IMPL_UNRESOLVED` |
| **G-06** | **重放合规审计 (F-27)** | [`internal/server/topology/consistency.go`](../../internal/server/topology/consistency.go#L757-L768) | 当 `dep.Contract != nil` 时，只把 `dep.Contract.ServiceName` 加入 `allowedServices`，**未展开契约下各实现的运行期 `ServiceName`** | 声明了 `DISPATCH` 依赖 `PaymentService` 的订单服务，重放调用 `PaymentService-WeChat` 时会被 F-27 **误报越权 `VIOLATION`** |
| **G-07** | **重放 CSG 下游编排** | [`internal/server/diff/csg_exec.go`](../../internal/server/diff/csg_exec.go#L110-L120) | `PUB_STUB` / `MOCK_SERVER` 提取静态下游服务列表时，`dep.Contract != nil` 仅加入 `Contract.ServiceName` | 遗漏向 CSG 注册/沙箱注入各实现真实运行期服务名（`PaymentService-Alipay` / `PaymentService-WeChat`） |
| **G-08** | **MR 破坏性变更影响面** | [`internal/server/decoder/breaking.go`](../../internal/server/decoder/breaking.go#L866-L879) | `FindAffectedDependents` 仅执行 `WHERE service_name IN ?`，漏查 `proto_service_name`（对比 [`mr_runner.go`](../../internal/server/gitclient/mr_runner.go#L1379) 已查 `proto_service_name`） | 独占服务按 `AccountService-AccountService` 登记后，修改 `account.proto` 破坏性字段将**漏报服务提供方与直接消费方模块** |
| **G-09** | **活体参考文档与血缘** | [`internal/server/protodoc/extractor_service.go`](../../internal/server/protodoc/extractor_service.go#L87-L110)<br>[`extractor_service.go`](../../internal/server/protodoc/extractor_service.go#L1265-L1275) | `resolveSubsystemMap` 与 `ResolveServiceLineage` 均仅关联 `ms.service_name`，未关联 `ms.proto_service_name` | 单实例服务按 `<服务名>-<实例名>` 认领后，活体文档树丢失子系统归属、血缘卡片显示「未认领」且看不到现网实例清单 |
| **G-10** | **可认领目录、覆盖率与前端公式** | [`catalog.go`](../../internal/server/topology/catalog.go#L84-L89)<br>[`catalog.go`](../../internal/server/topology/catalog.go#L1270-L1285)<br>[`ModuleContractDetailPane.tsx`](../../frontend/src/pages/ArchitectureWorkbenchPage/ModuleContractDetailPane.tsx#L329-L338) | `ListClaimableProtoServices` 未汇总 `ProtoServiceName` 映射服务；`lookupCatalogServiceCoverage` 先查 `ProtoServiceName` 后查 `ServiceName`；前端默认公式为 `${implKey}_${Service}` | 可认领目录状态失真；多实例下单个实例的黄金覆盖率可能串扰给同契约其他实例；前端继续引导用户生成下划线前缀名 |

---

## 3. 核心架构决策矩阵 (Decisions)

| 编号 | 决策领域 | 选定方案 | 核心依据与收益 |
| :---: | :--- | :--- | :--- |
| **D1** | **Protobuf 语法不变量与三层正交身份** | 利用 `.proto` 包名/服务名严格只含 `[A-Za-z0-9._]`、**绝不含 `-`** 的语法铁律，以剥离 PID 后缀后的**首个 `-`** 切分出运行期规范名（`ServiceName`）、契约基名（`BaseServiceName`）与实例标识（`InstanceName`） | 即使 `<实例名>` 内部再带 `-`（如 `WeChat-CN`、`Local-01`），切分依然 100% 无歧义 |
| **D2** | **零冗余列持久化策略** | `contract_module_services.service_name` 恒存线网归一化名（`<服务名>-<实例名>`）；**不新增 `instance_name` 数据库列**，由统一纯函数 `ParseRuntimeServiceName` 在 DTO 层确定性派生 | 杜绝 DB 双写漂移，100% 保持线网采集、CSG 寻址、Mock 匹配与黄金用例键一致性，且天然豁免 `ADR-16` A-09 跨进程互斥 |
| **D3** | **精准四级 `.pb` 自动撮合** | 升级为 `Tier 1a 全名直中 (EXACT)` ➔ `Tier 1b 全限定前缀直中 (EXACT)` ➔ `Tier 2 短名/31B 截断/历史倒序启发 (SUGGESTED)` ➔ `Tier 3 方法指纹 ≥80% (SUGGESTED)` | `demo.account.AccountService-LocalAccountService` 与 `demo.payment.PaymentService-WeChat/Alipay` 纳管即自动落定 `.pb`，彻底消除“假无契约在线” |
| **D4** | **解码器零配置结构化回退** | `decoder.Registry.LookupOperation` 在 DB `ServiceAliases` 之后增加 `BaseServiceName` 直查回退；`ServiceIgnorePaths` 实例优先、基名继承 | 零建模「一键直录」时，未落库撮合的 `<服务名>-<实例名>` 报文仍可即时 JSON 解码，同时保留 DB 别名人工覆写最高优先级 |
| **D5** | **三类部署态分级治理与多实例闭环** | 单实例默认走 `EXCLUSIVE`（零额外门槛）；多实例在收件箱按共享 `proto_service_name` 自动聚合成 `MULTI_INSTANCE_CONTRACT` 组，提供 `POST /api/arch/services/claim-multi-instance` 原地无损共建/增量归并契约；同名多宿主保留 `MULTI_HOST` | 不强迫普通单实例建 `CONTRACT_LIB`，同时让多实例渠道平滑收敛至同一 `ServiceContract` 并保留历史 `service_id` |
| **D6** | **全链路语义对齐与缺陷清零** | 同步修复 `ContractResolver`、F-27 合规审计、`csg_exec`、`FindAffectedDependents`、活体文档血缘、可认领目录与黄金覆盖查找顺序 | 打通“发现 → 解码 → 认领 → 拓扑 → 回归 → MR 门禁 → 文档”全生命周期一致性 |
| **D7** | **前端实例分层视觉表达** | 统一契约目录与现网发现页主展示「契约基名 + `[实例徽章]`」（副行/悬浮显示线网全名）；提供「按 `.pb` 契约分组」视图切换；架构表单公式切为 `${contractSvcName}-${implKey}` 并实时校验 `≤ 63B` | 在单行表格中一眼看清接口归属与实例差异，避免长名称截断遮挡核心实例标识 |
| **D8** | **Demo 与沙箱全量同步重构** | 全部 5 个 Demo 服务与 `proto-sandbox` 种子统一切换为 `<服务名>-<实例名>`（`AccountService-AccountService`、支持 `--instance=LocalAccountService`、`PaymentService-Alipay/WeChat` 等） | 让本地靶场与 E2E 测试 100% 复刻现网生产实况，根除 Demo 双标 |

---

## 4. 三层正交身份模型与统一解析原语

### 4.1 三层身份正交职责

```mermaid
flowchart LR
    RAW["线网 64B 原始服务名<br/>demo.payment.PaymentService-WeChat<br/>或 demo.foo.FooService-0-52341"] --> NORM["1. 运行期规范名 (ServiceName)<br/>剥离末尾 PID 后缀<br/>demo.payment.PaymentService-WeChat"]
    NORM --> BASE["2. 契约服务基名 (BaseServiceName)<br/>首个 '-' 之前（严格不含 '-'）<br/>demo.payment.PaymentService"]
    NORM --> INST["3. 运行期实例标识 (InstanceName)<br/>首个 '-' 之后（允许含 '-'）<br/>WeChat"]

    NORM -. "唯一标识" .-> RT["CSG PUB/SUB · CROS 报文头<br/>ServicePlacement · ProcessDependency<br/>ScopedMockMatcher · GoldenSuiteItem"]
    BASE -. "自动对齐" .-> PB["ProtoOperation (.pb 解码)<br/>ServiceContract (多实现契约)<br/>MR 破坏性影响面 · 活体文档血缘"]
    INST -. "派生展示与预填" .-> GOV["UI 实例徽章 · Contract 分组视图<br/>ServiceContract.ImplKey 缺省值<br/>同契约多实例隔离标识"]
```

### 4.2 统一解析原语设计（`ParseRuntimeServiceName`）

在 `pkg/agentproto`（或独立共享包）定义纯标准库、无 DB 依赖的解析原语，供 Agent（按需）、`internal/server/{discovery,decoder,topology,protodoc,diff}` 全栈复用：

```go
// ParsedServiceName 描述现网「<服务名>-<实例名>」运行期服务名的结构化拆解结果
type ParsedServiceName struct {
	Raw               string // 原始输入字符串
	Normalized        string // 剥离末尾 -<instIdx>-<pid> 中 PID 后的稳定运行期名
	BaseServiceName   string // 首个 '-' 之前（服务名部分，例如 demo.account.AccountService 或 PaymentService）
	ShortServiceName  string // BaseServiceName 最后一个 '.' 之后（例如 AccountService 或 PaymentService）
	InstanceName      string // 首个 '-' 之后（实例名部分，例如 LocalAccountService、WeChat、CN-01）
	HasInstanceSuffix bool   // 是否满足非空 BaseServiceName + '-' + 非空 InstanceName
	IsFullProtoFormat bool   // BaseServiceName 是否包含 '.'（即符合 {package}.{service} 形态）
	IsDefaultInstance bool   // InstanceName 是否忽略大小写等于 ShortServiceName（如 AccountService-AccountService）
}
```

**解析算法不变量**：
1. **空白裁剪**：`trimmed := strings.TrimSpace(raw)`，空串直接返回零值结构体；
2. **PID 剥离**：先执行既有的 `^(.+-\d+)-(\d+)$` 规则得到 `Normalized`（例如 `demo.foo.Svc-0-52341` ➔ `demo.foo.Svc-0`）；
3. **首个连字符切分**：查找 `idx := strings.IndexByte(Normalized, '-')`：
   - 若不存在 `-` 或首尾为空（`idx <= 0 || idx >= len(Normalized)-1`）：`HasInstanceSuffix = false`，`BaseServiceName = Normalized`，`InstanceName = ""`；
   - 若存在有效切分：`HasInstanceSuffix = true`，`BaseServiceName = Normalized[:idx]`，`InstanceName = Normalized[idx+1:]`；
4. **短名与默认实例判定**：
   - `ShortServiceName` 取 `BaseServiceName` 最后一个 `.` 之后子串（无 `.` 则等于 `BaseServiceName`）；
   - `IsFullProtoFormat = strings.Contains(BaseServiceName, ".")`（且首尾非 `.`、不含非法空白）；
   - `IsDefaultInstance = HasInstanceSuffix && strings.EqualFold(InstanceName, ShortServiceName)`。

### 4.3 存储约束与线网长度预算

- **不新增 DB 列**：`contract_module_services` 不增加冗余 `instance_name` 列；所有 API DTO（`UnifiedServiceCatalogDTO`、`DiscoveryLiveServiceDTO`、`InboxServiceItemDTO`、`ServiceImplementationDTO`）按需调用 `ParseRuntimeServiceName(ms.ServiceName)` 动态填充 `base_service_name`、`instance_name`、`is_default_instance`，确保 `service_name` 变更后零同步成本。
- **64B 线网硬约束**：CROS RPC 会话头 `ascServiceName[64]` 与 CSG `acServiceName[64]` 最大有效长度为 **63 字符 + `\0`**。保持 [`static_topology.go`](../../internal/server/topology/static_topology.go#L57-L58) 与 [`service_contract.go`](../../internal/server/topology/service_contract.go#L35) 的校验规则：
  - `ModuleService.ServiceName`：`^[A-Za-z0-9._-]{1,63}$`；
  - `ProtoServiceName`：`^[A-Za-z0-9._]{1,128}$`（`.pb` 契约名明确禁止 `-`）；
  - 当 `<package>.<service>-<instance>` 超过 63B 被 DOPRA 截断时（如早年 31B+31B 截断规则），`BaseServiceName` 长度可能小于完整 `.proto` 服务名，交由 §5 Tier 2 前缀截断启发规则兜底匹配。

---

## 5. 精准四级 `.pb` 自动撮合与解码器零配置回退

### 5.1 统一四级撮合算法（`CorrelateCatalogServices` & `/discovery` 共用）

合并并升级 [`catalog.go`](../../internal/server/topology/catalog.go#L1478-L1651) 与 [`live_cache.go`](../../internal/server/discovery/live_cache.go#L893-L898) 的匹配逻辑，抽离统一的纯匹配引擎函数：

| 级别 | 名称 | 匹配判定条件 | 置信度 & 写入策略 | 典型命中示例 |
| :---: | :--- | :--- | :--- | :--- |
| **Tier 1a** | **全名直中 (`EXACT`)** | `Parsed.Normalized` 精确命中已激活 `ProtoOperation.ServiceName` | `EXACT` ➔ **自动确认**写入 `proto_service_name` | `demo.account.AccountService` |
| **Tier 1b** | **结构化前缀直中 (`EXACT`)** | `Parsed.HasInstanceSuffix && Parsed.IsFullProtoFormat` 为真，且 `Parsed.BaseServiceName` 精确命中已激活 `ProtoOperation.ServiceName` | `EXACT` ➔ **自动确认**写入 `proto_service_name` 并触发解码器重载 | `demo.account.AccountService-AccountService`<br>`demo.account.AccountService-LocalAccountService`<br>`demo.payment.PaymentService-WeChat`<br>`demo.payment.PaymentService-Alipay` |
| **Tier 2** | **启发式唯一匹配 (`HEURISTIC`)** | 按以下严格优先级查找 `shortToServices`（全名/短名映射），**仅当命中集合基数 `== 1` 时生效**：<br>1. `Parsed.BaseServiceName` 命中短名索引；<br>2. 若 `len(Parsed.BaseServiceName) == 31`（DOPRA 31B 截断），按前缀匹配 `ProtoService` 唯一命中；<br>3. 历史旧命名兜底：`Parsed.InstanceName` 命中短名索引（兼容 `OrderServiceImpl-OrderService`） | `HEURISTIC` ➔ 写入 `proto_suggested_name`（**待确认建议**） | `PaymentService-WeChat` ➔ `demo.payment.PaymentService`<br>`RPCMonitorService-RPCMonitorService` ➔ `swp.rpc.RPCMonitorService`<br>`EquipmentDataCollectTrafficServ-EquipmentDataCollectTrafficServ` |
| **Tier 3** | **方法指纹 (`FINGERPRINT`)** | 已有录制 `RpcRecord.Operation` 集合覆盖某个已激活 `.pb` 服务接口数 `>= 80%` 且全局唯一 | `FINGERPRINT` ➔ 写入 `proto_suggested_name`（**待确认建议**） | 任意与 `.proto` 命名完全无关的自定义发布名 |

> **关键行为保证**：
> - `evaluateCatalogAndRadar` 在计算五态雷达的 `coveredProtoSvcs` 时，所有存在非 `RETIRED` 放置且经过 Tier 1a/1b 确认映射到 `demo.payment.PaymentService` 的实例，都会将 `demo.payment.PaymentService` 标记为已上线覆盖；从而**同时消除截图中“假无契约在线”与“假纸面未上线”双侧误报**；
> - `/discovery` 在未纳管（L0）阶段即调用同一撮合函数，实时展示「已匹配 (.pb) / 建议匹配 (.pb) / 未匹配」。

### 5.2 解码器零配置结构化回退（`decoder.Registry.LookupOperation`）

将 [`internal/server/decoder/registry.go`](../../internal/server/decoder/registry.go#L1725-L1767) 的查找链升级为四层（严格保证数据库显式 `ServiceAliases` 优先于结构化推导）：

1. **精确直查**：`compiled.Operations[serviceName + ":" + operation]`；
2. **显式别名映射**：`compiled.ServiceAliases[serviceName]`（来自人工确认 `ProtoServiceName` 或 `ServiceContract` 归属，支持将任意自定义名重定向至目标 `.pb`）；
3. **PID 后缀归一化重试**：若 `stripDecoderPIDSuffix(serviceName)` 与原名不同，对归一化名重试步骤 1、2；
4. **结构化前缀零配置回退（新增）**：调用 `parsed := ParseRuntimeServiceName(serviceName)`，当 `parsed.HasInstanceSuffix && parsed.IsFullProtoFormat` 时，依次检查：
   - `compiled.Operations[parsed.BaseServiceName + ":" + operation]`；
   - 或 `compiled.ServiceAliases[parsed.BaseServiceName]` 指向的契约操作；
   - 命中后返回克隆 `CompiledOperation`，`ServiceIgnorePaths` 按 **`ServiceIgnores[serviceName]` ➔ `ServiceIgnores[parsed.Normalized]` ➔ `ServiceIgnores[parsed.BaseServiceName]`** 顺序继承，确保既有实例级 Diff 忽略配置不丢失，未配置时可继承契约级默认忽略规则。

---

## 6. 单实例与多实例契约治理闭环及全链路修复规范

### 6.1 三类真实部署态的分级治理策略

在现网 `<服务名>-<实例名>` 模式下，平台需自然适配以下三种形态，既避免给普通单实例增加过度建模成本，又保证真正的多实例族能够丝滑收敛至 `ServiceContract`：

| 部署态 | 现网观测样例 | 推荐模型形态 | 架构收件箱识别与处置动作 |
| :--- | :--- | :--- | :--- |
| **A. 单实例服务** | 仅存在 `demo.account.AccountService-AccountService` 或仅存在 `...-LocalAccountService` | **`EXCLUSIVE`**（`contract_id = NULL`，`proto_service_name = demo.account.AccountService`） | 归类 `UNCLAIMED`，直接批量认领进业务模块（如 `AccountCore`），**无需强制建 `CONTRACT_LIB`** |
| **B. 同契约多实例族**（本次核心新增） | `demo.payment.PaymentService-WeChat` 与 `demo.payment.PaymentService-Alipay` 同时在线 | **`MULTI_IMPL`**（归属 `ServiceContract(demo.payment.PaymentService)`，各实例 `is_custom_service_name = true`，`impl_key = WeChat / Alipay`） | 归类 **`MULTI_INSTANCE_CONTRACT`**（同契约多实例候选组），支持**一键共建多实现契约**或**增量归入既有契约** |
| **C. 同名多宿主** | 两个不同 `ArchProcess` 都发布完全相同的 `demo.foo.BarService-BarService` | 保留 ADR-24 `MULTI_HOST` | 合并误拆进程或按进程拆分同名共享 `ServiceContract` |

### 6.2 架构收件箱多实例聚合成组与原子归并接口

1. **收件箱 `GET /api/arch/inbox` 增量聚合（[`inbox.go`](../../internal/server/topology/inbox.go)）**：
   - 在保留现有按 `ArchProcess` 分组的 `process_groups` 基础上，响应结构体新增 `contract_instance_groups: ContractInstanceGroupDTO[]` 与计数 `summary.multi_instance_count`；
   - **分组触发条件**（严格限权威 `SHARED + CONFIRMED` 环境 `ACTIVE` 放置）：
     - 同一已确认 `proto_service_name` 下存在 `>= 2` 个活跃的 `ModuleService` 实例，且其中至少 `1` 个尚未归入 `ServiceContract(service_name = proto_service_name)`；
     - **或**全库已存在 `ServiceContract(service_name = proto_service_name)`，而现网新发现了 `1` 个共享该 `proto_service_name` 且尚未挂入该契约的新实例（如新上线 `demo.payment.PaymentService-UnionPay`）。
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
     1. 校验每个 `service_id` 权威放置所在进程满足 I4（`module.arch_process_id ∈ {NULL, placement.arch_process_id}`），若为空则回填；校验 `definer_module` 为 `CONTRACT_LIB`（复用已有契约时需一致）；
     2. 查找或创建 `ServiceContract(service_name = contract_service_name)`；
     3. 对每个实例执行**原地无损更新**（**严禁删除/重建 `ModuleService` 行**，从而 100% 保留既有 `service_id`、历史 `RpcRecord`、`ServicePlacement`、`ProcessDependency` 与 `GoldenSuiteItem`）：更新 `module_id`、`contract_id`、`impl_key`、`is_custom_service_name = (service_name != contract.service_name)`、`proto_service_name = contract.service_name`、`claimed_at`、`claimed_by`；
     4. 若 `convert_dependents_to_dispatch = true`，将直连这些实例 `service_id` 的既有 `ModuleDependency` 自动升级并去重合并为指向 `contract.id` 的 `DISPATCH` 依赖；
     5. 提交后刷新 `decoder.Registry`，并异步投递 `REATTRIBUTE` 归因回补任务（覆盖全部实例 `service_name`）。

3. **依赖反向合成增强（[`dep_synthesis.go`](../../internal/server/topology/dep_synthesis.go)）**：
   - 当某消费进程订阅了已归属某 `ServiceContract` 的运行期实例（如 `PaymentService-WeChat`），反向依赖建议附加 `contract_id`、`contract_service_name`；
   - `DecideDependencySuggestion` 支持 `decision_scope = "DISPATCH"`（批准为契约分发依赖，自动合并去重并抑制同一契约下其他实例的重复建议）或 `"INSTANCE"`（批准为具体实现依赖）。

### 6.3 §2 全链路代码缺陷逐项修复规约

1. **修复 `ContractResolver` 别名覆盖与未知实例归属（[`contract_resolver.go`](../../internal/server/topology/contract_resolver.go#L93-L200)）**：
   - `LoadContractResolver` 严禁将多实现服务的 `ProtoServiceName` 写入 `aliasedImplMap`；
   - `exclusiveMap` 仅在某 `ProtoServiceName` 全库唯一对应 **1 条**独占 `ModuleService` 时才注册回退键（出现 `>= 2` 条独占服务共享同一 `.pb` 时不盲写回退）；
   - `ResolveDestinationFull` 在 Tier 2 未直接命中 `r.contracts[normKey]` 时，对 `parsed := ParseRuntimeServiceName(normKey)` 检查 `r.contracts[parsed.BaseServiceName]`；若命中则标定 `dstContractID` 并在无法匹配实例时返回 `(nil, &contractID)`（归入 `IMPL_UNRESOLVED`），避免隐式降级为完全未知服务。
2. **修复 F-27 合规审计误报（[`consistency.go`](../../internal/server/topology/consistency.go#L757-L768)）**：
   - 遍历 `deps` 时，当 `dep.Contract != nil` 且 `dep.ContractID != nil`，批量加载该 `ContractID` 下所有实现 `ModuleService` 的运行期 `ServiceName` 纳入 `allowedServices`。
3. **修复重放 CSG 下游展开遗漏（[`csg_exec.go`](../../internal/server/diff/csg_exec.go#L110-L120)）**：
   - 对 `dep.Contract != nil` 的 `DISPATCH` 依赖，除 `dep.Contract.ServiceName` 外，一并展开该契约下全部实现的运行期 `ServiceName`（含 `PaymentService-Alipay` / `PaymentService-WeChat`）。
4. **修复 MR 破坏性变更影响面漏查（[`breaking.go`](../../internal/server/decoder/breaking.go#L866-L879)）**：
   - `FindAffectedDependents` 查询 `ModuleService` 改为 `WHERE service_name IN ? OR proto_service_name IN ?`，并在 `BASE_LIB` 反向 import 闭包穿透逻辑中同步匹配 `closureSvcSet[ms.ProtoServiceName]`。
5. **修复活体接口文档子系统归属与血缘（[`extractor_service.go`](../../internal/server/protodoc/extractor_service.go#L87-L135), [`#L1230-L1320`](../../internal/server/protodoc/extractor_service.go#L1230-L1320)）**：
   - `resolveSubsystemMap` 增加按 `ms.proto_service_name` 关联子系统的 SQL 兜底分支（优先级：`ms.service_name` > `ms.proto_service_name` > `sc.service_name`）；
   - `ResolveServiceLineage` 将查询条件由 `service_name = ?` 扩展为 `service_name = ? OR proto_service_name = ?`（在非 `hasContract` 场景下若命中多条运行期实例，全部输出至 `Implementations` 并标明各自 `InstanceName` 与 `ServiceName`）。
6. **修复可认领目录与黄金用例覆盖口径（[`catalog.go`](../../internal/server/topology/catalog.go#L84-L162), [`#L1270-L1285`](../../internal/server/topology/catalog.go#L1270-L1285)）**：
   - `ListClaimableProtoServices` 按 `ms.ServiceName` 与 `ms.ProtoServiceName` 双键关联，准确反映多个实例或单一实例对 `.pb` 契约的认领状态；
   - `lookupCatalogServiceCoverage` 调整优先级为**先精确查实例 `serviceName`，仅在无记录时回退查 `protoServiceName`**，防止单个实例的黄金覆盖率错误透传至同契约其他实例。

---

## 7. 前端工作台 UX 与可视化呈现设计

1. **统一契约目录与五态雷达（[`UnifiedCatalogPane.tsx`](../../frontend/src/pages/ProtoSchemaWorkbenchPage/UnifiedCatalogPane.tsx)）**：
   - **「现网服务名」列分层排版**：利用前端等价的 `parseRuntimeServiceName` 工具函数，当存在 `-<实例名>` 时主行展示「契约基名」+「实例徽章」（例如 `demo.payment.PaymentService` + `[Alipay]`；默认实例显示淡色徽章 `[AccountService]`），次行以等宽小字展示完整线网名并支持一键复制；
   - **新增「按 .pb 契约分组」视图切换开关**（平铺列表 ↔ 契约分组折叠）：分组视图下，`demo.payment.PaymentService` 自动折叠聚合旗下 `Alipay`、`WeChat` 两个实例行，直观呈现「1 个契约 → N 个运行实例」拓扑映射与各实例独立覆盖率。
2. **现网发现工作台（[`DiscoveryProcessTreeTable.tsx`](../../frontend/src/pages/DiscoveryWorkbenchPage/DiscoveryProcessTreeTable.tsx)）**：
   - 进程展开后的服务子行同步展示「契约基名 + `[实例名]` 徽章」及基于四级撮合的 `.pb` 实时状态（「已匹配」/「建议匹配」/「未匹配」）。
3. **架构元素管理表单（[`ModuleContractDetailPane.tsx`](../../frontend/src/pages/ArchitectureWorkbenchPage/ModuleContractDetailPane.tsx#L329-L338)）**：
   - 将 `buildSuggestedPublishedName(contractSvcName, implKey)` 重构为 **`${contractSvcName}-${cleanKey}`**（如 `demo.payment.PaymentService-WeChat`）；
   - 服务名输入框下方实时展示 CROS 线网字节计数器（`N / 63 字节`），超限时前置拦截；
   - 新增/编辑独占服务时，提供快捷生成 `<protoService>-<instanceName>` 辅助按钮。
4. **架构收件箱（[`DiscoveryInboxPane.tsx`](../../frontend/src/pages/ArchitectureWorkbenchPage/DiscoveryInboxPane.tsx)）**：
   - 新增「同契约多实例」页签/筛选胶囊，集中展示 `contract_instance_groups`，支持在组内勾选多个实例并弹窗一键关联 `CONTRACT_LIB`、配置各模块与 `impl_key`（自动预填 `InstanceName`），或一键增量并入既有 `ServiceContract`。

---

## 8. Demo 与 `proto-sandbox` 全面重构蓝图

### 8.1 Demo 微服务命名映射表

为使本地靶场 100% 复刻真实生产环境，所有 Demo 进程全部切换为 **`<服务名>-<实例名>`** 发布与订阅（均远小于 63B 上限）：

| Demo 进程 | 端口 | 旧运行期服务名 | 新运行期服务名（`<服务名>-<实例名>`） | 长度 | 演示验证意图 |
| :--- | :---: | :--- | :--- | :---: | :--- |
| `sut-order` | `:9001` | `demo.order.OrderService` | **`demo.order.OrderService-OrderService`** | 36B | 网关核心默认实例命名 |
| `backend-account` | `:9002` | `demo.account.AccountService` | **`demo.account.AccountService-AccountService`**<br>（支持 `--instance=LocalAccountService` 切换） | 42B<br>(47B) | 覆盖默认单实例 & 定制单实例（`LocalAccountService`） |
| `backend-inventory` | `:9003` | `demo.inventory.InventoryService` | **`demo.inventory.InventoryService-InventoryService`** | 48B | 常规后端默认实例命名 |
| `backend-payment` (Alipay) | `:9004` | `demo.payment.ALIPAY_PaymentService` | **`demo.payment.PaymentService-Alipay`** | 34B | 多实现实例 A（`impl_key = Alipay`） |
| `backend-payment` (WeChat) | `:9005` | `demo.payment.WECHAT_PaymentService` | **`demo.payment.PaymentService-WeChat`** | 34B | 多实现实例 B（`impl_key = WeChat`） |

### 8.2 涉及改造的 `demo/` 清单

- [`demo/pkg/payment/service.go`](../../demo/pkg/payment/service.go)：`DefaultPublishedServiceName` 改为 `demo.payment.PaymentService-<Instance>`（内置规范化映射 `ALIPAY -> Alipay`、`WECHAT -> WeChat`，支持任意自定义实例名）；
- [`demo/cmd/backend-account/main.go`](../../demo/cmd/backend-account/main.go) & `service.go`、[`demo/cmd/backend-inventory/main.go`](../../demo/cmd/backend-inventory/main.go) & `service.go`：新增 `--instance`（默认 `AccountService` / `InventoryService`）与 `--service-name` 参数；
- [`demo/cmd/sut-order/main.go`](../../demo/cmd/sut-order/main.go) & [`service.go`](../../demo/cmd/sut-order/service.go)：默认发布 `demo.order.OrderService-OrderService`，新增 `--account-service`、`--inventory-service`、`--payment-alipay-service`、`--payment-wechat-service` CLI 覆写参数；
- [`demo/cmd/client/main.go`](../../demo/cmd/client/main.go) & [`tui.go`](../../demo/cmd/client/tui.go)：默认连接目标切为 `demo.order.OrderService-OrderService`；
- [`demo/pkg/protosandbox/seed.go`](../../demo/pkg/protosandbox/seed.go#L405-L424) & [`fixtures.go`](../../demo/pkg/protosandbox/fixtures.go#L375)：同步更新沙箱播种的 5 条 `ModuleService`（`ServiceName` 使用 `<服务名>-<实例名>`、`ProtoServiceName` 保持 `.pb` 全名、`IsCustomServiceName = true`）及 `payment.proto` 注释；
- [`demo/integration_test.go`](../../demo/integration_test.go)、[`demo/csg_integration_test.go`](../../demo/csg_integration_test.go)、[`demo/replay_readiness_e2e_test.go`](../../demo/replay_readiness_e2e_test.go)、[`demo/start.sh`](../../demo/start.sh)、[`demo/scripts/start_all.sh`](../../demo/scripts/start_all.sh)、[`demo/README.md`](../../demo/README.md) 同步更新。

### 8.3 改造后五态健康雷达预期收敛效果

Demo 与平台代码按本 ADR 落地后，在 `/proto-catalog` 页面中的呈现将收敛为：
- `demo.account.AccountService-AccountService`（或 `-LocalAccountService`）➔ `.pb` **自动已确认**（`demo.account.AccountService`）；
- `demo.inventory.InventoryService-InventoryService` ➔ `.pb` **自动已确认**（`demo.inventory.InventoryService`）；
- `demo.order.OrderService-OrderService` ➔ `.pb` **自动已确认**（`demo.order.OrderService`）；
- `demo.payment.PaymentService-Alipay` ➔ `.pb` **自动已确认**（`demo.payment.PaymentService` · 实例 `Alipay`）；
- `demo.payment.PaymentService-WeChat` ➔ `.pb` **自动已确认**（`demo.payment.PaymentService` · 实例 `WeChat`）；
- `demo.payment.PaymentService` ➔ **不再误报「纸面未上线」**，且在 `/architecture` 收件箱自动聚合为一个「同契约多实例待归并」卡片。

---

## 9. 分阶段实施路线图与 TDD 验收基线

后续正式实施拆分为 4 个递进阶段，前一阶段 `make test`、`make lint` 全绿后再推进下一阶段（涉及 DB 读写的 Go 单测严格使用 `code-common/backend/testdb.SetupIsolatedDB(t)`）：

| 阶段 | 范围 | 核心交付物与 TDD 必测基线 |
| :---: | :--- | :--- |
| **Phase 1** | **基础解析原语与单元测试** | 实现 `ParseRuntimeServiceName`（Go + TS 工具函数）；单测覆盖带包名全格式、短名、默认实例、多 `-` 实例名、31B 截断、PID 后缀、空串与异常边界 |
| **Phase 2** | **撮合、解码与全链路修复** | 升级 `catalog.go` 四级撮合、`live_cache.go`、`decoder.Registry` 零配置回退及 `ServiceIgnores` 继承；修复 `ContractResolver`、`consistency.go`、`csg_exec.go`、`breaking.go`、`extractor_service.go`；补齐全部隔离 DB 单测 |
| **Phase 3** | **多实例治理闭环与前端升级** | 实现 `inbox.go` `contract_instance_groups`、`claim-multi-instance` 原子事务接口、`dep_synthesis.go` `DISPATCH` 建议；落地 `/proto-catalog`、`/discovery`、`/architecture` 前端分层展示与契约分组视图 |
| **Phase 4** | **Demo 与沙箱全量切换验证** | 升级 `demo/` 微服务、`proto-sandbox` 种子、脚本与集成测试；跑通 `make test`、`make lint`、`make build` 及 Demo 集群全链路 E2E 验证 |

---

## 10. 待评审拍板的开放问题 (Open Questions)

在启动 Phase 1 编码前，需由研发与架构负责人确认以下三项边界策略：

| 编号 | 议题 | 候选方案与权衡 |
| :---: | :--- | :--- |
| **Q1** | **无 package 短名（如 `PaymentService-WeChat`）在全库短名唯一命中时的处理级别** | - **方案 A（推荐 · 保守稳妥）**：写入 `proto_suggested_name`（`HEURISTIC` 待确认建议），经人工或收件箱确认后再用于解码与归因，避免跨子系统同名短名将来新增时产生误绑定；<br>- **方案 B（激进省事）**：当全库仅有一个 `.pb` 服务匹配该短名时直接按 `EXACT` 自动确认并启用零配置解码。 |
| **Q2** | **同一个业务模块 (`Module`) 是否会同时提供同一服务的多个实例？** | - 例如同一个 `AccountModule` 是否会同时发布 `AccountService-AccountService` 与 `AccountService-LocalAccountService`？<br>- 若存在此需求：作为多实现契约归并时，需评估放宽 `ADR-16` 的 `UNIQUE(contract_id, module_id)`（仅保留 `UNIQUE(contract_id, impl_key)`）；若仅归属不同模块（如 `AlipayModule` / `WeChatModule`），则现有约束完全适用。 |
| **Q3** | **历史命名兼容边界** | - 现网是否仍存留少量旧格式名（如无 `-实例名` 的裸名、下划线前缀名或 `<ImplClass>-<Service>` 历史名）？<br>- 本设计在 Tier 2 保留了后段兜底、在 `decoder.Registry` 保留了 `ProtoServiceName` 显式别名最高优先级，同时建议在 Demo 与新接入环境彻底切为 `<服务名>-<实例名>`。 |
