package com.steadyllm.chat;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.graphics.Color;
import android.net.Uri;
import android.os.Bundle;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.ImageButton;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.TextView;
import androidx.activity.OnBackPressedCallback;
import androidx.appcompat.app.AppCompatActivity;
import androidx.core.graphics.Insets;
import androidx.core.view.ViewCompat;
import androidx.core.view.WindowInsetsCompat;
import androidx.core.view.WindowInsetsControllerCompat;
import java.util.Locale;

/**
 * In-app sign-in screen for phones with no Custom Tabs browser (see
 * AuthSessionPlugin). Shows the authorization page with its host in a top bar,
 * so the user can see which site they are signing in to, and hands the
 * redirect to the plugin as soon as the page navigates to the callback scheme.
 * Only https pages load here; any other scheme ends the sign-in. Providers that
 * refuse embedded sign-in (Google) continue in the phone's browser.
 */
public class AuthWebViewActivity extends AppCompatActivity {

    static final String EXTRA_URL = "url";
    static final String EXTRA_CALLBACK_SCHEME = "callbackScheme";

    private WebView webView;
    private TextView hostView;
    private String callbackScheme;
    private boolean delivered;

    @SuppressLint("SetJavaScriptEnabled")
    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        String url = getIntent().getStringExtra(EXTRA_URL);
        callbackScheme = getIntent().getStringExtra(EXTRA_CALLBACK_SCHEME);
        if (url == null || callbackScheme == null || !url.startsWith("https://")) {
            deliver(null);
            return;
        }

        LinearLayout root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        root.setBackgroundColor(Color.WHITE);

        LinearLayout bar = new LinearLayout(this);
        bar.setOrientation(LinearLayout.HORIZONTAL);
        bar.setGravity(Gravity.CENTER_VERTICAL);
        bar.setPadding(dp(4), 0, dp(16), 0);
        root.addView(bar, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, dp(52)));

        ImageButton close = new ImageButton(this);
        close.setImageResource(android.R.drawable.ic_menu_close_clear_cancel);
        close.setColorFilter(Color.DKGRAY);
        close.setBackgroundColor(Color.TRANSPARENT);
        close.setContentDescription(getString(android.R.string.cancel));
        close.setOnClickListener(v -> deliver(null));
        bar.addView(close, new LinearLayout.LayoutParams(dp(48), dp(48)));

        hostView = new TextView(this);
        hostView.setTextColor(Color.DKGRAY);
        hostView.setTextSize(TypedValue.COMPLEX_UNIT_SP, 15);
        hostView.setSingleLine(true);
        hostView.setCompoundDrawablePadding(dp(6));
        bar.addView(hostView, new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));

        ProgressBar progress = new ProgressBar(this, null, android.R.attr.progressBarStyleHorizontal);
        progress.setMax(100);
        root.addView(progress, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, dp(2)));

        webView = new WebView(this);
        root.addView(webView, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f));
        setContentView(root);
        WindowInsetsControllerCompat systemBars = new WindowInsetsControllerCompat(getWindow(), root);
        systemBars.setAppearanceLightStatusBars(true);
        systemBars.setAppearanceLightNavigationBars(true);

        ViewCompat.setOnApplyWindowInsetsListener(root, (view, insets) -> {
            Insets bars = insets.getInsets(WindowInsetsCompat.Type.systemBars() | WindowInsetsCompat.Type.ime());
            view.setPadding(bars.left, bars.top, bars.right, bars.bottom);
            return WindowInsetsCompat.CONSUMED;
        });

        WebSettings settings = webView.getSettings();
        settings.setJavaScriptEnabled(true);
        settings.setDomStorageEnabled(true);
        settings.setAllowFileAccess(false);
        settings.setAllowContentAccess(false);
        settings.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        settings.setSupportMultipleWindows(false);

        webView.setWebChromeClient(new WebChromeClient() {
            @Override
            public void onProgressChanged(WebView view, int newProgress) {
                progress.setProgress(newProgress);
                progress.setVisibility(newProgress >= 100 ? View.INVISIBLE : View.VISIBLE);
            }
        });
        webView.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
                return handle(request.getUrl());
            }

            @Override
            public void onPageStarted(WebView view, String pageUrl, android.graphics.Bitmap favicon) {
                showHost(pageUrl);
            }
        });

        getOnBackPressedDispatcher().addCallback(this, new OnBackPressedCallback(true) {
            @Override
            public void handleOnBackPressed() {
                if (webView.canGoBack()) webView.goBack();
                else deliver(null);
            }
        });

        showHost(url);
        webView.loadUrl(url);
    }

    /** True when the navigation is handled here instead of loading in the WebView. */
    private boolean handle(Uri uri) {
        String scheme = uri.getScheme() == null ? "" : uri.getScheme().toLowerCase(Locale.ROOT);
        if (scheme.equals(callbackScheme)) {
            deliver(uri.toString());
            return true;
        }
        if (scheme.equals("https") && refusesEmbeddedSignIn(uri.getHost())) {
            // Google answers disallowed_useragent inside a WebView. Continue in the
            // phone's browser; its redirect comes back to MainActivity.
            delivered = true;
            AuthSessionPlugin.continueInBrowser(this, uri);
            finish();
            return true;
        }
        // Only https pages; anything else (intent:, tel:, http:) is not part of sign-in.
        return !scheme.equals("https");
    }

    /** Identity providers that refuse to sign in inside an embedded WebView. */
    private static boolean refusesEmbeddedSignIn(String host) {
        if (host == null) return false;
        String value = host.toLowerCase(Locale.ROOT);
        return value.equals("accounts.google.com") || value.endsWith(".accounts.google.com")
            || value.equals("accounts.youtube.com");
    }

    private void showHost(String pageUrl) {
        String host = Uri.parse(pageUrl).getHost();
        hostView.setText(host == null ? "" : host);
        hostView.setCompoundDrawablesRelativeWithIntrinsicBounds(android.R.drawable.ic_lock_idle_lock, 0, 0, 0);
    }

    private void deliver(String url) {
        if (delivered) return;
        delivered = true;
        AuthSessionPlugin.deliverFromWebView(url);
        finish();
    }

    @Override
    protected void onDestroy() {
        // Closed by the system (or a task swipe) without a result: report a cancel.
        if (!delivered) {
            delivered = true;
            AuthSessionPlugin.deliverFromWebView(null);
        }
        if (webView != null) {
            webView.stopLoading();
            webView.destroy();
        }
        super.onDestroy();
    }

    private int dp(int value) {
        return Math.round(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, value, getResources().getDisplayMetrics()));
    }
}
