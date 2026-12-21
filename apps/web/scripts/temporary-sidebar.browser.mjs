// Build apps/web, then run with the Playwright toolchain from tool-trace-panels.browser.mjs:
// NODE_PATH="$tmp/node_modules" node --test temporary-sidebar.browser.mjs
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { join } from "node:path";
import { after, before, test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const out = join(import.meta.dirname, "../out");
const url = "https://chat.test/chat?temporary=true";
const widget = [
  "```deeix-widget",
  "<title>Water level</title><div class='stack'>16 L</div>",
  "```",
].join("\n");
let browser;
before(async () => {
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN });
});
after(() => browser?.close());

// Exercise the exported application and its actual panel, header portal and CSS.
// All assets and API responses are local fixtures.
async function openChat(t, width) {
  const page = await browser.newPage({ viewport: { width, height: 850 }, locale: "en-US" });
  page.setDefaultTimeout(15000);
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  t.after(async () => {
    await page.close();
    assert.deepEqual(errors, []);
  });
  const fixtures = {
    "/api/v1/auth/refresh": { accessToken: "fixture", sessionID: "test" },
    "/api/v1/me": {
      user: {
        id: 1, publicID: "test-user", displayName: "Test", timezone: "UTC",
        avatarURL: "", username: "test", email: "test@example.test", role: "user",
      },
    },
    "/api/v1/conversation-projects": [],
    "/api/v1/mcp/tools": { results: [] },
    "/api/v1/announcements": [],
    "/api/v1/user/settings": { settings: {} },
    "/api/v1/models": [{
      platformModelName: "test", kindsJSON: '["chat"]', protocolsJSON: '["openai"]', capabilitiesJSON: "{}",
    }],
  };
  await page.route("**/*", (route) => {
    const { origin, pathname } = new URL(route.request().url());
    if (origin !== "https://chat.test") return route.abort();
    if (pathname === "/api/v1/temporary-chat/messages/stream") {
      const userMessage = { publicID: "q", role: "user", content: "Water level" };
      const assistantMessage = { publicID: "a", role: "assistant", status: "success", content: widget };
      return route.fulfill({ json: { type: "completed", data: { userMessage, assistantMessage } } });
    }
    if (pathname.startsWith("/api/")) {
      return route.fulfill({ json: { data: fixtures[pathname] ?? { items: [], total: 0 } } });
    }
    return route.fulfill({ path: join(out, pathname === "/chat" ? "chat.html" : pathname) });
  });
  await page.goto(url);
  const button = (name) => page.getByRole("button", { name, exact: true });
  const mode = button("Normal chat");
  await mode.click({ trial: true });
  await button("Select model").filter({ hasText: "test" }).waitFor();
  await page.getByPlaceholder("Message, or use / for context, @ for resources").fill("Water level");
  await button("Send").click();
  const open = button("Open in side panel");
  await open.click();
  const close = button("Close side panel");
  await close.waitFor();
  return { page, button, mode, open, close };
}

for (const width of [1440, 768, 390]) {
  test(`temporary chat keeps panel close separate from mode switch at ${width}px`, async (t) => {
    const { page, button, mode, open, close } = await openChat(t, width);
    await close.click();
    await close.waitFor({ state: "hidden" });
    assert.equal(await page.getByRole("alertdialog").count(), 0);
    assert.equal(page.url(), url);
    await mode.click();
    const dialog = page.getByRole("alertdialog", { name: "Exit temporary chat" });
    await dialog.waitFor();
    await button("Cancel").click();
    await dialog.waitFor({ state: "hidden" });
    await open.click();
    await close.waitFor();
    assert.equal(page.url(), url);
  });
}

test("resizing the side panel keeps the mode switch in the conversation column", async (t) => {
  const { page, button, mode, close } = await openChat(t, 1440);
  const divider = button("Resize Artifact");
  // Wait for the opening transition before dragging the visible half of the handle.
  await divider.hover({ position: { x: 12, y: 30 } });
  const start = await divider.boundingBox();
  await page.mouse.down();
  await page.mouse.move(start.x - 180, start.y + 30, { steps: 8 });
  await page.mouse.up();
  await page.waitForFunction(
    (left) => document.querySelector('[aria-label="Resize Artifact"]').getBoundingClientRect().left < left - 100,
    start.x,
  );
  const action = await mode.boundingBox();
  assert.ok(action.x + action.width <= (await divider.boundingBox()).x);
  await mode.click();
  await page.getByRole("alertdialog", { name: "Exit temporary chat" }).waitFor();
  await button("Cancel").click();
  await close.click();
  await close.waitFor({ state: "hidden" });
  assert.equal(page.url(), url);
});
