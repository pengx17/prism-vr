package dev.pengx.prismvr;

import org.json.JSONObject;

public final class NetworkSource {
    public String id = "";
    public String kind = "";
    public String label = "";
    public String host = "";
    public String share = "";
    public String path = "";
    public String username = "";
    public String password = "";
    public String apiKey = "";
    public String controlUrl = "";
    public String userId = "";
    public boolean ephemeral = false;

    public JSONObject toJson() {
        JSONObject o = new JSONObject();
        try {
            o.put("id", id);
            o.put("kind", kind);
            o.put("label", label);
            o.put("host", host);
            o.put("share", share);
            o.put("path", path);
            o.put("username", username);
            o.put("password", password);
            o.put("apiKey", apiKey);
        } catch (Exception ignored) {}
        return o;
    }

    public static NetworkSource fromJson(JSONObject o) {
        NetworkSource s = new NetworkSource();
        s.id = o.optString("id", "");
        s.kind = o.optString("kind", "").toLowerCase();
        s.label = o.optString("label", "");
        s.host = o.optString("host", "");
        s.share = o.optString("share", "");
        s.path = o.optString("path", "");
        s.username = o.optString("username", "");
        s.password = o.optString("password", "");
        s.apiKey = o.optString("apiKey", "");
        if (s.label.isEmpty()) {
            s.label = s.kind.toUpperCase() + " · " + s.host;
        }
        return s;
    }

    public static boolean isVideoName(String name) {
        if (name == null) return false;
        String low = name.toLowerCase();
        return low.endsWith(".mp4") || low.endsWith(".mkv") || low.endsWith(".mov")
                || low.endsWith(".webm") || low.endsWith(".avi") || low.endsWith(".m4v")
                || low.endsWith(".ts") || low.endsWith(".wmv");
    }

    public static String guessProjectionFromName(String name) {
        if (name == null) return "flat_2d";
        String low = name.toLowerCase();
        boolean is360 = low.contains("360") || low.contains("vr360");
        boolean is180 = low.contains("180") || low.contains("vr180") || low.contains("fisheye") || low.contains("mkx200");
        boolean isOU = low.contains("_tb") || low.contains("_ou") || low.contains("overunder") || low.contains("topbottom") || low.contains("3dv");
        boolean isSBS = low.contains("sbs") || low.contains("_lr") || low.contains("_rl") || low.contains("3dh");
        if (is180) return isOU ? "vr180_ou" : "vr180_sbs";
        if (is360) {
            if (isOU) return "vr360_ou";
            if (isSBS) return "vr360_sbs";
            return "vr360_mono";
        }
        if (isSBS) return "flat_sbs";
        if (isOU) return "flat_ou";
        return "flat_2d";
    }
}
