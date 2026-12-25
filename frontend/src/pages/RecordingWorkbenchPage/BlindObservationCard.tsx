import React, { useMemo, useState } from 'react';
import { useInRouterContext } from 'react-router-dom';
import { AlertCircle, ChevronDown, ChevronRight, ExternalLink, Search, ShieldAlert } from 'lucide-react';
import { ModuleLink } from '../../components/ModuleLink';
import type { EventPreview } from '../../api/recording';
import type { PubsubCandidateDTO } from '../../types';
import {
  formatCandidateSourceLabel,
  formatRateCategoryLabel,
  isDefaultHighFreqTopic,
  resolveCandidateSamplingStatus,
} from './blindObservationHelpers';
import { PromotedTopicChipInput } from './PromotedTopicChipInput';

export interface BlindObservationCardProps {
  selectedProcessCount: number;
  selectedArchProcessIds: number[];
  preview?: EventPreview;
  previewFailed: boolean;
  includedContractTopics: string[];
  blindObservation: boolean;
  onToggleBlindObservation: (checked: boolean) => void;
  promotedTopics: string[];
  productDefaultPromotedTopics: string[];
  onPromotedTopicsChange: (next: string[]) => void;
  candidatesOpen: boolean;
  candidatesLoading: boolean;
  onlySelectedProcessCandidates: boolean;
  onToggleOnlySelectedProcess: (onlySelected: boolean) => void;
  onToggleCandidatesOpen: () => void;
  candidates: PubsubCandidateDTO[];
  onCloseDrawer?: () => void;
}

const CANDIDATES_WORKBENCH_PATH = '/event-contracts?view=candidates';

const CandidatesWorkbenchLink: React.FC<{ onCloseDrawer?: () => void }> = ({ onCloseDrawer }) => {
  const inRouter = useInRouterContext();
  if (inRouter) {
    return (
      <ModuleLink
        to={CANDIDATES_WORKBENCH_PATH}
        className="code-obs-workbench-link"
        onClick={onCloseDrawer}
      >
        前往「事件契约 → 观测候选」
        <ExternalLink size={12} />
      </ModuleLink>
    );
  }
  return (
    <a
      href={CANDIDATES_WORKBENCH_PATH}
      className="code-obs-workbench-link"
      onClick={onCloseDrawer}
    >
      前往「事件契约 → 观测候选」
      <ExternalLink size={12} />
    </a>
  );
};

