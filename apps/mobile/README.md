# apps/mobile

SteadyLLM Chat for iOS and Android: a Capacitor 9 shell around the `apps/web`
static export, pinned to one server at build time (`https://chat.steadyllm.com`
unless `MOBILE_API_BASE_URL` says otherwise). It contains no business UI.

```bash
pnpm install
cd apps/mobile
pnpm sync           # build the pinned web app into ./www and sync both native projects
pnpm open:ios       # Xcode
pnpm open:android   # Android Studio
```

Requires Node 24+ for the Capacitor CLI. What the native projects add on top of
the Capacitor template:

- `ios/App/App/CapacitorView.swift`: `NextExportRouter`, which serves
  `/chat` as `chat.html` instead of Capacitor's single-page-app fallback.
- `android/app/src/main/java/com/steadyllm/chat/NextExportWebViewClient.java`:
  the same mapping on Android.
- The `com.deeix.chat` URL scheme for the OAuth redirect
  (`com.deeix.chat:/oauth/callback`, accepted by the backend for client id
  `com.deeix.chat.native`), and camera, photo and microphone permission strings.

The webview origins (`capacitor://localhost` on iOS, `https://capacitor.localhost`
on Android) are built into the backend's CORS allowlist and native-client
detection; keep `capacitor.config.ts` and the backend in step.

Build, signing and store notes (in Chinese): [docs/steady-mobile.zh-CN.md](../../docs/steady-mobile.zh-CN.md).
