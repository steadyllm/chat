"use client";

import { LoaderCircle, Maximize2, Minimize2, Share2 } from "lucide-react";
import { useTranslations } from "next-intl";
import * as React from "react";

import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import type { BillingDisplayCurrency } from "@/entities/billing";
import { ChatModelControls } from "@/features/chat/components/sections/chat-model-controls";
import { ChatModelPicker } from "@/features/chat/components/sections/chat-model-picker";
import { useChatModelControlState } from "@/features/chat/hooks/use-chat-model-control-state";
import { useChatModelOptionState } from "@/features/chat/hooks/use-chat-model-option-state";
import {
  hasProviderTool,
  nativeToolVisualOptionsFromConfigs,
  setProviderToolEnabled,
} from "@/features/chat/model/chat-native-tools";
import type { ChatModelOption } from "@/features/chat/types/chat-runtime";
import type { ModelOptionPolicy } from "@/entities/model";

export type ChatPaneModelMenu = {
  modelOptions: ChatModelOption[];
  modelOptionPolicy: ModelOptionPolicy | null;
  modelsLoading: boolean;
  billingDisplayCurrency: BillingDisplayCurrency;
  billingDisplayUsdToCnyRate: number | null;
  billingEnabled: boolean;
  onModelCatalogRefresh: () => void | Promise<void>;
  refreshModelOption: (platformModelName: string) => Promise<ChatModelOption | null>;
};

const NO_PLACEMENTS = {};
const ignorePlacements = (): undefined => undefined;

/** Reasoning effort, web search and the like for one window's model; requests read what is stored here. */
function ChatPaneModelSettings({ menu, model }: { menu: ChatPaneModelMenu; model: ChatModelOption }) {
  const { options, setModelOptions } = useChatModelOptionState({
    selectedModel: model,
    selectedPlatformModelName: model.platformModelName,
    chatPreferencesLoaded: true,
    reuseModelOptions: true,
    refreshModelOption: menu.refreshModelOption,
  });
  const { controls, selections, setControlValue } = useChatModelControlState(model);
  const nativeTools = React.useMemo(
    () =>
      nativeToolVisualOptionsFromConfigs(
        model.nativeTools,
        model.nativeToolKeys,
        menu.modelOptionPolicy?.nativeTools ?? [],
        model.protocols,
      ),
    [menu.modelOptionPolicy?.nativeTools, model],
  );
  if (controls.length === 0 && nativeTools.length === 0) {
    return null;
  }
  return (
    <ChatModelControls
      menuOnly
      controls={controls}
      selections={selections}
      nativeTools={nativeTools}
      isNativeToolEnabled={(tool) => hasProviderTool(options, tool.variants)}
      placements={NO_PLACEMENTS}
      disabled={menu.modelsLoading}
      placementPreference="bottom"
      onControlChange={setControlValue}
      onNativeToolChange={(tool, enabled) =>
        setModelOptions((current) => setProviderToolEnabled(current, tool.variants, enabled))
      }
      onPlacementsChange={ignorePlacements}
    />
  );
}

function HeaderButton({ label, onClick, children }: { label: string; onClick: () => void; children: React.ReactNode }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="size-7 rounded-md text-muted-foreground hover:text-foreground"
          aria-label={label}
          onClick={onClick}
        >
          {children}
        </Button>
      </TooltipTrigger>
      <TooltipContent side="bottom" className="text-xs">{label}</TooltipContent>
    </Tooltip>
  );
}

export function ChatPaneHeader({
  menu,
  platformModelName,
  triggerID,
  live,
  maximized,
  onModelChange,
  onShare,
  onToggleMaximized,
}: {
  menu: ChatPaneModelMenu;
  platformModelName: string;
  triggerID: string;
  live: boolean;
  maximized: boolean;
  onModelChange: (platformModelName: string) => void;
  onShare?: () => void;
  onToggleMaximized: () => void;
}) {
  const t = useTranslations("chat.compare");
  const model = menu.modelOptions.find((item) => item.platformModelName === platformModelName);

  return (
    <header className="flex h-10 shrink-0 items-center gap-0.5 border-b border-border/50 pl-1.5 pr-1.5">
      <div className="flex min-w-0 flex-1 items-center gap-1.5">
        <div className="min-w-0">
          <ChatModelPicker
            modelOptions={menu.modelOptions}
            billingDisplayCurrency={menu.billingDisplayCurrency}
            billingDisplayUsdToCnyRate={menu.billingDisplayUsdToCnyRate}
            billingEnabled={menu.billingEnabled}
            selectedPlatformModelName={platformModelName}
            loading={menu.modelsLoading && !model}
            disabled={live}
            onModelCatalogRefresh={menu.onModelCatalogRefresh}
            onModelChange={onModelChange}
            placementPreference="bottom"
            align="start"
            triggerID={triggerID}
          />
        </div>
        {live ? <LoaderCircle className="size-3.5 shrink-0 animate-spin text-muted-foreground" strokeWidth={1.8} aria-hidden="true" /> : null}
      </div>
      {model ? <ChatPaneModelSettings key={model.platformModelName} menu={menu} model={model} /> : null}
      {onShare ? (
        <HeaderButton label={t("sharePane")} onClick={onShare}>
          <Share2 className="size-3.5" strokeWidth={1.7} />
        </HeaderButton>
      ) : null}
      <HeaderButton label={maximized ? t("restorePane") : t("maximizePane")} onClick={onToggleMaximized}>
        {maximized ? <Minimize2 className="size-3.5" strokeWidth={1.7} /> : <Maximize2 className="size-3.5" strokeWidth={1.7} />}
      </HeaderButton>
    </header>
  );
}
