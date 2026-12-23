// Globals injected by the native shells at document start.

// biome-ignore lint/style/useConsistentTypeDefinitions: augmenting the global Window requires interface declaration merging.
interface Window {
  /** Present when the page runs inside the Tauri webview. */
  isTauri?: boolean;
  /** Present when the page runs inside the Capacitor webview (apps/mobile). */
  Capacitor?: {
    isNativePlatform?: () => boolean;
    getPlatform?: () => string;
  };
}
