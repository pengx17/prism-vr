-keep class dev.pengx.prismvr.MainActivity {
    native <methods>;
    public void onVideoSurfaceCreated(android.view.Surface);
    public void onVideoSurfaceDestroyed();
    public void onActualHzChanged(int);
    public void onCompositorOverrun(int);
    public void onUiCommand(int, int, double, java.lang.String, java.lang.String, java.lang.String);
    public void onControllerAction(int, double);
}

-keep class dev.pengx.prismvr.PrismText {
    static <methods>;
}

-keep class dev.pengx.prismvr.PrismImages {
    static <methods>;
    native <methods>;
}

-keep class dev.pengx.prismvr.UpdateFileProvider { *; }
-keep class androidx.media3.** { *; }
-dontwarn androidx.media3.**

-keep class com.hierynomus.** { *; }
-dontwarn com.hierynomus.**
-dontwarn org.bouncycastle.**
-dontwarn org.slf4j.**
-dontwarn javax.security.**
-dontwarn javax.el.**
-dontwarn java.lang.management.**
