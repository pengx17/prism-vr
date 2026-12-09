package dev.pengx.prismvr;

import android.util.Log;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

public final class SubtitleManager {
    private static final String TAG = "PrismSubs";

    public static final class SubCue {
        public final long startMs;
        public final long endMs;
        public final String text;
        public final String subText;

        public SubCue(long startMs, long endMs, String text, String subText) {
            this.startMs = startMs;
            this.endMs = endMs;
            this.text = text;
            this.subText = subText;
        }
    }

    public static final class SubTrack {
        public final String id;
        public final String label;
        public final String kind;
        public final String lang;
        public final boolean complete;
        public final long rev;

        public SubTrack(String id, String label, String kind, String lang, boolean complete, long rev) {
            this.id = id;
            this.label = label;
            this.kind = kind;
            this.lang = lang;
            this.complete = complete;
            this.rev = rev;
        }
    }

    public static final class DepthPoint {
        public final long timeMs;
        public final float distM;

        public DepthPoint(long timeMs, float distM) {
            this.timeMs = timeMs;
            this.distM = distM;
        }
    }

    public interface Listener {
        void onSubtitleStateChanged();
    }

    private final MediaApiClient api;
    private final Listener listener;
    private final ExecutorService pool = Executors.newSingleThreadExecutor();
    private final ExecutorService depthPool = Executors.newSingleThreadExecutor();

    private volatile String curRoot = "";
    private volatile String curPartPath = "";
    private volatile int curPartIndex = 0;
    private volatile long sessionGen = 0L;

    private volatile List<SubTrack> tracks = Collections.emptyList();
    private volatile int selectedTrackIdx = -1;
    private volatile String preferredKind = "ai_bi";
    private volatile List<SubCue> cues = Collections.emptyList();
    private volatile long loadedRev = -1L;
    private volatile String loadedTrackId = "";

    private volatile List<DepthPoint> depthPoints = Collections.emptyList();
    private volatile boolean depthReady = false;
    private volatile int curDepthStereo = 0;

    private volatile boolean jobRunning = false;
    private volatile int jobProgress = -1;
    private volatile String jobMessage = "";
    private volatile boolean aiReady = false;

    public SubtitleManager(MediaApiClient api, Listener listener) {
        this.api = api;
        this.listener = listener;
    }

    public void reset() {
        sessionGen++;
        curRoot = "";
        curPartPath = "";
        curPartIndex = 0;
        tracks = Collections.emptyList();
        selectedTrackIdx = -1;
        cues = Collections.emptyList();
        loadedRev = -1L;
        loadedTrackId = "";
        depthPoints = Collections.emptyList();
        depthReady = false;
        curDepthStereo = 0;
        jobRunning = false;
        jobProgress = -1;
        jobMessage = "";
    }

    public void loadForPart(String rootId, String partRelPath, int partIndex) {
        if (rootId == null || partRelPath == null || LocalMediaScanner.LOCAL_ROOT_ID.equals(rootId)) {
            reset();
            notifyChanged();
            return;
        }
        boolean samePart = rootId.equals(curRoot) && partRelPath.equals(curPartPath) && partIndex == curPartIndex;
        if (!samePart) {
            sessionGen++;
            curRoot = rootId;
            curPartPath = partRelPath;
            curPartIndex = partIndex;
            tracks = Collections.emptyList();
            selectedTrackIdx = -1;
            cues = Collections.emptyList();
            loadedRev = -1L;
            loadedTrackId = "";
            depthPoints = Collections.emptyList();
            depthReady = false;
            curDepthStereo = 0;
            jobRunning = false;
            jobProgress = -1;
            jobMessage = "";
        }
        final long gen = sessionGen;
        pool.execute(() -> fetchTracksInternal(gen, rootId, partRelPath, partIndex));
    }

    public void loadDepthCurve(String rootId, String partRelPath, int stereo) {
        if (rootId == null || partRelPath == null || LocalMediaScanner.LOCAL_ROOT_ID.equals(rootId)) {
            depthPoints = Collections.emptyList();
            depthReady = false;
            curDepthStereo = 0;
            return;
        }
        if (stereo != 1 && stereo != 2) {
            depthPoints = Collections.emptyList();
            depthReady = false;
            curDepthStereo = 0;
            return;
        }
        if (stereo != curDepthStereo) {
            depthPoints = Collections.emptyList();
            depthReady = false;
            curDepthStereo = stereo;
        }
        if (depthReady && !depthPoints.isEmpty()) return;
        final long gen = sessionGen;
        depthPool.execute(() -> fetchDepthInternal(gen, rootId, partRelPath, stereo));
    }

