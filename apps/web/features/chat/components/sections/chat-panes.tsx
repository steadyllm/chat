"use client";

import { useTranslations } from "next-intl";
import * as React from "react";

import { resolveModelOptionLabel } from "@/entities/model";
import { ChatMessageThread, type ChatMessageThreadProps } from "@/features/chat/components/sections/chat-area";
import { ChatPaneHeader, type ChatPaneModelMenu } from "@/features/chat/components/sections/chat-pane-header";
import { ChatPaneInput } from "@/features/chat/components/sections/chat-pane-input";
import { compareGridColumns } from "@/features/chat/model/chat-compare";
import type { SendShortcut } from "@/features/settings";
import { cn } from "@/lib/utils";
import { UIBlockActionsProvider, useUIBlockActions } from "@/shared/components/markdown/ui-blocks";

export type ChatPaneItem = {
  key: string;
  platformModelName: string;
  live: boolean;
  // Has an answer that a message to this window alone can continue from.
  ready: boolean;
  // null before the first message.
  thread: ChatMessageThreadProps | null;
  onModelChange: (platformModelName: string) => void;
  onShare?: () => void;
  onSend: (text: string) => boolean;
  // Absent while the window still waits for a free slot: there is nothing to stop yet.
  onStop?: () => void;
};

/** Buttons inside a message continue the window the message is in. */
export function PaneUIBlockActions({ item, children }: { item: ChatPaneItem; children: React.ReactNode }) {
  const { prefill } = useUIBlockActions();
  const { live, onSend, ready } = item;
  const actions = React.useMemo(
    () => ({ ask: (text: string) => void onSend(text), prefill, busy: live || !ready }),
    [live, onSend, prefill, ready],
  );
  return <UIBlockActionsProvider actions={actions}>{children}</UIBlockActionsProvider>;
}

function ChatPaneSection({
  item,
  menu,
  sendShortcut,
  triggerID,
  maximized,
  covered,
  onToggleMaximized,
}: {
  item: ChatPaneItem;
  menu: ChatPaneModelMenu;
  sendShortcut: SendShortcut;
  triggerID: string;
  maximized: boolean;
  covered: boolean;
  onToggleMaximized: () => void;
}) {
  const t = useTranslations("chat.compare");
  const modelLabel = resolveModelOptionLabel(item.platformModelName);
  const { live, onSend, ready } = item;

  return (
    <section
      aria-label={modelLabel}
      data-chat-pane=""
      inert={covered}
      className={cn(
        "relative flex min-h-0 min-w-0 flex-col overflow-hidden rounded-xl border border-border/60 bg-background",
        "w-[calc(100%-2rem)] shrink-0 snap-center @2xl:w-auto",
        // Covers the other windows instead of resizing them, so they keep their scroll position.
        maximized && "absolute inset-x-3 bottom-2 top-0 z-20 w-auto @2xl:inset-x-0",
      )}
    >
      <ChatPaneHeader
        menu={menu}
        platformModelName={item.platformModelName}
        triggerID={triggerID}
        live={live}
        maximized={maximized}
        onModelChange={item.onModelChange}
        onShare={item.onShare}
        onToggleMaximized={onToggleMaximized}
      />
      <PaneUIBlockActions item={item}>
        {item.thread ? (
          // The usage figures take several lines in a narrow window.
          <ChatMessageThread {...item.thread} {...(maximized ? {} : { showLatency: false, showTokenUsage: false })} />
        ) : (
          <div className="flex min-h-0 flex-1 items-center justify-center px-4 text-center text-xs leading-5 text-muted-foreground">
            {t("emptyPane")}
          </div>
        )}
      </PaneUIBlockActions>
      <ChatPaneInput
        modelLabel={modelLabel}
        live={live}
        ready={ready}
        sendShortcut={sendShortcut}
        onSend={onSend}
        onStop={item.onStop}
      />
    </section>
  );
}

/** One window per model. Phones swipe between them, wider areas show them all in a grid. */
export function ChatPanes({
  items,
  menu,
  sendShortcut,
}: {
  items: ChatPaneItem[];
  menu: ChatPaneModelMenu;
  sendShortcut: SendShortcut;
}) {
  const [maximizedIndex, setMaximizedIndex] = React.useState<number | null>(null);
  const maximized = maximizedIndex !== null && maximizedIndex < items.length ? maximizedIndex : null;
  const triggerPrefix = React.useId();

  React.useEffect(() => {
    if (maximized === null) {
      return;
    }
    const onKeyDown = (event: KeyboardEvent) => {
      // Menus and dialogs opened from the window close first.
      if (event.key === "Escape" && !event.defaultPrevented && !document.querySelector("[role='dialog'], [role='menu']")) {
        setMaximizedIndex(null);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [maximized]);

  return (
    <div className="@container relative min-h-0 flex-1">
      <div
        className="flex h-full snap-x snap-mandatory gap-2 overflow-x-auto px-3 pb-2 scrollbar-none @2xl:grid @2xl:auto-rows-[minmax(0,1fr)] @2xl:grid-cols-[repeat(var(--pane-columns),minmax(0,1fr))] @2xl:overflow-visible @2xl:px-0"
        // Type assertion: CSSProperties does not declare custom properties.
        style={{ "--pane-columns": compareGridColumns(items.length) } as React.CSSProperties}
      >
        {items.map((item, index) => (
          <ChatPaneSection
            // Panes never change places, and a new window's key changes with its first answer.
            key={index}
            item={item}
            menu={menu}
            sendShortcut={sendShortcut}
            triggerID={`${triggerPrefix}-model-${index}`}
            maximized={maximized === index}
            covered={maximized !== null && maximized !== index}
            onToggleMaximized={() => setMaximizedIndex(maximized === index ? null : index)}
          />
        ))}
      </div>
    </div>
  );
}
