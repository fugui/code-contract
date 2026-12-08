# M65 作战卡：Tier 1c 供给消歧、服务自动认领与进程高置信自动绑定

- **里程碑编号**：`M65`（`ADR-38` P1）
- **对应 ADR**：[`ADR-38` v0.2.1](../05-adr/38-proto-ownership-materialization-and-automated-topology-adr.md) & [`ADR-34` v1.1.0](../05-adr/34-runtime-service-instance-naming-convention-adr.md) & [`ADR-36` D5 修订](../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md)
- **关联特性**：`F-02`、`F-33`、`F-60`
- **状态**：`✅ 已交付`
- **前置依赖**：`M64`（P0）全部验收通过；本阶段严格**零新增物理表**（维持 `48` 张 `contract_*` 自有表），仅对 `contract_module_services` 幂等扩展 2 个布尔溯源列。

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-38`](../05-adr/38-proto-ownership-materialization-and-automated-topology-adr.md) §2 (`D4`, `D5`, `D8`)、§5.2 (`MatchWithHint`) 与 §7 `P1` 规划，打通“多包同名短名供给消歧 → `Enroll` 同步高置信自动认领 → 三通道高置信进程自动绑定收敛 → 人工纠偏锁定”闭环：

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 1 / 65.1**<br>`ModuleService` 自动认领与锁定列扩展 | `models/arch.go`<br>`models/db.go`<br>`models/models_test.go` | 1. `models.ModuleService` 新增 `auto_claimed BOOLEAN NOT NULL DEFAULT false` 与 `claim_locked BOOLEAN NOT NULL DEFAULT false`；<br>2. 确保 `GORM AutoMigrate` 幂等加列，零破坏现有 `uk_contract_mod_svc_name_excl`、`uk_contract_mod_svc_contract_impl` 与 `chk_contract_mod_svc_unclaimed` 约束。 | `TestModuleServiceAutoClaimAndLockFields_ADR38` 全绿 |
| **Phase 1 / 65.2**<br>`ADR-34` Tier 1c `SupplyHint` 消歧算法 (`MatchWithHint`) | `internal/server/topology/proto_match.go`<br>`internal/server/topology/proto_match_adr38_test.go` | 1. 扩展 `ProtoMatchIndex` 内部索引每条权威 `ProtoService` 对应的 `ProtoFile` 元数据 `(owner_element_id, owner_match_status, platform_repo_id)`（新增构造函数 `BuildProtoMatchIndexWithOwnership`，保持原 `BuildProtoMatchIndex` 签名 100% 向后兼容）；<br>2. 定义 `ProtoMatchSupplyHint{ ConfidentModuleIDs []uint, ConfidentRepoIDs []uint }` 与 `ProtoMatchResult.DisambiguationSource`（`SUPPLY_HINT_MODULE` \| `SUPPLY_HINT_REPO` \| `""`）；<br>3. 实现 `MatchWithHint(serviceName, recOps, hint)`：Tier 1c 多包同名短名冲突（`len(matches) > 1`）时先做**模块级交集**（仅匹配 `owner_match_status == MATCHED_EXACT` 的 `owner_element_id`），`len == 1` 即升格 `EXACT`；若为 `0` 则做**仓级交集**（`platform_repo_id`），`len == 1` 即升格 `EXACT`；交集 `0` 或 `> 1` 时安全回落原有 `FINGERPRINT`（`>= 80%`）或 `ConflictCandidates`（严守不变量 `O-5`、`O-6`）。 | `TestProtoMatchWithHint_ModuleAndRepoIntersection_ZeroFalsePromotion` 全绿 |
| **Phase 1 / 65.3**<br>`Enroll` 构造 `SupplyHint`、同步自动认领与人工锁定保护 | `internal/server/discovery/enroll.go`<br>`internal/server/discovery/enroll_adr38_test.go`<br>`internal/server/topology/claim.go`<br>`internal/server/topology/claim_test.go` | 1. `Enroll` 为每个纳管进程收集高置信来源构造 `ProtoMatchSupplyHint`（已确认 `ModuleProcessBinding` > 通道 2 `SO_MAP_MATCH` > 通道 1 精确 `ARTIFACT_MATCH`，**严禁 4 字符模糊前缀，严禁消费 `MATCHED_SUBSYSTEM_FALLBACK`**）；<br>2. 调用 `MatchWithHint` 撮合：当 `global.ownership_attribution.auto_claim_on_enroll == true`、命中 `EXACT`、对应权威 `ProtoFile.owner_match_status == MATCHED_EXACT`、目标模块 `ModuleKind == BUSINESS`、`!svc.ClaimLocked` 且满足 `I4'`（含无冲突自动补绑宿主进程）时，**同步自动认领**并置 `auto_claimed = true`、写审计日志；<br>3. 遇到 `MATCHED_SUBSYSTEM_FALLBACK`（`O-5`）、`CONTRACT_LIB`（`O-2`，保留提示转 `ServiceContract` 多实现）、`AMBIGUOUS` 或多宿主冲突（`O-3`）一律拦截，不自动认领；<br>4. 人工调用 `UnclaimArchService` 或手动改认领时同步置 `claim_locked = true`（`O-4`），免疫后续 `Enroll` 或对账任务重覆写。 | `TestEnroll_AutoClaimWithSupplyHint_ContractLibGuard_AndClaimLock` 与 `TestUnclaim_SetsClaimLocked_BlocksFutureAutoClaim` 全绿 |
| **Phase 1 / 65.4**<br>三通道高置信进程绑定自动收敛引擎与忽略锁 | `internal/server/topology/binding_recommendation.go`<br>`internal/server/topology/binding.go`<br>`internal/server/topology/binding_m55_test.go`<br>`internal/server/topology/binding_recommendation_test.go` | 1. 新增自动收敛入口 `AutoConvergeHighConfProcessBindings(ctx, db, productID)`（由 `Enroll` 末尾及 `ArchElementSyncReconciler` 周期调用，受 `global.ownership_attribution.auto_bind_process_high_conf` 控制）；<br>2. 仅当进程在通道 1（精确 `ARTIFACT_MATCH`）、通道 2（`SO_MAP_MATCH`）或通道 3（`PROTO_INFERRED`，仅 `MATCHED_EXACT`）存在**唯一 `HIGH` 置信归属**、无跨通道指向不同模块的冲突、目标模块为 `BUSINESS` 且未在 `product.<id>.ignored_binding_recs` 中时，幂等写入 `ModuleProcessBinding`；<br>3. 在 `DELETE /api/arch/bindings/:id`（`DeleteArchBinding`）时同步将该 `(arch_process_id, module_element_id)` 的推荐键自动记入 `product.<id>.ignored_binding_recs`（`O-4`），确保人工删绑永不被自动任务反复重新绑定。 | `TestAutoConvergeBindings_UniqueHighConf_ConflictFallback_AndDeleteIgnoreLock` 全绿 |
| **Phase 1 / 65.5**<br>前端自动认领/锁定标识与收件箱例外聚焦 UI | `frontend/src/types/arch.ts`<br>`frontend/src/types/catalog.ts`<br>`frontend/src/pages/ArchitectureWorkbenchPage/`<br>`frontend/src/pages/ProtoSchemaWorkbenchPage/`<br>`frontend/src/__tests__/AutoClaimAndBindingM65.test.tsx` | 1. 服务目录与模块详情页展示 `auto_claimed`（「自动认领」）与 `claim_locked`（「人工锁定」）徽标；<br>2. 收件箱仅高亮真正的例外项（`AMBIGUOUS`、`CONTRACT_LIB` 多实现引导、`MULTI_IMPL`、多宿主冲突、`MATCHED_SUBSYSTEM_FALLBACK` 只读提示），显示已自动收敛汇总条；<br>3. 取消认领确认框明示「取消认领后将锁定不再自动认领」。 | `AutoClaimAndBindingM65.test.tsx` 与 `make lint` 全绿 |
| **Phase 1 / 65.6**<br>M65 全链路 TDD 验收与 `SQL-4` 覆盖率回归 | `handlers/discovery_m65_adr38_test.go` | 端到端构造多包同名短名（含模块级与仓级交集消歧）、`BUSINESS` 自动认领、`CONTRACT_LIB` 拦截、`MATCHED_SUBSYSTEM_FALLBACK` 零误入、`Unclaim` 锁定及 `DELETE /bindings/:id` 忽略防重绑场景，验证 `SQL-4` 已补数模块下的运行期自动认领覆盖率 $>95\%$。 | `TestM65_Tier1cSupplyHint_AutoClaim_AndBindingConvergence_ADR38` 全绿 |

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

