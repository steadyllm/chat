import assert from "node:assert/strict";
import { test } from "node:test";

import { DEFAULT_MOBILE_API_BASE_URL, resolveMobileApiBaseURL, resolveMobileDistribution } from "./mobile-config.mjs";

test("defaults to the production server", () => {
  assert.equal(resolveMobileApiBaseURL(undefined), DEFAULT_MOBILE_API_BASE_URL);
  assert.equal(resolveMobileApiBaseURL("  "), DEFAULT_MOBILE_API_BASE_URL);
});

test("normalises an https origin", () => {
  assert.equal(resolveMobileApiBaseURL("https://staging.example.com/"), "https://staging.example.com");
  assert.equal(resolveMobileApiBaseURL("https://staging.example.com:8443"), "https://staging.example.com:8443");
});

test("refuses anything but a bare https origin", () => {
  for (const bad of [
    "http://chat.example.com",
    "chat.example.com",
    "https://chat.example.com/api",
    "https://chat.example.com/?x=1",
    "https://user:pw@chat.example.com",
  ]) {
    assert.throws(() => resolveMobileApiBaseURL(bad), undefined, bad);
  }
});

test("distribution defaults to the store build", () => {
  assert.equal(resolveMobileDistribution(undefined), "store");
  assert.equal(resolveMobileDistribution(" Direct "), "direct");
  assert.throws(() => resolveMobileDistribution("apk"));
});
