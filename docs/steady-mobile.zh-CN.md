# SteadyLLM Chat 手机 App（iOS / Android）

`apps/mobile` 是 Capacitor 9 外壳，打包的是 `apps/web` 的静态导出，和桌面端共用同一套网页代码。手机 App 固定连接一个服务器，默认是 `https://chat.steadyllm.com`，在构建时写死，没有服务器设置页。

桌面上显示的 App 名称：中文系统是“思迪AI”，其他语言是“SteadyLLM”。安卓在 `android/app/src/main/res/values-zh/strings.xml` 和 `values/strings.xml`，iOS 在 `ios/App/App/zh-Hans.lproj`、`zh-Hant.lproj`、`en.lproj` 的 `InfoPlist.strings`（`Info.plist` 里的 `CFBundleDisplayName` 是默认值）。商店里显示的名称在 App Store Connect 和 Google Play 管理中心里另外填写，可以按语言分别设置。

## 环境要求

- Node.js 24 或更高版本（Capacitor CLI 9 的要求，仓库其他部分仍支持 Node 22）
- pnpm 10（`corepack enable`）
- iOS：Xcode 26 或更高版本。真机调试和上架需要 Apple 开发者账号
- Android：Android Studio（自带 JDK 21 和 Android SDK）

## 日常开发

```bash
pnpm install
cd apps/mobile
pnpm sync            # 构建商店版网页（固定服务器、App 内购买）并同步到 iOS 和安卓工程
pnpm sync:direct     # 构建自己发行的安卓 APK（保留用户中心付款），只同步安卓工程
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
| 外部链接、用户中心 | 在应用内浏览器打开（iOS 为 SFSafariViewController，安卓为 Custom Tabs）。商店版不显示用户中心 |
| 购买套餐和充值 | 商店版（iOS 全部、Google Play 版）走 App 内购买，见下文“App 内购买”；自发 APK 和网页、桌面端一样去用户中心付款 |
| 跨域 | 后端内置放行 iOS 的 `capacitor://capacitor.localhost`（及默认的 `capacitor://localhost`）和安卓的 `https://capacitor.localhost`，部署时无需配置 |
| 页面路由 | 静态导出每个页面一个 HTML 文件，Capacitor 默认把无扩展名路径都回退到首页。iOS 用 `NextExportRouter`（`ios/App/App/CapacitorView.swift`），安卓用 `NextExportWebViewClient` 把 `/chat` 映射到 `chat.html` |
| 桌面专属功能 | 托盘、多标签、自动更新、本地代理、下载桌面版入口在手机上都不显示 |

## 发布

### 版本号

根目录 `VERSION` 会同步到 `apps/mobile/package.json`、安卓 `versionName` 和 iOS `MARKETING_VERSION`（`node scripts/sync-version.mjs mobile`）。每次提交商店前还要手动递增构建号：安卓 `android/app/build.gradle` 的 `versionCode`，iOS 在 Xcode 里改 Build（`CURRENT_PROJECT_VERSION`）。

### Android

1. 生成上传密钥（只做一次，妥善保管，不要提交到仓库）：
   `keytool -genkey -v -keystore steadyllm-upload.jks -alias upload -keyalg RSA -keysize 2048 -validity 10000`
2. 在 Android Studio 里选 Build > Generate Signed App Bundle / APK。
   - 直接给用户下载：先运行 `pnpm sync:direct`，再选 APK
   - 上架 Google Play：先运行 `pnpm sync`，再选 App Bundle（.aab）

   两种包的应用 id 相同，区别只在网页构建里的 `NEXT_PUBLIC_MOBILE_DISTRIBUTION`（`store` 或 `direct`）。打包前确认最后一次 sync 的是哪一种。

### iOS

1. 在 Xcode 的 Signing & Capabilities 里选开发者团队，Bundle ID 为 `com.steadyllm.chat`。
2. Product > Archive，然后在 Organizer 里上传到 App Store Connect。

### 上架前检查

- 付款：商店版只能用 App 内购买，不能出现跳转到外部付款、续费或兑换码的入口（App Store 审核指南 3.1.1，Google Play 付款政策）。商店版已隐藏用户中心、兑换码和 Chat 自带的 Stripe/易支付入口。
- 账号删除：能注册账号就必须能在 App 内删除账号（5.1.1(v)）。
- 第三方登录：提供 Google 等登录时，iOS 版需要同时提供“通过 Apple 登录”或同等的隐私登录方式（4.8）。
- 中国大陆区：生成式 AI App 需要备案，上架时排除中国大陆区。

## App 内购买

商店版的订阅和充值由苹果或 Google 收款，Chat 后端校验购买凭证后，按商店交易号走用户中心同一套外部订单接口发放（`apple:<交易号>`、`google:<订单号>`），同一笔交易重复上报只发放一次。

流程：

1. App 打开订阅页时请求 `GET /api/v1/billing/iap/catalog`，拿到可售商品和当前账号的购买标识（StoreKit `appAccountToken` / Google Play `obfuscatedAccountId`），再向商店查询本地化价格。
2. 用户在商店付款后，App 把凭证交给后端：iOS 发 StoreKit 2 签名交易（`POST /api/v1/billing/iap/apple/transactions`），安卓发购买令牌（`POST /api/v1/billing/iap/google/purchases`）。
3. 后端校验（苹果按内置的 Apple Root CA - G3 校验证书链，Google 向 Play Developer API 查询），发放后安卓由后端确认或消耗购买，iOS 由 App 结束交易。没交给后端的交易下次打开订阅页会自动补交。
4. 自动续费由商店的服务器通知驱动，不依赖 App 在线。
5. 每次打开订阅页，App 会把当前商店账号的有效购买和续费静默交给后端一次，“恢复购买”做同样的事并给出提示。属于其他 Chat 账号的购买会被拒绝。
6. 每笔订阅交易只发放商店实际收费的那一段时长（交易里的起止时间，按天向上取整）。7 天免费试用就发 7 天，正式扣费后再发一个周期。
7. 在 App 外买的订阅（App Store 优惠码、在商店里直接购买）不带账号标识，后端收到商店通知时找不到用户。用户在 App 里登录后打开订阅页，会由当前登录的账号认领。同一笔交易第一次认领后就固定下来。

