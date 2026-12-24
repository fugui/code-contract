# 架构与活体契约治理 (`code-contract`) HTTP / SSE 与主从通信接口契约规范

[产品版本与整池发布接口变更](./03-product-contract-pools.md) 按 M70～M75 标明 ADR-41 对既有接口的替换范围。

工作台跳转和录制批次新增查询参数见[工作台导航与录制查询](./02-workbench.md)。

- **文档编号**：`01-http-api-contract.md`
- **文档版本**：v1.23.1
- **更新日期**：2026-12-18
- **归属阶段**：阶段三：接口与数据契约冻结 (`03-api`)
- **状态**：M1~M66 接口全量交付 (`✅ 已交付`)；**依据 `ADR-39` (`M67 ~ M69`) 冻结用例变异工坊 10 个 HTTP 端点与增量 DTO 契约**
- **上位基线**：[`01-feature-matrix.md`](../01-features/01-feature-matrix.md) (v2.36.0)、[`01-system-architecture.md`](../02-design/01-system-architecture.md) (v1.17.0)、[`02-data-plane-and-cros-rpc-engine.md`](../02-design/02-data-plane-and-cros-rpc-engine.md) (v1.13.0)、[`03-architecture-elements-and-topology.md`](../02-design/03-architecture-elements-and-topology.md) (v1.16.0)、[`04-control-plane-and-web-console.md`](../02-design/04-control-plane-and-web-console.md) (v1.23.0)、[`05-database-schema.md`](../02-design/05-database-schema.md) (v1.19.0)、[`ADR-24`](../05-adr/24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md) ~ [`ADR-39`](../05-adr/39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md)

### 修订记录

| 版本 | 日期 | 修订说明 |
| :--- | :--- | :--- |
| **v1.23.1** | **2026-12-18** | 按现行路由校准资源使用、录制批次、产品级 CI 凭据和 MR 重跑说明。 |
| **v1.23.0** | **2026-12-17** | **沉淀重放前风险预检、噪音依赖冲突二次确认守卫与基础设施公共兜底 Mock 接口**：1. §2.6 新增 `GET /api/replay-tasks/preflight`；2. §16.1 补齐 `POST /api/admin/noise-rules/append`（及 `PUT /api/admin/settings`、`POST /api/arch/modules/:id/services`、`PUT /api/arch/module-services/:serviceId`）的 `409 NOISE_RULE_DEPENDENCY_CONFLICT` 守卫，并新增 `/api/infra-mocks*` 产品级基础设施兜底夹具 CRUD 端点 |
| **v1.22.0** | **2026-12-09** | **依据 [`ADR-39` v0.2.0](../05-adr/39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md)（`M67 ~ M69`）新增 §20 用例变异工坊、单包变异试跑、声明式断言与草稿流转接口契约**：冻结 10 个新端点、422 字段级校验信封（`field_errors`）及 `GoldenSuiteDTO`/`GoldenSuiteItemSummary`/`ReplayItem`/`ProtoFieldNodeDTO`/`ReplayIngressItem` 增量契约 |
| **v1.21.0** | **2026-12-08** | **依据 [`ADR-38` v0.2.1](../05-adr/38-proto-ownership-materialization-and-automated-topology-adr.md)（`M64 ~ M66`）新增 §19 Proto 归属物化、缺口导出、重复供给闭环与 `SCHEMA_IMPORT` 只读图层接口契约** |
| **v1.20.0** | **2026-12-07** | **依据 [`ADR-37` v0.4.0](../05-adr/37-tenant-environment-binding-and-live-dial-target-adr.md)（`M63` P2 体验增强，严格零 DDL）扩展多租户环境健康与消歧接口**：1. §2.4 扩展 `GET /api/agents/:id/environments`：单环境新增 `health_status`（`HEALTHY\|DRIFTED\|DEGRADED\|OFFLINE`）、`ready_process_count`、`stale_process_count`、`drift_count`、`last_drift_at`，顶层附带 `recent_drift_events`；2. §2.4 新增 `GET /api/agents/:id/drift-events`（支持 `?csg_endpoint=` 与 `?limit=`，严格执行 `SHARED`/`PRIVATE` Anti-IDOR `403`）；3. §2.6/§2.8 明确 `409 AMBIGUOUS_TARGET` 返回结构化 `candidates: []DialTargetCandidate` 与前端一键选定 `explicit_dial_addr` 重试契约 |
| **v1.18.0** | **2026-12-07** | **依据 [`ADR-37` v0.4.0](../05-adr/37-tenant-environment-binding-and-live-dial-target-adr.md)（`M61` P0）更新重放与门禁契约**：1. §1.3 修正 `422 CSG_DATAPLANE_MESH_UNSUPPORTED` 口径为全策略统一拦截并直接引导修复 K7 `cros_tcpadapter`（移除误导的切换 `MOCK_SERVER` 提示），新增 `409 DIAL_TARGET_DRIFT`、`409 AMBIGUOUS_TARGET`、`404 SERVICE_NOT_PUBLISHED`、`409 PROCESS_NOT_ARMED`；2. §2.6/§2.8/§3 补充可选 `explicit_dial_addr`、`strict_dial_target` 及 `CSGSandboxReport` D5 解析快照字段 |
| **v1.17.0** | **2026-12-07** | **依据 [`ADR-35` v1.1.0](../05-adr/35-proto-source-remediation-and-plan-apply-governance-adr.md)（`M58 ~ M60`）新增 §18 业务仓 Proto 源码整改与分产品 `X-Remediation-Token` 契约接口**：冻结 `RemediationPlan v1`、`ExecutionReport v1`、6 个 `/api/remediation/*` 控制面接口与 `/api/admin/remediation-token/*` 机器凭据接口 |
| **v1.16.0** | **2026-12-06** | **依据 [`ADR-36` v1.2.0](../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md)（`M53 ~ M57`）新增 §17 全产品域上下文协议、逻辑归口/N:M 绑定/智能推荐接口与下线路由清单**：确立 `X-Product-Id` / `?product_id=` 解析与防 IDOR 协议、`contract_product_ci_tokens` 分产品 Token 派生、5 组新增路由、大盘/SSE/噪音接口分产品改造及下线旧三表 CRUD 与占位迁移路由 |
| **v1.15.0** | **2026-11-29** | **依据 [`ADR-33`](../05-adr/33-rpc-record-and-call-chain-terminology-unification-adr.md)（`M50` 规划）切换控制面 API 与 SSE 契约命名**：统一切换至 `/api/rpc-records*`、`/api/recording-sessions/:id/call-chains*`、SSE `rpc_record.preview`/`rpc_record.persisted` 及 `sample_rpc_record_id`/`recent_rpc_count` |
| **v1.14.0** | **2026-11-29** | **依据 [`ADR-32`](../05-adr/32-five-lines-flywheel-ux-dual-gate-and-audit-traceability-adr.md)（`M47 ~ M49`）冻结五线飞轮与双闸门溯源 API 增量契约**：1. §2.6 扩展 `GET /api/replay-tasks`（`trigger_source`/`arch_process_id` 过滤，非法枚举返 `400`）并放宽非管理员对 `CI_GATE` 任务的只读可见性；2. §2.8 扩展 `GET /api/golden-suites`（`service_name` `EXISTS` 过滤）、`GET /api/dashboard/overview`（`has_evaluations_30d`/`active_golden_suite_count`/`golden_covered_services`/`golden_service_coverage_ratio`）、`POST /api/gates/evaluate`（可选调用上下文，原响应零变更），并新增 `GET /api/ci-gate-runs` 与 `GET /api/ci-gate-runs/:id`；3. §2.9/§2.10 扩展 `/api/proto-docs/services/:serviceName` 与 `/api/catalog/services` 黄金覆盖率字段及 `golden_filter`；4. §16.2 扩展 `/api/breaking-change-events`（`attribution_status` 筛选与溯源 DTO）并新增 `POST /api/breaking-change-events/:id/reattribute` 与 `/reattribute-batch` |
| **v1.13.0** | **2026-11-28** | **依据 [`ADR-31`](../05-adr/31-rpc-replay-end-to-end-audit-and-production-readiness-adr.md)（`M46`）冻结重放生产就绪 API 增量契约**：1. §2.4/§2.5 明确 `GET /api/processes` 输出 `module_ids`、`GET /api/rpc-records` 输出 `arch_process_id`；2. §2.6 补充 `GET /api/replay-tasks`（`agent_id` 过滤与派生汇总计数 `failed_requests`/`mock_miss_requests`/`timeout_requests`/`error_requests`）、`GET /api/replay-tasks/:id/items`（`record_id?` 查询、Anti-IDOR 及 `failed_layer`/`header_diff_passed`/`sno`/`actual_status_code`/`baseline_status_code`）；3. §3 补充 `POST /agent/v1/replays/execute` `409 PROCESS_NOT_ARMED` 与 `GET /agent/v1/replays/:taskId/result` 结构化 `items` + `mock_events` 契约 |
| v1.5.1 | 2026-11-09 | 同步 ADR-15 (v1.1.0) 拓扑画布双层布局持久化 API（`/api/arch/topology/layouts*`）与 `structure_version` / `gzip` 协商契约 |
| v1.6.0 | 2026-11-11 | 依据 ADR-16 (v1.0.0) 同步多实现服务契约、接口库建模与重放 Mock 隔离契约 |
| v1.6.1 | 2026-11-13 | 同步 [`ADR-17`](../05-adr/17-topology-single-layer-drilldown-and-layout-ux-adr.md) (`M21`) 拓扑布局 API 语义澄清 |
| v1.7.0 | 2026-11-13 | 依据 [`ADR-18`](../05-adr/18-proto-full-lifecycle-and-git-mr-governance-adr.md) (`v1.1.0`, `M22~M25`) 冻结全生命周期契约与 Git/MR 治理 API |
| v1.8.0 | 2026-11-13 | 依据 `ADR-18 v1.2.0` 与跨机 `code-notifier` / Monorepo 架构检视修订 |
| v1.9.0 | 2026-11-18 | **依据 [`ADR-21` (`v2.1.0`)](../05-adr/21-csg-aware-agent-service-discovery-and-replay-mock-adr.md) (`M28`) 冻结 CSG 双层自动发现与三模仿真测试接口契约**：1. §1.3 新增 `409 CSG_SERVICE_ALREADY_PUBLISHED` 与 `422 CSG_DATAPLANE_MESH_UNSUPPORTED` 标准错误信封；2. §2.2 `ModuleService` 读写接口新增可选 `proto_service_name` 映射 64B 运行期名至 `.pb`；3. §2.4 升级 `GET /api/agents/:id/discover-processes`、新增 `GET /api/agents/:id/csg/topology`（三态对账）与 `POST /api/agents/:id/csg/import-blueprint`（管理员一键导入蓝图）；4. §2.5/§2.6/§2.8 新增 `csg_snapshots`、`csg_strategy`（`PASSTHROUGH \| CLIENT_INJECT \| PUB_STUB \| MOCK_SERVER`）、`csg_addr` 与 `csg_sandbox_report`；5. §3 冻结 Agent 侧 `GET /agent/v1/csg/topology`、增强 `/processes/discover` / `/handshake` / `/replays/execute` 及 WS `0x08 (EVENT_CSG_OBSERVATION)` |
| v1.10.0 | 2026-11-19 | **依据 [`ADR-22` (`v2.0.0`)](../05-adr/22-pluggable-transport-driver-and-mesh-capture-adr.md) 与 [`ADR-23` (`v1.1.0`)](../05-adr/23-dophi-mesh-uprobe-bypass-capture-adr.md) (`M29`) 冻结纯 Go 可插拔传输驱动与跨传输重放接口契约**：1. 收窄 §1.3 `422 CSG_DATAPLANE_MESH_UNSUPPORTED` 边界——`MOCK_SERVER` / `PUB_STUB` 正式放行 `dophi_mesh://` 改道 `tcp://` 与发送期 `ucProtocol (4 -> 1)` 归一化（仅 `CLIENT_INJECT` 目标在线纯 Mesh 无 TCP 监听时返 `422`）；2. §2.4/§3 `HandshakeResp` 增补 `transport_drivers: []TransportDriverCapability`（`builtin-tcp`、`builtin-drt-uprobe`）；3. §3 同步 `PUT /agent/v1/monitors/sync`、`POST /agent/v1/monitors/:sessionId/stop`、`/agent/v1/purge` 与 WS 56B `EnvelopeHeader`（偏移 `26` `TransportProto = 1 \| 4`）契约 |
| **v1.11.0** | 2026-11-25 | **依据 [`ADR-24` (`v1.1.0`)](../05-adr/24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md) (`M30a ~ M32`) 冻结以「现网发现」为中心的活体契约流水线全量 API 契约** |
| **v1.12.0** | **2026-11-28** | **同步 `M30a ~ M45` 全量交付与后 M45 接口契约**：新增 **§16** 冻结 `ADR-25` 双源噪音配置接口（`GET /api/noise-rules`、`POST /api/admin/noise-rules/append`）、非阻断上线破坏性变更审计接口（`/api/breaking-change-events*`）及全站已下线历史路由汇总清单 |

---

## 1. 全局路由、鉴权守卫、安全基线与通用响应契约

### 1.1 路由前缀与双模接入规范
- **独立运行路径**：`/api/<endpoint>`（前端开发 `:5181` 代理或单二进制 `:8091` 直连）。
- **门户嵌入路径**：`/contract/api/<endpoint>`（由 `commonServer.Run(Options{ Prefix: "contract" })` 自动剥离 `/contract` 前缀，参见 [`01-system-architecture.md` §1.1](../02-design/01-system-architecture.md)）。
- **认证凭证传输**：受保护的用户请求（含 `/api/events` SSE 实时流）通过 HTTP Header `Authorization: Bearer <JWT_TOKEN>` 传递凭证；**严禁在 URL Query 参数中传递 Token 或敏感凭据**。

### 1.2 RBAC 与公私域资源守卫标识符定义

守卫描述服务端校验。用户复用登录会话，机器调用使用对应的请求头或签名。产品上下文用来限定资源查询范围，不能代替归属判断。身份、范围和租约均由服务端核实。

| 守卫标识 | 中间件与数据层校验逻辑 | 拦截响应状态码 |
| :--- | :--- | :---: |
| `Public` | 免密开放路由（健康检查、登录配置与账密认证） | - |
| `JWT` | `commonAuth.AuthMiddleware`（強制校验 `HS256` 签名与 `exp` 声明，拒绝 `none` 算法） | 未携带或无效返 `401` |
| `AdminOnly` | `JWT` + `commonAuth.RequireAdmin("contract_admin")`（仅 `contract_admin` 或 `super_admin` 可访问） | 普通用户返 `403` |
| `ScopeReadGuard` | `JWT` + 公私域可见性过滤：`SHARED` 资源全员可读；`PRIVATE` 资源（Agent / 进程 / 快照 / 放置 / 依赖边 / 录制素材 / 仅 `PRIVATE` 来源的 `PROVISIONAL` `ArchProcess` 与未认领服务身份）仅 `owner_id == currentUser.ID` 本人及 `contract_admin` 可读 | 普通用户横向越权访问他人 `PRIVATE` 资源返 `403` |
| `ScopeWriteGuard` | 依具体动作校验。配置共享 Agent、修改其挂载或布防限管理员。已登录成员可租用空闲的 `SHARED` 或本人 `PRIVATE` Agent。管理员可以本人身份使用私有目标。会话、素材和任务的操作权限见 §2.5、§2.6，事件注入另见[事件接口](./04-event-replay.md) | 越权返 `403`，租约冲突返 `409` |
| **`ScopeEnrollGuard`** | `JWT` + `ScopeReadGuard`（Agent 对本人可见）+ `discovery.v2_enabled == true` 开关校验（关闭返 `404`）+ `SHARED` 环境单次批量进程上限校验（`discovery.enroll_batch_limit_shared`，默认 `50`，超限返 `422 ENROLL_BATCH_LIMIT`）+ 每用户每 Agent 速率限制；禁止修改既有挂载的 `probe_desired_state` 与覆盖项 | 无权返 `403`；开关关闭返 `404`；超批量返 `422`；超频返 `429` |
| **`ModuleOwnerOrAdminGuard`** | `JWT` + 核验调用方为 `contract_admin` **或** 目标 `Module.owner_id == currentUser.ID` **或** 目标所属 `Subsystem.owner_id == currentUser.ID`（用于 L2 服务单宿主认领/取消认领与已认领服务 `.pb` 建议确认） | 非负责人且非管理员返 `403` |
| `CIOrAdminGuard` | 管理员 JWT 配合产品上下文，或机器请求头 `X-Contract-CI-Token`。机器凭据按 SHA-256 与 `contract_product_ci_tokens.token_sha256` 常量时间比对，产品取自匹配记录，忽略请求自报的产品。机器请求独立限流 | 缺失或无效返 `401`，普通用户 JWT 返 `403`，超频返 `429` |
| `GitWebhookGuard` | 优先按路径 `:repoId` 精准定位 `GitRepo`（兼容按归一化 `ssh/https` 仓库 URL 匹配，仅限唯一命中），从 Header 读取 `X-Gitlab-Token`（GitLab）、`X-Hub-Signature-256`（GitHub SHA-256 HMAC）或 `X-Gitea-Signature`（Gitea），通过 `CONTRACT_CRYPTO_KEY` AES-256-GCM 解密 `GitRepo.WebhookSecretEncrypted` 后执行 `subtle.ConstantTimeCompare` / `hmac.Equal` 常量时间比对；强制挂载滑动窗口速率限制与 `commonAudit.Skip` | 未匹配唯一仓库返 `404`；密钥缺失或验签不通过返 `401`/`403`；超频返 `429` |

> **详细角色权限与审计快照策略**：参见 [`04-control-plane-and-web-console.md` §5.1 & §5.2](../02-design/04-control-plane-and-web-console.md) 及 [`05-database-schema.md` §5](../02-design/05-database-schema.md)。

### 1.3 标准分页、64 位整数编码与错误响应信封

1. **通用分页 Query 参数**：`page`（默认 `1`，`>=1`）、`page_size`（固定允许 `15 / 25 / 50 / 100`，默认 `25`）。
2. **标准分页响应 (`200 OK`)**：
   ```json
   {
     "items": [],
     "total": 42,
     "page": 1,
     "page_size": 25
   }
   ```
3. **无符号 64 位整数精度防腐**：所有 `ullSNO` (`sno`)、`ullStatusCode` (`status_code`) 及大整数 ID 在 JSON 响应中按 [`05-database-schema.md` §1.4](../02-design/05-database-schema.md) 序列化为十进制字符串（或标准 JSON Number），前端 TypeScript 严格禁止使用 `any`。
4. **标准错误、`409` 排他租约冲突与 `A-09` 实现进程互斥冲突响应**：
   - 常规错误（`400 / 401 / 403 / 404 / 409 / 500 / 503`）：`{"error": "具体的中文错误原因说明", "code": "ERROR_CODE"}`
   - Agent 排他租约争用冲突（`409 Conflict`，参见 [`01-system-architecture.md` §3.2](../02-design/01-system-architecture.md)）：
     ```json
     {
       "error": "目标 Agent [192.168.56.19:9091] 正被用户 [张三] 的录制任务占用",
       "code": "AGENT_LEASE_CONFLICT",
       "conflict_agent_id": 2,
       "lease_type": "RECORDING",
       "lease_ref_id": 108,
       "lease_holder_id": 15,
       "lease_holder_name": "张三",
       "lease_acquired_at": "2026-10-29T10:00:00Z",
       "lease_expires_at": "2026-10-29T10:32:00Z"
     }
     ```
   - 多实现契约同进程互斥冲突（`409 Conflict`，`A-09 / F-02.1`，参见 [`ADR-16`](../05-adr/16-multi-implementation-service-contract-adr.md) §3.4）：
     ```json
     {
       "error": "多实现契约 [pkg.IfaceSvc] 的实现模块不能部署在同一架构进程 [sut-biz-b] 中（已存在实现 impl_key='b' / 模块 MOD_B）",
       "code": "CONTRACT_IMPL_PROCESS_CONFLICT",
       "conflict_contract_id": 12,
       "conflict_contract_name": "pkg.IfaceSvc",
       "conflict_impl_key": "b",
       "conflict_module_id": 102,
       "conflict_module_code": "MOD_B",
       "arch_process_id": 7,
       "arch_process_code": "sut-biz-b"
     }
     ```
   - **CSG 仿真测试控制面互斥与 Mesh 传输边界响应（`F-34`, [`ADR-21`](../05-adr/21-csg-aware-agent-service-discovery-and-replay-mock-adr.md)）**：
     - **`409 Conflict (CSG_SERVICE_ALREADY_PUBLISHED)`**：在 `PUB_STUB` 模式下，前置 `csgdlink.Sub(svcName)` 检测到真实 CSG 注册中心中该下游服务当前已有在线实例（`len(instances) > 0`），拒绝向真实 CSG 注册同名桩以免违反 `NO_DUPLICATED_SERVICE` 或污染同租户其他调用方：
       ```json
       {
         "error": "目标下游服务 [HelloService-HelloService] 在 CSG [10.29.92.80:31806] 上已有 1 个真实实例在线，禁止启用 PUB_STUB，请切换为 MOCK_SERVER 全隔离沙箱模式",
         "code": "CSG_SERVICE_ALREADY_PUBLISHED",
         "service_name": "HelloService-HelloService",
         "csg_addr": "10.29.92.80:31806",
         "online_instances": ["tcp://ipv4:10.29.92.80:18500"]
       }
       ```
     - **`422 Unprocessable Entity (CSG_DATAPLANE_MESH_UNSUPPORTED)`**：依据 [`ADR-37` v0.4.0](../05-adr/37-tenant-environment-binding-and-live-dial-target-adr.md) D2 边界与 K7 实证，`MOCK_SERVER` 仅改写 CSG URI 而无法改变在线 SUT 内部传输协议；在 K7（`libdophicros.so` 补编 `cros_tcpadapter`）修复前，任何策略（`PASSTHROUGH`/`CLIENT_INJECT`/`MOCK_SERVER`/`PUB_STUB`）解析到在线纯 `dophi_mesh://` SUT 且无可用 `tcp://` 实例时均统一拦截返回 `422`（仅平台控管的 `tcp://` 沙箱目标继续复用 `NormalizeFrameTransportForTCP`）：
       ```json
       {
         "error": "目标服务当前仅发布 dophi_mesh:// 协议，需先在运行环境合入 cros_tcpadapter 修复包（K7）以启用 TCP 承载后方可执行注入",
         "code": "CSG_DATAPLANE_MESH_UNSUPPORTED",
         "csg_sandbox_report": {
           "resolved_dial_addr": "198.51.100.10:17278",
           "resolved_transport": "MESH",
           "resolved_pid": 20301,
           "resolved_csg_endpoint": "198.51.100.10:31806",
           "resolve_source": "CSG_SUB"
         }
       }
       ```
     - **运行时拨号目标解析诊断码（[`ADR-37`](../05-adr/37-tenant-environment-binding-and-live-dial-target-adr.md)）**：
       - **`409 Conflict (DIAL_TARGET_DRIFT)`**：开启 `strict_dial_target`（`CI_GATE` 默认开启）且现网实测拨号目标与 DB 登记存在端口/显式 IP 漂移时拦截，附带 `csg_sandbox_report`；
       - **`409 Conflict (AMBIGUOUS_TARGET)`**：同一环境下短名/前缀命中多个存活实例或多服务套件指向不同目标进程时拒绝猜测，返回 `candidates: []DialTargetCandidate`；
       - **`404 Not Found (SERVICE_NOT_PUBLISHED)`**：选定 CSG 端点 `SUB` 零命中且无兜底端口时返回；
       - **`409 Conflict (PROCESS_NOT_ARMED)`**：目标 `ProcessID` 未 ArmStandby，或自动适配后的 `resolved_pid` 未纳入当前 eBPF `target_pids_map` 托管集合时拦截防外泄。
   - **以现网发现为中心的纳管、认领与迁移冲突响应（`F-36`~`F-39`, [`ADR-24`](../05-adr/24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md) §6）**：
     - **`422 IDENTITY_AMBIGUOUS`**：`Enroll` 或 `quick-record` 过程中目标进程命中 `>= 2` 个 `ArchProcess` 候选且请求未提供 `identity_overrides`，拒绝自动猜绑并返回 `candidates: []ArchProcessCandidate`；
     - **`422 LOW_CONFIDENCE_CONFIRM_REQUIRED`**：目标进程 `cmdline` 不可读仅由 P3 `procName` 兜底命中且 `confirm_low_confidence != true`，要求前端二次确认；
     - **`422 ENROLL_BATCH_LIMIT`**：`SHARED` 环境单次 `Enroll` 请求所选进程数超过 `discovery.enroll_batch_limit_shared`（默认 `50`）；
     - **`422 CLAIM_PLACEMENT_MISMATCH`**：L2 认领进 `Module M` 时违反不变量 I4（权威环境 `ACTIVE` 放置不属同一 `ArchProcess P` 或 `M.arch_process_id != P`）；
     - **`409 DEPENDENCY_REFERENCED`**：`Unclaim` 或删除 `Module` 前违反不变量 I6（服务被 `contract_module_dependencies.service_id` 引用，响应附带 `referencing_modules`）；
     - **`409 LEASE_CONFLICT`**：`quick-record` 等抢占 Agent 排他租约失败（语义与 `AGENT_LEASE_CONFLICT` 同源，附带当前持锁人与到期时间）。

---

## 2. 控制面 REST / SSE 接口契约字典 (`code-contract-server` 对外 `/api/*`)

### 2.1 基础探针、认证会话与平台治理域 (`SC-01`, `F-16`)

