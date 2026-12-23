import { useTranslations } from "next-intl";
import * as React from "react";
import { toast } from "sonner";

import type { BillingOverview } from "@/features/settings/hooks/use-settings-billing-overview";
import { useLocalizedErrorMessage } from "@/i18n/use-localized-error";
import { getBillingOverview, getIAPCatalog, submitAppleTransactions, submitGooglePurchases } from "@/shared/api/billing";
import type { IAPCatalogProductDTO, IAPResultDTO } from "@/shared/api/billing-types";
import { ApiError } from "@/shared/api/http-client";
import {
  type AppStore,
  type StoreProduct,
  type StoreProductKind,
  type StorePurchaseProof,
  StorePurchaseCancelledError,
  finishStorePurchase,
  listStorePurchases,
  loadStoreProducts,
  openStoreSubscriptions,
  purchaseStoreProduct,
} from "@/shared/platform/store-purchases";

/** A product the server sells and the store prices, ready to show. */
export type StoreOffer = StoreProduct & { catalog: IAPCatalogProductDTO };

/** The server takes at most this many purchases per request. */
const SUBMIT_BATCH_SIZE = 20;

/** Results the backend recorded for good: the store transaction can be finished. */
function isSettled(result: IAPResultDTO): boolean {
  return result.status === "fulfilled" || result.status === "skipped";
}

/**
 * In-app purchases for the App Store and Google Play builds, which may not send
 * buyers to the user center. The server's catalog decides what is for sale
 * (and only lists stores it can verify); the store supplies localized prices
 * and takes the payment; the server verifies each purchase and grants it.
 *
 * On open, transactions an interrupted purchase left behind are handed to the
 * server again, so a crash between paying and granting never loses a purchase.
 */
