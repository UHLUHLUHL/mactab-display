package com.androidmac.client.inputshare;

import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.Paint;
import android.graphics.PixelFormat;
import android.graphics.PorterDuff;
import android.graphics.RuntimeShader;
import android.os.Build;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.SystemClock;
import android.view.Display;
import android.view.Surface;
import java.lang.reflect.Method;

/**
 * Liquid-glass edge feedback drawn on a SurfaceFlinger layer from a dedicated render thread, with a
 * fixed full-edge buffer (never repositioned while animating). Same model as the Mac side:
 * - Approach (tablet cursor near the Mac edge): a small bead condenses in a low lens on the edge.
 * - Absorb (cursor leaving for the Mac): the bead is pulled through the edge and a ripple runs out.
 * - Peek (Mac cursor pushing toward the tablet): the lens gathers where the cursor will arrive.
 * - Emerge (cursor arriving): the lens swells, a bead breaks out with the cursor, pinches off and
 *   dissolves.
 * The shape is a signed distance field (height-field lens + ellipse bead, smooth-unioned) evaluated
 * in an AGSL shader with a Glisse-style rim light.
 */
final class EdgeOverlay implements AutoCloseable {
    private enum Mode { IDLE, APPROACH, PEEK, CANCEL, EMERGE, ABSORB }

    /** Recognition zone in dp, matching the Mac side. */
    static final float ZONE_DP = 8f;
    private static final float DEPTH_DP = 96f;
    private static final float MAX_UNTRUSTED_ALPHA = 0.78f;

    private static final Class<?> CONTROL_CLASS;
    private static final Class<?> TRANSACTION_CLASS;
    private static final Method BUILDER_SET_NAME;
    private static final Method BUILDER_SET_BUFFER_SIZE;
    private static final Method BUILDER_SET_FORMAT;
    private static final Method BUILDER_BUILD;
    private static final Method CONTROL_RELEASE;
    private static final Method TX_SET_LAYER_STACK;
    private static final Method TX_SET_LAYER;
    private static final Method TX_SET_POSITION;
    private static final Method TX_SET_ALPHA;
    private static final Method TX_SHOW;
    private static final Method TX_HIDE;
    private static final Method TX_APPLY;
    private static final Method TX_CLOSE;
    private static final Method TX_SET_TRUSTED_BOOL;
    private static final Method TX_SET_TRUSTED_INT;
    private static final Method TX_SET_FRAME_RATE;

    static {
        try {
            CONTROL_CLASS = Class.forName("android.view.SurfaceControl");
            TRANSACTION_CLASS = Class.forName("android.view.SurfaceControl$Transaction");
            Class<?> builder = Class.forName("android.view.SurfaceControl$Builder");
            BUILDER_SET_NAME = builder.getMethod("setName", String.class);
            BUILDER_SET_BUFFER_SIZE = builder.getMethod("setBufferSize", int.class, int.class);
            BUILDER_SET_FORMAT = builder.getMethod("setFormat", int.class);
            BUILDER_BUILD = builder.getMethod("build");
            CONTROL_RELEASE = CONTROL_CLASS.getMethod("release");
            TX_SET_LAYER_STACK = TRANSACTION_CLASS.getMethod("setLayerStack", CONTROL_CLASS, int.class);
            TX_SET_LAYER = TRANSACTION_CLASS.getMethod("setLayer", CONTROL_CLASS, int.class);
            TX_SET_POSITION = TRANSACTION_CLASS.getMethod("setPosition", CONTROL_CLASS, float.class, float.class);
            TX_SET_ALPHA = TRANSACTION_CLASS.getMethod("setAlpha", CONTROL_CLASS, float.class);
            TX_SHOW = TRANSACTION_CLASS.getMethod("show", CONTROL_CLASS);
            TX_HIDE = TRANSACTION_CLASS.getMethod("hide", CONTROL_CLASS);
            TX_APPLY = TRANSACTION_CLASS.getMethod("apply");
            TX_CLOSE = TRANSACTION_CLASS.getMethod("close");
            Method trustedBool = null;
            Method trustedInt = null;
            Method frameRate = null;
            try { trustedBool = TRANSACTION_CLASS.getMethod("setTrustedOverlay", CONTROL_CLASS, boolean.class); } catch (NoSuchMethodException ignored) {}
            try { trustedInt = TRANSACTION_CLASS.getMethod("setTrustedOverlay", CONTROL_CLASS, int.class); } catch (NoSuchMethodException ignored) {}
            try { frameRate = TRANSACTION_CLASS.getMethod("setFrameRate", CONTROL_CLASS, float.class, int.class); } catch (NoSuchMethodException ignored) {}
            TX_SET_TRUSTED_BOOL = trustedBool;
            TX_SET_TRUSTED_INT = trustedInt;
            TX_SET_FRAME_RATE = frameRate;
        } catch (Exception e) {
            throw new ExceptionInInitializerError(e);
        }
    }

