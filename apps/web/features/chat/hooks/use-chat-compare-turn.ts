"use client";

import * as React from "react";
import type {
  CreatedChatMessages,
  SubmitChatMessageInput,
} from "@/features/chat/hooks/use-chat-message-actions";
import { MIN_SUMMARY_ANSWERS } from "@/features/chat/model/chat-compare";
import type { PendingAttachment } from "@/features/chat/types/chat-runtime";
import type { MessageUIStateInput, SendMessageResult } from "@/shared/api/conversation-types";

// How long a run waits for one of the user's paid request slots. The slot can outlive the previous
// answer, because the chat title and labels are generated right after it, and other chats may hold slots.
const SLOT_RETRY_MIN_MS = 1_500;
const SLOT_RETRY_MAX_MS = 10_000;
const SLOT_WAIT_LIMIT_MS = 5 * 60_000;

export type RunningCompareTurn = {
  // null until the server created the messages; the turn then belongs to whichever chat is open.
  conversationScopeKey: string | null;
  // The model of every pane while the first answers are being created; empty for later messages.
  plannedModels: readonly string[];
  runIDs: Set<string>;
  stopped: boolean;
};

type CompareRunOutcome = {
  result: SendMessageResult | null;
  concurrencyLimited: boolean;
};

type CompareRun = {
  // Sends the same request again, for a run that found no free slot.
  input: SubmitChatMessageInput;
  finished: Promise<CompareRunOutcome>;
};

export function runningTurnIn(
  turns: readonly RunningCompareTurn[],
  conversationScopeKey: string,
): RunningCompareTurn | undefined {
  return turns.find((turn) => turn.conversationScopeKey === null || turn.conversationScopeKey === conversationScopeKey);
}

function withoutPreviews(attachments: PendingAttachment[]): PendingAttachment[] {
  return attachments.map((item) => ({ ...item, previewURL: undefined }));
}

function summarizableAnswerID(result: SendMessageResult | null): string | null {
  const answer = result?.assistantMessage;
  if (!answer?.content.trim()) {
    return null;
  }
  const status = answer.status || "success";
  return status === "success" || status === "interrupted" ? answer.publicID : null;
}

/**
 * Runs one message through the model of every pane and then summarizes the answers. The first
 * message of a chat is shared: the first model creates it and the others answer that same message
 * as siblings. Later messages are sent once per pane, each continuing its own thread. Every run
 * streams, bills and fails on its own.
 */
