"use client";

import { openAccountPageInMobileSheet } from "./mobile-shell";

/**
 * Slug of the identity provider that signs in through the user center. It
 * matches the main site's CHAT_BILLING_PROVIDER_SLUG, which the main site uses
 * to delete the linked Chat account. Accounts linked only to other providers
 * (GitHub, Google, ...) keep the local deletion flow.
 */
export const USER_CENTER_IDENTITY_PROVIDER = "steadyllm";

/**
 * Account deletion page of the user center (steadyllm_my /#/account/delete),
 * for accounts that sign in through it. Only the iOS app offers account
 * deletion, so the page is always asked to return to the app when it is done.
 */
export function userCenterAccountDeletionURL(userCenterURL: string): string {
  const url = new URL(userCenterURL);
  url.hash = "/account/delete?return=app";
  return url.href;
}

/**
 * Open the user center's account deletion page in the system sheet. Resolves
 * once the page reports the deletion, and rejects with an AbortError when the
 * user closes the sheet.
 */
export async function openUserCenterAccountDeletion(url: string): Promise<void> {
  await openAccountPageInMobileSheet(url);
}
