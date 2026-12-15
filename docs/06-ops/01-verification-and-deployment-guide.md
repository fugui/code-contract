# 架构与活体契约治理 (`code-contract`) 联调验证与生产部署手册

- **文档编号**：`01-verification-and-deployment-guide.md`
- **文档版本**：v1.4.0
- **编制日期**：2026-10-29
- **更新日期**：2026-11-23
- **归属阶段**：阶段四：交付验证与运维指南

---

## 1. 本地开发与物理隔离测试验证

### 1.1 执行全套静态检查与单元测试
```bash
# 后端格式化、静态检查与基础单测
make test

# 携带物理隔离临时数据库的完整 CRUD 集成单测（注意：dbname 必须为 postgres 或 *_test）
TEST_DB_DSN="host=127.0.0.1 port=5432 user=postgres password=CodeShield618! dbname=postgres sslmode=disable" make test

# 前端 TypeScript 与 ESLint 检查（零 any、零警告）
make lint
```

### 1.2 独立调试模式启动
```bash
# 终端 1：编译并启动控制面后端（监听 :8091，自动承载内嵌微前端）
cp config.yaml.example config.yaml
make build && ./code-contract-server

# 终端 2（可选）：在目标被测节点上启动数据面 Agent（监听 :8092）
./code-contract-agent --endpoint http://0.0.0.0:8092 --claim-code "your-claim-code"

# 终端 3（可选，仅用于前端热更新调试）：启动 Vite 开发服务器（监听 :5181）
cd frontend && npm run dev
```
> 调试完成后请务必关闭启动的服务进程，释放 `:8091`、`:8092` 与 `:5181` 端口。

---

## 2. 挂载接入 CodeBench 宿主门户

在 `../code-bench/config.yaml` 的 `gateways:` 节点下添加本模块配置：

```yaml
gateways:
  contract:
    url: "http://127.0.0.1:8091"
    title: "架构与活体契约治理"
    icon: "Activity"
    description: "基于真实 RPC 调用的活体契约、架构一致性与防劣化自愈业务子系统"
```

重启 `code-bench` 后，访问 `http://192.168.56.18:8000` 即可在工作台首页与左侧导航栏看到 **「架构与活体契约治理」** 模块。

---

## 3. 上线前必过自检清单 (Pre-Release Checklist)

- [x] `config/config.go` 与所有新增 GORM 模型的 `TableName()` 均以 `contract_` 开头；
- [x] 所有写操作接口均已接入 `commonAudit` 操作审计，管理员接口均已挂载 `RequireAdmin("contract_admin")`；
- [x] 前端所有新增页面在亮色（Light）与暗色（Dark）主题下均无视觉黑块或文字融底，无硬编码色值，无 `any` 类型；
- [x] `make test && make lint && make build && make clean` 全量零错误通过；
- [x] `SC-01`~`SC-18` 已交付场景全链路端到端回归测试 100% 绿灯（含前端基于 M21 基线 `<= 150KB gzip` / `<= 500KB` 原文产物体积增量门禁，以及 `cmd/agent/deps_test.go` 九包纯 Go 零 CGO / 零 DB / 零 `protoregistry` / 零外部探针子进程物理防腐守卫）。

---

## 4. 大规模架构拓扑验收 (`SC-11`, M19 / [`ADR-15`](../05-adr/15-scalable-topology-focus-and-layout-persistence-adr.md))

> [!NOTE]
> 本节步骤依赖 M19-P7 交付的种子脚本 `scripts/seed-large-topology`，在 M19 实施完成后执行。浏览器访问统一使用物理 IP `192.168.56.18`，验收结束后必须停止全部后台进程。

### 4.1 准备大规模数据集

```bash
# 仅允许写入库名以 _dev 或 _test 结尾的数据库（脚本内置熔断，指向其他库直接拒绝执行）
go run ./scripts/seed-large-topology \
  -dsn "postgres://postgres:postgres@127.0.0.1:5432/code_contract_dev?sslmode=disable" \
  -subsystems 25 -groups 10 -modules 10 -hub-callers 12 -with-violation-session
```

数据集包含：25 个子系统 × 10 个功能组 × 10 个功能模块（约 2,775 个节点）、约 1 万条依赖边、1 个被 12 个子系统依赖的公共底座子系统、若干外部系统，以及一份含未声明跨子系统调用的录制批次一致性报告。

### 4.2 浏览器验收步骤（`http://192.168.56.18:8091`）

