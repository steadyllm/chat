"use client";

import { createPortalHandoff } from "@/shared/api/auth";
import type { PortalHandoffTarget } from "@/shared/api/auth-types";
import { pickPortalLink } from "@/shared/config/branding-links";

import { openExternal } from "./desktop-open";
import { isNativeApp } from "./runtime";

/** Past this the plain link opens instead; signing in by hand beats waiting. */
const PORTAL_HANDOFF_TIMEOUT_MS = 8_000;

/**
 * Ask the server for a one-time user center sign-in link. Any failure (no stored grant,
 * revoked grant, Core down, timeout) yields the plain link, where the user signs in by hand.
 */
export async function resolvePortalLink(
  accessToken: string | null | undefined,
  target: PortalHandoffTarget,
  fallbackURL: string,
): Promise<string> {
  if (!accessToken) return fallbackURL;
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), PORTAL_HANDOFF_TIMEOUT_MS);
  try {
    const result = await createPortalHandoff(accessToken, target, controller.signal);
    return result.fallback ? fallbackURL : pickPortalLink(result.url, fallbackURL);
  } catch {
    return fallbackURL;
  } finally {
    clearTimeout(timer);
  }
}

/**
 * Open the user center signed in when possible. The native apps hand the link to the system
 * browser (an in-app browser sheet on mobile). A browser build either navigates this tab (`sameTab`) or opens a new one: the new
 * tab is opened before the request so popup blockers still see the click, then pointed at
 * the link once it is known.
 */
export async function openPortalLink({
  accessToken,
  target,
  fallbackURL,
  sameTab = false,
}: {
  accessToken: string | null | undefined;
  target: PortalHandoffTarget;
  fallbackURL: string;
  sameTab?: boolean;
}): Promise<void> {
  if (isNativeApp()) {
    await openExternal(await resolvePortalLink(accessToken, target, fallbackURL));
    return;
  }
  if (sameTab) {
    window.location.assign(await resolvePortalLink(accessToken, target, fallbackURL));
    return;
  }
  const pending = window.open("", "_blank");
  if (pending) {
    try {
      // The new tab must not be able to reach back into Chat once it leaves about:blank.
      pending.opener = null;
    } catch {
      // Some browsers already return a detached window.
    }
  }
  const url = await resolvePortalLink(accessToken, target, fallbackURL);
  if (pending && !pending.closed) {
    pending.location.replace(url);
    return;
  }
  window.open(url, "_blank", "noopener,noreferrer");
}
