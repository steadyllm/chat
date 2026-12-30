"use client";

import * as React from "react";
import {
  type ActiveStream,
  branchRunIsVisible,
  clearCancelSettlementTimer,
  findLastVisibleActiveStream,
  findVisibleActiveStreamByRunID,
} from "@/features/chat/model/message-submit-branching";
import type { ChatAreaMessage } from "@/features/chat/types/messages";
import { cancelMessageGeneration } from "@/shared/api/conversation";
import { resolveAccessToken } from "@/shared/auth/resolve-access-token";

const GENERATION_CANCEL_SETTLEMENT_TIMEOUT_MS = 25_000;

// Stop generation on the visible branch: cancel the visible active stream first, and abort the connection as a fallback if the cancel request doesn't settle in time.
export function useChatStopMessage({
  activeStreamsRef,
  stopCompareTurn,
  currentLeafMessage,
  conversationScopeKeyRef,
  visibleBranchScopePathRef,
  visibleMessagesRef,
  reload,
}: {
  activeStreamsRef: React.RefObject<Map<string, ActiveStream>>;
  // Ends the visible compare turn and returns its run IDs; empty when none is running.
  stopCompareTurn: () => string[];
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

  return React.useCallback(() => {
    const compareStreams = stopCompareTurn()
      .map((runID) => activeStreamsRef.current.get(runID))
      .filter((active) => active !== undefined);
    if (compareStreams.length > 0) {
      for (const active of compareStreams) {
        cancelStream(active);
      }
      return true;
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
      void resolveAccessToken().then(async (token) => {
        if (!token) {
          return;
        }
        await cancelMessageGeneration(token, visibleRunID).catch((): undefined => undefined);
        reload();
      });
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
    cancelStream,
    conversationScopeKeyRef,
    currentLeafMessage?.isPending,
    currentLeafMessage?.isStreaming,
    currentLeafMessage?.runID,
    currentLeafMessage?.status,
    reload,
    stopCompareTurn,
    visibleBranchScopePathRef,
    visibleMessagesRef,
  ]);
}
