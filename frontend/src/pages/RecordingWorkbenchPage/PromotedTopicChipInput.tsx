import React, { useMemo, useState } from 'react';
import { AlertTriangle, Plus, X } from 'lucide-react';
import type { PubsubCandidateDTO } from '../../types';
import {
  isHighFreqCandidateTopic,
  parsePromotedTopicEntries,
} from './blindObservationHelpers';

export interface PromotedTopicChipInputProps {
  topics: string[];
  productDefaultTopics: string[];
  candidates: PubsubCandidateDTO[];
  onChange: (next: string[]) => void;
}

export const PromotedTopicChipInput: React.FC<PromotedTopicChipInputProps> = ({
  topics,
  productDefaultTopics,
  candidates,
  onChange,
}) => {
  const [draft, setDraft] = useState('');
  const [feedbackError, setFeedbackError] = useState('');
  const [feedbackHint, setFeedbackHint] = useState('');

  const defaultSet = useMemo(
    () => new Set(productDefaultTopics),
    [productDefaultTopics]
  );

  const highFreqSelected = useMemo(
    () => topics.filter((t) => isHighFreqCandidateTopic(t, candidates)),
    [topics, candidates]
  );

  const removedDefaultCount = useMemo(
    () => productDefaultTopics.filter((t) => !topics.includes(t)).length,
    [productDefaultTopics, topics]
  );

  const commitDraft = () => {
    if (!draft.trim()) {
      setFeedbackError('');
      setFeedbackHint('');
      return;
    }
    const parsed = parsePromotedTopicEntries(draft, topics);
    if (parsed.added.length > 0) {
      onChange([...topics, ...parsed.added]);
    }
    if (parsed.errors.length > 0) {
      setFeedbackError(parsed.errors.join('；'));
    } else {
      setFeedbackError('');
    }
    if (parsed.duplicates.length > 0) {
      setFeedbackHint(`已忽略重复项：${parsed.duplicates.join('、')}`);
    } else {
      setFeedbackHint('');
    }
    if (parsed.errors.length === 0) {
      setDraft('');
    }
  };

  const handleRemove = (topic: string) => {
    onChange(topics.filter((t) => t !== topic));
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter' || e.key === ',') {
      e.preventDefault();
      commitDraft();
    } else if (e.key === 'Backspace' && draft === '' && topics.length > 0) {
      handleRemove(topics[topics.length - 1]);
    }
  };

  const handlePaste = (e: React.ClipboardEvent<HTMLInputElement>) => {
    const pasted = e.clipboardData.getData('text');
    if (pasted && /[\n\r,;；，]/.test(pasted)) {
      e.preventDefault();
      const parsed = parsePromotedTopicEntries(pasted, topics);
      if (parsed.added.length > 0) {
        onChange([...topics, ...parsed.added]);
      }
      setFeedbackError(parsed.errors.join('；'));
      setFeedbackHint(
        parsed.duplicates.length > 0
          ? `已忽略重复项：${parsed.duplicates.join('、')}`
          : ''
      );
      if (parsed.errors.length === 0) {
        setDraft('');
      } else {
        setDraft(pasted);
      }
    }
  };

  return (
    <div className="code-obs-promoted-box" data-testid="promoted-topic-chip-input">
      <div className="code-obs-promoted-header">
        <span className="code-obs-promoted-title">本次不降采样 Topic</span>
        <span className="code-obs-promoted-desc">
          仅取消指定观测 Topic 的自适应降采样，不扩大进程授权范围、不赋予重放注入资格，不支持 * 或 ? 通配符。
        </span>
      </div>

      <div className="code-obs-chip-editor">
        {topics.map((topic) => {
          const isHighFreq = isHighFreqCandidateTopic(topic, candidates);
          const isDefault = defaultSet.has(topic);
          return (
            <span
              key={topic}
              className={`code-obs-chip ${isHighFreq ? 'code-obs-chip--warning' : ''}`}
              data-testid={`promoted-chip-${topic}`}
            >
              <span className="code-obs-chip__text code-font-mono">{topic}</span>
              {isDefault && <span className="code-obs-chip__tag">默认</span>}
              {isHighFreq && (
                <span className="code-obs-chip__tag code-obs-chip__tag--warning">
                  高频
                </span>
              )}
              <button
                type="button"
                className="code-obs-chip__remove"
                aria-label={`移除 ${topic}`}
                onClick={() => handleRemove(topic)}
              >
                <X size={12} />
              </button>
            </span>
          );
        })}

        <div className="code-obs-chip-input-row">
          <input
            type="text"
            className="code-input code-input--sm code-obs-chip-input"
            data-testid="input-observation-promoted-topics"
            placeholder="输入精确 Topic 后按回车添加（可粘贴逗号/换行分隔列表）"
            value={draft}
            onChange={(e) => {
              setDraft(e.target.value);
              if (feedbackError) setFeedbackError('');
              if (feedbackHint) setFeedbackHint('');
            }}
            onKeyDown={handleKeyDown}
            onPaste={handlePaste}
            onBlur={commitDraft}
          />
          <button
            type="button"
            className="code-btn code-btn--secondary code-btn--xs"
            data-testid="btn-add-promoted-topic"
            onClick={commitDraft}
          >
            <Plus size={12} />
            添加
          </button>
        </div>
      </div>

      {feedbackError && (
        <div
          className="code-obs-inline-feedback code-obs-inline-feedback--error"
          role="alert"
          data-testid="promoted-topic-error"
        >
          {feedbackError}
        </div>
      )}

      {feedbackHint && !feedbackError && (
        <div className="code-obs-inline-feedback">{feedbackHint}</div>
      )}

      {removedDefaultCount > 0 && (
        <div className="code-obs-inline-feedback" data-testid="promoted-removed-default-hint">
          {`已从本次录制中临时移除 ${removedDefaultCount} 项产品默认不降采样 Topic，不影响其他批次。`}
        </div>
      )}

      {highFreqSelected.length > 0 && (
        <div
          className="code-agent-alert code-agent-alert--warning"
          role="status"
          data-testid="promoted-high-freq-warning"
        >
          <AlertTriangle size={14} className="code-obs-alert-icon" />
          <span>
            {`已将高频 Topic（${highFreqSelected.join('、')}）设为本次不降采样，观测数据量可能显著增加，建议缩短录制时长或按需开启。`}
          </span>
        </div>
      )}
    </div>
  );
};

export default PromotedTopicChipInput;
