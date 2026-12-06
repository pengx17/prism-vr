package dev.pengx.prismvr;

import android.content.Context;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.media.MediaMetadataRetriever;
import android.net.Uri;
import android.opengl.GLES30;
import android.opengl.GLUtils;
import android.util.Log;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ConcurrentLinkedQueue;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicInteger;

final class PrismImages {
    private static final String TAG = "PrismImages";
    private static final int MAX_UPLOADS_PER_FRAME = 8;
    private static final int MAX_IMAGE_SLOTS = 2048;
    private static volatile Context appContext;

    static void setContext(Context ctx) {
        appContext = ctx != null ? ctx.getApplicationContext() : null;
    }

    private static final AtomicInteger nextId = new AtomicInteger(1);
    private static final AtomicInteger nextGen = new AtomicInteger(1);
    private static final ExecutorService pool = Executors.newFixedThreadPool(6);
    private static final ConcurrentHashMap<Integer, Integer> aliveGen = new ConcurrentHashMap<>();
    private static final ConcurrentHashMap<Integer, Integer> idToTex = new ConcurrentHashMap<>();
    private static final ConcurrentLinkedQueue<Integer> freeIds = new ConcurrentLinkedQueue<>();
    private static final ConcurrentLinkedQueue<Ready> readyQueue = new ConcurrentLinkedQueue<>();
    private static final ConcurrentLinkedQueue<Integer> deleteTexQueue = new ConcurrentLinkedQueue<>();

    private static final class Ready {
        final int id;
        final int gen;
        final Bitmap bmp;
        final int w;
        final int h;
        final boolean ok;

        Ready(int id, int gen, Bitmap bmp, int w, int h, boolean ok) {
            this.id = id;
            this.gen = gen;
            this.bmp = bmp;
            this.w = w;
            this.h = h;
            this.ok = ok;
        }
    }

    static native void nativeImageReady(int id, int glTex, int w, int h, int ok);
    static native void nativeImageQueued();

    private static void enqueueReady(Ready r) {
        readyQueue.add(r);
        try {
            nativeImageQueued();
        } catch (UnsatisfiedLinkError ignored) {
        }
    }

    private static int allocId() {
        Integer reused = freeIds.poll();
        if (reused != null) return reused;
        while (true) {
            int cur = nextId.get();
            if (cur >= MAX_IMAGE_SLOTS) return 0;
            if (nextId.compareAndSet(cur, cur + 1)) return cur;
        }
    }

    private static boolean isCurrent(int id, int gen) {
        Integer cur = aliveGen.get(id);
        return cur != null && cur == gen;
    }

    static int load(String src, int maxPx) {
        if (src == null || src.isEmpty()) return 0;
        final int id = allocId();
        if (id <= 0) return 0;
        final int gen = nextGen.getAndIncrement();
        aliveGen.put(id, gen);
        final int limit = maxPx > 0 ? maxPx : 480;
        pool.execute(() -> {
            if (!isCurrent(id, gen)) return;
            Bitmap bmp = fetchBitmap(src, limit);
            if (!isCurrent(id, gen)) {
                if (bmp != null) bmp.recycle();
                return;
            }
            if (bmp == null) {
                enqueueReady(new Ready(id, gen, null, 0, 0, false));
                return;
            }
            if (bmp.getConfig() != Bitmap.Config.ARGB_8888 || !bmp.isPremultiplied()) {
                Bitmap copy = bmp.copy(Bitmap.Config.ARGB_8888, false);
                bmp.recycle();
                bmp = copy;
            }
            if (bmp == null) {
                enqueueReady(new Ready(id, gen, null, 0, 0, false));
                return;
            }
            enqueueReady(new Ready(id, gen, bmp, bmp.getWidth(), bmp.getHeight(), true));
        });
        return id;
    }

    static void free(int id) {
        Integer prev = aliveGen.remove(id);
        Integer tex = idToTex.remove(id);
        if (tex != null && tex != 0) {
            deleteTexQueue.add(tex);
        }
        if (prev != null && id > 0 && id < MAX_IMAGE_SLOTS) {
            freeIds.add(id);
        }
    }

    static void resetAll() {
        aliveGen.clear();
        freeIds.clear();
        nextId.set(1);
        Ready r;
        while ((r = readyQueue.poll()) != null) {
            if (r.bmp != null) r.bmp.recycle();
        }
        for (Integer tex : idToTex.values()) {
            if (tex != null && tex != 0) deleteTexQueue.add(tex);
        }
        idToTex.clear();
    }

