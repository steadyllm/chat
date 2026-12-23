import SwiftUI
import Capacitor

@main
struct CapacitorApp: App {
    @UIApplicationDelegateAdaptor(AppDelegate.self) var appDelegate

    var body: some Scene {
        WindowGroup {
            // The web app has no safe-area padding of its own, so the webview stays
            // inside the safe area (notch, home indicator). Only the keyboard area is
            // ignored: the Keyboard plugin resizes the webview itself.
            CapacitorView()
                .ignoresSafeArea(.keyboard)
                .onOpenURL { url in
                    SceneDelegateProxy.shared.handle(openURL: url)
                }
                .onContinueUserActivity(NSUserActivityTypeBrowsingWeb) { activity in
                    SceneDelegateProxy.shared.handle(userActivity: activity)
                }
        }
    }
}
