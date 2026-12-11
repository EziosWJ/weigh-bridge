import { useEffect, useRef, useState } from 'react';
import { workflowApi } from '@/api/weighing-workflow';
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
import { beijingTime } from '@/lib/weighing/query';
import { useWeighingStore } from '@/store/weighing-store';
import { printStatusLabels } from '@/types/weighing';

const MAX_REPRINTS = 5;

type Attempt = {
  id: number;
  attemptNo: number;
  intent: string;
  status: string;
  source: string;
  actorName: string;
  reason: string;
  scanVerified: boolean;
  initiatedAt: string;
  resolutionSource: string;
  closeReason: string;
};

/** 厂端操作员可据此识别手机端发起人、补打原因和扫码校验结果。 */
function AttemptOrigin({ attempt }: { attempt: Attempt }) {
  const source =
    attempt.source === 'mobile'
      ? '手机端'
      : attempt.source === 'mobile_history'
        ? '手机网页'
        : '厂端';
  const intent = attempt.intent === 'reprint' ? '补打' : '正常打印';
  const actor = attempt.actorName
    ? ` · ${attempt.source === 'mobile' || attempt.source === 'mobile_history' ? '司机' : '操作员'} ${attempt.actorName}`
    : '';
  const scanned = attempt.scanVerified ? ' · 已扫码' : '';
  const reason = attempt.reason ? ` · 原因：${attempt.reason}` : '';
  return (
    <p className="text-sm text-text-secondary">
      {source}
      {intent}
      {scanned}
      {actor}
      {reason} · {beijingTime(attempt.initiatedAt)}
    </p>
  );
}

/** 状态查询只读，补打由操作员单独发起。 */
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
  const [open, setOpen] = useState(false);
  const [error, setError] = useState('');
  const [printing, setPrinting] = useState(false);
  const [checking, setChecking] = useState(false);
  const [checkedAttempt, setCheckedAttempt] = useState<Attempt | null>(null);
  const [reprintConfirmOpen, setReprintConfirmOpen] = useState(false);

  const pending = !!data.pending;
  const unknown = ticket?.printStatus === 'unknown';
  const canOperate = canPrint && ticket?.status === 'valid';
  const unavailable = busy || printing || checking || (pending && data.pending?.operation !== 'print');
  const unprinted = ticket?.printStatus === 'unprinted';
  const canOfferReprint = canOperate && !pending && !unprinted && canReprint;
  const atLimit = (ticket?.reprintCount ?? 0) >= MAX_REPRINTS;
  const directReprint = canOfferReprint && !unknown && !atLimit;

  useEffect(() => {
    if (!unknown || !canOperate || open) return;
    const timer = window.setInterval(() => {
      void loadPreview(ticketId).catch(() => undefined);
    }, 2500);
    return () => window.clearInterval(timer);
  }, [unknown, canOperate, open, ticketId, loadPreview]);

  async function print(intent: 'initial' | 'reprint', overrideReason?: string) {
    setError('');
    setPrinting(true);
    try {
      await dispatch({
        type: 'startPrint',
        ticketId,
        intent,
        reason: intent === 'reprint' ? (overrideReason ?? '操作员直接补打') : '',
      });
      setOpen(false);
      setReprintConfirmOpen(false);
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : '打印发起失败');
    } finally {
      setPrinting(false);
    }
  }

  async function resolveUnknown(status: 'printed' | 'failed') {
    setError('');
    setPrinting(true);
    try {
      await dispatch({
        type: 'resolvePrint',
        ticketId,
        printed: status === 'printed',
        status,
        reason: status === 'printed' ? '操作员现场核实：已出纸' : '操作员现场核实：未出纸',
      });
      setOpen(false);
      setCheckedAttempt(null);
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : '核实打印结果失败');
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

  async function refresh() {
    setOpen(true);
    setError('');
    setChecking(true);
    setCheckedAttempt(null);
    try {
      await loadPreview(ticketId);
      const attempts = await workflowApi.get<Attempt[]>(`/tickets/${ticketId}/print-attempts`);
      const current = useWeighingStore.getState().data.tickets.find((item) => item.id === ticketId);
      setCheckedAttempt(
        attempts.find((attempt) => String(attempt.id) === current?.lastPrintAttemptId) ?? null,
      );
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : '查询打印结果失败');
    } finally {
      setChecking(false);
    }
  }

  if (!ticket) return null;
  const label = unprinted ? '打印本单' : '查看打印状态';
  const status = printStatusLabels[ticket.printStatus];

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-2">
        {canOperate && (
          <Button
            variant={unprinted ? 'primary' : 'secondary'}
            disabled={unavailable}
            aria-expanded={!unprinted ? open : undefined}
            onClick={() => {
              if (unprinted) {
                void print('initial');
                return;
              }
              void refresh();
            }}
          >
            {printing && unprinted ? '正在提交打印' : label}
          </Button>
        )}
        {directReprint && (
          <Button
            variant="secondary"
            disabled={unavailable}
            onClick={() => setReprintConfirmOpen(true)}
          >
            补打
          </Button>
        )}
        <span role="status" className="text-sm text-text-secondary">
          {printing ? '正在提交打印任务' : checking ? '正在查询打印结果' : status}
          {ticket.reprintCount > 0 && ` · 补打 ${ticket.reprintCount} 次`}
          {atLimit && ' · 已达补打上限'}
        </span>
      </div>
      {checkedAttempt && <AttemptOrigin attempt={checkedAttempt} />}
      {open && canOperate && (
        <div className="space-y-2 rounded-control border border-border p-3">
          {unknown && checkedAttempt ? (
            <>
              <p className="text-sm text-warning">请核对现场纸票与单号。未出纸时才能继续补打。</p>
              <div className="flex flex-wrap gap-2">
                <Button variant="secondary" disabled={unavailable} onClick={() => void resolveUnknown('printed')}>
                  已出纸
                </Button>
                <Button variant="danger" disabled={unavailable} onClick={() => void resolveUnknown('failed')}>
                  未出纸
                </Button>
              </div>
            </>
          ) : (
            <p className="text-sm text-text-secondary">
              {checking
                ? '正在查询厂端打印状态…'
                : unknown
                  ? '暂未查到可核实的打印尝试，请稍后重新查询。'
                  : `当前打印状态：${status}。需要再次出纸时请点击上方“补打”。`}
            </p>
          )}
          <Button variant="ghost" disabled={checking || printing} onClick={() => setOpen(false)}>
            收起
          </Button>
        </div>
      )}
      {error && (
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
                将再次发送到厂端打印机，可能重复出纸。请确认单号 {ticket.ticketNo || ticketId}。
              </DialogDescription>
            </div>
          </DialogHeader>
          <DialogBody>
            <p className="text-sm text-text-secondary">
              本次补打会记录操作员和系统原因，无需再填写补打原因。
            </p>
          </DialogBody>
          <DialogFooter>
            <Button disabled={printing} onClick={() => setReprintConfirmOpen(false)}>
              取消
            </Button>
            <Button
              variant="primary"
              disabled={printing || !directReprint}
              aria-busy={printing}
              onClick={() => void print('reprint', '操作员直接补打')}
            >
              {printing ? '正在提交…' : '确认补打'}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
