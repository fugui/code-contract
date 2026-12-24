# 架构决策索引

先按领域找到相关决策，再看后续调整。原文保留决策当时的背景与取舍，实施进度与测试见[工程路线图](../04-tasks/01-roadmap.md)，现行接口见[接口契约](../03-api/01-http-api-contract.md)。

决策状态由各篇文首维护。`Accepted` 表示已采纳，`Partially Superseded` 表示指定条款已调整，其余条款继续适用。`Proposed`、`Superseded`、`Rejected` 分别表示待评审、整体被替代和未采纳。

## 常用演进路径

- **拓扑**　ADR-05 → ADR-15 → ADR-17。从嵌套画布演进为单层下钻，保留布局记忆。
- **发现与归属**　ADR-21 → ADR-24 → ADR-36 → ADR-38。先区分物理观测和逻辑认领，再连接产品、进程和源码归属。
- **源码发布**　ADR-26 → ADR-27 → ADR-28 → ADR-29 → ADR-41。从共享缓存到导出、清洗、编译、发布，演进至架构树按产品入池与多版本多分支契约。
- **工作台**　ADR-07 → ADR-19 → ADR-30 → ADR-32 → ADR-40。由调试入口扩展到契约库与双门禁追踪。

## 平台边界与产品隔离

| 决策 | 主题 | 适用范围与后续调整 |
| --- | --- | --- |
| [ADR-01](./01-microfrontend-and-table-prefix-isolation.md) | 微前端与表前缀 | 双模运行与表隔离保留。模块名、路由和表前缀见 ADR-20。 |
| [ADR-03](./03-control-plane-state-recovery-and-lease-reconciliation.md) | 控制面恢复与租约 | 主控重启后对账，处理失联与孤儿探针。 |
| [ADR-04](./04-traffic-storage-partitioning-and-relational-normalization.md) | 分区与关系模型 | 分区保留。记录表改名见 ADR-33，产品域见 ADR-36。 |
| [ADR-20](./20-module-rebranding-code-traefik-to-code-contract-adr.md) | 模块更名 | 模块统一为 code-contract，本仓更名提交为 `6d70773`。 |
| [ADR-36](./36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) | 逻辑架构与产品隔离 | 逻辑树归口 code-bench。归属物化见 ADR-38，动态库推荐已停用。 |
| [ADR-37](./37-tenant-environment-binding-and-live-dial-target-adr.md) | 租户环境与在线拨号 | 同机环境、端点归属和目标歧义处理。 |
| [ADR-44](./44-intranet-access-policy-adr.md) | 受限内网的授权与日常操作 | `Proposed`。研发库重置后，共享事件注入按测试租户配置一次，不兼容旧授权。个人草稿不改变默认 CI 套件。 |
| [ADR-41](./41-arch-tree-repo-scoping-and-product-version-branch-contract-adr.md) | 架构树按产品入池与多版本多分支契约 | `Accepted`。平台库与业务仓按产品树入池。code-contract 管理版本与分支，同一产品版本只保留最新成功发布的一套契约。 |

## 发现、采集与调用链

