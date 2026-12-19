# ADR-43 真机联调检查单

**现场状态　□ 未开始　□ 进行中　□ 通过　□ 阻塞**

范围涵盖 [ADR-44](../05-adr/44-intranet-access-policy-adr.md) 两个阶段和 [ADR-43](../05-adr/43-pubsub-subscriber-aware-capture-and-replay-guard-adr.md) 的 M4-P0、M4-A、M4-B。先建立 WAL 与 SC 联合录制对照，再验证只选 WAL 的自动补挂。所有编号取本次实际数据。历史会话、进程号和绑定 ID 均不可复用。

请现场复制一份本页。每项填写通过、失败、未测或不适用，并附证据编号。涉及其他租户、非预期对外访问、真实发布与平台注入并发或退出后探针残留时，**立即停止该轮联调，保留日志和时间线**。未执行的真机项不可标为通过。

## 1. 环境与开测条件

| 字段 | 现场填写 |
| --- | --- |
| 联调人、时间区间、时区、反馈工单 | |
| Server / Agent 提交号与二进制 SHA-256、前端版本 | |
| CPU 架构、内核、BTF、发行版、Agent 权限 | |
| 产品、发布版本、契约指纹、Agent ID、SHARED / PRIVATE | |
| 录制端点代号、回放端点代号、各自 UID、Broker 代号 | |
| WAL、测量端 SC、曝光端 SC 的架构进程 ID / 实例 ID / PID | |
| 控制器角色依据、绑定 ID、版本、topic、入口服务与操作 | |
| 证据目录、可复查人、未覆盖限制 | |

- [ ] 使用允许重录的隔离研发环境。按本项目既有升级流程完成建库和重新录制准备，核对产品和契约版本。检查单不要求迁移任何旧记录。禁止在共享生产库做重置或故障演练。
- [ ] Server 和 Agent 使用同版构建，刷新握手。检查 `contract_event.supported`、`target_filter` 和 `mount_points`。回放前核验 `inject_ready`、目标进程 UID 和共享环境授权。通用 `probe_ready` 只作参考，以目标进程的符号预检及实际回执为准。
- [ ] 为每个相关进程核对 Agent、实际 CSG 端点和 UID。确认发布者已纳管且为 `ARMED`，同一 Agent 没有其他录制或重放租约。核对控制器角色以当前部署事实为准，单独记录同一实例的多个 PID。
- [ ] 在架构工作台配置已核实的事件绑定。测量端候选为 SC 发布、WAL 订阅、`MSC_PARA_EVENT`、`WALService-WALService / WALGetResultPeriodicScanA`、16 字节通知、`actionId` 偏移 8。核实后才启用并设有状态。多 PID 需填一项非敏感的完整启动参数，要求唯一命中，不能填正则或子串。曝光端的 `ESC_PARA_EVENT` 单独确认，当前不假设二者可互换。
- [ ] 使用隔离 Broker 和仿真下游，确保没有独立真实发布者刺激同一入口，`MOCK_MISS` 不得外泄。只走同会话快照或已固化套件，禁止跨会话拼接。现场只回传脱敏标识和摘要，不附完整命令行、令牌、认领码、原始载荷或密钥。

### 只读取证

由现场获授权的操作者在目标宿主机执行。先设 `AGENT_PID`、`SC_PID` 为本轮进程号。检查容器内进程时进入对应的 PID 和挂载命名空间。若工具不可用，注明替代证据。

```bash
uname -m
uname -r
test -r /sys/kernel/btf/vmlinux && echo BTF_OK
ps -o pid,uid,comm -p "$AGENT_PID,$SC_PID"
awk '/libdophipubsub[.]so/ {print $NF}' "/proc/$SC_PID/maps" | sort -u
ls -l "/proc/$AGENT_PID/fd" | grep -E 'perf_event|bpf|ringbuf'
bpftool prog show
bpftool map show
bpftool perf show
```

