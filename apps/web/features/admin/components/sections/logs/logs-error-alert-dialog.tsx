"use client";

import { CheckCircle2, XCircle } from "lucide-react";
import { useTranslations } from "next-intl";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { SpinnerLabel } from "@/components/ui/spinner";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { useAdminLogsErrorAlert } from "@/features/admin/hooks/use-admin-logs-error-alert";

function FieldBlock({ label, hint, children }: { label: string; hint?: string; children: React.ReactNode }) {
  return (
    <div className="space-y-1">
      <p className="text-xs font-normal text-muted-foreground">{label}</p>
      {children}
      {hint ? <p className="text-xs text-muted-foreground/80">{hint}</p> : null}
    </div>
  );
}

// ErrorAlertDialog edits the error alert settings and sends a test alert through the saved channels.
export function ErrorAlertDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const t = useTranslations("adminLogs.errorAlert");
  const commonT = useTranslations("common.actions");
  const alert = useAdminLogsErrorAlert(open);
  const busy = alert.loading || alert.saving || alert.testing;

  return (
    <Dialog open={open} onOpenChange={(next) => { if (!alert.saving) onOpenChange(next); }}>
      <DialogContent className="w-[calc(100vw-2rem)] gap-0 overflow-hidden p-0 sm:max-w-[560px]">
        <DialogHeader className="shrink-0 px-4 py-4">
          <DialogTitle>{t("title")}</DialogTitle>
          <DialogDescription>{t("description")}</DialogDescription>
        </DialogHeader>

        <form
          className="flex min-h-0 flex-col"
          onSubmit={(event) => {
            event.preventDefault();
            void alert.save();
          }}
        >
          <div className="max-h-[min(70vh,620px)] space-y-4 overflow-y-auto px-4 py-2">
            <div className="flex items-center justify-between gap-4 rounded-md border px-3 py-2.5">
              <div className="min-w-0">
                <p className="text-sm font-medium">{t("fields.enabled.label")}</p>
                <p className="text-xs text-muted-foreground">{t("fields.enabled.description")}</p>
              </div>
              <Switch
                checked={alert.form.enabled}
                onCheckedChange={(checked) => alert.updateField("enabled", checked)}
                disabled={busy}
                aria-label={t("fields.enabled.label")}
              />
            </div>

            <div className="grid grid-cols-2 gap-4">
              <FieldBlock label={t("fields.intervalMinutes.label")} hint={t("fields.intervalMinutes.description")}>
                <Input
                  type="number"
                  min={1}
                  max={1440}
                  inputMode="numeric"
                  value={alert.form.intervalMinutes}
                  onChange={(event) => alert.updateField("intervalMinutes", event.target.value)}
                  disabled={busy}
                />
              </FieldBlock>
              <FieldBlock label={t("fields.threshold.label")} hint={t("fields.threshold.description")}>
                <Input
                  type="number"
                  min={1}
                  max={100000}
                  inputMode="numeric"
                  value={alert.form.threshold}
                  onChange={(event) => alert.updateField("threshold", event.target.value)}
                  disabled={busy}
                />
              </FieldBlock>
            </div>

            <FieldBlock label={t("fields.emailRecipients.label")} hint={t("fields.emailRecipients.description")}>
              <Input
                value={alert.form.emailRecipients}
                placeholder="ops@example.com, oncall@example.com"
                onChange={(event) => alert.updateField("emailRecipients", event.target.value)}
                disabled={busy}
              />
            </FieldBlock>

            <FieldBlock label={t("fields.webhookURL.label")} hint={t("fields.webhookURL.description")}>
              <div className="flex gap-2">
                <Input
                  type="password"
                  autoComplete="off"
                  value={alert.form.webhookURL}
                  placeholder={
                    alert.webhookConfigured && !alert.clearWebhook
                      ? t("fields.webhookURL.configuredPlaceholder")
                      : "https://open.feishu.cn/open-apis/bot/v2/hook/…"
                  }
                  onChange={(event) => alert.updateField("webhookURL", event.target.value)}
                  disabled={busy}
                />
                {alert.webhookConfigured && !alert.clearWebhook && !alert.form.webhookURL ? (
                  <Button type="button" variant="outline" onClick={() => alert.setClearWebhook(true)} disabled={busy}>
                    {t("fields.webhookURL.clear")}
                  </Button>
                ) : null}
              </div>
              {alert.clearWebhook ? (
                <p className="text-xs text-destructive">{t("fields.webhookURL.willClear")}</p>
              ) : null}
            </FieldBlock>

            <FieldBlock label={t("fields.ignoredErrorCodes.label")} hint={t("fields.ignoredErrorCodes.description")}>
              <Textarea
                rows={2}
                value={alert.form.ignoredErrorCodes}
                placeholder="upstream.timeout, chat.stream_interrupted"
                onChange={(event) => alert.updateField("ignoredErrorCodes", event.target.value)}
                disabled={busy}
              />
            </FieldBlock>

            {alert.testResult ? (
              <div className="space-y-1.5 rounded-md border px-3 py-2.5 text-xs">
                <p className="font-medium">{t("test.resultTitle")}</p>
                {alert.testResult.channels.map((item) => (
                  <div key={item.channel} className="flex items-start gap-1.5">
                    {item.ok ? (
                      <CheckCircle2 className="mt-px size-3.5 shrink-0 text-emerald-600" />
                    ) : (
                      <XCircle className="mt-px size-3.5 shrink-0 text-destructive" />
                    )}
                    <span className="min-w-0 break-words">
                      {t("test.line", {
                        channel: t(`test.channels.${item.channel}`),
                        result: item.ok ? t("test.ok") : item.error || t("test.failed"),
                      })}
                    </span>
                  </div>
                ))}
              </div>
            ) : null}
          </div>

          <DialogFooter className="shrink-0 items-center px-4 py-3 sm:justify-between">
            <p className="text-xs text-muted-foreground">
              {alert.dirty ? t("test.saveFirst") : !alert.hasChannel ? t("test.noChannel") : ""}
            </p>
            <div className="flex gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={() => void alert.sendTest()}
                disabled={busy || alert.dirty || !alert.hasChannel}
              >
                {alert.testing ? <SpinnerLabel>{t("test.sending")}</SpinnerLabel> : t("test.send")}
              </Button>
              <Button type="submit" disabled={busy || !alert.dirty}>
                {alert.saving ? <SpinnerLabel>{commonT("saving")}</SpinnerLabel> : commonT("save")}
              </Button>
            </div>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
