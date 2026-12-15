# 产品版本与整池发布接口变更

[契约池设计](../02-design/10-product-contract-pools.md) · [通用 HTTP 契约](./01-http-api-contract.md)

路径相对 `/api`。M70 按产品架构树选仓。[停写升级](../06-ops/01-verification-and-deployment-guide.md#契约池升级预检与恢复)后，M71～M75 的版本契约取代通用契约中同一操作的旧行为。

## 范围、权限与错误

沿用 `X-Product-Id` 或 `product_id` 和原有授权。版本列表、离线预览、只读查询和比较使用产品读权限，配置写入、联网预览和流水线控制限 `contract_admin`。CI 与整改机器凭据均限本产品。读请求用查询参数 `version_id`，新任务用 JSON 正整数 `version_id`。省略时解析一次活跃默认版本。资源详情、审批、确认和重试按原资源确定范围，显式参数须一致。录制和重放的选择规则见下文。

| HTTP 状态 | 含义 |
| --- | --- |
| 400 | ID 非正整数、引用非法、策略冲突、比较同一版本 |
| 403 | 管理权限、资源所有权、责任人或联网权限不足 |
| 404 | 产品内找不到资源，或 ID 与显式范围冲突 |
| 409 | 锁或租约冲突、绑定冲突、归档受限、基线缺失或输入过期。输入过期使用 `RECONCILE_STALE` 并说明重跑阶段 |
| 410 | 已取消的历史操作或已淘汰的内容修订 |
| 503 | 解码器或生效目录指纹不一致，等待重载 |

返回沿用 `{error, code}`。未鉴权沿用 401。读取失败不能用空结果掩盖。

## M70 统计、仓库与整改

- `GET /git-repos/sync-summary` 的 `platform_active_total` 和 `service_groups` 取当前产品树上活跃仓，按平台 ID 去重。`aligned_total` 与六态计数限当前范围。任务的 `total_repos` 表示应用开关、治理和范围筛选后本次实际拉取的仓数。虚拟基座不计入。
- `GET /git-repos?subsystem_id=...` 按产品内绑定并集过滤，汇总的 `subsystems` 以 `id` 和 `identifier` 提供去重筛选项。仓级 `subsystem_element_id` 仅在唯一时填写。同步、重试、筛选均不能越过树边界。
- `POST /remediation/plans/generate` 和 `POST /proto-ownership/duplicate-supplies/remediate` 保留原输入。结果按文件分派，计划增加 `responsibility_element_id`，歧义文件通过 `ownership_gaps[]` 返回治理仓 ID、路径和原因。子系统筛选只输出对应责任组。计划详情与列表的审批能力、`decisions`、`confirm` 和 `executions` 按具体计划校验。过期材料拒绝复用，跨组审批返回 403。

## M71～M72 版本、覆写与预览

| 方法与路径 | 契约 |
| --- | --- |
| GET /product-versions | 返回 `items[]`，包含 `id, product_id, version_code, name, target_branch, fallback_branches, is_default, status, active_fingerprint, published_at`。同时提供未绑定 Agent 的影响范围，按可见性过滤。首次发布前无生效指纹和时间 |
| POST /product-versions | 提交产品内唯一的 `version_code`、`name`、`target_branch`、可选有序 `fallback_branches[]`、`is_default`。可指定同产品 `copy_from_version_id` 继承分支策略、覆写和治理配置。返回创建结果 |
| PATCH /product-versions/:id | 部分更新名称、目标、回退链、默认及 `status`。置为默认时原默认同时取消。禁止单独取消唯一默认。归档前须切走默认并解除显式绑定、结束运行任务。状态限 `ACTIVE`、`ARCHIVED` |
| GET /product-versions/:id/overrides | 返回已配置的 `items[]`。记录按 `platform_repo_id` 定位，未配置的仓继承版本策略 |
| PUT /product-versions/:id/overrides | 批量提交 `items[]`。每项带平台仓 ID，`inherit=true` 删除覆写，`enabled=false` 排除，启用时必填 `ref_type`（BRANCH 或 TAG）和 `branch_or_tag`。未列仓保持不变。任一越界整批拒绝 |
| POST /product-versions/:id/preview | 接受 `cache_policy`（CACHE_ONLY 或 FETCH_MISSING）与可选未保存 `items[]`。在线模式仅读远端引用。响应包含 `items[]`、`blocking_count`、预计采集数量与 `input_fingerprint` |

预览和采集逐仓说明请求、尝试顺序、实际引用类型与名称、`resolved_branch`、`resolved_commit`、`branch_resolution_source`（OVERRIDE、TARGET、FALLBACK）、原因与缓存来源。离线展示提交时间。缺本地引用用 `NO_LOCAL_CACHE`，冲突与远端故障明确阻断。已扫描空仓用 `NO_PROTO`。仅从已保存配置启动，预览发起时带回 `input_fingerprint`。

## M73 流水线、读取与下线

- `POST /git-repos/sync-all`、`/git-repos/batch-sync`、`/git-repos/:id/sync`、`/proto-governance/reconcile-pool`、`/proto-pipeline/run`、`/proto-pipeline/publish` 返回有效产品、版本及任务 ID。从收敛阶段续跑带 `sync_job_id`，从发布阶段续跑带 `pool_reconcile_run_id`。子集仅补本池候选，不能指定临时分支或单独激活其中一个 Bundle。`/proto-pipeline/publish-runs/:runId/approve-breaking` 和 `confirm` 绑定候选、输入指纹及生效基线。审批须提交全部受影响的 `schema_ids` 和至少八字的 `breaking_reason`。`POST /proto-pipeline/publish-runs/:runId/cancel` 可取消待审或预览候选。缺少完整候选或校验过期均拒绝。候选有效期 24 小时，运行中由池锁保护，启动及每 15 分钟对账清理。
- 任务详情、最近任务、摘要、台账和 `GET /events` 的流水线事件携带同一 `product_id, version_id`。仓库区分最近尝试结果与当前生效提交。源码、契约、文档、搜索、依赖、治理、影响分析和整改均限定同池，按 ID 请求同样校验。
- `GET /proto-files/:id/versions` 仅返回当前一项。`GET /proto-files/:id/content` 省略 `version` 或精确指定当前修订可读。`prev`、淘汰修订、`GET /proto-files/:id/diff` 返回 410。禁止将新内容作为旧修订返回。
- 对已授权的旧客户端，`POST /proto-schemas/batch-activate`、`POST /proto-schemas/:id/activate`、`POST /proto-schemas/:id/deactivate`、`DELETE /proto-schemas/:id` 返回 410。单条元数据更新不得改变生效集合。旧的 `POST /proto-governance/reconcile-runs/:id/rollback-auto-fixes` 直接还原正文的操作返回 410。调整治理规则后从采集阶段重新执行。

## M74～M75 录制、重放与比较

- `PUT /agents/:id` 的 `bound_version_id` 省略保持、显式 null 跟随默认、正整数绑定同产品活跃版本。沿用公私域写权限与单机排他租约。录制按 Agent 存有效版本和指纹。查看已存报文无需解析历史描述集。
- `POST /rpc-records/:id/redecode` 先校验原录制读取权限。可传同产品目标 `version_id`，否则用录制时版本的当前契约。旧数据无版本时提示使用产品默认。返回实际版本、解码结果和状态，不修改原记录。
- `POST /replay-tasks`、`/replay-tasks/mutate-debug`、`/golden-suites/:id/execute` 与 `/golden-suites/:id/execute-drafts` 按目标 Agent 固定契约，返回 `version_id` 和 `decoder_fingerprint`。显式目标冲突、预检发现方法缺失或报文不兼容返回 409，执行中不兼容按失败记录。
- `POST /replay-tasks/:id/rediff` 以指定 `version_id` 的当前契约重比，省略使用产品默认。返回独立任务，`rediff_of_task_id` 指向原任务。无须占用 Agent，不修改原任务、原报文或黄金期望。
- `POST /gates/evaluate` 的 `version_id` 省略使用凭据所属产品默认。CI 只允许共享 Agent，所选版本与 Agent 的有效版本不符返回 409。结果与 `GET /ci-gate-runs` 台账包含 `version_id`、`decoder_fingerprint`，方法缺失或不兼容明确失败。详情按流水 ID 确定所属池，显式冲突返回 404。
- `POST /webhooks/git-sync/:repoId` 使用原仓密钥验签。按该仓产品、平台仓 ID 和 `ref`（`refs/heads/...` 或 `refs/tags/...`，分支也可传 `branch`）匹配活跃池。新建、更新、删除共用入口，返回 `pools`。同一平台仓跨产品需分别配置签名回调。合并重复通知，执行时重新解析优先级与提交，不按推送中的 SHA 发布。未开启私有引用联网权限时仅使用缓存。
- `POST /webhooks/git-mr/:repoId` 或 `POST /webhooks/git-mr` 采用同一签名范围，按目标分支、固定分支或当前生效的回退分支检查。返回各池 `pools`、明细 `runs` 与汇总 `summary`，无匹配为 `NO_MATCH`，无受影响 Bundle 为 `SKIPPED`。异步请求先返回 `PENDING`，用 `check_run_ids` 查询终态。去重包含 MR、目标分支、双方提交和 `baseline_fingerprint`，重新发布后旧结论不可豁免。合入只调度重新采集和整池发布。
- `GET /product-versions/diff?left_version_id=1&right_version_id=2` 要求同产品不同版本且两侧已发布。返回两侧当前指纹及从左到右新增、删除、变更的服务与方法。已发布空池是有效基线。`left`、`right` 各含 `version_id` 和 `fingerprint`。`services` 和 `methods` 以 `service_name`、`operation` 标识，`change` 取 `ADDED`、`REMOVED` 或 `MODIFIED`。同版本或缺少参数返回 400，跨产品返回 404，未发布返回 409。
