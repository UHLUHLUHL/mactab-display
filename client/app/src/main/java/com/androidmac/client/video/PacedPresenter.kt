package com.androidmac.client.video

/**
 * Follows the session's Mac − tablet clock offset without its jumps. The session's value is the
 * minimum-RTT sample of the last 30 s and can step by a few ms when a better sample arrives or an old
 * one ages out; pacing on it directly would move every target by that step. This value moves toward it
 * by at most [maxSlewUsPerS] per second of elapsed time, which still absorbs the slow drift between the
 * two clocks (tens of µs per second). A difference over [snapUs] (Mac restarted, clock reset) is taken at
 * once. One thread; no allocation.
 */
class OffsetFollower(private val maxSlewUsPerS: Long = 500, private val snapUs: Long = 50_000) {
    private var valueNs = 0L
    private var lastNs = 0L
    private var known = false

    fun reset() { known = false }

    /** Updates with the session's offset [rawUs] (µs, or null when unknown) at [nowNs]; the followed offset in µs. */
    fun follow(rawUs: Long?, nowNs: Long): Long? {
        if (rawUs == null) return if (known) valueNs / 1000 else null
        val rawNs = rawUs * 1000
        if (!known || kotlin.math.abs(rawNs - valueNs) > snapUs * 1000) {
            valueNs = rawNs; lastNs = nowNs; known = true
            return rawUs
        }
        val dt = (nowNs - lastNs).coerceIn(0, 1_000_000_000)
        lastNs = nowNs
        val step = maxSlewUsPerS * dt / 1_000_000 // µs/s × ns → ns
        valueNs += (rawNs - valueNs).coerceIn(-step, step)
        return valueNs / 1000
    }
}

/**
 * Capture-paced presentation: frame k is given the vsync nearest `capture(k) + L` (capture converted to
 * the tablet clock), so frames that arrive or decode unevenly are still shown at the Mac's even capture
 * cadence, at the cost of a fixed latency L.
 *
 * The releaseOutputBuffer timestamps it returns strictly increase by at least one vsync: two buffers due
 * on one vsync make SurfaceFlinger latch the newer and drop the older (what the earlier alignment modes
 * ran into when a frame given "now" followed one given a later vsync). A frame whose target falls on or
 * before the previous one's vsync is pushed to the next vsync; if that is more than one vsync after its
 * own target it is dropped instead ([DROPPED]: the stream is behind and will not catch up by waiting).
 * A target whose deadline has already passed gets the earliest vsync still reachable ([LATE]).
 *
 * Vsyncs come from Choreographer frame timelines; past the last timeline they are extrapolated by the
 * period. Pure logic, one thread (the decoder's); results are left in fields.
 */
class PacedPresenter(fallbackPeriodNs: Long) {
    private val present = LongArray(PresentAligner.MAX_TIMELINES)
    private val deadline = LongArray(PresentAligner.MAX_TIMELINES)
    private var count = 0
    private var vsyncAtNs = Long.MIN_VALUE / 4
    var periodNs = fallbackPeriodNs; private set
    private var lastDesiredNs = NONE

    /** Results of the last [decide]: the timestamp to release with (unused when [outcome] is [DROPPED]). */
    var releaseNs = 0L; private set
    var outcome = ON_TIME; private set
    /** Decisions per outcome since creation, indexed by the outcome constants. */
    val outcomes = java.util.concurrent.atomic.AtomicLongArray(OUTCOMES)

    fun setTimelines(presentNs: LongArray, deadlineNs: LongArray, n: Int, atNs: Long) {
        count = minOf(n, PresentAligner.MAX_TIMELINES)
        for (i in 0 until count) { present[i] = presentNs[i]; deadline[i] = deadlineNs[i] }
        vsyncAtNs = atNs
        if (count >= 2 && present[1] > present[0]) periodNs = present[1] - present[0]
    }

    fun reset() { lastDesiredNs = NONE }

    private fun presentAt(n: Int) = if (n < count) present[n] else present[count - 1] + (n - count + 1) * periodNs
    private fun deadlineAt(n: Int) = if (n < count) deadline[n] else deadline[count - 1] + (n - count + 1) * periodNs

    /** Index of the first vsync presenting at or after `t − half a period`: the one nearest [t]. */
    private fun indexFor(t: Long): Int {
        val from = t - periodNs / 2
        for (n in 0 until count) if (present[n] >= from) return n
        val beyond = from - present[count - 1]
        return count - 1 + ((beyond + periodNs - 1) / periodNs).toInt()
    }

    /**
     * [captureNs]: the frame's capture time on the tablet clock; [latencyNs]: L. [leadNs] > 0: a vsync is
     * reachable when it presents at least that long after [now]. 0: when its Choreographer deadline is still
     * ahead, which is meant for app drawing and is later than a decoded buffer needs: on the tablet a buffer
     * released "now" was shown 1.0–1.8 periods later (2026-11-14), while the deadline rule held paced
     * frames to about 34 ms after capture for every L from 25 to 33 ms.
     */
    fun decide(now: Long, captureNs: Long, latencyNs: Long, leadNs: Long = 0) {
        if (count == 0 || now - vsyncAtNs > STALE_NS) {
            // No vsync to pace on (first frame after a still screen): show now, but after the previous one.
            releaseNs = if (lastDesiredNs != NONE && lastDesiredNs + periodNs / 2 > now) lastDesiredNs + periodNs else now
            lastDesiredNs = releaseNs; outcome = NO_VSYNC; outcomes.incrementAndGet(outcome); return
        }
        var reachable = 0
        if (leadNs > 0) while (presentAt(reachable) < now + leadNs) reachable++
        else while (deadlineAt(reachable) <= now + PresentAligner.RELEASE_MARGIN_NS) reachable++
        val target = indexFor(captureNs + latencyNs)
        // By time, not index: a target before the first timeline also maps to index 0.
        val late = captureNs + latencyNs < presentAt(reachable) - periodNs / 2
        val own = maxOf(target, reachable)
        var n = own
        if (lastDesiredNs != NONE && presentAt(n) <= lastDesiredNs + periodNs / 2) n = indexFor(lastDesiredNs + periodNs)
        if (presentAt(n) - presentAt(own) > periodNs + periodNs / 2) {
            outcome = DROPPED // more than one vsync after its own: keep lastDesiredNs for the next frame
        } else {
            // Half a vsync before the target: SurfaceFlinger shows a buffer once desiredPresent <= its expected
            // present time, and the timeline's value sits within microseconds of SurfaceFlinger's own, so on
            // the exact value about half the frames slipped one vsync onto the next frame's and were dropped
            // (measured 2026-11-14: actual − desired was 0 or exactly 1 period, 50/50).
            releaseNs = presentAt(n) - periodNs / 2; lastDesiredNs = presentAt(n)
            outcome = if (late) LATE else ON_TIME
        }
        outcomes.incrementAndGet(outcome)
    }

    companion object {
        const val ON_TIME = 0
        const val LATE = 1     // target unreachable: earliest reachable vsync
        const val DROPPED = 2  // would be shown over one vsync after its target: released without rendering
        const val NO_VSYNC = 3 // no recent vsync: released now (kept after the previous frame)
        const val OUTCOMES = 4
        val OUTCOME_NAMES = arrayOf("onTime", "late", "pacedDrop", "noVsync")
        const val STALE_NS = 100_000_000L
        private const val NONE = Long.MIN_VALUE
    }
}