    // Signed distance field of the liquid (dp; x along the edge, y in from it; negative inside),
    // shaded as clear glass: faint body, Glisse rim (bright line at the edge + soft inner glow,
    // keyed from the upper left with a weaker echo) and a soft contact shadow outside.
    private static final String SHADER =
            "uniform float2 res;\n" +
            "uniform float scale;\n" +
            "uniform float edgeKind;\n" +
            "uniform float3 pool;\n" +
            "uniform float2 ripple;\n" +
            "uniform float4 drop;\n" +
            "uniform float blend;\n" +
            "float2 toField(float2 p) {\n" +
            "  float a; float n;\n" +
            "  if (edgeKind < 0.5) { a = p.x; n = p.y; }\n" +
            "  else if (edgeKind < 1.5) { a = p.x; n = res.y - p.y; }\n" +
            "  else if (edgeKind < 2.5) { a = p.y; n = p.x; }\n" +
            "  else { a = p.y; n = res.x - p.x; }\n" +
            "  return float2(a, n) / scale;\n" +
            "}\n" +
            "float2 bump(float x, float cx, float halfW, float h) {\n" +
            "  if (halfW <= 0.5 || h <= 0.05) return float2(0.0);\n" +
            "  float u = (x - cx) / halfW;\n" +
            "  if (abs(u) >= 1.0) return float2(0.0);\n" +
            "  float a = 1.0 - u * u;\n" +
            "  return float2(h * a * a, h * 2.0 * a * (-2.0 * u) / halfW);\n" +
            "}\n" +
            "float sdf(float2 q) {\n" +
            "  float2 b = bump(q.x, pool.x, pool.y * 0.5, pool.z);\n" +
            "  if (ripple.y > 0.3) {\n" +
            "    float2 r1 = bump(q.x, pool.x - ripple.x, ripple.y * 1.6, ripple.y * 0.45);\n" +
            "    if (r1.x > b.x) b = r1;\n" +
            "    float2 r2 = bump(q.x, pool.x + ripple.x, ripple.y * 1.6, ripple.y * 0.45);\n" +
            "    if (r2.x > b.x) b = r2;\n" +
            "  }\n" +
            "  float d = b.x > 0.05 ? (q.y - b.x) / sqrt(1.0 + b.y * b.y) : (q.y < 0.0 ? q.y : max(q.y, 0.5) + 40.0);\n" +
            "  if (drop.z > 0.8 && drop.w > 0.8) {\n" +
            "    float rx = drop.z * 0.5; float ry = drop.w * 0.5;\n" +
            "    float qq = length(float2((q.x - drop.x) / rx, (q.y - drop.y) / ry));\n" +
            "    float dd = (qq - 1.0) * min(rx, ry);\n" +
            "    float k = blend;\n" +
            "    float m = max(k - abs(d - dd), 0.0) / k;\n" +
            "    d = min(d, dd) - m * m * k * 0.25;\n" +
            "  }\n" +
            "  return d;\n" +
            "}\n" +
            "half4 main(float2 p) {\n" +
            "  float px = 1.0 / scale;\n" +
            "  float d = sdf(toField(p));\n" +
            "  float a = clamp(0.5 - d / px, 0.0, 1.0);\n" +
            "  float shadow = d > 0.0 ? 0.16 * exp(-d / 3.0) : 0.0;\n" +
            "  float rim = 0.0;\n" +
            "  if (d < 0.5 && d > -6.0) {\n" +
            "    float gx = sdf(toField(p + float2(1.0, 0.0))) - sdf(toField(p - float2(1.0, 0.0)));\n" +
            "    float gy = sdf(toField(p + float2(0.0, 1.0))) - sdf(toField(p - float2(0.0, 1.0)));\n" +
            "    float2 n = float2(gx, gy) / max(1e-6, length(float2(gx, gy)));\n" +
            "    float dt = dot(n, float2(-0.55, -0.83));\n" +
            "    float key = max(0.0, dt); float echo = max(0.0, -dt) * 0.45;\n" +
            "    float t1 = (d + 0.45) / 0.65; float t2 = (d + 2.6) / 2.2;\n" +
            "    float line = exp(-t1 * t1);\n" +
            "    float glow = 0.2 * exp(-t2 * t2);\n" +
            "    rim = min(1.0, (line + glow) * (0.18 + 0.82 * (key + echo)) * 0.95) * a;\n" +
            "  }\n" +
            "  float al = shadow * (1.0 - a);\n" +
            "  float3 col = float3(0.0);\n" +
            "  float body = a * 0.11;\n" +
            "  col = col * (1.0 - body) + float3(body); al = al * (1.0 - body) + body;\n" +
            "  col = col * (1.0 - rim) + float3(rim); al = al * (1.0 - rim) + rim;\n" +
            "  return half4(half3(col), half(al));\n" +
            "}\n";

    private static final class Spring {
        float x, v, target, k, c;
        Spring(float k, float zeta) { tune(k, zeta); }
        void tune(float k, float zeta) { this.k = k; c = 2f * zeta * (float) Math.sqrt(k); }
        void step(float dt) {
            float t = dt;
            while (t > 0f) {
                float h = Math.min(t, 1f / 480f);
                v += (-k * (x - target) - c * v) * h;
                x += v * h;
                t -= h;
            }
        }
        void snap(float value) { x = value; v = 0f; target = value; }
        boolean settled() { return Math.abs(x - target) < 0.02f && Math.abs(v) < 0.05f; }
    }

