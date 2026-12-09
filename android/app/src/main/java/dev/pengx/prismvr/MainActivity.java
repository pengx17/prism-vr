package dev.pengx.prismvr;

import android.Manifest;
import android.app.Activity;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.graphics.SurfaceTexture;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import android.util.Log;
import android.view.Surface;
import android.view.WindowManager;

import java.io.File;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

import androidx.media3.common.Format;
import androidx.media3.common.MediaItem;
import androidx.media3.common.PlaybackException;
import androidx.media3.common.Player;
import androidx.media3.common.VideoSize;
import androidx.media3.datasource.DefaultDataSource;
import androidx.media3.datasource.DefaultHttpDataSource;
import androidx.media3.exoplayer.DefaultLoadControl;
import androidx.media3.exoplayer.ExoPlayer;
import androidx.media3.exoplayer.SeekParameters;
import androidx.media3.exoplayer.analytics.AnalyticsListener;
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory;

import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;

public class MainActivity extends Activity {
    private static final String TAG = "PrismMain";

    static {
        System.loadLibrary("prismvr");
    }

    private native void nativeStart(MainActivity activity);
    private native void nativeStop();
    private native void nativeSetPlaybackConfig(int proj, int stereo, float distance, float pitchDeg, boolean swapEyes, boolean forceMono);
    private native void nativeSetHzMode(int hzMode);
    private native void nativeSetVideoFps(float fps);
    private native void nativeSetVideoSize(int width, int height);
    private native void nativeSetPlayerActive(boolean inPlayer, boolean playing, double posSec, double durSec,
                                              boolean showRestartHint, boolean stutterAlert, boolean hasStutterPill);
    private native void nativePushUiState(
            boolean serverOnline,
            int pcConnState,
            int viewMode,
            int hzMode,
            String statusMsg,
            String rootsRaw,
            String curRoot,
            String curPath,
            String nowTitle,
            String itemsRaw,
            String recentRaw,
            String partLabel,
            String diagLine,
            String stutterShort,
            String stutterPill,
            String connInfo,
            String subTracksRaw,
            String subJobMsg,
            String scrubBaseUrl,
            String updateInfoRaw
    );
    private native void nativeSetVisionConfig(
            int envMode,
            float immersion,
            boolean cinemaCurved,
            int seatPreset,
            boolean softEdge
    );
    private native void nativeSetSuperResConfig(int mode, boolean gpuActive, float sharpness);
    private native void nativeMarkSrFrameAvailable();
    private native void nativeSetSubtitleConfig(
            boolean enabled,
            int trackIdx,
            float dist,
            float heightDeg,
            float scale,
            float offsetSec,
            int jobProgress,
            boolean aiReady,
            int langMode,
            boolean isEn,
            int subStyle,
            int subFollow,
            int subFocusMode,
            float autoSubDist
    );
    private native void nativeUpdateSubtitleBitmap(byte[] rgbaBytes, int w, int h, boolean visible);
    private native void nativeSetPopover(boolean open);
    private native void nativeHideHud();
    private native void nativeRecenter();
    private native void nativeRequestUiShot(String path);
    private native void nativeSimInput(int kind, int hand, float x, float y, float durSec);

    private final Handler mainHandler = new Handler(Looper.getMainLooper());
    private final MediaApiClient api = new MediaApiClient();
    private final StutterDetector stutter = new StutterDetector();
    private final ExecutorService localPool = Executors.newSingleThreadExecutor();
    private SubtitleManager subManager;
    private SubtitleRenderer subRenderer;
    private AppUpdater appUpdater;
    private NetworkSourceManager netSources;
    private DefaultHttpDataSource.Factory httpDataSourceFactory;
    private LocalMediaScanner localScanner;
    private SharedPreferences uiPrefs;

    private ExoPlayer player;
    private Surface videoSurface;
    private final Object srTexLock = new Object();
    private SurfaceTexture srSurfaceTexture;
    private Surface srSurface;
    private boolean usingSrSurface = false;
    private int curVideoW = 0;
    private int curVideoH = 0;

    private static final String ALL_ROOT_ID = "all";
    private static final String RECENT_ROOT_ID = "recent";
    private static final String SETTINGS_ROOT_ID = "settings";

    private boolean pcServerOnline = false;
    private int pcConnState = 2;
    private String pcServerName = "";
    private String pcServerUrl = "";
    private String pcConnMethod = "udp";
    private int pcPingMs = 0;
    private String pcConnError = "";
    private long loadSeq = 0L;

    private String statusMsg = "";
    private List<MediaApiClient.RootInfo> roots = new ArrayList<>();
    private List<MediaApiClient.RootInfo> pcRoots = new ArrayList<>();
    private String curRoot = ALL_ROOT_ID;
    private String curPath = "";
    private int curViewMode = 0;
    private List<MediaApiClient.MediaEntry> curEntries = new ArrayList<>();
    private List<MediaApiClient.MediaEntry> pcAllEntries = new ArrayList<>();
    private List<MediaApiClient.MediaEntry> localEntries = new ArrayList<>();
    private List<MediaApiClient.MediaEntry> recentEntries = new ArrayList<>();
    private List<MediaApiClient.MediaEntry> allRecentEntries = new ArrayList<>();
    private List<MediaApiClient.MediaEntry> pcRecentEntries = new ArrayList<>();
    private final Map<String, MediaApiClient.MediaEntry> entryIndex = new HashMap<>();
    private String cachedRootsText = "";
    private String cachedEntriesText = "";
    private String cachedRecentText = "";
    private boolean listCacheDirty = true;
    private final String[] lastPushedText = new String[17];
    private boolean lastPushedOnline = false;
    private int lastPushedConnState = -1;
    private int lastPushedViewMode = -1;
    private int lastPushedHzMode = -1;
    private final Runnable localThumbRefresh = () -> refreshLocalVideos(
            LocalMediaScanner.LOCAL_ROOT_ID.equals(curRoot) || ALL_ROOT_ID.equals(curRoot));

    private MediaApiClient.MediaEntry activeEntry = null;
    private boolean inPlayer = false;
    private boolean wasPlayingBeforePause = false;
    private int curProj = 1;
    private int curStereo = 1;
    private boolean curProjAuto = true;
    private boolean curSwapEyes = false;
    private boolean curForceMono = false;
    private float curPitch = 0.0f;
    private float curDistance = 2.4f;
    private int curHzMode = 0;
    private volatile int actualHz = 90;

    private int curLangMode = 0;
    private boolean curSubEnabled = true;
    private float curSubDist = 2.2f;
    private float curSubDistVr = 0.85f;
    private float curSubHeightDeg = -16.0f;
    private float curSubScale = 1.0f;
    private float curSubOffsetSec = 0.0f;
    private int curSubStyle = SubtitleRenderer.STYLE_CLEAN;
    private int curSubFollow = 1;
    private int curSubFocusMode = 0;
    private float lastAutoSubDist = -1.0f;
    private int curSuperRes = 1;
    private int curEnvMode = 0;
    private float curImmersion = 0.78f;
    private boolean curCinemaCurved = true;
    private int curSeatPreset = 2;
    private boolean curSoftEdge = false;
    private String lastRenderedSubKey = "";
    private int lastSubPartIdx = -1;
    private long lastSubPollMs = 0L;

    private long restartHintUntilMs = 0L;
    private long lastProgressSaveMs = 0L;
    private float videoFps = 60.0f;
    private int videoBitrateMbps = 0;
    private int netBandwidthMbps = 0;
    private long totalDroppedFrames = 0L;

    private final Runnable syncLoop = new Runnable() {
        @Override
        public void run() {
            if (inPlayer && player != null) {
                pushRuntimeSnapshot();
                long now = SystemClock.elapsedRealtime();
                if (now - lastProgressSaveMs > 5000L && activeEntry != null) {
                    saveCurrentProgress();
                    lastProgressSaveMs = now;
                }
                if (now - lastSubPollMs > 2500L && subManager != null) {
                    lastSubPollMs = now;
                    subManager.pollIfNeeded();
                }
            }
            mainHandler.postDelayed(this, inPlayer ? 500L : 1000L);
        }
    };

