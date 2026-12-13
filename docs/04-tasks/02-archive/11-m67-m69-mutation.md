# M67～M69 用例变异工坊与黄金用例

[路线图与测试映射](../01-roadmap.md) · [决策索引](../../05-adr/00-index.md)

派生用例保留原始种子。草稿经转正才进入正式套件。Schema 漂移和本期范围限制见 ADR-39 D7。

## M67

**用例变异与严格编解码**　[ADR-39](../../05-adr/39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md) · F-14、F-25、F-61、SC-40

- **验收**　核对请求重封包、指纹和试跑基线，保证原始录制不被改写。

## M68

**声明式断言与下游 Mock**　[ADR-39](../../05-adr/39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md) · F-14、F-25、F-61、SC-40

- **验收**　验证断言模式、应答合成与双端严格匹配，未命中不得访问真实下游。

## M69

**草稿隔离与边界用例**　[ADR-39](../../05-adr/39-recorded-rpc-mutation-derived-golden-cases-and-ux-adr.md) · F-24、F-25、F-27、F-61、SC-40

- **验收**　检查批量生成、试跑、转正及六处 ACTIVE 过滤，避免草稿进入正式回归。
