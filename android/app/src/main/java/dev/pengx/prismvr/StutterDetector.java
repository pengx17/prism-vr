package dev.pengx.prismvr;

public final class StutterDetector {
    public enum Cause {
        NONE,
        NETWORK,
        DECODE,
        COMPOSITOR
    }

    public static final class Status {
        public final Cause cause;
        public final String shortBadge;
        public final String pillText;

        Status(Cause cause, String shortBadge, String pillText) {
            this.cause = cause;
            this.shortBadge = shortBadge;
            this.pillText = pillText;
        }

        public boolean active() {
            return cause != Cause.NONE;
        }
    }

    public static final long SILENCE_MS = 3000L;
    public static final long HOLD_MS = 4000L;
    public static final long COOLDOWN_MS = 30000L;
    public static final long BUFFERING_THRESHOLD_MS = 300L;

    private long silenceUntilMs = 0L;
    private long bufferingSinceMs = -1L;

    private int droppedWindowFrames = 0;
    private long droppedWindowStartMs = 0L;
    private int compositorOverruns = 0;
    private long compositorWindowStartMs = 0L;

    private Cause activeCause = Cause.NONE;
    private long activeUntilMs = 0L;
    private final long[] cooldownUntilMs = new long[4];

    private int lastBitrateMbps = 0;
    private int lastBandwidthMbps = 0;

    public void resetForPlayback(long nowMs) {
        silenceUntilMs = nowMs + SILENCE_MS;
        bufferingSinceMs = -1L;
        droppedWindowFrames = 0;
        droppedWindowStartMs = nowMs;
        compositorOverruns = 0;
        compositorWindowStartMs = nowMs;
        activeCause = Cause.NONE;
        activeUntilMs = 0L;
        for (int i = 0; i < cooldownUntilMs.length; i++) {
            cooldownUntilMs[i] = 0L;
        }
    }

    public void onSeek(long nowMs) {
        silenceUntilMs = nowMs + SILENCE_MS;
        bufferingSinceMs = -1L;
        droppedWindowFrames = 0;
        droppedWindowStartMs = nowMs;
        compositorOverruns = 0;
        compositorWindowStartMs = nowMs;
    }

    public void onBufferingChanged(boolean buffering, long nowMs) {
        if (buffering) {
            if (bufferingSinceMs < 0L) bufferingSinceMs = nowMs;
        } else {
            bufferingSinceMs = -1L;
        }
    }

    public void onDroppedFrames(int count, long nowMs) {
        if (nowMs < silenceUntilMs || count <= 0) return;
        if (nowMs - droppedWindowStartMs > 1000L) {
            droppedWindowFrames = 0;
            droppedWindowStartMs = nowMs;
        }
        droppedWindowFrames += count;
    }

    public void onCompositorOverruns(int count, long nowMs) {
        if (nowMs < silenceUntilMs || count <= 0) return;
        if (nowMs - compositorWindowStartMs > 1000L) {
            compositorOverruns = 0;
            compositorWindowStartMs = nowMs;
        }
        compositorOverruns += count;
    }

    public void updateRates(int bitrateMbps, int bandwidthMbps) {
        if (bitrateMbps > 0) lastBitrateMbps = bitrateMbps;
        if (bandwidthMbps > 0) lastBandwidthMbps = bandwidthMbps;
    }

    public Status evaluate(long nowMs, float videoFps, boolean en) {
        return evaluateInternal(nowMs, videoFps, en);
    }

    public Status evaluate(long nowMs, float videoFps) {
        return evaluateInternal(nowMs, videoFps, false);
    }

    private Status evaluateInternal(long nowMs, float videoFps, boolean en) {
        if (nowMs < silenceUntilMs) {
            return format(Cause.NONE, en);
        }

        if (nowMs - droppedWindowStartMs > 1500L) {
            droppedWindowFrames = 0;
            droppedWindowStartMs = nowMs;
        }
        if (nowMs - compositorWindowStartMs > 1500L) {
            compositorOverruns = 0;
            compositorWindowStartMs = nowMs;
        }

        boolean netStutter = bufferingSinceMs >= 0L && (nowMs - bufferingSinceMs) >= BUFFERING_THRESHOLD_MS;
        int dropThresh = Math.max(5, Math.round((videoFps > 1f ? videoFps : 60f) * 0.08f));
        boolean decStutter = droppedWindowFrames >= dropThresh;
        boolean compStutter = compositorOverruns >= 3;

        Cause candidate = Cause.NONE;
        if (netStutter) candidate = Cause.NETWORK;
        else if (decStutter) candidate = Cause.DECODE;
        else if (compStutter) candidate = Cause.COMPOSITOR;

        if (candidate != Cause.NONE) {
            int cIdx = candidate.ordinal();
            boolean higherPriority = activeCause != Cause.NONE && cIdx < activeCause.ordinal();
            if (activeCause == candidate) {
                activeUntilMs = Math.max(activeUntilMs, nowMs + HOLD_MS);
            } else if ((activeCause == Cause.NONE || higherPriority) && nowMs >= cooldownUntilMs[cIdx]) {
                if (activeCause != Cause.NONE) {
                    cooldownUntilMs[activeCause.ordinal()] = nowMs + COOLDOWN_MS;
                }
                activeCause = candidate;
                activeUntilMs = nowMs + HOLD_MS;
            }
        } else if (activeCause != Cause.NONE && nowMs >= activeUntilMs) {
            cooldownUntilMs[activeCause.ordinal()] = nowMs + COOLDOWN_MS;
            activeCause = Cause.NONE;
            activeUntilMs = 0L;
        }

        return format(activeCause, en);
    }

    private Status format(Cause c, boolean en) {
        switch (c) {
            case NETWORK:
                String detail = (lastBandwidthMbps > 0 && lastBitrateMbps > 0)
                        ? ((en ? "Slow Network · " : "网络慢 · ") + lastBandwidthMbps + " / " + lastBitrateMbps + " Mbps")
                        : (en ? "Slow Network · Buffering" : "网络慢 · 正在缓冲");
                return new Status(c, en ? "Slow Net" : "网络慢", detail);
            case DECODE:
                return new Status(c, en ? "Decode Drop" : "解码过载", en ? "Dropped frames · Lower bitrate" : "解码掉帧 · 建议降码率");
            case COMPOSITOR:
                return new Status(c, en ? "Frame Drop" : "合成掉帧", en ? "Compositor drop · Lower Hz" : "合成掉帧 · 可降刷新率");
            default:
                return new Status(Cause.NONE, "", "");
        }
    }
}
