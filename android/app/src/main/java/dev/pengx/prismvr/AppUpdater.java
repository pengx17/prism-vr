package dev.pengx.prismvr;

import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageInfo;
import android.net.Uri;
import android.util.Log;

import org.json.JSONObject;

import java.io.BufferedInputStream;
import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.Locale;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

final class AppUpdater {
    private static final String TAG = "PrismUpdater";
    private static final String MANIFEST_URL = "https://prismvr.pages.dev/dl/latest.json";

    private final Context ctx;
    private final Runnable onChanged;
    private final ExecutorService pool = Executors.newSingleThreadExecutor();
    private final String currentVersion;

    private volatile String latestVersion = "";
    private volatile boolean updateAvailable = false;
    private volatile String state = "idle";
    private volatile int progress = 0;
    private volatile String downloadUrl = "";
    private volatile long sizeBytes = 0L;
    private volatile String expectedSha256 = "";
    private volatile String errorMsg = "";
    private volatile boolean busy = false;

    AppUpdater(Context ctx, Runnable onChanged) {
        this.ctx = ctx.getApplicationContext();
        this.onChanged = onChanged;
        this.currentVersion = readAppVersion(this.ctx);
    }

    private static String readAppVersion(Context ctx) {
        try {
            PackageInfo pi = ctx.getPackageManager().getPackageInfo(ctx.getPackageName(), 0);
            if (pi.versionName != null && !pi.versionName.isEmpty()) {
                return pi.versionName;
            }
        } catch (Throwable ignored) {
        }
        return "0.4.0";
    }

    static int compareSemver(String a, String b) {
        int[] pa = parseSemver(a);
        int[] pb = parseSemver(b);
        for (int i = 0; i < 3; i++) {
            if (pa[i] != pb[i]) return Integer.compare(pa[i], pb[i]);
        }
        return 0;
    }

    private static int[] parseSemver(String s) {
        int[] out = new int[]{0, 0, 0};
        if (s == null) return out;
        String t = s.trim();
        if (t.startsWith("v") || t.startsWith("V")) t = t.substring(1);
        int dash = t.indexOf('-');
        if (dash >= 0) t = t.substring(0, dash);
        String[] parts = t.split("\\.");
        for (int i = 0; i < 3 && i < parts.length; i++) {
            try {
                out[i] = Integer.parseInt(parts[i]);
            } catch (NumberFormatException ignored) {
            }
        }
        return out;
    }

    void checkAsync() {
        if (busy) return;
        pool.execute(() -> {
            if (busy) return;
            busy = true;
            state = "checking";
            errorMsg = "";
            notifyChanged();
            HttpURLConnection conn = null;
            try {
                conn = (HttpURLConnection) new URL(MANIFEST_URL).openConnection();
                conn.setConnectTimeout(8000);
                conn.setReadTimeout(12000);
                if (conn.getResponseCode() != 200) {
                    throw new RuntimeException("HTTP " + conn.getResponseCode());
                }
                byte[] bytes = readAll(conn.getInputStream(), 256 * 1024);
                JSONObject root = new JSONObject(new String(bytes, StandardCharsets.UTF_8));
                String ver = root.optString("version", "").trim();
                JSONObject q3 = root.optJSONObject("quest3");
                String url = q3 != null ? q3.optString("url", "").trim() : "";
                long sz = q3 != null ? q3.optLong("size", 0L) : 0L;
                String sha = q3 != null ? q3.optString("sha256", "").trim().toLowerCase(Locale.US) : "";

                latestVersion = ver;
                downloadUrl = url;
                sizeBytes = sz;
                expectedSha256 = sha;
                updateAvailable = !ver.isEmpty() && !url.isEmpty() && compareSemver(ver, currentVersion) > 0;
                state = updateAvailable ? "available" : "up_to_date";
                progress = 0;
                errorMsg = "";
            } catch (Throwable t) {
                Log.w(TAG, "check failed: " + t.getMessage());
                state = "error";
                errorMsg = t.getMessage() != null ? t.getMessage() : "check failed";
            } finally {
                if (conn != null) conn.disconnect();
                busy = false;
                notifyChanged();
            }
        });
    }

