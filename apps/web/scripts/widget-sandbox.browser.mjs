// From apps/web/scripts, use the same disposable toolchain as tool-trace-panels.browser.mjs:
// NODE_PATH="$tmp/node_modules" node --test widget-sandbox.browser.mjs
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
  const files = (await readdir(chunks, { recursive: true })).filter((file) => file.endsWith(".css"));
  css = (await Promise.all(files.map((file) => readFile(join(chunks, file), "utf8")))).join("\n");
  const bundle = await build({
    absWorkingDir: web,
    tsconfig: "tsconfig.json",
    bundle: true,
    write: false,
    jsx: "automatic",
    define: { "process.env": "{}", "process.env.NODE_ENV": '"production"' },
    stdin: {
      resolveDir: web,
      loader: "jsx",
      contents: `
        import {createRoot} from "react-dom/client";
        import {NextIntlClientProvider} from "next-intl";
        import {parseBlockSource, readMessageUIBlocks, UI_BLOCK_FORMAT_VERSION} from "@deeix/core";
        import chat from "./i18n/messages/en-US/chat.json";
        import {ThemeProvider} from "@/shared/components/theme-provider";
        import {SandboxFrame} from "@/shared/components/markdown/ui-blocks/sandbox-host";
        import {UIWidgetHost} from "@/shared/components/markdown/ui-blocks/widget-host";
        import {UIBlockActionsProvider} from "@/shared/components/markdown/ui-blocks/ui-block-actions";
        import {UIBlockStateProvider} from "@/shared/components/markdown/ui-blocks/ui-block-state";

        // Only the conversation's persistence and send boundaries are in memory.
        const saved = new Map(), sent = [], drafts = [];
        const binding = {read: id => saved.get(id), write: (id, value) => saved.set(id, value)};
        const actions = {ask: text => sent.push(text), prefill: text => drafts.push(text)};
        const root = createRoot(document.querySelector("main"));
        let mount = 0;
        function show(source, custom = false) {
          root.render(<NextIntlClientProvider locale="en-US" messages={{chat}} timeZone="UTC">
            <ThemeProvider>
              <UIBlockActionsProvider actions={actions}>
                <UIBlockStateProvider binding={binding}>
                  {custom ? <SandboxFrame key={++mount} id="custom" source={source} title="Custom"/> :
                    <UIWidgetHost key={++mount} raw={source} complete/>}
                </UIBlockStateProvider>
              </UIBlockActionsProvider>
            </ThemeProvider>
          </NextIntlClientProvider>);
        }
        Object.assign(window, {show, saved, sent, drafts, parseBlockSource, readMessageUIBlocks, UI_BLOCK_FORMAT_VERSION});
      `,
    },
  });
  script = bundle.outputFiles[0].text;
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN });
});
after(async () => browser?.close());

async function fixture(t) {
  const page = await browser.newPage({ viewport: { width: 390, height: 800 }, colorScheme: "light" });
  t.after(() => page.close());
  await page.route("**/*", (route) => route.request().url() === "https://widget.test/"
    ? route.fulfill({ contentType: "text/html", body: "<!doctype html><main></main>" })
    : route.abort());
  await page.goto("https://widget.test/");
  await page.addStyleTag({ content: css });
  await page.addScriptTag({ content: script });
  const frame = page.frameLocator("iframe");
  async function show(source, custom = false) {
    const old = await page.locator("iframe").elementHandles();
    await page.evaluate(([html, isCustom]) => window.show(html, isCustom), [source, custom]);
    if (old.length) await old[0].waitForElementState("hidden");
    await frame.locator("html[data-ready]").waitFor({ state: "attached" });
  }
  return { page, frame, show };
}

