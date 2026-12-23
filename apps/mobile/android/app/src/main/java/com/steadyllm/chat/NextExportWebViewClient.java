package com.steadyllm.chat;

import android.content.res.AssetManager;
import android.net.Uri;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebView;
import com.getcapacitor.Bridge;
import com.getcapacitor.BridgeWebViewClient;
import java.io.IOException;
import java.io.InputStream;
import java.util.Map;

/**
 * Serves the Next.js static export with its own routes.
 *
 * <p>Capacitor answers every path without an extension with the root {@code index.html}
 * (a single-page-app fallback). apps/web is a Next.js static export with one HTML file per
 * route ({@code /chat} -> {@code chat.html}), and loading the root page at another path breaks
 * hydration, so full page loads such as the redirect to {@code /login} must get their own file.
 * The request is handed to Capacitor's local server under the file's name, so the response
 * still gets the native bridge injected. Unknown routes keep the default fallback.
 */
public class NextExportWebViewClient extends BridgeWebViewClient {

    /** Asset folder Capacitor copies the web build into. */
    private static final String PUBLIC_ASSETS = "public";

    private final Bridge bridge;
    private final AssetManager assets;

    public NextExportWebViewClient(Bridge bridge, AssetManager assets) {
        super(bridge);
        this.bridge = bridge;
        this.assets = assets;
    }

    @Override
    public WebResourceResponse shouldInterceptRequest(WebView view, WebResourceRequest request) {
        Uri routed = routeFor(request.getUrl());
        if (routed != null) {
            return bridge.getLocalServer().shouldInterceptRequest(new RoutedRequest(request, routed));
        }
        return super.shouldInterceptRequest(view, request);
    }

    /** The URL of the route's HTML file, or null to leave the request alone. */
    private Uri routeFor(Uri url) {
        String host = url.getHost();
        if (host == null || !host.equalsIgnoreCase(bridge.getHost())) {
            return null;
        }
        String path = url.getPath();
        if (path == null) {
            return null;
        }
        String last = url.getLastPathSegment();
        if (last != null && last.contains(".")) {
            return null;
        }
        String route = path;
        while (route.endsWith("/")) {
            route = route.substring(0, route.length() - 1);
        }
        if (route.isEmpty() || route.contains("..")) {
            return null;
        }
        for (String candidate : new String[] { route + ".html", route + "/index.html" }) {
            if (assetExists(PUBLIC_ASSETS + candidate)) {
                return url.buildUpon().path(candidate).build();
            }
        }
        return null;
    }

    private boolean assetExists(String path) {
        try (InputStream ignored = assets.open(path)) {
            return true;
        } catch (IOException e) {
            return false;
        }
    }

    /** The original request under another URL. */
    private static final class RoutedRequest implements WebResourceRequest {

        private final WebResourceRequest original;
        private final Uri url;

        RoutedRequest(WebResourceRequest original, Uri url) {
            this.original = original;
            this.url = url;
        }

        @Override
        public Uri getUrl() {
            return url;
        }

        @Override
        public boolean isForMainFrame() {
            return original.isForMainFrame();
        }

        @Override
        public boolean isRedirect() {
            return original.isRedirect();
        }

        @Override
        public boolean hasGesture() {
            return original.hasGesture();
        }

        @Override
        public String getMethod() {
            return original.getMethod();
        }

        @Override
        public Map<String, String> getRequestHeaders() {
            return original.getRequestHeaders();
        }
    }
}
