package dev.pengx.prismvr;

import android.util.Log;

import com.hierynomus.msdtyp.AccessMask;
import com.hierynomus.msfscc.FileAttributes;
import com.hierynomus.msfscc.fileinformation.FileIdBothDirectoryInformation;
import com.hierynomus.mssmb2.SMB2CreateDisposition;
import com.hierynomus.mssmb2.SMB2ShareAccess;
import com.hierynomus.smbj.SMBClient;
import com.hierynomus.smbj.SmbConfig;
import com.hierynomus.smbj.auth.AuthenticationContext;
import com.hierynomus.smbj.connection.Connection;
import com.hierynomus.smbj.session.Session;
import com.hierynomus.smbj.share.DiskShare;

import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.net.URLDecoder;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.EnumSet;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;

public final class SmbHttpBridge {
    private static final String TAG = "PrismSMB";

    public interface SourceLookup {
        NetworkSource findSource(String id);
    }

    private final SourceLookup lookup;
    private final SMBClient smbClient;
    private final ExecutorService connPool = Executors.newCachedThreadPool();
    private ServerSocket serverSocket;
    private volatile boolean running = false;
    private volatile int listenPort = 0;

    public SmbHttpBridge(SourceLookup lookup) {
        this.lookup = lookup;
        SmbConfig cfg = SmbConfig.builder()
                .withTimeout(15, TimeUnit.SECONDS)
                .withSoTimeout(30, TimeUnit.SECONDS)
                .withReadBufferSize(1024 * 1024)
                .build();
        this.smbClient = new SMBClient(cfg);
    }

    public synchronized void start() {
        if (running) return;
        try {
            serverSocket = new ServerSocket(0, 16, InetAddress.getByName("127.0.0.1"));
            listenPort = serverSocket.getLocalPort();
            running = true;
            Thread acceptThread = new Thread(this::acceptLoop, "PrismSmbHttp");
            acceptThread.setDaemon(true);
            acceptThread.start();
            Log.i(TAG, "SMB HTTP bridge listening on 127.0.0.1:" + listenPort);
        } catch (Exception e) {
            Log.e(TAG, "Failed to start SMB HTTP bridge: " + e.getMessage());
        }
    }

    public synchronized void stop() {
        running = false;
        if (serverSocket != null) {
            try { serverSocket.close(); } catch (Exception ignored) {}
            serverSocket = null;
        }
        try { smbClient.close(); } catch (Exception ignored) {}
    }

    public String buildStreamUrl(String srcId, String relPath) {
        start();
        try {
            return "http://127.0.0.1:" + listenPort + "/smb?src="
                    + URLEncoder.encode(srcId, "UTF-8")
                    + "&path=" + URLEncoder.encode(relPath, "UTF-8");
        } catch (Exception e) {
            return "";
        }
    }

    public List<MediaApiClient.MediaEntry> list(NetworkSource src, String relPath) throws Exception {
        if (src.share == null || src.share.isEmpty()) {
            throw new RuntimeException("SMB share name is required");
        }
        String cleanRel = joinSmbPath(src.path, relPath);
        List<MediaApiClient.MediaEntry> dirs = new ArrayList<>();
        List<MediaApiClient.MediaEntry> files = new ArrayList<>();

        try (Connection conn = smbClient.connect(src.host);
             Session session = conn.authenticate(makeAuth(src));
             DiskShare share = (DiskShare) session.connectShare(src.share)) {
            for (FileIdBothDirectoryInformation info : share.list(cleanRel)) {
                String name = info.getFileName();
                if (name == null || name.isEmpty() || ".".equals(name) || "..".equals(name) || name.startsWith(".")) {
                    continue;
                }
                boolean isDir = (info.getFileAttributes() & FileAttributes.FILE_ATTRIBUTE_DIRECTORY.getValue()) != 0;
                String itemRel = (relPath == null || relPath.isEmpty()) ? name : (relPath + "/" + name);
                if (isDir) {
                    MediaApiClient.MediaEntry e = new MediaApiClient.MediaEntry();
                    e.rootId = src.id;
                    e.isDir = true;
                    e.name = name;
                    e.relPath = itemRel;
                    dirs.add(e);
                } else if (NetworkSource.isVideoName(name)) {
                    MediaApiClient.MediaEntry e = new MediaApiClient.MediaEntry();
                    e.rootId = src.id;
                    e.isDir = false;
                    e.name = stripExt(name);
                    e.relPath = itemRel;
                    e.size = info.getEndOfFile();
                    e.mediaUrl = buildStreamUrl(src.id, itemRel);
                    e.projection = NetworkSource.guessProjectionFromName(name);
                    e.parts = 1;
                    files.add(e);
                }
            }
        }
        List<MediaApiClient.MediaEntry> out = new ArrayList<>(dirs.size() + files.size());
        out.addAll(dirs);
        out.addAll(files);
        return out;
    }

