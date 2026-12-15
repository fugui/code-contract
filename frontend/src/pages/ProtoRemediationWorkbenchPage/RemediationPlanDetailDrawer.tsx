import React, { useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Clock,
  Download,
  ExternalLink,
  FileText,
  Lock,
  ShieldAlert,
  X,
} from 'lucide-react';
import { Drawer, EmptyState, Modal } from '@code/common';
import {
  confirmRemediationPlan,
  downloadRemediationPlanMarkdown,
  submitRemediationDecisions,
} from '../../api/remediation';
import { useToast } from '../../utils/toast';
import { ProtoCommitDiffView } from '../ProtoSchemaWorkbenchPage/ProtoCommitDiffView';
import {
  REMEDIATION_RISK_LEVEL_LABELS,
  REMEDIATION_RULE_NAMES,
  type RemediationChangeItem,
  type RemediationDecisionInput,
  type RemediationPlanDetail,
} from '../../types/remediation';

export interface RemediationPlanDetailDrawerProps {
  open: boolean;
  plan: RemediationPlanDetail | null;
  loading: boolean;
  onClose: () => void;
  onUpdated: () => void;
}

function countDiffChanges(unifiedDiff?: string): { added: number; deleted: number } {
  if (!unifiedDiff) return { added: 0, deleted: 0 };
  let added = 0;
  let deleted = 0;
  for (const line of unifiedDiff.replace(/\r\n/g, '\n').split('\n')) {
    if (line.startsWith('+++') || line.startsWith('---')) continue;
    if (line.startsWith('+')) added++;
    else if (line.startsWith('-')) deleted++;
  }
  return { added, deleted };
}

function statusBadgeClass(status: string): string {
  switch (status) {
    case 'VERIFIED':
      return 'code-badge code-badge--success';
    case 'APPROVED':
    case 'PARTIALLY_APPROVED':
      return 'code-badge code-badge--primary';
    case 'IN_REVIEW':
    case 'DRAFT':
      return 'code-badge code-badge--warning';
    default:
      return 'code-badge code-badge--secondary';
  }
}