    private final Object threadLock = new Object();
    private HandlerThread renderThread;
    private Handler animator;
    private volatile boolean closed = false;
    private volatile boolean emerging = false;

    // Render-thread-owned state (never touched on caller threads)
    private Object layer;
    private Surface surface;
    private String edge;
    private int displayWidth, displayHeight, bufferWidth, bufferHeight;
    private volatile float scale = 0f;
    private float targetRefreshHz = 60f;
    private long framePeriodNs = 16_666_667L;
    private long nextFrameNs;
    private long refreshCheckedNs;
    private boolean layerVisible;
    private boolean trustedOverlayApplied;
    private boolean framePending;
    private boolean tryHardwareCanvas = true;
    private boolean dirty;

    private Mode mode = Mode.IDLE;
    private float phaseTime, push;
    private float cursorA, cursorN;           // dp along the edge, dp in from it
    private boolean detached;                 // receive: the bead has pinched off the surface
    private float detachTime;
    private float blend = 18f;                // smooth-union radius; thins the neck when stretched
    private static final float PINCH_DP = 46f;
    private final Spring poolX = new Spring(260f, 0.85f);
    private final Spring poolW = new Spring(300f, 0.7f);
    private final Spring poolH = new Spring(380f, 0.62f);
    private final Spring dropX = new Spring(520f, 0.8f);
    private final Spring dropY = new Spring(520f, 0.72f);
    private final Spring dropW = new Spring(240f, 0.78f);
    private final Spring dropH = new Spring(380f, 0.6f);
    private final Spring rippleOff = new Spring(90f, 1.0f);
    private final Spring rippleS = new Spring(160f, 0.9f);
    private final Spring[] springs = {poolX, poolW, poolH, dropX, dropY, dropW, dropH, rippleOff, rippleS};

    private final Runnable frameTask = this::drawFrame;
    private final Runnable releaseSurface = () -> {
        if (mode == Mode.IDLE) closeSurface();
    };

    // Caller-thread -> render-thread latest cursor handoff (lock-free coalescing)
    private final Object cursorLock = new Object();
    private float latestX = Float.NaN, latestY = Float.NaN;
    private boolean cursorQueued = false;
    private final Runnable consumeCursor = () -> {
        float x, y;
        synchronized (cursorLock) {
            x = latestX; y = latestY;
            cursorQueued = false;
        }
        applyCursor(x, y);
    };
    private String hoverEdge;
    private int hoverW, hoverH;
    private float hoverX = Float.NaN, hoverY = Float.NaN;
    private boolean hoverQueued, hoverShown;
    private final Runnable consumeHover = () -> {
        String e; int w, h; float x, y;
        synchronized (cursorLock) {
            e = hoverEdge; w = hoverW; h = hoverH; x = hoverX; y = hoverY;
            hoverQueued = false;
        }
        applyHover(e, x, y, w, h);
    };

    private final Paint glassPaint = new Paint();
    private final RuntimeShader shader;

    EdgeOverlay() {
        RuntimeShader s = null;
        if (Build.VERSION.SDK_INT >= 33) {
            try { s = new RuntimeShader(SHADER); } catch (Throwable ignored) {}
        }
        shader = s;
        if (shader != null) glassPaint.setShader(shader);
    }

    boolean isEmerging() { return emerging; }

    private Handler ensureAnimator() {
        synchronized (threadLock) {
            if (closed) return null;
            if (animator == null) {
                renderThread = new HandlerThread("mactab-edge-overlay");
                renderThread.setDaemon(true);
                renderThread.start();
                animator = new Handler(renderThread.getLooper());
            }
            return animator;
        }
    }

    private void postRender(Runnable r) {
        Handler h = ensureAnimator();
        if (h != null) h.post(r);
    }

    void prepare(String nextEdge, int width, int height) {
        if (!isValidEdge(nextEdge) || width < 1 || height < 1)
            throw new IllegalArgumentException("invalid overlay dimensions");
        postRender(() -> {
            try { prepareOnRender(nextEdge, width, height); } catch (Exception ignored) {}
        });
    }

    private static boolean isValidEdge(String e) {
        return "left".equals(e) || "right".equals(e) || "top".equals(e) || "bottom".equals(e);
    }

    private boolean vertical() { return "left".equals(edge) || "right".equals(edge); }

