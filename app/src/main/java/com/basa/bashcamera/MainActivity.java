package com.basa.bashcamera;

import android.app.Activity;
import android.content.*;
import android.net.Uri;
import android.os.*;
import android.provider.Settings;
import android.text.InputType;
import android.text.method.LinkMovementMethod;
import android.view.*;
import android.view.inputmethod.EditorInfo;
import android.widget.*;
import org.json.*;

/** Povezivanje kamere i postavke prozora. Sve radi daljinskim. */
public class MainActivity extends Activity implements Core.Listener {
    private static final int MAIN = 0, SETUP = 1, TYPE = 2, PICK = 3, ALLOW = 4, DIAG = 5;

    private Core core;
    private int screen = -1;
    private FrameLayout root;
    private TextView status, dot, note, body;
    private QrView qr;
    private TextView url;
    private Button0 send;
    private EditText user, pass;
    private JSONArray cams = new JSONArray();
    private boolean noOverlayPage;

    /** Dugme koje može privremeno promijeniti natpis. */
    private interface Button0 { void label(String s, boolean busy); }

    @Override protected void onCreate(Bundle b) {
        super.onCreate(b);
        test(getIntent());
        core = Core.get(this);
        root = new FrameLayout(this);
        root.setBackgroundColor(0xFF000000);
        setContentView(root);
    }

    /** Debug izdanje može dobiti lažni server i nalog, za testove na emulatoru. */
    private void test(Intent i) {
        if (!Core.debug(this) || i == null || i.getStringExtra("api") == null) return;
        Prefs.sp(this).edit().putString("api", i.getStringExtra("api")).commit();
        if (i.getStringExtra("dev") != null)
            Prefs.sp(this).edit().putString("region", "eu-central").putString("user", i.getStringExtra("user"))
                    .putString("pass", i.getStringExtra("pass")).putString("dev", i.getStringExtra("dev"))
                    .putString("name", "Outdoor Battery Solar PTZ Camera").commit();
    }

    @Override protected void onStart() {
        super.onStart();
        core.add(this);
        if (!Prefs.hasAccount(this)) go(SETUP);
        else if (Prefs.on(this) && !OverlayService.allowed(this)) go(ALLOW);
        else if (screen != MAIN && screen != DIAG) go(MAIN);
        else paint();
        OverlayService.sync(this);
    }

    @Override protected void onStop() {
        super.onStop();
        core.remove(this);
        if (screen == SETUP || screen == TYPE || screen == PICK) {
            core.setup(false);
            OverlayService.hide("setup", false);
            screen = -1;
        }
    }

    @Override public void onBackPressed() {
        if (screen == TYPE || screen == PICK) go(SETUP);
        else if (screen == DIAG || screen == ALLOW || screen == SETUP && Prefs.hasAccount(this)) go(MAIN);
        else super.onBackPressed();
    }

    // ---------- ekrani ----------

    private void go(int s) {
        boolean was = screen == SETUP || screen == TYPE || screen == PICK, is = s == SETUP || s == TYPE || s == PICK;
        screen = s;
        if (is != was) {
            core.setup(is);
            OverlayService.hide("setup", is);
        }
        root.removeAllViews();
        status = dot = note = body = url = null;
        qr = null;
        send = null;
        user = pass = null;
        switch (s) {
            case SETUP: setupScreen(); break;
            case TYPE: typeScreen(); break;
            case PICK: pickScreen(); break;
            case ALLOW: allowScreen(); break;
            case DIAG: diagScreen(); break;
            default: mainScreen();
        }
    }

    private boolean narrow() { return getResources().getConfiguration().screenWidthDp < 640; }

    /** Uspravna kolona sa sadržajem; strana je suprotna od prozora s kamerom da ga ne pokrije. */
    private LinearLayout column(int widthDp, boolean right) {
        ScrollView s = new ScrollView(this);
        s.setFillViewport(true);
        s.setClipToPadding(false);
        s.setVerticalScrollBarEnabled(false);
        LinearLayout l = new LinearLayout(this);
        l.setOrientation(LinearLayout.VERTICAL);
        l.setGravity(Gravity.CENTER_VERTICAL);
        int p = Ui.dp(this, narrow() ? 20 : 40);
        l.setPadding(p, Ui.dp(this, 28), p, Ui.dp(this, 28));
        l.setClipToPadding(false);
        l.setClipChildren(false);
        s.setClipChildren(false);
        s.addView(l, new FrameLayout.LayoutParams(-1, -2));
        FrameLayout.LayoutParams lp = new FrameLayout.LayoutParams(narrow() ? -1 : Ui.dp(this, widthDp), -1);
        lp.gravity = right ? Gravity.RIGHT : Gravity.LEFT;
        root.addView(s, lp);
        return l;
    }

