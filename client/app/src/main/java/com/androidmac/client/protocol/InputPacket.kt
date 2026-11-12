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

    // Touch (§4.6): one finger gesture step the Mac posts as mouse or scroll events.
    const val TOUCH_LEFT_DOWN = 1
    const val TOUCH_LEFT_DRAG = 2
    const val TOUCH_LEFT_UP = 3
    const val TOUCH_RIGHT_CLICK = 4
    const val TOUCH_SCROLL = 5
    const val TOUCH_CANCEL = 6
    const val TOUCH_MAGNIFY = 7 // dx: magnification change since the last step
    const val TOUCH_SWIPE = 8   // clicks: axis; dx: movement along it (fraction of the area), velocity per second at the end
    const val SCROLL_BEGAN = 1
    const val SCROLL_CHANGED = 2
    const val SCROLL_ENDED = 3     // scroll: dx, dy are then the release velocity per second
    const val SCROLL_MAY_BEGIN = 4 // scroll only: a finger touched; stops a glide
    const val SWIPE_HORIZONTAL = 1
    const val SWIPE_VERTICAL = 2

    fun touch(session: Long, config: Int, action: Int, timeUs: Long, x: Float, y: Float,
              dx: Float = 0f, dy: Float = 0f, phase: Int = 0, clicks: Int = 0): ByteArray {
        require(action in 1..8 && phase in 0..4 && clicks in 0..2)
        return header(3, 40, session, config).apply {
            put(action.toByte()).put(clicks.toByte()).put(phase.toByte()).put(0).putLong(timeUs)
            putFloat(x).putFloat(y).putFloat(dx).putFloat(dy)
        }.array()
    }
    fun ping(session: Long, config: Int, timeUs: Long) =
        header(0x10, 20, session, config).putLong(timeUs).array()
}
