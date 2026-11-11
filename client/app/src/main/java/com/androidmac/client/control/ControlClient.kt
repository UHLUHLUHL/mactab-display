package com.androidmac.client.control

import org.json.JSONObject
import java.io.BufferedReader
import java.io.BufferedWriter
import java.net.InetSocketAddress
import java.net.Socket

/** One reader and one FIFO writer, both on IO dispatchers. Close interrupts blocked IO. */
class ControlClient {
    private val socket = Socket()
    private lateinit var reader: BufferedReader
    private lateinit var writer: BufferedWriter
    fun connect(host: String, port: Int) {
        socket.connect(InetSocketAddress(host, port), 4000)
        socket.tcpNoDelay = true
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
    fun close() { runCatching { socket.close() } }
}
