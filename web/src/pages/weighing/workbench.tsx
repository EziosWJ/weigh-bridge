import { useEffect, useRef, useState, type FormEvent } from 'react';
import { ChevronRight, CircleCheck, ClipboardCheck, FileText, Info, LoaderCircle, Scale, Truck, TriangleAlert, X } from 'lucide-react';
import { Link, useLocation, useNavigate, useSearchParams } from 'react-router-dom';
import { ContentCard } from '@/components/common/content-card';
import { SectionTabs } from '@/components/common/section-tabs';
import { PageHeader } from '@/components/common/page-header';
import { StatusTag } from '@/components/common/status-tag';
import { HelpHint } from '@/components/common/help-hint';
import { Button } from '@/components/ui/button';
import { toast } from '@/components/common/toast-store';
import { isApiError } from '@/lib/api-error';
import { Dialog, DialogOverlay, DialogContent, DialogHeader, DialogTitle, DialogClose, DialogBody, DialogFooter } from '@/components/ui/dialog';
import { Textarea } from '@/components/ui/textarea';
import { PlateInput } from './plate-input';
import { normalizePlate, plateError, provinces } from '@/lib/weighing/plate';
import { beijingDate, beijingTime } from '@/lib/weighing/query';
import { useWeighingStore } from '@/store/weighing-store';
import { useAuthStore } from '@/store/auth-store';
import { weighingApi } from '@/api/weighing';
import { workflowApi, task as taskView, type PlateCandidate, type WireMobileHold, type WireTask } from '@/api/weighing-workflow';
import type { ApiPageResult } from '@/types/api';
import { taskStatusLabels, type PlateEvidence, type NetAdjustmentInput, type NetAdjustmentsInput, type TaskInput, type TransportTask, type WeightValues, type WeighingCommand, type WeighingState, type TripCandidate, type TripCandidateResult, type TaskTripBasis, type TaskTripCloudStatus, type TripDeduction } from '@/types/weighing';
import { useTransportDirections } from '@/hooks/use-transport-directions';
import { sameWeighingReview } from '@/lib/weighing/review';
import { reasonWithOperator } from '@/lib/operator-reason';
import { formatWeight, formatWeightValue, weightValues } from '@/lib/weighing/weights';
import { BusinessDirectionControl, BusinessRequiredFields, BusinessSupplementaryFields } from './shared';
import { isAvailableParty, tripSupplierProblem } from './business-options';
import { WeighingReviewDialog, ReviewFact, type WeighingReviewValue } from './review-dialog';
import { DeviceCameraPanel, type CameraSize } from './camera-panel';
import { TicketPrintActions } from './ticket-print-actions';
import './workbench.css';

const normalizeLegacy = (value: string) => value.trim().toUpperCase();
const WAITING_WINDOW_MS = 24 * 60 * 60 * 1000;
const WAITING_FUTURE_SKEW_MS = 5 * 60 * 1000;
const WAITING_DISPLAY_LIMIT = 5;
const WAITING_REFRESH_MS = 60 * 1000;

interface WaitingReturnTask {
  id: string;
  plate: string;
  materialName: string;
  weight?: number;
  at: string;
}

function isWithinWaitingWindow(at: string, now: number) {
  const ts = Date.parse(at);
  if (!Number.isFinite(ts)) return false;
  const age = now - ts;
  return age <= WAITING_WINDOW_MS && age >= -WAITING_FUTURE_SKEW_MS;
}

const emptyTripBusinessFields: Partial<TaskInput> = {
  materialId: '', partyId: '', carrierId: '',
  contactName: '', contactPhone: '', driver: '', driverPhone: '', remark: '',
};
const sourceCameraNames = (item: PlateCandidate) => [...new Set(item.sourceEvents.map(source => source.cameraName).filter(Boolean))].join('、');
const clockTime = (value: string) => beijingTime(value).slice(11, 19);
const CLOUD_TRIP_UNAVAILABLE_HINT = '云端暂时无法查询。可继续本地称重；如本趟有云端流转单，请在云端恢复后核对并关联磅单。';

function tripCandidateDetails(candidate: TripCandidate) {
  return [
    candidate.registeredAt && Number.isFinite(Date.parse(candidate.registeredAt)) && !candidate.registeredAt.startsWith('0001')
      ? `登记 ${beijingTime(candidate.registeredAt)}` : '',
    candidate.contractNo?.trim() ? `合同 ${candidate.contractNo}` : '',
    candidate.driver?.trim() ? `司机 ${candidate.driver}` : '',
  ].filter(Boolean).join(' · ');
}

function reviewTitle(latest: WeighingState, taskId?: string) {
  const task = taskId ? latest.tasks.find(item => item.id === taskId) : undefined;
  const stage = task?.status === 'second' ? 'second' : 'first';
  const direction = task?.direction ?? latest.draft.direction;
  const kind = (direction === 'outbound') === (stage === 'first') ? '皮重' : '毛重';
  return `${stage === 'first' ? '首磅' : '回磅'}（${kind}）`;
}

function expectedWeights(records: TransportTask['records'], capture?: { weight: number }): WeightValues | undefined {
  const first = records.filter(record => record.stage === 'first').slice(-1)[0];
  if (!first || !capture) return undefined;
  try {
    return weightValues(first.kind === 'gross' ? first.weight : capture.weight, first.kind === 'tare' ? first.weight : capture.weight);
  } catch {
    return undefined;
  }
}

function mobileHoldActionLabel(action: string) {
  return action === 'second' ? '回磅' : '首磅';
}

function mobileHoldCountdown(hold: WireMobileHold, now: number, seenAt: number) {
  const elapsedSinceSeen = Math.max(0, Math.floor((now - seenAt) / 1000));
  if (hold.status === 'claimed') {
    const elapsed = Math.max(0, hold.claimElapsedSeconds || 0) + elapsedSinceSeen;
    return `厂端处理中 ${Math.floor(elapsed / 60)} 分 ${elapsed % 60} 秒`;
  }
  const remaining = Math.max(0, (hold.remainingSeconds || 0) - elapsedSinceSeen);
  return `剩余 ${Math.floor(remaining / 60)} 分 ${remaining % 60} 秒`;
}

export function WeighingWorkbenchPage() {
  const { ready, storageError, refresh } = useWeighingStore();
  if (!ready) return <><PageHeader title="称重工作台" /><p role="status">{storageError || '正在加载服务端资料与权限…'}</p>{storageError && <Button onClick={() => void refresh()}>重新加载</Button>}</>;
  return <WorkbenchContent />;
}

