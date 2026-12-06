# M54 作战卡：逻辑架构归口 code-bench、软引用防断链与 `reset-db` 重构

- **里程碑编号**：`M54`
- **对应 ADR**：[`ADR-36` v1.2.0（逻辑架构归口 code-bench、全产品域隔离、现网发现驱动物理架构与 N:M 物理绑定架构决策）](../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md)
- **关联特性**：`F-01`~`F-05`、`F-15.2`、`F-16`
- **状态**：`✅ 已交付`
- **前置依赖**：`M53`（`✅ 已交付`）

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-36` v1.2.0](../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) §3.1~§3.3、§6.1、§6.3~§6.4 与 §8，彻底废除 `contract_subsystems`、`contract_functional_groups`、`contract_modules`、`contract_mig_backups` 4 张历史表及旧迁移债务，落地 `contract_arch_profiles` 与 `contract_module_process_bindings` 底座，实现 `GET /api/arch/elements/tree`（兼容直挂无 `group`）、`PUT /api/arch/profiles/:elementId`、软引用防断链巡检 `ArchElementSyncReconciler`、祖先链 `owner_id` 协同鉴权、`callgraph/hydrate` 快照回退，以及 `cmd/resetdb` 洁净重建契约。

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 2 / 54.1**<br>新增扩展表与彻底移除 4 张废弃表 | `models/arch_profile.go`（新增）<br>`models/{arch,agent,discovery,git_repo,db}.go`<br>`models/architecture_guard_test.go`<br>删除 `internal/server/discovery/migration{,_test}.go` | 1. 新增 `ArchProfile`（`contract_arch_profiles`）与 `ModuleProcessBinding`（`contract_module_process_bindings`）；<br>2. 彻底删除 `Subsystem` / `FunctionalGroup` / `Module` / `MigBackup`、`MigrateCSGPlaceholderModulesHandler`、`POST /api/admin/migrations/csg-placeholder-modules` 及 `PreMigrateADR26R4Orphans` 对 `MigBackup` 依赖；<br>3. `ServiceContract` / `ModuleService` / `ModuleDependency` / `DependencyDecision` 演进为 `*_element_id` 软引用（无跨库物理 FK）；<br>4. `models/db.go` `setupWithDB` 幂等 `DROP TABLE IF EXISTS` 废止四表；`OwnModels` + `RpcRecord` 严格保持 **44 张**自有表 | `TEST_DB_DSN=... go test -race ./models/...` 全绿 + `make lint-arch` 通过 |
| **Phase 2 / 54.2**<br>只读四级树、软引用防断链与祖先链 RBAC | `internal/server/topology/{arch_reconciler,element_rbac}.go`（新增）<br>`internal/server/topology/{tree,layer_guard,static_topology,graph_topology,claim,inbox,attribution,consistency,catalog,dep_synthesis,service_contract,contract_resolver,module_delete}.go`<br>`internal/server/callgraph/hydrate.go`<br>`internal/server/{dashboard,noise,recorder,discovery,gitclient}/*`<br>`handlers/{arch_handler,routes}.go`<br>`handlers/architecture_guard_test.go` | 1. 下线旧逻辑架构 CRUD 接口并断言返回 `404`；<br>2. 实现 `GET /api/arch/elements/tree`（支持 `module` 直挂 `subsystem`、叠加 Profile/绑定数/服务数及 `DETACHED` 列表）与 `PUT /api/arch/profiles/:elementId`；<br>3. 实现 `ArchElementSyncReconciler` 周期巡检与请求时惰性核验（`ACTIVE ↔ DETACHED` 自愈、通知推送）；<br>4. 实现沿 `architecture_elements.parent_id` 祖先链实时取 `owner_id`（含 `related_developers`）鉴权；<br>5. `callgraph/hydrate` 查 `PlatformArchElement` 并支持 `cached_name + " (已移除)"` 回退；全仓业务包切换至 `PlatformArchElement` + `ArchProfile` | `TEST_DB_DSN=... go test -race ./internal/server/... ./handlers/...` 全绿 |
| **Phase 2 / 54.3**<br>`cmd/resetdb` 洁净重建重构与守卫升级 | `cmd/resetdb/main.go`<br>`cmd/resetdb/main_test.go`<br>`models/architecture_guard_test.go`<br>`handlers/architecture_guard_test.go` | 1. `resetLocalData` 保留 5 张平台共享表（`users` / `departments` / `repositories` / `architecture_elements` / `sys_audit_logs`）；<br>2. 幂等 `DROP TABLE IF EXISTS` 废止四表并递归清理 `data/protos/`（保留 `data/codes/`）；<br>3. 更新冷启动引导文案；<br>4. 升级架构守卫检查 44 表清单与废弃路由下线 | `TEST_DB_DSN=... go test -race ./cmd/resetdb/...` 全绿 + 全量 `make test && make lint` 通过 |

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

- **M54 全栈交付**：`✅ 已验收`
