package com.mactab.inputshare;

import android.graphics.PointF;
import android.net.LocalServerSocket;
import android.net.LocalSocket;
import android.os.SystemClock;
import org.json.JSONArray;
import org.json.JSONObject;
import java.io.*;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.concurrent.*;

/** One authenticated ADB-forwarded session. Does not install an APK or change system settings. */
public final class Main {
    private static final int PROTOCOL = 1;
    private static final long LEASE_NS = 1_500_000_000L;
    private final AndroidInput android;
    private UhidDevice keyboard, mouse, touchpad;
    private final int[] tpIds = new int[5], tpXs = new int[5], tpYs = new int[5];
    private final boolean[] tpTips = new boolean[5];
    private int tpCount, tpScan;
    private boolean tpButton;
    private final BlockingQueue<String> outgoing = new ArrayBlockingQueue<>(64);
    private final ScheduledExecutorService timer = Executors.newSingleThreadScheduledExecutor();
    private volatile boolean closed;
    private boolean active;
    private long epoch, lastSeq, heardNs;
    private int buttons;
    private int[] dimensions;
    private LocalSocket socket;
    private EdgeOverlay overlay;
    private String overlayEdge;
    private ScheduledFuture<?> overlayTimeout;
    private long overlayGeneration;
    // Peek auto-cancel: one self-rearming check instead of a new timer task per peek packet.
    private static final long PEEK_TIMEOUT_NS = 180_000_000L;
    private long peekGeneration, peekDeadlineNs;
    private boolean peekWatchQueued;
    private final Runnable peekWatch = this::checkPeekTimeout;
    private final StringBuilder lineBuf = new StringBuilder(256);
    private long lastDisplayCheckNs;
    private long lastInputNs;
    private long lastEmitNs;
    private boolean cachedLocked;
    private boolean lastSentActive;
    private boolean lastSentLocked;
    private float lastSentX = Float.NaN, lastSentY = Float.NaN;
    private long lastSentEpoch = -1, lastSentSeq = -1;
    private int lastSentW = -1, lastSentH = -1, lastSentRot = -1;

    private Main() throws Exception { android = new AndroidInput(); dimensions = android.display(); }