    private final Runnable subTickLoop = new Runnable() {
        @Override
        public void run() {
            if (inPlayer && player != null && subManager != null) {
                updateActiveSubtitleFrame();
                mainHandler.postDelayed(this, 60L);
            } else {
                mainHandler.postDelayed(this, 300L);
            }
        }
    };

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        uiPrefs = getSharedPreferences("prism_ui_prefs", MODE_PRIVATE);
        curHzMode = uiPrefs.getInt("hz_mode", 0);
        curForceMono = uiPrefs.getBoolean("force_mono", false);
        curPitch = uiPrefs.getFloat("pitch_deg", 0.0f);
        curDistance = uiPrefs.getFloat("distance_m", 2.4f);
        curLangMode = uiPrefs.getInt("ui_lang", 0);
        curSubEnabled = uiPrefs.getBoolean("sub_enabled", true);
        curSubDist = uiPrefs.getFloat("sub_dist_v2", 2.2f);
        curSubDistVr = uiPrefs.getFloat("sub_dist_vr180", 0.85f);
        curSubHeightDeg = uiPrefs.getFloat("sub_height_deg", -16.0f);
        curSubScale = uiPrefs.getFloat("sub_scale", 1.0f);
        curSubOffsetSec = uiPrefs.getFloat("sub_offset_sec", 0.0f);
        curSubStyle = Math.max(0, Math.min(2, uiPrefs.getInt("sub_style", SubtitleRenderer.STYLE_CLEAN)));
        curSubFollow = uiPrefs.getInt("sub_follow", 1) != 0 ? 1 : 0;
        curSubFocusMode = Math.max(0, Math.min(2, uiPrefs.getInt("sub_focus_mode", 0)));
        curSuperRes = Math.max(0, Math.min(2, uiPrefs.getInt("super_res_mode", 1)));
        curEnvMode = Math.max(0, Math.min(2, uiPrefs.getInt("env_mode", 0)));
        curImmersion = Math.max(0.0f, Math.min(1.0f, uiPrefs.getFloat("immersion", 0.78f)));
        curCinemaCurved = uiPrefs.getBoolean("cinema_curved", true);
        curSeatPreset = Math.max(0, Math.min(3, uiPrefs.getInt("seat_preset", 2)));
        curSoftEdge = uiPrefs.getBoolean("soft_edge", false);
        PrismImages.setContext(getApplicationContext());
        appUpdater = new AppUpdater(this, () -> mainHandler.post(this::pushAllUiState));
        subRenderer = new SubtitleRenderer();
        subManager = new SubtitleManager(api, () -> mainHandler.post(() -> {
            pushSubtitleConfig();
            pushAllUiState();
            updateActiveSubtitleFrame();
        }));
        netSources = new NetworkSourceManager(this);
        api.init(this);
        localScanner = new LocalMediaScanner(this);
        rebuildRoots();
        ensureVideoPermission();

        DefaultLoadControl loadControl = new DefaultLoadControl.Builder()
                .setBufferDurationsMs(8_000, 20_000, 1_500, 3_000)
                .setTargetBufferBytes(160 * 1024 * 1024)
                .setPrioritizeTimeOverSizeThresholds(false)
                .build();

        httpDataSourceFactory = new DefaultHttpDataSource.Factory()
                .setAllowCrossProtocolRedirects(true)
                .setConnectTimeoutMs(10_000)
                .setReadTimeoutMs(20_000);
        DefaultDataSource.Factory dataSourceFactory = new DefaultDataSource.Factory(this, httpDataSourceFactory);

        player = new ExoPlayer.Builder(this)
                .setLoadControl(loadControl)
                .setMediaSourceFactory(new DefaultMediaSourceFactory(dataSourceFactory))
                .build();
        player.setSeekParameters(SeekParameters.CLOSEST_SYNC);

        player.addListener(new Player.Listener() {
            @Override
            public void onVideoSizeChanged(VideoSize videoSize) {
                Log.i(TAG, "videoSize=" + videoSize.width + "x" + videoSize.height + " proj=" + curProj + " stereo=" + curStereo);
                if (videoSize.width > 0 && videoSize.height > 0) {
                    curVideoW = videoSize.width;
                    curVideoH = videoSize.height;
                    nativeSetVideoSize(videoSize.width, videoSize.height);
                    if (curProjAuto && activeEntry != null) {
                        applyAutoProjection(activeEntry, videoSize.width, videoSize.height);
                    }
                    updateActiveVideoSurface(false);
                }
            }

            @Override
            public void onPlaybackStateChanged(int playbackState) {
                Log.i(TAG, "playbackState=" + playbackState + " playing=" + player.getPlayWhenReady() + " pos=" + Math.round(getTotalPositionSec()) + "s");
                long now = SystemClock.elapsedRealtime();
                stutter.onBufferingChanged(playbackState == Player.STATE_BUFFERING, now);
                pushRuntimeSnapshot();
            }

            @Override
            public void onIsPlayingChanged(boolean isPlaying) {
                Log.i(TAG, "isPlaying=" + isPlaying + " pos=" + Math.round(getTotalPositionSec()) + "s");
                pushRuntimeSnapshot();
            }

            @Override
            public void onMediaItemTransition(MediaItem mediaItem, int reason) {
                if (inPlayer && activeEntry != null && player != null) {
                    int idx = player.getCurrentMediaItemIndex();
                    if (idx != lastSubPartIdx) {
                        lastSubPartIdx = idx;
                        clearSubtitleDisplay();
                        loadSubtitlesForCurrentPart();
                    }
                }
            }

            @Override
            public void onPlayerError(PlaybackException error) {
                Log.e(TAG, "ExoPlayer error: " + error.getMessage(), error);
                statusMsg = (isEnglishUi() ? "Playback failed: " : "播放失败: ") + error.getMessage();
                pushAllUiState();
            }
        });

        player.addAnalyticsListener(new AnalyticsListener() {
            @Override
            public void onDroppedVideoFrames(EventTime eventTime, int droppedFrames, long elapsedMs) {
                totalDroppedFrames += droppedFrames;
                Log.i(TAG, "droppedFrames+=" + droppedFrames + " total=" + totalDroppedFrames + " in " + elapsedMs + "ms");
                stutter.onDroppedFrames(droppedFrames, SystemClock.elapsedRealtime());
            }

            @Override
            public void onBandwidthEstimate(EventTime eventTime, int totalLoadTimeMs, long totalBytesLoaded, long bitrateEstimate) {
                if (bitrateEstimate > 0) {
                    netBandwidthMbps = (int) Math.round(bitrateEstimate / 1_000_000.0);
                    stutter.updateRates(videoBitrateMbps, netBandwidthMbps);
                }
            }

            @Override
            public void onVideoInputFormatChanged(EventTime eventTime, Format format, androidx.media3.exoplayer.DecoderReuseEvaluation eval) {
                Log.i(TAG, "videoFormat mime=" + format.sampleMimeType + " " + format.width + "x" + format.height + " fps=" + format.frameRate + " br=" + format.bitrate);
                if (format.frameRate > 1.0f) {
                    videoFps = format.frameRate;
                    nativeSetVideoFps(videoFps);
                }
                if (format.bitrate > 0) {
                    videoBitrateMbps = (int) Math.round(format.bitrate / 1_000_000.0);
                    boolean isLocal = activeEntry != null && LocalMediaScanner.LOCAL_ROOT_ID.equals(activeEntry.rootId);
                    stutter.updateRates(videoBitrateMbps, isLocal ? 9999 : netBandwidthMbps);
                }
            }
        });

