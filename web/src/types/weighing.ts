export type OperatorRole = 'operator' | 'supervisor' | 'admin';
export type Direction = 'inbound' | 'outbound';
export type TaskStatus = 'first' | 'second' | 'completed' | 'terminated';
export type PartyKind = 'supplier' | 'customer' | 'carrier';
export type PartyNature = 'enterprise' | 'individual';
export type TemporaryPartyState = 'pending' | 'needs_info' | 'merged' | 'disabled';
export interface TemporaryPartyInput { name: string; nature: PartyNature; roles: PartyKind[]; version?: number }
export interface MaterialCategory { version?: number; id: string; name: string; enabled: boolean }
export interface Material { version?: number; id: string; code: string; name: string; categoryId: string; spec: string; unit: '吨'; enabled: boolean; remark: string }
export interface PartyContact { id: string; name: string; phone: string; purpose: string; remark: string; isDefault: boolean }
export interface Party { version?: number; temporaryState?: TemporaryPartyState; id: string; code: string; name: string; shortName: string; nature: PartyNature; roles: PartyKind[]; phone: string; address: string; creditCode: string; enabled: boolean; remark: string; contacts: PartyContact[] }
export const supplementReasonLabels: Record<string, string> = { power_failure: '停电', equipment_failure: '称重设备或采集故障', system_failure: '系统故障' };
export const partyRoleLabels: Record<PartyKind, string> = { supplier: '供货商', customer: '客户', carrier: '承运商' };
export const partyNatureLabels: Record<PartyNature, string> = { enterprise: '企业', individual: '个人' };
export const emptyTaskInput = (): TaskInput => ({ plate: '', direction: 'inbound', materialId: '', partyId: '', carrierId: '', contactName: '', contactPhone: '', driver: '', driverPhone: '', remark: '' });
export interface BusinessInfo { plate: string; direction: Direction; materialId: string; materialName: string; partyId: string; partyName: string; driver: string; remark: string; materialCode?: string; materialSpec?: string; materialCategoryName?: string; partyCode?: string; partyNature?: PartyNature; partyPhone?: string; partyAddress?: string; carrierId?: string; carrierName?: string; carrierCode?: string; contactName?: string; contactPhone?: string; driverPhone?: string }
export type TaskInput = Pick<BusinessInfo, 'plate' | 'direction' | 'materialId' | 'partyId' | 'driver' | 'remark' | 'carrierId' | 'contactName' | 'contactPhone' | 'driverPhone'>;
export type CameraPreset = 'front' | 'rear';
export interface PlateEvidence { source: 'agent' | 'simulated' | 'manual' | 'server'; scenePlate?: string; candidate?: string; confirmedPlate: string; at: string; observedAt?: string; confirmationId?: number; sourceEventRecordIds?: number[]; corrected?: boolean; sourceEvents?: { eventRecordId: number; cameraId: number; cameraName: string; recognizedAt: string; receivedAt: string; rawPlate?: string }[] }
export interface CaptureFailure { cameraId: number; cameraPublicId?: string; cameraName: string; code: string; message: string }
export interface CaptureSnapshot { captureRequired?: boolean; capturePolicyRevision?: string; imageStatus?: 'complete' | 'disabled' | 'capture_failed' | 'upload_failed'; imageError?: string; stage?: 'first' | 'second'; plateEvidence?: PlateEvidence; id: string; preset?: CameraPreset; imageSrc?: string; source?: 'agent' | 'simulated' | 'server' | 'mobile_scan'; images?: DeviceImage[]; failures?: CaptureFailure[]; cameraConfigVersion?: number; cameraLabel?: string; at: string; weight: number; sourceWeightKg?: number; plate?: string }
export interface WeighRecord { actor?: string; role?: OperatorRole; retainedRecordId?: string; id: string; stage: 'first' | 'second'; kind: 'gross' | 'tare'; weight: number; sourceWeightKg?: number; at: string; capturedAt?: string; source?: 'collected' | 'manual' | 'mobile_locked'; evidence: 'agent' | 'simulated' | 'server' | 'manual' | 'mobile_scan'; capture?: CaptureSnapshot; replaces?: string; reason?: string }
export interface HistoryEntry { ticketId?: string; actor?: string; at: string; role?: OperatorRole; action: string; reason?: string }
export interface TransportTask extends BusinessInfo { siteCode?:string;scaleCode?:string; taskNo?: string; version?: number; id: string; createdAt: string; status: TaskStatus; records: WeighRecord[]; history: HistoryEntry[]; verifiedDate?: string; crossDayDoubt?: boolean; example?: boolean }
export type PrintStatus = 'unprinted' | 'failed' | 'unknown' | 'printed';
export interface WeightValues { gross: number; tare: number; net: number; sourceKg?: { gross: number; tare: number; net: number } }
export type NetAdjustmentMode = 'amount' | 'percent';
export interface NetAdjustmentInput { mode: NetAdjustmentMode; amount: number; rateBp: number; category: string; remark?: string }
export interface NetAdjustmentItemView { mode: NetAdjustmentMode; amount: number; rateBp?: number; category?: string; categoryName?: string; remark?: string }
export type NetAdjustmentsInput = NetAdjustmentInput[];
export interface TripInspection { id: number; version: number; status: string; conclusion: string; moisture: string; impurity: string; bulkDensity?: string; reason?: string; confirmedAt?: string }
export interface TripDeduction { ruleId: number; ruleCode: string; ruleVersion: number; categoryCode: string; categoryName: string; mode: NetAdjustmentMode; basisField?: string; basisValue?: string; amountMilliTonne: number; rateBp?: number | null; explanation?: string }
export interface TripCandidate {
  tripNo: string; tripId: number; version: number; stage: string; plate: string;
  materialCode: string; materialName: string; partyCode: string; partyName: string;
  driver?: string; driverPhone?: string; contractNo?: string; inspectionMethod: string;
  inspection?: TripInspection; effectiveConclusion?: string; registeredAt: string; unloadedAt?: string | null;
  ticketNo?: string; linkable: boolean; blockers: string[]; deductions: TripDeduction[];
}
export interface TripCandidateResult { enabled: boolean; available: boolean; message?: string; candidates: TripCandidate[] }
export interface SelectedTrip { tripNo: string; version: number; candidate: TripCandidate }
export interface TaskTripBasis { bound: boolean; status?: string; tripNo?: string; ticketId?: number; cloudTicketNo?: string; trip?: TripCandidate; inspection?: TripInspection; deductions: TripDeduction[] }
export interface TaskTripCloudStatus { bound: boolean; tripNo?: string; available: boolean; message?: string; stage?: string; linkable: boolean; unloaded: boolean; unloadedAt?: string | null; unloadingLocation?: string; ticketNo?: string; blockers: string[] }
export interface NetAdjustment { amount: number; mode: NetAdjustmentMode; rateBp?: number; category?: string; categoryName?: string; remark?: string }
export interface WeightDeduction { grossDeduction: number; tareDeduction: number; reason?: string }
export type FinalWeightInput = Pick<WeightValues, 'gross' | 'tare'> & { reason?: string };
export interface WeightAdjustment extends WeightDeduction { source?: 'manual' | 'collected'; actor: string; role?: OperatorRole; at: string; original: WeightValues; before: WeightValues; after: WeightValues; netAdjustment: number; netAdjustmentMode: NetAdjustmentMode; netAdjustmentRateBp?: number; netAdjustmentCategory?: string; netAdjustmentCategoryName?: string }
export interface PrintField { label: string; value: string; note?: string }
export interface PrintSheet { template: string; widthMm: number; heightMm: number; layers: number; title: string; marks: string[]; rows: PrintField[][] }
export interface WeighingTicket extends BusinessInfo { entryType?: string; supplementReason?: string; siteCode?:string;siteName?:string; printSheet?: PrintSheet; syncStatus?: string; syncReason?: string; reconcileStatus?: string; reconcileAt?: string | null; legacyTest?: boolean; lastPrintAttemptId?: string; ticketNo?: string; id: string; taskId: string; issuedAt: string; status: 'valid' | 'void'; gross: number; tare: number; net: number; grossSource?: string; tareSource?: string; netAdjustment?: number; netAdjustmentMode?: NetAdjustmentMode; netAdjustmentRateBp?: number; netAdjustmentCategory?: string; netAdjustmentCategoryName?: string; netAdjustmentItems?: NetAdjustmentItemView[]; previousItems?: NetAdjustmentItemView[]; sourceKg?: { gross: number; tare: number; net: number }; adjustment?: WeightAdjustment; unit: '吨'; records: WeighRecord[]; history: HistoryEntry[]; previousId?: string; printStatus: PrintStatus; reprintCount: number; reprintAuthorized: boolean; example?: boolean }
export interface DeviceImage {
  id: string;
  /** Legacy Agent images keep front/rear; Server images use cameraName instead. */
  view?: CameraPreset;
  url: string;
  sha256?: string;
  source?: 'server' | 'agent' | string;
  cameraId?: number;
  cameraPublicId?: string;
  cameraName?: string;
  status?: string;
  error?: string;
  capturedAt?: string;
  width?: number;
  height?: number;
  bytes?: number;
}
export interface DeviceState { captureRequired?: boolean; capturePolicyRevision?: string; captureBlockedReason?: string; connectionId?:string; agentId: string; scaleCode: string; weight: string; stable: boolean; deviceOk: boolean; online: boolean; revision: string; receivedAt: string; plate: { candidate: string; failed: boolean; at: string }; images: DeviceImage[] }
export interface DeviceConfig { role: OperatorRole; weight: number; stable: boolean; timedOut: boolean; deviceError: boolean; online: boolean; evidence: boolean }

