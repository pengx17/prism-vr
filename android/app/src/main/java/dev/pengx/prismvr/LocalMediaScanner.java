package dev.pengx.prismvr;

import android.content.ContentResolver;
import android.content.ContentUris;
import android.content.Context;
import android.content.SharedPreferences;
import android.database.Cursor;
import android.graphics.Bitmap;
import android.media.MediaMetadataRetriever;
import android.net.Uri;
import android.os.Build;
import android.provider.MediaStore;
import android.util.Log;

import java.io.File;
import java.io.FileOutputStream;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Locale;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

public final class LocalMediaScanner {
    private static final String TAG = "PrismLocal";
    public static final String LOCAL_ROOT_ID = "local";
    public static final String LOCAL_ROOT_LABEL = "本机";

    private final Context appCtx;
    private final SharedPreferences prefs;
    private final File thumbDir;
    private final ExecutorService thumbPool = Executors.newFixedThreadPool(2);

    public LocalMediaScanner(Context ctx) {
        this.appCtx = ctx.getApplicationContext();
        this.prefs = appCtx.getSharedPreferences("prism_local_state", Context.MODE_PRIVATE);
        this.thumbDir = new File(appCtx.getCacheDir(), "local_thumbs");
        if (!thumbDir.exists()) thumbDir.mkdirs();
    }

    public List<MediaApiClient.MediaEntry> scanVideos(Runnable onThumbGenerated) {
        List<MediaApiClient.MediaEntry> out = new ArrayList<>();
        ContentResolver cr = appCtx.getContentResolver();
        String[] cols = {
                MediaStore.Video.Media._ID,
                MediaStore.Video.Media.DISPLAY_NAME,
                MediaStore.Video.Media.WIDTH,
                MediaStore.Video.Media.HEIGHT,
                MediaStore.Video.Media.DURATION,
                MediaStore.Video.Media.SIZE,
                MediaStore.Video.Media.DATE_MODIFIED,
        };
        try (Cursor c = cr.query(
                MediaStore.Video.Media.EXTERNAL_CONTENT_URI,
                cols,
                null,
                null,
                MediaStore.Video.Media.DATE_MODIFIED + " DESC"
        )) {
            if (c == null) return out;
            int iId = c.getColumnIndexOrThrow(MediaStore.Video.Media._ID);
            int iName = c.getColumnIndexOrThrow(MediaStore.Video.Media.DISPLAY_NAME);
            int iW = c.getColumnIndexOrThrow(MediaStore.Video.Media.WIDTH);
            int iH = c.getColumnIndexOrThrow(MediaStore.Video.Media.HEIGHT);
            int iDur = c.getColumnIndexOrThrow(MediaStore.Video.Media.DURATION);
            int iSize = c.getColumnIndexOrThrow(MediaStore.Video.Media.SIZE);
            int iMod = c.getColumnIndexOrThrow(MediaStore.Video.Media.DATE_MODIFIED);

            while (c.moveToNext()) {
                long id = c.getLong(iId);
                String rawName = c.getString(iName);
                if (rawName == null) rawName = "Video " + id;
                int w = c.getInt(iW);
                int h = c.getInt(iH);
                long durMs = c.getLong(iDur);
                long size = c.getLong(iSize);
                long mod = c.getLong(iMod);

                Uri contentUri = ContentUris.withAppendedId(MediaStore.Video.Media.EXTERNAL_CONTENT_URI, id);
                String relPath = contentUri.toString();
                String key = stateKey(relPath);

                MediaApiClient.MediaEntry me = new MediaApiClient.MediaEntry();
                me.rootId = LOCAL_ROOT_ID;
                me.name = cleanLocalName(rawName);
                me.relPath = relPath;
                me.isDir = false;
                me.size = size;
                me.mtime = mod;
                me.width = w;
                me.height = h;
                me.durationSec = durMs / 1000.0;
                String savedProj = prefs.getString(key + "_proj", "");
                me.projection = !savedProj.isEmpty() ? savedProj : detectProjection(rawName, w, h);
                me.progressMs = prefs.getLong(key + "_pos", 0L);
                me.mediaUrl = relPath;
                me.parts = 1;

                File thumbFile = new File(thumbDir, sha1Hex(id + "|" + size + "|" + mod) + ".jpg");
                if (thumbFile.exists() && thumbFile.length() > 0) {
                    me.thumbUrl = thumbFile.getAbsolutePath();
                } else {
                    me.thumbUrl = "";
                    final boolean isSbs = me.projection.endsWith("_sbs");
                    final boolean isOu = me.projection.endsWith("_ou");
                    final long seekUs = durMs > 20_000L ? (long) (durMs * 120L) : 1_000_000L;
                    thumbPool.execute(() -> {
                        if (generateThumb(contentUri, thumbFile, seekUs, isSbs, isOu) && onThumbGenerated != null) {
                            onThumbGenerated.run();
                        }
                    });
                }
                out.add(me);
            }
        } catch (Throwable t) {
            Log.w(TAG, "scanVideos failed: " + t.getMessage());
        }
        return out;
    }