    private TextView title(LinearLayout l, String t) {
        TextView v = Ui.text(this, t, 32, Ui.INK, true);
        l.addView(v);
        return v;
    }

    private TextView para(LinearLayout l, String t) {
        TextView v = Ui.text(this, t, 17, Ui.SOFT, false);
        v.setLineSpacing(0, 1.2f);
        l.addView(v, Ui.wide(this, 10));
        return v;
    }

    private Ui.Row row(LinearLayout l, String t, String v, Runnable r) {
        Ui.Row x = new Ui.Row(this, t, v, r);
        l.addView(x);
        return x;
    }

    private void mainScreen() {
        final SharedPreferences sp = Prefs.sp(this);
        LinearLayout l = column(470, Prefs.left(this) && Prefs.on(this));
        title(l, "Bash Camera");
        LinearLayout st = new LinearLayout(this);
        dot = Ui.text(this, "●", 13, Ui.SOFT, false);
        status = Ui.text(this, "", 16, Ui.SOFT, false);
        status.setPadding(Ui.dp(this, 8), 0, 0, 0);
        st.setGravity(Gravity.CENTER_VERTICAL);
        st.addView(dot);
        st.addView(status);
        l.addView(st, Ui.wide(this, 4));
        View gap = new View(this);
        l.addView(gap, new LinearLayout.LayoutParams(1, Ui.dp(this, 8)));

        final Ui.Row[] on = new Ui.Row[1];
        on[0] = row(l, "Kamera u ćošku", Prefs.on(this) ? "Uključeno" : "Isključeno", () -> {
            boolean now = !Prefs.on(this);
            sp.edit().putBoolean("on", now).apply();
            on[0].value.setText(now ? "Uključeno" : "Isključeno");
            if (now && !OverlayService.allowed(this)) { go(ALLOW); return; }
            OverlayService.sync(this);
            paint();
        });
        final Ui.Row[] c = new Ui.Row[1];
        c[0] = row(l, "Položaj", Prefs.CORNERS[Prefs.corner(this)], () -> {
            boolean side = Prefs.left(this);
            int k = (Prefs.corner(this) + 1) % 4;
            sp.edit().putInt("corner", k).apply();
            c[0].value.setText(Prefs.CORNERS[k]);
            OverlayService.sync(this);
            if (side != Prefs.left(this) && !narrow() && Prefs.on(this)) { // meni prelazi na drugu stranu
                View s = root.getChildAt(0);
                FrameLayout.LayoutParams lp = (FrameLayout.LayoutParams) s.getLayoutParams();
                lp.gravity = Prefs.left(this) ? Gravity.RIGHT : Gravity.LEFT;
                s.setLayoutParams(lp);
            }
        });
        final Ui.Row[] z = new Ui.Row[1];
        z[0] = row(l, "Veličina", Prefs.SIZES[Prefs.size(this)], () -> {
            int k = (Prefs.size(this) + 1) % 3;
            sp.edit().putInt("size", k).apply();
            z[0].value.setText(Prefs.SIZES[k]);
            OverlayService.sync(this);
        });
        final Ui.Row[] q = new Ui.Row[1];
        q[0] = row(l, "Slika", sp.getString("q", "sd").equals("hd") ? "Oštra" : "Obična", () -> {
            boolean hd = !sp.getString("q", "sd").equals("hd");
            core.quality(hd ? "hd" : "sd");
            q[0].value.setText(hd ? "Oštra" : "Obična");
        });
        row(l, "Puni ekran", "Okreći kameru strelicama", () -> startActivity(new Intent(this, FullActivity.class)));
        row(l, "Nalog", sp.getString("name", ""), () -> go(SETUP));
        row(l, "Dijagnostika", "", () -> go(DIAG));
        note = Ui.text(this, "Kamera mora stalno biti na punjaču, inače će se isprazniti.", 14, Ui.SOFT, false);
        l.addView(note, Ui.wide(this, 14));
        paint();
        on[0].requestFocus();
    }