export interface PendingSubmission { ticketId?: string; operation?: 'reweigh' | 'reopen' | 'correct' | 'terminate' | 'manual-return' | 'void' | 'print'; taskId: string; stage: 'first' | 'second'; committed: boolean; requestId?: string; plate?: string }
export interface WeighingState { resetAt?: string; trip?: SelectedTrip; draftPlateEvidence?: PlateEvidence; version: 3; categories: MaterialCategory[]; draft: TaskInput; draftRequestId: string; firstRequests: Record<string, string>; materials: Material[]; parties: Party[]; tasks: TransportTask[]; tickets: WeighingTicket[]; config: DeviceConfig; capture?: CaptureSnapshot; sampleReady: boolean; owner: 'self' | 'other' | null; pending?: PendingSubmission; history: HistoryEntry[]; sequence: number }
export type WeighingCommand = (
 | { type: 'capture'; stage?: 'first' | 'second'; taskId?: string; plate?: string; plateEvidence?: PlateEvidence }
 | { type: 'draft'; patch: Partial<TaskInput> }
 | { type: 'selectTrip'; trip: SelectedTrip | null }
 | { type: 'verifyPlate'; evidence: PlateEvidence }
 | { type: 'clearDraft' }
 | { type: 'firstWeigh'; input: TaskInput; checked: boolean; requestId: string }
 | { type: 'createTask'; input: TaskInput }
 | { type: 'confirm'; taskId: string; stage: 'first' | 'second'; checked: boolean; netAdjustment?: NetAdjustmentInput; netAdjustments?: NetAdjustmentsInput; actor?: string }
 | { type: 'resolveSubmission' }
 | { type: 'retrySubmission' }
 | { type: 'correctTask'; taskId: string; input: TaskInput; reason: string }
 | { type: 'reweigh'; taskId: string; reason: string; sameLoad: boolean; checked: boolean; stage?: 'first' | 'second'; otherValid?: boolean; captureId?: string }
 | { type: 'terminate'; taskId: string; reason: string }
  | { type: 'verifyDay'; taskId: string; reason: string; doubtful: boolean; confirmed: boolean }
 | { type: 'voidTicket'; ticketId: string; reason: string }
 | { type: 'reopenTicket'; ticketId: string; input: TaskInput; reason: string; evidenceValid: boolean; finalWeights?: FinalWeightInput; netAdjustment?: NetAdjustmentInput; netAdjustments?: NetAdjustmentsInput; actor?: string }
| { type: 'manualReturn'; taskId: string; weight: string; returnedAt: string; reason: string; netAdjustments?: NetAdjustmentsInput; actor?: string }
 | { type: 'previewPrint'; ticketId: string }
 | { type: 'startPrint'; ticketId: string; intent: 'initial' | 'retry' | 'reprint'; reason?: string }
 | { type: 'resolvePrint'; ticketId: string; printed: boolean; status?: 'printed' | 'failed' | 'unknown'; reason: string }
 | { type: 'authorizeReprint'; ticketId: string; reason: string }
 | { type: 'occupy'; owner: 'self' | 'other' | null }
 | { type: 'takeover'; reason: string }
 | { type: 'saveMaterial'; id?: string; name: string; enabled: boolean; categoryId?: string; spec?: string; remark?: string }
 | { type: 'saveParty'; id?: string; name: string; enabled: boolean; kind?: PartyKind; nature?: PartyNature; roles?: PartyKind[]; shortName?: string; phone?: string; address?: string; creditCode?: string; remark?: string; contacts?: PartyContact[] }
 | { type: 'saveCategory'; id?: string; name: string; enabled: boolean }
 | { type: 'deleteCategory'; id: string }
 | { type: 'deleteMaterial'; id: string }
 | { type: 'deleteParty'; id: string }
 | { type: 'reset' }) & { actor?: string };
