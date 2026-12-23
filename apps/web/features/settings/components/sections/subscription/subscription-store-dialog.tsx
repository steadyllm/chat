"use client";

import { useTranslations } from "next-intl";

import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { SpinnerLabel } from "@/components/ui/spinner";
import type { StoreOffer } from "@/features/settings/hooks/use-settings-store-purchases";
import { formatPlanCredit } from "@/features/settings/model/subscription-format";
import type { BillingDisplayOptions } from "@/entities/billing";

const NANOUSD_PER_USD = 1_000_000_000;

/**
 * Store products of one kind (plans or top-ups) with the store's own localized
 * price. Paying happens in the store's sheet; this dialog only picks the product.
 */
export function SubscriptionStoreDialog({
  open,
  kind,
  store,
  offers,
  loading,
  purchasingID,
  billingDisplay,
  onOpenChange,
  onPurchase,
}: {
  open: boolean;
  kind: "subscription" | "topup";
  store: "apple" | "google";
  offers: StoreOffer[];
  loading: boolean;
  purchasingID: string | null;
  billingDisplay: BillingDisplayOptions;
  onOpenChange: (open: boolean) => void;
  onPurchase: (offer: StoreOffer) => void;
}) {
  const t = useTranslations("settings.subscriptionPage.store");
  const storeName = t(`storeName.${store}`);
  const items = offers.filter((offer) => offer.kind === kind);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{kind === "subscription" ? t("dialogTitle") : t("topUpDialogTitle")}</DialogTitle>
          <DialogDescription>
            {kind === "subscription" ? t("dialogDescription", { store: storeName }) : t("topUpDialogDescription", { store: storeName })}
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-2">
          {loading ? (
            <p className="py-6 text-center text-xs text-muted-foreground"><SpinnerLabel>{t("loading")}</SpinnerLabel></p>
          ) : items.length === 0 ? (
            <p className="py-6 text-center text-xs text-muted-foreground">{t("empty")}</p>
          ) : items.map((offer) => {
            const subtitle = offer.catalog.kind === "topup"
              ? t("credit", { credit: formatPlanCredit((offer.catalog.creditNanousd ?? 0) / NANOUSD_PER_USD, billingDisplay) })
              : offer.title;
            return (
              <div key={offer.productId} className="flex items-center justify-between gap-3 rounded-md bg-muted/30 px-3 py-3">
                <div className="min-w-0 space-y-1">
                  <p className="truncate text-sm font-medium">{offer.catalog.planName || offer.title}</p>
                  <p className="truncate text-xs text-muted-foreground">{subtitle}</p>
                </div>
                <Button
                  type="button"
                  size="sm"
                  className="h-8 shrink-0 px-3 shadow-none"
                  disabled={purchasingID !== null}
                  onClick={() => onPurchase(offer)}
                >
                  {purchasingID === offer.productId ? <SpinnerLabel>{t("purchasing")}</SpinnerLabel> : offer.priceString}
                </Button>
              </div>
            );
          })}
        </div>
      </DialogContent>
    </Dialog>
  );
}
