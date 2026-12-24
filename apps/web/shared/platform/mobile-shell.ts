"use client";

import type { LoginData } from "@/shared/api/auth-types";
import { ApiError, apiRequest } from "@/shared/api/http-client";
import { isRecord } from "@/shared/lib/type-guards";

import { isMobileApp } from "./runtime";

// Bindings for the Capacitor shell (apps/mobile). Plugins are imported lazily so
// browser and desktop bundles never evaluate them.
//
// Credential model (docs/ARCHITECTURE.md §5): the refresh token lives in the iOS
// Keychain / Android Keystore. Unlike the desktop shell there is no native
// refresh command, so this module is the only place that reads it back, and
// only to send it to the pinned server's refresh endpoint. Rotation is written
// back here as well; the auth state machine only ever sees the access token.

/** Keychain / Keystore key for the refresh token of the pinned server. */
const REFRESH_TOKEN_KEY = "steadyllm-chat:refresh-token";

/** Custom scheme registered by the native projects (backend providerAuthNativeRedirect). */
export const MOBILE_OAUTH_REDIRECT_URI = "com.deeix.chat:/oauth/callback";
/** Client id the backend accepts with MOBILE_OAUTH_REDIRECT_URI (ProviderAuthNativeClientID). */
export const MOBILE_OAUTH_CLIENT_ID = "com.deeix.chat.native";

export type MobileCredentials = { accessToken: string; sessionID: string };

// Resolve to the module, never to the plugin itself: a Capacitor plugin is a
// proxy that answers every property, so a promise resolved with it calls its
// `then`, which native platforms reject ("then() is not implemented").
function secureStorageModule() {
  return import("capacitor-secure-storage-plugin");
}

async function readRefreshToken(): Promise<string> {
  const { SecureStoragePlugin: storage } = await secureStorageModule();
  try {
    const { value } = await storage.get({ key: REFRESH_TOKEN_KEY });
    return value ?? "";
  } catch {
    // The plugin rejects when the key does not exist.
    return "";
  }
}

// Bumped on every write to the stored session (sign-in, rotation, sign-out). A
// refresh that started before a write must not touch storage afterwards: its
// 401 or its rotated token belongs to the session that was replaced.
let sessionGeneration = 0;

/** Store the refresh token issued at login or rotated by a refresh. */
export async function storeMobileSession(refreshToken: string): Promise<void> {
  if (!refreshToken) return;
  sessionGeneration += 1;
  const { SecureStoragePlugin: storage } = await secureStorageModule();
  await storage.set({ key: REFRESH_TOKEN_KEY, value: refreshToken });
}

export async function clearMobileSession(): Promise<void> {
  sessionGeneration += 1;
  const { SecureStoragePlugin: storage } = await secureStorageModule();
  try {
    await storage.remove({ key: REFRESH_TOKEN_KEY });
  } catch {
    // Nothing stored.
  }
}

/**
 * Rotate the stored refresh token and return short-lived credentials, or null
 * when no session is stored. The request carries `X-Client-Platform: mobile`
 * (http-client), so the server reads the token from the body and returns the
 * rotated one in the response body.
 */
export async function refreshMobileSession(): Promise<MobileCredentials | null> {
  const generation = sessionGeneration;
  const refreshToken = await readRefreshToken();
  if (!refreshToken) {
    return null;
  }
  let data: LoginData;
  try {
    data = await apiRequest<LoginData>("/api/v1/auth/refresh", { method: "POST", body: { refreshToken } });
  } catch (error) {
    if (error instanceof ApiError && error.status === 401 && generation === sessionGeneration) {
      // Revoked, expired or reused: the stored token is useless from now on.
      await clearMobileSession();
    }
    throw error;
  }
  if (!data.accessToken) {
    return null;
  }
  if (generation !== sessionGeneration) {
    // Signed in or out again meanwhile: this refresh answered for the old session.
    return null;
  }
  if (data.refreshToken) {
    await storeMobileSession(data.refreshToken);
  }
  return { accessToken: data.accessToken, sessionID: data.sessionID };
}

/** Open a URL outside the app webview: an in-app browser sheet (SFSafariViewController / Custom Tabs). */
export async function openMobileBrowser(url: string): Promise<void> {
  const { Browser } = await import("@capacitor/browser");
  await Browser.open({ url, presentationStyle: "popover" });
}

async function closeMobileBrowser(): Promise<void> {
  const { Browser } = await import("@capacitor/browser");
  await Browser.close().catch(() => undefined);
}

