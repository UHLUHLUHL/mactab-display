package com.androidmac.client.video

import com.androidmac.client.protocol.UptimeClock
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetAddress
import java.net.SocketTimeoutException

class UdpReceiver {
    private val socket = DatagramSocket(0).apply { receiveBufferSize = 2 * 1024 * 1024; soTimeout = 2 }
    val port get() = socket.localPort
    fun receive(host: InetAddress, onPacket: (VideoPacket, Long) -> Unit, onTick: (Long) -> Unit) {
        val data = ByteArray(1401); val packet = DatagramPacket(data, data.size)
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
                onTick(now)
            } catch (_: SocketTimeoutException) { onTick(UptimeClock.nowUs()) }
        }
    }
    fun close() = socket.close()
}
