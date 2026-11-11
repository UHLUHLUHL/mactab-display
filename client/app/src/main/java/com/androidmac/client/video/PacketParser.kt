package com.androidmac.client.video

import java.nio.ByteBuffer
import java.nio.ByteOrder

internal fun nextId(id: Long) = (id + 1) and 0xffffffffL
internal fun distance(a: Long, b: Long) = (a - b) and 0xffffffffL
internal fun newer(a: Long, b: Long) = distance(a, b) in 1..0x7fffffffL

data class VideoPacket(
    val flags: Int, val frameType: Int, val sessionId: Long, val frameId: Long,
    val packetSeq: Long, val sendOffsetUs: Long, val lastSendOffsetUs: Long,
    val configId: Int, val packetIndex: Int, val packetCount: Int,
    val captureTimeUs: Long, val payload: ByteArray
)

object PacketParser {
    const val HEADER_SIZE = 36
    const val MAX_PAYLOAD = 1364
    const val MAX_FRAGMENTS = 4096

    fun parseHeader(data: ByteArray): VideoPacket = decode(data, 0, data.size, true)
    fun parse(data: ByteArray, offset: Int = 0, length: Int = data.size): VideoPacket = decode(data, offset, length, false)
    private fun decode(data: ByteArray, offset: Int, length: Int, headerOnly: Boolean): VideoPacket {
        require(offset >= 0 && offset <= data.size - length)
        require(if (headerOnly) length == HEADER_SIZE else length in (HEADER_SIZE + 1)..1400)
        val b = ByteBuffer.wrap(data, offset, length).slice().order(ByteOrder.BIG_ENDIAN)
        require(b.get().toInt() == 2) { "Unsupported video protocol" }
        val flags = b.get().toInt() and 255
        val type = b.get().toInt() and 255
        require(flags and 0xfc == 0 && type in listOf(1, 2, 4) && b.get().toInt() == 0)
        fun u32() = b.int.toLong() and 0xffffffffL
        val session = u32(); val frame = u32(); val seq = u32()
        val send = u32(); val last = u32()
        val config = b.short.toInt() and 65535
        val index = b.short.toInt() and 65535
        val count = b.short.toInt() and 65535
        var capture = 0L
        repeat(6) { capture = (capture shl 8) or (b.get().toLong() and 255) }
        require(config != 0 && count in 1..65535 && index < count)
        require(send <= last && (index != 0 || send == 0L))
        // Receiver resource limits are separate from the unsigned wire representation.
        if (!headerOnly) require(count <= MAX_FRAGMENTS && last <= 1_000_000)
        require((type == 1) == (flags and 1 != 0))
        val payload = ByteArray(b.remaining()); b.get(payload)
        return VideoPacket(flags, type, session, frame, seq, send, last, config, index, count, capture, payload)
    }
}
