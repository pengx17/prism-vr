package dev.pengx.prismvr;

import android.content.Context;
import android.content.SharedPreferences;
import android.util.Log;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.HttpURLConnection;
import java.net.InetAddress;
import java.net.URL;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

public class MediaApiClient {
    private static final String TAG = "PrismApi";
    private static final String PREFS_NAME = "prism_server_prefs";
    private static final String KEY_LAST_URL = "last_server_url";

    public static class RootInfo {
        public String id;
        public String label;
        public int videoCount;
    }

    public static class MediaEntry {
        public String rootId = "";
        public String name = "";
        public String relPath = "";
        public boolean isDir;
        public long size;
        public long mtime;
        public int width;
        public int height;
        public double durationSec;
        public String projection = "flat_2d";
        public long progressMs;
        public String thumbUrl = "";
        public String mediaUrl = "";
        public int parts = 1;
        public int videoCount;
        public boolean hasSub;
        public List<String> partPaths = new ArrayList<>();
        public List<String> partMediaUrls = new ArrayList<>();
        public List<Double> partDurations = new ArrayList<>();
    }

    public static class PingResult {
        public String serverName;
        public String serverUrl;
        public String connMethod;
        public int pingMs;
        public List<RootInfo> roots = new ArrayList<>();
    }

    public static class ListResult {
        public String root;
        public String path;
        public List<MediaEntry> entries = new ArrayList<>();
    }

    public interface Callback<T> {
        void onResult(T value, String error);
    }

    private volatile String baseUrl = "";
    private SharedPreferences prefs;
    private final ExecutorService ioPool = Executors.newFixedThreadPool(4);

    public void init(Context ctx) {
        if (ctx != null) {
            prefs = ctx.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
            String saved = prefs.getString(KEY_LAST_URL, "");
            if (saved != null && !saved.isEmpty()) {
                baseUrl = saved;
            }
        }
    }

    public String getBaseUrl() {
        return baseUrl;
    }

    private void saveBaseUrl(String url) {
        baseUrl = url;
        if (prefs != null && url != null && !url.isEmpty()) {
            prefs.edit().putString(KEY_LAST_URL, url).apply();
        }
    }

    public String resolveUrl(String path) {
        if (path == null || path.isEmpty()) return "";
        if (path.startsWith("http://") || path.startsWith("https://")
                || path.startsWith("content://") || path.startsWith("file://")) {
            return path;
        }
        if (path.startsWith("/api/")) return baseUrl + path;
        return path;
    }

    public void connectAndPing(Callback<PingResult> cb) {
        connectAndPing(false, cb);
    }

    public void connectAndPing(boolean forceDiscover, Callback<PingResult> cb) {
        ioPool.execute(() -> {
            String cached = baseUrl;
            if (!forceDiscover && cached != null && !cached.isEmpty()) {
                try {
                    PingResult pr = doPing(cached, "cached");
                    cb.onResult(pr, null);
                    return;
                } catch (Exception firstErr) {
                    Log.w(TAG, "Cached host ping failed, trying UDP discovery: " + firstErr.getMessage());
                }
            }
            String discovered = discoverLanServer();
            if (discovered != null) {
                try {
                    PingResult pr = doPing(discovered, "udp");
                    saveBaseUrl(discovered);
                    cb.onResult(pr, null);
                    return;
                } catch (Exception e2) {
                    cb.onResult(null, "Connection failed: " + e2.getMessage());
                    return;
                }
            }
            if (forceDiscover && cached != null && !cached.isEmpty()) {
                try {
                    PingResult pr = doPing(cached, "cached");
                    cb.onResult(pr, null);
                    return;
                } catch (Exception ignored) {
                }
            }
            cb.onResult(null, "ERR_SERVER_NOT_FOUND");
        });
    }

    public void listFolder(String rootId, String relPath, boolean flatMode, Callback<ListResult> cb) {
        ioPool.execute(() -> {
            try {
                String q = "/api/list?root=" + URLEncoder.encode(rootId, "UTF-8")
                        + "&path=" + URLEncoder.encode(relPath == null ? "" : relPath, "UTF-8")
                        + "&mode=" + (flatMode ? "flat" : "folder");
                byte[] data = httpGetBytes(baseUrl + q, 8000);
                JSONObject obj = new JSONObject(new String(data, StandardCharsets.UTF_8));
                ListResult lr = new ListResult();
                lr.root = obj.optString("root", rootId);
                lr.path = obj.optString("path", "");
                parseEntries(obj.optJSONArray("entries"), lr.root, lr.entries);
                cb.onResult(lr, null);
            } catch (Exception e) {
                cb.onResult(null, "读取目录失败: " + e.getMessage());
            }
        });
    }

    public void fetchRecent(int limit, Callback<List<MediaEntry>> cb) {
        ioPool.execute(() -> {
            try {
                byte[] data = httpGetBytes(baseUrl + "/api/recent?limit=" + limit, 4000);
                JSONObject obj = new JSONObject(new String(data, StandardCharsets.UTF_8));
                List<MediaEntry> out = new ArrayList<>();
                parseEntries(obj.optJSONArray("entries"), "", out);
                cb.onResult(out, null);
            } catch (Exception e) {
                cb.onResult(null, e.getMessage());
            }
        });
    }

