package com.androidmac.client.service

import com.androidmac.client.service.KeyframeThrottle.Companion.ALREADY_PLANNED
import com.androidmac.client.service.KeyframeThrottle.Companion.SEND_NOW
import org.junit.Assert.*
import org.junit.Test

class KeyframeThrottleTest {
    private val t = KeyframeThrottle(200_000)

    @Test fun firstRequestAndRequestsAfterTheIntervalSendNow() {
        assertEquals(SEND_NOW, t.request(1_000_000))
        assertEquals(SEND_NOW, t.request(1_200_000))
        assertFalse(t.pending)
    }

    @Test fun requestInsideIntervalIsPlannedOnceForTheRemainingTime() {
        t.request(1_000_000)
        assertEquals(150_000L, t.request(1_050_000))
        assertTrue(t.pending)
        assertEquals(ALREADY_PLANNED, t.request(1_100_000)) // no second timer
        assertTrue(t.fire(1_200_000, stillNeeded = true))
        assertFalse(t.pending)
        // The planned send counts as the last one sent.
        assertEquals(100_000L, t.request(1_300_000))
    }

    @Test fun plannedSendIsDroppedWhenTheIdrArrived() {
        t.request(1_000_000)
        t.request(1_050_000)
        assertFalse(t.fire(1_200_000, stillNeeded = false))
        assertFalse(t.pending)
        assertEquals(SEND_NOW, t.request(1_210_000)) // nothing was sent at 1.2 s
    }

    @Test fun cancelAndADirectSendClearThePlan() {
        t.request(1_000_000); t.request(1_050_000)
        t.cancel()
        assertFalse(t.fire(1_200_000, stillNeeded = true))

        t.request(2_000_000); t.request(2_050_000)
        assertEquals(SEND_NOW, t.request(2_250_000)) // the timer was late; this request sends
        assertFalse(t.fire(2_251_000, stillNeeded = true)) // and the late timer does not repeat it
    }
}
