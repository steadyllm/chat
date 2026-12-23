"use client";

import { Separator } from "@/components/ui/separator";
import { BillingConfigSection } from "@/features/admin/components/sections/billing/billing-config";
import { BillingMCPToolsSection } from "@/features/admin/components/sections/billing/billing-mcp-tools";
import { BillingPlanSection } from "@/features/admin/components/sections/billing/billing-plan";
import { BillingPricesSection } from "@/features/admin/components/sections/billing/billing-prices";
import { BillingRedemptionSection } from "@/features/admin/components/sections/billing/billing-redemption";
import { BillingToolsSection } from "@/features/admin/components/sections/billing/billing-tools";
import { useAdminBillingReference } from "@/features/admin/hooks/use-admin-billing-reference";
import { FeatureGate } from "@/shared/capabilities";
import { DEFAULT_BRANDING } from "@/shared/config/branding";
import { resolveRedeemLink, resolveSubscriptionLink } from "@/shared/config/branding-links";
import { useBranding } from "@/shared/config/branding-provider";

export function AdminBillingPage() {
  const billing = useAdminBillingReference();
  const billingMode = billing.billingConfig?.mode ?? "self";
  // While the user center redeems gift cards, Chat's own codes have no entry point for users,
  // so the section stays hidden. Clearing the subscription link brings it back.
  const branding = useBranding();
  const redeemsInUserCenter = resolveRedeemLink(
    resolveSubscriptionLink(branding.subscriptionURL, DEFAULT_BRANDING.subscriptionURL),
    branding.userCenterURL,
    DEFAULT_BRANDING.userCenterURL,
  ) !== null;

  return (
    <div className="space-y-8 pb-10">
      <BillingConfigSection
        billingConfig={billing.billingConfig}
        setBillingConfig={billing.setBillingConfig}
        paymentSettings={billing.paymentSettings}
        setPaymentSettings={billing.setPaymentSettings}
        savedPaymentSettings={billing.savedPaymentSettings}
        setSavedPaymentSettings={billing.setSavedPaymentSettings}
        paymentConfiguredMap={billing.paymentConfiguredMap}
        setPaymentConfiguredMap={billing.setPaymentConfiguredMap}
        loading={billing.loading}
      />

      <FeatureGate feature="billingGating">
        {redeemsInUserCenter ? null : (
          <>
            <Separator className="mx-1 my-10" />

            <BillingRedemptionSection
              plans={billing.plans}
              billingMode={billingMode}
              loading={billing.loading}
            />
          </>
        )}

        <Separator className="mx-1 my-10" />

        <BillingPlanSection
          plans={billing.plans}
          setPlans={billing.setPlans}
          permissionGroups={billing.permissionGroups}
          loading={billing.loading}
        />
      </FeatureGate>

      <Separator className="mx-1 my-10" />

      <BillingPricesSection
        models={billing.models}
        pricingItems={billing.pricingItems}
        setPricingItems={billing.setPricingItems}
        loading={billing.loading}
      />

      <Separator className="mx-1 my-10" />

      <BillingToolsSection
        billingConfig={billing.billingConfig}
        setBillingConfig={billing.setBillingConfig}
        loading={billing.loading}
      />

      <Separator className="mx-1 my-10" />

      <BillingMCPToolsSection />
    </div>
  );
}
