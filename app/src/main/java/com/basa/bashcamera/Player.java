package com.basa.bashcamera;

import android.media.*;
import android.os.Build;
import android.view.Surface;
import java.nio.ByteBuffer;
import java.util.*;

/** Dekodira slike s kamere na zadatu površinu, bez čekanja i bez zvuka. */
final class Player extends Thread {
    static final class Frame {
        final byte[] data; final boolean key; final long pts;
        Frame(byte[] d, boolean k, long p) { data = d; key = k; pts = p; }
    }

    interface Host { void needKey(); void log(String s); void hopeless(); }

    private final Surface surface;
    private final int w, h;
    private final boolean hevc;
    private final Host host;
    private final ArrayDeque<Frame> q = new ArrayDeque<>();
    private volatile boolean run = true;
    private boolean wait = true; // dekoder mora početi od pune slike
    private long asked;
    private boolean drew; // trenutni dekoder je dao bar jednu sliku

    Player(Surface s, int w, int h, boolean hevc, List<Frame> start, Host host) {
        super("player");
        surface = s; this.w = w; this.h = h; this.hevc = hevc; this.host = host;
        q.addAll(start);
    }

    void push(Frame f) {
        synchronized (q) {
            if (q.size() > 90) { // dekoder ne stiže
                q.clear();
                wait = true;
            }
            q.add(f);
            q.notify();
        }
    }

    void close() {
        run = false;
        synchronized (q) { q.notify(); }
        try { join(1200); } catch (InterruptedException e) { Thread.currentThread().interrupt(); }
    }

    /** Za malu sliku prvo softverski dekoder, da hardverski ostane filmu koji ide na TV-u. */
    private static List<String> decoders(String mime, int w, int h) {
        List<String> soft = new ArrayList<>(), hard = new ArrayList<>();
        for (MediaCodecInfo i : new MediaCodecList(MediaCodecList.REGULAR_CODECS).getCodecInfos()) {
            if (i.isEncoder()) continue;
            for (String t : i.getSupportedTypes()) {
                if (!t.equalsIgnoreCase(mime)) continue;
                String n = i.getName(), l = n.toLowerCase(Locale.ROOT);
                if (l.endsWith(".secure") || l.contains(".low_latency")) continue;
                (l.startsWith("omx.google.") || l.startsWith("c2.android.") ? soft : hard).add(n);
            }
        }
        List<String> all = new ArrayList<>();
        boolean small = w * h <= 1280 * 720;
        all.addAll(small ? soft : hard);
        all.addAll(small ? hard : soft);
        return all;
    }

    @Override public void run() {
        String mime = hevc ? "video/hevc" : "video/avc";
        List<String> names = decoders(mime, w, h);
        if (names.isEmpty()) { host.log("TV nema dekoder za " + mime); host.hopeless(); return; }
        for (int n = 0; run; n++) { // svaki dekoder prvo sa svim opcijama, pa bez njih
            String name = names.get(n / 2 % names.size());
            boolean plain = n % 2 == 1;
            MediaCodec c = null;
            drew = false;
            try {
                Frame first = firstKey();
                if (first == null) return;
                c = MediaCodec.createByCodecName(name);
                MediaFormat f = MediaFormat.createVideoFormat(mime, w, h);
                f.setInteger(MediaFormat.KEY_MAX_INPUT_SIZE, Math.max(512 * 1024, w * h));
                if (!plain) {
                    headers(f, first.data);
                    if (Build.VERSION.SDK_INT >= 23) f.setInteger(MediaFormat.KEY_PRIORITY, 1);
                    // dekoder koji ovo ne podržava odbije cijelo podešavanje
                    if (Build.VERSION.SDK_INT >= 30 && c.getCodecInfo().getCapabilitiesForType(mime)
                            .isFeatureSupported(MediaCodecInfo.CodecCapabilities.FEATURE_LowLatency))
                        f.setInteger(MediaFormat.KEY_LOW_LATENCY, 1);
                }
                c.configure(f, surface, null, 0);
                c.start();
                host.log("dekoder " + name);
                loop(c, first);
            } catch (Exception e) {
                if (run) host.log("dekoder " + name + ": " + e);
            } finally {
                if (c != null) {
                    try { c.stop(); } catch (Exception ignored) {}
                    try { c.release(); } catch (Exception ignored) {}
                }
            }
            synchronized (q) { wait = true; }
            if (!run) return;
            if (drew) { // radio je pa stao, npr. dekoder je zauzela druga aplikacija: kreni ispočetka
                n = -1;
                nap(500);
            } else if (n >= 2 * names.size() - 1) {
                host.hopeless();
                nap(1000);
            }
        }
    }

