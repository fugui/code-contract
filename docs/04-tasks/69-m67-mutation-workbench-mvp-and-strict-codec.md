# M67 作战卡：用例变异工坊 MVP、严格 Schema 编解码与试跑定基线

- **里程碑编号**：`M67`（`ADR-39` Phase 1）
- **对应 ADR**：[`ADR-39` v0.2.0（基于录制 RPC 请求的 Schema 约束变异、派生黄金用例与双栏交互工坊架构决策）](../05-adr/39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md)
- **关联特性**：`F-14`、`F-25`、`F-61`
- **状态**：`🚧 进行中`
- **前置依赖**：`M1 ~ M66` 已全部交付；本阶段严格**零新增物理表**（维持 `OwnModels` 47 张 + 1 张分区表 = `48` 张 `contract_*` 自有表）。

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-39`](../05-adr/39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md) §2 (`D1 ~ D3`, `D6`, `D7`) 与 §7 Phase 1 规划，构建 Copy-on-Write 种子派生模型、`pkg/crosrpc` 请求帧重封包、`decoder` 严格 `protojson` 编解码与字段树元数据扩展、异步 `mutate-debug` 与 `req_fingerprint` 防篡改闭环，以及双栏 `CaseMutationWorkbenchDrawer` MVP：

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 1 / 67.1**<br>模型增量列与幂等迁移 | `models/golden_suite.go`<br>`models/replay.go`<br>`models/db.go`<br>`models/models_test.go` | 1. `GoldenSuiteItem` 新增 7 列（`origin_type`、`item_status`、`parent_item_id`、`mutation_patch_json`、`verification_mode`、`assertion_rules_json`、`strict_mock_match`）并同步 `GoldenSuiteItemSummary` 与 `ToSummary()`；定义 `MutationPatch`、`AssertionRule`；<br>2. `ReplayItem` 新增 4 列（`req_fingerprint`、`verification_mode`、`assertion_results`、`mock_match_warnings`）；定义 `AssertionEvalResult`、`MockMatchWarning`；<br>3. `models/db.go` 新增 `ensureADR39CaseMutationConstraints`，幂等创建 3 项枚举 CHECK 约束及自关联外键 `ON DELETE SET NULL`；维持 `OwnModels == 47`。 | `TestADR39GoldenSuiteAndReplaySchemaConstraints` 与 `TestOwnModels_ExcludesSharedTables` 全绿 |
| **Phase 1 / 67.2**<br>CROS 请求帧无损重封包 | `pkg/crosrpc/rebuilder.go`<br>`pkg/crosrpc/rebuilder_test.go` | 1. 严守 `pkg/crosrpc` 零 `.pb` / 零 `protobuf` 红线（明确 `CommHead` 24B 无校验和字段）；<br>2. 实现 `RebuildReqFrame(seedRawReq, newPayload, newSNO, refreshSendTime)`：校验非截断与 `MsgTypeReq`、完整保留 V1~V5 `ReqHead` 与全部 8 字节对齐 `ExtendHeads`、重算 `CommHead.Length`、可选覆写 `SNO` 与 V05 `SendTimeStamp`，输出再经 `ParsePacket` + `ValidateCommHead` 自检。 | `TestRebuildReqFrame_V1V5_ExtendHeads_AndRejects` 全绿 |
| **Phase 1 / 67.3**<br>`decoder` 树元数据与严格编解码 | `internal/server/decoder/schema_tree.go`<br>`internal/server/decoder/mutation_codec.go`<br>`internal/server/decoder/mutation_codec_test.go` | 1. `ProtoFieldNodeDTO` 双命名扩展 `enumValues`、`oneofGroup`（排除 synthetic oneof）、`mapKeyKind`、`mapValueKind`、`mapValueEnumValues`、`protoSyntax`、`isExplicitOptional`；<br>2. 实现 `GetOperationSchemaTreeByMethodForProduct`（按 `ADR-34` 映射运行期服务名）、`DecodePayloadWithUnknownCheckForProduct`、`EncodeJSONToProtoPayloadForProduct`（`UseProtoNames: true` + `DiscardUnknown: false` + 精确 `[]FieldValidationError` 蛇形 `field_path`）、`ComputeMutationPatches` 与 `DetectSchemaDriftedPaths`。 | `TestSchemaTreeMetadata_EnumOneofMap_AndStrictEncode` 全绿 |
| **Phase 1 / 67.4**<br>`MutateDebug` 调度与 Phase 1 HTTP API | `internal/server/diff/mutate_debug.go`<br>`internal/server/diff/mutate_debug_test.go`<br>`handlers/mutation_workbench_handler.go`<br>`handlers/mutation_workbench_handler_test.go`<br>`handlers/golden_suite_handler.go`<br>`handlers/routes.go`<br>`handlers/architecture_guard_test.go` | 1. 实现 `ComputeMutationReqFingerprint` 与 `ReplayScheduler.MutateDebug`（`TriggerSource='SINGLE_DEBUG'`、复用租约与 CSG 管线、`PASS` 判定与参考 `FieldDiffs`、禁用混池 `EgressMocks`）；<br>2. 注册并实现 7 个 Phase 1 路由（`mutation-context` 入口 A/B、`by-method`、`preview`、`mutate-debug`、`POST /api/golden-suites/mutate`、`PUT .../mutation`）；<br>3. `CurateGoldenSuite` 与 `mutate` 在事务内对 `GoldenSuite` 加 `SELECT ... FOR UPDATE` 行锁分配 `order_no`；执行 D3 4 项指纹校验与 D6 模块负责人/管理员 RBAC（`ACTIVE` 越权返 `403`）；禁止编辑 `RECORDED`（`422`）。 | `TestMutateDebug_FingerprintAndReferenceDiff`、`TestMutationWorkbenchAPI_RBAC_Validation_AndImmutability` 与 `TestArchitectureGuard_RBACAndRouteHygiene` 全绿 |
| **Phase 1 / 67.5**<br>双栏交互工坊前端 MVP | `frontend/src/types/{golden_suite,schema_tree,replay,mutation}.ts`<br>`frontend/src/api/{mutation,schema}.ts`<br>`frontend/src/components/CaseMutationWorkbench/`<br>`frontend/src/pages/CallChainWorkbenchPage/`<br>`frontend/src/pages/GoldenSuitesWorkbenchPage/GoldenSuiteDetailDrawer.tsx`<br>`frontend/src/__tests__/CaseMutationWorkbenchM67.test.tsx` | 1. 双栏 `CaseMutationWorkbenchDrawer`（`@code/common` `Drawer` `min(94vw, 1320px)`）与 `ProtoFormFieldEditor`（`BigInt` 64 位字符串、枚举下拉、`oneof` 互斥、`map` 键查重、`BYTES` Base64/UTF-8、`⚡` 边界芯片、Dirty Tracking、表单/JSON 双视图、`422` `field_errors` 红标、Tab 3 协议头只读）；<br>2. 右栏 `AgentEnvironmentSelect`、`AmbiguousTargetCandidatePicker`、四模 `CSGStrategy`、试跑结果对照与 `BASELINE_DIFF` 指纹未对齐禁用保存防呆；<br>3. 接入 `/call-chains` & `SinglePacketReplayDrawer`（「变异调试」）与 `GoldenSuiteDetailDrawer`（父子缩进树 + 来源徽标 + 变更胶囊 + 「克隆并变异」「编辑变异」）。 | `CaseMutationWorkbenchM67.test.tsx`、`tsc`、`eslint`、`overlay-guard`、`terminology-guard` 全绿 |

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

1. 向 `uint32` 传 `-1`、非法枚举或未知字段时，`preview` / `mutate-debug` 返回 `422` 含精确 `field_path`；合法载荷重封包通过 `crosrpc.ParsePacket` 与 `ValidateCommHead`。
2. 改参后未试跑或修改后未重跑，以 `BASELINE_DIFF` 保存强制返回 `422`；试跑 `PASS` 采纳后 `RawActualPacket` 固化成功，套件离线重放稳定 `PASS`。
3. 源 `RpcRecord` 与父 `RECORDED` 用例字节 100% 不变；非模块/子系统负责人且非管理员以 `ACTIVE` 保存返 `403`。
