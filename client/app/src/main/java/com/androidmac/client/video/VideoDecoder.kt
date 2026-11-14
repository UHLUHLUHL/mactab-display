package com.androidmac.client.video

import android.media.MediaCodec
import android.media.MediaFormat
import android.os.Handler
import android.os.HandlerThread
import android.os.Process
import android.view.Surface
import com.androidmac.client.protocol.DisplayConfig
import kotlinx.coroutines.CompletableDeferred
import java.io.ByteArrayOutputStream
import java.util.concurrent.atomic.AtomicInteger

/** Complete access units only. All codec calls run on the codec thread. */
class VideoDecoder(
    private val config: DisplayConfig, private val surface: Surface,
    private val onRendered: () -> Unit, private val onRecovery: (String) -> Unit,
    private val onFailure: (Throwable) -> Unit
) {
    // Display-class priority: a frame waiting on this thread waits in front of the panel.
    private val thread = HandlerThread("MacTab-decoder", Process.THREAD_PRIORITY_DISPLAY).apply { start() }
    private val handler = Handler(thread.looper)
    private var codec: MediaCodec? = null
    private val buffers = ArrayDeque<Int>()
    private data class Entry(val bytes: ByteArray, val pts: Long, val flags: Int, val queuedNs: Long = System.nanoTime())
    private val queue = ArrayDeque<Entry>()
    private val pendingPosts = AtomicInteger()
    @Volatile private var closed = false
    @Volatile var queueDepth = 0; private set
    @Volatile var decodedFrames = 0L; private set
    @Volatile var renderedFrames = 0L; private set
    /** Low-latency option set the running codec accepted ([CodecCatalog.tierName]). */
    @Volatile var lowLatencySet = ""; private set
    /** Mac clock − tablet uptime clock in µs, once the session has estimated it. */
    @Volatile var clockOffsetUs: Long? = null

    // Per-stage latency (µs), each summarized and reset by its reader once a second.
    /** Frame queued for the codec → decoder output (the original `decodeP50Us`). */
    val decodeLatency = LatencyWindow()
    /** Frame queued → written to a codec input buffer: waiting for a free input buffer. */
    val inputWait = LatencyWindow()
    /** Input buffer queued → output callback: the codec itself. */
    val codecLatency = LatencyWindow()
    /** Output callback → shown on the panel (`OnFrameRenderedListener` render time). */
    val renderLatency = LatencyWindow()
    /** Between consecutive frames shown on the panel. */
    val displayInterval = LatencyWindow()
    /** Mac capture → shown on the panel, on the Mac clock (needs [clockOffsetUs]). */
    val captureToDisplay = LatencyWindow()
    /** Display gaps over 1.5 frame periods while the Mac's captures came in time: tablet-side stutters. */
    @Volatile var stutters = 0L; private set

    // Timing per submitted frame in a fixed ring (no per-frame allocation), handler thread only.
    // Looked up by presentation time, newest first.
    private val ringPts = LongArray(RING) { Long.MIN_VALUE }
    private val ringCaptureUs = LongArray(RING)
    private val ringQueuedNs = LongArray(RING)
    private val ringInputNs = LongArray(RING)
    private val ringOutputNs = LongArray(RING)
    private val ringEstimateNs = LongArray(RING) // estimated present time, -1 unknown
    // For FrameRecorder only (debug): arrival times (ns, CLOCK_MONOTONIC), id, size, keyframe.
    private val ringFrameId = LongArray(RING)
    private val ringFirstNs = LongArray(RING)
    private val ringLastNs = LongArray(RING)
    private val ringReadyNs = LongArray(RING)
    private val ringBytes = IntArray(RING)
    private val ringIdr = BooleanArray(RING)
    /** Per-frame timing rows while [FrameRecorder.enabled]; drained by the session once a second. */
    val frames = FrameRecorder()
    private var ringNext = 0
    private var lastShownNs = 0L
    private var lastShownCaptureUs = 0L
    private val periodNs = 1_000_000_000L / maxOf(1, config.fps)

    private var needsIdr = true
    private var csdSent = false
    private var lastPts = 0L
    private var recoveryPosted = false
    /** Index into [CodecCatalog.tiers]; a refused set is not tried again after a restart. */
    private var tierIndex = 0
    private val stopped = CompletableDeferred<Unit>()

    suspend fun start() {
        val ready = CompletableDeferred<Unit>()
        handler.post { try { createCodec(); ready.complete(Unit) } catch (t: Exception) { ready.completeExceptionally(t) } }
        ready.await()
    }
    private fun slot(pts: Long): Int {
        for (k in 1..RING) {
            val i = (ringNext - k) and RING_MASK
            if (ringPts[i] == pts) return i
        }
        return -1
    }
    private val callback = object : MediaCodec.Callback() {
        override fun onInputBufferAvailable(c: MediaCodec, index: Int) {
            if (closed || c !== codec) return
            buffers.add(index); feed()
        }
        override fun onOutputBufferAvailable(c: MediaCodec, index: Int, info: MediaCodec.BufferInfo) {
            if (closed || c !== codec) return
            runCatching {
                val render = info.flags and MediaCodec.BUFFER_FLAG_CODEC_CONFIG == 0 && info.size > 0
                if (render) {
                    decodedFrames++
                    val now = System.nanoTime()
                    val s = slot(info.presentationTimeUs)
                    if (s >= 0) {
                        decodeLatency.add((now - ringQueuedNs[s]) / 1000)
                        val input = ringInputNs[s]
                        if (input > 0) { inputWait.add((input - ringQueuedNs[s]) / 1000); codecLatency.add((now - input) / 1000) }
                        ringOutputNs[s] = now
                    }
                }
                val ts = if (render) release(info.presentationTimeUs) else DROP
                if (ts != DROP) c.releaseOutputBuffer(index, ts) else c.releaseOutputBuffer(index, false)
            }.onFailure(onFailure)
        }
        override fun onOutputFormatChanged(c: MediaCodec, format: MediaFormat) = Unit
        override fun onError(c: MediaCodec, e: MediaCodec.CodecException) { if (!closed && c === codec) onFailure(e) }
    }
    // --- Present-time alignment and estimated present time (handler thread only; Choreographer runs on
    // this same looper, so the vsync data needs no locking). Vsync is followed in every mode while frames
    // flow, because the estimated present time feeds the stats too.
    private val aligner = PresentAligner(periodNs)
    private val tlPresent = LongArray(PresentAligner.MAX_TIMELINES)
    private val tlDeadline = LongArray(PresentAligner.MAX_TIMELINES)
    private var vsyncRunning = false
    private var lastOutputNs = 0L
    private var prevEstimateNs = -1L
    private var choreographer: android.view.Choreographer? = null
    private val vsync = object : android.view.Choreographer.VsyncCallback {
        override fun onVsync(data: android.view.Choreographer.FrameData) {
            if (closed) { vsyncRunning = false; return }
            val tl = data.frameTimelines
            val n = minOf(tl.size, PresentAligner.MAX_TIMELINES)
            for (i in 0 until n) { tlPresent[i] = tl[i].expectedPresentationTimeNanos; tlDeadline[i] = tl[i].deadlineNanos }
            val now = System.nanoTime()
            aligner.setTimelines(tlPresent, tlDeadline, n, now)
            pacer.setTimelines(tlPresent, tlDeadline, n, now)
            // Only while frames flow; a still screen should not wake this thread 120 times a second.
            if (now - lastOutputNs < VSYNC_IDLE_NS) choreographer?.postVsyncCallback(this) else vsyncRunning = false
        }
    }
    /** Decisions per [PresentAligner] branch since this decoder started. */
    val alignBranches get() = aligner.branches
    /** Consecutive frames whose estimated present fell on the same vsync: the older one is not shown. */
    @Volatile var predictedOverlaps = 0L; private set

    // Capture-paced presentation (PresentPolicy.paced); the offset is followed every frame in every
    // policy so a switch to pacing starts from a settled value.
    private val pacer = PacedPresenter(periodNs)
    private val offset = OffsetFollower()
    /** Decisions per [PacedPresenter] outcome since this decoder started. */
    val paceOutcomes get() = pacer.outcomes

    /** The releaseOutputBuffer timestamp for the frame with [pts] under [AlignControl.current], or [DROP]. */
    private fun release(pts: Long): Long {
        val now = System.nanoTime()
        lastOutputNs = now
        if (!vsyncRunning) {
            val ch = choreographer ?: android.view.Choreographer.getInstance().also { choreographer = it }
            vsyncRunning = true; ch.postVsyncCallback(vsync)
        }
        val policy = AlignControl.current
        val s = slot(pts)
        val off = offset.follow(clockOffsetUs, now)
        val ts: Long; val est: Long; var act = FrameRecorder.ACT_NONE
        if (policy.paced && off != null && s >= 0) {
            pacer.decide(now, (ringCaptureUs[s] - off) * 1000, policy.paceLatencyUs * 1000, policy.leadNs)
            when (pacer.outcome) {
                PacedPresenter.DROPPED -> { ts = DROP; est = -1; act = FrameRecorder.ACT_PACED_DROP }
                else -> { ts = pacer.releaseNs; est = ts; if (pacer.outcome == PacedPresenter.LATE) act = FrameRecorder.ACT_LATE }
            }
        } else {
            // Pacing needs the capture on the tablet clock; without the offset it behaves as immediate.
            pacer.reset()
            aligner.decide(now, if (policy.paced) PresentAligner.MODE_OFF else policy.align)
            ts = aligner.releaseNs; est = aligner.estimatedPresentNs
        }
        if (est >= 0 && prevEstimateNs >= 0 && kotlin.math.abs(est - prevEstimateNs) * 2 < aligner.periodNs) predictedOverlaps++
        if (ts != DROP) prevEstimateNs = est
        if (s >= 0) ringEstimateNs[s] = est
        if (s >= 0 && FrameRecorder.enabled) frames.record(ringFrameId[s], ringCaptureUs[s], ringFirstNs[s], ringLastNs[s],
            ringReadyNs[s], ringQueuedNs[s], ringInputNs[s], ringOutputNs[s], if (ts == DROP) 0 else ts, ringBytes[s], ringIdr[s],
            policy.code, act)
        return ts
    }

    /** Render callbacks within a quarter period of the previous one (left out of [renderedFrames]). */
    @Volatile var overlappedFrames = 0L; private set
    /** Display intervals by band: ≈1 period at 120 Hz (< 12.5 ms), ≈16.7 ms (< 25), ≈33 ms (< 41.7), longer. */
    @Volatile var interval8 = 0L; private set
    @Volatile var interval16 = 0L; private set
    @Volatile var interval33 = 0L; private set
    @Volatile var intervalLonger = 0L; private set

    /** Output callback → MediaCodec render callback time (tells which render-time source the device uses). */
    val renderCallback = LatencyWindow()
    private var lastCallbackNs = 0L

    /**
     * Codec2 reports the timestamp given to releaseOutputBuffer as the render time, right when the buffer is
     * queued, unless the server flag `media_native/render_metrics_enabled` is on (then the present fence,
     * ~100 ms later; AOSP CCodecBufferChannel::renderOutputBuffer). That made `render` ~0 for frames released
     * "now" and `capture→shown` capture → release. The shown time used here is therefore the Choreographer
     * estimate kept per frame (an estimate, not a measured present); [renderCallback] keeps the callback's
     * own time.
     */
    private val rendered = MediaCodec.OnFrameRenderedListener { c, pts, nanoTime ->
        if (closed || c !== codec) return@OnFrameRenderedListener
        val period = aligner.periodNs
        val tooClose = lastCallbackNs > 0 && (nanoTime - lastCallbackNs) * 4 < period
        lastCallbackNs = nanoTime
        if (tooClose) { overlappedFrames++; return@OnFrameRenderedListener }
        renderedFrames++
        val s = slot(pts)
        if (s >= 0) {
            val out = ringOutputNs[s]
            if (out > 0) renderCallback.add((nanoTime - out) / 1000)
            val shown = ringEstimateNs[s]
            if (shown > 0) {
                if (out > 0) renderLatency.add((shown - out) / 1000)
                // CLOCK_MONOTONIC like UptimeClock, so the session's clock offset applies.
                clockOffsetUs?.let { captureToDisplay.add(shown / 1000 + it - ringCaptureUs[s]) }
                val newVsync = lastShownNs <= 0 || (shown - lastShownNs) * 4 >= period
                if (lastShownNs > 0 && newVsync) {
                    val gap = shown - lastShownNs
                    displayInterval.add(gap / 1000)
                    when {
                        gap < 12_500_000L -> interval8++
                        gap < 25_000_000L -> interval16++
                        gap < 41_700_000L -> interval33++
                        else -> intervalLonger++
                    }
                    // A still Mac screen sends no frames; only a gap the source did not have counts as a stutter.
                    val sourceGapNs = (ringCaptureUs[s] - lastShownCaptureUs) * 1000
                    if (gap * 2 > period * 3 && sourceGapNs * 2 <= period * 3) stutters++
                }
                if (newVsync) { lastShownNs = shown; lastShownCaptureUs = ringCaptureUs[s] }
            }
        }
        onRendered()
    }
    private fun createCodec() {
        val info = CodecCatalog.choose(config)
        val tiers = CodecCatalog.tiers(info)
        var refused: Exception? = null
        while (tierIndex < tiers.size) {
            val tier = tiers[tierIndex]
            val mc = MediaCodec.createByCodecName(info.name)
            try {
                codec = mc
                mc.setCallback(callback, handler)
                mc.setOnFrameRenderedListener(rendered, handler)
                mc.configure(CodecCatalog.format(config, info, tier), surface, null, 0)
                mc.start()
                lowLatencySet = CodecCatalog.tierName(tier)
                android.util.Log.i("MacTab", "decoder ${info.name} for ${config.codec} ${config.width}×${config.height}@${config.fps}, low-latency set $lowLatencySet")
                return
            } catch (e: Exception) {
                codec = null; runCatching { mc.release() }
                android.util.Log.w("MacTab", "decoder ${info.name} refused low-latency set ${CodecCatalog.tierName(tier)}: $e")
                refused = e; tierIndex++
            }
        }
        tierIndex = tiers.lastIndex // a later restart tries the plainest set again
        throw checkNotNull(refused)
    }
    fun submit(frame: EncodedFrame) {
        if (closed) return
        // The assembler releases up to its whole window (16 frames) at once after a late frame, so
        // only a count beyond that means this thread is stalled rather than handed a burst.
        if (pendingPosts.incrementAndGet() > MAX_PENDING_POSTS) {
            pendingPosts.decrementAndGet()
            synchronized(this) {
                if (!recoveryPosted) { recoveryPosted = true; handler.post { restart("decoder_backlog"); synchronized(this) { recoveryPosted = false } } }
            }
            return
        }
        handler.post {
            pendingPosts.decrementAndGet()
            if (!closed) runCatching { enqueue(frame) }.onFailure(onFailure)
        }
    }
    private fun enqueue(frame: EncodedFrame) {
        // Age, not length: a burst may briefly wait for input buffers; only a codec that keeps
        // falling behind makes the oldest frame old.
        queue.firstOrNull { it.flags == 0 }?.let { if (System.nanoTime() - it.queuedNs > MAX_QUEUE_AGE_NS) { restart("decoder_queue"); return } }
        if (needsIdr && frame.frameType != 1) return
        val hevc = config.codec == "hevc"
        val nals = AnnexB.split(frame.data)
        val params = nals.filter { AnnexB.type(it, hevc) in if (hevc) listOf(32, 33, 34) else listOf(7, 8) }
        if (!csdSent) {
            val types = params.map { AnnexB.type(it, hevc) }.toSet()
            require(types.containsAll(if (hevc) listOf(32, 33, 34) else listOf(7, 8))) { "IDR parameter sets missing" }
            queue.add(Entry(join(params), 0, MediaCodec.BUFFER_FLAG_CODEC_CONFIG)); csdSent = true
        }
        val picture = nals.filter { it !in params }
        require(picture.isNotEmpty())
        needsIdr = false
        lastPts = maxOf(lastPts + 1, frame.captureTimeUs)
        val entry = Entry(join(picture), lastPts, 0)
        queue.add(entry)
        val s = ringNext; ringNext = (s + 1) and RING_MASK
        ringPts[s] = lastPts; ringCaptureUs[s] = frame.captureTimeUs; ringQueuedNs[s] = entry.queuedNs
        ringInputNs[s] = 0; ringOutputNs[s] = 0; ringEstimateNs[s] = -1
        // UptimeClock µs is CLOCK_MONOTONIC like System.nanoTime: ×1000 puts it on the same ns scale.
        ringFrameId[s] = frame.frameId; ringFirstNs[s] = frame.firstUs * 1000; ringLastNs[s] = frame.lastUs * 1000
        ringReadyNs[s] = frame.readyUs * 1000; ringBytes[s] = frame.data.size; ringIdr[s] = frame.frameType == 1
        feed()
    }
    private fun join(parts: List<ByteArray>) = ByteArrayOutputStream().apply { parts.forEach { write(it) } }.toByteArray()
    private fun feed() {
        val c = codec ?: return
        try {
            while (buffers.isNotEmpty() && queue.isNotEmpty()) {
                val index = buffers.removeFirst(); val entry = queue.removeFirst()
                val b = checkNotNull(c.getInputBuffer(index))
                require(b.capacity() >= entry.bytes.size) { "Access unit exceeds decoder input buffer" }
                b.clear(); b.put(entry.bytes)
                if (entry.flags == 0) slot(entry.pts).let { if (it >= 0) ringInputNs[it] = System.nanoTime() }
                c.queueInputBuffer(index, 0, entry.bytes.size, entry.pts, entry.flags)
            }
            queueDepth = queue.count { it.flags == 0 }
        } catch (e: Exception) { onFailure(e) }
    }
    private fun restart(reason: String) {
        if (closed) return
        try {
            releaseCodec(); needsIdr = true; csdSent = false; lastShownNs = 0; lastCallbackNs = 0; prevEstimateNs = -1; aligner.reset(); pacer.reset(); createCodec(); onRecovery(reason)
        } catch (e: Exception) { onFailure(e) }
    }
    private fun releaseCodec() {
        val old = codec; codec = null
        runCatching { old?.stop() }; runCatching { old?.release() }
        buffers.clear(); queue.clear(); queueDepth = 0
    }
    private companion object {
        const val MAX_PENDING_POSTS = 24
        const val MAX_QUEUE_AGE_NS = 50_000_000L
        const val RING = 64 // power of two; > frames that can be between queueing and display
        const val RING_MASK = RING - 1
        const val VSYNC_IDLE_NS = 100_000_000L
        /** [release] result: release the buffer without rendering it. */
        const val DROP = Long.MIN_VALUE
    }
    suspend fun stopAndWait() { stop(); stopped.await() }
    fun stop() {
        if (closed) return
        closed = true
        handler.post {
            choreographer?.removeVsyncCallback(vsync); vsyncRunning = false
            releaseCodec(); stopped.complete(Unit); thread.quitSafely()
        }
    }
}