| 决策 | 主题 | 适用范围与后续调整 |
| --- | --- | --- |
| [ADR-02](./02-ebpf-hook-and-dual-subsystem-adr.md) | 双子系统与采集方向 | 双向采集见 ADR-11，传输驱动与 Mesh 见 ADR-22、ADR-23。 |
| [ADR-08](./08-recording-drawer-and-process-tree-selection-adr.md) | 录制抽屉与进程树 | 选择器保留，双工作台录制流程见 ADR-11。 |
| [ADR-09](./09-arch-process-ssot-and-ebpf-premount-standby-adr.md) | 进程蓝图与待命 | 纳管默认状态 `DISARMED` 见 ADR-24，多对多绑定见 ADR-36，多环境挂载见 ADR-37。 |
| [ADR-11](./11-single-process-bidirectional-capture-and-recording-ux-adr.md) | 单进程双向采集 | 同时采集入站与出站，区分待命与录制。 |
| [ADR-12](./12-packet-causality-call-tree-and-sequence-ux-adr.md) | 因果树与时序 | 元数据修复见 ADR-13，调用链术语见 ADR-33。 |
| [ADR-13](./13-traffic-debug-tree-metadata-hydration-and-ux-repair-adr.md) | 元数据回填 | 保留缺失数据降级，工作台路径和术语见 ADR-33。 |
| [ADR-21](./21-csg-aware-agent-service-discovery-and-replay-mock-adr.md) | CSG 发现与仿真 | 蓝图与认领见 ADR-24，重放传输见 ADR-22，服务名语义见 ADR-34，多租户寻址见 ADR-37。 |
| [ADR-22](./22-pluggable-transport-driver-and-mesh-capture-adr.md) | 传输驱动 | 采集支持多种传输，仿真重放统一使用 TCP。 |
| [ADR-23](./23-dophi-mesh-uprobe-bypass-capture-adr.md) | Mesh 探针 | 读写双向采集，挂载限定在录制期。 |
| [ADR-24](./24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md) | 物理观测与逻辑认领 | 契约匹配见 ADR-34，物理绑定见 ADR-36，环境归属见 ADR-37，自动认领见 ADR-38。 |
| [ADR-25](./25-noise-service-filtering-and-traffic-denoising-adr.md) | 噪音服务过滤 | 匹配时的运行期短名解析见 ADR-34，术语见 ADR-33。 |
| [ADR-33](./33-rpc-record-and-call-chain-terminology-unification-adr.md) | RPC 记录与调用链 | 区分原始观测、调用链与已归因的契约调用。 |
| [ADR-34](./34-runtime-service-instance-naming-convention-adr.md) | 运行期服务命名 | 保留服务短名匹配规则。多包同名冲突的供给线索消歧见 ADR-38。 |

## 拓扑与契约归属

| 决策 | 主题 | 适用范围与后续调整 |
| --- | --- | --- |
| [ADR-05](./05-hierarchical-topology-canvas-redesign.md) | 分层拓扑画布 | 布局持久化见 ADR-15，单层平铺见 ADR-17。 |
| [ADR-15](./15-scalable-topology-focus-and-layout-persistence-adr.md) | 拓扑聚焦与布局 | 保留作用域位置记忆，框中框交互由 ADR-17 替代。 |
| [ADR-16](./16-multi-implementation-service-contract-adr.md) | 多实现服务契约 | 保留接口库归属与实现进程互异约束。发布名见 ADR-34，绑定校验见 ADR-36。 |
| [ADR-17](./17-topology-single-layer-drilldown-and-layout-ux-adr.md) | 单层下钻与布局 | 每次只展示一层，用户显式拖拽或图钉才锁位。 |
| [ADR-38](./38-proto-ownership-materialization-and-automated-topology-adr.md) | Proto 归属与自动拓扑 | 保留归属物化和人工锁定。动态库不再参与推荐和供给消歧。 |

## Proto 源码、编译与治理

| 决策 | 主题 | 适用范围与后续调整 |
| --- | --- | --- |
| [ADR-06](./06-proto-schema-repository-and-field-inspection-adr.md) | 描述集与字段检查 | 资产与跨集依赖见 ADR-10，源码治理见 ADR-18。 |
| [ADR-10](./10-enhanced-proto-schema-file-management-adr.md) | 描述集资产管理 | 编译池和依赖校验保留，源码入口与发布流程见 ADR-18、ADR-29。 |
| [ADR-18](./18-proto-full-lifecycle-and-git-mr-governance-adr.md) | Git 与 MR 治理 | 凭据命名见 ADR-20，仓库缓存与读取方式见 ADR-26。 |
| [ADR-26](./26-shared-git-cache-and-subsystem-proto-tree-adr.md) | 共享缓存与源码树 | 平台仓与导出治理见 ADR-27，清洗和编译见 ADR-28。 |
| [ADR-27](./27-proto-export-directory-and-normalization-governance-adr.md) | 导出目录与清洗规则 | 清洗规则升级和目录扁平化见 ADR-28。 |
| [ADR-28](./28-uservice-normalization-pg-flattening-and-compile-closure-adr.md) | 规范化与编译闭包 | 处理 uService、共享基座和跨仓导入。 |
| [ADR-29](./29-proto-contract-pipeline-closure-and-ia-redesign-adr.md) | 四阶段流水线 | 保留四阶段与破坏性变更审批，整池替换见 ADR-41。菜单和工作台布局见 ADR-30、ADR-32。 |
| [ADR-35](./35-proto-source-remediation-and-plan-apply-governance-adr.md) | 源码整改 | 区分预演、应用与合入后核销。同仓跨子系统的整改责任见 ADR-41。 |

