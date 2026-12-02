/*
 * UHID packing and HID descriptors adapted from Genymobile/scrcpy, Apache-2.0.
 * See third-party/NOTICE.md for the pinned source and modifications.
 */
package com.androidmac.client.inputshare;

import android.system.Os;
import android.system.OsConstants;
import java.io.ByteArrayOutputStream;
import java.io.FileDescriptor;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;

final class UhidDevice implements AutoCloseable {
    // Boot keyboard with usages through LANG1/LANG2 and modifier usages.
    static final byte[] KEYBOARD = hex("05 01 09 06 a1 01 05 07 19 e0 29 e7 15 00 25 01 75 01 95 08 81 02 75 08 95 01 81 01 05 08 19 01 29 05 75 01 95 05 91 02 75 03 95 01 91 01 05 07 19 00 29 e7 15 00 26 e7 00 75 08 95 06 81 00 c0");
    // Five buttons, signed 16-bit relative X/Y, signed 8-bit vertical/horizontal wheels.
    static final byte[] MOUSE = hex("05 01 09 02 a1 01 09 01 a1 00 05 09 19 01 29 05 15 00 25 01 95 05 75 01 81 02 95 01 75 03 81 01 05 01 09 30 09 31 16 01 80 26 ff 7f 75 10 95 02 81 06 09 38 15 81 25 7f 75 08 95 01 81 06 05 0c 0a 38 02 15 81 25 7f 75 08 95 01 81 06 c0 c0");
    // Windows Precision Touchpad (5 parallel contacts, 160x100 mm, clickpad button) for Android TouchpadInputMapper.
    static final int TOUCHPAD_MAX_X = 1600;
    static final int TOUCHPAD_MAX_Y = 1000;
    static final byte[] TOUCHPAD = buildTouchpadDescriptor();
    private volatile FileDescriptor fd;
    private volatile byte inputMode = 3;
    private Thread eventThread;

    UhidDevice(String name, int product, byte[] descriptor) throws Exception {
        this(name, product, descriptor, false, 6);
    }

    UhidDevice(String name, int product, byte[] descriptor, boolean handleKernelRequests) throws Exception {
        this(name, product, descriptor, handleKernelRequests, 5); // BUS_BLUETOOTH -> IsExternal=true (no internal display rotation)
    }

    UhidDevice(String name, int product, byte[] descriptor, boolean handleKernelRequests, int bus) throws Exception {
        fd = Os.open("/dev/uhid", OsConstants.O_RDWR, 0);
        try {
            if (handleKernelRequests) startKernelReader();
            ByteBuffer b = ByteBuffer.allocate(280 + descriptor.length).order(ByteOrder.nativeOrder());
            b.putInt(11); // UHID_CREATE2, packed Linux uhid_event
            b.put(name.getBytes(StandardCharsets.UTF_8)); b.position(4 + 128 + 64 + 64);
            b.putShort((short) descriptor.length).putShort((short) bus);
            b.putInt(0x18d1).putInt(product).putInt(1).putInt(0).put(descriptor);
            write(b.array());
        } catch (Exception e) { close(); throw e; }
    }

    private void startKernelReader() {
        eventThread = new Thread(() -> {
            byte[] raw = new byte[4380];
            while (fd != null) {
                try {
                    FileDescriptor current = fd;
                    if (current == null) break;
                    int n = Os.read(current, raw, 0, raw.length);
                    if (n < 4) continue;
                    ByteBuffer ev = ByteBuffer.wrap(raw, 0, n).order(ByteOrder.nativeOrder());
                    int type = ev.getInt(0);
                    if (type == 9 && n >= 10) { // UHID_GET_REPORT
                        int id = ev.getInt(4);
                        int rnum = ev.get(8) & 0xff;
                        byte[] payload = null;
                        if (rnum == 2) payload = new byte[]{2, 0x05}; // 5 max contacts, clickpad (0)
                        else if (rnum == 3) payload = new byte[]{3, inputMode};
                        ByteBuffer reply = ByteBuffer.allocate(12 + (payload != null ? payload.length : 0)).order(ByteOrder.nativeOrder());
                        reply.putInt(10).putInt(id).putShort((short) (payload != null ? 0 : 5)); // UHID_GET_REPORT_REPLY
                        reply.putShort((short) (payload != null ? payload.length : 0));
                        if (payload != null) reply.put(payload);
                        write(reply.array());
                    } else if (type == 13 && n >= 12) { // UHID_SET_REPORT
                        int id = ev.getInt(4);
                        int rnum = ev.get(8) & 0xff;
                        int size = ev.getShort(10) & 0xffff;
                        if (rnum == 3 && size >= 2 && n >= 14) inputMode = ev.get(13);
                        ByteBuffer reply = ByteBuffer.allocate(10).order(ByteOrder.nativeOrder());
                        reply.putInt(14).putInt(id).putShort((short) 0); // UHID_SET_REPORT_REPLY
                        write(reply.array());
                    }
                } catch (Exception e) {
                    break;
                }
            }
        }, "uhid-kernel-reader");
        eventThread.setDaemon(true);
        eventThread.start();
    }

