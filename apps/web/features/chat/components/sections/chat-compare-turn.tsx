"use client";

import { Check, ScrollText } from "lucide-react";
import { useTranslations } from "next-intl";
import * as React from "react";

import { Button } from "@/components/ui/button";
import { resolveModelOptionLabel } from "@/entities/model";
import {
  type ChatCompareColumn,
  type ChatCompareTurn,
  compareGridColumns,
  currentCompareVersion,
  isLiveMessage,
  isSummarizableAnswer,
  MIN_SUMMARY_ANSWERS,
} from "@/features/chat/model/chat-compare";
import { resolvePersistedPublicID } from "@/features/chat/model/message-submit";
import type { ChatAreaMessage } from "@/features/chat/types/messages";
import { cn } from "@/lib/utils";

type CycleVersion = (direction: "previous" | "next") => void;

/** Several models' answers to one message side by side, with their summary underneath. */
export function ChatCompareTurnView({
  turn,
  busy,
  readOnly,
  renderMessage,
  onSelectMessage,
  onSummarize,
}: {
  turn: ChatCompareTurn;
  busy: boolean;
  readOnly: boolean;
  renderMessage: (message: ChatAreaMessage, onCycleVersion: CycleVersion) => React.ReactNode;
  onSelectMessage?: (message: ChatAreaMessage) => void;
  onSummarize?: (turn: ChatCompareTurn) => void;
}) {
  const t = useTranslations("chat.compare");
  // Browsing an older version of one column does not move the conversation; "continue" does.
  const [viewedVersions, setViewedVersions] = React.useState<Record<string, string>>({});

  const resolveVersion = (column: ChatCompareColumn) => {
    const viewedIndex = column.versions.findIndex((item) => item.publicID === viewedVersions[column.key]);
    const message =
      viewedIndex >= 0 ? column.versions[viewedIndex] : currentCompareVersion(column, turn.selectedPublicID);
    const index = column.versions.indexOf(message);
    const total = column.versions.length;
    return {
      message: {
        ...message,
        branchNavigator:
          total > 1
            ? {
                parentPublicID: message.parentPublicID,
                index: index + 1,
                total,
                canPrevious: index > 0,
                canNext: index < total - 1,
              }
            : undefined,
      },
      onCycle: (direction: "previous" | "next") => {
        const next = column.versions[index + (direction === "previous" ? -1 : 1)];
        if (next) {
          setViewedVersions((current) => ({ ...current, [column.key]: next.publicID }));
        }
      },
    };
  };

  const selectable = (message: ChatAreaMessage) =>
    Boolean(!readOnly && onSelectMessage && !busy && isSummarizableAnswer(message) && resolvePersistedPublicID(message.publicID));
  // Which answer the chat follows keeps moving until every model has finished.
  const generating = [...turn.columns, ...(turn.summary ? [turn.summary] : [])].some((column) => column.versions.some(isLiveMessage));
  const continueControl = (message: ChatAreaMessage) => {
    if (message.publicID === turn.selectedPublicID) {
      return generating ? null : (
        <span className="inline-flex h-6 shrink-0 items-center gap-1 px-1.5 text-[11px] text-muted-foreground">
          <Check className="size-3" strokeWidth={2} aria-hidden="true" />
          {t("current")}
        </span>
      );
    }
    return selectable(message) ? (
      <Button
        type="button"
        variant="ghost"
        className="h-6 shrink-0 rounded-md px-1.5 text-[11px] font-normal text-muted-foreground hover:text-foreground"
        data-screenshot-exclude="true"
        onClick={() => onSelectMessage?.(message)}
      >
        {t("continueFrom")}
      </Button>
    ) : null;
  };

  const columns = turn.columns.map((column) => ({ column, ...resolveVersion(column) }));
  const summary = turn.summary ? resolveVersion(turn.summary) : null;
  const canSummarize =
    !readOnly &&
    !busy &&
    !summary &&
    Boolean(onSummarize) &&
    !columns.some(({ message }) => isLiveMessage(message)) &&
    columns.filter(({ message }) => isSummarizableAnswer(message)).length >= MIN_SUMMARY_ANSWERS;

  return (
    <div className="flex w-full min-w-0 flex-col gap-4" data-chat-compare-turn="">
      {/* Wider than the reading column when the chat area has room, so the answers fit on one screen.
          A wide chat area shows a grid; with two rows each pane scrolls on its own. */}
      <div
        className="ml-[calc((100%-var(--compare-width))/2)] flex w-[var(--compare-width)] snap-x items-stretch gap-3 overflow-x-auto pb-1 [--compare-width:max(100%,min(100cqw-6rem,var(--compare-columns)*28rem))] max-sm:snap-mandatory @3xl:grid @3xl:grid-cols-[repeat(var(--compare-columns),minmax(15rem,1fr))] [[data-screenshot-capturing=true]_&]:flex [[data-screenshot-capturing=true]_&]:flex-wrap [[data-screenshot-capturing=true]_&]:[--compare-width:100%] [.chat-screenshot-selectable_&]:[--compare-width:100%]"
        // Type assertion: CSSProperties does not declare custom properties.
        style={{ "--compare-columns": compareGridColumns(columns.length) } as React.CSSProperties}
      >
        {columns.map(({ column, message, onCycle }) => (
          <section
            key={column.key}
            aria-label={resolveModelOptionLabel(message.platformModelName ?? "")}
            className={cn(
              "relative flex min-w-[min(20rem,88%)] flex-1 sm:min-w-60 snap-start flex-col rounded-xl border px-3.5 pb-3 pt-2",
              columns.length > 3 && "@3xl:max-h-[max(15rem,calc((100svh-14rem)/2))] @3xl:overflow-y-auto [[data-screenshot-capturing=true]_&]:max-h-none",
              message.publicID === turn.selectedPublicID && !generating ? "border-foreground/25" : "border-border/60",
            )}
          >
            <header className="sticky top-0 z-10 mb-1 flex h-7 min-w-0 bg-background items-center justify-between gap-2">
              <span className="min-w-0 truncate text-xs font-medium text-foreground">
                {resolveModelOptionLabel(message.platformModelName ?? "")}
              </span>
              {continueControl(message)}
            </header>
            {renderMessage(message, onCycle)}
          </section>
        ))}
      </div>
      {summary ? (
        <section aria-label={t("summary")} className="w-full min-w-0">
          <header className="mb-1 flex h-7 items-center gap-2">
            <ScrollText className="size-3.5 shrink-0 text-muted-foreground" strokeWidth={1.7} aria-hidden="true" />
            <span className="text-xs font-medium text-foreground">{t("summary")}</span>
            {continueControl(summary.message)}
          </header>
          {renderMessage(summary.message, summary.onCycle)}
        </section>
      ) : canSummarize ? (
        <div data-screenshot-exclude="true">
          <Button type="button" variant="outline" className="h-7 rounded-md text-xs shadow-none" onClick={() => onSummarize?.(turn)}>
            <ScrollText className="size-3.5" strokeWidth={1.7} />
            {t("summarize")}
          </Button>
        </div>
      ) : null}
    </div>
  );
}