export const RemediationPlanDetailDrawer: React.FC<RemediationPlanDetailDrawerProps> = ({
  open,
  plan,
  loading,
  onClose,
  onUpdated,
}) => {
  const toast = useToast();
  const [activeTab, setActiveTab] = useState<'items' | 'manual' | 'executions'>(() =>
    plan && (plan.items?.length ?? 0) === 0 && (plan.manual_findings?.length ?? 0) > 0
      ? 'manual'
      : 'items'
  );
  useEffect(() => {
    if (plan && (plan.items?.length ?? 0) === 0 && (plan.manual_findings?.length ?? 0) > 0) {
      setActiveTab('manual');
    } else {
      setActiveTab('items');
    }
  }, [plan]);
  const [collapsedRules, setCollapsedRules] = useState<Record<string, boolean>>({});
  const [submitting, setSubmitting] = useState(false);

  // 拒绝建议与豁免沉淀对话框
  const [rejectTarget, setRejectTarget] = useState<RemediationChangeItem | null>(null);
  const [rejectReason, setRejectReason] = useState('');
  const [addRepoExempt, setAddRepoExempt] = useState(false);
  const [exemptScope, setExemptScope] = useState<'FILE' | 'RULE'>('FILE');

  // 冻结确认单对话框
  const [confirmModalOpen, setConfirmModalOpen] = useState(false);

  const isEditable = Boolean(
    plan &&
      plan.can_approve &&
      (plan.status === 'DRAFT' || plan.status === 'IN_REVIEW')
  );

  const groupedItems = useMemo(() => {
    if (!plan) return [];
    const map = new Map<string, RemediationChangeItem[]>();
    for (const item of plan.items || []) {
      const existing = map.get(item.rule_id) ?? [];
      existing.push(item);
      map.set(item.rule_id, existing);
    }
    return Array.from(map.entries()).map(([ruleId, items]) => ({
      ruleId,
      ruleName: REMEDIATION_RULE_NAMES[ruleId] ?? ruleId,
      items,
    }));
  }, [plan]);

  const handleDecisions = async (inputs: RemediationDecisionInput[], successMsg: string) => {
    if (!plan) return;
    setSubmitting(true);
    try {
      await submitRemediationDecisions(plan.plan_id, inputs);
      toast.success(successMsg);
      onUpdated();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '提交审批结论失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleConfirmFreeze = async () => {
    if (!plan) return;
    setSubmitting(true);
    try {
      await confirmRemediationPlan(plan.plan_id);
      toast.success(`整改计划 ${plan.plan_id} 已冻结为不可变确认单`);
      setConfirmModalOpen(false);
      onUpdated();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '冻结确认单失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleDownloadJSON = () => {
    if (!plan) return;
    const blob = new Blob([JSON.stringify(plan, null, 2)], { type: 'application/json' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `${plan.plan_id}.json`;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    URL.revokeObjectURL(url);
  };

  const handleDownloadMarkdown = async () => {
    if (!plan) return;
    try {
      await downloadRemediationPlanMarkdown(plan.plan_id);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '导出 Markdown 报告失败');
    }
  };

  const submitRejectModal = async () => {
    if (!rejectTarget) return;
    const reason = rejectReason.trim();
    if (!reason) {
      toast.error('拒绝整改建议时必须填写拒绝原因');
      return;
    }
    await handleDecisions(
      [
        {
          item_id: rejectTarget.item_id,
          decision: 'REJECTED',
          reject_reason: reason,
          add_repo_exempt: addRepoExempt,
          exempt_scope: addRepoExempt ? exemptScope : undefined,
        },
      ],
      addRepoExempt ? '已拒绝该条整改建议并写入仓库豁免配置' : '已拒绝该条整改建议'
    );
    setRejectTarget(null);
    setRejectReason('');
    setAddRepoExempt(false);
  };

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={plan ? `整改方案详情 · ${plan.repo.name} (v${plan.plan_version})` : '整改方案详情'}
      width="min(90vw, clamp(1152px, 68vw, 1600px))"
    >
      {loading && !plan ? (
        <div className="text-secondary" style={{ padding: 24 }}>
          正在加载整改方案明细...
        </div>
      ) : !plan ? (
        <EmptyState title="未选中整改计划" description="请从列表选择具体仓库的整改计划进行审阅。" />
      ) : (
        <div data-testid="remediation-detail-drawer">
          <div className="prem-banner prem-banner--info" style={{ marginBottom: 12 }}>
            <ShieldAlert size={15} />
            <span>
              只读控制面契约边界：本平台仅产出经业务负责人审批冻结的 Diff 建议包，绝不直接向业务 Git 仓库推送修改。
            </span>
          </div>

          {plan.is_base_commit_stale && (
            <div className="prem-banner prem-banner--warn" style={{ marginBottom: 12 }}>
              <AlertTriangle size={15} />
              <span>
                基线漂移提示：生成基线 ({plan.repo.base_commit_sha.slice(0, 8) || '-'}) 与当前同步 HEAD (
                {plan.current_head_commit_sha.slice(0, 8)}) 不一致，建议由管理员刷新生成最新版本方案后再执行。
              </span>
            </div>
          )}

          <div className="prem-drawer-meta">
            <div>
              <div className="prem-meta-label">计划标识与状态</div>
              <div className="prem-meta-value">
                <span className="prem-mono">{plan.plan_id}</span>{' '}
                <span className={statusBadgeClass(plan.status)}>{plan.status}</span>
              </div>
            </div>
            <div>
              <div className="prem-meta-label">归属子系统与分支</div>
              <div className="prem-meta-value">
                {plan.repo.subsystem_code || '-'} ·{' '}
                {plan.repo.responsibility_element_id ? `责任元素 #${plan.repo.responsibility_element_id} · ` : ''}
                {plan.repo.target_branch}
              </div>
            </div>
            <div>
              <div className="prem-meta-label">基线 Commit</div>
              <div className="prem-meta-value prem-mono">
                {plan.repo.base_commit_sha ? plan.repo.base_commit_sha.slice(0, 12) : '-'}
              </div>
            </div>
            <div>
              <div className="prem-meta-label">已批准 / 核销 / 总数</div>
              <div className="prem-meta-value">
                {plan.summary.approved_auto_fix_count} / {plan.verified_count} / {plan.summary.total_items}
              </div>
            </div>
            {plan.checksum_sha256 && (
              <div style={{ gridColumn: '1 / -1' }}>
                <div className="prem-meta-label">冻结确认单摘要 (SHA-256)</div>
                <div className="prem-meta-value prem-mono">{plan.checksum_sha256}</div>
              </div>
            )}
          </div>

          <div className="prem-actions-bar">
            {isEditable && (
              <>
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  disabled={submitting || plan.summary.approved_auto_fix_count === 0}
                  onClick={() => setConfirmModalOpen(true)}
                >
                  <Lock size={14} /> 确认并冻结执行单
                </button>
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  disabled={submitting}
                  onClick={() => {
                    const l1Pending = (plan.items || []).filter(
                      (it) => it.risk_level === 'L1_HYGIENE' && it.decision !== 'APPROVED'
                    );
                    if (l1Pending.length === 0) {
                      toast.info('当前 L1 自动整改条目已全部批准');
                      return;
                    }
                    void handleDecisions(
                      l1Pending.map((it) => ({ item_id: it.item_id, decision: 'APPROVED' })),
                      `已批量批准 ${l1Pending.length} 条 L1 建议`
                    );
                  }}
                >
                  <Check size={14} /> 一键全选批准当前 L1
                </button>
              </>
            )}

            <button type="button" className="btn btn-secondary btn-sm" onClick={() => void handleDownloadMarkdown()}>
              <FileText size={14} /> 导出 Markdown 报告
            </button>

            {(plan.status === 'APPROVED' ||
              plan.status === 'PARTIALLY_APPROVED' ||
              plan.status === 'VERIFIED') && (
              <button type="button" className="btn btn-secondary btn-sm" onClick={handleDownloadJSON}>
                <Download size={14} /> 下载 JSON 确认单
              </button>
            )}
          </div>

          <div className="prem-tabs" role="tablist">
            <button
              type="button"
              className={`code-pill-btn ${activeTab === 'items' ? 'code-pill-btn--active' : ''}`}
              onClick={() => setActiveTab('items')}
            >
              自动整改建议 ({plan.items?.length ?? 0})
            </button>
            <button
              type="button"
              className={`code-pill-btn ${activeTab === 'manual' ? 'code-pill-btn--active' : ''}`}
              onClick={() => setActiveTab('manual')}
            >
              人工待办 ({plan.manual_findings?.length ?? 0})
            </button>
            <button
              type="button"
              className={`code-pill-btn ${activeTab === 'executions' ? 'code-pill-btn--active' : ''}`}
              onClick={() => setActiveTab('executions')}
            >
              执行回执 ({plan.executions?.length ?? 0})
            </button>
          </div>

          {activeTab === 'items' && (
            <div>
              {groupedItems.length === 0 ? (
                <EmptyState title="暂无可自动整改条目" description="当前仓库没有待处理的 Wave 1 自动整改建议。" />
              ) : (
                groupedItems.map((group) => {
                  const isCollapsed = Boolean(collapsedRules[group.ruleId]);
                  const unapprovedInGroup = group.items.filter((it) => it.decision !== 'APPROVED');
                  return (
                    <div key={group.ruleId} className="prem-rule-group">
                      <div className="prem-rule-header">
                        <button
                          type="button"
                          className="prem-rule-toggle"
                          onClick={() =>
                            setCollapsedRules((prev) => ({
                              ...prev,
                              [group.ruleId]: !prev[group.ruleId],
                            }))
                          }
                        >
                          {isCollapsed ? <ChevronRight size={15} /> : <ChevronDown size={15} />}
                          <span className="prem-mono">{group.ruleId}</span>
                          <span>{group.ruleName}</span>
                          <span className="code-badge code-badge--secondary">{group.items.length} 项</span>
                        </button>

                        {isEditable && unapprovedInGroup.length > 0 && (
                          <button
                            type="button"
                            className="btn btn-secondary btn-sm"
                            disabled={submitting}
                            onClick={() =>
                              void handleDecisions(
                                unapprovedInGroup.map((it) => ({
                                  item_id: it.item_id,
                                  decision: 'APPROVED',
                                })),
                                `已按组批准 ${group.ruleId} 下 ${unapprovedInGroup.length} 条建议`
                              )
                            }
                          >
                            <Check size={13} /> 整组全选批准
                          </button>
                        )}
                      </div>

                      {!isCollapsed &&
                        group.items.map((item) => {
                          const counts = countDiffChanges(item.unified_diff);
                          const verifyStatus = plan.item_verify_statuses?.[item.item_id] ?? item.verify_status;
                          return (
                            <div key={item.item_id} className="prem-item-card">
                              <div className="prem-item-top">
                                <div>
                                  <div className="prem-mono" style={{ fontWeight: 600 }}>
                                    {item.file_path}
                                    {item.line_range ? ` (L${item.line_range.start}-${item.line_range.end})` : ''}
                                  </div>
                                  <div className="text-secondary" style={{ fontSize: '0.82rem', marginTop: 3 }}>
                                    {item.reason}
                                  </div>
                                  {item.reject_reason && (
                                    <div className="text-secondary" style={{ fontSize: '0.8rem', marginTop: 4 }}>
                                      拒绝说明：{item.reject_reason}
                                    </div>
                                  )}
                                </div>

                                <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6, alignItems: 'center' }}>
                                  <span className="code-badge code-badge--secondary">{item.decision}</span>
                                  {verifyStatus && verifyStatus !== 'UNVERIFIED' && (
                                    <span className="code-badge code-badge--success">{verifyStatus}</span>
                                  )}
                                  {isEditable && (
                                    <>
                                      <button
                                        type="button"
                                        className="btn btn-primary btn-sm"
                                        disabled={submitting || item.decision === 'APPROVED'}
                                        onClick={() =>
                                          void handleDecisions(
                                            [{ item_id: item.item_id, decision: 'APPROVED' }],
                                            '已批准该条整改建议'
                                          )
                                        }
                                      >
                                        <Check size={12} /> 批准
                                      </button>
                                      <button
                                        type="button"
                                        className="btn btn-danger btn-sm"
                                        disabled={submitting}
                                        onClick={() => {
                                          setRejectTarget(item);
                                          setRejectReason(item.reject_reason || '');
                                          setAddRepoExempt(false);
                                          setExemptScope('FILE');
                                        }}
                                      >
                                        <X size={12} /> 拒绝
                                      </button>
                                      <button
                                        type="button"
                                        className="btn btn-secondary btn-sm"
                                        disabled={submitting || item.decision === 'DEFERRED'}
                                        onClick={() =>
                                          void handleDecisions(
                                            [{ item_id: item.item_id, decision: 'DEFERRED' }],
                                            '已暂缓该条整改建议'
                                          )
                                        }
                                      >
                                        <Clock size={12} /> 暂缓
                                      </button>
                                    </>
                                  )}
                                </div>
                              </div>

                              {item.patch_format === 'UNIFIED_DIFF' && item.unified_diff ? (
                                <ProtoCommitDiffView
                                  filePath={item.file_path}
                                  fromVersionLabel="修正前"
                                  toVersionLabel="修正后"
                                  unifiedDiff={item.unified_diff}
                                  addedLines={counts.added}
                                  deletedLines={counts.deleted}
                                />
                              ) : item.rule_op ? (
                                <div className="prem-banner">
                                  <CheckCircle2 size={14} />
                                  <span>
                                    结构化确定性操作：<code className="prem-mono">{item.rule_op.op}</code>
                                  </span>
                                </div>
                              ) : null}
                            </div>
                          );
                        })}
                    </div>
                  );
                })
              )}
            </div>
          )}

          {activeTab === 'manual' && (
            <div>
              {!plan.manual_findings || plan.manual_findings.length === 0 ? (
                <EmptyState title="暂无人工待办项" description="当前仓库没有需要 L2/L3 人工协调改写的条目。" />
              ) : (
                <div className="prem-table-wrap">
                  <table className="prem-table">
                    <thead>
                      <tr>
                        <th>规则</th>
                        <th>等级</th>
                        <th>文件</th>
                        <th>人工处置建议</th>
                      </tr>
                    </thead>
                    <tbody>
                      {plan.manual_findings.map((mf) => (
                        <tr key={mf.finding_id}>
                          <td>
                            <div className="prem-mono">{mf.rule_id}</div>
                            {REMEDIATION_RULE_NAMES[mf.rule_id] && (
                              <div className="text-secondary" style={{ fontSize: 12, marginTop: 2 }}>
                                {REMEDIATION_RULE_NAMES[mf.rule_id]}
                              </div>
                            )}
                            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4, marginTop: 4 }}>
                              <span
                                className={`code-badge ${
                                  mf.source === 'PROTO_SPEC' ? 'code-badge--primary' : 'code-badge--secondary'
                                }`}
                              >
                                {mf.source === 'PROTO_SPEC' ? '内部规范' : '流水线/卫生'}
                              </span>
                              {mf.verify_status === 'VERIFIED' && (
                                <span className="code-badge code-badge--success">已核销</span>
                              )}
                            </div>
                          </td>
                          <td>
                            <span className="code-badge code-badge--warning">
                              {REMEDIATION_RISK_LEVEL_LABELS[mf.risk_level] ?? mf.risk_level}
                            </span>
                          </td>
                          <td>
                            <div className="prem-mono">
                              {mf.file_path}
                              {mf.line && mf.line > 0 ? `:${mf.line}` : ''}
                            </div>
                            {mf.symbol_path && (
                              <div className="prem-mono" style={{ fontSize: 12, opacity: 0.85, marginTop: 2 }}>
                                {mf.symbol_path}
                              </div>
                            )}
                            {mf.occurrence_count && mf.occurrence_count > 1 && (
                              <div style={{ marginTop: 4 }}>
                                <span className="code-badge code-badge--secondary">
                                  共 {mf.occurrence_count} 处
                                </span>
                              </div>
                            )}
                          </td>
                          <td>
                            <div>{mf.message}</div>
                            {mf.suggestion && (
                              <div style={{ fontSize: 12, marginTop: 4 }}>
                                <strong>修改建议：</strong>
                                {mf.suggestion}
                              </div>
                            )}
                            {mf.impact_note && (
                              <div style={{ fontSize: 12, opacity: 0.8, marginTop: 2 }}>
                                <strong>影响提示：</strong>
                                {mf.impact_note}
                              </div>
                            )}
                            {mf.samples && mf.samples.length > 1 && (
                              <ul style={{ margin: '6px 0 0 16px', padding: 0, fontSize: 12 }}>
                                {mf.samples.map((smp, idx) => (
                                  <li key={`${mf.finding_id}-smp-${idx}`}>
                                    <code className="prem-mono">L{smp.line ?? 1}</code>{' '}
                                    {smp.symbol_path ? <code className="prem-mono">{smp.symbol_path}</code> : null}
                                    {smp.suggestion ? ` — ${smp.suggestion}` : smp.message ? ` — ${smp.message}` : ''}
                                  </li>
                                ))}
                              </ul>
                            )}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          )}

          {activeTab === 'executions' && (
            <div>
              {!plan.executions || plan.executions.length === 0 ? (
                <EmptyState title="暂无执行回执" description="业务仓自动化修复团队回传 ExecutionReport 后将在此展示记录与 MR 链接。" />
              ) : (
                <div className="prem-table-wrap">
                  <table className="prem-table">
                    <thead>
                      <tr>
                        <th>执行 ID</th>
                        <th>执行器</th>
                        <th>状态</th>
                        <th>统计 (应用/达标/漂移/失败)</th>
                        <th>MR 链接</th>
                        <th>完成时间</th>
                      </tr>
                    </thead>
                    <tbody>
                      {plan.executions.map((ex) => (
                        <tr key={ex.id}>
                          <td className="prem-mono">{ex.execution_id}</td>
                          <td>
                            {ex.executor_name} ({ex.executor_version})
                          </td>
                          <td>
                            <span className="code-badge code-badge--secondary">{ex.status}</span>
                          </td>
                          <td>
                            {ex.applied_count} / {ex.already_compliant_count} / {ex.skipped_drift_count} /{' '}
                            {ex.failed_count}
                          </td>
                          <td>
                            {ex.mr_url ? (
                              <a href={ex.mr_url} target="_blank" rel="noreferrer" className="btn btn-secondary btn-sm">
                                <ExternalLink size={12} /> 查看 MR
                              </a>
                            ) : (
                              '-'
                            )}
                          </td>
                          <td>{ex.finished_at ? new Date(ex.finished_at).toLocaleString() : '-'}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          )}
        </div>
      )}

      {/* 拒绝理由与豁免沉淀 Modal */}
      <Modal
        open={Boolean(rejectTarget)}
        onClose={() => setRejectTarget(null)}
        title={`拒绝整改建议 · ${rejectTarget?.rule_id ?? ''}`}
        footer={
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
            <button type="button" className="btn btn-secondary" onClick={() => setRejectTarget(null)}>
              取消
            </button>
            <button
              type="button"
              className="btn btn-danger"
              disabled={submitting}
              onClick={() => void submitRejectModal()}
            >
              确认拒绝
            </button>
          </div>
        }
      >
        <div className="prem-form-field">
          <label htmlFor="prem-reject-reason">拒绝理由（必填）</label>
          <textarea
            id="prem-reject-reason"
            className="prem-textarea"
            value={rejectReason}
            onChange={(e) => setRejectReason(e.target.value)}
            placeholder="请说明为何不接受当前整改建议..."
          />
        </div>
        <label style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: 10 }}>
          <input
            type="checkbox"
            checked={addRepoExempt}
            onChange={(e) => setAddRepoExempt(e.target.checked)}
          />
          <span>同时写入本仓库永久规则豁免配置（后续扫描不再重复推荐）</span>
        </label>
        {addRepoExempt && (
          <div className="prem-form-field">
            <label htmlFor="prem-exempt-scope">豁免粒度</label>
            <select
              id="prem-exempt-scope"
              className="prem-select"
              value={exemptScope}
              onChange={(e) => setExemptScope(e.target.value === 'RULE' ? 'RULE' : 'FILE')}
            >
              <option value="FILE">仅豁免当前文件 ({rejectTarget?.file_path})</option>
              <option value="RULE">全仓禁用该规则 ({rejectTarget?.rule_id})</option>
            </select>
          </div>
        )}
      </Modal>

      {/* 冻结确认单 Modal */}
      <Modal
        open={confirmModalOpen}
        onClose={() => setConfirmModalOpen(false)}
        title="确认并冻结不可变执行单"
        footer={
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
            <button type="button" className="btn btn-secondary" onClick={() => setConfirmModalOpen(false)}>
              取消
            </button>
            <button
              type="button"
              className="btn btn-primary"
              disabled={submitting}
              onClick={() => void handleConfirmFreeze()}
            >
              确认冻结
            </button>
          </div>
        }
      >
        <p style={{ margin: 0, lineHeight: 1.6 }}>
          冻结后当前确认单将生成 SHA-256 校验摘要与逐文件目标校验和（
          <code className="prem-mono">expected_final_blob_sha</code>
          ），锁定为只读快照并允许自动化脚本凭证拉取执行；后续若需修改须重新生成新版本计划。是否确认冻结？
        </p>
      </Modal>
    </Drawer>
  );
};
