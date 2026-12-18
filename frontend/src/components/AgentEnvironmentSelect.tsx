import React, { useEffect, useState } from 'react';
import * as agentApi from '../api/agent';
import type { AgentEnvironment } from '../types';

export interface AgentEnvironmentSelectProps {
  agentId?: string | number;
  archProcessId?: string | number;
  value: string;
  onChange: (csgAddr: string) => void;
  selectTestId?: string;
  manualInputTestId?: string;
  label?: string;
}

export const AgentEnvironmentSelect: React.FC<AgentEnvironmentSelectProps> = ({
  agentId,
  archProcessId,
  value,
  onChange,
  selectTestId = 'select-agent-environment',
  manualInputTestId = 'input-csg-addr',
  label = '目标运行环境 (CSG 控制面端点)',
}) => {
  const [loaded, setLoaded] = useState<{ key: string; items: AgentEnvironment[] }>();
  const key = `${agentId}-${archProcessId}`;
  const [warning, setWarning] = useState<string>('');
  const [loading, setLoading] = useState<boolean>(false);
  const [manualMode, setManualMode] = useState<boolean>(false);

  useEffect(() => {
    if (!agentId) {
      return;
    }
    let cancelled = false;
    void (async () => {
      setLoading(true);
      try {
        const res = await agentApi.listAgentEnvironments(agentId, archProcessId);
        if (cancelled) return;
        const list = (res.environments ?? []).filter((e) => Boolean(e.csg_endpoint));
        setLoaded({ key, items: list });
        setWarning(res.warning ?? '');
      } catch {
        if (cancelled) return;
        setLoaded(undefined);
        setWarning('');
      } finally {
        if (!cancelled) {
          setLoading(false);
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [agentId, archProcessId, key]);

  const effectiveEnvs = agentId && loaded?.key === key ? loaded.items : [];
  const onlyEndpoint = effectiveEnvs.length === 1 ? effectiveEnvs[0].csg_endpoint : '';
  useEffect(() => {
    if (!manualMode && !value && onlyEndpoint) onChange(onlyEndpoint);
  }, [onlyEndpoint, value, onChange, manualMode]);
  const hasKnownEnv = value !== '' && effectiveEnvs.some((e) => e.csg_endpoint === value);
  const showDropdown = effectiveEnvs.length > 0 && !manualMode && (value === '' || hasKnownEnv);
  const selectedEnv = effectiveEnvs.find((e) => e.csg_endpoint === value);

  return (
    <div>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '4px' }}>
        <label className="code-form-label" style={{ marginBottom: 0 }}>
          {label}
        </label>
        {effectiveEnvs.length > 0 && (
          <button
            type="button"
            className="code-btn-text code-text-xs"
            onClick={() => setManualMode((prev) => !prev)}
            data-testid={`${selectTestId}-toggle-manual`}
          >
            {showDropdown ? '切换手工输入' : '返回环境下拉'}
          </button>
        )}
      </div>

      {showDropdown ? (
        <select
          className="code-select"
          data-testid={selectTestId}
          value={value}
          onChange={(e) => {
            const nextVal = e.target.value;
            if (nextVal === '__MANUAL__') {
              setManualMode(true);
              return;
            }
            onChange(nextVal);
          }}
        >
          <option value="">请选择运行环境</option>
          {effectiveEnvs.map((env) => (
            <option key={env.csg_endpoint} value={env.csg_endpoint}>
              {env.display_label}
            </option>
          ))}
          <option value="__MANUAL__">手工输入 CSG 地址...</option>
        </select>
      ) : (
        <input
          type="text"
          className="code-input"
          data-testid={manualInputTestId}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          placeholder="留空自动探测 (如 198.51.100.10:31806)"
        />
      )}

      {loading && (
        <div className="code-text-xs code-color-muted" style={{ marginTop: '4px' }}>
          正在通过主控代理探测宿主机多租户 CSG 环境...
        </div>
      )}

      {!loading && selectedEnv && (
        <div className="code-text-xs code-color-muted" style={{ marginTop: '4px' }}>
          {selectedEnv.tenant_root ? `租户根目录: ${selectedEnv.tenant_root}` : ''}
          {selectedEnv.tenant_root && selectedEnv.mounted_processes.length > 0 ? ' · ' : ''}
          {selectedEnv.mounted_processes.length > 0
            ? `已挂载: ${selectedEnv.mounted_processes
                .map((mp) => `${mp.arch_process_name}(:${mp.listen_port || '动态'})`)
                .join(', ')}`
            : '该环境尚未挂载此进程，执行时将由 D1 管线实时探测适配'}
        </div>
      )}

      {!loading && !selectedEnv && warning && (
        <div className="code-text-xs code-color-muted" style={{ marginTop: '4px' }}>
          {warning}
        </div>
      )}
    </div>
  );
};