function WorkbenchContent() {
  const directionLabels = useTransportDirections();
  const navigate = useNavigate();
  const { data, dispatch, releaseOperation, storageError, syncNotice, capabilities, busy, device } = useWeighingStore();
  const userName = useAuthStore(state => state.user?.nickname || state.user?.username || '');
  const currentUser = useAuthStore(state => state.user);
  const plateInput = useRef<HTMLInputElement>(null);
  const [plateValidation, setPlateValidation] = useState('');
  const [lookupError, setLookupError] = useState('');
  const [captureError, setCaptureError] = useState('');
  const [businessOpen, setBusinessOpen] = useState(false);
  const [params, setSearchParams] = useSearchParams();
  const setParams = (next: Record<string, string>) => setSearchParams({ scale: capabilities?.localScaleCode || params.get('scale') || '', ...next });
  const location = useLocation();
  const linkedTask = data.tasks.find((task) => task.id === params.get('task'));
  const draftTask = data.tasks.find((task) => task.plate === normalizeLegacy(data.draft.plate) && (task.status === 'first' || task.status === 'second'));
  const [plate, setPlate] = useState(linkedTask?.plate ?? data.draft.plate);
  const [searchedPlate, setSearchedPlate] = useState(normalizeLegacy(linkedTask?.plate ?? (data.firstRequests[data.draftRequestId] && !draftTask ? '' : data.draftPlateEvidence?.confirmedPlate ?? '')));
  const [lookingUp, setLookingUp] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [reviewError, setReviewError] = useState('');
  const [cameraSize, setCameraSize] = useState<CameraSize>('standard');
  const [review, setReview] = useState<{ data: WeighingState; title: string; initialAdjustments?: NetAdjustmentsInput; tripBasis?: TaskTripBasis | null } | null>(null);
  const [tripResult, setTripResult] = useState<TripCandidateResult | null>(null);
  const [tripLoading, setTripLoading] = useState(false);
  const [tripSelectionError, setTripSelectionError] = useState('');
  const [cloudTripNotice, setCloudTripNotice] = useState('');
  const [tripBasis, setTripBasis] = useState<TaskTripBasis | null>(null);
  const [tripCloudStatus, setTripCloudStatus] = useState<TaskTripCloudStatus | null>(null);
  const [tripCloudLoading, setTripCloudLoading] = useState(false);
  const [completionOpen, setCompletionOpen] = useState(false);
  const [autoPrintTicket, setAutoPrintTicket] = useState('');
  const [autoPrintNotice, setAutoPrintNotice] = useState('');
  const [checkingAutoPrint, setCheckingAutoPrint] = useState(false);
  const [success, setSuccess] = useState<{ taskId: string; stage: 'first' | 'second' } | null>(null);
  const [mobileHold, setMobileHold] = useState<WireMobileHold | null>(null);
  const [holdNow, setHoldNow] = useState(() => Date.now());
  const [holdSeenAt, setHoldSeenAt] = useState(() => Date.now());
  const [releaseOpen, setReleaseOpen] = useState(false);
  const [releaseReason, setReleaseReason] = useState('');
  const [releasingHold, setReleasingHold] = useState(false);
  const initialAgentPlate = device?.plate?.at && !device.plate.at.startsWith('0001') && !device.plate.failed ? normalizePlate(device.plate.candidate) : '';
  const [recognition, setRecognition] = useState<{ scenePlate: string; candidate?: string } | null>(initialAgentPlate ? { scenePlate: '', candidate: initialAgentPlate } : null);
  const [recognitionHint, setRecognitionHint] = useState(initialAgentPlate ? `识别候选 ${initialAgentPlate}，请人工核对` : '');
  const observedAt = useRef(device?.plate?.at ?? '');
  const observedInitialized = useRef(!!device?.plate?.at && !device.plate.at.startsWith('0001'));
  const [offerManualSource, setOfferManualSource] = useState(false);
  const editing = useRef(!!linkedTask || Object.entries(data.draft).some(([key, value]) => key === 'direction' ? value !== 'inbound' : !!value));
  const [candidates, setCandidates] = useState<PlateCandidate[]>([]);
  const [tripMatches, setTripMatches] = useState<Record<string, TripCandidate[]>>({});
  const [manualMatch, setManualMatch] = useState<TripCandidate | null>(null);
  const [manualActiveTask, setManualActiveTask] = useState<TransportTask | null>(null);
  const [manualTaskTrip, setManualTaskTrip] = useState<TaskTripBasis | null>(null);
  const [manualActiveConflict, setManualActiveConflict] = useState(false);
  const [manualMatchCount, setManualMatchCount] = useState(0);
  const [manualBlocked, setManualBlocked] = useState<TripCandidate[]>([]);
  const [manualTotal, setManualTotal] = useState(0);
  const selectedCandidate = useRef<PlateCandidate | null>(null);
  const candidateOwner = useRef<'empty' | 'suggested' | 'manual' | 'confirmed'>(editing.current ? 'manual' : 'empty');
  const candidateEpoch = useRef(0);
  const [candidateCycle, setCandidateCycle] = useState(0);
  const located = !!searchedPlate && searchedPlate === normalizeLegacy(plate) && (!linkedTask || linkedTask.plate === searchedPlate);
  const selected = linkedTask ?? (located ? data.tasks.find((task) => task.plate === searchedPlate && (task.status === 'first' || task.status === 'second')) : undefined);
  const candidatePlates = [...new Set(candidates.map(item => item.plate))].slice(0, 5);
  const candidatePlatesKey = candidatePlates.join('|');
  const selectedTaskID = selected?.id;
  const hasCapture = !!data.capture;
  const reviewOpen = !!review;
  useEffect(() => {
    let cancelled = false;
    if (!candidatePlatesKey || selectedTaskID || located || hasCapture || reviewOpen) {
      setTripMatches({});
      return;
    }
    const timer = setTimeout(() => {
      void (async () => {
        const next: Record<string, TripCandidate[]> = {};
        let enabled = true;
        for (const plate of candidatePlatesKey.split('|')) {
          try {
            const result = await workflowApi.tripCandidates(plate);
            if (!result.enabled) { enabled = false; break; }
            next[plate] = result.candidates.filter(item => item.linkable);
          } catch {
            next[plate] = [];
          }
        }
        if (!cancelled) setTripMatches(enabled ? next : {});
      })();
    }, 300);
    return () => { cancelled = true; clearTimeout(timer); };
  }, [candidatePlatesKey, selectedTaskID, located, hasCapture, reviewOpen]);
  const manualPlate = normalizeLegacy(plate);
  const manualPlateKey = !selectedTaskID && !located && !hasCapture && !reviewOpen && manualPlate && !plateError(manualPlate) ? manualPlate : '';
  // 车牌选定后先判断是否存在未完成任务：有任务时只补充其已关联的流转单，
  // 不重新选择流转单；无任务时才查询云端候选，供确认车辆前判断。
  useEffect(() => {
    let cancelled = false;
    if (!manualPlateKey) {
      setManualActiveTask(null);
      setManualTaskTrip(null);
      setManualActiveConflict(false);
      setManualMatch(null);
      setManualMatchCount(0);
      setManualBlocked([]);
      setManualTotal(0);
      return;
    }
    setManualActiveTask(null);
    setManualTaskTrip(null);
    setManualActiveConflict(false);
    setManualMatch(null);
    setManualMatchCount(0);
    setManualBlocked([]);
    setManualTotal(0);
    const timer = setTimeout(() => {
      void (async () => {
        let active: TransportTask | undefined;
        let activeConflict = false;
        try {
          const wire = await workflowApi.active(manualPlateKey);
          if (wire) active = taskView(wire);
        } catch (error) {
          activeConflict = isApiError(error) && error.code === 400;
        }
        if (cancelled) return;
        if (active) {
          setManualActiveTask(active);
          try {
            const basis = await workflowApi.taskTripBasis(active.id);
            if (!cancelled) setManualTaskTrip(basis);
          } catch {
            if (!cancelled) setManualTaskTrip(null);
          }
          return;
        }
        if (activeConflict) {
          setManualActiveConflict(true);
          return;
        }
        try {
          const result = await workflowApi.tripCandidates(manualPlateKey);
          const linkable = result.candidates.filter(item => item.linkable);
          if (!cancelled) {
            setManualMatch(linkable.length === 1 ? linkable[0] : null);
            setManualMatchCount(linkable.length);
            setManualBlocked(result.candidates.filter(item => !item.linkable));
            setManualTotal(result.candidates.length);
          }
        } catch {
          if (!cancelled) { setManualMatch(null); setManualMatchCount(0); setManualBlocked([]); setManualTotal(0); }
        }
      })();
    }, 350);
    return () => { cancelled = true; clearTimeout(timer); };
  }, [manualPlateKey]);
  useEffect(() => {
    let cancelled = false;
    if (selected?.status !== 'second') {
      setTripBasis(null);
      setTripCloudStatus(null);
      setTripCloudLoading(false);
      return;
    }
    workflowApi.taskTripBasis(selected.id)
      .then(value => { if (!cancelled) setTripBasis(value); })
      .catch(() => { if (!cancelled) setTripBasis(null); });
    setTripCloudLoading(true);
    workflowApi.taskTripCloudStatus(selected.id)
      .then(value => { if (!cancelled) setTripCloudStatus(value); })
      .catch(() => { if (!cancelled) setTripCloudStatus(null); })
      .finally(() => { if (!cancelled) setTripCloudLoading(false); });
    return () => { cancelled = true; };
  }, [selected?.id, selected?.status]);
  const awaitingResult = !!data.pending;
  const firstRecord = selected?.records.filter((record) => record.stage === 'first').slice(-1)[0];
  const successfulTask = (success && data.tasks.find((task) => task.id === success.taskId)) || (selected?.status === 'completed' ? selected : undefined);
  const successfulStage = success?.stage ?? 'second';
  const ticket = successfulTask && data.tickets.find((item) => item.taskId === successfulTask.id && item.status === 'valid');
  const stage = selected?.status === 'second' ? 'second' : 'first';
  const direction = selected?.direction ?? data.draft.direction;
  const kind = (direction === 'outbound') === (stage === 'first') ? '皮重' : '毛重';
  const canWeigh = !success && !awaitingResult && located && (!selected || selected.status === 'first' || selected.status === 'second');
  const returnTo = `${location.pathname}${location.search}`;
  const material = data.materials.find(item => item.id === data.draft.materialId);
  const party = data.parties.find(item => item.id === data.draft.partyId);
  const taskInfo = successfulTask || selected;
  const inlineFirstRecord = taskInfo === selected ? firstRecord : taskInfo?.records.filter(record => record.stage === 'first').at(-1);
  const summaryPlate = taskInfo?.plate || data.draft.plate || plate;
  const summaryDirection = taskInfo?.direction ?? data.draft.direction;
  const summaryMaterial = (taskInfo ? [taskInfo.materialName, taskInfo.materialSpec] : [material?.name, material?.spec]).filter(Boolean).join(' · ') || '未选择';
  const summaryParty = taskInfo?.partyName || party?.name || '未选择';
  const businessPartyLabel = summaryDirection === 'inbound' ? '供货方' : '收货方';
  const selectedTrip = data.trip?.candidate;
  const canUseParty = !!party && isAvailableParty(party)
    && party.roles.includes(direction === 'inbound' ? 'supplier' : 'customer')
    && (!selectedTrip || (!tripSupplierProblem(party) && party.code === selectedTrip.partyCode));
  const missingFields = !selected && located && !awaitingResult ? [
    !material?.enabled ? '物料' : '',
    !canUseParty ? businessPartyLabel : '',
  ].filter(Boolean) as string[] : [];
  const needsDayVerification = !!selected?.crossDayDoubt;
  const mobileHoldBlock = mobileHold?.active ? '手机端正在占用称重台，请等待释放或由主管强制释放' : '';
  const conditionIssue = !capabilities?.permissionCodes.includes('weighing:confirm') ? '当前账号没有称重确认权限' : data.owner === 'other' ? '现场正在由其他会话占用，请操作员接管' : mobileHoldBlock ? mobileHoldBlock : !data.config.online ? 'Agent 离线或重量数据已过期' : data.config.deviceError ? '设备异常，请恢复后重新采集' : !data.config.stable ? '重量未稳定，请等待设备稳定' : !Number.isFinite(data.config.weight) || data.config.weight <= 0 ? '等待有效上磅重量' : '';
  const shouldVerifyDay = !conditionIssue && needsDayVerification;
  const businessBlocked = !capabilities?.permissionCodes.includes('weighing:confirm') ? '当前账号没有称重确认权限' : data.owner === 'other' ? '现场正在由其他会话占用，请操作员接管' : mobileHoldBlock ? mobileHoldBlock : needsDayVerification ? '请先核实跨天运输，再继续称重' : '';
  const confirmedRecord = !awaitingResult ? successfulTask?.records.filter(record => record.stage === successfulStage).slice(-1)[0] : undefined;
  const firstCompletion = successfulStage === 'first' && confirmedRecord ? confirmedRecord : undefined;
  const sampleReady = data.sampleReady && data.capture?.plate === summaryPlate;
  const frozenCapture = !confirmedRecord && sampleReady ? data.capture : undefined;
  const shownWeight = confirmedRecord?.weight ?? frozenCapture?.weight ?? data.config.weight;
  const displayStage = data.pending?.stage ?? (successfulTask ? successfulStage : stage);
  const displayKind = confirmedRecord ? (confirmedRecord.kind === 'gross' ? '毛重' : '皮重') : (summaryDirection === 'outbound') === (displayStage === 'first') ? '皮重' : '毛重';
  const hasWeighingContext = located || !!taskInfo || awaitingResult;
  const blocked = businessBlocked || (!sampleReady ? conditionIssue || device?.captureBlockedReason : '') || '';
  const candidateBlocked = useRef(false);
  candidateBlocked.current = !!selected || located || !!data.capture || !!review || !!success || awaitingResult || lookingUp || submitting || businessOpen || data.owner === 'other';
  const candidateConflict = new Set(candidates.map(item => item.plate)).size > 1;
  const exactMatchPlate = candidatePlates.find(item => tripMatches[item]?.length === 1) ?? '';
  // 候选标签已在车牌输入后列出，冲突时提示选择即可，不再重复选中的候选文字。
  const candidateNotice = candidateConflict && !located ? '存在多个候选，请核对后选择' : recognitionHint.startsWith('已选择 ') ? '' : recognitionHint;
  const scaleCode = capabilities?.localScaleCode || params.get('scale') || '';
  const canConfirm = !!capabilities?.permissionCodes.includes('weighing:confirm');
  const canRead = !!capabilities?.permissionCodes.includes('weighing:read');
  const canForceRelease = !!mobileHold?.canForceRelease && !!capabilities?.permissionCodes.includes('weighing:takeover');

  useEffect(() => {
    if (!scaleCode) return;
    let stopped = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const loop = async () => {
      try {
        const hold = await workflowApi.mobileHold(scaleCode);
        if (!stopped) {
          setMobileHold(hold?.active ? hold : null);
          setHoldSeenAt(Date.now());
        }
      } catch {
        // A cloud outage must not stop local weighing; the server also fails
        // open for the same reason. Hide the banner instead of blocking.
        if (!stopped) setMobileHold(null);
      }
      if (!stopped) timer = setTimeout(loop, 2000);
    };
    void loop();
    return () => { stopped = true; if (timer) clearTimeout(timer); };
  }, [scaleCode]);

  useEffect(() => {
    if (!mobileHold?.active) return;
    setHoldNow(Date.now());
    const timer = setInterval(() => setHoldNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [mobileHold?.active, mobileHold?.id, mobileHold?.status]);

  // The mobile reservation is the priority. A workbench that is merely open
  // (or has only recognised a plate) must not keep the operation right.
  useEffect(() => {
    if (!mobileHold?.active || data.owner !== 'self' || busy) return;
    if (data.pending || data.capture || data.sampleReady) return;
    void releaseOperation().catch(() => {
      // The mobile scanner also has a takeover fallback; leave the banner.
    });
  }, [mobileHold?.active, mobileHold?.id, data.owner, data.pending, data.capture, data.sampleReady, busy, releaseOperation]);

  const releaseMobileHoldNow = async () => {
    if (!mobileHold || releasingHold) return;
    const reason = releaseReason.trim();
    if (reason.length < 2) { toast.error({ title: '请填写强制释放原因' }); return; }
    setReleasingHold(true);
    try {
      const result = await workflowApi.releaseMobileHold(scaleCode, reason, userName);
      if (result?.warning) {
        toast.warning({ title: result.message || '称重台已释放', description: result.warning, duration: 6500 });
      } else {
        toast.success({ title: result?.message || '已强制释放手机端占用' });
      }
      setReleaseOpen(false);
      setReleaseReason('');
      setMobileHold(null);
    } catch (error) {
      toast.error({ title: '强制释放失败', description: error instanceof Error ? error.message : '请稍后重试' });
    } finally {
      setReleasingHold(false);
    }
  };
  const [remoteWaiting, setRemoteWaiting] = useState<WaitingReturnTask[]>([]);
  const [waitingNow, setWaitingNow] = useState(() => Date.now());
  const canRegisterTemporaryParty = !!capabilities?.masterSyncBound && !tripLoading
    && capabilities.permissionCodes.includes('weighing:temporary-party:write')
    && capabilities.sites.some(site => site.code === capabilities.localSiteCode && site.enabled === 1 && site.canOperate);
  const liveVisible = !!confirmedRecord || !!frozenCapture || (!!device && data.config.online && !data.config.deviceError);
  const formattedWeight = liveVisible && Number.isFinite(shownWeight) ? formatWeightValue(shownWeight) : '';
  const weightDotIndex = formattedWeight.indexOf('.');
  const weightInteger = weightDotIndex >= 0 ? formattedWeight.slice(0, weightDotIndex) : formattedWeight;
  const weightFraction = weightDotIndex >= 0 ? formattedWeight.slice(weightDotIndex) : '';
  const instrumentTone = confirmedRecord ? 'success' : frozenCapture ? 'info' : !data.config.online ? 'warning' : data.config.deviceError ? 'error' : data.config.stable ? 'success' : 'warning';
  const instrumentStatusText = confirmedRecord ? '已确认' : frozenCapture ? '已采集' : !data.config.online ? '设备离线' : data.config.deviceError ? '设备异常' : data.config.stable ? '稳定' : '未稳定';
  const recognizedPlateMap = new Map<string, { candidate: PlateCandidate | null; recognizedAtMs: number }>();
  for (const item of candidates) {
    const key = normalizeLegacy(item.plate);
    if (!key) continue;
    const recognizedAtMs = Date.parse(item.lastReceivedAt) || 0;
    const existing = recognizedPlateMap.get(key);
    if (!existing || recognizedAtMs >= existing.recognizedAtMs) {
      recognizedPlateMap.set(key, { candidate: item, recognizedAtMs });
    }
  }
  if (recognition?.candidate) {
    const key = normalizeLegacy(recognition.candidate);
    if (key && !recognizedPlateMap.has(key)) {
      const parsedAt = device?.plate?.at && !device.plate.at.startsWith('0001') ? Date.parse(device.plate.at) : NaN;
      recognizedPlateMap.set(key, { candidate: null, recognizedAtMs: Number.isFinite(parsedAt) ? parsedAt : 0 });
    }
  }
  const nonWaitingLocalIds = new Set(data.tasks.filter(item => item.status !== 'second').map(item => item.id));
  const localWaitingTasks: WaitingReturnTask[] = data.tasks.filter(item => item.status === 'second').map(item => {
    const first = item.records.filter(r => r.stage === 'first').at(-1);
    return { id: item.id, plate: item.plate, materialName: item.materialName || '', weight: first?.weight, at: first?.at || item.createdAt };
  });
  const waitingMap = new Map<string, WaitingReturnTask>();
  for (const item of remoteWaiting) {
    if (!nonWaitingLocalIds.has(item.id)) waitingMap.set(item.id, item);
  }
  for (const item of localWaitingTasks) waitingMap.set(item.id, item);
  const validWaitingTasks = [...waitingMap.values()]
    .filter(item => isWithinWaitingWindow(item.at, waitingNow))
    .map(item => {
      const match = recognizedPlateMap.get(normalizeLegacy(item.plate));
      return {
        ...item,
        recognized: !!match,
        recognizedAtMs: match?.recognizedAtMs ?? 0,
        matchedCandidate: match?.candidate ?? null,
      };
    })
    .sort((a, b) => {
      if (a.recognized !== b.recognized) return a.recognized ? -1 : 1;
      if (a.recognized && b.recognized && b.recognizedAtMs !== a.recognizedAtMs) {
        return b.recognizedAtMs - a.recognizedAtMs;
      }
      return Date.parse(b.at) - Date.parse(a.at);
    });
  const recognizedWaitingCount = validWaitingTasks.filter(item => item.recognized).length;
  const waitingReturnTasks = validWaitingTasks.slice(0, Math.max(WAITING_DISPLAY_LIMIT, recognizedWaitingCount));
  const waitingReturnTotal = validWaitingTasks.length;
  const showIdleQueue = !located && !taskInfo && !awaitingResult;
  useEffect(() => {
    if (!showIdleQueue) return;
    setWaitingNow(Date.now());
    const timer = setInterval(() => setWaitingNow(Date.now()), WAITING_REFRESH_MS);
    return () => clearInterval(timer);
  }, [showIdleQueue]);
  useEffect(() => {
    if (!showIdleQueue || !canRead) return;
    let cancelled = false;
    void workflowApi.get<ApiPageResult<WireTask>>('/tasks?status=awaiting_second&page=1&pageSize=100')
      .then(page => {
        if (cancelled || !Array.isArray(page?.records)) return;
        const items = page.records.map(row => {
          const first = row.records?.filter(r => r.stage === 'first').at(-1);
          const parsedWeight = first ? Number(first.weight) : row.firstWeight != null && row.firstWeight !== '' ? Number(row.firstWeight) : undefined;
          return {
            id: String(row.id),
            plate: row.business?.plate || '',
            materialName: row.business?.materialName || '',
            weight: parsedWeight !== undefined && Number.isFinite(parsedWeight) ? parsedWeight : undefined,
            at: first?.confirmedAt || first?.capturedAt || row.createTime || '',
          };
        }).filter(item => item.plate);
        setRemoteWaiting(items);
        setWaitingNow(Date.now());
      })
      .catch(() => { /* 待回磅快捷列表读取失败不阻塞正常称重 */ });
    return () => { cancelled = true; };
  }, [showIdleQueue, canRead, data.tasks.length]);

  const frozenDeviceNotice = frozenCapture && !data.config.online ? '设备离线，仍可核对本次采集'
    : frozenCapture && data.config.deviceError ? '设备异常，仍可核对本次采集' : '';

  // 快照保留冻结称重与图片；操作会话失效或资料变更后仍可查看原核对内容。
  const reviewTask = review && selected ? review.data.tasks.find(task => task.id === selected.id) ?? selected : undefined;
  const reviewCapture = review?.data.capture;
  const reviewSecond = reviewTask?.status === 'second';
  const reviewDirection = reviewTask?.direction ?? review?.data.draft.direction ?? data.draft.direction;
  const reviewKind = (reviewDirection === 'outbound') === (!reviewSecond) ? '皮重' : '毛重';
  const reviewFirstRecord = reviewTask?.records.filter(record => record.stage === 'first').slice(-1)[0];
  const reviewExpected = reviewSecond ? expectedWeights(reviewTask?.records ?? [], reviewCapture) : undefined;
  const reviewValue: WeighingReviewValue | undefined = review ? {
    plate: reviewTask?.plate || data.draft.plate || plate,
    direction: directionLabels[reviewDirection],
    material: (reviewTask ? [reviewTask.materialName, reviewTask.materialSpec] : [material?.name, material?.spec]).filter(Boolean).join(' · ') || '未选择',
    partyLabel: reviewDirection === 'inbound' ? '供货方' : '收货方',
    party: (reviewTask ? reviewTask.partyName : party?.name) || '未选择',
    weight: reviewCapture?.weight ?? 0,
    kind: reviewKind,
    capture: reviewCapture,
    firstWeight: reviewFirstRecord ? `${reviewFirstRecord.kind === 'gross' ? '毛重' : '皮重'} ${formatWeight(reviewFirstRecord.weight)} · ${beijingTime(reviewFirstRecord.at)}` : undefined,
    original: reviewSecond ? reviewExpected : undefined,
    expected: reviewExpected,
    tripBasis: review.tripBasis ?? undefined,
    supplementary: [
      { label: '流转单', value: reviewTask ? '' : review.data.trip?.tripNo ?? '' },
      { label: '承运方', value: reviewTask ? reviewTask.carrierName ?? '' : data.parties.find(item => item.id === data.draft.carrierId)?.name ?? '' },
      { label: '本趟联系人', value: [reviewTask ? reviewTask.contactName : data.draft.contactName, reviewTask ? reviewTask.contactPhone : data.draft.contactPhone].filter(Boolean).join(' / ') },
      { label: '司机', value: [reviewTask ? reviewTask.driver : data.draft.driver, reviewTask ? reviewTask.driverPhone : data.draft.driverPhone].filter(Boolean).join(' / ') },
      { label: '备注', value: reviewTask?.remark ?? data.draft.remark },
    ].filter(item => item.value),
  } : undefined;
  const reviewInvalidReason = !review || submitting
    ? ''
    : !sameWeighingReview(review.data, data, selected?.id) || !canWeigh || !!businessBlocked || !sampleReady
      ? syncNotice || businessBlocked || '核对资料或采集结果已变更，请返回重新核对。'
      : '';

  useEffect(() => {
    if (!scaleCode || !canConfirm) return;
    let stopped = false;
    const epochRef = candidateEpoch;
    let cursor: string | undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let request: AbortController | undefined;
    let epoch = candidateEpoch.current;
    const reset = () => { cursor = undefined; epoch = ++candidateEpoch.current; };
    const visibility = () => { if (document.visibilityState === 'visible') reset(); else ++candidateEpoch.current; };
    document.addEventListener('visibilitychange', visibility);
    const poll = async () => {
      if (stopped) return;
      if (document.visibilityState === 'visible') {
        const requestEpoch = epoch;
        request = new AbortController();
        const timeout = setTimeout(() => request?.abort(), 5000);
        try {
          const page = await workflowApi.plateCandidates(scaleCode, cursor, request.signal);
          if (stopped || requestEpoch !== candidateEpoch.current) return;
          if (!Array.isArray(page.items) || typeof page.nextCursor !== 'string' || typeof page.serverTime !== 'string') throw new Error('识别候选响应无效');
          const initial = cursor === undefined;
          cursor = page.nextCursor;
          setCandidates(previous => {
            // 同一车牌只保留最近接收的候选项，避免分页或新批次重复占位。
            const combined = new Map(previous.map(item => [item.plate, item]));
            for (const item of page.items) {
              const existing = combined.get(item.plate);
              if (!existing || Date.parse(item.lastReceivedAt) >= Date.parse(existing.lastReceivedAt)) combined.set(item.plate, item);
            }
            return [...combined.values()].filter(item => Date.parse(item.expiresAt) > Date.parse(page.serverTime)).sort((a, b) => Date.parse(b.lastReceivedAt) - Date.parse(a.lastReceivedAt)).slice(0, 5);
          });
          if (page.items.length > 0) setWaitingNow(Date.now());
          if (!initial && page.items.length && !candidateBlocked.current && !useWeighingStore.getState().busy) {
            const candidate = page.items[page.items.length - 1];
            if (candidateOwner.current === 'suggested' && selectedCandidate.current?.plate === candidate.plate) {
              selectedCandidate.current = candidate;
              setRecognitionHint(`识别候选 ${candidate.plate} · ${sourceCameraNames(candidate)} · ${clockTime(candidate.sourceEvents.at(-1)?.recognizedAt ?? candidate.lastReceivedAt)} · 待人工核对`);
            } else if (candidateOwner.current === 'empty' && document.activeElement !== plateInput.current) {
              if (stopped || requestEpoch !== candidateEpoch.current || candidateBlocked.current || useWeighingStore.getState().busy || candidateOwner.current !== 'empty' || document.activeElement === plateInput.current) return;
              candidateOwner.current = 'suggested'; selectedCandidate.current = candidate; editing.current = true;
              setPlate(candidate.plate);
              setRecognitionHint(`识别候选 ${candidate.plate} · ${sourceCameraNames(candidate)} · ${clockTime(candidate.sourceEvents.at(-1)?.recognizedAt ?? candidate.lastReceivedAt)} · 待人工核对`);
            }
          }
        } catch { /* Manual entry remains available; calibrate on reconnect. */ cursor = undefined; }
        finally { clearTimeout(timeout); request = undefined; if (!stopped) timer = setTimeout(poll, 2000); }
        return;
      }
      if (!stopped) timer = setTimeout(poll, 2000);
    };
    void poll();
    return () => { stopped = true; ++epochRef.current; request?.abort(); if (timer) clearTimeout(timer); document.removeEventListener('visibilitychange', visibility); };
  }, [scaleCode, canConfirm, candidateCycle]);
  useEffect(() => {
    const resume = (event: MessageEvent) => {
      if (event.origin !== window.location.origin || event.data?.type !== 'weighbridge-locate-task') return;
      if (success?.taskId === event.data.taskId) { setSuccess(null); setRecognition(null); setRecognitionHint(''); }
    };
    window.addEventListener('message', resume);
    return () => window.removeEventListener('message', resume);
  }, [success]);

  async function run(command: WeighingCommand, errorTitle: string | null = '操作失败') {
    try {
      await dispatch(command);
      return true;
    } catch (error) {
      const text = error instanceof Error ? error.message : '操作未完成，请核对输入和设备状态';
      if (errorTitle) toast.error({ title: errorTitle, description: text, duration: 5000 });
      return false;
    }
  }

  function warn(title: string, description?: string) {
    toast.warning({ title, description, duration: 4500 });
  }

  function patchDraft(patch: Partial<TaskInput>) {
    const hadCapture = !!useWeighingStore.getState().data.capture;
    void run({ type: 'draft', patch }).then(ok => {
      if (ok && hadCapture && patch.direction) toast.warning({ title: '运输方向已变更', description: '已采集重量已失效，请重新采集后确认。' });
    });
  }

  async function patchReview(patch: Partial<TaskInput>) {
    if (!await run({ type: 'draft', patch })) return;
    setReview(current => current ? { ...current, data: useWeighingStore.getState().data } : current);
  }

  function adjustmentsFromBasis(basis: TaskTripBasis | null): NetAdjustmentsInput {
    const items = (basis?.deductions ?? []).map((item: TripDeduction) => {
      const rateBp = item.rateBp ?? 0;
      const amount = item.amountMilliTonne / 1000;
      if (item.mode === 'amount' && amount <= 0) return null;
      if (item.mode === 'percent' && rateBp <= 0) return null;
      return {
        mode: item.mode,
        amount: item.mode === 'amount' ? amount : 0,
        rateBp: item.mode === 'percent' ? rateBp : 0,
        category: item.categoryCode,
        remark: item.explanation || `云端${item.categoryName}`,
      } satisfies NetAdjustmentInput;
    }).filter(Boolean) as NetAdjustmentInput[];
    return items;
  }

  async function chooseTrip(candidate: TripCandidate) {
    setTripSelectionError('');
    const current = useWeighingStore.getState().data;
    const party = current.parties.find(item => item.code === candidate.partyCode);
    const problem = tripSupplierProblem(party);
    const material = current.materials.find(item => item.enabled && item.code === candidate.materialCode);
    if (problem || !party) {
      setTripSelectionError(`${candidate.tripNo} 暂无法关联。 ${problem}`);
      return;
    }
    if (!material) {
      setTripSelectionError(`${candidate.tripNo} 暂无法关联。物料 ${candidate.materialName || candidate.materialCode} 未同步或已停用，请核对基础资料。`);
      return;
    }
    if (!await run({ type: 'draft', patch: {
      direction: 'inbound', materialId: material.id, partyId: party.id,
      driver: candidate.driver ?? '', driverPhone: candidate.driverPhone ?? '',
      contactName: '', contactPhone: '',
    } })) return;
    if (!await run({ type: 'selectTrip', trip: { tripNo: candidate.tripNo, version: candidate.version, candidate } })) return;
    toast.success({ title: '已选择流转单', description: `${candidate.tripNo} · ${candidate.materialName} · ${candidate.partyName}` });
  }

  async function refreshTripCloudStatus(taskId: string | number) {
    setTripCloudLoading(true);
    try {
      setTripCloudStatus(await workflowApi.taskTripCloudStatus(taskId));
    } catch {
      setTripCloudStatus(null);
    } finally {
      setTripCloudLoading(false);
    }
  }

  async function lookup(event: FormEvent) {
    event.preventDefault();
    if (lookingUp) return;
    setLookupError('');
    const normalized = normalizeLegacy(plate);
    const legacy = data.tasks.some(task => task.plate === normalized) || data.tickets.some(ticket => ticket.plate === normalized);
    const invalid = legacy ? '' : plateError(normalized);
    if (invalid) {
      setPlateValidation(invalid);
      if (provinces.includes(normalized[0])) plateInput.current?.focus();
      else document.getElementById('workbench-plate-province')?.focus();
      return;
    }
    setPlateValidation('');
    if (data.pending) {
      warn('上次提交结果待核实', '请先查询原结果，避免重复称重或出单。');
      return;
    }
    candidateBlocked.current = true;
    setRecognitionHint('');
    setTripSelectionError('');
    setCloudTripNotice('');
    setLookingUp(true);
    try {
      let existing;
      try {
        existing = await useWeighingStore.getState().locate(normalized);
      } catch (error) {
        setLookupError(error instanceof Error ? error.message : '查找运输任务失败，请重试。');
        return;
      }
      setPlate(normalized); setSuccess(null); setReview(null); setCaptureError('');
      if (data.firstRequests[data.draftRequestId] && !existing && !await run({ type: 'clearDraft' }, '车牌核对失败')) return;
      if (!await run({ type: 'draft', patch: { plate: normalized, ...emptyTripBusinessFields } }, '车牌核对失败')) return;
      const chosen = selectedCandidate.current;
      const evidence: PlateEvidence = chosen ? { source: 'server', candidate: chosen.plate, confirmedPlate: normalized, at: new Date().toISOString(), corrected: chosen.plate !== normalized, sourceEventRecordIds: chosen.sourceEvents.map(source => source.eventRecordId) } : { source: recognition?.candidate ? 'agent' : 'manual', scenePlate: recognition?.scenePlate, candidate: recognition?.candidate, confirmedPlate: normalized, at: new Date().toISOString() };
      if (!await run({ type: 'verifyPlate', evidence }, chosen ? null : '车牌核对失败')) {
        if (!chosen || !await run({ type: 'verifyPlate', evidence: { source: 'manual', confirmedPlate: normalized, at: new Date().toISOString() } })) return;
        selectedCandidate.current = null;
        setRecognitionHint('识别来源不可用，已按人工核对车牌办理。');
      }
      setSearchedPlate(normalized); editing.current = true; candidateOwner.current = 'confirmed';
      if (existing) {
        setTripResult(null); setTripBasis(null);
        void run({ type: 'selectTrip', trip: null });
        setParams({ task: existing.id });
        toast.success({ title: '已定位未完成任务', description: `${existing.taskNo ?? existing.id} · ${taskStatusLabels[existing.status]}，继续本趟办理。` });
      } else {
        setParams({});
        setTripResult(null); setTripBasis(null);
        void run({ type: 'selectTrip', trip: null });
        setTripLoading(true);
        try {
          const result = await workflowApi.tripCandidates(normalized);
          const linkable = result.candidates.filter(item => item.linkable);
          setTripMatches(current => ({ ...current, [normalized]: linkable }));
          if (linkable.length === 1) {
            await chooseTrip(linkable[0]);
            setTripResult(null);
            setRecognitionHint('');
          } else if (linkable.length > 1) {
            setTripResult(result);
          } else {
            if (result.candidates.length > 0) {
              setTripResult(result);
            } else {
              setTripResult(null);
              setRecognitionHint('');
              setCloudTripNotice(result.available ? '' : CLOUD_TRIP_UNAVAILABLE_HINT);
            }
          }
        } catch {
          setTripResult(null);
          setRecognitionHint('');
          setCloudTripNotice(CLOUD_TRIP_UNAVAILABLE_HINT);
        } finally {
          setTripLoading(false);
        }
      }
    } finally {
      setLookingUp(false);
    }
  }

  async function openReview() {
    const latest = useWeighingStore.getState().data;
    if (!latest.capture) return;
    let basis = tripBasis;
    if (selected?.status === 'second') {
      try {
        // 回磅前重新读取云端流转单，纳入首磅后化验录入的水分扣减。
        basis = await workflowApi.taskTripBasis(selected.id);
        setTripBasis(basis);
      } catch {
        basis = tripBasis;
      }
    }
    setBusinessOpen(false);
    setReview({
      data: latest,
      title: reviewTitle(latest, selected?.id),
      initialAdjustments: selected?.status === 'second' ? adjustmentsFromBasis(basis) : [],
      tripBasis: selected?.status === 'second' ? basis : null,
    });
  }

  async function capture(repeat = false) {
    setCaptureError('');
    try {
      await dispatch({
        type: 'capture',
        taskId: selected?.id,
        plate: summaryPlate,
        plateEvidence: data.draftPlateEvidence?.confirmedPlate === summaryPlate ? data.draftPlateEvidence : { source: 'manual', confirmedPlate: summaryPlate, at: new Date().toISOString() },
      });
    } catch (error) {
      setCaptureError(error instanceof Error ? error.message : repeat ? '重新采集失败' : '采集失败');
      if (data.draftPlateEvidence?.source === 'server') {
        setOfferManualSource(true);
        setRecognitionHint('请重新核对车牌或改为人工来源。');
      }
      return;
    }
    await openReview();
  }

  function recapture() {
    setReview(null);
    setReviewError('');
    void capture(true);
  }

  async function confirm(reviewed: WeighingState, netAdjustments?: NetAdjustmentsInput) {
    if (!sameWeighingReview(reviewed, useWeighingStore.getState().data, selected?.id)) {
      setReview(null);
      setReviewError('');
      warn('核对内容已变化', '请返回核对当前资料后再提交。');
      return;
    }
    const checked = true;
    const command: WeighingCommand = selected
      ? { type: 'confirm', taskId: selected.id, stage, checked, netAdjustments }
      : { type: 'firstWeigh', input: data.draft, checked, requestId: data.draftRequestId };
    setReviewError('');
    setSubmitting(true);
    try {
      await dispatch(command, reviewed);
    } catch (error) {
      const text = error instanceof Error ? error.message : '称重保存失败，请核对输入和设备状态';
      const pending = useWeighingStore.getState().data.pending;
      if (pending) {
        // A network/server failure can leave the request in an unknown state.
        // Close the review so the operator can reach "查询原结果" instead of
        // retrying a submission that the store will reject as pending.
        setReview(null);
        setReviewError('');
        toast.warning({ title: '提交结果待核实', description: '保存结果未知，请先查询原结果，避免重复称重或出单。', duration: 6000 });
        return;
      }
      setReviewError(text);
      toast.error({ title: '称重保存失败', description: text, duration: 5000 });
      return;
    } finally {
      setSubmitting(false);
    }
    const next = useWeighingStore.getState().data;
    const taskId = selected?.id ?? next.firstRequests[data.draftRequestId];
    setReview(null);
    setReviewError('');
    if (taskId) setParams({ task: taskId });
    if (next.pending) {
      toast.warning({ title: '提交结果待核实', description: '请求已发出但结果未知，请先查询原结果，避免重复称重或出单。', duration: 6000 });
    } else if (taskId) {
      setSuccess({ taskId, stage }); setRecognition(null); setRecognitionHint(''); setCloudTripNotice('');
      setCheckingAutoPrint(stage === 'second'); setCompletionOpen(true);
      setAutoPrintTicket(''); setAutoPrintNotice('');
      if (stage === 'second') {
        try {
          const settings = await weighingApi.capabilities();
          const currentTicket = useWeighingStore.getState().data.tickets.find(item => item.taskId === taskId && item.status === 'valid');
          if (settings.autoPrintEnabled && currentTicket?.printStatus === 'unprinted') setAutoPrintTicket(currentTicket.id);
        } catch {
          setAutoPrintNotice('自动打印配置读取失败，请手动打印。');
        } finally { setCheckingAutoPrint(false); }
      }

      const savedTicket = next.tickets.find(item => item.taskId === taskId && item.status === 'valid');
      toast.success({
        title: stage === 'first' ? '首磅已保存' : '回磅已保存',
        description: savedTicket ? `已出单，最终净重 ${formatWeight(savedTicket.net)}。` : '首次称重已保存，装卸完成后按车牌办理回磅。',
      });
    } else {
      toast.success('称重已提交');
    }
  }

  async function resolve() {
    const pending = data.pending;
    if (!pending) return;
    try {
      await dispatch({ type: 'resolveSubmission' });
    } catch (error) {
      const text = error instanceof Error ? error.message : '请稍后重试';
      toast.error({ title: '查询原结果失败', description: `${text}；不要新建请求重复办理。`, duration: 5000 });
      return;
    }
    const next = useWeighingStore.getState().data;
    const resolved = useWeighingStore.getState().lastResolution;
    const taskId = resolved?.taskId || pending.taskId || (pending.requestId ? next.firstRequests[pending.requestId] : '');
    if (pending.operation) {
      toast.success({ title: '已查询原结果', description: resolved?.committed ? '沿用原提交结果，无需重复办理。' : '未查到成功结果，请按页面指引继续。' });
      const current = (pending.operation === 'print' || (pending.operation === 'reopen' && resolved?.committed)) ? next.tickets.find(ticket => ticket.taskId === taskId && ticket.status === 'valid') : undefined;
      navigate(current ? `/weighing/tickets/${encodeURIComponent(current.id)}` : `/weighing/tasks/${encodeURIComponent(taskId)}`);
      return;
    }
    if (resolved?.committed && taskId) {
      setParams({ task: taskId });
      setSuccess({ taskId, stage: pending.stage });
      setAutoPrintTicket(''); setAutoPrintNotice(''); setCompletionOpen(true);
      toast.success({ title: '已查询到原成功结果', description: '沿用原记录，无需重复提交。' });
    } else {
      setSuccess(null);
      toast.warning({ title: '原提交未成功', description: '草稿已保留，请重新采集并核对后提交。', duration: 5500 });
    }
  }

  async function retry() {
    const pending = data.pending;
    if (!pending || !await run({ type: 'retrySubmission' }, '重试失败')) return;
    const result = useWeighingStore.getState().lastResolution;
    if (!result?.committed || !result.taskId) {
      toast.warning({ title: '仍未确认成功', description: '请勿重复提交，按页面提示继续核实原请求。', duration: 5500 });
      return;
    }
    if (pending.operation) {
      toast.success({ title: '已按原请求恢复', description: '沿用服务端记录，无需重复办理。' });
      navigate(pending.operation === 'print' ? `/weighing/tickets/${useWeighingStore.getState().data.tickets.find(t => t.taskId === result.taskId && t.status === 'valid')?.id}` : `/weighing/tasks/${result.taskId}`);
      return;
    }
    setParams({ task: result.taskId }); setSuccess({ taskId: result.taskId, stage: pending.stage }); setAutoPrintTicket(''); setAutoPrintNotice(''); setCompletionOpen(true);
    toast.success({ title: '已按原请求恢复', description: '沿用服务端记录，无需重复称重。' });
  }

  async function nextVehicle() {
    if (!await run({ type: 'clearDraft' }, '结束当前车辆失败')) return;
    ++candidateEpoch.current; setCandidateCycle(value => value + 1); setCandidates([]); selectedCandidate.current = null; candidateOwner.current = 'empty';
    observedAt.current = useWeighingStore.getState().device?.plate?.at ?? '';
    setRecognition(null); setRecognitionHint(''); setCloudTripNotice(''); setOfferManualSource(false); editing.current = false;
    setParams({}); setPlate(''); setSearchedPlate(''); setSuccess(null); setCompletionOpen(false); setAutoPrintTicket(''); setAutoPrintNotice('');
    toast.success('已结束当前车辆，可继续办理下一辆。');
  }

  async function changePlate(value: string) {
    setPlateValidation('');
    setLookupError('');
    setCaptureError('');
    candidateOwner.current = 'manual';
    editing.current = true; setSearchedPlate('');
    setPlate(value); setParams({}); setSuccess(null); setReview(null); setTripResult(null); setTripBasis(null); setTripSelectionError('');
    setManualMatch(null); setManualMatchCount(0); setManualBlocked([]); setManualTotal(0);
    setManualActiveTask(null); setManualTaskTrip(null); setManualActiveConflict(false);
    setRecognitionHint('');
    setCloudTripNotice('');
    if (data.firstRequests[data.draftRequestId] && !await run({ type: 'clearDraft' })) return;
    void run({ type: 'draft', patch: { plate: value, ...emptyTripBusinessFields } });
    void run({ type: 'selectTrip', trip: null });
  }

  useEffect(() => {
    const observed = device?.plate;
    if (!observed) return;
    if (!observed.at || observed.at.startsWith('0001')) { observedInitialized.current = true; return; }
    if (observedAt.current === observed.at) return;
    observedAt.current = observed.at;
    const candidate = observed.failed ? '' : normalizePlate(observed.candidate);
    setRecognition({ scenePlate: '', candidate });
    if (!observedInitialized.current) { observedInitialized.current = true; setRecognitionHint(candidate ? `识别候选 ${candidate}，请人工核对` : '识别失败，请人工录入并核对车牌。'); return; }
    if (editing.current || candidateBlocked.current || document.activeElement === plateInput.current) { setRecognitionHint(`新识别结果：${candidate || '识别失败'}，请核对当前车辆。`); return; }
    if (candidate) {
      editing.current = true; candidateOwner.current = 'manual';
      setPlate(candidate);
      void useWeighingStore.getState().dispatch({ type: 'draft', patch: { plate: candidate } }).catch(() => {});
      setRecognitionHint(`识别候选 ${candidate}，待人工核对`);
    } else setRecognitionHint('识别失败，请人工录入并核对车牌。');
  }, [device?.plate]);

  return <div className="workbench-body">
    {(storageError || syncNotice) && <div role="status" className="workbench-notice rounded-control border border-border bg-neutral-background px-4 py-2 text-sm">{syncNotice && <p>{syncNotice}</p>}{storageError && <p className="text-error">{storageError}</p>}</div>}
    {mobileHold?.active && <section className={`workbench-mobile-hold is-${mobileHold.status === 'claimed' ? 'claimed' : 'held'}`} role="status" aria-live="polite">
      <TriangleAlert className="workbench-mobile-hold__icon" aria-hidden />
      <div className="workbench-mobile-hold__copy">
        <strong>手机端占用称重台 · {mobileHoldActionLabel(mobileHold.action)}</strong>
        <span>{mobileHold.plate || '手机端车辆'}{mobileHold.mobileAccount ? ` · ${mobileHold.mobileAccount}` : ''} · 锁定 {formatWeightValue(mobileHold.weightMilliTonne / 1000)} 吨</span>
        <span className="workbench-mobile-hold__countdown">{mobileHoldCountdown(mobileHold, holdNow, holdSeenAt)}{mobileHold.status === 'claimed' && mobileHold.claimExpired ? ' · 已超时，可强制释放' : ''}</span>
      </div>
      {canForceRelease && <Button size="sm" variant="secondary" className="workbench-mobile-hold__release" onClick={() => { setReleaseReason(reasonWithOperator('手机端称重台长时间未释放', currentUser)); setReleaseOpen(true); }}>强制释放</Button>}
    </section>}
    <div className={`weighing-station weighing-camera-${cameraSize}`}>
      <DeviceCameraPanel scaleCode={capabilities?.localScaleCode || params.get('scale') || ''} scenePlate={confirmedRecord?.capture?.plateEvidence?.scenePlate ?? recognition?.scenePlate ?? data.draftPlateEvidence?.scenePlate} size={cameraSize} onSizeChange={setCameraSize} capture={confirmedRecord?.capture ?? (sampleReady ? data.capture : undefined)} saved={!!confirmedRecord} />
      <div className="weighing-console">
        <section className="weighing-scale weighing-instrument" data-instrument-tone={instrumentTone}>
          <div className="workbench-weighing-heading">
            <h2 className="workbench-weighing-title" aria-label={hasWeighingContext ? `${displayStage === 'first' ? '首磅' : '回磅'}（${displayKind}）` : '待定位车辆'}>
              {hasWeighingContext ? <span className={`workbench-stage-pill${displayStage === 'second' ? ' is-second' : ''}`}><span className="workbench-stage-label">{displayStage === 'first' ? '首磅' : '回磅'}</span><span className="workbench-stage-sep" aria-hidden>·</span><span className="workbench-weight-kind">{displayKind}</span></span> : <span className="workbench-context-empty">待定位车辆</span>}
            </h2>
            <span className={`instrument-status-badge is-${instrumentTone}`}><span className="instrument-status-dot" aria-hidden />{instrumentStatusText}</span>
          </div>
          {frozenDeviceNotice && <p className="workbench-status" role="status">{frozenDeviceNotice}</p>}
          <div className="weighing-instrument-screen">
            <div className="instrument-reading">
              <div className="instrument-label"><p>{confirmedRecord ? '本次已确认重量' : frozenCapture ? '已采集重量（已冻结）' : '当前设备重量'}</p>{sampleReady && !awaitingResult && !successfulTask && <Button size="sm" variant="secondary" className="instrument-recapture-btn" disabled={busy} aria-busy={busy} onClick={recapture}>{busy ? '正在采集…' : '重新采集重量'}</Button>}</div>
              <p className={`weighing-readout is-${instrumentTone}${formattedWeight ? '' : ' is-unavailable'}`} aria-label="当前重量"><strong>{formattedWeight ? <><span className="weighing-readout-int">{weightInteger}</span>{weightFraction && <span className="weighing-readout-frac">{weightFraction}</span>}</> : <span className="weighing-readout-empty">—</span>}</strong><span>吨</span></p>
            </div>
          </div>
          <p className="instrument-source">{confirmedRecord ? `采集时间：${beijingTime(confirmedRecord.at)}` : frozenCapture ? `采集时间：${beijingTime(frozenCapture.at)}` : device?.receivedAt && !device.receivedAt.startsWith('0001') ? `最近上报：${beijingTime(device.receivedAt)}` : '等待 Agent 上报重量与稳定状态'}</p>
        </section>
        <ContentCard className="weighing-vehicle-bar">
          <div className="workbench-current-vehicle"><h2>当前车辆</h2>{taskInfo ? <span className="workbench-task-badge">{taskInfo.taskNo || taskInfo.id}</span> : located ? <span className="workbench-task-badge is-new">新趟首磅</span> : null}</div>
          <form onSubmit={lookup}>
            <label className="flex items-center gap-2 text-sm font-medium" htmlFor="workbench-plate"><Truck className="h-5 w-5 text-text-tertiary" aria-hidden />车牌<span className="text-error">*</span>{manualMatch && <span className="plate-exact-badge">车牌匹配</span>}</label>
            <div className="plate-field">
              <PlateInput inputRef={plateInput} validationError={plateValidation} id="workbench-plate" value={plate} legacyValue={data.tasks.find(task => task.plate === plate)?.plate} disabled={awaitingResult} clearable onChange={changePlate} />
              <Button type="submit" variant={located ? 'secondary' : 'primary'} disabled={awaitingResult || lookingUp} aria-busy={lookingUp}>{lookingUp ? <LoaderCircle className="h-4 w-4 animate-spin" aria-hidden /> : null}{lookingUp ? '正在确认…' : '确认车辆'}</Button>
            </div>
            {candidates.length > 0 && <ul className="plate-candidates" aria-label="识别候选">
              {candidates.map(item => <li key={item.id}><Button size="sm" type="button" aria-pressed={plate === item.plate} className="plate-candidate" disabled={candidateBlocked.current || busy} title={`${item.plate} · ${sourceCameraNames(item)} · ${beijingTime(item.sourceEvents.at(-1)?.recognizedAt ?? item.lastReceivedAt)}${item.plate === exactMatchPlate ? ' · 云端流转单车牌匹配' : ''}`} onClick={() => {
                candidateOwner.current = 'manual'; selectedCandidate.current = item;
                setRecognitionHint(`已选择 ${item.plate} · ${sourceCameraNames(item)} · 待人工核对`);
                void changePlate(item.plate);
              }}>{item.plate === exactMatchPlate && <span className="plate-exact-badge">车牌匹配</span>}{item.plate} · {sourceCameraNames(item)} · {clockTime(item.sourceEvents.at(-1)?.recognizedAt ?? item.lastReceivedAt)}</Button></li>)}
            </ul>}
          </form>
          {lookupError && <p role="alert" className="mt-2 text-sm text-error">{lookupError}</p>}
          {candidateNotice && <p role="status" className="plate-recognition mt-2 text-sm text-warning"><TriangleAlert className="h-4 w-4 shrink-0" aria-hidden />{candidateNotice}</p>}
          {manualActiveConflict
            ? <p role="status" className="plate-recognition mt-2 text-sm text-warning"><TriangleAlert className="h-4 w-4 shrink-0" aria-hidden />发现多张未完成任务，无法判断本趟任务。请先到<Link className="text-primary hover:underline" to="/weighing/tasks">运输任务</Link>核实处理。</p>
            : manualActiveTask
              ? <p role="status" className="plate-recognition mt-2 text-sm text-info"><CircleCheck className="h-4 w-4 shrink-0" aria-hidden />本趟回磅任务 {manualActiveTask.taskNo ?? manualActiveTask.id} · {taskStatusLabels[manualActiveTask.status]}{manualTaskTrip?.bound && manualTaskTrip.tripNo ? <>，已关联云端流转单 <strong>{manualTaskTrip.tripNo}</strong></> : ''}</p>
              : <>
                {manualMatch && <p role="status" className="plate-recognition mt-2 text-sm text-info">云端流转单 {manualMatch.tripNo} · {manualMatch.materialName}</p>}
                {manualMatchCount > 1 && <p role="status" className="plate-recognition mt-2 text-sm text-warning"><TriangleAlert className="h-4 w-4 shrink-0" aria-hidden />发现 {manualMatchCount} 张可关联流转单，确认车辆后人工选择</p>}
                {manualMatchCount === 0 && manualTotal > 0 && <p role="status" className="plate-recognition mt-2 text-sm text-warning"><TriangleAlert className="h-4 w-4 shrink-0" aria-hidden />找到 {manualTotal} 张流转单，但均不可关联：{manualBlocked.map(item => `${item.tripNo}（${item.blockers.join('；') || '不可关联'}）`).join('；')}</p>}
              </>}
          {offerManualSource && data.draftPlateEvidence?.source === 'server' && !data.sampleReady && !awaitingResult && <Button type="button" size="sm" disabled={busy} onClick={() => {
            selectedCandidate.current = null;
            setRecognition(null);
            void run({ type: 'verifyPlate', evidence: { source: 'manual', confirmedPlate: searchedPlate, at: new Date().toISOString() } }).then(ok => { if (ok) { setOfferManualSource(false); setRecognitionHint('已改为人工录入来源，请核对现场车辆。'); } });
          }}>改为人工录入来源</Button>}
          {tripLoading && <p role="status" className="plate-recognition mt-2 text-sm text-info">正在查询云端流转单与化验依据…</p>}
          {!taskInfo && !awaitingResult && cloudTripNotice && <p role="status" className="plate-recognition mt-2 text-sm text-text-secondary"><Info className="h-4 w-4 shrink-0 text-text-tertiary" aria-hidden />{cloudTripNotice}</p>}
          {!taskInfo && !awaitingResult && tripSelectionError && <p role="alert" className="mt-2 text-sm text-warning">{tripSelectionError}</p>}
          {!taskInfo && !awaitingResult && tripResult && (() => {
            const linkable = tripResult.candidates.filter(item => item.linkable);
            if (linkable.length === 0) {
              if (tripResult.candidates.length === 0) return null;
              return <div className="workbench-trip-panel is-warning" aria-label="云端流转单不可关联">
                <div className="workbench-trip-head"><h3>云端流转单</h3><span>找到 {tripResult.candidates.length} 张流转单</span></div>
                <p className="workbench-trip-note is-warning">均不可关联</p>
                {tripResult.candidates.map(item => <div key={item.tripNo} className="workbench-trip-blocked">
                  <p><strong>{item.tripNo} · {item.materialName}</strong></p>
                  <p>{item.blockers.join('；') || '不可关联'}</p>
                </div>)}
              </div>;
            }
            if (linkable.length === 1) return null;
            return <div className="workbench-trip-panel" aria-label="云端流转单人工选择">
              <div className="workbench-trip-head"><h3>云端流转单</h3><span>发现 {linkable.length} 张可关联流转单</span></div>
              <p className={`workbench-trip-note${data.trip ? '' : ' is-warning'}`}>{data.trip ? `已选 ${data.trip.tripNo}` : '请选择本趟流转单。'}</p>
              {linkable.map(item => <button key={item.tripNo} type="button" className={`workbench-trip-option${data.trip?.tripNo === item.tripNo ? ' is-selected' : ''}`} aria-pressed={data.trip?.tripNo === item.tripNo} onClick={() => void chooseTrip(item)}>
                <span className="workbench-trip-option-main">{item.tripNo} · {item.materialName} · {item.partyName}</span>
                {tripCandidateDetails(item) && <span className="workbench-trip-option-meta">{tripCandidateDetails(item)}</span>}
                <span className="workbench-trip-option-meta">
                  {item.inspection
                    ? [`化验 水分 ${item.inspection.moisture}%`, item.inspection.bulkDensity && `容重 ${item.inspection.bulkDensity} g/L`].filter(Boolean).join(' · ')
                    : item.effectiveConclusion === 'accept' ? '目测接收' : '化验待确认'}
                </span>
              </button>)}
            </div>;
          })()}
          {(taskInfo || awaitingResult || located) && <div className="workbench-business-inline" aria-label="本趟运输资料">
            <div className="workbench-business-inline-head">
              <h3>本趟运输资料</h3>
              {awaitingResult ? <StatusTag tone="warning">提交待核实</StatusTag> : taskInfo && <StatusTag tone={taskInfo.status === 'completed' ? 'success' : 'info'}>{taskStatusLabels[taskInfo.status]}</StatusTag>}
            </div>
            {taskInfo || awaitingResult ? <>
              <div className="workbench-inline-facts">
                <div className="workbench-inline-fact"><span>运输方向</span><strong>{directionLabels[summaryDirection]}</strong></div>
                <div className="workbench-inline-fact"><span>物料</span><strong title={summaryMaterial}>{summaryMaterial}</strong></div>
                <div className="workbench-inline-fact"><span>{businessPartyLabel}</span><strong title={summaryParty}>{summaryParty}</strong></div>
                {data.trip && <div className="workbench-inline-fact"><span>云端流转单</span><strong>{data.trip.tripNo}</strong></div>}
              </div>
              {inlineFirstRecord && <div className="workbench-first-weighing">
                <span>首次称重依据</span>
                <strong>{inlineFirstRecord.kind === 'gross' ? '毛重' : '皮重'} {formatWeight(inlineFirstRecord.weight)}</strong>
                <time dateTime={inlineFirstRecord.at}>{beijingTime(inlineFirstRecord.at)}</time>
                {beijingDate(inlineFirstRecord.at) !== beijingDate(new Date().toISOString()) && <StatusTag>隔日</StatusTag>}
              </div>}
              <div className="workbench-inline-actions">
                <Button size="sm" variant="secondary" onClick={() => setBusinessOpen(true)}><FileText className="h-4 w-4" aria-hidden />查看完整资料</Button>
              </div>
            </> : located ? <>
              {data.trip && <p className="workbench-inline-trip">云端流转单 <strong>{data.trip.tripNo}</strong></p>}
              <SectionTabs label="本趟运输资料" items={[
                { value: 'basic', label: '基本信息', content: <div className="workbench-business-inline-grid">
                  <BusinessDirectionControl value={data.draft} update={patchDraft} variant="simple" lockDirection={!!data.trip} />
                  <BusinessRequiredFields value={data.draft} update={patchDraft} compact trip={selectedTrip} allowTemporary={canRegisterTemporaryParty} />
                </div> },
                { value: 'supplementary', label: '补充信息（选填）', content: <>
                  <div className="workbench-extra-grid"><BusinessSupplementaryFields value={data.draft} update={patchDraft} allowTemporary={canRegisterTemporaryParty} showHelp={false} /></div>
                  <p className="workbench-inline-links"><Link target="weighbridge-management" className="text-primary hover:underline" to={`/weighing/materials?returnTo=${encodeURIComponent(returnTo)}`}>维护物料</Link><Link target="weighbridge-management" className="text-primary hover:underline" to={`/weighing/parties?returnTo=${encodeURIComponent(returnTo)}`}>维护往来主体</Link></p>
                </> },
              ]} />
            </> : null}
          </div>}
          {!located && !taskInfo && !awaitingResult && (
            waitingReturnTasks.length > 0 ? <section className="workbench-waiting-queue" aria-label="场内待回磅车辆">
              <div className="workbench-waiting-head">
                <div className="workbench-waiting-title">
                  <h3>场内待回磅车辆</h3>
                  <span className="workbench-waiting-window">24小时内</span>
                </div>
                <span className="workbench-waiting-count">{waitingReturnTotal} 辆</span>
              </div>
              <ul className="workbench-waiting-list">
                {waitingReturnTasks.map(item => <li key={item.id}>
                  <button
                    type="button"
                    className={`workbench-waiting-item${item.recognized ? ' is-recognized' : ''}`}
                    data-recognized={item.recognized ? 'true' : undefined}
                    aria-label={`选择待回磅车辆 ${item.plate}${item.recognized ? '（相机已识别）' : ''}`}
                    onClick={() => {
                      selectedCandidate.current = item.matchedCandidate;
                      void changePlate(item.plate);
                      if (item.matchedCandidate) {
                        setRecognitionHint(`已选择 ${item.matchedCandidate.plate} · ${sourceCameraNames(item.matchedCandidate)} · 待人工核对`);
                      }
                      plateInput.current?.focus();
                    }}
                  >
                    <span className="workbench-waiting-main">
                      <strong className="workbench-waiting-plate">{item.plate}</strong>
                      {item.recognized && <span className="workbench-waiting-recognized-badge">相机已识别</span>}
                      <span className="workbench-waiting-material" title={item.materialName || ''}>{item.materialName || '未填物料'}</span>
                    </span>
                    <span className="workbench-waiting-meta">
                      {item.weight !== undefined && <strong className="workbench-waiting-weight">{formatWeight(item.weight)}</strong>}
                      {item.at && <span className="workbench-waiting-time">{clockTime(item.at)}</span>}
                      <ChevronRight className="h-4 w-4 text-text-tertiary" aria-hidden />
                    </span>
                  </button>
                </li>)}
              </ul>
            </section> : <section className="workbench-idle-guide" aria-label="称重作业流程">
              <div className="workbench-idle-guide-head">
                <h3>称重作业流程</h3>
                <div className="workbench-idle-readiness">
                  <span className={`workbench-idle-pill ${data.config.online && data.config.stable ? 'is-ok' : 'is-warn'}`}>
                    {!data.config.online ? 'Agent 离线' : data.config.deviceError ? '设备异常' : data.config.stable ? '仪表已就绪' : '等待稳定'}
                  </span>
                  {device?.captureRequired != null && <span className={`workbench-idle-pill${device.captureRequired ? '' : ' is-warn'}`}>
                    {device.captureRequired ? '强制抓拍' : '非强制抓拍'}
                  </span>}
                </div>
              </div>
              <ol className="workbench-idle-steps">
                <li><span className="workbench-idle-step-no">1</span><div><strong>核对车牌确认车辆</strong><p>结合左侧实时画面录入或选用识别车牌，点击「确认车辆」定位首磅或回磅。</p></div></li>
                <li><span className="workbench-idle-step-no">2</span><div><strong>核对方向与物料／供收方</strong><p>首磅确认运输方向与本趟资料；回磅自动带出首磅依据供核验。</p></div></li>
                <li><span className="workbench-idle-step-no">3</span><div><strong>仪表稳定后采集并核对确认</strong><p>待仪表显示稳定读数后点击「采集重量」，核对抓拍与净重后提交保存。</p></div></li>
              </ol>
            </section>
          )}
        </ContentCard>
        <ContentCard className="workbench-current-action">
          <div className="workbench-action-controls" aria-label="当前称重操作">
            {stage === 'second' && selected && tripCloudStatus?.bound && (
              <div role="status" className={`rounded-control border-l-2 px-2 py-1 text-xs ${tripCloudStatus.available && tripCloudStatus.unloaded ? 'border-success-border bg-success-background text-success' : 'border-warning-border bg-warning-background text-warning'}`}>
                <div className="flex items-center justify-between gap-2">
                  <div>
                    <strong className="flex items-center gap-1">云端卸货确认<HelpHint label="云端卸货确认说明">云端库管确认卸货后才可自动关联磅单，本厂可照常回磅。</HelpHint></strong>
                    <span>
                      {!tripCloudStatus.available
                        ? `查询失败：${tripCloudStatus.message || '请稍后重试'}`
                        : tripCloudStatus.unloaded
                          ? `已确认卸货${tripCloudStatus.unloadingLocation ? `：${tripCloudStatus.unloadingLocation}` : ''}${tripCloudStatus.unloadedAt ? ` · ${beijingTime(tripCloudStatus.unloadedAt)}` : ''}。`
                          : '待库管确认 · 单据待关联'}
                    </span>
                  </div>
                  <Button size="sm" variant="secondary" disabled={tripCloudLoading} onClick={() => void refreshTripCloudStatus(selected.id)}>{tripCloudLoading ? '查询中…' : '刷新'}</Button>
                </div>
              </div>
            )}
            {captureError && <p role="alert" className="text-sm text-error">{captureError}</p>}
            {awaitingResult ? <><h2 className="font-semibold text-warning">提交结果待核实</h2><p className="text-sm text-text-secondary">先查询原结果，避免重复称重或出单。</p><><Button size="lg" variant="primary" className="w-full" disabled={busy} onClick={resolve}>查询上次提交结果</Button><Button size="lg" className="w-full" disabled={busy} onClick={retry}>按原请求重试</Button></></>
            : successfulTask ? <>
              <h2 className="font-semibold text-success">{successfulStage === 'first' ? '首磅已完成 · 等待回磅' : ticket ? '回磅已完成 · 已出单' : '回磅已完成'}</h2>
              {ticket && <div className="text-sm"><Link className="break-all font-semibold text-primary hover:underline" target="weighbridge-management" to={`/weighing/tickets/${ticket.id}`}>{ticket.ticketNo || '查看单据'}</Link><p className="mt-1 text-text-secondary">最终净重 {formatWeight(ticket.net)}</p></div>}
              {firstCompletion && <p className="text-sm text-text-secondary">{successfulTask.taskNo || successfulTask.id} · {firstCompletion.kind === 'gross' ? '毛重' : '皮重'} {formatWeight(firstCompletion.weight)} · {beijingTime(firstCompletion.at)}</p>}
              {ticket && !completionOpen && <TicketPrintActions ticketId={ticket.id} />}
              <Button size="lg" variant="primary" className="w-full" disabled={busy || awaitingResult} onClick={nextVehicle}>办理下一辆车</Button>
            </>
            : sampleReady ? <>
              <div className="flex items-center gap-1"><h2 className="font-semibold text-info">重量与图片已冻结</h2>{missingFields.length === 0 && <HelpHint label="核对提示">请核对车辆、重量和现场图片后确认。设备后续变化不撤销本次采集。</HelpHint>}</div>
              {missingFields.length > 0 && <p role="alert" className="text-sm text-warning">请选择{missingFields.join('、')}后再确认。</p>}
              <div className="flex flex-wrap gap-2">
                <Button size="lg" variant="primary" className="w-full" onClick={() => void openReview()}><ClipboardCheck className="h-4 w-4" aria-hidden />继续核对{stage === 'first' ? '首磅' : '回磅'}（{kind}）</Button>
              </div>
            </>
            : blocked && located ? <><p role="alert" className="font-medium text-warning">{blocked}</p>{shouldVerifyDay && selected && <Link className="text-sm text-primary hover:underline" to={`/weighing/tasks/${selected.id}`}>前往任务详情核实</Link>}<Button size="lg" className="w-full" disabled>采集重量</Button></>
            : !located ? <Button size="lg" className="w-full" disabled>采集重量</Button>
            : !canWeigh ? <><p className="text-sm text-warning">当前任务不能继续称重，请查看任务详情。</p><Button size="lg" className="w-full" disabled>当前不可称重</Button></>
            : <><Button size="lg" variant="primary" className="w-full" disabled={busy || !!blocked} aria-busy={busy} onClick={() => void capture()}>{busy ? <LoaderCircle className="h-5 w-5 animate-spin" aria-hidden /> : <Scale className="h-5 w-5" aria-hidden />}{busy ? '采集中…' : '采集重量'}</Button></>}
          </div>
        </ContentCard>
      </div>
    </div>
    <Dialog open={completionOpen} onOpenChange={setCompletionOpen} closeOnEscape={false} closeOnOverlayClick={false} trapFocus restoreFocus lockScroll>
      <DialogOverlay className="workbench-modal-overlay" />
      <DialogContent className="workbench-modal workbench-completion-dialog">
        <DialogHeader><DialogTitle>{successfulStage === 'first' ? '首磅称重已办理完成' : '回磅已完成'}</DialogTitle></DialogHeader>
        <DialogBody>
          <div className="workbench-completion-summary">
            <div><p className="review-fact-label">车牌</p><p className="workbench-completion-plate">{summaryPlate}</p></div>
            {firstCompletion && <div><p className="review-fact-label">首磅{firstCompletion.kind === 'gross' ? '毛重' : '皮重'}</p><p className="workbench-completion-weight">{formatWeight(firstCompletion.weight)}</p></div>}
            {ticket && <div><p className="review-fact-label">最终净重</p><p className="workbench-completion-weight">{formatWeight(ticket.net)}</p></div>}
          </div>
          <dl className="workbench-completion-details">
            {successfulTask && <div><dt>任务号</dt><dd>{successfulTask.taskNo || successfulTask.id}</dd></div>}
            {firstCompletion && <div><dt>首磅时间</dt><dd>{beijingTime(firstCompletion.at)}</dd></div>}
            {ticket && <>
              <div><dt>单据号</dt><dd><Link target="weighbridge-management" className="text-primary hover:underline" to={`/weighing/tickets/${ticket.id}`}>{ticket.ticketNo || '查看单据'}</Link></dd></div>
              <div><dt>出单时间</dt><dd>{beijingTime(ticket.issuedAt)}</dd></div>
            </>}
          </dl>
          {ticket && <div className="workbench-completion-print">{autoPrintNotice && <p role="alert" className="text-warning">{autoPrintNotice}</p>}{checkingAutoPrint ? <p role="status">正在读取自动打印配置…</p> : <TicketPrintActions ticketId={ticket.id} autoPrint={autoPrintTicket === ticket.id} />}</div>}
        </DialogBody>
        <DialogFooter className="workbench-completion-actions"><Button disabled={busy || checkingAutoPrint} onClick={() => setCompletionOpen(false)}>{successfulStage === 'first' ? '留在当前页面' : '返回当前页面'}</Button><Button variant="primary" disabled={busy || awaitingResult || checkingAutoPrint} onClick={() => void nextVehicle()}>开始办理下一辆</Button></DialogFooter>
      </DialogContent>
    </Dialog>
    <Dialog open={businessOpen} onOpenChange={setBusinessOpen} trapFocus restoreFocus lockScroll>
      <DialogOverlay className="workbench-modal-overlay" />
      <DialogContent className="workbench-business-dialog workbench-modal flex max-h-[calc(100dvh-32px)] max-w-[760px] flex-col">
        <DialogHeader><DialogTitle>查看运输资料</DialogTitle><DialogClose aria-label="关闭运输资料"><X className="h-4 w-4" aria-hidden /></DialogClose></DialogHeader>
        <DialogBody>
          <div className="workbench-business-summary">
            <div className="workbench-business-identity">
              <p className="review-plate">{summaryPlate || '待核对'}</p>
              {taskInfo && <StatusTag>{awaitingResult ? '提交待核实' : taskStatusLabels[taskInfo.status]}</StatusTag>}
            </div>
            {inlineFirstRecord && <div className="business-first-record">
              <p className="review-fact-label">首次称重依据 · {inlineFirstRecord.kind === 'gross' ? '毛重' : '皮重'}</p>
              <p className="business-first-record-value">{formatWeight(inlineFirstRecord.weight)}</p>
              <p className="business-first-record-time">{beijingTime(inlineFirstRecord.at)}</p>
              {beijingDate(inlineFirstRecord.at) !== beijingDate(new Date().toISOString()) && <StatusTag tone="warning">隔日回磅</StatusTag>}
              {inlineFirstRecord.replaces && <p className="business-first-record-note">已重称替代原记录，原因：{inlineFirstRecord.reason}</p>}
            </div>}
          </div>
          <SectionTabs key={taskInfo?.id} label="本趟运输信息" items={[
            { value: 'basic', label: '基本信息', content: <dl className="review-facts">
              <ReviewFact label="运输方向" value={directionLabels[summaryDirection]} />
              <ReviewFact label="物料" value={summaryMaterial} />
              <ReviewFact label={businessPartyLabel} value={summaryParty} />
            </dl> },
            ...(taskInfo ? [{ value: 'supplementary', label: '补充运输信息', content: <dl className="review-facts">
              <ReviewFact label="供收方编码" value={taskInfo.partyCode} />
              <ReviewFact label="物料编码" value={taskInfo.materialCode} />
              <ReviewFact label="承运方" value={[taskInfo.carrierName, taskInfo.carrierCode].filter(Boolean).join(' · ')} />
              <ReviewFact label="本趟联系人 / 电话" value={[taskInfo.contactName, taskInfo.contactPhone].filter(Boolean).join(' / ')} />
              <ReviewFact label="司机 / 电话" value={[taskInfo.driver, taskInfo.driverPhone].filter(Boolean).join(' / ')} />
              <ReviewFact label="备注" value={taskInfo.remark} wide />
            </dl> }] : []),
          ]} />
        </DialogBody>
        <DialogFooter className="workbench-business-footer">
          {taskInfo && <Link target="weighbridge-management" className="mr-auto text-sm text-primary hover:underline" to={`/weighing/tasks/${taskInfo.id}`}>查看任务详情与异常处置</Link>}
          <Button onClick={() => setBusinessOpen(false)}>关闭</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
    <Dialog open={releaseOpen} onOpenChange={open => { setReleaseOpen(open); if (!open) setReleaseReason(''); }}>
      <DialogOverlay />
      <DialogContent className="workbench-modal max-w-[480px]">
        <DialogHeader>
          <DialogTitle>强制释放手机端称重台占用</DialogTitle>
          <DialogClose />
        </DialogHeader>
        <DialogBody>
          <p className="text-sm text-text-secondary">释放后手机端本次称重任务将终止，普通称重恢复使用。请填写现场原因，系统会保留记录。</p>
          <Textarea className="mt-3" value={releaseReason} maxLength={200} placeholder="例如：司机离场，称重台长时间未释放" onChange={event => setReleaseReason(event.target.value)} />
          {mobileHold?.status === 'claimed' && !mobileHold.claimExpired && <p className="mt-2 text-sm text-warning">厂端处理尚未超过 5 分钟，云端可能会拒绝提前释放。</p>}
        </DialogBody>
        <DialogFooter>
          <Button variant="secondary" onClick={() => setReleaseOpen(false)}>取消</Button>
          <Button disabled={releasingHold || releaseReason.trim().length < 2} aria-busy={releasingHold} onClick={() => void releaseMobileHoldNow()}>{releasingHold ? '正在释放…' : '确认强制释放'}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
    {review && reviewValue && <WeighingReviewDialog
      title={review.title}
      invalidReason={reviewInvalidReason}
      value={reviewValue}
      missing={missingFields}
      initialAdjustments={review.initialAdjustments}
      businessEditor={!selected && missingFields.length ? <div className="review-business-editor">
        <div className="review-business-editor-grid"><BusinessRequiredFields value={data.draft} update={patchReview} compact trip={selectedTrip} allowTemporary={canRegisterTemporaryParty} /></div>
      </div> : undefined}
      submitting={submitting}
      submitError={reviewError}
      onCancel={() => { setReview(null); setReviewError(''); }}
      onRecapture={recapture}
      onMismatch={() => {
        setReview(null); setReviewError('');
        toast.info({ title: '已返回修改', description: '调整后请重新打开核对并确认。' });
      }}
      onConfirm={netAdjustments => confirm(review.data, netAdjustments)}
    />}
  </div>;
}
