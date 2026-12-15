# M70～M75 产品版本契约池

[验收场景](../../01-features/04-product-contract-pools.md) · [设计](../../02-design/10-product-contract-pools.md) · [接口](../../03-api/03-product-contract-pools.md) · [ADR-41](../../05-adr/41-arch-tree-repo-scoping-and-product-version-branch-contract-adr.md) · [升级指南](../../06-ops/01-verification-and-deployment-guide.md#契约池升级预检与恢复) · [路线图](../01-roadmap.md)

原始分解见提交 `527cc06`。各实施批次先用失败测试复现缺口，再修正实现、检视边界与回归。数据库用例经 `testdb` 建物理隔离库。批次验收运行 `make test`、`make lint`、`make build` 与 `make clean-bin`，核对推送结果后再进入下一批。

## M70

SC-41 · F-41、F-59、F-60 · ADR-41 D1、D2、D6

- 交付产品范围的统计、服务组、空态和选仓。平台仓只需在当前树上绑定一次。多个挂载点合并筛选，采集仍扫完整白名单。解绑、重挂保留治理记录和人工设置。整改按文件责任分组并在审批、执行及核销时复核归属。
- `TestAlignPlatformRepositories_SharedTreeBindings` 和 `TestProductSync_DeduplicatesTreeAndRejectsDetachedRetry` 核验同仓跨产品、去重和重试范围。`TestRemediationAPI_SharedRepoPerFileResponsibility` 覆盖责任拆分与缺口。
- 仓绑定仅决定采集资格。不能据此授予服务认领权或绕过模块类型约束。

## M71

SC-42 · F-03、F-29 · ADR-41 D3、§4.2～4.4

- 交付版本管理、默认切换、归档、配置复制、前端选择及停写预检与回滚演练。升级保留各仓实际分支和可验证的生效内容。
- `TestProductVersions_ConcurrentDefault`、`TestProductVersions_UpgradeAndRecovery` 和 `TestProductVersionsAPI` 覆盖并发、复制、旧程序误启动、来源歧义和待审内容隔离。界面验证见 `ProductVersions.test.tsx`。
- 仅在 M75 的正式切换事务提交后开放多版本写入。升级前排空任务并备份，升级后禁止旧版本并行启动。

## M72

SC-43 · F-29、F-41 · ADR-41 D4、D5

- 交付批量覆写、只读预览、按提交读取 Git 对象及采集指纹。只有远端明确缺失才按顺序尝试回退分支。固定 Tag 只供诊断，不派发整改。
- `TestVersionRefs_ExactRemoteAndPinnedObjects`、`TestVersionRefs_TagsAndFailureBoundaries`、`TestVersionManifest`、`TestVersionOverridesAndPreview` 与 `VersionOverrides.test.tsx` 核验同名引用、权限、原子保存和过期输入。
- 私有引用联网能力须单独启用。离线缺失、冲突及部分克隆均不可作为远端缺失的证据。

## M73

SC-44 · F-03、F-42、F-43、F-49 · ADR-41 D2～D7

- 分三批交付池内查询与任务锁、候选和整池发布、页面和事件隔离。整池试加载后在数据库事务中替换。首发失败没有生效内容，后续失败沿用上次成功集合。旧修订与独立激活入口返回 410。
- `TestPoolScope_SameNamesRawSQLAndRollback`、`TestPoolHTTP_IsolationAndRetiredAPIs`、`TestVersionPublish`、`TestVersionSubsetResume`、`TestVersionRecovery` 与 `PoolScope.test.ts` 核验同名、跨池、子集重试、失败回滚、重启与迟到响应。
- 候选只供续跑和审批使用。发布后从数据库按指纹重建目录和解码器。非默认池不能自动改写共享拓扑。

## M74

SC-45 · F-12、F-14、F-15.1、F-25 · ADR-41 D3、D8

- 分两批交付 Agent 绑定与录制快照、重放与离线重比。按租约固定任务解码器，查看历史保留报文和当时的结果。重解码仅返回给请求方，重比保存独立结论。
- `TestAgentContractVersionAndRedecode`、`TestVersionedReplay`、`TestReplayVersionAPI` 核验权限、绑定冲突、发布中任务、未知方法及历史数据不变。
- 重启后无法还原同一指纹时，录制保留原报文，重放明确失败。不能默用新契约替换原结论。

## M75

SC-46 · F-27、F-29、F-31、F-58 · ADR-41 D3、D7、D8、§4.4

- 分三批交付跨版本比较与 CI、MR 与引用变动调度、双池验收与停写切换。按产品密钥匹配目标池，运行中收到的通知合并后重新解析实际提交。
- `TestVersionComparisonAndGate`、`TestVersionWebhooks`、`TestVersionSchedule` 和 `TestVersionAdvanceDuringCollection` 覆盖未发布、空池、过期门禁、重复通知和采集中分支推进。
- `TestSC46_ProductContractPools` 使用本地 Git 和模拟 Agent，经 WebSocket 发送 CROS RPC 请求、响应与会话排空信号，串联预览、发布、搜索、文档、整改、录制、重解码、CI 与恢复。`TestCrossProduct_SameNameCreation_And_AntiIDOR` 同时验证本产品可读和跨产品拒绝。检视发现并修复管理员 JWT 的产品域校验顺序，普通用户在创建流水前即被拒绝。
- `TestPoolUpgradeRehearsal`、`TestPoolUpgradeRequiresDrainedTasks` 与 `TestVersionRecovery` 核验结构回滚、正式切换、幂等重跑、非默认池损坏、未排空任务与忙碌池。数据库提交后仍须核对恢复结果及代表性报文再开放业务写入。