| 方法 | 路由路径 | 守卫要求 | Query / Body 核心参数 | 响应 JSON 结构与状态码 | `AuditAction` (`module:action`) |
| :---: | :--- | :---: | :--- | :--- | :--- |
| `GET` | `/api/health` | `Public` | 无 | `200`: `{"status":"healthy","service":"Code-Contract","module_key":"contract","version":"...","timestamp":"..."}` | - |
| `GET` | `/api/auth/config` | `Public` | 无 | `200`: `{"oauth2_enabled":bool,"password_login_enabled":bool,"dept_api_url":string}` | - |
| `POST` | `/api/login` | `Public` | Body: `{username, email?, password}` | `200`: `{"token":string,"user":{id,username,name,roles}}`<br>`400`: 参数缺失；`401`: 账密错误；`403`: 账号禁用或本地登录关闭 | `auth:login` |
| `GET` | `/api/oauth2/authorize` | `Public` | 无 | `302`: 跳转 SSO 授权页；`404`: OAuth2 未启用 | - |
| `GET` | `/api/oauth2/callback` | `Public` | Query: `code, state` | `302`: 签发 JWT 并重定向前端 | - |
| `GET` | `/api/me` | `JWT` | 无 | `200`: `{id, username, name, employee_id, department_id, department_name, roles, is_super_admin, is_module_admin, required_ad_role: "contract_admin"}`<br>`401`: 未认证 | - |
| `PATCH` | `/api/password` | `JWT` | Body: `{old_password, new_password}`（长度 `8..128`） | `200`: `{"message":"密码修改成功"}`<br>`400`: 长度不合规；`401`: 原密码错误 | `auth:update_password` |
| `GET` | `/api/users` | `JWT` | Query: `search?, id?, page?, pageSize?` | `200`: `{"items":[{id,name,username,employee_id,department}],"total":int}`（脱敏邮箱与密码） | - |
| `GET` | `/api/admin/settings` | `AdminOnly` | 无 | `200`: `{"settings": []ModuleSetting, "ci_token_configured": bool, "llm_key_configured": bool, "smtp_password_configured": bool, "code_notifier_token_configured": bool}`（显式改造既有 `settings.go`，严格过滤隐藏 `ci_gate_token_sha256`、`llm_api_key_enc`、`smtp_password_enc`、`code_notifier_token_enc` 等所有 `*_enc` / `*_sha256` 内部键）<br>`401/403`: 权限不足 | - |
| `PUT` | `/api/admin/settings` | `AdminOnly` | Body: `{"items":[{setting_key, setting_val, description}]}`（`1..50` 项，禁止直接写 `*_sha256` 与 `*_enc` 内部键；传入 `llm_api_key` / `smtp_password` / `code_notifier_token` 时服务端立即以 `CONTRACT_CRYPTO_KEY` AES-256-GCM 加密转存至对应 `*_enc` 键，传入 `"outbound_trusted_cidrs"` 允许最长 `4096` 字符白名单，且**必须显式拦截密钥明文绝不写入 `commonAudit` 字段级 Diff**，审计仅记录 `***REDACTED***` 变更摘要） | `200`: `{"message":"模块配置已保存","settings":[]}`（返回列表同样过滤内部密文键）<br>`400`: 键名/白名单格式非法；`401/403`: 权限不足 | `settings:update` |
| `POST` | `/api/admin/ci-token/rotate` | `AdminOnly` + 当前产品 | Body: `{"description"?: string}`（由 `crypto/rand` 生成 32B 高熵机器 Token，仅存 SHA-256 哈希，明文仅本次响应返回一次） | `200`: `{"product_id": 1, "ci_token": "ctk_...", "token_hint": "...", "rotated_at": "..."}`（强制响应头 `Cache-Control: no-store`）<br>`401/403`: 非管理员 | `settings:rotate_ci_token` |
| `DELETE` | `/api/admin/ci-token` | `AdminOnly` + 当前产品 | 无（仅删除当前产品的 CI 凭据） | `200`: `{"product_id":1,"message":"CI 门禁凭据已吊销"}`<br>`401/403`: 非管理员 | `settings:revoke_ci_token` |

---

### 2.2 三级逻辑架构、架构物理进程蓝图、多实现服务契约与静态拓扑域 (`F-01`, `F-02`, `F-02.1`, `F-04`, `F-04.4`, `SC-02`, `SC-12`)

> 实体结构、树形算法、多实现契约建模（`module_kind`、`contract_service_contracts`、`impl_key`、`A-09` 实现进程互斥、`DISPATCH` 分发依赖）与两层正交物理建模参见 [`03-architecture-elements-and-topology.md` §1~§4](../02-design/03-architecture-elements-and-topology.md)、[`05-database-schema.md` §3.1~§3.3](../02-design/05-database-schema.md) 及 [`ADR-16`](../05-adr/16-multi-implementation-service-contract-adr.md)。

| 方法 | 路由路径 | 守卫要求 | Query / Body 核心参数 | 响应 JSON 结构与状态码 | `AuditAction` (`module:action`) |
| :---: | :--- | :---: | :--- | :--- | :--- |
| `GET` | `/api/arch/subsystems` | `JWT` | Query: `search?, owner_id?, page?, page_size?` | `200`: 标准分页 `items: []Subsystem`（含 `owner` 简要信息） | - |
| `POST` | `/api/arch/subsystems` | `AdminOnly` | Body: `{code, name, layer_level?: int (0..99, 默认 0), owner_id?, description?}`（`code` 自动转大写，`^[A-Z0-9_-]{2,64}$`） | `201`: `Subsystem`<br>`400`: 编码/名称/层级越界非法；`403`: 非管理员；`409`: `code` 全局已存在 | `contract_arch:create` |
| `PUT` | `/api/arch/subsystems/:id` | `AdminOnly` | Body: `{code?, name, layer_level?: *int (0..99, 缺省 nil 不覆盖原值), owner_id?, description?}` | `200`: `Subsystem`<br>`400/403/404`；`409`: 新 `code` 已被占用，或新 `layer_level` 导致既有依赖/多实现契约分层倒挂 (`ERR_LAYER_VIOLATION` / `ERR_REALIZATION_LAYER_INVERSION`) | `contract_arch:update` |
| `DELETE` | `/api/arch/subsystems/:id` | `AdminOnly` | Path: `id` | `200`: `{"message":"子系统已删除"}`<br>`403/404`；`409`: 存在下属功能组或模块禁止删除 | `contract_arch:delete` |
| `GET` | `/api/arch/functional-groups/tree` | `JWT` | Query: `subsystem_id`（必填） | `200`: `{"subsystem_id":uint64,"tree":[]FunctionalGroupTreeNode}`（含各节点 `level`, `path`, `module_count`, `children`）<br>`400/404`: 子系统无效 | - |
| `POST` | `/api/arch/functional-groups` | `AdminOnly` | Body: `{subsystem_id, parent_id?, code, name, sort_order?, description?}` | `201`: `FunctionalGroup`（自动计算 `level` 与 `path="/<id1>/<id2>/"`）<br>`400`: 父节点跨子系统或结果 `level > 8`；`403/404`；`409`: 同子系统内 `code` 重复 | `contract_arch:create` |
| `PUT` | `/api/arch/functional-groups/:id` | `AdminOnly` | Body: `{code?, name, sort_order?, description?}` | `200`: `FunctionalGroup`<br>`400/403/404`；`409`: 同子系统内 `code` 冲突 | `contract_arch:update` |
| `PATCH` | `/api/arch/functional-groups/:id/move` | `AdminOnly` | Body: `{new_parent_id: uint64 \| null, sort_order?: int}`（执行 `MoveFunctionalGroup` 咨询锁级联更新） | `200`: `{"group":FunctionalGroup,"updated_descendants":int}`<br>`400`: 移至自身、移至子孙成环、跨子系统或子树总深 `> 8`；`403/404` | `contract_arch:move` |
| `DELETE` | `/api/arch/functional-groups/:id` | `AdminOnly` | Path: `id` | `200`: `{"message":"功能组已删除"}`<br>`403/404`；`409`: 存在子功能组或挂载模块禁止删除 | `contract_arch:delete` |
| `GET` | `/api/arch/modules` | `JWT` | Query: `subsystem_id?, group_id?, include_descendants?, module_kind?` (`BUSINESS \| CONTRACT_LIB`), `arch_process_id?, unassigned_only?, search?, page?, page_size?` | `200`: 标准分页 `items: []Module`（含 `module_kind`, `group`, `subsystem`, 归属标准架构进程 `arch_process` 及接口/契约计数；`unassigned_only=true` 时自动过滤 `module_kind = 'BUSINESS' AND arch_process_id IS NULL`，排除不可部署的 `CONTRACT_LIB`） | - |
| `GET` | `/api/arch/modules/:id` | `JWT` | Path: `id` | `200`: `{module: Module, services: []ModuleService, dependencies: []ModuleDependency, defined_contracts?: []ServiceContract, agent_mounts: []ProcessMountSummary}`（当 `module.module_kind == 'CONTRACT_LIB'` 时返回 `defined_contracts` 及各契约实现数与分发调用方数；`agent_mounts` 按 `ScopeReadGuard` 过滤可见挂载实例）<br>`404`: 模块不存在 | - |
| `POST` | `/api/arch/modules` | `AdminOnly` | Body: `{group_id, code, name, module_kind?: "BUSINESS"\|"CONTRACT_LIB" (默认 "BUSINESS"), layer_level?: int (0..99, 默认 0), owner_id?, arch_process_id?, description?}`（冗余写入所属 `subsystem_id`） | `201`: `Module`<br>`400`: 格式非法、`module_kind` 非白名单枚举，或 `module_kind == "CONTRACT_LIB"` 同时指定了非空 `arch_process_id`；`403/404`；`409`: `code` 全局重复 | `contract_arch:create` |
| `PUT` | `/api/arch/modules/:id` | `AdminOnly` | Body: `{group_id, code?, name, module_kind?: "BUSINESS"\|"CONTRACT_LIB", layer_level?: *int (0..99, 缺省 nil 保留原值), owner_id?, arch_process_id?, description?}` | `200`: `Module`<br>`400`: `CONTRACT_LIB` 尝试绑定 `arch_process_id`；`403/404`；`409`: `code` 冲突、`CONTRACT_LIB` 下已登记 `ServiceContract` 时尝试改回 `BUSINESS`、业务模块已绑定进程或存在 `PROVIDE/DEPEND` 时尝试改为 `CONTRACT_LIB`、触发 `A-09` `CONTRACT_IMPL_PROCESS_CONFLICT`，或调整 `layer_level` 造成 `ERR_LAYER_VIOLATION` / `ERR_REALIZATION_LAYER_INVERSION` | `contract_arch:update` |
| `POST` | `/api/arch/modules/:id/process-binding` | `AdminOnly` | Body: `{arch_process_id: uint64 \| null}` | `200`: `Module` (绑定或解绑所属标准架构进程蓝图 `ArchProcess`，事务内执行 `AssertContractImplProcessDisjoint`)<br>`400`: 目标模块为 `CONTRACT_LIB` 接口库模块禁止绑定进程；`403/404`；`409`: 违反 `A-09` 同一多实现契约的两个实现模块落入同一 `ArchProcess`（返回 `code: "CONTRACT_IMPL_PROCESS_CONFLICT"` 及冲突契约名、`impl_key`、模块编码） | `contract_arch:update` |
| `DELETE` | `/api/arch/modules/:id` | `AdminOnly` | Path: `id` | `200`: `{"message":"功能模块已删除"}`<br>`403/404`；`409`: 存在被其他 FM 依赖的服务、仍装载于 `ArchProcess`，或 `CONTRACT_LIB` 模块下仍存在已登记的 `ServiceContract` | `contract_arch:delete` |
| `GET` | `/api/arch/service-contracts` | `JWT` | Query: `definer_module_id?, subsystem_id?, search?, page?, page_size?` | `200`: 标准分页 `items: []ServiceContract`（含 `definer_module`、`impl_count`、`dispatch_consumer_count`、`direct_consumer_count` 及实现的 `impl_keys` 摘要） | - |
| `GET` | `/api/arch/service-contracts/:id` | `JWT` | Path: `id` | `200`: `{contract: ServiceContract, definer_module: Module, implementations: []ContractImplMatrixItemDTO, dispatch_consumers: []DownstreamConsumer, direct_consumers: []DownstreamConsumer}`（`implementations` 含 `{service_id, service_name, is_custom_service_name, impl_key, module_id, module_code, module_name, subsystem_name, arch_process_id, arch_process_code, arch_process_name, owner_name, latest_verify_status}`）<br>`404`: 契约不存在 | - |
| `POST` | `/api/arch/service-contracts` | `AdminOnly` | Body: `{service_name, definer_module_id, impl_key_label?: string, description?: string}`（`service_name` 校验同 `A-07`；事务首行 `SELECT pg_advisory_xact_lock(hashtext(service_name))`） | `201`: `ServiceContract`<br>`400`: `service_name` 格式非法或 `definer_module_id` 并非 `module_kind == 'CONTRACT_LIB'` 的接口库模块；`403`: 非管理员；`404`: 定义方模块不存在；`409`: 该 `service_name` 已登记契约，或已被某业务模块作为独占/自定义运行期 `ModuleService` 供给（返回提示引导调用 `/api/arch/service-contracts/convert` 平滑转换） | `contract_arch:create` |
| `PUT` | `/api/arch/service-contracts/:id` | `AdminOnly` | Path: `id`；Body: `{definer_module_id?: uint64, impl_key_label?: string, description?: string}`（`service_name` 创建后不可改） | `200`: `ServiceContract`<br>`400`: 新定义方非 `CONTRACT_LIB`；`403/404` | `contract_arch:update` |
| `DELETE` | `/api/arch/service-contracts/:id` | `AdminOnly` | Path: `id` | `200`: `{"message":"多实现服务契约已删除"}`<br>`403/404`；`409`: 仍存在关联的实现行（`contract_module_services.contract_id`）或分发依赖（`contract_module_dependencies.contract_id`）禁止删除 | `contract_arch:delete` |
| `POST` | `/api/arch/service-contracts/convert` | `AdminOnly` | Body: `{service_id: uint64, definer_module_id: uint64, first_impl_key: string, impl_key_label?: string, convert_dependencies_to_dispatch?: bool (默认 false), description?: string}`（见 [`ADR-16`](../05-adr/16-multi-implementation-service-contract-adr.md) §7.4：单个数据库事务内持有 `hashtext(service_name)` 咨询锁，将既有独占 `ModuleService` 升级为 `ServiceContract` 并将原供给行原地转为首个实现 `impl_key=first_impl_key`；可选将该服务的现有内部依赖批量转为 `DISPATCH` 分发依赖） | `200`: `{contract: ServiceContract, first_implementation: ModuleService, converted_dependencies: int}`<br>`400`: `definer_module_id` 非 `CONTRACT_LIB`、`first_impl_key` 格式非法（须匹配 `^[A-Za-z0-9._-]{1,64}$`）或目标 `service_id` 原本已是契约实现；`403/404`；`409`: 同名契约已存在 | `contract_arch:convert_contract` |
| `POST` | `/api/arch/service-contracts/:id/attach` | `AdminOnly` | Path: `id`；Body: `{service_id: uint64, impl_key: string, convert_dependencies_to_dispatch?: bool}`（将存量独占服务如 `DH_SyncService` 无损归入既有契约 `SyncService` 的自定义命名实现，`is_custom_service_name=true`，保留原 `service_id` 与直连依赖不丢失） | `200`: `{contract: ServiceContract, implementation: ModuleService, converted_dependencies: int}`<br>`400`: `impl_key` 格式非法或服务已是契约实现；`403/404`；`409`: 同契约下 `impl_key` 或 `module_id` 已存在 | `contract_arch:attach_contract_impl` |
| `GET` | `/api/arch/process-groups` | `JWT` | Query: `search?` | `200`: `{"items": []ArchProcessGroup}`（按 `sort_order, id` 排序，含 `process_count`） | - |
| `POST` | `/api/arch/process-groups` | `AdminOnly` | Body: `{code, name, sort_order?, description?}`（`code` 自动转大写，`^[A-Z0-9_-]{2,64}$`） | `201`: `ArchProcessGroup`<br>`400`: 格式非法；`403`: 非管理员；`409`: `code` 或 `name` 重复 | `contract_arch:create` |
| `PUT` | `/api/arch/process-groups/:id` | `AdminOnly` | Body: `{code?, name, sort_order?, description?}` | `200`: `ArchProcessGroup`<br>`400/403/404`；`409`: `code` 或 `name` 冲突 | `contract_arch:update` |
| `DELETE` | `/api/arch/process-groups/:id` | `AdminOnly` | Path: `id` | `200`: `{"message":"物理进程组已删除"}`<br>`403/404`；`409`: 组下仍存在标准架构进程禁止删除 | `contract_arch:delete` |
| `GET` | `/api/arch/processes/tree` | `JWT` | Query: `search?` | `200`: `{"tree": []ArchProcessGroupDTO}`（完整 `ArchProcessGroup -> ArchProcess -> Modules` 树及挂载计数，供 `/architecture?tree=physical` 与 `AgentProcessMountDrawer` 单次拉取） | - |
| `GET` | `/api/arch/processes` | `JWT` | Query: `group_id?, module_id?, search?, page?, page_size?` | `200`: 标准分页 `items: []ArchProcess`（预加载 `group` 与 `modules`） | - |
| `GET` | `/api/arch/processes/:id` | `JWT` | Path: `id` | `200`: `{arch_process: ArchProcess, modules: []Module, provided_services: []ModuleService, dependencies: []ModuleDependency, agent_mounts: []Process}`（`agent_mounts` 强制经 `ScopeReadGuard` 过滤，普通用户绝不泄露他人 `PRIVATE` Agent 信息）<br>`404`: 不存在 | - |
| `POST` | `/api/arch/processes` | `AdminOnly` | Body: `{group_id, code, name, default_listen_port, default_cmd_pattern?, default_extra_downstreams?: string[], module_ids?: uint64[], sort_order?, description?}`（`default_listen_port` 范围 `0..65535`，`0` 为纯客户端；`default_cmd_pattern` `<=256` 字符，支持子串或 `re:` Go RE2 正则预校验） | `201`: `ArchProcess`<br>`400`: 端口越界、纯客户端缺少 `default_cmd_pattern`、`re:` 正则语法非法或 `module_ids` 含 `CONTRACT_LIB` 模块；`403/404`；`409`: `code` 重复、任一 `module_id` 已被分配给其他标准架构进程 (`A-03`)，或 `module_ids` 含同一多实现契约的多个实现模块（违反 `A-09`，返回 `CONTRACT_IMPL_PROCESS_CONFLICT`） | `contract_arch:create` |
| `PUT` | `/api/arch/processes/:id` | `AdminOnly` | Body: `{group_id, code?, name, default_listen_port, default_cmd_pattern?, default_extra_downstreams?: string[], module_ids?: uint64[], sort_order?, description?}` | `200`: `{arch_process: ArchProcess, auto_pinned_overrides?: [{process_id, agent_id, pinned_port}]}`（单个数据库事务同步更新未设置 `override_listen_port` 挂载实例的 `effective_listen_port`；若新默认非零端口与某 Agent 同机其他进程端口冲突，**自动将该冲突挂载实例的 `override_listen_port` 固化为原有效端口**而不阻塞蓝图演进，并对空闲在线 Agent 递增 `mounts_revision` 异步刷新 `/monitors/arm`）<br>`400`: 含 `CONTRACT_LIB` 模块或参数非法；`403/404`；`409`: `code` 冲突、模块单一归属冲突 (`A-03`) 或违反 `A-09` (`CONTRACT_IMPL_PROCESS_CONFLICT`) | `contract_arch:update` |
| `DELETE` | `/api/arch/processes/:id` | `AdminOnly` | Path: `id` | `200`: `{"message":"标准架构进程已删除"}`<br>`403/404`；`409`: 已被任何环境 Agent 挂载实例化（`contract_processes` 存在引用）或被历史 `ReplayTask` 引用禁止删除 | `contract_arch:delete` |
| `GET` | `/api/arch/modules/:id/services` | `JWT` | Path: `id` | `200`: `{"items": []ModuleService}`（含 `contract_id`, `impl_key`, `contract` 简要信息及被依赖下游模块摘要统计）<br>`404`: 模块不存在 | - |
| `POST` | `/api/arch/modules/:id/services` | `AdminOnly` | Body: `{service_name, proto_service_name?: string, contract_id?: uint64, impl_key?: string, diff_ignore_paths?: string[], description?}`（支持 `service_name` 登记 CSG 64B 运行期名 `<ClassName>-<svrName>`，并通过可选 `proto_service_name` 绑定 `.pb` `{package}.{serviceName}`；若指定 `contract_id`，支持自定义运行期 `service_name` 如 `DH_SyncService` 或留空/同契约名沿用共享名；若未指定 `contract_id`，事务首行按 `service_name` 匹配是否已登记为契约：匹配则自动绑定契约名实现，否则创建独占契约 `contract_id=nil`） | `201`: `ModuleService`<br>`400`: `service_name`/`proto_service_name`/`impl_key` 不合法、目标模块为 `CONTRACT_LIB`、指定 `contract_id` 或匹配到多实现契约却缺合法 `impl_key`，或独占服务传非空 `impl_key`；`403/404`；`409`: ① 独占/自定义运行期 `service_name` 已被占用（修订 `A-05`）；② `(contract_id, impl_key)` 或 `(contract_id, module_id)` 重复；③ 同名共享实现违反 `A-09`（返回 `code: "CONTRACT_IMPL_PROCESS_CONFLICT"`）；④ 实现模块有效层级低于契约定义接口库 (`ERR_REALIZATION_LAYER_INVERSION`) 或低于已存在 `DISPATCH` 分发依赖该契约的消费方 (`ERR_LAYER_VIOLATION`, `consumer_eff_layer < impl_eff_layer`) | `contract_arch:create` |
| `PUT` | `/api/arch/module-services/:serviceId` | `AdminOnly` | Body: `{service_name?: string, proto_service_name?: string, impl_key?: string, diff_ignore_paths: string[], description?}`（支持更新 `proto_service_name` 并触发 `decoder.Registry` 别名重载；多实现服务允许修改运行期 `service_name` 与 `impl_key`；独占服务禁止修改 `service_name` 或传入非空 `impl_key`） | `200`: `ModuleService`<br>`400`: `service_name`/`proto_service_name`/`impl_key` 格式非法；`403/404`；`409`: 新 `service_name` 全局冲突、同契约下新 `impl_key` 已被占用、切回共享契约名触发 `A-09` 冲突或实现模块与接口库/既有 `DISPATCH` 消费方存在层级倒挂（`ERR_REALIZATION_LAYER_INVERSION` / `ERR_LAYER_VIOLATION`） | `contract_arch:update` |
| `DELETE` | `/api/arch/module-services/:serviceId` | `AdminOnly` | Path: `serviceId` | `200`: `{"message":"供给服务契约已删除"}`<br>`403/404`；`409`: 仍有内部模块直接依赖此服务（`service_id`） | `contract_arch:delete` |
| `GET` | `/api/arch/modules/:id/dependencies` | `JWT` | Path: `id` | `200`: `{"items": []ModuleDependency}`（展开关联提供方 FM / 标准架构进程，或展开多实现 `contract` 及其当前实现清单）<br>`404`: 模块不存在 | - |
| `POST` | `/api/arch/modules/:id/dependencies` | `AdminOnly` | Body: `{is_external: boolean, service_id?: uint64, contract_id?: uint64, external_system?: string, external_service?: string, description?: string}`（`service_id` 具体实现依赖、`contract_id` 多实现契约分发依赖 `DISPATCH`、`is_external=true` 外部依赖严格三选一） | `201`: `ModuleDependency`<br>`400`: 消费方为 `CONTRACT_LIB`、未满足三选一、自身循环依赖或必填项缺失；`403/404`；`409`: 重复依赖相同 `service_id` / `contract_id`、语义重复冲突、`ERR_LAYER_VIOLATION`（禁止底层模块向上依赖高层模块，`consumer_eff_layer < provider_eff_layer`）或 `ERR_CYCLIC_DEPENDENCY`（BFS/DFS 检出有向内部依赖环，外部依赖豁免） | `contract_arch:create` |
| `DELETE` | `/api/arch/module-dependencies/:depId` | `AdminOnly` | Path: `depId` | `200`: `{"message":"服务依赖关系已解除"}`<br>`403/404` | `contract_arch:delete` |
| `GET` | `/api/arch/services/available` | `JWT` | - | `200`: `{"items": []ModuleService, "contracts": []ServiceContract}`（`items` 按子系统与 FM 分组列出全系统已声明的 `ModuleService`，`contracts` 列出全部已登记的多实现 `ServiceContract` 及实现数，供添加依赖弹窗切换「依赖接口（分发到全部实现）」与「依赖具体实现」） | - |
| `GET` | `/api/arch/topology/graph` | `JWT` | Query: `view` (`LOGICAL` \| `PHYSICAL`，默认 `LOGICAL`), `env_agent_id?` (`uint64`，物理视图可选叠加指定环境的实际挂载端点/实例连线；缺省聚合全部权威 `SHARED` 环境观测), 支持请求头 `If-None-Match` | `200`: `TopologyGraphDTO`（全系统分层复合拓扑图，含 `nodes: []GraphNode`, `edges: []GraphEdge`, `model_version: string`（全内容指纹，作为 `ETag`）, `structure_version: string`（仅 `(id, parent_id)` 树结构指纹，供布局过期判定，`F-04.3`）；`SUBSYSTEM` 与 `MODULE` 节点 `meta` 输出显式 `layer_level` 与继承计算态 `effective_layer_level`；`MODULE` 节点 `meta` 另输出 `owner_id`、`module_kind` (`"BUSINESS"\|"CONTRACT_LIB"`)、`defined_contract_count`（库模块）与 `implements: []{contract_id, service_name, impl_key, definer_module_id}`（实现模块）；逻辑视角包含 `CONTRACT_LIB` 节点、独立 `Kind="REALIZATION"` 实现关系边（`实现模块 -> 库模块`）及展开后的分发调用边（携带 `contract_id, impl_key, definer_module_id` 供前端一键切换 `topo_contract_mode=AGG\|EXPAND`）；物理视角**不输出 `CONTRACT_LIB` 节点（也不入 `undeployed_container`）**，开启 `discovery.v2_enabled` 后无逻辑模块亦直接基于 `contract_process_dependencies` 输出真实物理进程连线（含 `REMOTE_LDC`/`OFFLINE` 虚拟节点与单视图 `500` 节点/`2000` 边规模护栏）；支持 `Accept-Encoding: gzip`）<br>`304`: 架构模型未发生变更<br>`400`: `view` 参数非法；`403`: 对 `env_agent_id` 无 `ScopeReadGuard` 可见权 | - |
| `GET` | `/api/arch/topology/layouts` | `JWT` | Query: `view` (`LOGICAL` \| `PHYSICAL`，必填) | `200`: `{canonical_layout: TopologyLayoutDetail \| null, personal_views: []TopologyLayoutSummary}`（一次性返回该 `view` 的团队基准布局完整详情与**当前登录用户本人**的个人书签摘要列表（不含 `node_positions` / `expand_state` / `filter_state` / `viewport`），按 `is_default DESC, updated_at DESC` 排序；管理员同样只返回本人书签）<br>`400`: `view` 非法 | - |
| `GET` | `/api/arch/topology/layouts/personal/:id` | `JWT` + 本人 | Path: `id` | `200`: `TopologyLayoutDetail`（仅 `owner_id == currentUser.ID`）<br>`403`: 读取他人书签（Anti-IDOR）；`404`: 不存在或目标为 `SHARED` 记录 | - |
| `PUT` | `/api/arch/topology/layouts/canonical` | `AdminOnly` | Body: `{view: "LOGICAL"\|"PHYSICAL", expected_revision: int (首次创建为 0), structure_version: string, node_positions: Record<string, SavedNodePosition>, expand_state?: SavedExpandState, viewport?: SavedViewport, name?: string, description?: string}`（请求体 `<= 1MB`；`node_positions` 为前端合并后的**完整**坐标） | `200`: `TopologyLayoutDetail`（按 `view` Upsert 团队基准布局，`revision + 1`，记录 `updated_by` 并写入摘要审计）<br>`400`: 参数或载荷校验失败（见 §2.2.1）；`403`: 非管理员；`409`: `LAYOUT_REVISION_CONFLICT`（`expected_revision` 过期或并发首次创建）；`413`: `PAYLOAD_TOO_LARGE` | `contract_arch:publish_canonical_layout` |
| `DELETE` | `/api/arch/topology/layouts/canonical` | `AdminOnly` | Query: `view` (`LOGICAL` \| `PHYSICAL`) | `200`: `{"message":"团队基准布局已重置"}`<br>`400`: 参数非法；`403`: 非管理员；`404`: 该视图尚未发布团队基准布局 | `contract_arch:reset_canonical_layout` |
| `POST` | `/api/arch/topology/layouts/personal` | `JWT` | Body: `{name: string, view: "LOGICAL"\|"PHYSICAL", focus_scope?: string (默认 "GLOBAL"), is_default?: bool, structure_version: string, node_positions: Record<string, SavedNodePosition> (相对团队基准的差量), expand_state?: SavedExpandState, filter_state?: SavedFilterState, viewport?: SavedViewport, description?: string}`（请求体 `<= 1MB`） | `201`: `TopologyLayoutDetail`（服务端强制 `scope="PRIVATE", owner_id=currentUser.ID`，忽略 Body 中的 `scope` / `owner_id` / `revision`；事务内咨询锁串行化配额计数；`is_default=true` 时同事务将同 `(view, focus_scope)` 其余书签置 `false`）<br>`400`: 参数校验失败或个人书签已达上限 `20` 个（`PERSONAL_VIEW_QUOTA_EXCEEDED`）；`409`: 同 `view` 下书签 `name` 重复；`413`: `PAYLOAD_TOO_LARGE` | `contract_arch:create_personal_layout` |
| `PUT` | `/api/arch/topology/layouts/personal/:id` | `JWT` + 本人 | Path: `id`；Body: `{name?: string, focus_scope?: string, is_default?: bool, structure_version?: string, node_positions?: Record<string, SavedNodePosition>, expand_state?: SavedExpandState, filter_state?: SavedFilterState, viewport?: SavedViewport, description?: string}`（`view` 不可修改） | `200`: `TopologyLayoutDetail`（仅 `owner_id == currentUser.ID` 本人可更新，`revision + 1`）<br>`400`: 参数校验失败；`403`: 修改他人书签（Anti-IDOR）；`404`: 不存在或目标为 `SHARED` 记录；`409`: 新 `name` 重名；`413`: `PAYLOAD_TOO_LARGE` | `contract_arch:update_personal_layout` |
| `DELETE` | `/api/arch/topology/layouts/personal/:id` | `JWT` + 本人或 `contract_admin` | Path: `id` | `200`: `{"message":"个人视图书签已删除"}`（本人或 `contract_admin` 可删除）<br>`403`: 越权删除他人书签；`404`: 不存在或目标为 `SHARED` 记录 | `contract_arch:delete_personal_layout` |
| `GET` | `/api/arch/topology/static` | `JWT` | *(已废弃/向后兼容)* Query: `view`, `subsystem_id?` | `200`: `{"view":string,"nodes":[],"edges":[]}`（旧版单子系统扁平拓扑，建议迁移至 `/api/arch/topology/graph`） | - |

