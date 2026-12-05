package dev.pengx.prismvr;

import android.content.Context;
import android.net.wifi.WifiManager;
import android.util.Log;
import android.util.Xml;

import org.xmlpull.v1.XmlPullParser;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.io.StringReader;
import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.HttpURLConnection;
import java.net.InetAddress;
import java.net.SocketTimeoutException;
import java.net.URI;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

public final class DlnaClient {
    private static final String TAG = "PrismDLNA";
    private static final String ST_CONTENT_DIR = "urn:schemas-upnp-org:service:ContentDirectory:1";

    public static List<NetworkSource> discover(Context ctx, int timeoutMs) {
        Map<String, NetworkSource> found = new LinkedHashMap<>();
        WifiManager.MulticastLock lock = null;
        try {
            WifiManager wm = (WifiManager) ctx.getApplicationContext().getSystemService(Context.WIFI_SERVICE);
            if (wm != null) {
                lock = wm.createMulticastLock("prismvr-dlna");
                lock.setReferenceCounted(false);
                lock.acquire();
            }
            String msearch = "M-SEARCH * HTTP/1.1\r\n"
                    + "HOST: 239.255.255.250:1900\r\n"
                    + "MAN: \"ssdp:discover\"\r\n"
                    + "MX: 2\r\n"
                    + "ST: " + ST_CONTENT_DIR + "\r\n\r\n";
            byte[] req = msearch.getBytes(StandardCharsets.UTF_8);
            try (DatagramSocket sock = new DatagramSocket()) {
                sock.setSoTimeout(350);
                InetAddress group = InetAddress.getByName("239.255.255.250");
                sock.send(new DatagramPacket(req, req.length, group, 1900));
                sock.send(new DatagramPacket(req, req.length, group, 1900));

                long deadline = System.currentTimeMillis() + Math.max(800, timeoutMs);
                byte[] buf = new byte[4096];
                while (System.currentTimeMillis() < deadline) {
                    DatagramPacket pkt = new DatagramPacket(buf, buf.length);
                    try {
                        sock.receive(pkt);
                    } catch (SocketTimeoutException e) {
                        continue;
                    }
                    String resp = new String(pkt.getData(), 0, pkt.getLength(), StandardCharsets.UTF_8);
                    String loc = extractHeader(resp, "LOCATION");
                    if (loc == null || loc.isEmpty() || found.containsKey(loc)) continue;
                    NetworkSource src = parseDeviceXml(loc);
                    if (src != null) {
                        found.put(loc, src);
                    }
                }
            }
        } catch (Exception e) {
            Log.w(TAG, "DLNA discover err: " + e.getMessage());
        } finally {
            if (lock != null && lock.isHeld()) {
                try { lock.release(); } catch (Exception ignored) {}
            }
        }
        return new ArrayList<>(found.values());
    }

    private static String extractHeader(String resp, String key) {
        String[] lines = resp.split("\r?\n");
        String prefix = key.toLowerCase() + ":";
        for (String line : lines) {
            if (line.toLowerCase().startsWith(prefix)) {
                return line.substring(prefix.length()).trim();
            }
        }
        return null;
    }

