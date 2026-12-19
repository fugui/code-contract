# 契约事件录制和重放接口

[使用范围](../01-features/05-event-replay.md) · [作用域](../02-design/11-event-replay.md) · [真机联调检查单](../06-ops/04-pubsub-event-replay-hardware-checklist.md)

## 录制

接口沿用当前产品、版本和用户权限。`process_id` 是运行实例 ID，`publisher_process_id` 和 `subscriber_process_id` 是架构进程 ID，`pids` 仅表示宿主机 PID。建档时请区分三类标识。

| 请求 | 约定 |
| --- | --- |
| `POST /api/contract-event-bindings`、`PUT /api/contract-event-bindings/:id` | 通过 `publisher_arg` 指定一项经核实的非敏感启动参数。同实例存在多个 PID 时，须且只能命中一个。topic 最长 63 字节，不允许内嵌 NUL |
| `POST /api/recording-sessions/event-targets/preview` | 正文为 `{"target_process_ids":[101]}`。返回 `targets`、`diagnostics`。预览不获取租约，不挂探针 |
| `POST /api/recording-sessions` | 在原字段上可指定 `included_event_binding_ids`。未传表示在服务端重新解析全部有效项，空数组表示关闭事件采集。可用 `excluded_event_binding_ids` 进一步排除。前端只发送预览后勾选的目标键，不信任客户端指定的 PID、UID 或 topic |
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
- 手工创建、固化及 `POST /api/golden-suites/:id/execute` 可提交 `allow_stateful_blind=true`、非空 `stateful_blind_item_ids` 和非空 `stateful_blind_reason`（最多 512 字节）。例外仅放宽本次所选范围中完全缺计划的条目。手工执行限管理员或 PRIVATE 目标所有者，固化限管理员或有生效条目管理权的负责人，缺计划条目仅存为草稿。`POST /api/gates/evaluate` 不接受例外。
- `event_trace` 中 `plan_idempotency_key` 与计划的 `idempotency_key` 对应，尝试键另带 `:次数`。首次发送时间记录为 `first_send_at_ns`。匹配目标和 ID 的作用域 Mock 触发 `consumed` 以及 `consumed_at_ns`，单纯注入成功不代表消费。

| HTTP 状态 | 排查方向 |
| --- | --- |
| 403 | 所有权、`STATEFUL_BLIND_FORBIDDEN`、`EVENT_INJECTION_SHARED_FORBIDDEN`、`EVENT_INJECTION_UID_MISMATCH` |
| 409 | Agent 租约争抢、套件条目编排冲突 |
| 422 | `STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN` 缺少依赖，`EVENT_INJECTION_PLAN_INVALID` 计划、顺序或实例身份错误，`EVENT_INJECTION_AGENT_NOT_READY` 注入未就绪 |
| 5xx | 版本、绑定或事件读取异常时保留原始错误并重试。不得把查询失败解释为无依赖 |

## 建档与拒绝示例

使用 `GET /api/contract-event-bindings/candidates?entry_operation=WALGetResultPeriodicScanA&version_id=7` 核对当前产品版本的活跃操作、契约和已认领的运行服务。候选只读。新建时选择候选会带入其版本，改为全局须在保存前确认范围。编辑已有绑定保留原范围。建档时 `dependency_group` 指定可互替的依赖组，`controller_role` 记录经确认的控制器，`controller_service_name` 为排队和查询使用的完整服务名。仍以 `publisher_arg` 核实宿主机进程。

多条规则关联同一入口时，下面的字段片段可用于已核实的同一发布进程。示例中的服务名和启动参数必须替换为部署现场的实际值。同组的另一个 topic 必须沿用相同控制器、发布进程和载荷布局。两个独立控制器须指定可区分的服务名。

```json
{
  "version_id": 7, "entry_service_name": "WAL-Main", "entry_operation": "WALGetResultPeriodicScanA",
  "subscriber_process_id": 2, "publisher_process_id": 3,
  "topic": "MSC_PARA_EVENT", "publisher_arg": "--role=measure",
  "controller_role": "measure", "controller_service_name": "SyncControlService-Main",
  "dependency_group": "measurement-ready", "payload_schema": "SCActionResultAvailableMsg",
  "correlation_field": "actionId", "correlation_offset": 8, "stateful": true, "enabled": false
}
```