#### 2.2.1 拓扑布局 JSON 载荷 Schema 与校验规则 (`F-04.3`, [`ADR-15`](../05-adr/15-scalable-topology-focus-and-layout-persistence-adr.md) §6)

| 类型 | 字段定义 | 校验规则 |
| :--- | :--- | :--- |
| `SavedNodePosition` | `{x: number, y: number, pinned?: boolean}` | `x / y` 必须为有限实数（拦截 `NaN / ±Inf`）；单层平铺下为当前聚焦层平面坐标（含内部子节点 ID 及外部传送门复合键 `${focusScope}::${extNodeId}`） |
| `node_positions` | `Record<nodeId, SavedNodePosition>` | 条目数 `<= 5000`；键非空且长度 `<= 128`（含 `::` 复合键） |
| `SavedExpandState` | `{level: int, overrides?: Record<nodeId, boolean>}` | 向后兼容保留：`level ∈ [0, 16]`，`overrides <= 5000`（`ADR-17` 单层下钻模式仅需保持反序列化兼容） |
| `SavedFilterState` | `{subsystem_ids?: string[], only_my_scope?: boolean, status?: "ALL" \| "ABNORMAL" \| "VIOLATION_ONLY", ego_node_id?: string, ego_hops?: 1 \| 2, hide_isolated?: boolean, hub_fold?: boolean}` | `subsystem_ids` 条目数 `<= 100`；枚举值严格白名单 |
| `SavedViewport` | `{x: number, y: number, zoom: number}` | 有限实数；`zoom ∈ [0.15, 2.0]` |
| `focus_scope` | `string` | 缺省规范化为 `"GLOBAL"`；必须匹配 `^(GLOBAL\|(sub\|grp\|pgrp\|proc)_[0-9]+\|ext_container\|undeployed_container)$`；`SHARED` 记录恒为 `"GLOBAL"` |
| `TopologyLayoutSummary` | `{id, scope, view, name, description, focus_scope, is_default, structure_version, revision, updated_at}` | 列表接口使用，不含任何大 JSON 载荷 |
| `TopologyLayoutDetail` | `TopologyLayoutSummary` + `{schema_version, node_positions, expand_state, filter_state, viewport, created_by, updated_by, created_at}` | 详情接口使用 |

- **请求体上限**：全部布局写接口经 `http.MaxBytesReader(1MB)`，超限返回 `413 {"error": "...", "code": "PAYLOAD_TOO_LARGE"}`；
- **防批量赋值**：Handler 仅绑定专用请求 DTO，`scope`、`owner_id`、`revision`、`created_by`、`updated_by` 一律由服务端决定；
- **审计**：全部写操作接入 `commonAudit`，仅记录摘要（`view`、`focus_scope`、`name`、坐标条目数、`structure_version`、`revision`），**不得**将 `node_positions` 等大 JSON 写入字段级 Diff；
- **前端降级**：深链 `topo_layout_id` 收到 `403 / 404` 时降级至团队基准并提示，不视为错误中断。

---

### 2.3 Protobuf 描述集 (`.pb`) 制品台账、依赖闭包与契约目录域 (`F-03`, `F-03.1`~`F-03.7`, `ADR-10`, `SC-02`)

> 跨集去重拓扑闭包解析、`CompileTrialPool` 预编译仲裁、停用反向依赖门禁与服务级聚合规则参见 [`04-control-plane-and-web-console.md` §2.1~§2.4 & §4.4](../02-design/04-control-plane-and-web-console.md)、[`05-database-schema.md` §3.4](../02-design/05-database-schema.md) 及 [`ADR-10`](../05-adr/10-enhanced-proto-schema-file-management-adr.md)。

| 方法 | 路由路径 | 守卫要求 | Query / Body 核心参数 | 响应 JSON 结构与状态码 | `AuditAction` (`module:action`) |
| :---: | :--- | :---: | :--- | :--- | :--- |
| `GET` | `/api/proto-schemas` | `JWT` | Query: `latest_only?` (`bool`，`true` 时按 `name` 折叠聚合返回生效版本或最新版本), `name?`, `category?` (`BASE_LIB` \| `BUSINESS` \| `GATEWAY`), `source_type?` (`UPLOAD_PB` \| `ONLINE_COMPILE` \| `GIT_SYNC` \| `GIT_MR_AUTO`), `git_repo_id?` (`uint64`), `source_bundle_id?` (`uint64`), `active_only?`, `search?` (参数化匹配 `name/version_tag/file_name/proto_files/service_name/source_commit_sha`), `sort_by?` (白名单: `updated_at\|created_at\|name\|file_size\|operation_count`), `sort_dir?` (`asc\|desc`), `page?, page_size?` | `200`: 标准分页 `items: []ProtoSchemaLedgerItemDTO`（永不透出 `descriptor_bytes`；含 `source_type, git_repo_id?, source_bundle_id?, source_commit_sha?, source_mr_iid?`；服务端 `O(1)` 批量富化 `proto_file_count, service_count, claimed_service_count, claimed_ratio, version_count, latest_version, active_version, created_by_name, resolved_dependencies`）<br>`400`: 非法 `category`、`source_type` 或非白名单 `sort_by` | - |
| `GET` | `/api/proto-schemas/dependencies-graph` | `JWT` | Query: `active_only?` (`bool`，默认 `true`) | `200`: `{pool_summary: {active_schema_count, active_base_lib_count, active_service_count, active_operation_count, claimed_service_count, orphan_service_count, claimed_ratio}, nodes: []ProtoSchemaSummaryNode, edges: [{from_schema_id, to_schema_id, matched_protos: string[]}]}` | - |
| `GET` | `/api/proto-schemas/:id/download` | `JWT` | Path: `id` | `200`: `application/octet-stream` 二进制流（原始无损 `.pb`，强制响应头 `Content-Disposition: attachment; filename="<sanitized>"`, `X-Content-Type-Options: nosniff`, `Cache-Control: no-store`）<br>`404`: 描述集不存在 | - |
| `GET` | `/api/proto-schemas/:id/summary` | `JWT` | Path: `id` | `200`: `{schema: ProtoSchemaLedgerItemDTO, proto_files: string[], external_imports: string[], resolved_dependencies: []ResolvedSchemaDependencyDTO, dependents: []ResolvedSchemaDependencyDTO, versions: []ProtoSchema, services_summary: []ServiceSummaryItem, claimed_ratio: number}`<br>`404`: 描述集不存在 | - |
| `POST` | `/api/proto-schemas` | `AdminOnly` | `multipart/form-data`: `file` (必填 `.pb/.bin/.desc/.protoset` 二进制 `<=16MB`), `name`, `category?` (`BASE_LIB\|BUSINESS\|GATEWAY`，默认 `BUSINESS`), `version_tag?`, `description?`, `auto_activate?` (`bool`), `allow_breaking?` (`bool`), `breaking_reason?` (`string`) | `201`: `{schema: ProtoSchema, operations: []ProtoOperation, inherited_ignore_op_count: int, breaking_warnings?: []BreakingRuleViolation}`（咨询锁递增 `version`，仅提取自有文件 `Operation`，支持 `0` Service `BASE_LIB`，同名 `version>1` 自动向前继承 `diff_ignore_paths`）<br>`400`: 文件 `>16MB`、扩展名非法、`FileDescriptorSet` 损坏、缺失外部依赖（`missing_imports`）或 `allow_breaking=true` 但 `breaking_reason` `<8` 字符；`403`: 非管理员；`409`: `auto_activate=true` 时方法冲突（`conflicts`）、前置依赖未激活（`broken_dependents`）或检出未豁免 AST 破坏性变更（`BREAKING_CHANGE_DETECTED`：返回 `breaking_rules` + `affected_dependents`，F-26） | `contract_schema:upload` |
| `POST` | `/api/proto-schemas/compile` | `AdminOnly` | Body: `{name: string, category?: "BASE_LIB"\|"BUSINESS"\|"GATEWAY" (默认 "BUSINESS"), version_tag?: string, description?: string, include_dirs?: string[] (默认 ["."]), entry_files?: string[], files: [{path: string, content: string}] (总源码 <=16MB), auto_activate?: bool, allow_breaking?: bool, breaking_reason?: string}` | `201`: `{schema: ProtoSchema, operations: []ProtoOperation, compiled_files: string[], resolved_dependencies: []ResolvedSchemaDependencyDTO, doc_symbol_count: int, inherited_ignore_op_count: int, breaking_warnings?: []BreakingRuleViolation}`（经 `protocompile` + `SourceInfoStandard`（自有 `.proto` 完整保留 `SourceCodeInfo`，外部导入 `.proto` 剥离 `SourceCodeInfo` 以控体积，且提取 `Service` 跳过全部 `external_imports`）与四级虚拟 `Resolver` 在线编译源码产出无损 `.pb`，写入 `source_type="ONLINE_COMPILE"` 并同步提取 `ProtoDocSymbol` 活体文档索引）<br>`400`: `COMPILE_SYNTAX_ERROR`（含精确 `file/line/column`）、`PATH_TRAVERSAL_DENIED`（路径含 `..`/`/`/`\0`）、`MISSING_IMPORTS`、总源码 `>16MB` 或 `allow_breaking=true` 缺合法 `breaking_reason`；`403`: 非管理员；`409`: 方法冲突、依赖未激活或未豁免 `BREAKING_CHANGE_DETECTED` | `contract_schema:compile` |
| `PATCH` | `/api/proto-schemas/:id` | `AdminOnly` | Path: `id`；Body: `{category?: "BASE_LIB"\|"BUSINESS"\|"GATEWAY", version_tag?: string, description?: string}` | `200`: `ProtoSchema`（更新非二进制治理元数据）<br>`400`: `category` 枚举非法；`403`: 非管理员；`404`: 不存在 | `contract_schema:update` |
| `POST` | `/api/proto-schemas/:id/activate` | `AdminOnly` | Path: `id`；Body (可选): `{allow_breaking?: bool, breaking_reason?: string}`（咨询锁事务内执行：**① F-26 同名生效版 AST 破坏性比对 ➔ ② 方法唯一性校验 ➔ ③ `CompileTrialPool` 联合预编译干跑**，原子替换同名旧版并重载 `CompiledRegistry`） | `200`: `{schema: ProtoSchema, activated_operations: int, forced_breaking?: bool}`（若 `allow_breaking=true` 放行则强制写入 `P1` 级高危审计）<br>`400`: `allow_breaking=true` 但未填合法 `breaking_reason`；`403/404`；`409`: 检出 AST 破坏性改动（`code: "BREAKING_CHANGE_DETECTED"`, `breaking_rules`, `affected_dependents`）、与其他生效描述集存在 `(service_name, operation)` 冲突（`conflicts`）或破坏下游依赖闭包（`broken_dependents`） | `contract_schema:activate` |
| `POST` | `/api/proto-schemas/:id/deactivate` | `AdminOnly` | Path: `id`（将当前生效描述集停用移出全局生效池；前置通过 `CompileTrialPool` 执行反向依赖保护校验） | `200`: `{schema: ProtoSchema, deactivated_operations: int}`<br>`403/404`；`409`: 该版本本来未生效，或当前正被其他已生效描述集依赖而不可停用（返回 `broken_dependents: []BrokenDependentItemDTO`） | `contract_schema:deactivate` |
| `POST` | `/api/proto-schemas/batch-activate` | `AdminOnly` | Body: `{"schema_ids": uint64[], "allow_breaking"?: bool, "breaking_reason"?: string}`（`1..100` 个 ID，支持基础库与多个业务包一次性联合 AST 防腐校验并原子激活入池） | `200`: `{activated_schemas: []ProtoSchema, total_active_operations: int, forced_breaking?: bool}`<br>`400`: 列表为空、超 `100` 个、包含同名多版本或 `allow_breaking=true` 缺少 `breaking_reason`；`403`: 非管理员；`404`: 含不存在 ID；`409`: 候选生效池存在 AST 破坏性改动（`breaking_rules` + `affected_dependents`）、方法冲突（`conflicts`）或依赖闭包不自洽（`broken_dependents`），全批次原子回滚 | `contract_schema:batch_activate` |
| `DELETE` | `/api/proto-schemas/:id` | `AdminOnly` | Path: `id` | `200`: `{"message":"描述集版本已删除"}`<br>`403/404`；`409`: 当前处于 `is_active = true` 生效态禁止直接删除（须先调用 `deactivate` 或切换版本） | `contract_schema:delete` |
| `GET` | `/api/proto-services` | `JWT` | Query: `schema_id?`, `active_only?` (默认 `true`), `category?`, `claimed_status?` (`ALL\|CLAIMED\|UNCLAIMED`), `service_name?`, `search?` (跨层匹配 `service_name/proto_file/operation/req_msg/rsp_msg`), `page?, page_size?` | `200`: 标准分页 `items: []ServiceContractGroupDTO`（按 `service_name` 粒度分页，保证同一服务下全部 `operations` 完整不跨页割裂，附带 `sourceSchema` 与 `claimedByModule`） | - |
| `GET` | `/api/proto-operations` | `JWT` | *(保留兼容)* Query: `schema_id?, active_only?, service_name?, operation?, search?, page?, page_size?` | `200`: 标准分页 `items: []ProtoOperation`（扁平方法列表查询） | - |
| `GET` | `/api/proto-operations/:id/schema-tree` | `JWT` | Path: `id` | `200`: `OperationSchemaTreeDTO`（基于联合类型池或历史版本动态回退闭包反射的完整 `reqMessage` 与 `rspMessage` 字段字典树、类型、Tag 及注释）<br>`404`: 方法不存在或对应 Message 定义丢失 | - |
| `PUT` | `/api/proto-operations/:id/ignore-paths` | `AdminOnly` | Path: `id`；Body: `{"diff_ignore_paths": string[]}` | `200`: `ProtoOperation`（更新方法级专属回归对比忽略字段清单并重载注册表）<br>`400`: 路径格式非法；`403`: 非管理员；`404`: 方法不存在 | `contract_schema:update_op_ignores` |

---

### 2.4 多环境公私域 Agent 纳管、排他租约、1:1 架构进程挂载与 eBPF 预挂待命域 (`F-02`, `F-06`, `F-08`, `F-09`, `F-15.5`, `SC-03`)

> 租约状态机、SSRF 防护、`1 台 Agent = 1 套独立环境` 的 `1:1` 架构进程挂载继承以及 eBPF 预挂待命与三态代理（`PASSTHROUGH / CAPTURING / REPLAY_MOCK`）机制参见 [`01-system-architecture.md` §3 & §4](../02-design/01-system-architecture.md)、[`03-architecture-elements-and-topology.md` §3](../02-design/03-architecture-elements-and-topology.md) 及 [`05-database-schema.md` §3.3](../02-design/05-database-schema.md)。

| 方法 | 路由路径 | 守卫要求 | Query / Body 核心参数 | 响应 JSON 结构与状态码 | `AuditAction` (`module:action`) |
| :---: | :--- | :---: | :--- | :--- | :--- |
| `GET` | `/api/agents` | `ScopeReadGuard` | Query: `scope?` (`SHARED` \| `PRIVATE`), `status?` (`ONLINE` \| `OFFLINE`), `lease_state?` (`IDLE` \| `LEASED`), `search?`, `page?`, `page_size?` | `200`: 标准分页 `items: []Agent`（含 `fallback_agent_id`、`mounts_revision`、`expected_armed_digest`、`armed_digest` 与挂载七态就绪摘要；普通用户仅返回 `SHARED` 与本人 `PRIVATE`；`contract_admin` 可穿透查看全量） | - |
| `GET` | `/api/agents/:id` | `ScopeReadGuard` | Path: `id` | `200`: `{agent: Agent, processes: []Process}`（按 `effective_listen_port ASC, id ASC` 排序，完整预加载 `arch_process.group`、`arch_process.modules` 并调用 `FillFromArchProcess()` 填充 `code/name/group_name/listen_port/cmd_pattern/has_override` 及统一七态就绪快照列；数据库查询失败显式返 `500`）<br>`403`: 普通用户访问他人 `PRIVATE` Agent；`404`: 不存在 | - |
| `POST` | `/api/agents` | `ScopeWriteGuard` | Body: `{name, endpoint, scope: "SHARED"\|"PRIVATE", fallback_agent_id?: uint64\|null, claim_code?, description?}` | `201`: `Agent`（同步完成首次 `/agent/v1/handshake` 能力与版本校验）<br>`400`: SSRF 拦截（回环/云元数据/非法端口）、`fallback_agent_id` 指向非 `SHARED` Agent 或主版本 `!= "1.0"`；`403`: 普通用户尝试创建 `SHARED` Agent 或 Agent 拒绝握手（检查主控来源及可选认领码）；`409`: `name` 或 `endpoint` 重复 | `contract_agent:create` |
| `PUT` | `/api/agents/:id` | `ScopeWriteGuard` | Body: `{name, endpoint, fallback_agent_id?: uint64\|null, claim_code?, description?}` | `200`: `Agent`（修改 `fallback_agent_id` 后自动重算下游规格并刷新预挂摘要）<br>`400`: `fallback_agent_id` 指向自身或 `PRIVATE` Agent；`403/404`；`409`: 名称/地址冲突或当前持有活跃租约禁止修改端点 | `contract_agent:update` |
| `DELETE` | `/api/agents/:id` | `ScopeWriteGuard` | Path: `id` | `200`: `{"message":"Agent 已移除"}`<br>`403/404`；`409`: 仍挂载 `Process` 或持有活跃租约 (`lease_type != ''`) | `contract_agent:delete` |
| `POST` | `/api/agents/:id/handshake` | `ScopeReadGuard` | Path: `id`（立即触发探活、双向租约对账及 Single-Flight `ArmedDigest` 自动补挂对账；含 `csg_endpoints` 与 `transport_drivers`） | `200`: `{agent: Agent, handshake: HandshakeResp}`<br>`403/404`；`503`: Agent 离线或连接超时 | - |
| `GET` | `/api/agents/:id/discover-processes` | `ScopeReadGuard` | Path: `id`（`SHARED` Agent 仅 `AdminOnly` 可调用；`PRIVATE` 仅本人或管理员可调用；调用 Agent `/agent/v1/processes/discover` 融合 `/proc` + L1 `rpcmon` + L2 `csgdlink.Sub` 扫描识别本机进程、纯客户端与 `dophi_mesh://` 进程，过滤跨板 LDC 实例） | `200`: `{"items": []DiscoveredProcess}`（含 `pid, uid, listen_port, cmdline, exe_name, csg_dataplane, csg_services, csg_subscriptions`）<br>`403/404/503` | - |
| `GET` | `/api/agents/:id/environments` | `ScopeReadGuard` | Path: `id`；Query: `arch_process_id?` (`uint64`)（**ADR-37 P1 G-7 / P2 体验增强**：经主控代理聚合 Agent 实时 `csg_endpoints`、DB 已挂载进程及环境健康与漂移状态，禁止前端直连 Agent；离线或 CSG 不可达时优雅降级返回 `live_reachable=false`） | `200`: `{agent_id, agent_name, agent_scope, live_reachable, warning?, environments: [{csg_endpoint, user_id_label?, tenant_root?, dophi_pid?, source?, display_label, mounted_count, health_status ("HEALTHY"\|"DRIFTED"\|"DEGRADED"\|"OFFLINE"), ready_process_count, stale_process_count, drift_count, last_drift_at?, mounted_processes: [{process_id, arch_process_id, arch_process_name, listen_port, listen_ip, advertise_ip, probe_status, enroll_source}]}], recent_drift_events: []AgentEnvDriftEventDTO}`<br>`403`: 普通用户访问他人 `PRIVATE` Agent；`404`: Agent 不存在 | - |
| `GET` | `/api/agents/:id/drift-events` | `ScopeReadGuard` | Path: `id`；Query: `csg_endpoint?` (`string`), `limit?` (`int`, 默认 `20`, 上限 `100`)（**ADR-37 P2**：聚合返回指定 Agent/环境近期拨号目标自动适配/漂移拦截事件 (`ReplayTask`) 与进程失联告警 (`Process`)，供绑定工作台展示及一键跳转到发现工作台重新发现） | `200`: `{agent_id, agent_name, csg_endpoint?, total, events: [{event_id, event_type ("DIAL_TARGET_ADAPTED"\|"DIAL_TARGET_DRIFT"\|"PROCESS_STALE"), csg_endpoint, task_id?, task_no?, process_id?, process_name?, registered_dial_addr?, resolved_dial_addr?, resolve_source?, resolved_pid?, trigger_source?, message, occurred_at}]}`<br>`400`: `agent_id` 或 `limit` 非法；`403`: 普通用户访问他人 `PRIVATE` Agent；`404`: Agent 不存在 | - |
| `GET` | `/api/agents/:id/csg/topology` | `ScopeReadGuard` | Path: `id`；Query: `csg_addr?`, `enrich_dlink?` (`bool`, 默认 `true`)（拉取 Agent 实时 CSG 全量 `Ports / Servers / Clients` 快照，区分本机 vs 跨板 LDC，并与控制面架构 SSOT 执行 `PROVIDE`/`DEPEND` 三态对账，普通用户禁查他人 `PRIVATE` Agent） | `200`: `CSGTopologyReconcileDTO`（含 `csg_addr, user_id, discovery_mode, server_num, client_num, local_server_count, remote_ldc_server_count, ports, servers[{reconcile_state, ssot_module_id, suggested_proto_service, is_remote_ldc, ...}], clients[{reconcile_state, is_remote_ldc, provider_procs, ...}]`）<br>`400`: `csg_addr` 格式非法；`403`: 访问他人 `PRIVATE` Agent；`404`: Agent 不存在；`503`: Agent 离线或 CSG 探测超时 | - |
| `POST` | `/api/agents/:id/csg/import-blueprint` | `AdminOnly` | *(M30b 标记废弃，M31 下线)* Path: `id`；Body: 同旧版 `{csg_addr?, subsystem_id?, default_group_code?, processes}`（M30b 起内部委托至 §2.10 `discovery/enroll` 统一数据库事务服务，不再新建逻辑占位 `Module` 并附响应头 `Deprecation: true`；M31 移除路由） | `201`: `{deprecated: true, created_processes: int, created_services: int, created_dependencies: int, skipped_items: []{kind, name, reason}, imported_processes: []ArchProcess}`<br>`400/403/404/409/422` | `contract_arch:import_csg_blueprint` |
| `PUT` | `/api/agents/:id/process-mounts` | `ScopeWriteGuard` | Path: `id`；Body: `{expected_revision?: uint64, mounts: [{arch_process_id: uint64, csg_endpoint?: string, listen_ip?: string, probe_desired_state?: "ARMED"\|"DISARMED", override_listen_port?: uint16\|null, override_cmd_pattern?: string\|null, advertise_ip?: string, extra_downstreams?: string[], description?: string}]}`（批量全量同步该环境 Agent 按 `(arch_process_id, csg_endpoint)` 划分的多租户架构进程挂载清单） | `200`: `{items: []Process, mounts_revision: uint64, expected_armed_digest: string, armed_digest: string, diagnostics: []ProcessDiagStatus}`（单个数据库事务校验 `expected_revision` 乐观锁、`UNIQUE(agent_id, csg_endpoint, arch_process_id)` 与 `UNIQUE(agent_id, csg_endpoint, effective_listen_port)` 互斥，递增 `mounts_revision`；在线且 `IDLE` 时 Single-Flight 下发 `/agent/v1/monitors/arm`）<br>`400`: 端口越界、`re:` 正则非法或同环境下含重复 `arch_process_id`；`403`: 无写权限；`404`: Agent/`ArchProcess` 不存在；`409`: `expected_revision` 版本过期（`MOUNT_REVISION_CONFLICT`）、同环境非零端口冲突或所属 Agent 处于活跃租约中 | `contract_agent:sync_mounts` |
| `POST` | `/api/agents/:id/probes/diagnose` | `ScopeReadGuard` | Path: `id`（立即向在线 Agent 请求已挂载架构进程的 PID/存量长连接就绪体检，刷新 DB 快照并推送 `agent.probes_updated`） | `200`: `{armed_digest: string, diagnostics: []ProcessDiagStatus}`<br>`403/404`；`503`: Agent 离线 | - |
| `POST` | `/api/agents/:id/probes/arm-all` | `ScopeWriteGuard` | Path: `id`；Body: `{group_id?: uint64, include_discovered?: bool (默认 false)}`（整机或按 `ArchProcessGroup` 批量设为 `ARMED`，默认仅作用于 `enroll_source='MANUAL'` 进程，仅当显式传 `include_discovered: true` 时一并纳管 `DISCOVERY` 观测进程，重置退避并同步 Agent 预挂） | `200`: `{mounts_revision: uint64, armed_digest: string, diagnostics: []ProcessDiagStatus}`<br>`403/404`；`409`: Agent 当前持有活跃录制/重放租约 | `contract_agent:toggle_probe` |
| `POST` | `/api/agents/:id/probes/disarm-all` | `ScopeWriteGuard` | Path: `id`；Body: `{group_id?: uint64, force?: bool}`（整机或按 `ArchProcessGroup` 批量设为 `DISARMED` 手动卸挂；`force=true` 允许当前持锁人或管理员紧急中止活跃任务并立即卸挂） | `200`: `{mounts_revision: uint64, armed_digest: string, diagnostics: []ProcessDiagStatus}`<br>`403`: 无权限或非持锁人/管理员尝试 `force`；`404`；`409`: Agent 持有活跃租约且未显式指定 `force=true` | `contract_agent:toggle_probe` |
| `POST` | `/api/agents/:id/lease/force-unlock` | `AdminOnly` | Path: `id`；Body: `{reason: string}`（强制清空 DB 租约、终止关联未决任务并调用 Agent `/agent/v1/purge`；随后下一次心跳将按 `probe_desired_state` 自动恢复 `ARMED` 待命） | `200`: `{"message":"排他租约已强制释放","agent":Agent}`<br>`400`: `reason` 为空；`403`: 非管理员；`404`: 不存在 | `contract_agent:force_unlock_lease` |
| `GET` | `/api/processes` | `ScopeReadGuard` | Query: `agent_id?, csg_endpoint?, scope?, arch_process_id?, group_id?, module_id?, probe_status?, search?, page?, page_size?` | `200`: 标准分页 `items: []Process`（预加载 `agent`、`arch_process.group`、`arch_process.modules`、有效端口/IP/`csg_endpoint`/命令/七态预挂就绪状态及派生 `module_ids: []uint64`）<br>`400`: `arch_process_id` 非法 | - |
| `POST` | `/api/processes` | `ScopeWriteGuard` | Body: `{agent_id, arch_process_id, csg_endpoint?, listen_ip?, probe_desired_state?: "ARMED"\|"DISARMED", override_listen_port?: uint16\|null, override_cmd_pattern?: string\|null, advertise_ip?, extra_downstreams?: string[], description?}`（单条挂载架构标准进程，支持同机按 `csg_endpoint` 隔离挂载同一 `ArchProcess`） | `201`: `Process`（递增 `mounts_revision`，在线空闲 Agent 自动触发 `/agent/v1/monitors/arm` 预挂）<br>`400`: 端口越界或 `re:` 正则非法；`403`: 无写权限；`404`: Agent/`ArchProcess` 不存在；`409`: 该 Agent 同 `csg_endpoint` 内已挂载同一 `arch_process_id`、同环境非零 `effective_listen_port` 冲突或所属 Agent 处于活跃租约中 | `contract_agent:create` |
| `PUT` | `/api/processes/:id` | `ScopeWriteGuard` | Body: `{csg_endpoint?, listen_ip?, override_listen_port?: uint16\|null, override_cmd_pattern?: string\|null, advertise_ip?, extra_downstreams?: string[], description?}`（更新本机差异化覆盖项，传 `null` 恢复继承 `ArchProcess` 默认值） | `200`: `Process`（重算 `effective_listen_port`、递增 `mounts_revision` 并在空闲在线态自动刷新 `/agent/v1/monitors/arm`）<br>`400/403/404`；`409`: 同 Agent 同 `csg_endpoint` 非零有效端口或架构进程冲突或所属 Agent 处于活跃租约中 | `contract_agent:update` |
| `POST` | `/api/processes/:id/arm` | `ScopeWriteGuard` | Path: `id`（将单挂载实例设为 `probe_desired_state = "ARMED"` 并同步 Agent 预挂） | `200`: `{process: Process, diagnostic?: ProcessDiagStatus}`<br>`403/404`；`409`: 所属 Agent 持有活跃租约 | `contract_agent:toggle_probe` |
| `POST` | `/api/processes/:id/disarm` | `ScopeWriteGuard` | Path: `id`；Body: `{force?: bool}`（将单挂载实例设为 `probe_desired_state = "DISARMED"`；若该进程未参与当前活跃会话可直接卸挂，若正参与活跃作业则支持持锁人或管理员传 `force=true` 紧急卸挂） | `200`: `{process: Process}`<br>`403/404`；`409`: 该进程正参与活跃录制/重放且未传 `force=true` | `contract_agent:toggle_probe` |
| `DELETE` | `/api/processes/:id` | `ScopeWriteGuard` | Path: `id`（解除该环境 Agent 对标准架构进程的挂载并同步卸挂探针；历史会话由 `process_snapshots` 快照保底，历史 `ReplayTask` 外键自动 `SET NULL`） | `200`: `{"message":"进程挂载已移除"}`<br>`403/404`；`409`: 所属 Agent 当前持有涉及该进程的活跃排他租约 | `contract_agent:delete` |

