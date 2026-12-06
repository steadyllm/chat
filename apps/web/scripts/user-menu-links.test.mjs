import assert from "node:assert/strict";
import test from "node:test";

import { resolveUserMenuLink } from "../features/shell/model/user-menu-links.ts";
import { SETTINGS_SECTIONS, resolveSettingsSectionFromPath } from "../features/settings/model/settings-sections.ts";

const fallback = "https://ai.steadyllm.com/";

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

test("about is not an available user settings section", () => {
  assert.equal(SETTINGS_SECTIONS.some((section) => section.id === "about"), false);
  assert.equal(resolveSettingsSectionFromPath("/settings/about", "/settings"), null);
  assert.equal(resolveSettingsSectionFromPath("/settings/general", "/settings")?.id, "general");
});
