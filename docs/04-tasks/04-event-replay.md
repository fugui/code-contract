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

- 顺序样本逆序勾选 863、848，核对普通执行为 848 → 863。同时间戳再核对序号与 ID。黄金执行保持 22 → 11 的人工编排，反向依赖拒绝。
- 以同一目标的 17、22 两条完整结果查询建立成功对照。单独替换第二条为仅请求、截断或缺帧，再测试重复通知、部分计划、错误控制器和未列明的第二个目标。拒绝时核查套件、条目和计数无残留。
- 在一个 Agent 配置两个端点，显式选择 B 应命中 B，缺省与不存在的 C 均不得回退到 A。相同绑定只勾一个实例，预览后变更 PID 必须重新确认。
- 首轮采用同租户 WAL 与 SC 联合录制。保留原套件，核实套件 1 和历史任务 18、19 的前置、逐 ID 消费及基线后再评估 CI 切换。随后只选 WAL 重录，按联调检查单对照。现场证据未齐时不推定曝光端可复用测量端配置。

## 补充回归入口

- [普通任务实际下发顺序](../../internal/server/diff/scheduler_adr31_test.go)和[黄金固化、草稿激活、CI 拒绝](../../handlers/golden_suite_handler_test.go)分别覆盖实际下发和接口持久化路径。
- [候选查询与鉴权](../../handlers/contract_event_binding_handler_test.go)、[端点歧义](../../internal/server/diff/event_endpoint_test.go)、[预览选择失效](../../internal/server/recorder/event_targets_test.go)验证建档及实例边界。
- [前端例外与消费耗时](../../frontend/src/__tests__/StatefulEventReplay.test.tsx)检查条目列表与重试后的计时起点。