    private void prepareOnRender(String nextEdge, int width, int height) throws Exception {
        if (closed) return;
        cancelRelease();
        float previousScale = scale;
        if (layer == null || System.nanoTime() - refreshCheckedNs > 1_000_000_000L) refreshDisplayTiming();
        if (layer == null || scale != previousScale || !nextEdge.equals(edge) || width != displayWidth || height != displayHeight) {
            closeSurface();
            resetScene();
            edge = nextEdge;
            displayWidth = width;
            displayHeight = height;
            boolean vertical = vertical();
            int depthPx = Math.max(1, Math.round(DEPTH_DP * scale));
            bufferWidth = vertical ? Math.min(width, depthPx) : width;
            bufferHeight = vertical ? height : Math.min(height, depthPx);

            Class<?> builderType = Class.forName("android.view.SurfaceControl$Builder");
            Object builder = builderType.getDeclaredConstructor().newInstance();
            BUILDER_SET_NAME.invoke(builder, "MacTab Input Share Edge");
            BUILDER_SET_BUFFER_SIZE.invoke(builder, bufferWidth, bufferHeight);
            BUILDER_SET_FORMAT.invoke(builder, PixelFormat.TRANSLUCENT);
            layer = BUILDER_BUILD.invoke(builder);
            surface = Surface.class.getDeclaredConstructor(CONTROL_CLASS).newInstance(layer);
            trustedOverlayApplied = false;

            Object t = TRANSACTION_CLASS.getDeclaredConstructor().newInstance();
            try {
                TX_SET_LAYER_STACK.invoke(t, layer, 0);
                TX_SET_LAYER.invoke(t, layer, Integer.MAX_VALUE - 10);
                float x = edge.equals("right") ? width - bufferWidth : 0;
                float y = edge.equals("bottom") ? height - bufferHeight : 0;
                TX_SET_POSITION.invoke(t, layer, x, y);
                trustedOverlayApplied = applyTrustedOverlay(t, layer);
                if (TX_SET_FRAME_RATE != null) {
                    try { TX_SET_FRAME_RATE.invoke(t, layer, targetRefreshHz, 0); } catch (Exception ignored) {}
                }
                TX_APPLY.invoke(t);
            } finally { TX_CLOSE.invoke(t); }
        }
    }

    private boolean applyTrustedOverlay(Object t, Object targetLayer) {
        if (TX_SET_TRUSTED_BOOL != null) {
            try { TX_SET_TRUSTED_BOOL.invoke(t, targetLayer, true); return true; } catch (Exception ignored) {}
        }
        if (TX_SET_TRUSTED_INT != null) {
            try { TX_SET_TRUSTED_INT.invoke(t, targetLayer, 1); return true; } catch (Exception ignored) {}
        }
        return false;
    }

    private void refreshDisplayTiming() throws Exception {
        Class<?> globals = Class.forName("android.hardware.display.DisplayManagerGlobal");
        Object manager = globals.getMethod("getInstance").invoke(null);
        Object info = globals.getMethod("getDisplayInfo", int.class).invoke(manager, 0);
        scale = info.getClass().getField("logicalDensityDpi").getInt(info) / 160f;
        float hz = 60f;
        try {
            Display.Mode mode = (Display.Mode) info.getClass().getMethod("getMode").invoke(info);
            if (mode != null && mode.getRefreshRate() > 0f) hz = mode.getRefreshRate();
        } catch (ReflectiveOperationException ignored) {}
        targetRefreshHz = Math.max(60f, Math.min(120f, hz));
        framePeriodNs = Math.round(1_000_000_000.0 / targetRefreshHz);
        refreshCheckedNs = System.nanoTime();
    }

    // MARK: - Scene (render thread)

    private float edgeLengthDp() { return (vertical() ? displayHeight : displayWidth) / scale; }

    private void setCursorPx(float x, float y) {
        switch (edge) {
            case "left": cursorA = y / scale; cursorN = Math.max(0f, x / scale); break;
            case "right": cursorA = y / scale; cursorN = Math.max(0f, (displayWidth - 1 - x) / scale); break;
            case "top": cursorA = x / scale; cursorN = Math.max(0f, y / scale); break;
            default: cursorA = x / scale; cursorN = Math.max(0f, (displayHeight - 1 - y) / scale); break;
        }
    }

    private void resetScene() {
        mode = Mode.IDLE; phaseTime = 0f; push = 0f; hoverShown = false; detached = false; blend = 18f;
        for (Spring s : springs) s.snap(0f);
    }

    private boolean empty() {
        return (poolW.x < 1f || poolH.x < 0.15f) && (dropW.x < 0.8f || dropH.x < 0.8f) && rippleS.x < 0.3f;
    }

    private void approach(float newPush) {
        if (mode == Mode.IDLE || (mode != Mode.APPROACH && empty())) {
            dropX.snap(cursorA); dropY.snap(cursorN); poolX.snap(cursorA);
            dropW.snap(0f); dropH.snap(0f); poolW.snap(0f); poolH.snap(0f); rippleS.snap(0f);
        }
        if (mode != Mode.APPROACH) { mode = Mode.APPROACH; phaseTime = 0f; detached = false; dropY.tune(520f, 0.72f); poolH.tune(380f, 0.62f); restoreDropSize(); }
        blend = 18f;
        push = clamp01(newPush);
        float p = clamp01(1f - cursorN / ZONE_DP);
        float near = p * p * (3f - 2f * p);
        float q = push;
        float total = 0.45f * near + 0.55f * q;
        boolean on = p > 0.001f || q > 0f;
        float d = on ? 15f + 4f * near - 6f * q : 0f;
        dropX.target = cursorA;
        dropW.target = d;
        dropH.target = d * (1f + 0.35f * q);
        dropY.target = cursorN - 0.22f * d - 0.9f * d * q;
        poolX.target = cursorA;
        poolW.target = on ? 150f + 150f * total : 0f;
        poolH.target = on ? 6f + 5f * total : 0f;
        rippleS.target = 0f;
    }

