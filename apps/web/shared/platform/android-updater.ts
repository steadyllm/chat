"use client";

import type { PluginListenerHandle } from "@capacitor/core";

import { isFiniteNumber, isNonEmptyString, isRecord, isString } from "@/shared/lib/type-guards";

import { isMobileApp } from "./runtime";

// In-app updates for the Android APK we host ourselves (the "direct" build).
// Google Play builds update through the store and never ship the native
// AppUpdater plugin (apps/mobile/android/app/src/direct). The release manifest
// lives next to the API, at <server>/android/latest.json:
//
//   { "versionCode": 7, "versionName": "0.4.7", "notes": "…",
//     "url": "https://…/SteadyLLM-0.4.7.apk", "sha256": "<64 hex>" }
//
// The native side downloads the APK, checks the SHA-256 and that it is a newer
// build of this app, and opens the system installer. Android refuses an update
// signed with another key, so the manifest alone cannot swap the app.

type AppUpdaterPlugin = {
  getInfo(): Promise<{ versionCode: number; canInstall: boolean }>;
  download(options: { url: string; sha256: string; versionCode: number }): Promise<void>;
  install(): Promise<void>;
  addListener(event: "downloadProgress", listener: (event: { percent: number }) => void): Promise<PluginListenerHandle>;
};

export type AndroidRelease = {
  versionCode: number;
  versionName: string;
  notes: string;
  url: string;
  sha256: string;
};

// The plugin always travels inside an object: a Capacitor plugin is a proxy,
// so returning it from an async function (or resolving any promise with it)
// calls its missing `then` and rejects. @capacitor/core is loaded lazily so
// browser builds never pull it in.
type UpdaterHandle = { plugin: AppUpdaterPlugin };

let updaterHandle: Promise<UpdaterHandle | null> | null = null;

function loadUpdater(): Promise<UpdaterHandle | null> {
  if (!isAndroidDirectBuild()) return Promise.resolve(null);
  updaterHandle ??= import("@capacitor/core").then(({ Capacitor, registerPlugin }) =>
    // A direct build installed before the updater existed has no native plugin.
    Capacitor.isPluginAvailable("AppUpdater") ? { plugin: registerPlugin<AppUpdaterPlugin>("AppUpdater") } : null,
  );
  return updaterHandle;
}

async function requireUpdater(): Promise<UpdaterHandle> {
  const handle = await loadUpdater();
  if (!handle) throw new Error("in-app updates are not available in this build");
  return handle;
}

/** True in the self-hosted Android build. */
export function isAndroidDirectBuild(): boolean {
  return isMobileApp() && window.Capacitor?.getPlatform?.() === "android" && process.env.NEXT_PUBLIC_MOBILE_DISTRIBUTION === "direct";
}

export function parseAndroidRelease(value: unknown): AndroidRelease | null {
  if (!isRecord(value)) return null;
  const { versionCode, versionName, notes, url, sha256 } = value;
  if (!isFiniteNumber(versionCode) || !Number.isInteger(versionCode) || versionCode <= 0) return null;
  if (!isNonEmptyString(versionName) || !isNonEmptyString(url) || !isString(sha256)) return null;
  if (!/^[0-9a-f]{64}$/iu.test(sha256)) return null;
  let parsed: URL;
  try {
    parsed = new URL(url);
  } catch {
    return null;
  }
  if (parsed.protocol !== "https:") return null;
  return { versionCode, versionName, notes: isString(notes) ? notes : "", url: parsed.href, sha256: sha256.toLowerCase() };
}

/** The published release when it is newer than the installed build, else null. */
export async function checkAndroidUpdate(apiBaseURL: string): Promise<AndroidRelease | null> {
  const handle = await loadUpdater();
  if (!handle || !apiBaseURL) return null;
  const response = await fetch(new URL("/android/latest.json", apiBaseURL), { cache: "no-store", credentials: "omit" });
  if (!response.ok) {
    throw new Error(`release manifest: HTTP ${response.status}`);
  }
  const release = parseAndroidRelease(await response.json());
  if (!release) {
    throw new Error("release manifest is invalid");
  }
  const { versionCode } = await handle.plugin.getInfo();
  return release.versionCode > versionCode ? release : null;
}

/** Download and verify the release, reporting progress (0–100). */
export async function downloadAndroidUpdate(release: AndroidRelease, onProgress: (percent: number) => void): Promise<void> {
  const { plugin } = await requireUpdater();
  const listener = await plugin.addListener("downloadProgress", (event) => onProgress(event.percent));
  try {
    await plugin.download({ url: release.url, sha256: release.sha256, versionCode: release.versionCode });
  } finally {
    await listener.remove();
  }
}

/**
 * Open the system installer for the downloaded release. Resolves "permission"
 * when Android first needs the user to allow installs from this app (the
 * settings page is opened for them); they tap install again afterwards.
 */
export async function installAndroidUpdate(): Promise<"started" | "permission"> {
  try {
    const { plugin } = await requireUpdater();
    await plugin.install();
    return "started";
  } catch (error) {
    if (isRecord(error) && error.code === "INSTALL_PERMISSION") return "permission";
    throw error;
  }
}

/** Run listener whenever the app returns to the foreground; returns a stop function. */
export function onAndroidAppResume(listener: () => void): () => void {
  let stopped = false;
  let remove: (() => void) | null = null;
  void import("@capacitor/app").then(async ({ App }) => {
    const handle = await App.addListener("resume", listener);
    if (stopped) {
      void handle.remove();
    } else {
      remove = () => void handle.remove();
    }
  });
  return () => {
    stopped = true;
    remove?.();
  };
}
