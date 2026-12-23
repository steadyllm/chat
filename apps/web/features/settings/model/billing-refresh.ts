/** Shortest gap between two automatic billing refreshes triggered by focus or visibility. */
export const BILLING_FOCUS_REFRESH_INTERVAL_MS = 30_000;

/**
 * Whether a focus or visibility event may refresh the billing overview. `lastRefreshAt`
 * is null right after the user left for the user center, so the first return always refreshes.
 */
export function shouldRefreshBillingOnFocus(
  lastRefreshAt: number | null,
  now: number,
  minIntervalMs: number = BILLING_FOCUS_REFRESH_INTERVAL_MS,
): boolean {
  if (lastRefreshAt === null) return true;
  return now - lastRefreshAt >= minIntervalMs;
}