    public void saveProgress(String rootId, String relPath, long progressMs, long durationMs, String projection) {
        ioPool.execute(() -> {
            try {
                JSONObject body = new JSONObject();
                body.put("root", rootId);
                body.put("path", relPath);
                body.put("progressMs", progressMs);
                body.put("durationMs", durationMs);
                if (projection != null && !projection.isEmpty()) body.put("projection", projection);
                byte[] payload = body.toString().getBytes(StandardCharsets.UTF_8);

                HttpURLConnection conn = (HttpURLConnection) new URL(baseUrl + "/api/progress").openConnection();
                conn.setRequestMethod("POST");
                conn.setConnectTimeout(3000);
                conn.setReadTimeout(3000);
                conn.setDoOutput(true);
                conn.setRequestProperty("Content-Type", "application/json");
                try (OutputStream os = conn.getOutputStream()) {
                    os.write(payload);
                }
                conn.getResponseCode();
                conn.disconnect();
            } catch (Exception ignored) {
            }
        });
    }

    private void parseEntries(JSONArray arr, String fallbackRoot, List<MediaEntry> out) {
        if (arr == null) return;
        for (int i = 0; i < arr.length(); i++) {
            JSONObject e = arr.optJSONObject(i);
            if (e == null) continue;
            MediaEntry me = new MediaEntry();
            me.rootId = e.optString("rootId", fallbackRoot);
            me.name = e.optString("name", "");
            me.relPath = e.optString("relPath", "");
            me.isDir = e.optBoolean("isDir", false);
            me.size = e.optLong("size", 0);
            me.mtime = e.optLong("mtime", 0);
            me.width = e.optInt("width", 0);
            me.height = e.optInt("height", 0);
            me.durationSec = e.optDouble("durationSec", 0.0);
            me.projection = e.optString("projection", "flat_2d");
            me.progressMs = e.optLong("progressMs", 0);
            me.thumbUrl = e.optString("thumbUrl", "");
            me.mediaUrl = e.optString("mediaUrl", "");
            me.parts = Math.max(1, e.optInt("parts", 1));
            me.videoCount = e.optInt("videoCount", 0);
            me.hasSub = e.optBoolean("hasSub", false);
            JSONArray pPaths = e.optJSONArray("partPaths");
            if (pPaths != null) {
                for (int k = 0; k < pPaths.length(); k++) me.partPaths.add(pPaths.optString(k, ""));
            }
            JSONArray pUrls = e.optJSONArray("partMediaUrls");
            if (pUrls != null) {
                for (int k = 0; k < pUrls.length(); k++) me.partMediaUrls.add(pUrls.optString(k, ""));
            }
            JSONArray pDurs = e.optJSONArray("partDurations");
            if (pDurs != null) {
                for (int k = 0; k < pDurs.length(); k++) me.partDurations.add(pDurs.optDouble(k, 0.0));
            }
            out.add(me);
        }
    }

    private PingResult doPing(String hostUrl, String method) throws Exception {
        long t0 = System.nanoTime();
        byte[] data = httpGetBytes(hostUrl + "/api/ping", 3000);
        int rttMs = (int) Math.max(1L, (System.nanoTime() - t0) / 1_000_000L);
        JSONObject obj = new JSONObject(new String(data, StandardCharsets.UTF_8));
        PingResult pr = new PingResult();
        pr.serverName = obj.optString("name", "PC");
        pr.serverUrl = hostUrl;
        pr.connMethod = method;
        pr.pingMs = rttMs;
        JSONArray arr = obj.optJSONArray("roots");
        if (arr != null) {
            for (int i = 0; i < arr.length(); i++) {
                JSONObject r = arr.getJSONObject(i);
                RootInfo ri = new RootInfo();
                ri.id = r.optString("id");
                ri.label = r.optString("label", ri.id);
                ri.videoCount = r.optInt("videoCount", 0);
                pr.roots.add(ri);
            }
        }
        return pr;
    }

    private String discoverLanServer() {
        try (DatagramSocket sock = new DatagramSocket()) {
            sock.setBroadcast(true);
            sock.setSoTimeout(1500);
            byte[] probe = "PRISMVR_DISCOVER".getBytes(StandardCharsets.UTF_8);
            DatagramPacket pkt = new DatagramPacket(probe, probe.length, InetAddress.getByName("255.255.255.255"), 13399);
            sock.send(pkt);
            byte[] buf = new byte[512];
            DatagramPacket resp = new DatagramPacket(buf, buf.length);
            sock.receive(resp);
            JSONObject obj = new JSONObject(new String(resp.getData(), 0, resp.getLength(), StandardCharsets.UTF_8));
            if ("prismvr".equals(obj.optString("app"))) {
                int port = obj.optInt("port", 1339);
                return "http://" + resp.getAddress().getHostAddress() + ":" + port;
            }
        } catch (Exception ignored) {
        }
        return null;
    }

    private byte[] httpGetBytes(String urlStr, int timeoutMs) throws Exception {
        HttpURLConnection conn = (HttpURLConnection) new URL(urlStr).openConnection();
        conn.setConnectTimeout(timeoutMs);
        conn.setReadTimeout(timeoutMs);
        conn.setRequestMethod("GET");
        int code = conn.getResponseCode();
        if (code < 200 || code >= 300) {
            conn.disconnect();
            throw new Exception("HTTP " + code);
        }
        try (InputStream is = conn.getInputStream(); ByteArrayOutputStream bos = new ByteArrayOutputStream()) {
            byte[] buf = new byte[16384];
            int n;
            while ((n = is.read(buf)) != -1) {
                bos.write(buf, 0, n);
            }
            return bos.toByteArray();
        } finally {
            conn.disconnect();
        }
    }

    public void shutdown() {
        ioPool.shutdownNow();
    }
}
