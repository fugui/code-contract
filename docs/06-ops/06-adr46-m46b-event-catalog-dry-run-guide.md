# ADR-46 M46-B 事件目录 `dry_run` 预演操作指引

> **对应决策**：[ADR-46 v2.6.0](../05-adr/46-pubsub-recording-boundary-blind-capture-adr.md)（§1.2 口径②、D7.3、附录 B `EventCatalogManifest v1.0`）。
> **适用对象**：现网验证 / 产品侧协同同事。
> **任务目标**：用三仓静态扫描产出的 `event-catalog.json` 对平台现有产品 Protobuf 编译池执行**纯只读预演（`dry_run=true`）**，实测真实可解析率（`MATCHED` / `AMBIGUOUS` / `NOT_FOUND` 分布），为 M46-B 事件目录落地与盲录载荷自动解码提供基线依据。

> **安全边界**：`dry_run=true` **完全只读、不写库、不影响现有录制与重放、绝不开启任何注入权限（`inject_enabled`）**。

---

## 0. 背景与预期价值

在 [ADR-46](../05-adr/46-pubsub-recording-boundary-blind-capture-adr.md) 中：

- **M46-A（已完成真机验收）**解决「先把未知 topic 的二进制载荷录下来」，但未建档的观测记录默认仅展示十六进制字节流；
- **M46-B（代码已合入，待补现网实数）**不另造第二套 `.proto` 文件，而是导入一份轻量 JSON 事件目录（记录每个 `topic` 对应的 Protobuf Message 名称或 C 结构体偏移），直接复用平台**已有的产品 Protobuf 编译池**把盲录载荷解码为可读 JSON。

此前现网已测出**名称覆盖率**（三仓静态清点去重 850 个 topic，命中 140 个活跃 topic 中的 65 个，即 `46.4%`），但仍缺少 ADR-46 §1.2 留待验证的**口径②——产品 Proto 编译池内真实可解析率**：

| 状态 | 含义 | 后续动作 |
| --- | --- | --- |
| `MATCHED` | 在目标版本 Proto 编译池中唯一命中，导入后可直接解码 JSON | 计入真实可解析率 |
| `AMBIGUOUS` | 多包或同名文件导致存在多个候选 Message，响应中会列出全部候选 | 需补 `proto_file` 或完整包名消歧 |
| `NOT_FOUND` | 在平台当前版本 Proto 编译池中未找到对应 Message | 确认类名差异或是否未纳入描述集 |

---

## 1. 第 1 步：导出 `event-catalog.json`

基于现有三仓（如 `swp` / `wa` / `sc`）静态 topic 扫描脚本，按 [ADR-46 附录 B](../05-adr/46-pubsub-recording-boundary-blind-capture-adr.md)（`EventCatalogManifest v1.0`）格式导出 JSON 文件。

### 1.1 关键字段速查

| 字段 | 位置 | 必填 | 说明 |
| --- | --- | --- | --- |
| `schema_version` | 顶层 | 是 | 固定 `"1.0"` |
| `source_repos` | 顶层 | 否 | 扫描来源仓库名列表（如 `["swp", "wa", "sc"]`） |
| `events` | 顶层 | 是 | 事件目录条目数组（不能为空） |
| `topic` | 条目 | 非动态必填 | 精确 topic 名，严格 `≤ 63B` 且不含 NUL；**与 `topic_pattern` 二选一互斥** |
| `is_dynamic` | 条目 | 否 | 默认 `false`；运行期拼接的动态 topic 置为 `true` |
| `topic_pattern` | 条目 | 动态必填 | 动态 topic 模式（如 `"UNIT_STATUS_{unitId}"`），**与 `topic` 互斥**；仅作参考模板，不进精确白名单 |
| `payload_format` | 条目 | 是 | 枚举：`"PROTOBUF"` \| `"C_STRUCT"` \| `"RAW_BYTES"` |
| `payload_type` | 条目 | `PROTOBUF`/`C_STRUCT` 必填 | Protobuf Message 全名或 C++ 短类名（短类名可由 `dry_run` 自动搜索并列出重名候选），或 C 结构体名 |
| `proto_file` | 条目 | 否 | 可选 `.proto` 相对路径，用于同名 Message 消歧 |
| `struct_size` | 条目 | 有 `struct_layout` 时必填 | 结构体固定总字节数，用于校验 `offset + field_size <= struct_size` |
| `struct_layout` | 条目 | `C_STRUCT` 必填 | 字段定义数组（`name` / `type` / `offset` / 可选 `size`、`is_correlation`） |
| `publishers` / `subscribers` | 条目 | 否 | 发布/订阅方模块或进程名线索 |
| `stateful` | 条目 | 否 | 默认 `false`；仅写入提示位 `stateful_hint`，**严禁也不会开启 `inject_enabled`** |
| `correlation_field` | 条目 | 否 | A 类有状态事件的关联字段名或 JSON 字段路径 |
| `source_refs` | 条目 | 否 | 代码出处定位列表（`repo-rel-path:line`） |

