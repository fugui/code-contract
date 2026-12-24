import type {
  ArchProcess,
  ContractEventBinding,
  ContractEventCatalog,
  EventBindingStatus,
  StructFieldDTO,
} from '../../types';

export type CatalogQuickFilter =
  | 'all'
  | 'protobuf'
  | 'c_struct'
  | 'raw_bytes'
  | 'stateful'
  | 'bound'
  | 'dynamic';

export function resolveBindingStatus(b: ContractEventBinding): EventBindingStatus {
  if (b.status === 'DRAFT' || b.status === 'ENABLED' || b.status === 'DISABLED') {
    return b.status;
  }
  return b.enabled ? 'ENABLED' : 'DISABLED';
}

export function formatBindingStatusLabel(st: EventBindingStatus | '' | undefined): string {
  if (st === 'ENABLED') return '已生效';
  if (st === 'DRAFT') return '待审核';
  if (st === 'DISABLED') return '已停用';
  return '未绑定';
}

export function getBindingStatusBadgeClass(st: EventBindingStatus | '' | undefined): string {
  if (st === 'ENABLED') return 'code-badge code-badge--success';
  if (st === 'DRAFT') return 'code-badge code-badge--warning';
  if (st === 'DISABLED') return 'code-badge code-badge--secondary';
  return 'code-badge code-badge--neutral';
}

export function formatPayloadFormatLabel(fmt?: string): string {
  const upper = (fmt || '').toUpperCase();
  if (upper === 'PROTOBUF') return 'Protobuf';
  if (upper === 'C_STRUCT') return 'C 结构体';
  return '原始字节';
}

export function getPayloadFormatBadgeClass(fmt?: string): string {
  const upper = (fmt || '').toUpperCase();
  if (upper === 'PROTOBUF') return 'code-badge code-badge--info';
  if (upper === 'C_STRUCT') return 'code-badge code-badge--warning';
  return 'code-badge code-badge--neutral';
}

export function getCStructFieldSize(field: StructFieldDTO): number {
  if (field.size && field.size > 0) return field.size;
  switch (field.type) {
    case 'uint8':
    case 'int8':
      return 1;
    case 'uint16_le':
    case 'int16_le':
    case 'uint16_be':
    case 'int16_be':
      return 2;
    case 'uint32_le':
    case 'int32_le':
    case 'uint32_be':
    case 'int32_be':
    case 'float32_le':
      return 4;
    case 'uint64_le':
    case 'int64_le':
    case 'uint64_be':
    case 'int64_be':
    case 'float64_le':
      return 8;
    default:
      return 0;
  }
}

export interface ByteSegment {
  key: string;
  name: string;
  start: number;
  end: number;
  size: number;
  isCorrelation: boolean;
  isGap: boolean;
}

export function buildCStructByteSegments(
  structSize: number | undefined,
  layout: StructFieldDTO[] | undefined
): ByteSegment[] {
  const total = structSize && structSize > 0 ? structSize : 0;
  if (!layout || layout.length === 0) return [];
  const sorted = [...layout].sort((a, b) => a.offset - b.offset);
  const segments: ByteSegment[] = [];
  let cursor = 0;

  for (const field of sorted) {
    const size = Math.max(getCStructFieldSize(field), 1);
    if (field.offset > cursor) {
      segments.push({
        key: `gap-${cursor}`,
        name: '填充',
        start: cursor,
        end: field.offset - 1,
        size: field.offset - cursor,
        isCorrelation: false,
        isGap: true,
      });
    }
    segments.push({
      key: `field-${field.name}-${field.offset}`,
      name: field.name,
      start: field.offset,
      end: field.offset + size - 1,
      size,
      isCorrelation: Boolean(field.is_correlation),
      isGap: false,
    });
    cursor = Math.max(cursor, field.offset + size);
  }

  if (total > cursor) {
    segments.push({
      key: `gap-tail-${cursor}`,
      name: '保留',
      start: cursor,
      end: total - 1,
      size: total - cursor,
      isCorrelation: false,
      isGap: true,
    });
  }
  return segments;
}

export function deriveBindingPresetFromCatalog(cat: ContractEventCatalog): Partial<ContractEventBinding> {
  const layout = Array.isArray(cat.struct_layout) ? cat.struct_layout : [];
  let corrField = (cat.correlation_field_hint || '').trim();
  let corrOffset: number | null = null;

  if (cat.payload_format === 'C_STRUCT' && layout.length > 0) {
    const matchByFlag = layout.find((f) => f.is_correlation);
    const matchByName = corrField ? layout.find((f) => f.name === corrField) : undefined;
    const chosen = matchByName || matchByFlag;
    if (chosen) {
      corrField = chosen.name;
      corrOffset = chosen.offset;
    }
  } else if (cat.payload_type === 'SCActionResultAvailableMsg') {
    corrField = corrField || 'actionId';
    corrOffset = 8;
  }

  return {
    version_id: cat.version_id || undefined,
    catalog_id: Number(cat.id) || null,
    topic: cat.topic,
    payload_schema: cat.payload_type || cat.payload_format || 'RAW_BYTES',
    stateful: Boolean(cat.stateful_hint),
    correlation_field: corrField,
    correlation_offset: corrOffset,
    status: 'ENABLED',
    enabled: true,
    inject_enabled: false,
    description: cat.description || '',
  };
}

export function hasBindingDefinitionDrift(
  binding: ContractEventBinding,
  catalogs: ContractEventCatalog[]
): boolean {
  const locked = (binding.locked_catalog_sha256 || '').trim();
  if (!locked || resolveBindingStatus(binding) !== 'ENABLED') return false;
  const matched = catalogs.find(
    (c) =>
      !c.is_dynamic &&
      c.topic === binding.topic &&
      (!binding.version_id || c.version_id === binding.version_id)
  );
  if (!matched || !matched.catalog_sha256) return false;
  return matched.catalog_sha256 !== locked;
}

export function formatProcessLabel(
  archProcesses: ArchProcess[],
  id?: number | null
): string {
  if (!id) return '未指定';
  const found = archProcesses.find((p) => String(p.id) === String(id));
  return found ? found.name : `进程 #${id}`;
}
