/** Server the store builds talk to. */
export const DEFAULT_MOBILE_API_BASE_URL = "https://chat.steadyllm.com";

/**
 * Validate the API origin for a mobile build: an absolute https origin with no
 * path, query or credentials. Plain http is refused because the app would send
 * credentials over it and iOS App Transport Security blocks it anyway.
 */
export function resolveMobileApiBaseURL(raw) {
  const value = (raw ?? "").trim() || DEFAULT_MOBILE_API_BASE_URL;
  let parsed;
  try {
    parsed = new URL(value);
  } catch {
    throw new Error(`MOBILE_API_BASE_URL is not a URL: ${value}`);
  }
  if (parsed.protocol !== "https:") {
    throw new Error(`MOBILE_API_BASE_URL must use https: ${value}`);
  }
  if (parsed.username || parsed.password || parsed.search || parsed.hash || (parsed.pathname !== "/" && parsed.pathname !== "")) {
    throw new Error(`MOBILE_API_BASE_URL must be a bare origin: ${value}`);
  }
  return parsed.origin;
}

/** Distribution channels: app stores sell plans through in-app purchase, the direct APK through the user center. */
export const MOBILE_DISTRIBUTIONS = ["store", "direct"];

/**
 * Validate the distribution channel (MOBILE_DISTRIBUTION or --distribution).
 * "store" (the default) is the App Store / Google Play build; "direct" is the
 * Android APK we host ourselves. iOS builds always behave as "store".
 */
export function resolveMobileDistribution(raw) {
  const value = (raw ?? "").trim().toLowerCase() || "store";
  if (!MOBILE_DISTRIBUTIONS.includes(value)) {
    throw new Error(`MOBILE_DISTRIBUTION must be store or direct: ${raw}`);
  }
  return value;
}

/** versionCode and versionName from android/app/build.gradle. */
export function readAndroidVersion(gradle) {
  const code = /^\s*versionCode\s+(\d+)\s*$/mu.exec(gradle)?.[1];
  const name = /^\s*versionName\s+"([^"]+)"\s*$/mu.exec(gradle)?.[1];
  if (!code || !name) {
    throw new Error("versionCode / versionName not found in build.gradle");
  }
  return { versionCode: Number(code), versionName: name };
}

/**
 * Release manifest the self-hosted APK polls (<server>/android/latest.json);
 * apps/web/shared/platform/android-updater.ts reads the same shape.
 */
export function buildAndroidReleaseManifest({ versionCode, versionName, notes = "", url, sha256 }) {
  if (!Number.isInteger(versionCode) || versionCode <= 0) {
    throw new Error(`versionCode must be a positive integer: ${versionCode}`);
  }
  if (!/^[0-9a-f]{64}$/u.test(sha256)) {
    throw new Error("sha256 must be 64 lowercase hex characters");
  }
  if (new URL(url).protocol !== "https:") {
    throw new Error(`APK url must use https: ${url}`);
  }
  return { versionCode, versionName, notes, url, sha256 };
}
