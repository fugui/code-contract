import { useEffect } from 'react';
import { useModuleUser } from '../context/ModuleUserContext';
import { useProductContext } from '../context/ProductContext';

export type RecentItem = { type: 'doc' | 'record' | 'chain' | 'suite' | 'replay'; id: string; schema?: string };
export const recentLabels = { doc: '接口', record: '录制批次', chain: '调用链', suite: '黄金套件', replay: '重放任务' };

export function workspaceKey(user?: number, product?: number | null) {
  return user && product ? `contract.workspace.v1.${user}.${product}` : '';
}

export function useWorkspaceKey() {
  const { user } = useModuleUser();
  const { activeProductId } = useProductContext();
  return workspaceKey(user?.id, activeProductId);
}

export function preference(key: string, value?: string): string {
  try {
    if (value !== undefined) localStorage.setItem(key, value);
    return localStorage.getItem(key) || '';
  } catch {
    return '';
  }
}

function valid(item: RecentItem) {
  if (!item || typeof item.id !== 'string' || typeof item.type !== 'string' ||
      !Object.prototype.hasOwnProperty.call(recentLabels, item.type)) return false;
  if (item.type !== 'doc') return item.schema === undefined && /^[1-9]\d*$/.test(item.id);
  return /^[.\w]{1,512}$/.test(item.id) &&
    (item.schema === undefined || (typeof item.schema === 'string' && /^[1-9]\d*$/.test(item.schema)));
}

export function parseRecent(raw: string): RecentItem[] {
  try {
    const items = JSON.parse(raw);
    return Array.isArray(items) ? items.filter(valid).slice(0, 5) : [];
  } catch {
    return [];
  }
}

export function mergeRecent(items: RecentItem[], next: RecentItem) {
  return [next, ...items.filter(i => i.type !== next.type || i.id !== next.id || i.schema !== next.schema)].slice(0, 5);
}

export function recentLink({ type, id, schema }: RecentItem) {
  switch (type) {
    case 'doc': return '/proto-docs?service_name=' + encodeURIComponent(id) + (schema ? '&schema_id=' + encodeURIComponent(schema) : '');
    case 'record': return '/record?session_id=' + id;
    case 'chain': return '/call-chains?session_id=' + id;
    case 'suite': return '/golden-suites?suite_id=' + id;
    case 'replay': return '/replay?task_id=' + id;
  }
}

export function useRecent(type: RecentItem['type'], id?: string | number | null, schema?: string | number) {
  const key = useWorkspaceKey();
  useEffect(() => {
    if (!key || !id) return;
    const item = { type, id: String(id), schema: schema ? String(schema) : undefined };
    if (valid(item)) preference(key, JSON.stringify(mergeRecent(parseRecent(preference(key)), item)));
  }, [key, type, id, schema]);
}
