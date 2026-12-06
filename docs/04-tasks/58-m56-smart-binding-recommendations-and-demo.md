# M56 作战卡：三通道智能推荐绑定引擎 & Demo/沙箱/压测工具升级

- **里程碑编号**：`M56`
- **对应 ADR**：[`ADR-36` v1.2.0（逻辑架构归口 code-bench、全产品域隔离、现网发现驱动物理架构与 N:M 物理绑定架构决策）](../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md)
- **关联特性**：`F-02`、`F-04`、`F-36`~`F-39`
- **状态**：`✅ 已交付`
- **前置依赖**：`M55`（`✅ 已交付`）

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-36` v1.2.0](../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) §5.2 与 §9，落地三通道智能推荐绑定引擎（`ARTIFACT_MATCH` / `SO_MAP_MATCH` / `PROTO_INFERRED`）与 Agent `/proc/<pid>/maps` 业务 `.so` 轻量采样、推荐确认/忽略 API 及 `only_mine` 收件箱分发，并同步完成 `demo/pkg/protosandbox`（`SANDBOX_DEMO` 独立产品）、Demo 集成测试与 `scripts/seed-large-topology` 压测播种工具改造。

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 4 / 56.1**<br>Agent `.so` 轻量采样（通道 2） | `pkg/agentproto/csg.go`<br>`internal/agent/csg/discoverer{,_test}.go`<br>`models/agent.go`<br>`internal/server/discovery/enroll.go`<br>`cmd/agent/deps_test.go` | 1. `agentproto` 上报结构新增 `LoadedLibs []string`；<br>2. `discoverer.go` 纯标准库读取 `/proc/<pid>/maps` 提取非系统路径 `.so` basename 去重列表（过滤 `/lib`、`/usr/lib`、C/C++ 标准库等白名单，零 eBPF 零敏感数据）；<br>3. `Process` 新增 `ObservedLoadedLibs`（JSONB）落库保存；严守 `cmd/agent` 九包防腐红线 | `go test -race ./pkg/agentproto/... ./internal/agent/... ./cmd/agent/...` 全绿 |
| **Phase 4 / 56.2**<br>三通道智能推荐绑定引擎与收件箱 API | `internal/server/topology/binding_recommendation{,_test}.go`（新增）<br>`internal/server/topology/inbox.go`<br>`handlers/arch_binding_handler.go`<br>`handlers/routes.go` | 1. 通道 1（`artifacts` vs `ObservedExePath` / `ArchProcess.Code`）、通道 2（`ObservedLoadedLibs` vs `artifacts`）、通道 3（服务 ➔ ADR-34 四级撮合 ➔ `ProtoFile` ➔ `(repo_id, subdirectory)` 最长前缀）；<br>2. **只推荐不静默落库**；支持 `only_mine=true` 按 `owner_id` 祖先链与 `related_developers` 过滤；<br>3. 新增 `GET /api/arch/binding-recommendations`、`POST .../confirm`、`POST .../ignore`（持久化于 `product.<id>.ignored_binding_recs`）；扩展 `GET /api/arch/inbox` 支持 `only_mine`、推荐汇总与 `DETACHED` 重绑项 | 三通道置信度分级、零静默落库、`only_mine` 与批量确认/忽略测试全绿 |
| **Phase 4 / 56.3**<br>Demo 靶场、Proto 沙箱与压测工具改造 | `demo/pkg/protosandbox/{seed,sandbox_test}.go`<br>`demo/cmd/proto-sandbox/main.go`<br>`demo/{csg_integration,replay_readiness_e2e,integration}_test.go`<br>`e2e_scenarios_test.go`<br>`scripts/seed-large-topology/main.go` | 1. `SeedSandboxDB` 创建独立 `SANDBOX_DEMO` 产品四级树（含直挂 `subsystem` 模块、公共 N:M 模块、`CONTRACT_LIB` 样本、对齐 `sut-order:SCH` 等 `artifacts` 与 `repositories.subsystem_id`），默认物理侧留白并支持 `--seed-bindings`；`CleanSandboxDB` 按产品精准清理；<br>2. 适配全量 Demo E2E 测试夹具；<br>3. `seed-large-topology` 切换为 `PERF_BENCH_PRODUCT` + 2500+ 四级节点 + N:M `HYBRID_PROCESS` 压测造数 | `TEST_DB_DSN=... go test -race ./demo/... ./...` & `make lint` 全绿 |

---

## 2. 自动化验收命令基线

```bash
make build
make lint
TEST_DB_DSN="host=127.0.0.1 port=5432 user=postgres password=<PWD> dbname=postgres sslmode=disable" make test
make clean
```

---

## 3. 阶段验收结论记录

- **M56 全栈交付**：`✅ 已交付`（`make build && make lint && TEST_DB_DSN=... make test && make clean` 全量门禁通过）
