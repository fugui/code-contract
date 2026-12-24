# ADR-46 M46-A / M46-B 隔离真机联调操作核对清单

> **对应决策**：[ADR-46 v2.6.0](../05-adr/46-pubsub-recording-boundary-blind-capture-adr.md) §6 隔离真机验收项（`V-2` / `V-3` / `V-4`）。
> **适用范围**：本清单**仅限独立隔离测试环境执行**，用于 M46-A 正式上线前门禁与 M46-C1a 准入前置对账；严禁在共享环境或生产环境执行。

---

## 0. 执行前安全红线与环境基线

- [ ] 确认目标宿主机为**独立隔离测试机**（独占 Broker 与租户 UID，无其他团队/业务域共用）。
- [ ] 记录内核版本与参数：`uname -r`、`cat /proc/sys/kernel/perf_event_paranoid`、`ulimit -l`。
- [ ] 记录 `libdophipubsub.so` 路径与 SHA-256：`sha256sum <libdophipubsub.so>`，确认动态符号导出 `PUBSUB_ProduceDataOneWay` 与 `pubsubSubscribePassiveProc`（`nm -D <lib> | grep -E 'PUBSUB_ProduceDataOneWay|pubsubSubscribePassiveProc'`）。
- [ ] 记录执行前 tracefs 状态：`sudo cat /sys/kernel/tracing/uprobe_events`（备份基线，如存在旧轮次残留 `perf probe` 请先按 `V-2` 清理）。
- [ ] 确认本次测试所用 `code-contract-server` 与 `code-contract-agent` 均由当前版本构建（`./code-contract-agent -version`）。

---

## 1. V-2（P0｜M46-A 正式上线门禁）：非 root 最小能力集与真实 Agent 五出口清理

> [!IMPORTANT]
> 本节 A 组（4-cap 非 root）仅用于 `V-2` 隔离单项实测 Pub/Sub 匿名 uprobe 挂载与五出口清理（需显式加 `--require-caps=false`），**非生产 Agent 推荐基线**。生产 Agent 启动默认开启全量权限强校验（`--require-caps=true`，含 `tracefs` 读权限与 `cgroup2`），推荐直接使用 `sudo` 启动（非 root 需完整 5-cap 含 `cap_dac_read_search`）。

### 1.1 清理旧残留与验证非 root 最小 Capabilities

1. **清理历史 `perf probe` 残留**：
   ```bash
   sudo perf probe -l
   sudo perf probe -d '*'
   sudo cat /sys/kernel/tracing/uprobe_events   # 期望为空
   ```
2. **A 组（基础最小集）**：以非 root 用户赋予 `CAP_BPF,CAP_PERFMON,CAP_SYS_PTRACE`（以及网络捕获基线 `CAP_NET_ADMIN`）启动 Agent：
   ```bash
   sudo setcap 'cap_bpf,cap_perfmon,cap_sys_ptrace,cap_net_admin=ep' ./code-contract-agent
   getcap ./code-contract-agent
   ```
   - 发起一次开启盲录（`blind_observation=true`）的录制会话，观测 Agent 启动日志与会话诊断：
     - [ ] `rlimit.RemoveMemlock()` 行为结果已明确记录；若出现 `EPERM (MEMLOCK may be too low)`，切换至 **B 组**叠加 `cap_sys_resource=ep` 复测并明确结论。
     - [ ] 确认 `ARMED` 待命期（未开始录制）`ls -l /proc/$(pidof code-contract-agent)/fd | grep perf_event` 数量为 **`0`**。
     - [ ] 确认 `CAPTURING` 录制期间 `anon_inode:[perf_event]` FD 数等于已挂 `(pid, hook)` 链接数，且 `/sys/kernel/tracing/uprobe_events` **零新增**（严禁回退写入 tracefs）。
   - **已实证提示**：6.4 内核（`perf_event_paranoid=2`、`ulimit -l=8192KB`）下 A 组已可直接通过 `rlimit.RemoveMemlock()`，无需 `cap_sys_resource`；非 root 若未放开 tracefs 只读权限（DAC 权限），核心常驻钩子 `sched_process_exec`（2/3）会因 `permission denied` 退化为 2s 后台进程巡检，**该结论仅对 Pub/Sub 与 DRT 匿名 uprobe 成立；TCP 入站（TCP-In）依赖 syscall tracepoint，tracefs 不可读会导致 TCP 录制 fail-fast（HTTP 503 `INGRESS_UNAVAILABLE`）**。生产 Agent 启动默认强制校验完整权限含 `tracefs` 可读（`--require-caps=true`，推荐 `sudo` 运行，不足则直接退出）；仅做 `V-2` 隔离单项实测或纯 uprobe 场景时才需传 `--require-caps=false` 或补充 `cap_dac_read_search`。

