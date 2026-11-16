package com.androidmac.client.input

import android.view.MotionEvent.*
import com.androidmac.client.protocol.Rect
import org.junit.Assert.assertEquals
import org.junit.Test
import java.nio.ByteBuffer

class FingerInputTest {
    private val sent = ArrayList<ByteArray>()
    private val deferred = ArrayList<() -> Unit>()
    private var pen = false
    private val f = FingerInput({ sent.add(it) }, 10f, { _ -> pen }, { _, cb -> deferred.add(cb) }).apply {
        sessionId = 7; configId = 1; enabled = true; rect = Rect(0f, 0f, 1000f, 500f)
    }

    /** "down@x,y", "drag@x,y", "up@x,y", "right@x,y", "scroll1:dx,dy", ... in normalised units ×1000. */
    /** Without the "a touch stops a glide" step every ACTION_DOWN sends. */
    private fun log(): List<String> = all().filter { it != "scroll4:0,0" }
    private fun all(): List<String> = sent.map { p ->
        assertEquals(3, p[1].toInt()); assertEquals(40, p.size)
        val b = ByteBuffer.wrap(p)
        fun v(off: Int) = Math.round(b.getFloat(off) * 1000)
        when (p[12].toInt()) {
            1 -> "down@${v(24)},${v(28)}"; 2 -> "drag@${v(24)},${v(28)}"; 3 -> "up@${v(24)},${v(28)}"
            4 -> "right@${v(24)},${v(28)}"; 5 -> "scroll${p[14]}:${v(32)},${v(36)}"; 6 -> "cancel"
            7 -> "pinch${p[14]}:${v(32)}"; 8 -> "swipe${p[14]}a${p[13]}:${v(32)}"
            else -> "?"
        }
    }
    private fun one(x: Float, y: Float) = listOf(Finger(0, x, y))
    private fun two(x: Float, y: Float) = listOf(Finger(0, x - 50, y), Finger(1, x + 50, y))

    @Test fun tapClicksAtTouchDownPoint() {
        f.process(ACTION_DOWN, one(500f, 250f), -1, 0)
        f.process(ACTION_MOVE, one(505f, 250f), -1, 10_000) // within slop
        f.process(ACTION_UP, one(505f, 250f), -1, 80_000)
        assertEquals(listOf("down@500,500", "up@500,500"), log())
        deferred.forEach { it() } // the long press timer is stale
        assertEquals(2, log().size)
    }

    @Test fun oneFingerMoveScrollsAndGlides() {
        f.process(ACTION_DOWN, one(500f, 100f), -1, 0)
        f.process(ACTION_MOVE, one(500f, 105f), -1, 5_000) // within slop: nothing yet
        f.process(ACTION_MOVE, one(500f, 150f), -1, 20_000)
        f.process(ACTION_MOVE, one(500f, 170f), -1, 30_000)
        f.process(ACTION_UP, one(500f, 170f), -1, 40_000)
        // 20 px per 10 ms = 2000 px/s, 4 heights of the 500 px area per second.
        assertEquals(listOf("scroll1:0,100", "scroll2:0,40", "scroll3:0,4000"), log())
        deferred.forEach { it() } // the long press timer is stale
        assertEquals(3, log().size)
    }

    @Test fun holdThenMoveDragsFromTouchDownPoint() {
        var held = 0
        f.onHold = { held++ }
        f.process(ACTION_DOWN, one(100f, 100f), -1, 0)
        f.process(ACTION_MOVE, one(104f, 100f), -1, 200_000) // within slop
        deferred.single()()
        assertEquals(1, held)
        assertEquals(Pair(100f, 100f), f.holdPoint)
        f.process(ACTION_MOVE, one(130f, 100f), -1, 600_000)
        f.process(ACTION_MOVE, one(200f, 100f), -1, 620_000)
        assertEquals(Pair(200f, 100f), f.holdPoint)
        f.process(ACTION_UP, one(200f, 100f), -1, 640_000)
        assertEquals(listOf("down@100,200", "drag@130,200", "drag@200,200", "up@200,200"), log())
        assertEquals(null, f.holdPoint)
    }

