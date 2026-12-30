package com.basa.bashcamera;

import android.content.*;
import android.content.pm.ApplicationInfo;
import android.os.Handler;
import android.os.Looper;
import android.view.Surface;
import java.io.*;
import java.net.*;
import java.text.SimpleDateFormat;
import java.util.*;
import java.util.concurrent.*;
import org.json.*;

/**
 * Veza s jezgrom (Go program libbashcam.so): šalje mu komande, prima stanje i slike.
 * Sve javne metode zovu se iz glavne niti.
 */
final class Core implements Player.Host {
    interface Listener { void changed(String ev, JSONObject e); }

    private static Core me;
    static Core get(Context c) {
        if (me == null) me = new Core(c.getApplicationContext());
        return me;
    }

    private final Context ctx;
    private final Handler ui = new Handler(Looper.getMainLooper());
    private final ExecutorService io = Executors.newSingleThreadExecutor();
    private final Set<Listener> listeners = new LinkedHashSet<>();
    private final Set<String> wanted = new HashSet<>();
    private final ArrayList<CamView> views = new ArrayList<>();

    private Process proc;
    private boolean setup, playing;

    String state = "off", message = "";
    JSONObject stat;
    boolean battery;
    final ArrayDeque<String> log = new ArrayDeque<>();

    // dijeli se s niti koja čita jezgro
    private final Object lock = new Object();
    private final ArrayList<Player.Frame> gop = new ArrayList<>();
    private Player player;
    private CamView shown;
    private int w, h;
    private boolean hevc;

    private Core(Context c) { ctx = c; }

    // ---------- komande ----------

    private static JSONObject cmd(String name, Object... kv) {
        JSONObject o = new JSONObject();
        try {
            o.put("cmd", name);
            for (int i = 0; i + 1 < kv.length; i += 2) o.put((String) kv[i], kv[i + 1]);
        } catch (JSONException ignored) {}
        return o;
    }

    private void send(JSONObject o) {
        final Process p = proc;
        if (p == null) return;
        final byte[] b = (o + "\n").getBytes(java.nio.charset.StandardCharsets.UTF_8);
        io.execute(() -> {
            try {
                OutputStream s = p.getOutputStream();
                s.write(b);
                s.flush();
            } catch (IOException ignored) {}
        });
    }

    /** Ko sve trenutno treba sliku: prozor u ćošku i/ili puni ekran. */
    void want(String who, boolean on) {
        if (on ? wanted.add(who) : wanted.remove(who)) update();
    }

    private void update() {
        boolean play = !wanted.isEmpty() && Prefs.hasAccount(ctx);
        ui.removeCallbacks(quit);
        if (play || setup) {
            if (proc == null) { playing = play; spawn(); return; }
        } else if (proc != null) ui.postDelayed(quit, 20000);
        if (play != playing) {
            playing = play;
            send(cmd("play", "on", play));
        }
    }

    /** Pošalje jezgru spremljeni nalog i postavke. */
    void account() {
        SharedPreferences s = Prefs.sp(ctx);
        playing = !wanted.isEmpty() && Prefs.hasAccount(ctx);
        synchronized (lock) { gop.clear(); }
        send(cmd("account", "region", s.getString("region", ""), "user", s.getString("user", ""),
                "pass", s.getString("pass", ""), "dev", s.getString("dev", ""),
                "q", s.getString("q", "sd"), "stage", s.getInt("stage", 0), "known", s.getBoolean("known", false), "on", playing));
    }

    void quality(String q) {
        Prefs.sp(ctx).edit().putString("q", q).apply();
        send(cmd("quality", "q", q));
    }

    void ptz(String dir) { send(cmd("ptz", "dir", dir)); }

    void setup(boolean on) {
        setup = on;
        boolean running = proc != null;
        update(); // ako jezgro tek kreće, spawn() sam pošalje i ovo
        if (running) send(cmd("setup", "on", on, "ip", ip()));
    }

    void login(String user, String pass) { send(cmd("login", "user", user, "pass", pass)); }
    void pick(String dev) { send(cmd("pick", "dev", dev)); }

    void add(Listener l) { listeners.add(l); }
    void remove(Listener l) { listeners.remove(l); }

    // ---------- jezgro ----------

    private final Runnable quit = () -> {
        Process p = proc;
        proc = null;
        if (p != null) io.execute(() -> { try { p.getOutputStream().close(); } catch (IOException ignored) {} });
    };

    private void spawn() {
        File bin = new File(ctx.getApplicationInfo().nativeLibraryDir, "libbashcam.so");
        final Process p;
        try {
            ProcessBuilder b = new ProcessBuilder(bin.getPath()).directory(ctx.getFilesDir());
            b.environment().put("TMPDIR", ctx.getCacheDir().getPath());
            String api = Prefs.sp(ctx).getString("api", null); // lažni server za testove
            if (api != null && debug(ctx)) b.environment().put("BASHCAM_API", api);
            p = b.start();
        } catch (IOException e) {
            log("jezgro se ne pokreće: " + e.getMessage());
            state = "error";
            message = "Ovaj TV ne može pokrenuti jezgro aplikacije.";
            fire("state", null);
            return;
        }
        proc = p;
        new Thread(() -> read(p), "core").start();
        new Thread(() -> {
            try (BufferedReader r = new BufferedReader(new InputStreamReader(p.getErrorStream()))) {
                for (String s; (s = r.readLine()) != null; ) {
                    final String t = s;
                    if (!t.contains("mDNS")) ui.post(() -> log("! " + t));
                }
            } catch (IOException ignored) {}
        }, "core-err").start();
        account();
        if (setup) send(cmd("setup", "on", true, "ip", ip()));
    }

