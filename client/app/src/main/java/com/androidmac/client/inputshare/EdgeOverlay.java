package com.androidmac.client.inputshare;

import android.graphics.BlurMaskFilter;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.LinearGradient;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.PixelFormat;
import android.graphics.PorterDuff;
import android.graphics.Shader;
import android.view.Surface;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.ScheduledFuture;
import java.util.concurrent.TimeUnit;

/** Smooth SurfaceFlinger edge feedback:
 * - Receiver (cursor entering tablet): nonlinear frosted-gray teardrop driven 1:1 by cursor emergence distance.
 * - Sender (cursor leaving tablet): thin luminous frosted edge absorb glow flush with the border.
 */
final class EdgeOverlay implements AutoCloseable {
    private enum Mode { IDLE, PEEK, CANCEL, EMERGE, ABSORB }

    private static final float EMERGE_SPAN_DP = 135f;

    private final Class<?> control = Class.forName("android.view.SurfaceControl");
    private final Class<?> transactionType = Class.forName("android.view.SurfaceControl$Transaction");
    private final ScheduledExecutorService animator = Executors.newSingleThreadScheduledExecutor(r -> {
        Thread t = new Thread(r, "mactab-edge-overlay");
        t.setDaemon(true);
        return t;
    });

    private Object layer;
    private Surface surface;
    private String edge;
    private int displayWidth, displayHeight, bufferWidth, bufferHeight;
    private float scale = 0f;

    private ScheduledFuture<?> tickTask;
    private ScheduledFuture<?> releaseTask;
    private Mode mode = Mode.IDLE;
    private long modeStartNs, lastTickNs, lastMotionNs;
    private float currentBulge = 0f, startBulge = 0f;
    private float targetPos = 0.5f, currentPos = 0.5f;
    private float targetTilt = 0f, currentTilt = 0f;
    private float peekTargetBulge = 0f, peekTargetAlpha = 0f, currentAlpha = 0f;
    private float targetE = 0f, visualE = 0f;
    private boolean detached = false;
    private boolean settledIdle = false;
    private float lastCursorX = -1f, lastCursorY = -1f;

    private final Paint shadowPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint fillPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint rimPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint arrowPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint glowPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Path sharedPath = new Path();
    private final int[] glowColors = new int[3];
    private static final float[] GLOW_STOPS = new float[]{0f, 0.32f, 1f};

    EdgeOverlay() throws Exception {
        shadowPaint.setMaskFilter(new BlurMaskFilter(8f, BlurMaskFilter.Blur.NORMAL));
        rimPaint.setStyle(Paint.Style.STROKE);
        arrowPaint.setStyle(Paint.Style.STROKE);
        arrowPaint.setStrokeWidth(2.9f);
        arrowPaint.setStrokeCap(Paint.Cap.ROUND);
        arrowPaint.setStrokeJoin(Paint.Join.ROUND);
        glowPaint.setMaskFilter(new BlurMaskFilter(3.5f, BlurMaskFilter.Blur.NORMAL));
    }

    synchronized boolean isEmerging() { return mode == Mode.EMERGE; }

