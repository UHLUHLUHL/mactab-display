package com.androidmac.client.input

import android.view.MotionEvent
import com.androidmac.client.protocol.InputPacket
import com.androidmac.client.protocol.PenSample
import com.androidmac.client.protocol.Rect
import com.androidmac.client.protocol.UptimeClock

/** One stylus reading in view coordinates, before normalisation. Missing axes are NaN. */
data class RawPoint(val x: Float, val y: Float, val pressure: Float, val tilt: Float, val orientation: Float, val timeUs: Long)

/** The stylus part of one MotionEvent: historical readings in time order, then the current one. */
data class PenFrame(val action: Int, val history: List<RawPoint>, val current: RawPoint, val eraser: Boolean, val buttons: Int)

/**
 * Called on the UI thread. All input uses FIFO TCP in phase 1; no moves can overtake up.
 * [later] runs a callback after a delay on the same thread; it defers proximity out (see [EXIT_GRACE_MS]).
 */
class PenInput(
    private val send: (ByteArray) -> Unit,
    private val strokeEnded: () -> Unit,
    private val later: (Long, () -> Unit) -> Unit = { _, f -> f() },
) {
    companion object {
        /**
         * Android sends ACTION_HOVER_EXIT just before every ACTION_DOWN. Proximity out waits this long so a
         * touch-down does not become out → in → down on the Mac; a real lift-off still leaves proximity.
         */
        const val EXIT_GRACE_MS = 60L
        /**
         * A hovering S Pen reports hover moves continuously. Proximity without any pen event for this long is
         * stale (a lost hover exit, or injected taps that never hover) and no longer holds fingers off.
         */
        const val NEAR_STALE_US = 500_000L
    }

    var sessionId = 0L
    var configId = 0
    var enabled = false
    var rect = Rect(0f, 0f, 1f, 1f)
    var contact = false; private set
    /** The pen touches, or hovered recently, at [timeUs] (uptime): finger input yields to it. */
    fun nearAt(timeUs: Long): Boolean = contact || (proximity && timeUs - lastEventUs < NEAR_STALE_US)
    private var lastEventUs = 0L
    var lastStateSeq = 0L; private set
    private var strokeId = 0L
    private var sampleSeq = 0L
    private var proximity = false
    private var lastButtons = 0
    private var lastSample: PenSample? = null
    private var exitToken = 0L

    private fun next(n: Long) = (n + 1) and 0xffffffffL
    private fun state(event: Int, sample: PenSample) {
        lastStateSeq = next(lastStateSeq)
        send(InputPacket.state(sessionId, configId, event, lastStateSeq, sample))
    }
    private fun proximityOut(s: PenSample) {
        state(InputPacket.PROXIMITY_OUT, s.copy(pressure = 0f, buttons = 0, flags = 0))
        proximity = false; lastButtons = 0
    }
    fun clearLocal() { exitToken++; contact = false; proximity = false; lastButtons = 0; lastSample = null }

    /**
     * Stops input before `ready` (protocol 6.1 step 1). What the Mac still holds is released first, under the
     * current configId, so neither proximity nor a pressed button carries over into the next config.
     */
    fun pause() {
        val s = lastSample
        if (configId != 0 && s != null) {
            if (contact) { contact = false; state(InputPacket.CANCEL, s.copy(pressure = 0f, flags = 0)) }
            if (proximity) proximityOut(s)
        }
        enabled = false; clearLocal()
    }
    fun reset() {
        if (configId != 0) send(InputPacket.reset(sessionId, configId))
        enabled = false; clearLocal()
    }

    fun onEvent(e: MotionEvent): Boolean {
        val index = (0 until e.pointerCount).firstOrNull {
            e.getToolType(it) == MotionEvent.TOOL_TYPE_STYLUS || e.getToolType(it) == MotionEvent.TOOL_TYPE_ERASER
        } ?: return false
        if (!enabled || configId == 0) return true
        val action = e.actionMasked
        // Ignore finger pointer transitions in a mixed finger/stylus event.
        if ((action == MotionEvent.ACTION_POINTER_DOWN || action == MotionEvent.ACTION_POINTER_UP) && e.actionIndex != index) return true
        fun point(history: Int): RawPoint {
            fun axis(a: Int): Float {
                if (e.device?.getMotionRange(a, e.source) == null) return Float.NaN
                return if (history < 0) e.getAxisValue(a, index) else e.getHistoricalAxisValue(a, index, history)
            }
            return RawPoint(
                if (history < 0) e.getX(index) else e.getHistoricalX(index, history),
                if (history < 0) e.getY(index) else e.getHistoricalY(index, history),
                if (history < 0) e.getPressure(index) else e.getHistoricalPressure(index, history),
                axis(MotionEvent.AXIS_TILT), axis(MotionEvent.AXIS_ORIENTATION), UptimeClock.eventUs(e, history))
        }
        val buttons = (if (e.buttonState and MotionEvent.BUTTON_STYLUS_PRIMARY != 0) 1 else 0) or
            (if (e.buttonState and MotionEvent.BUTTON_STYLUS_SECONDARY != 0) 2 else 0)
        process(PenFrame(action, List(e.historySize) { point(it) }, point(-1),
            e.getToolType(index) == MotionEvent.TOOL_TYPE_ERASER, buttons))
        return true
    }

    /** The protocol state machine for one stylus event. Separate from MotionEvent so it can be unit tested. */
    fun process(f: PenFrame) {
        if (!enabled || configId == 0) return
        val action = f.action
        lastEventUs = f.current.timeUs
        fun sample(p: RawPoint, historical: Boolean): PenSample {
            val (nx, ny) = rect.normalize(p.x, p.y)
            sampleSeq = next(sampleSeq)
            return PenSample(strokeId, sampleSeq, p.timeUs, nx, ny,
                if (p.pressure.isFinite() && contact) p.pressure.coerceIn(0f, 1f) else 0f,
                p.tilt, p.orientation, if (f.eraser) 2 else 1,
                f.buttons, (if (contact) 1 else 0) or (if (historical) 2 else 0)).also { lastSample = it }
        }
        val hoverExit = action == MotionEvent.ACTION_HOVER_EXIT
        val cancel = action == MotionEvent.ACTION_CANCEL
        if (!hoverExit) exitToken++ // the pen is still here: drop a pending proximity out
        val isDown = action == MotionEvent.ACTION_DOWN || action == MotionEvent.ACTION_POINTER_DOWN
        val isMove = action == MotionEvent.ACTION_MOVE
        if (!proximity && !hoverExit && !cancel) {
            proximity = true; state(InputPacket.PROXIMITY_IN, sample(f.current, false))
        }
        if (!contact && (isDown || isMove)) {
            strokeId = next(strokeId); contact = true; state(InputPacket.DOWN, sample(f.current, false))
        }
        if (isMove || action == MotionEvent.ACTION_HOVER_MOVE) {
            // TCP needs no redundant copies; every historical sample is retained in chronological order.
            val batch = ArrayList<PenSample>(4)
            for (h in f.history) {
                batch.add(sample(h, true))
                if (batch.size == 4) { send(InputPacket.samples(sessionId, configId, batch)); batch.clear() }
            }
            batch.add(sample(f.current, false)); send(InputPacket.samples(sessionId, configId, batch))
        }
        val current = sample(f.current, false)
        // Hover exit and cancel report no meaningful button state; proximity out clears it on the Mac.
        if (current.buttons != lastButtons && !cancel && !hoverExit) {
            lastButtons = current.buttons; state(InputPacket.BUTTONS, current)
        }
        val up = action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_POINTER_UP
        if (contact && (up || cancel || hoverExit)) {
            contact = false
            state(if (up) InputPacket.UP else InputPacket.CANCEL, current.copy(pressure = 0f, flags = 0))
        }
        if (cancel && proximity) proximityOut(current)
        if (hoverExit && proximity) {
            val token = ++exitToken
            later(EXIT_GRACE_MS) {
                val s = lastSample
                if (token == exitToken && proximity && !contact && enabled && s != null) proximityOut(s)
            }
        }
        if (up || cancel || hoverExit) strokeEnded()
    }
}
