package com.basa.bashcamera;

import android.content.Context;
import android.content.SharedPreferences;
import java.util.Iterator;
import org.json.*;

/** Spremljene kamere i izgled prozora. Kamera je JSON onakav kakav pravi jezgro (core/cam.go). */
final class Prefs {
    static final String[] CORNERS = {"Gore lijevo", "Gore desno", "Dolje desno", "Dolje lijevo"};
    static final String[] SIZES = {"Mala", "Srednja", "Velika"};
    static final float[] WIDTH = {0.20f, 0.27f, 0.35f};
    static final String[] CLEAR = {"Isključena", "Malo", "Srednje", "Jako"};
    static final float[] ALPHA = {1f, 0.85f, 0.7f, 0.5f};

    private static boolean moved;

    static SharedPreferences sp(Context c) {
        SharedPreferences s = c.getSharedPreferences("bashcamera", Context.MODE_PRIVATE);
        if (!moved) {
            moved = true;
            old(c, s);
        }
        return s;
    }

    /** Do verzije 1.0.7 postojala je samo jedna kamera, s LSC naloga. */
    private static void old(Context c, SharedPreferences s) {
        if (s.contains("cams") || s.getString("dev", "").isEmpty()) return;
        put(c, new JSONArray().put(tuya(s.getString("region", ""), s.getString("user", ""), s.getString("pass", ""),
                s.getString("dev", ""), s.getString("name", ""))), s.getString("dev", ""));
        patch(c, s.getString("dev", ""), "", set("stage", s.getInt("stage", 0), "known", s.getBoolean("known", false)));
        s.edit().remove("region").remove("user").remove("pass").remove("dev").remove("name").remove("stage").remove("known").apply();
    }

    static JSONObject tuya(String region, String user, String pass, String dev, String name) {
        return set("id", dev, "kind", "tuya", "name", name, "region", region, "user", user, "pass", pass);
    }

    static JSONObject set(Object... kv) {
        JSONObject o = new JSONObject();
        try {
            for (int i = 0; i + 1 < kv.length; i += 2) o.put((String) kv[i], kv[i + 1]);
        } catch (JSONException ignored) {}
        return o;
    }

    // ---------- kamere ----------

    static JSONArray cams(Context c) {
        try { return new JSONArray(sp(c).getString("cams", "[]")); } catch (JSONException e) { return new JSONArray(); }
    }

    /** Izabrana kamera ili null. */
    static JSONObject cam(Context c) {
        JSONArray a = cams(c);
        String cur = sp(c).getString("cur", "");
        for (int i = 0; i < a.length(); i++) if (cur.equals(a.optJSONObject(i).optString("id"))) return a.optJSONObject(i);
        return a.optJSONObject(0);
    }

    static boolean hasCam(Context c) { return cams(c).length() > 0; }
    static boolean dahua(JSONObject cam) { return cam != null && cam.optString("kind").equals("dahua"); }

    /** Doda kamere ili osvježi postojeće s istim brojem, i izabere jednu. */
    static void put(Context c, JSONArray add, String cur) {
        JSONArray all = cams(c), out = new JSONArray();
        for (int i = 0; i < all.length(); i++) {
            JSONObject o = all.optJSONObject(i);
            boolean fresh = false;
            for (int k = 0; k < add.length(); k++) fresh |= add.optJSONObject(k).optString("id").equals(o.optString("id"));
            if (!fresh) out.put(o);
        }
        for (int k = 0; k < add.length(); k++) out.put(add.optJSONObject(k));
        sp(c).edit().putString("cams", out.toString()).putString("cur", cur).apply();
    }

    static void remove(Context c, String id) {
        JSONArray all = cams(c), out = new JSONArray();
        for (int i = 0; i < all.length(); i++) if (!all.optJSONObject(i).optString("id").equals(id)) out.put(all.optJSONObject(i));
        sp(c).edit().putString("cams", out.toString()).apply();
    }

    /** Upiše promjene u kameru; s datim serijskim brojem u sve kanale istog uređaja. */
    static void patch(Context c, String id, String serial, JSONObject set) {
        JSONArray all = cams(c);
        try {
            for (int i = 0; i < all.length(); i++) {
                JSONObject o = all.optJSONObject(i);
                if (!o.optString("id").equals(id) && (serial.isEmpty() || !o.optString("serial").equals(serial))) continue;
                for (Iterator<String> k = set.keys(); k.hasNext(); ) {
                    String key = k.next();
                    o.put(key, set.get(key));
                }
            }
        } catch (JSONException ignored) {}
        sp(c).edit().putString("cams", all.toString()).apply();
    }

    // ---------- prozor ----------

    static boolean on(Context c) { return sp(c).getBoolean("on", true); }
    static int corner(Context c) { return sp(c).getInt("corner", 2) & 3; }
    static int size(Context c) { return Math.max(0, Math.min(2, sp(c).getInt("size", 1))); }
    static int clear(Context c) { return sp(c).getInt("clear", 0) & 3; }
    static boolean left(Context c) { int k = corner(c); return k == 0 || k == 3; }
    static boolean top(Context c) { return corner(c) < 2; }

    private Prefs() {}
}