    @Test fun secondFingerSoonAfterAOneFingerScrollPinches() {
        f.process(ACTION_DOWN, one(435f, 250f), -1, 0)
        f.process(ACTION_MOVE, one(415f, 250f), -1, 40_000) // past slop: one-finger scroll
        f.process(ACTION_POINTER_DOWN, pair(480f, 250f, 65f), -1, 60_000)
        f.process(ACTION_MOVE, pair(480f, 250f, 100f), -1, 80_000)
        assertEquals(listOf("scroll1:-20,0", "scroll3:0,0", "pinch1:538"), log())
    }

    @Test fun secondFingerLateInAOneFingerScrollIsIgnored() {
        f.process(ACTION_DOWN, one(500f, 100f), -1, 0)
        f.process(ACTION_MOVE, one(500f, 150f), -1, 20_000)
        f.process(ACTION_POINTER_DOWN, listOf(Finger(0, 500f, 150f), Finger(1, 700f, 150f)), -1, 300_000)
        f.process(ACTION_MOVE, listOf(Finger(0, 500f, 160f), Finger(1, 700f, 400f)), -1, 310_000)
        f.process(ACTION_POINTER_UP, listOf(Finger(0, 500f, 160f), Finger(1, 700f, 400f)), 1, 320_000)
        f.process(ACTION_UP, one(500f, 160f), -1, 600_000)
        assertEquals(listOf("scroll1:0,100", "scroll2:0,20", "scroll3:0,0"), log())
    }

    @Test fun holdIsSecondaryClick() {
        f.process(ACTION_DOWN, one(500f, 250f), -1, 0)
        deferred.single()()
        f.process(ACTION_UP, one(500f, 250f), -1, 700_000)
        assertEquals(listOf("right@500,500"), log())
    }

    @Test fun twoFingerDragScrollsAndTwoFingerTapRightClicks() {
        f.process(ACTION_DOWN, one(450f, 250f), -1, 0)
        f.process(ACTION_POINTER_DOWN, two(500f, 250f), -1, 5_000)
        f.process(ACTION_MOVE, two(500f, 300f), -1, 20_000)
        f.process(ACTION_MOVE, two(500f, 320f), -1, 30_000)
        f.process(ACTION_POINTER_UP, two(500f, 320f), 1, 40_000)
        f.process(ACTION_UP, one(450f, 320f), -1, 50_000)
        // Released while moving 20 px per 10 ms: 2000 px/s, 4 heights of the 500 px area per second.
        assertEquals(listOf("scroll1:0,100", "scroll2:0,40", "scroll3:0,4000"), log())
        sent.clear()
        f.process(ACTION_DOWN, one(450f, 250f), -1, 1_000_000)
        f.process(ACTION_POINTER_DOWN, two(500f, 250f), -1, 1_010_000)
        f.process(ACTION_POINTER_UP, two(500f, 250f), 1, 1_100_000)
        f.process(ACTION_UP, one(450f, 250f), -1, 1_110_000)
        assertEquals(listOf("right@500,500"), log())
        deferred.forEach { it() }
        assertEquals(1, log().size)
    }

    @Test fun penTakesOverAndReleasesDrag() {
        f.process(ACTION_DOWN, one(100f, 100f), -1, 0)
        deferred.single()()
        f.process(ACTION_MOVE, one(150f, 100f), -1, 600_000)
        pen = true
        f.process(ACTION_MOVE, one(200f, 100f), -1, 620_000)
        f.process(ACTION_UP, one(200f, 100f), -1, 630_000)
        assertEquals(listOf("down@100,200", "drag@150,200", "cancel"), log())
        sent.clear()
        f.process(ACTION_DOWN, one(100f, 100f), -1, 640_000) // pen still near: ignored
        f.process(ACTION_UP, one(100f, 100f), -1, 650_000)
        assertEquals(emptyList<String>(), log())
    }

    @Test fun everyTouchStopsAGlide() {
        f.process(ACTION_DOWN, one(500f, 250f), -1, 0)
        assertEquals(listOf("scroll4:0,0"), all())
    }

    @Test fun restingBeforeLiftingDoesNotGlide() {
        f.process(ACTION_DOWN, one(450f, 250f), -1, 0)
        f.process(ACTION_POINTER_DOWN, two(500f, 250f), -1, 5_000)
        f.process(ACTION_MOVE, two(500f, 300f), -1, 20_000)
        f.process(ACTION_MOVE, two(500f, 320f), -1, 30_000)
        f.process(ACTION_UP, one(500f, 320f), -1, 200_000) // held still for 170 ms
        assertEquals("scroll3:0,0", log().last())
    }

