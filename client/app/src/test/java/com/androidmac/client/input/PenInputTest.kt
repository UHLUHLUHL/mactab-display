package com.androidmac.client.input

import android.view.MotionEvent
import org.junit.Assert.assertEquals
import org.junit.Test

class PenInputTest {
    private val sent = ArrayList<ByteArray>()
    private val deferred = ArrayList<() -> Unit>()
    private var ended = 0
    private val pen = PenInput({ sent.add(it) }, { ended++ }, { _, f -> deferred.add(f) }).apply {
        sessionId = 7; configId = 1; enabled = true
    }

    private fun frame(action: Int, buttons: Int = 0, pressure: Float = 0.5f) =
        PenFrame(action, emptyList(), RawPoint(0.5f, 0.5f, pressure, Float.NaN, Float.NaN, 1000), false, buttons)

    /** "in", "down", "samples", ... for each packet, in send order. */
    private fun kinds(): List<String> = sent.map {
        when (it[1].toInt()) {
            1 -> "samples"
            2 -> listOf("", "in", "down", "up", "cancel", "out", "buttons")[it[12].toInt()]
            4 -> "reset"
            else -> "type${it[1]}"
        }
    }
    private fun buttonsOf(packet: ByteArray) = packet[20 + 37].toInt()

    @Test fun hoverExitBeforeDownKeepsProximity() {
        pen.process(frame(MotionEvent.ACTION_HOVER_ENTER))
        pen.process(frame(MotionEvent.ACTION_HOVER_MOVE))
        pen.process(frame(MotionEvent.ACTION_HOVER_EXIT)) // Android sends this right before every down
        pen.process(frame(MotionEvent.ACTION_DOWN))
        deferred.forEach { it() } // the grace period ends after the down
        assertEquals(listOf("in", "samples", "down"), kinds())
    }

    @Test fun hoverExitWithoutDownLeavesProximity() {
        pen.process(frame(MotionEvent.ACTION_HOVER_ENTER))
        pen.process(frame(MotionEvent.ACTION_HOVER_EXIT))
        assertEquals(listOf("in"), kinds())
        deferred.forEach { it() }
        assertEquals(listOf("in", "out"), kinds())
        assertEquals(2L, pen.lastStateSeq)
    }

    @Test fun strokeEndsWithUp() {
        pen.process(frame(MotionEvent.ACTION_DOWN))
        pen.process(frame(MotionEvent.ACTION_MOVE))
        pen.process(frame(MotionEvent.ACTION_UP))
        assertEquals(listOf("in", "down", "samples", "up"), kinds())
        assertEquals(1, ended)
    }

    @Test fun pauseReleasesButtonAndProximity() {
        pen.process(frame(MotionEvent.ACTION_HOVER_ENTER, buttons = 1))
        pen.process(frame(MotionEvent.ACTION_HOVER_MOVE, buttons = 1))
        pen.pause() // config switch: the Mac must not keep the side button pressed
        assertEquals(listOf("in", "buttons", "samples", "out"), kinds())
        assertEquals(0, buttonsOf(sent.last()))
        assertEquals(3L, pen.lastStateSeq) // ready reports the proximity out too

        // Button released during the switch; the next config starts clean.
        pen.configId = 2; pen.enabled = true; sent.clear()
        pen.process(frame(MotionEvent.ACTION_HOVER_MOVE, buttons = 0))
        assertEquals(listOf("in", "samples"), kinds())
        assertEquals(0, buttonsOf(sent.first()))
    }

    @Test fun pauseCancelsPendingExit() {
        pen.process(frame(MotionEvent.ACTION_HOVER_ENTER))
        pen.process(frame(MotionEvent.ACTION_HOVER_EXIT))
        pen.pause()
        pen.enabled = true
        deferred.forEach { it() }
        assertEquals(listOf("in", "out"), kinds())
    }

    @Test fun disabledInputSendsNothing() {
        pen.enabled = false
        pen.process(frame(MotionEvent.ACTION_DOWN))
        pen.pause()
        assertEquals(emptyList<String>(), kinds())
    }

    @Test fun proximityWithoutExitGoesStale() {
        // An injected (or exit-less) tap: down and up at t=1 ms, no hover exit afterwards.
        pen.process(frame(MotionEvent.ACTION_DOWN))
        assertEquals(true, pen.nearAt(1_000))
        pen.process(frame(MotionEvent.ACTION_UP))
        assertEquals(true, pen.nearAt(1_000 + PenInput.NEAR_STALE_US - 1))
        assertEquals(false, pen.nearAt(1_000 + PenInput.NEAR_STALE_US))
    }
}
