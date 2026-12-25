import type { PubsubCandidateDTO } from '../../types';

export const MAX_PUBSUB_TOPIC_LEN = 63;

export const DEFAULT_HIGH_FREQ_EXACT_TOPICS = new Set<string>([
  'AllProcessInfo',
  'ProcessInfo',
  'SWP_EH_EVENT',
]);

export const DEFAULT_HIGH_FREQ_PREFIXES = ['GV', 'TC', 'OCP'];

export function isDefaultHighFreqTopic(topic: string): boolean {
  const trimmed = topic.trim();
  if (!trimmed) return false;
  if (DEFAULT_HIGH_FREQ_EXACT_TOPICS.has(trimmed)) return true;
  return DEFAULT_HIGH_FREQ_PREFIXES.some((prefix) => trimmed.startsWith(prefix));
}

export function isHighFreqCandidateTopic(
  topic: string,
  candidates: PubsubCandidateDTO[]
): boolean {
  const trimmed = topic.trim();
  if (!trimmed) return false;
  if (isDefaultHighFreqTopic(trimmed)) return true;
  return candidates.some(
    (c) => !c.is_dynamic && c.topic === trimmed && c.rate_category === 'HIGH_FREQ_NOISE'
  );
}

export interface PromotedTopicValidationResult {
  valid: boolean;
  value: string;
  error?: string;
}

const utf8Encoder = new TextEncoder();

export function validatePromotedTopic(raw: string): PromotedTopicValidationResult {
  const value = raw.trim();
  if (!value) {
    return { valid: false, value: '', error: 'Topic 名称不能为空' };
  }
  if (value.includes('*') || value.includes('?')) {
    return {
      valid: false,
      value,
      error: `“${value}” 不支持通配符（*、?），请填写精确 Topic 名称`,
    };
  }
  if (value.includes('\0')) {
    return { valid: false, value, error: `“${value}” 包含非法控制字符` };
  }
  if (utf8Encoder.encode(value).length > MAX_PUBSUB_TOPIC_LEN) {
    return {
      valid: false,
      value,
      error: `“${value}” 长度超过 ${MAX_PUBSUB_TOPIC_LEN} 字节上限`,
    };
  }
  return { valid: true, value };
}

export interface ParsedPromotedTopicsResult {
  added: string[];
  duplicates: string[];
  errors: string[];
}

export function parsePromotedTopicEntries(
  raw: string,
  existing: string[]
): ParsedPromotedTopicsResult {
  const existingSet = new Set(existing);
  const added: string[] = [];
  const duplicates: string[] = [];
  const errors: string[] = [];

  const tokens = raw.split(/[\n\r,;；，]+/);
  for (const token of tokens) {
    const trimmed = token.trim();
    if (!trimmed) continue;
    const check = validatePromotedTopic(trimmed);
    if (!check.valid) {
      errors.push(check.error || `“${trimmed}” 非法`);
      continue;
    }
    if (existingSet.has(check.value)) {
      duplicates.push(check.value);
      continue;
    }
    existingSet.add(check.value);
    added.push(check.value);
  }

  return { added, duplicates, errors };
}

export type CandidateSamplingStatus =
  | 'CONTRACT_CHANNEL'
  | 'PROMOTED'
  | 'DEFAULT_DOWNSAMPLED'
  | 'ADAPTIVE';

export interface CandidateSamplingInfo {
  status: CandidateSamplingStatus;
  label: string;
}

export function resolveCandidateSamplingStatus(
  cand: PubsubCandidateDTO,
  opts: {
    promotedTopics: string[];
    includedContractTopics: string[];
  }
): CandidateSamplingInfo {
  if (
    !cand.is_dynamic &&
    (opts.includedContractTopics.includes(cand.topic) ||
      (cand.rate_category === 'BOUND_CONTRACT' && cand.side !== 'DELIVER'))
  ) {
    return { status: 'CONTRACT_CHANNEL', label: '契约通道（不降采样）' };
  }
  if (!cand.is_dynamic && opts.promotedTopics.includes(cand.topic)) {
    return { status: 'PROMOTED', label: '本次不降采样' };
  }
  if (
    cand.rate_category === 'HIGH_FREQ_NOISE' ||
    (!cand.is_dynamic && isDefaultHighFreqTopic(cand.topic))
  ) {
    return { status: 'DEFAULT_DOWNSAMPLED', label: '默认降采样' };
  }
  return { status: 'ADAPTIVE', label: '自适应采样' };
}

export function formatCandidateSourceLabel(source?: string): string {
  switch (source) {
    case 'OBSERVATION':
      return '历史观测';
    case 'STATIC_CATALOG':
      return '静态目录';
    case 'BOTH':
      return '观测 + 目录';
    default:
      return '静态目录';
  }
}

export function formatRateCategoryLabel(rateCategory?: string): string {
  switch (rateCategory) {
    case 'BOUND_CONTRACT':
      return '已绑定契约';
    case 'HIGH_FREQ_NOISE':
      return '高频疑似心跳';
    default:
      return '正常业务';
  }
}
