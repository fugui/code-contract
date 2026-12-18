import type { RecordingSession } from '../../types';

export function EventReceipts({ session }: { session: RecordingSession }) {
  const receipts = (session.process_diagnostics ?? []).filter((d) => d.status?.startsWith('EVENT_'));
  if (!receipts.length) return null;
  return (
    <div data-testid="event-receipts">
      {receipts.map((d, i) => (
        <div key={i} role="status" className="code-mt-sm">
          <strong>{d.status === 'EVENT_MOUNTED' ? '事件已挂载' : '事件未挂载'}</strong>
          {d.event_target && (
            <span>
              {' '}· {d.event_target.process_name} · {d.event_target.topics.join(', ')}
              {' '}· 绑定 {Object.values(d.event_target.binding_ids).flat().join(', ')}
            </span>
          )}
          {Boolean(d.resolved_pid) && <span> · PID {d.resolved_pid} · UID {d.resolved_uid}</span>}
          {' '}· {d.message}
        </div>
      ))}
      {session.status !== 'RECORDING' && session.captured_event_count === 0 &&
        receipts.some((d) => d.status === 'EVENT_MOUNTED') &&
        <p role="alert">已挂载但没有事件入库，请核对控制器、topic 和发布时序。</p>}
    </div>
  );
}
