package com.androidmac.client.inputshare;

import android.graphics.PointF;
import android.os.IBinder;
import android.os.Process;
import android.os.SystemClock;
import android.util.Log;
import androidx.annotation.Keep;
import org.json.JSONObject;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.ScheduledFuture;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * Shizuku UserService (uid=2000) providing UHID keyboard/mouse/precision-touchpad,
 * Samsung logical cursor coordinates, and SurfaceControl edge overlay over Binder.
 */
public final class InputWorkerService extends IInputWorker.Stub {
    private static final String TAG = "MacTabInputWorker";
    public static final int WORKER_VERSION = 5;
    private static final int PROTOCOL = 1;
    private static final long LEASE_NS = 1_500_000_000L;

    private final ScheduledExecutorService timer = Executors.newSingleThreadScheduledExecutor(r -> {
        Thread t = new Thread(r, "mactab-worker-timer");
        t.setDaemon(true);
        return t;
    });

    private AndroidInput android;
    private String androidError;
    private UhidDevice keyboard;
    private UhidDevice mouse;
    private UhidDevice touchpad;
    private EdgeOverlay overlay;
    private String keyboardError, mouseError, touchpadError, overlayError;

    private IBinder clientToken;
    private IBinder.DeathRecipient deathRecipient;
    private volatile IInputWorkerCallback callback;

    private volatile boolean active;
    private volatile long epoch;
    private long lastSeq;
    private volatile long heardNs;
    private int sampleErrorStreak;
    private int buttons;
    private int[] dimensions = new int[]{2960, 1848, 0};
    private float gainX = 2f, gainY = 2f;

    private final int[] tpIds = new int[5];
    private final int[] tpXs = new int[5];
    private final int[] tpYs = new int[5];
    private final boolean[] tpTips = new boolean[5];
    private int tpCount, tpScan;
    private boolean tpButton;

    private ScheduledFuture<?> sampleFuture;
    private ScheduledFuture<?> overlayTimeout;
    private long overlayGeneration;
    private long lastDisplayCheckNs;
    private long lastInputNs;
    private long lastEmitNs;
    private boolean cachedLocked;
    private boolean lastSentActive;
    private boolean lastSentLocked;
    private float lastSentX = Float.NaN, lastSentY = Float.NaN;
    private long lastSentEpoch = -1, lastSentSeq = -1;
    private int lastSentW = -1, lastSentH = -1, lastSentRot = -1;

    private final AtomicInteger deathReleaseCount = new AtomicInteger(0);
    private final AtomicInteger leaseReleaseCount = new AtomicInteger(0);

    @Keep
    public InputWorkerService() {
        Log.i(TAG, "InputWorkerService v" + WORKER_VERSION + " created uid=" + Process.myUid() + " pid=" + Process.myPid());
    }

    @Override
    public synchronized String registerClient(IBinder token, IInputWorkerCallback cb) {
        JSONObject j = new JSONObject();
        try {
            if (clientToken != null && deathRecipient != null) {
                try { clientToken.unlinkToDeath(deathRecipient, 0); } catch (Exception ignored) {}
            }
            clientToken = token;
            callback = cb;
            deathRecipient = null;
            if (token != null) {
                deathRecipient = () -> {
                    synchronized (InputWorkerService.this) {
                        releaseLocked();
                        hideOverlayLocked();
                        stopSamplerLocked();
                        callback = null;
                        clientToken = null;
                        deathRecipient = null;
                        int count = deathReleaseCount.incrementAndGet();
                        Log.i(TAG, "APK client died -> released inputs immediately (count=" + count + ")");
                    }
                };
                token.linkToDeath(deathRecipient, 0);
            } else if (cb == null) {
                stopSamplerLocked();
            }
            j.put("ok", true);
            j.put("workerVersion", WORKER_VERSION);
            j.put("uid", Process.myUid());
            j.put("pid", Process.myPid());
            j.put("deathReleaseCount", deathReleaseCount.get());
        } catch (Throwable t) {
            try { j.put("ok", false); j.put("error", unwrap(t)); } catch (Exception ignored) {}
        }
        return j.toString();
    }