    private void absorbScene() {
        if (dropW.x < 4f || dropH.x < 4f) {
            dropX.snap(cursorA); dropY.snap(cursorN - 3f); dropW.snap(14f); dropH.snap(14f);
            if (poolW.x < 40f) { poolX.snap(cursorA); poolW.snap(150f); poolH.snap(7f); }
        }
        mode = Mode.ABSORB; phaseTime = 0f; push = 0f; detached = false; blend = 18f;
        dropY.tune(900f, 0.9f); poolH.tune(380f, 0.62f); restoreDropSize();
        dropY.target = -40f; dropW.target = 6f; dropH.target = 30f;
        poolW.target = 320f; poolH.target = 12f;
        rippleOff.snap(10f); rippleOff.target = 170f;
        rippleS.snap(14f); rippleS.target = 0f;
    }

    private void cancelScene() {
        if (mode == Mode.IDLE) return;
        mode = Mode.CANCEL; phaseTime = 0f; push = 0f;
        dropW.target = 0f; dropH.target = 0f; poolW.target = 0f; poolH.target = 0f; rippleS.target = 0f;
        dropY.target = cursorN;
    }

    private void peekScene(float progress) {
        if (mode == Mode.IDLE || (mode != Mode.PEEK && empty())) {
            poolX.snap(cursorA); poolW.snap(0f); poolH.snap(0f);
            dropW.snap(0f); dropH.snap(0f); rippleS.snap(0f);
        }
        if (mode != Mode.PEEK) { mode = Mode.PEEK; phaseTime = 0f; detached = false; poolH.tune(380f, 0.62f); }
        blend = 18f;
        float e = easeOutCubic(clamp01(progress));
        poolX.target = cursorA;
        poolW.target = 120f + 120f * e;
        poolH.target = 4f + 10f * e;
        dropW.target = 0f; dropH.target = 0f; rippleS.target = 0f;
    }

    private void emergeScene() {
        boolean carry = (mode == Mode.PEEK || mode == Mode.APPROACH) && poolW.x > 40f;
        mode = Mode.EMERGE; phaseTime = 0f; push = 0f; detached = false;
        dropY.tune(520f, 0.72f); poolH.tune(380f, 0.62f); restoreDropSize();
        if (!carry) { poolX.snap(cursorA); poolW.snap(40f); poolH.snap(2f); }
        dropX.snap(cursorA); dropY.snap(-14f); dropW.snap(20f); dropH.snap(20f);
        rippleS.snap(0f);
        followCursor();
    }

    private void restoreDropSize() { dropW.tune(240f, 0.78f); dropH.tune(380f, 0.6f); }

    /**
     * Receive shape as a function of the cursor alone, never of elapsed time: while the cursor stays
     * near the surface the liquid holds; pulling it away stretches the swell (fast at first, then
     * stiffening), thins the neck and elongates the bead, until it pinches off.
     */
    private void followCursor() {
        float e = Math.max(0f, cursorN);
        if (!detached && e > PINCH_DP) {
            detached = true; detachTime = phaseTime;
            poolH.tune(420f, 0.38f);                  // the surface snaps back and wobbles
            dropW.tune(900f, 0.9f); dropH.tune(900f, 0.9f);
            rippleOff.snap(8f); rippleOff.target = 90f;
            rippleS.snap(7f); rippleS.target = 0f;
        }
        dropX.target = cursorA;
        poolX.target = cursorA;
        if (!detached) {
            float s = Math.min(1f, e / PINCH_DP);
            float rise = 1f - (1f - s) * (1f - s);
            poolW.target = 250f - 90f * s * s;
            poolH.target = 6f + 16f * rise;
            float r = 15f + 3f * (1f - s);
            dropW.target = 2f * r * (1f - 0.18f * s);
            dropH.target = 2f * r * (1f + 0.45f * s);
            dropY.target = e - 6f - 4f * s;
            blend = 18f - 8f * s;
        } else {
            // Beyond the surface: the bead rides the cursor and dissolves as it travels on.
            float far = clamp01((e - PINCH_DP) / 30f);
            float fade = Math.max(far, Math.min(1f, (phaseTime - detachTime) / 0.18f));
            float d = 30f * (1f - fade);
            dropW.target = d; dropH.target = d * 1.1f;
            dropY.target = e - 6f;
            poolW.target = 0f; poolH.target = 0f;
            blend = 10f;
        }
    }