### 1.2 真实 Agent 五出口幂等清理验证

依次构造 5 种退出/停录场景，每次结束后等待 ≤ 3s 核对 `ls -l /proc/$(pidof code-contract-agent)/fd | grep perf_event` 与 `/sys/kernel/tracing/uprobe_events`：

| # | 退出场景 | 操作方式 | `perf_event` FD 归零 | `uprobe_events` 零新增 | 结论 |
| --- | --- | --- | --- | --- | --- |
| 1 | 正常停录完成 | `POST /api/recording-sessions/:id/stop` | [ ] 0 | [ ] 0 | 待填 |
| 2 | 录制中取消 / 超限停录 | 设 `max_duration_sec=15` 或手动停止 | [ ] 0 | [ ] 0 | 待填 |
| 3 | `/purge` 强清 | 调 Agent `POST /agent/v1/purge`（带 `X-Agent-Claim-Code`） | [ ] 0 | [ ] 0 | 待填 |
| 4 | 主控失联 5 分钟定时器 | 断开主控心跳/WS 后静待看门狗触发（或在隔离机缩配测试窗口） | [ ] 0 | [ ] 0 | 待填 |
| 5 | Agent 进程退出信号 | `kill -TERM $(pidof code-contract-agent)` | [ ] 进程退出无孤儿 | [ ] 0 | 待填 |

---

## 2. V-3（P0｜M46-A 正式上线门禁）：多挂点回滚、`RemovePID` 双删、新建线程与洪峰六层对账

### 2.1 `(pid, hook)` 多挂点健壮性

- [ ] **同 PID 双挂（P-1 + P-2）**：明选目标进程并开启 `blind_observation=true`，验证同一 PID 同时捕获 `PUB` 与 `DELIVER`，且 `auto_publisher_heal` 自动补挂发布者**只挂 P-1、绝不挂 P-2、不产生 `0x0A` 观测记录**。
- [ ] **同 PID 双挂第二挂点失败回滚**：生产路径固定 `AllowP2Degrade: true` 优先保 P-1（降级保 P-1 见下条真机验证）；`AllowP2Degrade=false` 的整批回滚分支由单测 `TestADR46_MultiHookAttachRollbackDegradeAndRemovePID` 覆盖断言（P-1 回滚关闭、`ActiveLinkCount()==0` 且返回错误）。
- [ ] **单进程热移除（`RemovePID` 双删）**：双进程录制期间调 `DELETE /api/recording-sessions/:id/processes/:processId` 移除其中一个进程，验证该进程的 P-1 + P-2 `perf_event` FD 双删、后续不再入库其观测记录，而另一进程 RPC/契约/观测持续正常。
- [ ] **运行期新建工作线程**：在 `CAPTURING` 期间触发目标进程新建工作线程发布/消费 Pub/Sub 消息，确认新线程自动命中 uprobe 并落库。
- [ ] **P-2 降级保 P-1**：若目标库或 ABI 异常触发 P-2 降级，核对会话诊断出现降级提示且 P-1 仍正常采集。

### 2.2 合成洪峰对照实验与六层对账

准备固定输入（相同业务脚本与时长）：叠加高频心跳突发（如 `AllProcessInfo` / `SWP_EH_EVENT`）+ `~29/s` 已绑定契约事件（`MSC_PARA_EVENT`）+ 人为慢 DB 写延迟（或停录瞬间突发积压）。

1. **基线组（`blind_observation=false`）**：记录核心 RPC 捕获帧数 `RPC_base`、`0x09` 契约事件落库数 `EV_base`。
2. **实验组（`blind_observation=true`）**：执行相同输入并停录，从 `GET /api/recording-sessions/:id` 与 `GET /api/recording-sessions/:id/pubsub-observations` 读取 `stats_summary` / `suppression_summary`：