    void downloadAndInstallAsync() {
        if (busy || !updateAvailable || downloadUrl.isEmpty() || expectedSha256.isEmpty()) return;
        pool.execute(() -> {
            if (busy) return;
            busy = true;
            state = "downloading";
            progress = 0;
            errorMsg = "";
            notifyChanged();
            HttpURLConnection conn = null;
            File outFile = null;
            try {
                File dir = ctx.getExternalFilesDir(null);
                if (dir == null) throw new RuntimeException("storage unavailable");
                outFile = new File(dir, "prismvr-update.apk");
                File tmpFile = new File(dir, "prismvr-update.apk.part");
                if (tmpFile.exists()) tmpFile.delete();

                conn = (HttpURLConnection) new URL(downloadUrl).openConnection();
                conn.setConnectTimeout(10000);
                conn.setReadTimeout(30000);
                if (conn.getResponseCode() != 200) {
                    throw new RuntimeException("HTTP " + conn.getResponseCode());
                }
                long total = conn.getContentLengthLong();
                if (total <= 0) total = sizeBytes;

                MessageDigest md = MessageDigest.getInstance("SHA-256");
                long written = 0;
                int lastPct = -1;
                try (InputStream is = new BufferedInputStream(conn.getInputStream());
                     FileOutputStream fos = new FileOutputStream(tmpFile)) {
                    byte[] buf = new byte[32768];
                    int n;
                    while ((n = is.read(buf)) > 0) {
                        fos.write(buf, 0, n);
                        md.update(buf, 0, n);
                        written += n;
                        if (total > 0) {
                            int pct = (int) Math.min(99L, (written * 100L) / total);
                            if (pct != lastPct) {
                                lastPct = pct;
                                progress = pct;
                                notifyChanged();
                            }
                        }
                    }
                }

                state = "verifying";
                progress = 100;
                notifyChanged();

                String gotSha = toHex(md.digest());
                if (!gotSha.equalsIgnoreCase(expectedSha256)) {
                    tmpFile.delete();
                    throw new RuntimeException("SHA-256 mismatch");
                }
                if (outFile.exists()) outFile.delete();
                if (!tmpFile.renameTo(outFile)) {
                    throw new RuntimeException("rename failed");
                }

                state = "installing";
                notifyChanged();

                Uri apkUri = UpdateFileProvider.getUpdateUri(ctx);
                Intent intent = new Intent(Intent.ACTION_VIEW);
                intent.setDataAndType(apkUri, "application/vnd.android.package-archive");
                intent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION | Intent.FLAG_ACTIVITY_NEW_TASK);
                ctx.startActivity(intent);
            } catch (Throwable t) {
                Log.w(TAG, "update install failed: " + t.getMessage());
                state = "error";
                errorMsg = t.getMessage() != null ? t.getMessage() : "update failed";
            } finally {
                if (conn != null) conn.disconnect();
                busy = false;
                notifyChanged();
            }
        });
    }

    String serialize() {
        String sizeLabel = sizeBytes > 0
                ? String.format(Locale.US, "%.1f MB", sizeBytes / (1024.0 * 1024.0))
                : "";
        return clean(currentVersion) + "\t"
                + clean(latestVersion) + "\t"
                + (updateAvailable ? "1" : "0") + "\t"
                + clean(state) + "\t"
                + progress + "\t"
                + clean(sizeLabel) + "\t"
                + clean(errorMsg);
    }

    void shutdown() {
        pool.shutdownNow();
    }

    private void notifyChanged() {
        if (onChanged != null) onChanged.run();
    }

    private static String clean(String s) {
        return s == null ? "" : s.replace('\t', ' ').replace('\n', ' ').replace('\r', ' ');
    }

    private static byte[] readAll(InputStream is, int maxBytes) throws Exception {
        try (InputStream in = is; ByteArrayOutputStream bos = new ByteArrayOutputStream()) {
            byte[] buf = new byte[8192];
            int n;
            int total = 0;
            while ((n = in.read(buf)) > 0) {
                total += n;
                if (total > maxBytes) throw new RuntimeException("response too large");
                bos.write(buf, 0, n);
            }
            return bos.toByteArray();
        }
    }

    private static String toHex(byte[] b) {
        StringBuilder sb = new StringBuilder(b.length * 2);
        for (byte v : b) {
            sb.append(String.format(Locale.US, "%02x", v & 0xFF));
        }
        return sb.toString();
    }
}