    @Override
    public synchronized String initDevices() {
        // Android 17: create UHID mouse BEFORE AndroidInput() so getCursorPositionInLogicalDisplay(0) is available.
        if (keyboard == null) {
            try { keyboard = new UhidDevice("MacTab Input Share Keyboard", 0x4ee1, UhidDevice.KEYBOARD); keyboardError = null; }
            catch (Throwable t) { keyboardError = unwrap(t); }
        }
        if (mouse == null) {
            try { mouse = new UhidDevice("MacTab Input Share Mouse", 0x4ee2, UhidDevice.MOUSE); mouseError = null; }
            catch (Throwable t) { mouseError = unwrap(t); }
        }
        if (touchpad == null) {
            try { touchpad = new UhidDevice("MacTab Input Share Touchpad", 0x4ee3, UhidDevice.TOUCHPAD, true); touchpadError = null; }
            catch (Throwable t) { touchpadError = unwrap(t); }
        }
        if (overlay == null) {
            try { overlay = new EdgeOverlay(); overlayError = null; }
            catch (Throwable t) { overlayError = unwrap(t); }
        }
        for (int attempt = 0; attempt < 15 && android == null; attempt++) {
            ensureAndroidInputLocked();
            if (android == null) SystemClock.sleep(50);
        }
        if (android != null) {
            try {
                dimensions = android.display();
                cachedLocked = android.locked();
                lastDisplayCheckNs = System.nanoTime();
                heardNs = lastDisplayCheckNs;
                scheduleSampleLocked(1500);
            } catch (Throwable t) {
                androidError = unwrap(t);
            }
        }
        JSONObject j = new JSONObject();
        try {
            j.put("ok", android != null && keyboard != null && mouse != null && touchpad != null);
            j.put("workerVersion", WORKER_VERSION);
            j.put("androidInput", android != null);
            if (androidError != null) j.put("androidInputError", androidError);
            j.put("keyboard", keyboard != null);
            if (keyboardError != null) j.put("keyboardError", keyboardError);
            j.put("mouse", mouse != null);
            if (mouseError != null) j.put("mouseError", mouseError);
            j.put("touchpad", touchpad != null);
            if (touchpadError != null) j.put("touchpadError", touchpadError);
            j.put("edgeOverlay", overlay != null);
            if (overlayError != null) j.put("overlayError", overlayError);
        } catch (Exception ignored) {}
        return j.toString();
    }

    @Override
    public synchronized String probe() {
        ensureAndroidInputLocked();
        JSONObject j = new JSONObject();
        try {
            String deviceId = "";
            try {
                deviceId = (String) Class.forName("android.os.SystemProperties").getMethod("get", String.class).invoke(null, "ro.serialno");
            } catch (Throwable ignored) {}
            j.put("workerVersion", WORKER_VERSION);
            j.put("protocol", PROTOCOL);
            j.put("backend", "samsung-uhid-shizuku");
            j.put("uid", Process.myUid());
            j.put("pid", Process.myPid());
            j.put("deviceId", deviceId != null ? deviceId : "");
            j.put("edgeOverlay", overlay != null);
            j.put("active", active);
            j.put("epoch", epoch);
            j.put("lastSeq", lastSeq);
            j.put("deathReleaseCount", deathReleaseCount.get());
            j.put("leaseReleaseCount", leaseReleaseCount.get());
            if (android != null) {
                PointF p = android.position();
                dimensions = android.display();
                boolean locked = android.locked();
                j.put("ok", true);
                j.put("nativeCursor", true);
                j.put("x", p.x);
                j.put("y", p.y);
                j.put("width", dimensions[0]);
                j.put("height", dimensions[1]);
                j.put("rotation", dimensions[2]);
                j.put("locked", locked);
            } else {
                j.put("ok", false);
                j.put("nativeCursor", false);
                j.put("error", androidError != null ? androidError : "not initialized");
            }
        } catch (Throwable t) {
            try { j.put("ok", false); j.put("error", unwrap(t)); } catch (Exception ignored) {}
        }
        return j.toString();
    }

