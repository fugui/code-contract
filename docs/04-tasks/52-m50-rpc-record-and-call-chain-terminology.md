# M50 作战卡：以「RPC 记录 (`RpcRecord`)」与「调用链」取代「流量」与「事务」的全仓术语正名 (`ADR-33`)

- **里程碑编号**：`M50`
- **对应 ADR**：[`ADR-33`（业务术语正名——以「RPC 记录 (RpcRecord)」与「调用链」取代「流量」与「事务」的全仓统一决策）](../05-adr/33-rpc-record-and-call-chain-terminology-unification-adr.md)
- **对应特性**：全仓术语正名治理（无新增 `F-xx` 特性编号，对应 [`ADR-33`](../05-adr/33-rpc-record-and-call-chain-terminology-unification-adr.md) §6.3 门禁 1~5）
- **状态**：`✅ 已交付`
- **前置依赖**：`M49`（`✅ 已交付`）

---

## 1. 作战目标与 TDD 任务矩阵

依据 [`ADR-33`](../05-adr/33-rpc-record-and-call-chain-terminology-unification-adr.md) 确立的四层术语模型（L0 传输字节/报文、L1 RPC 调用与 `RpcRecord`、L2 契约调用、链路层 `CallChain`）及零包袱干净切换策略，一次性完成数据库、控制面、数据面、微前端、活跃 SDD 文档与本地库重建的全仓正名切换：

| 子任务 | 修改目标文件 | 核心设计要点与 Red 单测 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **50.1 后端与数据库模型/API/符号正名** | `models/recording.go`<br>`models/partition_manager.go`<br>`models/discovery.go`<br>`models/types.go`<br>`models/db.go`<br>`models/rpc_record_terminology_test.go`<br>`pkg/agentproto/protocol.go`<br>`handlers/rpc_record_handler.go`<br>`handlers/rpc_record_callgraph_test.go`<br>`handlers/routes.go`<br>`handlers/sse_handler.go`<br>`handlers/sse_rpc_record_event_test.go`<br>`handlers/gate_handler.go`<br>`handlers/gate_evaluate_test.go`<br>`internal/server/callgraph/*`<br>`internal/server/topology/*` | 1. **Red 先行**：新增 `models/rpc_record_terminology_test.go`（校验 `contract_rpc_records` 分区母表/子表/序列/`idx_contract_rr_*`、`RPC_OBSERVED` CHECK、`rpc_record_retention_days`、`RpcDirIngress`）与 `handlers/sse_rpc_record_event_test.go`（`rpc_record.preview` / `rpc_record.persisted`），更新 `gate_evaluate_test.go`（`/contract/call-chains?replay_task_id=`、「调用链分析台」「次调用」）与 `pkg/agentproto/envelope_test.go`（`EventCaptureFrame == 0x01`）；<br>2. **模型与库表**：`TrafficRecord` ➔ `RpcRecord`（`contract_rpc_records`、`contract_rpc_records_yYYYYmMMdDD`、`contract_rpc_records_id_seq`、`idx_contract_rr_*` / `chk_contract_rr_*`）、`TRAFFIC_OBSERVED` ➔ `RPC_OBSERVED`、`traffic_retention_days` ➔ `rpc_record_retention_days`、`STAGE2_TRAFFIC` ➔ `STAGE2_RPC`；<br>3. **路由与 DTO**：`/api/rpc-records*`、`/api/recording-sessions/:id/call-chains*`、`sample_rpc_record_id`、`recent_rpc_count`、`CallChain*`、`BuildCallChains*`、`EventCaptureFrame`（线值 `0x01` 不变）；<br>4. **物理防腐**：`go test ./cmd/agent/...` 九包红线持续通过 | 门禁 1、2、3、5 |
| **50.2 前端路由/菜单/组件/样式正名** | `frontend/src/menu.ts`<br>`frontend/src/App.tsx`<br>`frontend/src/api/recording.ts`<br>`frontend/src/types/recording.ts`<br>`frontend/src/types.ts`<br>`frontend/src/pages/CallChainWorkbenchPage/*`<br>`frontend/src/__tests__/MenuAndLegacyRoutes.test.tsx`<br>`frontend/src/__tests__/RecordingWorkbench.test.tsx`<br>`frontend/src/pages/CallChainWorkbenchPage/__tests__/CallChainTreeAndSequence.test.tsx` | 1. **Red 先行**：更新 `MenuAndLegacyRoutes.test.tsx`（分组 `'调用核验与回归'`、`['/record', '/call-chains', '/golden-suites', '/replay']`、`'调用采集'`/`'调用链分析'`、移除 `/traffic` 重定向验证 `/call-chains` 无重定向）与 `RecordingWorkbench.test.tsx`（`/debug` ➔ `/call-chains`）；<br>2. **干净切换**：移除 `/traffic` 旧重定向与 `/debug` 路由，切换为 `/call-chains`；`trafficApi` ➔ `recordingApi`、`TrafficRecord*` ➔ `RpcRecord*`、`Transaction*` ➔ `CallChain*`、`TrafficDebugWorkbenchPage` ➔ `CallChainWorkbenchPage`、`code-call-chain-workbench` 等 CSS 类名；<br>3. **中文措辞**：严格按 ADR-33 §2.3 替换，`frontend/src` 中文「事务」归零、非 L0「流量」归零 | 门禁 1、2、3、4、5 |
| **50.3 活跃 SDD 文档、作战卡与历史 ADR 提示** | `AGENTS.md`<br>`README.md`<br>`docs/README.md`<br>`docs/00-prompt/*`<br>`docs/01-features/*`<br>`docs/02-design/*`<br>`docs/03-api/*`<br>`docs/04-tasks/01-roadmap.md`<br>`docs/06-ops/*`<br>`docs/07-references/02-*.md`<br>`demo/README.md`<br>`demo/docs/*`<br>`docs/05-adr/{04,07,12,13,25,30,32}-*.md` | 1. 活跃文档按 §2.3 / §3 / §5.3 全量同步并升级次版本号；<br>2. `06-ops/01-verification-and-deployment-guide.md` 增补 §7 ADR-33 一次性清库重建脚本；<br>3. `ADR-04/07/12/13/25/30/32` 冻结正文不改，仅顶部追加术语演进提示行；<br>4. 保留 ADR-04/13/25 文件名与 L0 字节/带宽语义「流量」 | 门禁 1、2、3 |
| **50.4 残留归零门禁、清库重建与交付归档** | `code_shield` 本地库<br>`docs/05-adr/33-*.md`<br>`docs/04-tasks/52-*.md`<br>`docs/04-tasks/01-roadmap.md`<br>`docs/01-features/01-feature-matrix.md`<br>`docs/README.md` | 1. 备份并清库本地 `code_shield` 的 `contract_*` 表与序列，运行 `make reset-db` 从零重建验证 `contract_rpc_records` 与 `rpc_record_retention_days`；<br>2. 执行 ADR-33 §6.3 全部门禁 1~5；<br>3. 归档 `ADR-33`（`Implemented`）与 `M50`（`✅ 已交付`） | 门禁 1~5 全绿 |

