import assert from "node:assert/strict";
import test from "node:test";

// features/shell/model/user-menu-links.ts re-exports resolveUserMenuLink from this shared module.
import { pickPortalLink, resolveRedeemLink, resolveSubscriptionLink, resolveUserMenuLink } from "../shared/config/branding-links.ts";
import { SETTINGS_SECTIONS, resolveSettingsSectionFromPath } from "../features/settings/model/settings-sections.ts";

const fallback = "https://my.steadyllm.com/";
const subscriptionFallback = "https://my.steadyllm.com/#/plan?product=chat";

test("user-menu destinations accept valid HTTP(S) links", () => {
  assert.equal(resolveUserMenuLink(" https://portal.example.com/account ", fallback), "https://portal.example.com/account");
  assert.equal(resolveUserMenuLink("http://localhost:8080/", fallback), "http://localhost:8080/");
});

test("unsafe or unavailable branding links fall back to the official destination", () => {
  for (const value of [undefined, "", "javascript:alert(1)", "//example.com", "https:example.com", "https://user:pass@example.com/", "https://example.com/with space", "https://example.com\\evil"]) {
    assert.equal(resolveUserMenuLink(value, fallback), fallback);
  }
  assert.equal(resolveUserMenuLink("javascript:alert(1)", undefined), null);
});

test("subscription link keeps the hash route and query", () => {
  assert.equal(resolveSubscriptionLink(" https://portal.example.com/#/plan?product=chat ", subscriptionFallback), "https://portal.example.com/#/plan?product=chat");
  assert.equal(resolveSubscriptionLink(undefined, subscriptionFallback), subscriptionFallback);
});

test("an empty subscription link from the server disables the redirect", () => {
  assert.equal(resolveSubscriptionLink("", subscriptionFallback), null);
  assert.equal(resolveSubscriptionLink("   ", subscriptionFallback), null);
});

test("unsafe subscription links fall back to the built-in destination", () => {
  for (const value of ["javascript:alert(1)", "//example.com/plan", "https://user:pass@example.com/", "https://example.com\\evil", "ftp://example.com/"]) {
    assert.equal(resolveSubscriptionLink(value, subscriptionFallback), subscriptionFallback);
  }
  assert.equal(resolveSubscriptionLink("javascript:alert(1)", undefined), null);
});

test("gift cards are redeemed in the user center while it takes payments", () => {
  assert.equal(resolveRedeemLink(subscriptionFallback, " https://portal.example.com/ ", fallback), "https://portal.example.com/");
  assert.equal(resolveRedeemLink(subscriptionFallback, undefined, fallback), fallback);
});

test("without a subscription link Chat keeps its own redemption dialog", () => {
  assert.equal(resolveRedeemLink(null, "https://portal.example.com/", fallback), null);
});

test("an unsafe user center link never becomes the redeem destination", () => {
  assert.equal(resolveRedeemLink(subscriptionFallback, "javascript:alert(1)", undefined), null);
  assert.equal(resolveRedeemLink(subscriptionFallback, "https://user:pass@example.com/", fallback), fallback);
});

test("about is not an available user settings section", () => {
  assert.equal(SETTINGS_SECTIONS.some((section) => section.id === "about"), false);
  assert.equal(resolveSettingsSectionFromPath("/settings/about", "/settings"), null);
  assert.equal(resolveSettingsSectionFromPath("/settings/general", "/settings")?.id, "general");
});

test("portal sign-in links are used only on the user center's own origin", () => {
  const signIn = "https://my.steadyllm.com/#/login?redirect=plan%3Fproduct%3Dchat&verify=abc";
  assert.equal(pickPortalLink(signIn, subscriptionFallback), signIn);
  assert.equal(pickPortalLink("", subscriptionFallback), subscriptionFallback);
  assert.equal(pickPortalLink(null, subscriptionFallback), subscriptionFallback);
  assert.equal(pickPortalLink("https://evil.example.com/#/login?verify=abc", subscriptionFallback), subscriptionFallback);
  assert.equal(pickPortalLink("http://my.steadyllm.com/#/login?verify=abc", subscriptionFallback), subscriptionFallback);
  assert.equal(pickPortalLink("https://user:pass@my.steadyllm.com/", subscriptionFallback), subscriptionFallback);
  assert.equal(pickPortalLink("javascript:alert(1)", subscriptionFallback), subscriptionFallback);
});
