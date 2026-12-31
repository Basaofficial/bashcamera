package com.basa.bashcamera;

import android.app.Activity;
import android.content.*;
import android.net.Uri;
import android.os.*;
import android.provider.Settings;
import android.text.InputType;
import android.text.method.LinkMovementMethod;
import android.view.*;
import android.view.inputmethod.*;
import android.widget.*;
import java.util.*;
import org.json.*;

/** Dodavanje i izbor kamera i postavke prozora. Sve radi daljinskim. */
public class MainActivity extends Activity implements Core.Listener {
    private static final int MAIN = 0, ADD = 1, TYPE = 2, PICK = 3, ALLOW = 4, DIAG = 5, CAMS = 6;
    private static final int RED = 0xFFFF6B6B;

    private Core core;
    private int screen = -1;
    private FrameLayout root;
    private TextView status, dot, note, body, url;
    private QrView qr;
    private boolean noOverlayPage;

    // dodavanje
    private LinearLayout list;
    private final Map<String, Ui.Row> rows = new HashMap<>();
    private Ui.Row manual;
    private JSONObject target; // izabrana Dahua kamera; null = nalog LSC Smart Connect
    private EditText host, user, pass;
    private Ui.Row send;
    private int busy; // broj prijave koja je u toku, 0 kad je nema
    private JSONArray offer = new JSONArray();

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
            Prefs.put(this, new JSONArray().put(Prefs.tuya("eu-central", i.getStringExtra("user"), i.getStringExtra("pass"),
                    i.getStringExtra("dev"), "Outdoor Battery Solar PTZ Camera")), i.getStringExtra("dev"));
    }

    private static boolean adding(int s) { return s == ADD || s == TYPE || s == PICK; }

    @Override protected void onStart() {
        super.onStart();
        core.add(this);
        if (!Prefs.hasCam(this)) go(ADD);
        else if (Prefs.on(this) && !OverlayService.allowed(this)) go(ALLOW);
        else if (screen != MAIN && screen != DIAG && screen != CAMS) go(MAIN);
        else paint();
        OverlayService.sync(this);
    }

    @Override protected void onStop() {
        super.onStop();
        core.remove(this);
        if (adding(screen)) {
            core.setup(false);
            OverlayService.hide("setup", false);
            screen = -1;
        }
    }

    @Override public void onBackPressed() {
        if (screen == TYPE || screen == PICK) go(ADD);
        else if (screen == ADD && Prefs.hasCam(this)) go(CAMS);
        else if (screen == DIAG || screen == ALLOW || screen == CAMS) go(Prefs.hasCam(this) ? MAIN : ADD);
        else super.onBackPressed();
    }

    // ---------- ekrani ----------

    private void go(int s) {
        boolean was = adding(screen), is = adding(s);
        screen = s;
        if (is != was) {
            core.setup(is);
            OverlayService.hide("setup", is);
        }
        root.removeAllViews();
        status = dot = note = body = url = null;
        qr = null;
        list = null;
        manual = send = null;
        host = user = pass = null;
        busy = 0;
        rows.clear();
        keyboard();
        switch (s) {
            case ADD: addScreen(); break;
            case TYPE: typeScreen(); break;
            case PICK: pickScreen(); break;
            case ALLOW: allowScreen(); break;
            case DIAG: diagScreen(); break;
            case CAMS: camsScreen(); break;
            default: mainScreen();
        }
    }

    /** Skloni tastaturu, inače ostane preko sljedećeg ekrana. */
    private void keyboard() {
        ((InputMethodManager) getSystemService(INPUT_METHOD_SERVICE)).hideSoftInputFromWindow(root.getWindowToken(), 0);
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
        l.setPadding(p, Ui.dp(this, 24), p, Ui.dp(this, 24));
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
        l.addView(v, Ui.wide(this, 8));
        return v;
    }

    private Ui.Row row(LinearLayout l, String t, String v, Runnable r) {
        Ui.Row x = new Ui.Row(this, t, v, r);
        l.addView(x);
        return x;
    }

    // ---------- glavni meni ----------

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
        l.addView(st, Ui.wide(this, 2));

        final Ui.Row[] on = new Ui.Row[1];
        on[0] = row(l, "Kamera u ćošku", Prefs.on(this) ? "Uključeno" : "Isključeno", () -> {
            boolean now = !Prefs.on(this);
            sp.edit().putBoolean("on", now).apply();
            on[0].value.setText(now ? "Uključeno" : "Isključeno");
            if (now && !OverlayService.allowed(this)) { go(ALLOW); return; }
            OverlayService.sync(this);
            paint();
        });
        JSONObject cam = Prefs.cam(this);
        row(l, "Kamere", cam == null ? "" : cam.optString("name"), () -> go(CAMS));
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
        cycle(l, "Veličina", Prefs.SIZES, Prefs.size(this), "size");
        cycle(l, "Prozirnost", Prefs.CLEAR, Prefs.clear(this), "clear");
        final Ui.Row[] q = new Ui.Row[1];
        q[0] = row(l, "Slika", sp.getString("q", "sd").equals("hd") ? "Oštra" : "Obična", () -> {
            boolean hd = !sp.getString("q", "sd").equals("hd");
            core.quality(hd ? "hd" : "sd");
            q[0].value.setText(hd ? "Oštra" : "Obična");
        });
        row(l, "Puni ekran", "", () -> startActivity(new Intent(this, FullActivity.class)));
        row(l, "Dijagnostika", "", () -> go(DIAG));
        note = Ui.text(this, "Kamera mora stalno biti na punjaču, inače će se isprazniti.", 14, Ui.SOFT, false);
        l.addView(note, Ui.wide(this, 10));
        paint();
        on[0].requestFocus();
    }

    /** Red koji na OK prelazi na sljedeću vrijednost i odmah je primijeni na prozor. */
    private void cycle(LinearLayout l, String name, String[] names, int now, String key) {
        final int[] k = {now};
        final Ui.Row[] r = new Ui.Row[1];
        r[0] = row(l, name, names[now], () -> {
            k[0] = (k[0] + 1) % names.length;
            Prefs.sp(this).edit().putInt(key, k[0]).apply();
            r[0].value.setText(names[k[0]]);
            OverlayService.sync(this);
        });
    }

    private void paint() {
        if (status == null) return;
        boolean dahua = Prefs.dahua(Prefs.cam(this));
        String t;
        int color = Ui.WARN;
        switch (core.state) {
            case "live":
                t = "Uživo";
                color = Ui.OK;
                if (core.stat != null) t += "  ·  " + core.stat.optInt("w") + "×" + core.stat.optInt("h");
                break;
            case "login": t = "Povezujem se…"; break;
            case "wake": t = "Budim kameru, do 15 sekundi…"; break;
            case "stall": t = dahua ? "Nema slike, spajam se ponovo…" : "Budim kameru, do 15 sekundi…"; break;
            case "retry": t = dahua && !core.message.isEmpty() ? core.message : "Kamera se ne javlja, pokušavam ponovo"; break;
            case "error": t = core.message.isEmpty() ? "Prijava nije uspjela. Otvori Kamere." : core.message; color = RED; break;
            default: t = Prefs.on(this) ? "Čekam" : dahua ? "Isključeno" : "Isključeno, kamera spava"; color = Ui.SOFT;
        }
        status.setText(t);
        dot.setTextColor(color);
        note.setVisibility(core.battery ? View.VISIBLE : View.GONE);
    }

    // ---------- spremljene kamere ----------

    private void camsScreen() {
        LinearLayout l = column(520, Prefs.left(this) && Prefs.on(this));
        title(l, "Kamere");
        para(l, "OK bira kameru za ćošak. Drži OK da kameru ukloniš.");
        JSONArray all = Prefs.cams(this);
        JSONObject cur = Prefs.cam(this);
        for (int i = 0; i < all.length(); i++) {
            final JSONObject c = all.optJSONObject(i);
            final String id = c.optString("id"), name = c.optString("name", "Kamera");
            boolean me = cur != null && id.equals(cur.optString("id"));
            final String where = c.optBoolean("bad") ? "treba nova šifra" : (me ? "u ćošku  ·  " : "") + (Prefs.dahua(c) ? c.optString("host") : "LSC");
            final boolean[] doomed = {false};
            final Ui.Row[] r = new Ui.Row[1];
            r[0] = row(l, name, where, () -> {
                if (doomed[0]) {
                    Prefs.remove(this, id);
                    if (!Prefs.hasCam(this)) { core.select(""); OverlayService.sync(this); go(ADD); return; }
                    core.select(Prefs.cam(this).optString("id"));
                    go(CAMS);
                } else if (c.optBoolean("bad")) {
                    target = Prefs.set("ip", c.optString("host"), "name", name);
                    go(TYPE);
                } else {
                    core.select(id);
                    go(MAIN);
                }
            });
            r[0].setOnLongClickListener(v -> {
                doomed[0] = true;
                r[0].name.setText("Ukloni " + name + "?");
                r[0].value.setText("OK potvrđuje");
                return true;
            });
            r[0].left = () -> {
                if (!doomed[0]) return;
                doomed[0] = false;
                r[0].name.setText(name);
                r[0].value.setText(where);
            };
            if (me) r[0].requestFocus();
        }
        row(l, "Dodaj kameru", "", () -> go(ADD));
    }

    // ---------- dodavanje ----------

    private void addScreen() {
        LinearLayout l = column(500, false);
        title(l, "Dodaj kameru");
        status = para(l, "");
        list = new LinearLayout(this);
        list.setOrientation(LinearLayout.VERTICAL);
        list.setClipChildren(false);
        l.setClipChildren(false);
        l.addView(list, new LinearLayout.LayoutParams(-1, -2));
        note = para(l, "");
        note.setTextColor(RED);
        note.setVisibility(View.GONE);
        manual = row(l, "Upiši adresu Dahua kamere", "", () -> { target = Prefs.set("ip", "", "name", "Dahua kamera"); go(TYPE); });
        row(l, "LSC Smart Connect", "Action kamera", () -> { target = null; go(TYPE); });
        manual.requestFocus();

        if (!narrow()) {
            LinearLayout r = new LinearLayout(this);
            r.setOrientation(LinearLayout.VERTICAL);
            r.setGravity(Gravity.CENTER_HORIZONTAL);
            qr = new QrView(this);
            r.addView(qr, new LinearLayout.LayoutParams(Ui.dp(this, 230), Ui.dp(this, 230)));
            TextView t = Ui.text(this, "Lakše je s telefona", 19, Ui.INK, true);
            t.setGravity(Gravity.CENTER);
            r.addView(t, Ui.wide(this, 18));
            url = Ui.text(this, "", 15, Ui.SOFT, false);
            url.setGravity(Gravity.CENTER);
            url.setLineSpacing(0, 1.2f);
            r.addView(url, Ui.wide(this, 6));
            FrameLayout.LayoutParams lp = new FrameLayout.LayoutParams(Ui.dp(this, 330), -2, Gravity.RIGHT | Gravity.CENTER_VERTICAL);
            lp.rightMargin = Ui.dp(this, 60);
            root.addView(r, lp);
            if (last != null) code(last);
        }
        cameras();
    }

    /** Osvježi listu nađenih kamera, a da se izbor na ekranu ne pomjera. */
    private void cameras() {
        if (list == null) return;
        for (int i = 0; i < core.found.length(); i++) {
            final JSONObject d = core.found.optJSONObject(i);
            String key = d.optString("serial", d.optString("ip")), at = d.optString("ip");
            if (d.optInt("ch") > 1) at += "  ·  " + d.optInt("ch") + " kanala";
            if (d.optBoolean("other")) at += "  ·  druga mreža";
            else if (d.optBoolean("fresh")) at += "  ·  nema šifru";
            Ui.Row r = rows.get(key);
            if (r == null && (r = rows.remove(d.optString("ip"))) != null) rows.put(key, r); // ista kamera, sad se zna i ko je
            if (r == null) {
                r = row(list, "", "", null);
                rows.put(key, r);
                if (rows.size() == 1 && manual.isFocused()) r.requestFocus();
            }
            r.name.setText(d.optString("name"));
            r.value.setText(at);
            r.setOnClickListener(v -> choose(d));
        }
        JSONArray nets = Core.nets();
        String net = nets.length() == 0 ? "" : nets.optString(0).replaceAll("\\.\\d+/.*", ".x");
        status.setText(net.isEmpty() ? "TV nije na mreži. Spoji ga na Wi-Fi ili kabl."
                : rows.size() > 0 ? "Dahua kamere na mreži " + net + ":"
                : core.seeking ? "Tražim Dahua kamere na mreži " + net + "…"
                : "Na mreži " + net + " se nije javila nijedna Dahua kamera. TV i kamera moraju biti na istoj mreži.");
    }

    private void choose(JSONObject d) {
        if (d.optBoolean("other")) error("Ova kamera ima adresu " + d.optString("ip") + ", a TV je u drugoj mreži. Promijeni joj adresu u aplikaciji ConfigTool.");
        else if (d.optBoolean("fresh")) error("Ova kamera još nema šifru. Prvo je podesi u aplikaciji DMSS ili ConfigTool.");
        else { target = d; go(TYPE); }
    }

    private JSONObject last; // zadnji QR kod

    private void code(JSONObject e) {
        last = e;
        if (qr == null) return;
        qr.set(e.optJSONArray("qr"));
        String u = e.optString("url");
        url.setText(u.isEmpty() ? "" : "Skeniraj kod i tamo upiši šifru.\nTelefon mora biti na istoj mreži.\n" + u.replace("http://", ""));
    }

    private EditText field(LinearLayout l, String label, int type, int action) {
        l.addView(Ui.text(this, label, 15, Ui.SOFT, false), Ui.wide(this, 14));
        final EditText e = new EditText(this);
        e.setTextColor(Ui.INK);
        e.setTextSize(18);
        e.setSingleLine();
        e.setInputType(type);
        e.setImeOptions(action | EditorInfo.IME_FLAG_NO_EXTRACT_UI);
        int p = Ui.dp(this, 13);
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

    private static final int TEXT = InputType.TYPE_CLASS_TEXT, HIDDEN = TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD,
            SHOWN = TEXT | InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD;

    private void typeScreen() {
        LinearLayout l = column(540, false);
        boolean dahua = target != null, manual = dahua && target.optString("ip").isEmpty();
        title(l, dahua ? target.optString("name") : "LSC Smart Connect");
        if (dahua && !manual) para(l, target.optString("ip"));
        if (manual) host = field(l, "Adresa kamere, npr. 192.168.1.108", TEXT | InputType.TYPE_TEXT_VARIATION_URI, EditorInfo.IME_ACTION_NEXT);
        user = field(l, dahua ? "Korisnik" : "E-mail iz te aplikacije", dahua ? SHOWN : TEXT | InputType.TYPE_TEXT_VARIATION_EMAIL_ADDRESS, EditorInfo.IME_ACTION_NEXT);
        if (dahua) user.setText("admin");
        pass = field(l, "Šifra", HIDDEN, EditorInfo.IME_ACTION_DONE);
        pass.setOnEditorActionListener((v, action, e) -> {
            if (e == null || e.getAction() == KeyEvent.ACTION_DOWN) submit();
            return true;
        });
        final Ui.Row[] eye = new Ui.Row[1];
        eye[0] = row(l, "Prikaži šifru", "", () -> {
            boolean show = pass.getInputType() == HIDDEN;
            pass.setInputType(show ? SHOWN : HIDDEN);
            pass.setSelection(pass.length());
            eye[0].name.setText(show ? "Sakrij šifru" : "Prikaži šifru");
        });
        send = row(l, "Poveži", "", this::submit);
        final JSONObject same = dahua && !manual ? known(target) : null;
        if (same != null) row(l, "Ista šifra kao " + same.optString("name"), "", () -> login(target.optString("ip"), same.optString("user"), same.optString("pass")));
        note = para(l, "");
        note.setTextColor(RED);
        note.setVisibility(View.GONE);
        (manual ? host : dahua ? pass : user).requestFocus();
    }

    /** Druga spremljena Dahua kamera, čija se šifra može iskoristiti i ovdje. */
    private JSONObject known(JSONObject d) {
        JSONArray all = Prefs.cams(this);
        for (int i = 0; i < all.length(); i++) {
            JSONObject c = all.optJSONObject(i);
            if (Prefs.dahua(c) && !c.optBoolean("bad") && !c.optString("serial").equals(d.optString("serial")) && !c.optString("host").equals(d.optString("ip"))) return c;
        }
        return null;
    }

    private void submit() {
        if (user.length() == 0 || pass.length() == 0) { error(target == null ? "Upiši e-mail i šifru." : "Upiši korisnika i šifru."); return; }
        login(host != null ? host.getText().toString() : target == null ? "" : target.optString("ip"), user.getText().toString(), pass.getText().toString());
    }

    private void login(String at, String u, String p) {
        if (busy != 0) return;
        keyboard();
        error("");
        send.name.setText("Prijavljujem se…");
        busy = core.login(target == null ? "tuya" : "dahua", at, u, p);
    }

    private void error(String s) {
        if (note == null) return;
        note.setText(s);
        note.setVisibility(s.isEmpty() ? View.GONE : View.VISIBLE);
        if (!s.isEmpty()) note.post(() -> { if (note != null) note.requestRectangleOnScreen(new android.graphics.Rect(0, 0, 1, note.getHeight())); });
    }

    private void pickScreen() {
        LinearLayout l = column(520, false);
        title(l, "Koja kamera?");
        para(l, "Izabrana ide u ćošak. Ostale su spremljene pod Kamere.");
        for (int i = 0; i < offer.length(); i++) {
            final JSONObject c = offer.optJSONObject(i);
            Ui.Row r = row(l, c.optString("name", "Kamera"), "", () -> core.pick(c.optString("id")));
            if (i == 0) r.requestFocus();
        }
    }

    // ---------- dozvola i dijagnostika ----------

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
        JSONObject t = core.stat;
        if (t != null) {
            s.append(t.optInt("w")).append('×').append(t.optInt("h")).append("  ").append(t.optDouble("fps"))
                    .append(" sl/s  ").append(t.optInt("kbps")).append(" kbit/s  uživo ").append(t.optInt("live")).append(" s  ");
            if (t.has("stage")) s.append("faza ").append(t.optInt("stage")).append("  ");
            s.append(t.optString("via")).append('\n');
        }
        s.append('\n');
        int skip = Math.max(0, core.log.size() - 18), i = 0;
        for (String x : core.log) if (i++ >= skip) s.append(x).append('\n');
        body.setText(s.toString());
    }

    // ---------- događaji ----------

    @Override public void changed(String ev, JSONObject e) {
        switch (ev) {
            case "setup": code(e); break;
            case "found": cameras(); break;
            case "login":
                if (e.optInt("n") != busy && screen != PICK) break; // odgovor na prijavu od koje se odustalo
                busy = 0;
                if (send != null) send.name.setText("Poveži");
                if (!e.optBoolean("ok")) { error(e.optString("msg")); break; }
                offer = e.optJSONArray("cams");
                if (offer != null && offer.length() == 1) core.pick(offer.optJSONObject(0).optString("id"));
                else if (offer != null) go(PICK);
                break;
            case "added": // dodano, s telefona ili daljinskim
                Prefs.sp(this).edit().putBoolean("on", true).apply();
                go(OverlayService.allowed(this) ? MAIN : ALLOW);
                OverlayService.sync(this);
                break;
            case "log": case "stat": case "state": case "cam":
                if (screen == MAIN) paint();
                lines();
                break;
        }
    }
}
