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
