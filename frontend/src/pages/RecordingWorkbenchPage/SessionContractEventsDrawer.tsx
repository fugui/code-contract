import { EventReceipts } from './EventReceipts';
import React, { useEffect, useState } from 'react';
import { Drawer } from '@code/common';
import * as eventApi from '../../api/contract_event';
import type { ContractEventAnatomyDTO, ContractEventRecord, RecordingSession } from '../../types';
import { ContractEventTable } from '../../components/ContractEventTable/ContractEventTable';
import { CrossSideCorrelationPane } from '../../components/CrossSideCorrelationPane/CrossSideCorrelationPane';
import { EventAnatomyDrawer } from '../../components/PacketAnatomyDrawer';
import { PubsubObservationPane } from '../../components/PubsubObservationPane/PubsubObservationPane';
import { useToast } from '../../utils/toast';

export interface SessionContractEventsDrawerProps {
  open: boolean;
  onClose: () => void;
  session: RecordingSession | null;
  initialTab?: 'contract' | 'observation' | 'cross_side';
}

export const SessionContractEventsDrawer: React.FC<SessionContractEventsDrawerProps> = ({
  open,
  onClose,
  session,
  initialTab = 'contract',
}) => {
  const toast = useToast();
  const [activeTab, setActiveTab] = useState<'contract' | 'observation' | 'cross_side'>(initialTab);
  const [anatomyOpen, setAnatomyOpen] = useState(false);
  const [anatomyLoading, setAnatomyLoading] = useState(false);
  const [anatomyData, setAnatomyData] = useState<ContractEventAnatomyDTO | null>(null);

  useEffect(() => {
    if (open) {
      setActiveTab(initialTab);
    }
  }, [open, session?.id, initialTab]);

  const handleInspectEvent = async (ev: ContractEventRecord) => {
    setAnatomyOpen(true);
    setAnatomyLoading(true);
    try {
      const dto = await eventApi.getContractEventAnatomy(ev.id, session?.id);
      setAnatomyData(dto);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载契约事件解剖失败');
      setAnatomyData(null);
    } finally {
      setAnatomyLoading(false);
    }
  };

  return (
    <>
      <Drawer
        open={open}
        onClose={onClose}
        title={session ? `录制批次事件与观测明细 · ${session.name}` : '录制批次事件与观测明细'}
        width="min(1160px, 94vw)"
        destroyOnClose
        testId="session-contract-events-drawer"
      >
        {session && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
            <div className="code-scope-tabs" role="tablist">
              <button
                type="button"
                role="tab"
                aria-selected={activeTab === 'contract'}
                className={`code-scope-tab ${activeTab === 'contract' ? 'code-scope-tab--active' : ''}`}
                data-testid="tab-session-contract-events"
                onClick={() => setActiveTab('contract')}
              >
                {`⚡ 契约事件 (${session.captured_event_count ?? 0})`}
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={activeTab === 'observation'}
                className={`code-scope-tab ${activeTab === 'observation' ? 'code-scope-tab--active' : ''}`}
                data-testid="tab-session-pubsub-observations"
                onClick={() => setActiveTab('observation')}
              >
                {`👁️ 盲录观测记录 (${session.observed_event_count ?? 0})`}
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={activeTab === 'cross_side'}
                className={`code-scope-tab ${activeTab === 'cross_side' ? 'code-scope-tab--active' : ''}`}
                data-testid="tab-session-cross-side-correlations"
                onClick={() => setActiveTab('cross_side')}
              >
                🔀 跨侧候选关联
              </button>
            </div>

            {activeTab === 'contract' ? (
              <>
                <EventReceipts session={session} />
                <ContractEventTable
                  sessionId={session.id}
                  onInspectEvent={(ev) => void handleInspectEvent(ev)}
                />
              </>
            ) : activeTab === 'observation' ? (
              <PubsubObservationPane session={session} />
            ) : (
              <CrossSideCorrelationPane sessionId={session.id} />
            )}
          </div>
        )}
      </Drawer>

      <EventAnatomyDrawer
        open={anatomyOpen}
        onClose={() => setAnatomyOpen(false)}
        data={anatomyData}
        loading={anatomyLoading}
      />
    </>
  );
};

export default SessionContractEventsDrawer;
