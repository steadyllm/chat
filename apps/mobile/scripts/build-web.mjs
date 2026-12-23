// Build apps/web for the mobile shell and copy the static export into ./www.
//
// The mobile app has no server setup screen: the API origin is fixed at build
// time through NEXT_PUBLIC_API_BASE_URL. Override it with MOBILE_API_BASE_URL
// (for example a staging server). The desktop build keeps using its own,
// unpinned export, so the two never share an `out/` directory by accident.
//
// MOBILE_DISTRIBUTION (or --distribution=) picks how plans are sold: "store"
// (default; App Store and Google Play, in-app purchase) or "direct" (the APK we
// host ourselves, which keeps the user center links).

import { spawnSync } from "node:child_process";
import { cpSync, existsSync, rmSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import { resolveMobileApiBaseURL, resolveMobileDistribution } from "./mobile-config.mjs";

const mobileRoot = join(dirname(fileURLToPath(import.meta.url)), "..");
const webRoot = join(mobileRoot, "..", "web");
const webOut = join(webRoot, "out");
const www = join(mobileRoot, "www");

const apiBaseURL = resolveMobileApiBaseURL(process.env.MOBILE_API_BASE_URL);
const distributionArg = process.argv.find((arg) => arg.startsWith("--distribution="))?.slice("--distribution=".length);
const distribution = resolveMobileDistribution(distributionArg ?? process.env.MOBILE_DISTRIBUTION);
console.log(`Building apps/web for mobile (${distribution}) against ${apiBaseURL}`);

const result = spawnSync("pnpm", ["--filter", "@deeix/web", "build"], {
  cwd: mobileRoot,
  stdio: "inherit",
  env: { ...process.env, NEXT_PUBLIC_API_BASE_URL: apiBaseURL, NEXT_PUBLIC_MOBILE_DISTRIBUTION: distribution },
  shell: process.platform === "win32",
});
if (result.status !== 0) {
  process.exit(result.status ?? 1);
}
if (!existsSync(join(webOut, "index.html"))) {
  console.error(`apps/web build did not produce ${join(webOut, "index.html")}`);
  process.exit(1);
}

rmSync(www, { recursive: true, force: true });
cpSync(webOut, www, { recursive: true });
// apps/web/out now holds a pinned build; remove it so a desktop build cannot pick it up.
rmSync(webOut, { recursive: true, force: true });
console.log(`Copied the web build to ${www}`);