| 指标 | 基线组 (`blind=false`) | 实验组 (`blind=true`) | 验收要求 | 结论 |
| --- | --- | --- | --- | --- |
| 核心 RPC 捕获帧数 | 待填 | 待填 | 与基线一致（零被观测帧挤丢） | [ ] |
| `0x09` 契约事件落库数 | 待填 | 待填 | 与基线一致（契约 `CONTRACT_EXEMPT` 豁免降采样，双 ringbuf 隔离） | [ ] |
| ① 采样前命中数 (`pre_sample_hits`) | N/A | 待填 | `>= ② + ③ + ④ + ⑤ + ⑥` | [ ] |
| ② 主动抑制数 (`active_suppressed`) | N/A | 待填 | 心跳/突发按默认规则与 5s 窗口抑制生效 | [ ] |
| ③ 内核 ringbuf 丢弃 (`kernel_ringbuf_drops`) | N/A | 待填 | 计数准确、仅发生在观测 ringbuf | [ ] |
| ④ Agent 缓冲丢弃 (`agent_buffer_drops`) | N/A | 待填 | 预算耗尽仅丢观测缓冲，不挤占 64MB 核心缓冲 | [ ] |
| ⑤ 主控异步队列丢弃 (`server_queue_drops`) | N/A | 待填 | 慢 DB 下不阻塞 WS 读循环，计数准确 | [ ] |
| ⑥ 实际落库数 (`persisted_count`) | N/A | 待填 | 与 `SELECT COUNT(*) FROM contract_pubsub_observation_records WHERE session_id=...` 精确相等 | [ ] |
| 停录排空顺序与超时计数 (`drain_timeout_drops`) | N/A | 待填 | 严格「停探针 → 排空核心+观测队列 → 最后发 `0x07`」，尾部不被提前截断 | [ ] |

---

## 3. V-4（P1｜M46-A 联调 / M46-C1a 准入）：4095/4096/4097B 截断边界与 `ESC_PARA_EVENT` 配对

### 3.1 内核先剥头再按 `4096B` 截断（6 组精确边界）

通过隔离环境发送/投递精确净载荷长度的 `DataWithTrace` 消息，逐组核对 `contract_pubsub_observation_records`（`orig_len`、`truncated`、`octet_length(payload_bytes)`、剥头后 SHA-256 与尾字节完整性）：

| # | `DataWithTrace` 净长度 | `usExternHeadLen` | 含外头总长度 | 期望 `truncated` | 期望保留载荷字节数 | 无脏内存 / 尾字节校验 | 结论 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 1 | `4095 B` | `0 B` | `4095 B` | `false` | `4095 B` | [ ] SHA-256 一致 | 待填 |
| 2 | `4096 B` | `0 B` | `4096 B` | `false` | `4096 B` | [ ] SHA-256 一致 | 待填 |
| 3 | `4097 B` | `0 B` | `4097 B` | `true` | `4096 B`（仅前 4096B） | [ ] 标记截断且禁可信解码 | 待填 |
| 4 | `4095 B` | `20 B` | `4115 B` | `false` | `4095 B` | [ ] SHA-256 一致 | 待填 |
| 5 | **`4096 B`** | **`20 B`** | **`4116 B`** | **`false`** | **`4096 B`（核心边界！）** | [ ] **严禁误截为 4076B** | 待填 |
| 6 | `4097 B` | `20 B` | `4117 B` | `true` | `4096 B`（仅前 4096B） | [ ] 标记截断且禁可信解码 | 待填 |

> **入库字段口径说明**：`OK` 行 `orig_len` 记录剥头后的 `DataWithTrace` 净长度（如 `4095/4096 B`），`payload_bytes` 存储解包后的内层 `RawData`（核对内层 `raw_sha256` 一致）；截断行（`truncated=true`、`envelope_status=DECODE_FAILED`）原样存储前 `4096 B` `DataWithTrace` 切片并校验无脏内存与尾字节完整。

### 3.2 `ESC_PARA_EVENT` 双端同构配对（M46-C1a 准入前置）

- [ ] 在隔离环境触发 ESNC 发布 `ESC_PARA_EVENT`，同步捕获发布侧（P-1）与订阅侧（P-2，剥离 `usExternHeadLen` 后）样本。
- [ ] 核对同消息 P-1 与 P-2 的：
  - `DataWithTrace` 完整载荷 SHA-256 逐字节一致；
  - 内层 `RawData` 16B `SCActionResultAvailableMsg` SHA-256 一致；
  - 内层 `traceId` / `spanId` / `fatherSpanId` 两侧一致且 `spanId` 高 32 bit 为 `0`（不混用 extern head）。

---

## 4. 收尾与脱敏归档

- [ ] 停止全部测试录制会话，确认 Agent 租约释放、无残留 uprobe、无新增 tracefs 条目。
- [ ] 删除测试产生的临时录制会话，核对 `contract_pubsub_observation_records` 已级联清空。
- [ ] 对证据包中的宿主机 IP、绝对路径、租户名与明文业务载荷脱敏后，将实测摘要回填至 [ADR-46 §6 剩余核实项汇总表](../05-adr/46-pubsub-recording-boundary-blind-capture-adr.md#剩余核实项汇总表)。
