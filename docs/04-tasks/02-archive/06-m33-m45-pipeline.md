# M33～M45 Proto 同步、清洗与发布流水线

[路线图与测试映射](../01-roadmap.md) · [决策索引](../../05-adr/00-index.md)

原始快照用于核对来源。清洗与发布分别处理目录冲突和编译闭包。仓库、编译缓存与发布结果后续按产品隔离。

## M33

**共享 Git 缓存**　[ADR-26](../../05-adr/26-shared-git-cache-and-subsystem-proto-tree-adr.md) · F-40、SC-23

- **验收**　多进程并发验证锁顺序、对象直读及浅克隆保护，避免误删锁。

## M34

**平台仓采集与原始快照**　[ADR-26](../../05-adr/26-shared-git-cache-and-subsystem-proto-tree-adr.md) · F-41、F-42、SC-24

- **验收**　仅采集约定的 pg 路径，验证增量读取和原始快照逐字节一致。

## M35

**跨仓解析、编译与清洗树**　[ADR-26](../../05-adr/26-shared-git-cache-and-subsystem-proto-tree-adr.md) · F-41、F-43、SC-25

- **验收**　验证重复构建确定性、歧义导入显式报告及循环依赖编译。

## M36

**冲突仲裁与影响分析**　[ADR-26](../../05-adr/26-shared-git-cache-and-subsystem-proto-tree-adr.md) · F-42、F-43、SC-26

- **验收**　验证外部副本冲突预检、受影响编译包覆盖与原始、清洗双视图。

## M37

**平台仓统一与批量同步**　[ADR-26](../../05-adr/26-shared-git-cache-and-subsystem-proto-tree-adr.md) · [ADR-27](../../05-adr/27-proto-export-directory-and-normalization-governance-adr.md) · F-44、SC-27

- **验收**　检查大规模仓库同步、缺失缓存提示和废弃路由下线。

## M38

**导出目录治理**　[ADR-27](../../05-adr/27-proto-export-directory-and-normalization-governance-adr.md) · F-45、SC-28

- **验收**　验证目录冲突阻断、预演零写入与清洗树原子切换。

## M39

**源码树与治理台账**　[ADR-27](../../05-adr/27-proto-export-directory-and-normalization-governance-adr.md) · F-46、SC-28

- **验收**　校验懒加载分组汇总、治理进度与旧接入入口移除。

## M40

**uService 规范化**　[ADR-28](../../05-adr/28-uservice-normalization-pg-flattening-and-compile-closure-adr.md) · F-47、SC-29

- **验收**　以多形态样本校验语法和去除 pg 目录后的导入路径。

## M41

**共享基座与全池协调**　[ADR-28](../../05-adr/28-uservice-normalization-pg-flattening-and-compile-closure-adr.md) · F-48、SC-29

- **验收**　验证基座保留、目录投票及裸导入展开。

## M42

**闭包编译与隔离**　[ADR-28](../../05-adr/28-uservice-normalization-pg-flattening-and-compile-closure-adr.md) · F-49、SC-30

- **验收**　验证纯 Go 编译、缺失依赖修复、失败隔离和工作区导出。

## M43

**按依赖拓扑发布**　[ADR-29](../../05-adr/29-proto-contract-pipeline-closure-and-ia-redesign-adr.md) · F-50、SC-31

- **验收**　校验从本地 Git 沙箱到接口文档的可见性及导入冲突处置。

## M44

**四阶段流水线工作台**　[ADR-29](../../05-adr/29-proto-contract-pipeline-closure-and-ia-redesign-adr.md) · F-51、SC-32

- **验收**　验证输入漂移提示、运行锁、内联仲裁与发布对账。

## M45

**入口整合与端到端回归**　[ADR-29](../../05-adr/29-proto-contract-pipeline-closure-and-ia-redesign-adr.md) · F-52、SC-33

- **验收**　验证双模式下旧链接保留查询与行号，发布结果可在文档、目录和依赖图查询。