export function useChatCompareTurn({
  collectUIStates,
  conversationScopeKey,
  runningTurns,
  setRunningTurns,
  submitMessage,
}: {
  collectUIStates: () => MessageUIStateInput[] | undefined;
  conversationScopeKey: string;
  runningTurns: readonly RunningCompareTurn[];
  setRunningTurns: React.Dispatch<React.SetStateAction<readonly RunningCompareTurn[]>>;
  submitMessage: (input: SubmitChatMessageInput) => Promise<boolean>;
}) {
  const runTurn = React.useCallback(
    async (
      turn: RunningCompareTurn,
      autoSummary: boolean,
      startRuns: (
        startRun: (input: SubmitChatMessageInput, handleLimit?: boolean) => {
          created: Promise<CreatedChatMessages | null>;
          run: CompareRun;
        },
      ) => Promise<CompareRun[]>,
    ) => {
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
        return { created, run: { input, finished } };
      };
      // Waits for a free slot; the last attempt shows the limit like any other failed message.
      const runWhenSlotIsFree = async (input: SubmitChatMessageInput) => {
        const deadline = Date.now() + SLOT_WAIT_LIMIT_MS;
        for (let delay = SLOT_RETRY_MIN_MS; ; delay = Math.min(delay * 1.5, SLOT_RETRY_MAX_MS)) {
          const outcome = await startRun(input, Date.now() < deadline).run.finished;
          if (!outcome.concurrencyLimited) return outcome;
          await new Promise((resolve) => window.setTimeout(resolve, delay));
          if (turn.stopped) return outcome;
        }
      };

      try {
        const runs = await startRuns(startRun);
        // Answers beyond the user's paid request slots follow one by one, as soon as a slot is free.
        let waiting: Promise<unknown> = Promise.resolve();
        const outcomes = await Promise.all(
          runs.map(async (run) => {
            const outcome = await run.finished;
            if (!outcome.concurrencyLimited) return outcome;
            const retried = waiting.then(() => (turn.stopped ? outcome : runWhenSlotIsFree(run.input)));
            waiting = retried;
            return retried;
          }),
        );

        const answered = outcomes.flatMap((outcome, index) => {
          const answerID = summarizableAnswerID(outcome.result);
          return answerID && outcome.result ? [{ answerID, userID: outcome.result.userMessage.publicID, input: runs[index].input }] : [];
        });
        if (!autoSummary || turn.stopped || answered.length < MIN_SUMMARY_ANSWERS) {
          return;
        }
        const { answerID, userID, input } = answered[0];
        await runWhenSlotIsFree({
          ...input,
          parentMessagePublicID: userID,
          sourceMessagePublicID: answerID,
          branchReason: "summary",
          resetComposer: false,
          currentAttachments: withoutPreviews(input.currentAttachments),
          keepConversationModel: true,
          followBranch: false,
          quiet: false,
          compareAnswerPublicIDs: answered.map((item) => item.answerID),
        });
      } finally {
        setRunningTurns((current) => current.filter((item) => item !== turn));
      }
    },
    [setRunningTurns, submitMessage],
  );

  const startCompareTurn = React.useCallback(
    async ({
      submission,
      models,
      autoSummary,
    }: {
      submission: SubmitChatMessageInput;
      models: readonly string[];
      autoSummary: boolean;
    }) => {
      const turn: RunningCompareTurn = {
        conversationScopeKey: null,
        plannedModels: models,
        runIDs: new Set(),
        stopped: false,
      };
      await runTurn(turn, autoSummary, async (startRun) => {
        // Later runs can start after the user opened another chat, so the state is taken once, now.
        const uiStates = collectUIStates();
        const first = startRun({ ...submission, platformModelName: models[0], uiStates, quiet: autoSummary });
        const runs = [first.run];
        const created = await first.created;
        if (!created) {
          return runs;
        }
        turn.conversationScopeKey = created.target.conversationScopeKey;
        // The state holds the same object; a new array publishes the scope change.
        setRunningTurns((current) => [...current]);
        first.run.input = { ...first.run.input, target: created.target };

        // Requests are fired one after another as soon as the previous answer has a place in the
        // conversation, so the panes keep the chosen order; generation itself overlaps.
        for (const platformModelName of models.slice(1)) {
          if (turn.stopped) break;
          const next = startRun(
            {
              content: submission.content,
              // The first run owns the composer's attachments; the copies must not release their previews.
              currentAttachments: withoutPreviews(submission.currentAttachments),
              resetComposer: false,
              parentMessagePublicID: created.userPublicID,
              sourceMessagePublicID: created.assistantPublicID,
              branchReason: "compare",
              platformModelName,
              target: created.target,
              keepConversationModel: true,
              followBranch: false,
              quiet: true,
              uiStates,
            },
            true,
          );
          await next.created;
          runs.push(next.run);
        }
        return runs;
      });
    },
    [collectUIStates, runTurn, setRunningTurns],
  );

  /** Continues every pane's own thread with the same message. */
  const continuePanes = React.useCallback(
    async ({ submissions, autoSummary }: { submissions: SubmitChatMessageInput[]; autoSummary: boolean }) => {
      const turn: RunningCompareTurn = { conversationScopeKey, plannedModels: [], runIDs: new Set(), stopped: false };
      const uiStates = collectUIStates();
      await runTurn(turn, autoSummary, async (startRun) =>
        submissions.map(
          (submission, index) =>
            startRun(
              {
                ...submission,
                currentAttachments:
                  index === 0 ? submission.currentAttachments : withoutPreviews(submission.currentAttachments),
                quiet: autoSummary || index > 0,
                uiStates,
              },
              true,
            ).run,
        ),
      );
    },
    [collectUIStates, conversationScopeKey, runTurn],
  );

  const visibleTurn = runningTurnIn(runningTurns, conversationScopeKey);
  const stopCompareTurn = React.useCallback(() => {
    if (!visibleTurn) {
      return [];
    }
    visibleTurn.stopped = true;
    return Array.from(visibleTurn.runIDs);
  }, [visibleTurn]);

  return { compareRunning: Boolean(visibleTurn), startCompareTurn, continuePanes, stopCompareTurn };
}