    /** Fingers [x] ± [half] apart around ([x], [y]). */
    private fun pair(x: Float, y: Float, half: Float) = listOf(Finger(0, x - half, y), Finger(1, x + half, y))

    @Test fun spreadingFingersPinchesAndNeverScrolls() {
        // Recorded pinch: spacing 130 → 560 px while the midpoint moved 80 px.
        f.process(ACTION_DOWN, one(435f, 250f), -1, 0)
        f.process(ACTION_POINTER_DOWN, pair(500f, 250f, 65f), -1, 10_000)
        f.process(ACTION_MOVE, pair(505f, 252f, 90f), -1, 20_000) // spacing +50, midpoint 5: pinch
        f.process(ACTION_MOVE, pair(540f, 260f, 180f), -1, 40_000) // the midpoint moves too: still a pinch
        f.process(ACTION_POINTER_UP, pair(540f, 260f, 180f), 1, 50_000)
        f.process(ACTION_UP, one(360f, 260f), -1, 60_000)
        assertEquals(listOf("pinch1:385", "pinch2:1000", "pinch3:0"), log())
    }

    @Test fun flickWithLooseFingersScrollsAndNeverPinches() {
        // Recorded flick: midpoint 250 px, spacing 246 → 324 px.
        f.process(ACTION_DOWN, one(377f, 100f), -1, 0)
        f.process(ACTION_POINTER_DOWN, pair(500f, 100f, 123f), -1, 20_000)
        f.process(ACTION_MOVE, pair(500f, 150f, 130f), -1, 40_000) // midpoint 50, spacing +14: scroll
        f.process(ACTION_MOVE, pair(500f, 350f, 162f), -1, 120_000)
        f.process(ACTION_UP, one(338f, 350f), -1, 130_000)
        val got = log()
        assertEquals(listOf("scroll1:0,100", "scroll2:0,400"), got.dropLast(1))
        assert(got.last().startsWith("scroll3:0,")) { got }
    }

    private fun fingers(n: Int, x: Float, y: Float) = (0 until n).map { Finger(it, x + it * 60f, y) }

    @Test fun fourFingersSwipeOnOneAxis() {
        f.process(ACTION_DOWN, fingers(1, 300f, 250f), -1, 0)
        f.process(ACTION_POINTER_DOWN, fingers(2, 300f, 250f), -1, 5_000)
        f.process(ACTION_POINTER_DOWN, fingers(3, 300f, 250f), -1, 10_000)
        f.process(ACTION_POINTER_DOWN, fingers(4, 300f, 250f), -1, 15_000)
        f.process(ACTION_MOVE, fingers(4, 280f, 252f), -1, 25_000) // under 3 slops: nothing yet
        f.process(ACTION_MOVE, fingers(4, 250f, 260f), -1, 35_000) // left: horizontal
        f.process(ACTION_MOVE, fingers(4, 150f, 300f), -1, 45_000) // stays horizontal
        f.process(ACTION_POINTER_UP, fingers(4, 150f, 300f), 3, 50_000)
        f.process(ACTION_UP, fingers(1, 150f, 300f), -1, 70_000)
        // 100 px left per 10 ms = 10 widths of 1000 px per second.
        assertEquals(listOf("swipe1a1:-50", "swipe2a1:-100", "swipe3a1:-10000"), log())
    }

    @Test fun twoFingersBecomingFourEndTheScrollForASwipe() {
        f.process(ACTION_DOWN, fingers(1, 300f, 250f), -1, 0)
        f.process(ACTION_POINTER_DOWN, pair(330f, 250f, 30f), -1, 5_000)
        f.process(ACTION_MOVE, pair(330f, 300f, 30f), -1, 20_000)
        f.process(ACTION_POINTER_DOWN, fingers(3, 300f, 300f), -1, 30_000)
        f.process(ACTION_MOVE, fingers(3, 300f, 200f), -1, 40_000)
        assertEquals(listOf("scroll1:0,100", "scroll3:0,0", "swipe1a2:-200"), log())
    }
}
