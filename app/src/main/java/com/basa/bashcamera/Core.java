package com.basa.bashcamera;

import android.content.*;
import android.content.pm.ApplicationInfo;
import android.net.wifi.WifiManager;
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
    private String quality = "", sent = "";
    private boolean weak; // TV nema dekoder za oštru sliku
    private WifiManager.MulticastLock ears;

    String state = "off", message = "";
    JSONObject stat;
    boolean battery, turns;
    JSONArray found = new JSONArray(); // Dahua kamere nađene na mreži
    boolean seeking;
    final ArrayDeque<String> log = new ArrayDeque<>();

    // dijeli se s niti koja čita jezgro
    private final Object lock = new Object();
    private final ArrayList<Player.Frame> gop = new ArrayList<>();
    private Player player;
    private CamView shown;
    private int w, h;
    private int dw, dh; // omjer za prikaz, samo iz glavne niti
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

    /** Kameri čija šifra više ne važi app se ne javlja, da joj ne zaključa nalog. */
    private boolean may() {
        JSONObject c = Prefs.cam(ctx);
        return !wanted.isEmpty() && c != null && !c.optBoolean("bad");
    }

    /** Na punom ekranu Dahua kamera daje oštru sliku; baterijsku ne vrijedi zbog toga ponovo buditi. */
    private String q() {
        if (weak) return "sd";
        return wanted.contains("full") && Prefs.dahua(Prefs.cam(ctx)) ? "hd" : Prefs.sp(ctx).getString("q", "sd");
    }

    private void update() {
        boolean play = may();
        ui.removeCallbacks(quit);
        if (play || setup) {
            if (proc == null) { playing = play; spawn(); return; }
        } else if (proc != null) ui.postDelayed(quit, 20000);
        if (play != playing) {
            playing = play;
            if (!q().equals(quality)) camera();
            else send(cmd("play", "on", play));
        } else if (play && !q().equals(quality)) {
            quality = q();
            send(cmd("quality", "q", quality));
        }
        denied();
    }

    private void denied() {
        JSONObject c = Prefs.cam(ctx);
        if (c == null || !c.optBoolean("bad") || state.equals("error")) return;
        state = "error";
        message = "Kamera više ne prima šifru. Otvori Kamere i upiši novu.";
        fire("state", null);
    }

    /** Pošalje jezgru izabranu kameru i postavke. */
    private void camera() {
        playing = may();
        quality = q();
        JSONObject c = Prefs.cam(ctx);
        sent = nets().toString();
        send(cmd("camera", "cam", c == null ? JSONObject.NULL : c, "q", quality, "on", playing, "nets", nets()));
    }

    /** Prikaže drugu spremljenu kameru. */
    void select(String id) {
        Prefs.sp(ctx).edit().putString("cur", id).apply();
        weak = false;
        fresh();
        if (proc == null) update(); else camera();
        denied();
    }

    /** Sljedeća spremljena kamera; vraća njeno ime ili null kad je samo jedna. */
    String next(int step) {
        JSONArray a = Prefs.cams(ctx);
        JSONObject cur = Prefs.cam(ctx);
        if (a.length() < 2 || cur == null) return null;
        for (int i = 0; i < a.length(); i++) {
            if (!a.optJSONObject(i).optString("id").equals(cur.optString("id"))) continue;
            JSONObject n = a.optJSONObject((i + step + a.length()) % a.length());
            select(n.optString("id"));
            return n.optString("name");
        }
        return null;
    }

    private void fresh() {
        synchronized (lock) { gop.clear(); }
        stat = null;
        battery = turns = false;
        state = "login";
        message = "";
        fire("state", null);
    }

    void quality(String q) {
        Prefs.sp(ctx).edit().putString("q", q).apply();
        weak = false;
        update();
    }

    void ptz(String dir) { if (playing) send(cmd("ptz", "dir", dir)); }

    /** Pretraga mreže i stranica za telefon, dok je otvoren ekran za dodavanje. */
    void setup(boolean on) {
        setup = on;
        if (on) { found = new JSONArray(); seeking = true; }
        listen(on);
        boolean running = proc != null;
        update(); // ako jezgro tek kreće, spawn() sam pošalje i ovo
        if (running) send(cmd("setup", "on", on, "nets", nets()));
    }

    /** Wi-Fi inače odbacuje poruke koje kamere šalju svima. */
    private void listen(boolean on) {
        try {
            if (on && ears == null) {
                ears = ((WifiManager) ctx.getSystemService(Context.WIFI_SERVICE)).createMulticastLock("kamere");
                ears.setReferenceCounted(false);
                ears.acquire();
            } else if (!on && ears != null) {
                ears.release();
                ears = null;
            }
        } catch (RuntimeException e) {
            log("Wi-Fi: " + e.getMessage());
        }
    }

    private int logins;

    /** Vraća broj prijave; odgovor na nju nosi isti broj. */
    int login(String kind, String host, String user, String pass) {
        send(cmd("login", "n", ++logins, "kind", kind, "host", host, "user", user, "pass", pass));
        return logins;
    }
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
        camera();
        if (setup) send(cmd("setup", "on", true, "nets", nets()));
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
                    if (state.equals("off")) denied(); // razlog mora ostati vidljiv
                    if (state.equals("retry") && !nets().toString().equals(sent)) { // mreža se promijenila ili tek spojila
                        sent = nets().toString();
                        send(cmd("nets", "nets", nets()));
                    }
                    break;
                case "log":
                    log(e.optString("m"));
                    break;
                case "stat":
                    stat = e;
                    break;
                case "cam":
                    battery = e.optBoolean("battery");
                    turns = e.optBoolean("ptz");
                    break;
                case "save": // jezgro je o kameri saznalo nešto što treba zapamtiti
                    Prefs.patch(ctx, e.optString("id"), e.optString("serial"), e.optJSONObject("set"));
                    if (e.optJSONObject("set").optBoolean("bad")) update();
                    break;
                case "added":
                    Prefs.put(ctx, e.optJSONArray("cams"), e.optString("id"));
                    weak = false;
                    fresh();
                    camera();
                    break;
                case "found":
                    found = e.optJSONArray("cams");
                    if (found == null) found = new JSONArray();
                    seeking = e.optBoolean("busy");
                    break;
                case "video": case "aspect":
                    dw = e.optInt("dw");
                    dh = e.optInt("dh");
                    for (CamView v : views) v.aspect(dw, dh);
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

    @Override public void hopeless() {
        ui.post(() -> {
            if (weak || !quality.equals("hd")) return;
            log("TV ne može prikazati oštru sliku, vraćam običnu");
            weak = true;
            update();
        });
    }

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
        if (dw > 0) v.aspect(dw, dh);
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

    /** Adrese TV-a u kućnoj mreži s dužinom mreže, npr. 192.168.1.20/24. Kabl i Wi-Fi su prvi. */
    static JSONArray nets() {
        List<String> home = new ArrayList<>(), rest = new ArrayList<>();
        try {
            for (NetworkInterface n : Collections.list(NetworkInterface.getNetworkInterfaces())) {
                String name = n.getName();
                if (!n.isUp() || n.isLoopback() || name.startsWith("tun") || name.startsWith("p2p")) continue;
                for (InterfaceAddress a : n.getInterfaceAddresses()) {
                    if (!(a.getAddress() instanceof Inet4Address) || !a.getAddress().isSiteLocalAddress()) continue;
                    int bits = a.getNetworkPrefixLength();
                    String s = a.getAddress().getHostAddress() + "/" + (bits < 8 || bits > 30 ? 24 : bits);
                    (name.startsWith("wlan") || name.startsWith("eth") ? home : rest).add(s);
                }
            }
        } catch (SocketException ignored) {}
        home.addAll(rest);
        return new JSONArray(home);
    }

    static boolean debug(Context c) { return (c.getApplicationInfo().flags & ApplicationInfo.FLAG_DEBUGGABLE) != 0; }
}