const ready = '<script>deeix.onTheme(() => document.documentElement.dataset.ready = document.documentElement.style.colorScheme)</script>';
const diagram = `<title>Daily output</title>
<div class="stack" style="max-height:120px;overflow:auto">
  <h4>Daily output</h4>
  <div class="grid"><button class="card" aria-pressed="false"><span class="label">Capacity</span>
    <span class="value">42</span></button><div class="card"><span class="badge positive">Growing</span></div></div>
  <svg viewBox="0 0 300 48"><rect width="126" height="42" fill="var(--positive)"/></svg>
  <div class="controls"><button class="chip" aria-pressed="false">Increase</button></div>
  <table><tr><th>Plan</th><th class="num">Units</th></tr><tr><td>Current</td><td class="num">42</td></tr></table>
  <div id="list" style="max-height:36px;overflow:auto"><div style="width:700px;height:120px">Details</div></div>
</div>
<script>
  function render(level) {
    for (const button of document.querySelectorAll("button")) button.setAttribute("aria-pressed", String(level === 75));
    document.querySelector("td.num").textContent = document.querySelector(".value").textContent = level;
    document.querySelector("rect").setAttribute("width", level * 3);
  }
  deeix.onState(({level = 42}) => render(level));
  document.querySelectorAll("button").forEach(button => button.onclick = () => {
    const level = deeix.getState().level === 75 ? 42 : 75;
    render(level);
    deeix.setState({level});
    deeix.suggest("Explain " + level + " units");
  });
</script>${ready}`;

test("widget styles reflow on small screens and follow the theme without replacing the frame", async (t) => {
  const { page, frame, show } = await fixture(t);
  await show(diagram);
  const style = (selector, key) => frame.locator(selector).evaluate((el, name) => getComputedStyle(el)[name], key);
  assert.equal(await style(".stack", "maxHeight"), "none");
  assert.equal(await style("td.num", "textAlign"), "right");
  assert.equal(await style("th.num", "textAlign"), "right");
  assert.equal(await style(".grid", "display"), "grid");
  assert.equal(await style(".chip", "borderRadius"), "999px");
  assert.equal(await frame.locator("#list").evaluate((el) => {
    el.scrollTo(60, 40);
    return el.scrollLeft > 0 && el.scrollTop > 0;
  }), true);
  const columns = async () => (await style(".grid", "gridTemplateColumns")).split(" ").length;
  assert.equal(await columns(), 2);
  await page.setViewportSize({ width: 260, height: 800 });
  assert.equal(await columns(), 1);
  assert.equal(await frame.locator("body").evaluate((el) => el.scrollWidth <= el.clientWidth), true);
  const light = await style(".positive", "color");
  await frame.locator("h4").evaluate((el) => { el.dataset.mounted = "once"; });
  await page.emulateMedia({ colorScheme: "dark" });
  await frame.locator('html[data-ready="dark"]').waitFor({ state: "attached" });
  assert.notEqual(await style(".positive", "color"), light);
  assert.equal(await frame.locator("h4").getAttribute("data-mounted"), "once");
});

test("saved state follows the history key and a suggestion needs an explicit send", async (t) => {
  const { page, frame, show } = await fixture(t);
  await show(diagram);
  const key = await page.locator("iframe").getAttribute("data-ui-block-id");
  const history = await page.evaluate((source) => window.readMessageUIBlocks(`~~~deeix-widget\n${source}\n~~~`).blocks, diagram);
  assert.deepEqual(history, [{ key, title: "Daily output" }]);
  await frame.getByRole("button", { name: "Increase" }).click();
  const field = page.getByRole("textbox");
  await field.waitFor();
  assert.equal(await field.inputValue(), "Explain 75 units");
  assert.deepEqual(await page.evaluate((id) => window.saved.get(id), key), { level: 75 });
  await show(diagram);
  await frame.getByRole("cell", { name: "75" }).waitFor();
  await frame.getByRole("button", { name: /Capacity/ }).click();
  await field.waitFor();
  assert.equal(await field.inputValue(), "Explain 42 units");
  await field.fill("Explain my result");
  assert.deepEqual(await page.evaluate(() => window.sent), []);
  await page.getByRole("button", { name: "Send follow-up" }).click();
  assert.deepEqual(await page.evaluate(() => window.sent), ["Explain my result"]);
});

