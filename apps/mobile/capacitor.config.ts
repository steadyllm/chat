import type { CapacitorConfig } from "@capacitor/cli";

// SteadyLLM Chat mobile shell. The web app is the apps/web static export, built
// with the server pinned (scripts/build-web.mjs) and copied into ./www.
//
// The webview origins below are built into the backend's CORS allowlist and
// native-client detection (backend/internal/transport/http/middleware/cors.go,
// .../auth/token_delivery.go). Change them in both places or not at all:
// server.hostname applies to both platforms:
//   - iOS:     capacitor://capacitor.localhost
//   - Android: https://capacitor.localhost
const config: CapacitorConfig = {
  appId: "com.steadyllm.chat",
  // Display name: SteadyLLM, 思迪AI on Chinese systems (Android values-zh,
  // iOS zh-Hans/zh-Hant InfoPlist.strings). Native projects keep their own copy.
  appName: "SteadyLLM",
  webDir: "www",
  server: {
    hostname: "capacitor.localhost",
    androidScheme: "https",
  },
  ios: {
    contentInset: "never",
  },
  android: {
    allowMixedContent: false,
  },
  plugins: {
    SplashScreen: {
      launchShowDuration: 0,
      launchAutoHide: true,
    },
    Keyboard: {
      resizeOnFullScreen: true,
    },
    // The backend grants a purchase before it is finished or acknowledged
    // (apps/web/shared/platform/store-purchases.ts), so never finish on the device first.
    NativePurchases: {
      autoFinishTransactions: false,
    },
  },
};

export default config;
