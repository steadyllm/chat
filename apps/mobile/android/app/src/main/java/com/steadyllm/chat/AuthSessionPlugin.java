package com.steadyllm.chat;

import android.content.Intent;
import android.net.Uri;
import android.os.Handler;
import android.os.Looper;
import androidx.browser.customtabs.CustomTabsClient;
import androidx.browser.customtabs.CustomTabsIntent;
import com.getcapacitor.JSObject;
import com.getcapacitor.Plugin;
import com.getcapacitor.PluginCall;
import com.getcapacitor.PluginMethod;
import com.getcapacitor.annotation.CapacitorPlugin;
import java.lang.ref.WeakReference;
import java.util.Arrays;
import java.util.List;
import java.util.Locale;

/**
 * Sign-in sheet for the OAuth redirect flow: { url, callbackScheme } -> { url }.
 *
 * Opens the authorization page in Custom Tabs when one of the browsers in
 * CUSTOM_TABS_BROWSERS is installed, and otherwise in AuthWebViewActivity, a
 * WebView screen inside the app. Other browsers that claim Custom Tabs support
 * do not all honour it: Huawei Browser, for one, opens the page as its own
 * full browser, which throws users out of the app. The call resolves with the
 * redirect URL once the page navigates to callbackScheme, and rejects with code
 * CANCELLED when the user closes the sheet first.
 */
@CapacitorPlugin(name = "AuthSession")
public class AuthSessionPlugin extends Plugin {

    static final String CANCELLED = "CANCELLED";

    /** Browsers known to show Custom Tabs as a sheet over the app, in order of preference. */
    private static final List<String> CUSTOM_TABS_BROWSERS = Arrays.asList(
        "com.android.chrome",
        "com.chrome.beta",
        "com.chrome.dev",
        "com.chrome.canary",
        "com.microsoft.emmx",
        "org.mozilla.firefox",
        "com.sec.android.app.sbrowser",
        "com.brave.browser"
    );

    private static WeakReference<AuthSessionPlugin> active = new WeakReference<>(null);

    private PluginCall pendingCall;
    private String pendingScheme;
    private boolean inCustomTab;
    private final Handler mainHandler = new Handler(Looper.getMainLooper());

    @PluginMethod
    public void start(PluginCall call) {
        String url = call.getString("url", "");
        String scheme = call.getString("callbackScheme", "");
        Uri uri = Uri.parse(url);
        if (!"https".equals(uri.getScheme()) || scheme.isEmpty()) {
            call.reject("An https url and a callbackScheme are required");
            return;
        }
        cancelPending();
        call.setKeepAlive(true);
        pendingCall = call;
        pendingScheme = scheme.toLowerCase(Locale.ROOT);
        active = new WeakReference<>(this);

        String customTabsPackage = CustomTabsClient.getPackageName(getContext(), CUSTOM_TABS_BROWSERS, true);
        if (customTabsPackage != null) {
            inCustomTab = true;
            CustomTabsIntent tabs = new CustomTabsIntent.Builder().setShowTitle(true).build();
            tabs.intent.setPackage(customTabsPackage);
            tabs.launchUrl(getActivity(), uri);
        } else {
            inCustomTab = false;
            Intent intent = new Intent(getActivity(), AuthWebViewActivity.class);
            intent.putExtra(AuthWebViewActivity.EXTRA_URL, url);
            intent.putExtra(AuthWebViewActivity.EXTRA_CALLBACK_SCHEME, pendingScheme);
            getActivity().startActivity(intent);
        }
    }

    /** The redirect from Custom Tabs arrives as an intent for MainActivity (singleTask). */
    @Override
    protected void handleOnNewIntent(Intent intent) {
        super.handleOnNewIntent(intent);
        Uri data = intent.getData();
        if (data != null && matchesCallback(data)) {
            finish(data.toString());
        }
    }

    /** Back in the app with no redirect: the user closed the Custom Tab. */
    @Override
    protected void handleOnResume() {
        super.handleOnResume();
        if (pendingCall == null || !inCustomTab) return;
        // The redirect intent is delivered before onResume; wait a moment anyway
        // so a slow delivery is not reported as a cancel.
        PluginCall call = pendingCall;
        mainHandler.postDelayed(() -> {
            if (pendingCall == call) cancelPending();
        }, 600);
    }

    boolean matchesCallback(Uri uri) {
        return pendingScheme != null && pendingScheme.equalsIgnoreCase(uri.getScheme());
    }

    /**
     * Called by AuthWebViewActivity for a provider that refuses embedded sign-in:
     * open the page in the phone's browser and keep the call pending. The
     * redirect arrives through handleOnNewIntent. There is no reliable signal
     * that the user gave up in the browser, so the call is only cancelled by the
     * next start().
     */
    static void continueInBrowser(android.app.Activity from, Uri uri) {
        AuthSessionPlugin plugin = active.get();
        if (plugin != null) plugin.inCustomTab = false;
        Intent intent = new Intent(Intent.ACTION_VIEW, uri).addCategory(Intent.CATEGORY_BROWSABLE);
        try {
            from.startActivity(intent);
        } catch (android.content.ActivityNotFoundException error) {
            if (plugin != null) plugin.cancelPending();
        }
    }

    /** Called by AuthWebViewActivity. */
    static void deliverFromWebView(String url) {
        AuthSessionPlugin plugin = active.get();
        if (plugin == null) return;
        if (url == null) plugin.cancelPending();
        else plugin.finish(url);
    }

    private void finish(String url) {
        if (pendingCall == null) return;
        PluginCall call = pendingCall;
        clear();
        JSObject result = new JSObject();
        result.put("url", url);
        call.resolve(result);
        call.setKeepAlive(false);
    }

    private void cancelPending() {
        if (pendingCall == null) return;
        PluginCall call = pendingCall;
        clear();
        call.reject("Sign-in cancelled", CANCELLED);
        call.setKeepAlive(false);
    }

    private void clear() {
        pendingCall = null;
        pendingScheme = null;
        inCustomTab = false;
    }
}
