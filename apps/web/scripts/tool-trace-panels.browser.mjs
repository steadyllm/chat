// After building apps/web, run from here with a disposable test toolchain:
// tmp=$(mktemp -d) && npm install --prefix "$tmp" esbuild@0.28.2 playwright@1.63.0
// "$tmp/node_modules/.bin/playwright" install chromium
// NODE_PATH="$tmp/node_modules" node --test tool-trace-panels.browser.mjs
import assert from "node:assert/strict";
import { readFile, readdir } from "node:fs/promises";
import { createRequire } from "node:module";
import { join } from "node:path";
import { after, before, test } from "node:test";

const require = createRequire(import.meta.url);
const { build } = require("esbuild");
const { chromium } = require("playwright");
const web = join(import.meta.dirname, "..");
let browser, script, css;

before(async () => {
  const chunks = join(web, "out/_next/static/chunks");
  const files = (await readdir(chunks, { recursive: true })).filter((f) => f.endsWith(".css"));
  css = (await Promise.all(files.map((file) => readFile(join(chunks, file), "utf8")))).join("\n");
  assert.match(css, /@keyframes accordion-up/);

  // Keep the real trace, disclosure, detail store and Radix components. Control the
  // request boundary and leave the unrelated editor and rich markdown out of the bundle.
  const stubs = {
    "@/shared/auth/resolve-access-token": "export const resolveAccessToken = async () => 'local';",
    "@/shared/api/conversation": "export const getMessageProcessTrace = () => window.loadTrace();",
    "@/shared/components/markdown/streamdown-render": "export const StreamdownRender = ({content}) => content;",
    "@/features/chat/components/message/message-tool-result-dialog": "export const MessageToolResultDialog = () => null;",
  };
  const bundle = await build({
    absWorkingDir: web,
    tsconfig: "tsconfig.json",
    bundle: true,
    write: false,
    jsx: "automatic",
    define: { "process.env": "{}", "process.env.NODE_ENV": '"production"' },
    plugins: [{
      name: "trace-fixture",
      setup(build) {
        build.onResolve({ filter: /^@\// }, ({ path }) =>
          Object.hasOwn(stubs, path) ? { path, namespace: "fixture" } : undefined);
        build.onLoad({ filter: /.*/, namespace: "fixture" }, ({ path }) => ({ contents: stubs[path] }));
      },
    }],
    stdin: {
      resolveDir: web,
      loader: "jsx",
      contents: `
        import { createRoot } from "react-dom/client";
        import { useEffect } from "react";
        import { NextIntlClientProvider } from "next-intl";
        import chat from "@/i18n/messages/en-US/chat.json";
        import { MessageAgentTrace, MessageProcessTrace } from "@/features/chat/components/message/message-process-trace";
        import { useChatMessageTraceDetail } from "@/features/chat/hooks/use-chat-message-trace-detail";

        const event = { eventID: "call", stage: "tool", seq: 1, status: "completed", title: "Search" };
        const summary = { enabled: true, events: [event], detailOmitted: true };
        window.requests = 0;
        window.loadTrace = () => new Promise((resolve, reject) => {
          window.requests++;
          window.fail = () => reject(new Error("offline"));
          window.finish = () => resolve({ enabled: true, events: [{...event, contentMarkdown: "Search result"}] });
        });
        function App() {
          const { trace, detailPending, detailFailed, loadDetail } = useChatMessageTraceDetail("message", summary);
          useEffect(() => { window.ready = true; }, []);
          return <>
            <section id="run">
              <MessageAgentTrace events={trace.events} messageStreaming={false} autoCollapseReady
                detailPending={detailPending} detailFailed={detailFailed} onLoadDetail={loadDetail}/>
            </section>
            <section id="process">
              <MessageProcessTrace trace={{ enabled: true, process: { contentMarkdown: "Process detail" } }}/>
            </section>
          </>;
        }
        createRoot(document.querySelector("main")).render(
          <NextIntlClientProvider locale="en-US" timeZone="UTC" messages={{chat}}><App/></NextIntlClientProvider>
        );
      `,
    },
  });
  script = bundle.outputFiles[0].text;
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN });
});
after(() => browser?.close());

