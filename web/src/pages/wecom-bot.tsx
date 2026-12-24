import { useCallback, useEffect, useRef, useState } from "react";
import { Bot, RefreshCw } from "lucide-react";
import { wecomBotApi } from "@/api/wecom-bot";
import { weighingApi } from "@/api/weighing";
import { ContentCard } from "@/components/common/content-card";
import { EmptyState } from "@/components/common/empty-state";
import { Field } from "@/components/common/field";
import { PageHeader } from "@/components/common/page-header";
import { StatusTag } from "@/components/common/status-tag";
import { toast } from "@/components/common/toast-store";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { getErrorMessage } from "@/lib/api-error";
import { formatDateTime } from "@/lib/datetime";
import {
  isWecomTextTemplate,
  wecomStateLabels,
  wecomTextTemplateOptions,
  type WecomBotConfig,
  type WecomBotInput,
  type WecomConnectionState,
  type WecomPhotoMode,
  type WecomPreviewResult,
  type WecomPreviewStage,
  type WecomSecretAction,
  type WecomSummaryRule,
  type WecomSummaryRuleInput,
  type WecomTextTemplate,
  type WecomWeightNotifyFormat,
} from "@/types/wecom-bot";
import type { Material } from "@/types/weighing";

const stateTones: Record<WecomConnectionState, "success" | "warning" | "error" | "info" | "neutral"> = {
  disabled: "neutral",
  unconfigured: "warning",
  connecting: "info",
  connected: "success",
  error: "error",
};

function chatTypeLabel(chatType: string) {
  if (chatType === "group") return "企业微信群聊";
  if (chatType === "single") return "企业微信单聊";
  return "企业微信会话";
}

function normalizeConfig(next: WecomBotConfig): WecomBotConfig {
  return {
    ...next,
    textTemplate: isWecomTextTemplate(next.textTemplate) ? next.textTemplate : "detailed",
    textCustomTemplate: typeof next.textCustomTemplate === "string" ? next.textCustomTemplate : "",
    textCustomDefault: typeof next.textCustomDefault === "string" ? next.textCustomDefault : "",
    textPlaceholders: Array.isArray(next.textPlaceholders) ? next.textPlaceholders : [],
    photoCameraIds: Array.isArray(next.photoCameraIds) ? next.photoCameraIds : [],
    photoCameras: Array.isArray(next.photoCameras) ? next.photoCameras : [],
    chatHints: Array.isArray(next.chatHints) ? next.chatHints : [],
  };
}

function renderPreviewText(text: string) {
  return text.split("\n").map((raw, lineIndex) => {
    const line = raw.replace(/\s+$/, "");
    const parts = line.split(/(\*\*[^*]+\*\*)/g).filter(Boolean);
    return <p key={lineIndex} className="min-h-5">
      {parts.map((part, partIndex) => part.startsWith("**") && part.endsWith("**")
        ? <strong key={partIndex} className="font-semibold text-text-primary">{part.slice(2, -2)}</strong>
        : <span key={partIndex}>{part}</span>)}
    </p>;
  });
}