---

### 2.5 多进程协同录制、架构一致性八分类验证、调用树与报文解剖域 (`F-05`, `F-05.1`, `F-10`, `F-11`, `F-15.2`, `F-15.4`, `F-15.6`, `SC-04`~`SC-06`, `SC-12`)

> 录制编排、`endpoint_snapshots` 端点字典固化、发起序 `SeqNo`、DOTR 调用树组装、跨跳缝合、参数/实体血缘与四段解剖 DTO 参见 [`02-data-plane-and-cros-rpc-engine.md` §2](../02-design/02-data-plane-and-cros-rpc-engine.md)、[`03-architecture-elements-and-topology.md` §5](../02-design/03-architecture-elements-and-topology.md) 及 [`04-control-plane-and-web-console.md` §1.2, §1.5, §4.3 & §4.6](../02-design/04-control-plane-and-web-console.md)。

| 方法 | 路由路径 | 守卫要求 | Query / Body 核心参数 | 响应 JSON 结构与状态码 | `AuditAction` (`module:action`) |
| :---: | :--- | :---: | :--- | :--- | :--- |
| `GET` | `/api/recording-sessions` | `ScopeReadGuard` | Query: `scope?` (`SHARED` \| `PRIVATE`), `status?`, `process_id?`, `search?`, `page?, page_size?` | `200`: 标准分页 `items: []RecordingSession` | - |
| `GET` | `/api/recording-sessions/:id` | `ScopeReadGuard` | Path: `id` | `200`: `RecordingSession`（含 `process_snapshots`、`endpoint_snapshots`、`csg_snapshots`、`process_diagnostics` 与 `leased_agent_ids`）<br>`403`: 访问他人 `PRIVATE` 批次；`404`: 不存在 | - |
| `POST` | `/api/recording-sessions` | `JWT` | Body: `{name, scope: "SHARED"\|"PRIVATE", target_process_ids: uint64[], max_duration_sec?: int, max_frames?: int, max_frame_bytes?: int, description?}` | `201`: `RecordingSession`（固化 `process_snapshots`、`endpoint_snapshots` 与首版 `csg_snapshots`（若启用 CSG 发现），原子升序锁定 Agent 租约，下发 `/monitors/sync` 开启 `EgressProxy` `CAPTURING` + `csgdlink.Observer` 旁路采集 `"DLNK"` (`0x08 EVENT_CSG_OBSERVATION`) 与入站钩子，已 `ARMED` 进程 `0ms` 零重启开录，`DISARMED` 自动兜底临时挂载）<br>`400`: 进程列表为空或 Agent 离线/无 eBPF 权限；`403`: 普通用户选择他人 `PRIVATE` Agent 进程；`409`: 任一目标 Agent 已被其他任务租用 | `contract_record:start_session` |
| `POST` | `/api/recording-sessions/:id/stop` | `ScopeWriteGuard` | Path: `id`（按批次权限，`SHARED` 允许本产品上下文的登录用户操作，`PRIVATE` 限本人或管理员） | `200`: `RecordingSession`（下发 `/monitors/:sessionId/stop`：先卸载入站读写钩子 -> `200ms` 在途应答排空 -> 将 `EgressProxy` 拨回 `PASSTHROUGH` 纯透传待命且**不断开既有业务 TCP 长连接** -> 等待 `EVENT_SESSION_DRAINED`、执行离线归属对账（含多实现契约按 `endpoint_snapshots` 目的进程消歧与 `dst_contract_id` 回填）并释放全部 Agent 排他租约）<br>`403/404`；`409` 表示已结束或需要确认共享操作 | `contract_record:stop_session` |
| `DELETE` | `/api/recording-sessions/:id/processes/:processId` | `ScopeWriteGuard` | Path: `id, processId`（录制中移除某进程，批次权限与跨人确认同停止录制） | `200`: `{"message":"进程监控已移除","session":RecordingSession}`<br>`403/404/409` | `contract_record:remove_recording_process` |
| `PATCH` | `/api/recording-sessions/:id/publish` | `ScopeWriteGuard` | Path: `id`（将本人合格的 `PRIVATE` 录制批次发布为团队 `SHARED` 素材） | `200`: `RecordingSession`（`scope` 更新为 `"SHARED"`）<br>`400`: 批次未完成；`403/404` | `contract_record:publish_session` |
| `DELETE` | `/api/recording-sessions/:id` | `ScopeWriteGuard` | Path: `id`（`PRIVATE` 创建人或管理员可删；`SHARED` 仅管理员可删） | `200`: `{"message":"录制批次已删除"}`<br>`403/404`；`409`: 正在录制中或仍被 `ReplayTask` 引用 | `contract_record:delete_session` |
| `GET` | `/api/recording-sessions/:id/consistency-report` | `ScopeReadGuard` | Path: `id`；Query: `refresh?` (`bool`) | `200`: `ConsistencyReportDTO`（含 `VERIFIED / OUTBOUND_VERIFIED / VIOLATION / UNCOVERED / NOT_MONITORED / NOT_OBSERVABLE / UNATTRIBUTED / IMPL_UNRESOLVED` **八分类**统计、新增 `impl_unresolved_count: int` 与携带 `contract_id?: uint64, impl_key?: string` 的边列表，见 [`03-architecture-elements-and-topology.md` §5.3](../02-design/03-architecture-elements-and-topology.md)）<br>`403/404` | - |
| `GET` | `/api/recording-sessions/:id/call-chains` | `ScopeReadGuard` | Path: `id`；Query: `process_id?, subsystem_id?, module_id?, contract_id?, direction?, exchange_type?, service_name?, operation?, sno?, trace_id?, entity_key?, has_error?` (`bool`), `is_replayable?, keyword?, page?, page_size?`（选项 `15/25/50/100`，默认 `25`） | `200`: `{items: []CallChainGroupDTO, total, page, page_size, entity_chains: []EntityLifecycleChainDTO}`（`/call-chains` 默认主视图：基于 DOTR `TraceKey` + 时间窗兜底构建多级因果调用树、跨进程 `EGRESS ⇔ INGRESS` 缝合、兄弟 `串行/并发/补偿` 分类与内联甘特瀑布坐标；**严格按根调用分页，保证同一调用链父子节点绝不跨页割裂**；命中深层子调用过滤时完整保留祖先链；轻量列投影不加载 `raw_*_packet` 与大体积 `payload_json`）<br>`400`: 参数非法；`403`: 访问他人 `PRIVATE` 批次；`404`: 批次不存在 | - |
| `GET` | `/api/recording-sessions/:id/call-chains/:rootRecordId/sequence` | `ScopeReadGuard` | Path: `id, rootRecordId`；Query: `replay_task_id?`（可选叠加指定重放任务结果，须同时通过该任务 `ScopeReadGuard`） | `200`: `CallChainSequenceDTO`（含参与者泳道 `participants`、按发起序交互边 `steps`、V03/V04 三段耗时拆解、单条调用链内 `payload_json` 参数传递血缘边 `parameter_lineages` 及可选重放 `SCOPED_HIT / MOCK_MISS / FAILED` 叠加图层）<br>`403/404` | - |
| `GET` | `/api/rpc-records` | `ScopeReadGuard` | Query: `session_id` (必填或按可见批次过滤), `scope?, subsystem_id?, module_id?, contract_id?, process_id?, direction?, exchange_type?, service_name?, operation?, sno?, trace_id?, has_error?` (`bool`, 过滤 `status_code != 0 OR exchange_type = 'REQ_ONLY' OR biz_error = true`), `keyword?, is_replayable?, sort_dir?` (`asc`\|`desc`, 默认 `asc`), `page?, page_size?` | `200`: 标准分页 `items: []RpcRecordSummary`（**默认严格按请求发起时刻 `req_captured_at_ns ASC, seq_no ASC, id ASC` 排序**，完整水合 `src_module_name / dst_module_name / dst_contract_id / impl_key / process_name / arch_process_id / arch_process_name / peer_proc_name / conn_index / biz_error`，不加载 `raw_req_packet` / `raw_rsp_packet` `bytea` 列）<br>`400`: 筛选参数非法；`403`: `session_id` 为他人 `PRIVATE` 素材 | - |
| `GET` | `/api/rpc-records/:id/anatomy` | `ScopeReadGuard` | Path: `id`；Query: `session_id?` | `200`: `PacketAnatomyDrawerDTO`（含 `reqSide` 与 `rspSide` 四段完整解剖：24B 公共头位图、会话头与 V03/V04 三段耗时 `networkAndFramingUs / queueWaitUs / serverExecUs`、扩展头 Trace、Protobuf JSON 与 16B 对齐 Raw Hex，见 [`04-control-plane-and-web-console.md` §4.3](../02-design/04-control-plane-and-web-console.md)）<br>`403/404` | - |
| `GET` | `/api/rpc-records/:id/replay-closure` | `ScopeReadGuard` | Path: `id`（目标可重放 `INGRESS` 记录 ID） | `200`: `ReplayClosurePreviewDTO`（返回该入口请求绑定的专属下游 `scoped_egress_mocks` 闭包清单（含多实现契约 `dst_tag`）、跨调用链有状态实体前置依赖链 `prerequisite_chain` 及一键串行连带回放推荐 `recommended_record_ids`）<br>`400`: 非 `INGRESS` 记录；`403`: 他人 `PRIVATE` 素材；`404`: 不存在 | - |
| `POST` | `/api/rpc-records/:id/redecode` | `ScopeReadGuard` | Path: `id`（使用当前生效 `.pb` 版本按需重解码单条往返记录，F-03.4） | `200`: `PacketAnatomyDrawerDTO`<br>`400`: 无匹配生效 `.pb`；`403/404` | - |

---

### 2.6 跨 Agent 同构离线重放与双层回归 Diff 域 (`F-12`~`F-14`, `SC-07`, `SC-08`, `SC-12`)

> 同构进程校验（含多实现契约按源进程快照实现模块校验）、二进制 Mock 自愈（含 `@dst_tag` 多实现隔离）与双层 Diff 算法参见 [`02-data-plane-and-cros-rpc-engine.md` §3](../02-design/02-data-plane-and-cros-rpc-engine.md)、[`03-architecture-elements-and-topology.md` §3.3](../02-design/03-architecture-elements-and-topology.md) 及 [`04-control-plane-and-web-console.md` §1.3 & §3](../02-design/04-control-plane-and-web-console.md)。

| 方法 | 路由路径 | 守卫要求 | Query / Body 核心参数 | 响应 JSON 结构与状态码 | `AuditAction` (`module:action`) |
| :---: | :--- | :---: | :--- | :--- | :--- |
| `GET` | `/api/replay-tasks/preflight` | `ScopeReadGuard` | Query: `session_id`（必填 `uint64`）, `source_process_id?` (`uint64`), `target_process_id?` (`uint64`)（校验所属产品及 `PRIVATE` 录制批次所有权） | `200`: `ReplayPreflightResp`（含 `session_id`, `has_high_risk`, `warnings: []ReplayPreflightWarning`（`code: "FILTERED_SYNC_EGRESS" \| "STATIC_DEP_FILTERED_BY_NOISE"`, `severity: "HIGH" \| "MEDIUM"`, `service_name`, `operation?`, `count?`, `message`）, `filtered_sync_egress: []FilteredNoiseEntry`, `infra_mock_count`, `stateful_replay_note`）<br>`400`: 缺少或无效 `session_id`；`403`: 他人 `PRIVATE` 批次；`404`: 批次不存在 | - |
| `GET` | `/api/replay-tasks` | `ScopeReadGuard` | Query: `session_id?, golden_suite_id?, trigger_source?` (`MANUAL\|SINGLE_DEBUG\|GOLDEN_SUITE\|CI_GATE`), `arch_process_id?, target_process_id?, agent_id?, resolved_csg_endpoint?, resolve_source?` (`EXPLICIT\|CSG_SUB\|L1_SCAN\|DB_CACHE`), `lifecycle_state?, result_status?, page?, page_size?` | `200`: 标准分页 `items: []ReplayTask`（非管理员可见条件 `owner_id = ? OR trigger_source = 'CI_GATE'`；含 D5 提升列 `resolved_csg_endpoint`, `resolve_source`, `resolved_dial_addr`, `resolved_transport`, `resolved_pid`, `registered_dial_addr`, `dial_target_adapted` 及派生汇总计数）<br>`400`: 非法 `trigger_source` | - |
| `GET` | `/api/replay-tasks/:id` | `ScopeReadGuard` | Path: `id` | `200`: `ReplayTask`（`CI_GATE` 任务对全部已认证用户只读可见；含 `csg_strategy`、D5 解析快照提升列、汇总与派生 5 态计数、`violation_count`、`observed_egress_calls`、`csg_sandbox_report` 与 `mock_events`）<br>`403/404` | - |
| `POST` | `/api/replay-tasks` | `JWT` | Body: `{name, session_id, source_process_id, target_process_id, selected_record_ids: uint64[], csg_strategy?: "PASSTHROUGH"\|"CLIENT_INJECT"\|"PUB_STUB"\|"MOCK_SERVER" (默认 "PASSTHROUGH"), csg_addr?: string, explicit_dial_addr?: string, strict_dial_target?: bool, trigger_source?: "MANUAL"\|"SINGLE_DEBUG", extra_ignore_paths?: string[], timeout_ms?: int}` | `201`: `ReplayTask`（校验素材可见性 + 目标 Agent 权限 + `ValidateReplayProcessCompatibility` + 经 D1 四级解析管线实时定位目标 `ip:port`/传输/PID（交互式默认自动适配漂移并写 `SysAuditLog`，快照写入 `csg_sandbox_report`） + 锁定目标 Agent `REPLAY` 排他租约 + `ScopedEgressMocks` / `dst_tag` 组装下发）<br>`400`: 异构进程、`csg_strategy` 非法或含截断帧；`403`: 普通用户使用他人 `PRIVATE` 资源或自报 `trigger_source=CI_GATE`（`TRIGGER_SOURCE_FORBIDDEN`）；`404`: 不存在或 `SERVICE_NOT_PUBLISHED`；`409`: 租约冲突、`WAITING_PROC`/`NEED_RECONNECT`、`PROCESS_NOT_ARMED`、`DIAL_TARGET_DRIFT`、`AMBIGUOUS_TARGET`（含 `candidates`），或 `CSG_SERVICE_ALREADY_PUBLISHED`；`422`: 在线 `dophi_mesh://` SUT 需合入 K7 `cros_tcpadapter` (`CSG_DATAPLANE_MESH_UNSUPPORTED`) | `contract_replay:execute_replay` |
| `POST` | `/api/replay-tasks/:id/cancel` | `ScopeWriteGuard` | Path: `id`（任务发起人或 `contract_admin`） | `200`: `ReplayTask`（调用 Agent `/replays/:taskId/cancel` 并释放 DB 排他租约）<br>`403/404`；`409`: 任务已结束 | `contract_replay:cancel_replay` |
| `GET` | `/api/replay-tasks/:id/items` | `ScopeReadGuard` | Path: `id`；Query: `record_id?, result_status?` (`PASS`\|`FAILED`\|`MOCK_MISS`\|`TIMEOUT`\|`ERROR`), `service_name?`, `operation?`, `page?, page_size?` | `200`: 标准分页 `items: []ReplayItem`（强制核验所属 `ReplayTask` `ScopeReadGuard` Anti-IDOR，含持久化 `failed_layer`、`actual_payload`、`field_diffs`、`mock_trace` 及派生 `header_diff_passed`/`sno`/`actual_status_code`/`baseline_status_code`）<br>`403/404` | - |
| `GET` | `/api/replay-tasks/:id/items/:itemId` | `ScopeReadGuard` | Path: `id, itemId` | `200`: `{item: ReplayItem, baseline_rsp_anatomy: FrameSideAnatomyDTO, actual_rsp_anatomy?: FrameSideAnatomyDTO}`<br>`403/404` | - |
| `POST` | `/api/replay-tasks/:id/rediff` | `ScopeWriteGuard` | Path: `id`；Body: `{extra_ignore_paths: string[]}`（基于已保存的 `raw_actual_packet` 合并 `ExtraIgnorePaths` + `MaskRulesJSON` 离线重算双层 Diff，**保留 `TIMEOUT`/`MOCK_MISS`/`ERROR` 异常结论并刷新 `MockTrace`**） | `200`: `ReplayTask`<br>`400/403/404` | `contract_replay:execute_replay` |

---

### 2.7 SSE 实时事件流接口 (`GET /api/events`)

- **路径与鉴权**：`GET /api/events`，挂载 `commonAuth.AuthMiddleware`（前端通过 `fetch` + `ReadableStream` 在 `Authorization: Bearer <JWT>` Header 中传递令牌，严禁 URL Query 传参）。
- **过滤参数**：Query `session_id?`（订阅指定录制批次实时帧与状态）、`task_id?`（订阅指定重放任务进度）。若传入他人 `PRIVATE` `session_id`，立即返回 `403 Forbidden`。
- **事件帧类型 (`event: <type>\ndata: <json>\n\n`)**：
  1. `rpc_record.preview`：Track A 快轨实时调用预览摘要（`{session_id, process_id, direction, sno, service_name, operation, captured_at_ns}`）；
  2. `rpc_record.persisted`：Track B 慢轨往返配对落盘完成通知（`{session_id, record_id, sno, exchange_type, latency_us, status_code, decode_status}`）；
  3. `session.lifecycle`：录制批次状态流转、进程 PID 重启热更新（`PROCESS_RESTARTED`）、存量连接诊断或达到时长/帧数上限自动停录（`COMPLETED_BY_LIMIT`）；
  4. `agent.lease_changed`：Agent 在线状态或排他租约变更通知（`{agent_id, status, lease_type, lease_holder_name, lease_expires_at}`）；
  5. `replay.item_done`：单条重放请求执行与断言完成通知（`{task_id, item_id, record_id, result_status, latency_us}`）；
  6. `replay.completed`：重放任务整包完成汇总（`{task_id, lifecycle_state, result_status, total_requests, passed_requests, mock_hit_count, mock_miss_count}`）；
  7. `agent.probes_updated`：Agent 预挂探针就绪快照更新通知（`{agent_id, armed_digest, diagnostics: []ProcessDiagStatus}`，仅向对该 Agent 具备 `ScopeReadGuard` 可见性的订阅客户端广播）；
  8. `git_sync.completed`：Git 仓库手动/Merge 自动同步与 Bundle 编译完成广播（`{git_repo_id, bundle_id?, commit_sha, status, compiled_schema_id?, changed_files_count, error_message?}`，已认证订阅者可接收）；
  9. `mr_gate.updated`：Git MR 四合一静态门禁预检状态变更与豁免广播（`{check_run_id, git_repo_id, bundle_id?, mr_iid, head_commit_sha, target_head_sha, status, compile_passed, lint_passed, duplicate_passed, breaking_passed}`，已认证订阅者可接收）；
  10. `notification.created`：持久化站内通知实时抵达推送（`SSEBroker` 客户端订阅结构体显式绑定 `userID`，严格调用 `BroadcastToUsers([]uint64{recipient_user_id}, ...)` 仅向目标 `recipient_user_id` 本人的订阅通道下发 `NotificationItemDTO` 及最新 `unread_count`，**绝不按全员广播**）；
  11. `attribution_job.updated`：阶段 2 异步回溯归因任务状态与进度广播（`{job_id, trigger_type, target_id, status, matched_count, unresolved_count, conflict_count, last_error?}`，向触发人及具观测权限订阅者推送，驱动契约目录与收件箱实时刷新）。

---

### 2.8 契约治理全景大盘、黄金用例套件与 CI/CD 强阻断质量门禁域 (`F-24`~`F-27`, `ADR-14`, `ADR-16`, `SC-09`, `SC-10`, `SC-12`)

> 三维封顶健康分模型、多实现契约实现覆盖率、黄金套件自包含快照沉淀与 CI 门禁双重强阻断机制详见 [`ADR-14`](../05-adr/14-governance-dashboard-golden-suite-and-ci-gate-adr.md)、[`ADR-16`](../05-adr/16-multi-implementation-service-contract-adr.md) 及 [`05-database-schema.md` §3.6](../02-design/05-database-schema.md)。