    @Override
    public synchronized String enterSession(long wantedEpoch, float x, float y, String edge, float position, float tilt) {
        ensureAndroidInputLocked();
        try {
            if (wantedEpoch <= epoch) {
                return new JSONObject().put("type", "rejected").put("epoch", wantedEpoch).put("reason", "stale_epoch").toString();
            }
            if (android == null || mouse == null) {
                return new JSONObject().put("type", "rejected").put("epoch", wantedEpoch).put("reason", "devices_not_ready").toString();
            }
            releaseLocked();
            epoch = wantedEpoch;
            lastSeq = 0;
            if (android.locked()) {
                return stateLocked("rejected").put("reason", "tablet_locked").toString();
            }
            dimensions = android.display();
            cachedLocked = false;
            lastDisplayCheckNs = System.nanoTime();
            if (!Float.isFinite(x) || !Float.isFinite(y) || x < 0 || x >= dimensions[0] || y < 0 || y >= dimensions[1]) {
                return stateLocked("rejected").put("reason", "entry_outside_display").toString();
            }
            if (!seekLocked(x, y)) {
                return stateLocked("rejected").put("reason", "cursor_alignment_failed").toString();
            }
            active = true;
            sampleErrorStreak = 0;
            heardNs = System.nanoTime();
            lastInputNs = heardNs;
            Log.i(TAG, "enterSession epoch=" + epoch + " pos=(" + x + "," + y + ") edge=" + edge);
            if (overlay != null && edge != null && !edge.isEmpty()) {
                if (overlayTimeout != null) overlayTimeout.cancel(false);
                overlayGeneration++;
                try {
                    overlay.emerge(edge, finiteOr(position, 0.5f), dimensions[0], dimensions[1], finiteOr(tilt, 0f));
                    overlay.updateCursor(x, y);
                } catch (Throwable e) {
                    overlay.close(); overlay = null;
                    emitEvent(new JSONObject().put("type", "overlay_unavailable"));
                }
            } else {
                fadeOverlayLocked();
            }
            scheduleSampleLocked(12);
            return stateLocked("entered").toString();
        } catch (Throwable t) {
            try { return new JSONObject().put("type", "rejected").put("epoch", wantedEpoch).put("reason", unwrap(t)).toString(); }
            catch (Exception ignored) { return "{\"type\":\"rejected\"}"; }
        }
    }

    @Override
    public synchronized String leaveSession(long targetEpoch, boolean keepOverlay) {
        try {
            if (targetEpoch == epoch) {
                Log.i(TAG, "leaveSession epoch=" + targetEpoch + " keepOverlay=" + keepOverlay);
                releaseLocked();
                if (keepOverlay) {
                    scheduleOverlayHideFallbackLocked();
                } else {
                    hideOverlayLocked();
                }
            }
            scheduleSampleLocked(1500);
            if (android != null) return stateLocked("left").toString();
            return new JSONObject().put("type", "left").put("epoch", targetEpoch).put("active", false).toString();
        } catch (Throwable t) {
            return "{\"type\":\"left\",\"active\":false}";
        }
    }

    @Override
    public void heartbeat(long targetEpoch) {
        // Lock-free so transient system_server stalls in the sampler can never delay heartbeats.
        if (active && targetEpoch == epoch) {
            heardNs = System.nanoTime();
        }
    }

    @Override
    public void sendMouse(long targetEpoch, long seq, int nextButtons, int dx, int dy, boolean ack) {
        long received = System.nanoTime();
        long submitted = 0;
        boolean ignored = false;
        synchronized (this) {
            if (!active || targetEpoch != epoch || seq <= lastSeq) {
                ignored = true;
            } else if (mouse != null && nextButtons >= 0 && nextButtons <= 31) {
                heardNs = received;
                lastInputNs = received;
                try {
                    mouse.mouse(nextButtons, dx, dy);
                    buttons = nextButtons;
                    lastSeq = seq;
                    submitted = System.nanoTime();
                } catch (Throwable ignoredErr) {}
            }
        }
        if (ack) {
            try {
                if (ignored) emitEvent(new JSONObject().put("type", "ignored").put("seq", seq));
                else if (submitted > 0) emitEvent(new JSONObject().put("type", "ack").put("seq", seq)
                        .put("receivedNs", received).put("submittedNs", submitted));
            } catch (Exception ignoredErr) {}
        }
    }

