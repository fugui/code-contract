import type { RecordingSession, RpcRecordSummary } from '../../types';

interface SourceProcessOption {
  processId: string;
  archProcessId: string;
  name: string;
}

// 快照保留录制时的蓝图和名称，入站记录补齐旧快照缺失的字段。
export function resolveReplaySource(
  session: RecordingSession | undefined,
  records: Pick<RpcRecordSummary, 'process_id' | 'arch_process_id' | 'arch_process_name' | 'process_name'>[],
  selectedId: string,
  defaultArchId?: string,
) {
  const byId = new Map<string, SourceProcessOption>();
  for (const snap of session?.process_snapshots ?? []) {
    const processId = String(snap.process_id);
    byId.set(processId, {
      processId,
      archProcessId: snap.arch_process_id ? String(snap.arch_process_id) : '',
      name: snap.name || snap.code || `进程 #${processId}`,
    });
  }

  const ingressIds = new Set<string>();
  for (const rec of records) {
    if (!rec.process_id) continue;
    const processId = String(rec.process_id);
    ingressIds.add(processId);
    const option = byId.get(processId);
    if (option) {
      if (!option.archProcessId && rec.arch_process_id) option.archProcessId = String(rec.arch_process_id);
      continue;
    }
    byId.set(processId, {
      processId,
      archProcessId: rec.arch_process_id ? String(rec.arch_process_id) : '',
      name: rec.arch_process_name || rec.process_name || `源进程 #${processId}`,
    });
  }

  if (!byId.size) {
    for (const id of session?.target_process_ids ?? []) {
      const processId = String(id);
      byId.set(processId, { processId, archProcessId: '', name: `源进程 #${processId}` });
    }
  }

  const options = Array.from(byId.values());
  const preferred = defaultArchId ? options.filter(o => o.archProcessId === defaultArchId) : [];
  const candidates = preferred.length ? preferred : options;
  const source = byId.get(selectedId) ?? candidates.find(o => ingressIds.has(o.processId)) ?? candidates[0];
  return { options, source };
}