## 工作台、回归与门禁

| 决策 | 主题 | 适用范围与后续调整 |
| --- | --- | --- |
| [ADR-07](./07-console-ia-restructuring-and-workflow-workbench-adr.md) | 控制台与调试流程 | 物理进程建模见 ADR-09，Proto 工作台拆分见 ADR-19。 |
| [ADR-14](./14-governance-dashboard-golden-suite-and-ci-gate-adr.md) | 大盘、黄金套件与 CI | 鉴权头见 ADR-20，门禁台账见 ADR-32，派生用例见 ADR-39。 |
| [ADR-19](./19-proto-contract-ia-unbundling-and-four-workbenches-adr.md) | Proto 工作台拆分 | 工作台职责延续，入口整合见 ADR-29、ADR-30。 |
| [ADR-30](./30-contract-library-and-three-lines-ia-adr.md) | 契约库与菜单 | 保留契约库，导航和审计入口见 ADR-32。 |
| [ADR-31](./31-rpc-replay-end-to-end-audit-and-production-readiness-adr.md) | 重放结果核验 | 保留真实回包、失败处理和重放隔离。拨号目标改为运行时解析，见 ADR-37。异步事件通道见 ADR-42。 |
| [ADR-32](./32-five-lines-flywheel-ux-dual-gate-and-audit-traceability-adr.md) | 双门禁与审计追踪 | 关联 MR、破坏性变更和 CI 回归结果。 |
| [ADR-40](./40-workbench.md) | 工作台与服务认领 | 六组菜单、任务视图、跨页定位与兼容。 |
| [ADR-39](./39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md) | 变异与派生黄金用例 | 严格编解码、断言、Mock 匹配和草稿隔离。 |
| [ADR-42](./42-pubsub-event-capture-and-injection-for-replay-adr.md) | Pub/Sub 契约事件捕获、重放注入与全工作台展示 | `Accepted`。eBPF 捕获 `PUBSUB_ProduceDataOneWay` 契约事件，Agent 内嵌纯 Go 协议客户端按因果锚点注入 Broker（零 CGO / 零外部子进程），并打通事件解剖、录制对账、调用链泳道融合、拓扑只读叠加与重放闭环。订阅侧自动补挂、门禁补强与跨会话导入演进见 ADR-43。 |
| [ADR-43](./43-pubsub-subscriber-aware-capture-and-replay-guard-adr.md) | Pub/Sub 订阅侧感知补挂与重放门禁 | `Proposed`。按实际执行顺序校验事件依赖，对同租户发布者按 PID 与 topic 补挂。第 5 节记录现场 Q1–Q7 反馈、失败重放核查方法与待验证项。 |
| [ADR-45](./45-user-friendly-identifier-display-policy-adr.md) | 用户友好编号展示策略 | `Accepted`。统一录制/调用链/重放/事件/黄金套件的编号展示语义：`#` 专指会话捕获序号 `seq_no`，主键显式标 `ID:`，`SNO` 不加 `#`，局部序号带作用域词；API 契约与快照结构零改动。 |
| [ADR-46](./46-pubsub-recording-boundary-blind-capture-adr.md) | Pub/Sub 录制边界盲录与观测-契约分层 | `Accepted`。已完成 M46-A/B 实现（P-1/P-2 双入口盲录、契约 topic 豁免降采样、独立双 ringbuf/缓冲隔离、`contract_pubsub_observation_records` 分区观测表、观测聚合候选发现与事件目录 JSON 导入/版本化解码）及隔离真机 `V-2`/`V-3`/`V-4` 全量验收定案（非 root A 组最小能力集仅针对 Pub/Sub 匿名 uprobe 单项实测，生产 Agent 启动默认 `--require-caps=true` 校验含 `tracefs` 在内的完整权限并推荐 `sudo`；五出口清理、六层洪峰对账、6 组截断边界与 `ESC_PARA_EVENT` 双端同构均已闭环）；M46-C1a 具备启动条件，M46-C1b 须独立准入评审。 |