1. **Tier 1c 消歧精准无误**：多包同名短名且进程归属模块/仓唯一命中时 `MatchWithHint` 直接返回 `EXACT`（标记 `SUPPLY_HINT_MODULE` / `SUPPLY_HINT_REPO`）；交集为 0 或 $>1$ 时绝不升格 `EXACT`，安全回落 `FINGERPRINT` / `ConflictCandidates`。
2. **高置信自动认领与边界零失守**：CSG `Enroll` 命中 `MATCHED_EXACT + BUSINESS` 时同步自动认领并补绑宿主进程，`SQL-4` 已补数仓覆盖率 $>95\%$；`MATCHED_SUBSYSTEM_FALLBACK` 与 `CONTRACT_LIB` 零误入运行期 `PROVIDE`。
3. **人工纠偏永久生效**：`Unclaim` 置 `claim_locked = true`，删绑写入 `ignored_binding_recs`，连续重跑 `Enroll` 与自动绑定对账均不会覆写人工选择。

---

## 4. 交付与验证记录

- **物理表合规**：严格维持 `OwnModels() == 47` + 1 张分区表 = `48` 张 `contract_*` 自有表；`ModuleService` 扩展 `auto_claimed` / `claim_locked` 零破坏既有约束与索引。
- **全量验证**：
  - `go vet ./...`：零错误零警告；
  - `make lint`（`tsc --noEmit`、`eslint`、OverlayGuard、`make lint-arch`、TerminologyGuard、ModuleRouteGuard）：零错误，新增/修改文件零警告；
  - `TEST_DB_DSN="host=127.0.0.1 port=5432 user=postgres password=CodeShield618! dbname=postgres sslmode=disable" make test`：Go 全量隔离库测试（含 `TestModuleServiceAutoClaimAndLockFields_ADR38`、`TestProtoMatchWithHint_ModuleAndRepoIntersection_ZeroFalsePromotion`、`TestEnroll_AutoClaimWithSupplyHint_ContractLibGuard_AndClaimLock`、`TestAutoConvergeBindings_UniqueHighConf_ConflictFallback_AndDeleteIgnoreLock`、`TestM65_Tier1cSupplyHint_AutoClaim_AndBindingConvergence_ADR38` 等）与前端 Vitest 60 文件 / 322 用例（含 `AutoClaimAndBindingM65.test.tsx`）100% 通过；
  - `make build && make clean-bin`：前后端完整构建成功。
