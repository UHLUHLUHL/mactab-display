package com.androidmac.client.touch

import java.net.InetSocketAddress
import java.net.Socket

class TouchSender {
    private val socket = Socket().apply { runCatching { trafficClass = TOS_INTERACTIVE } }
    /** [token] opens the connection on the Mac (protocol v2 4.1). */
    fun connect(host: String, port: Int, token: ByteArray) {
        socket.connect(InetSocketAddress(host, port), 4000)
        socket.tcpNoDelay = true
        socket.getOutputStream().write(token)
    }
    fun send(bytes: ByteArray) { socket.getOutputStream().write(bytes) }
    fun close() { runCatching { socket.close() } }

    companion object {
        /**
         * IP TOS for pen input and clock pings: DSCP CS6 (0xC0). Wi-Fi maps DSCP to a WMM access category;
         * the long-standing precedence rule (DSCP >> 3) puts CS6 in AC_VO, while EF (46) only reaches AC_VO
         * under the newer RFC 8325 table and falls to AC_VI under the old one. Best effort: a network may
         * re-mark or ignore it.
         */
        const val TOS_INTERACTIVE = 0xC0
        /** Control channel, below input: DSCP AF41 (0x88), AC_VI under either table. */
        const val TOS_CONTROL = 0x88
    }
}