export function useSettingsStorePurchases({
  store,
  accessToken,
  onOverviewChange,
}: {
  store: AppStore | null;
  accessToken: string;
  onOverviewChange: (overview: BillingOverview) => void;
}) {
  const t = useTranslations("settings.subscriptionPage.store");
  const resolveErrorMessage = useLocalizedErrorMessage();
  const [accountToken, setAccountToken] = React.useState("");
  const [offers, setOffers] = React.useState<StoreOffer[]>([]);
  const [available, setAvailable] = React.useState<boolean | null>(null);
  const [loading, setLoading] = React.useState(false);
  const [purchasingID, setPurchasingID] = React.useState<string | null>(null);
  const [restoring, setRestoring] = React.useState(false);

  const reloadOverview = React.useCallback(async () => {
    const data = await getBillingOverview(accessToken);
    onOverviewChange(data.overview);
  }, [accessToken, onOverviewChange]);

  /** Hands store proofs to the server and finishes the ones it recorded. */
  const submit = React.useCallback(async (proofs: StorePurchaseProof[]): Promise<IAPResultDTO[]> => {
    const results: IAPResultDTO[] = [];
    for (let start = 0; start < proofs.length; start += SUBMIT_BATCH_SIZE) {
      const batch = proofs.slice(start, start + SUBMIT_BATCH_SIZE);
      const response = batch[0]?.store === "apple"
        ? await submitAppleTransactions(accessToken, batch.flatMap((proof) => proof.store === "apple" ? [proof.signedTransaction] : []))
        : await submitGooglePurchases(accessToken, batch.flatMap((proof) => proof.store === "google" ? [{ productId: proof.productId, purchaseToken: proof.purchaseToken }] : []));
      await Promise.all(response.results.map(async (result, index) => {
        const proof = batch[index];
        if (proof && isSettled(result)) await finishStorePurchase(proof).catch(() => undefined);
      }));
      results.push(...response.results);
    }
    return results;
  }, [accessToken]);

  React.useEffect(() => {
    if (!store || !accessToken) return;
    let cancelled = false;
    setLoading(true);
    void (async () => {
      try {
        const catalog = await getIAPCatalog(accessToken);
        if (cancelled) return;
        if (!catalog.stores.includes(store)) {
          setAvailable(false);
          return;
        }
        setAccountToken(catalog.accountToken);
        const kinds = catalog.products.flatMap((item): { productId: string; kind: StoreProductKind }[] =>
          item.kind === "subscription" || item.kind === "topup" ? [{ productId: item.productId, kind: item.kind }] : [],
        );
        const priced = await loadStoreProducts(kinds);
        if (cancelled) return;
        setOffers(priced.flatMap((product) => {
          const entry = catalog.products.find((item) => item.productId === product.productId);
          return entry ? [{ ...product, catalog: entry }] : [];
        }));
        setAvailable(true);
        // Hand over what the server may not have seen: purchases an interrupted
        // session paid for, renewals delivered to the device, and purchases made
        // outside the app (offer codes), which only a signed-in device can claim.
        // Every report is idempotent on the server, so repeating them is harmless.
        try {
          const pending = await listStorePurchases({ restore: true });
          if (!cancelled && pending.length > 0) {
            const results = await submit(pending);
            if (results.some((result) => result.status === "fulfilled")) await reloadOverview();
          }
        } catch {
          // Background sync only: the next visit or "restore purchases" retries.
        }
      } catch (error) {
        if (!cancelled) {
          setAvailable((current) => current ?? false);
          toast.error(t("loadFailed"), { description: resolveErrorMessage(error, t("loadFailed")) });
        }
      } finally {
        if (!cancelled) setLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [accessToken, reloadOverview, resolveErrorMessage, store, submit, t]);

  const purchase = React.useCallback(async (offer: StoreOffer): Promise<boolean> => {
    if (purchasingID) return false;
    if (!accountToken) {
      toast.error(t("failed"), { description: t("loadFailed") });
      return false;
    }
    setPurchasingID(offer.productId);
    try {
      const proof = await purchaseStoreProduct(offer, accountToken);
      if (!proof) {
        toast.info(t("pending"));
        return false;
      }
      const [result] = await submit([proof]);
      if (result?.status === "fulfilled" || result?.status === "skipped") {
        await reloadOverview();
        toast.success(t("succeeded"));
        return true;
      }
      const code = result?.errorCode ?? "";
      toast.error(t("failed"), { description: resolveErrorMessage(new ApiError(code, 400, undefined, code), t("failed")) });
      return false;
    } catch (error) {
      if (!(error instanceof StorePurchaseCancelledError)) {
        toast.error(t("failed"), { description: resolveErrorMessage(error, t("failed")) });
      }
      return false;
    } finally {
      setPurchasingID(null);
    }
  }, [accountToken, purchasingID, reloadOverview, resolveErrorMessage, submit, t]);

  const restore = React.useCallback(async () => {
    if (restoring) return;
    if (!accountToken) {
      toast.error(t("failed"), { description: t("loadFailed") });
      return;
    }
    setRestoring(true);
    try {
      const proofs = await listStorePurchases({ restore: true });
      const results = await submit(proofs);
      const restored = results.filter((result) => result.status === "fulfilled").length;
      await reloadOverview();
      if (restored > 0) toast.success(t("restored", { count: restored }));
      else if (results.some((result) => result.errorCode === "iap.account_mismatch")) toast.error(t("accountMismatch"));
      else toast.info(t("nothingToRestore"));
    } catch (error) {
      toast.error(t("failed"), { description: resolveErrorMessage(error, t("failed")) });
    } finally {
      setRestoring(false);
    }
  }, [accountToken, reloadOverview, resolveErrorMessage, restoring, submit, t]);

  const manage = React.useCallback(() => {
    void openStoreSubscriptions().catch((error: unknown) => {
      toast.error(t("failed"), { description: resolveErrorMessage(error, t("failed")) });
    });
  }, [resolveErrorMessage, t]);

  return { store, available, loading, offers, purchasingID, restoring, purchase, restore, manage };
}
