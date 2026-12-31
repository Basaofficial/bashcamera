package com.basa.bashcamera;

import android.app.*;
import android.content.*;
import android.graphics.*;
import android.os.*;
import android.provider.Settings;
import android.view.*;

/** Drži prozor s kamerom u ćošku, preko svega što ide na TV-u. */
public class OverlayService extends Service {
    private static OverlayService me;

    private CamView view;
    private WindowManager wm;
    private WindowManager.LayoutParams lp;
    private boolean asleep;
    private static final java.util.Set<String> hidden = new java.util.HashSet<>();

    /** Smije li app crtati preko drugih: kroz dozvolu ili, gdje je TV nema, kroz pristupačnost. */
    static boolean allowed(Context c) {
        return Build.VERSION.SDK_INT < 23 || Settings.canDrawOverlays(c) || AccessService.me != null;
    }

    /** Uskladi prozor s postavkama. */
    static void sync(Context c) {
        Intent i = new Intent(c, OverlayService.class);
        if (Prefs.on(c) && Prefs.hasCam(c)) {
            if (me != null) { me.apply(); return; }
            try {
                if (Build.VERSION.SDK_INT >= 26) c.startForegroundService(i); else c.startService(i);
            } catch (RuntimeException e) {
                Core.get(c).log("prozor se ne pokreće: " + e.getMessage());
            }
        } else c.stopService(i);
    }

    /** Mali prozor se skloni dok je kamera na punom ekranu ili dok se dodaje kamera. */
    static void hide(String who, boolean on) {
        if ((on ? hidden.add(who) : hidden.remove(who)) && me != null) me.apply();
    }

    private final BroadcastReceiver screen = new BroadcastReceiver() {
        @Override public void onReceive(Context c, Intent i) {
            asleep = Intent.ACTION_SCREEN_OFF.equals(i.getAction()); // TV u pripravnosti: pusti kameru da spava
            apply();
        }
    };

    @Override public IBinder onBind(Intent i) { return null; }

    @Override public void onCreate() {
        super.onCreate();
        me = this;
        IntentFilter f = new IntentFilter(Intent.ACTION_SCREEN_ON);
        f.addAction(Intent.ACTION_SCREEN_OFF);
        registerReceiver(screen, f);
    }

    @Override public int onStartCommand(Intent i, int flags, int id) {
        startForeground(1, note());
        apply();
        return START_STICKY;
    }

    @Override public void onDestroy() {
        unregisterReceiver(screen);
        me = null;
        drop();
        Core.get(this).want("window", false);
        super.onDestroy();
    }

    private Notification note() {
        PendingIntent open = PendingIntent.getActivity(this, 0, new Intent(this, MainActivity.class),
                Build.VERSION.SDK_INT >= 23 ? PendingIntent.FLAG_IMMUTABLE : 0);
        Notification.Builder b;
        if (Build.VERSION.SDK_INT >= 26) {
            NotificationChannel ch = new NotificationChannel("cam", "Kamera u ćošku", NotificationManager.IMPORTANCE_MIN);
            ((NotificationManager) getSystemService(NOTIFICATION_SERVICE)).createNotificationChannel(ch);
            b = new Notification.Builder(this, "cam");
        } else b = new Notification.Builder(this);
        return b.setSmallIcon(R.drawable.ic_notif).setContentTitle("Bash Camera").setContentText("Kamera je u ćošku ekrana")
                .setContentIntent(open).setOngoing(true).build();
    }

    void apply() {
        boolean on = Prefs.on(this) && Prefs.hasCam(this) && allowed(this) && !asleep && hidden.isEmpty();
        if (!on) {
            drop();
            Core.get(this).want("window", false);
            return;
        }
        WindowManager best = manager();
        if (view != null && best != wm) drop();
        if (view == null) {
            wm = best;
            view = new CamView(this, true);
            view.onRatio = this::place;
            lp = new WindowManager.LayoutParams(1, 1, type(),
                    WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE | (tv() ? 0 : WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE)
                            | WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN | WindowManager.LayoutParams.FLAG_LAYOUT_NO_LIMITS
                            | WindowManager.LayoutParams.FLAG_HARDWARE_ACCELERATED,
                    PixelFormat.TRANSLUCENT);
            lp.setTitle("Bash Camera");
            size();
            try {
                wm.addView(view, lp);
            } catch (RuntimeException e) {
                Core.get(this).log("prozor nije dozvoljen: " + e.getMessage());
                view = null;
                return;
            }
        } else place();
        Core.get(this).want("window", true);
    }

    /** Od Androida 13 prozor koji propušta dodire sistem sam učini 20 % prozirnim. TV nema dodira, pa mu to ne treba. */
    private boolean tv() {
        return ((UiModeManager) getSystemService(UI_MODE_SERVICE)).getCurrentModeType() == android.content.res.Configuration.UI_MODE_TYPE_TELEVISION
                || getPackageManager().hasSystemFeature(android.content.pm.PackageManager.FEATURE_LEANBACK);
    }

    private boolean permitted() { return Build.VERSION.SDK_INT < 23 || Settings.canDrawOverlays(this); }

    private WindowManager manager() {
        Context c = permitted() || AccessService.me == null ? this : AccessService.me;
        return (WindowManager) c.getSystemService(WINDOW_SERVICE);
    }

    private int type() {
        if (!permitted()) return WindowManager.LayoutParams.TYPE_ACCESSIBILITY_OVERLAY;
        return Build.VERSION.SDK_INT >= 26 ? WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY : WindowManager.LayoutParams.TYPE_PHONE;
    }

    private void size() {
        Point s = new Point();
        wm.getDefaultDisplay().getRealSize(s);
        float k = Prefs.WIDTH[Prefs.size(this)];
        if (s.x < s.y) k *= 1.7f; // telefon uspravno
        lp.width = Math.round(s.x * k);
        lp.height = Math.round(lp.width / view.ratio());
        lp.x = Math.round(s.x * 0.022f);
        lp.y = Math.round(s.y * 0.035f);
        lp.alpha = Prefs.ALPHA[Prefs.clear(this)];
        lp.gravity = (Prefs.left(this) ? Gravity.LEFT : Gravity.RIGHT) | (Prefs.top(this) ? Gravity.TOP : Gravity.BOTTOM);
    }

    private void place() {
        if (view == null) return;
        size();
        try { wm.updateViewLayout(view, lp); } catch (RuntimeException ignored) {}
    }

    private void drop() {
        if (view == null) return;
        try { wm.removeViewImmediate(view); } catch (RuntimeException ignored) {}
        view = null;
    }

    @Override public void onConfigurationChanged(android.content.res.Configuration c) {
        super.onConfigurationChanged(c);
        place();
    }
}
