package com.androidmac.client.inputshare;

import android.graphics.PointF;
import android.os.IBinder;
import android.os.SystemClock;
import android.view.InputDevice;
import android.view.InputEvent;
import android.view.MotionEvent;
import java.lang.reflect.Field;
import java.lang.reflect.Method;

/** Device-specific calls are isolated here. No guessed coordinates or global setting changes. */
final class AndroidInput {
    private final Object input = service("input", "android.hardware.input.IInputManager");
    private final Object window = service("window", "android.view.IWindowManager");
    private final Class<?> inputType = Class.forName("android.hardware.input.IInputManager");
    private final Method cursor = inputType.getMethod("getCursorPositionInLogicalDisplay", int.class);
    private final Method inject = inputType.getMethod("injectInputEvent", InputEvent.class, int.class);
    private final Method keyguard = Class.forName("android.view.IWindowManager").getMethod("isKeyguardLocked");
    private final Object displays;
    private final Method displayInfo;
    // DisplayInfo width/height/rotation, resolved on first use (published whole via volatile).
    private volatile Field[] infoFields;

    AndroidInput() throws Exception {
        Class<?> c = Class.forName("android.hardware.display.DisplayManagerGlobal");
        displays = c.getMethod("getInstance").invoke(null);
        displayInfo = c.getMethod("getDisplayInfo", int.class);
        position(); // Fail before an input device is created on an unsupported system.
    }

    PointF position() throws Exception {
        PointF p = (PointF) cursor.invoke(input, 0);
        if (p == null || !Float.isFinite(p.x) || !Float.isFinite(p.y)) throw new IllegalStateException("native cursor unavailable");
        return p;
    }

    int[] display() throws Exception {
        Object d = displayInfo.invoke(displays, 0);
        Field[] f = infoFields;
        if (f == null) {
            Class<?> t = d.getClass();
            f = new Field[]{t.getField("logicalWidth"), t.getField("logicalHeight"), t.getField("rotation")};
            infoFields = f;
        }
        return new int[]{f[0].getInt(d), f[1].getInt(d), f[2].getInt(d)};
    }

    boolean locked() throws Exception { return (Boolean) keyguard.invoke(window); }

    void scroll(float horizontal, float vertical, int buttons) throws Exception {
        PointF p = position();
        scroll(p.x, p.y, horizontal, vertical, buttons);
    }

    void scroll(float x, float y, float horizontal, float vertical, int buttons) throws Exception {
        MotionEvent.PointerProperties props = new MotionEvent.PointerProperties();
        props.id = 0; props.toolType = MotionEvent.TOOL_TYPE_MOUSE;
        MotionEvent.PointerCoords coords = new MotionEvent.PointerCoords();
        coords.x = x; coords.y = y;
        coords.setAxisValue(MotionEvent.AXIS_HSCROLL, horizontal);
        coords.setAxisValue(MotionEvent.AXIS_VSCROLL, vertical);
        long now = SystemClock.uptimeMillis();
        MotionEvent e = MotionEvent.obtain(now, now, MotionEvent.ACTION_SCROLL, 1,
                new MotionEvent.PointerProperties[]{props}, new MotionEvent.PointerCoords[]{coords},
                0, buttons, 1, 1, 0, 0, InputDevice.SOURCE_MOUSE, 0);
        try {
            if (!(Boolean) inject.invoke(input, e, 0)) throw new IllegalStateException("scroll injection refused");
        } finally { e.recycle(); }
    }

    private static Object service(String name, String type) {
        try {
            Object binder = Class.forName("android.os.ServiceManager").getMethod("getService", String.class).invoke(null, name);
            return Class.forName(type + "$Stub").getMethod("asInterface", IBinder.class).invoke(null, binder);
        } catch (Exception e) { throw new IllegalStateException("system service unavailable: " + name, e); }
    }
}
