package com.basa.bashcamera;

import android.accessibilityservice.AccessibilityService;
import android.content.Intent;
import android.view.accessibility.AccessibilityEvent;

/** Za televizore koji nemaju dozvolu „preko drugih aplikacija". Ne čita ništa, samo smije držati prozor. */
public class AccessService extends AccessibilityService {
    static AccessService me;

    @Override protected void onServiceConnected() {
        me = this;
        OverlayService.sync(this);
    }

    @Override public boolean onUnbind(Intent i) {
        me = null;
        OverlayService.sync(this);
        return super.onUnbind(i);
    }

    @Override public void onAccessibilityEvent(AccessibilityEvent e) {}
    @Override public void onInterrupt() {}
}
