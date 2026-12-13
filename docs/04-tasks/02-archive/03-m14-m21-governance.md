# M14～M21 契约治理、质量门禁与多实现

[路线图与测试映射](../01-roadmap.md) · [决策索引](../../05-adr/00-index.md)

M19 的布局持久化继续使用。M21 改变可见层级和锁位条件。M15 的黄金套件后续扩展了草稿与派生用例。

## M14

**契约治理大盘**　[ADR-14](../../05-adr/14-governance-dashboard-golden-suite-and-ci-gate-adr.md) · F-15、F-24

- **验收**　验证私有数据隔离、评分封顶与明细跳转。

## M15

**黄金套件快照**　[ADR-14](../../05-adr/14-governance-dashboard-golden-suite-and-ci-gate-adr.md) · F-15、F-25

- **验收**　清理来源分区后仍可独立重放已保存的黄金用例。

## M16

**破坏性变更识别**　[ADR-14](../../05-adr/14-governance-dashboard-golden-suite-and-ci-gate-adr.md) · F-26、SC-09

- **验收**　验证 AST 差异、下游影响范围及放行审计。

## M17

**CI 回归门禁**　[ADR-14](../../05-adr/14-governance-dashboard-golden-suite-and-ci-gate-adr.md) · F-27、SC-10

- **验收**　区分违规阻断、并发排队和环境不可用，避免把环境故障记作回归失败。

## M18

**业务报文检查抽屉**　[ADR-13](../../05-adr/13-traffic-debug-tree-metadata-hydration-and-ux-repair-adr.md) · F-15.2

- **验收**　核对入参与出参、业务错误、阶段耗时和不可信内容转义。

## M19

**大规模拓扑与布局持久化**　[ADR-15](../../05-adr/15-scalable-topology-focus-and-layout-persistence-adr.md) · F-04、F-04.1、F-04.2、F-04.3、SC-11

- **验收**　验证邻域聚焦、布局作用域、并发写入与跨用户隔离。

## M20

**多实现服务契约**　[ADR-16](../../05-adr/16-multi-implementation-service-contract-adr.md) · F-02.1、F-04.4、F-05.1、SC-12

- **验收**　验证 CONTRACT_LIB 归属、实现进程互异、未解析目的标记及 dst_tag 隔离。

## M21

**单层下钻与正交布局**　[ADR-17](../../05-adr/17-topology-single-layer-drilldown-and-layout-ux-adr.md) · F-04、F-04.1、F-04.2、F-04.3、SC-11

- **验收**　验证层级裁剪、边上卷和位置记忆，仅显式拖拽或图钉锁位。
