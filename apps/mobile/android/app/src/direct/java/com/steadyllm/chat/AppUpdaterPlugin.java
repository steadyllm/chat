package com.steadyllm.chat;

import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.os.Build;
import android.provider.Settings;
import androidx.core.content.FileProvider;
import com.getcapacitor.JSObject;
import com.getcapacitor.Plugin;
import com.getcapacitor.PluginCall;
import com.getcapacitor.PluginMethod;
import com.getcapacitor.annotation.CapacitorPlugin;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.security.MessageDigest;
import java.util.Locale;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * In-app updates for the self-hosted APK (direct flavor only).
 *
 * The web app reads the release manifest and asks for a download; this plugin
 * fetches the APK over https into the app's cache, checks its SHA-256 against
 * the manifest and that it is a newer build of this same package, then hands it
 * to the system installer. Android itself refuses an update signed with a
 * different key, so a tampered manifest cannot replace the app with someone
 * else's build. The user always confirms the install in the system dialog.
 */
@CapacitorPlugin(name = "AppUpdater")
public class AppUpdaterPlugin extends Plugin {

    private static final String UPDATE_DIR = "updates";
    private static final int TIMEOUT_MS = 30_000;
    private static final long MAX_APK_BYTES = 300L * 1024 * 1024;

    private final ExecutorService executor = Executors.newSingleThreadExecutor();
    private File downloaded;

    /** Installed build number (versionCode) and whether installs from this app are allowed. */
    @PluginMethod
    public void getInfo(PluginCall call) {
        JSObject result = new JSObject();
        result.put("versionCode", installedVersionCode());
        result.put("canInstall", canInstall());
        call.resolve(result);
    }

    /** Download and verify an APK: { url, sha256, versionCode }. Emits "downloadProgress" { percent }. */
    @PluginMethod
    public void download(PluginCall call) {
        String url = call.getString("url", "");
        String sha256 = call.getString("sha256", "").toLowerCase(Locale.ROOT);
        // Android caps versionCode below 2^31, and the bridge hands JS numbers over as Integer.
        Integer versionCode = call.getInt("versionCode");
        if (!url.startsWith("https://") || !sha256.matches("[0-9a-f]{64}") || versionCode == null) {
            call.reject("invalid update request", "INVALID");
            return;
        }
        if (versionCode <= installedVersionCode()) {
            call.reject("not a newer version", "NOT_NEWER");
            return;
        }
        executor.execute(() -> {
            File dir = new File(getContext().getCacheDir(), UPDATE_DIR);
            File target = new File(dir, "update-" + versionCode + ".apk");
            try {
                clearDirectory(dir);
                if (!dir.isDirectory() && !dir.mkdirs()) {
                    throw new IOException("cannot create " + dir);
                }
                String actual = fetch(url, target);
                if (!actual.equals(sha256)) {
                    throw new UpdateException("CHECKSUM", "the download does not match the release checksum");
                }
                verifyPackage(target, versionCode);
                downloaded = target;
                call.resolve();
            } catch (UpdateException e) {
                target.delete();
                call.reject(e.getMessage(), e.code);
            } catch (Exception e) {
                target.delete();
                call.reject(e.getMessage() != null ? e.getMessage() : e.toString(), "DOWNLOAD_FAILED");
            }
        });
    }

    /**
     * Open the system installer for the last verified download. When this app may
     * not install packages yet, opens that setting instead and rejects with
     * INSTALL_PERMISSION; the user allows it and taps install again.
     */
    @PluginMethod
    public void install(PluginCall call) {
        if (downloaded == null || !downloaded.isFile()) {
            call.reject("nothing downloaded", "NOT_DOWNLOADED");
            return;
        }
        Context context = getContext();
        if (!canInstall()) {
            Intent settings = new Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:" + context.getPackageName()));
            settings.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
            context.startActivity(settings);
            call.reject("allow installing apps from this source, then try again", "INSTALL_PERMISSION");
            return;
        }
        Uri uri = FileProvider.getUriForFile(context, context.getPackageName() + ".fileprovider", downloaded);
        Intent intent = new Intent(Intent.ACTION_VIEW);
        intent.setDataAndType(uri, "application/vnd.android.package-archive");
        intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_GRANT_READ_URI_PERMISSION);
        context.startActivity(intent);
        call.resolve();
    }

    private boolean canInstall() {
        return getContext().getPackageManager().canRequestPackageInstalls();
    }

    private long installedVersionCode() {
        try {
            PackageInfo info = getContext().getPackageManager().getPackageInfo(getContext().getPackageName(), 0);
            return versionCode(info);
        } catch (PackageManager.NameNotFoundException e) {
            return 0;
        }
    }

    @SuppressWarnings("deprecation")
    private static long versionCode(PackageInfo info) {
        return Build.VERSION.SDK_INT >= Build.VERSION_CODES.P ? info.getLongVersionCode() : info.versionCode;
    }

    private void verifyPackage(File apk, long expectedVersionCode) throws UpdateException {
        PackageInfo info = getContext().getPackageManager().getPackageArchiveInfo(apk.getAbsolutePath(), 0);
        if (info == null || !getContext().getPackageName().equals(info.packageName)) {
            throw new UpdateException("WRONG_PACKAGE", "the download is not this app");
        }
        if (versionCode(info) != expectedVersionCode) {
            throw new UpdateException("WRONG_VERSION", "the download is not the announced version");
        }
    }

    /** Stream url into target, reporting progress; returns the SHA-256 (hex) of what was written. */
    private String fetch(String url, File target) throws Exception {
        HttpURLConnection connection = (HttpURLConnection) new URL(url).openConnection();
        connection.setConnectTimeout(TIMEOUT_MS);
        connection.setReadTimeout(TIMEOUT_MS);
        connection.setInstanceFollowRedirects(true);
        try {
            int status = connection.getResponseCode();
            if (status != HttpURLConnection.HTTP_OK) {
                throw new IOException("HTTP " + status);
            }
            if (!"https".equals(connection.getURL().getProtocol())) {
                throw new IOException("redirected away from https");
            }
            long total = connection.getContentLengthLong();
            if (total > MAX_APK_BYTES) {
                throw new IOException("the download is too large");
            }
            MessageDigest digest = MessageDigest.getInstance("SHA-256");
            byte[] buffer = new byte[64 * 1024];
            long written = 0;
            int lastPercent = -1;
            try (InputStream in = connection.getInputStream(); FileOutputStream out = new FileOutputStream(target)) {
                int read;
                while ((read = in.read(buffer)) != -1) {
                    written += read;
                    if (written > MAX_APK_BYTES) {
                        throw new IOException("the download is too large");
                    }
                    out.write(buffer, 0, read);
                    digest.update(buffer, 0, read);
                    if (total > 0) {
                        int percent = (int) (written * 100 / total);
                        if (percent != lastPercent) {
                            lastPercent = percent;
                            JSObject progress = new JSObject();
                            progress.put("percent", percent);
                            notifyListeners("downloadProgress", progress);
                        }
                    }
                }
            }
            StringBuilder hex = new StringBuilder();
            for (byte b : digest.digest()) {
                hex.append(String.format(Locale.ROOT, "%02x", b));
            }
            return hex.toString();
        } finally {
            connection.disconnect();
        }
    }

    private static void clearDirectory(File dir) {
        File[] files = dir.listFiles();
        if (files == null) {
            return;
        }
        for (File file : files) {
            file.delete();
        }
    }

    private static final class UpdateException extends Exception {

        final String code;

        UpdateException(String code, String message) {
            super(message);
            this.code = code;
        }
    }
}