对上一步实际映射的库用 `readelf -Ws <库路径> | grep PUBSUB_ProduceDataOneWay` 核对导出符号。对本次 Agent 进程的可执行文件用 `sha256sum /proc/$AGENT_PID/exe` 取摘要。分别在待命、采集中、停止后记录匿名 perf 文件描述符与 BPF 对象的增量。仅凭 `uprobe_events` 为空无法证明清理完成。

## 2. 同一业务输入做两组对照

| 轮次 | 操作 | 预期 | 现场结果 / 证据 |
| --- | --- | --- | --- |
| A 联合录制 | 同租户选择 WAL 和 SC，确认预览后启动 | SC 的来源为 `selected_publisher`，相同 PID 只挂一次。完成一轮排队与结果查询 | |
| A 仿真回放 | 只选 WAL 的两个入口，先勾后发生的结果入口，再勾排队前置。记录实际记录 ID 列表与推荐 | 推荐、闭包、任务、实际执行按采集时间、序号、ID 升序。前置 PASS，目标全部必需通知已消费，基线 PASS | |
| B 仅选 WAL | 重新录制相同业务输入，不选 SC 的 RPC | 预览和回执出现 `auto_publisher_heal`。SC 只挂发布探针，无 SC 的 RPC 实例或额外 RPC 帧。WAL 自身的出站排队和查询仍可见 | |
| B 仿真回放 | 使用 B 本轮前置、入口和推荐事件，禁止从 A 借用 | 同样取得全部必需 ID 的消费确认和基线 PASS。逐项解释 A、B 差异 | |
| C 快速录制 | 从发现结果只选 WAL 发起直录 | 同 B 的隔离规则，检查会话回执和事件归属，RPC 重连告警仍保留 | |

每轮从录制开始前触发，到收到最后一条结果查询应答后再停录。A 未成功时可继续核实 B 的挂载隔离，暂不能认定自动补挂解决了回放问题。

- [ ] 录制预览、会话 `process_diagnostics`、实际挂载及 `contract_event_records` 逐项核对。发布者实例、PID、UID、topic 和绑定 ID 集合都要一致。多订阅者共享事件时核对 `binding_ids` 全集。
- [ ] 逐条检查前置 `SCQueueActionA` 应答的 `actionids`、通知和结果入口作用域内 `SCGetActionResultA` 请求及其 Mock 应答。排队次数不决定应消费几个 ID。缺查询证据时记录缺口并重录。
- [ ] 只承认目标作用域中首次发送开始后的同 ID 查询命中，包含发送过程中发生的快速回调。检查 `first_send_at_ns <= consumed_at_ns`，首次发送前、其他条目和兜底 Mock 均不得记为消费。每条计划最多两次尝试，重试键保留后缀，审计按基础计划键对应。
- [ ] 单独记录 `GetExceptionConfig` 等无关调用的 `MOCK_MISS`，确认实际断言、耗时与失败层。`injected`、`injected_not_consumed` 或仅见排队命中均不能算通过。

### 每个必需 actionId 复制一行

| 轮次 / session / task | 前置 → 目标 / 作用域 | 排队 ID / 结果查询 ID | 事件 ID / topic / PID | 原 ID → 注入 ID | 计划键 / 尝试数 | 首发与消费时间 ns / 命中层 | 条目结果 / 证据 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| A | | | | | | | |
| B | | | | | | | |

## 3. 异常、权限及黄金套件

除重复固化外，每次只改变一个条件。记录实际 HTTP 状态、业务错误码、会话诊断或任务结果。录制降级时原本有权限的 RPC 应照常录制。