    synchronized void prepare(String nextEdge, int width, int height) throws Exception {
        if (!nextEdge.matches("left|right|top|bottom") || width < 1 || height < 1)
            throw new IllegalArgumentException("invalid overlay dimensions");
        cancelRelease();
        if (layer == null || !nextEdge.equals(edge) || width != displayWidth || height != displayHeight) {
            closeSurface(); edge = nextEdge; displayWidth = width; displayHeight = height;
            if (scale <= 0f) {
                Class<?> globals = Class.forName("android.hardware.display.DisplayManagerGlobal");
                Object manager = globals.getMethod("getInstance").invoke(null);
                Object info = globals.getMethod("getDisplayInfo", int.class).invoke(manager, 0);
                scale = info.getClass().getField("logicalDensityDpi").getInt(info) / 160f;
            }
            boolean vertical = edge.equals("left") || edge.equals("right");
            bufferWidth = vertical ? Math.round(112 * scale) : width;
            bufferHeight = vertical ? height : Math.round(112 * scale);
            Class<?> builderType = Class.forName("android.view.SurfaceControl$Builder");
            Object builder = builderType.getDeclaredConstructor().newInstance();
            builderType.getMethod("setName", String.class).invoke(builder, "MacTab Input Share Edge");
            builderType.getMethod("setBufferSize", int.class, int.class).invoke(builder, bufferWidth, bufferHeight);
            builderType.getMethod("setFormat", int.class).invoke(builder, PixelFormat.TRANSLUCENT);
            layer = builderType.getMethod("build").invoke(builder);
            surface = Surface.class.getDeclaredConstructor(control).newInstance(layer);
            Object t = transactionType.getDeclaredConstructor().newInstance();
            try {
                call(t, "setLayerStack", new Class<?>[]{control, int.class}, layer, 0);
                call(t, "setLayer", new Class<?>[]{control, int.class}, layer, Integer.MAX_VALUE - 10);
                float x = edge.equals("right") ? width - bufferWidth : 0;
                float y = edge.equals("bottom") ? height - bufferHeight : 0;
                call(t, "setPosition", new Class<?>[]{control, float.class, float.class}, layer, x, y);
                call(t, "apply", new Class<?>[]{});
            } finally { call(t, "close", new Class<?>[]{}); }
        }
    }

    /** Static single-frame render helper (used by --probe-overlay self-check). */
    synchronized void show(String nextEdge, float position, float progress, int width, int height) throws Exception {
        show(nextEdge, position, progress, width, height, 0f, false);
    }

    synchronized void show(String nextEdge, float position, float progress, int width, int height, float tilt, boolean outward) throws Exception {
        validate(position, progress, tilt);
        cancelTicker();
        mode = Mode.IDLE;
        prepare(nextEdge, width, height);
        float p = clamp01(progress);
        float bulge = 60f * p;
        float clampedTilt = clampTilt(tilt);
        float arrowInward = bulge * 0.46f;
        float arrowAlpha = clamp01((bulge - 14f) / 20f);
        drawTeardrop(clamp01(position), bulge, clampedTilt * 26f, clampedTilt, 1f, arrowInward, arrowAlpha);
        setLayerVisible(1f);
    }

    synchronized void peek(String nextEdge, float position, float progress, int width, int height, float tilt) throws Exception {
        validate(position, progress, tilt);
        prepare(nextEdge, width, height);
        float p = clamp01(progress);
        if (mode != Mode.PEEK) {
            currentPos = clamp01(position);
            currentTilt = clampTilt(tilt);
            if (mode == Mode.IDLE) { currentBulge = 0f; currentAlpha = 0f; }
            mode = Mode.PEEK;
            modeStartNs = System.nanoTime();
        }
        targetPos = clamp01(position);
        targetTilt = clampTilt(tilt);
        peekTargetBulge = 20f * easeOutCubic(p);
        peekTargetAlpha = 0.25f + 0.50f * p;
        setLayerVisible(1f);
        startTicker();
    }

    synchronized void emerge(String nextEdge, float position, int width, int height, float tilt) throws Exception {
        validate(position, 1f, tilt);
        prepare(nextEdge, width, height);
        currentPos = clamp01(position);
        targetPos = currentPos;
        currentTilt = clampTilt(tilt);
        targetTilt = currentTilt;
        visualE = (mode == Mode.PEEK && currentBulge > 1f) ? Math.min(0.14f, currentBulge / 60f * 0.22f) : 0f;
        targetE = Math.max(0.08f, visualE);
        detached = false;
        settledIdle = false;
        lastCursorX = -1f;
        lastCursorY = -1f;
        mode = Mode.EMERGE;
        modeStartNs = System.nanoTime();
        lastMotionNs = modeStartNs;
        setLayerVisible(1f);
        startTicker();
    }

