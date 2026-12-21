# AGENTS.md (`code-contract`)

> 上位规范遵循 [`../AGENTS.md`](../AGENTS.md)；常量与表注册以 `config/config.go`、`models/db.go` 为准，架构/RBAC/术语/前端契约门禁以 `make lint-arch`（已并入 `make lint`）为准。

## 1. 验证命令
```bash
make lint-arch                                                                                 # 架构隔离、模型前缀、RBAC 路由、术语与前端契约门禁
make lint                                                                                      # 增量 tsc + eslint + overlay-guard + lint-arch
make test-unit                                                                                 # 纯单测快速回归（跳过需要数据库的集成用例）
TEST_DB_DSN="host=127.0.0.1 port=5432 user=postgres password=PWD dbname=postgres sslmode=disable" make test  # 物理隔离库全量单测
make test-db-gc                                                                                # 清理异常中断残留的孤儿测试库
make build && make clean-bin                                                                   # 构建并仅清理二进制（保留 frontend/dist 供增量复用）
```

## 2. 自动化无法捕捉的判断准则
- **协议、命名与重放边界**：仅处理 DOPHI `CROS RPC` + Protobuf；仿真重放统一收敛至 `tcp://`（`MOCK_SERVER` 改写 `dophi_mesh:// -> tcp://` 并归一化 `ucProtocol: 4->1`；`CLIENT_INJECT` 目标在线纯 Mesh 无 TCP 监听返 `422 CSG_DATAPLANE_MESH_UNSUPPORTED`）；`ModuleService.service_name` 主形态为 `<= 63B` 的 `<ShortServiceName>-<InstanceName>`，严禁按实例后缀倒序猜测契约（[`ADR-34`](docs/05-adr/34-runtime-service-instance-naming-convention-adr.md)）；`MULTI_IMPL` 多实现契约须归属 `CONTRACT_LIB` 模块且共享契约实现两两分属不同 `ArchProcess`（[`ADR-16`](docs/05-adr/16-multi-implementation-service-contract-adr.md)）。
- **权限、租约与探针卫生**：新增 `Agent`/`RecordingSession`/`DiscoverySnapshot` 接口必须校验 `SHARED`/`PRIVATE` 所有权（越权返 `403`）与单机排他租约（争抢返 `409`）；L1 观测纳管仅写 `DISARMED` 事实，服务认领限模块/子系统负责人或 `contract_admin`；重放 `MOCK_MISS` 严禁外泄至真实下游；`PUB_STUB` 须过 `Sub==0` 门禁（冲突返 `409 CSG_SERVICE_ALREADY_PUBLISHED`）；`ARMED` 待命期零 uprobe 挂载，仅 `CAPTURING` 期间匿名 `perf_event_open` 挂载并在完成/取消/`/purge`/主控失联 5 分钟/退出信号五出口幂等清理。
- **语义与拓扑原则**：ADR-33 中文文案中「事务」仅指数据库 ACID、业务链路称「调用链」、「契约调用」仅限已归因至 `ServiceContract`/`ProtoOperation`、字节/带宽词仅限 L0；用户可见编号展示须遵循 [`ADR-45`](docs/05-adr/45-user-friendly-identifier-display-policy-adr.md)（录制/重放上下文中 `#` 专指 `seq_no`，数据库主键统一显式标 `ID:`，`SNO` 不加 `#`，局部序号带作用域词，严禁改写 API/快照锚点）；拓扑画布保持单层平铺逐级下钻（无外层包裹框，仅用户显式拖拽/图钉才锁位，[`ADR-17`](docs/05-adr/17-topology-single-layer-drilldown-and-layout-ux-adr.md)）。
- **按需参考**：修改外部 C++ 二进制帧/ABI 交互（`crosrpc`/`csgdlink`/`drt-uprobe`）时按需查阅 `docs/07-references/`；`docs/01~06` 为按需归档参考，勿作常驻规则加载。
