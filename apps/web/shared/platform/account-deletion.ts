"use client";

import { openExternal } from "./desktop-open";
import { openAccountPageInMobileSheet } from "./mobile-shell";
import { isMobileApp } from "./runtime";

/**
 * Account deletion page of the user center (steadyllm_my /#/account/delete),
 * for accounts that sign in through it. The mobile app asks the page to return
 * to the app when it is done.
 */
/**
 * Slug of the identity provider that signs in through the user center. It
 * matches the main site's CHAT_BILLING_PROVIDER_SLUG, which the main site uses
 * to delete the linked Chat account. Accounts linked only to other providers
 * (GitHub, Google, ...) keep the local deletion flow.
 */
export const USER_CENTER_IDENTITY_PROVIDER = "steadyllm";

export function userCenterAccountDeletionURL(userCenterURL: string): string {
  const url = new URL(userCenterURL);
  url.hash = isMobileApp() ? "/account/delete?return=app" : "/account/delete";
  return url.href;
}

/**
 * Open the user center's account deletion page. In the mobile app it opens in
 * the system sheet and resolves "deleted" once the page reports the deletion
 * (rejects with an AbortError when the user closes the sheet). Elsewhere it
 * opens in the browser and resolves "opened": the result is not reported back,
 * and the next refresh of the session fails once the account is gone.
 */
export async function openUserCenterAccountDeletion(url: string): Promise<"deleted" | "opened"> {
  if (isMobileApp()) {
    await openAccountPageInMobileSheet(url);
    return "deleted";
  }
  await openExternal(url);
  return "opened";
}
