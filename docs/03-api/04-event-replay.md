# 契约事件录制和重放接口

[使用范围](../01-features/05-event-replay.md) · [作用域](../02-design/11-event-replay.md) · [真机联调检查单](../06-ops/04-pubsub-event-replay-hardware-checklist.md)

## 录制

接口沿用当前产品、版本和用户权限。`process_id` 是运行实例 ID，`publisher_process_id` 和 `subscriber_process_id` 是架构进程 ID，`pids` 仅表示宿主机 PID。建档时请区分三类标识。

| 请求 | 约定 |
| --- | --- |
| `POST /api/contract-event-bindings`、`PUT /api/contract-event-bindings/:id` | 通过 `publisher_arg` 指定一项经核实的非敏感启动参数。同实例存在多个 PID 时，须且只能命中一个。topic 最长 63 字节，不允许内嵌 NUL |
| `POST /api/recording-sessions/event-targets/preview` | 正文为 `{"target_process_ids":[101]}`。返回 `targets`、`diagnostics`。预览不获取租约，不挂探针 |
| `POST /api/recording-sessions` | 在原字段上可指定 `included_event_binding_ids`。未传表示在服务端重新解析全部有效项，空数组表示关闭事件采集。可用 `excluded_event_binding_ids` 进一步排除。前端只发送预览后勾选的绑定 ID，不信任客户端指定的 PID、UID 或 topic |
| `GET /api/recording-sessions/:id` | `process_diagnostics` 追加 `EVENT_MOUNTED` 或 `EVENT_SKIPPED`，根据 `message` 及可用的 `event_target`、`resolved_pid`、`resolved_uid` 检查结果 |
| `GET /api/recording-sessions/:id/contract-events` | 支持 `topic`、`side`、`page`、`page_size`。检查 `process_id`、`pid`、`uid` 与 `binding_ids`。多绑定共享事件时不指定单个 `binding_id` |
| `GET /api/recording-sessions/:id/contract-events/reconcile?topic=MSC_PARA_EVENT` | 按会话比较发布和排队 ID。每个目标的实际消费仍须逐项检查 |

Agent 握手通过 `contract_event.target_filter` 声明按 PID 和 topic 组合隔离的能力。监控下发只认 `event_targets`，不合入 RPC PID 或全局 topic。老 Agent 缺少能力时，本次只录 RPC 并返回原因。每项的 `source` 为 `selected_publisher` 或 `auto_publisher_heal`。下例全部数字为示例值。

```json
{
  "event_targets": [{
    "process_id": 102, "arch_process_id": 3, "process_name": "SC",
    "csg_endpoint": "tenant-a", "pids": [1001, 1002], "expected_uid": 1000,
    "source": "auto_publisher_heal", "cmd_pattern": "sc_proc", "publisher_arg": "--role=measure",
    "topics": ["MSC_PARA_EVENT"], "binding_ids": {"MSC_PARA_EVENT": [21]}
  }]
}
```

## 推荐、固化和执行

- `GET /api/recording-sessions/:id/event-injection-plans/suggest?record_ids=12,7` 接收选中成员，返回 `plans`、`events`、`warnings`。未选前置时根据提示补选。闭包返回 `event_warnings` 和 `stateful_topics`。
- `POST /api/replay-tasks` 和 `POST /api/golden-suites/curate` 使用同会话推荐计划。服务端根据 `event_record_id` 核实载荷、来源绑定与前置。保持有效绑定 ID 一致，版本切换后若规则已替换须重新录制。黄金快照使用 `reference_type=SUITE_ITEM` 和套件条目 ID。
- 手工创建、固化及 `POST /api/golden-suites/:id/execute` 可提交 `allow_stateful_blind=true` 和非空 `stateful_blind_reason`（最多 512 字节）。例外仅放宽本次所选范围中完全缺计划的条目。手工执行限管理员或 PRIVATE 目标所有者，固化限管理员或有生效条目管理权的负责人，缺计划条目仅存为草稿。`POST /api/gates/evaluate` 不接受例外。
- `event_trace` 中 `plan_idempotency_key` 与计划的 `idempotency_key` 对应，尝试键另带 `:次数`。首次发送时间记录为 `first_send_at_ns`。匹配目标和 ID 的作用域 Mock 触发 `consumed` 以及 `consumed_at_ns`，单纯注入成功不代表消费。

| HTTP 状态 | 排查方向 |
| --- | --- |
| 403 | 所有权、`STATEFUL_BLIND_FORBIDDEN`、`EVENT_INJECTION_SHARED_FORBIDDEN`、`EVENT_INJECTION_UID_MISMATCH` |
| 409 | Agent 租约争抢、套件条目编排冲突 |
| 422 | `STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN` 缺少依赖，`EVENT_INJECTION_PLAN_INVALID` 计划、顺序或实例身份错误，`EVENT_INJECTION_AGENT_NOT_READY` 注入未就绪 |
| 5xx | 版本、绑定或事件读取异常时保留原始错误并重试。不得把查询失败解释为无依赖 |