test("preserves horizontal scrolling, deliberate height limits, author styles and custom components", async (t) => {
  const { frame, show } = await fixture(t);
  const content = '<svg width="200" height="100"></svg><div class="controls" style="width:700px">Wide</div>';
  for (const [attrs, custom, height] of [
    ["", false, "none"], ['role="region"', false, "40px"], ['tabindex="0"', false, "40px"],
    ['aria-label="Results"', false, "40px"], ["", true, "40px"],
  ]) {
    await show(`<style>.controls{color:rgb(8, 24, 56)}</style><div ${attrs} style="overflow:auto;max-height:40px">${content}</div>${ready}`, custom);
    assert.equal(await frame.locator("body > div").evaluate((el) => {
      el.scrollLeft = 30;
      return el.scrollLeft ? getComputedStyle(el).maxHeight : "lost horizontal scrolling";
    }), height);
    assert.equal(await frame.locator(".controls").evaluate((el) => getComputedStyle(el).color), "rgb(8, 24, 56)");
    assert.equal(await frame.locator("[data-deeix-widget-base]").count(), custom ? 0 : 1);
  }
});

test("sandbox permissions stay restricted and the legacy ask action only fills a draft", async (t) => {
  const { page, frame, show } = await fixture(t);
  await show(`<button class="ask" onclick="deeix.ask('Review')">Ask</button>${ready}`);
  const iframe = page.locator("iframe");
  assert.equal(await iframe.getAttribute("sandbox"), "allow-scripts");
  assert.equal(await iframe.getAttribute("referrerpolicy"), "no-referrer");
  const permissions = (await iframe.getAttribute("allow")).split("; ");
  for (const name of ["camera", "microphone", "geolocation", "clipboard-read", "clipboard-write"]) {
    assert.ok(permissions.includes(`${name} 'none'`));
  }
  const policy = (await frame.locator('meta[http-equiv="Content-Security-Policy"]').getAttribute("content")).split("; ");
  for (const name of ["default-src", "connect-src", "frame-src", "form-action", "worker-src", "object-src", "base-uri"]) {
    assert.ok(policy.includes(`${name} 'none'`));
  }
  await frame.getByRole("button", { name: "Ask" }).click();
  await page.waitForFunction(() => window.drafts.length > 0);
  assert.deepEqual(await page.evaluate(() => [window.drafts, window.sent]), [["Review"], []]);
});

test("the frame cap, state budget and suggestion limit still apply to tall illustrations", async (t) => {
  const { page, frame, show } = await fixture(t);
  await show(`<div style="max-height:90px;overflow:auto"><svg height="1300"></svg>
    <div class="controls"><button onclick="deeix.setState({notes:'x'.repeat(4096)});deeix.suggest('x'.repeat(160))">Update</button></div>
    </div>${ready}`);
  await page.waitForFunction(() => document.querySelector("iframe")?.style.height === "900px");
  await frame.getByRole("button", { name: "Update" }).click();
  assert.equal(await page.getByRole("textbox").inputValue(), "x".repeat(120));
  assert.equal(await page.evaluate(() => window.saved.size), 0);
});

test("v2 and legacy data tables parse to identical properties", async (t) => {
  const { page } = await fixture(t);
  const props = { title: "Plan", columns: [{ label: "Units", key: "n" }], rows: [{ n: 42 }] };
  const result = await page.evaluate((values) => {
    const parse = (data) => window.parseBlockSource(JSON.stringify({ component: "data-table", id: "plan", ...data }), false).block.root.props;
    return [window.UI_BLOCK_FORMAT_VERSION, parse(values), parse({ props: values })];
  }, props);
  assert.deepEqual(result, [2, props, props]);
});
