import { useTranslations } from "next-intl";
import * as React from "react";
import { toast } from "sonner";

import type { BillingOverview } from "@/features/settings/hooks/use-settings-billing-overview";
import { shouldRefreshBillingOnFocus } from "@/features/settings/model/billing-refresh";
import { useLocalizedErrorMessage } from "@/i18n/use-localized-error";
import { getBillingOverview } from "@/shared/api/billing";
import { openPortalLink } from "@/shared/platform/portal-handoff";

/**
 * Sends purchases to the user center when the server configures a subscription link,
 * signed in through a one-time link when the server can issue one (otherwise the plain link).
 * The user center takes the payment and grants the entitlement, so this page only needs
 * to reload the overview: on its own when the window regains focus or becomes visible
 * (at most once per 30 seconds), and on demand through the "paid already? refresh" button.
 * Gift cards are redeemed in the user center too: `openRedeem` opens its overview, where
 * the redeem form lives, and the same return refresh picks up what the card granted.
 */
export function useSettingsSubscriptionRedirect({
  accessToken,
  subscriptionURL,
  userCenterURL,
  onOverviewChange,
}: {
  accessToken: string;
  subscriptionURL: string | null;
  userCenterURL: string | null;
  onOverviewChange: (overview: BillingOverview) => void;
}) {
  const t = useTranslations("settings.subscriptionPage");
  const resolveErrorMessage = useLocalizedErrorMessage();
  const [awaitingPayment, setAwaitingPayment] = React.useState(false);
  const [refreshing, setRefreshing] = React.useState(false);
  const lastRefreshAtRef = React.useRef<number | null>(Date.now());
  const refreshingRef = React.useRef(false);

  const refresh = React.useCallback(async (manual: boolean) => {
    if (refreshingRef.current) return;
    refreshingRef.current = true;
    lastRefreshAtRef.current = Date.now();
    if (manual) setRefreshing(true);
    try {
      const data = await getBillingOverview(accessToken);
      onOverviewChange(data.overview);
      if (manual) toast.success(t("userCenter.refreshed"));
    } catch (error) {
      if (manual) toast.error(t("toasts.subscriptionLoadFailed"), { description: resolveErrorMessage(error, t("toasts.retryLater")) });
    } finally {
      refreshingRef.current = false;
      if (manual) setRefreshing(false);
    }
  }, [accessToken, onOverviewChange, resolveErrorMessage, t]);

  React.useEffect(() => {
    if (!subscriptionURL) return;
    const handleReturn = () => {
      if (document.visibilityState === "hidden") return;
      if (!shouldRefreshBillingOnFocus(lastRefreshAtRef.current, Date.now())) return;
      void refresh(false);
    };
    window.addEventListener("focus", handleReturn);
    document.addEventListener("visibilitychange", handleReturn);
    return () => {
      window.removeEventListener("focus", handleReturn);
      document.removeEventListener("visibilitychange", handleReturn);
    };
  }, [refresh, subscriptionURL]);

  const open = React.useCallback(() => {
    if (!subscriptionURL) return;
    // The first return after leaving always refreshes, however soon it comes.
    lastRefreshAtRef.current = null;
    setAwaitingPayment(true);
    void openPortalLink({ accessToken, target: "subscription", fallbackURL: subscriptionURL }).catch((error: unknown) => {
      toast.error(t("userCenter.openFailed"), { description: resolveErrorMessage(error, subscriptionURL) });
    });
  }, [accessToken, resolveErrorMessage, subscriptionURL, t]);

  const openRedeem = React.useCallback(() => {
    if (!userCenterURL) return;
    lastRefreshAtRef.current = null;
    setAwaitingPayment(true);
    void openPortalLink({ accessToken, target: "user_center", fallbackURL: userCenterURL }).catch((error: unknown) => {
      toast.error(t("userCenter.openFailed"), { description: resolveErrorMessage(error, userCenterURL) });
    });
  }, [accessToken, resolveErrorMessage, t, userCenterURL]);

  return {
    awaitingPayment,
    refreshing,
    open,
    openRedeem: userCenterURL ? openRedeem : null,
    refresh: React.useCallback(() => void refresh(true), [refresh]),
  };
}
