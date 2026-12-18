import { EventReceipts } from './EventReceipts';
import React, { useState } from 'react';
import { Drawer } from '@code/common';
import * as eventApi from '../../api/contract_event';
import type { ContractEventAnatomyDTO, ContractEventRecord, RecordingSession } from '../../types';
import { ContractEventTable } from '../../components/ContractEventTable/ContractEventTable';
import { EventAnatomyDrawer } from '../../components/PacketAnatomyDrawer';
import { useToast } from '../../utils/toast';

export interface SessionContractEventsDrawerProps {
  open: boolean;
  onClose: () => void;
  session: RecordingSession | null;
}

export const SessionContractEventsDrawer: React.FC<SessionContractEventsDrawerProps> = ({
  open,
  onClose,
  session,
}) => {
  const toast = useToast();
  const [anatomyOpen, setAnatomyOpen] = useState(false);
  const [anatomyLoading, setAnatomyLoading] = useState(false);
  const [anatomyData, setAnatomyData] = useState<ContractEventAnatomyDTO | null>(null);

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
        title={session ? `录制批次契约事件明细 · ${session.name}` : '录制批次契约事件明细'}
        width="min(1120px, 94vw)"
        destroyOnClose
        testId="session-contract-events-drawer"
      >
        {session && <EventReceipts session={session} />}
        {session && (
          <ContractEventTable
            sessionId={session.id}
            onInspectEvent={(ev) => void handleInspectEvent(ev)}
          />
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
