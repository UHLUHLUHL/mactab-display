package com.androidmac.client.protocol

import java.nio.ByteBuffer
import java.nio.ByteOrder

data class ClockPong(val sessionId: Long, val configId: Int, val t1: Long, val t2: Long, val t3: Long) {
    companion object {
        fun parse(bytes: ByteArray, length: Int = bytes.size): ClockPong {
            require(length == 36 && bytes.size >= length)
            val b = ByteBuffer.wrap(bytes, 0, length).order(ByteOrder.BIG_ENDIAN)
            require(b.get().toInt() == 2 && b.get().toInt() == 0x11 && b.short.toInt() == length)
            val session = b.int.toLong() and 0xffffffffL; val config = b.short.toInt() and 65535
            require(b.short.toInt() == 0)
            val t1 = b.long; val t2 = b.long; val t3 = b.long
            require(t1 >= 0 && t2 >= 0 && t3 >= t2)
            return ClockPong(session, config, t1, t2, t3)
        }
    }
}