    synchronized void updateCursor(float x, float y) {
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
                if (Math.hypot(dx, dy) > 0.6f) {
                    float rawTilt = vertical ? (dy / Math.max(1f, Math.abs(dx))) : (dx / Math.max(1f, Math.abs(dy)));
                    targetTilt = clampTilt(rawTilt);
                    lastMotionNs = System.nanoTime();
                }
            }
        } else if (lastCursorX >= 0f && Math.hypot(x - lastCursorX, y - lastCursorY) > 0.6f) {
            lastMotionNs = System.nanoTime();
        }
        lastCursorX = x;
        lastCursorY = y;

        float nextE = clamp01(emergedDp / EMERGE_SPAN_DP);
        if (detached) {
            targetE = 1f;
        } else {
            targetE = Math.max(0.05f, nextE);
            if (nextE >= 0.88f) { detached = true; targetE = 1f; }
        }
        if (settledIdle && (lastMotionNs != prevMotion || Math.abs(targetE - prevE) > 0.001f || Math.abs(targetPos - prevPos) > 0.0005f || Math.abs(targetTilt - prevTilt) > 0.002f)) {
            settledIdle = false;
            startTicker();
        }
    }

    synchronized void absorb(String nextEdge, float position, int width, int height, float tilt) throws Exception {
        validate(position, 1f, tilt);
        prepare(nextEdge, width, height);
        currentPos = clamp01(position);
        targetPos = currentPos;
        currentTilt = clampTilt(tilt);
        targetTilt = currentTilt;
        startBulge = 0f;
        mode = Mode.ABSORB;
        modeStartNs = System.nanoTime();
        setLayerVisible(1f);
        startTicker();
    }

    synchronized void cancelPeek() {
        if (mode == Mode.PEEK) {
            startBulge = currentBulge;
            mode = Mode.CANCEL;
            modeStartNs = System.nanoTime();
            startTicker();
        }
    }

    private synchronized void step() {
        if (surface == null || layer == null || mode == Mode.IDLE) {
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
                    float k = 1f - (float) Math.exp(-26.0 * dt);
                    currentPos += (targetPos - currentPos) * k;
                    currentTilt += (targetTilt - currentTilt) * k;
                    currentBulge += (peekTargetBulge - currentBulge) * k;
                    currentAlpha += (peekTargetAlpha - currentAlpha) * k;
                    boolean settled = Math.abs(targetPos - currentPos) < 0.0005f
                            && Math.abs(targetTilt - currentTilt) < 0.002f
                            && Math.abs(peekTargetBulge - currentBulge) < 0.05f
                            && Math.abs(peekTargetAlpha - currentAlpha) < 0.005f;
                    if (settled) {
                        currentPos = targetPos; currentTilt = targetTilt;
                        currentBulge = peekTargetBulge; currentAlpha = peekTargetAlpha;
                    }
                    drawTeardrop(currentPos, currentBulge, currentTilt * 18f * (currentBulge / 20f), currentTilt, currentAlpha, currentBulge * 0.4f, 0f);
                    if (!settled) scheduleStep(8);
                    break;
                }
                case CANCEL: {
                    float duration = 0.14f;
                    float t = Math.min(1f, elapsed / duration);
                    float ease = 1f - smoothstep(t);
                    currentBulge = startBulge * ease;
                    drawTeardrop(currentPos, currentBulge, currentTilt * 18f * ease, currentTilt, currentAlpha * ease, currentBulge * 0.4f, 0f);
                    if (t >= 1f) finishAnimation();
                    else scheduleStep(8);
                    break;
                }
                case EMERGE: {
                    float follow = 1f - (float) Math.exp(-28.0 * dt);
                    currentPos += (targetPos - currentPos) * follow;
                    currentTilt += (targetTilt - currentTilt) * follow;

                    float desiredE = detached ? 1f : targetE;
                    if (desiredE >= visualE) {
                        float maxAdvance = dt / 0.22f;
                        visualE += Math.min(maxAdvance, (desiredE - visualE) * follow);
                    } else if (visualE < 0.65f) {
                        visualE += (desiredE - visualE) * (1f - (float) Math.exp(-20.0 * dt));
                    }

                    float idleAge = (now - lastMotionNs) / 1_000_000_000f;
                    float idleFade = idleAge > 1.3f ? Math.max(0f, 1f - (idleAge - 1.3f) / 0.35f) : 1f;
                    boolean settled = Math.abs(targetPos - currentPos) < 0.0005f
                            && Math.abs(targetTilt - currentTilt) < 0.002f
                            && Math.abs(desiredE - visualE) < 0.001f;
                    if (settled) {
                        currentPos = targetPos; currentTilt = targetTilt; visualE = desiredE;
                    }

                    float peakPos = 0.36f;
                    float peakBulge = 60f;
                    float bodyAlpha, arrowInward, arrowAlpha;
                    if (visualE <= peakPos) {
                        float u = visualE / peakPos;
                        currentBulge = peakBulge * easeOutQuart(u);
                        bodyAlpha = (0.25f + 0.75f * easeOutCubic(Math.min(1f, u / 0.25f))) * idleFade;
                        arrowAlpha = clamp01((currentBulge - 14f) / 20f) * idleFade;
                        arrowInward = currentBulge * (0.34f + 0.16f * easeOutCubic(u));
                    } else {
                        float u = (visualE - peakPos) / (1f - peakPos);
                        currentBulge = peakBulge * (1f - easeInOutCubic(u));
                        bodyAlpha = (1f - smoothstep(clamp01((u - 0.15f) / 0.85f))) * idleFade;
                        float arrowFade = clamp01(u / 0.55f);
                        arrowAlpha = (1f - smoothstep(arrowFade)) * idleFade;
                        arrowInward = Math.max(0f, currentBulge * 0.50f + 16f * easeOutCubic(arrowFade));
                    }
                    float skew = currentTilt * 26f * (currentBulge / peakBulge);
                    drawTeardrop(currentPos, currentBulge, skew, currentTilt, bodyAlpha, arrowInward, arrowAlpha);
                    if (visualE >= 0.992f || idleFade <= 0.01f) {
                        finishAnimation();
                    } else if (settled && idleAge < 1.3f) {
                        settledIdle = true;
                        long sleepMs = Math.max(10L, (long) ((1.305f - idleAge) * 1000f));
                        scheduleStep(sleepMs);
                    } else {
                        settledIdle = false;
                        scheduleStep(8);
                    }
                    break;
                }
                case ABSORB: {
                    float duration = 0.18f;
                    float t = Math.min(1f, elapsed / duration);
                    float pulse = t < 0.25f ? easeOutCubic(t / 0.25f) : (float) Math.pow(1f - (t - 0.25f) / 0.75f, 2.2);
                    float depth = 10.5f * pulse;
                    float halfSpan = 122f - 62f * easeOutCubic(t);
                    float driftDp = currentTilt * 28f * easeOutCubic(t);
                    drawAbsorbGlow(currentPos, driftDp, halfSpan, Math.max(0.4f, depth), currentTilt * 22f, pulse);
                    if (t >= 1f) finishAnimation();
                    else scheduleStep(8);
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
        lastTickNs = System.nanoTime();
        scheduleStep(0);
    }

    private void scheduleStep(long delayMs) {
        if (animator.isShutdown()) return;
        cancelTicker();
        tickTask = animator.schedule(this::step, delayMs, TimeUnit.MILLISECONDS);
    }

    private void cancelTicker() {
        if (tickTask != null) { tickTask.cancel(false); tickTask = null; }
    }

    private void finishAnimation() {
        cancelTicker();
        mode = Mode.IDLE;
        settledIdle = false;
        currentBulge = 0f;
        currentAlpha = 0f;
        visualE = 0f;
        targetE = 0f;
        detached = false;
        hide();
    }

    private void drawTeardrop(float position, float bulge, float skew, float tilt, float bodyAlpha, float arrowInward, float arrowAlpha) throws Exception {
        if (surface == null) return;
        Canvas c = surface.lockCanvas(null);
        try {
            c.drawColor(Color.TRANSPARENT, PorterDuff.Mode.CLEAR);
            if (bulge <= 0.3f || bodyAlpha <= 0.01f) return;
            c.save();
            boolean vertical = setupCanonicalCanvas(c);
            float length = (vertical ? displayHeight : displayWidth) / scale;
            float halfSpan = 110f;
            float at = Math.max(halfSpan + 8f, Math.min(length - halfSpan - 8f, position * length));
            Path path = buildBumpPath(sharedPath, at, halfSpan, bulge, skew);

            shadowPaint.setColor(Color.argb(Math.round(44 * bodyAlpha), 35, 40, 48));
            c.drawPath(path, shadowPaint);

            float peak = at + skew;
            fillPaint.setShader(new LinearGradient(
                    0, peak, bulge, peak,
                    Color.argb(Math.round(182 * bodyAlpha), 198, 203, 210),
                    Color.argb(Math.round(148 * bodyAlpha), 224, 228, 235),
                    Shader.TileMode.CLAMP
            ));
            c.drawPath(path, fillPaint);

            rimPaint.setStrokeWidth(1.1f);
            rimPaint.setColor(Color.argb(Math.round(105 * bodyAlpha), 255, 255, 255));
            c.drawPath(path, rimPaint);

            float combinedArrowAlpha = arrowAlpha * bodyAlpha;
            if (combinedArrowAlpha > 0.02f) {
                float ay = at + skew * 0.65f;
                float angleDeg = (float) Math.toDegrees(Math.atan2(tilt * 0.75, 1.0));
                c.save();
                c.translate(arrowInward, ay);
                c.rotate(angleDeg);
                arrowPaint.setColor(Color.argb(Math.round(220 * combinedArrowAlpha), 62, 66, 74));
                c.drawLine(-8.5f, 0f, 8.5f, 0f, arrowPaint);
                c.drawLine(2.0f, -6.5f, 8.5f, 0f, arrowPaint);
                c.drawLine(2.0f, 6.5f, 8.5f, 0f, arrowPaint);
                c.restore();
            }
            c.restore();
        } finally { surface.unlockCanvasAndPost(c); }
    }

    private void drawAbsorbGlow(float position, float driftDp, float halfSpan, float depth, float skew, float intensity) throws Exception {
        if (surface == null) return;
        Canvas c = surface.lockCanvas(null);
        try {
            c.drawColor(Color.TRANSPARENT, PorterDuff.Mode.CLEAR);
            if (depth <= 0.3f || intensity <= 0.01f) return;
            c.save();
            boolean vertical = setupCanonicalCanvas(c);
            float length = (vertical ? displayHeight : displayWidth) / scale;
            float at = Math.max(halfSpan + 4f, Math.min(length - halfSpan - 4f, position * length + driftDp));
            Path path = buildBumpPath(sharedPath, at, halfSpan, depth, skew);
            float peak = at + skew;

            glowColors[0] = Color.argb(Math.round(180 * intensity), 160, 168, 180);
            glowColors[1] = Color.argb(Math.round(135 * intensity), 232, 236, 244);
            glowColors[2] = Color.argb(0, 210, 215, 224);
            glowPaint.setShader(new LinearGradient(0, peak, depth, peak, glowColors, GLOW_STOPS, Shader.TileMode.CLAMP));
            c.drawPath(path, glowPaint);

            rimPaint.setStrokeWidth(1.6f);
            rimPaint.setColor(Color.argb(Math.round(160 * intensity), 255, 255, 255));
            c.drawPath(path, rimPaint);
            c.restore();
        } finally { surface.unlockCanvasAndPost(c); }
    }

    private boolean setupCanonicalCanvas(Canvas c) {
        boolean vertical = edge.equals("left") || edge.equals("right");
        if (edge.equals("right")) { c.translate(bufferWidth, 0); c.scale(-1, 1); }
        else if (edge.equals("top")) { c.rotate(90); c.scale(1, -1); }
        else if (edge.equals("bottom")) { c.translate(0, bufferHeight); c.rotate(-90); }
        c.scale(scale, scale);
        return vertical;
    }

    private static Path buildBumpPath(Path path, float at, float halfSpan, float bulge, float skew) {
        float s0 = at - halfSpan;
        float s1 = at + halfSpan;
        float peak = at + skew;
        path.rewind();
        path.moveTo(0, s0);
        path.cubicTo(0, lerp(s0, peak, 0.42f), bulge, lerp(s0, peak, 0.65f), bulge, peak);
        path.cubicTo(bulge, lerp(peak, s1, 0.35f), 0, lerp(peak, s1, 0.58f), 0, s1);
        path.close();
        return path;
    }

    private static void validate(float position, float progress, float tilt) {
        if (!Float.isFinite(position) || !Float.isFinite(progress) || !Float.isFinite(tilt))
            throw new IllegalArgumentException("invalid edge preview");
    }

    private static float clamp01(float v) { return Math.max(0f, Math.min(1f, v)); }
    private static float clampTilt(float v) { return Math.max(-0.85f, Math.min(0.85f, v)); }
    private static float lerp(float a, float b, float t) { return a + (b - a) * t; }
    private static float easeOutCubic(float t) { return 1f - (float) Math.pow(1f - t, 3); }
    private static float easeOutQuart(float t) { return 1f - (float) Math.pow(1f - t, 4); }
    private static float easeInOutCubic(float t) { return t < 0.5f ? 4f * t * t * t : 1f - (float) Math.pow(-2f * t + 2f, 3) / 2f; }
    private static float smoothstep(float t) { float x = clamp01(t); return x * x * (3f - 2f * x); }

    private void setLayerVisible(float alpha) {
        if (layer == null) return;
        try {
            Object t = transactionType.getDeclaredConstructor().newInstance();
            try {
                call(t, "setAlpha", new Class<?>[]{control, float.class}, layer, alpha);
                call(t, "show", new Class<?>[]{control}, layer);
                call(t, "apply", new Class<?>[]{});
            } finally { call(t, "close", new Class<?>[]{}); }
        } catch (Exception ignored) {}
    }

    synchronized void alpha(float alpha) {
        if (layer == null) return;
        try {
            Object t = transactionType.getDeclaredConstructor().newInstance();
            try { call(t, "setAlpha", new Class<?>[]{control, float.class}, layer, alpha); call(t, "apply", new Class<?>[]{}); }
            finally { call(t, "close", new Class<?>[]{}); }
        } catch (Exception ignored) {}
    }

    synchronized void hide() {
        cancelTicker();
        mode = Mode.IDLE;
        settledIdle = false;
        if (layer == null) return;
        try {
            Object t = transactionType.getDeclaredConstructor().newInstance();
            try { call(t, "hide", new Class<?>[]{control}, layer); call(t, "apply", new Class<?>[]{}); }
            finally { call(t, "close", new Class<?>[]{}); }
        } catch (Exception ignored) {}
        scheduleSurfaceRelease();
    }

    private void cancelRelease() {
        if (releaseTask != null) { releaseTask.cancel(false); releaseTask = null; }
    }

    private void scheduleSurfaceRelease() {
        cancelRelease();
        if (layer == null || animator.isShutdown()) return;
        releaseTask = animator.schedule(() -> {
            synchronized (EdgeOverlay.this) {
                if (mode == Mode.IDLE) closeSurface();
                releaseTask = null;
            }
        }, 3000, TimeUnit.MILLISECONDS);
    }

    private void closeSurface() {
        if (surface != null) { surface.release(); surface = null; }
        if (layer != null) {
            try { control.getMethod("release").invoke(layer); } catch (Exception ignored) {}
            layer = null;
        }
    }

    @Override public synchronized void close() {
        cancelTicker();
        cancelRelease();
        mode = Mode.IDLE;
        settledIdle = false;
        animator.shutdownNow();
        closeSurface();
    }

    private Object call(Object t, String method, Class<?>[] signature, Object... args) throws Exception {
        return transactionType.getMethod(method, signature).invoke(t, args);
    }
}