export function WeComBotPage() {
  const [permissions, setPermissions] = useState<string[] | null>(null);
  const [permissionError, setPermissionError] = useState("");
  const [config, setConfig] = useState<WecomBotConfig | null>(null);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [actionError, setActionError] = useState("");

  const [enabled, setEnabled] = useState(false);
  const [botId, setBotId] = useState("");
  const [secret, setSecret] = useState("");
  const [clearSecret, setClearSecret] = useState(false);
  const [chatId, setChatId] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [weightNotifyFormat, setWeightNotifyFormat] = useState<WecomWeightNotifyFormat>("image");
  const [textTemplate, setTextTemplate] = useState<WecomTextTemplate>("detailed");
  const [textCustomTemplate, setTextCustomTemplate] = useState("");
  const customTemplateRef = useRef<HTMLTextAreaElement | null>(null);
  const [previewStage, setPreviewStage] = useState<WecomPreviewStage>("second");
  const [preview, setPreview] = useState<WecomPreviewResult | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState("");
  const [photoMode, setPhotoMode] = useState<WecomPhotoMode>("all");
  const [photoCameraIds, setPhotoCameraIds] = useState<number[]>([]);

  const [saving, setSaving] = useState(false);
  const [reconnecting, setReconnecting] = useState(false);
  const [testingChatId, setTestingChatId] = useState("");
  const [testResult, setTestResult] = useState<{ chatId: string; code: string } | null>(null);

  const [summaryRules, setSummaryRules] = useState<WecomSummaryRule[] | null>(null);
  const [summaryError, setSummaryError] = useState("");
  const [summaryLoading, setSummaryLoading] = useState(false);
  const [materials, setMaterials] = useState<Material[]>([]);
  const [ruleEditing, setRuleEditing] = useState<{
    id?: number; version?: number; name: string; materialId: string; cutoverHour: string; pushTime: string; enabled: boolean;
  } | null>(null);
  const [ruleSaving, setRuleSaving] = useState(false);
  const [ruleDeletingId, setRuleDeletingId] = useState<number | null>(null);

  const canView = permissions?.includes("weighing:wecom:view") ?? false;
  const canManage = permissions?.includes("weighing:wecom:manage") ?? false;

  const applyForm = useCallback((next: WecomBotConfig) => {
    const normalized = normalizeConfig(next);
    setConfig(normalized);
    setEnabled(normalized.enabled);
    setBotId(normalized.botId);
    setChatId(normalized.chatId);
    setDisplayName(normalized.displayName);
    setWeightNotifyFormat(normalized.weightNotifyFormat === "text" ? "text" : "image");
    setTextTemplate(normalized.textTemplate);
    setTextCustomTemplate(normalized.textCustomTemplate);
    setPhotoMode(normalized.photoMode === "selected" ? "selected" : normalized.photoMode === "none" ? "none" : "all");
    setPhotoCameraIds([...normalized.photoCameraIds]);
    setSecret("");
    setClearSecret(false);
  }, []);

  const applyStatus = useCallback((next: WecomBotConfig) => {
    setConfig((current) => normalizeConfig(current ? {
      ...current,
      secretConfigured: next.secretConfigured,
      secretMasked: next.secretMasked,
      textTemplate: next.textTemplate,
      textCustomTemplate: next.textCustomTemplate,
      textCustomDefault: next.textCustomDefault,
      textPlaceholders: next.textPlaceholders,
      keyConfigured: next.keyConfigured,
      connection: next.connection,
      queue: next.queue,
      chatHints: next.chatHints,
      photoCameras: next.photoCameras,
      updateTime: next.updateTime,
    } : next));
  }, []);

  const load = useCallback(async (syncForm = true) => {
    setLoading(true);
    setLoadError("");
    try {
      const next = await wecomBotApi.get();
      if (syncForm) applyForm(next);
      else applyStatus(next);
    } catch (failure) {
      setLoadError(getErrorMessage(failure, "企业微信机器人配置加载失败"));
    } finally {
      setLoading(false);
    }
  }, [applyForm, applyStatus]);

  useEffect(() => {
    let active = true;
    void weighingApi.capabilities()
      .then((value) => { if (active) setPermissions(value.permissionCodes); })
      .catch((failure) => {
        if (active) {
          setPermissions([]);
          setPermissionError(getErrorMessage(failure, "无法读取账号权限"));
        }
      });
    return () => { active = false; };
  }, []);

  useEffect(() => {
    if (canView && !config && !loading && !loadError) void load(true);
  }, [canView, config, loading, loadError, load]);

  useEffect(() => {
    if (!canView) return;
    const controller = new AbortController();
    const debounced = weightNotifyFormat === "text" && textTemplate === "custom";
    const requestPreview = () => {
      setPreviewLoading(true);
      setPreviewError("");
      void wecomBotApi.preview({
        stage: previewStage,
        format: weightNotifyFormat,
        textTemplate,
        textCustomTemplate: debounced ? textCustomTemplate : "",
      }, controller.signal)
        .then((next) => { if (!controller.signal.aborted) setPreview(next); })
        .catch((failure) => {
          if (controller.signal.aborted) return;
          setPreview(null);
          setPreviewError(getErrorMessage(failure, "效果预览加载失败"));
        })
        .finally(() => { if (!controller.signal.aborted) setPreviewLoading(false); });
    };
    if (!debounced) {
      requestPreview();
      return () => controller.abort();
    }
    const timer = window.setTimeout(requestPreview, 300);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [canView, previewStage, weightNotifyFormat, textTemplate, textCustomTemplate]);

  function insertTextPlaceholder(key: string) {
    const token = `{{${key}}}`;
    const textarea = customTemplateRef.current;
    const start = textarea?.selectionStart ?? textCustomTemplate.length;
    const end = textarea?.selectionEnd ?? textCustomTemplate.length;
    const next = textCustomTemplate.slice(0, start) + token + textCustomTemplate.slice(end);
    if ([...next].length > 2000) {
      setActionError("自定义文字模板不能超过 2000 个字符。");
      return;
    }
    setTextCustomTemplate(next);
    setActionError("");
    window.requestAnimationFrame(() => {
      const element = customTemplateRef.current;
      if (!element) return;
      const cursor = start + token.length;
      element.focus();
      element.setSelectionRange(cursor, cursor);
    });
  }

  async function save() {
    if (!config) return;
    const trimmedBotId = botId.trim();
    const trimmedChatId = chatId.trim();
    const trimmedName = displayName.trim();
    if (trimmedBotId.length > 200 || trimmedChatId.length > 200) {
      setActionError("BotID 与目标群 chatid 均不能超过 200 个字符。");
      return;
    }
    if ([...trimmedName].length > 120) {
      setActionError("厂名 / 机器人标识不能超过 120 个字符。");
      return;
    }
    if (secret.trim().length > 512) {
      setActionError("Secret 不能超过 512 个字符。");
      return;
    }
    if ([...textCustomTemplate].length > 2000) {
      setActionError("自定义文字模板不能超过 2000 个字符。");
      return;
    }
    if (textTemplate === "custom" && !textCustomTemplate.trim()) {
      setActionError("请填写自定义文字模板。");
      return;
    }
    if (photoMode === "selected" && photoCameraIds.length === 0) {
      setActionError("请至少选择一个要发送照片的摄像头。");
      return;
    }
    if (enabled) {
      if (!trimmedBotId) { setActionError("请填写 BotID。"); return; }
      if (!clearSecret && !secret.trim() && !config.secretConfigured) {
        setActionError("请填写机器人 Secret。");
        return;
      }
      if (clearSecret) { setActionError("启用通知时必须保留或重新填写 Secret。"); return; }
    }
    const secretAction: WecomSecretAction = clearSecret ? "clear" : secret.trim() ? "set" : "keep";
    const input: WecomBotInput = {
      enabled,
      botId: trimmedBotId,
      secretAction,
      chatId: trimmedChatId,
      displayName: trimmedName,
      weightNotifyFormat,
      textTemplate,
      textCustomTemplate,
      photoMode,
      photoCameraIds,
      version: config.version,
    };
    if (secretAction === "set") input.secret = secret.trim();

    setSaving(true);
    setActionError("");
    try {
      const saved = await wecomBotApi.save(input);
      applyForm(saved);
      toast.success({
        title: "企业微信机器人配置已保存",
        description: saved.enabled ? "已按最新配置重新连接企业微信。" : "企业微信通知已停用。",
      });
    } catch (failure) {
      setActionError(getErrorMessage(failure, "企业微信机器人配置保存失败"));
    } finally {
      setSaving(false);
    }
  }

  async function reconnect() {
    setReconnecting(true);
    setActionError("");
    try {
      const next = await wecomBotApi.reconnect();
      applyStatus(next);
      toast.success("已触发企业微信重新连接");
    } catch (failure) {
      setActionError(getErrorMessage(failure, "重新连接失败"));
    } finally {
      setReconnecting(false);
    }
  }

  async function testSend(targetChatId: string) {
    const chatIdValue = targetChatId.trim();
    if (!chatIdValue) { setActionError("请先填写目标群 chatid。"); return; }
    setTestingChatId(chatIdValue);
    setActionError("");
    try {
      const result = await wecomBotApi.test({ chatId: chatIdValue });
      setTestResult({ chatId: result.chatId, code: result.code });
      toast.success({
        title: "测试验证码已发送",
        description: `验证码 ${result.code} 已发送至 ${result.chatId}。请在企业微信中确认哪个群收到了这条验证码，该群就是此 chatid 对应的真实群聊。`,
      });
    } catch (failure) {
      setActionError(getErrorMessage(failure, "测试发送失败"));
    } finally {
      setTestingChatId("");
    }
  }

  const loadSummary = useCallback(async () => {
    setSummaryLoading(true);
    setSummaryError("");
    try {
      const [rules, materialRows] = await Promise.all([
        wecomBotApi.summaryRules(),
        weighingApi.materials().catch(() => [] as Material[]),
      ]);
      setSummaryRules(rules);
      setMaterials(materialRows.filter((material) => material.enabled));
    } catch (failure) {
      setSummaryError(getErrorMessage(failure, "汇总规则加载失败"));
    } finally {
      setSummaryLoading(false);
    }
  }, []);

  useEffect(() => {
    if (canView) void loadSummary();
  }, [canView, loadSummary]);

  async function saveRule() {
    if (!ruleEditing) return;
    const name = ruleEditing.name.trim();
    const pushTime = ruleEditing.pushTime.trim().slice(0, 5);
    const cutoverHour = Number(ruleEditing.cutoverHour);
    if (!name) { setSummaryError("请填写规则名称。"); return; }
    if (!/^\d{2}:\d{2}$/.test(pushTime) || pushTime < `${String(cutoverHour).padStart(2, "0")}:00`) {
      setSummaryError("推送时间必须晚于或等于业务日切点时间。");
      return;
    }
    const input: WecomSummaryRuleInput = {
      name,
      materialId: ruleEditing.materialId ? Number(ruleEditing.materialId) : null,
      cutoverHour,
      pushTime,
      enabled: ruleEditing.enabled,
    };
    if (ruleEditing.id) {
      input.id = ruleEditing.id;
      input.version = ruleEditing.version;
    }
    setRuleSaving(true);
    setSummaryError("");
    try {
      const saved = await wecomBotApi.saveSummaryRule(input);
      setSummaryRules((current) => {
        if (!current) return [saved];
        return current.some((rule) => rule.id === saved.id)
          ? current.map((rule) => rule.id === saved.id ? saved : rule)
          : [...current, saved];
      });
      setRuleEditing(null);
      toast.success(saved.enabled ? "汇总规则已保存并启用" : "汇总规则已保存");
    } catch (failure) {
      setSummaryError(getErrorMessage(failure, "汇总规则保存失败"));
    } finally {
      setRuleSaving(false);
    }
  }

  async function deleteRule(rule: WecomSummaryRule) {
    if (!window.confirm(`确认删除汇总规则「${rule.name}」？`)) return;
    setRuleDeletingId(rule.id);
    setSummaryError("");
    try {
      await wecomBotApi.deleteSummaryRule(rule.id, rule.version);
      setSummaryRules((current) => current?.filter((item) => item.id !== rule.id) ?? []);
      if (ruleEditing?.id === rule.id) setRuleEditing(null);
      toast.success("汇总规则已删除");
    } catch (failure) {
      setSummaryError(getErrorMessage(failure, "汇总规则删除失败"));
    } finally {
      setRuleDeletingId(null);
    }
  }

  if (permissions === null) {
    return <><PageHeader title="企业微信机器人" /><p role="status" className="text-sm text-text-secondary">{permissionError || "正在读取账号权限…"}</p></>;
  }
  if (!canView) {
    return <>
      <PageHeader title="企业微信机器人" />
      {permissionError
        ? <p role="alert" className="rounded-control border border-error-border bg-error-background px-4 py-3 text-sm text-error">无法读取账号权限：{permissionError}。请刷新页面重试。</p>
        : <EmptyState title="无企业微信机器人查看权限" />}
    </>;
  }

  const busy = saving || reconnecting || testingChatId !== "";
  const trimmedChatId = chatId.trim();
  const photoCameras = config?.photoCameras ?? [];
  const textTemplateLabel = wecomTextTemplateOptions.find((option) => option.value === textTemplate)?.label ?? "详细版";
  const textCustomRuneCount = [...textCustomTemplate].length;

  return <div className="space-y-5">
    <PageHeader
      title="企业微信机器人"
      actions={<Button onClick={() => void load(false)} disabled={loading || !config}>
        <RefreshCw className={`h-4 w-4 ${loading ? "animate-spin" : ""}`} aria-hidden />刷新状态
      </Button>}
    />

    {!canManage && <p role="status" className="rounded-control border border-border bg-neutral-background px-4 py-2 text-sm text-text-secondary">当前账号仅可查看企业微信机器人配置和连接状态。</p>}

    {loadError && <div role="alert" className="flex flex-wrap items-center justify-between gap-3 rounded-control border border-error-border bg-error-background px-4 py-3 text-sm text-error">
      <span>{loadError}</span>
      <Button size="sm" onClick={() => void load(true)} disabled={loading}>重新加载配置</Button>
    </div>}

    {!config && !loadError && <p role="status" className="text-sm text-text-secondary">正在加载企业微信机器人配置…</p>}

    {config && <form className="space-y-5" onSubmit={(event) => { event.preventDefault(); if (!canManage || busy) return; void save(); }}>
      <div className="grid gap-5 xl:grid-cols-[minmax(0,1fr)_360px]">
        <div className="space-y-5">
          <ContentCard
            title="机器人配置"
            extra={<StatusTag tone={stateTones[config.connection.state]}>{wecomStateLabels[config.connection.state]}</StatusTag>}
          >
            <div className="space-y-4">
              <div className="flex items-center justify-between gap-4 rounded-control border border-border bg-neutral-background px-3 py-2.5">
                <div>
                  <label htmlFor="wecom-enabled" className="block text-form-label font-medium text-text-primary">启用企业微信通知</label>
                  <p className="mt-0.5 text-helper text-text-tertiary">保存后立即建立长连接，称重事件由本厂直接推送至目标群。</p>
                </div>
                <Switch id="wecom-enabled" aria-label="启用企业微信通知" checked={enabled} disabled={!canManage || busy} onCheckedChange={(checked) => { setEnabled(checked); setActionError(""); }} />
              </div>

              {!config.keyConfigured && <p role="alert" className="rounded-control border border-warning-border bg-warning-background px-3 py-2 text-sm text-warning">
                未配置本地加密密钥 wecom.secret_key，无法保存 Secret 或建立长连接。
              </p>}

              <div className="grid gap-4 sm:grid-cols-2">
                <Field label="BotID" htmlFor="wecom-bot-id" required={enabled} hint="企业微信智能机器人的 BotID；每厂一个机器人。">
                  <Input id="wecom-bot-id" value={botId} maxLength={200} disabled={!canManage || busy} autoComplete="off" spellCheck={false} placeholder="例如：aibotxxxx" onChange={(event) => { setBotId(event.target.value); setActionError(""); }} />
                </Field>
                <Field label="厂名 / 机器人标识" htmlFor="wecom-display-name" hint="用于测试消息抬头，便于在群内区分各厂机器人。">
                  <Input id="wecom-display-name" value={displayName} maxLength={120} disabled={!canManage || busy} autoComplete="off" placeholder="例如：汾池春酒厂过磅通知" onChange={(event) => { setDisplayName(event.target.value); setActionError(""); }} />
                </Field>
                <Field label="目标群 chatid" htmlFor="wecom-chat-id" hint="可先留空并启用机器人，将机器人拉入目标群并 @机器人 后，从右侧「最近会话」填入真实 chatid；企业微信不返回群名称，可发送测试验证码核对。">
                  <Input id="wecom-chat-id" list="wecom-chat-hints" value={chatId} maxLength={200} disabled={!canManage || busy} autoComplete="off" spellCheck={false} placeholder="例如：wrOgQhDgAAxxxx" onChange={(event) => { setChatId(event.target.value); setActionError(""); setTestResult(null); }} />
                  <datalist id="wecom-chat-hints">
                    {config.chatHints.map((hint) => <option key={hint.chatId} value={hint.chatId} label={`${chatTypeLabel(hint.chatType)} ${hint.chatId}`} />)}
                  </datalist>
                  {testResult && testResult.chatId === trimmedChatId && <div role="status" className="mt-2 rounded-control border border-info-border bg-info-background px-3 py-2 text-xs text-info">
                    <p>已向该 chatid 发送测试验证码：<strong className="font-semibold tabular-nums tracking-wider">{testResult.code}</strong></p>
                    <p className="mt-1">请在企业微信中确认哪个群收到了这个验证码；收到验证码的群就是该 chatid 对应的真实群聊。</p>
                  </div>}
                </Field>
                <Field
                  label="Secret"
                  htmlFor="wecom-secret"
                  required={enabled}
                  hint={config.secretConfigured ? `当前状态：${config.secretMasked || "已配置"}；留空保持原值。` : "当前状态：未配置。"}
                >
                  <Input
                    id="wecom-secret"
                    type="password"
                    value={secret}
                    maxLength={512}
                    disabled={!canManage || busy || clearSecret}
                    autoComplete="new-password"
                    placeholder={config.secretConfigured ? "留空保持已配置 Secret" : "请输入机器人 Secret"}
                    onChange={(event) => { setSecret(event.target.value); setActionError(""); }}
                  />
                </Field>
                <Field label="重量通知方式" htmlFor="wecom-weight-format" hint="首磅/回磅的重量通知可选图片或文字；最终磅单图片始终发送。">
                  <Select
                    id="wecom-weight-format"
                    value={weightNotifyFormat}
                    disabled={!canManage || busy}
                    onChange={(event) => { setWeightNotifyFormat(event.target.value === "text" ? "text" : "image"); setActionError(""); }}
                  >
                    <option value="image">图片重量卡</option>
                    <option value="text">文字摘要</option>
                  </Select>
                </Field>
                {weightNotifyFormat === "text" && <Field label="文字模板" htmlFor="wecom-text-template" hint="简洁版为一句话摘要并用加粗突出关键重量，可按档位附带物料、供货方/收货方；详细版展示完整字段。">
                  <Select
                    id="wecom-text-template"
                    value={textTemplate}
                    disabled={!canManage || busy}
                    onChange={(event) => {
                      const next = isWecomTextTemplate(event.target.value) ? event.target.value : "detailed";
                      setTextTemplate(next);
                      if (next === "custom" && !textCustomTemplate.trim()) setTextCustomTemplate(config.textCustomDefault);
                      setActionError("");
                    }}
                  >
                    {wecomTextTemplateOptions.map((option) => <option key={option.value} value={option.value}>{option.label}</option>)}
                  </Select>
                </Field>}
              </div>

              {weightNotifyFormat === "text" && textTemplate === "custom" && <div className="space-y-3">
                <Field label="模板内容" htmlFor="wecom-text-custom-template">
                  <Textarea
                    ref={customTemplateRef}
                    id="wecom-text-custom-template"
                    rows={6}
                    value={textCustomTemplate}
                    disabled={!canManage || busy}
                    spellCheck={false}
                    placeholder="输入文字模板"
                    onChange={(event) => { setTextCustomTemplate(event.target.value); setActionError(""); }}
                  />
                </Field>
                <div className="rounded-control border border-border bg-neutral-background p-3">
                  <div className="mb-2 flex items-center justify-between gap-2">
                    <p className="text-xs font-medium text-text-secondary">可用占位符</p>
                    <span className={`text-xs tabular-nums ${textCustomRuneCount > 2000 ? "text-error" : "text-text-tertiary"}`}>{textCustomRuneCount}/2000</span>
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {config.textPlaceholders.map((item) => <button
                      key={item.key}
                      type="button"
                      disabled={!canManage || busy}
                      title={`{{${item.key}}} · 示例：${item.sample}`}
                      onClick={() => insertTextPlaceholder(item.key)}
                      className="rounded-control border border-border bg-surface px-2 py-1 text-xs text-text-secondary transition-colors hover:border-primary hover:text-text-primary disabled:cursor-not-allowed disabled:opacity-60"
                    >
                      {item.label}
                    </button>)}
                  </div>
                </div>
              </div>}

              {config.secretConfigured && <label className="flex items-center gap-2 text-sm text-text-secondary">
                <Checkbox checked={clearSecret} disabled={!canManage || busy} onChange={(event) => { setClearSecret(event.target.checked); if (event.target.checked) setSecret(""); setActionError(""); }} />
                清除已保存的 Secret
              </label>}

              {actionError && <p role="alert" className="rounded-control border border-error-border bg-error-background px-3 py-2 text-sm text-error">{actionError}</p>}

              {canManage && <div className="flex flex-wrap items-center gap-2 border-t border-border pt-4">
                <Button type="submit" variant="primary" disabled={busy}>{saving ? "正在保存…" : "保存并重连"}</Button>
                <Button type="button" disabled={busy} onClick={() => void reconnect()}>{reconnecting ? "正在重连…" : "重新连接"}</Button>
                <Button type="button" disabled={busy || !trimmedChatId} onClick={() => void testSend(trimmedChatId)}>{testingChatId ? "正在发送…" : "发送测试验证码"}</Button>
              </div>}
            </div>
          </ContentCard>

          <ContentCard
            title="企业微信群消息预览"
            description={`${trimmedChatId || config.chatId ? `发送至当前目标群 ${trimmedChatId || config.chatId} 的效果预览` : "当前通知效果预览"}（示例数据，不会实际发送）`}
            extra={<div className="flex items-center gap-1">
              <Button type="button" size="sm" variant={previewStage === "first" ? "primary" : "secondary"} onClick={() => setPreviewStage("first")}>首磅</Button>
              <Button type="button" size="sm" variant={previewStage === "second" ? "primary" : "secondary"} onClick={() => setPreviewStage("second")}>回磅</Button>
            </div>}
          >
            <div className="rounded-control border border-border bg-[#f2f3f5] p-3 sm:p-4">
              <div className="mx-auto max-w-[400px]">
                <div className="mb-2.5 flex items-center gap-2.5">
                  <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-md bg-[#1f8f6a] text-white"><Bot className="h-5 w-5" aria-hidden /></span>
                  <div className="min-w-0">
                    <p className="truncate text-sm font-medium text-text-primary">{displayName.trim() || "企业微信机器人"}</p>
                    <p className="text-xs text-text-tertiary">企业微信群聊 · {weightNotifyFormat === "image" ? "图片重量卡" : `文字摘要（${textTemplateLabel}）`}</p>
                  </div>
                  <StatusTag tone={previewStage === "second" ? "info" : "neutral"}>{previewStage === "first" ? "首磅通知" : "回磅通知"}</StatusTag>
                </div>
                <div className="rounded-lg border border-border bg-white p-2.5 shadow-sm">
                  {previewLoading && <p role="status" className="px-1 py-10 text-center text-sm text-text-tertiary">正在生成预览…</p>}
                  {!previewLoading && previewError && <p role="alert" className="px-1 py-6 text-center text-sm text-error">{previewError}</p>}
                  {!previewLoading && !previewError && preview && (preview.format === "image" && preview.imageDataUrl
                    ? <img src={preview.imageDataUrl} alt={`${previewStage === "first" ? "首磅" : "回磅"}重量卡预览`} className="mx-auto block w-full max-w-[380px] rounded-lg" />
                    : <div className="space-y-0.5 px-2 py-2 text-sm leading-6 text-text-primary">{renderPreviewText(preview.text || "")}</div>)}
                </div>
                <p className="mt-2 text-center text-[11px] text-text-tertiary">展示当前配置的实际消息效果；图片/文字均使用示例称重数据。</p>
              </div>
            </div>
          </ContentCard>

          <ContentCard
            title="抓拍照片推送"
            extra={photoCameras.length === 0 ? <Button type="button" size="sm" variant="ghost" disabled={loading} onClick={() => void load(false)}>刷新摄像头</Button> : undefined}
          >
            <div className="space-y-4">
              <Field label="照片发送方式" htmlFor="wecom-photo-mode" hint="只影响首磅/回磅事件中的摄像头抓拍照片；重量通知与最终磅单图始终发送。">
                <Select
                  id="wecom-photo-mode"
                  value={photoMode}
                  disabled={!canManage || busy}
                  onChange={(event) => {
                    const nextMode: WecomPhotoMode = event.target.value === "selected" ? "selected" : event.target.value === "none" ? "none" : "all";
                    setPhotoMode(nextMode);
                    setActionError("");
                    if (nextMode === "selected" && photoCameras.length === 0) void load(false);
                  }}
                >
                  <option value="all">发送全部抓拍照片</option>
                  <option value="selected">仅发送所选摄像头</option>
                  <option value="none">不发送抓拍照片</option>
                </Select>
              </Field>

              {photoMode === "selected" && <div className="space-y-3 rounded-control border border-border p-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <p className="text-form-label font-medium text-text-primary">选择要发送照片的摄像头</p>
                  <div className="flex items-center gap-1">
                    <span className="mr-1 text-xs text-text-tertiary">已选 {photoCameraIds.filter((id) => photoCameras.some((camera) => camera.id === id)).length} 个</span>
                    {canManage && photoCameras.length > 0 && <>
                      <Button type="button" size="sm" variant="ghost" disabled={busy} onClick={() => setPhotoCameraIds(photoCameras.map((camera) => camera.id).sort((a, b) => a - b))}>全选</Button>
                      <Button type="button" size="sm" variant="ghost" disabled={busy} onClick={() => setPhotoCameraIds([])}>清空</Button>
                    </>}
                  </div>
                </div>
                {photoCameras.length === 0
                  ? <p className="text-sm text-text-tertiary">暂无可选摄像头。请先在「摄像头管理」添加并启用摄像头，然后点击右上角“刷新摄像头”。</p>
                  : <div className="grid gap-2 sm:grid-cols-2">
                    {photoCameras.map((camera) => <label key={camera.id} className="flex min-w-0 cursor-pointer items-center gap-2 rounded-control border border-border bg-surface px-2.5 py-2 text-sm transition-colors hover:border-primary">
                      <Checkbox
                        checked={photoCameraIds.includes(camera.id)}
                        disabled={!canManage || busy}
                        onChange={(event) => {
                          setPhotoCameraIds((current) => event.target.checked
                            ? [...new Set([...current, camera.id])].sort((a, b) => a - b)
                            : current.filter((id) => id !== camera.id));
                          setActionError("");
                        }}
                      />
                      <span className="min-w-0 flex-1 truncate">{camera.name}</span>
                      {(!camera.enabled || !camera.captureEnabled) && <StatusTag tone="neutral">{!camera.enabled ? "已停用" : "未开启抓拍"}</StatusTag>}
                    </label>)}
                  </div>}
                <p className="text-xs text-text-tertiary">只在摄像头实际抓拍成功时发送；已停用或未开启抓拍的摄像头不会产生照片。</p>
              </div>}
            </div>
          </ContentCard>

          <ContentCard
            title="汇总简报"
            extra={canManage ? <Button
              type="button"
              size="sm"
              disabled={ruleSaving || ruleDeletingId !== null}
              onClick={() => {
                const grains = materials.find((material) => material.name.includes("酒糟"));
                setSummaryError("");
                setRuleEditing({
                  name: grains ? `${grains.name}业务日简报` : "",
                  materialId: grains ? grains.id : "",
                  cutoverHour: grains ? "3" : "0",
                  pushTime: grains ? "03:05" : "00:05",
                  enabled: false,
                });
              }}
            >新增规则</Button> : undefined}
          >
            <div className="space-y-4">
              {summaryError && <p role="alert" className="rounded-control border border-error-border bg-error-background px-3 py-2 text-sm text-error">{summaryError}</p>}
              {summaryLoading && summaryRules === null && <p role="status" className="text-sm text-text-tertiary">正在加载汇总规则…</p>}
              {!summaryLoading && summaryRules?.length === 0 && !ruleEditing && <p className="text-sm text-text-tertiary">暂无汇总规则。</p>}
              {summaryRules && summaryRules.length > 0 && <ul className="space-y-2">
                {summaryRules.map((rule) => <li key={rule.id} className="rounded-control border border-border px-3 py-2">
                  <div className="flex items-start justify-between gap-3">
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <p className="truncate text-sm font-medium text-text-primary">{rule.name}</p>
                        <StatusTag tone={rule.enabled ? "success" : "neutral"}>{rule.enabled ? "已启用" : "已停用"}</StatusTag>
                      </div>
                      <p className="mt-1 text-xs text-text-tertiary">
                        物料：{rule.materialName} · 业务日切点 {String(rule.cutoverHour).padStart(2, "0")}:00 · 推送时间 {rule.pushTime}
                      </p>
                    </div>
                    {canManage && <div className="flex shrink-0 items-center gap-1">
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        disabled={ruleSaving || ruleDeletingId !== null}
                        onClick={() => {
                          setSummaryError("");
                          setRuleEditing({
                            id: rule.id,
                            version: rule.version,
                            name: rule.name,
                            materialId: rule.materialId == null ? "" : String(rule.materialId),
                            cutoverHour: String(rule.cutoverHour),
                            pushTime: rule.pushTime,
                            enabled: rule.enabled,
                          });
                        }}
                      >编辑</Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        disabled={ruleSaving || ruleDeletingId !== null}
                        onClick={() => void deleteRule(rule)}
                      >{ruleDeletingId === rule.id ? "删除中…" : "删除"}</Button>
                    </div>}
                  </div>
                </li>)}
              </ul>}

              {ruleEditing && <div
                className="space-y-4 rounded-control border border-border bg-neutral-background p-3"
                onKeyDown={(event) => { if (event.key === "Enter" && !(event.target instanceof HTMLTextAreaElement)) event.preventDefault(); }}
              >
                <div className="grid gap-4 sm:grid-cols-2">
                  <Field label="规则名称" htmlFor="wecom-summary-name" required>
                    <Input
                      id="wecom-summary-name"
                      value={ruleEditing.name}
                      maxLength={100}
                      disabled={!canManage || ruleSaving}
                      autoComplete="off"
                      placeholder="例如：酒糟业务日简报"
                      onChange={(event) => { setRuleEditing({ ...ruleEditing, name: event.target.value }); setSummaryError(""); }}
                    />
                  </Field>
                  <Field label="物料" htmlFor="wecom-summary-material">
                    <Select
                      id="wecom-summary-material"
                      value={ruleEditing.materialId}
                      disabled={!canManage || ruleSaving}
                      onChange={(event) => { setRuleEditing({ ...ruleEditing, materialId: event.target.value }); setSummaryError(""); }}
                    >
                      <option value="">全部物料</option>
                      {materials.map((material) => <option key={material.id} value={material.id}>{material.name}{material.spec ? ` / ${material.spec}` : ""}</option>)}
                    </Select>
                  </Field>
                  <Field label="业务日切点" htmlFor="wecom-summary-cutover" hint="该时刻之前属于前一天；03:00 表示凌晨 3 点切日。">
                    <Select
                      id="wecom-summary-cutover"
                      value={ruleEditing.cutoverHour}
                      disabled={!canManage || ruleSaving}
                      onChange={(event) => { setRuleEditing({ ...ruleEditing, cutoverHour: event.target.value }); setSummaryError(""); }}
                    >
                      {Array.from({ length: 24 }, (_, hour) => String(hour)).map((hour) => <option key={hour} value={hour}>{hour.padStart(2, "0")}:00</option>)}
                    </Select>
                  </Field>
                  <Field label="推送时间" htmlFor="wecom-summary-push-time" hint="次日该时刻推送前一业务日汇总，需不早于业务日切点。">
                    <Input
                      id="wecom-summary-push-time"
                      type="time"
                      step={60}
                      value={ruleEditing.pushTime}
                      disabled={!canManage || ruleSaving}
                      onChange={(event) => { setRuleEditing({ ...ruleEditing, pushTime: event.target.value }); setSummaryError(""); }}
                    />
                  </Field>
                </div>
                <label className="flex items-center gap-2 text-sm text-text-secondary">
                  <Checkbox
                    checked={ruleEditing.enabled}
                    disabled={!canManage || ruleSaving}
                    onChange={(event) => { setRuleEditing({ ...ruleEditing, enabled: event.target.checked }); setSummaryError(""); }}
                  />
                  启用此汇总规则
                </label>
                {canManage && <div className="flex flex-wrap items-center gap-2 border-t border-border pt-3">
                  <Button type="button" variant="primary" size="sm" disabled={ruleSaving} onClick={() => void saveRule()}>{ruleSaving ? "正在保存…" : "保存规则"}</Button>
                  <Button type="button" size="sm" disabled={ruleSaving} onClick={() => { setRuleEditing(null); setSummaryError(""); }}>取消</Button>
                </div>}
              </div>}
            </div>
          </ContentCard>
        </div>

        <div className="space-y-5">
          <ContentCard title="连接与队列" extra={<StatusTag tone={stateTones[config.connection.state]}>{wecomStateLabels[config.connection.state]}</StatusTag>}>
            <dl className="space-y-2.5 text-sm">
              <div className="flex justify-between gap-3"><dt className="text-text-tertiary">最近连接</dt><dd className="text-right text-text-secondary">{config.connection.lastConnectedAt ? formatDateTime(config.connection.lastConnectedAt) : "—"}</dd></div>
              <div className="flex justify-between gap-3"><dt className="text-text-tertiary">加密密钥</dt><dd><StatusTag tone={config.keyConfigured ? "success" : "warning"}>{config.keyConfigured ? "已配置" : "未配置"}</StatusTag></dd></div>
              <div className="flex justify-between gap-3"><dt className="text-text-tertiary">最近更新</dt><dd className="text-right text-text-secondary">{config.updateTime ? formatDateTime(config.updateTime) : "—"}</dd></div>
              {config.connection.lastError && <div className="rounded-control border border-error-border bg-error-background px-3 py-2 text-error">
                <p className="font-medium">最近错误{config.connection.lastErrorAt ? `（${formatDateTime(config.connection.lastErrorAt)}）` : ""}</p>
                <p className="mt-1 break-words text-xs">{config.connection.lastError}</p>
              </div>}
            </dl>
            <div className="mt-4 grid grid-cols-2 gap-2">
              {[
                ["待发送", config.queue.pending],
                ["发送中", config.queue.sending],
                ["已发送", config.queue.sent],
                ["失败", config.queue.failed],
              ].map(([label, value]) => <div key={label} className="rounded-control border border-border bg-neutral-background px-3 py-2">
                <p className="text-xs text-text-tertiary">{label}</p>
                <p className="mt-0.5 text-lg font-semibold tabular-nums">{value}</p>
              </div>)}
            </div>
          </ContentCard>

          <ContentCard title="最近会话" description="企业微信只返回 chatid，不返回群名称。群成员 @机器人 后会记录在这里；可发送测试验证码在企业微信中核对对应群。">
            {config.chatHints.length === 0
              ? <p className="text-sm text-text-tertiary">暂无最近会话；将机器人拉入目标群并 @机器人 发送一条消息后会在此显示。</p>
              : <ul className="space-y-2">
                {config.chatHints.map((hint) => <li key={hint.chatId} className="rounded-control border border-border px-3 py-2">
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <p className="truncate text-sm font-medium text-text-primary">{chatTypeLabel(hint.chatType)}</p>
                      <code className="mt-0.5 block break-all text-xs text-text-tertiary">{hint.chatId}</code>
                    </div>
                    {canManage && <div className="flex shrink-0 items-center gap-1">
                      <Button type="button" size="sm" variant="ghost" disabled={busy} onClick={() => void testSend(hint.chatId)}>{testingChatId === hint.chatId ? "发送中…" : "测试"}</Button>
                      <Button type="button" size="sm" variant="ghost" disabled={busy} onClick={() => { setChatId(hint.chatId); setActionError(""); if (testResult && testResult.chatId !== hint.chatId) setTestResult(null); }}>填入</Button>
                    </div>}
                  </div>
                  <p className="mt-1 text-xs text-text-tertiary">最近 @机器人：{hint.lastSender || "—"} · {formatDateTime(hint.lastMessageAt)}</p>
                </li>)}
              </ul>}
          </ContentCard>
        </div>
      </div>
    </form>}

  </div>;
}