    /** Advances the motion; returns false once nothing is left to draw. */
    private boolean stepScene(float dt) {
        phaseTime += dt;
        if (mode == Mode.ABSORB) {
            if (phaseTime > 0.16f) { poolW.target = 0f; poolH.target = 0f; dropW.target = 0f; dropH.target = 0f; }
        } else if (mode == Mode.EMERGE) {
            followCursor();
        }
        for (Spring s : springs) s.step(dt);
        if (mode != Mode.APPROACH && mode != Mode.PEEK && mode != Mode.IDLE && phaseTime > 0.2f && empty()) {
            mode = Mode.IDLE;
        }
        if (mode != Mode.EMERGE) emerging = false;
        return mode != Mode.IDLE;
    }

    private boolean settled() {
        for (Spring s : springs) if (!s.settled()) return false;
        return true;
    }

    // MARK: - Public API (any thread)

    /** Static single-frame render helper (used by --probe-overlay self-check). */
    void show(String nextEdge, float position, float progress, int width, int height) {
        show(nextEdge, position, progress, width, height, 0f, false);
    }

    void show(String nextEdge, float position, float progress, int width, int height, float tilt, boolean outward) {
        validate(position, progress, tilt);
        if (!isValidEdge(nextEdge) || width < 1 || height < 1)
            throw new IllegalArgumentException("invalid overlay dimensions");
        postRender(() -> {
            try {
                cancelTicker();
                prepareOnRender(nextEdge, width, height);
                cursorA = clamp01(position) * edgeLengthDp();
                cursorN = 0f;
                if (outward) approach(clamp01(progress)); else peekScene(progress);
                for (Spring s : springs) s.snap(s.target);
                emerging = false;
                render();
            } catch (Exception ignored) {}
        });
    }

    /** Tablet cursor position while it owns input; shows the approach bead inside the zone. */
    void hover(String nextEdge, float x, float y, int width, int height) {
        if (emerging || !isValidEdge(nextEdge) || width < 1 || height < 1 || !Float.isFinite(x) || !Float.isFinite(y)) return;
        float dp = scale > 0f ? scale : 1f;
        float inward;
        switch (nextEdge) {
            case "left": inward = x / dp; break;
            case "right": inward = (width - 1 - x) / dp; break;
            case "top": inward = y / dp; break;
            default: inward = (height - 1 - y) / dp; break;
        }
        boolean inZone = inward <= ZONE_DP;
        Handler h = ensureAnimator();
        if (h == null) return;
        synchronized (cursorLock) {
            if (!inZone && !hoverShown) return;
            if (x == hoverX && y == hoverY && nextEdge.equals(hoverEdge)) return;
            hoverEdge = nextEdge; hoverW = width; hoverH = height; hoverX = x; hoverY = y;
            if (!hoverQueued) hoverQueued = h.post(consumeHover);
        }
    }

    private void applyHover(String e, float x, float y, int w, int h) {
        if (e == null || !Float.isFinite(x) || !Float.isFinite(y)) return;
        if (mode == Mode.EMERGE || mode == Mode.ABSORB || mode == Mode.PEEK) return;
        if (mode == Mode.APPROACH && push > 0f) return;
        try {
            boolean sameEdge = e.equals(edge) && layer != null;
            if (!sameEdge && mode != Mode.IDLE) return;
            float dp = scale > 0f ? scale : 1f;
            float inward;
            switch (e) {
                case "left": inward = x / dp; break;
                case "right": inward = (w - 1 - x) / dp; break;
                case "top": inward = y / dp; break;
                default: inward = (h - 1 - y) / dp; break;
            }
            if (inward > ZONE_DP) {
                synchronized (cursorLock) { hoverShown = false; }
                if (mode == Mode.APPROACH) { cancelScene(); startTicker(); }
                return;
            }
            prepareOnRender(e, w, h);
            setCursorPx(x, y);
            synchronized (cursorLock) { hoverShown = true; }
            approach(0f);
            startTicker();
        } catch (Exception ignored) {}
    }

    void peek(String nextEdge, float position, float progress, int width, int height, float tilt) {
        validate(position, progress, tilt);
        if (!isValidEdge(nextEdge) || width < 1 || height < 1) return;
        postRender(() -> {
            try {
                prepareOnRender(nextEdge, width, height);
                cursorA = clamp01(position) * edgeLengthDp();
                cursorN = 0f;
                emerging = false;
                peekScene(progress);
                startTicker();
            } catch (Exception ignored) {}
        });
    }

    void emerge(String nextEdge, float position, int width, int height, float tilt) {
        validate(position, 1f, tilt);
        if (!isValidEdge(nextEdge) || width < 1 || height < 1) return;
        emerging = true;
        synchronized (cursorLock) {
            latestX = Float.NaN;
            latestY = Float.NaN;
            cursorQueued = false;
            hoverShown = false;
        }
        postRender(() -> {
            try {
                prepareOnRender(nextEdge, width, height);
                cursorA = clamp01(position) * edgeLengthDp();
                cursorN = 0f;
                emergeScene();
                emerging = true;
                startTicker();
            } catch (Exception ignored) { emerging = false; }
        });
    }

    void updateCursor(float x, float y) {
        if (!emerging) return;
        Handler h = ensureAnimator();
        if (h == null) return;
        synchronized (cursorLock) {
            if (x == latestX && y == latestY) return;
            latestX = x; latestY = y;
            if (!cursorQueued) cursorQueued = h.post(consumeCursor);
        }
    }

