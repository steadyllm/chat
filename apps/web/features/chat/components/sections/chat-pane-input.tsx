"use client";

import { ArrowUp, Square } from "lucide-react";
import { useTranslations } from "next-intl";
import * as React from "react";

import { Button } from "@/components/ui/button";
import type { SendShortcut } from "@/features/settings";
import { isImeComposingKeyEvent, isSendShortcutEvent } from "@/shared/lib/platform-shortcuts";

/** Writes to one window only. */
export function ChatPaneInput({
  modelLabel,
  live,
  ready,
  sendShortcut,
  onSend,
  onStop,
}: {
  modelLabel: string;
  live: boolean;
  // The window has an answer to continue from.
  ready: boolean;
  sendShortcut: SendShortcut;
  // false when nothing was sent; the text then stays.
  onSend: (text: string) => boolean;
  onStop?: () => void;
}) {
  const t = useTranslations("chat.compare");
  const tChat = useTranslations("chat");
  const [text, setText] = React.useState("");
  const composingRef = React.useRef(false);
  const canSend = ready && !live && text.trim().length > 0;
  const send = () => {
    if (canSend && onSend(text)) setText("");
  };

  return (
    <div className="shrink-0 px-2 pb-2 pt-1">
      <div className="flex items-end gap-1 rounded-xl border border-border/60 bg-background py-1 pl-3 pr-1 transition-colors focus-within:border-ring/60">
        <textarea
          rows={1}
          value={text}
          disabled={!ready && !live}
          placeholder={ready || live ? t("paneInputPlaceholder") : t("paneInputWaiting")}
          aria-label={t("paneInputLabel", { model: modelLabel })}
          className="field-sizing-content max-h-28 min-h-7 min-w-0 flex-1 resize-none bg-transparent py-1 text-base leading-5 text-foreground outline-none placeholder:text-muted-foreground disabled:cursor-not-allowed md:text-[13px]"
          onChange={(event) => setText(event.target.value)}
          onCompositionStart={() => {
            composingRef.current = true;
          }}
          onCompositionEnd={() => {
            composingRef.current = false;
          }}
          onKeyDown={(event) => {
            if (isImeComposingKeyEvent(event, composingRef.current) || !isSendShortcutEvent(sendShortcut, event)) {
              return;
            }
            event.preventDefault();
            send();
          }}
        />
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="size-7 shrink-0 rounded-lg text-muted-foreground hover:text-foreground"
          disabled={live ? !onStop : !canSend}
          aria-label={live ? t("stopPane") : tChat("send")}
          onClick={live ? onStop : send}
        >
          {live ? <Square className="size-3 fill-current" /> : <ArrowUp className="size-4" strokeWidth={1.8} />}
        </Button>
      </div>
    </div>
  );
}
