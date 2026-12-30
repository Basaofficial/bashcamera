package com.basa.bashcamera;

import android.content.Context;
import android.content.SharedPreferences;

final class Prefs {
    static final String[] CORNERS = {"Gore lijevo", "Gore desno", "Dolje desno", "Dolje lijevo"};
    static final String[] SIZES = {"Mala", "Srednja", "Velika"};
    static final float[] WIDTH = {0.20f, 0.27f, 0.35f};

    static SharedPreferences sp(Context c) { return c.getSharedPreferences("bashcamera", Context.MODE_PRIVATE); }

    static boolean hasAccount(Context c) { return !sp(c).getString("dev", "").isEmpty(); }
    static boolean on(Context c) { return sp(c).getBoolean("on", true); }
    static int corner(Context c) { return sp(c).getInt("corner", 2) & 3; }
    static int size(Context c) { return Math.max(0, Math.min(2, sp(c).getInt("size", 1))); }
    static boolean left(Context c) { int k = corner(c); return k == 0 || k == 3; }
    static boolean top(Context c) { return corner(c) < 2; }

    private Prefs() {}
}
