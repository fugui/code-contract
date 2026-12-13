# M1～M5 核心协议栈与基础平台

[路线图与测试映射](../01-roadmap.md) · [决策索引](../../05-adr/00-index.md)

服务端负责数据持久化和解码，Agent 承担发现、采集与重放。后续数据库表和路由有调整，现行结构见[数据库设计](../../02-design/05-database-schema.md)。

## M1

**协议栈、信封与分区模型**　[ADR-01](../../05-adr/01-microfrontend-and-table-prefix-isolation.md) · [ADR-02](../../05-adr/02-ebpf-hook-and-dual-subsystem-adr.md) · [ADR-04](../../05-adr/04-traffic-storage-partitioning-and-relational-normalization.md) · F-01、F-02、F-03、F-06、F-07、F-10、F-11、SC-04

- **验收**　校验 CROS RPC 会话头、应答布局和畸形帧，隔离库验证建表及分区。

## M2

**架构树、动态解码与 Agent 租约**　[ADR-03](../../05-adr/03-control-plane-state-recovery-and-lease-reconciliation.md) · F-01、F-02、F-03、F-04、F-06、F-10、F-16、SC-01、SC-02、SC-03、SC-04

- **验收**　阻止架构树成环，私有资源越权返回 403，排他租约争抢返回 409。

## M3

**采集与重放 Agent**　[ADR-02](../../05-adr/02-ebpf-hook-and-dual-subsystem-adr.md) · [ADR-03](../../05-adr/03-control-plane-state-recovery-and-lease-reconciliation.md) · F-07、F-08、F-09、F-12、F-13、SC-03、SC-05、SC-07、SC-08

- **验收**　覆盖失联自清理、缓冲上限与 Mock 未命中隔离，检查 Agent 不依赖数据库或 .pb。

## M4

**录制编排、拓扑比对与 Diff**　[ADR-04](../../05-adr/04-traffic-storage-partitioning-and-relational-normalization.md) · F-05、F-11、F-12、F-14、F-16、SC-05、SC-06、SC-07、SC-08

- **验收**　核对多进程请求应答配对、实测依赖偏差与双层回归结果。

## M5

**工作台集成与双端交付**　[ADR-01](../../05-adr/01-microfrontend-and-table-prefix-isolation.md) · F-04、F-15、F-16、SC-01、SC-02、SC-03、SC-04、SC-05、SC-06、SC-07、SC-08

- **验收**　嵌入和独立模式均可完成录制、解码、拓扑验证和回归重放。