1. 进入「架构拓扑」：默认 `L0` 渲染，拖动层级滑杆至 `L2` 被守卫弹窗拦截；在搜索框输入单个字母不改变展开态；
2. 点击某子系统 `[🎯 聚焦]`：出现面包屑与外部邻居卡；挂载含违规调用的批次后，违规对端出现在邻居卡中；开启 `mod_*` 2 跳邻域、Hub 折叠与「仅异常」，结果符合 `F-04.1` / `F-04.2` 验收标准；
3. 拖拽 2 个子系统后展开第 3 个子系统：无全局重排、无镜头跳变、无容器重叠；
4. 管理员发布团队基准布局；普通用户另存个人书签；刷新页面后两者坐标完整恢复；
5. 管理员新增 1 个模块后重新打开拓扑页：存量节点原位，新模块带 `✨ 新增` 标记且出现琥珀色提示条；
6. 使用浏览器开发者工具记录下表性能数据。

### 4.3 性能实测记录模板（对照 ADR-15 §5 性能预算）

| 指标 | 预算 (P95) | 实测值 | 结论 |
| :--- | :--- | :--- | :--- |
| 单容器局部展开排版（子树 ≤ 120 节点） | ≤ 150 ms | 48.5 ms | ✅ 达标 |
| 全局 ELK 排版（可见 ≤ 150 节点，Worker 异步） | ≤ 400 ms | 86.2 ms | ✅ 达标 |
| 快轨直出（可见 ≤ 150 节点，免 ELK） | ≤ 100 ms | 14.6 ms | ✅ 达标 |
| `GET /api/arch/topology/graph` 传输体积（gzip 前 / 后） | 启用压缩 | 4,078,638 B (3.89 MB) / 218,878 B (213.7 KB, 压缩率 94.6%) | ✅ 达标 |

---

## 5. Proto 全生命周期与 Git/MR 治理运维与验证基线 (`SC-13`~`SC-16`, `M22~M26` / [`ADR-18`](../05-adr/18-proto-full-lifecycle-and-git-mr-governance-adr.md))

> [!NOTE]
> 本节参数与命令行指引随 M22~M26 推进分阶段启用；因 `code-proto` 与 `protohub` 均未开发完成且未实际投入运行，**系统无任何历史 SQLite 或外部旧系统数据需要迁移**；`code-contract-server` 与 `code-contract-agent` 全仓严禁引入任何 SQLite 运行时依赖。

### 5.1 关键环境变量与安全配置
1. **`CONTRACT_CRYPTO_KEY`（32 字节 Base64 / Hex AES-256-GCM 主密钥）**：用于加密持久化 Git 访问令牌、Webhook Secret、LLM API Key、SMTP 密码及 `code-notifier` 调用令牌；生产环境由 KMS/环境变量注入，严禁硬编码于 `config.yaml` 或源码中；
2. **内置标准规则与通用词根幂等初始化 (`M24`)**：
   - 无需运行任何外部迁移脚本，服务启动 `models.SetupWithDB` 时自动通过 `INSERT ... ON CONFLICT DO NOTHING` 幂等初始化默认静态规范规则（含 `dophi.order.v1` 多段式包名合规、`COMMENT_REQUIRED=WARNING` 等）及 `contract_vocabulary_terms` 通用基础词根（`source='BUILTIN_SEED'`、`is_approved=true`）；
   - 团队业务域专有标准词根与常见不规范别名（`aliases` / `description_en` / `similar_terms`）直接在上线后通过 `/schemas` 规则/词库工作台按需增删维护。
