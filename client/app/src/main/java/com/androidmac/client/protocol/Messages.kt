package com.androidmac.client.protocol

import org.json.JSONObject

/** Rectangles use top-left coordinates. The target dimensions already describe its visible orientation. */
data class Rect(val x: Float, val y: Float, val width: Float, val height: Float) {
    init { require(listOf(x, y, width, height).all { it.isFinite() } && width > 0 && height > 0) }
    fun normalize(px: Float, py: Float) = Pair(((px - x) / width).coerceIn(0f, 1f), ((py - y) / height).coerceIn(0f, 1f))
    companion object {
        fun fit(width: Float, height: Float, aspect: Float): Rect {
            require(width > 0 && height > 0 && aspect > 0 && aspect.isFinite())
            val w = minOf(width, height * aspect); val h = w / aspect
            return Rect((width - w) / 2, (height - h) / 2, w, h)
        }
        fun parse(o: JSONObject) = Rect(o.getDouble("x").toFloat(), o.getDouble("y").toFloat(),
            o.getDouble("width").toFloat(), o.getDouble("height").toFloat())
    }
}

data class DisplayConfig(
    val id: Int, val mode: String, val targetWidth: Float, val targetHeight: Float,
    val rotation: Int = 0, val area: Rect = Rect(0f, 0f, 1f, 1f),
    val codec: String = "", val profile: String = "", val level: String = "",
    val width: Int = 0, val height: Int = 0, val fps: Int = 0, val bitrate: Int = 0,
    val content: Rect? = null, val colorRange: String = "limited"
) {
    val hasVideo get() = mode != "tablet"
    fun videoRect(viewWidth: Int, viewHeight: Int): Rect = Rect.fit(viewWidth.toFloat(), viewHeight.toFloat(), width.toFloat() / height)
    fun inputRect(viewWidth: Int, viewHeight: Int): Rect {
        if (!hasVideo) return Rect.fit(viewWidth.toFloat(), viewHeight.toFloat(), area.width * targetWidth / (area.height * targetHeight))
        val displayed = videoRect(viewWidth, viewHeight); val c = content!!
        return Rect(displayed.x + c.x * displayed.width / width, displayed.y + c.y * displayed.height / height,
            c.width * displayed.width / width, c.height * displayed.height / height)
    }
    companion object {
        fun parse(message: JSONObject): DisplayConfig {
            val mode = message.getString("mode"); require(mode in listOf("tablet", "extend", "mirror"))
            val c = message.getJSONObject("config"); val id = c.getInt("configId"); require(id in 1..65535)
            val target = c.getJSONObject("target")
            val tw = target.getDouble("widthPt").toFloat(); val th = target.getDouble("heightPt").toFloat()
            require(tw.isFinite() && th.isFinite() && tw > 0 && th > 0)
            val rotation = target.optInt("rotation", c.optInt("rotation", 0)); require(rotation in listOf(0, 90, 180, 270))
            if (mode == "tablet") {
                require(c.optString("mapping", "absolute") == "absolute")
                val area = c.optJSONObject("area")?.let(Rect::parse) ?: Rect(0f, 0f, 1f, 1f)
                require(area.x >= 0 && area.y >= 0 && area.x + area.width <= 1.00001f && area.y + area.height <= 1.00001f)
                return DisplayConfig(id, mode, tw, th, rotation, area)
            }
            val codec = c.getString("codec"); require(codec in listOf("h264", "hevc"))
            val width = c.getInt("width"); val height = c.getInt("height"); val fps = c.getInt("fps")
            require(width in 16..8192 && height in 16..8192 && fps in 1..120)
            val content = Rect.parse(c.getJSONObject("content"))
            require(content.x >= 0 && content.y >= 0 && content.x + content.width <= width && content.y + content.height <= height)
            val color = c.getJSONObject("color")
            require(color.getString("primaries") == "bt709" && color.getString("transfer") == "bt709" && color.getString("matrix") == "bt709")
            val range = color.getString("range"); require(range in listOf("limited", "full"))
            return DisplayConfig(id, mode, tw, th, rotation, codec = codec, profile = c.getString("profile"),
                level = c.getString("level"), width = width, height = height, fps = fps,
                bitrate = c.getInt("bitrate"), content = content, colorRange = range)
        }
    }
}

class SessionInfo(val id: Long, val inputTcp: Int, val inputUdp: Int, val inputToken: ByteArray, val config: DisplayConfig) {
    companion object {
        fun parse(o: JSONObject): SessionInfo {
            require(o.getString("type") == "session") { "v2 session expected" }
            val id = o.getLong("sessionId"); require(id in 0..0xffffffffL)
            val ports = o.getJSONObject("inputPorts")
            val tcp = ports.getInt("tcp"); val udp = ports.getInt("udp")
            require(tcp in 1..65535 && udp in 1..65535)
            val token = android.util.Base64.decode(o.getString("inputToken"), android.util.Base64.DEFAULT)
            require(token.size == 16) { "input token" }
            return SessionInfo(id, tcp, udp, token, DisplayConfig.parse(o))
        }
    }
}
