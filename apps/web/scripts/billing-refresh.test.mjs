import assert from "node:assert/strict";
import test from "node:test";

import { BILLING_FOCUS_REFRESH_INTERVAL_MS, shouldRefreshBillingOnFocus } from "../features/settings/model/billing-refresh.ts";

test("focus refreshes are limited to one per 30 seconds", () => {
  assert.equal(BILLING_FOCUS_REFRESH_INTERVAL_MS, 30_000);
  assert.equal(shouldRefreshBillingOnFocus(1_000, 1_000 + 29_999), false);
  assert.equal(shouldRefreshBillingOnFocus(1_000, 1_000 + 30_000), true);
});

test("the first return after opening the user center always refreshes", () => {
  assert.equal(shouldRefreshBillingOnFocus(null, 0), true);
});

test("a custom interval is honoured", () => {
  assert.equal(shouldRefreshBillingOnFocus(0, 4_999, 5_000), false);
  assert.equal(shouldRefreshBillingOnFocus(0, 5_000, 5_000), true);
});