### 1.2 精简样例 JSON

```json
{
  "schema_version": "1.0",
  "source_repos": ["swp", "wa", "sc"],
  "events": [
    {
      "topic": "WAC_STATUS_TOPIC_CHANGED",
      "payload_format": "PROTOBUF",
      "payload_type": "WACStatusChangedMsg",
      "proto_file": "wa/wal/proto/wac_status.proto",
      "publishers": ["wal"],
      "source_refs": ["wal/src/support/stateManager/WALStateManager.cpp:94"]
    },
    {
      "topic": "MSC_PARA_EVENT",
      "payload_format": "C_STRUCT",
      "payload_type": "SCActionResultAvailableMsg",
      "struct_size": 16,
      "struct_layout": [
        { "name": "errorCode", "type": "uint64_le", "offset": 0 },
        { "name": "actionId", "type": "int32_le", "offset": 8, "is_correlation": true },
        { "name": "isCancelled", "type": "int32_le", "offset": 12 }
      ],
      "publishers": ["sc"],
      "subscribers": ["wal"],
      "stateful": true,
      "correlation_field": "actionId"
    },
    {
      "is_dynamic": true,
      "topic_pattern": "UNIT_STATUS_{unitId}",
      "payload_format": "PROTOBUF",
      "payload_type": "UnitStatusMsg"
    },
    {
      "topic": "LEGACY_CUSTOM_BIN_EVENT",
      "payload_format": "RAW_BYTES",
      "description": "暂未提取结构体，先按原始字节观测"
    }
  ]
}
```

### 1.3 提取提示（降低脚本改造成本）

1. **短类名兼容**：若 C++ 源码难以直接拼出 `.proto` 的 `package` 前缀，先填短类名即可，`dry_run` 会自动在全池搜索并返回 `MATCHED` 或带候选列表的 `AMBIGUOUS`；
2. **先全量纳管**：暂未提取出载荷类型的 topic 先标 `"payload_format": "RAW_BYTES"`，不阻塞预演；
3. **无需判断重放安全性**：清单只负责解码定义与线索提示，平台导入逻辑强制 `inject_enabled=false`。

---

## 2. 第 2 步：执行 `dry_run=true` 只读预演

任选以下**方式 A** 或**方式 B** 执行（两者调用同一接口）。

### 方式 A：前端页面操作（推荐，最直观）

1. 登录平台，切换到目标**产品**与**版本**；
2. 进入「架构工作台 → 事件契约绑定」页；
3. 点击打开「批量导入事件目录」弹窗；
4. 粘贴或上传 `event-catalog.json`，点击**预演校验（`dry_run`）**；
5. 查看并导出/记录弹窗汇总统计与 `AMBIGUOUS` / `NOT_FOUND` 明细。

### 方式 B：`curl` 命令行调用

```bash
curl -sS -X POST "<平台地址>/api/contract-event-catalog/import?dry_run=true&version_id=<目标版本ID>" \
  -H "Authorization: Bearer <登录JWT>" \
  -H "X-Product-Id: <产品ID>" \
  -H "Content-Type: application/json" \
  --data-binary @event-catalog.json > dry_run_result.json
```

> 提示：若省略 `version_id` 参数，服务端默认使用当前产品的活跃版本。

### 2.1 响应关键字段解读