    private void applyCursor(float x, float y) {
        if (mode != Mode.EMERGE || surface == null || displayWidth < 1 || displayHeight < 1) return;
        if (!Float.isFinite(x) || !Float.isFinite(y)) return;
        setCursorPx(x, y);
        startTicker();
    }

    void absorb(String nextEdge, float position, int width, int height, float tilt) {
        validate(position, 1f, tilt);
        if (!isValidEdge(nextEdge) || width < 1 || height < 1) return;
        emerging = false;
        postRender(() -> {
            try {
                boolean keep = nextEdge.equals(edge) && layer != null && mode == Mode.APPROACH;
                prepareOnRender(nextEdge, width, height);
                if (!keep) { cursorA = clamp01(position) * edgeLengthDp(); cursorN = 0f; }
                synchronized (cursorLock) { hoverShown = false; }
                absorbScene();
                startTicker();
            } catch (Exception ignored) {}
        });
    }

    void cancelPeek() {
        postRender(() -> {
            if (mode == Mode.PEEK || mode == Mode.APPROACH) {
                synchronized (cursorLock) { hoverShown = false; }
                cancelScene();
                startTicker();
            }
        });
    }

    // MARK: - Frames (render thread)

    private void step() {
        if (closed || surface == null || layer == null) {
            cancelTicker();
            return;
        }
        long now = System.nanoTime();
        float dt = Math.min(0.05f, Math.max(0.001f, (now - lastTickNs) / 1_000_000_000f));
        lastTickNs = now;
        if (!stepScene(dt)) { finishAnimation(); return; }
        boolean resting = (mode == Mode.APPROACH || mode == Mode.PEEK || (mode == Mode.EMERGE && !detached)) && settled();
        if (resting && !dirty) return;          // nothing moves until the next hover/peek wakes us
        dirty = false;
        render();
        scheduleFrame(false);
    }

    private long lastTickNs;

    private void render() {
        if (surface == null || shader == null) return;
        Canvas c = lockCanvasSmart();
        if (c == null) return;
        try {
            c.drawColor(Color.TRANSPARENT, PorterDuff.Mode.CLEAR);
            float[] box = bounds();
            if (box != null) {
                shader.setFloatUniform("res", bufferWidth, bufferHeight);
                shader.setFloatUniform("scale", scale);
                float kind = "top".equals(edge) ? 0f : "bottom".equals(edge) ? 1f : "left".equals(edge) ? 2f : 3f;
                shader.setFloatUniform("edgeKind", kind);
                shader.setFloatUniform("pool", poolX.x, Math.max(0f, poolW.x), Math.max(0f, poolH.x));
                shader.setFloatUniform("ripple", rippleOff.x, Math.max(0f, rippleS.x));
                // Moving along the edge smears the bead in the direction of travel (volume-preserving).
                float smear = Math.min(0.35f, Math.abs(dropX.v) / 900f);
                shader.setFloatUniform("drop", dropX.x, dropY.x, Math.max(0f, dropW.x) * (1f + smear), Math.max(0f, dropH.x) * (1f - 0.4f * smear));
                shader.setFloatUniform("blend", blend);
                glassPaint.setShader(shader);
                c.drawRect(box[0], box[1], box[2], box[3], glassPaint);
            }
        } finally { surface.unlockCanvasAndPost(c); }
        setLayerVisible(1f);
    }

    /** Buffer-pixel rectangle worth shading (left, top, right, bottom), or null when empty. */
    private float[] bounds() {
        float a0 = Float.POSITIVE_INFINITY, a1 = Float.NEGATIVE_INFINITY, depth = 0f;
        float pw = Math.max(0f, poolW.x), ph = Math.max(0f, poolH.x), rs = Math.max(0f, rippleS.x);
        if (pw > 1f && ph > 0.1f) {
            float half = Math.max(pw / 2f, rs > 0.3f ? rippleOff.x + rs * 1.6f : 0f);
            a0 = poolX.x - half; a1 = poolX.x + half; depth = Math.max(ph, rs);
        } else if (rs > 0.3f) {
            float half = rippleOff.x + rs * 1.6f;
            a0 = poolX.x - half; a1 = poolX.x + half; depth = rs;
        }
        float dw = Math.max(0f, dropW.x), dh = Math.max(0f, dropH.x);
        if (dw > 0.8f && dh > 0.8f) {
            a0 = Math.min(a0, dropX.x - dw / 2f); a1 = Math.max(a1, dropX.x + dw / 2f);
            depth = Math.max(depth, dropY.x + dh / 2f);
        }
        if (!(a1 > a0) || depth <= 0f) return null;
        float pad = 10f;   // room for the contact shadow
        a0 = (a0 - pad) * scale; a1 = (a1 + pad) * scale;
        depth = Math.min(DEPTH_DP, depth + pad) * scale;
        switch (edge) {
            case "top": return new float[]{a0, 0f, a1, depth};
            case "bottom": return new float[]{a0, bufferHeight - depth, a1, bufferHeight};
            case "left": return new float[]{0f, a0, depth, a1};
            default: return new float[]{bufferWidth - depth, a0, bufferWidth, a1};
        }
    }

