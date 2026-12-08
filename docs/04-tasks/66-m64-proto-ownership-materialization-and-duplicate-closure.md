# M64 作战卡：设计期 Proto 归属物化、子系统回退与重复供给闭环

- **里程碑编号**：`M64`（`ADR-38` P0）
- **对应 ADR**：[`ADR-38` v0.2.1（基于 `(repo_id, subdirectory)` 连接键物化的 Proto 归属自动推导与架构拓扑自动生成架构决策）](../05-adr/38-proto-ownership-materialization-and-automated-topology-adr.md)
- **关联特性**：`F-01`、`F-02`、`F-18`、`F-26`、`F-60`
- **状态**：`✅ 已交付`
- **前置依赖**：`M1 ~ M63` 已全部交付；本阶段严格**零新增物理表**（维持 `OwnModels` 47 张 + 1 张分区表 = `48` 张 `contract_*` 自有表，严禁向 `architecture_elements` 建物理外键）。

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-38`](../05-adr/38-proto-ownership-materialization-and-automated-topology-adr.md) §2 (`D1 ~ D3`, `D7`, `D9`) 与 §7 `P0` 规划，打通 `ProtoFile` 设计期归属 9 态持久化、子系统只读托底、未豁免跨仓重复供给侦测与双出口运营闭环，以及全链路消费面切换：

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 0 / 64.1**<br>`ProtoFile` 8 列模型约束与治理配置扩展 | `models/git_repo.go`<br>`models/db.go`<br>`models/models_test.go`<br>`internal/server/gitclient/governance_config.go`<br>`internal/server/gitclient/governance_normalizer_test.go` | 1. `models.ProtoFile` 扩展 8 列：`owner_element_id`、`owner_subsystem_element_id`、`owner_match_status`（默认 `'PENDING'`）、`owner_gap_reason`、`owner_matched_subdir`、`owner_candidates_json`、`owner_manual_override`、`owner_resolved_at`；<br>2. `models/db.go` 幂等创建 `chk_contract_pfile_owner_status`（9 态枚举 CHECK）、`chk_contract_pfile_owner_gap_reason`（`'' \| 'NO_REPO_MODULE' \| 'NO_SUBDIR'`）及 `idx_contract_pfile_owner`、`idx_contract_pfile_sub_owner`、`idx_contract_pfile_owner_status`；维持 `OwnModels == 47`；<br>3. `GlobalGovernanceSection` 新增 `OwnershipAttributionConfig`（`exempt_globs` 默认 `["**/extpg/**","**/intpg/**","**/include/**","**/third_party/**"]`、`allow_repo_root_fallback: true`、`auto_claim_on_enroll: true`、`auto_bind_process_high_conf: true`、`auto_synthesize_single_module_dep: false`），并校验 `exempt_globs` 路径安全性（禁绝对路径/`..`/反斜杠）。 | `TestProtoFileOwnershipSchemaAndConstraints_ADR38`、`TestArchitectureGuard_TablePrefixAndModelContracts` 与 `TestGovernanceConfig_OwnershipAttributionValidation` 全绿 |
| **Phase 0 / 64.2**<br>`ReconcileProtoFileOwnership` 与三触发幂等引擎 | `internal/server/topology/proto_ownership.go`<br>`internal/server/topology/proto_ownership_test.go`<br>`internal/server/gitclient/pool_reconciler.go`<br>`internal/server/gitclient/workspace_publisher.go`<br>`internal/server/topology/arch_reconciler.go` | 1. 实现四步确定性归属物化算法：Step 1 路径归一化 + `exempt_globs` / `IsHarvestedBase` / `BASE_LIB` → `EXEMPT_SHARED_BASE`（先于副本判定）；Step 2 `IsExternalCopy` → `EXTERNAL_COPY`（保留 `GitRepo.SubsystemElementID`）；Step 3 仓内段边界最长前缀匹配（含空 `subdirectory` 仅单模块仓允许兜底，防 Monorepo 全仓吞噬；平票落 `AMBIGUOUS` 并记录 `owner_candidates_json`；允许 `CONTRACT_LIB` 归属）；Step 4 未命中模块但 `GitRepo.SubsystemElementID > 0` → `MATCHED_SUBSYSTEM_FALLBACK`（`owner_element_id = NULL` 且保留正交 `owner_gap_reason`），否则落 `UNMATCHED_NO_REPO_MODULE` / `UNMATCHED_NO_SUBDIR`；<br>2. 严格保护 `owner_manual_override = true` 行永不被自动重算覆写；<br>3. 接入三处触发：① Stage C+ `RunPoolReconcile` / Stage ④ `PublishWorkspaceBundles` 末尾；② `ArchElementSyncReconciler` 检出 `architecture_elements.(repo_id, subdirectory)` 或 `GitRepo.SubsystemElementID` 变更时增量重算；③ 手动调用入口。 | `TestReconcileProtoFileOwnership_NineStates_AntiSwallow_ManualLock_AndIdempotency` 与三触发集成用例全绿 |
| **Phase 0 / 64.3**<br>归属/缺口/重复供给 6 个控制面 API 与 RBAC | `handlers/proto_ownership_handler.go`<br>`handlers/routes.go`<br>`handlers/architecture_guard_test.go`<br>`handlers/proto_ownership_handler_test.go`<br>`internal/server/remediation/duplicate_supply.go` | 1. 注册并实现 6 个新路由：<br>- `POST /api/proto-ownership/reconcile`（`prodAdmin`，`P2` 审计）；<br>- `GET /api/proto-ownership/gaps`（`prod`，支持 `?subsystem_id=`、`?gap_reason=`、`?format=json\|csv`，CSV 带安全下载头）；<br>- `PUT /api/proto-files/:id/ownership`（`ElementOwnerOrAdmin` + `ProductCtx`，校验同产品 `type='module'` 节点或 `reset_auto=true`，置 `owner_manual_override=true` 并写 `P1` 审计）；<br>- `GET /api/proto-ownership/duplicate-supplies`（`prod`，基于 R3 冲突与活跃文件聚合未豁免 `distinct(git_repo_id) > 1` 项，含 `content_identical`、`symbol_diff`、`has_manual_owner`）；<br>- `POST /api/proto-ownership/duplicate-supplies/exempt`（`prodAdmin`，校验安全路径模式后幂等追加 `exempt_globs` 并自动触发 `ReconcileProtoFileOwnership`，写 `P1` 审计）；<br>- `POST /api/proto-ownership/duplicate-supplies/remediate`（`prodAdmin`，校验并批量生成或关联 ADR-35 `RemediationPlan`，写 `P1` 审计）；<br>2. 严格覆盖 `401`、`403`（非管理员/非负责人的越权拦截）、`400`/`404`（跨产品与不存在）及 `commonAudit` 审计检验。 | `TestProtoOwnershipAPI_RBAC_GapsCSV_ManualOverride_AndDuplicateSupplyDualExit` 与 `TestArchitectureGuard_RBACAndRouteHygiene` 全绿 |
| **Phase 0 / 64.4**<br>全链路消费面切换（`catalog`/`protodoc`/`breaking`/`dashboard`/`binding_recommendation`） | `internal/server/topology/catalog.go`<br>`internal/server/topology/binding_recommendation.go`<br>`internal/server/protodoc/extractor_service.go`<br>`internal/server/decoder/breaking.go`<br>`internal/server/dashboard/overview.go` | 1. `catalog.go`：`ListCatalogServices` / `ListClaimableProtoServices` 批量映射 `ProtoFile` 设计期模块/子系统归属与 `owner_match_status`/`owner_gap_reason`；<br>2. `protodoc/extractor_service.go`：`resolveSubsystemMap` 升级为「运行期已认领 → `ProtoFile.owner_element_id` → `ProtoFile.owner_subsystem_element_id`」三级只读回退；<br>3. `breaking.go`：`FindAffectedDependentsForProduct` 对未上线/未认领 `.proto` 补充定位 `owner_element_id` / `owner_subsystem_element_id` 及对应负责人；<br>4. `dashboard/overview.go`：扩展 `design_module_owned_services`、`design_subsystem_covered_services` 与 `design_coverage_ratio`（严守原 `40+30+30` 健康分零破坏）；<br>5. `binding_recommendation.go`：删除通道 3 `PROTO_INFERRED` 现场 4 表扫表重算代码，直读 `ProtoFile.owner_element_id`（严禁消费 `MATCHED_SUBSYSTEM_FALLBACK` 与 `is_external_copy = true`）。 | `catalog_test.go`、`protodoc_test.go`、`breaking_attribution_test.go`、`overview_test.go`、`binding_recommendation_test.go` 全部补齐 `ADR-38` 断言并全绿 |
| **Phase 0 / 64.5**<br>前端目录/文档/收件箱缺口与重复供给处置 UI | `frontend/src/api/proto_ownership.ts`<br>`frontend/src/types/proto_ownership.ts`<br>`frontend/src/pages/ProtoSchemaWorkbenchPage/`<br>`frontend/src/pages/ArchitectureWorkbenchPage/`<br>`frontend/src/__tests__/ProtoOwnershipM64.test.tsx` | 1. `/proto-catalog` 与 `/proto-docs`：展示设计期模块归属或 `子系统托底 · 待补模块` 轻量化徽标与 `owner_gap_reason` 说明；<br>2. `/architecture` 收件箱：新增 `AMBIGUOUS` 文件人工裁决面板（调用 `PUT /api/proto-files/:id/ownership`）、按「子系统 → 仓库」聚合缺口看板与一键导出 CSV 附件、`重复供给` 侦测列表与双出口操作（「确认为基座 → 加入豁免」/「确认为拷贝 → 转入源码整改」）；<br>3. 严守 `--color-*` 语义 Token、`@code/common` `<Drawer>`/`<Modal>`、`useModuleNavigate` 与零 `any` 红线。 | `ProtoOwnershipM64.test.tsx`、`tsc --noEmit`、`eslint`、`overlay-guard`、`route-guard` 全绿 |
| **Phase 0 / 64.6**<br>附录 A 实证基线 `SQL-1 ~ SQL-5` 自动化验证 | `internal/server/topology/proto_ownership_sql_baseline_test.go` | 在物理隔离测试库中构造覆盖 9 态、`0.34%` 歧义、无模块子系统回退仓、跨仓双供给、`274` 设计期服务映射场景的夹具，程序化重放 [`ADR-38` 附录 A](../05-adr/38-proto-ownership-materialization-and-automated-topology-adr.md#9-附录-a实证验收基线与可重放-sql-口径-sql-1--sql-5) `SQL-1 ~ SQL-5`，断言 `PENDING == 0`、`MATCHED_SUBSYSTEM_FALLBACK` `owner_element_id IS NULL`、`SQL-5` 连续 2 次重算 `diff_rows == 0` 且 `owner_manual_override` 零覆写。 | `TestProtoOwnership_AppendixASQL1To5_Baseline_ADR38` 全绿 |

---

## 2. 自动化验收命令基线

```bash
make build
make lint
TEST_DB_DSN="host=127.0.0.1 port=5432 user=postgres password=<PWD> dbname=postgres sslmode=disable" make test
make clean-bin
```

---

## 3. 准出验收标准 (Exit Gate / AC)

1. `OwnModels` 维持 47 张（总表数 48 张，零新增物理表，零向 `architecture_elements` 建物理外键），`make lint` 与 `make lint-arch` 零警告通过。
2. `ReconcileProtoFileOwnership` 严格遵循不变量 `O-1`、`O-2`、`O-4`、`O-5`：外部副本绝缘、Monorepo 根路径防吞噬、子系统回退 `owner_element_id IS NULL` 且保留正交 `owner_gap_reason`、`owner_manual_override = true` 永不覆写、`SQL-5` 连续重算 Diff == `0`。
3. Stage C+ 重复供给侦测准确分离 `EXEMPT_SHARED_BASE` 与 `EXTERNAL_COPY`，未豁免双仓重复供给可通过 `/api/proto-ownership/duplicate-supplies/{exempt,remediate}` 完成双出口闭环。
4. `catalog`、`protodoc`、`breaking`、`dashboard` 与 `binding_recommendation` 通道 3 全部切换为消费已物化归属列，`274` 服务归属与 68 仓子系统托底可观测且与运行期认领隔离边界清晰。

---

## 4. 交付与验证记录

- **物理表合规**：`models.OwnModels()` 严格维持 47 张 + 1 张分区表（`contract_rpc_records`）= `48` 张 `contract_*` 自有表；`ProtoFile` 扩展 8 列与 `chk_contract_pfile_owner_status` / `chk_contract_pfile_owner_gap_reason` 约束及索引已幂等生效，零跨库物理外键。
- **全量验证**：
  - `make lint`（`tsc --noEmit`、`eslint`、OverlayGuard、`make lint-arch`、TerminologyGuard、ModuleRouteGuard）：零错误通过；
  - `TEST_DB_DSN="host=127.0.0.1 port=5432 user=postgres password=CodeShield618! dbname=postgres sslmode=disable" make test`：Go 全部包（物理隔离 PostgreSQL 库，含 `TestProtoOwnership_AppendixASQL1To5_Baseline_ADR38`、`TestProtoOwnershipAPI_RBAC_GapsCSV_ManualOverride_AndDuplicateSupplyDualExit` 等）与前端 Vitest 全部 59 文件 / 319 用例（含 `ProtoOwnershipM64.test.tsx`）100% 通过；
  - `make build && make clean-bin`：前后端完整编译并构建 `code-contract-server` 与 `code-contract-agent` 成功。