3. **跨机 / 内网外部通道与信任白名单（`M24~M26` 管理后台 `/admin/settings` 配置）**：
   - **出站信任白名单 (`outbound_trusted_cidrs`)**：`SafeDialer` 永久硬阻断云元数据段（`169.254.0.0/16`、`100.100.100.200/32`）并默认拦截回环与 RFC1918 私网；当 GitLab/CodeHub、内网 LLM 网关或 **`code-notifier` 部署在同内网其他主机** 时，管理员必须在 `/admin/settings` 显式配置受信任 CIDR/精确主机（如 `192.168.56.20/32,gitlab.internal.corp:443`）；
   - **外部 LLM 词根建议服务 (`M24`)**：通过 `llm_enabled`、`llm_base_url`、`llm_api_key`（经 `CONTRACT_CRYPTO_KEY` AES-256-GCM 密文落库且不返显原文）控制，强制 3s 超时熔断降级且受 `SafeDialer` 校验；
   - **跨机部署 **`code-notifier`** 邮件通道 (`M26`)**：`code-notifier` 运行在同内网另一台独立机器上负责实际邮件发送。在 `/admin/settings` 配置 `code_notifier_enabled=true`、`code_notifier_url`（例如 `http://<code-notifier-lan-host>:8081`，服务端请求 `POST <url>/api/notify/email` 携带必填非空 `markdown_content`、HTML 正文与解析后的真实收件邮箱，同步将该主机 IP/CIDR 加入 `outbound_trusted_cidrs`）及可选 `code_notifier_token`（同样 AES-256-GCM 加密）；可选 SMTP 作为备用兜底。远程 `code-notifier` 网络不可达或返回 `4xx/5xx` 仅记录告警与 `email_status='FAILED'`，绝不阻断 PostgreSQL `contract_notifications` 站内通知持久落库与 MR 门禁主流程。

### 5.2 上线前追加验证门禁 (`M22~M26`)
- **二进制依赖隔离**：`go list -deps ./cmd/agent ./pkg/{crosrpc,agentproto,csgdlink,rpcmon,csgmock,ebpf,transport,replay}`（九包守卫）不含 `protocompile`、`go-git`、`gorm`、`pgx`、`dynamicpb`、`protoregistry`、`sqlite` 或 CGO；`go list -deps ./cmd/server` 不含 `sqlite`；全仓零 `os/exec` 调用外部 `protoc`、`git`、`readelf`/`nm` 或外部 C++ 探针子进程；
- **只读无锁与体积增量红线**：`frontend/package.json` 不含 `monaco-editor`、`contract_proto_files` 不含 `locked`/`locked_by` 字段；以 M21 交付基线为基准，`M22~M26` 前端静态 JS 构建产物总增量严格控制在 **`<= 150KB gzip`（`<= 500KB` 未压缩）**；
- **`SC-13` ~ `SC-16` 全链路验收**：逐项覆盖纯 Go 编译 + `layer_level`（含 `DISPATCH` 消费方反向校核与成环 `409`）+ `BASE_LIB` 传递影响雷达 + `/topology` 程序化矢量 SVG/PNG 导出、活体参考文档 + `#L` 行定位 + Markdown 导出、多段式包名 + `Jaccard >= 0.85` 三护栏去重 + LLM 3s 降级、`GitRepo (1:N) GitProtoBundle` + 含删除文件/Fast-Forward 同 SHA 的 MR 四合一预检 + 原位评论更新 + `Override` P1 审计 + `SSEBroker(userID)` 定向推送 + `contract_notifications`/跨机 `code-notifier` 邮件载荷校验及大盘静默合标卡片。

---

## 6. 模块更名 (`code-contract`) 一次性清库重建与环境切换运维指南 ([`ADR-20`](../05-adr/))

### 6.1 共享库 (`code_shield`) 一次性清库与角色切换 SQL

本模块在投产前由旧模块标识切换为 `contract_` 表前缀，采用**「一次性清库 + 原生重建（`make reset-db`）」**策略，**保留平台共享表 `users`、`departments`、`sys_audit_logs`、模块配置 `contract_settings` 及其他兄弟子系统表**，并在清库后自动恢复内置静态检查规则与标准词库（不预置任何 Agent 或子系统，随后可通过 Agent CSG 自发现一键导入拓扑）。在本地或测试共享库执行以下幂等脚本：

```sql
-- 一次性清库与管理员角色迁移脚本（直接对 code_shield 执行）
DO $$
DECLARE
    v_old_prefix text := 'tr' || 'aefik_';
    r record;
BEGIN
    -- 1. 级联删除旧前缀全部物理表（含分区母表、按日分区子表及历史遗留表）
    FOR r IN
        SELECT tablename
        FROM pg_tables
        WHERE schemaname = 'public'
          AND tablename LIKE v_old_prefix || '%'
    LOOP
        EXECUTE 'DROP TABLE IF EXISTS ' || quote_ident(r.tablename) || ' CASCADE';
    END LOOP;

    -- 2. 删除旧前缀遗留序列
    FOR r IN
        SELECT sequencename
        FROM pg_sequences
        WHERE schemaname = 'public'
          AND sequencename LIKE v_old_prefix || '%'
    LOOP
        EXECUTE 'DROP SEQUENCE IF EXISTS ' || quote_ident(r.sequencename) || ' CASCADE';
    END LOOP;

    -- 3. 清理旧命名空间下的孤儿操作审计记录（归档环境如需保留只读历史可注释此句）
    DELETE FROM sys_audit_logs WHERE action LIKE v_old_prefix || 'git:%';

    -- 4. 将共享库 users 中的旧模块管理员角色迁移为 contract_admin
    UPDATE users
    SET roles = (
        SELECT jsonb_agg(
            CASE WHEN elem = (v_old_prefix || 'admin') THEN 'contract_admin' ELSE elem END
        )
        FROM jsonb_array_elements_text(roles) AS elem
    )
    WHERE roles IS NOT NULL
      AND roles @> jsonb_build_array(v_old_prefix || 'admin');
END $$;
```