    public static void main(String[] args) {
        try {
            if (args.length == 1 && args[0].equals("--probe-touchpad")) {
                AndroidInput a = new AndroidInput();
                try (UhidDevice m = new UhidDevice("MacTab Input Share Mouse", 0x4ee2, UhidDevice.MOUSE);
                     UhidDevice tp = new UhidDevice("MacTab Input Share Touchpad", 0x4ee3, UhidDevice.TOUCHPAD, true)) {
                    SystemClock.sleep(600);
                    m.mouse(0, -4000, -4000); SystemClock.sleep(50);
                    m.mouse(0, 1400, 900); SystemClock.sleep(100);
                    System.out.println("START " + a.position());
                    int[] ids = new int[]{0, 1, 2, 3, 4};
                    boolean[] tips = new boolean[]{true, false, false, false, false};
                    int t = 0;
                    // +X: 500 -> 800
                    for (int i = 0; i < 15; i++) { tp.touchpad(ids, tips, new int[]{500 + i * 20,0,0,0,0}, new int[]{500,0,0,0,0}, 1, t += 80, false); SystemClock.sleep(8); }
                    tips[0] = false; tp.touchpad(ids, tips, new int[]{800,0,0,0,0}, new int[]{500,0,0,0,0}, 1, t += 80, false);
                    tp.touchpad(ids, tips, new int[5], new int[5], 0, t += 80, false);
                    SystemClock.sleep(150); System.out.println("AFTER_X+ " + a.position());
                    // -X: 800 -> 500
                    ids[0] = 1; tips[0] = true; t += 1500;
                    for (int i = 0; i < 15; i++) { tp.touchpad(ids, tips, new int[]{800 - i * 20,0,0,0,0}, new int[]{500,0,0,0,0}, 1, t += 80, false); SystemClock.sleep(8); }
                    tips[0] = false; tp.touchpad(ids, tips, new int[]{520,0,0,0,0}, new int[]{500,0,0,0,0}, 1, t += 80, false);
                    tp.touchpad(ids, tips, new int[5], new int[5], 0, t += 80, false);
                    SystemClock.sleep(150); System.out.println("AFTER_X- " + a.position());
                    // +Y: 300 -> 600
                    ids[0] = 2; tips[0] = true; t += 1500;
                    for (int i = 0; i < 15; i++) { tp.touchpad(ids, tips, new int[]{800,0,0,0,0}, new int[]{300 + i * 20,0,0,0,0}, 1, t += 80, false); SystemClock.sleep(8); }
                    tips[0] = false; tp.touchpad(ids, tips, new int[]{800,0,0,0,0}, new int[]{580,0,0,0,0}, 1, t += 80, false);
                    tp.touchpad(ids, tips, new int[5], new int[5], 0, t += 80, false);
                    SystemClock.sleep(150); System.out.println("AFTER_Y+ " + a.position());
                    // -Y: 600 -> 300
                    ids[0] = 3; tips[0] = true; t += 1500;
                    for (int i = 0; i < 15; i++) { tp.touchpad(ids, tips, new int[]{800,0,0,0,0}, new int[]{600 - i * 20,0,0,0,0}, 1, t += 80, false); SystemClock.sleep(8); }
                    tips[0] = false; tp.touchpad(ids, tips, new int[]{800,0,0,0,0}, new int[]{320,0,0,0,0}, 1, t += 80, false);
                    tp.touchpad(ids, tips, new int[5], new int[5], 0, t += 80, false);
                    SystemClock.sleep(150); System.out.println("AFTER_Y- " + a.position());
                    // 2-finger vertical swipe
                    ids[0] = 4; ids[1] = 5; tips[0] = true; tips[1] = true; t += 1500;
                    for (int i = 0; i < 20; i++) {
                        tp.touchpad(ids, tips, new int[]{700,900,0,0,0}, new int[]{700 - i * 20,700 - i * 20,0,0,0}, 2, t += 80, false);
                        SystemClock.sleep(8);
                    }
                    tips[0] = false; tips[1] = false;
                    tp.touchpad(ids, tips, new int[]{700,900,0,0,0}, new int[]{320,320,0,0,0}, 2, t += 80, false);
                    tp.touchpad(ids, tips, new int[5], new int[5], 0, t += 80, false);
                    SystemClock.sleep(150); System.out.println("AFTER_2F " + a.position());
                }
                return;
            }
            if (args.length == 1 && args[0].equals("--probe-overlay")) {
                AndroidInput a = new AndroidInput(); int[] d = a.display();
                if (a.locked()) throw new IllegalStateException("unlock tablet for overlay check");
                try (EdgeOverlay overlay = new EdgeOverlay()) {
                    for (int i = 0; i < 30; i++) { overlay.show("left", .5f, i / 29f, d[0], d[1]); SystemClock.sleep(16); }
                    System.out.println("OVERLAY_READY"); System.out.flush(); SystemClock.sleep(4000);
                }
                return;
            }
            if (args.length == 1 && args[0].equals("--probe")) {
                AndroidInput a = new AndroidInput(); int[] d = a.display(); PointF p = a.position();
                System.out.println(new JSONObject().put("protocol", PROTOCOL).put("nativeCursor", true)
                        .put("x", p.x).put("y", p.y).put("width", d[0]).put("height", d[1]).put("locked", a.locked()));
                return;
            }
            if (args.length != 2 || !args[0].matches("mactab-inputshare-[a-zA-Z0-9-]+") || !args[1].matches("[a-f0-9]{64}"))
                throw new IllegalArgumentException("expected private socket name and session token");
            new Main().run(args[0], args[1]);
        } catch (Throwable e) {
            while (e instanceof java.lang.reflect.InvocationTargetException && e.getCause() != null) e = e.getCause();
            System.err.println("Input Share: " + e.getClass().getSimpleName() + ": " + e.getMessage());
            System.exit(1);
        }
    }

