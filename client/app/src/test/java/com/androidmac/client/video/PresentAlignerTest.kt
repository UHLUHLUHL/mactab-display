package com.androidmac.client.video

import com.androidmac.client.video.PresentAligner.Companion.DEFERRED
import com.androidmac.client.video.PresentAligner.Companion.MODE_OFF
import com.androidmac.client.video.PresentAligner.Companion.MODE_WAIT1
import com.androidmac.client.video.PresentAligner.Companion.MODE_WAIT2
import com.androidmac.client.video.PresentAligner.Companion.NATURAL
import com.androidmac.client.video.PresentAligner.Companion.NO_TIMELINE
import com.androidmac.client.video.PresentAligner.Companion.NO_VSYNC
import com.androidmac.client.video.PresentAligner.Companion.OFF
import com.androidmac.client.video.PresentAligner.Companion.REPLACED
import org.junit.Assert.assertEquals
import org.junit.Test

class PresentAlignerTest {
    private val ms = 1_000_000L
    /** Vsync seen at 0 with a period of 8 ms: timeline k presents at 20 + 8k ms, deadline 10 + 8k ms. */
    private fun aligner(timelines: Int = 5) = PresentAligner(8 * ms).apply {
        setTimelines(LongArray(timelines) { (20 + 8 * it) * ms }, LongArray(timelines) { (10 + 8 * it) * ms }, timelines, 0)
    }
    private fun PresentAligner.check(now: Long, mode: Int, branch: Int, release: Long, estimate: Long) {
        decide(now, mode)
        assertEquals("branch", branch, this.branch)
        assertEquals("release", release, releaseNs)
        assertEquals("estimate", estimate, estimatedPresentNs)
    }

    @Test fun offAlwaysReleasesNowAndStillEstimates() {
        val a = aligner()
        a.check(1 * ms, MODE_OFF, OFF, 1 * ms, 20 * ms)
        a.check(3 * ms, MODE_OFF, OFF, 3 * ms, 20 * ms) // same vsync: would overlap
        assertEquals(2L, a.branches.get(OFF))
    }

    @Test fun waitOneDefersACollisionThenReplacesTheWaitingFrame() {
        val a = aligner()
        assertEquals(8 * ms, a.periodNs)
        a.check(1 * ms, MODE_WAIT1, NATURAL, 1 * ms, 20 * ms)
        a.check(3 * ms, MODE_WAIT1, DEFERRED, 28 * ms, 28 * ms)
        a.check(5 * ms, MODE_WAIT1, REPLACED, 28 * ms, 28 * ms) // same target as the waiting frame
    }

    @Test fun waitTwoQueuesOneMoreVsyncBeforeReplacing() {
        val a = aligner()
        a.check(1 * ms, MODE_WAIT2, NATURAL, 1 * ms, 20 * ms)
        a.check(3 * ms, MODE_WAIT2, DEFERRED, 28 * ms, 28 * ms)
        a.check(5 * ms, MODE_WAIT2, DEFERRED, 36 * ms, 36 * ms) // 16 ms past natural: allowed
        a.check(6 * ms, MODE_WAIT2, REPLACED, 36 * ms, 36 * ms) // 44 would be 24 ms past natural
    }

    @Test fun aMissedDeadlineMovesTheNaturalVsync() {
        val a = aligner()
        a.check(9_500_000, MODE_WAIT1, NATURAL, 9_500_000, 28 * ms) // 10 ms deadline − 1 ms margin passed
    }

    @Test fun staleOrMissingTimelinesReleaseNow() {
        val a = aligner()
        a.check(17 * ms, MODE_WAIT1, NO_VSYNC, 17 * ms, -1)
        val one = aligner(timelines = 1)
        one.check(1 * ms, MODE_WAIT1, NATURAL, 1 * ms, 20 * ms)
        one.check(2 * ms, MODE_WAIT1, NO_TIMELINE, 2 * ms, 20 * ms) // collides, nothing later to give
        one.check(11 * ms, MODE_WAIT1, NO_TIMELINE, 11 * ms, -1) // the only deadline passed
    }
}
