import { readCachedModelOptions } from "@/features/chat/model/chat-model-options-cache";
import {
  controlSelectionsForRequest,
  readRememberedControlSelections,
  withControlSelections,
} from "@/features/chat/model/chat-model-controls";
import { buildChildrenIndex, toBranchKey, withInheritedInputUsage } from "@/features/chat/model/chat-thread";
import { resolvePersistedPublicID } from "@/features/chat/model/message-submit";
import type { ChatModelOption } from "@/features/chat/types/chat-runtime";
import type { ChatAreaMessage } from "@/features/chat/types/messages";
import type { ConversationOptions } from "@/shared/api/conversation-types";

// The composer's own model plus this many others. The server runs at most five paid requests per
// user at once; answers beyond that wait for a free slot.
export const MAX_COMPARE_EXTRA_MODELS = 5;
export const MIN_SUMMARY_ANSWERS = 2;

export type ChatCompareColumn = {
  // Stable across the switch from optimistic to server IDs.
  key: string;
  // The original answer followed by its regenerations, oldest first.
  versions: ChatAreaMessage[];
};

// All answers several models gave to one user message, plus their summary.
export type ChatCompareTurn = {
  key: string;
  userPublicID: string;
  // The answer later messages continue from.
  selectedPublicID: string;
  columns: ChatCompareColumn[];
  summary: ChatCompareColumn | null;
};

export function isCompareChatModel(model: ChatModelOption): boolean {
  return model.kinds.length === 0 || model.kinds.includes("chat");
}

/**
 * The models that answer next to the composer's own: the user's picks that can still answer, then,
 * while panes are left, one model of every vendor not shown yet, then the rest in list order.
 */
export function resolveCompareModels(
  modelOptions: readonly ChatModelOption[],
  selectedPlatformModelName: string,
  pickedModelNames: readonly string[],
  extraPaneCount: number,
): string[] {
  const available = new Map(modelOptions.filter(isCompareChatModel).map((item) => [item.platformModelName, item]));
  const selected = available.get(selectedPlatformModelName);
  if (!selected) {
    return [];
  }
  available.delete(selectedPlatformModelName);
  const limit = Math.min(extraPaneCount, MAX_COMPARE_EXTRA_MODELS);
  const names = new Set(pickedModelNames.filter((name) => available.has(name)));
  const vendors = new Set([selected.vendor, ...Array.from(names, (name) => available.get(name)?.vendor)]);
  if (names.size < limit) {
    for (const [name, model] of available) {
      if (!vendors.has(model.vendor)) {
        vendors.add(model.vendor);
        names.add(name);
      }
    }
    for (const name of available.keys()) names.add(name);
  }
  return Array.from(names).slice(0, limit);
}

/** Panes per row: four answers make a 2 x 2 grid, five or six use rows of three. */
export function compareGridColumns(paneCount: number): number {
  if (paneCount === 4) return 2;
  return Math.min(paneCount, 3);
}

/** Options for a model other than the composer's: what the user last set for it, else its defaults. */
export function resolveModelRequestOptions(model: ChatModelOption): ConversationOptions {
  return withControlSelections(
    readCachedModelOptions(model.platformModelName) ?? model.defaultOptions,
    controlSelectionsForRequest(model.controls, readRememberedControlSelections(model.platformModelName)),
  );
}

export function isLiveMessage(message: ChatAreaMessage): boolean {
  return Boolean(message.isPending || message.isStreaming || message.status?.trim().toLowerCase() === "pending");
}

export function isSummarizableAnswer(message: ChatAreaMessage): boolean {
  const status = message.status?.trim().toLowerCase() || "success";
  return (
    !isLiveMessage(message) &&
    (status === "success" || status === "interrupted") &&
    Boolean(message.content.trim()) &&
    Boolean(resolvePersistedPublicID(message.publicID))
  );
}

/** The version of a column in use: the one the conversation continues from, else the newest. */
export function currentCompareVersion(column: ChatCompareColumn, selectedPublicID: string): ChatAreaMessage {
  return column.versions.find((item) => item.publicID === selectedPublicID) ?? column.versions[column.versions.length - 1];
}

function buildCompareTurn(user: ChatAreaMessage, selected: ChatAreaMessage, siblings: ChatAreaMessage[]): ChatCompareTurn {
  const byPublicID = new Map(siblings.map((item) => [item.publicID, item]));
  const resolveRoot = (item: ChatAreaMessage) => {
    const visited = new Set<string>();
    let current = item;
    while (current.branchReason === "retry" && !visited.has(current.publicID)) {
      visited.add(current.publicID);
      const source = byPublicID.get(current.sourcePublicID?.trim() || "");
      if (!source) break;
      current = source;
    }
    return current;
  };

  const columns = new Map<string, ChatCompareColumn>();
  let summary: ChatCompareColumn | null = null;
  for (const sibling of siblings) {
    const item = withInheritedInputUsage(sibling, user);
    const root = resolveRoot(sibling);
    if (root.branchReason === "summary") {
      summary = summary ?? { key: "summary", versions: [] };
      summary.versions.push(item);
      continue;
    }
    const column = columns.get(root.publicID) ?? { key: root.key, versions: [] };
    column.versions.push(item);
    columns.set(root.publicID, column);
  }
  return {
    key: `compare-${user.key}`,
    userPublicID: user.publicID,
    selectedPublicID: selected.publicID,
    columns: Array.from(columns.values()),
    summary,
  };
}

/** The visible messages plus every compared answer that is on screen with them. */
export function withComparedMessages(
  messages: ChatAreaMessage[],
  turns: ReadonlyMap<string, ChatCompareTurn> | undefined,
): ChatAreaMessage[] {
  if (!turns || turns.size === 0) {
    return messages;
  }
  return messages.flatMap((message) => {
    const turn = turns.get(message.publicID);
    if (!turn) {
      return [message];
    }
    const answers = [...turn.columns, ...(turn.summary ? [turn.summary] : [])].flatMap((column) => column.versions);
    return answers.map((item) => (item.publicID === message.publicID ? message : item));
  });
}

/** Compare turns on the visible branch, keyed by the public ID of the visible answer they replace. */
export function buildCompareTurns(
  combinedMessages: ChatAreaMessage[],
  visibleMessages: ChatAreaMessage[],
): ReadonlyMap<string, ChatCompareTurn> {
  const turns = new Map<string, ChatCompareTurn>();
  if (!combinedMessages.some((item) => item.branchReason === "compare")) {
    return turns;
  }
  const children = buildChildrenIndex(combinedMessages);
  for (let index = 1; index < visibleMessages.length; index += 1) {
    const selected = visibleMessages[index];
    const user = visibleMessages[index - 1];
    if (selected.role !== "assistant" || user.role !== "user") {
      continue;
    }
    const siblings = (children.get(toBranchKey(selected.parentPublicID)) ?? []).filter((item) => item.role === "assistant");
    if (siblings.some((item) => item.branchReason === "compare")) {
      turns.set(selected.publicID, buildCompareTurn(user, selected, siblings));
    }
  }
  return turns;
}
