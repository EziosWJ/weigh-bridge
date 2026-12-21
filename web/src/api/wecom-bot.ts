import { http } from "@/lib/http";
import type {
  WecomBotConfig,
  WecomBotInput,
  WecomPreviewInput,
  WecomPreviewResult,
  WecomTestInput,
  WecomTestResult,
} from "@/types/wecom-bot";

const base = "/api/weighing/wecom-bot";

/** Factory-local WeCom bot configuration API. */
export const wecomBotApi = {
  get: () => http.get<WecomBotConfig>(base),
  save: (input: WecomBotInput) => http.put<WecomBotConfig>(base, input),
  test: (input: WecomTestInput = {}) => http.post<WecomTestResult>(`${base}/test`, input),
  reconnect: () => http.post<WecomBotConfig>(`${base}/reconnect`, {}),
  preview: (input: WecomPreviewInput, signal?: AbortSignal) =>
    http.get<WecomPreviewResult>(`${base}/preview`, {
      query: { stage: input.stage, format: input.format, textTemplate: input.textTemplate },
      signal,
    }),
};