type AuthSessionPlugin = {
  start(options: { url: string; callbackScheme: string }): Promise<{ url: string }>;
};

// Travels inside an object for the same reason as secureStorageModule above.
type AuthSessionHandle = { plugin: AuthSessionPlugin };

async function loadAuthSession(): Promise<AuthSessionHandle | null> {
  const { Capacitor, registerPlugin } = await import("@capacitor/core");
  // App-local plugin (apps/mobile AuthSessionPlugin); older shells lack it.
  return Capacitor.isPluginAvailable("AuthSession") ? { plugin: registerPlugin<AuthSessionPlugin>("AuthSession") } : null;
}

function isCancelledSignIn(error: unknown): boolean {
  return isRecord(error) && error.code === "CANCELLED";
}

/**
 * Open the provider's authorization page in the system sign-in sheet and
 * resolve with the redirect to MOBILE_OAUTH_REDIRECT_URI. iOS uses
 * ASWebAuthenticationSession, which closes itself on the redirect; Android
 * uses Custom Tabs, or an in-app WebView screen on phones with no Custom Tabs
 * browser, so sign-in never leaves the app. Rejects with an AbortError when the
 * user closes the sheet. The shared callback page verifies the state against
 * the stored request before any exchange.
 */
export function authorizeInMobileSheet(url: string): Promise<URL> {
  return openMobileSheetUntil(url, MOBILE_OAUTH_REDIRECT_URI);
}

/**
 * Where the user center's account deletion page sends the browser when it is
 * done (steadyllm_my DeleteAccountPage with ?return=app).
 */
export const MOBILE_ACCOUNT_DELETED_URI = "com.deeix.chat:/account/deleted";

/**
 * Open a user center page (account deletion) in the same system sheet and
 * resolve once it sends the browser to MOBILE_ACCOUNT_DELETED_URI. Rejects with
 * an AbortError when the user closes the sheet first.
 */
export function openAccountPageInMobileSheet(url: string): Promise<URL> {
  return openMobileSheetUntil(url, MOBILE_ACCOUNT_DELETED_URI);
}

async function openMobileSheetUntil(url: string, expected: string): Promise<URL> {
  const handle = await loadAuthSession();
  if (!handle) {
    // Listen before opening, so a fast redirect cannot be missed.
    const callback = waitForMobileAppURL(expected);
    await openMobileBrowser(url);
    return callback;
  }
  const callbackScheme = new URL(expected).protocol.slice(0, -1);
  let result: { url: string };
  try {
    result = await handle.plugin.start({ url, callbackScheme });
  } catch (error) {
    if (isCancelledSignIn(error)) {
      throw new DOMException("Sheet closed", "AbortError");
    }
    throw error;
  }
  const callback = new URL(result.url);
  if (`${callback.protocol}${callback.pathname}` !== expected) {
    throw new Error("unexpected redirect from the sheet");
  }
  return callback;
}

/**
 * Resolve with the OAuth callback URL when the system opens the app through
 * MOBILE_OAUTH_REDIRECT_URI. Rejects when `signal` aborts. The shared callback
 * page verifies the state against the stored request before any exchange.
 */
export function waitForMobileOAuthCallback(signal?: AbortSignal): Promise<URL> {
  return waitForMobileAppURL(MOBILE_OAUTH_REDIRECT_URI, signal);
}

function waitForMobileAppURL(expected: string, signal?: AbortSignal): Promise<URL> {
  return new Promise((resolve, reject) => {
    let removeListener: (() => void) | null = null;
    let settled = false;
    const finish = (action: () => void) => {
      if (settled) return;
      settled = true;
      removeListener?.();
      signal?.removeEventListener("abort", onAbort);
      action();
    };
    const onAbort = () => finish(() => reject(new DOMException("OAuth sign-in cancelled", "AbortError")));
    signal?.addEventListener("abort", onAbort, { once: true });

    void import("@capacitor/app").then(async ({ App }) => {
      const handle = await App.addListener("appUrlOpen", (event) => {
        let callback: URL;
        try {
          callback = new URL(event.url);
        } catch {
          return;
        }
        if (`${callback.protocol}${callback.pathname}` !== expected) {
          return;
        }
        void closeMobileBrowser();
        finish(() => resolve(callback));
      });
      removeListener = () => void handle.remove();
      if (settled) removeListener();
    }, (error) => finish(() => reject(error)));
  });
}

/** True when the refresh path should go through the mobile shell. */
export function usesMobileSession(): boolean {
  return isMobileApp();
}
