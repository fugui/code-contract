# M55 作战卡：N:M 物理绑定 & Discovery v2 默认转正

- **里程碑编号**：`M55`
- **对应 ADR**：[`ADR-36` v1.2.0（逻辑架构归口 code-bench、全产品域隔离、现网发现驱动物理架构与 N:M 物理绑定架构决策）](../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md)
- **关联特性**：`F-02`、`F-02.1`、`F-04`、`F-05`、`F-11`、`F-36`~`F-39`
- **状态**：`✅ 已交付`
- **前置依赖**：`M54`（`✅ 已交付`）

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-36` v1.2.0](../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) §4 与 §5.1，废止 `A-03` 单进程限制，全面启用 `Module ↔ ArchProcess` N:M 物理绑定模型与全套绑定 API；升级 `ADR-16` 多实现进程交集校验、`I4'` 服务认领（支持 `auto_bind_process`）、多宿主/放置漂移判定、逻辑拓扑 `HYBRID_PROCESS` 边与物理拓扑按逻辑 `subsystem` 动态聚类、Stage 2 多模块归因；将 `discovery.v2_enabled` 默认置为 `true`、下线 v1 `import-blueprint` 并实现 `ArchProcess.GroupID` 可空化。

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 3 / 55.1**<br>N:M 绑定 API 与废止单值绑定接口 | `internal/server/topology/binding.go`（新增）<br>`handlers/arch_binding_handler.go`（新增）<br>`handlers/{arch_handler,routes}.go` | 1. 移除旧 `POST /api/arch/modules/:id/process-binding`；<br>2. 新增 `GET /api/arch/bindings`、`POST /api/arch/bindings`、`POST /api/arch/bindings/batch`、`DELETE /api/arch/bindings/:id`；<br>3. 强校验：`module` 与 `ArchProcess` 同属一个 `product_id`、节点 `ACTIVE`、`CONTRACT_LIB` 禁绑、祖先链 `owner_id` 或管理员权限 | `TEST_DB_DSN=... go test -race ./internal/server/topology/... ./handlers/...` 全绿 |
| **Phase 3 / 55.2**<br>N:M 核心不变量与拓扑/归因算法升级 | `internal/server/topology/{service_contract,claim,inbox,graph_topology,attribution}.go`<br>`internal/server/recorder/orchestrator.go` | 1. `ADR-16` `AssertContractImplProcessDisjoint` 校验多实现绑定进程集合交集（无自定义运行期短名时阻断）；<br>2. `I4'` `ClaimServices` 支持 `auto_bind_process`（`true` 同事务写 `CLAIM_AUTO`，`false` 返 `422 CLAIM_PLACEMENT_MISMATCH` + 差集）；<br>3. `MULTI_HOST` / `PLACEMENT_DRIFT` 适配子集判定 $P_{\text{act}}(S) \subseteq B(M)$ 与「归属单一多进程公共模块」裁决；<br>4. `BuildTopologyGraph` 逻辑视图输出 `HYBRID_PROCESS` + `shared_process_ids`，物理视图默认按所绑模块逻辑 `subsystem` 动态聚类（含「跨子系统共享进程」与「待绑定现网进程」容器）；<br>5. Stage 2 `ProcessSnapshotItem.ModuleIDs` 与主被调归因适配 N:M 绑定集 | 单公共模块绑 3 进程、认领 `auto_bind_process`、`HYBRID_PROCESS` 与物理聚类单测全绿 |
| **Phase 3 / 55.3**<br>Discovery v2 默认转正、`GroupID` 可空与 v1 退场 | `models/{arch,agent,discovery,db}.go`<br>`internal/server/discovery/enroll.go`<br>`internal/server/topology/catalog.go`<br>`handlers/{arch_process_handler,csg_sc17_e2e_test}.go`<br>`models/discovery_m30b_test.go` | 1. `ArchProcess.GroupID` 改为可空 `*uint64`（外键 `ON DELETE SET NULL`）；<br>2. `discovery.v2_enabled` 默认置为 `"true"`，`Enroll` 无需强迫预建 `ArchProcessGroup` / `PGRP_CSG_AUTO`；<br>3. 彻底移除 v1 `ImportCSGBlueprint` 与遗留兼容测试耦合，对齐 Discovery v2 闭环 | `TEST_DB_DSN=... make test` & `make lint` 全绿 |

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

- **M55 全栈交付**：`✅ 已交付`（`make build && make lint && TEST_DB_DSN=... make test && make clean` 全量门禁通过）