| 字段 | 说明 |
| --- | --- |
| `dry_run` | 固定 `true`（本次未写入数据库） |
| `product_id` / `version_id` | 实际校验的产品与版本 ID |
| `descriptor_fingerprint` | 目标版本 Proto 描述集指纹（若后续执行正式导入，须原样回传以校验快照未变） |
| `manifest_sha256` | 服务端按规范化 JSON 重算的清单指纹 |
| `summary.total` | 本次提交的总条目数 |
| `summary.matched` | Proto 编译池唯一匹配成功数 |
| `summary.ambiguous` | 重名歧义数（需人工或脚本补 `proto_file` / 包名） |
| `summary.not_found` | 编译池中未找到数 |
| `summary.valid` / `summary.invalid` | 格式与匹配校验通过数 / 失败数（如 `topic > 63B`、互斥冲突、结构体越界等） |
| `summary.forbidden` | 若后续正式导入，无模块负责人或管理员权限的条目数 |
| `items[]` | 逐条明细：`match_status`、`candidates[]`（歧义候选 `full_name` + `proto_file`）、`errors[]`、`warnings[]` |

---

## 3. 第 3 步（可选）：测试环境正式导入与端到端解码抽检

若第 2 步中 `matched` 比例理想，可在**测试环境**顺带完成端到端解码闭环验证（需要目标模块负责人或 `contract_admin` 权限）：

1. 携带预演返回的 `descriptor_fingerprint` 执行正式导入（存在未匹配项时可显式加 `&skip_errors=true` 仅导入有效项，未加时任意失败会触发原子事务回滚）：
   ```bash
   curl -sS -X POST "<平台地址>/api/contract-event-catalog/import?dry_run=false&version_id=<目标版本ID>&descriptor_fingerprint=<预演返回的指纹>&skip_errors=true" \
     -H "Authorization: Bearer <管理员或负责人JWT>" \
     -H "X-Product-Id: <产品ID>" \
     -H "Content-Type: application/json" \
     --data-binary @event-catalog.json
   ```
2. 确认导入后默认状态为 `decode_enabled=true`、`inject_enabled=false`（不会修改或篡改任何已批准绑定锁定的 `catalog_sha256`）；
3. 在平台打开一条已盲录的该 topic 观测记录详情（需会话所有者或管理员权限），确认原本的 Hex 载荷已自动解码为可读 JSON。

---

## 4. 第 4 步：脱敏回传模板

> **脱敏红线**：请勿回传真实宿主机 IP、工号/用户名、个人绝对路径或业务明文载荷，仅回传统计口径、错误分类与脱敏样本。

请复制以下表格回填后反馈：

```markdown
### M46-B 事件目录 `dry_run` 预演回传

- 执行日期：YYYY-MM-DD
- 目标产品 / 版本快照描述（脱敏）：<产品代号> / <版本标识>
- 扫描来源仓库：<如 swp / wa / sc>

| 指标 | 数值 | 备注 |
| --- | --- | --- |
| 清单总条目数 (`summary.total`) | 待填 | 含精确 / 动态 / RAW_BYTES |
| `PROTOBUF` 条目数 | 待填 | 用于计算真实可解析率分母 |
| `C_STRUCT` 条目数 | 待填 | |
| `RAW_BYTES` 条目数 | 待填 | |
| `MATCHED` (`summary.matched`) | 待填 | 真实可解析率 = `matched / PROTOBUF条数` |
| `AMBIGUOUS` (`summary.ambiguous`) | 待填 | |
| `NOT_FOUND` (`summary.not_found`) | 待填 | |
| `INVALID` (`summary.invalid`) | 待填 | 列出主要校验失败类型（如超 63B / 互斥 / 越界） |
| `FORBIDDEN` (`summary.forbidden`) | 待填 | 若使用管理员账号执行应为 0 |

#### `AMBIGUOUS` / `NOT_FOUND` 主要归因分类（抽样 3–5 类即可）
1. 短类名多包重名：约 N 条，示例原因 ...
2. C++ 类名与 `.proto` Message 名不一致：约 N 条，示例原因 ...
3. 事件专用 `.proto` 未纳入平台编译池：约 N 条，示例原因 ...

#### 可选：端到端解码抽检（第 3 步）
- 是否执行正式导入：是 / 否
- 抽检观测记录能否正确解码为 JSON：是 / 否 / 未执行（附脱敏说明）
```