async function render(t, options = {}) {
  const page = await browser.newPage(options);
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  t.after(async () => {
    await page.close();
    assert.deepEqual(errors, []);
  });
  page.setDefaultTimeout(10_000);
  await page.setContent("<main></main>");
  await page.addStyleTag({ content: css });
  await page.addScriptTag({ content: script });
  await page.waitForFunction(() => window.ready);
  const run = page.locator("#run");
  const trigger = run.getByRole("button", { name: /Run complete/ });
  const panel = run.locator('[data-slot="accordion-content"]').first();
  const step = run.getByRole("button", { name: /Tool call/ });
  return { page, run, trigger, panel, step };
}

test("sweeping over a summary does no work, dwelling preloads once even if opened during the request", async (t) => {
  const { page, run, trigger, panel, step } = await render(t);
  const item = run.locator('[data-slot="accordion-item"]').first();
  assert.equal(await panel.locator("div > *").count(), 0);
  await page.clock.install({ time: new Date("2026-01-01T00:00:00Z") });
  await page.clock.pauseAt(new Date("2026-01-01T00:01:00Z"));
  await item.dispatchEvent("pointerenter");
  await page.clock.runFor(79);
  await item.dispatchEvent("pointerleave");
  await page.clock.runFor(100);
  assert.equal(await page.evaluate(() => window.requests), 0);
  await item.dispatchEvent("pointerenter");
  await page.clock.runFor(80);
  assert.equal(await page.evaluate(() => window.requests), 1);
  assert.equal(await trigger.getAttribute("aria-expanded"), "false");
  await page.clock.resume();
  await trigger.click();
  await panel.getByRole("status").waitFor();
  await page.evaluate(() => window.finish());
  await step.waitFor();
  assert.equal(await page.evaluate(() => window.requests), 1);
});

test("focus preloads, failure waits for explicit retry, keyboard opens the recovered step", async (t) => {
  const { page, trigger, step } = await render(t);
  await trigger.focus();
  await page.waitForFunction(() => window.requests === 1);
  await page.evaluate(() => window.fail());
  await trigger.press("Enter");
  const retry = page.getByRole("button", { name: "Retry" });
  await retry.waitFor();
  assert.equal(await page.evaluate(() => window.requests), 1);
  await retry.click();
  await page.waitForFunction(() => window.requests === 2);
  await page.evaluate(() => window.finish());
  await step.press("Space");
  await page.getByText("Search result", { exact: true }).waitFor();
});

test("touch and nested disclosure preserve the same result and expansion across closes", async (t) => {
  const { page, trigger, panel, step } = await render(t, { hasTouch: true });
  await trigger.dispatchEvent("pointerdown", { pointerType: "touch" });
  await page.waitForFunction(() => window.requests === 1);
  await page.evaluate(() => window.finish());
  await trigger.tap();
  await step.tap();
  const result = page.getByText("Search result", { exact: true });
  await result.waitFor();
  const original = await result.elementHandle();
  const inner = panel.getByRole("region");
  for (const target of [panel, inner]) {
    assert.equal(await target.evaluate((el) => getComputedStyle(el).animationDuration), "0.35s");
  }
  await trigger.tap();
  await page.waitForFunction((el) => el.hidden && el.inert, await panel.elementHandle());
  await trigger.tap();
  await result.waitFor();
  assert.equal(await result.evaluate((el, old) => el === old, original), true);
  assert.equal(await page.evaluate(() => window.requests), 1);
});

test("cancelled close hides only the closed panel and a rapid reopen stays visible", async (t) => {
  const { page, trigger, panel } = await render(t);
  await trigger.click();
  await page.waitForFunction(() => window.requests === 1);
  await page.evaluate(() => window.finish());
  await panel.evaluate((el) => Promise.allSettled(el.getAnimations().map((a) => a.finished)));
  // Hold a real CSS animation mid-close until the test reopens or interrupts it.
  await page.addStyleTag({ content: `
    #run [data-slot="accordion-content"][data-state="closed"] {
      animation-play-state: paused !important;
      animation-delay: -100ms !important;
    }` });
  await trigger.click();
  assert.equal(await panel.evaluate((el) => el.inert && !el.hidden && el.getAnimations().length > 0), true);
  await panel.evaluate((el) => {
    el.firstElementChild.dispatchEvent(new AnimationEvent("animationcancel", { bubbles: true, animationName: "accordion-up" }));
    el.dispatchEvent(new AnimationEvent("animationcancel", { animationName: "accordion-down" }));
  });
  assert.equal(await panel.isVisible(), true);
  await trigger.click();
  await panel.evaluate((el) => Promise.allSettled(el.getAnimations().map((a) => a.finished)));
  assert.equal(await panel.evaluate((el) => !el.hidden && !el.inert), true);
  await trigger.click();
  await panel.evaluate(async (el) => {
    const closing = el.getAnimations().find((animation) => animation.animationName === "accordion-up");
    await closing.ready;
    closing.cancel();
  });
  await page.waitForFunction((el) => el.hidden, await panel.elementHandle());
});

