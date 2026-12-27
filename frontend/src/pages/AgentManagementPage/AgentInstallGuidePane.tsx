import React, { useState } from 'react';
import './AgentInstallGuidePane.css';

export interface AgentInstallGuidePaneProps {
  onOpenRegisterModal: () => void;
  isAdmin?: boolean;
}

export const AgentInstallGuidePane: React.FC<AgentInstallGuidePaneProps> = ({
  onOpenRegisterModal,
}) => {
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  // 解析当前服务器 IP / Host 用于动态建议
  const host = typeof window !== 'undefined' ? window.location.hostname : '192.168.56.18';
  const origin = typeof window !== 'undefined' ? window.location.origin : 'http://192.168.56.18:8000';
  const downloadUrl = `${origin}/contract/api/agent/download`;

  const curlCommand = `curl -fsSL "${downloadUrl}" -o code-contract-agent && chmod +x code-contract-agent`;
  const doctorCommand = `sudo ./code-contract-agent --doctor`;
  const startCommand = `sudo ./code-contract-agent --listen 0.0.0.0:9091 --allow-ips "${host},127.0.0.1"`;
  const setcapCommand = `sudo setcap 'cap_net_admin,cap_sys_ptrace,cap_perfmon,cap_bpf,cap_dac_read_search=ep' ./code-contract-agent`;
  const nonSudoStartCommand = `./code-contract-agent --listen 0.0.0.0:9091 --allow-ips "${host},127.0.0.1"`;

  const handleCopy = (text: string, key: string) => {
    if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(text);
      setCopiedKey(key);
      setTimeout(() => {
        setCopiedKey((curr) => (curr === key ? null : curr));
      }, 2000);
    }
  };

  return (
    <div className="code-agent-install-guide" data-testid="agent-install-guide-pane">
      {/* 顶部指引总览 */}
      <div className="code-guide-header">
        <div className="code-guide-header__badge">
          <span className="code-badge code-badge--info">自服务部署指南</span>
          <span className="code-badge code-badge--secondary">单二进制 · 零依赖待命</span>
        </div>
        <h3 className="code-guide-header__title">code-contract-agent 部署与快速接入</h3>
        <p className="code-guide-header__desc">
          <code>code-contract-agent</code> 是部署在业务宿主机或测试虚机上的无状态常驻探针。基于 Linux 内核 eBPF 技术，实现内核级进程 RPC 报文捕获、精准套接字追踪与排他录制重放。
          只需完成以下 4 个步骤，即可将您的私有开发机或测试环境纳管至平台。
        </p>
      </div>

      {/* 部署前提与运行须知 */}
      <div className="code-guide-notice-box" data-testid="guide-runtime-notice">
        <div className="code-guide-notice-box__header">
          <span className="code-badge code-badge--warning">部署前提与运行须知</span>
          <span className="code-guide-notice-box__title">接入前请确认以下内核与进程运行边界</span>
        </div>
        <ul className="code-guide-notice-box__list">
          <li>
            <strong>宿主机需启用 Cgroup v2 且具备完整运行权限：</strong>Agent 启动默认开启全量权限强校验（<code>--require-caps=true</code>），依次核验基础 eBPF 特权、<code>tracefs</code> 真实读权限、<code>/proc</code> 与 <code>cgroup2</code> 挂载；任一不满足时 <code>--doctor</code>（第 <code>[4/6]</code>/<code>[5/6]</code> 项）报错且启动直接退出，绝不静默失效。
          </li>
          <li>
            <strong>首次重连与重启 0ms 接管边界：</strong>Agent 纳管前已建立的存量 TCP 长连接会提示 <code>NEED_RECONNECT</code>，需重启一次业务进程以切入 eBPF 代理通道；此后再次重启进程，内核将在启动瞬间 0ms 自动接管，不再反复提示重连。
          </li>
          <li>
            <strong>进程类型与协议栈范围：</strong>原生编译二进制（如 C++/Go，<code>/proc/&lt;pid&gt;/comm</code> 为自身程序名）重启时享受内核 0ms 自动接管；通用解释器进程（<code>java</code>/<code>python</code>/<code>node</code>/<code>bash</code> 等）为防误劫持同机其他进程，回退至 2 秒周期扫描。当前出站代理拦截面向 <strong>IPv4 (<code>AF_INET</code>)</strong> TCP 连接。
          </li>
          <li>
            <strong>版本同步与 <code>setcap</code> 维护：</strong>平台服务端升级若涉及探针变更，请在目标主机重新拉取最新二进制并重启 Agent；推荐直接使用 <code>sudo</code> 启动。若因策略限制采用 <code>setcap</code> 非 root 启动，必须授齐完整 5 项 Capabilities（含 <code>cap_dac_read_search</code>），且每次替换二进制文件后需重新执行一次 <code>setcap</code> 授权。
          </li>
        </ul>
      </div>

      <div className="code-guide-steps-grid">
        {/* 步骤 1: 获取二进制 */}
        <div className="code-guide-step-card" data-testid="guide-step-download">
          <div className="code-guide-step-card__header">
            <span className="code-step-number">1</span>
            <div className="code-step-title-group">
              <h4 className="code-step-title">获取 Agent 单二进制可执行文件</h4>
              <span className="code-step-subtitle">支持浏览器直接下载或在 Linux 终端一键拉取</span>
            </div>
          </div>

          <div className="code-guide-step-card__body">
            <div className="code-download-actions">
              <a
                href={downloadUrl}
                download="code-contract-agent"
                className="code-btn code-btn--primary"
                data-testid="direct-download-btn"
              >
                📥 浏览器直接下载 (Linux amd64)
              </a>
              <span className="code-text-muted code-text-xs">单二进制约 14MB，无外部运行依赖</span>
            </div>

            <div className="code-cmd-block code-mt-sm">
              <div className="code-cmd-block__header">
                <span className="code-cmd-block__label">在目标机器上通过 curl 快速拉取并赋予执行权限：</span>
                <button
                  type="button"
                  className="code-copy-btn"
                  data-testid="copy-curl-btn"
                  onClick={() => handleCopy(curlCommand, 'curl')}
                >
                  {copiedKey === 'curl' ? '✓ 已复制' : '复制命令'}
                </button>
              </div>
              <pre className="code-cmd-code code-font-mono" data-testid="curl-command-text">
                {curlCommand}
              </pre>
            </div>
          </div>
        </div>

        {/* 步骤 2: 环境就绪体检 */}
        <div className="code-guide-step-card" data-testid="guide-step-doctor">
          <div className="code-guide-step-card__header">
            <span className="code-step-number">2</span>
            <div className="code-step-title-group">
              <h4 className="code-step-title">环境与内核特权就绪诊断 (Doctor)</h4>
              <span className="code-step-subtitle">验证 Linux 内核版本 (&ge; 5.8)、eBPF 特权及 Cgroup v2 挂载完整性</span>
            </div>
          </div>

          <div className="code-guide-step-card__body">
            <p className="code-step-p">
              在首次启动前，建议运行 <code>--doctor</code> 诊断模式。Agent 将自动体检内核支持情况、Capabilities 权限、<code>/sys/fs/bpf</code> 与 Cgroup v2 挂载状态：
            </p>

            <div className="code-cmd-block">
              <div className="code-cmd-block__header">
                <span className="code-cmd-block__label">执行环境特权就绪体检命令：</span>
                <button
                  type="button"
                  className="code-copy-btn"
                  data-testid="copy-doctor-btn"
                  onClick={() => handleCopy(doctorCommand, 'doctor')}
                >
                  {copiedKey === 'doctor' ? '✓ 已复制' : '复制命令'}
                </button>
              </div>
              <pre className="code-cmd-code code-font-mono" data-testid="doctor-command-text">
                {doctorCommand}
              </pre>
            </div>

            <div className="code-guide-doctor-items code-mt-sm">
              <div className="code-doctor-pill">
                <span className="code-status-dot code-status-dot--online" />
                <span>[1/6] Linux 操作系统支持</span>
              </div>
              <div className="code-doctor-pill">
                <span className="code-status-dot code-status-dot--online" />
                <span>[2/6] 内核版本 &ge; 5.8 (BPF RingBuf)</span>
              </div>
              <div className="code-doctor-pill">
                <span className="code-status-dot code-status-dot--online" />
                <span>[3/6] CAP_BPF / sudo 权限完整</span>
              </div>
              <div className="code-doctor-pill">
                <span className="code-status-dot code-status-dot--online" />
                <span>[4/6] /proc、/sys/fs/bpf 与 tracefs 读权限就绪</span>
              </div>
              <div className="code-doctor-pill" data-testid="doctor-pill-cgroupv2">
                <span className="code-status-dot code-status-dot--online" />
                <span>[5/6] Cgroup v2 挂载路径探测 (出站劫持必需)</span>
              </div>
              <div className="code-doctor-pill">
                <span className="code-status-dot code-status-dot--online" />
                <span>[6/6] Pub/Sub 契约事件通道预检</span>
              </div>
            </div>
          </div>
        </div>

        {/* 步骤 3: 启动 Agent 守护进程 */}
        <div className="code-guide-step-card" data-testid="guide-step-start">
          <div className="code-guide-step-card__header">
            <span className="code-step-number">3</span>
            <div className="code-step-title-group">
              <h4 className="code-step-title">启动 Agent 守护进程并配置白名单</h4>
              <span className="code-step-subtitle">配置管控服务器 IP 白名单与监听端点</span>
            </div>
          </div>

          <div className="code-guide-step-card__body">
            <div className="code-cmd-block">
              <div className="code-cmd-block__header">
                <span className="code-cmd-block__label">以特权身份常驻启动 Agent：</span>
                <button
                  type="button"
                  className="code-copy-btn"
                  data-testid="copy-start-btn"
                  onClick={() => handleCopy(startCommand, 'start')}
                >
                  {copiedKey === 'start' ? '✓ 已复制' : '复制命令'}
                </button>
              </div>
              <pre className="code-cmd-code code-font-mono" data-testid="start-command-text">
                {startCommand}
              </pre>
            </div>

            <div className="code-param-table-wrapper code-mt-sm">
              <table className="code-table code-table--compact">
                <thead>
                  <tr>
                    <th>参数标志</th>
                    <th>说明</th>
                    <th>推荐值</th>
                  </tr>
                </thead>
                <tbody>
                  <tr>
                    <td><code>--listen</code></td>
                    <td>Agent 绑定的监听地址与端口</td>
                    <td><code>0.0.0.0:9091</code></td>
                  </tr>
                  <tr>
                    <td><code>--allow-ips</code></td>
                    <td>受信任主控 IP 白名单（逗号分隔）</td>
                    <td>当前管控端 IP: <code>{host}</code></td>
                  </tr>
                  <tr>
                    <td><code>--claim-code</code></td>
                    <td>可选认领码（默认留空不校验，仅信任白名单主控；按需显式配置后开启强校验）</td>
                    <td>选填</td>
                  </tr>
                  <tr>
                    <td><code>--root-path</code></td>
                    <td>可选工作目录前缀过滤（同机多套环境时用于进程与 CSG 隔离）</td>
                    <td>选填（同机多环境推荐）</td>
                  </tr>
                  <tr>
                    <td><code>--require-caps</code></td>
                    <td>启动时强制校验完整 eBPF、<code>tracefs</code> 读权限与 <code>cgroup2</code>，不满足直接报错退出</td>
                    <td>默认 <code>true</code>（勿随意关闭）</td>
                  </tr>
                </tbody>
              </table>
            </div>

            <div className="code-log-preview-box code-mt-sm">
              <span className="code-log-preview-box__title">💡 终端启动日志示例：</span>
              <pre className="code-log-preview-box__content code-font-mono">
{`[Agent] 启动 code-contract-agent 版本: v0.x.x (GitCommit: ..., BuildTime: ...)
[Agent] 监听地址: 0.0.0.0:9091, 白名单: [${host} 127.0.0.1]
[Agent] 认领码校验 (ClaimCode): 未启用 (默认信任白名单 IP: [${host} 127.0.0.1]；如需开启请通过 --claim-code 显式配置)
[Agent] 实例 BootID: e702ba7c-728b-4a55-a226-c116c49ce3ea
[Agent] [✓] 启动权限与内核环境全量检查通过: EUID=0 (Full root privileges); tracefs 可读 (/sys/kernel/tracing/events/syscalls/sys_enter_recvfrom/id) (cgroup2 就绪)`}
              </pre>
            </div>

            {/* 备选方案：配置完整 5-cap Linux Capabilities 免 sudo 运行 */}
            <div className="code-guide-advance-box code-mt-sm" data-testid="guide-advance-setcap">
              <div className="code-guide-advance-box__header">
                <span className="code-badge code-badge--info">💡 备选方案</span>
                <span className="code-guide-advance-box__title">仅在禁止 sudo 时使用：授予完整 5 项 Capabilities（含 cap_dac_read_search）</span>
              </div>
              <p className="code-guide-advance-box__desc">
                推荐直接使用 <code>sudo</code> 启动。仅在策略禁止长期以 <code>sudo</code> (root) 运行时，可执行以下一次性授权（缺 <code>cap_dac_read_search</code> 将因 <code>tracefs</code> 不可读在启动阶段直接退出；跨 netns 拨号需额外追加 <code>cap_sys_admin</code>）：
              </p>

              <div className="code-cmd-block code-mt-xs">
                <div className="code-cmd-block__header">
                  <span className="code-cmd-block__label">1. 一次性授权命令（仅需首次执行一次）：</span>
                  <button
                    type="button"
                    className="code-copy-btn"
                    data-testid="copy-setcap-btn"
                    onClick={() => handleCopy(setcapCommand, 'setcap')}
                  >
                    {copiedKey === 'setcap' ? '✓ 已复制' : '复制命令'}
                  </button>
                </div>
                <pre className="code-cmd-code code-font-mono" data-testid="setcap-command-text">
                  {setcapCommand}
                </pre>
              </div>

              <div className="code-cmd-block code-mt-xs">
                <div className="code-cmd-block__header">
                  <span className="code-cmd-block__label">2. 授权完成后，普通用户直接常驻启动（无需 sudo）：</span>
                  <button
                    type="button"
                    className="code-copy-btn"
                    data-testid="copy-nonsudo-start-btn"
                    onClick={() => handleCopy(nonSudoStartCommand, 'nonsudo')}
                  >
                    {copiedKey === 'nonsudo' ? '✓ 已复制' : '复制命令'}
                  </button>
                </div>
                <pre className="code-cmd-code code-font-mono" data-testid="nonsudo-start-command-text">
                  {nonSudoStartCommand}
                </pre>
              </div>
            </div>
          </div>
        </div>

        {/* 步骤 4: 立即纳管登记 */}
        <div className="code-guide-step-card code-guide-step-card--cta" data-testid="guide-step-register">
          <div className="code-guide-step-card__header">
            <span className="code-step-number">4</span>
            <div className="code-step-title-group">
              <h4 className="code-step-title">完成纳管登记并开始调试</h4>
              <span className="code-step-subtitle">在控制台登记您的私有 Agent，即可独占挂载业务进程并录制调用</span>
            </div>
          </div>

          <div className="code-guide-step-card__body">
            <p className="code-step-p">
              当目标主机上的 Agent 启动成功且内核特权检测通过后，点击下方按钮打开登记弹窗。输入目标主机的 IP 端点即可完成纳管绑定（如启动时额外指定了 <code>--claim-code</code>，请一并填写）。
            </p>

            <div className="code-cta-action-area code-mt-md">
              <button
                type="button"
                className="code-btn code-btn--primary code-btn--lg"
                data-testid="cta-register-agent-btn"
                onClick={onOpenRegisterModal}
              >
                🚀 已在主机启动完成？立即登记 Agent
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
};
