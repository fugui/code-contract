# M6～M13 拓扑、录制与调用链分析

[路线图与测试映射](../01-roadmap.md) · [决策索引](../../05-adr/00-index.md)

M6 的嵌套画布由 M21 调整为单层下钻。M10 的单环境挂载假设在 M62 放宽。

## M6

**分层拓扑画布**　[ADR-05](../../05-adr/05-hierarchical-topology-canvas-redesign.md) · F-04、F-05、SC-02

- **验收**　校验层级、边路由和一致性标注。后续 M21 改用单层平铺。

## M7

**描述集资产与字段检查**　[ADR-06](../../05-adr/06-proto-schema-repository-and-field-inspection-adr.md) · F-03、F-03.1、F-03.2、F-03.3、F-03.4

- **验收**　验证嵌套字段展开、忽略路径与契约比对。

## M8

**控制台导航与调试流程**　[ADR-07](../../05-adr/07-console-ia-restructuring-and-workflow-workbench-adr.md) · F-02、F-11、F-12、F-15、F-15.1、F-15.2、F-15.3

- **验收**　验证菜单、历史链接与录制到调试的上下文传递。

## M9

**协同录制抽屉与进程树**　[ADR-08](../../05-adr/08-recording-drawer-and-process-tree-selection-adr.md) · F-15.4

- **验收**　检查勾选联动、选择回显及素材归属。

## M10

**物理进程蓝图与待命状态**　[ADR-09](../../05-adr/09-arch-process-ssot-and-ebpf-premount-standby-adr.md) · F-02、F-04、F-08、F-09、F-10、F-11、F-12、F-15.3、F-15.4、F-15.5、F-16、SC-02、SC-05、SC-07、SC-08

- **验收**　检查预挂状态流转和采集隔离。ARMED 期间不挂载 uprobe。

## M11

**描述集管理与跨集依赖**　[ADR-10](../../05-adr/10-enhanced-proto-schema-file-management-adr.md) · F-03、F-03.1、F-03.2、F-03.3、F-03.4、F-03.5、F-03.6、F-03.7、F-15、F-16、SC-04

- **验收**　验证跨集编译闭包、试编译失败隔离和资产清单查询次数。

## M12

**单进程双向录制**　[ADR-11](../../05-adr/11-single-process-bidirectional-capture-and-recording-ux-adr.md) · F-08、F-09、F-10、F-11、F-12、F-15.4、F-15.5、F-16、SC-05、SC-07、SC-08

- **验收**　覆盖出入站方向、字节序、停止录制与探针释放。

## M13

**调用链因果树与时序视图**　[ADR-12](../../05-adr/12-packet-causality-call-tree-and-sequence-ux-adr.md) · [ADR-13](../../05-adr/13-traffic-debug-tree-metadata-hydration-and-ux-repair-adr.md) · F-10、F-11、F-12、F-13、F-15.2、F-15.6、SC-04、SC-05、SC-07

- **验收**　核对破环、缺失片段缝合、元数据回填及泳道顺序。
