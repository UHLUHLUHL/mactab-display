package com.androidmac.client.video

/**
 * Chooses the `releaseOutputBuffer` timestamp for each decoded frame from the latest vsync frame
 * timelines (Choreographer `FrameData`: expected presentation time and deadline per timeline).
 * Pure logic, one thread (the decoder's); results are left in fields so the hot path allocates nothing.
 *
 * Frames released "now" that reach the same vsync are latched together and only the newer is shown.
 * Modes: [MODE_OFF] always releases now (the original behaviour); [MODE_WAIT1] gives a frame that would
 * collide the next vsync and lets a newer frame replace one that already waits (≤ 1 vsync added);
 * [MODE_WAIT2] queues the newer frame one vsync later instead, until its target would be more than two
 * periods past its natural one, and only then replaces.
 *
 * [estimatedPresentNs] is the expected presentation time of the timeline the frame should reach. It is
 * an estimate from Choreographer, not a measured present time: MediaCodec's render callback reports the
 * requested release timestamp unless the platform's render metrics flag is on.
 */
class PresentAligner(private val fallbackPeriodNs: Long) {
    private val present = LongArray(MAX_TIMELINES)
    private val deadline = LongArray(MAX_TIMELINES)
    private var count = 0
    private var vsyncAtNs = Long.MIN_VALUE / 4
    var periodNs = fallbackPeriodNs; private set
    private var lastTargetNs = -1L

    /** Results of the last [decide]. */
    var releaseNs = 0L; private set
    var estimatedPresentNs = -1L; private set
    var branch = OFF; private set
    /** Decisions per branch since creation, indexed by the branch constants. */
    val branches = java.util.concurrent.atomic.AtomicLongArray(BRANCHES)

    /** Copies one vsync's timelines (in order). [atNs] is when the callback ran. */
    fun setTimelines(presentNs: LongArray, deadlineNs: LongArray, n: Int, atNs: Long) {
        count = minOf(n, MAX_TIMELINES)
        for (i in 0 until count) { present[i] = presentNs[i]; deadline[i] = deadlineNs[i] }
        vsyncAtNs = atNs
        if (count >= 2 && present[1] > present[0]) periodNs = present[1] - present[0]
    }

    fun reset() { lastTargetNs = -1 }

    /** First timeline whose deadline [now] can still make and that presents after [after], or -1. */
    private fun presentFor(now: Long, after: Long = Long.MIN_VALUE): Long {
        for (i in 0 until count) if (deadline[i] > now + RELEASE_MARGIN_NS && present[i] > after) return present[i]
        return -1
    }

    fun decide(now: Long, mode: Int) {
        val half = periodNs / 2
        val fresh = count > 0 && now - vsyncAtNs <= periodNs * 2
        val natural = if (fresh) presentFor(now) else -1
        releaseNs = now
        when {
            mode == MODE_OFF -> { branch = OFF; estimatedPresentNs = natural; lastTargetNs = natural }
            !fresh -> { branch = NO_VSYNC; estimatedPresentNs = -1; lastTargetNs = -1 }
            natural < 0 -> { branch = NO_TIMELINE; estimatedPresentNs = -1; lastTargetNs = -1 }
            lastTargetNs < 0 || natural > lastTargetNs + half -> { branch = NATURAL; estimatedPresentNs = natural; lastTargetNs = natural }
            lastTargetNs > natural + half -> { // a frame already waits for lastTargetNs
                val next = if (mode == MODE_WAIT2) presentFor(now, lastTargetNs + half) else -1
                if (next >= 0 && next - natural <= periodNs * 2 + half) {
                    branch = DEFERRED; releaseNs = next; estimatedPresentNs = next; lastTargetNs = next
                } else { // the newer frame takes the waiting one's vsync; that one is dropped
                    branch = REPLACED; releaseNs = lastTargetNs; estimatedPresentNs = lastTargetNs
                }
            }
            else -> { // natural is the vsync the previous frame already took
                val next = presentFor(now, lastTargetNs + half)
                if (next < 0) { branch = NO_TIMELINE; estimatedPresentNs = natural; lastTargetNs = natural }
                else { branch = DEFERRED; releaseNs = next; estimatedPresentNs = next; lastTargetNs = next }
            }
        }
        branches.incrementAndGet(branch)
    }

    companion object {
        const val MODE_OFF = 0
        const val MODE_WAIT1 = 1
        const val MODE_WAIT2 = 2
        const val OFF = 0          // mode 0: released now
        const val NATURAL = 1      // released now, no collision
        const val DEFERRED = 2     // given a later vsync
        const val REPLACED = 3     // given the waiting frame's vsync
        const val NO_VSYNC = 4     // no or stale vsync data: released now
        const val NO_TIMELINE = 5  // no reachable later timeline: released now
        const val BRANCHES = 6
        val BRANCH_NAMES = arrayOf("off", "natural", "deferred", "replaced", "noVsync", "noTimeline")
        const val MAX_TIMELINES = 8
        const val RELEASE_MARGIN_NS = 1_000_000L // release → queued to SurfaceFlinger
    }
}

/**
 * Alignment mode for every decoder in the process, set from a debug broadcast (DisplayActivity).
 * While [cycling], the session's 1 s heartbeat advances 0 → 1 → 2 every [CYCLE_SECONDS] ticks, right
 * after it has read the counters, so each stats window belongs to one mode.
 */
object AlignControl {
    /** The mode outside cycling. 0 until a mode is shown to help. */
    @Volatile var fixed = PresentAligner.MODE_OFF
    @Volatile var cycling = false
    /** The mode decoders use now. */
    @Volatile var current = PresentAligner.MODE_OFF; private set
    const val CYCLE_SECONDS = 5
    private var ticks = 0

    /** Heartbeat thread, after the window was read: whether the mode changed for the next window. */
    @Synchronized fun tick(): Boolean {
        val before = current
        if (!cycling) { current = fixed; ticks = 0 }
        else if (++ticks >= CYCLE_SECONDS) { ticks = 0; current = (current + 1) % 3 }
        return current != before
    }
}
