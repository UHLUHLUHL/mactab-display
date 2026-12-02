package com.androidmac.client.inputshare;

import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.LinearGradient;
import android.graphics.Matrix;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.PixelFormat;
import android.graphics.PorterDuff;
import android.graphics.Shader;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.SystemClock;
import android.view.Display;
import android.view.Surface;
import java.lang.reflect.Method;

/**
 * Smooth 120Hz SurfaceFlinger edge feedback executed exclusively on a dedicated render thread
 * with a fixed full-edge buffer (zero SurfaceControl reposition/desync jitter):
 * - Peek (sender pushing on Mac): luminous portal seam preview matching Mac's aperture.
 * - Receiver (cursor entering tablet): wide soft luminous wave arch + inward double-chevron.
 * - Sender (cursor leaving tablet): luminous portal aperture + outward double-chevron + zip-close.
 */
final class EdgeOverlay implements AutoCloseable {
    private enum Mode { IDLE, PEEK, CANCEL, EMERGE, ABSORB }

    private static final float EMERGE_SPAN_DP = 128f;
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
    private float scale = 0f;
    private float targetRefreshHz = 60f;
    private long framePeriodNs = 16_666_667L;
    private long nextFrameNs;
    private long refreshCheckedNs;
    private boolean layerVisible;
    private boolean trustedOverlayApplied;
    private boolean framePending;
    private boolean tryHardwareCanvas = true;

    private Mode mode = Mode.IDLE;
    private long modeStartNs, lastTickNs, lastMotionNs;
    private float currentBulge = 0f, startBulge = 0f;
    private float currentHalfSpan = 0f, startHalfSpan = 0f;
    private float targetPos = 0.5f, currentPos = 0.5f;
    private float targetTilt = 0f, currentTilt = 0f;
    private float peekTargetBulge = 0f, peekTargetHalfSpan = 34f, peekTargetAlpha = 0f, currentAlpha = 0f;
    private float currentSkew = 0f;
    private float targetE = 0f, visualE = 0f;
    private boolean detached = false;
    private boolean settledIdle = false;
    private float lastCursorX = -1f, lastCursorY = -1f;

    // Portal Aperture sender state
    private float slitStartHalfSpan = 34f, slitCrestHalfSpan = 78f;
    private float slitStartDepth = 6f;
    private float slitStartCoreAlpha = 0.65f, slitStartRimAlpha = 0.72f;
    private float slitStartSkew = 0f;
    private float slitTailStartBulge = 0f, slitTailStartAlpha = 0f, slitTailElapsed = 0f;
    private float slitElapsed = 0f;

    private final Runnable frameTask = this::drawFrame;
    private final Runnable wakeFrame = () -> {
        if (!closed && mode != Mode.IDLE) scheduleFrame(false);
    };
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

    private final Paint shadowStrokePaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint waveGlowPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint rimPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint chevronShadowPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint chevronPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint slitGlowPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Path sharedPath = new Path();
    private final Path sharedRimPath = new Path();
    private final Matrix shaderScale = new Matrix();

    // Luminous ice-white -> soft glass-blue wave gradient (matches Mac EdgeTransition.swift)
    private static final float[] WAVE_STOPS = new float[]{0f, 0.32f, 0.74f, 1f};
    private final LinearGradient waveGradient = new LinearGradient(0, 0, 1, 0,
            new int[]{0xf2ffffff, 0xb8d6edff, 0x2e8fd1ff, 0x0073c2ff}, WAVE_STOPS, Shader.TileMode.CLAMP);

    // Crisp luminous portal aperture gradient for sender/peek
    private static final float[] SLIT_STOPS = new float[]{0f, 0.42f, 1f};
    private final LinearGradient slitGradient = new LinearGradient(0, 0, 1, 0,
            new int[]{0xfaffffff, 0xc7cceeff, 0x0070c7ff}, SLIT_STOPS, Shader.TileMode.CLAMP);