    private void acceptLoop() {
        while (running && serverSocket != null && !serverSocket.isClosed()) {
            try {
                Socket client = serverSocket.accept();
                connPool.execute(() -> handleClient(client));
            } catch (Exception e) {
                if (running) Log.w(TAG, "accept err: " + e.getMessage());
            }
        }
    }

    private void handleClient(Socket sock) {
        try (Socket s = sock) {
            s.setSoTimeout(30000);
            BufferedReader br = new BufferedReader(new InputStreamReader(s.getInputStream(), StandardCharsets.US_ASCII));
            String reqLine = br.readLine();
            if (reqLine == null || reqLine.isEmpty()) return;
            String[] parts = reqLine.split(" ");
            if (parts.length < 2) return;
            String method = parts[0];
            String target = parts[1];

            String rangeHeader = null;
            String line;
            while ((line = br.readLine()) != null && !line.isEmpty()) {
                if (line.toLowerCase().startsWith("range:")) {
                    rangeHeader = line.substring(6).trim();
                }
            }

            Map<String, String> query = parseQuery(target);
            String srcId = query.get("src");
            String relPath = query.get("path");
            OutputStream out = s.getOutputStream();

            NetworkSource src = srcId != null ? lookup.findSource(srcId) : null;
            if (src == null || relPath == null || src.share == null || src.share.isEmpty()) {
                writeStatus(out, "404 Not Found");
                return;
            }

            String smbPath = joinSmbPath(src.path, relPath);
            try (Connection conn = smbClient.connect(src.host);
                 Session session = conn.authenticate(makeAuth(src));
                 DiskShare share = (DiskShare) session.connectShare(src.share);
                 com.hierynomus.smbj.share.File f = share.openFile(
                         smbPath,
                         EnumSet.of(AccessMask.GENERIC_READ),
                         null,
                         SMB2ShareAccess.ALL,
                         SMB2CreateDisposition.FILE_OPEN,
                         null)) {
                long totalLen = f.getFileInformation().getStandardInformation().getEndOfFile();
                long start = 0L;
                long end = Math.max(0L, totalLen - 1L);
                boolean isPartial = false;

                if (rangeHeader != null && rangeHeader.startsWith("bytes=")) {
                    String spec = rangeHeader.substring(6).split(",")[0].trim();
                    int dash = spec.indexOf('-');
                    if (dash >= 0) {
                        String s1 = spec.substring(0, dash).trim();
                        String s2 = spec.substring(dash + 1).trim();
                        if (!s1.isEmpty()) {
                            start = Long.parseLong(s1);
                            if (!s2.isEmpty()) end = Math.min(end, Long.parseLong(s2));
                        } else if (!s2.isEmpty()) {
                            long suffix = Long.parseLong(s2);
                            start = Math.max(0L, totalLen - suffix);
                        }
                        isPartial = true;
                    }
                }
                if (start >= totalLen && totalLen > 0) {
                    writeStatus(out, "416 Range Not Satisfiable");
                    return;
                }
                long contentLen = totalLen == 0 ? 0 : (end - start + 1);
                String mime = guessMime(relPath);
                StringBuilder hdr = new StringBuilder();
                hdr.append(isPartial ? "HTTP/1.1 206 Partial Content\r\n" : "HTTP/1.1 200 OK\r\n");
                hdr.append("Content-Type: ").append(mime).append("\r\n");
                hdr.append("Accept-Ranges: bytes\r\n");
                hdr.append("Content-Length: ").append(contentLen).append("\r\n");
                if (isPartial) {
                    hdr.append("Content-Range: bytes ").append(start).append("-").append(end).append("/").append(totalLen).append("\r\n");
                }
                hdr.append("Connection: close\r\n\r\n");
                out.write(hdr.toString().getBytes(StandardCharsets.US_ASCII));
                out.flush();

                if (!"HEAD".equalsIgnoreCase(method) && contentLen > 0) {
                    byte[] buf = new byte[256 * 1024];
                    long pos = start;
                    long remaining = contentLen;
                    while (remaining > 0 && running) {
                        int toRead = (int) Math.min(buf.length, remaining);
                        int n = f.read(buf, pos, 0, toRead);
                        if (n <= 0) break;
                        out.write(buf, 0, n);
                        pos += n;
                        remaining -= n;
                    }
                    out.flush();
                }
            }
        } catch (Exception e) {
            Log.d(TAG, "SMB stream closed: " + e.getMessage());
        }
    }

