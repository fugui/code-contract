/**
 * ADR-45 用户友好编号展示格式化工具。
 *
 * 规则：
 * - 录制/调用链/重放/事件上下文中，`#` 专指会话捕获序号 `seq_no`；
 * - 数据库记录主键/套件条目 ID 显式带前缀 `ID:`，不得使用裸 `#<id>`；
 * - 缺 `seq_no` 或映射未命中时降级为 `ID:<id>`，严禁输出 `#0`、`#undefined`、`#null` 或 `#-`。
 */

export type RecordSeqLookup = ReadonlyMap<string, number> | Record<string, number | undefined>;

function isValidSeqNo(seqNo?: number | null): seqNo is number {
  return typeof seqNo === 'number' && Number.isFinite(seqNo) && seqNo > 0;
}

function hasId(id?: string | number | null): id is string | number {
  if (id === null || id === undefined) return false;
  const s = String(id).trim();
  return s !== '' && s !== '0';
}

export function lookupRecordSeq(
  recordId: string | number,
  seqMap?: RecordSeqLookup
): number | undefined {
  if (!seqMap) return undefined;
  const key = String(recordId);
  const raw =
    seqMap instanceof Map ? seqMap.get(key) : (seqMap as Record<string, number | undefined>)[key];
  return isValidSeqNo(raw) ? raw : undefined;
}

export function formatRecordPrimarySeq(
  seqNo?: number | null,
  recordId?: string | number | null
): string {
  if (isValidSeqNo(seqNo)) return `#${seqNo}`;
  if (hasId(recordId)) return `ID:${recordId}`;
  return '-';
}

export function formatRecordRef(
  seqNo?: number | null,
  recordId?: string | number | null
): string {
  const validSeq = isValidSeqNo(seqNo);
  const validId = hasId(recordId);
  if (validSeq && validId) return `#${seqNo} (ID:${recordId})`;
  if (validSeq) return `#${seqNo}`;
  if (validId) return `ID:${recordId}`;
  return '-';
}

export function formatEventAnchorPair(
  precondId: string | number,
  targetId: string | number,
  seqMap?: RecordSeqLookup
): string {
  const preRef = formatRecordRef(lookupRecordSeq(precondId, seqMap), precondId);
  const tgtRef = formatRecordRef(lookupRecordSeq(targetId, seqMap), targetId);
  return `前置 ${preRef} → 目标 ${tgtRef}`;
}

export function formatSuiteAnchorPair(
  precondId: string | number,
  targetId: string | number,
  referenceType?: string,
  orderBySuiteItemId?: ReadonlyMap<string, number>
): string {
  const formatSingle = (id: string | number): string => {
    const key = String(id);
    if (referenceType === 'RECORD_ID') {
      return `记录 ID:${key}`;
    }
    const orderNo = orderBySuiteItemId?.get(key);
    if (isValidSeqNo(orderNo)) {
      return `用例 #${orderNo} (ID:${key})`;
    }
    return `条目 ID:${key}`;
  };
  return `${formatSingle(precondId)} → ${formatSingle(targetId)}`;
}