### 需要在商店后台做的事

App Store Connect（需要先开通苹果开发者账号）：

- 新建一个订阅群组，每个套餐建一个自动续期订阅商品；充值建消耗型商品。
- App 信息 > App Store 服务器通知，生产和沙盒都填 V2 地址：`https://chat.steadyllm.com/api/v1/billing/iap/apple/notifications`

Play Console：

- 每个套餐建一个订阅商品和基础方案；充值建一次性商品。
- 在 Google Cloud 建服务账号，在 Play Console 的“用户和权限”里授予查看财务数据和管理订单权限，下载 JSON 密钥。
- 实时开发者通知：建 Pub/Sub 主题，授予 `google-play-developer-notifications@system.gserviceaccount.com` 发布权限，推送订阅的端点填 `https://chat.steadyllm.com/api/v1/billing/iap/google/notifications?token=<IAP_GOOGLE_NOTIFICATION_TOKEN>`。

### 服务器环境变量

苹果审核员用沙盒账号购买，审核期间要把演示账号的 Chat 用户 id 写进 `IAP_TEST_USER_IDS`，否则审核员买了也拿不到套餐。

四个 Compose 模板都已透传（staging 加 `STEADY_STAGING_` 前缀）。不设置 `IAP_PRODUCTS` 时整个功能关闭，商店版订阅页会提示“当前服务器还没有开通应用内购买”。

| 变量 | 说明 |
|---|---|
| `IAP_PRODUCTS` | 商品和套餐的对应关系，JSON 数组。订阅：`{"productId":"chat.pro.month","kind":"subscription","priceId":5}`（`priceId` 是 Chat 套餐价格 id，发放时长按商店交易的实际周期计算）；充值：`{"productId":"chat.credit.10","kind":"topup","creditNanousd":10000000000}`（1 美元 = 10^9） |
| `IAP_ACCOUNT_TOKEN_SECRET` | 64 位十六进制随机串（`openssl rand -hex 32`），用来签发购买标识。上线后不要更换，否则旧订阅的续费找不到用户 |
| `IAP_APPLE_BUNDLE_ID` | `com.steadyllm.chat`，设置后开启苹果购买 |
| `IAP_TEST_USER_IDS` | 可以用沙盒和测试购买拿到权益的 Chat 用户 id，逗号分隔。把给苹果审核的演示账号和内部测试账号填在这里 |
| `IAP_APPLE_ALLOW_SANDBOX` | 设为 `true` 时所有用户的沙盒交易都发放，只用于测试服务器。生产环境不要开：沙盒和 TestFlight 购买不收钱，而且几分钟就续一次 |
| `IAP_GOOGLE_PACKAGE_NAME` | `com.steadyllm.chat`，设置后开启 Google Play 购买 |
| `IAP_GOOGLE_SERVICE_ACCOUNT_JSON` | 服务账号 JSON 密钥内容（或用 `IAP_GOOGLE_SERVICE_ACCOUNT_FILE` 指向文件） |
| `IAP_GOOGLE_ALLOW_TEST` | 设为 `true` 时所有用户的 Google 测试购买都发放，同样只用于测试服务器 |
| `IAP_GOOGLE_NOTIFICATION_TOKEN` | Pub/Sub 推送地址里的 `token`，随机串 |

商店内的商品价格在 App Store Connect 和 Play Console 里设置，和 Chat 套餐价格相互独立；苹果和 Google 会抽成 15% 到 30%。

## 已知限制

- 退款收回：苹果的 REFUND / REVOKE 通知、Google 的作废购买（voidedPurchaseNotification）和 SUBSCRIPTION_REVOKED 通知会收回这笔购买还剩下的部分：订阅扣掉还没用完的时长（已经用掉的不追），充值扣回到账金额，余额可能因此变成负数。每笔订单只收回一次。苹果撤销退款（REFUND_REVERSED）不会自动补发，需要管理员在后台处理。
- 换套餐不叠加：iOS 在同一订阅群组里升级时，新套餐立即生效，旧套餐剩下的时长收回（苹果已按比例退钱）；降级在下次续费时生效，生效时同样收回旧套餐剩余时长。安卓换套餐时客户端把旧订阅的购买凭证传给 Google Play（WITH_TIME_PRORATION，旧套餐剩余价值折成新套餐时长），后端看到 linkedPurchaseToken 后收回旧订阅剩余时长。只在 Google Play 支持替换订阅的原生版本上生效，更老的版本仍按新购处理。

- 推送通知尚未接入，后台生成完成不会提醒。
- 网页里通过下载链接保存文件（导出对话、下载附件）在 WebView 里可能不生效，需要后续接入原生保存或分享。
- refresh token 由 JS 读取后发起续期，和浏览器的 HttpOnly cookie、桌面端的 Rust 续期相比，页面被注入脚本时更容易泄露。后续可以改成原生续期。