    private void run(String name, String token) throws Exception {
        LocalServerSocket server = new LocalServerSocket(name);
        ScheduledFuture<?> waiting = timer.schedule(() -> { try { server.close(); } catch (IOException ignored) {} }, 20, TimeUnit.SECONDS);
        try {
            System.out.println("READY"); System.out.flush();
            socket = server.accept(); waiting.cancel(false); server.close(); socket.setSoTimeout(5000);
            BufferedReader reader = new BufferedReader(new InputStreamReader(socket.getInputStream(), StandardCharsets.UTF_8));
            JSONObject hello = new JSONObject(readLine(reader, lineBuf));
            if (!hello.optString("type").equals("hello") || hello.optInt("protocol") != PROTOCOL ||
                    !MessageDigest.isEqual(token.getBytes(StandardCharsets.US_ASCII), hello.optString("token").getBytes(StandardCharsets.US_ASCII)))
                throw new SecurityException("session authentication failed");
            socket.setSoTimeout(5000);
            keyboard = new UhidDevice("MacTab Input Share Keyboard", 0x4ee1, UhidDevice.KEYBOARD);
            mouse = new UhidDevice("MacTab Input Share Mouse", 0x4ee2, UhidDevice.MOUSE);
            touchpad = new UhidDevice("MacTab Input Share Touchpad", 0x4ee3, UhidDevice.TOUCHPAD, true);
            try { overlay = new EdgeOverlay(); }
            catch (Exception e) { overlay = null; }
            Thread writer = new Thread(() -> {
                try {
                    BufferedWriter out = new BufferedWriter(new OutputStreamWriter(socket.getOutputStream(), StandardCharsets.UTF_8));
                    while (!closed) { String line = outgoing.take(); out.write(line); out.newLine(); out.flush(); }
                } catch (Exception e) { closeSocket(); }
            }, "input-share-writer");
            writer.setDaemon(true); writer.start();
            String deviceId = (String) Class.forName("android.os.SystemProperties").getMethod("get", String.class).invoke(null, "ro.serialno");
            lastDisplayCheckNs = System.nanoTime();
            cachedLocked = android.locked();
            emit(state("hello").put("protocol", PROTOCOL).put("nativeCursor", true).put("backend", "samsung-uhid")
                    .put("edgeOverlay", overlay != null).put("deviceId", deviceId), true);
            heardNs = System.nanoTime(); scheduleSample(1500);
            for (String line; !closed && (line = readLine(reader, lineBuf)) != null;) {
                long received = System.nanoTime();
                JSONObject message = new JSONObject(line);
                synchronized (this) { handle(message, received); }
            }
        } finally {
            closed = true; timer.shutdownNow();
            synchronized (this) { release(); }
            if (keyboard != null) keyboard.close(); if (mouse != null) mouse.close(); if (touchpad != null) touchpad.close();
            if (overlay != null) overlay.close();
            closeSocket(); try { server.close(); } catch (IOException ignored) {}
        }
    }

