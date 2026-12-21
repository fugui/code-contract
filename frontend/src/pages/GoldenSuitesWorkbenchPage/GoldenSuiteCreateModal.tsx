import React, { useEffect, useState } from 'react';
import { Sparkles } from 'lucide-react';
import { Modal } from '@code/common';
import { listRpcRecords, getReplayClosure } from '../../api/recording';
import type { ArchProcess, GoldenSuite, Process, RpcRecordSummary, ReplayClosurePreviewDTO } from '../../types';
import { curateGoldenSuite } from '../../api/golden_suite';
import { formatRecordPrimarySeq } from '../../utils/displayId';
import { useToast } from '../../utils/toast';

interface GoldenSuiteCreateModalProps {
  open: boolean;
  onClose: () => void;
  archProcesses: ArchProcess[];
  processes?: Process[];
  onCreated: (suite: GoldenSuite) => void;
}

export const GoldenSuiteCreateModal: React.FC<GoldenSuiteCreateModalProps> = ({
  open,
  onClose,
  archProcesses,
  processes = [],
  onCreated,
}) => {
  const toast = useToast();
  const [code, setCode] = useState('');
  const [name, setName] = useState('');
  const [selectedArchId, setArchProcessId] = useState<number | undefined>(
    archProcesses.length === 1 ? Number(archProcesses[0].id) : undefined
  );
  const [version, setVersion] = useState('v1.0.0');
  const [extraIgnorePaths, setExtraIgnorePaths] = useState('rsp.timestamp');
  const [description, setDescription] = useState('');
  const [submitting, setSubmitting] = useState(false);

  const [samples, setSamples] = useState<RpcRecordSummary[]>([]);
  const [sampleId, setSampleId] = useState('');
  const [closure, setClosure] = useState<ReplayClosurePreviewDTO>();
  const sampleArch = (r: RpcRecordSummary) => Number(r.arch_process_id || processes.find(p => String(p.id) === String(r.process_id))?.arch_process_id);
  const matchingArch = archProcesses.filter(a => samples.some(r => sampleArch(r) === Number(a.id)));
  const archProcessId = selectedArchId || (matchingArch.length === 1 ? Number(matchingArch[0].id) : undefined);
  const candidates = samples.filter(r => sampleArch(r) === archProcessId);
  const chosen = candidates.find(r => String(r.id) === sampleId) ?? (candidates.length === 1 ? candidates[0] : undefined);
  const recordId = chosen?.id;
  useEffect(() => {
    if (!open) return;
    let live = true;
    setSampleId('');
    setSamples([]);
    setCode(`GS_${Date.now()}`);
    setName('');
    setArchProcessId(archProcesses.length === 1 ? Number(archProcesses[0].id) : undefined);
    listRpcRecords({ direction: 'INGRESS', is_replayable: true, page_size: 100 })
      .then(res => { if (live) setSamples(res.items); })
      .catch(() => { if (live) toast.error('读取录制样本失败'); });
    return () => { live = false; };
  }, [open, archProcesses, toast]);
  useEffect(() => {
    let live = true;
    setClosure(undefined);
    if (recordId) getReplayClosure(recordId).then(preview => {
      if (live) setClosure(preview);
    }).catch(() => { if (live) toast.error('读取前置依赖失败，请从调用链重新选择'); });
    return () => { live = false; };
  }, [recordId, toast]);

  if (!open) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!chosen || !closure || String(closure.ingress_record.id) !== String(recordId)) {
      toast.error('请选择可重放的录制样本');
      return;
    }
    if (!code.trim()) {
      toast.error('请输入全局唯一套件编码');
      return;
    }
    if (!name.trim()) {
      toast.error('请输入套件名称');
      return;
    }
    if (!archProcessId) {
      toast.error('请选择绑定的标准架构进程');
      return;
    }

    setSubmitting(true);
    try {
      const paths = extraIgnorePaths
        .split(',')
        .map((p) => p.trim())
        .filter(Boolean);

      const res = await curateGoldenSuite({
        new_suite: {
          code: code.trim(),
          name: name.trim(),
          arch_process_id: archProcessId,
          version: version.trim() || 'v1.0.0',
          extra_ignore_paths: paths,
          description: description.trim(),
        },
        item_status: 'DRAFT',
        session_id: Number(chosen.session_id),
        record_ids: Array.from(new Set([...(closure.recommended_record_ids ?? []).map(Number), Number(chosen.id)])),
        event_injection_plans: closure.event_injection_plans ?? [],
      });

      toast.success(`已创建套件「${res.suite.name}」并保存个人草稿`);
      onCreated(res.suite);
      onClose();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '创建黄金套件失败');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      width={540}
      destroyOnClose
      testId="golden-suite-create-modal"
      bodyStyle={{ padding: '20px' }}
      title={
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
          <Sparkles size={18} color="var(--color-warning, #d97706)" />
          <span>新建黄金契约测试套件</span>
        </div>
      }
    >
      <form onSubmit={handleSubmit}>
          <p>首条用例保存为个人草稿，可在草稿箱试跑。转正后才参与团队回归及 CI。</p>
          <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
            <div>
              <label style={{ display: 'block', fontSize: '12px', fontWeight: 500, marginBottom: '4px' }}>
                套件编码 (全局唯一) <span style={{ color: 'var(--color-danger, #ef4444)' }}>*</span>
              </label>
              <input
                type="text"
                value={code}
                onChange={(e) => setCode(e.target.value)}
                placeholder="如 GS_ORDER_CORE"
                style={{
                  width: '100%',
                  padding: '7px 10px',
                  fontSize: '13px',
                  borderRadius: '4px',
                  border: '1px solid var(--color-border, #cbd5e1)',
                }}
                data-testid="input-modal-suite-code"
              />
            </div>

            <div>
              <label style={{ display: 'block', fontSize: '12px', fontWeight: 500, marginBottom: '4px' }}>
                套件名称 <span style={{ color: 'var(--color-danger, #ef4444)' }}>*</span>
              </label>
              <input
                type="text"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="如 订单核心业务回归基线套件"
                style={{
                  width: '100%',
                  padding: '7px 10px',
                  fontSize: '13px',
                  borderRadius: '4px',
                  border: '1px solid var(--color-border, #cbd5e1)',
                }}
                data-testid="input-modal-suite-name"
              />
            </div>

            <div style={{ display: 'flex', gap: '12px' }}>
              <div style={{ flex: 1 }}>
                <label style={{ display: 'block', fontSize: '12px', fontWeight: 500, marginBottom: '4px' }}>
                  绑定的标准架构进程 <span style={{ color: 'var(--color-danger, #ef4444)' }}>*</span>
                </label>
                <select
                  value={archProcessId ?? ''}
                  onChange={(e) => { setArchProcessId(Number(e.target.value)); setSampleId(''); }}
                  style={{
                    width: '100%',
                    padding: '7px 10px',
                    fontSize: '13px',
                    borderRadius: '4px',
                    border: '1px solid var(--color-border, #cbd5e1)',
                  }}
                  data-testid="select-modal-arch-proc"
                >
                  <option value="">请选择架构进程</option>
                  {archProcesses.map((ap) => (
                    <option key={ap.id} value={ap.id}>
                      [{ap.code}] {ap.name}
                    </option>
                  ))}
                </select>
              </div>

              <div>
                <label className="code-field-label">近期可重放样本</label>
                <select className="code-select" value={String(recordId ?? '')} onChange={e => setSampleId(e.target.value)}>
                  <option value="">{archProcessId && !candidates.length ? '暂无样本，请先录制或从调用链固化' : '请选择录制样本'}</option>
                  {candidates.map(r => (
                    <option key={r.id} value={r.id}>
                      {`${formatRecordPrimarySeq(r.seq_no, r.id)} · ${r.service_name}.${r.operation} · 批次 ID:${r.session_id} (ID:${r.id})`}
                    </option>
                  ))}
                </select>
                {closure && <p>包含 {closure.prerequisite_chain?.length ?? 0} 条前置调用。{closure.event_injection_plans?.map(p => p.topic).join('、')}</p>}
              </div>
              <div style={{ width: '120px' }}>
                <label style={{ display: 'block', fontSize: '12px', fontWeight: 500, marginBottom: '4px' }}>
                  版本号
                </label>
                <input
                  type="text"
                  value={version}
                  onChange={(e) => setVersion(e.target.value)}
                  style={{
                    width: '100%',
                    padding: '7px 10px',
                    fontSize: '13px',
                    borderRadius: '4px',
                    border: '1px solid var(--color-border, #cbd5e1)',
                  }}
                />
              </div>
            </div>

            <div>
              <label style={{ display: 'block', fontSize: '12px', fontWeight: 500, marginBottom: '4px' }}>
                套件级默认忽略字段路径 (逗号分隔)
              </label>
              <input
                type="text"
                value={extraIgnorePaths}
                onChange={(e) => setExtraIgnorePaths(e.target.value)}
                placeholder="如 rsp.timestamp, rsp.trace_id"
                style={{
                  width: '100%',
                  padding: '7px 10px',
                  fontSize: '13px',
                  borderRadius: '4px',
                  border: '1px solid var(--color-border, #cbd5e1)',
                }}
              />
            </div>

            <div>
              <label style={{ display: 'block', fontSize: '12px', fontWeight: 500, marginBottom: '4px' }}>
                套件描述说明
              </label>
              <textarea
                rows={2}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder="说明该套件所覆盖的用例范围与回归目标..."
                style={{
                  width: '100%',
                  padding: '7px 10px',
                  fontSize: '13px',
                  borderRadius: '4px',
                  border: '1px solid var(--color-border, #cbd5e1)',
                }}
              />
            </div>
          </div>

          <div
            style={{
              marginTop: '20px',
              display: 'flex',
              justifyContent: 'flex-end',
              gap: '10px',
            }}
          >
            <button
              type="button"
              onClick={onClose}
              className="code-btn code-btn-secondary"
              style={{ padding: '6px 14px', fontSize: '13px' }}
            >
              取消
            </button>
            <button
              type="submit"
              disabled={submitting || !closure || !chosen}
              className="code-btn code-btn--primary"
              data-testid="btn-submit-create-suite"
            >
              {submitting ? '正在创建...' : '创建并保存草稿'}
            </button>
          </div>
        </form>
    </Modal>
  );
};
