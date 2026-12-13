# M28～M32 CSG 发现、Mesh 采集与架构对齐

[路线图与测试映射](../01-roadmap.md) · [决策索引](../../05-adr/00-index.md)

M30b 拆开物理观测与逻辑认领。在线纯 Mesh 目标没有 TCP 监听时，CLIENT_INJECT 返回 422。重放统一使用 TCP。

## M28

**CSG 发现与三种仿真模式**　[ADR-21](../../05-adr/21-csg-aware-agent-service-discovery-and-replay-mock-adr.md) · F-11、F-12、F-13、F-15.5、F-27、F-33、F-34、SC-17

- **验收**　检查动态寻址、PUB_STUB 发布冲突和 MOCK_SERVER 沙箱隔离。

## M29

**Mesh 采集与 TCP 重放**　[ADR-22](../../05-adr/22-pluggable-transport-driver-and-mesh-capture-adr.md) · [ADR-23](../../05-adr/23-dophi-mesh-uprobe-bypass-capture-adr.md) · F-09、F-10、F-12、F-13、F-35、SC-18

- **验收**　验证双向探针采集、Mesh 到 TCP 的协议归一化和 Agent 依赖边界。

## M30a

**发现工作台与快照比较**　[ADR-24](../../05-adr/24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md) · F-15、F-36、SC-19

- **验收**　验证参数脱敏、离线回退、跨环境差异和 PRIVATE 快照访问控制。

## M30b

**观测纳管与逻辑架构解耦**　[ADR-24](../../05-adr/24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md) · F-02、F-33、F-37、SC-20

- **验收**　验证迁移幂等，纳管仅写 DISARMED 事实，不生成虚构逻辑模块。

## M31

**一键录制与两阶段归因**　[ADR-24](../../05-adr/24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md) · F-38、SC-21

- **验收**　验证多 PID 选择、失败补偿、请求幂等和契约目录匹配。

## M32

**架构收件箱与依赖审批**　[ADR-24](../../05-adr/24-csg-discovery-process-centric-and-physical-logical-boundary-adr.md) · F-39、SC-22

- **验收**　检查负责人权限、多宿主拆分、重复建议抑制和归因作业续跑。
