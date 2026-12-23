// Client platform runtime. Not a security boundary: the backend decides how to
// deliver the refresh token from the X-Client-Platform header plus the request
// Origin, and never trusts client-side flags.

/**
 * True when the page runs inside the Tauri shell.
 * `isTauri` is injected by Tauri at document start, so a browser loading the
 * same bundle reports false — one build serves both targets.
 */
export function isDesktopApp(): boolean {
  return typeof window !== "undefined" && window.isTauri === true;
}

/**
 * True when the page runs inside the Capacitor shell (apps/mobile) on iOS or
 * Android. The native bridge injects `window.Capacitor` before any page script,
 * and only reports a native platform inside the app's own webview.
 */
export function isMobileApp(): boolean {
  return typeof window !== "undefined" && window.Capacitor?.isNativePlatform?.() === true;
}

/** True inside either native shell: the page is a bundled copy, not served by the web origin. */
export function isNativeApp(): boolean {
  return isDesktopApp() || isMobileApp();
}

/** Value for the X-Client-Platform header, or "" for browsers. */
export function resolveClientPlatform(): "" | "desktop" | "mobile" {
  if (isDesktopApp()) return "desktop";
  if (isMobileApp()) return "mobile";
  return "";
}

/**
 * Public address of the web client, for links meant to be opened elsewhere.
 * The browser is already on it; the native shells run a bundled copy whose
 * own origin is useless to others, while the server they talk to also serves
 * the web client. Empty outside the browser.
 */
export function resolvePublicWebOrigin(apiBaseURL: string): string {
  if (typeof window === "undefined") return "";
  return isNativeApp() ? apiBaseURL : window.location.origin;
}
