package com.basa.bashcamera;

import android.app.Activity;
import android.os.*;
import android.view.*;
import android.widget.*;
import org.json.JSONObject;

/** Kamera preko cijelog ekrana; strelice na daljinskom je okreću, OK prelazi na sljedeću kameru. */
public class FullActivity extends Activity implements Core.Listener {
    private final Handler h = new Handler(Looper.getMainLooper());
    private TextView hint;
    private int held;

    @Override protected void onCreate(Bundle b) {
        super.onCreate(b);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON | WindowManager.LayoutParams.FLAG_FULLSCREEN);
        FrameLayout root = new FrameLayout(this);
        root.setBackgroundColor(0xFF000000);
        root.addView(new CamView(this, false), new FrameLayout.LayoutParams(-1, -1));
        hint = Ui.text(this, "", 17, Ui.INK, false);
        hint.setBackground(Ui.glass(this, 0xCC101012, 24));
        int p = Ui.dp(this, 12);
        hint.setPadding(p * 2, p, p * 2, p);
        FrameLayout.LayoutParams lp = new FrameLayout.LayoutParams(-2, -2, Gravity.BOTTOM | Gravity.CENTER_HORIZONTAL);
        lp.bottomMargin = Ui.dp(this, 32);
        root.addView(hint, lp);
        setContentView(root);
        root.setSystemUiVisibility(View.SYSTEM_UI_FLAG_FULLSCREEN | View.SYSTEM_UI_FLAG_HIDE_NAVIGATION | View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY);
        root.setOnClickListener(v -> next(1));
        help(6000);
    }

    private void help(int ms) {
        String s = Core.get(this).turns ? "Drži strelicu da se kamera okreće. " : "";
        if (Prefs.cams(this).length() > 1) s += "OK prelazi na sljedeću kameru. ";
        say(s + "Nazad izlazi.", ms);
    }

    private void next(int step) {
        stop();
        String name = Core.get(this).next(step);
        if (name == null) help(5000); else say(name, 4000);
    }

    private final Runnable clear = () -> hint.animate().alpha(0).setDuration(300).start();

    private void say(String s, int ms) {
        hint.animate().cancel();
        hint.setText(s);
        hint.setAlpha(1);
        h.removeCallbacks(clear);
        h.postDelayed(clear, ms);
    }

    @Override protected void onStart() {
        super.onStart();
        Core.get(this).add(this);
        Core.get(this).want("full", true); // prvo ovo, da se veza s kamerom ne prekida
        OverlayService.hide("full", true);
        Core.get(this).ptz("ready");
    }

    @Override protected void onStop() {
        super.onStop();
        stop();
        Core.get(this).remove(this);
        OverlayService.hide("full", false);
        Core.get(this).want("full", false);
    }

    private static String dir(int key) {
        switch (key) {
            case KeyEvent.KEYCODE_DPAD_UP: return "UP";
            case KeyEvent.KEYCODE_DPAD_DOWN: return "DOWN";
            case KeyEvent.KEYCODE_DPAD_LEFT: return "LEFT";
            case KeyEvent.KEYCODE_DPAD_RIGHT: return "RIGHT";
            default: return null;
        }
    }

    @Override public boolean onKeyDown(int key, KeyEvent e) {
        boolean ok = key == KeyEvent.KEYCODE_DPAD_CENTER || key == KeyEvent.KEYCODE_ENTER;
        if (ok || key == KeyEvent.KEYCODE_CHANNEL_UP || key == KeyEvent.KEYCODE_CHANNEL_DOWN) {
            if (e.getRepeatCount() == 0) next(key == KeyEvent.KEYCODE_CHANNEL_DOWN ? -1 : 1);
            return true;
        }
        String d = dir(key);
        if (d == null) return super.onKeyDown(key, e);
        if (held != key) {
            held = key;
            Core.get(this).ptz(d);
        }
        return true;
    }

    @Override public boolean onKeyUp(int key, KeyEvent e) {
        if (dir(key) == null) return super.onKeyUp(key, e);
        if (held == key) stop();
        return true;
    }

    private void stop() {
        if (held == 0) return;
        held = 0;
        Core.get(this).ptz("");
    }

    @Override public void changed(String ev, JSONObject e) {
        if (ev.equals("ptz") && !e.optBoolean("ok")) say("Kamera se nije okrenula: " + e.optString("msg"), 5000);
    }
}
