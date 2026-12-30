"use client";

import * as React from "react";
import {
  type ActiveStream,
  branchRunIsVisible,
  clearCancelSettlementTimer,
  findLastVisibleActiveStream,
  findVisibleActiveStreamByRunID,
} from "@/features/chat/model/message-submit-branching";
import { type ChatPaneBoard, isLiveMessage, paneBoardMessages } from "@/features/chat/model/chat-compare";
import type { ChatAreaMessage } from "@/features/chat/types/messages";
import { cancelMessageGeneration } from "@/shared/api/conversation";
import { resolveAccessToken } from "@/shared/auth/resolve-access-token";

const GENERATION_CANCEL_SETTLEMENT_TIMEOUT_MS = 25_000;

// Stop generation on the visible branch: cancel the visible active stream first, and abort the connection as a fallback if the cancel request doesn't settle in time.
export function useChatStopMessage({
  activeStreamsRef,
  stopCompareTurn,
  board,
  currentLeafMessage,
  conversationScopeKeyRef,
  visibleBranchScopePathRef,
  visibleMessagesRef,
  reload,
}: {
  activeStreamsRef: React.RefObject<Map<string, ActiveStream>>;
  // Ends the visible compare turn and returns its run IDs; empty when none is running.
  stopCompareTurn: () => string[];
  // The windows of the visible conversation; stopping ends every run in them.
  board: ChatPaneBoard | null;
  currentLeafMessage: ChatAreaMessage | null;
  conversationScopeKeyRef: React.RefObject<string>;
  visibleBranchScopePathRef: React.RefObject<string[]>;
  visibleMessagesRef: React.RefObject<ChatAreaMessage[]>;
  reload: () => void;
}) {
  const cancelStream = React.useCallback(
    (active: ActiveStream) => {
      if (active.cancelRequested) {
        return;
      }
      if (!active.accessToken) {
        active.controller.abort();
        return;
      }

      active.cancelRequested = true;
      active.cancelSettlementTimer = window.setTimeout(() => {
        if (activeStreamsRef.current.get(active.runID) !== active) {
          return;
        }
        active.controller.abort();
        if (
          branchRunIsVisible(
            active,
            active.runID,
            conversationScopeKeyRef.current,
            visibleBranchScopePathRef.current,
            visibleMessagesRef.current,
          )
        ) {
          reload();
        }
      }, GENERATION_CANCEL_SETTLEMENT_TIMEOUT_MS);

      // Keep the stream connected so its terminal payload can replace optimistic IDs
      // and retain the final partial content/usage produced during cancellation.
      void cancelMessageGeneration(active.accessToken, active.runID).catch(() => {
        if (activeStreamsRef.current.get(active.runID) !== active) {
          return;
        }
        clearCancelSettlementTimer(active);
        active.controller.abort();
        if (
          branchRunIsVisible(
            active,
            active.runID,
            conversationScopeKeyRef.current,
            visibleBranchScopePathRef.current,
            visibleMessagesRef.current,
          )
        ) {
          reload();
        }
      });
    },
    [activeStreamsRef, conversationScopeKeyRef, reload, visibleBranchScopePathRef, visibleMessagesRef],
  );

  const cancelServerRuns = React.useCallback(
    async (runIDs: readonly string[]) => {
      const token = await resolveAccessToken();
      if (!token) {
        return;
      }
      await Promise.allSettled(runIDs.map((runID) => cancelMessageGeneration(token, runID)));
      reload();
    },
    [reload],
  );

  /** Stops the given runs, including those this page only follows after a reload. */
  const onStopRuns = React.useCallback(
    (runIDs: ReadonlyArray<string | undefined>) => {
      const unique = Array.from(new Set(runIDs.map((runID) => runID?.trim() || "").filter(Boolean)));
      const detached: string[] = [];
      for (const runID of unique) {
        const active = activeStreamsRef.current.get(runID);
        if (active) {
          cancelStream(active);
        } else {
          detached.push(runID);
        }
      }
      if (detached.length > 0) {
        void cancelServerRuns(detached);
      }
      return unique.length > 0;
    },
    [activeStreamsRef, cancelServerRuns, cancelStream],
  );

  const onStopMessage = React.useCallback(() => {
    // A finished run of the turn has no stream any more and must not be cancelled again.
    const turnRunIDs = stopCompareTurn().filter((runID) => activeStreamsRef.current.has(runID));
    const paneRunIDs = board ? paneBoardMessages(board).filter(isLiveMessage).map((message) => message.runID) : [];
    if (board || turnRunIDs.length > 0) {
      return onStopRuns([...turnRunIDs, ...paneRunIDs]);
    }
    const visibleRunID = currentLeafMessage?.runID?.trim() || "";
    const visibleRunPending = Boolean(
      visibleRunID &&
        (currentLeafMessage?.isPending ||
          currentLeafMessage?.isStreaming ||
          currentLeafMessage?.status?.trim().toLowerCase() === "pending"),
    );
    const visibleActive = findVisibleActiveStreamByRunID(
      activeStreamsRef.current,
      visibleRunID,
      conversationScopeKeyRef.current,
      visibleBranchScopePathRef.current,
      visibleMessagesRef.current,
    );
    if (!visibleActive && visibleRunPending) {
      void cancelServerRuns([visibleRunID]);
      return true;
    }
    const active =
      visibleActive ??
      findLastVisibleActiveStream(
        activeStreamsRef.current,
        conversationScopeKeyRef.current,
        visibleBranchScopePathRef.current,
        visibleMessagesRef.current,
      );
    if (!active) {
      return false;
    }
    cancelStream(active);
    return true;
  }, [
    activeStreamsRef,
    board,
    cancelServerRuns,
    cancelStream,
    conversationScopeKeyRef,
    currentLeafMessage?.isPending,
    currentLeafMessage?.isStreaming,
    currentLeafMessage?.runID,
    currentLeafMessage?.status,
    onStopRuns,
    stopCompareTurn,
    visibleBranchScopePathRef,
    visibleMessagesRef,
  ]);

  return { onStopMessage, onStopRuns };
}
