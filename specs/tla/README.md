# Agent 租约、主控恢复与探针清理 TLA+ 规约

本目录提供针对 `code-contract` 控制面与数据面租约协同协议的最小 TLA+ 形式化模型，独立于生产构建（零 CGO、不进入 Go 二进制与 `go.mod`）。

## 1. 文件说明

- [`agent_lease.tla`](./agent_lease.tla)：状态机模型，覆盖以下真实源码路径：
  - `internal/server/hub/lease.go`（`AcquireAgentLeases`、`VerifyAgentLeases`、`ReleaseAgentLeases`、`ForceUnlockAgentLease`）
  - `internal/server/recorder/orchestrator.go`（`StartSession`、`StopSession`）
  - `internal/server/recorder/recovery.go`（`RestoreRecordings`）
  - `internal/agent/server/http_server.go`（`handleHandshake`、`handleStopMonitor`、`handlePurge` / `PurgeIfMatch`）
- [`agent_lease_target.cfg`](./agent_lease_target.cfg)：**目标加固协议配置**（`FencedPurge = TRUE`、`CascadeForceUnlock = TRUE`），同时校验安全性不变量（`TypeOK`、`NoStolenProbe`、`LeaseSessionConsistent`）、活性（`EventualProbeCleanup`）与无死锁。
- [`agent_lease_current.cfg`](./agent_lease_current.cfg)：**当前代码映射配置**（已随 Go 侧修复同步收敛为 `FencedPurge = TRUE`、`CascadeForceUnlock = TRUE`）。

## 2. 运行方式

前置依赖：JRE 11+（推荐 `openjdk-21-jre-headless`）与单个 `tla2tools.jar`。

```bash
# 运行目标加固协议模型检测（CI 门禁，退出码 0）
make verify-tla

# 验证当前代码映射配置（修复合入后预期退出码 0）
make verify-tla-audit
```

### 离线 / 内网环境

不要将 `tla2tools.jar` 提交进 Git。内网环境可提前将 JAR 放到任意路径，并通过环境变量指定：

```bash
TLA_TOOLS_JAR=/opt/tools/tla2tools.jar make verify-tla
```

若未设置 `TLA_TOOLS_JAR`，脚本默认查找 `$HOME/.cache/tla/tla2tools.jar`；缺失时会从固定版本的 GitHub Release 下载并校验 SHA256。

## 3. 已修复的历史并发反例

初版模型检测在 `FencedPurge = FALSE`、`CascadeForceUnlock = FALSE` 下暴露了 3 类真实并发问题，现已全部在 Go 生产代码中修复并沉淀为确定性回归单测：

1. **异步 `/agent/v1/purge` 缺少 fencing token（`session_id`）及 `X-Claim-Code`**：
   - 修复：`AgentServer.PurgeIfMatch` 在同一把 `s.mu` 锁内原子校验 `(X-Expected-Lease-Type, X-Expected-Lease-Ref)` 后才执行清理（不匹配返回 `409 Conflict`）；`hub.dispatchPurgeTargets` 统一携带 `X-Claim-Code` 与期望租约头（空闲手动清理保留无条件兼容）。
   - 回归单测：`internal/agent/server/server_test.go`（`TestAgentServer_PurgeFencing_RejectsStaleLeaseAndPurgesMatch`）。
2. **多 Agent 会话强解/过期接管未级联清理（且强解遗漏 `PENDING`）**：
   - 修复：`ForceUnlockAgentLease` 与 `AcquireAgentLeases` 按 `id ASC` 升序加锁（含兄弟 Agent 集合自动扩张重试防死锁），在同一事务内将受影响的 `PENDING`/`RECORDING` 会话置为 `FAILED`、释放同批次全部 Agent，并在提交后向释放节点发送 Fencing `/purge`。
   - 回归单测：`internal/server/hub/lease_tla_regression_test.go`（`TestForceUnlock_CascadesMultiAgentAndPendingSession_WithFencedPurge`、`TestAcquireAgentLeases_ExpiredTakeover_CascadesEvictedMultiAgentSession`）。
3. **`PENDING` 窗口租约失效或被抢占后，`StartSession` 仍覆盖新会话探针**：
   - 修复：`StartSession` 在每次下发 `/monitors/sync` 前调用 `hub.VerifyAgentLeases`，在最终 `PENDING -> RECORDING` 事务内调用 `hub.VerifyAgentLeasesTx`（`FOR UPDATE` 锁定复核）并限定 `status = PENDING`；失权时回滚已同步节点并映射为 `409 Conflict`。
   - 回归单测：`internal/server/hub/lease_tla_regression_test.go`（`TestVerifyAgentLeases_DetectsLostOrExpiredLease`）、`internal/server/recorder/recorder_test.go`（`TestStartSession_AbortsOnMidFlightLeaseLoss`）。

如需重演历史反例，可临时将配置文件中的 `FencedPurge` 或 `CascadeForceUnlock` 改为 `FALSE` 后运行 `make verify-tla-audit`。

> **治理约定**：`specs/tla/*.tla` 与 `*.cfg` 中的不变量属于受保护规约层，后续修改租约或恢复协议时应同步更新规约与 Go 回归单测。
