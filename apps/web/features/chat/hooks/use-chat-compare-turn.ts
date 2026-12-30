"use client";

import * as React from "react";
import type {
  CreatedChatMessages,
  SubmitChatMessageInput,
} from "@/features/chat/hooks/use-chat-message-actions";
import { MIN_SUMMARY_ANSWERS } from "@/features/chat/model/chat-compare";
import type { MessageUIStateInput, SendMessageResult } from "@/shared/api/conversation-types";

// How long a run waits for one of the user's paid request slots. The slot can outlive the previous
// answer, because the chat title and labels are generated right after it, and other chats may hold slots.
const SLOT_RETRY_MIN_MS = 1_500;
const SLOT_RETRY_MAX_MS = 10_000;
const SLOT_WAIT_LIMIT_MS = 5 * 60_000;

type RunningCompareTurn = {
  // null until the server created the messages; the turn then belongs to whichever chat is open.
  conversationScopeKey: string | null;
  runIDs: Set<string>;
  stopped: boolean;
};

type CompareRunOutcome = {
  result: SendMessageResult | null;
  concurrencyLimited: boolean;
};

function summarizableAnswerID(result: SendMessageResult | null): string | null {
  const answer = result?.assistantMessage;
  if (!answer?.content.trim()) {
    return null;
  }
  const status = answer.status || "success";
  return status === "success" || status === "interrupted" ? answer.publicID : null;
}

/**
 * Runs one message through several models and then summarizes the answers. The first model creates
 * the user message; the others answer that same message as siblings, so each run streams, bills and
 * fails on its own.
 */
export function useChatCompareTurn({
  collectVisibleUIStates,
  conversationScopeKey,
  submitMessage,
}: {
  collectVisibleUIStates: () => MessageUIStateInput[] | undefined;
  conversationScopeKey: string;
  submitMessage: (input: SubmitChatMessageInput) => Promise<boolean>;
}) {
  const [runningTurns, setRunningTurns] = React.useState<readonly RunningCompareTurn[]>([]);

  const startCompareTurn = React.useCallback(
    async ({
      submission,
      extraModels,
      autoSummary,
    }: {
      submission: SubmitChatMessageInput;
      extraModels: readonly string[];
      autoSummary: boolean;
    }) => {
      const turn: RunningCompareTurn = { conversationScopeKey: null, runIDs: new Set(), stopped: false };
      setRunningTurns((current) => [...current, turn]);

      const startRun = (input: SubmitChatMessageInput, handleLimit = false) => {
        const outcome: CompareRunOutcome = { result: null, concurrencyLimited: false };
        let resolveCreated: (created: CreatedChatMessages | null) => void = () => undefined;
        const created = new Promise<CreatedChatMessages | null>((resolve) => {
          resolveCreated = resolve;
        });
        const finished = submitMessage({
          ...input,
          onRunStarted: (runID) => turn.runIDs.add(runID),
          onMessagesCreated: resolveCreated,
          onCompleted: (result) => {
            outcome.result = result;
          },
          onConcurrencyLimited: handleLimit
            ? () => {
                outcome.concurrencyLimited = true;
              }
            : undefined,
        }).then(() => {
          resolveCreated(null);
          return outcome;
        });
        return { created, finished };
      };

      try {
        // Later runs can start after the user opened another chat, so the state is taken once, now.
        const uiStates = collectVisibleUIStates();
        const first = startRun({ ...submission, uiStates, quiet: autoSummary });
        const created = await first.created;
        if (!created) {
          return;
        }
        turn.conversationScopeKey = created.target.conversationScopeKey;
        // The state holds the same object; a new array publishes the scope change.
        setRunningTurns((current) => [...current]);

        // The first run owns the composer's attachments; the copies must not release their previews.
        const sibling: SubmitChatMessageInput = {
          content: submission.content,
          currentAttachments: submission.currentAttachments.map((item) => ({ ...item, previewURL: undefined })),
          resetComposer: false,
          parentMessagePublicID: created.userPublicID,
          sourceMessagePublicID: created.assistantPublicID,
          target: created.target,
          keepConversationModel: true,
          uiStates,
        };
        const startSibling = (input: Partial<SubmitChatMessageInput>, handleLimit = true) =>
          startRun({ ...sibling, ...input }, handleLimit);
        // Waits for a free slot; the last attempt shows the limit like any other failed message.
        const runWhenSlotIsFree = async (input: Partial<SubmitChatMessageInput>) => {
          const deadline = Date.now() + SLOT_WAIT_LIMIT_MS;
          for (let delay = SLOT_RETRY_MIN_MS; ; delay = Math.min(delay * 1.5, SLOT_RETRY_MAX_MS)) {
            const outcome = await startSibling(input, Date.now() < deadline).finished;
            if (!outcome.concurrencyLimited) return outcome;
            await new Promise((resolve) => window.setTimeout(resolve, delay));
            if (turn.stopped) return outcome;
          }
        };
        const comparedInput = (platformModelName: string): Partial<SubmitChatMessageInput> => ({
          branchReason: "compare",
          platformModelName,
          followBranch: false,
          quiet: true,
        });

        // Requests are fired one after another as soon as the previous answer has a place in the
        // conversation, so the columns keep the chosen order; generation itself overlaps.
        const runs = [{ model: "", finished: first.finished }];
        for (const model of extraModels) {
          if (turn.stopped) break;
          const run = startSibling(comparedInput(model));
          await run.created;
          runs.push({ model, finished: run.finished });
        }
        // Answers beyond the user's paid request slots follow one by one, as soon as a slot is free.
        let waiting: Promise<unknown> = Promise.resolve();
        const outcomes = await Promise.all(
          runs.map(async (run) => {
            const outcome = await run.finished;
            if (!outcome.concurrencyLimited) return outcome;
            const retried = waiting.then(() => (turn.stopped ? outcome : runWhenSlotIsFree(comparedInput(run.model))));
            waiting = retried;
            return retried;
          }),
        );

        const answerIDs = outcomes.map((outcome) => summarizableAnswerID(outcome.result)).filter((id) => id !== null);
        if (!autoSummary || turn.stopped || answerIDs.length < MIN_SUMMARY_ANSWERS) {
          return;
        }
        await runWhenSlotIsFree({
          sourceMessagePublicID: answerIDs[0],
          branchReason: "summary",
          compareAnswerPublicIDs: answerIDs,
        });
      } finally {
        setRunningTurns((current) => current.filter((item) => item !== turn));
      }
    },
    [collectVisibleUIStates, submitMessage],
  );

  const visibleTurn = runningTurns.find(
    (turn) => turn.conversationScopeKey === null || turn.conversationScopeKey === conversationScopeKey,
  );
  const stopCompareTurn = React.useCallback(() => {
    if (!visibleTurn) {
      return [];
    }
    visibleTurn.stopped = true;
    return Array.from(visibleTurn.runIDs);
  }, [visibleTurn]);

  return { compareRunning: Boolean(visibleTurn), startCompareTurn, stopCompareTurn };
}
