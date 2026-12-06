"use client";

import { openUrl } from "@tauri-apps/plugin-opener";

import { isDesktopApp } from "./runtime";

/** Open an http(s) URL in the system browser (new tab in a browser build). */
export async function openExternal(url: string): Promise<void> {
  if (isDesktopApp()) {
    await openUrl(url);
    return;
  }
  window.open(url, "_blank", "noopener,noreferrer");
}

/** Intercept a native anchor only in the desktop shell. Browser anchors keep their native behavior. */
export function openExternalInDesktop(url: string): Promise<void> | null {
  return isDesktopApp() ? openExternal(url) : null;
}