    private static NetworkSource parseDeviceXml(String locationUrl) {
        try {
            String xml = httpGetText(locationUrl, 3000);
            if (xml == null || xml.isEmpty()) return null;

            XmlPullParser p = Xml.newPullParser();
            p.setFeature(XmlPullParser.FEATURE_PROCESS_NAMESPACES, false);
            p.setInput(new StringReader(xml));

            String friendlyName = "";
            String curServiceType = "";
            String controlUrl = "";
            String tag = "";
            int ev = p.getEventType();
            while (ev != XmlPullParser.END_DOCUMENT) {
                if (ev == XmlPullParser.START_TAG) {
                    tag = localName(p.getName());
                } else if (ev == XmlPullParser.TEXT) {
                    String txt = p.getText() != null ? p.getText().trim() : "";
                    if (!txt.isEmpty()) {
                        if ("friendlyName".equalsIgnoreCase(tag) && friendlyName.isEmpty()) {
                            friendlyName = txt;
                        } else if ("serviceType".equalsIgnoreCase(tag)) {
                            curServiceType = txt;
                        } else if ("controlURL".equalsIgnoreCase(tag) && curServiceType.contains("ContentDirectory")) {
                            controlUrl = txt;
                        }
                    }
                } else if (ev == XmlPullParser.END_TAG) {
                    if ("service".equalsIgnoreCase(localName(p.getName()))) {
                        curServiceType = "";
                    }
                    tag = "";
                }
                ev = p.next();
            }
            if (controlUrl.isEmpty()) return null;
            URI base = URI.create(locationUrl);
            URI resolved = base.resolve(controlUrl);
            NetworkSource src = new NetworkSource();
            src.id = "dlna_" + Integer.toHexString(locationUrl.hashCode());
            src.kind = "dlna";
            src.label = friendlyName.isEmpty() ? ("DLNA · " + base.getHost()) : friendlyName;
            src.host = locationUrl;
            src.controlUrl = resolved.toString();
            src.ephemeral = true;
            return src;
        } catch (Exception e) {
            Log.w(TAG, "DLNA device xml err: " + e.getMessage());
            return null;
        }
    }

    public static List<MediaApiClient.MediaEntry> browse(NetworkSource src, String objectId) throws Exception {
        String id = (objectId == null || objectId.isEmpty()) ? "0" : objectId;
        String soap = "<?xml version=\"1.0\" encoding=\"utf-8\"?>"
                + "<s:Envelope xmlns:s=\"http://schemas.xmlsoap.org/soap/envelope/\" s:encodingStyle=\"http://schemas.xmlsoap.org/soap/encoding/\">"
                + "<s:Body><u:Browse xmlns:u=\"" + ST_CONTENT_DIR + "\">"
                + "<ObjectID>" + xmlEsc(id) + "</ObjectID>"
                + "<BrowseFlag>BrowseDirectChildren</BrowseFlag>"
                + "<Filter>*</Filter><StartingIndex>0</StartingIndex><RequestedCount>200</RequestedCount><SortCriteria></SortCriteria>"
                + "</u:Browse></s:Body></s:Envelope>";

        HttpURLConnection conn = (HttpURLConnection) new URL(src.controlUrl).openConnection();
        conn.setRequestMethod("POST");
        conn.setConnectTimeout(6000);
        conn.setReadTimeout(10000);
        conn.setDoOutput(true);
        conn.setRequestProperty("Content-Type", "text/xml; charset=\"utf-8\"");
        conn.setRequestProperty("SOAPACTION", "\"" + ST_CONTENT_DIR + "#Browse\"");
        try (OutputStream os = conn.getOutputStream()) {
            os.write(soap.getBytes(StandardCharsets.UTF_8));
        }
        int code = conn.getResponseCode();
        String resp = readAll(code >= 200 && code < 300 ? conn.getInputStream() : conn.getErrorStream());
        conn.disconnect();
        if (code >= 300) throw new RuntimeException("DLNA HTTP " + code);

        String didl = extractResultTag(resp);
        if (didl == null || didl.isEmpty()) return new ArrayList<>();
        return parseDidlLite(src.id, didl);
    }

    private static String extractResultTag(String soapResp) throws Exception {
        XmlPullParser p = Xml.newPullParser();
        p.setFeature(XmlPullParser.FEATURE_PROCESS_NAMESPACES, false);
        p.setInput(new StringReader(soapResp));
        int ev = p.getEventType();
        while (ev != XmlPullParser.END_DOCUMENT) {
            if (ev == XmlPullParser.START_TAG && "Result".equalsIgnoreCase(localName(p.getName()))) {
                return p.nextText();
            }
            ev = p.next();
        }
        return "";
    }

