import { useEffect, useRef, useState } from 'react';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogOverlay,
  DialogTitle,
} from '@/components/ui/dialog';
import { useWeighingStore } from '@/store/weighing-store';
import { printStatusLabels } from '@/types/weighing';

const MAX_REPRINTS = 5;

export function TicketPrintActions({
  ticketId,
  autoPrint = false,
}: {
  ticketId: string;
  autoPrint?: boolean;
}) {
  return <TicketPrintControls key={ticketId} ticketId={ticketId} autoPrint={autoPrint} />;
}

function TicketPrintControls({ ticketId, autoPrint }: { ticketId: string; autoPrint: boolean }) {
  const { data, capabilities, busy, dispatch, loadPreview } = useWeighingStore();
  const ticket = data.tickets.find((item) => item.id === ticketId);
  const canPrint =
    !!capabilities?.sites.some((site) => site.canOperate) &&
    capabilities.permissionCodes.includes('weighing:print');
  const canReprint = capabilities?.permissionCodes.includes('weighing:reprint') ?? false;
  const autoStarted = useRef(false);
  const [error, setError] = useState('');
  const [printing, setPrinting] = useState(false);
  const [reprintConfirmOpen, setReprintConfirmOpen] = useState(false);

  const pending = !!data.pending;
  const unknown = ticket?.printStatus === 'unknown';
  const canOperate = canPrint && ticket?.status === 'valid';
  const unavailable = busy || printing || (pending && data.pending?.operation !== 'print');
  const unprinted = ticket?.printStatus === 'unprinted';
  const canOfferReprint = canOperate && !pending && !unprinted && canReprint;
  const atLimit = (ticket?.reprintCount ?? 0) >= MAX_REPRINTS;
  const directReprint = canOfferReprint && !atLimit;

  useEffect(() => {
    if (!unknown || !canOperate) return;
    const timer = window.setInterval(() => {
      void loadPreview(ticketId).catch(() => undefined);
    }, 2500);
    return () => window.clearInterval(timer);
  }, [unknown, canOperate, ticketId, loadPreview]);

  async function print(intent: 'initial' | 'reprint') {
    setError('');
    setPrinting(true);
    try {
      await dispatch({
        type: 'startPrint',
        ticketId,
        intent,
        reason: intent === 'reprint' ? '操作员直接补打' : '',
      });
      setReprintConfirmOpen(false);
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : '打印发起失败');
    } finally {
      setPrinting(false);
    }
  }

  useEffect(() => {
    if (!autoPrint || autoStarted.current || !canOperate || ticket?.printStatus !== 'unprinted' || pending || busy) {
      return;
    }
    autoStarted.current = true;
    void print('initial');
    // 仅由工作台本次明确成功的回磅触发。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [autoPrint, ticketId, ticket?.printStatus, canOperate, pending, busy]);

  if (!ticket) return null;
  const status = printStatusLabels[ticket.printStatus];

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-2">
        {canOperate && unprinted && (
          <Button
            variant="primary"
            disabled={unavailable}
            onClick={() => void print('initial')}
          >
            {printing ? '正在提交打印' : '打印本单'}
          </Button>
        )}
        {directReprint && (
          <Button
            variant="primary"
            disabled={unavailable}
            onClick={() => {
              setError('');
              setReprintConfirmOpen(true);
            }}
          >
            {printing ? '正在提交打印' : '补打'}
          </Button>
        )}
        <span role="status" className="text-sm text-text-secondary">
          {printing ? '正在提交打印任务' : status}
          {ticket.reprintCount > 0 && ` · 补打 ${ticket.reprintCount} 次`}
          {atLimit && ' · 已达补打上限'}
        </span>
      </div>
      {error && !reprintConfirmOpen && (
        <p role="alert" className="text-sm text-error">
          {error}
        </p>
      )}

      <Dialog
        open={reprintConfirmOpen}
        onOpenChange={(next) => {
          if (!printing) setReprintConfirmOpen(next);
        }}
        trapFocus
        restoreFocus
        lockScroll
        closeOnEscape={!printing}
        closeOnOverlayClick={!printing}
      >
        <DialogOverlay />
        <DialogContent className="workbench-modal max-w-[440px]">
          <DialogHeader>
            <div>
              <DialogTitle>确认补打</DialogTitle>
              <DialogDescription>
                将再次发送到厂端打印机，可能重复出纸。单号 {ticket.ticketNo || ticketId}。
              </DialogDescription>
            </div>
          </DialogHeader>
          {error && (
            <DialogBody>
              <p role="alert" className="text-sm text-error">
                {error}
              </p>
            </DialogBody>
          )}
          <DialogFooter>
            <Button disabled={printing} onClick={() => setReprintConfirmOpen(false)}>
              取消
            </Button>
            <Button
              variant="primary"
              disabled={printing || !directReprint}
              aria-busy={printing}
              onClick={() => void print('reprint')}
            >
              {printing ? '正在提交…' : '确认补打'}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