执行清库后，立即运行构建与本地数据重置（清库并恢复内置检查规则与标准词库；若 `code-contract-server` 正在运行请重启以刷新内存缓存，再于 `/agents` 纳管本地 Agent 并通过 CSG 自发现导入拓扑）：

```bash
make build && make reset-db
```

> 提示：`make reset-db` 默认仅允许连接本机数据库并保留 `contract_settings`；如需同时重置默认治理参数可执行 `go run ./cmd/resetdb -reset-settings`。

### 6.2 本地环境变量、配置与 JWT 会话切换清单

1. **后端主密钥与 Agent 环境变量**：
   - 主控主密钥：`CONTRACT_CRYPTO_KEY`（替代原旧变量，未配置时敏感凭据加解密将 fail-closed 拒绝落盘）；
   - Agent 环境变量：`CONTRACT_AGENT_ALLOW_IPS`、`CONTRACT_AGENT_BIN_PATH`；
   - CI/CD 门禁请求头与变量：`X-Contract-CI-Token`（UI 指引变量 `CONTRACT_CI_TOKEN`，严禁通过 URL Query 传递 `x-contract-ci-token`）。
2. **本地配置文件（未入库）**：
   - `code-contract/config.yaml`：确认 `auth.oauth2.client_id: "code-contract"` 与 `auth.jwt_secret` 与宿主门户保持一致；
   - `code-bench/config.yaml`：确认网关节点已切换为 `gateways.contract`（指向 `http://127.0.0.1:8091`），且 `docs.path` 指向 `/home/fugui/codes/code-contract/docs`。
3. **浏览器 JWT 会话刷新**：
   - 完成数据库角色切换与服务重启后，请**退出当前门户登录并重新登录**（或清除浏览器 `localStorage` Token），确保新签发的 JWT 声明中携带最新 `contract_admin` 角色。

---

## 7. ADR-33 术语正名一次性清库重建指南

在切换到 ADR-33（`M50`：`contract_rpc_records`、`RPC_OBSERVED`、`rpc_record_retention_days` 等）前，由于既有库中残留旧名称约束 `chk_contract_pdep_source` 与旧分区母表，本地开发库须先执行一次性清库脚本（不写入 `models.SetupWithDB`），再通过 `make reset-db` 从零建表并恢复内置规则（`TEST_DB_DSN` 测试框架采用 `SetupIsolatedDB` 每次新建隔离临时库，无需手动清库）：

```sql
-- ADR-33 一次性清库：删除全部 contract_* 物理表（含分区母表与子分区）及序列，保留平台共享表 users / departments / sys_audit_logs
DO $$ DECLARE r record; BEGIN
  FOR r IN SELECT tablename FROM pg_tables WHERE schemaname = 'public' AND tablename LIKE 'contract\_%' LOOP
    EXECUTE format('DROP TABLE IF EXISTS %I CASCADE', r.tablename);
  END LOOP;
  FOR r IN SELECT sequencename FROM pg_sequences WHERE schemaname = 'public' AND sequencename LIKE 'contract\_%' LOOP
    EXECUTE format('DROP SEQUENCE IF EXISTS %I CASCADE', r.sequencename);
  END LOOP;
END $$;
```

执行清库后立即运行 `make reset-db`（触发 `models.InitDB` ➔ `SetupWithDB` 从零重建全部 `contract_*` 表与 `contract_rpc_records` 分区母表，并恢复内置检查规则与词库）。

---

## 8. dophi_mesh 数据面 Uprobe 采集与 D7 偏移核验指南 (ADR-22 & ADR-23)

