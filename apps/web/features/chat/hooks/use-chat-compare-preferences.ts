"use client";

import * as React from "react";
import { useChatSession } from "@/features/chat/context/chat-session-context";
import { resolveCompareModels } from "@/features/chat/model/chat-compare";
import type { ChatModelOption } from "@/features/chat/types/chat-runtime";
import { isStringArray, parseJSON } from "@/shared/lib/type-guards";

const AUTO_SUMMARY_STORAGE_KEY = "deeix-chat:compare-auto-summary:v1";
const PICKED_MODELS_STORAGE_KEY = "deeix-chat:compare-models:v1";

function readStorage(key: string): string | null {
  try {
    return window.localStorage.getItem(key);
  } catch {
    // localStorage may be unavailable in private browsing or strict environments.
    return null;
  }
}

function writeStorage(key: string, value: string) {
  try {
    window.localStorage.setItem(key, value);
  } catch {
    // localStorage may be unavailable in private browsing or strict environments.
  }
}

/**
 * Which other models answer along with the composer's own. The number of panes returns to one when
 * the page is reloaded, because every extra model is billed; the picked models are remembered, so
 * choosing a layout brings them back.
 */
export function useChatComparePreferences(modelOptions: ChatModelOption[], selectedPlatformModelName: string) {
  const { comparePaneCount, setComparePaneCount } = useChatSession();
  const [pickedModels, setPickedModels] = React.useState<string[]>([]);
  const [autoSummary, setAutoSummaryState] = React.useState(true);

  React.useEffect(() => {
    setAutoSummaryState(readStorage(AUTO_SUMMARY_STORAGE_KEY) !== "off");
    const stored = parseJSON(readStorage(PICKED_MODELS_STORAGE_KEY) ?? "");
    if (isStringArray(stored)) setPickedModels(stored);
  }, []);

  const setAutoSummary = React.useCallback((enabled: boolean) => {
    setAutoSummaryState(enabled);
    writeStorage(AUTO_SUMMARY_STORAGE_KEY, enabled ? "on" : "off");
  }, []);

  const setCompareModels = React.useCallback(
    (models: string[]) => {
      setComparePaneCount(models.length + 1);
      // Going back to one pane keeps the picks for the next time.
      if (models.length === 0) return;
      setPickedModels(models);
      writeStorage(PICKED_MODELS_STORAGE_KEY, JSON.stringify(models));
    },
    [setComparePaneCount],
  );

  const compareModels = React.useMemo(
    () => resolveCompareModels(modelOptions, selectedPlatformModelName, pickedModels, comparePaneCount - 1),
    [comparePaneCount, modelOptions, pickedModels, selectedPlatformModelName],
  );
  return { paneCount: comparePaneCount, compareModels, setCompareModels, autoSummary, setAutoSummary };
}
