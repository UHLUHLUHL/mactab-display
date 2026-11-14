package com.androidmac.client.video

import java.io.ByteArrayOutputStream

/** [readyUs] is when the assembler released the frame; [firstUs] / [lastUs] when its first / last new packet arrived (tablet uptime clock, µs). */
data class EncodedFrame(val frameId: Long, val captureTimeUs: Long, val frameType: Int, val data: ByteArray, val readyUs: Long = 0,
    val firstUs: Long = 0, val lastUs: Long = 0)

/**
 * Only this layer decides reference loss; the decoder must never skip arbitrary P frames.
 *
 * Loss is decided from `packetSeq`, not from time. The Mac numbers packets consecutively in send
 * order and never drops one after numbering it, and Wi-Fi delivers in order, so a missing packet
 * whose successors have arrived is lost once [gapGraceUs] passes. A frame that is merely late
 * arrives in order and is waited for, up to [maxWaitUs] after its planned completion: waiting
 * costs less than discarding it and waiting for a keyframe round trip.
 */
class FrameAssembler(
    private val sessionId: Long, private val configId: Int,
    private val onFrame: (EncodedFrame) -> Unit,
    private val onRecovery: (String) -> Unit,
    private val gapGraceUs: Long = 15_000, // hotspot trials saw reorders of 5–7 ms; only a real loss pays this
    private val maxWaitUs: Long = 100_000
) {
    /** [planned] is the expected completion from send offsets; [firstSeq] is the packetSeq of index 0. */
    private class Assembly(val header: VideoPacket, val arrival: Long, val planned: Long, val firstSeq: Long) {
        val parts = arrayOfNulls<ByteArray>(header.packetCount)
        var received = 0
        var gapSince = -1L
        var lastArrival = arrival
        fun complete() = received == parts.size
        fun frame(nowUs: Long): EncodedFrame {
            val out = ByteArrayOutputStream(parts.sumOf { it!!.size })
            parts.forEach { out.write(it!!) }
            return EncodedFrame(header.frameId, header.captureTimeUs, header.frameType, out.toByteArray(), nowUs, arrival, lastArrival)
        }
    }
    private val frames = LinkedHashMap<Long, Assembly>()
    private var next: Long? = null
    private var highestSeq = -1L
    var waitingForIdr = true; private set
    var lostFrames = 0L; private set
    var lastGoodFrameId = 0L; private set
    /** Diagnostic description of the last frame given up on, for logs only. */
    @Volatile var lastMiss = ""; private set
    private fun describe(a: Assembly?, id: Long, nowUs: Long, why: String) =
        if (a == null) "frame $id absent ($why)" else "frame $id type ${a.header.frameType} ${a.received}/${a.parts.size} pkts, " +
            "${nowUs - a.arrival}us after first, planned ${a.planned - a.arrival}us ($why)"

    /** Null while the frame may still complete, else why it is lost. */
    private fun lost(a: Assembly, nowUs: Long): String? {
        if (a.complete()) return null
        if (nowUs >= a.planned + maxWaitUs) return "timeout"
        val hole = a.parts.indexOfFirst { it == null }
        if (highestSeq < 0 || !newer(highestSeq, (a.firstSeq + hole) and 0xffffffffL)) return null
        if (a.gapSince < 0) a.gapSince = nowUs
        return if (nowUs >= a.gapSince + gapGraceUs) "seq gap" else null
    }

    @Synchronized fun accept(p: VideoPacket, nowUs: Long) {
        if (p.sessionId != sessionId) return
        if (highestSeq < 0 || newer(p.packetSeq, highestSeq)) highestSeq = p.packetSeq
        if (p.configId != configId) return
        if (waitingForIdr && p.frameType != 1) { poll(nowUs); return }
        val expected = next
        if (expected != null && p.frameId != expected && !newer(p.frameId, expected)) return
        if (!frames.containsKey(p.frameId) && frames.size >= MAX_FRAMES) recover("assembly_overflow")
        if (waitingForIdr && p.frameType != 1) return
        val a = frames.getOrPut(p.frameId) {
            Assembly(p, nowUs, nowUs + p.lastSendOffsetUs - p.sendOffsetUs, (p.packetSeq - p.packetIndex) and 0xffffffffL)
        }
        if (a.header.packetCount != p.packetCount || a.header.frameType != p.frameType ||
            a.header.captureTimeUs != p.captureTimeUs || a.header.lastSendOffsetUs != p.lastSendOffsetUs ||
            a.header.flags != p.flags || a.firstSeq != (p.packetSeq - p.packetIndex) and 0xffffffffL) { recover("inconsistent_frame"); return }
        if (a.parts[p.packetIndex] == null) { a.parts[p.packetIndex] = p.payload; a.received++; a.lastArrival = nowUs }
        poll(nowUs)
    }

    /** Whether packets of an unfinished frame are held (their loss deadlines need [poll]). */
    @Synchronized fun assembling() = frames.isNotEmpty()

    @Synchronized fun poll(nowUs: Long) {
        if (waitingForIdr) {
            val idr = frames.values.firstOrNull { it.complete() && it.header.frameType == 1 }
            if (idr != null) {
                next = idr.header.frameId
                frames.entries.removeAll { it.key != next && !newer(it.key, next!!) }
                waitingForIdr = false
            } else {
                for (f in frames.values) {
                    val why = lost(f, nowUs) ?: continue
                    lostFrames++; lastMiss = describe(f, f.header.frameId, nowUs, why); recover("idr_lost"); return
                }
                return
            }
        }
        while (true) {
            val n = next ?: return
            val a = frames[n]
            if (a != null && a.complete()) {
                frames.remove(n); next = nextId(n); lastGoodFrameId = n
                onFrame(a.frame(nowUs))
                if (waitingForIdr) return
                continue
            }
            // A frame with no packet at all: its packets precede any later frame's, so a later
            // frame's arrival is the gap.
            val why = if (a != null) lost(a, nowUs) else {
                val firstLater = frames.values.filter { newer(it.header.frameId, n) }.minOfOrNull { it.arrival }
                if (firstLater != null && nowUs >= firstLater + gapGraceUs) "seq gap" else null
            } ?: return
            lostFrames++
            lastMiss = describe(a, n, nowUs, why)
            if (a?.header?.frameType == 4) { frames.remove(n); next = nextId(n) }
            else { recover(if (a == null) "missing_frame" else "frame_lost"); return }
        }
    }

    private companion object {
        /**
         * Memory bound only; loss is decided by seq gap and timeout. After a hotspot stall
         * 100 ms of frames (12 at 120 fps) arrive in one burst behind a frame whose hole is
         * still within [gapGraceUs]; 16 overflowed then and cost an IDR (M5 trial). 48 is 400 ms.
         */
        const val MAX_FRAMES = 48
    }

    @Synchronized fun recover(reason: String) {
        frames.clear(); next = null; waitingForIdr = true
        onRecovery(reason)
    }
}
