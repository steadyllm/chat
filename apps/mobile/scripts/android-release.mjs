// Prepare a self-hosted APK release for the in-app updater.
//
//   node scripts/android-release.mjs <signed.apk> [--notes "本次更新内容"]
//
// Reads versionCode/versionName from android/app/build.gradle, copies the APK to
// dist/android/SteadyLLM-<versionName>-<versionCode>.apk and writes
// dist/android/latest.json next to it. Upload the APK first and latest.json last
// to <server>/android/ (see docs/steady-mobile.zh-CN.md).

import { createHash } from "node:crypto";
import { copyFileSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { basename, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import { buildAndroidReleaseManifest, readAndroidVersion } from "./mobile-config.mjs";

const mobileRoot = join(dirname(fileURLToPath(import.meta.url)), "..");
const repoRoot = join(mobileRoot, "..", "..");

const args = process.argv.slice(2);
const apk = args.find((arg) => !arg.startsWith("--") && args[args.indexOf(arg) - 1] !== "--notes");
const notesIndex = args.indexOf("--notes");
const notes = notesIndex >= 0 ? (args[notesIndex + 1] ?? "") : "";
if (!apk) {
  console.error('usage: node scripts/android-release.mjs <signed.apk> [--notes "…"]');
  process.exit(1);
}

const { versionCode, versionName } = readAndroidVersion(readFileSync(join(mobileRoot, "android", "app", "build.gradle"), "utf8"));
const baseURL = (process.env.MOBILE_API_BASE_URL ?? "").trim() || "https://chat.steadyllm.com";
const fileName = `SteadyLLM-${versionName}-${versionCode}.apk`;
const bytes = readFileSync(apk);
const manifest = buildAndroidReleaseManifest({
  versionCode,
  versionName,
  notes,
  url: new URL(`/android/${fileName}`, baseURL).href,
  sha256: createHash("sha256").update(bytes).digest("hex"),
});

const out = join(repoRoot, "dist", "android");
mkdirSync(out, { recursive: true });
copyFileSync(apk, join(out, fileName));
writeFileSync(join(out, "latest.json"), `${JSON.stringify(manifest, null, 2)}\n`);
console.log(`${basename(apk)} -> dist/android/${fileName}\n${JSON.stringify(manifest, null, 2)}`);
