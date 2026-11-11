package com.androidmac.client.video

import android.media.MediaCodec
import android.media.MediaFormat
import android.os.Handler
import android.os.HandlerThread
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
    private val thread = HandlerThread("MacTab-decoder").apply { start() }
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
    /** Frame queued for the codec → decoder output, in µs. */
    val decodeLatency = LatencyWindow()
    private val submittedNs = HashMap<Long, Long>() // pts → queue time, handler thread only
    private var needsIdr = true
    private var csdSent = false
    private var lastPts = 0L
    private var recoveryPosted = false
    private val stopped = CompletableDeferred<Unit>()

    suspend fun start() {
        val ready = CompletableDeferred<Unit>()
        handler.post { try { createCodec(); ready.complete(Unit) } catch (t: Exception) { ready.completeExceptionally(t) } }
        ready.await()
    }
    private fun createCodec() {
        val info = CodecCatalog.choose(config)
        val mc = MediaCodec.createByCodecName(info.name)
        android.util.Log.i("MacTab", "decoder ${info.name} for ${config.codec} ${config.width}×${config.height}@${config.fps}")
        codec = mc
        mc.setCallback(object : MediaCodec.Callback() {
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
                        submittedNs.remove(info.presentationTimeUs)?.let { decodeLatency.add((now - it) / 1000) }
                    }
                    if (render) c.releaseOutputBuffer(index, System.nanoTime()) else c.releaseOutputBuffer(index, false)
                }.onFailure(onFailure)
            }
            override fun onOutputFormatChanged(c: MediaCodec, format: MediaFormat) = Unit
            override fun onError(c: MediaCodec, e: MediaCodec.CodecException) { if (!closed && c === codec) onFailure(e) }
        }, handler)
        mc.setOnFrameRenderedListener({ c, _, _ ->
            if (!closed && c === codec) { renderedFrames++; onRendered() }
        }, handler)
        mc.configure(CodecCatalog.format(config, info), surface, null, 0)
        mc.start()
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
        queue.add(Entry(join(picture), lastPts, 0))
        submittedNs[lastPts] = System.nanoTime()
        if (submittedNs.size > 64) submittedNs.clear()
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
                c.queueInputBuffer(index, 0, entry.bytes.size, entry.pts, entry.flags)
            }
            queueDepth = queue.count { it.flags == 0 }
        } catch (e: Exception) { onFailure(e) }
    }
    private fun restart(reason: String) {
        if (closed) return
        try {
            releaseCodec(); needsIdr = true; csdSent = false; createCodec(); onRecovery(reason)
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
    }
    suspend fun stopAndWait() { stop(); stopped.await() }
    fun stop() {
        if (closed) return
        closed = true
        handler.post { releaseCodec(); stopped.complete(Unit); thread.quitSafely() }
    }
}
