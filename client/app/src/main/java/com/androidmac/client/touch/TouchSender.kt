package com.androidmac.client.touch

import java.net.InetSocketAddress
import java.net.Socket

class TouchSender {
    private val socket = Socket()
    fun connect(host: String, port: Int) {
        socket.connect(InetSocketAddress(host, port), 4000)
        socket.tcpNoDelay = true
    }
    fun send(bytes: ByteArray) { socket.getOutputStream().write(bytes) }
    fun close() { runCatching { socket.close() } }
}
