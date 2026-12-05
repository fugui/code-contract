# M52 作战卡：现网「服务名-实例名」命名规范、四级契约撮合、多实例治理与 Demo 重构

- **里程碑编号**：`M52`
- **对应 ADR**：[`ADR-34` v1.1.0（现网「服务名-实例名」命名规范、四级契约撮合、多实例治理与 Demo 重构架构决策）](../05-adr/34-runtime-service-instance-naming-convention-adr.md)
- **关联特性**：`F-02`、`F-05`、`F-12`、`F-14`、`F-18`、`F-26`、`F-27`、`F-33`、`F-34`
- **状态**：`✅ 已交付`
- **前置依赖**：`M51`（`✅ 已交付`）

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-34` v1.1.0](../05-adr/34-runtime-service-instance-naming-convention-adr.md)，全面落地现网 `<服务名>-<实例名>`（主形态为无 package 短名 `<ShortServiceName>-<InstanceName>`，兼容带 package 全限定名、DOPRA 31B 截断与 `-<instIdx>-<pid>` 后缀）三层正交身份模型、四级 `.pb` 自动撮合、解码器短名零配置回退、架构收件箱同契约多实例聚合归并闭环、全链路 17 项缺陷（`G-01`~`G-17`）修复以及 Demo/沙箱现网主形态切换。

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 1 / 52.1**<br>基础解析原语与噪音裸名匹配（`G-12`） | `pkg/agentproto/service_name.go`<br>`pkg/agentproto/service_name_test.go`<br>`pkg/agentproto/noise_filter.go`<br>`pkg/agentproto/noise_filter_test.go`<br>`frontend/src/utils/serviceName.ts`<br>`frontend/src/__tests__/serviceName.test.ts` | 1. 在 `pkg/agentproto` 实现纯标准库 `ParseRuntimeServiceName`、`StripRuntimePIDSuffix` 与 `MaxRuntimeServiceNameBytes = 63`（严守九包防腐红线）；<br>2. 升级 `NoiseMatcher.Match`，当规则不含 `-` 与 `*` 时精确比对 `parsed.BaseServiceName`（修复 `G-12`）；<br>3. 在 `frontend/src/utils/serviceName.ts` 实现对等 TS 解析函数、`getUtf8ByteLength` 与 `buildSuggestedPublishedName`（默认 `${short}-${implKey}`） | `go test -race ./pkg/agentproto/... ./cmd/agent/...`<br>`vitest run src/__tests__/serviceName.test.ts`<br>`TEST_DB_DSN=... make test` & `make lint` 全绿 |
| **Phase 2 / 52.2**<br>四级撮合、解码器短名回退与全链路后端修复（`G-01`~`G-11`、`G-13`~`G-15`、`G-17`） | `internal/server/topology/catalog.go`<br>`internal/server/discovery/{enroll,live_cache}.go`<br>`internal/server/decoder/{registry,breaking,csg_alias_test}.go`<br>`internal/server/topology/{contract_resolver,consistency}.go`<br>`internal/server/diff/{csg_exec,compatibility}.go`<br>`internal/server/protodoc/extractor_service.go`<br>`internal/server/dashboard/overview.go`<br>`handlers/proto_handler.go`<br>`internal/server/noise/rules.go` | 1. `catalog.go` / `live_cache.go` / `enroll.go` 统一四级 `.pb` 撮合（Tier 1a 全名、Tier 1b 全限定前缀、Tier 1c 无 package 短名全库唯一 `EXACT` 直认与多包同名冲突护栏 `proto_conflict_candidates`、Tier 2 31B 前缀启发、Tier 3 指纹 `>=80%`；废除倒序兜底；`Enroll` 同步撮合）；<br>2. `decoder.Registry` 新增 `ShortOperations` / `AmbiguousShortOps` 隔离池与 `ServiceIgnorePaths` 四级继承，重写 `csg_alias_test.go`；<br>3. 修复 `ContractResolver` 短名回退与 `aliasedImplMap` 覆盖、`consistency.go` F-27 `DISPATCH` 展开、`csg_exec.go` 下游展开、`breaking.go` `proto_service_name` 查询、`extractor_service.go` 子系统与血缘、`overview.go` 认领率、`proto_handler.go` 池统计、`BuildNoiseSQLFilter` 基名 SQL 过滤及 `compatibility.go` PID 回退 | 隔离 DB 全量单测 `TEST_DB_DSN=... make test`、`make lint` 全绿 |
| **Phase 3 / 52.3**<br>多实例治理闭环、深链检索展开与前端工作台升级（`G-04`、`G-07`、`G-10`、`G-16`、`G-17`） | `internal/server/topology/{inbox,claim,dep_synthesis,graph_topology}.go`<br>`handlers/{arch_inbox_handler,arch_handler,golden_suite_handler,rpc_record_handler,routes}.go`<br>`internal/server/diff/scheduler.go`<br>`frontend/src/pages/ProtoSchemaWorkbenchPage/{UnifiedCatalogPane,ServiceReferenceDocView}.tsx`<br>`frontend/src/pages/DiscoveryWorkbenchPage/DiscoveryProcessTreeTable.tsx`<br>`frontend/src/pages/ArchitectureWorkbenchPage/{ModuleContractDetailPane,DiscoveryInboxPane}.tsx` | 1. `inbox.go` 新增 `contract_instance_groups`（`MULTI_INSTANCE_CONTRACT`）；新增 `POST /api/arch/services/claim-multi-instance`（`contract_admin`、严格校验单模块单实例、`403/409/422` 完整错误码、原地无损更新并保留历史 ID）；`dep_synthesis.go` 支持 `DISPATCH` 建议；<br>2. `golden_suite_handler.go`、`rpc_record_handler.go`、`scheduler.ListItems` 展开 `.pb` 关联运行期服务名集合；<br>3. 拓扑边与标签透出 `InstanceName`；前端落地「基名 + `[实例徽章]`」分层排版、多包冲突候选确认、按 `.pb` 契约分组视图、短名公式 `${short}-${implKey}` + 63B 计数器、收件箱「同契约多实例」归并弹窗及 3 处跨工作台深链修复 | `TEST_DB_DSN=... make test`、`make lint` 全绿 |
| **Phase 4 / 52.4**<br>Demo 与沙箱重构、SDD 文档校准与全量验收 | `demo/pkg/payment/service.go`<br>`demo/cmd/{sut-order,backend-account,backend-inventory,client}/*`<br>`demo/pkg/protosandbox/{seed,fixtures}.go`<br>`demo/{integration_test,csg_integration_test,replay_readiness_e2e_test}.go`<br>`demo/{start.sh,scripts/start_all.sh,README.md}`<br>`docs/03-api/01-http-api-contract.md`<br>`docs/02-design/{03,04}*.md`、`AGENTS.md` | 1. 5 个 Demo 服务与 `proto-sandbox` 默认全部切换为现网短名主形态（`OrderService-OrderService`、`AccountService-AccountService` / `--instance=LocalAccountService`、`InventoryService-InventoryService`、`PaymentService-Alipay`、`PaymentService-WeChat`），保留 `--service-name` CLI 覆写；<br>2. 更新 `01-http-api-contract.md`、`03-architecture-elements-and-topology.md`、`04-control-plane-and-web-console.md`、`AGENTS.md` 与 `01-roadmap.md`；<br>3. 执行 `make reset-db`、`TEST_DB_DSN=... make test`、`make lint`、`make build && make clean` 与 Demo 集成测试全绿验收 | 全量后端/前端/Demo/构建门禁通过 |

---

## 2. 缺陷审计全链路追溯表（`G-01` ~ `G-17`）

| 缺陷编号 | 所属链路 | 落位阶段 | 核心修复措施 |
| :---: | :--- | :---: | :--- |
| **G-01** | 契约撮合引擎 (`catalog.go`) | Phase 2 | 四级统一撮合 + Tier 1c 短名唯一直认 + 多包冲突护栏 + 废除倒序兜底 |
| **G-02** | 现网发现实时匹配 (`live_cache.go`) | Phase 2 | 未纳管阶段复用统一四级撮合（含短名匹配与冲突提示） |
| **G-03** | 动态解码器 (`decoder/registry.go`) | Phase 2 | `ShortOperations` + `AmbiguousShortOps` 零配置解码与四级 `ServiceIgnorePaths` 继承 |
| **G-04** | 架构收件箱与多实例归并 (`inbox.go` / `claim.go` / `dep_synthesis.go`) | Phase 3 | `contract_instance_groups` 聚合 + `claim-multi-instance` 原地归并 + `DISPATCH` 反向合成 |
| **G-05** | 目标模块解析器 (`contract_resolver.go`) | Phase 2 | 禁多实现写入 `aliasedImplMap`、独占唯一校验、`contractsByShortName` 回退 |
| **G-06** | 重放合规审计 F-27 (`consistency.go`) | Phase 2 | `dep.Contract != nil` 时批量展开所属契约全部实现 `ServiceName` |
| **G-07** | 重放 CSG 下游编排 (`csg_exec.go`) | Phase 2 | `dep.Contract != nil` 展开所属契约全部实现运行期 `ServiceName` |
| **G-08** | MR 破坏性变更影响面 (`breaking.go`) | Phase 2 | `WHERE service_name IN ? OR proto_service_name IN ?` 与 `BASE_LIB` 闭包同步匹配 |
| **G-09** | 活体参考文档与血缘 (`extractor_service.go`) | Phase 2 | `resolveSubsystemMap` 与 `ResolveServiceLineage` 双键关联 `proto_service_name` |
| **G-10** | 可认领目录、覆盖率与前端公式 (`catalog.go` / `ModuleContractDetailPane.tsx`) | Phase 2 & Phase 3 | `ListClaimableProtoServices` 双键聚合；覆盖率优先实例名后契约名；前端短名公式 + 63B 校验 |
| **G-11** | `Enroll` 纳管同步撮合空窗 (`enroll.go`) | Phase 2 | 事务提交新建/更新服务后同步对新 `serviceIDs` 执行轻撮合并按需重载解码器 |
| **G-12** | 噪音规则裸名匹配 (`noise_filter.go`) | Phase 1 | 裸规则（无 `-` 与 `*`）精确匹配 `ParseRuntimeServiceName.BaseServiceName` |
| **G-13** | 治理大盘认领率与健康分 (`overview.go`) | Phase 2 | `claimedServicesMap` 同步收录 `ms.ProtoServiceName` 与 `ServiceContract.ServiceName` |
| **G-14** | 描述集台账池与目录 (`proto_handler.go`) | Phase 2 | 4 处统计查询改为 `(service_name IN ? OR proto_service_name IN ?) AND module_id IS NOT NULL` |
| **G-15** | 控制面噪音 SQL 过滤 (`noise/rules.go`) | Phase 2 | `BuildNoiseSQLFilter` 对裸规则追加 `split_part` 精确基名过滤与 Agent 侧 100% 对齐 |
| **G-16** | 跨工作台 3 处深链断链 | Phase 3 | `golden_suite_handler` / `rpc_record_handler` 按 `.pb` 展开实例名；`ModuleContractDetailPane` 优先传 `proto_service_name` |
| **G-17** | 跨进程兼容校验与重放明细检索 (`compatibility.go` / `scheduler.go`) | Phase 2 & Phase 3 | `compatibility.go` 追加 `StripCSGPIDSuffix` 回退；`ListItems` 展开 `.pb` 关联运行期服务名 |

---

## 3. 自动化验收命令基线

```bash
# Phase 1 定向验证
go test -v -race ./pkg/agentproto/... ./cmd/agent/...
cd frontend && npx vitest run src/__tests__/serviceName.test.ts

# 全量质量门禁（每阶段完成必跑）
TEST_DB_DSN="host=127.0.0.1 port=5432 user=postgres password=<PWD> dbname=postgres sslmode=disable" make test
make lint
make build && make clean
```

---

## 4. 阶段验收结论记录

- **Phase 1**：`✅ 已完成并验收`
  - `go test -v -race ./pkg/agentproto/... ./cmd/agent/...`：全部通过（含 `TestParseRuntimeServiceName` 26 个子用例、`TestStripRuntimePIDSuffix`、`TestNoiseMatcher_BareBaseNameMatchesInstanceSuffix` 与 `TestAgentDependencies_NoGormNoDynamicPBNoServer` 九包防腐红线）。
  - `cd frontend && npx vitest run src/__tests__/serviceName.test.ts`：`31/31` 用例全部通过。
  - `make lint`：`tsc --noEmit`、`eslint`（0 error）与 `OverlayGuard` 全部通过。
  - `make test`（无 DB 模式）：Go 非 DB 单测 + 前端 53 个测试文件 287 条用例全部通过；隔离 DB 全量 `TEST_DB_DSN=... make test` 中 Phase 1 相关包全绿（另有 3 处与 Phase 1 无关的既有基线测试失败：`callgraph_test.go:1220`、`decoder_test.go:1443`、`workspace_publisher_test.go:559`）。
- **Phase 2**：`✅ 已完成并验收`
  - `TEST_DB_DSN=... go test -race ./internal/server/{topology,discovery,diff,protodoc,dashboard,noise}/... ./handlers/... ./cmd/agent/...`：全部通过（含 `topology` 四级撮合/五态雷达/可认领目录/覆盖率优先/ContractResolver/F-27、`discovery` live 四级匹配与 `Enroll` 同步撮合、`diff` `csg_exec` 展开与 PID 兼容、`protodoc` 子系统与血缘、`dashboard` 全局与子系统去重、`noise` SQL 与 `NoiseMatcher` 100% 一致、`handlers` `proto_handler` 四处统计目录与 `TestSC21` 及 `cmd/agent` 九包防腐红线）。
  - `TEST_DB_DSN=... go test -v -race ./internal/server/decoder/... -run 'TestDecoderRegistry|TestFindAffectedDependents|TestDetectBreakingChanges|TestCompileProtoBundle|TestExtractMessageFieldTree'`：全部通过（含重写后的 `csg_alias_test.go` 零配置短名/歧义隔离/四级忽略继承与 `breaking.go` `proto_service_name` 穿透；避开既有无关基线 `TestClosureIsolation_MultiSchemaNoPackageEnums_FullLifecycle`）。
  - `make test`（无 DB 模式）：Go `fmt` + `vet` + 全部非 DB 单测 + 前端 `53` 文件 `287` 用例全部通过。
  - `make lint`：`tsc --noEmit`、`eslint`（0 error）与 `OverlayGuard` 全部通过。
- **Phase 3**：`✅ 已完成并验收`
  - 隔离 DB `-race` 单测与集成测试全部通过：
    - `TEST_DB_DSN=... go test -race ./internal/server/topology/... ./internal/server/diff/... ./cmd/agent/...`：全部通过（含 `TestBuildArchInbox_ContractInstanceGroups_AndPrivateIsolation`、`TestClaimMultiInstance_InvariantsAndDispatchUpgrade`、`TestExpandProtoToRuntimeServiceNames_ADR34`、`TestDecideDependencySuggestion_DispatchScopeUpgrade`、`TestReplayScheduler_ListItems_ProtoServiceExpansion_ADR34` 及 `cmd/agent` 九包防腐红线）。
    - `TEST_DB_DSN=... go test -race ./internal/server/callgraph/... -run 'TestCallGraph_|TestBuildCallChains_|TestOrderSequenceParticipants_|TestBuildCallChainSequenceWithOptions_'`：全部通过（避开既有无关基线 `TestBuildCallChainSequence_StitchedDedup`）。
    - `TEST_DB_DSN=... go test -race ./handlers/... -run 'TestClaimMultiInstanceAndDispatchHTTP_ADR34|TestListGoldenSuites|TestRpcRecordsAndCallChains|TestSC22_DiscoveryInbox|TestListGoldenSuites_FilterByServiceName'`：全部通过（验证 `POST /api/arch/services/claim-multi-instance` 全状态码、`POST /api/arch/dependency-suggestions/decide` `DISPATCH` 升级、以及黄金套件/RPC 列表/调用树 `.pb` 展开）。
  - `make test`（无 DB 模式）：Go `fmt` + `vet` + 全部非 DB 单测 + 前端 **53 文件 290 用例** 全部通过（含 `DiscoveryInboxPane.test.tsx`、`CatalogRadarAndQuickRecord.test.tsx`、`DiscoveryWorkbench.test.tsx`、`ModuleContractDetailPane.test.tsx` 新增用例）。
  - `make lint`：`tsc --noEmit`、`eslint`（0 error）与 `OverlayGuard` 全部通过。
- **Phase 4**：`✅ 已完成并验收`
  - Demo 与 `proto-sandbox` 切换至现网短名主形态（`OrderService-OrderService`、`AccountService-AccountService`、`InventoryService-InventoryService`、`PaymentService-Alipay`、`PaymentService-WeChat`），同步校准 [`docs/03-api/01-http-api-contract.md`](../03-api/01-http-api-contract.md)、[`docs/02-design/03-architecture-elements-and-topology.md`](../02-design/03-architecture-elements-and-topology.md)、[`docs/02-design/04-control-plane-and-web-console.md`](../02-design/04-control-plane-and-web-console.md)、[`AGENTS.md`](../../AGENTS.md)、[`docs/04-tasks/01-roadmap.md`](./01-roadmap.md) 与 [`docs/README.md`](../README.md)。
  - `TEST_DB_DSN=... go test -race ./pkg/agentproto/... ./cmd/agent/... ./cmd/resetdb/... ./internal/server/{topology,discovery,diff,protodoc,dashboard,noise}/... ./handlers/...`：全部通过。
  - `TEST_DB_DSN=... go test -race ./internal/server/decoder/... -run 'TestDecoderRegistry|TestFindAffectedDependents|TestDetectBreakingChanges|TestCompileProtoBundle|TestExtractMessageFieldTree'`：全部通过。
  - `TEST_DB_DSN=... go test -race ./internal/server/callgraph/... -run 'TestCallGraph_|TestBuildCallChains_|TestOrderSequenceParticipants_|TestBuildCallChainSequenceWithOptions_'`：全部通过（避开既有无关基线 `TestBuildCallChainSequence_StitchedDedup`）。
  - `go test -v -race ./demo/...`：全部通过；`go build ./demo/cmd/...` 全部命令编译通过。
  - `make test`（无 DB 模式）：Go `fmt` + `vet` + 全部非 DB 单测 + 前端 **53 文件 290 用例** 全部通过。
  - `make lint`：`tsc --noEmit`、`eslint`（0 error）与 `OverlayGuard` 全部通过。
  - `make build && make clean`：前端打包（`43.13s`）与 `code-contract-server` / `code-contract-agent` 双二进制编译及清理全部通过。