    private void paint() {
        if (status == null) return;
        String t;
        int color = Ui.WARN;
        switch (core.state) {
            case "live":
                t = "Uživo";
                color = Ui.OK;
                if (core.stat != null) t += "  ·  " + core.stat.optInt("w") + "×" + core.stat.optInt("h");
                break;
            case "login": t = "Povezujem se s nalogom…"; break;
            case "wake": case "stall": t = "Budim kameru, do 15 sekundi…"; break;
            case "retry": t = "Kamera se ne javlja, pokušavam ponovo"; break;
            case "error": t = core.message.isEmpty() ? "Prijava nije uspjela. Otvori Nalog." : core.message; color = 0xFFFF6B6B; break;
            default: t = Prefs.on(this) ? "Čekam" : "Isključeno, kamera spava"; color = Ui.SOFT;
        }
        status.setText(t);
        dot.setTextColor(color);
        note.setVisibility(core.battery ? View.VISIBLE : View.GONE);
    }

    private void setupScreen() {
        LinearLayout l = column(480, false);
        title(l, "Poveži kameru");
        para(l, "1.  Telefon spoji na isti Wi-Fi kao TV.\n2.  Kamerom telefona skeniraj ovaj kod.\n3.  Prijavi se nalogom iz aplikacije LSC Smart Connect.");
        url = para(l, "");
        url.setTextColor(Ui.INK);
        note = para(l, "");
        note.setTextColor(0xFFFF6B6B);
        note.setVisibility(View.GONE);
        Ui.Row t = row(l, "Upiši ovdje daljinskim", "", () -> go(TYPE));
        t.requestFocus();
        qr = new QrView(this);
        int size = Ui.dp(this, narrow() ? 220 : 300);
        FrameLayout.LayoutParams lp = new FrameLayout.LayoutParams(size, size, narrow() ? Gravity.BOTTOM | Gravity.CENTER_HORIZONTAL : Gravity.RIGHT | Gravity.CENTER_VERTICAL);
        if (narrow()) lp.bottomMargin = Ui.dp(this, 24); else lp.rightMargin = Ui.dp(this, 90);
        root.addView(qr, lp);
        if (Core.ip().isEmpty()) {
            note.setText("TV nije na mreži. Spoji ga na Wi-Fi pa otvori ovaj ekran ponovo.");
            note.setVisibility(View.VISIBLE);
        }
        if (last != null) show(last);
    }

    private JSONObject last; // zadnji QR kod

    private void show(JSONObject e) {
        last = e;
        if (qr == null) return;
        qr.set(e.optJSONArray("qr"));
        String u = e.optString("url");
        url.setText(u.isEmpty() ? "" : "Ako kod ne radi, u pregledniku telefona otvori:\n" + u.replace("http://", ""));
    }

    private EditText field(LinearLayout l, String label, int type, int action) {
        l.addView(Ui.text(this, label, 15, Ui.SOFT, false), Ui.wide(this, 16));
        final EditText e = new EditText(this);
        e.setTextColor(Ui.INK);
        e.setTextSize(18);
        e.setSingleLine();
        e.setInputType(type);
        e.setImeOptions(action | EditorInfo.IME_FLAG_NO_EXTRACT_UI);
        int p = Ui.dp(this, 14);
        e.setPadding(p, p, p, p);
        e.setBackground(Ui.glass(this, 0xFF1C1C1E, 14));
        e.setOnFocusChangeListener((v, on) -> {
            android.graphics.drawable.GradientDrawable g = Ui.fill(this, 0xFF1C1C1E, 14);
            g.setStroke(Ui.dp(this, on ? 2 : 1), on ? 0xFFFFFFFF : 0x26FFFFFF);
            e.setBackground(g);
        });
        e.setContentDescription(label);
        l.addView(e, Ui.wide(this, 6));
        return e;
    }

    private void typeScreen() {
        LinearLayout l = column(520, false);
        title(l, "Prijava");
        user = field(l, "E-mail iz aplikacije LSC Smart Connect", InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_EMAIL_ADDRESS, EditorInfo.IME_ACTION_NEXT);
        pass = field(l, "Lozinka", InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD, EditorInfo.IME_ACTION_DONE);
        final Ui.Row b = row(l, "Poveži", "", () -> {
            if (user.length() == 0 || pass.length() == 0) { error("Upiši e-mail i lozinku."); return; }
            error("");
            send.label("Prijavljujem se…", true);
            core.login(user.getText().toString(), pass.getText().toString());
        });
        send = (s, busy) -> { b.name.setText(s); b.setClickable(!busy); };
        note = para(l, "");
        note.setTextColor(0xFFFF6B6B);
        note.setVisibility(View.GONE);
        user.requestFocus();
    }

    private void error(String s) {
        if (note == null) return;
        note.setText(s);
        note.setVisibility(s.isEmpty() ? View.GONE : View.VISIBLE);
    }

