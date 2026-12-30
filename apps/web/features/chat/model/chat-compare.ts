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

export const MIN_SUMMARY_ANSWERS = 2;

type ChatCompareColumn = {
  // Stable across the switch from optimistic to server IDs.
  key: string;
  // The original answer followed by its regenerations, oldest first.
  versions: ChatAreaMessage[];
};

// One model's window: the shared start of the conversation, then this model's own thread.
export type ChatPane = {
  key: string;
  platformModelName: string;
  messages: ChatAreaMessage[];
  // The first answer and its regenerations, oldest first.
  versions: ChatAreaMessage[];
  live: boolean;
};

export type ChatPaneBoard = {
  key: string;
  // The user message all panes answered first; everything up to it is the same in every pane.
  forkUserPublicID: string;
  panes: ChatPane[];
  // Oldest first.
  summaries: ChatAreaMessage[];
  // The newest summary covers the latest answer of every pane.
  summaryCurrent: boolean;
};

// Which regeneration of its first answer a pane shows. It applies until another one is added.
export type ChatPaneFirstAnswers = Readonly<Record<string, { publicID: string; total: number }>>;

export function isCompareChatModel(model: ChatModelOption): boolean {
  return model.kinds.length === 0 || model.kinds.includes("chat");
}

/**
 * The model of every pane of a new chat: the selected one (or the first that can chat), the user's
 * earlier picks, then, while panes are left, one model of every vendor not shown yet, then the rest.
 */
export function resolvePaneModels(
  modelOptions: readonly ChatModelOption[],
  selectedPlatformModelName: string,
  pickedModelNames: readonly string[],
  paneCount: number,
): string[] {
  const available = new Map(modelOptions.filter(isCompareChatModel).map((item) => [item.platformModelName, item]));
  const first = available.get(selectedPlatformModelName) ?? available.values().next().value;
  if (!first) {
    return [];
  }
  const names = new Set([first.platformModelName, ...pickedModelNames.filter((name) => available.has(name))]);
  if (names.size < paneCount) {
    const vendors = new Set(Array.from(names, (name) => available.get(name)?.vendor));
    for (const [name, model] of available) {
      if (!vendors.has(model.vendor)) {
        vendors.add(model.vendor);
        names.add(name);
      }
    }
    for (const name of available.keys()) names.add(name);
  }
  return Array.from(names).slice(0, paneCount);
}