export const BlindObservationCard: React.FC<BlindObservationCardProps> = ({
  selectedProcessCount,
  selectedArchProcessIds,
  preview,
  previewFailed,
  includedContractTopics,
  blindObservation,
  onToggleBlindObservation,
  promotedTopics,
  productDefaultPromotedTopics,
  onPromotedTopicsChange,
  candidatesOpen,
  candidatesLoading,
  onlySelectedProcessCandidates,
  onToggleOnlySelectedProcess,
  onToggleCandidatesOpen,
  candidates,
  onCloseDrawer,
}) => {
  const [candSearch, setCandSearch] = useState('');
  const [candSide, setCandSide] = useState('');
  const [candCategory, setCandCategory] = useState('');
  const [candShape, setCandShape] = useState<'ALL' | 'EXACT' | 'DYNAMIC'>('ALL');

  const agentUnsupported = preview?.blind_observation_supported === false;

  const filteredCandidates = useMemo(() => {
    const q = candSearch.trim().toLowerCase();
    return candidates.filter((cand) => {
      if (candSide && (cand.side || '') !== candSide) return false;
      if (candCategory && cand.rate_category !== candCategory) return false;
      if (candShape === 'EXACT' && cand.is_dynamic) return false;
      if (candShape === 'DYNAMIC' && !cand.is_dynamic) return false;
      if (q) {
        const name = (cand.is_dynamic ? cand.topic_pattern : cand.topic) || '';
        const proc = cand.arch_process_name || '';
        if (
          !name.toLowerCase().includes(q) &&
          !proc.toLowerCase().includes(q) &&
          !(cand.description || '').toLowerCase().includes(q)
        ) {
          return false;
        }
      }
      return true;
    });
  }, [candidates, candSearch, candSide, candCategory, candShape]);

  const handleTogglePromotedTopic = (topic: string) => {
    if (!blindObservation || !topic) return;
    if (promotedTopics.includes(topic)) {
      onPromotedTopicsChange(promotedTopics.filter((t) => t !== topic));
    } else {
      onPromotedTopicsChange([...promotedTopics, topic]);
    }
  };

  return (
    <div
      className="code-recording-layer-card code-recording-layer-card--observation"
      data-testid="recording-blind-observation-section"
    >
      <div className="code-recording-layer-card__header">
        <div className="code-recording-layer-card__title-group">
          <strong>边界盲录观测</strong>
          <span className="code-badge code-badge--warning">观测层 · 不可直接注入</span>
        </div>
      </div>

      <label
        className="code-obs-main-toggle"
        title="研发参考：挂载于发布入口 P-1 与被动投递收敛点 P-2"
      >
        <input
          type="checkbox"
          checked={blindObservation}
          data-testid="toggle-blind-observation"
          onChange={(e) => onToggleBlindObservation(e.target.checked)}
        />
        <span>
          开启 Pub/Sub 边界盲录观测（发布边界 PUB + 投递边界 DELIVER）
        </span>
      </label>

      {previewFailed && (
        <div
          className="code-agent-alert code-agent-alert--warning"
          role="status"
          data-testid="blind-obs-preview-failed-warning"
        >
          <AlertCircle size={14} className="code-obs-alert-icon" />
          <span>
            事件预览失败，暂无法确认 Agent 盲录能力；若 Agent 不支持，开启后将自动降级为仅契约模式。
          </span>
        </div>
      )}

      {agentUnsupported && (
        <div
          className="code-agent-alert code-agent-alert--warning"
          role="alert"
          data-testid="blind-obs-unsupported-warning"
        >
          <AlertCircle size={14} className="code-obs-alert-icon" />
          <span>
            {blindObservation
              ? '当前 Agent 未协商 blind_observation 能力，本次将自动降级为仅契约模式，不会采集边界盲录观测数据（RPC 与已勾选契约事件仍按配置执行）。'
              : '当前 Agent 未协商 blind_observation 能力，开启后将自动降级为仅契约模式，不会进行边界盲录观测。'}
          </span>
        </div>
      )}

      {!agentUnsupported && !blindObservation && (
        <div className="code-obs-status-summary" data-testid="blind-obs-status-off">
          未开启边界盲录观测：仅录制 RPC 和上方已勾选的契约事件。
        </div>
      )}

      {!agentUnsupported && blindObservation && (
        <div
          className="code-obs-status-summary code-obs-status-summary--active"
          data-testid="blind-obs-status-on"
        >
          {`将对 ${selectedProcessCount} 个已勾选进程挂载发布边界 (PUB) / 投递边界 (DELIVER) 观测。高频心跳默认降采样；可在下方指定本次不降采样 Topic。`}
        </div>
      )}

      {blindObservation && (
        <>
          <ul className="code-obs-constraints" data-testid="blind-obs-constraints">
            <li>独立观测表，与契约事件分开存储（默认 7 天过期）；</li>
            <li>原始载荷仅限会话所有者或管理员查看；</li>
            <li>观测数据不可直接用于重放注入；自动补挂发布者不获得额外 Topic 越权采集权限。</li>
          </ul>

          <PromotedTopicChipInput
            topics={promotedTopics}
            productDefaultTopics={productDefaultPromotedTopics}
            candidates={candidates}
            onChange={onPromotedTopicsChange}
          />
        </>
      )}

      <div className="code-obs-candidates-toggle-row">
        <button
          type="button"
          className="code-btn code-btn--secondary code-btn--xs"
          data-testid="btn-toggle-obs-candidates"
          onClick={onToggleCandidatesOpen}
        >
          {candidatesOpen ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
          {candidatesOpen
            ? '收起候选 Topic 参考'
            : '查看候选 Topic 参考（不影响本次录制）'}
        </button>
      </div>

      {candidatesOpen && (
        <div
          className="code-obs-candidates-panel"
          data-testid="recording-obs-candidates-panel"
        >
          <div className="code-obs-candidates-notice">
            <span>
              以下列表仅作参考，不会改变本次录制采集范围；如需批量生成契约绑定草稿（DRAFT），请
            </span>
            <CandidatesWorkbenchLink onCloseDrawer={onCloseDrawer} />
            <span>或在录制完成后进入观测明细。</span>
          </div>

          <div className="code-obs-candidates-filters">
            <label className="code-obs-filter-check">
              <input
                type="checkbox"
                checked={onlySelectedProcessCandidates}
                disabled={selectedArchProcessIds.length === 0}
                onChange={(e) => onToggleOnlySelectedProcess(e.target.checked)}
                data-testid="toggle-only-selected-proc-candidates"
              />
              <span>
                {selectedArchProcessIds.length > 0
                  ? '仅看当前所选进程相关'
                  : '当前所选进程无架构映射，展示全产品'}
              </span>
            </label>

            <div className="code-obs-filter-controls">
              <div className="code-obs-search-box">
                <Search size={13} className="code-obs-search-icon" />
                <input
                  type="text"
                  className="code-input code-input--sm code-obs-search-input"
                  placeholder="搜索 Topic / 模板 / 进程..."
                  value={candSearch}
                  onChange={(e) => setCandSearch(e.target.value)}
                  data-testid="input-drawer-cand-search"
                />
              </div>

              <select
                className="code-select code-select--sm"
                value={candSide}
                onChange={(e) => setCandSide(e.target.value)}
                data-testid="select-drawer-cand-side"
              >
                <option value="">全部方向</option>
                <option value="PUB">PUB</option>
                <option value="DELIVER">DELIVER</option>
              </select>

              <select
                className="code-select code-select--sm"
                value={candCategory}
                onChange={(e) => setCandCategory(e.target.value)}
                data-testid="select-drawer-cand-category"
              >
                <option value="">全部分类</option>
                <option value="NORMAL_BUSINESS">正常业务</option>
                <option value="HIGH_FREQ_NOISE">高频疑似心跳</option>
                <option value="BOUND_CONTRACT">已绑定契约</option>
              </select>

              <select
                className="code-select code-select--sm"
                value={candShape}
                onChange={(e) => setCandShape(e.target.value as 'ALL' | 'EXACT' | 'DYNAMIC')}
                data-testid="select-drawer-cand-shape"
              >
                <option value="ALL">全部形态</option>
                <option value="EXACT">精确 Topic</option>
                <option value="DYNAMIC">动态模板</option>
              </select>
            </div>
          </div>

          {candidatesLoading ? (
            <div className="code-obs-candidates-empty">正在加载候选 Topic 参考...</div>
          ) : filteredCandidates.length === 0 ? (
            <div className="code-obs-candidates-empty">
              暂无匹配的候选 Topic。可取消勾选「仅看当前所选进程相关」查看全产品目录。
            </div>
          ) : (
            <div className="code-obs-candidates-table-wrap">
              <table className="code-table code-table--compact code-obs-candidates-table">
                <thead>
                  <tr>
                    <th>Topic / 模板</th>
                    <th>进程 / 方向</th>
                    <th>留样统计 / 本次采样</th>
                    <th>操作</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredCandidates.map((cand) => {
                    const sampling = resolveCandidateSamplingStatus(cand, {
                      promotedTopics,
                      includedContractTopics,
                    });
                    const isPromoted =
                      !cand.is_dynamic && promotedTopics.includes(cand.topic);
                    const isHighFreq =
                      cand.rate_category === 'HIGH_FREQ_NOISE' ||
                      (!cand.is_dynamic && isDefaultHighFreqTopic(cand.topic));
                    return (
                      <tr key={cand.key} data-testid={`drawer-cand-row-${cand.key}`}>
                        <td>
                          <div className="code-obs-cand-topic code-font-mono">
                            {cand.is_dynamic ? (
                              <>
                                <span className="code-badge code-badge--info">动态模板</span>
                                <span>{cand.topic_pattern}</span>
                              </>
                            ) : (
                              <span>{cand.topic}</span>
                            )}
                          </div>
                          <div className="code-obs-cand-meta">
                            <span className="code-badge code-badge--neutral">
                              {formatCandidateSourceLabel(cand.source)}
                            </span>
                            <span
                              className={`code-badge ${
                                cand.rate_category === 'BOUND_CONTRACT'
                                  ? 'code-badge--success'
                                  : cand.rate_category === 'HIGH_FREQ_NOISE'
                                  ? 'code-badge--warning'
                                  : 'code-badge--info'
                              }`}
                            >
                              {isHighFreq && <ShieldAlert size={10} />}
                              {formatRateCategoryLabel(cand.rate_category)}
                            </span>
                          </div>
                        </td>
                        <td>
                          <div className="code-obs-cand-proc">
                            {cand.arch_process_name || '-'}
                          </div>
                          <div className="code-obs-cand-side">
                            {cand.side ? (
                              <span
                                className={`code-badge ${
                                  cand.side === 'PUB'
                                    ? 'code-badge--primary'
                                    : 'code-badge--info'
                                }`}
                              >
                                {cand.side}
                              </span>
                            ) : (
                              <span className="code-text-xs code-text-muted">-</span>
                            )}
                          </div>
                        </td>
                        <td>
                          <div className="code-text-xs code-font-mono">
                            {cand.sample_count > 0
                              ? `${cand.sample_count} 次 · 最大 ${cand.max_orig_len}B${
                                  cand.truncated_count > 0
                                    ? ` · 截断 ${Math.round(cand.truncated_ratio * 100)}%`
                                    : ''
                                } (基于留样统计)`
                              : '静态目录'}
                          </div>
                          <div className="code-obs-cand-meta">
                            <span
                              className={`code-badge ${
                                sampling.status === 'CONTRACT_CHANNEL'
                                  ? 'code-badge--success'
                                  : sampling.status === 'PROMOTED'
                                  ? 'code-badge--primary'
                                  : sampling.status === 'DEFAULT_DOWNSAMPLED'
                                  ? 'code-badge--warning'
                                  : 'code-badge--neutral'
                              }`}
                            >
                              {sampling.label}
                            </span>
                          </div>
                        </td>
                        <td>
                          {cand.is_dynamic ? (
                            <span className="code-text-xs code-text-muted">
                              仅参考（动态模板）
                            </span>
                          ) : (
                            <button
                              type="button"
                              className={`code-btn code-btn--xs ${
                                isPromoted ? 'code-btn--primary' : 'code-btn--secondary'
                              }`}
                              disabled={!blindObservation}
                              title={
                                blindObservation
                                  ? isPromoted
                                    ? '从本次不降采样列表中移除'
                                    : '将此精确 Topic 加入本次不降采样列表'
                                  : '请先开启上方边界盲录观测开关'
                              }
                              data-testid={`btn-drawer-promote-${cand.topic}`}
                              onClick={() => handleTogglePromotedTopic(cand.topic)}
                            >
                              {isPromoted ? '移出不降采样' : '加入不降采样'}
                            </button>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}
    </div>
  );
};

export default BlindObservationCard;