        nativeStart(this);
        nativeSetHzMode(curHzMode);
        nativeSetSuperResConfig(curSuperRes, false, 0.25f);
        pushPlaybackConfig();
        pushVisionConfig();
        pushSubtitleConfig();
        refreshLocalVideos(false);
        connectServer(false);
        if (appUpdater != null) appUpdater.checkAsync();
        netSources.discoverDlna(() -> mainHandler.post(() -> {
            rebuildRoots();
            pushAllUiState();
        }));
        mainHandler.post(syncLoop);
        mainHandler.post(subTickLoop);
        handleShotIntent(getIntent());
    }

    private void ensureVideoPermission() {
        String perm = Build.VERSION.SDK_INT >= 33
                ? Manifest.permission.READ_MEDIA_VIDEO
                : Manifest.permission.READ_EXTERNAL_STORAGE;
        if (checkSelfPermission(perm) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{perm}, 1001);
        }
    }

    @Override
    public void onRequestPermissionsResult(int requestCode, String[] permissions, int[] grantResults) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults);
        if (requestCode == 1001) {
            refreshLocalVideos(LocalMediaScanner.LOCAL_ROOT_ID.equals(curRoot));
        }
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        handleShotIntent(intent);
    }

    private void handleShotIntent(Intent intent) {
        if (intent == null) return;
        String sim = intent.getStringExtra("sim");
        if (sim != null && !sim.isEmpty()) {
            String[] p = sim.split(":");
            String op = p[0];
            if ("tap".equals(op) && p.length >= 3) {
                nativeSimInput(1, 1, Float.parseFloat(p[1]), Float.parseFloat(p[2]), 0.12f);
            } else if ("grip".equals(op) && p.length >= 3) {
                nativeSimInput(2, 1, Float.parseFloat(p[1]), Float.parseFloat(p[2]), 0.35f);
            } else if ("primary".equals(op)) {
                int hand = p.length >= 2 ? Integer.parseInt(p[1]) : 1;
                nativeSimInput(3, hand, 0f, 0f, 0.10f);
            } else if ("sec_short".equals(op)) {
                int hand = p.length >= 2 ? Integer.parseInt(p[1]) : 1;
                nativeSimInput(4, hand, 0f, 0f, 0.12f);
            } else if ("sec_long".equals(op)) {
                int hand = p.length >= 2 ? Integer.parseInt(p[1]) : 0;
                nativeSimInput(4, hand, 0f, 0f, 0.95f);
            } else if ("menu".equals(op)) {
                nativeSimInput(5, 0, 0f, 0f, 0.12f);
            } else if ("stick_tap".equals(op) && p.length >= 2) {
                nativeSimInput(6, 1, Float.parseFloat(p[1]), 0f, 0.12f);
            } else if ("stick_hold".equals(op) && p.length >= 2) {
                nativeSimInput(6, 0, Float.parseFloat(p[1]), 0f, 0.85f);
            } else if ("stick_y".equals(op) && p.length >= 2) {
                nativeSimInput(6, 1, 0f, Float.parseFloat(p[1]), 0.35f);
            } else if ("recenter".equals(op)) {
                nativeSimInput(7, 1, 0f, 0f, 0.75f);
            } else if ("trig_off".equals(op)) {
                nativeSimInput(8, 1, 0f, 0f, 0.12f);
            } else if ("open_local".equals(op)) {
                curRoot = LocalMediaScanner.LOCAL_ROOT_ID;
                curPath = "";
                loadDirectory(curRoot, "");
            } else if ("open_root".equals(op) && p.length >= 2) {
                curRoot = p[1];
                curPath = "";
                loadDirectory(curRoot, "");
            } else if ("set_view_mode".equals(op) && p.length >= 2) {
                curViewMode = Integer.parseInt(p[1]) != 0 ? 1 : 0;
                if (curViewMode == 0) curPath = "";
                loadDirectory(curRoot, curPath);
            } else if ("open_dir".equals(op) && p.length >= 2) {
                int idx = Integer.parseInt(p[1]);
                if (idx >= 0 && idx < curEntries.size() && curEntries.get(idx).isDir) {
                    curPath = curEntries.get(idx).relPath;
                    loadDirectory(curRoot, curPath);
                }
            } else if ("play_idx".equals(op) && p.length >= 2) {
                int idx = Integer.parseInt(p[1]);
                if (idx >= 0 && idx < curEntries.size() && !curEntries.get(idx).isDir) {
                    MediaApiClient.MediaEntry e = curEntries.get(idx);
                    int[] ps = parseProjectionCode(e.projection, e.width, e.height);
                    startPlayback(e.rootId, e.relPath, e.name, ps[0], ps[1], 0.0);
                }
            } else if ("seek_abs".equals(op) && p.length >= 2) {
                seekAbsolute(Double.parseDouble(p[1]));
            } else if ("play_local".equals(op) && p.length >= 2) {
                int idx = Integer.parseInt(p[1]);
                if (idx >= 0 && idx < localEntries.size()) {
                    MediaApiClient.MediaEntry e = localEntries.get(idx);
                    int[] ps = parseProjectionCode(e.projection, e.width, e.height);
                    startPlayback(e.rootId, e.relPath, e.name, ps[0], ps[1], 0.0);
                }
            } else if ("set_mode".equals(op) && p.length >= 3) {
                curProjAuto = false;
                curProj = Integer.parseInt(p[1]);
                curStereo = Integer.parseInt(p[2]);
                pushPlaybackConfig();
                pushAllUiState();
            } else if ("set_swap".equals(op) && p.length >= 2) {
                curSwapEyes = Integer.parseInt(p[1]) != 0;
                pushPlaybackConfig();
                pushAllUiState();
            } else if ("set_mono".equals(op) && p.length >= 2) {
                curForceMono = Integer.parseInt(p[1]) != 0;
                pushPlaybackConfig();
                pushAllUiState();
            } else if ("set_dist".equals(op) && p.length >= 2) {
                curDistance = Math.max(1.0f, Math.min(4.5f, Float.parseFloat(p[1])));
                saveUiPrefs();
                pushPlaybackConfig();
                pushAllUiState();
            } else if ("set_lang".equals(op) && p.length >= 2) {
                curLangMode = Integer.parseInt(p[1]);
                saveUiPrefs();
                rebuildRoots();
                pushSubtitleConfig();
                pushAllUiState();
            } else if ("set_sr".equals(op) && p.length >= 2) {
                curSuperRes = Math.max(0, Math.min(2, Integer.parseInt(p[1])));
                saveUiPrefs();
                updateActiveVideoSurface(false);
                pushAllUiState();
            } else if ("set_sub_focus".equals(op) && p.length >= 2) {
                curSubFocusMode = Math.max(0, Math.min(2, Integer.parseInt(p[1])));
                saveUiPrefs();
                pushSubtitleConfig();
                pushAllUiState();
            } else if ("sub_gen".equals(op)) {
                if (inPlayer && player != null && subManager != null) {
                    subManager.triggerGenerate(Math.max(0L, player.getCurrentPosition()));
                }
            } else if ("scan_dlna".equals(op)) {
                if (netSources != null) {
                    netSources.discoverDlna(() -> mainHandler.post(() -> {
                        rebuildRoots();
                        pushAllUiState();
                    }));
                }
            } else if ("add_net".equals(op) && p.length >= 2) {
                String[] f = sim.substring(8).split("\\|", -1);
                if (f.length >= 3 && netSources != null) {
                    NetworkSource ns = new NetworkSource();
                    ns.kind = f[0].toLowerCase(Locale.US);
                    ns.label = f[1];
                    ns.host = f[2];
                    if (f.length >= 4) ns.share = f[3];
                    if (f.length >= 5) ns.username = f[4];
                    if (f.length >= 6) ns.password = f[5];
                    if (f.length >= 7) ns.apiKey = f[6];
                    netSources.addOrReplace(ns);
                    rebuildRoots();
                    pushAllUiState();
                }
            } else if ("status".equals(op)) {
                int pIdx = (player != null ? player.getCurrentMediaItemIndex() + 1 : 0);
                int pTot = (activeEntry != null ? activeEntry.parts : 0);
                Log.i(TAG, "STATUS inPlayer=" + inPlayer + " playing=" + (player != null && player.getPlayWhenReady())
                        + " pos=" + Math.round(getTotalPositionSec()) + "/" + Math.round(getTotalDurationSec())
                        + " part=" + pIdx + "/" + pTot
                        + " proj=" + curProj + "/" + curStereo + " swap=" + curSwapEyes + " hz=" + actualHz
                        + " fps=" + videoFps + " drops=" + totalDroppedFrames + " diag=" + buildDiagLine()
                        + " curRoot=" + curRoot + " localCount=" + localEntries.size()
                        + " recentCount=" + recentEntries.size() + " entriesCount=" + curEntries.size());
            }
        }
        if (intent.getBooleanExtra("shot", false)) {
            File dir = getExternalFilesDir(null);
            if (dir != null) {
                String name = intent.getStringExtra("shot_name");
                if (name == null || name.isEmpty()) name = "ui_shot.png";
                File out = new File(dir, name);
                mainHandler.postDelayed(() -> nativeRequestUiShot(out.getAbsolutePath()), 400L);
            }
        }
    }

    @Override
    protected void onPause() {
        super.onPause();
        if (inPlayer && player != null) {
            wasPlayingBeforePause = player.getPlayWhenReady();
            player.setPlayWhenReady(false);
            saveCurrentProgress();
        }
    }

    @Override
    protected void onResume() {
        super.onResume();
        if (inPlayer && player != null && wasPlayingBeforePause) {
            wasPlayingBeforePause = false;
            player.setPlayWhenReady(true);
            pushRuntimeSnapshot();
        }
    }

    @Override
    protected void onDestroy() {
        mainHandler.removeCallbacks(syncLoop);
        mainHandler.removeCallbacks(subTickLoop);
        mainHandler.removeCallbacks(localThumbRefresh);
        saveCurrentProgress();
        if (netSources != null) netSources.shutdown();
        nativeStop();
        if (player != null) {
            player.release();
            player = null;
        }
        api.shutdown();
        if (localScanner != null) localScanner.shutdown();
        if (appUpdater != null) appUpdater.shutdown();
        localPool.shutdownNow();
        super.onDestroy();
    }

    public void onVideoSurfaceCreated(Surface surface) {
        mainHandler.post(() -> {
            videoSurface = surface;
            updateActiveVideoSurface(true);
        });
    }

    public void onSrOesTextureReady(int texId) {
        synchronized (srTexLock) {
            if (srSurface != null) {
                srSurface.release();
                srSurface = null;
            }
            if (srSurfaceTexture != null) {
                srSurfaceTexture.release();
                srSurfaceTexture = null;
            }
            SurfaceTexture st = new SurfaceTexture(texId);
            st.setOnFrameAvailableListener(surfaceTexture -> nativeMarkSrFrameAvailable());
            srSurfaceTexture = st;
            srSurface = new Surface(st);
        }
        mainHandler.post(() -> updateActiveVideoSurface(false));
    }

    public boolean updateSrTexImage(float[] mat16) {
        synchronized (srTexLock) {
            if (srSurfaceTexture == null) return false;
            try {
                srSurfaceTexture.updateTexImage();
                srSurfaceTexture.getTransformMatrix(mat16);
                return true;
            } catch (Throwable t) {
                Log.w(TAG, "updateSrTexImage err: " + t.getMessage());
                return false;
            }
        }
    }

    private void updateActiveVideoSurface(boolean forceAttach) {
        Surface localSr;
        synchronized (srTexLock) {
            localSr = srSurface;
        }
        boolean wantSr = (curSuperRes == 2)
                && curVideoW > 0 && curVideoH > 0
                && curVideoW <= 4096 && curVideoH <= 2160
                && localSr != null;
        Surface target = wantSr ? localSr : videoSurface;
        boolean changed = (wantSr != usingSrSurface);
        if (player != null && target != null && (forceAttach || changed)) {
            player.setVideoSurface(target);
            if (changed) {
                Log.i(TAG, "SR surface switch: gpuFsr=" + wantSr + " video=" + curVideoW + "x" + curVideoH);
            }
        }
        usingSrSurface = wantSr;
        nativeSetSuperResConfig(curSuperRes, wantSr, 0.25f);
        if (changed) {
            pushAllUiState();
        }
    }

    public void onVideoSurfaceDestroyed() {
        mainHandler.post(() -> {
            videoSurface = null;
            usingSrSurface = false;
            if (player != null) {
                player.setVideoSurface(null);
            }
            synchronized (srTexLock) {
                if (srSurface != null) {
                    srSurface.release();
                    srSurface = null;
                }
                if (srSurfaceTexture != null) {
                    srSurfaceTexture.release();
                    srSurfaceTexture = null;
                }
            }
        });
    }

    public void onActualHzChanged(int hz) {
        actualHz = hz;
    }

    public void onCompositorOverrun(int count) {
        stutter.onCompositorOverruns(count, SystemClock.elapsedRealtime());
    }

    public void onUiCommand(int kind, int a, double b, String root, String path, String title) {
        mainHandler.post(() -> handleUiCommand(kind, a, b, root, path, title));
    }

    public void onControllerAction(int kind, double arg) {
        mainHandler.post(() -> {
            if (kind == 1) {
                togglePlay();
            } else if (kind == 2) {
                seekAbsolute(arg);
            } else if (kind == 3) {
                seekRelative(arg);
            } else if (kind == 4) {
                stopPlaybackToLibrary();
            } else if (kind == 20) {
                navigateUpInLibrary();
            } else if (kind == 21) {
                curPitch = (float) arg;
            } else if (kind == 22) {
                curDistance = Math.max(1.0f, Math.min(4.5f, (float) arg));
                saveUiPrefs();
            }
        });
    }

    private void handleUiCommand(int kind, int a, double b, String root, String path, String title) {
        if (kind == 100) {
            startPlayback(root, path, title, a / 16, a % 16, b);
        } else if (kind == 101) {
            String nextRoot = (root != null && !root.isEmpty()) ? root : curRoot;
            String nextPath = path != null ? path : "";
            if (!nextPath.isEmpty()) {
                curViewMode = 1;
            } else if (ALL_ROOT_ID.equals(nextRoot) || RECENT_ROOT_ID.equals(nextRoot)
                    || LocalMediaScanner.LOCAL_ROOT_ID.equals(nextRoot) || SETTINGS_ROOT_ID.equals(nextRoot)) {
                curViewMode = 0;
            }
            curRoot = nextRoot;
            curPath = nextPath;
            loadDirectory(curRoot, curPath);
        } else if (kind == 1) {
            togglePlay();
        } else if (kind == 2) {
            seekAbsolute(b);
        } else if (kind == 3) {
            seekRelative(b);
        } else if (kind == 4) {
            stopPlaybackToLibrary();
        } else if (kind == 5) {
            if (a < 0) {
                curProjAuto = true;
                if (activeEntry != null) {
                    applyAutoProjection(activeEntry, curVideoW > 0 ? curVideoW : activeEntry.width, curVideoH > 0 ? curVideoH : activeEntry.height);
                }
            } else {
                curProjAuto = false;
                curProj = a / 16;
                curStereo = a % 16;
                pushPlaybackConfig();
                pushSubtitleConfig();
                updateActiveVideoSurface(false);
                loadDepthForCurrentPart();
                saveCurrentProgress();
            }
        } else if (kind == 6) {
            curDistance = (float) b;
            curSeatPreset = inferSeatPreset(curDistance);
            saveUiPrefs();
            pushPlaybackConfig();
            pushVisionConfig();
            pushAllUiState();
        } else if (kind == 7) {
            curPitch = (float) b;
            saveUiPrefs();
            pushPlaybackConfig();
            pushAllUiState();
        } else if (kind == 8) {
            curSwapEyes = (a != 0);
            pushPlaybackConfig();
        } else if (kind == 9) {
            nativeRecenter();
        } else if (kind == 10) {
            curHzMode = (int) Math.round(b);
            saveUiPrefs();
            nativeSetHzMode(curHzMode);
            pushAllUiState();
        } else if (kind == 11) {
            nativeHideHud();
        } else if (kind == 12) {
            connectServer(true);
        } else if (kind == 13) {
            restartHintUntilMs = 0L;
            seekAbsolute(0.0);
        } else if (kind == 14) {
            if (player != null && player.hasNextMediaItem()) {
                player.seekToNextMediaItem();
            }
        } else if (kind == 15) {
            nativeSetPopover(a != 0);
        } else if (kind == 16) {
            curForceMono = (a != 0);
            saveUiPrefs();
            pushPlaybackConfig();
            pushAllUiState();
        } else if (kind == 17) {
            curViewMode = (a != 0) ? 1 : 0;
            if (curViewMode == 0) curPath = "";
            loadDirectory(curRoot, curPath);
        } else if (kind == 18) {
            refreshLocalVideos(false);
            connectServer(false);
        } else if (kind == 19) {
            refreshLocalVideos(LocalMediaScanner.LOCAL_ROOT_ID.equals(curRoot));
        } else if (kind == 20) {
            curLangMode = Math.max(0, Math.min(2, a));
            saveUiPrefs();
            rebuildRoots();
            pushSubtitleConfig();
            pushAllUiState();
        } else if (kind == 21) {
            curSubEnabled = (a != 0);
            saveUiPrefs();
            if (!curSubEnabled) clearSubtitleDisplay();
            pushSubtitleConfig();
            pushAllUiState();
            updateActiveSubtitleFrame();
        } else if (kind == 22) {
            if (subManager != null) {
                clearSubtitleDisplay();
                subManager.selectTrack(a);
            }
        } else if (kind == 23) {
            if (inPlayer && player != null && subManager != null) {
                curSubEnabled = true;
                saveUiPrefs();
                pushSubtitleConfig();
                subManager.triggerGenerate(Math.max(0L, player.getCurrentPosition()));
            }
        } else if (kind == 24) {
            if (subManager != null) {
                subManager.cancelGenerate();
            }
        } else if (kind == 25) {
            float d = (float) Math.max(0.20, Math.min(4.50, b));
            if (curProj == 1 || curProj == 2) {
                curSubDistVr = d;
            } else {
                curSubDist = d;
            }
            saveUiPrefs();
            pushSubtitleConfig();
        } else if (kind == 26) {
            curSubHeightDeg = (float) Math.max(-30.0, Math.min(10.0, b));
            saveUiPrefs();
            pushSubtitleConfig();
        } else if (kind == 27) {
            curSubScale = (float) Math.max(0.7, Math.min(1.5, b));
            saveUiPrefs();
            pushSubtitleConfig();
        } else if (kind == 28) {
            curSubOffsetSec = (float) Math.max(-5.0, Math.min(5.0, b));
            saveUiPrefs();
            pushSubtitleConfig();
            updateActiveSubtitleFrame();
        } else if (kind == 29) {
            if (netSources != null) {
                netSources.discoverDlna(() -> mainHandler.post(() -> {
                    rebuildRoots();
                    pushAllUiState();
                }));
            }
        } else if (kind == 30) {
            curSubStyle = Math.max(0, Math.min(2, a));
            saveUiPrefs();
            pushSubtitleConfig();
            lastRenderedSubKey = "";
            updateActiveSubtitleFrame();
        } else if (kind == 31) {
            curSubFollow = (a != 0) ? 1 : 0;
            saveUiPrefs();
            pushSubtitleConfig();
        } else if (kind == 32) {
            curEnvMode = Math.max(0, Math.min(2, a));
            saveUiPrefs();
            pushVisionConfig();
            pushAllUiState();
        } else if (kind == 33) {
            curImmersion = (float) Math.max(0.0, Math.min(1.0, b));
            saveUiPrefs();
            pushVisionConfig();
        } else if (kind == 34) {
            curCinemaCurved = (a != 0);
            saveUiPrefs();
            pushVisionConfig();
            pushAllUiState();
        } else if (kind == 35) {
            curSeatPreset = Math.max(0, Math.min(3, a));
            if (curSeatPreset == 1) curDistance = 1.75f;
            else if (curSeatPreset == 2) curDistance = 2.40f;
            else if (curSeatPreset == 3) curDistance = 3.35f;
            saveUiPrefs();
            pushPlaybackConfig();
            pushVisionConfig();
            pushAllUiState();
        } else if (kind == 36) {
            curSoftEdge = (a != 0);
            saveUiPrefs();
            pushVisionConfig();
            pushAllUiState();
        } else if (kind == 37) {
            if (appUpdater != null) appUpdater.checkAsync();
        } else if (kind == 38) {
            if (appUpdater != null) appUpdater.downloadAndInstallAsync();
        } else if (kind == 39) {
            curSuperRes = Math.max(0, Math.min(2, a));
            saveUiPrefs();
            updateActiveVideoSurface(false);
            pushAllUiState();
        } else if (kind == 40) {
            curSubFocusMode = Math.max(0, Math.min(2, a));
            saveUiPrefs();
            pushSubtitleConfig();
            pushAllUiState();
        }
    }

    private boolean isEnglishUi() {
        if (curLangMode == 1) return false;
        if (curLangMode == 2) return true;
        String lang = Locale.getDefault().getLanguage();
        return lang == null || !lang.toLowerCase(Locale.US).startsWith("zh");
    }

    private float activeSubDist() {
        return (curProj == 1 || curProj == 2) ? curSubDistVr : curSubDist;
    }

    private void pushSubtitleConfig() {
        int trackIdx = subManager != null ? subManager.getSelectedTrackIdx() : -1;
        int jobProg = subManager != null ? subManager.getJobProgress() : -1;
        boolean aiReady = subManager != null && subManager.isAiReady();
        nativeSetSubtitleConfig(
                curSubEnabled,
                trackIdx,
                activeSubDist(),
                curSubHeightDeg,
                curSubScale,
                curSubOffsetSec,
                jobProg,
                aiReady,
                curLangMode,
                isEnglishUi(),
                curSubStyle,
                curSubFollow,
                curSubFocusMode,
                lastAutoSubDist > 0.1f ? lastAutoSubDist : 0.0f
        );
    }

    private void loadDepthForCurrentPart() {
        if (subManager == null || activeEntry == null || !inPlayer) return;
        if ((curProj == 1 || curProj == 2) && (curStereo == 1 || curStereo == 2)) {
            subManager.loadDepthCurve(activeEntry.rootId, getCurrentPartRelPath(), curStereo);
        }
    }

    private void clearSubtitleDisplay() {
        lastRenderedSubKey = "";
        nativeUpdateSubtitleBitmap(null, 0, 0, false);
    }

    private String getCurrentPartRelPath() {
        if (activeEntry == null) return "";
        int idx = player != null ? player.getCurrentMediaItemIndex() : 0;
        if (activeEntry.partPaths != null && idx >= 0 && idx < activeEntry.partPaths.size()) {
            return activeEntry.partPaths.get(idx);
        }
        return activeEntry.relPath != null ? activeEntry.relPath : "";
    }

    private void loadSubtitlesForCurrentPart() {
        if (subManager == null || activeEntry == null || !inPlayer) return;
        int idx = player != null ? player.getCurrentMediaItemIndex() : 0;
        lastSubPartIdx = idx;
        lastAutoSubDist = -1.0f;
        subManager.loadForPart(activeEntry.rootId, getCurrentPartRelPath(), idx);
        loadDepthForCurrentPart();
    }

    private void updateActiveSubtitleFrame() {
        if (!inPlayer || player == null || subManager == null || subRenderer == null || !curSubEnabled) {
            if (!lastRenderedSubKey.isEmpty()) clearSubtitleDisplay();
            return;
        }
        long rawPosMs = Math.max(0L, player.getCurrentPosition());
        if (curSubFocusMode == 0 && (curProj == 1 || curProj == 2)) {
            float d = subManager.findDepthAt(rawPosMs);
            if (d > 0.1f && Math.abs(d - lastAutoSubDist) > 0.02f) {
                lastAutoSubDist = d;
                pushSubtitleConfig();
            }
        }
        long posMs = rawPosMs + Math.round(curSubOffsetSec * 1000.0);
        SubtitleManager.SubCue cue = subManager.findCueAt(posMs);
        if (cue == null) {
            if (!lastRenderedSubKey.isEmpty()) clearSubtitleDisplay();
            return;
        }
        String key = curSubStyle + "\n" + cue.text + "\n" + cue.subText;
        if (key.equals(lastRenderedSubKey)) return;
        lastRenderedSubKey = key;
        byte[] rgba = subRenderer.render(cue.text, cue.subText, curSubStyle);
        if (rgba != null) {
            nativeUpdateSubtitleBitmap(rgba, SubtitleRenderer.WIDTH, SubtitleRenderer.HEIGHT, true);
        } else {
            nativeUpdateSubtitleBitmap(null, 0, 0, false);
        }
    }

    private void saveUiPrefs() {
        if (uiPrefs == null) return;
        uiPrefs.edit()
                .putInt("hz_mode", curHzMode)
                .putBoolean("force_mono", curForceMono)
                .putFloat("pitch_deg", curPitch)
                .putFloat("distance_m", curDistance)
                .putInt("ui_lang", curLangMode)
                .putBoolean("sub_enabled", curSubEnabled)
                .putFloat("sub_dist_v2", curSubDist)
                .putFloat("sub_dist_vr180", curSubDistVr)
                .putFloat("sub_height_deg", curSubHeightDeg)
                .putFloat("sub_scale", curSubScale)
                .putFloat("sub_offset_sec", curSubOffsetSec)
                .putInt("sub_style", curSubStyle)
                .putInt("sub_follow", curSubFollow)
                .putInt("sub_focus_mode", curSubFocusMode)
                .putInt("super_res_mode", curSuperRes)
                .putInt("env_mode", curEnvMode)
                .putFloat("immersion", curImmersion)
                .putBoolean("cinema_curved", curCinemaCurved)
                .putInt("seat_preset", curSeatPreset)
                .putBoolean("soft_edge", curSoftEdge)
                .apply();
    }

    private static int inferSeatPreset(float d) {
        if (Math.abs(d - 1.75f) < 0.08f) return 1;
        if (Math.abs(d - 2.40f) < 0.08f) return 2;
        if (Math.abs(d - 3.35f) < 0.08f) return 3;
        return 0;
    }

    private void pushVisionConfig() {
        nativeSetVisionConfig(curEnvMode, curImmersion, curCinemaCurved, curSeatPreset, curSoftEdge);
    }

    private String buildScrubBaseUrl() {
        if (!inPlayer || activeEntry == null) return "";
        if (LocalMediaScanner.LOCAL_ROOT_ID.equals(activeEntry.rootId)) {
            if (activeEntry.mediaUrl != null && !activeEntry.mediaUrl.isEmpty()) {
                return "local_scrub://" + activeEntry.mediaUrl + "|t=";
            }
            return "";
        }
        if (netSources != null && netSources.isNetworkRoot(activeEntry.rootId)) {
            return "";
        }
        if (!pcServerOnline) return "";
        try {
            String r = URLEncoder.encode(activeEntry.rootId != null ? activeEntry.rootId : "", StandardCharsets.UTF_8.name());
            String p = URLEncoder.encode(getCurrentPartRelPath(), StandardCharsets.UTF_8.name());
            return api.resolveUrl("/api/scrub?root=" + r + "&path=" + p + "&t=");
        } catch (Throwable ignored) {
            return "";
        }
    }

    private void rebuildRoots() {
        List<MediaApiClient.RootInfo> next = new ArrayList<>();
        int pcTotal = 0;
        for (MediaApiClient.RootInfo r : pcRoots) {
            if (!LocalMediaScanner.LOCAL_ROOT_ID.equals(r.id)) {
                pcTotal += Math.max(0, r.videoCount);
            }
        }
        boolean en = isEnglishUi();
        MediaApiClient.RootInfo allRoot = new MediaApiClient.RootInfo();
        allRoot.id = ALL_ROOT_ID;
        allRoot.label = en ? "All Videos" : "全部视频";
        allRoot.videoCount = pcTotal + localEntries.size();
        next.add(allRoot);

        MediaApiClient.RootInfo recRoot = new MediaApiClient.RootInfo();
        recRoot.id = RECENT_ROOT_ID;
        recRoot.label = en ? "Recent" : "最近观看";
        recRoot.videoCount = allRecentEntries.size();
        next.add(recRoot);

        for (MediaApiClient.RootInfo r : pcRoots) {
            if (!LocalMediaScanner.LOCAL_ROOT_ID.equals(r.id)) {
                next.add(r);
            }
        }
        MediaApiClient.RootInfo localRoot = new MediaApiClient.RootInfo();
        localRoot.id = LocalMediaScanner.LOCAL_ROOT_ID;
        localRoot.label = en ? "On Quest" : LocalMediaScanner.LOCAL_ROOT_LABEL;
        localRoot.videoCount = localEntries.size();
        next.add(localRoot);
        if (netSources != null) {
            next.addAll(netSources.buildRootTabs());
        }
        roots = next;
    }

    private void rebuildAllEntries() {
        List<MediaApiClient.MediaEntry> merged = new ArrayList<>(pcAllEntries.size() + localEntries.size());
        merged.addAll(pcAllEntries);
        merged.addAll(localEntries);
        merged.sort((a, b) -> Long.compare(b.mtime, a.mtime));
        curEntries = merged;
        for (MediaApiClient.MediaEntry e : curEntries) {
            entryIndex.put(e.rootId + "/" + e.relPath, e);
        }
    }

    private void refreshLocalVideos(boolean showInGrid) {
        if (localScanner == null) return;
        localPool.execute(() -> {
            List<MediaApiClient.MediaEntry> scanned = localScanner.scanVideos(() -> {
                mainHandler.removeCallbacks(localThumbRefresh);
                mainHandler.postDelayed(localThumbRefresh, 350L);
            });
            mainHandler.post(() -> {
                localEntries = scanned;
                for (MediaApiClient.MediaEntry e : localEntries) {
                    entryIndex.put(e.rootId + "/" + e.relPath, e);
                }
                mergeRecentEntries();
                rebuildRoots();
                if (LocalMediaScanner.LOCAL_ROOT_ID.equals(curRoot)) {
                    curEntries = localEntries;
                    statusMsg = localEntries.isEmpty() ? (isEnglishUi() ? "No local videos found on Quest" : "本机未找到视频文件") : "";
                } else if (ALL_ROOT_ID.equals(curRoot) && (showInGrid || !pcServerOnline || !pcAllEntries.isEmpty())) {
                    rebuildAllEntries();
                } else if (RECENT_ROOT_ID.equals(curRoot)) {
                    curEntries = allRecentEntries;
                }
                pushAllUiState();
            });
        });
    }

    private void mergeRecentEntries() {
        List<MediaApiClient.MediaEntry> merged = new ArrayList<>();
        if (localScanner != null) {
            merged.addAll(localScanner.recentLocal(localEntries, 24));
        }
        for (MediaApiClient.MediaEntry e : pcRecentEntries) {
            if (merged.size() >= 24) break;
            merged.add(e);
        }
        allRecentEntries = merged;
        recentEntries = merged.size() > 3 ? new ArrayList<>(merged.subList(0, 3)) : new ArrayList<>(merged);
        for (MediaApiClient.MediaEntry e : allRecentEntries) {
            entryIndex.put(e.rootId + "/" + e.relPath, e);
        }
        rebuildRoots();
    }

    private void connectServer(boolean forceDiscover) {
        pcConnState = 2;
        pcConnError = "";
        if (!LocalMediaScanner.LOCAL_ROOT_ID.equals(curRoot) && !SETTINGS_ROOT_ID.equals(curRoot)) {
            statusMsg = isEnglishUi() ? "Searching LAN for PrismVR PC Server..." : "正在搜索局域网 PC 媒体服务...";
        }
        pushAllUiState();
        api.connectAndPing(forceDiscover, (res, err) -> mainHandler.post(() -> {
            if (res == null) {
                pcServerOnline = false;
                pcConnState = 0;
                if ("ERR_SERVER_NOT_FOUND".equals(err)) {
                    pcConnError = isEnglishUi()
                            ? "PrismVR PC Server not found on LAN. Run prism-server on your PC."
                            : "局域网内未发现 PrismVR PC 服务，请先在电脑运行 prism-server";
                } else {
                    pcConnError = err != null ? err : (isEnglishUi() ? "Connection failed" : "连接失败");
                }
                rebuildRoots();
                if (ALL_ROOT_ID.equals(curRoot) && !localEntries.isEmpty()) {
                    rebuildAllEntries();
                    statusMsg = "";
                } else if (!LocalMediaScanner.LOCAL_ROOT_ID.equals(curRoot) && !SETTINGS_ROOT_ID.equals(curRoot)) {
                    statusMsg = pcConnError;
                }
                pushAllUiState();
                return;
            }
            pcServerOnline = true;
            pcConnState = 1;
            pcServerName = res.serverName != null ? res.serverName : "PC";
            pcServerUrl = res.serverUrl != null ? res.serverUrl : api.getBaseUrl();
            pcConnMethod = res.connMethod != null ? res.connMethod : "udp";
            pcPingMs = res.pingMs;
            pcConnError = "";
            pcRoots = res.roots;
            rebuildRoots();
            if (netSources != null) {
                netSources.syncFromPcServer(api.getBaseUrl(), () -> mainHandler.post(() -> {
                    rebuildRoots();
                    pushAllUiState();
                }));
            }
            if (!LocalMediaScanner.LOCAL_ROOT_ID.equals(curRoot) && !SETTINGS_ROOT_ID.equals(curRoot)
                    && (netSources == null || !netSources.isNetworkRoot(curRoot))) {
                boolean hasCur = false;
                for (MediaApiClient.RootInfo r : roots) {
                    if (r.id.equals(curRoot)) hasCur = true;
                }
                if (!hasCur) curRoot = ALL_ROOT_ID;
                statusMsg = "";
                loadDirectory(curRoot, curPath);
            } else {
                pushAllUiState();
            }
            loadRecent();
        }));
    }

    private void loadDirectory(String rootId, String relPath) {
        final long seq = ++loadSeq;
        if (SETTINGS_ROOT_ID.equals(rootId)) {
            curRoot = SETTINGS_ROOT_ID;
            curPath = "";
            statusMsg = "";
            pushAllUiState();
            return;
        }
        if (netSources != null && netSources.isNetworkRoot(rootId)) {
            curRoot = rootId;
            curPath = relPath != null ? relPath : "";
            statusMsg = isEnglishUi() ? "Loading network share..." : "正在加载网络媒体源...";
            pushAllUiState();
            netSources.listDirectory(rootId, curPath, (list, err) -> mainHandler.post(() -> {
                if (seq != loadSeq || !rootId.equals(curRoot)) return;
                if (err != null) {
                    curEntries = new ArrayList<>();
                    statusMsg = err;
                } else {
                    curEntries = list != null ? list : new ArrayList<>();
                    for (MediaApiClient.MediaEntry e : curEntries) {
                        entryIndex.put(e.rootId + "/" + e.relPath, e);
                    }
                    statusMsg = curEntries.isEmpty() ? (isEnglishUi() ? "Empty folder" : "当前目录没有视频") : "";
                }
                pushAllUiState();
            }));
            return;
        }
        if (LocalMediaScanner.LOCAL_ROOT_ID.equals(rootId)) {
            curRoot = LocalMediaScanner.LOCAL_ROOT_ID;
            curPath = "";
            curEntries = localEntries;
            statusMsg = localEntries.isEmpty() ? (isEnglishUi() ? "No local videos found on Quest" : "本机未找到视频文件") : "";
            pushAllUiState();
            refreshLocalVideos(true);
            return;
        }
        if (RECENT_ROOT_ID.equals(rootId)) {
            curRoot = RECENT_ROOT_ID;
            curPath = "";
            curEntries = allRecentEntries;
            statusMsg = "";
            pushAllUiState();
            loadRecent();
            return;
        }
        if (ALL_ROOT_ID.equals(rootId)) {
            curRoot = ALL_ROOT_ID;
            curPath = "";
            if (!pcAllEntries.isEmpty() || !pcServerOnline) {
                rebuildAllEntries();
            }
            statusMsg = "";
            pushAllUiState();
            if (!pcServerOnline) {
                return;
            }
            api.listFolder(ALL_ROOT_ID, "", true, (lr, err) -> mainHandler.post(() -> {
                if (seq != loadSeq) return;
                if (lr == null) {
                    statusMsg = err != null ? err : "加载全部视频失败";
                    pushAllUiState();
                    return;
                }
                pcAllEntries = lr.entries;
                if (ALL_ROOT_ID.equals(curRoot)) {
                    rebuildAllEntries();
                    statusMsg = "";
                }
                pushAllUiState();
            }));
            return;
        }
        boolean wantFlat = (curViewMode == 0) && (relPath == null || relPath.isEmpty());
        curRoot = rootId;
        curPath = wantFlat ? "" : (relPath != null ? relPath : "");
        pushAllUiState();
        api.listFolder(rootId, curPath, wantFlat, (lr, err) -> mainHandler.post(() -> {
            if (seq != loadSeq) return;
            if (lr == null) {
                statusMsg = err != null ? err : "加载目录失败";
                pushAllUiState();
                return;
            }
            curRoot = lr.root;
            curPath = lr.path;
            curEntries = lr.entries;
            for (MediaApiClient.MediaEntry e : curEntries) {
                entryIndex.put(e.rootId + "/" + e.relPath, e);
            }
            statusMsg = "";
            pushAllUiState();
        }));
    }

    private void loadRecent() {
        api.fetchRecent(24, (list, err) -> mainHandler.post(() -> {
            if (list != null) {
                pcRecentEntries = list;
                mergeRecentEntries();
                if (RECENT_ROOT_ID.equals(curRoot)) {
                    curEntries = allRecentEntries;
                }
                pushAllUiState();
            }
        }));
    }

    private void navigateUpInLibrary() {
        if (inPlayer || curPath == null || curPath.isEmpty()) return;
        int slash = curPath.lastIndexOf('/');
        curPath = slash > 0 ? curPath.substring(0, slash) : "";
        loadDirectory(curRoot, curPath);
    }

    private void startPlayback(String rootId, String relPath, String title, int proj, int stereo, double resumeSec) {
        if (player == null) return;
        String key = rootId + "/" + relPath;
        MediaApiClient.MediaEntry e = entryIndex.get(key);
        if (e == null) {
            e = new MediaApiClient.MediaEntry();
            e.rootId = rootId;
            e.relPath = relPath;
            e.name = title;
            e.mediaUrl = "/api/media?root=" + rootId + "&path=" + relPath;
            e.parts = 1;
        }
        activeEntry = e;
        inPlayer = true;
        curProjAuto = true;
        curProj = proj;
        curStereo = stereo;
        curSwapEyes = false;
        totalDroppedFrames = 0L;
        videoFps = 60.0f;
        boolean isLocal = LocalMediaScanner.LOCAL_ROOT_ID.equals(e.rootId);
        videoBitrateMbps = (e.size > 0 && e.durationSec > 1.0)
                ? (int) Math.max(1L, Math.round((e.size * 8.0) / e.durationSec / 1_000_000.0))
                : 0;
        stutter.updateRates(videoBitrateMbps, isLocal ? 9999 : netBandwidthMbps);
        curVideoW = e.width;
        curVideoH = e.height;
        nativeSetVideoSize(e.width, e.height);

        long now = SystemClock.elapsedRealtime();
        stutter.resetForPlayback(now);

        if (httpDataSourceFactory != null && netSources != null) {
            httpDataSourceFactory.setDefaultRequestProperties(netSources.authHeadersForRoot(e.rootId));
        }

        List<MediaItem> playlist = new ArrayList<>();
        if (isLocal) {
            playlist.add(MediaItem.fromUri(Uri.parse(e.mediaUrl)));
        } else if (e.mediaUrl != null && (e.mediaUrl.startsWith("http://") || e.mediaUrl.startsWith("https://"))) {
            playlist.add(MediaItem.fromUri(Uri.parse(e.mediaUrl)));
        } else if (e.partMediaUrls != null && e.partMediaUrls.size() > 1) {
            for (String u : e.partMediaUrls) {
                playlist.add(MediaItem.fromUri(api.resolveUrl(u)));
            }
        } else {
            playlist.add(MediaItem.fromUri(api.resolveUrl(e.mediaUrl)));
        }

        player.stop();
        player.clearMediaItems();
        player.setMediaItems(playlist);
        updateActiveVideoSurface(true);

        double startSec = resumeSec > 10.0 ? resumeSec : (e.progressMs > 10_000L ? e.progressMs / 1000.0 : 0.0);
        if (e.durationSec > 30.0 && startSec >= e.durationSec - 15.0) {
            startSec = 0.0;
        }
        if (startSec > 10.0) {
            seekPlaylistTarget(startSec);
            restartHintUntilMs = now + 5000L;
        } else {
            restartHintUntilMs = 0L;
        }

        player.prepare();
        player.setPlayWhenReady(true);
        if ("spatial_mvhevc".equals(e.projection) || (curProj == 0 && curStereo != 0)) {
            curSoftEdge = true;
        }
        clearSubtitleDisplay();
        loadSubtitlesForCurrentPart();
        pushPlaybackConfig();
        pushVisionConfig();
        pushSubtitleConfig();
        pushRuntimeSnapshot();
        pushAllUiState();
    }

    private void seekPlaylistTarget(double targetSec) {
        if (player == null || activeEntry == null) return;
        if (activeEntry.parts <= 1 || activeEntry.partDurations == null || activeEntry.partDurations.size() != activeEntry.parts) {
            player.seekTo(Math.max(0L, (long) (targetSec * 1000.0)));
            return;
        }
        double acc = 0.0;
        for (int i = 0; i < activeEntry.parts; i++) {
            double d = activeEntry.partDurations.get(i);
            if (d > 0.0 && (acc + d > targetSec || i == activeEntry.parts - 1)) {
                player.seekTo(i, Math.max(0L, (long) ((targetSec - acc) * 1000.0)));
                return;
            }
            acc += Math.max(0.0, d);
        }
        player.seekTo(0, Math.max(0L, (long) (targetSec * 1000.0)));
    }

    private void togglePlay() {
        if (player == null || !inPlayer) return;
        player.setPlayWhenReady(!player.getPlayWhenReady());
        pushRuntimeSnapshot();
    }

    private void seekAbsolute(double sec) {
        if (player == null || !inPlayer) return;
        stutter.onSeek(SystemClock.elapsedRealtime());
        double dur = getTotalDurationSec();
        double target = Math.max(0.0, sec);
        if (dur > 2.0 && target > dur - 1.0) target = dur - 1.0;
        seekPlaylistTarget(target);
        pushRuntimeSnapshot();
    }

    private void seekRelative(double deltaSec) {
        if (player == null || !inPlayer) return;
        double cur = getTotalPositionSec();
        double dur = getTotalDurationSec();
        double next = Math.max(0.0, cur + deltaSec);
        if (dur > 1.0 && next > dur - 1.0) next = dur - 1.0;
        seekAbsolute(next);
    }

    private void stopPlaybackToLibrary() {
        saveCurrentProgress();
        wasPlayingBeforePause = false;
        if (player != null) {
            player.setPlayWhenReady(false);
            player.stop();
            player.clearMediaItems();
        }
        inPlayer = false;
        activeEntry = null;
        restartHintUntilMs = 0L;
        lastSubPartIdx = -1;
        if (subManager != null) subManager.reset();
        clearSubtitleDisplay();
        pushSubtitleConfig();
        nativeSetPlayerActive(false, false, 0.0, 0.0, false, false, false);
        loadRecent();
        loadDirectory(curRoot, curPath);
        pushAllUiState();
    }

    private double getTotalPositionSec() {
        if (player == null) return 0.0;
        double curMs = Math.max(0L, player.getCurrentPosition());
        if (activeEntry != null && activeEntry.parts > 1 && activeEntry.partDurations != null) {
            int idx = player.getCurrentMediaItemIndex();
            double before = 0.0;
            for (int i = 0; i < idx && i < activeEntry.partDurations.size(); i++) {
                before += Math.max(0.0, activeEntry.partDurations.get(i));
            }
            return before + curMs / 1000.0;
        }
        return curMs / 1000.0;
    }

    private double getTotalDurationSec() {
        if (activeEntry != null && activeEntry.durationSec > 1.0) {
            return activeEntry.durationSec;
        }
        if (player != null && player.getDuration() > 0) {
            return player.getDuration() / 1000.0;
        }
        return 0.0;
    }

    private void applyAutoProjection(MediaApiClient.MediaEntry entry, int w, int h) {
        int[] ps = parseProjectionCode(entry.projection, w, h);
        curProj = ps[0];
        curStereo = ps[1];
        pushPlaybackConfig();
        pushSubtitleConfig();
        loadDepthForCurrentPart();
    }

    private void pushPlaybackConfig() {
        nativeSetPlaybackConfig(curProj, curStereo, curDistance, curPitch, curSwapEyes, curForceMono);
    }

    private void saveCurrentProgress() {
        if (!inPlayer || activeEntry == null || player == null) return;
        long posMs = (long) (getTotalPositionSec() * 1000.0);
        long durMs = (long) (getTotalDurationSec() * 1000.0);
        String projStr = curProjAuto ? "" : encodeProjectionCode(curProj, curStereo);
        if (LocalMediaScanner.LOCAL_ROOT_ID.equals(activeEntry.rootId)) {
            if (localScanner != null) localScanner.saveState(activeEntry.relPath, posMs, projStr);
        } else {
            api.saveProgress(activeEntry.rootId, activeEntry.relPath, posMs, durMs, projStr);
        }
    }

    private void pushRuntimeSnapshot() {
        if (!inPlayer || player == null) return;
        long now = SystemClock.elapsedRealtime();
        StutterDetector.Status st = stutter.evaluate(now, videoFps, isEnglishUi());
        double pos = getTotalPositionSec();
        double dur = getTotalDurationSec();
        boolean playing = player.getPlayWhenReady() && player.getPlaybackState() != Player.STATE_ENDED;
        boolean showRestart = restartHintUntilMs > now;
        nativeSetPlayerActive(true, playing, pos, dur, showRestart, st.active(), !st.pillText.isEmpty());
        pushAllUiState(st);
    }

    private void pushAllUiState() {
        listCacheDirty = true;
        StutterDetector.Status st = inPlayer
                ? stutter.evaluate(SystemClock.elapsedRealtime(), videoFps, isEnglishUi())
                : new StutterDetector.Status(StutterDetector.Cause.NONE, "", "");
        pushAllUiState(st);
    }

    private String localizedConnMethod() {
        boolean en = isEnglishUi();
        if ("cached".equals(pcConnMethod)) {
            return en ? "Cached Direct" : "缓存直连";
        }
        if ("udp".equals(pcConnMethod) || pcConnMethod == null || pcConnMethod.isEmpty()) {
            return en ? "UDP Auto-Discovery" : "UDP 局域网自动发现";
        }
        return pcConnMethod;
    }

    private void pushAllUiState(StutterDetector.Status st) {
        if (listCacheDirty) {
            cachedRootsText = serializeRoots();
            cachedEntriesText = serializeEntries(curEntries);
            cachedRecentText = serializeEntries(recentEntries);
            listCacheDirty = false;
        }
        String partLabel = "";
        if (inPlayer && activeEntry != null && activeEntry.parts > 1 && player != null) {
            partLabel = (isEnglishUi() ? "Part " : "段 ") + (player.getCurrentMediaItemIndex() + 1) + "/" + activeEntry.parts;
        }
        String diagLine = buildDiagLine();
        String nowTitle = (activeEntry != null) ? activeEntry.name : "";
        boolean isNet = netSources != null && netSources.isNetworkRoot(curRoot);
        boolean viewOnline = pcServerOnline
                || isNet
                || LocalMediaScanner.LOCAL_ROOT_ID.equals(curRoot)
                || SETTINGS_ROOT_ID.equals(curRoot)
                || (ALL_ROOT_ID.equals(curRoot) && !localEntries.isEmpty())
                || (RECENT_ROOT_ID.equals(curRoot) && !allRecentEntries.isEmpty());
        int pcTotal = 0;
        for (MediaApiClient.RootInfo r : pcRoots) {
            pcTotal += Math.max(0, r.videoCount);
        }
        int netTotal = netSources != null ? netSources.getTotalCount() : 0;
        int dlnaTotal = netSources != null ? netSources.getDlnaCount() : 0;
        String connInfo = cleanField(pcServerName) + "\t"
                + cleanField(pcServerUrl) + "\t"
                + cleanField(localizedConnMethod()) + "\t"
                + pcPingMs + "\t"
                + pcTotal + "\t"
                + localEntries.size() + "\t"
                + cleanField(pcConnError) + "\t"
                + netTotal + "\t"
                + dlnaTotal;
        String subTracksRaw = subManager != null ? subManager.serializeTracks() : "";
        String subJobMsg = subManager != null ? subManager.getJobMessage() : "";
        String scrubBaseUrl = buildScrubBaseUrl();
        String updateInfoRaw = appUpdater != null ? appUpdater.serialize() : "";
        String[] next = new String[]{
                null,
                statusMsg != null ? statusMsg : "",
                cachedRootsText != null ? cachedRootsText : "",
                curRoot != null ? curRoot : "",
                curPath != null ? curPath : "",
                nowTitle != null ? nowTitle : "",
                cachedEntriesText != null ? cachedEntriesText : "",
                cachedRecentText != null ? cachedRecentText : "",
                partLabel != null ? partLabel : "",
                diagLine != null ? diagLine : "",
                st.shortBadge != null ? st.shortBadge : "",
                st.pillText != null ? st.pillText : "",
                connInfo != null ? connInfo : "",
                subTracksRaw != null ? subTracksRaw : "",
                subJobMsg != null ? subJobMsg : "",
                scrubBaseUrl != null ? scrubBaseUrl : "",
                updateInfoRaw != null ? updateInfoRaw : ""
        };
        boolean anyChanged = (viewOnline != lastPushedOnline)
                || (pcConnState != lastPushedConnState)
                || (curViewMode != lastPushedViewMode)
                || (curHzMode != lastPushedHzMode);
        String[] delta = new String[17];
        for (int i = 1; i <= 16; i++) {
            if (!next[i].equals(lastPushedText[i])) {
                delta[i] = next[i];
                lastPushedText[i] = next[i];
                anyChanged = true;
            }
        }
        if (!anyChanged) return;
        lastPushedOnline = viewOnline;
        lastPushedConnState = pcConnState;
        lastPushedViewMode = curViewMode;
        lastPushedHzMode = curHzMode;
        nativePushUiState(
                viewOnline,
                pcConnState,
                curViewMode,
                curHzMode,
                delta[1],
                delta[2],
                delta[3],
                delta[4],
                delta[5],
                delta[6],
                delta[7],
                delta[8],
                delta[9],
                delta[10],
                delta[11],
                delta[12],
                delta[13],
                delta[14],
                delta[15],
                delta[16]
        );
    }

    private String buildDiagLine() {
        if (!inPlayer || player == null) return "";
        long bufSec = Math.max(0L, (player.getBufferedPosition() - player.getCurrentPosition()) / 1000L);
        String br = videoBitrateMbps > 0 ? (videoBitrateMbps + " Mbps") : "--";
        boolean en = isEnglishUi();
        String srTag = usingSrSurface
                ? "FSR1"
                : (curSuperRes == 0 ? (en ? "SR Off" : "超分关") : (en ? "HW Sharp" : "硬件超清"));
        if (activeEntry != null && LocalMediaScanner.LOCAL_ROOT_ID.equals(activeEntry.rootId)) {
            return String.format(Locale.US,
                    en ? "Bitrate %s  ·  On Quest  ·  Buffer %d s  ·  Drops %d  ·  %d Hz  ·  %s"
                       : "码率 %s  ·  本机存储  ·  缓冲 %d s  ·  掉帧 %d  ·  %d Hz  ·  %s",
                    br, bufSec, totalDroppedFrames, actualHz, srTag);
        }
        String bw = netBandwidthMbps > 0 ? (netBandwidthMbps + " Mbps") : "--";
        return String.format(Locale.US,
                en ? "Bitrate %s  ·  Net %s  ·  Buffer %d s  ·  Drops %d  ·  %d Hz  ·  %s"
                   : "码率 %s  ·  网速 %s  ·  缓冲 %d s  ·  掉帧 %d  ·  %d Hz  ·  %s",
                br, bw, bufSec, totalDroppedFrames, actualHz, srTag);
    }

    private String serializeRoots() {
        StringBuilder sb = new StringBuilder();
        for (MediaApiClient.RootInfo r : roots) {
            sb.append(cleanField(r.id)).append('\t')
                    .append(cleanField(r.label)).append('\t')
                    .append(Math.max(0, r.videoCount)).append('\n');
        }
        return sb.toString();
    }

    private String serializeEntries(List<MediaApiClient.MediaEntry> list) {
        StringBuilder sb = new StringBuilder();
        for (MediaApiClient.MediaEntry e : list) {
            int[] ps = parseProjectionCode(e.projection, e.width, e.height);
            sb.append(e.isDir ? "D" : "F").append('\t')
                    .append(cleanField(e.name)).append('\t')
                    .append(cleanField(e.relPath)).append('\t')
                    .append(cleanField(api.resolveUrl(e.thumbUrl))).append('\t')
                    .append(formatSize(e.size)).append('\t')
                    .append(String.format(Locale.US, "%.1f", e.durationSec)).append('\t')
                    .append(String.format(Locale.US, "%.1f", e.progressMs / 1000.0)).append('\t')
                    .append(e.width).append('\t')
                    .append(e.height).append('\t')
                    .append(ps[0]).append('\t')
                    .append(ps[1]).append('\t')
                    .append(badgeFor(e.isDir, ps[0], ps[1], e.projection)).append('\t')
                    .append(e.isDir ? e.videoCount : e.parts).append('\t')
                    .append(cleanField(e.rootId)).append('\t')
                    .append(e.hasSub ? "1" : "0").append('\n');
        }
        return sb.toString();
    }

    private static String cleanField(String s) {
        if (s == null) return "";
        return s.replace('\t', ' ').replace('\n', ' ').replace('\r', ' ');
    }

    private static String formatSize(long bytes) {
        if (bytes <= 0) return "";
        double gb = bytes / (1024.0 * 1024.0 * 1024.0);
        if (gb >= 1.0) return String.format(Locale.US, "%.1f GB", gb);
        double mb = bytes / (1024.0 * 1024.0);
        return String.format(Locale.US, "%.0f MB", mb);
    }

    private String badgeFor(boolean isDir, int proj, int stereo, String rawProj) {
        boolean en = isEnglishUi();
        if (isDir) return en ? "Folder" : "文件夹";
        if ("spatial_mvhevc".equals(rawProj)) return en ? "Spatial 3D" : "空间视频";
        if (proj == 1 && stereo == 1) return "VR180 SBS";
        if (proj == 1 && stereo == 2) return "VR180 TB";
        if (proj == 1) return "VR180";
        if (proj == 2) return "360°";
        if (stereo == 1) return "3D SBS";
        if (stereo == 2) return "3D TB";
        return en ? "2D" : "2D 巨幕";
    }

    private static int[] parseProjectionCode(String code, int w, int h) {
        if (code == null) code = "";
        switch (code) {
            case "vr180_sbs": return new int[]{1, 1};
            case "vr180_ou": return new int[]{1, 2};
            case "vr360_sbs": return new int[]{2, 1};
            case "vr360_ou": return new int[]{2, 2};
            case "vr360_mono": return new int[]{2, 0};
            case "flat_sbs": return new int[]{0, 1};
            case "flat_ou": return new int[]{0, 2};
            case "spatial_mvhevc": return new int[]{0, 1};
            default:
                if (w >= 3840 && h > 0) {
                    double ar = (double) w / (double) h;
                    if (ar >= 1.92 && ar <= 2.08) return new int[]{1, 1};
                }
                return new int[]{0, 0};
        }
    }

    private static String encodeProjectionCode(int proj, int stereo) {
        if (proj == 1 && stereo == 2) return "vr180_ou";
        if (proj == 1) return "vr180_sbs";
        if (proj == 2 && stereo == 1) return "vr360_sbs";
        if (proj == 2 && stereo == 2) return "vr360_ou";
        if (proj == 2) return "vr360_mono";
        if (stereo == 1) return "flat_sbs";
        if (stereo == 2) return "flat_ou";
        return "flat_2d";
    }
}
