# 事件重放交付顺序

实施范围见 [ADR-43](../05-adr/43-pubsub-subscriber-aware-capture-and-replay-guard-adr.md) 和 [场景说明](../01-features/05-event-replay.md)。现场使用 [真机联调检查单](../06-ops/04-pubsub-event-replay-hardware-checklist.md) 回传结果。

| 阶段 | 代码回归入口 | 现场验收 |
| --- | --- | --- |
| M4-P0 执行顺序 | [推荐与闭包](../../internal/server/callgraph/event_match_test.go)、[套件编排](../../internal/server/diff/event_injection_test.go) | 反向勾选仍按录制顺序执行，黄金条目按编排执行。记录同一次请求与结果 |
| M4-A 依赖与权限 | [绑定覆盖](../../models/event_scope_test.go)、[逐条覆盖与例外](../../internal/server/diff/coverage_test.go)、[契约字段和第 501 条 Mock](../../internal/server/diff/wal_coverage_test.go)、[固化失败与快照](../../handlers/golden_suite_handler_test.go) | 确认适用绑定，建立联合录制对照。核对缺项、草稿重验、CI 授权和审计 |
| M4-B 事件补挂 | [候选与去勾](../../internal/server/recorder/event_targets_test.go)、[Agent 身份与回执](../../internal/agent/server/event_capture_test.go)、[组合键](../../pkg/ebpf/pubsub_manager_test.go)、[多通知消费](../../pkg/replay/event_orchestrator_test.go) | 只选 WAL 复现对照，留存内核加载、交叉过滤、五出口清理与逐个 ID 的消费证据 |

## 验证与交付

- 修改探针后用 `go generate -run pubsub_probe ./pkg/ebpf` 更新两种字节序的 Go 绑定与内嵌对象。真机执行时不依赖编译工具。
- 在物理隔离测试库运行 `make test`，并执行 `make lint` 和 `make build`。单元测试中的模拟挂载不能代替现场 verifier 与 Broker 验证。
- 研发重建环境以新录制样本验收。M4-C 暂缓，M4-L 保持关闭，现场反馈由架构师复核后再决定后续范围。

## 回归样本与切换条件

- 逆序勾选本轮前置和目标样本，核对普通执行恢复录制顺序。同时间戳再核对序号与 ID。黄金执行保持人工编排，反向依赖拒绝。
- 以同一目标的 17、22 两条完整结果查询建立成功对照。单独替换第二条为仅请求、截断或缺帧，再测试重复通知、部分计划、错误控制器和未列明的第二个目标。拒绝时核查套件、条目和计数无残留。
- 在一个 Agent 配置两个端点，显式选择 B 应命中 B，缺省与不存在的 C 均不得回退到 A。相同绑定只勾一个实例，预览后变更 PID 必须重新确认。
- 首轮采用同租户 WAL 与 SC 联合录制。用重置后新建的套件和两次新录制任务核实前置、逐 ID 消费及基线后再评估 CI 切换。随后只选 WAL 重录，按联调检查单对照。现场证据未齐时不推定曝光端可复用测量端配置。

## 补充回归入口

- [普通任务实际下发顺序](../../internal/server/diff/scheduler_adr31_test.go)和[黄金固化、草稿激活、CI 拒绝](../../handlers/golden_suite_handler_test.go)分别覆盖实际下发和接口持久化路径。
- [候选查询与鉴权](../../handlers/contract_event_binding_handler_test.go)、[端点歧义](../../internal/server/diff/event_endpoint_test.go)、[预览选择失效](../../internal/server/recorder/event_targets_test.go)验证建档及实例边界。
- [前端例外与消费耗时](../../frontend/src/__tests__/StatefulEventReplay.test.tsx)检查条目列表与重试后的计时起点。

## ADR-44 共享环境回归

