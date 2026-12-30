"use client";

import { FileDown, LoaderCircle, RefreshCw, Sparkles } from "lucide-react";
import { useLocale, useTranslations } from "next-intl";
import * as React from "react";

import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { resolveModelOptionLabel } from "@/entities/model";
import { ChatMessageThread, type ChatMessageThreadProps } from "@/features/chat/components/sections/chat-area";
import {
  type ChatPaneBoard,
  isLiveMessage,
  isSummarizableAnswer,
  MIN_SUMMARY_ANSWERS,
  summarizablePaneAnswers,
} from "@/features/chat/model/chat-compare";
import { printAnswer } from "@/features/chat/utils/print-answer";
import { CopyActionButton } from "@/shared/components/copy-action";
import { isMobileApp } from "@/shared/platform";

const ACTION_CLASSNAME = "h-7 gap-1.5 rounded-md px-2 text-xs font-normal shadow-none";

/** The button and side panel that consolidate the answers of all windows. */
export function ChatPaneSummary({
  board,
  busy,
  conversationTitle,
  threadProps,
  autoSummary,
  onAutoSummaryChange,
  onSummarize,
}: {
  // null before the first message.
  board: ChatPaneBoard | null;
  busy: boolean;
  conversationTitle: string;
  threadProps: ChatMessageThreadProps;
  autoSummary: boolean;
  onAutoSummaryChange: (enabled: boolean) => void;
  onSummarize: () => void;
}) {
  const t = useTranslations("chat.compare");
  const tMessages = useTranslations("chat.messages");
  const locale = useLocale();
  const switchID = React.useId();
  const contentRef = React.useRef<HTMLDivElement | null>(null);
  const [open, setOpen] = React.useState(false);
  const [viewed, setViewed] = React.useState({ index: 0, total: 0 });
  const [seenID, setSeenID] = React.useState("");

  const summaries = board?.summaries ?? [];
  const newest = summaries.at(-1);
  // An older version stays open until another one is added.
  const shown = viewed.total === summaries.length ? (summaries[viewed.index] ?? newest) : newest;
  const newestLive = Boolean(newest && isLiveMessage(newest));
  const answerCount = board ? summarizablePaneAnswers(board).length : 0;
  const canSummarize = !busy && answerCount >= MIN_SUMMARY_ANSWERS;
  const outdated = Boolean(newest && !newestLive && !board?.summaryCurrent);
  // Only a summary that finished while the page was open is news.
  const newestID = newest?.publicID ?? "";
  const wasLiveRef = React.useRef("");
  const [finishedRun, setFinishedRun] = React.useState("");
  const newestRun = newest?.runID ?? newestID;
  React.useEffect(() => {
    if (newestLive) {
      wasLiveRef.current = newestRun;
    } else if (wasLiveRef.current && wasLiveRef.current === newestRun) {
      wasLiveRef.current = "";
      setFinishedRun(newestRun);
    }
  }, [newestLive, newestRun]);
  React.useEffect(() => {
    if (open) setSeenID(newestRun);
  }, [newestRun, open]);
  const unread = Boolean(finishedRun && finishedRun === newestRun && seenID !== newestRun);

  const onPrint = () => {
    const content = contentRef.current;
    if (!content || !shown) {
      return;
    }
    const models = Array.from(
      new Set((board?.panes ?? []).map((pane) => resolveModelOptionLabel(pane.platformModelName))),
    );
    const date = new Date(shown.createdAt || Date.now()).toLocaleString(locale);
    printAnswer({
      content,
      title: `${conversationTitle} - ${t("summaryTitle")}`,
      subtitle: `${models.join(t("modelSeparator"))} · ${date}`,
    });
  };

  return (
    <>
      <Button
        type="button"
        variant="outline"
        className="h-8 shrink-0 gap-1.5 rounded-lg px-2.5 text-xs font-medium shadow-none"
        onClick={() => setOpen(true)}
      >
        {newestLive ? (
          <LoaderCircle className="size-3.5 animate-spin" strokeWidth={1.8} aria-hidden="true" />
        ) : (
          <Sparkles className="size-3.5 text-primary" strokeWidth={1.8} aria-hidden="true" />
        )}
        {newestLive ? t("summarizing") : t("summaryTitle")}
        {unread ? (
          <>
            <span className="size-1.5 rounded-full bg-primary" aria-hidden="true" />
            <span className="sr-only">{t("summaryReady")}</span>
          </>
        ) : null}
      </Button>

      <Sheet open={open} onOpenChange={setOpen}>
        <SheetContent className="gap-0 sm:max-w-xl" data-chat-summary-panel="">
          <SheetHeader className="shrink-0 gap-1 px-4 pb-3 pt-4 text-left">
            <SheetTitle className="pr-8 text-sm">{t("summaryTitle")}</SheetTitle>
            <SheetDescription className="text-xs leading-5">{t("summaryDescription")}</SheetDescription>
          </SheetHeader>

          <div className="flex shrink-0 flex-wrap items-center gap-1.5 border-b border-border/50 px-4 pb-3">
            {shown && isSummarizableAnswer(shown) ? (
              <>
                <CopyActionButton
                  type="button"
                  variant="outline"
                  className={ACTION_CLASSNAME}
                  value={shown.content}
                  messages={{ copied: tMessages("copied"), failed: tMessages("copyFailed") }}
                  iconClassName="size-3.5"
                >
                  {t("copySummary")}
                </CopyActionButton>
                {/* The phone app's web view has no print dialog. */}
                {isMobileApp() ? null : (
                  <Button type="button" variant="outline" className={ACTION_CLASSNAME} onClick={onPrint}>
                    <FileDown className="size-3.5" strokeWidth={1.7} />
                    {t("exportPDF")}
                  </Button>
                )}
              </>
            ) : null}
            {newest ? (
              <Button
                type="button"
                variant={outdated ? "default" : "outline"}
                className={ACTION_CLASSNAME}
                disabled={!canSummarize}
                onClick={onSummarize}
              >
                <RefreshCw className="size-3.5" strokeWidth={1.7} />
                {outdated ? t("summarizeNew") : t("summarizeAgain")}
              </Button>
            ) : null}
          </div>

          {shown ? (
            <ChatMessageThread
              {...threadProps}
              messages={[shown]}
              busy={isLiveMessage(shown) || busy}
              messageContentRef={contentRef}
              onCycleMessageBranch={(_parent, direction, message) => {
                const index = summaries.findIndex((item) => item.publicID === message.publicID);
                setViewed({ index: index + (direction === "previous" ? -1 : 1), total: summaries.length });
              }}
            />
          ) : (
            <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-4 px-8 text-center">
              <p className="max-w-xs text-xs leading-5 text-muted-foreground">
                {canSummarize ? t("summaryEmpty") : t("summaryUnavailable")}
              </p>
              <Button type="button" className="h-8 rounded-lg text-xs shadow-none" disabled={!canSummarize} onClick={onSummarize}>
                <Sparkles className="size-3.5" strokeWidth={1.8} />
                {t("summarize")}
              </Button>
            </div>
          )}

          <label
            htmlFor={switchID}
            className="flex shrink-0 cursor-pointer items-center justify-between gap-3 border-t border-border/50 px-4 py-3"
          >
            <span className="min-w-0">
              <span className="block text-xs font-medium text-foreground">{t("autoSummary")}</span>
              <span className="block text-[11px] leading-4 text-muted-foreground">{t("autoSummaryDescription")}</span>
            </span>
            <Switch id={switchID} size="sm" checked={autoSummary} onCheckedChange={onAutoSummaryChange} />
          </label>
        </SheetContent>
      </Sheet>
    </>
  );
}
