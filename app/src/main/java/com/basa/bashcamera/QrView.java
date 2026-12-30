package com.basa.bashcamera;

import android.content.Context;
import android.graphics.*;
import android.view.View;
import org.json.JSONArray;

final class QrView extends View {
    private final Paint p = new Paint();
    private JSONArray rows;

    QrView(Context c) {
        super(c);
        p.setColor(0xFF000000);
        setBackground(Ui.fill(c, 0xFFFFFFFF, 18));
        setContentDescription("QR kod za povezivanje telefona");
    }

    void set(JSONArray r) { rows = r; invalidate(); }

    @Override protected void onDraw(Canvas c) {
        if (rows == null || rows.length() == 0) return;
        int n = rows.length(), cell = Math.min(getWidth(), getHeight()) / (n + 6);
        int x0 = (getWidth() - cell * n) / 2, y0 = (getHeight() - cell * n) / 2;
        for (int y = 0; y < n; y++) {
            String s = rows.optString(y);
            for (int x = 0; x < s.length(); x++)
                if (s.charAt(x) == '1') c.drawRect(x0 + x * cell, y0 + y * cell, x0 + (x + 1) * cell, y0 + (y + 1) * cell, p);
        }
    }
}
