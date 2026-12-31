# Agent 租约、主控恢复与探针清理 TLA+ 规约

本目录提供针对 `code-contract` 控制面与数据面租约协同协议的最小 TLA+ 形式化模型，独立于生产构建（零 CGO、不进入 Go 二进制与 `go.mod`）。

## 1. 文件说明

- [`agent_lease.tla`](./agent_lease.tla)：状态机模型，覆盖以下真实源码路径：
  - `internal/server/hub/lease.go`（`AcquireAgentLeases`、`ReleaseAgentLeases`、`ForceUnlockAgentLease`）
  - `internal/server/recorder/orchestrator.go`（`StartSession`、`StopSession`）
  - `internal/server/recorder/recovery.go`（`RestoreRecordings`）
  - `internal/agent/server/http_server.go`（`handleHandshake`、`handleStopMonitor`、`handlePurge`）
- [`agent_lease_target.cfg`](./agent_lease_target.cfg)：**目标加固协议配置**（`FencedPurge = TRUE`、`CascadeForceUnlock = TRUE`），同时校验安全性不变量（`TypeOK`、`NoStolenProbe`、`LeaseSessionConsistent`）、活性（`EventualProbeCleanup`）与无死锁。
- [`agent_lease_current.cfg`](./agent_lease_current.cfg)：**当前代码现状审计配置**（`FencedPurge = FALSE`、`CascadeForceUnlock = FALSE`），用于稳定复现真实并发反例。

## 2. 运行方式

前置依赖：JRE 11+（推荐 `openjdk-21-jre-headless`）与单个 `tla2tools.jar`。

```bash
# 运行目标加固协议模型检测（CI 门禁，退出码 0）
make verify-tla

# 按当前 lease.go/recovery.go 现状审计，输出 TLC 最小并发反例（预期发现违规并退出非 0）
make verify-tla-audit
```

### 离线 / 内网环境

不要将 `tla2tools.jar` 提交进 Git。内网环境可提前将 JAR 放到任意路径，并通过环境变量指定：

```bash
TLA_TOOLS_JAR=/opt/tools/tla2tools.jar make verify-tla
```

若未设置 `TLA_TOOLS_JAR`，脚本默认查找 `$HOME/.cache/tla/tla2tools.jar`；缺失时会从固定版本的 GitHub Release 下载并校验 SHA256。

## 3. 现状审计（`agent_lease_current.cfg`）揭示的并发问题

在 `FencedPurge = FALSE`、`CascadeForceUnlock = FALSE` 下，TLC 会立即找出真实竞态路径，主要对应：

1. **异步 `/agent/v1/purge` 缺少 fencing token（`session_id` / epoch）**：
   `ForceUnlockAgentLease` 在 DB 事务清空租约后通过 goroutine 异步发送 `/purge`，若新会话已在同机抢到租约并挂上探针，迟到的 `/purge` 调用 `s.PurgeAll()` 会无条件误杀新会话探针（违反 `NoStolenProbe`）。
2. **多 Agent 会话强解/过期接管未级联清理**：
   - `ForceUnlockAgentLease` 仅清空单个 `agentID` 的租约且只更新 `status = RECORDING`（遗漏 `PENDING` 与同会话其余 Agent），导致其余 Agent 仍被挂在已失败会话名下（违反 `LeaseSessionConsistent`）。
   - `AcquireAgentLeases` 惰性覆盖已过期租约时同样未级联失败被淘汰会话与释放其余 Agent。
   - `StartSession` 在进入 `RECORDING` 前未二次核验 DB 中全部目标 Agent 租约仍归属当前会话且未过期。

> **治理约定**：`specs/tla/*.tla` 与 `*.cfg` 中的不变量属于受保护规约层。后续修复 Go 实现后，应将反例轨迹沉淀为 Go 确定性单测，再逐步把 `agent_lease_current.cfg` 收敛到目标协议。