test("reduced motion and disabled animations both finish closing, including the regular process panel", async (t) => {
  const { page, trigger, panel } = await render(t, { reducedMotion: "reduce" });
  await trigger.click();
  await trigger.click();
  await page.waitForFunction((el) => el.hidden, await panel.elementHandle());
  await page.emulateMedia({ reducedMotion: "no-preference" });
  await page.addStyleTag({ content: `
    #run [data-slot="accordion-content"] { animation: none !important; transition: opacity 2s; }
    #run [data-slot="accordion-content"][inert] { opacity: 0.5; }
  ` });
  await trigger.click();
  await panel.waitFor({ state: "visible" });
  await trigger.click();
  await page.waitForFunction((el) => el.hidden && el.inert, await panel.elementHandle());
  const process = page.locator("#process");
  await process.getByRole("button").click();
  await process.getByText("Process detail", { exact: true }).waitFor();
  const content = process.locator('[data-slot="accordion-content"]');
  assert.equal(await content.evaluate((el) => getComputedStyle(el).animationDuration), "0.35s");
  await process.getByRole("button").click();
  await content.waitFor({ state: "hidden" });
  await process.getByText("Process detail", { exact: true }).waitFor({ state: "detached" });
});

test("long results animate within the viewport and return to natural height", async (t) => {
  const { page, trigger, panel, step } = await render(t, { viewport: { width: 400, height: 480 } });
  await trigger.click();
  await page.waitForFunction(() => window.requests === 1);
  await page.evaluate(() => window.finish());
  await step.click();
  const result = page.getByText("Search result", { exact: true });
  await result.waitFor();
  await result.evaluate((el) => { el.style.height = "1600px"; });
  await panel.evaluate((el) => Promise.allSettled(el.getAnimations({ subtree: true }).map((a) => a.finished)));
  await trigger.click();
  await page.waitForFunction((el) => el.hidden, await panel.elementHandle());
  await panel.evaluate((el) => { el.style.animationPlayState = "paused"; });
  await trigger.click();
  const heights = await panel.evaluate(async (el) => {
    const opening = el.getAnimations().find((animation) => animation.animationName === "accordion-down");
    await opening.ready;
    opening.currentTime = opening.effect.getTiming().duration / 2;
    const midpoint = el.getBoundingClientRect().height;
    opening.finish();
    await Promise.allSettled(el.getAnimations({ subtree: true }).map((a) => a.finished));
    return { midpoint, full: el.getBoundingClientRect().height };
  });
  assert.ok(heights.midpoint > 0 && heights.midpoint <= 480);
  assert.ok(heights.full >= 1600, JSON.stringify(heights));
});

test("closing interrupted before the first frame cannot leave an inert gap", async (t) => {
  const { page, panel, trigger } = await render(t);
  await trigger.click();
  await panel.evaluate((el) => Promise.allSettled(el.getAnimations().map((a) => a.finished)));
  await panel.evaluate((el) => {
    const observer = new MutationObserver(() => {
      if (el.dataset.state !== "closed") return;
      observer.disconnect();
      const closing = el.getAnimations().find((animation) => animation.animationName === "accordion-up");
      if (closing) {
        el.dataset.interrupted = "true";
        closing.cancel();
      }
    });
    observer.observe(el, { attributes: true, attributeFilter: ["data-state"] });
  });
  await trigger.click();
  await page.waitForFunction((el) => el.hidden && el.inert, await panel.elementHandle());
  assert.equal(await panel.getAttribute("data-interrupted"), "true");
});
