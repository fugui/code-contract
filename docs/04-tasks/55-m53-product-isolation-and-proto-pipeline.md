# M53 作战卡：产品域隔离底座 & Proto 流水线分产品改造

- **里程碑编号**：`M53`
- **对应 ADR**：[`ADR-36` v1.2.0（逻辑架构归口 code-bench、全产品域隔离、现网发现驱动物理架构与 N:M 物理绑定架构决策）](../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md)
- **关联特性**：`F-01`~`F-05`、`F-16`、`F-21`、`F-24`、`F-27`~`F-31`
- **状态**：`✅ 已交付`
- **前置依赖**：`M52`（`✅ 已交付`）

---

## 1. 作战目标与分阶段 TDD 任务矩阵

依据 [`ADR-36` v1.2.0](../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) §3、§6.2 与 §10，构建全系统按 `product_id` 强隔离的底层底座，完成全库 C 类 28 张业务表及 `contract_product_ci_tokens` 建模、`ProductContextMiddleware` 与跨实体同产品一致性守卫、以及 Proto 流水线、动态解码池、活体文档缓存、SSEBroker、AST 重复检测、流水线锁/去抖、噪音规则与治理大盘的全链路分产品隔离。

| 阶段 / 子任务 | 涉及目标文件 | 核心设计要点与 TDD 必测基线 | 对应验收 |
| :--- | :--- | :--- | :--- |
| **Phase 1 / 53.1**<br>配置、只读 `PlatformArchElement` 与全库 `product_id` 隔离建模 | `config/config.go`、`config.yaml.example`<br>`models/platform_arch.go`（新增）<br>`models/product_ci_token.go`（新增）<br>`models/{agent,arch,discovery,git_repo,proto_schema,recording,partition_manager,replay,golden_suite,ci_gate,linter,mr_gate,breaking_audit,notification,db}.go`<br>`models/architecture_guard_test.go` | 1. 新增 `ArchSection.AutoSelectSingleProduct`（默认 `true`）与 `StorageSection.GetProductProtosDir(productID)`；<br>2. 新增只读共享模型 `PlatformArchElement`（`architecture_elements`，仅入 `SharedModels()`，严禁入 `OwnModels()`）及祖先产品解析/测试树构建助手；<br>3. 新增 `ProductCIToken`（`contract_product_ci_tokens`）；28 张 C 类表补齐 `ProductID`（`GitRepo` 为 `*uint`）及 `(product_id, ...)` 复合唯一索引/部分唯一索引，母表 `contract_rpc_records` 增 `product_id` 与分区索引；<br>4. 升级 `models/architecture_guard_test.go` 断言 C 类模型均声明 `ProductID` 且 `OwnModels` 不含共享模型 | `TEST_DB_DSN=... go test -race ./models/...` 全绿 + `make lint-arch` 通过 |
| **Phase 1 / 53.2**<br>`ProductContextMiddleware`、防 IDOR 与分产品 CI Token | `handlers/product_context.go`（新增）<br>`handlers/{ci_auth,settings,routes,common}.go`<br>`handlers/*_handler.go`<br>`handlers/architecture_guard_test.go` | 1. 新增 `ProductContextMiddleware()`（`X-Product-Id > ?product_id=`，单产品自动回退，多产品缺省返 `400 PRODUCT_CONTEXT_REQUIRED`，`models.DB == nil` 安全返 `503`；路由保证 `requireAdmin` 先于产品上下文）；<br>2. 新增 `GET /api/arch/products`；<br>3. 升级 `CIOrAdminGuard()` 按 `contract_product_ci_tokens` 常量时间比对并派生可信 `product_id`（`POST/DELETE /api/admin/ci-token` 按产品轮换/吊销）；<br>4. 全量 Handler 读写过滤 `product_id` 与跨实体同产品校验矩阵（Agent fallback / RecordingSession / ReplayTask / GoldenSuite / Dependency / Notification）防跨产品 IDOR（`403`/`404`） | `TEST_DB_DSN=... go test -race ./handlers/...` 全绿（含跨产品同名隔离、IDOR 熔断、分产品 CI Token 测试） |
| **Phase 1 / 53.3**<br>8 项运行时/缓存/流水线/大盘分产品隔离 | `internal/server/gitclient/*`<br>`internal/server/decoder/registry.go`<br>`internal/server/protodoc/cache.go`<br>`internal/server/hub/sse_broker.go`<br>`internal/server/linter/{scanner,duplicate_ast}.go`<br>`internal/server/noise/rules.go`<br>`internal/server/dashboard/overview.go` | 1. `AlignPlatformRepositories` 优先读取 `repositories.subsystem_id -> product_id`（无绑定则 `product_id = NULL` 入 `UNASSIGNED`）；聚合目录树切至 `data/protos/products/<product_id>/`；<br>2. `decoder.Registry` 拆分为 `map[uint]*ProductDecoderPool`；<br>3. `protodoc/cache` 键增 `productID` 并支持分产品失效；<br>4. `SSEBroker` 按 `product_id` 过滤事件；<br>5. `linter` AST 查重按 `product_id` 隔离；<br>6. `pipeline_lock` 与 `pipeline_debouncer` 按 `product_id` 分片互斥与去抖；<br>7. `noise.LoadEffectiveNoiseConfig(ctx, db, productID)` 支持平台基线 + `product.<id>.noise_service_rules` + 分产品台账标记；<br>8. `dashboard.GetOverview(ctx, db, productID, subsystemID)` 按产品统计 | `TEST_DB_DSN=... go test -race ./internal/server/...` 全绿 |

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

- **M53 全栈交付**：`✅ 已验收`（`make build && make lint && TEST_DB_DSN=... make test && make clean` 全绿）
