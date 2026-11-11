package com.androidmac.client.protocol

import com.androidmac.client.video.PacketParser
import com.google.gson.JsonObject
import com.google.gson.JsonParser
import org.junit.Assert.*
import org.junit.Test
import java.io.File

class ProtocolVectorsTest {
    private val vectors = JsonParser.parseString(File(System.getProperty("mactab.vectors")).readText()).asJsonObject
    private fun bytes(hex: String) = hex.chunked(2).map { it.toInt(16).toByte() }.toByteArray()
    private fun sample(o: JsonObject): PenSample {
        fun f(key: String) = if (o[key].asString == "NaN") Float.NaN else o[key].asFloat
        return PenSample(o["strokeId"].asLong, o["sampleSeq"].asLong, o["eventTimeUs"].asLong,
            f("x"), f("y"), f("pressure"), f("tilt"), f("orientation"),
            o["toolType"].asInt, o["buttons"].asInt, o["flags"].asInt)
    }
    @Test fun sharedValidVectors() {
        var tested = 0
        vectors["valid"].asJsonArray.forEach { value ->
            val v = value.asJsonObject; val f = v["fields"].asJsonObject
            val expected = bytes(v["hex"].asString); val name = v["name"].asString
            when (v["kind"].asString) {
                "video_header" -> {
                    val p = PacketParser.parseHeader(expected)
                    assertEquals(name, f["sessionId"].asLong, p.sessionId)
                    assertEquals(name, f["frameId"].asLong, p.frameId)
                    assertEquals(name, f["packetSeq"].asLong, p.packetSeq)
                    assertEquals(name, f["captureTimeUs"].asLong, p.captureTimeUs)
                    assertEquals(name, f["sendOffsetUs"].asLong, p.sendOffsetUs)
                    assertEquals(name, f["lastSendOffsetUs"].asLong, p.lastSendOffsetUs)
                    assertEquals(name, f["flags"].asInt, p.flags)
                    assertEquals(name, f["frameType"].asInt, p.frameType)
                    assertEquals(name, f["configId"].asInt, p.configId)
                    assertEquals(name, f["packetIndex"].asInt, p.packetIndex)
                    assertEquals(name, f["packetCount"].asInt, p.packetCount)
                }
                "pen_state" -> assertArrayEquals(name, expected, InputPacket.state(f["sessionId"].asLong, f["configId"].asInt,
                    f["event"].asInt, f["stateSeq"].asLong, sample(f["sample"].asJsonObject)))
                "pen_samples" -> assertArrayEquals(name, expected, InputPacket.samples(f["sessionId"].asLong, f["configId"].asInt,
                    f["samples"].asJsonArray.map { sample(it.asJsonObject) }))
                "input_reset" -> assertArrayEquals(name, expected, InputPacket.reset(f["sessionId"].asLong, f["configId"].asInt))
                "time_ping" -> assertArrayEquals(name, expected, InputPacket.ping(f["sessionId"].asLong, f["configId"].asInt, f["t1"].asLong))
                "time_pong" -> {
                    val p = ClockPong.parse(expected)
                    assertEquals(f["sessionId"].asLong, p.sessionId); assertEquals(f["configId"].asInt, p.configId)
                    assertEquals(f["t1"].asLong, p.t1); assertEquals(f["t2"].asLong, p.t2); assertEquals(f["t3"].asLong, p.t3)
                }
                else -> fail("Uncovered vector $name")
            }
            tested++
        }
        assertTrue(tested >= 12)
    }
    @Test fun sharedInvalidVideoHeaders() {
        vectors["invalid"].asJsonArray.map { it.asJsonObject }.filter { it["kind"].asString == "video_header" }.forEach { v ->
            assertThrows(v["name"].asString, IllegalArgumentException::class.java) { PacketParser.parseHeader(bytes(v["hex"].asString)) }
        }
    }
    @Test fun pongRejectsTruncationAndWrongType() {
        val v = vectors["valid"].asJsonArray.map { it.asJsonObject }.first { it["kind"].asString == "time_pong" }
        val b = bytes(v["hex"].asString)
        assertThrows(IllegalArgumentException::class.java) { ClockPong.parse(b.copyOf(35)) }
        b[1] = 0x10
        assertThrows(IllegalArgumentException::class.java) { ClockPong.parse(b) }
    }
}