    public void pollIfNeeded() {
        if (curRoot.isEmpty() || curPartPath.isEmpty()) return;
        final long gen = sessionGen;
        final String r = curRoot;
        final String p = curPartPath;
        final int idx = curPartIndex;
        if (!depthReady && (curDepthStereo == 1 || curDepthStereo == 2)) {
            final int st = curDepthStereo;
            depthPool.execute(() -> fetchDepthInternal(gen, r, p, st));
        }
        boolean needPoll = jobRunning;
        if (!needPoll && selectedTrackIdx >= 0 && selectedTrackIdx < tracks.size()) {
            needPoll = !tracks.get(selectedTrackIdx).complete;
        }
        if (!needPoll) return;
        pool.execute(() -> fetchTracksInternal(gen, r, p, idx));
    }

    public void selectTrack(int idx) {
        List<SubTrack> cur = tracks;
        if (idx < 0 || idx >= cur.size()) {
            selectedTrackIdx = -1;
            cues = Collections.emptyList();
            loadedTrackId = "";
            loadedRev = -1L;
            notifyChanged();
            return;
        }
        selectedTrackIdx = idx;
        SubTrack tr = cur.get(idx);
        preferredKind = tr.kind;
        final long gen = sessionGen;
        final String r = curRoot;
        final String p = curPartPath;
        notifyChanged();
        pool.execute(() -> fetchCuesInternal(gen, r, p, tr.id));
    }

    public void triggerGenerate(long startAtMs) {
        if (curRoot.isEmpty() || curPartPath.isEmpty()) return;
        final long gen = sessionGen;
        final String r = curRoot;
        final String p = curPartPath;
        final int partIdx = curPartIndex;
        jobRunning = true;
        jobProgress = 1;
        jobMessage = "Starting AI subtitles...";
        notifyChanged();
        pool.execute(() -> {
            try {
                String base = api.getBaseUrl();
                if (base == null || base.isEmpty()) return;
                JSONObject body = new JSONObject();
                body.put("root", r);
                body.put("path", p);
                body.put("partIndex", partIdx);
                body.put("startAtMs", Math.max(0L, startAtMs));
                String resp = httpJson("POST", base + "/api/subs/generate", body.toString(), 15000);
                if (gen != sessionGen) return;
                if (resp != null) {
                    JSONObject obj = new JSONObject(resp);
                    JSONObject j = obj.optJSONObject("job");
                    if (j != null) {
                        jobRunning = j.optBoolean("running", true);
                        jobProgress = j.optInt("progress", 2);
                        jobMessage = j.optString("message", "");
                    }
                }
            } catch (Exception e) {
                if (gen == sessionGen) {
                    jobRunning = false;
                    jobProgress = -1;
                    jobMessage = e.getMessage() != null ? e.getMessage() : "Start failed";
                }
            }
            notifyChanged();
        });
    }

    public void cancelGenerate() {
        final long gen = sessionGen;
        pool.execute(() -> {
            try {
                String base = api.getBaseUrl();
                if (base != null && !base.isEmpty()) {
                    httpJson("DELETE", base + "/api/subs/job", null, 5000);
                }
            } catch (Exception ignored) {}
            if (gen == sessionGen) {
                jobRunning = false;
                jobProgress = -1;
                jobMessage = "";
                notifyChanged();
            }
        });
    }

    public SubCue findCueAt(long posMs) {
        List<SubCue> list = cues;
        if (list.isEmpty()) return null;
        int lo = 0;
        int hi = list.size() - 1;
        int cand = -1;
        while (lo <= hi) {
            int mid = (lo + hi) >>> 1;
            SubCue c = list.get(mid);
            if (c.startMs <= posMs) {
                cand = mid;
                lo = mid + 1;
            } else {
                hi = mid - 1;
            }
        }
        if (cand >= 0) {
            SubCue c = list.get(cand);
            if (posMs >= c.startMs && posMs < c.endMs) {
                return c;
            }
        }
        return null;
    }

