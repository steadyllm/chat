"use client";

import * as React from "react";
import { useTranslations } from "next-intl";
import { toast } from "sonner";

import {
  listAdminSettingsByNamespace,
  patchAdminSettings,
  testAdminErrorAlert,
  type AdminErrorAlertTestResult,
} from "@/features/admin/api";
import { resolveAdminErrorMessage } from "@/features/admin/utils/admin-error";
import type { PatchSettingItem } from "@/shared/api/settings-types";
import { resolveAccessToken } from "@/shared/auth/resolve-access-token";

const ALERT_NAMESPACE = "alert";

export type ErrorAlertForm = {
  enabled: boolean;
  intervalMinutes: string;
  threshold: string;
  emailRecipients: string;
  // webhookURL holds a newly typed URL only; the saved one is never sent back to the browser.
  webhookURL: string;
  ignoredErrorCodes: string;
};

const DEFAULT_FORM: ErrorAlertForm = {
  enabled: false,
  intervalMinutes: "5",
  threshold: "1",
  emailRecipients: "",
  webhookURL: "",
  ignoredErrorCodes: "",
};

const FIELD_KEYS = {
  enabled: "error_alert_enabled",
  intervalMinutes: "error_alert_interval_minutes",
  threshold: "error_alert_threshold",
  emailRecipients: "error_alert_email_recipients",
  webhookURL: "error_alert_webhook_url",
  ignoredErrorCodes: "error_alert_ignored_error_codes",
} as const satisfies Record<keyof ErrorAlertForm, string>;

function formFromSettings(items: { key: string; value: string }[]): ErrorAlertForm {
  const values = new Map(items.map((item) => [item.key, item.value]));
  return {
    enabled: values.get(FIELD_KEYS.enabled) === "true",
    intervalMinutes: values.get(FIELD_KEYS.intervalMinutes) || DEFAULT_FORM.intervalMinutes,
    threshold: values.get(FIELD_KEYS.threshold) || DEFAULT_FORM.threshold,
    emailRecipients: values.get(FIELD_KEYS.emailRecipients) ?? "",
    webhookURL: "",
    ignoredErrorCodes: values.get(FIELD_KEYS.ignoredErrorCodes) ?? "",
  };
}

function patchItems(form: ErrorAlertForm, saved: ErrorAlertForm, clearWebhook: boolean): PatchSettingItem[] {
  const items: PatchSettingItem[] = [];
  const push = (field: keyof ErrorAlertForm, value: string) => {
    items.push({ namespace: ALERT_NAMESPACE, key: FIELD_KEYS[field], value });
  };
  if (form.enabled !== saved.enabled) push("enabled", String(form.enabled));
  if (form.intervalMinutes.trim() !== saved.intervalMinutes) push("intervalMinutes", form.intervalMinutes.trim());
  if (form.threshold.trim() !== saved.threshold) push("threshold", form.threshold.trim());
  if (form.emailRecipients.trim() !== saved.emailRecipients) push("emailRecipients", form.emailRecipients.trim());
  if (form.ignoredErrorCodes.trim() !== saved.ignoredErrorCodes) push("ignoredErrorCodes", form.ignoredErrorCodes.trim());
  if (clearWebhook) {
    items.push({ namespace: ALERT_NAMESPACE, key: FIELD_KEYS.webhookURL, value: "", clear: true });
  } else if (form.webhookURL.trim()) {
    push("webhookURL", form.webhookURL.trim());
  }
  return items;
}

// useAdminLogsErrorAlert loads, edits, saves and tests the error alert settings shown on the logs page.
export function useAdminLogsErrorAlert(open: boolean) {
  const t = useTranslations("adminLogs.errorAlert");
  const [form, setForm] = React.useState<ErrorAlertForm>(DEFAULT_FORM);
  const [saved, setSaved] = React.useState<ErrorAlertForm>(DEFAULT_FORM);
  const [webhookConfigured, setWebhookConfigured] = React.useState(false);
  const [clearWebhook, setClearWebhook] = React.useState(false);
  const [loading, setLoading] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [testing, setTesting] = React.useState(false);
  const [testResult, setTestResult] = React.useState<AdminErrorAlertTestResult | null>(null);

  const applyLoaded = React.useCallback((items: { key: string; value: string; configured: boolean }[]) => {
    const next = formFromSettings(items);
    setForm(next);
    setSaved(next);
    setClearWebhook(false);
    setWebhookConfigured(items.some((item) => item.key === FIELD_KEYS.webhookURL && item.configured));
  }, []);

  const load = React.useCallback(async () => {
    setLoading(true);
    setTestResult(null);
    try {
      const token = await resolveAccessToken();
      if (!token) {
        toast.error(t("toast.sessionExpired"));
        return;
      }
      applyLoaded(await listAdminSettingsByNamespace(token, ALERT_NAMESPACE));
    } catch (error) {
      toast.error(t("toast.loadFailed"), { description: resolveAdminErrorMessage(error) });
    } finally {
      setLoading(false);
    }
  }, [applyLoaded, t]);

  React.useEffect(() => {
    if (open) void load();
  }, [load, open]);

  const dirty = patchItems(form, saved, clearWebhook).length > 0;
  const hasChannel = Boolean(form.emailRecipients.trim()) || Boolean(form.webhookURL.trim()) || (webhookConfigured && !clearWebhook);

  const save = React.useCallback(async () => {
    const items = patchItems(form, saved, clearWebhook);
    if (items.length === 0) return;
    setSaving(true);
    try {
      const token = await resolveAccessToken();
      if (!token) {
        toast.error(t("toast.sessionExpired"));
        return;
      }
      const grouped = await patchAdminSettings(token, { items });
      applyLoaded(grouped[ALERT_NAMESPACE] ?? []);
      setTestResult(null);
      toast.success(t("toast.saved"));
    } catch (error) {
      toast.error(t("toast.saveFailed"), { description: resolveAdminErrorMessage(error) });
    } finally {
      setSaving(false);
    }
  }, [applyLoaded, clearWebhook, form, saved, t]);

  const sendTest = React.useCallback(async () => {
    setTesting(true);
    setTestResult(null);
    try {
      const token = await resolveAccessToken();
      if (!token) {
        toast.error(t("toast.sessionExpired"));
        return;
      }
      const result = await testAdminErrorAlert(token);
      setTestResult(result);
      if (result.channels.every((item) => item.ok)) {
        toast.success(t("toast.testSent"));
      } else {
        toast.error(t("toast.testPartlyFailed"));
      }
    } catch (error) {
      toast.error(t("toast.testFailed"), { description: resolveAdminErrorMessage(error) });
    } finally {
      setTesting(false);
    }
  }, [t]);

  const updateField = React.useCallback(<K extends keyof ErrorAlertForm>(field: K, value: ErrorAlertForm[K]) => {
    setForm((current) => ({ ...current, [field]: value }));
    if (field === "webhookURL" && typeof value === "string" && value.trim()) setClearWebhook(false);
  }, []);

  return {
    form,
    updateField,
    webhookConfigured,
    clearWebhook,
    setClearWebhook,
    loading,
    saving,
    testing,
    testResult,
    dirty,
    hasChannel,
    save,
    sendTest,
  };
}