    @Override
    public void sendKeyboard(long targetEpoch, long seq, byte[] report, boolean ack) {
        long received = System.nanoTime();
        long submitted = 0;
        boolean ignored = false;
        synchronized (this) {
            if (!active || targetEpoch != epoch || seq <= lastSeq) {
                ignored = true;
            } else if (keyboard != null && report != null && report.length == 8) {
                heardNs = received;
                lastInputNs = received;
                try {
                    keyboard.input(report);
                    lastSeq = seq;
                    submitted = System.nanoTime();
                } catch (Throwable ignoredErr) {}
            }
        }
        if (ack) {
            try {
                if (ignored) emitEvent(new JSONObject().put("type", "ignored").put("seq", seq));
                else if (submitted > 0) emitEvent(new JSONObject().put("type", "ack").put("seq", seq)
                        .put("receivedNs", received).put("submittedNs", submitted));
            } catch (Exception ignoredErr) {}
        }
    }

    @Override
    public void sendTouchpad(long targetEpoch, long seq, int[] ids, boolean[] tips, int[] xs, int[] ys, int count, int scanTime100Us, boolean button, boolean ack) {
        long received = System.nanoTime();
        long submitted = 0;
        boolean ignored = false;
        synchronized (this) {
            if (!active || targetEpoch != epoch || seq <= lastSeq) {
                ignored = true;
            } else if (touchpad != null) {
                heardNs = received;
                lastInputNs = received;
                try {
                    int n = Math.max(0, Math.min(5, count));
                    for (int i = 0; i < n; i++) {
                        tpIds[i] = ids[i];
                        tpTips[i] = tips[i];
                        tpXs[i] = Math.max(0, Math.min(UhidDevice.TOUCHPAD_MAX_X, xs[i]));
                        tpYs[i] = Math.max(0, Math.min(UhidDevice.TOUCHPAD_MAX_Y, ys[i]));
                    }
                    tpScan = scanTime100Us & 0xffff;
                    tpButton = button;
                    tpCount = n;
                    touchpad.touchpad(tpIds, tpTips, tpXs, tpYs, n, tpScan, tpButton);
                    lastSeq = seq;
                    submitted = System.nanoTime();
                } catch (Throwable ignoredErr) {}
            }
        }
        if (ack) {
            try {
                if (ignored) emitEvent(new JSONObject().put("type", "ignored").put("seq", seq));
                else if (submitted > 0) emitEvent(new JSONObject().put("type", "ack").put("seq", seq)
                        .put("receivedNs", received).put("submittedNs", submitted));
            } catch (Exception ignoredErr) {}
        }
    }

    @Override
    public void sendTransition(String phase, String edge, float position, float progress, float tilt) {
        synchronized (this) {
            if (overlay == null || android == null) return;
            overlayGeneration++;
            if (overlayTimeout != null) overlayTimeout.cancel(false);
            try {
                long now = System.nanoTime();
                if (dimensions == null || now - lastDisplayCheckNs >= 250_000_000L) {
                    dimensions = android.display();
                    cachedLocked = android.locked();
                    lastDisplayCheckNs = now;
                }
                if (cachedLocked || "hide".equals(phase)) { overlay.hide(); return; }
                if ("cancel".equals(phase)) { overlay.cancelPeek(); return; }
                int[] d = dimensions;
                if ("emerge".equals(phase)) {
                    overlay.emerge(edge, finiteOr(position, 0.5f), d[0], d[1], finiteOr(tilt, 0f));
                } else if ("absorb".equals(phase) || "exit".equals(phase)) {
                    overlay.absorb(edge, finiteOr(position, 0.5f), d[0], d[1], finiteOr(tilt, 0f));
                } else {
                    overlay.peek(edge, finiteOr(position, 0.5f), finiteOr(progress, 0f), d[0], d[1], finiteOr(tilt, 0f));
                    long gen = overlayGeneration;
                    overlayTimeout = timer.schedule(() -> {
                        synchronized (InputWorkerService.this) {
                            if (gen == overlayGeneration && overlay != null) overlay.cancelPeek();
                        }
                    }, 180, TimeUnit.MILLISECONDS);
                }
            } catch (Throwable e) {
                overlay.close(); overlay = null;
                try { emitEvent(new JSONObject().put("type", "overlay_unavailable")); } catch (Exception ignored) {}
            }
        }
    }

