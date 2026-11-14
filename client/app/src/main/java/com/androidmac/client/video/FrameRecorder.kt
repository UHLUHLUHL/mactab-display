package com.androidmac.client.video

/**
 * Per-frame timing for offline analysis against SurfaceFlinger `--latency` (debug only, off by default).
 * One writer (the decoder thread, one row per released frame: array stores only) and one reader (the
 * session heartbeat, once a second), so the hot path neither allocates nor locks; a volatile row count
 * publishes the row.
 *
 * Every time except `captureUs` is tablet CLOCK_MONOTONIC in ns (System.nanoTime; UptimeClock values are
 * the same clock in µs and are stored ×1000). `captureUs` is the Mac clock in µs as sent.
 *
 * Output, tag `MacTabFrames`, one `H` line then `F` lines of up to [PER_LINE] frames; `seq` counts every
 * line in the process, so a gap means logcat lost lines:
 *   H seq=<n> base=<ns> off=<Mac − tablet µs | ?> unc=<µs | ?> frames=<n> lost=<rows overwritten unread>
 *   F seq=<n> <frame>;<frame>;…
 *   frame = id,cap,first,last,ready,queued,input,output,release,size,idr,mode,act
 *   mode = PresentPolicy.code (0–2 alignment mode, or the pacing L in µs); act = 0, 1 late, 2 paced drop
 *   (a paced drop has an empty release: the buffer was released without rendering).
 * Times are µs relative to `base` (the first rendered frame's release ns): cap is the capture converted to the
 * tablet clock (mac − off), empty when the offset is unknown; an empty field was not recorded.
 */
class FrameRecorder(private val capacity: Int = 1024) {
    private val id = LongArray(capacity)
    private val capUs = LongArray(capacity)
    private val firstNs = LongArray(capacity)
    private val lastNs = LongArray(capacity)
    private val readyNs = LongArray(capacity)
    private val queuedNs = LongArray(capacity)
    private val inputNs = LongArray(capacity)
    private val outputNs = LongArray(capacity)
    private val releaseNs = LongArray(capacity)
    private val size = IntArray(capacity)
    private val idr = BooleanArray(capacity)
    private val mode = LongArray(capacity)
    private val act = ByteArray(capacity)
    @Volatile private var written = 0L
    private var exported = 0L

    /** Writer thread. */
    fun record(frameId: Long, captureUs: Long, first: Long, last: Long, ready: Long, queued: Long,
               input: Long, output: Long, release: Long, bytes: Int, keyframe: Boolean, policy: Long = 0, action: Int = ACT_NONE) {
        val n = written
        val i = (n % capacity).toInt()
        id[i] = frameId; capUs[i] = captureUs; firstNs[i] = first; lastNs[i] = last; readyNs[i] = ready
        queuedNs[i] = queued; inputNs[i] = input; outputNs[i] = output; releaseNs[i] = release
        size[i] = bytes; idr[i] = keyframe; mode[i] = policy; act[i] = action.toByte()
        written = n + 1
    }

    /** Reader thread: forget unread rows (recording was off). */
    fun skip() { exported = written }

    /** Reader thread: emits the rows written since the previous call. */
    fun drain(offsetUs: Long?, uncertaintyUs: Long?, emit: (String) -> Unit) {
        val end = written
        var start = exported
        var lost = 0L
        if (end - start > capacity - PER_LINE) { lost = end - start - (capacity - PER_LINE); start = end - (capacity - PER_LINE) }
        exported = end
        if (start >= end) return
        var base = 0L
        for (k in start until end) { val i = (k % capacity).toInt(); base = if (releaseNs[i] != 0L) releaseNs[i] else outputNs[i]; if (base != 0L) break }
        emit("H seq=${nextSeq()} base=$base off=${offsetUs ?: "?"} unc=${uncertaintyUs ?: "?"} frames=${end - start} lost=$lost")
        val line = StringBuilder(PER_LINE * 80)
        var k = start
        while (k < end) {
            line.setLength(0)
            line.append("F seq=").append(nextSeq()).append(' ')
            val stop = minOf(end, k + PER_LINE)
            while (k < stop) {
                val i = (k % capacity).toInt()
                if (line.last() != ' ') line.append(';')
                line.append(id[i]).append(',')
                if (offsetUs != null) line.append(((capUs[i] - offsetUs) * 1000 - base) / 1000)
                for (t in longArrayOf(firstNs[i], lastNs[i], readyNs[i], queuedNs[i], inputNs[i], outputNs[i], releaseNs[i])) {
                    line.append(',')
                    if (t != 0L) line.append((t - base) / 1000)
                }
                line.append(',').append(size[i]).append(',').append(if (idr[i]) 1 else 0)
                line.append(',').append(mode[i]).append(',').append(act[i].toInt())
                k++
            }
            emit(line.toString())
        }
    }

    companion object {
        /** Set from the debug broadcast (DebugAlign `--es frames on|off`). */
        @Volatile var enabled = false
        const val PER_LINE = 16
        const val ACT_NONE = 0
        const val ACT_LATE = 1
        const val ACT_PACED_DROP = 2
        private var seq = 0L
        @Synchronized private fun nextSeq() = seq++
    }
}