    private static AuthenticationContext makeAuth(NetworkSource src) {
        if (src.username == null || src.username.isEmpty()) {
            return AuthenticationContext.guest();
        }
        String user = src.username;
        String domain = "";
        int slash = user.indexOf('\\');
        if (slash > 0) {
            domain = user.substring(0, slash);
            user = user.substring(slash + 1);
        }
        char[] pass = src.password != null ? src.password.toCharArray() : new char[0];
        return new AuthenticationContext(user, pass, domain);
    }

    private static String joinSmbPath(String base, String rel) {
        String a = base != null ? base.replace('/', '\\').replaceAll("^\\\\+|\\\\+$", "") : "";
        String b = rel != null ? rel.replace('/', '\\').replaceAll("^\\\\+|\\\\+$", "") : "";
        if (a.isEmpty()) return b;
        if (b.isEmpty()) return a;
        return a + "\\" + b;
    }

    private static Map<String, String> parseQuery(String target) {
        Map<String, String> m = new HashMap<>();
        int q = target.indexOf('?');
        if (q < 0) return m;
        for (String pair : target.substring(q + 1).split("&")) {
            int eq = pair.indexOf('=');
            if (eq > 0) {
                try {
                    String k = URLDecoder.decode(pair.substring(0, eq), "UTF-8");
                    String v = URLDecoder.decode(pair.substring(eq + 1), "UTF-8");
                    m.put(k, v);
                } catch (Exception ignored) {}
            }
        }
        return m;
    }

    private static void writeStatus(OutputStream out, String status) throws Exception {
        String s = "HTTP/1.1 " + status + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n";
        out.write(s.getBytes(StandardCharsets.US_ASCII));
        out.flush();
    }

    private static String guessMime(String path) {
        String low = path.toLowerCase();
        if (low.endsWith(".mkv")) return "video/x-matroska";
        if (low.endsWith(".webm")) return "video/webm";
        if (low.endsWith(".mov")) return "video/quicktime";
        if (low.endsWith(".srt") || low.endsWith(".vtt") || low.endsWith(".ass")) return "text/plain; charset=utf-8";
        return "video/mp4";
    }

    private static String stripExt(String n) {
        int i = n.lastIndexOf('.');
        return i > 0 ? n.substring(0, i) : n;
    }
}
