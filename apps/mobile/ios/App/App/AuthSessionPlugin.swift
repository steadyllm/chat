import AuthenticationServices
import Capacitor

/// Sign-in sheet for the OAuth redirect flow: `start({ url, callbackScheme })`
/// resolves with `{ url }`, the redirect to `callbackScheme`.
///
/// Uses ASWebAuthenticationSession, the system sheet Apple recommends for
/// signing in through a web page: it stays inside the app, closes by itself on
/// the redirect, and the app cannot read the page. The session is ephemeral, so
/// iOS does not ask to share Safari's cookies ("… wants to use … to sign in")
/// and nothing is left behind in Safari; the app keeps its own session in the
/// Keychain. Rejects with code CANCELLED when the user closes the sheet.
@objc(AuthSessionPlugin)
public class AuthSessionPlugin: CAPPlugin, CAPBridgedPlugin, ASWebAuthenticationPresentationContextProviding {
    public let identifier = "AuthSessionPlugin"
    public let jsName = "AuthSession"
    public let pluginMethods: [CAPPluginMethod] = [
        CAPPluginMethod(name: "start", returnType: CAPPluginReturnPromise),
    ]

    private var session: ASWebAuthenticationSession?

    @objc func start(_ call: CAPPluginCall) {
        guard let value = call.getString("url"), let url = URL(string: value), url.scheme == "https",
              let scheme = call.getString("callbackScheme"), !scheme.isEmpty
        else {
            call.reject("An https url and a callbackScheme are required")
            return
        }
        DispatchQueue.main.async {
            self.session?.cancel()
            let session = ASWebAuthenticationSession(url: url, callbackURLScheme: scheme) { [weak self] callbackURL, error in
                self?.session = nil
                if let callbackURL {
                    call.resolve(["url": callbackURL.absoluteString])
                } else if let error = error as? ASWebAuthenticationSessionError, error.code == .canceledLogin {
                    call.reject("Sign-in cancelled", "CANCELLED")
                } else {
                    call.reject(error?.localizedDescription ?? "Sign-in failed", nil, error)
                }
            }
            session.presentationContextProvider = self
            session.prefersEphemeralWebBrowserSession = true
            self.session = session
            if !session.start() {
                self.session = nil
                call.reject("Could not open the sign-in sheet")
            }
        }
    }

    public func presentationAnchor(for session: ASWebAuthenticationSession) -> ASPresentationAnchor {
        bridge?.viewController?.view.window ?? ASPresentationAnchor()
    }
}
