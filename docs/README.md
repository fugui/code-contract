# 架构与活体契约治理文档

从[产品理念](./01-features/02-living-contract-philosophy.md)了解治理目标，从[系统架构](./02-design/01-system-architecture.md)了解控制面、Agent 和工作台如何协作。

## 按问题查阅

| 想了解什么 | 从哪里开始 |
| --- | --- |
| 第一次使用工作台 | [使用场景](./01-features/03-workbench.md) · [页面组织](./02-design/09-workbench.md) · [定位参数](./03-api/02-workbench.md) · [验收](./04-tasks/03-workbench.md) |
| 功能范围与验收场景 | [特性矩阵](./01-features/01-feature-matrix.md) |
| 按产品架构树选仓、按版本发布和解码 | [使用与验收场景](./01-features/04-product-contract-pools.md) · [契约池设计](./02-design/10-product-contract-pools.md) · [接口变更](./03-api/03-product-contract-pools.md) · [交付与验证](./04-tasks/02-archive/12-m70-m75-contract-pools.md) |
| 采集、协议与重放 | [数据面引擎](./02-design/02-data-plane-and-cros-rpc-engine.md) · [Agent 诊断与自愈](./02-design/06-agent-observability-and-self-healing-design.md) |
| 模块归属、服务认领与进程绑定 | [架构元素与拓扑](./02-design/03-architecture-elements-and-topology.md) · [领域模型图](./02-design/08-adr38-domain-model-uml.md) |
| 工作台、存储与源码整改 | [控制面](./02-design/04-control-plane-and-web-console.md) · [数据库设计](./02-design/05-database-schema.md) · [整改规则](./02-design/07-proto-source-remediation-rules-policy.md) |
| 接口、事件与权限 | [HTTP、SSE 与主从信道契约](./03-api/01-http-api-contract.md) |
| 登录后能做什么，何时需要管理员 | [现行权限矩阵 §5.1](./02-design/04-control-plane-and-web-console.md) · [受限内网授权简化提案 ADR-44](./05-adr/44-intranet-access-policy-adr.md) |
| 进度、历史交付与测试覆盖 | [工程路线图](./04-tasks/01-roadmap.md) |
| 为什么这样设计、哪些条款已调整 | [架构决策索引](./05-adr/00-index.md) |
| WAL 与 SC 契约事件 | [使用范围](./01-features/05-event-replay.md) · [依赖与作用域](./02-design/11-event-replay.md) · [接口](./03-api/04-event-replay.md) · [交付顺序](./04-tasks/04-event-replay.md) · [真机联调检查单](./06-ops/04-pubsub-event-replay-hardware-checklist.md) · [ADR-46 盲录真机检查单](./06-ops/05-adr46-isolated-baremetal-verification-checklist.md) · [M46-B 事件目录预演指引](./06-ops/06-adr46-m46b-event-catalog-dry-run-guide.md) |
| 部署、联调与排障 | [验证与部署](./06-ops/01-verification-and-deployment-guide.md) · [端到端走查](./06-ops/02-e2e-browser-test-and-ux-review.md) · [重放手册](./06-ops/03-rpc-replay-operations-guide.md) |
| 外部协议与 ABI | [CROS RPC](./07-references/01-cros-rpc-protocol-spec.md) · [DRT uprobe](./07-references/02-drt-uprobe-abi-reference.md) · [CSG 端口分配](./07-references/03-csg-bind-addr-protocol-reference.md) · [Dophi Pub/Sub](./07-references/04-dophi-pubsub-protocol-reference.md) |

## 维护约定

1. 目录与文件使用双位数字前缀，同级编号唯一。现行需求、设计和接口分别维护在 `01-features`、`02-design`、`03-api`。
2. 按 SDD 顺序明确需求、设计、接口和验收条件，再按 TDD 实施。数据库测试使用 `testdb.SetupIsolatedDB(t)`，内核探针测试使用 `linux && ebpf` 构建标签。
3. 进度只在路线图登记。新增任务按需创建 `04-tasks/03-active/`，交付后按主题合并到 `02-archive/`。每个里程碑保留独立的二级标题（如 `## M30a`）、交付成果、关联决策、特性、验收依据和遗留约束。同步迁移引用，详细步骤从 Git 历史查阅。
4. 架构选型、模型拆分、跨模块边界或重要取舍单独记录 ADR，写清背景、备选方案、理由与影响。保留编号和路径，修订时标记受影响条款与后续决策。详细接口、代码和实施计划用链接引用。
5. 提交前运行 `make lint-docs` 检查编号、仓库内相对链接、归档锚点和索引。`make lint` 同时执行文档检查与架构门禁。
