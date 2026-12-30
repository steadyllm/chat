"use client";

import * as React from "react";
import { useChatSession } from "@/features/chat/context/chat-session-context";
import { replacePaneModel, resolvePaneModels } from "@/features/chat/model/chat-compare";
import type { ChatModelOption } from "@/features/chat/types/chat-runtime";
import { isStringArray, parseJSON } from "@/shared/lib/type-guards";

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
 * How many windows a new chat opens with and the model in each. The number of windows returns to
 * one when the page is reloaded, because every extra model is billed; the picked models are
 * remembered, so choosing a layout brings them back.
 */
export function useChatComparePreferences(
  modelOptions: ChatModelOption[],
  selectedPlatformModelName: string,
  setSelectedPlatformModelName: (platformModelName: string) => void,
) {
  const { comparePaneCount } = useChatSession();
  const [pickedModels, setPickedModels] = React.useState<string[]>([]);

  React.useEffect(() => {
    const stored = parseJSON(readStorage(PICKED_MODELS_STORAGE_KEY) ?? "");
    if (isStringArray(stored)) setPickedModels(stored);
  }, []);

  const paneModels = React.useMemo(
    () => resolvePaneModels(modelOptions, selectedPlatformModelName, pickedModels, comparePaneCount),
    [comparePaneCount, modelOptions, pickedModels, selectedPlatformModelName],
  );
  const setPaneModel = React.useCallback(
    (index: number, platformModelName: string) => {
      const [first, ...others] = replacePaneModel(paneModels, index, platformModelName);
      if (first) setSelectedPlatformModelName(first);
      setPickedModels(others);
      writeStorage(PICKED_MODELS_STORAGE_KEY, JSON.stringify(others));
    },
    [paneModels, setSelectedPlatformModelName],
  );
  return { paneCount: comparePaneCount, paneModels, setPaneModel };
}