| 编号 | 操作 | 必须观察到 | 结果 / 证据 |
| --- | --- | --- | --- |
| N1 | 取消事件勾选，另测空列表、旧 Agent、未配置、精确版本停用 | 无误挂，回执能定位原因。不恢复全局同范围项或模板。其他版本和订阅者不受影响 | |
| N2 | 缺端点、UID 不符、跨 Agent、发布者未布防、进程退出、符号缺失、角色参数缺失或命中两个 PID | 仅跳过相应事件或明确整批挂载失败，保留 RPC。未授权的 PRIVATE 查询返回 403，租约争抢返回 409 | |
| N3 | 分别验证未挂载、挂载后未发布、已发布但不选计划、多入口漏一项、必需 ID 漏一个 | 无效重放被 422 拒绝，诊断可定位入口。查询异常不可解释为没有依赖 | |
| N4 | 缺前置、前置在后、跨会话事件、错误控制器、重复通知、Oneway 目标、注入未就绪、UID 漂移 | 422 或身份授权类 403，拒绝错误计划，不发出通知。前置执行失败时不触发对应注入 | |
| N5 | 将关键出站 Mock 放到第 501 条及以后，重复同一操作但分属两个入口 | 仍识别关键 ID，不能借用另一条目的查询。记录完整出站数与目标命中范围 | |
| G1 | 用无效计划新建黄金套件，再用相同编码正确固化。同一批次重复追加 | 首次无空套件、无编码占用。追加后每批的前置引用只指向本批条目 | |
| G2 | 调整套件使较大的条目 ID 排在较小 ID 前，再尝试把前置移到目标之后或删除 | 合法编排按 `order_no` 执行。破坏依赖时拒绝且原顺序、状态和计数不变 | |
| G3 | 手工开启缺计划例外，分别测试空原因、无权账号和有权账号附原因 | 空原因 422、越权 403。允许项保留审计，固化缺计划条目仅为 DRAFT。激活、派生和下次执行重新校验 | |
| G4 | 重置后重新登记并录制两份不同 actionId 的完整样本 | 默认关闭，开启后两次手工可执行，无需重新授权。纯 RPC 手工与 CI 始终可用 | |
| G5 | 同机 A 仅手工、B 关闭，再逐端点开启手工及 CI | 逐格核对两类 CI 凭据、实际目标 PID、绑定 UID、主题白名单与注入计数 | |
| G6 | 交替查询就绪 A 与未就绪 B，停止 B、变更 UID、排队期间重启或撤销策略及绑定 | 不串租户，拒绝失效 PID，不改写 UID，停止下发并释放租约。核对旧 PID 退出和已清零两种同 UID 恢复，证实仅租约复核通过后回写。自检超时、候选无端点、命令与端口不同时匹配或策略关闭时不下发、不回写 | |
| G7 | 分别缺快照、移除一个消费回执、完整消费 | 预检阻断、执行后阻断、全部断言通过时放行。记录新任务号与每条尝试，验证 RPC 通过也不能掩盖缺失证据 | |
| G8 | 从发现到录制、重放、保存个人草稿，分别测试唯一目标和多个候选，再切换产品 | 已布防且空闲时额外登录、管理员代操作、技术 ID 及指纹输入均为零。多候选只选一次，切换产品清除旧目标 | |
| G9 | 保留套件 A，依次新建更晚的 B、追加与试跑草稿、撤销、转正再退回 | 默认门禁依次选择有生效条目的最新套件。显式指定空 B 返回 400 SUITE_EMPTY，全部无候选返回 404 SUITE_NOT_FOUND | |
| G10 | 分别以普通成员、模块相关开发者、负责人操作生效基线与服务认领 | 普通成员转正、退回均 403。开发者可维护基线，单凭开发者身份不能认领。绑定扩展及基线变更各预览一次并可查审计 | |
| G11 | 另一成员移除进程、停止共享录制，分别正常投递、模拟站内信不可用。测试私有越权及强制解锁 | 预览发起人、时长、进程、任务，确认一次。站内信失败不阻断，按录制批次查到双方身份、动作及结果。越权 403 | |
| G12 | 用隔离 Git 测试仓执行只读预检，再以管理员重跑和豁免 | 预检不更新评论及状态。正式操作仅由管理员执行，原因只填一次，按运行记录核对实际操作人 | |

> [ADR-44 §4](../05-adr/44-intranet-access-policy-adr.md) 的现场记录须使用本轮新样本。空白表示未验证。

## 4. 真机内核隔离与探针清理

