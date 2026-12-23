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

/**
 * Resolve where the subscription page sends purchases. An empty string from the server
 * turns the redirect off (null keeps Chat's built-in checkout); a missing or unsafe value,
 * as from an older server, falls back to the built-in destination.
 */
export function resolveSubscriptionLink(value: string | undefined, fallback: string | undefined): string | null {
  if (typeof value === "string" && value.trim() === "") return null;
  return resolveUserMenuLink(value, fallback);
}

/**
 * Choose between a one-time user center sign-in link and the plain link it stands in for.
 * The sign-in link is used only when it is a credential-free link on the plain link's own
 * origin, so a bad server answer can never send the user to another site.
 */
export function pickPortalLink(handoffURL: string | null | undefined, fallbackURL: string): string {
  const candidate = typeof handoffURL === "string" ? resolveUserMenuLink(handoffURL, undefined) : null;
  if (!candidate) return fallbackURL;
  try {
    return new URL(candidate).origin === new URL(fallbackURL).origin ? candidate : fallbackURL;
  } catch {
    return fallbackURL;
  }
}

/**
 * Where gift cards are redeemed. While the user center takes payments (a subscription link
 * is set) it also owns redemption, so this returns its link; null keeps Chat's own dialog.
 */
export function resolveRedeemLink(subscriptionLink: string | null, userCenterValue: string | undefined, fallback: string | undefined): string | null {
  if (!subscriptionLink) return null;
  return resolveUserMenuLink(userCenterValue, fallback);
}
