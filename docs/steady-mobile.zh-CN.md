# SteadyLLM Chat 手机 App（iOS / Android）

`apps/mobile` 是 Capacitor 9 外壳，打包的是 `apps/web` 的静态导出，和桌面端共用同一套网页代码。手机 App 固定连接一个服务器，默认是 `https://chat.steadyllm.com`，在构建时写死，没有服务器设置页。

## 环境要求

- Node.js 24 或更高版本（Capacitor CLI 9 的要求，仓库其他部分仍支持 Node 22）
- pnpm 10（`corepack enable`）
- iOS：Xcode 26 或更高版本。真机调试和上架需要 Apple 开发者账号
- Android：Android Studio（自带 JDK 21 和 Android SDK）

## 日常开发

```bash
pnpm install
cd apps/mobile
pnpm sync            # 构建手机版网页（固定服务器）并同步到 iOS 和安卓工程
pnpm open:ios        # 用 Xcode 打开，选模拟器或真机运行
pnpm open:android    # 用 Android Studio 打开
```

连接测试服务器：`MOBILE_API_BASE_URL=https://staging.example.com pnpm sync`。地址必须是 https 根地址，不能带路径。

`pnpm sync` 会把网页构建复制到 `apps/mobile/www`，然后删除 `apps/web/out`，避免桌面端误用这份固定了服务器的构建。

`ios/App/CapApp-SPM/Package.swift` 和 `android/capacitor.settings.gradle` 由 `cap sync` 生成，里面是 pnpm 的依赖路径。升级 Capacitor 或插件后重新运行 `pnpm sync`，并提交这两个文件的变化。

## 和网页端、桌面端的差异

| 项目 | 做法 |
|---|---|
| 识别平台 | `window.Capacitor.isNativePlatform()`，见 `apps/web/shared/platform/runtime.ts` 的 `isMobileApp()` |
| 登录凭据 | 请求带 `X-Client-Platform: mobile`，refresh token 经响应体下发，存进 iOS Keychain / Android Keystore；续期由 `shared/platform/mobile-shell.ts` 完成 |
| 第三方登录 | 应用内浏览器打开身份源，回调 `com.deeix.chat:/oauth/callback` 跳回 App，客户端 id 为 `com.deeix.chat.native`（后端已有） |
| 外部链接、用户中心 | 在应用内浏览器打开（iOS 为 SFSafariViewController，安卓为 Custom Tabs） |
| 跨域 | 后端内置放行 iOS 的 `capacitor://localhost` 和安卓的 `https://capacitor.localhost`，部署时无需配置 |
| 页面路由 | 静态导出每个页面一个 HTML 文件，Capacitor 默认把无扩展名路径都回退到首页。iOS 用 `NextExportRouter`（`ios/App/App/CapacitorView.swift`），安卓用 `NextExportWebViewClient` 把 `/chat` 映射到 `chat.html` |
| 桌面专属功能 | 托盘、多标签、自动更新、本地代理、下载桌面版入口在手机上都不显示 |

## 发布

### 版本号

根目录 `VERSION` 会同步到 `apps/mobile/package.json`、安卓 `versionName` 和 iOS `MARKETING_VERSION`（`node scripts/sync-version.mjs mobile`）。每次提交商店前还要手动递增构建号：安卓 `android/app/build.gradle` 的 `versionCode`，iOS 在 Xcode 里改 Build（`CURRENT_PROJECT_VERSION`）。

### Android

1. 生成上传密钥（只做一次，妥善保管，不要提交到仓库）：
   `keytool -genkey -v -keystore steadyllm-upload.jks -alias upload -keyalg RSA -keysize 2048 -validity 10000`
2. 在 Android Studio 里选 Build > Generate Signed App Bundle / APK。
   - 直接给用户下载：选 APK
   - 上架 Google Play：选 App Bundle（.aab）

### iOS

1. 在 Xcode 的 Signing & Capabilities 里选开发者团队，Bundle ID 为 `com.steadyllm.chat`。
2. Product > Archive，然后在 Organizer 里上传到 App Store Connect。

### 上架前检查

- 付款：除美国区以外，App 里不能出现跳转到外部付款或续费的入口（App Store 审核指南 3.1.1）。当前版本的订阅、续费和充值按钮会打开用户中心，上架非美国区前需要先处理。
- 账号删除：能注册账号就必须能在 App 内删除账号（5.1.1(v)）。
- 第三方登录：提供 Google 等登录时，iOS 版需要同时提供“通过 Apple 登录”或同等的隐私登录方式（4.8）。
- 中国大陆区：生成式 AI App 需要备案，上架时排除中国大陆区。

## 已知限制

- 推送通知尚未接入，后台生成完成不会提醒。
- 网页里通过下载链接保存文件（导出对话、下载附件）在 WebView 里可能不生效，需要后续接入原生保存或分享。
- refresh token 由 JS 读取后发起续期，和浏览器的 HttpOnly cookie、桌面端的 Rust 续期相比，页面被注入脚本时更容易泄露。后续可以改成原生续期。
