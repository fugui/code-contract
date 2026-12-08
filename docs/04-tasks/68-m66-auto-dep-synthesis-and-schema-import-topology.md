# M66 作战卡：逻辑依赖自动合成、`SCHEMA_IMPORT` 分层图层与拓扑自动生长

- **里程碑编号**：`M66`（`ADR-38` P2）
- **对应 ADR**：[`ADR-38` v0.2.1](../05-adr/38-proto-ownership-materialization-and-automated-topology-adr.md) & [`ADR-17` v1.0.0](../05-adr/17-topology-single-layer-drilldown-and-layout-ux-adr.md)
- **关联特性**：`F-04`、`F-05`、`F-60`（端到端场景 `SC-39`）
- **状态**：`✅ 已交付`
- **前置依赖**：`M64`（P0）、`M65`（P1）全部验收通过；本阶段严格**零新增物理表**（维持 `48` 张 `contract_*` 自有表），仅对 `contract_module_dependencies` 幂等扩展 1 列 `dep_source`；明确不实施 `TODO-1`（跨 Agent 多机依赖解析）与 `TODO-2`（源码侧 C++ 消费者静态扫描）。

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-38`](../05-adr/38-proto-ownership-materialization-and-automated-topology-adr.md) §2 (`D5`, `D6`)、§6.2 ~ §6.3 及 §7 `P2` 规划，打通“自动认领/绑定 → 单模块高置信逻辑依赖自动合成 → 拓扑自动生长渲染 + `SCHEMA_IMPORT` 只读叠加图层 + 原地改判锁定”全链路：

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 2 / 66.1**<br>`ModuleDependency.dep_source` 列与约束 | `models/arch.go`<br>`models/db.go`<br>`models/models_test.go` | 1. `models.ModuleDependency` 新增 `dep_source VARCHAR(24) NOT NULL DEFAULT 'MANUAL'`（常量 `DepSourceManual`、`DepSourceAutoCSGSynth`、`DepSourceAutoRPCAttr`）；<br>2. `models/db.go` 幂等追加 CHECK 约束 `chk_contract_dep_source` (`dep_source IN ('MANUAL','AUTO_CSG_SYNTH','AUTO_RPC_ATTR')`)；<br>3. 严守 `chk_contract_dep_target_xor` 与跨产品一致性。 | `TestModuleDependencySourceConstraint_ADR38` 全绿 |
| **Phase 2 / 66.2**<br>`dep_synthesis` 单模块自动合成引擎与决策锁定保护 | `internal/server/topology/dep_synthesis.go`<br>`internal/server/topology/dep_synthesis_test.go`<br>`internal/server/discovery/enroll.go`<br>`internal/server/topology/graph_topology.go` | 1. 新增 `AutoSynthesizeSingleModuleDependencies(ctx, db, productID)`：当 `global.ownership_attribution.auto_synthesize_single_module_dep == true` 时，筛选 `SHARED + CONFIRMED` 环境下消费进程仅绑 1 个 `BUSINESS` 模块、目标 `Service` 已模块级认领（非自环）的活跃 `ProcessDependency`（`CSG_SUB`）；<br>2. 严格校验：`ValidateDependencyGuard`（分层防倒挂 + 防成环）、跳过已存在边、**严格跳过 `contract_dependency_decisions` 中已有 `IGNORED` 或 `VIOLATION` 裁决的 `(consumer_element_id, service_id)` 元组**（`O-4`）；自动落库标 `dep_source = 'AUTO_CSG_SYNTH'`；<br>3. 多模块聚合进程继续结合 Stage 2 RPC 调用链归因产出 `DepSuggestionDTO`；<br>4. 在 `Enroll` 末尾及拓扑对账时联动触发；`graph_topology.go` 的边 DTO 透出 `dep_source` 与 `decision_locked` 标记。 | `TestAutoSynthesizeDependencies_SingleModule_LayerGuard_AndIgnoredViolationLock` 全绿 |
| **Phase 2 / 66.3**<br>`GET /api/topology/schema-imports` 跨模块引用图层接口 | `internal/server/topology/schema_imports.go`<br>`internal/server/topology/schema_imports_test.go`<br>`handlers/topology_schema_imports_handler.go`<br>`handlers/routes.go`<br>`handlers/architecture_guard_test.go` | 1. 实现 `BuildSchemaImportGraph(ctx, db, productID, subsystemID, includeBaseLib)`：扫描当前产品活跃非外部副本 `ProtoFile`（`is_deleted = false AND is_external_copy = false` 且 `owner_match_status IN ('MATCHED_EXACT','MATCHED_REPO_ROOT')`），解析 `ImportsJSON` 映射目标权威 `ProtoFile` 的 `owner_element_id`；<br>2. 仅输出跨不同模块（`source_module_id != target_module_id`）的只读模型引用边（含 `import_paths[]` 与 `file_count`），默认过滤 `CONTRACT_LIB`/`BASE_LIB` 可通过 `?include_base_lib=true` 展开；**严禁写入 `contract_module_dependencies`**（`D6` / `Q4`）；<br>3. 注册 `GET /api/topology/schema-imports`（`prod` 组 `JWT + ProductCtx`），验证 `401` 与产品隔离。 | `TestSchemaImportsAPI_CrossModuleOnly_ZeroPollutionToModuleDeps` 与 `TestArchitectureGuard_RBACAndRouteHygiene` 全绿 |
| **Phase 2 / 66.4**<br>前端 `/topology` 自动/锁定徽章、原地改判与 `SCHEMA_IMPORT` 图层 | `frontend/src/api/topology.ts`<br>`frontend/src/types/topology_graph.ts`<br>`frontend/src/pages/TopologyWorkbenchPage/`<br>`frontend/src/__tests__/TopologyAutomationM66.test.tsx` | 1. `/topology` 边渲染支持 `自动推导`（`AUTO_CSG_SYNTH`）与 `人工锁定`（`MANUAL`）徽章（100% `--color-*` Token）；<br>2. 边详情/右键动作支持管理员原地改判为 `忽略 (IGNORED)` 或 `违规 (VIOLATION)`（调用 `/api/arch/dependency-suggestions/decide` 并记录决策锁，刷新画布后永久不复活）；<br>3. 工具栏「筛选与图层」Popover 新增独立开关 `显示 Proto 模型引用 (SCHEMA_IMPORT)`：开启时异步拉取 `GET /api/topology/schema-imports` 并以虚线只读图层叠加，与业务 RPC 依赖边视觉严格隔离且不参与分层告警混淆。 | `TopologyAutomationM66.test.tsx`、`make lint` 全绿 |
| **Phase 2 / 66.5**<br>`SC-39` 全链路端到端验收与附录 A 回归 | `e2e_adr38_topology_test.go` | 构造端到端闭环场景 `TestSC39_ProtoOwnershipToAutomatedTopologyEndToEnd`：从 `code-bench (repo_id, subdirectory)` + Git Sync 归属物化（含 68 仓模式子系统回退与双仓重复供给）→ Tier 1c `SupplyHint` 消歧 → CSG `Enroll` 同步自动认领 + 高置信进程自动绑定 → 单模块 `ProcessDependency` 自动合成 `ModuleDependency` → 拓扑图输出 + `SCHEMA_IMPORT` 独立叠加 + 人工改判 `IGNORED`/`VIOLATION` 防覆写；重跑 `SQL-1 ~ SQL-5` 校验零漂移。 | `TestSC39_ProtoOwnershipToAutomatedTopologyEndToEnd` 与全量 `make test && make lint && make build` 全绿 |

---

## 2. 自动化验收命令基线

```bash
make build
make lint
TEST_DB_DSN="host=127.0.0.1 port=5432 user=postgres password=<PWD> dbname=postgres sslmode=disable" make test
make clean-bin
```

---

## 3. 准出验收标准 (Exit Gate / AC)

1. 接入环境完成一轮发现与配置开启后，`/topology` 自动长出模块间服务供给与 `AUTO_CSG_SYNTH` 逻辑依赖边，无需人工逐一点击认领与画线。
2. 人工标注 `IGNORED` 或 `VIOLATION` 的边（`contract_dependency_decisions`）在后续重复 `Enroll` / `AutoSynthesize` 中永久不被覆盖复活。
3. Proto `import` 跨模块引用通过 `/api/topology/schema-imports` 与独立叠加图层隔离呈现，100% 不污染 `contract_module_dependencies` 及分层合规审计。
4. `SC-39` 端到端用例与全仓 `make test`、`make lint`、`make build` 全部零警告通过。

## 4. 实测验收记录 (2026-12-08)

- `66.1`：`TEST_DB_DSN="..." go test -v ./models -run 'TestModuleDependencySourceConstraint_ADR38|TestArchitectureGuard'` 全绿（`OwnModels == 47`，`chk_contract_dep_source` 生效）。
- `66.2`：`TEST_DB_DSN="..." go test -v ./internal/server/topology -run 'TestAutoSynthesizeDependencies|TestDepSynthesis|TestBuildTopologyGraph'` 全绿（单模块 `AUTO_CSG_SYNTH` 合成、`layer_guard` 跳过、多模块跳过、`IGNORED`/`VIOLATION` 决策锁与 `GraphEdge.dep_source`/`decision_locked` 透出）。
- `66.3`：`TEST_DB_DSN="..." go test -v ./internal/server/topology ./handlers -run 'TestSchemaImports|TestArchitectureGuard'` 全绿（`GET /api/topology/schema-imports` 仅聚合跨模块 `ImportsJSON` 且零写入 `contract_module_dependencies`）。
- `66.4`：`cd frontend && npx vitest run src/__tests__/TopologyAutomationM66.test.tsx` 4/4 通过（`SCHEMA_IMPORT` 虚线青色样式、环路隔离、工具栏开关与管理员原地改判动作）。
- `66.5`：`TEST_DB_DSN="..." go test -v . -run TestSC39_ProtoOwnershipToAutomatedTopologyEndToEnd` 通过；`go vet ./...`、`make lint`（0 errors，`lint-arch` 全绿）、`TEST_DB_DSN="..." make test`（后端全包 + 前端 61 文件 / 326 项 Vitest 全绿）及 `make build && make clean-bin` 全绿。
