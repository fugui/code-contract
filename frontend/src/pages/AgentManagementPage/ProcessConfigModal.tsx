import React, { useEffect, useState } from 'react';
import { Modal } from '@code/common';
import { useToast } from '../../utils/toast';
import * as agentApi from '../../api/agent';
import type { Process } from '../../types';

export interface ProcessConfigFormContentProps {
  process: Process;
  onSuccess: () => void;
  onCancel?: () => void;
}

export const ProcessConfigFormContent: React.FC<ProcessConfigFormContentProps> = ({
  process,
  onSuccess,
  onCancel,
}) => {
  const toast = useToast();
  const defaultPort = process.arch_process?.default_listen_port ?? 0;
  const defaultCmd = process.arch_process?.default_cmd_pattern || '';

  const [overridePort, setOverridePort] = useState<string>(() =>
    process.override_listen_port !== undefined && process.override_listen_port !== null
      ? String(process.override_listen_port)
      : ''
  );
  const [overrideCmd, setOverrideCmd] = useState<string>(() => process.override_cmd_pattern || '');
  const [advertiseIp, setAdvertiseIp] = useState<string>(() => process.advertise_ip || '');
  const [extraDownstreams, setExtraDownstreams] = useState<string>(() =>
    (process.extra_downstreams || []).join(', ')
  );
  const [description, setDescription] = useState<string>(() => process.description || '');
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    setOverridePort(
      process.override_listen_port !== undefined && process.override_listen_port !== null
        ? String(process.override_listen_port)
        : ''
    );
    setOverrideCmd(process.override_cmd_pattern || '');
    setAdvertiseIp(process.advertise_ip || '');
    setExtraDownstreams((process.extra_downstreams || []).join(', '));
    setDescription(process.description || '');
  }, [process]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmedPort = overridePort.trim();
    let parsedOverridePort: number | null = null;
    if (trimmedPort !== '') {
      const n = Number(trimmedPort);
      if (!Number.isInteger(n) || n < 0 || n > 65535) {
        toast.error('覆盖监听端口必须为 0~65535 之间的整数（0 表示纯客户端）');
        return;
      }
      parsedOverridePort = n;
    }

    const downstreams = extraDownstreams
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);

    setSubmitting(true);
    try {
      await agentApi.updateProcess(process.id, {
        name: process.arch_process?.name || process.name,
        csg_endpoint: process.csg_endpoint,
        listen_port: parsedOverridePort !== null ? parsedOverridePort : defaultPort,
        override_listen_port: parsedOverridePort,
        override_cmd_pattern: overrideCmd.trim(),
        advertise_ip: advertiseIp.trim(),
        listen_ip: process.listen_ip,
        extra_downstreams: downstreams,
        description: description.trim(),
      });
      toast.success('进程实例配置已更新');
      onSuccess();
      onCancel?.();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '更新进程配置失败');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <form
      className="code-form"
      data-testid="process-config-form"
      onSubmit={(e) => void handleSubmit(e)}
    >
      <div className="agent-config-context" data-testid="process-config-context">
        <div className="agent-config-context__row">
          <span className="agent-config-context__label">进程名称</span>
          <strong className="agent-config-context__val">
            {process.arch_process?.name || process.name}
          </strong>
        </div>
        {process.arch_process?.code && (
          <div className="agent-config-context__row">
            <span className="agent-config-context__label">标准编码</span>
            <code className="code-font-mono">{process.arch_process.code}</code>
          </div>
        )}
        {process.csg_endpoint && (
          <div className="agent-config-context__row">
            <span className="agent-config-context__label">所属 CSG 环境</span>
            <code className="code-font-mono">{process.csg_endpoint}</code>
          </div>
        )}
        <div className="agent-config-context__row">
          <span className="agent-config-context__label">架构默认值</span>
          <span className="code-color-muted code-text-xs code-font-mono">
            端口 {defaultPort === 0 ? '0 (纯客户端)' : defaultPort} · 命令 {defaultCmd || '未设置'}
          </span>
        </div>
      </div>

      <div className="code-form-item">
        <label className="code-form-label" htmlFor="cfg-override-port">
          覆盖监听端口（留空继承默认 {defaultPort === 0 ? '0' : `:${defaultPort}`}）
        </label>
        <input
          id="cfg-override-port"
          type="number"
          className="code-input"
          min={0}
          max={65535}
          value={overridePort}
          onChange={(e) => setOverridePort(e.target.value)}
          placeholder={defaultPort === 0 ? '0 (纯客户端)' : `默认 ${defaultPort}`}
          data-testid="cfg-input-override-port"
        />
      </div>

      <div className="code-form-item">
        <label className="code-form-label" htmlFor="cfg-override-cmd">
          覆盖命令行匹配特征（留空清空覆盖并继承默认）
        </label>
        <input
          id="cfg-override-cmd"
          type="text"
          className="code-input code-font-mono"
          value={overrideCmd}
          onChange={(e) => setOverrideCmd(e.target.value)}
          placeholder={defaultCmd || '如 ./bin/order_server'}
          data-testid="cfg-input-override-cmd"
        />
      </div>

      <div className="code-form-item">
        <label className="code-form-label" htmlFor="cfg-advertise-ip">
          对外广播 IP（Advertise IP）
        </label>
        <input
          id="cfg-advertise-ip"
          type="text"
          className="code-input code-font-mono"
          value={advertiseIp}
          onChange={(e) => setAdvertiseIp(e.target.value)}
          placeholder="如 192.168.56.18"
          data-testid="cfg-input-advertise-ip"
        />
      </div>

      <div className="code-form-item">
        <label className="code-form-label" htmlFor="cfg-extra-downstreams">
          附加下游依赖端点（多个用英文逗号分隔）
        </label>
        <input
          id="cfg-extra-downstreams"
          type="text"
          className="code-input code-font-mono"
          value={extraDownstreams}
          onChange={(e) => setExtraDownstreams(e.target.value)}
          placeholder="如 127.0.0.1:9092, 10.0.0.1:8080"
          data-testid="cfg-input-extra-downstreams"
        />
      </div>

      <div className="code-form-item">
        <label className="code-form-label" htmlFor="cfg-description">
          实例备注
        </label>
        <textarea
          id="cfg-description"
          className="code-textarea"
          rows={2}
          value={description}
          onChange={(e) => setDescription(e.target.value)}
          placeholder="说明该环境实例的特殊配置..."
          data-testid="cfg-input-description"
        />
      </div>

      <div className="agent-config-footer">
        {onCancel && (
          <button
            type="button"
            className="code-btn code-btn--secondary"
            onClick={onCancel}
            disabled={submitting}
          >
            取消
          </button>
        )}
        <button
          type="submit"
          className="code-btn code-btn--primary"
          disabled={submitting}
          data-testid="cfg-submit-btn"
        >
          {submitting ? '保存中...' : '保存配置'}
        </button>
      </div>
    </form>
  );
};

export interface ProcessConfigModalProps {
  open: boolean;
  process: Process | null;
  onClose: () => void;
  onSuccess: () => void;
}

export const ProcessConfigModal: React.FC<ProcessConfigModalProps> = ({
  open,
  process,
  onClose,
  onSuccess,
}) => {
  return (
    <Modal
      open={open && Boolean(process)}
      onClose={onClose}
      title={process ? `配置进程实例 - ${process.arch_process?.name || process.name}` : '配置进程实例'}
      width="md"
      footer={null}
    >
      {process && (
        <ProcessConfigFormContent
          process={process}
          onSuccess={onSuccess}
          onCancel={onClose}
        />
      )}
    </Modal>
  );
};
