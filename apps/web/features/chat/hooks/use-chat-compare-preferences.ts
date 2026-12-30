"use client";

import * as React from "react";
import { resolveCompareModels } from "@/features/chat/model/chat-compare";
import type { ChatModelOption } from "@/features/chat/types/chat-runtime";

const AUTO_SUMMARY_STORAGE_KEY = "deeix-chat:compare-auto-summary:v1";

/**
 * Which other models answer along with the composer's own. The choice lasts until the page is
 * reloaded, because every extra model is billed; only the summary switch is remembered.
 */
export function useChatComparePreferences(modelOptions: ChatModelOption[], selectedPlatformModelName: string) {
  const [modelNames, setCompareModels] = React.useState<string[]>([]);
  const [autoSummary, setAutoSummaryState] = React.useState(true);

  React.useEffect(() => {
    try {
      setAutoSummaryState(window.localStorage.getItem(AUTO_SUMMARY_STORAGE_KEY) !== "off");
    } catch {
      // localStorage may be unavailable in private browsing or strict environments.
    }
  }, []);

  const setAutoSummary = React.useCallback((enabled: boolean) => {
    setAutoSummaryState(enabled);
    try {
      window.localStorage.setItem(AUTO_SUMMARY_STORAGE_KEY, enabled ? "on" : "off");
    } catch {
      // localStorage may be unavailable in private browsing or strict environments.
    }
  }, []);

  const compareModels = React.useMemo(
    () => resolveCompareModels(modelOptions, selectedPlatformModelName, modelNames),
    [modelNames, modelOptions, selectedPlatformModelName],
  );
  return { compareModels, setCompareModels, autoSummary, setAutoSummary };
}
