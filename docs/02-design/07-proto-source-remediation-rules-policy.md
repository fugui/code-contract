# Proto 源码整改规则策略与低打扰治理规范

- **文档版本**：`v1.0.0`
- **日期**：`2026-12-07`
- **状态**：✅ 已定稿并实施
- **上位决策**：[`ADR-35`（业务仓 Proto 源码源头整改 Plan → Approve → Apply 架构决策）](../05-adr/35-proto-source-remediation-and-plan-apply-governance-adr.md)
- **关联设计**：[`04-control-plane-and-web-console.md`](./04-control-plane-and-web-console.md) §4.22（`/proto-remediation` 工作台）

---

## 1. 治理原则与职责边界

### 1.1 核心指导原则：容许漏报，严控误报与业务打扰

业务仓存量 `.proto` 历史基线跨度大、包含团队内部定制扩展（如 `pg/` 子目录组织约定、`uService` DSL、C/C++ 预处理指令与 `DOPHI` 宏）。若将平台入库清洗与增量开发规范的全部检查直接下发至存量整改工作台，会产生大量无实际编译收益、甚至违背团队既有约定的噪音，消耗业务 Owner 审阅精力。

因此，`/proto-remediation` 源码整改引擎确立以下策略口径：

1. **宁可漏报，绝不误报**：存量源码整改单只保留**零语义争议的自动卫生修复（L1）**与**直接导致编译失败/解析失败的硬伤（L2/L3）**。
2. **存量清债与增量门禁分离**：
   - **存量源码整改（`/proto-remediation`）**：聚焦文件编码/格式卫生（BOM、CRLF、`syntax = "proto2";`、`import` 引号分号斜杠与去重、重复 `package` 去重）及会直接阻断 `protoc` / C++ 编译的硬伤。
   - **规范与 MR 门禁（`/proto-governance`）**：继续承担全部全量静态规范（如包名分层、字段小驼峰、服务/消息大驼峰、文件命名、`*Msg.proto` 约束、前导注释、标准词根、枚举风格等）在增量 MR 与合标度盘的治理职责，不将其存量告警灌入源码整改待办。
3. **内部合法约定静默放行**：对于团队明确认可或由构建/清洗脚本兜底的约定（如 `pg/` 目录结构、`uService` DSL、C/C++ 预处理指令与 `DOPHI` 宏），在整改引擎中静默跳过，不打扰业务研发。

---

## 2. 生效规则全量清单（Wave 1）

### 2.1 L1：纯源码卫生（`L1_HYGIENE`，共 7 条，允许自动回写）

全部 L1 规则满足**零语义变更、零构建路径影响、零线协议影响**，按固定 `apply_order` 顺序执行，并在单文件应用后经过 `protocompile/parser` 语法预检：

