// Fast local build: the .app only, with LTO relaxed for link time. The shipped
// profile is `pnpm build` / `pnpm build:signed` (see Cargo.toml).
//
// Without TAURI_SIGNING_PRIVATE_KEY the updater archive cannot be signed and
// tauri-cli fails after bundling, so it is skipped here; a local .app does not
// need it. On macOS the whole bundle is ad-hoc signed unless an identity is set.
import { spawnSync } from "node:child_process";

const args = ["tauri", "build", "--bundles", "app"];
if (!process.env.TAURI_SIGNING_PRIVATE_KEY) {
  args.push("--config", JSON.stringify({ bundle: { createUpdaterArtifacts: false } }));
}
const env = {
  ...process.env,
  CARGO_PROFILE_RELEASE_LTO: "thin",
  CARGO_PROFILE_RELEASE_CODEGEN_UNITS: "16",
  CARGO_PROFILE_RELEASE_OPT_LEVEL: "2",
};
if (process.platform === "darwin" && !env.APPLE_SIGNING_IDENTITY) {
  env.APPLE_SIGNING_IDENTITY = "-";
}

const result = spawnSync("pnpm", args, { stdio: "inherit", env });
process.exit(result.status ?? 1);