- [ ] 记录目标内核加载结果、verifier 首个错误及上下文、实际挂载符号与 PID。用 `bpftool prog show` 对应本轮新增程序和 map ID，核对目标表上限 1024 个 PID、白名单键 68 字节、上限 256 个去重组合。用 `bpftool map show id <ID>` 和 `bpftool map dump id <ID>` 在停止前取证。不要修改内核表。
- [ ] 隔离用例中让同一实例的 PID A 只授权 X、PID B 只授权 Y。使用已批准的测试发布工具和专用测试 topic，四组逐一发出相同数量的有效通知。逐组记录发布成功数、内核统计增量、Agent 帧数和入库数。统计表键 0 表示捕获，键 1 表示过滤。检查丢失和读错计数，排除背景流量。仅凭数据库无行不能证明在内核拦截。

| PID / topic | 期望 | 发布数 | 内核捕获 / 过滤增量 | 帧 / 入库 | 证据 |
| --- | --- | --- | --- | --- | --- |
| A / X | 放行 | | | | |
| A / Y | 过滤 | | | | |
| B / X | 过滤 | | | | |
| B / Y | 放行 | | | | |

- [ ] 测试 63 字节合法名称与同前缀 64 字节名称，后者不得被截断放行。记录峰值组合数。容量越界或部分挂载失败时核对诊断及本批次资源回收。
- [ ] 分次演练下表。每次开始前 `ARMED` 无本轮 uprobe，采集中可见，结束后与开始前对比。中断主控与退出信号演练只在隔离机进行，结束后恢复连接并再录一次验证租约可用。

| 出口 | 会话 / 操作时间 | Agent perf FD 前 / 中 / 后 | BPF 程序与 Map 增量 | 租约释放时间 / 结果 |
| --- | --- | --- | --- | --- |
| 正常完成 | | | | |
| 取消录制 | | | | |
| Agent 清理接口 `/purge` | | | | |
| 主控失联满 5 分钟 | | | | |
| Agent 收到正常退出信号 | | | | |

## 5. 只读核对与反馈

优先使用工作台和 [接口说明](../03-api/04-event-replay.md)。需要精确的纳秒级时间戳时，使用原始响应或以下只读查询，避免 JavaScript 数值转换丢精度。在授权的测试库使用 psql，将三个变量设为本轮的实际数值。证据归档前脱敏。

```sql
SELECT id, process_id, direction, operation, req_captured_at_ns, seq_no
FROM contract_rpc_records WHERE session_id = :sid
ORDER BY req_captured_at_ns, seq_no, id;

SELECT id, occurred_at, process_id, pid, uid, topic, binding_ids, correlation
FROM contract_event_records WHERE session_id = :sid
ORDER BY occurred_at, id;

SELECT id, order_no, item_status, source_record_id, operation
FROM contract_golden_suite_items WHERE suite_id = :suite
ORDER BY order_no;

SELECT i.seq_no, i.record_id, i.suite_item_id, i.result_status,
       tr->>'plan_idempotency_key' AS plan_key, tr->>'idempotency_key' AS attempt_key,
       tr->>'injected_action_id' AS action_id, tr->>'status' AS event_status,
       tr->>'first_send_at_ns' AS send_ns, tr->>'consumed_at_ns' AS consume_ns
FROM contract_replay_items i
LEFT JOIN LATERAL jsonb_array_elements(COALESCE(NULLIF(i.event_trace, 'null'::jsonb), '[]'::jsonb)) tr ON true
WHERE i.task_id = :task ORDER BY i.seq_no, plan_key;
```

**回传摘要**

- 构建与环境代号、A / B / C 会话及任务 ID、套件与 CI ID、每组必需 ID 数和已消费数、最终 PASS 数。
- 失败项编号、最小复现步骤、预期与实测、首次偏差时间、前置和目标记录 ID、错误码、脱敏证据链接。
- 未测项与原因、恢复结果、现场负责人、下一次复测日期。注明是否建议扩大试用，以及仍待确认的控制器角色或契约差异。
- 将现场结论回填到 [ADR-43 第 5 节](../05-adr/43-pubsub-subscriber-aware-capture-and-replay-guard-adr.md) 对应问题。缺少 A / B 成功对照、内核隔离证据或清理证据时，结论保留为待验证。
