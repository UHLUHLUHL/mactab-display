package com.androidmac.client.video

import org.junit.Assert.*
import org.junit.Test
import kotlin.random.Random

class PacedPresenterTest {
    private val period = 8_333_333L
    private val vsync0 = 1_000_000_000L // panel vsync phase

    /** Frame timelines Choreographer would give at the last vsync at or before [now]. */
    private fun feedVsync(p: PacedPresenter, now: Long) {
        val v = vsync0 + (now - vsync0) / period * period
        val present = LongArray(5) { v + (2 + it) * period }
        val deadline = LongArray(5) { present[it] - 6_000_000 }
        p.setTimelines(present, deadline, 5, v)
    }

    private class Result(val ts: List<Long>, val late: Int, val dropped: Int, val targets: List<Long>)

    /** Frames k with capture [capture](k) decoded at [output](k) (non-decreasing), paced with [latencyNs]. */
    private fun run(n: Int, latencyNs: Long, capture: (Int) -> Long, output: (Int) -> Long): Result {
        val p = PacedPresenter(period)
        val ts = ArrayList<Long>(); val targets = ArrayList<Long>(); var late = 0; var dropped = 0
        for (k in 0 until n) {
            val now = output(k)
            feedVsync(p, now)
            p.decide(now, capture(k), latencyNs)
            when (p.outcome) {
                PacedPresenter.DROPPED -> dropped++
                else -> { ts.add(p.releaseNs); targets.add(capture(k) + latencyNs); if (p.outcome == PacedPresenter.LATE) late++ }
            }
        }
        return Result(ts, late, dropped, targets)
    }

    private fun assertOnePerVsync(ts: List<Long>) {
        for (i in 1 until ts.size) {
            val d = ts[i] - ts[i - 1]
            assertTrue("release $i not after the previous vsync: $d", d * 2 > period)
            assertEquals("release $i not half a vsync before the grid", period - period / 2, Math.floorMod(ts[i] - vsync0, period))
        }
    }

    @Test fun evenCapturesWithJitteryArrivalGetOneVsyncEachInOrder() {
        val rnd = Random(3)
        val cap0 = 2_000_000_123L
        val out = LongArray(1200)
        for (k in out.indices) {
            val t = cap0 + k * period + 7_000_000 + rnd.nextLong(-6_000_000, 6_000_001)
            out[k] = if (k == 0) t else maxOf(t, out[k - 1] + 100_000)
        }
        val r = run(out.size, 25_000_000, { cap0 + it * period }, { out[it] })
        assertEquals(0, r.dropped); assertEquals(0, r.late)
        assertOnePerVsync(r.ts)
        // Every frame lands on the vsync nearest capture + L, and consecutive ones on consecutive vsyncs.
        for (i in r.ts.indices) assertTrue(kotlin.math.abs(r.ts[i] + (period - period / 2) - r.targets[i]) * 2 <= period) // ts is half a vsync early
        for (i in 1 until r.ts.size) assertEquals(period, r.ts[i] - r.ts[i - 1])
    }

    @Test fun macSlightlyFasterThanPanelDropsOnlyNowAndThen() {
        // 0.1 % faster captures: over 2400 frames the Mac makes ~2.4 frames more than the panel shows.
        val cap0 = 2_000_000_000L
        val macPeriod = period - period / 1000
        val r = run(2400, 20_833_000, { cap0 + it * macPeriod }, { cap0 + it * macPeriod + 8_000_000 })
        assertOnePerVsync(r.ts)
        assertTrue("dropped ${r.dropped}", r.dropped in 1..3)
        assertEquals(0, r.late)
    }

    @Test fun stallThenBurstStaysMonotonicAndDropsWhatCannotCatchUp() {
        val cap0 = 2_000_000_000L
        // Frames 10..15 are held by a 50 ms stall, then come out together.
        val out = { k: Int -> if (k in 10..15) cap0 + 15 * period + 8_000_000 + (k - 10) * 50_000L else cap0 + k * period + 8_000_000 }
        val r = run(40, 16_667_000, { cap0 + it * period }, out)
        assertOnePerVsync(r.ts)
        assertTrue("late ${r.late}", r.late > 0)
        assertTrue("dropped ${r.dropped}", r.dropped > 0)
        assertEquals(40, r.ts.size + r.dropped)
    }