| 方法 | 路由路径 | 守卫要求 | Query / Body 核心参数 | 响应 JSON 结构与状态码 | `AuditAction` (`module:action`) |
| :---: | :--- | :---: | :--- | :--- | :--- |
| `GET` | `/api/dashboard/overview` | `JWT` | Query: `subsystem_id?` (`uint64`，可选按子系统过滤) | `200`: `{health_score: {total: int, grade: "EXCELLENT"\|"GOOD"\|"SUBHEALTH"\|"CRITICAL", arch_sub_score: int, asset_sub_score: int, regression_sub_score: int, action_hints: string[]}, drift_radar: {verified_edges: int, active_violation_edges: int, impl_unresolved_edges: int, top_violated_processes: []ViolatedProcessStat}, contract_assets: {total_active_services: int, claimed_services: int, orphan_services: int, claimed_ratio: number, multi_impl_contract_count: int, multi_impl_total_impls: int, multi_impl_verified_impls: int, multi_impl_verified_ratio: number, top_orphan_services: []OrphanServiceSummary}, regression_defense: {gate_evaluations_30d: int, blocked_count_30d: int, pass_rate_30d: number, unhealthy_suite_processes_7d: int, has_evaluations_30d: bool, active_golden_suite_count: int, golden_covered_services: int, golden_service_coverage_ratio: number}, static_compliance?: StaticComplianceDTO}`（主健康分 `40+30+30` 公式及零评估兼容 `pass_rate_30d=1.0` 保持不变；排除在途 `result_status=''` 与 `CANCELLED` 任务，零评估时 `action_hints` 末尾提示未经验证满分；运行态维度严格仅聚合 `SHARED` 公共核验与 `GOLDEN_SUITE / CI_GATE` 任务，零 N+1） | - |
| `GET` | `/api/golden-suites` | `JWT` | Query: `arch_process_id?, status?` (`ACTIVE\|ARCHIVED`), `service_name?, search?, page?, page_size?` | `200`: 标准分页 `items: []GoldenSuite`（`service_name` 通过 `EXISTS (... contract_golden_suite_items.service_name = ?)` 精确过滤；预加载 `arch_process`、用例数 `item_count` 与最近一次套件回归状态摘要，永不返回明细 `bytea`） | - |
| `GET` | `/api/golden-suites/:id` | `JWT` | Path: `id` | `200`: `{suite: GoldenSuite, items: []GoldenSuiteItemSummary}`（按 `order_no ASC` 排序返回元数据、`mask_rules_json` 与下游 Mock 方法数摘要，不透出 `raw_*_packet` 大字段）<br>`404`: 套件不存在 | - |
| `POST` | `/api/golden-suites/curate` | `JWT` | Body: `{item_status?: "ACTIVE"\|"DRAFT", suite_id?: uint64, new_suite?: {code, name, arch_process_id, version?, extra_ignore_paths?, description?}, session_id: uint64, record_ids: uint64[], mask_rules_json?: []MaskRule}`（从 `/call-chains` 调用树一键沉淀：成员可从可读批次新建套件或追加个人草稿，写入生效集合须有基线维护权；**单个数据库事务内完整深拷贝入站 `raw_req_packet`、基线 `raw_rsp_packet`、成对 `ScopedMocks`、`EgressEndpoints` 与源会话 `csg_snapshots`**） | `201`: `{suite: GoldenSuite, added_items: int, draft_count: int, item_status: string}`<br>`400`: 记录不可重放、跨不同 `ArchProcess` 或编码非法；`403`: 对源 `PRIVATE` 批次无读取权或无套件写权限；`404`: 批次/记录不存在；`409`: 新建 `code` 重复 | `contract_suite:curate` |
| `PUT` | `/api/golden-suites/:id` | `AdminOnly` | Path: `id`；Body: `{name, version, status: "ACTIVE"\|"ARCHIVED", extra_ignore_paths?: string[], description?}` | `200`: `GoldenSuite`<br>`400/403/404` | `contract_suite:update` |
| `PUT` | `/api/golden-suites/:id/items/:itemId` | 本人草稿或基线维护者 | Path: `id, itemId`；Body: `{name?, order_no?, mask_rules_json?: []MaskRule}` | `200`: `GoldenSuiteItemSummary`<br>`400/403/404/409` | `contract_suite:update_item` |
| `DELETE` | `/api/golden-suites/:id/items/:itemId` | 本人草稿或基线维护者 | Path: `id, itemId` | `200`: `{"message":"黄金用例已移除"}`（同步维护 `suite.item_count`）<br>`403/404` | `contract_suite:delete_item` |
| `DELETE` | `/api/golden-suites/:id` | `AdminOnly` | Path: `id` | `200`: `{"message":"黄金契约套件已删除"}`<br>`403/404`；`409`: 处于 `ACTIVE` 状态且正有运行中回归任务 | `contract_suite:delete` |
| `POST` | `/api/golden-suites/:id/execute` | `JWT` | Path: `id`；Body: `{env_agent_id: uint64, csg_strategy?: "PASSTHROUGH"\|"CLIENT_INJECT"\|"PUB_STUB"\|"MOCK_SERVER" (默认 "PASSTHROUGH"), csg_addr?: string, explicit_dial_addr?: string, strict_dial_target?: bool, timeout_ms?: int}`（脱离源录制批次，直接从 `contract_golden_suite_items` 自包含快照与 `csg_snapshots` 组装重放包下发目标环境同构挂载进程，`trigger_source="GOLDEN_SUITE"`，默认按 D1 四级解析自动适配漂移并将快照写入 `csg_sandbox_report`；支持 `409 AMBIGUOUS_TARGET` 返回候选清单并由前端选定 `explicit_dial_addr` 一键重试） | `201`: `ReplayTask`<br>`400`: 套件无用例、策略枚举非法或目标环境未挂载对应 `ArchProcess`；`403`: 对目标 `PRIVATE` Agent 无权限；`404`: 不存在或 `SERVICE_NOT_PUBLISHED`；`409`: Agent 租约冲突、目标进程 `NEED_RECONNECT`、`PROCESS_NOT_ARMED`、`DIAL_TARGET_DRIFT`、`AMBIGUOUS_TARGET`（含 `{code: "AMBIGUOUS_TARGET", error, candidates: []DialTargetCandidate}`）或 `CSG_SERVICE_ALREADY_PUBLISHED`；`422`: 在线纯 `dophi_mesh://` 需合入 K7 `cros_tcpadapter` (`CSG_DATAPLANE_MESH_UNSUPPORTED`) | `contract_suite:execute` |
| `POST` | `/api/gates/evaluate` | `CIOrAdminGuard` | Body: `{target_arch_process_id: uint64, env_agent_id: uint64, golden_suite_id?: uint64, csg_strategy?: "PASSTHROUGH"\|"MOCK_SERVER"\|"CLIENT_INJECT"\|"PUB_STUB" (默认 "PASSTHROUGH"), csg_addr?: string, explicit_dial_addr?: string, strict_dial_target?: bool (默认 true), timeout_seconds?: int (默认 60, 5..300), wait_lease_seconds?: int (默认 60, 0..300), caller_repo?: string, caller_commit_sha?: string, caller_mr_iid?: int, pipeline_url?: string}`（同步阻塞式 CI/CD 强阻断门禁评估，`trigger_source="CI_GATE"` 默认启用 `strict_dial_target=true`，仅允许指定 `SHARED` 环境 Agent，显式指定无生效条目的生效套件返回 `400 SUITE_EMPTY`。绑定校验通过后立即落库 `contract_ci_gate_runs` `RUNNING` 并在任一出口回写 9 态终态） | `200`: `{gate_status: "PASSED", task_id: uint64, violation_count: 0, passed_requests: int, total_requests: int, markdown_report: string}`<br>`422`: **质量门禁红牌阻断** `{gate_status: "GATED_VIOLATION" \| "GATED_BREAKING_DIFF", task_id: uint64, violations: []ObservedViolationDTO, failed_items: []GateFailedItemDTO, unconsumed_events?: []GateUnconsumedEventDTO, markdown_report: string}` 或 `CSG_DATAPLANE_MESH_UNSUPPORTED`<br>`400/401/403`；`404`: 标准进程或 `ACTIVE` 黄金套件不存在 (`SUITE_NOT_FOUND`) 或 `SERVICE_NOT_PUBLISHED`；`409`: `CSG_SERVICE_ALREADY_PUBLISHED` / `DIAL_TARGET_DRIFT` / `AMBIGUOUS_TARGET` / `PROCESS_NOT_ARMED`；`503`: **环境瞬态不可用**（Agent 离线、等锁超 `wait_lease_seconds` 返回 `GATED_ENV_BUSY`、或进程未就绪返回 `GATED_ENV_NOT_READY`，供 CI 自动重试） | `contract_gate:evaluate` |
| `GET` | `/api/ci-gate-runs` | `JWT` | Query: `gate_status?, arch_process_id?, env_agent_id?, search?, page?, page_size?` | `200`: 标准分页 `items: []CIGateRun`（`SHARED` 环境全员可见，`PRIVATE` 拒绝流水仅 Agent owner 与管理员可见） | - |
| `GET` | `/api/ci-gate-runs/:id` | `JWT` | Path: `id` | `200`: `CIGateRun`（含完整 `markdown_report`、`reject_code` 与 `replay_task_id`）<br>`403/404` | - |

---

### 2.9 活体参考文档中心、只读源码与 Git MR 四合一治理域 (`F-18`, `F-21`, `F-28`~`F-32`, `ADR-18`, `SC-13`~`SC-16`)

> 全生命周期编译器 (`protocompile` + 四级虚拟 `Resolver`)、只读无锁快照模型、三护栏 AST 重复检测与 Git/MR 状态机详见 [`ADR-18`](../05-adr/18-proto-full-lifecycle-and-git-mr-governance-adr.md)、[`04-control-plane-and-web-console.md` §1.6~§1.8 & §2.5~§2.6 & §4.10](../02-design/04-control-plane-and-web-console.md) 及 [`05-database-schema.md` §3.8](../02-design/05-database-schema.md)。

| 方法 | 路由路径 | 守卫要求 | Query / Body 核心参数 | 响应 JSON 结构与状态码 | `AuditAction` (`module:action`) |
| :---: | :--- | :---: | :--- | :--- | :--- |
| `GET` | `/api/proto-docs/tree` | `JWT` | Query: `subsystem_id?`, `category?`, `schema_id?`, `include_deprecated?` (`bool`, 默认 `true`), `search?` (跨子系统/制品/Package/Service/Method/Message/Enum/中文注释全文匹配) | `200`: `{items: []ProtoDocTreeNodeDTO, total_services: int, total_methods: int, deprecated_count: int}`（按子系统 / 制品包 / Package / Service 聚合返回导航树） | - |
| `GET` | `/api/proto-docs/services/:serviceName` | `JWT` | Path: `serviceName`, Query: `schema_id?` (默认当前生效池，支持指定历史或待发布版本) | `200`: `ProtoServiceDocDetailDTO`（含 Service 注释与 `@owner`/`@deprecated`/`@error_code`、RPC Method 入出参嵌套结构树与精确源码 `file/start_line`、基于 AST 的 `default_req_json` / `default_rsp_json`、关联 `contract_golden_suite_items` 的真实 `golden_samples`、服务级 `golden_coverage` 与方法级 `latest_regression_status` 零 `bytea` 聚合、`enums` 枚举字典及 `ADR-16` 多实现/接口库血缘矩阵；支持跨文件 Message/Enum 跳转）<br>`404`: Service 不存在 | - |
| `GET` | `/api/proto-docs/export` | `JWT` | Query: `service_name?`, `schema_id?`, `subsystem_id?`, `format?` (`"markdown"`，默认 `"markdown"`)（三选一或组合限定导出范围） | `200`: `text/markdown; charset=utf-8` 离线手册流（强制响应头 `Content-Disposition: attachment; filename="<sanitized>.md"`, `X-Content-Type-Options: nosniff`, `Cache-Control: no-store`；含目录、Service/Method 契约表、字段字典、Enum 字典、`@error_code` 与 JSON 示例）<br>`400`: 范围参数缺失或 `format` 非法；`404`: 目标不存在 | - |
| `GET` | `/api/proto-files` | `JWT` | Query: `git_repo_id?`, `bundle_id?`, `target_schema_name?`, `package_name?`, `include_deleted?` (`bool`, 默认 `false`), `search?`, `page?, page_size?`（标准分页 `15/25/50/100`，默认 `25`） | `200`: 标准分页 `items: []ProtoFileDTO`（M23 先以 `ProtoSchema` 编译源树映射只读实现、M25 无缝切换至 `contract_proto_files` Git 历史库；按 `target_schema_name, file_path` 排序，严格无 `locked`/`locked_by` 悲观锁字段） | - |
| `GET` | `/api/proto-files/:id/content` | `JWT` | Path: `id`, Query: `version?` (默认最新版本 `latest_version`) | `200`: `{file: ProtoFileDTO, version: ProtoFileVersionDTO, content: string, violations: []CheckViolation, symbol_anchors: []{symbol_kind, symbol_full_name, start_line, end_line}}`（供只读代码阅读器锚点 `#L<n>` 与波浪线告警叠加渲染）<br>`404`: 文件或版本不存在 | - |
| `GET` | `/api/proto-files/:id/versions` | `JWT` | Path: `id`, Query: `page?, page_size?` | `200`: 标准分页 `items: []ProtoFileVersionSummaryDTO`（按 `version DESC` 返回 Commit SHA、作者、提交时间与摘要，不含大文本 `content`）<br>`404`: 文件不存在 | - |
| `GET` | `/api/proto-files/:id/diff` | `JWT` | Path: `id`, Query: `from_version` (`int` \| `"prev"`), `to_version?` (`int` \| `"latest"`, 默认 `"latest"`) | `200`: `{file: ProtoFileDTO, from_version: ProtoFileVersionDTO, to_version: ProtoFileVersionDTO, unified_diff: string, added_lines: int, deleted_lines: int}`<br>`400`: 版本参数非法；`404`: 文件或指定版本不存在 | - |
| `GET` | `/api/git-repos` | `JWT` | Query: `provider?`, `subsystem_id?`, `last_sync_status?`, `search?`, `page?, page_size?` | `200`: 标准分页 `items: []GitRepoDTO`（内嵌 `bundles: []GitProtoBundleDTO`，脱敏输出 `has_credentials`、`credential_hint`、`has_webhook_secret`，**永不返还明文或密文凭据**） | - |
| `POST` | `/api/git-repos` | `AdminOnly` | Body: `{name, provider: "GITLAB"\|"GITHUB"\|"GITEA"\|"GENERIC", repo_url, web_base_url?, default_branch?, auth_type?, credential_plain?, webhook_secret_plain?, default_bundle?: {name?, proto_root_dir?, proto_include_dirs?: string[], target_schema_name, target_category?: "BASE_LIB"\|"BUSINESS"\|"GATEWAY", subsystem_id?: uint64, auto_compile_on_merge?, auto_activate_on_merge?, merge_blocking_enabled?}}`（单仓场景亦兼容顶层内联 `target_schema_name` 自动创建默认 Bundle） | `201`: `GitRepoDTO`（含自动创建的默认 Bundle；`SafeDialer` SSRF 校验 `repo_url`/`web_base_url`、`path.Clean` 校验目录禁止 `..` 穿越、凭据与 Secret 使用 `CONTRACT_CRYPTO_KEY` AES-256-GCM 加密落库）<br>`400`: SSRF/路径穿越/参数非法；`403`: 非管理员；`409`: `name` 或 `target_schema_name` 冲突 | `contract_git:create_repo` |
| `PUT` | `/api/git-repos/:id` | `AdminOnly` | Path: `id`；Body: 同创建 DTO 连接字段与可选默认 Bundle 更新（`credential_plain` / `webhook_secret_plain` 留空表示保留原密文不变） | `200`: `GitRepoDTO`<br>`400/403/404`；`409`: `name` 冲突 | `contract_git:update_repo` |
| `DELETE` | `/api/git-repos/:id` | `AdminOnly` | Path: `id` | `200`: `{"message":"Git 仓库绑定已删除"}`（级联删除旗下 `GitProtoBundle` / 只读 `ProtoFile` / `ProtoFileVersion` / `MRCheckRun`，并将关联已入池 `ProtoSchema.git_repo_id` / `source_bundle_id` 执行 `ON DELETE SET NULL` 保全历史档案）<br>`403/404`；`409`: 当前正在运行同步任务 | `contract_git:delete_repo` |
| `POST/PUT/DELETE` | `/api/git-repos/:id/bundles(/:bundleId)` | `AdminOnly` | Path: `id, bundleId?`；Body: `{name, proto_root_dir?, proto_include_dirs?: string[], target_schema_name, target_category?, subsystem_id?, auto_compile_on_merge?, auto_activate_on_merge?, merge_blocking_enabled?}`（Monorepo `1:N` 多包管理） | `201/200`: `GitProtoBundleDTO`（校验同仓 `name` 唯一与全局 `target_schema_name` 唯一）<br>`400/403/404/409` | `contract_git:upsert_bundle` |
| `POST` | `/api/git-repos/:id/sync` | `AdminOnly` | Path: `id`；Body: `{bundle_id?: uint64, branch?, force_recompile?: bool}`（`bundle_id` 为空时同步该仓全部 Bundle） | `202`: `{repo_id: uint64, bundle_id?: uint64, branch: string, status: "RUNNING"}`（无状态 Git REST/memfs 增量同步 `ProtoFile` 并在编译 Bundle 后写入 `ProtoSchema(source_type="GIT_SYNC")`、提取 `ProtoDocSymbol` 与静态 `CheckReport`，完成后推送 SSE `git_sync.completed`）<br>`400`: SSRF/路径越界；`403/404`；`409`: `GIT_SYNC_IN_PROGRESS` | `contract_git:manual_sync` |
| `GET` | `/api/git-repos/:id/consistency` | `JWT` | Path: `id`, Query: `bundle_id?, branch?` | `200`: `{repo_id: uint64, bundle_id?: uint64, branch: string, head_commit_sha: string, in_sync: bool, remote_only_files: string[], db_only_files: string[], modified_files: string[], checked_at: string}`（纯只读远端与 DB SHA256 对账，不写盘不修改快照）<br>`400/404/503` | - |
| `GET` | `/api/git-repos/:id/branches` | `JWT` | Path: `id` | `200`: `{default_branch: string, branches: string[]}`（经 `SafeDialer` 代理拉取远端分支列表）<br>`404/503` | - |
| `POST` | `/api/webhooks/git-mr/:repoId` (兼 `/api/webhooks/git-mr`) | `GitWebhookGuard` | Header: `X-Gitlab-Token` \| `X-Hub-Signature-256` \| `X-Gitea-Signature`；Path: `repoId?`（推荐显式传 `:repoId`；未传时按归一化 `ssh/https` repo URL 唯一匹配）；Body: GitLab/GitHub/Gitea MR 或 Push 事件 JSON | `202`: `{accepted: bool, duplicate?: bool, check_run_ids?: uint64[], check_run_id?: uint64, action: "QUEUED_MR_GATE"\|"QUEUED_MAIN_SYNC"|"IGNORED_NON_PROTO"}`（常量时间验签 + `commonAudit.Skip(c)`；`uk_contract_mr_dedup` (`git_repo_id, COALESCE(bundle_id, 0), event_phase, head_commit_sha, target_head_sha`) 强幂等去重同时防 Fast-Forward 同 SHA 漏检；① 按变更命中的 `GitProtoBundle` 异步执行四合一预检，按 `remote_comment_id` 原位更新 Git Comment/Status 与发送通知；② Merge 主干事件触发 `GIT_MR_AUTO` 编译与可选激活）<br>`400`: 畸形载荷；`401/403`: 签名或 Token 校验失败；`404`: 仓库不存在；`429`: 超频 | *(Skip)* |
| `GET` | `/api/mr-check-runs` | `JWT` | Query: `git_repo_id?, bundle_id?, status?, event_phase?, mr_iid?, author?, search?, page?, page_size?` | `200`: 标准分页 `items: []MRCheckRunDTO`（按 `created_at DESC, id DESC` 返回，含 `bundle_id/bundle_name/mr_url/target_head_sha/remote_comment_id/event_phase`，不含大文本 `report_markdown` 正文） | - |
| `GET` | `/api/mr-check-runs/:id` | `JWT` | Path: `id` | `200`: `{run: MRCheckRunDTO, check_report?: {report: CheckReport, violations: []CheckViolation}}`（包含 `changed_files`、`compile_errors`、`breaking_report`、`duplicate_findings: []DuplicateGroupDTO`、`report_markdown` 及 `can_override` 计算标记）<br>`404`: 不存在 | - |
| `POST` | `/api/mr-check-runs/:id/override` | `AdminOnly` | Path: `id`；Body: `{override_reason: string (>= 8 字符)}` | `200`: `MRCheckRunDTO`（更新 `status="OVERRIDDEN"`、原位刷新远端 Git 平台 Passed/Overridden 状态与原因批注、推送 `mr_gate.updated` 与 `MR_GATE_OVERRIDDEN` 持久化通知，并写入 **`AuditLevelP1`** 审计）<br>`400`: `override_reason` 不足 8 字符；`403`: 非管理员；`404`: 不存在；`409`: `ERR_MR_OVERRIDE_FORBIDDEN_COMPILE_FAILED`（`compile_passed == false` 严禁豁免）或当前状态非 `FAILED` | `contract_mr_gate:override_mr_gate` |
| `POST` | `/api/mr-check-runs/:id/rerun` | `AdminOnly` | Path: `id` | `200`: `MRCheckRunDTO`（同步返回重跑结果，可能回写 MR 评论及提交状态）<br>`403` 非管理员，`404` 记录不存在，`409` 契约基线已切换 | `contract_mr_gate:rerun_mr_gate` |
| `GET` | `/api/check-rules` | `JWT` | Query: `rule_type?, target_scope?, enabled?, search?, page?, page_size?` | `200`: 标准分页 `items: []CheckRule` | - |
| `POST` | `/api/check-rules` | `AdminOnly` | Body: `{rule_code, rule_name, rule_type, target_scope, pattern?, default_severity: "ERROR"\|"WARNING"\|"INFO", enabled?, suggestion_template?, allow_exceptions?: string[], description?}` | `201`: `CheckRule`（预编译校验 Go RE2 `pattern` 语法；内置规则默认包含多段式包名合规与 `COMMENT_REQUIRED=WARNING`）<br>`400`: 正则或枚举非法；`403`: 非管理员；`409`: `rule_code` 重复 | `contract_linter:create_rule` |
| `PUT` | `/api/check-rules/:id` | `AdminOnly` | Path: `id`；Body: `{rule_name?, target_scope?, pattern?, default_severity?, enabled?, suggestion_template?, allow_exceptions?, description?}` | `200`: `CheckRule`<br>`400/403/404` | `contract_linter:update_rule` |
| `DELETE` | `/api/check-rules/:id` | `AdminOnly` | Path: `id` | `200`: `{"message":"检查规则已删除"}`<br>`403/404`；`409`: `is_builtin == true` 内置规则禁止物理删除，仅允许关闭 `enabled=false` | `contract_linter:delete_rule` |
| `GET` | `/api/vocabulary-terms` | `JWT` | Query: `category?, is_approved?, source?, search?, page?, page_size?` | `200`: 标准分页 `items: []VocabularyTerm`（含 `aliases`, `similar_terms`, `description_en`, `domain`） | - |
| `POST` | `/api/vocabulary-terms` | `AdminOnly` | Body: `{term, standard_full_name?, chinese_name?, description_en?, category?, domain?, aliases?: string[], similar_terms?: string[], is_approved?, description?}` | `201`: `VocabularyTerm`（`term` 规范化小写去空白）<br>`400/403`；`409`: `term` 重复 | `contract_linter:upsert_vocab` |
| `PUT` | `/api/vocabulary-terms/:id` | `AdminOnly` | Path: `id`；Body: `{standard_full_name?, chinese_name?, description_en?, category?, domain?, aliases?: string[], similar_terms?: string[], is_approved?, description?}` | `200`: `VocabularyTerm`（支持将 `LLM_SUGGESTED` 待审词根转正为 `is_approved=true` 并维护 `aliases`）<br>`400/403/404` | `contract_linter:upsert_vocab` |
| `DELETE` | `/api/vocabulary-terms/:id` | `AdminOnly` | Path: `id` | `200`: `{"message":"领域词根已删除"}`<br>`403/404` | `contract_linter:delete_vocab` |
| `POST` | `/api/check-reports/scan` | `JWT` | Body: `{git_repo_id?: uint64, bundle_id?: uint64, proto_file_ids?: uint64[], include_duplicates?: bool (默认 true), include_llm?: bool (默认 false)}` | `200`: `{report: CheckReport, violations: []CheckViolation, duplicate_findings: []DuplicateGroupDTO}`（针对指定仓库/Bundle 或全部已纳管最新 `.proto` 快照执行静态规范 + 词汇 + `Jaccard >= 0.85` 三护栏 AST 重复结构检测；`include_llm=true` 时受 `SafeDialer` 与 `3s` 硬超时熔断保护，LLM 不可用自动降级为 `TIMEOUT_FALLBACK`/`ERROR_FALLBACK`）<br>`400`: 无可扫描目标文件；`404`: 仓库/文件不存在 | `contract_linter:run_scan` |
| `GET` | `/api/check-reports` | `JWT` | Query: `trigger_source?, git_repo_id?, bundle_id?, passed?, page?, page_size?` | `200`: 标准分页 `items: []CheckReport` | - |
| `GET` | `/api/check-reports/:id` | `JWT` | Path: `id`, Query: `severity?, rule_type?, page?, page_size?` | `200`: `{report: CheckReport, violations: PageResult<CheckViolation>, duplicate_findings: []DuplicateGroupDTO}`<br>`404`: 报告不存在 | - |
| `GET` | `/api/notifications` | `JWT` | Query: `unread_only?` (`bool`), `event_type?`, `severity?`, `page?, page_size?` | `200`: 标准分页 `items: []NotificationItemDTO`（严格按 `WHERE recipient_user_id = currentUser.ID` 隔离，禁止跨用户读取） | - |
| `GET` | `/api/notifications/unread-count` | `JWT` | - | `200`: `{unread_count: int}` | - |
| `POST` | `/api/notifications/:id/read` | `JWT` | Path: `id` | `200`: `NotificationItemDTO`<br>`403`: 读写他人通知 (`Anti-IDOR`)；`404`: 不存在 | - |
| `POST` | `/api/notifications/read-all` | `JWT` | Body: `{event_type?: string}` | `200`: `{marked_count: int}`（仅将本人未读通知置已读） | - |

---

### 2.10 现网发现、持久化快照、观测纳管、一键直录、统一目录与架构收件箱域 (`F-36`~`F-39`, `ADR-24`, `M30a ~ M32`)

> 双粒度物理建模 (`L1-T` vs `L1-I`)、Enroll 与 Arm 分离、`PROVISIONAL`/`CONFIRMED` 隔离与权限守卫 (`ScopeEnrollGuard` / `ModuleOwnerOrAdminGuard`)、两阶段渐进归因与架构收敛闭环机制详见 [`03-architecture-elements-and-topology.md` §7](../02-design/03-architecture-elements-and-topology.md)、[`04-control-plane-and-web-console.md` §1.10 & §4.12](../02-design/04-control-plane-and-web-console.md) 及 [`05-database-schema.md` §3.9](../02-design/05-database-schema.md)。注：M30a 路由始终启用；M30b~M32 写路径与新聚合接口受 `discovery.v2_enabled`（默认 `false`）灰度门控。

