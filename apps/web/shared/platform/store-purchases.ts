"use client";

import { resolveAppStore } from "./runtime";

// In-app purchase bindings for the store builds of the mobile app
// (@capgo/native-purchases over StoreKit 2 and Google Play Billing). The plugin
// is imported lazily so browser, desktop and direct-APK bundles never load it.
//
// The server is the only one that decides what a purchase grants: the device
// hands the store's proof to the backend (StoreKit signed transaction, Play
// purchase token) and only finishes the transaction once the backend has
// recorded it. Google purchases are acknowledged or consumed by the backend
// itself, after it grants them; Apple transactions are finished here.

export type AppStore = "apple" | "google";

export type StoreProductKind = "subscription" | "topup";

/** A store product as the store prices it for this user. */
export type StoreProduct = {
  productId: string;
  kind: StoreProductKind;
  title: string;
  priceString: string;
  /** Google Play offer to buy (subscriptions need one); unused on iOS. */
  offerToken?: string;
};

/** Store proof of one purchase, ready for the backend. */
export type StorePurchaseProof =
  | { store: "apple"; productId: string; transactionId: string; signedTransaction: string }
  | { store: "google"; productId: string; transactionId: string; purchaseToken: string };

async function plugin() {
  return import("@capgo/native-purchases");
}

/** The store this build sells through, or null when purchases go to the user center. */
export function currentAppStore(): AppStore | null {
  return resolveAppStore();
}

/** Loads store prices for the products the server sells. Unknown products are left out. */
export async function loadStoreProducts(products: { productId: string; kind: StoreProductKind }[]): Promise<StoreProduct[]> {
  const { NativePurchases, PURCHASE_TYPE } = await plugin();
  const result: StoreProduct[] = [];
  for (const kind of ["subscription", "topup"] as const) {
    const ids = products.filter((item) => item.kind === kind).map((item) => item.productId);
    if (ids.length === 0) continue;
    const { products: found } = await NativePurchases.getProducts({
      productIdentifiers: ids,
      productType: kind === "subscription" ? PURCHASE_TYPE.SUBS : PURCHASE_TYPE.INAPP,
    });
    for (const product of found) {
      if (!ids.includes(product.identifier)) continue;
      result.push({
        productId: product.identifier,
        kind,
        title: product.title,
        priceString: product.priceString,
        offerToken: product.offerToken,
      });
    }
  }
  return result;
}

type NativeTransaction = Awaited<ReturnType<Awaited<ReturnType<typeof plugin>>["NativePurchases"]["purchaseProduct"]>>;

function toProof(store: AppStore, transaction: NativeTransaction): StorePurchaseProof | null {
  if (store === "apple") {
    if (!transaction.jwsRepresentation) return null;
    return {
      store,
      productId: transaction.productIdentifier,
      transactionId: transaction.transactionId,
      signedTransaction: transaction.jwsRepresentation,
    };
  }
  const purchaseToken = transaction.purchaseToken ?? transaction.transactionId;
  if (!purchaseToken) return null;
  return { store, productId: transaction.productIdentifier, transactionId: purchaseToken, purchaseToken };
}

/** Thrown when the user closes the store sheet without paying. */
export class StorePurchaseCancelledError extends Error {
  constructor() {
    super("purchase cancelled");
    this.name = "StorePurchaseCancelledError";
  }
}

function isCancellation(error: unknown): boolean {
  const text = error instanceof Error ? `${error.message} ${(error as { code?: string }).code ?? ""}` : String(error);
  return /cancel/i.test(text);
}

/**
 * Opens the store's purchase sheet. `accountToken` comes from the server's
 * catalog and ties the purchase (and every renewal) to the signed-in account.
 * Returns null when the purchase is pending (for example Ask to Buy, or a cash
 * payment on Google Play); the store reports it once it completes.
 */
