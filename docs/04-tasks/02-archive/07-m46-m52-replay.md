# M46～M52 重放、质量门禁与命名规范

[路线图与测试映射](../01-roadmap.md) · [决策索引](../../05-adr/00-index.md)

M51 补齐 M28 的 Mock 动态端口。当前协议参考见[端口分配与释放](../../07-references/03-csg-bind-addr-protocol-reference.md)。

## M46

**离线重放结果核验**　[ADR-31](../../05-adr/31-rpc-replay-end-to-end-audit-and-production-readiness-adr.md) · F-55、SC-34

- **验收**　只使用真实回包比较，验证异常保留、取消保护与重新比对。

## M47

**跨工作台导航与回归可见性**　[ADR-32](../../05-adr/32-five-lines-flywheel-ux-dual-gate-and-audit-traceability-adr.md) · F-56、SC-35

- **验收**　核对 CI_GATE 只读权限、来源筛选和黄金套件跳转。

## M48

**破坏性变更溯源**　[ADR-32](../../05-adr/32-five-lines-flywheel-ux-dual-gate-and-audit-traceability-adr.md) · F-57、SC-36

- **验收**　覆盖合并、压缩提交、回滚与多 MR 歧义，核对黄金覆盖率。

## M49

**CI 双门禁台账**　[ADR-32](../../05-adr/32-five-lines-flywheel-ux-dual-gate-and-audit-traceability-adr.md) · F-58、SC-37

- **验收**　检查各出口记录、重启对账、私有 Agent 隔离与重放详情跳转。

## M50

**RPC 记录与调用链术语统一**　[ADR-33](../../05-adr/33-rpc-record-and-call-chain-terminology-unification-adr.md)

- **验收**　核对模型、API、事件和前端路由命名，执行术语检查。

## M51

**Mock 端口分配与回收**　[ADR-21](../../05-adr/21-csg-aware-agent-service-discovery-and-replay-mock-adr.md) · F-34

- **验收**　覆盖两种应答布局、断连回收及动态发布后的入站寻址。

## M52

**运行期服务命名**　[ADR-34](../../05-adr/34-runtime-service-instance-naming-convention-adr.md) · F-02、F-05、F-12、F-14、F-18、F-26、F-27、F-33、F-34

- **验收**　验证短名匹配、冲突保护和多实例归并，禁止倒推实例后缀猜测契约。
