package dev.pengx.prismvr;

import android.content.Context;
import android.content.SharedPreferences;
import android.util.Log;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

public final class NetworkSourceManager {
    private static final String TAG = "PrismNet";
    private static final String PREF_NAME = "prism_net_sources";
    private static final String KEY_SAVED = "saved_json";

    public interface Callback<T> {
        void onDone(T result, String error);
    }

    private final Context appCtx;
    private final SharedPreferences prefs;
    private final ExecutorService pool = Executors.newCachedThreadPool();
    private final SmbHttpBridge smbBridge;

    private final Map<String, NetworkSource> savedSources = new LinkedHashMap<>();
    private final Map<String, NetworkSource> dlnaSources = new LinkedHashMap<>();

    public NetworkSourceManager(Context ctx) {
        this.appCtx = ctx.getApplicationContext();
        this.prefs = appCtx.getSharedPreferences(PREF_NAME, Context.MODE_PRIVATE);
        this.smbBridge = new SmbHttpBridge(this::findSource);
        loadSaved();
    }

    public void shutdown() {
        smbBridge.stop();
    }

    private synchronized void loadSaved() {
        savedSources.clear();
        String raw = prefs.getString(KEY_SAVED, "");
        if (raw == null || raw.isEmpty()) return;
        try {
            JSONArray arr = new JSONArray(raw);
            for (int i = 0; i < arr.length(); i++) {
                JSONObject o = arr.optJSONObject(i);
                if (o == null) continue;
                NetworkSource s = NetworkSource.fromJson(o);
                if (!s.id.isEmpty() && !s.host.isEmpty()) {
                    savedSources.put(s.id, s);
                }
            }
        } catch (Exception e) {
            Log.w(TAG, "loadSaved err: " + e.getMessage());
        }
    }

    private synchronized void persistSaved() {
        JSONArray arr = new JSONArray();
        for (NetworkSource s : savedSources.values()) {
            arr.put(s.toJson());
        }
        prefs.edit().putString(KEY_SAVED, arr.toString()).apply();
    }

    public synchronized void addOrReplace(NetworkSource src) {
        if (src == null || src.host == null || src.host.isEmpty()) return;
        if (src.id == null || src.id.isEmpty()) {
            src.id = "net_" + src.kind + "_" + (System.currentTimeMillis() % 1000000L);
        }
        savedSources.put(src.id, src);
        persistSaved();
    }

    public synchronized void replaceSyncedFromPc(List<NetworkSource> synced) {
        List<String> toRemove = new ArrayList<>();
        for (Map.Entry<String, NetworkSource> e : savedSources.entrySet()) {
            if (e.getKey().startsWith("net_")) {
                toRemove.add(e.getKey());
            }
        }
        for (String k : toRemove) savedSources.remove(k);
        if (synced != null) {
            for (NetworkSource s : synced) {
                if (!s.id.isEmpty() && !s.host.isEmpty()) {
                    savedSources.put(s.id, s);
                }
            }
        }
        persistSaved();
    }

    public synchronized boolean isNetworkRoot(String rootId) {
        if (rootId == null || rootId.isEmpty()) return false;
        return savedSources.containsKey(rootId) || dlnaSources.containsKey(rootId);
    }

    public synchronized NetworkSource findSource(String rootId) {
        if (rootId == null) return null;
        NetworkSource s = savedSources.get(rootId);
        if (s != null) return s;
        return dlnaSources.get(rootId);
    }

    public synchronized List<MediaApiClient.RootInfo> buildRootTabs() {
        List<MediaApiClient.RootInfo> out = new ArrayList<>();
        for (NetworkSource s : savedSources.values()) {
            MediaApiClient.RootInfo r = new MediaApiClient.RootInfo();
            r.id = s.id;
            r.label = "[" + s.kind.toUpperCase() + "] " + s.label;
            r.videoCount = 0;
            out.add(r);
        }
        for (NetworkSource s : dlnaSources.values()) {
            MediaApiClient.RootInfo r = new MediaApiClient.RootInfo();
            r.id = s.id;
            r.label = "[DLNA] " + s.label;
            r.videoCount = 0;
            out.add(r);
        }
        return out;
    }

