package com.androidmac.client.video

import com.androidmac.client.protocol.UptimeClock
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetAddress
import java.net.SocketTimeoutException

class UdpReceiver {
    private val socket = DatagramSocket(0).apply { receiveBufferSize = 2 * 1024 * 1024; soTimeout = BUSY_MS }
    val port get() = socket.localPort
    /**
     * [onTick] runs after every packet and timeout and returns whether a frame is still being
     * assembled: then the next wait is [BUSY_MS] so loss deadlines are checked on time, otherwise
     * [IDLE_MS], so a still screen does not wake the thread 500 times a second.
     */
    fun receive(host: InetAddress, onPacket: (VideoPacket, Long) -> Unit, onTick: (Long) -> Boolean) {
        val data = ByteArray(1401); val packet = DatagramPacket(data, data.size)
        var timeout = BUSY_MS
        fun tick(now: Long) {
            val want = if (onTick(now)) BUSY_MS else IDLE_MS
            if (want != timeout) { timeout = want; socket.soTimeout = want }
        }
        while (!socket.isClosed) {
            try {
                // DatagramPacket retains the previous datagram's size: reset it before EVERY receive.
                packet.length = data.size
                socket.receive(packet)
                val now = UptimeClock.nowUs()
                if (packet.address == host) {
                    val parsed = try { PacketParser.parse(data, 0, packet.length) } catch (_: IllegalArgumentException) { null }
                    if (parsed != null) onPacket(parsed, now)
                }
                tick(now)
            } catch (_: SocketTimeoutException) { tick(UptimeClock.nowUs()) }
        }
    }
    fun close() = socket.close()
    private companion object { const val BUSY_MS = 2; const val IDLE_MS = 250 }
}