| 方法 | 路由路径 | 守卫要求 | Query / Body 核心参数 | 响应 JSON 结构与状态码 | `AuditAction` (`module:action`) |
| :---: | :--- | :---: | :--- | :--- | :--- |
| `GET` | `/api/discovery/live` | `ScopeReadGuard` | *(M30a)* Query: `agent_id` (必填), `csg_addr?`, `refresh?` (`bool`)（基于 `(agent_id, csg_addr)` `singleflight` + `5s` TTL 缓存聚合进程主轴、多 PID 折叠与本机/跨板 LDC 标记；`refresh=true` 限 1 次 / 3 秒；Agent 离线回退最近持久化快照） | `200`: `DiscoveryLiveRespDTO`（`{agent_id, csg_addr, stale, captured_at, discovery_mode, ports, processes: []DiscoveryProcessGroupDTO, remote_ldc_processes: []DiscoveryProcessGroupDTO}`，入参/出参已脱敏 `cmdline` 敏感参数）<br>`403`: 访问他人 `PRIVATE` Agent；`404`: Agent 不存在；`429`: 手动刷新超频；`503`: Agent 离线且无历史快照 | - |
| `GET` | `/api/discovery/snapshots` | `ScopeReadGuard` | *(M30a)* Query: `agent_id`, `csg_addr?`, `pinned_only?` (`bool`), `page?`, `page_size?` | `200`: 标准分页 `items: []DiscoverySnapshotSummaryDTO`（含 `id, label, trigger_mode, content_hash, is_pinned, captured_at`，不含大 JSON 正文）<br>`403/404` | - |
| `POST` | `/api/discovery/snapshots` | `ScopeReadGuard` | *(M30a)* Body: `{agent_id: uint64, csg_addr?: string, label?: string, is_pinned?: bool}`（手动保存当前现网快照，计算剔除 PID/端口/时间戳的 `content_hash`，经 `Redactor` 脱敏落表 #31 并按非置顶 FIFO 裁剪至 `retention=50`） | `201`: `DiscoverySnapshotDTO`<br>`400`: 置顶数已达上限 `20`；`403`: 访问他人 `PRIVATE` Agent；`404/503` | `contract_discovery:save_snapshot` |
| `PATCH` | `/api/discovery/snapshots/:id` | `ScopeReadGuard` | *(M30a)* Path: `id`；Body: `{label?: string, is_pinned?: bool}`（置顶/取消置顶或更新快照标签；`SHARED` 环境仅创建人或管理员可操作） | `200`: `DiscoverySnapshotDTO`<br>`400`: 置顶超上限 `20`；`403/404` | `contract_discovery:update_snapshot` |
| `DELETE` | `/api/discovery/snapshots/:id` | `ScopeReadGuard` | *(M30a)* Path: `id`（`SHARED` 环境仅创建人或管理员可删，已置顶快照须先取消置顶） | `200`: `{"message":"现网快照已删除"}`<br>`403/404`；`409`: `is_pinned == true` 禁止直接删除 | `contract_discovery:delete_snapshot` |
| `GET` | `/api/discovery/snapshots/diff` | `ScopeReadGuard` | *(M30a)* Query: `left_snapshot_id` (`uint64`), `right_snapshot_id?` (`uint64`) \| `live_agent_id?` (`uint64`), `csg_addr?`（两侧独立执行 V1 `ScopeReadGuard`，剔除 PID 与动态端口执行同环境时间轴或跨环境对比） | `200`: `DiscoverySnapshotDiffDTO`（`{summary, items: []{kind: "ADDED_PROCESS"\|"REMOVED_PROCESS"\|"ADDED_SERVICE"\|"REMOVED_SERVICE"\|"TRANSPORT_CHANGED"\|"ADDED_SUBSCRIPTION"\|"REMOVED_SUBSCRIPTION"\|"PROVIDER_KIND_CHANGED", ...}}`）<br>`400/403/404` | - |
| `POST` | `/api/discovery/enroll` | `ScopeEnrollGuard` | *(M30b)* Body: `{agent_id: uint64, csg_addr?: string, items: [{process_key, group_id?: uint64, force_arch_process_id?: uint64, confirm_low_confidence?: bool}]}`（单个数据库事务按 P1~P3 指纹解析身份并幂等纳管；置 `enroll_source='DISCOVERY'`, `probe_desired_state='DISARMED'`，**绝不触发 `arm` 或更改 `ExpectedArmedDigest`**；`PRIVATE` 新建 `PROVISIONAL` 节点） | `200`: `{enrolled: []EnrolledProcessDTO, placements_count: int, dependencies_count: int}`<br>`403`: 越权；`404`: `discovery.v2_enabled=false` 或 Agent 不存在；`422`: `IDENTITY_AMBIGUOUS`（含候选列表）、`LOW_CONFIDENCE_CONFIRM_REQUIRED`、`ENROLL_BATCH_LIMIT` (`>50`)；`429`: 超频 | `contract_discovery:enroll` |
| `POST` | `/api/admin/arch-processes/:id/promote` | `AdminOnly` | *(M30b)* Path: `id`；Body: `{target_code?: string}`（将 `PRIVATE` 来源的 `PROVISIONAL` 标准进程提升为权威 `CONFIRMED`，编码空闲时可去除 `prv<id>-` 前缀；写入 **`AuditLevelP1`**） | `200`: `ArchProcess`<br>`403/404`；`409`: `target_code` 冲突 | `contract_arch:promote_process` |
| `GET` | `/api/discovery/physical` | `ScopeReadGuard` | *(M30b)* Query: `agent_id?`, `csg_endpoint?`, `group_id?`, `include_provisional?` (`bool`)（聚合 `Process`、`ServicePlacement` 与 `ProcessDependency`，缺省按 V4 仅汇总权威 `SHARED` 环境，按 V1/V2 过滤 `PRIVATE`/`PROVISIONAL`） | `200`: `{processes: []PhysicalProcessDTO, placements: []ServicePlacementDTO, dependencies: []ProcessDependencyDTO}`<br>`403/404` | - |
| `POST` | `/api/admin/migrations/csg-placeholder-modules` | `AdminOnly` | *(M30b)* Body: `{dry_run?: bool (默认 true), action?: "EXECUTE"\|"ROLLBACK" (默认 "EXECUTE")}`（安全清理旧 `CSG_DISCOVERED`/`MOD_*` 占位假模块并将服务/RPC 记录回退迁移至无模块态，落盘表 #36 `contract_mig_backups` 支持全量回滚） | `200`: `{mode, cleared_modules: int, migrated_services: int, rewritten_records: int, blocked_items: []{module_id, code, reason}, backup_batch_id?}`<br>`403/409` | `contract_admin:migrate_placeholders` |
| `POST` | `/api/discovery/quick-record` | `ScopeEnrollGuard` | *(M31)* Body: `{agent_id: uint64, process_keys: string[], name?: string, duration_sec?: int, max_frames?: int, csg_addr?: string, request_id: string}`（4 步 Saga：独立 `Enroll` ➔ 抢占 Agent 租约 ➔ 带 `target_pids[]` 建会话 ➔ 下发同步采集；同 `request_id` 幂等返回原会话并输出 `NEED_RECONNECT` 覆盖度告警） | `201/200`: `{session: RecordingSession, coverage_warnings: []CoverageWarningDTO}`<br>`403/404`；`409`: `LEASE_CONFLICT`（含持锁人信息）；`422`: `IDENTITY_AMBIGUOUS` / `LOW_CONFIDENCE_CONFIRM_REQUIRED` | `contract_discovery:quick_record` |
| `POST` | `/api/discovery/simulation-plan` | `ScopeReadGuard` | *(M31)* Body: `{agent_id: uint64, arch_process_id: uint64, csg_addr?: string}`（根据该进程下游订阅的传输制式与在线状态推荐 `PASSTHROUGH`/`CLIENT_INJECT`/`PUB_STUB`/`MOCK_SERVER` 并生成预填重放表单 DTO） | `200`: `{recommended_strategy: CSGReplayStrategy, rationale: string, prefill_replay_spec: object, downstream_statuses: []DownstreamLiveStatusDTO}`<br>`403/404` | - |
| `GET` | `/api/catalog/services` | `JWT` | *(M31/M48/M52)* Query: `state?` (`ALL\|SHADOW_LIVE\|UNCLAIMED_ORPHAN\|PHANTOM_PROTO\|VANISHED_CLAIMED\|PLACEMENT_DRIFT`), `proto_status?`, `golden_filter?` (`UNPROTECTED_CLAIMED\|PROTECTED\|UNPROTECTED`), `arch_process_id?`, `search?`, `page?, page_size?`（统一契约服务目录与权威 `SHARED` 环境五态雷达；按 `ADR-34` 输出运行期分层字段 `base_service_name`/`instance_name`/`is_default_instance` 与多包同名冲突候选 `proto_conflict_candidates`；自动按 V3 隐藏纯个人 `PRIVATE` 服务） | `200`: `{radar: FiveStateRadarDTO, items: PageResult<UnifiedServiceCatalogDTO>}`（融合物理放置数、认领态、`proto_service_name`/`proto_suggested_name`/`proto_conflict_candidates`、最近归因调用统计及零 `bytea` 聚合的 `golden_suite_count`/`golden_item_count`/`golden_method_coverage`/`latest_regression_status`） | - |
| `POST` | `/api/catalog/correlate` | `JWT` | *(M31/M52)* Body: `{service_ids?: uint64[]}`（触发 `ADR-34` 四级 `.pb` 自动撮合：Tier 1a 全名 / 1b 全限定前缀 / 1c 全库唯一短名自动 `EXACT` 绑定并触发多包同名冲突护栏；Tier 2 31B DOPRA 前缀 `HEURISTIC` 与 Tier 3 `>= 80%` `FINGERPRINT` 写 `proto_suggested_name` 待确认） | `200`: `{exact_matched: int, suggested_count: int, reloaded: bool}`<br>`403/404` | `contract_catalog:correlate` |
| `POST` | `/api/catalog/services/:id/confirm-proto` | `ModuleOwnerOrAdminGuard` | *(M31)* Path: `id`；Body: `{proto_service_name: string}`（确认采纳推荐或手动绑定的 `.pb` 服务全名并触发热重载；未认领服务可见用户可确认写 `P2` 审计，已认领服务限管理员或模块/子系统负责人写 **`AuditLevelP1`** 审计） | `200`: `ModuleService`<br>`400/403/404` | `contract_catalog:confirm_proto` |
| `GET` | `/api/arch/inbox` | `JWT` | *(M32/M52)* Query: `kind?` (`UNCLAIMED\|MULTI_HOST\|PLACEMENT_DRIFT\|MULTI_INSTANCE_CONTRACT\|DEP_SUGGESTION`), `arch_process_id?`, `search?`, `page?, page_size?`（仅聚合权威 `SHARED` 环境与 `CONFIRMED` 进程；按 `ArchProcess` 分组列出待认领、多宿主 `>=2` 放置、放置漂移、同 `.pb` 契约多实例聚合卡片 `contract_instance_groups` 及反向逻辑依赖建议，含 `ContractID` 与 Stage 2 推荐来源模块） | `200`: `{summary: InboxCountsDTO, process_groups: []InboxProcessGroupDTO, contract_instance_groups: []ContractInstanceGroupDTO, dep_suggestions: []DepSuggestionDTO}` | - |
| `POST` | `/api/arch/services/claim` | `ModuleOwnerOrAdminGuard` | *(M32)* Body: `{items: [{service_id: uint64, module_id: uint64, impl_key?: string}]}`（单宿主批量认领，实现 1 进程 : N 模块渐进收编；严格校验 I4：`SHARED ACTIVE` 放置须同属进程 `P` 且 `M.arch_process_id ∈ {NULL, P}`；自动回填 `M.arch_process_id`、入队 `REATTRIBUTE` 作业并写 `P1` 审计） | `200`: `{claimed_count: int, attribution_job_id?: uint64}`<br>`403`: 非目标模块/子系统负责人且非管理员；`404/409`；`422`: `CLAIM_PLACEMENT_MISMATCH` | `contract_arch:claim_services` |
| `POST` | `/api/arch/services/claim-multi-instance` | `AdminOnly` | *(M52 / ADR-34)* Body: `{proto_service_name: string, definer_module_id: uint64, convert_dependents_to_dispatch?: bool, items: [{service_id: uint64, module_id: uint64, impl_key: string}]}`（将同一 `.pb` 契约下多个运行期实例 `ModuleService` 原地认领并归并至同一 `ServiceContract`，严格校验 `module_id` / `impl_key` 互异、`definer_module_id` 为 `CONTRACT_LIB` 与 `I4` 放置一致性，保持各 `service_id` 不变，可选将历史直连依赖去重升级为 `DISPATCH`，入队 `REATTRIBUTE` 作业并写 `P1` 审计） | `200`: `{contract: ServiceContract, bound_services: []ModuleService, converted_dispatch_dep_count: int, attribution_job_id?: uint64}`<br>`400`: 参数/`impl_key`/契约名非法；`403`: 非 `contract_admin`；`404`: 服务或模块不存在；`409`: 已认领/`CONTRACT_LIB` 违例/`impl_key` 或 `module_id` 重复/`A-09` 冲突；`422`: `CLAIM_PLACEMENT_MISMATCH` | `contract_arch:claim_multi_instance` |
| `POST` | `/api/arch/services/split-multi-impl` | `AdminOnly` | *(M32)* Body: `{source_service_id: uint64, definer_module_id: uint64, implementations: [{arch_process_id: uint64, module_id: uint64, impl_key: string}]}`（将权威环境多宿主未认领服务拆分为 `ServiceContract` + 多实现并按 `arch_process_id` 迁移既有 `ServicePlacement`，入队 `REATTRIBUTE` 作业） | `200`: `{contract: ServiceContract, implementations: []ModuleService, attribution_job_id?: uint64}`<br>`400/403/404`；`409`: 违反 `A-09` 同进程互斥或 `definer_module_id` 非 `CONTRACT_LIB` | `contract_arch:split_multi_impl` |
| `POST` | `/api/arch/services/unclaim` | `ModuleOwnerOrAdminGuard` | *(M32)* Body: `{service_id: uint64}`（执行 `I6` 检查被引用拦截、`I7` 回退未认领或合并回既有身份并写 **`AuditLevelP1`** 审计） | `200`: `{action: "UNCLAIMED"\|"MERGED"\|"DELETED", service_id: uint64}`<br>`403/404`；`409`: `DEPENDENCY_REFERENCED`（附引用消费方清单） | `contract_arch:unclaim_service` |
| `POST` | `/api/arch/dependency-suggestions/decide` | `AdminOnly` | *(M32/M52)* Body: `{consumer_arch_process_id: uint64, service_id: uint64, decision: "APPROVE"\|"IGNORE"\|"VIOLATION", decision_scope?: "INSTANCE"\|"DISPATCH", consumer_module_id?: uint64, rationale?: string}`（`APPROVE` 时支持按 `INSTANCE` 创建直连依赖或按 `DISPATCH` 升级为契约分发依赖并自动清理冗余实例直连，调用 `ValidateDependencyGuard` 校验层级与成环；`IGNORE`/`VIOLATION` 落表 #34 抑制重复推荐） | `200`: `{decision: string, module_dependency_id?: uint64}`<br>`400/403/404`；`409`: `ERR_LAYER_VIOLATION` / `ERR_CYCLIC_DEPENDENCY` | `contract_arch:decide_dep_suggestion` |
| `GET` | `/api/attribution-jobs/:id` | `JWT` | *(M32)* Path: `id`（查询阶段 2 历史归因回补后台任务实时进度 `processed/total/cursor_session_id/status`） | `200`: `AttributionJobDTO`<br>`404` | - |
| `POST` | `/api/attribution-jobs/:id/cancel` | `JWT` | *(M32)* Path: `id`（创建人或管理员请求安全断点取消 `REATTRIBUTE` 回补任务，置 `CANCELLED` 并在下一批安全退出） | `200`: `AttributionJobDTO`<br>`403/404`；`409`: 任务已处于终态 | `contract_arch:cancel_attribution_job` |

---

## 3. 主从管控与二进制流交互契约 (`Server <-> Agent`)

> 载荷结构体与 56B 二进制信封布局详见 [`01-system-architecture.md` §4.2 & §4.3](../02-design/01-system-architecture.md)。Agent 所有接口均受源 IP 白名单中间件（`--allow-ips`）保护，非白名单源 IP 统一返回 `403 Forbidden`。

| 方向 | 协议 / 方法 | Agent 路由路径 | 请求头 / 载荷契约 | 状态码与响应契约 |
| :---: | :---: | :--- | :--- | :--- |
| `Server -> Agent` | `GET` | `/agent/v1/handshake` | Header: `X-Claim-Code?` (仅 Agent 显式启用认领码时必传), `X-Expected-Lease-Type` (`""\|"RECORDING"\|"REPLAY"`), `X-Expected-Lease-Ref` (`uint64`) | `200`: `HandshakeResp`（含 `BootID, ArmedProcessCount, ArmedDigest, CSGEndpoints[], TransportDrivers[]`；`TransportDrivers` 上报 `builtin-tcp` 与 `builtin-drt-uprobe` 宿主机实时就绪状态；若期望租约为 `""` 而本地持有孤儿录制/重放租约，则自动关闭活跃采集/重放并回退至 `ARMED` 预挂待命或全量清理）<br>`403`: 源 IP 不在白名单或 `X-Claim-Code` 不匹配 |
| `Server -> Agent` | `GET` | `/agent/v1/processes/discover` | 无（融合宿主机 `/proc` + L1 `rpcmon` + L2 `csgdlink.Sub`，自动过滤跨板 LDC 实例，补齐无 TCP 监听纯客户端与 `dophi_mesh://` 进程） | `200`: `{"items": []DiscoveredProcess}`（含 `PID, UID, ListenPort, Cmdline, ExeName, CSGDataPlane, CSGServices, CSGSubscriptions`） |
| `Server -> Agent` | `GET` | `/agent/v1/csg/topology` | Query: `csg_addr?`, `enrich_dlink?` (`bool`)（基于 `LocateCSGEndpoints` + `rpcmon.BuildReport` + 本机按需 `csgdlink.Sub` 执行单次只读全量拓扑快照，**严禁调用 `GET_BIND_ADDR`**） | `200`: `CSGTopologyReport`（含 `CSGAddr, UserID, DiscoveryMode, ServerNum, ClientNum, LocalServerCount, RemoteLDCServCount, Ports, Servers, Clients`）<br>`400`: `csg_addr` 非法；`503`: CSG 不可达或探针超时 |
| `Server -> Agent` | `PUT` | `/agent/v1/monitors/arm` | Body: `ArmStandbyReq{Revision: uint64, Processes: []ProcessMonitorSpec}`（幂等同步低频建连钩子预挂待命集合与目标 PID 默认全出站 `EgressProxy` `PASSTHROUGH` 纯透传监听，不挂载全局 `read/write` 钩子、**不挂载任何 `DRT_WriteBulk` uprobe**、**不占用 `activeLease` 排他租约**；通过 `/proc/<pid>/fd` 自有 Socket Inode 返回精准七态诊断；若 `Processes` 为空则关闭监听、卸载 `bpf_link` 并对存量透传连接平滑排空 `Graceful Drain`） | `200`: `{"revision": uint64, "armed_digest": string, "diagnostics": []ProcessDiagStatus}`<br>`409`: `Revision < lastAppliedRevision` 过期版本，或 Agent 当前持有活跃 `RECORDING`/`REPLAY` 租约禁止覆盖待命表<br>`503`: 缺少完整 eBPF 特权（返回 JSON `{"error", "diagnostics"}`，含 `CAP_DENIED`；注：Agent 启动默认 `--require-caps=true` 已前置校验拦截） |
| `Server -> Agent` | `GET` | `/agent/v1/monitors/diagnose` | 无（不改变探针状态，基于 `/proc/<pid>/fd` 自有 Socket Inode 实时复扫已挂载进程的 PID 与未代理直连出站连接数） | `200`: `{"revision": uint64, "armed_digest": string, "diagnostics": []ProcessDiagStatus}` |
| `Server -> Agent` | `PUT` | `/agent/v1/monitors/sync` | Body: `SyncMonitorReq{SessionID, MaxFrameBytes, MaxBufferBytes, Processes: []ProcessMonitorSpec}`（锁定本地 `RECORDING` 租约；`ProcessSpec` 携带可选 `CSGServiceNames`、`CSGAddr` 与 **`TargetPIDs []uint32`（M31 向后兼容多实例 PID 集合扩展，为空时退化为 `ResolvedPID`）**；通过 `pkg/transport.Registry` 分流启动采集：`builtin-tcp` 按序开启 `EgressProxy` `CAPTURING` 分帧（旁路挂载 `csgdlink.Observer` 识别 `"DLNK"` 上报 `0x08`）、预热存量入站 FD 并挂载入站读写钩子；`builtin-drt-uprobe` 对映射 `libdopra.so` 的目标进程集合（含 `ListenPort==0` 纯 `dophi_mesh://` 进程）按 PID 逐个动态挂载 `DRT_WriteBulk` uprobe） | `200`: `{"diagnostics": []ProcessDiagStatus}`<br>`409`: 与 Agent 当前内存 `activeLease` 冲突 (`SingleTenantGuard`)<br>`503`: 缺少 eBPF 特权或 TCP 入站 tracepoint 挂载失败（返回 JSON `{"error", "diagnostics"}`，含 `CAP_DENIED` / `INGRESS_UNAVAILABLE`，并回滚本次新占租约；注：Agent 启动默认 `--require-caps=true` 已前置校验拦截） |
| `Server -> Agent` | `DELETE` | `/agent/v1/monitors/:sessionId/processes/:processId` | Path: `sessionId, processId` | `200`: `{"removed":true,"remaining_processes":int}`（将该进程 `session_id` 置回 `0`、不断连回退 `EgressProxy` `PASSTHROUGH` 待命并摘除该 PID 的 `DRT_WriteBulk` uprobe；若活跃采集进程剩余为 0 则卸载入站读写钩子并释放本地 `RECORDING` 租约） |
| `Server -> Agent` | `POST` | `/agent/v1/monitors/:sessionId/stop` | Path: `sessionId`（主控停录必须严格携带路径参数 `:sessionId`） | `200`: `StopMonitorResp{CapturedFrames, DroppedFrames, BypassedSelfCount}`（先置 `session_id = 0` 并卸载入站读写钩子与全部 `DRT_WriteBulk` uprobe 链接 -> `200ms` 在途应答排空 -> 卸载 `csgdlink.Observer` 并将 `EgressProxy` 拨回 `PASSTHROUGH` 纯透传并清零 `activeSessionID` 且**不断开既有业务 TCP 长连接** -> 排空 WS 缓冲后发 `EVENT_SESSION_DRAINED` 并释放本地 `RECORDING` 租约） |
| `Server -> Agent` | `POST` | `/agent/v1/replays/execute` | Body: `ExecuteReplayReq{TaskID, ProcessSpec, TimeoutMs, CSGStrategy, CSGAddr, ExplicitDialAddr?, StrictDialTarget?, TriggerSource?, FallbackHostIP?, CSGSnapshots, BindAddrBegin?, BindAddrEnd?, BindAddrIP?, BindAckFormat?, IngressItems, ScopedEgressMocks, GlobalFallbackMocks, MngMocks}`（全策略复用 D1 四级运行时目标解析底座：`EXPLICIT` > `CSG_SUB` + `/proc` 交叉核验 > `L1_SCAN` > `DB_CACHE`；`ProcessSpec.ListenIP` 与 `FallbackHostIP` 支持非 loopback 网卡 IP 拨号及 `0.0.0.0` 回落；D4 预检核验 `resolved_pid` 存活/租户根/监听端口及 `target_pids_map` 托管一致性；启用 `REPLAY_MOCK` 零外泄守卫） | `200`: `{"status":"ARMED","diagnostics":ProcessDiagStatus,"csg_sandbox_report":CSGSandboxReport}`<br>`400`: 参数非法<br>`404`: `SERVICE_NOT_PUBLISHED`<br>`409`: 本地租约冲突、`WAITING_PROC` / `NEED_RECONNECT`、`PROCESS_NOT_ARMED`、`DIAL_TARGET_DRIFT`、`AMBIGUOUS_TARGET`（含 `candidates`）、`CSG_SERVICE_ALREADY_PUBLISHED`<br>`422`: 在线纯 `dophi_mesh://` SUT 需合入 K7 `cros_tcpadapter` (`CSG_DATAPLANE_MESH_UNSUPPORTED`)<br>`503`: 缺少完整 eBPF 特权（注：Agent 启动默认 `--require-caps=true` 已前置校验拦截） |
| `Server -> Agent` | `GET` | `/agent/v1/replays/:taskId/result` | Path: `taskId` | `200`: `ReplayTaskResultResp`（含 `Details` 入站明细、`ObservedEgressCalls` 重放期实测出站调用汇总及 `CSGSandboxReport`（含 D5 解析快照 `resolved_dial_addr`/`resolved_transport`/`resolved_pid`/`resolved_csg_endpoint`/`resolve_source`/`registered_dial_addr`/`dial_target_adapted` 与沙箱记录））；`404`: 任务不存在 |
| `Server -> Agent` | `POST` | `/agent/v1/replays/:taskId/cancel` | Path: `taskId` | `200`: `{"cancelled":true}`（立即断开注入连接与被接管 Mock 连接、执行五出口清理 `Unpub` 桩服务并关闭 `MockCSGServer`、释放本地 `REPLAY` 租约并恢复原 `ARMED` 待命映射） |
| `Server -> Agent` | `POST` | `/agent/v1/purge` | 无（主控启动恢复、管理员强制解锁或紧急全卸载调用；注：5m 心跳失联走 `Graceful Drain` 排空，而 `/purge` 与 `SIGINT/SIGTERM` 走立即硬关闭） | `200`: `{"purged":true}`（幂等硬关闭全部代理/Mock 连接与端口、全量 `Unpub` 并关闭 `MockCSGServer`、调用 `transport.Registry.CloseAll()` 与 `link.Close()` 卸载全部 Socket eBPF 与 uprobe 探针、清空 Maps 与 `armedSpecs`、重置本地租约） |
| `Agent -> Server` | `WS (Binary)` | `/agent/v1/stream` | WebSocket 二进制帧：56B 大端 `EnvelopeHeader` (`Magic=0x4354 "CT"`, `ProtoVer=1`, `EventType=0x01..0x08`, **偏移 `26` `TransportProto=0\|1(TCP)\|4(MESH)`**, 偏移 `27` `Reserved=0`；`0x08` 为 `EVENT_CSG_OBSERVATION` JSON 观测载荷，采集帧保证 `SessionOrTaskID > 0` 且 `Direction` 恒定为 `1=INGRESS` 或 `2=EGRESS`) + 变长载荷 | `101 Switching Protocols`（单帧读取上限 `MaxFrameBytes + 56 + 1024`） |

---

## 14. 平台代码仓共享与四段式 Proto 流水线 API (`ADR-26` / `M33 ~ M36` & `ADR-26 r4 / ADR-27` / `M37 ~ M39`)

> **r4 / M37 路由下线清单**：以下独立建删与手工导入/关联路由已正式下线（返回 `404`），`code-bench` `repositories` 为平台代码仓唯一真值源：
> - ~~`POST /api/git-repos`~~（已下线）
> - ~~`DELETE /api/git-repos/:id`~~（已下线，改为 `PUT /api/git-repos/:id/governance` 或 `PUT /api/git-repos/:id` 停用采集 `sync_enabled=false`）
> - ~~`POST /api/git-repos/:id/link-platform`~~（已下线，升级迁移自动归并）
> - ~~`GET /api/git-repos/platform-discover`~~（已下线，改为零勾选全量自动对齐）
> - ~~`POST /api/git-repos/platform-import`~~（已下线，改为 `POST /api/git-repos/sync-all`）