| 规则 ID | 顺序 (`apply_order`) | 规则名称 | 触发条件与修正动作 | 强约束与安全护栏 |
| :--- | :---: | :--- | :--- | :--- |
| `REM-L1-001` | `10` | 剥离 UTF-8 BOM 头 | 移除文件起始处的 `\xEF\xBB\xBF` 3 字节序列 | 仅去除文件头 BOM，不改变文件内部任何字符编码与注释 |
| `REM-L1-002` | `20` | 统一行尾换行符为 LF | 将 `\r\n`（CRLF）及孤立 `\r`（CR）统一替换为 `\n`（LF） | 保持逻辑行内容与空行数量 100% 不变 |
| `REM-L1-003` | `30` | 缺失 `syntax` 时补齐 `proto2` | 当未声明 `syntax = "...";` 时，在文件头注释后插入 `syntax = "proto2";` | **硬护栏**：Protobuf 缺省即 `proto2`，严禁猜测写入 `proto3`；uService 与含宏文件已在入口跳过 |
| `REM-L1-004` | `40` | `import` 引号与分号规范化 | 将 `import 'foo.proto'` 单引号改为双引号，补全缺失末尾 `;` | 仅修正引号与分号格式，绝不改写引号内部路径 |
| `REM-L1-005` | `45` | `import` 路径分隔符归一化 | 将 `import` 路径中的 Windows 反斜杠 `\` 统一替换为 POSIX `/` | 仅做 `\` → `/` 字符替换，保留前导 `./`，不做跨目录重映射 |
| `REM-L1-006` | `50` | 同文件重复 `import` 去重 | 保留首次出现的 `import`，删除后续冗余重复行 | 仅在修饰符（`public` / `weak` / 无）与规范路径完全一致时去重 |
| `REM-L1-007` | `60` | 同文件完全一致重复 `package` 去重 | 当同一文件出现多行完全相等的 `package` 声明时保留首行并移除冗余行 | **硬护栏**：含非法字符或存在多个不同 `package` 时严禁自动改写或删除 |

---

### 2.2 L2：构建 / 编译硬伤（`L2_BUILD_IMPACT`，共 2 条，仅输出人工待办）

此类规则在源码层直接阻断标准编译器解析或导致生成代码编译失败，需要业务研发评估修改（仅以 `manual_findings` 呈现，禁止自动化脚本擅自改码）：

| 规则 ID | 来源 | 风险等级 | 规则名称 | 触发条件与影响说明 |
| :--- | :--- | :--- | :--- | :--- |
| `NORM-003_INVALID_PACKAGE` | 引擎原生 | `L2_BUILD_IMPACT` | `package` 标识符含非法字符 | `package` 标识符包含 `[^A-Za-z0-9_.]`（如 `-` 或 `/`），修正将影响 C++ `namespace` 与协议全名 |
| `SPEC-FIELD_CASE_INSENSITIVE_UNIQUE` | `SPEC-*` 桥接白名单 | `L2_BUILD_IMPACT` | Message 字段忽略大小写唯一性 | 同 Message 内存在忽略大小写后重名的字段（如 `systemState` 与 `systemstate`），`protoc` 生成 C++ 访问器统一转小写会导致编译期重定义失败 |

---

### 2.3 L3：不可自动修正硬伤（`L3_MANUAL_ONLY`，共 3 条，仅输出人工待办）

| 规则 ID | 来源 | 风险等级 | 规则名称 | 触发条件与处置说明 |
| :--- | :--- | :--- | :--- | :--- |
| `NORM-003_PACKAGE_CONFLICT` | 引擎原生 | `L3_MANUAL_ONLY` | 同文件多个相互冲突的 `package` 声明 | 同一文件出现两个以上不同的 `package` 声明，无法自动去重，需人工核对保留权威包名 |
| `R8_QUARANTINE` | 流水线隔离 | `L3_MANUAL_ONLY` | 流水线 R8 编译隔离文件 | `ProtoFile.pipeline_status == QUARANTINED`（如跨仓影子符号冲突、缺失依赖等），由流水线真实编译结果驱动 |
| `L3_SYNTAX_PRECHECK_FAILED` | 引擎预检门禁 | `L3_MANUAL_ONLY` | 单文件 `protocompile` 语法预检失败 | 针对**非静默跳过文件**，全量应用本文件 L1 建议后仍无法通过 `protocompile/parser` 语法解析时，撤销该文件全部 L1 自动条目并降级为人工处理 |

---

## 3. 显式取消与静默跳过策略

为贯彻「快捷、容许漏报、不打扰用户」原则，以下规则或文件类型**退出或静默跳过**源码整改流程：

| 原规则 ID / 类别 | 处理方式 | 决策依据 |
| :--- | :--- | :--- |
| `NORM-007_PG_FLATTEN`（`/pg/` 目录告警） | **彻底删除** | 团队规范明确要求 `.proto` 放在 `pg/` 目录下（支持子目录），统一由构建脚本与平台清洗脚本处理，无需业务整改 |
| `NORM-006_USERVICE_DSL`（uService DSL 文件） | **取消上报，整文件静默跳过** | `uService` 为内部约定扩展语法，不需要业务改写为标准 `proto service`；对命中 `is_uservice_source` 或检测到 `uService <Name>` 声明的文件直接静默跳过 L1 扫描、单文件语法预检与 `SPEC-*` 检查，**彻底消除连带误报 `L3_SYNTAX_PRECHECK_FAILED`**（若流水线真实发生 `R8_QUARANTINE` 编译隔离则仍如实展示） |
| `NORM-004_DIRECTIVE_MACRO`（预处理指令与宏文件） | **取消上报，整文件静默跳过** | 包含 `#include`/`#define`/`#ifdef` 等预处理指令或 `DOPHI_DECLARE_MESSAGE` 等宏的源文件为内部构建器合法输入，同 `uService` 一致在入口直接静默跳过 L1、语法预检与 `SPEC-*` 检查（仅保留真实 `R8_QUARANTINE`） |
| 非白名单 `SPEC-*` 静态检查规则（`PKG_NAMING`、`FIELD_CAMEL_CASE`、`SVC_PASCAL_CASE`、`RPC_PASCAL_CASE`、`MSG_PASCAL_CASE`、全部 `ENUM_*`、`FILE_NAMING`、`SVC_SINGLE_PER_FILE`、`DD_FILE_*`、`COMMENT_REQUIRED`、`VOCAB_STANDARD_TERM` 及自定义非白名单规则） | **不桥接进入整改单** | 容许存量漏报，避免海量存量命名/注释/风格告警淹没待办；上述规范统一在「规范与 MR 门禁（`/proto-governance`）」面向增量提交与合标看板治理 |

