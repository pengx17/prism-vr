package dev.pengx.prismvr;

import android.util.Base64;
import android.util.Xml;

import org.xmlpull.v1.XmlPullParser;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.io.StringReader;
import java.net.HttpURLConnection;
import java.net.URI;
import java.net.URL;
import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;

public final class WebDavClient {
    private static final String PROPFIND_BODY = "<?xml version=\"1.0\" encoding=\"utf-8\"?>"
            + "<d:propfind xmlns:d=\"DAV:\"><d:prop>"
            + "<d:resourcetype/><d:getcontentlength/><d:getlastmodified/>"
            + "</d:prop></d:propfind>";

    public static String basicAuthHeader(NetworkSource src) {
        if (src == null || (src.username.isEmpty() && src.password.isEmpty())) return null;
        String raw = src.username + ":" + src.password;
        return "Basic " + Base64.encodeToString(raw.getBytes(StandardCharsets.UTF_8), Base64.NO_WRAP);
    }

    public static List<MediaApiClient.MediaEntry> list(NetworkSource src, String relPath) throws Exception {
        String baseUrl = src.host;
        if (!baseUrl.endsWith("/")) baseUrl += "/";
        String targetUrl = baseUrl;
        if (relPath != null && !relPath.isEmpty()) {
            String clean = relPath.startsWith("/") ? relPath.substring(1) : relPath;
            targetUrl = baseUrl + clean;
            if (!targetUrl.endsWith("/")) targetUrl += "/";
        }

        HttpURLConnection conn = (HttpURLConnection) new URL(targetUrl).openConnection();
        conn.setRequestMethod("PROPFIND");
        conn.setConnectTimeout(8000);
        conn.setReadTimeout(12000);
        conn.setDoOutput(true);
        conn.setRequestProperty("Depth", "1");
        conn.setRequestProperty("Content-Type", "application/xml; charset=utf-8");
        String auth = basicAuthHeader(src);
        if (auth != null) conn.setRequestProperty("Authorization", auth);
        try (OutputStream os = conn.getOutputStream()) {
            os.write(PROPFIND_BODY.getBytes(StandardCharsets.UTF_8));
        }
        int code = conn.getResponseCode();
        String xml = readAll(code >= 200 && code < 300 ? conn.getInputStream() : conn.getErrorStream());
        conn.disconnect();
        if (code >= 300) throw new RuntimeException("WebDAV HTTP " + code);

        URI baseUri = URI.create(baseUrl);
        URI targetUri = URI.create(targetUrl);
        String targetNormPath = normalizePath(targetUri.getPath());
        String baseNormPath = normalizePath(baseUri.getPath());

        List<MediaApiClient.MediaEntry> dirs = new ArrayList<>();
        List<MediaApiClient.MediaEntry> files = new ArrayList<>();

        XmlPullParser p = Xml.newPullParser();
        p.setFeature(XmlPullParser.FEATURE_PROCESS_NAMESPACES, false);
        p.setInput(new StringReader(xml));

        String href = "";
        boolean isCol = false;
        long size = 0L;
        String tag = "";
        boolean inResp = false;
        int ev = p.getEventType();
        while (ev != XmlPullParser.END_DOCUMENT) {
            if (ev == XmlPullParser.START_TAG) {
                tag = localName(p.getName());
                if ("response".equalsIgnoreCase(tag)) {
                    inResp = true;
                    href = "";
                    isCol = false;
                    size = 0L;
                } else if (inResp && "collection".equalsIgnoreCase(tag)) {
                    isCol = true;
                }
            } else if (ev == XmlPullParser.TEXT && inResp) {
                String txt = p.getText() != null ? p.getText().trim() : "";
                if (!txt.isEmpty()) {
                    if ("href".equalsIgnoreCase(tag)) {
                        href = txt;
                    } else if ("getcontentlength".equalsIgnoreCase(tag)) {
                        try { size = Long.parseLong(txt); } catch (Exception ignored) {}
                    }
                }
            } else if (ev == XmlPullParser.END_TAG) {
                String endTag = localName(p.getName());
                if ("response".equalsIgnoreCase(endTag) && inResp) {
                    inResp = false;
                    if (!href.isEmpty()) {
                        URI itemUri = targetUri.resolve(href);
                        String itemNormPath = normalizePath(itemUri.getPath());
                        if (!itemNormPath.equals(targetNormPath)) {
                            boolean dir = isCol || href.endsWith("/");
                            String rel = itemNormPath;
                            if (rel.startsWith(baseNormPath)) {
                                rel = rel.substring(baseNormPath.length());
                            }
                            while (rel.startsWith("/")) rel = rel.substring(1);
                            while (rel.endsWith("/")) rel = rel.substring(0, rel.length() - 1);
                            String decodedName = decodeSegment(lastSegment(rel));
                            if (!decodedName.isEmpty() && !decodedName.startsWith(".")) {
                                if (dir) {
                                    MediaApiClient.MediaEntry e = new MediaApiClient.MediaEntry();
                                    e.rootId = src.id;
                                    e.isDir = true;
                                    e.name = decodedName;
                                    e.relPath = rel;
                                    dirs.add(e);
                                } else if (NetworkSource.isVideoName(decodedName)) {
                                    MediaApiClient.MediaEntry e = new MediaApiClient.MediaEntry();
                                    e.rootId = src.id;
                                    e.isDir = false;
                                    e.name = stripExt(decodedName);
                                    e.relPath = rel;
                                    e.size = size;
                                    e.mediaUrl = itemUri.toString();
                                    e.projection = NetworkSource.guessProjectionFromName(decodedName);
                                    e.parts = 1;
                                    files.add(e);
                                }
                            }
                        }
                    }
                }
                tag = "";
            }
            ev = p.next();
        }
        List<MediaApiClient.MediaEntry> out = new ArrayList<>(dirs.size() + files.size());
        out.addAll(dirs);
        out.addAll(files);
        return out;
    }

    private static String normalizePath(String p) {
        if (p == null || p.isEmpty()) return "/";
        while (p.endsWith("/") && p.length() > 1) p = p.substring(0, p.length() - 1);
        return p;
    }

    private static String lastSegment(String rel) {
        int i = rel.lastIndexOf('/');
        return i >= 0 ? rel.substring(i + 1) : rel;
    }

    private static String decodeSegment(String seg) {
        try {
            return URLDecoder.decode(seg.replace("+", "%2B"), "UTF-8");
        } catch (Exception e) {
            return seg;
        }
    }

    private static String stripExt(String n) {
        int i = n.lastIndexOf('.');
        return i > 0 ? n.substring(0, i) : n;
    }

    private static String localName(String n) {
        if (n == null) return "";
        int i = n.indexOf(':');
        return i >= 0 ? n.substring(i + 1) : n;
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
