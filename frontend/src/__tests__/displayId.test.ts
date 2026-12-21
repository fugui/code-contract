import { describe, expect, it } from 'vitest';
import {
  formatEventAnchorPair,
  formatRecordPrimarySeq,
  formatRecordRef,
  formatSuiteAnchorPair,
  lookupRecordSeq,
} from '../utils/displayId';

describe('displayId (ADR-45 用户友好编号格式化)', () => {
  it('formatRecordPrimarySeq 在有 seq_no 时输出 #<seq>，缺失时降级为 ID:<id>', () => {
    expect(formatRecordPrimarySeq(6, '1388')).toBe('#6');
    expect(formatRecordPrimarySeq(undefined, '1388')).toBe('ID:1388');
    expect(formatRecordPrimarySeq(0, 1388)).toBe('ID:1388');
    expect(formatRecordPrimarySeq(null, undefined)).toBe('-');
  });

  it('formatRecordRef 输出双编号格式并安全降级', () => {
    expect(formatRecordRef(8, '1391')).toBe('#8 (ID:1391)');
    expect(formatRecordRef(8, undefined)).toBe('#8');
    expect(formatRecordRef(0, '1391')).toBe('ID:1391');
    expect(formatRecordRef(undefined, '0')).toBe('-');
  });

  it('lookupRecordSeq 同时兼容 Map 和普通对象并过滤无效值', () => {
    const map = new Map<string, number>([
      ['1388', 6],
      ['1390', 0],
    ]);
    expect(lookupRecordSeq(1388, map)).toBe(6);
    expect(lookupRecordSeq('1390', map)).toBeUndefined();
    expect(lookupRecordSeq('1388', { '1388': 6, '1391': -1 })).toBe(6);
    expect(lookupRecordSeq('1391', { '1388': 6, '1391': -1 })).toBeUndefined();
  });

  it('formatEventAnchorPair 支持完整映射、部分缺失与全缺失降级', () => {
    const seqMap = new Map<string, number>([
      ['1388', 6],
      ['1391', 8],
    ]);
    expect(formatEventAnchorPair(1388, 1391, seqMap)).toBe('前置 #6 (ID:1388) → 目标 #8 (ID:1391)');
    expect(formatEventAnchorPair(1388, 1400, seqMap)).toBe('前置 #6 (ID:1388) → 目标 ID:1400');
    expect(formatEventAnchorPair(343, 350)).toBe('前置 ID:343 → 目标 ID:350');
  });

  it('formatSuiteAnchorPair 按 referenceType 和 orderBySuiteItemId 输出', () => {
    const orderMap = new Map<string, number>([
      ['412', 1],
      ['415', 2],
    ]);
    expect(formatSuiteAnchorPair(412, 415, 'SUITE_ITEM', orderMap)).toBe(
      '用例 #1 (ID:412) → 用例 #2 (ID:415)'
    );
    expect(formatSuiteAnchorPair(412, 499, 'SUITE_ITEM', orderMap)).toBe(
      '用例 #1 (ID:412) → 条目 ID:499'
    );
    expect(formatSuiteAnchorPair(343, 350, 'RECORD_ID', orderMap)).toBe(
      '记录 ID:343 → 记录 ID:350'
    );
  });
});
