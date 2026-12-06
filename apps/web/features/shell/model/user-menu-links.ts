/**
 * Resolve public navigation destinations without trusting a malformed branding
 * response. Only credential-free absolute HTTP(S) links may leave the app.
 */
export function resolveUserMenuLink(value: string | undefined, fallback: string | undefined): string | null {
  for (const candidate of [value, fallback]) {
    if (typeof candidate !== "string") continue;
    const trimmed = candidate.trim();
    if (!/^https?:\/\//i.test(trimmed) || trimmed.includes("\\") || /\s/.test(trimmed)) continue;
    try {
      const parsed = new URL(trimmed);
      if ((parsed.protocol === "https:" || parsed.protocol === "http:") && parsed.hostname && !parsed.username && !parsed.password) {
        return parsed.href;
      }
    } catch {
      // Try the built-in public destination instead.
    }
  }
  return null;
}
