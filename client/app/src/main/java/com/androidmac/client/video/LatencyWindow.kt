package com.androidmac.client.video

/** Latency samples (µs) collected between two [take] calls, summarized as p50/p95/max. */
class LatencyWindow(private val capacity: Int = 512) {
    data class Summary(val count: Int, val p50: Long, val p95: Long, val max: Long)
    private val samples = LongArray(capacity)
    private var n = 0
    private var seen = 0

    @Synchronized fun add(us: Long) {
        // Past capacity keep a uniform sample (reservoir) so a long second is still represented.
        seen++
        if (n < capacity) { samples[n++] = us; return }
        val j = (Math.random() * seen).toInt()
        if (j < capacity) samples[j] = us
    }

    /** The window's summary, or null if it was empty; starts a new window. */
    @Synchronized fun take(): Summary? {
        if (n == 0) return null
        val s = samples.copyOf(n).also { it.sort() }
        val count = seen
        n = 0; seen = 0
        fun at(q: Double) = s[minOf(s.size - 1, (q * (s.size - 1) + 0.5).toInt())]
        return Summary(count, at(0.5), at(0.95), s.last())
    }
}