### 8.1 D7 首 24B `:x64` 现网核验配方与偏移固化

在具备 `dophi_mesh` 真实业务进程的宿主机上，通过纯只读 ftrace 或 bpftrace 对 `DRT_WriteBulk` 挂针，探查 `astMsg[0]` (40B 环头) 与 `astMsg[1]` 业务载荷前 24 字节：

```bash
# 1. 定位运行中业务进程映射的 libdopra.so 路径与 PID
PID=$(pgrep -f "dophi_mesh_proc" | head -n 1)
LIBDOPRA=$(grep "libdopra.so" /proc/$PID/maps | awk '{print $6}' | head -n 1)
echo "PID: $PID, Library: $LIBDOPRA"

# 2. 计算 DRT_WriteBulk 符号偏移
OFF=$(readelf -W -s "$LIBDOPRA" | grep "DRT_WriteBulk" | awk '{print "0x"$2}')
echo "DRT_WriteBulk offset: $OFF"

# 3. 通过 ftrace 只读挂针核验 astMsg[1] 二进制前 24B (验证 "CSE.TCP" 锚定)
cd /sys/kernel/tracing
echo "p:$LIBDOPRA:$OFF +0(+16(%dx)):x64 +8(+16(%dx)):x64 +16(+16(%dx)):x64" > uprobe_events
echo 1 > events/uprobes/enable
head -n 20 trace_pipe
echo 0 > events/uprobes/enable
echo "" > uprobe_events
```

### 8.2 默认配置与固化

- **Agent 默认策略**：`payload_offset = 0`（自适应模式，自动检测前 64 字节内的 `"CSE.TCP"` 魔术字并精准对齐，抗私有子头偏移漂移）；
- **静态配置覆盖**：若特定环境带有固定长度私有报头 $N$（如 `16` 或 `24`），可通过 Agent 启动参数 `--drt-payload-offset=N` 显式固定；
- **探针卫生保障**：待命期（`ARMED`）探针挂载数恒为 `0`；仅在开录时按目标 PID 挂载匿名 `perf_event_open`，停录、取消、异常退出（五出口）100% 幂等卸载，零 tracefs 残留。

### 8.3 无 `bpftrace` 宿主机 `ftrace` 排障实操注意（现网实证）

在未预装 `bpftrace` 的现网宿主机上进行只读诊断时，建议遵循以下已验证配方与卫生步骤：

1. **DRT 写/读侧 `fetchargs` 正确寄存器配方（x86_64 SysV ABI）**：
   - `DRT_WriteBulk(handle /*RDI*/, msgNum /*RSI*/, astMsg /*RDX*/)`：注意 `msgNum` 在 `%si`（而非 `%dx`）：
     ```bash
     W='num=%si e0=+0(%dx):x64 e0l=+8(%dx):u32 e1=+16(%dx):x64 e1l=+24(%dx):u32'
     ```
   - `DRT_ReadNoCheckLen(handle /*RDI*/, pcMsgBuf /*RSI*/, puiMsgLen /*RDX*/)`：入口校验 `cap` 并读取前 40B 头及紧随其后的 `"CSE.TCP"`：
     ```bash
     R='h0=+0(%si):x64 h40=+40(%si):string cap=+0(%dx):u32'
     ```
2. **动态 uprobe 使能与清理卫生**：
   - 向 `/sys/kernel/tracing/uprobe_events` 写入新探针后**默认 `enable=0`**，必须显式执行 `echo 1 > events/uprobes/<name>/enable` 才会有事件输出，避免将未使能误判为“0 命中”；
   - 清空 `uprobe_events`（`echo "" > uprobe_events`）前必须先逐个 `echo 0 > events/uprobes/<name>/enable`，否则内核返回 `Device or resource busy`。
3. **同机多份 `libdopra.so` inode 处理**：
   - 若宿主机存在多套路径或版本的 `libdopra.so`，必须先通过 `/proc/$PID/maps` 定位目标进程映射的精确 `.so` 路径并用 `readelf -W -s` 各自计算文件偏移，不可混用偏移。
4. **入站 TCP 系统调用 Tracepoint 多线程过滤**：
   - `ftrace` 的 `common_pid` 匹配的是内核线程 **TID** 而非进程 TGID；对多线程业务进程按 PID 过滤 `sys_exit_recvfrom` / `sys_exit_sendto` 等事件时，需遍历 `/proc/$PID/task` 拼接所有 TID：
     ```bash
     FILT=$(for t in $(ls /proc/$PID/task); do printf "common_pid==%s || " $t; done | sed 's/ || $//')
     echo "$FILT" > /sys/kernel/tracing/events/syscalls/sys_exit_recvfrom/filter
     echo 1 > /sys/kernel/tracing/events/syscalls/sys_exit_recvfrom/enable
     ```


