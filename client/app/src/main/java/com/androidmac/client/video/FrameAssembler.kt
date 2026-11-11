package com.androidmac.client.video

import java.io.ByteArrayOutputStream

data class EncodedFrame(val frameId: Long, val captureTimeUs: Long, val frameType: Int, val data: ByteArray)

/** Only this layer decides reference loss; the decoder must never skip arbitrary P frames. */
class FrameAssembler(
    private val sessionId: Long, private val configId: Int,
    private val onFrame: (EncodedFrame) -> Unit,
    private val onRecovery: (String) -> Unit,
    private val reorderUs: Long = 2000
) {
    private class Assembly(val header: VideoPacket, val arrival: Long, val deadline: Long) {
        val parts = arrayOfNulls<ByteArray>(header.packetCount)
        var received = 0
        fun complete() = received == parts.size
        fun frame(): EncodedFrame {
            val out = ByteArrayOutputStream(parts.sumOf { it!!.size })
            parts.forEach { out.write(it!!) }
            return EncodedFrame(header.frameId, header.captureTimeUs, header.frameType, out.toByteArray())
        }
    }
    private val frames = LinkedHashMap<Long, Assembly>()
    private var next: Long? = null
    var waitingForIdr = true; private set
    var lostFrames = 0L; private set
    var lastGoodFrameId = 0L; private set

    @Synchronized fun accept(p: VideoPacket, nowUs: Long) {
        if (p.sessionId != sessionId || p.configId != configId) return
        if (waitingForIdr && p.frameType != 1) return
        val expected = next
        if (expected != null && p.frameId != expected && !newer(p.frameId, expected)) return
        if (!frames.containsKey(p.frameId) && frames.size >= 8) recover("assembly_overflow")
        if (waitingForIdr && p.frameType != 1) return
        val a = frames.getOrPut(p.frameId) {
            Assembly(p, nowUs, nowUs + p.lastSendOffsetUs - p.sendOffsetUs + reorderUs)
        }
        if (a.header.packetCount != p.packetCount || a.header.frameType != p.frameType ||
            a.header.captureTimeUs != p.captureTimeUs || a.header.lastSendOffsetUs != p.lastSendOffsetUs ||
            a.header.flags != p.flags) { recover("inconsistent_frame"); return }
        if (nowUs > a.deadline && !a.complete()) { poll(nowUs); return }
        if (a.parts[p.packetIndex] == null) { a.parts[p.packetIndex] = p.payload; a.received++ }
        poll(nowUs)
    }

    @Synchronized fun poll(nowUs: Long) {
        if (waitingForIdr) {
            val idr = frames.values.firstOrNull { it.complete() && it.header.frameType == 1 }
            if (idr != null) {
                next = idr.header.frameId
                frames.entries.removeAll { it.key != next && !newer(it.key, next!!) }
                waitingForIdr = false
            } else {
                if (frames.values.any { nowUs >= it.deadline }) { lostFrames++; recover("idr_deadline") }
                return
            }
        }
        while (true) {
            val n = next ?: return
            val a = frames[n]
            if (a != null && a.complete()) {
                frames.remove(n); next = nextId(n); lastGoodFrameId = n
                onFrame(a.frame())
                if (waitingForIdr) return
                continue
            }
            val missing = if (a != null) nowUs >= a.deadline else {
                val firstLater = frames.values.filter { newer(it.header.frameId, n) }.minOfOrNull { it.arrival }
                firstLater != null && nowUs >= firstLater + reorderUs
            }
            if (!missing) return
            lostFrames++
            if (a?.header?.frameType == 4) { frames.remove(n); next = nextId(n) }
            else { recover(if (a == null) "missing_frame" else "frame_deadline"); return }
        }
    }

    @Synchronized fun recover(reason: String) {
        frames.clear(); next = null; waitingForIdr = true
        onRecovery(reason)
    }
}
