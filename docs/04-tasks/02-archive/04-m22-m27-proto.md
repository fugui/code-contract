# M22～M27 Proto 契约管理与 Git 集成

[路线图与测试映射](../01-roadmap.md) · [决策索引](../../05-adr/00-index.md)

M25 的仓库接入与同步流程后来转向共享缓存和平台仓，详见 [M33～M45](./06-m33-m45-pipeline.md)。

## M22

**Proto 编译与分层依赖**　[ADR-18](../../05-adr/18-proto-full-lifecycle-and-git-mr-governance-adr.md) · F-02.1、F-03、F-04、F-21、F-26、F-30、F-32、SC-13

- **验收**　校验虚拟路径越界、逆向依赖、成环与外部依赖裁剪。

## M23

**接口文档与只读源码**　[ADR-18](../../05-adr/18-proto-full-lifecycle-and-git-mr-governance-adr.md) · F-03.7、F-15、F-18、F-28、SC-14

- **验收**　核对注释、枚举、黄金样本以及源码行号跳转。

## M24

**静态规范与领域词汇**　[ADR-18](../../05-adr/18-proto-full-lifecycle-and-git-mr-governance-adr.md) · F-16、F-30、F-31、SC-15

- **验收**　检查凭据保护、出站访问限制及重复结构检测边界。

## M25

**Git 同步与单仓多包**　[ADR-18](../../05-adr/18-proto-full-lifecycle-and-git-mr-governance-adr.md) · F-03.5、F-21、F-28、F-29、SC-16

- **验收**　校验仓库与编译包的一对多关系、密钥只写和只读源码对账。

## M26

**MR 门禁与通知**　[ADR-18](../../05-adr/18-proto-full-lifecycle-and-git-mr-governance-adr.md) · F-03.5、F-15、F-16、F-21、F-24、F-26、F-29、F-31、SC-16

- **验收**　验证重复事件去重、检查结果回写、人工放行和定向通知。

## M27

**Proto 工作台拆分**　[ADR-19](../../05-adr/19-proto-contract-ia-unbundling-and-four-workbenches-adr.md) · F-15、SC-14

- **验收**　验证旧入口参数保留及文档、源码、规范与描述集职责分离。
