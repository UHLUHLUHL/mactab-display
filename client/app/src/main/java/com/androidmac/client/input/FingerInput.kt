package com.androidmac.client.input

import android.view.MotionEvent
import com.androidmac.client.protocol.InputPacket
import com.androidmac.client.protocol.Rect
import com.androidmac.client.protocol.UptimeClock
import kotlin.math.abs
import kotlin.math.hypot

/** One finger in view coordinates. */
data class Finger(val id: Int, val x: Float, val y: Float)

/**
 * Finger gestures on the Mac screen (protocol §4.6), recognized here and sent as what the Mac
 * should post:
 * - tap: click at the touch-down point (the Mac counts double and triple clicks);
 * - one finger moving past the touch slop: a scroll, as on a touch screen (content following the
 *   finger, gliding on after a flick);
 * - hold [LONG_PRESS_MS] without moving ([onHold] tells the screen): then moving drags with the left
 *   button from the touch-down point, lifting without moving is a secondary click;
 * - two fingers: a scroll (content following the fingers, gliding on after a flick) or a pinch,
 *   decided once per gesture by whether the spacing or the midpoint moved more;
 * - two-finger tap: secondary click between the fingers;
 * - three or more fingers: a dock swipe (spaces left and right, Mission Control up and down),
 *   its axis decided once by the first movement.
 * Any touch first stops a glide still running on the Mac. Fingers are ignored while the pen is
 * near or touching ([penNear]), and a gesture that the pen interrupts is released. Called on the
 * UI thread; [later] runs a callback after a delay on the same thread.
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
        /** A second finger this soon after the first turns its one-finger scroll into a two-finger gesture. */
        const val JOIN_MS = 150L
        /** Scroll or pinch is decided once the midpoint or the spacing moved this many slops. */
        const val DECIDE_SLOPS = 2f
        /** A swipe starts once the midpoint moved this many slops. */
        const val SWIPE_SLOPS = 3f
        /** Release velocity: movement over the last this many µs before the fingers lift. */
        const val VELOCITY_WINDOW_US = 60_000L
        /** No movement for this long before lifting: no glide. */
        const val STILL_US = 50_000L
    }
    /** PAN is a one-finger scroll; HOLD is a still finger past [LONG_PRESS_MS], before it moves or lifts. */
    private enum class State { IDLE, ONE, PAN, HOLD, DRAG, TWO, SCROLL, PINCH, MULTI, SWIPE, DONE }

    var sessionId = 0L
    var configId = 0
    var enabled = false
    var rect = Rect(0f, 0f, 1f, 1f)
    /** A finger reached the hold; called on the UI thread. */
    var onHold: () -> Unit = {}
    /** Where the held finger is (view pixels) while holding or dragging after a hold, else null. */
    val holdPoint: Pair<Float, Float>? get() = if (state == State.HOLD || state == State.DRAG) Pair(lastX, lastY) else null
    private var state = State.IDLE
    private var tracked = -1           // pointer id of a one-finger gesture
    private var downX = 0f; private var downY = 0f
    private var downUs = 0L
    private var lastX = 0f; private var lastY = 0f // midpoint during a scroll or swipe
    private var spread0 = 0f; private var lastSpread = 0f // finger spacing for a pinch
    private var axis = 0               // swipe axis, InputPacket.SWIPE_*
    private var token = 0L
    private val track = ArrayDeque<LongArray>() // (time µs, x bits, y bits) of the midpoint

    private fun out(action: Int, timeUs: Long, x: Float, y: Float, dx: Float = 0f, dy: Float = 0f, phase: Int = 0,
                    clicks: Int = 0) {
        val (nx, ny) = rect.normalize(x, y)
        send(InputPacket.touch(sessionId, configId, action, timeUs, nx, ny, dx, dy, phase, clicks))
    }
    /** [dx], [dy] in view pixels, sent as fractions of the video area. */
    private fun outMove(action: Int, timeUs: Long, x: Float, y: Float, dx: Float, dy: Float, phase: Int) =
        out(action, timeUs, x, y, dx / rect.width, dy / rect.height, phase)

    /** Releases what the Mac holds for a finger gesture (pen took over, config change, pause). */
    fun cancel(timeUs: Long = UptimeClock.nowUs()) {
        token++
        if (configId != 0) end(timeUs, moving = false)
        state = if (state == State.IDLE) State.IDLE else State.DONE
    }

    /** Ends what the current state holds on the Mac; a scroll or swipe that [moving] glides on. */
    private fun end(timeUs: Long, moving: Boolean) {
        when (state) {
            State.DRAG -> out(InputPacket.TOUCH_CANCEL, timeUs, lastX, lastY)
            State.SCROLL, State.PAN -> {
                val (vx, vy) = if (moving) velocity(timeUs) else Pair(0f, 0f)
                outMove(InputPacket.TOUCH_SCROLL, timeUs, lastX, lastY, vx, vy, InputPacket.SCROLL_ENDED)
            }
            State.PINCH -> out(InputPacket.TOUCH_MAGNIFY, timeUs, lastX, lastY, phase = InputPacket.SCROLL_ENDED)
            State.SWIPE -> {
                val (vx, vy) = if (moving) velocity(timeUs) else Pair(0f, 0f)
                out(InputPacket.TOUCH_SWIPE, timeUs, lastX, lastY, along(vx, vy), 0f, InputPacket.SCROLL_ENDED, axis)
            }
            else -> Unit
        }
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
                // A touch stops a glide, as on a trackpad.
                out(InputPacket.TOUCH_SCROLL, timeUs, f.x, f.y, phase = InputPacket.SCROLL_MAY_BEGIN)
                state = State.ONE; tracked = f.id; downX = f.x; downY = f.y; downUs = timeUs; lastX = f.x; lastY = f.y
                val t = token
                later(LONG_PRESS_MS) {
                    if (t == token && state == State.ONE && enabled && !penNear(timeUs + LONG_PRESS_MS * 1000)) {
                        state = State.HOLD; lastX = downX; lastY = downY; onHold()
                    }
                }
            }
            MotionEvent.ACTION_POINTER_DOWN -> when {
                fingers.size >= 3 && state in setOf(State.ONE, State.PAN, State.HOLD, State.TWO, State.SCROLL, State.PINCH) -> {
                    token++
                    end(timeUs, moving = false)
                    state = State.MULTI
                    centroid(fingers).let { (x, y) -> downX = x; downY = y; lastX = x; lastY = y }
                }
                fingers.size >= 3 && state in setOf(State.MULTI, State.SWIPE) -> rebase(fingers)
                fingers.size == 2 && (state == State.ONE || state == State.HOLD ||
                    (state == State.PAN && timeUs - downUs <= JOIN_MS * 1000)) -> {
                    token++ // no long press
                    end(timeUs, moving = false) // a one-finger scroll that a pinch began with
                    state = State.TWO; downUs = timeUs
                    centroid(fingers).let { (x, y) -> downX = x; downY = y; lastX = x; lastY = y }
                    spread0 = spread(fingers); lastSpread = spread0
                }
            }
            MotionEvent.ACTION_MOVE -> move(fingers, timeUs)
            MotionEvent.ACTION_POINTER_UP -> when (state) {
                State.TWO -> {
                    if (timeUs - downUs <= TWO_FINGER_TAP_MS * 1000) out(InputPacket.TOUCH_RIGHT_CLICK, timeUs, downX, downY)
                    state = State.DONE
                }
                State.SCROLL, State.PINCH, State.SWIPE -> { end(timeUs, moving = true); state = State.DONE }
                State.PAN -> if (goneId == tracked) { end(timeUs, moving = true); state = State.DONE }
                State.HOLD -> if (goneId == tracked) state = State.DONE
                State.MULTI -> if (fingers.size - 1 < 3) state = State.DONE else rebase(fingers.filter { it.id != goneId })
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
                    State.HOLD -> out(InputPacket.TOUCH_RIGHT_CLICK, timeUs, downX, downY)
                    State.DRAG -> fingers.firstOrNull { it.id == tracked }?.let { out(InputPacket.TOUCH_LEFT_UP, timeUs, it.x, it.y) }
                    State.SCROLL, State.PAN, State.PINCH, State.SWIPE -> end(timeUs, moving = true)
                    else -> Unit
                }
                state = State.IDLE
            }
            MotionEvent.ACTION_CANCEL -> { cancel(timeUs); state = State.IDLE }
        }
    }

    private fun move(fingers: List<Finger>, timeUs: Long) {
        when (state) {
            State.ONE -> {
                val f = fingers.firstOrNull { it.id == tracked } ?: return
                if (hypot(f.x - downX, f.y - downY) > slopPx) {
                    token++ // no long press
                    outMove(InputPacket.TOUCH_SCROLL, timeUs, f.x, f.y, f.x - downX, f.y - downY, InputPacket.SCROLL_BEGAN)
                    state = State.PAN; lastX = f.x; lastY = f.y
                    track.clear(); sample(timeUs, f.x, f.y)
                }
            }
            State.PAN -> fingers.firstOrNull { it.id == tracked }?.let {
                if (it.x != lastX || it.y != lastY) outMove(InputPacket.TOUCH_SCROLL, timeUs, it.x, it.y, it.x - lastX, it.y - lastY, InputPacket.SCROLL_CHANGED)
                lastX = it.x; lastY = it.y; sample(timeUs, it.x, it.y)
            }
            State.HOLD -> {
                val f = fingers.firstOrNull { it.id == tracked } ?: return
                if (hypot(f.x - downX, f.y - downY) > slopPx) {
                    out(InputPacket.TOUCH_LEFT_DOWN, timeUs, downX, downY)
                    out(InputPacket.TOUCH_LEFT_DRAG, timeUs, f.x, f.y)
                    state = State.DRAG; lastX = f.x; lastY = f.y
                }
            }
            State.DRAG -> fingers.firstOrNull { it.id == tracked }?.let {
                out(InputPacket.TOUCH_LEFT_DRAG, timeUs, it.x, it.y); lastX = it.x; lastY = it.y
            }
            State.TWO -> if (fingers.size >= 2) {
                val (x, y) = centroid(fingers)
                val s = spread(fingers)
                val moved = hypot(x - downX, y - downY)
                val spreadMoved = abs(s - spread0)
                if (maxOf(moved, spreadMoved) <= DECIDE_SLOPS * slopPx) return
                token++
                if (spreadMoved > moved) {
                    // Pinch: the spacing changed more than the midpoint moved.
                    out(InputPacket.TOUCH_MAGNIFY, timeUs, x, y, s / spread0 - 1f, phase = InputPacket.SCROLL_BEGAN)
                    state = State.PINCH; lastSpread = s; lastX = x; lastY = y
                } else {
                    outMove(InputPacket.TOUCH_SCROLL, timeUs, x, y, x - downX, y - downY, InputPacket.SCROLL_BEGAN)
                    state = State.SCROLL; lastX = x; lastY = y
                    track.clear(); sample(timeUs, x, y)
                }
            }
            State.SCROLL -> if (fingers.size >= 2) {
                val (x, y) = centroid(fingers)
                if (x != lastX || y != lastY) outMove(InputPacket.TOUCH_SCROLL, timeUs, x, y, x - lastX, y - lastY, InputPacket.SCROLL_CHANGED)
                lastX = x; lastY = y; sample(timeUs, x, y)
            }
            State.PINCH -> if (fingers.size >= 2) {
                val s = spread(fingers)
                if (s != lastSpread && lastSpread > 0f) {
                    out(InputPacket.TOUCH_MAGNIFY, timeUs, lastX, lastY, s / lastSpread - 1f, phase = InputPacket.SCROLL_CHANGED)
                }
                lastSpread = s
            }
            State.MULTI -> {
                val (x, y) = centroid(fingers)
                val dx = x - downX; val dy = y - downY
                if (hypot(dx, dy) <= SWIPE_SLOPS * slopPx) return
                axis = if (abs(dx) >= abs(dy)) InputPacket.SWIPE_HORIZONTAL else InputPacket.SWIPE_VERTICAL
                out(InputPacket.TOUCH_SWIPE, timeUs, x, y, along(dx, dy), 0f, InputPacket.SCROLL_BEGAN, axis)
                state = State.SWIPE; lastX = x; lastY = y
                track.clear(); sample(timeUs, x, y)
            }
            State.SWIPE -> {
                val (x, y) = centroid(fingers)
                if (x != lastX || y != lastY) {
                    out(InputPacket.TOUCH_SWIPE, timeUs, x, y, along(x - lastX, y - lastY), 0f, InputPacket.SCROLL_CHANGED, axis)
                }
                lastX = x; lastY = y; sample(timeUs, x, y)
            }
            else -> Unit
        }
    }

    /** Movement in view pixels as a fraction of the video area along the swipe axis. */
    private fun along(dx: Float, dy: Float) =
        if (axis == InputPacket.SWIPE_HORIZONTAL) dx / rect.width else dy / rect.height

    /** A finger joined or left a swipe: keep the midpoint continuous instead of jumping. */
    private fun rebase(fingers: List<Finger>) {
        val (x, y) = centroid(fingers)
        downX += x - lastX; downY += y - lastY; lastX = x; lastY = y
        if (state == State.SWIPE) { track.clear() }
    }

    private fun sample(timeUs: Long, x: Float, y: Float) {
        track.addLast(longArrayOf(timeUs, x.toRawBits().toLong(), y.toRawBits().toLong()))
        while (track.size > 2 && track.first()[0] < timeUs - VELOCITY_WINDOW_US) track.removeFirst()
    }

    /** Midpoint velocity in view pixels per second at [timeUs]; zero if the fingers rested before lifting. */
    private fun velocity(timeUs: Long): Pair<Float, Float> {
        if (track.size < 2) return Pair(0f, 0f)
        val a = track.first(); val b = track.last()
        if (timeUs - b[0] > STILL_US || b[0] <= a[0]) return Pair(0f, 0f)
        val dt = (b[0] - a[0]) / 1e6f
        fun f(v: Long) = Float.fromBits(v.toInt())
        return Pair((f(b[1]) - f(a[1])) / dt, (f(b[2]) - f(a[2])) / dt)
    }

    private fun centroid(f: List<Finger>): Pair<Float, Float> {
        val n = if (state == State.TWO || state == State.SCROLL || state == State.PINCH || f.size == 2) f.take(2) else f
        return Pair(n.map { it.x }.average().toFloat(), n.map { it.y }.average().toFloat())
    }

    private fun spread(f: List<Finger>) = if (f.size < 2) 0f else hypot(f[0].x - f[1].x, f[0].y - f[1].y)
}