    EdgeOverlay() {
        shadowStrokePaint.setStyle(Paint.Style.STROKE);
        shadowStrokePaint.setStrokeWidth(3.4f);
        rimPaint.setStyle(Paint.Style.STROKE);
        chevronShadowPaint.setStyle(Paint.Style.STROKE);
        chevronShadowPaint.setStrokeWidth(4.0f);
        chevronShadowPaint.setStrokeCap(Paint.Cap.ROUND);
        chevronShadowPaint.setStrokeJoin(Paint.Join.ROUND);
        chevronPaint.setStyle(Paint.Style.STROKE);
        chevronPaint.setStrokeWidth(2.0f);
        chevronPaint.setStrokeCap(Paint.Cap.ROUND);
        chevronPaint.setStrokeJoin(Paint.Join.ROUND);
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

    private void prepareOnRender(String nextEdge, int width, int height) throws Exception {
        if (closed) return;
        cancelRelease();
        float previousScale = scale;
        if (layer == null || System.nanoTime() - refreshCheckedNs > 1_000_000_000L) refreshDisplayTiming();
        if (layer == null || scale != previousScale || !nextEdge.equals(edge) || width != displayWidth || height != displayHeight) {
            closeSurface();
            edge = nextEdge;
            displayWidth = width;
            displayHeight = height;
            boolean vertical = edge.equals("left") || edge.equals("right");
            // Fixed full-edge buffer: never repositions the SurfaceControl while animating,
            // eliminating async SurfaceControl.setPosition vs Canvas buffer desync jumps completely.
            int depthPx = Math.max(1, Math.round(64 * scale));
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
                mode = Mode.IDLE;
                emerging = false;
                prepareOnRender(nextEdge, width, height);
                float p = clamp01(progress);
                float clampedTilt = clampTilt(tilt);
                if (outward) {
                    drawPortalAperture(clamp01(position), 0f, 34f + 44f * p, 6f + 9f * p,
                            clampedTilt * 9f, 0.55f + 0.37f * p, 0.62f + 0.33f * p,
                            22f - 9f * p, 0.85f * p, clampedTilt, 0f, 0f);
                } else {
                    float bulge = 30f * p;
                    float chevInward = 5f + bulge * 0.56f;
                    float chevAlpha = clamp01((bulge - 7f) / 14f);
                    drawLuminousWave(clamp01(position), 104f, bulge, clampedTilt * 10f, clampedTilt, 1f, chevInward, chevAlpha);
                }
            } catch (Exception ignored) {}
        });
    }

    void peek(String nextEdge, float position, float progress, int width, int height, float tilt) {
        validate(position, progress, tilt);
        if (!isValidEdge(nextEdge) || width < 1 || height < 1) return;
        postRender(() -> {
            try {
                prepareOnRender(nextEdge, width, height);
                float p = clamp01(progress);
                float eased = easeOutCubic(p);
                float nextPos = clamp01(position);
                float nextTilt = clampTilt(tilt);
                if (mode != Mode.PEEK) {
                    currentPos = nextPos;
                    currentTilt = nextTilt;
                    if (mode == Mode.IDLE) {
                        currentBulge = 0f;
                        currentHalfSpan = 34f;
                        currentAlpha = 0f;
                    }
                    mode = Mode.PEEK;
                    emerging = false;
                    modeStartNs = System.nanoTime();
                }
                targetPos = nextPos;
                targetTilt = targetTilt * 0.60f + nextTilt * 0.40f;
                peekTargetBulge = 4f + 10f * eased;
                peekTargetHalfSpan = 34f + 40f * eased;
                peekTargetAlpha = 0.48f + 0.44f * eased;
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
        }
        postRender(() -> {
            try {
                boolean sameEdge = nextEdge.equals(edge) && layer != null;
                boolean carryFromWave = sameEdge && (mode == Mode.PEEK || mode == Mode.ABSORB) && currentBulge > 1f;
                prepareOnRender(nextEdge, width, height);
                currentPos = clamp01(position);
                targetPos = currentPos;
                currentTilt = clampTilt(tilt);
                targetTilt = currentTilt;
                if (carryFromWave) {
                    float u = 1f - (float) Math.pow(Math.max(0f, 1f - Math.min(0.85f, currentBulge / 30f)), 0.25);
                    visualE = Math.min(0.20f, 0.34f * u);
                    targetE = Math.max(0.08f, visualE + 0.04f);
                } else {
                    visualE = 0f;
                    targetE = 0.08f;
                }
                detached = false;
                settledIdle = false;
                lastCursorX = -1f;
                lastCursorY = -1f;
                mode = Mode.EMERGE;
                emerging = true;
                modeStartNs = System.nanoTime();
                lastMotionNs = modeStartNs;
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
        float prevPos = targetPos, prevTilt = targetTilt, prevE = targetE;
        long prevMotion = lastMotionNs;
        boolean vertical = edge.equals("left") || edge.equals("right");
        float emergedDp;
        switch (edge) {
            case "left": emergedDp = Math.max(0f, (x - 3f) / scale); break;
            case "right": emergedDp = Math.max(0f, (displayWidth - x - 3f) / scale); break;
            case "top": emergedDp = Math.max(0f, (y - 3f) / scale); break;
            default: emergedDp = Math.max(0f, (displayHeight - y - 3f) / scale); break;
        }
        if (visualE < 0.55f) {
            targetPos = clamp01(vertical ? (y / displayHeight) : (x / displayWidth));
            if (lastCursorX >= 0f) {
                float dx = x - lastCursorX, dy = y - lastCursorY;
                if (Math.hypot(dx, dy) > 0.8f) {
                    float tangent = vertical ? dy : dx;
                    float normal = Math.abs(vertical ? dx : dy);
                    float denom = (float) Math.hypot(tangent, Math.max(18f * scale, normal + 18f * scale));
                    float rawTilt = denom > 0.001f ? tangent / denom : 0f;
                    targetTilt = targetTilt * 0.65f + clampTilt(rawTilt) * 0.35f;
                    lastMotionNs = System.nanoTime();
                }
            }
        } else if (lastCursorX >= 0f && Math.hypot(x - lastCursorX, y - lastCursorY) > 0.8f) {
            lastMotionNs = System.nanoTime();
        }
        lastCursorX = x;
        lastCursorY = y;

        float nextE = clamp01(emergedDp / EMERGE_SPAN_DP);
        if (detached) {
            targetE = 1f;
        } else {
            targetE = Math.max(0.05f, nextE);
            if (nextE >= 0.86f) { detached = true; targetE = 1f; }
        }
        if (settledIdle && (lastMotionNs != prevMotion || Math.abs(targetE - prevE) > 0.001f || Math.abs(targetPos - prevPos) > 0.0005f || Math.abs(targetTilt - prevTilt) > 0.002f)) {
            settledIdle = false;
            startTicker();
        }
    }

    void absorb(String nextEdge, float position, int width, int height, float tilt) {
        validate(position, 1f, tilt);
        if (!isValidEdge(nextEdge) || width < 1 || height < 1) return;
        emerging = false;
        postRender(() -> {
            try {
                boolean sameEdge = nextEdge.equals(edge) && layer != null;
                boolean fromEmerge = sameEdge && mode == Mode.EMERGE && currentBulge > 0.4f && currentAlpha > 0.02f;
                float clampedPos = clamp01(position);
                float clampedTilt = clampTilt(tilt);
                prepareOnRender(nextEdge, width, height);
                if (fromEmerge) {
                    slitTailStartBulge = currentBulge;
                    slitTailStartAlpha = currentAlpha;
                    slitTailElapsed = 0f;
                    slitStartHalfSpan = 42f;
                    slitStartDepth = 8f;
                    slitStartCoreAlpha = 0.72f;
                    slitStartRimAlpha = 0.78f;
                    slitStartSkew = clampedTilt * 9f * (8f / 15f);
                } else {
                    slitTailStartBulge = 0f;
                    slitTailStartAlpha = 0f;
                    slitTailElapsed = 0f;
                    slitStartHalfSpan = 40f;
                    slitStartDepth = 7.5f;
                    slitStartCoreAlpha = 0.70f;
                    slitStartRimAlpha = 0.76f;
                    slitStartSkew = clampedTilt * 9f * (7.5f / 15f);
                }
                currentPos = clampedPos;
                targetPos = clampedPos;
                currentTilt = clampedTilt;
                targetTilt = clampedTilt;
                slitCrestHalfSpan = 78f;
                slitElapsed = 0f;
                mode = Mode.ABSORB;
                emerging = false;
                modeStartNs = System.nanoTime();
                startTicker();
            } catch (Exception ignored) {}
        });
    }

    void cancelPeek() {
        postRender(() -> {
            if (mode == Mode.PEEK) {
                startBulge = currentBulge;
                startHalfSpan = Math.max(24f, currentHalfSpan);
                mode = Mode.CANCEL;
                modeStartNs = System.nanoTime();
                startTicker();
            }
        });
    }

    private void step() {
        if (closed || surface == null || layer == null || mode == Mode.IDLE) {
            cancelTicker();
            return;
        }
        long now = System.nanoTime();
        float dt = Math.min(0.05f, Math.max(0.001f, (now - lastTickNs) / 1_000_000_000f));
        lastTickNs = now;
        float elapsed = (now - modeStartNs) / 1_000_000_000f;

        try {
            switch (mode) {
                case PEEK: {
                    float k = 1f - (float) Math.exp(-24.0 * dt);
                    float kt = 1f - (float) Math.exp(-12.0 * dt);
                    currentPos += (targetPos - currentPos) * k;
                    currentTilt += (targetTilt - currentTilt) * kt;
                    currentBulge += (peekTargetBulge - currentBulge) * k;
                    currentHalfSpan += (peekTargetHalfSpan - currentHalfSpan) * k;
                    currentAlpha += (peekTargetAlpha - currentAlpha) * k;
                    boolean settled = Math.abs(targetPos - currentPos) < 0.0004f
                            && Math.abs(targetTilt - currentTilt) < 0.002f
                            && Math.abs(peekTargetBulge - currentBulge) < 0.05f
                            && Math.abs(peekTargetHalfSpan - currentHalfSpan) < 0.1f
                            && Math.abs(peekTargetAlpha - currentAlpha) < 0.005f;
                    if (settled) {
                        currentPos = targetPos; currentTilt = targetTilt;
                        currentBulge = peekTargetBulge; currentHalfSpan = peekTargetHalfSpan;
                        currentAlpha = peekTargetAlpha;
                    }
                    float skew = currentTilt * 8f * (currentBulge / 14f);
                    currentSkew = skew;
                    drawPortalAperture(currentPos, 0f, currentHalfSpan, currentBulge, skew,
                            currentAlpha, Math.min(1f, currentAlpha * 1.05f),
                            0f, 0f, currentTilt, 0f, 0f);
                    if (!settled) scheduleFrame(false);
                    break;
                }
                case CANCEL: {
                    float duration = 0.12f;
                    float t = Math.min(1f, elapsed / duration);
                    float ease = 1f - smoothstep(t);
                    currentBulge = startBulge * ease;
                    currentHalfSpan = lerp(10f, startHalfSpan, ease);
                    float skew = currentTilt * 8f * ease;
                    currentSkew = skew;
                    drawPortalAperture(currentPos, 0f, currentHalfSpan, currentBulge, skew,
                            currentAlpha * ease, currentAlpha * ease,
                            0f, 0f, currentTilt, 0f, 0f);
                    if (t >= 1f) finishAnimation();
                    else scheduleFrame(false);
                    break;
                }
                case EMERGE: {
                    float follow = 1f - (float) Math.exp(-24.0 * dt);
                    float tiltFollow = 1f - (float) Math.exp(-12.0 * dt);
                    currentPos += (targetPos - currentPos) * follow;
                    currentTilt += (targetTilt - currentTilt) * tiltFollow;

                    float desiredE = detached ? 1f : targetE;
                    if (desiredE >= visualE) {
                        float maxAdvance = dt / 0.20f;
                        visualE += Math.min(maxAdvance, (desiredE - visualE) * follow);
                    } else if (visualE < 0.65f) {
                        visualE += (desiredE - visualE) * (1f - (float) Math.exp(-18.0 * dt));
                    }

                    float idleAge = (now - lastMotionNs) / 1_000_000_000f;
                    float idleFade = idleAge > 0.55f ? Math.max(0f, 1f - (idleAge - 0.55f) / 0.25f) : 1f;
                    boolean settled = Math.abs(targetPos - currentPos) < 0.0004f
                            && Math.abs(targetTilt - currentTilt) < 0.002f
                            && Math.abs(desiredE - visualE) < 0.001f;
                    if (settled) {
                        currentPos = targetPos; currentTilt = targetTilt; visualE = desiredE;
                    }

                    float peakPos = 0.34f;
                    float peakBulge = 30f;
                    float bodyAlpha, chevInward, chevAlpha;
                    if (visualE <= peakPos) {
                        float u = visualE / peakPos;
                        currentBulge = peakBulge * easeOutQuart(u);
                        bodyAlpha = (0.35f + 0.65f * easeOutCubic(Math.min(1f, u / 0.28f))) * idleFade;
                        chevAlpha = clamp01((currentBulge - 7f) / 14f) * idleFade;
                        chevInward = 5f + currentBulge * (0.42f + 0.14f * easeOutCubic(u));
                    } else {
                        float u = (visualE - peakPos) / (1f - peakPos);
                        currentBulge = peakBulge * (1f - easeInOutCubic(u));
                        bodyAlpha = (1f - smoothstep(clamp01((u - 0.12f) / 0.88f))) * idleFade;
                        float chevFade = clamp01(u / 0.58f);
                        chevAlpha = (1f - smoothstep(chevFade)) * idleFade;
                        chevInward = Math.max(5f, 5f + currentBulge * 0.56f + 15f * easeOutCubic(chevFade));
                    }
                    float skew = currentTilt * 10f * (currentBulge / peakBulge);
                    currentSkew = skew;
                    currentAlpha = bodyAlpha;
                    drawLuminousWave(currentPos, 104f, currentBulge, skew, currentTilt, bodyAlpha, chevInward, chevAlpha);
                    if (visualE >= 0.992f || idleFade <= 0.01f) {
                        finishAnimation();
                    } else if (settled && idleAge < 0.55f) {
                        settledIdle = true;
                        long sleepMs = Math.max(10L, (long) ((0.555f - idleAge) * 1000f));
                        Handler h = animator;
                        if (h != null) h.postDelayed(wakeFrame, sleepMs);
                    } else {
                        settledIdle = false;
                        scheduleFrame(false);
                    }
                    break;
                }
                case ABSORB: {
                    float stepDt = Math.min(0.020f, dt);
                    slitElapsed += stepDt;
                    float phaseA = 0.036f;
                    float retractDuration = 0.174f;
                    float tailBulge = 0f, tailAlpha = 0f;
                    if (slitTailStartAlpha > 0.005f) {
                        slitTailElapsed += stepDt;
                        float tt = Math.min(1f, slitTailElapsed / 0.045f);
                        float rem = 1f - easeOutCubic(tt);
                        tailBulge = slitTailStartBulge * rem;
                        tailAlpha = slitTailStartAlpha * rem;
                        if (tt >= 1f) { slitTailStartAlpha = 0f; slitTailStartBulge = 0f; }
                    }

                    float driftDp, halfSpan, depth, skew, coreAlpha, rimAlpha, chevOffset, chevAlpha;
                    if (slitElapsed <= phaseA) {
                        float s = Math.min(1f, slitElapsed / phaseA);
                        float eA = easeOutQuad(s);
                        driftDp = targetTilt * 4f * eA;
                        halfSpan = lerp(slitStartHalfSpan, slitCrestHalfSpan, eA);
                        depth = lerp(slitStartDepth, 18f, eA);
                        skew = lerp(slitStartSkew, targetTilt * 9f, eA);
                        coreAlpha = lerp(slitStartCoreAlpha, 0.98f, eA);
                        rimAlpha = lerp(slitStartRimAlpha, 1.0f, eA);
                        chevOffset = lerp(14f, 6f, eA);
                        chevAlpha = lerp(0.55f, 0.98f, eA);
                    } else {
                        float u = Math.min(1f, (slitElapsed - phaseA) / retractDuration);
                        float zip = easeInOutQuart(u);
                        float depthEase = easeOutCubic(u);
                        float chevU = Math.min(1f, u / 0.58f);
                        driftDp = lerp(targetTilt * 4f, targetTilt * 12f, depthEase);
                        halfSpan = lerp(slitCrestHalfSpan, 8f, zip);
                        depth = 18f * (1f - depthEase);
                        skew = targetTilt * 9f * (1f - zip * 0.7f);
                        coreAlpha = 0.98f * (1f - smoothstep(clamp01((u - 0.12f) / 0.88f)));
                        rimAlpha = 1.0f * (float) Math.pow(1f - u, 1.45);
                        chevOffset = lerp(6f, -5.5f, easeOutCubic(chevU));
                        chevAlpha = 0.98f * (1f - smoothstep(chevU));
                    }
                    currentPos = targetPos;
                    currentBulge = Math.max(depth, tailBulge);
                    currentAlpha = Math.max(coreAlpha, tailAlpha);
                    currentHalfSpan = halfSpan;
                    currentSkew = skew;
                    drawPortalAperture(targetPos, driftDp, halfSpan, depth, skew, coreAlpha, rimAlpha,
                            chevOffset, chevAlpha, targetTilt, tailBulge, tailAlpha);
                    if (slitElapsed >= phaseA + retractDuration) finishAnimation();
                    else scheduleFrame(false);
                    break;
                }
                default:
                    finishAnimation();
            }
        } catch (Exception ignored) {
            finishAnimation();
        }
    }

    private void startTicker() {
        Handler h = animator;
        if (h == null || closed) return;
        h.removeCallbacks(wakeFrame);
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
        animator.removeCallbacks(wakeFrame);
        framePending = false;
    }

    private void finishAnimation() {
        cancelTicker();
        mode = Mode.IDLE;
        emerging = false;
        settledIdle = false;
        currentBulge = 0f;
        currentHalfSpan = 0f;
        currentAlpha = 0f;
        currentSkew = 0f;
        slitTailStartBulge = 0f;
        slitTailStartAlpha = 0f;
        slitTailElapsed = 0f;
        slitElapsed = 0f;
        visualE = 0f;
        targetE = 0f;
        detached = false;
        hideOnRender();
    }

    private Canvas lockCanvasSmart() {
        if (tryHardwareCanvas) {
            // A failure only downgrades this Surface; closeSurface() re-enables hardware rendering so a
            // transient error never leaves 120Hz full-edge software drawing in place for good.
            try { return surface.lockHardwareCanvas(); }
            catch (Throwable ignored) { tryHardwareCanvas = false; }
        }
        return surface.lockCanvas(null);
    }

    private void drawLuminousWave(
            float position, float halfSpan, float bulge, float skew, float tilt,
            float bodyAlpha, float chevInward, float chevAlpha) throws Exception {
        if (surface == null) return;
        boolean drew = false;
        Canvas c = lockCanvasSmart();
        try {
            c.drawColor(Color.TRANSPARENT, PorterDuff.Mode.CLEAR);
            if (bulge > 0.3f && bodyAlpha > 0.01f) {
                drew = true;
                c.save();
                boolean vertical = setupCanonicalCanvas(c);
                float length = (vertical ? displayHeight : displayWidth) / scale;
                float at = clamp01(position) * length;
                Path path = buildPortalArchPath(sharedPath, length, at, halfSpan, bulge, skew, true);
                Path rimPath = buildPortalArchPath(sharedRimPath, length, at, halfSpan, bulge, skew, false);

                shadowStrokePaint.setColor(Color.argb(Math.round(68 * clamp01(bodyAlpha)), 10, 22, 42));
                c.drawPath(rimPath, shadowStrokePaint);

                shaderScale.setScale(Math.max(1f, bulge + 2f), 1f);
                waveGradient.setLocalMatrix(shaderScale);
                waveGlowPaint.setShader(waveGradient);
                waveGlowPaint.setAlpha(Math.round(255 * clamp01(bodyAlpha)));
                c.drawPath(path, waveGlowPaint);

                rimPaint.setStrokeWidth(1.45f);
                rimPaint.setColor(Color.argb(Math.round(220 * clamp01(bodyAlpha)), 255, 255, 255));
                c.drawPath(rimPath, rimPaint);

                float combinedChevAlpha = clamp01(chevAlpha * bodyAlpha);
                if (combinedChevAlpha > 0.02f) {
                    float cy = Math.max(0f, Math.min(length, at + skew * 0.55f));
                    float angleDeg = (float) Math.toDegrees(Math.atan2(Math.max(-0.45f, Math.min(0.45f, tilt * 0.55f)), 1.0));
                    drawDoubleChevron(c, chevInward, cy, angleDeg, combinedChevAlpha);
                }
                c.restore();
            }
        } finally { surface.unlockCanvasAndPost(c); }
        if (drew) setLayerVisible(1f);
    }

    private void drawPortalAperture(
            float position, float driftDp, float halfSpan, float depth, float skew,
            float coreAlpha, float rimAlpha, float chevOffset, float chevAlpha, float tilt,
            float tailBulge, float tailAlpha) throws Exception {
        if (surface == null) return;
        boolean drew = false;
        Canvas c = lockCanvasSmart();
        try {
            c.drawColor(Color.TRANSPARENT, PorterDuff.Mode.CLEAR);
            boolean hasTail = tailBulge > 0.25f && tailAlpha > 0.01f;
            boolean hasSlit = depth > 0.15f && (coreAlpha > 0.01f || rimAlpha > 0.01f);
            boolean hasChev = chevAlpha > 0.01f;
            if (hasTail || hasSlit || hasChev) {
                drew = true;
                c.save();
                boolean vertical = setupCanonicalCanvas(c);
                float length = (vertical ? displayHeight : displayWidth) / scale;
                float at = Math.max(0f, Math.min(length, position * length + driftDp));

                if (hasTail) {
                    Path tailPath = buildPortalArchPath(sharedPath, length, at, 92f, tailBulge, skew, true);
                    shaderScale.setScale(Math.max(1f, tailBulge + 2f), 1f);
                    waveGradient.setLocalMatrix(shaderScale);
                    waveGlowPaint.setShader(waveGradient);
                    waveGlowPaint.setAlpha(Math.round(255 * clamp01(tailAlpha)));
                    c.drawPath(tailPath, waveGlowPaint);
                }

                if (hasSlit) {
                    Path slitPath = buildPortalArchPath(sharedPath, length, at, halfSpan, depth, skew, true);
                    Path slitRimPath = buildPortalArchPath(sharedRimPath, length, at, halfSpan, depth, skew, false);
                    if (coreAlpha > 0.01f) {
                        shadowStrokePaint.setColor(Color.argb(Math.round(72 * clamp01(coreAlpha)), 8, 22, 46));
                        c.drawPath(slitRimPath, shadowStrokePaint);

                        shaderScale.setScale(Math.max(1f, depth + 2f), 1f);
                        slitGradient.setLocalMatrix(shaderScale);
                        slitGlowPaint.setShader(slitGradient);
                        slitGlowPaint.setAlpha(Math.round(255 * clamp01(coreAlpha)));
                        c.drawPath(slitPath, slitGlowPaint);
                    }
                    if (rimAlpha > 0.01f) {
                        rimPaint.setStrokeWidth(1.5f);
                        rimPaint.setColor(Color.argb(Math.round(230 * clamp01(rimAlpha)), 255, 255, 255));
                        c.drawPath(slitRimPath, rimPaint);
                    }
                }

                if (hasChev) {
                    float cy = Math.max(0f, Math.min(length, at + skew * 0.45f));
                    float angleDeg = (float) Math.toDegrees(Math.atan2(Math.max(-0.40f, Math.min(0.40f, tilt * 0.5f)), -1.0));
                    drawDoubleChevron(c, chevOffset, cy, angleDeg, clamp01(chevAlpha));
                }
                c.restore();
            }
        } finally { surface.unlockCanvasAndPost(c); }
        if (drew) setLayerVisible(1f);
    }

    private void drawDoubleChevron(Canvas c, float x, float y, float angleDeg, float alpha) {
        c.save();
        c.translate(x, y);
        c.rotate(angleDeg);
        chevronShadowPaint.setColor(Color.argb(Math.round(155 * alpha), 6, 18, 38));
        c.drawLine(-1.5f, 5.0f, 4.5f, 0f, chevronShadowPaint);
        c.drawLine(4.5f, 0f, -1.5f, -5.0f, chevronShadowPaint);
        c.drawLine(-6.5f, 3.8f, -1.8f, 0f, chevronShadowPaint);
        c.drawLine(-1.8f, 0f, -6.5f, -3.8f, chevronShadowPaint);

        chevronPaint.setColor(Color.argb(Math.round(250 * alpha), 255, 255, 255));
        c.drawLine(-1.5f, 5.0f, 4.5f, 0f, chevronPaint);
        c.drawLine(4.5f, 0f, -1.5f, -5.0f, chevronPaint);
        chevronPaint.setColor(Color.argb(Math.round(185 * alpha), 224, 242, 255));
        c.drawLine(-6.5f, 3.8f, -1.8f, 0f, chevronPaint);
        c.drawLine(-1.8f, 0f, -6.5f, -3.8f, chevronPaint);
        c.restore();
    }

    private boolean setupCanonicalCanvas(Canvas c) {
        boolean vertical = edge.equals("left") || edge.equals("right");
        if (edge.equals("right")) { c.translate(bufferWidth, 0); c.scale(-1, 1); }
        else if (edge.equals("top")) { c.rotate(90); c.scale(1, -1); }
        else if (edge.equals("bottom")) { c.translate(0, bufferHeight); c.rotate(-90); }
        c.scale(scale, scale);
        return vertical;
    }

    /** Wide cosine-like bell arch (soft luminous crest, no sharp triangle peak). */
    private static Path buildPortalArchPath(Path path, float length, float at, float halfSpan, float bulge, float skew, boolean closed) {
        float peak = Math.min(Math.max(2f, length - 2f), Math.max(Math.min(2f, length), at + skew));
        float s0 = Math.min(peak - 16f, at - halfSpan);
        float s1 = Math.max(peak + 16f, at + halfSpan);
        path.rewind();
        if (closed) {
            path.moveTo(-2f, s0);
            path.lineTo(0f, s0);
        } else {
            path.moveTo(0f, s0);
        }
        path.cubicTo(0, lerp(s0, peak, 0.34f), bulge, lerp(s0, peak, 0.62f), bulge, peak);
        path.cubicTo(bulge, lerp(peak, s1, 0.38f), 0, lerp(peak, s1, 0.66f), 0, s1);
        if (closed) {
            path.lineTo(-2f, s1);
            path.close();
        }
        return path;
    }

    private static void validate(float position, float progress, float tilt) {
        if (!Float.isFinite(position) || !Float.isFinite(progress) || !Float.isFinite(tilt))
            throw new IllegalArgumentException("invalid edge preview");
    }

    private static float clamp01(float v) { return Math.max(0f, Math.min(1f, v)); }
    private static float clampTilt(float v) { return Math.max(-0.70f, Math.min(0.70f, v)); }
    private static float lerp(float a, float b, float t) { return a + (b - a) * t; }
    private static float easeOutQuad(float t) { return 1f - (1f - t) * (1f - t); }
    private static float easeOutCubic(float t) { return 1f - (float) Math.pow(1f - t, 3); }
    private static float easeOutQuart(float t) { return 1f - (float) Math.pow(1f - t, 4); }
    private static float easeInOutCubic(float t) { return t < 0.5f ? 4f * t * t * t : 1f - (float) Math.pow(-2f * t + 2f, 3) / 2f; }
    private static float easeInOutQuart(float t) { return t < 0.5f ? 8f * t * t * t * t : 1f - (float) Math.pow(-2f * t + 2f, 4) / 2f; }
    private static float smoothstep(float t) { float x = clamp01(t); return x * x * (3f - 2f * x); }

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
        mode = Mode.IDLE;
        emerging = false;
        settledIdle = false;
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
