export type WecomSecretAction = "keep" | "set" | "clear";
export type WecomWeightNotifyFormat = "image" | "text";
export const wecomTextTemplateOptions = [
  { value: "simple", label: "简洁版" },
  { value: "simple-material", label: "简洁版 + 物料" },
  { value: "simple-material-party", label: "简洁版 + 物料 + 往来方" },
  { value: "detailed", label: "详细版" },
  { value: "custom", label: "自定义" },
] as const;

export type WecomTextTemplate = (typeof wecomTextTemplateOptions)[number]["value"];

export function isWecomTextTemplate(value: string): value is WecomTextTemplate {
  return wecomTextTemplateOptions.some((option) => option.value === value);
}
export type WecomPreviewStage = "first" | "second";
export type WecomPhotoMode = "all" | "selected" | "none";

export interface WecomPhotoCamera {
  id: number;
  publicId: string;
  name: string;
  captureEnabled: boolean;
  enabled: boolean;
}

export type WecomConnectionState =
  | "disabled"
  | "unconfigured"
  | "connecting"
  | "connected"
  | "error";

export interface WecomChatHint {
  chatId: string;
  chatType: string;
  lastSender: string;
  lastMessageAt: string;
}

export interface WecomQueueStats {
  pending: number;
  sending: number;
  sent: number;
  failed: number;
}

export interface WecomConnectionStatus {
  state: WecomConnectionState;
  lastError: string;
  lastErrorAt?: string | null;
  lastConnectedAt?: string | null;
}

export interface WecomTextPlaceholder {
  key: string;
  label: string;
  sample: string;
}

export interface WecomBotConfig {
  enabled: boolean;
  botId: string;
  secretConfigured: boolean;
  secretMasked: string;
  chatId: string;
  displayName: string;
  weightNotifyFormat: WecomWeightNotifyFormat;
  textTemplate: WecomTextTemplate;
  textCustomTemplate: string;
  textCustomDefault: string;
  textPlaceholders: WecomTextPlaceholder[];
  photoMode: WecomPhotoMode;
  photoCameraIds: number[];
  photoCameras: WecomPhotoCamera[];
  version: number;
  keyConfigured: boolean;
  connection: WecomConnectionStatus;
  chatHints: WecomChatHint[];
  queue: WecomQueueStats;
  updateTime?: string | null;
}

export interface WecomSummaryRule {
  id: number;
  name: string;
  materialId: number | null;
  materialName: string;
  cutoverHour: number;
  pushTime: string;
  enabled: boolean;
  version: number;
  updateTime: string;
}

export interface WecomSummaryRuleInput {
  id?: number;
  name: string;
  materialId: number | null;
  cutoverHour: number;
  pushTime: string;
  enabled: boolean;
  version?: number;
}

export interface WecomBotInput {
  enabled: boolean;
  botId: string;
  secretAction: WecomSecretAction;
  secret?: string;
  chatId: string;
  displayName: string;
  weightNotifyFormat: WecomWeightNotifyFormat;
  textTemplate: WecomTextTemplate;
  textCustomTemplate: string;
  photoMode: WecomPhotoMode;
  photoCameraIds: number[];
  version: number;
}

export interface WecomPreviewInput {
  stage: WecomPreviewStage;
  format: WecomWeightNotifyFormat;
  textTemplate: WecomTextTemplate;
  textCustomTemplate: string;
}

export interface WecomPreviewResult {
  format: WecomWeightNotifyFormat;
  stage: WecomPreviewStage;
  textTemplate?: WecomTextTemplate;
  text?: string;
  imageDataUrl?: string;
}

export interface WecomTestInput {
  chatId?: string;
}

export interface WecomTestResult {
  sent: boolean;
  chatId: string;
  code: string;
}

export const wecomStateLabels: Record<WecomConnectionState, string> = {
  disabled: "已停用",
  unconfigured: "未配置",
  connecting: "连接中",
  connected: "已连接",
  error: "连接失败",
};
