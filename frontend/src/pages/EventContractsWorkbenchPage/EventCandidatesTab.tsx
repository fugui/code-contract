import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { RefreshCw, Search, ShieldAlert } from 'lucide-react';
import * as eventApi from '../../api/contract_event';
import type { PubsubCandidateDTO } from '../../types';
import { useToast } from '../../utils/toast';
import {
  formatCandidateSourceLabel,
  formatRateCategoryLabel,
  isDefaultHighFreqTopic,
} from '../RecordingWorkbenchPage/blindObservationHelpers';

export interface DraftCreationFeedback {
  createdCount: number;
  skipped: Array<{ topic: string; reason: string }>;
}

export interface EventCandidatesTabProps {
  versionId?: number;
  onDraftsCreated: () => Promise<void> | void;
  onViewBindingsForTopic: (topic: string) => void;
  onGoToBindingsReview: () => void;
  initialCandidates?: PubsubCandidateDTO[];
  initialPromotedTopics?: string[];
  initialDraftFeedback?: DraftCreationFeedback | null;
}

export const EventCandidatesTab: React.FC<EventCandidatesTabProps> = ({
  versionId,
  onDraftsCreated,
  onViewBindingsForTopic,
  onGoToBindingsReview,
  initialCandidates,
  initialPromotedTopics,
  initialDraftFeedback,
}) => {
  const toast = useToast();
  const [candidates, setCandidates] = useState<PubsubCandidateDTO[]>(initialCandidates ?? []);
  const [loading, setLoading] = useState(false);
  const [promotedTopics, setPromotedTopics] = useState<string[]>(initialPromotedTopics ?? []);
  const [selectedKeys, setSelectedKeys] = useState<string[]>([]);
  const [creatingDrafts, setCreatingDrafts] = useState(false);
  const [draftFeedback, setDraftFeedback] = useState<DraftCreationFeedback | null>(
    initialDraftFeedback ?? null
  );

  const [search, setSearch] = useState('');
  const [sideFilter, setSideFilter] = useState('');
  const [categoryFilter, setCategoryFilter] = useState('');
  const [sourceFilter, setSourceFilter] = useState('');
  const [shapeFilter, setShapeFilter] = useState<'ALL' | 'EXACT' | 'DYNAMIC'>('ALL');

  const loadCandidates = useCallback(async () => {
    setLoading(true);
    try {
      const [candRes, promotedRes] = await Promise.all([
        eventApi.listPubsubObservationCandidates({ version_id: versionId }),
        eventApi.getObservationPromotedTopics().catch(() => ({ product_id: 0, topics: [] })),
      ]);
      setCandidates(candRes.items || []);
      setPromotedTopics(promotedRes.topics || []);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载观测候选失败');
    } finally {
      setLoading(false);
    }
  }, [versionId, toast]);

  useEffect(() => {
    if (initialCandidates === undefined) {
      void loadCandidates();
    }
  }, [initialCandidates, loadCandidates]);

  const filteredCandidates = useMemo(() => {
    const q = search.trim().toLowerCase();
    return candidates.filter((cand) => {
      if (sideFilter && (cand.side || '') !== sideFilter) return false;
      if (categoryFilter && cand.rate_category !== categoryFilter) return false;
      if (sourceFilter && cand.source !== sourceFilter) return false;
      if (shapeFilter === 'EXACT' && cand.is_dynamic) return false;
      if (shapeFilter === 'DYNAMIC' && !cand.is_dynamic) return false;
      if (q) {
        const label = (cand.is_dynamic ? cand.topic_pattern : cand.topic) || '';
        const proc = cand.arch_process_name || '';
        if (
          !label.toLowerCase().includes(q) &&
          !proc.toLowerCase().includes(q) &&
          !(cand.description || '').toLowerCase().includes(q)
        ) {
          return false;
        }
      }
      return true;
    });
  }, [candidates, search, sideFilter, categoryFilter, sourceFilter, shapeFilter]);

  const handleTogglePromoted = async (topic: string) => {
    if (!topic) return;
    const exists = promotedTopics.includes(topic);
    const next = exists
      ? promotedTopics.filter((t) => t !== topic)
      : [...promotedTopics, topic];
    try {
      const res = await eventApi.updateObservationPromotedTopics(next);
      setPromotedTopics(res.topics || next);
      toast.success(
        exists
          ? `已取消 ${topic} 的「下次不降采样」设置`
          : `已将 ${topic} 加入「下次不降采样」默认列表（仅下次录制生效，不扩大授权或注入资格）`
      );
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '更新「下次不降采样」配置失败');
    }
  };

  const handleCreateDrafts = async () => {
    const picked = candidates.filter(
      (c) => selectedKeys.includes(c.key) && !c.is_dynamic && c.topic
    );
    if (picked.length === 0) {
      toast.error('请先勾选至少一条精确 Topic 候选（动态模板不能直接生成精确绑定）');
      return;
    }
    setCreatingDrafts(true);
    try {
      const res = await eventApi.createDraftBindingsFromCandidates(
        picked.map((c) => ({
          topic: c.topic,
          side: c.side,
          arch_process_id: c.arch_process_id,
          catalog_id: c.catalog_id ?? null,
        })),
        versionId
      );
      const createdCount = res.created?.length ?? 0;
      const skipped = res.skipped ?? [];
      setDraftFeedback({ createdCount, skipped });
      setSelectedKeys([]);
      await Promise.all([loadCandidates(), Promise.resolve(onDraftsCreated())]);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '生成绑定草稿失败');
    } finally {
      setCreatingDrafts(false);
    }
  };

  return (
    <div className="ec-pane" data-testid="event-candidates-tab">
      <div className="ec-import-notice">
        历史观测候选与静态目录汇总仅用于发现与契约化建模，不会改变当前录制范围。最大载荷长度与截断比例均
        <strong>基于留样统计</strong>；勾选精确 Topic 生成的 DRAFT 草稿默认未启用、不可直接重放注入。
      </div>

      {draftFeedback && (
        <div
          className="ec-cand-feedback-banner"
          role="status"
          data-testid="cand-draft-feedback-banner"
        >
          <div className="ec-cand-feedback-banner__head">
            <span>
              {`已生成 ${draftFeedback.createdCount} 条契约事件绑定草稿（DRAFT）。DRAFT 默认未启用、不参与当前录制且不可直接重放注入；需负责人审核并启用后，重新录制才能进入契约事件层。`}
            </span>
            <button
              type="button"
              className="code-btn code-btn--secondary code-btn--xs"
              data-testid="btn-go-review-drafts"
              onClick={onGoToBindingsReview}
            >
              前往绑定规则审核
            </button>
          </div>
          {draftFeedback.skipped.length > 0 && (
            <div className="ec-cand-skipped-list" data-testid="cand-draft-skipped-list">
              <div className="ec-cand-skipped-title">
                {`已跳过 ${draftFeedback.skipped.length} 项：`}
              </div>
              <ul>
                {draftFeedback.skipped.map((sk, idx) => (
                  <li key={`${sk.topic}-${idx}`}>
                    <span className="code-font-mono">{sk.topic || '(空 Topic)'}</span>
                    {`：${sk.reason}`}
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      )}

      <div className="ec-toolbar">
        <div className="ec-toolbar__left ec-cand-filters">
          <div className="ec-cand-search-wrap">
            <Search size={14} className="ec-cand-search-icon" />
            <input
              type="text"
              className="code-input code-input--sm ec-cand-search-input"
              placeholder="搜索 Topic、模板或进程..."
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              data-testid="input-cand-search"
            />
          </div>

          <select
            className="code-select code-select--sm"
            value={sideFilter}
            onChange={(e) => setSideFilter(e.target.value)}
            data-testid="select-cand-side"
          >
            <option value="">全部方向</option>
            <option value="PUB">PUB (主动发布)</option>
            <option value="DELIVER">DELIVER (被动投递)</option>
          </select>

          <select
            className="code-select code-select--sm"
            value={categoryFilter}
            onChange={(e) => setCategoryFilter(e.target.value)}
            data-testid="select-cand-category"
          >
            <option value="">全部分类</option>
            <option value="NORMAL_BUSINESS">正常业务</option>
            <option value="HIGH_FREQ_NOISE">高频疑似心跳</option>
            <option value="BOUND_CONTRACT">已绑定契约</option>
          </select>

          <select
            className="code-select code-select--sm"
            value={sourceFilter}
            onChange={(e) => setSourceFilter(e.target.value)}
            data-testid="select-cand-source"
          >
            <option value="">全部来源</option>
            <option value="OBSERVATION">历史观测</option>
            <option value="STATIC_CATALOG">静态目录</option>
            <option value="BOTH">观测 + 目录</option>
          </select>

          <select
            className="code-select code-select--sm"
            value={shapeFilter}
            onChange={(e) => setShapeFilter(e.target.value as 'ALL' | 'EXACT' | 'DYNAMIC')}
            data-testid="select-cand-shape"
          >
            <option value="ALL">全部形态</option>
            <option value="EXACT">精确 Topic</option>
            <option value="DYNAMIC">动态模板</option>
          </select>
        </div>

        <div className="ec-toolbar__right">
          <button
            type="button"
            className="code-btn code-btn--secondary code-btn--sm"
            onClick={() => void loadCandidates()}
          >
            <RefreshCw size={13} />
            <span>刷新</span>
          </button>
          <button
            type="button"
            className="code-btn code-btn--primary code-btn--sm"
            disabled={creatingDrafts || selectedKeys.length === 0}
            data-testid="btn-create-drafts-from-candidates"
            onClick={() => void handleCreateDrafts()}
          >
            {creatingDrafts
              ? '生成中...'
              : `勾选生成绑定草稿 (${selectedKeys.length})`}
          </button>
        </div>
      </div>

      <div className="code-table-wrapper">
        {loading ? (
          <div className="code-empty-pane">正在加载观测候选...</div>
        ) : filteredCandidates.length === 0 ? (
          <div className="code-empty-pane">暂无符合条件的观测候选或静态目录项。</div>
        ) : (
          <table className="code-table code-table--compact">
            <thead>
              <tr>
                <th className="ec-cand-check-col" />
                <th>Topic / 模板</th>
                <th>来源</th>
                <th>进程 / 方向</th>
                <th>分类</th>
                <th>留样统计 (基于留样统计)</th>
                <th>绑定态</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {filteredCandidates.map((cand) => {
                const checked = selectedKeys.includes(cand.key);
                const isPromoted =
                  !cand.is_dynamic && promotedTopics.includes(cand.topic);
                const isHighFreq =
                  cand.rate_category === 'HIGH_FREQ_NOISE' ||
                  (!cand.is_dynamic && isDefaultHighFreqTopic(cand.topic));
                return (
                  <tr key={cand.key} data-testid={`ec-cand-row-${cand.key}`}>
                    <td className="ec-cand-check-col">
                      <input
                        type="checkbox"
                        disabled={cand.is_dynamic}
                        checked={checked}
                        title={
                          cand.is_dynamic
                            ? '动态模板无法直接生成精确绑定草稿'
                            : '勾选后用于批量生成 DRAFT 契约绑定草稿'
                        }
                        onChange={(e) => {
                          const on = e.target.checked;
                          setSelectedKeys((prev) =>
                            on ? [...prev, cand.key] : prev.filter((k) => k !== cand.key)
                          );
                        }}
                      />
                    </td>
                    <td className="code-font-mono">
                      <div className="ec-cand-topic-cell">
                        {cand.is_dynamic ? (
                          <>
                            <span className="code-badge code-badge--info">动态模板</span>
                            <span>{cand.topic_pattern}</span>
                          </>
                        ) : (
                          <span>{cand.topic}</span>
                        )}
                      </div>
                      {cand.description && (
                        <div className="code-text-xs code-text-muted">{cand.description}</div>
                      )}
                    </td>
                    <td>
                      <span className="code-badge code-badge--neutral">
                        {formatCandidateSourceLabel(cand.source)}
                      </span>
                    </td>
                    <td>
                      <div>{cand.arch_process_name || '-'}</div>
                      {cand.side && (
                        <span
                          className={`code-badge ${
                            cand.side === 'PUB' ? 'code-badge--primary' : 'code-badge--info'
                          }`}
                        >
                          {cand.side}
                        </span>
                      )}
                    </td>
                    <td>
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
                    </td>
                    <td className="code-font-mono code-text-xs">
                      {cand.sample_count > 0
                        ? `${cand.sample_count} 次 · 最大 ${cand.max_orig_len}B${
                            cand.truncated_count > 0
                              ? ` · 截断 ${Math.round(cand.truncated_ratio * 100)}%`
                              : ''
                          }`
                        : '静态目录'}
                    </td>
                    <td>
                      <span className="code-badge code-badge--secondary">
                        {cand.binding_status || 'NONE'}
                      </span>
                    </td>
                    <td>
                      <div className="ec-cand-actions">
                        {!cand.is_dynamic && (
                          <button
                            type="button"
                            className={`code-btn code-btn--xs ${
                              isPromoted ? 'code-btn--primary' : 'code-btn--secondary'
                            }`}
                            data-testid={`btn-cand-promote-${cand.topic}`}
                            onClick={() => void handleTogglePromoted(cand.topic)}
                          >
                            {isPromoted ? '已设不降采样' : '下次不降采样'}
                          </button>
                        )}
                        {!cand.is_dynamic &&
                          cand.binding_status &&
                          cand.binding_status !== 'NONE' && (
                            <button
                              type="button"
                              className="code-btn code-btn--secondary code-btn--xs"
                              onClick={() => onViewBindingsForTopic(cand.topic)}
                            >
                              查看绑定
                            </button>
                          )}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>
    </div>
  );
};

export default EventCandidatesTab;
