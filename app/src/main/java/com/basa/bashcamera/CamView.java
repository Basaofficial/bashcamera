package com.basa.bashcamera;

import android.content.Context;
import android.graphics.*;
import android.graphics.drawable.GradientDrawable;
import android.view.*;
import android.widget.*;
import org.json.JSONObject;

/** Slika s kamere s natpisom dok se kamera budi. Zadnja slika ostaje dok ne stigne nova. */
final class CamView extends FrameLayout implements TextureView.SurfaceTextureListener, Core.Listener {
    Surface surface;
    private final TextureView video;
    private final TextView label;
    private final float textSize;
    private float ratio = 16f / 9;
    private boolean fit; // puni ekran: zadrži omjer slike

    CamView(Context c, boolean window) {
        super(c);
        fit = !window;
        textSize = window ? 12 : 20;
        setBackgroundColor(Color.BLACK);
        video = new TextureView(c);
        video.setSurfaceTextureListener(this);
        addView(video, new LayoutParams(-1, -1, Gravity.CENTER));
        label = Ui.text(c, "", textSize, Ui.INK, true);
        label.setGravity(Gravity.CENTER);
        label.setBackgroundColor(0x99000000);
        int p = Ui.dp(c, 8);
        label.setPadding(p, p, p, p);
        addView(label, new LayoutParams(-1, -1));
        if (window) {
            final int r = Ui.dp(c, 10);
            setOutlineProvider(new ViewOutlineProvider() {
                @Override public void getOutline(View v, Outline o) { o.setRoundRect(0, 0, v.getWidth(), v.getHeight(), r); }
            });
            setClipToOutline(true);
            GradientDrawable g = new GradientDrawable();
            g.setCornerRadius(r);
            g.setStroke(Ui.dp(c, 1), 0x40FFFFFF);
            View edge = new View(c);
            edge.setBackground(g);
            addView(edge, new LayoutParams(-1, -1));
        }
    }

    float ratio() { return ratio; }

    interface Resized { void run(); }
    Resized onRatio;

    void aspect(int w, int h) {
        if (w <= 0 || h <= 0) return;
        float r = (float) w / h;
        if (Math.abs(r - ratio) < 0.01) return;
        ratio = r;
        requestLayout();
        if (onRatio != null) onRatio.run();
    }

    @Override protected void onMeasure(int ws, int hs) {
        super.onMeasure(ws, hs);
        if (!fit) return;
        int w = getMeasuredWidth(), h = getMeasuredHeight();
        if (w * 1f / h > ratio) w = Math.round(h * ratio); else h = Math.round(w / ratio);
        video.measure(MeasureSpec.makeMeasureSpec(w, MeasureSpec.EXACTLY), MeasureSpec.makeMeasureSpec(h, MeasureSpec.EXACTLY));
    }

    @Override protected void onAttachedToWindow() {
        super.onAttachedToWindow();
        Core.get(getContext()).add(this);
        show();
    }

    @Override protected void onDetachedFromWindow() {
        Core.get(getContext()).remove(this);
        super.onDetachedFromWindow();
    }

    @Override public void changed(String ev, JSONObject e) { if (ev.equals("state")) show(); }

    private void show() {
        Core k = Core.get(getContext());
        String t = text(k.state);
        boolean on = !t.isEmpty();
        if (on) label.setText(t);
        label.animate().cancel();
        label.animate().alpha(on ? 1 : 0).setStartDelay(on ? 600 : 0).setDuration(250).start();
    }

    static String text(String state) {
        switch (state) {
            case "login": return "Povezujem se…";
            case "wake": case "stall": return "Budim kameru…";
            case "retry": return "Kamera se ne javlja,\npokušavam ponovo";
            case "error": return "Prijava nije uspjela.\nOtvori Bash Camera.";
            default: return "";
        }
    }

    @Override public void onSurfaceTextureAvailable(SurfaceTexture t, int w, int h) {
        surface = new Surface(t);
        Core.get(getContext()).attach(this);
    }

    @Override public boolean onSurfaceTextureDestroyed(SurfaceTexture t) {
        Core.get(getContext()).detach(this);
        if (surface != null) surface.release();
        surface = null;
        return true;
    }

    @Override public void onSurfaceTextureSizeChanged(SurfaceTexture t, int w, int h) {}
    @Override public void onSurfaceTextureUpdated(SurfaceTexture t) {}
}