    @Override
    public void sendScroll(long targetEpoch, long seq, float h, float v, boolean ack) {
        long received = System.nanoTime();
        long submitted = 0;
        boolean ignored = false;
        synchronized (this) {
            if (!active || targetEpoch != epoch || seq <= lastSeq) {
                ignored = true;
            } else if (android != null && Float.isFinite(h) && Float.isFinite(v) && Math.abs(h) <= 127 && Math.abs(v) <= 127) {
                heardNs = received;
                lastInputNs = received;
                try {
                    android.scroll(h, v, buttons);
                    lastSeq = seq;
                    submitted = System.nanoTime();
                } catch (Throwable ignoredErr) {}
            }
        }
        if (ack) {
            try {
                if (ignored) emitEvent(new JSONObject().put("type", "ignored").put("seq", seq));
                else if (submitted > 0) emitEvent(new JSONObject().put("type", "ack").put("seq", seq)
                        .put("receivedNs", received).put("submittedNs", submitted));
            } catch (Exception ignoredErr) {}
        }
    }

    @Override
    public synchronized String releaseAll() {
        releaseLocked();
        hideOverlayLocked();
        scheduleSampleLocked(1500);
        return "{\"ok\":true}";
    }

    @Override
    public synchronized void destroy() {
        Log.i(TAG, "destroy() called");
        stopSamplerLocked();
        timer.shutdownNow();
        releaseLocked();
        if (keyboard != null) { keyboard.close(); keyboard = null; }
        if (mouse != null) { mouse.close(); mouse = null; }
        if (touchpad != null) { touchpad.close(); touchpad = null; }
        if (overlay != null) { overlay.close(); overlay = null; }
        if (clientToken != null && deathRecipient != null) {
            try { clientToken.unlinkToDeath(deathRecipient, 0); } catch (Exception ignored) {}
        }
        System.exit(0);
    }

    private void ensureAndroidInputLocked() {
        if (android != null) return;
        try {
            android = new AndroidInput();
            androidError = null;
        } catch (Throwable t) {
            androidError = unwrap(t);
        }
    }

    private boolean seekLocked(float x, float y) throws Exception {
        long deadline = System.nanoTime() + 120_000_000L;
        PointF p = android.position();
        float gx = gainX, gy = gainY;
        for (int step = 0; step < 30 && System.nanoTime() < deadline; step++) {
            float ex = x - p.x, ey = y - p.y;
            if (Math.abs(ex) <= 3 && Math.abs(ey) <= 3) { gainX = gx; gainY = gy; return true; }
            int dx = delta(ex, gx), dy = delta(ey, gy);
            mouse.mouse(0, dx, dy);
            PointF next = p;
            long until = Math.min(deadline, System.nanoTime() + 8_000_000L);
            do { SystemClock.sleep(1); next = android.position(); }
            while (next.equals(p) && System.nanoTime() < until);
            if (dx != 0 && next.x > 1 && next.x < dimensions[0] - 2) gx = gain(next.x - p.x, dx, gx);
            if (dy != 0 && next.y > 1 && next.y < dimensions[1] - 2) gy = gain(next.y - p.y, dy, gy);
            p = next;
        }
        gainX = gx; gainY = gy;
        return Math.abs(x - p.x) <= 3 && Math.abs(y - p.y) <= 3;
    }

    private static int delta(float error, float gain) {
        if (Math.abs(error) <= 3) return 0;
        int d = Math.round(error / gain);
        return Math.max(-32767, Math.min(32767, d == 0 ? (error > 0 ? 1 : -1) : d));
    }

    private static float gain(float moved, int requested, float previous) {
        float g = Math.abs(moved / requested);
        return g >= .1f && g <= 30 ? g : previous;
    }

    private static float finiteOr(float v, float fallback) {
        return Float.isFinite(v) ? v : fallback;
    }