- [重置与策略](../../cmd/resetdb/main_test.go) 验证重复重置、保留项、旧表删除和默认关闭。严禁将测试 DSN 或重置目标指向正在使用的研发库。
- [策略矩阵](../../internal/server/diff/event_policy_test.go) 与 [Agent 自检](../../internal/agent/server/event_channel_routes_test.go) 覆盖同机租户、身份漂移、PID 退出、发布者更换、触发来源和消费证据。
- [门禁与租约](../../handlers/agent_event_policy_test.go) 使用实际门禁入口、两种凭据和模拟 Agent，核对排队期间收窄、关闭、停用绑定及 PID 更换。RPC 通过且缺消费时检查明细保留，完整证据作正对照。
- [十组验收套](../../handlers/adr44_acceptance_test.go) 与 [重启 PID 自动解析单测](../../internal/server/diff/event_pid_refresh_test.go) 端到端覆盖 ADR-44 §4 全部十组场景（含同/异 UID 重启解析、`403 TRIGGER_SOURCE_FORBIDDEN` 及门禁结构化 `unconsumed_events`）。
- 回归启动保留旧表及依赖、显式重置清理旧表。S02 必须等两轮任务自然结束并释放租约，核实不同指纹、两条 RPC 与消费证据均通过。S04、S05 覆盖空 PID 恢复、探测异常、候选冲突和拒绝后无回写。S07 核实门禁和报告对错配回执的处理，策略单测验证同批缺失、重复与错配的报告和审计。[重放提示](../../frontend/src/pages/ReplayWorkbenchPage/__tests__/event_channel.test.tsx) 区分等待进程的事件任务与纯 RPC。
- [现场验收](../06-ops/04-pubsub-event-replay-hardware-checklist.md) 单独归档。本轮自动化结果不替代 Broker、真实发布捕获和退出清理验证。

## ADR-46 录制边界盲录、事件目录与跨侧关联（M46-A / M46-B / M46-C1a）

对应决策：[ADR-46 v2.7.0](../05-adr/46-pubsub-recording-boundary-blind-capture-adr.md)。

| 阶段 | 状态 | 验收与回归入口 |
| --- | --- | --- |
| M46-A 观测盲录闭环 | **已交付** | 2026-12-23 完成 [隔离真机验收清单](../06-ops/05-adr46-isolated-baremetal-verification-checklist.md) `V-2`/`V-3`/`V-4` 全量 PASS（A 组非 root 最小能力集仅针对 Pub/Sub 匿名 uprobe 单项实测，生产 Agent 启动默认 `--require-caps=true` 校验含 `tracefs` 在内的完整权限并推荐 `sudo`；五出口归零、多挂点与双删、20 万/40 万六层洪峰精确对账、6 组剥头截断边界与 `ESC_PARA_EVENT` 双端逐字节同构）。 |
| M46-B 事件目录导入与版本化解码 | **已交付** | 2026-12-24 完成 [M46-B 预演指引](../06-ops/06-adr46-m46b-event-catalog-dry-run-guide.md) 端到端闭环：降级池唯一短名修复复验 `23/23` 自动 `MATCHED` 并固化 `proto_file`；原始 838 条清单正式导入（`created=823, skipped=15, forbidden=0`，零触碰注入授权表）；`AllProcessInfo` 增量升级 `updated=1, unchanged=822`；五类抽检（`PROTOBUF`/`C_STRUCT` 字节级核对/存量 103 条回溯解码/`RAW_BYTES` 兜底/`truncated=true` 拒解）全部 PASS。 |
| M46-C1a SC 结构体 SUB 归因与跨侧关联 | **核心已落地** | `uk_contract_er_dedup` 升级为 8 列（追加 `source_seq`）防微秒碰撞；`DELIVER` 契约入库与重放强校验独立核实的 `verified_publisher_arch_id` 与 `subscriber_arch_process_id`；[cross_side_test.go](../../internal/server/callgraph/cross_side_test.go)、[event_ingestor_test.go](../../internal/server/recorder/event_ingestor_test.go)、[ADR46CrossSideCorrelation.test.tsx](../../frontend/src/__tests__/ADR46CrossSideCorrelation.test.tsx) 覆盖 2 PUB + 4 DELIVER 保真、1:N 精确关联、弱候选隔离与抽屉展示。 |

> **后续边界**：通用 `PROTOBUF` 关联键重放扩展（M46-C1b）须独立准入评审；无前置纯通知型 SUB 重放（M46-C2）单列后续 ADR 评估，启用前持续禁止 `stateful=false` 开启 `inject_enabled`。
