package com.androidmac.client.video

import java.util.Locale

/**
 * How decoded frames are timed to the display, in one value, so a later user setting ("latency first" /
 * "smoothness first") maps onto exactly this: [IMMEDIATE] shows each frame as soon as it is decoded;
 * [paced] holds frames to `capture + L` for an even cadence ([PacedPresenter]). [align] keeps the older
 * vsync alignment modes (PresentAligner 1, 2) reachable for comparison.
 */
data class PresentPolicy(val align: Int = PresentAligner.MODE_OFF, val paceLatencyUs: Long = 0,
                         /** Paced: tenths of a 120 Hz period a release needs before its vsync; 0 = Choreographer deadline. */
                         val leadTenths: Int = 0) {
    val leadNs get() = leadTenths * 833_333L
    val paced get() = paceLatencyUs > 0
    /** For logs: `0`, `1`, `2`, or `pace16.7` (L in ms). */
    val label: String get() = if (!paced) align.toString()
        else String.format(Locale.US, "pace%.1f", paceLatencyUs / 1000.0) + if (leadTenths > 0) String.format(Locale.US, "/lead%.1f", leadTenths / 10.0) else ""
    /** For FrameRecorder rows: L in µs + lead tenths × 1 000 000 when paced, else the alignment mode (0–2). */
    val code: Long get() = if (paced) paceLatencyUs + leadTenths * 1_000_000L else align.toLong()

    companion object {
        val IMMEDIATE = PresentPolicy()
        /**
         * The "smooth" setting: L = 3.5 periods with the deadline rule. Playing a game at ~115 fps (2026-11-14,
         * home Wi-Fi) it dropped 0.0 % of frames and kept 96 % of intervals at one vsync, against 12.6 % and
         * 79 % for [IMMEDIATE], at 33.5/41.7 ms capture to shown (p50/p95) instead of 27.3/35.7.
         */
        val SMOOTH = paced(29_167)
        /** The policy for ClientSettings.presentMode. */
        fun forSetting(mode: String) = if (mode == "latency") IMMEDIATE else SMOOTH
        fun paced(latencyUs: Long, leadTenths: Int = 0) = PresentPolicy(PresentAligner.MODE_OFF, latencyUs, leadTenths)
        /**
         * The debug cycle: immediate, then L = 3 and 3.5 periods of 120 Hz, each with a lead of 1.0 and 1.2
         * periods. Immediate shows frames about 26 ms after capture (p50, measured 2026-11-14), so a shorter L
         * only made every frame late; with the deadline rule every L ended at about 34 ms.
         */
        val CYCLE = listOf(IMMEDIATE, paced(25_000, 10), paced(25_000, 12), paced(29_167, 10), paced(29_167, 12))
    }
}

/**
 * The present policy for every decoder in the process: from settings through [use] when a session starts,
 * or from a debug broadcast (DisplayActivity) through [fixed] and [cycling]. While [cycling], the session's 1 s heartbeat steps through
 * [PresentPolicy.CYCLE] every [CYCLE_SECONDS] ticks, right after it has read the counters, so each stats
 * window belongs to one policy.
 */
object AlignControl {
    @Volatile var fixed = PresentPolicy.SMOOTH
    @Volatile var cycling = false

    /** A session starts with the setting's policy, at once rather than at the next heartbeat. */
    @Synchronized fun use(p: PresentPolicy) { fixed = p; if (!cycling) { current = p; ticks = 0; index = 0 } }
    /** The policy decoders use now. */
    @Volatile var current = PresentPolicy.SMOOTH; private set
    const val CYCLE_SECONDS = 5
    private var ticks = 0
    private var index = 0

    /** Heartbeat thread, after the window was read: whether the policy changed for the next window. */
    @Synchronized fun tick(): Boolean {
        val before = current
        if (!cycling) { current = fixed; ticks = 0; index = 0 }
        else if (++ticks >= CYCLE_SECONDS) {
            ticks = 0; index = (index + 1) % PresentPolicy.CYCLE.size; current = PresentPolicy.CYCLE[index]
        }
        return current != before
    }
}