    private void pickScreen() {
        LinearLayout l = column(520, false);
        title(l, "Koja kamera?");
        for (int i = 0; i < cams.length(); i++) {
            final JSONObject c = cams.optJSONObject(i);
            Ui.Row r = row(l, c.optString("name", "Kamera"), "", () -> core.pick(c.optString("id")));
            if (i == 0) r.requestFocus();
        }
    }

    private void allowScreen() {
        LinearLayout l = column(620, false);
        if (!noOverlayPage) {
            title(l, "Još jedna dozvola");
            para(l, "Da kamera stoji preko drugih aplikacija, Android traži tvoju dozvolu. U postavkama nađi Bash Camera, uključi je i vrati se nazad.");
            row(l, "Otvori postavke", "", this::openOverlay).requestFocus();
            row(l, "Nema te postavke na mom TV-u", "", () -> { noOverlayPage = true; go(ALLOW); });
        } else {
            title(l, "Drugi način");
            para(l, "U Pristupačnosti nađi Bash Camera i uključi je. Aplikacija preko toga samo drži prozor s kamerom, ne čita ništa s ekrana.");
            row(l, "Otvori Pristupačnost", "", () -> open(new Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS))).requestFocus();
            row(l, "Nazad", "", () -> { noOverlayPage = false; go(ALLOW); });
        }
        row(l, "Preskoči, gledaću samo puni ekran", "", () -> {
            Prefs.sp(this).edit().putBoolean("on", false).apply();
            go(MAIN);
        });
    }

    private void openOverlay() {
        if (Build.VERSION.SDK_INT < 23) return;
        Uri me = Uri.parse("package:" + getPackageName());
        if (open(new Intent(Settings.ACTION_MANAGE_OVERLAY_PERMISSION, me))) return;
        if (open(new Intent(Settings.ACTION_MANAGE_OVERLAY_PERMISSION))) return;
        if (open(new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, me))) return;
        noOverlayPage = true;
        go(ALLOW);
    }

    private boolean open(Intent i) {
        try { startActivity(i); return true; } catch (RuntimeException e) { return false; }
    }

    private void diagScreen() {
        LinearLayout l = column(620, Prefs.left(this));
        title(l, "Dijagnostika");
        para(l, "Ako nešto ne radi, slikaj ovaj ekran i pošalji sliku Claudeu.");
        body = Ui.text(this, "", 13, Ui.INK, false);
        body.setTypeface(android.graphics.Typeface.MONOSPACE);
        body.setLineSpacing(0, 1.15f);
        body.setMovementMethod(LinkMovementMethod.getInstance());
        l.addView(body, Ui.wide(this, 14));
        lines();
    }

    private void lines() {
        if (body == null) return;
        StringBuilder s = new StringBuilder();
        String v = "?";
        try { v = getPackageManager().getPackageInfo(getPackageName(), 0).versionName; } catch (Exception ignored) {}
        s.append("Bash Camera ").append(v).append(" · Android ").append(Build.VERSION.RELEASE).append(" · ").append(Build.MANUFACTURER)
                .append(' ').append(Build.MODEL).append(" · ").append(Build.SUPPORTED_ABIS[0]).append('\n');
        s.append("stanje ").append(core.state).append(' ').append(core.message).append('\n');
        if (core.stat != null)
            s.append(core.stat.optInt("w")).append('×').append(core.stat.optInt("h")).append("  ").append(core.stat.optDouble("fps"))
                    .append(" sl/s  ").append(core.stat.optInt("kbps")).append(" kbit/s  uživo ").append(core.stat.optInt("live"))
                    .append(" s  faza ").append(core.stat.optInt("stage")).append("  ").append(core.stat.optString("via")).append('\n');
        s.append('\n');
        int skip = Math.max(0, core.log.size() - 18), i = 0;
        for (String x : core.log) if (i++ >= skip) s.append(x).append('\n');
        body.setText(s.toString());
    }

    // ---------- događaji ----------

    @Override public void changed(String ev, JSONObject e) {
        switch (ev) {
            case "setup": show(e); break;
            case "login":
                if (send != null) send.label("Poveži", false);
                if (!e.optBoolean("ok")) { error(e.optString("msg")); break; }
                cams = e.optJSONArray("cams");
                if (cams != null && cams.length() == 1) core.pick(cams.optJSONObject(0).optString("id"));
                else go(PICK);
                break;
            case "account": // povezano, s telefona ili daljinskim
                Prefs.sp(this).edit().putBoolean("on", true).apply();
                go(OverlayService.allowed(this) ? MAIN : ALLOW);
                OverlayService.sync(this);
                break;
            case "log": case "stat": case "state": case "cam":
                paint();
                lines();
                break;
        }
    }
}