---

## 2. 自动化验收标准 (`ADR-33 §6.3`)

```bash
# 门禁 1：英文 traffic 标识归零（排除冻结历史文档、ADR-33、M50 作战卡及 ADR-04/13/25 文件名链接），输出必须为 0 行
git grep -n -i traffic -- . \
  ':!docs/05-adr/[0-2]*' ':!docs/05-adr/3[0-3]-*' \
  ':!docs/04-tasks/0[2-9]-*' ':!docs/04-tasks/[1-4][0-9]-*' ':!docs/04-tasks/5[0-2]-*' \
  | grep -v -E '04-traffic-storage-partitioning|13-traffic-debug-tree|25-noise-service-filtering-and-traffic-denoising'

# 门禁 2：L1 及以上范围中文「流量」归零，输出必须为 0 行
git grep -n "流量" -- frontend/src handlers models internal/server cmd ':!cmd/agent' scripts e2e_scenarios_test.go \
  README.md AGENTS.md demo docs/README.md docs/00-prompt docs/01-features docs/03-api docs/04-tasks/01-roadmap.md docs/06-ops \
  docs/02-design/01-system-architecture.md docs/02-design/03-architecture-elements-and-topology.md \
  docs/02-design/04-control-plane-and-web-console.md docs/02-design/05-database-schema.md \
  docs/02-design/06-agent-observability-and-self-healing-design.md
# 人工复核：以下 L0 范围的残留命中必须全部是字节 / 带宽语义
git grep -n "流量" -- pkg internal/agent cmd/agent docs/02-design/02-data-plane-and-cros-rpc-engine.md docs/07-references

# 门禁 3：业务语义「事务」归零
git grep -n "事务" -- frontend/src
git grep -n -E "Transaction(Tree|Sequence|CallTree|List)|BuildTransaction|SessionTransaction|getTransaction|/transactions" -- '*.go' '*.ts' '*.tsx'
git grep -n -E "事务(分析|调用树|调用层级|闭包|树|重放|链|卡片|下游)|根事务|笔事务|入口事务|单事务|实测事务|跨事务|前序事务|依赖事务|选定事务" -- . \
  ':!docs/05-adr/[0-2]*' ':!docs/05-adr/3[0-3]-*' ':!docs/04-tasks/0[2-9]-*' ':!docs/04-tasks/[1-4][0-9]-*' ':!docs/04-tasks/5[0-2]-*'

# 门禁 4：前端旧深链归零
git grep -n -E "['\"\`]/debug|/contract/debug" -- frontend/src handlers

# 门禁 5：构建与测试
TEST_DB_DSN="host=127.0.0.1 port=5432 user=postgres password=PWD dbname=postgres sslmode=disable" make test
make lint
make build && make clean
```