    public synchronized int getTotalCount() {
        return savedSources.size() + dlnaSources.size();
    }

    public synchronized int getDlnaCount() {
        return dlnaSources.size();
    }

    public Map<String, String> authHeadersForRoot(String rootId) {
        NetworkSource src = findSource(rootId);
        if (src == null) return Collections.emptyMap();
        Map<String, String> hdrs = new HashMap<>();
        if ("webdav".equals(src.kind)) {
            String auth = WebDavClient.basicAuthHeader(src);
            if (auth != null) hdrs.put("Authorization", auth);
        } else if (("jellyfin".equals(src.kind) || "emby".equals(src.kind)) && src.apiKey != null && !src.apiKey.isEmpty()) {
            hdrs.put("X-Emby-Token", src.apiKey);
        }
        return hdrs;
    }

    public void syncFromPcServer(String baseUrl, Runnable onUpdated) {
        if (baseUrl == null || baseUrl.isEmpty()) return;
        pool.execute(() -> {
            try {
                HttpURLConnection conn = (HttpURLConnection) new URL(baseUrl + "/api/network-sources").openConnection();
                conn.setConnectTimeout(5000);
                conn.setReadTimeout(6000);
                if (conn.getResponseCode() == 200) {
                    BufferedReader br = new BufferedReader(new InputStreamReader(conn.getInputStream(), StandardCharsets.UTF_8));
                    StringBuilder sb = new StringBuilder();
                    String line;
                    while ((line = br.readLine()) != null) sb.append(line);
                    br.close();
                    JSONObject obj = new JSONObject(sb.toString());
                    JSONArray arr = obj.optJSONArray("sources");
                    List<NetworkSource> synced = new ArrayList<>();
                    if (arr != null) {
                        for (int i = 0; i < arr.length(); i++) {
                            JSONObject o = arr.optJSONObject(i);
                            if (o != null) synced.add(NetworkSource.fromJson(o));
                        }
                    }
                    replaceSyncedFromPc(synced);
                    if (onUpdated != null) onUpdated.run();
                }
                conn.disconnect();
            } catch (Exception e) {
                Log.d(TAG, "PC net-sources sync skipped: " + e.getMessage());
            }
        });
    }

    public void discoverDlna(Runnable onUpdated) {
        pool.execute(() -> {
            List<NetworkSource> found = DlnaClient.discover(appCtx, 2200);
            synchronized (this) {
                dlnaSources.clear();
                for (NetworkSource s : found) {
                    dlnaSources.put(s.id, s);
                }
            }
            Log.i(TAG, "DLNA scan found " + found.size() + " media server(s)");
            if (onUpdated != null) onUpdated.run();
        });
    }

    public void listDirectory(String rootId, String relPath, Callback<List<MediaApiClient.MediaEntry>> cb) {
        NetworkSource src = findSource(rootId);
        if (src == null) {
            cb.onDone(Collections.emptyList(), "Network source not found");
            return;
        }
        pool.execute(() -> {
            try {
                List<MediaApiClient.MediaEntry> list;
                switch (src.kind) {
                    case "dlna":
                        list = DlnaClient.browse(src, relPath);
                        break;
                    case "webdav":
                        list = WebDavClient.list(src, relPath);
                        break;
                    case "jellyfin":
                    case "emby":
                        list = JellyfinClient.list(src, relPath);
                        break;
                    case "smb":
                        list = smbBridge.list(src, relPath);
                        break;
                    default:
                        throw new RuntimeException("Unsupported protocol: " + src.kind);
                }
                cb.onDone(list, null);
            } catch (Exception e) {
                Log.w(TAG, "listDirectory [" + src.kind + "] err: " + e.getMessage());
                cb.onDone(Collections.emptyList(), e.getMessage() != null ? e.getMessage() : "Connection failed");
            }
        });
    }
}