    private void startTicker() {
        Handler h = animator;
        if (h == null || closed) return;
        dirty = true;
        if (!framePending) {
            lastTickNs = System.nanoTime();
            nextFrameNs = lastTickNs;
            scheduleFrame(true);
        }
    }

    private void scheduleFrame(boolean immediate) {
        Handler h = animator;
        if (h == null || closed || framePending) return;
        framePending = true;
        if (immediate) {
            nextFrameNs = System.nanoTime() + framePeriodNs;
            h.post(frameTask);
            return;
        }
        long now = System.nanoTime();
        if (nextFrameNs < now) nextFrameNs += ((now - nextFrameNs) / framePeriodNs + 1) * framePeriodNs;
        long delayMs = Math.max(1L, Math.round((nextFrameNs - now) / 1_000_000.0));
        h.postAtTime(frameTask, SystemClock.uptimeMillis() + delayMs);
        nextFrameNs += framePeriodNs;
    }

    private void drawFrame() {
        framePending = false;
        step();
    }

    private void cancelTicker() {
        if (animator == null) return;
        animator.removeCallbacks(frameTask);
        framePending = false;
    }

    private void finishAnimation() {
        cancelTicker();
        resetScene();
        emerging = false;
        hideOnRender();
    }

    private Canvas lockCanvasSmart() {
        if (tryHardwareCanvas) {
            // A failure only downgrades this Surface; closeSurface() re-enables hardware rendering so a
            // transient error never leaves software drawing in place for good.
            try { return surface.lockHardwareCanvas(); }
            catch (Throwable ignored) { tryHardwareCanvas = false; }
        }
        try { return surface.lockCanvas(null); } catch (Throwable ignored) { return null; }
    }

    private static void validate(float position, float progress, float tilt) {
        if (!Float.isFinite(position) || !Float.isFinite(progress) || !Float.isFinite(tilt))
            throw new IllegalArgumentException("non-finite overlay value");
    }
    private static float clamp01(float v) { return Math.max(0f, Math.min(1f, v)); }
    private static float easeOutCubic(float t) { return 1f - (float) Math.pow(1f - t, 3); }

    private void setLayerVisible(float alpha) {
        if (layer == null || layerVisible) return;
        float appliedAlpha = trustedOverlayApplied ? alpha : Math.min(alpha, MAX_UNTRUSTED_ALPHA);
        try {
            Object t = TRANSACTION_CLASS.getDeclaredConstructor().newInstance();
            try {
                TX_SET_ALPHA.invoke(t, layer, appliedAlpha);
                TX_SHOW.invoke(t, layer);
                TX_APPLY.invoke(t);
                layerVisible = true;
            } finally { TX_CLOSE.invoke(t); }
        } catch (Exception ignored) {}
    }

    void alpha(float alpha) {
        postRender(() -> {
            layerVisible = false;
            if (layer == null) return;
            float appliedAlpha = trustedOverlayApplied ? alpha : Math.min(alpha, MAX_UNTRUSTED_ALPHA);
            try {
                Object t = TRANSACTION_CLASS.getDeclaredConstructor().newInstance();
                try { TX_SET_ALPHA.invoke(t, layer, appliedAlpha); TX_APPLY.invoke(t); }
                finally { TX_CLOSE.invoke(t); }
            } catch (Exception ignored) {}
        });
    }

    void hide() {
        emerging = false;
        postRender(this::hideOnRender);
    }

    private void hideOnRender() {
        layerVisible = false;
        cancelTicker();
        resetScene();
        emerging = false;
        if (layer == null) return;
        try {
            Object t = TRANSACTION_CLASS.getDeclaredConstructor().newInstance();
            try { TX_HIDE.invoke(t, layer); TX_APPLY.invoke(t); }
            finally { TX_CLOSE.invoke(t); }
        } catch (Exception ignored) {}
        scheduleSurfaceRelease();
    }

    private void cancelRelease() {
        if (animator != null) animator.removeCallbacks(releaseSurface);
    }

    private void scheduleSurfaceRelease() {
        cancelRelease();
        if (layer != null && animator != null) animator.postDelayed(releaseSurface, 3000);
    }

    private void closeSurface() {
        layerVisible = false;
        trustedOverlayApplied = false;
        tryHardwareCanvas = true;
        if (surface != null) { surface.release(); surface = null; }
        if (layer != null) {
            try { CONTROL_RELEASE.invoke(layer); } catch (Exception ignored) {}
            layer = null;
        }
    }

    @Override public void close() {
        closed = true;
        emerging = false;
        HandlerThread rt;
        Handler h;
        synchronized (threadLock) {
            h = animator;
            rt = renderThread;
            animator = null;
            renderThread = null;
        }
        if (h != null) {
            h.removeCallbacksAndMessages(null);
            h.post(() -> {
                closeSurface();
                if (rt != null) rt.quitSafely();
            });
        }
    }
}
