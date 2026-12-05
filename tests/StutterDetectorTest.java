import dev.pengx.prismvr.StutterDetector;

public class StutterDetectorTest {
    private static void check(boolean cond, String msg) {
        if (!cond) throw new AssertionError(msg);
    }

    public static void main(String[] args) {
        StutterDetector d = new StutterDetector();
        d.resetForPlayback(1000L);
        d.updateRates(95, 40);

        d.onBufferingChanged(true, 1500L);
        check(!d.evaluate(2500L, 60f).active(), "silence window must suppress stutter");

        d.onBufferingChanged(false, 4000L);
        d.onBufferingChanged(true, 4100L);
        check(!d.evaluate(4300L, 60f).active(), "buffering under 300ms must not fire");

        StutterDetector.Status sNet = d.evaluate(4450L, 60f);
        check(sNet.cause == StutterDetector.Cause.NETWORK, "expected NETWORK cause");
        check(sNet.pillText.contains("40 / 95"), "expected rate details in pill");

        d.onBufferingChanged(false, 4500L);
        check(d.evaluate(8000L, 60f).cause == StutterDetector.Cause.NETWORK, "must hold for 4s");
        check(!d.evaluate(8500L, 60f).active(), "must clear after hold");

        d.onBufferingChanged(true, 9000L);
        check(!d.evaluate(9500L, 60f).active(), "cooldown must suppress repeat NETWORK alert");
        d.onBufferingChanged(false, 9600L);

        d.onDroppedFrames(6, 10000L);
        check(d.evaluate(10100L, 60f).cause == StutterDetector.Cause.DECODE, "decode stutter must fire independently");

        d.onSeek(11000L);
        d.onDroppedFrames(10, 12000L);
        check(!d.evaluate(12100L, 60f).active(), "seek silence window must suppress stutter");

        System.out.println("ALL_STUTTER_TESTS_PASSED");
    }
}
