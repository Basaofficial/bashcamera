package com.basa.bashcamera;

import android.content.Context;
import android.graphics.Typeface;
import android.graphics.drawable.*;
import android.view.*;
import android.widget.*;

final class Ui {
    static final int INK = 0xFFFFFFFF, SOFT = 0xFFA1A1A6, OK = 0xFF7CFF01, WARN = 0xFFFFB340;

    static int dp(Context c, float v) { return Math.round(v * c.getResources().getDisplayMetrics().density); }

    static TextView text(Context c, String s, float sp, int color, boolean bold) {
        TextView t = new TextView(c);
        t.setText(s);
        t.setTextSize(sp);
        t.setTextColor(color);
        t.setTypeface(Typeface.create(bold ? "sans-serif-medium" : "sans-serif", Typeface.NORMAL));
        return t;
    }

    static GradientDrawable fill(Context c, int color, float r) {
        GradientDrawable g = new GradientDrawable();
        g.setColor(color);
        g.setCornerRadius(dp(c, r));
        return g;
    }

    static GradientDrawable glass(Context c, int color, float r) {
        GradientDrawable g = fill(c, color, r);
        g.setStroke(Math.max(1, dp(c, 1)), 0x26FFFFFF);
        return g;
    }

    static LinearLayout.LayoutParams wide(Context c, float top) {
        LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(-1, -2);
        p.topMargin = dp(c, top);
        return p;
    }

    /** Red u meniju: naziv lijevo, vrijednost desno. Označen red je bijel, kao na Apple TV-u. */
    static final class Row extends LinearLayout {
        final TextView name, value;
        Runnable left; // red je izgubio izbor

        Row(Context c, String title, String val, Runnable click) {
            super(c);
            setGravity(Gravity.CENTER_VERTICAL);
            setMinimumHeight(dp(c, 44));
            int p = dp(c, 18);
            setPadding(p, dp(c, 7), p, dp(c, 7));
            name = text(c, title, 17, INK, true);
            value = text(c, val, 16, SOFT, false);
            value.setGravity(Gravity.END);
            value.setSingleLine();
            value.setEllipsize(android.text.TextUtils.TruncateAt.END);
            addView(name, new LayoutParams(-2, -2));
            LayoutParams v = new LayoutParams(0, -2, 1);
            v.leftMargin = p;
            addView(value, v);
            setFocusable(true);
            setClickable(true);
            if (click != null) setOnClickListener(x -> click.run());
            setOnFocusChangeListener((x, on) -> {
                paint(on);
                if (!on && left != null) left.run();
            });
            setLayoutParams(wide(c, 7));
            paint(false);
        }

        private void paint(boolean on) {
            setBackground(on ? fill(getContext(), 0xFFFFFFFF, 14) : glass(getContext(), 0x1AFFFFFF, 14));
            name.setTextColor(on ? 0xFF000000 : INK);
            value.setTextColor(on ? 0xFF3A3A3C : SOFT);
            animate().scaleX(on ? 1.03f : 1).scaleY(on ? 1.03f : 1).setDuration(120).start();
        }
    }

    private Ui() {}
}