    private void read(Process p) {
        try (DataInputStream in = new DataInputStream(new BufferedInputStream(p.getInputStream(), 1 << 16))) {
            while (true) {
                int type = in.readUnsignedByte(), n = in.readInt();
                if (n < 0 || n > 16 << 20) throw new IOException("dužina " + n);
                if (type == 2) {
                    int flags = in.readUnsignedByte();
                    long pts = in.readLong();
                    byte[] d = new byte[n - 9];
                    in.readFully(d);
                    video(new Player.Frame(d, (flags & 1) != 0, pts));
                } else {
                    byte[] d = new byte[n];
                    in.readFully(d);
                    if (type == 1) event(new JSONObject(new String(d, java.nio.charset.StandardCharsets.UTF_8)));
                }
            }
        } catch (IOException | JSONException ignored) {
        }
        p.destroy();
        ui.post(() -> {
            if (proc != p) return; // ugašeno namjerno
            proc = null;
            log("jezgro je stalo, pokrećem ponovo");
            ui.postDelayed(this::update, 2000);
        });
    }

    private void event(JSONObject e) {
        final String ev = e.optString("ev");
        if (ev.equals("video")) {
            synchronized (lock) {
                w = e.optInt("w"); h = e.optInt("h"); hevc = e.optBoolean("hevc");
                gop.clear();
                stopPlayer();
            }
        }
        ui.post(() -> {
            switch (ev) {
                case "state":
                    state = e.optString("s");
                    message = e.optString("msg");
                    break;
                case "log":
                    log(e.optString("m"));
                    break;
                case "stat":
                    stat = e;
                    break;
                case "cam":
                    battery = e.optBoolean("battery");
                    break;
                case "stage":
                    Prefs.sp(ctx).edit().putInt("stage", e.optInt("n")).putBoolean("known", e.optBoolean("known")).apply();
                    log("faza " + e.optInt("n") + (e.optBoolean("known") ? ", zapamćena" : ", proba"));
                    break;
                case "account":
                    Prefs.sp(ctx).edit().putString("region", e.optString("region")).putString("user", e.optString("user"))
                            .putString("pass", e.optString("pass")).putString("dev", e.optString("dev"))
                            .putString("name", e.optString("name")).putInt("stage", 0).putBoolean("known", false).apply();
                    account();
                    break;
                case "video":
                    for (CamView v : views) v.aspect(e.optInt("w"), e.optInt("h"));
                    break;
            }
            fire(ev, e);
        });
    }

    private void fire(String ev, JSONObject e) {
        for (Listener l : new ArrayList<>(listeners)) l.changed(ev, e);
    }

    private String lastLog;
    private int times;

    private static final SimpleDateFormat TIME = new SimpleDateFormat("HH:mm:ss", Locale.ROOT);

    @Override public void log(String s) {
        if (Looper.myLooper() != Looper.getMainLooper()) { ui.post(() -> log(s)); return; }
        if (s.equals(lastLog)) log.removeLast(); // ista poruka zaredom stoji jednom, s brojačem
        else times = 0;
        lastLog = s;
        log.addLast(TIME.format(new Date()) + "  " + s + (++times > 1 ? "  ×" + times : ""));
        while (log.size() > 60) log.removeFirst();
        android.util.Log.i("BashCamera", s);
        fire("log", null);
    }

    // ---------- slika ----------

    private void video(Player.Frame f) {
        synchronized (lock) {
            if (f.key || gop.size() > 400) gop.clear();
            if (f.key || !gop.isEmpty()) gop.add(f);
            if (player != null) player.push(f);
            else startPlayer();
        }
    }

    @Override public void needKey() { ui.post(() -> send(cmd("key"))); }

    private void startPlayer() { // pod lock
        if (shown == null || shown.surface == null || w == 0) return;
        player = new Player(shown.surface, w, h, hevc, gop, this);
        player.start();
    }

    private void stopPlayer() { // pod lock
        if (player != null) player.close();
        player = null;
    }

    /** Slika uvijek ide na zadnji otvoreni prikaz (puni ekran prije ćoška). */
    void attach(CamView v) {
        views.remove(v);
        views.add(v);
        if (w > 0) v.aspect(w, h);
        route();
    }

    void detach(CamView v) {
        views.remove(v);
        route();
    }

    private void route() {
        CamView v = views.isEmpty() ? null : views.get(views.size() - 1);
        synchronized (lock) {
            if (v == shown && player != null) return;
            stopPlayer();
            shown = v;
            if (!gop.isEmpty()) startPlayer();
        }
    }

    // ---------- mreža ----------

    /** Adresa TV-a u kućnoj mreži. */
    static String ip() {
        String best = "";
        try {
            for (NetworkInterface n : Collections.list(NetworkInterface.getNetworkInterfaces())) {
                if (!n.isUp() || n.isLoopback()) continue;
                String name = n.getName();
                for (InetAddress a : Collections.list(n.getInetAddresses())) {
                    if (!(a instanceof Inet4Address) || !a.isSiteLocalAddress()) continue;
                    boolean home = name.startsWith("wlan") || name.startsWith("eth");
                    if (home || best.isEmpty()) best = a.getHostAddress();
                    if (home) return best;
                }
            }
        } catch (SocketException ignored) {}
        return best;
    }

    static boolean debug(Context c) { return (c.getApplicationInfo().flags & ApplicationInfo.FLAG_DEBUGGABLE) != 0; }
}
