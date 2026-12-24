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

/**
 * App store that sells plans in this build, or null when plans are bought in
 * the user center. iOS builds always ship through the App Store. Android builds
 * go to Google Play unless built with NEXT_PUBLIC_MOBILE_DISTRIBUTION=direct
 * (the APK distributed from our own site), which keeps the user center links.
 */
export function resolveAppStore(): "apple" | "google" | null {
  if (!isMobileApp()) return null;
  const platform = window.Capacitor?.getPlatform?.();
  if (platform === "ios") return "apple";
  if (platform === "android" && process.env.NEXT_PUBLIC_MOBILE_DISTRIBUTION !== "direct") return "google";
  return null;
}

/**
 * True in the iOS app. Account deletion is offered only there: the App Store
 * requires it inside the app, and other clients do not show it.
 */
export function isAppleApp(): boolean {
  return resolveAppStore() === "apple";
}

/**
 * True in the App Store and Google Play builds. Store rules require plans to be
 * sold through in-app purchase there, so purchase links to the user center,
 * Chat's own checkout and gift card redemption are all hidden.
 */
export function isStoreBuild(): boolean {
  return resolveAppStore() !== null;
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
