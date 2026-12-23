"use client";

import { openUrl } from "@tauri-apps/plugin-opener";

import { openMobileBrowser } from "./mobile-shell";
import { isDesktopApp, isMobileApp } from "./runtime";

/** Open an http(s) URL in the system browser (in-app browser sheet on mobile, new tab in a browser build). */
export async function openExternal(url: string): Promise<void> {
  if (isDesktopApp()) {
    await openUrl(url);
    return;
  }
  if (isMobileApp()) {
    await openMobileBrowser(url);
    return;
  }
  window.open(url, "_blank", "noopener,noreferrer");
}

/**
 * Intercept a native anchor only inside the native shells, whose webviews must not
 * navigate away from the bundled app. Browser anchors keep their native behavior.
 */
export function openExternalInDesktop(url: string): Promise<void> | null {
  return isDesktopApp() || isMobileApp() ? openExternal(url) : null;
}
