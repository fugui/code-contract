# M68 作战卡：声明式断言预言机、下游 Mock 变异与双端严格匹配

- **里程碑编号**：`M68`（`ADR-39` Phase 2）
- **对应 ADR**：[`ADR-39` v0.2.0（基于录制 RPC 请求的 Schema 约束变异、派生黄金用例与双栏交互工坊架构决策）](../05-adr/39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md)
- **关联特性**：`F-14`、`F-25`、`F-61`
- **状态**：`⏳ 待启动`
- **前置依赖**：`M67` 已交付。

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-39`](../05-adr/39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md) §2 (`D2`, `D3`, `D4`) 与 §7 Phase 2 规划，交付 `ASSERTION_ONLY` 声明式断言引擎（含不可移除 Rule #0）与 `RediffTask` 双轨分流、CROS 下游应答重封包与离线 Mock 合成、以及双端 `strict_mock_match` 与去混池污染闭环：

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 2 / 68.1**<br>`ASSERTION_ONLY` 引擎与 `RediffTask` 双轨适配 | `internal/server/diff/assertion.go`<br>`internal/server/diff/assertion_test.go`<br>`internal/server/diff/evaluate.go`<br>`internal/server/diff/scheduler.go`<br>`handlers/mutation_workbench_handler.go` | 1. 实现 `ValidateAssertionRules`（至少 1 条、剥离 `rsp.`、全类型×操作符矩阵、RE2 长度 `<=256`）与 `EvaluateAssertions`（内置强制 Rule #0 + 64 位整数/`ENUM`/`EXISTS` 等精确评估）；<br>2. `evaluateReplayItemForProduct` 按 `VerificationMode` 分流并写入 `assertion_results`；对 `MUTATED` 命中 `SCOPED_SEQ_HIT`/`GLOBAL_FALLBACK_HIT` 写入 `mock_match_warnings`；当 `strict_mock_match=true` 时执行旧版 Agent 服务端 Fail-Closed 强降级为 `MOCK_MISS`；<br>3. `RediffTask` 对 `ASSERTION_ONLY` 跳过 `DiffLayer1Header` 并重算断言。 | `TestAssertionEngine_Rule0AndOperatorMatrix` 与 `TestRediffTask_AssertionOnlyAndWarnings` 全绿 |
| **Phase 2 / 68.2**<br>下游应答重封包与 Mock 合成 | `pkg/crosrpc/rebuilder.go`<br>`pkg/crosrpc/rebuilder_test.go`<br>`handlers/mutation_workbench_handler.go`<br>`internal/server/diff/mutate_debug.go` | 1. 实现 `RebuildRspFrame`（多分片收敛、V1~V3 32 位 / V4 64 位状态码写入、`MsgTypeRsp`、`RspMsgNo=0`、长度重算）与 `SynthesizeMockPair` 帧构造（`ReqHead V1` + `RspHead V4`）；<br>2. `preview` / `mutate-debug` / `mutate` / `mutation` 完整支持 `scoped_mock_overrides` 编辑/新增合成/删除，记录 `MOCK_RSP` 补丁并纳入 `req_fingerprint`。 | `TestRebuildRspFrame_V1ToV4_MultiSeg_AndSynthesize` 全绿 |
| **Phase 2 / 68.3**<br>双端 `strict_mock_match` 与去 `EgressMocks` 混池 | `pkg/agentproto/protocol.go`<br>`pkg/replay/matcher.go`<br>`pkg/replay/executor.go`<br>`internal/agent/server/http_server.go`<br>`internal/server/diff/scheduler.go`<br>`pkg/replay/matcher_test.go`<br>`internal/server/diff/scheduler_test.go` | 1. `ReplayIngressItem` 新增 `StrictMockMatch`；`ScopedMockMatcher` 新增 `strictRecords` 与 `SetRecordStrictMatch`，启用时禁用 `seqQueue` 且跳过 `globalFallback`；<br>2. `ExecuteWithMatcher` 与 Agent `handleExecuteReplay` 注入 `strictRecords`；<br>3. `buildSuiteExecReq` 在 `len(scopedEgressMocks) > 0` 时禁止填充 `EgressMocks` 消除跨用例混池污染，并透传 `StrictMockMatch`。 | `TestScopedMockMatcher_StrictMatch`、`TestBuildSuiteExecReq_NoGlobalPollute` 与 `TestAgentDependencies` 全绿 |
| **Phase 2 / 68.4**<br>下游 Mock Tab、断言构建器与报告升级 | `frontend/src/components/CaseMutationWorkbench/ScopedMockEditorTab.tsx`<br>`frontend/src/components/CaseMutationWorkbench/AssertionRuleBuilder.tsx`<br>`frontend/src/components/CaseMutationWorkbench/CaseMutationWorkbenchDrawer.tsx`<br>`frontend/src/pages/ReplayWorkbenchPage/ReplayReportDrawer/ReplayReportDrawer.tsx`<br>`frontend/src/__tests__/MutationPhase2M68.test.tsx` | 1. 左栏 Tab 2「下游 Mock 覆写」支持展开修改响应与「+ 新增离线 Mock」按方法名拉取 Schema 合成规则，提供 `strict_mock_match` 开关；<br>2. 右栏 `AssertionRuleBuilder` 展示不可移除 Rule #0 与类型过滤操作符；三色 Mock 状态提示中红标 `MOCK_MISS` 提供「一键合成离线 Mock」与常规录制引导；<br>3. `ReplayReportDrawer` 展示 `assertion_results` 与置顶 `mock_match_warnings` 告警条。 | `MutationPhase2M68.test.tsx`、`make lint` 全绿 |

---

## 2. 自动化验收命令基线

```bash
make lint
TEST_DB_DSN="host=127.0.0.1 port=5432 user=postgres password=<PWD> dbname=postgres sslmode=disable" make test
make test-db-gc
make build && make clean-bin
```

---

## 3. 准出验收标准 (Exit Gate / AC)

1. `ASSERTION_ONLY` 用例不存 `RawRspPacket` 可稳定回归；损坏应答载荷必被 Rule #0 拦截为 `FAILED`；`RediffTask` 可重算断言。
2. 修改下游 Mock 状态码可离线覆盖本服务降级分支；红标 `MOCK_MISS` 可在 Tab 2 一键合成离线 Mock 后跑通，全程零真实下游外泄。
3. `SCOPED_SEQ_HIT` 必产生 `mock_match_warnings`；开启 `strict_mock_match` 后双端（含旧版 Agent 服务端兜底）均严格转报 `MOCK_MISS`；`cmd/agent/deps_test.go` 九包防腐全部通过。
