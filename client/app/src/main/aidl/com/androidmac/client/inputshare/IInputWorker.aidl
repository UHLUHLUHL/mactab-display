package com.androidmac.client.inputshare;

import android.os.IBinder;
import com.androidmac.client.inputshare.IInputWorkerCallback;

interface IInputWorker {
    void destroy() = 16777114;

    String registerClient(IBinder clientToken, IInputWorkerCallback callback) = 1;
    String initDevices() = 2;
    String probe() = 3;
    String enterSession(long epoch, float x, float y, String edge, float position, float tilt) = 4;
    String leaveSession(long epoch, boolean keepOverlay) = 5;

    oneway void heartbeat(long epoch) = 6;
    oneway void sendMouse(long epoch, long seq, int buttons, int dx, int dy, boolean ack) = 7;
    oneway void sendKeyboard(long epoch, long seq, in byte[] report, boolean ack) = 8;
    oneway void sendTouchpad(long epoch, long seq, in int[] ids, in boolean[] tips, in int[] xs, in int[] ys, int count, int scanTime100Us, boolean button, boolean ack) = 9;
    oneway void sendTransition(String phase, String edge, float position, float progress, float tilt) = 10;
    oneway void sendScroll(long epoch, long seq, float h, float v, boolean ack) = 11;

    String releaseAll() = 12;

    String startTlsServer(int preferredPort) = 13;
    boolean setPendingToken(String token, long ttlMs) = 14;
    void stopTlsServer() = 15;
}
