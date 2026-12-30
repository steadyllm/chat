"use client";

import { useTranslations } from "next-intl";
import * as React from "react";
import { toast } from "sonner";
import {
  type ChatPaneBoard,
  type ChatPaneFirstAnswers,
  MIN_SUMMARY_ANSWERS,
  paneOfMessage,
  paneSiblings,
  summarizablePaneAnswers,
} from "@/features/chat/model/chat-compare";
import { toBranchKey } from "@/features/chat/model/chat-thread";
import {
  resolvePersistedPublicID,
  toPendingAttachments,
} from "@/features/chat/model/message-submit";
import type { QueuedChatSubmission } from "@/features/chat/model/message-submit-branching";
import type { ChatSubmissionTarget } from "@/features/chat/model/message-submit-plan";
import type { PendingAttachment } from "@/features/chat/types/chat-runtime";
import type { ChatAreaMessage, UserMessageEditMode } from "@/features/chat/types/messages";
import { resolveErrorMessage } from "@/features/chat/utils/chat-runtime";
import { deleteConversationMessage, forkConversationFromMessage, updateMessage } from "@/shared/api/conversation";
import type {
  ConversationDTO,
  ConversationOptions,
  MessageBranchReason,
  MessageDTO,
  MessageUIStateInput,
  SendMessageResult,
} from "@/shared/api/conversation-types";
import { resolveAccessToken } from "@/shared/auth/resolve-access-token";

export type CreatedChatMessages = {
  userPublicID: string;
  assistantPublicID: string;
  target: ChatSubmissionTarget;
};

export type SubmitChatMessageInput = {
  content: string;
  currentAttachments: PendingAttachment[];
  resetComposer: boolean;
  parentMessagePublicID?: string | null;
  sourceMessagePublicID?: string | null;
  branchReason?: MessageBranchReason;
  queuedSubmission?: QueuedChatSubmission;
  optionsOverride?: ConversationOptions;
  // Answers with this model instead of the composer's, using the options remembered for it.
  platformModelName?: string;
  // Leaves the conversation's current model alone; set when a run uses a model the user did not switch to.
  keepConversationModel?: boolean;
  // false keeps the visible branch where it is.
  followBranch?: boolean;
  target?: ChatSubmissionTarget;
  // The answers a "summary" run consolidates.
  compareAnswerPublicIDs?: string[];
  // Interactive component state for this turn; collected from the visible branch when absent.
  uiStates?: MessageUIStateInput[];
  // No completion notification; a compare turn announces only its last step.
  quiet?: boolean;
  onRunStarted?: (runID: string) => void;
  // Asks the server for the message IDs before generation starts.
  onMessagesCreated?: (created: CreatedChatMessages) => void;
  onCompleted?: (result: SendMessageResult) => void;
  // Handles "too many paid requests at once" instead of showing it; the run left nothing behind.
  onConcurrencyLimited?: () => void;
};

function buildContinueGenerationPrompt(t: ReturnType<typeof useTranslations>): string {
  return t("continueGenerationPrompt");
}

/**
 * Message-level actions: retry user/assistant messages, continue interrupted generations, edit user/assistant messages,
 * fork a new conversation from a message, and switch between sibling branches.
 */
