import SwiftUI
import Capacitor

public struct CapacitorView: UIViewControllerRepresentable {
    public func makeUIViewController(context: Context) -> CAPBridgeViewController {
        SteadyBridgeViewController()
    }

    public func updateUIViewController(_ vc: CAPBridgeViewController, context: Context) {}
}

/// Bridge view controller that serves the Next.js static export with its own routes.
final class SteadyBridgeViewController: CAPBridgeViewController {
    override func router() -> Router {
        NextExportRouter()
    }

    override func capacitorDidLoad() {
        super.capacitorDidLoad()
        // App-local plugins are not discovered from packages; register them here.
        bridge?.registerPluginInstance(AuthSessionPlugin())
    }
}

/// Capacitor's default router answers every path without an extension with the
/// root `index.html` (a single-page-app fallback). apps/web is a Next.js static
/// export with one HTML file per route (`/chat` -> `chat.html`), and loading the
/// root page at another path breaks hydration, so full page loads such as the
/// redirect to `/login` must get their own file. Paths with an extension are
/// served as they are; unknown routes still fall back to `index.html`.
struct NextExportRouter: Router {
    var basePath: String = ""

    func route(for path: String) -> String {
        let pathURL = URL(fileURLWithPath: path)
        guard pathURL.pathExtension.isEmpty else {
            return basePath + path
        }
        var route = path
        while route.hasSuffix("/") {
            route.removeLast()
        }
        if route.isEmpty {
            return basePath + "/index.html"
        }
        let fileManager = FileManager.default
        for candidate in [basePath + route + ".html", basePath + route + "/index.html"] {
            if fileManager.fileExists(atPath: candidate) {
                return candidate
            }
        }
        return basePath + "/index.html"
    }
}