    public float findDepthAt(long posMs) {
        List<DepthPoint> list = depthPoints;
        if (list.isEmpty()) return -1.0f;
        if (posMs <= list.get(0).timeMs) return list.get(0).distM;
        int last = list.size() - 1;
        if (posMs >= list.get(last).timeMs) return list.get(last).distM;
        int lo = 0;
        int hi = last;
        while (lo <= hi) {
            int mid = (lo + hi) >>> 1;
            if (list.get(mid).timeMs <= posMs) {
                lo = mid + 1;
            } else {
                hi = mid - 1;
            }
        }
        int i0 = Math.max(0, hi);
        int i1 = Math.min(last, i0 + 1);
        DepthPoint p0 = list.get(i0);
        DepthPoint p1 = list.get(i1);
        long span = p1.timeMs - p0.timeMs;
        if (span <= 0L) return p0.distM;
        float frac = (float) (posMs - p0.timeMs) / (float) span;
        return p0.distM + (p1.distM - p0.distM) * frac;
    }

    private void fetchDepthInternal(long gen, String rootId, String partPath, int stereo) {
        try {
            String base = api.getBaseUrl();
            if (base == null || base.isEmpty()) return;
            String url = base + "/api/subs/depth?root=" + enc(rootId) + "&path=" + enc(partPath) + "&stereo=" + stereo;
            String resp = httpJson("GET", url, null, 8000);
            if (resp == null || gen != sessionGen || stereo != curDepthStereo) return;
            JSONObject obj = new JSONObject(resp);
            boolean ready = obj.optBoolean("ready", false);
            JSONArray arr = obj.optJSONArray("points");
            List<DepthPoint> parsed = new ArrayList<>();
            if (arr != null) {
                for (int i = 0; i < arr.length(); i++) {
                    JSONObject pt = arr.optJSONObject(i);
                    if (pt == null) continue;
                    long t = pt.optLong("t", -1L);
                    float d = (float) pt.optDouble("d", 0.0);
                    if (t >= 0L && d >= 0.18f && d <= 4.5f) {
                        parsed.add(new DepthPoint(t, d));
                    }
                }
            }
            if (gen == sessionGen && stereo == curDepthStereo) {
                if (!parsed.isEmpty()) {
                    depthPoints = parsed;
                }
                depthReady = ready;
            }
        } catch (Exception e) {
            Log.w(TAG, "fetchDepth err: " + e.getMessage());
        }
    }

    public int getSelectedTrackIdx() { return selectedTrackIdx; }
    public int getJobProgress() { return jobRunning ? Math.max(0, jobProgress) : -1; }
    public String getJobMessage() { return jobMessage != null ? jobMessage : ""; }
    public boolean isAiReady() { return aiReady; }
    public boolean isJobRunning() { return jobRunning; }

    public String serializeTracks() {
        List<SubTrack> list = tracks;
        if (list.isEmpty()) return "";
        StringBuilder sb = new StringBuilder();
        for (SubTrack tr : list) {
            sb.append(clean(tr.id)).append('\t')
                    .append(clean(tr.label)).append('\t')
                    .append(clean(tr.kind)).append('\t')
                    .append(tr.complete ? "1" : "0").append('\n');
        }
        return sb.toString();
    }

    private void fetchTracksInternal(long gen, String rootId, String partPath, int partIdx) {
        try {
            String base = api.getBaseUrl();
            if (base == null || base.isEmpty()) return;
            String url = base + "/api/subs?root=" + enc(rootId) + "&path=" + enc(partPath) + "&part=" + partIdx;
            String resp = httpJson("GET", url, null, 8000);
            if (resp == null || gen != sessionGen) return;
            JSONObject obj = new JSONObject(resp);
            aiReady = obj.optBoolean("aiReady", false);

            JSONObject j = obj.optJSONObject("job");
            if (j != null) {
                boolean matches = rootId.equals(j.optString("root", "")) && partPath.equals(j.optString("path", ""));
                boolean running = j.optBoolean("running", false);
                if (matches) {
                    jobRunning = running;
                    jobProgress = running ? j.optInt("progress", 0) : -1;
                    String err = j.optString("error", "");
                    jobMessage = !err.isEmpty() ? err : j.optString("message", "");
                } else {
                    jobRunning = false;
                    jobProgress = -1;
                    jobMessage = running ? "其他视频正在生成字幕 · 点「AI 生成」可切换" : "";
                }
            }

            List<SubTrack> nextTracks = new ArrayList<>();
            JSONArray arr = obj.optJSONArray("tracks");
            if (arr != null) {
                for (int i = 0; i < arr.length(); i++) {
                    JSONObject t = arr.optJSONObject(i);
                    if (t == null) continue;
                    nextTracks.add(new SubTrack(
                            t.optString("id", ""),
                            t.optString("label", ""),
                            t.optString("kind", ""),
                            t.optString("lang", ""),
                            t.optBoolean("complete", true),
                            t.optLong("rev", 0L)
                    ));
                }
            }

            tracks = nextTracks;
            int pickIdx = -1;
            if (!loadedTrackId.isEmpty()) {
                for (int i = 0; i < nextTracks.size(); i++) {
                    if (loadedTrackId.equals(nextTracks.get(i).id)) {
                        pickIdx = i;
                        break;
                    }
                }
            }
            if (pickIdx < 0 && !nextTracks.isEmpty()) {
                pickIdx = pickBestTrackIndex(nextTracks);
            }
            selectedTrackIdx = pickIdx;
            if (pickIdx >= 0) {
                SubTrack chosen = nextTracks.get(pickIdx);
                if (!chosen.id.equals(loadedTrackId) || chosen.rev != loadedRev) {
                    fetchCuesInternal(gen, rootId, partPath, chosen.id);
                }
            }
            notifyChanged();
        } catch (Exception e) {
            Log.w(TAG, "fetchTracks err: " + e.getMessage());
        }
    }