    public List<MediaApiClient.MediaEntry> recentLocal(List<MediaApiClient.MediaEntry> allLocal, int limit) {
        if (allLocal == null || allLocal.isEmpty() || limit <= 0) return Collections.emptyList();
        List<MediaApiClient.MediaEntry> matched = new ArrayList<>();
        for (MediaApiClient.MediaEntry e : allLocal) {
            if (e.progressMs < 10_000L) continue;
            if (e.durationSec > 1.0 && (e.progressMs / 1000.0) / e.durationSec >= 0.95) continue;
            matched.add(e);
        }
        matched.sort((a, b) -> {
            long ta = prefs.getLong(stateKey(a.relPath) + "_ts", 0L);
            long tb = prefs.getLong(stateKey(b.relPath) + "_ts", 0L);
            return Long.compare(tb, ta);
        });
        if (matched.size() > limit) return new ArrayList<>(matched.subList(0, limit));
        return matched;
    }

    public void saveState(String relPath, long progressMs, String projection) {
        String key = stateKey(relPath);
        SharedPreferences.Editor ed = prefs.edit();
        if (progressMs >= 0L) ed.putLong(key + "_pos", progressMs);
        if (projection != null && !projection.isEmpty()) ed.putString(key + "_proj", projection);
        ed.putLong(key + "_ts", System.currentTimeMillis());
        ed.apply();
    }

    public void shutdown() {
        thumbPool.shutdownNow();
    }

    private boolean generateThumb(Uri uri, File outFile, long seekUs, boolean cropSbs, boolean cropOu) {
        if (outFile.exists() && outFile.length() > 0) return true;
        MediaMetadataRetriever mmr = new MediaMetadataRetriever();
        Bitmap raw = null;
        Bitmap cropped = null;
        Bitmap scaled = null;
        try {
            mmr.setDataSource(appCtx, uri);
            if (Build.VERSION.SDK_INT >= 27) {
                raw = mmr.getScaledFrameAtTime(seekUs, MediaMetadataRetriever.OPTION_CLOSEST_SYNC, 960, 480);
                if (raw == null) {
                    raw = mmr.getScaledFrameAtTime(0L, MediaMetadataRetriever.OPTION_CLOSEST_SYNC, 960, 480);
                }
            } else {
                raw = mmr.getFrameAtTime(seekUs, MediaMetadataRetriever.OPTION_CLOSEST_SYNC);
                if (raw == null) raw = mmr.getFrameAtTime(0L, MediaMetadataRetriever.OPTION_CLOSEST_SYNC);
            }
            if (raw == null) return false;

            int w = raw.getWidth();
            int h = raw.getHeight();
            Bitmap src = raw;
            if (cropSbs && w > 2) {
                cropped = Bitmap.createBitmap(raw, 0, 0, w / 2, h);
                src = cropped;
            } else if (cropOu && h > 2) {
                cropped = Bitmap.createBitmap(raw, 0, 0, w, h / 2);
                src = cropped;
            }

            int sw = src.getWidth();
            int sh = src.getHeight();
            int targetW = Math.min(480, sw);
            int targetH = Math.max(1, (int) Math.round((double) sh * targetW / sw));
            scaled = (targetW != sw) ? Bitmap.createScaledBitmap(src, targetW, targetH, true) : src;

            File tmp = new File(outFile.getAbsolutePath() + ".tmp");
            try (FileOutputStream fos = new FileOutputStream(tmp)) {
                scaled.compress(Bitmap.CompressFormat.JPEG, 84, fos);
            }
            return tmp.renameTo(outFile);
        } catch (Throwable t) {
            Log.w(TAG, "generateThumb failed: " + t.getMessage());
            return false;
        } finally {
            try { mmr.release(); } catch (Throwable ignored) {}
            if (scaled != null && scaled != cropped && scaled != raw) scaled.recycle();
            if (cropped != null && cropped != raw) cropped.recycle();
            if (raw != null) raw.recycle();
        }
    }

    private static String stateKey(String relPath) {
        return "k_" + sha1Hex(relPath == null ? "" : relPath);
    }

    private static String cleanLocalName(String raw) {
        int dot = raw.lastIndexOf('.');
        String stem = dot > 0 ? raw.substring(0, dot) : raw;
        return stem.replace('_', ' ').trim();
    }

    private static String detectProjection(String name, int w, int h) {
        String low = name.toLowerCase(Locale.US);
        boolean is360 = low.contains("360");
        boolean is180 = low.contains("180") || low.contains("mkx200") || low.contains("fisheye");
        boolean isTb = low.contains("_tb") || low.contains("_ou") || low.contains("3dv") || low.contains("overunder");
        boolean isLr = low.contains("_lr") || low.contains("sbs") || low.contains("3dh");
        if (is360) return isTb ? "vr360_ou" : (isLr ? "vr360_sbs" : "vr360_mono");
        if (is180) return isTb ? "vr180_ou" : "vr180_sbs";
        if (w >= 3840 && h > 0) {
            double ar = (double) w / (double) h;
            if (ar >= 1.92 && ar <= 2.08) return "vr180_sbs";
            if (ar >= 3.2) return "flat_sbs";
        }
        if (isLr) return "flat_sbs";
        return "flat_2d";
    }

    private static String sha1Hex(String s) {
        try {
            MessageDigest md = MessageDigest.getInstance("SHA-1");
            byte[] dig = md.digest(s.getBytes("UTF-8"));
            StringBuilder sb = new StringBuilder(dig.length * 2);
            for (byte b : dig) sb.append(String.format(Locale.US, "%02x", b & 0xff));
            return sb.toString();
        } catch (Exception e) {
            return Integer.toHexString(s.hashCode());
        }
    }
}