预览结果的每项包含 `target_key`。启动时提交 `included_event_target_keys` 字符串数组，空数组关闭事件采集，省略时沿用绑定级过滤。两个过滤条件同时传入时取交集。选择失效后检查 `EVENT_SKIPPED`，重新打开预览。

普通任务和固化填写源记录 ID，手工执行填写套件条目 ID。以下片段只对 863 生效。

```json
{"allow_stateful_blind":true,"stateful_blind_item_ids":[863],"stateful_blind_reason":"单次验证结果等待超时"}
```

依赖缺失的 422 响应在 `code` 和 `error` 外提供 `affected_items` 与 `missing_dependencies`。按条目核查原因，修复后重新推荐并提交。不得根据报错自动开启例外。


```json
{
  "code": "STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN",
  "error": "入口 #863 结果查询 #865 的请求或应答不完整，请核实绑定、前置和通知后重新录制或选择完整调用链",
  "affected_items": [863],
  "missing_dependencies": [{"item_id": 863, "query_record_id": 865, "reason": "结果查询 #865 的请求或应答不完整"}]
}
```

## 部署与授权

- 登录后通过 `GET /api/agents/:id/event-policies` 查看本产品共享 Agent 的端点、已绑定 UID、当前版本主题和模式。管理员 `PUT` 同路径提交 `{"csg_endpoint":"tcp://test:8000","mode":"MANUAL"}`。模式为 `OFF`、`MANUAL`、`MANUAL_CI`。关闭无需在线，启用须解析端点的目标 PID。空端点、歧义或进程退出不能启用。
- `GET /agent/v1/event-channel/status?pid=...` 返回 `resolved_uid` 与 `inject_ready`，指定 PID 优先且不回退。仅传 uid 只检查通道。共享策略不允许时返回 403 EVENT_INJECTION_SHARED_FORBIDDEN，UID 不符返回 403 EVENT_INJECTION_UID_MISMATCH，通道异常返回 422 EVENT_INJECTION_AGENT_NOT_READY。
- 普通任务（`POST /api/replay-tasks`）自报 `CI_GATE` 返回 `403 TRIGGER_SOURCE_FORBIDDEN`。套件执行、草稿与改参试跑按手工规则，后两者标记 SINGLE_DEBUG。门禁 JWT 与 CI 凭据都要求 MANUAL_CI。纯 RPC 不检查注入策略，私有注入只认所有者。例外只适用于指定缺计划条目，不能绕过无效计划或允许发送。
- 保存绑定前通过 `GET /api/contract-event-bindings/impact` 查看环境及 CI 影响，保存写入操作审计。按目标条目、计划键及消费轨迹判定执行结果。即使断言通过，缺失或未确认消费也阻断门禁：`422 GATED_BREAKING_DIFF` 响应携带 `unconsumed_events[]`（含 `record_id`、`topic`、`plan_idempotency_key`、`status`、`attempts`、`event_record_id`、`injected_action_id`、`error_message`），Markdown 报告附带未确认消费事件明细表，按任务号查看尝试与断言。 `unconsumed_events` 汇总全部缺口。缺失标记 `missing`，同键重复标记 `duplicate`，证据与计划不符标记 `mismatch` 并返回计划中的条目、主题和事件记录 ID。

- Server 与 Agent 同版部署。开启策略和租约复核均使用 `?pid=` 回显的 `resolved_pid`、`resolved_uid`，UID 0 有效。下发 `expected_target_pid` 固定此次目标，`expected_tenant_uid` 来自策略或私有目标。运行中 UID 改变将中止注入。当指定 PID 已退出时，Agent 返回 `422` 和 `{"code":"EVENT_TARGET_PID_EXITED","pid":123}`，其中 `pid` 必须与请求相同。仅此信号或已清空的 PID 允许新事件任务在授权后通过 `/agent/v1/processes/discover` 查找唯一同端点匹配。身份不可读、探测失败或歧义返回 422，UID 漂移返回 403。租约后复核通过才回写 PID，排队期间不替换目标。重放预检只读。若当前 PID 已退出或已清空，预检保留 `event_channel_ready=false` 并提示新任务会在授权后尝试重新解析。
- 发布者来自采集时已核实的挂载回执。服务端将 `publisher_arch_process_id` 固化为计划的 `source_publisher_arch_id`，忽略调用方自报值。原绑定改指其他发布者时，请重新录制。
