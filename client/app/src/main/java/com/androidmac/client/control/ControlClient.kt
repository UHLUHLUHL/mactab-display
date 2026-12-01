package com.androidmac.client.control

import com.androidmac.client.security.Identity
import com.androidmac.client.security.Pairing
import org.json.JSONObject
import java.io.BufferedReader
import java.io.BufferedWriter
import java.net.InetSocketAddress
import java.net.Socket

/** TLS 1.3 (protocol v2 6.5). One reader and one FIFO writer, both on IO dispatchers. Close interrupts blocked IO. */
class ControlClient {
    private val plain = Socket().apply { runCatching { trafficClass = com.androidmac.client.touch.TouchSender.TOS_CONTROL } }
    private var socket: Socket = plain
    /** The Mac's certificate fingerprint, known after [connect]. */
    var macFingerprint = ""; private set
    private lateinit var reader: BufferedReader
    private lateinit var writer: BufferedWriter
    fun connect(host: String, port: Int, readTimeoutMs: Int = 0) {
        plain.connect(InetSocketAddress(host, port), 4000)
        plain.tcpNoDelay = true
        plain.soTimeout = 10_000 // handshake
        val tls = Identity.wrap(plain, host, port)
        tls.soTimeout = readTimeoutMs
        macFingerprint = Pairing.fingerprint(tls.session.peerCertificates[0].encoded)
        socket = tls
        reader = socket.getInputStream().bufferedReader(Charsets.UTF_8)
        writer = socket.getOutputStream().bufferedWriter(Charsets.UTF_8)
    }
    fun read(): JSONObject {
        val line = StringBuilder()
        while (line.length < 65536) {
            val c = reader.read()
            check(c >= 0) { "맥과의 연결이 종료됐습니다" }
            if (c == 10) return JSONObject(line.toString())
            line.append(c.toChar())
        }
        error("제어 메시지가 너무 큽니다")
    }
    fun send(message: JSONObject) {
        writer.write(message.toString()); writer.newLine(); writer.flush()
    }
    fun close() { runCatching { socket.close() }; runCatching { plain.close() } }
}