    private void handle(JSONObject m, long received) throws Exception {
        String type = m.getString("type");
        heardNs = received;
        if (type.equals("transition")) {
            if (overlay == null) return;
            overlayGeneration++;
            if (overlayTimeout != null) { overlayTimeout.cancel(false); overlayTimeout = null; }
            String phase = m.optString("phase");
            if (android.locked() || phase.equals("hide")) { overlay.hide(); return; }
            if (phase.equals("cancel")) { overlay.cancelPeek(); return; }
            try {
                int[] d = android.display();
                String edge = m.getString("edge");
                float position = finite(m.getDouble("position"));
                float tilt = finite(m.optDouble("tilt", 0.0));
                if (phase.equals("emerge")) {
                    overlay.emerge(edge, position, d[0], d[1], tilt);
                } else if (phase.equals("absorb") || phase.equals("exit")) {
                    overlay.absorb(edge, position, d[0], d[1], tilt);
                } else {
                    overlay.peek(edge, position, finite(m.getDouble("progress")), d[0], d[1], tilt);
                    peekGeneration = overlayGeneration;
                    peekDeadlineNs = System.nanoTime() + PEEK_TIMEOUT_NS;
                    if (!peekWatchQueued) {
                        peekWatchQueued = true;
                        timer.schedule(peekWatch, PEEK_TIMEOUT_NS, TimeUnit.NANOSECONDS);
                    }
                }
            } catch (Exception e) {
                overlay.close(); overlay = null;
                emit(new JSONObject().put("type", "overlay_unavailable"), true);
            }
            return;
        }
        if (type.equals("ping")) {
            emit(new JSONObject().put("type", "pong").put("id", m.optLong("id"))
                    .put("receivedNs", received).put("sentNs", System.nanoTime()), false); return;
        }
        if (type.equals("stop")) { release(); hideOverlay(); closed = true; return; }
        if (type.equals("leave")) {
            if (m.optLong("epoch") == epoch) {
                release();
                if (m.optBoolean("keepOverlay", false)) scheduleOverlayHideFallback();
                else hideOverlay();
            }
            emit(state("left"), true); scheduleSample(1500); return;
        }
        if (type.equals("enter")) {
            long wanted = m.getLong("epoch");
            if (wanted <= epoch) { emit(new JSONObject().put("type", "rejected").put("epoch", wanted).put("reason", "stale_epoch"), true); return; }
            release(); epoch = wanted; lastSeq = 0;
            if (android.locked()) { emit(state("rejected").put("reason", "tablet_locked"), true); return; }
            dimensions = android.display();
            cachedLocked = false;
            lastDisplayCheckNs = System.nanoTime();
            float x = finite(m.getDouble("x")), y = finite(m.getDouble("y"));
            if (x < 0 || x >= dimensions[0] || y < 0 || y >= dimensions[1]) {
                emit(state("rejected").put("reason", "entry_outside_display"), true); return;
            }
            if (!seek(x, y)) { emit(state("rejected").put("reason", "cursor_alignment_failed"), true); return; }
            active = true; heardNs = System.nanoTime(); lastInputNs = heardNs;
            overlayEdge = m.optString("edge", "").isEmpty() ? null : m.optString("edge");
            if (overlay != null && m.has("edge")) {
                if (overlayTimeout != null) overlayTimeout.cancel(false);
                overlayGeneration++;
                try {
                    overlay.emerge(m.getString("edge"), finite(m.optDouble("position", 0.5)), dimensions[0], dimensions[1], finite(m.optDouble("tilt", 0.0)));
                    overlay.updateCursor(x, y);
                } catch (Exception e) {
                    overlay.close(); overlay = null;
                    emit(new JSONObject().put("type", "overlay_unavailable"), true);
                }
            } else {
                fadeOverlay();
            }
            emit(state("entered"), true); scheduleSample(12); return;
        }
        long seq = m.optLong("seq");
        if (!active || m.optLong("epoch") != epoch || seq <= lastSeq) {
            if (m.optBoolean("ack")) emit(new JSONObject().put("type", "ignored").put("seq", seq), true);
            return;
        }
        lastInputNs = received;
        switch (type) {
            case "pointer":
                int next = m.getInt("buttons"); if (next < 0 || next > 31) throw new IllegalArgumentException("invalid mouse buttons");
                mouse.mouse(next, m.getInt("dx"), m.getInt("dy")); buttons = next; break;
            case "keyboard":
                JSONArray a = m.getJSONArray("report"); if (a.length() != 8) throw new IllegalArgumentException("invalid keyboard report");
                byte[] report = new byte[8];
                for (int i = 0; i < 8; i++) { int b = a.getInt(i); if (b < 0 || b > 255) throw new IllegalArgumentException("invalid report byte"); report[i] = (byte) b; }
                keyboard.input(report); break;
            case "scroll":
                float h = finite(m.getDouble("x")), v = finite(m.getDouble("y"));
                if (Math.abs(h) > 127 || Math.abs(v) > 127) throw new IllegalArgumentException("invalid scroll");
                android.scroll(h, v, buttons); break;
            case "touchpad":
                handleTouchpad(m); break;
            default: throw new IllegalArgumentException("unknown input message");
        }
        lastSeq = seq;
        if (m.optBoolean("ack")) emit(new JSONObject().put("type", "ack").put("seq", seq)
                .put("receivedNs", received).put("submittedNs", System.nanoTime()), true);
    }

