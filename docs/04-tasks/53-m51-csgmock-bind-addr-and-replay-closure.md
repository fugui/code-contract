# M51 作战卡：`MockCSGServer` 端口分配 (`GET_BIND_ADDR` / `FREE_BIND_ADDR`) 与 `MOCK_SERVER` 服务发布回放闭环

- **里程碑编号**：`M51`
- **对应 ADR**：[`ADR-21` v2.3.0（基于 `@csg-ver` 与现网实测的 CSG 服务发现与仿真架构）](../05-adr/21-csg-aware-agent-service-discovery-and-replay-mock-adr.md)
- **对应特性**：`F-34`（CSG 控制面沙箱仿真与三模重放闭环）
- **状态**：`✅ 已交付`
- **前置依赖**：`M50`（`✅ 已交付`）、`M28`（`✅ 已交付`）

---

## 1. 作战目标与 TDD 任务矩阵

补齐 `pkg/csgmock.MockCSGServer` 对 CSG dlink `GET_BIND_ADDR (7 -> 1007)` 与 `FREE_BIND_ADDR (8 -> 1008)` 的支持（含 40B Format L 默认 / 8B Format S 现网部署代次可选格式、优先录制端口 + `[10000, 29999]` 全局顺序游标分配、断连即时回收），并打通 `MOCK_SERVER` 模式下 SUT 动态申请端口、监听并 `PUB` 服务后驱动 `ReplayExecutor` 动态入站寻址的完整回放闭环。

| 子任务 | 修改目标文件 | 核心设计要点与 Red 单测 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **51.1 dlink 绑定地址编解码纯函数** | `pkg/csgdlink/protocol.go`<br>`pkg/csgdlink/protocol_test.go` | 新增 `GetBindAddrReqLen=8`、`GetBindAddrAckLen=40`、`BindAckLenShort=8`、`FreeBindAddrReqLen=8`、`FreeBindAddrAckLen=8`、`BindProtocolTCP=1`、`BindProtocolMesh=4`、`SockFamilyAFNET=0`；实现 `EncodeGetBindAddrAck`（修正 `uiIpv4@24..27` 与 3B 对齐位 `21..23`）、`EncodeGetBindAddrAckShort`、`DecodeFreeBindAddrReq`（仅用 Go 标准库） | `go test -race ./pkg/csgdlink/...` + `deps_test.go` `CSGDlink_PureStdlib` 全绿 |
| **51.2 `MockCSGServer` 端口池与 7/8 处理器** | `pkg/csgmock/mockserver.go`<br>`pkg/csgmock/mockserver_test.go` | 新增独立 `bindLock`（禁与 `regLock` 嵌套）、`SetBindAddrRange`/`SetBindAddrIP`/`SetBindProtocol`/`SetBindAckFormat`/`SetPreferredBindPort`/`SetPubObservedHook`/`AllocatedBindPorts`；实现 `handleGetBindAddr`/`handleFreeBindAddr`、优先端口+顺序游标回绕、`FREE` 不回退且池空复位、释放未分配端口亦返 `0`、断连即时回收、`Snapshot().Ports` 聚合 | §4.1 8 项单测 + 优先端口单测 + `deps_test.go` `CSGMock_NoEBPF` 全绿 |
| **51.3 `MOCK_SERVER` 动态 PUB 回放闭环** | `pkg/agentproto/protocol.go`<br>`pkg/agentproto/csg.go`<br>`internal/agent/csg/sim_controller.go`<br>`internal/agent/csg/sim_controller_test.go`<br>`internal/agent/server/{csg_routes,http_server}.go`<br>`pkg/replay/executor.go` | 全链路透传 `BindAddrBegin/End/IP/AckFormat`；`SimController` 捕获 SUT `PUB` 更新 `publishedTargetAddr` 并暴露 `ResolveTargetDialAddr`；`ReplayExecutor` 新增 `SetTargetDialResolver` 动态拨号与短轮询衔接（非 `MOCK_SERVER` 零影响） | `sim_controller_test`、`replay/...`、`agent/server/...` `-race` 全绿 |
| **51.4 `demo/cmd/csgserver` 参数与 E2E 闭环** | `demo/cmd/csgserver/main.go`<br>`demo/csg_integration_test.go` | 新增 `-bind-begin`、`-bind-end`、`-bind-ip`、`-bind-ack-format` 参数；新增 `TestDemoCSG_MockServer_GetBindAddrPubAndReplayClosure` 覆盖 Format L/S 完整 `REGISTER -> CLIENT_ID -> GET_BIND_ADDR -> Listen -> PUB -> Replay -> UNPUB -> FREE_BIND_ADDR` 闭环 | `demo/...` `-race`、`make test`、`make lint`、`make build && make clean` 全绿 |

---

## 2. 自动化验收标准

```bash
go test -v -race ./pkg/csgdlink/... ./pkg/csgmock/... ./internal/agent/csg/... ./internal/agent/server/... ./pkg/replay/... ./cmd/agent/... ./demo/...
make test
make lint
make build && make clean
```

---

## 3. 验收结论记录（交付前填写）

- `go test -race -count=1 ./pkg/csgdlink/... ./pkg/csgmock/... ./internal/agent/csg/... ./internal/agent/server/... ./pkg/replay/... ./cmd/agent/... ./demo/...`：全部通过（含 `deps_test.go` 物理防腐红线、`MockCSGServer` §4.1 全量测试与优先端口测试、`SimController` 动态 `PUB` 寻址测试及 `TestDemoCSG_MockServer_GetBindAddrPubAndReplayClosure` `format=long`/`format=short` 端到端闭环）。
- `go build ./demo/cmd/csgserver`：编译通过。
- `make test`、`make lint`、`make build && make clean`：全量通过（Go `fmt` + `vet` + 单测，前端 `50` 个测试文件 `241` 个用例 + `tsc` + `eslint` + `OverlayGuard`，`code-contract-server` 与 `code-contract-agent` 双二进制构建与清理通过）。
- ADR-33 术语检查：本次新增/修改文件零 `traffic` 及 L1+「流量」引入。