export async function purchaseStoreProduct(product: StoreProduct, accountToken: string): Promise<StorePurchaseProof | null> {
  const store = currentAppStore();
  if (!store) throw new Error("in-app purchases are not available in this build");
  const { NativePurchases, PURCHASE_TYPE } = await plugin();
  // On Google Play a different plan must replace the running subscription, or
  // the user ends up paying for both. The unused time of the old plan is
  // credited to the new one (WITH_TIME_PRORATION); the server takes the old
  // plan's remaining time back when it sees the linked purchase. iOS handles
  // this itself within the subscription group.
  const replacing = store === "google" && product.kind === "subscription" ? await runningGoogleSubscription(product.productId) : null;
  let transaction: NativeTransaction;
  try {
    transaction = await NativePurchases.purchaseProduct({
      productIdentifier: product.productId,
      productType: product.kind === "subscription" ? PURCHASE_TYPE.SUBS : PURCHASE_TYPE.INAPP,
      offerToken: store === "google" ? product.offerToken : undefined,
      appAccountToken: accountToken,
      // The backend grants first and then finishes (Google) or tells us to (Apple).
      autoAcknowledgePurchases: false,
      ...(replacing
        ? { oldPurchaseToken: replacing.purchaseToken, oldProductIdentifier: replacing.productId, replacementMode: "WITH_TIME_PRORATION" as const }
        : {}),
    });
  } catch (error) {
    if (isCancellation(error)) throw new StorePurchaseCancelledError();
    throw error;
  }
  if (store === "google" && transaction.purchaseState !== undefined && transaction.purchaseState !== "1") return null;
  return toProof(store, transaction);
}

/** The device's running Google Play subscription to another product, if any. */
async function runningGoogleSubscription(productId: string): Promise<{ productId: string; purchaseToken: string } | null> {
  const { NativePurchases, PURCHASE_TYPE } = await plugin();
  try {
    const { supported } = await NativePurchases.isSubscriptionReplacementSupported();
    if (!supported) return null;
  } catch {
    // Native builds before the replacement API: buy as a new subscription.
    return null;
  }
  const { purchases } = await NativePurchases.getPurchases({ productType: PURCHASE_TYPE.SUBS });
  const running = purchases.find((purchase) =>
    purchase.productIdentifier !== productId && purchase.purchaseState === "1" && purchase.isActive !== false && purchase.purchaseToken,
  );
  return running?.purchaseToken ? { productId: running.productIdentifier, purchaseToken: running.purchaseToken } : null;
}

/**
 * Purchases the backend has not seen yet: transactions left unfinished by an
 * interrupted purchase, plus (when `restore` is set) every current purchase of
 * this store account, for "restore purchases".
 */
export async function listStorePurchases({ restore }: { restore: boolean }): Promise<StorePurchaseProof[]> {
  const store = currentAppStore();
  if (!store) return [];
  const { NativePurchases } = await plugin();
  const transactions: NativeTransaction[] = [];
  const { transactions: unfinished } = await NativePurchases.getUnfinishedTransactions();
  transactions.push(...unfinished);
  if (restore) {
    // Not filtered by account token: purchases made outside the app carry none,
    // and the server decides which account each purchase belongs to.
    const { purchases } = await NativePurchases.getPurchases(store === "apple" ? { onlyCurrentEntitlements: true } : {});
    transactions.push(...purchases);
  }
  const seen = new Set<string>();
  const proofs: StorePurchaseProof[] = [];
  for (const transaction of transactions) {
    const proof = toProof(store, transaction);
    if (!proof || seen.has(proof.transactionId)) continue;
    seen.add(proof.transactionId);
    proofs.push(proof);
  }
  return proofs;
}

/** Finishes an Apple transaction the backend has recorded. Google needs nothing: the backend acknowledges. */
export async function finishStorePurchase(proof: StorePurchaseProof): Promise<void> {
  if (proof.store !== "apple") return;
  const { NativePurchases } = await plugin();
  await NativePurchases.finishTransaction({ transactionId: proof.transactionId });
}

/** Opens the store's own subscription management page (cancel, change plan). */
export async function openStoreSubscriptions(): Promise<void> {
  const { NativePurchases } = await plugin();
  await NativePurchases.manageSubscriptions();
}