    private void stopSamplerLocked() {
        if (sampleFuture != null) { sampleFuture.cancel(false); sampleFuture = null; }
    }

    private void scheduleSampleLocked(int ms) {
        if (timer.isShutdown() || callback == null) return;
        stopSamplerLocked();
        sampleFuture = timer.schedule(() -> {
            final AndroidInput inputRef;
            final boolean isActiveSnapshot;
            final boolean checkMeta;
            final int[] prevDims;
            final boolean prevLocked;
            synchronized (InputWorkerService.this) {
                if (callback == null || android == null) return;
                inputRef = android;
                isActiveSnapshot = active;
                long nowBefore = System.nanoTime();
                checkMeta = !isActiveSnapshot || (nowBefore - lastDisplayCheckNs >= 250_000_000L);
                prevDims = dimensions;
                prevLocked = cachedLocked;
            }
            // Perform system_server Binder IPC OUTSIDE the worker monitor lock so transient
            // WindowManager / Recents transitions never block mouse/touchpad/keyboard/heartbeat.
            int[] fetchedDims = prevDims;
            boolean fetchedLocked = prevLocked;
            PointF fetchedPos = null;
            Exception ipcError = null;
            try {
                if (checkMeta) {
                    fetchedDims = inputRef.display();
                    fetchedLocked = inputRef.locked();
                }
                fetchedPos = inputRef.position();
            } catch (Exception e) {
                ipcError = e;
            }

            synchronized (InputWorkerService.this) {
                if (callback == null || android == null) return;
                long now = System.nanoTime();
                if (ipcError != null) {
                    sampleErrorStreak++;
                    if (sampleErrorStreak >= 5 && active) {
                        Log.w(TAG, "sample IPC failed 5x, releasing session: " + ipcError.getMessage());
                        releaseLocked();
                        hideOverlayLocked();
                        scheduleSampleLocked(1500);
                    } else {
                        scheduleSampleLocked(active ? 50 : 1500);
                    }
                    return;
                }
                sampleErrorStreak = 0;
                try {
                    if (checkMeta) {
                        lastDisplayCheckNs = now;
                        cachedLocked = fetchedLocked;
                    }
                    int[] d = fetchedDims;
                    boolean locked = fetchedLocked;
                    PointF p = fetchedPos;
                    String reason = null;
                    if (active && now - heardNs > LEASE_NS) reason = "lease_expired";
                    else if (active && locked) reason = "tablet_locked";
                    else if (active && (d[0] != dimensions[0] || d[1] != dimensions[1] || d[2] != dimensions[2])) reason = "display_changed";
                    dimensions = d;
                    if (reason != null) {
                        Log.i(TAG, "revoked epoch=" + epoch + " reason=" + reason + " heardAgeMs=" + ((now - heardNs) / 1_000_000L));
                        releaseLocked();
                        hideOverlayLocked();
                        if ("lease_expired".equals(reason)) leaseReleaseCount.incrementAndGet();
                        emitEvent(buildStateLocked("revoked", p, locked, now).put("reason", reason));
                        scheduleSampleLocked(1500);
                        return;
                    }
                    if (active) {
                        boolean emerging = overlay != null && overlay.isEmerging();
                        if (emerging) overlay.updateCursor(p.x, p.y);
                        boolean posChanged = p.x != lastSentX || p.y != lastSentY;
                        boolean metaChanged = locked != lastSentLocked || !lastSentActive || epoch != lastSentEpoch || lastSeq != lastSentSeq
                                || d[0] != lastSentW || d[1] != lastSentH || d[2] != lastSentRot;
                        boolean recentInput = (now - lastInputNs) < 200_000_000L;
                        float edgeMargin = 100f;
                        boolean nearBorder = p.x <= edgeMargin || p.x >= d[0] - edgeMargin || p.y <= edgeMargin || p.y >= d[1] - edgeMargin;
                        boolean keepAliveDue = (now - lastEmitNs) >= 180_000_000L;
                        if (posChanged || metaChanged || keepAliveDue) {
                            emitEvent(buildStateLocked("state", p, locked, now));
                        }
                        int nextMs = emerging ? 8 : ((nearBorder && (posChanged || recentInput)) ? 10 : ((posChanged || recentInput) ? 16 : 200));
                        scheduleSampleLocked(nextMs);
                    } else {
                        boolean changed = lastSentActive || locked != lastSentLocked || d[0] != lastSentW || d[1] != lastSentH || d[2] != lastSentRot;
                        if (changed) {
                            emitEvent(buildStateLocked("state", p, locked, now));
                        }
                        scheduleSampleLocked(1500);
                    }
                } catch (Exception e) {
                    Log.w(TAG, "sample emit error: " + e.getMessage());
                    scheduleSampleLocked(active ? 50 : 1500);
                }
            }
        }, ms, TimeUnit.MILLISECONDS);
    }

