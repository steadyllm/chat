import type { CapacitorConfig } from "@capacitor/cli";

// SteadyLLM Chat mobile shell. The web app is the apps/web static export, built
// with the server pinned (scripts/build-web.mjs) and copied into ./www.
//
// The webview origins below are built into the backend's CORS allowlist and
// native-client detection (backend/internal/transport/http/middleware/cors.go,
// .../auth/token_delivery.go). Change them in both places or not at all:
//   - iOS:     capacitor://localhost (Capacitor default)
//   - Android: https://capacitor.localhost (server.hostname below)
const config: CapacitorConfig = {
  appId: "com.steadyllm.chat",
  appName: "SteadyLLM Chat",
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
  },
};

export default config;
