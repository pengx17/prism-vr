package dev.pengx.prismvr;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;

public final class JellyfinClient {
    private static final String AUTH_HEADER =
            "MediaBrowser Client=\"PrismVR\", Device=\"Meta Quest 3\", DeviceId=\"prismvr-quest3\", Version=\"0.3.0\"";

    public static void ensureAuth(NetworkSource src) throws Exception {
        String base = trimSlash(src.host);
        if (src.apiKey != null && !src.apiKey.isEmpty() && src.userId != null && !src.userId.isEmpty()) {
            return;
        }
        if (src.apiKey != null && !src.apiKey.isEmpty() && (src.userId == null || src.userId.isEmpty())) {
            String resp = request("GET", base + "/Users", null, src.apiKey);
            JSONArray users = new JSONArray(resp);
            if (users.length() > 0) {
                src.userId = users.getJSONObject(0).optString("Id", "");
            }
            return;
        }
        if (src.username != null && !src.username.isEmpty()) {
            JSONObject body = new JSONObject();
            body.put("Username", src.username);
            body.put("Pw", src.password != null ? src.password : "");
            String resp = request("POST", base + "/Users/AuthenticateByName", body.toString(), null);
            JSONObject obj = new JSONObject(resp);
            src.apiKey = obj.optString("AccessToken", "");
            JSONObject u = obj.optJSONObject("User");
            if (u != null) src.userId = u.optString("Id", "");
        }
    }

    public static List<MediaApiClient.MediaEntry> list(NetworkSource src, String parentId) throws Exception {
        ensureAuth(src);
        String base = trimSlash(src.host);
        if (src.apiKey == null || src.apiKey.isEmpty() || src.userId == null || src.userId.isEmpty()) {
            throw new RuntimeException("Jellyfin/Emby authentication required");
        }
        String url;
        if (parentId == null || parentId.isEmpty()) {
            url = base + "/Users/" + enc(src.userId) + "/Views";
        } else {
            url = base + "/Users/" + enc(src.userId) + "/Items?ParentId=" + enc(parentId)
                    + "&Fields=Path,MediaSources,RunTimeTicks,Width,Height&SortBy=IsFolder,SortName&SortOrder=Ascending";
        }
        String resp = request("GET", url, null, src.apiKey);
        JSONObject obj = new JSONObject(resp);
        JSONArray items = obj.optJSONArray("Items");
        List<MediaApiClient.MediaEntry> out = new ArrayList<>();
        if (items == null) return out;

        for (int i = 0; i < items.length(); i++) {
            JSONObject it = items.optJSONObject(i);
            if (it == null) continue;
            String id = it.optString("Id", "");
            String name = it.optString("Name", "");
            String type = it.optString("Type", "");
            boolean isFolder = it.optBoolean("IsFolder", false)
                    || "CollectionFolder".equalsIgnoreCase(type)
                    || "Folder".equalsIgnoreCase(type)
                    || "Series".equalsIgnoreCase(type)
                    || "Season".equalsIgnoreCase(type);

            MediaApiClient.MediaEntry e = new MediaApiClient.MediaEntry();
            e.rootId = src.id;
            e.name = name;
            e.relPath = id;
            e.isDir = isFolder;
            e.thumbUrl = base + "/Items/" + enc(id) + "/Images/Primary?maxWidth=480&api_key=" + enc(src.apiKey);
            if (!isFolder) {
                if (!"Movie".equalsIgnoreCase(type) && !"Video".equalsIgnoreCase(type) && !"Episode".equalsIgnoreCase(type) && !"MusicVideo".equalsIgnoreCase(type)) {
                    continue;
                }
                e.parts = 1;
                e.width = it.optInt("Width", 0);
                e.height = it.optInt("Height", 0);
                long ticks = it.optLong("RunTimeTicks", 0L);
                if (ticks > 0L) e.durationSec = ticks / 10_000_000.0;
                JSONArray sources = it.optJSONArray("MediaSources");
                if (sources != null && sources.length() > 0) {
                    JSONObject ms = sources.optJSONObject(0);
                    if (ms != null) e.size = ms.optLong("Size", 0L);
                }
                String pathHint = it.optString("Path", name);
                e.projection = NetworkSource.guessProjectionFromName(pathHint + " " + name);
                e.mediaUrl = base + "/Videos/" + enc(id) + "/stream?static=true&api_key=" + enc(src.apiKey);
            }
            out.add(e);
        }
        return out;
    }

    private static String request(String method, String urlStr, String body, String token) throws Exception {
        HttpURLConnection conn = (HttpURLConnection) new URL(urlStr).openConnection();
        conn.setRequestMethod(method);
        conn.setConnectTimeout(8000);
        conn.setReadTimeout(12000);
        String auth = AUTH_HEADER;
        if (token != null && !token.isEmpty()) {
            auth += ", Token=\"" + token + "\"";
            conn.setRequestProperty("X-Emby-Token", token);
        }
        conn.setRequestProperty("X-Emby-Authorization", auth);
        if (body != null) {
            conn.setDoOutput(true);
            conn.setRequestProperty("Content-Type", "application/json; charset=utf-8");
            try (OutputStream os = conn.getOutputStream()) {
                os.write(body.getBytes(StandardCharsets.UTF_8));
            }
        }
        int code = conn.getResponseCode();
        String resp = readAll(code >= 200 && code < 300 ? conn.getInputStream() : conn.getErrorStream());
        conn.disconnect();
        if (code >= 300) throw new RuntimeException("Jellyfin HTTP " + code);
        return resp;
    }

    private static String trimSlash(String s) {
        if (s == null) return "";
        while (s.endsWith("/")) s = s.substring(0, s.length() - 1);
        return s;
    }

    private static String enc(String s) {
        try {
            return URLEncoder.encode(s != null ? s : "", "UTF-8");
        } catch (Exception e) {
            return "";
        }
    }

    private static String readAll(InputStream in) throws Exception {
        if (in == null) return "";
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        byte[] buf = new byte[8192];
        int n;
        while ((n = in.read(buf)) > 0) out.write(buf, 0, n);
        return out.toString("UTF-8");
    }
}
