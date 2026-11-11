package com.androidmac.client.protocol

import java.nio.ByteBuffer
import java.nio.ByteOrder

/** Protocol v2, §4. Counters are unsigned 32-bit values represented as Long. */
data class PenSample(
    val strokeId: Long, val sampleSeq: Long, val eventTimeUs: Long,
    val x: Float, val y: Float, val pressure: Float,
    val tilt: Float = Float.NaN, val orientation: Float = Float.NaN,
    val toolType: Int = 1, val buttons: Int = 0, val flags: Int = 0
) {
    fun writeTo(b: ByteBuffer) {
        b.putInt(strokeId.toInt()).putInt(sampleSeq.toInt()).putLong(eventTimeUs)
        b.putFloat(x).putFloat(y).putFloat(pressure).putFloat(tilt).putFloat(orientation)
        b.put(toolType.toByte()).put(buttons.toByte()).put(flags.toByte()).put(0)
    }
}

object InputPacket {
    const val PROXIMITY_IN = 1
    const val DOWN = 2
    const val UP = 3
    const val CANCEL = 4
    const val PROXIMITY_OUT = 5
    const val BUTTONS = 6

    private fun header(type: Int, size: Int, sessionId: Long, configId: Int): ByteBuffer {
        require(sessionId in 0..0xffffffffL && configId in (if (type in 0x10..0x11) 0 else 1)..65535)
        return ByteBuffer.allocate(size).order(ByteOrder.BIG_ENDIAN).apply {
            put(2).put(type.toByte()).putShort(size.toShort())
            putInt(sessionId.toInt()).putShort(configId.toShort()).putShort(0)
        }
    }

    fun samples(session: Long, config: Int, samples: List<PenSample>): ByteArray {
        require(samples.size in 1..4)
        return header(1, 16 + 40 * samples.size, session, config).apply {
            put(samples.size.toByte()).put(0).put(0).put(0)
            samples.forEach { it.writeTo(this) }
        }.array()
    }

    fun state(session: Long, config: Int, event: Int, seq: Long, sample: PenSample): ByteArray {
        require(event in 1..6)
        return header(2, 60, session, config).apply {
            put(event.toByte()).put(0).put(0).put(0).putInt(seq.toInt())
            sample.writeTo(this)
        }.array()
    }

    fun reset(session: Long, config: Int) = header(4, 12, session, config).array()
    fun ping(session: Long, config: Int, timeUs: Long) =
        header(0x10, 20, session, config).putLong(timeUs).array()
}
