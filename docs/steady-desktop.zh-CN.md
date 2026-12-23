# SteadyLLM Chat 桌面客户端：构建与发布

桌面客户端在 `apps/desktop`，是 Tauri 2 外壳，加载 `apps/web` 的静态构建。与上游 DEEIX Chat 的区别：

- 产品名 **SteadyLLM Chat**，bundle id `com.steadyllm.chat.desktop`（开发版 `com.steadyllm.chat.desktop.dev`），可执行文件 `steadyllm-chat`（`tauri.conf.json` 的 `mainBinaryName`；cargo 包名仍是 `deeix-chat-desktop`）。
- 只连 `https://chat.steadyllm.com`：`src-tauri/src/policy.rs` 内置基线策略（`DefaultServerUrl` + `LockServerUrl=1` + `DisableLocalMode=1`），macOS、Linux 和 Windows 都生效。Windows 注册表 `HKLM/HKCU\SOFTWARE\Policies\SteadyLLM\Chat` 的同名值可以逐项覆盖它。
- 不带 Go sidecar，也没有本地模式。构建桌面端不需要 Go。
- 自动更新地址 `https://chat.steadyllm.com/desktop/latest.json`，用 SteadyLLM 自己的密钥签名。
- OAuth client id 仍是 `com.deeix.chat.desktop`。它是后端 `provider_bridge.go` 里的协议常量，改了就要同时改后端并部署，所以暂不改。
- GitHub Actions 已停用（工作流在 `.github/workflows-disabled/`），所有构建都在 Mac 上本地完成。

## 1. Mac 上的前置工具

| 工具 | 用途 | 检查命令 |
| --- | --- | --- |
| Xcode 或 Command Line Tools | 编译器、`codesign`、`hdiutil` | `xcode-select -p` |
| Rust（rustup，stable） | 编译 `src-tauri` | `rustc --version` |
| Node.js 22 + pnpm 10 | 构建 `apps/web` 和运行 Tauri CLI | `node --version`、`pnpm --version` |

Rust 没装时：

```bash
curl https://sh.rustup.rs -sSf | sh -s -- -y
```

```bash
source ~/.cargo/env
```

要给 Intel Mac 出包，再加 `rustup target add x86_64-apple-darwin`，构建时带 `--target x86_64-apple-darwin`。

## 2. 本地构建

在仓库根目录先装依赖：

```bash
pnpm install --frozen-lockfile
```

只要 `.app`（快，用于本地试用，不出 dmg；没设置 `TAURI_SIGNING_PRIVATE_KEY` 时也不出更新包，macOS 上自动 ad-hoc 签名）：

```bash
pnpm --filter @deeix/desktop build:app
```

完整构建（`.app`、`.dmg`、更新包 `.app.tar.gz` 及其 `.sig`）。更新包必须签名，所以要带上更新器私钥；`APPLE_SIGNING_IDENTITY=-` 让 Tauri 对整个 `.app` 做 ad-hoc 签名（不带它时只有链接器签名，`codesign --verify --deep --strict` 不通过，用户下载后可能被提示“已损坏”）：

```bash
APPLE_SIGNING_IDENTITY=- TAURI_SIGNING_PRIVATE_KEY="$(cat ~/.tauri/steadyllm-chat-updater.key)" TAURI_SIGNING_PRIVATE_KEY_PASSWORD="$(cat ~/.tauri/steadyllm-chat-updater.password)" pnpm --filter @deeix/desktop build
```

产物在 `apps/desktop/src-tauri/target/release/bundle/`：

| 文件 | 说明 |
| --- | --- |
| `macos/SteadyLLM Chat.app` | 应用本体 |
| `dmg/SteadyLLM Chat_<版本>_aarch64.dmg` | 给用户下载的安装镜像 |
| `macos/SteadyLLM Chat.app.tar.gz` | 自动更新包 |
| `macos/SteadyLLM Chat.app.tar.gz.sig` | 更新包签名，内容要写进 `latest.json` |

测试和检查：

```bash
cargo test --manifest-path apps/desktop/src-tauri/Cargo.toml
```

```bash
pnpm --filter @deeix/desktop test
```

```bash
pnpm --filter @deeix/desktop check
```

## 3. 代码签名（没有 Apple Developer ID）

目前没有 Apple Developer ID，构建时用 `APPLE_SIGNING_IDENTITY=-` 做 ad-hoc 签名，没有公证。可以用 `bash apps/desktop/scripts/verify-macos-bundle.sh --arch arm64 <dmg> <app.tar.gz>` 检查产物。用户第一次打开时 macOS 会拦截，需要：

1. 双击打开 `SteadyLLM Chat`，在提示框里点“完成”（不要点“移到废纸篓”）。
2. 打开“系统设置 → 隐私与安全性”，在“安全性”一栏找到“已阻止使用 SteadyLLM Chat”，点“仍要打开”，输入密码确认。
3. 之后正常打开即可。

自动更新替换的 `.app` 同样是 ad-hoc 签名，更新后一般不需要再放行。以后有了 Developer ID，按 `apps/desktop/README.md` 的“Signing”一节配置 `APPLE_CERTIFICATE` 等变量，用 `pnpm --filter @deeix/desktop build:signed` 出签名并公证的包。