    @Test fun withoutRecentVsyncReleasesNowButAfterThePreviousFrame() {
        val p = PacedPresenter(period)
        p.decide(5_000_000_000L, 4_990_000_000L, 20_000_000)
        assertEquals(PacedPresenter.NO_VSYNC, p.outcome); assertEquals(5_000_000_000L, p.releaseNs)
        p.decide(5_000_001_000L, 4_991_000_000L, 20_000_000)
        assertEquals(5_000_000_000L + period, p.releaseNs)
    }

    @Test fun offsetFollowerLimitsStepsFollowsDriftAndSnapsOnLargeJumps() {
        val f = OffsetFollower(maxSlewUsPerS = 500, snapUs = 50_000)
        assertNull(f.follow(null, 0))
        assertEquals(1_000_000L, f.follow(1_000_000, 0))
        // A 2.5 ms step in the raw offset: followed at 0.5 ms per second.
        var t = 0L; var v = 0L
        for (i in 1..120) { t += 8_333_333; v = f.follow(1_002_500, t)!! }
        assertTrue("after 1 s: $v", v in 1_000_490..1_000_510)
        for (i in 1..600) { t += 8_333_333; v = f.follow(1_002_500, t)!! }
        assertEquals(1_002_500L, v)
        // 20 µs/s drift is followed without lag building up.
        for (i in 1..1200) { t += 8_333_333; v = f.follow(1_002_500 + t / 50_000_000 - 120, t)!! }
        assertTrue(kotlin.math.abs(v - (1_002_500 + t / 50_000_000 - 120)) <= 5)
        assertEquals(9_000_000L, f.follow(9_000_000, t + 1))
    }

    @Test fun leadReachesAVsyncTheDeadlineRuleCalledTooLate() {
        // The tablet's timelines: deadlines 2.5 periods before present. A frame decoded at now with its target
        // 1.3 periods ahead is late by the deadline rule but on time with a 1.0 period lead.
        val v = vsync0 + 100 * period
        val now = v + 1_000_000
        val present = LongArray(5) { v + (2 + it) * period }
        val deadline = LongArray(5) { present[it] - period * 5 / 2 }
        val target = v + 2 * period
        fun decide(lead: Long) = PacedPresenter(period).apply { setTimelines(present, deadline, 5, v); decide(now, target - 25_000_000, 25_000_000, lead) }
        assertEquals(PacedPresenter.LATE, decide(0).outcome)
        val led = decide(period)
        assertEquals(PacedPresenter.ON_TIME, led.outcome)
        assertEquals(target - period / 2, led.releaseNs)
        assertTrue(led.releaseNs > now)
    }

    @Test fun cycleStepsThroughImmediateAndThreeLatencies() {
        AlignControl.cycling = false; AlignControl.fixed = PresentPolicy.IMMEDIATE; AlignControl.tick()
        AlignControl.cycling = true
        val labels = (1..4).map {
            repeat(AlignControl.CYCLE_SECONDS - 1) { assertFalse(AlignControl.tick()) }
            assertTrue(AlignControl.tick()); AlignControl.current.label
        }
        assertEquals(listOf("pace25.0/lead1.0", "pace25.0/lead1.2", "pace29.2/lead1.0", "pace29.2/lead1.2", "0"), labels.let {
            labels + run { repeat(AlignControl.CYCLE_SECONDS - 1) { AlignControl.tick() }; AlignControl.tick(); AlignControl.current.label } })
        assertEquals(12_029_167L, PresentPolicy.CYCLE[4].code)
        assertEquals(10 * 833_333L, PresentPolicy.CYCLE[1].leadNs)
        AlignControl.cycling = false; AlignControl.fixed = PresentPolicy.paced(20_800); AlignControl.tick()
        assertEquals("pace20.8", AlignControl.current.label)
        AlignControl.fixed = PresentPolicy.IMMEDIATE; AlignControl.tick()
    }
}
