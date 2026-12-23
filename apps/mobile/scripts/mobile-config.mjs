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