---

## 4. 桥接白名单、三层豁免与自动核销

1. **白名单机制（`RemediationSpecRuleAllowlist`）**：
   - 位于 `internal/server/remediation/spec_bridge.go`，当前白名单仅包含 `["FIELD_CASE_INSENSITIVE_UNIQUE"]`；
   - 仅当静态规则同时满足 **“在白名单内” 且 “`contract_check_rules.is_enabled = true`”** 时，才参与整改单人工待办生成。
2. **三层豁免叠加**：
   - **规则全局开关与路径豁免**：受 `contract_check_rules.is_enabled` 与 `exemption_rule`（如 `exclude_paths: ["hsi/"]`）约束；
   - **仓库级豁免配置（`contract_git_repos.repo_normalize_config_json`）**：支持 `exempt_files`（含 glob 通配）与 `disabled_rules`（支持同时匹配 `REM-L1-*`、`NORM-*` 及 `SPEC-*` / 原规则码）；
   - **未归属隔离仓跳过**：遵循 `ADR-36`，`subsystem_element_id IS NULL` 的 `UNASSIGNED` 隔离仓不生成整改单。
3. **合入自动核销闭环**：
   - 业务仓合入修复后，下一次 Git 同步触发 `VerifyPlansForRepo` 复检：
     - 已批准的 `L1` 条目：原文件不再触发对应规则且通过语法校验时，自动标记为 `VERIFIED`；
     - `SPEC-FIELD_CASE_INSENSITIVE_UNIQUE`：使用同一套 `isSilentSkipSource` 与 `EvaluateProtoSpecManualFindings` 复算，不再命中时自动标记为 `VERIFIED`。

---

## 5. 后续规则调整准入标准

后续若需向「源码整改建议」新增自动修复规则或扩充 `RemediationSpecRuleAllowlist` 白名单，须同时满足：

1. **高信噪比 / 零误报**：规则在典型存量仓库上不会把内部合法语法（`uService`、预处理宏、`pg/` 目录）误判为待办；
2. **明确的编译/协议收益**：L1 规则必须保持 100% 确定性与零语义变更；L2/L3 规则必须对应明确的编译失败、符号冲突或跨端契约风险；
3. **可独立核销**：规则在业务合入后能被 `VerifyPlansForRepo` 确定性复检核销。