    // All input reports share this packet under the device monitor. Kernel replies use their own buffers.
    private final ByteBuffer packet = ByteBuffer.allocate(36).order(ByteOrder.LITTLE_ENDIAN);

    private ByteBuffer beginInput(int length) {
        packet.clear();
        packet.putInt(12).putShort((short) length); // UHID_INPUT2 on little-endian Android
        return packet;
    }

    synchronized void touchpad(int[] ids, boolean[] tips, int[] xs, int[] ys, int count, int scanTime100Us, boolean button) throws Exception {
        ByteBuffer b = beginInput(30);
        b.put((byte) 1); // Report ID 1
        for (int i = 0; i < 5; i++) {
            if (i < count) {
                int header = 1 | (tips[i] ? 2 : 0) | ((ids[i] & 0x3f) << 2);
                int x = Math.max(0, Math.min(TOUCHPAD_MAX_X, xs[i]));
                int y = Math.max(0, Math.min(TOUCHPAD_MAX_Y, ys[i]));
                b.put((byte) header).putShort((short) x).putShort((short) y);
            } else {
                b.put((byte) 0).putShort((short) 0).putShort((short) 0);
            }
        }
        b.putShort((short) (scanTime100Us & 0xffff));
        b.put((byte) Math.max(0, Math.min(5, count)));
        b.put((byte) (button ? 1 : 0));
        write(b.array(), b.position());
    }

    private static byte[] buildTouchpadDescriptor() {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        byte[] head = hex("05 0d 09 05 a1 01 85 01");
        out.write(head, 0, head.length);
        byte[] finger = hex("05 0d 09 22 a1 02 15 00 25 01 75 01 95 01 09 47 81 02 09 42 81 02 25 1f 75 06 95 01 09 51 81 02 05 01 75 10 95 01 55 0e 65 11 09 30 35 00 46 40 06 26 40 06 81 02 09 31 46 e8 03 26 e8 03 81 02 35 00 45 00 55 00 65 00 c0");
        for (int i = 0; i < 5; i++) out.write(finger, 0, finger.length);
        byte[] tail = hex("05 0d 09 56 55 0c 66 01 10 15 00 27 ff ff 00 00 75 10 95 01 81 02 55 00 65 00 09 54 25 05 75 08 95 01 81 02 05 09 09 01 25 01 75 01 95 01 81 02 75 07 95 01 81 03 85 02 05 0d 09 55 15 00 25 05 75 04 95 01 b1 02 09 59 15 00 25 01 75 04 95 01 b1 02 85 03 09 52 15 00 25 03 75 08 95 01 b1 02 c0");
        out.write(tail, 0, tail.length);
        return out.toByteArray();
    }

    synchronized void input(byte[] report) throws Exception {
        ByteBuffer b = beginInput(report.length);
        b.put(report);
        write(b.array(), b.position());
    }

    synchronized void mouse(int buttons, int dx, int dy) throws Exception {
        if (Math.abs((long) dx) > 32767 || Math.abs((long) dy) > 32767) throw new IllegalArgumentException("mouse delta too large");
        ByteBuffer b = beginInput(7);
        b.put((byte) buttons).putShort((short) dx).putShort((short) dy).put((byte) 0).put((byte) 0);
        write(b.array(), b.position());
    }

    private void write(byte[] bytes) throws Exception { write(bytes, bytes.length); }

    private synchronized void write(byte[] bytes, int length) throws Exception {
        FileDescriptor f = fd;
        if (f == null) throw new IllegalStateException("UHID is closed");
        if (Os.write(f, bytes, 0, length) != length) throw new IllegalStateException("short UHID write");
    }

    @Override public synchronized void close() {
        FileDescriptor f = fd;
        if (f != null) {
            // Send UHID_DESTROY (little-endian uint32 = 1) so the kernel tears down the virtual device immediately.
            try { Os.write(f, new byte[]{1, 0, 0, 0}, 0, 4); } catch (Exception ignored) {}
            try { Os.close(f); } catch (Exception ignored) {}
            fd = null;
        }
    }

    private static byte[] hex(String s) {
        String[] p = s.split(" "); byte[] b = new byte[p.length];
        for (int i = 0; i < p.length; i++) b[i] = (byte) Integer.parseInt(p[i], 16);
        return b;
    }
}
