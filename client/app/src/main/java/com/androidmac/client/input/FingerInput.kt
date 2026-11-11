package com.androidmac.client.input

import android.view.MotionEvent
import com.androidmac.client.protocol.InputPacket
import com.androidmac.client.protocol.Rect
import com.androidmac.client.protocol.UptimeClock
import kotlin.math.hypot

/** One finger in view coordinates. */
data class Finger(val id: Int, val x: Float, val y: Float)

/**
 * Finger gestures on the Mac screen (protocol §4.6), recognized here and sent as what the Mac
 * should post:
 * - tap: click at the touch-down point (the Mac counts double and triple clicks);
 * - one-finger drag past the touch slop: left-button drag from the touch-down point;
 * - hold [LONG_PRESS_MS] without moving: secondary click;
 * - two-finger drag: continuous scroll, content following the fingers;
 * - two-finger tap: secondary click between the fingers.
 * Fingers are ignored while the pen is near or touching ([penNear]), and a gesture that the
 * pen interrupts is released. Called on the UI thread; [later] runs a callback after a delay
 * on the same thread.
 */
class FingerInput(
    private val send: (ByteArray) -> Unit,
    private val slopPx: Float,
    private val penNear: (timeUs: Long) -> Boolean,
    private val later: (Long, () -> Unit) -> Unit,
) {
    companion object {
        const val LONG_PRESS_MS = 500L
        const val TWO_FINGER_TAP_MS = 300L
    }
    private enum class State { IDLE, ONE, DRAG, TWO, SCROLL, DONE }

    var sessionId = 0L
    var configId = 0
    var enabled = false
    var rect = Rect(0f, 0f, 1f, 1f)
    private var state = State.IDLE
    private var tracked = -1           // pointer id of a one-finger gesture
    private var downX = 0f; private var downY = 0f
    private var downUs = 0L
    private var lastX = 0f; private var lastY = 0f // centroid during a scroll
    private var token = 0L

    private fun out(action: Int, timeUs: Long, x: Float, y: Float, dx: Float = 0f, dy: Float = 0f, phase: Int = 0) {
        val (nx, ny) = rect.normalize(x, y)
        send(InputPacket.touch(sessionId, configId, action, timeUs, nx, ny, dx / rect.width, dy / rect.height, phase))
    }

    /** Releases what the Mac holds for a finger gesture (pen took over, config change, pause). */
    fun cancel(timeUs: Long = UptimeClock.nowUs()) {
        token++
        if (configId != 0) when (state) {
            State.DRAG -> out(InputPacket.TOUCH_CANCEL, timeUs, lastX, lastY)
            State.SCROLL -> out(InputPacket.TOUCH_SCROLL, timeUs, lastX, lastY, phase = InputPacket.SCROLL_ENDED)
            else -> Unit
        }
        state = if (state == State.IDLE) State.IDLE else State.DONE
    }

    fun onEvent(e: MotionEvent): Boolean {
        if ((0 until e.pointerCount).any { e.getToolType(it) != MotionEvent.TOOL_TYPE_FINGER }) return false
        val gone = if (e.actionMasked == MotionEvent.ACTION_POINTER_UP) e.getPointerId(e.actionIndex) else -1
        val fingers = (0 until e.pointerCount).map { Finger(e.getPointerId(it), e.getX(it), e.getY(it)) }
        process(e.actionMasked, fingers, gone, UptimeClock.eventUs(e))
        return true
    }

    /** [fingers] are all pointers of the event; [goneId] is the pointer lifting in ACTION_POINTER_UP. */
    fun process(action: Int, fingers: List<Finger>, goneId: Int, timeUs: Long) {
        if (action == MotionEvent.ACTION_DOWN) { token++; state = State.IDLE }
        if (!enabled || configId == 0) { state = State.DONE; return }
        if (penNear(timeUs)) { cancel(timeUs); if (action == MotionEvent.ACTION_UP) state = State.IDLE; return }
        when (action) {
            MotionEvent.ACTION_DOWN -> {
                val f = fingers.first()
                state = State.ONE; tracked = f.id; downX = f.x; downY = f.y; downUs = timeUs; lastX = f.x; lastY = f.y
                val t = token
                later(LONG_PRESS_MS) {
                    if (t == token && state == State.ONE && enabled && !penNear(timeUs + LONG_PRESS_MS * 1000)) {
                        out(InputPacket.TOUCH_RIGHT_CLICK, timeUs + LONG_PRESS_MS * 1000, downX, downY); state = State.DONE
                    }
                }
            }
            MotionEvent.ACTION_POINTER_DOWN -> if (state == State.ONE && fingers.size == 2) {
                token++ // no long press
                state = State.TWO; downUs = timeUs
                centroid(fingers).let { (x, y) -> downX = x; downY = y; lastX = x; lastY = y }
            }
            MotionEvent.ACTION_MOVE -> when (state) {
                State.ONE -> {
                    val f = fingers.firstOrNull { it.id == tracked } ?: return
                    if (hypot(f.x - downX, f.y - downY) > slopPx) {
                        token++
                        out(InputPacket.TOUCH_LEFT_DOWN, downUs, downX, downY)
                        out(InputPacket.TOUCH_LEFT_DRAG, timeUs, f.x, f.y)
                        state = State.DRAG; lastX = f.x; lastY = f.y
                    }
                }
                State.DRAG -> fingers.firstOrNull { it.id == tracked }?.let {
                    out(InputPacket.TOUCH_LEFT_DRAG, timeUs, it.x, it.y); lastX = it.x; lastY = it.y
                }
                State.TWO -> if (fingers.size >= 2) {
                    val (x, y) = centroid(fingers)
                    if (hypot(x - downX, y - downY) > slopPx) {
                        out(InputPacket.TOUCH_SCROLL, timeUs, x, y, x - downX, y - downY, InputPacket.SCROLL_BEGAN)
                        state = State.SCROLL; lastX = x; lastY = y
                    }
                }
                State.SCROLL -> if (fingers.size >= 2) {
                    val (x, y) = centroid(fingers)
                    if (x != lastX || y != lastY) out(InputPacket.TOUCH_SCROLL, timeUs, x, y, x - lastX, y - lastY, InputPacket.SCROLL_CHANGED)
                    lastX = x; lastY = y
                }
                else -> Unit
            }
            MotionEvent.ACTION_POINTER_UP -> when (state) {
                State.TWO -> {
                    if (timeUs - downUs <= TWO_FINGER_TAP_MS * 1000) out(InputPacket.TOUCH_RIGHT_CLICK, timeUs, downX, downY)
                    state = State.DONE
                }
                State.SCROLL -> { out(InputPacket.TOUCH_SCROLL, timeUs, lastX, lastY, phase = InputPacket.SCROLL_ENDED); state = State.DONE }
                State.DRAG -> if (goneId == tracked) { out(InputPacket.TOUCH_LEFT_UP, timeUs, lastX, lastY); state = State.DONE }
                else -> Unit
            }
            MotionEvent.ACTION_UP -> {
                token++
                when (state) {
                    State.ONE -> if (timeUs - downUs < LONG_PRESS_MS * 1000) {
                        out(InputPacket.TOUCH_LEFT_DOWN, downUs, downX, downY)
                        out(InputPacket.TOUCH_LEFT_UP, timeUs, downX, downY)
                    }
                    State.DRAG -> fingers.firstOrNull { it.id == tracked }?.let { out(InputPacket.TOUCH_LEFT_UP, timeUs, it.x, it.y) }
                    State.SCROLL -> out(InputPacket.TOUCH_SCROLL, timeUs, lastX, lastY, phase = InputPacket.SCROLL_ENDED)
                    else -> Unit
                }
                state = State.IDLE
            }
            MotionEvent.ACTION_CANCEL -> { cancel(timeUs); state = State.IDLE }
        }
    }

    private fun centroid(f: List<Finger>): Pair<Float, Float> {
        val two = f.take(2)
        return Pair(two.map { it.x }.average().toFloat(), two.map { it.y }.average().toFloat())
    }
}
