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
    private fun log(): List<String> = sent.map { p ->
        assertEquals(3, p[1].toInt()); assertEquals(40, p.size)
        val b = ByteBuffer.wrap(p)
        fun v(off: Int) = Math.round(b.getFloat(off) * 1000)
        when (p[12].toInt()) {
            1 -> "down@${v(24)},${v(28)}"; 2 -> "drag@${v(24)},${v(28)}"; 3 -> "up@${v(24)},${v(28)}"
            4 -> "right@${v(24)},${v(28)}"; 5 -> "scroll${p[14]}:${v(32)},${v(36)}"; 6 -> "cancel"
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
        assertEquals(2, sent.size)
    }

    @Test fun dragStartsAtTouchDownPoint() {
        f.process(ACTION_DOWN, one(100f, 100f), -1, 0)
        f.process(ACTION_MOVE, one(130f, 100f), -1, 10_000)
        f.process(ACTION_MOVE, one(200f, 100f), -1, 20_000)
        f.process(ACTION_UP, one(200f, 100f), -1, 30_000)
        assertEquals(listOf("down@100,200", "drag@130,200", "drag@200,200", "up@200,200"), log())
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
        assertEquals(listOf("scroll1:0,100", "scroll2:0,40", "scroll3:0,0"), log())
        sent.clear()
        f.process(ACTION_DOWN, one(450f, 250f), -1, 1_000_000)
        f.process(ACTION_POINTER_DOWN, two(500f, 250f), -1, 1_010_000)
        f.process(ACTION_POINTER_UP, two(500f, 250f), 1, 1_100_000)
        f.process(ACTION_UP, one(450f, 250f), -1, 1_110_000)
        assertEquals(listOf("right@500,500"), log())
        deferred.forEach { it() }
        assertEquals(1, sent.size)
    }

    @Test fun penTakesOverAndReleasesDrag() {
        f.process(ACTION_DOWN, one(100f, 100f), -1, 0)
        f.process(ACTION_MOVE, one(150f, 100f), -1, 10_000)
        pen = true
        f.process(ACTION_MOVE, one(200f, 100f), -1, 20_000)
        f.process(ACTION_UP, one(200f, 100f), -1, 30_000)
        assertEquals(listOf("down@100,200", "drag@150,200", "cancel"), log())
        sent.clear()
        f.process(ACTION_DOWN, one(100f, 100f), -1, 40_000) // pen still near: ignored
        f.process(ACTION_UP, one(100f, 100f), -1, 50_000)
        assertEquals(emptyList<String>(), log())
    }
}