## 私有引用与离线采集

`storage.private_ref_fetch_enabled` 默认为 false，独立于工作树写入开关 `shared_write_enabled`。仅在共享缓存位于同一宿主机、各写入方均已采用 ADR-26 进程内锁和文件锁、Git 凭据具备读取权限时开启。联网预览只查询远端。采集不切换工作树，只拉取对象并写 `refs/contract/heads/*` 或 `refs/contract/tags/*`。

离线采集只读与 origin 匹配的完整克隆。部分克隆可能按需联网，须由平台先补齐。缺目标引用时不自动回退。私有引用与平台跟踪引用冲突时请先在线核对或由平台同步，禁止按时间挑选。提交推进后需重新预览。固定 Tag 的问题仅供诊断。

## 契约池升级预检与恢复

适用于从已完成 [ADR-41](../05-adr/41-arch-tree-repo-scoping-and-product-version-branch-contract-adr.md) 按树对齐的实例升级。先在隔离副本演练。三种命令模式均不启动 HTTP 服务。正常启动不会自动执行正式切换。新安装也要先完成数据库建表并停服，再执行下述流程。使用与主控相同的配置、存储和运行账号，确保能写产品目录、创建符号链接和创建 PostgreSQL 模式与视图。

1. 暂停定时同步、流水线、Webhook 消费及人工写入。排空运行中的同步、检查、录制、重放与 CI 任务。记录待审清单及可复测的代表性报文。停掉所有主控实例，禁止旧版本并行启动。备份数据库、当前版本程序与产品聚合目录，保存同一时点的版本标识并验证副本可恢复。
2. 运行 `./code-contract-server -config config.yaml -pool-upgrade check`。此路径直接连接并读取旧表，跳过常规启动迁移。核对活跃描述集哈希、服务与方法数、导入裁决、分支、树上缺失和已解绑仓、无归属记录、重复键、运行任务和待清理内容。记录只在受控环境保存。处理重复键及不明确的归属。先在原程序按树对齐并确认变更。
3. 运行 `./code-contract-server -config config.yaml -pool-upgrade rehearse`。演练按产品选树上已有治理仓最常用的实际分支，同票按分支名排序，其余仓通过覆写保留原分支。无存量时参考已挂树平台分支，无分支时用 `main`。在事务内检查文件来源、生效描述集、依赖和同池约束，结束时回滚结构与数据。演练不启动 HTTP、调度或后台任务。
4. 如遇锁冲突，先排空写入。来源缺失或存在多份候选时核对生效描述集的 Bundle、提交和源码指针，必要时重新采集。禁止以最新修订或待审内容代替生效内容。修复后重新预检及演练。
5. 在停写窗口运行 `./code-contract-server -config config.yaml -pool-upgrade apply`。事务内加锁，复查任务、重复键和引用关系，逐池试加载并比对迁移前后的生效哈希、服务与方法数量及导入归属，清理旧正文与失效审批指针。提交后从数据库恢复 `products/<pid>/versions/<vid>/` 下的生效目录并逐池校验目录与解码器指纹。占用中的池会导致验收失败。
6. 再次执行 `check`，核对预检清单、各仓分支与覆写。以隔离副本验证重复启动、代表性报文及目标 Agent 绑定。确认新目录和接口结果后，按备份清单清理原产品目录下废弃的 `raw`、`clean` 和 `workspace`。升级命令不会删除这些旧目录。保留 `versions` 及其链接目标，不清理共享 Git 缓存。恢复新版主控与写入。共享同一平台仓的产品分别配置签名回调，每个密钥只触发所属产品。验证结束后清理临时备份。

事务提交前失败会回滚结构与数据。若提示数据库已切换但验收失败，继续停写，修复占用、目录权限或存储故障后重跑 `apply`。首次放开写入前如需撤销升级，整体恢复同一时点的数据库、目录和程序并验证。开启共享或多版本写入后只允许在兼容新结构的程序上停写修复和重建，禁止启动会重建旧唯一键的程序。日常发布需要撤销时在 Git 修正分支并重新发布。