    private int pickBestTrackIndex(List<SubTrack> list) {
        String[] order = new String[]{preferredKind, "external", "ai_bi", "ai_tr", "ai_orig"};
        for (String want : order) {
            for (int i = 0; i < list.size(); i++) {
                if (want.equals(list.get(i).kind)) return i;
            }
        }
        return 0;
    }

    private void fetchCuesInternal(long gen, String rootId, String partPath, String trackId) {
        try {
            String base = api.getBaseUrl();
            if (base == null || base.isEmpty()) return;
            String url = base + "/api/subs/cues?root=" + enc(rootId) + "&path=" + enc(partPath) + "&track=" + enc(trackId);
            String resp = httpJson("GET", url, null, 12000);
            if (resp == null || gen != sessionGen) return;
            JSONObject obj = new JSONObject(resp);
            long rev = obj.optLong("rev", 0L);
            JSONArray arr = obj.optJSONArray("cues");
            List<SubCue> parsed = new ArrayList<>();
            if (arr != null) {
                for (int i = 0; i < arr.length(); i++) {
                    JSONObject c = arr.optJSONObject(i);
                    if (c == null) continue;
                    parsed.add(new SubCue(
                            c.optLong("s", 0L),
                            c.optLong("e", 0L),
                            c.optString("t", ""),
                            c.optString("sub", "")
                    ));
                }
            }
            if (gen == sessionGen) {
                cues = parsed;
                loadedRev = rev;
                loadedTrackId = trackId;
                notifyChanged();
            }
        } catch (Exception e) {
            Log.w(TAG, "fetchCues err: " + e.getMessage());
        }
    }

    private void notifyChanged() {
        if (listener != null) listener.onSubtitleStateChanged();
    }

    private static String enc(String s) {
        try {
            return URLEncoder.encode(s != null ? s : "", "UTF-8");
        } catch (Exception e) {
            return "";
        }
    }

    private static String clean(String s) {
        if (s == null) return "";
        return s.replace('\t', ' ').replace('\n', ' ').replace('\r', ' ');
    }

    private static String httpJson(String method, String urlStr, String body, int timeoutMs) throws Exception {
        HttpURLConnection conn = (HttpURLConnection) new URL(urlStr).openConnection();
        conn.setRequestMethod(method);
        conn.setConnectTimeout(timeoutMs);
        conn.setReadTimeout(timeoutMs);
        if (body != null) {
            conn.setDoOutput(true);
            conn.setRequestProperty("Content-Type", "application/json; charset=utf-8");
            byte[] bytes = body.getBytes(StandardCharsets.UTF_8);
            try (OutputStream os = conn.getOutputStream()) {
                os.write(bytes);
            }
        }
        int code = conn.getResponseCode();
        BufferedReader br = new BufferedReader(new InputStreamReader(
                code >= 200 && code < 300 ? conn.getInputStream() : conn.getErrorStream(),
                StandardCharsets.UTF_8));
        StringBuilder sb = new StringBuilder();
        String line;
        while ((line = br.readLine()) != null) sb.append(line);
        br.close();
        conn.disconnect();
        if (code >= 300) {
            throw new RuntimeException(sb.length() > 0 ? sb.toString() : ("HTTP " + code));
        }
        return sb.toString();
    }
}