| 方法 | 路径 | 权限 | 请求参数 / 载荷 | 响应与错误码 |
| :--- | :--- | :---: | :--- | :--- |
| `GET` | `/api/git-repos` | `Auth` | Query: `proto_status`, `service_group`, `sync_enabled`, `last_sync_status`, `search`, `page`, `page_size` | `200`: 标准分页返回平台共享契约仓台账（含只读平台元数据 `service_group`/`department_name`/`owner_id`、6 态 `proto_status`、方案 A 目标导出目录与文件统计） |
| `POST` | `/api/git-repos/sync-all` | `Admin` | Body: `{ scope?: "ALL"\|"DEPARTMENT"\|"SERVICE_GROUP"\|"FAILED_ONLY"\|"SELECTED", cache_policy?: "CACHE_ONLY"\|"FETCH_MISSING", department_id?, service_group?, repo_ids?, force_recompile?, sync? }` | `202`: 对齐 `repositories` 并持久化创建 `contract_proto_sync_jobs` 异步批量执行（`FETCH_MISSING` 在 `shared_write_enabled=false` 时返 `400`）+ `P2` 审计；实时推送 SSE `proto_sync_job.progress` |
| `GET` | `/api/git-repos/sync-summary` | `Auth` | 无 | `200`: 返回 `platform_active_total`、6 态计数、`shared_write_enabled`、`service_groups[]` 及最近一次 `latest_job` |
| `GET` | `/api/git-repos/sync-jobs/:jobId` | `Auth` | Path: `jobId` | `200`: 返回批处理任务进度、各状态计数与失败仓明细 `error_summary` |
| `PUT` | `/api/git-repos/:id/governance` | `Admin` | Body: `{ sync_enabled?, sync_strategy?, export_target_subsystem?, export_target_repo_dir?, strip_prefixes?, path_rewrites?, collect_globs?, exclude_globs?, disabled_rules?, regex_rewrites?, import_rewrites?, exempt_files?, quarantined_files? }` | `200`: 更新单仓契约治理配置并回收停用仓 `clean/` 软链 + `P2` 审计；全局 `(effective_subsystem, effective_repo_dir)` 碰撞返 `409 Conflict`；仓内路径裁剪碰撞或正则非法返 `400` |
| `POST` | `/api/git-repos/:id/governance/dry-run` | `Auth` | Body: 同 `PUT /api/git-repos/:id/governance`（可选试算覆盖载荷） | `200`: 零网络、零写盘试算返回路径对照表、碰撞列表、源码清理 Unified Diff 与语法通过率前后对比（`409`/`400` 校验碰撞或透出 `collisions`） |
| `GET` | `/api/proto-governance/config` | `Auth` | 无 | `200`: 返回当前生效 `proto-governance/v1` 配置文档（`revision`/`config_sha256`）与内置规则元数据 `builtin_rules`（`NORM-001`~`NORM-005`） |
| `PUT` | `/api/proto-governance/config` | `Admin` | Body: `proto-governance/v1` 完整 JSON 文档 | `200`: 校验 Schema/正则/全局 409 碰撞并持久化新版本快照及回写单仓治理字段 + `P1` 审计 |
| `POST` | `/api/proto-governance/dry-run` | `Auth` | Body: `proto-governance/v1` 完整 JSON 文档（可选 `repo_ids[]`） | `200`: 全局目录碰撞校验 + 受影响仓库免网络 Dry-Run 汇总与样例 Diff |
| `POST` | `/api/proto-governance/apply-and-renormalize` | `Admin` | Body: `{ config?: GovernanceConfigDoc, repo_ids?: number[], force_recompile?: boolean }` | `200`: 应用配置（若提供）并批量免网络重清洗受影响仓库（Stage B~D），原子切换 `protos/clean/` + `P1` 审计 |
| `POST` | `/api/git-repos/batch-sync` | `Admin` | Body: `{ repo_ids?: number[], branch?: string, force_recompile?: boolean }` | `202`: 经 `SyncScheduler` 并发限速派发批量四段式流水线同步 |
| `POST` | `/api/git-repos/:id/re-normalize` | `Admin` | Body: `{ bundle_id?: number, force?: boolean }` | `200`: 直接基于 DB `raw` 快照重跑 Stage B~D（零网络 `git fetch`）并返回流水线报告 |
| `GET` | `/api/git-repos/baseline-report` | `Auth` | 无 | `200`: 全平台基线报告（`total_repos`, `whitelist_files`, `normalized_files`, `quarantined_files`, `syntax_pass_rate`, `compile_pass_rate`, `error_distribution`, `repos[]`） |
| `GET` | `/api/git-repos/arch-suggestions` | `Auth` | 无 | `200`: 结合 `repositories.service_group` 与 `owner_id` 推荐架构 `Subsystem` / `Module` 归属列表 |
| `GET` | `/api/proto-files/tree` | `Auth` | Query: `view` (`subsystem` \| `package`), `summary_only` (`bool`), `expand_repo_id`, `expand_package`, `subsystem`, `search`, `pipeline_status`, `include_deleted` | `200`: 双视图树响应；`summary_only=true` 仅返回分组摘要与计数，按需展开指定仓库/包明细，默认过滤 `sync_enabled=false` |
| `GET` | `/api/proto-files/:id/content` | `Auth` | Query: `version` | `200`: 扩展返回 `raw_content`、`line_map`、`pipeline_status`、`status_reason`、`normalizer_version`、`is_external_copy` |
| `GET` | `/api/proto-import-owners` | `Auth` | Query: `search`, `source`, `page`, `page_size` | `200`: 分页返回逻辑导入归属清单 |
| `PUT` | `/api/proto-import-owners` | `Admin` | Body: `{ logical_path, owner_git_repo_id, owner_bundle_id, source? }` | `200`: Upsert 权威提供方（写入 `MANUAL` 并标记非权威同哈希副本 `is_external_copy=true`）+ `P1` 审计 |
| `DELETE` | `/api/proto-import-owners/:id` | `Admin` | Path: `id` | `200`: 删除归属记录 + `P1` 审计 |
| `GET` | `/api/proto-conflicts` | `Auth` | 无 | `200`: 返回 `import_ambiguities`（同逻辑路径多提供方）与 `symbol_conflicts`（全限定符号内容分歧） |
| `POST` | `/api/proto-conflicts/resolve` | `Admin` | Body: `{ kind: "IMPORT" \| "SYMBOL", logical_path?, symbol_full_name?, owner_git_repo_id, owner_bundle_id }` | `200`: 落定 `contract_proto_import_owners (MANUAL)` 并更新非权威副本标记 + `P1` 审计 |
| `POST` | `/api/webhooks/git-sync/:repoId` | `Secret` | Header: `X-Gitlab-Token` / `X-Hub-Signature-256` / `X-Gitea-Signature`; Body: `{ branch?, ref? }` | `202`: 常量时间验签通过后经 `SyncScheduler` 触发增量同步（显式 `commonAudit.Skip`） |
| `POST` | `/api/proto-governance/reconcile-pool` | `Admin` | *(M42 / ADR-28)* Body: `{ closure_only?: boolean, enable_r7_auto_fix?: boolean, max_r7_rounds?: number, enable_r8_quarantine?: boolean, max_r8_rounds?: number, codes_dir?: string, sync?: boolean }` | `202`（`sync=true` 同步等待并返回 `200` 含 `run` 与 `report`）: 异步触发全池 Stage C+ 协调（R1~R4 + R7 + R8）与 `protos/workspace/` 原子切换落盘，实时推送 SSE `proto_pool_reconcile.progress` + `P2` 审计 (`contract_git:pool_reconcile`) |
| `GET` | `/api/proto-governance/reconcile-runs/latest` | `Auth` | *(M42 / ADR-28)* 无 | `200`: 返回最近一次 `contract_proto_pool_reconcile_runs` 记录及解析后的 `report`（尚无记录时返回 `{"run": null, "report": null}`） |
| `GET` | `/api/proto-governance/reconcile-runs/:id` | `Auth` | *(M42 / ADR-28)* Path: `id` | `200`: 返回指定协调运行摘要与完整结构化 `report`；不存在返 `404` |
| `POST` | `/api/proto-governance/auto-fixes/promote` | `Admin` | *(M42 / ADR-28)* Body: `{ run_id?: number, fixes: [{ file_path, fix_kind, old_import?, new_import, repo_id?, bundle_id? }] }` | `200`: 将选中的 R7 自动修复项持久化固化写入激活 `contract_proto_governance_configs` 的 `global.import_rewrites`（`fix(a)/fix(b)/fix(c)`）或 `contract_proto_import_owners (MANUAL)`（`variant_swap`）+ `P1` 审计 (`contract_git:promote_auto_fixes`) |
| `GET` | `/api/proto-files` | `Auth` | *(M40~M42 增强)* 新增 Query: `in_service_closure`, `is_uservice_source`, `is_harvested_base` | `200`: 列表与 DTO 同步返回 `clean_rel_path`、`is_uservice_source`、`in_service_closure`、`is_harvested_base`、`auto_fix_count` |
| `GET` | `/api/proto-files/tree` | `Auth` | *(M40~M42 增强)* 新增 Query: `in_service_closure`, `is_uservice_source` | `200`: 双视图树支持仅展示服务依赖闭包节点，节点 DTO 同步返回 `clean_rel_path` 与 ADR-28 状态徽标字段 |
| `POST` | `/api/proto-governance/dry-run` & `/api/git-repos/:id/governance/dry-run` | `Auth` | *(M40 增强)* 同原试算参数 | `200`: 新增返回 `logical_path`、去 `/pg` 前后对比、`pool_strip_collisions`（全池剥离碰撞检测）、`is_uservice_source`、`line_map` 及 `NORM-006` Diff 预览 |

---

## 15. 四阶段可视化流水线闭环与完全自封闭发布 API (`ADR-29` / `M43 ~ M45`)

> **M43 / ADR-29 完全自封闭路由下线与增强清单**：
> - ~~`POST /api/proto-schemas`~~（已下线，返回 `404`，严禁外部 `.pb` 手工上传入池）
> - ~~`POST /api/proto-schemas/compile`~~（已下线，返回 `404`，严禁外部 `.proto` 在线直编入池）
> - `POST /api/proto-schemas/:id/activate` & `POST /api/proto-schemas/batch-activate`：新增来源守卫，目标版本为 `UPLOAD_PB` 或 `ONLINE_COMPILE` 时返回 **`422 SCHEMA_SOURCE_ARCHIVED`**。
> - `POST /api/git-repos/sync-all`：新增布尔参数 `skip_compile`（默认 `true`），仅执行 Stage A+B 采集清洗；`POST /api/git-repos/:id/sync` 与 Git Sync Webhook 编译产物强制 `auto_activate = false`。
> - **新增 SSE 事件**（复用 `GET /api/events`）：`proto_pipeline.progress`（一键四阶段编排进度）与 `proto_publish.progress`（阶段 ④ 单仓拓扑发布进度）。

| 方法 | 路径 | 权限 | 请求参数 / 载荷 | 响应与错误码 |
| :--- | :--- | :---: | :--- | :--- |
| `GET` | `/api/proto-pipeline/overview` | `Auth` | 无 | `200`: 聚合返回 4 阶段实时统计摘要、各阶段水位时间戳/配置版本、全局流水线锁持有状态（`lock_holder`）与 Stale 漂移标记（`normalize_stale`、`reconcile_stale`、`publish_stale` 及具体原因列表）、当前 `publish_mode` 与未确认冲突数 |
| `POST` | `/api/proto-pipeline/run` | `Admin` | Body: `{ from_stage?: "COLLECT_NORMALIZE"\|"RECONCILE"\|"PUBLISH", cache_policy?: "CACHE_ONLY"\|"FETCH_MISSING", force_recompile?: boolean, sync?: boolean }` | `202`（`sync=true` 等待完成返 `200`）: 获取全局流水线锁后按序执行编排任务并持久化 `contract_proto_pipeline_runs`，推送 `proto_pipeline.progress` + `P2` 审计；锁被占用返 `409 PIPELINE_LOCKED`（含当前持锁作业 ID） |
| `GET` | `/api/proto-pipeline/runs/:id` | `Auth` | Path: `id` | `200`: 返回流水线编排任务及关联 `sync_job` / `reconcile_run` / `publish_run` 摘要；不存在返 `404` |
| `POST` | `/api/proto-pipeline/publish` | `Admin` | Body: `{ bundle_ids?: number[], subsystem?: string, force_recompile?: boolean, sync?: boolean }` | `202`（`sync=true` 返 `200` 含 `run`）: 校验 `input_fingerprint` 后执行阶段 ④ 单仓拓扑编译发布并推送 `proto_publish.progress` + `P2` 审计；收敛输入过期返 `409 RECONCILE_STALE`；锁占用返 `409 PIPELINE_LOCKED` |
| `GET` | `/api/proto-pipeline/publish-runs/latest` | `Auth` | 无 | `200`: 返回最近一次 `contract_proto_publish_runs` 详情（含 `breaking_items`、`pending_upstream_items`、`auto_resolved_risks`、`bundle_results`）；无记录返回 `{"run": null}` |
| `GET` | `/api/proto-pipeline/publish-runs/:id` | `Auth` | Path: `id` | `200`: 返回指定发布批次完整报告；不存在返 `404` |
| `POST` | `/api/proto-pipeline/publish-runs/:id/approve-breaking` | `Admin` | Body: `{ schema_ids: number[], breaking_reason: string }`（`breaking_reason` 去空白后不少于 `8` 字符） | `200`: `P1` 审计并强制激活指定 `BLOCKED_BREAKING` 草稿、重建 `protodoc`、触发被覆盖归档资产停用，并自动为其 `PENDING_UPSTREAM` 下游补发增量发布（返回 `approved_schemas` 与 `downstream_publish_run`）；参数不合法返 `400` |
| `POST` | `/api/proto-pipeline/publish-runs/:id/confirm-preview` | `Admin` | Path: `id` | `200`: 在 `PREVIEW` 模式下对 `PREVIEW_READY` 发布批次按同一拓扑分层与挂起传播规则批量确认激活并重建 `protodoc` + `P2` 审计；非 `PREVIEW_READY` 返 `409` |
| `GET` | `/api/proto-pipeline/archived-schemas` | `Auth` | 无 | `200`: 返回历史归档外部来源（`UPLOAD_PB` / `ONLINE_COMPILE`）对账清单，含 `is_active`、总服务数、已被生效 Git 来源覆盖的服务数、覆盖率与未覆盖服务名列表（路由 `/api/proto-pipeline/archived-external-schemas` 同义提供） |

---

## 16. 噪音降噪、非阻断破坏性变更审计与已下线路由清单 (`ADR-25` / 后 M45 演进)

### 16.1 全链路降噪配置接口 (`ADR-25`)

| 方法 | 路径 | 权限 | 请求参数 / 载荷 | 响应与错误码 |
| :--- | :--- | :---: | :--- | :--- |
| `GET` | `/api/noise-rules` | `JWT` | 无 | `200`: 返回 `EffectiveNoiseConfigDTO`（`product_id`、`global_rules`、`product_rules`、`marked_services[]`、`effective_rules` 合并去重结果及管理设置推荐模板 `preset_templates[]`） |
| `POST` | `/api/admin/noise-rules/append` | `AdminOnly` | Body: `{ rule: string, scope?: "global" \| "", confirm_dependency_conflict?: bool }`（`rule` 必填，受 `MaxNoiseRules = 200` 与 `MaxNoiseRuleLen = 160` 约束） | `200`: 去重保序追加至对应产品或全局 `noise_service_rules` + `P1` 审计（`module_settings:append_noise_rule`），返回更新后的 `EffectiveNoiseConfigDTO`<br>`409`: 未传 `confirm_dependency_conflict: true` 且规则命中活跃静态架构依赖时，返回 `{ code: "NOISE_RULE_DEPENDENCY_CONFLICT", error, conflicts: []NoiseDependencyConflictDTO }` |

> **录制与调用链查询扩展 & 噪音依赖冲突二次确认守卫**：
> - `POST /api/recording-sessions` 接收 `noise_filter_enabled` 与 `noise_exclude_rules`（Agent `SyncMonitorReq.exclude_rules` 下发）；`GET /api/recording-sessions/:id/call-chains` 与 `/api/rpc-records` 支持 `hide_noise`（默认 `true`）与 `exclude_services` 视图过滤。
> - `PUT /api/admin/settings`（修改 `noise_service_rules` 或 `product.<id>.noise_service_rules`）以及 `POST /api/arch/modules/:id/services` / `PUT /api/arch/module-services/:serviceId`（开启 `is_noise_service`）复用同一 `409 NOISE_RULE_DEPENDENCY_CONFLICT` 守卫（传入 `confirm_dependency_conflict: true` 可二次确认通过）。

#### 16.1.1 产品级基础设施公共兜底 Mock 夹具接口 (`handlers/infra_mock_handler.go`)

用于为异常路径/框架冷依赖等健康录制期未上线缆的只读查询提供零外泄兜底响应（按当前产品域隔离，命中记 `INFRA_FALLBACK_HIT`）：

| 方法 | 路径 | 权限 | 请求参数 / 载荷 | 响应与错误码 |
| :--- | :--- | :---: | :--- | :--- |
| `GET` | `/api/infra-mocks` | `JWT` | 无（按 `X-Product-Id` 过滤当前产品） | `200`: `{ items: []InfraMockFixture, total: int }` |
| `POST` | `/api/infra-mocks` | `AdminOnly` | Body: `{ service_name?, operation?, status_code?, rsp_payload_json?, source_record_id?, enabled?, description? }`（支持传入 `source_record_id` 从非截断成对 `RpcRecord` 导入，或基于激活 Proto / 空 `{}` JSON 合成双帧） | `201`: `InfraMockFixture` + `P1` 审计（`infra_mock_fixture:create_infra_mock`）<br>`400`: 载荷/Proto 校验失败或源记录缺帧；`404`: 源记录不存在；`409`: 同产品 `(service_name, operation)` 已存在 |
| `PUT` | `/api/infra-mocks/:id` | `AdminOnly` | Path: `id`；Body: `{ status_code?, rsp_payload_json?, enabled?, description? }` | `200`: `InfraMockFixture` + `P1` 审计（`infra_mock_fixture:update_infra_mock`）<br>`400/403/404` |
| `DELETE` | `/api/infra-mocks/:id` | `AdminOnly` | Path: `id` | `200`: `{ deleted: true }` + `P1` 审计（`infra_mock_fixture:delete_infra_mock`）<br>`400/403/404` |

### 16.2 非阻断上线破坏性变更审计接口 (`handlers/breaking_audit_handler.go`)

契约入库发布（`PIPELINE_PUBLISH`）与激活（`MANUAL_ACTIVATE` / `BATCH_ACTIVATE` / `AUTO_ACTIVATE`）阶段取消破坏性变更硬阻断，检出的不兼容变更转为异步/即时审计事件统一归口规范台处置：

| 方法 | 路径 | 权限 | 请求参数 / 载荷 | 响应与错误码 |
| :--- | :--- | :---: | :--- | :--- |
| `GET` | `/api/breaking-change-events` | `JWT` | Query: `status` (`OPEN` \| `ACKNOWLEDGED`), `attribution_status` (`UNATTRIBUTED` \| `PIPELINE_OR_DEP_CHANGE` \| `MANUAL_ROLLBACK` \| `MR_FAILED_MERGED` \| `DIRECT_PUSH_SUSPECTED` \| `MR_OVERRIDDEN` \| `MR_PASSED_UNDETECTED`), `source`, `publish_run_id`, `q`, `page`, `page_size` | `200`: 标准分页返回 `{ items: BreakingChangeEventDTO[], total, open_count, page, page_size }`（含 `from_commit_sha`/`to_commit_sha`、`attribution_status`/`attribution_summary`/`attributed_at`、`primary_mr_run_id`/`primary_mr_iid`/`related_mr_run_ids`；默认未确认 `OPEN` 置顶按 `id DESC` 排序） |
| `GET` | `/api/breaking-change-events/:id` | `JWT` | Path: `id` | `200`: 返回单条 `BreakingChangeEventDTO`（含 `breaking_rules[]`、`affected_dependents[]` 与 MR 溯源字段）；不存在返 `404` |
| `POST` | `/api/breaking-change-events/:id/acknowledge` | `AdminOnly` | Path: `id`; Body: `{ note?: string }` | `200`: 置为 `ACKNOWLEDGED` 并记录 `acknowledged_by/name/at/note` + `P1` 审计（`breaking_change_event:acknowledge`） |
| `POST` | `/api/breaking-change-events/batch-acknowledge` | `AdminOnly` | Body: `{ ids: uint64[], note?: string }`（`1..200` 条） | `200`: 批量将指定 `OPEN` 事件置为 `ACKNOWLEDGED` + `P1` 审计，返回 `{ acknowledged_count }` |
| `POST` | `/api/breaking-change-events/:id/reattribute` | `AdminOnly` | Path: `id` | `200`: 重新执行七态 MR 归因计算并返回最新 `BreakingChangeEventDTO` + `P2` 审计（`breaking_change_event:reattribute`）；`403/404` |
| `POST` | `/api/breaking-change-events/reattribute-batch` | `AdminOnly` | Body: `{ ids?: uint64[], only_unattributed?: bool }` | `200`: 批量触发重算（默认处理 `ids` 或 `attributed_at IS NULL` 的最多 100 条事件）+ `P2` 审计，返回 `{ processed_count, updated_count }` |

### 16.3 全站已正式下线历史路由汇总（统一返 `404`）

- **外部入池下线（`ADR-29` 完全自封闭）**：~~`POST /api/proto-schemas`~~、~~`POST /api/proto-schemas/compile`~~（历史 `UPLOAD_PB`/`ONLINE_COMPILE` 激活返 `422 SCHEMA_SOURCE_ARCHIVED`）。
- **独立 Git 仓下线（`ADR-26 r4 / ADR-27`）**：~~`POST /api/git-repos`~~、~~`DELETE /api/git-repos/:id`~~、~~`POST /api/git-repos/:id/link-platform`~~、~~`GET /api/git-repos/platform-discover`~~、~~`POST /api/git-repos/platform-import`~~。
- **假模块导入下线（`ADR-24 / M31`）**：~~`POST /api/agents/:id/csg/import-blueprint`~~（已由 `POST /api/discovery/enroll` 与 `/architecture` 收件箱认领替代）。

---

## 17. 全产品域上下文、逻辑只读树、N:M 绑定与智能推荐接口契约 (`ADR-36` / `M53 ~ M57`)

### 17.1 统一产品上下文协议 (`ProductContextMiddleware`) & 分产品 CI Token

1. **解析优先级**：`HTTP Header X-Product-Id` > `URL Query ?product_id=`；校验 `architecture_elements` 中存在且 `type = 'product'`。
2. **单产品兜底**：配置 `arch.auto_select_single_product = true`（默认 `true`）且库中恰有 1 个 `product` 节点时自动回退选中；多产品未传参返 `400 PRODUCT_CONTEXT_REQUIRED`；非法或不存在返 `400`/`404`；跨产品按 ID 访问单资源返 `403`/`404`（IDOR 熔断）。
3. **免产品全局接口**：`/api/health`、`/api/auth/*`、`/api/me`、`/api/password`、`/api/users`、`/api/arch/products`、`/api/admin/settings`、`/api/check-rules*`、`/api/vocabulary-terms*`、`/api/webhooks/*`（由 `platform_repo_id` 自动定域 `product_id`）。
4. **`CIOrAdminGuard` 升级**：携带 `X-Contract-CI-Token` 时查询 `contract_product_ci_tokens`（SHA-256 常量时间比对 + 限流），认证通过后直接由 Token 归属派生可信 `product_id` 注入上下文（不信任调用方传入的 `X-Product-Id`）；`POST /api/admin/ci-token/rotate` 与 `DELETE /api/admin/ci-token` 按当前产品上下文轮换/吊销。

### 17.2 新增与改造核心控制面路由

| 方法 | 路径 | 权限 | 请求参数 / 载荷 | 响应与错误码 |
| :--- | :--- | :---: | :--- | :--- |
| `GET` | `/api/arch/products` | `JWT` | 无 | `200`: 返回平台所有 `product` 节点及关联子系统/模块/Agent/Schema 统计摘要 |
| `GET` | `/api/arch/elements/tree` | `JWT` + `ProductCtx` | 可选 `search` | `200`: 实时组装当前产品 `code-bench` 四级树（兼容 `module` 直挂 `subsystem`），叠加 `ArchProfile`、已绑进程数、已认领服务数、推荐气泡数及 `DETACHED` 孤儿清单 |
| `PUT` | `/api/arch/profiles/:elementId` | `AdminOnly` + `ProductCtx` | Body: `{ layer_level?: int, module_kind?: "BUSINESS"\|"CONTRACT_LIB" }` | `200`: 校验同产品与 `ACTIVE` 状态（切为 `CONTRACT_LIB` 前校验无绑定进程），幂等 Upsert `contract_arch_profiles` |
| `GET` | `/api/arch/bindings` | `JWT` + `ProductCtx` | Query: `module_element_id?`, `arch_process_id?`, `binding_source?` | `200`: 返回当前产品 `Module ↔ ArchProcess` N:M 绑定列表（含模块名与进程名/状态） |
| `POST` | `/api/arch/bindings` | `ElementOwnerOrAdmin` + `ProductCtx` | Body: `{ module_element_id, arch_process_id, binding_source?, confidence?, artifact_hint? }` | `201`/`200`: 校验同产品、`ACTIVE` 且非 `CONTRACT_LIB`，幂等写入绑定 |
| `POST` | `/api/arch/bindings/batch` | `ElementOwnerOrAdmin` + `ProductCtx` | Body: `{ items: [{ module_element_id, arch_process_id, ... }] }` | `200`: 批量事务写入并返回创建/幂等跳过统计 |
| `DELETE` | `/api/arch/bindings/:id` | `ElementOwnerOrAdmin` + `ProductCtx` | Path: `id` | `200`: 校验同产品与权限后删除绑定；不存在或跨产品返 `404`/`403` |
| `GET` | `/api/arch/binding-recommendations` | `JWT` + `ProductCtx` | Query: `only_mine?`, `arch_process_id?`, `module_element_id?` | `200`: 返回基于可执行产物和 Proto 归属的推荐清单（`process_module_recs[]` 与 `service_claim_recs[]`，只计算不写库） |
| `POST` | `/api/arch/binding-recommendations/confirm` | `ElementOwnerOrAdmin` + `ProductCtx` | Body: `{ items: [{ kind, module_element_id, arch_process_id?, service_id?, binding_source?, confidence?, artifact_hint? }] }` | `200`: 一键批量确认进程绑定与/或服务认领 |
| `POST` | `/api/arch/binding-recommendations/ignore` | `JWT` + `ProductCtx` | Body: `{ keys: string[] }` | `200`: 将忽略键持久化至 `product.<id>.ignored_binding_recs` |
| `GET` | `/api/arch/inbox` | `JWT` + `ProductCtx` | Query: `only_mine?` | `200`: 扩展返回 `detached_profiles[]` 与智能推荐绑定摘要 |
| `POST` | `/api/arch/services/claim` | `ElementOwnerOrAdmin` + `ProductCtx` | Body 新增 `auto_bind_process?: bool` | `200` / `422 CLAIM_PLACEMENT_MISMATCH`: 执行 `I4'` 集合校验，支持自动补绑宿主差集 |
| `GET` | `/api/arch/topology/graph` | `JWT` + `ProductCtx` | Query: `view=LOGICAL\|PHYSICAL`, `env_agent_id?`, `group_mode=SUBSYSTEM\|PROCESS_GROUP` | `200`: 逻辑视图输出 `HYBRID_PROCESS`（附 `shared_process_ids`）且兼容无 `group`；物理视图默认按所绑逻辑 `subsystem` 动态聚类 |
| `GET` | `/api/events` | `JWT` + `ProductCtx` | Query: `product_id?`, `session_id?`, `task_id?` | `200 SSE`: 按 `(userID, productID)` 过滤实时推送事件 |

### 17.3 ADR-36 新增正式下线路由（`M54` / `M55` 起统一返 `404`）

- **逻辑架构自建写入口与旧单进程绑定**：~~`POST/PUT/DELETE /api/arch/subsystems*`~~、~~`POST/PUT/PATCH/DELETE /api/arch/functional-groups*`~~、~~`POST/PUT/DELETE /api/arch/modules*`~~、~~`POST /api/arch/modules/:id/process-binding`~~（已统一由 `code-bench` 与 `/api/arch/bindings*` 替代）。
- **历史过渡迁移入口**：~~`POST /api/admin/migrations/csg-placeholder-modules`~~（零存量部署下随 `contract_mig_backups` 一并移除）。

---

## 18. 业务仓 Proto 源码源头整改与自动化执行契约 API (`ADR-35` / `M58 ~ M60`)

### 18.1 `RemediationAuthGuard` 与分产品 `X-Remediation-Token` 鉴权

1. **双模鉴权**：支持平台 JWT（经 `ProductContextMiddleware` 注入产品域）或自动化修复脚本专用 `X-Remediation-Token` 请求头（查 `contract_product_remediation_tokens` SHA-256 常量时间比对 + 限流，直接从 Token 派生可信 `product_id`，忽略伪造的 `X-Product-Id`）。严禁 URL Query 传 Token（返 `401`）。
2. **权限分工**：`remediation_executor`（Token 角色）仅可只读拉取本产品已冻结计划（`APPROVED` / `PARTIALLY_APPROVED`）及上报 `ExecutionReport v1`，无权修改决策、冻结方案或写入豁免配置；跨产品 `:plan_id` 访问一律返回 `404`。

### 18.2 核心接口清单

