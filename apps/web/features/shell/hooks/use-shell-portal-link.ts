import * as React from "react";

import { useAuthSession } from "@/shared/auth/auth-session-context";
import { openPortalLink } from "@/shared/platform/portal-handoff";

/**
 * Opens the user center from the user menu, signed in through a one-time link when the
 * server can issue one. A browser build keeps the menu link's same-tab navigation; the
 * desktop app opens the system browser.
 */
export function useShellPortalLink() {
  const { accessToken } = useAuthSession();
  return React.useCallback(
    (fallbackURL: string) => openPortalLink({ accessToken, target: "user_center", fallbackURL, sameTab: true }),
    [accessToken],
  );
}
