"use client";

import { Bot, Columns2 } from "lucide-react";
import { useTranslations } from "next-intl";
import * as React from "react";
import { toast } from "sonner";

import { Input } from "@/components/ui/input";
import { InputGroupButton } from "@/components/ui/input-group";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Switch } from "@/components/ui/switch";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { resolveModelOptionLabel } from "@/entities/model";
import { ComposerOptionRow } from "@/features/chat/components/shared/composer-option-row";
import { useChatPopoverAlignOffset } from "@/features/chat/hooks/use-chat-popover-align-offset";
import { isCompareChatModel, MAX_COMPARE_EXTRA_MODELS } from "@/features/chat/model/chat-compare";
import type { ChatModelOption } from "@/features/chat/types/chat-runtime";
import { cn } from "@/lib/utils";

export type ChatCompareSettings = {
  models: string[];
  onModelsChange: (models: string[]) => void;
  autoSummary: boolean;
  onAutoSummaryChange: (enabled: boolean) => void;
};

export function ChatComparePicker({
  modelOptions,
  selectedPlatformModelName,
  settings,
  placementPreference,
  disabled,
}: {
  modelOptions: ChatModelOption[];
  selectedPlatformModelName: string;
  settings: ChatCompareSettings;
  placementPreference: "top" | "bottom";
  disabled: boolean;
}) {
  const t = useTranslations("chat.compare");
  const tComposer = useTranslations("chat.composer");
  const [open, setOpen] = React.useState(false);
  const [query, setQuery] = React.useState("");
  const summarySwitchID = React.useId();
  const popoverShift = useChatPopoverAlignOffset("start");
  const { models, onModelsChange, autoSummary, onAutoSummaryChange } = settings;

  const candidates = React.useMemo(
    () =>
      modelOptions
        .filter((item) => isCompareChatModel(item) && item.platformModelName !== selectedPlatformModelName)
        .map((item) => ({ name: item.platformModelName, label: resolveModelOptionLabel(item.platformModelName) })),
    [modelOptions, selectedPlatformModelName],
  );
  const normalizedQuery = query.trim().toLowerCase();
  const filtered = candidates.filter((item) => item.label.toLowerCase().includes(normalizedQuery));
  const label = models.length > 0 ? t("enabled", { count: models.length + 1 }) : t("title");

  if (candidates.length === 0) {
    return null;
  }

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) setQuery("");
      }}
    >
      <Tooltip>
        <TooltipTrigger asChild>
          <PopoverTrigger asChild>
            <InputGroupButton
              ref={popoverShift.triggerRef}
              type="button"
              variant="ghost"
              size="icon-sm"
              className={cn(
                "relative size-7 rounded-md text-muted-foreground hover:text-foreground sm:size-8",
                models.length > 0 && "bg-primary/10 text-primary hover:bg-primary/10 hover:text-primary",
              )}
              disabled={disabled}
              aria-label={label}
            >
              <Columns2 className="size-4" strokeWidth={1.6} />
              {models.length > 0 ? (
                <span className="absolute -right-0.5 -top-0.5 min-w-3 rounded-full bg-primary px-0.5 text-center text-[8px] font-semibold leading-3 text-primary-foreground">
                  {models.length + 1}
                </span>
              ) : null}
            </InputGroupButton>
          </PopoverTrigger>
        </TooltipTrigger>
        <TooltipContent side="top" className="text-xs">
          {label}
        </TooltipContent>
      </Tooltip>

      <PopoverContent
        ref={popoverShift.contentRef}
        side={placementPreference}
        align="start"
        alignOffset={popoverShift.alignOffset}
        sideOffset={8}
        avoidCollisions={false}
        collisionPadding={8}
        className="flex max-h-[var(--radix-popover-content-available-height)] w-[min(20rem,calc(100vw-1rem))] flex-col p-1.5"
      >
        <div className="flex h-7 shrink-0 items-center justify-between gap-3 px-2 text-[11px] font-medium text-foreground/70">
          <span>{t("title")}</span>
          {models.length > 0 ? (
            <button
              type="button"
              className="text-[11px] leading-none text-foreground/55 outline-none transition-colors hover:text-foreground focus-visible:text-foreground"
              onClick={() => onModelsChange([])}
            >
              {tComposer("clear")}
            </button>
          ) : null}
        </div>
        <p className="shrink-0 px-2 pb-1.5 text-[11px] leading-4 text-muted-foreground">
          {t("description", {
            model: resolveModelOptionLabel(selectedPlatformModelName),
            limit: MAX_COMPARE_EXTRA_MODELS,
          })}
        </p>
        <div className="mx-1 mb-1 shrink-0">
          <Input
            value={query}
            placeholder={t("search")}
            aria-label={t("search")}
            className="h-7 border-0 bg-muted/45 px-2.5 text-xs shadow-none dark:bg-muted/35"
            onChange={(event) => setQuery(event.target.value)}
            onKeyDown={(event) => event.stopPropagation()}
          />
        </div>
        <div className="min-h-0 max-h-60 overflow-y-auto px-0.5">
          {filtered.length > 0 ? (
            filtered.map((item) => {
              const selected = models.includes(item.name);
              return (
                <ComposerOptionRow
                  key={item.name}
                  icon={Bot}
                  label={<span title={item.label}>{item.label}</span>}
                  selected={selected}
                  onClick={() => {
                    if (selected) {
                      onModelsChange(models.filter((name) => name !== item.name));
                      return;
                    }
                    if (models.length >= MAX_COMPARE_EXTRA_MODELS) {
                      toast.error(t("limit", { limit: MAX_COMPARE_EXTRA_MODELS }));
                      return;
                    }
                    onModelsChange([...models, item.name]);
                  }}
                />
              );
            })
          ) : (
            <p className="px-2 py-4 text-center text-xs text-muted-foreground">{t("empty")}</p>
          )}
        </div>
        <label
          htmlFor={summarySwitchID}
          className="mt-1 flex shrink-0 cursor-pointer items-center justify-between gap-3 border-t border-border/50 px-2 pb-1 pt-2"
        >
          <span className="min-w-0">
            <span className="block text-xs font-medium text-foreground">{t("autoSummary")}</span>
            <span className="block text-[11px] leading-4 text-muted-foreground">{t("autoSummaryDescription")}</span>
          </span>
          <Switch id={summarySwitchID} size="sm" checked={autoSummary} onCheckedChange={onAutoSummaryChange} />
        </label>
      </PopoverContent>
    </Popover>
  );
}