| 方法 | 路径 | 权限 | 请求参数 / 载荷 | 响应与错误码 |
| :--- | :--- | :---: | :--- | :--- |
| `POST` | `/api/admin/remediation-token/rotate` | `AdminOnly` + `ProductCtx` | Body: `{ description?: string }` | `200`: 轮换当前产品整改执行器 Token，明文 `remediation_token` 仅返回一次并写 `P1` 审计（脱敏仅记 `token_hint`） |
| `DELETE` | `/api/admin/remediation-token` | `AdminOnly` + `ProductCtx` | 无 | `200`: 吊销当前产品 `X-Remediation-Token` 并写 `P1` 审计 |
| `POST` | `/api/remediation/plans/generate` | `AdminOnly` + `ProductCtx` | Body: `{ wave?: "WAVE_1", subsystem_element_id?: uint, git_repo_ids?: uint64[], force_refresh?: bool }` | `200`: 生成前轻量对齐既有平台仓归属，在当前 `product_id` 域内为已归属仓生成/刷新 `DRAFT` 整改计划，返回 `{ plans[], skipped_unassigned_repo_ids[], total_candidate_repos, created_count, reused_count, skipped_no_proto_count, skipped_clean_count }` |
| `GET` | `/api/remediation/plans` | `RemediationAuthGuard` | Query: `status?`, `wave?`, `subsystem_element_id?`, `git_repo_id?`, `risk_level?`, `q?`, `page?`, `page_size?` | `200`: 分页返回本产品整改计划摘要（`remediation_executor` 仅返回 `APPROVED`/`PARTIALLY_APPROVED`）；附 `is_base_commit_stale` 与 `can_approve` |
| `GET` | `/api/remediation/plans/:plan_id` | `RemediationAuthGuard` | Path: `plan_id`; Query: `format?` (`json`\|`markdown`) | `200`: 返回完整 `RemediationPlan v1`（附 `executions[]` 与 `can_approve`）或 `text/markdown` 评审报告；跨产品或不存在返 `404` |
| `POST` | `/api/remediation/plans/:plan_id/decisions` | `ElementOwnerOrAdmin` + `ProductCtx` | Body: `{ decisions: [{ item_id, decision: "APPROVED"\|"REJECTED"\|"DEFERRED", reject_reason?, add_repo_exempt?, exempt_scope? }] }` | `200`: 校验祖先链 `owner_id` 与冻结不可变性（已冻结返 `409`）；`REJECTED` 必填理由，支持沉淀 `ExemptFiles`/`DisabledRules` |
| `POST` | `/api/remediation/plans/:plan_id/confirm` | `ElementOwnerOrAdmin` + `ProductCtx` | 无 | `200`: 校验至少 1 条 `APPROVED` 可自动修复项，重算逐文件 `expected_final_blob_sha` 与 `checksum_sha256` 并冻结为不可变 `APPROVED` / `PARTIALLY_APPROVED`（`expires_at = +14d`） |
| `POST` | `/api/remediation/plans/:plan_id/executions` | `RemediationAuthGuard` (`executor` or `Admin`) | Body: `ExecutionReport v1` JSON（`schema_version: "proto-remediation-execution/v1"`） | `200`: 按 `(plan_id, execution_id)` 幂等落库执行回执，更新条目 `verify_status` 与计划 MR 摘要；`NO_OP_COMPLIANT` 自动推进至 `VERIFIED`；普通用户返 `403` |

---

## 19. Proto 归属物化、缺口治理、重复供给闭环与 Schema 引用图层 API (`ADR-38` / `M64 ~ M66`)

### 19.1 新增控制面接口契约

所有接口均严格受 `RejectQueryTokenMiddleware` + `BuildAuthMiddleware`（未登录返 `401`）与 `ProductContextMiddleware`（多产品未传 `X-Product-Id`/`?product_id=` 返 `400 PRODUCT_CONTEXT_REQUIRED`，跨产品资源访问返 `403`/`404`）保护；管理员路由严格将 `requireAdmin` 置于 `ProductContextMiddleware` 之前（普通用户一律返 `403`）。

| 方法 | 路径 | 权限 | 请求参数 / 载荷 | 响应与错误码 |
| :--- | :--- | :---: | :--- | :--- |
| `POST` | `/api/proto-ownership/reconcile` | `AdminOnly` + `ProductCtx` | 可选 Body: `{ git_repo_ids?: uint64[] }` | `200`: 手动触发当前产品（或指定仓库）全量/增量归属物化重算，返回 `{ product_id, processed_count, status_counts: Record<OwnerMatchStatus, int>, duration_ms }`（跳过 `owner_manual_override = true` 行，写 `P2` 审计） |
| `GET` | `/api/proto-ownership/gaps` | `JWT` + `ProductCtx` | Query: `subsystem_id?`, `gap_reason?` (`NO_REPO_MODULE`\|`NO_SUBDIR`\|`AMBIGUOUS`), `format?` (`json`\|`csv`, 默认 `json`) | `200`: 按「产品 → 子系统 → 仓库」聚合归属覆盖率及缺口明细（含 `MATCHED_SUBSYSTEM_FALLBACK` 的正交 `owner_gap_reason`、`UNMATCHED_*`、`AMBIGUOUS`）；`format=csv` 附 `Content-Disposition: attachment` 与 `X-Content-Type-Options: nosniff` 供直接作为工单附件回流 `code-bench` |
| `PUT` | `/api/proto-files/:id/ownership` | `ElementOwnerOrAdmin` + `ProductCtx` | Path: `id`; Body: `{ owner_element_id?: uint\|null, reset_auto?: bool, rationale?: string }` | `200`: 人工裁决 `AMBIGUOUS` 或修正特例，校验目标模块属于当前产品且 `type = 'module'`，置 `owner_manual_override = true` 并同步更新 `owner_subsystem_element_id`；`reset_auto = true` 时清除人工锁定并立即重算该文件归属；无权操作返 `403`，跨产品或文件不存在返 `404`，非法模块/非模块元素返 `400`/`422`（写 `P1` 审计） |
| `GET` | `/api/proto-ownership/duplicate-supplies` | `JWT` + `ProductCtx` | Query: `content_identical?` (`true`\|`false`), `include_resolved?` (`bool`, 默认 `false`) | `200`: 返回当前产品未豁免跨仓重复供给（`distinct(git_repo_id) > 1`）侦测列表 `{ total, items: [{ logical_path, repo_count, content_identical, symbol_diff, has_manual_owner, recommended_action, candidates: [{ proto_file_id, git_repo_id, platform_repo_id, repo_name, repo_file_path, clean_rel_path, content_sha256, is_winner }] }] }` |
| `POST` | `/api/proto-ownership/duplicate-supplies/exempt` | `AdminOnly` + `ProductCtx` | Body: `{ glob_pattern?: string, logical_paths?: string[] }` | `200`: 校验路径规则安全（禁止绝对路径/反斜杠/`..` 穿越，非法返 `400`），将新模式幂等追加至 `global.ownership_attribution.exempt_globs` 并自动触发 `ReconcileProtoFileOwnership`，返回 `{ added_globs, exempt_globs, reconcile_summary }`（写 `P1` 审计） |
| `POST` | `/api/proto-ownership/duplicate-supplies/remediate` | `AdminOnly` + `ProductCtx` | Body: `{ logical_paths: string[], target_git_repo_ids?: uint64[] }` | `200` / `400`: 为选中的未豁免重复供给（分叉或冗余拷贝）生成或关联 ADR-35 `RemediationPlan`（标注重复拷贝清理建议），返回 `{ plans[], skipped_unassigned_repo_ids[], created_count, reused_count }`（写 `P1` 审计） |
| `GET` | `/api/topology/schema-imports` | `JWT` + `ProductCtx` | Query: `subsystem_id?`, `include_base_lib?` (`bool`, 默认 `false`) | `200`: 按当前产品返回跨模块 `ProtoFile.ImportsJSON` 只读模型引用边 `{ edges: [{ source_module_id, source_module_code, source_module_name, target_module_id, target_module_code, target_module_name, import_paths[], file_count }], summary: { edge_count, file_count } }`（仅含模块归属已确定且跨不同模块的非外部副本文件，严禁写入 `contract_module_dependencies`） |

#### 核心载荷与状态枚举补充说明

- **`POST /api/proto-ownership/reconcile` 响应示例**：
```json
{
  "product_id": 12,
  "processed_count": 4103,
  "status_counts": {
    "PENDING": 0,
    "MATCHED_EXACT": 1908,
    "MATCHED_REPO_ROOT": 42,
    "MATCHED_SUBSYSTEM_FALLBACK": 2196,
    "AMBIGUOUS": 14,
    "EXEMPT_SHARED_BASE": 380,
    "EXTERNAL_COPY": 94,
    "UNMATCHED_NO_REPO_MODULE": 18,
    "UNMATCHED_NO_SUBDIR": 7
  },
  "duration_ms": 145
}
```
- **`PUT /api/proto-files/:id/ownership` 参数互斥规则**：`reset_auto = true` 时忽略 `owner_element_id`，清空锁定标志并恢复自动推导；`reset_auto = false` 时要求提供合法 `owner_element_id`（`> 0` 且为同产品 `type = 'module'` 节点）或显式指定清除归属。

### 19.2 既有接口向后兼容扩展字段 (`M64 ~ M66`)

为保持现有前端工作台与第三方消费者平滑升级，以下既有接口仅做增量只读扩展或配置化自动收敛增强，**不破坏既有字段契约**：

1. **`GET /api/catalog/services` & `GET /api/arch/proto-services/claimable`**（`M64`）：新增设计期归属透出字段 `design_owner_element_id`、`design_owner_module_code`、`design_owner_module_name`、`design_owner_subsystem_id`、`design_owner_subsystem_name`、`owner_match_status`、`owner_gap_reason`（当模块未命中且落入 `MATCHED_SUBSYSTEM_FALLBACK` 时仅填充子系统字段）。
2. **`GET /api/proto-docs/tree`**（`M64`）：服务/文件树节点透出 `owner_source`（`RUNTIME_CLAIMED` | `DESIGN_MODULE` | `SUBSYSTEM_FALLBACK` | `UNASSIGNED`）、`owner_module_id`、`owner_subsystem_id` 与轻量化 `owner_gap_reason`。
3. **`GET /api/dashboard/overview`**（`M64`）：在 `contract_assets` 下新增只读补充字段 `design_module_owned_services`、`design_subsystem_covered_services`、`design_coverage_ratio`，**严格保持既有 `health_score`（`40+30+30`）计算公式零变更**。
4. **`GET /api/arch/inbox`**（`M64 ~ M66`）：新增 `ambiguous_proto_files[]`（待裁决 `AMBIGUOUS` 文件及候选集）、`duplicate_supply_count` 与 `ownership_gap_summary`；高置信自动认领/自动绑定收敛后不再向常规收件箱输出重复确认噪音。
5. **`POST /api/discovery/enroll`**（`M65`）：当 `global.ownership_attribution.auto_claim_on_enroll = true` 时，为每个进程构造 `ProtoMatchSupplyHint` 并调用 `MatchWithHint`，仅在命中 `EXACT`、目标 `ProtoFile.owner_match_status == MATCHED_EXACT`、目标模块为 `BUSINESS`、`!claim_locked` 且满足 `I4'` 时同步自动认领服务（置 `auto_claimed = true`）并按需补绑宿主进程；返回新增 `auto_claimed_services` 计数。
6. **`POST /api/arch/services/unclaim`**（`M65`）：人工取消认领时同步置 `claim_locked = true`（可选参数 `lock_auto_claim?: bool`，默认 `true`），防止后续自动重覆写。
7. **`GET /api/arch/topology/graph`**（`M66`）：`edges[]` 新增 `dep_source`（`MANUAL` | `AUTO_CSG_SYNTH` | `AUTO_RPC_ATTR`）与 `decision_locked` 标记；`contract_module_dependencies` 仍只包含运行期 RPC 依赖，模型 `import` 边独立走 `GET /api/topology/schema-imports`。

---

## 20. 用例变异工坊、单包试跑、双轨断言与草稿隔离 API (`ADR-39` / `M67 ~ M69`)

所有新增路由均挂载于 `prod` 分组（`RejectQueryTokenMiddleware` + `BuildAuthMiddleware` 未登录返 `401` + `ProductContextMiddleware`），严格校检 `product_id`、源会话/Agent `SHARED`/`PRIVATE` Anti-IDOR（越权返 `403`）及 Agent 单机排他租约（争抢返 `409`）。

### 20.1 控制面 HTTP 接口清单

| 方法 | 路径 | 权限 | 核心入参 / 出参契约 | 错误码边界 |
| :--- | :--- | :---: | :--- | :--- |
| `GET` | `/api/rpc-records/:id/mutation-context` | `ScopeReadGuard` + `ProductCtx` | **入口 A 上下文**：仅放行 `INGRESS && IsReplayable && !IsTruncated`；返回 `seed_meta`, `req_payload_json`（`UseProtoNames: true`）, `rsp_payload_json`, `baseline_status`, `req_head_summary`, `scoped_mocks[]`, `schema_tree`, `seed_has_unknown_fields`, `eligible`, `ineligible_reason` | 跨产品/不存在 `404`；私有会话越权 `403` |
| `GET` | `/api/golden-suites/:id/items/:itemId/mutation-context` | `JWT` + `ProductCtx` | **入口 B 上下文**：仅读自包含快照（不回查 `contract_rpc_records`），额外返回 `item_summary`, `mutation_patch_json`, `verification_mode`, `assertion_rules_json`, `strict_mock_match`, `schema_drifted_paths` | `404` |
| `GET` | `/api/proto-operations/schema-tree/by-method` | `JWT` + `ProductCtx` | Query: `service_name`, `operation`；经 `Registry.LookupOperationForProduct` 按 `ADR-34` 映射返回 `OperationSchemaTreeDTO` | 缺失参数 `400`；未找到 `404` |
| `POST` | `/api/mutation-workbench/preview` | `ScopeReadGuard` + `ProductCtx` | Body: `{ source_type: "RECORD"\|"SUITE_ITEM", source_id, req_payload_json, scoped_mock_overrides? }`；返回 `200`: `{ req_payload_bytes, req_payload_sha256, req_fingerprint, mutation_patches, scoped_mocks }` | `422` 含 `code` + `field_errors: []FieldValidationError` |
| `POST` | `/api/replay-tasks/mutate-debug` | `ScopeReadGuard` + `ProductCtx` | Body: `{ source_type, source_id, target_process_id, csg_strategy, csg_addr?, explicit_dial_addr?, strict_dial_target?, req_payload_json, scoped_mock_overrides?, strict_mock_match?, timeout_ms? }`；返回 `201 Created`: `{ task, req_fingerprint, mutation_patches }` | `403` / `404` / `409`（租约 / `AMBIGUOUS_TARGET` / `DIAL_TARGET_DRIFT` / `PROCESS_NOT_ARMED`） / `422`（`CSG_DATAPLANE_MESH_UNSUPPORTED` / 校验错误） |
| `POST` | `/api/golden-suites/mutate` | `JWT`（`DRAFT`） / `BaselineMaintainer`（`ACTIVE`/`DISABLED`） | Body: `{ suite_id?, new_suite?, source_type, source_id, name, item_status?, verification_mode, adopted_replay_item_id?, assertion_rules_json?, req_payload_json, scoped_mock_overrides?, strict_mock_match?, mask_rules_json? }`；在 `SELECT ... FOR UPDATE` 套件行锁下分配 `order_no` 并落库 | 非负责人写 `ACTIVE` 返 `403`；`BASELINE_DIFF` 无匹配 `req_fingerprint` 试跑或断言非法返 `422` |
| `PUT` | `/api/golden-suites/:id/items/:itemId/mutation` | `JWT`（本人 `DRAFT`） / `BaselineMaintainer`（`ACTIVE`/`DISABLED`） | **二次编辑已有 `MUTATED` 用例**：同 `mutate` 校验规则；严禁编辑 `RECORDED` 用例 | 编辑 `RECORDED` 返 `422`；越权返 `403` |
| `POST` | `/api/golden-suites/:id/items/:itemId/generate-drafts` | `JWT` + `ProductCtx` | Body: `{ field_paths?: string[], max_drafts?: int }`；分析整型/串/数组边界与套件未覆盖枚举，生成合法二进制帧的 `DRAFT` 用例清单（不计入 `GoldenSuite.item_count`） | `404` / `422` |
| `POST` | `/api/golden-suites/:id/execute-drafts` | `ScopeReadGuard` + `ProductCtx` | Body: `{ env_agent_id, item_ids: uint64[], csg_strategy?, csg_addr?, explicit_dial_addr?, strict_dial_target?, timeout_ms? }`；强制以 `TriggerSource = 'SINGLE_DEBUG'` 异步试跑选定 `DRAFT` 用例并回写 `req_fingerprint` | `400`（无匹配草稿） / `403` / `409` / `422` |
| `PATCH` | `/api/golden-suites/:id/items/batch-status` | 基线维护者（含退回草稿） | Body: `{ item_ids: uint64[], target_status: "ACTIVE"\|"DISABLED"\|"DRAFT", adopt_replay_task_id?: uint64 }`；转正为 `ACTIVE` 时执行 D3 完整性检查并重算 `item_count` | 非负责人转正/停用返 `403`；缺基线且非合法断言返 `422` |

### 20.2 前置 `422` 拒收错误码与增量 DTO 契约

1. **前置 `422` 校验错误码**：`SEED_FRAME_TRUNCATED`、`UNSUPPORTED_MSG_TYPE`、`STREAMING_UNSUPPORTED`、`SCHEMA_NOT_FOUND`、`ONEWAY_MUTATION_UNSUPPORTED`、`PAYLOAD_TOO_LARGE`、`FINGERPRINT_MISMATCH`、`SCHEMA_VALIDATION_FAILED`（附 `field_errors: [{ field_path, code, message }]`）。
2. **`GoldenSuiteDTO` & `GoldenSuiteItemSummary`**：`GoldenSuiteDTO` 新增 `draft_item_count`（`ItemCount` 仅统计 `item_status = 'ACTIVE'`）；`GoldenSuiteItemSummary` 同步透出 `origin_type`、`item_status`、`parent_item_id`、`mutation_patch_json`、`verification_mode`、`assertion_rules_json`、`strict_mock_match`。
3. **`ReplayItem` & `ProtoFieldNodeDTO` & `ReplayIngressItem`**：`ReplayItem` 新增 `req_fingerprint`、`verification_mode`、`assertion_results`、`mock_match_warnings`；`ProtoFieldNodeDTO` 双命名新增 `enumValues`/`oneofGroup`/`mapKeyKind`/`mapValueKind`/`mapValueEnumValues`/`protoSyntax`/`isExplicitOptional`；Agent 协议 `ReplayIngressItem` 新增 `strict_mock_match`。

---

## 21. Pub/Sub 契约事件捕获、注入、解剖与全链路可视化 API (`ADR-42` / `v1.1.0`)

所有新增路由均挂载于 `prod` 分组（`RejectQueryTokenMiddleware` + `BuildAuthMiddleware` + `ProductContextMiddleware`），按 `product_id` 隔离，录制批次与事件记录接口复用 `ScopeReadGuard`（私有批次非创建者/非管理员返 `403`）。

### 21.1 控制面 HTTP 接口清单

| 方法 | 路径 | 权限 | 核心入参 / 出参契约 | 错误码边界 |
| :--- | :--- | :---: | :--- | :--- |
| `GET` | `/api/contract-event-bindings` | `JWT` + `ProductCtx` | Query: `topic?`, `arch_process_id?`, `enabled?`, `stateful?`；返回 `{ items: ContractEventBinding[], default_templates: ContractEventBinding[] }` | `503` |
| `POST` | `/api/contract-event-bindings` | `StakeholderOrAdmin` | Body: `{ topic, correlation_field?, correlation_offset, payload_schema, publisher_process_id?, subscriber_process_id?, entry_service_name?, entry_operation?, stateful?, enabled?, description? }` | 非关联模块负责人/管理员返 `403`；`SCActionResultAvailableMsg` 偏移 `>12` 返 `422` |
| `PUT` | `/api/contract-event-bindings/:id` | `StakeholderOrAdmin` | 更新绑定规则，校验新旧关联进程双侧所有权 | `403` / `404` / `422` |
| `DELETE` | `/api/contract-event-bindings/:id` | `StakeholderOrAdmin` | 删除绑定规则，返回 `{ deleted: true, id }` | `403` / `404` |
| `GET` | `/api/recording-sessions/:id/contract-events` | `ScopeReadGuard` + `ProductCtx` | Query: `topic?`, `side?`, `page?`, `page_size?`；返回 `{ items: ContractEventRecord[], total, page, page_size }` | 私有批次越权 `403`；批次不存在 `404` |
| `GET` | `/api/recording-sessions/:id/contract-events/reconcile` | `ScopeReadGuard` + `ProductCtx` | Query: `topic?`；对比录制期 PUB 契约事件与同窗口 `SCQueueActionRep.actionids`，返回 `EventReconcileSummaryDTO`（`pub_count`, `rpc_action_count`, `matched_count`, `delta` 等） | `403` / `404` |
| `GET` | `/api/recording-sessions/:id/event-injection-plans/suggest` | `ScopeReadGuard` + `ProductCtx` | Query: `record_ids?`（逗号分隔 INGRESS 记录 ID，缺省分析全批次）；自动关联产生/消费 `actionId` 的事件与前置 RPC，返回 `{ plans: EventInjectionPlan[], events: ReplayClosureEventItemDTO[], warnings: string[] }` | `403` / `404` |
| `GET` | `/api/contract-events/:id/anatomy` | `ScopeReadGuard` + `ProductCtx` | Query: `session_id?`；返回 `ContractEventAnatomyDTO`（归因标签「契约事件」/「未归因事件」、`data_with_trace`、`correlation`、`field_segments`、`raw_hex_lines` 16B 高亮行、`related_rpcs`） | 私有批次越权 `403`；事件不存在 `404` |
| `GET` | `/api/agents/:id/event-channel/status` | `ScopeReadGuard` + `ProductCtx` | 实时查询 Agent `/agent/v1/event-channel/status` 并与握手 `event_channel_capability` 对齐返回 `{ agent_id, status, event_channel_capability }` | 私有 Agent 越权 `403` |
| `GET` | `/api/agents/:id/event-policies` | 登录及产品 | 查看共享端点策略与主题 | `403` / `404` |
| `PUT` | `/api/agents/:id/event-policies` | 管理员 | [设置端点策略](./04-event-replay.md) | `403` / `422` |
| `GET` | `/api/topology/pubsub-events` | `JWT` + `ProductCtx` | 只读聚合启用的 `contract_event_bindings`（含绑定模块/进程映射与 `observed_event_count`），返回 `PubSubTopologyEdgesResponseDTO`（绝不写入 `contract_module_dependencies`） | `500` |

### 21.2 Agent 侧接口与既有接口增量扩展字段

1. **Agent 侧受控接口（无通用发布原语）**：
   - 按 PID 请求 `GET /agent/v1/event-channel/status?pid=…`，同时读取 `resolved_pid`、`resolved_uid` 和 `inject_ready`。不传 PID 的结果仅供诊断。
   - `POST /agent/v1/event-channel/inject`：仅允许持有有效排他租约与合法 `EventInjectionPlan` 快照的重放引擎触发，严格校检同机目标 UID 与白名单 topic。
2. **既有接口向后兼容扩展字段**：
   - `GET /api/recording-sessions` & `GET /api/recording-sessions/:id`：`RecordingSession` 新增虚拟计数 `captured_event_count`。
   - `GET /api/recording-sessions/:id/call-chains`：`CallChainGroupDTO` 新增 `contract_events?: CallChainEventNodeDTO[]` 与 `event_count`；响应顶层新增 `session_event_count`。
   - `GET /api/recording-sessions/:id/call-chains/:rootRecordId/sequence`：`CallChainSequenceDTO` 新增 `event_step_count`；`SequenceParticipantDTO.kind` 新增 `EVENT_BROKER`；`SequenceStepDTO` 新增 `step_kind`（`RPC` \| `CONTRACT_EVENT`）与 `event`；`ParameterLineageEdgeDTO` 的 `from_side`/`to_side` 兼容 `EVENT`。
   - `GET /api/rpc-records/:id/replay-closure`：`ReplayClosurePreviewDTO` 自动补充事件产出的前置记录入 `prerequisite_chain` / `recommended_record_ids`，并新增 `event_injection_plans` 与 `related_contract_events`。
   - `GET /api/dashboard/overview`：`DashboardOverviewDTO` 新增独立只读字段 `event_channel`（`total_bindings`, `enabled_bindings`, `stateful_bindings`, `captured_events_7d`, `attributed_events_7d`, `unattributed_events_7d`, `inject_ready_agents`, `probe_ready_agents`, `enabled_policies`），**严禁修改既有 `health_score` (`40+30+30`) 计算逻辑**。
   - `POST /api/replay-tasks` & `POST /api/golden-suites/curate`：支持传入 `event_injection_plans`；未携带有效计划直放 `stateful=true` 接口时返回 `422 STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN`。


## 22. ADR-43 订阅方录制与有状态重放

以下是 ADR-42 接口的补充，完整请求和拒绝原因见[录制与重放接口](04-event-replay.md)。

| 请求 | 调用约定 |
| --- | --- |
| `GET /api/contract-event-bindings/candidates` | 按 `entry_operation`、可选 `version_id` 返回当前产品候选。核对 `service_name`、`arch_process_id`、`provide_mode` |
| `POST /api/recording-sessions/event-targets/preview` | 只读预览，按 `target_process_ids` 返回目标与诊断，越权访问 PRIVATE 环境被拒绝 |
| `POST /api/recording-sessions` | 将确认过的 `target_key` 放入 `included_event_target_keys`。空数组仅录 RPC |
| `POST /api/replay-tasks` 和 `POST /api/golden-suites/curate` | 只接受同会话事件来源。固化前校验依赖，例外须指定源记录 ID，缺计划项仅存为草稿 |
| `POST /api/golden-suites/:id/execute` | 手工例外使用黄金条目 ID。多端点环境下，含注入或例外须显式指定唯一 `csg_addr` |
| `POST /api/gates/evaluate` | 禁止继承或申请手工例外，按实际执行版本及当前授权重验 |

## ADR-44 日常操作

普通与变异保存支持条目 `DRAFT`，无基线维护权限且未指定状态时默认草稿。显式写入或移出生效集合越权返回 403。草稿试跑只选本人条目。门禁未指定套件时按当前产品及架构进程选有生效用例的最新生效套件，无候选返回 404 SUITE_NOT_FOUND。显式空套件返回 400 SUITE_EMPTY。
共享录制停止与进程移除使用当前录制详情预览影响，跨操作人须一次确认，操作结果写入审计并通知原发起人。

普通成员的 `draft_item_count` 与详情仅包含本人草稿，基线维护者可查看所管套件的全部草稿。套件列表和详情的 `can_manage_active_items` 表示当前用户是否可维护该架构进程的生效条目。它只供界面选择默认状态，提交时由服务端再次检查。批量流转必须全部属于同一套件，包含越权项时整批拒绝。个人草稿按创建人试跑，`SINGLE_DEBUG` 不覆盖团队最近回归结果。

对其他人发起的共享录制，停止和移除接口首次调用返回 `409 SHARED_RECORDING_CONFIRM_REQUIRED` 和 `impact`，含发起人、批次、时长与本次影响的进程，不改变录制。确认后原路径附 `?confirm_shared=true` 提交一次，服务端重新核对资源。本人操作直接提交。共享素材仍受承载 Agent 的所有权约束，未获访问权时预览和提交均返回 403。移除使用 `DELETE /agent/v1/monitors/{sessionId}/processes/{processId}`。最后一个进程按停止批次处理。成功通知只进入发起人站内信。
