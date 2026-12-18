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

现行规则只对实际注入事件的任务生效。纯 RPC 重放、事件采集和查看记录无需办理注入授权。

| 目标和触发方式 | 现行校验 |
| --- | --- |
| `PRIVATE` | 校验资源权限和排他租约，无需单独的事件授权 |
| `SHARED` 手工执行 | 管理员可提交 `authorize_shared_event_injection=true` 授权本次。若 Agent 明确设有所有者，该所有者也可操作。常规共享 Agent 没有个人所有者。其他情况须匹配有效常设授权 |
| `SHARED` CI | 只接受目标套件和最终计划匹配的有效常设授权。缺少、过期、撤销或不匹配返回 `403 EVENT_INJECTION_SHARED_FORBIDDEN`。不继承单次授权或手工诊断例外 |

共享 Agent 的常设授权由管理员通过 `POST /api/agents/:id/event-injection-grants` 创建。指定 `target_type`、`target_id` 和 `expires_at` 或 `ttl_hours`。提供 `plan_fingerprint`，或省略该字段并提交最终 `plans` 由服务端计算摘要。用同路径 `GET` 查询，`DELETE /api/agents/:id/event-injection-grants/:grantId` 撤销。详情见[授权处理](../../handlers/event_injection_grant_handler.go)和[计划匹配](../../models/event_injection_grant.go)。

消费确认按 `consumer_service_name`、操作、目标条目、关联 ID 和首次发送时间判定。须同步升级主控与 Agent，旧 Agent 无法验证新增的服务维度。常设授权指纹纳入已解析的消费服务名，升级后请用最终计划复核授权。指纹变化需重新授权，禁止沿用不匹配的指纹或改用 CI 例外。

> **版本边界**　以上接口适用于现行版本。[ADR-44 §2](../05-adr/44-intranet-access-policy-adr.md) 拟在本次研发库重置后只使用共享测试环境策略，移除常设授权接口和逐任务授权参数，不迁移旧授权。该方案尚未上线。