    static boolean pump() {
        boolean any = false;
        Integer del;
        while ((del = deleteTexQueue.poll()) != null) {
            int[] arr = new int[]{del};
            GLES30.glDeleteTextures(1, arr, 0);
        }
        int uploaded = 0;
        while (uploaded < MAX_UPLOADS_PER_FRAME) {
            Ready r = readyQueue.poll();
            if (r == null) break;
            if (!isCurrent(r.id, r.gen)) {
                if (r.bmp != null) r.bmp.recycle();
                continue;
            }
            if (!r.ok || r.bmp == null) {
                nativeImageReady(r.id, 0, 0, 0, 0);
                any = true;
                uploaded++;
                continue;
            }
            int[] texArr = new int[1];
            GLES30.glGenTextures(1, texArr, 0);
            int tex = texArr[0];
            GLES30.glBindTexture(GLES30.GL_TEXTURE_2D, tex);
            GLES30.glTexParameteri(GLES30.GL_TEXTURE_2D, GLES30.GL_TEXTURE_MIN_FILTER, GLES30.GL_LINEAR);
            GLES30.glTexParameteri(GLES30.GL_TEXTURE_2D, GLES30.GL_TEXTURE_MAG_FILTER, GLES30.GL_LINEAR);
            GLES30.glTexParameteri(GLES30.GL_TEXTURE_2D, GLES30.GL_TEXTURE_WRAP_S, GLES30.GL_CLAMP_TO_EDGE);
            GLES30.glTexParameteri(GLES30.GL_TEXTURE_2D, GLES30.GL_TEXTURE_WRAP_T, GLES30.GL_CLAMP_TO_EDGE);
            GLUtils.texImage2D(GLES30.GL_TEXTURE_2D, 0, r.bmp, 0);
            r.bmp.recycle();
            idToTex.put(r.id, tex);
            nativeImageReady(r.id, tex, r.w, r.h, 1);
            any = true;
            uploaded++;
        }
        return any || !readyQueue.isEmpty();
    }

    private static Bitmap fetchBitmap(String src, int maxPx) {
        try {
            if (src.startsWith("local_scrub://")) {
                return fetchLocalScrubFrame(src.substring("local_scrub://".length()), maxPx);
            }
            byte[] data;
            if (src.startsWith("http://") || src.startsWith("https://")) {
                HttpURLConnection conn = (HttpURLConnection) new URL(src).openConnection();
                conn.setConnectTimeout(5000);
                conn.setReadTimeout(20000);
                if (conn.getResponseCode() != 200) {
                    conn.disconnect();
                    return null;
                }
                try (InputStream is = conn.getInputStream();
                     ByteArrayOutputStream bos = new ByteArrayOutputStream()) {
                    byte[] buf = new byte[16384];
                    int n;
                    while ((n = is.read(buf)) > 0) bos.write(buf, 0, n);
                    data = bos.toByteArray();
                } finally {
                    conn.disconnect();
                }
            } else {
                String filePath = src.startsWith("file://") ? src.substring(7) : src;
                BitmapFactory.Options bounds = new BitmapFactory.Options();
                bounds.inJustDecodeBounds = true;
                BitmapFactory.decodeFile(filePath, bounds);
                BitmapFactory.Options opts = new BitmapFactory.Options();
                opts.inSampleSize = computeSampleSize(bounds.outWidth, bounds.outHeight, maxPx);
                opts.inPreferredConfig = Bitmap.Config.ARGB_8888;
                return BitmapFactory.decodeFile(filePath, opts);
            }
            if (data.length == 0) return null;
            BitmapFactory.Options bounds = new BitmapFactory.Options();
            bounds.inJustDecodeBounds = true;
            BitmapFactory.decodeByteArray(data, 0, data.length, bounds);
            BitmapFactory.Options opts = new BitmapFactory.Options();
            opts.inSampleSize = computeSampleSize(bounds.outWidth, bounds.outHeight, maxPx);
            opts.inPreferredConfig = Bitmap.Config.ARGB_8888;
            return BitmapFactory.decodeByteArray(data, 0, data.length, opts);
        } catch (Throwable t) {
            Log.w(TAG, "fetchBitmap failed: " + src + " -> " + t.getMessage());
            return null;
        }
    }

    private static Bitmap fetchLocalScrubFrame(String payload, int maxPx) {
        int sep = payload.lastIndexOf("|t=");
        if (sep <= 0 || appContext == null) return null;
        String uriStr = payload.substring(0, sep);
        double sec = 0.0;
        try {
            sec = Double.parseDouble(payload.substring(sep + 3));
        } catch (NumberFormatException ignored) {
        }
        MediaMetadataRetriever mmr = new MediaMetadataRetriever();
        try {
            mmr.setDataSource(appContext, Uri.parse(uriStr));
            long us = Math.max(0L, Math.round(sec * 1_000_000.0));
            Bitmap raw = mmr.getFrameAtTime(us, MediaMetadataRetriever.OPTION_CLOSEST_SYNC);
            if (raw == null) return null;
            int w = raw.getWidth();
            int h = raw.getHeight();
            int targetW = maxPx > 0 ? Math.min(w, maxPx) : Math.min(w, 320);
            if (w > targetW && h > 0) {
                int targetH = Math.max(2, (int) Math.round((double) h * targetW / w));
                Bitmap scaled = Bitmap.createScaledBitmap(raw, targetW, targetH, true);
                if (scaled != raw) raw.recycle();
                return scaled;
            }
            return raw;
        } catch (Throwable t) {
            return null;
        } finally {
            try {
                mmr.release();
            } catch (Throwable ignored) {
            }
        }
    }

    private static int computeSampleSize(int w, int h, int maxPx) {
        int s = 1;
        if (maxPx <= 0 || w <= 0 || h <= 0) return 1;
        while ((w / (s * 2)) >= maxPx || (h / (s * 2)) >= maxPx) {
            s *= 2;
        }
        return s;
    }
}