    private static List<MediaApiClient.MediaEntry> parseDidlLite(String rootId, String didl) throws Exception {
        List<MediaApiClient.MediaEntry> out = new ArrayList<>();
        XmlPullParser p = Xml.newPullParser();
        p.setFeature(XmlPullParser.FEATURE_PROCESS_NAMESPACES, false);
        p.setInput(new StringReader(didl));

        MediaApiClient.MediaEntry cur = null;
        boolean inContainer = false;
        String tag = "";
        int ev = p.getEventType();
        while (ev != XmlPullParser.END_DOCUMENT) {
            if (ev == XmlPullParser.START_TAG) {
                tag = localName(p.getName());
                if ("container".equalsIgnoreCase(tag)) {
                    cur = new MediaApiClient.MediaEntry();
                    cur.rootId = rootId;
                    cur.isDir = true;
                    cur.relPath = p.getAttributeValue(null, "id");
                    inContainer = true;
                } else if ("item".equalsIgnoreCase(tag)) {
                    cur = new MediaApiClient.MediaEntry();
                    cur.rootId = rootId;
                    cur.isDir = false;
                    cur.relPath = p.getAttributeValue(null, "id");
                    cur.parts = 1;
                    inContainer = false;
                } else if (cur != null && !inContainer && "res".equalsIgnoreCase(tag)) {
                    String sizeAttr = p.getAttributeValue(null, "size");
                    if (sizeAttr != null && !sizeAttr.isEmpty()) {
                        try { cur.size = Long.parseLong(sizeAttr); } catch (Exception ignored) {}
                    }
                    String durAttr = p.getAttributeValue(null, "duration");
                    if (durAttr != null && !durAttr.isEmpty()) {
                        cur.durationSec = parseDlnaDuration(durAttr);
                    }
                }
            } else if (ev == XmlPullParser.TEXT && cur != null) {
                String txt = p.getText() != null ? p.getText().trim() : "";
                if (!txt.isEmpty()) {
                    if ("title".equalsIgnoreCase(tag)) {
                        cur.name = txt;
                    } else if ("res".equalsIgnoreCase(tag) && !inContainer && (cur.mediaUrl == null || cur.mediaUrl.isEmpty())) {
                        if (txt.startsWith("http://") || txt.startsWith("https://")) {
                            cur.mediaUrl = txt;
                        }
                    } else if ("albumArtURI".equalsIgnoreCase(tag) && (cur.thumbUrl == null || cur.thumbUrl.isEmpty())) {
                        cur.thumbUrl = txt;
                    }
                }
            } else if (ev == XmlPullParser.END_TAG) {
                String endTag = localName(p.getName());
                if (("container".equalsIgnoreCase(endTag) || "item".equalsIgnoreCase(endTag)) && cur != null) {
                    if (cur.isDir) {
                        if (cur.name != null && !cur.name.isEmpty()) out.add(cur);
                    } else if (cur.mediaUrl != null && !cur.mediaUrl.isEmpty()) {
                        cur.projection = NetworkSource.guessProjectionFromName(cur.name);
                        out.add(cur);
                    }
                    cur = null;
                }
                tag = "";
            }
            ev = p.next();
        }
        return out;
    }

    private static double parseDlnaDuration(String s) {
        String[] parts = s.split(":");
        if (parts.length != 3) return 0.0;
        try {
            return Double.parseDouble(parts[0]) * 3600.0 + Double.parseDouble(parts[1]) * 60.0 + Double.parseDouble(parts[2]);
        } catch (Exception e) {
            return 0.0;
        }
    }

    private static String localName(String n) {
        if (n == null) return "";
        int i = n.indexOf(':');
        return i >= 0 ? n.substring(i + 1) : n;
    }

    private static String xmlEsc(String s) {
        return s.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;");
    }

    private static String httpGetText(String urlStr, int timeoutMs) throws Exception {
        HttpURLConnection conn = (HttpURLConnection) new URL(urlStr).openConnection();
        conn.setConnectTimeout(timeoutMs);
        conn.setReadTimeout(timeoutMs);
        try (InputStream in = conn.getInputStream()) {
            return readAll(in);
        } finally {
            conn.disconnect();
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