    private float gainX = 2f, gainY = 2f;

    /** Feedback servo runs only at entry; regular motion remains a native relative HID mouse. */
    private boolean seek(float x, float y) throws Exception {
        long deadline = System.nanoTime() + 120_000_000L;
        PointF p = android.position(); float gx = gainX, gy = gainY;
        for (int step = 0; step < 30 && System.nanoTime() < deadline; step++) {
            float ex = x - p.x, ey = y - p.y;
            if (Math.abs(ex) <= 3 && Math.abs(ey) <= 3) { gainX = gx; gainY = gy; return true; }
            int dx = delta(ex, gx), dy = delta(ey, gy);
            mouse.mouse(0, dx, dy);
            PointF next = p; long until = Math.min(deadline, System.nanoTime() + 8_000_000L);
            do { SystemClock.sleep(1); next = android.position(); } while (next.equals(p) && System.nanoTime() < until);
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
        float g = Math.abs(moved / requested); return g >= .1f && g <= 30 ? g : previous;
    }
    private static float finite(double x) { if (!Double.isFinite(x)) throw new IllegalArgumentException("non-finite coordinate"); return (float) x; }

    private ScheduledFuture<?> sampleFuture;
    private synchronized void scheduleSample(int ms) {
        if (closed || timer.isShutdown()) return;
        if (sampleFuture != null) sampleFuture.cancel(false);
        sampleFuture = timer.schedule(() -> {
            synchronized (Main.this) {
                if (closed) return;
                try {
                    long now = System.nanoTime();
                    boolean checkMeta = !active || (now - lastDisplayCheckNs >= 250_000_000L);
                    int[] d = checkMeta ? android.display() : dimensions;
                    boolean locked = checkMeta ? android.locked() : cachedLocked;
                    if (checkMeta) {
                        lastDisplayCheckNs = now;
                        cachedLocked = locked;
                    }
                    String reason = null;
                    if (active && now - heardNs > LEASE_NS) reason = "lease_expired";
                    else if (active && locked) reason = "tablet_locked";
                    else if (active && (d[0] != dimensions[0] || d[1] != dimensions[1] || d[2] != dimensions[2])) reason = "display_changed";
                    dimensions = d;
                    if (reason != null) {
                        release(); hideOverlay();
                        emit(buildState("revoked", android.position(), locked, now).put("reason", reason), true);
                        scheduleSample(1500);
                        return;
                    }
                    if (active) {
                        PointF p = android.position();
                        boolean emerging = overlay != null && overlay.isEmerging();
                        if (emerging) overlay.updateCursor(p.x, p.y);
                        else if (overlay != null && overlayEdge != null) overlay.hover(overlayEdge, p.x, p.y, d[0], d[1]);
                        boolean posChanged = p.x != lastSentX || p.y != lastSentY;
                        boolean metaChanged = locked != lastSentLocked || !lastSentActive || epoch != lastSentEpoch || lastSeq != lastSentSeq
                                || d[0] != lastSentW || d[1] != lastSentH || d[2] != lastSentRot;
                        boolean recentInput = (now - lastInputNs) < 200_000_000L;
                        float edgeMargin = 100f;
                        boolean nearBorder = p.x <= edgeMargin || p.x >= d[0] - edgeMargin || p.y <= edgeMargin || p.y >= d[1] - edgeMargin;
                        boolean keepAliveDue = (now - lastEmitNs) >= 180_000_000L;
                        if (posChanged || metaChanged || keepAliveDue) {
                            emit(buildState("state", p, locked, now), false);
                        }
                        int nextMs = (emerging || (nearBorder && (posChanged || recentInput))) ? 10 : ((posChanged || recentInput) ? 16 : 200);
                        scheduleSample(nextMs);
                    } else {
                        boolean changed = lastSentActive || locked != lastSentLocked || d[0] != lastSentW || d[1] != lastSentH || d[2] != lastSentRot;
                        if (changed) {
                            emit(buildState("state", android.position(), locked, now), false);
                        }
                        scheduleSample(1500);
                    }
                } catch (Exception e) { release(); closeSocket(); }
            }
        }, ms, TimeUnit.MILLISECONDS);
    }

    private JSONObject state(String type) throws Exception {
        return buildState(type, android.position(), android.locked(), System.nanoTime());
    }

    private JSONObject buildState(String type, PointF p, boolean locked, long now) throws Exception {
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
    private void emit(JSONObject m, boolean required) {
        if (!outgoing.offer(m.toString()) && required) closeSocket();
    }
    private void handleTouchpad(JSONObject m) throws Exception {
        if (touchpad == null) return;
        JSONArray c = m.getJSONArray("c");
        if (c.length() > 5) throw new IllegalArgumentException("too many touchpad contacts");
        int n = c.length();
        for (int i = 0; i < n; i++) {
            JSONArray item = c.getJSONArray(i);
            int id = item.getInt(0);
            if (id < 0 || id > 31) throw new IllegalArgumentException("invalid contact id");
            tpIds[i] = id;
            tpTips[i] = item.getInt(1) != 0;
            tpXs[i] = Math.max(0, Math.min(UhidDevice.TOUCHPAD_MAX_X, item.getInt(2)));
            tpYs[i] = Math.max(0, Math.min(UhidDevice.TOUCHPAD_MAX_Y, item.getInt(3)));
        }
        tpScan = m.optInt("t", 0) & 0xffff;
        tpButton = m.optInt("b", 0) != 0;
        tpCount = n;
        touchpad.touchpad(tpIds, tpTips, tpXs, tpYs, n, tpScan, tpButton);
    }

    private void release() {
        active = false; buttons = 0;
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
        tpCount = 0; tpButton = false;
    }
    private void checkPeekTimeout() {
        synchronized (this) {
            if (peekGeneration != overlayGeneration || overlay == null) { peekWatchQueued = false; return; }
            long left = peekDeadlineNs - System.nanoTime();
            if (left > 0) {
                try { timer.schedule(peekWatch, left, TimeUnit.NANOSECONDS); }
                catch (java.util.concurrent.RejectedExecutionException e) { peekWatchQueued = false; }
                return;
            }
            peekWatchQueued = false;
            overlay.cancelPeek();
        }
    }
    private void hideOverlay() {
        overlayGeneration++;
        if (overlayTimeout != null) overlayTimeout.cancel(false);
        if (overlay != null) overlay.hide();
    }
    private void scheduleOverlayHideFallback() {
        long generation = ++overlayGeneration;
        if (overlayTimeout != null) overlayTimeout.cancel(false);
        overlayTimeout = timer.schedule(() -> { synchronized (Main.this) {
            if (generation == overlayGeneration && overlay != null) overlay.hide();
        } }, 150, TimeUnit.MILLISECONDS);
    }
    private void fadeOverlay() {
        if (overlay == null) return;
        if (overlayTimeout != null) overlayTimeout.cancel(false);
        long generation = ++overlayGeneration;
        for (int i = 1; i <= 8; i++) {
            final float alpha = 1 - i / 8f;
            timer.schedule(() -> { synchronized (Main.this) {
                if (generation == overlayGeneration && overlay != null) {
                    overlay.alpha(alpha); if (alpha == 0) overlay.hide();
                }
            } }, i * 16L, TimeUnit.MILLISECONDS);
        }
    }
    private void closeSocket() { closed = true; if (socket != null) try { socket.close(); } catch (IOException ignored) {} }
    private static String readLine(BufferedReader in, StringBuilder b) throws IOException {
        b.setLength(0);
        for (int c; (c = in.read()) != -1;) {
            if (c == '\n') return b.toString();
            if (b.length() >= 4096) throw new IOException("control message too large");
            b.append((char) c);
        }
        return b.length() == 0 ? null : b.toString();
    }
}
