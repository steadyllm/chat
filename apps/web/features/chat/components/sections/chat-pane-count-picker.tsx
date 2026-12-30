"use client";

import { Columns2, Columns3, Grid2x2, Grid3x2, Square } from "lucide-react";
import { useTranslations } from "next-intl";

import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useChatSession } from "@/features/chat/context/chat-session-context";
import { cn } from "@/lib/utils";

const PANE_LAYOUTS = [
  { count: 1, icon: Square },
  { count: 2, icon: Columns2 },
  { count: 3, icon: Columns3 },
  { count: 4, icon: Grid2x2 },
  { count: 6, icon: Grid3x2 },
] as const;

/** Chooses how many models answer side by side in the next chat. */
export function ChatPaneCountPicker({ onSelect }: { onSelect?: () => void }) {
  const t = useTranslations("chat.compare");
  const { comparePaneCount, setComparePaneCount } = useChatSession();

  return (
    <fieldset className="flex h-8 w-full min-w-0 items-center justify-between px-1" aria-label={t("paneCount")}>
      {PANE_LAYOUTS.map(({ count, icon: Icon }) => {
        const label = t("panes", { count });
        const selected = comparePaneCount === count;
        return (
          <Tooltip key={count}>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className={cn(
                  "size-7 rounded-md text-muted-foreground hover:bg-sidebar-accent hover:text-sidebar-accent-foreground",
                  selected && "bg-sidebar-accent text-sidebar-accent-foreground",
                )}
                aria-label={label}
                aria-pressed={selected}
                onClick={() => {
                  setComparePaneCount(count);
                  onSelect?.();
                }}
              >
                <Icon className="size-4" strokeWidth={1.6} />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom">{label}</TooltipContent>
          </Tooltip>
        );
      })}
    </fieldset>
  );
}
