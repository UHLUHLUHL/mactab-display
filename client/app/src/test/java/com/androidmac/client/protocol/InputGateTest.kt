package com.androidmac.client.protocol

import com.androidmac.client.input.InputGate
import org.junit.Assert.*
import org.junit.Test

class InputGateTest {
    @Test fun tabletWaitsForMatchingActive() {
        val g = InputGate(); g.prepare(2, false); assertFalse(g.enabled)
        g.activate(1); assertFalse(g.enabled); g.activate(2); assertTrue(g.enabled)
    }
    @Test fun videoRequiresBothSignalsInEitherArrivalOrder() {
        val g = InputGate(); g.prepare(1, true); g.rendered(1); assertFalse(g.enabled)
        g.activate(1); assertTrue(g.enabled)
        g.prepare(2, true); g.activate(2); g.rendered(1); assertFalse(g.enabled)
        g.rendered(2); assertTrue(g.enabled); g.close(); assertFalse(g.enabled)
    }
    @Test fun targetAspectAndEncodedLetterboxMapToContentCorners() {
        val tablet = DisplayConfig(1, "tablet", 1512f, 982f)
        val r = tablet.inputRect(2960, 1848)
        assertEquals(1512f / 982f, r.width / r.height, 0.0001f)
        assertEquals(0f to 0f, r.normalize(r.x, r.y))
        assertEquals(1f to 1f, r.normalize(r.x + r.width, r.y + r.height))
        val video = DisplayConfig(2, "mirror", 100f, 100f, width = 200, height = 100, content = Rect(50f, 0f, 100f, 100f))
        val content = video.inputRect(1000, 1000)
        assertEquals(Rect(250f, 250f, 500f, 500f), content)
        assertEquals(0f to 1f, content.normalize(-100f, 5000f))
    }
}
