# 架构与活体契约治理 (`code-contract`) 文档知识库 (Docs Hub)

> **定位升级**：本项目已从纯技术视角的“业务调用录制工具”战略升维为**「基于真实 RPC 调用的活体契约、架构一致性与防劣化自愈平台」**，围绕**「Git 仓 ➔ 契约库」、「现网发现 ➔ 架构对齐」、「现网采集 ➔ 调用链分析」、「黄金用例 ➔ 回归重放」与「开发审计 ➔ MR 门禁」**五大能力主线构建完整闭环。  
> **系统理念专文**：[《活体契约治理：以运行态为活水，构建微服务的五线自愈防线》](./01-features/02-living-contract-philosophy.md)

本项目严格采用 **SDD (Spec-Driven Development，规范驱动开发) + TDD (Test-Driven Development，测试驱动开发)** 模式，需求边界、系统架构、数据表模型、API 契约、TDD 任务拆解、架构决策、运维手册与外部协议参考均在此目录按需查阅与版本化管理；可执行的架构红线与术语门禁以根目录 `make lint-arch` 为准。

---

## 目录分层架构

```text
docs/
├── 01-features/     # 特性与需求边界：特性清单矩阵 (Feature Matrix)、系统理念文章、P0~P2 优先级与 Non-Goals
│   ├── 01-feature-matrix.md                       # 阶段一：需求范围、五大能力主线、核心特性矩阵 (F-01~F-61) 与验收场景 (SC-01~SC-40) (v2.36.0)
│   └── 02-living-contract-philosophy.md           # 系统理念：《活体契约治理：以运行态为活水，构建微服务的五线自愈防线》
├── 02-design/       # 系统技术架构 (SDD)：双子系统边界、数据面引擎、业务拓扑与数据模型
│   ├── 01-system-architecture.md                  # 【总览篇】系统总体架构、6 组 16 项双模拓扑、五线映射、产品域隔离、共享 Git 流水线与源码整改闭环 (v1.17.0)
│   ├── 02-data-plane-and-cros-rpc-engine.md       # 【数据面篇】CROS RPC 协议栈、帧重封包、Agent eBPF 采集、结构化重放与双端 strict_mock_match (v1.13.0)
│   ├── 03-architecture-elements-and-topology.md   # 【业务篇】架构元素只读 SSOT (code-bench)、N:M 物理绑定、统一目录 (/proto-catalog) 五态雷达、三通道推荐与单层平铺拓扑 (v1.15.0)
│   ├── 04-control-plane-and-web-console.md        # 【管理面篇】Server 控制面、ProductContextMiddleware、用例变异工坊与双轨预言机、绑定工作台与 reset-db 契约 (v1.23.0)
│   ├── 05-database-schema.md                      # 【数据模型篇】48 张自有 contract_* 表 GORM 字典、产品域强隔离、ADR-38/39 增量列与分区并发索引 (v1.19.0)
│   ├── 06-agent-observability-and-self-healing-design.md # 【运维可观测与自愈篇】Agent 探针特权感知、体检诊断与全链路闭环自愈设计
│   ├── 07-proto-source-remediation-rules-policy.md # 【源码整改规则篇】源码整改低打扰策略、L1/L2/L3 生效规则、静默跳过与 SPEC-* 白名单规范 (v1.0.0)
│   └── 08-adr38-domain-model-uml.md               # 【领域模型 UML 篇】ADR-38 代码仓、服务供给、逻辑架构与物理进程领域模型全景 UML 图解 (v1.0.0)
├── 03-api/          # 接口与数据契约：RESTful / SSE API 签名、主从信道契约、RBAC 权限与审计规范
│   └── 01-http-api-contract.md                    # 【API 契约】控制面 REST/SSE 字典（含产品上下文、归属物化、用例变异工坊 10 端点）、主从 HTTP/WS 与已下线路由清单 (v1.22.0)
├── 04-tasks/        # TDD 实施规划与验收：Milestone 1~69 依赖拓扑、任务作战卡与自动化验收标准 (AC)
│   ├── 01-roadmap.md                              # 【工程路线图】M1~M69 交付规划、DAG 拓扑、F-01~F-61 / SC-01~SC-40 覆盖矩阵与安全质量门禁 (v1.30.0)
│   ├── 02-m1-crosrpc-and-domain-models.md         # 【M1 作战卡】协议栈 (pkg/crosrpc)、信封协议与 13 张表/分区管理器
│   ├── 03-m2-arch-proto-and-agent-control.md      # 【M2 作战卡】三级架构元素、.pb 动态编解码与公私域 Agent 排他租约管控
│   ├── 04-m3-agent-dataplane-ebpf-and-replay.md   # 【M3 作战卡】数据面 Agent 信道、cilium/ebpf 采集与零 .pb 二进制自愈重放
│   ├── 05-m4-recording-topology-and-diff-engine.md# 【M4 作战卡】多进程协同录制、离线架构一致性验证与双层回归 Diff 引擎
│   ├── 06-m5-microfrontend-and-e2e-delivery.md    # 【M5 作战卡】微前端五大工作台、四段报文解剖抽屉与 SC-01~SC-08 端到端交付
│   ├── 07-m6-hierarchical-topology-canvas.md      # 【M6 作战卡】分层复合架构拓扑与一致性画布（React Flow + ELK Worker）
│   ├── 08-m7-proto-schema-deepening-and-nested-contract-workbench.md # 【M7 作战卡】Protobuf 契约资产化治理、嵌套服务表与消息体字段树
│   ├── 09-m8-console-ia-restructuring-and-debug-workflow.md          # 【M8 作战卡】控制台三层信息架构重组、录制-调试-重放闭环与物理进程单点收口
│   ├── 10-m9-recording-drawer-and-process-tree-selection.md          # 【M9 作战卡】协同录制抽屉重构、作用域卡片解挤、Agent 状态防呆与业务进程树
│   ├── 11-m10-arch-process-blueprint-and-premount-workflow.md        # 【M10 作战卡】架构物理进程蓝图解耦、Agent 1:1 挂载覆盖与 eBPF 默认自动预挂待命工作流
│   ├── 12-m11-enhanced-proto-schema-asset-management.md              # 【M11 作战卡】增强 Protobuf 描述集资产管理、跨集依赖闭包解析与双模契约工作台
│   ├── 13-m12-bidirectional-capture-and-agent-recording-ux.md        # 【M12 作战卡】单进程开箱即用出入站双录、数据面链路修复与双工作台协同录制体验优化
│   ├── 14-m13-packet-causality-call-tree-and-sequence-workbench.md   # 【M13 作战卡】报文时序因果树、内联甘特瀑布、全链路时序泳道与调用链闭包重放
│   ├── 15-m14-governance-dashboard-and-ia-restructuring.md           # 【M14 作战卡】平台级契约治理全景大盘、三维封顶健康指数与信息架构升维
│   ├── 16-m15-golden-contract-suites-and-curation-workbench.md       # 【M15 作战卡】黄金契约套件自包含快照库、双源重放解耦与调用链固化工作台
│   ├── 17-m16-design-time-breaking-change-radar.md                   # 【M16 作战卡】设计态契约破坏性变更阻断雷达、下游血缘推导与回滚逃生舱
│   ├── 18-m17-ci-cd-quality-gate-and-automated-enforcement.md        # 【M17 作战卡】CI/CD 自动化强阻断质量门禁、实测边回传与排他锁有界排队
│   ├── 19-m18-business-centric-packet-inspector-redesign.md          # 【M18 作战卡】面向业务视角的 RPC 报文透视与双模解剖抽屉重构
│   ├── 20-m19-scalable-topology-focus-and-layout-persistence.md      # 【M19 作战卡】大规模架构拓扑渐进式下钻聚焦、多维降噪与双层混合布局持久化
│   ├── 21-m20-multi-implementation-service-contract.md               # 【M20 作战卡】多实现服务契约（接口库定义 + 多进程实现 + 调度中心分发）建模、拓扑与验证
│   ├── 22-m21-topology-single-layer-drilldown-and-layout-ux.md       # 【M21 作战卡】架构拓扑单层平铺逐级下钻重构、ELK 正交布局校准与全链路易用性升级
│   ├── 23-m22-protocompile-layering-and-dependency-graph.md          # 【M22 作战卡 | ✅ 已交付】纯 Go protocompile 四级虚拟解析器、layer_level 正反向拦截与 BASE_LIB 影响及依赖图/矢量导出 (F-32)
│   ├── 24-m23-living-proto-docs-and-readonly-sources.md              # 【M23 作战卡 | ✅ 已交付】全注释活体参考文档中心 (F-18) 与轻量无锁只读源码视图 (增量 <=150KB gzip)
│   ├── 25-m24-static-lint-vocabulary-and-duplicate-ast.md            # 【M24 作战卡 | ✅ 已交付】安全底座 (CONTRACT_CRYPTO_KEY / SafeDialer 信任白名单)、设置脱敏、规范引擎、原生词库 Seed/CRUD、3s LLM 与 Jaccard>=0.85 三护栏重复检测
│   ├── 26-m25-git-sync-and-monorepo-bundles.md                       # 【M25 作战卡 | ✅ 已交付】Git 无状态同步、GitRepo 1:N GitProtoBundle 多包对账、Tier-2 DB Resolver 与只读历史 Diff
│   ├── 27-m26-mr-gates-notifications-and-compliance-dashboard.md     # 【M26 作战卡 | ✅ 已交付】MR 四合一门禁 (FF 去重/原位评论/Override P1)、SSE 按 userID 定向、持久化通知 (LAN code-notifier/SMTP) 与 F-24 合标卡片
│   ├── 28-m27-proto-ia-unbundling-and-four-workbenches.md            # 【M27 作战卡 | ✅ 已交付】Proto 契约控制台 IA 拆解：5 组 13 项菜单、四工作台正交拆分与无损深链兼容 (ADR-19)
│   ├── 29-m28-csg-service-discovery-and-multi-mode-simulation.md     # 【M28 作战卡 | ✅ 已交付】CSG 双层自动发现 (纯 Go CrosTCP/CrosMesh)、蓝图一键导入、64B 服务名映射与三模仿真闭环 (ADR-21 v2.2.0)
│   ├── 30-m29-pluggable-transport-and-mesh-uprobe-capture.md         # 【M29 作战卡 | ✅ 已交付】纯 Go 可插拔传输驱动 (pkg/transport)、builtin-drt-uprobe 零侵入 Mesh 采集与 Mesh➔TCP 仿真重放闭环 (ADR-22 v2.0.0 & ADR-23 v1.1.0)
│   ├── 31-m30a-discovery-workbench-and-snapshot-diff.md              # 【M30a 作战卡 | ✅ 已交付】只读破冰：/discovery 进程主轴工作台、实时缓存/离线回退与持久化快照双模 Diff (ADR-24)
│   ├── 32-m30b-physical-logical-decoupling-and-migration.md          # 【M30b 作战卡 | ✅ 已交付】物理/逻辑双态解耦：L1 双粒度 Schema、Enroll/Arm 分离、Reconciler、无模块物理拓扑与假模块迁移 (ADR-24)
│   ├── 33-m31-quick-record-two-stage-attribution-and-catalog-radar.md # 【M31 作战卡 | ✅ 已交付】倍增层：target_pids[]、一键直录 Saga、两阶段归因 Stage 1 与统一契约目录五态雷达 (ADR-24)
│   ├── 34-m32-architecture-inbox-dependency-synthesis-and-mr-impact.md # 【M32 作战卡 | ✅ 已交付】护城河层：架构收件箱 (1:N 拆分/多宿主裁决)、依赖反向审批、归因回补与 MR 权威影响面 (ADR-24)
│   ├── 35-m33-shared-git-cache-foundation.md                         # 【M33 作战卡 | ✅ 已交付】共享 Git 缓存底座、两层锁与防浅克隆降级 (ADR-26)
│   ├── 36-m34-platform-repos-pg-collect-and-normalizer.md             # 【M34 作战卡 | ✅ 已交付】平台仓打通、pg 白名单采集与 Stage B 清理层 (ADR-26)
│   ├── 37-m35-analyze-compile-clean-tree-and-dual-view.md             # 【M35 作战卡 | ✅ 已交付】Stage C/D 解析编译、clean 目录树与双视图工作台 (ADR-26)
│   ├── 38-m36-conflict-arbitration-blast-radius-and-memfs-retirement.md # 【M36 作战卡 | ✅ 已交付】冲突仲裁、影响面联动与下线 go-git memfs (ADR-26)
│   ├── 39-m37-ssot-and-bulk-sync-engine.md                            # 【M37 作战卡 | ✅ 已交付】平台唯一真值源收口与 500+ 仓全量异步同步引擎 (ADR-26 r4 / ADR-27)
│   ├── 40-m38-export-dir-governance-and-stage-b-normalizer.md         # 【M38 作战卡 | ✅ 已交付】方案 A 导出目录治理与 Stage B 清理规则框架 (ADR-26 r4 / ADR-27)
│   ├── 41-m39-dual-subtab-ia-and-governance-ledger.md                 # 【M39 作战卡 | ✅ 已交付】双子标签 IA、树懒加载与 500+ 仓前端治理台账 (ADR-26 r4 / ADR-27)
│   ├── 42-m40-uservice-normalizer-v2-and-pg-flattening.md             # 【M40 作战卡 | ✅ 已交付】Stage B rule-normalizer/v2、uService 转换与 clean 去 /pg 扁平化 (ADR-28)
│   ├── 43-m41-shared-base-harvest-and-pool-stage-c-plus.md            # 【M41 作战卡 | ✅ 已交付】R4 共享基座入池与全池 Stage C+ 协调 R1/R2/R3 (ADR-28)
│   ├── 44-m42-protocompile-r7-r8-workspace-and-console-closure.md     # 【M42 作战卡 | ✅ 已交付】纯 Go protocompile R7 自愈、R8 隔离、workspace 导出与治理台闭环 (ADR-28)
│   ├── 45-m43-workspace-topology-publish-and-pipeline-closure.md      # 【M43 作战卡 | ✅ 已交付】阶段 ④ 单仓拓扑发布引擎、同源解析与一键流水线闭环 (ADR-29 r4)
│   ├── 46-m44-proto-pipeline-four-stage-workbench.md                  # 【M44 作战卡 | ✅ 已交付】/proto-pipeline 四阶段可视化流水线工作台与完全自封闭改造 (ADR-29 r4)
│   ├── 47-m45-four-menu-ia-consumer-consolidation-and-e2e.md          # 【M45 作战卡 | ✅ 已交付】四菜单 IA 切换、消费端聚合与全量旧深链无损重定向 (ADR-29 r4)
│   ├── 48-m46-rpc-replay-production-readiness.md                    # 【M46 作战卡 | ✅ 已交付】RPC 离线自愈重放端到端生产就绪修复 (ADR-31)
│   ├── 49-m47-flywheel-ux-and-golden-link-fixes.md                  # 【M47 作战卡 | ✅ 已交付】五线飞轮动线校准、CI_GATE 可见性与黄金样本联动修复 (ADR-32 P0)
│   ├── 50-m48-breaking-mr-attribution-and-golden-nourishment.md     # 【M48 作战卡 | ✅ 已交付】破坏性变更七态异步 MR 溯源、黄金覆盖率反向滋养与大盘零评估校准 (ADR-32 P1)
│   ├── 51-m49-dual-gate-ci-console-and-e2e.md                       # 【M49 作战卡 | ✅ 已交付】双闸门台账 (contract_ci_gate_runs)、/ci-gates 控制台与 ADR-32 归档 (ADR-32 P2)
│   ├── 52-m50-rpc-record-and-call-chain-terminology.md              # 【M50 作战卡 | ✅ 已交付】全仓业务术语正名：统一为「RPC 记录 (RpcRecord)」与「调用链」(ADR-33)
│   ├── 53-m51-csgmock-bind-addr-and-replay-closure.md               # 【M51 作战卡 | ✅ 已交付】MockCSGServer 端口分配 (GET/FREE_BIND_ADDR) 与 MOCK_SERVER 动态 PUB 回放闭环 (ADR-21 v2.3.0)
│   ├── 54-m52-runtime-service-instance-naming-convention.md         # 【M52 作战卡 | ✅ 已交付】现网「服务名-实例名」命名规范、四级契约撮合与多实例治理 (ADR-34)
│   ├── 55-m53-product-isolation-and-proto-pipeline.md               # 【M53 作战卡 | ✅ 已交付】产品域隔离底座 & Proto 流水线分产品改造 (ADR-36)
│   ├── 56-m54-code-bench-arch-ssot-and-resetdb.md                   # 【M54 作战卡 | ✅ 已交付】逻辑架构归口 code-bench、软引用防断链与 reset-db 重构 (ADR-36)
│   ├── 57-m55-nm-process-binding-and-discovery-v2.md                # 【M55 作战卡 | ✅ 已交付】N:M 物理绑定 & Discovery v2 默认转正 (ADR-36)
│   ├── 58-m56-smart-binding-recommendations-and-demo.md             # 【M56 作战卡 | ✅ 已交付】三通道智能推荐绑定引擎 & Demo/沙箱/压测工具升级 (ADR-36)
│   ├── 59-m57-frontend-product-switcher-and-binding-workbench.md    # 【M57 作战卡 | ✅ 已交付】前端全局产品切换器、绑定工作台重塑与全链路验收 (ADR-36)
│   ├── 60-m58-remediation-models-engine-and-api.md                  # 【M58 作战卡 | ✅ 已交付】业务仓源码整改 C/D 模型、Wave 1 L1 引擎与控制面 API (ADR-35)
│   ├── 61-m59-remediation-workbench-and-auto-verify.md              # 【M59 作战卡 | ✅ 已交付】/proto-remediation 工作台、合入自动核销与流水线联动 (ADR-35)
│   ├── 62-m60-remediation-dashboard-notifications-and-e2e.md        # 【M60 作战卡 | ✅ 已交付】大盘收敛率卡片、站内通知联动与全链路验收 (ADR-35)
│   ├── 66-m64-proto-ownership-materialization-and-duplicate-closure.md # 【M64 作战卡 | ✅ 已交付】设计期 Proto 归属物化、子系统回退与重复供给闭环 (ADR-38 P0)
│   ├── 67-m65-tier1c-supply-hint-auto-claim-and-process-binding.md   # 【M65 作战卡 | ✅ 已交付】Tier 1c 供给消歧、服务自动认领与进程高置信自动绑定 (ADR-38 P1)
│   ├── 68-m66-auto-dep-synthesis-and-schema-import-topology.md      # 【M66 作战卡 | ✅ 已交付】逻辑依赖自动合成、SCHEMA_IMPORT 分层图层与拓扑自动生长 (ADR-38 P2)
│   ├── 69-m67-mutation-workbench-mvp-and-strict-codec.md            # 【M67 作战卡 | ✅ 已交付】用例变异工坊 MVP、严格 Schema 编解码与试跑定基线 (ADR-39 P1)
│   ├── 70-m68-assertion-oracle-downstream-mock-and-strict-match.md  # 【M68 作战卡 | ✅ 已交付】声明式断言预言机、下游 Mock 变异与双端严格匹配 (ADR-39 P2)
│   └── 71-m69-draft-isolation-boundary-generation-and-e2e.md        # 【M69 作战卡 | ✅ 已交付】草稿态隔离、边界裂变转正与 SC-40 端到端闭环 (ADR-39 P3)
├── 05-adr/          # 架构决策记录 (ADR)：重大技术选型与权衡记录 (Architecture Decision Records)
│   ├── 01-microfrontend-and-table-prefix-isolation.md                  # ADR-01：微前端集成、共享库表前缀隔离与 TDD 测试策略
│   ├── 02-ebpf-hook-and-dual-subsystem-adr.md                          # ADR-02：eBPF 入站旁路钩子、Cookie 原目的还原与无 Schema 数据面解耦
│   ├── 03-control-plane-state-recovery-and-lease-reconciliation.md     # ADR-03：控制面状态自愈恢复、Agent 双向租约对账与孤儿探针防御
│   ├── 04-traffic-storage-partitioning-and-relational-normalization.md # ADR-04：海量 RPC 记录物理分区归档与核心关系规范化解耦
│   ├── 05-hierarchical-topology-canvas-redesign.md                     # ADR-05：分层复合架构拓扑画布重设计、去 Agent 物理建模与一致性比对融合
│   ├── 06-proto-schema-repository-and-field-inspection-adr.md          # ADR-06：Protobuf 契约资产化治理、嵌套服务表重构与消息体字段树 Diff 忽略设计
│   ├── 07-console-ia-restructuring-and-workflow-workbench-adr.md       # ADR-07：微前端控制台信息架构重组、“录制-调试-重放”高频工作流闭环与物理进程收口
│   ├── 08-recording-drawer-and-process-tree-selection-adr.md          # ADR-08：协同录制抽屉重构与进程树选择器设计（Drawer 侧边栏、Agent 选择防呆与业务分组树）
│   ├── 09-arch-process-ssot-and-ebpf-premount-standby-adr.md          # ADR-09：架构物理进程蓝图 SSOT 解耦、Agent 1:1 挂载覆盖与 eBPF 默认自动预挂待命架构
│   ├── 10-enhanced-proto-schema-file-management-adr.md                # ADR-10：增强 Protobuf 描述集管理：多 .pb 资产台账、跨集依赖闭包解析与全局单一生效池
│   ├── 11-single-process-bidirectional-capture-and-recording-ux-adr.md # ADR-11：单进程开箱即用出入站双向采集、数据面链路修复与双工作台协同录制体验优化
│   ├── 12-packet-causality-call-tree-and-sequence-ux-adr.md            # ADR-12：报文时序因果树、内联甘特瀑布、全链路时序泳道与调用链闭包重放架构决策
│   ├── 13-traffic-debug-tree-metadata-hydration-and-ux-repair-adr.md   # ADR-13：独立调用链分析台因果树元数据水合缺陷与链路展示降级修复决策
│   ├── 14-governance-dashboard-golden-suite-and-ci-gate-adr.md        # ADR-14：契约治理全景大盘、黄金用例套件与 CI/CD 发布强阻断门禁架构决策
│   ├── 15-scalable-topology-focus-and-layout-persistence-adr.md       # ADR-15：大规模架构拓扑渐进式下钻聚焦、多维降噪与双层混合布局持久化架构决策
│   ├── 16-multi-implementation-service-contract-adr.md               # ADR-16：多实现服务契约（接口库定义 + 多进程实现 + 调度中心分发）建模与表达架构决策
│   ├── 17-topology-single-layer-drilldown-and-layout-ux-adr.md       # ADR-17：架构拓扑单层平铺逐级下钻、ELK 正交布局校准与全链路易用性升级设计
│   ├── 18-proto-full-lifecycle-and-git-mr-governance-adr.md            # ADR-18：废弃未落地的 code-proto 与 protohub 后，Proto 全生命周期与 Git/MR 协同治理架构决策
│   ├── 19-proto-contract-ia-unbundling-and-four-workbenches-adr.md     # ADR-19：Proto 契约控制台信息架构拆解与四工作台正交拆分架构决策 (5 组 13 项菜单 + 无损深链重定向)
│   ├── 20-module-rebranding-*-to-code-contract-adr.md       # ADR-20：[已实施] 模块正式更名为 code-contract 的战略演进与全仓干净重构方案 (v1.2.0)
│   ├── 21-csg-aware-agent-service-discovery-and-replay-mock-adr.md     # ADR-21：[已采纳] 基于 @csg-ver 与现网实测的 CSG 服务/依赖自动发现、端口绑定与多模式仿真测试架构 (v2.3.0)
│   ├── 22-pluggable-transport-driver-and-mesh-capture-adr.md           # ADR-22：[已采纳] Agent 纯 Go 可插拔传输层架构 (pkg/transport) 与 dophi_mesh 采集➔TCP 重放跨传输闭环设计 (v2.0.0)
│   ├── 23-dophi-mesh-uprobe-bypass-capture-adr.md                      # ADR-23：[已采纳] 基于内核 uprobe 的 dophi_mesh 数据面旁路观测工程实证与纯 Go 采集通道裁决 (v1.1.0)
│   ├── 24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md # ADR-24：[已实施] 以「现网发现」为中心的活体契约工作流水线与物理/逻辑双态架构决策 (v1.1.0)
│   ├── 25-noise-service-filtering-and-traffic-denoising-adr.md               # ADR-25：[已实施] 低关注/噪音服务全链路降噪治理（双源 SSOT + Agent 源头丢弃 + 调用链分析折叠）
│   ├── 26-shared-git-cache-and-subsystem-proto-tree-adr.md                 # ADR-26：[Implemented / r4] 复用平台代码仓与共享宿主机 Git 缓存，构建「采集 → 清理整顿 → 解析 → 分仓编译」四段式跨仓 Proto 流水线与按子系统组织的只读聚合目录树
│   ├── 27-proto-export-directory-and-normalization-governance-adr.md       # ADR-27：[Implemented] 500+ 平台仓全量零勾选同步、方案 A 导出后目录治理与 Stage B 清理整顿架构决策
│   ├── 28-uservice-normalization-pg-flattening-and-compile-closure-adr.md  # ADR-28：[Implemented] 现网 uService 清洗转换、clean 目录去 /pg 扁平化与全池编译收敛架构决策 (R0~R8)
│   ├── 29-proto-contract-pipeline-closure-and-ia-redesign-adr.md           # ADR-29：[Implemented / r4]「Proto 契约治理」四阶段可视化流水线闭环与四菜单信息架构重构决策
│   ├── 30-contract-library-and-three-lines-ia-adr.md                       # ADR-30：[Implemented] 按「两条主线 + 独立开发 MR 合规线」重构契约菜单（6 组 14 项）及四阶段流水线工作台
│   ├── 31-rpc-replay-end-to-end-audit-and-production-readiness-adr.md      # ADR-31：[Implemented] RPC 离线自愈重放端到端代码审计、生产就绪修复决策与用户操作规范
│   ├── 32-five-lines-flywheel-ux-dual-gate-and-audit-traceability-adr.md  # ADR-32：[Implemented] 五线活体契约飞轮动线校准、双闸门可视拉通、破坏性变更 MR 溯源与黄金用例反向滋养架构决策
│   ├── 33-rpc-record-and-call-chain-terminology-unification-adr.md  # ADR-33：[Implemented] 业务术语正名——全仓统一为「RPC 记录 (RpcRecord)」与「调用链」的架构决策（M50 已交付）
│   ├── 34-runtime-service-instance-naming-convention-adr.md          # ADR-34：[Implemented] 现网「服务名-实例名」命名规范、四级契约撮合、多实例治理与 Demo 重构架构决策 (v1.1.0，M52 已交付)
│   ├── 35-proto-source-remediation-and-plan-apply-governance-adr.md  # ADR-35：[已实施] 业务仓 Proto 源码源头整改（Plan → Approve → Apply）、界面/协作边界与 RemediationPlan/ExecutionReport 契约 (v1.1.0，M58~M60 已交付)
│   ├── 36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md # ADR-36：[已实施] 逻辑架构归口 code-bench、全产品域隔离、现网发现驱动物理架构与 N:M 物理绑定架构决策 (v1.2.0，M53~M57 已交付)
│   ├── 37-tenant-environment-binding-and-live-dial-target-adr.md     # ADR-37：[草案待评审] 同机多租户环境归属与重放目标运行时自动发现适配架构决策 (v0.4.0)
│   ├── 38-proto-ownership-materialization-and-automated-topology-adr.md # ADR-38：[已实施] 基于 (repo_id, subdirectory) 连接键物化的 Proto 归属自动推导与架构拓扑自动生成架构决策 (v0.2.1)
│   └── 39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md # ADR-39：[已实施] 基于录制 RPC 请求的 Schema 约束变异、派生黄金用例与双栏交互工坊架构决策 (v0.2.0)
├── 06-ops/          # 交付与验证：双模联调、物理隔离数据库测试与生产环境单二进制部署手册
│   ├── 01-verification-and-deployment-guide.md    # 联调验证、自动化回归测试与生产部署操作指南
│   ├── 02-e2e-browser-test-and-ux-review.md       # E2E 浏览器实测走查与产品体验优化报告
│   └── 03-rpc-replay-operations-guide.md          # RPC 离线回放与 CSG / dophi_mesh 跨传输回归操作指南
└── 07-references/   # 外部参考与上位契约基准：协议包规范、字节字典与领域标准文档
    ├── 01-cros-rpc-protocol-spec.md               # DOPHI CROS RPC 协议二进制报文格式与字段级规范说明
    ├── 02-drt-uprobe-abi-reference.md             # DOPRA DRT_ReadLen / DRT_ReadNoCheckLen 读侧 uprobe ABI 实证参考
    └── 03-csg-bind-addr-protocol-reference.md     # CSG 端口绑定协议 (GET/FREE_BIND_ADDR Format L/S) 实测、联测判别与源码索引参考
```

---

## 目录治理规则

1. **全链路双位编号递进**：
   - 一级子目录采用阶段双位数字前缀（`01-` ~ `07-`）；
   - 各阶段目录下的**所有 Markdown 文档必须带双位数字编号前缀**（如 `01-feature-matrix.md`、`01-system-architecture.md`、`01-http-api-contract.md`、`01-roadmap.md` ~ `09-m8-*.md`），保证在文件树、IDE 及文档中心中保持严格时序与逻辑有序性。
2. **规范先行与测试驱动 (SDD + TDD)**：
   - 任何业务代码实施前，必须先在 `01-features/`、`02-design/`、`03-api/` 与 `04-tasks/` 中冻结设计契约与验收标准 (AC)；
   - 实施阶段遵循 **TDD（先写测试 -> 运行失败 Red -> 编写实现通过 Green -> 重构优化 Refactor）**，所有数据库单测必须通过 `testdb.SetupIsolatedDB(t)` 实现物理隔离，eBPF 内核测试通过 `//go:build linux && ebpf` 隔离。
3. **决策可溯**：凡涉及关键架构选型、数据模型拆分、跨模块交互或性能权衡，须在 `05-adr/` 中以标准 ADR 模板记录背景与决策理由。
