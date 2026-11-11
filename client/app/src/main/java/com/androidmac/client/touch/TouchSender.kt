package com.androidmac.client.touch

import java.net.InetSocketAddress
import java.net.Socket

class TouchSender {
    private val socket = Socket()
    /** [token] opens the connection on the Mac (protocol v2 4.1). */
    fun connect(host: String, port: Int, token: ByteArray) {
        socket.connect(InetSocketAddress(host, port), 4000)
        socket.tcpNoDelay = true
        socket.getOutputStream().write(token)
    }
    fun send(bytes: ByteArray) { socket.getOutputStream().write(bytes) }
    fun close() { runCatching { socket.close() } }
}