    private JSONObject stateLocked(String type) throws Exception {
        return buildStateLocked(type, android.position(), android.locked(), System.nanoTime());
    }

    private JSONObject buildStateLocked(String type, PointF p, boolean locked, long now) throws Exception {
        lastEmitNs = now;
        lastSentActive = active;
        lastSentLocked = locked;
        lastSentX = p.x; lastSentY = p.y;
        lastSentEpoch = epoch; lastSentSeq = lastSeq;
        lastSentW = dimensions[0]; lastSentH = dimensions[1]; lastSentRot = dimensions[2];
        return new JSONObject().put("type", type).put("epoch", epoch).put("active", active).put("lastSeq", lastSeq)
                .put("x", p.x).put("y", p.y).put("width", dimensions[0]).put("height", dimensions[1])
                .put("rotation", dimensions[2]).put("locked", locked).put("timeNs", now);
    }

    private void emitEvent(JSONObject obj) {
        IInputWorkerCallback cb = callback;
        if (cb != null) {
            try { cb.onEventJson(obj.toString()); } catch (Exception ignored) {}
        }
    }

    private void releaseLocked() {
        active = false;
        buttons = 0;
        try { if (keyboard != null) keyboard.input(new byte[8]); } catch (Exception ignored) {}
        try { if (mouse != null) mouse.mouse(0, 0, 0); } catch (Exception ignored) {}
        try {
            if (touchpad != null && (tpCount > 0 || tpButton)) {
                if (tpCount > 0) {
                    for (int i = 0; i < tpCount; i++) tpTips[i] = false;
                    touchpad.touchpad(tpIds, tpTips, tpXs, tpYs, tpCount, (tpScan + 80) & 0xffff, false);
                }
                touchpad.touchpad(tpIds, new boolean[5], tpXs, tpYs, 0, (tpScan + 160) & 0xffff, false);
            }
        } catch (Exception ignored) {}
        tpCount = 0;
        tpButton = false;
    }

    private void hideOverlayLocked() {
        overlayGeneration++;
        if (overlayTimeout != null) overlayTimeout.cancel(false);
        if (overlay != null) overlay.hide();
    }

    private void scheduleOverlayHideFallbackLocked() {
        long gen = ++overlayGeneration;
        if (overlayTimeout != null) overlayTimeout.cancel(false);
        overlayTimeout = timer.schedule(() -> {
            synchronized (InputWorkerService.this) {
                if (gen == overlayGeneration && overlay != null) overlay.hide();
            }
        }, 150, TimeUnit.MILLISECONDS);
    }

    private void fadeOverlayLocked() {
        if (overlay == null) return;
        if (overlayTimeout != null) overlayTimeout.cancel(false);
        long gen = ++overlayGeneration;
        for (int i = 1; i <= 8; i++) {
            final float alpha = 1 - i / 8f;
            timer.schedule(() -> {
                synchronized (InputWorkerService.this) {
                    if (gen == overlayGeneration && overlay != null) {
                        overlay.alpha(alpha);
                        if (alpha == 0) overlay.hide();
                    }
                }
            }, i * 16L, TimeUnit.MILLISECONDS);
        }
    }

    private static String unwrap(Throwable t) {
        while (t instanceof java.lang.reflect.InvocationTargetException && t.getCause() != null) {
            t = t.getCause();
        }
        return t.getClass().getSimpleName() + ": " + t.getMessage();
    }
}
