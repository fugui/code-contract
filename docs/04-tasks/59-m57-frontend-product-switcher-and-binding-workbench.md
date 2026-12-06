# M57 作战卡：前端全局产品切换器、绑定工作台重塑与全链路验收

- **里程碑编号**：`M57`
- **对应 ADR**：[`ADR-36` v1.2.0（逻辑架构归口 code-bench、全产品域隔离、现网发现驱动物理架构与 N:M 物理绑定架构决策）](../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md)
- **关联特性**：`F-01`~`F-05`、`F-15`、`F-15.3`、`F-15.5`、`F-24`、`F-36`~`F-39`
- **状态**：`✅ 已交付`
- **前置依赖**：`M53` ~ `M56`

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-36` v1.2.0](../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) §7，在嵌入与独立双模式下落地顶栏全局「产品/系统」切换器、全链路 `X-Product-Id` Header 注入与客户端缓存/SSE 分产品隔离；将 `/architecture` 从“逻辑元素录入台”彻底重塑为「逻辑-物理绑定与治理台」；完成 `/topology` 物理动态聚类、`HYBRID_PROCESS` 混合边、`/discovery`、`/proto-pipeline`、`/agents`（移除 v1 导入抽屉）、`/admin/settings`、`/dashboard` 与 `NotificationBell` 全量适配及端到端收口验收。

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 5 / 57.1**<br>全局产品切换器、`ProductContext` 与 API/SSE/缓存隔离 | `frontend/src/context/ProductContext.tsx`（新增）<br>`frontend/src/components/ProductSwitcher/ProductSwitcher.tsx`（新增）<br>`frontend/src/{App.tsx,components/WorkspaceUtilityHeader/WorkspaceUtilityHeader.tsx}`<br>`frontend/src/api/{client,arch,schema,sse}.ts`<br>`frontend/src/pages/ProtoSchemaWorkbenchPage/docClientCache.ts`<br>`frontend/src/components/ArchCanvas/layout/layoutPersistence.ts`<br>`frontend/src/types/arch.ts` | 1. 顶栏双模挂载 `ProductSwitcher`（`GET /api/arch/products`、URL `?product_id=` + `localStorage` 同步、单产品只读、切换清空拓扑/文档缓存并重连 SSE）；<br>2. `apiRequest`、`apiRequestWithErrorPayload` 及 3 处直连 `fetch()`（`getTopologyGraph`、`downloadProtoSchema`/`exportProtoDocsMarkdown`、`sse.ts`）全面携带 `X-Product-Id` / `product_id`；<br>3. 更新 `arch.ts` 移除旧逻辑 CRUD，新增 `/arch/products`、`/arch/elements/tree`、`/arch/profiles`、`/arch/bindings*`、`/arch/binding-recommendations*` | `vitest` 测试覆盖 `ProductContext`、Header 注入、SSE 分产品流键与缓存清理 |
| **Phase 5 / 57.2**<br>`/architecture` 逻辑-物理绑定与治理台重塑 | `frontend/src/pages/ArchitectureWorkbenchPage/{ArchitectureWorkbenchPage,SubsystemGroupTreePanel,ModuleContractDetailPane,ArchProcessTreePanel,ArchProcessDetailPane,DiscoveryInboxPane,DiscoveryInboxParts,inboxLogic}.tsx` | 1. 左树切换只读 `elements/tree`（支持无 `group` 直挂、显示进程数/层级/`CONTRACT_LIB`/推荐气泡/`DETACHED` 徽章、顶部外链 CodeBench 编辑）；<br>2. 模块详情重构为 4 页签（N:M 物理绑定 + CodeBench 元数据卡、智能推荐确认、服务与依赖/分层类型、关联代码与文档）；<br>3. 收件箱支持 `only_mine`、认领默认 `auto_bind_process`、多宿主「归属多进程公共模块」、推荐确认/忽略与 `DETACHED` 重绑；<br>4. 进程树兼容 `group_id = null` | `ArchitectureWorkbenchPage`、`SubsystemGroupTreePanel`、`DiscoveryInboxPane` Vitest 用例全绿 |
| **Phase 5 / 57.3**<br>其他工作台适配与 SDD 终验闭环 | `frontend/src/pages/TopologyWorkbenchPage/*` & `ArchCanvas/*` & `ArchTopologyTabPane.tsx`<br>`frontend/src/pages/DiscoveryWorkbenchPage/*`<br>`frontend/src/pages/ProtoPipelineWorkbenchPage/*`<br>`frontend/src/pages/ProtoSchemaWorkbenchPage/*`<br>`frontend/src/pages/AgentManagementPage/*`（删 `CSGBlueprintImportDrawer.*`）<br>`frontend/src/pages/{AdminSettingsPage,DashboardWorkbenchPage/*}`<br>`frontend/src/components/NotificationBell/*`<br>`docs/{04-tasks/01-roadmap.md,05-adr/36-*.md}` | 1. 拓扑支持无 `group`、`HYBRID_PROCESS` 边与物理视图按逻辑 `subsystem` 动态聚类；<br>2. `/discovery` 展示推荐模块气泡与一键确认；<br>3. `/proto-pipeline` 顶部展示平台未归属 `subsystem_id IS NULL` 仓警示条；<br>4. `/agents` 删 v1 导入抽屉、支持按产品注册与 `ProcessModuleBinderModal` 切换 N:M；<br>5. `/admin/settings` 移除 `discovery.v2_enabled` 与迁移入口，CI Token/噪音规则按产品隔离；<br>6. `/dashboard` 与 `NotificationBell` 适配产品切换与深链切产品；<br>7. 更新 SDD 路线图与 ADR-36 状态，全量门禁验收 | `make build && make lint && TEST_DB_DSN=... make test && make clean` 100% 通过 |

---

## 2. 自动化验收命令基线

```bash
make build
make lint
TEST_DB_DSN="host=127.0.0.1 port=5432 user=postgres password=<PWD> dbname=postgres sslmode=disable" make test
make clean
```

---

## 3. 阶段验收结论记录

- **M57 全栈交付**：`✅ 已交付`（57.1 全局 `ProductSwitcher` / `ProductContext` / `X-Product-Id` / SSE 与客户端缓存隔离 + 57.2 `/architecture` 只读 `CodeBench` 逻辑树、N:M 绑定/推荐工作台与增强收件箱 + 57.3 `/topology` 物理聚类与 `HYBRID_PROCESS`、全站适配与 `CSGBlueprintImportDrawer` 移除 + Vitest/Lint/Build/Go 全量隔离库单测闭环验收通过）