export interface WeighingFilter { siteCode?:string; keyword?: string; direction?: string; materialId?: string; partyId?: string; status?: string; from?: string; to?: string }
export const roleLabels: Record<OperatorRole, string> = { operator: '操作员', supervisor: '主管', admin: '管理员' };
export const directionLabels: Record<Direction, string> = { inbound: '入厂卸货', outbound: '出厂装货' };
export const taskStatusLabels: Record<TaskStatus, string> = { first: '待首次称重', second: '待二次称重', completed: '已完成', terminated: '已终止' };
export const printStatusLabels: Record<PrintStatus, string> = { unprinted: '未发起打印', failed: '明确失败未出纸', unknown: '待核实', printed: '已打印' };

export function weighingSourceLabel(entryType?: string, firstSource?: string, secondSource?: string): string | undefined {
  if (entryType === 'mobile_scan') {
    return firstSource === 'mobile_locked' || secondSource === 'mobile_locked' ? '手机扫码（手机锁定）' : '手机扫码';
  }
  if (entryType === 'mobile_direct') return '手机直出';
  if (entryType === 'manual_supplement' || firstSource === 'manual') return '人工补单';
  if (secondSource === 'manual') return '人工补录回磅';
  if (firstSource === 'mobile_locked' || secondSource === 'mobile_locked') return '手机锁定';
  if (firstSource === 'collected' || secondSource === 'collected') return '设备称重';
  return undefined;
}

export function recordSourceLabel(stage: WeighRecord['stage'], source: WeighRecord['source'], entryType?: string) {
  return source === 'manual'
    ? weighingSourceLabel(entryType, stage === 'first' ? source : undefined, stage === 'second' ? source : undefined)
    : weighingSourceLabel(undefined, source);
}

export function activeWeighRecord(records: WeighRecord[], stage: WeighRecord['stage']): WeighRecord | undefined {
  return records.find(record => record.stage === stage && !records.some(next => next.replaces === record.id));
}
