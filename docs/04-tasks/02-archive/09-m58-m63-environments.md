# M58～M63 源码整改与多租户环境

[路线图与测试映射](../01-roadmap.md) · [决策索引](../../05-adr/00-index.md)

整改应区分预演、应用与合入后核销。在线拨号需在目标环境内解析，候选不唯一时由用户选择。

## M58

**整改规则与控制面接口**　[ADR-35](../../05-adr/35-proto-source-remediation-and-plan-apply-governance-adr.md) · F-59、SC-38

- **验收**　验证 L1 规则、语法检查、权限继承和整改令牌。

## M59

**整改工作台与自动核销**　[ADR-35](../../05-adr/35-proto-source-remediation-and-plan-apply-governance-adr.md) · F-59、SC-38

- **验收**　验证按规则展示差异、豁免记录及合入后自动核销。

## M60

**整改进度与通知**　[ADR-35](../../05-adr/35-proto-source-remediation-and-plan-apply-governance-adr.md) · F-59、SC-38

- **验收**　核对存量收敛率、通知中的产品上下文与端到端核销。

## M61

**在线拨号目标解析**　[ADR-37](../../05-adr/37-tenant-environment-binding-and-live-dial-target-adr.md) · F-12、F-25、F-27、F-33、F-34

- **验收**　验证端点归属、目标 PID 隔离和纯 Mesh 在线注入阻断。

## M62

**同机多租户环境**　[ADR-37](../../05-adr/37-tenant-environment-binding-and-live-dial-target-adr.md) · F-02、F-12、F-15、F-25、F-27、F-36、F-37

- **验收**　核对同一 Agent 上不同环境的唯一性、拓扑与回放目标隔离。

## M63

**环境漂移与候选选择**　[ADR-37](../../05-adr/37-tenant-environment-binding-and-live-dial-target-adr.md) · F-02、F-12、F-15、F-25、F-27、F-36

- **验收**　验证漂移事件权限、快照分组与目标歧义时的显式选择。