/** Puts a model into one pane; the pane that already showed it takes over the replaced one. */
export function replacePaneModel(models: readonly string[], index: number, model: string): string[] {
  const next = models.slice();
  const other = next.indexOf(model);
  if (other >= 0) next[other] = next[index];
  next[index] = model;
  return next;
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

function firstAnswerColumns(siblings: ChatAreaMessage[]): ChatCompareColumn[] {
  const byPublicID = new Map(siblings.map((item) => [item.publicID, item]));
  const columns = new Map<string, ChatCompareColumn>();
  for (const sibling of siblings) {
    const visited = new Set<string>();
    let root = sibling;
    while ((root.branchReason === "retry" || root.branchReason === "edit") && !visited.has(root.publicID)) {
      visited.add(root.publicID);
      const source = byPublicID.get(root.sourcePublicID?.trim() || "");
      if (!source) break;
      root = source;
    }
    const column = columns.get(root.publicID) ?? { key: root.key, versions: [] };
    column.versions.push(sibling);
    columns.set(root.publicID, column);
  }
  return Array.from(columns.values());
}

function withNavigator(message: ChatAreaMessage, siblings: readonly ChatAreaMessage[]): ChatAreaMessage {
  const index = siblings.findIndex((item) => item.publicID === message.publicID);
  return {
    ...message,
    branchNavigator:
      siblings.length > 1
        ? {
            parentPublicID: message.parentPublicID,
            index: index + 1,
            total: siblings.length,
            canPrevious: index > 0,
            canNext: index < siblings.length - 1,
          }
        : undefined,
  };
}

/** Messages a pane can show under one parent: summaries are shown in their own panel. */
export function paneSiblings(messages: ChatAreaMessage[], parentPublicID: string | null): ChatAreaMessage[] {
  const parentKey = toBranchKey(parentPublicID);
  return messages.filter((item) => toBranchKey(item.parentPublicID) === parentKey && item.branchReason !== "summary");
}

/**
 * Splits a conversation that several models answered into one thread per model, or returns null for
 * an ordinary one. Panes the running turn has not reached yet are listed in `plannedModels`.
 */
export function buildPaneBoard({
  combinedMessages,
  visibleMessages,
  branchSelections,
  firstAnswers,
  plannedModels = [],
}: {
  combinedMessages: ChatAreaMessage[];
  visibleMessages: ChatAreaMessage[];
  branchSelections: Readonly<Record<string, string>>;
  firstAnswers: ChatPaneFirstAnswers;
  plannedModels?: readonly string[];
}): ChatPaneBoard | null {
  if (plannedModels.length === 0 && !combinedMessages.some((item) => item.branchReason === "compare")) {
    return null;
  }
  const children = buildChildrenIndex(combinedMessages);
  const childrenOf = (message: ChatAreaMessage) => children.get(toBranchKey(message.publicID)) ?? [];
  const forkIndex = visibleMessages.findLastIndex(
    (item) => item.role === "user" && childrenOf(item).some((child) => child.branchReason === "compare"),
  );
  const userIndex =
    forkIndex < 0 && plannedModels.length > 0 ? visibleMessages.findLastIndex((item) => item.role === "user") : forkIndex;
  if (userIndex < 0) {
    return null;
  }

  const user = visibleMessages[userIndex];
  const shared = visibleMessages.slice(0, userIndex + 1);
  const summaries: ChatAreaMessage[] = [];
  const buildPane = (key: string, versions: ChatAreaMessage[]): ChatPane => {
    const viewed = firstAnswers[key];
    const first =
      (viewed?.total === versions.length ? versions.find((item) => item.publicID === viewed.publicID) : undefined) ??
      versions[versions.length - 1];
    const thread = [withNavigator(first.role === "assistant" ? withInheritedInputUsage(first, user) : first, versions)];
    const visited = new Set([first.publicID]);
    for (let parent = first; ; ) {
      const all = childrenOf(parent);
      const siblings = all.filter((item) => item.branchReason !== "summary");
      summaries.push(...all.filter((item) => item.branchReason === "summary"));
      const selectedID = branchSelections[toBranchKey(parent.publicID)];
      const next = siblings.find((item) => item.publicID === selectedID) ?? siblings[siblings.length - 1];
      if (!next || visited.has(next.publicID)) break;
      visited.add(next.publicID);
      thread.push(withNavigator(next.role === "assistant" ? withInheritedInputUsage(next, parent) : next, siblings));
      parent = next;
    }
    return {
      key,
      platformModelName: thread.findLast((item) => item.role === "assistant" && item.platformModelName)?.platformModelName ?? "",
      messages: [...shared, ...thread],
      versions,
      live: thread.some(isLiveMessage),
    };
  };

  // Deleting a pane's first answer leaves its next user message right under the shared one.
  const answers = childrenOf(user);
  const panes = firstAnswerColumns(answers.filter((item) => item.branchReason !== "summary")).map((column) =>
    buildPane(column.key, column.versions),
  );
  for (const summary of answers.filter((item) => item.branchReason === "summary")) {
    // The first release continued the conversation from the summary; that thread keeps its own pane.
    if (childrenOf(summary).length > 0) {
      panes.push(buildPane(summary.key, [summary]));
    } else {
      summaries.push(summary);
    }
  }
  for (const [index, platformModelName] of plannedModels.entries()) {
    if (index >= panes.length) {
      panes.push({ key: `planned-${index}`, platformModelName, messages: shared, versions: [], live: true });
    }
  }

  const uniqueSummaries = Array.from(new Map(summaries.map((item) => [item.publicID, item])).values()).sort(
    (left, right) => (left.serverMessageID ?? Number.MAX_SAFE_INTEGER) - (right.serverMessageID ?? Number.MAX_SAFE_INTEGER),
  );
  const newest = uniqueSummaries.at(-1);
  const newestID = newest?.serverMessageID ?? Number.MAX_SAFE_INTEGER;
  return {
    key: `panes-${user.key}`,
    forkUserPublicID: user.publicID,
    panes,
    summaries: uniqueSummaries.map((item, index) => ({
      ...withNavigator(item, uniqueSummaries),
      key: item.key || `summary-${index}`,
    })),
    summaryCurrent: Boolean(
      newest &&
        (isLiveMessage(newest) ||
          panes.every((pane) => !pane.live && (pane.messages.at(-1)?.serverMessageID ?? Number.MAX_SAFE_INTEGER) < newestID)),
    ),
  };
}

/** The pane whose own thread holds the message; undefined for the start that all panes share. */
export function paneOfMessage(board: ChatPaneBoard, publicID: string): ChatPane | undefined {
  return board.panes.find(
    (pane) => pane.messages.findIndex((item) => item.publicID === publicID) > sharedMessageCount(board, pane) - 1,
  );
}

/** How many of a pane's messages belong to the start that all panes share. */
export function sharedMessageCount(board: ChatPaneBoard, pane: ChatPane): number {
  return pane.messages.findIndex((item) => item.publicID === board.forkUserPublicID) + 1;
}

/** The message the pane's next one continues from; null until the server stored an answer. */
export function paneParentPublicID(board: ChatPaneBoard, pane: ChatPane): string | null {
  const last = pane.messages.slice(sharedMessageCount(board, pane)).findLast((item) => item.role === "assistant");
  return resolvePersistedPublicID(last?.publicID);
}

/** Every message on screen in any pane, once. */
export function paneBoardMessages(board: ChatPaneBoard): ChatAreaMessage[] {
  const messages = [...board.panes.flatMap((pane) => pane.messages), ...board.summaries];
  return Array.from(new Map(messages.map((item) => [item.publicID, item])).values());
}

/** The newest answer of each pane that a summary can use. */
export function summarizablePaneAnswers(board: ChatPaneBoard): ChatAreaMessage[] {
  return board.panes
    .map((pane) => pane.messages.findLast((item) => item.role === "assistant" && isSummarizableAnswer(item)))
    .filter((item) => item !== undefined);
}