export function useChatMessageActions({
  submitMessage,
  startPaneRound,
  board,
  setPaneFirstAnswers,
  combinedMessages,
  replaceMessage,
  onConversationForked,
  conversationIDRef,
  setBranchSelections,
  reload,
}: {
  submitMessage: (input: SubmitChatMessageInput) => Promise<boolean>;
  // Lets every window answer a new version of the shared first message.
  startPaneRound: (submission: SubmitChatMessageInput) => boolean;
  board: ChatPaneBoard | null;
  setPaneFirstAnswers: React.Dispatch<React.SetStateAction<ChatPaneFirstAnswers>>;
  combinedMessages: ChatAreaMessage[];
  replaceMessage: (message: MessageDTO) => void;
  onConversationForked?: (conversation: ConversationDTO) => Promise<void> | void;
  conversationIDRef: React.RefObject<string | null>;
  setBranchSelections: React.Dispatch<React.SetStateAction<Record<string, string>>>;
  reload: () => void;
}) {
  const t = useTranslations("chat.submit");

  // A message in a window is answered by that window's model, whatever the conversation's model is.
  const submitForMessage = React.useCallback(
    async (message: ChatAreaMessage, submission: SubmitChatMessageInput) => {
      if (board && message.role === "user" && message.publicID === board.forkUserPublicID) {
        return startPaneRound(submission);
      }
      const pane = board ? paneOfMessage(board, message.publicID) : undefined;
      return submitMessage(
        pane ? { ...submission, platformModelName: pane.platformModelName, keepConversationModel: true } : submission,
      );
    },
    [board, startPaneRound, submitMessage],
  );

  const onRetryUserMessage = React.useCallback(
    async (message: ChatAreaMessage) => {
      const sourceMessagePublicID = resolvePersistedPublicID(message.publicID);
      if (!sourceMessagePublicID) {
        toast.error(t("retryReplyFailed"), { description: t("continueReplyUnavailable") });
        return;
      }
      await submitForMessage(message, {
        content: message.content.trim(),
        currentAttachments: toPendingAttachments(message),
        resetComposer: false,
        parentMessagePublicID: message.parentPublicID,
        sourceMessagePublicID,
        branchReason: "retry",
      });
    },
    [submitForMessage, t],
  );

  /** Consolidates the newest answer of every window. */
  const onSummarizePanes = React.useCallback(
    async (platformModelName?: string) => {
      const answers = board ? summarizablePaneAnswers(board) : [];
      const question = combinedMessages.find(
        (item) => item.role === "user" && item.publicID === answers[0]?.parentPublicID,
      );
      if (!board || !question || !resolvePersistedPublicID(question.publicID) || answers.length < MIN_SUMMARY_ANSWERS) {
        toast.error(t("compareSummaryUnavailable"));
        return;
      }
      await submitMessage({
        content: question.content.trim(),
        currentAttachments: toPendingAttachments(question),
        resetComposer: false,
        parentMessagePublicID: question.publicID,
        sourceMessagePublicID: answers[0].publicID,
        branchReason: "summary",
        compareAnswerPublicIDs: answers.map((item) => item.publicID),
        platformModelName: platformModelName ?? paneOfMessage(board, answers[0].publicID)?.platformModelName,
        keepConversationModel: true,
        followBranch: false,
      });
    },
    [board, combinedMessages, submitMessage, t],
  );

  // Retries the turn with the composer's current settings, including its reasoning effort.
  const onRetryAssistantMessage = React.useCallback(
    async (message: ChatAreaMessage) => {
      // A plain retry would answer the question again; a summary has to consolidate the answers again.
      if (board && message.branchReason === "summary" && !paneOfMessage(board, message.publicID)) {
        await onSummarizePanes(message.platformModelName);
        return;
      }
      const parentUser = combinedMessages.find(
        (item) => item.publicID === message.parentPublicID && item.role === "user",
      );
      if (!parentUser) {
        toast.error(t("retryReplyFailed"), { description: t("retryReplyMissingUser") });
        return;
      }
      const parentUserPublicID = resolvePersistedPublicID(parentUser.publicID);
      const assistantSourceMessagePublicID = resolvePersistedPublicID(message.publicID);
      if (!parentUserPublicID || !assistantSourceMessagePublicID) {
        toast.error(t("retryReplyFailed"), { description: t("continueReplyUnavailable") });
        return;
      }
      await submitForMessage(message, {
        content: parentUser.content.trim(),
        currentAttachments: toPendingAttachments(parentUser),
        resetComposer: false,
        parentMessagePublicID: parentUserPublicID,
        sourceMessagePublicID: assistantSourceMessagePublicID,
        branchReason: "retry",
      });
    },
    [board, combinedMessages, onSummarizePanes, submitForMessage, t],
  );

  const onContinueAssistantMessage = React.useCallback(
    async (message: ChatAreaMessage) => {
      const parentPublicID = resolvePersistedPublicID(message.publicID);
      const status = message.status?.trim().toLowerCase();
      if (!parentPublicID || message.role !== "assistant" || status !== "interrupted") {
        toast.error(t("continueReplyFailed"), { description: t("continueReplyUnavailable") });
        return;
      }
      await submitForMessage(message, {
        content: buildContinueGenerationPrompt(t),
        currentAttachments: [],
        resetComposer: false,
        parentMessagePublicID: parentPublicID,
        branchReason: "default",
      });
    },
    [submitForMessage, t],
  );

  const saveMessageInPlace = React.useCallback(
    async (message: ChatAreaMessage, content: string, failureKey: "editReplyFailed" | "editMessageFailed") => {
      const messagePublicID = resolvePersistedPublicID(message.publicID);
      const nextContent = content.trim();
      if (!messagePublicID || !nextContent) {
        toast.error(t(failureKey), { description: t("continueReplyUnavailable") });
        return false;
      }
      const token = await resolveAccessToken();
      if (!token) {
        toast.error(t(failureKey), { description: t("signInRequired") });
        return false;
      }
      try {
        const updated = await updateMessage(token, messagePublicID, { content: nextContent });
        replaceMessage(updated);
        return true;
      } catch {
        toast.error(t(failureKey), { description: t("retryLater") });
        return false;
      }
    },
    [replaceMessage, t],
  );

  const onEditUserMessage = React.useCallback(
    async (message: ChatAreaMessage, content: string, mode: UserMessageEditMode) => {
      if (mode === "save") {
        return saveMessageInPlace(message, content, "editMessageFailed");
      }
      const sourceMessagePublicID = resolvePersistedPublicID(message.publicID);
      if (!sourceMessagePublicID) {
        toast.error(t("retryReplyFailed"), { description: t("continueReplyUnavailable") });
        return false;
      }
      const ok = await submitForMessage(message, {
        content: content.trim(),
        currentAttachments: toPendingAttachments(message),
        resetComposer: false,
        parentMessagePublicID: message.parentPublicID,
        sourceMessagePublicID,
        branchReason: "edit",
      });
      return ok;
    },
    [saveMessageInPlace, submitForMessage, t],
  );

  const onEditAssistantMessage = React.useCallback(
    (message: ChatAreaMessage, content: string) => saveMessageInPlace(message, content, "editReplyFailed"),
    [saveMessageInPlace],
  );

  const onForkMessage = React.useCallback(
    async (message: ChatAreaMessage) => {
      const messagePublicID = resolvePersistedPublicID(message.publicID);
      const conversationPublicID = conversationIDRef.current?.trim() || "";
      if (!messagePublicID || !conversationPublicID) {
        toast.error(t("forkFailed"), { description: t("continueReplyUnavailable") });
        return;
      }
      const token = await resolveAccessToken();
      if (!token) {
        toast.error(t("forkFailed"), { description: t("signInRequired") });
        return;
      }
      try {
        const forked = await forkConversationFromMessage(token, conversationPublicID, messagePublicID);
        await onConversationForked?.(forked);
      } catch (error) {
        toast.error(t("forkFailed"), {
          description: resolveErrorMessage(error, t("retryLater")),
        });
      }
    },
    [conversationIDRef, onConversationForked, t],
  );

  const onDeleteMessage = React.useCallback(
    async (message: ChatAreaMessage) => {
      const messagePublicID = resolvePersistedPublicID(message.publicID);
      const conversationPublicID = conversationIDRef.current?.trim() || "";
      if (!messagePublicID || !conversationPublicID) {
        toast.error(t("deleteMessageFailed"), { description: t("continueReplyUnavailable") });
        return;
      }
      const token = await resolveAccessToken();
      if (!token) {
        toast.error(t("deleteMessageFailed"), { description: t("signInRequired") });
        return;
      }
      try {
        await deleteConversationMessage(token, conversationPublicID, messagePublicID);
        // splice reconnects subsequent messages and branch selection converges on its own, so a full refresh suffices.
        reload();
      } catch (error) {
        toast.error(t("deleteMessageFailed"), {
          description: resolveErrorMessage(error, t("retryLater")),
        });
      }
    },
    [conversationIDRef, reload, t],
  );

  const onCycleMessageBranch = React.useCallback(
    (parentPublicID: string | null, direction: "previous" | "next", message?: ChatAreaMessage) => {
      const step = direction === "previous" ? -1 : 1;
      const pane = board && message ? paneOfMessage(board, message.publicID) : undefined;
      if (pane && parentPublicID === board?.forkUserPublicID && pane.versions.length > 0) {
        const index = pane.versions.findIndex((item) => item.publicID === message?.publicID);
        const next = index < 0 ? undefined : pane.versions[index + step];
        if (next) {
          setPaneFirstAnswers((previous) => ({
            ...previous,
            [pane.key]: { publicID: next.publicID, total: pane.versions.length },
          }));
        }
        return;
      }
      const siblings = paneSiblings(combinedMessages, parentPublicID);
      if (siblings.length <= 1) {
        return;
      }
      setBranchSelections((prev) => {
        const parentKey = toBranchKey(parentPublicID);
        const selectedIndex = siblings.findIndex((item) => item.publicID === prev[parentKey]);
        const next = siblings[(selectedIndex < 0 ? siblings.length - 1 : selectedIndex) + step];
        return next ? { ...prev, [parentKey]: next.publicID } : prev;
      });
    },
    [board, combinedMessages, setBranchSelections, setPaneFirstAnswers],
  );

  return {
    onRetryUserMessage,
    onRetryAssistantMessage,
    onContinueAssistantMessage,
    onEditUserMessage,
    onEditAssistantMessage,
    onForkMessage,
    onDeleteMessage,
    onCycleMessageBranch,
    onSummarizePanes,
  };
}