    private Frame firstKey() {
        while (run) {
            Frame f = next(500);
            if (f != null) return f;
        }
        return null;
    }

    /** Sljedeća slika; dok čeka punu sliku, preskače ostale. */
    private Frame next(long ms) {
        synchronized (q) {
            if (q.isEmpty() && run) try { q.wait(ms); } catch (InterruptedException ignored) {}
            Frame f = q.poll();
            if (f == null) return null;
            if (!wait) return f;
            if (f.key) { wait = false; return f; }
        }
        long now = System.currentTimeMillis();
        if (now - asked > 1500) { asked = now; host.needKey(); }
        return null;
    }

    private void loop(MediaCodec c, Frame f) {
        MediaCodec.BufferInfo info = new MediaCodec.BufferInfo();
        int stuck = 0, fed = 0;
        while (run) {
            if (f != null) {
                int i = c.dequeueInputBuffer(150000);
                if (i >= 0) {
                    ByteBuffer b = c.getInputBuffer(i);
                    b.clear();
                    if (f.data.length <= b.remaining()) {
                        b.put(f.data);
                        c.queueInputBuffer(i, 0, f.data.length, f.pts, f.key ? MediaCodec.BUFFER_FLAG_KEY_FRAME : 0);
                    } else {
                        c.queueInputBuffer(i, 0, 0, f.pts, 0);
                        synchronized (q) { wait = true; }
                    }
                    f = null;
                    stuck = 0;
                    if (++fed > 60 && !drew) throw new IllegalStateException("prima, ali ne crta");
                } else if (++stuck > 20) throw new IllegalStateException("zastao");
            }
            int o;
            while ((o = c.dequeueOutputBuffer(info, 0)) != MediaCodec.INFO_TRY_AGAIN_LATER) {
                if (o < 0) continue;
                drew = true;
                boolean late;
                synchronized (q) { late = q.size() > 4; } // sustiže uživo: međuslike ne crta
                c.releaseOutputBuffer(o, !late);
            }
            if (f == null) f = next(12);
        }
    }

    /** Neki dekoderi traže zaglavlja (SPS/PPS/VPS) prije prve slike. */
    private void headers(MediaFormat f, byte[] d) {
        java.io.ByteArrayOutputStream a = new java.io.ByteArrayOutputStream(), b = new java.io.ByteArrayOutputStream();
        for (int i = 0; i + 4 < d.length; ) {
            if (d[i] != 0 || d[i + 1] != 0 || d[i + 2] != 0 || d[i + 3] != 1) { i++; continue; }
            int type = hevc ? (d[i + 4] >> 1) & 0x3f : d[i + 4] & 0x1f;
            boolean head = hevc ? type >= 32 && type <= 34 : type == 7 || type == 8;
            if (!head && (hevc ? type < 32 : type == 5 || type == 1)) break;
            int j = i + 4;
            while (j + 3 < d.length && !(d[j] == 0 && d[j + 1] == 0 && d[j + 2] == 0 && d[j + 3] == 1)) j++;
            if (j + 3 >= d.length) j = d.length;
            if (head) (!hevc && type == 8 ? b : a).write(d, i, j - i);
            i = j;
        }
        if (a.size() > 0) f.setByteBuffer("csd-0", ByteBuffer.wrap(a.toByteArray()));
        if (b.size() > 0) f.setByteBuffer("csd-1", ByteBuffer.wrap(b.toByteArray()));
    }

    private static void nap(long ms) { try { Thread.sleep(ms); } catch (InterruptedException ignored) {} }
}