## 4. 更新器密钥

| 文件 | 内容 |
| --- | --- |
| `~/.tauri/steadyllm-chat-updater.key` | 私钥（已用密码加密），权限 600 |
| `~/.tauri/steadyllm-chat-updater.key.pub` | 公钥，已写进 `tauri.conf.json` 的 `plugins.updater.pubkey` |
| `~/.tauri/steadyllm-chat-updater.password` | 私钥密码，权限 600 |

- 私钥和密码**绝不能进仓库**，也不要贴到聊天或工单里。
- **必须备份**：把这三个文件存到密码管理器或加密的离线介质里，至少两份。私钥丢了，已安装的客户端就再也收不到更新，只能让用户手动下载重装。
- 换密钥时要同时更新 `tauri.conf.json` 里的公钥，而且只有装了新公钥版本的客户端才能验证新签名。

## 5. 发布新版本

1. **改版本号**：改根目录的 `VERSION` 文件，再运行 `make version`（或只同步清单：`node scripts/sync-version.mjs`），它会同步根目录和 `apps/web` 的 `package.json`、`apps/desktop/package.json`、`tauri.conf.json` 和 `Cargo.toml`。提交并推送。
2. **完整构建**：按第 2 节带签名环境变量执行 `pnpm --filter @deeix/desktop build`。
3. **整理文件名**（文件名里不要有空格，便于下载）：

   ```bash
   V=0.4.6
   ```

   ```bash
   B=apps/desktop/src-tauri/target/release/bundle
   ```

   ```bash
   mkdir -p dist/desktop && cp "$B/dmg/SteadyLLM Chat_${V}_aarch64.dmg" "dist/desktop/SteadyLLM-Chat-${V}-macos-arm64.dmg" && cp "$B/macos/SteadyLLM Chat.app.tar.gz" "dist/desktop/SteadyLLM-Chat-${V}-macos-arm64-updater.tar.gz" && cp "$B/macos/SteadyLLM Chat.app.tar.gz.sig" "dist/desktop/SteadyLLM-Chat-${V}-macos-arm64-updater.tar.gz.sig"
   ```

4. **生成 `latest.json`**：`signature` 填 `.sig` 文件的完整内容（一整行 base64），`url` 指向服务器上的更新包：

   ```json
   {
     "version": "0.4.6",
     "notes": "本次更新内容",
     "pub_date": "2026-12-23T00:00:00Z",
     "platforms": {
       "darwin-aarch64": {
         "signature": "<SteadyLLM-Chat-0.4.6-macos-arm64-updater.tar.gz.sig 的内容>",
         "url": "https://chat.steadyllm.com/desktop/SteadyLLM-Chat-0.4.6-macos-arm64-updater.tar.gz"
       },
       "darwin-aarch64-app": {
         "signature": "<同上>",
         "url": "https://chat.steadyllm.com/desktop/SteadyLLM-Chat-0.4.6-macos-arm64-updater.tar.gz"
       }
     }
   }
   ```

   可以用 `node -e` 生成，避免手抄签名出错：

   ```bash
   node -e 'const fs=require("fs");const [v,n]=process.argv.slice(1);const base="https://chat.steadyllm.com/desktop/";const f=`SteadyLLM-Chat-${v}-macos-arm64-updater.tar.gz`;const e={signature:fs.readFileSync(`dist/desktop/${f}.sig`,"utf8").trim(),url:base+f};fs.writeFileSync("dist/desktop/latest.json",JSON.stringify({version:v,notes:n,pub_date:new Date().toISOString(),platforms:{"darwin-aarch64":e,"darwin-aarch64-app":e}},null,2)+"\n")' "$V" "本次更新内容"
   ```

5. **上传到服务器**：把 dmg、更新包、`.sig` 传到 `/www/sites/chat.steadyllm.com/index/desktop/`，**最后**再传 `latest.json`（先传它的话，客户端可能在更新包到位前就去下载）。可以同时放一个 `index.html` 作为下载页（便携版和手动更新提示会打开 `https://chat.steadyllm.com/desktop/`）。
6. **nginx**：第一次发布前把 `deploy/chat-desktop/nginx.conf` 放进 Chat 站点的 proxy include 目录并重载 nginx。`latest.json` 返回 `Cache-Control: no-cache`。
7. **验证**：`curl -sI https://chat.steadyllm.com/desktop/latest.json` 看到 200 和 `no-cache`；用旧版本客户端打开，确认出现更新提示并能完成安装。

## 6. Windows 和 Linux

目前没有 Windows 和 Linux 的构建环境（上游的 CI 已停用），只发布 macOS 版。代码和打包脚本（NSIS、MSI、便携版、deb、AppImage）都已改成 SteadyLLM 品牌，MSI 用新的 upgradeCode `d68b9d52-bebe-483e-ab25-2d4df5d65c40`。以后要出这两个平台的包，需要在对应系统上配好 Rust、Node 和 Tauri 的系统依赖后执行 `pnpm --filter @deeix/desktop build`，并在 `latest.json` 里补上 `windows-x86_64`、`linux-x86_64` 等条目。
