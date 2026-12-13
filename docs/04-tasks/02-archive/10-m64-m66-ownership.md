# M64～M66 契约归属物化与自动拓扑

[路线图与测试映射](../01-roadmap.md) · [决策索引](../../05-adr/00-index.md)

跨 Agent 依赖解析、源码侧消费者静态扫描均未纳入这次交付（ADR-38 §7.1）。供给消歧仅采信已确认绑定和唯一模块的精确可执行产物匹配。

## M64

**Proto 归属物化**　[ADR-38](../../05-adr/38-proto-ownership-materialization-and-automated-topology-adr.md) · F-01、F-02、F-18、F-26、F-60、SC-39

- **验收**　重复计算结果一致，保留人工锁定，区分子系统回退、共享基座与外部副本。

## M65

**供给消歧与自动认领**　[ADR-38](../../05-adr/38-proto-ownership-materialization-and-automated-topology-adr.md) · F-02、F-33、F-60、SC-39

- **验收**　仅使用高置信线索，检查候选唯一性、人工锁定和接口库分流。

## M66

**依赖合成与导入图层**　[ADR-38](../../05-adr/38-proto-ownership-materialization-and-automated-topology-adr.md) · F-04、F-05、F-60、SC-39

- **验收**　验证人工裁决优先，跨模块 SCHEMA_IMPORT 图层只读。
