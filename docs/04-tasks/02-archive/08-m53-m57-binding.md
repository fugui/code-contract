# M53～M57 产品隔离与逻辑物理架构绑定

[路线图与测试映射](../01-roadmap.md) · [决策索引](../../05-adr/00-index.md)

提交 `f7b0340` 停用了 SO_MAP_MATCH。加载公共依赖库不能证明进程承载对应模块，当前规则见[架构元素与拓扑](../../02-design/03-architecture-elements-and-topology.md)。

## M53

**产品域隔离**　[ADR-36](../../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) · F-01～F-05、F-16、F-21、F-24、F-27～F-31

- **验收**　验证同名仓库跨产品并行编译、缓存和 CI 令牌隔离。

## M54

**逻辑架构归口与重置边界**　[ADR-36](../../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) · F-01～F-05、F-15.2、F-16

- **验收**　验证共享架构表只读、失联节点修复及重置仅影响自有表。

## M55

**物理进程多对多绑定**　[ADR-36](../../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) · F-02、F-02.1、F-04、F-05、F-11、F-36～F-39

- **验收**　核对混合进程、物理聚类与发现流程，避免重复绑定。

## M56

**绑定推荐与演示环境**　[ADR-36](../../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) · F-02、F-04、F-36～F-39

- **验收**　验证产物和 Proto 推荐、确认与忽略。后续停用动态库匹配。

## M57

**产品切换与绑定工作台**　[ADR-36](../../05-adr/36-code-bench-logical-arch-ssot-product-isolation-and-nm-binding-adr.md) · F-01～F-05、F-15、F-15.3、F-15.5、F-24、F-36～F-39

- **验收**　核对产品上下文、切换后数据刷新及跨产品访问限制。
