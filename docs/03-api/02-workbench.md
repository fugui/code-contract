# 工作台导航与录制查询

- 模块内使用相对根路径。宿主补齐 `/contract` 前缀。产品选择沿用 `product_id`。工作台 `/dashboard?view=tasks|overview` 支持分享。
- `/proto-catalog?catalog_view=inbox&kind=UNCLAIMED&search=服务名` 可带 `arch_process_id`。旧 `/architecture?tree=inbox` 转入同一处理页。未上线的契约不自动创建认领事实。
- `/topology?view=PHYSICAL&topo_focus=proc_7` 定位标准进程，逻辑模块用 `mod_7`。
- `/record?session_id=7` 定位批次。`/call-chains?service_name=服务名` 按服务查可见批次，显式批次优先。
- GET `/api/recording-sessions` 增加可选正整数 `session_id` 与 `service_name`。后者按原名及产品内已知映射精确查询有记录的批次，同一批次只计一次。非法编号返回 400。产品与可见性限制先于分页，列表无权项不可见，详情权限不变。省略新参数兼容原查询。
- 普通服务认领仅允许模块或所属子系统负责人、管理员执行。仅为相关开发人员或功能组负责人的用户提交时返回 403，不修改服务归属。多实例归并仍限管理员。
